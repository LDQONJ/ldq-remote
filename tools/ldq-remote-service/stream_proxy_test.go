package tunnel

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	mrand "math/rand"
	"net"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

type wanTestSimProxy struct {
	aAddr      *net.UDPAddr
	bAddr      *net.UDPAddr
	aConn      *net.UDPConn
	oneWayBase time.Duration
	jitterMax  time.Duration
	bps        int64
	lossPct    float64
	stopCh     chan struct{}
}

func startWanTestSim(oneWay time.Duration, mbps float64, lossPct float64, targetB *net.UDPAddr) (*wanTestSimProxy, *net.UDPAddr, error) {
	return startWanTestSimJitter(oneWay, 0, mbps, lossPct, targetB)
}

func startWanTestSimJitter(oneWay time.Duration, jitterMax time.Duration, mbps float64, lossPct float64, targetB *net.UDPAddr) (*wanTestSimProxy, *net.UDPAddr, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		return nil, nil, err
	}
	w := &wanTestSimProxy{
		bAddr:      targetB,
		aConn:      c,
		oneWayBase: oneWay,
		jitterMax:  jitterMax,
		bps:        int64(mbps * 1000 * 1000 / 8),
		lossPct:    lossPct,
		stopCh:     make(chan struct{}),
	}
	go w.run()
	return w, c.LocalAddr().(*net.UDPAddr), nil
}

func (w *wanTestSimProxy) run() {
	type pkt struct {
		data []byte
		to   *net.UDPAddr
		send time.Time
	}
	var mu sync.Mutex
	var nextFreeDown, nextFreeUp time.Time
	var lastDeliverDown, lastDeliverUp time.Time
	ch := make(chan pkt, 4096)

	go func() {
		for {
			select {
			case <-w.stopCh:
				return
			case p := <-ch:
				if wait := time.Until(p.send); wait > 0 {
					time.Sleep(wait)
				}
				_, _ = w.aConn.WriteToUDP(p.data, p.to)
			}
		}
	}()

	buf := make([]byte, 4096)
	rng := mrand.New(mrand.NewSource(42))
	for {
		n, remote, err := w.aConn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		cp := append([]byte(nil), buf[:n]...)
		mu.Lock()
		isFromB := remote.String() == w.bAddr.String()
		if !isFromB {
			w.aAddr = copyUDPAddr(remote)
		}
		var dst *net.UDPAddr
		var nextFree *time.Time
		var lastDeliver *time.Time
		if isFromB {
			dst = w.aAddr
			nextFree = &nextFreeDown
			lastDeliver = &lastDeliverDown
		} else {
			dst = w.bAddr
			nextFree = &nextFreeUp
			lastDeliver = &lastDeliverUp
		}
		if dst == nil {
			mu.Unlock()
			continue
		}
		if w.lossPct > 0 && rng.Float64()*100.0 < w.lossPct {
			mu.Unlock()
			continue
		}
		now := time.Now()
		serDur := time.Duration(float64(len(cp)) / float64(w.bps) * float64(time.Second))
		startTx := now
		if nextFree.After(startTx) {
			if nextFree.Sub(now) > 250*time.Millisecond {
				mu.Unlock()
				continue
			}
			startTx = *nextFree
		}
		*nextFree = startTx.Add(serDur)
		var jitter time.Duration
		if w.jitterMax > 0 {
			jitter = time.Duration(rng.Int63n(int64(w.jitterMax)))
		}
		// Keep FIFO packet delivery order per direction unless packet drops (mirrors cellular/WiFi AP queues).
		deliverAt := startTx.Add(serDur).Add(w.oneWayBase).Add(jitter)
		if deliverAt.Before(*lastDeliver) {
			deliverAt = *lastDeliver
		}
		*lastDeliver = deliverAt
		mu.Unlock()

		select {
		case ch <- pkt{data: cp, to: dst, send: deliverAt}:
		default:
		}
	}
}

func (w *wanTestSimProxy) close() {
	close(w.stopCh)
	_ = w.aConn.Close()
}

