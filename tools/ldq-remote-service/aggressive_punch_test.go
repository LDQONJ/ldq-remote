package tunnel

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPunchCoordPacketBackwardCompatAndPeerSig(t *testing.T) {
	roomTok := "room-punch-coord-secret"
	srvTok := "srv-coord-secret"
	clientFP := strings.Repeat("AA", 32)
	hostFP := strings.Repeat("BB", 32)

	base := ControlPacket{
		Type:      MsgPunchCoord,
		Room:      "coord-room",
		Role:      "client",
		Mode:      ModeP2P,
		CertFP:    clientFP,
		PeerFP:    hostFP,
		Timestamp: time.Now().UnixMilli(),
		Nonce:     NewNonceHex(),
	}
	withoutAgg := canonicalControlString(&base)

	withAgg := base
	withAgg.AggressivePunch = true
	withAgg.PunchID = "abc123def456"
	withAgg.PunchPlan = &AggressivePunchPlan{
		Action:     "easy_sym",
		PunchID:    "abc123def456",
		ClientNat:  NATEasySymInc,
		PublicIP:   "198.51.100.12",
		BasePort:   40000,
		StepDir:    1,
		PortSpan:   64,
		Round:      1,
		PortSeed:   12345,
		DurationMs: 2000,
	}

	if got := canonicalControlString(&withAgg); got != withoutAgg {
		t.Fatalf("expected legacy canonicalControlString unchanged:\nwant=%s\ngot =%s", withoutAgg, got)
	}

	SignControlPacket(&base, "ldq-server", srvTok)
	withAgg.Sig = base.Sig
	if !VerifyControlHMAC(&withAgg, "ldq-server", srvTok) {
		t.Fatalf("expected legacy server HMAC to verify when aggressive fields present")
	}

	SignPunchCoordPacket(&withAgg, roomTok)
	if !VerifyPunchCoordPacket(&withAgg, roomTok) {
		t.Fatalf("expected valid PeerSig on PunchCoord packet")
	}

	tamperedPort := withAgg
	tamperedPlan := *withAgg.PunchPlan
	tamperedPlan.BasePort = 40009
	tamperedPort.PunchPlan = &tamperedPlan
	if VerifyPunchCoordPacket(&tamperedPort, roomTok) {
		t.Fatalf("expected PeerSig rejection when BasePort is tampered")
	}

	tamperedIP := withAgg
	tamperedIPPlan := *withAgg.PunchPlan
	tamperedIPPlan.PublicIP = "203.0.113.99"
	tamperedIP.PunchPlan = &tamperedIPPlan
	if VerifyPunchCoordPacket(&tamperedIP, roomTok) {
		t.Fatalf("expected PeerSig rejection when PublicIP is tampered")
	}

	tamperedID := withAgg
	tamperedID.PunchID = "tampered-id"
	if VerifyPunchCoordPacket(&tamperedID, roomTok) {
		t.Fatalf("expected PeerSig rejection when PunchID is tampered")
	}

	tamperedPeer := withAgg
	tamperedPeer.PeerFP = strings.Repeat("CC", 32)
	if VerifyPunchCoordPacket(&tamperedPeer, roomTok) {
		t.Fatalf("expected PeerSig rejection when PeerFP is tampered")
	}
}

func TestNATDetectionClassification(t *testing.T) {
	cone := classifyNATObservations(
		[]*net.UDPAddr{
			{IP: net.IPv4(198, 51, 100, 10), Port: 51000},
			{IP: net.IPv4(198, 51, 100, 10), Port: 51000},
		},
		nil,
	)
	if cone.Kind != NATCone || cone.PublicIP != "198.51.100.10" || cone.BasePort != 51000 {
		t.Fatalf("expected NATCone, got %+v", cone)
	}

	easyInc := classifyNATObservations(
		[]*net.UDPAddr{
			{IP: net.IPv4(198, 51, 100, 10), Port: 42000},
			{IP: net.IPv4(198, 51, 100, 10), Port: 42001},
		},
		&net.UDPAddr{IP: net.IPv4(198, 51, 100, 10), Port: 42003},
	)
	if easyInc.Kind != NATEasySymInc || easyInc.StepDir != 1 {
		t.Fatalf("expected NATEasySymInc(+1), got %+v", easyInc)
	}

	easyDec := classifyNATObservations(
		[]*net.UDPAddr{
			{IP: net.IPv4(198, 51, 100, 10), Port: 42010},
			{IP: net.IPv4(198, 51, 100, 10), Port: 42009},
		},
		&net.UDPAddr{IP: net.IPv4(198, 51, 100, 10), Port: 42007},
	)
	if easyDec.Kind != NATEasySymDec || easyDec.StepDir != -1 {
		t.Fatalf("expected NATEasySymDec(-1), got %+v", easyDec)
	}

	hardSym := classifyNATObservations(
		[]*net.UDPAddr{
			{IP: net.IPv4(198, 51, 100, 10), Port: 42000},
			{IP: net.IPv4(198, 51, 100, 10), Port: 58321},
		},
		nil,
	)
	if hardSym.Kind != NATHardSym {
		t.Fatalf("expected NATHardSym, got %+v", hardSym)
	}

	unk := classifyNATObservations(
		[]*net.UDPAddr{{IP: net.IPv4(198, 51, 100, 10), Port: 42000}},
		nil,
	)
	if unk.Kind != NATUnknown {
		t.Fatalf("expected NATUnknown for <2 observations, got %+v", unk)
	}

	// Local mock RFC 5389 STUN Binding server verifying XOR-MAPPED-ADDRESS roundtrip.
	stunConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen mock STUN: %v", err)
	}
	defer stunConn.Close()

	go func() {
		buf := make([]byte, 512)
		for {
			n, raddr, rErr := stunConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if n < 20 || binary.BigEndian.Uint16(buf[0:2]) != 0x0001 || binary.BigEndian.Uint32(buf[4:8]) != stunMagicCookie {
				continue
			}
			ip4 := raddr.IP.To4()
			if ip4 == nil {
				continue
			}
			resp := make([]byte, 32)
			binary.BigEndian.PutUint16(resp[0:2], 0x0101) // Binding Success Response
			binary.BigEndian.PutUint16(resp[2:4], 12)     // Attribute length
			binary.BigEndian.PutUint32(resp[4:8], stunMagicCookie)
			copy(resp[8:20], buf[8:20])
			binary.BigEndian.PutUint16(resp[20:22], 0x0020) // XOR-MAPPED-ADDRESS
			binary.BigEndian.PutUint16(resp[22:24], 8)
			resp[24] = 0
			resp[25] = 0x01 // IPv4
			binary.BigEndian.PutUint16(resp[26:28], uint16(raddr.Port)^uint16(stunMagicCookie>>16))
			resp[28] = ip4[0] ^ byte((stunMagicCookie>>24)&0xff)
			resp[29] = ip4[1] ^ byte((stunMagicCookie>>16)&0xff)
			resp[30] = ip4[2] ^ byte((stunMagicCookie>>8)&0xff)
			resp[31] = ip4[3] ^ byte(stunMagicCookie&0xff)
			_, _ = stunConn.WriteToUDP(resp, raddr)
		}
	}()

	probeConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen STUN probe socket: %v", err)
	}
	defer probeConn.Close()
	wantLocal := probeConn.LocalAddr().(*net.UDPAddr)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	mapped, err := probeSTUNBindingAddr(ctx, probeConn, stunConn.LocalAddr().(*net.UDPAddr), time.Second)
	if err != nil {
		t.Fatalf("probeSTUNBindingAddr: %v", err)
	}
	if mapped.IP.To4() == nil || !mapped.IP.To4().Equal(wantLocal.IP.To4()) || mapped.Port != wantLocal.Port {
		t.Fatalf("STUN mapped mismatch: want %s got %s", wantLocal, mapped)
	}
}

func TestNATPMPMappingAndUPnPExternalCandidate(t *testing.T) {
	gwConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen mock NAT-PMP gateway: %v", err)
	}
	defer gwConn.Close()

	var renewCount int
	var mu sync.Mutex
	go func() {
		buf := make([]byte, 64)
		for {
			n, raddr, rErr := gwConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if n < 2 || buf[0] != natPMPVersion {
				continue
			}
			switch buf[1] {
			case natPMPOpExternalAddr:
				resp := make([]byte, 12)
				resp[0] = natPMPVersion
				resp[1] = 0x80 | natPMPOpExternalAddr
				binary.BigEndian.PutUint16(resp[2:4], 0)
				binary.BigEndian.PutUint32(resp[4:8], 100)
				copy(resp[8:12], net.IPv4(198, 51, 100, 42).To4())
				_, _ = gwConn.WriteToUDP(resp, raddr)
			case natPMPOpMapUDP:
				if n < 12 {
					continue
				}
				intPort := binary.BigEndian.Uint16(buf[4:6])
				lease := binary.BigEndian.Uint32(buf[8:12])
				resp := make([]byte, 16)
				resp[0] = natPMPVersion
				resp[1] = 0x80 | natPMPOpMapUDP
				binary.BigEndian.PutUint16(resp[2:4], 0)
				binary.BigEndian.PutUint32(resp[4:8], 101)
				binary.BigEndian.PutUint16(resp[8:10], intPort)
				if lease == 0 {
					binary.BigEndian.PutUint16(resp[10:12], 0)
					binary.BigEndian.PutUint32(resp[12:16], 0)
				} else {
					mu.Lock()
					renewCount++
					mu.Unlock()
					binary.BigEndian.PutUint16(resp[10:12], 41234)
					binary.BigEndian.PutUint32(resp[12:16], 3600)
				}
				_, _ = gwConn.WriteToUDP(resp, raddr)
			}
		}
	}()

	mapping, err := setupNATPMPMappingWithGateway(
		"127.0.0.1",
		gwConn.LocalAddr().String(),
		"127.0.0.1",
		55123,
		600,
	)
	if err != nil {
		t.Fatalf("setupNATPMPMappingWithGateway: %v", err)
	}
	if mapping.ExternalAddr() != "198.51.100.42:41234" {
		t.Fatalf("unexpected NAT-PMP ExternalAddr: %q", mapping.ExternalAddr())
	}
	if err := mapping.Renew(); err != nil {
		t.Fatalf("mapping.Renew: %v", err)
	}
	if err := mapping.Close(); err != nil {
		t.Fatalf("mapping.Close: %v", err)
	}
	mu.Lock()
	rc := renewCount
	mu.Unlock()
	if rc < 2 {
		t.Fatalf("expected >=2 map grants (initial + renew), got %d", rc)
	}

	cands := buildPeerCandidates(&peerRecord{
		locals: []string{"192.168.1.50:55123", mapping.ExternalAddr()},
	}, time.Now(), 60*time.Second)
	var sawPublicV4, sawLanV4 bool
	for _, c := range cands {
		if c.Kind == RouteP2PV4 && c.Addr == "198.51.100.42:41234" {
			sawPublicV4 = true
		}
		if c.Kind == RouteLanV4 && c.Addr == "192.168.1.50:55123" {
			sawLanV4 = true
		}
	}
	if !sawPublicV4 || !sawLanV4 {
		t.Fatalf("expected both external RouteP2PV4 and internal RouteLanV4 in buildPeerCandidates, got %+v", cands)
	}
}

