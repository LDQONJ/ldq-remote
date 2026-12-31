package tunnel

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"strings"
	"sync"
	"time"
)

// punchBurstPacer smooths UDP hole-punch bursts using deadline-based pacing so a
// coarse OS timer (e.g. ~15.6ms Windows tick if high-res timer is unavailable) catches
// up instead of stalling a scan pass, while still bounding micro-bursts to avoid router drops.
type punchBurstPacer struct {
	burst      int
	interval   time.Duration
	maxLag     time.Duration
	inBurst    int
	nextDue    time.Time
	nowFn      func() time.Time
	sleepCtxFn func(ctx context.Context, d time.Duration) bool
}

func newPunchBurstPacer(burst int, interval time.Duration) *punchBurstPacer {
	if burst <= 0 {
		burst = 4
	}
	if interval <= 0 {
		interval = time.Millisecond
	}
	return &punchBurstPacer{
		burst:      burst,
		interval:   interval,
		maxLag:     12 * interval,
		nowFn:      time.Now,
		sleepCtxFn: sleepWithContext,
	}
}

func (p *punchBurstPacer) Pace(ctx context.Context) bool {
	if p == nil {
		return ctx == nil || ctx.Err() == nil
	}
	p.inBurst++
	if p.inBurst < p.burst {
		return ctx == nil || ctx.Err() == nil
	}
	p.inBurst = 0
	now := p.nowFn()
	if p.nextDue.IsZero() {
		p.nextDue = now.Add(p.interval)
	} else {
		p.nextDue = p.nextDue.Add(p.interval)
	}
	if wait := p.nextDue.Sub(now); wait > 0 {
		if !p.sleepCtxFn(ctx, wait) {
			return false
		}
		after := p.nowFn()
		if p.maxLag > 0 && after.Sub(p.nextDue) > p.maxLag {
			p.nextDue = after.Add(-p.maxLag)
		}
		return true
	}
	if p.maxLag > 0 && now.Sub(p.nextDue) > p.maxLag {
		p.nextDue = now.Add(-p.maxLag)
	}
	return ctx == nil || ctx.Err() == nil
}

const (
	aggressiveEasySymPoolSize        = 32
	aggressiveHardSymPoolSize        = 64
	aggressiveP2POnlyHardSymPoolSize = 128
	aggressiveHostPoolMaxSize        = 256
	aggressiveEasySymMaxSpan         = 128
	aggressiveHardSymMaxSpan         = 1024
	aggressiveMaxSprayDurMs          = 5000
	prePunchedSocketTTL              = 25 * time.Second
	ephemeralPunchAcceptTimeout      = 30 * time.Second
)

var prePunchedTTL = prePunchedSocketTTL

var (
	testHardSymPortTable   func() []uint16
	testOpenHostPoolSocket func(bindIP string, target *net.UDPAddr) (*net.UDPConn, error)
)

var (
	shuffledPunchPortsOnce sync.Once
	shuffledPunchPorts     []uint16
)

func getShuffledPunchPorts() []uint16 {
	shuffledPunchPortsOnce.Do(func() {
		ports := make([]uint16, 0, 65535-1024+1)
		for p := 1024; p <= 65535; p++ {
			ports = append(ports, uint16(p))
		}
		rng := rand.New(rand.NewSource(time.Now().UnixNano() ^ 0x4C445150))
		rng.Shuffle(len(ports), func(i, j int) {
			ports[i], ports[j] = ports[j], ports[i]
		})
		shuffledPunchPorts = ports
	})
	return shuffledPunchPorts
}

func sanitizePunchID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > 32 {
		trimmed = trimmed[:32]
	}
	var sb strings.Builder
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '-' || c == '_' {
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

func validateAggressiveTargetIP(planIP string, fallback *net.UDPAddr, allowLoopback bool) net.IP {
	clean := strings.Trim(strings.TrimSpace(planIP), "[]")
	if clean != "" {
		if parsed := net.ParseIP(clean).To4(); parsed != nil {
			ip := net.IPv4(parsed[0], parsed[1], parsed[2], parsed[3]).To4()
			if isPublicRoutableIPv4(ip) {
				return ip
			}
			if fallback != nil && fallback.IP != nil {
				if fb4 := fallback.IP.To4(); fb4 != nil && fb4.Equal(ip) {
					return ip
				}
			}
			if allowLoopback && ip.IsLoopback() {
				return ip
			}
			if ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127 {
				return ip
			}
		}
	}
	if fallback != nil && fallback.IP != nil {
		if fb4 := fallback.IP.To4(); fb4 != nil {
			ip := net.IPv4(fb4[0], fb4[1], fb4[2], fb4[3]).To4()
			if isPublicRoutableIPv4(ip) || (allowLoopback && ip.IsLoopback()) || (ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127) {
				return ip
			}
		}
	}
	return nil
}

func buildAggressiveScanPorts(plan *AggressivePunchPlan) []int {
	if plan == nil {
		return nil
	}
	switch plan.Action {
	case "easy_sym":
		span := plan.PortSpan
		if span <= 0 {
			span = 64
		}
		if span > aggressiveEasySymMaxSpan {
			span = aggressiveEasySymMaxSpan
		}
		base := plan.BasePort
		if base <= 0 || base > 65535 {
			return nil
		}
		seen := make(map[int]bool, span)
		out := make([]int, 0, span)
		addPort := func(p int) {
			if p >= 1 && p <= 65535 && !seen[p] && len(out) < span {
				seen[p] = true
				out = append(out, p)
			}
		}
		switch {
		case plan.StepDir > 0:
			for off := 0; off <= span; off++ {
				addPort(base + off)
			}
		case plan.StepDir < 0:
			for off := 0; off <= span; off++ {
				addPort(base - off)
			}
		default:
			addPort(base)
			for off := 1; len(out) < span; off++ {
				addPort(base + off)
				addPort(base - off)
				if base+off > 65535 && base-off < 1 {
					break
				}
			}
		}
		return out

	case "hard_sym":
		return buildHotZonePlusShuffledPorts(plan, 480, aggressiveHardSymMaxSpan, 45, 360, 78, 65)

	case "host_pool":
		if plan.Round >= 2 {
			// Round 1 already saturated the wide [base..base+519] sequential hot zone.
			// Later rounds keep shifted sequential coverage while allocating more budget to
			// shuffled random ports for pure-random Symmetric NATs.
			return buildHotZonePlusShuffledPorts(plan, 960, 1408, 55, 420, 82, 65)
		}
		return buildHotZonePlusShuffledPorts(plan, 960, 1408, 82, 590, 88, 80)
	}
	return nil
}

func buildHotZonePlusShuffledPorts(
	plan *AggressivePunchPlan,
	defaultSpan, maxSpan, localPct, maxLocal, fwdPct, nearPct int,
) []int {
	span := plan.PortSpan
	if span <= 0 {
		span = defaultSpan
	}
	if span > maxSpan {
		span = maxSpan
	}
	if (plan.Action == "hard_sym" || plan.Action == "host_pool") && testHardSymPortTable != nil {
		if custom := testHardSymPortTable(); len(custom) > 0 {
			start := int(plan.PortSeed) % len(custom)
			out := make([]int, 0, span)
			for i := 0; i < span; i++ {
				out = append(out, int(custom[(start+i)%len(custom)]))
			}
			return out
		}
	}

	seen := make(map[int]bool, span)
	localPorts := make([]int, 0, span)
	addLocal := func(p int) {
		if p >= 1024 && p <= 65535 && !seen[p] && len(localPorts) < span {
			seen[p] = true
			localPorts = append(localPorts, p)
		}
	}
	if base := plan.BasePort; base >= 1024 && base <= 65535 {
		localBudget := (span * localPct) / 100
		if maxLocal > 0 && localBudget > maxLocal {
			localBudget = maxLocal
		}
		fwdBudget := (localBudget * fwdPct) / 100
		bwdBudget := localBudget - fwdBudget
		addLocal(base)
		if plan.Round <= 1 {
			for off := 1; off <= fwdBudget; off++ {
				addLocal(base + off)
			}
		} else {
			nearFwd := (fwdBudget * nearPct) / 100
			for off := 1; off <= nearFwd; off++ {
				addLocal(base + off)
			}
			shiftBudget := fwdBudget - nearFwd
			shiftStart := fwdBudget + (plan.Round-2)*shiftBudget + 1
			for off := 0; off < shiftBudget; off++ {
				addLocal(base + shiftStart + off)
			}
		}
		for off := 1; off <= bwdBudget; off++ {
			addLocal(base - off)
		}
	}

	randNeed := span - len(localPorts)
	randPorts := make([]int, 0, max(randNeed, 0))
	table := getShuffledPunchPorts()
	if len(table) > 0 && randNeed > 0 {
		start := int(plan.PortSeed) % len(table)
		for i := 0; i < len(table) && len(randPorts) < randNeed; i++ {
			p := int(table[(start+i)%len(table)])
			if p >= 1024 && p <= 65535 && !seen[p] {
				seen[p] = true
				randPorts = append(randPorts, p)
			}
		}
	}

	if len(randPorts) == 0 || len(localPorts) == 0 {
		out := make([]int, 0, len(localPorts)+len(randPorts))
		out = append(out, localPorts...)
		out = append(out, randPorts...)
		return out
	}

	// Emit BasePort + immediate near hot-zone first so sequential/small-jump CGNAT hits within
	// the opening milliseconds, then proportionally interleave the remaining hot-zone ports
	// with shuffled random ports so pure-random Symmetric NATs are also probed early in every pass.
	headHot := min(len(localPorts), 32)
	out := make([]int, 0, len(localPorts)+len(randPorts))
	out = append(out, localPorts[:headHot]...)
	remLocal := localPorts[headHot:]
	li, ri := 0, 0
	nL, nR := len(remLocal), len(randPorts)
	for li < nL || ri < nR {
		if li >= nL {
			out = append(out, randPorts[ri:]...)
			break
		}
		if ri >= nR {
			out = append(out, remLocal[li:]...)
			break
		}
		if (li+1)*nR <= (ri+1)*nL {
			out = append(out, remLocal[li])
			li++
		} else {
			out = append(out, randPorts[ri])
			ri++
		}
	}
	return out
}

type punchCoordStreamReq struct {
	Plan       AggressivePunchPlan `json:"plan"`
	LocalAddrs []string            `json:"localAddrs,omitempty"`
}

type punchCoordStreamResp struct {
	Ok         bool                `json:"ok"`
	Candidates []CandidateEndpoint `json:"candidates,omitempty"`
	HostNat    *NATDetectionResult `json:"hostNat,omitempty"`
	Error      string              `json:"error,omitempty"`
}

func writeLenPrefixedJSON(w io.Writer, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(payload) > 64*1024 {
		return fmt.Errorf("payload too large: %d", len(payload))
	}
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

func readLenPrefixedJSON(r io.Reader, out any) error {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	ln := int(binary.BigEndian.Uint16(hdr[:]))
	if ln <= 0 || ln > 64*1024 {
		return fmt.Errorf("invalid frame length %d", ln)
	}
	buf := make([]byte, ln)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, out)
}

type prePunchedEntry struct {
	key       string
	conn      *net.UDPConn
	remote    *net.UDPAddr
	routeKind string
	rttMs     float64
	expiresAt time.Time
	stopCh    chan struct{}
	doneCh    chan struct{}
}

var (
	prePunchedMu      sync.Mutex
	prePunchedSockets = make(map[string]*prePunchedEntry)
)

func prePunchedKey(room, hostFP string) string {
	return strings.TrimSpace(room) + "|" + NormalizeFingerprint(hostFP)
}

func stopPrePunchedEntryLocked(ent *prePunchedEntry, closeConn bool) {
	if ent == nil {
		return
	}
	select {
	case <-ent.stopCh:
	default:
		close(ent.stopCh)
	}
	if ent.conn != nil {
		if closeConn {
			_ = ent.conn.Close()
		} else {
			_ = ent.conn.SetReadDeadline(time.Unix(1, 0))
		}
	}
}

type punchWireCtxKey struct{}

type punchWireOpts struct {
	encrypt        bool
	gentle         bool
	hostFirstDelay time.Duration
}

func withPunchWireOpts(ctx context.Context, encrypt, gentle bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	prev := punchWireOptsFromCtx(ctx)
	prev.encrypt = encrypt
	prev.gentle = gentle
	return context.WithValue(ctx, punchWireCtxKey{}, prev)
}

func withPunchHostFirstDelay(ctx context.Context, delay time.Duration) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if delay < 0 {
		delay = 0
	}
	prev := punchWireOptsFromCtx(ctx)
	prev.hostFirstDelay = delay
	return context.WithValue(ctx, punchWireCtxKey{}, prev)
}

