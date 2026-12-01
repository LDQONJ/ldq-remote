package tunnel

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// BenchBitrateTier holds pre-encoded real video access units at a fixed target bitrate.
// GopFrames contains normal low-latency P-frame GOP sequences; GopPhaseTracks holds
// phase-shifted GOP tracks with matching GopPhaseIsIDR markers so bitrate switches and IDR
// requests can re-anchor onto a continuous P-frame GOP after at most a few Intra frames.
type BenchBitrateTier struct {
	Kbps           int
	GopSize        int
	GopFrames      [][]byte
	IdrFrames      [][]byte
	GopPhaseTracks [][][]byte
	GopPhaseIsIDR  [][]bool
}

// BenchFrameRecord captures per-frame client reception and sequence-gating outcome.
type BenchFrameRecord struct {
	Seq       uint32
	IsIDR     bool
	SizeBytes int
	SentAt    time.Time
	RecvAt    time.Time
	E2EMs     float64
	Payload   []byte
}

// BenchRunConfig configures one end-to-end streaming + P2P media simulation run.
type BenchRunConfig struct {
	Name                string
	Width               int
	Height              int
	FPS                 int
	MaxBitrateMbps      int
	Profile             NetemProfile
	Tiers               []BenchBitrateTier
	TimedBlackoutAt     time.Duration
	TimedBlackoutDur    time.Duration
	SimulateCursorSpike bool
}

// BenchRunMetrics aggregates transport, timing, gating, and cursor metrics from a run.
type BenchRunMetrics struct {
	Name              string
	Preset            string
	Width             int
	Height            int
	FPS               int
	TotalFramesSent   int
	FramesAccepted    int
	OrphanDropped     int
	SeqGaps           int
	IDRSent           int
	IDRRequested      int
	DecodedDurationS  float64
	DeliveredFPS      float64
	GapP50Ms          float64
	GapP95Ms          float64
	MaxGapMs          float64
	FreezeMs          float64
	FreezeRatioPct    float64
	E2EP50Ms          float64
	E2EP95Ms          float64
	RecoveryMs        float64
	AvgCapKbps        float64
	AvgSentKbps       float64
	FinalHostRawLoss  float64
	FinalHostEffLoss  float64
	DownlinkStats     NetemPipeStats
	UplinkStats       NetemPipeStats
	CursorOvershootMs float64
	CursorOvershootPx float64
	AcceptedFrames    []BenchFrameRecord
}

type benchSeqGate struct {
	needIDR    bool
	lastFedSeq int64
}

func evalBenchSeqGate(st benchSeqGate, seq uint32, isIDR bool) (next benchSeqGate, feed bool, gap bool) {
	if isIDR {
		return benchSeqGate{needIDR: false, lastFedSeq: int64(seq)}, true, false
	}
	if st.needIDR {
		return st, false, false
	}
	if st.lastFedSeq >= 0 && int64(seq) != st.lastFedSeq+1 {
		return benchSeqGate{needIDR: true, lastFedSeq: st.lastFedSeq}, false, true
	}
	return benchSeqGate{needIDR: false, lastFedSeq: int64(seq)}, true, false
}

type benchCursorSyncState struct {
	hasLocalMove        bool
	awaitingLocalEcho   bool
	lastLocalTargetX    int
	lastLocalTargetY    int
	lastLocalMoveNs     int64
	lastFastCursorPosNs int64
}

func computeBenchCursorHoldNs(rttMs, jitterMs float64) int64 {
	if rttMs < 0 {
		rttMs = 0
	}
	if jitterMs < 0 {
		jitterMs = 0
	}
	holdMs := rttMs*2.0 + jitterMs*4.0 + 400.0
	if holdMs < 1200.0 {
		holdMs = 1200.0
	} else if holdMs > 3500.0 {
		holdMs = 3500.0
	}
	return int64(holdMs * 1e6)
}

func computeBenchMinEchoConfirmNs(rttMs float64) int64 {
	if rttMs < 0 {
		rttMs = 0
	}
	confirmMs := rttMs * 0.9
	if confirmMs < 25.0 {
		confirmMs = 25.0
	} else if confirmMs > 1200.0 {
		confirmMs = 1200.0
	}
	return int64(confirmMs * 1e6)
}

