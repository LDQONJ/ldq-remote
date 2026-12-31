package tunnel

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestEndToEndPureIPv6P2PRelayAndQRPairing(t *testing.T) {
	// Skip cleanly if host OS loopback has no IPv6 stack enabled.
	if probeLn, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback, Port: 0}); err != nil {
		t.Skipf("IPv6 loopback unavailable in environment: %v", err)
	} else {
		_ = probeLn.Close()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "[::1]:0",
		Token:      "v6-srv-hmac",
	})
	if err != nil {
		t.Fatalf("StartServer IPv6: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	srvV6 := srv.Addr6()
	if srvV6 == nil || addrFamily(srvV6) != "v6" {
		t.Fatalf("expected IPv6 listener on server, got %v", srvV6)
	}
	srvSpec := srvV6.String()

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		ServerAddr:     srvSpec,
		Room:           "v6-studio",
		Token:          "v6-room-secret",
		ServerToken:    "v6-srv-hmac",
		TargetAddr:     echoAddr,
		BindIP:         "::1",
		UseUPnP:        false,
		StateDir:       hostDir,
		StrictMTLS:     true,
		AutoPinClients: false,
		LanPairPort:    -1,
	})
	if err != nil {
		t.Fatalf("StartHost IPv6: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// 1. Pair tablet over pure IPv6 QR flow.
	pairSt, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	qrParsed, err := ParsePairURI(pairSt.URI)
	if err != nil {
		t.Fatalf("ParsePairURI: %v", err)
	}
	v6QR := BuildPairURI(PairingStartOptions{
		HostName:        qrParsed.HostName,
		ServerAddr:      srvSpec,
		Room:            qrParsed.Room,
		ServerToken:     qrParsed.ServerToken,
		HostFingerprint: qrParsed.HostFingerprint,
	}, qrParsed.QRSecret)

	clientDir := t.TempDir()
	paired, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      clientDir,
		DeviceName:       "IPv6 Tablet",
		QRURI:            v6QR,
		BindIP:           "::1",
		LanDiscoveryPort: -1,
		Timeout:          8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost over IPv6: %v", err)
	}
	if paired.Room != "v6-studio" || paired.HostFingerprint != host.Fingerprint() {
		t.Fatalf("unexpected IPv6 pair result: %+v", paired)
	}

	// 2. P2P connection over IPv6 loopback.
	p2pCli, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srvSpec,
		Room:               paired.Room,
		Token:              paired.Token,
		ServerToken:        paired.ServerToken,
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		BindIP:             "::1",
		IdentityDir:        clientDir,
		PeerFingerprint:    paired.HostFingerprint,
		PunchTimeout:       1200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient IPv6 P2P: %v", err)
	}
	stP2P := p2pCli.Status()
	if !stP2P.Connected || stP2P.ActiveFamily != "v6" || stP2P.Mode != ModeP2P {
		t.Fatalf("expected active IPv6 P2P session, got %+v", stP2P)
	}
	verifyProxyEcho(t, stP2P.LocalPort)
	_ = p2pCli.Close()

	// 3. Forced Relay over IPv6 loopback.
	relayCli, err := StartClient(ctx, ClientConfig{
		ServerAddr:      srvSpec,
		Room:            paired.Room,
		Token:           paired.Token,
		ServerToken:     paired.ServerToken,
		Mode:            ModeRelay,
		BindIP:          "::1",
		IdentityDir:     clientDir,
		PeerFingerprint: paired.HostFingerprint,
		PunchTimeout:    time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient IPv6 Relay: %v", err)
	}
	stRelay := relayCli.Status()
	if !stRelay.Connected || stRelay.ActiveRoute != RouteRelayV6 || stRelay.ActiveFamily != "v6" {
		t.Fatalf("expected relay-v6 active route, got %+v", stRelay)
	}
	verifyProxyEcho(t, stRelay.LocalPort)
	_ = relayCli.Close()
}