func startLoopbackEchoServer(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				_, _ = io.Copy(nc, nc)
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func verifyEchoOverLocalPort(t *testing.T, port int, msg string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local forward port %d: %v", port, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte(msg)); err != nil {
		t.Fatalf("write echo: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(buf) != msg {
		t.Fatalf("echo mismatch: want %q got %q", msg, string(buf))
	}
}

func TestAggressivePunchThroughSimulatedSymmetricNATOnP2POnlyServer(t *testing.T) {
	srvToken := "p2p-sym-srv-secret"
	roomToken := "p2p-sym-room-secret"
	room := "p2p-sym-room"

	srv, err := StartServer(ServerConfig{
		ListenAddr:      "127.0.0.1:0",
		ProbeListenAddr: "127.0.0.1:0",
		Token:           srvToken,
		DisableRelay:    true,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startLoopbackEchoServer(t)
	defer stopEcho()

	// P_host: Port-Restricted Cone proxy in front of HostService's server registration & inbound checks.
	// Strips Host's LocalAddrs from MsgRegister so the client only hears P_host's WAN addr on signaling,
	// and drops any inbound UDP datagram from an un-punched client port.
	pHostIn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen P_host_in: %v", err)
	}
	defer pHostIn.Close()
	pHostWan, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen P_host_wan: %v", err)
	}
	defer pHostWan.Close()

	srvMainAddr := normalizeUDPAddr(srv.Addr())
	srvProbeAddr, err := net.ResolveUDPAddr("udp4", srv.ProbeAddrV4())
	if err != nil {
		t.Fatalf("resolve server probe addr: %v", err)
	}

	var pHostMu sync.Mutex
	var hostRealAddr *net.UDPAddr
	openedPinholes := make(map[string]bool)

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostIn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			pHostMu.Lock()
			hostRealAddr = copyUDPAddr(norm)
			pHostMu.Unlock()

			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil {
					if (pkt.Type == MsgPunchPing || pkt.Type == MsgPunchPong) && pkt.Mode != ModeRelay {
						// Ignore stray self/local peer probes hitting pHostIn ephemeral port.
						continue
					}
					if pkt.Type == MsgRegister {
						pkt.LocalAddrs = nil
						SignControlPacket(&pkt, "ldq-server", srvToken)
						if raw, eErr := encodeControlPacket(pkt); eErr == nil {
							_, _ = pHostWan.WriteToUDP(raw, srvMainAddr)
						}
						continue
					}
				}
			}
			_, _ = pHostWan.WriteToUDP(buf[:n], srvMainAddr)
		}
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostWan.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			fromServer := sameUDPAddrString(norm.String(), srvMainAddr.String())

			pHostMu.Lock()
			dst := copyUDPAddr(hostRealAddr)
			allowed := fromServer || openedPinholes[norm.String()]
			pHostMu.Unlock()
			if dst == nil || !allowed {
				continue
			}
			_, _ = pHostIn.WriteToUDP(buf[:n], dst)
		}
	}()

	useUPnPF := false
	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		ServerAddr:          pHostIn.LocalAddr().String(),
		Room:                room,
		Token:               roomToken,
		ServerToken:         srvToken,
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          false,
		UseUPnP:             useUPnPF,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	regDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(regDeadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		regOK := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if regOK {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Helper building an isolated Symmetric NAT signaling proxy per subtest.
	startSymNATProxy := func() (srvProxyAddr, probeProxyAddr string, stopFn func()) {
		pSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen pSrv: %v", err)
		}
		pSrvProbe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen pSrvProbe: %v", err)
		}
		// Distinct upstream socket simulates Symmetric NAT: server learns natUp port, NEVER client's P2P socket.
		natUp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen natUp: %v", err)
		}

		var proxyMu sync.Mutex
		var clientMainAddr *net.UDPAddr
		seenExtraPorts := make(map[int]int)
		extraIdx := 0

		classifyObsForPort := func(port int) string {
			proxyMu.Lock()
			defer proxyMu.Unlock()
			mainPort := 0
			if clientMainAddr != nil {
				mainPort = clientMainAddr.Port
			}
			if port == mainPort || mainPort == 0 {
				return "127.0.0.1:20010"
			}
			idx, ok := seenExtraPorts[port]
			if !ok {
				extraIdx++
				idx = extraIdx
				seenExtraPorts[port] = idx
			}
			if idx == 1 {
				// First extra socket (NAT step check): 20012 => diff = +1 over pSrvProbe's 20011.
				return "127.0.0.1:20012"
			}
			// Subsequent sockets (runAggressivePunchPool firstConn): simulates port-2 before next +2 step!
			return fmt.Sprintf("127.0.0.1:%d", port-2)
		}

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := pSrv.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if !isControlPacket(buf[:n]) {
					continue
				}
				pkt, dErr := decodeControlPacket(buf[:n])
				if dErr != nil {
					continue
				}
				switch pkt.Type {
				case MsgJoin:
					proxyMu.Lock()
					clientMainAddr = copyUDPAddr(norm)
					proxyMu.Unlock()
					pkt.LocalAddrs = nil
					SignControlPacket(&pkt, "ldq-server", srvToken)
					if raw, eErr := encodeControlPacket(pkt); eErr == nil {
						_, _ = natUp.WriteToUDP(raw, srvMainAddr)
					}
				case MsgNatProbe:
					resp := ControlPacket{
						Type:        MsgNatProbeResp,
						Room:        pkt.Room,
						Observed:    classifyObsForPort(norm.Port),
						ServerAddrs: []string{pSrvProbe.LocalAddr().String()},
						Seq:         pkt.Seq,
						SentNs:      pkt.SentNs,
					}
					SignControlPacket(&resp, "ldq-server", srvToken)
					if raw, eErr := encodeControlPacket(resp); eErr == nil {
						_, _ = pSrv.WriteToUDP(raw, norm)
					}
				case MsgPunchCoord:
					_, _ = natUp.WriteToUDP(buf[:n], srvMainAddr)
				}
			}
		}()

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := pSrvProbe.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if !isControlPacket(buf[:n]) {
					continue
				}
				pkt, dErr := decodeControlPacket(buf[:n])
				if dErr != nil || pkt.Type != MsgNatProbe {
					continue
				}
				_ = srvProbeAddr
				proxyMu.Lock()
				isMainSock := clientMainAddr != nil && norm.Port == clientMainAddr.Port
				proxyMu.Unlock()
				obs := "127.0.0.1:20011"
				if !isMainSock {
					obs = classifyObsForPort(norm.Port)
				}
				resp := ControlPacket{
					Type:     MsgNatProbeResp,
					Room:     pkt.Room,
					Observed: obs,
					Seq:      pkt.Seq,
					SentNs:   pkt.SentNs,
				}
				SignControlPacket(&resp, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(resp); eErr == nil {
					_, _ = pSrvProbe.WriteToUDP(raw, norm)
				}
			}
		}()

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := natUp.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if norm == nil || !sameUDPAddrString(norm.String(), srvMainAddr.String()) {
					// Strict Symmetric NAT: reject inbound datagrams from peers other than srvMainAddr.
					continue
				}
				proxyMu.Lock()
				dst := copyUDPAddr(clientMainAddr)
				proxyMu.Unlock()
				if dst == nil {
					continue
				}
				if isControlPacket(buf[:n]) {
					if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil && (pkt.Type == MsgRegistered || pkt.Type == MsgPeerInfo) {
						pkt.Observed = "127.0.0.1:20010"
						SignControlPacket(&pkt, "ldq-server", srvToken)
						if raw, eErr := encodeControlPacket(pkt); eErr == nil {
							_, _ = pSrv.WriteToUDP(raw, dst)
						}
						continue
					}
				}
				_, _ = pSrv.WriteToUDP(buf[:n], dst)
			}
		}()

		return pSrv.LocalAddr().String(), pSrvProbe.LocalAddr().String(), func() {
			_ = pSrv.Close()
			_ = pSrvProbe.Close()
			_ = natUp.Close()
		}
	}

	// Subtest A: AggressivePunch = false MUST fail through Symmetric NAT + Port-Restricted firewall.
	pSrvA, _, stopProxyA := startSymNATProxy()
	defer stopProxyA()
	cliDirA := t.TempDir()
	_, errA := StartClient(ctx, ClientConfig{
		ServerAddr:         pSrvA,
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		AggressivePunch:    false,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDirA,
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       700 * time.Millisecond,
		DialTimeout:        800 * time.Millisecond,
		MaxTotalTimeout:    2200 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	if errA == nil {
		t.Fatalf("expected P2P connection to FAIL when AggressivePunch=false under Symmetric NAT")
	}

	// Subtest B: Controller enables AggressivePunch = true (same unmodified HostService, same -p2p-only server).
	pSrvB, _, stopProxyB := startSymNATProxy()
	defer stopProxyB()
	cliDirB := t.TempDir()
	sessB, errB := StartClient(ctx, ClientConfig{
		ServerAddr:         pSrvB,
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		AggressivePunch:    true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDirB,
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       1200 * time.Millisecond,
		DialTimeout:        3000 * time.Millisecond,
		MaxTotalTimeout:    8000 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	if errB != nil {
		t.Fatalf("expected AggressivePunch=true to establish P2P through Symmetric NAT, got err: %v", errB)
	}
	defer sessB.Close()

	stB := sessB.Status()
	if stB.Mode != ModeP2P || isRelayRoute(stB.ActiveRoute) {
		t.Fatalf("expected direct P2P session, got mode=%s route=%s", stB.Mode, stB.ActiveRoute)
	}
	verifyEchoOverLocalPort(t, sessB.LocalPort(), "aggressive-symmetric-p2p-ok")
}

func TestAggressiveBackgroundUpgradeOverRelayWithPrePunchedHandover(t *testing.T) {
	srvToken := "legacy-relay-srv-secret"
	roomToken := "legacy-relay-room-secret"
	room := "agg-upgrade-room"

	srv, err := StartServer(ServerConfig{
		ListenAddr:   "127.0.0.1:0",
		Token:        srvToken,
		DisableRelay: false,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	// Legacy relay server proxy: strips/drops every MsgPunchCoord UDP control packet,
	// forcing background coordination over QUIC streamTypePunchCoord inside the live relay tunnel.
	legacySrvProxy, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen legacySrvProxy: %v", err)
	}
	defer legacySrvProxy.Close()

	srvMain := normalizeUDPAddr(srv.Addr())
	var upMu sync.Mutex
	upConns := make(map[string]*net.UDPConn)

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := legacySrvProxy.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil && pkt.Type == MsgPunchCoord {
					// Simulate legacy server dropping unknown MsgPunchCoord packets.
					continue
				}
			}
			k := norm.String()
			upMu.Lock()
			up := upConns[k]
			if up == nil {
				var cErr error
				up, cErr = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
				if cErr != nil {
					upMu.Unlock()
					continue
				}
				upConns[k] = up
				dstClient := copyUDPAddr(norm)
				go func(uc *net.UDPConn, dst *net.UDPAddr) {
					rbuf := make([]byte, 4096)
					for {
						rn, rRemote, urErr := uc.ReadFromUDP(rbuf)
						if urErr != nil {
							return
						}
						rnorm := normalizeUDPAddr(rRemote)
						if rnorm == nil || !sameUDPAddrString(rnorm.String(), srvMain.String()) {
							continue
						}
						_, _ = legacySrvProxy.WriteToUDP(rbuf[:rn], dst)
					}
				}(up, dstClient)
			}
			upMu.Unlock()
			_, _ = up.WriteToUDP(buf[:n], srvMain)
		}
	}()
	defer func() {
		upMu.Lock()
		for _, c := range upConns {
			_ = c.Close()
		}
		upMu.Unlock()
	}()

	echoAddr, stopEcho := startLoopbackEchoServer(t)
	defer stopEcho()

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		ServerAddr:          legacySrvProxy.LocalAddr().String(),
		Room:                room,
		Token:               roomToken,
		ServerToken:         srvToken,
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          false,
		UseUPnP:             false,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	defer clearPrePunchedSocket(room, host.Fingerprint())

	regDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(regDeadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		regOK := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if regOK {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	cliDir := t.TempDir()
	sess1, err := StartClient(ctx, ClientConfig{
		ServerAddr:         legacySrvProxy.LocalAddr().String(),
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		PreferredRoute:     RouteRelayV4,
		AllowRelayFallback: true,
		AggressivePunch:    true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDir,
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       1000 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	if err != nil {
		t.Fatalf("StartClient #1 (relay): %v", err)
	}
	defer sess1.Close()

	st1 := sess1.Status()
	if st1.Mode != ModeRelay || !isRelayRoute(st1.ActiveRoute) {
		t.Fatalf("expected initial relay session, got mode=%s route=%s", st1.Mode, st1.ActiveRoute)
	}

	// Trigger immediate aggressive background upgrade cycle instead of waiting full initial delay.
	sess1.SetAggressivePunch(true)

	upgradeDeadline := time.Now().Add(10 * time.Second)
	var recRoute, recAddr string
	for time.Now().Before(upgradeDeadline) {
		cur := sess1.Status()
		if cur.SuggestSwitch && !isRelayRoute(cur.RecommendedRoute) && cur.RecommendedAddr != "" && hasPrePunchedSocket(room, host.Fingerprint()) {
			recRoute = cur.RecommendedRoute
			recAddr = cur.RecommendedAddr
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if recRoute == "" || recAddr == "" {
		t.Fatalf("background aggressive upgrade did not park a direct socket in time (last=%+v parked=%v)",
			sess1.Status(), hasPrePunchedSocket(room, host.Fingerprint()))
	}

	// Close relay session (mirroring make-before-break teardown) and reconnect with NO server & NO LAN discovery:
	// ONLY pre-punched socket handover (takePrePunchedSocket + finishPrePunchedSession) can succeed.
	_ = sess1.Close()

	sess2, err := StartClient(ctx, ClientConfig{
		ServerAddr:         "",
		Room:               room,
		Token:              roomToken,
		Mode:               ModeP2P,
		PreferredRoute:     recRoute,
		PreferredAddr:      recAddr,
		AllowRelayFallback: false,
		AggressivePunch:    true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDir,
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       1200 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	if err != nil {
		t.Fatalf("StartClient #2 (pre-punched handover with empty ServerAddr): %v", err)
	}
	defer sess2.Close()

	if hasPrePunchedSocket(room, host.Fingerprint()) {
		t.Fatalf("expected parked pre-punched socket to be consumed by StartClient #2")
	}
	st2 := sess2.Status()
	if st2.Mode != ModeP2P || isRelayRoute(st2.ActiveRoute) {
		t.Fatalf("expected direct P2P session after handover, got mode=%s route=%s", st2.Mode, st2.ActiveRoute)
	}
	verifyEchoOverLocalPort(t, sess2.LocalPort(), "pre-punched-handover-p2p-ok")
}

func TestHostSymmetricNATWithConeClientOnP2POnlyServer(t *testing.T) {
	srvToken := "p2p-hostsym-srv-secret"
	roomToken := "p2p-hostsym-room-secret"
	room := "p2p-hostsym-room"

	srv, err := StartServer(ServerConfig{
		ListenAddr:      "127.0.0.1:0",
		ProbeListenAddr: "127.0.0.1:0",
		Token:           srvToken,
		DisableRelay:    true,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startLoopbackEchoServer(t)
	defer stopEcho()

	// Build a controlled 560-port table (matching a single hard_sym scan span) so Host's real pool
	// sockets intersect Client's shuffled reverse scan 100% deterministically under -race -count=3.
	customPorts := make([]uint16, 0, 560)
	for p := 38000; p < 38560; p++ {
		customPorts = append(customPorts, uint16(p))
	}
	rng := rand.New(rand.NewSource(20261202))
	rng.Shuffle(len(customPorts), func(i, j int) {
		customPorts[i], customPorts[j] = customPorts[j], customPorts[i]
	})
	var portCursorMu sync.Mutex
	portCursor := 0
	testHardSymPortTable = func() []uint16 {
		return customPorts
	}
	testOpenHostPoolSocket = func(bindIP string, target *net.UDPAddr) (*net.UDPConn, error) {
		for tries := 0; tries < len(customPorts); tries++ {
			portCursorMu.Lock()
			p := customPorts[portCursor%len(customPorts)]
			portCursor++
			portCursorMu.Unlock()
			c, lErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(p)})
			if lErr == nil {
				return c, nil
			}
		}
		return openProbeUDPSocket(bindIP, target)
	}
	defer func() {
		testHardSymPortTable = nil
		testOpenHostPoolSocket = nil
	}()

	srvMainAddr := normalizeUDPAddr(srv.Addr())

	// Host-side Hard Symmetric NAT proxy:
	//   - pHostSig sees Host's signaling traffic and answers MsgNatProbe with 127.0.0.1:21010 + pHostSigProbe.
	//   - pHostSigProbe answers MsgNatProbe with 127.0.0.1:21120 (|diff| = 110 > 24 => NATHardSym).
	//   - pHostWanUp strips LocalAddrs and only forwards packets back from srvMainAddr (blocks direct P2P probes).
	pHostSig, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen pHostSig: %v", err)
	}
	defer pHostSig.Close()
	pHostSigProbe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen pHostSigProbe: %v", err)
	}
	defer pHostSigProbe.Close()
	pHostWanUp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen pHostWanUp: %v", err)
	}
	defer pHostWanUp.Close()

	var pHostMu sync.Mutex
	var hostMainAddr *net.UDPAddr

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostSig.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			if !isControlPacket(buf[:n]) {
				continue
			}
			pkt, dErr := decodeControlPacket(buf[:n])
			if dErr != nil {
				continue
			}
			if (pkt.Type == MsgPunchPing || pkt.Type == MsgPunchPong) && pkt.Mode != ModeRelay {
				continue
			}
			switch pkt.Type {
			case MsgRegister:
				pHostMu.Lock()
				hostMainAddr = copyUDPAddr(norm)
				pHostMu.Unlock()
				pkt.LocalAddrs = nil
				SignControlPacket(&pkt, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(pkt); eErr == nil {
					_, _ = pHostWanUp.WriteToUDP(raw, srvMainAddr)
				}
			case MsgNatProbe:
				resp := ControlPacket{
					Type:        MsgNatProbeResp,
					Room:        pkt.Room,
					Observed:    "127.0.0.1:21010",
					ServerAddrs: []string{pHostSigProbe.LocalAddr().String()},
					Seq:         pkt.Seq,
					SentNs:      pkt.SentNs,
				}
				SignControlPacket(&resp, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(resp); eErr == nil {
					_, _ = pHostSig.WriteToUDP(raw, norm)
				}
			default:
				_, _ = pHostWanUp.WriteToUDP(buf[:n], srvMainAddr)
			}
		}
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostSigProbe.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			if !isControlPacket(buf[:n]) {
				continue
			}
			pkt, dErr := decodeControlPacket(buf[:n])
			if dErr != nil || pkt.Type != MsgNatProbe {
				continue
			}
			resp := ControlPacket{
				Type:     MsgNatProbeResp,
				Room:     pkt.Room,
				Observed: "127.0.0.1:21120",
				Seq:      pkt.Seq,
				SentNs:   pkt.SentNs,
			}
			SignControlPacket(&resp, "ldq-server", srvToken)
			if raw, eErr := encodeControlPacket(resp); eErr == nil {
				_, _ = pHostSigProbe.WriteToUDP(raw, norm)
			}
		}
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostWanUp.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			if norm == nil || !sameUDPAddrString(norm.String(), srvMainAddr.String()) {
				continue
			}
			pHostMu.Lock()
			dst := copyUDPAddr(hostMainAddr)
			pHostMu.Unlock()
			if dst == nil {
				continue
			}
			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil && pkt.Type == MsgRegistered {
					pkt.Observed = "127.0.0.1:21010"
					SignControlPacket(&pkt, "ldq-server", srvToken)
					if raw, eErr := encodeControlPacket(pkt); eErr == nil {
						_, _ = pHostSig.WriteToUDP(raw, dst)
					}
					continue
				}
			}
			_, _ = pHostSig.WriteToUDP(buf[:n], dst)
		}
	}()

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		ServerAddr:          pHostSig.LocalAddr().String(),
		Room:                room,
		Token:               roomToken,
		ServerToken:         srvToken,
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          false,
		UseUPnP:             false,
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	regDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(regDeadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		regOK := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if regOK {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Idle host MUST NOT proactively run STUN/NAT probes before a client triggers punching.
	time.Sleep(300 * time.Millisecond)
	host.hostNatMu.Lock()
	idleKind := host.hostNatResult.Kind
	host.hostNatMu.Unlock()
	if idleKind != "" {
		t.Fatalf("expected HostService NOT to prewarm NAT proactively while idle, got %q", idleKind)
	}

	// Client-side Port-Restricted Cone NAT simulator:
	//   - pCliSig / pCliSigProbe report pCliCone's fixed external port (+ optional delta to simulate HardSym probes).
	//   - pCliCone STRICTLY DROPS all uninvited inbound Host packets so the only way Host's
	//     runHostPunchPool wins is when Client's reverse scan hits one of Host's pool sockets.
	startConeClientProxy := func(probePortDelta int) (cliSrvAddr string, droppedUninvited *atomic.Int64, stopFn func()) {
		pCliSig, cErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if cErr != nil {
			t.Fatalf("listen pCliSig: %v", cErr)
		}
		pCliSigProbe, cErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if cErr != nil {
			t.Fatalf("listen pCliSigProbe: %v", cErr)
		}
		var pCliCone *net.UDPConn
		for tryPort := 28900; tryPort < 28950; tryPort++ {
			if c, lErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: tryPort}); lErr == nil {
				pCliCone = c
				break
			}
		}
		if pCliCone == nil {
			pCliCone, cErr = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if cErr != nil {
				t.Fatalf("listen pCliCone: %v", cErr)
			}
		}
		cliSigUp, cErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if cErr != nil {
			t.Fatalf("listen cliSigUp: %v", cErr)
		}

		coneUA := normalizeUDPAddr(pCliCone.LocalAddr().(*net.UDPAddr))
		coneExtAddr := coneUA.String()
		probeObsAddr := coneExtAddr
		if probePortDelta != 0 {
			probeObsAddr = fmt.Sprintf("%s:%d", coneUA.IP.String(), coneUA.Port+probePortDelta)
		}
		dropped := &atomic.Int64{}

		var cliMu sync.Mutex
		var clientMainAddr *net.UDPAddr

		go func() {
			buf := make([]byte, 4096)
			for {
				_, _, rErr := pCliCone.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				dropped.Add(1)
			}
		}()

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := pCliSig.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if !isControlPacket(buf[:n]) {
					continue
				}
				pkt, dErr := decodeControlPacket(buf[:n])
				if dErr != nil {
					continue
				}
				switch pkt.Type {
				case MsgJoin:
					cliMu.Lock()
					clientMainAddr = copyUDPAddr(norm)
					cliMu.Unlock()
					pkt.LocalAddrs = nil
					SignControlPacket(&pkt, "ldq-server", srvToken)
					if raw, eErr := encodeControlPacket(pkt); eErr == nil {
						_, _ = cliSigUp.WriteToUDP(raw, srvMainAddr)
					}
				case MsgNatProbe:
					resp := ControlPacket{
						Type:        MsgNatProbeResp,
						Room:        pkt.Room,
						Observed:    coneExtAddr,
						ServerAddrs: []string{pCliSigProbe.LocalAddr().String()},
						Seq:         pkt.Seq,
						SentNs:      pkt.SentNs,
					}
					SignControlPacket(&resp, "ldq-server", srvToken)
					if raw, eErr := encodeControlPacket(resp); eErr == nil {
						_, _ = pCliSig.WriteToUDP(raw, norm)
					}
				case MsgPunchCoord:
					_, _ = cliSigUp.WriteToUDP(buf[:n], srvMainAddr)
				}
			}
		}()

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := pCliSigProbe.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if !isControlPacket(buf[:n]) {
					continue
				}
				pkt, dErr := decodeControlPacket(buf[:n])
				if dErr != nil || pkt.Type != MsgNatProbe {
					continue
				}
				resp := ControlPacket{
					Type:     MsgNatProbeResp,
					Room:     pkt.Room,
					Observed: probeObsAddr,
					Seq:      pkt.Seq,
					SentNs:   pkt.SentNs,
				}
				SignControlPacket(&resp, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(resp); eErr == nil {
					_, _ = pCliSigProbe.WriteToUDP(raw, norm)
				}
			}
		}()

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := cliSigUp.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if norm == nil || !sameUDPAddrString(norm.String(), srvMainAddr.String()) {
					continue
				}
				cliMu.Lock()
				dst := copyUDPAddr(clientMainAddr)
				cliMu.Unlock()
				if dst == nil {
					continue
				}
				if isControlPacket(buf[:n]) {
					if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil && (pkt.Type == MsgRegistered || pkt.Type == MsgPeerInfo) {
						pkt.Observed = coneExtAddr
						SignControlPacket(&pkt, "ldq-server", srvToken)
						if raw, eErr := encodeControlPacket(pkt); eErr == nil {
							_, _ = pCliSig.WriteToUDP(raw, dst)
						}
						continue
					}
				}
				_, _ = pCliSig.WriteToUDP(buf[:n], dst)
			}
		}()

		return pCliSig.LocalAddr().String(), dropped, func() {
			_ = pCliSig.Close()
			_ = pCliSigProbe.Close()
			_ = pCliCone.Close()
			_ = cliSigUp.Close()
		}
	}

	// Subtest A: AggressivePunch = false MUST fail through Host Hard Symmetric NAT + Client Cone NAT.
	cliSrvA, _, stopCliA := startConeClientProxy(0)
	defer stopCliA()
	cliDirA := t.TempDir()
	if _, errA := StartClient(ctx, ClientConfig{
		ServerAddr:         cliSrvA,
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		AggressivePunch:    false,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDirA,
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       600 * time.Millisecond,
		DialTimeout:        700 * time.Millisecond,
		MaxTotalTimeout:    2000 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	}); errA == nil {
		t.Fatalf("expected P2P connection to FAIL when AggressivePunch=false with Host Symmetric NAT")
	}

	// Subtest B: AggressivePunch = true discovers Host NAT=hard_sym, runs bidirectional host_pool + reverse scan, and connects!
	cliSrvB, droppedB, stopCliB := startConeClientProxy(0)
	defer stopCliB()
	cliDirB := t.TempDir()
	sessB, errB := StartClient(ctx, ClientConfig{
		ServerAddr:         cliSrvB,
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		AggressivePunch:    true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDirB,
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       900 * time.Millisecond,
		DialTimeout:        2500 * time.Millisecond,
		MaxTotalTimeout:    8000 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	if errB != nil {
		t.Fatalf("expected AggressivePunch=true to punch through Host Hard Symmetric NAT, got err: %v", errB)
	}
	defer sessB.Close()

	stB := sessB.Status()
	if stB.Mode != ModeP2P || isRelayRoute(stB.ActiveRoute) {
		t.Fatalf("expected direct P2P session, got mode=%s route=%s", stB.Mode, stB.ActiveRoute)
	}
	if droppedB.Load() == 0 {
		t.Fatalf("expected strict Port-Restricted Cone proxy to drop uninvited Host probes")
	}
	verifyEchoOverLocalPort(t, sessB.LocalPort(), "host-symmetric-cone-client-p2p-ok")

	// Subtest C: Even when Client's own probes trigger HardSym classification (narrow-band CGNAT drift),
	// P2P-only mode MUST still attempt host_pool when Host is HardSym instead of skipping it.
	cliSrvC, droppedC, stopCliC := startConeClientProxy(110)
	defer stopCliC()
	cliDirC := t.TempDir()
	sessC, errC := StartClient(ctx, ClientConfig{
		ServerAddr:         cliSrvC,
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		AggressivePunch:    true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDirC,
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       900 * time.Millisecond,
		DialTimeout:        2500 * time.Millisecond,
		MaxTotalTimeout:    8000 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	if errC != nil {
		t.Fatalf("expected AggressivePunch=true to retain host_pool even when clientNAT=hard_sym, got err: %v", errC)
	}
	defer sessC.Close()
	if droppedC.Load() == 0 {
		t.Fatalf("expected strict proxy drops on Subtest C")
	}
	verifyEchoOverLocalPort(t, sessC.LocalPort(), "host-symmetric-client-hardsym-fallback-ok")

	// Subtest D: Stale easy_inc host prediction where reverse_easy AND host_pool rounds 1..2 miss
	// MUST invalidate host's stale easy_inc cache on escalation and succeed in host_pool round 3.
	var missPoolCalls atomic.Int32
	origPoolOpen := testOpenHostPoolSocket
	missPortCursor := 45000
	testOpenHostPoolSocket = func(bindIP string, target *net.UDPAddr) (*net.UDPConn, error) {
		n := missPoolCalls.Add(1)
		if n <= 2*aggressiveHostPoolMaxSize {
			for attempt := 0; attempt < 200; attempt++ {
				portCursorMu.Lock()
				p := missPortCursor
				missPortCursor++
				if missPortCursor > 60000 {
					missPortCursor = 45000
				}
				portCursorMu.Unlock()
				if c, lErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p}); lErr == nil {
					return c, nil
				}
			}
		}
		return origPoolOpen(bindIP, target)
	}
	defer func() {
		testOpenHostPoolSocket = origPoolOpen
	}()

	host.hostNatMu.Lock()
	host.hostNatResult = NATDetectionResult{
		Kind:     NATEasySymInc,
		PublicIP: "127.0.0.1",
		BasePort: 19999,
		StepDir:  1,
	}
	host.hostNatUpdatedAt = time.Now().Add(-6 * time.Second)
	host.hostNatMu.Unlock()

	cliSrvD, droppedD, stopCliD := startConeClientProxy(0)
	defer stopCliD()
	cliDirD := t.TempDir()
	sessD, errD := StartClient(ctx, ClientConfig{
		ServerAddr:         cliSrvD,
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		AggressivePunch:    true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDirD,
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       700 * time.Millisecond,
		DialTimeout:        3000 * time.Millisecond,
		MaxTotalTimeout:    14000 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	if errD != nil {
		t.Fatalf("expected stale easy_inc + round 1..2 miss to recover in host_pool round 3, got err: %v (poolCalls=%d)", errD, missPoolCalls.Load())
	}
	defer sessD.Close()
	if droppedD.Load() == 0 {
		t.Fatalf("expected strict proxy drops on Subtest D")
	}
	if calls := missPoolCalls.Load(); calls <= 2*aggressiveHostPoolMaxSize {
		t.Fatalf("expected round 3 host_pool sockets after round 1..2 miss, got poolCalls=%d", calls)
	}
	verifyEchoOverLocalPort(t, sessD.LocalPort(), "host-stale-easy-round3-recovery-ok")
	host.hostNatMu.Lock()
	refreshedKind := host.hostNatResult.Kind
	host.hostNatMu.Unlock()
	if refreshedKind != NATHardSym {
		t.Fatalf("expected stale easy_inc host cache to refresh to hard_sym on host_pool escalation, got %q", refreshedKind)
	}
}

func TestConcurrencyFixesPrePunchExpiryAndDualStackReplace(t *testing.T) {
	t.Run("PrePunchExpiryVsTake", func(t *testing.T) {
		origTTL := prePunchedTTL
		prePunchedTTL = 12 * time.Millisecond
		defer func() { prePunchedTTL = origTTL }()

		room := "expiry-race-room"
		hostFP := strings.Repeat("AB", 32)
		sinkAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}
		defer clearPrePunchedSocket(room, hostFP)

		for i := 0; i < 40; i++ {
			c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if err != nil {
				t.Fatalf("ListenUDP: %v", err)
			}
			parkPrePunchedSocket(room, hostFP, c, sinkAddr, RouteP2PV4, "cli-fp", "tok", 1.5)
			time.Sleep(time.Duration(8+(i%8)) * time.Millisecond)

			gotConn, _, _, ok := takePrePunchedSocket(room, hostFP, "")
			if ok {
				if gotConn == nil {
					t.Fatalf("takePrePunchedSocket returned ok=true with nil conn")
				}
				// Give any racing expiry goroutine a moment to run, then confirm conn was NOT closed.
				time.Sleep(5 * time.Millisecond)
				if _, wErr := gotConn.WriteToUDP([]byte("ok"), sinkAddr); errors.Is(wErr, net.ErrClosed) {
					_ = gotConn.Close()
					t.Fatalf("iter %d: takePrePunchedSocket returned a socket closed by racing expiry timer", i)
				}
				_ = gotConn.Close()
			} else {
				clearPrePunchedSocket(room, hostFP)
			}
		}
	})

	t.Run("DualStackReplaceV4ConnConcurrent", func(t *testing.T) {
		ds, err := newDualStackTransport("127.0.0.1", true, false)
		if err != nil {
			t.Fatalf("newDualStackTransport: %v", err)
		}
		defer ds.close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ds.startControlLoops(ctx, func([]byte, *net.UDPAddr, string) {})

		dst := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}
		stopCh := make(chan struct{})
		var wg sync.WaitGroup
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for {
					select {
					case <-stopCh:
						return
					default:
					}
					_ = ds.hasV4()
					_ = ds.port4()
					_ = ds.boundV4Addr()
					_, _, _ = ds.forAddr(dst)
					if id%2 == 0 {
						_ = ds.writeControl(ControlPacket{Type: MsgPunchPing, Room: "race-ds"}, dst)
					}
					time.Sleep(time.Millisecond)
				}
			}(w)
		}

		for i := 0; i < 15; i++ {
			fresh, lErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if lErr != nil {
				t.Fatalf("ListenUDP swap %d: %v", i, lErr)
			}
			ds.replaceV4Conn(ctx, fresh, func([]byte, *net.UDPAddr, string) {})
			time.Sleep(2 * time.Millisecond)
		}
		close(stopCh)
		wg.Wait()
	})

	t.Run("UPnPMappingRenewConcurrentWithExternalAddr", func(t *testing.T) {
		gwConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen mock NAT-PMP gw: %v", err)
		}
		defer gwConn.Close()

		var portSeq atomic.Int32
		portSeq.Store(41000)

		go func() {
			buf := make([]byte, 64)
			for {
				n, remote, rErr := gwConn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				if n >= 2 && buf[0] == 0 && buf[1] == 0 {
					resp := []byte{0, 0x80, 0, 0, 0, 0, 0, 1, 198, 51, 100, 77}
					_, _ = gwConn.WriteToUDP(resp, remote)
				} else if n >= 12 && buf[0] == 0 && buf[1] == 1 {
					mapped := uint16(portSeq.Add(1))
					resp := make([]byte, 16)
					resp[0] = 0
					resp[1] = 0x81
					resp[7] = 1
					resp[8] = buf[4]
					resp[9] = buf[5]
					binary.BigEndian.PutUint16(resp[10:12], mapped)
					binary.BigEndian.PutUint32(resp[12:16], 600)
					_, _ = gwConn.WriteToUDP(resp, remote)
				}
			}
		}()

		m, err := setupNATPMPMappingWithGateway("127.0.0.1", gwConn.LocalAddr().String(), "127.0.0.1", 40000, 600)
		if err != nil {
			t.Fatalf("setupNATPMPMappingWithGateway: %v", err)
		}
		defer m.Close()

		stopCh := make(chan struct{})
		var wg sync.WaitGroup
		for r := 0; r < 2; r++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stopCh:
						return
					default:
					}
					ext := m.ExternalAddr()
					if ext == "" || !strings.HasPrefix(ext, "198.51.100.77:") {
						t.Errorf("unexpected external addr during renew: %q", ext)
						return
					}
					if m.ExternalPort() <= 0 {
						t.Errorf("expected positive external port")
						return
					}
					_, _, _, _ = m.Summary()
					time.Sleep(time.Millisecond)
				}
			}()
		}

		for i := 0; i < 20; i++ {
			if rErr := m.Renew(); rErr != nil {
				close(stopCh)
				wg.Wait()
				t.Fatalf("m.Renew iter %d: %v", i, rErr)
			}
			time.Sleep(time.Millisecond)
		}
		close(stopCh)
		wg.Wait()
	})
}

