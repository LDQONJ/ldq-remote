package tunnel

import (
	"context"
	"errors"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxRooms           = 1024
	defaultMaxRelayBpsPerRoom = int64(25 * 1024 * 1024)
	defaultServerUDPBufferKB  = 7168
	maxPairEntries            = 4096
	maxPairEntriesCap         = 131072
	maxPairRelays             = 1024
	maxPairRelaysPerHost      = 8
	maxClientsPerRoom         = 8
	maxStandbyPerRoom         = 16
	pairRelayTTL              = 45 * time.Second
	pairRelayMaxBytes         = 1024 * 1024
	pairRelayMaxPackets       = 1200
)

type ServerConfig struct {
	ListenAddr         string
	ProbeListenAddr    string // Optional auxiliary IPv4 UDP listener for dual-port NAT behavior detection
	PublicV4           string
	PublicV6           string
	Token              string
	MaxRooms           int
	MaxRelayBpsPerRoom int64
	MaxReplayEntries   int
	MaxReplayPerScope  int
	UDPBufferKB        int
	DisableRelay       bool
}

type endpointSlot struct {
	addr           *net.UDPAddr
	lastSeen       time.Time
	hostRelayRttMs int64
}

type peerRecord struct {
	v4             *endpointSlot
	v6             *endpointSlot
	certFP         string
	hostName       string
	wallpaperHash  string
	hostOS         string
	ctrlStatusBlob string
	locals         []string
	mode           string
	relayMux       bool
	slotID         uint32
	relayActive    bool
	lastRelayRecv  string // "v4" or "v6"
	wireCaps       string
	lastSeen       time.Time
}

type roomIndexKey struct {
	room   string
	hostFP string
}

type serverRoom struct {
	key             roomIndexKey
	host            *peerRecord
	client          *peerRecord            // Legacy single-client slot fallback for non-mux hosts
	clients         map[string]*peerRecord // Active clients keyed by normalized CertFP
	clientBySlot    map[uint32]*peerRecord // RelayMux reverse lookup by slotID
	nextSlotID      uint32
	standby         map[string]*peerRecord
	relayActive     bool
	relayTokens     float64
	relayLastRefill time.Time
}

func (rm *serverRoom) allowRelayBytes(n int, now time.Time, maxBps int64) bool {
	if rm == nil {
		return false
	}
	if maxBps < 0 {
		return true
	}
	if maxBps == 0 {
		maxBps = defaultMaxRelayBpsPerRoom
	}
	maxBurst := float64(maxBps)
	if maxBurst < float64(n) {
		maxBurst = float64(n)
	}
	if rm.relayLastRefill.IsZero() {
		rm.relayTokens = maxBurst
		rm.relayLastRefill = now
	} else if elapsed := now.Sub(rm.relayLastRefill).Seconds(); elapsed > 0 {
		rm.relayTokens += elapsed * float64(maxBps)
		if rm.relayTokens > maxBurst {
			rm.relayTokens = maxBurst
		}
		rm.relayLastRefill = now
	}
	if rm.relayTokens < float64(n) {
		return false
	}
	rm.relayTokens -= float64(n)
	return true
}

type peerIndexEntry struct {
	roomKey roomIndexKey
	role    string
	certFP  string
	slotID  uint32
}

type pairDirectoryEntry struct {
	pairKey   string
	hostV4    *net.UDPAddr
	hostV6    *net.UDPAddr
	certFP    string
	room      string
	hostName  string
	locals    []string
	clients   map[string]*peerRecord
	expiresAt time.Time
}

type pairRelayRoute struct {
	hostAddr    *net.UDPAddr
	hostKey     string
	expiresAt   time.Time
	bytesSent   int64
	packetsSent int
}

type TunnelServer struct {
	cfg                ServerConfig
	conn4              *net.UDPConn
	conn6              *net.UDPConn
	probeConn4         *net.UDPConn
	replay             *ReplayGuard
	limiter            *FailLimiter
	pairLimiter        *FailLimiter
	pairQueryRate      *FailLimiter
	maxRooms           int
	maxPairEntries     int
	maxRelayBpsPerRoom int64
	udpBufferBytes     int
	mu                 sync.Mutex
	rooms              map[roomIndexKey]*serverRoom
	index              map[string]peerIndexEntry
	pairEntries        map[string]*pairDirectoryEntry
	pairRelays         map[string]*pairRelayRoute
	closeCh            chan struct{}
	closeOne           sync.Once
}

func StartServer(cfg ServerConfig) (*TunnelServer, error) {
	rawListen := strings.TrimSpace(cfg.ListenAddr)
	if rawListen == "" {
		rawListen = ":34880"
	}
	host := strings.Trim(rawListen, "[]")
	port := 34880
	if h, p, sErr := net.SplitHostPort(rawListen); sErr == nil {
		host = strings.Trim(strings.TrimSpace(h), "[]")
		if pn, pErr := strconv.Atoi(strings.TrimSpace(p)); pErr == nil && pn >= 0 && pn <= 65535 {
			port = pn
		}
	}
	isWildcard := host == "" || host == "0.0.0.0" || host == "::"

	var (
		c4   *net.UDPConn
		c6   *net.UDPConn
		err4 error
		err6 error
	)

	if isWildcard {
		c4, err4 = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port})
		v6Port := port
		if port == 0 && c4 != nil {
			if ua, ok := c4.LocalAddr().(*net.UDPAddr); ok {
				v6Port = ua.Port
			}
		}
		c6, err6 = listenUDP6Strict(&net.UDPAddr{IP: net.IPv6unspecified, Port: v6Port})
		if c6 == nil && port == 0 && v6Port != 0 {
			c6, err6 = listenUDP6Strict(&net.UDPAddr{IP: net.IPv6unspecified, Port: 0})
		}
		if c4 == nil && c6 == nil {
			if err4 != nil {
				return nil, err4
			}
			return nil, err6
		}
		if c6 == nil && err6 != nil {
			log.Printf("[server] ⚠️ 未开启 IPv6 监听 (%v)，当前仅使用 IPv4", err6)
		}
	} else {
		parsed := net.ParseIP(strings.Trim(host, "[]"))
		if parsed == nil {
			ips, lErr := net.LookupIP(host)
			if lErr != nil || len(ips) == 0 {
				return nil, lErr
			}
			parsed = ips[0]
		}
		if v4 := parsed.To4(); v4 != nil {
			c4, err4 = net.ListenUDP("udp4", &net.UDPAddr{IP: v4, Port: port})
			if err4 != nil {
				return nil, err4
			}
		} else {
			c6, err6 = listenUDP6Strict(&net.UDPAddr{IP: parsed, Port: port})
			if err6 != nil {
				return nil, err6
			}
		}
	}

	maxRooms := cfg.MaxRooms
	if maxRooms <= 0 {
		maxRooms = defaultMaxRooms
	}
	pairCap := maxPairEntries
	if scaled := maxRooms * 2; scaled > pairCap {
		pairCap = scaled
	}
	if pairCap > maxPairEntriesCap {
		pairCap = maxPairEntriesCap
	}
	maxRelayBps := cfg.MaxRelayBpsPerRoom
	if maxRelayBps == 0 {
		maxRelayBps = defaultMaxRelayBpsPerRoom
	}
	appliedBufBytes := applyServerUDPSocketBuffers(c4, cfg.UDPBufferKB)
	if v6Applied := applyServerUDPSocketBuffers(c6, cfg.UDPBufferKB); v6Applied > appliedBufBytes {
		appliedBufBytes = v6Applied
	}

	var probeConn4 *net.UDPConn
	var probeErr error
	rawProbe := strings.TrimSpace(cfg.ProbeListenAddr)
	if strings.EqualFold(rawProbe, "off") || strings.EqualFold(rawProbe, "none") {
		probeConn4 = nil
	} else if rawProbe != "" {
		probeConn4, probeErr = net.ListenUDP("udp4", resolveListenUDP4Addr(rawProbe))
	} else if c4 != nil && !isWildcard && port > 0 && port < 65535 {
		if ua, ok := c4.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil && ua.IP.To4() != nil {
			probeConn4, probeErr = net.ListenUDP("udp4", &net.UDPAddr{IP: ua.IP.To4(), Port: port + 1})
		}
	} else if c4 != nil && isWildcard && port > 0 && port < 65535 {
		probeConn4, probeErr = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port + 1})
	}
	if probeErr != nil {
		log.Printf("[server] ⚠️ 强力打洞双端口 NAT 探测辅端口监听失败 (%v)，将仅使用主端口探测", probeErr)
	}

	return &TunnelServer{
		cfg:                cfg,
		conn4:              c4,
		conn6:              c6,
		probeConn4:         probeConn4,
		replay:             NewReplayGuardWithLimits(cfg.MaxReplayEntries, cfg.MaxReplayPerScope),
		limiter:            NewFailLimiter(8, 2*time.Minute, 3*time.Minute),
		pairLimiter:        NewFailLimiter(5, 5*time.Minute, 10*time.Minute),
		pairQueryRate:      NewFailLimiter(20, time.Minute, 2*time.Minute),
		maxRooms:           maxRooms,
		maxPairEntries:     pairCap,
		maxRelayBpsPerRoom: maxRelayBps,
		udpBufferBytes:     appliedBufBytes,
		rooms:              make(map[roomIndexKey]*serverRoom),
		index:              make(map[string]peerIndexEntry),
		pairEntries:        make(map[string]*pairDirectoryEntry),
		pairRelays:         make(map[string]*pairRelayRoute),
		closeCh:            make(chan struct{}),
	}, nil
}

