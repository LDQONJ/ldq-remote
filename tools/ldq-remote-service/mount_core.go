package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	mountDefaultCacheTTL    = 3 * time.Second
	mountDefaultNegTTL      = 1 * time.Second
	mountRangeChunkBytes    = 1024 * 1024 // 1 MiB chunked range reads
	mountFullCacheThreshold = 2 * 1024 * 1024
)

type mountConnProvider interface {
	Conn(ctx context.Context) (*quic.Conn, error)
}

func formatMountSingleLineError(err error) string {
	if err == nil {
		return ""
	}
	return strings.Join(strings.Fields(err.Error()), " ")
}

func isRemoteNotExistErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such file") ||
		strings.Contains(msg, "not exist") ||
		strings.Contains(msg, "cannot find the file") ||
		strings.Contains(msg, "cannot find the path") ||
		strings.Contains(msg, "system cannot find") ||
		strings.Contains(msg, "找不到指定的文件") ||
		strings.Contains(msg, "找不到指定的路径")
}

func cleanMountRelPath(raw string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if trimmed == "" || trimmed == "/" || trimmed == "." {
		return ""
	}
	cleaned := path.Clean("/" + trimmed)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

// reconnectingMountConnProvider maintains a resilient auto-reconnecting QUIC ClientSession
// for a mounted remote filesystem without unmounting on transient network blips.
type reconnectingMountConnProvider struct {
	stateDir       string
	modeOverride   string
	disableOverlay bool
	bindIP         string
	dialClientFn   func(context.Context, ClientConfig) (*ClientSession, error)
	acquireFn      func(context.Context, HeadlessPeerProfile) (*ClientSession, error)
	releaseFn      func(HeadlessPeerProfile, *ClientSession)
	invalidateFn   func(HeadlessPeerProfile, *ClientSession)
	pool           *HeadlessTunnelPool
	holderKey      string

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu         sync.Mutex
	peer       HeadlessPeerProfile
	sess       *ClientSession
	connecting bool
	lastErr    string
	readyCh    chan struct{}
}

func newReconnectingMountConnProvider(
	parentCtx context.Context,
	peer HeadlessPeerProfile,
	stateDir, modeOverride string,
	disableOverlay bool,
	bindIP string,
	dialClientFn func(context.Context, ClientConfig) (*ClientSession, error),
) *reconnectingMountConnProvider {
	if dialClientFn == nil {
		dialClientFn = StartClient
	}
	ctx, cancel := context.WithCancel(parentCtx)
	p := &reconnectingMountConnProvider{
		stateDir:       stateDir,
		modeOverride:   modeOverride,
		disableOverlay: disableOverlay,
		bindIP:         bindIP,
		dialClientFn:   dialClientFn,
		ctx:            ctx,
		cancel:         cancel,
		done:           make(chan struct{}),
		peer:           NormalizeHeadlessPeer(peer),
		readyCh:        make(chan struct{}),
	}
	go p.superviseLoop()
	return p
}

func newReconnectingMountConnProviderWithHooks(
	parentCtx context.Context,
	peer HeadlessPeerProfile,
	stateDir, modeOverride string,
	disableOverlay bool,
	bindIP string,
	acquireFn func(context.Context, HeadlessPeerProfile) (*ClientSession, error),
	releaseFn func(HeadlessPeerProfile, *ClientSession),
	invalidateFn func(HeadlessPeerProfile, *ClientSession),
) *reconnectingMountConnProvider {
	ctx, cancel := context.WithCancel(parentCtx)
	p := &reconnectingMountConnProvider{
		stateDir:       stateDir,
		modeOverride:   modeOverride,
		disableOverlay: disableOverlay,
		bindIP:         bindIP,
		dialClientFn:   StartClient,
		acquireFn:      acquireFn,
		releaseFn:      releaseFn,
		invalidateFn:   invalidateFn,
		ctx:            ctx,
		cancel:         cancel,
		done:           make(chan struct{}),
		peer:           NormalizeHeadlessPeer(peer),
		readyCh:        make(chan struct{}),
	}
	go p.superviseLoop()
	return p
}

func (p *reconnectingMountConnProvider) SetPeer(peer HeadlessPeerProfile) {
	p.mu.Lock()
	p.peer = NormalizeHeadlessPeer(peer)
	p.mu.Unlock()
}

func (p *reconnectingMountConnProvider) superviseLoop() {
	defer close(p.done)
	backoff := time.Second
	const maxBackoff = 20 * time.Second

	for {
		if p.ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		peer := p.peer
		p.connecting = true
		p.mu.Unlock()

		var (
			sess *ClientSession
			err  error
		)
		if p.acquireFn != nil {
			sess, err = p.acquireFn(p.ctx, peer)
		} else if p.pool != nil {
			sess, _, _, err = p.pool.Acquire(p.ctx, peer, p.holderKey, p.modeOverride)
		} else {
			cfg := BuildClientConfigForHeadlessPeer(peer, p.stateDir, p.modeOverride, nil, p.disableOverlay)
			if p.bindIP != "" {
				cfg.BindIP = p.bindIP
			}
			cfg.MaxTotalTimeout = 25 * time.Second

			dialCtx, dialCancel := context.WithTimeout(p.ctx, 28*time.Second)
			sess, err = p.dialClientFn(dialCtx, cfg)
			dialCancel()
		}

		if err != nil {
			p.mu.Lock()
			p.connecting = false
			p.lastErr = err.Error()
			p.mu.Unlock()
			if p.ctx.Err() != nil {
				return
			}
			select {
			case <-p.ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		backoff = time.Second
		p.mu.Lock()
		p.sess = sess
		p.connecting = false
		p.lastErr = ""
		close(p.readyCh)
		p.readyCh = make(chan struct{})
		p.mu.Unlock()

		conn := sess.QUICConn()
		if conn != nil {
			select {
			case <-p.ctx.Done():
				if p.releaseFn != nil {
					p.releaseFn(peer, sess)
				} else if p.pool != nil {
					p.pool.Release(peer, sess, p.holderKey)
				} else {
					_ = sess.Close()
				}
				p.clearSession(sess)
				return
			case <-conn.Context().Done():
			}
		} else {
			select {
			case <-p.ctx.Done():
				if p.releaseFn != nil {
					p.releaseFn(peer, sess)
				} else if p.pool != nil {
					p.pool.Release(peer, sess, p.holderKey)
				} else {
					_ = sess.Close()
				}
				p.clearSession(sess)
				return
			case <-time.After(2 * time.Second):
			}
		}

		if p.invalidateFn != nil {
			p.invalidateFn(peer, sess)
		} else if p.pool != nil {
			p.pool.InvalidateSession(peer, sess)
		}
		if p.releaseFn != nil {
			p.releaseFn(peer, sess)
		} else if p.pool != nil {
			p.pool.Release(peer, sess, p.holderKey)
		} else {
			_ = sess.Close()
		}
		p.clearSession(sess)
		if p.ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		p.lastErr = "安全隧道已断开，正在自动重连..."
		p.mu.Unlock()
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func (p *reconnectingMountConnProvider) clearSession(target *ClientSession) {
	p.mu.Lock()
	if p.sess == target {
		p.sess = nil
	}
	p.mu.Unlock()
}

func (p *reconnectingMountConnProvider) Conn(ctx context.Context) (*quic.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(8 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	for {
		p.mu.Lock()
		sess := p.sess
		ready := p.readyCh
		lastErr := p.lastErr
		p.mu.Unlock()

		if sess != nil {
			if c := sess.QUICConn(); c != nil && c.Context().Err() == nil {
				return c, nil
			}
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			if lastErr != "" {
				return nil, errors.New(lastErr)
			}
			return nil, context.DeadlineExceeded
		}
		timer := time.NewTimer(rem)
		select {
		case <-ready:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-p.ctx.Done():
			timer.Stop()
			return nil, errors.New("挂载连接已关闭")
		case <-timer.C:
			p.mu.Lock()
			le := p.lastErr
			p.mu.Unlock()
			if le != "" {
				return nil, errors.New(le)
			}
			return nil, context.DeadlineExceeded
		}
	}
}

func (p *reconnectingMountConnProvider) Status() (connected, connecting bool, modeLabel, activeRoute string, rttMs float64, errStr string) {
	p.mu.Lock()
	sess := p.sess
	connecting = p.connecting
	errStr = p.lastErr
	p.mu.Unlock()

	if sess != nil {
		st := sess.Status()
		connected = st.Connected
		modeLabel = st.ModeLabel
		activeRoute = st.ActiveRoute
		rttMs = st.RttMs
		if st.Connected {
			connecting = false
			errStr = ""
		} else if st.Error != "" && errStr == "" {
			errStr = st.Error
		}
	}
	return
}

func (p *reconnectingMountConnProvider) Close() {
	p.cancel()
	p.mu.Lock()
	sess := p.sess
	pool := p.pool
	hasHooks := p.acquireFn != nil || p.releaseFn != nil
	p.sess = nil
	p.mu.Unlock()
	if sess != nil && pool == nil && !hasHooks {
		_ = sess.Close()
	}
	<-p.done
}

type cachedDirListing struct {
	ordered   []FileEntry
	byName    map[string]FileEntry
	expiresAt time.Time
}

type cachedStatEntry struct {
	entry     FileEntry
	exists    bool
	expiresAt time.Time
}

type coreDirtyInfo struct {
	mu        sync.Mutex
	size      int64
	modTimeMs int64
	wf        *ldqMountWriteFile
}

// mountFileOps abstracts the remote file RPC layer so cross-platform backends (WebDAV / NFSv3)
// can be tested deterministically with an in-memory mock without a live QUIC connection.
type mountFileOps interface {
	Roots(ctx context.Context) (FileRootsResponse, error)
	ListDir(ctx context.Context, remoteDir string) (FileListResponse, error)
	Stat(ctx context.Context, remotePath string) (FileEntry, error)
	Mkdir(ctx context.Context, parentDir, name string) (FileEntry, error)
	Delete(ctx context.Context, paths []string) error
	Move(ctx context.Context, oldPath, newPath string, overwrite bool) (FileEntry, error)
	Rename(ctx context.Context, oldPath, newName string) (FileEntry, error)
	Truncate(ctx context.Context, remotePath string, size int64) (FileEntry, error)
	PullRange(ctx context.Context, remotePath string, off, length int64) (data []byte, totalSz int64, modMs int64, applied bool, err error)
	PullToFile(ctx context.Context, remotePath string, dst *os.File) (size int64, modMs int64, err error)
	PushFromReader(ctx context.Context, destDir, fileName string, size, modMs int64, src io.Reader) (string, error)
}

type quicMountFileOps struct {
	provider mountConnProvider
}

func (q *quicMountFileOps) Roots(ctx context.Context) (FileRootsResponse, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return FileRootsResponse{}, err
	}
	return RemoteFileRootsOnConn(ctx, conn)
}

func (q *quicMountFileOps) ListDir(ctx context.Context, remoteDir string) (FileListResponse, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return FileListResponse{}, err
	}
	return RemoteListDirOnConn(ctx, conn, remoteDir, true)
}

func (q *quicMountFileOps) Stat(ctx context.Context, remotePath string) (FileEntry, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return FileEntry{}, err
	}
	return RemoteStatPathOnConn(ctx, conn, remotePath)
}

func (q *quicMountFileOps) Mkdir(ctx context.Context, parentDir, name string) (FileEntry, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return FileEntry{}, err
	}
	return RemoteMkdirOnConn(ctx, conn, parentDir, name)
}

func (q *quicMountFileOps) Delete(ctx context.Context, paths []string) error {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return err
	}
	_, err = RemoteDeleteOnConn(ctx, conn, paths)
	return err
}

func (q *quicMountFileOps) Move(ctx context.Context, oldPath, newPath string, overwrite bool) (FileEntry, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return FileEntry{}, err
	}
	return RemoteMovePathOnConn(ctx, conn, oldPath, newPath, overwrite)
}

