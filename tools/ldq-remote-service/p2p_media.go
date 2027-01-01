package tunnel

import (
	"context"
	"encoding/binary"
	"log"
	"math"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	mediaPktVideoShard    byte = 0x01
	mediaPktFeedback      byte = 0x02
	mediaPktCursor        byte = 0x03
	mediaPktInputMove     byte = 0x04
	mediaPktInputDiscrete byte = 0x05
	mediaPktInputAck      byte = 0x06
	mediaPktProbe         byte = 0x07

	mediaVideoShardHdrBytes = 25
	mediaMaxShardPayload    = 1100
	mediaLanMaxShardPayload = 1350
	mediaDefaultKMax        = 24
	mediaMaxNackEntries     = 12
	mediaFeedbackFlagIDR    = 0x01

	mediaRetransmitTTL      = 900 * time.Millisecond
	mediaIDRRetransmitTTL   = 2600 * time.Millisecond
	mediaMaxRetransmit      = 512 // max FEC blocks kept in host NACK store
	mediaMaxRetransmitQueue = 256 // bound queued urgent video retransmits
)

type queuedMediaShard struct {
	frameSeq       uint32
	isIDR          bool
	frameWireBytes uint32 // total wire bytes of the whole frame (populated for IDR shards)
	queuedAt       time.Time
	plain          []byte
}

type sentFECGroup struct {
	key        uint64
	frameSeq   uint32
	groupIdx   uint8
	groupCount uint8
	flags      byte
	ptsUs      uint64
	k          int
	shardSize  int
	origLen    uint16
	dataShards [][]byte
	paritySent int
	lastNackAt time.Time
	createdAt  time.Time
}

type p2pMediaMetrics struct {
	rawLossPct  float64
	effLossPct  float64
	rttMs       float64
	jitterMs    float64
	capKbps     uint32
	bdpKB       int
	bytesSent   uint64
	bytesRecv   uint64
	nackTxTotal uint64
}

type p2pMediaHost struct {
	ctx       context.Context
	cancel    context.CancelFunc
	mux       *mediaMuxPacketConn
	cipher    *mediaCipher
	startedAt time.Time
	rxCh      <-chan mediaRawPacket
	closeOnce sync.Once

	peerMu    sync.RWMutex
	peerAddr  net.Addr
	isRelay   atomic.Bool
	isLanPeer atomic.Bool

	onInputMove     func(payload []byte)
	onDiscreteInput func(msgType byte, payload []byte)
	onRequestIDR    func()
	onBitrateCap    func(bps uint32, paceMs uint16)
	onMetrics       func(m p2pMediaMetrics)

	cfgMu          sync.Mutex
	videoWidth     int
	videoHeight    int
	videoFps       int
	videoHevc      bool
	userMaxBps     uint32
	adaptiveBps    uint32
	lastSentBps    uint32
	lastSentPace   uint16
	softCeilingBps uint32
	softCeilingAt  time.Time
	rawLossPct     float64
	effLossPct     float64
	rttMs          float64
	minRttMs       float64
	jitterMs       float64
	owdDeltaMs     float64
	lastCutAt         time.Time
	lastGrowAt        time.Time
	lastRealGrowAt    time.Time
	lastIDRAt         time.Time
	txSampleAt        time.Time
	txSampleBytes     uint64
	txWireBps         float64
	lowUtilCongStreak int
	lowUtilCongSince  time.Time
	bytesSent         atomic.Uint64
	bytesRecv         atomic.Uint64
	totalNackTx       atomic.Uint64

	txMu               sync.Mutex
	txCtrl             [][]byte
	txRetransmit       []queuedMediaShard
	txShards           []queuedMediaShard
	droppingUntilIDR       bool
	deferIDRAfterHeadDrain bool
	droppedUntilSeq        uint32
	keptHeadIDRSeq         uint32
	discardedBeforeSeq     uint32
	lastEnqueuedSeq        uint32
	lastIDRDrainedAt       time.Time
	txNotifyCh         chan struct{}
	txClosed           bool
	cursorSeq          atomic.Uint32

	nackMu             sync.Mutex
	nackMap            map[uint64]*sentFECGroup
	nackOrder          []uint64
	evictedMaxFrameSeq uint32

	inMu        sync.Mutex
	lastMoveSeq uint32
	lastDiscSeq uint32

	perfMu       sync.Mutex
	perfFrames   int
	perfIDRs     int
	perfPreempts int
	perfBytes    int64
	perfNacks    int
	lastPerfAt   time.Time

	lastRxUnixNs atomic.Int64
	idleTimeout  atomic.Int64
	idleMu       sync.Mutex
	onIdleFn     func()
	idleOnce     sync.Once
}

func newP2PMediaHost(
	parent context.Context,
	mux *mediaMuxPacketConn,
	cipher *mediaCipher,
	initialPeer *net.UDPAddr,
	initialLossHintPct float64,
	userMaxBps uint32,
	onInputMove func([]byte),
	onDiscreteInput func(byte, []byte),
	onRequestIDR func(),
	onBitrateCap func(uint32, uint16),
	onMetrics func(p2pMediaMetrics),
) *p2pMediaHost {
	return newP2PMediaHostWithRxCh(
		parent, mux, cipher, nil, initialPeer, initialLossHintPct, userMaxBps,
		onInputMove, onDiscreteInput, onRequestIDR, onBitrateCap, onMetrics,
	)
}

func newP2PMediaHostWithRxCh(
	parent context.Context,
	mux *mediaMuxPacketConn,
	cipher *mediaCipher,
	preRxCh <-chan mediaRawPacket,
	initialPeer net.Addr,
	initialLossHintPct float64,
	userMaxBps uint32,
	onInputMove func([]byte),
	onDiscreteInput func(byte, []byte),
	onRequestIDR func(),
	onBitrateCap func(uint32, uint16),
	onMetrics func(p2pMediaMetrics),
) *p2pMediaHost {
	return newP2PMediaHostWithMode(
		parent, mux, cipher, preRxCh, initialPeer, false, initialLossHintPct, userMaxBps,
		onInputMove, onDiscreteInput, onRequestIDR, onBitrateCap, onMetrics,
	)
}

func newP2PMediaHostWithMode(
	parent context.Context,
	mux *mediaMuxPacketConn,
	cipher *mediaCipher,
	preRxCh <-chan mediaRawPacket,
	initialPeer net.Addr,
	isRelay bool,
	initialLossHintPct float64,
	userMaxBps uint32,
	onInputMove func([]byte),
	onDiscreteInput func(byte, []byte),
	onRequestIDR func(),
	onBitrateCap func(uint32, uint16),
	onMetrics func(p2pMediaMetrics),
) *p2pMediaHost {
	ctx, cancel := context.WithCancel(parent)
	if _, ok := initialPeer.(*relayMuxAddr); ok {
		isRelay = true
	}
	if userMaxBps < 2_000_000 {
		userMaxBps = 15_000_000
	}
	initBps := userMaxBps
	if initialLossHintPct >= 4.0 && initBps > 6_000_000 {
		initBps = 6_000_000
	} else if !isMediaLANPeer(initialPeer, isRelay) && initBps > 20_000_000 {
		// On non-LAN Wi-Fi/WAN links, start around 20 Mbps and ramp up cleanly instead of bursting 50+ Mbps on frame 1.
		initBps = 20_000_000
	}
	now := time.Now()
	rxCh := preRxCh
	if rxCh == nil {
		rxCh = mux.Register(cipher.sessionID)
	}
	h := &p2pMediaHost{
		ctx:             ctx,
		cancel:          cancel,
		mux:             mux,
		cipher:          cipher,
		startedAt:       now,
		rxCh:            rxCh,
		peerAddr:        cloneMediaPeerAddr(initialPeer),
		onInputMove:     onInputMove,
		onDiscreteInput: onDiscreteInput,
		onRequestIDR:    onRequestIDR,
		onBitrateCap:    onBitrateCap,
		onMetrics:       onMetrics,
		videoWidth:      1920,
		videoHeight:     1080,
		videoFps:        60,
		videoHevc:       true,
		userMaxBps:      userMaxBps,
		adaptiveBps:     initBps,
		lastSentBps:     initBps,
		rawLossPct:      math.Max(0, math.Min(initialLossHintPct, 35.0)),
		txNotifyCh:      make(chan struct{}, 1),
		nackMap:         make(map[uint64]*sentFECGroup),
		lastGrowAt:      now,
		txSampleAt:      now,
		lastPerfAt:      now,
	}
	h.isRelay.Store(isRelay)
	h.isLanPeer.Store(isMediaLANPeer(initialPeer, isRelay))
	h.lastRxUnixNs.Store(now.UnixNano())
	if initBps < userMaxBps && onBitrateCap != nil {
		onBitrateCap(initBps, 0)
	}
	go h.rxLoop()
	go h.txLoop()
	go h.metricsLoop()
	return h
}

func (h *p2pMediaHost) SetIdleTimeout(d time.Duration, fn func()) {
	h.idleMu.Lock()
	h.onIdleFn = fn
	h.idleMu.Unlock()
	h.idleTimeout.Store(int64(d))
}

func (h *p2pMediaHost) Close() {
	h.closeOnce.Do(func() {
		h.cancel()
		h.mux.UnregisterIf(h.cipher.sessionID, h.rxCh)
		h.txMu.Lock()
		h.txClosed = true
		h.txCtrl = nil
		h.txRetransmit = nil
		h.txShards = nil
		h.txMu.Unlock()
		select {
		case h.txNotifyCh <- struct{}{}:
		default:
		}
	})
}

