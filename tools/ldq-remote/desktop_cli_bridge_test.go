package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func testDesktopCLIBridgeAddr(t *testing.T, prefix string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`\\.\pipe\%s-%d`, prefix, time.Now().UnixNano())
	}
	// macOS t.TempDir() paths can exceed the 104-byte sockaddr_un.sun_path limit.
	sockDir, err := os.MkdirTemp("/tmp", "ldq-cli-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	return filepath.Join(sockDir, "cli.sock")
}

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

	addr := testDesktopCLIBridgeAddr(t, "ldq-cli-bridge-test")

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

func TestDesktopCLIBridgeMountStatusAndOp(t *testing.T) {
	tmpDir := t.TempDir()
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_CONFIG_HOME", tmpDir)
	}
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-cli-mount-test-pipe`,
		stateDirOverride: tmpDir,
	}
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:            "prof-mnt-1",
		Name:          "Test-NAS",
		HostOS:        "linux",
		TransportMode: TransportP2PFirst,
		TunnelServer:  "relay.example.com:34880",
		TunnelPort:    34880,
		TunnelRoom:    "nas-room",
		TunnelToken:   "secret-tok",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	addr := testDesktopCLIBridgeAddr(t, "ldq-cli-mount-test")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartDesktopCLIBridgeServerAt(ctx, addr, app.handleDesktopCLIBridgeConn)
	if err != nil {
		t.Fatalf("StartDesktopCLIBridgeServerAt: %v", err)
	}
	defer stop()

	// Add auto-mountpoint rule without starting live tunnel.
	addResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "mount_op",
		MountOp: &tunnel.HeadlessMountOpRequest{
			Op:           "add",
			PeerSelector: "1",
			StartNow:     false,
			Rule: &tunnel.MountRule{
				Name:       "data",
				RemotePath: "/srv/data",
				MountPoint: "",
				ReadOnly:   true,
				Enabled:    true,
			},
		},
	})
	if err != nil {
		t.Fatalf("mount_op add: %v", err)
	}
	if len(addResp.MountStatuses) != 1 {
		t.Fatalf("expected 1 mount status, got %+v", addResp.MountStatuses)
	}
	ruleID := addResp.MountStatuses[0].ID
	if runtime.GOOS == "windows" && (!addResp.MountStatuses[0].AutoMountPoint || addResp.MountStatuses[0].MountPoint != "") {
		t.Fatalf("expected windows blank mountpoint to remain AutoMountPoint, got %+v", addResp.MountStatuses[0])
	}

	// Simulate an active runner with live actualMountPoint (auto-selected drive letter Z: on Windows,
	// or normalized default directory on Linux/macOS) to verify stop-by-mountpoint matching.
	stopSelector := "Z:"
	if runtime.GOOS != "windows" {
		stopSelector = addResp.MountStatuses[0].MountPoint
	}
	canceled := make(chan struct{})
	app.clientMu.Lock()
	app.desktopMounts = map[string]*desktopMountRunner{
		ruleID: {
			ruleID:           ruleID,
			profileID:        "prof-mnt-1",
			cancel:           func() { close(canceled) },
			done:             canceled,
			readyCh:          make(chan error, 1),
			profile:          RemoteHostProfile{ID: "prof-mnt-1", Name: "Test-NAS", HostOS: "linux"},
			rule:             tunnel.MountRule{ID: ruleID, Name: "data", RemotePath: "/srv/data", ReadOnly: true, Enabled: true},
			mounted:          true,
			actualMountPoint: stopSelector,
		},
	}
	app.clientMu.Unlock()

	stResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "mount_status",
	})
	if err != nil {
		t.Fatalf("mount_status: %v", err)
	}
	if stResp.MountStatuses[0].MountPoint != stopSelector || (runtime.GOOS == "windows" && !stResp.MountStatuses[0].AutoMountPoint) {
		t.Fatalf("expected live actualMountPoint %s, got %+v", stopSelector, stResp.MountStatuses[0])
	}

	// Stop by live mountpoint/drive letter.
	stopResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "mount_op",
		MountOp: &tunnel.HeadlessMountOpRequest{
			Op:       "stop",
			Selector: stopSelector,
		},
	})
	if err != nil {
		t.Fatalf("mount_op stop %s: %v", stopSelector, err)
	}
	select {
	case <-canceled:
	default:
		t.Fatalf("expected stop Z: to cancel simulated runner")
	}
	if len(stopResp.MountStatuses) != 1 || stopResp.MountStatuses[0].Mounted {
		t.Fatalf("expected rule unmounted after stop, got %+v", stopResp.MountStatuses)
	}

	// Enable / disable / remove.
	enResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "mount_op",
		MountOp: &tunnel.HeadlessMountOpRequest{
			Op:       "enable",
			Selector: ruleID,
			StartNow: false,
		},
	})
	if err != nil || !enResp.MountStatuses[0].AutoStart {
		t.Fatalf("expected AutoStart enabled, err=%v resp=%+v", err, enResp.MountStatuses)
	}
	disResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "mount_op",
		MountOp: &tunnel.HeadlessMountOpRequest{
			Op:       "disable",
			Selector: "1",
		},
	})
	if err != nil || disResp.MountStatuses[0].Enabled || disResp.MountStatuses[0].AutoStart {
		t.Fatalf("expected rule disabled, err=%v resp=%+v", err, disResp.MountStatuses)
	}
	rmResp, err := tunnel.CallDesktopCLIBridgeAt(ctx, addr, tunnel.DesktopCLIBridgeRequest{
		Action: "mount_op",
		MountOp: &tunnel.HeadlessMountOpRequest{
			Op:       "remove",
			Selector: "Test-NAS",
		},
	})
	if err != nil || len(rmResp.MountStatuses) != 0 {
		t.Fatalf("expected rule removed, err=%v resp=%+v", err, rmResp.MountStatuses)
	}
}