func (q *quicMountFileOps) Rename(ctx context.Context, oldPath, newName string) (FileEntry, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return FileEntry{}, err
	}
	return RemoteRenameOnConn(ctx, conn, oldPath, newName)
}

func (q *quicMountFileOps) Truncate(ctx context.Context, remotePath string, size int64) (FileEntry, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return FileEntry{}, err
	}
	return RemoteTruncatePathOnConn(ctx, conn, remotePath, size)
}

func (q *quicMountFileOps) PullRange(ctx context.Context, remotePath string, off, length int64) ([]byte, int64, int64, bool, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return nil, 0, 0, false, err
	}
	return RemotePullFileRangeOnConn(ctx, conn, remotePath, off, length)
}

func (q *quicMountFileOps) PullToFile(ctx context.Context, remotePath string, dst *os.File) (int64, int64, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return 0, 0, err
	}
	return RemotePullFileToWriterOnConn(ctx, conn, remotePath, dst)
}

func (q *quicMountFileOps) PushFromReader(ctx context.Context, destDir, fileName string, size, modMs int64, src io.Reader) (string, error) {
	conn, err := q.provider.Conn(ctx)
	if err != nil {
		return "", err
	}
	return RemotePushFileFromReaderOnConn(ctx, conn, destDir, fileName, size, modMs, src, FileConflictOverwrite)
}

