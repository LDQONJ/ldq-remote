package tunnel

import (
	"bytes"
	"context"
	"encoding/binary"
	"math/rand"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestMediaMuxCipherReplayAndOutOfOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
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
	ln, err := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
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

	mcHost, err := newMediaCipherFromEKM(hostConn, true)
	if err != nil {
		t.Fatalf("host ekm: %v", err)
	}
	mcCli, err := newMediaCipherFromEKM(cliConn, false)
	if err != nil {
		t.Fatalf("client ekm: %v", err)
	}
	if mcHost.sessionID != mcCli.sessionID {
		t.Fatalf("sessionID mismatch: host=%d cli=%d", mcHost.sessionID, mcCli.sessionID)
	}

	// Out-of-order burst within 256-pkt sliding replay window must succeed; replay must fail.
	var sealed [][]byte
	for i := 0; i < 180; i++ {
		_, w := mcHost.Seal([]byte{byte(i), 0xAB, 0xCD})
		sealed = append(sealed, w)
	}
	// Deliver high packet first, then reverse earlier packets -> must decrypt and accept once.
	scratch := make([]byte, 256)
	if cnt, pt, ok := mcCli.Open(sealed[179], scratch); !ok || cnt != 180 || len(pt) != 3 {
		t.Fatalf("expected pkt 180 ok, got ok=%v cnt=%d", ok, cnt)
	}
	if _, _, ok := mcCli.Open(sealed[179], scratch); ok {
		t.Fatalf("duplicate pkt 180 replay must be rejected")
	}
	for i := 178; i >= 0; i-- {
		cnt, pt, ok := mcCli.Open(sealed[i], scratch)
		if !ok || int(cnt) != i+1 || pt[0] != byte(i) {
			t.Fatalf("out-of-order pkt %d failed (ok=%v cnt=%d)", i+1, ok, cnt)
		}
		// Replay of earlier packet must fail too.
		if _, _, okDup := mcCli.Open(sealed[i], scratch); okDup {
			t.Fatalf("duplicate pkt %d must be rejected", i+1)
		}
	}

	// Tampered ciphertext or AAD must fail cleanly.
	_, wGood := mcHost.Seal([]byte("hello"))
	wTamper := append([]byte(nil), wGood...)
	wTamper[len(wTamper)-1] ^= 0x01
	if _, _, ok := mcCli.Open(wTamper, scratch); ok {
		t.Fatalf("tampered packet must fail GCM verification")
	}

	// Demux delivery across live UDP socket via muxHost -> muxCli without blocking QUIC.
	rxCh := muxCli.Register(mcCli.sessionID)
	defer muxCli.Unregister(mcCli.sessionID)
	_, wLive := mcHost.Seal([]byte("media-live-ok"))
	if err := muxHost.SendRaw(wLive, uCli.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatalf("SendRaw: %v", err)
	}
	select {
	case pkt := <-rxCh:
		_, pt, ok := mcCli.Open(pkt.data, scratch)
		if !ok || !bytes.Equal(pt, []byte("media-live-ok")) {
			t.Fatalf("mux delivery mismatch: ok=%v pt=%q", ok, pt)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for mux media packet")
	}
}

func TestP2PMediaPlane15PercentLossNoCollapse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	idHost, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	idCli, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	defer uCli.Close()

	// Simulate China Mobile 5G UDP P2P: 15% packet loss in BOTH directions, 44ms base RTT, 12ms jitter, 35 Mbps path.
	sim, simAddr, err := startWanTestSimJitter(22*time.Millisecond, 12*time.Millisecond, 35.0, 15.0, uHost.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("startWanTestSimJitter: %v", err)
	}
	defer sim.close()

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

	cliConn, err := trCli.Dial(ctx, simAddr, clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		t.Fatalf("dial over 15%% loss: %v", err)
	}
	defer cliConn.CloseWithError(0, "done")
	hostConn := <-accepted
	defer hostConn.CloseWithError(0, "done")

	mcHost, _ := newMediaCipherFromEKM(hostConn, true)
	mcCli, _ := newMediaCipherFromEKM(cliConn, false)

	hostSideApp, hostSideProxy := net.Pipe()
	cliSideProxy, cliSideApp := net.Pipe()

	ctrlCli, _ := cliConn.OpenStreamSync(ctx)
	_, _ = ctrlCli.Write([]byte{streamTypeStreamCtrlMedia})
	ctrlHost, _ := hostConn.AcceptStream(ctx)
	var sh [1]byte
	_, _ = ctrlHost.Read(sh[:])

	go proxyStreamHostWithMedia(
		hostConn, ctrlHost, hostSideProxy,
		muxHost, mcHost, hostConn.RemoteAddr().(*net.UDPAddr), 15.0, nil,
	)
	var latestEffLoss atomic.Uint64
	var latestRawLoss atomic.Uint64
	var latestCapKbps atomic.Uint32
	go proxyStreamClientWithMedia(
		ctx, cliConn, ctrlCli, cliSideProxy,
		muxCli, mcCli, simAddr, nil,
		func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32) {
			latestRawLoss.Store(uint64(rawLossPct * 100))
			latestEffLoss.Store(uint64(effLossPct * 100))
			latestCapKbps.Store(capKbps)
		},
	)

	// Send HELLO (2800x1752@60fps, 12 Mbps target).
	_ = writeFramedPacket(cliSideApp, streamMsgHello, []byte{0x0A, 0xF0, 0x06, 0xD8, 60, 12, 0x07})

	var rxMu sync.Mutex
	rxSeqs := make(map[uint32]bool)
	var rxCursors atomic.Int32
	go func() {
		for {
			mt, pl, rErr := readFramedPacket(cliSideApp)
			if rErr != nil {
				return
			}
			switch mt {
			case streamMsgVideoFrame:
				if len(pl) >= 13 {
					seq := binary.BigEndian.Uint32(pl[9:13])
					rxMu.Lock()
					rxSeqs[seq] = true
					rxMu.Unlock()
				}
			case streamMsgCursorState:
				if len(pl) >= 13 {
					rxCursors.Add(1)
				}
			}
		}
	}()

	var hostMoveCount, hostBtnCount atomic.Int32
	var hostLastMoveX atomic.Int32
	var capBps atomic.Uint32
	capBps.Store(6_000_000)
	var idrFlag atomic.Bool
	go func() {
		for {
			mt, pl, rErr := readFramedPacket(hostSideApp)
			if rErr != nil {
				return
			}
			switch mt {
			case streamMsgRequestIDR:
				idrFlag.Store(true)
			case streamMsgSetBitrateCap:
				if len(pl) >= 4 {
					capBps.Store(binary.BigEndian.Uint32(pl[:4]))
				}
			case streamMsgInputMouseMove:
				if len(pl) >= 4 {
					hostMoveCount.Add(1)
					hostLastMoveX.Store(int32(binary.BigEndian.Uint16(pl[0:2])))
				}
			case streamMsgInputMouseBtn:
				hostBtnCount.Add(1)
			}
		}
	}()

	// Stream 90 frames (1.5s @ 60fps): ~120KB IDR + adaptive P-frames alongside cursor + uplink move & discrete button events!
	rng := rand.New(rand.NewSource(99))
	const totalFrames = 90
	for seq := 1; seq <= totalFrames; seq++ {
		time.Sleep(time.Second / 60)
		isIDR := seq == 1 || idrFlag.Swap(false)
		sz := int(uint64(20*1024) * uint64(capBps.Load()) / 12_000_000)
		if sz < 4096 {
			sz = 4096
		}
		if isIDR {
			sz = 120 * 1024
		}
		pl := make([]byte, 13+sz)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(seq*16667))
		binary.BigEndian.PutUint32(pl[9:13], uint32(seq))
		rng.Read(pl[13:])
		if err := writeFramedPacket(hostSideApp, streamMsgVideoFrame, pl); err != nil {
			t.Fatalf("write video frame %d: %v", seq, err)
		}

		// Cursor position update every frame
		cur := make([]byte, 13)
		cur[0] = 0x01
		binary.BigEndian.PutUint16(cur[1:3], uint16(100+seq))
		binary.BigEndian.PutUint16(cur[3:5], 200)
		_ = writeFramedPacket(hostSideApp, streamMsgCursorState, cur)

		// Uplink mouse move every frame
		mv := make([]byte, 4)
		binary.BigEndian.PutUint16(mv[0:2], uint16(500+seq))
		binary.BigEndian.PutUint16(mv[2:4], 400)
		_ = writeFramedPacket(cliSideApp, streamMsgInputMouseMove, mv)

		// Discrete mouse buttons (6 total events)
		if seq%15 == 1 {
			btn := make([]byte, 6)
			btn[0] = 1
			btn[1] = 1
			_ = writeFramedPacket(cliSideApp, streamMsgInputMouseBtn, btn)
		}
	}

	time.Sleep(450 * time.Millisecond)
	_ = hostSideApp.Close()
	_ = cliSideApp.Close()

	rxMu.Lock()
	delivered := len(rxSeqs)
	rxMu.Unlock()

	t.Logf("15%%-loss P2P Media Plane: frames=%d/%d cursors=%d moves=%d btns=%d capKbps=%d rawLoss=%.2f%% effLoss=%.2f%%",
		delivered, totalFrames, rxCursors.Load(), hostMoveCount.Load(), hostBtnCount.Load(),
		latestCapKbps.Load(), float64(latestRawLoss.Load())/100.0, float64(latestEffLoss.Load())/100.0)

	if delivered < 82 {
		t.Fatalf("FEC+NACK failed to protect P2P under 15%% UDP loss: only %d/%d frames delivered", delivered, totalFrames)
	}
	if capBps.Load() < 4_500_000 {
		t.Fatalf("bitrate collapsed despite healthy OWD under 15%% random loss: cap=%d", capBps.Load())
	}
	if rxCursors.Load() < 80 {
		t.Fatalf("expected redundant cursor channel to deliver >=80/90 updates under 15%% loss, got %d", rxCursors.Load())
	}
	if hostBtnCount.Load() != 6 {
		t.Fatalf("expected all 6 discrete button events applied exactly once, got %d", hostBtnCount.Load())
	}
	if hostLastMoveX.Load() < 580 {
		t.Fatalf("expected latest mouse move X close to 590 under 15%% loss, got %d", hostLastMoveX.Load())
	}
}

