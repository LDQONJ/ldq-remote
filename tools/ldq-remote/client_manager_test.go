package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestRemoteProfilePersistenceAndPairingMerge(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}

	snap0, err := app.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("GetRemoteClientSnapshot: %v", err)
	}
	if len(snap0.LocalFingerprint) != 64 || len(snap0.Profiles) != 0 {
		t.Fatalf("unexpected initial snapshot: fpLen=%d profiles=%d", len(snap0.LocalFingerprint), len(snap0.Profiles))
	}

	paired1 := &tunnel.PairHostResult{
		HostName:        "LDQ-ARM",
		HostFingerprint: strings.Repeat("A", 64),
		ServerHost:      "relay1.example.com",
		ServerPort:      34880,
		ServerAddrs:     []string{"relay1.example.com:34880", "[2001:db8::1]:34880"},
		Room:            "ldq-arm",
		Token:           "room-secret",
		TargetPort:      3389,
	}
	list1, created1 := mergePairedRemoteProfile(nil, paired1)
	if len(list1) != 1 || created1.Name != "LDQ-ARM" || !created1.Fullscreen || !created1.DynamicResolution || !created1.AutoSwitchRelay {
		t.Fatalf("unexpected merged profile: %+v", created1)
	}
	if !strings.Contains(created1.TunnelServer, "[2001:db8::1]:34880") {
		t.Fatalf("expected merged dualstack servers, got %q", created1.TunnelServer)
	}

	// Update credentials & display settings, save via App, then re-pair same fingerprint:
	// credentials and display preferences must be preserved across re-pairing.
	created1.Username = "ldq"
	created1.Password = "secret"
	created1.SessionProtocol = SessionProtocolRDP
	created1.RedirectMicrophone = true
	created1.Width = 1920
	created1.Height = 1200
	created1.ScalePercent = 150
	snap1, err := app.SaveRemoteProfile(created1)
	if err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}
	if len(snap1.Profiles) != 1 || snap1.Profiles[0].ScalePercent != 150 {
		t.Fatalf("unexpected saved profiles: %+v", snap1.Profiles)
	}

	pairedUpdated := &tunnel.PairHostResult{
		HostName:        "LDQ-ARM-RENAMED",
		HostFingerprint: strings.Repeat("A", 64),
		ServerHost:      "relay2.example.com",
		ServerPort:      34880,
		Room:            "ldq-arm",
		Token:           "new-secret",
		TargetPort:      3389,
	}
	list2, updatedProfile := mergePairedRemoteProfile(snap1.Profiles, pairedUpdated)
	if len(list2) != 1 {
		t.Fatalf("expected in-place update on same fingerprint, got %d profiles", len(list2))
	}
	if !updatedProfile.RedirectMicrophone {
		t.Fatal("expected RDP microphone preference preserved for the same paired host")
	}
	if updatedProfile.Username != "ldq" || updatedProfile.Password != "secret" || updatedProfile.Width != 1920 || updatedProfile.ScalePercent != 150 {
		t.Fatalf("expected credentials & display settings preserved, got %+v", updatedProfile)
	}
	if updatedProfile.TunnelToken != "new-secret" || !strings.Contains(updatedProfile.TunnelServer, "relay2.example.com:34880") {
		t.Fatalf("expected new token and merged relay server, got token=%q srv=%q", updatedProfile.TunnelToken, updatedProfile.TunnelServer)
	}

	if _, err := app.DeleteRemoteProfile(created1.ID); err != nil {
		t.Fatalf("DeleteRemoteProfile: %v", err)
	}
	snapAfterDel, err := app.GetRemoteClientSnapshot()
	if err != nil || len(snapAfterDel.Profiles) != 0 {
		t.Fatalf("expected empty profiles after delete, err=%v count=%d", err, len(snapAfterDel.Profiles))
	}
}

func TestPairingDoesNotTransferDirectMicrophoneConsent(t *testing.T) {
	paired := &tunnel.PairHostResult{
		HostFingerprint: strings.Repeat("A", 64), Room: "lab", ServerHost: "relay.example.test",
		ServerPort: 34880, Token: "new-token", TargetPort: 3389,
	}
	_, old := mergePairedRemoteProfile(nil, paired)
	old.SessionProtocol = SessionProtocolRDP
	old.TransportMode = TransportDirectTCP
	old.Host = "pc-a"
	old.RedirectMicrophone = true
	for _, fp := range []string{"", paired.HostFingerprint} {
		old.PeerCertFingerprint = fp
		profiles, merged := mergePairedRemoteProfile([]RemoteHostProfile{old}, paired)
		if len(profiles) != 1 || merged.ID != old.ID || merged.RedirectMicrophone {
			t.Fatal("pairing must not reuse microphone consent from a direct RDP connection")
		}
	}
}

func TestRDPMicrophoneTarget(t *testing.T) {
	direct := RemoteHostProfile{TransportMode: TransportDirectTCP, Host: "pc-a", Port: 3389}
	paired := RemoteHostProfile{TransportMode: TransportP2PFirst, TunnelRoom: "lab", PeerCertFingerprint: strings.Repeat("A", 64)}
	for _, tc := range []struct {
		name string
		from RemoteHostProfile
		edit func(*RemoteHostProfile)
		same bool
	}{
		{"same host", direct, func(p *RemoteHostProfile) { p.Host = "PC-A" }, true},
		{"other host", direct, func(p *RemoteHostProfile) { p.Host = "pc-b" }, false},
		{"other port", direct, func(p *RemoteHostProfile) { p.Port++ }, false},
		{"direct to tunnel", direct, func(p *RemoteHostProfile) { p.TransportMode = TransportP2PFirst }, false},
		{"tunnel to direct", paired, func(p *RemoteHostProfile) { p.TransportMode = TransportDirectTCP }, false},
		{"same peer via relay", paired, func(p *RemoteHostProfile) { p.TransportMode = TransportRelayOnly }, true},
		{"other room", paired, func(p *RemoteHostProfile) { p.TunnelRoom = "other" }, false},
		{"removed fingerprint", paired, func(p *RemoteHostProfile) { p.PeerCertFingerprint = "" }, false},
	} {
		next := tc.from
		tc.edit(&next)
		if got := tc.from.sameRDPMicrophoneTarget(next); got != tc.same {
			t.Errorf("%s: same target = %t, want %t", tc.name, got, tc.same)
		}
	}
}

func TestMicrophoneAccessIsBoundToTarget(t *testing.T) {
	app := &App{stateDirOverride: t.TempDir()}
	p := RemoteHostProfile{
		ID: "mic-test", Host: "127.0.0.1", Port: 3389, SessionProtocol: SessionProtocolRDP,
		TransportMode: TransportDirectTCP, RedirectMicrophone: true,
	}
	save := func(want bool) {
		t.Helper()
		snap, err := app.SaveRemoteProfile(p)
		if err != nil || len(snap.Profiles) != 1 || snap.Profiles[0].RedirectMicrophone != want {
			t.Fatalf("unexpected microphone permission, want %t, err=%v", want, err)
		}
	}
	save(true)
	p.Name = "renamed"
	save(true)
	p.Host = "127.0.0.2"
	save(false)
	save(true)
	p.TransportMode = TransportRelayOnly
	p.TunnelServer = "relay.example.test"
	p.TunnelToken = "test"
	save(false)
	p.SessionProtocol = SessionProtocolDirectStream
	if normalizeRemoteProfile(p).RedirectMicrophone {
		t.Fatal("streaming must not retain RDP microphone access")
	}
}

func TestMicrophoneRedirection(t *testing.T) {
	var legacy RemoteHostProfile
	if err := json.Unmarshal([]byte("{\"redirectAudio\":true}"), &legacy); err != nil || legacy.RedirectMicrophone {
		t.Fatalf("legacy profiles must not share the microphone: %v", err)
	}
	for _, protocol := range []string{SessionProtocolRDP, SessionProtocolDirectStream} {
		for _, playback := range []bool{false, true} {
			for _, mic := range []bool{false, true} {
				p := RemoteHostProfile{SessionProtocol: protocol, RedirectAudio: playback, RedirectMicrophone: mic}
				data, err := json.Marshal(p)
				var saved RemoteHostProfile
				if err != nil || json.Unmarshal(data, &saved) != nil || saved.RedirectMicrophone != mic {
					t.Fatal("microphone preference did not survive profile round trip")
				}
				init := buildViewerInitPayload(saved, "localhost", 3389, "", "")
				want := mic && protocol == SessionProtocolRDP
				if init.RedirectAudio != playback || init.RedirectMicrophone != want {
					t.Fatalf("%s playback=%t mic=%t: wrong viewer settings", protocol, playback, mic)
				}
				rdp := BuildRDPFileContent(saved, "localhost", 3389)
				mode := "0"
				if want {
					mode = "1"
				}
				if strings.Count(rdp, "audiocapturemode:i:") != 1 || !strings.Contains(rdp, "audiocapturemode:i:"+mode+"\r\n") {
					t.Fatalf("wrong RDP recording mode for %s mic=%t", protocol, mic)
				}
			}
		}
	}
}

func TestBuildRDPFileContentAndLifecycleCleanup(t *testing.T) {
	prof := normalizeRemoteProfile(RemoteHostProfile{
		ID:                  "p1",
		Name:                "Office PC",
		Username:            "ldq",
		Domain:              "CORP",
		Password:            "pw123",
		Fullscreen:          false,
		Width:               2561,
		Height:              1441,
		ScalePercent:        150,
		RedirectAudio:       true,
		RedirectClipboard:   true,
		DynamicResolution:   true,
		InterceptSystemKeys: true,
	})
	body := BuildRDPFileContent(prof, "127.0.0.1", 51234)
	for _, want := range []string{
		"full address:s:127.0.0.1:51234",
		"server port:i:51234",
		"screen mode id:i:1",
		"desktopwidth:i:2560",
		"desktopheight:i:1440",
		"desktopscalefactor:i:150",
		"dynamic resolution:i:1",
		"keyboardhook:i:1",
		"audiomode:i:0",
		"redirectclipboard:i:1",
		"prompt for credentials:i:0",
		"username:s:ldq",
		"domain:s:CORP",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in RDP file:\n%s", want, body)
		}
	}

	prof.InterceptSystemKeys = false
	if bodyOff := BuildRDPFileContent(prof, "127.0.0.1", 51234); !strings.Contains(bodyOff, "keyboardhook:i:0") {
		t.Fatalf("expected keyboardhook:i:0 when InterceptSystemKeys=false:\n%s", bodyOff)
	}

	// Verify UTF-16LE BOM encoding round-trip.
	encoded := encodeUTF16LEWithBOM(body)
	if len(encoded) < 2 || encoded[0] != 0xFF || encoded[1] != 0xFE {
		t.Fatalf("expected UTF-16LE BOM header")
	}

	// Verify DirectTCP connect & teardown via mocked RDP launcher.
	tmpDir := t.TempDir()
	launchedTarget := ""
	launchedPort := 0
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
		clientLaunchRdp: func(p RemoteHostProfile, host string, port int) (rdpLaunchResult, error) {
			launchedTarget = host
			launchedPort = port
			return rdpLaunchResult{
				Cmd:         &exec.Cmd{},
				RdpFilePath: filepath.Join(tmpDir, "mock.rdp"),
			}, nil
		},
	}
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:            "direct-1",
		Name:          "LAN PC",
		Host:          "192.168.1.88",
		Port:          3390,
		TransportMode: TransportDirectTCP,
	}); err != nil {
		t.Fatalf("SaveRemoteProfile direct: %v", err)
	}
	snap, err := app.ConnectRemoteHost("direct-1")
	if err != nil {
		t.Fatalf("ConnectRemoteHost: %v", err)
	}
	if launchedTarget != "192.168.1.88" || launchedPort != 3390 || !snap.Session.Active {
		t.Fatalf("unexpected launch/session: target=%s port=%d session=%+v", launchedTarget, launchedPort, snap.Session)
	}
	afterDisc, err := app.DisconnectRemoteClient()
	if err != nil || afterDisc.Session.Active {
		t.Fatalf("expected clean disconnect, err=%v session=%+v", err, afterDisc.Session)
	}
}

func TestRemoteClientValidationAndTunnelConfig(t *testing.T) {
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: t.TempDir(),
	}

	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		Name:          "Bad Direct",
		TransportMode: TransportDirectTCP,
	}); err == nil {
		t.Fatalf("expected error for blank host in DIRECT_TCP")
	}

	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		Name:          "Bad Tunnel",
		TransportMode: TransportP2PFirst,
		TunnelServer:  "",
		TunnelToken:   "",
	}); err == nil {
		t.Fatalf("expected error for blank tunnel server/token")
	}

	if _, err := app.SwitchRemoteRoute("relay-v4", "1.2.3.4:34880"); err == nil {
		t.Fatalf("expected SwitchRemoteRoute error when idle")
	}

	prof := normalizeRemoteProfile(RemoteHostProfile{
		Name:                "ARM Host",
		TransportMode:       TransportP2PFirst,
		AutoSwitchRelay:     false,
		TunnelServer:        "relay1.example.com,[2001:db8::1]:34880",
		TunnelPort:          34880,
		TunnelRoom:          "ldq-arm",
		TunnelToken:         "tok",
		PeerCertFingerprint: strings.Repeat("b", 64),
	})
	cfgP2P := buildClientTunnelConfig(prof, app.stateDirOverride, "", "", "")
	if cfgP2P.Mode != tunnel.ModeP2P || !cfgP2P.DisableAutoRelaySwitch || cfgP2P.AllowRelayFallback || cfgP2P.ListenAddr != "127.0.0.1:0" {
		t.Fatalf("unexpected P2P tunnel config: %+v", cfgP2P)
	}
	cfgRelaySwitch := buildClientTunnelConfig(prof, app.stateDirOverride, "relay-v6", "[2001:db8::1]:34880", "127.0.0.1:50000")
	if cfgRelaySwitch.Mode != tunnel.ModeRelay || !cfgRelaySwitch.AllowRelayFallback || cfgRelaySwitch.PreferredRoute != "relay-v6" || cfgRelaySwitch.PreferredAddr != "[2001:db8::1]:34880" || cfgRelaySwitch.ListenAddr != "127.0.0.1:50000" {
		t.Fatalf("unexpected relay-switch tunnel config: %+v", cfgRelaySwitch)
	}
	profRelay := prof
	profRelay.TransportMode = TransportRelayOnly
	cfgOvSwitch := buildClientTunnelConfig(profRelay, app.stateDirOverride, "overlay-v4", "10.2.0.101:53493", "")
	if cfgOvSwitch.Mode != tunnel.ModeP2P || cfgOvSwitch.PreferredRoute != "overlay-v4" || cfgOvSwitch.PreferredAddr != "10.2.0.101:53493" {
		t.Fatalf("unexpected overlay-switch tunnel config from RELAY_ONLY: %+v", cfgOvSwitch)
	}
	if prof.AggressivePunch || cfgP2P.AggressivePunch {
		t.Fatalf("expected explicit zero struct AggressivePunch=false, prof=%v cfg=%+v", prof.AggressivePunch, cfgP2P)
	}
	var legacyDefault RemoteHostProfile
	if err := json.Unmarshal([]byte(`{"id":"legacy-1","name":"Legacy Host"}`), &legacyDefault); err != nil {
		t.Fatalf("unmarshal legacy profile: %v", err)
	}
	if !legacyDefault.AggressivePunch {
		t.Fatalf("expected unmarshaled legacy profile missing aggressivePunch to default true")
	}
	profManualOff := prof
	profManualOff.ID = "agg-off-1"
	profManualOff.AggressivePunch = false
	if _, err := app.SaveRemoteProfile(profManualOff); err != nil {
		t.Fatalf("SaveRemoteProfile agg-off: %v", err)
	}
	reloadedOff, err := loadRemoteProfilesFromPath(filepath.Join(app.stateDirOverride, clientProfilesFileName))
	if err != nil {
		t.Fatalf("reload profiles: %v", err)
	}
	foundOff := false
	for _, rp := range reloadedOff {
		if rp.ID == "agg-off-1" {
			foundOff = true
			if rp.AggressivePunch {
				t.Fatalf("expected explicit manual AggressivePunch=false to persist across JSON save/reload, got %+v", rp)
			}
		}
	}
	if !foundOff {
		t.Fatalf("expected saved profile agg-off-1 in %+v", reloadedOff)
	}
	profAgg := prof
	profAgg.ID = "agg-1"
	profAgg.AggressivePunch = true
	cfgAggP2P := buildClientTunnelConfig(profAgg, app.stateDirOverride, "", "", "")
	if !cfgAggP2P.AggressivePunch {
		t.Fatalf("expected AggressivePunch enabled in P2P_FIRST config")
	}
	cfgAggExplicitRelay := buildClientTunnelConfig(profAgg, app.stateDirOverride, "relay-v4", "1.2.3.4:34880", "")
	if cfgAggExplicitRelay.AggressivePunch {
		t.Fatalf("expected AggressivePunch disabled when dialing explicit relay route")
	}
	profAggRelayOnly := profAgg
	profAggRelayOnly.TransportMode = TransportRelayOnly
	cfgAggRelayOnly := buildClientTunnelConfig(profAggRelayOnly, app.stateDirOverride, "", "", "")
	if cfgAggRelayOnly.AggressivePunch {
		t.Fatalf("expected AggressivePunch disabled in RELAY_ONLY mode")
	}
	if _, err := app.SaveRemoteProfile(profAgg); err != nil {
		t.Fatalf("SaveRemoteProfile agg: %v", err)
	}
	rePairedList, updatedAgg := mergePairedRemoteProfile([]RemoteHostProfile{profAgg}, &tunnel.PairHostResult{
		HostName:        "ARM Host",
		HostFingerprint: profAgg.PeerCertFingerprint,
		ServerHost:      "relay1.example.com",
		ServerPort:      34880,
		Room:            "ldq-arm",
		Token:           "tok",
	})
	if len(rePairedList) != 1 || !updatedAgg.AggressivePunch {
		t.Fatalf("expected mergePairedRemoteProfile to preserve AggressivePunch=true, got %+v", updatedAgg)
	}
	newPairedList, newPaired := mergePairedRemoteProfile(nil, &tunnel.PairHostResult{
		HostName:        "Fresh Host",
		HostFingerprint: strings.Repeat("c", 64),
		ServerHost:      "relay1.example.com",
		ServerPort:      34880,
		Room:            "ldq-fresh",
		Token:           "tok",
	})
	if len(newPairedList) != 1 || !newPaired.AggressivePunch {
		t.Fatalf("expected newly paired profile AggressivePunch to default true, got %+v", newPaired)
	}
}

