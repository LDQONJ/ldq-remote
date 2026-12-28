//go:build linux

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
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

type dirtyOverlayInfo struct {
	mu        sync.Mutex
	size      int64
	modTimeMs int64
	handle    *ldqWriteHandle
}

// ldqMountFS implements a pure-Go Linux FUSE filesystem backed by LDQ FileTransfer QUIC streams.
type ldqMountFS struct {
	peerName  string
	provider  mountConnProvider
	mapper    *remotePathMapper
	readOnly  bool
	cacheTTL  time.Duration
	negTTL    time.Duration
	uid       uint32
	gid       uint32
	diskCache *mountDiskCache

	// 0 = unknown, 1 = supported, -1 = legacy full-stream host
	rangeSupported atomic.Int32

	rootsMu        sync.Mutex
	cachedRoots    FileRootsResponse
	rootsExpiresAt time.Time

	cacheMu   sync.RWMutex
	dirCache  map[string]cachedDirListing
	statCache map[string]cachedStatEntry

	dirtyMu   sync.RWMutex
	openDirty map[string]*dirtyOverlayInfo
}

func newLDQMountFS(
	peerName string,
	provider mountConnProvider,
	roots FileRootsResponse,
	explicitRemotePath string,
	readOnly bool,
	cacheTTL time.Duration,
	diskCache *mountDiskCache,
) *ldqMountFS {
	if cacheTTL <= 0 {
		cacheTTL = mountDefaultCacheTTL
	}
	negTTL := mountDefaultNegTTL
	if negTTL > cacheTTL {
		negTTL = cacheTTL
	}
	return &ldqMountFS{
		peerName:       peerName,
		provider:       provider,
		mapper:         newRemotePathMapper(roots, explicitRemotePath),
		readOnly:       readOnly,
		cacheTTL:       cacheTTL,
		negTTL:         negTTL,
		uid:            uint32(os.Getuid()),
		gid:            uint32(os.Getgid()),
		diskCache:      diskCache,
		cachedRoots:    roots,
		rootsExpiresAt: time.Now().Add(cacheTTL),
		dirCache:       make(map[string]cachedDirListing),
		statCache:      make(map[string]cachedStatEntry),
		openDirty:      make(map[string]*dirtyOverlayInfo),
	}
}

func (f *ldqMountFS) getRoots(ctx context.Context) (FileRootsResponse, error) {
	now := time.Now()
	f.rootsMu.Lock()
	if now.Before(f.rootsExpiresAt) && f.cachedRoots.OS != "" {
		r := f.cachedRoots
		f.rootsMu.Unlock()
		return r, nil
	}
	f.rootsMu.Unlock()

	conn, err := f.provider.Conn(ctx)
	if err != nil {
		// Fall back to stale cached roots on transient reconnects so root listing stays alive.
		f.rootsMu.Lock()
		r := f.cachedRoots
		f.rootsMu.Unlock()
		if r.OS != "" {
			return r, nil
		}
		return FileRootsResponse{}, err
	}
	roots, err := RemoteFileRootsOnConn(ctx, conn)
	if err != nil {
		f.rootsMu.Lock()
		r := f.cachedRoots
		f.rootsMu.Unlock()
		if r.OS != "" {
			return r, nil
		}
		return FileRootsResponse{}, err
	}
	f.rootsMu.Lock()
	f.cachedRoots = roots
	f.rootsExpiresAt = time.Now().Add(f.cacheTTL * 2)
	f.rootsMu.Unlock()
	return roots, nil
}

func (f *ldqMountFS) invalidateDir(remoteDir string) {
	f.cacheMu.Lock()
	delete(f.dirCache, remoteDir)
	f.cacheMu.Unlock()
}

func (f *ldqMountFS) invalidatePath(remotePath string) {
	f.cacheMu.Lock()
	delete(f.statCache, remotePath)
	delete(f.dirCache, remotePath)
	if parent, _, ok := f.mapper.RemoteParentAndName(remotePath); ok {
		delete(f.dirCache, parent)
	}
	f.cacheMu.Unlock()
	f.diskCache.InvalidatePath(remotePath)
}

func (f *ldqMountFS) putStatCache(remotePath string, ent FileEntry, exists bool) {
	ttl := f.cacheTTL
	if !exists {
		ttl = f.negTTL
	}
	f.cacheMu.Lock()
	f.statCache[remotePath] = cachedStatEntry{
		entry:     ent,
		exists:    exists,
		expiresAt: time.Now().Add(ttl),
	}
	f.cacheMu.Unlock()
}

