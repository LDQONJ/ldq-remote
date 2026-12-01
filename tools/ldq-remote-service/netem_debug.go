package tunnel

import (
	"container/heap"
	"encoding/json"
	"fmt"
	mrand "math/rand"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// NetemProfile defines bidirectional (with optional uplink override) network impairment parameters
// shared by the live Android P2P debug simulator and the offline end-to-end benchmark harness.
type NetemProfile struct {
	Preset             string  `json:"preset"`
	LossPct            float64 `json:"lossPct"`
	BurstLen           float64 `json:"burstLen"`
	DelayMs            float64 `json:"delayMs"`
	JitterMs           float64 `json:"jitterMs"`
	ReorderPct         float64 `json:"reorderPct"`
	BwKbps             int     `json:"bwKbps"`
	QueueMs            int     `json:"queueMs"`
	SpikeMs            float64 `json:"spikeMs"`
	SpikeEveryMs       int     `json:"spikeEveryMs"`
	SpikeDurationMs    int     `json:"spikeDurationMs"`
	BlackoutEveryMs    int     `json:"blackoutEveryMs"`
	BlackoutDurationMs int     `json:"blackoutDurationMs"`

	UplinkDelayMs  float64 `json:"uplinkDelayMs,omitempty"`
	UplinkLossPct  float64 `json:"uplinkLossPct,omitempty"`
	UplinkBurstLen float64 `json:"uplinkBurstLen,omitempty"`
	UplinkBwKbps   int     `json:"uplinkBwKbps,omitempty"`
}

// IsEnabled reports whether this profile injects any active impairment.
func (p NetemProfile) IsEnabled() bool {
	if p.Preset == "" || strings.EqualFold(p.Preset, "off") || strings.EqualFold(p.Preset, "none") {
		return p.LossPct > 0 ||
			p.DelayMs > 0 ||
			p.JitterMs > 0 ||
			p.ReorderPct > 0 ||
			p.BwKbps > 0 ||
			(p.SpikeMs > 0 && p.SpikeEveryMs > 0 && p.SpikeDurationMs > 0) ||
			(p.BlackoutEveryMs > 0 && p.BlackoutDurationMs > 0) ||
			p.UplinkDelayMs > 0 ||
			p.UplinkLossPct > 0 ||
			p.UplinkBwKbps > 0
	}
	return true
}

func presetNetemProfile(name string) (NetemProfile, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "off", "none", "0", "false":
		return NetemProfile{Preset: "off"}, true
	case "mild_wifi":
		return NetemProfile{
			Preset:     "mild_wifi",
			LossPct:    3,
			BurstLen:   2,
			DelayMs:    25,
			JitterMs:   15,
			ReorderPct: 1,
			BwKbps:     12000,
			QueueMs:    120,
		}, true
	case "lossy_5g":
		return NetemProfile{
			Preset:     "lossy_5g",
			LossPct:    10,
			BurstLen:   4,
			DelayMs:    45,
			JitterMs:   25,
			ReorderPct: 3,
			BwKbps:     8000,
			QueueMs:    150,
		}, true
	case "heavy_burst":
		return NetemProfile{
			Preset:     "heavy_burst",
			LossPct:    18,
			BurstLen:   6,
			DelayMs:    70,
			JitterMs:   40,
			ReorderPct: 5,
			BwKbps:     4000,
			QueueMs:    180,
		}, true
	case "low_bw_2m":
		return NetemProfile{
			Preset:   "low_bw_2m",
			LossPct:  2,
			BurstLen: 2,
			DelayMs:  40,
			JitterMs: 15,
			BwKbps:   2000,
			QueueMs:  160,
		}, true
	case "spike_1000ms":
		return NetemProfile{
			Preset:          "spike_1000ms",
			LossPct:         3,
			BurstLen:        2,
			DelayMs:         35,
			JitterMs:        20,
			ReorderPct:      1,
			BwKbps:          8000,
			QueueMs:         250,
			SpikeMs:         480,
			SpikeEveryMs:    6000,
			SpikeDurationMs: 1500,
		}, true
	case "blackout_3s":
		return NetemProfile{
			Preset:             "blackout_3s",
			LossPct:            2,
			BurstLen:           2,
			DelayMs:            30,
			JitterMs:           10,
			BwKbps:             10000,
			QueueMs:            150,
			BlackoutEveryMs:    10000,
			BlackoutDurationMs: 3000,
		}, true
	default:
		return NetemProfile{}, false
	}
}