// mountFileInfo implements os.FileInfo for remote entries exposed by WebDAV / NFSv3 backends.
type mountFileInfo struct {
	name     string
	size     int64
	isDir    bool
	readOnly bool
	modTime  time.Time
}

func (fi mountFileInfo) Name() string { return fi.name }
func (fi mountFileInfo) Size() int64 {
	if fi.isDir {
		return 0
	}
	if fi.size < 0 {
		return 0
	}
	return fi.size
}
func (fi mountFileInfo) Mode() os.FileMode {
	if fi.isDir {
		if fi.readOnly {
			return os.ModeDir | 0o555
		}
		return os.ModeDir | 0o755
	}
	if fi.readOnly {
		return 0o444
	}
	return 0o644
}
func (fi mountFileInfo) ModTime() time.Time { return fi.modTime }
func (fi mountFileInfo) IsDir() bool        { return fi.isDir }
func (fi mountFileInfo) Sys() any           { return nil }

func mapCoreErrToOS(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrInvalid) {
		return err
	}
	if IsFilePermissionDenied(err) || isPermissionError(err) {
		return os.ErrPermission
	}
	if isRemoteNotExistErr(err) {
		return os.ErrNotExist
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "已存在") || strings.Contains(msg, "already exists") || strings.Contains(msg, "file exists"):
		return os.ErrExist
	case strings.Contains(msg, "只读") || strings.Contains(msg, "read-only") || strings.Contains(msg, "拒绝删除根目录"):
		return os.ErrPermission
	default:
		return err
	}
}

// ldqMountCore centralizes path mapping, TTL stat/dir caching, LRU disk caching, range reads,
// and staging writes for cross-platform remote filesystem backends (WebDAV / NFSv3).
type ldqMountCore struct {
	peerName  string
	ops       mountFileOps
	mapper    *remotePathMapper
	readOnly  bool
	cacheTTL  time.Duration
	negTTL    time.Duration
	diskCache *mountDiskCache

	rangeSupported atomic.Int32

	rootsMu        sync.Mutex
	cachedRoots    FileRootsResponse
	rootsExpiresAt time.Time

	cacheMu   sync.RWMutex
	dirCache  map[string]cachedDirListing
	statCache map[string]cachedStatEntry

	dirtyMu   sync.RWMutex
	openDirty map[string]*coreDirtyInfo
}

func newLDQMountCore(
	peerName string,
	ops mountFileOps,
	roots FileRootsResponse,
	explicitRemotePath string,
	readOnly bool,
	cacheTTL time.Duration,
	diskCache *mountDiskCache,
) *ldqMountCore {
	if cacheTTL <= 0 {
		cacheTTL = mountDefaultCacheTTL
	}
	negTTL := mountDefaultNegTTL
	if negTTL > cacheTTL {
		negTTL = cacheTTL
	}
	return &ldqMountCore{
		peerName:       peerName,
		ops:            ops,
		mapper:         newRemotePathMapper(roots, explicitRemotePath),
		readOnly:       readOnly,
		cacheTTL:       cacheTTL,
		negTTL:         negTTL,
		diskCache:      diskCache,
		cachedRoots:    roots,
		rootsExpiresAt: time.Now().Add(cacheTTL),
		dirCache:       make(map[string]cachedDirListing),
		statCache:      make(map[string]cachedStatEntry),
		openDirty:      make(map[string]*coreDirtyInfo),
	}
}

func (c *ldqMountCore) FileInfoForRel(rel string, ent FileEntry) os.FileInfo {
	name := ent.Name
	if rel == "" {
		name = "/"
	} else if name == "" {
		name = path.Base(rel)
	}
	mt := time.Now()
	if ent.ModTimeMs > 0 {
		mt = time.UnixMilli(ent.ModTimeMs)
	}
	return mountFileInfo{
		name:     name,
		size:     ent.Size,
		isDir:    ent.IsDir,
		readOnly: c.readOnly || ent.ReadOnly,
		modTime:  mt,
	}
}

