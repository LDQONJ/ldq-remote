package tunnel

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	maxClockSkewMs   = int64(120 * 1000) // Allow +-120s device clock skew while blocking replays
	nonceTTLMs       = int64(180 * 1000) // Track nonces longer than clock window
	maxNonceCache    = 65536
	maxNoncePerScope = 2048
	maxFailRecords   = 65536
)

func NewNonceHex() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func deriveHMACKey(purpose, room, secret string) []byte {
	sum := sha256.Sum256([]byte(purpose + "|" + room + "|" + secret))
	return sum[:]
}

func SignControlPacket(pkt *ControlPacket, purpose, secret string) {
	if pkt.Timestamp == 0 {
		pkt.Timestamp = time.Now().UnixMilli()
	}
	if pkt.Nonce == "" {
		pkt.Nonce = NewNonceHex()
	}
	key := deriveHMACKey(purpose, pkt.Room, secret)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonicalControlString(pkt)))
	pkt.Sig = hex.EncodeToString(mac.Sum(nil))
}

func VerifyControlHMAC(pkt *ControlPacket, purpose, secret string) bool {
	if pkt.Sig == "" {
		return false
	}
	gotBytes, err := hex.DecodeString(pkt.Sig)
	if err != nil {
		return false
	}
	key := deriveHMACKey(purpose, pkt.Room, secret)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonicalControlString(pkt)))
	return hmac.Equal(mac.Sum(nil), gotBytes)
}

func canonicalControlString(p *ControlPacket) string {
	base := fmt.Sprintf(
		"%s|%s|%s|%s|%s|%d|%s|%s|%s|%s|%s|%d|%d",
		p.Type,
		p.Room,
		p.Role,
		p.Mode,
		p.CertFP,
		p.Timestamp,
		p.Nonce,
		p.Observed,
		p.PeerPublic,
		p.PeerFP,
		strings.Join(p.LocalAddrs, ","),
		p.Seq,
		p.SentNs,
	)
	if p.PairKey != "" || p.HostName != "" || p.PairSalt != "" || p.RemainingSec != 0 {
		base = fmt.Sprintf("%s|pair|%s|%s|%s|%d", base, p.PairKey, p.HostName, p.PairSalt, p.RemainingSec)
	}
	if len(p.ServerAddrs) > 0 || len(p.Candidates) > 0 || p.ProbeRoute != "" {
		cands := make([]string, 0, len(p.Candidates))
		for _, c := range p.Candidates {
			cands = append(cands, c.Kind+"="+c.Addr)
		}
		base = fmt.Sprintf("%s|ds|%s|%s|%s",
			base,
			strings.Join(p.ServerAddrs, ","),
			strings.Join(cands, ","),
			p.ProbeRoute,
		)
	}
	if p.Online || p.HostLastSeenMs != 0 || p.WallpaperHash != "" {
		base = fmt.Sprintf("%s|st|%t|%d|%s", base, p.Online, p.HostLastSeenMs, p.WallpaperHash)
	}
	if p.RelayRttMs != 0 {
		base = fmt.Sprintf("%s|rrtt|%d", base, p.RelayRttMs)
	}
	if p.RelayDisabled {
		base += "|rd=1"
	}
	if hasExtendControlFields(p) {
		base = fmt.Sprintf("%s|ext|%s", base, canonicalExtendOptionsTuple(p))
	}
	return base
}

func hasExtendControlFields(p *ControlPacket) bool {
	if p == nil {
		return false
	}
	return p.ExtendDeviceName != "" ||
		p.ExtendScreenW != 0 ||
		p.ExtendScreenH != 0 ||
		p.ExtendSessionID != "" ||
		p.ExtendOptions != nil
}

func canonicalExtendOptionsTuple(p *ControlPacket) string {
	var optStr string
	if p.ExtendOptions != nil {
		o := p.ExtendOptions
		optStr = fmt.Sprintf("%d:%d:%d:%d:%d:%s:%s:%t:%t",
			o.Width, o.Height, o.FPS, o.BitrateMbps, o.ScalePercent,
			o.Orientation, o.Placement, o.AdaptiveCutout, o.NativeMode)
	}
	return fmt.Sprintf("%s|%d|%d|%s|%s", p.ExtendDeviceName, p.ExtendScreenW, p.ExtendScreenH, p.ExtendSessionID, optStr)
}

