package winupdate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseCLIOptions(t *testing.T) {
	// Legacy Inno Setup silent flags must map cleanly to Silent + SuppressMsgBoxes + NoRestart.
	got := ParseCLIOptions([]string{"/SP-", "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/LDQ-MINIMIZED"}, "ldq-remote-v0.3.8-windows-amd64-setup.exe")
	if !got.Silent || !got.SuppressMsgBoxes || !got.NoRestart || !got.Minimized || got.Uninstall {
		t.Fatalf("unexpected legacy silent parse: %+v", got)
	}

	// Uninstall mode is auto-detected from executable name.
	uninst := ParseCLIOptions([]string{"/silent", "/remove-data"}, `C:\Program Files\LDQ Remote\ldq-uninstall.exe`)
	if !uninst.Uninstall || !uninst.Silent || !uninst.RemoveUserData {
		t.Fatalf("unexpected uninstall parse: %+v", uninst)
	}

	// Custom dir and task flags.
	custom := ParseCLIOptions([]string{`/dir=D:\Apps\LDQ Remote`, `/desktop-icon`, `/no-autostart`, `/no-add-to-path`}, "setup.exe")
	if custom.InstallDir != `D:\Apps\LDQ Remote` || !custom.DesktopIconSet || !custom.DesktopIcon || !custom.AutostartSet || custom.Autostart || !custom.AddToPathSet || custom.AddToPath {
		t.Fatalf("unexpected custom parse: %+v", custom)
	}
	addPathOpt := ParseCLIOptions([]string{`--add-to-path`}, "setup.exe")
	if !addPathOpt.AddToPathSet || !addPathOpt.AddToPath {
		t.Fatalf("unexpected add-to-path parse: %+v", addPathOpt)
	}
	vbOpt := ParseCLIOptions([]string{`/vbcable-only`, `/dir=C:\LDQ`}, `C:\LDQ\ldq-uninstall.exe`)
	if !vbOpt.VBCableOnly || vbOpt.InstallDir != `C:\LDQ` {
		t.Fatalf("unexpected vbcable-only parse: %+v", vbOpt)
	}
	vbStatus := ParseCLIOptions([]string{`--vbcable-status`}, `C:\LDQ\ldq-uninstall.exe`)
	if !vbStatus.VBCableStatus {
		t.Fatalf("unexpected vbcable-status parse: %+v", vbStatus)
	}
	vbInst := ParseCLIOptions([]string{`/install-vbcable`}, "setup.exe")
	if !vbInst.InstallVBCable {
		t.Fatalf("unexpected install-vbcable parse: %+v", vbInst)
	}
}

