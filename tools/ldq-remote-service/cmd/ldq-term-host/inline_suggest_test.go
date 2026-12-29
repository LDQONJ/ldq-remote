//go:build windows || darwin || linux

package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
)

type fakeEchoPTY struct {
	meta daemonPTYMeta
	echo bool
}

func (f *fakeEchoPTY) Read([]byte) (int, error)  { return 0, nil }
func (f *fakeEchoPTY) Write([]byte) (int, error) { return 0, nil }
func (f *fakeEchoPTY) Resize(uint16, uint16) error { return nil }
func (f *fakeEchoPTY) Kill()                     {}
func (f *fakeEchoPTY) Wait() int                 { return 0 }
func (f *fakeEchoPTY) Close()                    {}
func (f *fakeEchoPTY) Meta() daemonPTYMeta       { return f.meta }
func (f *fakeEchoPTY) EchoEnabled() bool         { return f.echo }

func TestTermHistoryStorePreloadMatchAndFilter(t *testing.T) {
	home := t.TempDir()
	shellID := "bash"
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", home)
		shellID = "powershell"
		psDir := filepath.Join(home, "Microsoft", "Windows", "PowerShell", "PSReadLine")
		if err := os.MkdirAll(psDir, 0o755); err != nil {
			t.Fatalf("mkdir PSReadLine: %v", err)
		}
		psHist := strings.Join([]string{
			"git status",
			"git commit -m \"init\"",
			"export MY_TOKEN=abc123",
			" secret_leading_space",
			"docker compose up -d",
			"echo 你好世界",
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(psDir, "ConsoleHost_history.txt"), []byte(psHist), 0o600); err != nil {
			t.Fatalf("write ConsoleHost_history.txt: %v", err)
		}
	} else {
		bashHist := strings.Join([]string{
			"#1700000001",
			"git status",
			"git commit -m \"init\"",
			"export MY_TOKEN=abc123",
			" secret_leading_space",
			"docker compose up -d",
			"echo 你好世界",
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(home, ".bash_history"), []byte(bashHist), 0o600); err != nil {
			t.Fatalf("write bash_history: %v", err)
		}
	}

	store := newTermHistoryStore(shellID, home, 0, 0)
	if suf, ok := store.MatchPrefix("git "); !ok || suf != `commit -m "init"` {
		t.Fatalf("expected newest git command, got ok=%v suf=%q", ok, suf)
	}
	// Case-insensitive prefix match preserving suffix original case.
	if suf, ok := store.MatchPrefix("DOCKER "); !ok || suf != "compose up -d" {
		t.Fatalf("case-insensitive match failed: ok=%v suf=%q", ok, suf)
	}
	// Sensitive command and leading-space command must be excluded.
	if suf, ok := store.MatchPrefix("export MY_T"); ok {
		t.Fatalf("sensitive token command should not be stored, got %q", suf)
	}
	if suf, ok := store.MatchPrefix("secret_"); ok {
		t.Fatalf("leading-space command should not be stored, got %q", suf)
	}
	// UTF-8 CJK prefix match.
	if suf, ok := store.MatchPrefix("echo 你好"); !ok || suf != "世界" {
		t.Fatalf("cjk match failed: ok=%v suf=%q", ok, suf)
	}

	// Add new command and verify incremental sync across another store instance.
	store2 := newTermHistoryStore(shellID, home, 0, 0)
	store.Add("git status --short")
	store2.SyncIncremental()
	if suf, ok := store2.MatchPrefix("git s"); !ok || suf != "tatus --short" {
		t.Fatalf("incremental sync failed: ok=%v suf=%q", ok, suf)
	}
}

func TestParseZshHistoryLines(t *testing.T) {
	lines := []string{
		": 1700000001:0;ls -la",
		": 1700000002:0;echo multi \\",
		"line two",
		": 1700000003:0;kubectl get pods -A",
	}
	got := parseZshHistoryLines(lines)
	if len(got) != 2 || got[0] != "ls -la" || got[1] != "kubectl get pods -A" {
		t.Fatalf("unexpected zsh history parse: %#v", got)
	}
}

func TestParsePSReadLineHistoryLines(t *testing.T) {
	lines := []string{
		"\uFEFFGet-Process | Sort-Object CPU -Descending",
		"Write-Host `",
		"  'multiline'",
		"ipconfig /all",
		"$token = 'secret123'",
	}
	got := parsePSReadLineHistoryLines(lines)
	if len(got) != 2 || got[0] != "Get-Process | Sort-Object CPU -Descending" || got[1] != "ipconfig /all" {
		t.Fatalf("unexpected PSReadLine history parse: %#v", got)
	}
}

func TestInlineSuggestEngineOSC133Lifecycle(t *testing.T) {
	home := t.TempDir()
	emu := cvt.NewEmulator(40, 10)
	defer emu.Close()

	pty := &fakeEchoPTY{
		meta: daemonPTYMeta{ShellID: "bash", HomeDir: home, SuggestEnabled: true},
		echo: true,
	}
	eng := newInlineSuggestEngine(pty.meta)
	eng.history.Add("git status --short")
	eng.history.Add("git commit -m \"feat\"")

	emu.RegisterOscHandler(133, func(data []byte) bool {
		eng.HandleOSC133(emu, pty, data)
		return true
	})

	var modes trackedDECModes

	// Prompt with OSC 133;A and 133;B, followed by user typing "git s".
	_, _ = emu.WriteString("\x1b]133;A\x1b\\$ \x1b]133;B\x1b\\git s")
	osc, changed := eng.Evaluate(emu, modes, pty)
	if !changed {
		t.Fatalf("expected suggestion to become active")
	}
	wantSuffix := base64.StdEncoding.EncodeToString([]byte("tatus --short"))
	wantOSC := "\x1b]7771;s;0;7;1;" + wantSuffix + "\x1b\\"
	if string(osc) != wantOSC {
		t.Fatalf("got osc %q, want %q", string(osc), wantOSC)
	}

	// Move cursor left inside input: suffix stays anchored at col 7, curAtEnd becomes 0.
	_, _ = emu.WriteString("\x1b[2D")
	osc, changed = eng.Evaluate(emu, modes, pty)
	if !changed {
		t.Fatalf("expected curAtEnd change when moving cursor left")
	}
	wantMidOSC := "\x1b]7771;s;0;7;0;" + wantSuffix + "\x1b\\"
	if string(osc) != wantMidOSC {
		t.Fatalf("got mid-cursor osc %q, want %q", string(osc), wantMidOSC)
	}

	// Move cursor back to end and press Enter (OSC 133;C): records command & clears suggestion.
	_, _ = emu.WriteString("\x1b[2C\x1b]133;C\x1b\\\r\noutput\r\n")
	osc, changed = eng.Evaluate(emu, modes, pty)
	if !changed || string(osc) != "\x1b]7771;c\x1b\\" {
		t.Fatalf("expected clear on 133;C, got changed=%v osc=%q", changed, string(osc))
	}
	if suf, ok := eng.history.MatchPrefix("git "); !ok || suf != "s" {
		t.Fatalf("expected submitted 'git s' recorded as newest history, got ok=%v suf=%q", ok, suf)
	}

	// Alt-screen or disabled ECHO must suppress suggestion.
	_, _ = emu.WriteString("\x1b]133;D;0\x1b\\\x1b]133;A\x1b\\$ \x1b]133;B\x1b\\git c")
	pty.echo = false
	if _, changed = eng.Evaluate(emu, modes, pty); changed {
		t.Fatalf("expected no suggestion while ECHO is disabled")
	}
	pty.echo = true
	osc, changed = eng.Evaluate(emu, modes, pty)
	if !changed || !strings.HasPrefix(string(osc), "\x1b]7771;s;") {
		t.Fatalf("expected suggestion once ECHO re-enabled, got changed=%v osc=%q", changed, string(osc))
	}

	modes.set(ansi.ModeMouseNormal, true)
	osc, changed = eng.Evaluate(emu, modes, pty)
	if !changed || string(osc) != "\x1b]7771;c\x1b\\" {
		t.Fatalf("expected suggestion cleared in mouse mode, got %q", string(osc))
	}
	modes.set(ansi.ModeMouseNormal, false)

	// Plugin yield via OSC 133;P;ldq_autosuggest=0 permanently disables suggestions for this session.
	_, _ = emu.WriteString("\x1b]133;P;ldq_autosuggest=0\x1b\\")
	_, _ = emu.WriteString("\r\n\x1b]133;A\x1b\\$ \x1b]133;B\x1b\\git c")
	if _, changed = eng.Evaluate(emu, modes, pty); changed {
		t.Fatalf("expected no suggestion after ldq_autosuggest=0")
	}
}

func TestInlineSuggestSubshellUIDContextAndOSC7772Filter(t *testing.T) {
	home := t.TempDir()
	emu := cvt.NewEmulator(60, 12)
	defer emu.Close()

	pty := &fakeEchoPTY{
		meta: daemonPTYMeta{ShellID: "bash", HomeDir: home, UID: 1000, GID: 1000, SuggestEnabled: true},
		echo: true,
	}
	eng := newInlineSuggestEngine(pty.meta)
	eng.history.Add("user_cmd --alpha")

	emu.RegisterOscHandler(133, func(data []byte) bool {
		eng.HandleOSC133(emu, pty, data)
		return true
	})

	// Bare ESC must never be buffered by FilterInternalOSCs.
	if got := eng.FilterInternalOSCs([]byte{0x1b}); len(got) != 1 || got[0] != 0x1b {
		t.Fatalf("bare ESC must pass through immediately, got %q", string(got))
	}

	// Stream an OSC 7772 root history seed fragmented across tiny chunks mixed with real prompt output.
	rootSeedRaw := "systemctl restart nginx\nexport SECRET_TOKEN=should_skip\njournalctl -u ldq-remote.service -f\n"
	seedB64 := base64.StdEncoding.EncodeToString([]byte(rootSeedRaw))
	stream := "\x1b]7772;seed;bash;0;" + seedB64 + "\x1b\\\x1b]133;P;ldq_uid=0\x1b\\\x1b]133;A\x1b\\root# \x1b]133;B\x1b\\journal"

	var filtered strings.Builder
	for off := 0; off < len(stream); off += 3 {
		end := off + 3
		if end > len(stream) {
			end = len(stream)
		}
		clean := eng.FilterInternalOSCs([]byte(stream[off:end]))
		if len(clean) > 0 {
			filtered.Write(clean)
			_, _ = emu.Write(clean)
		}
	}
	if strings.Contains(filtered.String(), "7772") {
		t.Fatalf("OSC 7772 seed must be stripped before viewers/ring, got %q", filtered.String())
	}

	var modes trackedDECModes
	osc, changed := eng.Evaluate(emu, modes, pty)
	wantRootB64 := base64.StdEncoding.EncodeToString([]byte("ctl -u ldq-remote.service -f"))
	if !changed || !strings.Contains(string(osc), wantRootB64) {
		t.Fatalf("expected root seeded suggestion, got changed=%v osc=%q", changed, string(osc))
	}

	// Sensitive root line must have been filtered out.
	_, _ = emu.WriteString("\r\n\x1b]133;A\x1b\\root# \x1b]133;B\x1b\\export SEC")
	if osc2, _ := eng.Evaluate(emu, modes, pty); strings.Contains(string(osc2), "\x1b]7771;s;") {
		t.Fatalf("sensitive root command must not be suggested, got %q", string(osc2))
	}

	// Submitting a command in uid=0 context must stay in memory and NEVER write to user's disk history.
	_, _ = emu.WriteString("\r\n\x1b]133;A\x1b\\root# \x1b]133;B\x1b\\apt update --root-only\r\n\x1b]133;C\x1b\\")
	diskBytes, _ := os.ReadFile(resolveLdqHistoryPath(home))
	if strings.Contains(string(diskBytes), "apt update --root-only") {
		t.Fatalf("root command must not be persisted to non-root user history file")
	}

	// Returning to uid=1000 restores outer user's history cleanly.
	_, _ = emu.WriteString("\x1b]133;D;0\x1b\\\x1b]133;P;ldq_uid=1000\x1b\\\x1b]133;A\x1b\\$ \x1b]133;B\x1b\\user_")
	osc3, changed3 := eng.Evaluate(emu, modes, pty)
	wantUserB64 := base64.StdEncoding.EncodeToString([]byte("cmd --alpha"))
	if !changed3 || !strings.Contains(string(osc3), wantUserB64) {
		t.Fatalf("expected outer user history restored after uid=1000, got changed=%v osc=%q", changed3, string(osc3))
	}
}
