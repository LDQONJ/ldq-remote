//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDarwinElevationQuoting(t *testing.T) {
	path := "/Users/demo user/Desktop/LDQ远程's.app/Contents/MacOS/ldq-remote-service"
	quoted := shellQuotePOSIX(path)
	wantShell := `'/Users/demo user/Desktop/LDQ远程'\''s.app/Contents/MacOS/ldq-remote-service'`
	if quoted != wantShell {
		t.Fatalf("shellQuotePOSIX = %q, want %q", quoted, wantShell)
	}

	as := appleScriptDoubleQuotedLiteral(`say "hi" \ path` + "\n" + `next`)
	wantAS := `"say \"hi\" \\ path\nnext"`
	if as != wantAS {
		t.Fatalf("appleScriptDoubleQuotedLiteral = %q, want %q", as, wantAS)
	}
}

func TestQueryDarwinBinaryFileMetaWithoutExec(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "executed.txt")
	binPath := filepath.Join(dir, "ldq-remote-streamer")
	script := "#!/bin/sh\necho executed > \"" + marker + "\"\necho v9.9.9\n"
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	ver, modUnix, sum := queryDarwinBinaryFileMeta(binPath, false)
	if ver != "" {
		t.Fatalf("expected empty version when queryVersionCLI=false, got %q", ver)
	}
	if modUnix <= 0 || len(sum) != 64 {
		t.Fatalf("expected valid modTime and sha256, got mod=%d sum=%q", modUnix, sum)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected binary NOT to be executed when queryVersionCLI=false")
	}

	if tryRunDarwinSessionAgentCLI([]string{"ldq-remote", "-minimized"}) {
		t.Fatalf("expected -minimized not to enter session-agent CLI")
	}
}

func TestResolveDarwinBundleHelperPath(t *testing.T) {
	appContents := filepath.Join(t.TempDir(), "LDQ远程.app", "Contents")
	macOSDir := filepath.Join(appContents, "MacOS")
	helpersDir := filepath.Join(appContents, "Helpers")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(helpersDir, 0o755); err != nil {
		t.Fatal(err)
	}

	legacyStreamer := filepath.Join(macOSDir, "ldq-remote-streamer")
	if err := os.WriteFile(legacyStreamer, []byte("legacy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDarwinBundleHelperPath(macOSDir, "ldq-remote-streamer"); got != legacyStreamer {
		t.Fatalf("fallback legacy streamer = %q, want %q", got, legacyStreamer)
	}

	helperStreamer := filepath.Join(helpersDir, "ldq-remote-streamer")
	if err := os.WriteFile(helperStreamer, []byte("helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDarwinBundleHelperPath(macOSDir, "ldq-remote-streamer"); got != helperStreamer {
		t.Fatalf("preferred Contents/Helpers streamer = %q, want %q", got, helperStreamer)
	}

	desktopExe := filepath.Join(macOSDir, "ldq-remote")
	if err := os.WriteFile(desktopExe, []byte("gui"), 0o755); err != nil {
		t.Fatal(err)
	}
	svcHelperMacOS := filepath.Join(helpersDir, "LDQ远程后台服务.app", "Contents", "MacOS")
	if err := os.MkdirAll(svcHelperMacOS, 0o755); err != nil {
		t.Fatal(err)
	}
	svcHelperExe := filepath.Join(svcHelperMacOS, "ldq-remote-service")
	if err := os.WriteFile(svcHelperExe, []byte("svc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDarwinMainBundleMacOSDir(svcHelperExe); got != macOSDir {
		t.Fatalf("resolveDarwinMainBundleMacOSDir(svcHelperExe) = %q, want %q", got, macOSDir)
	}
}

func TestClassifyLinuxPkexecError(t *testing.T) {
	baseErr := os.ErrPermission
	for _, tc := range []struct {
		code int
		out  string
	}{
		{126, "Error executing command as another user: Request dismissed"},
		{127, "Error executing command as another user: Not authorized"},
		{1, "Authentication cancelled by user"},
	} {
		got := classifyLinuxPkexecError(tc.code, tc.out, baseErr)
		if got == nil || got.Error() != "已取消管理员密码授权" {
			t.Fatalf("code=%d out=%q -> got %v, want 已取消管理员密码授权", tc.code, tc.out, got)
		}
	}

	other := classifyLinuxPkexecError(1, "systemctl failed", baseErr)
	if other == nil || other.Error() == "已取消管理员密码授权" {
		t.Fatalf("expected real error to preserve message, got %v", other)
	}
}