func TestP2PMediaHostIdleTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	idHost, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	idCli, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen host: %v", err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen cli: %v", err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	trHost := &quic.Transport{Conn: muxHost}
	defer trHost.Close()
	trCli := &quic.Transport{Conn: muxCli}
	defer trCli.Close()

	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	ln, err := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	if err != nil {
		t.Fatalf("listen quic: %v", err)
	}
	defer ln.Close()
	accepted := make(chan *quic.Conn, 1)
	go func() { c, _ := ln.Accept(ctx); accepted <- c }()

	cliConn, err := trCli.Dial(ctx, uHost.LocalAddr(), clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		t.Fatalf("dial quic: %v", err)
	}
	defer cliConn.CloseWithError(0, "done")
	hostConn := <-accepted
	defer hostConn.CloseWithError(0, "done")

	mcHost, err := newMediaCipherFromEKM(hostConn, true)
	if err != nil {
		t.Fatalf("host ekm: %v", err)
	}
	mcCli, err := newMediaCipherFromEKM(cliConn, false)
	if err != nil {
		t.Fatalf("cli ekm: %v", err)
	}

	timedOut := make(chan struct{}, 1)
	mh := newP2PMediaHost(
		ctx, muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 10_000_000,
		nil, nil, nil, nil, nil,
	)
	mh.SetIdleTimeout(250*time.Millisecond, func() {
		select {
		case timedOut <- struct{}{}:
		default:
		}
	})
	defer mh.Close()

	mc := newP2PMediaClient(ctx, muxCli, mcCli, uHost.LocalAddr().(*net.UDPAddr), nil, nil)

	// While client feedback stays active (~18ms), idle timeout must NOT fire.
	select {
	case <-timedOut:
		t.Fatal("idle timeout fired while client was still alive")
	case <-time.After(700 * time.Millisecond):
	}

	// Simulate abrupt client death (Close stops feedback without sending server FIN).
	mc.Close()
	select {
	case <-timedOut:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("idle timeout did not fire after client stopped")
	}
}

func makeTestCipherPair(t *testing.T, muxHost, muxCli *mediaMuxPacketConn, uHostAddr *net.UDPAddr) (*mediaCipher, *mediaCipher, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	tmpDir := t.TempDir()
	idHost, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	idCli, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	trHost := &quic.Transport{Conn: muxHost}
	trCli := &quic.Transport{Conn: muxCli}
	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	ln, err := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	if err != nil {
		cancel()
		trCli.Close()
		trHost.Close()
		t.Fatalf("listen: %v", err)
	}
	accepted := make(chan *quic.Conn, 1)
	go func() { c, _ := ln.Accept(ctx); accepted <- c }()
	cliConn, err := trCli.Dial(ctx, uHostAddr, clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		ln.Close()
		cancel()
		trCli.Close()
		trHost.Close()
		t.Fatalf("dial: %v", err)
	}
	hostConn := <-accepted
	mcHost, err := newMediaCipherFromEKM(hostConn, true)
	if err != nil {
		t.Fatalf("host ekm: %v", err)
	}
	mcCli, err := newMediaCipherFromEKM(cliConn, false)
	if err != nil {
		t.Fatalf("cli ekm: %v", err)
	}
	cleanup := func() {
		cancel()
		cliConn.CloseWithError(0, "done")
		hostConn.CloseWithError(0, "done")
		ln.Close()
		trCli.Close()
		trHost.Close()
	}
	return mcHost, mcCli, cleanup
}

func TestP2PMediaClientNeverDeliversOrphanPFramesOnTimeout(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	_, mcCli, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var mu sync.Mutex
	var delivered []uint32
	var idrReqCount atomic.Int32

	c := newP2PMediaClient(
		context.Background(),
		muxCli,
		mcCli,
		uHost.LocalAddr().(*net.UDPAddr),
		func(payload []byte) {
			if len(payload) >= 13 {
				seq := binary.BigEndian.Uint32(payload[9:13])
				mu.Lock()
				delivered = append(delivered, seq)
				mu.Unlock()
			}
		},
		nil,
	)
	c.SetOnRequestIDR(func() { idrReqCount.Add(1) })
	// Cancel runLoop so this test drives client shard assembly and timers deterministically.
	c.Close()

	t0 := time.Now()
	feedSingle := func(seq uint32, isIDR bool, at time.Time) {
		var flags byte
		if isIDR {
			flags = streamVideoFlagIDR
		}
		shard := encodeMediaVideoShard(seq, uint64(seq)*16667, flags, 0, 1, 1, 0, 0, 64, 100, make([]byte, 64))
		c.handleVideoShard(shard, at)
		c.tryDeliverFrames(at)
	}

	// 1) Initial IDR #1 delivers cleanly.
	feedSingle(1, true, t0)
	if len(delivered) != 1 || delivered[0] != 1 {
		t.Fatalf("expected [1], got %v", delivered)
	}

	// 2) Skip frame #2 (lost), arrive complete P-frames #3 and #4.
	feedSingle(3, false, t0.Add(20*time.Millisecond))
	feedSingle(4, false, t0.Add(35*time.Millisecond))
	if len(delivered) != 1 {
		t.Fatalf("expected #3/#4 held behind gap #2, got %v", delivered)
	}

	// 3) Advance past P-frame timeout: MUST enter awaitingIDR and NEVER deliver orphan #3/#4.
	tTimeout := t0.Add(260 * time.Millisecond)
	c.checkFrameTimeoutsAndDeliver(tTimeout)
	if len(delivered) != 1 {
		t.Fatalf("BUG: orphan P-frames delivered after timeout gap: %v", delivered)
	}
	if !c.awaitingIDR || !c.wantIDR {
		t.Fatalf("expected awaitingIDR=true & wantIDR=true after gap timeout, got awaiting=%v want=%v", c.awaitingIDR, c.wantIDR)
	}

	// 4) Feedback flush must emit reliable IDR callback.
	c.sendFeedback(tTimeout.Add(5 * time.Millisecond))
	if idrReqCount.Load() < 1 {
		t.Fatalf("expected reliable onRequestIDR callback to fire when requesting IDR")
	}

	// 5) Partial recovery IDR #5 (2 shards) + stale P-frame #4 + new-GOP P-frame #6 arriving before #5 finishes.
	shard5a := encodeMediaVideoShard(5, 5*16667, streamVideoFlagIDR, 0, 1, 2, 0, 0, 128, 200, make([]byte, 64))
	c.handleVideoShard(shard5a, tTimeout.Add(20*time.Millisecond))
	c.tryDeliverFrames(tTimeout.Add(20 * time.Millisecond))

	feedSingle(4, false, tTimeout.Add(25*time.Millisecond)) // stale old GOP must be ignored
	feedSingle(6, false, tTimeout.Add(30*time.Millisecond)) // new GOP P-frame must be buffered, not delivered yet
	if len(delivered) != 1 {
		t.Fatalf("expected #6 held until recovery IDR #5 completes, got %v", delivered)
	}

	// 6) Complete IDR #5 -> both #5 and buffered #6 must deliver seamlessly in order.
	shard5b := encodeMediaVideoShard(5, 5*16667, streamVideoFlagIDR, 0, 1, 2, 0, 1, 128, 210, make([]byte, 64))
	c.handleVideoShard(shard5b, tTimeout.Add(40*time.Millisecond))
	c.tryDeliverFrames(tTimeout.Add(40 * time.Millisecond))
	if len(delivered) != 3 || delivered[0] != 1 || delivered[1] != 5 || delivered[2] != 6 {
		t.Fatalf("expected seamless recovery [1 5 6], got %v", delivered)
	}
	if c.awaitingIDR || c.pendingIDRSeq != 0 {
		t.Fatalf("expected awaitingIDR cleared after recovery, got awaiting=%v pending=%d", c.awaitingIDR, c.pendingIDRSeq)
	}
}

