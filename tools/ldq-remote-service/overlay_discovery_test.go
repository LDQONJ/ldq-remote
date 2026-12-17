package tunnel

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestOverlayAdapterClassification(t *testing.T) {
	tsV4 := []netip.Prefix{netip.MustParsePrefix("100.64.12.34/32")}
	tsV6 := []netip.Prefix{netip.MustParsePrefix("fd7a:115c:a1e0::10/128")}
	cls, tag := classifyOverlayAdapter("Tailscale", "Tailscale Tunnel", true, tsV4, tsV6, nil, []OverlayRouteEntry{
		{Prefix: netip.MustParsePrefix("100.64.12.99/32"), IsHostRoute: true},
	})
	if cls != InterfaceClassOverlay || tag != OverlayTagTailscale {
		t.Fatalf("expected Tailscale overlay classification, got cls=%q tag=%q", cls, tag)
	}

	etV4 := []netip.Prefix{netip.MustParsePrefix("10.126.126.2/24")}
	cls, tag = classifyOverlayAdapter("tun_et", "EasyTier Virtual Network", true, etV4, nil, nil, []OverlayRouteEntry{
		{Prefix: netip.MustParsePrefix("10.126.126.0/24")},
	})
	if cls != InterfaceClassOverlay || tag != OverlayTagEasyTier {
		t.Fatalf("expected EasyTier overlay classification, got cls=%q tag=%q", cls, tag)
	}

	wgV4 := []netip.Prefix{netip.MustParsePrefix("10.8.0.2/24")}
	cls, tag = classifyOverlayAdapter("wg0", "WireGuard Tunnel", true, wgV4, nil, nil, nil)
	if cls != InterfaceClassOverlay || tag != OverlayTagWireGuard {
		t.Fatalf("expected WireGuard overlay classification, got cls=%q tag=%q", cls, tag)
	}

	// Custom/unnamed TUN interface carrying overlay CIDR or host routes must still be recognized generically.
	cls, tag = classifyOverlayAdapter("my-mesh-tun0", "", true, []netip.Prefix{netip.MustParsePrefix("10.77.0.5/24")}, nil, nil, nil)
	if cls != InterfaceClassOverlay || tag != OverlayTagGeneric {
		t.Fatalf("expected generic overlay classification for non-default TUN, got cls=%q tag=%q", cls, tag)
	}

	// Clash / Mihomo / Fake-IP adapters must always be excluded.
	for _, tc := range []struct {
		name string
		desc string
		v4   []netip.Prefix
		dns  []netip.Addr
	}{
		{name: "Clash", desc: "Clash Meta Tunnel", v4: []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")}},
		{name: "utun9", desc: "Mihomo TUN", v4: []netip.Prefix{netip.MustParsePrefix("172.19.0.1/30")}, dns: []netip.Addr{netip.MustParseAddr("198.18.0.2")}},
		{name: "tun-custom", desc: "Fake-IP Proxy", v4: []netip.Prefix{netip.MustParsePrefix("28.0.0.1/24")}},
	} {
		cls, _ = classifyOverlayAdapter(tc.name, tc.desc, true, tc.v4, nil, tc.dns, nil)
		if cls != InterfaceClassExcluded {
			t.Fatalf("expected proxy TUN %q (%s) excluded, got %q", tc.name, tc.desc, cls)
		}
	}

	// Local virtual switches (Hyper-V / WSL / Docker / VMware) must be excluded.
	for _, name := range []string{"vEthernet (WSL)", "docker0", "VMware Network Adapter VMnet8"} {
		cls, _ = classifyOverlayAdapter(name, name, false, []netip.Prefix{netip.MustParsePrefix("172.25.16.1/20")}, nil, nil, nil)
		if cls != InterfaceClassExcluded {
			t.Fatalf("expected virtual switch %q excluded, got %q", name, cls)
		}
	}

	// Physical Ethernet / Wi-Fi stays InterfaceClassPhysical.
	cls, _ = classifyOverlayAdapter("WLAN", "Intel(R) Wi-Fi 6E AX211", false, []netip.Prefix{netip.MustParsePrefix("192.168.1.25/24")}, nil, nil, nil)
	if cls != InterfaceClassPhysical {
		t.Fatalf("expected physical WLAN classification, got %q", cls)
	}
}

func TestOverlayDiscoveryPlanPrefixDisambiguationAndCaches(t *testing.T) {
	clearOverlayPeerCacheForTest()
	defer clearOverlayPeerCacheForTest()

	snap := OverlaySnapshot{
		PhysicalV4Subnets: []netip.Prefix{
			netip.MustParsePrefix("192.168.50.0/24"),
		},
		Interfaces: []OverlayInterface{
			{
				Name: "Tailscale",
				Tag:  OverlayTagTailscale,
				IPv4s: []netip.Prefix{
					netip.MustParsePrefix("100.64.10.2/32"),
				},
				IPv6s: []netip.Prefix{
					netip.MustParsePrefix("fd7a:115c:a1e0::2/128"),
				},
				Routes: []OverlayRouteEntry{
					{Prefix: netip.MustParsePrefix("100.64.10.5/32"), IsHostRoute: true},
					{Prefix: netip.MustParsePrefix("100.64.10.2/32"), IsHostRoute: true}, // self -> must skip
					{Prefix: netip.MustParsePrefix("198.18.0.5/32"), IsHostRoute: true}, // Fake-IP -> must skip
					{Prefix: netip.MustParsePrefix("fd7a:115c:a1e0::5/128"), IsHostRoute: true},
				},
				Neighbors: []netip.Addr{
					netip.MustParseAddr("100.64.10.8"),
				},
			},
			{
				Name: "EasyTier",
				Tag:  OverlayTagEasyTier,
				IPv4s: []netip.Prefix{
					netip.MustParsePrefix("10.126.126.2/24"),
				},
				Routes: []OverlayRouteEntry{
					{Prefix: netip.MustParsePrefix("10.126.126.0/24")},
					// Physical prefix overlapping test
					{Prefix: netip.MustParsePrefix("192.168.50.0/24")},
				},
			},
		},
	}

	restoreSnap := setOverlaySnapshotProviderForTest(func() OverlaySnapshot { return snap })
	defer restoreSnap()

	// Prefix disambiguation: 100.64.10.5 and 10.126.126.9 must be recognized as overlay, NOT plain LAN.
	if !snap.IsOverlayIP(net.ParseIP("100.64.10.5")) {
		t.Fatalf("expected 100.64.10.5 to be classified as overlay IP")
	}
	if !snap.IsOverlayIP(net.ParseIP("10.126.126.9")) {
		t.Fatalf("expected 10.126.126.9 to be classified as overlay IP")
	}
	if snap.IsOverlayIP(net.ParseIP("192.168.50.99")) {
		t.Fatalf("physical LAN IP 192.168.50.99 should not match overlay subnet")
	}
	if isSameLANIPWithPrefixes(net.ParseIP("10.126.126.9"), nil) {
		t.Fatalf("overlay subnet IP 10.126.126.9 must not be misclassified as physical LAN")
	}
	if !isSameLANIPWithPrefixes(net.ParseIP("192.168.50.99"), nil) {
		t.Fatalf("expected 192.168.50.99 to remain physical LAN")
	}

	// Record an active peer on EasyTier subnet and verify it surfaces in Tier 1 on next plan.
	RecordOverlayActivePeer(net.ParseIP("10.126.126.18"))

	plan1 := BuildOverlayDiscoveryPlan(snap, []string{"10.126.126.3", "192.168.50.77", "100.64.10.3"}, false)
	if len(plan1.Tier0Hints) != 2 {
		t.Fatalf("expected 2 Tier0 overlay hints (excluding physical LAN IP), got %v", plan1.Tier0Hints)
	}
	if len(plan1.Tier1Precise) < 4 {
		t.Fatalf("expected Tier1 to include host routes + neighbor + active cache, got %v", plan1.Tier1Precise)
	}
	foundCached := false
	for _, a := range plan1.Tier1Precise {
		if a == netip.MustParseAddr("10.126.126.18") {
			foundCached = true
		}
		if a == netip.MustParseAddr("100.64.10.2") || a == netip.MustParseAddr("198.18.0.5") {
			t.Fatalf("unexpected self/Fake-IP target in Tier1: %s", a)
		}
	}
	if !foundCached {
		t.Fatalf("expected 10m active cache peer 10.126.126.18 in Tier1: %v", plan1.Tier1Precise)
	}
	if len(plan1.Tier3Subnets) != 1 || plan1.Tier3Subnets[0] != netip.MustParsePrefix("10.126.126.0/24") {
		t.Fatalf("expected EasyTier /24 in Tier3Subnets on first plan, got %v", plan1.Tier3Subnets)
	}

	// Immediate follow-up without forceFullScan should respect 60s Tier 3 cooldown.
	plan2 := BuildOverlayDiscoveryPlan(snap, nil, false)
	if len(plan2.Tier3Subnets) != 0 {
		t.Fatalf("expected Tier3 cooldown to suppress immediate rescan, got %v", plan2.Tier3Subnets)
	}
	// forceFullScan=true bypasses cooldown.
	plan3 := BuildOverlayDiscoveryPlan(snap, nil, true)
	if len(plan3.Tier3Subnets) != 1 {
		t.Fatalf("expected forceFullScan=true to bypass cooldown, got %v", plan3.Tier3Subnets)
	}

	// Host priority ordering: .1..32 + neighbor +-16 first, self IP excluded, total /24 usable = 253 (excluding .0, .255, self .2).
	selfSet := map[netip.Addr]struct{}{netip.MustParseAddr("10.126.126.2"): {}}
	hosts := GeneratePrioritizedSubnetHosts(netip.MustParsePrefix("10.126.126.0/24"), selfSet)
	if len(hosts) != 253 {
		t.Fatalf("expected 253 hosts in /24 minus self, got %d", len(hosts))
	}
	if hosts[0] != netip.MustParseAddr("10.126.126.1") || hosts[1] != netip.MustParseAddr("10.126.126.3") {
		t.Fatalf("expected prioritized low-offset hosts first, got %v %v", hosts[0], hosts[1])
	}

	// Paced unicast respects early stop when sendFn returns false.
	sent := 0
	RunPacedOverlayUnicast(context.Background(), hosts, 34881, func(ua *net.UDPAddr) bool {
		sent++
		return sent < 5
	})
	if sent != 5 {
		t.Fatalf("expected RunPacedOverlayUnicast to stop at 5 on early stop, got %d", sent)
	}
}

func TestOverlayRouteScoringAndServerCandidates(t *testing.T) {
	sLan := computeRouteScore(10, 1, 0, RouteLanV4)
	sP2P := computeRouteScore(10, 1, 0, RouteP2PV4)
	sOv6 := computeRouteScore(10, 1, 0, RouteOverlayV6)
	sOv4 := computeRouteScore(10, 1, 0, RouteOverlayV4)
	sRel := computeRouteScore(10, 1, 0, RouteRelayV4)
	if !(sLan < sP2P && sP2P < sOv6 && sOv6 < sOv4 && sOv4 < sRel) {
		t.Fatalf("unexpected route score ordering: lan=%.2f p2p=%.2f ov6=%.2f ov4=%.2f relay=%.2f",
			sLan, sP2P, sOv6, sOv4, sRel)
	}

	now := time.Now()
	rec := &peerRecord{
		locals: []string{
			"100.64.10.9:50001",
			"[fd7a:115c:a1e0::9]:50002",
			"192.168.1.9:50003",
			"198.18.0.2:50004", // Fake-IP must be filtered
		},
		v4: &endpointSlot{addr: &net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 50005}, lastSeen: now},
	}
	cands := buildPeerCandidates(rec, now, time.Minute)
	gotKinds := make(map[string]bool)
	for _, c := range cands {
		gotKinds[c.Kind+"|"+c.Addr] = true
		if strings.Contains(c.Addr, "198.18.0.2") {
			t.Fatalf("Fake-IP address leaked into peer candidates: %+v", c)
		}
	}
	if !gotKinds[RouteOverlayV4+"|100.64.10.9:50001"] {
		t.Fatalf("expected CGNAT candidate as %s, got %+v", RouteOverlayV4, cands)
	}
	if !gotKinds[RouteOverlayV6+"|[fd7a:115c:a1e0::9]:50002"] {
		t.Fatalf("expected ULA candidate as %s, got %+v", RouteOverlayV6, cands)
	}
	if !gotKinds[RouteLanV4+"|192.168.1.9:50003"] {
		t.Fatalf("expected LAN candidate as %s, got %+v", RouteLanV4, cands)
	}

	// Android physical Wi-Fi companion transport must NOT hijack overlay targets.
	lanDummyConn, lErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if lErr != nil {
		t.Fatalf("listen dummy lan conn: %v", lErr)
	}
	defer lanDummyConn.Close()
	lanDummyDS := &dualStackTransport{conn4: lanDummyConn, boundV4: "192.168.1.20"}
	wifiHint := AndroidWifiHint{NetworkHandle: 12345, LocalIPv4s: []string{"192.168.1.20"}}
	if shouldUseAndroidWifiTransport(&net.UDPAddr{IP: net.ParseIP("100.64.10.9"), Port: 5000}, RouteP2PV4, lanDummyDS, wifiHint) {
		t.Fatalf("expected shouldUseAndroidWifiTransport=false for CGNAT IP")
	}
	if shouldUseAndroidWifiTransport(&net.UDPAddr{IP: net.ParseIP("10.126.126.9"), Port: 5000}, RouteOverlayV4, lanDummyDS, wifiHint) {
		t.Fatalf("expected shouldUseAndroidWifiTransport=false for RouteOverlayV4")
	}
}