func (c *ldqMountCore) GetRoots(ctx context.Context) (FileRootsResponse, error) {
	now := time.Now()
	c.rootsMu.Lock()
	if now.Before(c.rootsExpiresAt) && c.cachedRoots.OS != "" {
		r := c.cachedRoots
		c.rootsMu.Unlock()
		return r, nil
	}
	c.rootsMu.Unlock()

	roots, err := c.ops.Roots(ctx)
	if err != nil {
		c.rootsMu.Lock()
		r := c.cachedRoots
		c.rootsMu.Unlock()
		if r.OS != "" {
			return r, nil
		}
		return FileRootsResponse{}, err
	}
	c.rootsMu.Lock()
	c.cachedRoots = roots
	c.rootsExpiresAt = time.Now().Add(c.cacheTTL * 2)
	c.rootsMu.Unlock()
	return roots, nil
}

func (c *ldqMountCore) InvalidateDir(remoteDir string) {
	c.cacheMu.Lock()
	delete(c.dirCache, remoteDir)
	c.cacheMu.Unlock()
}

func (c *ldqMountCore) InvalidatePath(remotePath string) {
	c.cacheMu.Lock()
	delete(c.statCache, remotePath)
	delete(c.dirCache, remotePath)
	if parent, _, ok := c.mapper.RemoteParentAndName(remotePath); ok {
		delete(c.dirCache, parent)
	}
	c.cacheMu.Unlock()
	c.diskCache.InvalidatePath(remotePath)
}

func (c *ldqMountCore) putStatCache(remotePath string, ent FileEntry, exists bool) {
	ttl := c.cacheTTL
	if !exists {
		ttl = c.negTTL
	}
	c.cacheMu.Lock()
	c.statCache[remotePath] = cachedStatEntry{
		entry:     ent,
		exists:    exists,
		expiresAt: time.Now().Add(ttl),
	}
	c.cacheMu.Unlock()
}

func (c *ldqMountCore) StatRel(ctx context.Context, rawRel string) (FileEntry, bool, error) {
	rel := cleanMountRelPath(rawRel)
	remotePath, isVRoot, ok := c.mapper.MountRelToRemote(rel)
	if !ok {
		return FileEntry{}, false, nil
	}
	return c.StatRemote(ctx, remotePath, isVRoot)
}

func (c *ldqMountCore) StatRemote(ctx context.Context, remotePath string, isVirtualRoot bool) (FileEntry, bool, error) {
	if isVirtualRoot {
		return FileEntry{Name: c.peerName, Path: "", IsDir: true, IsDrive: true}, true, nil
	}
	c.dirtyMu.RLock()
	if ov, ok := c.openDirty[remotePath]; ok && ov != nil {
		ov.mu.Lock()
		sz, mt := ov.size, ov.modTimeMs
		ov.mu.Unlock()
		c.dirtyMu.RUnlock()
		_, name, _ := c.mapper.RemoteParentAndName(remotePath)
		return FileEntry{Name: name, Path: remotePath, Size: sz, ModTimeMs: mt}, true, nil
	}
	c.dirtyMu.RUnlock()

	now := time.Now()
	c.cacheMu.RLock()
	if cs, ok := c.statCache[remotePath]; ok && now.Before(cs.expiresAt) {
		c.cacheMu.RUnlock()
		return cs.entry, cs.exists, nil
	}
	if parent, name, ok := c.mapper.RemoteParentAndName(remotePath); ok {
		if cd, hasParent := c.dirCache[parent]; hasParent && now.Before(cd.expiresAt) {
			if ent, found := cd.byName[name]; found {
				c.cacheMu.RUnlock()
				return ent, true, nil
			}
			if c.mapper.remoteOS == "windows" {
				for _, cand := range cd.ordered {
					if strings.EqualFold(cand.Name, name) {
						c.cacheMu.RUnlock()
						return cand, true, nil
					}
				}
			}
			c.cacheMu.RUnlock()
			return FileEntry{}, false, nil
		}
	}
	c.cacheMu.RUnlock()

	if c.mapper.IsWindowsDriveRoot(remotePath) {
		roots, err := c.GetRoots(ctx)
		if err != nil {
			return FileEntry{}, false, mapCoreErrToOS(err)
		}
		for _, d := range c.mapper.DriveEntriesFromRoots(roots) {
			if strings.EqualFold(d.Path, remotePath) {
				c.putStatCache(remotePath, d, true)
				return d, true, nil
			}
		}
		c.putStatCache(remotePath, FileEntry{}, false)
		return FileEntry{}, false, nil
	}

	ent, err := c.ops.Stat(ctx, remotePath)
	if err != nil {
		if isRemoteNotExistErr(err) {
			c.putStatCache(remotePath, FileEntry{}, false)
			return FileEntry{}, false, nil
		}
		return FileEntry{}, false, mapCoreErrToOS(err)
	}
	c.putStatCache(remotePath, ent, true)
	return ent, true, nil
}

func (c *ldqMountCore) ListDirRel(ctx context.Context, rawRel string) ([]FileEntry, error) {
	rel := cleanMountRelPath(rawRel)
	remoteDir, isVRoot, ok := c.mapper.MountRelToRemote(rel)
	if !ok {
		return nil, os.ErrNotExist
	}
	return c.ListDir(ctx, remoteDir, isVRoot)
}

