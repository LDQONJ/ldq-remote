package tunnel

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func runMockDirectStreamerServer(
	t *testing.T,
	ctx context.Context,
	onRxInput func(msgType byte, payload []byte),
) (addr string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen mock streamer: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()

				var txMu sync.Mutex
				sendPkt := func(mt byte, pl []byte) error {
					txMu.Lock()
					defer txMu.Unlock()
					return writeFramedPacket(c, mt, pl)
				}

				for {
					select {
					case <-ctx.Done():
						return
					default:
					}
					mt, pl, err := readFramedPacket(c)
					if err != nil {
						return
					}
					switch mt {
					case streamMsgHello:
						// Emit VIDEO_INFO followed by initial IDR and 12 P-frames + cursor updates.
						_ = sendPkt(0x02, []byte{0x07, 0x80, 0x04, 0xB0, 0x07, 0x80, 0x04, 0xB0, 60, 0})
						for seq := uint32(1); seq <= 12; seq++ {
							// Send cursor update per frame (shape bit set on seq==1) like live desktop capture.
							curFlags := byte(0x01)
							if seq == 1 {
								curFlags = 0x03
							}
							_ = sendPkt(streamMsgCursorState, []byte{curFlags, 0x00, byte(seq), 0x01, 0x00, 0x00})
							frame := make([]byte, 13+4096)
							if seq == 1 {
								frame = make([]byte, 13+16384)
								frame[0] = streamVideoFlagIDR
							}
							binary.BigEndian.PutUint64(frame[1:9], uint64(time.Now().UnixNano()))
							binary.BigEndian.PutUint32(frame[9:13], seq)
							if err := sendPkt(streamMsgVideoFrame, frame); err != nil {
								return
							}
							time.Sleep(15 * time.Millisecond)
						}
					case streamMsgInputMouseMove, streamMsgInputMouseBtn, streamMsgInputKey, streamMsgInputMouseWheel:
						if onRxInput != nil {
							onRxInput(mt, pl)
						}
					}
				}
			}(conn)
		}
	}()

	return ln.Addr().String(), func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func waitRoomHostOnline(t *testing.T, srv *TunnelServer, room string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		ready := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if ready {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for room %q host registration", room)
}

func TestRelayMediaE2EWithTunnelServerAndFEC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "relay-media-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	var rxMoveCount, rxBtnCount atomic.Int32
	streamerAddr, stopStreamer := runMockDirectStreamerServer(t, ctx, func(mt byte, _ []byte) {
		switch mt {
		case streamMsgInputMouseMove:
			rxMoveCount.Add(1)
		case streamMsgInputMouseBtn:
			rxBtnCount.Add(1)
		}
	})
	defer stopStreamer()

	echoAddr, stopEcho := startLoopbackEchoServer(t)
	defer stopEcho()

	hostRoom := "relay-fec-room"
	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                hostRoom,
		HostName:            "RELAY-HOST",
		Token:               "relay-media-secret",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    streamerAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	waitRoomHostOnline(t, srv, hostRoom)

	clientDir := t.TempDir()
	cliSess, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               hostRoom,
		Token:              "relay-media-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: false,
		IdentityDir:        clientDir,
		DeviceName:         "Mac-Tester",
		DeviceType:         "pc",
		BindIP:             "127.0.0.1",
		LanDiscoveryPort:   -1,
		StreamListenAddr:   "127.0.0.1:0",
		PunchTimeout:       1500 * time.Millisecond,
		STUNProbeAddrs:     []string{},
	})
	if err != nil {
		t.Fatalf("StartClient ModeRelay: %v", err)
	}
	defer cliSess.Close()

	// Inject 8% downlink/uplink packet loss directly against relay UDP datagrams to confirm FEC+NACK recovery.
	if cliSess.activeMux != nil && cliSess.qConn != nil {
		if srvPeer, ok := normalizeMediaPeerAddr(cliSess.qConn.RemoteAddr()).(*net.UDPAddr); ok && srvPeer != nil {
			cliSess.activeMux.SetNetem(NetemProfile{
				Preset:  "custom",
				LossPct: 8.0,
				DelayMs: 12,
			}, srvPeer)
		}
	}

	streamConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", cliSess.LocalStreamPort()), 3*time.Second)
	if err != nil {
		t.Fatalf("dial client local stream port: %v", err)
	}
	defer streamConn.Close()

	if err := writeFramedPacket(streamConn, streamMsgHello, []byte{0x07, 0x80, 0x04, 0xB0, 60, 15, 0x00}); err != nil {
		t.Fatalf("send HELLO: %v", err)
	}

	rxFrames := make(chan uint32, 32)
	rxCursor := make(chan struct{}, 8)
	go func() {
		for {
			mt, pl, err := readFramedPacket(streamConn)
			if err != nil {
				return
			}
			switch mt {
			case streamMsgVideoFrame:
				if len(pl) >= 13 {
					rxFrames <- binary.BigEndian.Uint32(pl[9:13])
				}
			case streamMsgCursorState:
				select {
				case rxCursor <- struct{}{}:
				default:
				}
			}
		}
	}()

	gotSeqs := make(map[uint32]bool)
	deadline := time.After(8 * time.Second)
	for len(gotSeqs) < 12 {
		select {
		case seq := <-rxFrames:
			gotSeqs[seq] = true
		case <-deadline:
			t.Fatalf("timed out waiting for all 12 relayed FEC media frames; received %d: %v", len(gotSeqs), gotSeqs)
		}
	}

	select {
	case <-rxCursor:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected cursor update over relayed p2p-media channel")
	}

	cliSess.mu.Lock()
	mcli := cliSess.mediaCli
	cliSess.mu.Unlock()
	if mcli == nil {
		t.Fatalf("expected ModeRelay session to activate p2pMediaClient over TunnelServer relay")
	}
	if mcli.isLanPeer {
		t.Fatalf("expected relayed p2pMediaClient to have isLanPeer=false even on loopback relay IP")
	}

	// Send pointer move and button click over relayed p2p-media input channel.
	_ = writeFramedPacket(streamConn, streamMsgInputMouseMove, []byte{0, 100, 0, 200})
	_ = writeFramedPacket(streamConn, streamMsgInputMouseBtn, []byte{1, 1, 0, 100, 0, 200})
	waitInputDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitInputDeadline) {
		if rxMoveCount.Load() > 0 && rxBtnCount.Load() > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if rxMoveCount.Load() == 0 || rxBtnCount.Load() == 0 {
		t.Fatalf("expected mouse input over relayed p2p-media channel, got move=%d btn=%d",
			rxMoveCount.Load(), rxBtnCount.Load())
	}
}