func TestP2PMediaHostOverflowDropsWholeGopAndRequestsIDR(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var idrReqs atomic.Int32
	mh := newP2PMediaHost(
		context.Background(),
		muxHost,
		mcHost,
		uCli.LocalAddr().(*net.UDPAddr),
		0,
		2_000_000,
		nil,
		nil,
		func() { idrReqs.Add(1) },
		nil,
		nil,
	)
	defer mh.Close()
	mh.SetVideoProfile(1920, 1080, 60, 2_000_000, true)

	makeFrame := func(seq uint32, isIDR bool, size int) []byte {
		pl := make([]byte, 13+size)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(seq*16667))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		return pl
	}

	// Enqueue initial small IDR, then flood P-frames back-to-back to exceed the dynamic queue budget.
	mh.EnqueueVideoFrame(makeFrame(1, true, 16*1024))
	for seq := uint32(2); seq <= 25; seq++ {
		mh.EnqueueVideoFrame(makeFrame(seq, false, 24*1024))
	}

	if idrReqs.Load() == 0 {
		t.Fatalf("expected queue overflow to trigger onRequestIDR immediately")
	}

	mh.txMu.Lock()
	dropping := mh.droppingUntilIDR
	droppedSeq := mh.droppedUntilSeq
	qLen := len(mh.txShards)
	for _, s := range mh.txShards {
		if !s.isIDR {
			mh.txMu.Unlock()
			t.Fatalf("expected stale non-IDR frames cleared on GOP drop, found non-IDR seq=%d in txShards", s.frameSeq)
		}
	}
	mh.txMu.Unlock()

	if !dropping || droppedSeq == 0 {
		t.Fatalf("expected droppingUntilIDR=true and droppedUntilSeq>0, got dropping=%v droppedSeq=%d (qLen=%d)", dropping, droppedSeq, qLen)
	}

	// Additional P-frame while droppingUntilIDR must be skipped without growing txShards.
	mh.EnqueueVideoFrame(makeFrame(26, false, 12*1024))
	mh.txMu.Lock()
	droppedAfter := mh.droppedUntilSeq
	qAfterP := len(mh.txShards)
	mh.txMu.Unlock()
	if droppedAfter != 26 {
		t.Fatalf("expected P-frame #26 skipped while awaiting IDR, droppedUntilSeq=%d", droppedAfter)
	}
	if qAfterP > qLen {
		t.Fatalf("expected txShards not to enqueue broken P-frames while droppingUntilIDR")
	}

	// Fresh IDR resets droppingUntilIDR and preempts queue cleanly with seq=27.
	mh.EnqueueVideoFrame(makeFrame(27, true, 16*1024))
	mh.txMu.Lock()
	droppingAfterIDR := mh.droppingUntilIDR
	qHas27 := false
	for _, s := range mh.txShards {
		if s.frameSeq != 27 {
			mh.txMu.Unlock()
			t.Fatalf("expected fresh IDR #27 to preempt old frames, found seq=%d", s.frameSeq)
		}
		qHas27 = true
	}
	mh.txMu.Unlock()
	if droppingAfterIDR || (!qHas27 && mh.lastEnqueuedSeq != 27) {
		t.Fatalf("expected droppingUntilIDR=false after fresh IDR #27, got %v", droppingAfterIDR)
	}
}

func TestP2PMediaHostMissingNackTriggersFastIDR(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var idrReqs atomic.Int32
	mh := newP2PMediaHost(
		context.Background(),
		muxHost,
		mcHost,
		uCli.LocalAddr().(*net.UDPAddr),
		0,
		10_000_000,
		nil,
		nil,
		func() { idrReqs.Add(1) },
		nil,
		nil,
	)
	defer mh.Close()

	mh.nackMu.Lock()
	mh.evictedMaxFrameSeq = 12
	mh.nackMu.Unlock()

	fb := make([]byte, 29+10)
	fb[0] = mediaPktFeedback
	fb[28] = 1
	binary.BigEndian.PutUint32(fb[29:33], 10) // fSeq=10 <= evictedMaxFrameSeq=12
	fb[33] = 0
	fb[34] = 1
	binary.BigEndian.PutUint32(fb[35:39], 1)

	mh.handleFeedback(fb)
	if idrReqs.Load() != 1 {
		t.Fatalf("expected fast IDR trigger when NACK targets evicted frame, got %d", idrReqs.Load())
	}
}

func TestP2PMediaAdaptiveBalanceAcrossResolutionsAndBitrates(t *testing.T) {
	f720 := computeAdaptiveBitrateFloor(1280, 720, true, 15_000_000)
	f1080 := computeAdaptiveBitrateFloor(1920, 1080, true, 15_000_000)
	f2800 := computeAdaptiveBitrateFloor(2800, 1752, true, 15_000_000)
	f4k := computeAdaptiveBitrateFloor(3840, 2160, true, 15_000_000)
	if !(f720 < f1080 && f1080 < f2800 && f2800 < f4k) {
		t.Fatalf("expected monotonic bitrate floors across resolutions, got %d, %d, %d, %d", f720, f1080, f2800, f4k)
	}
	if f1080H264 := computeAdaptiveBitrateFloor(1920, 1080, false, 15_000_000); f1080H264 <= f1080 {
		t.Fatalf("expected H.264 floor (%d) > HEVC floor (%d)", f1080H264, f1080)
	}

	// Healthy high-bitrate link requires zero frame-rate pacing slowdown.
	if p := computeAdaptivePaceMs(2800, 1752, 60, true, 15_000_000, 15_000_000, 5.0, 10, 20, 300); p != 0 {
		t.Fatalf("expected paceMs=0 on healthy unconstrained link, got %d", p)
	}
	// Congestion-capped low BPP on 2800x1752@60fps must engage gentle pacing to preserve sharpness.
	if p := computeAdaptivePaceMs(2800, 1752, 60, true, 15_000_000, 2_000_000, 10.0, 20, 30, 240); p == 0 || p > 55 {
		t.Fatalf("expected positive bounded paceMs under low-BPP congestion, got %d", p)
	}
	// OWD/queue buildup triggers latency-relieving pacing even when bitrate is still mid-level.
	if p := computeAdaptivePaceMs(1920, 1080, 60, true, 15_000_000, 10_000_000, 70.0, 110, 200, 240); p < 15 {
		t.Fatalf("expected substantial paceMs under queue/OWD buildup, got %d", p)
	}

	// Dynamic queue limits scale with bitrate and allow extra room for IDR.
	_, pAge := computeDynamicTxQueueLimits(8_000_000, 60, false)
	maxShards, idrAge := computeDynamicTxQueueLimits(8_000_000, 60, true)
	if maxShards < 240 || idrAge <= pAge {
		t.Fatalf("unexpected tx queue limits: shards=%d pAge=%v idrAge=%v", maxShards, pAge, idrAge)
	}

	// Client RTT timing stays strictly ordered under host retransmit TTL across RTT spectrum.
	for _, rtt := range []float64{15, 58, 150, 300} {
		pT, idrT, nackR, idrR := clientTimingForRTT(rtt)
		if !(nackR >= 22*time.Millisecond && pT < idrT && idrT < mediaRetransmitTTL && idrR <= 520*time.Millisecond) {
			t.Fatalf("invalid RTT timing at rtt=%.0f: p=%v idr=%v nack=%v idrRetry=%v", rtt, pT, idrT, nackR, idrR)
		}
	}

	// Verify pacer no longer forces >= 6 Mbps floor when congestion cuts adaptiveBps.
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()
	mh := newP2PMediaHost(context.Background(), muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 2_000_000, nil, nil, nil, nil, nil)
	defer mh.Close()
	mh.SetVideoProfile(1280, 720, 60, 2_000_000, true)
	mh.cfgMu.Lock()
	mh.adaptiveBps = 1_000_000
	wireLow := mh.computeWireBpsLocked()
	mh.cfgMu.Unlock()
	if wireLow >= 3_000_000 {
		t.Fatalf("expected low-bitrate wire pacing < 3 Mbps (no 6 Mbps floor), got %.0f bps", wireLow)
	}
}

func TestP2PMediaHostCoalescesQueuedCursorPositions(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	mh := newP2PMediaHost(ctx, muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 10_000_000, nil, nil, nil, nil, nil)
	// Stop txLoop cleanly without closing txClosed so we can inspect coalesced txCtrl deterministically.
	cancel()
	time.Sleep(15 * time.Millisecond)

	mh.txMu.Lock()
	mh.txCtrl = append(mh.txCtrl, []byte{mediaPktInputAck, 0, 0, 0, 1})
	shapeRefPkt := make([]byte, 5+18)
	shapeRefPkt[0] = mediaPktCursor
	shapeRefPkt[5] = 0x05 // CURSOR_FLAG_VISIBLE | CURSOR_FLAG_SHAPE_REF
	mh.txCtrl = append(mh.txCtrl, shapeRefPkt)
	mh.txMu.Unlock()

	for _, x := range []uint16{100, 200, 300, 400, 500} {
		pl := make([]byte, 13)
		pl[0] = 0x01 // pure position update
		binary.BigEndian.PutUint16(pl[1:3], x)
		binary.BigEndian.PutUint16(pl[3:5], 250)
		mh.EnqueueCursor(pl)
	}

	mh.txMu.Lock()
	defer mh.txMu.Unlock()
	if len(mh.txCtrl) != 3 {
		t.Fatalf("expected 3 items in txCtrl (ACK + shapeRef + latest pure-pos cursor), got %d", len(mh.txCtrl))
	}
	if mh.txCtrl[0][0] != mediaPktInputAck || (mh.txCtrl[1][5]&0x04) == 0 {
		t.Fatalf("expected ACK and SHAPE_REF cursor preserved in order")
	}
	gotX := binary.BigEndian.Uint16(mh.txCtrl[2][6:8])
	if gotX != 500 {
		t.Fatalf("expected coalesced cursor X=500, got %d", gotX)
	}
}

