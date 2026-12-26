//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartConPTYChildHandlesCtrlCEvenAfterIgnoreFlag(t *testing.T) {
	// Simulate the inherited SetConsoleCtrlHandler(NULL, TRUE) state that Windows sets when
	// a parent spawns a daemon with CREATE_NEW_PROCESS_GROUP.
	_, _, _ = procSetConsoleCtrlHandler.Call(0, 1)
	defer procSetConsoleCtrlHandler.Call(0, 0)

	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	pingExe := filepath.Join(sysRoot, "System32", "PING.EXE")
	if _, err := os.Stat(pingExe); err != nil {
		t.Skipf("PING.EXE not available: %v", err)
	}

	proc, err := startConPTY(
		shellOption{ID: "ping", Label: "ping", Path: pingExe},
		[]string{"-t", "127.0.0.1"},
		"",
		"test-ctrlc-session",
		80,
		24,
	)
	if err != nil {
		t.Fatalf("startConPTY: %v", err)
	}
	defer proc.Close()

	go func() {
		buf := make([]byte, 4096)
		for {
			if _, rErr := proc.Read(buf); rErr != nil {
				return
			}
		}
	}()

	time.Sleep(1200 * time.Millisecond)
	if _, err := proc.Write([]byte{0x03}); err != nil {
		t.Fatalf("Write Ctrl+C: %v", err)
	}

	done := make(chan int, 1)
	go func() {
		done <- proc.Wait()
	}()

	select {
	case <-done:
		// ping.exe exited cleanly upon receiving CTRL_C_EVENT.
	case <-time.After(3 * time.Second):
		proc.Kill()
		t.Fatalf("expected ping.exe inside ConPTY to be interrupted by Ctrl+C (0x03)")
	}
}
