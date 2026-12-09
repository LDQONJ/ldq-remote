package tunnel

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestServerReplayCacheImmuneToUnauthPairQueryFlood(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "srv-flood-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	// Wait briefly until loop enters accept/read.
	time.Sleep(50 * time.Millisecond)

	attackerSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("attacker ListenUDP: %v", err)
	}
	defer attackerSock.Close()

	attackerFP := strings.Repeat("1A", 32)
	// First send 40 real UDP MsgPairQuery packets with invalid PairKey from a single IP;
	// this triggers both pairLimiter and pairQueryRate -> global limiter block, without polluting replay cache.
	for i := 0; i < 40; i++ {
		pkt := ControlPacket{
			Type:      MsgPairQuery,
			Role:      "client",
			CertFP:    attackerFP,
			PairKey:   "deadbeefcafebabe00112233",
			Timestamp: time.Now().UnixMilli(),
			Nonce:     NewNonceHex(),
		}
		raw, _ := encodeControlPacket(pkt)
		_, _ = attackerSock.WriteToUDP(raw, srv.Addr())
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if srv.limiter.IsBlocked(attackerSock.LocalAddr()) && srv.pairLimiter.IsBlocked(attackerSock.LocalAddr()) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !srv.pairLimiter.IsBlocked(attackerSock.LocalAddr()) {
		t.Fatalf("expected pairLimiter to block repeated bad MsgPairQuery")
	}
	if !srv.limiter.IsBlocked(attackerSock.LocalAddr()) {
		t.Fatalf("expected pairQueryRate flood to escalate to global limiter block")
	}

	// Simulate 20,000 more unauthenticated MsgPairQuery flood packets directly into handleControl from another IP.
	remoteFlood := &net.UDPAddr{IP: net.ParseIP("203.0.113.55"), Port: 45000}
	nowMs := time.Now().UnixMilli()
	for i := 0; i < 20000; i++ {
		if srv.limiter.IsBlocked(remoteFlood) {
			continue
		}
		srv.handleControl(ControlPacket{
			Type:      MsgPairQuery,
			Role:      "client",
			CertFP:    attackerFP,
			PairKey:   "badpairkey00000000000000",
			Timestamp: nowMs,
			Nonce:     NewNonceHex(),
		}, nil, "v4", remoteFlood)
	}

	srv.replay.mu.Lock()
	replayLen := len(srv.replay.seen)
	srv.replay.mu.Unlock()
	if replayLen != 0 {
		t.Fatalf("expected 0 entries in replay cache from failed MsgPairQuery flood, got %d", replayLen)
	}

	// Verify legitimate signed MsgRegister from an unblocked IP still succeeds immediately.
	legitHostAddr := &net.UDPAddr{IP: net.ParseIP("198.51.100.12"), Port: 50001}
	hostFP := strings.Repeat("B2", 32)
	reg := ControlPacket{
		Type:   MsgRegister,
		Room:   "legit-room",
		Role:   "host",
		CertFP: hostFP,
	}
	SignControlPacket(&reg, "ldq-server", "srv-flood-secret")
	rawReg, _ := encodeControlPacket(reg)
	srv.handleControl(reg, rawReg, "v4", legitHostAddr)

	srv.mu.Lock()
	rm := srv.roomByNameLocked("legit-room")
	srv.mu.Unlock()
	if rm == nil || rm.host == nil || rm.host.certFP != hostFP {
		t.Fatalf("expected legitimate host to register cleanly after flood, got %+v", rm)
	}
}

