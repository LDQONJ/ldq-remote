//go:build linux && !android

package tunnel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderLinuxSystemdUnitModes(t *testing.T) {
	sysUnit := renderLinuxSystemdUnit("/opt/ldq-remote/ldq-remote-service", "/var/lib/ldq-remote", true)
	if !strings.Contains(sysUnit, "WantedBy=multi-user.target") ||
		!strings.Contains(sysUnit, "After=network-online.target") ||
		!strings.Contains(sysUnit, "-state-dir=/var/lib/ldq-remote") {
		t.Fatalf("unexpected system unit:\n%s", sysUnit)
	}

	userUnit := renderLinuxSystemdUnit("/opt/ldq-remote/ldq-remote-service", "/home/demo/.config/ldq-remote", false)
	if !strings.Contains(userUnit, "WantedBy=default.target") ||
		!strings.Contains(userUnit, "After=graphical-session.target network-online.target") {
		t.Fatalf("unexpected user unit:\n%s", userUnit)
	}
}

func TestMigrateLinuxUserStateToSystemDirOnce(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(srcDir, "host_identity.json"), []byte(`{"id":"user-orig"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "host_room"), []byte("demo-room-1234\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "authorized_clients.json"), []byte(`{"clients":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveServiceConfigAtomic(ServiceConfigPath(srcDir), ServiceConfig{
		ServerAddr: "relay.example.com:34880",
		Room:       "demo-room-1234",
		Token:      "secret-token-123456",
		StateDir:   srcDir,
	}); err != nil {
		t.Fatal(err)
	}

	migrateLinuxUserStateToSystemDirOnce(srcDir, dstDir)

	gotID, err := os.ReadFile(filepath.Join(dstDir, "host_identity.json"))
	if err != nil || string(gotID) != `{"id":"user-orig"}` {
		t.Fatalf("expected host_identity.json migrated, got %q err=%v", string(gotID), err)
	}
	gotRoom, err := os.ReadFile(filepath.Join(dstDir, "host_room"))
	if err != nil || strings.TrimSpace(string(gotRoom)) != "demo-room-1234" {
		t.Fatalf("expected host_room migrated, got %q err=%v", string(gotRoom), err)
	}
	gotCfg, err := LoadServiceConfig(ServiceConfigPath(dstDir))
	if err != nil || filepath.Clean(gotCfg.StateDir) != filepath.Clean(dstDir) {
		t.Fatalf("expected service_config.json stateDir rewritten to %q, got %+v err=%v", dstDir, gotCfg, err)
	}

	// Second call must NOT overwrite an already-initialized host_identity.json.
	if err := os.WriteFile(filepath.Join(srcDir, "host_identity.json"), []byte(`{"id":"changed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	migrateLinuxUserStateToSystemDirOnce(srcDir, dstDir)
	gotID2, _ := os.ReadFile(filepath.Join(dstDir, "host_identity.json"))
	if string(gotID2) != `{"id":"user-orig"}` {
		t.Fatalf("migration must be idempotent once dst host_identity.json exists, got %q", string(gotID2))
	}
}

func TestLinuxAdminGroupIDLookup(t *testing.T) {
	gid, ok := linuxAdminGroupID()
	if ok && gid <= 0 {
		t.Fatalf("expected positive gid when linuxAdminGroupID succeeds, got %d", gid)
	}
}