func clampDuration(v, minV, maxV time.Duration) time.Duration {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func clampFloat(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func computeAdaptiveBitrateFloor(width, height int, isHevc bool, userMaxBps uint32) uint32 {
	if width <= 0 {
		width = 1920
	}
	if height <= 0 {
		height = 1080
	}
	pixelScale := float64(width*height) / (1920.0 * 1080.0)
	if pixelScale < 0.25 {
		pixelScale = 0.25
	}
	codecFactor := 1.0
	if isHevc {
		codecFactor = 0.72
	}
	floor := uint32(1_800_000.0 * math.Sqrt(pixelScale) * codecFactor)
	if floor < 500_000 {
		floor = 500_000
	} else if floor > 3_000_000 {
		floor = 3_000_000
	}
	if userMaxBps > 0 && floor > userMaxBps {
		floor = userMaxBps
		if floor < 500_000 {
			floor = 500_000
		}
	}
	return floor
}

func computeAdaptivePaceMs(
	width, height, fps int,
	isHevc bool,
	userMaxBps, adaptiveBps uint32,
	owdDeltaMs float64,
	oldestAgeMs int64,
	qShards, maxQShards int,
) uint16 {
	if fps <= 18 {
		return 0
	}
	if width <= 0 {
		width = 1920
	}
	if height <= 0 {
		height = 1080
	}
	maxPaceMs := 1000/18 - 1000/fps
	if maxPaceMs < 0 {
		maxPaceMs = 0
	} else if maxPaceMs > 55 {
		maxPaceMs = 55
	}

	queuePaceMs := 0
	if oldestAgeMs > 55 {
		queuePaceMs = int((oldestAgeMs - 45) / 2)
	}
	if maxQShards > 0 && qShards > maxQShards/2 {
		qRatioPace := ((qShards - maxQShards/2) * 30) / maxQShards
		if qRatioPace > queuePaceMs {
			queuePaceMs = qRatioPace
		}
	}

	delayPaceMs := 0
	if owdDeltaMs > 30.0 {
		delayPaceMs = int((owdDeltaMs - 24.0) / 2.0)
	}

	// Below ~0.016 bpp (HEVC) / ~0.022 bpp (H.264) when congestion-capped, trade excess FPS
	// down toward 20fps so spatial fidelity stays crisp instead of turning into block soup.
	bppPaceMs := 0
	if userMaxBps > 0 && adaptiveBps > 0 && adaptiveBps < userMaxBps {
		targetBpp := 0.022
		if isHevc {
			targetBpp = 0.016
		}
		minSharpBps := float64(width*height) * float64(fps) * targetBpp
		if float64(adaptiveBps) < minSharpBps {
			minFps := math.Min(float64(fps), 20.0)
			effFps := float64(adaptiveBps) / (float64(width*height) * targetBpp)
			if effFps < minFps {
				effFps = minFps
			}
			if effFps > float64(fps) {
				effFps = float64(fps)
			}
			bppPaceMs = int(math.Round(1000.0/effFps - 1000.0/float64(fps)))
			if bppPaceMs < 0 {
				bppPaceMs = 0
			}
		}
	}

	paceMs := queuePaceMs
	if delayPaceMs > paceMs {
		paceMs = delayPaceMs
	}
	if bppPaceMs > paceMs {
		paceMs = bppPaceMs
	}
	if paceMs < 0 {
		paceMs = 0
	} else if paceMs > maxPaceMs {
		paceMs = maxPaceMs
	}
	return uint16(paceMs)
}

func (h *p2pMediaHost) maxShardPayloadBytesLocked() int {
	if h != nil && h.isLanPeer.Load() && h.rawLossPct < 5.0 && (h.rttMs == 0 || h.rttMs < 25.0) {
		return mediaLanMaxShardPayload
	}
	return mediaMaxShardPayload
}

func (h *p2pMediaHost) maxShardPayloadBytes() int {
	if h == nil {
		return mediaMaxShardPayload
	}
	h.cfgMu.Lock()
	v := h.maxShardPayloadBytesLocked()
	h.cfgMu.Unlock()
	return v
}

func (h *p2pMediaHost) isCleanLanLocked() bool {
	return h != nil && h.isLanPeer.Load() &&
		h.rttMs > 0 && h.rttMs < 25.0 &&
		h.rawLossPct < 0.3 && h.effLossPct < 0.3
}

func computeDynamicTxQueueLimits(wireBps float64, rttMs float64, headIsIDR bool) (int, time.Duration) {
	return computeDynamicTxQueueLimitsForShard(wireBps, rttMs, headIsIDR, mediaMaxShardPayload)
}

func computeDynamicTxQueueLimitsForShard(wireBps float64, rttMs float64, headIsIDR bool, shardPayload int) (int, time.Duration) {
	if shardPayload <= 0 {
		shardPayload = mediaMaxShardPayload
	}
	maxBytes := clampFloat((wireBps/8.0)*0.20, 160*1024, 1800*1024)
	maxShards := int(maxBytes / float64(shardPayload))
	minShards := 240
	if shardPayload > mediaMaxShardPayload {
		minShards = 200
	}
	if maxShards < minShards {
		maxShards = minShards
	}
	rtt := rttMs
	if rtt < 0 {
		rtt = 0
	}
	var maxAge time.Duration
	if headIsIDR {
		maxAge = clampDuration(time.Duration(rtt*1.5+140.0)*time.Millisecond, 220*time.Millisecond, 340*time.Millisecond)
		if wireBps > 0 && wireBps < 6_000_000 {
			// Ensure a single low-bitrate high-res IDR finishes draining before trailing P-frames trigger overflow.
			minIdrDrain := clampDuration(time.Duration((720_000.0/wireBps)*1000.0)*time.Millisecond+80*time.Millisecond, 260*time.Millisecond, 420*time.Millisecond)
			if maxAge < minIdrDrain {
				maxAge = minIdrDrain
			}
		}
	} else {
		maxAge = clampDuration(time.Duration(rtt*1.2+120.0)*time.Millisecond, 150*time.Millisecond, 220*time.Millisecond)
	}
	return maxShards, maxAge
}

func computeIDRProtectAge(wireBps float64) time.Duration {
	if wireBps <= 0 {
		return 140 * time.Millisecond
	}
	return clampDuration(time.Duration((560_000.0/wireBps)*1000.0)*time.Millisecond, 120*time.Millisecond, 300*time.Millisecond)
}

// computeHeadIDRDrainAge returns the total elapsed-time budget from queuedAt needed for
// an in-flight head IDR of totalWireBytes to finish draining across wireBps.
// Using the frame's initial totalWireBytes (instead of remaining shards) keeps the budget
// constant throughout transmission so large IDRs do not falsely trip overflow mid-drain.
func computeHeadIDRDrainAge(totalWireBytes int, wireBps float64, rttMs float64) time.Duration {
	if totalWireBytes <= 0 || wireBps <= 0 {
		return 240 * time.Millisecond
	}
	emitMs := (float64(totalWireBytes) * 8.0 / wireBps) * 1000.0
	rttPadMs := clampFloat(rttMs*0.75, 15.0, 90.0)
	budgetMs := emitMs*1.25 + rttPadMs + 120.0
	return clampDuration(time.Duration(budgetMs)*time.Millisecond, 240*time.Millisecond, 2600*time.Millisecond)
}

// computeIDRProtectAgeForFrame returns how long a head IDR at txShards[0] should be
// protected from redundant IDR triggers and premature preemption while actively draining.
func computeIDRProtectAgeForFrame(totalWireBytes int, wireBps float64) time.Duration {
	base := computeIDRProtectAge(wireBps)
	if totalWireBytes <= 0 || wireBps <= 0 {
		return base
	}
	emitMs := (float64(totalWireBytes) * 8.0 / wireBps) * 1000.0
	return clampDuration(time.Duration(emitMs*1.25+100.0)*time.Millisecond, base, 2400*time.Millisecond)
}

func headIDRStatsLocked(txShards []queuedMediaShard) (headShards int, totalWireBytes int) {
	if len(txShards) == 0 || !txShards[0].isIDR {
		return 0, 0
	}
	headSeq := txShards[0].frameSeq
	recordedBytes := int(txShards[0].frameWireBytes)
	remWireBytes := 0
	for _, s := range txShards {
		if s.isIDR && s.frameSeq == headSeq {
			headShards++
			if recordedBytes <= 0 {
				remWireBytes += len(s.plain) + mediaHeaderBytes + mediaGCMTagBytes
			}
		} else {
			break
		}
	}
	if recordedBytes > 0 {
		return headShards, recordedBytes
	}
	return headShards, remWireBytes
}

func (h *p2pMediaHost) computeWireBpsLocked() float64 {
	floorBps := computeAdaptiveBitrateFloor(h.videoWidth, h.videoHeight, h.videoHevc, h.userMaxBps)
	videoBps := h.adaptiveBps
	if videoBps < floorBps {
		videoBps = floorBps
	}
	loss := h.rawLossPct / 100.0
	if loss < 0 {
		loss = 0
	}
	var wireBps float64
	if h.isLanPeer.Load() && h.rttMs > 0 && h.rttMs < 25.0 && h.rawLossPct < 1.0 && h.effLossPct < 1.0 {
		fecMult := 1.0
		if h.rawLossPct >= 0.3 || h.effLossPct >= 0.3 {
			fecMult = 1.0 + math.Min(loss*1.85+0.10, 0.50)
		}
		wireBps = float64(videoBps) * fecMult * 1.35
	} else {
		fecMult := 1.0 + math.Min(loss*1.85+0.15, 0.65)
		wireBps = float64(videoBps) * fecMult * 1.16
	}
	if wireBps < 1_000_000 {
		wireBps = 1_000_000
	}
	return wireBps
}

func (h *p2pMediaHost) RequestIDR() {
	if h == nil {
		return
	}
	h.triggerIDR(time.Now())
}

func (h *p2pMediaHost) triggerIDR(now time.Time) {
	h.cfgMu.Lock()
	wireBps := h.computeWireBpsLocked()
	rttMs := h.rttMs
	h.cfgMu.Unlock()

	cooldown := 240 * time.Millisecond
	if wireBps > 0 && wireBps < 6_000_000 {
		dyn := clampDuration(time.Duration((1_150_000.0/wireBps)*1000.0)*time.Millisecond, 240*time.Millisecond, 550*time.Millisecond)
		if dyn > cooldown {
			cooldown = dyn
		}
	}

	h.txMu.Lock()
	freshHeadIDR := false
	if headShards, headWireBytes := headIDRStatsLocked(h.txShards); headShards > 0 {
		protectAge := computeIDRProtectAgeForFrame(headWireBytes, wireBps)
		if now.Sub(h.txShards[0].queuedAt) < protectAge {
			if !h.droppingUntilIDR || (h.deferIDRAfterHeadDrain && h.txShards[0].frameSeq == h.keptHeadIDRSeq) {
				freshHeadIDR = true
			}
		}
	} else if !h.droppingUntilIDR && !h.lastIDRDrainedAt.IsZero() {
		// Suppress stale client IDR retries sent right before the final shard of a
		// just-drained IDR reached the client (within ~1 RTT + scheduling slack).
		postDrainGrace := clampDuration(time.Duration(rttMs+40.0)*time.Millisecond, 50*time.Millisecond, 180*time.Millisecond)
		if now.Sub(h.lastIDRDrainedAt) < postDrainGrace {
			freshHeadIDR = true
		}
	}
	h.txMu.Unlock()
	if freshHeadIDR {
		return
	}

	h.cfgMu.Lock()
	canReq := h.lastIDRAt.IsZero() || now.Sub(h.lastIDRAt) >= cooldown
	if canReq {
		h.lastIDRAt = now
	}
	h.cfgMu.Unlock()
	if canReq && h.onRequestIDR != nil {
		h.onRequestIDR()
	}
}

func normalizeMediaVideoDimensions(width, height int) (int, int) {
	portrait := height > width && width <= 2400
	minW, maxW := 640, 3840
	minH, maxH := 480, 2400
	if portrait {
		minW, maxW = 480, 2400
		minH, maxH = 640, 3840
	}
	w := (width &^ 1)
	h := (height &^ 1)
	if w < minW {
		w = minW
	} else if w > maxW {
		w = maxW
	}
	if h < minH {
		h = minH
	} else if h > maxH {
		h = maxH
	}
	const maxPixels = 3840 * 2400
	if portrait && w*h > maxPixels {
		h = (maxPixels / w) &^ 1
		if h < minH {
			h = minH
		} else if h > maxH {
			h = maxH
		}
	}
	return w, h
}

func (h *p2pMediaHost) SetVideoProfile(width, height, fps int, userMaxBps uint32, isHevc bool) {
	width, height = normalizeMediaVideoDimensions(width, height)
	if fps < 15 {
		fps = 15
	} else if fps > 120 {
		fps = 120
	}
	if userMaxBps < 500_000 {
		userMaxBps = 500_000
	} else if userMaxBps > 200_000_000 {
		userMaxBps = 200_000_000
	}

	h.cfgMu.Lock()
	h.videoWidth = width
	h.videoHeight = height
	h.videoFps = fps
	h.videoHevc = isHevc
	h.userMaxBps = userMaxBps
	h.softCeilingBps = 0
	h.softCeilingAt = time.Time{}
	h.lastRealGrowAt = time.Time{}
	if h.adaptiveBps > userMaxBps {
		h.adaptiveBps = userMaxBps
	}
	if !h.isLanPeer.Load() {
		h.txMu.Lock()
		noFramesYet := h.lastEnqueuedSeq == 0
		h.txMu.Unlock()
		if noFramesYet && h.adaptiveBps > 20_000_000 {
			h.adaptiveBps = 20_000_000
		}
	}
	sendBps := h.adaptiveBps
	h.lastSentBps = sendBps
	h.lastSentPace = 0
	h.cfgMu.Unlock()
	if h.onBitrateCap != nil {
		h.onBitrateCap(sendBps, 0)
	}
}

func (h *p2pMediaHost) SetUserMaxBps(bps uint32) {
	h.cfgMu.Lock()
	w, ht, f, hevc := h.videoWidth, h.videoHeight, h.videoFps, h.videoHevc
	h.cfgMu.Unlock()
	h.SetVideoProfile(w, ht, f, bps, hevc)
}

func (h *p2pMediaHost) EnqueueCursor(payload []byte) {
	seq := h.cursorSeq.Add(1)
	pkt := make([]byte, 5+len(payload))
	pkt[0] = mediaPktCursor
	binary.BigEndian.PutUint32(pkt[1:5], seq)
	copy(pkt[5:], payload)

	h.cfgMu.Lock()
	loss := h.rawLossPct
	h.cfgMu.Unlock()
	copies := 1
	if loss >= 9.0 {
		copies = 3
	} else if loss >= 2.0 {
		copies = 2
	}
	h.txMu.Lock()
	if !h.txClosed {
		isPosOnly := len(payload) >= 1 && (payload[0]&0x06) == 0
		if isPosOnly {
			// Replace queued older pure-position cursor updates so a burst drains only the latest pointer state.
			kept := h.txCtrl[:0]
			for _, p := range h.txCtrl {
				if len(p) >= 6 && p[0] == mediaPktCursor && (p[5]&0x06) == 0 {
					continue
				}
				kept = append(kept, p)
			}
			h.txCtrl = kept
		}
		for i := 0; i < copies; i++ {
			h.txCtrl = append(h.txCtrl, pkt)
		}
	}
	h.txMu.Unlock()
	select {
	case h.txNotifyCh <- struct{}{}:
	default:
	}
}

func adaptiveFECParity(k int, isIDR bool, groupCount int, rawLossPct float64) int {
	if k <= 0 {
		return 0
	}
	loss := rawLossPct / 100.0
	if loss < 0 {
		loss = 0
	} else if loss > 0.35 {
		loss = 0.35
	}
	var m int
	switch {
	case loss < 0.015:
		if k >= 10 {
			m = 2
		} else if k >= 1 || isIDR {
			m = 1
		}
		if isIDR {
			if groupCount >= 6 && m < 3 {
				m = 3
			} else if k >= 2 && m < 2 {
				m = 2
			}
		}
	case loss < 0.05:
		m = int(math.Ceil(float64(k) * 0.22))
		if k >= 3 && m < 2 {
			m = 2
		} else if m < 1 {
			m = 1
		}
		if isIDR {
			if k >= 8 {
				m += 2
			} else {
				m++
			}
		}
	default:
		ratio := loss*1.90 + 0.14
		if ratio > 0.60 {
			ratio = 0.60
		}
		m = int(math.Ceil(float64(k) * ratio))
		if loss >= 0.14 && k >= 4 && m < 4 {
			m = 4
		} else if loss >= 0.06 && k >= 3 && m < 3 {
			m = 3
		} else if k >= 2 && m < 2 {
			m = 2
		}
		if !isIDR && m > k+2 {
			m = k + 2
		}
		if isIDR {
			if k >= 8 {
				m += 2
			} else {
				m++
			}
		}
	}
	if m > rsMaxParityShards {
		m = rsMaxParityShards
	}
	return m
}

func adaptiveFECParityForPath(k int, isIDR bool, groupCount int, rawLossPct, effLossPct, rttMs float64, isLanPeer bool) int {
	if k <= 0 {
		return 0
	}
	if isLanPeer && rttMs > 0 && rttMs < 25.0 && rawLossPct < 0.3 && effLossPct < 0.3 {
		if isIDR && k >= 6 {
			return 1
		}
		return 0
	}
	if !isLanPeer {
		m := adaptiveFECParity(k, isIDR, groupCount, rawLossPct)
		effectiveLoss := math.Max(rawLossPct, effLossPct)
		if (effectiveLoss >= 4.0 || rttMs >= 80.0 && rawLossPct >= 1.5) && k <= 2 && m < 2 {
			m = 2
		}
		return m
	}
	return adaptiveFECParity(k, isIDR, groupCount, rawLossPct)
}

func (h *p2pMediaHost) EnqueueVideoFrame(payload []byte) {
	if len(payload) < 13 {
		return
	}
	flags := payload[0]
	isIDR := (flags & streamVideoFlagIDR) != 0
	ptsUs := binary.BigEndian.Uint64(payload[1:9])
	frameSeq := binary.BigEndian.Uint32(payload[9:13])
	rawFrame := payload[13:]
	if len(rawFrame) == 0 {
		return
	}

	now := time.Now()
	if !isIDR {
		h.txMu.Lock()
		dropping := h.droppingUntilIDR && !h.txClosed
		if dropping && frameSeq > h.droppedUntilSeq {
			h.droppedUntilSeq = frameSeq
		}
		h.txMu.Unlock()
		if dropping {
			h.triggerIDR(now)
			return
		}
	}

	h.cfgMu.Lock()
	loss := h.rawLossPct
	effLoss := h.effLossPct
	wireBps := h.computeWireBpsLocked()
	rttMs := h.rttMs
	shardPayload := h.maxShardPayloadBytesLocked()
	cleanUserLowRate := !isIDR &&
		h.userMaxBps > 0 &&
		h.adaptiveBps <= 4_500_000 &&
		h.adaptiveBps >= (h.userMaxBps*95)/100 &&
		h.softCeilingBps == 0 &&
		h.rawLossPct < 1.0 &&
		h.effLossPct < 1.0 &&
		h.owdDeltaMs < 20.0
	h.cfgMu.Unlock()

	maxKForUint16 := 65535 / shardPayload
	if maxKForUint16 > rsMaxDataShards {
		maxKForUint16 = rsMaxDataShards
	}
	kMax := mediaDefaultKMax
	if kMax > maxKForUint16 {
		kMax = maxKForUint16
	}
	if len(rawFrame) > 200*kMax*shardPayload {
		kMax = maxKForUint16
	}
	groupMaxBytes := kMax * shardPayload
	groupCount := (len(rawFrame) + groupMaxBytes - 1) / groupMaxBytes
	if groupCount > 255 {
		return
	}

	sendMs := uint32(now.Sub(h.startedAt).Milliseconds())
	var outPkts []queuedMediaShard
	lanPeer := h.isLanPeer.Load()

	for gIdx := 0; gIdx < groupCount; gIdx++ {
		start := gIdx * groupMaxBytes
		end := start + groupMaxBytes
		if end > len(rawFrame) {
			end = len(rawFrame)
		}
		gSlice := rawFrame[start:end]
		k := (len(gSlice) + shardPayload - 1) / shardPayload
		shardSize := (len(gSlice) + k - 1) / k
		if shardSize < 1 {
			shardSize = 1
		}

		dataShards := make([][]byte, k)
		for j := 0; j < k; j++ {
			s := make([]byte, shardSize)
			lo := j * shardSize
			hi := lo + shardSize
			if lo < len(gSlice) {
				if hi > len(gSlice) {
					hi = len(gSlice)
				}
				copy(s, gSlice[lo:hi])
			}
			dataShards[j] = s
		}

		m := adaptiveFECParityForPath(k, isIDR, groupCount, loss, effLoss, rttMs, lanPeer)
		var parity [][]byte
		if m > 0 {
			var err error
			parity, err = encodeRSParity(dataShards, m)
			if err != nil {
				m = 0
				parity = nil
			}
		}

		grpKey := (uint64(frameSeq) << 8) | uint64(gIdx)
		h.storeFECGroup(&sentFECGroup{
			key:        grpKey,
			frameSeq:   frameSeq,
			groupIdx:   uint8(gIdx),
			groupCount: uint8(groupCount),
			flags:      flags,
			ptsUs:      ptsUs,
			k:          k,
			shardSize:  shardSize,
			origLen:    uint16(len(gSlice)),
			dataShards: dataShards,
			paritySent: m,
			createdAt:  now,
		})

		for sIdx := 0; sIdx < k+m; sIdx++ {
			var body []byte
			if sIdx < k {
				body = dataShards[sIdx]
			} else {
				body = parity[sIdx-k]
			}
			plain := encodeMediaVideoShard(
				frameSeq, ptsUs, flags,
				uint8(gIdx), uint8(groupCount), uint8(k), uint8(m), uint8(sIdx),
				uint16(len(gSlice)), sendMs, body,
			)
			outPkts = append(outPkts, queuedMediaShard{
				frameSeq: frameSeq,
				isIDR:    isIDR,
				queuedAt: now,
				plain:    plain,
			})
		}
	}

	if isIDR && len(outPkts) > 0 {
		var totalWireBytes uint32
		for _, p := range outPkts {
			totalWireBytes += uint32(len(p.plain) + mediaHeaderBytes + mediaGCMTagBytes)
		}
		for i := range outPkts {
			outPkts[i].frameWireBytes = totalWireBytes
		}
	}

	h.perfMu.Lock()
	h.perfFrames++
	if isIDR {
		h.perfIDRs++
	}
	h.perfBytes += int64(len(payload))
	h.perfMu.Unlock()

	var needIDRAfterOverflow bool
	var preemptedInFlightIDR bool
	var purgeBeforeSeq, purgeRangeAfter, purgeRangeUntil uint32
	h.txMu.Lock()
	if !h.txClosed {
		if frameSeq > h.lastEnqueuedSeq {
			h.lastEnqueuedSeq = frameSeq
		}
		if isIDR {
			maxShards, _ := computeDynamicTxQueueLimitsForShard(wireBps, rttMs, true, shardPayload)
			headShards, headWireBytes := headIDRStatsLocked(h.txShards)
			headProtectAge := computeIDRProtectAgeForFrame(headWireBytes, wireBps)
			headFresh := !h.droppingUntilIDR && headShards > 0 && now.Sub(h.txShards[0].queuedAt) <= headProtectAge
			// Never truncate a fresh in-flight IDR that is already within maxShards of completing
			// (or whose combined queue fits in maxShards); only preempt if stale, broken, or barely started.
			shouldPreempt := !headFresh || (headShards > maxShards && len(h.txShards)+len(outPkts) > maxShards)
			h.droppingUntilIDR = false
			h.deferIDRAfterHeadDrain = false
			h.keptHeadIDRSeq = 0
			if shouldPreempt {
				if headShards > 0 {
					preemptedInFlightIDR = true
				}
				// Preempt broken delta queues or stale IDRs without truncating a fresh in-flight IDR.
				h.txShards = h.txShards[:0]
				keptRetx := h.txRetransmit[:0]
				for _, rs := range h.txRetransmit {
					if rs.frameSeq >= frameSeq {
						keptRetx = append(keptRetx, rs)
					}
				}
				h.txRetransmit = keptRetx
				if frameSeq > h.discardedBeforeSeq {
					h.discardedBeforeSeq = frameSeq
				}
				purgeBeforeSeq = frameSeq
			} else if headShards < len(h.txShards) {
				// Preserve the fresh in-flight head IDR, but drop superseded intervening P-frames before appending the new IDR.
				headSeq := h.txShards[0].frameSeq
				h.txShards = h.txShards[:headShards]
				keptRetx := h.txRetransmit[:0]
				for _, rs := range h.txRetransmit {
					if rs.frameSeq <= headSeq || rs.frameSeq >= frameSeq {
						keptRetx = append(keptRetx, rs)
					}
				}
				h.txRetransmit = keptRetx
				if frameSeq > headSeq+1 {
					purgeRangeAfter = headSeq
					purgeRangeUntil = frameSeq - 1
				}
			}
			h.txShards = append(h.txShards, outPkts...)
		} else {
			headIDRShards, headIDRWireBytes := headIDRStatsLocked(h.txShards)
			headIsIDR := headIDRShards > 0
			deltaQueuedShards := len(h.txShards) - headIDRShards
			maxShards, maxAge := computeDynamicTxQueueLimitsForShard(wireBps, rttMs, headIsIDR, shardPayload)
			if headIsIDR && wireBps > 0 {
				idrDrain := computeHeadIDRDrainAge(headIDRWireBytes, wireBps, rttMs)
				if idrDrain > maxAge {
					maxAge = idrDrain
				}
			}
			if cleanUserLowRate && !headIsIDR {
				maxAge += 110 * time.Millisecond
				if maxAge > 320*time.Millisecond {
					maxAge = 320 * time.Millisecond
				}
			}
			effectiveQueuedAt := time.Time{}
			if len(h.txShards) > 0 {
				effectiveQueuedAt = h.txShards[0].queuedAt
				if !headIsIDR && !h.lastIDRDrainedAt.IsZero() && h.lastIDRDrainedAt.After(effectiveQueuedAt) {
					effectiveQueuedAt = h.lastIDRDrainedAt
				}
			}
			overloaded := len(h.txShards) > 0 && (deltaQueuedShards+len(outPkts) > maxShards || now.Sub(effectiveQueuedAt) > maxAge)
			if overloaded {
				// Never drop an isolated middle P-frame while continuing to emit later dependent P-frames:
				// keep only an in-flight head IDR (if any), flush broken delta tail, and recover with IDR.
				keptIDR := uint32(0)
				if h.txShards[0].isIDR {
					keptIDR = h.txShards[0].frameSeq
					kept := h.txShards[:0]
					for _, s := range h.txShards {
						if s.isIDR && s.frameSeq == keptIDR {
							kept = append(kept, s)
						} else {
							break
						}
					}
					h.txShards = kept
				} else {
					h.txShards = h.txShards[:0]
				}
				h.keptHeadIDRSeq = keptIDR
				h.droppingUntilIDR = true
				// When an oversized head IDR (larger than the dynamic queue byte budget) is still
				// actively draining within its protection window, let it finish reaching the client
				// before requesting the next recovery IDR instead of self-preempting in a storm.
				headProtectAge := computeIDRProtectAgeForFrame(headIDRWireBytes, wireBps)
				deferIDR := keptIDR != 0 &&
					len(h.txShards) > 0 &&
					headIDRWireBytes > maxShards*shardPayload &&
					now.Sub(h.txShards[0].queuedAt) < headProtectAge
				h.deferIDRAfterHeadDrain = deferIDR
				if frameSeq > h.droppedUntilSeq {
					h.droppedUntilSeq = frameSeq
				}
				keptRetx := h.txRetransmit[:0]
				for _, rs := range h.txRetransmit {
					if rs.frameSeq <= keptIDR || rs.frameSeq > frameSeq {
						keptRetx = append(keptRetx, rs)
					}
				}
				h.txRetransmit = keptRetx
				purgeRangeAfter = keptIDR
				purgeRangeUntil = frameSeq
				needIDRAfterOverflow = !deferIDR
			} else {
				h.txShards = append(h.txShards, outPkts...)
			}
		}
	}
	h.txMu.Unlock()
	if preemptedInFlightIDR {
		h.perfMu.Lock()
		h.perfPreempts++
		h.perfMu.Unlock()
	}
	if purgeBeforeSeq > 0 || purgeRangeUntil > 0 {
		h.purgeNackGroups(purgeBeforeSeq, purgeRangeAfter, purgeRangeUntil)
	}
	if needIDRAfterOverflow {
		h.triggerIDR(now)
	}
	select {
	case h.txNotifyCh <- struct{}{}:
	default:
	}
}

func (h *p2pMediaHost) purgeNackGroups(purgeBeforeSeq, purgeRangeAfter, purgeRangeUntil uint32) {
	if purgeBeforeSeq == 0 && purgeRangeUntil == 0 {
		return
	}
	h.nackMu.Lock()
	defer h.nackMu.Unlock()
	kept := h.nackOrder[:0]
	for _, k := range h.nackOrder {
		grp := h.nackMap[k]
		if grp == nil {
			continue
		}
		drop := (purgeBeforeSeq > 0 && grp.frameSeq < purgeBeforeSeq) ||
			(purgeRangeUntil > 0 && grp.frameSeq > purgeRangeAfter && grp.frameSeq <= purgeRangeUntil)
		if drop {
			delete(h.nackMap, k)
			continue
		}
		kept = append(kept, k)
	}
	h.nackOrder = kept
}

func (h *p2pMediaHost) storeFECGroup(grp *sentFECGroup) {
	h.nackMu.Lock()
	defer h.nackMu.Unlock()
	h.nackMap[grp.key] = grp
	h.nackOrder = append(h.nackOrder, grp.key)

	now := grp.createdAt
	pruneIdx := 0
	for pruneIdx < len(h.nackOrder) {
		oldest := h.nackMap[h.nackOrder[pruneIdx]]
		if len(h.nackOrder)-pruneIdx <= mediaMaxRetransmit {
			ttl := mediaRetransmitTTL
			if oldest != nil && (oldest.flags&streamVideoFlagIDR) != 0 {
				ttl = mediaIDRRetransmitTTL
			}
			if oldest != nil && now.Sub(oldest.createdAt) <= ttl {
				break
			}
		}
		if oldest != nil && oldest.frameSeq > h.evictedMaxFrameSeq {
			h.evictedMaxFrameSeq = oldest.frameSeq
		}
		delete(h.nackMap, h.nackOrder[pruneIdx])
		pruneIdx++
	}
	if pruneIdx > 0 {
		h.nackOrder = append([]uint64(nil), h.nackOrder[pruneIdx:]...)
	}
}

func (h *p2pMediaHost) txLoop() {
	lastTokenAt := time.Now()
	tokensBytes := 16.0 * 1024.0
	retxBurst := 0
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-h.txNotifyCh:
		}

		for {
			if h.ctx.Err() != nil {
				return
			}

			var plain []byte
			var pacingMult float64
			var triggerAfterDrain bool
			nowPick := time.Now()
			h.txMu.Lock()
			if len(h.txCtrl) > 0 {
				plain = h.txCtrl[0]
				h.txCtrl = h.txCtrl[1:]
				pacingMult = 0
			} else if len(h.txRetransmit) > 0 && !(len(h.txShards) > 0 && retxBurst >= 3 && nowPick.Sub(h.txShards[0].queuedAt) >= 20*time.Millisecond) {
				plain = h.txRetransmit[0].plain
				h.txRetransmit = h.txRetransmit[1:]
				pacingMult = 1.15
				retxBurst++
			} else if len(h.txShards) > 0 {
				popped := h.txShards[0]
				plain = popped.plain
				h.txShards = h.txShards[1:]
				if popped.isIDR && (len(h.txShards) == 0 || !h.txShards[0].isIDR || h.txShards[0].frameSeq != popped.frameSeq) {
					h.lastIDRDrainedAt = nowPick
					if h.deferIDRAfterHeadDrain && popped.frameSeq == h.keptHeadIDRSeq {
						h.deferIDRAfterHeadDrain = false
						triggerAfterDrain = true
					}
				}
				pacingMult = 1.0
				retxBurst = 0
			} else if len(h.txRetransmit) > 0 {
				plain = h.txRetransmit[0].plain
				h.txRetransmit = h.txRetransmit[1:]
				pacingMult = 1.15
				retxBurst++
			}
			h.txMu.Unlock()

			if plain == nil {
				break
			}

			now := time.Now()
			if pacingMult > 0 {
				h.cfgMu.Lock()
				wireBps := h.computeWireBpsLocked() * pacingMult
				cleanLanPace := h.isLanPeer.Load() && h.rttMs > 0 && h.rttMs < 25.0 && h.rawLossPct < 1.0 && h.owdDeltaMs < 20.0
				cleanWanBurst := !cleanLanPace &&
					h.rawLossPct < 1.0 &&
					h.effLossPct < 1.0 &&
					h.owdDeltaMs < 20.0 &&
					h.softCeilingBps == 0
				h.cfgMu.Unlock()
				dt := now.Sub(lastTokenAt).Seconds()
				lastTokenAt = now
				maxBurst := math.Max(8.0*1024.0, math.Min(24.0*1024.0, (wireBps/8.0)*0.016))
				if cleanLanPace {
					maxBurst = math.Max(16.0*1024.0, math.Min(64.0*1024.0, (wireBps/8.0)*0.016))
				} else if cleanWanBurst {
					maxBurst = math.Max(24.0*1024.0, math.Min(36.0*1024.0, (wireBps/8.0)*0.024))
				}
				if dt > 0 {
					tokensBytes += dt * (wireBps / 8.0)
					if tokensBytes > maxBurst {
						tokensBytes = maxBurst
					}
				}
				needBytes := float64(len(plain) + mediaHeaderBytes + mediaGCMTagBytes)
				if tokensBytes < needBytes {
					wait := time.Duration((needBytes - tokensBytes) / (wireBps / 8.0) * float64(time.Second))
					shouldWait := true
					if cleanLanPace {
						if wait < 500*time.Microsecond && tokensBytes >= -2.0*needBytes {
							shouldWait = false
						} else if wait < 500*time.Microsecond {
							wait = 500 * time.Microsecond
						}
					} else if wait < 2*time.Millisecond {
						wait = 2 * time.Millisecond
					}
					if shouldWait {
						t := time.NewTimer(wait)
						select {
						case <-h.ctx.Done():
							t.Stop()
							return
						case <-t.C:
						}
						now = time.Now()
						dt2 := now.Sub(lastTokenAt).Seconds()
						lastTokenAt = now
						if dt2 > 0 {
							tokensBytes += dt2 * (wireBps / 8.0)
							if tokensBytes > maxBurst {
								tokensBytes = maxBurst
							}
						}
					}
				}
				tokensBytes -= needBytes
			}

			if len(plain) >= mediaVideoShardHdrBytes && plain[0] == mediaPktVideoShard {
				binary.BigEndian.PutUint32(plain[21:25], uint32(now.Sub(h.startedAt).Milliseconds()))
			}
			_, wire := h.cipher.Seal(plain)
			h.peerMu.RLock()
			dst := h.peerAddr
			h.peerMu.RUnlock()
			if dst != nil && h.mux.SendRawAddr(wire, dst) == nil {
				h.bytesSent.Add(uint64(len(wire)))
			}
			if triggerAfterDrain {
				h.triggerIDR(time.Now())
			}
		}
	}
}