func TestServerPairRelayQuotaAndCancelPurge(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "srv-pair-quota",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	hostSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer hostSock.Close()

	cliSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer cliSock.Close()

	hostFP := strings.Repeat("C3", 32)
	cliFP := strings.Repeat("D4", 32)
	pairKey := PairLookupKey("K7M3P-9WQ2R")

	// Host registers room + active pair entry.
	reg := ControlPacket{Type: MsgRegister, Room: "pair-room", Role: "host", CertFP: hostFP}
	SignControlPacket(&reg, "ldq-server", "srv-pair-quota")
	rawReg, _ := encodeControlPacket(reg)
	if _, err := hostSock.WriteToUDP(rawReg, srv.Addr()); err != nil {
		t.Fatal(err)
	}
	preg := ControlPacket{Type: MsgPairRegister, Room: "pair-room", Role: "host", CertFP: hostFP, PairKey: pairKey, RemainingSec: 120}
	SignControlPacket(&preg, "ldq-server", "srv-pair-quota")
	rawPreg, _ := encodeControlPacket(preg)
	if _, err := hostSock.WriteToUDP(rawPreg, srv.Addr()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)

	// Drain initial MsgRegistered on hostSock.
	_ = hostSock.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	drainBuf := make([]byte, 4096)
	_, _, _ = hostSock.ReadFromUDP(drainBuf)

	// Client sends MsgPairQuery -> creates pairRelays entry.
	pq := ControlPacket{
		Type:      MsgPairQuery,
		Role:      "client",
		Mode:      ModeRelay,
		CertFP:    cliFP,
		PairKey:   pairKey,
		Timestamp: time.Now().UnixMilli(),
		Nonce:     NewNonceHex(),
	}
	rawPQ, _ := encodeControlPacket(pq)
	if _, err := cliSock.WriteToUDP(rawPQ, srv.Addr()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	_ = hostSock.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, _, _ = hostSock.ReadFromUDP(drainBuf)

	srv.mu.Lock()
	_, hasRoute := srv.pairRelays[cliSock.LocalAddr().String()]
	srv.mu.Unlock()
	if !hasRoute {
		t.Fatalf("expected pairRelays route created on valid MsgPairQuery")
	}

	// Non-QUIC small packet must be dropped and NOT relayed.
	_, _ = cliSock.WriteToUDP([]byte("small"), srv.Addr())
	_ = hostSock.SetReadDeadline(time.Now().Add(80 * time.Millisecond))
	if n, _, rErr := hostSock.ReadFromUDP(drainBuf); rErr == nil && n > 0 {
		t.Fatalf("expected non-QUIC UDP packet to be dropped, got %d bytes", n)
	}

	// Cancel pairing (RemainingSec=0) must purge BOTH pairEntries and pairRelays.
	cancelPkt := ControlPacket{Type: MsgPairRegister, Room: "pair-room", Role: "host", CertFP: hostFP, PairKey: pairKey, RemainingSec: 0}
	SignControlPacket(&cancelPkt, "ldq-server", "srv-pair-quota")
	rawCancel, _ := encodeControlPacket(cancelPkt)
	_, _ = hostSock.WriteToUDP(rawCancel, srv.Addr())
	time.Sleep(60 * time.Millisecond)

	srv.mu.Lock()
	_, stillEntry := srv.pairEntries[pairKey]
	_, stillRoute := srv.pairRelays[cliSock.LocalAddr().String()]
	srv.mu.Unlock()
	if stillEntry || stillRoute {
		t.Fatalf("expected cancel purge to remove pairEntries (%v) and pairRelays (%v)", stillEntry, stillRoute)
	}

	// Re-open pairing & test byte quota enforcement (1 MiB).
	preg.Nonce = ""
	preg.Timestamp = 0
	SignControlPacket(&preg, "ldq-server", "srv-pair-quota")
	rawPreg, _ = encodeControlPacket(preg)
	_, _ = hostSock.WriteToUDP(rawPreg, srv.Addr())
	time.Sleep(40 * time.Millisecond)

	pq.Nonce = NewNonceHex()
	pq.Timestamp = time.Now().UnixMilli()
	rawPQ, _ = encodeControlPacket(pq)
	_, _ = cliSock.WriteToUDP(rawPQ, srv.Addr())
	time.Sleep(60 * time.Millisecond)

	srv.mu.Lock()
	pr := srv.pairRelays[cliSock.LocalAddr().String()]
	srv.mu.Unlock()
	if pr == nil {
		t.Fatalf("expected pairRelays route re-created")
	}

	// QUIC-like packet (fixed bit 0x40 set, 1200 bytes): send until > pairRelayMaxBytes (1 MiB).
	quicDummy := make([]byte, 1200)
	quicDummy[0] = 0x43
	for i := 0; i < 950; i++ {
		srv.relayPacket(quicDummy, "v4", cliSock.LocalAddr().(*net.UDPAddr))
	}
	srv.mu.Lock()
	_, afterQuota := srv.pairRelays[cliSock.LocalAddr().String()]
	srv.mu.Unlock()
	if afterQuota {
		t.Fatalf("expected pairRelays route to be evicted once >1 MiB byte quota exceeded")
	}
}

func TestServerHostStatusRedactsWithoutExpectedFPAndProtectsActiveRelayClient(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "srv-status-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	hostSock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer hostSock.Close()
	cliASock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer cliASock.Close()
	cliBSock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer cliBSock.Close()

	hostFP := strings.Repeat("E5", 32)
	cliAFP := strings.Repeat("F6", 32)
	cliBFP := strings.Repeat("07", 32)

	reg := ControlPacket{
		Type:          MsgRegister,
		Room:          "status-room",
		Role:          "host",
		CertFP:        hostFP,
		HostName:      "SecretPC",
		WallpaperHash: "wp1234",
		LocalAddrs:    []string{"192.168.1.99:50000"},
	}
	SignControlPacket(&reg, "ldq-server", "srv-status-tok")
	rawReg, _ := encodeControlPacket(reg)
	_, _ = hostSock.WriteToUDP(rawReg, srv.Addr())
	time.Sleep(50 * time.Millisecond)

	// 1) MsgHostStatusQuery WITHOUT PeerFP returns Online=true only, redacting IPs/hostname/wallpaper/FP.
	qNoFP := ControlPacket{Type: MsgHostStatusQuery, Room: "status-room", Role: "client", CertFP: cliAFP, Seq: 7}
	SignControlPacket(&qNoFP, "ldq-server", "srv-status-tok")
	rawQ, _ := encodeControlPacket(qNoFP)
	_, _ = cliASock.WriteToUDP(rawQ, srv.Addr())

	buf := make([]byte, 4096)
	_ = cliASock.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := cliASock.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("read status reply: %v", err)
	}
	rep, err := decodeControlPacket(buf[:n])
	if err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if !rep.Online || rep.HostName != "" || rep.PeerFP != "" || rep.WallpaperHash != "" || len(rep.LocalAddrs) != 0 || len(rep.Candidates) != 0 {
		t.Fatalf("expected redacted status reply without expectedFP, got %+v", rep)
	}

	// 2) Client A joins in Relay mode -> Client B without PeerFP cannot overwrite within 15s.
	joinA := ControlPacket{Type: MsgJoin, Room: "status-room", Role: "client", Mode: ModeRelay, CertFP: cliAFP}
	SignControlPacket(&joinA, "ldq-server", "srv-status-tok")
	rawJoinA, _ := encodeControlPacket(joinA)
	_, _ = cliASock.WriteToUDP(rawJoinA, srv.Addr())
	time.Sleep(50 * time.Millisecond)

	joinBlindB := ControlPacket{Type: MsgJoin, Room: "status-room", Role: "client", Mode: ModeRelay, CertFP: cliBFP}
	SignControlPacket(&joinBlindB, "ldq-server", "srv-status-tok")
	rawJoinB, _ := encodeControlPacket(joinBlindB)
	_, _ = cliBSock.WriteToUDP(rawJoinB, srv.Addr())
	time.Sleep(50 * time.Millisecond)

	srv.mu.Lock()
	curClientFP := srv.roomByNameLocked("status-room").client.certFP
	srv.mu.Unlock()
	if curClientFP != cliAFP {
		t.Fatalf("expected active relay client %s to remain protected from blind MsgJoin, got %s", cliAFP, curClientFP)
	}

	// Client B WITH matching PeerFP can legitimately take over.
	joinAuthB := ControlPacket{Type: MsgJoin, Room: "status-room", Role: "client", Mode: ModeRelay, CertFP: cliBFP, PeerFP: hostFP}
	SignControlPacket(&joinAuthB, "ldq-server", "srv-status-tok")
	rawJoinAuthB, _ := encodeControlPacket(joinAuthB)
	_, _ = cliBSock.WriteToUDP(rawJoinAuthB, srv.Addr())
	time.Sleep(50 * time.Millisecond)

	srv.mu.Lock()
	curClientFP = srv.roomByNameLocked("status-room").client.certFP
	srv.mu.Unlock()
	if curClientFP != cliBFP {
		t.Fatalf("expected authenticated MsgJoin with matching host FP to succeed, got %s", curClientFP)
	}
}