func TestViewerControlBridgeAndDisplaySync(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}
	prof := normalizeRemoteProfile(RemoteHostProfile{
		ID:                  "v1",
		Name:                "Viewer Test",
		Host:                "10.0.0.5",
		Port:                3389,
		TransportMode:       TransportDirectTCP,
		Width:               1920,
		Height:              1080,
		ScalePercent:        100,
		InterceptSystemKeys: true,
	})
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	// Verify legacy JSON lacking interceptSystemKeys unmarshals cleanly with default true,
	// while explicit false is preserved.
	var legacyProf, disabledProf RemoteHostProfile
	if err := json.Unmarshal([]byte(`{"id":"leg","name":"Legacy","host":"1.2.3.4"}`), &legacyProf); err != nil {
		t.Fatalf("unmarshal legacy profile: %v", err)
	}
	if !legacyProf.InterceptSystemKeys {
		t.Fatalf("expected legacy profile missing interceptSystemKeys to default true")
	}
	if err := json.Unmarshal([]byte(`{"id":"off","name":"Off","host":"1.2.3.4","interceptSystemKeys":false}`), &disabledProf); err != nil {
		t.Fatalf("unmarshal disabled profile: %v", err)
	}
	if disabledProf.InterceptSystemKeys {
		t.Fatalf("expected explicit interceptSystemKeys=false to be preserved")
	}

	bridge, err := startViewerControlBridge(app)
	if err != nil {
		t.Fatalf("startViewerControlBridge: %v", err)
	}
	defer bridge.Close()

	active := &activeClientSession{profile: prof, viewerBridge: bridge, usingBuiltIn: true}
	app.setActiveSessionForTest(active)
	bridge.bindSession(active)

	initP := buildViewerInitPayload(prof, "127.0.0.1", 55000, bridge.Addr(), bridge.token)
	if initP.Host != "127.0.0.1" || initP.Port != 55000 || initP.CtrlAddr != bridge.Addr() || !initP.InterceptSystemKeys {
		t.Fatalf("unexpected viewer init payload: %+v", initP)
	}

	conn, err := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial viewer bridge: %v", err)
	}
	defer conn.Close()

	_, _ = conn.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
	time.Sleep(80 * time.Millisecond)

	bridge.SendStats(RemoteClientSessionView{
		Active:    true,
		ModeLabel: "P2P v4",
		RttMs:     21.5,
	})

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	scanner := bufio.NewScanner(conn)
	if !scanner.Scan() {
		t.Fatalf("expected stats frame from bridge, err=%v", scanner.Err())
	}
	var stats viewerStatsPayload
	if err := json.Unmarshal(scanner.Bytes(), &stats); err != nil {
		t.Fatalf("unmarshal stats: %v", err)
	}
	if stats.Cmd != "stats" || stats.ModeLabel != "P2P v4" || stats.RttMs != 21.5 {
		t.Fatalf("unexpected stats payload: %+v", stats)
	}

	// Saving active profile with InterceptSystemKeys=false must push set_intercept live over the bridge.
	profOff := prof
	profOff.InterceptSystemKeys = false
	if _, err := app.SaveRemoteProfile(profOff); err != nil {
		t.Fatalf("SaveRemoteProfile off: %v", err)
	}
	if !scanner.Scan() {
		t.Fatalf("expected set_intercept frame from bridge, err=%v", scanner.Err())
	}
	var interceptCmd struct {
		Cmd     string `json:"cmd"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &interceptCmd); err != nil {
		t.Fatalf("unmarshal set_intercept: %v", err)
	}
	if interceptCmd.Cmd != "set_intercept" || interceptCmd.Enabled {
		t.Fatalf("unexpected set_intercept frame: %+v", interceptCmd)
	}

	// Send save_display from viewer (toggling intercept back ON) and verify persistence + active profile update.
	_, _ = conn.Write([]byte(`{"cmd":"save_display","width":2560,"height":1600,"scalePercent":150,"fullscreen":false,"interceptSystemKeys":true}` + "\n"))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := app.GetRemoteClientSnapshot()
		if err == nil && len(snap.Profiles) == 1 && snap.Profiles[0].ScalePercent == 150 && snap.Profiles[0].Width == 2560 {
			if snap.Profiles[0].Fullscreen {
				t.Fatalf("expected fullscreen=false updated from viewer")
			}
			if !snap.Profiles[0].InterceptSystemKeys {
				t.Fatalf("expected interceptSystemKeys=true persisted from viewer")
			}
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func TestDirectStreamProfileDefaultsAndConnection(t *testing.T) {
	tmpDir := t.TempDir()
	launchedTarget := ""
	launchedPort := 0
	var launchedProto string
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
		clientLaunchRdp: func(p RemoteHostProfile, host string, port int) (rdpLaunchResult, error) {
			launchedTarget = host
			launchedPort = port
			launchedProto = p.SessionProtocol
			return rdpLaunchResult{
				Cmd:          &exec.Cmd{},
				UsingBuiltIn: true,
			}, nil
		},
	}

	var legacyStream RemoteHostProfile
	if err := json.Unmarshal([]byte(`{"id":"s0","name":"StreamLeg","sessionProtocol":"DIRECT_STREAM","host":"10.0.0.2"}`), &legacyStream); err != nil {
		t.Fatalf("unmarshal legacy stream profile: %v", err)
	}
	normLeg := normalizeRemoteProfile(legacyStream)
	if normLeg.SessionProtocol != SessionProtocolDirectStream || normLeg.StreamPort != DefaultDirectStreamPort ||
		normLeg.StreamFps != 60 || !normLeg.PreferHevc || !normLeg.UseVirtualDisplay || !normLeg.AutoUnlockWindows {
		t.Fatalf("unexpected direct stream defaults: %+v", normLeg)
	}

	// DIRECT_STREAM must reject unauthenticated DIRECT_TCP connections (only P2P/Relay tunnels are permitted).
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "stream-direct-rejected",
		Name:            "Bad Stream Direct",
		Host:            "192.168.10.20",
		SessionProtocol: SessionProtocolDirectStream,
		TransportMode:   TransportDirectTCP,
	}); err == nil {
		t.Fatalf("expected error when saving DIRECT_STREAM profile with DIRECT_TCP transport")
	}

	// Paired tunnel profile must keep Host empty rather than polluting it with TunnelServer.
	_, pairedProf := mergePairedRemoteProfile(nil, &tunnel.PairHostResult{
		HostName:        "WorkPC",
		HostFingerprint: strings.Repeat("a", 64),
		ServerHost:      "203.0.113.10",
		ServerPort:      34880,
		Room:            "work-room",
		Token:           "work-tok",
		StreamPort:      34890,
	})
	if pairedProf.Host != "" || pairedProf.TunnelServer != "203.0.113.10:34880" {
		t.Fatalf("expected paired tunnel profile Host to stay blank instead of copying TunnelServer, got host=%q server=%q",
			pairedProf.Host, pairedProf.TunnelServer)
	}
	polluted := normalizeRemoteProfile(RemoteHostProfile{
		Name:          "Legacy Polluted",
		Host:          "203.0.113.10:34880",
		TunnelServer:  "203.0.113.10:34880,[2001:db8::1]:34880",
		TunnelPort:    34880,
		TransportMode: TransportP2PFirst,
	})
	if polluted.Host != "" {
		t.Fatalf("expected normalizeRemoteProfile to clear mirrored tunnel server from Host, got %q", polluted.Host)
	}

	// Verify DIRECT_STREAM over P2P_FIRST rejects missing stream tunnel port vs launches clean local tunnel port when configured.
	app.clientDialFn = func(ctx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
		return nil, errors.New("mock dial reached cleanly")
	}
	snapStream, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:                "stream-p2p-1",
		Name:              "Stream PC",
		SessionProtocol:   SessionProtocolDirectStream,
		TransportMode:     TransportP2PFirst,
		TunnelServer:      "203.0.113.10",
		TunnelPort:        34880,
		TunnelRoom:        "stream-room",
		TunnelToken:       "tok",
		StreamFps:         120,
		TargetBitrateMbps: 30,
		PreferHevc:        true,
		UseVirtualDisplay: true,
		PrivacyScreen:     true,
		LockOnDisconnect:  true,
		BlockHostInput:    true,
	})
	if err != nil {
		t.Fatalf("SaveRemoteProfile stream P2P: %v", err)
	}
	if len(snapStream.Profiles) == 0 || !snapStream.Profiles[len(snapStream.Profiles)-1].BlockHostInput {
		t.Fatalf("expected BlockHostInput persisted in snapshot, got %+v", snapStream.Profiles)
	}
	if _, err := app.ConnectRemoteHost("stream-p2p-1"); err == nil || !strings.Contains(err.Error(), "mock dial reached cleanly") {
		t.Fatalf("expected P2P stream connect to dial tunnel, got %v", err)
	}
	_ = launchedTarget
	_ = launchedPort
	_ = launchedProto
}

func TestRemoteHostProfileSeparateRdpAndStreamUnlockCredentials(t *testing.T) {
	var legacyStream RemoteHostProfile
	if err := json.Unmarshal([]byte(`{"id":"s-leg","name":"StreamLeg","sessionProtocol":"DIRECT_STREAM","host":"10.0.0.2","password":"legacy-stream-pin"}`), &legacyStream); err != nil {
		t.Fatalf("unmarshal legacy stream profile: %v", err)
	}
	if legacyStream.UnlockPassword != "legacy-stream-pin" {
		t.Fatalf("expected legacy DIRECT_STREAM profile to migrate password->unlockPassword, got %q", legacyStream.UnlockPassword)
	}

	var legacyRdp RemoteHostProfile
	if err := json.Unmarshal([]byte(`{"id":"r-leg","name":"RdpLeg","sessionProtocol":"RDP","host":"10.0.0.2","password":"ms-account-password"}`), &legacyRdp); err != nil {
		t.Fatalf("unmarshal legacy rdp profile: %v", err)
	}
	if legacyRdp.Password != "ms-account-password" || legacyRdp.UnlockPassword != "" {
		t.Fatalf("expected legacy RDP profile not to reuse RDP password as stream PIN, got pass=%q unlock=%q", legacyRdp.Password, legacyRdp.UnlockPassword)
	}

	dual := RemoteHostProfile{
		ID:                "dual-1",
		SessionProtocol:   SessionProtocolDirectStream,
		Username:          "user@outlook.com",
		Password:          "ms-account-password",
		UnlockPassword:    "123456",
		AutoUnlockWindows: true,
	}
	payload := buildViewerInitPayload(dual, "127.0.0.1", 34890, "127.0.0.1:9999", "tok")
	if payload.Password != "ms-account-password" || payload.UnlockPassword != "123456" {
		t.Fatalf("expected viewer payload to keep RDP password and stream unlock PIN distinct, got pass=%q unlock=%q",
			payload.Password, payload.UnlockPassword)
	}
}

func TestSwitchRemoteRouteMakeBeforeBreakStablePort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Start loopback echo server acting as target host RDP port 3389.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "switch-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:     srv.Addr().String(),
		Room:           "switch-room",
		Token:          "switch-tok",
		TargetAddr:     echoLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       t.TempDir(),
		AutoPinClients: true,
		HostOS:         "windows",
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	tmpDir := t.TempDir()
	var (
		launchedPort int
		bridgeConn   net.Conn
		failNextDial bool
		dialMu       sync.Mutex
	)

	var app *App
	app = &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			dialMu.Lock()
			shouldFail := failNextDial
			dialMu.Unlock()
			if shouldFail {
				return nil, errors.New("simulated dial failure")
			}
			cfg.BindIP = "127.0.0.1"
			return tunnel.StartClient(dCtx, cfg)
		},
		clientLaunchRdp: func(p RemoteHostProfile, hostAddr string, port int) (rdpLaunchResult, error) {
			launchedPort = port
			bridge, bErr := startViewerControlBridge(app)
			if bErr != nil {
				return rdpLaunchResult{}, bErr
			}
			c, dErr := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
			if dErr != nil {
				bridge.Close()
				return rdpLaunchResult{}, dErr
			}
			bridgeConn = c
			_, _ = c.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
			time.Sleep(50 * time.Millisecond)
			return rdpLaunchResult{
				ViewerBridge: bridge,
				UsingBuiltIn: true,
			}, nil
		},
	}
	defer func() {
		if bridgeConn != nil {
			_ = bridgeConn.Close()
		}
		_, _ = app.DisconnectRemoteClient()
	}()

	_, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "rdp-switch-1",
		Name:            "Switch Test",
		SessionProtocol: SessionProtocolRDP,
		TransportMode:   TransportP2PFirst,
		TunnelServer:    srv.Addr().String(),
		TunnelPort:      srvPort,
		TunnelRoom:      "switch-room",
		TunnelToken:     "switch-tok",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	snap1, err := app.ConnectRemoteHost("rdp-switch-1")
	if err != nil {
		t.Fatalf("ConnectRemoteHost: %v", err)
	}
	if launchedPort <= 0 || snap1.Session.LocalPort != launchedPort {
		t.Fatalf("unexpected local port: launched=%d snap=%d", launchedPort, snap1.Session.LocalPort)
	}

	// Drain initial stats + capture subsequent commands from viewerBridge.
	reconnectCh := make(chan int, 8)
	go func() {
		sc := bufio.NewScanner(bridgeConn)
		for sc.Scan() {
			var msg struct {
				Cmd  string `json:"cmd"`
				Host string `json:"host"`
				Port int    `json:"port"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) == nil && msg.Cmd == "reconnect" {
				reconnectCh <- msg.Port
			}
		}
	}()

	assertEcho := func(c net.Conn, payload string) {
		t.Helper()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, wErr := c.Write([]byte(payload)); wErr != nil {
			t.Fatalf("write %q: %v", payload, wErr)
		}
		buf := make([]byte, len(payload))
		if _, rErr := io.ReadFull(c, buf); rErr != nil {
			t.Fatalf("read %q: %v", payload, rErr)
		}
		if string(buf) != payload {
			t.Fatalf("echo mismatch: got %q want %q", string(buf), payload)
		}
	}

	// Open active RDP-like TCP connection on stable localPort before switching.
	connBefore, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", launchedPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial before switch: %v", err)
	}
	assertEcho(connBefore, "before-switch")

	// 1) Make-Before-Break guard: if next route dial fails, existing active TCP connection must stay alive!
	dialMu.Lock()
	failNextDial = true
	dialMu.Unlock()
	if _, err := app.SwitchRemoteRoute("relay-v4", srv.Addr().String()); err == nil {
		t.Fatalf("expected SwitchRemoteRoute to return simulated dial failure")
	}
	assertEcho(connBefore, "still-alive-after-failed-switch")

	// 2) Valid manual switch from P2P -> Relay: port must remain identical, viewer must receive reconnect,
	// and a new client dial onto the exact same localPort must work immediately with 0 refusal.
	dialMu.Lock()
	failNextDial = false
	dialMu.Unlock()

	snap2, err := app.SwitchRemoteRoute("relay-v4", srv.Addr().String())
	if err != nil {
		t.Fatalf("SwitchRemoteRoute relay: %v", err)
	}
	if snap2.Session.LocalPort != launchedPort {
		t.Fatalf("expected stable localPort=%d after switch, got %d", launchedPort, snap2.Session.LocalPort)
	}
	if !strings.HasPrefix(snap2.Session.ActiveRoute, "relay") {
		t.Fatalf("expected switched active route relay, got %q (%q)", snap2.Session.ActiveRoute, snap2.Session.ModeLabel)
	}

	// Verify old proxied TCP connection closed promptly so MsTscAx knows to reconnect, and viewer got reconnect cmd.
	_ = connBefore.SetReadDeadline(time.Now().Add(2 * time.Second))
	one := make([]byte, 1)
	if _, rErr := connBefore.Read(one); rErr == nil {
		t.Fatalf("expected old TCP connection to close after route swap")
	}
	_ = connBefore.Close()

	select {
	case recPort := <-reconnectCh:
		if recPort != launchedPort {
			t.Fatalf("expected reconnect cmd port %d, got %d", launchedPort, recPort)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for reconnect IPC command on route switch")
	}

	// Immediate dial onto the exact same localPort must succeed through the new Relay session.
	connAfter, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", launchedPort), 2*time.Second)
	if err != nil {
		t.Fatalf("immediate redial on stable localPort=%d failed: %v", launchedPort, err)
	}
	defer connAfter.Close()
	assertEcho(connAfter, "after-switch-over-relay")
}


