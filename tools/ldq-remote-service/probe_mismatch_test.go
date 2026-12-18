package tunnel

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestProbeRejectsUnverifiedMismatchedPongAndVerifiesResponder(t *testing.T) {
	runSubtest := func(t *testing.T, responderRepliesDirectly bool, wantDirectLatency bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()

		const (
			room     = "mismatch-probe-room"
			srvToken = "mismatch-probe-secret"
		)
		hostDir := t.TempDir()
		cliDir := t.TempDir()
		hostID, err := LoadOrCreateIdentity(filepath.Join(hostDir, "host_identity.json"), "host-probe")
		if err != nil {
			t.Fatalf("LoadOrCreateIdentity: %v", err)
		}

		srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP srvConn: %v", err)
		}
		defer srvConn.Close()

		decoyConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP decoyConn: %v", err)
		}
		defer decoyConn.Close()

		altConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP altConn: %v", err)
		}
		defer altConn.Close()

		// Mock P2P-only relay signaling server advertising only decoyConn.
		go func() {
			buf := make([]byte, 8192)
			for {
				n, rAddr, rErr := srvConn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				pkt, decErr := decodeControlPacket(buf[:n])
				if decErr != nil || pkt.Type != MsgHostStatusQuery {
					continue
				}
				reply := ControlPacket{
					Type:          MsgHostStatusReply,
					Room:          pkt.Room,
					Online:        true,
					RelayDisabled: true,
					PeerFP:        hostID.Fingerprint,
					HostName:      "MAC-TEST",
					HostOS:        "darwin",
					Seq:           pkt.Seq,
					Candidates: []CandidateEndpoint{
						{Kind: RouteP2PV4, Addr: decoyConn.LocalAddr().String()},
					},
				}
				SignControlPacket(&reply, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(reply); eErr == nil {
					_, _ = srvConn.WriteToUDP(raw, rAddr)
				}
			}
		}()

		// decoyConn triggers a mismatched-source MsgPunchPong from altConn instead of decoyConn itself.
		go func() {
			buf := make([]byte, 8192)
			for {
				n, rAddr, rErr := decoyConn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				pkt, decErr := decodeControlPacket(buf[:n])
				if decErr != nil || pkt.Type != MsgPunchPing {
					continue
				}
				pong := ControlPacket{
					Type:       MsgPunchPong,
					Room:       pkt.Room,
					Role:       "host",
					Mode:       ModeP2P,
					ProbeRoute: pkt.ProbeRoute,
					CertFP:     hostID.Fingerprint,
					Seq:        pkt.Seq,
					SentNs:     pkt.SentNs,
				}
				SignControlPacket(&pong, "ldq-punch", srvToken)
				if raw, eErr := encodeControlPacket(pong); eErr == nil {
					_, _ = altConn.WriteToUDP(raw, rAddr)
				}
			}
		}()

		// altConn either silently drops direct inbound pings (broken 4-tuple) or confirms them.
		var altPings atomic.Int32
		go func() {
			buf := make([]byte, 8192)
			for {
				n, rAddr, rErr := altConn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				pkt, decErr := decodeControlPacket(buf[:n])
				if decErr != nil || pkt.Type != MsgPunchPing {
					continue
				}
				altPings.Add(1)
				if !responderRepliesDirectly {
					continue
				}
				time.Sleep(10 * time.Millisecond)
				pong := ControlPacket{
					Type:       MsgPunchPong,
					Room:       pkt.Room,
					Role:       "host",
					Mode:       ModeP2P,
					ProbeRoute: pkt.ProbeRoute,
					CertFP:     hostID.Fingerprint,
					Seq:        pkt.Seq,
					SentNs:     pkt.SentNs,
				}
				SignControlPacket(&pong, "ldq-punch", srvToken)
				if raw, eErr := encodeControlPacket(pong); eErr == nil {
					_, _ = altConn.WriteToUDP(raw, rAddr)
				}
			}
		}()

		res := ProbeRemoteHosts(ctx, []HostProbeTarget{
			{
				ProfileID:       "alt-responder-check",
				TransportMode:   "P2P_FIRST",
				ServerAddr:      srvConn.LocalAddr().String(),
				Room:            room,
				Token:           srvToken,
				PeerFingerprint: hostID.Fingerprint,
				IdentityDir:     cliDir,
			},
		})
		if len(res) != 1 {
			t.Fatalf("expected 1 probe result, got %d", len(res))
		}
		if altPings.Load() < 1 {
			t.Fatalf("expected follow-up direct verification ping to actual responder altConn, got %d", altPings.Load())
		}
		if !res[0].Online {
			t.Fatalf("expected host signaling online=true, got %+v", res[0])
		}
		if wantDirectLatency {
			if res[0].LatencyMs <= 0 || (res[0].ProbeRoute != "p2p" && res[0].ProbeRoute != "lan") {
				t.Fatalf("expected positive direct latency on confirmed responder, got %+v", res[0])
			}
		} else if res[0].LatencyMs != 0 {
			t.Fatalf("expected LatencyMs=0 when mismatched responder refuses direct pings, got %+v", res[0])
		}
	}

	t.Run("unverified_mismatched_responder_rejected", func(t *testing.T) {
		runSubtest(t, false, false)
	})
	t.Run("verified_mismatched_responder_succeeds", func(t *testing.T) {
		runSubtest(t, true, true)
	})
}

