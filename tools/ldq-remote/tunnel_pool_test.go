package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestSharedTunnelReuseAcrossDesktopFilePortForwardAndDisconnectStandby(t *testing.T) {
	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "shared-pool-srv-tok",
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
				buf := make([]byte, 512)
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
	clientID, err := tunnel.LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "shared-pool-desktop")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "shared-pool-room",
		Token:       "shared-pool-room-tok",
		ServerToken: "shared-pool-srv-tok",
		TargetAddr:  echoLn.Addr().String(),
		BindIP:      "127.0.0.1",
		StateDir:    hostDir,
		HostOS:      "windows",
		AllowClients: []string{
			clientID.Fingerprint,
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	hostClosed := false
	defer func() {
		if !hostClosed {
			_ = host.Close()
		}
	}()
	go func() { _ = host.Run(ctx) }()
	time.Sleep(200 * time.Millisecond)

	var dialCount atomic.Int32
	var viewerCtrlConnMu sync.Mutex
	var viewerCtrlConns []net.Conn
	defer func() {
		viewerCtrlConnMu.Lock()
		for _, c := range viewerCtrlConns {
			_ = c.Close()
		}
		viewerCtrlConnMu.Unlock()
	}()

	srvHost, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	app := &App{
		pipeName:         `\\.\pipe\nonexistent-shared-pool-test`,
		stateDirOverride: clientDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			dialCount.Add(1)
			cfg.BindIP = "127.0.0.1"
			cfg.DisableOverlayDiscovery = true
			return tunnel.StartClient(dCtx, cfg)
		},
		clientLaunchRdp: func(p RemoteHostProfile, targetHost string, targetPort int) (rdpLaunchResult, error) {
			return rdpLaunchResult{UsingBuiltIn: true}, nil
		},
	}
	defer app.CloseAllSharedTunnels()

	prof := RemoteHostProfile{
		ID:                  "dev-shared-1",
		Name:                "SharedHost",
		TransportMode:       TransportP2PFirst,
		SessionProtocol:     SessionProtocolRDP,
		TunnelServer:        srvHost,
		TunnelPort:          srvPort,
		TunnelRoom:          "shared-pool-room",
		TunnelToken:         "shared-pool-room-tok",
		TunnelServerToken:   "shared-pool-srv-tok",
		PeerCertFingerprint: host.Fingerprint(),
		AutoSwitchRelay:     true,
		AggressivePunch:     true,
		PortForwards: []tunnel.PortForwardRule{
			{
				ID:         "pf-1",
				Direction:  tunnel.PortForwardForward,
				LocalPort:  localFwdPort,
				RemoteHost: "127.0.0.1",
				RemotePort: echoPort,
				Enabled:    true,
			},
		},
	}
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	assertForwardEcho := func(payload string) {
		t.Helper()
		c, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localFwdPort), 2*time.Second)
		if dErr != nil {
			t.Fatalf("dial forward %d: %v", localFwdPort, dErr)
		}
		defer c.Close()
		if _, wErr := c.Write([]byte(payload)); wErr != nil {
			t.Fatalf("write forward: %v", wErr)
		}
		buf := make([]byte, 64)
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, rErr := c.Read(buf)
		if rErr != nil || string(buf[:n]) != "echo:"+payload {
			t.Fatalf("forward echo mismatch: got %q err=%v", string(buf[:n]), rErr)
		}
	}

	// 1. Start standalone port forward -> dials 1st and ONLY tunnel.
	if _, err := app.StartStandalonePortForward(prof.ID); err != nil {
		t.Fatalf("StartStandalonePortForward: %v", err)
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected dialCount=1 after StartStandalonePortForward, got %d", got)
	}
	assertForwardEcho("pf-only")

	// 2. Connect remote desktop -> MUST reuse the exact same shared tunnel (dialCount stays 1!).
	rcSnap, err := app.ConnectRemoteHost(prof.ID)
	if err != nil {
		t.Fatalf("ConnectRemoteHost: %v", err)
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected dialCount STILL 1 when ConnectRemoteHost reuses shared tunnel, got %d", got)
	}
	ctrlConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rcSnap.Session.LocalPort), 2*time.Second)
	if err != nil {
		t.Fatalf("dial local RDP port %d: %v", rcSnap.Session.LocalPort, err)
	}
	viewerCtrlConnMu.Lock()
	viewerCtrlConns = append(viewerCtrlConns, ctrlConn)
	viewerCtrlConnMu.Unlock()
	if _, wErr := ctrlConn.Write([]byte("rc-hello")); wErr != nil {
		t.Fatalf("write rc-hello: %v", wErr)
	}
	rcBuf := make([]byte, 64)
	_ = ctrlConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, rErr := ctrlConn.Read(rcBuf); rErr != nil || !strings.Contains(string(rcBuf[:n]), "echo:rc-hello") {
		t.Fatalf("unexpected rc echo: n=%d data=%q err=%v", n, string(rcBuf[:n]), rErr)
	}
	assertForwardEcho("pf-during-rc")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !host.IsRemoteControlled() {
		time.Sleep(25 * time.Millisecond)
	}
	if !host.IsRemoteControlled() {
		t.Fatalf("expected host.IsRemoteControlled() == true during RC")
	}

	// 3. Disconnect remote desktop -> releases host.IsRemoteControlled() while keeping shared tunnel + PF alive!
	if _, err := app.DisconnectRemoteHost(prof.ID); err != nil {
		t.Fatalf("DisconnectRemoteHost: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && host.IsRemoteControlled() {
		time.Sleep(30 * time.Millisecond)
	}
	if host.IsRemoteControlled() {
		t.Fatalf("expected host.IsRemoteControlled() == false after DisconnectRemoteHost")
	}
	assertForwardEcho("pf-after-rc-disconnect")

	// 4. Open standalone file transfer -> MUST reuse the exact same shared tunnel (dialCount STILL 1!).
	peerID, err := app.ConnectRemoteFileTransfer(prof.ID)
	if err != nil {
		t.Fatalf("ConnectRemoteFileTransfer: %v", err)
	}
	if peerID != "file:"+prof.ID {
		t.Fatalf("unexpected file peerID: %q", peerID)
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected dialCount STILL 1 after ConnectRemoteFileTransfer, got %d", got)
	}

	// 5. Stop standalone PF + standalone File -> 0 holders left -> tunnel stays alive in IdleStandby!
	if _, err := app.StopStandalonePortForward(prof.ID); err != nil {
		t.Fatalf("StopStandalonePortForward: %v", err)
	}
	if _, err := app.DisconnectRemoteFileTransfer(); err != nil {
		t.Fatalf("DisconnectRemoteFileTransfer: %v", err)
	}

	standbySess := app.getHealthySharedSession(prof.ID)
	if standbySess == nil {
		t.Fatalf("expected shared tunnel retained in standby after all holders released")
	}
	if !standbySess.IsIdleStandby() {
		t.Fatalf("expected retained shared tunnel in low-frequency IdleStandby mode")
	}
	snap, err := app.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot: %v", err)
	}
	if !snap.HostStatuses[prof.ID].TunnelReady {
		t.Fatalf("expected HostStatuses[%s].TunnelReady == true while in standby, got %+v", prof.ID, snap.HostStatuses[prof.ID])
	}

	// 6. Second ConnectRemoteHost -> instant 0ms reuse from IdleStandby (dialCount STILL 1!).
	rcSnap2, err := app.ConnectRemoteHost(prof.ID)
	if err != nil {
		t.Fatalf("2nd ConnectRemoteHost: %v", err)
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected dialCount STILL 1 after 2nd ConnectRemoteHost from standby, got %d", got)
	}
	if standbySess.IsIdleStandby() {
		t.Fatalf("expected IdleStandby == false once promoted for 2nd RC")
	}
	ctrlConn2, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rcSnap2.Session.LocalPort), 2*time.Second)
	if err != nil {
		t.Fatalf("dial 2nd local RDP port %d: %v", rcSnap2.Session.LocalPort, err)
	}
	viewerCtrlConnMu.Lock()
	viewerCtrlConns = append(viewerCtrlConns, ctrlConn2)
	viewerCtrlConnMu.Unlock()
	if _, wErr := ctrlConn2.Write([]byte("rc-second")); wErr != nil {
		t.Fatalf("write rc-second: %v", wErr)
	}
	_ = ctrlConn2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, rErr := ctrlConn2.Read(rcBuf); rErr != nil || !strings.Contains(string(rcBuf[:n]), "echo:rc-second") {
		t.Fatalf("unexpected 2nd rc echo: n=%d data=%q err=%v", n, string(rcBuf[:n]), rErr)
	}

	// 7. Disconnect RC again -> returns to IdleStandby -> stop Host -> monitor cleans up standby slot!
	if _, err := app.DisconnectRemoteHost(prof.ID); err != nil {
		t.Fatalf("2nd DisconnectRemoteHost: %v", err)
	}
	if !standbySess.IsIdleStandby() {
		t.Fatalf("expected IdleStandby == true after 2nd DisconnectRemoteHost")
	}

	_ = host.Close()
	hostClosed = true
	// Force client QUIC conn close detection promptly without waiting full 12s idle timeout
	// (host.Close sends QUIC CONNECTION_CLOSE so monitorSharedTunnel sees !Connected within 2.5s).
	cleanupDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(cleanupDeadline) {
		app.clientMu.Lock()
		_, exists := app.sharedTunnels[prof.ID]
		app.clientMu.Unlock()
		if !exists {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	app.clientMu.Lock()
	_, stillExists := app.sharedTunnels[prof.ID]
	app.clientMu.Unlock()
	if stillExists {
		t.Fatalf("expected standby tunnel slot cleaned up automatically after peer went offline")
	}
}

func TestIdlePrewarmSerialOrderBackoffFilteringAndReuse(t *testing.T) {
	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "prewarm-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	clientDir := t.TempDir()
	clientID, err := tunnel.LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "prewarm-desktop")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	startHost := func(room, tok string) *tunnel.HostService {
		h, hErr := tunnel.StartHost(tunnel.HostConfig{
			ServerAddr:   srv.Addr().String(),
			Room:         room,
			Token:        tok,
			ServerToken:  "prewarm-srv-tok",
			TargetAddr:   "127.0.0.1:1",
			BindIP:       "127.0.0.1",
			StateDir:     t.TempDir(),
			HostOS:       "windows",
			AllowClients: []string{clientID.Fingerprint},
		})
		if hErr != nil {
			t.Fatalf("StartHost %s: %v", room, hErr)
		}
		go func() { _ = h.Run(ctx) }()
		return h
	}

	h1 := startHost("prewarm-room-1", "prewarm-tok-1")
	defer h1.Close()
	hUnidir := startHost("prewarm-room-unidir", "prewarm-tok-unidir")
	defer hUnidir.Close()
	time.Sleep(200 * time.Millisecond)

	srvHost, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	var (
		inFlight      atomic.Int32
		maxConcurrent atomic.Int32
		dialMu        sync.Mutex
		dialedRooms   []string
		failAttempts  atomic.Int32
		probeMu       sync.Mutex
		failOnline    = true
	)

	app := &App{
		pipeName:         `\\.\pipe\nonexistent-prewarm-test`,
		stateDirOverride: clientDir,
		hostProbeFn: func(_ context.Context, targets []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
			probeMu.Lock()
			fOnline := failOnline
			probeMu.Unlock()
			out := make([]tunnel.HostProbeResult, 0, len(targets))
			for _, tgt := range targets {
				switch tgt.ProfileID {
				case "p-1", "p-unidir", "p-relay", "p-direct":
					out = append(out, tunnel.HostProbeResult{ProfileID: tgt.ProfileID, Online: true})
				case "p-denied":
					out = append(out, tunnel.HostProbeResult{ProfileID: tgt.ProfileID, Online: true, ControlDenied: true})
				case "p-offline":
					out = append(out, tunnel.HostProbeResult{ProfileID: tgt.ProfileID, Online: false})
				case "p-fail":
					out = append(out, tunnel.HostProbeResult{ProfileID: tgt.ProfileID, Online: fOnline})
				}
			}
			return out
		},
		wallpaperFetchFn: func(_ context.Context, _ tunnel.ClientConfig, _ string) (tunnel.WallpaperSnapshot, bool, error) {
			return tunnel.WallpaperSnapshot{}, true, nil
		},
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			cur := inFlight.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)

			// Brief delay so any accidental parallel dial would reliably show maxConcurrent > 1.
			time.Sleep(80 * time.Millisecond)

			dialMu.Lock()
			dialedRooms = append(dialedRooms, cfg.Room)
			dialMu.Unlock()

			if cfg.Room == "prewarm-room-fail" {
				failAttempts.Add(1)
				return nil, errors.New("simulated punch timeout")
			}
			cfg.BindIP = "127.0.0.1"
			cfg.DisableOverlayDiscovery = true
			return tunnel.StartClient(dCtx, cfg)
		},
	}
	app.StartIdleTunnelPrewarm(ctx)
	defer app.CloseAllSharedTunnels()

	mkProf := func(id, room, tok, mode, fp string) RemoteHostProfile {
		return RemoteHostProfile{
			ID:                  id,
			Name:                id,
			Host:                "127.0.0.1",
			Port:                3389,
			TransportMode:       mode,
			SessionProtocol:     SessionProtocolRDP,
			TunnelServer:        srvHost,
			TunnelPort:          srvPort,
			TunnelRoom:          room,
			TunnelToken:         tok,
			TunnelServerToken:   "prewarm-srv-tok",
			PeerCertFingerprint: fp,
			AutoSwitchRelay:     true,
			AggressivePunch:     true,
		}
	}

	profiles := []RemoteHostProfile{
		mkProf("p-1", "prewarm-room-1", "prewarm-tok-1", TransportP2PFirst, h1.Fingerprint()),
		mkProf("p-unidir", "prewarm-room-unidir", "prewarm-tok-unidir", TransportP2PFirst, hUnidir.Fingerprint()),
		mkProf("p-fail", "prewarm-room-fail", "prewarm-tok-fail", TransportP2PFirst, ""),
		mkProf("p-relay", "prewarm-room-relay", "prewarm-tok-relay", TransportRelayOnly, ""),
		mkProf("p-direct", "prewarm-room-direct", "prewarm-tok-direct", TransportDirectTCP, ""),
		mkProf("p-offline", "prewarm-room-offline", "prewarm-tok-offline", TransportP2PFirst, ""),
		mkProf("p-denied", "prewarm-room-denied", "prewarm-tok-denied", TransportP2PFirst, ""),
	}
	for _, p := range profiles {
		if _, err := app.SaveRemoteProfile(p); err != nil {
			t.Fatalf("SaveRemoteProfile(%s): %v", p.ID, err)
		}
	}

	if _, err := app.ProbeRemoteHosts(); err != nil {
		t.Fatalf("ProbeRemoteHosts: %v", err)
	}

	// Wait until p-1, p-unidir are warmed in standby and p-fail recorded its 1st failure.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if app.getHealthySharedSession("p-1") != nil &&
			app.getHealthySharedSession("p-unidir") != nil &&
			failAttempts.Load() >= 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	if app.getHealthySharedSession("p-1") == nil {
		t.Fatalf("expected p-1 pre-warmed into shared standby tunnel")
	}
	if !app.getHealthySharedSession("p-1").IsIdleStandby() {
		t.Fatalf("expected p-1 pre-warmed tunnel to be in IdleStandby mode")
	}
	if app.getHealthySharedSession("p-unidir") == nil {
		t.Fatalf("expected unidirectional permission p-unidir pre-warmed into shared standby tunnel")
	}
	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("expected strictly serial prewarm (maxConcurrent == 1), got %d", got)
	}

	dialMu.Lock()
	roomsSnap := append([]string(nil), dialedRooms...)
	dialMu.Unlock()
	for _, forbidden := range []string{"prewarm-room-relay", "prewarm-room-direct", "prewarm-room-offline", "prewarm-room-denied"} {
		for _, r := range roomsSnap {
			if r == forbidden {
				t.Fatalf("forbidden room %q was dialed during prewarm! dialed=%v", forbidden, roomsSnap)
			}
		}
	}

	// Trigger another probe immediately while p-fail stays online -> backoff must prevent immediate retry!
	time.Sleep(450 * time.Millisecond)
	if _, err := app.ProbeRemoteHosts(); err != nil {
		t.Fatalf("2nd ProbeRemoteHosts: %v", err)
	}
	time.Sleep(250 * time.Millisecond)
	if got := failAttempts.Load(); got != 1 {
		t.Fatalf("expected p-fail backoff to prevent immediate retry, got failAttempts=%d", got)
	}

	// Transition p-fail Offline -> Online -> backoff must reset and retry immediately!
	probeMu.Lock()
	failOnline = false
	probeMu.Unlock()
	time.Sleep(450 * time.Millisecond)
	if _, err := app.ProbeRemoteHosts(); err != nil {
		t.Fatalf("offline ProbeRemoteHosts: %v", err)
	}

	probeMu.Lock()
	failOnline = true
	probeMu.Unlock()
	time.Sleep(450 * time.Millisecond)
	if _, err := app.ProbeRemoteHosts(); err != nil {
		t.Fatalf("back-online ProbeRemoteHosts: %v", err)
	}

	retryDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(retryDeadline) && failAttempts.Load() < 2 {
		time.Sleep(50 * time.Millisecond)
	}
	if got := failAttempts.Load(); got < 2 {
		t.Fatalf("expected p-fail backoff reset on Offline->Online transition, got failAttempts=%d", got)
	}
}

