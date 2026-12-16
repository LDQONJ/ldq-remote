package main

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestUIThemePrefsRoundTripAndSystemFallback(t *testing.T) {
	if got := normalizeUIThemeMode(""); got != uiThemeDark {
		t.Fatalf("expected empty mode to default to dark, got %q", got)
	}
	if got := normalizeUIThemeMode("  LIGHT "); got != uiThemeLight {
		t.Fatalf("expected trimmed LIGHT -> light, got %q", got)
	}
	if got := normalizeUIThemeMode("Auto"); got != uiThemeSystem {
		t.Fatalf("expected Auto -> system, got %q", got)
	}
	if got := normalizeUIThemeMode("invalid"); got != uiThemeDark {
		t.Fatalf("expected unknown mode -> dark, got %q", got)
	}

	stateDir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = stateDir
	if got := app.GetUITheme(); got != uiThemeDark {
		t.Fatalf("expected initial theme dark, got %q", got)
	}
	if app.IsLightTheme() {
		t.Fatalf("expected initial IsLightTheme false")
	}

	if got := app.SetUITheme("LIGHT"); got != uiThemeLight {
		t.Fatalf("expected SetUITheme(LIGHT) -> light, got %q", got)
	}
	if !app.IsLightTheme() {
		t.Fatalf("expected IsLightTheme true after setting light")
	}
	if _, err := os.Stat(filepath.Join(stateDir, uiPrefsFileName)); err != nil {
		t.Fatalf("expected ui_prefs.json to exist: %v", err)
	}

	reloaded := NewApp()
	reloaded.stateDirOverride = stateDir
	if got := reloaded.GetUITheme(); got != uiThemeLight {
		t.Fatalf("expected persisted theme light after reload, got %q", got)
	}

	reloaded.SetUITheme("system")
	reloaded.systemLightThemeFn = func() bool { return false }
	if reloaded.IsLightTheme() {
		t.Fatalf("expected IsLightTheme false when system dark")
	}
	reloaded.systemLightThemeFn = func() bool { return true }
	if !reloaded.IsLightTheme() {
		t.Fatalf("expected IsLightTheme true when system light")
	}
}

func TestViewerThemeIPCInitAndLiveBroadcast(t *testing.T) {
	prof := RemoteHostProfile{
		ID:              "prof-theme",
		Name:            "theme-host",
		SessionProtocol: SessionProtocolDirectStream,
		Host:            "127.0.0.1",
		Port:            34890,
	}
	initLight := buildViewerInitPayloadWithTheme(prof, "127.0.0.1", 34890, "127.0.0.1:1234", "tok", "light", true)
	if initLight.ThemeMode != "light" || !initLight.LightTheme {
		t.Fatalf("unexpected viewerInitPayload theme fields: mode=%q light=%v", initLight.ThemeMode, initLight.LightTheme)
	}
	initDefault := buildViewerInitPayload(prof, "127.0.0.1", 34890, "127.0.0.1:1234", "tok")
	if initDefault.ThemeMode != "dark" || initDefault.LightTheme {
		t.Fatalf("expected default viewerInitPayload dark/false, got mode=%q light=%v", initDefault.ThemeMode, initDefault.LightTheme)
	}

	app := NewApp()
	app.stateDirOverride = t.TempDir()
	bridge, err := startViewerControlBridge(app)
	if err != nil {
		t.Fatalf("startViewerControlBridge failed: %v", err)
	}
	defer bridge.Close()

	conn, err := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial bridge failed: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	helloBytes, _ := json.Marshal(viewerInboundCmd{Cmd: "hello", Token: bridge.token})
	if _, err := conn.Write(append(helloBytes, '\n')); err != nil {
		t.Fatalf("write hello failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bridge.mu.Lock()
		connected := bridge.conn != nil
		bridge.mu.Unlock()
		if connected {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	app.setActiveSessionForTest(&activeClientSession{profile: prof, viewerBridge: bridge})

	app.SetUITheme("light")
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read set_theme failed: %v", err)
	}
	var got struct {
		Cmd        string `json:"cmd"`
		ThemeMode  string `json:"themeMode"`
		LightTheme bool   `json:"lightTheme"`
	}
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatalf("unmarshal set_theme failed: %v (line=%q)", err, line)
	}
	if got.Cmd != "set_theme" || got.ThemeMode != "light" || !got.LightTheme {
		t.Fatalf("unexpected set_theme payload: %+v", got)
	}

	app.SetUIFont("PingFang SC")
	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read set_font failed: %v", err)
	}
	var gotFont struct {
		Cmd    string `json:"cmd"`
		UiFont string `json:"uiFont"`
	}
	if err := json.Unmarshal([]byte(line), &gotFont); err != nil {
		t.Fatalf("unmarshal set_font failed: %v (line=%q)", err, line)
	}
	if gotFont.Cmd != "set_font" || gotFont.UiFont != "PingFang SC" {
		t.Fatalf("unexpected set_font payload: %+v", gotFont)
	}
}