func sanitizeNetemProfile(p NetemProfile) NetemProfile {
	p.LossPct = clampFloat(p.LossPct, 0, 100)
	p.UplinkLossPct = clampFloat(p.UplinkLossPct, 0, 100)
	p.ReorderPct = clampFloat(p.ReorderPct, 0, 100)
	if p.BurstLen < 0 {
		p.BurstLen = 0
	}
	if p.UplinkBurstLen < 0 {
		p.UplinkBurstLen = 0
	}
	if p.DelayMs < 0 {
		p.DelayMs = 0
	}
	if p.UplinkDelayMs < 0 {
		p.UplinkDelayMs = 0
	}
	if p.JitterMs < 0 {
		p.JitterMs = 0
	}
	if p.BwKbps < 0 {
		p.BwKbps = 0
	}
	if p.UplinkBwKbps < 0 {
		p.UplinkBwKbps = 0
	}
	if p.QueueMs <= 0 && (p.BwKbps > 0 || p.UplinkBwKbps > 0) {
		p.QueueMs = 200
	}
	if p.SpikeMs < 0 {
		p.SpikeMs = 0
	}
	if p.SpikeEveryMs < 0 {
		p.SpikeEveryMs = 0
	}
	if p.SpikeDurationMs < 0 {
		p.SpikeDurationMs = 0
	}
	if p.BlackoutEveryMs < 0 {
		p.BlackoutEveryMs = 0
	}
	if p.BlackoutDurationMs < 0 {
		p.BlackoutDurationMs = 0
	}
	if !p.IsEnabled() {
		return NetemProfile{Preset: "off"}
	}
	if p.Preset == "" || strings.EqualFold(p.Preset, "off") || strings.EqualFold(p.Preset, "none") {
		p.Preset = "custom"
	}
	return p
}

// ParseNetemSpec parses a preset name ("off", "mild_wifi", "lossy_5g", "heavy_burst",
// "low_bw_2m", "spike_1000ms", "blackout_3s") or a custom JSON NetemProfile.
func ParseNetemSpec(spec string) (NetemProfile, error) {
	trimmed := strings.TrimSpace(spec)
	if !strings.HasPrefix(trimmed, "{") {
		if p, ok := presetNetemProfile(trimmed); ok {
			return p, nil
		}
		return NetemProfile{}, fmt.Errorf("unknown netem preset %q", trimmed)
	}

	var rawMeta struct {
		Preset string `json:"preset"`
	}
	if err := json.Unmarshal([]byte(trimmed), &rawMeta); err != nil {
		return NetemProfile{}, fmt.Errorf("invalid netem json: %w", err)
	}

	var base NetemProfile
	presetName := strings.TrimSpace(rawMeta.Preset)
	if presetName == "" || strings.EqualFold(presetName, "custom") {
		base = NetemProfile{Preset: "custom"}
	} else if p, ok := presetNetemProfile(presetName); ok {
		base = p
	} else {
		return NetemProfile{}, fmt.Errorf("unknown netem preset %q", presetName)
	}

	if err := json.Unmarshal([]byte(trimmed), &base); err != nil {
		return NetemProfile{}, fmt.Errorf("invalid netem json: %w", err)
	}
	return sanitizeNetemProfile(base), nil
}

type netemDirParams struct {
	lossPct            float64
	burstLen           float64
	delayMs            float64
	jitterMs           float64
	reorderPct         float64
	bwKbps             int
	queueMs            int
	spikeMs            float64
	spikeEveryMs       int
	spikeDurationMs    int
	blackoutEveryMs    int
	blackoutDurationMs int
}