func (h *p2pMediaHost) handleHostPlainPacket(plain []byte, pendingMove []byte, hasPendingMove bool) ([]byte, bool) {
	switch plain[0] {
	case mediaPktFeedback:
		h.handleFeedback(plain)
	case mediaPktInputMove:
		if len(plain) >= 9 {
			seq := binary.BigEndian.Uint32(plain[1:5])
			h.inMu.Lock()
			newer := seq > h.lastMoveSeq
			if newer {
				h.lastMoveSeq = seq
			}
			h.inMu.Unlock()
			if newer && h.onInputMove != nil {
				pendingMove = append(pendingMove[:0], plain[5:9]...)
				hasPendingMove = true
			}
		}
	case mediaPktInputDiscrete:
		if hasPendingMove && h.onInputMove != nil {
			h.onInputMove(pendingMove)
			hasPendingMove = false
		}
		h.handleDiscreteBatch(plain)
	}
	return pendingMove, hasPendingMove
}

func (h *p2pMediaHost) rxLoop() {
	scratch := make([]byte, 4096)
	pendingMove := make([]byte, 0, 4)
	for {
		select {
		case <-h.ctx.Done():
			return
		case raw, ok := <-h.rxCh:
			if !ok {
				return
			}
			_, plain, ok := h.cipher.Open(raw.data, scratch)
			if !ok || len(plain) < 1 {
				continue
			}
			h.lastRxUnixNs.Store(time.Now().UnixNano())
			h.bytesRecv.Add(uint64(len(raw.data)))
			if incomingAddr := raw.peerNetAddr(); incomingAddr != nil {
				h.peerMu.RLock()
				cur := h.peerAddr
				same := mediaPeerAddrEqual(cur, incomingAddr)
				h.peerMu.RUnlock()
				if !same {
					isRelayPath := h.isRelay.Load() || raw.relaySlot > 0
					h.peerMu.Lock()
					h.peerAddr = cloneMediaPeerAddr(incomingAddr)
					h.peerMu.Unlock()
					h.isLanPeer.Store(isMediaLANPeer(incomingAddr, isRelayPath))
				}
			}

			var hasPendingMove bool
			pendingMove, hasPendingMove = h.handleHostPlainPacket(plain, pendingMove, false)
			for drained := 0; drained < 64; drained++ {
				select {
				case raw2, ok2 := <-h.rxCh:
					if !ok2 {
						return
					}
					_, plain2, okD := h.cipher.Open(raw2.data, scratch)
					if !okD || len(plain2) < 1 {
						continue
					}
					h.lastRxUnixNs.Store(time.Now().UnixNano())
					h.bytesRecv.Add(uint64(len(raw2.data)))
					pendingMove, hasPendingMove = h.handleHostPlainPacket(plain2, pendingMove, hasPendingMove)
				default:
					drained = 64
				}
			}
			if hasPendingMove && h.onInputMove != nil {
				h.onInputMove(pendingMove)
			}
		}
	}
}

