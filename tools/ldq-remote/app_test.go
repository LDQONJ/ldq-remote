package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestBuildServiceInstallCLIArgs(t *testing.T) {
	cfg := tunnel.ServiceConfig{
		ServerAddr:       "203.0.113.10:34880",
		Room:             "win-pc",
		Token:            "myToken123",
		TargetAddr:       "127.0.0.1:3389",
		StreamTargetAddr: "127.0.0.1:34890",
		BindIP:           "auto",
		UseUPnP:          true,
		StateDir:         t.TempDir(),
		AllowClients:     []string{"98f0dd3e29444364bc48ef28b4515334e33ede8d3252eef3c5b2900f98f45f04"},
		StrictMTLS:       true,
		AutoPinClients:   true,
		DelayedAutoStart: true,
	}

	args, err := BuildServiceInstallCLIArgs(cfg)
	if err != nil {
		t.Fatalf("BuildServiceInstallCLIArgs: %v", err)
	}
	joined := strings.Join(args, " ")
	for _, needle := range []string{
		"service install",
		"-vdd=false",
		"-start=true",
		"-delayed=true",
		"-server=203.0.113.10:34880",
		"-room=win-pc",
		"-strict-mtls=true",
		"-allow-client=98F0DD3E29444364BC48EF28B4515334E33EDE8D3252EEF3C5B2900F98F45F04",
	} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("expected %q in CLI args %q", needle, joined)
		}
	}
}

type mockPipeHandler struct {
	mu                sync.Mutex
	cfg               tunnel.ServiceConfig
	clients           []tunnel.AuthorizedClientRecord
	pairing           *tunnel.PairingManager
	reloads           int
	extendPlacement   string
	extendActive      *tunnel.ExtendActiveSessionInfo
	remoteControlled  bool
	activeControllers []tunnel.RemoteControllerInfo
}

func (m *mockPipeHandler) ensurePairing() {
	if m.pairing == nil {
		m.pairing = tunnel.NewPairingManager()
	}
}