// startLegacyFilteringRelayProxy forwards packets to realSrvAddr while dropping any 0x1E 'L' 'D' 'M'
// media datagrams (matching un-upgraded relay servers that reject non-QUIC UDP payloads).
func startLegacyFilteringRelayProxy(t *testing.T, realSrvAddr *net.UDPAddr) (*net.UDPAddr, func()) {
	t.Helper()
	front, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP legacy proxy: %v", err)
	}

	type peerSession struct {
		backend   *net.UDPConn
		clientUDP *net.UDPAddr
	}
	var mu sync.Mutex
	sessions := make(map[string]*peerSession)
	closed := make(chan struct{})

	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := front.ReadFromUDP(buf)
			if err != nil {
				return
			}
			// Simulate legacy relay server rejecting 0x1E 'L' 'D' 'M' media packets (raw or relay-muxed).
			if (n >= mediaMinWireBytes && isMediaPacket(buf[:n])) ||
				(n > relayMuxHeaderBytes && isRelayMuxPacket(buf[:n]) && len(buf[relayMuxHeaderBytes:n]) >= mediaMinWireBytes && isMediaPacket(buf[relayMuxHeaderBytes:n])) {
				continue
			}

			key := from.String()
			mu.Lock()
			ps := sessions[key]
			if ps == nil {
				back, dErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
				if dErr != nil {
					mu.Unlock()
					continue
				}
				ps = &peerSession{backend: back, clientUDP: copyUDPAddr(from)}
				sessions[key] = ps
				go func(p *peerSession) {
					rbuf := make([]byte, 4096)
					for {
						rn, _, rErr := p.backend.ReadFromUDP(rbuf)
						if rErr != nil {
							return
						}
						if (rn >= mediaMinWireBytes && isMediaPacket(rbuf[:rn])) ||
							(rn > relayMuxHeaderBytes && isRelayMuxPacket(rbuf[:rn]) && len(rbuf[relayMuxHeaderBytes:rn]) >= mediaMinWireBytes && isMediaPacket(rbuf[relayMuxHeaderBytes:rn])) {
							continue
						}
						_, _ = front.WriteToUDP(rbuf[:rn], p.clientUDP)
					}
				}(ps)
			}
			mu.Unlock()
			_, _ = ps.backend.WriteToUDP(buf[:n], realSrvAddr)
		}
	}()

	return front.LocalAddr().(*net.UDPAddr), func() {
		select {
		case <-closed:
		default:
			close(closed)
		}
		_ = front.Close()
		mu.Lock()
		for _, ps := range sessions {
			_ = ps.backend.Close()
		}
		mu.Unlock()
	}
}