func TestDesktopProbeRemoteHostsAndWallpaperCache(t *testing.T) {
	tmpDir := t.TempDir()

	img := image.NewRGBA(image.Rect(0, 0, 160, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 20, G: 110, B: 230, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	jpgBytes, wpHash, err := tunnel.EncodeWallpaperThumbnailJPEG(pngBuf.Bytes())
	if err != nil {
		t.Fatalf("EncodeWallpaperThumbnailJPEG: %v", err)
	}

	var (
		fetchCalls     int
		seenKnownEmpty = make(map[string]int)
		fetchMu        sync.Mutex
	)

	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
		hostProbeFn: func(ctx context.Context, targets []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
			out := make([]tunnel.HostProbeResult, len(targets))
			for i, tg := range targets {
				out[i] = tunnel.HostProbeResult{ProfileID: tg.ProfileID}
				if tg.ProfileID == "online-1" || tg.ProfileID == "direct-paired-3" {
					out[i].Online = true
					out[i].LatencyMs = 14
					out[i].WallpaperHash = wpHash
				}
			}
			return out
		},
		wallpaperFetchFn: func(ctx context.Context, cfg tunnel.ClientConfig, knownHash string) (tunnel.WallpaperSnapshot, bool, error) {
			fetchMu.Lock()
			fetchCalls++
			if knownHash == "" {
				seenKnownEmpty[cfg.Room]++
			}
			fetchMu.Unlock()
			if knownHash == wpHash {
				return tunnel.WallpaperSnapshot{Hash: wpHash}, true, nil
			}
			return tunnel.WallpaperSnapshot{JPEG: jpgBytes, Hash: wpHash}, false, nil
		},
	}

	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "online-1",
		Name:            "Online PC",
		SessionProtocol: SessionProtocolDirectStream,
		TransportMode:   TransportP2PFirst,
		TunnelServer:    "127.0.0.1",
		TunnelPort:      34880,
		TunnelRoom:      "room-a",
		TunnelToken:     "tok-a",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile online-1: %v", err)
	}
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "offline-2",
		Name:            "Offline PC",
		SessionProtocol: SessionProtocolRDP,
		TransportMode:   TransportDirectTCP,
		Host:            "192.0.2.10",
		Port:            3389,
	}); err != nil {
		t.Fatalf("SaveRemoteProfile offline-2: %v", err)
	}
	// Paired DIRECT_TCP host with a stale WallpaperHash but NO cached thumbnail on disk must pass knownHash=""
	// and sync its wallpaper via the configured tunnel credentials.
	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "direct-paired-3",
		Name:            "Direct Paired PC",
		SessionProtocol: SessionProtocolRDP,
		TransportMode:   TransportDirectTCP,
		Host:            "127.0.0.1",
		Port:            3389,
		TunnelServer:    "127.0.0.1",
		TunnelPort:      34880,
		TunnelRoom:      "room-b",
		TunnelToken:     "tok-b",
		WallpaperHash:   wpHash,
	}); err != nil {
		t.Fatalf("SaveRemoteProfile direct-paired-3: %v", err)
	}

	snap, err := app.ProbeRemoteHosts()
	if err != nil {
		t.Fatalf("ProbeRemoteHosts: %v", err)
	}
	if !snap.HostStatuses["online-1"].Probed || !snap.HostStatuses["online-1"].Online || snap.HostStatuses["online-1"].LatencyMs != 14 {
		t.Fatalf("expected online-1 status probed & online, got %+v", snap.HostStatuses["online-1"])
	}
	if !snap.HostStatuses["offline-2"].Probed || snap.HostStatuses["offline-2"].Online {
		t.Fatalf("expected offline-2 status probed & offline, got %+v", snap.HostStatuses["offline-2"])
	}
	if !snap.HostStatuses["direct-paired-3"].Probed || !snap.HostStatuses["direct-paired-3"].Online {
		t.Fatalf("expected direct-paired-3 probed & online, got %+v", snap.HostStatuses["direct-paired-3"])
	}

	// Wait for background wallpaper sync to persist thumbnails/online-1.jpg and thumbnails/direct-paired-3.jpg.
	deadline := time.Now().Add(3 * time.Second)
	var cachedSnap RemoteClientSnapshot
	for time.Now().Before(deadline) {
		cachedSnap, err = app.GetRemoteClientSnapshot()
		if err == nil &&
			strings.HasPrefix(cachedSnap.Wallpapers["online-1"], "data:image/jpeg;base64,") &&
			strings.HasPrefix(cachedSnap.Wallpapers["direct-paired-3"], "data:image/jpeg;base64,") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	dataURL := cachedSnap.Wallpapers["online-1"]
	if !strings.HasPrefix(dataURL, "data:image/jpeg;base64,") {
		t.Fatalf("expected cached wallpaper data URL for online-1, got %q", dataURL)
	}
	if !strings.HasPrefix(cachedSnap.Wallpapers["direct-paired-3"], "data:image/jpeg;base64,") {
		t.Fatalf("expected cached wallpaper data URL for direct-paired-3, got %q", cachedSnap.Wallpapers["direct-paired-3"])
	}
	rawDecoded, decErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, "data:image/jpeg;base64,"))
	if decErr != nil || !bytes.Equal(rawDecoded, jpgBytes) {
		t.Fatalf("cached wallpaper bytes mismatch (err=%v len=%d)", decErr, len(rawDecoded))
	}

	thumbFile := wallpaperThumbnailFilePath(tmpDir, "online-1")
	if _, statErr := os.Stat(thumbFile); statErr != nil {
		t.Fatalf("expected persisted thumbnail file at %s: %v", thumbFile, statErr)
	}
	fetchMu.Lock()
	calls := fetchCalls
	emptyRoomBCalls := seenKnownEmpty["room-b"]
	fetchMu.Unlock()
	if calls != 2 || emptyRoomBCalls != 1 {
		t.Fatalf("expected 2 wallpaper fetch calls (room-b with empty knownHash once), got calls=%d emptyRoomB=%d", calls, emptyRoomBCalls)
	}

	// Cold-restarted App with the same state dir must reuse cached HostStatuses before probing completes.
	restartedApp := &App{stateDirOverride: tmpDir}
	restartedSnap, err := restartedApp.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("restarted GetRemoteClientSnapshot: %v", err)
	}
	if !restartedSnap.HostStatuses["online-1"].Probed || !restartedSnap.HostStatuses["online-1"].Online || restartedSnap.HostStatuses["online-1"].LatencyMs != 14 {
		t.Fatalf("expected cold restart to reuse cached online-1 status, got %+v", restartedSnap.HostStatuses["online-1"])
	}
	if !restartedSnap.HostStatuses["offline-2"].Probed || restartedSnap.HostStatuses["offline-2"].Online {
		t.Fatalf("expected cold restart to reuse cached offline-2 status, got %+v", restartedSnap.HostStatuses["offline-2"])
	}

	// Deleting the profile must also remove its cached thumbnail file and cached host status.
	afterDel, err := app.DeleteRemoteProfile("online-1")
	if err != nil {
		t.Fatalf("DeleteRemoteProfile: %v", err)
	}
	if _, stillHas := afterDel.Wallpapers["online-1"]; stillHas {
		t.Fatalf("expected deleted profile wallpaper removed from snapshot")
	}
	if _, statErr := os.Stat(thumbFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected thumbnail file deleted, stat err=%v", statErr)
	}
	restartedAfterDel := &App{stateDirOverride: tmpDir}
	afterDelSnap, err := restartedAfterDel.GetRemoteClientSnapshot()
	if err != nil {
		t.Fatalf("restartedAfterDel GetRemoteClientSnapshot: %v", err)
	}
	if _, stillCached := afterDelSnap.HostStatuses["online-1"]; stillCached {
		t.Fatalf("expected deleted online-1 removed from persisted HostStatuses cache")
	}

	// Single-host probe updates only the requested profile immediately (bypassing 400ms debounce)
	// and preserves remaining cached statuses.
	app.hostProbeFn = func(ctx context.Context, targets []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
		if len(targets) != 1 || targets[0].ProfileID != "offline-2" {
			t.Fatalf("expected single target offline-2, got %+v", targets)
		}
		return []tunnel.HostProbeResult{
			{ProfileID: "offline-2", Online: true, LatencyMs: 28},
		}
	}
	singleSnap, singleErr := app.ProbeRemoteHost("offline-2")
	if singleErr != nil {
		t.Fatalf("ProbeRemoteHost(offline-2): %v", singleErr)
	}
	if !singleSnap.HostStatuses["offline-2"].Online || singleSnap.HostStatuses["offline-2"].LatencyMs != 28 {
		t.Fatalf("expected offline-2 flipped online with 28ms, got %+v", singleSnap.HostStatuses["offline-2"])
	}
	if !singleSnap.HostStatuses["direct-paired-3"].Online {
		t.Fatalf("expected direct-paired-3 status preserved, got %+v", singleSnap.HostStatuses["direct-paired-3"])
	}
}

func TestDPAPIProfileEncryptionAndPlaintextMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profiles.json")

	legacy := []RemoteHostProfile{
		{
			ID:                "host-dpapi-1",
			Name:              "Workstation",
			Host:              "203.0.113.50",
			Port:              3389,
			Username:          "Administrator",
			Password:          "TopSecretRdpPw!",
			UnlockPassword:    "1234",
			SessionProtocol:   SessionProtocolRDP,
			TransportMode:     TransportP2PFirst,
			TunnelServer:      "203.0.113.10",
			TunnelPort:        34880,
			TunnelRoom:        "win-pc",
			TunnelToken:       "room-secret-xyz",
			TunnelServerToken: "srv-secret-uvw",
		},
	}
	legacyRaw, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	if err := os.WriteFile(path, legacyRaw, 0o600); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}

	// First load decrypts plaintext legacy secrets in memory and atomically migrates disk file to DPAPI.
	loaded, err := loadRemoteProfilesFromPath(path)
	if err != nil {
		t.Fatalf("loadRemoteProfilesFromPath(legacy): %v", err)
	}
	if len(loaded) != 1 ||
		loaded[0].Password != "TopSecretRdpPw!" ||
		loaded[0].UnlockPassword != "1234" ||
		loaded[0].TunnelToken != "room-secret-xyz" ||
		loaded[0].TunnelServerToken != "srv-secret-uvw" {
		t.Fatalf("unexpected decrypted loaded profile: %+v", loaded)
	}

	migratedRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile migrated: %v", err)
	}
	for _, secret := range []string{"TopSecretRdpPw!", "1234", "room-secret-xyz", "srv-secret-uvw"} {
		if strings.Contains(string(migratedRaw), secret) {
			t.Fatalf("expected plaintext secret %q scrubbed from migrated profiles.json", secret)
		}
	}
	var diskItems []RemoteHostProfile
	if err := json.Unmarshal(migratedRaw, &diskItems); err != nil {
		t.Fatalf("Unmarshal migrated disk json: %v", err)
	}
	expectedPrefix := "dpapi:v1:"
	if stdruntime.GOOS != "windows" {
		expectedPrefix = "aesgcm:v1:"
	}
	if len(diskItems) != 1 ||
		!strings.HasPrefix(diskItems[0].Password, expectedPrefix) ||
		!strings.HasPrefix(diskItems[0].UnlockPassword, expectedPrefix) ||
		!strings.HasPrefix(diskItems[0].TunnelToken, expectedPrefix) ||
		!strings.HasPrefix(diskItems[0].TunnelServerToken, expectedPrefix) {
		t.Fatalf("expected %s prefixes on disk, got %+v", expectedPrefix, diskItems)
	}

	// Subsequent load returns exact decrypted values.
	reloaded, err := loadRemoteProfilesFromPath(path)
	if err != nil {
		t.Fatalf("loadRemoteProfilesFromPath(migrated): %v", err)
	}
	if len(reloaded) != 1 || reloaded[0].Password != "TopSecretRdpPw!" || reloaded[0].TunnelToken != "room-secret-xyz" {
		t.Fatalf("reload roundtrip mismatch: %+v", reloaded)
	}
}