func extractDirParams(p NetemProfile, isUplink bool) netemDirParams {
	d := netemDirParams{
		lossPct:            p.LossPct,
		burstLen:           p.BurstLen,
		delayMs:            p.DelayMs,
		jitterMs:           p.JitterMs,
		reorderPct:         p.ReorderPct,
		bwKbps:             p.BwKbps,
		queueMs:            p.QueueMs,
		spikeMs:            p.SpikeMs,
		spikeEveryMs:       p.SpikeEveryMs,
		spikeDurationMs:    p.SpikeDurationMs,
		blackoutEveryMs:    p.BlackoutEveryMs,
		blackoutDurationMs: p.BlackoutDurationMs,
	}
	if isUplink {
		if p.UplinkLossPct > 0 {
			d.lossPct = p.UplinkLossPct
		}
		if p.UplinkBurstLen > 0 {
			d.burstLen = p.UplinkBurstLen
		}
		if p.UplinkDelayMs > 0 {
			d.delayMs = p.UplinkDelayMs
		}
		if p.UplinkBwKbps > 0 {
			d.bwKbps = p.UplinkBwKbps
		}
	}
	return d
}

// NetemPipeStats summarizes packet impairments observed on a single netemPipe.
type NetemPipeStats struct {
	Submitted       uint64
	Delivered       uint64
	DroppedLoss     uint64
	DroppedQueue    uint64
	DroppedBlackout uint64
	Reordered       uint64
	Spiked          uint64
}

type netemScheduledPkt struct {
	deliverAt time.Time
	seq       uint64
	data      []byte
	addr      *net.UDPAddr
	deliverFn func(data []byte, addr *net.UDPAddr)
}

type netemHeap []netemScheduledPkt

func (h netemHeap) Len() int { return len(h) }
func (h netemHeap) Less(i, j int) bool {
	if !h[i].deliverAt.Equal(h[j].deliverAt) {
		return h[i].deliverAt.Before(h[j].deliverAt)
	}
	return h[i].seq < h[j].seq
}
func (h netemHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *netemHeap) Push(x any)         { *h = append(*h, x.(netemScheduledPkt)) }
func (h *netemHeap) Pop() any           { old := *h; n := len(old); x := old[n-1]; *h = old[:n-1]; return x }

const maxNetemQueueItems = 4096

// netemPipe simulates packet loss (independent or Gilbert-Elliott bursts), finite-queue bandwidth
// pacing, delay/jitter, periodic latency spikes, out-of-order delivery, and blackouts using one
// background timer goroutine and a min-heap.
type netemPipe struct {
	mu            sync.Mutex
	params        netemDirParams
	epoch         time.Time
	rng           *mrand.Rand
	inBadState    bool
	nextFree      time.Time
	lastDeliver   time.Time
	blackoutUntil time.Time
	seqGen        uint64
	heap          netemHeap
	stats         NetemPipeStats
	closed        bool

	notifyCh chan struct{}
	stopCh   chan struct{}
	doneCh   chan struct{}
}

func newNetemPipe(params netemDirParams, epoch time.Time, seed int64) *netemPipe {
	p := &netemPipe{
		params:   params,
		epoch:    epoch,
		rng:      mrand.New(mrand.NewSource(seed)),
		notifyCh: make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	heap.Init(&p.heap)
	go p.run()
	return p
}

func (p *netemPipe) UpdateParams(params netemDirParams, resetEpoch time.Time) {
	p.mu.Lock()
	p.params = params
	if !resetEpoch.IsZero() {
		p.epoch = resetEpoch
	}
	p.inBadState = false
	p.mu.Unlock()
}

func (p *netemPipe) TriggerBlackout(d time.Duration) {
	p.mu.Lock()
	if d <= 0 {
		p.blackoutUntil = time.Time{}
	} else {
		p.blackoutUntil = time.Now().Add(d)
	}
	p.mu.Unlock()
}

func (p *netemPipe) Stats() NetemPipeStats {
	p.mu.Lock()
	st := p.stats
	p.mu.Unlock()
	return st
}

func (p *netemPipe) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.heap = nil
	close(p.stopCh)
	p.mu.Unlock()
	<-p.doneCh
}