func (h *p2pMediaHost) handleDiscreteBatch(plain []byte) {
	if len(plain) < 6 {
		return
	}
	baseSeq := binary.BigEndian.Uint32(plain[1:5])
	cnt := int(plain[5])
	off := 6
	var ackSeq uint32
	for i := 0; i < cnt && off+2 <= len(plain); i++ {
		msgType := plain[off]
		pLen := int(plain[off+1])
		off += 2
		if off+pLen > len(plain) {
			break
		}
		evPayload := plain[off : off+pLen]
		off += pLen

		evSeq := baseSeq + uint32(i)
		h.inMu.Lock()
		apply := evSeq > h.lastDiscSeq
		if apply {
			h.lastDiscSeq = evSeq
		}
		ackSeq = h.lastDiscSeq
		h.inMu.Unlock()
		if apply && h.onDiscreteInput != nil {
			h.onDiscreteInput(msgType, evPayload)
		}
	}
	if ackSeq > 0 {
		ackPkt := make([]byte, 5)
		ackPkt[0] = mediaPktInputAck
		binary.BigEndian.PutUint32(ackPkt[1:5], ackSeq)
		h.txMu.Lock()
		if !h.txClosed {
			h.txCtrl = append(h.txCtrl, ackPkt)
		}
		h.txMu.Unlock()
		select {
		case h.txNotifyCh <- struct{}{}:
		default:
		}
	}
}

func (h *p2pMediaHost) sampleTxWireBpsLocked(now time.Time) float64 {
	sent := h.bytesSent.Load()
	if h.txSampleAt.IsZero() {
		h.txSampleAt = now
		h.txSampleBytes = sent
		return h.txWireBps
	}
	dt := now.Sub(h.txSampleAt).Seconds()
	if dt >= 0.45 {
		var inst float64
		if sent >= h.txSampleBytes {
			inst = float64(sent-h.txSampleBytes) * 8.0 / dt
		}
		if h.txWireBps <= 0 {
			h.txWireBps = inst
		} else {
			h.txWireBps = h.txWireBps*0.55 + inst*0.45
		}
		h.txSampleAt = now
		h.txSampleBytes = sent
	}
	return h.txWireBps
}

func (h *p2pMediaHost) handleFeedback(plain []byte) {
	if len(plain) < 29 {
		return
	}
	echoSendMs := binary.BigEndian.Uint32(plain[1:5])
	echoDelayMs := binary.BigEndian.Uint16(plain[5:7])
	owdDeltaMs := float64(int32(binary.BigEndian.Uint32(plain[7:11]))) / 10.0
	rawLossPct := float64(binary.BigEndian.Uint16(plain[15:17])) / 100.0
	effLossPct := float64(binary.BigEndian.Uint16(plain[17:19])) / 100.0
	fbFlags := plain[27]
	nackCnt := int(plain[28])

	now := time.Now()
	nowMs := uint32(now.Sub(h.startedAt).Milliseconds())
	var rttSample float64
	if echoSendMs > 0 && nowMs >= echoSendMs {
		rawRtt := int64(nowMs-echoSendMs) - int64(echoDelayMs)
		if rawRtt >= 1 && rawRtt <= 5000 {
			rttSample = float64(rawRtt)
		}
	}

	if (fbFlags & mediaFeedbackFlagIDR) != 0 {
		h.triggerIDR(now)
	}

	if nackCnt > 0 && 29+nackCnt*10 <= len(plain) {
		h.processNacks(plain[29:], nackCnt, now)
	}

	h.txMu.Lock()
	qShards := len(h.txShards)
	var oldestAgeMs int64
	headIsIDR := qShards > 0 && h.txShards[0].isIDR
	if qShards > 0 {
		oldestAt := h.txShards[0].queuedAt
		if !headIsIDR && !h.lastIDRDrainedAt.IsZero() && h.lastIDRDrainedAt.After(oldestAt) {
			oldestAt = h.lastIDRDrainedAt
		}
		oldestAgeMs = now.Sub(oldestAt).Milliseconds()
		if oldestAgeMs < 0 {
			oldestAgeMs = 0
		}
	}
	liveStream := h.lastEnqueuedSeq > 0
	h.txMu.Unlock()

	h.cfgMu.Lock()
	if rttSample > 0 {
		if h.rttMs == 0 {
			h.rttMs = rttSample
			h.minRttMs = rttSample
		} else {
			diff := math.Abs(rttSample - h.rttMs)
			h.jitterMs = h.jitterMs*0.875 + diff*0.125
			h.rttMs = h.rttMs*0.85 + rttSample*0.15
			if rttSample < h.minRttMs {
				h.minRttMs = rttSample
			}
		}
	}
	h.rawLossPct = h.rawLossPct*0.60 + rawLossPct*0.40
	h.effLossPct = h.effLossPct*0.50 + effLossPct*0.50
	h.owdDeltaMs = owdDeltaMs

	floorBps := computeAdaptiveBitrateFloor(h.videoWidth, h.videoHeight, h.videoHevc, h.userMaxBps)
	ceiling := h.userMaxBps
	if h.softCeilingBps > 0 && h.softCeilingBps < ceiling {
		calmLink := h.owdDeltaMs < 22.0 && h.effLossPct < 1.5 && h.rawLossPct < 2.0
		holdDur := 5 * time.Second
		if calmLink {
			holdDur = 2 * time.Second
		}
		if now.Sub(h.softCeilingAt) < holdDur {
			ceiling = h.softCeilingBps
		} else {
			growStep := h.softCeilingBps / 8
			minStep := uint32(500_000)
			if calmLink {
				growStep = h.softCeilingBps / 4
				minStep = 1_500_000
			}
			if growStep < minStep {
				growStep = minStep
			}
			nextSC := uint64(h.softCeilingBps) + uint64(growStep)
			if nextSC >= uint64(h.userMaxBps) {
				h.softCeilingBps = 0
			} else {
				h.softCeilingBps = uint32(nextSC)
				ceiling = h.softCeilingBps
			}
			h.softCeilingAt = now
		}
	}
	if ceiling < floorBps {
		ceiling = floorBps
	}

	// Non-loss-collapsing GCC-style rate control: ignore raw pre-FEC random UDP loss when
	// queueing delay (owdDeltaMs) is healthy and post-FEC effective loss stays low.
	if rttSample > 0 && h.owdDeltaMs < 14.0 && h.rttMs > h.minRttMs && h.minRttMs >= 10.0 && qShards <= 2 {
		h.minRttMs = h.minRttMs*0.996 + h.rttMs*0.004
	}
	txWire := h.sampleTxWireBpsLocked(now)
	lowUtil := liveStream && h.bytesSent.Load() > 0 && txWire > 0 && txWire < float64(h.adaptiveBps)*0.42 && qShards <= 3
	owdThresh := clampFloat(26.0+h.jitterMs*1.1, 26.0, 68.0)
	rttThreshMult, rttPadMs := 1.85, 25.0
	if h.owdDeltaMs < 16.0 {
		rttThreshMult = 2.45
		rttPadMs = 50.0
	}
	rttInflated := h.minRttMs >= 10.0 && h.rttMs > h.minRttMs*rttThreshMult+math.Max(rttPadMs, h.jitterMs*2.4)
	rawDelayCongestion := h.owdDeltaMs > owdThresh || rttInflated
	delayCongestion := rawDelayCongestion
	if rawDelayCongestion && lowUtil {
		if h.lowUtilCongSince.IsZero() {
			h.lowUtilCongSince = now
		}
		h.lowUtilCongStreak++
		if h.lowUtilCongStreak < 4 || now.Sub(h.lowUtilCongSince) < 600*time.Millisecond {
			delayCongestion = false
		}
	} else if !rawDelayCongestion {
		h.lowUtilCongStreak = 0
		h.lowUtilCongSince = time.Time{}
	}
	effLossCongestion := !delayCongestion && h.effLossPct >= 10.0 && (h.rawLossPct >= 3.0 || h.effLossPct >= 16.0)

	var notifyCap bool
	var nextCap uint32
	var nextPace uint16
	capChanged := false

	cleanLan := h.isCleanLanLocked()
	growInterval := 400 * time.Millisecond
	if cleanLan {
		growInterval = 250 * time.Millisecond
	}

	if delayCongestion {
		if h.lastCutAt.IsZero() || now.Sub(h.lastCutAt) >= 350*time.Millisecond {
			severe := h.owdDeltaMs > owdThresh+35.0
			cutNum := uint32(82)
			if severe {
				cutNum = 74
			}
			cut := uint32((uint64(h.adaptiveBps) * uint64(cutNum)) / 100)
			if cut < floorBps {
				cut = floorBps
			}
			if ceiling < cut {
				cut = ceiling
			}
			if !lowUtil && !h.lastRealGrowAt.IsZero() && now.Sub(h.lastRealGrowAt) < 2500*time.Millisecond {
				sc := uint32((uint64(h.adaptiveBps) * 90) / 100)
				if sc < floorBps {
					sc = floorBps
				}
				h.softCeilingBps = sc
				h.softCeilingAt = now
			}
			h.adaptiveBps = cut
			h.lastCutAt = now
			h.lastGrowAt = now
			if h.lastSentBps == 0 || absDiffU32(cut, h.lastSentBps) >= h.lastSentBps/12 || cut == floorBps {
				capChanged = true
			}
		}
	} else if effLossCongestion {
		if h.lastCutAt.IsZero() || now.Sub(h.lastCutAt) >= 800*time.Millisecond {
			cut := uint32((uint64(h.adaptiveBps) * 90) / 100)
			if cut < floorBps {
				cut = floorBps
			}
			if ceiling < cut {
				cut = ceiling
			}
			h.adaptiveBps = cut
			h.lastCutAt = now
			h.lastGrowAt = now
			if h.lastSentBps == 0 || absDiffU32(cut, h.lastSentBps) >= h.lastSentBps/12 || cut == floorBps {
				capChanged = true
			}
		}
	} else if h.adaptiveBps < ceiling && h.owdDeltaMs < owdThresh*0.75 && h.effLossPct < 3.5 &&
		oldestAgeMs < 65 && now.Sub(h.lastGrowAt) >= growInterval {
		pct := uint32(18)
		minStep := uint32(350_000)
		maxStep := uint32(2_500_000)
		if h.rawLossPct >= 5.0 {
			pct = 12
			minStep = 300_000
			maxStep = 1_500_000
		} else if cleanLan {
			pct = 25
			minStep = 500_000
			maxStep = 5_000_000
		}
		step := uint32((uint64(h.adaptiveBps) * uint64(pct)) / 100)
		if step < minStep {
			step = minStep
		} else if step > maxStep {
			step = maxStep
		}
		grow64 := uint64(h.adaptiveBps) + uint64(step)
		if grow64 > uint64(ceiling) {
			grow64 = uint64(ceiling)
		}
		grow := uint32(grow64)
		h.adaptiveBps = grow
		h.lastGrowAt = now
		h.lastRealGrowAt = now
		if h.lastSentBps == 0 || absDiffU32(grow, h.lastSentBps) >= h.lastSentBps/12 || grow == ceiling {
			capChanged = true
		}
	}

	wireBps := h.computeWireBpsLocked()
	maxQShards, _ := computeDynamicTxQueueLimitsForShard(wireBps, h.rttMs, headIsIDR, h.maxShardPayloadBytesLocked())
	wantPace := computeAdaptivePaceMs(
		h.videoWidth, h.videoHeight, h.videoFps, h.videoHevc,
		h.userMaxBps, h.adaptiveBps, h.owdDeltaMs, oldestAgeMs, qShards, maxQShards,
	)
	paceDiff := int(wantPace) - int(h.lastSentPace)
	if paceDiff < 0 {
		paceDiff = -paceDiff
	}
	paceChanged := wantPace != h.lastSentPace && (wantPace == 0 || h.lastSentPace == 0 || paceDiff >= 4)

	if capChanged || paceChanged {
		h.lastSentBps = h.adaptiveBps
		h.lastSentPace = wantPace
		nextCap = h.adaptiveBps
		nextPace = wantPace
		notifyCap = true
	}
	h.cfgMu.Unlock()

	if notifyCap && h.onBitrateCap != nil {
		h.onBitrateCap(nextCap, nextPace)
	}
}

