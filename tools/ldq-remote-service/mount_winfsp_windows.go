//go:build windows

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/winfsp/cgofuse/fuse"
)

var errWinFspUnavailable = errors.New("winfsp unavailable")

func formatWinFspVolumeLabel(peerName string) string {
	raw := formatWindowsDriveLabel(peerName)
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.IsControl(r) {
			continue
		}
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|', ',':
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " -.")
	if out == "" {
		out = "LDQ远程磁盘"
	}
	runes := []rune(out)
	if len(runes) > 32 {
		out = strings.TrimRight(string(runes[:32]), " -.")
		if out == "" {
			out = "LDQ远程磁盘"
		}
	}
	return out
}

func mapOSErrToFuseErr(err error) int {
	if err == nil {
		return 0
	}
	err = mapCoreErrToOS(err)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return -fuse.ENOENT
	case errors.Is(err, os.ErrPermission):
		return -fuse.EACCES
	case errors.Is(err, os.ErrExist):
		return -fuse.EEXIST
	case errors.Is(err, os.ErrInvalid):
		return -fuse.EINVAL
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "not empty") || strings.Contains(msg, "非空"):
		return -fuse.ENOTEMPTY
	case strings.Contains(msg, "is a directory"):
		return -fuse.EISDIR
	case strings.Contains(msg, "not a directory"):
		return -fuse.ENOTDIR
	default:
		return -fuse.EIO
	}
}

func fillFuseStat(stat *fuse.Stat_t, ent FileEntry, readOnly bool) {
	if stat == nil {
		return
	}
	var mode uint32
	var nlink uint32
	var size int64
	if ent.IsDir {
		if readOnly {
			mode = fuse.S_IFDIR | 0o555
		} else {
			mode = fuse.S_IFDIR | 0o755
		}
		nlink = 2
		size = 0
	} else {
		if readOnly {
			mode = fuse.S_IFREG | 0o444
		} else {
			mode = fuse.S_IFREG | 0o644
		}
		nlink = 1
		size = ent.Size
		if size < 0 {
			size = 0
		}
	}
	mt := time.Now()
	if ent.ModTimeMs > 0 {
		mt = time.UnixMilli(ent.ModTimeMs)
	}
	ts := fuse.NewTimespec(mt)
	stat.Mode = mode
	stat.Nlink = nlink
	stat.Size = size
	stat.Atim = ts
	stat.Mtim = ts
	stat.Ctim = ts
	stat.Birthtim = ts
	stat.Blksize = 4096
	stat.Blocks = (size + 511) / 512
}

type winFspHandle struct {
	rel   string
	ent   FileEntry
	isDir bool
	rf    *ldqMountReadFile
	wf    *ldqMountWriteFile
}

type ldqWinFspFS struct {
	fuse.FileSystemBase
	core     *ldqMountCore
	initOnce sync.Once
	initCh   chan struct{}

	mu      sync.Mutex
	nextFH  uint64
	handles map[uint64]*winFspHandle
}

func newLDQWinFspFS(core *ldqMountCore) *ldqWinFspFS {
	return &ldqWinFspFS{
		core:    core,
		initCh:  make(chan struct{}),
		nextFH:  1,
		handles: make(map[uint64]*winFspHandle),
	}
}

func (fs *ldqWinFspFS) putHandle(h *winFspHandle) uint64 {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fh := fs.nextFH
	fs.nextFH++
	fs.handles[fh] = h
	return fh
}

