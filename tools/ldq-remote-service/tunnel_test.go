package tunnel

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestControlPacketAntiReplayAndHMAC(t *testing.T) {
	pkt := ControlPacket{
		Type:   MsgRegister,
		Room:   "room-1",
		Role:   "host",
		CertFP: strings.Repeat("AB", 32),
	}
	SignControlPacket(&pkt, "ldq-server", "srv-secret")

	raw, err := encodeControlPacket(pkt)
	if err != nil {
		t.Fatalf("encodeControlPacket: %v", err)
	}
	if !isControlPacket(raw) {
		t.Fatalf("expected isControlPacket=true")
	}
	if (raw[0] & 0x40) != 0 {
		t.Fatalf("control magic must clear QUIC fixed bit 0x40, got 0x%02x", raw[0])
	}

	dec, err := decodeControlPacket(raw)
	if err != nil || dec.Room != "room-1" {
		t.Fatalf("decode failed: %+v err=%v", dec, err)
	}
	if !VerifyControlHMAC(&dec, "ldq-server", "srv-secret") {
		t.Fatalf("expected valid HMAC")
	}
	if VerifyControlHMAC(&dec, "ldq-server", "wrong-secret") {
		t.Fatalf("expected HMAC to fail with wrong secret")
	}
	tampered := dec
	tampered.PeerPublic = "6.6.6.6:666"
	if VerifyControlHMAC(&tampered, "ldq-server", "srv-secret") {
		t.Fatalf("expected tampered packet HMAC to fail")
	}

	rg := NewReplayGuard()
	if err := rg.CheckAndRecord("srv:127.0.0.1", dec.Timestamp, dec.Nonce); err != nil {
		t.Fatalf("first nonce check failed: %v", err)
	}
	if err := rg.CheckAndRecord("srv:127.0.0.1", dec.Timestamp, dec.Nonce); err == nil {
		t.Fatalf("expected replayed nonce to be rejected")
	}
	staleTs := time.Now().Add(-5 * time.Minute).UnixMilli()
	if err := rg.CheckAndRecord("srv:127.0.0.1", staleTs, NewNonceHex()); err == nil {
		t.Fatalf("expected stale timestamp packet to be rejected")
	}
}

func startEchoTCPServer(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo tcp: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func verifyProxyEcho(t *testing.T, port int) {
	t.Helper()
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(port)), 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxied port %d: %v", port, err)
	}
	defer c.Close()

	payload := bytes.Repeat([]byte("RDP-FRAME-PIXEL-DATA-0123456789ABCDEF"), 128)
	doneW := make(chan error, 1)
	go func() {
		_, err := c.Write(payload)
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		doneW <- err
	}()

	got, err := io.ReadAll(c)
	if err != nil {
		t.Fatalf("read proxied echo: %v", err)
	}
	if werr := <-doneW; werr != nil {
		t.Fatalf("write proxied echo: %v", werr)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("echo mismatch: got %d bytes, want %d bytes", len(got), len(payload))
	}
}

func TestEndToEndMutualTLSP2PRelayAndPinning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	hostDir := t.TempDir()
	clientDir := t.TempDir()
	rogueClientDir := t.TempDir()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "secret-123",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := StartHost(HostConfig{
		ServerAddr:     srv.Addr().String(),
		Room:           "win-lab",
		Token:          "secret-123",
		TargetAddr:     echoAddr,
		BindIP:         "127.0.0.1",
		UseUPnP:        false,
		StateDir:       hostDir,
		AutoPinClients: true,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// 1. First P2P connection verifies mTLS + TLS-EKM mutual proof and returns host fingerprint.
	p2pClient, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "win-lab",
		Token:              "secret-123",
		Mode:               ModeP2P,
		AllowRelayFallback: false,
		BindIP:             "127.0.0.1",
		IdentityDir:        clientDir,
	})
	if err != nil {
		t.Fatalf("StartClient P2P failed: %v", err)
	}
	stP2P := p2pClient.Status()
	if stP2P.Mode != ModeP2P || !stP2P.Connected {
		t.Fatalf("expected connected P2P mode, got %+v", stP2P)
	}
	if stP2P.PeerFingerprint != host.Fingerprint() {
		t.Fatalf("expected peerFingerprint %s, got %s", host.Fingerprint(), stP2P.PeerFingerprint)
	}
	verifyProxyEcho(t, stP2P.LocalPort)
	_ = p2pClient.Close()

	// 2. Subsequent Relay connection with pinned PeerFingerprint succeeds through signed server relay.
	relayClient, err := StartClient(ctx, ClientConfig{
		ServerAddr:      srv.Addr().String(),
		Room:            "win-lab",
		Token:           "secret-123",
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     clientDir,
		PeerFingerprint: stP2P.PeerFingerprint,
	})
	if err != nil {
		t.Fatalf("StartClient Relay failed: %v", err)
	}
	stRelay := relayClient.Status()
	if stRelay.Mode != ModeRelay || !stRelay.Connected {
		t.Fatalf("expected connected Relay mode, got %+v", stRelay)
	}
	verifyProxyEcho(t, stRelay.LocalPort)
	_ = relayClient.Close()

	// 3. Wrong PeerFingerprint (MitM simulation) must be rejected immediately.
	_, pinErr := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "win-lab",
		Token:              "secret-123",
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        clientDir,
		PeerFingerprint:    strings.Repeat("DE", 32),
	})
	if pinErr == nil {
		t.Fatalf("expected mismatched PeerFingerprint to be rejected")
	}

	// 4. Wrong token is rejected immediately (server drops or mutual auth fails).
	_, badErr := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "win-lab",
		Token:              "wrong-token",
		Mode:               ModeRelay,
		AllowRelayFallback: false,
		BindIP:             "127.0.0.1",
		IdentityDir:        rogueClientDir,
		PunchTimeout:       300 * time.Millisecond,
	})
	if badErr == nil {
		t.Fatalf("expected wrong token to fail")
	}
}