func punchWireOptsFromCtx(ctx context.Context) punchWireOpts {
	if ctx == nil {
		return punchWireOpts{}
	}
	if v, ok := ctx.Value(punchWireCtxKey{}).(punchWireOpts); ok {
		return v
	}
	return punchWireOpts{}
}

func newPunchPacerForOpts(opts punchWireOpts) *punchBurstPacer {
	if opts.gentle {
		return newPunchBurstPacer(1, 4*time.Millisecond)
	}
	return newPunchBurstPacer(2, 2*time.Millisecond)
}

func parkPrePunchedSocket(room, hostFP string, conn *net.UDPConn, remote *net.UDPAddr, routeKind, clientFP, token string, rttMs float64) {
	parkPrePunchedSocketWithEnc(room, hostFP, conn, remote, routeKind, clientFP, token, rttMs, false)
}

func parkPrePunchedSocketWithEnc(room, hostFP string, conn *net.UDPConn, remote *net.UDPAddr, routeKind, clientFP, token string, rttMs float64, encrypted bool) {
	if conn == nil || remote == nil {
		if conn != nil {
			_ = conn.Close()
		}
		return
	}
	key := prePunchedKey(room, hostFP)
	ttl := prePunchedTTL
	if ttl <= 0 {
		ttl = prePunchedSocketTTL
	}
	ent := &prePunchedEntry{
		key:       key,
		conn:      conn,
		remote:    copyUDPAddr(remote),
		routeKind: routeKind,
		rttMs:     rttMs,
		expiresAt: time.Now().Add(ttl),
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}

	prePunchedMu.Lock()
	if prev := prePunchedSockets[key]; prev != nil {
		delete(prePunchedSockets, key)
		stopPrePunchedEntryLocked(prev, true)
	}
	prePunchedSockets[key] = ent
	prePunchedMu.Unlock()

	go func() {
		defer close(ent.doneCh)
		drainDone := make(chan struct{})
		go func() {
			defer close(drainDone)
			buf := make([]byte, 2048)
			for {
				select {
				case <-ent.stopCh:
					return
				default:
				}
				_ = ent.conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
				_, _, err := ent.conn.ReadFromUDP(buf)
				if err != nil {
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						select {
						case <-ent.stopCh:
							return
						default:
							continue
						}
					}
					return
				}
			}
		}()

		ticker := time.NewTicker(400 * time.Millisecond)
		expiry := time.NewTimer(ttl)
		defer ticker.Stop()
		defer expiry.Stop()

		seq := 90000
		sendKeepalive := func() {
			seq++
			ping := ControlPacket{
				Type:            MsgPunchPing,
				Room:            room,
				Role:            "client",
				Mode:            ModeP2P,
				ProbeRoute:      routeKind,
				CertFP:          clientFP,
				Seq:             seq,
				SentNs:          time.Now().UnixNano(),
				AggressivePunch: true,
			}
			if raw, err := encodePunchPacketCompat(ping, "ldq-punch", token, encrypted); err == nil {
				_, _ = ent.conn.WriteToUDP(raw, ent.remote)
			}
		}
		sendKeepalive()

		for {
			select {
			case <-ent.stopCh:
				_ = ent.conn.SetReadDeadline(time.Unix(1, 0))
				<-drainDone
				return
			case <-expiry.C:
				evicted := false
				prePunchedMu.Lock()
				if prePunchedSockets[key] == ent {
					delete(prePunchedSockets, key)
					evicted = true
				}
				prePunchedMu.Unlock()
				if evicted {
					_ = ent.conn.Close()
				} else {
					_ = ent.conn.SetReadDeadline(time.Unix(1, 0))
				}
				<-drainDone
				return
			case <-ticker.C:
				sendKeepalive()
			}
		}
	}()
}

func takePrePunchedSocket(room, hostFP, wantAddr string) (*net.UDPConn, *net.UDPAddr, float64, bool) {
	key := prePunchedKey(room, hostFP)
	prePunchedMu.Lock()
	ent := prePunchedSockets[key]
	if ent == nil {
		prePunchedMu.Unlock()
		return nil, nil, 0, false
	}
	if time.Now().After(ent.expiresAt) || (wantAddr != "" && !sameUDPAddrString(ent.remote.String(), wantAddr)) {
		prePunchedMu.Unlock()
		return nil, nil, 0, false
	}
	delete(prePunchedSockets, key)
	stopPrePunchedEntryLocked(ent, false)
	prePunchedMu.Unlock()

	<-ent.doneCh
	_ = ent.conn.SetReadDeadline(time.Time{})
	return ent.conn, copyUDPAddr(ent.remote), ent.rttMs, true
}

func hasPrePunchedSocket(room, hostFP string) bool {
	key := prePunchedKey(room, hostFP)
	prePunchedMu.Lock()
	defer prePunchedMu.Unlock()
	ent := prePunchedSockets[key]
	return ent != nil && time.Now().Before(ent.expiresAt)
}

func clearPrePunchedSocket(room, hostFP string) {
	key := prePunchedKey(room, hostFP)
	prePunchedMu.Lock()
	ent := prePunchedSockets[key]
	if ent != nil {
		delete(prePunchedSockets, key)
		stopPrePunchedEntryLocked(ent, true)
	}
	prePunchedMu.Unlock()
	if ent != nil {
		<-ent.doneCh
	}
}

type aggressivePoolResult struct {
	conn      *net.UDPConn
	remote    *net.UDPAddr
	rttMs     float64
	encrypted bool
}

func buildSignedPunchPingWithPurpose(room, role, mode, probeRoute, certFP, purpose, secret, punchID string, seq int, sentNs int64) ControlPacket {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	pkt := ControlPacket{
		Type:            MsgPunchPing,
		Room:            room,
		Role:            role,
		Mode:            mode,
		ProbeRoute:      probeRoute,
		CertFP:          certFP,
		Seq:             seq,
		SentNs:          sentNs,
		AggressivePunch: true,
		PunchID:         punchID,
	}
	SignControlPacket(&pkt, purpose, secret)
	return pkt
}

func buildSignedPunchPing(room, role, mode, probeRoute, certFP, token, punchID string, seq int, sentNs int64) ControlPacket {
	return buildSignedPunchPingWithPurpose(room, role, mode, probeRoute, certFP, "ldq-punch", token, punchID, seq, sentNs)
}

func decodeVerifiedPunchControlWithEnc(raw []byte, room, expectedNormFP, purpose, secret string) (ControlPacket, bool, bool) {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	pkt, isEnc, ok := decodePunchPacketCompat(raw, room, expectedNormFP, purpose, secret)
	if !ok {
		return ControlPacket{}, false, false
	}
	if (&ReplayGuard{}).ValidateFreshness(pkt.Timestamp, pkt.Nonce) != nil {
		return ControlPacket{}, false, false
	}
	return pkt, isEnc, true
}

func decodeVerifiedPunchControlWithPurpose(raw []byte, room, expectedNormFP, purpose, secret string) (ControlPacket, bool) {
	pkt, _, ok := decodeVerifiedPunchControlWithEnc(raw, room, expectedNormFP, purpose, secret)
	return pkt, ok
}

func decodeVerifiedPunchControl(raw []byte, room, expectedNormFP, token string) (ControlPacket, bool) {
	return decodeVerifiedPunchControlWithPurpose(raw, room, expectedNormFP, "ldq-punch", token)
}

