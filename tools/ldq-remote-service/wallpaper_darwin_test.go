//go:build darwin

package tunnel

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestReadActiveMacWallpaperSnapshotLive(t *testing.T) {
	snap, src, err := readActiveWallpaperSnapshot(wallpaperCandidateSource{}, WallpaperSnapshot{})
	if err != nil {
		t.Fatalf("readActiveWallpaperSnapshot failed on macOS: %v", err)
	}
	if len(snap.JPEG) < 512 || snap.JPEG[0] != 0xFF || snap.JPEG[1] != 0xD8 {
		t.Fatalf("expected valid JPEG bytes from macOS wallpaper, got len=%d", len(snap.JPEG))
	}
	if len(snap.Hash) != 16 {
		t.Fatalf("expected 16-char wallpaper hash, got %q", snap.Hash)
	}
	if src.path == "" {
		t.Fatalf("expected non-empty wallpaper source path")
	}

	// Subsequent call with matching source must return cached snapshot immediately.
	cachedSnap, cachedSrc, err := readActiveWallpaperSnapshot(src, snap)
	if err != nil {
		t.Fatalf("cached readActiveWallpaperSnapshot failed: %v", err)
	}
	if cachedSrc != src || cachedSnap.Hash != snap.Hash || !bytes.Equal(cachedSnap.JPEG, snap.JPEG) {
		t.Fatalf("expected cached macOS wallpaper snapshot hit")
	}
}

func TestExtractLiveMacIndexPlistWithPlutil(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no user home directory")
	}
	indexPath := filepath.Join(home, "Library", "Application Support", "com.apple.wallpaper", "Store", "Index.plist")
	xmlBytes, err := convertPlistFileToXML(indexPath)
	if err != nil {
		t.Skipf("no com.apple.wallpaper Index.plist on this host: %v", err)
	}
	cands, err := extractMacWallpaperIndexCandidates(xmlBytes, home, convertPlistBytesToXML)
	if err != nil {
		t.Fatalf("extractMacWallpaperIndexCandidates(live): %v", err)
	}
	if len(cands) == 0 {
		t.Fatalf("expected at least 1 wallpaper candidate from live Index.plist")
	}
}
