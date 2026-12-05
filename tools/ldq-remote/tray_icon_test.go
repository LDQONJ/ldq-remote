package main

import (
	"bytes"
	"image/png"
	"testing"
)

func TestRenderHollowTrayIconTemplatePNG(t *testing.T) {
	for _, sz := range []int{18, 36} {
		raw := renderHollowTrayIconTemplatePNG(sz)
		if len(raw) == 0 {
			t.Fatalf("size=%d expected non-empty template tray PNG", sz)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("size=%d png.Decode: %v", sz, err)
		}
		if img.Bounds().Dx() != sz || img.Bounds().Dy() != sz {
			t.Fatalf("size=%d unexpected bounds %v", sz, img.Bounds())
		}
		_, _, _, aCorner := img.At(0, 0).RGBA()
		if aCorner != 0 {
			t.Fatalf("size=%d expected transparent outer corner, got alpha=%d", sz, aCorner)
		}
		bezelX := int((54.0 - 28.0) / 52.0 * float64(img.Bounds().Dx()))
		bezelY := int((33.8 - 28.0) / 52.0 * float64(img.Bounds().Dy()))
		r, g, b, a := img.At(bezelX, bezelY).RGBA()
		if a < 0x8000 || r != 0 || g != 0 || b != 0 {
			t.Fatalf("size=%d expected opaque pure-black template pixel on bezel, got rgba=(%d,%d,%d,%d)", sz, r, g, b, a)
		}
	}
}
