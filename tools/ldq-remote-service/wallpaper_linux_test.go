//go:build linux

package tunnel

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeLinuxWallpaperPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"'file:///usr/share/backgrounds/gnome/adwaita-l.jpg'\n", "/usr/share/backgrounds/gnome/adwaita-l.jpg"},
		{`"file:///home/ldq/My%20Pictures/bg.png"`, "/home/ldq/My Pictures/bg.png"},
		{"/tmp/wall.jpg", "/tmp/wall.jpg"},
		{"none", ""},
		{"relative/path.jpg", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeLinuxWallpaperPath(tc.in); got != tc.want {
			t.Fatalf("normalizeLinuxWallpaperPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTryMaterializeLinuxImageFile(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "wall.jpg")

	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 140, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	if err := os.WriteFile(imgPath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write jpeg: %v", err)
	}

	snap1, src1, ok := tryMaterializeLinuxImageFile(imgPath, wallpaperCandidateSource{}, WallpaperSnapshot{})
	if !ok || len(snap1.JPEG) == 0 || len(snap1.Hash) != 16 {
		t.Fatalf("expected valid wallpaper snapshot, ok=%v len=%d hash=%q", ok, len(snap1.JPEG), snap1.Hash)
	}
	snap2, src2, ok := tryMaterializeLinuxImageFile(imgPath, src1, snap1)
	if !ok || snap2.Hash != snap1.Hash || src2 != src1 {
		t.Fatalf("expected cache hit for unchanged wallpaper file")
	}
}

func TestReadActiveWallpaperSnapshotLive(t *testing.T) {
	snap, src, err := readActiveWallpaperSnapshot(wallpaperCandidateSource{}, WallpaperSnapshot{})
	if err != nil {
		t.Fatalf("readActiveWallpaperSnapshot: %v", err)
	}
	if len(snap.JPEG) == 0 || len(snap.Hash) != 16 || src.path == "" {
		t.Fatalf("unexpected live snapshot: len=%d hash=%q path=%q", len(snap.JPEG), snap.Hash, src.path)
	}
	t.Logf("live wallpaper source=%s thumbBytes=%d hash=%s", src.path, len(snap.JPEG), snap.Hash)
}
