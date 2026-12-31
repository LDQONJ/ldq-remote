package main

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestParseURIListClipboardPayload(t *testing.T) {
	raw := "# comment\r\nfile:///tmp/hello%20world.png\r\nhttps://example.com/a.png\r\nfile://localhost/tmp/%E6%B5%8B%E8%AF%95.txt\r\nfile://remotehost/tmp/skip.txt\r\n"
	got := parseURIListClipboardPayload(raw)
	want := []string{
		filepath.FromSlash("/tmp/hello world.png"),
		filepath.FromSlash("/tmp/测试.txt"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseURIListClipboardPayload(uri-list) = %#v, want %#v", got, want)
	}

	gnomeRaw := "\ncopy\nfile:///home/user/doc.pdf\nfile:///home/user/pic.jpg\n"
	gotGnome := parseURIListClipboardPayload(gnomeRaw)
	wantGnome := []string{
		filepath.FromSlash("/home/user/doc.pdf"),
		filepath.FromSlash("/home/user/pic.jpg"),
	}
	if !reflect.DeepEqual(gotGnome, wantGnome) {
		t.Fatalf("parseURIListClipboardPayload(gnome) = %#v, want %#v", gotGnome, wantGnome)
	}
}

func TestDecodeDIBToPNG24BottomUpWithPadding(t *testing.T) {
	const w, h = 3, 2
	stride := ((w*24 + 31) / 32) * 4 // 12 bytes
	dib := make([]byte, 40+stride*h)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], w)
	binary.LittleEndian.PutUint32(dib[8:12], h) // positive = bottom-up
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 24)
	binary.LittleEndian.PutUint32(dib[16:20], 0) // BI_RGB

	// Row 0 in memory is bottom row (y=1): blue pixel at x=0
	dib[40+0] = 255
	dib[40+1] = 0
	dib[40+2] = 0
	// Row 1 in memory is top row (y=0): red pixel at x=0, green at x=2
	row1 := 40 + stride
	dib[row1+0] = 0
	dib[row1+1] = 0
	dib[row1+2] = 255
	dib[row1+6] = 0
	dib[row1+7] = 255
	dib[row1+8] = 0

	pngBytes, err := decodeDIBToPNG(dib)
	if err != nil {
		t.Fatalf("decodeDIBToPNG failed: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode failed: %v", err)
	}
	if got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA); got != (color.NRGBA{255, 0, 0, 255}) {
		t.Fatalf("pixel (0,0) = %+v, want red", got)
	}
	if got := color.NRGBAModel.Convert(img.At(2, 0)).(color.NRGBA); got != (color.NRGBA{0, 255, 0, 255}) {
		t.Fatalf("pixel (2,0) = %+v, want green", got)
	}
	if got := color.NRGBAModel.Convert(img.At(0, 1)).(color.NRGBA); got != (color.NRGBA{0, 0, 255, 255}) {
		t.Fatalf("pixel (0,1) = %+v, want blue", got)
	}
}

func TestDecodeDIBToPNG32AlphaHandlingAndBitfields(t *testing.T) {
	// 1. All-zero alpha in 32-bit BI_RGB should be treated as opaque BGRX.
	dibOpaque := make([]byte, 40+4*2)
	binary.LittleEndian.PutUint32(dibOpaque[0:4], 40)
	binary.LittleEndian.PutUint32(dibOpaque[4:8], 2)
	hNeg := int32(-1)
	binary.LittleEndian.PutUint32(dibOpaque[8:12], uint32(hNeg)) // top-down
	binary.LittleEndian.PutUint16(dibOpaque[12:14], 1)
	binary.LittleEndian.PutUint16(dibOpaque[14:16], 32)
	// Pixel 0: BGRA(10, 20, 30, 0)
	dibOpaque[40+0], dibOpaque[40+1], dibOpaque[40+2], dibOpaque[40+3] = 10, 20, 30, 0
	// Pixel 1: BGRA(40, 50, 60, 0)
	dibOpaque[40+4], dibOpaque[40+5], dibOpaque[40+6], dibOpaque[40+7] = 40, 50, 60, 0

	pngBytes, err := decodeDIBToPNG(dibOpaque)
	if err != nil {
		t.Fatalf("decodeDIBToPNG opaque failed: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode opaque failed: %v", err)
	}
	if got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA); got != (color.NRGBA{30, 20, 10, 255}) {
		t.Fatalf("opaque pixel (0,0) = %+v, want {30,20,10,255}", got)
	}

	// 2. BITMAPV5HEADER with real alpha channel preserved.
	dibV5 := make([]byte, 124+4*2)
	binary.LittleEndian.PutUint32(dibV5[0:4], 124)
	binary.LittleEndian.PutUint32(dibV5[4:8], 2)
	binary.LittleEndian.PutUint32(dibV5[8:12], uint32(hNeg))
	binary.LittleEndian.PutUint16(dibV5[12:14], 1)
	binary.LittleEndian.PutUint16(dibV5[14:16], 32)
	binary.LittleEndian.PutUint32(dibV5[16:20], 3) // BI_BITFIELDS
	binary.LittleEndian.PutUint32(dibV5[40:44], 0x00FF0000)
	binary.LittleEndian.PutUint32(dibV5[44:48], 0x0000FF00)
	binary.LittleEndian.PutUint32(dibV5[48:52], 0x000000FF)
	binary.LittleEndian.PutUint32(dibV5[52:56], 0xFF000000)
	// Pixel 0: semi-transparent red (A=128, R=255, G=0, B=0)
	binary.LittleEndian.PutUint32(dibV5[124:128], 0x80FF0000)
	// Pixel 1: transparent
	binary.LittleEndian.PutUint32(dibV5[128:132], 0x00000000)

	pngV5, err := decodeDIBToPNG(dibV5)
	if err != nil {
		t.Fatalf("decodeDIBToPNG v5 failed: %v", err)
	}
	imgV5, err := png.Decode(bytes.NewReader(pngV5))
	if err != nil {
		t.Fatalf("png.Decode v5 failed: %v", err)
	}
	if got := color.NRGBAModel.Convert(imgV5.At(0, 0)).(color.NRGBA); got != (color.NRGBA{255, 0, 0, 128}) {
		t.Fatalf("v5 pixel (0,0) = %+v, want {255,0,0,128}", got)
	}
	if got := color.NRGBAModel.Convert(imgV5.At(1, 0)).(color.NRGBA); got != (color.NRGBA{0, 0, 0, 0}) {
		t.Fatalf("v5 pixel (1,0) = %+v, want transparent", got)
	}
}