func TestP2PMediaHostRxCoalescesMoveBurstPreservingClickOrder(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, mcCli, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	rxCh := make(chan mediaRawPacket, 64)
	var evMu sync.Mutex
	var events []string
	done := make(chan struct{}, 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mh := &p2pMediaHost{
		ctx:        ctx,
		cancel:     cancel,
		mux:        muxHost,
		cipher:     mcHost,
		startedAt:  time.Now(),
		rxCh:       rxCh,
		peerAddr:   uCli.LocalAddr().(*net.UDPAddr),
		txNotifyCh: make(chan struct{}, 1),
		nackMap:    make(map[uint64]*sentFECGroup),
		onInputMove: func(pl []byte) {
			x := binary.BigEndian.Uint16(pl[0:2])
			evMu.Lock()
			events = append(events, string([]byte{'M', ':'})+string(rune('0'+x/100))+string(rune('0'+(x/10)%10))+string(rune('0'+x%10)))
			evMu.Unlock()
			if x == 240 {
				select {
				case done <- struct{}{}:
				default:
				}
			}
		},
		onDiscreteInput: func(msgType byte, pl []byte) {
			evMu.Lock()
			events = append(events, "CLICK")
			evMu.Unlock()
		},
	}

	sealMove := func(seq uint32, x uint16) mediaRawPacket {
		pkt := make([]byte, 9)
		pkt[0] = mediaPktInputMove
		binary.BigEndian.PutUint32(pkt[1:5], seq)
		binary.BigEndian.PutUint16(pkt[5:7], x)
		binary.BigEndian.PutUint16(pkt[7:9], 300)
		_, wire := mcCli.Seal(pkt)
		return mediaRawPacket{data: wire}
	}
	sealClick := func() mediaRawPacket {
		pkt := []byte{mediaPktInputDiscrete, 0, 0, 0, 1, 1, streamMsgInputMouseBtn, 2, 1, 1}
		_, wire := mcCli.Seal(pkt)
		return mediaRawPacket{data: wire}
	}

	// Enqueue 10 stale moves before click, then click, then 5 stale-to-latest moves after click.
	var seq uint32
	for x := uint16(10); x <= 100; x += 10 {
		seq++
		rxCh <- sealMove(seq, x)
	}
	rxCh <- sealClick()
	for x := uint16(200); x <= 240; x += 10 {
		seq++
		rxCh <- sealMove(seq, x)
	}

	go mh.rxLoop()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for coalesced move batch")
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(events) != 3 || events[0] != "M:100" || events[1] != "CLICK" || events[2] != "M:240" {
		t.Fatalf("expected [M:100 CLICK M:240] from coalesced burst preserving click order, got %v", events)
	}
}

func makeTestFeedbackPkt(owdDeltaMs, rawLossPct, effLossPct float64) []byte {
	pkt := make([]byte, 29)
	pkt[0] = mediaPktFeedback
	binary.BigEndian.PutUint32(pkt[7:11], uint32(int32(owdDeltaMs*10.0)))
	binary.BigEndian.PutUint16(pkt[15:17], clampPercentX100(rawLossPct))
	binary.BigEndian.PutUint16(pkt[17:19], clampPercentX100(effLossPct))
	return pkt
}

func TestP2PMediaHostSoftCeilingNotSelfLockedByConsecutiveCuts(t *testing.T) {
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	mh := newP2PMediaHost(context.Background(), muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 12_000_000, nil, nil, nil, nil, nil)
	defer mh.Close()
	mh.SetVideoProfile(1920, 1080, 30, 12_000_000, true)

	// Consecutive congestion cuts without a prior real growth probe must NOT lock softCeilingBps.
	for i := 0; i < 3; i++ {
		mh.cfgMu.Lock()
		mh.lastCutAt = time.Now().Add(-500 * time.Millisecond)
		mh.cfgMu.Unlock()
		mh.handleFeedback(makeTestFeedbackPkt(85.0, 2.0, 0.0))
	}
	mh.cfgMu.Lock()
	capAfterCuts := mh.adaptiveBps
	scAfterCuts := mh.softCeilingBps
	mh.cfgMu.Unlock()
	if capAfterCuts >= 12_000_000 || scAfterCuts != 0 {
		t.Fatalf("expected consecutive cuts without real growth to cut rate without locking softCeilingBps, got cap=%d softCeiling=%d", capAfterCuts, scAfterCuts)
	}

	// Real growth followed within 2.5s by congestion SHOULD lock softCeilingBps near 90% of pre-cut rate.
	mh.cfgMu.Lock()
	mh.adaptiveBps = 5_000_000
	mh.effLossPct = 0
	mh.owdDeltaMs = 4.0
	mh.lastGrowAt = time.Now().Add(-500 * time.Millisecond)
	mh.cfgMu.Unlock()
	mh.handleFeedback(makeTestFeedbackPkt(4.0, 0.0, 0.0))

	mh.cfgMu.Lock()
	grownBps := mh.adaptiveBps
	realGrowAt := mh.lastRealGrowAt
	mh.lastCutAt = time.Now().Add(-500 * time.Millisecond)
	mh.cfgMu.Unlock()
	if grownBps <= 5_000_000 || realGrowAt.IsZero() {
		t.Fatalf("expected healthy feedback to trigger real growth, got bps=%d lastRealGrowAt=%v", grownBps, realGrowAt)
	}

	mh.handleFeedback(makeTestFeedbackPkt(85.0, 2.0, 0.0))
	mh.cfgMu.Lock()
	scLocked := mh.softCeilingBps
	// Next consecutive cut after >2.5s since lastRealGrowAt must NOT ratchet softCeilingBps downward further.
	mh.lastRealGrowAt = time.Now().Add(-3 * time.Second)
	mh.lastCutAt = time.Now().Add(-500 * time.Millisecond)
	mh.cfgMu.Unlock()
	if scLocked == 0 {
		t.Fatalf("expected congestion within 2.5s of real growth to set softCeilingBps")
	}

	mh.handleFeedback(makeTestFeedbackPkt(85.0, 2.0, 0.0))
	mh.cfgMu.Lock()
	scAfterOldCut := mh.softCeilingBps
	mh.cfgMu.Unlock()
	if scAfterOldCut != scLocked {
		t.Fatalf("expected stale consecutive cut not to lower softCeilingBps (%d -> %d)", scLocked, scAfterOldCut)
	}
}

func TestP2PMediaHostNonCongestiveBurstLossPreservesBitrate(t *testing.T) {
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	mh := newP2PMediaHost(context.Background(), muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 12_000_000, nil, nil, nil, nil, nil)
	defer mh.Close()
	mh.SetVideoProfile(1920, 1080, 30, 12_000_000, true)

	mh.cfgMu.Lock()
	mh.adaptiveBps = 8_000_000
	mh.cfgMu.Unlock()
	for i := 0; i < 6; i++ {
		mh.cfgMu.Lock()
		mh.lastCutAt = time.Now().Add(-1000 * time.Millisecond)
		mh.cfgMu.Unlock()
		mh.handleFeedback(makeTestFeedbackPkt(12.0, 12.0, 5.0))
	}
	mh.cfgMu.Lock()
	gotCap := mh.adaptiveBps
	gotSC := mh.softCeilingBps
	mh.cfgMu.Unlock()
	if gotCap < 8_000_000 || gotSC != 0 {
		t.Fatalf("expected non-congestive burst loss (raw=12%%, eff=5%%, owd=12ms) to preserve bitrate without collapsing, got cap=%d softCeiling=%d", gotCap, gotSC)
	}
}

func TestP2PMediaHostFreshIDRDoesNotTruncateInFlightIDR(t *testing.T) {
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	mh := newP2PMediaHost(ctx, muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 12_000_000, nil, nil, nil, nil, nil)
	// Stop background txLoop without marking txClosed so txShards can be inspected deterministically.
	cancel()
	time.Sleep(15 * time.Millisecond)

	makeIDR := func(seq uint32, sz int) []byte {
		pl := make([]byte, 13+sz)
		pl[0] = streamVideoFlagIDR
		binary.BigEndian.PutUint64(pl[1:9], uint64(seq*33333))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		return pl
	}
	mh.EnqueueVideoFrame(makeIDR(1, 16*1024))
	mh.EnqueueVideoFrame(makeIDR(2, 16*1024))

	mh.txMu.Lock()
	has1, has2 := false, false
	for _, s := range mh.txShards {
		if s.frameSeq == 1 {
			has1 = true
		} else if s.frameSeq == 2 {
			has2 = true
		}
	}
	mh.txMu.Unlock()
	if !has1 || !has2 {
		t.Fatalf("expected back-to-back fresh IDR #2 not to truncate in-flight fresh IDR #1 (has1=%v has2=%v)", has1, has2)
	}
}

func TestP2PMediaClientAwaitingIDRDoesNotInflateEffLoss(t *testing.T) {
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	_, mcCli, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	c := newP2PMediaClient(context.Background(), muxCli, mcCli, uHost.LocalAddr().(*net.UDPAddr), nil, nil)
	c.Close()

	t0 := time.Now()
	s1 := encodeMediaVideoShard(1, 33333, streamVideoFlagIDR, 0, 1, 1, 0, 0, 64, 100, make([]byte, 64))
	c.handleVideoShard(s1, t0)
	c.tryDeliverFrames(t0)

	// Gap at #2, receive #3, time out to enter awaitingIDR.
	s3 := encodeMediaVideoShard(3, 99999, 0, 0, 1, 1, 0, 0, 64, 120, make([]byte, 64))
	c.handleVideoShard(s3, t0.Add(20*time.Millisecond))
	c.checkFrameTimeoutsAndDeliver(t0.Add(260 * time.Millisecond))
	if !c.awaitingIDR {
		t.Fatalf("expected client in awaitingIDR state")
	}

	c.statMu.Lock()
	c.winGroupsTotal = 0
	c.winGroupsFailed = 0
	c.statMu.Unlock()

	// Partial IDR #5 followed by complete newer IDR #6 while awaitingIDR must NOT double-count effLoss.
	s5 := encodeMediaVideoShard(5, 166665, streamVideoFlagIDR, 0, 1, 2, 0, 0, 128, 200, make([]byte, 64))
	c.handleVideoShard(s5, t0.Add(280*time.Millisecond))
	s6a := encodeMediaVideoShard(6, 199998, streamVideoFlagIDR, 0, 1, 2, 0, 0, 128, 220, make([]byte, 64))
	s6b := encodeMediaVideoShard(6, 199998, streamVideoFlagIDR, 0, 1, 2, 0, 1, 128, 220, make([]byte, 64))
	c.handleVideoShard(s6a, t0.Add(290*time.Millisecond))
	c.handleVideoShard(s6b, t0.Add(290*time.Millisecond))
	c.tryDeliverFrames(t0.Add(290 * time.Millisecond))

	c.statMu.Lock()
	failed := c.winGroupsFailed
	c.statMu.Unlock()
	if failed != 0 {
		t.Fatalf("expected 0 extra failed groups while jumping recovery IDRs during awaitingIDR, got %d", failed)
	}
}

func TestP2PMediaBurstFECAndNackMargin(t *testing.T) {
	if m10 := adaptiveFECParity(5, false, 1, 10.0); m10 < 3 {
		t.Fatalf("expected 10%% burst loss floor >=3 parity shards for k=5, got %d", m10)
	}
	if m18 := adaptiveFECParity(6, false, 1, 18.0); m18 < 4 {
		t.Fatalf("expected 18%% burst loss floor >=4 parity shards for k=6, got %d", m18)
	}

	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	mh := newP2PMediaHost(ctx, muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 10.0, 10_000_000, nil, nil, nil, nil, nil)
	cancel()
	time.Sleep(15 * time.Millisecond)

	now := time.Now()
	dataShards := make([][]byte, 4)
	for i := range dataShards {
		dataShards[i] = make([]byte, 512)
	}
	grp := &sentFECGroup{
		key:        10 << 8,
		frameSeq:   10,
		groupIdx:   0,
		groupCount: 1,
		flags:      0,
		ptsUs:      333330,
		k:          4,
		shardSize:  512,
		origLen:    2048,
		dataShards: dataShards,
		paritySent: 2,
		createdAt:  now,
	}
	mh.storeFECGroup(grp)

	nack := make([]byte, 10)
	binary.BigEndian.PutUint32(nack[0:4], 10)
	nack[4] = 0
	nack[5] = 1 // need=1
	binary.BigEndian.PutUint32(nack[6:10], 1)

	mh.cfgMu.Lock()
	mh.rawLossPct = 10.0
	mh.cfgMu.Unlock()
	mh.processNacks(nack, 1, now)
	mh.txMu.Lock()
	sentAt10 := len(mh.txRetransmit)
	mh.txRetransmit = nil
	mh.txMu.Unlock()
	if sentAt10 != 2 {
		t.Fatalf("expected need+1 (2) parity retransmits at 10%% loss, got %d", sentAt10)
	}

	mh.nackMu.Lock()
	grp.lastNackAt = time.Time{}
	mh.nackMu.Unlock()
	mh.cfgMu.Lock()
	mh.rawLossPct = 16.0
	mh.cfgMu.Unlock()
	mh.processNacks(nack, 1, now.Add(50*time.Millisecond))
	mh.txMu.Lock()
	sentAt16 := len(mh.txRetransmit)
	mh.txMu.Unlock()
	if sentAt16 != 3 {
		t.Fatalf("expected need+2 (3) parity retransmits at 16%% loss, got %d", sentAt16)
	}
}

func TestP2PMediaClientMissingWholeFrameTriggersNackWithoutIDR(t *testing.T) {
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, mcCli, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var idrReqs atomic.Int32
	var delivered []uint32
	var mu sync.Mutex

	ctx, cancel := context.WithCancel(context.Background())
	mh := newP2PMediaHost(ctx, muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 10_000_000, nil, nil, func() { idrReqs.Add(1) }, nil, nil)
	cancel()
	time.Sleep(15 * time.Millisecond)

	c := newP2PMediaClient(context.Background(), muxCli, mcCli, uHost.LocalAddr().(*net.UDPAddr), func(payload []byte) {
		if len(payload) >= 13 {
			seq := binary.BigEndian.Uint32(payload[9:13])
			mu.Lock()
			delivered = append(delivered, seq)
			mu.Unlock()
		}
	}, nil)
	c.SetOnRequestIDR(func() { idrReqs.Add(1) })
	c.Close()
	c.UpdateRTT(50.0)

	// Host stores frame #2 (k=1) and multi-group frame #4 (2 groups, k=2 each) in nackMap.
	now := time.Now()
	p2 := make([]byte, 13+256)
	binary.BigEndian.PutUint64(p2[1:9], 33333)
	binary.BigEndian.PutUint32(p2[9:13], 2)
	mh.storeFECGroup(&sentFECGroup{
		key:        2 << 8,
		frameSeq:   2,
		groupIdx:   0,
		groupCount: 1,
		flags:      0,
		ptsUs:      33333,
		k:          1,
		shardSize:  269,
		origLen:    uint16(len(p2)),
		dataShards: [][]byte{p2},
		paritySent: 1,
		createdAt:  now,
	})
	p4g1a := make([]byte, 200)
	p4g1b := make([]byte, 200)
	mh.storeFECGroup(&sentFECGroup{
		key:        (4 << 8) | 1,
		frameSeq:   4,
		groupIdx:   1,
		groupCount: 2,
		flags:      0,
		ptsUs:      66666,
		k:          2,
		shardSize:  200,
		origLen:    400,
		dataShards: [][]byte{p4g1a, p4g1b},
		paritySent: 1,
		createdAt:  now,
	})

	// Deliver IDR #1, skip all shards of #2, deliver P #3, and send group 0 only of P #4 (group 1 missing).
	s1 := encodeMediaVideoShard(1, 16667, streamVideoFlagIDR, 0, 1, 1, 0, 0, 64, 100, make([]byte, 64))
	c.handleVideoShard(s1, now)
	c.tryDeliverFrames(now)

	s3 := encodeMediaVideoShard(3, 50000, 0, 0, 1, 1, 0, 0, 64, 120, make([]byte, 64))
	c.handleVideoShard(s3, now)
	s4g0 := encodeMediaVideoShard(4, 66666, 0, 0, 2, 1, 0, 0, 64, 130, make([]byte, 64))
	c.handleVideoShard(s4g0, now)
	c.tryDeliverFrames(now)

	// Within 5ms reorder window (< grace), shouldFlushImmediateFeedback should hold off.
	if c.shouldFlushImmediateFeedback(now.Add(5*time.Millisecond), now.Add(-100*time.Millisecond)) {
		t.Fatalf("expected reorder grace to suppress immediate NACK at +5ms")
	}

	// After reorder grace (+35ms << 230ms pTimeout), client must emit full-group NACK for missing #2 immediately.
	tNack := now.Add(35 * time.Millisecond)
	if !c.shouldFlushImmediateFeedback(tNack, now.Add(-100*time.Millisecond)) {
		t.Fatalf("expected missing frame #2 to trigger immediate feedback flush at +35ms")
	}
	fbFloor := c.feedbackFloor()
	_, _, nackRetry, _ := clientTimingForPath(50.0, false, true)
	nacks := c.collectPendingNacks(tNack, fbFloor, nackRetry, true, mediaMaxNackEntries)
	if len(nacks) != 1 || nacks[0].frameSeq != 2 || nacks[0].bitmap != ^uint32(0) {
		t.Fatalf("unexpected missing-gap NACKs at +35ms: %+v", nacks)
	}
	// Once tail wait elapses (+105ms << 230ms pTimeout), tail missing group (#4, g1) must also be NACKed.
	nacksG1 := c.collectPendingNacks(now.Add(105*time.Millisecond), fbFloor, nackRetry, true, mediaMaxNackEntries)
	if len(nacksG1) != 2 || nacksG1[1].frameSeq != 4 || nacksG1[1].gIdx != 1 || nacksG1[1].bitmap != ^uint32(0) {
		t.Fatalf("unexpected missing-gap NACKs at +105ms: %+v", nacksG1)
	}
	nacks = []mediaNackRec{nacks[0], nacksG1[1]}

	// Feed those wire NACKs into host processNacks -> host retransmits full group shards.
	rawNack := make([]byte, len(nacks)*10)
	for i, n := range nacks {
		off := i * 10
		binary.BigEndian.PutUint32(rawNack[off:off+4], n.frameSeq)
		rawNack[off+4] = n.gIdx
		rawNack[off+5] = n.need
		binary.BigEndian.PutUint32(rawNack[off+6:off+10], n.bitmap)
	}
	mh.processNacks(rawNack, len(nacks), tNack)

	mh.txMu.Lock()
	retx := append([]queuedMediaShard(nil), mh.txRetransmit...)
	mh.txMu.Unlock()
	if len(retx) < 3 {
		t.Fatalf("expected host processNacks to emit shards for #2 and #4/g1 (>=3), got %d", len(retx))
	}
	if mh.totalNackTx.Load() == 0 {
		t.Fatalf("expected totalNackTx to increment")
	}

	// Deliver retransmitted shards to client -> #2, #3, #4 must deliver smoothly with zero IDR requests.
	tDeliver := tNack.Add(35 * time.Millisecond)
	for _, pkt := range retx {
		c.handleVideoShard(pkt.plain, tDeliver)
	}
	c.checkFrameTimeoutsAndDeliver(tDeliver)

	mu.Lock()
	got := append([]uint32(nil), delivered...)
	mu.Unlock()
	if len(got) != 4 || got[0] != 1 || got[1] != 2 || got[2] != 3 || got[3] != 4 {
		t.Fatalf("expected seamless NACK recovery [1 2 3 4], got %v", got)
	}
	if c.awaitingIDR || idrReqs.Load() != 0 {
		t.Fatalf("expected zero awaitingIDR / IDR requests on recovered frames, got awaiting=%v idr=%d", c.awaitingIDR, idrReqs.Load())
	}
}

func TestP2PMediaWanSmallPFrameProtectedByFEC(t *testing.T) {
	if m := adaptiveFECParityForPath(1, false, 1, 0.0, 0.0, 50.0, false); m < 1 {
		t.Fatalf("expected WAN small P-frame (k=1) at 0%% reported loss to get m>=1 FEC, got %d", m)
	}
	if m := adaptiveFECParityForPath(1, false, 1, 5.0, 5.0, 50.0, false); m < 2 {
		t.Fatalf("expected WAN small P-frame (k=1) at 5%% loss to get m>=2 FEC, got %d", m)
	}
	if m := adaptiveFECParityForPath(1, false, 1, 0.0, 0.0, 6.0, true); m != 0 {
		t.Fatalf("expected clean LAN small P-frame (k=1) to keep m=0 FEC, got %d", m)
	}
}

func TestP2PMediaHostNotTrappedAtFloorByPacerAgeOrIdleJitter(t *testing.T) {
	floor2100 := computeAdaptiveBitrateFloor(2100, 1314, true, 15_000_000)
	if floor2100 < 1_450_000 {
		t.Fatalf("expected 2100x1314 HEVC bitrate floor >= 1.45 Mbps for legible IDRs, got %d", floor2100)
	}

	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	mh := newP2PMediaHost(ctx, muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 15_000_000, nil, nil, nil, nil, nil)
	cancel()
	time.Sleep(15 * time.Millisecond)
	mh.SetVideoProfile(2100, 1314, 60, 15_000_000, true)

	// 1) An IDR queued 175ms in the host pacer (28 shards) with healthy network OWD (8ms) and
	//    normal Wi-Fi RTT variance (52ms vs stale 22ms minRtt) must NOT self-trigger congestion cut.
	now := time.Now()
	mh.cfgMu.Lock()
	mh.adaptiveBps = floor2100
	mh.minRttMs = 22.0
	mh.rttMs = 52.0
	mh.jitterMs = 6.5
	mh.lastRealGrowAt = now.Add(-1 * time.Second)
	mh.cfgMu.Unlock()

	mh.bytesSent.Store(600_000)
	mh.txMu.Lock()
	mh.lastEnqueuedSeq = 12
	mh.txShards = make([]queuedMediaShard, 28)
	for i := range mh.txShards {
		mh.txShards[i] = queuedMediaShard{isIDR: true, queuedAt: now.Add(-175 * time.Millisecond)}
	}
	mh.txMu.Unlock()

	mh.handleFeedback(makeTestFeedbackPkt(8.0, 0.0, 0.0))
	mh.cfgMu.Lock()
	if mh.adaptiveBps < floor2100 || mh.softCeilingBps != 0 {
		t.Fatalf("expected pacer IDR drain + calm OWD not to cut or lock softCeiling, got cap=%d sc=%d", mh.adaptiveBps, mh.softCeilingBps)
	}

	// 2) An isolated OWD spike while idle (txWireBps=250kbps << 4M cap, q=0) must NOT collapse cap or lock softCeilingBps.
	mh.adaptiveBps = 4_000_000
	mh.txSampleAt = now.Add(-1 * time.Second)
	mh.txSampleBytes = 600_000
	mh.bytesSent.Store(600_000 + 31_250) // ~250 kbps
	mh.txWireBps = 250_000
	mh.lastRealGrowAt = now.Add(-500 * time.Millisecond)
	mh.lastCutAt = now.Add(-2 * time.Second)
	mh.cfgMu.Unlock()
	mh.txMu.Lock()
	mh.txShards = nil
	mh.txMu.Unlock()

	mh.handleFeedback(makeTestFeedbackPkt(95.0, 0.0, 0.0))
	mh.cfgMu.Lock()
	gotCap, gotSC := mh.adaptiveBps, mh.softCeilingBps
	mh.cfgMu.Unlock()
	if gotCap < 4_000_000 || gotSC != 0 {
		t.Fatalf("expected isolated idle spike not to collapse cap or latch softCeilingBps, got cap=%d sc=%d", gotCap, gotSC)
	}
}

func TestP2PMediaHost50MbpsNoUint32OverflowCut(t *testing.T) {
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	mh := newP2PMediaHost(context.Background(), muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 50_000_000, nil, nil, nil, nil, nil)
	defer mh.Close()
	mh.SetVideoProfile(2800, 1752, 60, 50_000_000, true)

	now := time.Now()
	mh.cfgMu.Lock()
	mh.adaptiveBps = 50_000_000
	mh.lastRealGrowAt = now.Add(-500 * time.Millisecond)
	mh.lastCutAt = now.Add(-1 * time.Second)
	mh.cfgMu.Unlock()

	mh.handleFeedback(makeTestFeedbackPkt(90.0, 0.0, 0.0))
	mh.cfgMu.Lock()
	gotCap, gotSC := mh.adaptiveBps, mh.softCeilingBps
	mh.cfgMu.Unlock()
	if gotCap < 35_000_000 || gotSC < 40_000_000 {
		t.Fatalf("expected 50Mbps congestion cut without uint32 wraparound, got cap=%d sc=%d", gotCap, gotSC)
	}
}

func TestP2PMediaClientDoesNotNackInFlightPacedGroupPrematurely(t *testing.T) {
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uCli.Close()
	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, mcCli, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	mh := newP2PMediaHost(ctx, muxHost, mcHost, uCli.LocalAddr().(*net.UDPAddr), 0, 10_000_000, nil, nil, nil, nil, nil)
	cancel()
	time.Sleep(15 * time.Millisecond)

	c := newP2PMediaClient(context.Background(), muxCli, mcCli, uHost.LocalAddr().(*net.UDPAddr), nil, nil)
	c.Close()
	c.UpdateRTT(35.0)

	t0 := time.Now()
	idr := encodeMediaVideoShard(1, 16667, streamVideoFlagIDR, 0, 1, 1, 0, 0, 64, 100, make([]byte, 64))
	c.handleVideoShard(idr, t0)
	c.tryDeliverFrames(t0)

	// Simulate a 12-shard scroll P-frame arriving smoothly every 4ms across 20ms (> fbFloor 10ms) with zero drops:
	// must NOT fire any NACK mid-pacing.
	for sIdx := uint8(0); sIdx <= 5; sIdx++ {
		at := t0.Add(time.Duration(20+int(sIdx)*4) * time.Millisecond)
		s := encodeMediaVideoShard(2, 33334, 0, 0, 1, 12, 0, sIdx, 6000, uint32(120+int(sIdx)*4), make([]byte, 500))
		c.handleVideoShard(s, at)
		fbFloor := c.feedbackFloor()
		_, _, nackRetry, _ := clientTimingForPath(35.0, false, true)
		if got := c.collectPendingNacks(at, fbFloor, nackRetry, true, mediaMaxNackEntries); len(got) != 0 {
			t.Fatalf("expected 0 NACKs while shards 0..%d arrive smoothly every 4ms, got %+v", sIdx, got)
		}
	}

	// Host still has shards 6..11 queued unsent in txShards: even if client asks for 6..11, host skips unsent shards!
	dataShards := make([][]byte, 12)
	for j := 0; j < 12; j++ {
		dataShards[j] = make([]byte, 500)
	}
	mh.storeFECGroup(&sentFECGroup{
		key:        2 << 8,
		frameSeq:   2,
		groupIdx:   0,
		groupCount: 1,
		k:          12,
		shardSize:  500,
		origLen:    6000,
		dataShards: dataShards,
		createdAt:  t0,
	})
	mh.txMu.Lock()
	for sIdx := uint8(6); sIdx < 12; sIdx++ {
		mh.txShards = append(mh.txShards, queuedMediaShard{
			frameSeq: 2,
			queuedAt: t0,
			plain:    encodeMediaVideoShard(2, 33334, 0, 0, 1, 12, 0, sIdx, 6000, 140, dataShards[sIdx]),
		})
	}
	mh.txMu.Unlock()

	rawNack := make([]byte, 10)
	binary.BigEndian.PutUint32(rawNack[0:4], 2)
	rawNack[4] = 0
	rawNack[5] = 6
	binary.BigEndian.PutUint32(rawNack[6:10], uint32(0xFC0)) // bits 6..11
	mh.processNacks(rawNack, 1, t0.Add(50*time.Millisecond))
	mh.txMu.Lock()
	retxLen := len(mh.txRetransmit)
	mh.txMu.Unlock()
	if retxLen != 0 {
		t.Fatalf("expected host processNacks not to retransmit shards still unsent in txShards, got %d", retxLen)
	}
}

func TestP2PMediaHostCleanUserLowBitrateScrollBurstNoFalseOverflowIDR(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen host: %v", err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen client: %v", err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var idrReqs atomic.Int32
	mh := newP2PMediaHost(
		context.Background(),
		muxHost,
		mcHost,
		uCli.LocalAddr().(*net.UDPAddr),
		0,
		2_000_000,
		nil,
		nil,
		func() { idrReqs.Add(1) },
		nil,
		nil,
	)
	defer mh.Close()
	mh.SetVideoProfile(2800, 1752, 30, 2_000_000, true)

	mh.cfgMu.Lock()
	mh.rttMs = 35.0
	mh.minRttMs = 30.0
	mh.rawLossPct = 0
	mh.effLossPct = 0
	mh.owdDeltaMs = 5.0
	mh.softCeilingBps = 0
	mh.adaptiveBps = 2_000_000
	mh.cfgMu.Unlock()

	makeFrame := func(seq uint32, isIDR bool, size int) []byte {
		pl := make([]byte, 13+size)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(seq*33333))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		return pl
	}

	mh.EnqueueVideoFrame(makeFrame(1, true, 16*1024))
	time.Sleep(150 * time.Millisecond)

	for seq := uint32(2); seq <= 5; seq++ {
		mh.EnqueueVideoFrame(makeFrame(seq, false, 18*1024))
		if seq < 5 {
			time.Sleep(35 * time.Millisecond)
		}
	}
	time.Sleep(120 * time.Millisecond)

	mh.txMu.Lock()
	dropping := mh.droppingUntilIDR
	mh.txMu.Unlock()
	if idrReqs.Load() != 0 || dropping {
		t.Fatalf("expected healthy 2 Mbps scroll burst not to trigger false overflow IDR, idrReqs=%d dropping=%v", idrReqs.Load(), dropping)
	}
}

