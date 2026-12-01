//go:build windows

package tunnel

import (
	"bytes"
	"image/jpeg"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsDefaultWallpaperFallbacksAndLiveSnapshot(t *testing.T) {
	dark := collectWindowsDefaultWallpaperFallbacks(true)
	light := collectWindowsDefaultWallpaperFallbacks(false)
	if len(dark) == 0 || !strings.EqualFold(filepath.Base(dark[0]), "img19.jpg") {
		t.Fatalf("expected dark fallback list to prioritize img19.jpg, got %v", dark)
	}
	if len(light) == 0 || !strings.EqualFold(filepath.Base(light[0]), "img0.jpg") {
		t.Fatalf("expected light fallback list to prioritize img0.jpg, got %v", light)
	}
	if !isSpotlightPlaceholderPath(`C:\Windows\web\wallpaper\spotlight\img50.jpg`) {
		t.Fatalf("expected img50.jpg to be recognized as spotlight placeholder")
	}

	snap, src, err := readActiveWallpaperSnapshot(wallpaperCandidateSource{}, WallpaperSnapshot{})
	if err != nil {
		t.Fatalf("readActiveWallpaperSnapshot failed: %v", err)
	}
	if src.path == "" || snap.Hash == "" || len(snap.JPEG) == 0 {
		t.Fatalf("unexpected empty snapshot: src=%+v hash=%q len=%d", src, snap.Hash, len(snap.JPEG))
	}
	if strings.Contains(strings.ToLower(src.path), `windows\img0.jpg`) {
		t.Logf("note: live snapshot resolved to img0.jpg (%s)", src.path)
	}
	img, decErr := jpeg.Decode(bytes.NewReader(snap.JPEG))
	if decErr != nil {
		t.Fatalf("decode snapshot jpeg: %v", decErr)
	}
	if img.Bounds().Dx() != wallpaperThumbWidth || img.Bounds().Dy() != wallpaperThumbHeight {
		t.Fatalf("unexpected thumbnail dimensions: %dx%d", img.Bounds().Dx(), img.Bounds().Dy())
	}
}
