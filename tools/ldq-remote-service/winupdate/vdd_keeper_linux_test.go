//go:build linux

package winupdate

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVddKeeperLinuxSocketPath(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/tmp/ldq-rt-test")
	got := VddKeeperSocketPath()
	want := filepath.Join("/tmp/ldq-rt-test", "ldq-remote", "ldq-vdd-keeper.sock")
	if got != want {
		t.Fatalf("VddKeeperSocketPath() = %q, want %q", got, want)
	}
}

func TestVddKeeperLinuxCommands(t *testing.T) {
	tmp := t.TempDir()
	sockDir := filepath.Join(tmp, "ldq-remote")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", tmp)

	ln, err := net.Listen("unix", VddKeeperSocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var cmds []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 4; i++ {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			cmd := strings.TrimSpace(line)
			cmds = append(cmds, cmd)
			switch {
			case cmd == "PING" || cmd == "STATUS":
				_, _ = c.Write([]byte("OK ver=1 pid=123 sid=1000 active=1 index=0 owner=0\n"))
			case strings.HasPrefix(cmd, "HOLD ms="):
				_, _ = c.Write([]byte("OK hold_ms=20000\n"))
			case cmd == "SHUTDOWN":
				_, _ = c.Write([]byte("OK\n"))
			default:
				_, _ = c.Write([]byte("ERR\n"))
			}
			_ = c.Close()
		}
	}()

	if !IsVddKeeperPipeListening(0) {
		t.Fatalf("expected IsVddKeeperPipeListening() == true")
	}
	if !IsVddKeeperHoldingDisplay() {
		t.Fatalf("expected IsVddKeeperHoldingDisplay() == true")
	}
	if !HoldVddKeeperForUpdate(20000) {
		t.Fatalf("expected HoldVddKeeperForUpdate(20000) == true")
	}
	ShutdownVddKeeper()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for mock keeper server")
	}
	if len(cmds) != 4 || cmds[0] != "PING" || cmds[1] != "STATUS" || cmds[2] != "HOLD ms=20000" || cmds[3] != "SHUTDOWN" {
		t.Fatalf("unexpected commands: %v", cmds)
	}
}
