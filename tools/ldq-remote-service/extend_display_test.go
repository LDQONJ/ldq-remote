package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestExtendPeerSignatureSurvivesRelayRewrite(t *testing.T) {
	pkt := ControlPacket{
		Type:             MsgExtendInvite,
		Room:             "desk-abc123",
		Role:             "host",
		CertFP:           stringsRepeatHex("A", 64),
		PeerFP:           stringsRepeatHex("B", 64),
		HostName:         "DESKTOP-TEST",
		ExtendDeviceName: "Galaxy Tab S8+",
		ExtendScreenW:    2800,
		ExtendScreenH:    1752,
		ExtendSessionID:  "sess-1234",
		ExtendOptions: &ExtendDisplayOptions{
			Width:        2800,
			Height:       1752,
			FPS:          60,
			BitrateMbps:  14,
			ScalePercent: 150,
			Orientation:  "landscape",
			Placement:    "right",
			NativeMode:   true,
		},
	}
	SignExtendPeerPacket(&pkt, "room-secret-123")
	if !VerifyExtendPeerPacket(&pkt, "room-secret-123") {
		t.Fatalf("expected PeerSig verification to pass")
	}

	// Simulate relay server rewriting routing metadata and adding ldq-server HMAC.
	relayFwd := pkt
	relayFwd.Observed = "198.51.100.4:55555"
	relayFwd.PeerPublic = "203.0.113.9:34899"
	relayFwd.Candidates = []CandidateEndpoint{{Kind: RouteP2PV4, Addr: "203.0.113.9:34899"}}
	relayFwd.ServerAddrs = []string{"192.0.2.10:34880"}
	relayFwd.ExtendTransport = "relay"
	SignControlPacket(&relayFwd, "ldq-server", "relay-server-secret")

	if !VerifyExtendPeerPacket(&relayFwd, "room-secret-123") {
		t.Fatalf("PeerSig must survive relay metadata mutation and server re-signing")
	}
	if VerifyExtendPeerPacket(&relayFwd, "wrong-room-secret") {
		t.Fatalf("PeerSig must reject wrong room secret")
	}
	tampered := relayFwd
	tamperedOpts := *relayFwd.ExtendOptions
	tamperedOpts.Placement = "left"
	tampered.ExtendOptions = &tamperedOpts
	if VerifyExtendPeerPacket(&tampered, "room-secret-123") {
		t.Fatalf("PeerSig must reject tampered ExtendOptions")
	}
}

