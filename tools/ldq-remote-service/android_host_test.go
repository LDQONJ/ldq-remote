package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestNormalizeHostOSAndroid(t *testing.T) {
	cases := map[string]string{
		"android":   "android",
		" ANDROID ": "android",
		"darwin":    "darwin",
		"macOS":     "darwin",
		"windows":   "windows",
		"linux":     "linux",
		"unknown":   "",
	}
	for raw, want := range cases {
		if got := NormalizeHostOS(raw); got != want {
			t.Fatalf("NormalizeHostOS(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestControlStatusBlobRoundtripAndroidHost(t *testing.T) {
	room := "android-room-1"
	hostFP := strings.Repeat("a1", 32)
	token := "room-secret-token"
	controllers := []RemoteControllerInfo{
		{
			SessionID:   "sess-1",
			ClientFP:    strings.Repeat("b2", 32),
			DeviceName:  "My PC",
			DeviceType:  "pc",
			HostOS:      "windows",
			Protocol:    "stream",
			StartedAtMs: 1700000000000,
		},
	}

	blob := SealHostControlStatusFull(room, hostFP, token, 7, "android", false, controllers)
	if blob == "" {
		t.Fatal("expected non-empty control status blob")
	}
	gen, hostOS, gotCtrls, ok := OpenHostControlStatusWithMeta(room, hostFP, token, blob)
	if !ok {
		t.Fatal("OpenHostControlStatusWithMeta failed")
	}
	if gen != 7 || hostOS != "android" {
		t.Fatalf("expected gen=7 hostOS=android, got gen=%d hostOS=%q", gen, hostOS)
	}
	if len(gotCtrls) != 1 || gotCtrls[0].SessionID != "sess-1" {
		t.Fatalf("unexpected decoded controllers: %+v", gotCtrls)
	}
}

func TestHostServiceDisableAutoStreamerAuthTokenAndManagement(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	defer ln.Close()

	authResult := make(chan string, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		msgType, payload, readErr := readFramedPacket(conn)
		if readErr != nil || msgType != streamMsgAuth {
			return
		}
		authResult <- string(payload)
	}()

	stateDir := t.TempDir()
	clientFP := strings.Repeat("cd", 32)
	const wantAuthToken = "loopback-secret-token-1234"
	svc, err := StartHost(HostConfig{
		HostName:            "TestPhone",
		TargetAddr:          "off",
		StreamTargetAddr:    ln.Addr().String(),
		StreamAuthToken:     wantAuthToken,
		DisableAutoStreamer: true,
		StateDir:            stateDir,
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("StartHost failed: %v", err)
	}
	defer svc.Close()

	wantRoom := FormatDefaultRoom("TestPhone", svc.Fingerprint())
	if svc.EffectiveRoom() != wantRoom {
		t.Fatalf("expected EffectiveRoom %q, got %q", wantRoom, svc.EffectiveRoom())
	}
	if svc.EffectiveToken() == "" {
		t.Fatal("expected generated EffectiveToken")
	}
	if svc.HostName() != "TestPhone" {
		t.Fatalf("expected HostName TestPhone, got %q", svc.HostName())
	}

	c, err := svc.dialDirectStreamer()
	if err != nil {
		t.Fatalf("dialDirectStreamer failed: %v", err)
	}
	_ = c.Close()

	select {
	case gotTok := <-authResult:
		if gotTok != wantAuthToken {
			t.Fatalf("auth token mismatch: got %q, want %q", gotTok, wantAuthToken)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for MSG_AUTH from dialDirectStreamer")
	}

	// Verify TrustedClients / RenameClient / UnpinClient helpers.
	svc.trusted.PinWithDeviceMeta(clientFP, "Office-PC", "pc")
	trusted := svc.TrustedClients()
	if len(trusted) != 1 || trusted[0].Name != "Office-PC" {
		t.Fatalf("unexpected trusted list after pin: %+v", trusted)
	}
	if !svc.RenameClient(clientFP, "Home-Mac") {
		t.Fatal("expected RenameClient to succeed")
	}
	trusted = svc.TrustedClients()
	if len(trusted) != 1 || trusted[0].Name != "Home-Mac" {
		t.Fatalf("unexpected trusted list after rename: %+v", trusted)
	}
	if !svc.UnpinClient(clientFP) {
		t.Fatal("expected UnpinClient to succeed")
	}
	if got := svc.TrustedClients(); len(got) != 0 {
		t.Fatalf("expected empty trusted list after unpin, got %+v", got)
	}
}

func TestStartHostReloadsPersistedHostTokenAfterPairingRestart(t *testing.T) {
	stateDir := t.TempDir()
	svc1, err := StartHost(HostConfig{
		HostName:            "TestPhone",
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		StateDir:            stateDir,
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("first StartHost failed: %v", err)
	}
	tok1 := svc1.EffectiveToken()
	if len(tok1) < 12 {
		svc1.Close()
		t.Fatalf("expected generated host token len >= 12, got %q", tok1)
	}
	clientFP := strings.Repeat("ab", 32)
	svc1.trusted.PinWithDeviceMeta(clientFP, "Paired-PC", "pc")
	_ = svc1.Close()

	svc2, err := StartHost(HostConfig{
		HostName:            "TestPhone",
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		StateDir:            stateDir,
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("second StartHost failed: %v", err)
	}
	defer svc2.Close()

	if got := svc2.EffectiveToken(); got != tok1 {
		t.Fatalf("expected restarted host to reload persisted token %q, got %q", tok1, got)
	}

	// Preserve static AllowClients behavior when no host.token exists on disk.
	staticDir := t.TempDir()
	staticSvc, err := StartHost(HostConfig{
		HostName:            "StaticAllowHost",
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		StateDir:            staticDir,
		AllowClients:        []string{clientFP},
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("static allowlist StartHost failed: %v", err)
	}
	defer staticSvc.Close()

	if got := staticSvc.EffectiveToken(); got != "" {
		t.Fatalf("expected empty token for static AllowClients without host.token file, got %q", got)
	}
}

func TestAndroidScreenDimensionsBlobProbeAndPairPropagation(t *testing.T) {
	room := "android-screen-room"
	hostFP := strings.Repeat("aa", 32)
	token := "android-screen-tok"
	blob := SealHostControlStatusFullWithScreen(room, hostFP, token, 9, "android", false, 1440, 3088, nil)
	if blob == "" {
		t.Fatal("expected non-empty control status blob")
	}
	gen, hos, updating, sw, sh, _, ok := OpenHostControlStatusFullWithScreen(room, hostFP, token, blob)
	if !ok || gen != 9 || hos != "android" || updating || sw != 1440 || sh != 3088 {
		t.Fatalf("unexpected decoded status with screen: ok=%v gen=%d os=%q upd=%v sw=%d sh=%d", ok, gen, hos, updating, sw, sh)
	}

	srvToken := "android-srv-secret"
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      srvToken,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	hostSvc, err := StartHost(HostConfig{
		HostName:            "Galaxy S23 Ultra",
		ScreenWidth:         1440,
		ScreenHeight:        3088,
		Room:                room,
		Token:               token,
		ServerToken:         srvToken,
		RelayServers:        []RelayServerEntry{{Addr: srv.Addr().String(), Token: srvToken}},
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		StateDir:            t.TempDir(),
		LanPairPort:         -2,
		BindIP:              "127.0.0.1",
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	waitDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitDeadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		ready := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	pairSt, err := hostSvc.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	pairRes, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      t.TempDir(),
		DeviceName:       "Tab Controller",
		PinCode:          pairSt.PinCode,
		ServerAddr:       srv.Addr().String(),
		ServerToken:      srvToken,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: hostSvc.BoundLanPairPort(),
		Timeout:          6 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost: %v", err)
	}
	if pairRes.HostOS != CurrentHostOS() || pairRes.ScreenWidth != 1440 || pairRes.ScreenHeight != 3088 {
		t.Fatalf("expected pair result hostOs=%q screen=1440x3088, got os=%q screen=%dx%d",
			CurrentHostOS(), pairRes.HostOS, pairRes.ScreenWidth, pairRes.ScreenHeight)
	}

	// Simulate orientation flip reported via UpdateScreenSize -> reflected in probe blob.
	hostSvc.UpdateScreenSize(3088, 1440)
	time.Sleep(150 * time.Millisecond)

	probeRes := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:        "p-android",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             room,
			Token:            token,
			ServerToken:      srvToken,
			PeerFingerprint:  hostSvc.Fingerprint(),
			IdentityDir:      t.TempDir(),
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		},
	})
	if len(probeRes) != 1 || !probeRes[0].Online {
		t.Fatalf("expected online probe result, got %+v", probeRes)
	}
	if probeRes[0].HostOS != CurrentHostOS() || probeRes[0].ScreenWidth != 3088 || probeRes[0].ScreenHeight != 1440 {
		t.Fatalf("expected probed hostOs=%q screen=3088x1440, got os=%q screen=%dx%d",
			CurrentHostOS(), probeRes[0].HostOS, probeRes[0].ScreenWidth, probeRes[0].ScreenHeight)
	}
}

func TestOnDemandStreamConsentRejectAcceptAndHeartbeatReset(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const srvToken = "srv-tok-consent"
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      srvToken,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	const room = "consent-room-1"
	const token = "consent-secret-tok"
	hostSvc, err := StartHost(HostConfig{
		HostName:                   "Galaxy S22 Ultra",
		ServerAddr:                 srv.Addr().String(),
		Room:                       room,
		Token:                      token,
		ServerToken:                srvToken,
		RelayServers:               []RelayServerEntry{{Addr: srv.Addr().String(), Token: srvToken}},
		TargetAddr:                 "off",
		StreamTargetAddr:           "pending",
		DisableAutoStreamer:        true,
		OnDemandStream:             true,
		RegisterIntervalSec:        12,
		StandbyRegisterIntervalSec: 25,
		StateDir:                   t.TempDir(),
		LanPairPort:                -1,
		BindIP:                     "127.0.0.1",
		AutoPinClients:             true,
		STUNProbeAddrs:             []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()

	if hostSvc.registerInterval != 25*time.Second {
		t.Fatalf("expected initial standby registerInterval=25s, got %v", hostSvc.registerInterval)
	}
	go func() { _ = hostSvc.Run(ctx) }()

	waitDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitDeadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		ready := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	clientDir := t.TempDir()
	startTestClient := func(label string) *ClientSession {
		sess, err := StartClient(ctx, ClientConfig{
			ServerAddr:       srv.Addr().String(),
			Room:             room,
			Token:            token,
			ServerToken:      srvToken,
			RelayServers:     []RelayServerEntry{{Addr: srv.Addr().String(), Token: srvToken}},
			Mode:             ModeRelay,
			PeerFingerprint:  hostSvc.Fingerprint(),
			IdentityDir:      clientDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			PunchTimeout:     2 * time.Second,
			DialTimeout:      3 * time.Second,
			MaxTotalTimeout:  6 * time.Second,
		})
		if err != nil {
			t.Fatalf("StartClient(%s): %v", label, err)
		}
		return sess
	}
	cliSess := startTestClient("1")
	defer cliSess.Close()

	streamAddr := fmt.Sprintf("127.0.0.1:%d", cliSess.LocalStreamPort())

	// 1. Rejection flow: client receives 0x0D awaiting consent, then 0x0B consent_rejected.
	s1, err := net.DialTimeout("tcp", streamAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial local stream proxy(1): %v", err)
	}

	pollCtx1, pollCancel1 := context.WithTimeout(ctx, 3*time.Second)
	ev1, err := hostSvc.PollStreamConsent(pollCtx1)
	pollCancel1()
	if err != nil {
		t.Fatalf("PollStreamConsent(1): %v", err)
	}
	if ev1.Type != "request" || ev1.ReqID == 0 {
		t.Fatalf("unexpected consent event 1: %+v", ev1)
	}

	_ = s1.SetReadDeadline(time.Now().Add(3 * time.Second))
	m1, p1, err := readFramedPacket(s1)
	if err != nil || m1 != streamMsgHostAwaitingConsent {
		t.Fatalf("expected 0x0D awaiting consent packet, got type=%#x err=%v", m1, err)
	}
	var awaitPayload hostAwaitingConsentWirePayload
	if err := json.Unmarshal(p1, &awaitPayload); err != nil || awaitPayload.TimeoutSec != 45 {
		t.Fatalf("unexpected awaiting consent payload %q err=%v", string(p1), err)
	}

	if !hostSvc.RespondStreamConsent(ev1.ReqID, false, SessionEndedReasonConsentRejected, "", "") {
		t.Fatal("expected RespondStreamConsent reject to resolve pending request")
	}

	_ = s1.SetReadDeadline(time.Now().Add(3 * time.Second))
	m2, p2, err := readFramedPacket(s1)
	if err != nil || m2 != streamMsgSessionEnded {
		t.Fatalf("expected 0x0B session ended packet, got type=%#x err=%v", m2, err)
	}
	reason, _ := decodeSessionEndedPayload(p2)
	if reason != SessionEndedReasonConsentRejected {
		t.Fatalf("expected reason=%q, got %q", SessionEndedReasonConsentRejected, reason)
	}
	_ = s1.Close()
	cliSess.Close()

	// 2. Acceptance flow: dial a fresh client session, launch local mock streamer, respond accept=true, verify bridging.
	cliSess2 := startTestClient("2")
	defer cliSess2.Close()
	streamAddr2 := fmt.Sprintf("127.0.0.1:%d", cliSess2.LocalStreamPort())

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock streamer: %v", err)
	}
	defer ln.Close()
	streamerGotHello := make(chan byte, 1)
	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		t1, authP, rErr := readFramedPacket(conn)
		if rErr != nil || t1 != streamMsgAuth || string(authP) != "consent-tok-99" {
			return
		}
		t2, _, rErr2 := readFramedPacket(conn)
		if rErr2 == nil {
			streamerGotHello <- t2
		}
		_ = writeFramedPacket(conn, 0x02, []byte{0, 1, 0, 1, 0, 1, 0, 1, 60, 0})
	}()

	s2, err := net.DialTimeout("tcp", streamAddr2, 3*time.Second)
	if err != nil {
		t.Fatalf("dial local stream proxy(2): %v", err)
	}
	defer s2.Close()

	pollCtx2, pollCancel2 := context.WithTimeout(ctx, 3*time.Second)
	ev2, err := hostSvc.PollStreamConsent(pollCtx2)
	pollCancel2()
	if err != nil || ev2.Type != "request" {
		t.Fatalf("PollStreamConsent(2): ev=%+v err=%v", ev2, err)
	}

	_ = s2.SetReadDeadline(time.Now().Add(3 * time.Second))
	mAwait2, _, err := readFramedPacket(s2)
	if err != nil || mAwait2 != streamMsgHostAwaitingConsent {
		t.Fatalf("expected 0x0D packet on s2, got %#x err=%v", mAwait2, err)
	}

	if !hostSvc.RespondStreamConsent(ev2.ReqID, true, "", ln.Addr().String(), "consent-tok-99") {
		t.Fatal("expected RespondStreamConsent accept to resolve pending request")
	}

	// Send MSG_HELLO from client and verify mock streamer receives it and client gets MSG_VIDEO_INFO back.
	_ = writeFramedPacket(s2, streamMsgHello, make([]byte, 9))
	select {
	case gotType := <-streamerGotHello:
		if gotType != streamMsgHello {
			t.Fatalf("expected mock streamer to receive MSG_HELLO, got %#x", gotType)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for mock streamer to receive MSG_HELLO")
	}

	_ = s2.SetReadDeadline(time.Now().Add(3 * time.Second))
	mVid, _, err := readFramedPacket(s2)
	if err != nil || mVid != 0x02 {
		t.Fatalf("expected client to receive MSG_VIDEO_INFO (0x02), got %#x err=%v", mVid, err)
	}

	// Verify heartbeat reset channel flips back cleanly between active (12s) and standby (25s).
	if got := hostSvc.effectiveRegIntervalForTarget(ln.Addr().String()); got != 12*time.Second {
		t.Fatalf("expected active register interval 12s, got %v", got)
	}
	hostSvc.SetStreamTarget("pending", "")
	if got := hostSvc.effectiveRegIntervalForTarget("pending"); got != 25*time.Second {
		t.Fatalf("expected standby register interval 25s, got %v", got)
	}
	_ = s2.Close()
	cliSess2.Close()

	// 3. Takeover while waiting for consent emits a "cancelled" event for prev ReqID and closes prior stream.
	cliSess3 := startTestClient("3")
	defer cliSess3.Close()
	streamAddr3 := fmt.Sprintf("127.0.0.1:%d", cliSess3.LocalStreamPort())

	s3a, err := net.DialTimeout("tcp", streamAddr3, 3*time.Second)
	if err != nil {
		t.Fatalf("dial local stream proxy 3a: %v", err)
	}
	defer s3a.Close()
	_ = writeFramedPacket(s3a, streamMsgHello, make([]byte, 9))

	pollCtx3, pollCancel3 := context.WithTimeout(ctx, 3*time.Second)
	ev3, err := hostSvc.PollStreamConsent(pollCtx3)
	pollCancel3()
	if err != nil || ev3.Type != "request" || ev3.ReqID == 0 {
		t.Fatalf("PollStreamConsent(3a): ev=%+v err=%v", ev3, err)
	}
	_ = s3a.SetReadDeadline(time.Now().Add(3 * time.Second))
	if mAwait3a, _, err := readFramedPacket(s3a); err != nil || mAwait3a != streamMsgHostAwaitingConsent {
		t.Fatalf("expected 0x0D awaiting consent on s3a, got type=%#x err=%v", mAwait3a, err)
	}

	s3b, err := net.DialTimeout("tcp", streamAddr3, 3*time.Second)
	if err != nil {
		t.Fatalf("dial local stream proxy 3b: %v", err)
	}
	defer s3b.Close()
	_ = writeFramedPacket(s3b, streamMsgHello, make([]byte, 9))

	pollCtxCancel, pollCancelCancel := context.WithTimeout(ctx, 3*time.Second)
	evCancel, err := hostSvc.PollStreamConsent(pollCtxCancel)
	pollCancelCancel()
	if err != nil || evCancel.Type != "cancelled" || evCancel.ReqID != ev3.ReqID || evCancel.Reason != SessionEndedReasonTakenOver {
		t.Fatalf("expected cancelled event reqID=%d reason=%q, got ev=%+v err=%v", ev3.ReqID, SessionEndedReasonTakenOver, evCancel, err)
	}

	pollCtx4, pollCancel4 := context.WithTimeout(ctx, 3*time.Second)
	ev4, err := hostSvc.PollStreamConsent(pollCtx4)
	pollCancel4()
	if err != nil || ev4.Type != "request" || ev4.ReqID <= ev3.ReqID {
		t.Fatalf("expected replacement consent request after takeover, got ev=%+v err=%v", ev4, err)
	}

	_ = s3a.SetReadDeadline(time.Now().Add(3 * time.Second))
	mEnd3a, pEnd3a, err := readFramedPacket(s3a)
	if err != nil || mEnd3a != streamMsgSessionEnded {
		t.Fatalf("expected 0x0B session ended on s3a after takeover, got type=%#x err=%v", mEnd3a, err)
	}
	if endReason, _ := decodeSessionEndedPayload(pEnd3a); endReason != SessionEndedReasonTakenOver {
		t.Fatalf("expected takeover reason=%q on s3a, got %q", SessionEndedReasonTakenOver, endReason)
	}
	_ = hostSvc.RespondStreamConsent(ev4.ReqID, false, SessionEndedReasonConsentRejected, "", "")
}

func TestActiveServiceConnCountTracksPortForwardAndWallpaperSeparately(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const srvToken = "srv-tok-service-conns"
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      srvToken,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	const room = "active-service-conns-room"
	const token = "active-service-conns-tok"
	hostSvc, err := StartHost(HostConfig{
		HostName:                   "Galaxy Tab S9",
		ServerAddr:                 srv.Addr().String(),
		Room:                       room,
		Token:                      token,
		ServerToken:                srvToken,
		RelayServers:               []RelayServerEntry{{Addr: srv.Addr().String(), Token: srvToken}},
		TargetAddr:                 "off",
		StreamTargetAddr:           "pending",
		DisableAutoStreamer:        true,
		OnDemandStream:             true,
		RegisterIntervalSec:        12,
		StandbyRegisterIntervalSec: 25,
		StateDir:                   t.TempDir(),
		LanPairPort:                -1,
		BindIP:                     "127.0.0.1",
		AutoPinClients:             true,
		STUNProbeAddrs:             []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	waitDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitDeadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		ready := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if got := hostSvc.ActiveServiceConnCount(); got != 0 {
		t.Fatalf("expected initial ActiveServiceConnCount=0, got %d", got)
	}

	clientDir := t.TempDir()
	// DeferForwardHubAttach avoids opening streamTypeForwardCtrl on a bare session so we can
	// verify wallpaper-only traffic never increments ActiveServiceConnCount, then attach fwdHub.
	fwdHub := NewPortForwardHub(nil)
	defer fwdHub.Close()
	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  room,
		Token:                 token,
		ServerToken:           srvToken,
		RelayServers:          []RelayServerEntry{{Addr: srv.Addr().String(), Token: srvToken}},
		Mode:                  ModeRelay,
		PeerFingerprint:       hostSvc.Fingerprint(),
		IdentityDir:           clientDir,
		BindIP:                "127.0.0.1",
		LanDiscoveryPort:      -1,
		PunchTimeout:          2 * time.Second,
		DialTimeout:           3 * time.Second,
		MaxTotalTimeout:       6 * time.Second,
		ForwardHub:            fwdHub,
		DeferForwardHubAttach: true,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}

	_, _, wpErr := sess.FetchWallpaper(ctx, "")
	if wpErr != nil {
		t.Fatalf("FetchWallpaper: %v", wpErr)
	}
	if got := hostSvc.ActiveServiceConnCount(); got != 0 {
		t.Fatalf("expected ActiveServiceConnCount=0 after ephemeral wallpaper fetch, got %d", got)
	}

	fwdHub.AttachSession(sess)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if hostSvc.ActiveServiceConnCount() == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := hostSvc.ActiveServiceConnCount(); got != 1 {
		t.Fatalf("expected ActiveServiceConnCount=1 after attaching PortForwardHub, got %d", got)
	}
	if got := len(hostSvc.SnapshotControlStatus()); got != 0 {
		t.Fatalf("expected SnapshotControlStatus=0 during port-forward-only session, got %d", got)
	}

	sess.Close()
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if hostSvc.ActiveServiceConnCount() == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := hostSvc.ActiveServiceConnCount(); got != 0 {
		t.Fatalf("expected ActiveServiceConnCount=0 after client close, got %d", got)
	}
}