func TestOverlayZeroRelayEndToEndLoopback(t *testing.T) {
	// Requires binding secondary loopback IP 127.0.0.2 (standard on Windows and Linux).
	testConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.2"), Port: 0})
	if err != nil {
		t.Skipf("loopback alias 127.0.0.2 unavailable on this host: %v", err)
	}
	_ = testConn.Close()

	prevEnabled := IsOverlayDiscoveryEnabled()
	SetOverlayDiscoveryEnabled(true)
	t.Cleanup(func() { SetOverlayDiscoveryEnabled(prevEnabled) })
	clearOverlayPeerCacheForTest()
	t.Cleanup(clearOverlayPeerCacheForTest)

	restoreSnap := setOverlaySnapshotProviderForTest(func() OverlaySnapshot {
		return OverlaySnapshot{
			CapturedAt: time.Now(),
			Interfaces: []OverlayInterface{
				{
					Name:        "EasyTier",
					Description: "EasyTier Virtual Mesh Adapter",
					Tag:         OverlayTagEasyTier,
					IPv4s: []netip.Prefix{
						netip.MustParsePrefix("127.0.0.2/24"),
					},
					Neighbors: []netip.Addr{
						netip.MustParseAddr("127.0.0.1"),
					},
				},
			},
		}
	})
	defer restoreSnap()

	// Start a TCP echo backend representing the host service target.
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
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	hostDir := t.TempDir()
	clientDir := t.TempDir()
	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          "", // Zero-relay mode
		Room:                "overlay-e2e-room",
		Token:               "overlay-e2e-secret",
		TargetAddr:          echoLn.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          false,
		LanPairPort:         -2,
	})
	if err != nil {
		t.Fatalf("StartHost zero-relay: %v", err)
	}
	defer hostSvc.Close()

	hostCtx, hostCancel := context.WithCancel(context.Background())
	defer hostCancel()
	go func() { _ = hostSvc.Run(hostCtx) }()

	var lanPort int
	for i := 0; i < 60; i++ {
		if p := hostSvc.BoundLanPairPort(); p > 0 {
			lanPort = p
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if lanPort <= 0 {
		t.Fatalf("expected HostService BoundLanPairPort > 0")
	}

	// 1. Zero-relay PIN pairing with manual PeerHintIP ("127.0.0.1").
	pairState, err := hostSvc.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	pairCtx, pairCancel := context.WithTimeout(context.Background(), 6*time.Second)
	pairRes, err := PairHost(pairCtx, PairHostRequest{
		IdentityDir:      clientDir,
		DeviceName:       "Overlay-Client",
		DeviceType:       "pc",
		PinCode:          pairState.PinCode,
		ServerAddr:       "",
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		PeerHintIPs:      []string{"127.0.0.1"},
		Timeout:          5 * time.Second,
	})
	pairCancel()
	if err != nil {
		t.Fatalf("zero-relay PairHost over overlay: %v", err)
	}
	if pairRes.HostFingerprint != hostSvc.Fingerprint() || len(pairRes.OverlayIPs) == 0 {
		t.Fatalf("unexpected zero-relay pair result: fp=%s want=%s overlayIPs=%v",
			pairRes.HostFingerprint, hostSvc.Fingerprint(), pairRes.OverlayIPs)
	}

	// 2. Zero-relay ProbeRemoteHosts discovers host via Overlay neighbor/hint without relay.
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 4*time.Second)
	probeRes := ProbeRemoteHosts(probeCtx, []HostProbeTarget{
		{
			ProfileID:        "ov-1",
			TransportMode:    "P2P_FIRST",
			Room:             "overlay-e2e-room",
			Token:            "overlay-e2e-secret",
			PeerFingerprint:  hostSvc.Fingerprint(),
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: lanPort,
			OverlayHintIPs:   []string{"127.0.0.1"},
			ForceOverlayScan: true,
			IdentityDir:      clientDir,
		},
	})
	probeCancel()
	if len(probeRes) != 1 || !probeRes[0].Online || !strings.HasPrefix(probeRes[0].ProbeRoute, "overlay") || len(probeRes[0].OverlayIPs) == 0 {
		t.Fatalf("expected zero-relay overlay probe hit, got %+v", probeRes)
	}

	// 3. When Overlay discovery is disabled on client probe, simulated overlay path must not connect on zero-relay isolated port.
	probeOffCtx, probeOffCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	probeOffRes := ProbeRemoteHosts(probeOffCtx, []HostProbeTarget{
		{
			ProfileID:               "ov-off",
			TransportMode:           "P2P_FIRST",
			Room:                    "overlay-e2e-room",
			Token:                   "overlay-e2e-secret",
			PeerFingerprint:         hostSvc.Fingerprint(),
			BindIP:                  "127.0.0.2",
			LanDiscoveryPort:        lanPort,
			DisableOverlayDiscovery: true,
			IdentityDir:             clientDir,
		},
	})
	probeOffCancel()
	if len(probeOffRes) == 1 && probeOffRes[0].Online {
		t.Fatalf("expected DisableOverlayDiscovery=true not to discover cross-address overlay host, got %+v", probeOffRes[0])
	}

	// 4. Zero-relay StartClient establishes QUIC session over simulated overlay and passes TCP traffic end-to-end.
	cliCtx, cliCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cliCancel()
	sess, err := StartClient(cliCtx, ClientConfig{
		ServerAddr:       "",
		Room:             "overlay-e2e-room",
		Token:            "overlay-e2e-secret",
		Mode:             ModeP2P,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		OverlayHintIPs:   []string{"127.0.0.1"},
		ListenAddr:       "127.0.0.1:0",
		PunchTimeout:     4 * time.Second,
		DialTimeout:      4 * time.Second,
		MaxTotalTimeout:  6 * time.Second,
		IdentityDir:      clientDir,
		PeerFingerprint:  hostSvc.Fingerprint(),
		DeviceName:       "Overlay-Client",
		DeviceType:       "pc",
	})
	if err != nil {
		t.Fatalf("zero-relay StartClient over overlay: %v", err)
	}
	defer sess.Close()

	st := sess.Status()
	if !st.Connected || len(st.OverlayIPs) == 0 {
		t.Fatalf("expected connected zero-relay session with OverlayIPs, got %+v", st)
	}

	tcpConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", st.LocalPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local forwarded port: %v", err)
	}
	defer tcpConn.Close()
	_ = tcpConn.SetDeadline(time.Now().Add(3 * time.Second))
	msg := []byte("overlay-hello-world")
	if _, err := tcpConn.Write(msg); err != nil {
		t.Fatalf("write echo: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(tcpConn, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(buf) != string(msg) {
		t.Fatalf("echo mismatch: got %q want %q", string(buf), string(msg))
	}
}

