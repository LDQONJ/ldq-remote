//go:build windows

package tunnel

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

func TestFormatWinFspVolumeLabelAndOptions(t *testing.T) {
	if isVirtualOrNetworkWindowsDrive(windows.DRIVE_FIXED, "NTFS") {
		t.Fatalf("NTFS fixed drive must not be virtual")
	}
	if isVirtualOrNetworkWindowsDrive(windows.DRIVE_FIXED, "exFAT") {
		t.Fatalf("exFAT fixed drive must not be virtual")
	}
	for _, tc := range []struct {
		dt uint32
		fs string
	}{
		{windows.DRIVE_REMOTE, "NTFS"},
		{windows.DRIVE_CDROM, "CDFS"},
		{windows.DRIVE_FIXED, "FUSE-rclone"},
		{windows.DRIVE_FIXED, "rclone"},
		{windows.DRIVE_FIXED, "LDQRemote"},
		{windows.DRIVE_FIXED, "Dokan"},
		{windows.DRIVE_FIXED, "WebDAV"},
	} {
		if !isVirtualOrNetworkWindowsDrive(tc.dt, tc.fs) {
			t.Fatalf("expected driveType=%d fs=%q to be virtual", tc.dt, tc.fs)
		}
	}

	vRoots := FileRootsResponse{
		OS:      "windows",
		PathSep: `\`,
		Roots: []FileRoot{
			{Name: "C:", Path: `C:\`, Kind: "drive", TotalBytes: 200 << 30, FreeBytes: 100 << 30},
			{Name: "D:", Path: `D:\`, Kind: "drive", TotalBytes: 2 << 40, FreeBytes: 1800 << 30, IsVirtual: true},
			{Name: "G:", Path: `G:\`, Kind: "drive", TotalBytes: 3 << 40, FreeBytes: 2800 << 30, IsVirtual: true},
		},
	}
	cache, err := newMountDiskCache(16)
	if err != nil {
		t.Fatalf("newMountDiskCache: %v", err)
	}
	defer cache.Close()
	wholeCore := newLDQMountCore("oci", newMockMountFileOps(), vRoots, "", false, time.Second, cache)
	if tot, free := wholeCore.Statfs(context.Background()); tot != 200<<30 || free != 100<<30 {
		t.Fatalf("whole-device Statfs must skip virtual drives: got total=%d free=%d", tot, free)
	}
	singleCore := newLDQMountCore("oci-g", newMockMountFileOps(), vRoots, `G:\`, false, time.Second, cache)
	if tot, free := singleCore.Statfs(context.Background()); tot != 3<<40 || free != 2800<<30 {
		t.Fatalf("single virtual drive Statfs must report its own size: got total=%d free=%d", tot, free)
	}

	if got := formatWinFspVolumeLabel("Mac Mini M4"); got != "LDQ远程磁盘-Mac Mini M4" {
		t.Fatalf("unexpected label: %q", got)
	}
	if got := formatWinFspVolumeLabel("a,b:c/d*e?"); got != "LDQ远程磁盘-a-b-c-d-e" {
		t.Fatalf("unexpected sanitized label: %q", got)
	}
	if got := formatWinFspVolumeLabel("   "); got != "LDQ远程磁盘" {
		t.Fatalf("unexpected blank label: %q", got)
	}
	long := formatWinFspVolumeLabel(strings.Repeat("设备名称很长测试", 8))
	if utf8.RuneCountInString(long) > 32 {
		t.Fatalf("label exceeds 32 runes (%d): %q", utf8.RuneCountInString(long), long)
	}

	opts := buildWinFspMountOptions("sg2,prod", true, 5*time.Second)
	if !slices.Contains(opts, "volname=LDQ远程磁盘-sg2-prod") {
		t.Fatalf("missing sanitized volname in opts: %#v", opts)
	}
	if !slices.Contains(opts, "ro") {
		t.Fatalf("missing ro flag in opts: %#v", opts)
	}
	if !slices.Contains(opts, "attr_timeout=5") || !slices.Contains(opts, "entry_timeout=5") {
		t.Fatalf("missing cache timeout opts: %#v", opts)
	}
}

func TestWinFspLiveMountLifecycle(t *testing.T) {
	st := DetectWinFsp()
	if !st.Installed {
		t.Skip("WinFsp not installed on this machine")
	}

	drive, err := normalizeWindowsDriveLetter("")
	if err != nil {
		t.Fatalf("pick free drive: %v", err)
	}
	mock := newMockMountFileOps()
	roots, err := mock.Roots(context.Background())
	if err != nil {
		t.Fatalf("mock roots: %v", err)
	}
	diskCache, err := newMountDiskCache(64)
	if err != nil {
		t.Fatalf("newMountDiskCache: %v", err)
	}
	defer diskCache.Close()

	core := newLDQMountCore("TestBox", mock, roots, "", false, 2*time.Second, diskCache)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyCh := make(chan ForegroundMountReadyInfo, 1)
	unmountedCh := make(chan struct{}, 1)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- mountWinFspCore(ctx, core, roots, drive, ForegroundMountOptions{
			OnReady: func(info ForegroundMountReadyInfo) {
				readyCh <- info
			},
			OnUnmounted: func(_ bool) {
				unmountedCh <- struct{}{}
			},
		})
	}()

	var ready ForegroundMountReadyInfo
	select {
	case ready = <-readyCh:
	case mErr := <-doneCh:
		t.Fatalf("mountWinFspCore exited before ready: %v", mErr)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for WinFsp mount ready on %s", drive)
	}
	if ready.Backend != "winfsp" || ready.MountPoint != drive {
		t.Fatalf("unexpected ready info: %#v", ready)
	}

	root := drive + `\`
	// Check custom volume label & remote disk capacity (100 GiB total / 60 GiB free).
	rootPtr, _ := windows.UTF16PtrFromString(root)
	var volNameBuf [260]uint16
	var fsNameBuf [260]uint16
	if err := windows.GetVolumeInformation(rootPtr, &volNameBuf[0], uint32(len(volNameBuf)), nil, nil, nil, &fsNameBuf[0], uint32(len(fsNameBuf))); err != nil {
		t.Fatalf("GetVolumeInformation(%s): %v", root, err)
	}
	gotLabel := windows.UTF16ToString(volNameBuf[:])
	gotFS := windows.UTF16ToString(fsNameBuf[:])
	t.Logf("WinFsp mounted %s label=%q fs=%q", root, gotLabel, gotFS)
	if gotLabel != "LDQ远程磁盘-TestBox" {
		t.Fatalf("unexpected volume label: got %q want %q", gotLabel, "LDQ远程磁盘-TestBox")
	}

	var freeAvail, totalBytes, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(rootPtr, &freeAvail, &totalBytes, &totalFree); err != nil {
		t.Fatalf("GetDiskFreeSpaceEx(%s): %v", root, err)
	}
	t.Logf("WinFsp capacity total=%d free=%d", totalBytes, freeAvail)
	if totalBytes != 100<<30 || freeAvail != 60<<30 {
		t.Fatalf("unexpected capacity: total=%d free=%d (want %d / %d)", totalBytes, freeAvail, uint64(100<<30), uint64(60<<30))
	}

	// Read existing file & directory.
	data, err := os.ReadFile(filepath.Join(root, "docs", "a.txt"))
	if err != nil || string(data) != "hello world" {
		t.Fatalf("read existing file: data=%q err=%v", string(data), err)
	}

	// Mkdir, write, random-offset WriteAt, truncate, rename, read back.
	subDir := filepath.Join(root, "newdir")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	fileA := filepath.Join(subDir, "note.txt")
	f, err := os.Create(fileA)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := f.Write([]byte("0123456789")); err != nil {
		_ = f.Close()
		t.Fatalf("Write: %v", err)
	}
	if _, err := f.WriteAt([]byte("ABCD"), 3); err != nil {
		_ = f.Close()
		t.Fatalf("WriteAt: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, err := os.ReadFile(fileA)
	if err != nil || string(got) != "012ABCD789" {
		t.Fatalf("random write mismatch: got %q err=%v", string(got), err)
	}

	// >50 MiB write & read to prove WebClient 50 MB limit is gone.
	bigPath := filepath.Join(subDir, "big.bin")
	bigSize := 55 * 1024 * 1024
	pattern := bytes.Repeat([]byte("LDQ-WINFSP-55MB!"), 64*1024) // 1 MiB
	bf, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("Create big: %v", err)
	}
	for i := 0; i < 55; i++ {
		if _, err := bf.Write(pattern); err != nil {
			_ = bf.Close()
			t.Fatalf("Write big chunk %d: %v", i, err)
		}
	}
	if err := bf.Close(); err != nil {
		t.Fatalf("Close big: %v", err)
	}
	stInfo, err := os.Stat(bigPath)
	if err != nil || stInfo.Size() != int64(bigSize) {
		t.Fatalf("Stat big: info=%v err=%v", stInfo, err)
	}
	mock.mu.Lock()
	ent, inMock := mock.entries["/newdir/big.bin"]
	mockLen := -1
	if ent != nil {
		mockLen = len(ent.data)
	}
	mock.mu.Unlock()
	t.Logf("after Close big: inMock=%v mockLen=%d (want %d)", inMock, mockLen, bigSize)
	// Verify tail read via ReadAt.
	rf, err := os.Open(bigPath)
	if err != nil {
		t.Fatalf("Open big: %v", err)
	}
	tail := make([]byte, 16)
	if _, err := rf.ReadAt(tail, int64(bigSize-16)); err != nil {
		_ = rf.Close()
		t.Fatalf("ReadAt tail: %v", err)
	}
	_ = rf.Close()
	if string(tail) != "LDQ-WINFSP-55MB!" {
		t.Fatalf("unexpected tail bytes: %q", string(tail))
	}

	// Rename & delete & rmdir.
	fileB := filepath.Join(subDir, "renamed.txt")
	if err := os.Rename(fileA, fileB); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := os.Remove(fileB); err != nil {
		t.Fatalf("Remove renamed: %v", err)
	}
	if err := os.Remove(bigPath); err != nil {
		t.Fatalf("Remove big: %v", err)
	}
	if err := os.Remove(subDir); err != nil {
		t.Fatalf("Rmdir: %v", err)
	}

	// Clean unmount.
	cancel()
	select {
	case mErr := <-doneCh:
		if mErr != nil {
			t.Fatalf("mountWinFspCore returned error on unmount: %v", mErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for WinFsp unmount on %s", drive)
	}
	select {
	case <-unmountedCh:
	default:
		t.Fatalf("expected OnUnmounted callback to fire")
	}
	// Wait briefly for OS drive table cleanup and confirm drive is gone.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(root); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("expected drive %s to disappear after unmount", root)
}