func TestStrictAllowlistAndStreamBarrier(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	hostDir := t.TempDir()
	allowedDir := t.TempDir()
	strangerDir := t.TempDir()

	allowedID, err := LoadOrCreateIdentity(filepath.Join(allowedDir, "client_identity.json"), "allowed")
	if err != nil {
		t.Fatalf("create allowed identity: %v", err)
	}

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := StartHost(HostConfig{
		ServerAddr:   srv.Addr().String(),
		Room:         "strict-room",
		Token:        "tok",
		TargetAddr:   echoAddr,
		BindIP:       "127.0.0.1",
		UseUPnP:      false,
		StateDir:     hostDir,
		AllowClients: []string{allowedID.Fingerprint},
		StrictMTLS:   true,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// Allowed client cert succeeds.
	okClient, err := StartClient(ctx, ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "strict-room",
		Token:       "tok",
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: allowedDir,
	})
	if err != nil {
		t.Fatalf("allowed client failed: %v", err)
	}
	verifyProxyEcho(t, okClient.LocalPort())
	_ = okClient.Close()

	// Rogue client cert EVEN WITH THE RIGHT TOKEN is rejected by StrictMTLS allowlist.
	_, rogueErr := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "strict-room",
		Token:              "tok",
		Mode:               ModeRelay,
		AllowRelayFallback: false,
		BindIP:             "127.0.0.1",
		IdentityDir:        strangerDir,
		PunchTimeout:       300 * time.Millisecond,
	})
	if rogueErr == nil {
		t.Fatalf("expected non-whitelisted client cert to be rejected in StrictMTLS mode")
	}

	// Direct QUIC dialer trying streamTypeTCP without authenticating Stream 0 is dropped cleanly.
	rawAddr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: host.LocalPort()}
	tlsCfg := &tls.Config{
		Certificates:       []tls.Certificate{allowedID.TLSCert},
		InsecureSkipVerify: true,
		NextProtos:         []string{quicALPN},
		MinVersion:         tls.VersionTLS13,
	}
	qConn, err := quic.DialAddr(ctx, rawAddr.String(), tlsCfg, defaultQUICConfig())
	if err == nil {
		st, openErr := qConn.OpenStreamSync(ctx)
		if openErr == nil {
			_, _ = st.Write([]byte{streamTypeTCP, 'G', 'E', 'T'})
			buf := make([]byte, 8)
			_, readErr := st.Read(buf)
			if readErr == nil {
				t.Fatalf("expected unauthenticated TCP stream to be closed by host")
			}
		}
		_ = qConn.CloseWithError(0, "done")
	}
}

func TestP2PAutoFallbackToRelayWhenPunchFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := StartHost(HostConfig{
		ServerAddr: srv.Addr().String(),
		Room:       "fallback-lab",
		Token:      "tok",
		TargetAddr: echoAddr,
		BindIP:     "127.0.0.1",
		UseUPnP:    false,
		StateDir:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	host.ignorePunch = true
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "fallback-lab",
		Token:              "tok",
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PunchTimeout:       350 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient P2P fallback: %v", err)
	}
	defer cli.Close()
	st := cli.Status()
	if st.Mode != ModeRelay || st.ActiveRoute != RouteRelayV4 ||
		!strings.Contains(st.ModeLabel, "Relay") || !strings.Contains(st.ModeLabel, "自动") {
		t.Fatalf("expected relay fallback, got %+v", st)
	}
	verifyProxyEcho(t, cli.LocalPort())
}

