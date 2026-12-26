package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestUpsertProfileFromPairedPeerHostCreatesAndUpgradesWithoutLosingPrefs(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-unified-test-pipe`,
		stateDirOverride: tmpDir,
	}

	peerHostFP := strings.Repeat("1", 64)
	peerCliFP := strings.Repeat("2", 64)
	firstProf, ok := app.upsertProfileFromPairedPeerHost(&tunnel.PeerHostDescriptor{
		HostName:        "Workstation-B",
		HostFingerprint: peerHostFP,
		HostOS:          "windows",
		ServerAddr:      "203.0.113.10:34880",
		RelayServers: []tunnel.RelayServerEntry{
			{Addr: "203.0.113.10:34880", Token: "srv-tok", Name: "Relay1"},
		},
		Room:        "room-b",
		Token:       "tok-b",
		ServerToken: "srv-tok",
		TargetPort:  3389,
		StreamPort:  34890,
	}, peerCliFP, false)
	if !ok {
		t.Fatalf("expected initial bidirectional upsert to succeed")
	}
	if firstProf.PeerCertFingerprint != peerHostFP || firstProf.PeerClientFingerprint != peerCliFP {
		t.Fatalf("expected peer cert & client fingerprints recorded, got %+v", firstProf)
	}
	app.hostStateMu.Lock()
	initStatus := app.hostStatuses[firstProf.ID]
	app.hostStateMu.Unlock()
	if !initStatus.ControlDenied {
		t.Fatalf("expected ControlDenied=true when peerAllowControl=false, got %+v", initStatus)
	}

	// Simulate user customizing RDP credentials and streaming settings on that profile,
	// with legacy empty PeerClientFingerprint, then re-pairing once to upgrade.
	customized := firstProf
	customized.PeerClientFingerprint = ""
	customized.SessionProtocol = SessionProtocolRDP
	customized.Username = "Administrator"
	customized.Password = "RdpSecret!123"
	customized.UnlockPassword = "WinLockPin!456"
	customized.Width = 2560
	customized.Height = 1440
	customized.StreamFps = 90
	customized.TargetBitrateMbps = 35
	if _, err := app.SaveRemoteProfile(customized); err != nil {
		t.Fatalf("SaveRemoteProfile customized: %v", err)
	}

	newPeerCliFP := strings.Repeat("3", 64)
	upgradedProf, ok2 := app.upsertProfileFromPairedPeerHost(&tunnel.PeerHostDescriptor{
		HostName:        "Workstation-B",
		HostFingerprint: peerHostFP,
		HostOS:          "windows",
		ServerAddr:      "203.0.113.10:34880",
		Room:            "room-b",
		Token:           "tok-b-rotated",
		ServerToken:     "srv-tok",
		TargetPort:      3389,
		StreamPort:      34890,
	}, newPeerCliFP, true)
	if !ok2 {
		t.Fatalf("expected re-pair upgrade upsert to succeed")
	}
	if upgradedProf.ID != firstProf.ID {
		t.Fatalf("expected re-pair upgrade to keep existing profile ID %q, got %q", firstProf.ID, upgradedProf.ID)
	}
	if upgradedProf.PeerClientFingerprint != newPeerCliFP {
		t.Fatalf("expected PeerClientFingerprint upgraded to %s, got %q", newPeerCliFP, upgradedProf.PeerClientFingerprint)
	}
	if upgradedProf.Username != "Administrator" ||
		upgradedProf.Password != "RdpSecret!123" ||
		upgradedProf.UnlockPassword != "WinLockPin!456" ||
		upgradedProf.Width != 2560 ||
		upgradedProf.Height != 1440 ||
		upgradedProf.SessionProtocol != SessionProtocolRDP ||
		upgradedProf.StreamFps != 90 ||
		upgradedProf.TargetBitrateMbps != 35 {
		t.Fatalf("expected re-pair upgrade to preserve RDP credentials & preferences, got %+v", upgradedProf)
	}
	if upgradedProf.TunnelToken != "tok-b-rotated" {
		t.Fatalf("expected rotated room token updated, got %q", upgradedProf.TunnelToken)
	}

	// Reload from disk to confirm PeerClientFingerprint persisted cleanly.
	loaded, lErr := loadRemoteProfilesFromPath(filepath.Join(tmpDir, clientProfilesFileName))
	if lErr != nil || len(loaded) != 1 || loaded[0].PeerClientFingerprint != newPeerCliFP {
		t.Fatalf("expected persisted PeerClientFingerprint on disk, got %+v err=%v", loaded, lErr)
	}
}

func TestControlDeniedBlocksDesktopConnectFileAndKick(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-deny-test-pipe`,
		stateDirOverride: tmpDir,
	}
	const profileID = "denied-peer-1"
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:                  profileID,
		Name:                "Peer-No-Control",
		SessionProtocol:     SessionProtocolDirectStream,
		TransportMode:       TransportP2PFirst,
		TunnelServer:        "127.0.0.1:34880",
		TunnelRoom:          "deny-room",
		TunnelToken:         "deny-tok",
		PeerCertFingerprint: strings.Repeat("A", 64),
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	app.hostStateMu.Lock()
	if app.hostStatuses == nil {
		app.hostStatuses = make(map[string]RemoteHostLiveStatus)
	}
	app.hostStatuses[profileID] = RemoteHostLiveStatus{
		ProfileID:     profileID,
		Online:        true,
		ControlDenied: true,
	}
	app.hostStateMu.Unlock()

	if !app.isProfileControlDenied(profileID) {
		t.Fatalf("expected isProfileControlDenied to report true")
	}
	if _, cErr := app.ConnectRemoteHost(profileID); cErr == nil || !strings.Contains(cErr.Error(), "未允许") {
		t.Fatalf("expected ConnectRemoteHost blocked with control denied error, got %v", cErr)
	}
	if _, fErr := app.ConnectRemoteFileTransfer(profileID); fErr == nil || !strings.Contains(fErr.Error(), "未允许") {
		t.Fatalf("expected ConnectRemoteFileTransfer blocked with control denied error, got %v", fErr)
	}
	if _, kErr := app.KickRemoteHostSession(profileID, "s1"); kErr == nil || !strings.Contains(kErr.Error(), "未允许") {
		t.Fatalf("expected KickRemoteHostSession blocked with control denied error, got %v", kErr)
	}
}