func runAggressivePunchPool(
	ctx context.Context,
	bindIP string,
	poolSize int,
	duration time.Duration,
	room, clientFP, expectedHostFP, token, punchID string,
	targets []*net.UDPAddr,
	serverProbeTarget *net.UDPAddr,
	serverSecret string,
	onFirstSocketMapped func(pubIP string, basePort int),
) (*aggressivePoolResult, error) {
	return runAggressivePunchPoolWithPurpose(
		ctx, bindIP, poolSize, duration,
		room, clientFP, expectedHostFP, "ldq-punch", token, punchID,
		targets, serverProbeTarget, serverSecret, onFirstSocketMapped,
	)
}

func probeSocketMultiEgressEndpoints(
	ctx context.Context,
	bindIP string,
	conn *net.UDPConn,
	room, fp, serverSecret string,
	serverProbeTarget *net.UDPAddr,
	stunSpecs []string,
	allowLoopback bool,
	allowPrivateLocalFallback bool,
) (mappedIP string, mappedPort int, extraAddrs []string) {
	if conn == nil {
		return "", 0, nil
	}
	if la, ok := conn.LocalAddr().(*net.UDPAddr); ok && la != nil {
		if allowPrivateLocalFallback {
			if la.Port > 0 {
				mappedPort = la.Port
			}
			if la.IP != nil && !la.IP.IsUnspecified() {
				mappedIP = la.IP.String()
			}
		} else if la.IP != nil && isPublicRoutableIPv4(la.IP) && la.Port > 0 {
			mappedIP = la.IP.String()
			mappedPort = la.Port
		}
	}

	var allObs []*net.UDPAddr
	var srvObs *net.UDPAddr
	if serverProbeTarget != nil {
		if obs := querySingleSocketServerMapped(ctx, conn, room, fp, serverSecret, serverProbeTarget); obs != nil {
			srvObs = obs
			allObs = append(allObs, obs)
			if obs.IP != nil && !obs.IP.IsUnspecified() {
				mappedIP = obs.IP.String()
			}
			if obs.Port > 0 {
				mappedPort = obs.Port
			}
		}
	}

	isLoopbackProbe := allowLoopback ||
		(serverProbeTarget != nil && serverProbeTarget.IP != nil && serverProbeTarget.IP.IsLoopback()) ||
		(srvObs != nil && srvObs.IP != nil && srvObs.IP.IsLoopback())

	if len(stunSpecs) > 0 {
		var stunTargets []*net.UDPAddr
		if isLoopbackProbe {
			seenLoop := make(map[string]bool)
			for _, spec := range stunSpecs {
				h, p := splitHostPortOrIP(spec, 3478)
				if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
					if v4 := ip.To4(); v4 != nil {
						ua := &net.UDPAddr{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: p}
						if !seenLoop[ua.String()] {
							seenLoop[ua.String()] = true
							stunTargets = append(stunTargets, ua)
						}
					}
				}
			}
		} else {
			dnsCtx, dnsCancel := context.WithTimeout(ctx, 260*time.Millisecond)
			stunTargets = resolveSTUNTargetSpecsForBind(dnsCtx, bindIP, stunSpecs, 12)
			dnsCancel()
		}
		if len(stunTargets) > 0 {
			stunCtx, stunCancel := context.WithTimeout(ctx, 450*time.Millisecond)
			stunObs, _, _, _ := probeSTUNTargetsOnConn(stunCtx, conn, stunTargets, 400*time.Millisecond)
			stunCancel()
			if len(stunObs) > 0 {
				allObs = append(allObs, stunObs...)
				if mappedIP == "" || mappedPort <= 0 {
					for _, ob := range stunObs {
						if ob != nil && ob.IP != nil && !ob.IP.IsUnspecified() && ob.Port > 0 {
							mappedIP = ob.IP.String()
							mappedPort = ob.Port
							break
						}
					}
				}
			}
		}
		_ = conn.SetReadDeadline(time.Time{})
	}

	seen := make(map[string]bool, len(allObs))
	for _, ob := range allObs {
		norm := normalizeUDPAddr(ob)
		if norm == nil || norm.IP == nil || norm.Port <= 0 || norm.Port > 65535 {
			continue
		}
		v4 := norm.IP.To4()
		if v4 == nil {
			continue
		}
		if !isPublicRoutableIPv4(v4) && !(allowLoopback && v4.IsLoopback()) {
			continue
		}
		s := norm.String()
		if !seen[s] {
			seen[s] = true
			extraAddrs = append(extraAddrs, s)
		}
	}
	return mappedIP, mappedPort, extraAddrs
}

func runAggressivePunchPoolWithPurpose(
	ctx context.Context,
	bindIP string,
	poolSize int,
	duration time.Duration,
	room, clientFP, expectedHostFP, purpose, token, punchID string,
	targets []*net.UDPAddr,
	serverProbeTarget *net.UDPAddr,
	serverSecret string,
	onFirstSocketMapped func(pubIP string, basePort int),
) (*aggressivePoolResult, error) {
	return runAggressivePunchPoolMultiMappedWithPurpose(
		ctx, bindIP, poolSize, duration,
		room, clientFP, expectedHostFP, purpose, token, punchID,
		targets, serverProbeTarget, serverSecret, nil,
		func(pubIP string, basePort int, _ []string) {
			if onFirstSocketMapped != nil {
				onFirstSocketMapped(pubIP, basePort)
			}
		},
	)
}

func runAggressivePunchPoolMultiMappedWithPurpose(
	ctx context.Context,
	bindIP string,
	poolSize int,
	duration time.Duration,
	room, clientFP, expectedHostFP, purpose, token, punchID string,
	targets []*net.UDPAddr,
	serverProbeTarget *net.UDPAddr,
	serverSecret string,
	stunSpecs []string,
	onFirstSocketMapped func(pubIP string, basePort int, extraAddrs []string),
) (*aggressivePoolResult, error) {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	if poolSize <= 0 || len(targets) == 0 {
		return nil, errors.New("no aggressive punch pool targets")
	}
	defer acquireHighResTimer()()
	wireOpts := punchWireOptsFromCtx(ctx)
	var sampleTarget *net.UDPAddr
	if serverProbeTarget != nil {
		sampleTarget = serverProbeTarget
	} else {
		sampleTarget = targets[0]
	}

	conns := make([]*net.UDPConn, 0, poolSize)
	closeAll := func(skipIdx int) {
		for i, c := range conns {
			if c != nil && i != skipIdx {
				_ = c.Close()
			}
		}
	}

	firstConn, err := openProbeUDPSocket(bindIP, sampleTarget)
	if err != nil {
		return nil, err
	}
	conns = append(conns, firstConn)

	mappedIP, mappedPort, extraAddrs := probeSocketMultiEgressEndpoints(
		ctx, bindIP, firstConn, room, clientFP, serverSecret,
		serverProbeTarget, stunSpecs, hasLoopbackUDPAddr(targets), true,
	)

	for len(conns) < poolSize {
		c, cErr := openProbeUDPSocket(bindIP, sampleTarget)
		if cErr != nil {
			break
		}
		conns = append(conns, c)
	}
	if len(conns) == 0 {
		return nil, errors.New("failed to bind UDP punch sockets")
	}

	type winEvent struct {
		idx    int
		remote *net.UDPAddr
		sentNs int64
		isEnc  bool
	}
	winCh := make(chan winEvent, 1)
	poolCtx, poolCancel := context.WithTimeout(ctx, duration)
	defer poolCancel()

	var readersWg sync.WaitGroup
	expectedNormFP := NormalizeFingerprint(expectedHostFP)
	for i, c := range conns {
		readersWg.Add(1)
		go func(idx int, conn *net.UDPConn) {
			defer readersWg.Done()
			buf := make([]byte, 2048)
			for {
				select {
				case <-poolCtx.Done():
					return
				default:
				}
				n, remote, rErr := conn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				normRemote := normalizeUDPAddr(remote)
				if normRemote == nil {
					continue
				}
				pkt, isEnc, ok := decodeVerifiedPunchControlWithEnc(buf[:n], room, expectedNormFP, purpose, token)
				if !ok {
					continue
				}
				select {
				case winCh <- winEvent{idx: idx, remote: copyUDPAddr(normRemote), sentNs: pkt.SentNs, isEnc: isEnc}:
				default:
				}
				return
			}
		}(i, c)
	}

	sendRound := func(seq int) {
		sentNs := time.Now().UnixNano()
		paceBurst := len(conns)*len(targets) > 16 || wireOpts.gentle
		var pacer *punchBurstPacer
		if paceBurst {
			pacer = newPunchPacerForOpts(wireOpts)
		}
		for _, conn := range conns {
			if poolCtx.Err() != nil {
				return
			}
			for _, dst := range targets {
				if dst == nil {
					continue
				}
				pkt := buildSignedPunchPingWithPurpose(room, "client", ModeP2P, RouteP2PV4, clientFP, purpose, token, punchID, seq, sentNs)
				if raw, eErr := encodePunchPacketCompat(pkt, purpose, token, wireOpts.encrypt); eErr == nil {
					_, _ = conn.WriteToUDP(raw, dst)
					if pacer != nil && !pacer.Pace(poolCtx) {
						return
					}
				}
			}
		}
	}

	// Prime NAT mappings and start receivers on all pool sockets before asking the host to spray.
	// When hostFirstDelay is configured, notify the host first and delay the client's first outbound
	// round briefly so the host's CGNAT/router establishes its outbound 5-tuple before inbound client
	// packets arrive (avoiding inbound-first port collision / silent port remapping).
	if wireOpts.hostFirstDelay > 0 && onFirstSocketMapped != nil {
		onFirstSocketMapped(mappedIP, mappedPort, extraAddrs)
		waitDur := wireOpts.hostFirstDelay
		if maxWait := duration / 3; maxWait > 0 && waitDur > maxWait {
			waitDur = maxWait
		}
		if waitDur > 0 {
			timer := time.NewTimer(waitDur)
			select {
			case <-poolCtx.Done():
				timer.Stop()
			case ev := <-winCh:
				timer.Stop()
				select {
				case winCh <- ev:
				default:
				}
			case <-timer.C:
			}
		}
		if poolCtx.Err() == nil && len(winCh) == 0 {
			sendRound(1)
		}
	} else {
		sendRound(1)
		if poolCtx.Err() == nil && onFirstSocketMapped != nil {
			onFirstSocketMapped(mappedIP, mappedPort, extraAddrs)
		}
	}

	var senderWg sync.WaitGroup
	senderWg.Add(1)
	go func() {
		defer senderWg.Done()
		seq := 1
		ticker := time.NewTicker(450 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-poolCtx.Done():
				return
			case <-ticker.C:
				seq++
				sendRound(seq)
			}
		}
	}()

	var won *winEvent
	select {
	case ev := <-winCh:
		won = &ev
	case <-poolCtx.Done():
	}

	poolCancel()
	for i, c := range conns {
		if won != nil && i == won.idx {
			_ = c.SetReadDeadline(time.Unix(1, 0))
		} else {
			_ = c.Close()
		}
	}
	readersWg.Wait()
	senderWg.Wait()

	if won == nil {
		return nil, context.DeadlineExceeded
	}
	winConn := conns[won.idx]
	closeAll(won.idx)
	_ = winConn.SetReadDeadline(time.Time{})

	// Confirm 2-way reachability on the winning NAT pinhole and measure real RTT.
	verifyCtx := withPunchWireOpts(ctx, wireOpts.encrypt || won.isEnc, wireOpts.gentle)
	rttMs := verifyTwoWayPunchedConnWithPurpose(verifyCtx, winConn, won.remote, room, clientFP, expectedNormFP, purpose, token, punchID)
	if rttMs < 0 {
		_ = winConn.Close()
		return nil, errors.New("aggressive punched socket failed 2-way confirmation")
	}
	return &aggressivePoolResult{
		conn:      winConn,
		remote:    won.remote,
		rttMs:     rttMs,
		encrypted: wireOpts.encrypt || won.isEnc,
	}, nil
}

