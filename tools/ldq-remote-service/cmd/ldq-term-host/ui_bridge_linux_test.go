//go:build linux

package main

import (
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

func TestListLocalDaemonSessionsTimesOutOnHungDaemon(t *testing.T) {
	sockDir := termhostproto.DefaultSocketDir()
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", sockDir, err)
	}
	sid := "term-hung-deadline-test"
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

	accepted := make(chan net.Conn, 2)
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			accepted <- c
		}
	}()
	defer func() {
		closeLoop := true
		for closeLoop {
			select {
			case c := <-accepted:
				_ = c.Close()
			default:
				closeLoop = false
			}
		}
	}()

	start := time.Now()
	sessions := listLocalDaemonSessions()
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("listLocalDaemonSessions hung for %v on unresponsive daemon", elapsed)
	}
	for _, s := range sessions {
		if s.SessionID == sid {
			t.Fatalf("did not expect hung daemon %s in returned sessions", sid)
		}
	}

	// Verify sendLocalSessionRequest also respects deadline.
	start = time.Now()
	if _, err := sendLocalSessionRequest(sid, termhostproto.HelloRequest{Action: "info"}, 250*time.Millisecond); err == nil {
		t.Fatalf("expected timeout error from sendLocalSessionRequest")
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("sendLocalSessionRequest ignored deadline: %v", time.Since(start))
	}
}

func TestServeLocalTermUIWaitsForKillBeforeExit(t *testing.T) {
	sockDir := termhostproto.DefaultSocketDir()
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", sockDir, err)
	}
	sid := "term-kill-wait-test"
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

	killSeen := make(chan bool, 1)
	go func() {
		c, aErr := ln.Accept()
		if aErr != nil {
			killSeen <- false
			return
		}
		defer c.Close()
		var req termhostproto.HelloRequest
		if err := termhostproto.ReadJSONFrame(c, termhostproto.MsgHello, &req); err != nil {
			killSeen <- false
			return
		}
		if req.Action == "kill" {
			time.Sleep(80 * time.Millisecond)
			meta := termhostproto.SessionMeta{SessionID: sid, State: "exited"}
			_ = termhostproto.WriteJSONFrame(c, termhostproto.MsgHelloResp, termhostproto.HelloResponse{OK: true, Info: &meta})
			killSeen <- true
			return
		}
		killSeen <- false
	}()

	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveLocalTermUIConn(serverConn, "linux", uiBridgeOpts{theme: "dark"})
	}()

	uc := &uiFrameConn{rw: clientConn}
	// Drain initial uiMsgInit.
	mt, _, err := uc.readFrame()
	if err != nil || mt != uiMsgInit {
		t.Fatalf("expected uiMsgInit, got mt=%d err=%v", mt, err)
	}
	payload, _ := json.Marshal(map[string]any{"localId": 1, "sessionId": sid})
	if err := uc.writeFrame(uiMsgTabKill, payload); err != nil {
		t.Fatalf("write kill frame: %v", err)
	}
	// Immediately close client side (simulating closing the last tab and destroying the viewer window).
	_ = clientConn.Close()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("serveLocalTermUIConn did not exit cleanly")
	}
	select {
	case ok := <-killSeen:
		if !ok {
			t.Fatalf("daemon did not receive kill RPC before serveLocalTermUIConn exited")
		}
	default:
		t.Fatalf("serveLocalTermUIConn exited before waiting for kill RPC completion")
	}
}