func (h *p2pMediaHost) processNacks(buf []byte, count int, now time.Time) {
	h.cfgMu.Lock()
	minCooldownMs := 16.0
	rttMult := 0.5
	if h.isLanPeer.Load() && h.rttMs > 0 && h.rttMs < 20.0 {
		minCooldownMs = 8.0
		rttMult = 0.75
	}
	cooldown := time.Duration(math.Max(minCooldownMs, h.rttMs*rttMult)) * time.Millisecond
	rawLoss := h.rawLossPct
	h.cfgMu.Unlock()

	h.txMu.Lock()
	droppedSeq := h.droppedUntilSeq
	keptIDRSeq := h.keptHeadIDRSeq
	discardedBefore := h.discardedBeforeSeq
	droppingNow := h.droppingUntilIDR
	existingRetx := len(h.txRetransmit)
	var queuedGroups map[uint64]bool
	var queuedMasks map[uint64]uint32
	if len(h.txShards) > 0 {
		for _, qs := range h.txShards {
			if len(qs.plain) > 20 {
				grpKey := (uint64(qs.frameSeq) << 8) | uint64(qs.plain[14])
				if queuedGroups == nil {
					queuedGroups = make(map[uint64]bool, 8)
					queuedMasks = make(map[uint64]uint32, 8)
				}
				queuedGroups[grpKey] = true
				sIdx := qs.plain[18]
				if sIdx < 32 {
					queuedMasks[grpKey] |= uint32(1) << sIdx
				}
			}
		}
	}
	h.txMu.Unlock()

	var retransmitBatch []queuedMediaShard
	nackHandled := 0
	needFastIDR := false
	sendMs := uint32(now.Sub(h.startedAt).Milliseconds())

	h.nackMu.Lock()
	for i := 0; i < count && (i*10+10) <= len(buf); i++ {
		off := i * 10
		fSeq := binary.BigEndian.Uint32(buf[off : off+4])
		gIdx := buf[off+4]
		need := int(buf[off+5])
		bitmap := binary.BigEndian.Uint32(buf[off+6 : off+10])
		if need <= 0 {
			continue
		}
		fullGroup := bitmap == ^uint32(0)
		groupEnd := gIdx + 1

		for curIdx := gIdx; curIdx < groupEnd; curIdx++ {
			if discardedBefore > 0 && fSeq < discardedBefore {
				// Already superseded by a newer IDR queued after preemption; never resurrect or re-request IDR.
				continue
			}
			if droppedSeq > 0 && fSeq <= droppedSeq && fSeq != keptIDRSeq {
				// Actively dropped by host queue overflow; never resurrect dead P-frames into txRetransmit.
				if curIdx == gIdx && droppingNow {
					needFastIDR = true
				}
				continue
			}
			grpKey := (uint64(fSeq) << 8) | uint64(curIdx)
			if fullGroup && queuedGroups[grpKey] {
				// Group is still awaiting initial wire pacing in txShards; don't self-preempt with txRetransmit.
				continue
			}
			grp := h.nackMap[grpKey]
			if grp == nil {
				if curIdx == gIdx && fSeq > 0 && fSeq <= h.evictedMaxFrameSeq {
					needFastIDR = true
				}
				continue
			}
			if curIdx == gIdx && gIdx == 0 && fullGroup && grp.groupCount > 1 && grp.groupCount <= 2 {
				groupEnd = grp.groupCount
			}
			if !grp.lastNackAt.IsZero() && now.Sub(grp.lastNackAt) < cooldown {
				continue
			}

			grpNeed := need
			effBitmap := bitmap
			if fullGroup {
				grpNeed = grp.k
			} else if qMask := queuedMasks[grpKey]; qMask != 0 {
				overlap := 0
				for m := effBitmap & qMask; m != 0; m &= m - 1 {
					overlap++
				}
				grpNeed -= overlap
				effBitmap &^= qMask
				if grpNeed <= 0 {
					// All requested missing shards are still sitting unsent in txShards.
					continue
				}
			}
			grp.lastNackAt = now
			bitmap = effBitmap
			if grpNeed > 16 {
				grpNeed = 16
			}
			sent := 0
			isIDR := (grp.flags & streamVideoFlagIDR) != 0
			extra := 0
			if rawLoss >= 14.0 || (isIDR && rawLoss >= 8.0) {
				extra = 2
			} else if rawLoss >= 6.0 || (isIDR && rawLoss >= 3.0) || (fullGroup && grp.k <= 2 && rawLoss >= 1.5) {
				extra = 1
			}
			targetSend := grpNeed + extra
			if targetSend > 18 {
				targetSend = 18
			}
			if fullGroup && existingRetx+len(retransmitBatch) >= 24 {
				break
			}
			if len(retransmitBatch) >= 36 {
				break
			}
			// Prefer incremental RS parity shards so one new parity recovers any lost shard in the group.
			for sent < targetSend && grp.paritySent < rsMaxParityShards {
				pIdx := grp.paritySent
				pShard, err := encodeRSParityShard(grp.dataShards, grp.shardSize, pIdx)
				if err != nil {
					break
				}
				grp.paritySent++
				sIdx := grp.k + pIdx
				plain := encodeMediaVideoShard(
					grp.frameSeq, grp.ptsUs, grp.flags,
					grp.groupIdx, grp.groupCount, uint8(grp.k), uint8(grp.paritySent), uint8(sIdx),
					grp.origLen, sendMs, pShard,
				)
				retransmitBatch = append(retransmitBatch, queuedMediaShard{
					frameSeq: grp.frameSeq,
					isIDR:    isIDR,
					queuedAt: now,
					plain:    plain,
				})
				sent++
				nackHandled++
			}
			for j := 0; j < grp.k && sent < grpNeed; j++ {
				if j < 32 && (bitmap&(uint32(1)<<j)) != 0 {
					plain := encodeMediaVideoShard(
						grp.frameSeq, grp.ptsUs, grp.flags,
						grp.groupIdx, grp.groupCount, uint8(grp.k), uint8(grp.paritySent), uint8(j),
						grp.origLen, sendMs, grp.dataShards[j],
					)
					retransmitBatch = append(retransmitBatch, queuedMediaShard{
						frameSeq: grp.frameSeq,
						isIDR:    isIDR,
						queuedAt: now,
						plain:    plain,
					})
					sent++
					nackHandled++
				}
			}
		}
	}
	h.nackMu.Unlock()

	if needFastIDR {
		h.triggerIDR(now)
	}

	if nackHandled > 0 {
		h.totalNackTx.Add(uint64(nackHandled))
		h.perfMu.Lock()
		h.perfNacks += nackHandled
		h.perfMu.Unlock()
	}

	if len(retransmitBatch) > 0 {
		h.txMu.Lock()
		if !h.txClosed {
			h.txRetransmit = append(h.txRetransmit, retransmitBatch...)
			if len(h.txRetransmit) > mediaMaxRetransmitQueue {
				h.txRetransmit = append([]queuedMediaShard(nil), h.txRetransmit[len(h.txRetransmit)-mediaMaxRetransmitQueue:]...)
			}
		}
		h.txMu.Unlock()
		select {
		case h.txNotifyCh <- struct{}{}:
		default:
		}
	}
}

func (h *p2pMediaHost) metricsLoop() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case now := <-ticker.C:
			if toNs := h.idleTimeout.Load(); toNs > 0 {
				lastRx := time.Unix(0, h.lastRxUnixNs.Load())
				if now.Sub(lastRx) >= time.Duration(toNs) {
					h.idleMu.Lock()
					fn := h.onIdleFn
					h.idleMu.Unlock()
					if fn != nil {
						h.idleOnce.Do(fn)
					}
				}
			}

			h.cfgMu.Lock()
			m := p2pMediaMetrics{
				rawLossPct:  h.rawLossPct,
				effLossPct:  h.effLossPct,
				rttMs:       h.rttMs,
				jitterMs:    h.jitterMs,
				capKbps:     h.adaptiveBps / 1000,
				bytesSent:   h.bytesSent.Load(),
				bytesRecv:   h.bytesRecv.Load(),
				nackTxTotal: h.totalNackTx.Load(),
			}
			owd := h.owdDeltaMs
			shardBytes := h.maxShardPayloadBytesLocked()
			h.cfgMu.Unlock()
			rttSec := m.rttMs / 1000.0
			if rttSec < 0.015 {
				rttSec = 0.015
			}
			m.bdpKB = int(float64(m.capKbps) * 1000.0 * rttSec / 8.0 / 1024.0)
			if h.onMetrics != nil {
				h.onMetrics(m)
			}

			h.perfMu.Lock()
			dt := now.Sub(h.lastPerfAt).Seconds()
			if dt >= 1.0 {
				frames, idrs, preempts, bytes, nacks := h.perfFrames, h.perfIDRs, h.perfPreempts, h.perfBytes, h.perfNacks
				h.perfFrames, h.perfIDRs, h.perfPreempts, h.perfBytes, h.perfNacks = 0, 0, 0, 0, 0
				h.lastPerfAt = now
				h.perfMu.Unlock()
				if frames > 0 {
					h.txMu.Lock()
					qLen := len(h.txShards)
					h.txMu.Unlock()
					avgKB := int(bytes/int64(frames)) / 1024
					if preempts > 0 {
						log.Printf("[p2p-media] fps=%.1f mbps=%.2f avgKB=%d idr=%d preempt=%d capKbps=%d rawLoss=%.1f%% effLoss=%.1f%% rttMs=%.1f owdDelta=%.1f nackTx=%d qPkts=%d lan=%v shard=%dB",
							float64(frames)/dt, (float64(bytes)*8.0/dt)/1_000_000.0, avgKB, idrs, preempts,
							m.capKbps, m.rawLossPct, m.effLossPct, m.rttMs, owd, nacks, qLen,
							h.isLanPeer.Load(), shardBytes)
					} else {
						log.Printf("[p2p-media] fps=%.1f mbps=%.2f avgKB=%d idr=%d capKbps=%d rawLoss=%.1f%% effLoss=%.1f%% rttMs=%.1f owdDelta=%.1f nackTx=%d qPkts=%d lan=%v shard=%dB",
							float64(frames)/dt, (float64(bytes)*8.0/dt)/1_000_000.0, avgKB, idrs,
							m.capKbps, m.rawLossPct, m.effLossPct, m.rttMs, owd, nacks, qLen,
							h.isLanPeer.Load(), shardBytes)
					}
				}
			} else {
				h.perfMu.Unlock()
			}
		}
	}
}

func encodeMediaVideoShard(
	frameSeq uint32, ptsUs uint64, flags byte,
	gIdx, gCount, k, m, sIdx uint8,
	origLen uint16, sendMs uint32, body []byte,
) []byte {
	out := make([]byte, mediaVideoShardHdrBytes+len(body))
	out[0] = mediaPktVideoShard
	binary.BigEndian.PutUint32(out[1:5], frameSeq)
	binary.BigEndian.PutUint64(out[5:13], ptsUs)
	out[13] = flags
	out[14] = gIdx
	out[15] = gCount
	out[16] = k
	out[17] = m
	out[18] = sIdx
	binary.BigEndian.PutUint16(out[19:21], origLen)
	binary.BigEndian.PutUint32(out[21:25], sendMs)
	copy(out[mediaVideoShardHdrBytes:], body)
	return out
}

// ---------- Client Side ----------

type rxFECGroup struct {
	k          int
	origLen    uint16
	shardSize  int
	shards     [rsMaxDataShards + rsMaxParityShards][]byte
	present    int
	maxIdxSeen int
	dataBytes  []byte
	done       bool
	firstAt     time.Time
	lastShardAt time.Time
	lastNackAt  time.Time
}

type rxVideoFrame struct {
	seq          uint32
	ptsUs        uint64
	flags        byte
	groupCount   int
	groups       []*rxFECGroup
	doneGroups   int
	complete     bool
	completeData []byte
	firstAt      time.Time
	lastAt       time.Time
}