func querySingleSocketServerMapped(
	ctx context.Context,
	conn *net.UDPConn,
	room, fp, serverSecret string,
	target *net.UDPAddr,
) *net.UDPAddr {
	if conn == nil || target == nil || room == "" || len(NormalizeFingerprint(fp)) != 64 {
		return nil
	}
	baseSeq := 72001
	totalDeadline := time.Now().Add(850 * time.Millisecond)
	if dl, ok := ctx.Deadline(); ok && dl.Before(totalDeadline) {
		totalDeadline = dl
	}
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()

	buf := make([]byte, 2048)
	attemptBudgets := []time.Duration{380 * time.Millisecond, 420 * time.Millisecond}
	for attempt, budget := range attemptBudgets {
		now := time.Now()
		if !now.Before(totalDeadline) {
			break
		}
		seq := baseSeq + attempt
		pkt := ControlPacket{
			Type:   MsgNatProbe,
			Room:   room,
			Role:   "client",
			CertFP: fp,
			Seq:    seq,
			SentNs: now.UnixNano(),
		}
		if serverSecret != "" {
			SignControlPacket(&pkt, "ldq-server", serverSecret)
		} else {
			pkt.Timestamp = now.UnixMilli()
			pkt.Nonce = NewNonceHex()
		}
		raw, err := encodeControlPacket(pkt)
		if err != nil {
			return nil
		}
		if _, err := conn.WriteToUDP(raw, target); err != nil {
			return nil
		}

		attemptDeadline := time.Now().Add(budget)
		if totalDeadline.Before(attemptDeadline) {
			attemptDeadline = totalDeadline
		}
		for time.Now().Before(attemptDeadline) {
			_ = conn.SetReadDeadline(attemptDeadline)
			n, _, rErr := conn.ReadFromUDP(buf)
			if rErr != nil {
				break
			}
			if !isControlPacket(buf[:n]) {
				continue
			}
			resp, decErr := decodeControlPacket(buf[:n])
			if decErr != nil || resp.Type != MsgNatProbeResp || resp.Observed == "" {
				continue
			}
			if resp.Seq < baseSeq || resp.Seq > seq {
				continue
			}
			if serverSecret != "" && !VerifyControlHMAC(&resp, "ldq-server", serverSecret) {
				continue
			}
			if ua, uErr := net.ResolveUDPAddr("udp4", resp.Observed); uErr == nil {
				return normalizeUDPAddr(ua)
			}
		}
	}
	return nil
}

func verifyTwoWayPunchedConn(
	ctx context.Context,
	conn *net.UDPConn,
	remote *net.UDPAddr,
	room, clientFP, expectedHostFP, token, punchID string,
) float64 {
	return verifyTwoWayPunchedConnWithPurpose(ctx, conn, remote, room, clientFP, expectedHostFP, "ldq-punch", token, punchID)
}

func verifyTwoWayPunchedConnWithPurpose(
	ctx context.Context,
	conn *net.UDPConn,
	remote *net.UDPAddr,
	room, clientFP, expectedHostFP, purpose, token, punchID string,
) float64 {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	if conn == nil || remote == nil {
		return -1
	}
	wireOpts := punchWireOptsFromCtx(ctx)
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	sentAt := make(map[int]time.Time, 3)
	for seq := 1; seq <= 3; seq++ {
		now := time.Now()
		sentAt[seq] = now
		ping := ControlPacket{
			Type:            MsgPunchPing,
			Room:            room,
			Role:            "client",
			Mode:            ModeP2P,
			ProbeRoute:      RouteP2PV4,
			CertFP:          clientFP,
			Seq:             seq,
			SentNs:          now.UnixNano(),
			AggressivePunch: true,
			PunchID:         punchID,
		}
		if raw, err := encodePunchPacketCompat(ping, purpose, token, wireOpts.encrypt); err == nil {
			_, _ = conn.WriteToUDP(raw, remote)
		}
		time.Sleep(15 * time.Millisecond)
	}

	deadline := time.Now().Add(450 * time.Millisecond)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	buf := make([]byte, 2048)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		pkt, _, ok := decodePunchPacketCompat(buf[:n], room, expectedHostFP, purpose, token)
		if !ok || pkt.Type != MsgPunchPong {
			continue
		}
		if srcNorm := normalizeUDPAddr(src); srcNorm != nil && srcNorm.String() == remote.String() {
			if st, ok := sentAt[pkt.Seq]; ok {
				return float64(time.Since(st).Microseconds()) / 1000.0
			}
			return 1.0
		}
	}
	return -1
}

type hostPoolWin struct {
	conn      *net.UDPConn
	remote    *net.UDPAddr
	seq       int
	sentNs    int64
	encrypted bool
}

func runReverseAggressiveScan(
	ctx context.Context,
	bindIP string,
	duration time.Duration,
	room, clientFP, expectedHostFP, token, punchID string,
	hostIP net.IP,
	scanPorts []int,
	requirePong bool,
	serverProbeTarget *net.UDPAddr,
	serverSecret string,
	stunSpecs []string,
	onSocketMapped func(pubIP string, extPort int),
) (*aggressivePoolResult, error) {
	return runReverseAggressiveScanWithPurpose(
		ctx, bindIP, duration,
		room, clientFP, expectedHostFP, "ldq-punch", token, punchID,
		hostIP, scanPorts, requirePong, serverProbeTarget, serverSecret, stunSpecs, onSocketMapped,
	)
}

func joinHostSeedSig(seeds []*net.UDPAddr) string {
	if len(seeds) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, us := range seeds {
		if us != nil {
			sb.WriteString(us.String())
			sb.WriteByte('|')
		}
	}
	return sb.String()
}

func buildMultiTargetReverseScanAddrs(
	hostSeeds []*net.UDPAddr,
	scanAct string,
	stepDir, span, rd int,
	seed uint32,
) ([]*net.UDPAddr, []*net.UDPAddr) {
	if len(hostSeeds) == 0 {
		return nil, nil
	}
	const maxReverseScanHostIPs = 5
	type seedEntry struct {
		ip   net.IP
		base int
	}
	var entries []seedEntry
	seenIP := make(map[string]bool)
	for _, raw := range hostSeeds {
		norm := normalizeUDPAddr(raw)
		if norm == nil || norm.IP == nil || norm.Port <= 0 || norm.Port > 65535 {
			continue
		}
		ip4 := norm.IP.To4()
		if ip4 == nil {
			continue
		}
		ipKey := ip4.String()
		if seenIP[ipKey] {
			continue
		}
		seenIP[ipKey] = true
		entries = append(entries, seedEntry{
			ip:   net.IPv4(ip4[0], ip4[1], ip4[2], ip4[3]).To4(),
			base: norm.Port,
		})
		if len(entries) >= maxReverseScanHostIPs {
			break
		}
	}
	if len(entries) == 0 {
		return nil, nil
	}

	effSpan := span
	if scanAct == "host_pool" && effSpan > 720 {
		switch len(entries) {
		case 1, 2:
			if effSpan > 1280 {
				effSpan = 1280
			}
		case 3:
			if effSpan > 800 {
				effSpan = 800
			}
		case 4:
			if effSpan > 720 {
				effSpan = 720
			}
		default:
			if len(entries) >= 5 && effSpan > 640 {
				effSpan = 640
			}
		}
	}

	type seedBucket struct {
		ip    net.IP
		base  int
		ports []int
	}
	buckets := make([]seedBucket, 0, len(entries))
	for _, e := range entries {
		ports := buildAggressiveScanPorts(&AggressivePunchPlan{
			Action:   scanAct,
			BasePort: e.base,
			StepDir:  stepDir,
			PortSpan: effSpan,
			Round:    rd,
			PortSeed: seed,
		})
		if len(ports) == 0 {
			continue
		}
		buckets = append(buckets, seedBucket{
			ip:    e.ip,
			base:  e.base,
			ports: ports,
		})
	}
	if len(buckets) == 0 {
		return nil, nil
	}

	usedSeeds := make([]*net.UDPAddr, len(buckets))
	maxLen := 0
	for i, b := range buckets {
		usedSeeds[i] = &net.UDPAddr{IP: b.ip, Port: b.base}
		if len(b.ports) > maxLen {
			maxLen = len(b.ports)
		}
	}

	targetAddrs := make([]*net.UDPAddr, 0, maxLen*len(buckets))
	for k := 0; k < maxLen; k++ {
		for _, b := range buckets {
			if k < len(b.ports) {
				targetAddrs = append(targetAddrs, &net.UDPAddr{IP: b.ip, Port: b.ports[k]})
			}
		}
	}
	return targetAddrs, usedSeeds
}