func TestServerRelayDropsNonQUICAndEnforcesRoomLimit(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr:         "127.0.0.1:0",
		Token:              "srv-limit-tok",
		MaxRooms:           2,
		MaxRelayBpsPerRoom: 2048,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	fp := strings.Repeat("11", 32)
	for idx, r := range []string{"r1", "r2", "r3"} {
		pkt := ControlPacket{Type: MsgRegister, Room: r, Role: "host", CertFP: fp}
		SignControlPacket(&pkt, "ldq-server", "srv-limit-tok")
		raw, _ := encodeControlPacket(pkt)
		srv.handleControl(pkt, raw, "v4", &net.UDPAddr{IP: net.ParseIP("198.51.100.1"), Port: 10000 + idx})
	}
	srv.mu.Lock()
	roomCount := len(srv.rooms)
	rm := srv.roomByNameLocked("r1")
	srv.mu.Unlock()
	if roomCount != 2 {
		t.Fatalf("expected MaxRooms=2 cap enforced, got %d rooms", roomCount)
	}
	if !rm.allowRelayBytes(2048, time.Now(), 2048) {
		t.Fatalf("expected first 2048B burst within token bucket")
	}
	if rm.allowRelayBytes(512, time.Now(), 2048) {
		t.Fatalf("expected immediate excess bytes over MaxRelayBpsPerRoom to be rate-limited")
	}
}

