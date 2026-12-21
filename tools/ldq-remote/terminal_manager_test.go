package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopTerminalEncryptedCredsAndBridgeLifecycle(t *testing.T) {
	dir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = dir

	profilesPath := filepath.Join(dir, clientProfilesFileName)
	initial := []RemoteHostProfile{
		{
			ID:           "prof-win-1",
			Name:         "MyWindowsPC",
			HostOS:       "windows",
			TunnelRoom:   "room-win-1",
			TunnelToken:  "room-token-1234567890",
			TunnelServer: "127.0.0.1:34880",
			Username:     "rdpUser",
			Password:     "rdpSecret",
		},
	}
	if err := saveRemoteProfilesAtomic(profilesPath, initial); err != nil {
		t.Fatalf("save initial profiles: %v", err)
	}

	app.termBridgeMu.Lock()
	bridge, err := app.ensureTerminalBridgeLocked()
	app.termBridgeMu.Unlock()
	if err != nil {
		t.Fatalf("start terminal bridge: %v", err)
	}
	defer app.closeTerminalBridge()

	// 1. Unknown profile returns error cleanly.
	if _, _, _, err := app.saveTerminalCredentials("missing", "u", "p", "", false); err == nil {
		t.Fatalf("expected error for missing profile")
	}

	// 2. Save terminal credentials and verify encrypted on disk.
	hasSaved, savedUser, savedDomain, err := app.saveTerminalCredentials("prof-win-1", "termAdmin", "SuperSecretTermPassword!", "WORKGROUP", false)
	if err != nil {
		t.Fatalf("save creds failed: %v", err)
	}
	if !hasSaved || savedUser != "termAdmin" || savedDomain != "WORKGROUP" {
		t.Fatalf("unexpected saved summary: has=%v user=%q dom=%q", hasSaved, savedUser, savedDomain)
	}

	rawDisk, err := os.ReadFile(profilesPath)
	if err != nil {
		t.Fatalf("read disk profiles: %v", err)
	}
	if strings.Contains(string(rawDisk), "SuperSecretTermPassword!") {
		t.Fatalf("expected terminalPassword to be encrypted on disk, found plaintext!")
	}

	loaded, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("reload profiles: len=%d err=%v", len(loaded), err)
	}
	if loaded[0].TerminalUsername != "termAdmin" || loaded[0].TerminalPassword != "SuperSecretTermPassword!" || loaded[0].TerminalDomain != "WORKGROUP" {
		t.Fatalf("unexpected decrypted terminal creds: %+v", loaded[0])
	}

	// 3. Clear terminal credentials.
	hasSaved, savedUser, savedDomain, err = app.saveTerminalCredentials("prof-win-1", "", "", "", true)
	if err != nil {
		t.Fatalf("clear creds failed: %v", err)
	}
	if hasSaved || savedUser != "" || savedDomain != "" {
		t.Fatalf("expected cleared summary, got has=%v user=%q dom=%q", hasSaved, savedUser, savedDomain)
	}
	loaded, err = loadRemoteProfilesFromPath(profilesPath)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("reload after clear: err=%v", err)
	}
	if loaded[0].TerminalUsername != "" || loaded[0].TerminalPassword != "" || loaded[0].TerminalDomain != "" {
		t.Fatalf("expected terminal creds cleared, got %+v", loaded[0])
	}

	// 4. Route summary when disconnected is non-fatal.
	connected, _, _ := bridge.resolveRouteSummary("prof-win-1")
	if connected {
		t.Fatalf("expected disconnected route summary")
	}
}