func TestP2PMediaHostDoesNotRetransmitDiscardedOrPreemptedFrames(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen host: %v", err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen client: %v", err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var idrReqs atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	mh := newP2PMediaHost(
		ctx,
		muxHost,
		mcHost,
		uCli.LocalAddr().(*net.UDPAddr),
		0,
		2_000_000,
		nil,
		nil,
		func() { idrReqs.Add(1) },
		nil,
		nil,
	)
	cancel()
	time.Sleep(15 * time.Millisecond)

	mh.SetVideoProfile(1920, 1080, 60, 2_000_000, true)
	makeFrame := func(seq uint32, isIDR bool, size int) []byte {
		pl := make([]byte, 13+size)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(seq*16667))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		return pl
	}

	mh.EnqueueVideoFrame(makeFrame(1, true, 16*1024))
	for seq := uint32(2); seq <= 25; seq++ {
		mh.EnqueueVideoFrame(makeFrame(seq, false, 24*1024))
	}

	buildNackFeedback := func(seqs ...uint32) []byte {
		fb := make([]byte, 29+len(seqs)*10)
		fb[0] = mediaPktFeedback
		fb[28] = byte(len(seqs))
		for i, seq := range seqs {
			off := 29 + i*10
			binary.BigEndian.PutUint32(fb[off:off+4], seq)
			fb[off+4] = 0
			fb[off+5] = 2
			binary.BigEndian.PutUint32(fb[off+6:off+10], ^uint32(0))
		}
		return fb
	}

	mh.handleFeedback(buildNackFeedback(5, 10))
	mh.txMu.Lock()
	retxDropped := len(mh.txRetransmit)
	mh.txMu.Unlock()
	if retxDropped != 0 || mh.totalNackTx.Load() != 0 {
		t.Fatalf("expected dropped GOP frames not to resurrect into txRetransmit, retx=%d totalNack=%d", retxDropped, mh.totalNackTx.Load())
	}

	// Enqueue recovery IDR #27 (preempts prior frames) and ensure NACKs on old frames #1/#10 neither retransmit nor re-request IDR.
	mh.EnqueueVideoFrame(makeFrame(27, true, 16*1024))
	idrReqs.Store(0)
	mh.cfgMu.Lock()
	mh.lastIDRAt = time.Time{}
	mh.cfgMu.Unlock()

	mh.handleFeedback(buildNackFeedback(1, 10))
	mh.txMu.Lock()
	retxPreempted := len(mh.txRetransmit)
	mh.txMu.Unlock()
	if retxPreempted != 0 || mh.totalNackTx.Load() != 0 || idrReqs.Load() != 0 {
		t.Fatalf("expected preempted frames not to retransmit or re-trigger IDR, retx=%d nack=%d idrReqs=%d", retxPreempted, mh.totalNackTx.Load(), idrReqs.Load())
	}
}