func (f *ldqMountFS) listDir(ctx context.Context, remoteDir string, isVirtualRoot bool) ([]FileEntry, error) {
	if isVirtualRoot {
		roots, err := f.getRoots(ctx)
		if err != nil {
			return nil, err
		}
		drives := f.mapper.DriveEntriesFromRoots(roots)
		f.cacheMu.Lock()
		now := time.Now()
		for _, d := range drives {
			f.statCache[d.Path] = cachedStatEntry{entry: d, exists: true, expiresAt: now.Add(f.cacheTTL)}
		}
		f.cacheMu.Unlock()
		return drives, nil
	}

	now := time.Now()
	f.cacheMu.RLock()
	if cd, ok := f.dirCache[remoteDir]; ok && now.Before(cd.expiresAt) {
		out := append([]FileEntry(nil), cd.ordered...)
		f.cacheMu.RUnlock()
		return f.mergeDirtyOverlaysIntoList(remoteDir, out), nil
	}
	f.cacheMu.RUnlock()

	conn, err := f.provider.Conn(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := RemoteListDirOnConn(ctx, conn, remoteDir, true)
	if err != nil {
		return nil, err
	}
	if resp.PermissionDenied {
		return nil, fmt.Errorf("%w: %s", ErrFilePermissionDenied, resp.PermissionHint)
	}

	exp := time.Now().Add(f.cacheTTL)
	byName := make(map[string]FileEntry, len(resp.Entries))
	ordered := make([]FileEntry, 0, len(resp.Entries))
	f.cacheMu.Lock()
	for _, e := range resp.Entries {
		if e.Name == "" || e.Name == "." || e.Name == ".." {
			continue
		}
		byName[e.Name] = e
		ordered = append(ordered, e)
		if e.Path != "" {
			f.statCache[e.Path] = cachedStatEntry{
				entry:     e,
				exists:    true,
				expiresAt: exp,
			}
		}
	}
	f.dirCache[remoteDir] = cachedDirListing{
		ordered:   ordered,
		byName:    byName,
		expiresAt: exp,
	}
	f.cacheMu.Unlock()

	return f.mergeDirtyOverlaysIntoList(remoteDir, ordered), nil
}

func (f *ldqMountFS) mergeDirtyOverlaysIntoList(remoteDir string, entries []FileEntry) []FileEntry {
	f.dirtyMu.RLock()
	if len(f.openDirty) == 0 {
		f.dirtyMu.RUnlock()
		return entries
	}
	out := append([]FileEntry(nil), entries...)
	byPath := make(map[string]int, len(out))
	for i, e := range out {
		byPath[e.Path] = i
	}
	for rp, ov := range f.openDirty {
		parent, name, ok := f.mapper.RemoteParentAndName(rp)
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
			out = append(out, FileEntry{
				Name:      name,
				Path:      rp,
				IsDir:     false,
				Size:      sz,
				ModTimeMs: mt,
			})
		}
	}
	f.dirtyMu.RUnlock()
	return out
}

func (f *ldqMountFS) statRemote(ctx context.Context, remotePath string, isVirtualRoot bool) (FileEntry, bool, error) {
	if isVirtualRoot {
		return FileEntry{Name: f.peerName, Path: "", IsDir: true, IsDrive: true}, true, nil
	}

	// Check live open dirty write handles first so stat/fstat reflects unflushed writes immediately.
	f.dirtyMu.RLock()
	if ov, ok := f.openDirty[remotePath]; ok && ov != nil {
		ov.mu.Lock()
		sz, mt := ov.size, ov.modTimeMs
		ov.mu.Unlock()
		f.dirtyMu.RUnlock()
		_, name, _ := f.mapper.RemoteParentAndName(remotePath)
		return FileEntry{
			Name:      name,
			Path:      remotePath,
			IsDir:     false,
			Size:      sz,
			ModTimeMs: mt,
		}, true, nil
	}
	f.dirtyMu.RUnlock()

	now := time.Now()
	f.cacheMu.RLock()
	if cs, ok := f.statCache[remotePath]; ok && now.Before(cs.expiresAt) {
		f.cacheMu.RUnlock()
		return cs.entry, cs.exists, nil
	}
	// If parent dir listing is still warm and doesn't contain this entry, answer ENOENT without an RPC.
	if parent, name, ok := f.mapper.RemoteParentAndName(remotePath); ok {
		if cd, hasParent := f.dirCache[parent]; hasParent && now.Before(cd.expiresAt) {
			if ent, found := cd.byName[name]; found {
				f.cacheMu.RUnlock()
				return ent, true, nil
			}
			// On Windows, fallback to case-insensitive match inside warm parent listing.
			if f.mapper.remoteOS == "windows" {
				for _, cand := range cd.ordered {
					if strings.EqualFold(cand.Name, name) {
						f.cacheMu.RUnlock()
						return cand, true, nil
					}
				}
			}
			f.cacheMu.RUnlock()
			return FileEntry{}, false, nil
		}
	}
	f.cacheMu.RUnlock()

	if f.mapper.IsWindowsDriveRoot(remotePath) {
		roots, err := f.getRoots(ctx)
		if err != nil {
			return FileEntry{}, false, err
		}
		for _, d := range f.mapper.DriveEntriesFromRoots(roots) {
			if strings.EqualFold(d.Path, remotePath) {
				f.putStatCache(remotePath, d, true)
				return d, true, nil
			}
		}
		f.putStatCache(remotePath, FileEntry{}, false)
		return FileEntry{}, false, nil
	}

	conn, err := f.provider.Conn(ctx)
	if err != nil {
		return FileEntry{}, false, err
	}
	ent, err := RemoteStatPathOnConn(ctx, conn, remotePath)
	if err != nil {
		if isRemoteNotExistErr(err) {
			f.putStatCache(remotePath, FileEntry{}, false)
			return FileEntry{}, false, nil
		}
		return FileEntry{}, false, err
	}
	f.putStatCache(remotePath, ent, true)
	return ent, true, nil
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

func mapRemoteErrToErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) {
		return syscall.EINTR
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return syscall.ETIMEDOUT
	}
	if IsFilePermissionDenied(err) || isPermissionError(err) {
		return syscall.EACCES
	}
	if isRemoteNotExistErr(err) {
		return syscall.ENOENT
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "已存在") || strings.Contains(msg, "already exists") || strings.Contains(msg, "file exists"):
		return syscall.EEXIST
	case strings.Contains(msg, "not empty") || strings.Contains(msg, "directory not empty") || strings.Contains(msg, "目录不是空的"):
		return syscall.ENOTEMPTY
	case strings.Contains(msg, "is a directory"):
		return syscall.EISDIR
	case strings.Contains(msg, "not a directory"):
		return syscall.ENOTDIR
	case strings.Contains(msg, "拒绝删除根目录") || strings.Contains(msg, "不支持重命名") || strings.Contains(msg, "不支持移动"):
		return syscall.EPERM
	case strings.Contains(msg, "只读") || strings.Contains(msg, "read-only"):
		return syscall.EROFS
	default:
		return syscall.EIO
	}
}

