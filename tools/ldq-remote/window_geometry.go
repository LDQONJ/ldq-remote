package main

import (
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	defaultMainWindowWidth  = 1020
	defaultMainWindowHeight = 680
	minMainWindowWidth      = 840
	minMainWindowHeight     = 560
	maxMainWindowWidth      = 8192
	maxMainWindowHeight     = 8192
	minMainWindowCoord      = -32768
	maxMainWindowCoord      = 32768
)

// windowGeometry persists the desktop console window's normal size, maximized state,
// and last position. On Windows and Linux (X11), X/Y are top-left screen coordinates.
// On macOS, X is frame.origin.x and Y is frame top (NSMaxY(frame)) in AppKit points.
type windowGeometry struct {
	Width     int  `json:"w"`
	Height    int  `json:"h"`
	Maximized bool `json:"max,omitempty"`
	HasPos    bool `json:"hasPos,omitempty"`
	X         int  `json:"x,omitempty"`
	Y         int  `json:"y,omitempty"`
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func normalizeWindowGeometry(g windowGeometry) (windowGeometry, bool) {
	if g.Width < 200 || g.Height < 200 {
		return windowGeometry{}, false
	}
	out := windowGeometry{
		Width:     clampInt(g.Width, minMainWindowWidth, maxMainWindowWidth),
		Height:    clampInt(g.Height, minMainWindowHeight, maxMainWindowHeight),
		Maximized: g.Maximized,
	}
	if g.HasPos {
		out.HasPos = true
		out.X = clampInt(g.X, minMainWindowCoord, maxMainWindowCoord)
		out.Y = clampInt(g.Y, minMainWindowCoord, maxMainWindowCoord)
	}
	return out, true
}

func clampWindowPosToRect(
	savedX, savedY, winW, winH int,
	workLeft, workTop, workRight, workBottom int,
) (int, int) {
	if winW < 1 {
		winW = 1
	}
	if winH < 1 {
		winH = 1
	}
	maxX := workRight - winW
	if maxX < workLeft {
		maxX = workLeft
	}
	maxY := workBottom - winH
	if maxY < workTop {
		maxY = workTop
	}
	return clampInt(savedX, workLeft, maxX), clampInt(savedY, workTop, maxY)
}

func (a *App) GetSavedWindowGeometry() (windowGeometry, bool) {
	a.uiMu.Lock()
	defer a.uiMu.Unlock()
	prefs := a.loadUIPrefsLocked()
	if prefs.WindowGeometry == nil {
		return windowGeometry{}, false
	}
	return normalizeWindowGeometry(*prefs.WindowGeometry)
}

func (a *App) initialMainWindowSize() (int, int) {
	if g, ok := a.GetSavedWindowGeometry(); ok {
		return g.Width, g.Height
	}
	return defaultMainWindowWidth, defaultMainWindowHeight
}

func (a *App) saveMainWindowGeometry(g windowGeometry) {
	clean, ok := normalizeWindowGeometry(g)
	if !ok {
		return
	}
	a.uiMu.Lock()
	defer a.uiMu.Unlock()
	prefs := a.loadUIPrefsLocked()
	if prefs.WindowGeometry != nil {
		if prev, prevOK := normalizeWindowGeometry(*prefs.WindowGeometry); prevOK && prev == clean {
			return
		}
	}
	prefs.WindowGeometry = &clean
	_ = a.saveUIPrefsLocked(prefs)
}

func (a *App) restoreMainWindowGeometry(applyMaximize bool) {
	a.windowGeomMu.Lock()
	if a.windowGeomRestored {
		a.windowGeomMu.Unlock()
		return
	}
	saved, hasSaved := a.GetSavedWindowGeometry()
	applied := applyOwnMainWindowGeometry(mainWindowTitle, saved, hasSaved, applyMaximize)
	if applied {
		a.windowGeomRestored = true
	}
	a.windowGeomMu.Unlock()
}

func (a *App) applyPendingStartMaximizeIfNeeded() {
	if a.ctx == nil {
		return
	}
	if a.pendingStartMaximize.CompareAndSwap(true, false) {
		runtime.WindowMaximise(a.ctx)
	}
}

func (a *App) persistCurrentMainWindowGeometry() {
	a.windowGeomMu.Lock()
	restored := a.windowGeomRestored
	a.windowGeomMu.Unlock()
	if !restored {
		return
	}
	if g, ok := captureOwnMainWindowGeometry(mainWindowTitle); ok {
		a.saveMainWindowGeometry(g)
	}
}