func canonicalExtendPeerString(p *ControlPacket) string {
	return fmt.Sprintf(
		"%s|%s|%s|%s|%d|%s|%s|%s",
		p.Type,
		p.Room,
		NormalizeFingerprint(p.CertFP),
		NormalizeFingerprint(p.PeerFP),
		p.Timestamp,
		p.Nonce,
		p.HostName,
		canonicalExtendOptionsTuple(p),
	)
}

// SignExtendPeerPacket signs an end-to-end extend beacon/invite/ack payload so relay forwarding
// cannot tamper with or forge host/mobile extend invitations without the shared room token.
func SignExtendPeerPacket(pkt *ControlPacket, secret string) {
	if pkt == nil {
		return
	}
	if pkt.Timestamp == 0 {
		pkt.Timestamp = time.Now().UnixMilli()
	}
	if pkt.Nonce == "" {
		pkt.Nonce = NewNonceHex()
	}
	key := deriveHMACKey("ldq-extend-peer", pkt.Room, secret)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonicalExtendPeerString(pkt)))
	pkt.PeerSig = hex.EncodeToString(mac.Sum(nil))
}

func VerifyExtendPeerPacket(pkt *ControlPacket, secret string) bool {
	if pkt == nil || pkt.PeerSig == "" {
		return false
	}
	gotBytes, err := hex.DecodeString(pkt.PeerSig)
	if err != nil {
		return false
	}
	key := deriveHMACKey("ldq-extend-peer", pkt.Room, secret)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonicalExtendPeerString(pkt)))
	return hmac.Equal(mac.Sum(nil), gotBytes)
}

func canonicalPunchCoordString(p *ControlPacket) string {
	var planTuple string
	if p.PunchPlan != nil {
		pl := p.PunchPlan
		planTuple = fmt.Sprintf(
			"%s|%s|%s|%s|%d|%d|%d|%d|%d|%d",
			pl.Action,
			pl.PunchID,
			pl.ClientNat,
			pl.PublicIP,
			pl.BasePort,
			pl.StepDir,
			pl.PortSpan,
			pl.Round,
			pl.PortSeed,
			pl.DurationMs,
		)
	}
	return fmt.Sprintf(
		"%s|%s|%s|%d|%s|%t|%s|%s",
		p.Room,
		NormalizeFingerprint(p.CertFP),
		NormalizeFingerprint(p.PeerFP),
		p.Timestamp,
		p.Nonce,
		p.AggressivePunch,
		p.PunchID,
		planTuple,
	)
}

// SignPunchCoordPacket authenticates end-to-end aggressive hole-punch coordination fields
// inside PeerSig without altering legacy canonicalControlString signatures.
func SignPunchCoordPacket(pkt *ControlPacket, secret string) {
	if pkt == nil {
		return
	}
	if pkt.Timestamp == 0 {
		pkt.Timestamp = time.Now().UnixMilli()
	}
	if pkt.Nonce == "" {
		pkt.Nonce = NewNonceHex()
	}
	key := deriveHMACKey("ldq-punch-coord", pkt.Room, secret)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonicalPunchCoordString(pkt)))
	pkt.PeerSig = hex.EncodeToString(mac.Sum(nil))
}

// VerifyPunchCoordPacket verifies the PeerSig HMAC covering aggressive hole-punch metadata.
func VerifyPunchCoordPacket(pkt *ControlPacket, secret string) bool {
	if pkt == nil || pkt.PeerSig == "" {
		return false
	}
	gotBytes, err := hex.DecodeString(pkt.PeerSig)
	if err != nil {
		return false
	}
	key := deriveHMACKey("ldq-punch-coord", pkt.Room, secret)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonicalPunchCoordString(pkt)))
	return hmac.Equal(mac.Sum(nil), gotBytes)
}

type replayEntry struct {
	expMs int64
	scope string
}

// ReplayGuard prevents UDP control/hole-punch packet replay using timestamp + unique nonce tracking.
type ReplayGuard struct {
	mu          sync.Mutex
	seen        map[string]replayEntry
	scopeCounts map[string]int
	maxEntries  int
	maxPerScope int
}

