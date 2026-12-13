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

func TestRenderAppBalloonIconPNG(t *testing.T) {
	raw := renderAppBalloonIconPNG(128)
	if len(raw) == 0 {
		t.Fatal("expected non-empty balloon icon PNG")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if img.Bounds().Dx() != 128 || img.Bounds().Dy() != 128 {
		t.Fatalf("unexpected balloon icon bounds %v", img.Bounds())
	}
	_, _, _, aCorner := img.At(0, 0).RGBA()
	if aCorner != 0 {
		t.Fatalf("expected transparent outer corner, got alpha=%d", aCorner)
	}
	// White squircle background inside monitor interior (x=66, y=48 in 14..94).
	w := float64(img.Bounds().Dx())
	cardX := int((66.0 - 14.0) / 80.0 * w)
	cardY := int((48.0 - 14.0) / 80.0 * w)
	rCard, gCard, bCard, aCard := img.At(cardX, cardY).RGBA()
	if aCard < 0xf000 || rCard < 0xf000 || gCard < 0xf000 || bCard < 0xf000 {
		t.Fatalf("expected white card background pixel, got rgba=(%d,%d,%d,%d)", rCard, gCard, bCard, aCard)
	}
	// Brand blue foreground pixel on monitor top bezel (x=54, y=33.8 in 14..94).
	fgX := int((54.0 - 14.0) / 80.0 * w)
	fgY := int((33.8 - 14.0) / 80.0 * w)
	rFg, gFg, bFg, aFg := img.At(fgX, fgY).RGBA()
	if aFg < 0xf000 || bFg <= rFg || bFg < 0xd000 {
		t.Fatalf("expected brand blue foreground pixel, got rgba=(%d,%d,%d,%d)", rFg, gFg, bFg, aFg)
	}
}