func (f *ldqMountFS) fillAttr(relPath string, ent FileEntry, out *fuse.Attr) {
	out.Ino = hashMountRelToIno(relPath)
	out.Uid = f.uid
	out.Gid = f.gid
	out.Blksize = 4096
	if ent.IsDir {
		mode := uint32(0o755)
		if f.readOnly || ent.ReadOnly {
			mode = 0o555
		}
		out.Mode = fuse.S_IFDIR | mode
		out.Nlink = 2
		out.Size = 4096
		out.Blocks = 8
	} else {
		mode := uint32(0o644)
		if f.readOnly || ent.ReadOnly {
			mode = 0o444
		}
		out.Mode = fuse.S_IFREG | mode
		out.Nlink = 1
		sz := ent.Size
		if sz < 0 {
			sz = 0
		}
		out.Size = uint64(sz)
		out.Blocks = (out.Size + 511) / 512
	}
	ts := time.Now()
	if ent.ModTimeMs > 0 {
		ts = time.UnixMilli(ent.ModTimeMs)
	}
	out.SetTimes(&ts, &ts, &ts)
}

// ldqMountNode represents a directory or regular file inside the FUSE tree.
// Paths are derived dynamically via Inode.Path(nil) so Rename never leaves stale path strings.
type ldqMountNode struct {
	fs.Inode
	fs *ldqMountFS
}

var (
	_ fs.NodeLookuper  = (*ldqMountNode)(nil)
	_ fs.NodeGetattrer = (*ldqMountNode)(nil)
	_ fs.NodeReaddirer = (*ldqMountNode)(nil)
	_ fs.NodeOpener    = (*ldqMountNode)(nil)
	_ fs.NodeCreater   = (*ldqMountNode)(nil)
	_ fs.NodeMkdirer   = (*ldqMountNode)(nil)
	_ fs.NodeUnlinker  = (*ldqMountNode)(nil)
	_ fs.NodeRmdirer   = (*ldqMountNode)(nil)
	_ fs.NodeRenamer   = (*ldqMountNode)(nil)
	_ fs.NodeSetattrer = (*ldqMountNode)(nil)
	_ fs.NodeStatfser  = (*ldqMountNode)(nil)
)

func (n *ldqMountNode) currentRelPath() string {
	return n.Path(nil)
}

func (n *ldqMountNode) childRelPath(name string) string {
	cur := n.currentRelPath()
	if cur == "" {
		return name
	}
	return path.Join(cur, name)
}

func (n *ldqMountNode) Getattr(ctx context.Context, fh fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if wh, ok := fh.(*ldqWriteHandle); ok && wh != nil {
		return wh.Getattr(ctx, out)
	}
	rel := n.currentRelPath()
	remotePath, isVRoot, ok := n.fs.mapper.MountRelToRemote(rel)
	if !ok {
		return syscall.ENOENT
	}
	ent, exists, err := n.fs.statRemote(ctx, remotePath, isVRoot)
	if err != nil {
		return mapRemoteErrToErrno(err)
	}
	if !exists {
		return syscall.ENOENT
	}
	n.fs.fillAttr(rel, ent, &out.Attr)
	out.SetTimeout(n.fs.cacheTTL)
	return 0
}

func (n *ldqMountNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	childRel := n.childRelPath(name)
	remotePath, isVRoot, ok := n.fs.mapper.MountRelToRemote(childRel)
	if !ok {
		out.SetEntryTimeout(n.fs.negTTL)
		return nil, syscall.ENOENT
	}
	ent, exists, err := n.fs.statRemote(ctx, remotePath, isVRoot)
	if err != nil {
		return nil, mapRemoteErrToErrno(err)
	}
	if !exists {
		out.SetEntryTimeout(n.fs.negTTL)
		return nil, syscall.ENOENT
	}
	n.fs.fillAttr(childRel, ent, &out.Attr)
	out.SetEntryTimeout(n.fs.cacheTTL)
	out.SetAttrTimeout(n.fs.cacheTTL)
	stable := fs.StableAttr{
		Mode: out.Attr.Mode & syscall.S_IFMT,
		Ino:  out.Attr.Ino,
	}
	child := n.NewInode(ctx, &ldqMountNode{fs: n.fs}, stable)
	return child, 0
}

func (n *ldqMountNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	rel := n.currentRelPath()
	remotePath, isVRoot, ok := n.fs.mapper.MountRelToRemote(rel)
	if !ok {
		return nil, syscall.ENOENT
	}
	entries, err := n.fs.listDir(ctx, remotePath, isVRoot)
	if err != nil {
		return nil, mapRemoteErrToErrno(err)
	}
	fEntries := make([]fuse.DirEntry, 0, len(entries))
	for _, e := range entries {
		mode := uint32(fuse.S_IFREG)
		if e.IsDir {
			mode = fuse.S_IFDIR
		}
		fEntries = append(fEntries, fuse.DirEntry{
			Name: e.Name,
			Ino:  hashMountRelToIno(n.childRelPath(e.Name)),
			Mode: mode,
		})
	}
	return fs.NewListDirStream(fEntries), 0
}