func TestAggressivePunchSlotPreemptsSamePeerAndProtectsOthers(t *testing.T) {
	h := &HostService{
		closeCh: make(chan struct{}),
	}
	ctx := context.Background()
	peerA := strings.Repeat("AA", 32)
	peerB := strings.Repeat("BB", 32)

	slotCtxA, relA, ok := h.acquireAggressivePunchSlot(ctx, peerA, true)
	if !ok || slotCtxA == nil {
		t.Fatalf("expected initial slot acquisition for peerA to succeed")
	}

	// Different peer must NOT preempt peerA's active round.
	if _, _, okB := h.acquireAggressivePunchSlot(ctx, peerB, true); okB {
		t.Fatalf("expected peerB acquisition to be rejected while peerA holds slot")
	}
	if slotCtxA.Err() != nil {
		t.Fatalf("expected peerA slot context to remain active after peerB rejection")
	}

	// Same peer sending a trailing/next round MUST cleanly cancel peerA's previous round once relA runs.
	go func() {
		<-slotCtxA.Done()
		time.Sleep(15 * time.Millisecond)
		relA()
	}()
	slotCtxA2, relA2, okA2 := h.acquireAggressivePunchSlot(ctx, peerA, true)
	if !okA2 || slotCtxA2 == nil {
		t.Fatalf("expected same-peer preemption to acquire fresh slot for round 2")
	}
	if slotCtxA.Err() == nil {
		t.Fatalf("expected previous round context for peerA to be cancelled on preemption")
	}
	relA2()
}