func TestSaveAndPruneClipboardImagePNG(t *testing.T) {
	if _, err := saveClipboardImagePNG([]byte("not a png")); err == nil {
		t.Fatalf("expected error for invalid PNG bytes")
	}

	tmpDir := t.TempDir()
	oldFile := filepath.Join(tmpDir, "clipboard-20200101-000000.png")
	newFile := filepath.Join(tmpDir, "clipboard-20990101-000000.png")
	if err := os.WriteFile(oldFile, pngMagicBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, pngMagicBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(oldFile, now.Add(-48*time.Hour), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	pruneOldClipboardTempFiles(tmpDir, now)
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expected old clipboard temp file to be pruned, err=%v", err)
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("expected recent clipboard temp file to remain, err=%v", err)
	}

	// Build a valid 1x1 PNG using decodeDIBToPNG.
	dib := make([]byte, 40+4)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], 1)
	binary.LittleEndian.PutUint32(dib[8:12], 1)
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 24)
	validPNG, err := decodeDIBToPNG(dib)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := saveClipboardImagePNG(validPNG)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p1)
	p2, err := saveClipboardImagePNG(validPNG)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p2)
	if p1 == p2 {
		t.Fatalf("expected unique temp file paths on collision, both got %q", p1)
	}
}

func TestAppReadClipboardFilesOrImage(t *testing.T) {
	orig := clipboardReadFilesOrImage
	defer func() { clipboardReadFilesOrImage = orig }()

	tmp := t.TempDir()
	f1 := filepath.Join(tmp, "a.txt")
	if err := os.WriteFile(f1, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(tmp, "missing.txt")

	app := NewApp()
	clipboardReadFilesOrImage = func() (ClipboardPasteResult, error) {
		return ClipboardPasteResult{}, nil
	}
	empty, err := app.ReadClipboardFilesOrImage()
	if err != nil || empty.Kind != "" || len(empty.Paths) != 0 {
		t.Fatalf("expected empty result, got %+v err=%v", empty, err)
	}

	clipboardReadFilesOrImage = func() (ClipboardPasteResult, error) {
		return ClipboardPasteResult{
			Kind:  "files",
			Paths: []string{f1, f1, missing, "  "},
		}, nil
	}
	res, err := app.ReadClipboardFilesOrImage()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Kind != "files" || !reflect.DeepEqual(res.Paths, []string{f1}) {
		t.Fatalf("got %+v, want files [%s]", res, f1)
	}
	if got := app.ConsumePendingDockOpenFiles(); !reflect.DeepEqual(got, []string{f1}) {
		t.Fatalf("pendingDockOpenFiles = %#v, want [%s]", got, f1)
	}

	clipboardReadFilesOrImage = func() (ClipboardPasteResult, error) {
		return ClipboardPasteResult{Kind: "image", Paths: []string{f1}}, nil
	}
	imgRes, err := app.ReadClipboardFilesOrImage()
	if err != nil || imgRes.Kind != "image" || !reflect.DeepEqual(imgRes.Paths, []string{f1}) {
		t.Fatalf("got %+v err=%v, want image [%s]", imgRes, err, f1)
	}
	app.ClearPendingDockOpenFiles()
	if got := app.ConsumePendingDockOpenFiles(); got != nil {
		t.Fatalf("expected nil after ClearPendingDockOpenFiles, got %#v", got)
	}
}