func (c *ldqMountCore) ListDir(ctx context.Context, remoteDir string, isVirtualRoot bool) ([]FileEntry, error) {
	if isVirtualRoot {
		roots, err := c.GetRoots(ctx)
		if err != nil {
			return nil, mapCoreErrToOS(err)
		}
		drives := c.mapper.DriveEntriesFromRoots(roots)
		now := time.Now()
		c.cacheMu.Lock()
		for _, d := range drives {
			c.statCache[d.Path] = cachedStatEntry{entry: d, exists: true, expiresAt: now.Add(c.cacheTTL)}
		}
		c.cacheMu.Unlock()
		return drives, nil
	}

	now := time.Now()
	c.cacheMu.RLock()
	if cd, ok := c.dirCache[remoteDir]; ok && now.Before(cd.expiresAt) {
		out := append([]FileEntry(nil), cd.ordered...)
		c.cacheMu.RUnlock()
		return c.mergeDirtyOverlays(remoteDir, out), nil
	}
	c.cacheMu.RUnlock()

	resp, err := c.ops.ListDir(ctx, remoteDir)
	if err != nil {
		return nil, mapCoreErrToOS(err)
	}
	if resp.PermissionDenied {
		return nil, os.ErrPermission
	}
	exp := time.Now().Add(c.cacheTTL)
	byName := make(map[string]FileEntry, len(resp.Entries))
	ordered := make([]FileEntry, 0, len(resp.Entries))
	c.cacheMu.Lock()
	for _, e := range resp.Entries {
		if e.Name == "" || e.Name == "." || e.Name == ".." {
			continue
		}
		byName[e.Name] = e
		ordered = append(ordered, e)
		if e.Path != "" {
			c.statCache[e.Path] = cachedStatEntry{entry: e, exists: true, expiresAt: exp}
		}
	}
	c.dirCache[remoteDir] = cachedDirListing{ordered: ordered, byName: byName, expiresAt: exp}
	c.cacheMu.Unlock()
	return c.mergeDirtyOverlays(remoteDir, ordered), nil
}

func (c *ldqMountCore) mergeDirtyOverlays(remoteDir string, entries []FileEntry) []FileEntry {
	c.dirtyMu.RLock()
	if len(c.openDirty) == 0 {
		c.dirtyMu.RUnlock()
		return entries
	}
	out := append([]FileEntry(nil), entries...)
	byPath := make(map[string]int, len(out))
	for i, e := range out {
		byPath[e.Path] = i
	}
	for rp, ov := range c.openDirty {
		parent, name, ok := c.mapper.RemoteParentAndName(rp)
		if !ok || parent != remoteDir {
			continue
		}
		ov.mu.Lock()
		sz, mt := ov.size, ov.modTimeMs
		ov.mu.Unlock()
		if idx, exists := byPath[rp]; exists {
			out[idx].Size = sz
			out[idx].ModTimeMs = mt
		} else {
			out = append(out, FileEntry{Name: name, Path: rp, Size: sz, ModTimeMs: mt})
		}
	}
	c.dirtyMu.RUnlock()
	return out
}

func (c *ldqMountCore) Mkdir(ctx context.Context, rawRel string) error {
	if c.readOnly {
		return os.ErrPermission
	}
	rel := cleanMountRelPath(rawRel)
	if rel == "" {
		return os.ErrExist
	}
	parentRel := path.Dir(rel)
	if parentRel == "." {
		parentRel = ""
	}
	name := path.Base(rel)
	parentRemote, isVRoot, ok := c.mapper.MountRelToRemote(parentRel)
	if !ok {
		return os.ErrNotExist
	}
	if isVRoot {
		return os.ErrPermission
	}
	ent, err := c.ops.Mkdir(ctx, parentRemote, name)
	if err != nil {
		return mapCoreErrToOS(err)
	}
	childRemote, _, _ := c.mapper.MountRelToRemote(rel)
	if ent.Path == "" {
		ent.Path = childRemote
	}
	if ent.Name == "" {
		ent.Name = name
	}
	ent.IsDir = true
	c.InvalidateDir(parentRemote)
	c.putStatCache(ent.Path, ent, true)
	return nil
}