func TestProxyStreamHostCongestionAndGopOrdering50msWAN(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	idHost, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	if err != nil {
		t.Fatal(err)
	}
	idCli, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	if err != nil {
		t.Fatal(err)
	}
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	defer uCli.Close()

	// Simulate 50ms RTT (25ms each way) 10 Mbps WAN link with 0.5% packet loss.
	sim, simAddr, err := startWanTestSim(25*time.Millisecond, 10.0, 0.5, uHost.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sim.close()

	trHost := &quic.Transport{Conn: uHost}
	defer trHost.Close()
	trCli := &quic.Transport{Conn: uCli}
	defer trCli.Close()

	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	ln, err := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan *quic.Conn, 1)
	go func() {
		c, aErr := ln.Accept(ctx)
		if aErr == nil {
			accepted <- c
		}
	}()

	cliConn, err := trCli.Dial(ctx, simAddr, clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer cliConn.CloseWithError(0, "done")
	hostConn := <-accepted

	hostSideApp, hostSideProxy := net.Pipe()
	cliSideProxy, cliSideApp := net.Pipe()

	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrlCli.Write([]byte{streamTypeStreamCtrl})
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var h [1]byte
	_, _ = ctrlHost.Read(h[:])

	go proxyStreamHost(hostConn, ctrlHost, hostSideProxy)
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliSideProxy)

	// Send MSG_HELLO requesting 15 Mbps (> 10 Mbps WAN bottleneck) to trigger closed-loop adaptation.
	hello := []byte{0x0A, 0xF0, 0x06, 0xD8, 30, 15, 0x07}
	if err := writeFramedPacket(cliSideApp, streamMsgHello, hello); err != nil {
		t.Fatal(err)
	}

	const totalFrames = 60
	var seqList []uint32
	lats := make([]time.Duration, 0, totalFrames)
	doneRx := make(chan struct{})
	go func() {
		defer close(doneRx)
		for len(lats) < totalFrames {
			mt, payload, rErr := readFramedPacket(cliSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgVideoFrame && len(payload) >= 13 {
				sentNs := int64(binary.BigEndian.Uint64(payload[1:9]))
				seq := binary.BigEndian.Uint32(payload[9:13])
				seqList = append(seqList, seq)
				lats = append(lats, time.Since(time.Unix(0, sentNs)))
			}
		}
	}()

	var dynamicScaleBps atomic.Uint32
	dynamicScaleBps.Store(15_000_000)
	var paceMs atomic.Uint32
	var capAdjustCount atomic.Int32
	var idrReq atomic.Bool
	go func() {
		for {
			mt, pl, rErr := readFramedPacket(hostSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgRequestIDR {
				idrReq.Store(true)
			} else if mt == streamMsgSetBitrateCap && len(pl) >= 4 {
				capAdjustCount.Add(1)
				dynamicScaleBps.Store(binary.BigEndian.Uint32(pl[:4]))
				if len(pl) >= 6 {
					paceMs.Store(uint32(binary.BigEndian.Uint16(pl[4:6])))
				}
			}
		}
	}()

	for i := 0; i < totalFrames; i++ {
		time.Sleep(time.Second/30 + time.Duration(paceMs.Load())*time.Millisecond)
		isIDR := (i == 0) || idrReq.Swap(false)
		sz := int(uint64(40*1024) * uint64(dynamicScaleBps.Load()) / 15_000_000)
		if sz < 2048 {
			sz = 2048
		}
		var flag byte
		if isIDR {
			sz = 280 * 1024
			flag = streamVideoFlagIDR
		}
		payload := make([]byte, 13+sz)
		payload[0] = flag
		binary.BigEndian.PutUint64(payload[1:9], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint32(payload[9:13], uint32(i+1))
		if err := writeFramedPacket(hostSideApp, streamMsgVideoFrame, payload); err != nil {
			break
		}
	}

	select {
	case <-doneRx:
	case <-time.After(3 * time.Second):
	}
	_ = hostSideApp.Close()
	_ = cliSideApp.Close()

	if len(lats) < totalFrames/2 {
		t.Fatalf("too few video frames delivered over 50ms WAN: %d", len(lats))
	}
	for i := 1; i < len(seqList); i++ {
		if seqList[i] <= seqList[i-1] {
			t.Fatalf("out-of-order frame sequence delivered to client: prev=%d cur=%d", seqList[i-1], seqList[i])
		}
	}
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	p50 := lats[len(lats)/2]
	if p50 > 120*time.Millisecond {
		t.Fatalf("50ms WAN p50 latency too high after congestion control: %v", p50)
	}
	t.Logf("delivered=%d/%d capAdjusts=%d finalCapBps=%d p50=%v p95=%v",
		len(lats), totalFrames, capAdjustCount.Load(), dynamicScaleBps.Load(), p50, lats[(len(lats)*95)/100])
}

func Test5GJitterDiagnostic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	idHost, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	idCli, _ := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	uHost, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	uCli, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	defer uHost.Close()
	defer uCli.Close()

	// Realistic China Mobile 5G hotspot: 45ms base RTT, up to 35ms extra jitter, 1% packet loss, 30 Mbps path.
	sim, simAddr, _ := startWanTestSimJitter(22*time.Millisecond, 35*time.Millisecond, 30.0, 1.0, uHost.LocalAddr().(*net.UDPAddr))
	defer sim.close()

	trHost := &quic.Transport{Conn: uHost}
	defer trHost.Close()
	trCli := &quic.Transport{Conn: uCli}
	defer trCli.Close()

	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	ln, _ := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	defer ln.Close()
	accepted := make(chan *quic.Conn, 1)
	go func() { c, _ := ln.Accept(ctx); accepted <- c }()

	cliConn, err := trCli.Dial(ctx, simAddr, clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer cliConn.CloseWithError(0, "done")
	hostConn := <-accepted

	hostSideApp, hostSideProxy := net.Pipe()
	cliSideProxy, cliSideApp := net.Pipe()
	ctrlCli, _ := cliConn.OpenStreamSync(ctx)
	_, _ = ctrlCli.Write([]byte{streamTypeStreamCtrl})
	ctrlHost, _ := hostConn.AcceptStream(ctx)
	var h [1]byte
	_, _ = ctrlHost.Read(h[:])

	go proxyStreamHost(hostConn, ctrlHost, hostSideProxy)
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliSideProxy)

	// User's exact config from 20:18 service.log: 2800x1752@60fps, 15000 kbps
	_ = writeFramedPacket(cliSideApp, streamMsgHello, []byte{0x0A, 0xF0, 0x06, 0xD8, 60, 15, 0x07})

	var rxMu sync.Mutex
	var lats []time.Duration
	var idrRx int
	go func() {
		for {
			mt, payload, rErr := readFramedPacket(cliSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgVideoFrame && len(payload) >= 13 {
				sentNs := int64(binary.BigEndian.Uint64(payload[1:9]))
				isIDR := (payload[0] & streamVideoFlagIDR) != 0
				rxMu.Lock()
				lats = append(lats, time.Since(time.Unix(0, sentNs)))
				if isIDR {
					idrRx++
				}
				rxMu.Unlock()
			}
		}
	}()

	var capBps atomic.Uint32
	capBps.Store(15_000_000)
	var paceMs5g atomic.Uint32
	var capAdjusts, idrReqs atomic.Int32
	var idrFlag atomic.Bool
	go func() {
		for {
			mt, pl, rErr := readFramedPacket(hostSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgRequestIDR {
				idrReqs.Add(1)
				idrFlag.Store(true)
			} else if mt == streamMsgSetBitrateCap && len(pl) >= 4 {
				capAdjusts.Add(1)
				capBps.Store(binary.BigEndian.Uint32(pl[:4]))
				if len(pl) >= 6 {
					paceMs5g.Store(uint32(binary.BigEndian.Uint16(pl[4:6])))
				}
			}
		}
	}()

	sentFrames := 0
	start := time.Now()
	for time.Since(start) < 2500*time.Millisecond {
		time.Sleep(time.Second/60 + time.Duration(paceMs5g.Load())*time.Millisecond)
		isIDR := sentFrames == 0 || idrFlag.Swap(false)
		sz := int(uint64(32*1024) * uint64(capBps.Load()) / 15_000_000)
		if isIDR {
			sz = 280 * 1024
		}
		payload := make([]byte, 13+sz)
		if isIDR {
			payload[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(payload[1:9], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint32(payload[9:13], uint32(sentFrames+1))
		if err := writeFramedPacket(hostSideApp, streamMsgVideoFrame, payload); err != nil {
			break
		}
		sentFrames++
	}
	time.Sleep(400 * time.Millisecond)
	_ = hostSideApp.Close()
	_ = cliSideApp.Close()

	rxMu.Lock()
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	p50, p95, maxL := time.Duration(0), time.Duration(0), time.Duration(0)
	if len(lats) > 0 {
		p50 = lats[len(lats)/2]
		p95 = lats[(len(lats)*95)/100]
		maxL = lats[len(lats)-1]
	}
	t.Logf("5G-diag sent=%d rx=%d idrReq=%d idrRx=%d capAdj=%d finalCap=%d p50=%v p95=%v max=%v",
		sentFrames, len(lats), idrReqs.Load(), idrRx, capAdjusts.Load(), capBps.Load(), p50, p95, maxL)
	rxMu.Unlock()
}

func TestMediaMuxUnregisterIfPreservesNewerRegistration(t *testing.T) {
	mux := newMediaMuxPacketConn(nil)

	const sid uint64 = 0x123456789abcdef0
	oldCh := mux.Register(sid)
	newCh := mux.Register(sid)
	mux.UnregisterIf(sid, oldCh)

	mux.mu.RLock()
	cur := mux.sessions[sid]
	mux.mu.RUnlock()
	if cur != newCh {
		t.Fatalf("UnregisterIf with stale channel deleted newer registration")
	}

	mux.UnregisterIf(sid, newCh)
	mux.mu.RLock()
	_, exists := mux.sessions[sid]
	mux.mu.RUnlock()
	if exists {
		t.Fatalf("UnregisterIf with active channel should remove registration")
	}
}

func TestPreDialP2PQualityFallbackAndDatagramCursor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "qual-tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	// Streamer mock emitting a video info, IDR, cursor position update, and checking Host behavior.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock streamer: %v", err)
	}
	defer ln.Close()

	go func() {
		c, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer c.Close()
		var cWriteMu sync.Mutex
		writeMockPkt := func(mt byte, pl []byte) error {
			cWriteMu.Lock()
			defer cWriteMu.Unlock()
			return writeFramedPacket(c, mt, pl)
		}

		_ = writeMockPkt(0x02, []byte{0x0A, 0xF0, 0x06, 0xD8, 0x0A, 0xF0, 0x06, 0xD8, 60, 1})
		// IDR frame
		idr := make([]byte, 13+1024)
		idr[0] = streamVideoFlagIDR
		binary.BigEndian.PutUint32(idr[9:13], 1)
		_ = writeMockPkt(streamMsgVideoFrame, idr)
		// Position-only cursor update (13 bytes, hasShape=0) -> shipped over P2P media/datagram lane
		curPos := make([]byte, 13)
		curPos[0] = 0x01
		binary.BigEndian.PutUint16(curPos[1:3], 777)
		binary.BigEndian.PutUint16(curPos[3:5], 555)
		_ = writeMockPkt(streamMsgCursorState, curPos)
		// Host -> Client UTF-8 Chinese + Emoji clipboard message over ctrlStream
		_ = writeMockPkt(streamMsgClipboardText, []byte("主机中文剪贴板测试🚀"))

		// Keep periodically emitting cursor state while connected so unreliable UDP cursor updates stay
		// resilient under CI CPU contention without masking pre-registration races.
		stopCursorTick := make(chan struct{})
		defer close(stopCursorTick)
		go func() {
			ticker := time.NewTicker(80 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopCursorTick:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					if writeMockPkt(streamMsgCursorState, curPos) != nil {
						return
					}
				}
			}
		}()

		for {
			mt, pl, rErr := readFramedPacket(c)
			if rErr != nil {
				return
			}
			// Echo marker check handled below via atomic var when Client -> Host arrives
			if mt == streamMsgClipboardText && string(pl) == "安卓中文回传🎉" {
				// Reply an ack marker via clipboard so client proves roundtrip through ctrlStream
				_ = writeMockPkt(streamMsgClipboardText, []byte("主机确认收到：安卓中文回传🎉"))
				_ = writeMockPkt(streamMsgCursorState, curPos)
			}
		}
	}()

	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "qual-room",
		Token:               "qual-tok",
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

	// Wait briefly for host registration with signaling server
	time.Sleep(150 * time.Millisecond)

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "qual-room",
		Token:              "qual-tok",
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PunchTimeout:       1500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer cli.Close()

	tcpConn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(cli.LocalStreamPort())), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local stream: %v", err)
	}
	defer tcpConn.Close()
	_ = writeFramedPacket(tcpConn, streamMsgHello, []byte{0x0A, 0xF0, 0x06, 0xD8, 60, 15, 0x07})
	_ = writeFramedPacket(tcpConn, streamMsgClipboardText, []byte("安卓中文回传🎉"))

	gotCur := false
	gotHostClip := false
	gotClipRoundtripAck := false
	deadline := time.Now().Add(6 * time.Second)
	_ = tcpConn.SetReadDeadline(deadline)
	for time.Now().Before(deadline) && (!gotCur || !gotHostClip || !gotClipRoundtripAck) {
		mt, pl, rErr := readFramedPacket(tcpConn)
		if rErr != nil {
			t.Fatalf("readFramedPacket failed: %v", rErr)
		}
		if mt == streamMsgCursorState && len(pl) == 13 {
			x := binary.BigEndian.Uint16(pl[1:3])
			y := binary.BigEndian.Uint16(pl[3:5])
			if x == 777 && y == 555 {
				gotCur = true
			}
		} else if mt == streamMsgClipboardText {
			switch string(pl) {
			case "主机中文剪贴板测试🚀":
				gotHostClip = true
			case "主机确认收到：安卓中文回传🎉":
				gotClipRoundtripAck = true
			}
		}
	}
	if !gotCur {
		t.Fatalf("did not receive cursor update over datagram/ctrl lane")
	}
	if !gotHostClip || !gotClipRoundtripAck {
		t.Fatalf("did not receive lossless UTF-8 Chinese clipboard packets (host=%v ack=%v)", gotHostClip, gotClipRoundtripAck)
	}

	// Option B: queue-inflated effLoss (35%) with low physical rawLoss (2%) must NOT trigger SuggestRelay.
	baseT := time.Now()
	cli.mu.Lock()
	cli.startedAt = baseT.Add(-30 * time.Second)
	cli.mu.Unlock()
	for i := 0; i < 20; i++ {
		cli.recordHostMediaMetricsAt(baseT.Add(time.Duration(i)*500*time.Millisecond), 2.0, 35.0, 8, 90.0, 1500)
	}
	if stNoSwitch := cli.Status(); stNoSwitch.SuggestRelay {
		t.Fatalf("expected SuggestRelay=false when rawLoss=2%% even if effLoss=35%%, got %+v", stNoSwitch)
	}

	// Verify sustained extreme physical rawLoss (>=25% for >=8s) sets SuggestRelay when relay RTT is acceptable,
	// and SetAutoSwitchRelay(false) clears/suppresses it cleanly.
	for i := 0; i < 18; i++ {
		cli.recordHostMediaMetricsAt(baseT.Add(time.Duration(i)*500*time.Millisecond), 28.0, 30.0, 6, 90.0, 2000)
	}
	st := cli.Status()
	if !st.SuggestRelay || st.HostLossPercent < 25.0 || st.LossPercent < 25.0 {
		t.Fatalf("expected SuggestRelay=true after sustained >=25%% raw loss, got %+v", st)
	}
	cli.SetAutoSwitchRelay(false)
	if stDisabled := cli.Status(); stDisabled.SuggestRelay || stDisabled.SuggestSwitch {
		t.Fatalf("expected SetAutoSwitchRelay(false) to clear relay suggestion, got %+v", stDisabled)
	}
	if !isRelayRttAcceptableForSwitch(90.0, 0.0) {
		t.Fatalf("expected reachable 0ms sub-tick relay probe RTT to be acceptable for relay fallback")
	}
	if isRelayRttAcceptableForSwitch(90.0, -1.0) || isRelayRttAcceptableForSwitch(90.0, 200.0) {
		t.Fatalf("expected negative or slow relay RTT to stay rejected")
	}
}

func TestProxyStreamHostRecoversWhenIDRAborts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	idHost, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	if err != nil {
		t.Fatal(err)
	}
	idCli, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	if err != nil {
		t.Fatal(err)
	}
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	defer uCli.Close()

	// Narrow 2 Mbps WAN bottleneck so a huge initial IDR bursts and triggers a QUIC writeTimeout abort on IDR.
	sim, simAddr, err := startWanTestSim(25*time.Millisecond, 2.0, 0.0, uHost.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sim.close()

	trHost := &quic.Transport{Conn: uHost}
	defer trHost.Close()
	trCli := &quic.Transport{Conn: uCli}
	defer trCli.Close()

	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	ln, err := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan *quic.Conn, 1)
	go func() {
		c, aErr := ln.Accept(ctx)
		if aErr == nil {
			accepted <- c
		}
	}()

	cliConn, err := trCli.Dial(ctx, simAddr, clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer cliConn.CloseWithError(0, "done")
	hostConn := <-accepted

	hostSideApp, hostSideProxy := net.Pipe()
	cliSideProxy, cliSideApp := net.Pipe()
	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrlCli.Write([]byte{streamTypeStreamCtrl})
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var h [1]byte
	_, _ = ctrlHost.Read(h[:])

	go proxyStreamHostWithOpts(hostConn, ctrlHost, hostSideProxy, true, nil)
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliSideProxy)

	if err := writeFramedPacket(cliSideApp, streamMsgHello, []byte{0x0A, 0xF0, 0x06, 0xD8, 30, 15, 0x07}); err != nil {
		t.Fatal(err)
	}

	var idrReqCount atomic.Int32
	var idrFlag atomic.Bool
	go func() {
		for {
			mt, _, rErr := readFramedPacket(hostSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgRequestIDR {
				idrReqCount.Add(1)
				idrFlag.Store(true)
			}
		}
	}()

	rxPostRecovery := make(chan uint32, 32)
	go func() {
		for {
			mt, pl, rErr := readFramedPacket(cliSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgVideoFrame && len(pl) >= 13 {
				seq := binary.BigEndian.Uint32(pl[9:13])
				if seq >= 3 {
					select {
					case rxPostRecovery <- seq:
					default:
					}
				}
			}
		}
	}()

	sendFrame := func(seq uint32, isIDR bool, size int) {
		pl := make([]byte, 13+size)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		_ = writeFramedPacket(hostSideApp, streamMsgVideoFrame, pl)
	}

	// Send an oversized IDR (~1.5 MB on 2 Mbps link -> guaranteed >2.2s write timeout abort on isIDR=true).
	sendFrame(1, true, 1500*1024)
	// Emit continuous P-frames afterward without an automatic encoder IDR; recovery relies on host REQUEST_IDR.
	recovered := false
	for seq := uint32(2); seq <= 40; seq++ {
		time.Sleep(80 * time.Millisecond)
		if idrFlag.Swap(false) {
			sendFrame(seq, true, 8*1024)
		} else {
			sendFrame(seq, false, 4*1024)
		}
		select {
		case <-rxPostRecovery:
			recovered = true
		default:
		}
		if recovered {
			break
		}
	}

	_ = hostSideApp.Close()
	_ = cliSideApp.Close()

	if idrReqCount.Load() == 0 {
		t.Fatalf("expected host proxy to send streamMsgRequestIDR after IDR write abort")
	}
	if !recovered {
		t.Fatalf("expected video stream to recover after aborted IDR instead of staying stuck in awaitingIDR")
	}
}

func setupLoopbackQUICPair(t *testing.T, ctx context.Context) (*quic.Conn, *quic.Conn, func()) {
	t.Helper()
	dir := t.TempDir()
	hostID, err := LoadOrCreateIdentity(filepath.Join(dir, "host.json"), "host")
	if err != nil {
		t.Fatal(err)
	}
	cliID, err := LoadOrCreateIdentity(filepath.Join(dir, "cli.json"), "cli")
	if err != nil {
		t.Fatal(err)
	}
	hostUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	cliUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		_ = hostUDP.Close()
		t.Fatal(err)
	}
	hostTr := &quic.Transport{Conn: hostUDP}
	cliTr := &quic.Transport{Conn: cliUDP}
	trusted := NewTrustedClientStore("", []string{cliID.Fingerprint})
	ln, err := hostTr.Listen(serverMutualTLSConfig(hostID, trusted, true), defaultQUICConfig())
	if err != nil {
		_ = cliTr.Close()
		_ = hostTr.Close()
		_ = cliUDP.Close()
		_ = hostUDP.Close()
		t.Fatal(err)
	}

	accepted := make(chan *quic.Conn, 1)
	go func() {
		if c, aErr := ln.Accept(ctx); aErr == nil {
			accepted <- c
		}
	}()

	cliConn, err := cliTr.Dial(ctx, hostUDP.LocalAddr(), clientMutualTLSConfig(cliID, hostID.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		_ = ln.Close()
		_ = cliTr.Close()
		_ = hostTr.Close()
		_ = cliUDP.Close()
		_ = hostUDP.Close()
		t.Fatal(err)
	}
	hostConn := <-accepted
	return hostConn, cliConn, func() {
		_ = cliConn.CloseWithError(0, "done")
		_ = hostConn.CloseWithError(0, "done")
		_ = ln.Close()
		_ = cliTr.Close()
		_ = hostTr.Close()
		_ = cliUDP.Close()
		_ = hostUDP.Close()
	}
}

func TestProxyHostDefersMetricsBeforeFirstStreamerPacketAndDetectsStall(t *testing.T) {
	prevTimeout := streamerStartupWatchdogTimeout
	streamerStartupWatchdogTimeout = 4 * time.Second
	defer func() { streamerStartupWatchdogTimeout = prevTimeout }()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	hostConn, cliConn, cleanup := setupLoopbackQUICPair(t, ctx)
	defer cleanup()

	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrlCli.Write([]byte{streamTypeStreamCtrl})
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var h [1]byte
	_, _ = ctrlHost.Read(h[:])

	hostSideApp, hostSideProxy := net.Pipe()
	cliSideProxy, cliSideApp := net.Pipe()
	defer hostSideApp.Close()
	defer cliSideApp.Close()

	var stallCalled atomic.Bool
	go proxyStreamHostInternal(hostConn, ctrlHost, hostSideProxy, false, nil, nil, nil, 0, nil, func() {
		stallCalled.Store(true)
	})
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliSideProxy)

	// Send HELLO and keep streamerConn silent for 1.3s (>2 telemetry intervals):
	// client must NOT receive TunnelMetrics until streamer responds.
	if err := writeFramedPacket(cliSideApp, streamMsgHello, []byte{0x07, 0x80, 0x04, 0x38, 60, 10, 0x07}); err != nil {
		t.Fatal(err)
	}
	mt, _, err := readFramedPacket(hostSideApp)
	if err != nil || mt != streamMsgHello {
		t.Fatalf("expected MSG_HELLO on streamer side, got mt=%v err=%v", mt, err)
	}

	gotEarlyMetric := make(chan byte, 4)
	go func() {
		for {
			mType, _, rErr := readFramedPacket(cliSideApp)
			if rErr != nil {
				return
			}
			gotEarlyMetric <- mType
		}
	}()

	select {
	case unexpected := <-gotEarlyMetric:
		t.Fatalf("expected no packets before streamer emits VIDEO_INFO, got msgType=0x%02x", unexpected)
	case <-time.After(1200 * time.Millisecond):
	}
	if stallCalled.Load() {
		t.Fatalf("did not expect startup stall before watchdog timeout")
	}

	// Simulate slow streamer startup by blocking without sending any packet on a fresh pair.
	streamerStartupWatchdogTimeout = 250 * time.Millisecond
	stallHostApp, stallHostProxy := net.Pipe()
	stallCliProxy, stallCliApp := net.Pipe()
	defer stallHostApp.Close()
	defer stallCliApp.Close()

	ctrlCli2, _ := cliConn.OpenStreamSync(ctx)
	_, _ = ctrlCli2.Write([]byte{streamTypeStreamCtrl})
	ctrlHost2, _ := hostConn.AcceptStream(ctx)
	_, _ = ctrlHost2.Read(h[:])

	stallDone := make(chan struct{})
	var stallFired atomic.Bool
	go func() {
		defer close(stallDone)
		proxyStreamHostInternal(hostConn, ctrlHost2, stallHostProxy, false, nil, nil, nil, 0, nil, func() {
			stallFired.Store(true)
		})
	}()
	go proxyStreamClient(ctx, cliConn, ctrlCli2, stallCliProxy)

	select {
	case <-stallDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected wedged streamer proxy to close cleanly after startup stall watchdog")
	}
	if !stallFired.Load() {
		t.Fatalf("expected onStartupStall callback to fire when streamer sends no initial packet")
	}
}

func TestProxyStreamRebindsStreamerWithoutDroppingClientOnSessionSwitch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	hostConn, cliConn, cleanup := setupLoopbackQUICPair(t, ctx)

	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	if _, err := ctrlCli.Write([]byte{streamTypeStreamCtrl}); err != nil {
		cleanup()
		t.Fatal(err)
	}
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	var stType [1]byte
	if _, err := io.ReadFull(ctrlHost, stType[:]); err != nil {
		cleanup()
		t.Fatal(err)
	}

	s1App, s1Proxy := net.Pipe()
	s2App, s2Proxy := net.Pipe()
	cliProxy, cliApp := net.Pipe()
	defer func() {
		// Close QUIC connections before closing s2App so teardown does not trigger a spare rebind.
		cleanup()
		_ = s2App.Close()
		_ = cliApp.Close()
	}()

	var rebindCalls atomic.Int32
	go proxyStreamHostWithRebind(
		hostConn,
		ctrlHost,
		s1Proxy,
		false,
		nil,
		nil,
		nil,
		0,
		nil,
		nil,
		func(_ context.Context) (net.Conn, error) {
			if rebindCalls.Add(1) == 1 {
				return s2Proxy, nil
			}
			return nil, fmt.Errorf("unexpected extra rebind")
		},
	)
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliProxy)

	helloPayload := []byte{0x07, 0x80, 0x04, 0x38, 60, 12, 0x07}
	if err := writeFramedPacket(cliApp, streamMsgHello, helloPayload); err != nil {
		t.Fatal(err)
	}
	mt, pl, err := readFramedPacket(s1App)
	if err != nil || mt != streamMsgHello || string(pl) != string(helloPayload) {
		t.Fatalf("s1 expected MSG_HELLO, got mt=%v err=%v", mt, err)
	}

	// s1 sends VIDEO_INFO and frame seq=1..2
	if err := writeFramedPacket(s1App, 0x03, []byte{0x07, 0x80, 0x04, 0x38, 0x07, 0x80, 0x04, 0x38, 60, 1}); err != nil {
		t.Fatal(err)
	}
	for seq := uint32(1); seq <= 2; seq++ {
		f := make([]byte, 13+256)
		if seq == 1 {
			f[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint32(f[9:13], seq)
		if err := writeFramedPacket(s1App, streamMsgVideoFrame, f); err != nil {
			t.Fatal(err)
		}
	}

	// Drain s1 frames on cliApp before closing s1 so s1 GOP isn't dropped as stale against s2's newer IDR.
	var recvSeqs []uint32
	videoInfos := 0
	_ = cliApp.SetReadDeadline(time.Now().Add(4 * time.Second))
	for len(recvSeqs) < 2 {
		cm, cpl, rErr := readFramedPacket(cliApp)
		if rErr != nil {
			t.Fatalf("client read failed before session switch: %v (seqs=%v infos=%d)", rErr, recvSeqs, videoInfos)
		}
		if cm == 0x03 {
			videoInfos++
		} else if cm == streamMsgVideoFrame && len(cpl) >= 13 {
			recvSeqs = append(recvSeqs, binary.BigEndian.Uint32(cpl[9:13]))
		}
	}

	// Simulate Windows session switch (Winlogon -> Unlocked desktop): s1 closes, s2 takes over.
	_ = s1App.Close()

	// s2 must automatically receive replayed MSG_HELLO without client reconnecting!
	_ = s2App.SetReadDeadline(time.Now().Add(3 * time.Second))
	mt2, pl2, err := readFramedPacket(s2App)
	if err != nil || mt2 != streamMsgHello || string(pl2) != string(helloPayload) {
		t.Fatalf("s2 expected replayed MSG_HELLO, got mt=%v err=%v", mt2, err)
	}
	if err := writeFramedPacket(s2App, 0x03, []byte{0x08, 0x34, 0x05, 0x22, 0x08, 0x34, 0x05, 0x22, 60, 1}); err != nil {
		t.Fatal(err)
	}
	// s2 restarts its local encoder frameSeq from 1; host proxy must rewrite it to seq=3!
	f2 := make([]byte, 13+256)
	f2[0] = streamVideoFlagIDR
	binary.BigEndian.PutUint32(f2[9:13], 1)
	if err := writeFramedPacket(s2App, streamMsgVideoFrame, f2); err != nil {
		t.Fatal(err)
	}

	// Client must receive migrated VIDEO_INFO + seq 3 seamlessly on the same connection.
	_ = cliApp.SetReadDeadline(time.Now().Add(4 * time.Second))
	for len(recvSeqs) < 3 || videoInfos < 2 {
		cm, cpl, rErr := readFramedPacket(cliApp)
		if rErr != nil {
			t.Fatalf("client read failed before receiving migrated frame: %v (seqs=%v infos=%d)", rErr, recvSeqs, videoInfos)
		}
		if cm == 0x03 {
			videoInfos++
		} else if cm == streamMsgVideoFrame && len(cpl) >= 13 {
			recvSeqs = append(recvSeqs, binary.BigEndian.Uint32(cpl[9:13]))
		}
	}
	if videoInfos < 2 || recvSeqs[0] != 1 || recvSeqs[1] != 2 || recvSeqs[2] != 3 {
		t.Fatalf("unexpected migrated stream sequence: infos=%d seqs=%v", videoInfos, recvSeqs)
	}
}

// Microphone packets share the existing reliable control stream in both directions.
func TestProxyStreamMicrophone(t *testing.T) {
	for _, relay := range []bool{false, true} {
		t.Run(fmt.Sprintf("relay=%t", relay), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			host, client, cleanup := setupLoopbackQUICPair(t, ctx)
			defer cleanup()
			cli, err := client.OpenStreamSync(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cli.Write([]byte{streamTypeStreamCtrl}); err != nil {
				t.Fatal(err)
			}
			ctrl, err := host.AcceptStream(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(ctrl, make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			viewer, local := net.Pipe()
			streamer, remote := net.Pipe()
			defer viewer.Close()
			defer streamer.Close()
			deadline, _ := ctx.Deadline()
			viewer.SetDeadline(deadline)
			streamer.SetDeadline(deadline)
			go proxyStreamHostWithOpts(host, ctrl, remote, relay, nil)
			go proxyStreamClient(ctx, client, cli, local)

			check := func(src, dst net.Conn, typ byte, payload []byte) {
				t.Helper()
				if err := writeFramedPacket(src, typ, payload); err != nil {
					t.Fatal(err)
				}
				for {
					mt, got, err := readFramedPacket(dst)
					if err != nil {
						t.Fatal(err)
					}
					if mt == streamMsgTunnelMetrics {
						continue
					}
					if mt != typ || string(got) != string(payload) {
						t.Fatalf("expected type %x (%d bytes), got %x (%d bytes)", typ, len(payload), mt, len(got))
					}
					return
				}
			}
			check(viewer, streamer, 0x23, []byte{0, 0, 0, 1, 1})
			check(streamer, viewer, 0x24, []byte{0, 0, 0, 1, 1})
			frame := make([]byte, 4+640)
			frame[3] = 1
			for i := 0; i < 100; i++ {
				for j := 4; j < len(frame); j++ {
					frame[j] = byte(i + j)
				}
				check(viewer, streamer, 0x25, frame)
				if i%25 == 0 {
					check(viewer, streamer, streamMsgInputKey, []byte{0, 30, 0})
					check(streamer, viewer, streamMsgClipboardText, []byte("剪贴板"))
				}
			}
			check(viewer, streamer, 0x23, []byte{0, 0, 0, 1, 0})
		})
	}
}

func TestProxyStreamReplaysSetVideoEncoderOnStreamerSwitch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	hostConn, cliConn, cleanup := setupLoopbackQUICPair(t, ctx)
	defer cleanup()

	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrlCli.Write([]byte{streamTypeStreamCtrl}); err != nil {
		t.Fatal(err)
	}
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var firstByte [1]byte
	if _, err := io.ReadFull(ctrlHost, firstByte[:]); err != nil {
		t.Fatal(err)
	}

	s1App, s1Proxy := net.Pipe()
	s2App, s2Proxy := net.Pipe()
	cliProxy, cliApp := net.Pipe()
	defer func() {
		cleanup()
		_ = s2App.Close()
		_ = cliApp.Close()
	}()

	var rebindCalls atomic.Int32
	go proxyStreamHostWithRebind(
		hostConn,
		ctrlHost,
		s1Proxy,
		false,
		nil,
		nil,
		nil,
		0,
		nil,
		nil,
		func(_ context.Context) (net.Conn, error) {
			if rebindCalls.Add(1) == 1 {
				return s2Proxy, nil
			}
			return nil, fmt.Errorf("unexpected extra rebind")
		},
	)
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliProxy)

	helloPayload := []byte{0x07, 0x80, 0x04, 0x38, 60, 12, 0x07}
	encPayload := []byte(`{"encoder":"cpu"}`)
	if err := writeFramedPacket(cliApp, streamMsgHello, helloPayload); err != nil {
		t.Fatal(err)
	}
	if mt, _, rErr := readFramedPacket(s1App); rErr != nil || mt != streamMsgHello {
		t.Fatalf("s1 expected MSG_HELLO, got mt=%v err=%v", mt, rErr)
	}
	if err := writeFramedPacket(cliApp, streamMsgSetVideoEncoder, encPayload); err != nil {
		t.Fatal(err)
	}
	if mt, pl, rErr := readFramedPacket(s1App); rErr != nil || mt != streamMsgSetVideoEncoder || string(pl) != string(encPayload) {
		t.Fatalf("s1 expected MSG_SET_VIDEO_ENCODER, got mt=%v pl=%q err=%v", mt, string(pl), rErr)
	}
	if err := writeFramedPacket(s1App, streamMsgEncoderList, []byte(`{"preferredEncoder":"cpu","activeEncoder":"cpu"}`)); err != nil {
		t.Fatal(err)
	}
	f1 := make([]byte, 13+128)
	f1[0] = streamVideoFlagIDR
	binary.BigEndian.PutUint32(f1[9:13], 1)
	if err := writeFramedPacket(s1App, streamMsgVideoFrame, f1); err != nil {
		t.Fatal(err)
	}
	_ = cliApp.SetReadDeadline(time.Now().Add(3 * time.Second))
	seenEncoderList := false
	seenFrame := false
	for !seenEncoderList || !seenFrame {
		mt, pl, rErr := readFramedPacket(cliApp)
		if rErr != nil {
			t.Fatalf("client read failed before switch: %v", rErr)
		}
		if mt == streamMsgEncoderList && len(pl) > 0 {
			seenEncoderList = true
		} else if mt == streamMsgVideoFrame {
			seenFrame = true
		}
	}

	_ = s1App.Close()

	_ = s2App.SetReadDeadline(time.Now().Add(3 * time.Second))
	if mt, _, rErr := readFramedPacket(s2App); rErr != nil || mt != streamMsgHello {
		t.Fatalf("s2 expected replayed MSG_HELLO, got mt=%v err=%v", mt, rErr)
	}
	if mt, pl, rErr := readFramedPacket(s2App); rErr != nil || mt != streamMsgSetVideoEncoder || string(pl) != string(encPayload) {
		t.Fatalf("s2 expected replayed MSG_SET_VIDEO_ENCODER, got mt=%v pl=%q err=%v", mt, string(pl), rErr)
	}
}

func TestProxyStreamHostUpdatingSignalPropagatesToClientTCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	hostConn, cliConn, cleanup := setupLoopbackQUICPair(t, ctx)
	defer cleanup()

	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrlCli.Write([]byte{streamTypeStreamCtrl}); err != nil {
		t.Fatal(err)
	}
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var stType [1]byte
	if _, err := io.ReadFull(ctrlHost, stType[:]); err != nil {
		t.Fatal(err)
	}

	hostApp, hostProxy := net.Pipe()
	cliApp, cliProxy := net.Pipe()
	defer hostApp.Close()
	defer cliApp.Close()

	notifyCh := make(chan func(), 1)
	clientNotified := make(chan struct{}, 1)

	go proxyStreamHostWithCallbacks(
		hostConn, ctrlHost, hostProxy, false, nil, nil, nil, 0, nil, nil, nil,
		func(fn func()) {
			select {
			case notifyCh <- fn:
			default:
			}
		},
	)
	go proxyStreamClientWithCallbacks(
		ctx, cliConn, ctrlCli, cliProxy, nil, nil, nil, nil, nil,
		func() {
			select {
			case clientNotified <- struct{}{}:
			default:
			}
		},
	)

	var notifyFn func()
	select {
	case notifyFn = <-notifyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for registerNotifyUpdating callback")
	}

	notifyFn()

	_ = cliApp.SetReadDeadline(time.Now().Add(3 * time.Second))
	mt, _, err := readFramedPacket(cliApp)
	if err != nil {
		t.Fatalf("readFramedPacket(cliApp): %v", err)
	}
	if mt != streamMsgHostUpdating {
		t.Fatalf("expected streamMsgHostUpdating (0x%02X), got 0x%02X", streamMsgHostUpdating, mt)
	}
	select {
	case <-clientNotified:
	case <-time.After(2 * time.Second):
		t.Fatal("expected client onHostUpdating callback to fire")
	}
}

