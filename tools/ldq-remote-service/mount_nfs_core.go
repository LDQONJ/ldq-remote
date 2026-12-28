package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"sort"
	"sync"
	"time"

	billy "github.com/go-git/go-billy/v5"
	nfs "github.com/willscott/go-nfs"
	nfshelper "github.com/willscott/go-nfs/helpers"
)

type ldqBillyFS struct {
	core    *ldqMountCore
	rootRel string
}

func newLDQBillyFS(core *ldqMountCore) *ldqBillyFS {
	return &ldqBillyFS{core: core}
}

func (fs *ldqBillyFS) absRel(filename string) string {
	clean := cleanMountRelPath(filename)
	if fs.rootRel == "" {
		return clean
	}
	if clean == "" {
		return fs.rootRel
	}
	return fs.rootRel + "/" + clean
}

func (fs *ldqBillyFS) Join(elem ...string) string {
	if len(elem) == 0 {
		return ""
	}
	joined := path.Join(elem...)
	if joined == "." {
		return ""
	}
	return joined
}

func (fs *ldqBillyFS) Root() string {
	if fs.rootRel == "" {
		return "/"
	}
	return "/" + fs.rootRel
}

func (fs *ldqBillyFS) Chroot(p string) (billy.Filesystem, error) {
	target := fs.absRel(p)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ent, exists, err := fs.core.StatRel(ctx, target)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, os.ErrNotExist
	}
	if !ent.IsDir {
		return nil, errors.New("not a directory")
	}
	return &ldqBillyFS{core: fs.core, rootRel: target}, nil
}

func (fs *ldqBillyFS) Create(filename string) (billy.File, error) {
	return fs.OpenFile(filename, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
}

func (fs *ldqBillyFS) Open(filename string) (billy.File, error) {
	return fs.OpenFile(filename, os.O_RDONLY, 0)
}

func (fs *ldqBillyFS) OpenFile(filename string, flag int, _ os.FileMode) (billy.File, error) {
	rel := fs.absRel(filename)
	remotePath, isVRoot, ok := fs.core.mapper.MountRelToRemote(rel)
	if !ok {
		return nil, os.ErrNotExist
	}

	accMode := flag & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR)
	wantWrite := accMode == os.O_WRONLY || accMode == os.O_RDWR || (flag&os.O_CREATE) != 0 || (flag&os.O_TRUNC) != 0 || (flag&os.O_APPEND) != 0
	if wantWrite && fs.core.readOnly {
		return nil, billy.ErrReadOnly
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ent, exists, err := fs.core.StatRemote(ctx, remotePath, isVRoot)
	if err != nil {
		return nil, err
	}
	if wantWrite {
		if isVRoot {
			return nil, billy.ErrReadOnly
		}
		if exists && ent.IsDir {
			return nil, errors.New("is a directory")
		}
		isCreate := !exists
		if isCreate && (flag&os.O_CREATE) == 0 {
			return nil, os.ErrNotExist
		}
		if exists && (flag&os.O_CREATE) != 0 && (flag&os.O_EXCL) != 0 {
			return nil, os.ErrExist
		}
		if isCreate {
			ent = FileEntry{
				Name:      path.Base(rel),
				Path:      remotePath,
				ModTimeMs: time.Now().UnixMilli(),
			}
		}
		wf, wErr := fs.core.OpenWriteFile(ctx, remotePath, ent, (flag&os.O_TRUNC) != 0, (flag&os.O_APPEND) != 0, isCreate)
		if wErr != nil {
			return nil, wErr
		}
		return &ldqBillyFile{name: filename, wf: wf}, nil
	}

	if !exists {
		return nil, os.ErrNotExist
	}
	if ent.IsDir {
		return nil, errors.New("is a directory")
	}
	return &ldqBillyFile{name: filename, rf: fs.core.OpenReadFile(remotePath, ent)}, nil
}

func (fs *ldqBillyFS) Stat(filename string) (os.FileInfo, error) {
	rel := fs.absRel(filename)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ent, exists, err := fs.core.StatRel(ctx, rel)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, os.ErrNotExist
	}
	return fs.core.FileInfoForRel(rel, ent), nil
}

func (fs *ldqBillyFS) Lstat(filename string) (os.FileInfo, error) {
	return fs.Stat(filename)
}

func (fs *ldqBillyFS) ReadDir(dirname string) ([]os.FileInfo, error) {
	rel := fs.absRel(dirname)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	entries, err := fs.core.ListDirRel(ctx, rel)
	if err != nil {
		return nil, err
	}
	infos := make([]os.FileInfo, 0, len(entries))
	for _, e := range entries {
		childRel := e.Name
		if rel != "" {
			childRel = rel + "/" + e.Name
		}
		infos = append(infos, fs.core.FileInfoForRel(childRel, e))
	}
	sort.Slice(infos, func(i, j int) bool {
		return infos[i].Name() < infos[j].Name()
	})
	return infos, nil
}