func NewReplayGuard() *ReplayGuard {
	return NewReplayGuardWithLimits(maxNonceCache, maxNoncePerScope)
}

func NewReplayGuardWithLimits(maxEntries, maxPerScope int) *ReplayGuard {
	if maxEntries <= 0 {
		maxEntries = maxNonceCache
	}
	if maxPerScope <= 0 {
		maxPerScope = maxNoncePerScope
	}
	return &ReplayGuard{
		seen:        make(map[string]replayEntry),
		scopeCounts: make(map[string]int),
		maxEntries:  maxEntries,
		maxPerScope: maxPerScope,
	}
}

func (g *ReplayGuard) limitsLocked() (int, int) {
	maxEntries := g.maxEntries
	if maxEntries <= 0 {
		maxEntries = maxNonceCache
	}
	maxPerScope := g.maxPerScope
	if maxPerScope <= 0 {
		maxPerScope = maxNoncePerScope
	}
	return maxEntries, maxPerScope
}

func (g *ReplayGuard) Limits() (maxEntries, maxPerScope int) {
	if g == nil {
		return maxNonceCache, maxNoncePerScope
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.limitsLocked()
}

func (g *ReplayGuard) ValidateFreshness(tsMs int64, nonce string) error {
	return g.ValidateFreshnessAt(tsMs, nonce, time.Now().UnixMilli())
}

func (g *ReplayGuard) ValidateFreshnessAt(tsMs int64, nonce string, nowMs int64) error {
	if len(nonce) < 16 {
		return errors.New("nonce too short")
	}
	if tsMs <= 0 {
		return errors.New("missing timestamp")
	}
	skew := nowMs - tsMs
	if skew < 0 {
		skew = -skew
	}
	if skew > maxClockSkewMs {
		return errors.New("packet timestamp outside anti-replay window")
	}
	return nil
}

func (g *ReplayGuard) CheckAndRecord(scope string, tsMs int64, nonce string) error {
	return g.CheckAndRecordAt(scope, tsMs, nonce, time.Now().UnixMilli())
}

func (g *ReplayGuard) CheckAndRecordAt(scope string, tsMs int64, nonce string, nowMs int64) error {
	if err := g.ValidateFreshnessAt(tsMs, nonce, nowMs); err != nil {
		return err
	}

	key := scope + "|" + nonce
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = make(map[string]replayEntry)
	}
	if g.scopeCounts == nil {
		g.scopeCounts = make(map[string]int)
	}

	if ent, exists := g.seen[key]; exists {
		if ent.expMs > nowMs {
			return errors.New("replayed nonce")
		}
		g.deleteLocked(key, ent)
	}

	maxEntries, maxPerScope := g.limitsLocked()
	if len(g.seen) >= maxEntries {
		g.pruneExpiredLocked(nowMs)
		if len(g.seen) >= maxEntries {
			return errors.New("replay cache full")
		}
	}
	if scope != "" && g.scopeCounts[scope] >= maxPerScope {
		g.pruneExpiredLocked(nowMs)
		if g.scopeCounts[scope] >= maxPerScope {
			return errors.New("replay scope quota exceeded")
		}
	}

	g.seen[key] = replayEntry{expMs: nowMs + nonceTTLMs, scope: scope}
	if scope != "" {
		g.scopeCounts[scope]++
	}
	return nil
}

func (g *ReplayGuard) PruneExpired(nowMs int64) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pruneExpiredLocked(nowMs)
}

func (g *ReplayGuard) deleteLocked(key string, ent replayEntry) {
	delete(g.seen, key)
	if ent.scope != "" {
		if g.scopeCounts[ent.scope] <= 1 {
			delete(g.scopeCounts, ent.scope)
		} else {
			g.scopeCounts[ent.scope]--
		}
	}
}

func (g *ReplayGuard) pruneExpiredLocked(nowMs int64) {
	for k, ent := range g.seen {
		if ent.expMs <= nowMs {
			g.deleteLocked(k, ent)
		}
	}
}

// FailLimiter blocks remote IPs that trigger repeated auth failures.
type FailLimiter struct {
	mu          sync.Mutex
	window      time.Duration
	blockFor    time.Duration
	maxFailures int
	records     map[string]*failRecord
}