func runReverseAggressiveScanWithPurpose(
	ctx context.Context,
	bindIP string,
	duration time.Duration,
	room, clientFP, expectedHostFP, purpose, token, punchID string,
	hostIP net.IP,
	scanPorts []int,
	requirePong bool,
	serverProbeTarget *net.UDPAddr,
	serverSecret string,
	stunSpecs []string,
	onSocketMapped func(pubIP string, extPort int),
) (*aggressivePoolResult, error) {
	if hostIP == nil {
		return nil, errors.New("no reverse aggressive scan host IP")
	}
	hostIP4 := hostIP.To4()
	if hostIP4 == nil {
		return nil, errors.New("reverse aggressive scan requires IPv4 host address")
	}
	baseIP := net.IPv4(hostIP4[0], hostIP4[1], hostIP4[2], hostIP4[3]).To4()
	targetAddrs := make([]*net.UDPAddr, 0, len(scanPorts))
	for _, p := range scanPorts {
		if p >= 1 && p <= 65535 {
			targetAddrs = append(targetAddrs, &net.UDPAddr{IP: baseIP, Port: p})
		}
	}
	return runReverseAggressiveScanTargetsWithPurpose(
		ctx, bindIP, duration, room, clientFP, expectedHostFP, purpose, token, punchID,
		targetAddrs, requirePong, serverProbeTarget, serverSecret, stunSpecs,
		func(pubIP string, extPort int, _ []string) {
			if onSocketMapped != nil {
				onSocketMapped(pubIP, extPort)
			}
		},
	)
}

func runReverseAggressiveScanTargetsWithPurpose(
	ctx context.Context,
	bindIP string,
	duration time.Duration,
	room, clientFP, expectedHostFP, purpose, token, punchID string,
	targetAddrs []*net.UDPAddr,
	requirePong bool,
	serverProbeTarget *net.UDPAddr,
	serverSecret string,
	stunSpecs []string,
	onSocketMapped func(pubIP string, extPort int, extraAddrs []string),
) (*aggressivePoolResult, error) {
	return runReverseAggressiveScanTargetsDynamicWithPurpose(
		ctx, bindIP, duration, room, clientFP, expectedHostFP, purpose, token, punchID,
		targetAddrs, requirePong, serverProbeTarget, serverSecret, stunSpecs, onSocketMapped, nil,
	)
}

func runReverseAggressiveScanTargetsDynamicWithPurpose(
	ctx context.Context,
	bindIP string,
	duration time.Duration,
	room, clientFP, expectedHostFP, purpose, token, punchID string,
	targetAddrs []*net.UDPAddr,
	requirePong bool,
	serverProbeTarget *net.UDPAddr,
	serverSecret string,
	stunSpecs []string,
	onSocketMapped func(pubIP string, extPort int, extraAddrs []string),
	refreshTargetsFn func() ([]*net.UDPAddr, string),
) (*aggressivePoolResult, error) {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	if len(targetAddrs) == 0 {
		return nil, errors.New("no reverse aggressive scan targets")
	}
	defer acquireHighResTimer()()
	wireOpts := punchWireOptsFromCtx(ctx)

	sampleTarget := serverProbeTarget
	if sampleTarget == nil {
		sampleTarget = targetAddrs[0]
	}
	revConn, err := openProbeUDPSocket(bindIP, sampleTarget)
	if err != nil {
		return nil, err
	}

	mappedIP, mappedPort, extraAddrs := probeSocketMultiEgressEndpoints(
		ctx, bindIP, revConn, room, clientFP, serverSecret,
		serverProbeTarget, stunSpecs, hasLoopbackUDPAddr(targetAddrs), false,
	)
	if onSocketMapped != nil {
		onSocketMapped(mappedIP, mappedPort, extraAddrs)
	}

	type winEvent struct {
		remote *net.UDPAddr
		sentNs int64
		isEnc  bool
	}
	winCh := make(chan winEvent, 1)
	scanCtx, scanCancel := context.WithTimeout(ctx, duration)
	defer scanCancel()

	expectedNormFP := NormalizeFingerprint(expectedHostFP)
	probeTargetKey := normUDPAddrKey(serverProbeTarget)

	var readersWg sync.WaitGroup
	readersWg.Add(1)
	go func() {
		defer readersWg.Done()
		buf := make([]byte, 2048)
		for {
			select {
			case <-scanCtx.Done():
				return
			default:
			}
			n, remote, rErr := revConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			normRemote := normalizeUDPAddr(remote)
			if normRemote == nil || (probeTargetKey != "" && normUDPAddrKey(normRemote) == probeTargetKey) {
				continue
			}
			pkt, isEnc, ok := decodeVerifiedPunchControlWithEnc(buf[:n], room, expectedNormFP, purpose, token)
			if !ok {
				continue
			}
			useReplyEnc := isEnc || wireOpts.encrypt
			if pkt.Type == MsgPunchPing {
				pong := ControlPacket{
					Type:       MsgPunchPong,
					Room:       room,
					Role:       "client",
					Mode:       ModeP2P,
					ProbeRoute: RouteP2PV4,
					CertFP:     clientFP,
					Seq:        pkt.Seq,
					SentNs:     pkt.SentNs,
					PunchID:    punchID,
				}
				if rawPong, eErr := encodePunchPacketCompat(pong, purpose, token, useReplyEnc); eErr == nil {
					_, _ = revConn.WriteToUDP(rawPong, normRemote)
				}
				if requirePong {
					ping := buildSignedPunchPingWithPurpose(room, "client", ModeP2P, RouteP2PV4, clientFP, purpose, token, punchID, pkt.Seq+1, time.Now().UnixNano())
					if rawPing, eErr := encodePunchPacketCompat(ping, purpose, token, useReplyEnc); eErr == nil {
						_, _ = revConn.WriteToUDP(rawPing, normRemote)
					}
					continue
				}
			}
			select {
			case winCh <- winEvent{remote: copyUDPAddr(normRemote), sentNs: pkt.SentNs, isEnc: useReplyEnc}:
			default:
			}
			return
		}
	}()

	var senderWg sync.WaitGroup
	senderWg.Add(1)
	go func() {
		defer senderWg.Done()
		if wireOpts.hostFirstDelay > 0 {
			// Host-first staggered reverse scan: give the host a brief head-start to probe live
			// ephemeral ports, push fresh host_nat, and fire its first outbound round before client
			// scan packets hit the host's CGNAT/router.
			waitDur := wireOpts.hostFirstDelay
			if maxWait := duration / 3; maxWait > 0 && waitDur > maxWait {
				waitDur = maxWait
			}
			if waitDur > 0 {
				t := time.NewTimer(waitDur)
				select {
				case <-scanCtx.Done():
					t.Stop()
					return
				case <-t.C:
				}
			}
		}
		seq := 100
		curTargets := targetAddrs
		curSig := ""
		if refreshTargetsFn != nil {
			if initT, initS := refreshTargetsFn(); len(initT) > 0 && initS != "" {
				curTargets = initT
				curSig = initS
			}
		}
		checkSwap := func() bool {
			if refreshTargetsFn == nil {
				return false
			}
			newT, newS := refreshTargetsFn()
			if len(newT) > 0 && newS != "" && newS != curSig {
				curTargets = newT
				curSig = newS
				return true
			}
			return false
		}
		sendPass := func() bool {
			sentNs := time.Now().UnixNano()
			pacer := newPunchPacerForOpts(wireOpts)
			for idx, dst := range curTargets {
				if scanCtx.Err() != nil {
					return false
				}
				if idx%4 == 0 && checkSwap() {
					// Host pushed a fresh live BasePort; immediately restart scan from head of new hot zone.
					return true
				}
				seq++
				pkt := buildSignedPunchPingWithPurpose(room, "client", ModeP2P, RouteP2PV4, clientFP, purpose, token, punchID, seq, sentNs)
				if raw, eErr := encodePunchPacketCompat(pkt, purpose, token, wireOpts.encrypt); eErr == nil {
					_, _ = revConn.WriteToUDP(raw, dst)
				}
				if !pacer.Pace(scanCtx) {
					return false
				}
			}
			return false
		}
		for {
			if sendPass() {
				continue
			}
			const pauseStep = 30 * time.Millisecond
			waited := time.Duration(0)
			swapped := false
			for waited < 260*time.Millisecond {
				if checkSwap() {
					swapped = true
					break
				}
				pause := time.NewTimer(pauseStep)
				select {
				case <-scanCtx.Done():
					pause.Stop()
					return
				case <-pause.C:
				}
				waited += pauseStep
			}
			if !swapped && scanCtx.Err() != nil {
				return
			}
		}
	}()

	var won *winEvent
	select {
	case ev := <-winCh:
		won = &ev
	case <-scanCtx.Done():
	}

	scanCancel()
	if won != nil {
		_ = revConn.SetReadDeadline(time.Unix(1, 0))
	} else {
		_ = revConn.Close()
	}
	readersWg.Wait()
	senderWg.Wait()

	if won == nil {
		return nil, context.DeadlineExceeded
	}
	_ = revConn.SetReadDeadline(time.Time{})

	verifyCtx := withPunchWireOpts(ctx, wireOpts.encrypt || won.isEnc, wireOpts.gentle)
	rttMs := verifyTwoWayPunchedConnWithPurpose(verifyCtx, revConn, won.remote, room, clientFP, expectedNormFP, purpose, token, punchID)
	if rttMs < 0 {
		_ = revConn.Close()
		return nil, errors.New("reverse aggressive punched socket failed 2-way confirmation")
	}
	return &aggressivePoolResult{
		conn:      revConn,
		remote:    won.remote,
		rttMs:     rttMs,
		encrypted: wireOpts.encrypt || won.isEnc,
	}, nil
}

func runHostPunchPool(
	ctx context.Context,
	bindIP string,
	poolSize int,
	duration time.Duration,
	room, hostFP, expectedClientFP, token, punchID string,
	target *net.UDPAddr,
) (*hostPoolWin, error) {
	return runHostPunchPoolWithPurpose(
		ctx, bindIP, poolSize, duration,
		room, hostFP, expectedClientFP, "ldq-punch", token, punchID, target,
	)
}