func TestMonitorClientSessionEntersHostUpdatingAndAutoReconnects(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "mgr-upd-srv",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	hostDir := t.TempDir()
	host1, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:     srv.Addr().String(),
		ServerToken:    "mgr-upd-srv",
		Room:           "mgr-upd-room",
		Token:          "mgr-upd-tok",
		TargetAddr:     echoLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       hostDir,
		AutoPinClients: true,
		LanPairPort:    -1,
		HostOS:         "windows",
	})
	if err != nil {
		t.Fatalf("StartHost(1): %v", err)
	}
	defer host1.Close()
	host1Ctx, host1Cancel := context.WithCancel(ctx)
	go func() { _ = host1.Run(host1Ctx) }()
	time.Sleep(150 * time.Millisecond)

	tmpDir := t.TempDir()
	var (
		bridgeConn net.Conn
		onlineFlag atomic.Bool
	)
	var app *App
	app = &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
		hostProbeFn: func(_ context.Context, targets []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
			out := make([]tunnel.HostProbeResult, len(targets))
			for i, tg := range targets {
				out[i] = tunnel.HostProbeResult{ProfileID: tg.ProfileID, Online: onlineFlag.Load()}
			}
			return out
		},
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			cfg.BindIP = "127.0.0.1"
			return tunnel.StartClient(dCtx, cfg)
		},
		clientLaunchRdp: func(p RemoteHostProfile, hostAddr string, port int) (rdpLaunchResult, error) {
			bridge, bErr := startViewerControlBridge(app)
			if bErr != nil {
				return rdpLaunchResult{}, bErr
			}
			c, dErr := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
			if dErr != nil {
				bridge.Close()
				return rdpLaunchResult{}, dErr
			}
			bridgeConn = c
			_, _ = c.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
			time.Sleep(40 * time.Millisecond)
			return rdpLaunchResult{
				ViewerBridge: bridge,
				UsingBuiltIn: true,
			}, nil
		},
	}
	defer func() {
		if bridgeConn != nil {
			_ = bridgeConn.Close()
		}
		_, _ = app.DisconnectRemoteClient()
	}()

	_, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "upd-test-host",
		Name:            "Update Test Host",
		SessionProtocol: SessionProtocolRDP,
		TransportMode:   TransportRelayOnly,
		TunnelServer:    srv.Addr().String(),
		TunnelPort:      srvPort,
		TunnelRoom:      "mgr-upd-room",
		TunnelToken:     "mgr-upd-tok",
		TunnelServerToken: "mgr-upd-srv",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	if _, err := app.ConnectRemoteHost("upd-test-host"); err != nil {
		t.Fatalf("ConnectRemoteHost: %v", err)
	}

	updatingCh := make(chan struct{}, 4)
	reconnectCh := make(chan int, 4)
	go func() {
		sc := bufio.NewScanner(bridgeConn)
		for sc.Scan() {
			var msg struct {
				Cmd  string `json:"cmd"`
				Port int    `json:"port"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) == nil {
				if msg.Cmd == "host_updating" {
					select {
					case updatingCh <- struct{}{}:
					default:
					}
				} else if msg.Cmd == "reconnect" && msg.Port > 0 {
					reconnectCh <- msg.Port
				}
			}
		}
	}()

	// Simulate Inno Setup calling notify-updating then stopping old host.
	resp := host1.HandleControlPipeRequest(tunnel.PipeRequest{Action: tunnel.PipeActionHostUpdating})
	if !resp.OK {
		t.Fatalf("PipeActionHostUpdating failed: %s", resp.Error)
	}
	host1Cancel()
	_ = host1.Close()

	select {
	case <-updatingCh:
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for viewer host_updating IPC command")
	}

	// Verify session stayed alive (Active=true, HostUpdating=true, Error="") instead of failing!
	snapWait, err := app.GetRemoteClientSnapshot()
	if err != nil || !snapWait.Session.Active || !snapWait.Session.HostUpdating || snapWait.Session.Error != "" {
		t.Fatalf("expected session in clean HostUpdating wait state, got snap=%+v err=%v", snapWait.Session, err)
	}

	// Start upgraded host using the same persistent host identity StateDir, then mark probe online.
	host2, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:     srv.Addr().String(),
		ServerToken:    "mgr-upd-srv",
		Room:           "mgr-upd-room",
		Token:          "mgr-upd-tok",
		TargetAddr:     echoLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       hostDir,
		AutoPinClients: true,
		LanPairPort:    -1,
		HostOS:         "windows",
	})
	if err != nil {
		t.Fatalf("StartHost(2): %v", err)
	}
	defer host2.Close()
	go func() { _ = host2.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)
	onlineFlag.Store(true)

	select {
	case port := <-reconnectCh:
		if port <= 0 {
			t.Fatalf("expected positive reconnect port, got %d", port)
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for auto-reconnect after upgraded host started")
	}

	snapRecovered, err := app.GetRemoteClientSnapshot()
	if err != nil || !snapRecovered.Session.Active || snapRecovered.Session.HostUpdating {
		t.Fatalf("expected recovered active session with HostUpdating=false, got %+v err=%v", snapRecovered.Session, err)
	}
}

func TestRemoteProfileRelayServersDPAPIAndPairedMerge(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}

	paired := &tunnel.PairHostResult{
		HostName:        "HETERO-PC",
		HostFingerprint: strings.Repeat("B", 64),
		ServerHost:      "relay1.example.com:34880",
		ServerPort:      34880,
		ServerAddrs:     []string{"relay1.example.com:34880", "relay2.example.com:34880"},
		RelayServers: []tunnel.RelayServerEntry{
			{Addr: "relay1.example.com:34880", Token: "tok-alpha"},
			{Addr: "relay2.example.com:34880", Token: ""},
		},
		Room:  "hetero-pc",
		Token: "room-secret-9",
	}
	list, created := mergePairedRemoteProfile(nil, paired)
	if len(list) != 1 || len(created.RelayServers) != 2 {
		t.Fatalf("expected 2 RelayServers on merged profile, got %+v", created.RelayServers)
	}
	if created.RelayServers[0].Token != "tok-alpha" || created.RelayServers[1].Token != "" {
		t.Fatalf("expected distinct per-relay tokens preserved, got %+v", created.RelayServers)
	}

	if _, err := app.SaveRemoteProfile(created); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	// Verify per-relay secrets are DPAPI-encrypted on disk (plaintext never written raw).
	rawBytes, err := os.ReadFile(filepath.Join(app.resolveClientStateDir(), clientProfilesFileName))
	if err != nil {
		t.Fatalf("ReadFile remote hosts: %v", err)
	}
	rawJSON := string(rawBytes)
	if strings.Contains(rawJSON, "tok-alpha") {
		t.Fatalf("expected relay token encrypted on disk, found plaintext in %s", rawJSON)
	}

	// Verify reload decrypts RelayServers transparently.
	snap, err := app.GetRemoteClientSnapshot()
	if err != nil || len(snap.Profiles) != 1 || len(snap.Profiles[0].RelayServers) != 2 {
		t.Fatalf("unexpected reloaded snapshot: %+v (err=%v)", snap.Profiles, err)
	}
	if snap.Profiles[0].RelayServers[0].Token != "tok-alpha" || snap.Profiles[0].RelayServers[1].Token != "" {
		t.Fatalf("unexpected decrypted RelayServers after reload: %+v", snap.Profiles[0].RelayServers)
	}

	// Verify paired profile preserves strictly paired RelayServers even if ServerAddrs has extra items.
	pairedStrict := &tunnel.PairHostResult{
		HostName:        "STRICT-V4-PC",
		HostFingerprint: strings.Repeat("C", 64),
		ServerHost:      "198.51.100.10",
		ServerPort:      34880,
		ServerAddrs:     []string{"198.51.100.10:34880", "[2001:db8::99]:34880"},
		RelayServers: []tunnel.RelayServerEntry{
			{Name: "仅IPv4", Addr: "198.51.100.10:34880", Token: "tok-v4"},
		},
		Room:  "strict-v4",
		Token: "room-secret-strict",
	}
	_, createdStrict := mergePairedRemoteProfile(nil, pairedStrict)
	if len(createdStrict.RelayServers) != 1 || createdStrict.RelayServers[0].Addr != "198.51.100.10:34880" || createdStrict.TunnelServer != "198.51.100.10:34880" {
		t.Fatalf("expected paired profile to keep only configured RelayServers without extra ServerAddrs, got relays=%+v tunnelServer=%q",
			createdStrict.RelayServers, createdStrict.TunnelServer)
	}
}

func TestGlobalRelayPoolBootstrapPairingAndPropagation(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}

	// 1) Legacy profile auto-bootstraps into DPAPI-encrypted relay_pool.json on GetRemoteClientSnapshot.
	pLegacy := normalizeRemoteProfile(RemoteHostProfile{
		ID:           "legacy-1",
		Name:         "Office-PC",
		TunnelRoom:   "office",
		TunnelToken:  "room-secret",
		RelayServers: []tunnel.RelayServerEntry{{Addr: "relay1.example.com:34880", Token: "tok-1"}},
	})
	if err := saveRemoteProfilesAtomic(app.clientProfilesFilePath(), []RemoteHostProfile{pLegacy}); err != nil {
		t.Fatalf("saveRemoteProfilesAtomic: %v", err)
	}

	snap0, err := app.GetRemoteClientSnapshot()
	if err != nil || len(snap0.RelayPool) != 1 || snap0.RelayPool[0].Name != "relay1" {
		t.Fatalf("expected auto-bootstrapped relay pool, got %+v err=%v", snap0.RelayPool, err)
	}
	if len(snap0.Profiles[0].RelayPoolIDs) != 1 || snap0.Profiles[0].RelayPoolIDs[0] != snap0.RelayPool[0].ID {
		t.Fatalf("expected legacy profile bound to bootstrapped pool ID, got %+v", snap0.Profiles[0].RelayPoolIDs)
	}
	poolDiskBytes, err := os.ReadFile(app.relayPoolFilePath())
	if err != nil {
		t.Fatalf("ReadFile relay_pool.json: %v", err)
	}
	if strings.Contains(string(poolDiskBytes), "tok-1") {
		t.Fatalf("expected pool token DPAPI-encrypted on disk, got %s", string(poolDiskBytes))
	}

	// 2) Add a second unauthenticated entry and update the first entry -> propagates to profiles.
	resAdd, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		Name:  "香港开放节点",
		Addr:  "hk.example.com:34880",
		Token: "",
	})
	if err != nil || len(resAdd.RelayPool) != 2 {
		t.Fatalf("SaveRelayPoolEntry(add): %+v err=%v", resAdd, err)
	}
	hkID := resAdd.Entry.ID
	gzID := resAdd.RelayPool[0].ID

	// Duplicate canonical address with different ID must fail cleanly.
	if _, dupErr := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		Name: "Dup",
		Addr: "HK.EXAMPLE.COM:34880",
	}); dupErr == nil {
		t.Fatalf("expected duplicate relay addr error")
	}

	// Bind profile to both pool IDs via SaveRemoteProfile.
	profToSave := resAdd.ClientSnapshot.Profiles[0]
	profToSave.RelayPoolIDs = []string{gzID, hkID}
	snapBound, err := app.SaveRemoteProfile(profToSave)
	if err != nil {
		t.Fatalf("SaveRemoteProfile(with RelayPoolIDs): %v", err)
	}
	if len(snapBound.Profiles[0].RelayServers) != 2 || snapBound.Profiles[0].TunnelServer != "relay1.example.com:34880,hk.example.com:34880" {
		t.Fatalf("expected profile expanded from RelayPoolIDs, got %+v", snapBound.Profiles[0])
	}

	// Updating pool entry secret/name propagates automatically to bound profiles.
	resEdit, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		ID:    gzID,
		Name:  "广州主节点",
		Addr:  "gz-new.example.com:34880",
		Token: "tok-1-rotated",
	})
	if err != nil {
		t.Fatalf("SaveRelayPoolEntry(edit): %v", err)
	}
	if resEdit.ClientSnapshot.Profiles[0].RelayServers[0].Addr != "gz-new.example.com:34880" ||
		resEdit.ClientSnapshot.Profiles[0].RelayServers[0].Token != "tok-1-rotated" {
		t.Fatalf("expected pool edit propagated to profile, got %+v", resEdit.ClientSnapshot.Profiles[0].RelayServers)
	}

	// Deleting a pool entry unbinds it from profiles cleanly.
	resDel, err := app.DeleteRelayPoolEntry(gzID)
	if err != nil {
		t.Fatalf("DeleteRelayPoolEntry: %v", err)
	}
	if len(resDel.RelayPool) != 1 || len(resDel.ClientSnapshot.Profiles[0].RelayPoolIDs) != 1 ||
		resDel.ClientSnapshot.Profiles[0].RelayPoolIDs[0] != hkID {
		t.Fatalf("expected deleted pool entry unbound cleanly, got pool=%+v profile=%+v",
			resDel.RelayPool, resDel.ClientSnapshot.Profiles[0].RelayPoolIDs)
	}
}

func TestRelayPoolPairingPreservesHostLabels(t *testing.T) {
	st := relayPoolDiskState{
		Entries: []RelayPoolEntry{
			{
				ID:    "relay-existing",
				Name:  "控制器自定义标签",
				Addr:  "existing.ldq.test:34880",
				Token: "old-tok",
			},
		},
		BootstrappedFromV1: true,
	}
	paired := []tunnel.RelayServerEntry{
		{Name: "被控端叫广州", Addr: "existing.ldq.test:34880", Token: "rotated-tok"},
		{Name: "腾讯云广州", Addr: "gz.ldq.test:34880", Token: "gz-tok"},
		{Name: "", Addr: "fallback-node.ldq.test:34880", Token: ""},
	}
	ids, changed := ensurePoolEntriesForRelaysLocked(&st, paired, "Home-PC")
	if !changed || len(ids) != 3 || len(st.Entries) != 3 {
		t.Fatalf("expected 3 entries with changes, got changed=%v ids=%+v entries=%+v", changed, ids, st.Entries)
	}
	if st.Entries[0].Name != "控制器自定义标签" || st.Entries[0].Token != "rotated-tok" {
		t.Fatalf("expected existing pool label preserved and token updated, got %+v", st.Entries[0])
	}
	if st.Entries[1].Name != "腾讯云广州" || st.Entries[1].Token != "gz-tok" {
		t.Fatalf("expected paired host relay label preserved verbatim, got %+v", st.Entries[1])
	}
	if st.Entries[2].Name != "fallback-node" {
		t.Fatalf("expected unnamed paired relay fallback suggestion, got %+v", st.Entries[2])
	}

	expanded, validIDs := expandPoolIDsToRelayServers(st.Entries, ids)
	if len(validIDs) != 3 || expanded[1].Name != "腾讯云广州" {
		t.Fatalf("expected expanded RelayServerEntry to carry Name, got %+v", expanded)
	}
}

func TestSwitchRemoteRouteRejectsP2POnlyServerKeepsSessionAlive(t *testing.T) {
	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr:   "127.0.0.1:0",
		Token:        "p2p-switch-srv-tok",
		DisableRelay: true,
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
		t.Fatalf("Listen echo: %v", err)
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
				_, _ = io.Copy(nc, nc)
			}(c)
		}
	}()

	hostStateDir := t.TempDir()
	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "p2p-switch-room",
		Token:       "p2p-switch-tok",
		ServerToken: "p2p-switch-srv-tok",
		TargetAddr:  echoLn.Addr().String(),
		BindIP:      "127.0.0.1",
		StateDir:    hostStateDir,
		HostOS:      "windows",
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	tmpDir := t.TempDir()
	var (
		launchedPort int
		bridgeConn   net.Conn
	)
	var app *App
	app = &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			cfg.BindIP = "127.0.0.1"
			return tunnel.StartClient(dCtx, cfg)
		},
		clientLaunchRdp: func(p RemoteHostProfile, hostAddr string, port int) (rdpLaunchResult, error) {
			launchedPort = port
			bridge, bErr := startViewerControlBridge(app)
			if bErr != nil {
				return rdpLaunchResult{}, bErr
			}
			c, dErr := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
			if dErr != nil {
				bridge.Close()
				return rdpLaunchResult{}, dErr
			}
			bridgeConn = c
			_, _ = c.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
			time.Sleep(50 * time.Millisecond)
			return rdpLaunchResult{
				ViewerBridge: bridge,
				UsingBuiltIn: true,
			}, nil
		},
	}
	defer func() {
		if bridgeConn != nil {
			_ = bridgeConn.Close()
		}
		_, _ = app.DisconnectRemoteClient()
	}()

	_, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "p2p-only-client-prof",
		Name:            "P2P Only Node Test",
		SessionProtocol: SessionProtocolRDP,
		TransportMode:   TransportP2PFirst,
		TunnelServer:    srv.Addr().String(),
		TunnelPort:      srvPort,
		TunnelRoom:      "p2p-switch-room",
		TunnelToken:     "p2p-switch-tok",
		RelayServers:    []tunnel.RelayServerEntry{{Addr: srv.Addr().String(), Token: "p2p-switch-srv-tok"}},
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	snap1, err := app.ConnectRemoteHost("p2p-only-client-prof")
	if err != nil {
		t.Fatalf("ConnectRemoteHost: %v", err)
	}
	if !snap1.Session.Active || !snap1.Session.RelayDisabled {
		t.Fatalf("expected active session with RelayDisabled=true, got %+v", snap1.Session)
	}

	failMsgCh := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(bridgeConn)
		for sc.Scan() {
			var msg struct {
				Cmd     string `json:"cmd"`
				Message string `json:"message"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) == nil && msg.Cmd == "route_switch_failed" {
				failMsgCh <- msg.Message
			}
		}
	}()

	connLive, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", launchedPort), 2*time.Second)
	if err != nil {
		t.Fatalf("dial active P2P forwarder: %v", err)
	}
	defer connLive.Close()
	assertEcho := func(payload string) {
		t.Helper()
		_ = connLive.SetDeadline(time.Now().Add(2 * time.Second))
		if _, wErr := connLive.Write([]byte(payload)); wErr != nil {
			t.Fatalf("write %q: %v", payload, wErr)
		}
		buf := make([]byte, len(payload))
		if _, rErr := io.ReadFull(connLive, buf); rErr != nil {
			t.Fatalf("read %q: %v", payload, rErr)
		}
		if string(buf) != payload {
			t.Fatalf("echo mismatch: got %q want %q", string(buf), payload)
		}
	}
	assertEcho("p2p-live-before")

	// Direct desktop switch to relay must immediately fail with exact message and keep live connection open.
	if _, swErr := app.SwitchRemoteRoute("relay-v4", srv.Addr().String()); swErr == nil || !strings.Contains(swErr.Error(), tunnel.ErrRelayDisabledByServer) {
		t.Fatalf("expected SwitchRemoteRoute error %q, got %v", tunnel.ErrRelayDisabledByServer, swErr)
	}
	assertEcho("p2p-live-after-desktop-reject")

	// Viewer IPC switch_route must emit route_switch_failed with exact prompt while keeping session alive.
	_, _ = bridgeConn.Write([]byte(`{"cmd":"switch_route","kind":"relay-v4","addr":"` + srv.Addr().String() + `"}` + "\n"))
	select {
	case m := <-failMsgCh:
		if !strings.Contains(m, tunnel.ErrRelayDisabledByServer) {
			t.Fatalf("expected IPC route_switch_failed containing %q, got %q", tunnel.ErrRelayDisabledByServer, m)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for viewer route_switch_failed IPC message")
	}
	assertEcho("p2p-live-after-ipc-reject")
}

func TestNormalizeClientStreamDimensionsPreservesPortraitResolutions(t *testing.T) {
	w, h := normalizeClientStreamDimensions(1752, 2800)
	if w != 1752 || h != 2800 {
		t.Fatalf("got %dx%d, want 1752x2800", w, h)
	}
	w, h = normalizeClientStreamDimensions(2160, 3840)
	if w != 2160 || h != 3840 {
		t.Fatalf("got %dx%d, want 2160x3840", w, h)
	}
	w, h = normalizeClientStreamDimensions(2560, 2800)
	if w != 2560 || h != 2400 {
		t.Fatalf("got %dx%d, want 2560x2400", w, h)
	}
}