func (p *netemPipe) isPeriodicWindowActiveLocked(now time.Time, everyMs, durMs int) bool {
	if everyMs <= 0 || durMs <= 0 || now.Before(p.epoch) {
		return false
	}
	every := time.Duration(everyMs) * time.Millisecond
	dur := time.Duration(durMs) * time.Millisecond
	if dur >= every {
		return true
	}
	elapsed := now.Sub(p.epoch)
	phase := elapsed % every
	// Place periodic windows mid-cycle so initial session handshake at t=0 establishes cleanly.
	startOffset := (every - dur) / 2
	return phase >= startOffset && phase < startOffset+dur
}

func (p *netemPipe) inBlackoutLocked(now time.Time) bool {
	if !p.blackoutUntil.IsZero() && now.Before(p.blackoutUntil) {
		return true
	}
	return p.isPeriodicWindowActiveLocked(now, p.params.blackoutEveryMs, p.params.blackoutDurationMs)
}

func (p *netemPipe) inSpikeLocked(now time.Time) bool {
	if p.params.spikeMs <= 0 {
		return false
	}
	return p.isPeriodicWindowActiveLocked(now, p.params.spikeEveryMs, p.params.spikeDurationMs)
}

func (p *netemPipe) shouldDropPacketLocked() bool {
	loss := p.params.lossPct / 100.0
	if loss <= 0 {
		p.inBadState = false
		return false
	}
	if loss >= 1.0 {
		p.inBadState = true
		return true
	}
	burst := p.params.burstLen
	if burst <= 1.0 {
		p.inBadState = false
		return p.rng.Float64() < loss
	}
	// Gilbert-Elliott two-state Markov chain calibrated to exact steady-state lossPct and burstLen:
	//   q = P(B -> G) = 1 / B
	//   p_gb = P(G -> B) = (loss * q) / (1 - loss)
	q := 1.0 / burst
	if q > 1.0 {
		q = 1.0
	}
	if p.inBadState {
		if p.rng.Float64() < q {
			p.inBadState = false
			return false
		}
		return true
	}
	pGB := (loss * q) / (1.0 - loss)
	if pGB > 1.0 {
		pGB = 1.0
	}
	if p.rng.Float64() < pGB {
		p.inBadState = true
		return true
	}
	return false
}

// ShouldDropSynchronously evaluates blackout and packet loss for paths that cannot defer delivery
// asynchronously (such as ReadFrom for non-media QUIC packets).
func (p *netemPipe) ShouldDropSynchronously(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.stats.Submitted++
	if p.inBlackoutLocked(now) {
		p.stats.DroppedBlackout++
		return true
	}
	if p.shouldDropPacketLocked() {
		p.stats.DroppedLoss++
		return true
	}
	p.stats.Delivered++
	return false
}

func (p *netemPipe) Submit(data []byte, addr *net.UDPAddr, deliverFn func([]byte, *net.UDPAddr)) {
	if deliverFn == nil {
		return
	}
	now := time.Now()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.stats.Submitted++
	if p.inBlackoutLocked(now) {
		p.stats.DroppedBlackout++
		p.mu.Unlock()
		return
	}
	if p.shouldDropPacketLocked() {
		p.stats.DroppedLoss++
		p.mu.Unlock()
		return
	}

	var txDur time.Duration
	startTx := now
	if p.params.bwKbps > 0 {
		wireBytes := len(data) + 42 // IPv4/UDP/Ethernet header overhead approximation
		txDur = time.Duration(float64(wireBytes) * 8.0 / (float64(p.params.bwKbps) * 1000.0) * float64(time.Second))
		if p.nextFree.After(now) {
			queueWait := p.nextFree.Sub(now)
			if p.params.queueMs > 0 && queueWait > time.Duration(p.params.queueMs)*time.Millisecond {
				p.stats.DroppedQueue++
				p.mu.Unlock()
				return
			}
			startTx = p.nextFree
		}
		p.nextFree = startTx.Add(txDur)
	}

	propDelay := time.Duration(p.params.delayMs * float64(time.Millisecond))
	if p.inSpikeLocked(now) {
		propDelay += time.Duration(p.params.spikeMs * float64(time.Millisecond))
		p.stats.Spiked++
	}
	var jitter time.Duration
	if p.params.jitterMs > 0 {
		maxJitNs := int64(p.params.jitterMs * float64(time.Millisecond))
		if maxJitNs > 0 {
			jitter = time.Duration(p.rng.Int63n(maxJitNs + 1))
		}
	}

	deliverAt := startTx.Add(txDur).Add(propDelay).Add(jitter)
	isReordered := p.params.reorderPct > 0 && p.rng.Float64()*100.0 < p.params.reorderPct
	if isReordered {
		// Delay this packet slightly behind subsequent FIFO traffic so true out-of-order arrives.
		deliverAt = deliverAt.Add(time.Duration(12+p.rng.Intn(22)) * time.Millisecond)
		p.stats.Reordered++
	} else {
		if !p.lastDeliver.IsZero() && deliverAt.Before(p.lastDeliver) {
			deliverAt = p.lastDeliver
		}
		p.lastDeliver = deliverAt
	}

	if len(p.heap) >= maxNetemQueueItems {
		p.stats.DroppedQueue++
		p.mu.Unlock()
		return
	}

	p.seqGen++
	seq := p.seqGen
	heap.Push(&p.heap, netemScheduledPkt{
		deliverAt: deliverAt,
		seq:       seq,
		data:      data,
		addr:      addr,
		deliverFn: deliverFn,
	})
	needWake := p.heap[0].seq == seq
	p.mu.Unlock()

	if needWake {
		select {
		case p.notifyCh <- struct{}{}:
		default:
		}
	}
}