func (c *ldqMountCore) MkdirAll(ctx context.Context, rawRel string) error {
	if c.readOnly {
		return os.ErrPermission
	}
	parts := splitRelPath(cleanMountRelPath(rawRel))
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		ent, exists, err := c.StatRel(ctx, cur)
		if err != nil {
			return err
		}
		if exists {
			if !ent.IsDir {
				return errors.New("path component is not a directory")
			}
			continue
		}
		if err := c.Mkdir(ctx, cur); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func (c *ldqMountCore) Delete(ctx context.Context, rawRel string, mustBeEmptyDir bool) error {
	if c.readOnly {
		return os.ErrPermission
	}
	rel := cleanMountRelPath(rawRel)
	remotePath, isVRoot, ok := c.mapper.MountRelToRemote(rel)
	if !ok {
		return os.ErrNotExist
	}
	if isVRoot || c.mapper.IsWindowsDriveRoot(remotePath) {
		return os.ErrPermission
	}
	ent, exists, err := c.StatRemote(ctx, remotePath, false)
	if err != nil {
		return err
	}
	if !exists {
		return os.ErrNotExist
	}
	if mustBeEmptyDir && ent.IsDir {
		children, lErr := c.ListDir(ctx, remotePath, false)
		if lErr != nil {
			return lErr
		}
		if len(children) > 0 {
			return errors.New("directory not empty")
		}
	}
	if err := c.ops.Delete(ctx, []string{remotePath}); err != nil {
		return mapCoreErrToOS(err)
	}
	c.discardDirtyPath(remotePath)
	c.InvalidatePath(remotePath)
	if parent, _, ok := c.mapper.RemoteParentAndName(remotePath); ok {
		c.InvalidateDir(parent)
	}
	return nil
}

func (c *ldqMountCore) Move(ctx context.Context, rawOldRel, rawNewRel string) error {
	if c.readOnly {
		return os.ErrPermission
	}
	oldRel := cleanMountRelPath(rawOldRel)
	newRel := cleanMountRelPath(rawNewRel)
	oldRemote, oldVRoot, ok := c.mapper.MountRelToRemote(oldRel)
	if !ok {
		return os.ErrNotExist
	}
	newRemote, newVRoot, ok := c.mapper.MountRelToRemote(newRel)
	if !ok {
		return os.ErrInvalid
	}
	if oldVRoot || newVRoot || c.mapper.IsWindowsDriveRoot(oldRemote) || c.mapper.IsWindowsDriveRoot(newRemote) {
		return os.ErrPermission
	}
	if oldRemote == newRemote {
		return nil
	}
	_ = c.FlushDirtyPath(ctx, oldRemote)
	oldParent, _, _ := c.mapper.RemoteParentAndName(oldRemote)
	newParent, newName, _ := c.mapper.RemoteParentAndName(newRemote)

	ent, err := c.ops.Move(ctx, oldRemote, newRemote, true)
	if err != nil && strings.Contains(err.Error(), "未知文件操作") {
		if oldParent != newParent {
			return errors.New("对端版本不支持跨目录移动")
		}
		if existing, exists, sErr := c.StatRemote(ctx, newRemote, false); sErr == nil && exists && !existing.IsDir {
			_ = c.ops.Delete(ctx, []string{newRemote})
		}
		ent, err = c.ops.Rename(ctx, oldRemote, newName)
	}
	if err != nil {
		return mapCoreErrToOS(err)
	}
	c.InvalidatePath(oldRemote)
	c.InvalidatePath(newRemote)
	if oldParent != "" {
		c.InvalidateDir(oldParent)
	}
	if newParent != "" {
		c.InvalidateDir(newParent)
	}
	if ent.Path != "" {
		c.putStatCache(ent.Path, ent, true)
	}
	return nil
}

func (c *ldqMountCore) Truncate(ctx context.Context, rawRel string, size int64) error {
	if c.readOnly {
		return os.ErrPermission
	}
	if size < 0 {
		return os.ErrInvalid
	}
	rel := cleanMountRelPath(rawRel)
	remotePath, isVRoot, ok := c.mapper.MountRelToRemote(rel)
	if !ok || isVRoot {
		return os.ErrPermission
	}
	ent, err := c.ops.Truncate(ctx, remotePath, size)
	if err != nil && strings.Contains(err.Error(), "未知文件操作") && size == 0 {
		if destDir, fileName, ok := c.mapper.RemoteParentAndName(remotePath); ok {
			if _, pErr := c.ops.PushFromReader(ctx, destDir, fileName, 0, time.Now().UnixMilli(), strings.NewReader("")); pErr == nil {
				err = nil
				ent = FileEntry{Name: fileName, Path: remotePath, Size: 0, ModTimeMs: time.Now().UnixMilli()}
			}
		}
	}
	if err != nil {
		return mapCoreErrToOS(err)
	}
	c.InvalidatePath(remotePath)
	if ent.Path != "" {
		c.putStatCache(remotePath, ent, true)
	}
	return nil
}

func (c *ldqMountCore) SpaceSnapshot() (total, free uint64, ok bool) {
	c.rootsMu.Lock()
	roots := c.cachedRoots
	c.rootsMu.Unlock()
	return computeMountSpaceUsage(roots, c.mapper)
}

func (c *ldqMountCore) Statfs(ctx context.Context) (total, free uint64) {
	const defaultTotal = uint64(1024) * 1024 * 1024 * 1024
	roots, err := c.GetRoots(ctx)
	if err != nil {
		return defaultTotal, defaultTotal / 2
	}
	total, free, ok := computeMountSpaceUsage(roots, c.mapper)
	if !ok {
		return defaultTotal, defaultTotal / 2
	}
	return total, free
}

// ldqMountReadFile supports Read, ReadAt, Seek, and Close over chunked range reads or LRU disk cache.
type ldqMountReadFile struct {
	core       *ldqMountCore
	remotePath string
	size       int64
	modTimeMs  int64

	mu        sync.Mutex
	off       int64
	localFile *os.File
	releaseFn func()
	chunkOff  int64
	chunkData []byte
	chunkOK   bool
}

func (c *ldqMountCore) OpenReadFile(remotePath string, ent FileEntry) *ldqMountReadFile {
	return &ldqMountReadFile{
		core:       c,
		remotePath: remotePath,
		size:       ent.Size,
		modTimeMs:  ent.ModTimeMs,
	}
}

func (f *ldqMountReadFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	off := f.off
	f.mu.Unlock()
	n, err := f.ReadAt(p, off)
	if n > 0 {
		f.mu.Lock()
		f.off += int64(n)
		f.mu.Unlock()
	}
	return n, err
}

func (f *ldqMountReadFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, os.ErrInvalid
	}
	if len(p) == 0 {
		return 0, nil
	}
	if f.size <= 0 || off >= f.size {
		return 0, io.EOF
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.localFile != nil {
		return f.localFile.ReadAt(p, off)
	}
	if f.chunkOK && off >= f.chunkOff && off < f.chunkOff+int64(len(f.chunkData)) {
		n := copy(p, f.chunkData[off-f.chunkOff:])
		if off+int64(n) >= f.size && n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if f.size > mountFullCacheThreshold && f.core.rangeSupported.Load() >= 0 {
		chunkOff := (off / mountRangeChunkBytes) * mountRangeChunkBytes
		wantLen := int64(mountRangeChunkBytes)
		if int64(len(p)) > wantLen {
			wantLen = int64(len(p))
		}
		data, totalSz, modMs, applied, rErr := f.core.ops.PullRange(ctx, f.remotePath, chunkOff, wantLen)
		if rErr != nil {
			return 0, mapCoreErrToOS(rErr)
		}
		if totalSz >= 0 {
			f.size = totalSz
		}
		if modMs > 0 {
			f.modTimeMs = modMs
		}
		if applied {
			f.core.rangeSupported.CompareAndSwap(0, 1)
			f.chunkOff = chunkOff
			f.chunkData = data
			f.chunkOK = true
			if off >= f.chunkOff+int64(len(f.chunkData)) {
				return 0, io.EOF
			}
			n := copy(p, f.chunkData[off-f.chunkOff:])
			if off+int64(n) >= f.size && n < len(p) {
				return n, io.EOF
			}
			return n, nil
		}
		f.core.rangeSupported.Store(-1)
		if chunkOff == 0 && len(data) > 0 && off < int64(len(data)) {
			f.chunkOff = 0
			f.chunkData = data
			f.chunkOK = true
			n := copy(p, data[off:])
			if off+int64(n) >= f.size && n < len(p) {
				return n, io.EOF
			}
			return n, nil
		}
	}

	localPath, release, err := f.core.diskCache.Acquire(f.remotePath, f.size, f.modTimeMs, func(dst *os.File) (int64, int64, error) {
		return f.core.ops.PullToFile(ctx, f.remotePath, dst)
	})
	if err != nil {
		return 0, mapCoreErrToOS(err)
	}
	lf, oErr := os.Open(localPath)
	if oErr != nil {
		release()
		return 0, oErr
	}
	f.localFile = lf
	f.releaseFn = release
	return lf.ReadAt(p, off)
}

func (f *ldqMountReadFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = f.off + offset
	case io.SeekEnd:
		next = f.size + offset
	default:
		return 0, os.ErrInvalid
	}
	if next < 0 {
		return 0, os.ErrInvalid
	}
	f.off = next
	return next, nil
}

func (f *ldqMountReadFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.localFile != nil {
		_ = f.localFile.Close()
		f.localFile = nil
	}
	if f.releaseFn != nil {
		f.releaseFn()
		f.releaseFn = nil
	}
	f.chunkData = nil
	f.chunkOK = false
	return nil
}

// ldqMountWriteFile buffers writes in a local staging temp file and pushes atomically on Close.
type ldqMountWriteFile struct {
	core       *ldqMountCore
	remotePath string
	destDir    string
	fileName   string
	appendMode bool
	overlay    *coreDirtyInfo

	mu      sync.Mutex
	tmpFile *os.File
	tmpPath string
	off     int64
	size    int64
	modMs   int64
	dirty   bool
	closed  bool
}

func (c *ldqMountCore) OpenWriteFile(
	ctx context.Context,
	remotePath string,
	ent FileEntry,
	truncate, appendMode, isCreate bool,
) (*ldqMountWriteFile, error) {
	if c.readOnly {
		return nil, os.ErrPermission
	}
	destDir, fileName, ok := c.mapper.RemoteParentAndName(remotePath)
	if !ok {
		return nil, os.ErrInvalid
	}
	tmp, err := os.CreateTemp(c.diskCache.TempDir(), "stage-*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	var initSize int64
	initMod := ent.ModTimeMs
	if initMod <= 0 {
		initMod = time.Now().UnixMilli()
	}
	if !isCreate && !truncate && ent.Size > 0 {
		sz, modMs, pErr := c.ops.PullToFile(ctx, remotePath, tmp)
		if pErr != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return nil, mapCoreErrToOS(pErr)
		}
		initSize = sz
		if modMs > 0 {
			initMod = modMs
		}
	}
	startOff := int64(0)
	if appendMode {
		startOff = initSize
	}
	ov := &coreDirtyInfo{size: initSize, modTimeMs: initMod}
	wf := &ldqMountWriteFile{
		core:       c,
		remotePath: remotePath,
		destDir:    destDir,
		fileName:   fileName,
		appendMode: appendMode,
		overlay:    ov,
		tmpFile:    tmp,
		tmpPath:    tmpPath,
		off:        startOff,
		size:       initSize,
		modMs:      initMod,
		dirty:      isCreate || truncate,
	}
	ov.wf = wf
	c.dirtyMu.Lock()
	c.openDirty[remotePath] = ov
	c.dirtyMu.Unlock()
	if isCreate {
		c.InvalidateDir(destDir)
	}
	return wf, nil
}

func (w *ldqMountWriteFile) updateOverlayLocked() {
	if w.overlay != nil {
		w.overlay.mu.Lock()
		w.overlay.size = w.size
		w.overlay.modTimeMs = w.modMs
		w.overlay.mu.Unlock()
	}
}

func (w *ldqMountWriteFile) Read(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tmpFile == nil {
		return 0, os.ErrClosed
	}
	n, err := w.tmpFile.ReadAt(p, w.off)
	w.off += int64(n)
	return n, err
}

func (w *ldqMountWriteFile) ReadAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tmpFile == nil {
		return 0, os.ErrClosed
	}
	return w.tmpFile.ReadAt(p, off)
}