func (m *mockPipeHandler) HandleControlPipeRequest(req tunnel.PipeRequest) tunnel.PipeResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensurePairing()
	switch req.Action {
	case tunnel.PipeActionGetStatus, tunnel.PipeActionPing:
		return tunnel.PipeResponse{OK: true, Status: m.statusLocked()}
	case tunnel.PipeActionApplyConfig:
		if req.Config == nil {
			return tunnel.PipeResponse{OK: false, Error: "missing config"}
		}
		next := *req.Config
		if req.PreserveEmptyToken && strings.TrimSpace(next.Token) == "" {
			next.Token = m.cfg.Token
		}
		if req.PreserveEmptyServerToken && strings.TrimSpace(next.ServerToken) == "" {
			next.ServerToken = m.cfg.ServerToken
		}
		m.cfg = next
		m.reloads++
		return tunnel.PipeResponse{OK: true, Status: m.statusLocked()}
	case tunnel.PipeActionUnpinClient:
		target := tunnel.NormalizeFingerprint(req.Fingerprint)
		var out []tunnel.AuthorizedClientRecord
		for _, rec := range m.clients {
			if rec.Fingerprint != target {
				out = append(out, rec)
			}
		}
		m.clients = out
		return tunnel.PipeResponse{OK: true, Status: m.statusLocked()}
	case tunnel.PipeActionRenameClient:
		target := tunnel.NormalizeFingerprint(req.Fingerprint)
		for i := range m.clients {
			if m.clients[i].Fingerprint == target {
				m.clients[i].Name = req.ClientName
				if req.UpdateDeviceType {
					m.clients[i].DeviceType = tunnel.NormalizeDeviceType(req.ClientDeviceType)
				}
			}
		}
		return tunnel.PipeResponse{OK: true, Status: m.statusLocked()}
	case tunnel.PipeActionStartPairing:
		st, err := m.pairing.Start(tunnel.PairingStartOptions{
			HostName:        "Test-PC",
			ServerAddr:      m.cfg.ServerAddr,
			Room:            m.cfg.Room,
			Token:           m.cfg.Token,
			HostFingerprint: strings.Repeat("E", 64),
			LocalAddrs:      []string{"192.168.1.5:50000"},
		})
		if err != nil {
			return tunnel.PipeResponse{OK: false, Error: err.Error()}
		}
		return tunnel.PipeResponse{OK: true, Pairing: &st, Status: m.statusLocked()}
	case tunnel.PipeActionGetPairing:
		st := m.pairing.Status()
		return tunnel.PipeResponse{OK: true, Pairing: &st}
	case tunnel.PipeActionCancelPairing:
		st := m.pairing.Cancel()
		return tunnel.PipeResponse{OK: true, Pairing: &st}
	case tunnel.PipeActionRestartHost:
		m.reloads++
		return tunnel.PipeResponse{OK: true, Status: m.statusLocked()}
	case tunnel.PipeActionExtendStatus:
		ext := m.extendStatusLocked()
		return tunnel.PipeResponse{OK: true, Extend: ext}
	case tunnel.PipeActionExtendConnect:
		if m.remoteControlled {
			return tunnel.PipeResponse{OK: false, Error: tunnel.ErrExtendBlockedByRemoteControl}
		}
		fp := tunnel.NormalizeFingerprint(req.Fingerprint)
		place := tunnel.NormalizeExtendPlacement(req.ExtendPlacement)
		m.extendPlacement = place
		m.extendActive = &tunnel.ExtendActiveSessionInfo{
			SessionID:    "mock-ext-1",
			DeviceFP:     fp,
			DeviceName:   "Galaxy Tab S8+",
			NativeWidth:  2800,
			NativeHeight: 1752,
			Options: tunnel.ExtendDisplayOptions{
				Width:        2800,
				Height:       1752,
				FPS:          60,
				BitrateMbps:  14,
				ScalePercent: 150,
				Orientation:  "landscape",
				Placement:    place,
				NativeMode:   true,
			},
			State:       "connected",
			UpdatedAtMs: time.Now().UnixMilli(),
		}
		ext := m.extendStatusLocked()
		return tunnel.PipeResponse{OK: true, Extend: ext}
	case tunnel.PipeActionExtendUpdate:
		if req.ExtendPlacement != "" {
			m.extendPlacement = tunnel.NormalizeExtendPlacement(req.ExtendPlacement)
		}
		if m.extendActive != nil && req.ExtendOptions != nil {
			if req.ExtendOptions.Placement != "" {
				m.extendActive.Options.Placement = tunnel.NormalizeExtendPlacement(req.ExtendOptions.Placement)
				m.extendPlacement = m.extendActive.Options.Placement
			}
			if req.ExtendOptions.ScalePercent > 0 {
				m.extendActive.Options.ScalePercent = req.ExtendOptions.ScalePercent
			}
			if req.ExtendOptions.FPS > 0 {
				m.extendActive.Options.FPS = req.ExtendOptions.FPS
			}
			if req.ExtendOptions.BitrateMbps > 0 {
				m.extendActive.Options.BitrateMbps = req.ExtendOptions.BitrateMbps
			}
			if req.ExtendOptions.Orientation != "" {
				m.extendActive.Options.Orientation = req.ExtendOptions.Orientation
			}
			if req.ExtendOptions.Width > 0 && req.ExtendOptions.Height > 0 {
				m.extendActive.Options.Width = req.ExtendOptions.Width
				m.extendActive.Options.Height = req.ExtendOptions.Height
			}
		}
		ext := m.extendStatusLocked()
		return tunnel.PipeResponse{OK: true, Extend: ext}
	case tunnel.PipeActionExtendDisconnect:
		m.extendActive = nil
		ext := m.extendStatusLocked()
		return tunnel.PipeResponse{OK: true, Extend: ext}
	case tunnel.PipeActionKickController:
		targetSID := strings.TrimSpace(req.SessionID)
		if targetSID == "" || targetSID == "*" {
			m.activeControllers = nil
			m.remoteControlled = false
		} else {
			kept := make([]tunnel.RemoteControllerInfo, 0, len(m.activeControllers))
			for _, ctrl := range m.activeControllers {
				if ctrl.SessionID != targetSID {
					kept = append(kept, ctrl)
				}
			}
			m.activeControllers = kept
			m.remoteControlled = len(kept) > 0
		}
		return tunnel.PipeResponse{OK: true, Status: m.statusLocked()}
	default:
		return tunnel.PipeResponse{OK: false, Error: "unsupported"}
	}
}

func (m *mockPipeHandler) extendStatusLocked() *tunnel.ExtendDisplayStatusReply {
	place := m.extendPlacement
	if place == "" {
		place = "right"
	}
	devs := make([]tunnel.ExtendDeviceInfo, 0, len(m.clients))
	for _, rec := range m.clients {
		devs = append(devs, tunnel.ExtendDeviceInfo{
			Fingerprint:      rec.Fingerprint,
			ShortFingerprint: tunnel.ShortFingerprint(rec.Fingerprint),
			Name:             rec.Name,
			ScreenWidth:      2800,
			ScreenHeight:     1752,
			Transport:        "lan",
			Online:           true,
			Connected:        m.extendActive != nil && m.extendActive.DeviceFP == rec.Fingerprint,
		})
	}
	return &tunnel.ExtendDisplayStatusReply{
		VDDInstalled:     true,
		VDDDetail:        "mock-vdd",
		RemoteControlled: m.remoteControlled,
		Placement:        place,
		Devices:          devs,
		Active:           m.extendActive,
	}
}