func TestDirectStreamMultiplexOverQUIC(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Simulated Windows DirectStream encoder speaking framed packets on TCP.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake streamer: %v", err)
	}
	defer ln.Close()

	helloGot := make(chan []byte, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		msgType, payload, err := readFramedPacket(conn)
		if err == nil && msgType == 0x10 {
			helloGot <- payload
		}
		_ = writeFramedPacket(conn, 0x02, []byte{0x07, 0x80, 0x04, 0x38, 0x07, 0x80, 0x04, 0x38, 60, 1})
		// IDR GOP 1 + P-frame GOP 1 -> should flow over UniStream #1
		_ = writeFramedPacket(conn, streamMsgVideoFrame, append([]byte{streamVideoFlagIDR, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 1}, bytes.Repeat([]byte("A"), 2048)...))
		_ = writeFramedPacket(conn, streamMsgVideoFrame, append([]byte{0x00, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 2}, bytes.Repeat([]byte("B"), 1024)...))
		// Cursor update -> flows over datagram/control lane
		_ = writeFramedPacket(conn, 0x03, []byte{0x01, 0x00, 0x10, 0x00, 0x20, 0, 0, 0, 0, 0, 0, 0, 0})
		time.Sleep(15 * time.Millisecond)
		// IDR GOP 2 -> should open UniStream #2 without tearing
		_ = writeFramedPacket(conn, streamMsgVideoFrame, append([]byte{streamVideoFlagIDR, 0, 0, 0, 0, 0, 0, 0, 3, 0, 0, 0, 3}, bytes.Repeat([]byte("C"), 2048)...))
		time.Sleep(300 * time.Millisecond)
	}()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "stream-lab",
		Token:               "tok",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    ln.Addr().String(),
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		UseUPnP:             false,
		StateDir:            t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:   srv.Addr().String(),
		Room:         "stream-lab",
		Token:        "tok",
		Mode:         ModeP2P,
		BindIP:       "127.0.0.1",
		IdentityDir:  t.TempDir(),
		PunchTimeout: 1 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer cli.Close()

	if cli.LocalStreamPort() <= 0 || cli.Status().LocalStreamPort != cli.LocalStreamPort() {
		t.Fatalf("invalid LocalStreamPort: %d vs %+v", cli.LocalStreamPort(), cli.Status())
	}

	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(cli.LocalStreamPort())), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local stream port: %v", err)
	}
	defer c.Close()

	helloReq := []byte{0x07, 0x80, 0x04, 0x38, 60, 12, 1}
	if err := writeFramedPacket(c, 0x10, helloReq); err != nil {
		t.Fatalf("write HELLO: %v", err)
	}
	select {
	case got := <-helloGot:
		if !bytes.Equal(got, helloReq) {
			t.Fatalf("HELLO mismatch: %x", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for HELLO on host streamer")
	}

	gotInfo := false
	gotCursor := false
	videoCount := 0
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && (!gotInfo || !gotCursor || videoCount < 3) {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		mt, payload, err := readFramedPacket(c)
		if err != nil {
			t.Fatalf("readFramedPacket failed (info=%v cur=%v vid=%d): %v", gotInfo, gotCursor, videoCount, err)
		}
		switch mt {
		case 0x02:
			gotInfo = len(payload) == 10
		case 0x03:
			gotCursor = len(payload) == 13
		case streamMsgVideoFrame:
			videoCount++
		}
	}
	if !gotInfo || !gotCursor || videoCount < 3 {
		t.Fatalf("missing multiplexed packets: gotInfo=%v gotCursor=%v videoCount=%d", gotInfo, gotCursor, videoCount)
	}
}

func TestDirectStreamClosePropagatesWithoutDeadlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	// StreamTargetAddr="off" causes host to immediately reject & close streamTypeStreamCtrl.
	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "close-lab",
		Token:               "tok",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:   srv.Addr().String(),
		Room:         "close-lab",
		Token:        "tok",
		Mode:         ModeP2P,
		BindIP:       "127.0.0.1",
		IdentityDir:  t.TempDir(),
		PunchTimeout: 1 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer cli.Close()

	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(cli.LocalStreamPort())), 2*time.Second)
	if err != nil {
		t.Fatalf("dial local stream port: %v", err)
	}
	defer c.Close()

	_ = writeFramedPacket(c, 0x10, []byte{0x07, 0x80, 0x04, 0x38, 60, 12, 1})
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, rErr := readFramedPacket(c)
	if rErr == nil {
		t.Fatalf("expected immediate EOF when host rejects DirectStream, got nil")
	}
	if ne, ok := rErr.(net.Error); ok && ne.Timeout() {
		t.Fatalf("expected immediate EOF instead of read timeout deadlock: %v", rErr)
	}
}

func startDelayedUDPProxy(t *testing.T, target *net.UDPAddr, oneWayDelay time.Duration) *net.UDPAddr {
	t.Helper()
	ln, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen delayed udp proxy: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	upConn, err := net.DialUDP("udp4", nil, target)
	if err != nil {
		t.Fatalf("dial delayed udp target: %v", err)
	}
	t.Cleanup(func() { _ = upConn.Close() })

	var addrMu sync.Mutex
	var clientAddr *net.UDPAddr
	go func() {
		buf := make([]byte, 65536)
		for {
			n, from, err := ln.ReadFromUDP(buf)
			if err != nil {
				return
			}
			addrMu.Lock()
			clientAddr = copyUDPAddr(from)
			addrMu.Unlock()
			pkt := append([]byte(nil), buf[:n]...)
			go func(b []byte) {
				time.Sleep(oneWayDelay)
				_, _ = upConn.Write(b)
			}(pkt)
		}
	}()
	go func() {
		buf := make([]byte, 65536)
		for {
			n, err := upConn.Read(buf)
			if err != nil {
				return
			}
			addrMu.Lock()
			ca := copyUDPAddr(clientAddr)
			addrMu.Unlock()
			if ca == nil {
				continue
			}
			pkt := append([]byte(nil), buf[:n]...)
			go func(b []byte, dst *net.UDPAddr) {
				time.Sleep(oneWayDelay)
				_, _ = ln.WriteToUDP(b, dst)
			}(pkt, ca)
		}
	}()
	return ln.LocalAddr().(*net.UDPAddr)
}

func TestHighRTTLargeKeyframeDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake streamer: %v", err)
	}
	defer ln.Close()

	const expectedIDRLen = 13 + 720500
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _ = readFramedPacket(conn)
		_ = writeFramedPacket(conn, 0x02, []byte{0x0a, 0xf0, 0x06, 0xd8, 0x0a, 0xf0, 0x06, 0xd8, 30, 1})
		idr := append([]byte{streamVideoFlagIDR, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 1}, bytes.Repeat([]byte("K"), 720500)...)
		_ = writeFramedPacket(conn, streamMsgVideoFrame, idr)
		for seq := 2; seq <= 6; seq++ {
			time.Sleep(33 * time.Millisecond)
			pf := append([]byte{0x00, 0, 0, 0, 0, 0, 0, 0, byte(seq), 0, 0, 0, byte(seq)}, bytes.Repeat([]byte("P"), 1200)...)
			_ = writeFramedPacket(conn, streamMsgVideoFrame, pf)
		}
		time.Sleep(time.Second)
	}()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	proxyAddr := startDelayedUDPProxy(t, srv.Addr(), 25*time.Millisecond) // ~50ms RTT

	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "rtt-lab",
		Token:               "tok",
		StreamTargetAddr:    ln.Addr().String(),
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:         proxyAddr.String(),
		Room:               "rtt-lab",
		Token:              "tok",
		Mode:               ModeRelay,
		AllowRelayFallback: false,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PunchTimeout:       time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer cli.Close()

	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(cli.LocalStreamPort())), 3*time.Second)
	if err != nil {
		t.Fatalf("dial stream: %v", err)
	}
	defer c.Close()

	_ = writeFramedPacket(c, 0x10, []byte{0x0a, 0xf0, 0x06, 0xd8, 30, 30, 1})
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	gotIDR := false
	gotP := 0
	for i := 0; i < 5; i++ {
		mt, pl, err := readFramedPacket(c)
		if err != nil {
			t.Fatalf("pkt %d read err (gotIDR=%v gotP=%d): %v", i, gotIDR, gotP, err)
		}
		if mt == streamMsgVideoFrame {
			if len(pl) == expectedIDRLen && (pl[0]&streamVideoFlagIDR) != 0 {
				gotIDR = true
			} else {
				gotP++
			}
		}
	}
	if !gotIDR || gotP == 0 {
		t.Fatalf("expected large 720KB IDR and following P-frames over 50ms RTT, gotIDR=%v gotP=%d", gotIDR, gotP)
	}
}

func TestServiceBuildArgsStateDirAndLogs(t *testing.T) {
	if _, err := BuildServiceRunArgs(ServiceInstallOptions{}); err == nil {
		t.Fatalf("expected error when ServerAddr is empty")
	}

	explicit := filepath.Join(t.TempDir(), "state dir")
	resolved, err := ResolveServiceStateDir(explicit)
	if err != nil || !filepath.IsAbs(resolved) || resolved != explicit {
		t.Fatalf("ResolveServiceStateDir(%q) = %q, %v", explicit, resolved, err)
	}

	args, err := BuildServiceRunArgs(ServiceInstallOptions{
		ServerAddr:     "1.2.3.4:34880",
		Room:           "win-pc",
		Token:          "-lead-dash-secret",
		UseUPnP:        true,
		StateDir:       explicit,
		AllowClients:   []string{strings.Repeat("AB", 32)},
		StrictMTLS:     true,
		AutoPinClients: false,
	})
	if err != nil {
		t.Fatalf("BuildServiceRunArgs failed: %v", err)
	}
	if len(args) < 4 || args[0] != "service" || args[1] != "run" {
		t.Fatalf("unexpected service prefix args: %v", args)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-server=1.2.3.4:34880",
		"-state-dir=" + explicit,
		"-strict-mtls=true",
		"-auto-pin=false",
		"-allow-client=" + strings.Repeat("AB", 32),
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected args to contain %q, got %v", want, args)
		}
	}
	for _, forbidden := range []string{"-token=", "-server-token="} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("expected BuildServiceRunArgs to omit plaintext %q from SCM args, got %v", forbidden, args)
		}
	}

	logPath := filepath.Join(t.TempDir(), "service.log")
	if err := writeTestFile(logPath, "l1\r\nl2\r\nl3\r\nl4\r\nl5\r\n"); err != nil {
		t.Fatalf("writeTestFile: %v", err)
	}
	tail, err := ReadLastLogLines(logPath, 2)
	if err != nil || len(tail) != 2 || tail[0] != "l4" || tail[1] != "l5" {
		t.Fatalf("ReadLastLogLines(2) = %v, %v", tail, err)
	}
}

func TestHostSpecialActionForwardsToStreamerWithoutSASEvent(t *testing.T) {
	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock streamer: %v", err)
	}
	defer ln.Close()

	forwardedCh := make(chan byte, 4)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = writeFramedPacket(conn, 0x03, []byte{0x07, 0x80, 0x04, 0x38, 0x07, 0x80, 0x04, 0x38, 60, 1})
		for {
			mt, pl, err := readFramedPacket(conn)
			if err != nil {
				return
			}
			if mt == streamMsgSpecialAction && len(pl) > 0 {
				forwardedCh <- pl[0]
			}
		}
	}()

	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "sas-pass",
		Token:               "tok",
		StreamTargetAddr:    ln.Addr().String(),
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "sas-pass",
		Token:              "tok",
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PunchTimeout:       time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer cli.Close()

	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(cli.LocalStreamPort())), 3*time.Second)
	if err != nil {
		t.Fatalf("dial stream: %v", err)
	}
	defer c.Close()

	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	mt, _, err := readFramedPacket(c)
	if err != nil || mt != 0x03 {
		t.Fatalf("expected initial MSG_VIDEO_INFO, got mt=%d err=%v", mt, err)
	}

	_ = writeFramedPacket(c, streamMsgSpecialAction, []byte{streamSpecialCtrlAltDel})
	select {
	case act := <-forwardedCh:
		if act != streamSpecialCtrlAltDel {
			t.Fatalf("expected action %d, got %d", streamSpecialCtrlAltDel, act)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for forwarded special action")
	}
}

func TestForwardTCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "fwd-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	host, err := StartHost(HostConfig{
		ServerAddr:     srv.Addr().String(),
		Room:           "fwd-room",
		Token:          "fwd-tok",
		TargetAddr:     echoAddr,
		BindIP:         "127.0.0.1",
		StateDir:       t.TempDir(),
		AutoPinClients: true,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "fwd-room",
		Token:       "fwd-tok",
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer cli.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go cli.ForwardTCP(ctx, c)
		}
	}()

	verifyProxyEcho(t, ln.Addr().(*net.TCPAddr).Port)
}