func TestQuerySingleSocketServerMappedRetriesAndSkipsLocalPort(t *testing.T) {
	srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP srvConn: %v", err)
	}
	defer srvConn.Close()

	srvSecret := "test-probe-sec"
	var seenProbes atomic.Int32
	go func() {
		buf := make([]byte, 2048)
		for {
			n, remote, rErr := srvConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if !isControlPacket(buf[:n]) {
				continue
			}
			pkt, decErr := decodeControlPacket(buf[:n])
			if decErr != nil || pkt.Type != MsgNatProbe {
				continue
			}
			// Drop the very first probe to prove retry recovers from cellular single-packet loss.
			if seenProbes.Add(1) == 1 {
				continue
			}
			resp := ControlPacket{
				Type:     MsgNatProbeResp,
				Room:     pkt.Room,
				Observed: "198.51.100.42:48955",
				Seq:      pkt.Seq,
				SentNs:   pkt.SentNs,
			}
			SignControlPacket(&resp, "ldq-server", srvSecret)
			if raw, eErr := encodeControlPacket(resp); eErr == nil {
				_, _ = srvConn.WriteToUDP(raw, remote)
			}
		}
	}()

	cliConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP cliConn: %v", err)
	}
	defer cliConn.Close()

	fp := strings.Repeat("AB", 32)
	obs := querySingleSocketServerMapped(
		context.Background(),
		cliConn,
		"retry-room",
		fp,
		srvSecret,
		srvConn.LocalAddr().(*net.UDPAddr),
	)
	if obs == nil || obs.String() != "198.51.100.42:48955" {
		t.Fatalf("expected retry querySingleSocketServerMapped to recover 198.51.100.42:48955, got %v", obs)
	}

	// Verify runReverseAggressiveScan never leaks private local port when probe fails.
	silentSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP silentSrv: %v", err)
	}
	defer silentSrv.Close()

	gotPubIP := "sentinel"
	gotExtPort := -1
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _ = runReverseAggressiveScan(
		ctx,
		"127.0.0.1",
		80*time.Millisecond,
		"silent-room",
		fp,
		strings.Repeat("CD", 32),
		"tok",
		"pid1234",
		net.IPv4(127, 0, 0, 1),
		[]int{40001},
		false,
		silentSrv.LocalAddr().(*net.UDPAddr),
		srvSecret,
		nil,
		func(pubIP string, extPort int) {
			gotPubIP = pubIP
			gotExtPort = extPort
		},
	)
	if gotPubIP != "" || gotExtPort != 0 {
		t.Fatalf("expected private local addr/port to be omitted when external probe fails, got %q:%d", gotPubIP, gotExtPort)
	}
}

func TestHostNatCacheTTLAndEasyInvalidation(t *testing.T) {
	if hostNatCacheTTL(NATEasySymInc) != 25*time.Second || hostNatCacheTTL(NATEasySymDec) != 25*time.Second {
		t.Fatalf("expected easy_inc/easy_dec cache TTL to be 25s")
	}
	if hostNatCacheTTL(NATHardSym) != 2*time.Minute || hostNatCacheTTL(NATCone) != 2*time.Minute {
		t.Fatalf("expected hard_sym/cone cache TTL to be 2m")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &HostService{
		cfg: HostConfig{
			STUNProbeAddrs: []string{},
		},
		identity: &DeviceIdentity{
			Fingerprint: strings.Repeat("EE", 32),
		},
		runCtx:      ctx,
		closeCh:     make(chan struct{}),
		srvAddrs4:   []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: 34880}},
		hostNatSent: make(map[string]time.Time),
	}
	defer close(h.closeCh)

	h.hostNatMu.Lock()
	h.hostNatResult = NATDetectionResult{Kind: NATEasySymInc, PublicIP: "198.51.100.1", BasePort: 17710, StepDir: 1}
	h.hostNatUpdatedAt = time.Now().Add(-20 * time.Second)
	fresh20 := h.isHostNatCacheFreshLocked()
	h.hostNatUpdatedAt = time.Now().Add(-26 * time.Second)
	fresh26 := h.isHostNatCacheFreshLocked()
	h.hostNatMu.Unlock()
	if !fresh20 || fresh26 {
		t.Fatalf("expected easy_inc cache fresh at 20s and stale at 26s, got fresh20=%v fresh26=%v", fresh20, fresh26)
	}

	h.hostNatMu.Lock()
	h.hostNatResult = NATDetectionResult{Kind: NATHardSym, PublicIP: "198.51.100.1", BasePort: 21387}
	h.hostNatUpdatedAt = time.Now().Add(-60 * time.Second)
	hardFresh60 := h.isHostNatCacheFreshLocked()
	h.hostNatMu.Unlock()
	if !hardFresh60 {
		t.Fatalf("expected hard_sym cache to remain fresh at 60s")
	}

	// Recent easy_inc refresh (<4s) must not trigger churn invalidation; >=4s stale easy_inc must invalidate.
	h.hostNatMu.Lock()
	h.hostNatResult = NATDetectionResult{Kind: NATEasySymInc, PublicIP: "198.51.100.1", BasePort: 17710, StepDir: 1}
	h.hostNatUpdatedAt = time.Now().Add(-1 * time.Second)
	h.hostNatMu.Unlock()
	h.maybeRefreshStaleEasyHostNAT(strings.Repeat("CC", 32), "pid1")
	h.hostNatMu.Lock()
	keptFresh := !h.hostNatUpdatedAt.IsZero()
	h.hostNatUpdatedAt = time.Now().Add(-5 * time.Second)
	h.hostNatMu.Unlock()
	if !keptFresh {
		t.Fatalf("expected recently refreshed easy_inc not to invalidate under 4s cooldown")
	}
	h.maybeRefreshStaleEasyHostNAT(strings.Repeat("CC", 32), "pid2")
	h.hostNatMu.Lock()
	invalidated := h.hostNatUpdatedAt.IsZero()
	h.hostNatMu.Unlock()
	if !invalidated {
		t.Fatalf("expected stale (>=4s) easy_inc cache to invalidate on host_pool escalation")
	}
	// Synchronous invocation with nil trusted/pairing stores must never panic.
	h.sendHostNATCoordReply(strings.Repeat("CC", 32), "pid3", "")
}

func TestConcurrentDetectHostNATCoalesces(t *testing.T) {
	srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer srvConn.Close()

	srvSecret := "coalesce-secret"
	var probeHits atomic.Int32
	go func() {
		buf := make([]byte, 2048)
		for {
			n, remote, rErr := srvConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			pkt, dErr := decodeControlPacket(buf[:n])
			if dErr != nil || pkt.Type != MsgNatProbe {
				continue
			}
			probeHits.Add(1)
			time.Sleep(40 * time.Millisecond)
			resp := ControlPacket{
				Type:      MsgNatProbeResp,
				Room:      pkt.Room,
				Role:      "server",
				Seq:       pkt.Seq,
				Timestamp: time.Now().UnixMilli(),
				Nonce:     NewNonceHex(),
				Observed:  "198.51.100.9:22500",
			}
			SignControlPacket(&resp, "ldq-server", srvSecret)
			if raw, eErr := encodeControlPacket(resp); eErr == nil {
				_, _ = srvConn.WriteToUDP(raw, remote)
			}
		}
	}()

	srvAddr := srvConn.LocalAddr().(*net.UDPAddr)
	h := &HostService{
		cfg: HostConfig{
			Room:   "coalesce-room",
			BindIP: "127.0.0.1",
		},
		identity: &DeviceIdentity{
			Fingerprint: strings.Repeat("DD", 32),
		},
		closeCh:    make(chan struct{}),
		srvAddrs4:  []*net.UDPAddr{srvAddr},
		srvSecrets: map[string]string{normUDPAddrKey(srvAddr): srvSecret},
		hostNatObsByTarget: map[string]*net.UDPAddr{
			"obs1": {IP: net.IPv4(198, 51, 100, 9), Port: 17703},
			"obs2": {IP: net.IPv4(198, 51, 100, 9), Port: 17709},
		},
	}

	var wg sync.WaitGroup
	results := make([]NATDetectionResult, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			results[idx] = h.detectHostNAT(ctx)
		}(i)
	}
	wg.Wait()

	if hits := probeHits.Load(); hits != 1 {
		t.Fatalf("expected concurrent detectHostNAT calls to coalesce into 1 probe, got %d", hits)
	}
	if results[0].Kind != NATHardSym || results[1].Kind != NATHardSym {
		t.Fatalf("expected both callers to observe hard_sym result, got %+v and %+v", results[0], results[1])
	}
}