func TestP2PMediaHostLowBitrateLargeIDRNoSelfOverflowOrStorm(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen host: %v", err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen client: %v", err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, _, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var idrReqs atomic.Int32
	mh := newP2PMediaHost(
		context.Background(),
		muxHost,
		mcHost,
		uCli.LocalAddr().(*net.UDPAddr),
		0,
		2_000_000,
		nil,
		nil,
		func() { idrReqs.Add(1) },
		nil,
		nil,
	)
	defer mh.Close()
	mh.SetVideoProfile(2800, 1752, 30, 2_000_000, true)

	mh.cfgMu.Lock()
	mh.rttMs = 30.0
	mh.minRttMs = 28.0
	mh.rawLossPct = 0
	mh.effLossPct = 0
	mh.owdDeltaMs = 5.0
	mh.softCeilingBps = 0
	mh.adaptiveBps = 2_000_000
	mh.cfgMu.Unlock()

	makeFrame := func(seq uint32, isIDR bool, size int) []byte {
		pl := make([]byte, 13+size)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(seq*33333))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		return pl
	}

	// Enqueue a realistic 64 KB IDR at 2 Mbps and stream trailing P-frames while poking RequestIDR().
	mh.EnqueueVideoFrame(makeFrame(1, true, 64*1024))
	for i, seq := 0, uint32(2); seq <= 6; i, seq = i+1, seq+1 {
		mh.RequestIDR()
		time.Sleep(35 * time.Millisecond)
		mh.EnqueueVideoFrame(makeFrame(seq, false, 8*1024))
	}
	time.Sleep(150 * time.Millisecond)

	mh.txMu.Lock()
	dropping := mh.droppingUntilIDR
	mh.txMu.Unlock()
	if dropping {
		t.Fatalf("expected 64 KB IDR at 2 Mbps to drain cleanly without self-overflow")
	}
	if idrReqs.Load() != 0 {
		t.Fatalf("expected in-flight fresh IDR at txShards head to suppress redundant RequestIDR calls, got %d", idrReqs.Load())
	}
}

