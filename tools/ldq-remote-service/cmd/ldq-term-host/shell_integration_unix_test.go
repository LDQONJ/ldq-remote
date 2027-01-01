//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBashIntegrationSyntaxAndDirectives(t *testing.T) {
	rcPath, zdir, err := ensureUnixShellIntegrationFiles(os.Getuid(), os.Getgid())
	if err != nil {
		t.Fatalf("ensureUnixShellIntegrationFiles: %v", err)
	}
	raw, err := os.ReadFile(rcPath)
	if err != nil {
		t.Fatalf("read bash_init.sh: %v", err)
	}
	body := string(raw)
	for _, want := range []string{
		"[ -r /etc/bash.bashrc ] && . /etc/bash.bashrc",
		`env LDQ_SHELL_LOGIN=1 "$__sh" --rcfile "$__ldq_bash_rc" -i`,
		"__ldq_can_read_wrapper",
		"/etc/passwd",
		`if [ -z "$(trap -p DEBUG 2>/dev/null || true)" ]; then`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("bash_init.sh missing expected snippet %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(zdir, ".zshenv")); err != nil {
		t.Fatalf("expected .zshenv wrapper: %v", err)
	}
	if bashPath, err := exec.LookPath("bash"); err == nil {
		if out, cErr := exec.Command(bashPath, "-n", rcPath).CombinedOutput(); cErr != nil {
			t.Fatalf("bash -n %s failed: %v\n%s", rcPath, cErr, string(out))
		}
	}
}

func TestZshIntegrationDynamicZdotdir(t *testing.T) {
	zshPath, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh not installed")
	}
	_, zdir, err := ensureUnixShellIntegrationFiles(os.Getuid(), os.Getgid())
	if err != nil {
		t.Fatalf("ensureUnixShellIntegrationFiles: %v", err)
	}
	for _, name := range []string{".zshenv", ".zprofile", ".zshrc", ".zlogin"} {
		p := filepath.Join(zdir, name)
		if out, cErr := exec.Command(zshPath, "-n", p).CombinedOutput(); cErr != nil {
			t.Fatalf("zsh -n %s failed: %v\n%s", p, cErr, string(out))
		}
	}

	home := t.TempDir()
	custom := filepath.Join(home, ".config", "zsh")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatalf("mkdir custom zdotdir: %v", err)
	}
	logFile := filepath.Join(home, "loaded.log")
	write := func(path, content string) {
		t.Helper()
		if wErr := os.WriteFile(path, []byte(content), 0o644); wErr != nil {
			t.Fatalf("write %s: %v", path, wErr)
		}
	}
	write(filepath.Join(home, ".zshenv"), "export ZDOTDIR=\""+custom+"\"\necho zshenv >> \""+logFile+"\"\n")
	write(filepath.Join(custom, ".zprofile"), "echo zprofile >> \""+logFile+"\"\n")
	write(filepath.Join(custom, ".zshrc"), "echo zshrc >> \""+logFile+"\"\n")
	write(filepath.Join(custom, ".zlogin"), "echo zlogin >> \""+logFile+"\"\n")

	env := []string{
		"HOME=" + home,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"LDQ_ZDOTDIR=" + zdir,
		"ZDOTDIR=" + zdir,
		"TERM=xterm-256color",
	}
	cmd := exec.Command(zshPath, "-l", "-i", "-c", "printf 'ZDOTDIR=%s|LDQ_Z=%s|LDQ_O=%s' \"${ZDOTDIR-}\" \"${LDQ_ZDOTDIR-}\" \"${LDQ_ORIG_ZDOTDIR-}\"")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("zsh run failed: %v\n%s", err, string(out))
	}
	gotLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read loaded.log: %v\nout=%s", err, string(out))
	}
	lines := strings.TrimSpace(string(gotLog))
	if lines != "zshenv\nzprofile\nzshrc\nzlogin" {
		t.Fatalf("unexpected zsh load order: %q\nout=%s", lines, string(out))
	}
	wantTail := "ZDOTDIR=" + custom + "|LDQ_Z=|LDQ_O="
	if !strings.Contains(string(out), wantTail) {
		t.Fatalf("expected final env %q, got output %q", wantTail, string(out))
	}
}