func TestDeferredNATDetectionSkippedWhenSimpleP2PSucceeds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	room := "deferred-nat-ok-room"
	roomToken := "deferred-room-tok"
	srvToken := "deferred-srv-tok"

	srv, err := StartServer(ServerConfig{
		ListenAddr:      "127.0.0.1:0",
		ProbeListenAddr: "127.0.0.1:0",
		Token:           srvToken,
		DisableRelay:    true,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startLoopbackEchoServer(t)
	defer stopEcho()

	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                room,
		Token:               roomToken,
		ServerToken:         srvToken,
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		StrictMTLS:          false,
		UseUPnP:             false,
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		regOK := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if regOK {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Lightweight proxy counting client-side MsgNatProbe / MsgPunchCoord packets sent to server.
	cliProxy, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP cliProxy: %v", err)
	}
	defer cliProxy.Close()
	cliUp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP cliUp: %v", err)
	}
	defer cliUp.Close()

	var cliMu sync.Mutex
	var cliRealAddr *net.UDPAddr
	var natProbeCount atomic.Int32
	var coordCount atomic.Int32
	srvAddr := normalizeUDPAddr(srv.Addr())

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := cliProxy.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			cliMu.Lock()
			cliRealAddr = copyUDPAddr(normalizeUDPAddr(remote))
			cliMu.Unlock()
			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil {
					if pkt.Type == MsgNatProbe {
						natProbeCount.Add(1)
					} else if pkt.Type == MsgPunchCoord {
						coordCount.Add(1)
					}
				}
			}
			_, _ = cliUp.WriteToUDP(buf[:n], srvAddr)
		}
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, _, rErr := cliUp.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			cliMu.Lock()
			dst := copyUDPAddr(cliRealAddr)
			cliMu.Unlock()
			if dst != nil {
				_, _ = cliProxy.WriteToUDP(buf[:n], dst)
			}
		}
	}()

	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:         cliProxy.LocalAddr().String(),
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		AggressivePunch:    true,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       700 * time.Millisecond,
		DialTimeout:        2000 * time.Millisecond,
		MaxTotalTimeout:    5000 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer sess.Close()
	verifyEchoOverLocalPort(t, sess.LocalPort(), "deferred-simple-p2p-fast-ok")

	if np, cc := natProbeCount.Load(), coordCount.Load(); np != 0 || cc != 0 {
		t.Fatalf("expected zero NAT probes or MsgPunchCoord when simple P2P succeeds, got natProbes=%d coord=%d", np, cc)
	}
}

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestServerProbeListenDisabledAndStartupLog(t *testing.T) {
	for _, disableVal := range []string{"off", "OFF", "none"} {
		srv, err := StartServer(ServerConfig{
			ListenAddr:      "127.0.0.1:0",
			ProbeListenAddr: disableVal,
			Token:           "probe-off-tok",
		})
		if err != nil {
			t.Fatalf("StartServer(%q): %v", disableVal, err)
		}
		probeAddr := srv.ProbeAddrV4()
		_ = srv.Close()
		if probeAddr != "" {
			t.Fatalf("expected empty ProbeAddrV4 when ProbeListenAddr=%q, got %q", disableVal, probeAddr)
		}
	}

	logBuf := &syncLogBuffer{}
	prevOut := log.Writer()
	log.SetOutput(logBuf)
	defer log.SetOutput(prevOut)

	srv, err := StartServer(ServerConfig{
		ListenAddr:      "127.0.0.1:0",
		ProbeListenAddr: "127.0.0.1:0",
		Token:           "probe-on-tok",
	})
	if err != nil {
		t.Fatalf("StartServer(enabled): %v", err)
	}
	probeAddr := srv.ProbeAddrV4()
	if probeAddr == "" {
		_ = srv.Close()
		t.Fatal("expected non-empty ProbeAddrV4 when ProbeListenAddr=127.0.0.1:0")
	}

	ctx, cancel := context.WithCancel(context.Background())
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- srv.Run(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(logBuf.String(), "probe="+probeAddr) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	_ = srv.Close()
	<-runErrCh

	if !strings.Contains(logBuf.String(), "probe="+probeAddr) {
		t.Fatalf("expected startup log to contain %q, got:\n%s", "probe="+probeAddr, logBuf.String())
	}
}

func TestBuildAggressiveScanPortsHardSymHotZoneAndDistinct(t *testing.T) {
	testHardSymPortTable = nil

	p1 := buildAggressiveScanPorts(&AggressivePunchPlan{
		Action:   "hard_sym",
		BasePort: 27539,
		PortSpan: 800,
		Round:    1,
		PortSeed: 42,
	})
	if len(p1) != 800 {
		t.Fatalf("expected 800 ports for round 1, got %d", len(p1))
	}
	if p1[0] != 27539 {
		t.Fatalf("expected first hot-zone port to be basePort 27539, got %d", p1[0])
	}
	seen1 := make(map[int]bool, len(p1))
	for _, p := range p1 {
		if p < 1024 || p > 65535 {
			t.Fatalf("port %d out of range [1024..65535]", p)
		}
		if seen1[p] {
			t.Fatalf("duplicate port %d in round 1 scan list", p)
		}
		seen1[p] = true
	}
	for target := 27540; target <= 27819; target++ {
		if !seen1[target] {
			t.Fatalf("expected forward hot-zone port %d in round 1", target)
		}
	}
	for target := 27459; target <= 27538; target++ {
		if !seen1[target] {
			t.Fatalf("expected backward hot-zone port %d in round 1", target)
		}
	}

	p2 := buildAggressiveScanPorts(&AggressivePunchPlan{
		Action:   "hard_sym",
		BasePort: 27539,
		PortSpan: 800,
		Round:    2,
		PortSeed: 42,
	})
	if len(p2) != 800 {
		t.Fatalf("expected 800 ports for round 2, got %d", len(p2))
	}
	seen2 := make(map[int]bool, len(p2))
	for _, p := range p2 {
		if p < 1024 || p > 65535 || seen2[p] {
			t.Fatalf("invalid or duplicate port %d in round 2", p)
		}
		seen2[p] = true
	}
	// Round 2 retains near forward [base+1..base+182] and shifts outer band [base+281..base+378].
	for _, must := range []int{27539, 27545, 27820, 27917, 27460} {
		if !seen2[must] {
			t.Fatalf("expected port %d in round 2 shifted hot-zone", must)
		}
	}

	custom := []uint16{41001, 41002, 41003, 41004}
	testHardSymPortTable = func() []uint16 { return custom }
	defer func() { testHardSymPortTable = nil }()
	pCustom := buildAggressiveScanPorts(&AggressivePunchPlan{
		Action:   "hard_sym",
		BasePort: 27539,
		PortSpan: 4,
		Round:    1,
		PortSeed: 0,
	})
	if len(pCustom) != 4 || pCustom[0] != 41001 || pCustom[3] != 41004 {
		t.Fatalf("expected testHardSymPortTable override preserved cleanly, got %v", pCustom)
	}
}

func TestAggressivePunchConeHostJumpStepCGNATFirstRoundHit(t *testing.T) {
	srvToken := "jump-cgnat-srv-tok"
	roomToken := "jump-cgnat-room-tok"
	room := "jump-cgnat-room"

	srv1, err := StartServer(ServerConfig{
		ListenAddr:      "127.0.0.1:0",
		ProbeListenAddr: "127.0.0.1:0",
		Token:           srvToken,
		DisableRelay:    true,
	})
	if err != nil {
		t.Fatalf("StartServer(1): %v", err)
	}
	defer srv1.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go func() { _ = srv1.Run(ctx) }()

	echoAddr, stopEcho := startLoopbackEchoServer(t)
	defer stopEcho()

	srv1Addr := normalizeUDPAddr(srv1.Addr())

	// Host Cone NAT proxy:
	//   - pHostWan is the only WAN address Client initially learns from signaling; it drops all non-server inbound packets
	//     so neither Phase 1 nor client pool sendRound(1) can succeed directly.
	//   - pHostIn + pHostProbe return identical Observed=pHostWan so Host detects NATCone.
	//   - When Host responds to MsgPunchCoord("hard_sym"), Host.conn4 sprays buildAggressiveScanPorts directly to Client.
	pHostIn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen pHostIn: %v", err)
	}
	defer pHostIn.Close()
	pHostProbe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen pHostProbe: %v", err)
	}
	defer pHostProbe.Close()
	pHostWan, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen pHostWan: %v", err)
	}
	defer pHostWan.Close()

	var pHostMu sync.Mutex
	var hostRealAddr *net.UDPAddr
	var hostPoolCoords atomic.Int32
	var hardSymCoords atomic.Int32

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostIn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			pHostMu.Lock()
			hostRealAddr = copyUDPAddr(norm)
			pHostMu.Unlock()

			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil {
					switch pkt.Type {
					case MsgNatProbe:
						resp := ControlPacket{
							Type:        MsgNatProbeResp,
							Room:        pkt.Room,
							Observed:    pHostWan.LocalAddr().String(),
							ServerAddrs: []string{pHostProbe.LocalAddr().String()},
							Seq:         pkt.Seq,
							SentNs:      pkt.SentNs,
						}
						SignControlPacket(&resp, "ldq-server", srvToken)
						if raw, eErr := encodeControlPacket(resp); eErr == nil {
							_, _ = pHostIn.WriteToUDP(raw, norm)
						}
						continue
					case MsgRegister:
						pkt.LocalAddrs = nil
						SignControlPacket(&pkt, "ldq-server", srvToken)
						if raw, eErr := encodeControlPacket(pkt); eErr == nil {
							_, _ = pHostWan.WriteToUDP(raw, srv1Addr)
						}
						continue
					}
				}
			}
			_, _ = pHostWan.WriteToUDP(buf[:n], srv1Addr)
		}
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostProbe.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			if !isControlPacket(buf[:n]) {
				continue
			}
			pkt, dErr := decodeControlPacket(buf[:n])
			if dErr != nil || pkt.Type != MsgNatProbe {
				continue
			}
			resp := ControlPacket{
				Type:     MsgNatProbeResp,
				Room:     pkt.Room,
				Observed: pHostWan.LocalAddr().String(),
				Seq:      pkt.Seq,
				SentNs:   pkt.SentNs,
			}
			SignControlPacket(&resp, "ldq-server", srvToken)
			if raw, eErr := encodeControlPacket(resp); eErr == nil {
				_, _ = pHostProbe.WriteToUDP(raw, norm)
			}
		}
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostWan.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			if norm == nil || !sameUDPAddrString(norm.String(), srv1Addr.String()) {
				continue // Strictly drop uninvited direct packets hitting pHostWan.
			}
			pHostMu.Lock()
			dst := copyUDPAddr(hostRealAddr)
			pHostMu.Unlock()
			if dst == nil {
				continue
			}
			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil && (pkt.Type == MsgRegistered || pkt.Type == MsgPeerInfo) {
					pkt.Observed = pHostWan.LocalAddr().String()
					pkt.ServerAddrs = []string{pHostProbe.LocalAddr().String()}
					SignControlPacket(&pkt, "ldq-server", srvToken)
					if raw, eErr := encodeControlPacket(pkt); eErr == nil {
						_, _ = pHostIn.WriteToUDP(raw, dst)
					}
					continue
				}
			}
			_, _ = pHostIn.WriteToUDP(buf[:n], dst)
		}
	}()

	host, err := StartHost(HostConfig{
		ServerAddr:          pHostIn.LocalAddr().String(),
		Room:                room,
		Token:               roomToken,
		ServerToken:         srvToken,
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		StrictMTLS:          false,
		UseUPnP:             false,
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	regDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(regDeadline) {
		srv1.mu.Lock()
		rm := srv1.roomByNameLocked(room)
		regOK := rm != nil && rm.host != nil
		srv1.mu.Unlock()
		if regOK {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Ensure Host NAT cache is already settled as NATCone before Client connects.
	natCheckCtx, natCheckCancel := context.WithTimeout(ctx, 2*time.Second)
	hostNat := host.detectHostNAT(natCheckCtx)
	natCheckCancel()
	if hostNat.Kind != NATCone {
		t.Fatalf("expected Host proxy to classify as NATCone, got %+v", hostNat)
	}

	// Two signaling proxies for client simulating China Telecom jump-step CGNAT:
	//   - pSrv1 reports Observed = 127.0.0.1:27539 (main sock), and for pool firstConn probes reports firstConn.Port - 7!
	//   - pSrv2 reports Observed = 127.0.0.1:27547 (+8 diff => NATHardSym detected immediately from 2-server MsgRegistered!).
	//   - Client main sock natUp1/natUp2 drop ALL non-server packets => Phase 1 fails 100% until hard_sym hot-zone hits +7!
	makeJumpProxy := func(realSrv *net.UDPAddr, mainObs string, reportJumpOnFirstPoolProbe bool) (string, func()) {
		pCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen pCli: %v", err)
		}
		natUp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen natUp: %v", err)
		}
		var mu sync.Mutex
		var clientMain *net.UDPAddr

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := pCli.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if !isControlPacket(buf[:n]) {
					continue
				}
				pkt, dErr := decodeControlPacket(buf[:n])
				if dErr != nil {
					continue
				}
				switch pkt.Type {
				case MsgJoin:
					mu.Lock()
					clientMain = copyUDPAddr(norm)
					mu.Unlock()
					pkt.LocalAddrs = nil
					SignControlPacket(&pkt, "ldq-server", srvToken)
					if out, eErr := encodeControlPacket(pkt); eErr == nil {
						_, _ = natUp.WriteToUDP(out, realSrv)
					}
				case MsgNatProbe:
					mu.Lock()
					isMain := clientMain != nil && norm.Port == clientMain.Port
					mu.Unlock()
					obs := mainObs
					if !isMain && reportJumpOnFirstPoolProbe {
						// Simulate +7 CGNAT jump: real socket port = reported BasePort + 7!
						reportedPort := norm.Port - 7
						if reportedPort < 1024 {
							reportedPort = norm.Port + 7
						}
						obs = fmt.Sprintf("127.0.0.1:%d", reportedPort)
					}
					resp := ControlPacket{
						Type:     MsgNatProbeResp,
						Room:     pkt.Room,
						Observed: obs,
						Seq:      pkt.Seq,
						SentNs:   pkt.SentNs,
					}
					SignControlPacket(&resp, "ldq-server", srvToken)
					if out, eErr := encodeControlPacket(resp); eErr == nil {
						_, _ = pCli.WriteToUDP(out, norm)
					}
				case MsgPunchCoord:
					if pkt.PunchPlan != nil {
						switch pkt.PunchPlan.Action {
						case "hard_sym":
							hardSymCoords.Add(1)
						case "host_pool":
							hostPoolCoords.Add(1)
						}
					}
					_, _ = natUp.WriteToUDP(buf[:n], realSrv)
				}
			}
		}()

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := natUp.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if norm == nil || !sameUDPAddrString(norm.String(), realSrv.String()) {
					continue
				}
				mu.Lock()
				dst := copyUDPAddr(clientMain)
				mu.Unlock()
				if dst == nil {
					continue
				}
				if isControlPacket(buf[:n]) {
					if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil && (pkt.Type == MsgRegistered || pkt.Type == MsgPeerInfo) {
						pkt.Observed = mainObs
						SignControlPacket(&pkt, "ldq-server", srvToken)
						if out, eErr := encodeControlPacket(pkt); eErr == nil {
							_, _ = pCli.WriteToUDP(out, dst)
						}
						continue
					}
				}
				_, _ = pCli.WriteToUDP(buf[:n], dst)
			}
		}()

		return pCli.LocalAddr().String(), func() {
			_ = pCli.Close()
			_ = natUp.Close()
		}
	}

	pSrv1Addr, stop1 := makeJumpProxy(srv1Addr, "127.0.0.1:27539", true)
	defer stop1()
	pSrv2Addr, stop2 := makeJumpProxy(srv1Addr, "127.0.0.1:27547", false)
	defer stop2()

	startAt := time.Now()
	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:         pSrv1Addr + "," + pSrv2Addr,
		Room:               room,
		Token:              roomToken,
		ServerToken:        srvToken,
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		AggressivePunch:    true,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PeerFingerprint:    host.Fingerprint(),
		PunchTimeout:       2800 * time.Millisecond,
		DialTimeout:        3000 * time.Millisecond,
		MaxTotalTimeout:    12000 * time.Millisecond,
		LanDiscoveryPort:   -1,
		STUNProbeAddrs:     []string{},
	})
	elapsed := time.Since(startAt)
	if err != nil {
		t.Fatalf("expected jump-step CGNAT + Cone Host to connect via hard_sym hot-zone in round 1, got err: %v", err)
	}
	defer sess.Close()

	st := sess.Status()
	if st.Mode != ModeP2P || isRelayRoute(st.ActiveRoute) {
		t.Fatalf("expected direct P2P session, got mode=%s route=%s", st.Mode, st.ActiveRoute)
	}
	if hardSymCoords.Load() == 0 {
		t.Fatalf("expected hard_sym aggressive punch to run and hit +7 CGNAT jump")
	}
	if hp := hostPoolCoords.Load(); hp != 0 {
		t.Fatalf("expected Cone host NOT to waste rounds on host_pool before hard_sym rounds, got hostPoolCoords=%d", hp)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("expected Phase 1 early exit + round 1 hot-zone hit to complete quickly (<5s), took %v", elapsed)
	}
	verifyEchoOverLocalPort(t, sess.LocalPort(), "jump-step-cgnat-round1-ok")
}

func TestStartClientSkipsLateDetectedP2POnlyRelayInDialOrder(t *testing.T) {
	srvToken := "late-p2p-only-tok"
	room := "late-p2p-only-room"
	hostFP := strings.Repeat("D", 64)

	blackhole, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	defer blackhole.Close()

	srv1, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen srv1: %v", err)
	}
	defer srv1.Close()

	srv2, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen srv2: %v", err)
	}
	defer srv2.Close()

	var relayJoinToSrv2 atomic.Int32
	serveMockP2POnly := func(conn *net.UDPConn, delayBeforeReply time.Duration, trackRelayJoin bool) {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := conn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if !isControlPacket(buf[:n]) {
				continue
			}
			pkt, dErr := decodeControlPacket(buf[:n])
			if dErr != nil || pkt.Type != MsgJoin {
				continue
			}
			if trackRelayJoin && pkt.Mode == ModeRelay {
				relayJoinToSrv2.Add(1)
				continue
			}
			go func(addr *net.UDPAddr, cliFP string) {
				if delayBeforeReply > 0 {
					time.Sleep(delayBeforeReply)
				}
				reg := ControlPacket{
					Type:          MsgRegistered,
					Room:          room,
					Role:          "client",
					Observed:      addr.String(),
					RelayDisabled: true,
				}
				SignControlPacket(&reg, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(reg); eErr == nil {
					_, _ = conn.WriteToUDP(raw, addr)
				}
				peer := ControlPacket{
					Type:          MsgPeerInfo,
					Room:          room,
					Role:          "host",
					Observed:      addr.String(),
					PeerPublic:    blackhole.LocalAddr().String(),
					PeerFP:        hostFP,
					Candidates:    []CandidateEndpoint{{Kind: RouteP2PV4, Addr: blackhole.LocalAddr().String()}},
					RelayDisabled: true,
				}
				SignControlPacket(&peer, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(peer); eErr == nil {
					_, _ = conn.WriteToUDP(raw, addr)
				}
			}(copyUDPAddr(remote), pkt.CertFP)
		}
	}

	// srv1 answers immediately; srv2 stalls past havePeer (~180ms) and replies during Phase 1 (350ms).
	go serveMockP2POnly(srv1, 0, false)
	go serveMockP2POnly(srv2, 350*time.Millisecond, true)

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	startAt := time.Now()
	_, cErr := StartClient(ctx, ClientConfig{
		ServerAddr:            srv1.LocalAddr().String() + "," + srv2.LocalAddr().String(),
		Room:                  room,
		Token:                 "unused-room-tok",
		ServerToken:           srvToken,
		Mode:                  ModeP2P,
		AllowRelayFallback:    true,
		AggressivePunch:       false,
		SkipUnreachableRelays: false,
		BindIP:                "127.0.0.1",
		IdentityDir:           t.TempDir(),
		PeerFingerprint:       hostFP,
		PunchTimeout:          650 * time.Millisecond,
		DialTimeout:           800 * time.Millisecond,
		MaxTotalTimeout:       4500 * time.Millisecond,
		LanDiscoveryPort:      -1,
		STUNProbeAddrs:        []string{},
	})
	elapsed := time.Since(startAt)
	if cErr == nil {
		t.Fatalf("expected failure when all servers are -p2p-only and direct UDP is blackholed")
	}
	if !strings.Contains(cErr.Error(), ErrRelayDisabledByServer) {
		t.Fatalf("expected error containing %q, got: %v", ErrRelayDisabledByServer, cErr)
	}
	if cnt := relayJoinToSrv2.Load(); cnt != 0 {
		t.Fatalf("expected late -p2p-only srv2 to be skipped in dialOrder, got %d ModeRelay MsgJoin attempts", cnt)
	}
	// If 4.5s relay fallback had been dialed, elapsed would exceed 4.5s.
	if elapsed >= 2800*time.Millisecond {
		t.Fatalf("expected fast exit without dialing late -p2p-only relay, took %v", elapsed)
	}
}