func TestNormalizeMediaVideoDimensionsAllowsPortraitEnvelopes(t *testing.T) {
	cases := []struct {
		inW, inH, wantW, wantH int
	}{
		{1752, 2800, 1752, 2800},
		{1440, 2560, 1440, 2560},
		{2160, 3840, 2160, 3840},
		{540, 960, 540, 960},
		{2560, 2800, 2560, 2400},
		{2800, 1752, 2800, 1752},
	}
	for _, tc := range cases {
		gotW, gotH := normalizeMediaVideoDimensions(tc.inW, tc.inH)
		if gotW != tc.wantW || gotH != tc.wantH {
			t.Fatalf("normalizeMediaVideoDimensions(%d, %d) = (%d, %d), want (%d, %d)",
				tc.inW, tc.inH, gotW, gotH, tc.wantW, tc.wantH)
		}
	}
}

func TestP2PMediaOversizedIDRAt15MbpsNoSelfPreemptDeadlock(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen host: %v", err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen client: %v", err)
	}
	defer uCli.Close()
	_ = uHost.SetWriteBuffer(4 << 20)
	_ = uHost.SetReadBuffer(4 << 20)
	_ = uCli.SetWriteBuffer(4 << 20)
	_ = uCli.SetReadBuffer(4 << 20)

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, mcCli, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var hostIDRReqs atomic.Int32
	mh := newP2PMediaHost(
		context.Background(),
		muxHost,
		mcHost,
		uCli.LocalAddr().(*net.UDPAddr),
		0,
		15_000_000,
		nil,
		nil,
		func() { hostIDRReqs.Add(1) },
		nil,
		nil,
	)
	defer mh.Close()
	mh.isLanPeer.Store(false)
	mh.SetVideoProfile(2800, 1646, 30, 15_000_000, false)
	mh.cfgMu.Lock()
	mh.rttMs = 19.0
	mh.minRttMs = 18.0
	mh.adaptiveBps = 15_000_000
	mh.cfgMu.Unlock()

	var delivMu sync.Mutex
	delivered := make(map[uint32]int)
	cli := newP2PMediaClient(
		context.Background(),
		muxCli,
		mcCli,
		uHost.LocalAddr().(*net.UDPAddr),
		func(pl []byte) {
			if len(pl) >= 13 {
				seq := binary.BigEndian.Uint32(pl[9:13])
				delivMu.Lock()
				delivered[seq] = len(pl) - 13
				delivMu.Unlock()
			}
		},
		nil,
	)
	defer cli.Close()
	cli.isLanPeer = false
	cli.UpdateRTT(19.0)

	makeFrame := func(seq uint32, isIDR bool, size int) []byte {
		pl := make([]byte, 13+size)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(seq*33333))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		for i := 13; i < len(pl); i++ {
			pl[i] = byte((i + int(seq)) & 0xFF)
		}
		return pl
	}

	const bigIDRBytes = 830 * 1024
	// Enqueue an 830 KB IDR (like 2800x1646 H264-SW full-screen terminal text at 15 Mbps),
	// stream trailing P-frames across its ~420ms drain window, and poke RequestIDR() every 180ms
	// (modeling an older client that still retries IDR while awaiting recovery).
	mh.EnqueueVideoFrame(makeFrame(1, true, bigIDRBytes))
	for seq := uint32(2); seq <= 13; seq++ {
		time.Sleep(55 * time.Millisecond)
		if seq == 5 || seq == 8 {
			mh.RequestIDR()
		}
		mh.EnqueueVideoFrame(makeFrame(seq, false, 4*1024))
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		delivMu.Lock()
		got1 := delivered[1]
		gotLast := delivered[13]
		delivMu.Unlock()
		if got1 == bigIDRBytes && gotLast == 4*1024 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	delivMu.Lock()
	got1 := delivered[1]
	got13 := delivered[13]
	delivCount := len(delivered)
	delivMu.Unlock()
	if got1 != bigIDRBytes {
		t.Fatalf("expected complete 830 KB IDR #1 delivered intact, got %d bytes (total delivered=%d)", got1, delivCount)
	}
	if got13 != 4*1024 || delivCount != 13 {
		t.Fatalf("expected all 13 frames delivered after 830 KB IDR without overflow, got count=%d frame13=%d", delivCount, got13)
	}

	mh.txMu.Lock()
	dropping := mh.droppingUntilIDR
	mh.txMu.Unlock()
	mh.perfMu.Lock()
	preempts := mh.perfPreempts
	mh.perfMu.Unlock()
	if dropping || preempts != 0 || hostIDRReqs.Load() != 0 {
		t.Fatalf("expected zero overflow/preemption/redundant IDR for 830 KB IDR @ 15 Mbps, got dropping=%v preempts=%d idrReqs=%d",
			dropping, preempts, hostIDRReqs.Load())
	}
}