func TestDualStackServerCrossFamilyRelayBridge(t *testing.T) {
	// Simulate mixed client (IPv4-only library Wi-Fi) <-> dual-stack Relay Server <-> Host (IPv6-only).
	if probeLn, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback, Port: 0}); err != nil {
		t.Skipf("IPv6 loopback unavailable in environment: %v", err)
	} else {
		_ = probeLn.Close()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srvV4Listen, err := StartServer(ServerConfig{
		ListenAddr: ":0",
		Token:      "bridge-hmac",
	})
	if err != nil {
		t.Fatalf("StartServer dual-stack: %v", err)
	}
	defer srvV4Listen.Close()

	// Verify whether v6 bound too; configure explicit advertised addresses using loopback v4 + v6.
	if srvV4Listen.Addr() == nil || srvV4Listen.Addr6() == nil {
		t.Skipf("dual-stack wildcard server did not bind both v4 (%v) and v6 (%v)", srvV4Listen.Addr(), srvV4Listen.Addr6())
	}
	v4Port := srvV4Listen.Addr().Port
	v6Port := srvV4Listen.Addr6().Port
	srvV4Spec := formatHostPort("127.0.0.1", v4Port)
	srvV6Spec := formatHostPort("::1", v6Port)
	srvV4Listen.cfg.PublicV4 = srvV4Spec
	srvV4Listen.cfg.PublicV6 = srvV6Spec
	go func() { _ = srvV4Listen.Run(ctx) }()

	// Host runs ONLY on IPv6 loopback talking to server IPv6 socket.
	host, err := StartHost(HostConfig{
		ServerAddr:  srvV6Spec,
		Room:        "bridge-room",
		Token:       "bridge-tok",
		ServerToken: "bridge-hmac",
		TargetAddr:  echoAddr,
		BindIP:      "::1",
		UseUPnP:     false,
		StateDir:    t.TempDir(),
		LanPairPort: -1,
	})
	if err != nil {
		t.Fatalf("StartHost IPv6: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// Client runs ONLY on IPv4 loopback talking to server IPv4 socket -> server bridges v4 <-> v6!
	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srvV4Spec,
		Room:               "bridge-room",
		Token:              "bridge-tok",
		ServerToken:        "bridge-hmac",
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PunchTimeout:       450 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient IPv4-only cross-family bridge: %v", err)
	}
	defer cli.Close()

	st := cli.Status()
	if !st.Connected || st.Mode != ModeRelay || st.ActiveRoute != RouteRelayV4 {
		t.Fatalf("expected IPv4 client bridged via relay-v4 to IPv6 host, got %+v", st)
	}
	// Verify IPv4-only configured client still bridges to IPv6 host via dual-stack server,
	// without auto-absorbing the server's sibling IPv6 address into ServerAddrs or RelayServers.
	if len(st.ServerAddrs) != 1 || st.ServerAddrs[0] != srvV4Spec {
		t.Fatalf("expected strict configured ServerAddrs [%s] without auto-added IPv6, got %v", srvV4Spec, st.ServerAddrs)
	}
	if len(st.RelayServers) != 1 || st.RelayServers[0].Addr != srvV4Spec {
		t.Fatalf("expected strict configured RelayServers [%s] without auto-added IPv6, got %+v", srvV4Spec, st.RelayServers)
	}
	verifyProxyEcho(t, st.LocalPort)
}

func TestDualStackRouteScoringAndSwitchHysteresis(t *testing.T) {
	// Scoring prefers low RTT/jitter/loss and direct routes over relay at equal latency.
	p2pV6 := computeRouteScore(32, 2, 0, RouteP2PV6)
	relayV4 := computeRouteScore(32, 2, 0, RouteRelayV4)
	if p2pV6 >= relayV4 {
		t.Fatalf("expected P2P IPv6 score (%.1f) < Relay IPv4 score (%.1f) at equal RTT", p2pV6, relayV4)
	}

	ok, med, jit, loss, _ := summarizeRTTs(4, []float64{40, 44, 42, 46}, RouteP2PV6)
	if !ok || med < 42 || med > 46 || jit <= 0 || loss != 0 {
		t.Fatalf("unexpected summarizeRTTs output: ok=%v med=%.2f jit=%.2f loss=%.2f", ok, med, jit, loss)
	}

	// Test RouteMonitor anti-flap + bidirectional switch evaluation.
	now := time.Now()
	sess := &ClientSession{
		cfg:         ClientConfig{Mode: ModeP2P, AllowRelayFallback: true},
		activeMode:  ModeP2P,
		activeRoute: RouteP2PV4,
		startedAt:   now.Add(-5 * time.Second), // within 20s startup guard
		probeRoutes: map[string]*routeMonitorState{
			RouteP2PV4 + "|1.1.1.1:100": {
				cand:       CandidateEndpoint{Kind: RouteP2PV4, Addr: "1.1.1.1:100"},
				rttMs:      45,
				reachable:  true,
				lastSeenAt: now,
			},
			RouteRelayV6 + "|[2001:db8::1]:34880": {
				cand:       CandidateEndpoint{Kind: RouteRelayV6, Addr: "[2001:db8::1]:34880"},
				rttMs:      30,
				lossPct:    0,
				score:      computeRouteScore(30, 1, 0, RouteRelayV6),
				reachable:  true,
				lastSeenAt: now,
			},
		},
	}

	// 1. Inside 20s warmup cooldown -> must NOT trigger switch even under high loss.
	sess.hostLossPct = 12
	sess.evaluateRouteSwitchLocked(now, 48, 12)
	if sess.suggestSwitch {
		t.Fatalf("expected cooldown guard to suppress switch inside first 20s")
	}

	// 2. Past 20s cooldown + 3 consecutive degraded cycles -> switch to healthy RelayV6.
	later := now.Add(25 * time.Second)
	for _, st := range sess.probeRoutes {
		st.lastSeenAt = later
	}
	sess.startedAt = later.Add(-25 * time.Second)
	for i := 0; i < 3; i++ {
		sess.evaluateRouteSwitchLocked(later, 210, 8.0)
	}
	if !sess.suggestSwitch || sess.recRoute != RouteRelayV6 || !sess.suggestRelay {
		t.Fatalf("expected failover to relay-v6 after 3 degraded cycles, got suggest=%v rec=%s", sess.suggestSwitch, sess.recRoute)
	}

	// 3. Recovery from Relay -> better direct IPv6 P2P after 4 consecutive clean improvement cycles.
	sess2 := &ClientSession{
		cfg:         ClientConfig{Mode: ModeP2P, AllowRelayFallback: true},
		activeMode:  ModeRelay,
		activeRoute: RouteRelayV4,
		startedAt:   later.Add(-30 * time.Second),
		probeRoutes: map[string]*routeMonitorState{
			RouteP2PV6 + "|[2001:db8::2]:50000": {
				cand:       CandidateEndpoint{Kind: RouteP2PV6, Addr: "[2001:db8::2]:50000"},
				rttMs:      28,
				lossPct:    0,
				score:      computeRouteScore(28, 1, 0, RouteP2PV6),
				reachable:  true,
				lastSeenAt: later,
			},
		},
	}
	for i := 0; i < 3; i++ {
		sess2.evaluateRouteSwitchLocked(later, 95, 0)
		if sess2.suggestSwitch {
			t.Fatalf("switched too early at cycle %d", i+1)
		}
	}
	sess2.evaluateRouteSwitchLocked(later, 95, 0)
	if !sess2.suggestSwitch || sess2.recRoute != RouteP2PV6 {
		t.Fatalf("expected recovery switch to p2p-v6 at cycle 4, got suggest=%v rec=%s", sess2.suggestSwitch, sess2.recRoute)
	}

	// 4. Forced ModeRelay must NEVER suggest switching to a direct P2P route.
	sessRelayOnly := &ClientSession{
		cfg:         ClientConfig{Mode: ModeRelay},
		activeMode:  ModeRelay,
		activeRoute: RouteRelayV4,
		startedAt:   later.Add(-30 * time.Second),
		probeRoutes: map[string]*routeMonitorState{
			RouteP2PV6 + "|[2001:db8::2]:50000": {
				cand:       CandidateEndpoint{Kind: RouteP2PV6, Addr: "[2001:db8::2]:50000"},
				rttMs:      10,
				lossPct:    0,
				score:      computeRouteScore(10, 0, 0, RouteP2PV6),
				reachable:  true,
				lastSeenAt: later,
			},
		},
	}
	for i := 0; i < 5; i++ {
		sessRelayOnly.evaluateRouteSwitchLocked(later, 100, 0)
	}
	if sessRelayOnly.suggestSwitch {
		t.Fatalf("ModeRelay must never auto-suggest P2P route switch, got %s", sessRelayOnly.recRoute)
	}

	// 5. Option B guard: 90ms P2P with high loss must NOT auto-switch to a 200ms+ relay.
	sessHighRttRelay := &ClientSession{
		cfg:         ClientConfig{Mode: ModeP2P, AllowRelayFallback: true},
		activeMode:  ModeP2P,
		activeRoute: RouteP2PV4,
		startedAt:   later.Add(-30 * time.Second),
		probeRoutes: map[string]*routeMonitorState{
			RouteP2PV4 + "|1.1.1.1:100": {
				cand:       CandidateEndpoint{Kind: RouteP2PV4, Addr: "1.1.1.1:100"},
				rttMs:      90,
				reachable:  true,
				lastSeenAt: later,
			},
			RouteRelayV4 + "|203.0.113.10:34880": {
				cand:       CandidateEndpoint{Kind: RouteRelayV4, Addr: "203.0.113.10:34880"},
				rttMs:      205,
				lossPct:    0,
				score:      computeRouteScore(205, 1, 0, RouteRelayV4),
				reachable:  true,
				lastSeenAt: later,
			},
		},
	}
	for i := 0; i < 6; i++ {
		sessHighRttRelay.evaluateRouteSwitchLocked(later, 90, 35.0)
	}
	if sessHighRttRelay.suggestSwitch || sessHighRttRelay.suggestRelay {
		t.Fatalf("expected Option B RTT guard to block 90ms P2P -> 205ms relay switch, got rec=%s reason=%s",
			sessHighRttRelay.recRoute, sessHighRttRelay.switchReason)
	}

	// 6. Toggle off: DisableAutoRelaySwitch=true must suppress P2P -> Relay even when relay RTT is low.
	sessDisabled := &ClientSession{
		cfg:         ClientConfig{Mode: ModeP2P, AllowRelayFallback: true, DisableAutoRelaySwitch: true},
		activeMode:  ModeP2P,
		activeRoute: RouteP2PV4,
		startedAt:   later.Add(-30 * time.Second),
		probeRoutes: map[string]*routeMonitorState{
			RouteRelayV6 + "|[2001:db8::1]:34880": {
				cand:       CandidateEndpoint{Kind: RouteRelayV6, Addr: "[2001:db8::1]:34880"},
				rttMs:      40,
				lossPct:    0,
				score:      computeRouteScore(40, 1, 0, RouteRelayV6),
				reachable:  true,
				lastSeenAt: later,
			},
		},
	}
	for i := 0; i < 6; i++ {
		sessDisabled.evaluateRouteSwitchLocked(later, 90, 40.0)
	}
	if sessDisabled.suggestSwitch || sessDisabled.suggestRelay {
		t.Fatalf("expected DisableAutoRelaySwitch to block relay failover, got rec=%s", sessDisabled.recRoute)
	}

	// 7. Recovery from slow 190ms Relay -> 85ms P2P with minor FEC-recoverable loss (2%) must succeed.
	sessRecoverWithMinorLoss := &ClientSession{
		cfg:         ClientConfig{Mode: ModeP2P, AllowRelayFallback: true},
		activeMode:  ModeRelay,
		activeRoute: RouteRelayV4,
		startedAt:   later.Add(-30 * time.Second),
		probeRoutes: map[string]*routeMonitorState{
			RouteP2PV4 + "|1.1.1.1:100": {
				cand:       CandidateEndpoint{Kind: RouteP2PV4, Addr: "1.1.1.1:100"},
				rttMs:      85,
				lossPct:    2.0,
				score:      computeRouteScore(85, 2, 2.0, RouteP2PV4),
				reachable:  true,
				lastSeenAt: later,
			},
		},
	}
	for i := 0; i < 4; i++ {
		sessRecoverWithMinorLoss.evaluateRouteSwitchLocked(later, 190, 0)
	}
	if !sessRecoverWithMinorLoss.suggestSwitch || sessRecoverWithMinorLoss.recRoute != RouteP2PV4 {
		t.Fatalf("expected relay -> p2p recovery with 2%% FEC-recoverable loss, got suggest=%v rec=%s",
			sessRecoverWithMinorLoss.suggestSwitch, sessRecoverWithMinorLoss.recRoute)
	}
}

func TestMergeJNIServerAddrAndEndpointNormalization(t *testing.T) {
	got := MergeJNIServerAddr("203.0.113.10, 2001:db8::1, [2001:db8::1]:34880; relay.example.com:35000", 34880)
	want := "203.0.113.10:34880,[2001:db8::1]:34880,relay.example.com:35000"
	if got != want {
		t.Fatalf("MergeJNIServerAddr got %q, want %q", got, want)
	}

	v4, v6, err := resolveServerEndpoints(got, 34880)
	if err != nil {
		t.Fatalf("resolveServerEndpoints: %v", err)
	}
	if len(v4) == 0 || len(v6) != 1 || v6[0].String() != "[2001:db8::1]:34880" {
		t.Fatalf("unexpected resolved endpoints v4=%v v6=%v", v4, v6)
	}

	mapped := &net.UDPAddr{IP: net.ParseIP("::ffff:192.0.2.10"), Port: 4444}
	norm := normalizeUDPAddr(mapped)
	if norm == nil || addrFamily(norm) != "v4" || norm.String() != "192.0.2.10:4444" {
		t.Fatalf("expected mapped IPv4 normalized cleanly, got %v (fam=%s)", norm, addrFamily(norm))
	}
}

func TestDualStackServerKeepaliveJoinDoesNotBreakActiveRelay(t *testing.T) {
	if probeLn, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback, Port: 0}); err != nil {
		t.Skipf("IPv6 loopback unavailable in environment: %v", err)
	} else {
		_ = probeLn.Close()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{
		ListenAddr: ":0",
		Token:      "ka-hmac",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	if srv.Addr() == nil || srv.Addr6() == nil {
		t.Skipf("dual-stack wildcard server unavailable")
	}
	v4Spec := formatHostPort("127.0.0.1", srv.Addr().Port)
	v6Spec := formatHostPort("::1", srv.Addr6().Port)
	srv.cfg.PublicV4 = v4Spec
	srv.cfg.PublicV6 = v6Spec
	go func() { _ = srv.Run(ctx) }()

	host, err := StartHost(HostConfig{
		ServerAddr:  v4Spec,
		Room:        "ka-room",
		Token:       "ka-tok",
		ServerToken: "ka-hmac",
		TargetAddr:  echoAddr,
		BindIP:      "127.0.0.1",
		UseUPnP:     false,
		StateDir:    t.TempDir(),
		LanPairPort: -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// Connect client over IPv4 relay first, then trigger sendKeepaliveJoin() including IPv6 ServerAddr!
	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:  v4Spec + "," + v6Spec,
		Room:        "ka-room",
		Token:       "ka-tok",
		ServerToken: "ka-hmac",
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: t.TempDir(),
		PunchTimeout: 400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient relay-v4: %v", err)
	}
	defer cli.Close()
	verifyProxyEcho(t, cli.LocalPort())

	// Simulate an IPv6 MsgJoin arriving from the same client cert fingerprint while relay-v4 is active.
	v6Sock, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
	if err != nil {
		t.Fatalf("listenUDP6Strict: %v", err)
	}
	defer v6Sock.Close()
	v6SrvAddr, _ := net.ResolveUDPAddr("udp6", v6Spec)
	kaPkt := ControlPacket{
		Type:   MsgJoin,
		Room:   "ka-room",
		Role:   "client",
		Mode:   ModeP2P,
		CertFP: cli.identity.Fingerprint,
	}
	SignControlPacket(&kaPkt, "ldq-server", "ka-hmac")
	rawKA, _ := encodeControlPacket(kaPkt)
	_, _ = v6Sock.WriteToUDP(rawKA, v6SrvAddr)
	time.Sleep(80 * time.Millisecond)

	// The pre-existing IPv4 relay QUIC session MUST remain intact & indexed on server!
	verifyProxyEcho(t, cli.LocalPort())
}

func TestControlPacketsOver1452BytesDeliverUntruncatedAndServerReplacesStaleLocals(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Verify dualStackTransport.startControlLoops delivers control packets > 1452B (e.g. 2KB+ MsgRegistered) untruncated.
	ds, err := newDualStackTransport("127.0.0.1", true, false)
	if err != nil {
		t.Fatalf("newDualStackTransport: %v", err)
	}
	defer ds.close()

	gotCh := make(chan ControlPacket, 1)
	ds.startControlLoops(ctx, func(raw []byte, _ *net.UDPAddr, _ string) {
		pkt, dErr := decodeControlPacket(raw)
		if dErr == nil {
			select {
			case gotCh <- pkt:
			default:
			}
		}
	})

	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer sender.Close()

	manyCands := make([]CandidateEndpoint, 0, 36)
	for i := 0; i < 36; i++ {
		manyCands = append(manyCands, CandidateEndpoint{
			Kind: RouteP2PV6,
			Addr: fmt.Sprintf("[2001:db8:324c:1ab0:acce:c49e:138b:%04x]:%d", i+1, 50000+i),
		})
	}
	largePkt := ControlPacket{
		Type:       MsgRegistered,
		Room:       "jumbo-ctrl-room",
		Observed:   "198.51.100.52:55599",
		Candidates: manyCands,
	}
	SignControlPacket(&largePkt, "ldq-server", "jumbo-secret")
	rawLarge, err := encodeControlPacket(largePkt)
	if err != nil {
		t.Fatalf("encodeControlPacket: %v", err)
	}
	if len(rawLarge) <= 1600 {
		t.Fatalf("expected jumbo control packet > 1600 bytes, got %d", len(rawLarge))
	}
	dst := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ds.port4()}
	if _, err := sender.WriteToUDP(rawLarge, dst); err != nil {
		t.Fatalf("WriteToUDP: %v", err)
	}

	select {
	case got := <-gotCh:
		if got.Observed != largePkt.Observed || len(got.Candidates) != 36 {
			t.Fatalf("unexpected decoded jumbo packet: obs=%q cands=%d", got.Observed, len(got.Candidates))
		}
		if !VerifyControlHMAC(&got, "ldq-server", "jumbo-secret") {
			t.Fatalf("VerifyControlHMAC failed on >1452B control packet")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for >1452B control packet through mediaMuxPacketConn")
	}

	// 2. Verify TunnelServer replaces stale host LocalAddrs across restarts instead of accumulating bloat.
	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "srv-tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	fp := strings.Repeat("a", 64)
	for restart := 0; restart < 4; restart++ {
		portBase := 51000 + restart
		hSock, lErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if lErr != nil {
			t.Fatalf("host sock: %v", lErr)
		}
		reg := ControlPacket{
			Type:   MsgRegister,
			Room:   "restart-room",
			Role:   "host",
			CertFP: fp,
			LocalAddrs: []string{
				fmt.Sprintf("192.168.1.3:%d", portBase),
				fmt.Sprintf("[2001:db8:324c:1ab0::1]:%d", portBase+100),
			},
		}
		SignControlPacket(&reg, "ldq-server", "srv-tok")
		rawReg, _ := encodeControlPacket(reg)
		_, _ = hSock.WriteToUDP(rawReg, srv.Addr())
		_ = hSock.Close()
		time.Sleep(25 * time.Millisecond)
	}

	srv.mu.Lock()
	rm := srv.roomByNameLocked("restart-room")
	localsCount := 0
	if rm != nil && rm.host != nil {
		localsCount = len(rm.host.locals)
	}
	srv.mu.Unlock()
	if localsCount != 2 {
		t.Fatalf("expected server to keep only latest 2 host LocalAddrs after restarts, got %d", localsCount)
	}
}

func TestResolveDualStackDomainAndRefreshHostTargets(t *testing.T) {
	origLookup := dnsLookupDualStackFn
	defer func() { dnsLookupDualStackFn = origLookup }()

	var mu sync.Mutex
	records := map[string][]net.IP{
		"relay-a.example.test": {
			net.ParseIP("203.0.113.10"),
			net.ParseIP("2001:db8::10"),
		},
		"relay-b.example.test": {
			net.ParseIP("198.51.100.20"),
			net.ParseIP("2001:db8::20"),
		},
	}
	dnsLookupDualStackFn = func(_ context.Context, host string) ([]net.IP, error) {
		mu.Lock()
		defer mu.Unlock()
		if ips, ok := records[host]; ok {
			return append([]net.IP(nil), ips...), nil
		}
		return nil, fmt.Errorf("nxdomain: %s", host)
	}

	v4, v6, domainIPs, err := resolveServerEndpointsDetailed(
		context.Background(),
		"dead.example.test:34880, relay-a.example.test:34880; relay-b.example.test:34881, 192.0.2.50:34882",
		34880,
	)
	if err != nil {
		t.Fatalf("resolveServerEndpointsDetailed failed: %v", err)
	}
	if len(v4) != 3 || len(v6) != 2 {
		t.Fatalf("expected 3 IPv4 and 2 IPv6 endpoints, got v4=%v v6=%v", v4, v6)
	}
	if !domainIPs["203.0.113.10:34880"] || !domainIPs["[2001:db8::10]:34880"] || !domainIPs["[2001:db8::20]:34881"] {
		t.Fatalf("expected domain-resolved endpoints tracked, got %+v", domainIPs)
	}
	if domainIPs["192.0.2.50:34882"] {
		t.Fatalf("literal IP should not be tagged as domain-resolved: %+v", domainIPs)
	}

	hostSvc, err := StartHost(HostConfig{
		ServerAddr: "relay-a.example.test:34880",
		Room:       "dns-refresh",
		Token:      "same-secret",
		BindIP:     "127.0.0.1",
		StateDir:   t.TempDir(),
		LanPairPort: -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()

	mu.Lock()
	records["relay-a.example.test"] = []net.IP{
		net.ParseIP("203.0.113.99"),
		net.ParseIP("2001:db8::99"),
	}
	mu.Unlock()

	if !hostSvc.refreshConfiguredServers(context.Background()) {
		t.Fatalf("expected refreshConfiguredServers to detect rotated dual-stack DNS records")
	}
	gotV4, gotV6 := hostSvc.getServerTargets()
	if len(gotV4) != 1 || gotV4[0].String() != "203.0.113.99:34880" {
		t.Fatalf("expected rotated IPv4 203.0.113.99:34880, got %v", gotV4)
	}
	if len(gotV6) != 1 || gotV6[0].String() != "[2001:db8::99]:34880" {
		t.Fatalf("expected rotated IPv6 [2001:db8::99]:34880, got %v", gotV6)
	}
}

func TestMultiRelayNodeSelectionPreferredAddrAndMonitorSwitch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sharedToken := "shared-relay-secret"
	srvA, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: sharedToken})
	if err != nil {
		t.Fatalf("StartServer A: %v", err)
	}
	defer srvA.Close()
	go func() { _ = srvA.Run(ctx) }()

	srvB, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: sharedToken})
	if err != nil {
		t.Fatalf("StartServer B: %v", err)
	}
	defer srvB.Close()
	go func() { _ = srvB.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srvList := srvA.Addr().String() + "," + srvB.Addr().String()
	hostSvc, err := StartHost(HostConfig{
		ServerAddr:  srvList,
		Room:        "multi-relay-room",
		Token:       sharedToken,
		TargetAddr:  echoAddr,
		BindIP:      "127.0.0.1",
		StateDir:    t.TempDir(),
		LanPairPort: -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	// Explicitly request Relay Node B using PreferredRoute + PreferredAddr even though both are relay-v4.
	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srvList,
		Room:               "multi-relay-room",
		Token:              sharedToken,
		Mode:               ModeRelay,
		PreferredRoute:     RouteRelayV4,
		PreferredAddr:      srvB.Addr().String(),
		AllowRelayFallback: false,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PunchTimeout:       time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient multi-relay: %v", err)
	}
	defer cli.Close()

	st := cli.Status()
	if st.ActiveRoute != RouteRelayV4 || st.ActiveAddr != srvB.Addr().String() {
		t.Fatalf("expected active route=%s addr=%s, got route=%s addr=%s remote=%s",
			RouteRelayV4, srvB.Addr().String(), st.ActiveRoute, st.ActiveAddr, st.RemoteAddr)
	}
	if len(st.CandidateStats) < 2 {
		t.Fatalf("expected both relay nodes tracked in CandidateStats, got %+v", st.CandidateStats)
	}

	// Verify live monitor compares sibling relay-v4 node A (faster) against currently active relay-v4 node B.
	now := time.Now()
	cli.mu.Lock()
	cli.startedAt = now.Add(-30 * time.Second)
	cli.probeRoutes[routeKey(RouteRelayV4, srvA.Addr().String())] = &routeMonitorState{
		cand:       CandidateEndpoint{Kind: RouteRelayV4, Addr: srvA.Addr().String()},
		addr:       copyUDPAddr(srvA.Addr()),
		rttMs:      42.0,
		jitterMs:   2.0,
		lossPct:    0.0,
		score:      computeRouteScore(42.0, 2.0, 0.0, RouteRelayV4),
		reachable:  true,
		lastSeenAt: now,
	}
	for round := 0; round < 3; round++ {
		cli.evaluateRouteSwitchLocked(now, 115.0, 0.0)
	}
	afterSt := cli.mu
	_ = afterSt
	suggest := cli.suggestSwitch
	recRoute := cli.recRoute
	recAddr := cli.recAddr
	cli.mu.Unlock()

	if !suggest || recRoute != RouteRelayV4 || recAddr != srvA.Addr().String() {
		t.Fatalf("expected monitor to suggest switching relay-v4 %s -> %s, got suggest=%v route=%s addr=%s",
			srvB.Addr().String(), srvA.Addr().String(), suggest, recRoute, recAddr)
	}
}

func TestSelectLocalLANIPv4sDeduplicatesSameSubnetAndCaps(t *testing.T) {
	ips := []net.IP{
		net.ParseIP("10.0.0.104"),
		net.ParseIP("10.0.0.102"),
		net.ParseIP("10.0.0.101"),
		net.ParseIP("10.0.0.103"),
		net.ParseIP("10.0.1.101"),
		net.ParseIP("192.168.1.25"),
		net.ParseIP("172.16.5.9"),
		net.ParseIP("198.18.0.1"),
		net.ParseIP("127.0.0.1"),
	}
	got := selectLocalLANIPv4s(ips, 59202)
	want := []string{
		"192.168.1.25:59202",
		"10.0.0.101:59202",
		"10.0.1.101:59202",
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d deduped/prioritized local IPv4s %v, got %v", len(want), want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("slot %d mismatch: want %s, got %s (full=%v)", i, want[i], got[i], got)
		}
	}
}