func (n *ldqMountNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	rel := n.currentRelPath()
	remotePath, isVRoot, ok := n.fs.mapper.MountRelToRemote(rel)
	if !ok || isVRoot {
		return nil, 0, syscall.ENOENT
	}

	accMode := flags & syscall.O_ACCMODE
	wantWrite := accMode == syscall.O_WRONLY || accMode == syscall.O_RDWR || (flags&syscall.O_TRUNC) != 0 || (flags&syscall.O_APPEND) != 0
	if wantWrite && n.fs.readOnly {
		return nil, 0, syscall.EROFS
	}

	ent, exists, err := n.fs.statRemote(ctx, remotePath, false)
	if err != nil {
		return nil, 0, mapRemoteErrToErrno(err)
	}
	if !exists {
		return nil, 0, syscall.ENOENT
	}
	if ent.IsDir {
		return nil, 0, syscall.EISDIR
	}

	if wantWrite {
		wh, errno := n.fs.openWriteHandle(ctx, rel, remotePath, ent, (flags&syscall.O_TRUNC) != 0, (flags&syscall.O_APPEND) != 0, false)
		if errno != 0 {
			return nil, 0, errno
		}
		return wh, fuse.FOPEN_DIRECT_IO, 0
	}

	rh := &ldqReadHandle{
		fs:         n.fs,
		remotePath: remotePath,
		size:       ent.Size,
		modTimeMs:  ent.ModTimeMs,
	}
	return rh, 0, 0
}

func (n *ldqMountNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if n.fs.readOnly {
		return nil, nil, 0, syscall.EROFS
	}
	parentRel := n.currentRelPath()
	_, parentVRoot, ok := n.fs.mapper.MountRelToRemote(parentRel)
	if !ok {
		return nil, nil, 0, syscall.ENOENT
	}
	if parentVRoot {
		return nil, nil, 0, syscall.EROFS
	}

	childRel := n.childRelPath(name)
	remotePath, _, ok := n.fs.mapper.MountRelToRemote(childRel)
	if !ok {
		return nil, nil, 0, syscall.EINVAL
	}
	nowMs := time.Now().UnixMilli()
	ent := FileEntry{
		Name:      name,
		Path:      remotePath,
		IsDir:     false,
		Size:      0,
		ModTimeMs: nowMs,
	}
	wh, errno := n.fs.openWriteHandle(ctx, childRel, remotePath, ent, true, (flags&syscall.O_APPEND) != 0, true)
	if errno != 0 {
		return nil, nil, 0, errno
	}
	n.fs.fillAttr(childRel, ent, &out.Attr)
	out.SetEntryTimeout(n.fs.cacheTTL)
	out.SetAttrTimeout(n.fs.cacheTTL)
	stable := fs.StableAttr{
		Mode: fuse.S_IFREG,
		Ino:  out.Attr.Ino,
	}
	child := n.NewInode(ctx, &ldqMountNode{fs: n.fs}, stable)
	return child, wh, fuse.FOPEN_DIRECT_IO, 0
}

func (n *ldqMountNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.fs.readOnly {
		return nil, syscall.EROFS
	}
	parentRel := n.currentRelPath()
	parentRemote, isVRoot, ok := n.fs.mapper.MountRelToRemote(parentRel)
	if !ok {
		return nil, syscall.ENOENT
	}
	if isVRoot {
		return nil, syscall.EROFS
	}
	conn, err := n.fs.provider.Conn(ctx)
	if err != nil {
		return nil, mapRemoteErrToErrno(err)
	}
	ent, err := RemoteMkdirOnConn(ctx, conn, parentRemote, name)
	if err != nil {
		return nil, mapRemoteErrToErrno(err)
	}
	childRel := n.childRelPath(name)
	childRemote, _, _ := n.fs.mapper.MountRelToRemote(childRel)
	if ent.Path == "" {
		ent.Path = childRemote
	}
	if ent.Name == "" {
		ent.Name = name
	}
	ent.IsDir = true
	n.fs.invalidateDir(parentRemote)
	n.fs.putStatCache(ent.Path, ent, true)

	n.fs.fillAttr(childRel, ent, &out.Attr)
	out.SetEntryTimeout(n.fs.cacheTTL)
	out.SetAttrTimeout(n.fs.cacheTTL)
	stable := fs.StableAttr{
		Mode: fuse.S_IFDIR,
		Ino:  out.Attr.Ino,
	}
	return n.NewInode(ctx, &ldqMountNode{fs: n.fs}, stable), 0
}

func (n *ldqMountNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if n.fs.readOnly {
		return syscall.EROFS
	}
	parentRel := n.currentRelPath()
	parentRemote, isVRoot, ok := n.fs.mapper.MountRelToRemote(parentRel)
	if !ok {
		return syscall.ENOENT
	}
	if isVRoot {
		return syscall.EROFS
	}
	childRel := n.childRelPath(name)
	childRemote, _, ok := n.fs.mapper.MountRelToRemote(childRel)
	if !ok {
		return syscall.ENOENT
	}
	conn, err := n.fs.provider.Conn(ctx)
	if err != nil {
		return mapRemoteErrToErrno(err)
	}
	if _, err := RemoteDeleteOnConn(ctx, conn, []string{childRemote}); err != nil {
		return mapRemoteErrToErrno(err)
	}
	n.fs.invalidatePath(childRemote)
	n.fs.invalidateDir(parentRemote)
	return 0
}

