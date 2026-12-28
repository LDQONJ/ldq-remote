package main

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestDesktopCLIBridgeForwardStatusAndOp(t *testing.T) {
	tmpDir := t.TempDir()
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_CONFIG_HOME", tmpDir)
	}
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-cli-bridge-test-pipe`,
		stateDirOverride: tmpDir,
	}
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:            "prof-fwd-1",
		Name:          "Test-Mac",
		HostOS:        "darwin",
		TransportMode: TransportP2PFirst,
		TunnelServer:  "relay.example.com:34880",
		TunnelPort:    34880,
		TunnelRoom:    "mac-room",
		TunnelToken:   "secret-tok",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	var addr string
	if runtime.GOOS == "windows" {
		addr = fmt.Sprintf(`\\.\pipe\ldq-cli-bridge-test-%d`, time.Now().UnixNano())
	} else {
		addr = filepath.Join(tmpDir, "cli-bridge.sock")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartDesktopCLIBridgeServerAt(ctx, addr, app.handleDesktopCLIBridgeConn)
	if err != nil {
		t.Fatalf("StartDesktopCLIBridgeServerAt: %v", err)
	}
	defer stop()

	// Add rule via CLI bridge.
	addResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "forward_op",
		ForwardOp: &tunnel.HeadlessForwardOpRequest{
			Op:           "add",
			PeerSelector: "1",
			Rule: &tunnel.PortForwardRule{
				Name:       "web",
				Direction:  tunnel.PortForwardForward,
				LocalPort:  18080,
				RemoteHost: "127.0.0.1",
				RemotePort: 80,
				Enabled:    true,
			},
		},
	})
	if err != nil {
		t.Fatalf("forward_op add: %v", err)
	}
	if len(addResp.ForwardStatuses) != 1 || len(addResp.ForwardStatuses[0].Rules) != 1 {
		t.Fatalf("unexpected statuses after add: %+v", addResp.ForwardStatuses)
	}
	ruleID := addResp.ForwardStatuses[0].Rules[0].ID

	// Query forward_status.
	stResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "forward_status",
	})
	if err != nil {
		t.Fatalf("forward_status: %v", err)
	}
	if len(stResp.ForwardStatuses) != 1 || stResp.ForwardStatuses[0].PeerID != "prof-fwd-1" {
		t.Fatalf("unexpected forward_status: %+v", stResp.ForwardStatuses)
	}

	// Disable and re-enable by rule ID.
	disResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "forward_op",
		ForwardOp: &tunnel.HeadlessForwardOpRequest{
			Op:           "disable",
			PeerSelector: "Test-Mac",
			RuleSelector: ruleID,
		},
	})
	if err != nil || disResp.ForwardStatuses[0].Rules[0].Enabled {
		t.Fatalf("expected rule disabled, err=%v resp=%+v", err, disResp.ForwardStatuses)
	}
	enResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "forward_op",
		ForwardOp: &tunnel.HeadlessForwardOpRequest{
			Op:           "enable",
			PeerSelector: "Test-Mac",
			RuleSelector: "1",
		},
	})
	if err != nil || !enResp.ForwardStatuses[0].Rules[0].Enabled {
		t.Fatalf("expected rule enabled, err=%v resp=%+v", err, enResp.ForwardStatuses)
	}

	// Remove rule by index.
	rmResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "forward_op",
		ForwardOp: &tunnel.HeadlessForwardOpRequest{
			Op:           "remove",
			PeerSelector: "prof-fwd-1",
			RuleSelector: "1",
		},
	})
	if err != nil {
		t.Fatalf("forward_op remove: %v", err)
	}
	if len(rmResp.ForwardStatuses) != 0 {
		t.Fatalf("expected empty statuses after removing last rule, got %+v", rmResp.ForwardStatuses)
	}
}