func evalBenchCursorPos(
	st benchCursorSyncState,
	remoteX, remoteY int,
	isFastPos bool,
	nowNs int64,
	rttMs, jitterMs float64,
) (benchCursorSyncState, bool) {
	fastGuardMs := rttMs * 1.5
	if fastGuardMs < 250.0 {
		fastGuardMs = 250.0
	} else if fastGuardMs > 2000.0 {
		fastGuardMs = 2000.0
	}
	fastGuardNs := int64(fastGuardMs * 1e6)
	nextFastNs := st.lastFastCursorPosNs
	if isFastPos {
		nextFastNs = nowNs
	}
	if !st.hasLocalMove {
		st.lastFastCursorPosNs = nextFastNs
		return st, true
	}
	if st.awaitingLocalEcho {
		elapsedNs := nowNs - st.lastLocalMoveNs
		if elapsedNs < 0 {
			elapsedNs = 0
		}
		dx := remoteX - st.lastLocalTargetX
		if dx < 0 {
			dx = -dx
		}
		dy := remoteY - st.lastLocalTargetY
		if dy < 0 {
			dy = -dy
		}
		if dx <= 4 && dy <= 4 && elapsedNs >= computeBenchMinEchoConfirmNs(rttMs) {
			st.awaitingLocalEcho = false
			st.lastFastCursorPosNs = nextFastNs
			return st, false
		}
		if elapsedNs < computeBenchCursorHoldNs(rttMs, jitterMs) {
			st.lastFastCursorPosNs = nextFastNs
			return st, false
		}
		apply := isFastPos || (nowNs-st.lastFastCursorPosNs) >= fastGuardNs
		st.awaitingLocalEcho = false
		st.lastFastCursorPosNs = nextFastNs
		return st, apply
	}
	apply := isFastPos || (nowNs-st.lastFastCursorPosNs) >= fastGuardNs
	st.lastFastCursorPosNs = nextFastNs
	return st, apply
}

func selectBitrateTier(tiers []BenchBitrateTier, capKbps uint32) BenchBitrateTier {
	best := tiers[0]
	for _, t := range tiers {
		if uint32(t.Kbps) <= capKbps && t.Kbps >= best.Kbps {
			best = t
		}
	}
	return best
}