func TestExtendStandbyLanDiscoveryAndInvite(t *testing.T) {
	hostDir := t.TempDir()
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(client): %v", err)
	}

	hostSvc, err := StartHost(HostConfig{
		Room:                "extend-lan-room",
		Token:               "extend-lan-secret-01",
		HostName:            "WORKSTATION-01",
		TargetAddr:          "127.0.0.1:1",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -2,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()

	hostSvc.extend.deps.QueryVDD = func() (bool, string) { return true, "mock-vdd-ok" }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = hostSvc.Run(ctx)
	}()

	var lanPort int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		lanPort = hostSvc.BoundLanPairPort()
		if lanPort > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if lanPort <= 0 {
		t.Fatalf("host failed to bind LAN pair/beacon listener port")
	}

	standby, err := StartExtendStandby(ctx, ExtendStandbyConfig{
		IdentityDir:  cliDir,
		DeviceName:   "Galaxy Tab S8+",
		ScreenWidth:  2800,
		ScreenHeight: 1752,
		LanPort:      lanPort,
		BindIP:       "127.0.0.1",
		Hosts: []ExtendStandbyHostTarget{
			{
				ProfileID:       "prof-1",
				Room:            "extend-lan-room",
				Token:           "extend-lan-secret-01",
				HostFingerprint: hostSvc.Fingerprint(),
				HostName:        "WORKSTATION-01",
				LanPort:         lanPort,
			},
		},
	})
	if err != nil {
		t.Fatalf("StartExtendStandby: %v", err)
	}
	defer standby.Close()

	// Wait for host to observe standby beacon over LAN.
	var found bool
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		st := hostSvc.ExtendDisplayStatus()
		for _, dev := range st.Devices {
			if dev.Fingerprint == cliID.Fingerprint && dev.Online && dev.Transport == "lan" && dev.ScreenWidth == 2800 && dev.ScreenHeight == 1752 {
				found = true
				break
			}
		}
		if found {
			break
		}
		standby.SendBeaconsNow()
		time.Sleep(50 * time.Millisecond)
	}
	if !found {
		t.Fatalf("host did not discover standby device via LAN beacon; status=%+v", hostSvc.ExtendDisplayStatus())
	}

	resp := hostSvc.HandleControlPipeRequest(PipeRequest{
		Action:          PipeActionExtendConnect,
		Fingerprint:     cliID.Fingerprint,
		ExtendPlacement: "left",
	})
	if !resp.OK || resp.Extend == nil || resp.Extend.Active == nil {
		t.Fatalf("PipeActionExtendConnect failed: %+v", resp)
	}

	ev, has, err := standby.PollInvite(3 * time.Second)
	if err != nil || !has {
		t.Fatalf("standby did not receive LAN invite (has=%v err=%v)", has, err)
	}
	if ev.ProfileID != "prof-1" || ev.HostFingerprint != hostSvc.Fingerprint() || ev.Transport != "lan" {
		t.Fatalf("unexpected invite event: %+v", ev)
	}
	if ev.Options.Placement != "left" || ev.Options.Width != 2800 || ev.Options.Height != 1752 {
		t.Fatalf("unexpected invite options: %+v", ev.Options)
	}
}

func TestExtendStandbyRelayDiscoveryAndInvite(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "relay-server-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(client): %v", err)
	}

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "extend-relay-room",
		Token:               "extend-room-tok",
		ServerToken:         "relay-server-tok",
		HostName:            "CLOUD-PC",
		TargetAddr:          "127.0.0.1:1",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -1, // disable LAN port to exercise pure relay forwarding
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	hostSvc.extend.deps.QueryVDD = func() (bool, string) { return true, "mock-vdd-ok" }

	go func() { _ = hostSvc.Run(ctx) }()

	// Wait until host registers with relay server before querying relay beacons.
	time.Sleep(150 * time.Millisecond)

	standby, err := StartExtendStandby(ctx, ExtendStandbyConfig{
		IdentityDir:  cliDir,
		DeviceName:   "XiaoXin Pad",
		ScreenWidth:  2560,
		ScreenHeight: 1600,
		BindIP:       "127.0.0.1",
		Hosts: []ExtendStandbyHostTarget{
			{
				ProfileID:       "prof-relay",
				Room:            "extend-relay-room",
				Token:           "extend-room-tok",
				ServerToken:     "relay-server-tok",
				ServerAddr:      srv.Addr().String(),
				HostFingerprint: hostSvc.Fingerprint(),
				LanPort:         1, // unlikely LAN port, force relay path
			},
		},
	})
	if err != nil {
		t.Fatalf("StartExtendStandby: %v", err)
	}
	defer standby.Close()

	var found bool
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := hostSvc.ExtendDisplayStatus()
		for _, dev := range st.Devices {
			if dev.Fingerprint == cliID.Fingerprint && dev.Online && dev.Transport == "relay" {
				found = true
				break
			}
		}
		if found {
			break
		}
		standby.SendBeaconsNow()
		time.Sleep(80 * time.Millisecond)
	}
	if !found {
		t.Fatalf("host did not discover standby device over relay; status=%+v", hostSvc.ExtendDisplayStatus())
	}

	resp := hostSvc.HandleControlPipeRequest(PipeRequest{
		Action:          PipeActionExtendConnect,
		Fingerprint:     cliID.Fingerprint,
		ExtendPlacement: "bottom",
	})
	if !resp.OK {
		t.Fatalf("PipeActionExtendConnect failed: %+v", resp)
	}

	ev, has, err := standby.PollInvite(4 * time.Second)
	if err != nil || !has {
		t.Fatalf("standby did not receive relay invite (has=%v err=%v)", has, err)
	}
	if ev.Transport != "relay" || ev.Options.Placement != "bottom" || ev.SessionID == "" {
		t.Fatalf("unexpected relay invite event: %+v", ev)
	}
}