func (p *netemPipe) run() {
	defer close(p.doneCh)
	var timer *time.Timer
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
	defer stopTimer()

	for {
		now := time.Now()
		var ready []netemScheduledPkt
		var waitDur time.Duration = -1

		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return
		}
		for len(p.heap) > 0 && !p.heap[0].deliverAt.After(now) {
			ready = append(ready, heap.Pop(&p.heap).(netemScheduledPkt))
			p.stats.Delivered++
		}
		if len(p.heap) > 0 {
			waitDur = p.heap[0].deliverAt.Sub(now)
			if waitDur < 0 {
				waitDur = 0
			}
		}
		p.mu.Unlock()

		for _, item := range ready {
			item.deliverFn(item.data, item.addr)
		}
		if len(ready) > 0 {
			continue
		}

		if waitDur < 0 {
			select {
			case <-p.stopCh:
				return
			case <-p.notifyCh:
			}
			continue
		}

		if timer == nil {
			timer = time.NewTimer(waitDur)
		} else {
			stopTimer()
			timer.Reset(waitDur)
		}
		select {
		case <-p.stopCh:
			return
		case <-p.notifyCh:
		case <-timer.C:
		}
	}
}

type mediaNetemController struct {
	profile  NetemProfile
	peerAddr *net.UDPAddr
	downlink *netemPipe
	uplink   *netemPipe
	quicPipe *netemPipe
}

func newMediaNetemController(profile NetemProfile, peer *net.UDPAddr) *mediaNetemController {
	epoch := time.Now()
	downParams := extractDirParams(profile, false)
	upParams := extractDirParams(profile, true)
	return &mediaNetemController{
		profile:  profile,
		peerAddr: copyUDPAddr(peer),
		downlink: newNetemPipe(downParams, epoch, 1001),
		uplink:   newNetemPipe(upParams, epoch, 2002),
		quicPipe: newNetemPipe(downParams, epoch, 3003),
	}
}

func (c *mediaNetemController) matchesPeer(addr *net.UDPAddr) bool {
	if c == nil || addr == nil {
		return false
	}
	if c.peerAddr == nil {
		return true
	}
	return c.peerAddr.Port == addr.Port && c.peerAddr.IP.Equal(addr.IP)
}

func (c *mediaNetemController) shouldDropInboundQuic() bool {
	if c == nil || c.quicPipe == nil {
		return false
	}
	return c.quicPipe.ShouldDropSynchronously(time.Now())
}

func (c *mediaNetemController) Close() {
	if c == nil {
		return
	}
	if c.downlink != nil {
		c.downlink.Close()
	}
	if c.uplink != nil {
		c.uplink.Close()
	}
	if c.quicPipe != nil {
		c.quicPipe.Close()
	}
}