func (m *mockPipeHandler) statusLocked() *tunnel.PipeStatusReply {
	clients := make([]tunnel.AuthorizedClientInfo, 0, len(m.clients))
	for _, rec := range m.clients {
		clients = append(clients, tunnel.AuthorizedClientInfo{
			Fingerprint:         rec.Fingerprint,
			ShortFingerprint:    tunnel.ShortFingerprint(rec.Fingerprint),
			Name:                rec.Name,
			DeviceType:          tunnel.NormalizeDeviceType(rec.DeviceType),
			EffectiveDeviceType: tunnel.ResolveClientDeviceType(rec.Name, rec.DeviceType),
			PairedAtMs:          rec.PairedAtMs,
			Source:              "pinned",
		})
	}
	return &tunnel.PipeStatusReply{
		PipeReachable:     true,
		ServiceRunning:    true,
		HostRunning:       true,
		RemoteControlled:  m.remoteControlled,
		ActiveControllers: append([]tunnel.RemoteControllerInfo(nil), m.activeControllers...),
		ActiveSessionID:   1,
		HostName:          "Test-PC",
		StateDir:          m.cfg.StateDir,
		ConfigPath:        tunnel.ServiceConfigPath(m.cfg.StateDir),
		Config:            m.cfg,
		AuthorizedClients: clients,
		ExtendDisplay:     m.extendStatusLocked(),
	}
}

func TestAppApplyConfigAndRemoveClientOverPipe(t *testing.T) {
	dir := t.TempDir()
	fp := "98F0DD3E29444364BC48EF28B4515334E33EDE8D3252EEF3C5B2900F98F45F04"
	handler := &mockPipeHandler{
		cfg: tunnel.ServiceConfig{
			ServerAddr:       "127.0.0.1:34880",
			Room:             "win-pc",
			Token:            "test-tok",
			TargetAddr:       "127.0.0.1:3389",
			StreamTargetAddr: "127.0.0.1:34890",
			BindIP:           "auto",
			StateDir:         dir,
		},
		clients: []tunnel.AuthorizedClientRecord{{Fingerprint: fp, Name: "Old Name", PairedAtMs: 1234}},
	}

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-desktop-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, handler)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()

	app := &App{pipeName: pipeName}
	snap, err := app.GetDashboard()
	if err != nil {
		t.Fatalf("GetDashboard: %v", err)
	}
	if !snap.PipeConnected || snap.Config.Room != "win-pc" {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}

	// Rename client over pipe.
	renamedSnap, err := app.RenameClient(fp, "Xiaomi Pad 7")
	if err != nil {
		t.Fatalf("RenameClient: %v", err)
	}
	if len(renamedSnap.AuthorizedClients) != 1 || renamedSnap.AuthorizedClients[0].Name != "Xiaomi Pad 7" {
		t.Fatalf("expected renamed client, got %+v", renamedSnap.AuthorizedClients)
	}

	// Update device metadata including explicit deviceType override.
	typedSnap, err := app.UpdateClientMeta(fp, "华为笔记本", "pc")
	if err != nil {
		t.Fatalf("UpdateClientMeta: %v", err)
	}
	if typedSnap.AuthorizedClients[0].DeviceType != "pc" || typedSnap.AuthorizedClients[0].EffectiveDeviceType != "pc" {
		t.Fatalf("expected explicit deviceType=pc, got %+v", typedSnap.AuthorizedClients[0])
	}

	// Start/status/cancel pairing & QR DataURL encoding.
	pairRes, err := app.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	if !pairRes.Status.Active || !tunnel.IsValidPinCode(pairRes.Status.PinCode) || !strings.HasPrefix(pairRes.QRDataURL, "data:image/png;base64,") {
		t.Fatalf("unexpected StartPairing result: active=%v pin=%q qrLen=%d",
			pairRes.Status.Active, pairRes.Status.PinCode, len(pairRes.QRDataURL))
	}
	if !strings.Contains(tunnel.CompactPairURI(pairRes.Status.URI), "v=2") {
		t.Fatalf("expected compact v=2 URI support for QR encoding, got %q", pairRes.Status.URI)
	}
	if _, cancelErr := app.CancelPairing(); cancelErr != nil {
		t.Fatalf("CancelPairing: %v", cancelErr)
	}

	nextCfg := snap.Config
	nextCfg.Room = "lab-workstation"
	nextCfg.StrictMTLS = true
	res, err := app.ApplyConfig(nextCfg)
	if err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if res.Method != "pipe" || res.Snapshot.Config.Room != "lab-workstation" || !res.Snapshot.Config.StrictMTLS {
		t.Fatalf("unexpected ApplyConfig result: %+v", res)
	}

	afterRemove, err := app.RemoveClient(fp)
	if err != nil {
		t.Fatalf("RemoveClient: %v", err)
	}
	if len(afterRemove.AuthorizedClients) != 0 {
		t.Fatalf("expected 0 authorized clients after remove, got %+v", afterRemove.AuthorizedClients)
	}
}

func TestGetDashboardRealEnvironment(t *testing.T) {
	app := NewApp()
	snap, err := app.GetDashboard()
	if err != nil {
		t.Fatalf("GetDashboard failed: %v", err)
	}
	if snap.Config.Room == "" || snap.StateDir == "" || snap.HostArch == "" {
		t.Fatalf("expected resolved default/installed room, stateDir and hostArch, got room=%q stateDir=%q arch=%q", snap.Config.Room, snap.StateDir, snap.HostArch)
	}
	t.Logf("arch=%s serviceInstalled=%v running=%v pipe=%v hostFP=%s clients=%d nics=%d vdd=%v",
		snap.HostArch, snap.ServiceInstalled, snap.ServiceRunning, snap.PipeConnected,
		snap.HostShortFP, len(snap.AuthorizedClients), len(snap.NetworkInterfaces), snap.VDDInstalled)
}