func applyServerUDPSocketBuffers(conn *net.UDPConn, requestedKB int) int {
	if conn == nil || requestedKB < 0 {
		return 0
	}
	if requestedKB == 0 {
		requestedKB = defaultServerUDPBufferKB
	}
	candidates := []int{requestedKB * 1024}
	for _, fallbackBytes := range []int{4 * 1024 * 1024, 2 * 1024 * 1024, 1024 * 1024, 512 * 1024, 256 * 1024} {
		if fallbackBytes < candidates[0] {
			candidates = append(candidates, fallbackBytes)
		}
	}
	applied := 0
	for _, sz := range candidates {
		if err := conn.SetReadBuffer(sz); err == nil {
			_ = conn.SetWriteBuffer(sz)
			applied = sz
			break
		}
	}
	return applied
}

func (s *TunnelServer) Addr() *net.UDPAddr {
	if s.conn4 != nil {
		return s.conn4.LocalAddr().(*net.UDPAddr)
	}
	if s.conn6 != nil {
		return s.conn6.LocalAddr().(*net.UDPAddr)
	}
	return nil
}

func (s *TunnelServer) Addr6() *net.UDPAddr {
	if s.conn6 != nil {
		return s.conn6.LocalAddr().(*net.UDPAddr)
	}
	return nil
}

func (s *TunnelServer) ProbeAddrV4() string {
	if s == nil || s.probeConn4 == nil {
		return ""
	}
	ua, ok := s.probeConn4.LocalAddr().(*net.UDPAddr)
	if !ok || ua.Port <= 0 {
		return ""
	}
	if pub := strings.TrimSpace(s.cfg.PublicV4); pub != "" {
		h, _ := splitHostPortOrIP(pub, 34880)
		if h != "" {
			return formatHostPort(h, ua.Port)
		}
	}
	if ua.IP != nil && !ua.IP.IsUnspecified() {
		return ua.String()
	}
	return ":" + strconv.Itoa(ua.Port)
}

func (s *TunnelServer) Close() error {
	s.closeOne.Do(func() {
		close(s.closeCh)
		if s.conn4 != nil {
			_ = s.conn4.Close()
		}
		if s.conn6 != nil {
			_ = s.conn6.Close()
		}
		if s.probeConn4 != nil {
			_ = s.probeConn4.Close()
		}
	})
	return nil
}

func resolveListenUDP4Addr(raw string) *net.UDPAddr {
	h, p := splitHostPortOrIP(raw, 0)
	if h == "" || h == "0.0.0.0" || h == "::" {
		return &net.UDPAddr{IP: net.IPv4zero, Port: p}
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")).To4(); ip != nil {
		return &net.UDPAddr{IP: ip, Port: p}
	}
	if ua, err := net.ResolveUDPAddr("udp4", raw); err == nil {
		return ua
	}
	return &net.UDPAddr{IP: net.IPv4zero, Port: p}
}

func (s *TunnelServer) writePacketTo(raw []byte, dst *net.UDPAddr) {
	if len(raw) == 0 || dst == nil {
		return
	}
	norm := normalizeUDPAddr(dst)
	if norm == nil {
		return
	}
	if addrFamily(norm) == "v6" {
		if s.conn6 != nil {
			_, _ = s.conn6.WriteToUDP(raw, norm)
		}
		return
	}
	if s.conn4 != nil {
		_, _ = s.conn4.WriteToUDP(raw, norm)
	}
}

func (s *TunnelServer) Run(ctx context.Context) error {
	authDesc := "开放信令(建议配置 -token 启用服务端 HMAC 静默隐身)"
	if s.cfg.Token != "" {
		authDesc = "HMAC-SHA256 鉴权 + 抗重放 + 静默丢弃"
	}
	relayModeDesc := "完整中继 + P2P 打洞信令"
	if s.cfg.DisableRelay {
		relayModeDesc = "仅 P2P 打洞/信令/配对/副屏模式 (-p2p-only，不提供中继转发)"
	}
	var addrsDesc []string
	if s.conn4 != nil {
		addrsDesc = append(addrsDesc, "v4="+s.conn4.LocalAddr().String())
	}
	if s.conn6 != nil {
		addrsDesc = append(addrsDesc, "v6="+s.conn6.LocalAddr().String())
	}
	if s.probeConn4 != nil {
		addrsDesc = append(addrsDesc, "probe="+s.probeConn4.LocalAddr().String())
	}
	maxReplayEntries, maxReplayPerScope := s.replay.Limits()
	log.Printf("[server] ldq-tunnel listening on UDP [%s] (%s | %s) | maxRooms=%d replayCache=%d replayPerScope=%d udpBufKB=%d",
		strings.Join(addrsDesc, ", "), relayModeDesc, authDesc, s.maxRooms, maxReplayEntries, maxReplayPerScope, s.udpBufferBytes/1024)

	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = s.Close()
				return
			case <-s.closeCh:
				return
			case <-ticker.C:
				s.pruneExpiredWithLimiters(90 * time.Second)
			}
		}
	}()

	var wg sync.WaitGroup
	if s.conn4 != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.serveSocket(ctx, s.conn4, "v4")
		}()
	}
	if s.conn6 != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.serveSocket(ctx, s.conn6, "v6")
		}()
	}
	if s.probeConn4 != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.serveProbeSocket(ctx, s.probeConn4)
		}()
	}
	wg.Wait()
	return nil
}

func (s *TunnelServer) serveProbeSocket(ctx context.Context, conn *net.UDPConn) {
	buf := make([]byte, 2048)
	for {
		n, remote, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.closeCh:
				return
			case <-ctx.Done():
				return
			default:
				if errors.Is(err, net.ErrClosed) {
					return
				}
				continue
			}
		}
		normRemote := normalizeUDPAddr(remote)
		if normRemote == nil || s.limiter.IsBlocked(normRemote) || !isControlPacket(buf[:n]) {
			continue
		}
		pkt, decErr := decodeControlPacket(buf[:n])
		if decErr != nil || pkt.Type != MsgNatProbe {
			continue
		}
		if len(NormalizeFingerprint(pkt.CertFP)) != 64 || pkt.Room == "" {
			continue
		}
		if err := s.replay.ValidateFreshness(pkt.Timestamp, pkt.Nonce); err != nil {
			continue
		}
		if s.cfg.Token != "" && !VerifyControlHMAC(&pkt, "ldq-server", s.cfg.Token) {
			s.limiter.RecordFailure(normRemote)
			continue
		}
		if err := s.replay.CheckAndRecord("natp:"+ipKeyFromAddr(normRemote), pkt.Timestamp, pkt.Nonce); err != nil {
			continue
		}
		resp := ControlPacket{
			Type:     MsgNatProbeResp,
			Room:     pkt.Room,
			Observed: normRemote.String(),
			Seq:      pkt.Seq,
			SentNs:   pkt.SentNs,
		}
		if s.cfg.Token != "" {
			SignControlPacket(&resp, "ldq-server", s.cfg.Token)
		} else {
			resp.Timestamp = time.Now().UnixMilli()
			resp.Nonce = NewNonceHex()
		}
		if raw, eErr := encodeControlPacket(resp); eErr == nil {
			_, _ = conn.WriteToUDP(raw, normRemote)
		}
	}
}

func (s *TunnelServer) serveSocket(ctx context.Context, conn *net.UDPConn, fam string) {
	buf := make([]byte, 4096)
	for {
		n, remote, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.closeCh:
				return
			case <-ctx.Done():
				return
			default:
				if errors.Is(err, net.ErrClosed) {
					return
				}
				continue
			}
		}
		normRemote := normalizeUDPAddr(remote)
		if normRemote == nil || s.limiter.IsBlocked(normRemote) {
			continue
		}

		if isRelayMuxPacket(buf[:n]) {
			s.relayHostMuxPacket(buf[:n], fam, normRemote)
			continue
		}
		if isControlPacket(buf[:n]) {
			pkt, decErr := decodeControlPacket(buf[:n])
			if decErr == nil {
				s.handleControl(pkt, buf[:n], fam, normRemote)
			}
			continue
		}

		// Non-control UDP packets are raw end-to-end encrypted QUIC datagrams to relay.
		s.relayPacket(buf[:n], fam, normRemote)
	}
}

func upsertPeerSlot(p *peerRecord, remote *net.UDPAddr, fam string, now time.Time) (changed bool) {
	if p == nil || remote == nil {
		return false
	}
	cp := copyUDPAddr(remote)
	var prevRtt int64
	if fam == "v6" {
		if p.v6 != nil {
			prevRtt = p.v6.hostRelayRttMs
		}
		changed = p.v6 == nil || p.v6.addr.String() != cp.String()
		p.v6 = &endpointSlot{addr: cp, lastSeen: now, hostRelayRttMs: prevRtt}
	} else {
		if p.v4 != nil {
			prevRtt = p.v4.hostRelayRttMs
		}
		changed = p.v4 == nil || p.v4.addr.String() != cp.String()
		p.v4 = &endpointSlot{addr: cp, lastSeen: now, hostRelayRttMs: prevRtt}
	}
	p.lastSeen = now
	return changed
}

