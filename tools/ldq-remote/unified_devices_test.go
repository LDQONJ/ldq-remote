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
	stateDir string
	hostFP   string
	pairing  tunnel.PairingStatusReply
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
				Pairing: &pCopy,
			},
		}
	case tunnel.PipeActionGetPairing:
		pCopy := s.pairing
		return tunnel.PipeResponse{OK: true, Pairing: &pCopy}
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