func TestClientPromotesAndDialsVerifiedMismatchedResponder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const (
		room     = "mismatch-dial-room"
		srvToken = "mismatch-dial-secret"
	)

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

	srv, err := StartServer(ServerConfig{
		ListenAddr:   "127.0.0.1:0",
		Token:        srvToken,
		DisableRelay: true,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(client): %v", err)
	}
	hostSvc, err := StartHost(HostConfig{
		ServerAddr:     srv.Addr().String(),
		Room:           room,
		HostName:       "MAC-MISMATCH",
		Token:          srvToken,
		TargetAddr:     echoLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       hostDir,
		StrictMTLS:     true,
		AutoPinClients: true,
		AllowClients:   []string{cliID.Fingerprint},
		LanPairPort:    -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	time.Sleep(180 * time.Millisecond)

	// decoyConn simulates an advertised IPv6/NAT endpoint (e.g. ...cc77) that does not
	// respond from decoyConn itself and triggers hostSvc's actual socket (e.g. ...61de)
	// to answer instead.
	decoyConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP decoyConn: %v", err)
	}
	defer decoyConn.Close()

	go func() {
		buf := make([]byte, 8192)
		for {
			n, rAddr, rErr := decoyConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			pkt, decErr := decodeControlPacket(buf[:n])
			if decErr != nil || pkt.Type != MsgPunchPing {
				continue
			}
			if !VerifyControlHMAC(&pkt, "ldq-punch", srvToken) {
				continue
			}
			pong := ControlPacket{
				Type:       MsgPunchPong,
				Room:       room,
				Role:       "host",
				Mode:       ModeP2P,
				ProbeRoute: pkt.ProbeRoute,
				CertFP:     hostSvc.Fingerprint(),
				Seq:        pkt.Seq,
				SentNs:     pkt.SentNs,
			}
			SignControlPacket(&pong, "ldq-punch", srvToken)
			if dsCur := hostSvc.currentTransport(); dsCur != nil {
				_ = dsCur.writeControl(pong, rAddr)
			}
		}
	}()

	// Signal proxy between StartClient and StartServer: rewrites all direct host
	// candidates to decoyConn and strips client LocalAddrs so hostSvc does not
	// reach the client first via unsolicited pings.
	cliProxyConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP cliProxyConn: %v", err)
	}
	defer cliProxyConn.Close()

	proxyUpstreamConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP proxyUpstreamConn: %v", err)
	}
	defer proxyUpstreamConn.Close()

	srvUDPAddr := normalizeUDPAddr(srv.Addr())
	var peerMu sync.Mutex
	var lastClientAddr *net.UDPAddr

	go func() {
		buf := make([]byte, 16384)
		for {
			n, rAddr, rErr := cliProxyConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			peerMu.Lock()
			lastClientAddr = copyUDPAddr(rAddr)
			peerMu.Unlock()

			pkt, decErr := decodeControlPacket(buf[:n])
			if decErr != nil {
				_, _ = proxyUpstreamConn.WriteToUDP(buf[:n], srvUDPAddr)
				continue
			}
			if pkt.Type == MsgJoin {
				pkt.LocalAddrs = nil
				pkt.Timestamp = 0
				pkt.Nonce = ""
				pkt.Sig = ""
				SignControlPacket(&pkt, "ldq-server", srvToken)
			}
			if raw, eErr := encodeControlPacket(pkt); eErr == nil {
				_, _ = proxyUpstreamConn.WriteToUDP(raw, srvUDPAddr)
			}
		}
	}()

	go func() {
		buf := make([]byte, 16384)
		for {
			n, rAddr, rErr := proxyUpstreamConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if !sameUDPAddr(normalizeUDPAddr(rAddr), srvUDPAddr) {
				// Drop any unsolicited host->client punch pings sent toward proxyUpstreamConn.
				continue
			}
			peerMu.Lock()
			cliAddr := copyUDPAddr(lastClientAddr)
			peerMu.Unlock()
			if cliAddr == nil {
				continue
			}

			pkt, decErr := decodeControlPacket(buf[:n])
			if decErr == nil && (pkt.Type == MsgPeerInfo || pkt.Type == MsgHostStatusReply) {
				pkt.PeerPublic = ""
				for i := range pkt.Candidates {
					if !isRelayRoute(pkt.Candidates[i].Kind) {
						pkt.Candidates[i].Addr = decoyConn.LocalAddr().String()
					}
				}
				pkt.Timestamp = 0
				pkt.Nonce = ""
				pkt.Sig = ""
				SignControlPacket(&pkt, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(pkt); eErr == nil {
					_, _ = cliProxyConn.WriteToUDP(raw, cliAddr)
				}
				continue
			}
			_, _ = cliProxyConn.WriteToUDP(buf[:n], cliAddr)
		}
	}()

	cliSess, err := StartClient(ctx, ClientConfig{
		ServerAddr:            cliProxyConn.LocalAddr().String(),
		Room:                  room,
		Token:                 srvToken,
		Mode:                  ModeP2P,
		AllowRelayFallback:    false,
		SkipUnreachableRelays: true,
		AggressivePunch:       false,
		LanDiscoveryPort:      -1,
		BindIP:                "127.0.0.1",
		IdentityDir:           cliDir,
		PeerFingerprint:       hostSvc.Fingerprint(),
		DialTimeout:           5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient failed to promote & dial mismatched responder: %v", err)
	}
	defer cliSess.Close()

	st := cliSess.Status()
	if !st.Connected || st.Mode != ModeP2P {
		t.Fatalf("expected connected P2P session, got %+v", st)
	}

	tcpConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", st.LocalPort), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial local tunnel port %d: %v", st.LocalPort, err)
	}
	defer tcpConn.Close()
	_ = tcpConn.SetDeadline(time.Now().Add(3 * time.Second))
	payload := []byte("ldq-mismatched-responder-ok")
	if _, err := tcpConn.Write(payload); err != nil {
		t.Fatalf("write proxy payload: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(tcpConn, got); err != nil {
		t.Fatalf("read proxy echo: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("unexpected proxy echo %q != %q", got, payload)
	}
}

func TestDualStackLocalAddrsExcludesTemporaryV6AndReplacesV6Conn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	c1, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
	if err != nil {
		t.Skipf("IPv6 loopback unavailable in this environment: %v", err)
	}
	c2, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
	if err != nil {
		_ = c1.Close()
		t.Fatalf("listenUDP6Strict c2: %v", err)
	}

	m1 := newMediaMuxPacketConn(c1)
	ds := &dualStackTransport{
		conn6:   c1,
		mux6:    m1,
		tr6:     &quic.Transport{Conn: m1},
		boundV6: "2001:db8:cafe::1",
	}
	defer ds.close()

	addrs := ds.localAddrs()
	wantOnly := formatHostPort("2001:db8:cafe::1", c1.LocalAddr().(*net.UDPAddr).Port)
	if len(addrs) != 1 || addrs[0] != wantOnly {
		t.Fatalf("expected only bound IPv6 %q, got %v", wantOnly, addrs)
	}

	gotPacket := make(chan string, 4)
	ds.startControlLoops(ctx, func(raw []byte, remote *net.UDPAddr, fam string) {
		if fam == "v6" {
			gotPacket <- string(raw)
		}
	})

	port2 := c2.LocalAddr().(*net.UDPAddr).Port
	ds.replaceV6Conn(ctx, c2, func(raw []byte, remote *net.UDPAddr, fam string) {
		if fam == "v6" {
			gotPacket <- fmt.Sprintf("%d:%s", len(raw), fam)
		}
	})
	if ds.port6() != port2 {
		t.Fatalf("expected replaced port %d, got %d", port2, ds.port6())
	}

	// Control packet sent directly to c2 must be pumped by replaceV6Conn's new control loop.
	sender, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
	if err != nil {
		t.Fatalf("listenUDP6Strict sender: %v", err)
	}
	defer sender.Close()
	ping := ControlPacket{Type: MsgPunchPing, Room: "r1", Role: "client", Seq: 7}
	raw, _ := encodeControlPacket(ping)
	_, _ = sender.WriteToUDP(raw, &net.UDPAddr{IP: net.IPv6loopback, Port: port2})

	select {
	case msg := <-gotPacket:
		if !strings.HasSuffix(msg, ":v6") {
			t.Fatalf("unexpected callback payload %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for control packet on replaced v6 socket")
	}
}

func TestHostServiceKeepsStableV6PortWhenV4AckHealthy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()
	srv4, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "v6-hold-tok"})
	if err != nil {
		t.Fatalf("StartServer v4: %v", err)
	}
	defer srv4.Close()
	go func() { _ = srv4.Run(ctx) }()

	// Blackhole IPv6 relay: accepts packets silently and never sends MsgRegistered ACK.
	blackholeV6, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
	if err != nil {
		t.Skipf("IPv6 loopback unavailable in this environment: %v", err)
	}
	defer blackholeV6.Close()

	srv4Addr := formatHostPort("127.0.0.1", srv4.Addr().Port)
	srv6Addr := formatHostPort("::1", blackholeV6.LocalAddr().(*net.UDPAddr).Port)
	host, err := StartHost(HostConfig{
		RelayServers: []RelayServerEntry{
			{Name: "srv4", Addr: srv4Addr, Token: "v6-hold-tok"},
			{Name: "srv6", Addr: srv6Addr, Token: "v6-hold-tok"},
		},
		Room:                "v6-hold-room",
		Token:               "v6-hold-tok",
		HostName:            "HOLD-HOST",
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
		t.Fatalf("listenUDP6Strict host slot6: %v", err)
	}
	m6 := newMediaMuxPacketConn(c6)
	host.dsMu.Lock()
	host.slot6 = &familyTransportSlot{fam: "v6", conn: c6, mux: m6, tr: &quic.Transport{Conn: m6}, bound: "2001:db8::99"}
	host.ds = buildDualStackSnapshot(host.slot4, host.slot6)
	host.dsMu.Unlock()

	host.desiredBindIPsFn = func(bindIP string, wantV4, wantV6 bool) (string, string, bool, bool) {
		return "127.0.0.1", "2001:db8::99", false, true
	}
	initialPort6 := host.LocalPort6()
	host.registerInterval = 30 * time.Millisecond
	host.ackTimeout = 90 * time.Millisecond
	host.rebindCooldownBase = 40 * time.Millisecond

	go func() { _ = host.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		host.healthMu.Lock()
		v4Acked := host.famHealth["v4"] != nil && !host.famHealth["v4"].lastAckAt.IsZero()
		logged := host.famHealth["v6"] != nil && host.famHealth["v6"].unackedLogOnce
		host.healthMu.Unlock()
		if v4Acked && logged {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)

	if host.LocalPort6() != initialPort6 {
		t.Fatalf("expected v6 port %d to stay stable when v4 ACK is healthy, got %d", initialPort6, host.LocalPort6())
	}
}

func TestClientPreJoinDirectHintOrderAndPoisonedV6Recovery(t *testing.T) {
	t.Run("PreJoinDirectHintOpensPinholeBeforeMsgJoin", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()

		echoAddr, stopEcho := startEchoTCPServer(t)
		defer stopEcho()
		srv, err := StartServer(ServerConfig{ListenAddr: "[::1]:0", Token: "prepin-tok"})
		if err != nil {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		defer srv.Close()
		go func() { _ = srv.Run(ctx) }()

		srvProxy, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
		if err != nil {
			t.Fatalf("srvProxy: %v", err)
		}
		defer srvProxy.Close()

		srvRealAddr := normalizeUDPAddr(srv.Addr6())
		var firstJoinNs atomic.Int64
		var cliSigMu sync.Mutex
		var cliSigAddr *net.UDPAddr
		go func() {
			buf := make([]byte, 16384)
			for {
				n, rAddr, rErr := srvProxy.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				if sameUDPAddr(normalizeUDPAddr(rAddr), srvRealAddr) {
					cliSigMu.Lock()
					dst := copyUDPAddr(cliSigAddr)
					cliSigMu.Unlock()
					if dst != nil {
						_, _ = srvProxy.WriteToUDP(buf[:n], dst)
					}
					continue
				}
				cliSigMu.Lock()
				cliSigAddr = copyUDPAddr(rAddr)
				cliSigMu.Unlock()
				if pkt, decErr := decodeControlPacket(buf[:n]); decErr == nil && pkt.Type == MsgJoin && pkt.Role == "client" {
					firstJoinNs.CompareAndSwap(0, time.Now().UnixNano())
				}
				_, _ = srvProxy.WriteToUDP(buf[:n], srvRealAddr)
			}
		}()

		cliDir := t.TempDir()
		cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "test-client")
		if err != nil {
			t.Fatalf("LoadOrCreateIdentity: %v", err)
		}

		hostSvc, err := StartHost(HostConfig{
			ServerAddr:          formatHostPort("::1", srv.Addr6().Port),
			Room:                "prepin-room",
			Token:               "prepin-tok",
			HostName:            "PREPIN-HOST",
			TargetAddr:          echoAddr,
			DisableAutoStreamer: true,
			BindIP:              "::1",
			UseUPnP:             false,
			StateDir:            t.TempDir(),
			StrictMTLS:          true,
			AutoPinClients:      true,
			AllowClients:        []string{cliID.Fingerprint},
			LanPairPort:         -1,
		})
		if err != nil {
			t.Fatalf("StartHost: %v", err)
		}
		defer hostSvc.Close()
		go func() { _ = hostSvc.Run(ctx) }()

		// Wait until host registers cleanly with IPv6 server before starting client.
		regDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(regDeadline) {
			if hostSvc.LocalPort6() > 0 {
				hostSvc.healthMu.Lock()
				acked := hostSvc.famHealth["v6"] != nil && !hostSvc.famHealth["v6"].lastAckAt.IsZero()
				hostSvc.healthMu.Unlock()
				if acked {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
		}

		// Wrap host's v6 port with an observer proxy so we can record exact pre-join direct ping arrival timestamp.
		hintGate, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
		if err != nil {
			t.Fatalf("hintGate: %v", err)
		}
		defer hintGate.Close()
		hostRealV6 := &net.UDPAddr{IP: net.IPv6loopback, Port: hostSvc.LocalPort6()}
		var firstHintPingNs atomic.Int64
		var hintCliMu sync.Mutex
		var hintCliAddr *net.UDPAddr
		go func() {
			buf := make([]byte, 16384)
			for {
				n, rAddr, rErr := hintGate.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				if sameUDPAddr(normalizeUDPAddr(rAddr), hostRealV6) {
					hintCliMu.Lock()
					dst := copyUDPAddr(hintCliAddr)
					hintCliMu.Unlock()
					if dst != nil {
						_, _ = hintGate.WriteToUDP(buf[:n], dst)
					}
					continue
				}
				hintCliMu.Lock()
				hintCliAddr = copyUDPAddr(rAddr)
				hintCliMu.Unlock()
				firstHintPingNs.CompareAndSwap(0, time.Now().UnixNano())
				_, _ = hintGate.WriteToUDP(buf[:n], hostRealV6)
			}
		}()

		cliSess, err := StartClient(ctx, ClientConfig{
			ServerAddr:            formatHostPort("::1", srvProxy.LocalAddr().(*net.UDPAddr).Port),
			Room:                  "prepin-room",
			Token:                 "prepin-tok",
			Mode:                  ModeP2P,
			DirectHintAddrs:       []string{formatHostPort("::1", hintGate.LocalAddr().(*net.UDPAddr).Port)},
			AllowRelayFallback:    false,
			SkipUnreachableRelays: true,
			AggressivePunch:       false,
			LanDiscoveryPort:      -1,
			BindIP:                "::1",
			IdentityDir:           cliDir,
			PeerFingerprint:       hostSvc.Fingerprint(),
			DialTimeout:           4 * time.Second,
		})
		if err != nil {
			t.Fatalf("StartClient with DirectHintAddrs: %v", err)
		}
		defer cliSess.Close()

		pNs := firstHintPingNs.Load()
		jNs := firstJoinNs.Load()
		if pNs == 0 || jNs == 0 || pNs >= jNs {
			t.Fatalf("expected direct hint ping BEFORE MsgJoin (pingNs=%d joinNs=%d)", pNs, jNs)
		}
	})

	t.Run("PoisonedFirstV6SocketRecoversViaFreshSocket", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()

		echoAddr, stopEcho := startEchoTCPServer(t)
		defer stopEcho()
		srv, err := StartServer(ServerConfig{ListenAddr: "[::1]:0", Token: "poison-tok"})
		if err != nil {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		defer srv.Close()
		go func() { _ = srv.Run(ctx) }()

		cliDir := t.TempDir()
		cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "test-client")
		if err != nil {
			t.Fatalf("LoadOrCreateIdentity: %v", err)
		}

		hostSvc, err := StartHost(HostConfig{
			ServerAddr:          formatHostPort("::1", srv.Addr6().Port),
			Room:                "poison-room",
			Token:               "poison-tok",
			HostName:            "POISON-HOST",
			TargetAddr:          echoAddr,
			DisableAutoStreamer: true,
			BindIP:              "::1",
			UseUPnP:             false,
			StateDir:            t.TempDir(),
			StrictMTLS:          true,
			AutoPinClients:      true,
			AllowClients:        []string{cliID.Fingerprint},
			LanPairPort:         -1,
		})
		if err != nil {
			t.Fatalf("StartHost: %v", err)
		}
		defer hostSvc.Close()
		go func() { _ = hostSvc.Run(ctx) }()
		regDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(regDeadline) {
			if hostSvc.LocalPort6() > 0 {
				hostSvc.healthMu.Lock()
				acked := hostSvc.famHealth["v6"] != nil && !hostSvc.famHealth["v6"].lastAckAt.IsZero()
				hostSvc.healthMu.Unlock()
				if acked {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
		}

		// Stateful firewall simulator on ::1: records client's first IPv6 port and drops ALL
		// direct packets from/to that poisoned port; only packets from a fresh second port pass.
		fwGate, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
		if err != nil {
			t.Fatalf("fwGate: %v", err)
		}
		defer fwGate.Close()

		var poisonedPort atomic.Int32
		var freshPort atomic.Int32
		hostRealV6 := &net.UDPAddr{IP: net.IPv6loopback, Port: hostSvc.LocalPort6()}
		var freshCliMu sync.Mutex
		var freshCliAddr *net.UDPAddr
		go func() {
			buf := make([]byte, 16384)
			for {
				n, rAddr, rErr := fwGate.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				nr := normalizeUDPAddr(rAddr)
				if nr == nil {
					continue
				}
				if sameUDPAddr(nr, hostRealV6) {
					freshCliMu.Lock()
					dst := copyUDPAddr(freshCliAddr)
					freshCliMu.Unlock()
					if dst != nil {
						_, _ = fwGate.WriteToUDP(buf[:n], dst)
					}
					continue
				}
				poisonedPort.CompareAndSwap(0, int32(nr.Port))
				if int32(nr.Port) == poisonedPort.Load() {
					// Simulate negative conntrack lock dropping everything on first poisoned 4-tuple.
					continue
				}
				freshPort.CompareAndSwap(0, int32(nr.Port))
				freshCliMu.Lock()
				freshCliAddr = copyUDPAddr(nr)
				freshCliMu.Unlock()
				_, _ = fwGate.WriteToUDP(buf[:n], hostRealV6)
			}
		}()

		cliProxyConn, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
		if err != nil {
			t.Fatalf("cliProxyConn: %v", err)
		}
		defer cliProxyConn.Close()
		upConn, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6loopback, Port: 0})
		if err != nil {
			t.Fatalf("upConn: %v", err)
		}
		defer upConn.Close()

		srvRealAddr := normalizeUDPAddr(srv.Addr6())
		var sigMu sync.Mutex
		var lastSigCli *net.UDPAddr
		go func() {
			buf := make([]byte, 16384)
			for {
				n, rAddr, rErr := cliProxyConn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				sigMu.Lock()
				lastSigCli = copyUDPAddr(rAddr)
				sigMu.Unlock()
				if pkt, decErr := decodeControlPacket(buf[:n]); decErr == nil && pkt.Type == MsgJoin {
					pkt.LocalAddrs = nil
					pkt.Timestamp = 0
					pkt.Nonce = ""
					pkt.Sig = ""
					SignControlPacket(&pkt, "ldq-server", "poison-tok")
					if raw, eErr := encodeControlPacket(pkt); eErr == nil {
						_, _ = upConn.WriteToUDP(raw, srvRealAddr)
						continue
					}
				}
				_, _ = upConn.WriteToUDP(buf[:n], srvRealAddr)
			}
		}()
		go func() {
			buf := make([]byte, 16384)
			for {
				n, rAddr, rErr := upConn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				if !sameUDPAddr(normalizeUDPAddr(rAddr), srvRealAddr) {
					continue
				}
				sigMu.Lock()
				dst := copyUDPAddr(lastSigCli)
				sigMu.Unlock()
				if dst == nil {
					continue
				}
				if pkt, decErr := decodeControlPacket(buf[:n]); decErr == nil && (pkt.Type == MsgRegistered || pkt.Type == MsgPeerInfo || pkt.Type == MsgHostStatusReply) {
					pkt.PeerPublic = ""
					pkt.LocalAddrs = nil
					for i := range pkt.Candidates {
						if !isRelayRoute(pkt.Candidates[i].Kind) {
							pkt.Candidates[i].Addr = formatHostPort("::1", fwGate.LocalAddr().(*net.UDPAddr).Port)
						}
					}
					pkt.Timestamp = 0
					pkt.Nonce = ""
					pkt.Sig = ""
					SignControlPacket(&pkt, "ldq-server", "poison-tok")
					if raw, eErr := encodeControlPacket(pkt); eErr == nil {
						_, _ = cliProxyConn.WriteToUDP(raw, dst)
						continue
					}
				}
				_, _ = cliProxyConn.WriteToUDP(buf[:n], dst)
			}
		}()

		cliSess, err := StartClient(ctx, ClientConfig{
			ServerAddr:            formatHostPort("::1", cliProxyConn.LocalAddr().(*net.UDPAddr).Port),
			Room:                  "poison-room",
			Token:                 "poison-tok",
			Mode:                  ModeP2P,
			AllowRelayFallback:    false,
			SkipUnreachableRelays: true,
			AggressivePunch:       false,
			LanDiscoveryPort:      -1,
			BindIP:                "::1",
			IdentityDir:           cliDir,
			PeerFingerprint:       hostSvc.Fingerprint(),
			DialTimeout:           5 * time.Second,
		})
		if err != nil {
			t.Fatalf("StartClient failed to recover via fresh IPv6 socket: %v", err)
		}
		defer cliSess.Close()

		st := cliSess.Status()
		if !st.Connected || st.Mode != ModeP2P || st.ActiveFamily != "v6" {
			t.Fatalf("expected connected IPv6 P2P session, got %+v", st)
		}
		if poisonedPort.Load() == 0 || freshPort.Load() == 0 || poisonedPort.Load() == freshPort.Load() {
			t.Fatalf("expected fresh IPv6 socket port rotation (poisoned=%d fresh=%d)", poisonedPort.Load(), freshPort.Load())
		}

		tcpConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", st.LocalPort), 3*time.Second)
		if err != nil {
			t.Fatalf("Dial local tunnel port: %v", err)
		}
		defer tcpConn.Close()
		_ = tcpConn.SetDeadline(time.Now().Add(3 * time.Second))
		payload := []byte("ldq-poisoned-v6-recovery-ok")
		if _, err := tcpConn.Write(payload); err != nil {
			t.Fatalf("write payload: %v", err)
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(tcpConn, got); err != nil {
			t.Fatalf("read echo: %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("unexpected echo %q != %q", got, payload)
		}
	})
}

func TestProbeSlowRelayDNSBudgetDoesNotStarveFastRelays(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	const (
		room      = "slow-dns-probe-room"
		roomToken = "slow-dns-room-tok"
		srvToken  = "slow-dns-srv-tok"
	)
	hostDir := t.TempDir()
	cliDir := t.TempDir()
	hostID, err := LoadOrCreateIdentity(filepath.Join(hostDir, "host_identity.json"), "slow-dns-host")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP srvConn: %v", err)
	}
	defer srvConn.Close()
	srvPort := srvConn.LocalAddr().(*net.UDPAddr).Port

	expectedCtrl := RemoteControllerInfo{
		SessionID:   "s10-tab",
		ClientFP:    "98f0dd3e29444364",
		DeviceName:  "HUAWEI Tab S9 Plus",
		DeviceType:  "android",
		HostOS:      "android",
		Protocol:    "stream",
		StartedAtMs: 1797559541592,
	}
	blob := SealHostControlStatusWithMeta(room, hostID.Fingerprint, roomToken, 7, "windows", []RemoteControllerInfo{expectedCtrl})
	if blob == "" {
		t.Fatal("expected non-empty CtrlStatusBlob")
	}

	go func() {
		buf := make([]byte, 8192)
		for {
			n, rAddr, rErr := srvConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			pkt, decErr := decodeControlPacket(buf[:n])
			if decErr != nil || pkt.Type != MsgHostStatusQuery {
				continue
			}
			reply := ControlPacket{
				Type:           MsgHostStatusReply,
				Room:           pkt.Room,
				Online:         true,
				PeerFP:         hostID.Fingerprint,
				HostName:       "HUAWEI",
				HostOS:         "windows",
				CtrlStatusBlob: blob,
				Seq:            pkt.Seq,
				SentNs:         pkt.SentNs,
				RelayRttMs:     12,
			}
			SignControlPacket(&reply, "ldq-server", srvToken)
			if raw, eErr := encodeControlPacket(reply); eErr == nil {
				_, _ = srvConn.WriteToUDP(raw, rAddr)
			}
		}
	}()

	origLookup := dnsLookupDualStackFn
	defer func() { dnsLookupDualStackFn = origLookup }()
	dnsLookupDualStackFn = func(lookupCtx context.Context, host string) ([]net.IP, error) {
		if host == "slow-dns.test" {
			<-lookupCtx.Done()
			return nil, lookupCtx.Err()
		}
		if host == "fast-dns.test" {
			return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
		}
		return nil, fmt.Errorf("unexpected host %s", host)
	}

	results := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:               "win-pc",
			TransportMode:           "P2P_FIRST",
			Room:                    room,
			Token:                   roomToken,
			PeerFingerprint:         hostID.Fingerprint,
			LanDiscoveryPort:        -1,
			DisableOverlayDiscovery: true,
			BindIP:                  "127.0.0.1",
			IdentityDir:             cliDir,
			RelayServers: []RelayServerEntry{
				{Name: "Slow", Addr: fmt.Sprintf("slow-dns.test:%d", srvPort), Token: srvToken},
				{Name: "Fast", Addr: fmt.Sprintf("fast-dns.test:%d", srvPort), Token: srvToken},
			},
		},
	})
	if len(results) != 1 {
		t.Fatalf("expected 1 probe result, got %d", len(results))
	}
	res := results[0]
	if !res.Online {
		t.Fatalf("expected fast relay to succeed despite slow sibling DNS, got %+v", res)
	}
	if len(res.ActiveControllers) != 1 || res.ActiveControllers[0].SessionID != expectedCtrl.SessionID {
		t.Fatalf("expected ActiveControllers=%+v preserved, got %+v", expectedCtrl, res.ActiveControllers)
	}
}
