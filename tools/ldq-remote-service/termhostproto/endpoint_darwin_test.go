//go:build darwin

package termhostproto

import (
	"strings"
	"testing"
)

func TestDarwinSocketNameAndPathLength(t *testing.T) {
	id := "term-0123456789abcdef01234567"
	name := SocketNameForSession(id)
	got, ok := SessionIDFromSocketName(name)
	if !ok || got != id {
		t.Fatalf("unexpected parsed id: %q %v", got, ok)
	}
	if _, ok := SessionIDFromSocketName("other.sock"); ok {
		t.Fatalf("should reject unrelated socket name")
	}
	sysPath := SocketPathForSession(SystemSocketDir, id)
	if len(sysPath) >= 103 {
		t.Fatalf("system socket path too long (%d): %s", len(sysPath), sysPath)
	}
	usrPath := SocketPathForSession(UserSocketDir(501), id)
	if len(usrPath) >= 103 {
		t.Fatalf("user socket path too long (%d): %s", len(usrPath), usrPath)
	}
}

func TestDarwinDefaultTitleAndShellArgs(t *testing.T) {
	if got := FormatDefaultTitleForOS("Zsh", false, "darwin"); got != "Zsh" {
		t.Fatalf("unexpected user title: %q", got)
	}
	if got := FormatDefaultTitleForOS("Zsh", true, "darwin"); got != "root:Zsh" {
		t.Fatalf("unexpected root title: %q", got)
	}
	for _, id := range []string{"zsh", "bash", "fish", "ksh", "csh", "tcsh", "sh", "ash", "dash", "mksh", "oksh", "yash"} {
		if args := ShellArgsForDarwin(id); len(args) != 1 || args[0] != "-l" {
			t.Fatalf("ShellArgsForDarwin(%q) = %v, want [-l]", id, args)
		}
	}
	if args := ShellArgsForDarwin("pwsh"); len(args) != 1 || args[0] != "-NoLogo" {
		t.Fatalf("expected -NoLogo for pwsh, got %v", args)
	}
}

func TestBuildDarwinPTYEnvStripsStaleVars(t *testing.T) {
	t.Setenv("LDQ_SHELL_LOGIN", "1")
	t.Setenv("LDQ_ZDOTDIR", "/tmp/stale-zdot")
	t.Setenv("LDQ_ORIG_ZDOTDIR", "/tmp/stale-orig")
	t.Setenv("ENV", "/tmp/stale-env")
	t.Setenv("BASH_ENV", "/tmp/stale-bashenv")
	t.Setenv("SHLVL", "3")
	t.Setenv("OLDPWD", "/tmp/old")
	t.Setenv("PWD", "/tmp/pwd")
	t.Setenv("ZDOTDIR", "/tmp/other-zdot")
	t.Setenv("XDG_CONFIG_HOME", "/tmp/other-xdg")

	env := BuildDarwinPTYEnv("ldq_other_user_test", "/Users/ldq_other_user_test", "/bin/zsh", "term-xyz")
	kv := make(map[string]string, len(env))
	for _, item := range env {
		if idx := strings.IndexByte(item, '='); idx > 0 {
			kv[item[:idx]] = item[idx+1:]
		}
	}
	for _, stripped := range []string{
		"LDQ_SHELL_LOGIN", "LDQ_ZDOTDIR", "LDQ_ORIG_ZDOTDIR",
		"ENV", "BASH_ENV", "SHLVL", "OLDPWD", "PWD",
		"ZDOTDIR", "XDG_CONFIG_HOME",
	} {
		if v, ok := kv[stripped]; ok {
			t.Fatalf("expected %s to be stripped, got %q", stripped, v)
		}
	}
	if kv["HOME"] != "/Users/ldq_other_user_test" || kv["USER"] != "ldq_other_user_test" || kv["SHELL"] != "/bin/zsh" {
		t.Fatalf("unexpected identity env: HOME=%q USER=%q SHELL=%q", kv["HOME"], kv["USER"], kv["SHELL"])
	}
}

func TestClampDarwinGroups(t *testing.T) {
	raw := []uint32{20, 12, 61, 79, 80, 81, 399, 33, 98, 100, 204, 250, 395, 398, 400, 702, 701, 20}
	got := ClampDarwinGroups(20, raw, 16)
	if len(got) != 16 {
		t.Fatalf("expected 16 groups, got %d (%v)", len(got), got)
	}
	if got[0] != 20 || got[1] != 80 {
		t.Fatalf("expected primary gid 20 and admin gid 80 prioritized, got %v", got)
	}
	seen := make(map[uint32]bool)
	for _, g := range got {
		if seen[g] {
			t.Fatalf("duplicate gid %d in %v", g, got)
		}
		seen[g] = true
	}
}