type failRecord struct {
	count        int
	windowStart  time.Time
	blockedUntil time.Time
}

func NewFailLimiter(maxFailures int, window, blockFor time.Duration) *FailLimiter {
	return &FailLimiter{
		maxFailures: maxFailures,
		window:      window,
		blockFor:    blockFor,
		records:     make(map[string]*failRecord),
	}
}

func ipKeyFromAddr(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	if rma, ok := addr.(*relayMuxAddr); ok && rma != nil && rma.server != nil {
		addr = rma.server
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		host = addr.String()
	}
	host = strings.Trim(host, "[]")
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	if ip := net.ParseIP(host); ip != nil {
		return normalizeIPString(ip)
	}
	return host
}

func ipLimiterKey(addr net.Addr) string {
	key := ipKeyFromAddr(addr)
	if key == "" {
		return ""
	}
	return "ip:" + key
}

func (f *FailLimiter) IsBlocked(addr net.Addr) bool {
	return f.IsBlockedKey(ipLimiterKey(addr))
}

func (f *FailLimiter) IsBlockedKey(key string) bool {
	if f == nil || key == "" {
		return false
	}
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.records[key]
	if !ok {
		return false
	}
	if now.Before(rec.blockedUntil) {
		return true
	}
	if now.Sub(rec.windowStart) > f.window && now.After(rec.blockedUntil) {
		delete(f.records, key)
	}
	return false
}

func (f *FailLimiter) RecordFailure(addr net.Addr) bool {
	return f.RecordFailureKey(ipLimiterKey(addr))
}

func (f *FailLimiter) PruneExpired() {
	if f == nil {
		return
	}
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruneExpiredLocked(now)
}

func (f *FailLimiter) pruneExpiredLocked(now time.Time) {
	for k, rec := range f.records {
		if now.After(rec.blockedUntil) && now.Sub(rec.windowStart) > f.window {
			delete(f.records, k)
		}
	}
}

func (f *FailLimiter) RecordFailureKey(key string) bool {
	if f == nil || key == "" {
		return false
	}
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.records == nil {
		f.records = make(map[string]*failRecord)
	}
	rec, ok := f.records[key]
	if !ok && len(f.records) >= maxFailRecords {
		f.pruneExpiredLocked(now)
		if len(f.records) >= maxFailRecords {
			var oldestKey string
			var oldestTime time.Time
			var fallbackKey string
			var fallbackTime time.Time
			for k, existing := range f.records {
				if !now.Before(existing.blockedUntil) {
					if oldestKey == "" || existing.windowStart.Before(oldestTime) {
						oldestKey = k
						oldestTime = existing.windowStart
					}
				} else if fallbackKey == "" || existing.blockedUntil.Before(fallbackTime) {
					fallbackKey = k
					fallbackTime = existing.blockedUntil
				}
			}
			if oldestKey != "" {
				delete(f.records, oldestKey)
			} else if fallbackKey != "" {
				delete(f.records, fallbackKey)
			}
		}
	}
	if !ok || now.Sub(rec.windowStart) > f.window {
		rec = &failRecord{windowStart: now}
		f.records[key] = rec
	}
	rec.count++
	if f.maxFailures > 0 && rec.count >= f.maxFailures {
		rec.blockedUntil = now.Add(f.blockFor)
		return true
	}
	return false
}

func (f *FailLimiter) RecordSuccess(addr net.Addr) {
	f.RecordSuccessKey(ipLimiterKey(addr))
}

func (f *FailLimiter) RecordSuccessKey(key string) {
	if f == nil || key == "" {
		return
	}
	f.mu.Lock()
	delete(f.records, key)
	f.mu.Unlock()
}

// ComputeChannelBoundProof binds token possession directly to TLS 1.3 Exported Keying Material
// and both peer certificate SHA-256 fingerprints so MitM cannot relay or intercept tokens.
func ComputeChannelBoundProof(token string, ekm []byte, label, clientFP, hostFP, nonceHex string) []byte {
	key := sha256.Sum256([]byte("ldq-ekm-v2|" + token))
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(ekm)
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(label))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(NormalizeFingerprint(clientFP)))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(NormalizeFingerprint(hostFP)))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(nonceHex))
	return mac.Sum(nil)
}