func TestSystemPathValueHelpers(t *testing.T) {
	base := `%SystemRoot%\system32;%SystemRoot%;C:\Program Files\Git\cmd`
	added, changed := AddDirToPathValue(base, `C:\Program Files\LDQ Remote\`)
	if !changed {
		t.Fatalf("expected changed=true when adding new dir")
	}
	if added != base+`;C:\Program Files\LDQ Remote` {
		t.Fatalf("unexpected added PATH: %q", added)
	}

	// Duplicate detection ignores case and trailing slashes.
	dup, changed := AddDirToPathValue(added, `c:/program files/ldq remote/`)
	if changed || dup != added {
		t.Fatalf("expected idempotent duplicate skip, changed=%v val=%q", changed, dup)
	}

	// Removal drops matching entries while keeping %SystemRoot% tokens verbatim.
	withDup := added + `;C:\PROGRAM FILES\LDQ REMOTE\`
	removed, changed := RemoveDirFromPathValue(withDup, `C:\Program Files\LDQ Remote`)
	if !changed || removed != base {
		t.Fatalf("unexpected removed PATH: changed=%v got=%q want=%q", changed, removed, base)
	}
	unchanged, changed := RemoveDirFromPathValue(base, `C:\Program Files\LDQ Remote`)
	if changed || unchanged != base {
		t.Fatalf("expected no-op remove, changed=%v got=%q", changed, unchanged)
	}
}

func TestPathAndCommandLineHelpers(t *testing.T) {
	if got := ExtractExePathFromCommandLine(`"C:\Program Files\LDQ Remote\ldq-remote-service.exe" service run -state-dir="C:\ProgramData\ldq-remote"`); got != `C:\Program Files\LDQ Remote\ldq-remote-service.exe` {
		t.Fatalf("quoted ExtractExePathFromCommandLine = %q", got)
	}
	if got := ExtractExePathFromCommandLine(`C:\LDQ\ldq-remote-service.exe service run`); got != `C:\LDQ\ldq-remote-service.exe` {
		t.Fatalf("unquoted ExtractExePathFromCommandLine = %q", got)
	}
	if got := ExtractStateDirFromServiceImagePath(`"C:\LDQ\svc.exe" service run -state-dir="C:\ProgramData\ldq-remote" -foo=1`); got != `C:\ProgramData\ldq-remote` {
		t.Fatalf("ExtractStateDirFromServiceImagePath = %q", got)
	}
	if !IsSafeLdqDataDir(`C:\ProgramData\ldq-remote`) {
		t.Fatalf("expected valid ldq-remote data dir")
	}
	if IsSafeLdqDataDir(`C:\`) || IsSafeLdqDataDir(`C:\Users\bob`) {
		t.Fatalf("expected unsafe dirs to be rejected")
	}
	if _, err := CleanRelInstallPath("../evil.exe"); err == nil {
		t.Fatalf("expected traversal rejection")
	}
	if _, err := CleanRelInstallPath(`C:\Windows\foo.dll`); err == nil {
		t.Fatalf("expected drive-letter rejection")
	}
	if got, err := CleanRelInstallPath(`vdd\driver\mm.dll`); err != nil || got != filepath.FromSlash("vdd/driver/mm.dll") {
		t.Fatalf("CleanRelInstallPath failed: %q err=%v", got, err)
	}
}

func writeFileForTest(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFileForTest(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func TestSwapFilesWithRollbackHappyPathAndExtras(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	stagingDir := filepath.Join(root, "staging")
	backupDir := filepath.Join(root, "backup")

	writeFileForTest(t, filepath.Join(appDir, "ldq-remote.exe"), "old-gui")
	writeFileForTest(t, filepath.Join(appDir, "vdd", "driver", "mm.dll"), "old-vdd")
	writeFileForTest(t, filepath.Join(appDir, LegacyInnoUninstallExe), "legacy-unins")
	writeFileForTest(t, filepath.Join(stagingDir, "ldq-remote.exe"), "new-gui")
	writeFileForTest(t, filepath.Join(stagingDir, "ldq-remote-service.exe"), "new-svc")
	writeFileForTest(t, filepath.Join(stagingDir, "vdd", "driver", "mm.dll"), "new-vdd")

	res, err := SwapFilesWithRollback(
		appDir, stagingDir, backupDir,
		[]string{"ldq-remote.exe", "ldq-remote-service.exe", filepath.Join("vdd", "driver", "mm.dll")},
		[]string{LegacyInnoUninstallExe, LegacyInnoUninstallDat},
		3, 0, SwapOps{},
	)
	if err != nil {
		t.Fatalf("SwapFilesWithRollback: %v", err)
	}
	if len(res.Placed) != 3 || len(res.BackedUp) != 3 {
		t.Fatalf("unexpected swap counts: %+v", res)
	}
	if got := readFileForTest(t, filepath.Join(appDir, "ldq-remote.exe")); got != "new-gui" {
		t.Fatalf("ldq-remote.exe = %q", got)
	}
	if got := readFileForTest(t, filepath.Join(appDir, "ldq-remote-service.exe")); got != "new-svc" {
		t.Fatalf("ldq-remote-service.exe = %q", got)
	}
	if got := readFileForTest(t, filepath.Join(appDir, "vdd", "driver", "mm.dll")); got != "new-vdd" {
		t.Fatalf("mm.dll = %q", got)
	}
	if _, err := os.Stat(filepath.Join(appDir, LegacyInnoUninstallExe)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy uninstaller moved out, err=%v", err)
	}
}

func TestSwapFilesWithRollbackTransientRetryAndHardLockRollback(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	stagingDir := filepath.Join(root, "staging")
	backupDir := filepath.Join(root, "backup")

	writeFileForTest(t, filepath.Join(appDir, "a.exe"), "old-a")
	writeFileForTest(t, filepath.Join(appDir, "b.exe"), "old-b")
	writeFileForTest(t, filepath.Join(stagingDir, "a.exe"), "new-a")
	writeFileForTest(t, filepath.Join(stagingDir, "b.exe"), "new-b")

	// 1. Transient sharing lock on a.exe clears on attempt 3.
	aAttempts := 0
	var ops SwapOps
	ops.Sleep = func(time.Duration) {}
	ops.Rename = func(oldPath, newPath string) error {
		if strings.HasSuffix(oldPath, filepath.Join("app", "a.exe")) && aAttempts < 2 {
			aAttempts++
			return errors.New("sharing violation")
		}
		return os.Rename(oldPath, newPath)
	}
	if _, err := SwapFilesWithRollback(appDir, stagingDir, backupDir, []string{"a.exe", "b.exe"}, nil, 4, 0, ops); err != nil {
		t.Fatalf("expected transient lock to succeed after retry, got %v", err)
	}
	if got := readFileForTest(t, filepath.Join(appDir, "a.exe")); got != "new-a" {
		t.Fatalf("a.exe = %q", got)
	}

	// 2. Hard lock on b.exe during backup phase rolls back a.exe completely (including legacy file).
	root2 := t.TempDir()
	appDir2 := filepath.Join(root2, "app")
	stagingDir2 := filepath.Join(root2, "staging")
	backupDir2 := filepath.Join(root2, "backup")
	writeFileForTest(t, filepath.Join(appDir2, "a.exe"), "old-a")
	writeFileForTest(t, filepath.Join(appDir2, "b.exe"), "old-b")
	writeFileForTest(t, filepath.Join(appDir2, LegacyInnoUninstallExe), "old-unins")
	writeFileForTest(t, filepath.Join(stagingDir2, "a.exe"), "new-a")
	writeFileForTest(t, filepath.Join(stagingDir2, "b.exe"), "new-b")
	writeFileForTest(t, filepath.Join(stagingDir2, "c.exe"), "new-c")

	var failOps SwapOps
	failOps.Sleep = func(time.Duration) {}
	failOps.Rename = func(oldPath, newPath string) error {
		if strings.HasPrefix(oldPath, stagingDir2) && strings.HasSuffix(oldPath, "b.exe") {
			return errors.New("hard lock on staged b.exe")
		}
		return os.Rename(oldPath, newPath)
	}
	_, err := SwapFilesWithRollback(
		appDir2, stagingDir2, backupDir2,
		[]string{"a.exe", "b.exe", "c.exe"},
		[]string{LegacyInnoUninstallExe},
		2, 0, failOps,
	)
	if err == nil {
		t.Fatalf("expected hard lock error")
	}
	if got := readFileForTest(t, filepath.Join(appDir2, "a.exe")); got != "old-a" {
		t.Fatalf("expected a.exe rolled back, got %q", got)
	}
	if got := readFileForTest(t, filepath.Join(appDir2, "b.exe")); got != "old-b" {
		t.Fatalf("expected b.exe rolled back, got %q", got)
	}
	if got := readFileForTest(t, filepath.Join(appDir2, LegacyInnoUninstallExe)); got != "old-unins" {
		t.Fatalf("expected legacy uninstaller rolled back, got %q", got)
	}
	if _, statErr := os.Stat(filepath.Join(appDir2, "c.exe")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected new c.exe absent after rollback, err=%v", statErr)
	}
}
