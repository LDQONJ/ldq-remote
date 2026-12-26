package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassifyAndSelectLinuxUpdateAsset(t *testing.T) {
	if got := classifyLinuxUpdatePackage("/tmp/ldq-remote-v0.4.0-linux-amd64.deb"); got != "deb" {
		t.Fatalf("expected deb, got %q", got)
	}
	if got := classifyLinuxUpdatePackage("/tmp/ldq-remote-v0.4.0-linux-amd64.rpm"); got != "rpm" {
		t.Fatalf("expected rpm, got %q", got)
	}
	if got := classifyLinuxUpdatePackage("/tmp/ldq-remote-v0.4.0-linux-amd64-portable.tar.gz"); got != "tar.gz" {
		t.Fatalf("expected tar.gz, got %q", got)
	}
	if got := classifyLinuxUpdatePackage("/tmp/ldq-remote.exe"); got != "" {
		t.Fatalf("expected empty for .exe, got %q", got)
	}

	dir := t.TempDir()
	exe := filepath.Join(dir, "ldq-remote")
	if got := detectLinuxPackageFormat(exe); got != "portable" {
		t.Fatalf("expected portable without marker, got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, linuxPkgMarkerFileName), []byte("rpm\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectLinuxPackageFormat(exe); got != "rpm" {
		t.Fatalf("expected rpm from marker, got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, linuxPkgMarkerFileName), []byte("deb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectLinuxPackageFormat(exe); got != "deb" {
		t.Fatalf("expected deb from marker, got %q", got)
	}

	tgt := WindowsManifestTarget{
		Version:  "0.4.0",
		Setup:    &UpdateAsset{Name: "app.deb", URL: "https://example.com/app.deb"},
		RPM:      &UpdateAsset{Name: "app.rpm", URL: "https://example.com/app.rpm"},
		Portable: &UpdateAsset{Name: "app.tar.gz", URL: "https://example.com/app.tar.gz"},
	}
	if got := selectPlatformUpdateAssetWithFormat(tgt, "linux", "installer", "rpm"); got == nil || got.Name != "app.rpm" {
		t.Fatalf("expected app.rpm for rpm install, got %+v", got)
	}
	if got := selectPlatformUpdateAssetWithFormat(tgt, "linux", "installer", "deb"); got == nil || got.Name != "app.deb" {
		t.Fatalf("expected app.deb for deb install, got %+v", got)
	}
	if got := selectPlatformUpdateAssetWithFormat(tgt, "linux", "portable", "portable"); got == nil || got.Name != "app.tar.gz" {
		t.Fatalf("expected app.tar.gz for portable install, got %+v", got)
	}
}

func TestShouldRequireAdminForLinuxUpdate(t *testing.T) {
	if shouldRequireAdminForLinuxUpdate("deb", 0, false, false) {
		t.Fatalf("root should never require admin escalation")
	}
	if !shouldRequireAdminForLinuxUpdate("deb", 1000, false, true) {
		t.Fatalf("deb must require admin for non-root")
	}
	if !shouldRequireAdminForLinuxUpdate("rpm", 1000, false, true) {
		t.Fatalf("rpm must require admin for non-root")
	}
	if !shouldRequireAdminForLinuxUpdate("tar.gz", 1000, true, true) {
		t.Fatalf("system systemd unit must require admin for non-root")
	}
	if !shouldRequireAdminForLinuxUpdate("tar.gz", 1000, false, false) {
		t.Fatalf("non-writable target dir must require admin")
	}
	if shouldRequireAdminForLinuxUpdate("tar.gz", 1000, false, true) {
		t.Fatalf("writable user tar.gz install should not require admin")
	}
}

func TestBuildLinuxSelfUpdateScriptInvariants(t *testing.T) {
	plan := linuxUpdatePlan{
		PkgKind:      "tar.gz",
		PkgPath:      "/tmp/dl/ldq-remote-v0.4.0-linux-amd64-portable.tar.gz",
		CleanupDir:   "/tmp/dl",
		TargetDir:    "/opt/ldq-remote-test",
		AppPID:       12345,
		ConsoleUID:   1000,
		ConsoleUser:  "ldq",
		ConsoleHome:  "/home/ldq",
		WasMinimized: true,
		NeedsAdmin:   true,
		LogPath:      "/var/log/ldq-remote-update.log",
	}
	script := buildLinuxSelfUpdateScript(plan, "/tmp/work")

	extractIdx := strings.Index(script, `tar -xzf "$EFFECTIVE_PKG" -C "$EXTRACT_DIR"`)
	notifyIdx := strings.Index(script, `service notify-updating`)
	stopGuiIdx := strings.Index(script, `kill -TERM "$pid"`)
	swapIdx := strings.Index(script, `mv "$TARGET_DIR" "$BACKUP_DIR"`)
	rollbackIdx := strings.Index(script, `mv "$BACKUP_DIR" "$TARGET_DIR"`)
	if extractIdx < 0 || notifyIdx < 0 || stopGuiIdx < 0 || swapIdx < 0 || rollbackIdx < 0 {
		t.Fatalf("missing expected self-update stages: extract=%d notify=%d stop=%d swap=%d rollback=%d",
			extractIdx, notifyIdx, stopGuiIdx, swapIdx, rollbackIdx)
	}
	if !(extractIdx < notifyIdx && notifyIdx < stopGuiIdx && stopGuiIdx < swapIdx) {
		t.Fatalf("expected strict stage ordering extract < notify-updating < stop < atomic-swap")
	}
	if strings.Contains(script, "kill") && strings.Contains(script, "ldq-term-host\"") &&
		strings.Contains(script, "STREAMER_PIDS") {
		// Ensure ldq-term-host is only chmod'd, never added to kill targets.
		for _, line := range strings.Split(script, "\n") {
			if strings.Contains(line, "ldq-term-host") && !strings.Contains(line, "chmod") && !strings.Contains(line, "KEEP ldq-term-host") {
				t.Fatalf("unexpected ldq-term-host reference in updater script: %s", line)
			}
		}
	}
	boot := buildLinuxAdminBootstrapScript("/tmp/work/run-update.sh", "/var/log/ldq-remote-update.log")
	if !strings.Contains(boot, "systemd-run") || !strings.Contains(boot, "setsid") {
		t.Fatalf("expected bootstrap script to detach via systemd-run or setsid")
	}
}
