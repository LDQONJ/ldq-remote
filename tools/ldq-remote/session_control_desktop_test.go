package main

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestHostStatusCacheExcludesSelfAndKeepsExternalControllers(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "host_statuses_cache.json")
	localFP := "AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899"
	selfCtrl := tunnel.RemoteControllerInfo{
		SessionID:   "s-self",
		ClientFP:    "aabbccddeeff0011",
		DeviceName:  "This PC",
		DeviceType:  "pc",
		Protocol:    "stream",
		StartedAtMs: 1700000000000,
	}
	extCtrl := tunnel.RemoteControllerInfo{
		SessionID:   "s-ext",
		ClientFP:    "1122334455667788",
		DeviceName:  "Galaxy Tab S8+",
		DeviceType:  "android",
		Protocol:    "stream",
		StartedAtMs: 1700000005000,
	}
	in := map[string]RemoteHostLiveStatus{
		"h-self-only": {
			ProfileID:         "h-self-only",
			Online:            true,
			Probed:            true,
			Checking:          true,
			LatencyMs:         18,
			ActiveControllers: []tunnel.RemoteControllerInfo{selfCtrl},
		},
		"h-mixed": {
			ProfileID:         "h-mixed",
			Online:            true,
			Probed:            true,
			Checking:          true,
			LatencyMs:         28,
			ActiveControllers: []tunnel.RemoteControllerInfo{selfCtrl, extCtrl},
		},
		"h-offline": {
			ProfileID:         "h-offline",
			Online:            false,
			Probed:            true,
			ActiveControllers: []tunnel.RemoteControllerInfo{extCtrl},
		},
	}
	if err := saveHostStatusesCacheAtomic(cachePath, in, localFP); err != nil {
		t.Fatalf("saveHostStatusesCacheAtomic: %v", err)
	}
	loaded := loadHostStatusesCacheFromPath(cachePath, localFP)
	stSelf, ok := loaded["h-self-only"]
	if !ok {
		t.Fatalf("expected cached status h-self-only")
	}
	if stSelf.Checking {
		t.Fatalf("expected Checking=false after load")
	}
	if len(stSelf.ActiveControllers) != 0 {
		t.Fatalf("expected self controller excluded from disk cache, got %+v", stSelf.ActiveControllers)
	}

	stMixed, ok := loaded["h-mixed"]
	if !ok {
		t.Fatalf("expected cached status h-mixed")
	}
	if len(stMixed.ActiveControllers) != 1 || stMixed.ActiveControllers[0].SessionID != "s-ext" {
		t.Fatalf("expected external controller kept in disk cache, got %+v", stMixed.ActiveControllers)
	}

	if stOff, ok := loaded["h-offline"]; !ok || len(stOff.ActiveControllers) != 0 {
		t.Fatalf("expected offline host ActiveControllers empty, got %+v", stOff.ActiveControllers)
	}

	// Without a valid local fingerprint, disk cache must fail closed and drop controllers.
	loadedNoFP := loadHostStatusesCacheFromPath(cachePath, "")
	if len(loadedNoFP["h-mixed"].ActiveControllers) != 0 {
		t.Fatalf("expected empty ActiveControllers when local fingerprint missing, got %+v", loadedNoFP["h-mixed"].ActiveControllers)
	}

	// Visible controller helper hides self when inactive, preserves all when active.
	visInactive := visibleControllersForDesktopHost([]tunnel.RemoteControllerInfo{selfCtrl, extCtrl}, localFP, false)
	if len(visInactive) != 1 || visInactive[0].SessionID != "s-ext" {
		t.Fatalf("expected inactive visible controllers to drop self, got %+v", visInactive)
	}
	visActive := visibleControllersForDesktopHost([]tunnel.RemoteControllerInfo{selfCtrl, extCtrl}, localFP, true)
	if len(visActive) != 2 {
		t.Fatalf("expected active visible controllers to keep both, got %+v", visActive)
	}
}

