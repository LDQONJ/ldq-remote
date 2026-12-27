package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 0, G: 120, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestPrivacySettingsDefaultsAndNormalize(t *testing.T) {
	dir := t.TempDir()
	winDef := loadPrivacySettingsLocked("windows", dir)
	if winDef.Mode != PrivacyModeOff || winDef.FitMode != PrivacyFitContain || winDef.SelectedID != PrivacyBuiltinLogoID {
		t.Fatalf("unexpected windows defaults: %+v", winDef)
	}
	macDef := loadPrivacySettingsLocked("darwin", dir)
	if macDef.Mode != PrivacyModeOff || macDef.FitMode != PrivacyFitContain || macDef.SelectedID != PrivacyBuiltinLogoID {
		t.Fatalf("unexpected darwin defaults: %+v", macDef)
	}
	linuxDef := loadPrivacySettingsLocked("linux", dir)
	if linuxDef.Mode != PrivacyModeOff || linuxDef.FitMode != PrivacyFitContain || linuxDef.SelectedID != PrivacyBuiltinLogoID {
		t.Fatalf("unexpected linux defaults: %+v", linuxDef)
	}
	if !privacySupportsDisplayOffForOS("linux") {
		t.Fatalf("linux should advertise supportsDisplayOff=true (attempts hardware off with black curtain fallback)")
	}
	if normalizePrivacyModeForOS("darwin", PrivacyModeOff) != PrivacyModeOff {
		t.Fatalf("darwin should preserve off mode (black curtain)")
	}
	if normalizePrivacyModeForOS("darwin", PrivacyModeScreensaver) != PrivacyModeScreensaver {
		t.Fatalf("darwin should preserve screensaver mode")
	}
	if normalizePrivacyModeForOS("windows", "screensaver") != PrivacyModeScreensaver {
		t.Fatalf("windows should preserve screensaver mode")
	}
}

func TestPrivacySettingsImportSelectDeleteAndConf(t *testing.T) {
	dir := t.TempDir()
	srcPNG := filepath.Join(t.TempDir(), "my_wall.png")
	pngBytes := makeTestPNGBytes(t, 64, 36)
	if err := os.WriteFile(srcPNG, pngBytes, 0o644); err != nil {
		t.Fatalf("write src png: %v", err)
	}

	saved, err := importPrivacyImageFile("windows", dir, srcPNG)
	if err != nil {
		t.Fatalf("importPrivacyImageFile failed: %v", err)
	}
	if len(saved.CustomImages) != 1 {
		t.Fatalf("expected 1 image, got %d", len(saved.CustomImages))
	}
	img := saved.CustomImages[0]
	if img.Width != 64 || img.Height != 36 || img.Name != "my_wall" || saved.SelectedID != img.ID {
		t.Fatalf("unexpected imported image: %+v selected=%s", img, saved.SelectedID)
	}

	saved.Mode = PrivacyModeScreensaver
	saved.FitMode = PrivacyFitCover
	saved, err = savePrivacySettingsLocked("windows", dir, saved)
	if err != nil {
		t.Fatalf("savePrivacySettingsLocked failed: %v", err)
	}
	confBytes, err := os.ReadFile(privacyActiveConfPath(dir))
	if err != nil {
		t.Fatalf("read active conf: %v", err)
	}
	conf := string(confBytes)
	if !strings.Contains(conf, "mode=screensaver\n") ||
		!strings.Contains(conf, "fit=cover\n") ||
		!strings.Contains(conf, "selected="+img.ID+"\n") ||
		!strings.Contains(conf, "image_path="+filepath.Join(privacyImagesDir(dir), img.FileName)+"\n") {
		t.Fatalf("unexpected privacy_active.conf:\n%s", conf)
	}

	// Verify Linux also writes privacy_active.conf for ldq-remote-streamer / ldq-privacy-curtain.
	linuxDir := t.TempDir()
	linuxSaved, err := savePrivacySettingsLocked("linux", linuxDir, PrivacySettingsFile{
		Version:    PrivacySettingsVersion,
		Mode:       PrivacyModeScreensaver,
		FitMode:    PrivacyFitStretch,
		SelectedID: PrivacyBuiltinLogoID,
	})
	if err != nil {
		t.Fatalf("linux savePrivacySettingsLocked failed: %v", err)
	}
	if linuxSaved.Mode != PrivacyModeScreensaver {
		t.Fatalf("unexpected linux saved mode: %+v", linuxSaved)
	}
	linuxConf, err := os.ReadFile(privacyActiveConfPath(linuxDir))
	if err != nil {
		t.Fatalf("read linux active conf: %v", err)
	}
	if !strings.Contains(string(linuxConf), "mode=screensaver\n") || !strings.Contains(string(linuxConf), "fit=stretch\n") {
		t.Fatalf("unexpected linux privacy_active.conf:\n%s", string(linuxConf))
	}

	// Test HTTP asset handler serves only whitelisted image IDs.
	origHook := privacyBaseDirHook
	privacyBaseDirHook = func() string { return dir }
	defer func() { privacyBaseDirHook = origHook }()

	app := &App{}
	h := app.privacyImageHTTPHandler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, privacyImageURLPrefix+img.ID+"?v=1", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), pngBytes) {
		t.Fatalf("handler failed: code=%d len=%d", rec.Code, rec.Body.Len())
	}

	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodGet, privacyImageURLPrefix+"../privacy_settings.json", nil)
	h.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for traversal, got %d", recBad.Code)
	}

	// Deleting the active image must fall back to builtin-logo and remove file.
	afterDel, err := deletePrivacyImageByID("windows", dir, img.ID)
	if err != nil {
		t.Fatalf("deletePrivacyImageByID failed: %v", err)
	}
	if len(afterDel.CustomImages) != 0 || afterDel.SelectedID != PrivacyBuiltinLogoID {
		t.Fatalf("expected fallback to builtin-logo after delete, got %+v", afterDel)
	}
	if _, err := os.Stat(filepath.Join(privacyImagesDir(dir), img.FileName)); !os.IsNotExist(err) {
		t.Fatalf("expected image file deleted")
	}
}