func (w *ldqMountWriteFile) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tmpFile == nil {
		return 0, os.ErrClosed
	}
	writeOff := w.off
	if w.appendMode {
		writeOff = w.size
	}
	n, err := w.tmpFile.WriteAt(p, writeOff)
	w.off = writeOff + int64(n)
	if w.off > w.size {
		w.size = w.off
	}
	if n > 0 {
		w.modMs = time.Now().UnixMilli()
		w.dirty = true
		w.updateOverlayLocked()
	}
	return n, err
}

func (w *ldqMountWriteFile) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, os.ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tmpFile == nil {
		return 0, os.ErrClosed
	}
	writeOff := off
	if w.appendMode {
		writeOff = w.size
	}
	n, err := w.tmpFile.WriteAt(p, writeOff)
	endOff := writeOff + int64(n)
	w.off = endOff
	if endOff > w.size {
		w.size = endOff
	}
	if n > 0 {
		w.modMs = time.Now().UnixMilli()
		w.dirty = true
		w.updateOverlayLocked()
	}
	return n, err
}

func (w *ldqMountWriteFile) Flush(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushLocked(ctx)
}

// FlushDirtyPath ensures any pending buffered write for remotePath (e.g. when WinFsp invokes
// Release asynchronously after CloseHandle) is flushed before a subsequent read or rename.
func (c *ldqMountCore) FlushDirtyPath(ctx context.Context, remotePath string) error {
	c.dirtyMu.RLock()
	ov := c.openDirty[remotePath]
	c.dirtyMu.RUnlock()
	if ov == nil || ov.wf == nil {
		return nil
	}
	return ov.wf.Flush(ctx)
}

func (c *ldqMountCore) discardDirtyPath(remotePath string) {
	c.dirtyMu.RLock()
	ov := c.openDirty[remotePath]
	c.dirtyMu.RUnlock()
	if ov == nil || ov.wf == nil {
		return
	}
	ov.wf.mu.Lock()
	ov.wf.dirty = false
	ov.wf.mu.Unlock()
}

