//go:build linux

package tunnel

import (
	"net"
	"os"
	"testing"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

func TestTermHostRPCTimesOutOnHungDaemon(t *testing.T) {
	sockDir := termhostproto.DefaultSocketDir()
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", sockDir, err)
	}
	sid := "term-svc-hung-test"
	sockPath := termhostproto.SocketPathForSession(sockDir, sid)
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}()

	conns := make(chan net.Conn, 4)
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			conns <- c
		}
	}()
	defer func() {
		for {
			select {
			case c := <-conns:
				_ = c.Close()
			default:
				return
			}
		}
	}()

	start := time.Now()
	if _, err := callTermHostRPC(sid, termhostproto.HelloRequest{Action: "info"}, 250*time.Millisecond); err == nil {
		t.Fatalf("expected timeout error from callTermHostRPC")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("callTermHostRPC ignored deadline: %v", elapsed)
	}

	start = time.Now()
	if _, _, err := attachExternalTermHostSized(sid, 80, 24); err == nil {
		t.Fatalf("expected timeout error from attachExternalTermHostSized")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("attachExternalTermHostSized ignored handshake deadline: %v", elapsed)
	}
}
