package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	uiPrefsFileName = "ui_prefs.json"

	uiThemeDark   = "dark"
	uiThemeLight  = "light"
	uiThemeSystem = "system"
)

type uiPreferences struct {
	Theme string `json:"theme"`
}

func normalizeUIThemeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case uiThemeLight:
		return uiThemeLight
	case uiThemeSystem, "auto":
		return uiThemeSystem
	default:
		return uiThemeDark
	}
}

func (a *App) uiPrefsFilePath() string {
	return filepath.Join(a.resolveClientStateDir(), uiPrefsFileName)
}

func (a *App) loadUIPrefsLocked() uiPreferences {
	if a.uiPrefsLoaded {
		return a.uiPrefs
	}
	a.uiPrefsLoaded = true
	a.uiPrefs = uiPreferences{Theme: uiThemeDark}
	raw, err := os.ReadFile(a.uiPrefsFilePath())
	if err != nil {
		return a.uiPrefs
	}
	var prefs uiPreferences
	if err := json.Unmarshal(raw, &prefs); err == nil {
		prefs.Theme = normalizeUIThemeMode(prefs.Theme)
		a.uiPrefs = prefs
	}
	return a.uiPrefs
}

func (a *App) saveUIPrefsLocked(prefs uiPreferences) error {
	prefs.Theme = normalizeUIThemeMode(prefs.Theme)
	a.uiPrefs = prefs
	a.uiPrefsLoaded = true
	stateDir := a.resolveClientStateDir()
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	path := a.uiPrefsFilePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// GetUITheme returns the persisted desktop UI theme mode ("dark", "light", or "system").
func (a *App) GetUITheme() string {
	a.uiMu.Lock()
	defer a.uiMu.Unlock()
	return normalizeUIThemeMode(a.loadUIPrefsLocked().Theme)
}

// ResolveEffectiveIsLightTheme resolves whether the app should render in light theme
// for a given mode, consulting the host OS theme when mode is "system".
func (a *App) ResolveEffectiveIsLightTheme(mode string) bool {
	switch normalizeUIThemeMode(mode) {
	case uiThemeLight:
		return true
	case uiThemeSystem:
		if a.systemLightThemeFn != nil {
			return a.systemLightThemeFn()
		}
		return detectSystemAppsUseLightTheme()
	default:
		return false
	}
}

// IsLightTheme returns whether the current persisted/resolved UI theme is light.
func (a *App) IsLightTheme() bool {
	return a.ResolveEffectiveIsLightTheme(a.GetUITheme())
}

// SetUITheme persists the selected UI theme mode and immediately updates native
// window chrome (Wails background, Win32 DWM titlebar, and floating cascade menu).
func (a *App) SetUITheme(mode string) string {
	normalized := normalizeUIThemeMode(mode)
	a.uiMu.Lock()
	_ = a.saveUIPrefsLocked(uiPreferences{Theme: normalized})
	a.uiMu.Unlock()

	isLight := a.ResolveEffectiveIsLightTheme(normalized)
	a.applyNativeWindowTheme(normalized, isLight)
	if a.extendCascade != nil {
		a.extendCascade.RefreshTheme()
	}
	a.syncActiveViewerTheme(normalized, isLight)
	return normalized
}

func (a *App) applyNativeWindowTheme(mode string, isLight bool) {
	if a.ctx != nil {
		switch normalizeUIThemeMode(mode) {
		case uiThemeLight:
			runtime.WindowSetLightTheme(a.ctx)
		case uiThemeSystem:
			runtime.WindowSetSystemDefaultTheme(a.ctx)
		default:
			runtime.WindowSetDarkTheme(a.ctx)
		}
		if isLight {
			runtime.WindowSetBackgroundColour(a.ctx, 244, 245, 247, 255)
		} else {
			runtime.WindowSetBackgroundColour(a.ctx, 10, 10, 12, 255)
		}
	}
	applyOwnMainWindowDWMTheme(isLight)
}

func (a *App) syncActiveViewerTheme(mode string, isLight bool) {
	a.clientMu.Lock()
	bridges := make([]*viewerSessionBridge, 0, len(a.activeClients))
	for _, s := range a.activeClients {
		if s != nil && !s.closed && s.viewerBridge != nil {
			bridges = append(bridges, s.viewerBridge)
		}
	}
	a.clientMu.Unlock()
	for _, br := range bridges {
		br.SendTheme(mode, isLight)
	}
}