func TestStatusHidesUnreachableLANRoutesButKeepsRelaysAndReachableLAN(t *testing.T) {
	if shouldExposeCandidateInStats(RouteLanV4, "10.0.0.102:59202", routeKey(RouteRelayV4, "203.0.113.20:34880"), false) {
		t.Fatalf("expected unreachable RouteLanV4 to be hidden when relay is active")
	}
	if !shouldExposeCandidateInStats(RouteLanV4, "192.168.1.20:59202", routeKey(RouteRelayV4, "203.0.113.20:34880"), true) {
		t.Fatalf("expected reachable RouteLanV4 to remain visible")
	}
	if !shouldExposeCandidateInStats(RouteLanV4, "192.168.1.20:59202", routeKey(RouteLanV4, "192.168.1.20:59202"), false) {
		t.Fatalf("expected active RouteLanV4 to remain visible even during momentary probe drop")
	}
	if !shouldExposeCandidateInStats(RouteRelayV4, "203.0.113.21:34880", routeKey(RouteRelayV4, "203.0.113.20:34880"), false) {
		t.Fatalf("expected configured unreachable relay route to remain visible")
	}
}

func TestMonitorProbeWaitExceedsCrossRegionRelayRTT(t *testing.T) {
	if monitorProbeWait < 600*time.Millisecond {
		t.Fatalf("monitorProbeWait=%v too small for cross-region 280-350ms routes", monitorProbeWait)
	}
}