func hostSlotRelayRttMs(h *peerRecord, preferFam string, now time.Time, maxAge time.Duration) int64 {
	if h == nil {
		return 0
	}
	freshPositive := func(s *endpointSlot) int64 {
		if s != nil && s.addr != nil && now.Sub(s.lastSeen) < maxAge && s.hostRelayRttMs > 0 {
			return s.hostRelayRttMs
		}
		return 0
	}
	if preferFam == "v6" {
		if r := freshPositive(h.v6); r > 0 {
			return r
		}
		return freshPositive(h.v4)
	}
	if r := freshPositive(h.v4); r > 0 {
		return r
	}
	return freshPositive(h.v6)
}

func peerPrimaryAddr(p *peerRecord, preferFam string) *net.UDPAddr {
	if p == nil {
		return nil
	}
	if preferFam == "v6" && p.v6 != nil && p.v6.addr != nil {
		return p.v6.addr
	}
	if preferFam == "v4" && p.v4 != nil && p.v4.addr != nil {
		return p.v4.addr
	}
	if p.v4 != nil && p.v4.addr != nil {
		return p.v4.addr
	}
	if p.v6 != nil && p.v6.addr != nil {
		return p.v6.addr
	}
	return nil
}

func peerSlotAddrExact(p *peerRecord, fam string) *net.UDPAddr {
	if p == nil {
		return nil
	}
	if fam == "v6" {
		if p.v6 != nil {
			return p.v6.addr
		}
		return nil
	}
	if p.v4 != nil {
		return p.v4.addr
	}
	return nil
}

func peerActiveSlotAddr(p *peerRecord, preferFam string, now time.Time, maxAge time.Duration) *net.UDPAddr {
	if p == nil {
		return nil
	}
	fresh := func(s *endpointSlot) bool {
		return s != nil && s.addr != nil && now.Sub(s.lastSeen) < maxAge
	}
	if preferFam == "v6" && fresh(p.v6) {
		return p.v6.addr
	}
	if preferFam == "v4" && fresh(p.v4) {
		return p.v4.addr
	}
	if p.v6 != nil && p.v4 != nil && fresh(p.v6) && fresh(p.v4) {
		if p.v6.lastSeen.After(p.v4.lastSeen) {
			return p.v6.addr
		}
		return p.v4.addr
	}
	if fresh(p.v4) {
		return p.v4.addr
	}
	if fresh(p.v6) {
		return p.v6.addr
	}
	return nil
}

func buildPeerCandidates(p *peerRecord, now time.Time, maxAge time.Duration) []CandidateEndpoint {
	if p == nil {
		return nil
	}
	var cands []CandidateEndpoint
	if p.v6 != nil && p.v6.addr != nil && now.Sub(p.v6.lastSeen) < maxAge {
		cands = append(cands, CandidateEndpoint{Kind: RouteP2PV6, Addr: p.v6.addr.String()})
	}
	if p.v4 != nil && p.v4.addr != nil && now.Sub(p.v4.lastSeen) < maxAge {
		cands = append(cands, CandidateEndpoint{Kind: RouteP2PV4, Addr: p.v4.addr.String()})
	}
	for _, raw := range p.locals {
		ua, err := net.ResolveUDPAddr("udp", raw)
		if err != nil {
			continue
		}
		ua = normalizeUDPAddr(ua)
		if ua == nil || ua.Port <= 0 {
			continue
		}
		if addrFamily(ua) == "v6" {
			if isGlobalUnicastIPv6(ua.IP) {
				cands = append(cands, CandidateEndpoint{Kind: RouteP2PV6, Addr: ua.String()})
			} else if isUniqueLocalIPv6(ua.IP) && !isFakeIPRange(ua.IP) {
				cands = append(cands, CandidateEndpoint{Kind: RouteOverlayV6, Addr: ua.String()})
			}
		} else if isFakeIPRange(ua.IP) {
			continue
		} else if isCGNATRFC6598(ua.IP) {
			cands = append(cands, CandidateEndpoint{Kind: RouteOverlayV4, Addr: ua.String()})
		} else if isLocalLANOrPrivateIPv4(ua.IP) {
			cands = append(cands, CandidateEndpoint{Kind: RouteLanV4, Addr: ua.String()})
		} else if isPublicRoutableIPv4(ua.IP) {
			cands = append(cands, CandidateEndpoint{Kind: RouteP2PV4, Addr: ua.String()})
		}
	}
	if cands := dedupeCandidates(cands); len(cands) > 24 {
		return cands[:24]
	}
	return dedupeCandidates(cands)
}