type queuedDiscreteEvent struct {
	seq     uint32
	msgType byte
	payload []byte
}

type p2pMediaClient struct {
	ctx       context.Context
	cancel    context.CancelFunc
	mux       *mediaMuxPacketConn
	cipher    *mediaCipher
	peerAddr  net.Addr
	isLanPeer bool
	startedAt time.Time
	rxCh      <-chan mediaRawPacket
	closeOnce sync.Once

	onVideoFrame func(payload []byte)
	onCursor     func(payload []byte)
	onRequestIDR func()

	bytesSent atomic.Uint64
	bytesRecv atomic.Uint64

	statMu           sync.Mutex
	rawLossPct       float64
	effLossPct       float64
	estRttMs         float64
	rttSampled       bool
	winStartCounter  uint64
	winMaxCounter    uint64
	winRxCount       uint64
	winGroupsTotal   int
	winGroupsFailed  int
	lastEffEvalAt    time.Time
	owdCurBucketMin  int64
	owdPrevBucketMin int64
	owdBucketAt      time.Time
	owdDeltaEWMA     float64
	latestEchoSendMs uint32
	latestEchoRxAt   time.Time
	deliveredFrames  uint32

	frames           map[uint32]*rxVideoFrame
	missingNackAt    map[uint64]time.Time
	initSeqSet       bool
	nextDeliverSeq   uint32
	highestContigSeq uint32
	maxSeenSeq       uint32
	awaitingIDR      bool
	pendingIDRSeq    uint32
	lastCursorSeq    uint32
	wantIDR          bool
	lastIDRSentAt    time.Time

	moveSeq              atomic.Uint32
	inMu                 sync.Mutex
	discSeq              uint32
	hostAckSeq           uint32
	discQueue            []queuedDiscreteEvent
	lastMoveSeq          uint32
	lastMovePayload      [4]byte
	lastMoveSentAt       time.Time
	lastMoveTrailingSent bool
}

func newP2PMediaClient(
	parent context.Context,
	mux *mediaMuxPacketConn,
	cipher *mediaCipher,
	peerAddr *net.UDPAddr,
	onVideoFrame func(payload []byte),
	onCursor func(payload []byte),
) *p2pMediaClient {
	return newP2PMediaClientWithRxCh(parent, mux, cipher, nil, peerAddr, onVideoFrame, onCursor)
}

func newP2PMediaClientWithRxCh(
	parent context.Context,
	mux *mediaMuxPacketConn,
	cipher *mediaCipher,
	preRxCh <-chan mediaRawPacket,
	peerAddr net.Addr,
	onVideoFrame func(payload []byte),
	onCursor func(payload []byte),
) *p2pMediaClient {
	return newP2PMediaClientWithMode(parent, mux, cipher, preRxCh, peerAddr, false, onVideoFrame, onCursor)
}

func newP2PMediaClientWithMode(
	parent context.Context,
	mux *mediaMuxPacketConn,
	cipher *mediaCipher,
	preRxCh <-chan mediaRawPacket,
	peerAddr net.Addr,
	isRelay bool,
	onVideoFrame func(payload []byte),
	onCursor func(payload []byte),
) *p2pMediaClient {
	ctx, cancel := context.WithCancel(parent)
	now := time.Now()
	rxCh := preRxCh
	if rxCh == nil {
		rxCh = mux.Register(cipher.sessionID)
	}
	isLan := isMediaLANPeer(peerAddr, isRelay)
	c := &p2pMediaClient{
		ctx:              ctx,
		cancel:           cancel,
		mux:              mux,
		cipher:           cipher,
		peerAddr:         cloneMediaPeerAddr(peerAddr),
		isLanPeer:        isLan,
		startedAt:        now,
		rxCh:             rxCh,
		onVideoFrame:     onVideoFrame,
		onCursor:         onCursor,
		estRttMs:         45.0,
		owdCurBucketMin:  math.MaxInt64,
		owdPrevBucketMin: math.MaxInt64,
		owdBucketAt:      now,
		frames:           make(map[uint32]*rxVideoFrame),
		nextDeliverSeq:   1,
	}
	go c.runLoop()
	return c
}

func (c *p2pMediaClient) SetOnRequestIDR(fn func()) {
	c.statMu.Lock()
	c.onRequestIDR = fn
	c.statMu.Unlock()
}

func (c *p2pMediaClient) UpdateRTT(rttMs float64) {
	minRtt := 10.0
	if c != nil && c.isLanPeer {
		minRtt = 4.0
	}
	if rttMs < minRtt {
		rttMs = minRtt
	} else if rttMs > 400.0 {
		rttMs = 400.0
	}
	c.statMu.Lock()
	if !c.rttSampled || c.estRttMs <= 0 {
		c.estRttMs = rttMs
		c.rttSampled = true
	} else {
		c.estRttMs = c.estRttMs*0.75 + rttMs*0.25
	}
	c.statMu.Unlock()
}

func (c *p2pMediaClient) currentRttState() (float64, bool) {
	c.statMu.Lock()
	r := c.estRttMs
	sampled := c.rttSampled
	c.statMu.Unlock()
	if r <= 0 {
		return 45.0, false
	}
	return r, sampled
}

func (c *p2pMediaClient) currentRttMs() float64 {
	r, _ := c.currentRttState()
	return r
}

func clientTimingForRTT(rttMs float64) (pTimeout, idrTimeout, nackRetry, idrRetry time.Duration) {
	rtt := clampFloat(rttMs, 10.0, 400.0)
	pTimeout = clampDuration(time.Duration(rtt*2.8+90.0)*time.Millisecond, 140*time.Millisecond, 460*time.Millisecond)
	idrTimeout = clampDuration(time.Duration(rtt*4.2+120.0)*time.Millisecond, 300*time.Millisecond, 720*time.Millisecond)
	nackRetry = clampDuration(time.Duration(rtt*0.95+12.0)*time.Millisecond, 26*time.Millisecond, 180*time.Millisecond)
	idrRetry = clampDuration(time.Duration(rtt*2.6+80.0)*time.Millisecond, 180*time.Millisecond, 520*time.Millisecond)
	return
}

func clientTimingForPath(rttMs float64, isLanPeer, sampled bool) (pTimeout, idrTimeout, nackRetry, idrRetry time.Duration) {
	if !isLanPeer || !sampled || rttMs >= 20.0 {
		return clientTimingForRTT(rttMs)
	}
	rtt := clampFloat(rttMs, 4.0, 400.0)
	pTimeout = clampDuration(time.Duration(rtt*2.8+80.0)*time.Millisecond, 110*time.Millisecond, 460*time.Millisecond)
	idrTimeout = clampDuration(time.Duration(rtt*4.2+110.0)*time.Millisecond, 240*time.Millisecond, 720*time.Millisecond)
	nackRetry = clampDuration(time.Duration(rtt*0.95+8.0)*time.Millisecond, 14*time.Millisecond, 180*time.Millisecond)
	idrRetry = clampDuration(time.Duration(rtt*2.6+70.0)*time.Millisecond, 150*time.Millisecond, 520*time.Millisecond)
	return
}

func (c *p2pMediaClient) feedbackFloor() time.Duration {
	if c == nil || !c.isLanPeer {
		return 12 * time.Millisecond
	}
	rtt, sampled := c.currentRttState()
	if sampled && rtt < 20.0 {
		return 6 * time.Millisecond
	}
	return 12 * time.Millisecond
}

func (c *p2pMediaClient) Close() {
	c.closeOnce.Do(func() {
		c.cancel()
		c.mux.UnregisterIf(c.cipher.sessionID, c.rxCh)
	})
}

func (c *p2pMediaClient) BytesStats() (sent, recv uint64) {
	return c.bytesSent.Load(), c.bytesRecv.Load()
}

func (c *p2pMediaClient) SendInputMove(payload []byte) {
	if len(payload) < 4 {
		return
	}
	now := time.Now()
	c.inMu.Lock()
	seq := c.moveSeq.Add(1)
	prevSentAt := c.lastMoveSentAt
	c.lastMoveSeq = seq
	copy(c.lastMovePayload[:], payload[:4])
	c.lastMoveSentAt = now
	c.lastMoveTrailingSent = false
	c.inMu.Unlock()

	pkt := make([]byte, 9)
	pkt[0] = mediaPktInputMove
	binary.BigEndian.PutUint32(pkt[1:5], seq)
	copy(pkt[5:9], payload[:4])

	c.statMu.Lock()
	loss := c.rawLossPct
	c.statMu.Unlock()
	copies := 1
	if !prevSentAt.IsZero() && now.Sub(prevSentAt) < 25*time.Millisecond {
		// Suppress redundant copies during high-rate continuous pointer motion to avoid burst queue buildup.
		if loss >= 10.0 {
			copies = 2
		}
	} else {
		if loss >= 8.0 {
			copies = 3
		} else if loss >= 2.0 {
			copies = 2
		}
	}
	for i := 0; i < copies; i++ {
		_, wire := c.cipher.Seal(pkt)
		if c.mux.SendRawAddr(wire, c.peerAddr) == nil {
			c.bytesSent.Add(uint64(len(wire)))
		}
	}
}

func (c *p2pMediaClient) SendInputDiscrete(msgType byte, payload []byte) {
	if len(payload) > 200 {
		return
	}
	c.inMu.Lock()
	c.discSeq++
	ev := queuedDiscreteEvent{
		seq:     c.discSeq,
		msgType: msgType,
		payload: append([]byte(nil), payload...),
	}
	c.discQueue = append(c.discQueue, ev)
	if len(c.discQueue) > 24 {
		c.discQueue = append([]queuedDiscreteEvent(nil), c.discQueue[len(c.discQueue)-24:]...)
	}
	wire := c.buildDiscretePacketLocked()
	c.statMu.Lock()
	loss := c.rawLossPct
	c.statMu.Unlock()
	c.inMu.Unlock()

	if wire != nil {
		copies := 1
		if loss >= 3.0 {
			copies = 2
		}
		for i := 0; i < copies; i++ {
			_, sealed := c.cipher.Seal(wire)
			if c.mux.SendRawAddr(sealed, c.peerAddr) == nil {
				c.bytesSent.Add(uint64(len(sealed)))
			}
		}
	}
}

func (c *p2pMediaClient) buildDiscretePacketLocked() []byte {
	if len(c.discQueue) == 0 {
		return nil
	}
	limit := len(c.discQueue)
	if limit > 8 {
		limit = 8
	}
	out := make([]byte, 6, 96)
	out[0] = mediaPktInputDiscrete
	binary.BigEndian.PutUint32(out[1:5], c.discQueue[0].seq)
	out[5] = uint8(limit)
	for i := 0; i < limit; i++ {
		ev := c.discQueue[i]
		out = append(out, ev.msgType, uint8(len(ev.payload)))
		out = append(out, ev.payload...)
	}
	return out
}

func (c *p2pMediaClient) handleDecodedPacket(plain []byte, now time.Time) {
	switch plain[0] {
	case mediaPktCursor:
		if len(plain) >= 18 {
			seq := binary.BigEndian.Uint32(plain[1:5])
			if seq > c.lastCursorSeq {
				c.lastCursorSeq = seq
				if c.onCursor != nil {
					c.onCursor(plain[5:])
				}
			}
		}
	case mediaPktInputAck:
		if len(plain) >= 5 {
			c.SetHostAckDiscreteSeq(binary.BigEndian.Uint32(plain[1:5]))
		}
	case mediaPktVideoShard:
		c.handleVideoShard(plain, now)
	}
}

func (c *p2pMediaClient) handleDecodedPacketCoalesced(plain []byte, now time.Time, pendingPosCursor *[]byte, hasPendingCursor *bool) {
	switch plain[0] {
	case mediaPktCursor:
		if len(plain) >= 18 {
			seq := binary.BigEndian.Uint32(plain[1:5])
			if seq > c.lastCursorSeq {
				c.lastCursorSeq = seq
				curPayload := plain[5:]
				if len(curPayload) >= 1 && (curPayload[0]&0x06) == 0 {
					*pendingPosCursor = append((*pendingPosCursor)[:0], curPayload...)
					*hasPendingCursor = true
				} else {
					*hasPendingCursor = false
					if c.onCursor != nil {
						c.onCursor(curPayload)
					}
				}
			}
		}
	case mediaPktInputAck:
		if len(plain) >= 5 {
			c.SetHostAckDiscreteSeq(binary.BigEndian.Uint32(plain[1:5]))
		}
	case mediaPktVideoShard:
		c.handleVideoShard(plain, now)
	}
}

func (c *p2pMediaClient) runLoop() {
	tick := time.NewTicker(6 * time.Millisecond)
	defer tick.Stop()
	scratch := make([]byte, 4096)
	pendingPosCursor := make([]byte, 0, 24)
	lastFeedbackAt := time.Now()
	lastDiscRetryAt := time.Now()

	for {
		select {
		case <-c.ctx.Done():
			return
		case raw, ok := <-c.rxCh:
			if !ok {
				return
			}
			cnt, plain, ok := c.cipher.Open(raw.data, scratch)
			if !ok || len(plain) < 1 {
				continue
			}
			now := time.Now()
			c.bytesRecv.Add(uint64(len(raw.data)))
			c.recordCounterLoss(cnt)
			var hasPendingCursor bool
			c.handleDecodedPacketCoalesced(plain, now, &pendingPosCursor, &hasPendingCursor)

			// Drain any immediately queued packets (up to 64) before ticking/delivering so grouped bursts assemble fast
			// and stale intermediate cursor positions coalesce cleanly into the newest coordinate.
			for drained := 0; drained < 64; drained++ {
				select {
				case raw2, ok2 := <-c.rxCh:
					if !ok2 {
						return
					}
					cnt2, plain2, okD := c.cipher.Open(raw2.data, scratch)
					if !okD || len(plain2) < 1 {
						continue
					}
					now = time.Now()
					c.bytesRecv.Add(uint64(len(raw2.data)))
					c.recordCounterLoss(cnt2)
					c.handleDecodedPacketCoalesced(plain2, now, &pendingPosCursor, &hasPendingCursor)
				default:
					drained = 64
				}
			}
			if hasPendingCursor && c.onCursor != nil {
				c.onCursor(pendingPosCursor)
			}
			c.tryDeliverFrames(now)
			if c.shouldFlushImmediateFeedback(now, lastFeedbackAt) {
				c.sendFeedback(now)
				lastFeedbackAt = now
			}

		case now := <-tick.C:
			c.checkFrameTimeoutsAndDeliver(now)
			if c.shouldFlushImmediateFeedback(now, lastFeedbackAt) || now.Sub(lastFeedbackAt) >= 18*time.Millisecond {
				c.sendFeedback(now)
				lastFeedbackAt = now
			}
			var trailingPkt []byte
			c.statMu.Lock()
			lossNow := c.rawLossPct
			c.statMu.Unlock()
			if lossNow >= 0.5 {
				c.inMu.Lock()
				if c.lastMoveSeq > 0 && !c.lastMoveTrailingSent && now.Sub(c.lastMoveSentAt) >= 30*time.Millisecond {
					c.lastMoveTrailingSent = true
					trailingPkt = make([]byte, 9)
					trailingPkt[0] = mediaPktInputMove
					binary.BigEndian.PutUint32(trailingPkt[1:5], c.lastMoveSeq)
					copy(trailingPkt[5:9], c.lastMovePayload[:])
				}
				c.inMu.Unlock()
			}
			if trailingPkt != nil {
				_, sealed := c.cipher.Seal(trailingPkt)
				if c.mux.SendRawAddr(sealed, c.peerAddr) == nil {
					c.bytesSent.Add(uint64(len(sealed)))
				}
			}
			if now.Sub(lastDiscRetryAt) >= 24*time.Millisecond {
				lastDiscRetryAt = now
				c.inMu.Lock()
				wire := c.buildDiscretePacketLocked()
				c.inMu.Unlock()
				if wire != nil {
					_, sealed := c.cipher.Seal(wire)
					if c.mux.SendRawAddr(sealed, c.peerAddr) == nil {
						c.bytesSent.Add(uint64(len(sealed)))
					}
				}
			}
		}
	}
}