func TestViewerPortForwardIPCPersistenceAndValidation(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}

	reservePort := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("reservePort: %v", err)
		}
		p := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		return p
	}
	fwdPort := reservePort()
	revPort := reservePort()

	initialRule := tunnel.PortForwardRule{
		ID:         "fwd-web",
		Name:       "Web",
		Direction:  tunnel.PortForwardForward,
		Enabled:    true,
		LocalPort:  fwdPort,
		RemotePort: 8080,
	}
	prof := normalizeRemoteProfile(RemoteHostProfile{
		ID:            "pf-prof-1",
		Name:          "PFHost",
		TransportMode: TransportP2PFirst,
		TunnelServer:  "relay.example.com:34880",
		TunnelRoom:    "pf-room",
		TunnelToken:   "pf-token",
		PortForwards:  []tunnel.PortForwardRule{initialRule},
	})
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile initial: %v", err)
	}

	// Saving again with PortForwards==nil (like legacy form submit) must preserve saved PortForwards.
	withoutRules := prof
	withoutRules.PortForwards = nil
	snapSaved, err := app.SaveRemoteProfile(withoutRules)
	if err != nil {
		t.Fatalf("SaveRemoteProfile preserve: %v", err)
	}
	if len(snapSaved.Profiles) != 1 || len(snapSaved.Profiles[0].PortForwards) != 1 || snapSaved.Profiles[0].PortForwards[0].LocalPort != fwdPort {
		t.Fatalf("expected omitted PortForwards to preserve existing rules, got %+v", snapSaved.Profiles)
	}

	hub := tunnel.NewPortForwardHub(prof.PortForwards)
	defer hub.Close()
	bridge, err := startViewerControlBridge(app)
	if err != nil {
		t.Fatalf("startViewerControlBridge: %v", err)
	}
	defer bridge.Close()

	active := &activeClientSession{
		profile:      prof,
		viewerBridge: bridge,
		fwdHub:       hub,
		usingBuiltIn: true,
	}
	app.setActiveSessionForTest(active)
	bridge.bindSession(active)

	initP := buildViewerInitPayload(prof, "127.0.0.1", 3389, bridge.Addr(), bridge.token)
	if len(initP.PortForwards) != 1 || initP.PortForwards[0].ID != "fwd-web" {
		t.Fatalf("expected viewer init payload to include portForwards, got %+v", initP.PortForwards)
	}

	conn, err := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial bridge: %v", err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
	time.Sleep(60 * time.Millisecond)

	bridge.SendStats(app.buildSessionViewSnapshot(active))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	scanner := bufio.NewScanner(conn)
	if !scanner.Scan() {
		t.Fatalf("expected initial stats frame: %v", scanner.Err())
	}
	var st1 viewerStatsPayload
	if err := json.Unmarshal(scanner.Bytes(), &st1); err != nil {
		t.Fatalf("unmarshal initial stats: %v", err)
	}
	if len(st1.PortForwards) != 1 || len(st1.PortForwardStatuses) != 1 || st1.PortForwardStatuses[0].LocalPort != fwdPort {
		t.Fatalf("expected forward rule status in initial stats, got %+v", st1)
	}
	if c, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwdPort), 200*time.Millisecond); dialErr != nil {
		t.Fatalf("expected initial forward listener %d to accept connections: %v", fwdPort, dialErr)
	} else {
		_ = c.Close()
	}

	// 1) Invalid reserved reverse port (3389) via IPC must emit port_forwards_failed and keep profile intact.
	_, _ = conn.Write([]byte(`{"cmd":"set_port_forwards","portForwards":[{"id":"bad","name":"RDP","direction":"reverse","enabled":true,"localPort":13389,"remotePort":3389}]}` + "\n"))
	gotFailed := false
	for !gotFailed {
		if !scanner.Scan() {
			t.Fatalf("expected port_forwards_failed frame, err=%v", scanner.Err())
		}
		var msg struct {
			Cmd     string `json:"cmd"`
			Message string `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &msg) == nil && msg.Cmd == "port_forwards_failed" {
			if msg.Message == "" {
				t.Fatalf("expected non-empty error message in port_forwards_failed")
			}
			gotFailed = true
		}
	}

	// 2) Valid live IPC update: disable fwd-web and add reverse rule; must persist & push fresh stats.
	updatePayload := fmt.Sprintf(`{"cmd":"set_port_forwards","portForwards":[{"id":"fwd-web","name":"Web","direction":"forward","enabled":false,"localPort":%d,"remotePort":8080},{"id":"rev-api","name":"API","direction":"reverse","enabled":true,"localPort":19000,"remotePort":%d}]}`, fwdPort, revPort)
	_, _ = conn.Write([]byte(updatePayload + "\n"))

	deadline := time.Now().Add(3 * time.Second)
	for {
		snap, err := app.GetRemoteClientSnapshot()
		if err == nil && len(snap.Profiles) == 1 && len(snap.Profiles[0].PortForwards) == 2 && !snap.Profiles[0].PortForwards[0].Enabled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for persisted port forwards, last snap=%+v", snap)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Verify fresh stats reflects 2 rules (fwd disabled, rev present) and forward listener stopped.
	var gotStats bool
	for !gotStats {
		if !scanner.Scan() {
			t.Fatalf("expected updated stats frame, err=%v", scanner.Err())
		}
		var msg viewerStatsPayload
		if json.Unmarshal(scanner.Bytes(), &msg) == nil && msg.Cmd == "stats" && len(msg.PortForwards) == 2 {
			gotStats = true
			if msg.PortForwards[0].Enabled || !msg.PortForwards[1].Enabled || msg.PortForwards[1].Direction != tunnel.PortForwardReverse {
				t.Fatalf("unexpected updated portForwards in stats: %+v", msg.PortForwards)
			}
		}
	}
	if c, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwdPort), 200*time.Millisecond); dialErr == nil {
		_ = c.Close()
		t.Fatalf("expected disabled forward port %d to refuse connections", fwdPort)
	}

	// 3) Explicit empty array [] clears rules cleanly (not treated as omitted).
	_, _ = conn.Write([]byte(`{"cmd":"set_port_forwards","portForwards":[]}` + "\n"))
	deadline2 := time.Now().Add(3 * time.Second)
	for {
		snap, err := app.GetRemoteClientSnapshot()
		if err == nil && len(snap.Profiles) == 1 && len(snap.Profiles[0].PortForwards) == 0 {
			break
		}
		if time.Now().After(deadline2) {
			t.Fatalf("timed out waiting for cleared port forwards, last snap=%+v", snap)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestDarwinProfilePairingNormalizationAndProbePersistence(t *testing.T) {
	stateDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-darwin-test`,
		stateDirOverride: stateDir,
	}

	pairedMac := &tunnel.PairHostResult{
		HostName:        "",
		HostFingerprint: strings.Repeat("AB", 32),
		ServerHost:      "relay.example.com",
		ServerPort:      34880,
		Room:            "mac-studio",
		Token:           "pair-tok",
		StreamPort:      34890,
		HostOS:          "darwin",
	}
	list, created := mergePairedRemoteProfile(nil, pairedMac)
	if len(list) != 1 || created.HostOS != "darwin" {
		t.Fatalf("expected paired HostOS=darwin profile, got %+v", created)
	}
	if created.SessionProtocol != SessionProtocolDirectStream {
		t.Fatalf("expected macOS host to default to DIRECT_STREAM, got %q", created.SessionProtocol)
	}
	_, createdWin := mergePairedRemoteProfile(nil, &tunnel.PairHostResult{
		HostName:        "Win-Desktop",
		HostFingerprint: strings.Repeat("EF", 32),
		ServerHost:      "relay.example.com",
		ServerPort:      34880,
		Room:            "win-desktop",
		Token:           "pair-win-tok",
		StreamPort:      34890,
		HostOS:          "windows",
	})
	if stdruntime.GOOS == "darwin" || stdruntime.GOOS == "linux" {
		if createdWin.SessionProtocol != SessionProtocolDirectStream {
			t.Fatalf("expected %s controller pairing windows host to default DIRECT_STREAM, got %q", stdruntime.GOOS, createdWin.SessionProtocol)
		}
	} else if createdWin.SessionProtocol != SessionProtocolRDP {
		t.Fatalf("expected windows controller pairing windows host to default RDP, got %q", createdWin.SessionProtocol)
	}
	_, createdLinux := mergePairedRemoteProfile(nil, &tunnel.PairHostResult{
		HostName:        "",
		HostFingerprint: strings.Repeat("55", 32),
		ServerHost:      "relay.example.com",
		ServerPort:      34880,
		Room:            "",
		Token:           "pair-linux-tok",
		StreamPort:      34890,
		HostOS:          "linux",
	})
	if createdLinux.HostOS != "linux" || createdLinux.SessionProtocol != SessionProtocolDirectStream || createdLinux.Name != "Linux 主机" {
		t.Fatalf("expected paired Linux host to default DIRECT_STREAM and Linux 主机, got %+v", createdLinux)
	}
	if !created.UseVirtualDisplay || created.PrivacyScreen || !created.AutoUnlockWindows {
		t.Fatalf("expected UseVirtualDisplay/AutoUnlockWindows=true and PrivacyScreen=false for paired macOS host, got %+v", created)
	}

	// Verify normalizeRemoteProfile enforces DIRECT_STREAM when HostOS == darwin while preserving display & unlock toggles.
	forced := normalizeRemoteProfile(RemoteHostProfile{
		Name:              "My Mac",
		HostOS:            "macOS",
		SessionProtocol:   SessionProtocolRDP,
		UseVirtualDisplay: true,
		PrivacyScreen:     true,
		AutoUnlockWindows: true,
		TunnelRoom:        "mac-mini",
	})
	if forced.HostOS != "darwin" || forced.SessionProtocol != SessionProtocolDirectStream || !forced.UseVirtualDisplay || !forced.PrivacyScreen || !forced.AutoUnlockWindows {
		t.Fatalf("expected normalizeRemoteProfile to preserve darwin virtual/privacy/unlock toggles while coercing protocol, got %+v", forced)
	}

	// Verify ProbeRemoteHosts persists newly discovered HostOS back to saved profile JSON.
	legacyProf := normalizeRemoteProfile(RemoteHostProfile{
		ID:                  "prof-mac-1",
		Name:                "Lab Mac",
		SessionProtocol:     SessionProtocolRDP,
		TransportMode:       TransportRelayOnly,
		TunnelServer:        "relay.example.com:34880",
		TunnelRoom:          "lab-mac",
		TunnelToken:         "tok",
		PeerCertFingerprint: strings.Repeat("CD", 32),
	})
	if err := saveRemoteProfilesAtomic(filepath.Join(stateDir, clientProfilesFileName), []RemoteHostProfile{legacyProf}); err != nil {
		t.Fatalf("save profiles: %v", err)
	}
	app.hostProbeFn = func(_ context.Context, targets []tunnel.HostProbeTarget) []tunnel.HostProbeResult {
		return []tunnel.HostProbeResult{
			{
				ProfileID: targets[0].ProfileID,
				Online:    true,
				LatencyMs: 22,
				HostOS:    "darwin",
			},
		}
	}
	snap, err := app.ProbeRemoteHost("prof-mac-1")
	if err != nil {
		t.Fatalf("ProbeRemoteHost: %v", err)
	}
	if len(snap.Profiles) != 1 || snap.Profiles[0].HostOS != "darwin" || snap.Profiles[0].SessionProtocol != SessionProtocolDirectStream {
		t.Fatalf("expected ProbeRemoteHost to persist HostOS=darwin and switch to DIRECT_STREAM, got %+v", snap.Profiles)
	}
	if snap.HostStatuses["prof-mac-1"].HostOS != "darwin" {
		t.Fatalf("expected live status HostOS=darwin, got %+v", snap.HostStatuses["prof-mac-1"])
	}
}

func TestResolveDesktopRecoveryDialPolicy(t *testing.T) {
	p2pProf := RemoteHostProfile{
		TransportMode:   "P2P_FIRST",
		AggressivePunch: true,
	}
	stale := resolveDesktopRecoveryDialPolicy(p2pProf, tunnel.HostProbeResult{
		Online:         true,
		HostLastSeenMs: 14000,
	}, 12*time.Second, false)
	if stale.HostConfirmedOnline || stale.MaxTotalTimeout != 3200*time.Millisecond || !stale.SkipUnreachableRelays {
		t.Fatalf("expected stale pre-restart probe to stay fast, got %+v", stale)
	}

	preRestartFreshLooking := resolveDesktopRecoveryDialPolicy(p2pProf, tunnel.HostProbeResult{
		Online:         true,
		HostLastSeenMs: 3000,
	}, 2500*time.Millisecond, false)
	if preRestartFreshLooking.HostConfirmedOnline || preRestartFreshLooking.MaxTotalTimeout != 3200*time.Millisecond {
		t.Fatalf("expected pre-restart registration <=3s ago at 2.5s elapsed to stay unconfirmed, got %+v", preRestartFreshLooking)
	}

	fresh := resolveDesktopRecoveryDialPolicy(p2pProf, tunnel.HostProbeResult{
		Online:         true,
		HostLastSeenMs: 600,
	}, 5*time.Second, false)
	if !fresh.HostConfirmedOnline || fresh.MaxTotalTimeout != 16000*time.Millisecond || fresh.SkipUnreachableRelays {
		t.Fatalf("expected confirmed online aggressive P2P profile to get 16s headroom without skipping relays, got %+v", fresh)
	}

	relayProf := RemoteHostProfile{
		TransportMode:   TransportRelayOnly,
		AggressivePunch: true,
	}
	relayPol := resolveDesktopRecoveryDialPolicy(relayProf, tunnel.HostProbeResult{
		Online:    true,
		LatencyMs: 25,
	}, 2*time.Second, false)
	if !relayPol.HostConfirmedOnline || relayPol.MaxTotalTimeout != 5000*time.Millisecond || relayPol.SkipUnreachableRelays {
		t.Fatalf("expected relay profile policy to get 5s budget without skipping relays, got %+v", relayPol)
	}
}

func TestDesktopReconnectBackoffAndDialPolicy(t *testing.T) {
	wantBackoffs := []struct {
		attempt int
		want    time.Duration
	}{
		{0, 1 * time.Second},
		{1, 1 * time.Second},
		{2, 2 * time.Second},
		{3, 5 * time.Second},
		{4, 10 * time.Second},
		{5, 15 * time.Second},
		{6, 30 * time.Second},
		{50, 30 * time.Second},
	}
	for _, tc := range wantBackoffs {
		if got := computeDesktopReconnectBackoff(tc.attempt); got != tc.want {
			t.Fatalf("attempt=%d: want backoff %v, got %v", tc.attempt, tc.want, got)
		}
	}

	p2pProf := RemoteHostProfile{
		TransportMode:   TransportP2PFirst,
		AggressivePunch: true,
	}
	relayProf := RemoteHostProfile{
		TransportMode:   TransportRelayOnly,
		AggressivePunch: true,
	}

	first := resolveDesktopTransientReconnectDialPolicy(p2pProf, 0, false)
	if !first.SkipUnreachableRelays || first.MaxTotalTimeout != 3600*time.Millisecond {
		t.Fatalf("expected fast first transient reconnect policy, got %+v", first)
	}
	retryRelay := resolveDesktopTransientReconnectDialPolicy(relayProf, 1, false)
	if retryRelay.SkipUnreachableRelays || retryRelay.MaxTotalTimeout != 5000*time.Millisecond {
		t.Fatalf("expected relay retry policy with 5s budget and all relays enabled, got %+v", retryRelay)
	}
	forcedP2P := resolveDesktopTransientReconnectDialPolicy(p2pProf, 0, true)
	if forcedP2P.SkipUnreachableRelays || forcedP2P.MaxTotalTimeout != 16000*time.Millisecond {
		t.Fatalf("expected forced aggressive P2P retry policy with 16s budget and all relays enabled, got %+v", forcedP2P)
	}
}

func TestMonitorClientSessionSurvivesFailedReconnectAndRecovers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "mgr-rec-srv",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:     srv.Addr().String(),
		ServerToken:    "mgr-rec-srv",
		Room:           "mgr-rec-room",
		Token:          "mgr-rec-tok",
		TargetAddr:     echoLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       t.TempDir(),
		AutoPinClients: true,
		LanPairPort:    -1,
		HostOS:         "windows",
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	var (
		bridgeConn net.Conn
		dialMu     sync.Mutex
		dialCount  int
		skipFlags  []bool
	)
	var app *App
	app = &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: t.TempDir(),
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			dialMu.Lock()
			dialCount++
			n := dialCount
			if n >= 2 {
				skipFlags = append(skipFlags, cfg.SkipUnreachableRelays)
			}
			dialMu.Unlock()
			if n == 2 || n == 3 {
				return nil, fmt.Errorf("simulated transient outage #%d", n)
			}
			cfg.BindIP = "127.0.0.1"
			return tunnel.StartClient(dCtx, cfg)
		},
		clientLaunchRdp: func(p RemoteHostProfile, hostAddr string, port int) (rdpLaunchResult, error) {
			bridge, bErr := startViewerControlBridge(app)
			if bErr != nil {
				return rdpLaunchResult{}, bErr
			}
			c, dErr := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
			if dErr != nil {
				bridge.Close()
				return rdpLaunchResult{}, dErr
			}
			bridgeConn = c
			_, _ = c.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
			time.Sleep(40 * time.Millisecond)
			return rdpLaunchResult{
				ViewerBridge: bridge,
				UsingBuiltIn: true,
			}, nil
		},
	}
	defer func() {
		if bridgeConn != nil {
			_ = bridgeConn.Close()
		}
		_, _ = app.DisconnectRemoteClient()
	}()

	_, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:                "rec-test-host",
		Name:              "Reconnect Test Host",
		SessionProtocol:   SessionProtocolRDP,
		TransportMode:     TransportRelayOnly,
		TunnelServer:      srv.Addr().String(),
		TunnelPort:        srvPort,
		TunnelRoom:        "mgr-rec-room",
		TunnelToken:       "mgr-rec-tok",
		TunnelServerToken: "mgr-rec-srv",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	if _, err := app.ConnectRemoteHost("rec-test-host"); err != nil {
		t.Fatalf("ConnectRemoteHost: %v", err)
	}

	reconnectCh := make(chan int, 4)
	go func() {
		sc := bufio.NewScanner(bridgeConn)
		for sc.Scan() {
			var msg struct {
				Cmd  string `json:"cmd"`
				Port int    `json:"port"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) == nil && msg.Cmd == "reconnect" && msg.Port > 0 {
				reconnectCh <- msg.Port
			}
		}
	}()

	app.clientMu.Lock()
	active := app.activeClients[sessionKeyForProfileID("rec-test-host")]
	initialSess := active.sess
	app.clientMu.Unlock()
	if initialSess == nil {
		t.Fatalf("expected initial active session")
	}

	// Simulate an abrupt tunnel drop without HostUpdating or SessionEnded.
	_ = initialSess.Close()

	// Wait until the first two reconnect attempts fail (leaving active.sess == nil),
	// verifying the monitor goroutine stays alive and enters backoff instead of exiting.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		app.clientMu.Lock()
		attempts := active.reconnectAttempts
		reconn := active.reconnecting
		curSess := active.sess
		nextAt := active.nextReconnectAt
		app.clientMu.Unlock()
		if attempts >= 2 {
			if !reconn || curSess != nil || nextAt.IsZero() {
				t.Fatalf("expected active reconnect backoff state with sess=nil, got reconn=%v sess=%v nextAt=%v", reconn, curSess, nextAt)
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Wait for automatic recovery on dial #4 (no manual retry sent).
	select {
	case port := <-reconnectCh:
		if port <= 0 {
			t.Fatalf("expected positive reconnect port, got %d", port)
		}
	case <-time.After(8 * time.Second):
		app.clientMu.Lock()
		t.Fatalf("timed out waiting for auto-reconnect after failed attempts: dialCount=%d attempts=%d reconn=%v sess=%v lastErr=%q",
			dialCount, active.reconnectAttempts, active.reconnecting, active.sess, active.lastError)
	}

	app.clientMu.Lock()
	reconn := active.reconnecting
	attempts := active.reconnectAttempts
	nextAt := active.nextReconnectAt
	curSess := active.sess
	lastErr := active.lastError
	app.clientMu.Unlock()
	if reconn || attempts != 0 || !nextAt.IsZero() || curSess == nil || lastErr != "" {
		t.Fatalf("expected clean recovered state, got reconn=%v attempts=%d nextAt=%v sessNil=%v lastErr=%q",
			reconn, attempts, nextAt, curSess == nil, lastErr)
	}

	dialMu.Lock()
	gotDials := dialCount
	gotSkips := append([]bool(nil), skipFlags...)
	dialMu.Unlock()
	if gotDials < 4 {
		t.Fatalf("expected at least 4 dials (initial + 2 failed + recovery), got %d", gotDials)
	}
	if len(gotSkips) < 3 || !gotSkips[0] || gotSkips[1] || gotSkips[2] {
		t.Fatalf("expected SkipUnreachableRelays=[true, false, false], got %v", gotSkips)
	}
}

func TestViewerNetworkConfigAndReconnectIPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "net-cfg-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:     srv.Addr().String(),
		Room:           "room-a",
		Token:          "net-cfg-tok",
		TargetAddr:     echoLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       t.TempDir(),
		AutoPinClients: true,
		HostOS:         "windows",
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	tmpDir := t.TempDir()
	var (
		bridgeConn  net.Conn
		initPayload viewerInitPayload
	)
	var app *App
	app = &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			cfg.BindIP = "127.0.0.1"
			return tunnel.StartClient(dCtx, cfg)
		},
		clientLaunchRdp: func(p RemoteHostProfile, hostAddr string, port int) (rdpLaunchResult, error) {
			bridge, bErr := startViewerControlBridge(app)
			if bErr != nil {
				return rdpLaunchResult{}, bErr
			}
			initPayload = buildViewerInitPayloadWithThemeAndPool(p, hostAddr, port, bridge.Addr(), bridge.token, uiThemeDark, false, app.viewerRelayPoolEntries())
			c, dErr := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
			if dErr != nil {
				bridge.Close()
				return rdpLaunchResult{}, dErr
			}
			bridgeConn = c
			_, _ = c.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
			time.Sleep(50 * time.Millisecond)
			return rdpLaunchResult{
				ViewerBridge: bridge,
				UsingBuiltIn: true,
			}, nil
		},
	}
	defer func() {
		if bridgeConn != nil {
			_ = bridgeConn.Close()
		}
		_, _ = app.DisconnectRemoteClient()
	}()

	poolRes, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		Name:  "测试中转",
		Addr:  srv.Addr().String(),
		Token: "net-cfg-tok",
	})
	if err != nil || len(poolRes.RelayPool) == 0 {
		t.Fatalf("SaveRelayPoolEntry: err=%v pool=%+v", err, poolRes.RelayPool)
	}
	poolID := poolRes.RelayPool[0].ID

	_, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	if _, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:              "net-cfg-1",
		Name:            "NetCfg Host",
		SessionProtocol: SessionProtocolRDP,
		TransportMode:   TransportP2PFirst,
		AutoSwitchRelay: true,
		AggressivePunch: true,
		RelayPoolIDs:    []string{poolID},
		TunnelPort:      srvPort,
		TunnelRoom:      "room-a",
		TunnelToken:     "net-cfg-tok",
	}); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	if _, err := app.ConnectRemoteHost("net-cfg-1"); err != nil {
		t.Fatalf("ConnectRemoteHost: %v", err)
	}
	if !initPayload.AutoSwitchRelay || !initPayload.AggressivePunch || initPayload.IdlePrewarmMode != tunnel.IdlePrewarmLan || initPayload.PunchStrength != tunnel.PunchStrengthAuto || !initPayload.HasTunnelToken || len(initPayload.RelayPool) == 0 {
		t.Fatalf("expected initPayload network metadata & relayPool, got %+v", initPayload)
	}

	reconnectCh := make(chan struct{}, 8)
	statsModeCh := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(bridgeConn)
		for sc.Scan() {
			var msg struct {
				Cmd           string `json:"cmd"`
				TransportMode string `json:"transportMode"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) == nil {
				if msg.Cmd == "reconnect" {
					reconnectCh <- struct{}{}
				} else if msg.Cmd == "stats" && msg.TransportMode != "" {
					select {
					case statsModeCh <- msg.TransportMode:
					default:
					}
				}
			}
		}
	}()

	// 1) Hot-toggle autoSwitchRelay=false, idlePrewarmMode=off, punchStrength=gentle without tunnel rebuild.
	autoOff := false
	prewarmOff := tunnel.IdlePrewarmOff
	strengthGentle := tunnel.PunchStrengthGentle
	if err := app.ApplyViewerNetworkConfig(viewerInboundCmd{
		Cmd:             "apply_network_config",
		AutoSwitchRelay: &autoOff,
		IdlePrewarmMode: &prewarmOff,
		PunchStrength:   &strengthGentle,
	}); err != nil {
		t.Fatalf("ApplyViewerNetworkConfig toggle: %v", err)
	}
	snap1, err := app.GetRemoteClientSnapshot()
	if err != nil || snap1.Session.AutoSwitchRelay || snap1.Session.IdlePrewarmMode != tunnel.IdlePrewarmOff || snap1.Session.PunchStrength != tunnel.PunchStrengthGentle || snap1.Session.AggressivePunch {
		t.Fatalf("expected updated AutoSwitchRelay=false/IdlePrewarmMode=off/PunchStrength=gentle in session view, got %+v (err=%v)", snap1.Session, err)
	}
	aggOff := false
	if err := app.ApplyViewerNetworkConfig(viewerInboundCmd{
		Cmd:             "apply_network_config",
		AggressivePunch: &aggOff,
	}); err != nil {
		t.Fatalf("ApplyViewerNetworkConfig legacy agg off: %v", err)
	}
	snap1b, err := app.GetRemoteClientSnapshot()
	if err != nil || snap1b.Session.AggressivePunch || snap1b.Session.PunchStrength != tunnel.PunchStrengthNone {
		t.Fatalf("expected legacy AggressivePunch=false to sync PunchStrength=none, got %+v (err=%v)", snap1b.Session, err)
	}

	// 2) Switch to RELAY_ONLY + ReconnectNow must persist mode, rebuild tunnel, and notify viewer reconnect.
	relayMode := TransportRelayOnly
	if err := app.ApplyViewerNetworkConfig(viewerInboundCmd{
		Cmd:           "apply_network_config",
		TransportMode: &relayMode,
		RelayPoolIDs:  &[]string{poolID},
		ReconnectNow:  true,
	}); err != nil {
		t.Fatalf("ApplyViewerNetworkConfig relay: %v", err)
	}
	select {
	case <-reconnectCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected reconnect IPC after switching transport mode")
	}

	// 3) ReconnectActiveSession triggers fresh tunnel reconnect cleanly.
	if err := app.ReconnectActiveSession(); err != nil {
		t.Fatalf("ReconnectActiveSession: %v", err)
	}
	select {
	case <-reconnectCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected reconnect IPC from ReconnectActiveSession")
	}
}