func TestStandbyRelayTunnelAutoUpgradesToP2P(t *testing.T) {
	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "upgrade-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	clientDir := t.TempDir()
	clientID, err := tunnel.LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "upgrade-desktop")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:   srv.Addr().String(),
		Room:         "upgrade-room",
		Token:        "upgrade-tok",
		ServerToken:  "upgrade-srv-tok",
		TargetAddr:   "127.0.0.1:1",
		BindIP:       "127.0.0.1",
		StateDir:     t.TempDir(),
		HostOS:       "windows",
		AllowClients: []string{clientID.Fingerprint},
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

	var dialNum atomic.Int32
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-upgrade-test`,
		stateDirOverride: clientDir,
		hostProbeFn: func(_ context.Context, targets []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
			out := make([]tunnel.HostProbeResult, 0, len(targets))
			for _, tgt := range targets {
				out = append(out, tunnel.HostProbeResult{ProfileID: tgt.ProfileID, Online: true})
			}
			return out
		},
		wallpaperFetchFn: func(_ context.Context, _ tunnel.ClientConfig, _ string) (tunnel.WallpaperSnapshot, bool, error) {
			return tunnel.WallpaperSnapshot{}, true, nil
		},
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			n := dialNum.Add(1)
			cfg.BindIP = "127.0.0.1"
			cfg.DisableOverlayDiscovery = true
			if n == 1 {
				// Simulate initial P2P failure falling back to Relay while staying in P2P_FIRST mode.
				cfg.PreferredRoute = "relay-v4"
			}
			return tunnel.StartClient(dCtx, cfg)
		},
	}
	app.StartIdleTunnelPrewarm(ctx)
	defer app.CloseAllSharedTunnels()

	prof := RemoteHostProfile{
		ID:                  "p-upgrade",
		Name:                "UpgradeHost",
		TransportMode:       TransportP2PFirst,
		SessionProtocol:     SessionProtocolRDP,
		TunnelServer:        srvHost,
		TunnelPort:          srvPort,
		TunnelRoom:          "upgrade-room",
		TunnelToken:         "upgrade-tok",
		TunnelServerToken:   "upgrade-srv-tok",
		PeerCertFingerprint: host.Fingerprint(),
		AutoSwitchRelay:     true,
		AggressivePunch:     true,
		IdlePrewarmMode:     tunnel.IdlePrewarmFull,
	}
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}
	if _, err := app.ProbeRemoteHosts(); err != nil {
		t.Fatalf("ProbeRemoteHosts: %v", err)
	}

	// 1. Wait for initial Relay standby tunnel to come up.
	waitRelay := time.Now().Add(6 * time.Second)
	var firstSess *tunnel.ClientSession
	for time.Now().Before(waitRelay) {
		if s := app.getHealthySharedSession(prof.ID); s != nil {
			firstSess = s
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if firstSess == nil {
		t.Fatalf("expected initial standby tunnel to establish")
	}
	if !isRelayRouteKind(firstSess.Status().ActiveRoute) {
		t.Fatalf("expected initial standby route to be relay, got %q", firstSess.Status().ActiveRoute)
	}
	if !firstSess.IsIdleStandby() {
		t.Fatalf("expected initial relay tunnel in IdleStandby mode")
	}

	// 2. Wait for aggressiveUpgradeLoop (10s initial idle backoff) + monitorSharedTunnel (2.5s tick)
	//    to automatically upgrade the standby tunnel from Relay to P2P!
	waitUpgrade := time.Now().Add(20 * time.Second)
	upgraded := false
	for time.Now().Before(waitUpgrade) {
		if s := app.getHealthySharedSession(prof.ID); s != nil {
			st := s.Status()
			if st.Connected && !isRelayRouteKind(st.ActiveRoute) {
				if !s.IsIdleStandby() {
					t.Fatalf("expected upgraded standby tunnel to remain in IdleStandby mode")
				}
				upgraded = true
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !upgraded {
		cur := app.getHealthySharedSession(prof.ID)
		var curRoute string
		if cur != nil {
			curRoute = cur.Status().ActiveRoute
		}
		t.Fatalf("expected standby Relay tunnel to auto-upgrade to P2P, still route=%q dials=%d", curRoute, dialNum.Load())
	}
}

func TestSharedTunnelStandbyLatencySurvivesRemoteDisconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	clientDir := t.TempDir()
	hostDir := t.TempDir()
	clientID, err := tunnel.LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "standby-rtt-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(client): %v", err)
	}
	hostID, err := tunnel.LoadOrCreateIdentity(filepath.Join(hostDir, "host_identity.json"), "standby-rtt-host")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(host): %v", err)
	}

	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "standby-rtt-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	srvHost, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:   srv.Addr().String(),
		Room:         "standby-rtt-room",
		Token:        "standby-rtt-tok",
		ServerToken:  "standby-rtt-srv-tok",
		TargetAddr:   "127.0.0.1:1",
		BindIP:       "127.0.0.1",
		StateDir:     hostDir,
		HostOS:       "android",
		AllowClients: []string{clientID.Fingerprint},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	prof := RemoteHostProfile{
		ID:                  "p-standby-rtt",
		Name:                "StandbyRtt",
		TransportMode:       TransportP2PFirst,
		SessionProtocol:     SessionProtocolRDP,
		TunnelServer:        srvHost,
		TunnelPort:          srvPort,
		TunnelRoom:          "standby-rtt-room",
		TunnelToken:         "standby-rtt-tok",
		TunnelServerToken:   "standby-rtt-srv-tok",
		PeerCertFingerprint: hostID.Fingerprint,
		AutoSwitchRelay:     true,
		AggressivePunch:     true,
		IdlePrewarmMode:     tunnel.IdlePrewarmFull,
	}

	app := &App{
		pipeName:         `\\.\pipe\nonexistent-standby-rtt`,
		stateDirOverride: clientDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			cfg.BindIP = "127.0.0.1"
			cfg.DisableOverlayDiscovery = true
			return tunnel.StartClient(dCtx, cfg)
		},
	}
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	// Simulate P2P_FIRST initial probe status with LatencyMs == 0 (when direct NAT probe didn't pierce).
	app.hostStateMu.Lock()
	app.hostStatuses = map[string]RemoteHostLiveStatus{
		prof.ID: {
			ProfileID:  prof.ID,
			Online:     true,
			Probed:     true,
			LatencyMs:  0,
			ProbeRoute: "p2p",
		},
	}
	app.hostStateMu.Unlock()

	// 1. Pre-warm / acquire standby tunnel.
	sess, _, _, err := app.acquireSharedTunnelForHolder(prof, 0, nil, nil)
	if err != nil {
		t.Fatalf("acquireSharedTunnelForHolder(standby): %v", err)
	}
	defer app.CloseAllSharedTunnels()

	snap := func() RemoteHostLiveStatus {
		fullSnap, sErr := app.GetRemoteClientSnapshot()
		if sErr != nil {
			t.Fatalf("GetRemoteClientSnapshot: %v", sErr)
		}
		return fullSnap.HostStatuses[prof.ID]
	}

	// 2. Acquire desktop holder and simulate an active RC session, then disconnect RC.
	if _, _, reused, err := app.acquireSharedTunnelForHolder(prof, holderDesktop, nil, nil); err != nil || !reused {
		t.Fatalf("expected desktop holder to reuse shared tunnel (reused=%v, err=%v)", reused, err)
	}
	activeView := []RemoteClientSessionView{
		{
			ProfileID: prof.ID,
			Active:    true,
			RttMs:     42,
		},
	}
	duringRC := app.snapshotHostStatuses([]RemoteHostProfile{prof}, activeView, clientID.Fingerprint)[prof.ID]
	if !duringRC.TunnelReady || duringRC.LatencyMs != 42 {
		t.Fatalf("expected TunnelReady=true and LatencyMs=42 during RC, got %+v", duringRC)
	}

	// Disconnect foreground RC while keeping shared tunnel alive in standby.
	app.releaseSharedTunnelHolder(prof.ID, sess, holderDesktop, false)

	afterDisconnect := snap()
	if !afterDisconnect.TunnelReady {
		t.Fatalf("expected TunnelReady=true right after RC disconnect, got %+v", afterDisconnect)
	}
	if !sess.IsIdleStandby() {
		t.Fatalf("expected tunnel back in IdleStandby after desktop holder released")
	}
	if afterDisconnect.LatencyMs <= 0 {
		t.Fatalf("expected standby LatencyMs > 0 after disconnect (live RttMs=%.2f), got %+v", sess.Status().RttMs, afterDisconnect)
	}

	// Also verify CandidateStats fallback RTT rounds cleanly when RttMs is 0.
	fallbackMs := extractSessionLiveRttMs(tunnel.TunnelStatus{
		ActiveRoute: "p2p-v4",
		ActiveAddr:  "1.2.3.4:5678",
		CandidateStats: []tunnel.RouteQualityMetric{
			{Kind: "p2p-v4", Addr: "1.2.3.4:5678", RttMs: 28.4},
		},
	})
	if fallbackMs < 28 || fallbackMs > 29 {
		t.Fatalf("expected CandidateStats fallback RTT ~28.4, got %.2f", fallbackMs)
	}
}

func TestRebuildActiveTunnelReusesSharedTunnelAndResetsUpdatingState(t *testing.T) {
	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "rebuild-reuse-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	clientDir := t.TempDir()
	clientID, err := tunnel.LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "rebuild-reuse-desktop")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:   srv.Addr().String(),
		Room:         "rebuild-reuse-room",
		Token:        "rebuild-reuse-tok",
		ServerToken:  "rebuild-reuse-srv-tok",
		TargetAddr:   "127.0.0.1:1",
		BindIP:       "127.0.0.1",
		StateDir:     t.TempDir(),
		HostOS:       "darwin",
		AllowClients: []string{clientID.Fingerprint},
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

	var dialCount atomic.Int32
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-rebuild-reuse-test`,
		stateDirOverride: clientDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			dialCount.Add(1)
			cfg.BindIP = "127.0.0.1"
			cfg.DisableOverlayDiscovery = true
			return tunnel.StartClient(dCtx, cfg)
		},
	}
	defer app.CloseAllSharedTunnels()

	prof := RemoteHostProfile{
		ID:                  "dev-rebuild-reuse",
		Name:                "MacHost",
		HostOS:              "darwin",
		TransportMode:       TransportP2PFirst,
		SessionProtocol:     SessionProtocolDirectStream,
		TunnelServer:        srvHost,
		TunnelPort:          srvPort,
		TunnelRoom:          "rebuild-reuse-room",
		TunnelToken:         "rebuild-reuse-tok",
		TunnelServerToken:   "rebuild-reuse-srv-tok",
		PeerCertFingerprint: host.Fingerprint(),
		AutoSwitchRelay:     true,
		AggressivePunch:     true,
	}
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	// Simulate standalone port forward establishing a live tunnel in sharedTunnels during host-update recovery.
	sharedSess, _, _, err := app.acquireSharedTunnelForHolder(prof, holderPortForward, nil, nil)
	if err != nil {
		t.Fatalf("acquireSharedTunnelForHolder: %v", err)
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected dialCount=1 after acquireSharedTunnelForHolder, got %d", got)
	}

	// Simulate desktop active session stuck in hostUpdating with stale confirmed/tries counters and dead sess=nil.
	active := &activeClientSession{
		profile:                 prof,
		sess:                    nil,
		hostUpdating:            true,
		hostUpdatingConfirmed:   true,
		hostUpdatingSince:       time.Now().Add(-20 * time.Second),
		hostUpdatingSettle:      time.Now().Add(time.Second),
		hostUpdatingOnlineSince: time.Now().Add(-15 * time.Second),
		hostUpdatingOnlineTries: 4,
		hostUpdatingPrevSeenMs:  123456,
		lastUpdateProbeAt:       time.Now(),
	}
	app.clientMu.Lock()
	app.activeClients = map[string]*activeClientSession{prof.ID: active}
	app.clientMu.Unlock()

	if err := app.rebuildActiveTunnelWithOptions(active, "", "", "recovered", 0, 0, 0, false); err != nil {
		t.Fatalf("rebuildActiveTunnelWithOptions: %v", err)
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected rebuildActiveTunnelWithOptions to reuse shared tunnel (dialCount=1), got %d", got)
	}

	app.clientMu.Lock()
	gotSess := active.sess
	gotStreamPort := active.localStreamPort
	gotUpdating := active.hostUpdating
	gotConfirmed := active.hostUpdatingConfirmed
	gotOnlineSince := active.hostUpdatingOnlineSince
	gotOnlineTries := active.hostUpdatingOnlineTries
	gotPrevSeen := active.hostUpdatingPrevSeenMs
	slot := app.sharedTunnels[prof.ID]
	var slotHolders sharedTunnelHolder
	if slot != nil {
		slotHolders = slot.holders
	}
	app.clientMu.Unlock()

	if gotSess != sharedSess {
		t.Fatalf("expected active.sess to reuse sharedSess")
	}
	if gotStreamPort != sharedSess.LocalStreamPort() || gotStreamPort <= 0 {
		t.Fatalf("expected active.localStreamPort=%d > 0, got %d", sharedSess.LocalStreamPort(), gotStreamPort)
	}
	if gotUpdating || gotConfirmed || !gotOnlineSince.IsZero() || gotOnlineTries != 0 || gotPrevSeen != -1 {
		t.Fatalf("expected all hostUpdating* fields reset, got updating=%v confirmed=%v onlineSince=%v tries=%d prevSeen=%d",
			gotUpdating, gotConfirmed, gotOnlineSince, gotOnlineTries, gotPrevSeen)
	}
	if (slotHolders & (holderDesktop | holderPortForward)) != (holderDesktop | holderPortForward) {
		t.Fatalf("expected shared slot holders to include both desktop and portForward, got %d", slotHolders)
	}
}