func TestDNSAndMultiEgressSTUNHelpers(t *testing.T) {
	q, err := buildDNSAQuery(0x1234, "stun.miwifi.com")
	if err != nil || len(q) < 20 {
		t.Fatalf("buildDNSAQuery failed: err=%v len=%d", err, len(q))
	}
	// Construct a synthetic DNS A response containing Fake-IP 28.0.0.25 and real 111.206.174.2.
	resp := make([]byte, 0, len(q)+32)
	resp = append(resp, q[:12]...)
	binary.BigEndian.PutUint16(resp[2:4], 0x8180) // Standard response, no error
	binary.BigEndian.PutUint16(resp[6:8], 2)      // ANCOUNT = 2
	resp = append(resp, q[12:]...)
	// RR 1: compressed name 0xC00C, TYPE=1 A, CLASS=1 IN, TTL=60, RDLEN=4, 28.0.0.25
	resp = append(resp, 0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, 28, 0, 0, 25)
	// RR 2: compressed name 0xC00C, TYPE=1 A, CLASS=1 IN, TTL=60, RDLEN=4, 111.206.174.2
	resp = append(resp, 0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, 111, 206, 174, 2)

	ips := parseDNSAResponse(resp, 0x1234)
	if len(ips) != 1 || !ips[0].Equal(net.IPv4(111, 206, 174, 2)) {
		t.Fatalf("expected Fake-IP filtered leaving only 111.206.174.2, got %v", ips)
	}

	// Truncated compression pointer should fail safely without panicking or looping.
	if _, ok := skipDNSName([]byte{0xC0}, 0); ok {
		t.Fatalf("expected truncated pointer at end of buffer to fail")
	}
	malformedLoop := make([]byte, 14)
	malformedLoop[12] = 0xC0
	malformedLoop[13] = 0x0C
	if next, ok := skipDNSName(malformedLoop, 12); !ok || next != 14 {
		t.Fatalf("unexpected skipDNSName behavior: next=%d ok=%v", next, ok)
	}

	// Verify probeSTUNTargetsViaMux receives XOR-MAPPED-ADDRESS through mediaMuxPacketConn while Read loop runs.
	mockSTUN, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen mock stun: %v", err)
	}
	defer mockSTUN.Close()

	go func() {
		buf := make([]byte, 512)
		for {
			n, raddr, rErr := mockSTUN.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if n < 20 || binary.BigEndian.Uint16(buf[0:2]) != 0x0001 || binary.BigEndian.Uint32(buf[4:8]) != stunMagicCookie {
				continue
			}
			ip4 := raddr.IP.To4()
			if ip4 == nil {
				continue
			}
			out := make([]byte, 32)
			binary.BigEndian.PutUint16(out[0:2], 0x0101)
			binary.BigEndian.PutUint16(out[2:4], 12)
			binary.BigEndian.PutUint32(out[4:8], stunMagicCookie)
			copy(out[8:20], buf[8:20])
			binary.BigEndian.PutUint16(out[20:22], 0x0020)
			binary.BigEndian.PutUint16(out[22:24], 8)
			out[24] = 0
			out[25] = 0x01
			binary.BigEndian.PutUint16(out[26:28], uint16(raddr.Port)^uint16(stunMagicCookie>>16))
			out[28] = ip4[0] ^ byte((stunMagicCookie>>24)&0xff)
			out[29] = ip4[1] ^ byte((stunMagicCookie>>16)&0xff)
			out[30] = ip4[2] ^ byte((stunMagicCookie>>8)&0xff)
			out[31] = ip4[3] ^ byte(stunMagicCookie&0xff)
			_, _ = mockSTUN.WriteToUDP(out, raddr)
		}
	}()

	ds, err := newDualStackTransport("127.0.0.1", true, false)
	if err != nil {
		t.Fatalf("newDualStackTransport: %v", err)
	}
	defer ds.close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ds.startControlLoops(ctx, func([]byte, *net.UDPAddr, string) {})

	blackhole, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	blackholeAddr := blackhole.LocalAddr().(*net.UDPAddr)
	_ = blackhole.Close()

	start := time.Now()
	obs, _, _ := probeSTUNTargetsViaMux(
		ctx,
		ds,
		"127.0.0.1",
		nil,
		[]*net.UDPAddr{mockSTUN.LocalAddr().(*net.UDPAddr), blackholeAddr},
		600*time.Millisecond,
	)
	elapsed := time.Since(start)
	if len(obs) != 1 || obs[0].Port != ds.port4() {
		t.Fatalf("expected 1 STUN obs matching ds port %d, got %+v", ds.port4(), obs)
	}
	if elapsed >= 450*time.Millisecond {
		t.Fatalf("expected early shrink after first STUN reply, took %v", elapsed)
	}
}

func TestMultiTargetReverseScanAndHostPoolInterleaving(t *testing.T) {
	// Verify collectHostSeedsForReverse keeps primary Cone IP + secondary EasySym IP with freshest port.
	hostNAT := NATDetectionResult{
		Kind:          NATCone,
		PublicIP:      "198.51.100.10",
		BasePort:      35366,
		ObservedAddrs: []string{"198.51.100.20:22940", "198.51.100.20:22700", "198.51.100.10:35366"},
	}
	directTargets := []*net.UDPAddr{
		{IP: net.IPv4(198, 51, 100, 10).To4(), Port: 35366},
		{IP: net.IPv4(198, 51, 100, 20).To4(), Port: 22100}, // stale port from initial MsgPeerInfo
	}
	seeds := collectHostSeedsForReverse(hostNAT, directTargets)
	if len(seeds) != 2 {
		t.Fatalf("expected 2 distinct host seeds, got %d (%+v)", len(seeds), seeds)
	}
	if seeds[1].IP.String() != "198.51.100.20" || seeds[1].Port != 22940 {
		t.Fatalf("expected freshest port 22940 on secondary IP 198.51.100.20, got %s:%d", seeds[1].IP, seeds[1].Port)
	}

	scanAddrs, _ := buildMultiTargetReverseScanAddrs(seeds, "hard_sym", 0, 12, 1, 7)
	if len(scanAddrs) < 4 {
		t.Fatalf("expected interleaved targets >= 4, got %d", len(scanAddrs))
	}
	if !scanAddrs[0].IP.Equal(net.IPv4(198, 51, 100, 10)) || !scanAddrs[1].IP.Equal(net.IPv4(198, 51, 100, 20)) {
		t.Fatalf("expected round-robin IP interleaving at [0],[1], got %v, %v", scanAddrs[0], scanAddrs[1])
	}

	// Verify runReverseAggressiveScanTargetsWithPurpose + runHostPunchPoolMultiWithPurpose succeed even when primary target is dead.
	deadHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	deadHostAddr := copyUDPAddr(deadHost.LocalAddr().(*net.UDPAddr))
	_ = deadHost.Close()

	deadClient, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	deadClientAddr := copyUDPAddr(deadClient.LocalAddr().(*net.UDPAddr))
	_ = deadClient.Close()

	room := "multi-target-test-room"
	token := "multi-target-room-token"
	pid := "multitgt01"
	hostFP := strings.Repeat("AA", 32)
	clientFP := strings.Repeat("BB", 32)

	// Host listens on a live socket simulating host_pool slot; we pre-bind so Client knows its port in seeds.
	liveHostSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen liveHostSock: %v", err)
	}
	liveHostAddr := copyUDPAddr(liveHostSock.LocalAddr().(*net.UDPAddr))

	// Override testOpenHostPoolSocket briefly to return liveHostSock on socket #0 while Client scans [deadHostAddr, liveHostAddr].
	prevHostOpen := testOpenHostPoolSocket
	usedPrebound := false
	var mu sync.Mutex
	testOpenHostPoolSocket = func(bindIP string, sampleTarget *net.UDPAddr) (*net.UDPConn, error) {
		mu.Lock()
		defer mu.Unlock()
		if !usedPrebound {
			usedPrebound = true
			return liveHostSock, nil
		}
		return openProbeUDPSocket(bindIP, sampleTarget)
	}
	defer func() { testOpenHostPoolSocket = prevHostOpen }()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	hostErrCh := make(chan error, 1)
	clientAddrReady := make(chan *net.UDPAddr, 1)
	go func() {
		cAddr := <-clientAddrReady
		win, hErr := runHostPunchPoolMultiWithPurpose(
			ctx,
			"127.0.0.1",
			4,
			2500*time.Millisecond,
			room, hostFP, clientFP, "ldq-punch", token, pid,
			[]*net.UDPAddr{deadClientAddr, cAddr},
		)
		if hErr != nil {
			hostErrCh <- hErr
			return
		}
		// Serve one round of 2-way confirm pings/pongs on winning host socket before closing.
		buf := make([]byte, 2048)
		_ = win.conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		for {
			n, ra, rErr := win.conn.ReadFromUDP(buf)
			if rErr != nil {
				break
			}
			pkt, ok := decodeVerifiedPunchControlWithPurpose(buf[:n], room, clientFP, "ldq-punch", token)
			if !ok {
				continue
			}
			if pkt.Type == MsgPunchPing {
				pong := ControlPacket{
					Type: MsgPunchPong, Room: room, Role: "host", Mode: ModeP2P,
					CertFP: hostFP, Seq: pkt.Seq, SentNs: pkt.SentNs, PunchID: pid,
				}
				SignControlPacket(&pong, "ldq-punch", token)
				if raw, eErr := encodeControlPacket(pong); eErr == nil {
					_, _ = win.conn.WriteToUDP(raw, ra)
				}
			}
		}
		_ = win.conn.Close()
		hostErrCh <- nil
	}()

	// Mock STUN responder so revConn discovers its external mapped IP:port cleanly on loopback.
	mockSTUN, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen mockSTUN: %v", err)
	}
	defer mockSTUN.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, raddr, rErr := mockSTUN.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if n < 20 || binary.BigEndian.Uint16(buf[0:2]) != 0x0001 || binary.BigEndian.Uint32(buf[4:8]) != stunMagicCookie {
				continue
			}
			ip4 := raddr.IP.To4()
			if ip4 == nil {
				continue
			}
			out := make([]byte, 32)
			binary.BigEndian.PutUint16(out[0:2], 0x0101)
			binary.BigEndian.PutUint16(out[2:4], 12)
			binary.BigEndian.PutUint32(out[4:8], stunMagicCookie)
			copy(out[8:20], buf[8:20])
			binary.BigEndian.PutUint16(out[20:22], 0x0020)
			binary.BigEndian.PutUint16(out[22:24], 8)
			out[24] = 0
			out[25] = 0x01
			binary.BigEndian.PutUint16(out[26:28], uint16(raddr.Port)^uint16(stunMagicCookie>>16))
			out[28] = ip4[0] ^ byte((stunMagicCookie>>24)&0xff)
			out[29] = ip4[1] ^ byte((stunMagicCookie>>16)&0xff)
			out[30] = ip4[2] ^ byte((stunMagicCookie>>8)&0xff)
			out[31] = ip4[3] ^ byte(stunMagicCookie&0xff)
			_, _ = mockSTUN.WriteToUDP(out, raddr)
		}
	}()

	interleavedScan := []*net.UDPAddr{deadHostAddr, liveHostAddr}
	win, cErr := runReverseAggressiveScanTargetsWithPurpose(
		ctx,
		"127.0.0.1",
		2500*time.Millisecond,
		room, clientFP, hostFP, "ldq-punch", token, pid,
		interleavedScan,
		true,
		nil, "", []string{mockSTUN.LocalAddr().(*net.UDPAddr).String()},
		func(pubIP string, extPort int, _ []string) {
			ip := net.ParseIP(pubIP)
			if ip == nil {
				ip = net.IPv4(127, 0, 0, 1)
			}
			clientAddrReady <- &net.UDPAddr{IP: ip, Port: extPort}
		},
	)
	if cErr != nil || win == nil || win.conn == nil {
		t.Fatalf("expected multi-target reverse scan + host pool punch to win, got err=%v", cErr)
	}
	_ = win.conn.Close()
	cancel()
	if hErr := <-hostErrCh; hErr != nil {
		t.Fatalf("host pool failed: %v", hErr)
	}
}

func TestHostMultiEgressClientTargetCollectionAndPriority(t *testing.T) {
	h := &HostService{
		clientPublicEPs: make(map[string][]clientRecordedPubEP),
		hostStunEgress:  []string{"198.51.100.50:22940", "198.51.100.10:35366"},
		lastObservedPub: map[string]string{"v4": "198.51.100.10:35366"},
	}
	// Verify collectAdvertiseLocalAddrs places secondary WAN IP 198.51.100.50 ahead of primary WAN 198.51.100.10.
	adv := h.collectAdvertiseLocalAddrs()
	if len(adv) < 2 || adv[0] != "198.51.100.50:22940" {
		t.Fatalf("expected secondary WAN 198.51.100.50:22940 prioritized at index 0, got %v", adv)
	}

	clientFP := strings.Repeat("CC", 32)
	// Record client endpoints discovered across relays (e.g. MsgPeerInfo from p2p-1 and p2p-2).
	h.recordClientPublicAddrs(clientFP, "203.0.113.10:34079", "203.0.113.11:34079")
	// Now client sends MsgPunchCoord with LocalAddrs discovering a third domestic STUN IP 203.0.113.12:48000.
	plan := &AggressivePunchPlan{
		Action:   "host_pool",
		PunchID:  "pid-multi-ip",
		PublicIP: "203.0.113.12",
		BasePort: 48000,
	}
	targets := h.collectClientAggressiveTargets(clientFP, plan, nil, []string{"203.0.113.12:48000", "203.0.113.10:48000", "203.0.113.13:34079"})
	distinctIPs := make(map[string]bool)
	for _, tgt := range targets {
		distinctIPs[tgt.IP.String()] = true
	}
	if !distinctIPs["203.0.113.12"] || !distinctIPs["203.0.113.10"] || !distinctIPs["203.0.113.11"] || !distinctIPs["203.0.113.13"] {
		t.Fatalf("expected all 4 distinct client public IPs in collected targets, got %v", targets)
	}
	if len(targets) != 4 {
		t.Fatalf("expected strictly 1 target per distinct IP for host_pool (no stale port duplicates), got %v", targets)
	}
	for _, tgt := range targets {
		if tgt.Port != 48000 {
			t.Fatalf("expected active revConn BasePort 48000 for %s, got %d", tgt.IP, tgt.Port)
		}
	}

	hpPorts1 := buildAggressiveScanPorts(&AggressivePunchPlan{
		Action:   "host_pool",
		BasePort: 22829,
		PortSpan: 720,
		Round:    1,
		PortSeed: 7,
	})
	if len(hpPorts1) != 720 {
		t.Fatalf("expected 720 ports for host_pool round 1, got %d", len(hpPorts1))
	}
	seenHP := make(map[int]bool, len(hpPorts1))
	for _, p := range hpPorts1 {
		if p < 1024 || p > 65535 || seenHP[p] {
			t.Fatalf("invalid or duplicate host_pool port %d", p)
		}
		seenHP[p] = true
	}
	for off := 0; off <= 519; off++ {
		if !seenHP[22829+off] {
			t.Fatalf("expected wide forward host_pool port %d in round 1", 22829+off)
		}
	}
}

func TestReverseAggressiveScanHotSwapOnUpdatedHostNAT(t *testing.T) {
	liveHostSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen liveHostSock: %v", err)
	}
	defer liveHostSock.Close()
	liveHostAddr := copyUDPAddr(liveHostSock.LocalAddr().(*net.UDPAddr))

	deadSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen deadSock: %v", err)
	}
	deadAddr := copyUDPAddr(deadSock.LocalAddr().(*net.UDPAddr))
	_ = deadSock.Close()

	room := "hotswap-room"
	token := "hotswap-secret"
	pid := "hotswap01"
	hostFP := strings.Repeat("AA", 32)
	clientFP := strings.Repeat("BB", 32)

	var switched atomic.Bool
	go func() {
		time.Sleep(60 * time.Millisecond)
		switched.Store(true)
	}()

	go func() {
		buf := make([]byte, 2048)
		_ = liveHostSock.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			n, ra, rErr := liveHostSock.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			pkt, ok := decodeVerifiedPunchControlWithPurpose(buf[:n], room, clientFP, "ldq-punch", token)
			if !ok {
				continue
			}
			if pkt.Type == MsgPunchPing {
				pong := ControlPacket{
					Type: MsgPunchPong, Room: room, Role: "host", Mode: ModeP2P,
					CertFP: hostFP, Seq: pkt.Seq, SentNs: pkt.SentNs, PunchID: pid,
				}
				SignControlPacket(&pong, "ldq-punch", token)
				if raw, eErr := encodeControlPacket(pong); eErr == nil {
					_, _ = liveHostSock.WriteToUDP(raw, ra)
				}
			}
		}
	}()

	initialAddrs := make([]*net.UDPAddr, 0, 128)
	for i := 0; i < 128; i++ {
		initialAddrs = append(initialAddrs, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: deadAddr.Port})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	win, err := runReverseAggressiveScanTargetsDynamicWithPurpose(
		ctx, "127.0.0.1", 2*time.Second, room, clientFP, hostFP, "ldq-punch", token, pid,
		initialAddrs, true, nil, "", nil, nil,
		func() ([]*net.UDPAddr, string) {
			if !switched.Load() {
				return initialAddrs, "stale-sig"
			}
			return []*net.UDPAddr{liveHostAddr}, liveHostAddr.String()
		},
	)
	if err != nil || win == nil || win.conn == nil {
		t.Fatalf("expected reverse scan hot-swap to win after updated host_nat seed, got err=%v", err)
	}
	_ = win.conn.Close()
}