func TestPrivacySettingsRejectBadFiles(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(t.TempDir(), "fake.png")
	if err := os.WriteFile(fake, []byte("not really a png file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := importPrivacyImageFile("windows", dir, fake); err == nil {
		t.Fatalf("expected corrupt png to be rejected")
	}
	heic := filepath.Join(t.TempDir(), "pic.heic")
	if err := os.WriteFile(heic, []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := importPrivacyImageFile("windows", dir, heic); err == nil {
		t.Fatalf("expected heic to be rejected on windows")
	}
	if _, err := importPrivacyImageFile("darwin", dir, heic); err != nil {
		t.Fatalf("expected heic to be accepted on darwin, got %v", err)
	}
}

func TestPrivacySettingsSafeFileName(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "../a.png", `a\b.png`, "a/b.png", "a:b.png"} {
		if isSafePrivacyFileName(bad) {
			t.Fatalf("expected unsafe filename rejected: %q", bad)
		}
	}
	if !isSafePrivacyFileName("img-abc-123.png") {
		t.Fatalf("expected safe filename accepted")
	}
}

func TestPrivacySettingsPerDisplayIsolationAndConf(t *testing.T) {
	dir := t.TempDir()
	src1 := filepath.Join(t.TempDir(), "wall_1.png")
	src2 := filepath.Join(t.TempDir(), "wall_2.png")
	if err := os.WriteFile(src1, makeTestPNGBytes(t, 64, 36), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src2, makeTestPNGBytes(t, 36, 64), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := importPrivacyImageFileForDisplay("windows", dir, src1, `\\.\DISPLAY1`)
	if err != nil {
		t.Fatalf("import display1 failed: %v", err)
	}
	img1 := s.CustomImages[0]
	if s.SelectedID != PrivacyBuiltinLogoID {
		t.Fatalf("global selectedId should stay builtin-logo, got %q", s.SelectedID)
	}

	s, err = importPrivacyImageFileForDisplay("windows", dir, src2, `\\.\DISPLAY2`)
	if err != nil {
		t.Fatalf("import display2 failed: %v", err)
	}
	img2 := s.CustomImages[1]

	// Update DISPLAY1 fit & clamped cover offsets without touching DISPLAY2.
	applyPrivacySettingsUpdate(&s, PrivacySettingsUpdate{
		Mode:         PrivacyModeScreensaver,
		DisplayID:    `\\.\DISPLAY1`,
		FitMode:      PrivacyFitCover,
		CoverOffsetX: privacyFloatPtr(1.8),
		CoverOffsetY: privacyFloatPtr(-0.4),
	})
	applyPrivacySettingsUpdate(&s, PrivacySettingsUpdate{
		DisplayID: `\\.\DISPLAY2`,
		FitMode:   PrivacyFitStretch,
	})
	s, err = savePrivacySettingsLocked("windows", dir, s)
	if err != nil {
		t.Fatalf("save failed: %v", err)
	}

	d1 := s.DisplayConfigs[`\\.\DISPLAY1`]
	d2 := s.DisplayConfigs[`\\.\DISPLAY2`]
	if d1.SelectedID != img1.ID || d1.FitMode != PrivacyFitCover || *d1.CoverOffsetX != 1.0 || *d1.CoverOffsetY != 0.0 {
		t.Fatalf("unexpected DISPLAY1 cfg: %+v (%v,%v)", d1, *d1.CoverOffsetX, *d1.CoverOffsetY)
	}
	if d2.SelectedID != img2.ID || d2.FitMode != PrivacyFitStretch || *d2.CoverOffsetX != 0.5 || *d2.CoverOffsetY != 0.5 {
		t.Fatalf("unexpected DISPLAY2 cfg: %+v (%v,%v)", d2, *d2.CoverOffsetX, *d2.CoverOffsetY)
	}

	confBytes, err := os.ReadFile(privacyActiveConfPath(dir))
	if err != nil {
		t.Fatalf("read conf: %v", err)
	}
	conf := string(confBytes)
	wantD1 := `display.\\.\DISPLAY1=cover,1.0000,0.0000,` + img1.ID + "\n"
	wantD1Img := `display_img.\\.\DISPLAY1=` + filepath.Join(privacyImagesDir(dir), img1.FileName) + "\n"
	wantD2 := `display.\\.\DISPLAY2=stretch,0.5000,0.5000,` + img2.ID + "\n"
	wantD2Img := `display_img.\\.\DISPLAY2=` + filepath.Join(privacyImagesDir(dir), img2.FileName) + "\n"
	for _, want := range []string{wantD1, wantD1Img, wantD2, wantD2Img} {
		if !strings.Contains(conf, want) {
			t.Fatalf("missing %q in privacy_active.conf:\n%s", want, conf)
		}
	}

	// Deleting img1 resets only DISPLAY1 to builtin-logo while DISPLAY2 keeps img2.
	afterDel, err := deletePrivacyImageByID("windows", dir, img1.ID)
	if err != nil {
		t.Fatalf("delete img1 failed: %v", err)
	}
	if afterDel.DisplayConfigs[`\\.\DISPLAY1`].SelectedID != PrivacyBuiltinLogoID {
		t.Fatalf("expected DISPLAY1 fallback to builtin-logo, got %+v", afterDel.DisplayConfigs[`\\.\DISPLAY1`])
	}
	if afterDel.DisplayConfigs[`\\.\DISPLAY2`].SelectedID != img2.ID {
		t.Fatalf("expected DISPLAY2 to keep img2, got %+v", afterDel.DisplayConfigs[`\\.\DISPLAY2`])
	}
}

func TestListPhysicalDisplaysSmoke(t *testing.T) {
	list := platformListPhysicalDisplays()
	t.Logf("detected %d physical display(s)", len(list))
	for _, d := range list {
		t.Logf("  id=%q name=%q %dx%d pos=(%d,%d) scale=%d%% primary=%v builtin=%v",
			d.ID, d.Name, d.Width, d.Height, d.PosX, d.PosY, d.ScalePercent, d.IsPrimary, d.IsBuiltin)
		if d.Width <= 0 || d.Height <= 0 {
			t.Fatalf("invalid display dimensions: %+v", d)
		}
	}
}