func TestGetRemoteClientSnapshotUsesLightweightMetaWithoutNICScan(t *testing.T) {
	dir := t.TempDir()
	handler := &mockPipeHandler{
		cfg: tunnel.ServiceConfig{
			ServerAddr: "127.0.0.1:34880",
			Room:       "win-pc",
			Token:      "tok",
			StateDir:   dir,
		},
	}
	pipeName := fmt.Sprintf(`\\.\pipe\ldq-desktop-light-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, handler)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()

	app := NewApp()
	app.pipeName = pipeName
	app.stateDirOverride = dir

	snap1, err := app.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot #1: %v", err)
	}
	if snap1.SuggestedServer != "127.0.0.1:34880" || snap1.LocalFingerprint == "" {
		t.Fatalf("unexpected snapshot: %+v", snap1)
	}
	app.nicCacheMu.Lock()
	nicCheckedAt := app.nicCacheAt
	app.nicCacheMu.Unlock()
	if !nicCheckedAt.IsZero() {
		t.Fatalf("expected GetRemoteClientSnapshot NOT to trigger NIC scan, got nicCacheAt=%v", nicCheckedAt)
	}

	// Second call within cache window should reuse identity cache and service meta cache cleanly.
	snap2, err := app.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot #2: %v", err)
	}
	if snap2.LocalFingerprint != snap1.LocalFingerprint || snap2.SuggestedServer != snap1.SuggestedServer {
		t.Fatalf("expected consistent cached metadata, got %+v vs %+v", snap2, snap1)
	}
}

func TestFindRenamedDesktopCompanionBinaries(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 环境预构建 .exe 随行组件")
	}
	svcExe := FindTunnelBinaryPath()
	if !strings.HasSuffix(strings.ToLower(svcExe), "ldq-remote-service.exe") {
		t.Fatalf("expected FindTunnelBinaryPath to resolve ldq-remote-service.exe, got %q", svcExe)
	}
	viewerExe := FindViewerBinaryPath()
	if !strings.HasSuffix(strings.ToLower(viewerExe), "ldq-remote-viewer.exe") {
		t.Fatalf("expected FindViewerBinaryPath to resolve ldq-remote-viewer.exe, got %q", viewerExe)
	}
}

func TestServiceBinaryRepairDetectionAndConfig(t *testing.T) {
	svcExe := FindTunnelBinaryPath()
	if svcExe == "" {
		tmpSvcDir := t.TempDir()
		svcExe = filepath.Join(tmpSvcDir, "ldq-remote-service")
		if err := os.WriteFile(svcExe, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatalf("write dummy service binary: %v", err)
		}
	}
	validCmd := fmt.Sprintf(`"%s" service run -server=127.0.0.1:34880 -room=arm`, svcExe)
	if serviceBinaryNeedsRepair(validCmd) {
		t.Fatalf("did not expect existing service binary command %q to need repair", validCmd)
	}

	dir := t.TempDir()
	guiExe := filepath.Join(dir, "ldq-remote.exe")
	if err := os.WriteFile(guiExe, []byte("MZ"), 0o755); err != nil {
		t.Fatalf("write dummy gui exe: %v", err)
	}
	brokenGUICmd := fmt.Sprintf(`"%s" service run -server=relay.example:34880 -room=ldq-arm -state-dir="%s" -token=secretTok -allow-client=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`, guiExe, dir)
	if !serviceBinaryNeedsRepair(brokenGUICmd) {
		t.Fatalf("expected GUI binary command %q to be flagged for repair", brokenGUICmd)
	}
	if !serviceBinaryNeedsRepair(`"C:\nonexistent\ldq-remote-service.exe" service run -server=1.2.3.4:34880`) {
		t.Fatalf("expected missing service exe to be flagged for repair")
	}

	cfg, ok := buildRepairServiceConfig(tunnel.ServiceStatusInfo{
		Installed:  true,
		Name:       tunnel.ServiceName,
		StartType:  "开机延迟自动启动",
		BinaryPath: brokenGUICmd,
	})
	if !ok {
		t.Fatalf("expected buildRepairServiceConfig to succeed")
	}
	if cfg.ServerAddr != "relay.example:34880" || cfg.Room != "ldq-arm" || !cfg.DelayedAutoStart || cfg.Token != "secretTok" {
		t.Fatalf("unexpected repaired config: %+v", cfg)
	}
}

func TestBuildRDPFileContentSmartSizingForFixedResolution(t *testing.T) {
	fixedBody := BuildRDPFileContent(RemoteHostProfile{
		Width:             1920,
		Height:            1080,
		DynamicResolution: true,
	}, "127.0.0.1", 3389)
	if !strings.Contains(fixedBody, "smart sizing:i:1") {
		t.Fatalf("expected fixed-resolution RDP profile to enable smart sizing, got:\n%s", fixedBody)
	}

	dynamicBody := BuildRDPFileContent(RemoteHostProfile{
		Width:             0,
		Height:            0,
		DynamicResolution: true,
	}, "127.0.0.1", 3389)
	if !strings.Contains(dynamicBody, "smart sizing:i:0") {
		t.Fatalf("expected dynamic follow-window RDP profile to disable smart sizing, got:\n%s", dynamicBody)
	}
}

func TestBuildServiceInstallCLIArgsOmitsSecrets(t *testing.T) {
	cfg := tunnel.ServiceConfig{
		ServerAddr:       "203.0.113.10:34880",
		Room:             "win-pc",
		Token:            "super-secret-room-token",
		ServerToken:      "super-secret-srv-token",
		TargetAddr:       "127.0.0.1:3389",
		StreamTargetAddr: "127.0.0.1:34890",
		BindIP:           "auto",
		StateDir:         t.TempDir(),
	}
	args, err := BuildServiceInstallCLIArgs(cfg)
	if err != nil {
		t.Fatalf("BuildServiceInstallCLIArgs: %v", err)
	}
	joined := strings.Join(args, " ")
	for _, secret := range []string{"-token=", "-server-token=", "super-secret-room-token", "super-secret-srv-token"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("expected CLI args to omit secret %q, got %q", secret, joined)
		}
	}
}

func TestRedactedStatusPipePreservesTokenAndPairingCache(t *testing.T) {
	dir := t.TempDir()
	handler := &mockPipeHandler{
		cfg: tunnel.ServiceConfig{
			ServerAddr:       "127.0.0.1:34880",
			Room:             "win-pc",
			Token:            "keep-me-room",
			ServerToken:      "keep-me-srv",
			TargetAddr:       "127.0.0.1:3389",
			StreamTargetAddr: "127.0.0.1:34890",
			BindIP:           "auto",
			StateDir:         dir,
		},
	}

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-redacted-app-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, handler)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()

	app := &App{pipeName: pipeName}
	app.recordRedactedSecretFlags(true, true, true)
	preserveTok, preserveSrv := app.resolvePreserveEmptyFlags(tunnel.ServiceConfig{Room: "win-updated"})
	if !preserveTok || !preserveSrv {
		t.Fatalf("expected preserve flags true when tokens are redacted & blank, got tok=%v srv=%v", preserveTok, preserveSrv)
	}
	preserveNewTok, _ := app.resolvePreserveEmptyFlags(tunnel.ServiceConfig{Token: "brand-new"})
	if preserveNewTok {
		t.Fatalf("expected preserveTok=false when user supplied explicit new token")
	}

	// Simulate redacted config coming back from status pipe with empty token fields:
	_, err = app.ApplyConfig(tunnel.ServiceConfig{
		ServerAddr: "127.0.0.1:34880",
		Room:       "win-updated",
		StateDir:   dir,
	})
	if err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	handler.mu.Lock()
	keptTok, keptSrv := handler.cfg.Token, handler.cfg.ServerToken
	handler.mu.Unlock()
	if keptTok != "keep-me-room" || keptSrv != "keep-me-srv" {
		t.Fatalf("expected empty redacted tokens preserved on service apply, got tok=%q srv=%q", keptTok, keptSrv)
	}

	// Verify pairing credential caching preserves PinCode/URI across redacted status polls while active.
	st := &tunnel.PairingStatusReply{
		Active:           true,
		PinCode:          "K7M3P9WQ2R",
		FormattedPinCode: "K7M3P-9WQ2R",
		URI:              "ldq://pair?v=2&r=win-pc",
	}
	app.cachePairingStatus(st, "data:image/png;base64,AAA")
	merged := app.mergeCachedPairing(&tunnel.PairingStatusReply{Active: true, RemainingSec: 120})
	if merged.PinCode != "K7M3P9WQ2R" || merged.URI != "ldq://pair?v=2&r=win-pc" {
		t.Fatalf("expected active pairing credentials restored from cache, got %+v", merged)
	}
	cleared := app.mergeCachedPairing(&tunnel.PairingStatusReply{Active: false, Consumed: true})
	if cleared.PinCode != "" || app.cachedQRDataURLFor(*cleared) != "" {
		t.Fatalf("expected cache cleared after consumed pairing, got %+v", cleared)
	}

	// Clearing room on ApplyConfig auto-generates "<host>-<fp[:8]>" and preserves redacted tokens.
	if _, err := app.ApplyConfig(tunnel.ServiceConfig{
		ServerAddr: "127.0.0.1:34880",
		Room:       "",
		StateDir:   dir,
	}); err != nil {
		t.Fatalf("ApplyConfig(empty room): %v", err)
	}
	handler.mu.Lock()
	autoRoom := handler.cfg.Room
	handler.mu.Unlock()
	id, err := tunnel.LoadOrCreateIdentity(tunnel.HostIdentityFilePath(dir), "ldq-rdp-host")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	wantSuffix := "-" + strings.ToLower(id.Fingerprint[:8])
	if autoRoom == "" || autoRoom == "win-pc" || !strings.HasSuffix(autoRoom, wantSuffix) {
		t.Fatalf("expected ApplyConfig empty room to auto-generate <host>%s, got %q", wantSuffix, autoRoom)
	}
}

func TestExtendDisplayDesktopAppFlow(t *testing.T) {
	origRemoteFn := desktopRemoteSessionFn
	desktopRemoteSessionFn = func() bool { return false }
	defer func() { desktopRemoteSessionFn = origRemoteFn }()

	dir := t.TempDir()
	fp := "98F0DD3E29444364BC48EF28B4515334E33EDE8D3252EEF3C5B2900F98F45F04"
	handler := &mockPipeHandler{
		cfg: tunnel.ServiceConfig{
			ServerAddr: "127.0.0.1:34880",
			Room:       "win-ext-pc",
			Token:      "ext-tok",
			StateDir:   dir,
		},
		clients: []tunnel.AuthorizedClientRecord{{Fingerprint: fp, Name: "Galaxy Tab S8+ WLAN", PairedAtMs: 1234}},
	}

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-extend-app-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, tunnel.NewRedactedStatusPipeHandler(handler))
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()

	app := &App{pipeName: pipeName}
	st0, err := app.GetExtendDisplayStatus()
	if err != nil {
		t.Fatalf("GetExtendDisplayStatus: %v", err)
	}
	if !st0.VDDInstalled || len(st0.Devices) != 1 || st0.Active != nil {
		t.Fatalf("unexpected initial extend status: %+v", st0)
	}

	st1, err := app.ConnectExtendDisplay(fp, "left")
	if err != nil {
		t.Fatalf("ConnectExtendDisplay: %v", err)
	}
	if st1.Active == nil || st1.Active.DeviceFP != fp || st1.Active.Options.Placement != "left" {
		t.Fatalf("unexpected connected extend status: %+v", st1)
	}

	st2, err := app.UpdateExtendDisplay(tunnel.ExtendDisplayOptions{
		ScalePercent: 175,
		FPS:          90,
		BitrateMbps:  30,
		Placement:    "top",
	})
	if err != nil {
		t.Fatalf("UpdateExtendDisplay: %v", err)
	}
	if st2.Active == nil || st2.Active.Options.ScalePercent != 175 || st2.Active.Options.FPS != 90 || st2.Active.Options.Placement != "top" {
		t.Fatalf("unexpected updated extend status: %+v", st2)
	}

	snap, err := app.collectSnapshot(false)
	if err != nil {
		t.Fatalf("collectSnapshot: %v", err)
	}
	if snap.ExtendDisplay == nil || snap.ExtendDisplay.Active == nil || snap.ExtendDisplay.Active.Options.ScalePercent != 175 {
		t.Fatalf("expected ExtendDisplay populated in DashboardSnapshot, got %+v", snap.ExtendDisplay)
	}

	st3, err := app.DisconnectExtendDisplay()
	if err != nil {
		t.Fatalf("DisconnectExtendDisplay: %v", err)
	}
	if st3.Active != nil {
		t.Fatalf("expected active extend session cleared on disconnect, got %+v", st3.Active)
	}
}

func TestResolvePreserveEmptyRelayAddrsAndConfigRedaction(t *testing.T) {
	app := &App{}
	// Simulate receiving a redacted service snapshot from pipe:
	// relay1 had secret (redacted -> TokenConfigured=true, Token=""),
	// relay2 had no secret (TokenConfigured=false, Token="").
	app.recordRedactedSecretFlags(true, true, true)
	app.recordRedactedRelayFlags(true, []tunnel.RelayServerEntry{
		{Addr: "relay1.example.com:34880", TokenConfigured: true},
		{Addr: "relay2.example.com:34880", TokenConfigured: false},
	})

	// Saving untouched relay1 (empty token, TokenConfigured=true) preserves relay1's secret,
	// adding new relay3 with empty token does not mark it for preservation, and
	// modifying relay4 (non-empty token) keeps its new explicit token.
	nextCfg := tunnel.ServiceConfig{
		RelayServers: []tunnel.RelayServerEntry{
			{Addr: "relay1.example.com:34880", Token: "", TokenConfigured: true},
			{Addr: "relay2.example.com:34880", Token: "", TokenConfigured: false},
			{Addr: "relay3.example.com:34880", Token: "", TokenConfigured: false},
			{Addr: "relay4.example.com:34880", Token: "new-explicit", TokenConfigured: false},
		},
	}
	preserveAddrs := app.resolvePreserveEmptyRelayAddrs(nextCfg)
	if len(preserveAddrs) != 1 || preserveAddrs[0] != "relay1.example.com:34880" {
		t.Fatalf("expected only relay1 in preserveAddrs, got %v", preserveAddrs)
	}

	existing := tunnel.ServiceConfig{
		Token: "existing-room-tok",
		RelayServers: []tunnel.RelayServerEntry{
			{Addr: "relay1.example.com:34880", Token: "stored-secret-1"},
			{Addr: "relay2.example.com:34880", Token: ""},
		},
	}
	tunnel.PreserveRedactedConfigSecrets(&nextCfg, existing, true, false, preserveAddrs)
	merged := nextCfg
	if merged.Token != "existing-room-tok" {
		t.Fatalf("expected room token preserved, got %q", merged.Token)
	}
	if len(merged.RelayServers) != 4 ||
		merged.RelayServers[0].Token != "stored-secret-1" ||
		merged.RelayServers[1].Token != "" ||
		merged.RelayServers[2].Token != "" ||
		merged.RelayServers[3].Token != "new-explicit" {
		t.Fatalf("unexpected merged RelayServers after preservation: %+v", merged.RelayServers)
	}
}

func TestExtendDisplayBlockedWhenRemoteControlled(t *testing.T) {
	dir := t.TempDir()
	fp := "98F0DD3E29444364BC48EF28B4515334E33EDE8D3252EEF3C5B2900F98F45F04"
	handler := &mockPipeHandler{
		cfg: tunnel.ServiceConfig{
			ServerAddr: "127.0.0.1:34880",
			Room:       "win-rc-pc",
			Token:      "ext-tok",
			StateDir:   dir,
		},
		clients:          []tunnel.AuthorizedClientRecord{{Fingerprint: fp, Name: "Tab S9", PairedAtMs: 1234}},
		remoteControlled: true,
	}

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-extend-rc-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, tunnel.NewRedactedStatusPipeHandler(handler))
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()

	app := &App{pipeName: pipeName}
	snap, err := app.collectSnapshot(false)
	if err != nil {
		t.Fatalf("collectSnapshot: %v", err)
	}
	if !snap.RemoteControlled || snap.ExtendDisplay == nil || !snap.ExtendDisplay.RemoteControlled {
		t.Fatalf("expected RemoteControlled=true in snapshot and extend status, got snap=%v ext=%+v",
			snap.RemoteControlled, snap.ExtendDisplay)
	}

	extSt, err := app.GetExtendDisplayStatus()
	if err != nil {
		t.Fatalf("GetExtendDisplayStatus: %v", err)
	}
	if !extSt.RemoteControlled {
		t.Fatalf("expected GetExtendDisplayStatus().RemoteControlled=true")
	}

	if _, err := app.ConnectExtendDisplay(fp, "right"); err == nil || err.Error() != tunnel.ErrExtendBlockedByRemoteControl {
		t.Fatalf("expected ConnectExtendDisplay error %q while pipe RemoteControlled=true, got %v",
			tunnel.ErrExtendBlockedByRemoteControl, err)
	}

	// Simulate tunnel idle but direct Windows RDP desktop session (SM_REMOTESESSION).
	handler.mu.Lock()
	handler.remoteControlled = false
	handler.mu.Unlock()

	origFn := desktopRemoteSessionFn
	desktopRemoteSessionFn = func() bool { return true }
	defer func() { desktopRemoteSessionFn = origFn }()

	snapRDP, err := app.collectSnapshot(false)
	if err != nil {
		t.Fatalf("collectSnapshot(rdp): %v", err)
	}
	if !snapRDP.RemoteControlled || snapRDP.ExtendDisplay == nil || !snapRDP.ExtendDisplay.RemoteControlled {
		t.Fatalf("expected RemoteControlled=true during desktop RDP session, got %+v", snapRDP.ExtendDisplay)
	}
	extRDP, err := app.GetExtendDisplayStatus()
	if err != nil || !extRDP.RemoteControlled {
		t.Fatalf("expected GetExtendDisplayStatus().RemoteControlled=true during RDP session, got %+v err=%v", extRDP, err)
	}
	if _, err := app.ConnectExtendDisplay(fp, "right"); err == nil || err.Error() != tunnel.ErrExtendBlockedByRemoteControl {
		t.Fatalf("expected ConnectExtendDisplay error %q during RDP session, got %v",
			tunnel.ErrExtendBlockedByRemoteControl, err)
	}

	// Clear both flags and verify extend connect recovers immediately.
	desktopRemoteSessionFn = func() bool { return false }
	stOK, err := app.ConnectExtendDisplay(fp, "right")
	if err != nil || stOK.RemoteControlled || stOK.Active == nil {
		t.Fatalf("expected extend connect to succeed after remote session clears, got st=%+v err=%v", stOK, err)
	}
}

func TestMacPermissionsStatusHelper(t *testing.T) {
	app := NewApp()
	st := app.GetMacPermissionsStatus()
	if runtime.GOOS != "darwin" {
		if !st.ScreenRecordingGranted || !st.AccessibilityGranted || !st.FullDiskAccessGranted {
			t.Fatalf("expected non-darwin permission check to report granted=true, got %+v", st)
		}
		got, err := app.RequestMacPermission("accessibility")
		if err != nil || got != st {
			t.Fatalf("expected non-darwin RequestMacPermission no-op, got %+v err=%v", got, err)
		}
		gotFDA, err := app.RequestMacPermission("full_disk")
		if err != nil || gotFDA != st {
			t.Fatalf("expected non-darwin RequestMacPermission(full_disk) no-op, got %+v err=%v", gotFDA, err)
		}
		if err := app.OpenMacPrivacySettings("screen"); err != nil {
			t.Fatalf("expected non-darwin OpenMacPrivacySettings nil, got %v", err)
		}
		if err := app.OpenMacPrivacySettings("full_disk"); err != nil {
			t.Fatalf("expected non-darwin OpenMacPrivacySettings(full_disk) nil, got %v", err)
		}
		return
	}
	raw, err := json.Marshal(st)
	if err != nil ||
		!strings.Contains(string(raw), "accessibilityGranted") ||
		!strings.Contains(string(raw), "fullDiskAccessGranted") ||
		!strings.Contains(string(raw), "systemDaemonNeedsRepair") {
		t.Fatalf("unexpected darwin MacPermissionsStatus JSON %s err=%v", raw, err)
	}
}

func TestResolveServiceBootAutostart(t *testing.T) {
	if resolveServiceBootAutostart(false, "登录自启 (LaunchAgent)", tunnel.ServiceConfig{}) {
		t.Fatalf("expected uninstalled service to report autostart=false")
	}
	if !resolveServiceBootAutostart(true, "登录自启 (LaunchAgent)", tunnel.ServiceConfig{}) {
		t.Fatalf("expected installed enabled service to report autostart=true")
	}
	if resolveServiceBootAutostart(true, "登录自启 (LaunchAgent)", tunnel.ServiceConfig{DisableBootAutostart: true}) {
		t.Fatalf("expected DisableBootAutostart=true to report autostart=false")
	}
	if resolveServiceBootAutostart(true, "手动启动 (LaunchAgent)", tunnel.ServiceConfig{}) {
		t.Fatalf("expected manual start type to report autostart=false")
	}
	if resolveServiceBootAutostart(true, "已禁用 (LaunchAgent)", tunnel.ServiceConfig{}) {
		t.Fatalf("expected disabled start type to report autostart=false")
	}
}

func TestAppGetClipboardText(t *testing.T) {
	app := NewApp()
	got, err := app.GetClipboardText()
	if err != nil || got != "" {
		t.Fatalf("expected empty clipboard when ctx is nil, got %q err=%v", got, err)
	}

	orig := clipboardGetText
	defer func() { clipboardGetText = orig }()

	app.ctx = context.Background()
	clipboardGetText = func(context.Context) (string, error) {
		return "K7M3P-9WQ2R", nil
	}
	got, err = app.GetClipboardText()
	if err != nil || got != "K7M3P-9WQ2R" {
		t.Fatalf("expected clipboard text, got %q err=%v", got, err)
	}

	clipboardGetText = func(context.Context) (string, error) {
		return "", fmt.Errorf("no unicode text")
	}
	got, err = app.GetClipboardText()
	if err != nil || got != "" {
		t.Fatalf("expected benign clipboard read error to return empty text, got %q err=%v", got, err)
	}
}

func TestKickLocalControllerAndActiveControllersSnapshot(t *testing.T) {
	dir := t.TempDir()
	handler := &mockPipeHandler{
		cfg: tunnel.ServiceConfig{
			ServerAddr: "127.0.0.1:34880",
			Room:       "win-local-ctrl",
			Token:      "tok-local",
			StateDir:   dir,
		},
		remoteControlled: true,
		activeControllers: []tunnel.RemoteControllerInfo{
			{
				SessionID:   "s1-aaaa",
				ClientFP:    "1111222233334444",
				DeviceName:  "HUAWEI S25 Ultra",
				DeviceType:  "mobile",
				HostOS:      "android",
				Protocol:    "stream",
				StartedAtMs: time.Now().UnixMilli() - 12000,
			},
			{
				SessionID:   "s2-bbbb",
				ClientFP:    "5555666677778888",
				DeviceName:  "Mac Mini M4",
				DeviceType:  "pc",
				HostOS:      "darwin",
				Protocol:    "stream",
				StartedAtMs: time.Now().UnixMilli() - 5000,
			},
		},
	}

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-kick-local-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, tunnel.NewRedactedStatusPipeHandler(handler))
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()

	app := &App{pipeName: pipeName}
	snap, err := app.collectSnapshot(false)
	if err != nil {
		t.Fatalf("collectSnapshot: %v", err)
	}
	if !snap.RemoteControlled || len(snap.ActiveControllers) != 2 {
		t.Fatalf("expected RemoteControlled=true with 2 controllers, got rc=%v ctrls=%+v",
			snap.RemoteControlled, snap.ActiveControllers)
	}

	snapOneLeft, err := app.KickLocalController("s1-aaaa")
	if err != nil {
		t.Fatalf("KickLocalController(s1): %v", err)
	}
	if !snapOneLeft.RemoteControlled || len(snapOneLeft.ActiveControllers) != 1 ||
		snapOneLeft.ActiveControllers[0].SessionID != "s2-bbbb" {
		t.Fatalf("expected only s2-bbbb remaining, got rc=%v ctrls=%+v",
			snapOneLeft.RemoteControlled, snapOneLeft.ActiveControllers)
	}

	snapNone, err := app.KickLocalController("")
	if err != nil {
		t.Fatalf("KickLocalController(all): %v", err)
	}
	if snapNone.RemoteControlled || len(snapNone.ActiveControllers) != 0 {
		t.Fatalf("expected all local controllers kicked, got rc=%v ctrls=%+v",
			snapNone.RemoteControlled, snapNone.ActiveControllers)
	}
}