func (fs *ldqBillyFS) MkdirAll(filename string, _ os.FileMode) error {
	if fs.core.readOnly {
		return billy.ErrReadOnly
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return fs.core.MkdirAll(ctx, fs.absRel(filename))
}

func (fs *ldqBillyFS) Rename(oldpath, newpath string) error {
	if fs.core.readOnly {
		return billy.ErrReadOnly
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return fs.core.Move(ctx, fs.absRel(oldpath), fs.absRel(newpath))
}

func (fs *ldqBillyFS) Remove(filename string) error {
	if fs.core.readOnly {
		return billy.ErrReadOnly
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return fs.core.Delete(ctx, fs.absRel(filename), true)
}

func (fs *ldqBillyFS) TempFile(_, _ string) (billy.File, error) {
	return nil, billy.ErrNotSupported
}

func (fs *ldqBillyFS) Symlink(_, _ string) error {
	return billy.ErrNotSupported
}

func (fs *ldqBillyFS) Readlink(_ string) (string, error) {
	return "", billy.ErrNotSupported
}

type ldqBillyFile struct {
	name string
	rf   *ldqMountReadFile
	wf   *ldqMountWriteFile
	mu   sync.Mutex
}

func (f *ldqBillyFile) Name() string { return f.name }
func (f *ldqBillyFile) Lock() error  { return nil }
func (f *ldqBillyFile) Unlock() error { return nil }

func (f *ldqBillyFile) Read(p []byte) (int, error) {
	if f.wf != nil {
		return f.wf.Read(p)
	}
	if f.rf != nil {
		return f.rf.Read(p)
	}
	return 0, os.ErrClosed
}

func (f *ldqBillyFile) ReadAt(p []byte, off int64) (int, error) {
	if f.wf != nil {
		return f.wf.ReadAt(p, off)
	}
	if f.rf != nil {
		return f.rf.ReadAt(p, off)
	}
	return 0, os.ErrClosed
}

func (f *ldqBillyFile) Write(p []byte) (int, error) {
	if f.wf == nil {
		return 0, billy.ErrReadOnly
	}
	return f.wf.Write(p)
}

func (f *ldqBillyFile) Seek(offset int64, whence int) (int64, error) {
	if f.wf != nil {
		return f.wf.Seek(offset, whence)
	}
	if f.rf != nil {
		return f.rf.Seek(offset, whence)
	}
	return 0, io.ErrClosedPipe
}

func (f *ldqBillyFile) Truncate(size int64) error {
	if f.wf == nil {
		return billy.ErrReadOnly
	}
	return f.wf.Truncate(size)
}

func (f *ldqBillyFile) Close() error {
	f.mu.Lock()
	rf, wf := f.rf, f.wf
	f.rf, f.wf = nil, nil
	f.mu.Unlock()
	if wf != nil {
		return wf.Close()
	}
	if rf != nil {
		return rf.Close()
	}
	return nil
}

type ldqNoopBillyChange struct{}

func (ldqNoopBillyChange) Chmod(_ string, _ os.FileMode) error          { return nil }
func (ldqNoopBillyChange) Lchown(_ string, _, _ int) error              { return nil }
func (ldqNoopBillyChange) Chown(_ string, _, _ int) error               { return nil }
func (ldqNoopBillyChange) Chtimes(_ string, _, _ time.Time) error       { return nil }

type ldqNFSHandler struct {
	inner nfs.Handler
	core  *ldqMountCore
}

func newLocalNFSHandler(core *ldqMountCore) nfs.Handler {
	bfs := newLDQBillyFS(core)
	inner := nfshelper.NewCachingHandler(nfshelper.NewNullAuthHandler(bfs), 8192)
	return &ldqNFSHandler{
		inner: inner,
		core:  core,
	}
}

func (h *ldqNFSHandler) Mount(ctx context.Context, conn net.Conn, req nfs.MountRequest) (nfs.MountStatus, billy.Filesystem, []nfs.AuthFlavor) {
	if conn == nil || conn.RemoteAddr() == nil || !isLoopbackAddr(conn.RemoteAddr().String()) {
		return nfs.MountStatusErrAcces, nil, nil
	}
	return h.inner.Mount(ctx, conn, req)
}

func (h *ldqNFSHandler) Change(_ billy.Filesystem) billy.Change {
	if h.core.readOnly {
		return nil
	}
	return ldqNoopBillyChange{}
}

func (h *ldqNFSHandler) FSStat(ctx context.Context, _ billy.Filesystem, stat *nfs.FSStat) error {
	total, free := h.core.Statfs(ctx)
	if stat != nil {
		stat.TotalSize = total
		stat.FreeSize = free
		stat.AvailableSize = free
		stat.CacheHint = h.core.cacheTTL
	}
	return nil
}

func (h *ldqNFSHandler) ToHandle(fs billy.Filesystem, p []string) []byte {
	return h.inner.ToHandle(fs, p)
}

func (h *ldqNFSHandler) FromHandle(fh []byte) (billy.Filesystem, []string, error) {
	return h.inner.FromHandle(fh)
}

func (h *ldqNFSHandler) InvalidateHandle(fs billy.Filesystem, fh []byte) error {
	return h.inner.InvalidateHandle(fs, fh)
}

func (h *ldqNFSHandler) HandleLimit() int {
	return h.inner.HandleLimit()
}