func mergeStringsUnique(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	out := make([]string, 0, len(existing)+len(incoming))
	for _, s := range existing {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	for _, s := range incoming {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

func capUniqueStrings(in []string, maxCount int) []string {
	merged := mergeStringsUnique(nil, in)
	if maxCount > 0 && len(merged) > maxCount {
		return merged[:maxCount]
	}
	return merged
}

func (s *TunnelServer) handleControl(pkt ControlPacket, raw []byte, fam string, remote *net.UDPAddr) {
	normFP := NormalizeFingerprint(pkt.CertFP)
	if len(normFP) != 64 {
		return
	}
	if pkt.Type != MsgPairQuery && pkt.Room == "" {
		return
	}

	if err := s.replay.ValidateFreshness(pkt.Timestamp, pkt.Nonce); err != nil {
		log.Printf("[server] silent drop stale/malformed nonce packet from %s (%v)", remote, err)
		return
	}

	now := time.Now()

	// Relay-mode end-to-end RTT/loss probes carry "ldq-punch" HMAC for the peer Host instead of
	// "ldq-server"; verify room participation BEFORE touching the anti-replay cache.
	if (pkt.Type == MsgPunchPing || pkt.Type == MsgPunchPong) && pkt.Mode == ModeRelay {
		if s.cfg.DisableRelay {
			return
		}
		s.handleRelayControlProbeLocked(pkt, raw, fam, remote, normFP, now)
		return
	}

	// MsgPairQuery comes from an unconfigured mobile device before knowing a room/token.
	// Check per-IP rate limits BEFORE touching ReplayGuard so unauthenticated floods cannot exhaust replay cache.
	if pkt.Type == MsgPairQuery {
		if s.pairLimiter.IsBlocked(remote) || s.pairQueryRate.IsBlocked(remote) {
			if s.pairQueryRate.RecordFailure(remote) {
				s.limiter.RecordFailure(remote)
			}
			return
		}
		if s.pairQueryRate.RecordFailure(remote) {
			s.limiter.RecordFailure(remote)
			return
		}
		if pkt.PairKey == "" {
			s.pairLimiter.RecordFailure(remote)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		entry, ok := s.pairEntries[pkt.PairKey]
		if !ok || now.After(entry.expiresAt) {
			if ok {
				s.purgePairRelaysForEntryLocked(entry)
				delete(s.pairEntries, pkt.PairKey)
			}
			s.pairLimiter.RecordFailure(remote)
			return
		}
		if err := s.replay.CheckAndRecord("pairq:"+ipKeyFromAddr(remote), pkt.Timestamp, pkt.Nonce); err != nil {
			log.Printf("[server] silent drop replayed pair query from %s (%v)", remote, err)
			return
		}
		s.pairLimiter.RecordSuccess(remote)
		if entry.clients == nil {
			entry.clients = make(map[string]*peerRecord)
		}
		if cli := entry.clients[normFP]; cli != nil {
			upsertPeerSlot(cli, remote, fam, now)
		} else {
			if len(entry.clients) >= maxClientsPerRoom {
				var oldestFP string
				var oldestTime time.Time
				for fp, c := range entry.clients {
					if c == nil || oldestFP == "" || c.lastSeen.Before(oldestTime) {
						oldestFP = fp
						if c != nil {
							oldestTime = c.lastSeen
						}
					}
				}
				if oldestFP != "" {
					delete(entry.clients, oldestFP)
				}
			}
			cli := &peerRecord{certFP: normFP}
			upsertPeerSlot(cli, remote, fam, now)
			entry.clients[normFP] = cli
		}
		hostRec := &peerRecord{
			certFP: entry.certFP,
			locals: append([]string(nil), entry.locals...),
		}
		if entry.hostV4 != nil {
			hostRec.v4 = &endpointSlot{addr: copyUDPAddr(entry.hostV4), lastSeen: now}
		}
		if entry.hostV6 != nil {
			hostRec.v6 = &endpointSlot{addr: copyUDPAddr(entry.hostV6), lastSeen: now}
		}
		if rm, ok := s.rooms[roomIndexKey{room: entry.room, hostFP: entry.certFP}]; ok && rm.host != nil && now.Sub(rm.host.lastSeen) < 60*time.Second {
			if rm.host.v4 != nil {
				hostRec.v4 = rm.host.v4
				entry.hostV4 = copyUDPAddr(rm.host.v4.addr)
			}
			if rm.host.v6 != nil {
				hostRec.v6 = rm.host.v6
				entry.hostV6 = copyUDPAddr(rm.host.v6.addr)
			}
			hostRec.locals = mergeStringsUnique(hostRec.locals, rm.host.locals)
		}
		relayHost := peerPrimaryAddr(hostRec, fam)
		if relayHost == nil {
			return
		}
		hostKey := entry.certFP
		if hostKey == "" {
			hostKey = relayHost.String()
		}
		remoteKey := remote.String()
		if !s.cfg.DisableRelay {
			if existingPR, hasPR := s.pairRelays[remoteKey]; hasPR && !now.After(existingPR.expiresAt) && existingPR.hostKey == hostKey {
				existingPR.hostAddr = copyUDPAddr(relayHost)
				existingPR.expiresAt = now.Add(pairRelayTTL)
			} else {
				hostRelayCount := 0
				for _, pr := range s.pairRelays {
					if pr != nil && !now.After(pr.expiresAt) && pr.hostKey == hostKey {
						hostRelayCount++
					}
				}
				if len(s.pairRelays) < maxPairRelays && hostRelayCount < maxPairRelaysPerHost {
					s.pairRelays[remoteKey] = &pairRelayRoute{
						hostAddr:  copyUDPAddr(relayHost),
						hostKey:   hostKey,
						expiresAt: now.Add(pairRelayTTL),
					}
				}
			}
		}
		candsForClient := buildPeerCandidates(hostRec, now, 60*time.Second)
		pairPeerForClient := ControlPacket{
			Type:       MsgPairPeerInfo,
			Room:       entry.room,
			Role:       "host",
			Observed:   remote.String(),
			PeerPublic: relayHost.String(),
			PeerFP:     entry.certFP,
			LocalAddrs: hostRec.locals,
			Candidates: candsForClient,
			HostName:   entry.hostName,
			Mode:       pkt.Mode,
			PairKey:    entry.pairKey,
		}
		if fam != "v6" {
			if pa := s.ProbeAddrV4(); pa != "" {
				pairPeerForClient.ServerAddrs = []string{pa}
			}
		}
		s.sendSignedServerControlLocked(pairPeerForClient, remote)

		var candsForHost []CandidateEndpoint
		if fam == "v6" {
			candsForHost = append(candsForHost, CandidateEndpoint{Kind: RouteP2PV6, Addr: remote.String()})
		} else {
			candsForHost = append(candsForHost, CandidateEndpoint{Kind: RouteP2PV4, Addr: remote.String()})
		}
		s.sendSignedServerControlLocked(ControlPacket{
			Type:       MsgPairPeerInfo,
			Room:       entry.room,
			Role:       "client",
			PeerPublic: remote.String(),
			PeerFP:     normFP,
			LocalAddrs: pkt.LocalAddrs,
			Candidates: candsForHost,
			Mode:       pkt.Mode,
			PairKey:    entry.pairKey,
		}, relayHost)
		return
	}

	allowUnauthPairCoord := false
	if s.cfg.Token != "" && !VerifyControlHMAC(&pkt, "ldq-server", s.cfg.Token) {
		if pkt.Type == MsgPunchCoord && pkt.PairKey != "" && pkt.Room != "" && !s.pairLimiter.IsBlocked(remote) && !s.pairQueryRate.IsBlocked(remote) {
			s.mu.Lock()
			entry, ok := s.pairEntries[pkt.PairKey]
			if ok && !now.After(entry.expiresAt) && entry.room == pkt.Room &&
				(entry.certFP == normFP || (entry.clients != nil && entry.clients[normFP] != nil)) {
				allowUnauthPairCoord = true
			}
			s.mu.Unlock()
		}
		if !allowUnauthPairCoord {
			if pkt.Type == MsgPunchCoord && pkt.PairKey != "" {
				s.pairLimiter.RecordFailure(remote)
			}
			if blocked := s.limiter.RecordFailure(remote); blocked {
				log.Printf("[server] blocked repeated invalid HMAC source %s", remote)
			}
			return
		}
	}
	if err := s.replay.CheckAndRecord("srv:"+ipKeyFromAddr(remote), pkt.Timestamp, pkt.Nonce); err != nil {
		log.Printf("[server] silent drop replayed/stale packet from %s (%v)", remote, err)
		return
	}

	if pkt.Type == MsgNatProbe {
		resp := ControlPacket{
			Type:     MsgNatProbeResp,
			Room:     pkt.Room,
			Observed: remote.String(),
			Seq:      pkt.Seq,
			SentNs:   pkt.SentNs,
		}
		if fam != "v6" {
			if pa := s.ProbeAddrV4(); pa != "" {
				resp.ServerAddrs = []string{pa}
			}
		}
		s.sendSignedServerControlLocked(resp, remote)
		return
	}

	if pkt.Type == MsgPairRegister {
		if pkt.PairKey == "" {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if pkt.RemainingSec <= 0 {
			if existing, ok := s.pairEntries[pkt.PairKey]; ok && existing.certFP == normFP {
				s.purgePairRelaysForEntryLocked(existing)
				delete(s.pairEntries, pkt.PairKey)
			}
			return
		}
		ttl := time.Duration(pkt.RemainingSec) * time.Second
		if ttl > 5*time.Minute {
			ttl = 5 * time.Minute
		}
		existing := s.pairEntries[pkt.PairKey]
		if existing != nil && existing.certFP != normFP && now.Before(existing.expiresAt) {
			return
		}
		if existing == nil {
			pairCap := s.maxPairEntries
			if pairCap <= 0 {
				pairCap = maxPairEntries
			}
			if len(s.pairEntries) >= pairCap {
				for pk, pe := range s.pairEntries {
					if now.After(pe.expiresAt) {
						s.purgePairRelaysForEntryLocked(pe)
						delete(s.pairEntries, pk)
					}
				}
			}
			if len(s.pairEntries) >= pairCap {
				return
			}
		}
		if existing == nil || existing.certFP != normFP {
			existing = &pairDirectoryEntry{
				pairKey: pkt.PairKey,
				certFP:  normFP,
			}
			s.pairEntries[pkt.PairKey] = existing
		}
		existing.room = pkt.Room
		existing.hostName = pkt.HostName
		existing.locals = mergeStringsUnique(existing.locals, pkt.LocalAddrs)
		existing.expiresAt = now.Add(ttl)
		if fam == "v6" {
			existing.hostV6 = copyUDPAddr(remote)
		} else {
			existing.hostV4 = copyUDPAddr(remote)
		}
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if pkt.Type == MsgHostStatusQuery {
		expectedFP := NormalizeFingerprint(pkt.PeerFP)
		rm := s.resolveRoomByHintLocked(pkt.Room, expectedFP, now)
		online := rm != nil && rm.host != nil && now.Sub(rm.host.lastSeen) < 60*time.Second
		if online && expectedFP != "" && rm.host.certFP != expectedFP {
			online = false
		}
		reply := ControlPacket{
			Type:   MsgHostStatusReply,
			Room:   pkt.Room,
			Seq:    pkt.Seq,
			SentNs: pkt.SentNs,
			Online: online,
		}
		if online && expectedFP != "" {
			reply.PeerFP = rm.host.certFP
			reply.HostName = rm.host.hostName
			reply.WallpaperHash = rm.host.wallpaperHash
			reply.HostOS = rm.host.hostOS
			reply.CtrlStatusBlob = rm.host.ctrlStatusBlob
			reply.WireCaps = rm.host.wireCaps
			reply.HostLastSeenMs = now.Sub(rm.host.lastSeen).Milliseconds()
			reply.RelayRttMs = hostSlotRelayRttMs(rm.host, fam, now, 60*time.Second)
			reply.LocalAddrs = append([]string(nil), rm.host.locals...)
			reply.Candidates = buildPeerCandidates(rm.host, now, 60*time.Second)
		}
		s.sendSignedServerControlLocked(reply, remote)
		return
	}

	if pkt.Type == MsgSessionKick {
		targetHostFP := NormalizeFingerprint(pkt.PeerFP)
		if len(targetHostFP) != 64 {
			return
		}
		rm := s.rooms[roomIndexKey{room: pkt.Room, hostFP: targetHostFP}]
		if rm == nil || rm.host == nil || now.Sub(rm.host.lastSeen) >= 60*time.Second {
			return
		}
		if len(pkt.E2EBlob) == 0 || len(pkt.E2EBlob) > maxE2EBlobLen || pkt.PeerSig == "" {
			return
		}
		if NormalizeFingerprint(pkt.PeerFP) != rm.host.certFP {
			return
		}
		if rm.standby == nil {
			rm.standby = make(map[string]*peerRecord)
		}
		rec := rm.standby[normFP]
		if rec == nil {
			for fp, sb := range rm.standby {
				if sb == nil || now.Sub(sb.lastSeen) >= 60*time.Second {
					delete(rm.standby, fp)
				}
			}
			if len(rm.standby) >= maxStandbyPerRoom {
				var oldestFP string
				var oldestTime time.Time
				for fp, sb := range rm.standby {
					if sb == nil || oldestFP == "" || sb.lastSeen.Before(oldestTime) {
						oldestFP = fp
						if sb != nil {
							oldestTime = sb.lastSeen
						}
					}
				}
				if oldestFP != "" {
					delete(rm.standby, oldestFP)
				}
			}
			rec = &peerRecord{certFP: normFP}
			rm.standby[normFP] = rec
		}
		upsertPeerSlot(rec, remote, fam, now)
		hostDst := peerActiveSlotAddr(rm.host, fam, now, 60*time.Second)
		if hostDst == nil {
			hostDst = peerPrimaryAddr(rm.host, fam)
		}
		if hostDst == nil {
			return
		}
		fwd := pkt
		fwd.Observed = remote.String()
		fwd.Sig = ""
		s.sendSignedServerControlLocked(fwd, hostDst)
		return
	}

	if pkt.Type == MsgSessionKickAck {
		rm := s.rooms[roomIndexKey{room: pkt.Room, hostFP: normFP}]
		if rm == nil || rm.host == nil || rm.host.certFP != normFP || now.Sub(rm.host.lastSeen) >= 60*time.Second {
			return
		}
		if len(pkt.E2EBlob) == 0 || len(pkt.E2EBlob) > maxE2EBlobLen || pkt.PeerSig == "" {
			return
		}
		targetFP := NormalizeFingerprint(pkt.PeerFP)
		if len(targetFP) != 64 {
			return
		}
		var target *peerRecord
		if rm.standby != nil {
			target = rm.standby[targetFP]
		}
		if (target == nil || now.Sub(target.lastSeen) >= 90*time.Second) && rm.clients != nil {
			target = rm.clients[targetFP]
		}
		if (target == nil || now.Sub(target.lastSeen) >= 90*time.Second) && rm.client != nil && rm.client.certFP == targetFP {
			target = rm.client
		}
		if target != nil && now.Sub(target.lastSeen) < 90*time.Second {
			dst := peerActiveSlotAddr(target, fam, now, 90*time.Second)
			if dst == nil {
				dst = peerPrimaryAddr(target, fam)
			}
			if dst != nil {
				fwd := pkt
				fwd.Sig = ""
				s.sendSignedServerControlLocked(fwd, dst)
			}
		}
		return
	}

	if pkt.Type == MsgPunchCoord {
		rm := s.resolveRoomForParticipantLocked(pkt.Room, pkt.Role, normFP, NormalizeFingerprint(pkt.PeerFP), remote, now)
		var dst *net.UDPAddr
		isSenderClient := false
		if rm != nil {
			if rm.clients != nil {
				if c := rm.clients[normFP]; c != nil && now.Sub(c.lastSeen) < 60*time.Second {
					isSenderClient = true
				}
			}
			if !isSenderClient && rm.client != nil && rm.client.certFP == normFP && now.Sub(rm.client.lastSeen) < 60*time.Second {
				isSenderClient = true
			}
			switch {
			case isSenderClient:
				if fam != "v6" && rm.host != nil && rm.host.v4 != nil && now.Sub(rm.host.v4.lastSeen) < 60*time.Second {
					dst = rm.host.v4.addr
				} else {
					dst = peerActiveSlotAddr(rm.host, fam, now, 60*time.Second)
				}
			case rm.host != nil && rm.host.certFP == normFP && now.Sub(rm.host.lastSeen) < 60*time.Second:
				targetFP := NormalizeFingerprint(pkt.PeerFP)
				var cli *peerRecord
				if targetFP != "" && rm.clients != nil {
					cli = rm.clients[targetFP]
				}
				if cli == nil && rm.client != nil && (targetFP == "" || rm.client.certFP == targetFP) {
					cli = rm.client
				}
				if fam != "v6" && cli != nil && cli.v4 != nil && now.Sub(cli.v4.lastSeen) < 60*time.Second {
					dst = cli.v4.addr
				} else {
					dst = peerActiveSlotAddr(cli, fam, now, 60*time.Second)
				}
			}
		}

		// PIN pairing uses PairKey directory entries rather than MsgJoin room client slots;
		// route PunchCoord / host_nat through active matching pairEntries as well.
		if dst == nil {
			targetFP := NormalizeFingerprint(pkt.PeerFP)
			var pe *pairDirectoryEntry
			if pkt.PairKey != "" {
				if cand, ok := s.pairEntries[pkt.PairKey]; ok && cand != nil && !now.After(cand.expiresAt) && cand.room == pkt.Room {
					pe = cand
				}
			} else if targetFP != "" {
				for _, cand := range s.pairEntries {
					if cand != nil && !now.After(cand.expiresAt) && cand.room == pkt.Room && cand.certFP == normFP &&
						cand.clients != nil && cand.clients[targetFP] != nil {
						pe = cand
						break
					}
				}
			}
			if pe != nil {
				if pe.certFP == normFP {
					var cli *peerRecord
					if targetFP != "" && pe.clients != nil {
						cli = pe.clients[targetFP]
					}
					if cli != nil {
						if fam != "v6" && cli.v4 != nil && now.Sub(cli.v4.lastSeen) < 60*time.Second {
							dst = cli.v4.addr
						} else {
							dst = peerActiveSlotAddr(cli, fam, now, 60*time.Second)
						}
					}
				} else if pe.clients != nil && pe.clients[normFP] != nil {
					upsertPeerSlot(pe.clients[normFP], remote, fam, now)
					if rm != nil && rm.host != nil && now.Sub(rm.host.lastSeen) < 60*time.Second {
						if fam != "v6" && rm.host.v4 != nil {
							dst = rm.host.v4.addr
						} else {
							dst = peerActiveSlotAddr(rm.host, fam, now, 60*time.Second)
						}
					}
					if dst == nil {
						if fam != "v6" && pe.hostV4 != nil {
							dst = pe.hostV4
						} else if pe.hostV4 != nil {
							dst = pe.hostV4
						} else {
							dst = pe.hostV6
						}
					}
				}
			}
		}

		if dst == nil {
			return
		}
		fwd := pkt
		fwd.Observed = remote.String()
		fwd.Sig = ""
		s.sendSignedServerControlLocked(fwd, dst)
		return
	}

	switch pkt.Type {
	case MsgRegister:
		rm, ok := s.ensureRoomLocked(pkt.Room, normFP)
		if !ok {
			log.Printf("[server] room capacity (%d) reached, ignoring %s room=%s", s.maxRooms, pkt.Type, pkt.Room)
			return
		}
		if rm.host != nil && now.Sub(rm.host.lastSeen) < 5*time.Minute && rm.host.certFP != normFP {
			log.Printf("[server] room=%s rejected host hijack attempt from %s (fp=%s)", pkt.Room, remote, ShortFingerprint(normFP))
			return
		}
		if rm.host == nil || rm.host.certFP != normFP {
			if rm.host != nil {
				s.deleteHostIndexLocked(rm.host)
			}
			rm.host = &peerRecord{certFP: normFP}
		}
		oldSlotAddr := peerSlotAddrExact(rm.host, fam)
		changed := upsertPeerSlot(rm.host, remote, fam, now)
		if pkt.RelayRttMs > 0 {
			if fam == "v6" && rm.host.v6 != nil {
				rm.host.v6.hostRelayRttMs = pkt.RelayRttMs
			} else if fam != "v6" && rm.host.v4 != nil {
				rm.host.v4.hostRelayRttMs = pkt.RelayRttMs
			}
		}
		if changed && oldSlotAddr != nil && oldSlotAddr.String() != remote.String() {
			delete(s.index, oldSlotAddr.String())
		}
		if hn := strings.TrimSpace(pkt.HostName); hn != "" {
			rm.host.hostName = hn
		}
		rm.host.wallpaperHash = strings.TrimSpace(pkt.WallpaperHash)
		if hos := NormalizeHostOS(pkt.HostOS); hos != "" {
			rm.host.hostOS = hos
		}
		if pkt.WireCaps != "" && len(pkt.WireCaps) <= 64 {
			rm.host.wireCaps = pkt.WireCaps
		}
		rm.host.relayMux = pkt.RelayMux
		if len(pkt.CtrlStatusBlob) <= maxCtrlStatusBlobLen {
			rm.host.ctrlStatusBlob = pkt.CtrlStatusBlob
		}
		if len(pkt.LocalAddrs) > 0 {
			rm.host.locals = capUniqueStrings(pkt.LocalAddrs, 24)
		} else if changed {
			rm.host.locals = nil
		}
		s.index[remote.String()] = peerIndexEntry{roomKey: rm.key, role: "host", certFP: normFP}
		if changed {
			log.Printf("[server] room=%s host registered [%s] at %s (fp=%s mux=%v)", pkt.Room, fam, remote, ShortFingerprint(normFP), pkt.RelayMux)
		}
		s.sendSignedServerControlLocked(ControlPacket{
			Type:     MsgRegistered,
			Room:     pkt.Room,
			Observed: remote.String(),
			SentNs:   pkt.SentNs,
		}, remote)

		pushedAny := false
		for _, cli := range rm.clients {
			if cli != nil && now.Sub(cli.lastSeen) < 45*time.Second {
				s.pushPeerPairForClientLocked(pkt.Room, rm, cli, now)
				pushedAny = true
			}
		}
		if !pushedAny && rm.client != nil && now.Sub(rm.client.lastSeen) < 45*time.Second {
			s.pushPeerPairForClientLocked(pkt.Room, rm, rm.client, now)
		}

	case MsgJoin:
		wantHostFP := NormalizeFingerprint(pkt.PeerFP)
		var rm *serverRoom
		if wantHostFP != "" {
			var ok bool
			rm, ok = s.ensureRoomLocked(pkt.Room, wantHostFP)
			if !ok {
				log.Printf("[server] room capacity (%d) reached, ignoring %s room=%s", s.maxRooms, pkt.Type, pkt.Room)
				return
			}
		} else {
			rm = s.resolveUniqueRoomByNameLocked(pkt.Room, now, true)
			if rm == nil {
				log.Printf("[server] room=%s ignored ambiguous or missing blind client join from %s", pkt.Room, remote)
				return
			}
		}
		if rm.host != nil && wantHostFP != "" && rm.host.certFP != wantHostFP {
			log.Printf("[server] room=%s rejected client join with mismatched target FP from %s", pkt.Room, remote)
			return
		}
		if rm.host != nil && wantHostFP == "" {
			hasOtherClient := rm.client != nil && rm.client.certFP != normFP && now.Sub(rm.client.lastSeen) < 15*time.Second
			if !hasOtherClient {
				for fp, c := range rm.clients {
					if c != nil && fp != normFP && now.Sub(c.lastSeen) < 15*time.Second {
						hasOtherClient = true
						break
					}
				}
			}
			if hasOtherClient && (rm.relayActive || len(rm.clients) > 0) {
				log.Printf("[server] room=%s rejected blind client overwrite during active session from %s", pkt.Room, remote)
				return
			}
		}

		if rm.clients == nil {
			rm.clients = make(map[string]*peerRecord)
		}
		if rm.clientBySlot == nil {
			rm.clientBySlot = make(map[uint32]*peerRecord)
		}
		for fp, c := range rm.clients {
			if c == nil || now.Sub(c.lastSeen) > 90*time.Second {
				if c != nil {
					s.deleteHostIndexLocked(c)
					delete(rm.clientBySlot, c.slotID)
				}
				delete(rm.clients, fp)
				if rm.client == c {
					rm.client = nil
				}
			}
		}

		cli := rm.clients[normFP]
		if cli == nil {
			if len(rm.clients) >= maxClientsPerRoom {
				var oldestFP string
				var oldest *peerRecord
				for fp, c := range rm.clients {
					if oldest == nil || c.lastSeen.Before(oldest.lastSeen) {
						oldestFP = fp
						oldest = c
					}
				}
				if oldest != nil {
					s.deleteHostIndexLocked(oldest)
					delete(rm.clientBySlot, oldest.slotID)
					delete(rm.clients, oldestFP)
					if rm.client == oldest {
						rm.client = nil
					}
				}
			}
			slotID := s.allocRoomClientSlotLocked(rm)
			cli = &peerRecord{certFP: normFP, slotID: slotID}
			rm.clients[normFP] = cli
			rm.clientBySlot[slotID] = cli
		} else if cli.slotID == 0 {
			cli.slotID = s.allocRoomClientSlotLocked(rm)
			rm.clientBySlot[cli.slotID] = cli
		}

		oldSlotAddr := peerSlotAddrExact(cli, fam)
		changed := upsertPeerSlot(cli, remote, fam, now)
		if changed && oldSlotAddr != nil && oldSlotAddr.String() != remote.String() {
			delete(s.index, oldSlotAddr.String())
		}
		cli.mode = pkt.Mode
		if len(pkt.LocalAddrs) > 0 {
			cli.locals = capUniqueStrings(pkt.LocalAddrs, 24)
		} else if changed {
			cli.locals = nil
		}
		if pkt.Mode == ModeRelay && !s.cfg.DisableRelay {
			cli.relayActive = true
			rm.relayActive = true
		}
		rm.client = cli
		s.index[remote.String()] = peerIndexEntry{roomKey: rm.key, role: "client", certFP: normFP, slotID: cli.slotID}
		if changed {
			log.Printf("[server] room=%s client joined [%s] from %s (fp=%s slot=%d mode=%s)",
				pkt.Room, fam, remote, ShortFingerprint(normFP), cli.slotID, pkt.Mode)
		}
		cands := buildPeerCandidates(rm.host, now, 60*time.Second)
		s.sendSignedServerControlLocked(ControlPacket{
			Type:       MsgRegistered,
			Room:       pkt.Room,
			Observed:   remote.String(),
			PeerPublic: hostAddrStringForFamily(rm.host, fam),
			PeerFP:     hostFPString(rm.host),
			Candidates: cands,
		}, remote)

		if rm.host != nil && now.Sub(rm.host.lastSeen) < 60*time.Second {
			s.pushPeerPairForClientLocked(pkt.Room, rm, cli, now)
		}

	case MsgExtendBeacon:
		rm := s.resolveOrCreateClientExtendRoomLocked(pkt.Room, NormalizeFingerprint(pkt.PeerFP), now)
		if rm == nil {
			return
		}
		if rm.standby == nil {
			rm.standby = make(map[string]*peerRecord)
		}
		rec := rm.standby[normFP]
		if rec == nil {
			rec = &peerRecord{certFP: normFP}
			rm.standby[normFP] = rec
		}
		upsertPeerSlot(rec, remote, fam, now)
		if len(pkt.LocalAddrs) > 0 {
			rec.locals = capUniqueStrings(pkt.LocalAddrs, 24)
		}
		if rm.host != nil && now.Sub(rm.host.lastSeen) < 60*time.Second {
			if hostDst := peerPrimaryAddr(rm.host, fam); hostDst != nil {
				fwd := pkt
				fwd.Observed = remote.String()
				fwd.ExtendTransport = "relay"
				fwd.Sig = ""
				s.sendSignedServerControlLocked(fwd, hostDst)
			}
		}

	case MsgExtendInvite:
		rm := s.rooms[roomIndexKey{room: pkt.Room, hostFP: normFP}]
		if rm == nil || rm.host == nil || rm.host.certFP != normFP || now.Sub(rm.host.lastSeen) >= 60*time.Second {
			return
		}
		targetFP := NormalizeFingerprint(pkt.PeerFP)
		if len(targetFP) != 64 {
			return
		}
		var target *peerRecord
		if rm.standby != nil {
			target = rm.standby[targetFP]
		}
		if (target == nil || now.Sub(target.lastSeen) >= 60*time.Second) && rm.client != nil && rm.client.certFP == targetFP {
			target = rm.client
		}
		if target != nil && now.Sub(target.lastSeen) < 60*time.Second {
			if dst := peerPrimaryAddr(target, fam); dst != nil {
				fwd := pkt
				fwd.PeerPublic = hostAddrStringForFamily(rm.host, fam)
				fwd.Candidates = buildPeerCandidates(rm.host, now, 60*time.Second)
				fwd.LocalAddrs = append([]string(nil), rm.host.locals...)
				fwd.ExtendTransport = "relay"
				fwd.Sig = ""
				s.sendSignedServerControlLocked(fwd, dst)
			}
		}

	case MsgExtendAck:
		rm := s.resolveOrCreateClientExtendRoomLocked(pkt.Room, NormalizeFingerprint(pkt.PeerFP), now)
		if rm == nil {
			return
		}
		if rm.standby != nil {
			if rec := rm.standby[normFP]; rec != nil {
				upsertPeerSlot(rec, remote, fam, now)
			}
		}
		if rm.host != nil && now.Sub(rm.host.lastSeen) < 60*time.Second {
			if hostDst := peerPrimaryAddr(rm.host, fam); hostDst != nil {
				fwd := pkt
				fwd.Observed = remote.String()
				fwd.ExtendTransport = "relay"
				fwd.Sig = ""
				s.sendSignedServerControlLocked(fwd, hostDst)
			}
		}
	}
}

func (s *TunnelServer) ensureRoomLocked(roomName, hostFP string) (*serverRoom, bool) {
	key := roomIndexKey{room: roomName, hostFP: NormalizeFingerprint(hostFP)}
	if rm, exists := s.rooms[key]; exists && rm != nil {
		return rm, true
	}
	if len(s.rooms) >= s.maxRooms {
		return nil, false
	}
	rm := &serverRoom{key: key}
	s.rooms[key] = rm
	return rm, true
}

func (s *TunnelServer) resolveUniqueRoomByNameLocked(roomName string, now time.Time, disambiguateActive bool) *serverRoom {
	var matches []*serverRoom
	for key, rm := range s.rooms {
		if key.room == roomName && rm != nil {
			matches = append(matches, rm)
		}
	}
	if len(matches) == 0 {
		return nil
	}
	if len(matches) == 1 || !disambiguateActive {
		return matches[0]
	}
	var activeMatches []*serverRoom
	for _, rm := range matches {
		if rm.host != nil && now.Sub(rm.host.lastSeen) < 5*time.Minute {
			activeMatches = append(activeMatches, rm)
		}
	}
	if len(activeMatches) == 1 {
		return activeMatches[0]
	}
	return nil
}

func (s *TunnelServer) roomByNameLocked(roomName string) *serverRoom {
	return s.resolveUniqueRoomByNameLocked(roomName, time.Time{}, false)
}

func (s *TunnelServer) resolveRoomByHintLocked(roomName, hostFP string, now time.Time) *serverRoom {
	trimmed := strings.TrimSpace(hostFP)
	if trimmed == "" {
		return s.resolveUniqueRoomByNameLocked(roomName, now, true)
	}
	normHostFP := NormalizeFingerprint(trimmed)
	if len(normHostFP) != 64 {
		return nil
	}
	return s.rooms[roomIndexKey{room: roomName, hostFP: normHostFP}]
}

func (s *TunnelServer) resolveRoomForParticipantLocked(
	roomName, role, senderFP, targetFP string,
	remote *net.UDPAddr,
	now time.Time,
) *serverRoom {
	if role == "host" {
		if rm := s.rooms[roomIndexKey{room: roomName, hostFP: senderFP}]; rm != nil {
			return rm
		}
	}
	if role != "host" && len(targetFP) == 64 {
		if rm := s.rooms[roomIndexKey{room: roomName, hostFP: targetFP}]; rm != nil {
			return rm
		}
	}
	if remote != nil {
		if entry, ok := s.index[remote.String()]; ok && entry.roomKey.room == roomName {
			if rm := s.rooms[entry.roomKey]; rm != nil {
				return rm
			}
		}
	}
	if rm := s.rooms[roomIndexKey{room: roomName, hostFP: senderFP}]; rm != nil {
		return rm
	}
	if len(targetFP) == 64 {
		return nil
	}
	return s.resolveUniqueRoomByNameLocked(roomName, now, true)
}

func (s *TunnelServer) resolveOrCreateClientExtendRoomLocked(roomName, wantHostFP string, now time.Time) *serverRoom {
	if len(wantHostFP) == 64 {
		rm, ok := s.ensureRoomLocked(roomName, wantHostFP)
		if !ok {
			log.Printf("[server] room capacity (%d) reached, ignoring extend packet room=%s", s.maxRooms, roomName)
			return nil
		}
		return rm
	}
	return s.resolveUniqueRoomByNameLocked(roomName, now, true)
}

func (s *TunnelServer) purgePairRelaysForEntryLocked(entry *pairDirectoryEntry) {
	if entry == nil {
		return
	}
	v4Str, v6Str := "", ""
	if entry.hostV4 != nil {
		v4Str = entry.hostV4.String()
	}
	if entry.hostV6 != nil {
		v6Str = entry.hostV6.String()
	}
	for k, pr := range s.pairRelays {
		if pr == nil {
			delete(s.pairRelays, k)
			continue
		}
		if (entry.certFP != "" && pr.hostKey == entry.certFP) ||
			(pr.hostAddr != nil && ((v4Str != "" && pr.hostAddr.String() == v4Str) || (v6Str != "" && pr.hostAddr.String() == v6Str))) {
			delete(s.pairRelays, k)
		}
	}
}

func (s *TunnelServer) allocRoomClientSlotLocked(rm *serverRoom) uint32 {
	if rm.clientBySlot == nil {
		rm.clientBySlot = make(map[uint32]*peerRecord)
	}
	for {
		rm.nextSlotID++
		if rm.nextSlotID == 0 {
			rm.nextSlotID = 1
		}
		if _, used := rm.clientBySlot[rm.nextSlotID]; !used {
			return rm.nextSlotID
		}
	}
}

func (s *TunnelServer) handleRelayControlProbeLocked(
	pkt ControlPacket,
	raw []byte,
	fam string,
	remote *net.UDPAddr,
	normFP string,
	now time.Time,
) {
	s.mu.Lock()
	entry, ok := s.index[remote.String()]
	if !ok || entry.roomKey.room != pkt.Room {
		s.mu.Unlock()
		return
	}
	rm, exists := s.rooms[entry.roomKey]
	if !exists || rm.host == nil {
		s.mu.Unlock()
		return
	}
	var dst *net.UDPAddr
	var outPacket []byte
	switch entry.role {
	case "client":
		var cli *peerRecord
		if entry.certFP != "" && rm.clients != nil {
			cli = rm.clients[entry.certFP]
		}
		if cli == nil && rm.client != nil && rm.client.certFP == normFP {
			cli = rm.client
		}
		if cli == nil || cli.certFP != normFP {
			s.mu.Unlock()
			return
		}
		if err := s.replay.CheckAndRecord("rprobe:"+ipKeyFromAddr(remote), pkt.Timestamp, pkt.Nonce); err != nil {
			s.mu.Unlock()
			return
		}
		upsertPeerSlot(cli, remote, fam, now)
		dst = peerActiveSlotAddr(rm.host, fam, now, 90*time.Second)
		if dst != nil {
			if rm.host.relayMux && cli.slotID > 0 {
				outPacket = wrapRelayMuxPacket(nil, raw, cli.slotID)
			} else {
				outPacket = raw
			}
		}
	case "host":
		if rm.host.certFP != normFP {
			s.mu.Unlock()
			return
		}
		if err := s.replay.CheckAndRecord("rprobe:"+ipKeyFromAddr(remote), pkt.Timestamp, pkt.Nonce); err != nil {
			s.mu.Unlock()
			return
		}
		upsertPeerSlot(rm.host, remote, fam, now)
		preferCliFam := routeFamily(pkt.ProbeRoute)
		if pkt.ProbeRoute == "" {
			preferCliFam = fam
		}
		var cli *peerRecord
		if targetFP := NormalizeFingerprint(pkt.PeerFP); targetFP != "" && rm.clients != nil {
			cli = rm.clients[targetFP]
		}
		if cli == nil {
			cli = rm.client
		}
		if cli != nil {
			dst = peerActiveSlotAddr(cli, preferCliFam, now, 90*time.Second)
			outPacket = raw
		}
	}
	s.mu.Unlock()

	if dst != nil && len(outPacket) > 0 {
		s.writePacketTo(outPacket, dst)
	}
}

func (s *TunnelServer) pushPeerPairLocked(roomName string, rm *serverRoom, now time.Time) {
	s.pushPeerPairForClientLocked(roomName, rm, rm.client, now)
}

func (s *TunnelServer) pushPeerPairForClientLocked(roomName string, rm *serverRoom, cli *peerRecord, now time.Time) {
	if rm == nil || rm.host == nil || cli == nil {
		return
	}
	hostCands := buildPeerCandidates(rm.host, now, 60*time.Second)
	cliCands := buildPeerCandidates(cli, now, 60*time.Second)

	if cli.v4 != nil && now.Sub(cli.v4.lastSeen) < 45*time.Second {
		s.sendSignedServerControlLocked(ControlPacket{
			Type:       MsgPeerInfo,
			Room:       roomName,
			Role:       "host",
			PeerPublic: hostAddrStringForFamily(rm.host, "v4"),
			PeerFP:     rm.host.certFP,
			LocalAddrs: rm.host.locals,
			Candidates: hostCands,
			Mode:       cli.mode,
			WireCaps:   rm.host.wireCaps,
		}, cli.v4.addr)
	}
	if cli.v6 != nil && now.Sub(cli.v6.lastSeen) < 45*time.Second {
		s.sendSignedServerControlLocked(ControlPacket{
			Type:       MsgPeerInfo,
			Room:       roomName,
			Role:       "host",
			PeerPublic: hostAddrStringForFamily(rm.host, "v6"),
			PeerFP:     rm.host.certFP,
			LocalAddrs: rm.host.locals,
			Candidates: hostCands,
			Mode:       cli.mode,
			WireCaps:   rm.host.wireCaps,
		}, cli.v6.addr)
	}

	if rm.host.v4 != nil && now.Sub(rm.host.v4.lastSeen) < 60*time.Second {
		cliPub := peerPrimaryAddr(cli, "v4")
		cliPubStr := ""
		if cliPub != nil {
			cliPubStr = cliPub.String()
		}
		s.sendSignedServerControlLocked(ControlPacket{
			Type:       MsgPeerInfo,
			Room:       roomName,
			Role:       "client",
			PeerPublic: cliPubStr,
			PeerFP:     cli.certFP,
			LocalAddrs: cli.locals,
			Candidates: cliCands,
			Mode:       cli.mode,
		}, rm.host.v4.addr)
	}
	if rm.host.v6 != nil && now.Sub(rm.host.v6.lastSeen) < 60*time.Second {
		cliPub := peerPrimaryAddr(cli, "v6")
		cliPubStr := ""
		if cliPub != nil {
			cliPubStr = cliPub.String()
		}
		s.sendSignedServerControlLocked(ControlPacket{
			Type:       MsgPeerInfo,
			Room:       roomName,
			Role:       "client",
			PeerPublic: cliPubStr,
			PeerFP:     cli.certFP,
			LocalAddrs: cli.locals,
			Candidates: cliCands,
			Mode:       cli.mode,
		}, rm.host.v6.addr)
	}
}

func isLikelyQUICPacket(data []byte) bool {
	return len(data) >= 16 && (data[0]&0x40) != 0
}

// isRelayForwardablePacket allows end-to-end encrypted QUIC datagrams as well as
// authenticated 0x1E 'L' 'D' 'M' media datagrams (FEC video shards, feedback, input)
// so relay sessions enjoy the same anti-loss transport without server decryption.
func isRelayForwardablePacket(data []byte) bool {
	return isLikelyQUICPacket(data) || (len(data) >= mediaMinWireBytes && isMediaPacket(data))
}

func (s *TunnelServer) relayHostMuxPacket(raw []byte, fam string, remote *net.UDPAddr) {
	slotID, inner, ok := unwrapRelayMuxPacket(raw)
	if !ok {
		return
	}
	isCtrl := isControlPacket(inner)
	if !isCtrl && (s.cfg.DisableRelay || !isRelayForwardablePacket(inner)) {
		return
	}
	var ctrlPkt ControlPacket
	if isCtrl {
		var decErr error
		ctrlPkt, decErr = decodeControlPacket(inner)
		if decErr != nil || (ctrlPkt.Type != MsgPunchPong && ctrlPkt.Type != MsgPunchPing) || ctrlPkt.Mode != ModeRelay {
			return
		}
		if s.replay.ValidateFreshness(ctrlPkt.Timestamp, ctrlPkt.Nonce) != nil {
			return
		}
	}

	now := time.Now()
	key := remote.String()

	s.mu.Lock()
	entry, exists := s.index[key]
	if !exists || entry.role != "host" {
		s.mu.Unlock()
		return
	}
	rm, rmExists := s.rooms[entry.roomKey]
	if !rmExists || rm.host == nil || rm.clientBySlot == nil {
		s.mu.Unlock()
		return
	}
	if isCtrl {
		if ctrlPkt.Room != entry.roomKey.room || NormalizeFingerprint(ctrlPkt.CertFP) != rm.host.certFP {
			s.mu.Unlock()
			return
		}
		if err := s.replay.CheckAndRecord("rprobe:"+ipKeyFromAddr(remote), ctrlPkt.Timestamp, ctrlPkt.Nonce); err != nil {
			s.mu.Unlock()
			return
		}
	}
	cli := rm.clientBySlot[slotID]
	if cli == nil {
		s.mu.Unlock()
		return
	}
	if !isCtrl && !rm.allowRelayBytes(len(inner), now, s.maxRelayBpsPerRoom) {
		s.mu.Unlock()
		return
	}
	upsertPeerSlot(rm.host, remote, fam, now)
	preferCliFam := cli.lastRelayRecv
	if preferCliFam == "" {
		preferCliFam = fam
	}
	dst := peerActiveSlotAddr(cli, preferCliFam, now, 90*time.Second)
	if dst != nil && !isCtrl {
		cli.relayActive = true
		rm.relayActive = true
	}
	s.mu.Unlock()

	if dst != nil {
		s.writePacketTo(inner, dst)
	}
}

func (s *TunnelServer) relayPacket(data []byte, fam string, remote *net.UDPAddr) {
	if s.cfg.DisableRelay {
		return
	}
	if !isRelayForwardablePacket(data) {
		return
	}
	key := remote.String()
	now := time.Now()

	s.mu.Lock()
	if route, pOk := s.pairRelays[key]; pOk && route != nil && route.hostAddr != nil {
		if now.After(route.expiresAt) || route.packetsSent >= pairRelayMaxPackets || route.bytesSent+int64(len(data)) > pairRelayMaxBytes {
			delete(s.pairRelays, key)
			s.mu.Unlock()
			return
		}
		route.packetsSent++
		route.bytesSent += int64(len(data))
		routeHost := route.hostAddr
		s.mu.Unlock()
		s.writePacketTo(data, routeHost)
		return
	}
	entry, ok := s.index[key]
	if !ok {
		s.mu.Unlock()
		return
	}
	rm, exists := s.rooms[entry.roomKey]
	if !exists {
		s.mu.Unlock()
		return
	}

	var target *net.UDPAddr
	outPayload := data
	switch entry.role {
	case "client":
		var cli *peerRecord
		if entry.certFP != "" && rm.clients != nil {
			cli = rm.clients[entry.certFP]
		}
		if cli == nil && rm.client != nil && (entry.certFP == "" || rm.client.certFP == entry.certFP) {
			cli = rm.client
		}
		if cli != nil && rm.host != nil {
			if !rm.allowRelayBytes(len(data), now, s.maxRelayBpsPerRoom) {
				s.mu.Unlock()
				return
			}
			upsertPeerSlot(cli, remote, fam, now)
			cli.lastRelayRecv = fam
			cli.relayActive = true
			rm.relayActive = true
			target = peerActiveSlotAddr(rm.host, fam, now, 90*time.Second)
			if target != nil {
				rm.host.lastRelayRecv = addrFamily(target)
				if rm.host.relayMux && cli.slotID > 0 {
					outPayload = wrapRelayMuxPacket(nil, data, cli.slotID)
				}
			}
		}
	case "host":
		var pairTargets []*net.UDPAddr
		if rm.host != nil && !rm.host.relayMux && rm.client != nil && rm.relayActive {
			if !rm.allowRelayBytes(len(data), now, s.maxRelayBpsPerRoom) {
				s.mu.Unlock()
				return
			}
			upsertPeerSlot(rm.host, remote, fam, now)
			preferCliFam := rm.client.lastRelayRecv
			if preferCliFam == "" {
				preferCliFam = fam
			}
			target = peerActiveSlotAddr(rm.client, preferCliFam, now, 90*time.Second)
		}
		hostKey4 := ""
		hostKey6 := ""
		if rm.host != nil && rm.host.v4 != nil && rm.host.v4.addr != nil {
			hostKey4 = rm.host.v4.addr.String()
		}
		if rm.host != nil && rm.host.v6 != nil && rm.host.v6.addr != nil {
			hostKey6 = rm.host.v6.addr.String()
		}
		for cliKey, route := range s.pairRelays {
			if route == nil || now.After(route.expiresAt) || route.packetsSent >= pairRelayMaxPackets || route.bytesSent+int64(len(data)) > pairRelayMaxBytes {
				delete(s.pairRelays, cliKey)
				continue
			}
			if route.hostAddr != nil && (route.hostAddr.String() == key || route.hostAddr.String() == hostKey4 || route.hostAddr.String() == hostKey6) {
				route.packetsSent++
				route.bytesSent += int64(len(data))
				if cliAddr, rErr := net.ResolveUDPAddr("udp", cliKey); rErr == nil {
					pairTargets = append(pairTargets, normalizeUDPAddr(cliAddr))
				}
			}
		}
		s.mu.Unlock()
		if target != nil {
			s.writePacketTo(data, target)
		}
		for _, pt := range pairTargets {
			if pt != nil && (target == nil || pt.String() != target.String()) {
				s.writePacketTo(data, pt)
			}
		}
		return
	}
	s.mu.Unlock()

	if target != nil {
		s.writePacketTo(outPayload, target)
	}
}

func (s *TunnelServer) sendSignedServerControlLocked(pkt ControlPacket, dst *net.UDPAddr) {
	if s.cfg.DisableRelay {
		switch pkt.Type {
		case MsgRegistered, MsgPeerInfo, MsgHostStatusReply, MsgPairPeerInfo:
			pkt.RelayDisabled = true
		}
	}
	if s.cfg.Token != "" {
		SignControlPacket(&pkt, "ldq-server", s.cfg.Token)
	} else {
		if pkt.Timestamp == 0 {
			pkt.Timestamp = time.Now().UnixMilli()
		}
		if pkt.Nonce == "" {
			pkt.Nonce = NewNonceHex()
		}
	}
	raw, err := encodeControlPacket(pkt)
	if err != nil {
		return
	}
	s.writePacketTo(raw, dst)
}

func (s *TunnelServer) deleteHostIndexLocked(p *peerRecord) {
	if p == nil {
		return
	}
	if p.v4 != nil && p.v4.addr != nil {
		delete(s.index, p.v4.addr.String())
	}
	if p.v6 != nil && p.v6.addr != nil {
		delete(s.index, p.v6.addr.String())
	}
}

func (s *TunnelServer) pruneExpired(maxAge time.Duration) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, rm := range s.rooms {
		for fp, cli := range rm.clients {
			if cli == nil || now.Sub(cli.lastSeen) > maxAge {
				if cli != nil {
					s.deleteHostIndexLocked(cli)
					if rm.clientBySlot != nil {
						delete(rm.clientBySlot, cli.slotID)
					}
				}
				delete(rm.clients, fp)
				if rm.client == cli {
					rm.client = nil
				}
			}
		}
		if rm.client != nil && now.Sub(rm.client.lastSeen) > maxAge {
			s.deleteHostIndexLocked(rm.client)
			if rm.clientBySlot != nil {
				delete(rm.clientBySlot, rm.client.slotID)
			}
			rm.client = nil
		}
		anyRelayActive := false
		for _, cli := range rm.clients {
			if cli != nil && cli.relayActive {
				anyRelayActive = true
				break
			}
		}
		if !anyRelayActive && rm.client != nil && rm.client.relayActive {
			anyRelayActive = true
		}
		rm.relayActive = anyRelayActive

		if rm.host != nil && now.Sub(rm.host.lastSeen) > maxAge {
			s.deleteHostIndexLocked(rm.host)
			rm.host = nil
		}
		for fp, sb := range rm.standby {
			if sb == nil || now.Sub(sb.lastSeen) > maxAge {
				delete(rm.standby, fp)
			}
		}
		if rm.host == nil && rm.client == nil && len(rm.clients) == 0 && len(rm.standby) == 0 {
			delete(s.rooms, key)
		}
	}
	for k, pe := range s.pairEntries {
		if now.After(pe.expiresAt) {
			delete(s.pairEntries, k)
		}
	}
	for k, pr := range s.pairRelays {
		if now.After(pr.expiresAt) {
			delete(s.pairRelays, k)
		}
	}
}

func (s *TunnelServer) pruneExpiredWithLimiters(maxAge time.Duration) {
	s.pruneExpired(maxAge)
	s.replay.PruneExpired(time.Now().UnixMilli())
	s.limiter.PruneExpired()
	s.pairLimiter.PruneExpired()
	s.pairQueryRate.PruneExpired()
}

func copyUDPAddr(a *net.UDPAddr) *net.UDPAddr {
	if a == nil {
		return nil
	}
	ipCopy := make(net.IP, len(a.IP))
	copy(ipCopy, a.IP)
	return &net.UDPAddr{IP: ipCopy, Port: a.Port, Zone: a.Zone}
}

func hostAddrStringForFamily(h *peerRecord, preferFam string) string {
	if a := peerPrimaryAddr(h, preferFam); a != nil {
		return a.String()
	}
	return ""
}

func hostFPString(h *peerRecord) string {
	if h == nil {
		return ""
	}
	return h.certFP
}

func isHostMatchingAddr(addrs []*net.UDPAddr, target net.Addr) bool {
	if target == nil {
		return false
	}
	ts := target.String()
	if ua, ok := target.(*net.UDPAddr); ok {
		if norm := normalizeUDPAddr(ua); norm != nil {
			ts = norm.String()
		}
	}
	for _, a := range addrs {
		if a != nil && a.String() == ts {
			return true
		}
	}
	return false
}

func formatServerPortFallback(port int) string {
	return strconv.Itoa(port)
}
