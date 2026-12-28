package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestDesktopMountPersistRestoreAndManualStop(t *testing.T) {
	tmpDir := t.TempDir()
	newTestApp := func(mountFn func(context.Context, tunnel.ForegroundMountOptions) error) *App {
		return &App{
			pipeName:                   `\\.\pipe\nonexistent-disk-mount-persist-test`,
			stateDirOverride:           tmpDir,
			desktopMountRunnerFn:       mountFn,
			desktopMountRetryBaseDelay: 15 * time.Millisecond,
		}
	}

	var calls1 atomic.Int32
	app1 := newTestApp(func(ctx context.Context, opts tunnel.ForegroundMountOptions) error {
		calls1.Add(1)
		if opts.OnReady != nil {
			opts.OnReady(tunnel.ForegroundMountReadyInfo{
				PeerName:   opts.Peer.Name,
				MountPoint: "Z:",
				RemoteOS:   "linux",
				RemoteRoot: "/",
			})
		}
		<-ctx.Done()
		if opts.OnUnmounted != nil {
			opts.OnUnmounted(false)
		}
		return nil
	})
	if _, err := app1.SaveRemoteProfile(RemoteHostProfile{
		ID:            "prof-dm-1",
		Name:          "Test-SG2",
		HostOS:        "linux",
		TransportMode: TransportP2PFirst,
		TunnelServer:  "relay.example.com:34880",
		TunnelPort:    34880,
		TunnelRoom:    "sg2-room",
		TunnelToken:   "secret-tok",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	// Manual mount persists active ref even when AutoStart wasn't manually checked.
	if _, err := app1.StartDesktopMountsForProfile("prof-dm-1"); err != nil {
		t.Fatalf("StartDesktopMountsForProfile: %v", err)
	}
	refs := app1.loadPersistedDesktopMountRefs()
	if len(refs) != 1 || refs[0].ProfileID != "prof-dm-1" {
		t.Fatalf("expected 1 persisted mount ref, got %+v", refs)
	}
	ruleID := refs[0].RuleID

	// Simulated app exit/update/reboot MUST preserve active_disk_mounts.json.
	app1.shutdownDesktopMounts()
	if got := app1.loadPersistedDesktopMountRefs(); len(got) != 1 {
		t.Fatalf("shutdownDesktopMounts must preserve persisted refs, got %+v", got)
	}

	// On relaunch, RestoreDesktopMounts retries transient failures, exposes Connecting immediately, and mounts automatically.
	var calls2 atomic.Int32
	restoredCh := make(chan struct{}, 1)
	firstCallStarted := make(chan struct{}, 1)
	app2 := newTestApp(func(ctx context.Context, opts tunnel.ForegroundMountOptions) error {
		if calls2.Add(1) == 1 {
			select {
			case firstCallStarted <- struct{}{}:
			default:
			}
			time.Sleep(30 * time.Millisecond)
			return errors.New("network temporarily unavailable")
		}
		if opts.OnReady != nil {
			opts.OnReady(tunnel.ForegroundMountReadyInfo{
				PeerName:   opts.Peer.Name,
				MountPoint: "Z:",
				RemoteOS:   "linux",
				RemoteRoot: "/",
			})
		}
		select {
		case restoredCh <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil
	})
	app2.RestoreDesktopMounts()
	select {
	case <-firstCallStarted:
	case <-time.After(time.Second):
		t.Fatalf("expected RestoreDesktopMounts to invoke mount runner")
	}
	if sts := app2.buildDesktopMountStatuses(); len(sts) != 1 || !sts[0].Connecting {
		t.Fatalf("expected initial Connecting=true status card before OnReady, got %+v", sts)
	}
	select {
	case <-restoredCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected RestoreDesktopMounts to retry and succeed, calls=%d", calls2.Load())
	}
	if calls2.Load() < 2 {
		t.Fatalf("expected at least 2 calls (1 transient failure + 1 retry), got %d", calls2.Load())
	}

	// Manual single unmount clears persisted ref so next restart will NOT auto-mount.
	if _, err := app2.StopDesktopMountRule("prof-dm-1", ruleID); err != nil {
		t.Fatalf("StopDesktopMountRule: %v", err)
	}
	if got := app2.loadPersistedDesktopMountRefs(); len(got) != 0 {
		t.Fatalf("expected persisted refs cleared after manual unmount, got %+v", got)
	}
	var calls3 atomic.Int32
	app3 := newTestApp(func(ctx context.Context, opts tunnel.ForegroundMountOptions) error {
		calls3.Add(1)
		return nil
	})
	app3.RestoreDesktopMounts()
	time.Sleep(80 * time.Millisecond)
	if calls3.Load() != 0 {
		t.Fatalf("expected no auto-restore after manual unmount, got %d calls", calls3.Load())
	}

	// StopAllDesktopMounts also clears explicit AutoStart=true rules and persisted refs.
	if _, err := app3.SaveProfileMountRules("prof-dm-1", []tunnel.MountRule{
		{ID: ruleID, MountPoint: "Z:", AutoStart: true, Enabled: true},
	}); err != nil {
		t.Fatalf("SaveProfileMountRules: %v", err)
	}
	app3.addPersistedDesktopMountRef("prof-dm-1", ruleID)
	if _, err := app3.StopAllDesktopMounts(); err != nil {
		t.Fatalf("StopAllDesktopMounts: %v", err)
	}
	if got := app3.loadPersistedDesktopMountRefs(); len(got) != 0 {
		t.Fatalf("expected persisted refs cleared after StopAllDesktopMounts, got %+v", got)
	}
	byPeer, err := tunnel.LoadDesktopMounts(tmpDir)
	if err != nil || len(byPeer["prof-dm-1"]) != 1 || byPeer["prof-dm-1"][0].AutoStart {
		t.Fatalf("expected AutoStart cleared after StopAllDesktopMounts, got %+v err=%v", byPeer, err)
	}
}