// NetemUDPProxy forwards bidirectional UDP packets (QUIC + AEAD media) between client and host
// through synchronized downlink and uplink netemPipes.
type NetemUDPProxy struct {
	conn     *net.UDPConn
	hostAddr *net.UDPAddr
	epoch    time.Time
	downlink *netemPipe
	uplink   *netemPipe

	peerMu     sync.Mutex
	clientAddr *net.UDPAddr

	closeOnce sync.Once
	stopCh    chan struct{}
	doneCh    chan struct{}
	droppedTx atomic.Uint64
}

// StartNetemUDPProxy starts a bidirectional UDP proxy targeting hostAddr under profile.
func StartNetemUDPProxy(profile NetemProfile, hostAddr *net.UDPAddr) (*NetemUDPProxy, *net.UDPAddr, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		return nil, nil, err
	}
	_ = conn.SetReadBuffer(4 << 20)
	_ = conn.SetWriteBuffer(4 << 20)
	epoch := time.Now()
	downParams := extractDirParams(profile, false)
	upParams := extractDirParams(profile, true)
	proxy := &NetemUDPProxy{
		conn:     conn,
		hostAddr: copyUDPAddr(hostAddr),
		epoch:    epoch,
		downlink: newNetemPipe(downParams, epoch, 4101),
		uplink:   newNetemPipe(upParams, epoch, 4202),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go proxy.readLoop()
	return proxy, copyUDPAddr(conn.LocalAddr().(*net.UDPAddr)), nil
}

// UpdateProfile updates both downlink and uplink netem parameters without tearing down sockets.
func (p *NetemUDPProxy) UpdateProfile(profile NetemProfile) {
	if p == nil {
		return
	}
	clean := sanitizeNetemProfile(profile)
	now := time.Now()
	if p.downlink != nil {
		p.downlink.UpdateParams(extractDirParams(clean, false), now)
	}
	if p.uplink != nil {
		p.uplink.UpdateParams(extractDirParams(clean, true), now)
	}
}

// TriggerBlackout drops all traffic in both directions for d.
func (p *NetemUDPProxy) TriggerBlackout(d time.Duration) {
	if p == nil {
		return
	}
	if p.downlink != nil {
		p.downlink.TriggerBlackout(d)
	}
	if p.uplink != nil {
		p.uplink.TriggerBlackout(d)
	}
}

// Stats returns downlink and uplink netem counters.
func (p *NetemUDPProxy) Stats() (downlink NetemPipeStats, uplink NetemPipeStats) {
	if p == nil {
		return
	}
	if p.downlink != nil {
		downlink = p.downlink.Stats()
	}
	if p.uplink != nil {
		uplink = p.uplink.Stats()
	}
	return downlink, uplink
}

// Close stops the proxy and releases its UDP socket and scheduler goroutines.
func (p *NetemUDPProxy) Close() {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		close(p.stopCh)
		_ = p.conn.Close()
		<-p.doneCh
		if p.downlink != nil {
			p.downlink.Close()
		}
		if p.uplink != nil {
			p.uplink.Close()
		}
	})
}

func (p *NetemUDPProxy) readLoop() {
	defer close(p.doneCh)
	var buf [4096]byte
	for {
		n, remote, err := p.conn.ReadFromUDP(buf[:])
		if err != nil {
			return
		}
		cp := make([]byte, n)
		copy(cp, buf[:n])

		fromHost := p.hostAddr != nil && remote.Port == p.hostAddr.Port && remote.IP.Equal(p.hostAddr.IP)
		if fromHost {
			p.peerMu.Lock()
			dst := copyUDPAddr(p.clientAddr)
			p.peerMu.Unlock()
			if dst == nil {
				continue
			}
			p.downlink.Submit(cp, dst, p.writePacket)
			continue
		}

		p.peerMu.Lock()
		p.clientAddr = copyUDPAddr(remote)
		p.peerMu.Unlock()
		p.uplink.Submit(cp, copyUDPAddr(p.hostAddr), p.writePacket)
	}
}

func (p *NetemUDPProxy) writePacket(b []byte, dst *net.UDPAddr) {
	if dst == nil {
		return
	}
	if _, err := p.conn.WriteToUDP(b, dst); err != nil {
		p.droppedTx.Add(1)
	}
}