func TestExtendAuthorizationGateAndLiveControl(t *testing.T) {
	// Fake streamer TCP server recording received framed packets.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dummy streamer: %v", err)
	}
	defer ln.Close()

	type rxPkt struct {
		msgType byte
		payload []byte
	}
	rxCh := make(chan rxPkt, 32)
	var streamerConnMu sync.Mutex
	var streamerConns []net.Conn
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			streamerConnMu.Lock()
			streamerConns = append(streamerConns, c)
			streamerConnMu.Unlock()
			go func(conn net.Conn) {
				defer conn.Close()
				// Send dummy initial packet (type 0x02 MSG_VIDEO_INFO) so stream proxy knows streamer started.
				_ = writeFramedPacket(conn, 0x02, []byte{0, 0, 0, 0})
				for {
					mt, pl, rErr := readFramedPacket(conn)
					if rErr != nil {
						return
					}
					rxCh <- rxPkt{msgType: mt, payload: pl}
				}
			}(c)
		}
	}()
	defer func() {
		streamerConnMu.Lock()
		for _, c := range streamerConns {
			_ = c.Close()
		}
		streamerConnMu.Unlock()
	}()

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(client): %v", err)
	}

	hostSvc, err := StartHost(HostConfig{
		Room:                "extend-gate-room",
		Token:               "extend-gate-secret",
		HostName:            "GATE-PC",
		TargetAddr:          "127.0.0.1:1",
		StreamTargetAddr:    ln.Addr().String(),
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -2,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	hostSvc.extend.deps.QueryVDD = func() (bool, string) { return true, "mock-vdd-ok" }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = hostSvc.Run(ctx) }()

	var hostUdpAddr string
	var lanPort int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p := hostSvc.LocalPort()
		lp := hostSvc.BoundLanPairPort()
		if p > 0 && lp > 0 {
			hostUdpAddr = net.JoinHostPort("127.0.0.1", itoa(p))
			lanPort = lp
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if hostUdpAddr == "" || lanPort <= 0 {
		t.Fatalf("host udp/lan port not ready (udp=%q lan=%d)", hostUdpAddr, lanPort)
	}

	// 1. Unauthorized extend attempt MUST be rejected by host gate.
	cliSess1, err := StartClient(ctx, ClientConfig{
		Room:             "extend-gate-room",
		Token:            "extend-gate-secret",
		Mode:             ModeP2P,
		PreferredRoute:   RouteLanV4,
		PreferredAddr:    hostUdpAddr,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		IdentityDir:      cliDir,
		PeerFingerprint:  hostSvc.Fingerprint(),
	})
	if err != nil {
		t.Fatalf("StartClient(unauth): %v", err)
	}
	tc1, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(cliSess1.LocalStreamPort())), 2*time.Second)
	if err != nil {
		_ = cliSess1.Close()
		t.Fatalf("dial local stream port: %v", err)
	}
	unauthHello := EncodeExtendVideoConfigPacket(ExtendDisplayOptions{Width: 1920, Height: 1080, FPS: 60, BitrateMbps: 12, Placement: "right"}, 0x01)
	_ = writeFramedPacket(tc1, streamMsgHello, unauthHello)

	// Expect stream proxy to close connection immediately without forwarding to streamer.
	_ = tc1.SetReadDeadline(time.Now().Add(2 * time.Second))
	drainSawClose := false
	for i := 0; i < 4; i++ {
		if _, _, rErr := readFramedPacket(tc1); rErr != nil {
			drainSawClose = true
			break
		}
	}
	_ = tc1.Close()
	_ = cliSess1.Close()
	if !drainSawClose {
		t.Fatalf("expected host gate to reject and close unauthorized extend stream")
	}
	select {
	case pkt := <-rxCh:
		if pkt.msgType == streamMsgHello && len(pkt.payload) >= 7 && (pkt.payload[6]&streamCfgFlagExtend) != 0 {
			t.Fatalf("unauthorized CFG_FLAG_EXTEND_DISPLAY leaked to streamer")
		}
	case <-time.After(150 * time.Millisecond):
	}

	// 2. Host initiates extend invite after observing standby beacon.
	standby, err := StartExtendStandby(ctx, ExtendStandbyConfig{
		IdentityDir:  cliDir,
		DeviceName:   "Tab S8+",
		ScreenWidth:  2800,
		ScreenHeight: 1752,
		LanPort:      lanPort,
		BindIP:       "127.0.0.1",
		Hosts: []ExtendStandbyHostTarget{
			{
				ProfileID:       "p1",
				Room:            "extend-gate-room",
				Token:           "extend-gate-secret",
				HostFingerprint: hostSvc.Fingerprint(),
				LanPort:         lanPort,
			},
		},
	})
	if err != nil {
		t.Fatalf("StartExtendStandby: %v", err)
	}
	defer standby.Close()

	for i := 0; i < 40; i++ {
		st := hostSvc.ExtendDisplayStatus()
		if len(st.Devices) > 0 && st.Devices[0].Online {
			break
		}
		standby.SendBeaconsNow()
		time.Sleep(50 * time.Millisecond)
	}

	cResp := hostSvc.HandleControlPipeRequest(PipeRequest{
		Action:          PipeActionExtendConnect,
		Fingerprint:     cliID.Fingerprint,
		ExtendPlacement: "left",
	})
	if !cResp.OK {
		t.Fatalf("PipeActionExtendConnect failed: %+v", cResp)
	}
	if _, has, pErr := standby.PollInvite(3 * time.Second); pErr != nil || !has {
		t.Fatalf("expected extend invite (has=%v err=%v)", has, pErr)
	}

	cliSess2, err := StartClient(ctx, ClientConfig{
		Room:             "extend-gate-room",
		Token:            "extend-gate-secret",
		Mode:             ModeP2P,
		PreferredRoute:   RouteLanV4,
		PreferredAddr:    hostUdpAddr,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		IdentityDir:      cliDir,
		PeerFingerprint:  hostSvc.Fingerprint(),
	})
	if err != nil {
		t.Fatalf("StartClient(auth): %v", err)
	}
	defer cliSess2.Close()

	tc2, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(cliSess2.LocalStreamPort())), 2*time.Second)
	if err != nil {
		t.Fatalf("dial local stream port 2: %v", err)
	}
	defer tc2.Close()

	authHello := EncodeExtendVideoConfigPacket(ExtendDisplayOptions{Width: 2800, Height: 1752, FPS: 60, BitrateMbps: 14, ScalePercent: 150, Placement: "left"}, 0x01)
	if err := writeFramedPacket(tc2, streamMsgHello, authHello); err != nil {
		t.Fatalf("write auth hello: %v", err)
	}

	// Verify streamer received authorized hello and status upgraded to connected.
	gotHello := false
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case pkt := <-rxCh:
			if pkt.msgType == streamMsgHello && len(pkt.payload) == 10 && (pkt.payload[6]&streamCfgFlagExtend) != 0 && pkt.payload[9] == 1 {
				gotHello = true
			}
		case <-time.After(30 * time.Millisecond):
		}
		if gotHello {
			break
		}
	}
	if !gotHello {
		t.Fatalf("streamer did not receive authorized 10-byte extend hello")
	}

	// Touch packet from mobile must pass transparently to streamer.
	touchPayload := []byte{1, 0, 0, 0x05, 0x78, 0x03, 0x6C}
	_ = writeFramedPacket(tc2, streamMsgTouchInput, touchPayload)
	gotTouch := false
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !gotTouch {
		select {
		case pkt := <-rxCh:
			if pkt.msgType == streamMsgTouchInput && len(pkt.payload) == len(touchPayload) {
				gotTouch = true
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !gotTouch {
		t.Fatalf("expected MSG_TOUCH_INPUT to pass transparently to streamer")
	}

	// Pen packet from mobile (e.g. Samsung S Pen) must pass transparently to streamer.
	penPayload := []byte{1, 0x18, 0x05, 0x78, 0x03, 0x6C, 0x02, 0x00, 0x10, 0xF0, 0x00, 0x00}
	_ = writeFramedPacket(tc2, streamMsgPenInput, penPayload)
	gotPen := false
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !gotPen {
		select {
		case pkt := <-rxCh:
			if pkt.msgType == streamMsgPenInput && len(pkt.payload) == len(penPayload) {
				gotPen = true
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !gotPen {
		t.Fatalf("expected MSG_PEN_INPUT to pass transparently to streamer")
	}

	// Live Update from Desktop must send MSG_EXTEND_CONTROL to client AND updated config to streamer.
	uResp := hostSvc.HandleControlPipeRequest(PipeRequest{
		Action: PipeActionExtendUpdate,
		ExtendOptions: &ExtendDisplayOptions{
			ScalePercent: 175,
			Placement:    "top",
		},
	})
	if !uResp.OK || uResp.Extend == nil || uResp.Extend.Active == nil || uResp.Extend.Active.Options.ScalePercent != 175 {
		t.Fatalf("unexpected ExtendUpdate response: %+v", uResp)
	}

	gotCtrlUpdate := false
	_ = tc2.SetReadDeadline(time.Now().Add(3 * time.Second))
	for !gotCtrlUpdate {
		mt, pl, rErr := readFramedPacket(tc2)
		if rErr != nil {
			t.Fatalf("reading extend control update from client stream: %v", rErr)
		}
		if mt == streamMsgExtendControl {
			var ctrl ExtendControlMessage
			if json.Unmarshal(pl, &ctrl) == nil && ctrl.Action == "update" && ctrl.Options != nil && ctrl.Options.ScalePercent == 175 && ctrl.Options.Placement == "top" {
				gotCtrlUpdate = true
			}
		}
	}

	gotTopCfg := false
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !gotTopCfg {
		select {
		case pkt := <-rxCh:
			if pkt.msgType == streamMsgSetVideoCfg && len(pkt.payload) == 10 && pkt.payload[9] == 2 {
				gotTopCfg = true
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !gotTopCfg {
		t.Fatalf("expected streamer to receive updated top placement byte 2")
	}

	// Disconnect from Desktop must notify client AND send SPECIAL_EXTEND_DISCONNECT to streamer.
	dResp := hostSvc.HandleControlPipeRequest(PipeRequest{Action: PipeActionExtendDisconnect})
	if !dResp.OK {
		t.Fatalf("PipeActionExtendDisconnect failed: %+v", dResp)
	}

	gotCtrlDisc := false
	_ = tc2.SetReadDeadline(time.Now().Add(2 * time.Second))
	for !gotCtrlDisc {
		mt, pl, rErr := readFramedPacket(tc2)
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			break
		}
		if mt == streamMsgExtendControl {
			var ctrl ExtendControlMessage
			if json.Unmarshal(pl, &ctrl) == nil && ctrl.Action == "disconnect" {
				gotCtrlDisc = true
			}
		}
	}
	if !gotCtrlDisc {
		t.Fatalf("expected client to receive MSG_EXTEND_CONTROL disconnect")
	}

	gotSpecialDisc := false
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !gotSpecialDisc {
		select {
		case pkt := <-rxCh:
			if pkt.msgType == streamMsgSpecialAction && len(pkt.payload) == 1 && pkt.payload[0] == streamSpecialExtendDisc {
				gotSpecialDisc = true
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !gotSpecialDisc {
		t.Fatalf("expected streamer to receive SPECIAL_EXTEND_DISCONNECT")
	}
}

type stubPipeHandler struct {
	token string
}

func (s *stubPipeHandler) HandleControlPipeRequest(req PipeRequest) PipeResponse {
	switch req.Action {
	case PipeActionGetStatus:
		return PipeResponse{
			OK: true,
			Status: &PipeStatusReply{
				PipeReachable: true,
				Config: ServiceConfig{
					Room:        "r1",
					Token:       s.token,
					ServerToken: "srv-sec",
				},
			},
		}
	case PipeActionExtendStatus, PipeActionExtendConnect, PipeActionExtendUpdate, PipeActionExtendDisconnect:
		return PipeResponse{
			OK: true,
			Extend: &ExtendDisplayStatusReply{
				VDDInstalled: true,
				Placement:    "right",
			},
		}
	default:
		return PipeResponse{OK: true}
	}
}

func TestRedactedStatusPipeAllowsExtendWithoutSecrets(t *testing.T) {
	redacted := NewRedactedStatusPipeHandler(&stubPipeHandler{token: "top-secret-room-token"})

	for _, act := range []PipeAction{PipeActionExtendStatus, PipeActionExtendConnect, PipeActionExtendUpdate, PipeActionExtendDisconnect} {
		r := redacted.HandleControlPipeRequest(PipeRequest{Action: act})
		if !r.OK || r.Extend == nil || !r.Extend.VDDInstalled {
			t.Fatalf("expected redacted status pipe to allow %s without admin UAC, got %+v", act, r)
		}
	}

	stResp := redacted.HandleControlPipeRequest(PipeRequest{Action: PipeActionGetStatus})
	if !stResp.OK || stResp.Status == nil || stResp.Status.Config.Token != "" || stResp.Status.Config.ServerToken != "" || !stResp.Status.SecretsRedacted {
		t.Fatalf("expected secrets redacted on GetStatus: %+v", stResp.Status)
	}

	blocked := redacted.HandleControlPipeRequest(PipeRequest{Action: PipeActionApplyConfig})
	if blocked.OK {
		t.Fatalf("expected admin-only ApplyConfig blocked on status pipe")
	}
}

func stringsRepeatHex(ch string, n int) string {
	out := make([]byte, n)
	for i := range out {
		out[i] = ch[0]
	}
	return string(out)
}

func itoa(n int) string {
	var buf [20]byte
	i := len(buf)
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func TestExtendBlockedWhileRemoteControlled(t *testing.T) {
	// Mock local DirectStream encoder endpoint.
	streamLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock streamer: %v", err)
	}
	defer streamLn.Close()
	go func() {
		for {
			c, aErr := streamLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = writeFramedPacket(conn, 0x02, []byte{0, 0, 0, 0})
				for {
					if _, _, rErr := readFramedPacket(conn); rErr != nil {
						return
					}
				}
			}(c)
		}
	}()

	// Mock local RDP TCP echo endpoint.
	rdpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock rdp: %v", err)
	}
	defer rdpLn.Close()
	go func() {
		for {
			c, aErr := rdpLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(client): %v", err)
	}

	hostSvc, err := StartHost(HostConfig{
		Room:                "extend-rc-guard-room",
		Token:               "extend-rc-guard-secret",
		HostName:            "RC-GUARD-PC",
		TargetAddr:          rdpLn.Addr().String(),
		StreamTargetAddr:    streamLn.Addr().String(),
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -2,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	hostSvc.extend.deps.QueryVDD = func() (bool, string) { return true, "mock-vdd-ok" }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = hostSvc.Run(ctx) }()

	var hostUdpAddr string
	var lanPort int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p := hostSvc.LocalPort()
		lp := hostSvc.BoundLanPairPort()
		if p > 0 && lp > 0 {
			hostUdpAddr = net.JoinHostPort("127.0.0.1", itoa(p))
			lanPort = lp
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if hostUdpAddr == "" || lanPort <= 0 {
		t.Fatalf("host not ready (udp=%q lan=%d)", hostUdpAddr, lanPort)
	}

	standby, err := StartExtendStandby(ctx, ExtendStandbyConfig{
		IdentityDir:  cliDir,
		DeviceName:   "Tab S9",
		ScreenWidth:  2800,
		ScreenHeight: 1752,
		LanPort:      lanPort,
		BindIP:       "127.0.0.1",
		Hosts: []ExtendStandbyHostTarget{
			{
				ProfileID:       "p1",
				Room:            "extend-rc-guard-room",
				Token:           "extend-rc-guard-secret",
				HostFingerprint: hostSvc.Fingerprint(),
				LanPort:         lanPort,
			},
		},
	})
	if err != nil {
		t.Fatalf("StartExtendStandby: %v", err)
	}
	defer standby.Close()

	for i := 0; i < 40; i++ {
		if st := hostSvc.ExtendDisplayStatus(); len(st.Devices) > 0 && st.Devices[0].Online {
			break
		}
		standby.SendBeaconsNow()
		time.Sleep(50 * time.Millisecond)
	}

	if hostSvc.IsRemoteControlled() || hostSvc.ExtendDisplayStatus().RemoteControlled {
		t.Fatalf("expected idle host not to be marked remote controlled")
	}

	waitRemoteControlled := func(want bool) {
		t.Helper()
		dl := time.Now().Add(3 * time.Second)
		for time.Now().Before(dl) {
			if hostSvc.IsRemoteControlled() == want && hostSvc.ExtendDisplayStatus().RemoteControlled == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for IsRemoteControlled=%v (got host=%v status=%v)",
			want, hostSvc.IsRemoteControlled(), hostSvc.ExtendDisplayStatus().RemoteControlled)
	}

	// 1. Incoming DirectStream remote control (without streamCfgFlagExtend) blocks extend display.
	cliCtrl, err := StartClient(ctx, ClientConfig{
		Room:             "extend-rc-guard-room",
		Token:            "extend-rc-guard-secret",
		Mode:             ModeP2P,
		PreferredRoute:   RouteLanV4,
		PreferredAddr:    hostUdpAddr,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		IdentityDir:      cliDir,
		PeerFingerprint:  hostSvc.Fingerprint(),
	})
	if err != nil {
		t.Fatalf("StartClient(ctrl): %v", err)
	}
	tcCtrl, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(cliCtrl.LocalStreamPort())), 2*time.Second)
	if err != nil {
		_ = cliCtrl.Close()
		t.Fatalf("dial DirectStream port: %v", err)
	}
	if err := writeFramedPacket(tcCtrl, streamMsgHello, []byte{0x07, 0x80, 0x04, 0x38, 60, 12, 0x07}); err != nil {
		_ = tcCtrl.Close()
		_ = cliCtrl.Close()
		t.Fatalf("write remote control hello: %v", err)
	}
	waitRemoteControlled(true)
	blockedResp := hostSvc.HandleControlPipeRequest(PipeRequest{
		Action:          PipeActionExtendConnect,
		Fingerprint:     cliID.Fingerprint,
		ExtendPlacement: "right",
	})
	if blockedResp.OK || blockedResp.Error != ErrExtendBlockedByRemoteControl {
		_ = tcCtrl.Close()
		_ = cliCtrl.Close()
		t.Fatalf("expected DirectStream remote control to block extend connect with %q, got %+v",
			ErrExtendBlockedByRemoteControl, blockedResp)
	}
	_ = tcCtrl.Close()
	_ = cliCtrl.Close()
	waitRemoteControlled(false)

	// 2. Incoming RDP TCP tunnel blocks extend display and clears after disconnect.
	cliRdp, err := StartClient(ctx, ClientConfig{
		Room:             "extend-rc-guard-room",
		Token:            "extend-rc-guard-secret",
		Mode:             ModeP2P,
		PreferredRoute:   RouteLanV4,
		PreferredAddr:    hostUdpAddr,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		IdentityDir:      cliDir,
		PeerFingerprint:  hostSvc.Fingerprint(),
	})
	if err != nil {
		t.Fatalf("StartClient(rdp): %v", err)
	}
	tcRdp, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(cliRdp.LocalPort())), 2*time.Second)
	if err != nil {
		_ = cliRdp.Close()
		t.Fatalf("dial RDP tunnel port: %v", err)
	}
	if _, err := tcRdp.Write([]byte("RDP")); err != nil {
		_ = tcRdp.Close()
		_ = cliRdp.Close()
		t.Fatalf("write RDP probe: %v", err)
	}
	var echo [3]byte
	_ = tcRdp.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(tcRdp, echo[:]); err != nil {
		_ = tcRdp.Close()
		_ = cliRdp.Close()
		t.Fatalf("read RDP echo: %v", err)
	}
	waitRemoteControlled(true)
	blockedRdp := hostSvc.HandleControlPipeRequest(PipeRequest{
		Action:          PipeActionExtendConnect,
		Fingerprint:     cliID.Fingerprint,
		ExtendPlacement: "left",
	})
	if blockedRdp.OK || blockedRdp.Error != ErrExtendBlockedByRemoteControl {
		_ = tcRdp.Close()
		_ = cliRdp.Close()
		t.Fatalf("expected RDP tunnel remote control to block extend connect with %q, got %+v",
			ErrExtendBlockedByRemoteControl, blockedRdp)
	}
	_ = tcRdp.Close()
	_ = cliRdp.Close()
	waitRemoteControlled(false)

	// 3. Extend Display stream itself must stay allowed and must NOT mark host remote-controlled.
	okResp := hostSvc.HandleControlPipeRequest(PipeRequest{
		Action:          PipeActionExtendConnect,
		Fingerprint:     cliID.Fingerprint,
		ExtendPlacement: "right",
	})
	if !okResp.OK {
		t.Fatalf("expected extend connect to succeed after remote control ended, got %+v", okResp)
	}
	cliExt, err := StartClient(ctx, ClientConfig{
		Room:             "extend-rc-guard-room",
		Token:            "extend-rc-guard-secret",
		Mode:             ModeP2P,
		PreferredRoute:   RouteLanV4,
		PreferredAddr:    hostUdpAddr,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		IdentityDir:      cliDir,
		PeerFingerprint:  hostSvc.Fingerprint(),
	})
	if err != nil {
		t.Fatalf("StartClient(extend): %v", err)
	}
	defer cliExt.Close()
	tcExt, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(cliExt.LocalStreamPort())), 2*time.Second)
	if err != nil {
		t.Fatalf("dial extend stream port: %v", err)
	}
	defer tcExt.Close()
	extHello := EncodeExtendVideoConfigPacket(ExtendDisplayOptions{Width: 2800, Height: 1752, FPS: 60, BitrateMbps: 14, ScalePercent: 150, Placement: "right"}, 0x01)
	if err := writeFramedPacket(tcExt, streamMsgHello, extHello); err != nil {
		t.Fatalf("write extend hello: %v", err)
	}
	dl := time.Now().Add(3 * time.Second)
	connected := false
	for time.Now().Before(dl) {
		st := hostSvc.ExtendDisplayStatus()
		if st.Active != nil && st.Active.State == "connected" {
			connected = true
			if st.RemoteControlled || hostSvc.IsRemoteControlled() {
				t.Fatalf("extend display session must NOT mark host as remote controlled")
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !connected {
		t.Fatalf("extend display stream did not reach connected state")
	}
}

var _ = binary.BigEndian