func TestDesktopIdleAccessDeniedBlocksStandaloneFileAndPortForward(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-idle-deny-test-pipe`,
		stateDirOverride: tmpDir,
	}
	const profileID = "idle-deny-prof"
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:                  profileID,
		Name:                "Idle-Deny-Host",
		SessionProtocol:     SessionProtocolDirectStream,
		TransportMode:       TransportP2PFirst,
		TunnelServer:        "127.0.0.1:34880",
		TunnelRoom:          "idle-deny-room",
		TunnelToken:         "idle-deny-tok",
		PeerCertFingerprint: strings.Repeat("B", 64),
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	app.hostStateMu.Lock()
	if app.hostStatuses == nil {
		app.hostStatuses = make(map[string]RemoteHostLiveStatus)
	}
	app.hostStatuses[profileID] = RemoteHostLiveStatus{
		ProfileID:        profileID,
		Online:           true,
		ControlDenied:    false,
		IdleAccessDenied: true,
	}
	app.hostStateMu.Unlock()

	if app.isProfileControlDenied(profileID) {
		t.Fatalf("expected isProfileControlDenied=false when only IdleAccessDenied=true")
	}
	if !app.isProfileIdleAccessDenied(profileID) {
		t.Fatalf("expected isProfileIdleAccessDenied=true")
	}
	dialReached := false
	app.clientDialFn = func(ctx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
		dialReached = true
		return nil, fmt.Errorf("mock dial reached for allowed remote control")
	}
	if _, cErr := app.ConnectRemoteHost(profileID); cErr == nil || !dialReached {
		t.Fatalf("expected ConnectRemoteHost not blocked by idleAccessDenied (dialReached=%v, err=%v)", dialReached, cErr)
	}
	if _, fErr := app.ConnectRemoteFileTransfer(profileID); fErr == nil || !strings.Contains(fErr.Error(), "允许未远控本机时查看文件或转发端口") {
		t.Fatalf("expected ConnectRemoteFileTransfer blocked by idleAccessDenied, got %v", fErr)
	}
	if _, pErr := app.StartStandalonePortForward(profileID); pErr == nil || !strings.Contains(pErr.Error(), "允许未远控本机时查看文件或转发端口") {
		t.Fatalf("expected StartStandalonePortForward blocked by idleAccessDenied, got %v", pErr)
	}
	if got := normalizeDesktopSessionEndedReason(" IDLE_ACCESS_DENIED "); got != tunnel.SessionEndedReasonIdleAccessDenied {
		t.Fatalf("unexpected normalizeDesktopSessionEndedReason: %q", got)
	}
}

func TestDesktopControlDeniedSessionEndedFormatting(t *testing.T) {
	if got := normalizeDesktopSessionEndedReason(" CONTROL_DENIED "); got != tunnel.SessionEndedReasonControlDenied {
		t.Fatalf("unexpected normalizeDesktopSessionEndedReason: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonControlDenied, "Host-B"); got != "Host-B 未允许你控制此设备" {
		t.Fatalf("unexpected named control_denied notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonControlDenied, ""); got != "对方未允许你控制此设备" {
		t.Fatalf("unexpected anonymous control_denied notice: %q", got)
	}
}

type redactedPairingPipeStub struct {
	stateDir       string
	hostFP         string
	pairing        tunnel.PairingStatusReply
	pendingUnpairs []tunnel.PendingUnpairRecord
	ackCalls       [][]string
	ackMaxAtMs     int64
}

func (s *redactedPairingPipeStub) HandleControlPipeRequest(req tunnel.PipeRequest) tunnel.PipeResponse {
	switch req.Action {
	case tunnel.PipeActionGetStatus:
		pCopy := s.pairing
		return tunnel.PipeResponse{
			OK: true,
			Status: &tunnel.PipeStatusReply{
				PipeReachable:   true,
				ServiceRunning:  true,
				HostRunning:     true,
				StateDir:        s.stateDir,
				HostFingerprint: s.hostFP,
				Config: ServiceConfigAlias{
					StateDir:    s.stateDir,
					Room:        "hk-win-room",
					Token:       "local-host-secret",
					ServerToken: "local-srv-secret",
				},
				Pairing:        &pCopy,
				PendingUnpairs: append([]tunnel.PendingUnpairRecord(nil), s.pendingUnpairs...),
			},
		}
	case tunnel.PipeActionGetPairing:
		pCopy := s.pairing
		return tunnel.PipeResponse{OK: true, Pairing: &pCopy}
	case tunnel.PipeActionAckPendingUnpairs:
		s.ackCalls = append(s.ackCalls, append([]string(nil), req.Fingerprints...))
		if req.MaxUnpairedAtMs > s.ackMaxAtMs {
			s.ackMaxAtMs = req.MaxUnpairedAtMs
		}
		return tunnel.PipeResponse{OK: true}
	default:
		return tunnel.PipeResponse{OK: true}
	}
}

type ServiceConfigAlias = tunnel.ServiceConfig

func TestCollectSnapshotConsumesPairedPeerHostFromRedactedStatusPipe(t *testing.T) {
	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliDir := filepath.Join(tmpDir, "client")
	peerHostFP := strings.Repeat("4", 64)
	peerCliFP := strings.Repeat("5", 64)
	localHostFP := strings.Repeat("6", 64)

	stub := &redactedPairingPipeStub{
		stateDir: hostDir,
		hostFP:   localHostFP,
		pairing: tunnel.PairingStatusReply{
			Active:                 false,
			Consumed:               true,
			ExpiresAtUnixMs:        1796696272000,
			PairedDeviceName:       "HUAWEI",
			PairedFingerprint:      peerCliFP,
			PairedPeerClientFP:     peerCliFP,
			PairedPeerAllowControl: false,
			PairedPeerHost: &tunnel.PeerHostDescriptor{
				HostName:        "HUAWEI",
				HostFingerprint: peerHostFP,
				HostOS:          "windows",
				ServerAddr:      "203.0.113.20:34880",
				RelayServers: []tunnel.RelayServerEntry{
					{Name: "Relay", Addr: "203.0.113.20:34880", Token: "peer-srv-tok"},
				},
				Room:        "huawei-room",
				Token:       "huawei-room-tok",
				ServerToken: "peer-srv-tok",
				TargetPort:  3389,
				StreamPort:  34890,
			},
		},
	}

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-redacted-pair-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, tunnel.NewRedactedStatusPipeHandler(stub))
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()

	app := &App{
		pipeName:         pipeName,
		stateDirOverride: cliDir,
	}
	snap, err := app.collectSnapshot(false)
	if err != nil {
		t.Fatalf("collectSnapshot: %v", err)
	}
	if !snap.SecretsRedacted {
		t.Fatalf("expected SecretsRedacted=true from redacted status pipe")
	}
	if !snap.BidirectionalPaired {
		t.Fatalf("expected BidirectionalPaired=true on first consumption of PairedPeerHost")
	}
	if snap.Pairing == nil || snap.Pairing.PairedPeerHost == nil || snap.Pairing.PairedPeerHost.Token != "huawei-room-tok" {
		t.Fatalf("expected PairedPeerHost token intact, got %+v", snap.Pairing)
	}

	cliSnap, err := app.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot: %v", err)
	}
	if len(cliSnap.Profiles) != 1 || cliSnap.Profiles[0].PeerCertFingerprint != peerHostFP || cliSnap.Profiles[0].TunnelToken != "huawei-room-tok" {
		t.Fatalf("expected reverse profile persisted on non-admin target, got %+v", cliSnap.Profiles)
	}

	// Subsequent collectSnapshot must be idempotent and not re-trigger BidirectionalPaired.
	snap2, err := app.collectSnapshot(false)
	if err != nil {
		t.Fatalf("second collectSnapshot: %v", err)
	}
	if snap2.BidirectionalPaired {
		t.Fatalf("expected BidirectionalPaired=false after initial consumption")
	}
}

func TestDeleteRemoteProfileSendsUnpairAndUnpinsLocalHost(t *testing.T) {
	tmpDir := t.TempDir()
	peerHostFP := strings.Repeat("1", 64)
	peerCliFP := strings.Repeat("2", 64)
	unpairCh := make(chan tunnel.UnpairRemotePeerRequest, 1)

	app := &App{
		pipeName:         `\\.\pipe\nonexistent-delete-unpair-test-pipe`,
		stateDirOverride: tmpDir,
		unpairRemotePeerFn: func(ctx context.Context, req tunnel.UnpairRemotePeerRequest) (tunnel.UnpairRemotePeerResult, error) {
			unpairCh <- req
			return tunnel.UnpairRemotePeerResult{Acked: true}, nil
		},
	}
	savedSnap, err := app.SaveRemoteProfile(RemoteHostProfile{
		Name:                  "Peer-To-Delete",
		SessionProtocol:       SessionProtocolDirectStream,
		TransportMode:         TransportP2PFirst,
		TunnelServer:          "203.0.113.10:34880",
		TunnelRoom:            "room-del",
		TunnelToken:           "tok-del",
		PeerCertFingerprint:   peerHostFP,
		PeerClientFingerprint: peerCliFP,
		PeerPairedAtMs:        1700000000000,
	})
	if err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}
	if len(savedSnap.Profiles) != 1 {
		t.Fatalf("expected 1 saved profile, got %+v", savedSnap.Profiles)
	}

	snap, err := app.DeleteRemoteProfile(savedSnap.Profiles[0].ID)
	if err != nil {
		t.Fatalf("DeleteRemoteProfile: %v", err)
	}
	if len(snap.Profiles) != 0 {
		t.Fatalf("expected profile deleted, got %+v", snap.Profiles)
	}

	select {
	case req := <-unpairCh:
		if !strings.EqualFold(req.PeerFingerprint, peerHostFP) ||
			req.Room != "room-del" ||
			req.Token != "tok-del" ||
			req.UnpairedAtMs <= 0 {
			t.Fatalf("unexpected UnpairRemotePeerRequest: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected DeleteRemoteProfile to invoke unpairRemotePeerFn asynchronously")
	}
}

func TestCollectSnapshotConsumesPendingUnpairsWithStaleGuard(t *testing.T) {
	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliDir := filepath.Join(tmpDir, "client")

	oldHostFP := strings.Repeat("1", 64)
	oldCliFP := strings.Repeat("2", 64)
	repairedHostFP := strings.Repeat("3", 64)
	repairedCliFP := strings.Repeat("4", 64)

	app := &App{
		stateDirOverride: cliDir,
	}
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		Name:                  "Peer-Unpaired",
		SessionProtocol:       SessionProtocolDirectStream,
		TransportMode:         TransportP2PFirst,
		TunnelServer:          "203.0.113.10:34880",
		TunnelRoom:            "room-old",
		TunnelToken:           "tok-old",
		PeerCertFingerprint:   oldHostFP,
		PeerClientFingerprint: oldCliFP,
		PeerPairedAtMs:        1000,
	}); err != nil {
		t.Fatalf("SaveRemoteProfile old: %v", err)
	}
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		Name:                  "Peer-RePaired",
		SessionProtocol:       SessionProtocolDirectStream,
		TransportMode:         TransportP2PFirst,
		TunnelServer:          "203.0.113.10:34880",
		TunnelRoom:            "room-repaired",
		TunnelToken:           "tok-repaired",
		PeerCertFingerprint:   repairedHostFP,
		PeerClientFingerprint: repairedCliFP,
		PeerPairedAtMs:        3000,
	}); err != nil {
		t.Fatalf("SaveRemoteProfile re-paired: %v", err)
	}

	stub := &redactedPairingPipeStub{
		stateDir: hostDir,
		hostFP:   strings.Repeat("9", 64),
		pendingUnpairs: []tunnel.PendingUnpairRecord{
			{
				ClientFingerprint: oldCliFP,
				HostFingerprint:   oldHostFP,
				DeviceName:        "Peer-Unpaired",
				UnpairedAtMs:      2000,
			},
			{
				ClientFingerprint: repairedCliFP,
				HostFingerprint:   repairedHostFP,
				DeviceName:        "Peer-RePaired",
				UnpairedAtMs:      2000, // stale: paired later at 3000
			},
		},
	}

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-unpair-consume-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, tunnel.NewRedactedStatusPipeHandler(stub))
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()
	app.pipeName = pipeName

	snap, err := app.collectSnapshot(false)
	if err != nil {
		t.Fatalf("collectSnapshot: %v", err)
	}
	if len(snap.PeerUnpairedNames) != 1 || snap.PeerUnpairedNames[0] != "Peer-Unpaired" {
		t.Fatalf("expected PeerUnpairedNames=[Peer-Unpaired], got %+v", snap.PeerUnpairedNames)
	}
	cliSnap, err := app.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot: %v", err)
	}
	if len(cliSnap.Profiles) != 1 || !strings.EqualFold(cliSnap.Profiles[0].PeerCertFingerprint, repairedHostFP) {
		t.Fatalf("expected only re-paired profile kept, got %+v", cliSnap.Profiles)
	}
	if len(stub.ackCalls) != 1 || stub.ackMaxAtMs != 2000 {
		t.Fatalf("expected AckPendingUnpairs called once with max=2000, got ackCalls=%+v max=%d", stub.ackCalls, stub.ackMaxAtMs)
	}
}

func TestProbeRemoteHostsAppliesPeerUnpairedPassiveCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "desktop-probe-unpair-srv",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliDir := filepath.Join(tmpDir, "cli")

	cliID, err := tunnel.LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "Desktop-Client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	hostSvc, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "desktop-unpair-room",
		Token:               "desktop-unpair-tok",
		ServerToken:         "desktop-probe-unpair-srv",
		HostName:            "Remote-Host",
		TargetAddr:          "127.0.0.1:3389",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          true,
		LanPairPort:         -2,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	var lanPort int
	for i := 0; i < 40; i++ {
		if p := hostSvc.BoundLanPairPort(); p > 0 {
			lanPort = p
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	pairSt, err := hostSvc.StartPairing()
	if err != nil {
		t.Fatalf("hostSvc.StartPairing: %v", err)
	}
	pairRes, err := tunnel.PairHost(ctx, tunnel.PairHostRequest{
		IdentityDir:      cliDir,
		DeviceName:       "Desktop-Client",
		DeviceType:       "pc",
		PinCode:          pairSt.PinCode,
		ServerAddr:       srv.Addr().String(),
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		Timeout:          5 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost: %v", err)
	}
	pairedAt := pairRes.PairedAtMs
	if pairedAt <= 0 {
		pairedAt = time.Now().UnixMilli()
	}

	unpairCalls := 0
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-probe-unpair-pipe`,
		stateDirOverride: cliDir,
		unpairRemotePeerFn: func(ctx context.Context, req tunnel.UnpairRemotePeerRequest) (tunnel.UnpairRemotePeerResult, error) {
			unpairCalls++
			return tunnel.UnpairRemotePeerResult{Acked: true}, nil
		},
	}
	savedSnap, err := app.SaveRemoteProfile(RemoteHostProfile{
		Name:                  "Remote-Host",
		SessionProtocol:       SessionProtocolDirectStream,
		TransportMode:         TransportRelayOnly,
		TunnelServer:          srv.Addr().String(),
		TunnelRoom:            "desktop-unpair-room",
		TunnelToken:           "desktop-unpair-tok",
		TunnelServerToken:     "desktop-probe-unpair-srv",
		PeerCertFingerprint:   hostSvc.Fingerprint(),
		PeerClientFingerprint: strings.Repeat("E", 64),
		PeerPairedAtMs:        pairedAt,
	})
	if err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}
	if len(savedSnap.Profiles) != 1 {
		t.Fatalf("expected 1 saved profile, got %+v", savedSnap.Profiles)
	}
	targetID := savedSnap.Profiles[0].ID

	if !hostSvc.UnpinClient(cliID.Fingerprint) {
		t.Fatalf("hostSvc.UnpinClient failed")
	}

	var finalSnap RemoteClientSnapshot
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := app.probeRemoteHostsInternal(targetID, true)
		if err != nil {
			t.Fatalf("probeRemoteHostsInternal: %v", err)
		}
		if len(snap.PeerUnpairedNames) > 0 {
			finalSnap = snap
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if len(finalSnap.PeerUnpairedNames) != 1 || finalSnap.PeerUnpairedNames[0] != "Remote-Host" {
		t.Fatalf("expected PeerUnpairedNames=[Remote-Host], got %+v", finalSnap.PeerUnpairedNames)
	}
	if len(finalSnap.Profiles) != 0 {
		t.Fatalf("expected passively unpaired profile deleted, got %+v", finalSnap.Profiles)
	}
	if unpairCalls != 0 {
		t.Fatalf("expected passive probe cleanup NOT to invoke reverse unpairRemotePeerFn, got %d calls", unpairCalls)
	}
}