func TestMultiOverlayAdaptersNoTruncationAndNoCrossSubnetHijack(t *testing.T) {
	var snap OverlaySnapshot
	subnets := []string{"10.15.0.102/24", "10.14.0.102/24", "10.13.0.102/24", "10.12.0.102/24", "10.2.0.102/24", "10.3.0.102/24", "10.11.0.102/24"}
	for i, cidr := range subnets {
		p := netip.MustParsePrefix(cidr)
		name := fmt.Sprintf("Easytier-%d", i+1)
		appendClassifiedOSInterface(&snap, name, name+" Tunnel", 10+i, 0, true, []netip.Prefix{p}, nil, nil, []OverlayRouteEntry{
			{Prefix: p.Masked()},
		}, nil)
	}
	if len(snap.Interfaces) != len(subnets) {
		t.Fatalf("expected all %d overlay interfaces retained without 4-NIC truncation, got %d", len(subnets), len(snap.Interfaces))
	}
	if !snap.IsOverlayIP(net.ParseIP("10.2.0.101")) {
		t.Fatalf("expected 10.2.0.101 (5th adapter) matched in OverlaySnapshot")
	}

	// Verify multi-entry overlayTransportPool selects the exact matching adapter and NEVER hijacks another subnet.
	c15, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen c15: %v", err)
	}
	defer c15.Close()
	c2, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen c2: %v", err)
	}
	defer c2.Close()
	ds15 := newDualStackTransportFromBoundConns(c15, "10.15.0.102", nil, "")
	ds2 := newDualStackTransportFromBoundConns(c2, "10.2.0.102", nil, "")
	pool := &overlayTransportPool{
		entries: []overlayInterfaceTransport{
			{
				iface: OverlayInterface{
					Name:  "Easytier-15",
					Tag:   OverlayTagEasyTier,
					IPv4s: []netip.Prefix{netip.MustParsePrefix("10.15.0.102/24")},
				},
				ds: ds15,
			},
			{
				iface: OverlayInterface{
					Name:  "Easytier-2",
					Tag:   OverlayTagEasyTier,
					IPv4s: []netip.Prefix{netip.MustParsePrefix("10.2.0.102/24")},
				},
				ds: ds2,
			},
		},
	}
	if got := pool.transportForTarget(&net.UDPAddr{IP: net.ParseIP("10.2.0.101"), Port: 53493}, RouteOverlayV4); got != ds2 {
		t.Fatalf("expected 10.2.0.101 to route to ds2, got %v", got)
	}
	if got := pool.transportForTarget(&net.UDPAddr{IP: net.ParseIP("10.1.0.101"), Port: 53492}, RouteOverlayV4); got != nil {
		t.Fatalf("expected unmatched overlay subnet 10.1.0.101 not to hijack ds15/ds2, got %v", got)
	}

	// Verify server peer locals/candidates retain >14 endpoints for multi-EasyTier hosts.
	var locals []string
	for i := 1; i <= 10; i++ {
		locals = append(locals, fmt.Sprintf("10.%d.0.101:%d", i, 53490+i))
	}
	locals = append(locals, "100.64.0.10:53510", "192.168.1.10:53511", "198.51.100.20:53512")
	cappedLocals := capUniqueStrings(locals, 24)
	if len(cappedLocals) != len(locals) {
		t.Fatalf("expected all %d locals preserved, got %d", len(locals), len(cappedLocals))
	}
	cands := buildPeerCandidates(&peerRecord{locals: cappedLocals}, time.Now(), time.Minute)
	if len(cands) < len(locals) {
		t.Fatalf("expected all %d candidates retained without 14-entry cap, got %d", len(locals), len(cands))
	}
}