func TestApplyMonitorBurstOutcomeHysteresisAndDelayedPongRecovery(t *testing.T) {
	st := &routeMonitorState{
		cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "198.51.100.73:59202"},
		rttMs:     287,
		reachable: true,
	}

	// Single empty burst must keep route reachable while recording 1 miss.
	applyMonitorBurstOutcome(st, 0, 4)
	if !st.reachable {
		t.Fatalf("expected single empty burst to keep reachable=true via hysteresis")
	}
	if st.missedBursts != 1 {
		t.Fatalf("expected missedBursts=1 after first empty burst, got %d", st.missedBursts)
	}

	// Second consecutive empty burst flips route unreachable with 100% loss.
	applyMonitorBurstOutcome(st, 0, 4)
	if st.reachable || st.lossPct != 100 {
		t.Fatalf("expected reachable=false and lossPct=100 after second miss, got reachable=%v loss=%.1f", st.reachable, st.lossPct)
	}

	// Delayed pong recovered via ClientSession.handleMonitorPong clears missedBursts and 100% loss.
	sess := &ClientSession{
		probeRoutes: map[string]*routeMonitorState{
			"p2p_v4|198.51.100.73:59202": st,
		},
		pendingProbes: map[int]pendingProbe{
			42: {
				routeKey: "p2p_v4|198.51.100.73:59202",
				sentAt:   time.Now().Add(-290 * time.Millisecond),
			},
		},
	}
	sess.handleMonitorPong(ControlPacket{Seq: 42}, time.Now())
	if !st.reachable || st.missedBursts != 0 || st.lossPct != 0 {
		t.Fatalf("expected delayed pong to recover route cleanly, got reachable=%v missed=%d loss=%.1f", st.reachable, st.missedBursts, st.lossPct)
	}
	if st.rttMs < 200 {
		t.Fatalf("expected delayed pong RTT >= 200ms, got %.1fms", st.rttMs)
	}
}

func TestResolveServerEndpointsOrderedPreservesSpecOrder(t *testing.T) {
	_, _, _, order, err := resolveServerEndpointsOrdered(
		context.Background(),
		"[2001:db8::2]:34880, 203.0.113.10:34880, [2001:db8::1]",
		34880,
	)
	if err != nil {
		t.Fatalf("resolveServerEndpointsOrdered failed: %v", err)
	}
	if order["[2001:db8::2]:34880"] != 0 || order["203.0.113.10:34880"] != 1 || order["[2001:db8::1]:34880"] != 2 {
		t.Fatalf("unexpected relay spec order map: %+v", order)
	}
}

