//go:build windows

package main

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"charm.land/cvt"
)

func decodePSUTF16LE(t *testing.T, b64 string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) == 0 || len(raw)%2 != 0 {
		t.Fatalf("invalid UTF-16LE EncodedCommand: err=%v len=%d", err, len(raw))
	}
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	return string(utf16.Decode(u16))
}

func TestPrepareWindowsShellIntegration(t *testing.T) {
	// pwsh (PowerShell 7+) uses standby mode: itself stays 100% native while nested powershell/cmd get bridged.
	args, env, enabled, standby := prepareWindowsShellIntegration("pwsh", []string{"-NoLogo"}, map[string]string{})
	if !enabled || !standby || len(args) != 4 || args[0] != "-NoLogo" || args[1] != "-NoExit" || args[2] != "-EncodedCommand" || env["PROMPT"] != "" {
		t.Fatalf("pwsh should enable standby bridge: enabled=%v standby=%v args=%v env=%v", enabled, standby, args, env)
	}
	pwshDecoded := decodePSUTF16LE(t, args[3])
	if !strings.Contains(pwshDecoded, "function global:powershell") ||
		!strings.Contains(pwshDecoded, "function global:cmd") ||
		!strings.Contains(pwshDecoded, "ldq_autosuggest=1") ||
		!strings.Contains(pwshDecoded, "ldq_autosuggest=0") {
		t.Fatalf("pwsh bridge script missing expected wrappers: %q", pwshDecoded)
	}

	// cmd.exe gets OSC 133;A/B in PROMPT.
	args, env, enabled, standby = prepareWindowsShellIntegration("cmd", nil, map[string]string{})
	if !enabled || standby || !strings.Contains(env["PROMPT"], "]133;A") || !strings.Contains(env["PROMPT"], "]133;B") {
		t.Fatalf("cmd should inject PROMPT OSC 133: enabled=%v standby=%v env=%v", enabled, standby, env)
	}

	// Windows PowerShell 5.1 gets -NoExit -EncodedCommand with active integration.
	args, _, enabled, standby = prepareWindowsShellIntegration("powershell", []string{"-NoLogo"}, map[string]string{})
	if !enabled || standby || len(args) != 4 || args[0] != "-NoLogo" || args[1] != "-NoExit" || args[2] != "-EncodedCommand" {
		t.Fatalf("unexpected powershell args: enabled=%v standby=%v args=%v", enabled, standby, args)
	}
	decoded := decodePSUTF16LE(t, args[3])
	if !strings.Contains(decoded, "PredictionSource") ||
		!strings.Contains(decoded, "ldq_autosuggest=0") ||
		!strings.Contains(decoded, "PSConsoleHostReadLine") ||
		!strings.Contains(decoded, "]133;B") ||
		!strings.Contains(decoded, "]133;C") {
		t.Fatalf("decoded PowerShell 5.1 script missing expected hooks: %q", decoded)
	}

	// Explicit -Command invocations must not be hijacked.
	_, _, enabled, standby = prepareWindowsShellIntegration("powershell", []string{"-NoLogo", "-Command", "Get-Date"}, map[string]string{})
	if enabled || standby {
		t.Fatalf("explicit -Command invocation should not inject interactive integration")
	}
}

