//go:build linux

package main

import (
	"encoding/base64"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
)

func TestInlineSuggestRealBashOSC133(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("/bin/bash not installed")
	}
	proc, _, _, err := startLinuxPTY(linuxSpawnOpts{
		SessionID: "test-osc133",
		ShellReq:  "bash",
		Cols:      80,
		Rows:      24,
	})
	if err != nil {
		t.Fatalf("startLinuxPTY: %v", err)
	}
	defer func() {
		proc.Kill()
		proc.Close()
	}()
	if !proc.Meta().SuggestEnabled {
		t.Fatalf("expected SuggestEnabled=true for bash")
	}

	outCh := make(chan []byte, 64)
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

	emu := cvt.NewEmulator(80, 24)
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
	eng := newInlineSuggestEngine(meta)
	emu.RegisterOscHandler(133, func(data []byte) bool {
		eng.HandleOSC133(emu, proc, data)
		return true
	})

	var modes trackedDECModes
	var seen strings.Builder
	deadline := time.After(4 * time.Second)
	for !eng.inInput {
		select {
		case chunk, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed early; output=%q", seen.String())
			}
			seen.Write(chunk)
			_, _ = emu.Write(chunk)
		case <-deadline:
			t.Fatalf("timed out waiting for OSC 133;B from bash; output=%q", seen.String())
		}
	}

	// Execute a command and verify OSC 133;C records it into history and OSC 133;D + next 133;B fire.
	_, _ = proc.Write([]byte("echo hello_ldq_133\r"))
	deadline2 := time.After(4 * time.Second)
	for !(strings.Contains(seen.String(), "\x1b]133;C") && strings.Contains(seen.String(), "\x1b]133;D;0") && eng.inInput) {
		select {
		case chunk, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed early after command; output=%q", seen.String())
			}
			seen.Write(chunk)
			_, _ = emu.Write(chunk)
		case <-deadline2:
			t.Fatalf("timed out waiting for OSC 133;C/D/B; inInput=%v output=%q", eng.inInput, seen.String())
		}
	}

	// Now type a prefix under live GNU Readline (where ICANON=0, ECHO=0) and verify OSC 7771 fires!
	_, _ = proc.Write([]byte("echo hel"))
	wantSuffixB64 := base64.StdEncoding.EncodeToString([]byte("lo_ldq_133"))
	deadline3 := time.After(4 * time.Second)
	gotSuggestion := false
	for !gotSuggestion {
		select {
		case chunk, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed early while typing prefix")
			}
			seen.Write(chunk)
			_, _ = emu.Write(chunk)
			if osc, changed := eng.Evaluate(emu, modes, proc); changed && strings.Contains(string(osc), wantSuffixB64) {
				gotSuggestion = true
			}
		case <-deadline3:
			t.Fatalf("timed out waiting for real-bash OSC 7771 suggestion (echoEnabled=%v inInput=%v last=%+v); output=%q",
				proc.EchoEnabled(), eng.inInput, eng.last, seen.String())
		}
	}
}

func TestInlineSuggestRealBashSudoI(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires linux root test harness to spawn non-root user with passwordless sudo -i")
	}
	u, err := user.Lookup("ldq")
	if err != nil {
		t.Skip("user ldq not present")
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	if exec.Command("su", "-s", "/bin/bash", "ldq", "-c", "sudo -n -i true").Run() != nil {
		t.Skip("passwordless sudo -i not available for user ldq")
	}

	proc, _, _, err := startLinuxPTY(linuxSpawnOpts{
		SessionID: "test-sudo-i",
		ShellReq:  "bash",
		Cols:      100,
		Rows:      24,
		TargetUID: uid,
		TargetGID: gid,
		UserName:  "ldq",
	})
	if err != nil {
		t.Fatalf("startLinuxPTY(ldq): %v", err)
	}
	defer func() {
		proc.Kill()
		proc.Close()
	}()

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
	eng := newInlineSuggestEngine(meta)
	emu.RegisterOscHandler(133, func(data []byte) bool {
		eng.HandleOSC133(emu, proc, data)
		return true
	})

	var modes trackedDECModes
	var seen strings.Builder
	feedChunk := func(raw []byte) {
		clean := eng.FilterInternalOSCs(raw)
		if strings.Contains(string(clean), "\x1b]7772;") {
			t.Errorf("unstripped OSC 7772 leaked in output")
		}
		if len(clean) > 0 {
			seen.Write(clean)
			_, _ = emu.Write(clean)
		}
	}

	// Wait for outer ldq prompt.
	dl1 := time.After(4 * time.Second)
	for !eng.inInput {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed waiting for outer prompt")
			}
			feedChunk(c)
		case <-dl1:
			t.Fatalf("timed out waiting for outer prompt; out=%q", seen.String())
		}
	}

	// Run sudo -i and wait for root prompt (activeCtx == "0" && inInput).
	_, _ = proc.Write([]byte("sudo -i\r"))
	dl2 := time.After(6 * time.Second)
	for !(eng.activeCtx == "0" && eng.inInput) {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed waiting for sudo -i root prompt; out=%q", seen.String())
			}
			feedChunk(c)
		case <-dl2:
			t.Fatalf("timed out waiting for sudo -i root prompt (activeCtx=%q inInput=%v); out=%q", eng.activeCtx, eng.inInput, seen.String())
		}
	}

	// Verify /root/.bash_history was seeded into uid=0 in-memory history (if readable on this host).
	if st, sErr := os.Stat("/root/.bash_history"); sErr == nil && st.Size() > 0 {
		h0 := eng.ctxHistories["0"]
		if h0 == nil || len(h0.entries) == 0 {
			t.Fatalf("expected /root/.bash_history to be seeded into ctxHistories[\"0\"] via OSC 7772")
		}
	}

	// Run a unique command as root inside sudo -i, wait for next root prompt, then verify ghost suggestion!
	_, _ = proc.Write([]byte("echo root_sudo_i_verify_99\r"))
	dl3 := time.After(5 * time.Second)
	for !(strings.Contains(seen.String(), "root_sudo_i_verify_99\r\n") && eng.activeCtx == "0" && eng.inInput && strings.Count(seen.String(), "\x1b]133;D;0") >= 1) {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed after root echo")
			}
			feedChunk(c)
		case <-dl3:
			t.Fatalf("timed out after root echo; out=%q", seen.String())
		}
	}

	_, _ = proc.Write([]byte("echo root_sudo_i"))
	wantB64 := base64.StdEncoding.EncodeToString([]byte("_verify_99"))
	dl4 := time.After(4 * time.Second)
	gotRootGhost := false
	for !gotRootGhost {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed while typing root prefix")
			}
			feedChunk(c)
			if osc, changed := eng.Evaluate(emu, modes, proc); changed && strings.Contains(string(osc), wantB64) {
				gotRootGhost = true
			}
		case <-dl4:
			t.Fatalf("timed out waiting for sudo -i ghost suggestion (activeCtx=%q inInput=%v last=%+v); out=%q",
				eng.activeCtx, eng.inInput, eng.last, seen.String())
		}
	}

	// Exit sudo -i (Ctrl+U clears current line cleanly without SIGINT race) and verify outer ldq uid restores!
	_, _ = proc.Write([]byte("\x15exit\r"))
	dl5 := time.After(4 * time.Second)
	for !(eng.activeCtx == "" && eng.inInput) {
		select {
		case c, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed after sudo -i exit")
			}
			feedChunk(c)
		case <-dl5:
			t.Fatalf("timed out waiting for outer uid restore (activeCtx=%q inInput=%v); out=%q", eng.activeCtx, eng.inInput, seen.String())
		}
	}
}