func TestFormatDesktopSessionEndedNotice(t *testing.T) {
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonTakenOver, "Galaxy Tab S8+"); got != "当前远控已被 Galaxy Tab S8+ 接管" {
		t.Fatalf("unexpected takeover notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonTakenOver, ""); got != "当前远控已被其他设备接管" {
		t.Fatalf("unexpected anonymous takeover notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonKicked, "WorkPC"); got != "当前远控已被 WorkPC 远程断开" {
		t.Fatalf("unexpected kick notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonKicked, ""); got != "当前远控已被远程断开" {
		t.Fatalf("unexpected anonymous kick notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonConsentRejected, "S22U"); got != "S22U 拒绝了屏幕共享授权" {
		t.Fatalf("unexpected consent_rejected notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonConsentTimeout, "S22U"); got != "等待 S22U 确认屏幕共享超时" {
		t.Fatalf("unexpected consent_timeout notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonHostLocked, "S22U"); got != "S22U 已锁屏，无法启用屏幕共享" {
		t.Fatalf("unexpected host_locked notice: %q", got)
	}
}

func TestColdRestartPreservesExternalControllersAndHidesSelf(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "host-self",
		Name:            "Self Controlled PC",
		SessionProtocol: SessionProtocolDirectStream,
		TransportMode:   TransportP2PFirst,
		TunnelServer:    "127.0.0.1",
		TunnelPort:      34880,
		TunnelRoom:      "room-self",
		TunnelToken:     "tok-self",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile host-self: %v", err)
	}
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "host-ext",
		Name:            "External Controlled PC",
		SessionProtocol: SessionProtocolDirectStream,
		TransportMode:   TransportP2PFirst,
		TunnelServer:    "127.0.0.1",
		TunnelPort:      34880,
		TunnelRoom:      "room-ext",
		TunnelToken:     "tok-ext",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile host-ext: %v", err)
	}

	initSnap, err := app.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot: %v", err)
	}
	normSelfFP := normalizeFingerprintHexDesktop(initSnap.LocalFingerprint)
	if len(normSelfFP) < 16 {
		t.Fatalf("expected valid local fingerprint, got %q", initSnap.LocalFingerprint)
	}
	selfPrefix := normSelfFP[:16]

	app.hostProbeFn = func(ctx context.Context, targets []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
		out := make([]tunnel.HostProbeResult, len(targets))
		for i, tg := range targets {
			switch tg.ProfileID {
			case "host-self":
				out[i] = tunnel.HostProbeResult{
					ProfileID: "host-self",
					Online:    true,
					LatencyMs: 12,
					ActiveControllers: []tunnel.RemoteControllerInfo{
						{
							SessionID:   "s-self",
							ClientFP:    selfPrefix,
							DeviceName:  "Local Desktop",
							DeviceType:  "pc",
							Protocol:    "stream",
							StartedAtMs: 1700000001000,
						},
					},
				}
			case "host-ext":
				out[i] = tunnel.HostProbeResult{
					ProfileID: "host-ext",
					Online:    true,
					LatencyMs: 24,
					ActiveControllers: []tunnel.RemoteControllerInfo{
						{
							SessionID:   "s-ext",
							ClientFP:    "0123456789abcdef",
							DeviceName:  "Galaxy Tab S8+",
							DeviceType:  "tablet",
							Protocol:    "stream",
							StartedAtMs: 1700000002000,
						},
					},
				}
			}
		}
		return out
	}

	probeSnap, err := app.ProbeRemoteHosts()
	if err != nil {
		t.Fatalf("ProbeRemoteHosts: %v", err)
	}
	// When no active local session exists, self controller must not appear even after probe.
	if got := len(probeSnap.HostStatuses["host-self"].ActiveControllers); got != 0 {
		t.Fatalf("expected inactive host-self ActiveControllers hidden, got %+v", probeSnap.HostStatuses["host-self"].ActiveControllers)
	}
	if got := len(probeSnap.HostStatuses["host-ext"].ActiveControllers); got != 1 {
		t.Fatalf("expected host-ext external controller present, got %+v", probeSnap.HostStatuses["host-ext"].ActiveControllers)
	}

	// Simulate active local session where self controller is kept in memory before teardown,
	// then ensure teardownClientSession clears self controller immediately.
	active := &activeClientSession{
		profile: RemoteHostProfile{ID: "host-self"},
	}
	app.hostStateMu.Lock()
	st := app.hostStatuses["host-self"]
	st.ActiveControllers = []tunnel.RemoteControllerInfo{
		{SessionID: "s-self", ClientFP: selfPrefix, DeviceName: "Local Desktop"},
	}
	app.hostStatuses["host-self"] = st
	app.hostStateMu.Unlock()
	app.teardownClientSession(active, false)

	restartedApp := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}
	coldSnap, err := restartedApp.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("restarted GetRemoteClientSnapshot: %v", err)
	}
	if !coldSnap.HostStatuses["host-self"].Online || len(coldSnap.HostStatuses["host-self"].ActiveControllers) != 0 {
		t.Fatalf("expected cold restart host-self online with 0 controllers, got %+v", coldSnap.HostStatuses["host-self"])
	}
	extCtrls := coldSnap.HostStatuses["host-ext"].ActiveControllers
	if len(extCtrls) != 1 || extCtrls[0].SessionID != "s-ext" {
		t.Fatalf("expected cold restart host-ext to keep cached external controller, got %+v", extCtrls)
	}
}