func TestViewerSessionBridgeSampleRatesPreservesWindow(t *testing.T) {
	b := &viewerSessionBridge{}
	t0 := time.Unix(1700000000, 0)

	rx0, tx0 := b.sampleRates(t0, 0, 0)
	if rx0 != 0 || tx0 != 0 {
		t.Fatalf("expected 0 initial rate, got rx=%d tx=%d", rx0, tx0)
	}

	// Sub-200ms burst must not advance the baseline window or lose bytes.
	rxDup, txDup := b.sampleRates(t0.Add(50*time.Millisecond), 120_000, 8_000)
	if rxDup != 0 || txDup != 0 {
		t.Fatalf("expected preserved previous rate (0) on sub-200ms burst, got rx=%d tx=%d", rxDup, txDup)
	}

	// Next valid sample at t0+1s should compute full 8 Mbps across the 1s interval.
	rx1, tx1 := b.sampleRates(t0.Add(time.Second), 1_000_000, 50_000)
	if rx1 != 1_000_000 || tx1 != 50_000 {
		t.Fatalf("expected rx=1000000 tx=50000 at 1s window, got rx=%d tx=%d", rx1, tx1)
	}

	// Another sub-200ms trigger after non-zero rate must keep 1_000_000 instead of zeroing out.
	rxBurst, txBurst := b.sampleRates(t0.Add(1100*time.Millisecond), 1_100_000, 55_000)
	if rxBurst != 1_000_000 || txBurst != 50_000 {
		t.Fatalf("expected previous non-zero rate preserved on <200ms call, got rx=%d tx=%d", rxBurst, txBurst)
	}

	// Subsequent 1s tick measures full 1_000_000..2_000_000 delta cleanly.
	rx2, tx2 := b.sampleRates(t0.Add(2*time.Second), 2_000_000, 100_000)
	if rx2 != 1_000_000 || tx2 != 50_000 {
		t.Fatalf("expected rx=1000000 tx=50000 on second 1s window, got rx=%d tx=%d", rx2, tx2)
	}
}

func TestBankRetiredSessionLockedAndSnapshotPreservesTraffic(t *testing.T) {
	sess1 := &tunnel.ClientSession{}
	sess2 := &tunnel.ClientSession{}
	active := &activeClientSession{
		profile: RemoteHostProfile{
			ID:              "p-traffic",
			Name:            "Traffic Host",
			SessionProtocol: SessionProtocolDirectStream,
			TransportMode:   TransportP2PFirst,
		},
		sess: sess1,
	}

	app := &App{}
	app.setActiveSessionForTest(active)

	// Bank once; a second bank for the same session pointer must be deduplicated.
	active.bankRetiredSessionLocked(sess1, tunnel.TunnelStatus{BytesSent: 1_500, BytesReceived: 2_500_000})
	active.bankRetiredSessionLocked(sess1, tunnel.TunnelStatus{BytesSent: 9_999, BytesReceived: 9_999_999})

	// Simulate brief recovery window when active.sess == nil.
	active.sess = nil
	snapMid := app.buildSessionViewSnapshot(active)
	if snapMid.BytesSent != 1_500 || snapMid.BytesReceived != 2_500_000 {
		t.Fatalf("expected banked cumulative bytes while sess=nil, got sent=%d recv=%d", snapMid.BytesSent, snapMid.BytesReceived)
	}

	// Replace with sess2, then retire sess2 too; totals must accumulate monotonically.
	active.sess = sess2
	active.bankRetiredSessionLocked(sess2, tunnel.TunnelStatus{BytesSent: 500, BytesReceived: 1_000_000})
	snapAfter := app.buildSessionViewSnapshot(active)
	if snapAfter.BytesSent != 2_000 || snapAfter.BytesReceived != 3_500_000 {
		t.Fatalf("expected cumulative bytes sent=2000 recv=3500000, got sent=%d recv=%d", snapAfter.BytesSent, snapAfter.BytesReceived)
	}
}

func TestAndroidHostProfileNormalizationAndPairing(t *testing.T) {
	prof := normalizeRemoteProfile(RemoteHostProfile{
		HostOS:          "android",
		SessionProtocol: SessionProtocolRDP,
		TunnelRoom:      "phone-1",
	})
	if prof.HostOS != "android" {
		t.Fatalf("expected hostOs=android, got %q", prof.HostOS)
	}
	if prof.SessionProtocol != SessionProtocolDirectStream {
		t.Fatalf("expected SessionProtocolDirectStream for android host, got %q", prof.SessionProtocol)
	}

	merged, created := mergePairedRemoteProfile(nil, &tunnel.PairHostResult{
		HostFingerprint: strings.Repeat("AB", 32),
		Room:            "pixel-room",
		Token:           "tok-1",
		HostOS:          "android",
		ServerPort:      34880,
		TargetPort:      3389,
		StreamPort:      34890,
	})
	if len(merged) != 1 {
		t.Fatalf("expected 1 merged profile, got %d", len(merged))
	}
	if created.HostOS != "android" || created.SessionProtocol != SessionProtocolDirectStream {
		t.Fatalf("unexpected android paired profile metadata: %+v", created)
	}
	if created.Fullscreen || created.DynamicResolution || created.UseVirtualDisplay || created.AutoUnlockWindows {
		t.Fatalf("expected non-fullscreen/non-dynamic/non-vdd defaults for paired android host, got %+v", created)
	}

	// Paired host with physical screen metadata propagates dimensions and keeps auto mode by default.
	merged2, created2 := mergePairedRemoteProfile(nil, &tunnel.PairHostResult{
		HostFingerprint: strings.Repeat("CD", 32),
		Room:            "s23-room",
		Token:           "tok-2",
		HostOS:          "android",
		ScreenWidth:     1440,
		ScreenHeight:    3088,
		ServerPort:      34880,
		TargetPort:      3389,
		StreamPort:      34890,
	})
	if len(merged2) != 1 || created2.HostScreenWidth != 1440 || created2.HostScreenHeight != 3088 {
		t.Fatalf("expected HostScreenWidth=1440 HostScreenHeight=3088, got %+v", created2)
	}
	if created2.AndroidResolutionMode != AndroidResModeAuto || created2.Width != 0 || created2.Height != 0 {
		t.Fatalf("expected default auto tier with 0x0 on paired android profile, got %+v", created2)
	}
}

func TestAndroid5TierResolutionPolicyAndViewerIPCRoundTrip(t *testing.T) {
	if got := NormalizeAndroidResolutionMode("2k"); got != AndroidResMode2560 {
		t.Fatalf("expected 2k -> 2560, got %q", got)
	}
	if got := NormalizeAndroidResolutionMode("1080p"); got != AndroidResMode1920 {
		t.Fatalf("expected 1080p -> 1920, got %q", got)
	}
	if got := NormalizeAndroidResolutionMode(""); got != AndroidResModeAuto {
		t.Fatalf("expected empty -> auto, got %q", got)
	}

	w1280, h1280 := ComputeAndroidTierDimensions(1440, 3088, "1280")
	if w1280 != 596 || h1280 != 1280 {
		t.Fatalf("1440x3088 @ 1280 = %dx%d, want 596x1280", w1280, h1280)
	}
	w1920, h1920 := ComputeAndroidTierDimensions(1440, 3088, "1920")
	if w1920 != 896 || h1920 != 1920 {
		t.Fatalf("1440x3088 @ 1920 = %dx%d, want 896x1920", w1920, h1920)
	}
	w2560, h2560 := ComputeAndroidTierDimensions(1440, 3088, "2560")
	if w2560 != 1194 || h2560 != 2560 {
		t.Fatalf("1440x3088 @ 2560 = %dx%d, want 1194x2560", w2560, h2560)
	}
	wNat, hNat := ComputeAndroidTierDimensions(1440, 3088, "native")
	if wNat != 1440 || hNat != 3088 {
		t.Fatalf("1440x3088 @ native = %dx%d, want 1440x3088", wNat, hNat)
	}
	wFhdNat, hFhdNat := ComputeAndroidTierDimensions(1080, 2400, "2560")
	if wFhdNat != 1080 || hFhdNat != 2400 {
		t.Fatalf("1080x2400 @ 2560 = %dx%d, want 1080x2400", wFhdNat, hFhdNat)
	}

	normFixed := normalizeRemoteProfile(RemoteHostProfile{
		ID:                    "andr-1",
		Name:                  "S23 Ultra",
		SessionProtocol:       SessionProtocolDirectStream,
		TransportMode:         TransportP2PFirst,
		TunnelServer:          "203.0.113.10",
		TunnelPort:            34880,
		TunnelRoom:            "s23-room",
		TunnelToken:           "tok",
		HostOS:                "android",
		HostScreenWidth:       1440,
		HostScreenHeight:      3088,
		AndroidResolutionMode: "1920",
		AndroidKeepUnlocked:   true,
		AndroidDimScreen:      true,
		AndroidBottomNav:      true,
	})
	if normFixed.Width != 896 || normFixed.Height != 1920 {
		t.Fatalf("expected normalized fixed android tier 896x1920, got %dx%d", normFixed.Width, normFixed.Height)
	}
	if !normFixed.AndroidKeepUnlocked || !normFixed.AndroidDimScreen || !normFixed.AndroidBottomNav {
		t.Fatalf("expected Android toggles to stay enabled after normalization: %+v", normFixed)
	}

	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}
	if _, err := app.SaveRemoteProfile(normFixed); err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}
	initP := buildViewerInitPayload(normFixed, "127.0.0.1", 55001, "127.0.0.1:1234", "tok")
	if initP.HostScreenWidth != 1440 || initP.HostScreenHeight != 3088 || initP.AndroidResolutionMode != "1920" ||
		!initP.AndroidKeepUnlocked || !initP.AndroidDimScreen || !initP.AndroidBottomNav {
		t.Fatalf("unexpected Android viewer init payload: %+v", initP)
	}

	bridge, err := startViewerControlBridge(app)
	if err != nil {
		t.Fatalf("startViewerControlBridge: %v", err)
	}
	defer bridge.Close()
	active := &activeClientSession{profile: normFixed, viewerBridge: bridge, usingBuiltIn: true}
	app.setActiveSessionForTest(active)
	bridge.bindSession(active)

	conn, err := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial viewer bridge: %v", err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
	_, _ = conn.Write([]byte(`{"cmd":"save_display","width":1440,"height":3088,"hostScreenWidth":1440,"hostScreenHeight":3088,"androidResolutionMode":"native","scalePercent":0,"fullscreen":false,"interceptSystemKeys":true,"androidKeepUnlocked":true,"androidDimScreen":false,"androidBottomNav":true}` + "\n"))
	time.Sleep(120 * time.Millisecond)

	saved, err := loadRemoteProfilesFromPath(app.clientProfilesFilePath())
	if err != nil || len(saved) != 1 {
		t.Fatalf("loadRemoteProfiles: len=%d err=%v", len(saved), err)
	}
	if saved[0].AndroidResolutionMode != "native" || saved[0].Width != 1440 || saved[0].Height != 3088 {
		t.Fatalf("expected save_display to persist android native 1440x3088, got %+v", saved[0])
	}
	if !saved[0].AndroidKeepUnlocked || saved[0].AndroidDimScreen || !saved[0].AndroidBottomNav {
		t.Fatalf("expected save_display to persist Android toggles (keep=true, dim=false, bottomNav=true), got %+v", saved[0])
	}
}

