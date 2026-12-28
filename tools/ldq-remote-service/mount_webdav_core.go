package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"
)

func generateWebDAVPrefix() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "/ldq-" + hex.EncodeToString(b[:])
	}
	return "/ldq-mount"
}

// generateWebDAVSharePrefix puts the high-entropy token in the first segment and the human-readable
// label in the final segment so Windows Explorer always displays "LDQ远程磁盘-<设备名>" even without registry labels.
func generateWebDAVSharePrefix(label string) string {
	token := generateWebDAVPrefix()
	safe := SanitizeMountDirName(label)
	if safe == "" || safe == "device" {
		return token
	}
	return token + "/" + safe
}

func isLoopbackAddr(addr string) bool {
	if addr == "" {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

type ldqWebDAVFS struct {
	core *ldqMountCore
}

func (fs *ldqWebDAVFS) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	return fs.core.Mkdir(ctx, cleanMountRelPath(name))
}

func (fs *ldqWebDAVFS) RemoveAll(ctx context.Context, name string) error {
	return fs.core.Delete(ctx, cleanMountRelPath(name), false)
}

func (fs *ldqWebDAVFS) Rename(ctx context.Context, oldName, newName string) error {
	return fs.core.Move(ctx, cleanMountRelPath(oldName), cleanMountRelPath(newName))
}

func (fs *ldqWebDAVFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	rel := cleanMountRelPath(name)
	ent, exists, err := fs.core.StatRel(ctx, rel)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, os.ErrNotExist
	}
	return fs.core.FileInfoForRel(rel, ent), nil
}

func (fs *ldqWebDAVFS) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	rel := cleanMountRelPath(name)
	remotePath, isVRoot, ok := fs.core.mapper.MountRelToRemote(rel)
	if !ok {
		return nil, os.ErrNotExist
	}

	accMode := flag & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR)
	wantWrite := accMode == os.O_WRONLY || accMode == os.O_RDWR || (flag&os.O_CREATE) != 0 || (flag&os.O_TRUNC) != 0 || (flag&os.O_APPEND) != 0
	if wantWrite && fs.core.readOnly {
		return nil, os.ErrPermission
	}

	ent, exists, err := fs.core.StatRemote(ctx, remotePath, isVRoot)
	if err != nil {
		return nil, err
	}

	if wantWrite {
		if isVRoot {
			return nil, os.ErrPermission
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
		return &ldqWebDAVFile{
			core:  fs.core,
			rel:   rel,
			ent:   ent,
			wf:    wf,
			isDir: false,
		}, nil
	}

	if !exists {
		return nil, os.ErrNotExist
	}
	if ent.IsDir {
		return &ldqWebDAVFile{
			core:  fs.core,
			rel:   rel,
			ent:   ent,
			isDir: true,
		}, nil
	}
	return &ldqWebDAVFile{
		core:  fs.core,
		rel:   rel,
		ent:   ent,
		rf:    fs.core.OpenReadFile(remotePath, ent),
		isDir: false,
	}, nil
}

type ldqWebDAVFile struct {
	core  *ldqMountCore
	rel   string
	ent   FileEntry
	isDir bool

	rf *ldqMountReadFile
	wf *ldqMountWriteFile

	dirMu      sync.Mutex
	dirLoaded  bool
	dirEntries []os.FileInfo
	dirPos     int
}

func (f *ldqWebDAVFile) Read(p []byte) (int, error) {
	if f.wf != nil {
		return f.wf.Read(p)
	}
	if f.rf != nil {
		return f.rf.Read(p)
	}
	return 0, errors.New("is a directory")
}

func (f *ldqWebDAVFile) Write(p []byte) (int, error) {
	if f.wf == nil {
		return 0, os.ErrPermission
	}
	return f.wf.Write(p)
}

func (f *ldqWebDAVFile) Seek(offset int64, whence int) (int64, error) {
	if f.wf != nil {
		return f.wf.Seek(offset, whence)
	}
	if f.rf != nil {
		return f.rf.Seek(offset, whence)
	}
	return 0, os.ErrInvalid
}

func (f *ldqWebDAVFile) Stat() (os.FileInfo, error) {
	ent := f.ent
	if f.wf != nil {
		sz, mt := f.wf.SizeAndMod()
		ent.Size = sz
		ent.ModTimeMs = mt.UnixMilli()
	}
	return f.core.FileInfoForRel(f.rel, ent), nil
}

func (f *ldqWebDAVFile) Readdir(count int) ([]os.FileInfo, error) {
	if !f.isDir {
		return nil, errors.New("not a directory")
	}
	f.dirMu.Lock()
	defer f.dirMu.Unlock()

	if !f.dirLoaded {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		entries, err := f.core.ListDirRel(ctx, f.rel)
		cancel()
		if err != nil {
			return nil, err
		}
		infos := make([]os.FileInfo, 0, len(entries))
		for _, e := range entries {
			childRel := e.Name
			if f.rel != "" {
				childRel = f.rel + "/" + e.Name
			}
			infos = append(infos, f.core.FileInfoForRel(childRel, e))
		}
		f.dirEntries = infos
		f.dirLoaded = true
		f.dirPos = 0
	}

	if count <= 0 {
		if f.dirPos >= len(f.dirEntries) {
			return nil, nil
		}
		out := f.dirEntries[f.dirPos:]
		f.dirPos = len(f.dirEntries)
		return out, nil
	}
	if f.dirPos >= len(f.dirEntries) {
		return nil, io.EOF
	}
	end := f.dirPos + count
	if end > len(f.dirEntries) {
		end = len(f.dirEntries)
	}
	out := f.dirEntries[f.dirPos:end]
	f.dirPos = end
	return out, nil
}

func (f *ldqWebDAVFile) Close() error {
	if f.wf != nil {
		return f.wf.Close()
	}
	if f.rf != nil {
		return f.rf.Close()
	}
	return nil
}

// newLocalWebDAVHandler exposes core strictly on loopback under a high-entropy URL prefix.
func newLocalWebDAVHandler(core *ldqMountCore, prefix string) http.Handler {
	cleanPrefix := "/" + strings.Trim(strings.TrimSpace(prefix), "/")
	if cleanPrefix == "/" {
		cleanPrefix = generateWebDAVPrefix()
	}
	dav := &webdav.Handler{
		Prefix:     cleanPrefix,
		FileSystem: &ldqWebDAVFS{core: core},
		LockSystem: webdav.NewMemLS(),
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackAddr(r.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// Windows WebClient probes OPTIONS / before accessing the share subpath.
		if r.URL.Path == "/" && r.Method == http.MethodOptions {
			w.Header().Set("DAV", "1, 2")
			w.Header().Set("MS-Author-Via", "DAV")
			w.Header().Set("Allow", "OPTIONS, PROPFIND")
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.URL.Path != cleanPrefix && !strings.HasPrefix(r.URL.Path, cleanPrefix+"/") {
			http.NotFound(w, r)
			return
		}
		if core.readOnly {
			switch r.Method {
			case "PUT", "MKCOL", "DELETE", "MOVE", "COPY", "PROPPATCH":
				http.Error(w, "read-only mount", http.StatusForbidden)
				return
			}
		}
		if r.Method == http.MethodOptions {
			w.Header().Set("MS-Author-Via", "DAV")
		}
		dav.ServeHTTP(w, r)
	})
}