func (n *ldqMountNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if n.fs.readOnly {
		return syscall.EROFS
	}
	parentRel := n.currentRelPath()
	parentRemote, isVRoot, ok := n.fs.mapper.MountRelToRemote(parentRel)
	if !ok {
		return syscall.ENOENT
	}
	if isVRoot {
		return syscall.EROFS
	}
	childRel := n.childRelPath(name)
	childRemote, _, ok := n.fs.mapper.MountRelToRemote(childRel)
	if !ok {
		return syscall.ENOENT
	}
	// POSIX rmdir must fail with ENOTEMPTY if the directory is non-empty (RemoteDelete does RemoveAll).
	children, err := n.fs.listDir(ctx, childRemote, false)
	if err != nil {
		return mapRemoteErrToErrno(err)
	}
	if len(children) > 0 {
		return syscall.ENOTEMPTY
	}
	conn, err := n.fs.provider.Conn(ctx)
	if err != nil {
		return mapRemoteErrToErrno(err)
	}
	if _, err := RemoteDeleteOnConn(ctx, conn, []string{childRemote}); err != nil {
		return mapRemoteErrToErrno(err)
	}
	n.fs.invalidatePath(childRemote)
	n.fs.invalidateDir(parentRemote)
	return 0
}

func (n *ldqMountNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if n.fs.readOnly {
		return syscall.EROFS
	}
	if flags != 0 {
		return syscall.EINVAL
	}
	oldParentRel := n.currentRelPath()
	oldParentRemote, oldVRoot, ok := n.fs.mapper.MountRelToRemote(oldParentRel)
	if !ok || oldVRoot {
		return syscall.EROFS
	}
	npNode, ok := newParent.(*ldqMountNode)
	if !ok {
		return syscall.EXDEV
	}
	newParentRel := npNode.currentRelPath()
	newParentRemote, newVRoot, ok := n.fs.mapper.MountRelToRemote(newParentRel)
	if !ok || newVRoot {
		return syscall.EROFS
	}

	oldRemote, _, ok := n.fs.mapper.MountRelToRemote(n.childRelPath(name))
	if !ok {
		return syscall.ENOENT
	}
	newRemote, _, ok := n.fs.mapper.MountRelToRemote(npNode.childRelPath(newName))
	if !ok {
		return syscall.EINVAL
	}

	// Flush any open dirty handle on source before moving it remotely.
	n.fs.dirtyMu.RLock()
	ov := n.fs.openDirty[oldRemote]
	n.fs.dirtyMu.RUnlock()
	if ov != nil && ov.handle != nil {
		if errno := ov.handle.Flush(ctx); errno != 0 {
			return errno
		}
	}

	conn, err := n.fs.provider.Conn(ctx)
	if err != nil {
		return mapRemoteErrToErrno(err)
	}

	// Prefer Op="move" (handles atomic overwrite and cross-directory moves on upgraded hosts).
	ent, err := RemoteMovePathOnConn(ctx, conn, oldRemote, newRemote, true)
	if err != nil && strings.Contains(err.Error(), "未知文件操作") {
		// Graceful fallback for older hosts without Op="move".
		if oldParentRemote != newParentRemote {
			// Returning EXDEV tells standard mv(1) to transparently fall back to copy + delete.
			return syscall.EXDEV
		}
		if existing, exists, sErr := n.fs.statRemote(ctx, newRemote, false); sErr == nil && exists && !existing.IsDir {
			_, _ = RemoteDeleteOnConn(ctx, conn, []string{newRemote})
		}
		ent, err = RemoteRenameOnConn(ctx, conn, oldRemote, newName)
	}
	if err != nil {
		return mapRemoteErrToErrno(err)
	}

	n.fs.invalidatePath(oldRemote)
	n.fs.invalidatePath(newRemote)
	n.fs.invalidateDir(oldParentRemote)
	n.fs.invalidateDir(newParentRemote)
	if ent.Path != "" {
		n.fs.putStatCache(ent.Path, ent, true)
	}
	return 0
}

func (n *ldqMountNode) Setattr(ctx context.Context, fh fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	rel := n.currentRelPath()
	remotePath, isVRoot, ok := n.fs.mapper.MountRelToRemote(rel)
	if !ok {
		return syscall.ENOENT
	}
	if n.fs.readOnly && (in.Valid&(fuse.FATTR_SIZE|fuse.FATTR_MODE|fuse.FATTR_UID|fuse.FATTR_GID|fuse.FATTR_MTIME|fuse.FATTR_ATIME)) != 0 {
		return syscall.EROFS
	}

	if newSz, hasSize := in.GetSize(); hasSize {
		if isVRoot {
			return syscall.EROFS
		}
		if wh, ok := fh.(*ldqWriteHandle); ok && wh != nil {
			if errno := wh.truncate(int64(newSz)); errno != 0 {
				return errno
			}
			return wh.Getattr(ctx, out)
		}
		// Check if any active write handle is open for this path.
		n.fs.dirtyMu.RLock()
		ov := n.fs.openDirty[remotePath]
		n.fs.dirtyMu.RUnlock()
		if ov != nil && ov.handle != nil {
			if errno := ov.handle.truncate(int64(newSz)); errno != 0 {
				return errno
			}
			return ov.handle.Getattr(ctx, out)
		}

		// Standalone truncate(2) outside an open write handle.
		conn, err := n.fs.provider.Conn(ctx)
		if err != nil {
			return mapRemoteErrToErrno(err)
		}
		ent, err := RemoteTruncatePathOnConn(ctx, conn, remotePath, int64(newSz))
		if err != nil && strings.Contains(err.Error(), "未知文件操作") && newSz == 0 {
			// Fallback for older hosts: overwrite with empty 0-byte file via push stream.
			if destDir, fileName, ok := n.fs.mapper.RemoteParentAndName(remotePath); ok {
				_, pErr := RemotePushFileFromReaderOnConn(ctx, conn, destDir, fileName, 0, time.Now().UnixMilli(), strings.NewReader(""), FileConflictOverwrite)
				if pErr == nil {
					err = nil
					ent = FileEntry{Name: fileName, Path: remotePath, Size: 0, ModTimeMs: time.Now().UnixMilli()}
				}
			}
		}
		if err != nil {
			return mapRemoteErrToErrno(err)
		}
		n.fs.invalidatePath(remotePath)
		if ent.Path != "" {
			n.fs.putStatCache(remotePath, ent, true)
		}
	}

	// Best-effort ignore chmod/chown/utimes so cp -a / touch / rsync succeed smoothly across Windows & Unix.
	return n.Getattr(ctx, fh, out)
}

