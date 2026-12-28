package tunnel

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func testCLIBridgeAddr(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return `\\.\pipe\ldq-cli-test-` + newLoopTraceID("p")
	}
	// macOS t.TempDir() paths can exceed the 104-byte sockaddr_un.sun_path limit.
	sockDir, err := os.MkdirTemp("/tmp", "ldq-cli-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	return filepath.Join(sockDir, "cli.sock")
}

func TestDesktopCLIBridgeRoundTripAndStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	addr := testCLIBridgeAddr(t)
	stop, err := StartDesktopCLIBridgeServerAt(ctx, addr, func(req DesktopCLIBridgeRequest, conn io.ReadWriteCloser) {
		switch req.Action {
		case "ping":
			_ = WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
				OK:       true,
				StateDir: "/tmp/demo",
				Tunnels: map[string]DesktopCLITunnelSummary{
					"p1": {Connected: true, ModeLabel: "P2P v6", ActiveRoute: "p2p-v6", RttMs: 42},
				},
			})
		case "term_open":
			_ = WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
				OK: true,
				TermResp: &TerminalOpenResponse{
					OK:      true,
					Session: &TerminalSessionInfo{SessionID: "term-1"},
				},
			})
			msgType, payload, rErr := ReadDesktopCLIFrame(conn)
			if rErr != nil {
				return
			}
			if msgType == DesktopCLIFrameInput {
				_ = WriteDesktopCLIFrame(conn, DesktopCLIFrameData, append([]byte("echo:"), payload...))
			}
			_ = WriteDesktopCLIFrame(conn, DesktopCLIFrameExit, []byte{0, 0, 0, 0})
		}
	})
	if err != nil {
		t.Fatalf("StartDesktopCLIBridgeServerAt: %v", err)
	}
	defer stop()

	pingCtx, pCancel := context.WithTimeout(ctx, 2*time.Second)
	pingResp, ok := PingDesktopCLIBridgeAt(pingCtx, addr)
	pCancel()
	if !ok || pingResp.Tunnels["p1"].ActiveRoute != "p2p-v6" {
		t.Fatalf("unexpected ping response: ok=%v resp=%+v", ok, pingResp)
	}

	conn, err := DialDesktopCLIBridgeAt(ctx, addr)
	if err != nil {
		t.Fatalf("DialDesktopCLIBridgeAt: %v", err)
	}
	defer conn.Close()
	if err := WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeRequest{Action: "term_open", ProfileID: "p1"}); err != nil {
		t.Fatalf("write term_open: %v", err)
	}
	var openResp DesktopCLIBridgeResponse
	if err := ReadDesktopCLIJSON(conn, &openResp); err != nil || !openResp.OK {
		t.Fatalf("read term_open resp: err=%v resp=%+v", err, openResp)
	}
	if err := WriteDesktopCLIFrame(conn, DesktopCLIFrameInput, []byte("hello")); err != nil {
		t.Fatalf("write input frame: %v", err)
	}
	mt, payload, err := ReadDesktopCLIFrame(conn)
	if err != nil || mt != DesktopCLIFrameData || !bytes.Equal(payload, []byte("echo:hello")) {
		t.Fatalf("unexpected echoed frame: type=%d payload=%q err=%v", mt, string(payload), err)
	}
	mt2, _, err := ReadDesktopCLIFrame(conn)
	if err != nil || mt2 != DesktopCLIFrameExit {
		t.Fatalf("expected exit frame, got type=%d err=%v", mt2, err)
	}
}
