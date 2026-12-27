package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestStandalonePortForwardPersistsAcrossRestartAndClearsOnlyOnExplicitStopOrDelete(t *testing.T) {
	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "pf-persist-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				buf := make([]byte, 256)
				for {
					n, rErr := nc.Read(buf)
					if n > 0 {
						_, _ = nc.Write([]byte("echo:" + string(buf[:n])))
					}
					if rErr != nil {
						return
					}
				}
			}(c)
		}
	}()
	echoPort := echoLn.Addr().(*net.TCPAddr).Port

	reserveLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	localFwdPort := reserveLn.Addr().(*net.TCPAddr).Port
	_ = reserveLn.Close()

	clientDir := t.TempDir()
	hostDir := t.TempDir()
	clientID, err := tunnel.LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "pf-persist-desktop")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "pf-persist-room",
		Token:       "pf-persist-room-tok",
		ServerToken: "pf-persist-srv-tok",
		TargetAddr:  echoLn.Addr().String(),
		BindIP:      "127.0.0.1",
		StateDir:    hostDir,
		HostOS:      "linux",
		AllowClients: []string{
			clientID.Fingerprint,
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	time.Sleep(200 * time.Millisecond)

	srvHost, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	prof := RemoteHostProfile{
		ID:                       "pf-dev-1",
		Name:                     "PersistHost",
		HostOS:                   "linux",
		SessionProtocol:          SessionProtocolDirectStream,
		TransportMode:            TransportRelayOnly,
		TunnelServer:             srvHost,
		TunnelPort:               srvPort,
		TunnelRoom:               "pf-persist-room",
		TunnelToken:              "pf-persist-room-tok",
		TunnelServerToken:        "pf-persist-srv-tok",
		PeerCertFingerprint:      host.Fingerprint(),
		RequireAuthBeforeConnect: true,
		PortForwards: []tunnel.PortForwardRule{
			{
				ID:         "r-echo",
				Name:       "echo",
				Direction:  tunnel.PortForwardForward,
				Enabled:    true,
				LocalPort:  localFwdPort,
				RemoteHost: "127.0.0.1",
				RemotePort: echoPort,
			},
		},
	}

	assertEcho := func(payload string) {
		t.Helper()
		var lastErr error
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			c, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localFwdPort), 500*time.Millisecond)
			if dErr != nil {
				lastErr = dErr
				time.Sleep(100 * time.Millisecond)
				continue
			}
			_ = c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
			_, wErr := c.Write([]byte(payload))
			buf := make([]byte, 128)
			n, rErr := c.Read(buf)
			_ = c.Close()
			if wErr == nil && rErr == nil && string(buf[:n]) == "echo:"+payload {
				return
			}
			lastErr = fmt.Errorf("got=%q wErr=%v rErr=%v", string(buf[:n]), wErr, rErr)
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("forward echo %q failed: %v", payload, lastErr)
	}

	app1 := &App{
		pipeName:         `\\.\pipe\nonexistent-pf-persist-test-1`,
		stateDirOverride: clientDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			cfg.BindIP = "127.0.0.1"
			cfg.DisableOverlayDiscovery = true
			return tunnel.StartClient(dCtx, cfg)
		},
	}
	defer app1.CloseAllSharedTunnels()
	if _, err := app1.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	// Start with auto-restore bypass not needed since we call internal start after simulating user auth;
	// verify persisted ID list directly via startStandalonePortForwardInternal(false) when RequireAuth=false first,
	// then re-enable RequireAuth=true to prove auto-restore does not prompt on restart.
	profNoAuth := prof
	profNoAuth.RequireAuthBeforeConnect = false
	if _, err := app1.SaveRemoteProfile(profNoAuth); err != nil {
		t.Fatalf("SaveRemoteProfile no-auth: %v", err)
	}
	if _, err := app1.StartStandalonePortForward(prof.ID); err != nil {
		t.Fatalf("StartStandalonePortForward: %v", err)
	}
	if ids := app1.loadPersistedStandalonePortForwardIDs(); len(ids) != 1 || ids[0] != prof.ID {
		t.Fatalf("expected persisted IDs [%s], got %v", prof.ID, ids)
	}
	assertEcho("before-restart")

	if _, err := app1.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile re-enable auth: %v", err)
	}

	// Simulate app exit / update / reboot: shutdown MUST preserve persisted IDs.
	app1.shutdownStandalonePortForwards()
	app1.CloseAllSharedTunnels()
	if ids := app1.loadPersistedStandalonePortForwardIDs(); len(ids) != 1 || ids[0] != prof.ID {
		t.Fatalf("expected persisted IDs preserved after shutdown, got %v", ids)
	}

	// Simulate fresh restart with a transient dial error on first attempt, then recovery.
	var attempts atomic.Int32
	app2 := &App{
		pipeName:         `\\.\pipe\nonexistent-pf-persist-test-2`,
		stateDirOverride: clientDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			if attempts.Add(1) == 1 {
				return nil, errors.New("network unavailable at boot")
			}
			cfg.BindIP = "127.0.0.1"
			cfg.DisableOverlayDiscovery = true
			return tunnel.StartClient(dCtx, cfg)
		},
	}
	defer app2.CloseAllSharedTunnels()
	app2.RestoreStandalonePortForwards()
	if ids := app2.loadPersistedStandalonePortForwardIDs(); len(ids) != 1 || ids[0] != prof.ID {
		t.Fatalf("expected persisted ID kept across transient restore failure, got %v", ids)
	}
	assertEcho("after-restart-recovery")

	// Explicit StopStandalonePortForward removes the persisted ID.
	if _, err := app2.StopStandalonePortForward(prof.ID); err != nil {
		t.Fatalf("StopStandalonePortForward: %v", err)
	}
	if ids := app2.loadPersistedStandalonePortForwardIDs(); len(ids) != 0 {
		t.Fatalf("expected persisted IDs empty after explicit stop, got %v", ids)
	}

	// Restarting after explicit stop must NOT restore it.
	app2.CloseAllSharedTunnels()
	app3 := &App{
		pipeName:         `\\.\pipe\nonexistent-pf-persist-test-3`,
		stateDirOverride: clientDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			cfg.BindIP = "127.0.0.1"
			cfg.DisableOverlayDiscovery = true
			return tunnel.StartClient(dCtx, cfg)
		},
	}
	defer app3.CloseAllSharedTunnels()
	app3.RestoreStandalonePortForwards()
	snap, err := app3.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot: %v", err)
	}
	if len(snap.StandalonePortForwards) != 0 {
		t.Fatalf("expected no restored standalone port forwards after explicit stop, got %d", len(snap.StandalonePortForwards))
	}

	// Deleting a profile also cleans its persisted ID.
	app3.addPersistedStandalonePortForwardID(prof.ID)
	if _, err := app3.DeleteRemoteProfile(prof.ID); err != nil {
		t.Fatalf("DeleteRemoteProfile: %v", err)
	}
	if ids := app3.loadPersistedStandalonePortForwardIDs(); len(ids) != 0 {
		t.Fatalf("expected persisted IDs cleaned on DeleteRemoteProfile, got %v", ids)
	}

	// StopAllStandalonePortForwards clears all persisted IDs.
	app3.addPersistedStandalonePortForwardID("ghost-a")
	app3.addPersistedStandalonePortForwardID("ghost-b")
	if _, err := app3.StopAllStandalonePortForwards(); err != nil {
		t.Fatalf("StopAllStandalonePortForwards: %v", err)
	}
	if ids := app3.loadPersistedStandalonePortForwardIDs(); len(ids) != 0 {
		t.Fatalf("expected persisted IDs cleared on StopAllStandalonePortForwards, got %v", ids)
	}
}