func TestModeRelayMonitorsAndExposesDirectAndOverlayRoutesWhileDialingRelay(t *testing.T) {
	srvRelay, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "mode-relay-tok",
	})
	if err != nil {
		t.Fatalf("StartServer relay: %v", err)
	}
	defer srvRelay.Close()

	srvP2POnly, err := StartServer(ServerConfig{
		ListenAddr:   "127.0.0.1:0",
		Token:        "mode-relay-tok",
		DisableRelay: true,
	})
	if err != nil {
		t.Fatalf("StartServer p2p-only: %v", err)
	}
	defer srvP2POnly.Close()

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
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srvRelay.Addr().String() + "," + srvP2POnly.Addr().String(),
		Room:                "relay-monitor-room",
		Token:               "mode-relay-tok",
		TargetAddr:          echoLn.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srvRelay.Run(ctx) }()
	go func() { _ = srvP2POnly.Run(ctx) }()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	dialCtx, dialCancel := context.WithTimeout(ctx, 8*time.Second)
	defer dialCancel()
	sess, err := StartClient(dialCtx, ClientConfig{
		ServerAddr: srvRelay.Addr().String() + "," + srvP2POnly.Addr().String(),
		RelayServers: []RelayServerEntry{
			{Name: "RelayNode", Addr: srvRelay.Addr().String(), Token: "mode-relay-tok"},
			{Name: "P2POnlyNode", Addr: srvP2POnly.Addr().String(), Token: "mode-relay-tok", P2POnly: true},
		},
		Room:            "relay-monitor-room",
		Token:           "mode-relay-tok",
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     t.TempDir(),
		PeerFingerprint: hostSvc.Fingerprint(),
		PunchTimeout:    1500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient ModeRelay: %v", err)
	}
	defer sess.Close()

	// Wait briefly for routeMonitorLoop's initial direct/relay probe burst if needed.
	deadline := time.Now().Add(2500 * time.Millisecond)
	var st TunnelStatus
	var sawRelay, sawDirect, sawDisabledP2POnly bool
	for time.Now().Before(deadline) {
		st = sess.Status()
		sawRelay, sawDirect, sawDisabledP2POnly = false, false, false
		for _, c := range st.CandidateStats {
			if c.Kind == RouteRelayV4 && c.Addr == srvRelay.Addr().String() && c.Reachable && !c.RelayDisabled {
				sawRelay = true
			}
			if c.Addr == srvP2POnly.Addr().String() && c.RelayDisabled && !c.Reachable {
				sawDisabledP2POnly = true
			}
			if !isRelayRoute(c.Kind) && c.Reachable {
				sawDirect = true
			}
		}
		if sawRelay && sawDirect && sawDisabledP2POnly {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !st.Connected || st.Mode != ModeRelay || st.ActiveAddr != srvRelay.Addr().String() {
		t.Fatalf("expected active ModeRelay over %s, got mode=%s route=%s addr=%s",
			srvRelay.Addr().String(), st.Mode, st.ActiveRoute, st.ActiveAddr)
	}
	if !sawRelay || !sawDirect || !sawDisabledP2POnly {
		t.Fatalf("expected CandidateStats in ModeRelay to expose relay + reachable direct + disabled P2POnly (relay=%v direct=%v p2pOnly=%v), got %+v",
			sawRelay, sawDirect, sawDisabledP2POnly, st.CandidateStats)
	}
}

func TestPublicIPNeverClassifiedAsOverlayThroughVpnSplitRoutes(t *testing.T) {
	pubIP := net.ParseIP("198.51.100.99")
	pubV6 := net.ParseIP("2001:db8::1")
	pubAddr := &net.UDPAddr{IP: pubIP, Port: 3049}
	pubV6Addr := &net.UDPAddr{IP: pubV6, Port: 3049}

	snap := OverlaySnapshot{
		Interfaces: []OverlayInterface{
			{
				Name:  "tun0",
				Tag:   OverlayTagGeneric,
				IPv4s: []netip.Prefix{netip.MustParsePrefix("172.19.0.1/30")},
				Routes: []OverlayRouteEntry{
					{Prefix: netip.MustParsePrefix("198.51.100.0/24")},
					{Prefix: netip.MustParsePrefix("198.51.100.99/32"), IsHostRoute: true},
					{Prefix: netip.MustParsePrefix("2001:db8::/32")},
					{Prefix: netip.MustParsePrefix("10.2.0.0/24")},
				},
				AndroidNetHandle: 778899,
			},
		},
	}

	if snap.IsOverlayIP(pubIP) {
		t.Fatalf("public IPv4 %s must never match OverlaySnapshot even when VPN routes include its prefix", pubIP)
	}
	if snap.IsOverlayIP(pubV6) {
		t.Fatalf("public IPv6 %s must never match OverlaySnapshot even when VPN routes include its prefix", pubV6)
	}
	if !snap.IsOverlayIP(net.ParseIP("10.2.0.102")) {
		t.Fatalf("private overlay IP 10.2.0.102 should still match OverlaySnapshot")
	}

	if got := classifyDirectCandidateKindWithSnapshot(RouteP2PV4, pubAddr, nil, snap); got != RouteP2PV4 {
		t.Fatalf("expected public IPv4 classified as %s, got %s", RouteP2PV4, got)
	}
	if got := classifyDirectCandidateKindWithSnapshot(RouteOverlayV4, pubAddr, nil, snap); got != RouteP2PV4 {
		t.Fatalf("expected stale overlay-v4 on public IPv4 downgraded to %s, got %s", RouteP2PV4, got)
	}
	if got := classifyDirectCandidateKindWithSnapshot(RouteOverlayV6, pubV6Addr, nil, snap); got != RouteP2PV6 {
		t.Fatalf("expected stale overlay-v6 on global IPv6 downgraded to %s, got %s", RouteP2PV6, got)
	}

	pool := &overlayTransportPool{
		entries: []overlayInterfaceTransport{
			{iface: snap.Interfaces[0], ds: &dualStackTransport{}},
		},
	}
	if sc := overlayEntryMatchScore(snap.Interfaces[0], netip.MustParseAddr("198.51.100.99"), "v4"); sc != 0 {
		t.Fatalf("expected 0 overlay score for public IPv4, got %d", sc)
	}
	if tr := pool.transportForTarget(pubAddr, RouteOverlayV4); tr != nil {
		t.Fatalf("public IPv4 must never select overlay transport pool even with AndroidNetHandle")
	}
}

func TestFakeIPv6ProxyTunFilteredFromOverlayAndAndroidVpnHint(t *testing.T) {
	fakeV6 := net.ParseIP("fdfe:dcba:9876::1")
	if !isFakeIPRange(fakeV6) {
		t.Fatalf("expected %s detected as Fake-IPv6 range", fakeV6)
	}
	if isOverlayCandidateIP(fakeV6) {
		t.Fatalf("expected %s excluded from overlay candidate IPs", fakeV6)
	}
	if cls, _ := classifyOverlayAdapter("tun0", "Proxy TUN", true, nil, []netip.Prefix{netip.MustParsePrefix("fdfe:dcba:9876::1/126")}, nil, nil); cls != InterfaceClassExcluded {
		t.Fatalf("expected proxy IPv6 TUN excluded, got %q", cls)
	}
	if hints := NormalizeOverlayHintIPs([]string{"fdfe:dcba:9876::1", "10.2.0.66", "fd7a:115c:a1e0::5"}, 4); len(hints) != 2 || hints[0] != "10.2.0.66" || hints[1] != "fd7a:115c:a1e0::5" {
		t.Fatalf("expected NormalizeOverlayHintIPs to drop fdfe:dcba:9876::1, got %v", hints)
	}

	cands := buildPeerCandidates(&peerRecord{
		locals: []string{"[fdfe:dcba:9876::1]:50001", "[fd7a:115c:a1e0::5]:50002"},
	}, time.Now(), time.Minute)
	for _, c := range cands {
		if strings.Contains(c.Addr, "fdfe:dcba:9876::1") {
			t.Fatalf("Fake-IPv6 leaked into peer candidates: %+v", c)
		}
	}

	// SetAndroidVpnHintJson must preserve HasFakeIp and sanitizeVpnHintIPv6List must drop fdfe:dcba:9876::1.
	defer SetAndroidVpnHint(AndroidVpnHint{})
	if err := SetAndroidVpnHintJson(`{
		"networkHandle": 998877,
		"interfaceName": "tun0",
		"localIPv4s": ["198.18.0.1"],
		"localIPv6s": ["fdfe:dcba:9876::1"],
		"hasFakeIp": true
	}`); err != nil {
		t.Fatalf("SetAndroidVpnHintJson: %v", err)
	}
	vh := getAndroidVpnHint()
	if !vh.HasFakeIp {
		t.Fatalf("expected SetAndroidVpnHint to preserve HasFakeIp=true")
	}
	if len(vh.LocalIPv6s) != 0 {
		t.Fatalf("expected Fake-IPv6 stripped from AndroidVpnHint.LocalIPv6s, got %v", vh.LocalIPv6s)
	}
}