func (c *p2pMediaClient) recordCounterLoss(counter uint64) {
	c.statMu.Lock()
	defer c.statMu.Unlock()
	if c.winStartCounter == 0 {
		c.winStartCounter = counter
		c.winMaxCounter = counter
		c.winRxCount = 1
		return
	}
	if counter > c.winMaxCounter {
		c.winMaxCounter = counter
	}
	c.winRxCount++
	expected := c.winMaxCounter - c.winStartCounter + 1
	if expected >= 32 {
		loss := 0.0
		if expected > c.winRxCount {
			loss = float64(expected-c.winRxCount) * 100.0 / float64(expected)
		}
		if loss > 100.0 {
			loss = 100.0
		}
		c.rawLossPct = c.rawLossPct*0.55 + loss*0.45
		c.winStartCounter = c.winMaxCounter + 1
		c.winMaxCounter = c.winStartCounter - 1
		c.winRxCount = 0
	}
}

func (c *p2pMediaClient) recordOWD(sendMs uint32, now time.Time) {
	localMs := now.Sub(c.startedAt).Milliseconds()
	owd := localMs - int64(sendMs)

	c.statMu.Lock()
	c.latestEchoSendMs = sendMs
	c.latestEchoRxAt = now
	if now.Sub(c.owdBucketAt) >= 4*time.Second {
		c.owdPrevBucketMin = c.owdCurBucketMin
		c.owdCurBucketMin = owd
		c.owdBucketAt = now
	} else if owd < c.owdCurBucketMin {
		c.owdCurBucketMin = owd
	}
	base := c.owdCurBucketMin
	if c.owdPrevBucketMin < base {
		base = c.owdPrevBucketMin
	}
	delta := float64(owd - base)
	if delta < 0 {
		delta = 0
	} else if delta > 1000 {
		delta = 1000
	}
	c.owdDeltaEWMA = c.owdDeltaEWMA*0.75 + delta*0.25
	c.statMu.Unlock()
}

func (c *p2pMediaClient) handleVideoShard(plain []byte, now time.Time) {
	if len(plain) <= mediaVideoShardHdrBytes {
		return
	}
	frameSeq := binary.BigEndian.Uint32(plain[1:5])
	ptsUs := binary.BigEndian.Uint64(plain[5:13])
	flags := plain[13]
	gIdx := int(plain[14])
	gCount := int(plain[15])
	k := int(plain[16])
	sIdx := int(plain[18])
	origLen := binary.BigEndian.Uint16(plain[19:21])
	sendMs := binary.BigEndian.Uint32(plain[21:25])
	body := plain[mediaVideoShardHdrBytes:]

	c.recordOWD(sendMs, now)

	if gCount <= 0 || gIdx >= gCount || k <= 0 || k > rsMaxDataShards || sIdx >= k+rsMaxParityShards {
		return
	}
	isIDR := (flags & streamVideoFlagIDR) != 0
	if !c.initSeqSet {
		c.initSeqSet = true
		c.nextDeliverSeq = frameSeq
		if !isIDR {
			c.awaitingIDR = true
			c.wantIDR = true
			c.pendingIDRSeq = 0
		}
	}
	if frameSeq < c.nextDeliverSeq {
		return
	}
	if frameSeq > c.maxSeenSeq {
		c.maxSeenSeq = frameSeq
	}
	if c.awaitingIDR {
		if isIDR {
			if frameSeq > c.pendingIDRSeq {
				c.pendingIDRSeq = frameSeq
				for seq := range c.frames {
					if seq < c.pendingIDRSeq {
						delete(c.frames, seq)
					}
				}
			}
		} else {
			// Retain P-frames belonging to the pending recovery IDR GOP so once that IDR
			// finishes reassembly, subsequent P-frames deliver cleanly without an extra gap.
			if c.pendingIDRSeq == 0 || frameSeq <= c.pendingIDRSeq {
				return
			}
		}
	}

	fr := c.frames[frameSeq]
	if fr == nil {
		fr = &rxVideoFrame{
			seq:        frameSeq,
			ptsUs:      ptsUs,
			flags:      flags,
			groupCount: gCount,
			groups:     make([]*rxFECGroup, gCount),
			firstAt:    now,
			lastAt:     now,
		}
		c.frames[frameSeq] = fr
	}
	if fr.complete || gIdx >= len(fr.groups) {
		return
	}
	grp := fr.groups[gIdx]
	if grp == nil {
		grp = &rxFECGroup{
			k:       k,
			origLen: origLen,
			firstAt: now,
		}
		fr.groups[gIdx] = grp
	}
	if grp.done {
		return
	}
	if grp.shardSize == 0 {
		grp.shardSize = len(body)
	} else if len(body) != grp.shardSize {
		return
	}
	if grp.shards[sIdx] == nil {
		cp := make([]byte, len(body))
		copy(cp, body)
		grp.shards[sIdx] = cp
		grp.present++
		grp.lastShardAt = now
		fr.lastAt = now
		if sIdx > grp.maxIdxSeen {
			grp.maxIdxSeen = sIdx
		}
	}

	if grp.present >= grp.k {
		usedTotal := grp.maxIdxSeen + 1
		if usedTotal < grp.k {
			usedTotal = grp.k
		}
		if err := decodeRS(grp.shards[:usedTotal], grp.k); err == nil {
			assembled := make([]byte, 0, int(grp.origLen))
			rem := int(grp.origLen)
			for j := 0; j < grp.k && rem > 0; j++ {
				chunk := grp.shards[j]
				if len(chunk) > rem {
					chunk = chunk[:rem]
				}
				assembled = append(assembled, chunk...)
				rem -= len(chunk)
			}
			grp.dataBytes = assembled
			grp.done = true
			c.statMu.Lock()
			c.winGroupsTotal++
			c.statMu.Unlock()
			fr.doneGroups++
			if fr.doneGroups >= fr.groupCount {
				totalLen := 13
				for _, g := range fr.groups {
					totalLen += len(g.dataBytes)
				}
				full := make([]byte, 13, totalLen)
				full[0] = fr.flags
				binary.BigEndian.PutUint64(full[1:9], fr.ptsUs)
				binary.BigEndian.PutUint32(full[9:13], fr.seq)
				for _, g := range fr.groups {
					full = append(full, g.dataBytes...)
					g.dataBytes = nil
				}
				fr.completeData = full
				fr.complete = true
			}
		}
	}
}

func (c *p2pMediaClient) tryDeliverFrames(now time.Time) {
	// If any newer complete IDR arrived while waiting or stalled, jump straight to it.
	var newestCompleteIDR uint32
	for seq, fr := range c.frames {
		if seq >= c.nextDeliverSeq && fr.complete && (fr.flags&streamVideoFlagIDR) != 0 && seq > newestCompleteIDR {
			newestCompleteIDR = seq
		}
	}
	if newestCompleteIDR > 0 && (c.awaitingIDR || newestCompleteIDR > c.nextDeliverSeq) {
		wasAwaiting := c.awaitingIDR
		for seq, fr := range c.frames {
			if seq < newestCompleteIDR {
				if !wasAwaiting && !fr.complete && now.Sub(fr.firstAt) >= 40*time.Millisecond {
					c.countFailedGroups(fr)
				}
				delete(c.frames, seq)
			}
		}
		c.nextDeliverSeq = newestCompleteIDR
		c.awaitingIDR = false
		c.wantIDR = false
		c.pendingIDRSeq = 0
	}

	if c.awaitingIDR {
		// Never deliver non-IDR P-frames or clear awaitingIDR/wantIDR while recovering a broken GOP.
		for seq, fr := range c.frames {
			isIDR := (fr.flags & streamVideoFlagIDR) != 0
			if seq < c.nextDeliverSeq || (!isIDR && (c.pendingIDRSeq == 0 || seq <= c.pendingIDRSeq)) {
				delete(c.frames, seq)
			}
		}
		return
	}

	for {
		fr := c.frames[c.nextDeliverSeq]
		if fr == nil || !fr.complete {
			break
		}
		if c.onVideoFrame != nil {
			c.onVideoFrame(fr.completeData)
		}
		c.statMu.Lock()
		c.deliveredFrames++
		c.statMu.Unlock()
		c.highestContigSeq = c.nextDeliverSeq
		delete(c.frames, c.nextDeliverSeq)
		c.nextDeliverSeq++
	}

	for seq := range c.frames {
		if seq < c.nextDeliverSeq {
			delete(c.frames, seq)
		}
	}
	_ = now
}

func (c *p2pMediaClient) countFailedGroups(fr *rxVideoFrame) {
	if fr == nil || fr.complete {
		return
	}
	failed := 0
	for _, g := range fr.groups {
		if g == nil || !g.done {
			failed++
		}
	}
	if failed > 0 {
		c.statMu.Lock()
		c.winGroupsTotal += failed
		c.winGroupsFailed += failed
		c.statMu.Unlock()
	}
}

func (c *p2pMediaClient) enterAwaitingIDR(skipToSeq uint32, now time.Time) {
	c.awaitingIDR = true
	c.wantIDR = true
	c.pendingIDRSeq = 0
	if skipToSeq > c.nextDeliverSeq {
		c.nextDeliverSeq = skipToSeq
	}
	var bestIDR uint32
	for seq, fr := range c.frames {
		if seq >= c.nextDeliverSeq && (fr.flags&streamVideoFlagIDR) != 0 && seq > bestIDR {
			bestIDR = seq
		}
	}
	c.pendingIDRSeq = bestIDR
	for seq, fr := range c.frames {
		isIDR := (fr.flags & streamVideoFlagIDR) != 0
		if seq < c.nextDeliverSeq || (!isIDR && (c.pendingIDRSeq == 0 || seq <= c.pendingIDRSeq)) {
			delete(c.frames, seq)
		}
	}
	c.tryDeliverFrames(now)
}

func (c *p2pMediaClient) checkFrameTimeoutsAndDeliver(now time.Time) {
	c.tryDeliverFrames(now)
	rttMs, rttSampled := c.currentRttState()
	pTimeout, idrTimeout, _, _ := clientTimingForPath(rttMs, c.isLanPeer, rttSampled)

	if c.awaitingIDR {
		if c.pendingIDRSeq > 0 {
			if fr := c.frames[c.pendingIDRSeq]; fr != nil && !fr.complete && isIDRTimedOut(fr, now, idrTimeout) {
				c.countFailedGroups(fr)
				delete(c.frames, c.pendingIDRSeq)
				c.enterAwaitingIDR(c.pendingIDRSeq+1, now)
			}
		}
		return
	}

	fr := c.frames[c.nextDeliverSeq]
	if fr == nil {
		// Gap with nextDeliverSeq never received at all while higher frame arrived.
		if c.maxSeenSeq > c.nextDeliverSeq {
			oldestNext := c.findOldestFrameSeq(c.nextDeliverSeq)
			if oldestFr := c.frames[oldestNext]; oldestFr != nil && now.Sub(oldestFr.firstAt) > pTimeout {
				if (oldestFr.flags & streamVideoFlagIDR) != 0 {
					c.nextDeliverSeq = oldestNext
					c.tryDeliverFrames(now)
				} else {
					c.statMu.Lock()
					c.winGroupsTotal++
					c.winGroupsFailed++
					c.statMu.Unlock()
					c.enterAwaitingIDR(oldestNext+1, now)
				}
			}
		}
		return
	}

	isIDR := (fr.flags & streamVideoFlagIDR) != 0
	timedOut := false
	if isIDR {
		timedOut = isIDRTimedOut(fr, now, idrTimeout)
	} else {
		timedOut = now.Sub(fr.firstAt) > pTimeout
	}
	if timedOut {
		c.countFailedGroups(fr)
		delete(c.frames, c.nextDeliverSeq)
		c.enterAwaitingIDR(c.nextDeliverSeq+1, now)
	}
}

func isIDRTimedOut(fr *rxVideoFrame, now time.Time, idrTimeout time.Duration) bool {
	if fr == nil {
		return false
	}
	if now.Sub(fr.lastAt) > idrTimeout {
		return true
	}
	extra := time.Duration(fr.groupCount) * 40 * time.Millisecond
	if extra > 2400*time.Millisecond {
		extra = 2400 * time.Millisecond
	}
	return now.Sub(fr.firstAt) > idrTimeout+extra
}

func (c *p2pMediaClient) findOldestFrameSeq(minSeq uint32) uint32 {
	best := uint32(0)
	for seq := range c.frames {
		if seq >= minSeq && (best == 0 || seq < best) {
			best = seq
		}
	}
	return best
}

type mediaNackRec struct {
	frameSeq uint32
	gIdx     uint8
	need     uint8
	bitmap   uint32
}

func missingGroupReorderGrace(rttMs float64, nackRetry time.Duration, isLan bool) time.Duration {
	if isLan && rttMs > 0 && rttMs < 20.0 {
		return 10 * time.Millisecond
	}
	grace := nackRetry / 2
	if grace < 22*time.Millisecond {
		grace = 22 * time.Millisecond
	} else if grace > 36*time.Millisecond {
		grace = 36 * time.Millisecond
	}
	return grace
}