func TestTransientProbeOfflinePreservesControllersWithHealthySharedTunnel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "ctrl-retain-srv",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()

	cliID, err := tunnel.LoadOrCreateIdentity(filepath.Join(tmpDir, "client_identity.json"), "ctrl-retain-cli")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	hostDir := t.TempDir()
	hostSvc, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:   srv.Addr().String(),
		Room:         "ctrl-retain-room",
		Token:        "ctrl-retain-tok",
		ServerToken:  "ctrl-retain-srv",
		TargetAddr:   echoLn.Addr().String(),
		BindIP:       "127.0.0.1",
		StateDir:     hostDir,
		AllowClients: []string{cliID.Fingerprint},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	sess, err := tunnel.StartClient(ctx, tunnel.ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "ctrl-retain-room",
		Token:       "ctrl-retain-tok",
		ServerToken: "ctrl-retain-srv",
		Mode:        tunnel.ModeRelay,
		IdleStandby: true,
		BindIP:      "127.0.0.1",
		IdentityDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer sess.Close()

	profiles := []RemoteHostProfile{
		{
			ID:                  "host-ext",
			Name:                "HUAWEI",
			TransportMode:       TransportP2PFirst,
			TunnelServer:        srv.Addr().String(),
			TunnelRoom:          "ctrl-retain-room",
			TunnelToken:         "ctrl-retain-tok",
			TunnelServerToken:   "ctrl-retain-srv",
			PeerCertFingerprint: hostSvc.Fingerprint(),
		},
	}
	if err := saveRemoteProfilesAtomic(filepath.Join(tmpDir, clientProfilesFileName), profiles); err != nil {
		t.Fatalf("saveRemoteProfilesAtomic: %v", err)
	}

	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
		sharedTunnels: map[string]*sharedTunnelSlot{
			"host-ext": {
				profileID: "host-ext",
				profile:   profiles[0],
				sess:      sess,
			},
		},
	}

	tabCtrl := tunnel.RemoteControllerInfo{
		SessionID:   "s10-tab",
		ClientFP:    "98f0dd3e29444364",
		DeviceName:  "HUAWEI Tab S9 Plus",
		DeviceType:  "android",
		Protocol:    "stream",
		StartedAtMs: 1700000002000,
	}
	probeState := 0
	app.hostProbeFn = func(ctx context.Context, targets []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
		switch probeState {
		case 0:
			return []tunnel.HostProbeResult{{
				ProfileID:         "host-ext",
				Online:            true,
				LatencyMs:         35,
				ActiveControllers: []tunnel.RemoteControllerInfo{tabCtrl},
			}}
		case 1:
			return []tunnel.HostProbeResult{{
				ProfileID: "host-ext",
				Online:    false,
			}}
		default:
			return []tunnel.HostProbeResult{{
				ProfileID:         "host-ext",
				Online:            true,
				LatencyMs:         32,
				ActiveControllers: nil,
			}}
		}
	}

	// Step 1: initial online probe records tablet controller.
	snap1, err := app.ProbeRemoteHosts()
	if err != nil {
		t.Fatalf("ProbeRemoteHosts #1: %v", err)
	}
	if !snap1.HostStatuses["host-ext"].Online || len(snap1.HostStatuses["host-ext"].ActiveControllers) != 1 {
		t.Fatalf("expected online + tablet controller, got %+v", snap1.HostStatuses["host-ext"])
	}

	// Step 2: transient UDP probe timeout (Online=false) while shared tunnel is live
	// MUST preserve Online=true and previous external controller instead of flashing uncontrolled.
	app.hostStateMu.Lock()
	app.hostProbeAt = time.Time{}
	app.hostStateMu.Unlock()
	probeState = 1
	snap2, err := app.ProbeRemoteHosts()
	if err != nil {
		t.Fatalf("ProbeRemoteHosts #2: %v", err)
	}
	st2 := snap2.HostStatuses["host-ext"]
	if !st2.Online || len(st2.ActiveControllers) != 1 || st2.ActiveControllers[0].SessionID != tabCtrl.SessionID {
		t.Fatalf("expected transient probe failure to preserve tablet controller with live shared tunnel, got %+v", st2)
	}
	snap2FromSnapshot, err := app.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot #2: %v", err)
	}
	st2Snap := snap2FromSnapshot.HostStatuses["host-ext"]
	if !st2Snap.Online || len(st2Snap.ActiveControllers) != 1 || st2Snap.ActiveControllers[0].SessionID != tabCtrl.SessionID {
		t.Fatalf("expected snapshotHostStatuses to keep tablet controller, got %+v", st2Snap)
	}

	// Step 3: genuine online reply with empty ActiveControllers clears controller immediately.
	app.hostStateMu.Lock()
	app.hostProbeAt = time.Time{}
	app.hostStateMu.Unlock()
	probeState = 2
	snap3, err := app.ProbeRemoteHosts()
	if err != nil {
		t.Fatalf("ProbeRemoteHosts #3: %v", err)
	}
	st3 := snap3.HostStatuses["host-ext"]
	if !st3.Online || len(st3.ActiveControllers) != 0 {
		t.Fatalf("expected online reply without controllers to clear tablet controller, got %+v", st3)
	}
}