func (n *ldqMountNode) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	const blockSize = 4096
	out.Bsize = blockSize
	out.Frsize = blockSize
	out.NameLen = 255

	roots, err := n.fs.getRoots(ctx)
	if err != nil {
		// Provide synthetic healthy fallback so df doesn't fail during brief reconnects.
		out.Blocks = (1024 * 1024 * 1024 * 1024) / blockSize
		out.Bfree = out.Blocks / 2
		out.Bavail = out.Bfree
		return 0
	}

	var total, free uint64
	seenPath := make(map[string]bool)
	for _, r := range roots.Roots {
		if r.TotalBytes == 0 || seenPath[r.Path] {
			continue
		}
		if !n.fs.mapper.isVirtualDriveRoot && n.fs.mapper.remoteOS == "windows" {
			// Only count the mounted drive when a specific drive/folder is mounted.
			if len(n.fs.mapper.baseRemotePath) >= 2 && len(r.Path) >= 2 && !strings.EqualFold(n.fs.mapper.baseRemotePath[:2], r.Path[:2]) {
				continue
			}
		}
		seenPath[r.Path] = true
		total += r.TotalBytes
		free += r.FreeBytes
	}
	if total == 0 {
		// Linux/macOS/Android FileRoot currently omits disk bytes; report a generous virtual 1 TiB pool.
		total = 1024 * 1024 * 1024 * 1024
		free = total / 2
	}
	out.Blocks = total / blockSize
	out.Bfree = free / blockSize
	out.Bavail = out.Bfree
	return 0
}

// ldqReadHandle serves read-only file descriptors using chunked range reads (for large files on
// upgraded hosts) or the LRU local disk cache (for small files and legacy hosts).
type ldqReadHandle struct {
	fs         *ldqMountFS
	remotePath string
	size       int64
	modTimeMs  int64

	mu         sync.Mutex
	localPath  string
	localFile  *os.File
	releaseFn  func()
	chunkOff   int64
	chunkData  []byte
	chunkValid bool
}

var (
	_ fs.FileReader   = (*ldqReadHandle)(nil)
	_ fs.FileReleaser = (*ldqReadHandle)(nil)
)

