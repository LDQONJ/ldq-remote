//go:build linux

package termhostproto

import (
	"os"
	"strings"
	"testing"
)

func TestLinuxSocketPathsAndTitle(t *testing.T) {
	sysPath := SocketPathForSession(SystemSocketDir, "term-1234567890abcdef")
	if len(sysPath) >= 107 {
		t.Fatalf("system socket path too long (%d): %s", len(sysPath), sysPath)
	}
	usrPath := SocketPathForSession(UserSocketDir(1000), "term-1234567890abcdef")
	if len(usrPath) >= 107 {
		t.Fatalf("user socket path too long (%d): %s", len(usrPath), usrPath)
	}
	if got := FormatDefaultTitleForOS("Bash", false, "linux"); got != "Bash" {
		t.Fatalf("unexpected user title: %q", got)
	}
	if got := FormatDefaultTitleForOS("", true, "linux"); got != "root:Bash" {
		t.Fatalf("unexpected root title: %q", got)
	}
}

func TestParsePasswdUserShellAndPTY(t *testing.T) {
	sample := "root:x:0:0:root:/root:/bin/bash\nldq:x:1000:1000::/home/ldq:/usr/bin/zsh\nsvc:x:999:999::/nonexistent:/usr/sbin/nologin\n"
	if got := ParsePasswdUserShell(sample, "ldq"); got != "/usr/bin/zsh" {
		t.Fatalf("ldq shell = %q, want /usr/bin/zsh", got)
	}
	if got := ParsePasswdUserShell(sample, "svc"); got != "" {
		t.Fatalf("nologin shell should be empty, got %q", got)
	}
	shells := DiscoverLinuxShells("")
	if len(shells) == 0 {
		t.Fatalf("expected at least one shell on Linux")
	}
	m, s, err := OpenLinuxPTY()
	if err != nil {
		t.Fatalf("OpenLinuxPTY failed: %v", err)
	}
	defer m.Close()
	defer s.Close()
	if !strings.HasPrefix(s.Name(), "/dev/pts/") {
		t.Fatalf("unexpected slave name: %q", s.Name())
	}
	if _, err := os.Stat(s.Name()); err != nil {
		t.Fatalf("slave stat failed: %v", err)
	}
}

func TestShellArgsForLinuxLoginShells(t *testing.T) {
	for _, id := range []string{"bash", "zsh", "fish", "ksh", "csh", "tcsh", "sh", "ash", "dash", "mksh", "oksh", "yash"} {
		args := ShellArgsForLinux(id)
		if len(args) != 1 || args[0] != "-l" {
			t.Fatalf("ShellArgsForLinux(%q) = %v, want [-l]", id, args)
		}
	}
	if args := ShellArgsForLinux("pwsh"); len(args) != 1 || args[0] != "-NoLogo" {
		t.Fatalf("ShellArgsForLinux(pwsh) = %v, want [-NoLogo]", args)
	}
}

func TestBuildLinuxPTYEnvStripsStaleVars(t *testing.T) {
	t.Setenv("LDQ_SHELL_LOGIN", "1")
	t.Setenv("LDQ_ZDOTDIR", "/tmp/stale-zdot")
	t.Setenv("LDQ_ORIG_ZDOTDIR", "/tmp/stale-orig")
	t.Setenv("ENV", "/tmp/stale-ashrc")
	t.Setenv("BASH_ENV", "/tmp/stale-bashenv")
	t.Setenv("SHLVL", "4")
	t.Setenv("OLDPWD", "/tmp/old")
	t.Setenv("PWD", "/tmp/pwd")

	env := BuildLinuxPTYEnv("alice", "/home/alice", "/bin/ash", "term-abc")
	kv := make(map[string]string, len(env))
	for _, item := range env {
		if idx := strings.IndexByte(item, '='); idx > 0 {
			kv[item[:idx]] = item[idx+1:]
		}
	}
	for _, stripped := range []string{"LDQ_SHELL_LOGIN", "LDQ_ZDOTDIR", "LDQ_ORIG_ZDOTDIR", "ENV", "BASH_ENV", "SHLVL", "OLDPWD", "PWD"} {
		if v, ok := kv[stripped]; ok {
			t.Fatalf("expected %s to be stripped, got %q", stripped, v)
		}
	}
	if kv["HOME"] != "/home/alice" || kv["USER"] != "alice" || kv["LOGNAME"] != "alice" || kv["SHELL"] != "/bin/ash" {
		t.Fatalf("unexpected identity env: HOME=%q USER=%q LOGNAME=%q SHELL=%q", kv["HOME"], kv["USER"], kv["LOGNAME"], kv["SHELL"])
	}
}