func runHostPunchPoolWithPurpose(
	ctx context.Context,
	bindIP string,
	poolSize int,
	duration time.Duration,
	room, hostFP, expectedClientFP, purpose, token, punchID string,
	target *net.UDPAddr,
) (*hostPoolWin, error) {
	if target == nil {
		return nil, errors.New("no host punch pool target")
	}
	return runHostPunchPoolMultiWithPurpose(
		ctx, bindIP, poolSize, duration,
		room, hostFP, expectedClientFP, purpose, token, punchID,
		[]*net.UDPAddr{target},
	)
}

func runHostPunchPoolMultiWithPurpose(
	ctx context.Context,
	bindIP string,
	poolSize int,
	duration time.Duration,
	room, hostFP, expectedClientFP, purpose, token, punchID string,
	targets []*net.UDPAddr,
) (*hostPoolWin, error) {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	seenTargets := make(map[string]bool, len(targets))
	seenIPs := make(map[string]bool, len(targets))
	const maxHostPoolClientIPs = 5
	cleanTargets := make([]*net.UDPAddr, 0, min(len(targets), maxHostPoolClientIPs))
	for _, rawT := range targets {
		normT := normalizeUDPAddr(rawT)
		if normT == nil || normT.IP == nil || normT.Port <= 0 || normT.Port > 65535 {
			continue
		}
		k := normT.String()
		if seenTargets[k] {
			continue
		}
		seenTargets[k] = true
		ipKey := normT.IP.String()
		if !seenIPs[ipKey] && len(seenIPs) >= maxHostPoolClientIPs {
			// Cap distinct egress IPs at 5 to match client host_pool reverse scan budget cleanly.
			continue
		}
		seenIPs[ipKey] = true
		cleanTargets = append(cleanTargets, normT)
		if len(cleanTargets) >= maxHostPoolClientIPs {
			break
		}
	}
	if len(cleanTargets) == 0 {
		return nil, errors.New("no host punch pool target")
	}
	defer acquireHighResTimer()()
	wireOpts := punchWireOptsFromCtx(ctx)
	primaryTarget := cleanTargets[0]
	if poolSize <= 0 {
		poolSize = 1
	}
	if poolSize > aggressiveHostPoolMaxSize {
		poolSize = aggressiveHostPoolMaxSize
	}

	openSock := openProbeUDPSocket
	if testOpenHostPoolSocket != nil {
		openSock = testOpenHostPoolSocket
	}
	conns := make([]*net.UDPConn, 0, poolSize)
	for len(conns) < poolSize {
		c, cErr := openSock(bindIP, primaryTarget)
		if cErr != nil {
			break
		}
		conns = append(conns, c)
	}
	if len(conns) == 0 {
		return nil, errors.New("failed to bind host UDP punch sockets")
	}

	type winEvent struct {
		idx    int
		remote *net.UDPAddr
		seq    int
		sentNs int64
		isEnc  bool
	}
	winCh := make(chan winEvent, 1)
	poolCtx, poolCancel := context.WithTimeout(ctx, duration)
	defer poolCancel()

	expectedNormFP := NormalizeFingerprint(expectedClientFP)
	var readersWg sync.WaitGroup
	for i, c := range conns {
		readersWg.Add(1)
		go func(idx int, conn *net.UDPConn) {
			defer readersWg.Done()
			buf := make([]byte, 2048)
			for {
				select {
				case <-poolCtx.Done():
					return
				default:
				}
				n, remote, rErr := conn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				normRemote := normalizeUDPAddr(remote)
				if normRemote == nil {
					continue
				}
				pkt, isEnc, ok := decodeVerifiedPunchControlWithEnc(buf[:n], room, expectedNormFP, purpose, token)
				if !ok {
					continue
				}
				select {
				case winCh <- winEvent{idx: idx, remote: copyUDPAddr(normRemote), seq: pkt.Seq, sentNs: pkt.SentNs, isEnc: isEnc}:
				default:
				}
				return
			}
		}(i, c)
	}

	var senderWg sync.WaitGroup
	senderWg.Add(1)
	go func() {
		defer senderWg.Done()
		seq := 500
		sendRound := func() {
			sentNs := time.Now().UnixNano()
			paceBurst := len(conns)*len(cleanTargets) > 16 || wireOpts.gentle
			var pacer *punchBurstPacer
			if paceBurst {
				pacer = newPunchPacerForOpts(wireOpts)
			}
			for _, conn := range conns {
				if poolCtx.Err() != nil {
					return
				}
				for _, dst := range cleanTargets {
					pkt := buildSignedPunchPingWithPurpose(room, "host", "", "", hostFP, purpose, token, punchID, seq, sentNs)
					if raw, eErr := encodePunchPacketCompat(pkt, purpose, token, wireOpts.encrypt); eErr == nil {
						_, _ = conn.WriteToUDP(raw, dst)
						if pacer != nil && !pacer.Pace(poolCtx) {
							return
						}
					}
				}
			}
		}
		sendRound()
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-poolCtx.Done():
				return
			case <-ticker.C:
				seq++
				sendRound()
			}
		}
	}()

	var won *winEvent
	select {
	case ev := <-winCh:
		won = &ev
	case <-poolCtx.Done():
	}

	poolCancel()
	for i, c := range conns {
		if won != nil && i == won.idx {
			_ = c.SetReadDeadline(time.Unix(1, 0))
		} else {
			_ = c.Close()
		}
	}
	readersWg.Wait()
	senderWg.Wait()

	if won == nil {
		return nil, context.DeadlineExceeded
	}
	winConn := conns[won.idx]
	_ = winConn.SetReadDeadline(time.Time{})
	return &hostPoolWin{
		conn:      winConn,
		remote:    won.remote,
		seq:       won.seq,
		sentNs:    won.sentNs,
		encrypted: wireOpts.encrypt || won.isEnc,
	}, nil
}

type aggressiveOrchestratorConfig struct {
	BindIP                      string
	Room                        string
	ClientFP                    string
	ExpectedHostFP              string
	PunchPurpose                string // defaults to "ldq-punch"; pairing uses "ldq-pair-punch"
	PunchSecret                 string
	PunchID                     string
	DirectV4Targets             []*net.UDPAddr
	GetDirectV4Targets          func() []*net.UDPAddr
	GetClientLocalAddrs         func() []string
	NoUsableRelay                bool
	AllowRelayDial               bool
	IdleStandby                  bool
	Gentle                       bool
	EncryptWire                  bool
	ClientNAT                   NATDetectionResult
	SrvProbe                    *net.UDPAddr
	SrvProbeSecret              string
	ObservedV4Fallback          string
	STUNSpecs                   []string
	HasServerV4                 bool
	GetHostNAT                  func() NATDetectionResult
	WaitHostNAT                 func(ctx context.Context, wait time.Duration) NATDetectionResult
	SendPunchCoord              func(plan AggressivePunchPlan, sendViaRelayPing bool)
	SendPunchCoordWithLocalAddrs func(plan AggressivePunchPlan, localAddrs []string, sendViaRelayPing bool)
	ShouldAbort                 func() bool
	LogPrefix                   string
}

func collectHostSeedsForReverse(hostNAT NATDetectionResult, directTargets []*net.UDPAddr) []*net.UDPAddr {
	var ordered []*net.UDPAddr
	byIP := make(map[string]*net.UDPAddr)
	var ipOrder []string
	addSeed := func(raw *net.UDPAddr, overwrite bool) {
		norm := normalizeUDPAddr(raw)
		if norm == nil || norm.IP == nil || norm.Port <= 0 || norm.Port > 65535 {
			return
		}
		ip4 := norm.IP.To4()
		if ip4 == nil || ip4.IsUnspecified() || ip4.IsMulticast() || ip4.IsPrivate() {
			return
		}
		ep := &net.UDPAddr{IP: net.IPv4(ip4[0], ip4[1], ip4[2], ip4[3]).To4(), Port: norm.Port}
		ipStr := ep.IP.String()
		if _, exists := byIP[ipStr]; !exists {
			ipOrder = append(ipOrder, ipStr)
			byIP[ipStr] = ep
		} else if overwrite {
			byIP[ipStr] = ep
		}
	}

	if hostNAT.PublicIP != "" && hostNAT.BasePort > 0 && hostNAT.BasePort <= 65535 {
		if ip := net.ParseIP(strings.Trim(hostNAT.PublicIP, "[]")); ip != nil {
			addSeed(&net.UDPAddr{IP: ip, Port: hostNAT.BasePort}, true)
		}
	}
	for _, raw := range hostNAT.ObservedAddrs {
		if ua, err := net.ResolveUDPAddr("udp4", strings.TrimSpace(raw)); err == nil && ua != nil {
			// ObservedAddrs places the freshest extra-socket BasePort first; keep first per IP so older muxObs never clobber it.
			addSeed(ua, false)
		}
	}
	for _, dt := range directTargets {
		addSeed(dt, false)
	}
	const maxReverseHostSeeds = 5
	for _, ipStr := range ipOrder {
		if ep := byIP[ipStr]; ep != nil {
			ordered = append(ordered, ep)
			if len(ordered) >= maxReverseHostSeeds {
				break
			}
		}
	}
	if len(ordered) == 0 && len(directTargets) > 0 {
		for _, dt := range directTargets {
			if norm := normalizeUDPAddr(dt); norm != nil && norm.IP != nil && norm.Port > 0 {
				ordered = append(ordered, norm)
				if len(ordered) >= maxReverseHostSeeds {
					break
				}
			}
		}
	}
	return ordered
}