func TestWinConPTYPwshNestedPowerShellInlineSuggest(t *testing.T) {
	sh, args, err := resolveShell("pwsh")
	if err != nil {
		t.Skipf("pwsh not installed: %v", err)
	}
	proc, err := startConPTY(sh, args, "", "test-pwsh-nested-ps51", 100, 24)
	if err != nil {
		t.Fatalf("startConPTY(pwsh): %v", err)
	}
	defer func() {
		proc.Kill()
		proc.Close()
	}()
	if !proc.suggestEnabled || !proc.suggestStandby {
		t.Fatalf("expected pwsh standby suggest mode, got enabled=%v standby=%v", proc.suggestEnabled, proc.suggestStandby)
	}

	outCh := make(chan []byte, 128)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rErr := proc.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				outCh <- cp
			}
			if rErr != nil {
				close(outCh)
				return
			}
		}
	}()

	emu := cvt.NewEmulator(100, 24)
	defer emu.Close()
	go func() {
		sink := make([]byte, 256)
		for {
			if _, rErr := emu.Read(sink); rErr != nil {
				return
			}
		}
	}()

	meta := proc.Meta()
	meta.HomeDir = t.TempDir()
	t.Setenv("APPDATA", meta.HomeDir)
	eng := newInlineSuggestEngine(meta)
	emu.RegisterOscHandler(133, func(data []byte) bool {
		eng.HandleOSC133(emu, proc, data)
		return true
	})

	var modes trackedDECModes
	var seen strings.Builder

	// Wait for outer pwsh prompt ("PS ") and confirm ldq suggestions stay disabled in pwsh.
	dl1 := time.After(8 * time.Second)
	for !strings.Contains(seen.String(), "PS ") {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("pwsh closed early; out=%q", seen.String())
			}
			seen.Write(c)
			_, _ = emu.Write(c)
		case <-dl1:
			t.Fatalf("timed out waiting for pwsh prompt; out=%q", seen.String())
		}
	}
	if !eng.shellDisabled {
		t.Fatalf("expected shellDisabled=true while inside pwsh")
	}

	// Launch nested Windows PowerShell 5.1 inside pwsh!
	_, _ = proc.Write([]byte("powershell\r"))
	dl2 := time.After(8 * time.Second)
	for !(!eng.shellDisabled && eng.inInput) {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("closed waiting for nested powershell; out=%q", seen.String())
			}
			seen.Write(c)
			_, _ = emu.Write(c)
		case <-dl2:
			t.Fatalf("timed out waiting for nested powershell 133;B (shellDisabled=%v inInput=%v); out=%q", eng.shellDisabled, eng.inInput, seen.String())
		}
	}

	// Run a unique command inside nested powershell, then type its prefix and verify OSC 7771 fires!
	_, _ = proc.Write([]byte("Write-Output nested_ps51_ok_88\r"))
	dl3 := time.After(8 * time.Second)
	for !(strings.Contains(seen.String(), "nested_ps51_ok_88\r\n") && strings.Contains(seen.String(), "\x1b]133;D;0") && eng.inInput) {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("closed after nested command")
			}
			seen.Write(c)
			_, _ = emu.Write(c)
		case <-dl3:
			t.Fatalf("timed out after nested command; out=%q", seen.String())
		}
	}

	_, _ = proc.Write([]byte("Write-Output nested_ps51"))
	wantB64 := base64.StdEncoding.EncodeToString([]byte("_ok_88"))
	dl4 := time.After(6 * time.Second)
	gotGhost := false
	for !gotGhost {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("closed typing prefix in nested powershell")
			}
			seen.Write(c)
			_, _ = emu.Write(c)
			if osc, ch := eng.Evaluate(emu, modes, proc); ch && strings.Contains(string(osc), wantB64) {
				gotGhost = true
			}
		case <-dl4:
			t.Fatalf("timed out waiting for nested powershell OSC 7771 (shellDisabled=%v inInput=%v last=%+v); out=%q",
				eng.shellDisabled, eng.inInput, eng.last, seen.String())
		}
	}

	// Exit nested powershell (send Esc alone first so PSReadLine does not parse Esc+e as Alt+e)
	// and confirm pwsh returns to standby (shellDisabled=true) + clears ghost!
	_, _ = proc.Write([]byte{0x1b})
	time.Sleep(150 * time.Millisecond)
	_, _ = proc.Write([]byte("exit\r"))
	dl5 := time.After(6 * time.Second)
	for !eng.shellDisabled {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("closed exiting nested powershell")
			}
			seen.Write(c)
			_, _ = emu.Write(c)
			_, _ = eng.Evaluate(emu, modes, proc)
		case <-dl5:
			t.Fatalf("timed out waiting for pwsh standby restore after exit; out=%q", seen.String())
		}
	}
}
