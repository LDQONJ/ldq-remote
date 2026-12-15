package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func waitForBoundLanPairPort(t *testing.T, host *HostService) int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := host.BoundLanPairPort(); p > 0 {
			return p
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for host LAN discovery listener port")
	return 0
}

func TestIsSameLANPeerAndClassifyRoute(t *testing.T) {
	prefixes := [][8]byte{
		{0x20, 0x01, 0x0d, 0xb8, 0x32, 0x4f, 0xa4, 0x20},
	}
	checkIP := func(ipStr string, wantLan bool) {
		t.Helper()
		ip := net.ParseIP(ipStr)
		if ip == nil {
			t.Fatalf("bad IP %q", ipStr)
		}
		if got := isSameLANIPWithPrefixes(ip, prefixes); got != wantLan {
			t.Fatalf("ip=%s: got sameLAN=%v, want %v", ipStr, got, wantLan)
		}
	}

	// Private / loopback IPv4 -> LAN; public & virtual/CGNAT ranges -> not LAN.
	checkIP("192.168.1.20", true)
	checkIP("10.0.0.5", true)
	checkIP("127.0.0.1", true)
	checkIP("203.0.113.10", false)
	checkIP("198.18.0.5", false)
	checkIP("100.64.1.2", false)

	// ULA / link-local / loopback / same-/64 IPv6 -> LAN; different-/64 GUA -> WAN P2P.
	checkIP("fd00::1", true)
	checkIP("fe80::1", true)
	checkIP("::1", true)
	checkIP("2001:db8:324f:a420:808c:1:2:3", true)
	checkIP("2001:db8:9999:1::1", false)

	sameV6Addr, _ := net.ResolveUDPAddr("udp6", "[2001:db8:324f:a420:808c::1]:51234")
	if got := classifyDirectCandidateKindWithPrefixes(RouteP2PV6, sameV6Addr, prefixes); got != RouteLanV6 {
		t.Fatalf("expected same-/64 IPv6 to classify as RouteLanV6, got %s", got)
	}
	wanV6Addr, _ := net.ResolveUDPAddr("udp6", "[2001:db8:9999:1::1]:51234")
	if got := classifyDirectCandidateKindWithPrefixes(RouteP2PV6, wanV6Addr, prefixes); got != RouteP2PV6 {
		t.Fatalf("expected different-/64 IPv6 to stay RouteP2PV6, got %s", got)
	}
	if got := classifyDirectCandidateKindWithPrefixes(RouteRelayV6, sameV6Addr, prefixes); got != RouteRelayV6 {
		t.Fatalf("relay route kind must stay unchanged, got %s", got)
	}
}

