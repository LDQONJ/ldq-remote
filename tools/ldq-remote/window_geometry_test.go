package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowGeometryNormalizeAndClamp(t *testing.T) {
	if _, ok := normalizeWindowGeometry(windowGeometry{Width: 0, Height: 600}); ok {
		t.Fatalf("expected invalid small width to be rejected")
	}
	if _, ok := normalizeWindowGeometry(windowGeometry{Width: 1000, Height: 100}); ok {
		t.Fatalf("expected invalid small height to be rejected")
	}

	got, ok := normalizeWindowGeometry(windowGeometry{
		Width:     500,
		Height:    99999,
		Maximized: true,
		HasPos:    true,
		X:         -50000,
		Y:         40000,
	})
	if !ok {
		t.Fatalf("expected valid normalized geometry")
	}
	if got.Width != minMainWindowWidth || got.Height != maxMainWindowHeight {
		t.Fatalf("unexpected clamped size: %+v", got)
	}
	if !got.Maximized || !got.HasPos || got.X != minMainWindowCoord || got.Y != maxMainWindowCoord {
		t.Fatalf("unexpected clamped flags/pos: %+v", got)
	}

	cx, cy := clampWindowPosToRect(-1620, 120, 1020, 680, -1920, 0, 0, 1040)
	if cx != -1620 || cy != 120 {
		t.Fatalf("expected negative secondary monitor coords preserved, got (%d,%d)", cx, cy)
	}
	cx, cy = clampWindowPosToRect(2500, 1200, 1020, 680, 0, 0, 1920, 1040)
	if cx != 900 || cy != 360 {
		t.Fatalf("expected bottom-right clamped to (900,360), got (%d,%d)", cx, cy)
	}
	cx, cy = clampWindowPosToRect(-400, -50, 1020, 680, 0, 40, 1920, 1080)
	if cx != 0 || cy != 40 {
		t.Fatalf("expected top-left clamped to (0,40), got (%d,%d)", cx, cy)
	}
}

func TestWindowGeometryPrefsRoundTripPreservesOtherFields(t *testing.T) {
	stateDir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = stateDir

	if w, h := app.initialMainWindowSize(); w != defaultMainWindowWidth || h != defaultMainWindowHeight {
		t.Fatalf("expected default size %dx%d, got %dx%d", defaultMainWindowWidth, defaultMainWindowHeight, w, h)
	}

	app.SetUITheme(uiThemeLight)
	app.SetUIFont("Noto Sans CJK SC")
	want := windowGeometry{
		Width:     1180,
		Height:    760,
		Maximized: true,
		HasPos:    true,
		X:         -1480,
		Y:         95,
	}
	app.saveMainWindowGeometry(want)

	// Re-writing the exact same geometry should leave the file untouched (no redundant write).
	prefsPath := filepath.Join(stateDir, uiPrefsFileName)
	infoBefore, err := os.Stat(prefsPath)
	if err != nil {
		t.Fatalf("expected ui_prefs.json to exist: %v", err)
	}
	app.saveMainWindowGeometry(want)
	infoAfter, err := os.Stat(prefsPath)
	if err != nil {
		t.Fatalf("stat after duplicate save failed: %v", err)
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Fatalf("expected duplicate geometry save to be skipped")
	}

	reloaded := NewApp()
	reloaded.stateDirOverride = stateDir
	got, ok := reloaded.GetSavedWindowGeometry()
	if !ok {
		t.Fatalf("expected saved window geometry after reload")
	}
	if got != want {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
	if w, h := reloaded.initialMainWindowSize(); w != want.Width || h != want.Height {
		t.Fatalf("expected initial size %dx%d, got %dx%d", want.Width, want.Height, w, h)
	}
	if reloaded.GetUITheme() != uiThemeLight {
		t.Fatalf("expected theme preserved as light, got %q", reloaded.GetUITheme())
	}
	if reloaded.GetUIFont() != "Noto Sans CJK SC" {
		t.Fatalf("expected font preserved, got %q", reloaded.GetUIFont())
	}
}