func TestP2POnlyServerSignalingWorksAndRelayRejected(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr:   "127.0.0.1:0",
		Token:        "srv-p2p-only",
		DisableRelay: true,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	// Echo TCP service representing the host's local desktop/stream target.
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
				_, _ = io.Copy(nc, nc)
			}(c)
		}
	}()

	hostStateDir := t.TempDir()
	host, err := StartHost(HostConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "p2p-only-room",
		Token:       "room-secret-p2p",
		ServerToken: "srv-p2p-only",
		TargetAddr:  echoLn.Addr().String(),
		BindIP:      "127.0.0.1",
		StateDir:    hostStateDir,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// Wait until host has completed initial registration with the P2P-only signaling server
	// (host captures initial wallpaper before its first register packet).
	regDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(regDeadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked("p2p-only-room")
		registered := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if registered {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 1. Non-relay features work cleanly: HostStatus probe returns Online=true AND RelayDisabled=true.
	cliDir := t.TempDir()
	probeRes := ProbeRemoteHosts(ctx, []HostProbeTarget{{
		ProfileID:   "p-only",
		ServerAddr:  srv.Addr().String(),
		Room:        "p2p-only-room",
		Token:       "room-secret-p2p",
		ServerToken: "srv-p2p-only",
		IdentityDir: cliDir,
		BindIP:      "127.0.0.1",
	}})
	if len(probeRes) != 1 || !probeRes[0].Online || !probeRes[0].RelayDisabled {
		t.Fatalf("expected ProbeRemoteHosts online=true & relayDisabled=true, got %+v", probeRes)
	}

	// 2. PairQuery still responds with MsgPairPeerInfo carrying RelayDisabled=true (pairing signaling works).
	pairSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer pairSock.Close()
	pairKey := PairLookupKey("P2PON-LY123")
	regPkt := ControlPacket{
		Type:         MsgPairRegister,
		Room:         "p2p-only-room",
		Role:         "host",
		CertFP:       strings.Repeat("22", 32),
		PairKey:      pairKey,
		HostName:     "P2P-ONLY-HOST",
		RemainingSec: 120,
		Mode:         ModeP2P,
	}
	SignControlPacket(&regPkt, "ldq-server", "srv-p2p-only")
	rawReg, _ := encodeControlPacket(regPkt)
	srv.handleControl(regPkt, rawReg, "v4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 39100})

	qPkt := ControlPacket{
		Type:      MsgPairQuery,
		Role:      "client",
		CertFP:    strings.Repeat("33", 32),
		PairKey:   pairKey,
		Mode:      ModeP2P,
		Timestamp: time.Now().UnixMilli(),
		Nonce:     NewNonceHex(),
	}
	rawQ, _ := encodeControlPacket(qPkt)
	_, _ = pairSock.WriteToUDP(rawQ, srv.Addr())
	_ = pairSock.SetReadDeadline(time.Now().Add(2 * time.Second))
	var gotPairInfo bool
	buf := make([]byte, 4096)
	for !gotPairInfo {
		n, _, rErr := pairSock.ReadFromUDP(buf)
		if rErr != nil {
			t.Fatalf("read MsgPairPeerInfo: %v", rErr)
		}
		if dp, dErr := decodeControlPacket(buf[:n]); dErr == nil && dp.Type == MsgPairPeerInfo {
			if !dp.RelayDisabled {
				t.Fatalf("expected MsgPairPeerInfo.RelayDisabled=true on P2P-only server")
			}
			gotPairInfo = true
		}
	}

	// 3. Explicit ModeRelay connect must immediately fail with ErrRelayDisabledByServer.
	relayCtx, relayCancel := context.WithTimeout(ctx, 4*time.Second)
	defer relayCancel()
	if _, rErr := StartClient(relayCtx, ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "p2p-only-room",
		Token:       "room-secret-p2p",
		ServerToken: "srv-p2p-only",
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: cliDir,
	}); rErr == nil || !strings.Contains(rErr.Error(), ErrRelayDisabledByServer) {
		t.Fatalf("expected ModeRelay error containing %q, got %v", ErrRelayDisabledByServer, rErr)
	}

	// Verify server dropped relay state/forwarding: even after a direct MsgJoin(ModeRelay) and spoofed QUIC bytes,
	// rm.relayActive remains false and relayPacket forwards nothing.
	joinRelay := ControlPacket{
		Type:   MsgJoin,
		Room:   "p2p-only-room",
		Role:   "client",
		Mode:   ModeRelay,
		CertFP: strings.Repeat("44", 32),
	}
	SignControlPacket(&joinRelay, "ldq-server", "srv-p2p-only")
	rawJoin, _ := encodeControlPacket(joinRelay)
	fakeCliAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 49152}
	srv.handleControl(joinRelay, rawJoin, "v4", fakeCliAddr)

	quicDummy := make([]byte, 64)
	quicDummy[0] = 0x40
	srv.relayPacket(quicDummy, "v4", fakeCliAddr)
	srv.mu.Lock()
	rm := srv.roomByNameLocked("p2p-only-room")
	relayActive := rm != nil && rm.relayActive
	srv.mu.Unlock()
	if relayActive {
		t.Fatalf("expected rm.relayActive=false when server has DisableRelay=true")
	}

	// 4. Normal ModeP2P connect over the P2P-only server works end-to-end and propagates RelayDisabled=true.
	p2pCtx, p2pCancel := context.WithTimeout(ctx, 6*time.Second)
	defer p2pCancel()
	sess, err := StartClient(p2pCtx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "p2p-only-room",
		Token:              "room-secret-p2p",
		ServerToken:        "srv-p2p-only",
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDir,
	})
	if err != nil {
		t.Fatalf("StartClient(ModeP2P): %v", err)
	}
	defer sess.Close()

	st := sess.Status()
	if !st.Connected || !st.RelayDisabled {
		t.Fatalf("expected connected P2P session with RelayDisabled=true, got %+v", st)
	}
	if swErr := sess.ValidateRouteSwitch(RouteRelayV4, srv.Addr().String()); swErr == nil || !strings.Contains(swErr.Error(), ErrRelayDisabledByServer) {
		t.Fatalf("expected ValidateRouteSwitch to reject with %q, got %v", ErrRelayDisabledByServer, swErr)
	}
	// Verify TCP proxy works cleanly over P2P.
	tc, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(sess.LocalPort()), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	_, _ = tc.Write([]byte("p2p-only-ok"))
	rb := make([]byte, 11)
	if _, err := io.ReadFull(tc, rb); err != nil || string(rb) != "p2p-only-ok" {
		t.Fatalf("echo over P2P failed: %q err=%v", string(rb), err)
	}
	_ = tc.Close()

	// 5. Auto-failover in a mixed multi-relay session must skip P2P-only relay and pick full relay.
	now := time.Now()
	mixedSess := &ClientSession{
		cfg:               ClientConfig{Mode: ModeP2P, AllowRelayFallback: true},
		activeMode:        ModeP2P,
		activeRoute:       RouteP2PV4,
		startedAt:         now.Add(-30 * time.Second),
		relayDisabledSrvs: map[string]bool{srv.Addr().String(): true},
		relayEnabledSrvs:  map[string]bool{"198.51.100.20:34880": true},
		probeRoutes: map[string]*routeMonitorState{
			RouteRelayV4 + "|" + srv.Addr().String(): {
				cand:          CandidateEndpoint{Kind: RouteRelayV4, Addr: srv.Addr().String()},
				rttMs:         5,
				score:         computeRouteScore(5, 0, 0, RouteRelayV4),
				reachable:     false,
				relayDisabled: true,
				lastSeenAt:    now,
			},
			RouteRelayV4 + "|198.51.100.20:34880": {
				cand:       CandidateEndpoint{Kind: RouteRelayV4, Addr: "198.51.100.20:34880"},
				rttMs:      45,
				score:      computeRouteScore(45, 1, 0, RouteRelayV4),
				reachable:  true,
				lastSeenAt: now,
			},
		},
	}
	for i := 0; i < 6; i++ {
		mixedSess.evaluateRouteSwitchLocked(now, 110, 35.0)
	}
	if !mixedSess.suggestSwitch || mixedSess.recAddr != "198.51.100.20:34880" {
		t.Fatalf("expected failover to skip P2P-only node and select full relay, got suggest=%v addr=%q",
			mixedSess.suggestSwitch, mixedSess.recAddr)
	}
	if err := mixedSess.ValidateRouteSwitch(RouteRelayV4, srv.Addr().String()); err == nil || !strings.Contains(err.Error(), ErrRelayDisabledByServer) {
		t.Fatalf("expected P2P-only relay switch error in mixed session, got %v", err)
	}
	if err := mixedSess.ValidateRouteSwitch(RouteRelayV4, "198.51.100.20:34880"); err != nil {
		t.Fatalf("expected full relay switch allowed in mixed session, got %v", err)
	}
}