func TestP2PMediaHostOversizedIDRWithHeavyScrollOverflowDrainsBeforeNextIDR(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen host: %v", err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen client: %v", err)
	}
	defer uCli.Close()
	_ = uHost.SetWriteBuffer(4 << 20)
	_ = uHost.SetReadBuffer(4 << 20)
	_ = uCli.SetWriteBuffer(4 << 20)
	_ = uCli.SetReadBuffer(4 << 20)

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	mcHost, mcCli, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var hostIDRReqs atomic.Int32
	idrReqCh := make(chan struct{}, 8)
	mh := newP2PMediaHost(
		context.Background(),
		muxHost,
		mcHost,
		uCli.LocalAddr().(*net.UDPAddr),
		0,
		15_000_000,
		nil,
		nil,
		func() {
			hostIDRReqs.Add(1)
			select {
			case idrReqCh <- struct{}{}:
			default:
			}
		},
		nil,
		nil,
	)
	defer mh.Close()
	mh.isLanPeer.Store(false)
	mh.SetVideoProfile(2800, 1646, 30, 15_000_000, false)
	mh.cfgMu.Lock()
	mh.rttMs = 20.0
	mh.minRttMs = 19.0
	mh.adaptiveBps = 15_000_000
	mh.cfgMu.Unlock()

	var delivMu sync.Mutex
	delivered := make(map[uint32]int)
	cli := newP2PMediaClient(
		context.Background(),
		muxCli,
		mcCli,
		uHost.LocalAddr().(*net.UDPAddr),
		func(pl []byte) {
			if len(pl) >= 13 {
				seq := binary.BigEndian.Uint32(pl[9:13])
				delivMu.Lock()
				delivered[seq] = len(pl) - 13
				delivMu.Unlock()
			}
		},
		nil,
	)
	defer cli.Close()
	cli.isLanPeer = false
	cli.UpdateRTT(20.0)

	makeFrame := func(seq uint32, isIDR bool, size int) []byte {
		pl := make([]byte, 13+size)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(seq*33333))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		return pl
	}

	const bigIDRBytes = 830 * 1024
	// Enqueue an 830 KB IDR followed immediately by heavy 75 KB P-frames that exceed maxShards:
	// host must drop the trailing P-frames but let IDR #1 finish draining before requesting IDR #2.
	mh.EnqueueVideoFrame(makeFrame(1, true, bigIDRBytes))
	for seq := uint32(2); seq <= 12; seq++ {
		mh.EnqueueVideoFrame(makeFrame(seq, false, 75*1024))
		time.Sleep(15 * time.Millisecond)
	}

	// While IDR #1 is still draining, host must NOT have requested a preempting IDR yet.
	if reqsDuringDrain := hostIDRReqs.Load(); reqsDuringDrain != 0 {
		t.Fatalf("expected recovery IDR request deferred until oversized head IDR finishes draining, got %d early requests", reqsDuringDrain)
	}

	// Wait for host to finish draining IDR #1 and then emit the deferred recovery IDR request.
	select {
	case <-idrReqCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for deferred recovery IDR request after oversized head IDR drained")
	}

	// Client must have received complete IDR #1 intact.
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		delivMu.Lock()
		got1 := delivered[1]
		delivMu.Unlock()
		if got1 == bigIDRBytes {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	delivMu.Lock()
	got1 := delivered[1]
	delivMu.Unlock()
	if got1 != bigIDRBytes {
		t.Fatalf("expected complete 830 KB IDR #1 delivered before deferred recovery IDR, got %d bytes", got1)
	}

	// Now feed recovery IDR #13 and verify it also delivers cleanly into the empty queue.
	mh.EnqueueVideoFrame(makeFrame(13, true, bigIDRBytes))
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		delivMu.Lock()
		got13 := delivered[13]
		delivMu.Unlock()
		if got13 == bigIDRBytes {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	delivMu.Lock()
	got13 := delivered[13]
	delivMu.Unlock()
	if got13 != bigIDRBytes {
		t.Fatalf("expected recovery 830 KB IDR #13 delivered cleanly, got %d bytes", got13)
	}
}

func TestP2PMediaClientSuppressesIDRSpamWhileLargeIDRActivelyArriving(t *testing.T) {
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uCli.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	muxCli := newMediaMuxPacketConn(uCli)
	_, mcCli, cleanup := makeTestCipherPair(t, muxHost, muxCli, uHost.LocalAddr().(*net.UDPAddr))
	defer cleanup()

	var delivered []uint32
	c := newP2PMediaClient(
		context.Background(),
		muxCli,
		mcCli,
		uHost.LocalAddr().(*net.UDPAddr),
		func(pl []byte) {
			if len(pl) >= 13 {
				delivered = append(delivered, binary.BigEndian.Uint32(pl[9:13]))
			}
		},
		nil,
	)
	c.Close()
	c.isLanPeer = false
	c.UpdateRTT(19.0)

	var idrReqs atomic.Int32
	c.SetOnRequestIDR(func() { idrReqs.Add(1) })

	t0 := time.Now()
	s1 := encodeMediaVideoShard(1, 33333, streamVideoFlagIDR, 0, 1, 1, 0, 0, 64, 100, make([]byte, 64))
	c.handleVideoShard(s1, t0)
	c.tryDeliverFrames(t0)

	// Gap at #2 -> timeout -> enter awaitingIDR and emit initial IDR request.
	s3 := encodeMediaVideoShard(3, 99999, 0, 0, 1, 1, 0, 0, 64, 120, make([]byte, 64))
	c.handleVideoShard(s3, t0.Add(20*time.Millisecond))
	tAwait := t0.Add(260 * time.Millisecond)
	c.checkFrameTimeoutsAndDeliver(tAwait)
	c.sendFeedback(tAwait.Add(5 * time.Millisecond))
	if idrReqs.Load() != 1 {
		t.Fatalf("expected 1 initial IDR request upon entering awaitingIDR, got %d", idrReqs.Load())
	}

	// Stream a 32-group recovery IDR #10 steadily across 480ms (well past idrRetry=180ms & base idrTimeout=300ms):
	// client must NOT spam redundant IDR requests or time out #10 while shards keep arriving.
	const gCount = 32
	for g := 0; g < gCount; g++ {
		at := tAwait.Add(time.Duration(25+g*15) * time.Millisecond)
		sh := encodeMediaVideoShard(10, 333330, streamVideoFlagIDR, uint8(g), gCount, 1, 0, 0, 64, uint32(300+g*15), make([]byte, 64))
		c.handleVideoShard(sh, at)
		c.checkFrameTimeoutsAndDeliver(at)
		if g < gCount-1 {
			c.sendFeedback(at)
		}
	}
	if idrReqs.Load() != 1 {
		t.Fatalf("expected 0 redundant IDR requests while 32-group IDR #10 was actively arriving, total=%d", idrReqs.Load())
	}
	if len(delivered) != 2 || delivered[1] != 10 {
		t.Fatalf("expected large IDR #10 delivered intact without false timeout, got %v", delivered)
	}

	// Now verify a genuinely stalled partial IDR still resumes IDR retries and times out promptly.
	tStallBase := tAwait.Add(700 * time.Millisecond)
	s12 := encodeMediaVideoShard(12, 400000, 0, 0, 1, 1, 0, 0, 64, 900, make([]byte, 64))
	c.handleVideoShard(s12, tStallBase) // gap at #11
	c.checkFrameTimeoutsAndDeliver(tStallBase.Add(240 * time.Millisecond))
	c.sendFeedback(tStallBase.Add(245 * time.Millisecond))
	reqsBeforePartial := idrReqs.Load()

	// Receive only group 0 of a 16-group IDR #20, then stall completely.
	tPartial := tStallBase.Add(260 * time.Millisecond)
	p20 := encodeMediaVideoShard(20, 666660, streamVideoFlagIDR, 0, 16, 1, 0, 0, 64, 1100, make([]byte, 64))
	c.handleVideoShard(p20, tPartial)
	// At +50ms (still active) -> suppressed.
	c.sendFeedback(tPartial.Add(50 * time.Millisecond))
	if idrReqs.Load() != reqsBeforePartial {
		t.Fatalf("expected active partial IDR #20 at +50ms not to trigger redundant IDR")
	}
	// At +220ms (> idrRetry=180ms with zero new shards) -> must resume requesting IDR!
	c.sendFeedback(tPartial.Add(220 * time.Millisecond))
	if idrReqs.Load() <= reqsBeforePartial {
		t.Fatalf("expected stalled partial IDR #20 after >idrRetry to resume IDR request, got %d vs %d", idrReqs.Load(), reqsBeforePartial)
	}
	// At +350ms (> idrTimeout=300ms since lastAt) -> must time out #20 and clear pendingIDRSeq.
	c.checkFrameTimeoutsAndDeliver(tPartial.Add(350 * time.Millisecond))
	if c.pendingIDRSeq != 0 || !c.awaitingIDR {
		t.Fatalf("expected stalled IDR #20 timed out after >idrTimeout, got pending=%d awaiting=%v", c.pendingIDRSeq, c.awaitingIDR)
	}
}