func (h *ldqReadHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if off < 0 {
		return nil, syscall.EINVAL
	}
	if h.size <= 0 || off >= h.size || len(dest) == 0 {
		return fuse.ReadResultData(nil), 0
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	// Fast path 1: already materialized into local disk cache.
	if h.localFile != nil {
		n, err := h.localFile.ReadAt(dest, off)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, syscall.EIO
		}
		return fuse.ReadResultData(dest[:n]), 0
	}

	// Fast path 2: hit per-handle 1 MiB range chunk buffer.
	if h.chunkValid && off >= h.chunkOff && off < h.chunkOff+int64(len(h.chunkData)) {
		avail := h.chunkData[off-h.chunkOff:]
		n := copy(dest, avail)
		return fuse.ReadResultData(dest[:n]), 0
	}

	// Large file on range-capable host: fetch a 1 MiB chunk on demand instead of pulling the whole file.
	if h.size > mountFullCacheThreshold && h.fs.rangeSupported.Load() >= 0 {
		chunkOff := (off / mountRangeChunkBytes) * mountRangeChunkBytes
		wantLen := int64(mountRangeChunkBytes)
		if int64(len(dest)) > wantLen {
			wantLen = int64(len(dest))
		}
		conn, err := h.fs.provider.Conn(ctx)
		if err != nil {
			return nil, mapRemoteErrToErrno(err)
		}
		data, totalSz, modMs, applied, rErr := RemotePullFileRangeOnConn(ctx, conn, h.remotePath, chunkOff, wantLen)
		if rErr != nil {
			return nil, mapRemoteErrToErrno(rErr)
		}
		if totalSz >= 0 {
			h.size = totalSz
		}
		if modMs > 0 {
			h.modTimeMs = modMs
		}
		if applied {
			h.fs.rangeSupported.CompareAndSwap(0, 1)
			h.chunkOff = chunkOff
			h.chunkData = data
			h.chunkValid = true
			if off >= h.chunkOff+int64(len(h.chunkData)) {
				return fuse.ReadResultData(nil), 0
			}
			n := copy(dest, h.chunkData[off-h.chunkOff:])
			return fuse.ReadResultData(dest[:n]), 0
		}
		// Legacy remote host: remember so we skip range probes on future large files.
		h.fs.rangeSupported.Store(-1)
		if chunkOff == 0 && len(data) > 0 && off < int64(len(data)) {
			h.chunkOff = 0
			h.chunkData = data
			h.chunkValid = true
			n := copy(dest, data[off:])
			return fuse.ReadResultData(dest[:n]), 0
		}
	}

	// Standard path: materialize full file into LRU disk cache once (singleflight deduplicated).
	localPath, release, err := h.fs.diskCache.Acquire(h.remotePath, h.size, h.modTimeMs, func(dst *os.File) (int64, int64, error) {
		conn, cErr := h.fs.provider.Conn(ctx)
		if cErr != nil {
			return 0, 0, cErr
		}
		return RemotePullFileToWriterOnConn(ctx, conn, h.remotePath, dst)
	})
	if err != nil {
		return nil, mapRemoteErrToErrno(err)
	}
	f, oErr := os.Open(localPath)
	if oErr != nil {
		release()
		return nil, syscall.EIO
	}
	h.localPath = localPath
	h.localFile = f
	h.releaseFn = release

	n, rErr := f.ReadAt(dest, off)
	if rErr != nil && !errors.Is(rErr, io.EOF) {
		return nil, syscall.EIO
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *ldqReadHandle) Release(_ context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.localFile != nil {
		_ = h.localFile.Close()
		h.localFile = nil
	}
	if h.releaseFn != nil {
		h.releaseFn()
		h.releaseFn = nil
	}
	h.chunkData = nil
	h.chunkValid = false
	return 0
}

// ldqWriteHandle buffers random writes & truncates in a local temp staging file and
// uploads atomically on Flush/Fsync/Release using FileConflictOverwrite.
type ldqWriteHandle struct {
	fs         *ldqMountFS
	relPath    string
	remotePath string
	destDir    string
	fileName   string
	appendMode bool
	overlay    *dirtyOverlayInfo

	mu       sync.Mutex
	tmpFile  *os.File
	tmpPath  string
	dirty    bool
	size     int64
	modMs    int64
	released bool
}

var (
	_ fs.FileReader   = (*ldqWriteHandle)(nil)
	_ fs.FileWriter   = (*ldqWriteHandle)(nil)
	_ fs.FileFlusher  = (*ldqWriteHandle)(nil)
	_ fs.FileFsyncer  = (*ldqWriteHandle)(nil)
	_ fs.FileReleaser = (*ldqWriteHandle)(nil)
	_ fs.FileGetattrer = (*ldqWriteHandle)(nil)
)

func (f *ldqMountFS) openWriteHandle(
	ctx context.Context,
	relPath, remotePath string,
	ent FileEntry,
	truncate, appendMode, isCreate bool,
) (*ldqWriteHandle, syscall.Errno) {
	destDir, fileName, ok := f.mapper.RemoteParentAndName(remotePath)
	if !ok {
		return nil, syscall.EINVAL
	}
	tmp, err := os.CreateTemp(f.diskCache.TempDir(), "stage-*")
	if err != nil {
		return nil, syscall.EIO
	}
	tmpPath := tmp.Name()

	var initSize int64
	initMod := ent.ModTimeMs
	if initMod == 0 {
		initMod = time.Now().UnixMilli()
	}

	if !isCreate && !truncate && ent.Size > 0 {
		conn, cErr := f.provider.Conn(ctx)
		if cErr != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return nil, mapRemoteErrToErrno(cErr)
		}
		sz, modMs, pErr := RemotePullFileToWriterOnConn(ctx, conn, remotePath, tmp)
		if pErr != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return nil, mapRemoteErrToErrno(pErr)
		}
		initSize = sz
		if modMs > 0 {
			initMod = modMs
		}
	}

	ov := &dirtyOverlayInfo{
		size:      initSize,
		modTimeMs: initMod,
	}
	wh := &ldqWriteHandle{
		fs:         f,
		relPath:    relPath,
		remotePath: remotePath,
		destDir:    destDir,
		fileName:   fileName,
		appendMode: appendMode,
		overlay:    ov,
		tmpFile:    tmp,
		tmpPath:    tmpPath,
		dirty:      isCreate || truncate,
		size:       initSize,
		modMs:      initMod,
	}
	ov.handle = wh

	f.dirtyMu.Lock()
	f.openDirty[remotePath] = ov
	f.dirtyMu.Unlock()
	if isCreate {
		f.invalidateDir(destDir)
	}
	return wh, 0
}

func (h *ldqWriteHandle) updateOverlayLocked() {
	if h.overlay != nil {
		h.overlay.mu.Lock()
		h.overlay.size = h.size
		h.overlay.modTimeMs = h.modMs
		h.overlay.mu.Unlock()
	}
}