func TestRoomDialCoordinatorKeepsEstablishedSessionAlive(t *testing.T) {
	coord := NewRoomDialCoordinator()

	// 1. Successful start must detach slot without canceling returned session context.
	sessCtx, finish1, ok1 := coord.Acquire("room-a", context.Background(), true)
	if !ok1 || sessCtx == nil {
		t.Fatalf("expected initial acquire to succeed")
	}
	// Concurrent non-preempting wallpaper fetch must be rejected while dial is active.
	if _, _, okBg := coord.Acquire("room-a", context.Background(), false); okBg {
		t.Fatalf("expected non-preempting acquire to fail while start dial is active")
	}
	finish1(true)
	if sessCtx.Err() != nil {
		t.Fatalf("expected established session context to stay alive after finish(true), got %v", sessCtx.Err())
	}

	// Re-acquiring later for the same room must not cancel the previous live session context.
	wpCtx, finishWP, okWP := coord.Acquire("room-a", context.Background(), false)
	if !okWP || wpCtx == nil {
		t.Fatalf("expected wallpaper acquire after dial finish to succeed")
	}
	if sessCtx.Err() != nil {
		t.Fatalf("expected prior live session context to stay alive on subsequent acquire, got %v", sessCtx.Err())
	}

	// 2. Preempting an in-flight wallpaper probe must cancel wpCtx cleanly.
	startCtx2, finish2, ok2 := coord.Acquire("room-a", context.Background(), true)
	if !ok2 || startCtx2 == nil {
		t.Fatalf("expected preempting acquire to succeed")
	}
	if wpCtx.Err() == nil {
		t.Fatalf("expected preempted wallpaper dial context to be canceled")
	}
	finishWP(false)
	finish2(false)
	if startCtx2.Err() == nil {
		t.Fatalf("expected failed dial calling finish(false) to cancel startCtx2")
	}
}

func TestSTUNFallbackIPsWhenDNSCanceled(t *testing.T) {
	stunDNSCacheMu.Lock()
	delete(stunDNSCache, "|stun.miwifi.com")
	delete(stunDNSCache, "|stun.chat.bilibili.com")
	stunDNSCacheMu.Unlock()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	ips := resolveDomainIPv4sForBind(canceledCtx, "", "stun.miwifi.com")
	if len(ips) == 0 {
		t.Fatalf("expected static fallback STUN IPs when DNS context is canceled")
	}
	if !ips[0].Equal(net.IPv4(111, 206, 174, 2)) {
		t.Fatalf("expected stun.miwifi.com fallback 111.206.174.2, got %v", ips)
	}

	bili := resolveDomainIPv4sForBind(canceledCtx, "", "stun.chat.bilibili.com")
	if len(bili) == 0 {
		t.Fatalf("expected static fallback STUN IPs for stun.chat.bilibili.com")
	}
	// Verify cache hit returns independent cloned slice.
	ips[0][3] = 99
	ips2 := resolveDomainIPv4sForBind(canceledCtx, "", "stun.miwifi.com")
	if len(ips2) == 0 || ips2[0][3] == 99 {
		t.Fatalf("expected cloned slice from STUN DNS cache, got %v", ips2)
	}
}

func TestPunchBurstPacerCoarseTimerCatchUpAndCancel(t *testing.T) {
	now := time.Unix(1700000000, 0)
	sleeps := 0
	pacer := newPunchBurstPacer(4, 1*time.Millisecond)
	pacer.nowFn = func() time.Time { return now }
	pacer.sleepCtxFn = func(ctx context.Context, d time.Duration) bool {
		if ctx != nil && ctx.Err() != nil {
			return false
		}
		sleeps++
		// Simulate degraded Windows ~15.6ms timer granularity when sleeping 1ms.
		step := d
		if step < 15600*time.Microsecond {
			step = 15600 * time.Microsecond
		}
		now = now.Add(step)
		return true
	}

	start := now
	ctx := context.Background()
	for i := 0; i < 1024; i++ {
		if !pacer.Pace(ctx) {
			t.Fatalf("unexpected pace abort at packet %d", i)
		}
	}
	elapsed := now.Sub(start)
	// Naive time.Sleep(1ms) every 4 packets on 15.6ms ticks would take 256 * 15.6ms = ~4000ms.
	// Deadline-based catch-up must finish 1024 packets well under 450ms while still sleeping periodically.
	if elapsed > 450*time.Millisecond {
		t.Fatalf("expected coarse-timer catch-up to finish 1024 packets <= 450ms, got %v (sleeps=%d)", elapsed, sleeps)
	}
	if sleeps < 15 || sleeps > 30 {
		t.Fatalf("expected bounded periodic sleeps (15..30) to prevent unbounded micro-bursts, got %d", sleeps)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if pacer.Pace(canceledCtx) {
		t.Fatalf("expected Pace to return false immediately on canceled context")
	}
}

func TestBuildAggressiveScanPortsInterleavingAndHostPoolRounds(t *testing.T) {
	testHardSymPortTable = nil
	const base = 34329

	hp1 := buildAggressiveScanPorts(&AggressivePunchPlan{
		Action:   "host_pool",
		BasePort: base,
		PortSpan: 1024,
		Round:    1,
		PortSeed: 123,
	})
	if len(hp1) != 1024 {
		t.Fatalf("expected 1024 ports for host_pool round 1, got %d", len(hp1))
	}
	if hp1[0] != base {
		t.Fatalf("expected hp1[0]==base (%d), got %d", base, hp1[0])
	}
	for off := 0; off < 32; off++ {
		if hp1[off] != base+off {
			t.Fatalf("expected immediate opening hot-zone hp1[%d]==%d, got %d", off, base+off, hp1[off])
		}
	}
	isLocalR1 := func(p int) bool {
		return p >= base-71 && p <= base+519
	}
	seen1 := make(map[int]bool, len(hp1))
	earlyRand1 := 0
	totalRand1 := 0
	for idx, p := range hp1 {
		if p < 1024 || p > 65535 || seen1[p] {
			t.Fatalf("invalid or duplicate host_pool round 1 port %d at idx %d", p, idx)
		}
		seen1[p] = true
		if !isLocalR1(p) {
			totalRand1++
			if idx >= 32 && idx < 256 {
				earlyRand1++
			}
		}
	}
	for off := 0; off <= 519; off++ {
		if !seen1[base+off] {
			t.Fatalf("expected full forward hot-zone port %d in host_pool round 1", base+off)
		}
	}
	if totalRand1 < 420 {
		t.Fatalf("expected >=420 shuffled random ports in host_pool round 1 (span=1024), got %d", totalRand1)
	}
	if earlyRand1 < 60 {
		t.Fatalf("expected shuffled random ports interleaved early in indices [32..255], got only %d", earlyRand1)
	}

	hp2 := buildAggressiveScanPorts(&AggressivePunchPlan{
		Action:   "host_pool",
		BasePort: base,
		PortSpan: 1024,
		Round:    2,
		PortSeed: 456,
	})
	if len(hp2) != 1024 {
		t.Fatalf("expected 1024 ports for host_pool round 2, got %d", len(hp2))
	}
	totalRand2 := 0
	seen2 := make(map[int]bool, len(hp2))
	for _, p := range hp2 {
		if p < 1024 || p > 65535 || seen2[p] {
			t.Fatalf("invalid or duplicate host_pool round 2 port %d", p)
		}
		seen2[p] = true
		if p < base-100 || p > base+600 {
			totalRand2++
		}
	}
	if totalRand2 < 580 {
		t.Fatalf("expected >=580 random ports in host_pool round 2 (span=1024), got %d", totalRand2)
	}

	hs := buildAggressiveScanPorts(&AggressivePunchPlan{
		Action:   "hard_sym",
		BasePort: base,
		PortSpan: 960,
		Round:    1,
		PortSeed: 789,
	})
	if len(hs) != 960 {
		t.Fatalf("expected 960 ports for hard_sym round 1, got %d", len(hs))
	}
	earlyRandHS := 0
	totalRandHS := 0
	for idx, p := range hs {
		if p < base-80 || p > base+280 {
			totalRandHS++
			if idx >= 32 && idx < 256 {
				earlyRandHS++
			}
		}
	}
	if totalRandHS < 580 || earlyRandHS < 100 {
		t.Fatalf("expected hard_sym(960) to interleave >=580 total and >=100 early random ports, got total=%d early=%d", totalRandHS, earlyRandHS)
	}
}

func TestMultiEgressHostSeedsAndAdaptiveSpanUpToFiveIPs(t *testing.T) {
	hostNAT := NATDetectionResult{
		Kind:     NATCone,
		PublicIP: "198.51.100.1",
		BasePort: 34329,
		ObservedAddrs: []string{
			"198.51.100.2:34329",
			"198.51.100.3:41234",
			"198.51.100.4:34329",
			"198.51.100.5:52001",
			"198.51.100.6:52002",
		},
	}
	seeds := collectHostSeedsForReverse(hostNAT, nil)
	if len(seeds) != 5 {
		t.Fatalf("expected 5 distinct host seeds retained (up from old cap of 3), got %d (%v)", len(seeds), seeds)
	}
	scanAddrs, used := buildMultiTargetReverseScanAddrs(seeds, "host_pool", 0, 1024, 1, 9)
	if len(used) != 5 {
		t.Fatalf("expected 5 used seeds in reverse scan, got %d", len(used))
	}
	// Adaptive per-IP span for 5 IPs caps at 640 so total pass stays <= 3200 packets (<800ms at 4000pps).
	if len(scanAddrs) != 5*640 {
		t.Fatalf("expected adaptive 5*640=3200 scanAddrs for 5 host IPs, got %d", len(scanAddrs))
	}
	for i := 0; i < 5; i++ {
		if !scanAddrs[i].IP.Equal(used[i].IP) || scanAddrs[i].Port != used[i].Port {
			t.Fatalf("expected interleaved head seed[%d]=%v, got %v", i, used[i], scanAddrs[i])
		}
	}
}

func startMockFixedSTUNResponder(t *testing.T, mappedIP net.IP, mappedPort int) (*net.UDPAddr, func()) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen mock fixed STUN: %v", err)
	}
	ip4 := mappedIP.To4()
	go func() {
		buf := make([]byte, 512)
		for {
			n, raddr, rErr := conn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if n < 20 || binary.BigEndian.Uint16(buf[0:2]) != 0x0001 || binary.BigEndian.Uint32(buf[4:8]) != stunMagicCookie {
				continue
			}
			out := make([]byte, 32)
			binary.BigEndian.PutUint16(out[0:2], 0x0101)
			binary.BigEndian.PutUint16(out[2:4], 12)
			binary.BigEndian.PutUint32(out[4:8], stunMagicCookie)
			copy(out[8:20], buf[8:20])
			binary.BigEndian.PutUint16(out[20:22], 0x0020)
			binary.BigEndian.PutUint16(out[22:24], 8)
			out[24] = 0
			out[25] = 0x01
			binary.BigEndian.PutUint16(out[26:28], uint16(mappedPort)^uint16(stunMagicCookie>>16))
			out[28] = ip4[0] ^ byte((stunMagicCookie>>24)&0xff)
			out[29] = ip4[1] ^ byte((stunMagicCookie>>16)&0xff)
			out[30] = ip4[2] ^ byte((stunMagicCookie>>8)&0xff)
			out[31] = ip4[3] ^ byte(stunMagicCookie&0xff)
			_, _ = conn.WriteToUDP(out, raddr)
		}
	}()
	return copyUDPAddr(conn.LocalAddr().(*net.UDPAddr)), func() { _ = conn.Close() }
}