func TestLinuxScaleModeNormalizeInitAndSaveDisplay(t *testing.T) {
	if got := NormalizeLinuxScaleMode(""); got != LinuxScaleModeProportional {
		t.Fatalf("expected proportional default, got %q", got)
	}
	if got := NormalizeLinuxScaleMode("FRACTIONAL"); got != LinuxScaleModeFractional {
		t.Fatalf("expected fractional, got %q", got)
	}
	if got := NormalizeLinuxScaleMode("unknown"); got != LinuxScaleModeProportional {
		t.Fatalf("expected proportional fallback, got %q", got)
	}

	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}
	prof := RemoteHostProfile{
		ID:                "p-linux-scale",
		Name:              "Ubuntu",
		HostOS:            "linux",
		SessionProtocol:   "DIRECT_STREAM",
		TransportMode:     "P2P_FIRST",
		TunnelServer:      "127.0.0.1:1234",
		TunnelToken:       "tok",
		UseVirtualDisplay: true,
		ScalePercent:      150,
	}
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile init: %v", err)
	}
	norm := normalizeRemoteProfile(prof)
	if norm.LinuxScaleMode != LinuxScaleModeProportional {
		t.Fatalf("expected default proportional, got %q", norm.LinuxScaleMode)
	}
	initP := buildViewerInitPayload(norm, "127.0.0.1", 34890, "127.0.0.1:5000", "tok")
	if initP.LinuxScaleMode != LinuxScaleModeProportional {
		t.Fatalf("expected init payload linuxScaleMode=proportional, got %q", initP.LinuxScaleMode)
	}

	bridge, err := startViewerControlBridge(app)
	if err != nil {
		t.Fatalf("startViewerControlBridge: %v", err)
	}
	defer bridge.Close()
	active := &activeClientSession{profile: norm, viewerBridge: bridge, usingBuiltIn: true}
	app.setActiveSessionForTest(active)
	bridge.bindSession(active)

	conn, err := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial viewer bridge: %v", err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
	_, _ = conn.Write([]byte(`{"cmd":"save_display","width":2800,"height":1752,"scalePercent":150,"linuxScaleMode":"fractional","fullscreen":true,"useVirtualDisplay":true}` + "\n"))
	time.Sleep(120 * time.Millisecond)

	saved, err := loadRemoteProfilesFromPath(app.clientProfilesFilePath())
	if err != nil || len(saved) != 1 {
		t.Fatalf("loadRemoteProfiles: len=%d err=%v", len(saved), err)
	}
	if saved[0].LinuxScaleMode != LinuxScaleModeFractional {
		t.Fatalf("expected save_display to persist linuxScaleMode=fractional, got %+v", saved[0])
	}
}

func TestViewerSaveDisplayPersistsHostVideoEncoders(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
		stateDirOverride: tmpDir,
	}
	prof := RemoteHostProfile{
		ID:              "p-enc-persist",
		Name:            "WinPC",
		HostOS:          "windows",
		SessionProtocol: "DIRECT_STREAM",
		TransportMode:   "P2P_FIRST",
		TunnelServer:    "127.0.0.1:1234",
		TunnelToken:     "tok",
	}
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile init: %v", err)
	}
	bridge, err := startViewerControlBridge(app)
	if err != nil {
		t.Fatalf("startViewerControlBridge: %v", err)
	}
	defer bridge.Close()
	sess := &activeClientSession{profile: prof, viewerBridge: bridge, usingBuiltIn: true}
	app.setActiveSessionForTest(sess)
	bridge.bindSession(sess)

	conn, err := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial bridge: %v", err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
	_, _ = conn.Write([]byte(`{"cmd":"save_display","width":1920,"height":1080,"scalePercent":100,"fullscreen":false,"interceptSystemKeys":true,"videoEncoder":"gpu:nvidia","hostVideoEncoders":{"supported":true,"detected":true,"cpuAvailable":true,"hardwareEncoders":[{"id":"gpu:nvidia","vendor":"nvidia","adapterName":"NVIDIA GeForce GTX 1070","supportsHevc":true,"supportsH264":true},{"id":"gpu:intel","vendor":"intel","adapterName":"Intel(R) HD Graphics 630","supportsHevc":true,"supportsH264":true}]}}` + "\n"))
	time.Sleep(120 * time.Millisecond)

	saved, err := loadRemoteProfilesFromPath(app.clientProfilesFilePath())
	if err != nil || len(saved) != 1 {
		t.Fatalf("loadRemoteProfiles: len=%d err=%v", len(saved), err)
	}
	if saved[0].VideoEncoder != "gpu:nvidia" {
		t.Fatalf("expected videoEncoder=gpu:nvidia, got enc=%q", saved[0].VideoEncoder)
	}
	if saved[0].HostVideoEncoders == nil || !saved[0].HostVideoEncoders.Detected || len(saved[0].HostVideoEncoders.HardwareEncoders) != 2 {
		t.Fatalf("expected save_display to persist both hardware encoders, got %+v", saved[0].HostVideoEncoders)
	}

	// Switching videoEncoder via SaveRemoteProfile without re-sending hostVideoEncoders must preserve both hardware encoders.
	_, err = app.SaveRemoteProfile(RemoteHostProfile{
		ID:              prof.ID,
		Name:            prof.Name,
		HostOS:          "windows",
		SessionProtocol: "DIRECT_STREAM",
		TransportMode:   "P2P_FIRST",
		TunnelServer:    "127.0.0.1:1234",
		TunnelToken:     "tok",
		VideoEncoder:    "cpu",
	})
	if err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}
	reloaded, err := loadRemoteProfilesFromPath(app.clientProfilesFilePath())
	if err != nil || len(reloaded) != 1 {
		t.Fatalf("reloadRemoteProfiles: len=%d err=%v", len(reloaded), err)
	}
	if reloaded[0].VideoEncoder != "cpu" || reloaded[0].HostVideoEncoders == nil || len(reloaded[0].HostVideoEncoders.HardwareEncoders) != 2 {
		t.Fatalf("expected SaveRemoteProfile to preserve hostVideoEncoders after switching to cpu, got enc=%q caps=%+v", reloaded[0].VideoEncoder, reloaded[0].HostVideoEncoders)
	}
}

func TestActiveSessionTransientNoticeExpiresAndClears(t *testing.T) {
	sess := &activeClientSession{
		profile: RemoteHostProfile{ID: "p-notice", Name: "S25U"},
	}

	sess.setTransientNoticeLocked("已重新建立串流传输链路", 4*time.Second)
	now := time.Now()
	if got := sess.effectiveNoticeLocked(now); got != "已重新建立串流传输链路" {
		t.Fatalf("expected transient notice immediately visible, got %q", got)
	}
	if got := sess.effectiveNoticeLocked(now.Add(5 * time.Second)); got != "" {
		t.Fatalf("expected transient notice expired after TTL, got %q", got)
	}

	// Clearing via empty notice drops any lingering disruption banner immediately.
	sess.setTransientNoticeLocked("网络波动，正在尝试恢复", 6*time.Second)
	sess.setTransientNoticeLocked("", 4*time.Second)
	if got := sess.effectiveNoticeLocked(time.Now()); got != "" {
		t.Fatalf("expected empty notice clear, got %q", got)
	}

	// Persistent sessionEnded notice must not auto-expire.
	sess.sessionEnded = true
	sess.setTransientNoticeLocked("当前远控已被接管", 0)
	if got := sess.effectiveNoticeLocked(time.Now().Add(time.Hour)); got != "当前远控已被接管" {
		t.Fatalf("expected persistent sessionEnded notice preserved, got %q", got)
	}
}

func TestMultiSessionConcurrentHostsAndMuteWhenUnfocused(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{
		stateDirOverride: tmpDir,
		pipeName:         `\\.\pipe\nonexistent-test-pipe`,
	}

	saveProfile := func(name, host string, port int, proto string) RemoteHostProfile {
		snap, err := app.SaveRemoteProfile(RemoteHostProfile{
			Name:            name,
			Host:            host,
			Port:            port,
			SessionProtocol: proto,
			TransportMode:   TransportDirectTCP,
			Width:           1280,
			Height:          720,
		})
		if err != nil {
			t.Fatalf("SaveRemoteProfile(%s): %v", name, err)
		}
		for _, p := range snap.Profiles {
			if p.Name == name {
				return p
			}
		}
		t.Fatalf("profile %s missing from snapshot", name)
		return RemoteHostProfile{}
	}
	p1 := saveProfile("Host-One", "192.168.1.11", 3389, SessionProtocolRDP)
	p2 := saveProfile("Host-Two", "192.168.1.12", 3390, SessionProtocolRDP)

	bridges := make(map[string]*viewerSessionBridge)
	app.clientLaunchRdp = func(prof RemoteHostProfile, targetHost string, targetPort int) (rdpLaunchResult, error) {
		b, err := startViewerControlBridge(app)
		if err != nil {
			return rdpLaunchResult{}, err
		}
		bridges[prof.ID] = b
		return rdpLaunchResult{
			ViewerBridge: b,
			UsingBuiltIn: true,
		}, nil
	}
	defer func() {
		_, _ = app.DisconnectRemoteClient()
	}()

	if _, err := app.ConnectRemoteHost(p1.ID); err != nil {
		t.Fatalf("ConnectRemoteHost p1: %v", err)
	}
	snapBoth, err := app.ConnectRemoteHost(p2.ID)
	if err != nil {
		t.Fatalf("ConnectRemoteHost p2: %v", err)
	}
	if len(snapBoth.Sessions) != 2 {
		t.Fatalf("expected 2 concurrent sessions, got %d (%+v)", len(snapBoth.Sessions), snapBoth.Sessions)
	}

	dialBridge := func(b *viewerSessionBridge) net.Conn {
		c, err := net.DialTimeout("tcp", b.Addr(), 2*time.Second)
		if err != nil {
			t.Fatalf("dial bridge: %v", err)
		}
		_, _ = c.Write([]byte(`{"cmd":"hello","token":"` + b.token + `"}` + "\n"))
		return c
	}
	c1 := dialBridge(bridges[p1.ID])
	defer c1.Close()
	c2 := dialBridge(bridges[p2.ID])
	defer c2.Close()
	time.Sleep(60 * time.Millisecond)

	// Bridge 1 saves muteWhenUnfocused=true; only p1 should persist it.
	_, _ = c1.Write([]byte(`{"cmd":"save_display","width":1280,"height":720,"scalePercent":0,"fullscreen":false,"interceptSystemKeys":true,"muteWhenUnfocused":true}` + "\n"))
	time.Sleep(120 * time.Millisecond)

	profiles, err := loadRemoteProfilesFromPath(app.clientProfilesFilePath())
	if err != nil || len(profiles) != 2 {
		t.Fatalf("loadRemoteProfiles: len=%d err=%v", len(profiles), err)
	}
	byID := make(map[string]RemoteHostProfile)
	for _, p := range profiles {
		byID[p.ID] = p
	}
	if !byID[p1.ID].MuteWhenUnfocused {
		t.Fatalf("expected p1.MuteWhenUnfocused=true, got false")
	}
	if byID[p2.ID].MuteWhenUnfocused {
		t.Fatalf("expected p2.MuteWhenUnfocused=false, got true")
	}

	// Verify buildViewerInitPayload carries MuteWhenUnfocused.
	initP := buildViewerInitPayload(byID[p1.ID], "127.0.0.1", 3389, bridges[p1.ID].Addr(), bridges[p1.ID].token)
	if !initP.MuteWhenUnfocused {
		t.Fatalf("expected init payload MuteWhenUnfocused=true")
	}

	// Drain initial stats before testing targeted FocusRemoteHost(p1.ID).
	_ = c1.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	tmpBuf := make([]byte, 4096)
	_, _ = c1.Read(tmpBuf)
	_ = c2.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	_, _ = c2.Read(tmpBuf)

	if ok := app.FocusRemoteHost(p1.ID); !ok {
		t.Fatalf("FocusRemoteHost(p1.ID) returned false")
	}
	_ = c1.SetReadDeadline(time.Now().Add(1 * time.Second))
	n1, err := c1.Read(tmpBuf)
	if err != nil || !strings.Contains(string(tmpBuf[:n1]), `"cmd":"focus"`) {
		t.Fatalf("expected p1 bridge to receive focus cmd, err=%v data=%q", err, string(tmpBuf[:n1]))
	}
	_ = c2.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
	n2, _ := c2.Read(tmpBuf)
	if strings.Contains(string(tmpBuf[:n2]), `"cmd":"focus"`) {
		t.Fatalf("expected p2 bridge NOT to receive focus cmd for p1, got %q", string(tmpBuf[:n2]))
	}

	// Disconnecting p1 must keep p2 alive; DisconnectRemoteClient closes p2 too.
	afterOne, err := app.DisconnectRemoteHost(p1.ID)
	if err != nil {
		t.Fatalf("DisconnectRemoteHost(p1.ID): %v", err)
	}
	if len(afterOne.Sessions) != 1 || afterOne.Sessions[0].ProfileID != p2.ID {
		t.Fatalf("expected only p2 active after disconnecting p1, got %+v", afterOne.Sessions)
	}
	afterAll, err := app.DisconnectRemoteClient()
	if err != nil {
		t.Fatalf("DisconnectRemoteClient: %v", err)
	}
	if len(afterAll.Sessions) != 0 || afterAll.Session.Active {
		t.Fatalf("expected 0 active sessions after DisconnectRemoteClient, got sessions=%+v session=%+v", afterAll.Sessions, afterAll.Session)
	}
}

// waitPortForwardStatusesSettled waits briefly when reverse rule sync is still in flight
// ("正在同步到被控端..."), while failing immediately on any real port-forward error.
func waitPortForwardStatusesSettled(
	t *testing.T,
	contextLabel string,
	initial []tunnel.PortForwardRuleStatus,
	refresh func() ([]tunnel.PortForwardRuleStatus, error),
) {
	t.Helper()
	statuses := initial
	deadline := time.Now().Add(3 * time.Second)
	for {
		transient := false
		for _, st := range statuses {
			if st.Error == "" {
				continue
			}
			if st.Error == "正在同步到被控端..." {
				transient = true
				continue
			}
			t.Fatalf("unexpected port forward rule error during %s (%s): %s", contextLabel, st.RuleID, st.Error)
		}
		if !transient {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for port forward sync during %s: %+v", contextLabel, statuses)
		}
		time.Sleep(25 * time.Millisecond)
		next, err := refresh()
		if err != nil {
			t.Fatalf("refresh port forward snapshot during %s: %v", contextLabel, err)
		}
		statuses = next
	}
}