func TestSortRouteQualityMetricsFixedPriorityAndRelayFillOrder(t *testing.T) {
	relayOrder := map[string]int{
		"[2001:db8::2]:34880": 0, // Relay #1 filled first (IPv6)
		"203.0.113.10:34880":  1, // Relay #2 filled second (IPv4)
		"198.51.100.88:34880": 2, // Relay #3 domain v4
		"[2001:db8::88]:34880": 2, // Relay #3 domain v6 (shares order 2 -> v4 before v6)
	}
	cands := []RouteQualityMetric{
		{Kind: RouteRelayV4, Addr: "203.0.113.10:34880", Reachable: true, Score: 12.0},
		{Kind: RouteP2PV6, Addr: "[2001:db8::9]:50000", Reachable: true, Score: 15.0},
		{Kind: RouteRelayV6, Addr: "[2001:db8::88]:34880", Reachable: true, Score: 18.0},
		{Kind: RouteRelayV6, Addr: "[2001:db8::2]:34880", Reachable: false, Score: 999.0},
		{Kind: RouteP2PV4, Addr: "198.51.100.9:50000", Reachable: false, Score: 999.0},
		{Kind: RouteLanV4, Addr: "192.168.1.9:50000", Reachable: true, Score: 25.0},
		{Kind: RouteRelayV4, Addr: "198.51.100.88:34880", Reachable: true, Score: 40.0},
		{Kind: RouteLanV6, Addr: "[fe80::1]:50000", Reachable: true, Score: 20.0},
	}

	sortRouteQualityMetrics(cands, relayOrder)
	got := make([]string, len(cands))
	for i, c := range cands {
		got[i] = c.Kind + "|" + c.Addr
	}
	want := []string{
		"lan-v4|192.168.1.9:50000",
		"p2p-v4|198.51.100.9:50000",
		"lan-v6|[fe80::1]:50000",
		"p2p-v6|[2001:db8::9]:50000",
		"relay-v6|[2001:db8::2]:34880",
		"relay-v4|203.0.113.10:34880",
		"relay-v4|198.51.100.88:34880",
		"relay-v6|[2001:db8::88]:34880",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("slot %d mismatch: want %s, got %s (full=%v)", i, want[i], got[i], got)
		}
	}

	// Verify ClientSession.Status() preserves relay fill order even when v6 temporarily has lower RTT than v4.
	sess := &ClientSession{
		qConn:          nil,
		activeRoute:    RouteRelayV6,
		activeAddr:     "[2001:db8::2]:34880",
		activeRouteKey: routeKey(RouteRelayV6, "[2001:db8::2]:34880"),
		startedAt:      time.Now(),
		relayOrder: map[string]int{
			"203.0.113.10:34880":  0,
			"[2001:db8::2]:34880": 1,
		},
		probeRoutes: map[string]*routeMonitorState{
			routeKey(RouteRelayV4, "203.0.113.10:34880"): {
				cand:      CandidateEndpoint{Kind: RouteRelayV4, Addr: "203.0.113.10:34880"},
				rttMs:     65.0,
				score:     93.5,
				reachable: true,
			},
			routeKey(RouteRelayV6, "[2001:db8::2]:34880"): {
				cand:      CandidateEndpoint{Kind: RouteRelayV6, Addr: "[2001:db8::2]:34880"},
				rttMs:     30.0,
				score:     58.0,
				reachable: true,
			},
			routeKey(RouteP2PV6, "[2001:db8::9]:50000"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV6, Addr: "[2001:db8::9]:50000"},
				rttMs:     50.0,
				score:     52.0,
				reachable: true,
			},
			routeKey(RouteP2PV4, "198.51.100.9:50000"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "198.51.100.9:50000"},
				rttMs:     80.0,
				score:     82.5,
				reachable: true,
			},
		},
	}
	st := sess.Status()
	if len(st.CandidateStats) != 4 {
		t.Fatalf("expected 4 candidates in Status(), got %+v", st.CandidateStats)
	}
	gotStatusKinds := []string{
		st.CandidateStats[0].Kind + "|" + st.CandidateStats[0].Addr,
		st.CandidateStats[1].Kind + "|" + st.CandidateStats[1].Addr,
		st.CandidateStats[2].Kind + "|" + st.CandidateStats[2].Addr,
		st.CandidateStats[3].Kind + "|" + st.CandidateStats[3].Addr,
	}
	wantStatusKinds := []string{
		"p2p-v4|198.51.100.9:50000",
		"p2p-v6|[2001:db8::9]:50000",
		"relay-v4|203.0.113.10:34880",
		"relay-v6|[2001:db8::2]:34880",
	}
	for i := range wantStatusKinds {
		if gotStatusKinds[i] != wantStatusKinds[i] {
			t.Fatalf("Status slot %d mismatch: want %s, got %s (full=%v)", i, wantStatusKinds[i], gotStatusKinds[i], gotStatusKinds)
		}
	}
}

func TestStatusDeduplicatesP2PRoutesByIPAcrossReachableAndUnreachable(t *testing.T) {
	sess := &ClientSession{
		activeRoute:    RouteP2PV4,
		activeAddr:     "203.0.113.143:51003",
		activeRouteKey: routeKey(RouteP2PV4, "203.0.113.143:51003"),
		startedAt:      time.Now(),
		probeRoutes: map[string]*routeMonitorState{
			// Active IP with active, reachable non-active, and unreachable ports -> only active port remains.
			routeKey(RouteP2PV4, "203.0.113.143:51001"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "203.0.113.143:51001"},
				rttMs:     0,
				lossPct:   100,
				reachable: false,
			},
			routeKey(RouteP2PV4, "203.0.113.143:51002"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "203.0.113.143:51002"},
				rttMs:     40,
				score:     40,
				reachable: true,
			},
			routeKey(RouteP2PV4, "203.0.113.143:51003"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "203.0.113.143:51003"},
				rttMs:     60,
				score:     60,
				reachable: true,
			},
			// Reachable IP with one reachable port and multiple unreachable ports -> only reachable port remains.
			routeKey(RouteP2PV4, "198.51.100.77:61001"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "198.51.100.77:61001"},
				rttMs:     0,
				lossPct:   100,
				reachable: false,
			},
			routeKey(RouteP2PV4, "198.51.100.77:61002"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "198.51.100.77:61002"},
				rttMs:     35,
				score:     35,
				reachable: true,
			},
			// All-unreachable IP across multiple ports -> collapses to at most one entry.
			routeKey(RouteP2PV4, "198.51.100.40:41001"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "198.51.100.40:41001"},
				lossPct:   100,
				reachable: false,
			},
			routeKey(RouteP2PV4, "198.51.100.40:41002"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "198.51.100.40:41002"},
				lossPct:   100,
				reachable: false,
			},
			routeKey(RouteP2PV4, "198.51.100.40:41003"): {
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: "198.51.100.40:41003"},
				lossPct:   100,
				reachable: false,
			},
			// Relay entries on same IP different ports stay distinct.
			routeKey(RouteRelayV4, "203.0.113.10:34880"): {
				cand:      CandidateEndpoint{Kind: RouteRelayV4, Addr: "203.0.113.10:34880"},
				rttMs:     25,
				score:     53,
				reachable: true,
			},
			routeKey(RouteRelayV4, "203.0.113.10:34881"): {
				cand:      CandidateEndpoint{Kind: RouteRelayV4, Addr: "203.0.113.10:34881"},
				rttMs:     30,
				score:     58,
				reachable: true,
			},
		},
	}

	st := sess.Status()
	if len(st.CandidateStats) != 5 {
		t.Fatalf("expected 5 deduplicated candidates (3 unique P2P IPs + 2 relays), got %d: %+v", len(st.CandidateStats), st.CandidateStats)
	}
	seenAddrs := make(map[string]RouteQualityMetric, len(st.CandidateStats))
	for _, c := range st.CandidateStats {
		seenAddrs[c.Kind+"|"+c.Addr] = c
	}
	if _, ok := seenAddrs["p2p-v4|203.0.113.143:51003"]; !ok {
		t.Fatalf("expected active 203.0.113.143:51003 to win, got %+v", st.CandidateStats)
	}
	if c, ok := seenAddrs["p2p-v4|198.51.100.77:61002"]; !ok || !c.Reachable {
		t.Fatalf("expected reachable 198.51.100.77:61002 to win, got %+v", st.CandidateStats)
	}
	unreachCount := 0
	for _, c := range st.CandidateStats {
		if c.Kind == RouteP2PV4 && strings.HasPrefix(c.Addr, "198.51.100.40:") {
			unreachCount++
			if c.Reachable {
				t.Fatalf("expected 198.51.100.40 entry to remain unreachable, got %+v", c)
			}
		}
	}
	if unreachCount != 1 {
		t.Fatalf("expected exactly 1 deduplicated entry for unreachable 198.51.100.40, got %d (%+v)", unreachCount, st.CandidateStats)
	}
	if _, ok := seenAddrs["relay-v4|203.0.113.10:34880"]; !ok {
		t.Fatalf("expected relay port 34880 preserved, got %+v", st.CandidateStats)
	}
	if _, ok := seenAddrs["relay-v4|203.0.113.10:34881"]; !ok {
		t.Fatalf("expected relay port 34881 preserved, got %+v", st.CandidateStats)
	}
}