func (w *ldqMountWriteFile) Seek(offset int64, whence int) (int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = w.off + offset
	case io.SeekEnd:
		next = w.size + offset
	default:
		return 0, os.ErrInvalid
	}
	if next < 0 {
		return 0, os.ErrInvalid
	}
	w.off = next
	return next, nil
}

func (w *ldqMountWriteFile) Truncate(size int64) error {
	if size < 0 {
		return os.ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tmpFile == nil {
		return os.ErrClosed
	}
	if err := w.tmpFile.Truncate(size); err != nil {
		return err
	}
	w.size = size
	if w.off > size {
		w.off = size
	}
	w.modMs = time.Now().UnixMilli()
	w.dirty = true
	w.updateOverlayLocked()
	return nil
}

func (w *ldqMountWriteFile) SizeAndMod() (int64, time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.size, time.UnixMilli(w.modMs)
}

func (w *ldqMountWriteFile) flushLocked(ctx context.Context) error {
	if !w.dirty || w.tmpFile == nil {
		return nil
	}
	if _, err := w.tmpFile.Seek(0, io.SeekStart); err != nil {
		return err
	}
	st, err := w.tmpFile.Stat()
	if err != nil {
		return err
	}
	size := st.Size()
	modMs := w.modMs
	if modMs <= 0 {
		modMs = time.Now().UnixMilli()
	}
	finalPath, err := w.core.ops.PushFromReader(ctx, w.destDir, w.fileName, size, modMs, w.tmpFile)
	if err != nil {
		return mapCoreErrToOS(err)
	}
	w.dirty = false
	w.size = size
	w.modMs = modMs
	w.updateOverlayLocked()
	rp := w.remotePath
	if finalPath != "" {
		rp = finalPath
	}
	w.core.InvalidatePath(w.remotePath)
	w.core.InvalidateDir(w.destDir)
	w.core.putStatCache(rp, FileEntry{Name: w.fileName, Path: rp, Size: size, ModTimeMs: modMs}, true)
	return nil
}

func (w *ldqMountWriteFile) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	flushErr := w.flushLocked(ctx)
	cancel()
	w.closed = true
	tmp := w.tmpFile
	tmpPath := w.tmpPath
	w.tmpFile = nil
	w.mu.Unlock()

	w.core.dirtyMu.Lock()
	if cur, ok := w.core.openDirty[w.remotePath]; ok && cur == w.overlay {
		delete(w.core.openDirty, w.remotePath)
	}
	w.core.dirtyMu.Unlock()

	if tmp != nil {
		_ = tmp.Close()
	}
	if tmpPath != "" {
		_ = os.Remove(tmpPath)
	}
	return flushErr
}

// initRemoteMountCore connects via reconnectingMountConnProvider, fetches remote roots, validates
// optional explicit RemotePath, and constructs a ready *ldqMountCore.
func initRemoteMountCore(ctx context.Context, opts ForegroundMountOptions) (*ldqMountCore, *reconnectingMountConnProvider, *mountDiskCache, FileRootsResponse, error) {
	peer := NormalizeHeadlessPeer(opts.Peer)
	diskCache, err := newMountDiskCache(opts.DiskCacheMaxMiB)
	if err != nil {
		return nil, nil, nil, FileRootsResponse{}, fmt.Errorf("初始化本地缓存目录失败: %w", err)
	}
	provider := newReconnectingMountConnProviderWithHooks(
		ctx,
		peer,
		opts.StateDir,
		opts.ModeOverride,
		opts.DisableOverlay,
		opts.BindIP,
		opts.AcquireSession,
		opts.ReleaseSession,
		opts.InvalidateSession,
	)
	if opts.OnStatusFn != nil {
		opts.OnStatusFn(provider.Status)
	}

	initCtx, initCancel := context.WithTimeout(ctx, 25*time.Second)
	defer initCancel()

	conn, err := provider.Conn(initCtx)
	if err != nil {
		provider.Close()
		diskCache.Close()
		return nil, nil, nil, FileRootsResponse{}, fmt.Errorf("连接「%s」失败: %w", peer.Name, err)
	}
	roots, err := RemoteFileRootsOnConn(initCtx, conn)
	if err != nil {
		provider.Close()
		diskCache.Close()
		return nil, nil, nil, FileRootsResponse{}, fmt.Errorf("获取「%s」远端文件系统根目录失败: %w", peer.Name, err)
	}

	core := newLDQMountCore(peer.Name, &quicMountFileOps{provider: provider}, roots, opts.RemotePath, opts.ReadOnly, opts.CacheTTL, diskCache)
	if opts.OnSpaceFn != nil {
		opts.OnSpaceFn(core.SpaceSnapshot)
	}
	if strings.TrimSpace(opts.RemotePath) != "" {
		targetRemote, isVRoot, ok := core.mapper.MountRelToRemote("")
		if !ok {
			provider.Close()
			diskCache.Close()
			return nil, nil, nil, FileRootsResponse{}, fmt.Errorf("无效的远端目录路径: %q", opts.RemotePath)
		}
		if !isVRoot {
			ent, exists, sErr := core.StatRemote(initCtx, targetRemote, false)
			if sErr != nil {
				provider.Close()
				diskCache.Close()
				return nil, nil, nil, FileRootsResponse{}, fmt.Errorf("检查远端目录 %s 失败: %w", targetRemote, sErr)
			}
			if !exists {
				provider.Close()
				diskCache.Close()
				return nil, nil, nil, FileRootsResponse{}, fmt.Errorf("远端目录不存在: %s", targetRemote)
			}
			if !ent.IsDir {
				provider.Close()
				diskCache.Close()
				return nil, nil, nil, FileRootsResponse{}, fmt.Errorf("远端路径不是目录: %s", targetRemote)
			}
		}
	}
	return core, provider, diskCache, roots, nil
}