func TestProxyStreamEncoderSeqResetSameConnectionStaysMonotonic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	hostConn, cliConn, cleanup := setupLoopbackQUICPair(t, ctx)
	defer cleanup()

	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrlCli.Write([]byte{streamTypeStreamCtrl}); err != nil {
		t.Fatal(err)
	}
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var stType [1]byte
	if _, err := io.ReadFull(ctrlHost, stType[:]); err != nil {
		t.Fatal(err)
	}

	hostApp, hostProxy := net.Pipe()
	cliApp, cliProxy := net.Pipe()
	defer hostApp.Close()
	defer cliApp.Close()

	go proxyStreamHost(hostConn, ctrlHost, hostProxy)
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliProxy)

	// Send initial VIDEO_INFO + frame seq=1, seq=2.
	if err := writeFramedPacket(hostApp, 0x02, []byte{7, 128, 4, 56, 7, 128, 4, 56, 60, 1}); err != nil {
		t.Fatal(err)
	}
	for s := uint32(1); s <= 2; s++ {
		fr := make([]byte, 13+128)
		if s == 1 {
			fr[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint32(fr[9:13], s)
		if err := writeFramedPacket(hostApp, streamMsgVideoFrame, fr); err != nil {
			t.Fatal(err)
		}
	}

	_ = cliApp.SetReadDeadline(time.Now().Add(4 * time.Second))
	var gotSeqs []uint32
	for len(gotSeqs) < 2 {
		mt, pl, rErr := readFramedPacket(cliApp)
		if rErr != nil {
			t.Fatalf("readFramedPacket(cliApp) before reset failed after %v: %v", gotSeqs, rErr)
		}
		if mt == streamMsgVideoFrame && len(pl) >= 13 {
			gotSeqs = append(gotSeqs, binary.BigEndian.Uint32(pl[9:13]))
		}
	}

	// Simulate mid-session VideoEncoder recreate (e.g. toggling virtual display) resetting rawSeq back to 1.
	if err := writeFramedPacket(hostApp, 0x02, []byte{10, 0, 5, 160, 10, 0, 5, 160, 60, 1}); err != nil {
		t.Fatal(err)
	}
	for s := uint32(1); s <= 2; s++ {
		fr := make([]byte, 13+128)
		if s == 1 {
			fr[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint32(fr[9:13], s)
		if err := writeFramedPacket(hostApp, streamMsgVideoFrame, fr); err != nil {
			t.Fatal(err)
		}
	}

	_ = cliApp.SetReadDeadline(time.Now().Add(4 * time.Second))
	for len(gotSeqs) < 4 {
		mt, pl, rErr := readFramedPacket(cliApp)
		if rErr != nil {
			t.Fatalf("readFramedPacket(cliApp) failed after %v: %v", gotSeqs, rErr)
		}
		if mt == streamMsgVideoFrame && len(pl) >= 13 {
			gotSeqs = append(gotSeqs, binary.BigEndian.Uint32(pl[9:13]))
		}
	}
	want := []uint32{1, 2, 3, 4}
	for i := range want {
		if gotSeqs[i] != want[i] {
			t.Fatalf("expected monotonic frame sequence %v, got %v", want, gotSeqs)
		}
	}
}

func TestStreamProxyStopsRebindWhenStreamerAbortsBeforeVideoFrame(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	hostConn, cliConn, cleanup := setupLoopbackQUICPair(t, ctx)
	defer cleanup()

	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrlCli.Write([]byte{streamTypeStreamCtrl}); err != nil {
		t.Fatal(err)
	}
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var stType [1]byte
	if _, err := io.ReadFull(ctrlHost, stType[:]); err != nil {
		t.Fatal(err)
	}

	hostApp, hostProxy := net.Pipe()
	var rebindCalls atomic.Int32
	doneProxy := make(chan struct{})
	go func() {
		defer close(doneProxy)
		proxyStreamHostWithCallbacks(
			hostConn,
			ctrlHost,
			hostProxy,
			false,
			nil,
			nil,
			nil,
			0,
			nil,
			nil,
			func(context.Context) (net.Conn, error) {
				rebindCalls.Add(1)
				a, b := net.Pipe()
				_ = a.Close()
				return b, nil
			},
			nil,
		)
	}()

	// Simulate streamer emitting VIDEO_INFO and immediately closing before any video frame (e.g. macOS TCC denied).
	if err := writeFramedPacket(hostApp, 0x02, []byte{5, 160, 3, 132, 5, 160, 3, 132, 60, 1}); err != nil {
		t.Fatal(err)
	}
	_ = hostApp.Close()

	select {
	case <-doneProxy:
	case <-time.After(2 * time.Second):
		t.Fatalf("proxyStreamHostWithCallbacks did not exit cleanly after capture startup failure")
	}
	if got := rebindCalls.Load(); got != 0 {
		t.Fatalf("expected 0 rebindStreamer retries after VIDEO_INFO+EOF with 0 video frames, got %d", got)
	}
}

func TestComputeStreamWriteTimeoutBackoff(t *testing.T) {
	if got := computeStreamWriteTimeout(false, false, 0, 50*time.Millisecond); got != 400*time.Millisecond {
		t.Fatalf("non-relay P-frame timeout = %v, want 400ms", got)
	}
	if got := computeStreamWriteTimeoutWithCwnd(false, false, 0, 50*time.Millisecond, 64<<10); got != 400*time.Millisecond {
		t.Fatalf("non-relay normal cwnd P-frame timeout = %v, want 400ms", got)
	}
	if got := computeStreamWriteTimeoutWithCwnd(false, false, 0, 60*time.Millisecond, 8<<10); got != 650*time.Millisecond {
		t.Fatalf("low-cwnd P-frame timeout = %v, want 650ms", got)
	}
	if got := computeStreamWriteTimeout(false, true, 0, 60*time.Millisecond); got != 650*time.Millisecond {
		t.Fatalf("relay P-frame (60ms RTT) timeout = %v, want 650ms", got)
	}
	if got := computeStreamWriteTimeout(false, true, 0, 100*time.Millisecond); got != 800*time.Millisecond {
		t.Fatalf("relay P-frame (100ms RTT) timeout = %v, want 800ms", got)
	}
	if got := computeStreamWriteTimeout(false, true, 0, 350*time.Millisecond); got != 1400*time.Millisecond {
		t.Fatalf("relay P-frame high-RTT cap = %v, want 1400ms", got)
	}

	if got := computeStreamWriteTimeout(true, true, 0, 65*time.Millisecond); got != 2200*time.Millisecond {
		t.Fatalf("IDR streak=0 timeout = %v, want 2200ms", got)
	}
	if got := computeStreamWriteTimeout(true, true, 1, 65*time.Millisecond); got != 4500*time.Millisecond {
		t.Fatalf("IDR streak=1 timeout = %v, want 4500ms", got)
	}
	if got := computeStreamWriteTimeout(true, true, 2, 65*time.Millisecond); got != 7000*time.Millisecond {
		t.Fatalf("IDR streak=2 timeout = %v, want 7000ms", got)
	}
	if got := computeStreamWriteTimeout(true, true, 3, 65*time.Millisecond); got != 10000*time.Millisecond {
		t.Fatalf("IDR streak=3 timeout = %v, want 10000ms", got)
	}
	if got := computeStreamWriteTimeout(true, true, 1, 250*time.Millisecond); got != 5000*time.Millisecond {
		t.Fatalf("IDR streak=1 high-RTT timeout = %v, want 5000ms", got)
	}
}

func TestUpdateStreamLossEWMA(t *testing.T) {
	// Normal window >= 6 packets keeps standard 55/45 EWMA blend.
	got := updateStreamLossEWMA(0, 20, 2)
	if got < 4.4 || got > 4.6 {
		t.Fatalf("updateStreamLossEWMA(0, 20, 2) = %.3f, want ~4.5", got)
	}

	// Small congested window (< 6 sent) with real packet loss must raise loss estimate, not decay by 0.85x.
	lowWindow := updateStreamLossEWMA(2.0, 3, 2)
	if lowWindow <= 2.0 {
		t.Fatalf("expected small congested window with losses to increase ewmaLossPct above 2.0, got %.3f", lowWindow)
	}

	// Pure loss delta during a send stall (dSent == 0, dLost > 0) must still raise loss estimate.
	stallLoss := updateStreamLossEWMA(0.0, 0, 2)
	if stallLoss <= 0.0 {
		t.Fatalf("expected zero-sent/non-zero-lost interval to reflect loss > 0, got %.3f", stallLoss)
	}

	// Zero-sent/zero-lost interval must only decay mildly so real loss isn't wiped across brief pauses.
	afterIdle := updateStreamLossEWMA(10.0, 0, 0)
	if afterIdle < 9.5 || afterIdle >= 10.0 {
		t.Fatalf("expected mild stall decay in [9.5, 10.0), got %.3f", afterIdle)
	}
}

func TestProxyStreamHostBreaksConsecutiveIDRAbortLoopOnConstrainedWAN(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	idHost, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	if err != nil {
		t.Fatal(err)
	}
	idCli, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	if err != nil {
		t.Fatal(err)
	}
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	defer uCli.Close()

	// Constrained relay-like link (80ms RTT, 1.1 Mbps) where an initial oversized IDR aborts at ~2.2s
	// and the recovery IDR takes >2.2s (~2.5-3.2s) to clear flow control — backoff must let it complete.
	sim, simAddr, err := startWanTestSim(40*time.Millisecond, 1.1, 0.0, uHost.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sim.close()

	trHost := &quic.Transport{Conn: uHost}
	defer trHost.Close()
	trCli := &quic.Transport{Conn: uCli}
	defer trCli.Close()

	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	hostCfg := defaultQUICConfig()
	ln, err := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), hostCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan *quic.Conn, 1)
	go func() {
		c, aErr := ln.Accept(ctx)
		if aErr == nil {
			accepted <- c
		}
	}()

	cliCfg := defaultQUICConfig()
	cliCfg.InitialStreamReceiveWindow = 128 << 10
	cliCfg.MaxStreamReceiveWindow = 128 << 10
	cliConn, err := trCli.Dial(ctx, simAddr, clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), cliCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer cliConn.CloseWithError(0, "done")
	hostConn := <-accepted

	hostSideApp, hostSideProxy := net.Pipe()
	cliSideProxy, cliSideApp := net.Pipe()
	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrlCli.Write([]byte{streamTypeStreamCtrl})
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var h [1]byte
	_, _ = ctrlHost.Read(h[:])

	go proxyStreamHostWithOpts(hostConn, ctrlHost, hostSideProxy, true, nil)
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliSideProxy)

	if err := writeFramedPacket(cliSideApp, streamMsgHello, []byte{0x0A, 0xF0, 0x06, 0xD8, 30, 15, 0x07}); err != nil {
		t.Fatal(err)
	}

	var idrReqCount atomic.Int32
	idrReqCh := make(chan struct{}, 16)
	go func() {
		for {
			mt, _, rErr := readFramedPacket(hostSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgRequestIDR {
				idrReqCount.Add(1)
				select {
				case idrReqCh <- struct{}{}:
				default:
				}
			}
		}
	}()

	rxPostRecovery := make(chan uint32, 32)
	go func() {
		for {
			mt, pl, rErr := readFramedPacket(cliSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgVideoFrame && len(pl) >= 13 {
				seq := binary.BigEndian.Uint32(pl[9:13])
				if seq >= 2 {
					select {
					case rxPostRecovery <- seq:
					default:
					}
				}
			}
		}
	}()

	sendFrame := func(seq uint32, isIDR bool, size int) {
		pl := make([]byte, 13+size)
		if isIDR {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		_ = writeFramedPacket(hostSideApp, streamMsgVideoFrame, pl)
	}

	// IDR #1 (600 KB) exceeds 2.2s on 1.1 Mbps with 128 KB stream window -> aborts at ~2.2s.
	sendFrame(1, true, 600*1024)

	select {
	case <-idrReqCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for first IDR abort to emit streamMsgRequestIDR")
	}

	// IDR #2 (360 KB) takes ~2.5s-3.1s on 1.1 Mbps with 128 KB flow-control window:
	// fixed 2.2s timeout would loop forever; backed-off 4.5s timeout lets it succeed.
	sendFrame(2, true, 360*1024)

	recovered := false
	for seq := uint32(3); seq <= 30; seq++ {
		time.Sleep(150 * time.Millisecond)
		sendFrame(seq, false, 4*1024)
		select {
		case <-rxPostRecovery:
			recovered = true
		default:
		}
		if recovered {
			break
		}
	}

	_ = hostSideApp.Close()
	_ = cliSideApp.Close()

	if idrReqCount.Load() == 0 {
		t.Fatalf("expected initial oversized IDR to trigger streamMsgRequestIDR")
	}
	if !recovered {
		t.Fatalf("expected backed-off IDR writeTimeout to complete 360KB recovery IDR on 1.1 Mbps relay link")
	}
}

func TestProxyStreamHostRelayFloorAdaptsBelowTwoMbps(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	idHost, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "h.json"), "h")
	if err != nil {
		t.Fatal(err)
	}
	idCli, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "c.json"), "c")
	if err != nil {
		t.Fatal(err)
	}
	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer uHost.Close()
	defer uCli.Close()

	// Narrow 0.85 Mbps relayed bottleneck with 60ms RTT and 3% random packet loss so QUIC NewReno
	// reduces cwnd and bitrate adaptation must probe below 2000 kbps down toward the 800 kbps floor.
	sim, simAddr, err := startWanTestSim(30*time.Millisecond, 0.85, 0.03, uHost.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sim.close()

	trHost := &quic.Transport{Conn: uHost}
	defer trHost.Close()
	trCli := &quic.Transport{Conn: uCli}
	defer trCli.Close()

	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	ln, err := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan *quic.Conn, 1)
	go func() {
		c, aErr := ln.Accept(ctx)
		if aErr == nil {
			accepted <- c
		}
	}()

	cliConn, err := trCli.Dial(ctx, simAddr, clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer cliConn.CloseWithError(0, "done")
	hostConn := <-accepted

	hostSideApp, hostSideProxy := net.Pipe()
	cliSideProxy, cliSideApp := net.Pipe()
	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrlCli.Write([]byte{streamTypeStreamCtrl})
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var h [1]byte
	_, _ = ctrlHost.Read(h[:])

	go proxyStreamHostWithOpts(hostConn, ctrlHost, hostSideProxy, true, nil)
	go proxyStreamClient(ctx, cliConn, ctrlCli, cliSideProxy)

	if err := writeFramedPacket(cliSideApp, streamMsgHello, []byte{0x07, 0x80, 0x04, 0xB0, 60, 15, 0x07}); err != nil {
		t.Fatal(err)
	}

	minCapBps := uint32(999_999_999)
	capDone := make(chan struct{})
	var capMu sync.Mutex
	go func() {
		defer close(capDone)
		for {
			mt, pl, rErr := readFramedPacket(hostSideApp)
			if rErr != nil {
				return
			}
			if mt == streamMsgSetBitrateCap && len(pl) >= 4 {
				bps := binary.BigEndian.Uint32(pl[:4])
				capMu.Lock()
				if bps < minCapBps {
					minCapBps = bps
				}
				capMu.Unlock()
			}
		}
	}()
	go func() {
		for {
			if _, _, rErr := readFramedPacket(cliSideApp); rErr != nil {
				return
			}
		}
	}()

	for seq := uint32(1); seq <= 35; seq++ {
		sz := 16 * 1024
		if seq == 1 {
			sz = 48 * 1024
		}
		pl := make([]byte, 13+sz)
		if seq == 1 {
			pl[0] = streamVideoFlagIDR
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		_ = writeFramedPacket(hostSideApp, streamMsgVideoFrame, pl)
		time.Sleep(85 * time.Millisecond)
	}

	_ = hostSideApp.Close()
	_ = cliSideApp.Close()
	<-capDone

	capMu.Lock()
	gotMin := minCapBps
	capMu.Unlock()
	if gotMin >= 2_000_000 || gotMin < 800_000 {
		t.Fatalf("expected relay QUIC bitrate adaptation to probe below 2000 kbps (floor 800 kbps), got minCap=%d bps", gotMin)
	}
}
