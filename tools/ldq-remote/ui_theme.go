package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"sort"
	"strings"
	"unicode"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	uiPrefsFileName = "ui_prefs.json"

	uiThemeDark   = "dark"
	uiThemeLight  = "light"
	uiThemeSystem = "system"
)

type uiPreferences struct {
	Theme          string          `json:"theme"`
	FontFamily     string          `json:"fontFamily,omitempty"`
	MeteredMode    string          `json:"meteredMode,omitempty"` // "auto" | "on" | "off"
	WindowGeometry *windowGeometry `json:"windowGeometry,omitempty"`
}

// SystemFontOption describes one installed OS font family available for UI rendering.
type SystemFontOption struct {
	Family      string `json:"family"`
	DisplayName string `json:"displayName"`
	CJK         bool   `json:"cjk"`
}

func normalizeUIFontFamily(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.TrimSpace(raw) {
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch r {
		case '"', '\'', ';', '{', '}', '\\', '/', '<', '>':
			continue
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.TrimSpace(b.String())
	if len(clean) > 128 {
		clean = strings.TrimSpace(clean[:128])
	}
	return clean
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
		prefs.FontFamily = normalizeUIFontFamily(prefs.FontFamily)
		prefs.MeteredMode = tunnel.NormalizeMeteredMode(prefs.MeteredMode)
		if prefs.WindowGeometry != nil {
			if clean, ok := normalizeWindowGeometry(*prefs.WindowGeometry); ok {
				prefs.WindowGeometry = &clean
			} else {
				prefs.WindowGeometry = nil
			}
		}
		a.uiPrefs = prefs
	}
	return a.uiPrefs
}

func (a *App) saveUIPrefsLocked(prefs uiPreferences) error {
	prefs.Theme = normalizeUIThemeMode(prefs.Theme)
	prefs.FontFamily = normalizeUIFontFamily(prefs.FontFamily)
	prefs.MeteredMode = tunnel.NormalizeMeteredMode(prefs.MeteredMode)
	if prefs.WindowGeometry != nil {
		if clean, ok := normalizeWindowGeometry(*prefs.WindowGeometry); ok {
			prefs.WindowGeometry = &clean
		} else {
			prefs.WindowGeometry = nil
		}
	}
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
	prefs := a.loadUIPrefsLocked()
	prefs.Theme = normalized
	_ = a.saveUIPrefsLocked(prefs)
	a.uiMu.Unlock()

	isLight := a.ResolveEffectiveIsLightTheme(normalized)
	a.applyNativeWindowTheme(normalized, isLight)
	if a.extendCascade != nil {
		a.extendCascade.RefreshTheme()
	}
	a.syncActiveViewerTheme(normalized, isLight)
	return normalized
}

// GetUIFont returns the persisted UI font family override, or "" for system default.
func (a *App) GetUIFont() string {
	a.uiMu.Lock()
	defer a.uiMu.Unlock()
	return normalizeUIFontFamily(a.loadUIPrefsLocked().FontFamily)
}

// SetUIFont persists the user's chosen UI font family (empty resets to system default)
// and propagates the change to active viewer windows and native popups.
func (a *App) SetUIFont(family string) string {
	normalized := normalizeUIFontFamily(family)
	a.uiMu.Lock()
	prefs := a.loadUIPrefsLocked()
	prefs.FontFamily = normalized
	_ = a.saveUIPrefsLocked(prefs)
	a.uiMu.Unlock()

	if a.extendCascade != nil {
		a.extendCascade.RefreshTheme()
	}
	a.syncActiveViewerFont(normalized)
	return normalized
}

// ListSystemFonts returns installed font families sorted with CJK-friendly fonts first.
func (a *App) ListSystemFonts() []SystemFontOption {
	return listInstalledSystemFonts()
}

func looksLikeCJKFont(family, displayName string) bool {
	for _, r := range displayName {
		if unicode.Is(unicode.Han, r) || (r >= 0x3040 && r <= 0x30ff) || (r >= 0xac00 && r <= 0xd7af) {
			return true
		}
	}
	lower := strings.ToLower(family + " " + displayName)
	cjkHints := []string{
		"pingfang", "yahei", "simsun", "nsimsun", "simhei", "kaiti", "fangsong",
		"dengxian", "youyuan", "lishu", "misans", "harmonyos", "oppo sans",
		"alibaba", "noto sans sc", "noto sans tc", "noto sans cjk", "noto serif cjk",
		"source han", "hiragino", "heiti", "songti", "yuanti", "stheiti", "stsong",
		"stkaiti", "stfangsong", "lxgw", "sarasa", "wenquanyi", "meiryo", "yu gothic",
		"malgun",
	}
	for _, hint := range cjkHints {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}

func normalizeAndSortSystemFontOptions(raw []SystemFontOption) []SystemFontOption {
	seen := make(map[string]int, len(raw))
	out := make([]SystemFontOption, 0, len(raw))
	for _, item := range raw {
		fam := normalizeUIFontFamily(item.Family)
		if fam == "" || strings.HasPrefix(fam, "@") || strings.HasPrefix(fam, ".") {
			continue
		}
		disp := normalizeUIFontFamily(item.DisplayName)
		if disp == "" {
			disp = fam
		}
		cjk := item.CJK || looksLikeCJKFont(fam, disp)
		key := strings.ToLower(fam)
		if idx, exists := seen[key]; exists {
			if cjk && !out[idx].CJK {
				out[idx].CJK = true
			}
			if out[idx].DisplayName == out[idx].Family && disp != fam {
				out[idx].DisplayName = disp
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, SystemFontOption{
			Family:      fam,
			DisplayName: disp,
			CJK:         cjk,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CJK != out[j].CJK {
			return out[i].CJK
		}
		li := strings.ToLower(out[i].DisplayName)
		lj := strings.ToLower(out[j].DisplayName)
		if li != lj {
			return li < lj
		}
		return strings.ToLower(out[i].Family) < strings.ToLower(out[j].Family)
	})
	return out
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
		if stdruntime.GOOS == "linux" {
			// Keep GTK #webview-box transparent so frameless rounded corners stay crisp.
			runtime.WindowSetBackgroundColour(a.ctx, 0, 0, 0, 0)
		} else if isLight {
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

func (a *App) syncActiveViewerFont(family string) {
	a.clientMu.Lock()
	bridges := make([]*viewerSessionBridge, 0, len(a.activeClients))
	for _, s := range a.activeClients {
		if s != nil && !s.closed && s.viewerBridge != nil {
			bridges = append(bridges, s.viewerBridge)
		}
	}
	a.clientMu.Unlock()
	for _, br := range bridges {
		br.SendFont(family)
	}
}

// GetMeteredMode returns the persisted cellular/hotspot conservative mode ("auto", "on", or "off").
func (a *App) GetMeteredMode() string {
	a.uiMu.Lock()
	defer a.uiMu.Unlock()
	return tunnel.NormalizeMeteredMode(a.loadUIPrefsLocked().MeteredMode)
}

// IsEffectiveMeteredNetwork resolves whether cellular/hotspot conservative policy is currently active.
func (a *App) IsEffectiveMeteredNetwork() bool {
	switch a.GetMeteredMode() {
	case tunnel.MeteredModeOn:
		return true
	case tunnel.MeteredModeOff:
		return false
	default:
		return detectSystemMeteredNetwork()
	}
}

// SetMeteredMode persists the cellular/hotspot conservative mode and updates active sessions live.
func (a *App) SetMeteredMode(mode string) string {
	normalized := tunnel.NormalizeMeteredMode(mode)
	a.uiMu.Lock()
	prefs := a.loadUIPrefsLocked()
	prefs.MeteredMode = normalized
	_ = a.saveUIPrefsLocked(prefs)
	a.uiMu.Unlock()

	effMetered := a.IsEffectiveMeteredNetwork()
	a.clientMu.Lock()
	var sessions []*tunnel.ClientSession
	for _, s := range a.activeClients {
		if s != nil && !s.closed && s.sess != nil {
			sessions = append(sessions, s.sess)
		}
	}
	for _, slot := range a.sharedTunnels {
		if slot != nil && !slot.closed && slot.sess != nil {
			sessions = append(sessions, slot.sess)
		}
	}
	a.clientMu.Unlock()
	for _, sess := range sessions {
		sess.SetMeteredNetwork(effMetered)
	}
	return normalized
}