func TestServerConfigurableReplayAndRoomLimits(t *testing.T) {
	rgDef := NewReplayGuardWithLimits(0, 0)
	if me, mps := rgDef.Limits(); me != 65536 || mps != 2048 {
		t.Fatalf("expected fallback defaults (65536, 2048), got (%d, %d)", me, mps)
	}

	rg := NewReplayGuardWithLimits(3, 2)
	nowMs := time.Now().UnixMilli()
	if err := rg.CheckAndRecordAt("s1", nowMs, "nonce-a-0000000001", nowMs); err != nil {
		t.Fatalf("s1 #1 failed: %v", err)
	}
	if err := rg.CheckAndRecordAt("s1", nowMs, "nonce-a-0000000002", nowMs); err != nil {
		t.Fatalf("s1 #2 failed: %v", err)
	}
	if err := rg.CheckAndRecordAt("s1", nowMs, "nonce-a-0000000003", nowMs); err == nil || !strings.Contains(err.Error(), "scope quota exceeded") {
		t.Fatalf("expected s1 #3 scope quota exceeded, got %v", err)
	}
	if err := rg.CheckAndRecordAt("s2", nowMs, "nonce-b-0000000001", nowMs); err != nil {
		t.Fatalf("s2 #1 failed: %v", err)
	}
	if err := rg.CheckAndRecordAt("s2", nowMs, "nonce-b-0000000002", nowMs); err == nil || !strings.Contains(err.Error(), "replay cache full") {
		t.Fatalf("expected global cap=3 error 'replay cache full', got %v", err)
	}

	srv, err := StartServer(ServerConfig{
		ListenAddr:        "127.0.0.1:0",
		Token:             "custom-limit-tok",
		MaxRooms:          3,
		MaxReplayEntries:  5,
		MaxReplayPerScope: 3,
		UDPBufferKB:       1024,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	if me, mps := srv.replay.Limits(); me != 5 || mps != 3 {
		t.Fatalf("expected server replay limits (5, 3), got (%d, %d)", me, mps)
	}
	fp := strings.Repeat("77", 32)
	for i := 0; i < 4; i++ {
		roomName := "cap-room-" + itoa(i)
		pkt := ControlPacket{Type: MsgRegister, Room: roomName, Role: "host", CertFP: fp}
		SignControlPacket(&pkt, "ldq-server", "custom-limit-tok")
		raw, _ := encodeControlPacket(pkt)
		srv.handleControl(pkt, raw, "v4", &net.UDPAddr{IP: net.ParseIP("198.51.100." + itoa(10+i)), Port: 20000 + i})
	}
	srv.mu.Lock()
	roomCount := len(srv.rooms)
	srv.mu.Unlock()
	if roomCount != 3 {
		t.Fatalf("expected configurable MaxRooms=3 enforced, got %d rooms", roomCount)
	}
}

func TestServerSameRoomDifferentFingerprintsIsolatedAndBlindFallback(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "srv-collision-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	hostASock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer hostASock.Close()
	hostBSock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer hostBSock.Close()
	hostCSock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer hostCSock.Close()
	cli1Sock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer cli1Sock.Close()
	cli2Sock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer cli2Sock.Close()
	cliBlindSock, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer cliBlindSock.Close()

	fpA := strings.Repeat("AA", 32)
	fpB := strings.Repeat("BB", 32)
	fpC := strings.Repeat("CC", 32)
	cli1FP := strings.Repeat("11", 32)
	cli2FP := strings.Repeat("22", 32)
	blindFP := strings.Repeat("33", 32)

	sendCtrl := func(sock *net.UDPConn, pkt ControlPacket) {
		SignControlPacket(&pkt, "ldq-server", "srv-collision-tok")
		raw, _ := encodeControlPacket(pkt)
		if _, wErr := sock.WriteToUDP(raw, srv.Addr()); wErr != nil {
			t.Fatalf("WriteToUDP: %v", wErr)
		}
	}
	readReply := func(sock *net.UDPConn) ControlPacket {
		buf := make([]byte, 4096)
		_ = sock.SetReadDeadline(time.Now().Add(time.Second))
		n, _, rErr := sock.ReadFromUDP(buf)
		if rErr != nil {
			t.Fatalf("ReadFromUDP: %v", rErr)
		}
		rep, dErr := decodeControlPacket(buf[:n])
		if dErr != nil {
			t.Fatalf("decodeControlPacket: %v", dErr)
		}
		return rep
	}

	// 1. Two hosts register the SAME room "shared-room" with distinct certificate fingerprints.
	sendCtrl(hostASock, ControlPacket{
		Type:       MsgRegister,
		Room:       "shared-room",
		Role:       "host",
		CertFP:     fpA,
		HostName:   "Host-A",
		LocalAddrs: []string{"192.168.10.11:5000"},
	})
	if ack := readReply(hostASock); ack.Type != MsgRegistered {
		t.Fatalf("expected Host-A MsgRegistered, got %s", ack.Type)
	}
	sendCtrl(hostBSock, ControlPacket{
		Type:       MsgRegister,
		Room:       "shared-room",
		Role:       "host",
		CertFP:     fpB,
		HostName:   "Host-B",
		LocalAddrs: []string{"192.168.10.22:5000"},
	})
	if ack := readReply(hostBSock); ack.Type != MsgRegistered {
		t.Fatalf("expected Host-B MsgRegistered, got %s", ack.Type)
	}

	srv.mu.Lock()
	rmA := srv.rooms[roomIndexKey{room: "shared-room", hostFP: fpA}]
	rmB := srv.rooms[roomIndexKey{room: "shared-room", hostFP: fpB}]
	srv.mu.Unlock()
	if rmA == nil || rmB == nil || rmA == rmB {
		t.Fatalf("expected distinct serverRoom entries for colliding room names: rmA=%v rmB=%v", rmA, rmB)
	}

	// 2. Pinned probes resolve independently without cross-contamination.
	sendCtrl(cli1Sock, ControlPacket{Type: MsgHostStatusQuery, Room: "shared-room", Role: "client", CertFP: cli1FP, PeerFP: fpA, Seq: 1})
	repA := readReply(cli1Sock)
	if !repA.Online || repA.HostName != "Host-A" || repA.PeerFP != fpA {
		t.Fatalf("unexpected Host-A status reply: %+v", repA)
	}
	sendCtrl(cli2Sock, ControlPacket{Type: MsgHostStatusQuery, Room: "shared-room", Role: "client", CertFP: cli2FP, PeerFP: fpB, Seq: 2})
	repB := readReply(cli2Sock)
	if !repB.Online || repB.HostName != "Host-B" || repB.PeerFP != fpB {
		t.Fatalf("unexpected Host-B status reply: %+v", repB)
	}

	// 3. Blind probe & blind join without PeerFP during ambiguity must fail safely.
	sendCtrl(cliBlindSock, ControlPacket{Type: MsgHostStatusQuery, Room: "shared-room", Role: "client", CertFP: blindFP, Seq: 3})
	repAmb := readReply(cliBlindSock)
	if repAmb.Online || repAmb.HostName != "" {
		t.Fatalf("expected ambiguous blind query to return Online=false, got %+v", repAmb)
	}
	sendCtrl(cliBlindSock, ControlPacket{Type: MsgJoin, Room: "shared-room", Role: "client", Mode: ModeRelay, CertFP: blindFP})
	time.Sleep(40 * time.Millisecond)
	srv.mu.Lock()
	ambBlindA := rmA.clients != nil && rmA.clients[blindFP] != nil
	ambBlindB := rmB.clients != nil && rmB.clients[blindFP] != nil
	srv.mu.Unlock()
	if ambBlindA || ambBlindB {
		t.Fatalf("expected ambiguous blind MsgJoin not to attach to either colliding host")
	}

	// 4. Pinned MsgJoin & bidirectional relay QUIC traffic route cleanly without bleed.
	sendCtrl(cli1Sock, ControlPacket{Type: MsgJoin, Room: "shared-room", Role: "client", Mode: ModeRelay, CertFP: cli1FP, PeerFP: fpA})
	_ = readReply(cli1Sock) // MsgRegistered
	_ = readReply(cli1Sock) // MsgPeerInfo
	_ = readReply(hostASock) // MsgPeerInfo for Host-A

	sendCtrl(cli2Sock, ControlPacket{Type: MsgJoin, Room: "shared-room", Role: "client", Mode: ModeRelay, CertFP: cli2FP, PeerFP: fpB})
	_ = readReply(cli2Sock)
	_ = readReply(cli2Sock)
	_ = readReply(hostBSock)

	pktA := make([]byte, 120)
	pktA[0] = 0x43
	copy(pktA[1:], []byte("TO-HOST-A"))
	pktB := make([]byte, 120)
	pktB[0] = 0x43
	copy(pktB[1:], []byte("TO-HOST-B"))
	_, _ = cli1Sock.WriteToUDP(pktA, srv.Addr())
	_, _ = cli2Sock.WriteToUDP(pktB, srv.Addr())

	buf := make([]byte, 2048)
	_ = hostASock.SetReadDeadline(time.Now().Add(time.Second))
	nA, _, errA := hostASock.ReadFromUDP(buf)
	if errA != nil || !strings.Contains(string(buf[:nA]), "TO-HOST-A") {
		t.Fatalf("expected Host-A to receive TO-HOST-A, err=%v data=%q", errA, string(buf[:max(0, nA)]))
	}
	_ = hostBSock.SetReadDeadline(time.Now().Add(time.Second))
	nB, _, errB := hostBSock.ReadFromUDP(buf)
	if errB != nil || !strings.Contains(string(buf[:nB]), "TO-HOST-B") {
		t.Fatalf("expected Host-B to receive TO-HOST-B, err=%v data=%q", errB, string(buf[:max(0, nB)]))
	}

	replyA := make([]byte, 120)
	replyA[0] = 0x43
	copy(replyA[1:], []byte("FROM-HOST-A"))
	_, _ = hostASock.WriteToUDP(replyA, srv.Addr())
	_ = cli1Sock.SetReadDeadline(time.Now().Add(time.Second))
	nrA, _, errRA := cli1Sock.ReadFromUDP(buf)
	if errRA != nil || !strings.Contains(string(buf[:nrA]), "FROM-HOST-A") {
		t.Fatalf("expected Client-1 to receive FROM-HOST-A, err=%v data=%q", errRA, string(buf[:max(0, nrA)]))
	}

	// 5. Blind join without PeerFP on a single-host room remains backward compatible.
	sendCtrl(hostCSock, ControlPacket{Type: MsgRegister, Room: "legacy-single", Role: "host", CertFP: fpC, HostName: "Host-C"})
	_ = readReply(hostCSock)
	sendCtrl(cliBlindSock, ControlPacket{Type: MsgHostStatusQuery, Room: "legacy-single", Role: "client", CertFP: blindFP, Seq: 4})
	repSingle := readReply(cliBlindSock)
	if !repSingle.Online {
		t.Fatalf("expected blind query on single-host room to remain compatible (Online=true)")
	}
	sendCtrl(cliBlindSock, ControlPacket{Type: MsgJoin, Room: "legacy-single", Role: "client", Mode: ModeRelay, CertFP: blindFP})
	if regAck := readReply(cliBlindSock); regAck.Type != MsgRegistered || regAck.PeerFP != fpC {
		t.Fatalf("expected blind join on single-host room to match Host-C, got %+v", regAck)
	}
}

func TestP2POnlyAndDualStackSiblingPropagationInCandidateStats(t *testing.T) {
	origLookup := dnsLookupDualStackFn
	defer func() { dnsLookupDualStackFn = origLookup }()
	dnsLookupDualStackFn = func(_ context.Context, host string) ([]net.IP, error) {
		switch host {
		case "p2p1.example.com":
			return []net.IP{net.ParseIP("198.51.100.11"), net.ParseIP("2001:db8:1::11")}, nil
		case "sig-no-flag.example.com":
			return []net.IP{net.ParseIP("198.51.100.22"), net.ParseIP("2001:db8:1::22")}, nil
		case "relay.example.com":
			return []net.IP{net.ParseIP("203.0.113.33"), net.ParseIP("2001:db8:2::33")}, nil
		default:
			return nil, fmt.Errorf("unexpected host %q", host)
		}
	}

	entries := []RelayServerEntry{
		{Name: "P2PNode-1", Addr: "p2p1.example.com:34880", P2POnly: true},
		{Name: "DualSig-NoFlag", Addr: "sig-no-flag.example.com:34880", P2POnly: false},
		{Name: "FullRelay", Addr: "relay.example.com:34880", P2POnly: false},
	}
	res, err := resolveRelayServerEndpointsWithMeta(context.Background(), entries, 34880)
	if err != nil {
		t.Fatalf("resolveRelayServerEndpointsWithMeta: %v", err)
	}
	if !res.p2pOnlyByAddr["198.51.100.11:34880"] || !res.p2pOnlyByAddr["[2001:db8:1::11]:34880"] {
		t.Fatalf("expected both v4 and v6 endpoints of P2POnly entry to be marked p2pOnlyByAddr, got %+v", res.p2pOnlyByAddr)
	}
	if res.p2pOnlyByAddr["203.0.113.33:34880"] || res.p2pOnlyByAddr["198.51.100.22:34880"] {
		t.Fatalf("non-P2POnly entries unexpectedly marked p2pOnly: %+v", res.p2pOnlyByAddr)
	}
	if !isAddrInSlice("[2001:db8:1::22]:34880", res.siblingAddrs["198.51.100.22:34880"]) {
		t.Fatalf("expected v6 sibling recorded for DualSig-NoFlag v4, got %+v", res.siblingAddrs)
	}

	// Build session with static P2POnly + unflagged dual-stack signaling server + FullRelay.
	sess := &ClientSession{
		cfg:               ClientConfig{Mode: ModeP2P, AllowRelayFallback: true},
		activeMode:        ModeP2P,
		activeRoute:       RouteP2PV4,
		srvAddrs4:         res.v4,
		srvAddrs6:         res.v6,
		relayNames:        res.namesByAddr,
		relayOrder:        res.addrOrder,
		p2pOnlySrvs:       res.p2pOnlyByAddr,
		relaySiblings:     res.siblingAddrs,
		relayDisabledSrvs: make(map[string]bool),
		relayEnabledSrvs:  make(map[string]bool),
		probeRoutes: map[string]*routeMonitorState{
			RouteRelayV4 + "|198.51.100.11:34880": {
				cand: CandidateEndpoint{Kind: RouteRelayV4, Addr: "198.51.100.11:34880"},
			},
			RouteRelayV6 + "|[2001:db8:1::11]:34880": {
				cand: CandidateEndpoint{Kind: RouteRelayV6, Addr: "[2001:db8:1::11]:34880"},
			},
			RouteRelayV4 + "|198.51.100.22:34880": {
				cand: CandidateEndpoint{Kind: RouteRelayV4, Addr: "198.51.100.22:34880"},
			},
			RouteRelayV6 + "|[2001:db8:1::22]:34880": {
				cand: CandidateEndpoint{Kind: RouteRelayV6, Addr: "[2001:db8:1::22]:34880"},
			},
			RouteRelayV4 + "|203.0.113.33:34880": {
				cand:      CandidateEndpoint{Kind: RouteRelayV4, Addr: "203.0.113.33:34880"},
				rttMs:     35,
				reachable: true,
			},
		},
	}

	// Mixed session with FullRelay should not treat all relays as disabled just because P2PNode-1 is P2POnly.
	if err := sess.ValidateRouteSwitch(RouteRelayV4, ""); err != nil {
		t.Fatalf("expected mixed session relay switch without target addr allowed before disable, got %v", err)
	}
	if err := sess.ValidateRouteSwitch(RouteRelayV6, "[2001:db8:1::11]:34880"); err == nil || !strings.Contains(err.Error(), ErrRelayDisabledByServer) {
		t.Fatalf("expected static P2POnly v6 endpoint rejected by ValidateRouteSwitch even without UDP reply, got %v", err)
	}

	// Simulate DualSig-NoFlag answering RelayDisabled=true ONLY on v4 (v6 never responds), and FullRelay answering RelayDisabled=false on v4.
	sess.recordServerRelayCapability(&net.UDPAddr{IP: net.ParseIP("198.51.100.22"), Port: 34880}, true)
	sess.recordServerRelayCapability(&net.UDPAddr{IP: net.ParseIP("203.0.113.33"), Port: 34880}, false)

	st := sess.Status()
	if st.RelayDisabled {
		t.Fatalf("expected overall RelayDisabled=false when FullRelay responded RelayDisabled=false")
	}
	byAddr := make(map[string]RouteQualityMetric, len(st.CandidateStats))
	for _, c := range st.CandidateStats {
		byAddr[c.Addr] = c
	}
	for _, mustDisabled := range []string{
		"198.51.100.11:34880",
		"[2001:db8:1::11]:34880",
		"198.51.100.22:34880",
		"[2001:db8:1::22]:34880",
	} {
		got, ok := byAddr[mustDisabled]
		if !ok {
			t.Fatalf("expected candidate %s in CandidateStats for inspection, got %+v", mustDisabled, st.CandidateStats)
		}
		if !got.RelayDisabled || got.Reachable {
			t.Fatalf("expected %s to report RelayDisabled=true and Reachable=false, got %+v", mustDisabled, got)
		}
	}
	if got := byAddr["203.0.113.33:34880"]; got.RelayDisabled || !got.Reachable {
		t.Fatalf("expected FullRelay to stay RelayDisabled=false Reachable=true, got %+v", got)
	}

	// Pure-P2POnly config: even with zero UDP responses, Status().RelayDisabled and ValidateRouteSwitch reject relay.
	p2pOnlyOnly := &ClientSession{
		cfg:               ClientConfig{Mode: ModeP2P, AllowRelayFallback: true},
		srvAddrs4:         []*net.UDPAddr{{IP: net.ParseIP("198.51.100.11"), Port: 34880}},
		srvAddrs6:         []*net.UDPAddr{{IP: net.ParseIP("2001:db8:1::11"), Port: 34880}},
		p2pOnlySrvs:       map[string]bool{"198.51.100.11:34880": true, "[2001:db8:1::11]:34880": true},
		relayDisabledSrvs: make(map[string]bool),
		relayEnabledSrvs:  make(map[string]bool),
	}
	if !p2pOnlyOnly.Status().RelayDisabled {
		t.Fatalf("expected Status().RelayDisabled=true when all configured relays are static P2POnly")
	}
	if err := p2pOnlyOnly.ValidateRouteSwitch(RouteRelayV4, ""); err == nil || !strings.Contains(err.Error(), ErrRelayDisabledByServer) {
		t.Fatalf("expected ValidateRouteSwitch to reject pure-P2POnly session, got %v", err)
	}
}
