package main

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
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

	app.clientMu.Lock()
	app.activeClient = &activeClientSession{profile: prof, viewerBridge: bridge}
	app.clientMu.Unlock()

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
}