func TestRelayMediaLegacyServerFallbackToQUIC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "legacy-relay-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	legacyAddr, stopLegacy := startLegacyFilteringRelayProxy(t, srv.Addr())
	defer stopLegacy()

	streamerAddr, stopStreamer := runMockDirectStreamerServer(t, ctx, nil)
	defer stopStreamer()

	echoAddr, stopEcho := startLoopbackEchoServer(t)
	defer stopEcho()

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "legacy-fallback-room",
		HostName:            "LEGACY-RELAY-HOST",
		Token:               "legacy-relay-secret",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    streamerAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	waitRoomHostOnline(t, srv, "legacy-fallback-room")

	clientDir := t.TempDir()
	cliSess, err := StartClient(ctx, ClientConfig{
		ServerAddr:         legacyAddr.String(),
		Room:               "legacy-fallback-room",
		Token:              "legacy-relay-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: false,
		IdentityDir:        clientDir,
		DeviceName:         "Legacy-Tester",
		DeviceType:         "pc",
		BindIP:             "127.0.0.1",
		LanDiscoveryPort:   -1,
		StreamListenAddr:   "127.0.0.1:0",
		PunchTimeout:       1500 * time.Millisecond,
		STUNProbeAddrs:     []string{},
	})
	if err != nil {
		t.Fatalf("StartClient ModeRelay: %v", err)
	}
	defer cliSess.Close()

	streamConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", cliSess.LocalStreamPort()), 3*time.Second)
	if err != nil {
		t.Fatalf("dial client local stream port: %v", err)
	}
	defer streamConn.Close()

	if err := writeFramedPacket(streamConn, streamMsgHello, []byte{0x07, 0x80, 0x04, 0xB0, 60, 15, 0x00}); err != nil {
		t.Fatalf("send HELLO: %v", err)
	}

	rxFrames := make(chan uint32, 32)
	go func() {
		for {
			mt, pl, err := readFramedPacket(streamConn)
			if err != nil {
				return
			}
			if mt == streamMsgVideoFrame && len(pl) >= 13 {
				rxFrames <- binary.BigEndian.Uint32(pl[9:13])
			}
		}
	}()

	gotSeqs := make(map[uint32]bool)
	deadline := time.After(8 * time.Second)
	for len(gotSeqs) < 12 {
		select {
		case seq := <-rxFrames:
			gotSeqs[seq] = true
		case <-deadline:
			t.Fatalf("expected QUIC fallback to deliver all 12 frames against legacy relay; got %v", gotSeqs)
		}
	}

	cliSess.mu.Lock()
	mcli := cliSess.mediaCli
	cliSess.mu.Unlock()
	if mcli != nil {
		t.Fatalf("expected p2pMediaClient to fall back cleanly to QUIC (nil) when relay drops 0x1E 'L' 'D' 'M'")
	}
}