func TestSaveRemoteProfilePreservesHostHeadless(t *testing.T) {
	tmpDir := t.TempDir()
	peerHostFP := strings.Repeat("a", 64)
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-headless-save-test-pipe`,
		stateDirOverride: tmpDir,
	}
	saved, err := app.SaveRemoteProfile(RemoteHostProfile{
		Name:                "ldq-sg-2",
		HostOS:              "linux",
		HostHeadless:        true,
		SessionProtocol:     SessionProtocolDirectStream,
		TransportMode:       TransportP2PFirst,
		TunnelServer:        "203.0.113.10:34880",
		TunnelRoom:          "ldq-sg-2-room",
		TunnelToken:         "tok-headless",
		PeerCertFingerprint: peerHostFP,
	})
	if err != nil {
		t.Fatalf("initial SaveRemoteProfile: %v", err)
	}
	if len(saved.Profiles) != 1 || !saved.Profiles[0].HostHeadless {
		t.Fatalf("expected HostHeadless=true on initial save, got %+v", saved.Profiles)
	}

	// Simulate an editor save that renames the profile without resending HostHeadless.
	updated, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:                  saved.Profiles[0].ID,
		Name:                "SG2-Server",
		HostOS:              "linux",
		HostHeadless:        false,
		SessionProtocol:     SessionProtocolDirectStream,
		TransportMode:       TransportRelayOnly,
		TunnelServer:        "203.0.113.10:34880",
		TunnelRoom:          "ldq-sg-2-room",
		TunnelToken:         "tok-headless",
		PeerCertFingerprint: peerHostFP,
	})
	if err != nil {
		t.Fatalf("rename SaveRemoteProfile: %v", err)
	}
	if len(updated.Profiles) != 1 || !updated.Profiles[0].HostHeadless || updated.Profiles[0].Name != "SG2-Server" {
		t.Fatalf("expected HostHeadless preserved across save, got %+v", updated.Profiles)
	}

	// Changing the target room should allow HostHeadless to reset.
	retargeted, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:                  saved.Profiles[0].ID,
		Name:                "Desktop-Host",
		HostOS:              "linux",
		HostHeadless:        false,
		SessionProtocol:     SessionProtocolDirectStream,
		TransportMode:       TransportP2PFirst,
		TunnelServer:        "203.0.113.10:34880",
		TunnelRoom:          "other-desktop-room",
		TunnelToken:         "tok-other",
		PeerCertFingerprint: strings.Repeat("b", 64),
	})
	if err != nil {
		t.Fatalf("retarget SaveRemoteProfile: %v", err)
	}
	if len(retargeted.Profiles) != 1 || retargeted.Profiles[0].HostHeadless {
		t.Fatalf("expected HostHeadless reset on endpoint change, got %+v", retargeted.Profiles)
	}
}
