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
	"time"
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

func TestParseGnomeBackgroundXMLCandidates(t *testing.T) {
	xmlData := []byte(`
<background>
  <starttime>
    <year>2026</year><month>01</month><day>01</day>
    <hour>00</hour><minute>00</minute><second>00</second>
  </starttime>
  <static>
    <duration>100.0</duration>
    <file>/tmp/slide_a.jpg</file>
  </static>
  <transition>
    <duration>20.0</duration>
    <from>/tmp/slide_a.jpg</from>
    <to>/tmp/slide_b.png</to>
  </transition>
  <static>
    <duration>80.0</duration>
    <file>
      <size width="1080" height="1920">/tmp/slide_b_portrait.png</size>
      <size width="2560" height="1440">/tmp/slide_b_qhd.png</size>
      <size width="1920" height="1080">/tmp/slide_b_fhd.png</size>
    </file>
  </static>
</background>`)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)

	// Inside first static (0..100)
	got := parseGnomeBackgroundXMLCandidates(xmlData, base.Add(30*time.Second))
	if len(got) == 0 || got[0] != "/tmp/slide_a.jpg" {
		t.Fatalf("at +30s got %v, want /tmp/slide_a.jpg first", got)
	}
	// Inside transition (100..120) -> prefers <to>
	got = parseGnomeBackgroundXMLCandidates(xmlData, base.Add(110*time.Second))
	if len(got) == 0 || got[0] != "/tmp/slide_b.png" {
		t.Fatalf("at +110s got %v, want /tmp/slide_b.png first", got)
	}
	// Inside multi-size static (120..200) -> prefers largest landscape
	got = parseGnomeBackgroundXMLCandidates(xmlData, base.Add(150*time.Second))
	if len(got) == 0 || got[0] != "/tmp/slide_b_qhd.png" {
		t.Fatalf("at +150s got %v, want /tmp/slide_b_qhd.png first", got)
	}
	// Wrapped past total cycle (200s): 230s -> 30s
	got = parseGnomeBackgroundXMLCandidates(xmlData, base.Add(230*time.Second))
	if len(got) == 0 || got[0] != "/tmp/slide_a.jpg" {
		t.Fatalf("at +230s got %v, want /tmp/slide_a.jpg first", got)
	}
	// Negative elapsed before starttime (-10s -> 190s)
	got = parseGnomeBackgroundXMLCandidates(xmlData, base.Add(-10*time.Second))
	if len(got) == 0 || got[0] != "/tmp/slide_b_qhd.png" {
		t.Fatalf("at -10s got %v, want /tmp/slide_b_qhd.png first", got)
	}
}

func TestReadActiveWallpaperSnapshotLive(t *testing.T) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("skipping live Linux wallpaper test in headless environment")
	}
	snap, src, err := readActiveWallpaperSnapshot(wallpaperCandidateSource{}, WallpaperSnapshot{})
	if err != nil {
		t.Fatalf("readActiveWallpaperSnapshot: %v", err)
	}
	if len(snap.JPEG) == 0 || len(snap.Hash) != 16 || src.path == "" {
		t.Fatalf("unexpected live snapshot: len=%d hash=%q path=%q", len(snap.JPEG), snap.Hash, src.path)
	}
	t.Logf("live wallpaper source=%s thumbBytes=%d hash=%s", src.path, len(snap.JPEG), snap.Hash)
}