func percentileSorted(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	for i := 1; i < len(cp); i++ {
		v := cp[i]
		j := i - 1
		for j >= 0 && cp[j] > v {
			cp[j+1] = cp[j]
			j--
		}
		cp[j+1] = v
	}
	idx := int(math.Round(p * float64(len(cp)-1)))
	if idx < 0 {
		idx = 0
	} else if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// RunEndToEndMediaBenchmark executes a full loopback mTLS + QUIC + AEAD P2P media session over
// NetemUDPProxy using pre-encoded real HEVC access units and returns transport/gating/cursor metrics.
func RunEndToEndMediaBenchmark(tmpDir string, cfg BenchRunConfig) (BenchRunMetrics, error) {
	if len(cfg.Tiers) == 0 || len(cfg.Tiers[0].GopFrames) == 0 {
		return BenchRunMetrics{}, fmt.Errorf("missing video tiers")
	}
	if cfg.FPS <= 0 {
		cfg.FPS = 30
	}
	if cfg.MaxBitrateMbps <= 0 {
		cfg.MaxBitrateMbps = 12
	}
	totalFrames := len(cfg.Tiers[0].GopFrames)
	streamDur := time.Duration(totalFrames) * time.Second / time.Duration(cfg.FPS)
	ctx, cancel := context.WithTimeout(context.Background(), streamDur+15*time.Second)
	defer cancel()

	idHost, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "bench_host.json"), "bench-host")
	if err != nil {
		return BenchRunMetrics{}, err
	}
	idCli, err := LoadOrCreateIdentity(filepath.Join(tmpDir, "bench_cli.json"), "bench-cli")
	if err != nil {
		return BenchRunMetrics{}, err
	}

	uHost, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		return BenchRunMetrics{}, err
	}
	defer uHost.Close()
	uCli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		return BenchRunMetrics{}, err
	}
	defer uCli.Close()

	proxy, simAddr, err := StartNetemUDPProxy(cfg.Profile, uHost.LocalAddr().(*net.UDPAddr))
	if err != nil {
		return BenchRunMetrics{}, err
	}
	defer proxy.Close()

	muxHost := newMediaMuxPacketConn(uHost)
	defer muxHost.Close()
	muxCli := newMediaMuxPacketConn(uCli)
	defer muxCli.Close()

	trHost := &quic.Transport{Conn: muxHost}
	defer trHost.Close()
	trCli := &quic.Transport{Conn: muxCli}
	defer trCli.Close()

	ts := NewTrustedClientStore("", nil)
	_ = ts.Pin(idCli.Fingerprint)
	ln, err := trHost.Listen(serverMutualTLSConfig(idHost, ts, true), defaultQUICConfig())
	if err != nil {
		return BenchRunMetrics{}, err
	}
	defer ln.Close()

	accepted := make(chan *quic.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		c, err := ln.Accept(ctx)
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- c
	}()

	cliConn, err := trCli.Dial(ctx, simAddr, clientMutualTLSConfig(idCli, idHost.Fingerprint, nil), defaultQUICConfig())
	if err != nil {
		return BenchRunMetrics{}, fmt.Errorf("quic dial: %w", err)
	}
	defer cliConn.CloseWithError(0, "bench done")

	var hostConn *quic.Conn
	select {
	case hostConn = <-accepted:
	case err := <-acceptErr:
		return BenchRunMetrics{}, fmt.Errorf("quic accept: %w", err)
	case <-ctx.Done():
		return BenchRunMetrics{}, ctx.Err()
	}
	defer hostConn.CloseWithError(0, "bench done")

	mcHost, err := newMediaCipherFromEKM(hostConn, true)
	if err != nil {
		return BenchRunMetrics{}, err
	}
	mcCli, err := newMediaCipherFromEKM(cliConn, false)
	if err != nil {
		return BenchRunMetrics{}, err
	}

	hostSideApp, hostSideProxy := net.Pipe()
	cliSideProxy, cliSideApp := net.Pipe()
	defer hostSideApp.Close()
	defer cliSideApp.Close()

	ctrlCli, err := cliConn.OpenStreamSync(ctx)
	if err != nil {
		return BenchRunMetrics{}, err
	}
	if _, err := ctrlCli.Write([]byte{streamTypeStreamCtrlMedia}); err != nil {
		return BenchRunMetrics{}, err
	}
	ctrlHost, err := hostConn.AcceptStream(ctx)
	if err != nil {
		return BenchRunMetrics{}, err
	}
	var sh [1]byte
	if _, err := ctrlHost.Read(sh[:]); err != nil {
		return BenchRunMetrics{}, err
	}

	var hostDone sync.WaitGroup
	hostDone.Add(2)
	go func() {
		defer hostDone.Done()
		proxyStreamHostWithMedia(
			hostConn, ctrlHost, hostSideProxy,
			muxHost, mcHost, hostConn.RemoteAddr().(*net.UDPAddr), cfg.Profile.LossPct, nil,
		)
	}()

	var (
		latestRawLoss atomic.Uint64
		latestEffLoss atomic.Uint64
		latestRttMs   atomic.Uint32
		latestCapKbps atomic.Uint32
		capSamplesMu  sync.Mutex
		capSamples    []uint32
		mediaCliRef   atomic.Pointer[p2pMediaClient]
	)
	latestCapKbps.Store(uint32(cfg.MaxBitrateMbps * 1000))
	go func() {
		defer hostDone.Done()
		proxyStreamClientWithMedia(
			ctx, cliConn, ctrlCli, cliSideProxy,
			muxCli, mcCli, simAddr,
			func(mc *p2pMediaClient) {
				mediaCliRef.Store(mc)
			},
			func(rawLossPct, effLossPct float64, _ uint16, rttMs uint16, capKbps uint32) {
				latestRawLoss.Store(uint64(rawLossPct * 100))
				latestEffLoss.Store(uint64(effLossPct * 100))
				latestRttMs.Store(uint32(rttMs))
				if capKbps > 0 {
					latestCapKbps.Store(capKbps)
					capSamplesMu.Lock()
					capSamples = append(capSamples, capKbps)
					capSamplesMu.Unlock()
				}
			},
		)
	}()

	// Send HELLO packet: [w:u16][h:u16][fps:u8][mbps:u8][flags:u8] -> HEVC=0x01
	var hello [7]byte
	binary.BigEndian.PutUint16(hello[0:2], uint16(cfg.Width))
	binary.BigEndian.PutUint16(hello[2:4], uint16(cfg.Height))
	hello[4] = byte(cfg.FPS)
	hello[5] = byte(cfg.MaxBitrateMbps)
	hello[6] = 0x01 // prefer_hevc
	if err := writeFramedPacket(cliSideApp, streamMsgHello, hello[:]); err != nil {
		return BenchRunMetrics{}, err
	}

	var sentMu sync.Mutex
	sentTimes := make(map[uint32]time.Time, totalFrames)
	var totalSentBytes atomic.Int64
	var idrSentCount atomic.Int32
	var idrReqCount atomic.Int32
	var idrPending atomic.Bool
	var capBps atomic.Uint32
	capBps.Store(uint32(cfg.MaxBitrateMbps * 1_000_000))

	var hostCursorMu sync.Mutex
	hostCursorX := cfg.Width / 2
	hostCursorY := cfg.Height / 2

	go func() {
		for {
			mt, pl, rErr := readFramedPacket(hostSideApp)
			if rErr != nil {
				return
			}
			switch mt {
			case streamMsgRequestIDR:
				idrPending.Store(true)
				idrReqCount.Add(1)
			case streamMsgSetBitrateCap:
				if len(pl) >= 4 {
					bps := binary.BigEndian.Uint32(pl[:4])
					capBps.Store(bps)
					capSamplesMu.Lock()
					capSamples = append(capSamples, bps/1000)
					capSamplesMu.Unlock()
				}
			case streamMsgInputMouseMove:
				if len(pl) >= 4 {
					hostCursorMu.Lock()
					hostCursorX = int(binary.BigEndian.Uint16(pl[0:2]))
					hostCursorY = int(binary.BigEndian.Uint16(pl[2:4]))
					hostCursorMu.Unlock()
				}
			}
		}
	}()

	// Client-side receiver matching DirectStreamEngine video gate + cursor hold state.
	var (
		rxMu             sync.Mutex
		gate             = benchSeqGate{needIDR: true, lastFedSeq: -1}
		acceptedFrames   []BenchFrameRecord
		orphanDropped    int
		seqGaps          int
		lastIdrSentAt    time.Time
		lastRxPktNs      int64
		rxSpikeMs        float64
		rxSpikeUpdatedNs int64

		cursorMu          sync.Mutex
		cursorState       benchCursorSyncState
		mouseStopNs       int64
		localStopX        int
		localStopY        int
		cursorOvershootMs float64
		cursorOvershootPx float64
	)

	sendClientReqIDR := func(minGap time.Duration) {
		now := time.Now()
		if !lastIdrSentAt.IsZero() && now.Sub(lastIdrSentAt) < minGap {
			return
		}
		lastIdrSentAt = now
		_ = writeFramedPacket(cliSideApp, streamMsgRequestIDR, nil)
	}

	rxDone := make(chan struct{})
	go func() {
		defer close(rxDone)
		for {
			mt, pl, rErr := readFramedPacket(cliSideApp)
			if rErr != nil {
				return
			}
			now := time.Now()
			nowNs := now.UnixNano()
			switch mt {
			case streamMsgVideoFrame:
				if len(pl) < 13 {
					continue
				}
				flags := pl[0]
				isIDR := (flags & streamVideoFlagIDR) != 0
				seq := binary.BigEndian.Uint32(pl[9:13])
				bs := pl[13:]

				rxMu.Lock()
				if lastRxPktNs > 0 {
					gapMs := float64(nowNs-lastRxPktNs) / 1e6
					if gapMs >= 260.0 {
						rxSpikeMs = math.Max(rxSpikeMs, math.Min(gapMs, 2500.0))
						rxSpikeUpdatedNs = nowNs
					}
				}
				lastRxPktNs = nowNs

				nextGate, feed, gapped := evalBenchSeqGate(gate, seq, isIDR)
				gate = nextGate
				if !feed {
					orphanDropped++
					if gapped {
						seqGaps++
						rxMu.Unlock()
						sendClientReqIDR(280 * time.Millisecond)
					} else {
						rxMu.Unlock()
						sendClientReqIDR(600 * time.Millisecond)
					}
					continue
				}
				sentMu.Lock()
				sentAt := sentTimes[seq]
				sentMu.Unlock()
				var e2eMs float64
				if !sentAt.IsZero() {
					e2eMs = float64(now.Sub(sentAt).Microseconds()) / 1000.0
				}
				bsCopy := make([]byte, len(bs))
				copy(bsCopy, bs)
				acceptedFrames = append(acceptedFrames, BenchFrameRecord{
					Seq:       seq,
					IsIDR:     isIDR,
					SizeBytes: len(bsCopy),
					SentAt:    sentAt,
					RecvAt:    now,
					E2EMs:     e2eMs,
					Payload:   bsCopy,
				})
				rxMu.Unlock()

			case streamMsgCursorState:
				if len(pl) < 13 {
					continue
				}
				rx := int(binary.BigEndian.Uint16(pl[1:3]))
				ry := int(binary.BigEndian.Uint16(pl[3:5]))
				effRtt := float64(latestRttMs.Load())
				if mc := mediaCliRef.Load(); mc != nil {
					if qRtt := float64(cliConn.ConnectionStats().SmoothedRTT.Microseconds()) / 1000.0; qRtt > effRtt {
						effRtt = qRtt
					}
				}
				rxMu.Lock()
				if rxSpikeMs > 0 && rxSpikeUpdatedNs > 0 {
					ageMs := float64(nowNs-rxSpikeUpdatedNs) / 1e6
					if ageMs < 4000.0 {
						decayed := rxSpikeMs * (1.0 - ageMs/4000.0)
						if decayed > effRtt {
							effRtt = decayed
						}
					}
				}
				rxMu.Unlock()
				jitMs := float64(cliConn.ConnectionStats().MeanDeviation.Microseconds()) / 1000.0

				cursorMu.Lock()
				nextSt, apply := evalBenchCursorPos(cursorState, rx, ry, true, nowNs, effRtt, jitMs)
				cursorState = nextSt
				if apply && mouseStopNs > 0 && nowNs > mouseStopNs {
					dist := math.Hypot(float64(rx-localStopX), float64(ry-localStopY))
					if dist > 6.0 {
						ms := float64(nowNs-mouseStopNs) / 1e6
						if ms > cursorOvershootMs {
							cursorOvershootMs = ms
						}
						if dist > cursorOvershootPx {
							cursorOvershootPx = dist
						}
					}
				}
				cursorMu.Unlock()
			}
		}
	}()

	var blackoutEnd time.Time
	if cfg.TimedBlackoutAt > 0 && cfg.TimedBlackoutDur > 0 {
		blackoutStart := time.Now().Add(cfg.TimedBlackoutAt)
		blackoutEnd = blackoutStart.Add(cfg.TimedBlackoutDur)
		time.AfterFunc(cfg.TimedBlackoutAt, func() {
			proxy.TriggerBlackout(cfg.TimedBlackoutDur)
		})
	}

	// Optional 60Hz cursor sweep from t=0 -> 3.2s (ending during latency spike) then dead stop until stream end.
	var cursorTickerStop chan struct{}
	if cfg.SimulateCursorSpike {
		cursorTickerStop = make(chan struct{})
		go func() {
			start := time.Now()
			stopMoveAt := 3200 * time.Millisecond
			tick := time.NewTicker(time.Second / 60)
			defer tick.Stop()
			step := 0
			stopped := false
			for {
				select {
				case <-cursorTickerStop:
					return
				case now := <-tick.C:
					elapsed := now.Sub(start)
					if elapsed >= stopMoveAt {
						if !stopped {
							stopped = true
							cursorMu.Lock()
							mouseStopNs = now.UnixNano()
							localStopX = cursorState.lastLocalTargetX
							localStopY = cursorState.lastLocalTargetY
							cursorMu.Unlock()
						}
						continue
					}
					x := (cfg.Width / 4) + ((step * 17) % (cfg.Width / 2))
					y := (cfg.Height / 4) + ((step * 11) % (cfg.Height / 2))
					step++
					cursorMu.Lock()
					cursorState.hasLocalMove = true
					cursorState.awaitingLocalEcho = true
					cursorState.lastLocalTargetX = x
					cursorState.lastLocalTargetY = y
					cursorState.lastLocalMoveNs = now.UnixNano()
					cursorState.lastFastCursorPosNs = now.UnixNano()
					cursorMu.Unlock()

					var mv [4]byte
					binary.BigEndian.PutUint16(mv[0:2], uint16(x))
					binary.BigEndian.PutUint16(mv[2:4], uint16(y))
					_ = writeFramedPacket(cliSideApp, streamMsgInputMouseMove, mv[:])
				}
			}
		}()
	}

	// Stream pre-encoded real HEVC frames at target FPS, responding smoothly to cap & IDR requests.
	frameInterval := time.Second / time.Duration(cfg.FPS)
	activeTier := selectBitrateTier(cfg.Tiers, uint32(cfg.MaxBitrateMbps*1000))
	activePhase := 0
	needRecoveryOrSwitch := true
	startAt := time.Now()

	findIDRPhaseAt := func(tier BenchBitrateTier, idx int) int {
		if len(tier.GopPhaseIsIDR) > 0 {
			for p, flags := range tier.GopPhaseIsIDR {
				if idx < len(flags) && flags[idx] {
					return p
				}
			}
			return -1
		}
		if tier.GopSize > 0 && (idx%tier.GopSize == 0) {
			return 0
		}
		return -1
	}
	getPhaseFrame := func(tier BenchBitrateTier, phase, idx int) ([]byte, bool) {
		if len(tier.GopPhaseTracks) > 0 && phase >= 0 && phase < len(tier.GopPhaseTracks) {
			isIDR := phase < len(tier.GopPhaseIsIDR) && idx < len(tier.GopPhaseIsIDR[phase]) && tier.GopPhaseIsIDR[phase][idx]
			return tier.GopPhaseTracks[phase][idx], isIDR
		}
		isIDR := tier.GopSize > 0 && (idx%tier.GopSize == 0)
		return tier.GopFrames[idx], isIDR
	}

	for i := 0; i < totalFrames; i++ {
		targetTime := startAt.Add(time.Duration(i) * frameInterval)
		if wait := time.Until(targetTime); wait > 0 {
			time.Sleep(wait)
		}

		desiredTier := selectBitrateTier(cfg.Tiers, capBps.Load()/1000)
		if desiredTier.Kbps != activeTier.Kbps {
			activeTier = desiredTier
			needRecoveryOrSwitch = true
		}
		if idrPending.Swap(false) {
			needRecoveryOrSwitch = true
		}

		var bs []byte
		var isIDR bool
		if needRecoveryOrSwitch {
			if p := findIDRPhaseAt(activeTier, i); p >= 0 {
				activePhase = p
				needRecoveryOrSwitch = false
				bs, _ = getPhaseFrame(activeTier, activePhase, i)
				isIDR = true
			} else {
				bs = activeTier.IdrFrames[i]
				isIDR = true
			}
		} else {
			bs, isIDR = getPhaseFrame(activeTier, activePhase, i)
		}

		seq := uint32(i + 1)
		pl := make([]byte, 13+len(bs))
		if isIDR {
			pl[0] = streamVideoFlagIDR
			idrSentCount.Add(1)
		}
		binary.BigEndian.PutUint64(pl[1:9], uint64(i)*uint64(1_000_000/cfg.FPS))
		binary.BigEndian.PutUint32(pl[9:13], seq)
		copy(pl[13:], bs)

		sentMu.Lock()
		sentTimes[seq] = time.Now()
		sentMu.Unlock()
		totalSentBytes.Add(int64(len(bs)))
		if err := writeFramedPacket(hostSideApp, streamMsgVideoFrame, pl); err != nil {
			break
		}

		if cfg.SimulateCursorSpike {
			hostCursorMu.Lock()
			cx, cy := hostCursorX, hostCursorY
			hostCursorMu.Unlock()
			var cur [13]byte
			cur[0] = 0x01
			binary.BigEndian.PutUint16(cur[1:3], uint16(cx))
			binary.BigEndian.PutUint16(cur[3:5], uint16(cy))
			_ = writeFramedPacket(hostSideApp, streamMsgCursorState, cur[:])
		}
	}

	// Wait briefly to drain tail NACK/FEC deliveries, plus extra post-blackout recovery check if needed.
	tailWait := 700 * time.Millisecond
	if !blackoutEnd.IsZero() && time.Until(blackoutEnd) > -1200*time.Millisecond {
		if d := time.Until(blackoutEnd) + 1200*time.Millisecond; d > tailWait {
			tailWait = d
		}
	}
	time.Sleep(tailWait)

	if cursorTickerStop != nil {
		close(cursorTickerStop)
	}
	_ = hostSideApp.Close()
	_ = cliSideApp.Close()
	<-rxDone
	cancel()
	hostDone.Wait()

	rxMu.Lock()
	framesCopy := append([]BenchFrameRecord(nil), acceptedFrames...)
	orphanCopy := orphanDropped
	gapsCopy := seqGaps
	rxMu.Unlock()

	cursorMu.Lock()
	coMs := cursorOvershootMs
	coPx := cursorOvershootPx
	cursorMu.Unlock()

	var gaps []float64
	var e2es []float64
	var maxGapMs, freezeMs float64
	for idx, f := range framesCopy {
		if f.E2EMs > 0 {
			e2es = append(e2es, f.E2EMs)
		}
		if idx > 0 {
			g := float64(f.RecvAt.Sub(framesCopy[idx-1].RecvAt).Microseconds()) / 1000.0
			gaps = append(gaps, g)
			if g > maxGapMs {
				maxGapMs = g
			}
			if g > 150.0 {
				freezeMs += g - 150.0
			}
		}
	}

	var decodedDurS, deliveredFPS, freezeRatioPct float64
	if len(framesCopy) >= 2 {
		decodedDurS = framesCopy[len(framesCopy)-1].RecvAt.Sub(framesCopy[0].RecvAt).Seconds()
		if decodedDurS > 0 {
			deliveredFPS = float64(len(framesCopy)) / decodedDurS
			freezeRatioPct = math.Min(100.0, (freezeMs/1000.0)/decodedDurS*100.0)
		}
	}

	recoveryMs := -1.0
	if !blackoutEnd.IsZero() {
		for _, f := range framesCopy {
			if f.RecvAt.After(blackoutEnd) {
				recoveryMs = float64(f.RecvAt.Sub(blackoutEnd).Microseconds()) / 1000.0
				break
			}
		}
	}

	capSamplesMu.Lock()
	var avgCapKbps float64
	if len(capSamples) > 0 {
		var sum uint64
		for _, c := range capSamples {
			sum += uint64(c)
		}
		avgCapKbps = float64(sum) / float64(len(capSamples))
	} else {
		avgCapKbps = float64(latestCapKbps.Load())
	}
	capSamplesMu.Unlock()

	downStats, upStats := proxy.Stats()
	presetName := cfg.Profile.Preset
	if presetName == "" {
		presetName = "off"
	}

	return BenchRunMetrics{
		Name:              cfg.Name,
		Preset:            presetName,
		Width:             cfg.Width,
		Height:            cfg.Height,
		FPS:               cfg.FPS,
		TotalFramesSent:   totalFrames,
		FramesAccepted:    len(framesCopy),
		OrphanDropped:     orphanCopy,
		SeqGaps:           gapsCopy,
		IDRSent:           int(idrSentCount.Load()),
		IDRRequested:      int(idrReqCount.Load()),
		DecodedDurationS:  decodedDurS,
		DeliveredFPS:      deliveredFPS,
		GapP50Ms:          percentileSorted(gaps, 0.50),
		GapP95Ms:          percentileSorted(gaps, 0.95),
		MaxGapMs:          maxGapMs,
		FreezeMs:          freezeMs,
		FreezeRatioPct:    freezeRatioPct,
		E2EP50Ms:          percentileSorted(e2es, 0.50),
		E2EP95Ms:          percentileSorted(e2es, 0.95),
		RecoveryMs:        recoveryMs,
		AvgCapKbps:        avgCapKbps,
		AvgSentKbps:       float64(totalSentBytes.Load()*8) / streamDur.Seconds() / 1000.0,
		FinalHostRawLoss:  float64(latestRawLoss.Load()) / 100.0,
		FinalHostEffLoss:  float64(latestEffLoss.Load()) / 100.0,
		DownlinkStats:     downStats,
		UplinkStats:       upStats,
		CursorOvershootMs: coMs,
		CursorOvershootPx: coPx,
		AcceptedFrames:    framesCopy,
	}, nil
}
