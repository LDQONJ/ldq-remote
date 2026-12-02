//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
)

func TestWinShellIconStructLayoutAndExtraction(t *testing.T) {
	if runtime.GOARCH == "amd64" {
		if got := unsafe.Sizeof(winIconInfo{}); got != 32 {
			t.Fatalf("unexpected winIconInfo size: %d", got)
		}
		if got := unsafe.Sizeof(shFileInfoW{}); got != 696 {
			t.Fatalf("unexpected shFileInfoW size: %d", got)
		}
		if got := unsafe.Sizeof(winBitmapInfoHeader{}); got != 40 {
			t.Fatalf("unexpected winBitmapInfoHeader size: %d", got)
		}
	}

	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	cache := newWinShellIconCache()
	defer cache.Close()

	reqs := []FileIconRequest{
		{Key: "ext:.txt", Path: "sample.txt", IsLocal: false},
		{Key: "dir:generic", Path: "/storage/emulated/0/Download", IsDir: true, IsLocal: false},
		{Key: "drive:local:c:\\", Path: `C:\`, IsDrive: true, IsDir: true, IsLocal: true},
		{Key: "drive:remote", Path: "/", IsDrive: true, IsDir: true, IsLocal: false},
		{Key: "path:local:exe", Path: exePath, IsLocal: true},
	}

	icons := cache.GetBatch(reqs)
	for _, r := range reqs {
		dataURL := icons[r.Key]
		if !strings.HasPrefix(dataURL, "data:image/png;base64,") {
			t.Fatalf("missing PNG dataURL for %s: %q", r.Key, dataURL)
		}
		raw, decErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, "data:image/png;base64,"))
		if decErr != nil {
			t.Fatalf("base64 decode %s: %v", r.Key, decErr)
		}
		img, pngErr := png.Decode(bytes.NewReader(raw))
		if pngErr != nil {
			t.Fatalf("png decode %s: %v", r.Key, pngErr)
		}
		b := img.Bounds()
		if b.Dx() < 16 || b.Dy() < 16 {
			t.Fatalf("unexpected icon dimensions for %s: %v", r.Key, b)
		}
		hasVisiblePixel := false
		for y := b.Min.Y; y < b.Max.Y && !hasVisiblePixel; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				_, _, _, a := img.At(x, y).RGBA()
				if a > 0 {
					hasVisiblePixel = true
					break
				}
			}
		}
		if !hasVisiblePixel {
			t.Fatalf("decoded icon for %s is completely transparent", r.Key)
		}
	}

	cache.Clear()
	iconsAfterClear := cache.GetBatch(reqs[:2])
	if len(iconsAfterClear) != 2 {
		t.Fatalf("expected 2 re-extracted icons after Clear(), got %d", len(iconsAfterClear))
	}
}

func TestIsEditableTextFileAndRemoteParentDir(t *testing.T) {
	dir := t.TempDir()

	txtPath := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(txtPath, []byte("hello"), 0644)
	if !isEditableTextFile(txtPath, "notes.txt") {
		t.Fatalf("expected .txt to be editable text")
	}

	pngPath := filepath.Join(dir, "pic.png")
	_ = os.WriteFile(pngPath, []byte("fake"), 0644)
	if isEditableTextFile(pngPath, "pic.png") {
		t.Fatalf("expected .png to NOT be editable text")
	}

	// Multi-byte UTF-8 crossing the 8192-byte probe boundary should still be detected as text.
	boundaryFile := filepath.Join(dir, "README_CUSTOM")
	chunk := strings.Repeat("a", 8190) + "中" + strings.Repeat("文", 40)
	_ = os.WriteFile(boundaryFile, []byte(chunk), 0644)
	if !isEditableTextFile(boundaryFile, "README_CUSTOM") {
		t.Fatalf("expected boundary UTF-8 text file to be editable")
	}

	binFile := filepath.Join(dir, "blob_no_ext")
	_ = os.WriteFile(binFile, []byte{'A', 'B', 0x00, 'C'}, 0644)
	if isEditableTextFile(binFile, "blob_no_ext") {
		t.Fatalf("expected NUL-containing file to NOT be editable text")
	}

	cases := []struct {
		in   string
		want string
	}{
		{`E:\Desktop\hello.txt`, `E:\Desktop`},
		{`C:\a.txt`, `C:\`},
		{`/storage/emulated/0/Download/note.md`, `/storage/emulated/0/Download`},
		{`/init.rc`, `/`},
	}
	for _, tc := range cases {
		if got := remoteParentDir(tc.in); got != tc.want {
			t.Fatalf("remoteParentDir(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRemoteFileEditManagerAutoSyncOnInPlaceAndAtomicSave(t *testing.T) {
	tmpDir := t.TempDir()
	slotDir := filepath.Join(tmpDir, "peer1", "slot1")
	if err := os.MkdirAll(slotDir, 0755); err != nil {
		t.Fatal(err)
	}
	localPath := filepath.Join(slotDir, "config.ini")
	if err := os.WriteFile(localPath, []byte("v1=init\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var uploaded []string
	var events []RemoteFileSyncEvent

	mgr := newRemoteFileEditManager(
		tmpDir,
		func(_ context.Context, _ string, lp, _ string) error {
			data, rErr := os.ReadFile(lp)
			if rErr != nil {
				return rErr
			}
			mu.Lock()
			uploaded = append(uploaded, string(data))
			mu.Unlock()
			return nil
		},
		func(ev RemoteFileSyncEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	)
	mgr.pollInterval = 20 * time.Millisecond
	mgr.settleDuration = 40 * time.Millisecond
	defer mgr.Close()

	st, _ := os.Stat(localPath)
	initHash, _ := computeFileSHA256(localPath)
	mgr.Track("client:pc", `E:\Desktop\config.ini`, localPath, initHash, st.ModTime().UnixNano(), st.Size())

	// 1. Touch mtime without changing bytes -> should NOT upload.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(localPath, future, future)
	time.Sleep(160 * time.Millisecond)
	mu.Lock()
	if len(uploaded) != 0 {
		t.Fatalf("expected 0 uploads when content unchanged, got %v", uploaded)
	}
	mu.Unlock()

	// 2. In-place edit -> triggers automatic sync.
	if err := os.WriteFile(localPath, []byte("v2=in_place\n"), 0644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		cnt := len(uploaded)
		mu.Unlock()
		if cnt >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	mu.Lock()
	if len(uploaded) != 1 || uploaded[0] != "v2=in_place\n" {
		t.Fatalf("in-place sync mismatch: uploaded=%v", uploaded)
	}
	mu.Unlock()

	// 3. Atomic temp-file rename save (emulating Notepad++/VS Code).
	tmpSave := filepath.Join(slotDir, "config.ini.tmp")
	if err := os.WriteFile(tmpSave, []byte("v3=atomic_rename\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(localPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpSave, localPath); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		cnt := len(uploaded)
		mu.Unlock()
		if cnt >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	mu.Lock()
	if len(uploaded) != 2 || uploaded[1] != "v3=atomic_rename\n" {
		t.Fatalf("atomic save sync mismatch: uploaded=%v", uploaded)
	}
	if len(events) < 2 || !events[1].OK || events[1].RemoteDir != `E:\Desktop` {
		t.Fatalf("unexpected sync events: %+v", events)
	}
	mu.Unlock()

	// 4. Paused re-download should NOT trigger upload.
	mgr.SetPaused("client:pc", `E:\Desktop\config.ini`, true)
	if err := os.WriteFile(localPath, []byte("v4=from_remote\n"), 0644); err != nil {
		t.Fatal(err)
	}
	st4, _ := os.Stat(localPath)
	hash4, _ := computeFileSHA256(localPath)
	mgr.Track("client:pc", `E:\Desktop\config.ini`, localPath, hash4, st4.ModTime().UnixNano(), st4.Size())
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	if len(uploaded) != 2 {
		t.Fatalf("expected no upload during re-download, got %v", uploaded)
	}
	mu.Unlock()
}
