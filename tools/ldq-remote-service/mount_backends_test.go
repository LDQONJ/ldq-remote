package tunnel

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	nfs "github.com/willscott/go-nfs"
)

type memMountEntry struct {
	isDir bool
	data  []byte
	modMs int64
}

type mockMountFileOps struct {
	mu      sync.Mutex
	entries map[string]*memMountEntry
}

func newMockMountFileOps() *mockMountFileOps {
	now := time.Now().UnixMilli()
	return &mockMountFileOps{
		entries: map[string]*memMountEntry{
			"/":           {isDir: true, modMs: now},
			"/docs":       {isDir: true, modMs: now},
			"/docs/a.txt": {isDir: false, data: []byte("hello world"), modMs: now},
		},
	}
}

func (m *mockMountFileOps) clean(p string) string {
	c := path.Clean("/" + strings.TrimSpace(p))
	return c
}

func (m *mockMountFileOps) Roots(context.Context) (FileRootsResponse, error) {
	return FileRootsResponse{
		OS:      "linux",
		PathSep: "/",
		Roots: []FileRoot{
			{Name: "/", Path: "/", Kind: "root", TotalBytes: 100 << 30, FreeBytes: 60 << 30},
		},
	}, nil
}

func (m *mockMountFileOps) ListDir(_ context.Context, remoteDir string) (FileListResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := m.clean(remoteDir)
	if e, ok := m.entries[dir]; !ok || !e.isDir {
		return FileListResponse{}, os.ErrNotExist
	}
	var out []FileEntry
	for p, e := range m.entries {
		if p == dir {
			continue
		}
		if path.Dir(p) == dir {
			out = append(out, FileEntry{
				Name:      path.Base(p),
				Path:      p,
				IsDir:     e.isDir,
				Size:      int64(len(e.data)),
				ModTimeMs: e.modMs,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return FileListResponse{Entries: out}, nil
}

func (m *mockMountFileOps) Stat(_ context.Context, remotePath string) (FileEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.clean(remotePath)
	e, ok := m.entries[p]
	if !ok {
		return FileEntry{}, os.ErrNotExist
	}
	return FileEntry{
		Name:      path.Base(p),
		Path:      p,
		IsDir:     e.isDir,
		Size:      int64(len(e.data)),
		ModTimeMs: e.modMs,
	}, nil
}

func (m *mockMountFileOps) Mkdir(_ context.Context, parentDir, name string) (FileEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.clean(path.Join(parentDir, name))
	if _, exists := m.entries[p]; exists {
		return FileEntry{}, os.ErrExist
	}
	now := time.Now().UnixMilli()
	m.entries[p] = &memMountEntry{isDir: true, modMs: now}
	return FileEntry{Name: name, Path: p, IsDir: true, ModTimeMs: now}, nil
}

func (m *mockMountFileOps) Delete(_ context.Context, paths []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, raw := range paths {
		p := m.clean(raw)
		prefix := p + "/"
		for k := range m.entries {
			if k == p || strings.HasPrefix(k, prefix) {
				delete(m.entries, k)
			}
		}
	}
	return nil
}

func (m *mockMountFileOps) Move(_ context.Context, oldPath, newPath string, _ bool) (FileEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	op := m.clean(oldPath)
	np := m.clean(newPath)
	e, ok := m.entries[op]
	if !ok {
		return FileEntry{}, os.ErrNotExist
	}
	delete(m.entries, op)
	m.entries[np] = e
	return FileEntry{Name: path.Base(np), Path: np, IsDir: e.isDir, Size: int64(len(e.data)), ModTimeMs: e.modMs}, nil
}

func (m *mockMountFileOps) Rename(ctx context.Context, oldPath, newName string) (FileEntry, error) {
	return m.Move(ctx, oldPath, path.Join(path.Dir(m.clean(oldPath)), newName), true)
}

func (m *mockMountFileOps) Truncate(_ context.Context, remotePath string, size int64) (FileEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.clean(remotePath)
	e, ok := m.entries[p]
	if !ok {
		return FileEntry{}, os.ErrNotExist
	}
	if size < int64(len(e.data)) {
		e.data = append([]byte(nil), e.data[:size]...)
	} else if size > int64(len(e.data)) {
		buf := make([]byte, size)
		copy(buf, e.data)
		e.data = buf
	}
	e.modMs = time.Now().UnixMilli()
	return FileEntry{Name: path.Base(p), Path: p, Size: int64(len(e.data)), ModTimeMs: e.modMs}, nil
}

func (m *mockMountFileOps) PullRange(_ context.Context, remotePath string, off, length int64) ([]byte, int64, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.clean(remotePath)
	e, ok := m.entries[p]
	if !ok {
		return nil, 0, 0, false, os.ErrNotExist
	}
	total := int64(len(e.data))
	if off >= total {
		return nil, total, e.modMs, true, nil
	}
	end := off + length
	if end > total {
		end = total
	}
	cp := make([]byte, end-off)
	copy(cp, e.data[off:end])
	return cp, total, e.modMs, true, nil
}

func (m *mockMountFileOps) PullToFile(_ context.Context, remotePath string, dst *os.File) (int64, int64, error) {
	m.mu.Lock()
	p := m.clean(remotePath)
	e, ok := m.entries[p]
	var data []byte
	var mod int64
	if ok {
		data = append([]byte(nil), e.data...)
		mod = e.modMs
	}
	m.mu.Unlock()
	if !ok {
		return 0, 0, os.ErrNotExist
	}
	n, err := dst.Write(data)
	return int64(n), mod, err
}

func (m *mockMountFileOps) PushFromReader(_ context.Context, destDir, fileName string, _ int64, modMs int64, src io.Reader) (string, error) {
	data, err := io.ReadAll(src)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.clean(path.Join(destDir, fileName))
	if modMs <= 0 {
		modMs = time.Now().UnixMilli()
	}
	m.entries[p] = &memMountEntry{isDir: false, data: data, modMs: modMs}
	return p, nil
}

func newTestMountCore(t *testing.T, readOnly bool) (*ldqMountCore, *mockMountFileOps) {
	t.Helper()
	cache, err := newMountDiskCache(16)
	if err != nil {
		t.Fatalf("newMountDiskCache: %v", err)
	}
	t.Cleanup(cache.Close)
	ops := newMockMountFileOps()
	roots, _ := ops.Roots(context.Background())
	core := newLDQMountCore("test-peer", ops, roots, "", readOnly, 2*time.Second, cache)
	return core, ops
}

func TestLocalWebDAVHandlerRoundTripAndSecurity(t *testing.T) {
	core, _ := newTestMountCore(t, false)
	const prefix = "/ldq-secret-prefix"
	handler := newLocalWebDAVHandler(core, prefix)

	doReq := func(method, target string, body string, remoteAddr string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.RemoteAddr = remoteAddr
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	// Non-loopback client must be rejected.
	if rr := doReq("GET", prefix+"/docs/a.txt", "", "203.0.113.5:1234", nil); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback, got %d", rr.Code)
	}
	// Wrong prefix must return 404.
	if rr := doReq("GET", "/other/docs/a.txt", "", "127.0.0.1:1234", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for wrong prefix, got %d", rr.Code)
	}
	// OPTIONS / advertises DAV without exposing directory contents.
	if rr := doReq("OPTIONS", "/", "", "127.0.0.1:1234", nil); rr.Code != http.StatusOK || rr.Header().Get("MS-Author-Via") != "DAV" {
		t.Fatalf("unexpected OPTIONS / response: code=%d hdr=%v", rr.Code, rr.Header())
	}
	// PROPFIND on root lists docs.
	if rr := doReq("PROPFIND", prefix+"/", "", "127.0.0.1:1234", map[string]string{"Depth": "1"}); rr.Code != http.StatusMultiStatus || !strings.Contains(rr.Body.String(), "docs") {
		t.Fatalf("unexpected PROPFIND response: code=%d body=%s", rr.Code, rr.Body.String())
	}
	// GET existing file & Range read.
	if rr := doReq("GET", prefix+"/docs/a.txt", "", "127.0.0.1:1234", nil); rr.Code != http.StatusOK || rr.Body.String() != "hello world" {
		t.Fatalf("unexpected GET: code=%d body=%q", rr.Code, rr.Body.String())
	}
	if rr := doReq("GET", prefix+"/docs/a.txt", "", "127.0.0.1:1234", map[string]string{"Range": "bytes=6-10"}); rr.Code != http.StatusPartialContent || rr.Body.String() != "world" {
		t.Fatalf("unexpected Range GET: code=%d body=%q", rr.Code, rr.Body.String())
	}
	// MKCOL, PUT, MOVE, DELETE.
	if rr := doReq("MKCOL", prefix+"/work", "", "127.0.0.1:1234", nil); rr.Code != http.StatusCreated {
		t.Fatalf("MKCOL failed: code=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := doReq("PUT", prefix+"/work/note.txt", "ldq-dav-ok", "127.0.0.1:1234", nil); rr.Code != http.StatusCreated && rr.Code != http.StatusNoContent {
		t.Fatalf("PUT failed: code=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := doReq("MOVE", prefix+"/work/note.txt", "", "127.0.0.1:1234", map[string]string{"Destination": "http://example.com" + prefix + "/work/renamed.txt"}); rr.Code != http.StatusCreated && rr.Code != http.StatusNoContent {
		t.Fatalf("MOVE failed: code=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := doReq("GET", prefix+"/work/renamed.txt", "", "127.0.0.1:1234", nil); rr.Code != http.StatusOK || rr.Body.String() != "ldq-dav-ok" {
		t.Fatalf("GET after MOVE failed: code=%d body=%q", rr.Code, rr.Body.String())
	}
	if rr := doReq("DELETE", prefix+"/work/renamed.txt", "", "127.0.0.1:1234", nil); rr.Code != http.StatusNoContent {
		t.Fatalf("DELETE failed: code=%d body=%s", rr.Code, rr.Body.String())
	}

	// Read-only handler blocks writes.
	roCore, _ := newTestMountCore(t, true)
	roHandler := newLocalWebDAVHandler(roCore, prefix)
	req := httptest.NewRequest("PUT", prefix+"/docs/a.txt", strings.NewReader("blocked"))
	req.RemoteAddr = "127.0.0.1:1234"
	rr := httptest.NewRecorder()
	roHandler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only PUT, got %d", rr.Code)
	}
}

func TestLocalBillyFSAndNFSHandler(t *testing.T) {
	core, _ := newTestMountCore(t, false)
	bfs := newLDQBillyFS(core)

	entries, err := bfs.ReadDir("/docs")
	if err != nil || len(entries) != 1 || entries[0].Name() != "a.txt" {
		t.Fatalf("unexpected ReadDir /docs: %+v err=%v", entries, err)
	}
	rf, err := bfs.Open("/docs/a.txt")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	buf := make([]byte, 5)
	if n, rErr := rf.ReadAt(buf, 6); rErr != nil && rErr != io.EOF || string(buf[:n]) != "world" {
		t.Fatalf("ReadAt got %q n=%d err=%v", buf[:n], n, rErr)
	}
	_ = rf.Close()

	if err := bfs.MkdirAll("/nested/sub", 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	wf, err := bfs.Create("/nested/sub/test.bin")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := wf.Write([]byte("abcdef")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := wf.Truncate(4); err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	if err := wf.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	rf2, err := bfs.Open("/nested/sub/test.bin")
	if err != nil {
		t.Fatalf("Open written: %v", err)
	}
	got, _ := io.ReadAll(rf2)
	_ = rf2.Close()
	if !bytes.Equal(got, []byte("abcd")) {
		t.Fatalf("unexpected file content: %q", got)
	}

	if err := bfs.Rename("/nested/sub/test.bin", "/nested/moved.bin"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := bfs.Remove("/nested/moved.bin"); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	h := newLocalNFSHandler(core)
	var st nfs.FSStat
	if err := h.FSStat(context.Background(), bfs, &st); err != nil {
		t.Fatalf("FSStat: %v", err)
	}
	if st.TotalSize != 100<<30 || st.FreeSize != 60<<30 {
		t.Fatalf("unexpected FSStat: %+v", st)
	}
	if h.Change(bfs) == nil {
		t.Fatalf("expected non-nil Change handler for rw mount")
	}

	roCore, _ := newTestMountCore(t, true)
	roHandler := newLocalNFSHandler(roCore)
	if roHandler.Change(newLDQBillyFS(roCore)) != nil {
		t.Fatalf("expected nil Change handler for read-only mount")
	}
}

func TestNormalizeAndValidateMountRuleForOS(t *testing.T) {
	winAuto := NormalizeMountRuleForOS(MountRule{MountPoint: ""}, "Mac Mini", "windows")
	if winAuto.MountPoint != "" {
		t.Fatalf("expected blank windows mountpoint for auto drive, got %q", winAuto.MountPoint)
	}
	if err := ValidateMountRuleForOS(winAuto, "windows"); err != nil {
		t.Fatalf("unexpected error for auto windows mountpoint: %v", err)
	}
	winLetter := NormalizeMountRuleForOS(MountRule{MountPoint: `z\`}, "Mac Mini", "windows")
	if winLetter.MountPoint != "Z:" {
		t.Fatalf("expected normalized drive Z:, got %q", winLetter.MountPoint)
	}
	if err := ValidateMountRuleForOS(winLetter, "windows"); err != nil {
		t.Fatalf("unexpected error for Z:: %v", err)
	}
	if err := ValidateMountRuleForOS(MountRule{MountPoint: "bad-dir"}, "windows"); err == nil {
		t.Fatalf("expected error for invalid windows drive letter")
	}

	dir := t.TempDir()
	r := MountRule{ID: "mnt-test-1", Name: "work", RemotePath: "/work", MountPoint: "Y:", Enabled: true}
	if err := SaveDesktopMountRules(dir, "peer-a", []MountRule{r}); err != nil {
		t.Fatalf("SaveDesktopMountRules: %v", err)
	}
	loaded, err := LoadDesktopMounts(dir)
	if err != nil || len(loaded["peer-a"]) != 1 || loaded["peer-a"][0].MountPoint != "Y:" {
		t.Fatalf("unexpected loaded mounts: %+v err=%v", loaded, err)
	}
	if err := RemoveDesktopMountsForPeer(dir, "peer-a"); err != nil {
		t.Fatalf("RemoveDesktopMountsForPeer: %v", err)
	}
	loaded, err = LoadDesktopMounts(dir)
	if err != nil || len(loaded) != 0 {
		t.Fatalf("expected empty mounts after remove, got %+v err=%v", loaded, err)
	}
}