func (c *p2pMediaClient) earliestLaterFrameAt(minSeq uint32) time.Time {
	var earliest time.Time
	for seq, fr := range c.frames {
		if seq >= minSeq && (earliest.IsZero() || fr.firstAt.Before(earliest)) {
			earliest = fr.firstAt
		}
	}
	return earliest
}

func earliestHigherGroupAt(fr *rxVideoFrame, gIdx int) time.Time {
	var earliest time.Time
	for hi := gIdx + 1; hi < len(fr.groups); hi++ {
		if g := fr.groups[hi]; g != nil && (earliest.IsZero() || g.firstAt.Before(earliest)) {
			earliest = g.firstAt
		}
	}
	return earliest
}

func (c *p2pMediaClient) collectPendingNacks(now time.Time, fbFloor, nackRetry time.Duration, commit bool, limit int) []mediaNackRec {
	if limit <= 0 {
		return nil
	}
	if commit && len(c.missingNackAt) > 0 {
		for k := range c.missingNackAt {
			if uint32(k>>8) < c.nextDeliverSeq {
				delete(c.missingNackAt, k)
			}
		}
	}

	rttMs, _ := c.currentRttState()
	grace := missingGroupReorderGrace(rttMs, nackRetry, c.isLanPeer)
	var nacks []mediaNackRec

	// 1) Completely unseen frame gaps [nextDeliverSeq, maxSeenSeq) where frames[seq] == nil.
	if !c.awaitingIDR && c.maxSeenSeq > c.nextDeliverSeq && c.nextDeliverSeq > 0 {
		upper := c.maxSeenSeq
		if upper-c.nextDeliverSeq > 8 {
			upper = c.nextDeliverSeq + 8
		}
		for seq := c.nextDeliverSeq; seq < upper && len(nacks) < limit; seq++ {
			if c.frames[seq] != nil {
				continue
			}
			laterAt := c.earliestLaterFrameAt(seq + 1)
			if laterAt.IsZero() || now.Sub(laterAt) < grace {
				continue
			}
			key := uint64(seq) << 8
			var lastNack time.Time
			if c.missingNackAt != nil {
				lastNack = c.missingNackAt[key]
			}
			if !lastNack.IsZero() && now.Sub(lastNack) < nackRetry {
				continue
			}
			if commit {
				if c.missingNackAt == nil {
					c.missingNackAt = make(map[uint64]time.Time)
				}
				c.missingNackAt[key] = now
			}
			nacks = append(nacks, mediaNackRec{
				frameSeq: seq,
				gIdx:     0,
				need:     2,
				bitmap:   ^uint32(0),
			})
		}
	}

	// 2) Partially received frames (missing shards or missing entire FEC groups).
	var seqs []uint32
	for seq, fr := range c.frames {
		if seq < c.nextDeliverSeq || fr.complete {
			continue
		}
		if c.awaitingIDR && (c.pendingIDRSeq == 0 || seq < c.pendingIDRSeq) {
			continue
		}
		seqs = append(seqs, seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })

	for _, seq := range seqs {
		if len(nacks) >= limit {
			break
		}
		fr := c.frames[seq]
		hasNewer := c.maxSeenSeq > seq
		missingGrpBurst := 0
		for gIdx, grp := range fr.groups {
			if len(nacks) >= limit {
				break
			}
			if grp == nil {
				higherGrpAt := earliestHigherGroupAt(fr, gIdx)
				var laterFrameAt time.Time
				if hasNewer {
					laterFrameAt = c.earliestLaterFrameAt(seq + 1)
				}
				tailWait := nackRetry * 3 / 2
				if tailWait < 95*time.Millisecond {
					tailWait = 95 * time.Millisecond
				}
				ready := (!higherGrpAt.IsZero() && now.Sub(higherGrpAt) >= grace) ||
					(!laterFrameAt.IsZero() && now.Sub(laterFrameAt) >= grace) ||
					(len(fr.groups) <= 3 && now.Sub(fr.firstAt) >= tailWait)
				if !ready || missingGrpBurst >= 1 {
					continue
				}
				key := (uint64(seq) << 8) | uint64(gIdx)
				var lastNack time.Time
				if c.missingNackAt != nil {
					lastNack = c.missingNackAt[key]
				}
				if !lastNack.IsZero() && now.Sub(lastNack) < nackRetry {
					continue
				}
				if commit {
					if c.missingNackAt == nil {
						c.missingNackAt = make(map[uint64]time.Time)
					}
					c.missingNackAt[key] = now
				}
				missingGrpBurst++
				nacks = append(nacks, mediaNackRec{
					frameSeq: seq,
					gIdx:     uint8(gIdx),
					need:     4,
					bitmap:   ^uint32(0),
				})
				continue
			}
			if grp.done {
				continue
			}
			lastAt := grp.lastShardAt
			if lastAt.IsZero() {
				lastAt = grp.firstAt
			}
			var laterFrameAt time.Time
			if hasNewer {
				laterFrameAt = c.earliestLaterFrameAt(seq + 1)
			}
			middleGap := grp.maxIdxSeen >= grp.present+2 ||
				(grp.maxIdxSeen >= grp.present+1 && (now.Sub(lastAt) >= 8*time.Millisecond || !laterFrameAt.IsZero()))
			newerFrameGap := !laterFrameAt.IsZero() && now.Sub(laterFrameAt) >= grace
			tailStallGap := now.Sub(lastAt) >= grace
			gapDetected := middleGap || newerFrameGap || tailStallGap
			if !gapDetected || (!grp.lastNackAt.IsZero() && now.Sub(grp.lastNackAt) < nackRetry) {
				continue
			}
			if commit {
				grp.lastNackAt = now
			}
			need := grp.k - grp.present
			if need <= 0 {
				need = 1
			}
			if need > 255 {
				need = 255
			}
			var bitmap uint32
			for j := 0; j < grp.k && j < 32; j++ {
				if grp.shards[j] == nil {
					bitmap |= uint32(1) << j
				}
			}
			nacks = append(nacks, mediaNackRec{
				frameSeq: seq,
				gIdx:     uint8(gIdx),
				need:     uint8(need),
				bitmap:   bitmap,
			})
		}
	}
	return nacks
}

func (c *p2pMediaClient) hasActivelyReceivingPendingIDR(now time.Time, idrRetry, idrTimeout time.Duration) bool {
	if !c.awaitingIDR || c.pendingIDRSeq == 0 {
		return false
	}
	fr := c.frames[c.pendingIDRSeq]
	if fr == nil || fr.complete || isIDRTimedOut(fr, now, idrTimeout) {
		return false
	}
	stallLimit := idrRetry
	if stallLimit < 120*time.Millisecond {
		stallLimit = 120 * time.Millisecond
	}
	return now.Sub(fr.lastAt) < stallLimit
}

func (c *p2pMediaClient) shouldRequestIDR(now time.Time, idrRetry, idrTimeout time.Duration) bool {
	if c.hasActivelyReceivingPendingIDR(now, idrRetry, idrTimeout) {
		return false
	}
	return (c.wantIDR && (c.lastIDRSentAt.IsZero() || now.Sub(c.lastIDRSentAt) >= idrRetry/2)) ||
		(c.awaitingIDR && (c.lastIDRSentAt.IsZero() || now.Sub(c.lastIDRSentAt) >= idrRetry))
}

func (c *p2pMediaClient) shouldFlushImmediateFeedback(now, lastAt time.Time) bool {
	fbFloor := c.feedbackFloor()
	if now.Sub(lastAt) < fbFloor {
		return false
	}
	rttMs, rttSampled := c.currentRttState()
	_, idrTimeout, nackRetry, idrRetry := clientTimingForPath(rttMs, c.isLanPeer, rttSampled)
	if c.shouldRequestIDR(now, idrRetry, idrTimeout) {
		return true
	}
	return len(c.collectPendingNacks(now, fbFloor, nackRetry, false, 1)) > 0
}

func (c *p2pMediaClient) sendFeedback(now time.Time) {
	fbFloor := c.feedbackFloor()
	rttMs, rttSampled := c.currentRttState()
	_, idrTimeout, nackRetry, idrRetry := clientTimingForPath(rttMs, c.isLanPeer, rttSampled)

	c.statMu.Lock()
	echoSendMs := c.latestEchoSendMs
	var echoDelayMs uint16
	if !c.latestEchoRxAt.IsZero() {
		d := now.Sub(c.latestEchoRxAt).Milliseconds()
		if d < 0 {
			d = 0
		} else if d > 65535 {
			d = 65535
		}
		echoDelayMs = uint16(d)
	}
	owdX10 := int32(c.owdDeltaEWMA * 10.0)
	rawLoss := c.rawLossPct
	if c.lastEffEvalAt.IsZero() {
		c.lastEffEvalAt = now
	}
	if c.winGroupsTotal >= 12 || (c.winGroupsTotal > 0 && now.Sub(c.lastEffEvalAt) >= 400*time.Millisecond) {
		effLoss := float64(c.winGroupsFailed) * 100.0 / float64(c.winGroupsTotal)
		c.effLossPct = c.effLossPct*0.45 + effLoss*0.55
		c.winGroupsTotal = 0
		c.winGroupsFailed = 0
		c.lastEffEvalAt = now
	} else if now.Sub(c.lastEffEvalAt) >= 400*time.Millisecond {
		c.effLossPct *= 0.70
		c.lastEffEvalAt = now
	}
	effOut := c.effLossPct
	deliv := c.deliveredFrames
	reqIdrCb := c.onRequestIDR
	c.statMu.Unlock()

	c.inMu.Lock()
	ackedDisc := c.hostAckSeq
	c.inMu.Unlock()

	// Collect pending NACKs ordered by oldest frame first (including unseen frames/groups).
	nacks := c.collectPendingNacks(now, fbFloor, nackRetry, true, mediaMaxNackEntries)

	var fbFlags byte
	if c.shouldRequestIDR(now, idrRetry, idrTimeout) {
		fbFlags |= mediaFeedbackFlagIDR
		c.lastIDRSentAt = now
		c.wantIDR = false
		if reqIdrCb != nil {
			reqIdrCb()
		}
	}

	pkt := make([]byte, 29+len(nacks)*10)
	pkt[0] = mediaPktFeedback
	binary.BigEndian.PutUint32(pkt[1:5], echoSendMs)
	binary.BigEndian.PutUint16(pkt[5:7], echoDelayMs)
	binary.BigEndian.PutUint32(pkt[7:11], uint32(owdX10))
	binary.BigEndian.PutUint32(pkt[11:15], deliv)
	binary.BigEndian.PutUint16(pkt[15:17], clampPercentX100(rawLoss))
	binary.BigEndian.PutUint16(pkt[17:19], clampPercentX100(effOut))
	binary.BigEndian.PutUint32(pkt[19:23], ackedDisc)
	binary.BigEndian.PutUint32(pkt[23:27], c.highestContigSeq)
	pkt[27] = fbFlags
	pkt[28] = uint8(len(nacks))
	for i, n := range nacks {
		off := 29 + i*10
		binary.BigEndian.PutUint32(pkt[off:off+4], n.frameSeq)
		pkt[off+4] = n.gIdx
		pkt[off+5] = n.need
		binary.BigEndian.PutUint32(pkt[off+6:off+10], n.bitmap)
	}

	_, wire := c.cipher.Seal(pkt)
	if c.mux.SendRawAddr(wire, c.peerAddr) == nil {
		c.bytesSent.Add(uint64(len(wire)))
	}
}

func normalizeMediaPeerAddr(addr net.Addr) net.Addr {
	if addr == nil {
		return nil
	}
	switch v := addr.(type) {
	case *relayMuxAddr:
		if v == nil || v.server == nil {
			return nil
		}
		norm := normalizeUDPAddr(v.server)
		if norm == nil {
			return nil
		}
		return &relayMuxAddr{
			server: norm,
			slotID: v.slotID,
		}
	case *net.UDPAddr:
		if v == nil {
			return nil
		}
		return normalizeUDPAddr(v)
	default:
		return addr
	}
}

func cloneMediaPeerAddr(addr net.Addr) net.Addr {
	if addr == nil {
		return nil
	}
	switch v := addr.(type) {
	case *relayMuxAddr:
		if v == nil || v.server == nil {
			return nil
		}
		return &relayMuxAddr{
			server: copyUDPAddr(v.server),
			slotID: v.slotID,
		}
	case *net.UDPAddr:
		if v == nil {
			return nil
		}
		return copyUDPAddr(v)
	default:
		return addr
	}
}

func mediaPeerAddrEqual(a, b net.Addr) bool {
	if a == nil || b == nil {
		return false
	}
	switch va := a.(type) {
	case *relayMuxAddr:
		vb, ok := b.(*relayMuxAddr)
		if !ok || va == nil || vb == nil || va.server == nil || vb.server == nil {
			return false
		}
		return va.slotID == vb.slotID && va.server.Port == vb.server.Port && va.server.IP.Equal(vb.server.IP)
	case *net.UDPAddr:
		vb, ok := b.(*net.UDPAddr)
		if !ok || va == nil || vb == nil {
			return false
		}
		return va.Port == vb.Port && va.IP.Equal(vb.IP)
	default:
		return a.Network() == b.Network() && a.String() == b.String()
	}
}

func isMediaLANPeer(addr net.Addr, forceRelay bool) bool {
	if forceRelay || addr == nil {
		return false
	}
	if _, isMux := addr.(*relayMuxAddr); isMux {
		return false
	}
	if ua, ok := addr.(*net.UDPAddr); ok && ua != nil {
		return isSameLANPeer(ua)
	}
	return false
}

func (c *p2pMediaClient) SetHostAckDiscreteSeq(seq uint32) {
	c.inMu.Lock()
	if seq > c.hostAckSeq {
		c.hostAckSeq = seq
	}
	cut := 0
	for cut < len(c.discQueue) && c.discQueue[cut].seq <= c.hostAckSeq {
		cut++
	}
	if cut > 0 {
		c.discQueue = append([]queuedDiscreteEvent(nil), c.discQueue[cut:]...)
	}
	c.inMu.Unlock()
}

func clampPercentX100(pct float64) uint16 {
	if pct <= 0 {
		return 0
	}
	v := int(pct*100.0 + 0.5)
	if v > 65535 {
		v = 65535
	}
	return uint16(v)
}