func TestUIFontPrefsPreserveThemeAndNormalize(t *testing.T) {
	if got := normalizeUIFontFamily("  \"PingFang SC\";{} \n "); got != "PingFang SC" {
		t.Fatalf("expected sanitized font PingFang SC, got %q", got)
	}
	if got := normalizeUIFontFamily("   "); got != "" {
		t.Fatalf("expected empty font after trim, got %q", got)
	}

	stateDir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = stateDir
	if got := app.GetUIFont(); got != "" {
		t.Fatalf("expected default font empty, got %q", got)
	}
	if got := app.SetUITheme("light"); got != uiThemeLight {
		t.Fatalf("expected light theme, got %q", got)
	}
	if got := app.SetUIFont("PingFang SC"); got != "PingFang SC" {
		t.Fatalf("expected PingFang SC, got %q", got)
	}
	if got := app.GetUITheme(); got != uiThemeLight {
		t.Fatalf("SetUIFont must preserve theme, got %q", got)
	}
	// Changing theme again must preserve FontFamily.
	app.SetUITheme("dark")
	reloaded := NewApp()
	reloaded.stateDirOverride = stateDir
	if got := reloaded.GetUITheme(); got != uiThemeDark {
		t.Fatalf("expected dark theme after reload, got %q", got)
	}
	if got := reloaded.GetUIFont(); got != "PingFang SC" {
		t.Fatalf("SetUITheme must preserve FontFamily across reload, got %q", got)
	}

	prof := RemoteHostProfile{
		ID:              "prof-font",
		Name:            "font-host",
		SessionProtocol: SessionProtocolDirectStream,
		Host:            "127.0.0.1",
		Port:            34890,
	}
	initP := buildViewerInitPayloadWithPrefsAndPool(prof, "127.0.0.1", 34890, "127.0.0.1:1234", "tok", "dark", false, "PingFang SC", nil)
	if initP.UiFont != "PingFang SC" {
		t.Fatalf("expected init payload UiFont=PingFang SC, got %q", initP.UiFont)
	}

	sorted := normalizeAndSortSystemFontOptions([]SystemFontOption{
		{Family: "@Microsoft YaHei UI", DisplayName: "@微软雅黑 UI"},
		{Family: "Arial", DisplayName: "Arial"},
		{Family: "Microsoft YaHei UI", DisplayName: "Microsoft YaHei UI"},
		{Family: "Microsoft YaHei UI", DisplayName: "微软雅黑 UI", CJK: true},
		{Family: "PingFang SC", DisplayName: "苹方-简"},
	})
	if len(sorted) != 3 {
		t.Fatalf("expected 3 deduplicated non-vertical fonts, got %+v", sorted)
	}
	if !sorted[0].CJK || !sorted[1].CJK || sorted[2].Family != "Arial" {
		t.Fatalf("expected CJK fonts sorted before Latin fonts, got %+v", sorted)
	}
}

func TestListSystemFontsSmoke(t *testing.T) {
	app := NewApp()
	fonts := app.ListSystemFonts()
	if (runtime.GOOS == "windows" || runtime.GOOS == "darwin") && len(fonts) == 0 {
		t.Fatalf("expected non-empty system font list on desktop host")
	}
	var pingfang []SystemFontOption
	for _, f := range fonts {
		if strings.Contains(strings.ToLower(f.Family), "pingfang") || strings.Contains(f.DisplayName, "苹") || strings.Contains(f.DisplayName, "萍") {
			pingfang = append(pingfang, f)
		}
		if f.Family == "" || f.DisplayName == "" {
			t.Fatalf("unexpected empty font entry: %+v", f)
		}
		if f.Family[0] == '@' {
			t.Fatalf("vertical font should be filtered out: %+v", f)
		}
	}
	t.Logf("found %d system fonts, samplePingFang=%+v", len(fonts), pingfang)
}