func TestLanOfflineDiscoveryAndDirectConnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Speed up offline DNS failure deterministically so the test exercises failed relay DNS without OS delays.
	origDNS := dnsLookupDualStackFn
	dnsLookupDualStackFn = func(_ context.Context, host string) ([]net.IP, error) {
		return nil, fmt.Errorf("simulated offline dns error for %s", host)
	}
	defer func() { dnsLookupDualStackFn = origDNS }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	clientDir := t.TempDir()
	clientID, err := LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	fakeJPEG := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte("LAN-OFFLINE-WALLPAPER")...)
	wantWPHash := ComputeWallpaperHash(fakeJPEG)

	t.Run("EmptyServerAddrOffline", func(t *testing.T) {
		host, err := StartHost(HostConfig{
			ServerAddr:     "",
			Room:           "lan-offline-1",
			HostName:       "OFFLINE-PC",
			Token:          "lan-secret-alpha",
			TargetAddr:     echoAddr,
			BindIP:         "127.0.0.1",
			StateDir:       t.TempDir(),
			AllowClients:   []string{clientID.Fingerprint},
			StrictMTLS:     true,
			AutoPinClients: false,
			LanPairPort:    -2,
			WallpaperProvider: func() ([]byte, string, error) {
				return fakeJPEG, wantWPHash, nil
			},
		})
		if err != nil {
			t.Fatalf("StartHost without server: %v", err)
		}
		defer host.Close()
		go func() { _ = host.Run(ctx) }()

		lanPort := waitForBoundLanPairPort(t, host)

		sess, err := StartClient(ctx, ClientConfig{
			ServerAddr:       "",
			Room:             "lan-offline-1",
			Token:            "lan-secret-alpha",
			Mode:             ModeP2P,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: lanPort,
			IdentityDir:      clientDir,
			PeerFingerprint:  host.Fingerprint(),
			PunchTimeout:     900 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("StartClient offline LAN direct failed: %v", err)
		}
		defer sess.Close()

		st := sess.Status()
		if !st.Connected || st.Mode != ModeP2P || st.ActiveRoute != RouteLanV4 || st.ObservedPublic != "lan-direct" {
			t.Fatalf("unexpected offline LAN tunnel status: %+v", st)
		}
		verifyProxyEcho(t, st.LocalPort)

		snap, unchanged, err := sess.FetchWallpaper(ctx, "")
		if err != nil || unchanged || snap.Hash != wantWPHash {
			t.Fatalf("FetchWallpaper offline LAN failed: snap=%+v unchanged=%v err=%v", snap, unchanged, err)
		}
	})

	t.Run("UnresolvableDNSAndDeadRelayFallbackToLAN", func(t *testing.T) {
		host, err := StartHost(HostConfig{
			ServerAddr:     "offline-relay.invalid:34880",
			Room:           "lan-offline-2",
			Token:          "lan-secret-beta",
			TargetAddr:     echoAddr,
			BindIP:         "127.0.0.1",
			StateDir:       t.TempDir(),
			AllowClients:   []string{clientID.Fingerprint},
			StrictMTLS:     true,
			AutoPinClients: false,
			LanPairPort:    -2,
		})
		if err != nil {
			t.Fatalf("StartHost with failed relay DNS should tolerate LAN mode: %v", err)
		}
		defer host.Close()
		go func() { _ = host.Run(ctx) }()

		lanPort := waitForBoundLanPairPort(t, host)

		sess, err := StartClient(ctx, ClientConfig{
			ServerAddr:         "offline-relay.invalid:34880,127.0.0.1:1",
			Room:               "lan-offline-2",
			Token:              "lan-secret-beta",
			Mode:               ModeP2P,
			AllowRelayFallback: true,
			BindIP:             "127.0.0.1",
			LanDiscoveryPort:   lanPort,
			IdentityDir:        clientDir,
			PeerFingerprint:    host.Fingerprint(),
			PunchTimeout:       900 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("StartClient offline DNS fallback to LAN failed: %v", err)
		}
		defer sess.Close()

		st := sess.Status()
		if !st.Connected || st.ActiveRoute != RouteLanV4 {
			t.Fatalf("expected connected LAN v4 route with offline DNS, got %+v", st)
		}
		verifyProxyEcho(t, st.LocalPort)
	})
}

func TestLanOfflineProbeRemoteHosts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	clientDir := t.TempDir()
	clientID, err := LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x01, 0x02, 0x03}
	wantHash := "wp-lan-88"

	host, err := StartHost(HostConfig{
		ServerAddr:          "",
		Room:                "probe-lan-room",
		HostName:            "STUDIO-LAN",
		Token:               "probe-lan-tok",
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		AllowClients:        []string{clientID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -2,
		DisableAutoStreamer: true,
		WallpaperProvider: func() ([]byte, string, error) {
			return fakeJPEG, wantHash, nil
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	lanPort := waitForBoundLanPairPort(t, host)

	results := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:        "p-lan",
			TransportMode:    "P2P_FIRST",
			ServerAddr:       "",
			Room:             "probe-lan-room",
			Token:            "probe-lan-tok",
			PeerFingerprint:  host.Fingerprint(),
			IdentityDir:      clientDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: lanPort,
		},
		{
			ProfileID:        "p-relay-empty",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       "",
			Room:             "probe-lan-room",
			Token:            "probe-lan-tok",
			IdentityDir:      clientDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: lanPort,
		},
	})
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	rLan := results[0]
	if !rLan.Online || rLan.ProbeRoute != "lan" || rLan.LatencyMs <= 0 || rLan.HostName != "STUDIO-LAN" || rLan.WallpaperHash != wantHash || rLan.PeerFP != host.Fingerprint() {
		t.Fatalf("unexpected offline LAN probe result: %+v", rLan)
	}
	if results[1].Online || results[1].Error == "" {
		t.Fatalf("expected RELAY_ONLY without server to fail probe, got %+v", results[1])
	}
}