func (h *ldqWriteHandle) Read(_ context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tmpFile == nil {
		return nil, syscall.EBADF
	}
	n, err := h.tmpFile.ReadAt(dest, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, syscall.EIO
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *ldqWriteHandle) Write(_ context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tmpFile == nil {
		return 0, syscall.EBADF
	}
	writeOff := off
	if h.appendMode {
		writeOff = h.size
	}
	n, err := h.tmpFile.WriteAt(data, writeOff)
	if err != nil {
		return uint32(n), syscall.EIO
	}
	if end := writeOff + int64(n); end > h.size {
		h.size = end
	}
	h.modMs = time.Now().UnixMilli()
	h.dirty = true
	h.updateOverlayLocked()
	return uint32(n), 0
}

func (h *ldqWriteHandle) truncate(newSize int64) syscall.Errno {
	if newSize < 0 {
		return syscall.EINVAL
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tmpFile == nil {
		return syscall.EBADF
	}
	if err := h.tmpFile.Truncate(newSize); err != nil {
		return syscall.EIO
	}
	h.size = newSize
	h.modMs = time.Now().UnixMilli()
	h.dirty = true
	h.updateOverlayLocked()
	return 0
}

func (h *ldqWriteHandle) Getattr(_ context.Context, out *fuse.AttrOut) syscall.Errno {
	h.mu.Lock()
	sz, mt := h.size, h.modMs
	h.mu.Unlock()
	h.fs.fillAttr(h.relPath, FileEntry{
		Name:      h.fileName,
		Path:      h.remotePath,
		IsDir:     false,
		Size:      sz,
		ModTimeMs: mt,
	}, &out.Attr)
	out.SetTimeout(time.Second)
	return 0
}

func (h *ldqWriteHandle) syncLocked(ctx context.Context) syscall.Errno {
	if !h.dirty || h.tmpFile == nil {
		return 0
	}
	if _, err := h.tmpFile.Seek(0, io.SeekStart); err != nil {
		return syscall.EIO
	}
	st, err := h.tmpFile.Stat()
	if err != nil {
		return syscall.EIO
	}
	size := st.Size()
	modMs := h.modMs
	if modMs <= 0 {
		modMs = time.Now().UnixMilli()
	}

	conn, err := h.fs.provider.Conn(ctx)
	if err != nil {
		return mapRemoteErrToErrno(err)
	}
	finalPath, err := RemotePushFileFromReaderOnConn(ctx, conn, h.destDir, h.fileName, size, modMs, h.tmpFile, FileConflictOverwrite)
	if err != nil {
		return mapRemoteErrToErrno(err)
	}
	h.dirty = false
	h.size = size
	h.modMs = modMs
	h.updateOverlayLocked()

	rp := h.remotePath
	if finalPath != "" {
		rp = finalPath
	}
	h.fs.invalidatePath(h.remotePath)
	h.fs.invalidateDir(h.destDir)
	h.fs.putStatCache(rp, FileEntry{
		Name:      h.fileName,
		Path:      rp,
		IsDir:     false,
		Size:      size,
		ModTimeMs: modMs,
	}, true)
	return 0
}

func (h *ldqWriteHandle) Flush(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.syncLocked(ctx)
}

func (h *ldqWriteHandle) Fsync(ctx context.Context, _ uint32) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.syncLocked(ctx)
}

func (h *ldqWriteHandle) Release(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	if h.released {
		h.mu.Unlock()
		return 0
	}
	errno := h.syncLocked(ctx)
	h.released = true
	tmpFile := h.tmpFile
	tmpPath := h.tmpPath
	h.tmpFile = nil
	h.mu.Unlock()

	h.fs.dirtyMu.Lock()
	if cur, ok := h.fs.openDirty[h.remotePath]; ok && cur == h.overlay {
		delete(h.fs.openDirty, h.remotePath)
	}
	h.fs.dirtyMu.Unlock()

	if tmpFile != nil {
		_ = tmpFile.Close()
	}
	if tmpPath != "" {
		_ = os.Remove(tmpPath)
	}
	return errno
}

// mountFUSEServer mounts ldqMountFS at mountPoint and returns the live *fuse.Server.
func mountFUSEServer(mountPoint string, root *ldqMountNode, peerName string, readOnly, allowOther bool, cacheTTL time.Duration) (*fuse.Server, error) {
	if err := os.MkdirAll(mountPoint, 0o755); err != nil {
		return nil, fmt.Errorf("创建挂载目录 %s 失败: %w", mountPoint, err)
	}
	if _, err := os.Stat("/dev/fuse"); err != nil {
		return nil, fmt.Errorf("系统未启用 FUSE 内核模块 (/dev/fuse 不可用): %w", err)
	}
	if cacheTTL <= 0 {
		cacheTTL = mountDefaultCacheTTL
	}
	negTTL := mountDefaultNegTTL
	if negTTL > cacheTTL {
		negTTL = cacheTTL
	}
	var extraOpts []string
	if readOnly {
		extraOpts = append(extraOpts, "ro")
	}
	fsName := "ldq:" + SanitizeMountDirName(peerName)
	opts := &fs.Options{
		MountOptions: fuse.MountOptions{
			AllowOther:           allowOther,
			Options:              extraOpts,
			FsName:               fsName,
			Name:                 "ldq",
			DirectMount:          os.Geteuid() == 0,
			DisableXAttrs:        true,
			IgnoreSecurityLabels: true,
			MaxWrite:             1024 * 1024,
			MaxReadAhead:         128 * 1024,
		},
		EntryTimeout:    &cacheTTL,
		AttrTimeout:     &cacheTTL,
		NegativeTimeout: &negTTL,
		UID:             uint32(os.Getuid()),
		GID:             uint32(os.Getgid()),
	}
	srv, err := fs.Mount(mountPoint, root, opts)
	if err != nil {
		if allowOther {
			return nil, fmt.Errorf("挂载 %s 失败 (%w)；如为非 root 用户使用 --allow-other，请检查 /etc/fuse.conf 是否启用 user_allow_other", mountPoint, err)
		}
		return nil, fmt.Errorf("挂载 %s 失败: %w", mountPoint, err)
	}
	return srv, nil
}

func formatMountSingleLineError(err error) string {
	if err == nil {
		return ""
	}
	return strings.Join(strings.Fields(err.Error()), " ")
}

// unmountFUSEPath cleanly unmounts a FUSE server and falls back to lazy unmount if busy.
func unmountFUSEPath(srv *fuse.Server, mountPoint string) {
	_ = unmountFUSEPathVerbose(srv, mountPoint)
}

func unmountFUSEPathVerbose(srv *fuse.Server, mountPoint string) (lazy bool) {
	if srv != nil {
		if err := srv.Unmount(); err == nil {
			return false
		} else {
			log.Printf("[mount] ⚠️ 常规卸载 %s 返回: %s，尝试延迟卸载", mountPoint, formatMountSingleLineError(err))
			lazy = true
		}
	}
	if mountPoint == "" {
		return lazy
	}
	for _, cmdArgs := range [][]string{
		{"fusermount3", "-uz", mountPoint},
		{"fusermount", "-uz", mountPoint},
		{"umount", "-l", mountPoint},
	} {
		if bin, err := exec.LookPath(cmdArgs[0]); err == nil {
			_ = exec.Command(bin, cmdArgs[1:]...).Run()
			return true
		}
	}
	return lazy
}