func TestReadLastLogLinesLargeTail(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "service.log")
	var sb strings.Builder
	for i := 0; i < 6000; i++ {
		sb.WriteString("2026/11/25 10:00:00 [host] sample-log-line-")
		sb.WriteString(itoaPort(i))
		sb.WriteString(" payload=0123456789abcdefghijklmnopqrstuvwxyz\r\n")
	}
	if err := os.WriteFile(logPath, []byte(sb.String()), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	lines, err := ReadLastLogLines(logPath, 50)
	if err != nil {
		t.Fatalf("ReadLastLogLines: %v", err)
	}
	if len(lines) != 50 {
		t.Fatalf("expected 50 lines, got %d", len(lines))
	}
	if !strings.Contains(lines[0], "sample-log-line-5950") || !strings.Contains(lines[49], "sample-log-line-5999") {
		t.Fatalf("unexpected tail window: first=%q last=%q", lines[0], lines[49])
	}
}

func TestListBindableInterfacesMatchesStdlib(t *testing.T) {
	got, err := ListBindableInterfaces()
	if err != nil {
		t.Fatalf("ListBindableInterfaces: %v", err)
	}
	if len(got) == 0 {
		t.Fatalf("expected at least one bindable interface")
	}
	seenRec4 := 0
	for _, it := range got {
		if it.IP == "" || it.Name == "" || (it.Family != "ipv4" && it.Family != "ipv6") {
			t.Fatalf("invalid interface entry: %+v", it)
		}
		if it.Family == "ipv4" && it.Recommended {
			seenRec4++
		}
	}
	if seenRec4 > 1 {
		t.Fatalf("expected at most 1 recommended IPv4, got %d", seenRec4)
	}
}

func writeTestFile(path string, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

func itoaPort(p int) string {
	if p == 0 {
		return "0"
	}
	var b [16]byte
	i := len(b)
	for p > 0 {
		i--
		b[i] = byte('0' + p%10)
		p /= 10
	}
	return string(b[i:])
}

func TestHostLimiterIsolatesRelayedFailuresFromRelayServerIP(t *testing.T) {
	relayAddr := &net.UDPAddr{IP: net.ParseIP("203.0.113.20"), Port: 34880}
	directAddr := &net.UDPAddr{IP: net.ParseIP("198.51.100.84"), Port: 22684}
	badFP := "464EED733D9816A117356875DB758CE15C7CDC2A7C698CA40CD555235946CFCB"
	goodFP := "98F0DD3E29444364BC48EF28B4515334E33EDE8D3252EEF3C5B2900F98F45F04"

	h := &HostService{
		limiter: NewFailLimiter(6, 2*time.Minute, 3*time.Minute),
		srvAddrSet: map[string]bool{
			relayAddr.String(): true,
		},
	}

	for i := 0; i < 8; i++ {
		h.recordAuthFailure(relayAddr, badFP)
	}
	if h.limiter.IsBlocked(relayAddr) {
		t.Fatalf("relay server IP %s must never be blocked in FailLimiter", relayAddr)
	}
	if !h.isPeerBlocked(relayAddr, badFP) {
		t.Fatalf("expected bad client fingerprint %s over relay to be rate-limited", ShortFingerprint(badFP))
	}
	if h.isPeerBlocked(relayAddr, goodFP) {
		t.Fatalf("did not expect good client fingerprint %s sharing relay to be rate-limited", ShortFingerprint(goodFP))
	}

	// Re-pairing or succeeding directly must immediately lift the fingerprint block on relay too.
	h.recordAuthSuccess(directAddr, badFP)
	if h.isPeerBlocked(relayAddr, badFP) {
		t.Fatalf("expected direct auth/pairing success to clear relayed fingerprint block")
	}

	// Direct peer IP rate limiting must still protect direct UDP endpoints.
	for i := 0; i < 6; i++ {
		h.recordAuthFailure(directAddr, "")
	}
	if !h.isPeerBlocked(directAddr, "") {
		t.Fatalf("expected repeated failures from direct IP %s to still trigger limiter", directAddr)
	}
}

func TestRelayedBadTokenDoesNotBlockGoodClientOrPostPairRelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcpLn.Close()
	go func() {
		for {
			c, aErr := tcpLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = conn.Write([]byte("OK-RELAY"))
			}(c)
		}
	}()

	hostDir := t.TempDir()
	goodDir := t.TempDir()
	badDir := t.TempDir()
	goodID, err := LoadOrCreateIdentity(filepath.Join(goodDir, "client_identity.json"), "good")
	if err != nil {
		t.Fatal(err)
	}

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "arm-relay-room",
		Token:               "good-room-token",
		ServerToken:         "srv-secret",
		TargetAddr:          tcpLn.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{goodID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()

	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	// Bad/stale-token client sends repeated relayed probes + failed auth attempts (>6) via relay.
	if _, bErr := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "arm-relay-room",
		Token:              "stale-wrong-token",
		ServerToken:        "srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        badDir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		PunchTimeout:       400 * time.Millisecond,
	}); bErr == nil {
		t.Fatalf("expected stale-token client to fail authentication")
	}

	// Trigger >=6 relayed probe failures directly so limiter threshold is definitely reached.
	relayUDP, _ := net.ResolveUDPAddr("udp", srv.Addr().String())
	badID, _ := LoadOrCreateIdentity(filepath.Join(badDir, "client_identity.json"), "bad")
	for i := 0; i < 8; i++ {
		hostSvc.recordAuthFailure(relayUDP, badID.Fingerprint)
	}

	// Authorized client must still connect immediately over the SAME relay without 0x193 rate limited.
	goodSess, gErr := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "arm-relay-room",
		Token:              "good-room-token",
		ServerToken:        "srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        goodDir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		PunchTimeout:       500 * time.Millisecond,
	})
	if gErr != nil {
		t.Fatalf("good client over relay failed after bad client probes: %v", gErr)
	}
	defer goodSess.Close()

	conn, cErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", goodSess.LocalPort()), 3*time.Second)
	if cErr != nil {
		t.Fatalf("dial goodSess tcp: %v", cErr)
	}
	buf := make([]byte, 8)
	if _, rErr := conn.Read(buf); rErr != nil || string(buf) != "OK-RELAY" {
		t.Fatalf("expected relayed payload OK-RELAY, got %q err=%v", string(buf), rErr)
	}
	_ = conn.Close()

	// Previously rate-limited bad client pairs over P2P, then must immediately connect over relay too.
	sess, pErr := hostSvc.StartPairing()
	if pErr != nil {
		t.Fatalf("StartPairing: %v", pErr)
	}
	pairRes, prErr := PairHost(ctx, PairHostRequest{
		ServerAddr:  srv.Addr().String(),
		PinCode:     sess.PinCode,
		BindIP:      "127.0.0.1",
		IdentityDir: badDir,
		DeviceName:  "HUAWEI",
	})
	if prErr != nil {
		t.Fatalf("PairHost: %v", prErr)
	}
	pairedSess, psErr := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               pairRes.Room,
		Token:              pairRes.Token,
		ServerToken:        pairRes.ServerToken,
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        badDir,
		PeerFingerprint:    pairRes.HostFingerprint,
		PunchTimeout:       500 * time.Millisecond,
	})
	if psErr != nil {
		t.Fatalf("expected repaired client to connect via relay immediately without rate limit, got: %v", psErr)
	}
	_ = pairedSess.Close()
}