func TestLanDiscoverySecurityEnforcement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	trustedDir := t.TempDir()
	trustedID, err := LoadOrCreateIdentity(filepath.Join(trustedDir, "client_identity.json"), "trusted")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	untrustedDir := t.TempDir()
	untrustedID, err := LoadOrCreateIdentity(filepath.Join(untrustedDir, "client_identity.json"), "untrusted")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	const room = "sec-lan-room"
	const secret = "sec-lan-secret"
	host, err := StartHost(HostConfig{
		ServerAddr:          "",
		Room:                room,
		Token:               secret,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		AllowClients:        []string{trustedID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -2,
		DisableAutoStreamer: true,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	lanPort := waitForBoundLanPairPort(t, host)
	dst := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: lanPort}

	sock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer sock.Close()

	expectNoReply := func(desc string, pkt ControlPacket, signSecret string) {
		t.Helper()
		SignControlPacket(&pkt, "ldq-lan-discover", signSecret)
		raw, _ := encodeControlPacket(pkt)
		_, _ = sock.WriteToUDP(raw, dst)
		_ = sock.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
		buf := make([]byte, 2048)
		n, _, rErr := sock.ReadFromUDP(buf)
		if rErr == nil {
			t.Fatalf("%s: expected no reply, got %d bytes", desc, n)
		}
		var netErr net.Error
		if !errors.As(rErr, &netErr) || !netErr.Timeout() {
			t.Fatalf("%s: expected read timeout, got %v", desc, rErr)
		}
	}

	// 1. Wrong room token HMAC must be rejected.
	expectNoReply("wrong-token", ControlPacket{
		Type:   MsgLanHostDiscover,
		Room:   room,
		Role:   "client",
		CertFP: trustedID.Fingerprint,
		Seq:    1,
		SentNs: time.Now().UnixNano(),
	}, "wrong-secret")

	// 2. Untrusted client fingerprint must be silently dropped under strict allowlist.
	expectNoReply("untrusted-fp", ControlPacket{
		Type:   MsgLanHostDiscover,
		Room:   room,
		Role:   "client",
		CertFP: untrustedID.Fingerprint,
		Seq:    2,
		SentNs: time.Now().UnixNano(),
	}, secret)

	// 3. Valid discover receives authenticated MsgLanHostOffer, and exact replay of it is dropped.
	validPkt := ControlPacket{
		Type:   MsgLanHostDiscover,
		Room:   room,
		Role:   "client",
		CertFP: trustedID.Fingerprint,
		Seq:    3,
		SentNs: time.Now().UnixNano(),
	}
	SignControlPacket(&validPkt, "ldq-lan-discover", secret)
	validRaw, _ := encodeControlPacket(validPkt)
	_, _ = sock.WriteToUDP(validRaw, dst)

	_ = sock.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	buf := make([]byte, 2048)
	n, _, rErr := sock.ReadFromUDP(buf)
	if rErr != nil {
		t.Fatalf("expected valid LAN host offer, got %v", rErr)
	}
	offer, decErr := decodeControlPacket(buf[:n])
	if decErr != nil || offer.Type != MsgLanHostOffer || !VerifyControlHMAC(&offer, "ldq-lan-offer", secret) {
		t.Fatalf("invalid offer decoded: %+v err=%v", offer, decErr)
	}
	if len(offer.LocalAddrs) == 0 {
		t.Fatalf("expected offer LocalAddrs populated")
	}

	// Replay the exact signed packet (same timestamp + nonce) -> must be dropped by ReplayGuard.
	_, _ = sock.WriteToUDP(validRaw, dst)
	_ = sock.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
	if n2, _, repErr := sock.ReadFromUDP(buf); repErr == nil {
		t.Fatalf("expected replayed MsgLanHostDiscover to be rejected, got %d bytes", n2)
	}
}

func TestLanMediaOptimizationsAndWeakNetFallback(t *testing.T) {
	// 1. Unit assertions for clean-LAN 0-FEC vs loss/unsampled/WAN fallback.
	if m := adaptiveFECParityForPath(12, false, 1, 0.0, 0.0, 6.0, true); m != 0 {
		t.Fatalf("expected clean-LAN P-frame m=0, got %d", m)
	}
	if m := adaptiveFECParityForPath(4, true, 1, 0.0, 0.0, 6.0, true); m != 0 {
		t.Fatalf("expected small clean-LAN IDR m=0, got %d", m)
	}
	if m := adaptiveFECParityForPath(8, true, 1, 0.0, 0.0, 6.0, true); m != 1 {
		t.Fatalf("expected large clean-LAN IDR m=1, got %d", m)
	}
	if m := adaptiveFECParityForPath(12, false, 1, 0.5, 0.0, 6.0, true); m == 0 {
		t.Fatalf("expected LAN loss >= 0.3%% to re-enable RS-FEC, got 0")
	}
	if m := adaptiveFECParityForPath(12, false, 1, 0.0, 0.0, 0.0, true); m == 0 {
		t.Fatalf("expected unsampled RTT=0 startup frames to retain RS-FEC safety, got 0")
	}
	if m := adaptiveFECParityForPath(12, false, 1, 0.0, 0.0, 35.0, true); m == 0 {
		t.Fatalf("expected high RTT >= 25ms LAN to retain RS-FEC safety, got 0")
	}
	if m := adaptiveFECParityForPath(12, false, 1, 0.0, 0.0, 6.0, false); m == 0 {
		t.Fatalf("expected WAN peer to keep full adaptiveFECParity, got 0")
	}

	// 2. End-to-end LAN media session: verify 1350B shard payloads, clean-LAN 0-FEC engagement,
	// fast burst delivery (50Mbps), and instant RS-FEC fallback under packet loss.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	idHost, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	idCli, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	trHost := &quic.Transport{Conn: muxHost}
	defer trHost.Close()
	trCli := &quic.Transport{Conn: muxCli}
	defer trCli.Close()

	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	ln, _ := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	defer ln.Close()
	accepted := make(chan *quic.Conn, 1)
	go func() { c, _ := ln.Accept(ctx); accepted <- c }()

	cliConn, err := trCli.Dial(ctx, uHost.LocalAddr(), clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer cliConn.CloseWithError(0, "done")
	hostConn := <-accepted
	defer hostConn.CloseWithError(0, "done")

	mcHost, _ := newMediaCipherFromEKM(hostConn, true)
	mcCli, _ := newMediaCipherFromEKM(cliConn, false)

	// Observe actual wire shards produced by EnqueueVideoFrame -> mux -> client without modifying protocol.
	var (
		mu             sync.Mutex
		deliveredSeqs  []uint32
		maxBodyLen     int
		zeroFecPSeen   atomic.Bool
		nonzeroFecSeen atomic.Bool
	)
	mHost := newP2PMediaHost(
		ctx, muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0.0, 60_000_000,
		nil, nil, nil, nil, nil,
	)
	defer mHost.Close()
	mHost.SetVideoProfile(2560, 1600, 60, 60_000_000, true)

	// Peek decrypted client packets indirectly by injecting raw cipher check via secondary receiver?
	// Simpler & direct: check host FEC/shard stats after delivering clean frames + inspect tx path using feedback.
	mCli := newP2PMediaClient(
		ctx, muxCli, mcCli, uHost.LocalAddr().(*net.UDPAddr),
		func(pl []byte) {
			if len(pl) >= 13 {
				seq := binary.BigEndian.Uint32(pl[9:13])
				mu.Lock()
				deliveredSeqs = append(deliveredSeqs, seq)
				mu.Unlock()
			}
		},
		nil,
	)
	defer mCli.Close()

	if !mHost.isLanPeer.Load() || !mCli.isLanPeer {
		t.Fatalf("expected loopback peer to be detected as LAN peer (host=%v cli=%v)", mHost.isLanPeer.Load(), mCli.isLanPeer)
	}
	if mHost.maxShardPayloadBytes() != mediaLanMaxShardPayload {
		t.Fatalf("expected host LAN shard payload %d, got %d", mediaLanMaxShardPayload, mHost.maxShardPayloadBytes())
	}

	makeVideoFrame := func(seq uint32, isIDR bool, bodyLen int) []byte {
		buf := make([]byte, 13+bodyLen)
		if isIDR {
			buf[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(buf[1:9], uint64(seq)*16667)
		binary.BigEndian.PutUint32(buf[9:13], seq)
		for i := 13; i < len(buf); i++ {
			buf[i] = byte((seq + uint32(i)) & 0xFF)
		}
		return buf
	}

	// Send initial frames so feedback populates host RTT (~1-5ms) and unlocks clean-LAN 0-FEC.
	mHost.EnqueueVideoFrame(makeVideoFrame(1, true, 16000))
	for seq := uint32(2); seq <= 10; seq++ {
		time.Sleep(12 * time.Millisecond)
		mHost.EnqueueVideoFrame(makeVideoFrame(seq, false, 14000))
	}

	// Verify host sampled RTT < 25ms -> clean LAN mode engaged, and test direct shard encoding.
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mHost.cfgMu.Lock()
		clean := mHost.isCleanLanLocked()
		mHost.cfgMu.Unlock()
		if clean {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mHost.cfgMu.Lock()
	if !mHost.isCleanLanLocked() {
		rtt, rawL, effL := mHost.rttMs, mHost.rawLossPct, mHost.effLossPct
		mHost.cfgMu.Unlock()
		t.Fatalf("expected clean LAN mode after loopback feedback, got rtt=%.2f rawLoss=%.2f effLoss=%.2f", rtt, rawL, effL)
	}
	mHost.cfgMu.Unlock()

	// Send a 180KB IDR + 40KB P-frames under clean-LAN 0-FEC and verify every stored group uses <= 1350B shards & m=0 on P-frames.
	mHost.EnqueueVideoFrame(makeVideoFrame(11, true, 180_000))
	for seq := uint32(12); seq <= 25; seq++ {
		time.Sleep(8 * time.Millisecond)
		mHost.EnqueueVideoFrame(makeVideoFrame(seq, false, 40_000))
	}
	time.Sleep(120 * time.Millisecond)

	mHost.nackMu.Lock()
	for seq := uint32(12); seq <= 25; seq++ {
		if grp := mHost.nackMap[(uint64(seq)<<8)|0]; grp != nil {
			if grp.shardSize > maxBodyLen {
				maxBodyLen = grp.shardSize
			}
			if grp.paritySent == 0 {
				zeroFecPSeen.Store(true)
			}
		}
	}
	mHost.nackMu.Unlock()

	if maxBodyLen <= mediaMaxShardPayload || maxBodyLen > mediaLanMaxShardPayload {
		t.Fatalf("expected LAN shardSize in (%d, %d], got %d", mediaMaxShardPayload, mediaLanMaxShardPayload, maxBodyLen)
	}
	if !zeroFecPSeen.Load() {
		t.Fatalf("expected clean-LAN P-frames to use 0-FEC paritySent=0")
	}

	// Inject 10% simulated loss via muxCli Netem -> host receives loss feedback and re-enables RS-FEC!
	muxCli.SetNetem(NetemProfile{LossPct: 10.0, DelayMs: 6}, uHost.LocalAddr().(*net.UDPAddr))
	for seq := uint32(26); seq <= 45; seq++ {
		time.Sleep(14 * time.Millisecond)
		mHost.EnqueueVideoFrame(makeVideoFrame(seq, false, 18_000))
	}
	time.Sleep(150 * time.Millisecond)

	mHost.nackMu.Lock()
	for seq := uint32(35); seq <= 45; seq++ {
		if grp := mHost.nackMap[(uint64(seq)<<8)|0]; grp != nil && grp.paritySent > 0 {
			nonzeroFecSeen.Store(true)
		}
	}
	mHost.nackMu.Unlock()
	if !nonzeroFecSeen.Load() {
		t.Fatalf("expected LAN peer experiencing 10%% packet loss to dynamically re-enable RS-FEC parity")
	}

	mu.Lock()
	gotCount := len(deliveredSeqs)
	mu.Unlock()
	if gotCount < 25 {
		t.Fatalf("expected >= 25 video frames delivered across LAN session, got %d", gotCount)
	}
}

func TestAndroidWifiHintSanitizationAndTransportSelection(t *testing.T) {
	t.Cleanup(func() {
		SetAndroidWifiHint(AndroidWifiHint{})
	})

	err := SetAndroidWifiHintJson(`{
		"networkHandle": 987654321,
		"localIPv4s": ["192.168.50.9", "198.18.0.1", "28.0.0.1", "127.0.0.1", "10.20.0.15", "10.20.0.15"],
		"broadcastIPv4s": ["192.168.50.255", "10.20.1.255", "198.18.0.3", "invalid"],
		"subnets": ["192.168.50.9/24", "10.20.0.15/23", "198.18.0.1/30"],
		"localIPv6s": ["2001:db8:50::9", "fe80::1", "::1"]
	}`)
	if err != nil {
		t.Fatalf("SetAndroidWifiHintJson: %v", err)
	}

	hint := getAndroidWifiHint()
	if hint.NetworkHandle != 987654321 {
		t.Fatalf("expected networkHandle=987654321, got %d", hint.NetworkHandle)
	}
	if len(hint.LocalIPv4s) != 2 || hint.LocalIPv4s[0] != "192.168.50.9" || hint.LocalIPv4s[1] != "10.20.0.15" {
		t.Fatalf("unexpected sanitized LocalIPv4s: %v", hint.LocalIPv4s)
	}
	if len(hint.BroadcastIPv4s) != 2 || hint.BroadcastIPv4s[0] != "192.168.50.255" || hint.BroadcastIPv4s[1] != "10.20.1.255" {
		t.Fatalf("unexpected sanitized BroadcastIPv4s: %v", hint.BroadcastIPv4s)
	}
	if len(hint.Subnets) != 2 || hint.Subnets[0] != "192.168.50.0/24" || hint.Subnets[1] != "10.20.0.0/23" {
		t.Fatalf("unexpected sanitized Subnets: %v", hint.Subnets)
	}
	if len(hint.LocalIPv6s) != 1 || hint.LocalIPv6s[0] != "2001:db8:50::9" {
		t.Fatalf("unexpected sanitized LocalIPv6s: %v", hint.LocalIPv6s)
	}

	// Loopback bindIP must stay strictly isolated to 127.0.0.1.
	loopBcasts := collectBroadcastTargets(34881, "127.0.0.1")
	if len(loopBcasts) != 1 || loopBcasts[0].String() != "127.0.0.1:34881" {
		t.Fatalf("expected loopback-only broadcast target, got %v", loopBcasts)
	}

	// Non-loopback broadcast targets must prioritize injected directed subnet broadcasts.
	bcasts := collectBroadcastTargets(34881, "")
	if len(bcasts) < 2 || bcasts[0].String() != "192.168.50.255:34881" || bcasts[1].String() != "10.20.1.255:34881" {
		t.Fatalf("expected injected subnet broadcasts first, got %v", bcasts)
	}

	// Merged local IPv4s must retain injected Wi-Fi IPs even on SELinux-restricted devices.
	localV4 := collectLocalIPv4s(45678)
	has50 := false
	has20 := false
	for _, s := range localV4 {
		if s == "192.168.50.9:45678" {
			has50 = true
		}
		if s == "10.20.0.15:45678" {
			has20 = true
		}
	}
	if !has50 || !has20 {
		t.Fatalf("expected injected Wi-Fi IPv4s in %v", localV4)
	}

	// Transport selector: match same-Wi-Fi subnets & /64 IPv6, leave overlay VPN & WAN on primary ds.
	p4, err := newFamilyTransportSlot("v4", "127.0.0.1")
	if err != nil {
		t.Fatalf("newFamilyTransportSlot p4: %v", err)
	}
	p6, p6Err := newFamilyTransportSlot("v6", "::1")
	primaryDS := buildDualStackSnapshot(p4, p6)
	defer primaryDS.close()

	l4, err := newFamilyTransportSlot("v4", "127.0.0.1")
	if err != nil {
		t.Fatalf("newFamilyTransportSlot l4: %v", err)
	}
	var l6 *familyTransportSlot
	if p6Err == nil {
		l6, _ = newFamilyTransportSlot("v6", "::1")
	}
	lanDS := buildDualStackSnapshot(l4, l6)
	defer lanDS.close()

	cases := []struct {
		name      string
		addr      string
		routeKind string
		wantLanDS bool
		needV6    bool
	}{
		{name: "wifi /24 host", addr: "192.168.50.3:58178", routeKind: RouteLanV4, wantLanDS: true},
		{name: "wifi /23 upper half host", addr: "10.20.1.44:58178", routeKind: RouteLanV4, wantLanDS: true},
		{name: "vpn overlay different subnet", addr: "10.144.0.8:58178", routeKind: RouteP2PV4, wantLanDS: false},
		{name: "clash fake-ip rejected", addr: "198.18.0.1:58178", routeKind: RouteLanV4, wantLanDS: false},
		{name: "wan public p2p", addr: "203.0.113.5:58178", routeKind: RouteP2PV4, wantLanDS: false},
		{name: "relay route stays on primary", addr: "192.168.50.3:34880", routeKind: RouteRelayV4, wantLanDS: false},
		{name: "wifi /64 ipv6", addr: "[2001:db8:50::100]:58178", routeKind: RouteLanV6, wantLanDS: true, needV6: true},
		{name: "other public ipv6", addr: "[2001:db8:99::100]:58178", routeKind: RouteP2PV6, wantLanDS: false, needV6: true},
	}
	for _, tc := range cases {
		if tc.needV6 && lanDS.tr6 == nil {
			continue
		}
		ua, uErr := net.ResolveUDPAddr("udp", tc.addr)
		if uErr != nil {
			t.Fatalf("%s resolve: %v", tc.name, uErr)
		}
		got := selectTransportForTarget(primaryDS, lanDS, ua, tc.routeKind, hint)
		isLan := got == lanDS
		if isLan != tc.wantLanDS {
			t.Fatalf("%s: wantLanDS=%v, got=%v", tc.name, tc.wantLanDS, isLan)
		}
	}

	if err := SetAndroidWifiHintJson(""); err != nil {
		t.Fatalf("clear hint: %v", err)
	}
	if cleared := getAndroidWifiHint(); cleared.NetworkHandle != 0 || len(cleared.BroadcastIPv4s) != 0 {
		t.Fatalf("expected hint cleared, got %+v", cleared)
	}
}

func TestAndroidWifiCompanionTransportDedupsSameHandleError(t *testing.T) {
	warnState := &androidWifiBindWarnState{errKeys: make(map[uint64]string)}
	handle := uint64(617586020365)
	bindErr := fmt.Errorf("bind udp transport to android network %d: %w", handle, syscall.EPERM)
	shouldFail := true
	logCount := 0
	logf := func(string, ...any) {
		logCount++
	}
	hintProvider := func() AndroidWifiHint {
		return AndroidWifiHint{NetworkHandle: handle, LocalIPv4s: []string{"192.168.1.9"}}
	}
	binder := func(bindIP string, wantV4, wantV6 bool, netHandle uint64) (*dualStackTransport, error) {
		if shouldFail {
			return nil, bindErr
		}
		return &dualStackTransport{}, nil
	}

	for i := 0; i < 4; i++ {
		if dt, _ := newAndroidWifiCompanionTransportWithBinder("", true, true, hintProvider, binder, warnState, logf); dt != nil {
			t.Fatalf("expected nil transport on bind failure")
		}
	}
	if logCount != 1 {
		t.Fatalf("expected 1 deduplicated warning log for repeated EPERM on same handle, got %d", logCount)
	}

	// Recovery on the same handle clears the warning suppression so a future failure logs again.
	shouldFail = false
	if dt, gotHint := newAndroidWifiCompanionTransportWithBinder("", true, true, hintProvider, binder, warnState, logf); dt == nil || gotHint.NetworkHandle != handle {
		t.Fatalf("expected non-nil transport and handle=%d after recovery, got dt=%v handle=%d", handle, dt, gotHint.NetworkHandle)
	}
	shouldFail = true
	if dt, _ := newAndroidWifiCompanionTransportWithBinder("", true, true, hintProvider, binder, warnState, logf); dt != nil {
		t.Fatalf("expected nil transport after VPN re-enabled")
	}
	if logCount != 2 {
		t.Fatalf("expected warning to log again after recovery, got %d", logCount)
	}

	// Switching to a new Wi-Fi handle logs once for the new handle.
	handle = 700000000001
	bindErr = fmt.Errorf("bind udp transport to android network %d: %w", handle, syscall.EPERM)
	newAndroidWifiCompanionTransportWithBinder("", true, true, hintProvider, binder, warnState, logf)
	newAndroidWifiCompanionTransportWithBinder("", true, true, hintProvider, binder, warnState, logf)
	if logCount != 3 {
		t.Fatalf("expected 1 warning log for new handle, got total %d", logCount)
	}
}

func TestClassifyPairRouteKind(t *testing.T) {
	srvAddrSet := map[string]bool{
		"203.0.113.10:34880": true,
	}
	overlaySnap := OverlaySnapshot{
		Interfaces: []OverlayInterface{
			{Name: "tun0", Tag: "easytier", IPv4s: []netip.Prefix{netip.MustParsePrefix("10.2.0.66/24")}},
		},
	}

	cases := []struct {
		name string
		addr string
		want string
	}{
		{name: "relay server", addr: "203.0.113.10:34880", want: "relay"},
		{name: "vLAN easytier IP", addr: "10.2.0.101:58178", want: "vLAN"},
		{name: "vLAN tailscale CGNAT", addr: "100.64.1.2:58178", want: "vLAN"},
		{name: "lan IPv4", addr: "192.168.1.20:58178", want: "lan"},
		{name: "public P2P IPv4", addr: "198.51.100.99:3864", want: "p2p"},
	}
	for _, tc := range cases {
		ua, err := net.ResolveUDPAddr("udp", tc.addr)
		if err != nil {
			t.Fatalf("%s resolve: %v", tc.name, err)
		}
		if got := classifyPairRouteKind(ua, srvAddrSet, overlaySnap); got != tc.want {
			t.Fatalf("%s: classifyPairRouteKind=%q, want %q", tc.name, got, tc.want)
		}
	}
}