func collectDirectV4TargetsFromAddrs(addrs []*net.UDPAddr) []*net.UDPAddr {
	seen := make(map[string]struct{}, len(addrs))
	var wanTargets []*net.UDPAddr
	var lanTargets []*net.UDPAddr
	for _, a := range addrs {
		na := normalizeUDPAddr(a)
		if na == nil || na.IP == nil || na.Port <= 0 {
			continue
		}
		v4 := na.IP.To4()
		if v4 == nil || v4.IsUnspecified() || v4.IsMulticast() {
			continue
		}
		norm := &net.UDPAddr{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: na.Port}
		k := norm.String()
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		if v4.IsPrivate() || v4.IsLoopback() {
			lanTargets = append(lanTargets, norm)
		} else {
			wanTargets = append(wanTargets, norm)
		}
	}
	if len(wanTargets) > 0 {
		return wanTargets
	}
	return lanTargets
}

// orchestrateAggressivePunchV4 runs symmetric-NAT multi-socket / reverse port-scan hole punching
// using the caller-provided signaling coordinator, shared between normal tunnel sessions and pairing.
func orchestrateAggressivePunchV4(ctx context.Context, cfg aggressiveOrchestratorConfig) (*aggressivePoolResult, NATDetectionResult) {
	if ctx == nil || len(cfg.DirectV4Targets) == 0 || cfg.Room == "" || cfg.PunchSecret == "" {
		var curHost NATDetectionResult
		if cfg.GetHostNAT != nil {
			curHost = cfg.GetHostNAT()
		}
		return nil, curHost
	}
	purpose := cfg.PunchPurpose
	if purpose == "" {
		purpose = "ldq-punch"
	}
	logPrefix := strings.TrimSpace(cfg.LogPrefix)
	if logPrefix == "" {
		logPrefix = "[client]"
	}
	ctx = withPunchWireOpts(ctx, cfg.EncryptWire, cfg.Gentle)
	wireVer := 0
	if cfg.EncryptWire {
		wireVer = 2
	}
	stunSpecs := cfg.STUNSpecs
	if stunSpecs == nil {
		stunSpecs = defaultSTUNProbeAddrs
	}
	clientNAT := cfg.ClientNAT
	if clientNAT.PublicIP == "" && strings.TrimSpace(cfg.ObservedV4Fallback) != "" {
		if ua, uErr := net.ResolveUDPAddr("udp4", cfg.ObservedV4Fallback); uErr == nil {
			clientNAT.PublicIP = ua.IP.String()
			clientNAT.BasePort = ua.Port
		}
	}
	log.Printf("%s 🔥 常规 P2P 未命中，自动切换强力 P2P 打洞: NAT=%s pub=%s basePort=%d obs=%v pid=%s",
		logPrefix, clientNAT.Kind, clientNAT.PublicIP, clientNAT.BasePort, clientNAT.ObservedAddrs, cfg.PunchID)

	aborted := func() bool {
		return ctx.Err() != nil || (cfg.ShouldAbort != nil && cfg.ShouldAbort())
	}

	getDirectTargets := func() []*net.UDPAddr {
		if cfg.GetDirectV4Targets != nil {
			if dyn := cfg.GetDirectV4Targets(); len(dyn) > 0 {
				return dyn
			}
		}
		return cfg.DirectV4Targets
	}
	collectCoordLocalAddrs := func(extraAddrs []string) []string {
		var raw []string
		raw = append(raw, extraAddrs...)
		raw = append(raw, clientNAT.ObservedAddrs...)
		if cfg.GetClientLocalAddrs != nil {
			raw = append(raw, cfg.GetClientLocalAddrs()...)
		}
		return collectDistinctPublicEndpointStrings(raw, 8)
	}
	emitCoord := func(plan AggressivePunchPlan, extraAddrs []string, sendViaRelayPing bool) {
		if cfg.SendPunchCoordWithLocalAddrs != nil {
			cfg.SendPunchCoordWithLocalAddrs(plan, collectCoordLocalAddrs(extraAddrs), sendViaRelayPing)
			return
		}
		if cfg.SendPunchCoord != nil {
			cfg.SendPunchCoord(plan, sendViaRelayPing)
		}
	}

	var curHostNAT NATDetectionResult
	if cfg.GetHostNAT != nil {
		curHostNAT = cfg.GetHostNAT()
	}
	needHostNatWait := curHostNAT.Kind == "" || curHostNAT.Kind == NATUnknown
	needHostMultiRefresh := cfg.NoUsableRelay && len(curHostNAT.ObservedAddrs) == 0
	if !aborted() && (needHostNatWait || needHostMultiRefresh) && cfg.HasServerV4 && (cfg.SendPunchCoordWithLocalAddrs != nil || cfg.SendPunchCoord != nil) {
		emitCoord(AggressivePunchPlan{
			Action:     "burst",
			PunchID:    cfg.PunchID,
			ClientNat:  clientNAT.Kind,
			PublicIP:   clientNAT.PublicIP,
			BasePort:   clientNAT.BasePort,
			StepDir:    clientNAT.StepDir,
			DurationMs: 1800,
			WireVer:    wireVer,
		}, nil, cfg.AllowRelayDial)
		if cfg.WaitHostNAT != nil {
			waitDur := 160 * time.Millisecond
			if needHostNatWait {
				waitDur = 350 * time.Millisecond
			}
			curHostNAT = cfg.WaitHostNAT(ctx, waitDur)
		}
	}

	refreshHostNat := func() {
		if cfg.GetHostNAT == nil {
			return
		}
		if hn := cfg.GetHostNAT(); hn.Kind != "" && hn.Kind != NATUnknown {
			curHostNAT = hn
		}
	}

	hostIsEasySym := curHostNAT.Kind == NATEasySymInc || curHostNAT.Kind == NATEasySymDec
	hostIsHardSym := curHostNAT.Kind == NATHardSym
	clientIsEasySym := clientNAT.Kind == NATEasySymInc || clientNAT.Kind == NATEasySymDec
	clientIsHardSym := clientNAT.Kind == NATHardSym

	resolveEffectiveClientAddr := func(pubIP string, basePort int) (string, int) {
		effPub := pubIP
		if effPub == "" {
			effPub = clientNAT.PublicIP
		}
		if effPub == "" && strings.TrimSpace(cfg.ObservedV4Fallback) != "" {
			if ua, uErr := net.ResolveUDPAddr("udp4", cfg.ObservedV4Fallback); uErr == nil {
				effPub = ua.IP.String()
			}
		}
		effBase := basePort
		if effBase <= 0 {
			effBase = clientNAT.BasePort
		}
		return effPub, effBase
	}

	var poolWon *aggressivePoolResult
	tryPoolStep := func(act string, poolSz, span, stepDir, rd int, dur time.Duration, hostFirstDelay ...time.Duration) *aggressivePoolResult {
		if aborted() {
			return nil
		}
		curTargets := getDirectTargets()
		if len(curTargets) == 0 {
			return nil
		}
		pid := NewNonceHex()[:16]
		var seedBytes [4]byte
		_, _ = cryptorand.Read(seedBytes[:])
		seed := binary.BigEndian.Uint32(seedBytes[:])
		stepCtx := ctx
		if len(hostFirstDelay) > 0 && hostFirstDelay[0] > 0 {
			stepCtx = withPunchHostFirstDelay(ctx, hostFirstDelay[0])
		}
		res, err := runAggressivePunchPoolMultiMappedWithPurpose(
			stepCtx,
			cfg.BindIP,
			poolSz,
			dur,
			cfg.Room,
			cfg.ClientFP,
			cfg.ExpectedHostFP,
			purpose,
			cfg.PunchSecret,
			pid,
			curTargets,
			cfg.SrvProbe,
			cfg.SrvProbeSecret,
			stunSpecs,
			func(pubIP string, basePort int, extraAddrs []string) {
				if (cfg.SendPunchCoordWithLocalAddrs == nil && cfg.SendPunchCoord == nil) || aborted() {
					return
				}
				effPub, effBase := resolveEffectiveClientAddr(pubIP, basePort)
				emitCoord(AggressivePunchPlan{
					Action:     act,
					PunchID:    pid,
					ClientNat:  clientNAT.Kind,
					PublicIP:   effPub,
					BasePort:   effBase,
					StepDir:    stepDir,
					PortSpan:   span,
					Round:      rd,
					PortSeed:   seed,
					DurationMs: int(dur.Milliseconds()),
					WireVer:    wireVer,
				}, extraAddrs, cfg.AllowRelayDial)
			},
		)
		if err != nil {
			return nil
		}
		return res
	}

	tryReverseStep := func(act string, span, stepDir, rd int, dur time.Duration, hostFirstDelay ...time.Duration) *aggressivePoolResult {
		if aborted() {
			return nil
		}
		refreshHostNat()
		hostSeeds := collectHostSeedsForReverse(curHostNAT, getDirectTargets())
		if len(hostSeeds) == 0 {
			return nil
		}

		pid := NewNonceHex()[:16]
		var seedBytes [4]byte
		_, _ = cryptorand.Read(seedBytes[:])
		seed := binary.BigEndian.Uint32(seedBytes[:])
		scanAct := "easy_sym"
		if act == "host_pool" {
			scanAct = "host_pool"
		}
		buildScan := func() ([]*net.UDPAddr, []*net.UDPAddr, string) {
			refreshHostNat()
			seeds := collectHostSeedsForReverse(curHostNAT, getDirectTargets())
			if len(seeds) == 0 {
				return nil, nil, ""
			}
			addrs, uSeeds := buildMultiTargetReverseScanAddrs(seeds, scanAct, stepDir, span, rd, seed)
			if len(addrs) == 0 || len(uSeeds) == 0 {
				return nil, nil, ""
			}
			return addrs, uSeeds, joinHostSeedSig(uSeeds)
		}
		scanAddrs, usedSeeds, _ := buildScan()
		if len(scanAddrs) == 0 || len(usedSeeds) == 0 {
			return nil
		}
		var seedStrs []string
		for _, us := range usedSeeds {
			if us != nil {
				seedStrs = append(seedStrs, us.String())
			}
		}
		var refreshFn func() ([]*net.UDPAddr, string)
		if act == "host_pool" {
			refreshFn = func() ([]*net.UDPAddr, string) {
				addrs, _, sig := buildScan()
				return addrs, sig
			}
		}
		stepCtx := ctx
		if len(hostFirstDelay) > 0 && hostFirstDelay[0] > 0 {
			stepCtx = withPunchHostFirstDelay(ctx, hostFirstDelay[0])
		}
		res, err := runReverseAggressiveScanTargetsDynamicWithPurpose(
			stepCtx,
			cfg.BindIP,
			dur,
			cfg.Room,
			cfg.ClientFP,
			cfg.ExpectedHostFP,
			purpose,
			cfg.PunchSecret,
			pid,
			scanAddrs,
			act == "host_pool",
			cfg.SrvProbe,
			cfg.SrvProbeSecret,
			stunSpecs,
			func(pubIP string, extPort int, extraAddrs []string) {
				if (cfg.SendPunchCoordWithLocalAddrs == nil && cfg.SendPunchCoord == nil) || aborted() {
					return
				}
				effPub, effBase := resolveEffectiveClientAddr(pubIP, extPort)
				if effBase <= 0 || (extPort <= 0 && pubIP == "") {
					log.Printf("%s ⚠️ 反向探测未能获取当前 socket 外网端口 (extPort=%d fallbackBase=%d hosts=%v) pid=%s",
						logPrefix, extPort, effBase, seedStrs, pid)
				} else {
					log.Printf("%s 🔁 发起 %s 反向协同 (round=%d self=%s:%d extPort=%d extra=%v -> hosts=%v pkts=%d pid=%s)",
						logPrefix, act, rd, effPub, effBase, extPort, extraAddrs, seedStrs, len(scanAddrs), pid)
				}
				effPortSpan := span
				if act == "host_pool" {
					if cfg.Gentle {
						effPortSpan = 96
					} else {
						effPortSpan = aggressiveHostPoolMaxSize
					}
				}
				emitCoord(AggressivePunchPlan{
					Action:     act,
					PunchID:    pid,
					ClientNat:  clientNAT.Kind,
					PublicIP:   effPub,
					BasePort:   effBase,
					StepDir:    stepDir,
					PortSpan:   effPortSpan,
					Round:      rd,
					PortSeed:   seed,
					DurationMs: int(dur.Milliseconds()),
					WireVer:    wireVer,
				}, extraAddrs, cfg.AllowRelayDial)
			},
			refreshFn,
		)
		if err != nil {
			return nil
		}
		return res
	}

	if hostIsEasySym && !clientIsHardSym && !aborted() {
		dur := 1200 * time.Millisecond
		if cfg.NoUsableRelay {
			dur = 1000 * time.Millisecond
		}
		poolWon = tryReverseStep("reverse_easy", 96, curHostNAT.StepDir, 1, dur)
	}
	if poolWon == nil && clientIsEasySym && !aborted() {
		dur := 1200 * time.Millisecond
		if cfg.NoUsableRelay {
			dur = 1800 * time.Millisecond
		}
		poolWon = tryPoolStep("easy_sym", aggressiveEasySymPoolSize, aggressiveEasySymMaxSpan, clientNAT.StepDir, 1, dur)
	}
	if poolWon == nil && cfg.NoUsableRelay && !aborted() {
		hostPoolScanSpan := 1280
		hardSymScanSpan := 960
		hardSymPoolSz := aggressiveP2POnlyHardSymPoolSize
		hostPoolRoundDur := 2600 * time.Millisecond
		maxStandbyRounds := 4
		if cfg.Gentle {
			// Gentle punch: paced 250 pps, compact span, single round.
			hostPoolScanSpan = 360
			hardSymScanSpan = 280
			hardSymPoolSz = 32
			hostPoolRoundDur = 2200 * time.Millisecond
			maxStandbyRounds = 1
		}
		const interRoundPause = 180 * time.Millisecond
		pauseBetweenRounds := func() {
			t := time.NewTimer(interRoundPause)
			defer t.Stop()
			select {
			case <-ctx.Done():
			case <-t.C:
			}
		}
		refreshHostNat()
		hostIsEasySym = curHostNAT.Kind == NATEasySymInc || curHostNAT.Kind == NATEasySymDec
		hostIsHardSym = curHostNAT.Kind == NATHardSym
		hostHasMultiEgress := len(collectHostSeedsForReverse(curHostNAT, getDirectTargets())) > 1

		runHostPoolRounds := func(rounds int) {
			if rounds > maxStandbyRounds {
				rounds = maxStandbyRounds
			}
			for rd := 1; rd <= rounds && poolWon == nil && !aborted(); rd++ {
				if rd > 1 {
					pauseBetweenRounds()
					refreshHostNat()
					hostIsEasySym = curHostNAT.Kind == NATEasySymInc || curHostNAT.Kind == NATEasySymDec
					hostIsHardSym = curHostNAT.Kind == NATHardSym
					hostHasMultiEgress = len(collectHostSeedsForReverse(curHostNAT, getDirectTargets())) > 1
				}
				var delay time.Duration
				if (!hostHasMultiEgress && rd%2 == 1) || (hostHasMultiEgress && rd%2 == 0) {
					delay = 220 * time.Millisecond
				}
				poolWon = tryReverseStep("host_pool", hostPoolScanSpan, 0, rd, hostPoolRoundDur, delay)
			}
		}

		switch {
		case (hostIsHardSym || hostIsEasySym) && !clientIsHardSym:
			runHostPoolRounds(3)
		case hostIsHardSym && clientIsHardSym:
			runHostPoolRounds(4)
		case clientIsHardSym || clientIsEasySym:
			clientHasMultiEgress := countDistinctPublicIPv4s(clientNAT.PublicIP, collectCoordLocalAddrs(nil)) > 1
			if clientHasMultiEgress && !hostHasMultiEgress && poolWon == nil && !aborted() {
				// Multi-WAN Cone clients (e.g. campus/library PBR) can be classified as hard_sym when
				// one relay egress remaps ports while another egress (STUN) stays port-preserving Cone.
				// Try a lightweight host-first burst first so single-egress Cone hosts behind CGNAT win immediately.
				poolWon = tryPoolStep("burst", 12, 64, 0, 1, 1600*time.Millisecond, 240*time.Millisecond)
			}
			maxSymRounds := 2
			if cfg.Gentle {
				maxSymRounds = 1
			}
			for rd := 1; rd <= maxSymRounds && poolWon == nil && !aborted(); rd++ {
				if rd > 1 {
					pauseBetweenRounds()
					refreshHostNat()
					hostHasMultiEgress = len(collectHostSeedsForReverse(curHostNAT, getDirectTargets())) > 1
				}
				if hostHasMultiEgress {
					var delay time.Duration
					if rd%2 == 0 {
						delay = 220 * time.Millisecond
					}
					poolWon = tryReverseStep("host_pool", hostPoolScanSpan, 0, rd, hostPoolRoundDur, delay)
					if !cfg.Gentle && poolWon == nil && !aborted() {
						pauseBetweenRounds()
						poolWon = tryPoolStep("hard_sym", hardSymPoolSz, hardSymScanSpan, 0, rd, hostPoolRoundDur)
					}
				} else {
					poolWon = tryPoolStep("hard_sym", hardSymPoolSz, hardSymScanSpan, 0, rd, hostPoolRoundDur)
					if !cfg.Gentle && poolWon == nil && !aborted() {
						pauseBetweenRounds()
						refreshHostNat()
						poolWon = tryReverseStep("host_pool", hostPoolScanSpan, 0, rd, hostPoolRoundDur, 220*time.Millisecond)
					}
				}
			}
		case hostHasMultiEgress:
			// Multi-egress host whose direct Phase 1 routes all missed: skip easy_sym/reverse_easy detours
			// and prioritize host_pool immediately (with a hard_sym fallback round if client NAT is stricter).
			poolWon = tryReverseStep("host_pool", hostPoolScanSpan, 0, 1, hostPoolRoundDur)
			if maxStandbyRounds >= 2 && poolWon == nil && !aborted() {
				pauseBetweenRounds()
				refreshHostNat()
				poolWon = tryReverseStep("host_pool", hostPoolScanSpan, 0, 2, hostPoolRoundDur, 220*time.Millisecond)
			}
			if !cfg.Gentle && poolWon == nil && !aborted() {
				pauseBetweenRounds()
				poolWon = tryPoolStep("hard_sym", hardSymPoolSz, hardSymScanSpan, 0, 1, hostPoolRoundDur)
			}
			if !cfg.Gentle && poolWon == nil && !aborted() {
				pauseBetweenRounds()
				refreshHostNat()
				poolWon = tryReverseStep("host_pool", hostPoolScanSpan, 0, 3, hostPoolRoundDur)
			}
		default:
			// Single-egress Cone/Unknown host: start with a lightweight host-first burst so hosts
			// behind inbound-first-remapping CGNATs open their outbound 5-tuple before client packets arrive.
			poolWon = tryPoolStep("burst", 12, 64, 0, 1, 1200*time.Millisecond, 240*time.Millisecond)
			if poolWon == nil && !aborted() {
				poolWon = tryPoolStep("easy_sym", aggressiveEasySymPoolSize, aggressiveEasySymMaxSpan, 0, 1, 800*time.Millisecond)
			}
			if poolWon == nil && !aborted() {
				poolWon = tryReverseStep("reverse_easy", 96, 0, 1, 800*time.Millisecond, 200*time.Millisecond)
			}
			refreshHostNat()
			hostIsHardSym = curHostNAT.Kind == NATHardSym
			hostHasMultiEgress = len(collectHostSeedsForReverse(curHostNAT, getDirectTargets())) > 1
			if poolWon == nil && (hostIsHardSym || hostHasMultiEgress) && !aborted() {
				runHostPoolRounds(3)
			} else if poolWon == nil && !aborted() {
				poolWon = tryReverseStep("host_pool", hostPoolScanSpan, 0, 1, hostPoolRoundDur, 220*time.Millisecond)
				if !cfg.Gentle && poolWon == nil && !aborted() {
					pauseBetweenRounds()
					poolWon = tryPoolStep("hard_sym", hardSymPoolSz, hardSymScanSpan, 0, 1, hostPoolRoundDur)
				}
				if !cfg.Gentle && poolWon == nil && !aborted() {
					pauseBetweenRounds()
					poolWon = tryReverseStep("host_pool", hostPoolScanSpan, 0, 2, hostPoolRoundDur)
				}
			}
		}
	}

	return poolWon, curHostNAT
}