func TestHostBeginHostUpdatePropagatesStatusToClient(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliDir := filepath.Join(tmpDir, "cli")

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "upd-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "upd-cli")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(cli): %v", err)
	}

	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer tcpLn.Close()

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "upd-room",
		Token:               "upd-room-token",
		ServerToken:         "upd-srv-secret",
		TargetAddr:          tcpLn.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "upd-room",
		Token:              "upd-room-token",
		ServerToken:        "upd-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliDir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer sess.Close()

	if hostSvc.isUpdating() {
		t.Fatalf("expected fresh hostSvc.isUpdating() == false")
	}

	resp := hostSvc.HandleControlPipeRequest(PipeRequest{Action: PipeActionHostUpdating})
	if !resp.OK {
		t.Fatalf("expected PipeActionHostUpdating OK, got err=%s", resp.Error)
	}
	if !hostSvc.isUpdating() {
		t.Fatalf("expected hostSvc.isUpdating() == true immediately after PipeActionHostUpdating")
	}

	deadline := time.Now().Add(3 * time.Second)
	sawHostUpdating := false
	for time.Now().Before(deadline) {
		st := sess.Status()
		if !st.Connected && st.HostUpdating {
			if st.HostUpdatingReason != HostUpdatingReason {
				t.Fatalf("unexpected HostUpdatingReason: %q", st.HostUpdatingReason)
			}
			sawHostUpdating = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !sawHostUpdating {
		t.Fatalf("timed out waiting for ClientSession.Status().HostUpdating=true (got %+v)", sess.Status())
	}

	// Lease expiry must recover host from updating state cleanly if installer aborts.
	hostSvc.updatingUntilNano.Store(time.Now().Add(-time.Second).UnixNano())
	if hostSvc.isUpdating() {
		t.Fatalf("expected expired host update lease to restore normal connections")
	}
}

func TestStartClientFastFailsWhenHostOfflineAndSkipUnreachableRelays(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "fast-fail-srv",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	// Seed a stale host entry via a temporary host that registers and immediately shuts down.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer echoLn.Close()

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "fast-fail-cli")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		ServerToken:         "fast-fail-srv",
		Room:                "fast-fail-room",
		Token:               "fast-fail-tok",
		TargetAddr:          echoLn.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	hCtx, hCancel := context.WithCancel(ctx)
	go func() { _ = hostSvc.Run(hCtx) }()
	for i := 0; i < 60; i++ {
		res := ProbeRemoteHosts(ctx, []HostProbeTarget{{
			ProfileID:        "fast-fail-probe",
			TransportMode:    "P2P_FIRST",
			ServerAddr:       srv.Addr().String(),
			ServerToken:      "fast-fail-srv",
			Room:             "fast-fail-room",
			Token:            "fast-fail-tok",
			IdentityDir:      cliDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		}})
		if len(res) > 0 && res[0].Online {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	hostFP := hostSvc.Fingerprint()
	hCancel()
	_ = hostSvc.Close()

	start := time.Now()
	_, dialErr := StartClient(ctx, ClientConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "fast-fail-room",
		Token:                 "fast-fail-tok",
		ServerToken:           "fast-fail-srv",
		Mode:                  ModeP2P,
		AllowRelayFallback:    true,
		SkipUnreachableRelays: true,
		PunchTimeout:          500 * time.Millisecond,
		DialTimeout:           500 * time.Millisecond,
		BindIP:                "127.0.0.1",
		IdentityDir:           cliDir,
		PeerFingerprint:       hostFP,
		LanDiscoveryPort:      -1,
	})
	elapsed := time.Since(start)
	if dialErr == nil {
		t.Fatalf("expected offline host StartClient to fail")
	}
	// Must fail rapidly after Phase 1 probing (~<2s) rather than waiting 4.5s+ per stale relay dial.
	if elapsed >= 2500*time.Millisecond {
		t.Fatalf("expected SkipUnreachableRelays fast fail in <2.5s, took %v (err=%v)", elapsed, dialErr)
	}
}

func TestStartClientWithMaxTotalTimeoutKeepsSessionAliveAfterDial(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "maxtotal-srv",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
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
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "maxtotal-cli")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		ServerToken:         "maxtotal-srv",
		Room:                "maxtotal-room",
		Token:               "maxtotal-tok",
		TargetAddr:          echoLn.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	for i := 0; i < 60; i++ {
		res := ProbeRemoteHosts(ctx, []HostProbeTarget{{
			ProfileID:        "maxtotal-probe",
			TransportMode:    "P2P_FIRST",
			ServerAddr:       srv.Addr().String(),
			ServerToken:      "maxtotal-srv",
			Room:             "maxtotal-room",
			Token:            "maxtotal-tok",
			IdentityDir:      cliDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		}})
		if len(res) > 0 && res[0].Online {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "maxtotal-room",
		Token:                 "maxtotal-tok",
		ServerToken:           "maxtotal-srv",
		Mode:                  ModeP2P,
		AllowRelayFallback:    true,
		SkipUnreachableRelays: true,
		PunchTimeout:          400 * time.Millisecond,
		DialTimeout:           800 * time.Millisecond,
		MaxTotalTimeout:       2000 * time.Millisecond,
		BindIP:                "127.0.0.1",
		IdentityDir:           cliDir,
		PeerFingerprint:       hostSvc.Fingerprint(),
		LanDiscoveryPort:      -1,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer sess.Close()

	// Wait well beyond MaxTotalTimeout (2.0s) to confirm dial-phase deadline never cancels the session.
	time.Sleep(2200 * time.Millisecond)

	if st := sess.Status(); !st.Connected {
		t.Fatalf("expected session to remain connected after MaxTotalTimeout elapsed, got %+v", st)
	}

	tcpConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sess.LocalPort()), 2*time.Second)
	if err != nil {
		t.Fatalf("Dial LocalPort after MaxTotalTimeout: %v", err)
	}
	defer tcpConn.Close()
	_ = tcpConn.SetDeadline(time.Now().Add(3 * time.Second))
	msg := []byte("ping-after-maxtotal-deadline")
	if _, err := tcpConn.Write(msg); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(tcpConn, got); err != nil {
		t.Fatalf("ReadFull: %v", err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("echo mismatch: got %q want %q", got, msg)
	}
}

func TestFormatDefaultRoomAndMultiHostAutoIsolation(t *testing.T) {
	if got := FormatDefaultRoom("DESKTOP-7K2M", "98F0DD3E29444364BC48EF28B4515334E33EDE8D3252EEF3C5B2900F98F45F04"); got != "desktop-7k2m-98f0dd3e" {
		t.Fatalf("FormatDefaultRoom mismatch: got %q", got)
	}
	if got := FormatDefaultRoom("My Office_01", "AB12CD3400000000000000000000000000000000000000000000000000000000"); got != "my-office-01-ab12cd34" {
		t.Fatalf("FormatDefaultRoom punctuation mismatch: got %q", got)
	}
	if got := FormatDefaultRoom("___", "AB12CD3400000000000000000000000000000000000000000000000000000000"); got != "win-pc-ab12cd34" {
		t.Fatalf("FormatDefaultRoom empty-slug mismatch: got %q", got)
	}

	dirA := t.TempDir()
	dirB := t.TempDir()
	roomA1, idA1, err := LoadOrCreateHostRoom(dirA)
	if err != nil {
		t.Fatalf("LoadOrCreateHostRoom(A1): %v", err)
	}
	wantSuffixA := "-" + strings.ToLower(idA1.Fingerprint[:defaultRoomFingerprintChars])
	if !strings.HasSuffix(roomA1, wantSuffixA) || roomA1 == "win-pc" {
		t.Fatalf("expected <host>-<fp[:8]> room, got %q (fp=%s)", roomA1, idA1.Fingerprint)
	}
	if _, statErr := os.Stat(HostRoomFilePath(dirA)); statErr != nil {
		t.Fatalf("expected host_room persisted: %v", statErr)
	}
	// Modify persisted host_room check: repeated calls must return the same persisted room even before service_config.json exists.
	roomA2, _, err := LoadOrCreateHostRoom(dirA)
	if err != nil || roomA2 != roomA1 {
		t.Fatalf("expected persisted room reuse %q, got %q (err=%v)", roomA1, roomA2, err)
	}

	// Host-name hint generates "<device>-<fp[:8]>", remains stable across renames, and upgrades legacy "localhost-<fp[:8]>".
	dirNamed := t.TempDir()
	namedRoom, namedID, err := LoadOrCreateHostRoom(dirNamed, "Galaxy S23 Ultra")
	if err != nil {
		t.Fatalf("LoadOrCreateHostRoom(named): %v", err)
	}
	wantNamed := FormatDefaultRoom("Galaxy S23 Ultra", namedID.Fingerprint)
	if namedRoom != wantNamed {
		t.Fatalf("expected named room %q, got %q", wantNamed, namedRoom)
	}
	renamedRoom, _, err := LoadOrCreateHostRoom(dirNamed, "Another Device")
	if err != nil || renamedRoom != wantNamed {
		t.Fatalf("expected room stability across rename (%q), got %q (err=%v)", wantNamed, renamedRoom, err)
	}

	dirLegacy := t.TempDir()
	legacyID, err := LoadOrCreateIdentity(HostIdentityFilePath(dirLegacy), "ldq-rdp-host")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(legacy): %v", err)
	}
	legacyRoom := "localhost-" + defaultRoomFingerprintPrefix(legacyID.Fingerprint)
	if err := os.WriteFile(HostRoomFilePath(dirLegacy), []byte(legacyRoom+"\n"), 0o600); err != nil {
		t.Fatalf("write legacy host_room: %v", err)
	}
	if !isLegacyGenericDefaultRoom(legacyRoom, legacyID.Fingerprint) {
		t.Fatalf("expected %q to be recognized as legacy generic room", legacyRoom)
	}
	upgradedRoom, _, err := LoadOrCreateHostRoom(dirLegacy, "HUAWEI S25 Ultra")
	if err != nil {
		t.Fatalf("LoadOrCreateHostRoom(upgrade): %v", err)
	}
	wantUpgraded := FormatDefaultRoom("HUAWEI S25 Ultra", legacyID.Fingerprint)
	if upgradedRoom != wantUpgraded {
		t.Fatalf("expected legacy localhost room upgrade to %q, got %q", wantUpgraded, upgradedRoom)
	}
	if rawAfter, rErr := os.ReadFile(HostRoomFilePath(dirLegacy)); rErr != nil || strings.TrimSpace(string(rawAfter)) != wantUpgraded {
		t.Fatalf("expected persisted upgraded room %q on disk, got %q (err=%v)", wantUpgraded, strings.TrimSpace(string(rawAfter)), rErr)
	}

	// Verify LoadOrCreateHostConfig and SaveHostConfig round-trip room, token, and validation.
	dirCfg := t.TempDir()
	cfgRoom, cfgTok, cfgFP, err := LoadOrCreateHostConfig(dirCfg, "HUAWEI S25 Ultra")
	if err != nil {
		t.Fatalf("LoadOrCreateHostConfig: %v", err)
	}
	if len(cfgFP) != 64 || len(cfgTok) < 16 || cfgRoom != FormatDefaultRoom("HUAWEI S25 Ultra", cfgFP) {
		t.Fatalf("unexpected initial host config: room=%q tokLen=%d fp=%q", cfgRoom, len(cfgTok), cfgFP)
	}
	if _, _, _, shortErr := SaveHostConfig(dirCfg, "HUAWEI S25 Ultra", "custom-room", "short"); shortErr == nil {
		t.Fatal("expected SaveHostConfig to reject short token < 12 chars")
	}
	savedRoom, savedTok, savedFP, err := SaveHostConfig(dirCfg, "HUAWEI S25 Ultra", "custom-room-1", "strong-secret-token-16")
	if err != nil || savedRoom != "custom-room-1" || savedTok != "strong-secret-token-16" || savedFP != cfgFP {
		t.Fatalf("SaveHostConfig custom mismatch: room=%q tok=%q fp=%q err=%v", savedRoom, savedTok, savedFP, err)
	}
	resetRoom, regenTok, _, err := SaveHostConfig(dirCfg, "HUAWEI S25 Ultra", "", "")
	if err != nil {
		t.Fatalf("SaveHostConfig reset: %v", err)
	}
	if resetRoom != FormatDefaultRoom("HUAWEI S25 Ultra", cfgFP) || len(regenTok) < 16 || regenTok == savedTok {
		t.Fatalf("unexpected SaveHostConfig reset result: room=%q tok=%q", resetRoom, regenTok)
	}

	// Start two hosts with empty Room against the same relay server; verify distinct rooms & concurrent reachability.
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "multi-host-srv",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	startEcho := func() net.Listener {
		ln, lErr := net.Listen("tcp", "127.0.0.1:0")
		if lErr != nil {
			t.Fatalf("Listen: %v", lErr)
		}
		go func() {
			for {
				c, aErr := ln.Accept()
				if aErr != nil {
					return
				}
				go func(conn net.Conn) {
					defer conn.Close()
					_, _ = io.Copy(conn, conn)
				}(c)
			}
		}()
		return ln
	}
	echoA := startEcho()
	defer echoA.Close()
	echoB := startEcho()
	defer echoB.Close()

	hostA, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		ServerToken:         "multi-host-srv",
		Token:               "tok-a",
		TargetAddr:          echoA.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            dirA,
		AutoPinClients:      true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost(A): %v", err)
	}
	defer hostA.Close()
	go func() { _ = hostA.Run(ctx) }()

	hostB, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		ServerToken:         "multi-host-srv",
		Token:               "tok-b",
		TargetAddr:          echoB.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            dirB,
		AutoPinClients:      true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost(B): %v", err)
	}
	defer hostB.Close()
	go func() { _ = hostB.Run(ctx) }()

	if hostA.cfg.Room != roomA1 {
		t.Fatalf("hostA room mismatch: got %q want %q", hostA.cfg.Room, roomA1)
	}
	if hostB.cfg.Room == "" || hostB.cfg.Room == hostA.cfg.Room {
		t.Fatalf("expected distinct auto-generated room for hostB, got hostA=%q hostB=%q", hostA.cfg.Room, hostB.cfg.Room)
	}
	time.Sleep(150 * time.Millisecond)

	sessB, err := StartClient(ctx, ClientConfig{
		ServerAddr:      srv.Addr().String(),
		Room:            hostB.cfg.Room,
		Token:           "tok-b",
		ServerToken:     "multi-host-srv",
		Mode:            ModeRelay,
		DialTimeout:     3 * time.Second,
		BindIP:          "127.0.0.1",
		IdentityDir:     t.TempDir(),
		PeerFingerprint: hostB.Fingerprint(),
		LanDiscoveryPort: -1,
	})
	if err != nil {
		t.Fatalf("StartClient(B) failed on auto room %q: %v", hostB.cfg.Room, err)
	}
	defer sessB.Close()
}