func TestAnalyzePerEgressNATSingleHitPreservesLivePortAndDetectsIPHop(t *testing.T) {
	// Case A: Single mux4 observation on 198.51.100.20:34329; extra ephemeral socket returns 198.51.100.20:51822.
	// Must NOT confirm as symmetric (since different local sockets naturally get different external ports on Cone NAT).
	stunSameIP, stopSame := startMockFixedSTUNResponder(t, net.IPv4(198, 51, 100, 20), 51822)
	defer stopSame()

	// Case B: Single mux4 observation on 198.51.100.30:34329; extra socket to SAME STUN target hops to 198.51.100.31:49001.
	// Must confirm 198.51.100.30 as NATHardSym AND surface newly discovered 198.51.100.31:49001.
	stunHopIP, stopHop := startMockFixedSTUNResponder(t, net.IPv4(198, 51, 100, 31), 49001)
	defer stopHop()

	// Case C: Two same-socket observations on 198.51.100.40 with wide port jump -> confirmed NATHardSym.
	stunSymIP, stopSym := startMockFixedSTUNResponder(t, net.IPv4(198, 51, 100, 40), 54000)
	defer stopSym()

	obsByIP := map[string][]*net.UDPAddr{
		"198.51.100.20": {{IP: net.IPv4(198, 51, 100, 20), Port: 34329}},
		"198.51.100.30": {{IP: net.IPv4(198, 51, 100, 30), Port: 34329}},
		"198.51.100.40": {
			{IP: net.IPv4(198, 51, 100, 40), Port: 41000},
			{IP: net.IPv4(198, 51, 100, 40), Port: 49500},
		},
	}
	firstTarget := map[string]*net.UDPAddr{
		"198.51.100.20": stunSameIP,
		"198.51.100.30": stunHopIP,
		"198.51.100.40": stunSymIP,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	results := analyzePerEgressNAT(ctx, "127.0.0.1", obsByIP, firstTarget, "198.51.100.10")
	byIP := make(map[string]EgressNATObservation, len(results))
	for _, r := range results {
		byIP[r.PublicIP] = r
	}

	obsA, okA := byIP["198.51.100.20"]
	if !okA || obsA.Confirmed || obsA.Kind != NATUnknown || obsA.BasePort != 51822 {
		t.Fatalf("expected single-hit same-IP egress unconfirmed/unknown with hint port 51822, got %+v (ok=%v)", obsA, okA)
	}
	obsB, okB := byIP["198.51.100.30"]
	if !okB || !obsB.Confirmed || obsB.Kind != NATHardSym {
		t.Fatalf("expected per-flow IP-hopping egress 198.51.100.30 confirmed as NATHardSym, got %+v (ok=%v)", obsB, okB)
	}
	obsHop, okHop := byIP["198.51.100.31"]
	if !okHop || !obsHop.Confirmed || obsHop.Kind != NATHardSym || obsHop.BasePort != 49001 {
		t.Fatalf("expected newly discovered hopped egress 198.51.100.31:49001 confirmed as NATHardSym, got %+v (ok=%v)", obsHop, okHop)
	}
	obsC, okC := byIP["198.51.100.40"]
	if !okC || !obsC.Confirmed || obsC.Kind != NATHardSym {
		t.Fatalf("expected 2-obs symmetric egress 198.51.100.40 confirmed as NATHardSym, got %+v (ok=%v)", obsC, okC)
	}
}

func TestOrchestrateMultiEgressConeHostSkipsEasySymDetourAndRunsHostPoolFirst(t *testing.T) {
	room := "multi-egress-cone-room"
	secret := "multi-egress-secret"
	clientFP := strings.Repeat("11", 32)
	hostFP := strings.Repeat("22", 32)

	var mu sync.Mutex
	var actions []string

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Simulate multi-egress Host classified as NATCone (primary + secondary public IPv4 in ObservedAddrs)
	// with a Port-Restricted Cone Client. Even before any host socket answers, the very first aggressive
	// plan emitted must be "host_pool" (not "easy_sym" or "reverse_easy").
	_, _ = orchestrateAggressivePunchV4(ctx, aggressiveOrchestratorConfig{
		BindIP:         "127.0.0.1",
		Room:           room,
		ClientFP:       clientFP,
		ExpectedHostFP: hostFP,
		PunchSecret:    secret,
		PunchID:        "pid-multi-egress",
		DirectV4Targets: []*net.UDPAddr{
			{IP: net.IPv4(198, 51, 100, 10), Port: 34329},
			{IP: net.IPv4(198, 51, 100, 20), Port: 34329},
		},
		NoUsableRelay: true,
		ClientNAT: NATDetectionResult{
			Kind:     NATCone,
			PublicIP: "203.0.113.5",
			BasePort: 42000,
		},
		STUNSpecs: []string{},
		GetHostNAT: func() NATDetectionResult {
			return NATDetectionResult{
				Kind:          NATCone,
				PublicIP:      "198.51.100.10",
				BasePort:      34329,
				ObservedAddrs: []string{"198.51.100.10:34329", "198.51.100.20:34329"},
			}
		},
		SendPunchCoordWithLocalAddrs: func(plan AggressivePunchPlan, _ []string, _ bool) {
			mu.Lock()
			actions = append(actions, plan.Action)
			mu.Unlock()
			cancel()
		},
	})

	mu.Lock()
	got := append([]string(nil), actions...)
	mu.Unlock()
	if len(got) == 0 || got[0] != "host_pool" {
		t.Fatalf("expected multi-egress NATCone host to start aggressive punch directly with host_pool, got actions=%v", got)
	}
}

func TestHostPoolMultiEgressLargeBudgetRandomCoverage(t *testing.T) {
	testHardSymPortTable = nil
	if aggressiveHostPoolMaxSize < 256 {
		t.Fatalf("expected aggressiveHostPoolMaxSize >= 256 for multi-egress symmetric NATs, got %d", aggressiveHostPoolMaxSize)
	}

	const base = 36456
	hpR1 := buildAggressiveScanPorts(&AggressivePunchPlan{
		Action:   "host_pool",
		BasePort: base,
		PortSpan: 1280,
		Round:    1,
		PortSeed: 101,
	})
	if len(hpR1) != 1280 {
		t.Fatalf("expected 1280 ports for host_pool round 1, got %d", len(hpR1))
	}
	totalRandR1 := 0
	for _, p := range hpR1 {
		if p < base-100 || p > base+600 {
			totalRandR1++
		}
	}
	if totalRandR1 < 650 {
		t.Fatalf("expected >=650 shuffled random ports at span=1280 round 1, got %d", totalRandR1)
	}

	seeds := []*net.UDPAddr{
		{IP: net.IPv4(58, 251, 27, 194), Port: 55196},
		{IP: net.IPv4(58, 251, 30, 117), Port: 36456},
	}
	addrs, used := buildMultiTargetReverseScanAddrs(seeds, "host_pool", 0, 1280, 1, 202)
	if len(used) != 2 {
		t.Fatalf("expected 2 used seeds, got %d", len(used))
	}
	if len(addrs) != 2560 {
		t.Fatalf("expected 2*1280=2560 scan addrs for 2-egress host_pool, got %d", len(addrs))
	}
}

func TestIdleStandbySoftensMultiEgressAggressivePunch(t *testing.T) {
	run := func(t *testing.T, gentle bool, timeout time.Duration, cancelAfterFirst bool) []AggressivePunchPlan {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		var mu sync.Mutex
		var plans []AggressivePunchPlan
		_, _ = orchestrateAggressivePunchV4(ctx, aggressiveOrchestratorConfig{
			BindIP:         "127.0.0.1",
			Room:           "idle-soft-punch",
			ClientFP:       strings.Repeat("A", 64),
			ExpectedHostFP: strings.Repeat("B", 64),
			PunchSecret:    "idle-soft-sec",
			PunchID:        "pid-idle-soft",
			DirectV4Targets: []*net.UDPAddr{
				{IP: net.IPv4(127, 0, 0, 1), Port: 41001},
			},
			NoUsableRelay: true,
			IdleStandby:   true,
			Gentle:        gentle,
			ClientNAT: NATDetectionResult{
				Kind:     NATCone,
				PublicIP: "127.0.0.1",
				BasePort: 42000,
			},
			STUNSpecs: []string{},
			GetHostNAT: func() NATDetectionResult {
				return NATDetectionResult{
					Kind:     NATHardSym,
					PublicIP: "127.0.0.1",
					BasePort: 41001,
				}
			},
			SendPunchCoordWithLocalAddrs: func(plan AggressivePunchPlan, _ []string, _ bool) {
				mu.Lock()
				plans = append(plans, plan)
				mu.Unlock()
				if cancelAfterFirst {
					cancel()
				}
			},
		})

		mu.Lock()
		defer mu.Unlock()
		return append([]AggressivePunchPlan(nil), plans...)
	}

	t.Run("idle_standby_follows_aggressive_strength", func(t *testing.T) {
		got := run(t, false, 4*time.Second, true)
		if len(got) < 1 {
			t.Fatalf("expected at least 1 host_pool round, got 0")
		}
		if got[0].Action != "host_pool" || got[0].PortSpan != aggressiveHostPoolMaxSize {
			t.Fatalf("expected IdleStandby without Gentle to use full host_pool PortSpan=%d, got %+v", aggressiveHostPoolMaxSize, got[0])
		}
	})

	t.Run("gentle_caps_host_pool_span_and_rounds", func(t *testing.T) {
		got := run(t, true, 4*time.Second, false)
		if len(got) != 1 {
			t.Fatalf("expected Gentle to execute exactly 1 host_pool round, got %d (%+v)", len(got), got)
		}
		if got[0].Action != "host_pool" || got[0].PortSpan != 96 {
			t.Fatalf("expected Gentle host_pool PortSpan=96, got %+v", got[0])
		}
	})
}

func TestHostFirstStaggeredPunchAvoidsInboundFirstNATCollision(t *testing.T) {
	room := "host-first-cgnat-room"
	token := "host-first-cgnat-token"
	srvSecret := "host-first-srv-secret"
	clientFP := strings.Repeat("1a", 32)
	hostFP := strings.Repeat("2b", 32)

	// Local mock NAT probe responder so firstConn learns its exact local address.
	probeSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP probeSrv: %v", err)
	}
	defer probeSrv.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, remote, rErr := probeSrv.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			pkt, dErr := decodeControlPacket(buf[:n])
			if dErr != nil || pkt.Type != MsgNatProbe {
				continue
			}
			resp := ControlPacket{
				Type:     MsgNatProbeResp,
				Room:     pkt.Room,
				Seq:      pkt.Seq,
				Observed: remote.String(),
			}
			SignControlPacket(&resp, "ldq-server", srvSecret)
			if raw, eErr := encodeControlPacket(resp); eErr == nil {
				_, _ = probeSrv.WriteToUDP(raw, remote)
			}
		}
	}()

	runScenario := func(t *testing.T, hostFirstDelay, dur time.Duration) (*aggressivePoolResult, error) {
		t.Helper()
		// Host NAT socket modeling inbound-first 5-tuple collision / silent port remapping:
		// if a client packet arrives BEFORE the host sends outbound to that client addr,
		// the 5-tuple is poisoned and all subsequent packets for that client are dropped.
		hostNAT, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP hostNAT: %v", err)
		}
		defer hostNAT.Close()

		var natMu sync.Mutex
		outboundOpened := make(map[string]bool)
		poisoned := make(map[string]bool)

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		go func() {
			buf := make([]byte, 2048)
			for {
				_ = hostNAT.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
				n, remote, rErr := hostNAT.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				key := remote.String()
				natMu.Lock()
				opened := outboundOpened[key]
				if !opened {
					poisoned[key] = true
				}
				isPoisoned := poisoned[key]
				natMu.Unlock()
				if isPoisoned || !opened {
					continue
				}
				pkt, isEnc, ok := decodeVerifiedPunchControlWithEnc(buf[:n], room, NormalizeFingerprint(clientFP), "ldq-punch", token)
				if !ok || pkt.Type != MsgPunchPing {
					continue
				}
				pong := ControlPacket{
					Type:       MsgPunchPong,
					Room:       room,
					Role:       "host",
					Mode:       ModeP2P,
					ProbeRoute: RouteP2PV4,
					CertFP:     hostFP,
					Seq:        pkt.Seq,
					SentNs:     pkt.SentNs,
					PunchID:    pkt.PunchID,
				}
				if raw, eErr := encodePunchPacketCompat(pong, "ldq-punch", token, isEnc); eErr == nil {
					_, _ = hostNAT.WriteToUDP(raw, remote)
				}
			}
		}()

		callCtx := ctx
		if hostFirstDelay > 0 {
			callCtx = withPunchHostFirstDelay(ctx, hostFirstDelay)
		}
		hostAddr := hostNAT.LocalAddr().(*net.UDPAddr)
		return runAggressivePunchPoolMultiMappedWithPurpose(
			callCtx,
			"127.0.0.1",
			1,
			dur,
			room,
			clientFP,
			hostFP,
			"ldq-punch",
			token,
			"pid-hf-test",
			[]*net.UDPAddr{hostAddr},
			probeSrv.LocalAddr().(*net.UDPAddr),
			srvSecret,
			nil,
			func(pubIP string, basePort int, _ []string) {
				if pubIP == "" || basePort <= 0 {
					return
				}
				key := net.JoinHostPort(pubIP, fmt.Sprintf("%d", basePort))
				// Simulate relay signaling latency (~30ms) before host sends its first outbound packet
				// (which opens the host CGNAT 5-tuple if not already poisoned, while being dropped by
				// client's Port-Restricted Cone until the client sends its own packet).
				go func() {
					time.Sleep(30 * time.Millisecond)
					natMu.Lock()
					if !poisoned[key] {
						outboundOpened[key] = true
					}
					natMu.Unlock()
				}()
			},
		)
	}

	t.Run("client_first_fails_under_inbound_collision", func(t *testing.T) {
		res, err := runScenario(t, 0, 450*time.Millisecond)
		if res != nil && res.conn != nil {
			_ = res.conn.Close()
		}
		if err == nil {
			t.Fatalf("expected client-first punch (hostFirstDelay=0) to fail under inbound-first NAT collision, but it succeeded")
		}
	})

	t.Run("host_first_succeeds_under_inbound_collision", func(t *testing.T) {
		res, err := runScenario(t, 180*time.Millisecond, 1100*time.Millisecond)
		if err != nil {
			t.Fatalf("expected host-first punch to succeed under inbound-first NAT collision, got err=%v", err)
		}
		if res == nil || res.conn == nil {
			t.Fatalf("expected non-nil winning pool result")
		}
		_ = res.conn.Close()
	})
}

func TestHostFirstReverseScanDelaysClientSendAndPicksUpRefreshedTarget(t *testing.T) {
	room := "host-first-rev-room"
	token := "host-first-rev-token"
	clientFP := strings.Repeat("3c", 32)
	hostFP := strings.Repeat("4d", 32)

	oldTarget, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP oldTarget: %v", err)
	}
	defer oldTarget.Close()

	freshTarget, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP freshTarget: %v", err)
	}
	defer freshTarget.Close()

	var oldPkts atomic.Int32
	var freshFirstAt atomic.Int64

	go func() {
		buf := make([]byte, 2048)
		for {
			_ = oldTarget.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, _, rErr := oldTarget.ReadFromUDP(buf); rErr != nil {
				return
			}
			oldPkts.Add(1)
		}
	}()

	go func() {
		buf := make([]byte, 2048)
		for {
			_ = freshTarget.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, remote, rErr := freshTarget.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			freshFirstAt.CompareAndSwap(0, time.Now().UnixNano())
			pkt, isEnc, ok := decodeVerifiedPunchControlWithEnc(buf[:n], room, NormalizeFingerprint(clientFP), "ldq-punch", token)
			if !ok || pkt.Type != MsgPunchPing {
				continue
			}
			pong := ControlPacket{
				Type:       MsgPunchPong,
				Room:       room,
				Role:       "host",
				Mode:       ModeP2P,
				ProbeRoute: RouteP2PV4,
				CertFP:     hostFP,
				Seq:        pkt.Seq,
				SentNs:     pkt.SentNs,
				PunchID:    pkt.PunchID,
			}
			if raw, eErr := encodePunchPacketCompat(pong, "ldq-punch", token, isEnc); eErr == nil {
				_, _ = freshTarget.WriteToUDP(raw, remote)
			}
		}
	}()

	var useFresh atomic.Bool
	var mappedAt atomic.Int64
	oldAddr := oldTarget.LocalAddr().(*net.UDPAddr)
	freshAddr := freshTarget.LocalAddr().(*net.UDPAddr)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ctx = withPunchHostFirstDelay(ctx, 180*time.Millisecond)

	res, err := runReverseAggressiveScanTargetsDynamicWithPurpose(
		ctx,
		"127.0.0.1",
		1200*time.Millisecond,
		room,
		clientFP,
		hostFP,
		"ldq-punch",
		token,
		"pid-hf-rev",
		[]*net.UDPAddr{oldAddr},
		true,
		nil,
		"",
		nil,
		func(_ string, _ int, _ []string) {
			mappedAt.Store(time.Now().UnixNano())
			go func() {
				time.Sleep(35 * time.Millisecond)
				useFresh.Store(true)
			}()
		},
		func() ([]*net.UDPAddr, string) {
			if useFresh.Load() {
				return []*net.UDPAddr{freshAddr}, freshAddr.String()
			}
			return []*net.UDPAddr{oldAddr}, oldAddr.String()
		},
	)
	if err != nil {
		t.Fatalf("expected host-first reverse scan to win on refreshed target, got err=%v", err)
	}
	if res == nil || res.conn == nil {
		t.Fatalf("expected non-nil reverse scan result")
	}
	_ = res.conn.Close()

	if oldPkts.Load() != 0 {
		t.Fatalf("expected 0 packets sent to stale oldTarget during hostFirstDelay, got %d", oldPkts.Load())
	}
	elapsed := time.Duration(freshFirstAt.Load() - mappedAt.Load())
	if elapsed < 120*time.Millisecond {
		t.Fatalf("expected client reverse scan to wait for hostFirstDelay (~180ms), but first packet arrived after only %v", elapsed)
	}
}

func TestSendKeepaliveJoinIncludesStunMultiEgressAddrs(t *testing.T) {
	mockSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP mockSrv: %v", err)
	}
	defer mockSrv.Close()

	slot4, err := newFamilyTransportSlot("v4", "127.0.0.1")
	if err != nil {
		t.Fatalf("newFamilyTransportSlot: %v", err)
	}
	srvAddr := mockSrv.LocalAddr().(*net.UDPAddr)
	ds := buildDualStackSnapshot(slot4, nil)
	defer ds.close()
	sess := &ClientSession{
		cfg: ClientConfig{
			Room:            "keepalive-multi-egress-room",
			Mode:            ModeP2P,
			PeerFingerprint: strings.Repeat("aa", 32),
		},
		identity: &DeviceIdentity{
			Fingerprint: strings.Repeat("bb", 32),
		},
		ds:             ds,
		srvAddrs4:      []*net.UDPAddr{srvAddr},
		srvSecrets:     map[string]string{srvAddr.String(): "srv-secret"},
		stunLocalAddrs: []string{"58.251.30.114:46421", "58.251.30.116:46422"},
	}

	sess.sendKeepaliveJoin()

	_ = mockSrv.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 4096)
	n, _, err := mockSrv.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("ReadFromUDP keepalive join: %v", err)
	}
	pkt, err := decodeControlPacket(buf[:n])
	if err != nil {
		t.Fatalf("decodeControlPacket: %v", err)
	}
	if pkt.Type != MsgJoin {
		t.Fatalf("expected MsgJoin, got %q", pkt.Type)
	}
	if len(pkt.LocalAddrs) < 2 || pkt.LocalAddrs[0] != "58.251.30.114:46421" || pkt.LocalAddrs[1] != "58.251.30.116:46422" {
		t.Fatalf("expected STUN multi-egress addrs at front of keepalive MsgJoin.LocalAddrs, got %v", pkt.LocalAddrs)
	}
}
