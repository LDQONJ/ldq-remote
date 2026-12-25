//go:build linux && cgo

package main

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"strings"
	"testing"
)

func TestLinuxNativeFileIconExtractionAndCache(t *testing.T) {
	app := &App{}
	reqs := []FileIconRequest{
		{Key: "ext:.txt", Path: "notes.txt", IsLocal: false},
		{Key: "ext:.pdf", Path: "/remote/manual.pdf", IsLocal: false},
		{Key: "ext:.zip", Path: "archive.zip", IsLocal: false},
		{Key: "dir:generic", Path: "/remote/folder", IsDir: true, IsLocal: false},
		{Key: "drive:local:/", Path: "/", IsDrive: true, IsDir: true, IsLocal: true},
		{Key: "drive:remote", Path: `C:\`, IsDrive: true, IsDir: true, IsLocal: false},
		{Key: "dir:local:/tmp", Path: "/tmp", IsDir: true, IsLocal: true},
	}

	icons := app.GetFileIcons(reqs)
	for _, r := range reqs {
		dataURL := icons[r.Key]
		if !strings.HasPrefix(dataURL, linuxIconDataURL) {
			t.Fatalf("missing PNG data URL for %s: %q", r.Key, dataURL)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, linuxIconDataURL))
		if err != nil {
			t.Fatalf("base64 decode %s: %v", r.Key, err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("png decode %s: %v", r.Key, err)
		}
		b := img.Bounds()
		if b.Dx() != linuxIconSizePx || b.Dy() != linuxIconSizePx {
			t.Fatalf("unexpected dimensions for %s: %v", r.Key, b)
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
			t.Fatalf("decoded Linux icon for %s is completely transparent", r.Key)
		}
	}

	app.ClearFileIconCache()
	again := app.GetFileIcons(reqs[:2])
	if len(again) != 2 {
		t.Fatalf("expected 2 re-extracted icons after ClearFileIconCache, got %d", len(again))
	}
}