func TestStandalonePortForwardMultiDeviceAndRemoteDisconnectPreservation(t *testing.T) {
	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "standalone-pf-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	startEcho := func(prefix string) (net.Listener, int) {
		ln, lErr := net.Listen("tcp", "127.0.0.1:0")
		if lErr != nil {
			t.Fatalf("listen echo %s: %v", prefix, lErr)
		}
		go func() {
			for {
				c, aErr := ln.Accept()
				if aErr != nil {
					return
				}
				go func(nc net.Conn) {
					defer nc.Close()
					buf := make([]byte, 512)
					for {
						n, rErr := nc.Read(buf)
						if n > 0 {
							_, _ = nc.Write([]byte(prefix + ":" + string(buf[:n])))
						}
						if rErr != nil {
							return
						}
					}
				}(c)
			}
		}()
		return ln, ln.Addr().(*net.TCPAddr).Port
	}

	reservePort := func() int {
		ln, lErr := net.Listen("tcp", "127.0.0.1:0")
		if lErr != nil {
			t.Fatalf("reservePort: %v", lErr)
		}
		p := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		return p
	}

	echo1Ln, echo1Port := startEcho("h1")
	defer echo1Ln.Close()
	echo2Ln, echo2Port := startEcho("h2")
	defer echo2Ln.Close()

	host1, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "standalone-pf-room-1",
		Token:       "standalone-pf-tok-1",
		ServerToken: "standalone-pf-srv-tok",
		TargetAddr:  echo1Ln.Addr().String(),
		BindIP:      "127.0.0.1",
		StateDir:    t.TempDir(),
		HostOS:      "windows",
	})
	if err != nil {
		t.Fatalf("StartHost 1: %v", err)
	}
	defer host1.Close()
	go func() { _ = host1.Run(ctx) }()

	host2, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "standalone-pf-room-2",
		Token:       "standalone-pf-tok-2",
		ServerToken: "standalone-pf-srv-tok",
		TargetAddr:  echo2Ln.Addr().String(),
		BindIP:      "127.0.0.1",
		StateDir:    t.TempDir(),
		HostOS:      "linux",
	})
	if err != nil {
		t.Fatalf("StartHost 2: %v", err)
	}
	defer host2.Close()
	go func() { _ = host2.Run(ctx) }()

	var bridgeConn net.Conn
	var app *App
	app = &App{
		pipeName:         `\\.\pipe\nonexistent-standalone-pf-pipe`,
		stateDirOverride: t.TempDir(),
		clientDialFn: func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
			cfg.BindIP = "127.0.0.1"
			return tunnel.StartClient(dCtx, cfg)
		},
		clientLaunchRdp: func(p RemoteHostProfile, hostAddr string, port int) (rdpLaunchResult, error) {
			bridge, bErr := startViewerControlBridge(app)
			if bErr != nil {
				return rdpLaunchResult{}, bErr
			}
			c, dErr := net.DialTimeout("tcp", bridge.Addr(), 2*time.Second)
			if dErr != nil {
				bridge.Close()
				return rdpLaunchResult{}, dErr
			}
			bridgeConn = c
			_, _ = c.Write([]byte(`{"cmd":"hello","token":"` + bridge.token + `"}` + "\n"))
			time.Sleep(40 * time.Millisecond)
			return rdpLaunchResult{
				ViewerBridge: bridge,
				UsingBuiltIn: true,
			}, nil
		},
	}
	defer func() {
		if bridgeConn != nil {
			_ = bridgeConn.Close()
		}
		_, _ = app.DisconnectRemoteClient()
		_, _ = app.StopAllStandalonePortForwards()
	}()

	_, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	var srvPort int
	_, _ = fmt.Sscanf(srvPortStr, "%d", &srvPort)

	fwd1Port := reservePort()
	fwd2Port := reservePort()
	rev1RemotePort := reservePort()
	ctrlEchoLn, ctrlEchoPort := startEcho("ctrl")
	defer ctrlEchoLn.Close()

	p1 := RemoteHostProfile{
		ID:              "pf-host-1",
		Name:            "PF-Host-1",
		SessionProtocol: SessionProtocolRDP,
		TransportMode:   TransportP2PFirst,
		TunnelServer:    srv.Addr().String(),
		TunnelPort:      srvPort,
		TunnelRoom:      "standalone-pf-room-1",
		TunnelToken:     "standalone-pf-tok-1",
		RelayServers:    []tunnel.RelayServerEntry{{Addr: srv.Addr().String(), Token: "standalone-pf-srv-tok"}},
		PortForwards: []tunnel.PortForwardRule{
			{ID: "f1", Name: "Echo1", Direction: tunnel.PortForwardForward, Enabled: true, LocalPort: fwd1Port, RemotePort: echo1Port},
			{ID: "r1", Name: "Rev1", Direction: tunnel.PortForwardReverse, Enabled: true, LocalPort: ctrlEchoPort, RemotePort: rev1RemotePort},
		},
	}
	p2 := RemoteHostProfile{
		ID:              "pf-host-2",
		Name:            "PF-Host-2",
		SessionProtocol: SessionProtocolRDP,
		TransportMode:   TransportP2PFirst,
		TunnelServer:    srv.Addr().String(),
		TunnelPort:      srvPort,
		TunnelRoom:      "standalone-pf-room-2",
		TunnelToken:     "standalone-pf-tok-2",
		RelayServers:    []tunnel.RelayServerEntry{{Addr: srv.Addr().String(), Token: "standalone-pf-srv-tok"}},
		PortForwards: []tunnel.PortForwardRule{
			{ID: "f2", Name: "Echo2", Direction: tunnel.PortForwardForward, Enabled: true, LocalPort: fwd2Port, RemotePort: echo2Port},
		},
	}
	if _, err := app.SaveRemoteProfile(p1); err != nil {
		t.Fatalf("SaveRemoteProfile p1: %v", err)
	}
	if _, err := app.SaveRemoteProfile(p2); err != nil {
		t.Fatalf("SaveRemoteProfile p2: %v", err)
	}

	// Start standalone port forwards on BOTH devices simultaneously without remote control.
	snap1, err := app.StartStandalonePortForward(p1.ID)
	if err != nil {
		t.Fatalf("StartStandalonePortForward p1: %v", err)
	}
	if len(snap1.StandalonePortForwards) != 1 || !snap1.StandalonePortForwards[0].Connected {
		t.Fatalf("expected p1 standalone PF connected, got %+v", snap1.StandalonePortForwards)
	}
	if host1.IsRemoteControlled() {
		t.Fatalf("standalone PF must NOT mark host1 as remote-controlled")
	}

	snap2, err := app.StartStandalonePortForward(p2.ID)
	if err != nil {
		t.Fatalf("StartStandalonePortForward p2: %v", err)
	}
	if len(snap2.StandalonePortForwards) != 2 {
		t.Fatalf("expected 2 concurrent standalone PF devices, got %+v", snap2.StandalonePortForwards)
	}
	if len(snap2.Sessions) != 0 {
		t.Fatalf("expected 0 remote-control sessions, got %+v", snap2.Sessions)
	}

	assertForward := func(conn net.Conn, msg, want string) {
		t.Helper()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, wErr := conn.Write([]byte(msg)); wErr != nil {
			t.Fatalf("write %q: %v", msg, wErr)
		}
		buf := make([]byte, len(want))
		if _, rErr := io.ReadFull(conn, buf); rErr != nil {
			t.Fatalf("read %q: %v", want, rErr)
		}
		if string(buf) != want {
			t.Fatalf("forward echo mismatch: got %q want %q", string(buf), want)
		}
	}

	// Keep an active forward TCP connection open on p1 across remote control connect & disconnect!
	liveFwd1, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwd1Port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial p1 forward port: %v", err)
	}
	defer liveFwd1.Close()
	assertForward(liveFwd1, "before-rc", "h1:before-rc")

	liveFwd2, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwd2Port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial p2 forward port: %v", err)
	}
	defer liveFwd2.Close()
	assertForward(liveFwd2, "ping2", "h2:ping2")

	// Cross-device local forward port collision must be rejected cleanly.
	if _, cErr := app.SaveProfilePortForwards(p2.ID, []tunnel.PortForwardRule{
		{ID: "f2-dup", Name: "Dup", Direction: tunnel.PortForwardForward, Enabled: true, LocalPort: fwd1Port, RemotePort: echo2Port},
	}); cErr == nil {
		t.Fatalf("expected cross-device LocalPort conflict to fail")
	}

	// Connect remote control to p1 while standalone PF is running.
	rcSnap, err := app.ConnectRemoteHost(p1.ID)
	if err != nil {
		t.Fatalf("ConnectRemoteHost p1: %v", err)
	}
	if !rcSnap.Session.Active || len(rcSnap.StandalonePortForwards) != 2 {
		t.Fatalf("expected active RC session alongside 2 standalone PF views, got rc=%v pf=%d", rcSnap.Session.Active, len(rcSnap.StandalonePortForwards))
	}
	assertForward(liveFwd1, "during-rc", "h1:during-rc")

	// Disconnect remote control on p1: BOTH p1 and p2 standalone PF + live TCP connections must survive!
	afterDisc, err := app.DisconnectRemoteHost(p1.ID)
	if err != nil {
		t.Fatalf("DisconnectRemoteHost p1: %v", err)
	}
	if len(afterDisc.Sessions) != 0 || len(afterDisc.StandalonePortForwards) != 2 {
		t.Fatalf("expected 0 RC sessions and 2 standalone PF preserved after RC disconnect, got rc=%d pf=%d",
			len(afterDisc.Sessions), len(afterDisc.StandalonePortForwards))
	}
	assertForward(liveFwd1, "after-rc-disconnect", "h1:after-rc-disconnect")
	assertForward(liveFwd2, "still-alive-2", "h2:still-alive-2")

	// Wait briefly for reverse listener on host1 and test reverse traffic after RC disconnect too!
	revConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rev1RemotePort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial p1 reverse port after RC disconnect: %v", err)
	}
	defer revConn.Close()
	assertForward(revConn, "rev-after-rc", "ctrl:rev-after-rc")

	// Stopping p1 standalone PF closes p1 only, leaving p2 untouched.
	afterStop1, err := app.StopStandalonePortForward(p1.ID)
	if err != nil {
		t.Fatalf("StopStandalonePortForward p1: %v", err)
	}
	if len(afterStop1.StandalonePortForwards) != 1 || afterStop1.StandalonePortForwards[0].ProfileID != p2.ID {
		t.Fatalf("expected only p2 remaining after stopping p1, got %+v", afterStop1.StandalonePortForwards)
	}
	assertForward(liveFwd2, "after-stop-p1", "h2:after-stop-p1")

	// Start RC first on p1 (no standalone PF) with an active TCP connection already open,
	// turn ON standalone PF mid-RC: port forwarding must transfer cleanly without bind conflict,
	// work immediately over standalone, survive RC disconnect, and later hand back to RC!
	if _, err := app.ConnectRemoteHost(p1.ID); err != nil {
		t.Fatalf("ConnectRemoteHost p1 second round: %v", err)
	}
	rcLiveBeforeHandoff, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwd1Port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial p1 forward port during RC before standalone handoff: %v", err)
	}
	defer rcLiveBeforeHandoff.Close()
	assertForward(rcLiveBeforeHandoff, "rc-pre-handoff", "h1:rc-pre-handoff")

	midSnap, err := app.StartStandalonePortForward(p1.ID)
	if err != nil {
		t.Fatalf("StartStandalonePortForward p1 mid-RC: %v", err)
	}
	standaloneStatusesFor := func(snap RemoteClientSnapshot, profileID string) []tunnel.PortForwardRuleStatus {
		for _, view := range snap.StandalonePortForwards {
			if view.ProfileID == profileID {
				return view.PortForwardStatuses
			}
		}
		return nil
	}
	waitPortForwardStatusesSettled(t, "mid-RC standalone handoff", standaloneStatusesFor(midSnap, p1.ID), func() ([]tunnel.PortForwardRuleStatus, error) {
		snap, sErr := app.GetRemoteClientSnapshot()
		return standaloneStatusesFor(snap, p1.ID), sErr
	})
	standaloneAfterHandoff, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwd1Port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial p1 forward port right after mid-RC standalone handoff: %v", err)
	}
	defer standaloneAfterHandoff.Close()
	assertForward(standaloneAfterHandoff, "mid-rc-standalone", "h1:mid-rc-standalone")

	// Disconnecting RC while standalone is ON must keep standaloneAfterHandoff working!
	if _, err := app.DisconnectRemoteHost(p1.ID); err != nil {
		t.Fatalf("DisconnectRemoteHost p1 with mid-RC standalone enabled: %v", err)
	}
	assertForward(standaloneAfterHandoff, "post-rc-disc", "h1:post-rc-disc")

	// Reconnect RC, then turn OFF standalone PF mid-RC:
	// port forwarding (both forward & reverse) must seamlessly hand back to the open RC session!
	if _, err := app.ConnectRemoteHost(p1.ID); err != nil {
		t.Fatalf("ConnectRemoteHost p1 third round: %v", err)
	}
	afterHandoffBack, err := app.StopStandalonePortForward(p1.ID)
	if err != nil {
		t.Fatalf("StopStandalonePortForward p1 mid-RC handoff back: %v", err)
	}
	if !afterHandoffBack.Session.Active || len(afterHandoffBack.StandalonePortForwards) != 1 {
		t.Fatalf("expected active RC + p2 standalone only after handoff back, got rc=%v pf=%d",
			afterHandoffBack.Session.Active, len(afterHandoffBack.StandalonePortForwards))
	}
	waitPortForwardStatusesSettled(t, "handoff back to RC", afterHandoffBack.Session.PortForwardStatuses, func() ([]tunnel.PortForwardRuleStatus, error) {
		snap, sErr := app.GetRemoteClientSnapshot()
		return snap.Session.PortForwardStatuses, sErr
	})

	rcRestoredFwd, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwd1Port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial p1 forward port after handoff back to RC: %v", err)
	}
	defer rcRestoredFwd.Close()
	assertForward(rcRestoredFwd, "restored-fwd", "h1:restored-fwd")

	var rcRestoredRev net.Conn
	revDeadline := time.Now().Add(3 * time.Second)
	for {
		rcRestoredRev, err = net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rev1RemotePort), 400*time.Millisecond)
		if err == nil {
			break
		}
		if time.Now().After(revDeadline) {
			t.Fatalf("dial p1 reverse port after handoff back to RC: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer rcRestoredRev.Close()
	assertForward(rcRestoredRev, "restored-rev", "ctrl:restored-rev")

	// Disconnecting RC now (without standalone PF active) must tear down p1 port forwarding cleanly.
	if _, err := app.DisconnectRemoteHost(p1.ID); err != nil {
		t.Fatalf("DisconnectRemoteHost p1 after handoff back: %v", err)
	}
	if c, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwd1Port), 250*time.Millisecond); dErr == nil {
		_ = c.Close()
		t.Fatalf("expected p1 forward listener %d to close after RC disconnect", fwd1Port)
	}
}

func TestDesktopPunchStrengthSyncPersistenceAndLWW(t *testing.T) {
	dir := t.TempDir()
	peerCliFP := strings.Repeat("a", 64)
	app := &App{
		pipeName:         `\\.\pipe\nonexistent-policy-sync-test`,
		stateDirOverride: dir,
	}
	hostStore := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(dir), []string{peerCliFP})
	if !hostStore.PinOrUpdatePeer(peerCliFP, "Peer-PC", "pc", "", true) {
		t.Fatal("PinOrUpdatePeer failed")
	}

	prof := normalizeRemoteProfile(RemoteHostProfile{
		ID:                    "sync-dev-1",
		Name:                  "Sync Device",
		TransportMode:         TransportP2PFirst,
		PunchStrength:         tunnel.PunchStrengthAuto,
		TunnelServer:          "relay.example.com:34880",
		TunnelPort:            34880,
		TunnelRoom:            "sync-room",
		TunnelToken:           "sync-tok",
		PeerCertFingerprint:   strings.Repeat("b", 64),
		PeerClientFingerprint: peerCliFP,
	})
	if _, err := app.SaveRemoteProfile(prof); err != nil {
		t.Fatalf("SaveRemoteProfile initial: %v", err)
	}
	profPath := filepath.Join(dir, clientProfilesFileName)
	list, err := loadRemoteProfilesFromPath(profPath)
	if err != nil || len(list) != 1 {
		t.Fatalf("loadRemoteProfilesFromPath: len=%d err=%v", len(list), err)
	}
	if list[0].PunchStrengthUpdatedAtMs != 0 {
		t.Fatalf("expected default auto profile timestamp=0, got %d", list[0].PunchStrengthUpdatedAtMs)
	}

	// Changing punchStrength bumps timestamp and writes local host TrustedClientStore.
	edited := list[0]
	edited.PunchStrength = tunnel.PunchStrengthGentle
	if _, err := app.SaveRemoteProfile(edited); err != nil {
		t.Fatalf("SaveRemoteProfile gentle: %v", err)
	}
	list, err = loadRemoteProfilesFromPath(profPath)
	if err != nil {
		t.Fatalf("reload after gentle: %v", err)
	}
	ts1 := list[0].PunchStrengthUpdatedAtMs
	if list[0].PunchStrength != tunnel.PunchStrengthGentle || ts1 <= 0 {
		t.Fatalf("expected gentle with positive timestamp, got %+v", list[0])
	}
	if hs, hts := hostStore.GetPeerPunchStrength(peerCliFP); hs != tunnel.PunchStrengthGentle || hts != ts1 {
		// Re-open store because it caches dynamic records in memory.
		reloadedHost := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(dir), []string{peerCliFP})
		if gs, gts := reloadedHost.GetPeerPunchStrength(peerCliFP); gs != tunnel.PunchStrengthGentle || gts != ts1 {
			t.Fatalf("expected host store (%q, %d), got (%q, %d)", tunnel.PunchStrengthGentle, ts1, gs, gts)
		}
	}

	// Saving again without changing punchStrength preserves timestamp.
	same := list[0]
	same.Name = "Sync Device Renamed"
	if _, err := app.SaveRemoteProfile(same); err != nil {
		t.Fatalf("SaveRemoteProfile rename: %v", err)
	}
	list, _ = loadRemoteProfilesFromPath(profPath)
	if list[0].PunchStrengthUpdatedAtMs != ts1 {
		t.Fatalf("expected unchanged timestamp %d, got %d", ts1, list[0].PunchStrengthUpdatedAtMs)
	}

	// Remote tunnel sync ignores stale timestamp and adopts newer timestamp without re-bumping.
	app.applySyncedPunchStrengthFromTunnel(prof.ID, tunnel.PunchStrengthAggressive, ts1-1)
	list, _ = loadRemoteProfilesFromPath(profPath)
	if list[0].PunchStrength != tunnel.PunchStrengthGentle || list[0].PunchStrengthUpdatedAtMs != ts1 {
		t.Fatalf("stale sync must be ignored, got %+v", list[0])
	}

	ts2 := ts1 + 5000
	app.applySyncedPunchStrengthFromTunnel(prof.ID, tunnel.PunchStrengthAggressive, ts2)
	list, _ = loadRemoteProfilesFromPath(profPath)
	if list[0].PunchStrength != tunnel.PunchStrengthAggressive || list[0].PunchStrengthUpdatedAtMs != ts2 || !list[0].AggressivePunch {
		t.Fatalf("expected adopted aggressive/%d, got %+v", ts2, list[0])
	}

	// reconcilePunchStrengthFromHostStore pulls newer host-stored value before dialing.
	ts3 := ts2 + 5000
	reloadedHost := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(dir), []string{peerCliFP})
	if ok, _, _ := reloadedHost.UpdatePeerPunchStrength(peerCliFP, tunnel.PunchStrengthGentle, ts3); !ok {
		t.Fatal("UpdatePeerPunchStrength ts3 failed")
	}
	cand := list[0]
	app.reconcilePunchStrengthFromHostStore(dir, &cand)
	if cand.PunchStrength != tunnel.PunchStrengthGentle || cand.PunchStrengthUpdatedAtMs != ts3 || cand.AggressivePunch {
		t.Fatalf("expected reconciled gentle/%d, got %+v", ts3, cand)
	}

	// Legacy profile with empty PeerClientFingerprint still syncs via PeerCertFingerprint <-> PeerHostFingerprint.
	peerHostFP := strings.Repeat("c", 64)
	legacyCliFP := strings.Repeat("d", 64)
	reloadedHost.PinOrUpdatePeer(legacyCliFP, "Legacy-Tab", "tablet", peerHostFP, true)
	legacyProf := normalizeRemoteProfile(RemoteHostProfile{
		ID:                  "sync-legacy-1",
		Name:                "Legacy-Tab",
		TransportMode:       TransportP2PFirst,
		PunchStrength:       tunnel.PunchStrengthAuto,
		TunnelServer:        "relay.example.com:34880",
		TunnelPort:          34880,
		TunnelRoom:          "legacy-room",
		TunnelToken:         "legacy-tok",
		PeerCertFingerprint: peerHostFP,
	})
	if _, err := app.SaveRemoteProfile(legacyProf); err != nil {
		t.Fatalf("SaveRemoteProfile legacy: %v", err)
	}
	ts4 := ts3 + 5000
	app.maybeConsumePeerPunchStrengths([]tunnel.AuthorizedClientInfo{
		{
			Fingerprint:              legacyCliFP,
			PeerHostFingerprint:      peerHostFP,
			PunchStrength:            tunnel.PunchStrengthGentle,
			PunchStrengthUpdatedAtMs: ts4,
		},
	})
	list, _ = loadRemoteProfilesFromPath(profPath)
	foundLegacy := false
	for _, p := range list {
		if p.ID == "sync-legacy-1" {
			foundLegacy = true
			if p.PunchStrength != tunnel.PunchStrengthGentle || p.PunchStrengthUpdatedAtMs != ts4 || p.AggressivePunch {
				t.Fatalf("expected legacy profile synced gentle/%d, got %+v", ts4, p)
			}
		}
	}
	if !foundLegacy {
		t.Fatal("legacy profile missing after maybeConsumePeerPunchStrengths")
	}
}