func TestMultiRelayDistinctPerServerTokensAndNoRoomFallback(t *testing.T) {
	// Verify ResolveEffectiveRelayEntries keeps empty token as unauthenticated
	// when RelayServers is explicitly provided, never falling back to room Token.
	eff := ResolveEffectiveRelayEntries(
		[]RelayServerEntry{
			{Addr: "relay1.example.com:34880", Token: "tok-1"},
			{Addr: "relay2.example.com:34880", Token: ""},
		},
		"",
		"legacy-srv-ignored",
		"room-secret-must-not-leak",
		34880,
	)
	if len(eff) != 2 || eff[0].Token != "tok-1" || eff[1].Token != "" {
		t.Fatalf("expected explicit RelayServers tokens preserved without fallback, got %+v", eff)
	}

	// Legacy mode (no RelayServers) still falls back to ServerToken -> Token.
	legacy := ResolveEffectiveRelayEntries(nil, "legacy.example.com", "", "room-fallback", 34880)
	if len(legacy) != 1 || legacy[0].Token != "room-fallback" {
		t.Fatalf("expected legacy fallback to room token, got %+v", legacy)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv1, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "hmac-srv-one"})
	if err != nil {
		t.Fatalf("StartServer 1: %v", err)
	}
	defer srv1.Close()
	go func() { _ = srv1.Run(ctx) }()

	srv2, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "hmac-srv-two"})
	if err != nil {
		t.Fatalf("StartServer 2: %v", err)
	}
	defer srv2.Close()
	go func() { _ = srv2.Run(ctx) }()

	srvOpen, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: ""})
	if err != nil {
		t.Fatalf("StartServer Open: %v", err)
	}
	defer srvOpen.Close()
	go func() { _ = srvOpen.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	hostRelays := []RelayServerEntry{
		{Name: "腾讯云广州", Addr: srv1.Addr().String(), Token: "hmac-srv-one"},
		{Name: "阿里云香港", Addr: srv2.Addr().String(), Token: "hmac-srv-two"},
		{Addr: srvOpen.Addr().String(), Token: ""},
	}
	hostSvc, err := StartHost(HostConfig{
		RelayServers: hostRelays,
		Room:         "hetero-room",
		Token:        "room-pass-distinct",
		TargetAddr:   echoAddr,
		BindIP:       "127.0.0.1",
		StateDir:     t.TempDir(),
		LanPairPort:  -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(180 * time.Millisecond)

	// Connect client selecting srv2 (second authenticated relay with hmac-srv-two) and srvOpen (empty token).
	cli, err := StartClient(ctx, ClientConfig{
		RelayServers: []RelayServerEntry{
			{Name: "阿里云香港", Addr: srv2.Addr().String(), Token: "hmac-srv-two"},
			{Addr: srvOpen.Addr().String(), Token: ""},
		},
		Room:               "hetero-room",
		Token:              "room-pass-distinct",
		Mode:               ModeRelay,
		PreferredRoute:     RouteRelayV4,
		PreferredAddr:      srv2.Addr().String(),
		AllowRelayFallback: false,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PunchTimeout:       time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient hetero relays: %v", err)
	}
	defer cli.Close()

	st := cli.Status()
	if st.ActiveAddr != srv2.Addr().String() {
		t.Fatalf("expected active addr %s, got %s", srv2.Addr().String(), st.ActiveAddr)
	}
	if len(st.RelayServers) != 2 || st.RelayServers[0].Token != "hmac-srv-two" || st.RelayServers[1].Token != "" {
		t.Fatalf("expected TunnelStatus.RelayServers to preserve per-relay secrets, got %+v", st.RelayServers)
	}
	foundNamedCand := false
	for _, c := range st.CandidateStats {
		if c.Kind == RouteRelayV4 && c.Addr == srv2.Addr().String() && c.NodeName == "阿里云香港" {
			foundNamedCand = true
			break
		}
	}
	if !foundNamedCand {
		t.Fatalf("expected CandidateStats to carry relay NodeName '阿里云香港', got %+v", st.CandidateStats)
	}

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", cli.LocalPort()), 2*time.Second)
	if err != nil {
		t.Fatalf("dial client local port: %v", err)
	}
	defer conn.Close()
	payload := []byte("hetero-relay-ping")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write echo: %v", err)
	}
	buf := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Read(buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(buf) != string(payload) {
		t.Fatalf("echo mismatch: want %q got %q", payload, buf)
	}

	// ProbeRemoteHosts must probe srv1 & srv2 concurrently with distinct HMAC secrets and fail wrong secret on srv1.
	probeCtx, probeCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	probes := ProbeRemoteHosts(probeCtx, []HostProbeTarget{
		{
			ProfileID:     "ok-hetero",
			TransportMode: "RELAY_ONLY",
			RelayServers: []RelayServerEntry{
				{Addr: srv1.Addr().String(), Token: "hmac-srv-one"},
				{Addr: srv2.Addr().String(), Token: "hmac-srv-two"},
			},
			Room:             "hetero-room",
			Token:            "room-pass-distinct",
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			IdentityDir:      t.TempDir(),
		},
		{
			ProfileID:     "bad-srv1-secret",
			TransportMode: "RELAY_ONLY",
			RelayServers: []RelayServerEntry{
				{Addr: srv1.Addr().String(), Token: "wrong-token"},
			},
			Room:             "hetero-room",
			Token:            "room-pass-distinct",
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			IdentityDir:      t.TempDir(),
		},
	})
	probeCancel()
	var okProbe, badProbe HostProbeResult
	for _, r := range probes {
		switch r.ProfileID {
		case "ok-hetero":
			okProbe = r
		case "bad-srv1-secret":
			badProbe = r
		}
	}
	if !okProbe.Online {
		t.Fatalf("expected ok-hetero probe online, got %+v", okProbe)
	}
	if badProbe.Online {
		t.Fatalf("expected bad-srv1-secret probe offline, got %+v", badProbe)
	}
}

func TestStrictConfiguredRelayNoAutoIPv6AndDomainDualStack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1) Domain relay entries MUST still resolve dual-stack (IPv4 + IPv6) via DNS without mutating configured entries.
	origLookup := dnsLookupDualStackFn
	dnsLookupDualStackFn = func(_ context.Context, host string) ([]net.IP, error) {
		if strings.EqualFold(host, "dual-relay.example.test") {
			return []net.IP{net.ParseIP("198.51.100.20"), net.ParseIP("2001:db8:20::1")}, nil
		}
		return origLookup(ctx, host)
	}
	domainResolved, err := resolveRelayServerEndpointsWithMeta(ctx, []RelayServerEntry{
		{Name: "双栈域名节点", Addr: "dual-relay.example.test:34880", Token: "dom-sec"},
	}, 34880)
	dnsLookupDualStackFn = origLookup
	if err != nil {
		t.Fatalf("resolveRelayServerEndpointsWithMeta domain: %v", err)
	}
	if len(domainResolved.v4) != 1 || domainResolved.v4[0].String() != "198.51.100.20:34880" ||
		len(domainResolved.v6) != 1 || domainResolved.v6[0].String() != "[2001:db8:20::1]:34880" {
		t.Fatalf("expected domain to resolve dual-stack v4+v6, got v4=%v v6=%v", domainResolved.v4, domainResolved.v6)
	}
	if summary := RelayServerAddrsString([]RelayServerEntry{{Name: "双栈域名节点", Addr: "dual-relay.example.test:34880", Token: "dom-sec"}}, 34880); summary != "dual-relay.example.test:34880" {
		t.Fatalf("expected domain entry string unchanged, got %q", summary)
	}

	// 2) IPv4-only literal relay talking to a dual-stack server must NOT auto-discover or add IPv6
	// in HostService, PairHostResult, or ClientSession.
	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{
		ListenAddr: ":0",
		Token:      "strict-hmac",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	if srv.Addr() == nil || srv.Addr6() == nil {
		t.Skipf("dual-stack wildcard server did not bind both v4 (%v) and v6 (%v)", srv.Addr(), srv.Addr6())
	}
	srvV4Spec := formatHostPort("127.0.0.1", srv.Addr().Port)
	srvV6Spec := formatHostPort("::1", srv.Addr6().Port)
	srv.cfg.PublicV4 = srvV4Spec
	srv.cfg.PublicV6 = srvV6Spec
	go func() { _ = srv.Run(ctx) }()

	hostRelays := []RelayServerEntry{
		{Name: "仅IPv4节点", Addr: srvV4Spec, Token: "strict-hmac"},
	}
	host, err := StartHost(HostConfig{
		RelayServers:        hostRelays,
		Room:                "strict-v4-room",
		Token:               "strict-room-tok",
		HostName:            "STRICT-HOST",
		TargetAddr:          echoAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		UseUPnP:             false,
		StateDir:            t.TempDir(),
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	pairSt, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	qrParsed, err := ParsePairURI(pairSt.URI)
	if err != nil {
		t.Fatalf("ParsePairURI: %v", err)
	}
	crossNetQR := BuildPairURI(PairingStartOptions{
		HostName:        qrParsed.HostName,
		ServerAddr:      qrParsed.ServerAddr,
		RelayServers:    qrParsed.RelayServers,
		Room:            qrParsed.Room,
		ServerToken:     qrParsed.ServerToken,
		HostFingerprint: qrParsed.HostFingerprint,
	}, qrParsed.QRSecret)

	clientDir := t.TempDir()
	paired, err := PairHost(ctx, PairHostRequest{
		QRURI:            crossNetQR,
		DeviceName:       "Strict-Client",
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		IdentityDir:      clientDir,
		Timeout:          8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost: %v", err)
	}
	if len(paired.RelayServers) != 1 || paired.RelayServers[0].Addr != srvV4Spec || paired.RelayServers[0].Name != "仅IPv4节点" {
		t.Fatalf("expected paired RelayServers strictly [仅IPv4节点:%s], got %+v", srvV4Spec, paired.RelayServers)
	}
	if len(paired.ServerAddrs) != 1 || paired.ServerAddrs[0] != srvV4Spec {
		t.Fatalf("expected paired ServerAddrs strictly [%s], got %v", srvV4Spec, paired.ServerAddrs)
	}

	effHostRelays := host.effectiveRelayEntries()
	if len(effHostRelays) != 1 || effHostRelays[0].Addr != srvV4Spec {
		t.Fatalf("expected host effectiveRelayEntries strictly [%s], got %+v", srvV4Spec, effHostRelays)
	}

	cli, err := StartClient(ctx, ClientConfig{
		RelayServers:       paired.RelayServers,
		Room:               paired.Room,
		Token:              paired.Token,
		PeerFingerprint:    paired.HostFingerprint,
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        clientDir,
		PunchTimeout:       time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer cli.Close()

	st := cli.Status()
	if len(st.RelayServers) != 1 || st.RelayServers[0].Addr != srvV4Spec || st.RelayServers[0].Name != "仅IPv4节点" {
		t.Fatalf("expected client Status.RelayServers strictly [仅IPv4节点:%s], got %+v", srvV4Spec, st.RelayServers)
	}
	if len(st.ServerAddrs) != 1 || st.ServerAddrs[0] != srvV4Spec {
		t.Fatalf("expected client Status.ServerAddrs strictly [%s], got %v", srvV4Spec, st.ServerAddrs)
	}
	for _, c := range st.CandidateStats {
		if strings.Contains(c.Addr, srvV6Spec) {
			t.Fatalf("unexpected auto-added IPv6 candidate %+v", c)
		}
	}
	verifyProxyEcho(t, st.LocalPort)
}

func startBlackholeNATProxy(t *testing.T, targetAddr *net.UDPAddr) (proxyAddr string, blackholePort *atomic.Int32, lastAcceptedPort *atomic.Int32, closeFn func()) {
	t.Helper()
	frontConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP front: %v", err)
	}
	backConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		_ = frontConn.Close()
		t.Fatalf("ListenUDP back: %v", err)
	}
	bh := &atomic.Int32{}
	lastPort := &atomic.Int32{}

	var clientMu sync.Mutex
	var lastClient *net.UDPAddr

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := frontConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if blocked := int(bh.Load()); blocked > 0 && remote.Port == blocked {
				continue
			}
			lastPort.Store(int32(remote.Port))
			clientMu.Lock()
			lastClient = copyUDPAddr(remote)
			clientMu.Unlock()
			_, _ = backConn.WriteToUDP(buf[:n], targetAddr)
		}
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, _, rErr := backConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			clientMu.Lock()
			dst := copyUDPAddr(lastClient)
			clientMu.Unlock()
			if dst == nil {
				continue
			}
			if blocked := int(bh.Load()); blocked > 0 && dst.Port == blocked {
				continue
			}
			_, _ = frontConn.WriteToUDP(buf[:n], dst)
		}
	}()

	return frontConn.LocalAddr().String(), bh, lastPort, func() {
		_ = frontConn.Close()
		_ = backConn.Close()
	}
}

func TestHostHeartbeatTimeoutRebindsFreshPort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "nat-heal-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	proxyAddr, blackholePort, lastAcceptedPort, stopProxy := startBlackholeNATProxy(t, srv.Addr())
	defer stopProxy()

	host, err := StartHost(HostConfig{
		RelayServers: []RelayServerEntry{
			{Name: "NAT模拟节点", Addr: proxyAddr, Token: "nat-heal-secret"},
		},
		Room:                "nat-blackhole-room",
		Token:               "nat-room-tok",
		HostName:            "NAT-HOST",
		TargetAddr:          echoAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		UseUPnP:             false,
		StateDir:            t.TempDir(),
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()

	host.registerInterval = 35 * time.Millisecond
	host.ackTimeout = 130 * time.Millisecond
	host.rebindCooldownBase = 80 * time.Millisecond
	initialPort := host.LocalPort()

	go func() { _ = host.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		host.healthMu.Lock()
		fh := host.famHealth["v4"]
		acked := fh != nil && !fh.lastAckAt.IsZero()
		host.healthMu.Unlock()
		if acked {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	host.healthMu.Lock()
	if host.famHealth["v4"] == nil || host.famHealth["v4"].lastAckAt.IsZero() {
		host.healthMu.Unlock()
		t.Fatalf("host never received initial MsgRegistered ACK")
	}
	host.healthMu.Unlock()

	// Blackhole initialPort (simulating stale router/CGNAT conntrack after WAN reconnect).
	blackholePort.Store(int32(initialPort))

	deadline = time.Now().Add(4 * time.Second)
	recovered := false
	for time.Now().Before(deadline) {
		curPort := host.LocalPort()
		host.healthMu.Lock()
		fh := host.famHealth["v4"]
		reboundAcked := curPort != initialPort &&
			fh != nil &&
			!fh.lastRebindAt.IsZero() &&
			fh.lastAckAt.After(fh.lastRebindAt)
		host.healthMu.Unlock()
		if reboundAcked && int(lastAcceptedPort.Load()) == curPort {
			recovered = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !recovered {
		t.Fatalf("expected host to auto-rebind away from blackholed port %d and recover MsgRegistered ACK (curPort=%d, lastProxyPort=%d)",
			initialPort, host.LocalPort(), lastAcceptedPort.Load())
	}

	probeRes := ProbeRemoteHosts(ctx, []HostProbeTarget{{
		ProfileID:        "nat-check",
		TransportMode:    "P2P_FIRST",
		ServerAddr:       proxyAddr,
		ServerToken:      "nat-heal-secret",
		Room:             "nat-blackhole-room",
		Token:            "nat-room-tok",
		PeerFingerprint:  host.Fingerprint(),
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		IdentityDir:      t.TempDir(),
	}})
	if len(probeRes) != 1 || !probeRes[0].Online {
		t.Fatalf("expected host online via probe after NAT recovery, got %+v", probeRes)
	}
}

func TestHostActiveConnSuppressesHeartbeatRebindAndIPChangeHealsV6Only(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "guard-hmac",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := StartHost(HostConfig{
		RelayServers: []RelayServerEntry{
			{Name: "测试节点", Addr: srv.Addr().String(), Token: "guard-hmac"},
		},
		Room:                "guard-room",
		Token:               "guard-tok",
		HostName:            "GUARD-HOST",
		TargetAddr:          echoAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		UseUPnP:             false,
		StateDir:            t.TempDir(),
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()

	// Seed an initial v6 slot alongside v4 to verify selective per-family NIC change rebind.
	if c6, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0}); err == nil {
		mux6 := newMediaMuxPacketConn(c6)
		tr6 := &quic.Transport{Conn: mux6}
		s6 := &familyTransportSlot{fam: "v6", conn: c6, mux: mux6, tr: tr6, bound: "2001:db8:1::1"}
		host.dsMu.Lock()
		host.slot6 = s6
		host.ds = buildDualStackSnapshot(host.slot4, host.slot6)
		host.dsMu.Unlock()
	}

	var wantV6 atomic.Value
	wantV6.Store("2001:db8:1::1")
	host.desiredBindIPsFn = func(bindIP string, wantV4, wantV6Flag bool) (string, string, bool, bool) {
		v6, _ := wantV6.Load().(string)
		return "", v6, false, wantV6Flag
	}
	host.rebindNewSlotFn = func(fam, bindIP string) (*familyTransportSlot, error) {
		if fam == "v6" {
			c, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
			if err != nil {
				return nil, err
			}
			m := newMediaMuxPacketConn(c)
			v6, _ := wantV6.Load().(string)
			return &familyTransportSlot{fam: "v6", conn: c, mux: m, tr: &quic.Transport{Conn: m}, bound: v6}, nil
		}
		return newFamilyTransportSlot(fam, bindIP)
	}

	host.registerInterval = 35 * time.Millisecond
	host.ackTimeout = 100 * time.Millisecond
	initialPort4 := host.LocalPort()
	initialPort6 := host.LocalPort6()

	// Simulate active session BEFORE Run so heartbeat timeout must NOT disrupt sockets.
	sentinelConn := new(quic.Conn)
	host.activeConnsMu.Lock()
	host.activeConns[sentinelConn] = "dummy"
	host.activeConnsMu.Unlock()

	go func() { _ = host.Run(ctx) }()

	// Even if v6 changes while session is active, socket must remain pinned until session ends.
	wantV6.Store("2001:db8:2::2")
	time.Sleep(250 * time.Millisecond)
	if host.LocalPort() != initialPort4 || host.LocalPort6() != initialPort6 {
		t.Fatalf("expected active connection to suppress rebind (v4 %d->%d, v6 %d->%d)",
			initialPort4, host.LocalPort(), initialPort6, host.LocalPort6())
	}

	// Clear active session -> v6 must immediately heal to the new IPv6 prefix while healthy v4 stays put.
	host.activeConnsMu.Lock()
	delete(host.activeConns, sentinelConn)
	host.activeConnsMu.Unlock()

	if initialPort6 > 0 {
		deadline := time.Now().Add(2 * time.Second)
		reboundV6 := false
		for time.Now().Before(deadline) {
			host.dsMu.RLock()
			curSlot6 := host.slot6
			curBound6 := ""
			if curSlot6 != nil {
				curBound6 = curSlot6.bound
			}
			host.dsMu.RUnlock()
			if curBound6 == "2001:db8:2::2" && host.LocalPort6() != initialPort6 {
				reboundV6 = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !reboundV6 {
			t.Fatalf("expected v6 transport to rebind to 2001:db8:2::2 with new port (oldPort6=%d curPort6=%d)",
				initialPort6, host.LocalPort6())
		}
	}
	if host.LocalPort() != initialPort4 {
		t.Fatalf("expected healthy v4 port %d to remain untouched when only v6 prefix rotated, got %d",
			initialPort4, host.LocalPort())
	}
}

func TestP2PLockedSuppressesInitialRelayFallbackUntilManualRelay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "lock-srv-tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	// 1. Register a host peer via signaling only while ignoring direct P2P punch pings.
	// When AllowRelayFallback=false (autoSwitchRelay=false), client must fail with P2P lock error
	// instead of silently falling back to srv relay; ModeRelay still accepts manual selection.
	hostSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP hostSock: %v", err)
	}
	defer hostSock.Close()
	deadP2P, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP deadP2P: %v", err)
	}
	deadAddr := deadP2P.LocalAddr().String()
	_ = deadP2P.Close()

	reg := ControlPacket{
		Type:       MsgRegister,
		Room:       "p2p-lock-room",
		Role:       "host",
		CertFP:     strings.Repeat("ab", 32),
		LocalAddrs: []string{deadAddr},
	}
	SignControlPacket(&reg, "ldq-server", "lock-srv-tok")
	rawReg, _ := encodeControlPacket(reg)
	if _, err := hostSock.WriteToUDP(rawReg, srv.Addr()); err != nil {
		t.Fatalf("send MsgRegister: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	_, lockedErr := StartClient(ctx, ClientConfig{
		ServerAddr:             srv.Addr().String(),
		Room:                   "p2p-lock-room",
		Token:                  "room-secret",
		ServerToken:            "lock-srv-tok",
		Mode:                   ModeP2P,
		AllowRelayFallback:     false,
		DisableAutoRelaySwitch: true,
		BindIP:                 "127.0.0.1",
		IdentityDir:            t.TempDir(),
		PunchTimeout:           350 * time.Millisecond,
		DialTimeout:            300 * time.Millisecond,
	})
	if lockedErr == nil || !strings.Contains(lockedErr.Error(), "已锁定 P2P 直连") {
		t.Fatalf("expected P2P-locked timeout error without relay fallback, got %v", lockedErr)
	}

	// 2. With a real host, P2P-locked session connects over P2P while keeping relay probe telemetry
	// visible for manual "switch to relay", and SetAutoSwitchRelay(false) keeps AllowRelayFallback=false.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "p2p-lock-live",
		Token:               "room-secret",
		ServerToken:         "lock-srv-tok",
		TargetAddr:          ln.Addr().String(),
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:             srv.Addr().String(),
		Room:                   "p2p-lock-live",
		Token:                  "room-secret",
		ServerToken:            "lock-srv-tok",
		Mode:                   ModeP2P,
		AllowRelayFallback:     false,
		DisableAutoRelaySwitch: true,
		BindIP:                 "127.0.0.1",
		IdentityDir:            t.TempDir(),
		PunchTimeout:           time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient P2P-locked live: %v", err)
	}
	defer cli.Close()

	st := cli.Status()
	if st.Mode != ModeP2P || isRelayRoute(st.ActiveRoute) {
		t.Fatalf("expected active P2P connection, got mode=%s route=%s", st.Mode, st.ActiveRoute)
	}
	sawRelayCand := false
	for _, cand := range st.CandidateStats {
		if isRelayRoute(cand.Kind) {
			sawRelayCand = true
			break
		}
	}
	if !sawRelayCand {
		t.Fatalf("expected relay candidate to remain probed for manual switching, got %+v", st.CandidateStats)
	}

	cli.SetAutoSwitchRelay(true)
	cli.SetAutoSwitchRelay(false)
	cli.mu.Lock()
	allowFallbackAfterDisable := cli.cfg.AllowRelayFallback
	disableAutoAfterDisable := cli.cfg.DisableAutoRelaySwitch
	cli.mu.Unlock()
	if allowFallbackAfterDisable || !disableAutoAfterDisable {
		t.Fatalf("expected SetAutoSwitchRelay(false) to disable both AllowRelayFallback and auto-switch, got allow=%v disable=%v",
			allowFallbackAfterDisable, disableAutoAfterDisable)
	}
}

func TestHostActiveV4ConnDoesNotBlockDeadV6PrefixRebind(t *testing.T) {
	if probeLn, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0}); err != nil {
		t.Skipf("IPv6 loopback unavailable in environment: %v", err)
	} else {
		_ = probeLn.Close()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "fam-guard-hmac",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := StartHost(HostConfig{
		RelayServers: []RelayServerEntry{
			{Name: "测试节点", Addr: srv.Addr().String(), Token: "fam-guard-hmac"},
		},
		Room:                "fam-guard-room",
		Token:               "fam-guard-tok",
		HostName:            "FAM-GUARD-HOST",
		TargetAddr:          echoAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		UseUPnP:             false,
		StateDir:            t.TempDir(),
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()

	c6, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
	if err != nil {
		t.Fatalf("listenUDP6Strict: %v", err)
	}
	mux6 := newMediaMuxPacketConn(c6)
	tr6 := &quic.Transport{Conn: mux6}
	s6 := &familyTransportSlot{fam: "v6", conn: c6, mux: mux6, tr: tr6, bound: "2001:db8:1::1"}
	host.dsMu.Lock()
	host.slot6 = s6
	host.ds = buildDualStackSnapshot(host.slot4, host.slot6)
	v4Mux := host.slot4.mux
	host.dsMu.Unlock()

	var wantV6 atomic.Value
	wantV6.Store("2001:db8:1::1")
	host.desiredBindIPsFn = func(bindIP string, wantV4, wantV6Flag bool) (string, string, bool, bool) {
		v6, _ := wantV6.Load().(string)
		return "", v6, false, wantV6Flag
	}
	host.rebindNewSlotFn = func(fam, bindIP string) (*familyTransportSlot, error) {
		if fam == "v6" {
			c, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
			if err != nil {
				return nil, err
			}
			m := newMediaMuxPacketConn(c)
			v6, _ := wantV6.Load().(string)
			return &familyTransportSlot{fam: "v6", conn: c, mux: m, tr: &quic.Transport{Conn: m}, bound: v6}, nil
		}
		return newFamilyTransportSlot(fam, bindIP)
	}

	host.registerInterval = 35 * time.Millisecond
	host.ackTimeout = 100 * time.Millisecond
	initialPort4 := host.LocalPort()
	initialPort6 := host.LocalPort6()

	// Register an active IPv4 session bound specifically to slot4.mux.
	v4Conn := new(quic.Conn)
	host.activeConnsMu.Lock()
	host.activeConns[v4Conn] = "v4-active-client"
	host.activeConnMuxes[v4Conn] = v4Mux
	host.activeConnsMu.Unlock()
	defer func() {
		host.activeConnsMu.Lock()
		delete(host.activeConns, v4Conn)
		delete(host.activeConnMuxes, v4Conn)
		host.activeConnsMu.Unlock()
	}()

	go func() { _ = host.Run(ctx) }()

	// Rotate IPv6 prefix while IPv4 session remains active: v6 MUST self-heal, v4 MUST stay untouched.
	wantV6.Store("2001:db8:2::2")
	deadline := time.Now().Add(2 * time.Second)
	healedPort6 := 0
	for time.Now().Before(deadline) {
		host.dsMu.RLock()
		curSlot6 := host.slot6
		curBound6 := ""
		if curSlot6 != nil {
			curBound6 = curSlot6.bound
		}
		host.dsMu.RUnlock()
		if curBound6 == "2001:db8:2::2" && host.LocalPort6() != initialPort6 {
			healedPort6 = host.LocalPort6()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if healedPort6 == 0 {
		t.Fatalf("expected dead IPv6 slot to rebind even with active IPv4 session (oldPort6=%d curPort6=%d)",
			initialPort6, host.LocalPort6())
	}
	if host.LocalPort() != initialPort4 {
		t.Fatalf("expected active IPv4 port %d to remain untouched while v6 rebound, got %d",
			initialPort4, host.LocalPort())
	}

	// Now attach an active session on the new slot6.mux: further v6 rotation MUST be suppressed until cleared.
	host.dsMu.RLock()
	curV6Mux := host.slot6.mux
	host.dsMu.RUnlock()
	v6Conn := new(quic.Conn)
	host.activeConnsMu.Lock()
	host.activeConns[v6Conn] = "v6-active-client"
	host.activeConnMuxes[v6Conn] = curV6Mux
	host.activeConnsMu.Unlock()
	defer func() {
		host.activeConnsMu.Lock()
		delete(host.activeConns, v6Conn)
		delete(host.activeConnMuxes, v6Conn)
		host.activeConnsMu.Unlock()
	}()
	// Clear the 3s per-family rebind cooldown so the second prefix rotation is eligible immediately.
	host.healthMu.Lock()
	if fh6 := host.famHealth["v6"]; fh6 != nil {
		fh6.lastRebindAt = time.Time{}
	}
	host.healthMu.Unlock()

	wantV6.Store("2001:db8:3::3")
	time.Sleep(250 * time.Millisecond)
	if host.LocalPort6() != healedPort6 {
		t.Fatalf("expected active IPv6 session on slot6.mux to suppress v6 rebind (%d -> %d)",
			healedPort6, host.LocalPort6())
	}

	// Removing v6Conn allows v6 to rebind to 2001:db8:3::3 while v4Conn still stays untouched.
	host.activeConnsMu.Lock()
	delete(host.activeConns, v6Conn)
	delete(host.activeConnMuxes, v6Conn)
	host.activeConnsMu.Unlock()

	deadline2 := time.Now().Add(2 * time.Second)
	healed2 := false
	for time.Now().Before(deadline2) {
		host.dsMu.RLock()
		curSlot6 := host.slot6
		curBound6 := ""
		if curSlot6 != nil {
			curBound6 = curSlot6.bound
		}
		host.dsMu.RUnlock()
		if curBound6 == "2001:db8:3::3" && host.LocalPort6() != healedPort6 {
			healed2 = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !healed2 {
		t.Fatalf("expected v6 to rebind to 2001:db8:3::3 after v6Conn closed (healedPort6=%d curPort6=%d)",
			healedPort6, host.LocalPort6())
	}
	if host.LocalPort() != initialPort4 {
		t.Fatalf("expected active IPv4 port %d to remain untouched, got %d", initialPort4, host.LocalPort())
	}
}