func TestIncomingActiveControllerKeepsProfileOnlineWhenProbeFails(t *testing.T) {
	dir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = dir

	peerHostFP := strings.Repeat("E4", 32)
	peerCliFP := strings.Repeat("46", 32)
	prof := RemoteHostProfile{
		ID:                  "pc-huawei",
		Name:                "HUAWEI",
		TransportMode:       "tunnel",
		TunnelRoom:          "win-pc",
		TunnelToken:         "tok",
		PeerCertFingerprint: peerHostFP,
		// PeerClientFingerprint intentionally omitted (matches real Mac profile data) so matching falls back via authorizedClients.
	}
	if err := saveRemoteProfilesAtomic(filepath.Join(dir, clientProfilesFileName), []RemoteHostProfile{prof}); err != nil {
		t.Fatalf("saveRemoteProfilesAtomic: %v", err)
	}

	app.hostProbeFn = func(context.Context, []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
		return []tunnel.HostProbeResult{{
			ProfileID: "pc-huawei",
			Online:    false,
			Error:     "probe timeout",
		}}
	}

	// Simulate HUAWEI actively remote-controlling this Mac.
	app.updateLocalIncomingHostState(
		[]tunnel.RemoteControllerInfo{{
			SessionID:  "s1-in",
			ClientFP:   strings.ToLower(peerCliFP[:16]),
			DeviceName: "HUAWEI",
			DeviceType: "pc",
			HostOS:     "windows",
			Protocol:   "stream",
		}},
		[]tunnel.AuthorizedClientInfo{{
			Fingerprint:         peerCliFP,
			PeerHostFingerprint: peerHostFP,
		}},
	)

	snap1, err := app.ProbeRemoteHosts()
	if err != nil {
		t.Fatalf("ProbeRemoteHosts: %v", err)
	}
	if !snap1.HostStatuses["pc-huawei"].Online {
		t.Fatalf("expected profile actively controlling local host to stay online despite probe timeout, got %+v", snap1.HostStatuses["pc-huawei"])
	}

	// Clearing incoming active controllers allows subsequent offline probes to show offline again.
	app.clearLocalIncomingHostState()
	app.hostStateMu.Lock()
	app.hostProbeAt = time.Time{}
	app.hostStateMu.Unlock()

	snap2, err := app.ProbeRemoteHosts()
	if err != nil {
		t.Fatalf("ProbeRemoteHosts #2: %v", err)
	}
	if snap2.HostStatuses["pc-huawei"].Online {
		t.Fatalf("expected profile to turn offline once incoming controller disconnects and probe fails, got %+v", snap2.HostStatuses["pc-huawei"])
	}
}