func (fs *ldqWinFspFS) getHandle(fh uint64) *winFspHandle {
	if fh == ^uint64(0) || fh == 0 {
		return nil
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.handles[fh]
}

func (fs *ldqWinFspFS) takeHandle(fh uint64) *winFspHandle {
	if fh == ^uint64(0) || fh == 0 {
		return nil
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	h := fs.handles[fh]
	delete(fs.handles, fh)
	return h
}

func (fs *ldqWinFspFS) closeAllHandles() {
	fs.mu.Lock()
	pending := make([]*winFspHandle, 0, len(fs.handles))
	for fh, h := range fs.handles {
		if h != nil {
			pending = append(pending, h)
		}
		delete(fs.handles, fh)
	}
	fs.mu.Unlock()
	for _, h := range pending {
		if h.wf != nil {
			_ = h.wf.Close()
		}
		if h.rf != nil {
			_ = h.rf.Close()
		}
	}
}

func (fs *ldqWinFspFS) Init() {
	fs.initOnce.Do(func() {
		close(fs.initCh)
	})
}

func (fs *ldqWinFspFS) Destroy() {
	fs.closeAllHandles()
}

func (fs *ldqWinFspFS) Statfs(_ string, stat *fuse.Statfs_t) int {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	total, free := fs.core.Statfs(ctx)
	const blkSize = uint64(4096)
	stat.Bsize = blkSize
	stat.Frsize = blkSize
	stat.Blocks = total / blkSize
	freeBlocks := free / blkSize
	stat.Bfree = freeBlocks
	stat.Bavail = freeBlocks
	stat.Files = 1_000_000
	stat.Ffree = 500_000
	stat.Favail = 500_000
	stat.Namemax = 255
	return 0
}

func (fs *ldqWinFspFS) Getattr(rawPath string, stat *fuse.Stat_t, fh uint64) int {
	if h := fs.getHandle(fh); h != nil && h.wf != nil {
		sz, mt := h.wf.SizeAndMod()
		ent := h.ent
		ent.IsDir = false
		ent.Size = sz
		ent.ModTimeMs = mt.UnixMilli()
		fillFuseStat(stat, ent, fs.core.readOnly || ent.ReadOnly)
		return 0
	}
	rel := cleanMountRelPath(rawPath)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ent, exists, err := fs.core.StatRel(ctx, rel)
	if err != nil {
		return mapOSErrToFuseErr(err)
	}
	if !exists {
		return -fuse.ENOENT
	}
	fillFuseStat(stat, ent, fs.core.readOnly || ent.ReadOnly)
	return 0
}

func (fs *ldqWinFspFS) Access(rawPath string, mask uint32) int {
	const wOK = 2
	if (mask&wOK) != 0 && fs.core.readOnly {
		return -fuse.EACCES
	}
	rel := cleanMountRelPath(rawPath)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ent, exists, err := fs.core.StatRel(ctx, rel)
	if err != nil {
		return mapOSErrToFuseErr(err)
	}
	if !exists {
		return -fuse.ENOENT
	}
	if (mask&wOK) != 0 && ent.ReadOnly {
		return -fuse.EACCES
	}
	return 0
}

func (fs *ldqWinFspFS) Opendir(rawPath string) (int, uint64) {
	rel := cleanMountRelPath(rawPath)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ent, exists, err := fs.core.StatRel(ctx, rel)
	if err != nil {
		return mapOSErrToFuseErr(err), ^uint64(0)
	}
	if !exists {
		return -fuse.ENOENT, ^uint64(0)
	}
	if !ent.IsDir {
		return -fuse.ENOTDIR, ^uint64(0)
	}
	fh := fs.putHandle(&winFspHandle{rel: rel, ent: ent, isDir: true})
	return 0, fh
}

func (fs *ldqWinFspFS) Readdir(rawPath string, fill func(name string, stat *fuse.Stat_t, ofst int64) bool, _ int64, fh uint64) int {
	rel := cleanMountRelPath(rawPath)
	var selfEnt FileEntry
	if h := fs.getHandle(fh); h != nil && h.isDir {
		selfEnt = h.ent
		rel = h.rel
	} else {
		selfEnt = FileEntry{IsDir: true, ModTimeMs: time.Now().UnixMilli()}
	}
	var selfStat fuse.Stat_t
	fillFuseStat(&selfStat, selfEnt, fs.core.readOnly || selfEnt.ReadOnly)
	if !fill(".", &selfStat, 0) {
		return 0
	}
	if !fill("..", nil, 0) {
		return 0
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	entries, err := fs.core.ListDirRel(ctx, rel)
	cancel()
	if err != nil {
		return mapOSErrToFuseErr(err)
	}
	for _, e := range entries {
		var childStat fuse.Stat_t
		fillFuseStat(&childStat, e, fs.core.readOnly || e.ReadOnly)
		if !fill(e.Name, &childStat, 0) {
			break
		}
	}
	return 0
}

func (fs *ldqWinFspFS) Releasedir(_ string, fh uint64) int {
	fs.takeHandle(fh)
	return 0
}

func (fs *ldqWinFspFS) openFileInternal(rawPath string, flags int, forceCreate bool) (int, uint64) {
	rel := cleanMountRelPath(rawPath)
	remotePath, isVRoot, ok := fs.core.mapper.MountRelToRemote(rel)
	if !ok {
		return -fuse.ENOENT, ^uint64(0)
	}
	accMode := flags & fuse.O_ACCMODE
	wantWrite := forceCreate || accMode == fuse.O_WRONLY || accMode == fuse.O_RDWR ||
		(flags&fuse.O_CREAT) != 0 || (flags&fuse.O_TRUNC) != 0 || (flags&fuse.O_APPEND) != 0
	if wantWrite && fs.core.readOnly {
		return -fuse.EACCES, ^uint64(0)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ent, exists, err := fs.core.StatRemote(ctx, remotePath, isVRoot)
	if err != nil {
		return mapOSErrToFuseErr(err), ^uint64(0)
	}

	if wantWrite {
		if isVRoot {
			return -fuse.EACCES, ^uint64(0)
		}
		if exists && ent.IsDir {
			return -fuse.EISDIR, ^uint64(0)
		}
		isCreate := !exists
		if isCreate && !forceCreate && (flags&fuse.O_CREAT) == 0 {
			return -fuse.ENOENT, ^uint64(0)
		}
		if exists && (flags&fuse.O_CREAT) != 0 && (flags&fuse.O_EXCL) != 0 {
			return -fuse.EEXIST, ^uint64(0)
		}
		if isCreate {
			ent = FileEntry{
				Name:      path.Base(rel),
				Path:      remotePath,
				ModTimeMs: time.Now().UnixMilli(),
			}
		}
		wf, wErr := fs.core.OpenWriteFile(ctx, remotePath, ent, (flags&fuse.O_TRUNC) != 0, (flags&fuse.O_APPEND) != 0, isCreate)
		if wErr != nil {
			return mapOSErrToFuseErr(wErr), ^uint64(0)
		}
		fh := fs.putHandle(&winFspHandle{rel: rel, ent: ent, wf: wf})
		return 0, fh
	}

	if !exists {
		return -fuse.ENOENT, ^uint64(0)
	}
	if ent.IsDir {
		return -fuse.EISDIR, ^uint64(0)
	}
	// If a writer handle is still finishing async Release, flush it first so reads never see ENOENT or stale data.
	if fErr := fs.core.FlushDirtyPath(ctx, remotePath); fErr != nil {
		return mapOSErrToFuseErr(fErr), ^uint64(0)
	}
	ent, exists, err = fs.core.StatRemote(ctx, remotePath, false)
	if err != nil {
		return mapOSErrToFuseErr(err), ^uint64(0)
	}
	if !exists {
		return -fuse.ENOENT, ^uint64(0)
	}
	fh := fs.putHandle(&winFspHandle{rel: rel, ent: ent, rf: fs.core.OpenReadFile(remotePath, ent)})
	return 0, fh
}

func (fs *ldqWinFspFS) Create(rawPath string, flags int, _ uint32) (int, uint64) {
	return fs.openFileInternal(rawPath, flags|fuse.O_CREAT, true)
}

func (fs *ldqWinFspFS) Open(rawPath string, flags int) (int, uint64) {
	return fs.openFileInternal(rawPath, flags, false)
}

func (fs *ldqWinFspFS) Read(_ string, buff []byte, ofst int64, fh uint64) int {
	h := fs.getHandle(fh)
	if h == nil {
		return -fuse.EBADF
	}
	if h.isDir {
		return -fuse.EISDIR
	}
	var (
		n   int
		err error
	)
	if h.wf != nil {
		n, err = h.wf.ReadAt(buff, ofst)
	} else if h.rf != nil {
		n, err = h.rf.ReadAt(buff, ofst)
	} else {
		return -fuse.EBADF
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return mapOSErrToFuseErr(err)
	}
	return n
}

func (fs *ldqWinFspFS) Write(_ string, buff []byte, ofst int64, fh uint64) int {
	h := fs.getHandle(fh)
	if h == nil || h.wf == nil {
		if fs.core.readOnly {
			return -fuse.EACCES
		}
		return -fuse.EBADF
	}
	n, err := h.wf.WriteAt(buff, ofst)
	if err != nil {
		return mapOSErrToFuseErr(err)
	}
	return n
}

func (fs *ldqWinFspFS) Truncate(rawPath string, size int64, fh uint64) int {
	if fs.core.readOnly {
		return -fuse.EACCES
	}
	if h := fs.getHandle(fh); h != nil && h.wf != nil {
		if err := h.wf.Truncate(size); err != nil {
			return mapOSErrToFuseErr(err)
		}
		return 0
	}
	rel := cleanMountRelPath(rawPath)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := fs.core.Truncate(ctx, rel, size); err != nil {
		return mapOSErrToFuseErr(err)
	}
	return 0
}

func (fs *ldqWinFspFS) Flush(_ string, fh uint64) int {
	h := fs.getHandle(fh)
	if h == nil || h.wf == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := h.wf.Flush(ctx); err != nil {
		return mapOSErrToFuseErr(err)
	}
	return 0
}

func (fs *ldqWinFspFS) Fsync(rawPath string, _ bool, fh uint64) int {
	return fs.Flush(rawPath, fh)
}

func (fs *ldqWinFspFS) Release(_ string, fh uint64) int {
	h := fs.takeHandle(fh)
	if h == nil {
		return 0
	}
	if h.wf != nil {
		if err := h.wf.Close(); err != nil {
			return mapOSErrToFuseErr(err)
		}
	}
	if h.rf != nil {
		_ = h.rf.Close()
	}
	return 0
}

func (fs *ldqWinFspFS) Mkdir(rawPath string, _ uint32) int {
	rel := cleanMountRelPath(rawPath)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := fs.core.Mkdir(ctx, rel); err != nil {
		return mapOSErrToFuseErr(err)
	}
	return 0
}

func (fs *ldqWinFspFS) Unlink(rawPath string) int {
	rel := cleanMountRelPath(rawPath)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := fs.core.Delete(ctx, rel, false); err != nil {
		return mapOSErrToFuseErr(err)
	}
	return 0
}

func (fs *ldqWinFspFS) Rmdir(rawPath string) int {
	rel := cleanMountRelPath(rawPath)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := fs.core.Delete(ctx, rel, true); err != nil {
		return mapOSErrToFuseErr(err)
	}
	return 0
}

func (fs *ldqWinFspFS) Rename(oldPath, newPath string) int {
	oldRel := cleanMountRelPath(oldPath)
	newRel := cleanMountRelPath(newPath)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := fs.core.Move(ctx, oldRel, newRel); err != nil {
		return mapOSErrToFuseErr(err)
	}
	return 0
}

func (fs *ldqWinFspFS) Chmod(_ string, _ uint32) int {
	if fs.core.readOnly {
		return -fuse.EACCES
	}
	return 0
}

func (fs *ldqWinFspFS) Chown(_ string, _ uint32, _ uint32) int {
	if fs.core.readOnly {
		return -fuse.EACCES
	}
	return 0
}

func (fs *ldqWinFspFS) Utimens(_ string, _ []fuse.Timespec) int {
	if fs.core.readOnly {
		return -fuse.EACCES
	}
	return 0
}

func buildWinFspMountOptions(peerName string, readOnly bool, cacheTTL time.Duration) []string {
	cacheSec := int(cacheTTL.Seconds())
	if cacheSec <= 0 {
		cacheSec = int(mountDefaultCacheTTL.Seconds())
	}
	if cacheSec <= 0 {
		cacheSec = 3
	}
	volLabel := formatWinFspVolumeLabel(peerName)
	fuseOpts := []string{
		"-o", "volname=" + volLabel,
		"-o", "ExactFileSystemName=LDQRemote",
		"-o", "uid=-1",
		"-o", "gid=-1",
		"-o", fmt.Sprintf("attr_timeout=%d", cacheSec),
		"-o", fmt.Sprintf("entry_timeout=%d", cacheSec),
	}
	if readOnly {
		fuseOpts = append(fuseOpts, "-o", "ro")
	}
	return fuseOpts
}

func mountWinFspCore(ctx context.Context, core *ldqMountCore, roots FileRootsResponse, drive string, opts ForegroundMountOptions) error {
	fs := newLDQWinFspFS(core)
	defer fs.closeAllHandles()

	host := fuse.NewFileSystemHost(fs)
	host.SetCapReaddirPlus(true)
	if strings.EqualFold(strings.TrimSpace(roots.OS), "windows") {
		host.SetCapCaseInsensitive(true)
	}
	fuseOpts := buildWinFspMountOptions(core.peerName, opts.ReadOnly, core.cacheTTL)

	type mountOutcome struct {
		ok         bool
		panicErr   error
		unavailErr bool
	}
	mountDone := make(chan mountOutcome, 1)
	go func() {
		var out mountOutcome
		defer func() {
			if r := recover(); r != nil {
				msg := fmt.Sprint(r)
				if strings.Contains(strings.ToLower(msg), "cannot find winfsp") {
					out.unavailErr = true
					out.panicErr = fmt.Errorf("%w: %s", errWinFspUnavailable, msg)
				} else {
					out.panicErr = fmt.Errorf("WinFsp 挂载异常: %s", msg)
				}
			}
			mountDone <- out
		}()
		out.ok = host.Mount(drive, fuseOpts)
	}()

	waitUnmount := func() {
		_ = host.Unmount()
		select {
		case <-mountDone:
		case <-time.After(6 * time.Second):
			log.Printf("[mount] ⚠️ 等待 WinFsp 卸载盘符 %s 超时", drive)
		}
	}

	// Wait until Init() fires, mount exits early, or context is canceled.
	select {
	case <-fs.initCh:
	case out := <-mountDone:
		if out.panicErr != nil {
			return out.panicErr
		}
		return fmt.Errorf("WinFsp 挂载盘符 %s 失败（请检查盘符是否已被占用或 WinFsp 服务是否正常）", drive)
	case <-ctx.Done():
		if opts.OnUnmounting != nil {
			opts.OnUnmounting()
		}
		select {
		case <-fs.initCh:
			waitUnmount()
		case <-mountDone:
		case <-time.After(3 * time.Second):
		}
		if opts.OnUnmounted != nil {
			opts.OnUnmounted(false)
		}
		return nil
	}

	// Poll briefly until the mounted drive root is accessible before signaling OnReady.
	driveRoot := strings.TrimRight(drive, `\/`) + `\`
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(driveRoot); err == nil {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case out := <-mountDone:
			if out.panicErr != nil {
				return out.panicErr
			}
			return fmt.Errorf("WinFsp 挂载盘符 %s 失败（请检查盘符是否已被占用或 WinFsp 服务是否正常）", drive)
		case <-ctx.Done():
			if opts.OnUnmounting != nil {
				opts.OnUnmounting()
			}
			waitUnmount()
			if opts.OnUnmounted != nil {
				opts.OnUnmounted(false)
			}
			return nil
		case <-time.After(50 * time.Millisecond):
		}
	}

	notifyExplorerDriveUpdated(drive)
	if opts.OnReady != nil {
		var drives []string
		for _, d := range core.mapper.DriveEntriesFromRoots(roots) {
			drives = append(drives, d.Name)
		}
		opts.OnReady(ForegroundMountReadyInfo{
			PeerName:   core.peerName,
			MountPoint: drive,
			RemoteOS:   roots.OS,
			RemoteRoot: core.mapper.DisplayRoot(),
			Backend:    "winfsp",
			ReadOnly:   opts.ReadOnly,
			Drives:     drives,
		})
	}

	select {
	case <-ctx.Done():
		if opts.OnUnmounting != nil {
			opts.OnUnmounting()
		}
		waitUnmount()
		if opts.OnUnmounted != nil {
			opts.OnUnmounted(false)
		}
		return nil
	case out := <-mountDone:
		if out.panicErr != nil {
			return out.panicErr
		}
		if !out.ok {
			return fmt.Errorf("WinFsp 挂载盘符 %s 异常退出", drive)
		}
		if opts.OnUnmounted != nil {
			opts.OnUnmounted(false)
		}
		return nil
	}
}
