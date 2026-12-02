package tunnel

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	ModeP2P   = "p2p"
	ModeRelay = "relay"
)

type ClientConfig struct {
	ServerAddr         string
	RelayServers       []RelayServerEntry
	Room               string
	Token              string
	ServerToken        string // Optional separate server HMAC token; defaults to Token when empty
	Mode                   string // "p2p" (default) or "relay"
	PreferredRoute         string // Optional route preference: "lan-v4" | "p2p-v6" | "p2p-v4" | "relay-v6" | "relay-v4" (or "kind|addr")
	PreferredAddr          string // Optional exact remote endpoint ("ip:port" or "[ipv6]:port") when multiple servers share a route kind
	AllowRelayFallback     bool
	DisableAutoRelaySwitch bool // Disable runtime P2P -> Relay auto-failover during an active P2P session
	BindIP                 string
	LanDiscoveryPort       int    // 0 = default 34881, -1 = disabled, >0 = custom UDP port
	ListenAddr             string // defaults to "127.0.0.1:0"
	StreamListenAddr      string // defaults to "127.0.0.1:0" (DirectStream local proxy)
	PunchTimeout          time.Duration
	DialTimeout           time.Duration // Optional per-candidate QUIC dial timeout override
	MaxTotalTimeout       time.Duration // Optional overall dial-phase deadline (never cancels established session)
	SkipUnreachableRelays bool          // Fail fast after Phase 1 when neither direct nor relay probes reply
	IdentityDir           string            // Directory storing persistent client_identity.json
	PeerFingerprint       string            // Optional pinned Windows host SHA-256 fingerprint (auto-discovered if empty)
	PortForwardRules      []PortForwardRule // Initial bidirectional TCP port forwarding rules
	ForwardHub            *PortForwardHub   // Optional shared hub managed across hot route switches
	DeferForwardHubAttach bool              // When true with ForwardHub, caller calls AttachSession manually
	FileHub               *FileHub          // Optional shared bidirectional file transfer hub
	DeferFileHubAttach    bool              // When true with FileHub, caller attaches conn manually
}

type RouteQualityMetric struct {
	Kind          string  `json:"kind"`
	Label         string  `json:"label"`
	NodeName      string  `json:"nodeName,omitempty"`
	Addr          string  `json:"addr"`
	Reachable     bool    `json:"reachable"`
	RelayDisabled bool    `json:"relayDisabled,omitempty"`
	RttMs         float64 `json:"rttMs"`
	JitterMs      float64 `json:"jitterMs"`
	LossPct       float64 `json:"lossPct"`
	Score         float64 `json:"score"`
}

type TunnelStatus struct {
	Connected        bool                 `json:"connected"`
	Mode             string               `json:"mode"`
	ModeLabel        string               `json:"modeLabel"`
	ActiveRoute      string               `json:"activeRoute"`
	ActiveAddr       string               `json:"activeAddr,omitempty"`
	ActiveFamily     string               `json:"activeFamily"`
	LocalPort        int                  `json:"localPort"`
	LocalStreamPort  int                  `json:"localStreamPort"`
	RemoteAddr       string               `json:"remoteAddr"`
	ObservedPublic   string               `json:"observedPublic"`
	PeerPublic       string               `json:"peerPublic"`
	LocalFingerprint string               `json:"localFingerprint"`
	PeerFingerprint  string               `json:"peerFingerprint"`
	ServerAddrs      []string             `json:"serverAddrs,omitempty"`
	RelayServers     []RelayServerEntry   `json:"relayServers,omitempty"`
	RttMs            float64              `json:"rttMs"`
	MinRttMs         float64              `json:"minRttMs"`
	JitterMs         float64              `json:"jitterMs"`
	LossPercent      float64              `json:"lossPercent"`
	HostLossPercent  float64              `json:"hostLossPercent"`
	HostCwndKB       int                  `json:"hostCwndKB"`
	HostCapKbps      uint32               `json:"hostCapKbps"`
	SuggestRelay     bool                 `json:"suggestRelay"`
	SuggestSwitch    bool                 `json:"suggestSwitch"`
	RecommendedRoute string               `json:"recommendedRoute,omitempty"`
	RecommendedAddr  string               `json:"recommendedAddr,omitempty"`
	SwitchReason     string               `json:"switchReason,omitempty"`
	CandidateStats     []RouteQualityMetric `json:"candidateStats,omitempty"`
	DebugNetemPreset   string               `json:"debugNetemPreset,omitempty"`
	RelayDisabled      bool                 `json:"relayDisabled,omitempty"`
	BytesSent          uint64               `json:"bytesSent"`
	BytesReceived      uint64               `json:"bytesReceived"`
	HostUpdating              bool                    `json:"hostUpdating,omitempty"`
	HostUpdatingReason        string                  `json:"hostUpdatingReason,omitempty"`
	PortForwardStatuses       []PortForwardRuleStatus `json:"portForwardStatuses,omitempty"`
	ReverseForwardUnsupported bool                    `json:"reverseForwardUnsupported,omitempty"`
	Error                     string                  `json:"error,omitempty"`
}

type probedRoute struct {
	cand      CandidateEndpoint
	addr      *net.UDPAddr
	sent      int
	rttsMs    []float64
	medianRtt float64
	jitterMs  float64
	lossPct   float64
	score     float64
	reachable bool
}

type routeMonitorState struct {
	cand          CandidateEndpoint
	addr          *net.UDPAddr
	rttMs         float64
	jitterMs      float64
	lossPct       float64
	score         float64
	reachable     bool
	relayDisabled bool
	missedBursts  int
	betterStreak  int
	lastSeenAt    time.Time
}

type pendingProbe struct {
	routeKey string
	sentAt   time.Time
}

type ClientSession struct {
	cfg            ClientConfig
	identity       *DeviceIdentity
	ds             *dualStackTransport
	lanDS          *dualStackTransport
	wifiHint       AndroidWifiHint
	activeMux      *mediaMuxPacketConn
	qConn          *quic.Conn
	tcpLn          net.Listener
	streamTcpLn    net.Listener
	fwdHub         *PortForwardHub
	ownsFwdHub     bool
	fileHub        *FileHub
	ownsFileHub    bool
	activeMode     string
	activeRoute    string
	activeAddr     string
	activeRouteKey string
	activeFamily   string
	modeLabel      string
	observedPublic string
	peerPublic     string
	hostFP         string
	serverAddrs    []string
	relayEntries   []RelayServerEntry
	srvAddrs4      []*net.UDPAddr
	srvAddrs6      []*net.UDPAddr
	srvSecrets     map[string]string
	preDialLossPct float64
	startedAt      time.Time
	cancel         context.CancelFunc

	mu                 sync.Mutex
	lastError          string
	hostUpdating       bool
	hostUpdatingReason string
	prevSent           uint64
	prevLost       uint64
	mediaCli       *p2pMediaClient
	hostLossPct    float64
	hostCwndKB     int
	hostCapKbps    uint32
	hostRttMs      float64
	mediaMinRttMs  float64
	hostMetricsAt  time.Time
	badP2PStreak   int
	badP2PSince    time.Time
	suggestRelay   bool
	suggestSwitch  bool
	recRoute       string
	recAddr        string
	switchReason   string
	degradedStreak   int
	probeRoutes       map[string]*routeMonitorState
	relayOrder        map[string]int
	relayNames        map[string]string
	relayDisabledSrvs map[string]bool
	relayEnabledSrvs  map[string]bool
	pendingProbes     map[int]pendingProbe
	probeSeqGen       int
	debugNetemPreset  string
	replay            *ReplayGuard
	closeOnce         sync.Once
}

func normUDPAddrKey(ua *net.UDPAddr) string {
	if ua == nil {
		return ""
	}
	if norm := normalizeUDPAddr(ua); norm != nil {
		return norm.String()
	}
	return ua.String()
}

func normAddrStringKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if ua, err := net.ResolveUDPAddr("udp", trimmed); err == nil {
		if k := normUDPAddrKey(ua); k != "" {
			return k
		}
	}
	return normalizeAddrOrRaw(trimmed)
}

func recordRelayCapability(disabledMap, enabledMap map[string]bool, remote *net.UDPAddr, relayDisabled bool) {
	k := normUDPAddrKey(remote)
	if k == "" {
		return
	}
	if relayDisabled {
		if disabledMap != nil {
			disabledMap[k] = true
		}
		if enabledMap != nil {
			delete(enabledMap, k)
		}
		return
	}
	if enabledMap != nil {
		enabledMap[k] = true
	}
	if disabledMap != nil {
		delete(disabledMap, k)
	}
}

func isAddrInBoolMap(raw string, m map[string]bool) bool {
	if len(m) == 0 || strings.TrimSpace(raw) == "" {
		return false
	}
	if m[normAddrStringKey(raw)] {
		return true
	}
	for k, v := range m {
		if v && sameUDPAddrString(k, raw) {
			return true
		}
	}
	return false
}

func allRespondingRelaysDisabled(disabledMap, enabledMap map[string]bool) bool {
	return len(disabledMap) > 0 && len(enabledMap) == 0
}

func copyBoolMap(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func summarizeRTTs(sent int, rtts []float64, kind string) (reachable bool, medianMs, jitterMs, lossPct, score float64) {
	if sent <= 0 || len(rtts) == 0 {
		return false, 0, 0, 100, math.MaxFloat64
	}
	cp := append([]float64(nil), rtts...)
	sort.Float64s(cp)
	medianMs = cp[len(cp)/2]
	if len(cp) >= 2 {
		p90 := cp[(len(cp)*9)/10]
		p10 := cp[len(cp)/10]
		jitterMs = p90 - p10
		if jitterMs < 0 {
			jitterMs = 0
		}
	}
	if len(cp) >= sent {
		lossPct = 0
	} else {
		ratio := float64(len(cp)) / float64(sent)
		lossPct = (1.0 - math.Sqrt(ratio)) * 100.0
	}
	// If more than 2/3 probes vanished on a direct/relay candidate during burst, treat as severely impaired.
	reachable = true
	score = computeRouteScore(medianMs, jitterMs, lossPct, kind)
	return reachable, medianMs, jitterMs, lossPct, score
}

func mergeCandidateAddr(cands *[]CandidateEndpoint, seen map[string]bool, kind, addr string) {
	if addr == "" || kind == "" {
		return
	}
	ua, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return
	}
	ua = normalizeUDPAddr(ua)
	if ua == nil {
		return
	}
	key := kind + "|" + ua.String()
	if seen[key] {
		return
	}
	seen[key] = true
	*cands = append(*cands, CandidateEndpoint{Kind: kind, Addr: ua.String()})
}

func StartClient(parentCtx context.Context, cfg ClientConfig) (*ClientSession, error) {
	if cfg.Room == "" {
		cfg.Room = "win-pc"
	}
	if cfg.Mode != ModeRelay {
		cfg.Mode = ModeP2P
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:0"
	}
	if cfg.StreamListenAddr == "" {
		cfg.StreamListenAddr = "127.0.0.1:0"
	}
	if cfg.PunchTimeout <= 0 {
		cfg.PunchTimeout = 2800 * time.Millisecond
	}

	idDir := strings.TrimSpace(cfg.IdentityDir)
	if idDir == "" {
		idDir = DefaultStateDir()
	}
	identity, err := LoadOrCreateIdentity(filepath.Join(idDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		return nil, fmt.Errorf("初始化本机设备证书失败: %w", err)
	}

	effRelays := ResolveEffectiveRelayEntries(cfg.RelayServers, cfg.ServerAddr, cfg.ServerToken, cfg.Token, 34880)
	if len(effRelays) > 0 {
		cfg.ServerAddr = RelayServerAddrsString(effRelays, 34880)
	}

	lanPort := cfg.LanDiscoveryPort
	lanDiscEnabled := cfg.Mode == ModeP2P && strings.TrimSpace(cfg.Token) != "" && cfg.LanDiscoveryPort >= 0
	if lanDiscEnabled && lanPort == 0 {
		if strings.TrimSpace(cfg.BindIP) == "127.0.0.1" {
			lanDiscEnabled = false
		} else {
			lanPort = LanPairDiscoveryPort
		}
	}

	ctx, cancel := context.WithCancel(parentCtx)
	dialPhaseCtx := ctx
	var dialPhaseCancel context.CancelFunc
	if cfg.MaxTotalTimeout > 0 {
		dialPhaseCtx, dialPhaseCancel = context.WithTimeout(ctx, cfg.MaxTotalTimeout)
	}
	defer func() {
		if dialPhaseCancel != nil {
			dialPhaseCancel()
		}
	}()

	var srv4, srv6 []*net.UDPAddr
	initialRelayOrder := make(map[string]int)
	srvSecrets := make(map[string]string)
	initialRelayNames := make(map[string]string)
	if len(effRelays) == 0 {
		if !lanDiscEnabled {
			cancel()
			return nil, fmt.Errorf("未配置中转服务器地址")
		}
		log.Printf("[client] 未配置中转服务器地址，优先尝试局域网无中转直连发现 (room=%s)", cfg.Room)
	} else {
		resolvedRelays, rErr := resolveRelayServerEndpointsWithMeta(dialPhaseCtx, effRelays, 34880)
		srv4 = resolvedRelays.v4
		srv6 = resolvedRelays.v6
		initialRelayOrder = resolvedRelays.addrOrder
		srvSecrets = resolvedRelays.secretsByAddr
		initialRelayNames = resolvedRelays.namesByAddr
		if srvSecrets == nil {
			srvSecrets = make(map[string]string)
		}
		if initialRelayNames == nil {
			initialRelayNames = make(map[string]string)
		}
		if rErr != nil {
			if !lanDiscEnabled {
				cancel()
				return nil, fmt.Errorf("解析中转服务器地址失败: %w", rErr)
			}
			log.Printf("[client] ⚠️ 暂无法解析中转服务器 %q (%v)，先尝试局域网无中转直连 (room=%s)", cfg.ServerAddr, rErr, cfg.Room)
		}
	}
	if initialRelayOrder == nil {
		initialRelayOrder = make(map[string]int)
	}

	ds, err := newDualStackTransport(cfg.BindIP, true, true)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("创建本地 UDP Socket 失败: %w", err)
	}
	lanDS, wifiHint := newAndroidWifiCompanionTransport(cfg.BindIP, true, true)

	cleanupOnErr := func() {
		cancel()
		ds.close()
		if lanDS != nil {
			lanDS.close()
		}
	}

	replay := NewReplayGuard()
	expectedHostFP := NormalizeFingerprint(cfg.PeerFingerprint)

	var (
		sigMu             sync.Mutex
		srvSet            = make(map[string]bool)
		relayDisabledSrvs = make(map[string]bool)
		relayEnabledSrvs  = make(map[string]bool)
		observedByFam     = make(map[string]string)
		peerPubByFam   = make(map[string]string)
		signaledHostFP string
		lanDiscovered  bool
		lanSeqGen      = 9000
		rawCandidates  []CandidateEndpoint
		seenCands      = make(map[string]bool)
		directPunched  = make(map[string]*net.UDPAddr)
		probeInFlight  = make(map[int]pendingProbe)
		probeResults   = make(map[string][]float64)
		peerInfoCh     = make(chan struct{}, 4)
		punchReadyCh   = make(chan struct{}, 8)
		localAddrs     = collectCombinedLocalDualStackAddrs(ds, lanDS)
	)
	lanSendDS := ds
	if lanDS != nil && lanDS.tr4 != nil {
		lanSendDS = lanDS
	}
	var lanTargets []*net.UDPAddr
	if lanDiscEnabled && lanSendDS.tr4 != nil {
		lanTargets = collectBroadcastTargets(lanPort, cfg.BindIP)
	}

	for _, a := range srv4 {
		srvSet[a.String()] = true
	}
	for _, a := range srv6 {
		srvSet[a.String()] = true
	}

	isKnownServerLocked := func(ua *net.UDPAddr) bool {
		if ua == nil {
			return false
		}
		key := ua.String()
		if norm := normalizeUDPAddr(ua); norm != nil {
			key = norm.String()
		}
		return srvSet[key]
	}

	secretForServer := func(ua *net.UDPAddr) (string, bool) {
		if ua == nil {
			return "", false
		}
		key := ua.String()
		if norm := normalizeUDPAddr(ua); norm != nil {
			key = norm.String()
		}
		sigMu.Lock()
		known := isKnownServerLocked(ua)
		sec := srvSecrets[key]
		sigMu.Unlock()
		return sec, known
	}

	var activeSess *ClientSession
	var sessMu sync.RWMutex

	handleClientPacket := func(raw []byte, udpRemote *net.UDPAddr, fam string) {
		if !isControlPacket(raw) {
			return
		}
		pkt, decErr := decodeControlPacket(raw)
		if decErr != nil || pkt.Room != cfg.Room {
			return
		}

		switch pkt.Type {
		case MsgRegistered, MsgPeerInfo:
			srcSecret, knownSrv := secretForServer(udpRemote)
			if !knownSrv {
				return
			}
			if srcSecret != "" && !VerifyControlHMAC(&pkt, "ldq-server", srcSecret) {
				return
			}
			if replay.CheckAndRecord("srv:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}

			sigMu.Lock()
			recordRelayCapability(relayDisabledSrvs, relayEnabledSrvs, udpRemote, pkt.RelayDisabled)
			if pkt.Observed != "" {
				observedByFam[fam] = pkt.Observed
			}
			if pkt.PeerFP != "" {
				signaledHostFP = NormalizeFingerprint(pkt.PeerFP)
			}
			if pkt.PeerPublic != "" {
				peerPubByFam[fam] = pkt.PeerPublic
				guessKind := RouteP2PV4
				if u, uErr := net.ResolveUDPAddr("udp", pkt.PeerPublic); uErr == nil {
					guessKind = classifyDirectCandidateKind(RouteP2PV4, normalizeUDPAddr(u))
				}
				mergeCandidateAddr(&rawCandidates, seenCands, guessKind, pkt.PeerPublic)
			}
			for _, c := range pkt.Candidates {
				kind := c.Kind
				if !isRelayRoute(kind) {
					if u, uErr := net.ResolveUDPAddr("udp", c.Addr); uErr == nil {
						kind = classifyDirectCandidateKind(c.Kind, normalizeUDPAddr(u))
					}
				}
				mergeCandidateAddr(&rawCandidates, seenCands, kind, c.Addr)
			}
			havePeer := peerPubByFam["v4"] != "" || peerPubByFam["v6"] != "" || len(rawCandidates) > 0
			haveObs := len(observedByFam) > 0
			allKnownRelaysDisabledNow := (cfg.Mode == ModeRelay || isRelayRoute(cfg.PreferredRoute)) &&
				len(srvSet) > 0 && len(relayEnabledSrvs) == 0 && len(relayDisabledSrvs) >= len(srvSet)
			if (haveObs && havePeer) || allKnownRelaysDisabledNow {
				select {
				case peerInfoCh <- struct{}{}:
				default:
				}
			}
			sigMu.Unlock()

			// Notify active RouteMonitor & capability state if peer/server replied mid-session
			sessMu.RLock()
			s := activeSess
			sessMu.RUnlock()
			if s != nil {
				s.recordServerRelayCapability(udpRemote, pkt.RelayDisabled)
				s.ingestPeerCandidates(pkt.Candidates, pkt.PeerPublic)
			}

		case MsgLanHostOffer:
			if !lanDiscEnabled {
				return
			}
			if replay.CheckAndRecord("lanoffer:"+ipKeyFromAddr(udpRemote), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if !VerifyControlHMAC(&pkt, "ldq-lan-offer", cfg.Token) {
				return
			}
			offerFP := NormalizeFingerprint(pkt.CertFP)
			if offerFP == "" || (expectedHostFP != "" && offerFP != expectedHostFP) {
				return
			}
			var lanCands []CandidateEndpoint
			for _, rawAddr := range pkt.LocalAddrs {
				if u, uErr := net.ResolveUDPAddr("udp", rawAddr); uErr == nil {
					if nu := normalizeUDPAddr(u); nu != nil {
						lanCands = append(lanCands, CandidateEndpoint{
							Kind: classifyDirectCandidateKind("", nu),
							Addr: nu.String(),
						})
					}
				}
			}
			if len(lanCands) == 0 {
				return
			}
			sigMu.Lock()
			if signaledHostFP == "" {
				signaledHostFP = offerFP
			}
			for _, c := range lanCands {
				mergeCandidateAddr(&rawCandidates, seenCands, c.Kind, c.Addr)
			}
			lanDiscovered = true
			select {
			case peerInfoCh <- struct{}{}:
			default:
			}
			sigMu.Unlock()

			sessMu.RLock()
			s := activeSess
			sessMu.RUnlock()
			if s != nil {
				s.ingestPeerCandidates(lanCands, "")
			}

		case MsgPunchPing, MsgPunchPong:
			if replay.CheckAndRecord("punch:"+ipKeyFromAddr(udpRemote), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if !VerifyControlHMAC(&pkt, "ldq-punch", cfg.Token) {
				return
			}
			if expectedHostFP != "" && NormalizeFingerprint(pkt.CertFP) != expectedHostFP {
				return
			}
			now := time.Now()

			sessMu.RLock()
			s := activeSess
			sessMu.RUnlock()
			if s != nil && pkt.Type == MsgPunchPong {
				s.handleMonitorPong(pkt, now)
				return
			}

			sigMu.Lock()
			isRelayProbe := pkt.Mode == ModeRelay && isKnownServerLocked(udpRemote)
			if !isRelayProbe {
				directPunched[udpRemote.String()] = copyUDPAddr(udpRemote)
				select {
				case punchReadyCh <- struct{}{}:
				default:
				}
			}
			if pkt.Type == MsgPunchPong {
				if pend, ok := probeInFlight[pkt.Seq]; ok {
					rtt := float64(now.Sub(pend.sentAt).Microseconds()) / 1000.0
					if pkt.SentNs > 0 {
						nsRtt := float64(now.UnixNano()-pkt.SentNs) / 1e6
						if nsRtt > 0 && nsRtt < 10000 {
							rtt = nsRtt
						}
					}
					probeResults[pend.routeKey] = append(probeResults[pend.routeKey], rtt)
					delete(probeInFlight, pkt.Seq)
				}
			}
			sigMu.Unlock()
		}
	}
	ds.startControlLoops(ctx, handleClientPacket)
	if lanDS != nil {
		lanDS.startControlLoops(ctx, handleClientPacket)
	}

	sendJoinTo := func(mode string, targets []*net.UDPAddr) {
		for _, sa := range targets {
			if sa == nil {
				continue
			}
			pkt := ControlPacket{
				Type:       MsgJoin,
				Room:       cfg.Room,
				Role:       "client",
				Mode:       mode,
				CertFP:     identity.Fingerprint,
				PeerFP:     NormalizeFingerprint(cfg.PeerFingerprint),
				LocalAddrs: localAddrs,
			}
			sec, _ := secretForServer(sa)
			signServerControlPacket(&pkt, sec)
			_ = ds.writeControl(pkt, sa)
		}
	}

	sentJoin := make(map[string]bool)
	sendJoinAll := func(mode string, onlyUnsent bool) int {
		sigMu.Lock()
		allSrv := make([]*net.UDPAddr, 0, len(srv4)+len(srv6))
		if ds.tr4 != nil {
			for _, a := range srv4 {
				if a != nil && (!onlyUnsent || !sentJoin[a.String()]) {
					sentJoin[a.String()] = true
					allSrv = append(allSrv, a)
				}
			}
		}
		if ds.tr6 != nil {
			for _, a := range srv6 {
				if a != nil && (!onlyUnsent || !sentJoin[a.String()]) {
					sentJoin[a.String()] = true
					allSrv = append(allSrv, a)
				}
			}
		}
		sigMu.Unlock()
		if len(allSrv) > 0 {
			sendJoinTo(mode, allSrv)
		}
		return len(allSrv)
	}

	sendLanDiscover := func() {
		if !lanDiscEnabled || lanSendDS.tr4 == nil || len(lanTargets) == 0 {
			return
		}
		sigMu.Lock()
		alreadyDiscovered := lanDiscovered
		lanSeqGen++
		seq := lanSeqGen
		sigMu.Unlock()
		if alreadyDiscovered {
			return
		}
		pkt := ControlPacket{
			Type:   MsgLanHostDiscover,
			Room:   cfg.Room,
			Role:   "client",
			CertFP: identity.Fingerprint,
			PeerFP: expectedHostFP,
			Seq:    seq,
			SentNs: time.Now().UnixNano(),
		}
		SignControlPacket(&pkt, "ldq-lan-discover", cfg.Token)
		for _, target := range lanTargets {
			_ = lanSendDS.writeControl(pkt, target)
		}
	}

	joinDeadline := time.Now().Add(4 * time.Second)
	if len(srv4)+len(srv6) == 0 && lanDiscEnabled {
		joinDeadline = time.Now().Add(1800 * time.Millisecond)
	} else if cfg.SkipUnreachableRelays {
		fastJoin := cfg.PunchTimeout
		if cfg.DialTimeout > fastJoin {
			fastJoin = cfg.DialTimeout
		}
		if fastJoin < 650*time.Millisecond {
			fastJoin = 650 * time.Millisecond
		} else if fastJoin > 1100*time.Millisecond {
			fastJoin = 1100 * time.Millisecond
		}
		joinDeadline = time.Now().Add(fastJoin)
	}
	for time.Now().Before(joinDeadline) {
		sendJoinAll(cfg.Mode, false)
		sendLanDiscover()
		select {
		case <-peerInfoCh:
			sigMu.Lock()
			gotLanOnly := lanDiscovered && len(observedByFam) == 0
			hasRelayTargets := len(srv4)+len(srv6) > 0
			sigMu.Unlock()
			if gotLanOnly {
				if hasRelayTargets {
					waitSrv := time.NewTimer(180 * time.Millisecond)
				waitSrvLoop:
					for {
						sigMu.Lock()
						doneSrv := len(observedByFam) > 0
						sigMu.Unlock()
						if doneSrv {
							break waitSrvLoop
						}
						select {
						case <-peerInfoCh:
						case <-waitSrv.C:
							break waitSrvLoop
						case <-dialPhaseCtx.Done():
							waitSrv.Stop()
							cleanupOnErr()
							return nil, dialPhaseCtx.Err()
						}
					}
					waitSrv.Stop()
				}
				goto havePeer
			}
			// If configured endpoints (e.g. domain dual-stack) span both address families, give the
			// sibling family a short window so initial hole-punch & relay can utilize both families.
			if sendJoinAll(cfg.Mode, true) > 0 || (len(srv4) > 0 && len(srv6) > 0 && ds.tr4 != nil && ds.tr6 != nil) {
				select {
				case <-time.After(180 * time.Millisecond):
				case <-dialPhaseCtx.Done():
					cleanupOnErr()
					return nil, dialPhaseCtx.Err()
				}
			}
			if cfg.Mode == ModeRelay || isRelayRoute(cfg.PreferredRoute) {
				sigMu.Lock()
				needWaitOtherRelays := len(relayDisabledSrvs) > 0 && len(relayEnabledSrvs) == 0 && len(relayDisabledSrvs) < len(srvSet)
				sigMu.Unlock()
				if needWaitOtherRelays {
					waitRel := time.NewTimer(320 * time.Millisecond)
				waitRelLoop:
					for {
						sigMu.Lock()
						doneRel := len(relayEnabledSrvs) > 0 || len(relayDisabledSrvs) >= len(srvSet)
						sigMu.Unlock()
						if doneRel {
							break waitRelLoop
						}
						select {
						case <-peerInfoCh:
						case <-waitRel.C:
							break waitRelLoop
						case <-dialPhaseCtx.Done():
							waitRel.Stop()
							cleanupOnErr()
							return nil, dialPhaseCtx.Err()
						}
					}
					waitRel.Stop()
				}
			}
			goto havePeer
		case <-dialPhaseCtx.Done():
			cleanupOnErr()
			return nil, dialPhaseCtx.Err()
		case <-time.After(220 * time.Millisecond):
		}
	}

havePeer:
	sigMu.Lock()
	curObserved := observedByFam["v6"]
	if observedByFam["v4"] != "" && curObserved != "" {
		curObserved = observedByFam["v4"] + ", " + observedByFam["v6"]
	} else if curObserved == "" {
		curObserved = observedByFam["v4"]
	}
	curPeerPub := peerPubByFam["v6"]
	if curPeerPub == "" {
		curPeerPub = peerPubByFam["v4"]
	} else if peerPubByFam["v4"] != "" {
		curPeerPub = peerPubByFam["v4"]
	}
	curSignaledHostFP := signaledHostFP
	curLanDiscovered := lanDiscovered
	candsSnapshot := dedupeCandidates(append([]CandidateEndpoint(nil), rawCandidates...))
	sigSrv4 := append([]*net.UDPAddr(nil), srv4...)
	sigSrv6 := append([]*net.UDPAddr(nil), srv6...)
	allSrvNames := splitServerSpecs(cfg.ServerAddr)
	relayEntriesSnap := append([]RelayServerEntry(nil), effRelays...)
	srvSecretsSnap := make(map[string]string, len(srvSecrets))
	for k, v := range srvSecrets {
		srvSecretsSnap[k] = v
	}
	relayOrderSnap := make(map[string]int, len(initialRelayOrder))
	for k, v := range initialRelayOrder {
		relayOrderSnap[k] = v
	}
	relayNamesSnap := make(map[string]string, len(initialRelayNames))
	for k, v := range initialRelayNames {
		relayNamesSnap[k] = v
	}
	relayDisabledSnap := copyBoolMap(relayDisabledSrvs)
	relayEnabledSnap := copyBoolMap(relayEnabledSrvs)
	sigMu.Unlock()

	if curObserved == "" && !curLanDiscovered {
		cleanupOnErr()
		if len(sigSrv4)+len(sigSrv6) == 0 {
			return nil, fmt.Errorf("未在局域网发现主机 (房间 [%s])，请确认电脑与手机处于同一局域网并已完成配对", cfg.Room)
		}
		return nil, fmt.Errorf("未收到中转服务器 %s 的 UDP 回包或局域网发现回包（请确认服务器/网络状态及房间密钥一致）", cfg.ServerAddr)
	}

	prefRouteCheck := strings.TrimSpace(cfg.PreferredRoute)
	prefAddrCheck := strings.TrimSpace(cfg.PreferredAddr)
	if idx := strings.Index(prefRouteCheck, "|"); idx > 0 {
		if prefAddrCheck == "" {
			prefAddrCheck = strings.TrimSpace(prefRouteCheck[idx+1:])
		}
		prefRouteCheck = strings.TrimSpace(prefRouteCheck[:idx])
	}
	isExplicitRelayReq := cfg.Mode == ModeRelay || isRelayRoute(prefRouteCheck)
	allowRelayDial := isExplicitRelayReq || (cfg.AllowRelayFallback && !cfg.DisableAutoRelaySwitch)
	if isExplicitRelayReq {
		if prefAddrCheck != "" {
			if isAddrInBoolMap(prefAddrCheck, relayDisabledSnap) {
				cleanupOnErr()
				return nil, errors.New(ErrRelayDisabledByServer)
			}
		} else if allRespondingRelaysDisabled(relayDisabledSnap, relayEnabledSnap) {
			cleanupOnErr()
			return nil, errors.New(ErrRelayDisabledByServer)
		}
	}

	if curObserved == "" && curLanDiscovered {
		curObserved = "lan-direct"
	}
	if len(candsSnapshot) == 0 && curPeerPub == "" {
		cleanupOnErr()
		return nil, fmt.Errorf("未找到在线的 Windows 主机 (房间 [%s])，请确认电脑端已启动 ldq-remote-service", cfg.Room)
	}

	// Enforce strict host fingerprint pinning if either profile already pinned one OR both expected & signaled conflict.
	pinFP := expectedHostFP
	if pinFP != "" && curSignaledHostFP != "" && pinFP != curSignaledHostFP {
		cleanupOnErr()
		return nil, fmt.Errorf("房间主机证书指纹不匹配 (本地锁定 %s, 服务端返回 %s)",
			ShortFingerprint(pinFP), ShortFingerprint(curSignaledHostFP))
	}

	var verifiedHostFP string
	tlsCfg := clientMutualTLSConfig(identity, pinFP, func(fp string) {
		verifiedHostFP = fp
	})

	// Assemble unified runnable candidate list (direct + relay) filtered by local stack capability.
	var candidates []probedRoute
	candSeen := make(map[string]bool)
	addCand := func(kind string, addr *net.UDPAddr) {
		if addr == nil {
			return
		}
		if tr, _, _ := selectTransportForTarget(ds, lanDS, addr, kind, wifiHint).forAddr(addr); tr == nil {
			return
		}
		key := kind + "|" + addr.String()
		if candSeen[key] {
			return
		}
		candSeen[key] = true
		candidates = append(candidates, probedRoute{
			cand: CandidateEndpoint{Kind: kind, Addr: addr.String()},
			addr: copyUDPAddr(addr),
		})
	}

	if cfg.Mode == ModeP2P {
		for _, c := range candsSnapshot {
			if isRelayRoute(c.Kind) {
				continue
			}
			if ua, uErr := net.ResolveUDPAddr("udp", c.Addr); uErr == nil {
				ua = normalizeUDPAddr(ua)
				if ua != nil {
					kind := c.Kind
					if kind == "" {
						if addrFamily(ua) == "v6" {
							kind = RouteP2PV6
						} else {
							kind = RouteP2PV4
						}
					}
					addCand(kind, ua)
				}
			}
		}
	}
	var disabledRelays []CandidateEndpoint
	disabledSeen := make(map[string]bool)
	recordDisabledRelay := func(kind string, addr *net.UDPAddr) {
		if addr == nil {
			return
		}
		if tr, _, _ := selectTransportForTarget(ds, lanDS, addr, kind, wifiHint).forAddr(addr); tr == nil {
			return
		}
		key := kind + "|" + addr.String()
		if disabledSeen[key] {
			return
		}
		disabledSeen[key] = true
		disabledRelays = append(disabledRelays, CandidateEndpoint{Kind: kind, Addr: addr.String()})
	}
	// Collect relay candidates whenever signaling servers exist so route telemetry and manual switch
	// remain aware of relay health/capability; dialOrder decides whether relay dialing is permitted.
	for _, a := range sigSrv6 {
		if a != nil && isAddrInBoolMap(a.String(), relayDisabledSnap) {
			recordDisabledRelay(RouteRelayV6, a)
			continue
		}
		addCand(RouteRelayV6, a)
	}
	for _, a := range sigSrv4 {
		if a != nil && isAddrInBoolMap(a.String(), relayDisabledSnap) {
			recordDisabledRelay(RouteRelayV4, a)
			continue
		}
		addCand(RouteRelayV4, a)
	}

	// Send multi-candidate hole-punch & RTT quality probes concurrently.
	seqCounter := 100
	sendProbeFor := func(pr *probedRoute) {
		if pr == nil || pr.addr == nil {
			return
		}
		mode := ModeP2P
		if isRelayRoute(pr.cand.Kind) {
			mode = ModeRelay
		}
		seqCounter++
		seq := seqCounter
		now := time.Now()
		routeKey := pr.cand.Kind + "|" + pr.addr.String()
		ping := ControlPacket{
			Type:       MsgPunchPing,
			Room:       cfg.Room,
			Role:       "client",
			Mode:       mode,
			ProbeRoute: pr.cand.Kind,
			CertFP:     identity.Fingerprint,
			Seq:        seq,
			SentNs:     now.UnixNano(),
		}
		SignControlPacket(&ping, "ldq-punch", cfg.Token)
		sigMu.Lock()
		probeInFlight[seq] = pendingProbe{routeKey: routeKey, sentAt: now}
		sigMu.Unlock()
		if err := selectTransportForTarget(ds, lanDS, pr.addr, pr.cand.Kind, wifiHint).writeControl(ping, pr.addr); err == nil {
			pr.sent++
		}
	}

	const probeRounds = 6
	hasDirectCand := false
	for i := range candidates {
		if !isRelayRoute(candidates[i].cand.Kind) {
			hasDirectCand = true
			break
		}
	}

	if len(candidates) > 0 {
		// Ensure all configured relay servers (including slower cross-region nodes) received MsgJoin before bursting probes.
		if len(sigSrv4)+len(sigSrv6) > 1 {
			sendJoinAll(cfg.Mode, false)
		}
		// Phase 1: Punch until at least one direct candidate confirms OR PunchTimeout expires (or all rounds finish if relay-only).
		firstPunchWait := cfg.PunchTimeout
		if !hasDirectCand {
			firstPunchWait = 250 * time.Millisecond
		}
		punchEnd := time.Now().Add(firstPunchWait)
		round := 0
		gotFirstDirect := !hasDirectCand

		for time.Now().Before(punchEnd) {
			for i := range candidates {
				sendProbeFor(&candidates[i])
			}
			round++
			waitMs := 45 * time.Millisecond
			if gotFirstDirect {
				if round >= probeRounds {
					break
				}
				waitMs = 30 * time.Millisecond
			} else {
				waitMs = 150 * time.Millisecond
			}
			select {
			case <-punchReadyCh:
				gotFirstDirect = true
				if round >= probeRounds {
					break
				}
			case <-dialPhaseCtx.Done():
				cleanupOnErr()
				return nil, dialPhaseCtx.Err()
			case <-time.After(waitMs):
			}
			if gotFirstDirect && round >= probeRounds {
				break
			}
		}

		// Finish remaining quality burst probes if a direct candidate answered on its very first round.
		for round < probeRounds {
			for i := range candidates {
				sendProbeFor(&candidates[i])
			}
			round++
			select {
			case <-dialPhaseCtx.Done():
				cleanupOnErr()
				return nil, dialPhaseCtx.Err()
			case <-time.After(22 * time.Millisecond):
			}
		}

		// Collect late replies cleanly (longer window for cross-region relays & intercontinental P2P).
		lateWait := 280 * time.Millisecond
		relayCount := 0
		for i := range candidates {
			if isRelayRoute(candidates[i].cand.Kind) {
				relayCount++
			}
		}
		if cfg.SkipUnreachableRelays || !allowRelayDial {
			if len(directPunched) > 0 {
				lateWait = 120 * time.Millisecond
			} else if !allowRelayDial {
				lateWait = 120 * time.Millisecond
			} else {
				lateWait = 200 * time.Millisecond
			}
		} else if relayCount > 1 || cfg.Mode == ModeRelay || len(directPunched) == 0 {
			lateWait = 360 * time.Millisecond
		} else if relayCount == 0 {
			allLan := true
			for i := range candidates {
				if !isLanRoute(candidates[i].cand.Kind) {
					allLan = false
					break
				}
			}
			if allLan {
				lateWait = 80 * time.Millisecond
			}
		}
		select {
		case <-dialPhaseCtx.Done():
			cleanupOnErr()
			return nil, dialPhaseCtx.Err()
		case <-time.After(lateWait):
		}
	}

	// Score all probed routes.
	sigMu.Lock()
	for i := range candidates {
		rk := candidates[i].cand.Kind + "|" + candidates[i].addr.String()
		rtts := probeResults[rk]
		candidates[i].rttsMs = append([]float64(nil), rtts...)
		candidates[i].reachable, candidates[i].medianRtt, candidates[i].jitterMs, candidates[i].lossPct, candidates[i].score =
			summarizeRTTs(candidates[i].sent, rtts, candidates[i].cand.Kind)
	}
	sigMu.Unlock()

	prefRoute := strings.TrimSpace(cfg.PreferredRoute)
	prefAddr := strings.TrimSpace(cfg.PreferredAddr)
	if idx := strings.Index(prefRoute, "|"); idx > 0 {
		if prefAddr == "" {
			prefAddr = strings.TrimSpace(prefRoute[idx+1:])
		}
		prefRoute = strings.TrimSpace(prefRoute[:idx])
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if prefRoute != "" || prefAddr != "" {
			matchesPref := func(c probedRoute) bool {
				if !c.reachable {
					return false
				}
				if prefAddr != "" {
					if !sameUDPAddrString(c.cand.Addr, prefAddr) {
						return false
					}
					return prefRoute == "" || strings.EqualFold(c.cand.Kind, prefRoute)
				}
				return strings.EqualFold(c.cand.Kind, prefRoute)
			}
			aPref := matchesPref(a)
			bPref := matchesPref(b)
			if aPref != bPref {
				return aPref
			}
		}
		if a.reachable != b.reachable {
			return a.reachable
		}
		if !a.reachable && !b.reachable {
			return routeKindBiasMs(a.cand.Kind) < routeKindBiasMs(b.cand.Kind)
		}
		return a.score < b.score
	})

	var (
		qConn          *quic.Conn
		activeMux      *mediaMuxPacketConn
		activeRoute    string
		activeAddr     string
		activeMode     string
		activeFamily   string
		modeLabel      string
		preDialLossPct float64
		dialOrder      []probedRoute
	)

	// Build dial priority: reachable routes by score first, then unreachable relays as final safety net
	// only when automatic relay fallback or explicit relay mode is permitted.
	for _, c := range candidates {
		if isRelayRoute(c.cand.Kind) && !allowRelayDial {
			continue
		}
		if c.reachable {
			if cfg.Mode == ModeP2P && !isRelayRoute(c.cand.Kind) && len(c.rttsMs) == 1 && c.sent >= 6 && allowRelayDial {
				// Severely broken P2P (>83% burst loss): push behind healthy relays.
				continue
			}
			dialOrder = append(dialOrder, c)
		}
	}
	if !cfg.SkipUnreachableRelays && allowRelayDial {
		for _, c := range candidates {
			already := false
			for _, d := range dialOrder {
				if d.cand.Kind == c.cand.Kind && d.addr.String() == c.addr.String() {
					already = true
					break
				}
			}
			if !already && isRelayRoute(c.cand.Kind) {
				dialOrder = append(dialOrder, c)
			}
		}
	}

	for _, cand := range dialOrder {
		if isRelayRoute(cand.cand.Kind) {
			sendJoinTo(ModeRelay, []*net.UDPAddr{cand.addr})
			time.Sleep(60 * time.Millisecond)
			sendJoinTo(ModeRelay, []*net.UDPAddr{cand.addr})
		}
		timeoutDur := 3 * time.Second
		if isRelayRoute(cand.cand.Kind) {
			timeoutDur = 4500 * time.Millisecond
		}
		if cfg.DialTimeout > 0 {
			timeoutDur = cfg.DialTimeout
		}
		dialDS := selectTransportForTarget(ds, lanDS, cand.addr, cand.cand.Kind, wifiHint)
		dialCtx, dialCancel := context.WithTimeout(dialPhaseCtx, timeoutDur)
		c, mux, dialErr := dialDS.dial(dialCtx, cand.addr, tlsCfg, defaultQUICConfig())
		dialCancel()
		if dialErr == nil {
			qConn = c
			activeMux = mux
			activeRoute = cand.cand.Kind
			activeAddr = normalizeAddrOrRaw(cand.addr.String())
			activeFamily = addrFamily(cand.addr)
			if isRelayRoute(cand.cand.Kind) {
				activeMode = ModeRelay
				modeLabel = routeDisplayLabel(cand.cand.Kind)
				if hasDirectCand && cfg.Mode == ModeP2P {
					modeLabel += " (自动)"
				}
			} else {
				activeMode = ModeP2P
				modeLabel = routeDisplayLabel(cand.cand.Kind)
				preDialLossPct = cand.lossPct
			}
			scoreStr := "兜底拨号"
			if cand.reachable && cand.score < 1e9 {
				scoreStr = fmt.Sprintf("%.1f", cand.score)
			}
			log.Printf("[client] ✅ 选用线路 %s (%s) | RTT=%.1fms 抖动=%.1fms 丢包=%.1f%% 评分=%s",
				cand.cand.Kind, cand.addr.String(), cand.medianRtt, cand.jitterMs, cand.lossPct, scoreStr)
			break
		}
		if pinFP != "" && strings.Contains(dialErr.Error(), "指纹不匹配") {
			cleanupOnErr()
			return nil, dialErr
		}
		log.Printf("[client] 尝试线路 %s (%s) QUIC 握手失败: %v", cand.cand.Kind, cand.addr.String(), dialErr)
	}

	if qConn == nil {
		cleanupOnErr()
		if isExplicitRelayReq && (allRespondingRelaysDisabled(relayDisabledSnap, relayEnabledSnap) || (prefAddrCheck != "" && isAddrInBoolMap(prefAddrCheck, relayDisabledSnap))) {
			return nil, errors.New(ErrRelayDisabledByServer)
		}
		if cfg.Mode == ModeP2P && allRespondingRelaysDisabled(relayDisabledSnap, relayEnabledSnap) {
			return nil, fmt.Errorf("UDP P2P 打洞或握手超时，且%s", ErrRelayDisabledByServer)
		}
		if cfg.Mode == ModeP2P && !allowRelayDial {
			return nil, fmt.Errorf("UDP P2P 打洞或握手超时（已锁定 P2P 直连，候选 %d 条直连线路均未连通）", len(dialOrder))
		}
		return nil, fmt.Errorf("连接主机失败（%s 全部直连与中继线路均不可达）", cfg.ServerAddr)
	}

	if verifiedHostFP == "" {
		if fp, fpErr := extractPeerCertFingerprint(qConn); fpErr == nil {
			verifiedHostFP = fp
		}
	}

	if err := verifyMutualAuthOverQUIC(dialPhaseCtx, qConn, cfg.Token, identity.Fingerprint, verifiedHostFP); err != nil {
		_ = qConn.CloseWithError(403, "mutual auth failed")
		cleanupOnErr()
		return nil, err
	}

	tcpLn, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		_ = qConn.CloseWithError(1, "local listen failed")
		cleanupOnErr()
		return nil, fmt.Errorf("绑定本地转发端口失败: %w", err)
	}
	streamTcpLn, err := net.Listen("tcp", cfg.StreamListenAddr)
	if err != nil {
		_ = tcpLn.Close()
		_ = qConn.CloseWithError(1, "local stream listen failed")
		cleanupOnErr()
		return nil, fmt.Errorf("绑定本地串流转发端口失败: %w", err)
	}

	routeMap := make(map[string]*routeMonitorState, len(candidates)+len(disabledRelays))
	for _, c := range candidates {
		rk := c.cand.Kind + "|" + c.addr.String()
		routeMap[rk] = &routeMonitorState{
			cand:       c.cand,
			addr:       copyUDPAddr(c.addr),
			rttMs:      c.medianRtt,
			jitterMs:   c.jitterMs,
			lossPct:    c.lossPct,
			score:      c.score,
			reachable:  c.reachable,
			lastSeenAt: time.Now(),
		}
	}
	for _, dc := range disabledRelays {
		if ua, uErr := net.ResolveUDPAddr("udp", dc.Addr); uErr == nil {
			if norm := normalizeUDPAddr(ua); norm != nil {
				rk := dc.Kind + "|" + norm.String()
				if _, exists := routeMap[rk]; !exists {
					routeMap[rk] = &routeMonitorState{
						cand:          CandidateEndpoint{Kind: dc.Kind, Addr: norm.String()},
						addr:          copyUDPAddr(norm),
						relayDisabled: true,
						reachable:     false,
						lastSeenAt:    time.Now(),
					}
				}
			}
		}
	}

	fwdHub := cfg.ForwardHub
	ownsFwdHub := false
	if fwdHub == nil {
		fwdHub = NewPortForwardHub(cfg.PortForwardRules)
		ownsFwdHub = true
	}

	fileHub := cfg.FileHub
	ownsFileHub := false
	if fileHub == nil {
		fileHub = NewFileHub()
		ownsFileHub = true
	}

	sess := &ClientSession{
		cfg:            cfg,
		identity:       identity,
		ds:             ds,
		lanDS:          lanDS,
		wifiHint:       wifiHint,
		activeMux:      activeMux,
		qConn:          qConn,
		tcpLn:          tcpLn,
		streamTcpLn:    streamTcpLn,
		fwdHub:         fwdHub,
		ownsFwdHub:     ownsFwdHub,
		fileHub:        fileHub,
		ownsFileHub:    ownsFileHub,
		activeMode:     activeMode,
		activeRoute:    activeRoute,
		activeAddr:     activeAddr,
		activeRouteKey: routeKey(activeRoute, activeAddr),
		activeFamily:   activeFamily,
		modeLabel:      modeLabel,
		observedPublic: curObserved,
		peerPublic:     qConn.RemoteAddr().String(),
		hostFP:         verifiedHostFP,
		serverAddrs:    allSrvNames,
		relayEntries:   relayEntriesSnap,
		srvAddrs4:      sigSrv4,
		srvAddrs6:      sigSrv6,
		srvSecrets:     srvSecretsSnap,
		preDialLossPct: preDialLossPct,
		startedAt:      time.Now(),
		cancel:         cancel,
		probeRoutes:       routeMap,
		relayOrder:        relayOrderSnap,
		relayNames:        relayNamesSnap,
		relayDisabledSrvs: relayDisabledSnap,
		relayEnabledSrvs:  relayEnabledSnap,
		pendingProbes:     make(map[int]pendingProbe),
		probeSeqGen:    5000,
		replay:         replay,
	}

	sessMu.Lock()
	activeSess = sess
	sessMu.Unlock()

	go func() {
		select {
		case <-qConn.Context().Done():
			cause := context.Cause(qConn.Context())
			if isHostUpdatingQUICError(cause) {
				sess.markHostUpdating(HostUpdatingReason)
			} else if cause != nil {
				sess.setLastErrorIfEmpty(cause.Error())
			}
			_ = tcpLn.Close()
			_ = streamTcpLn.Close()
		case <-ctx.Done():
		}
	}()

	go sess.acceptLocalTCP(ctx)
	go sess.acceptLocalStreamTCP(ctx)
	go sess.acceptIncomingStreamsLoop(ctx)
	go sess.routeMonitorLoop(ctx)
	if !cfg.DeferForwardHubAttach {
		fwdHub.AttachSession(sess)
	}
	if !cfg.DeferFileHubAttach {
		fileHub.AttachConn(qConn, verifiedHostFP, cfg.Room)
	}
	return sess, nil
}

func (s *ClientSession) transportForRoute(kind string, addr *net.UDPAddr) *dualStackTransport {
	if s == nil {
		return nil
	}
	return selectTransportForTarget(s.ds, s.lanDS, addr, kind, s.wifiHint)
}

func (s *ClientSession) recordServerRelayCapability(remote *net.UDPAddr, relayDisabled bool) {
	if s == nil || remote == nil {
		return
	}
	k := normUDPAddrKey(remote)
	if k == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relayDisabledSrvs == nil {
		s.relayDisabledSrvs = make(map[string]bool)
	}
	if s.relayEnabledSrvs == nil {
		s.relayEnabledSrvs = make(map[string]bool)
	}
	recordRelayCapability(s.relayDisabledSrvs, s.relayEnabledSrvs, remote, relayDisabled)
	for _, st := range s.probeRoutes {
		if st == nil || !isRelayRoute(st.cand.Kind) {
			continue
		}
		if sameUDPAddrString(st.cand.Addr, k) {
			st.relayDisabled = relayDisabled
			if relayDisabled {
				st.reachable = false
				st.betterStreak = 0
			}
		}
	}
	if relayDisabled && isRelayRoute(s.recRoute) && (s.recAddr == "" && s.allRelaysDisabledLocked() || sameUDPAddrString(s.recAddr, k)) {
		s.suggestRelay = false
		s.suggestSwitch = false
		s.recRoute = ""
		s.recAddr = ""
		s.switchReason = ""
		s.degradedStreak = 0
	}
}

func (s *ClientSession) isRelayAddrDisabledLocked(rawAddr string) bool {
	return isAddrInBoolMap(rawAddr, s.relayDisabledSrvs)
}

func (s *ClientSession) allRelaysDisabledLocked() bool {
	return allRespondingRelaysDisabled(s.relayDisabledSrvs, s.relayEnabledSrvs)
}

func (s *ClientSession) resolveRelayNodeNameLocked(routeKind, routeAddr string) string {
	if !isRelayRoute(routeKind) {
		return ""
	}
	cleanAddr := strings.TrimSpace(routeAddr)
	if cleanAddr == "" {
		return ""
	}
	if len(s.relayNames) > 0 {
		if n := strings.TrimSpace(s.relayNames[normAddrStringKey(cleanAddr)]); n != "" {
			return n
		}
		for k, n := range s.relayNames {
			if strings.TrimSpace(n) != "" && sameUDPAddrString(k, cleanAddr) {
				return strings.TrimSpace(n)
			}
		}
	}
	for _, re := range s.relayEntries {
		if strings.TrimSpace(re.Name) != "" && sameUDPAddrString(re.Addr, cleanAddr) {
			return strings.TrimSpace(re.Name)
		}
	}
	return ""
}

// ValidateRouteSwitch checks whether switching to the requested route is permitted by the server capability state.
func (s *ClientSession) ValidateRouteSwitch(routeKind, routeAddr string) error {
	if !isRelayRoute(routeKind) || s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cleanAddr := strings.TrimSpace(routeAddr)
	if cleanAddr != "" {
		if s.isRelayAddrDisabledLocked(cleanAddr) {
			return errors.New(ErrRelayDisabledByServer)
		}
		for _, st := range s.probeRoutes {
			if st != nil && isRelayRoute(st.cand.Kind) && st.relayDisabled && sameUDPAddrString(st.cand.Addr, cleanAddr) {
				return errors.New(ErrRelayDisabledByServer)
			}
		}
		return nil
	}
	if s.allRelaysDisabledLocked() {
		return errors.New(ErrRelayDisabledByServer)
	}
	return nil
}

func (s *ClientSession) ingestPeerCandidates(cands []CandidateEndpoint, peerPub string) {
	if len(cands) == 0 && peerPub == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	add := func(kind, raw string) {
		if raw == "" || kind == "" {
			return
		}
		if s.cfg.Mode == ModeRelay && !isRelayRoute(kind) {
			return
		}
		ua, err := net.ResolveUDPAddr("udp", raw)
		if err != nil {
			return
		}
		ua = normalizeUDPAddr(ua)
		if ua == nil {
			return
		}
		if !isRelayRoute(kind) {
			kind = classifyDirectCandidateKind(kind, ua)
		}
		if tr, _, _ := s.transportForRoute(kind, ua).forAddr(ua); tr == nil {
			return
		}
		rk := kind + "|" + ua.String()
		if _, exists := s.probeRoutes[rk]; !exists {
			relayDis := isRelayRoute(kind) && s.isRelayAddrDisabledLocked(ua.String())
			s.probeRoutes[rk] = &routeMonitorState{
				cand:          CandidateEndpoint{Kind: kind, Addr: ua.String()},
				addr:          copyUDPAddr(ua),
				relayDisabled: relayDis,
			}
		}
	}
	for _, c := range cands {
		add(c.Kind, c.Addr)
	}
	if peerPub != "" {
		if ua, err := net.ResolveUDPAddr("udp", peerPub); err == nil {
			kind := RouteP2PV4
			if addrFamily(normalizeUDPAddr(ua)) == "v6" {
				kind = RouteP2PV6
			}
			add(kind, peerPub)
		}
	}
}

const (
	monitorProbeWait     = 650 * time.Millisecond
	monitorMissThreshold = 2
)

func (s *ClientSession) handleMonitorPong(pkt ControlPacket, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pend, ok := s.pendingProbes[pkt.Seq]
	if !ok {
		return
	}
	delete(s.pendingProbes, pkt.Seq)
	st, exists := s.probeRoutes[pend.routeKey]
	if !exists {
		return
	}
	rttMs := float64(now.Sub(pend.sentAt).Microseconds()) / 1000.0
	if pkt.SentNs > 0 {
		nsRtt := float64(now.UnixNano()-pkt.SentNs) / 1e6
		if nsRtt > 0 && nsRtt < 10000 {
			rttMs = nsRtt
		}
	}
	wasReachable := st.reachable
	if !wasReachable || st.rttMs <= 0 {
		st.rttMs = rttMs
		st.jitterMs = 0
	} else {
		diff := math.Abs(rttMs - st.rttMs)
		st.rttMs = 0.7*st.rttMs + 0.3*rttMs
		st.jitterMs = 0.7*st.jitterMs + 0.3*diff
	}
	st.reachable = true
	st.missedBursts = 0
	if !wasReachable && st.lossPct >= 100 {
		st.lossPct = 0
	}
	st.score = computeRouteScore(st.rttMs, st.jitterMs, st.lossPct, st.cand.Kind)
	st.lastSeenAt = now
}

func (s *ClientSession) routeMonitorLoop(ctx context.Context) {
	initial := time.NewTimer(800 * time.Millisecond)
	defer initial.Stop()
	initialCh := initial.C

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	tickCount := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-initialCh:
			initialCh = nil
			s.probeAlternativeRoutes(ctx)
		case <-ticker.C:
			tickCount++
			if tickCount%6 == 0 {
				s.sendKeepaliveJoin()
			}
			s.probeAlternativeRoutes(ctx)
		}
	}
}

func (s *ClientSession) sendKeepaliveJoin() {
	if len(s.srvAddrs4) == 0 && len(s.srvAddrs6) == 0 {
		return
	}
	localAddrs := collectCombinedLocalDualStackAddrs(s.ds, s.lanDS)
	sendTo := func(list []*net.UDPAddr) {
		for _, sa := range list {
			if sa == nil {
				continue
			}
			pkt := ControlPacket{
				Type:       MsgJoin,
				Room:       s.cfg.Room,
				Role:       "client",
				Mode:       s.cfg.Mode,
				CertFP:     s.identity.Fingerprint,
				PeerFP:     NormalizeFingerprint(s.cfg.PeerFingerprint),
				LocalAddrs: localAddrs,
			}
			s.mu.Lock()
			sec := ""
			if s.srvSecrets != nil {
				sec = s.srvSecrets[sa.String()]
			}
			s.mu.Unlock()
			signServerControlPacket(&pkt, sec)
			_ = s.ds.writeControl(pkt, sa)
		}
	}
	if s.ds.tr4 != nil {
		sendTo(s.srvAddrs4)
	}
	if s.ds.tr6 != nil {
		sendTo(s.srvAddrs6)
	}
}

func (s *ClientSession) probeAlternativeRoutes(ctx context.Context) {
	if s.qConn != nil && s.qConn.Context().Err() != nil {
		return
	}

	s.mu.Lock()
	var targets []*routeMonitorState
	for rk, st := range s.probeRoutes {
		if rk == s.activeRouteKey || (s.activeRouteKey == "" && st.cand.Kind == s.activeRoute) {
			continue
		}
		if s.cfg.Mode == ModeRelay && !isRelayRoute(st.cand.Kind) {
			continue
		}
		if st.relayDisabled || (isRelayRoute(st.cand.Kind) && s.isRelayAddrDisabledLocked(st.cand.Addr)) {
			continue
		}
		targets = append(targets, &routeMonitorState{
			cand: st.cand,
			addr: copyUDPAddr(st.addr),
		})
	}
	s.mu.Unlock()

	if len(targets) == 0 {
		return
	}

	type burstBatch struct {
		routeKey string
		seqs     []int
	}
	var batches []burstBatch

	s.mu.Lock()
	now := time.Now()
	// Prune stale unacked probe entries older than 4s.
	for k, p := range s.pendingProbes {
		if now.Sub(p.sentAt) > 4*time.Second {
			delete(s.pendingProbes, k)
		}
	}
	s.mu.Unlock()

	const monitorBurst = 4
	for round := 0; round < monitorBurst; round++ {
		if ctx.Err() != nil {
			return
		}
		for idx, t := range targets {
			rk := t.cand.Kind + "|" + t.addr.String()
			if round == 0 {
				batches = append(batches, burstBatch{routeKey: rk})
			}
			mode := ModeP2P
			if isRelayRoute(t.cand.Kind) {
				mode = ModeRelay
			}
			s.mu.Lock()
			s.probeSeqGen++
			seq := s.probeSeqGen
			sentAt := time.Now()
			s.pendingProbes[seq] = pendingProbe{routeKey: rk, sentAt: sentAt}
			s.mu.Unlock()
			batches[idx].seqs = append(batches[idx].seqs, seq)

			ping := ControlPacket{
				Type:       MsgPunchPing,
				Room:       s.cfg.Room,
				Role:       "client",
				Mode:       mode,
				ProbeRoute: t.cand.Kind,
				CertFP:     s.identity.Fingerprint,
				Seq:        seq,
				SentNs:     sentAt.UnixNano(),
			}
			SignControlPacket(&ping, "ldq-punch", s.cfg.Token)
			_ = s.transportForRoute(t.cand.Kind, t.addr).writeControl(ping, t.addr)
		}
		if round < monitorBurst-1 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}

	select {
	case <-ctx.Done():
		return
	case <-time.After(monitorProbeWait):
	}

	// Evaluate loss for this burst and check switch conditions. Keep unacked
	// pendingProbes intact until the 4s pruner so >650ms late pongs still recover RTT.
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, b := range batches {
		st := s.probeRoutes[b.routeKey]
		if st == nil {
			continue
		}
		unacked := 0
		for _, sq := range b.seqs {
			if _, stillPending := s.pendingProbes[sq]; stillPending {
				unacked++
			}
		}
		got := len(b.seqs) - unacked
		applyMonitorBurstOutcome(st, got, len(b.seqs))
	}

	// Evaluate active route live metrics & refresh its candidate entry.
	qStats := s.qConn.ConnectionStats()
	actRtt := float64(qStats.SmoothedRTT.Microseconds()) / 1000.0
	if actRtt <= 0 && s.hostRttMs > 0 {
		actRtt = s.hostRttMs
	}
	actLoss := s.hostLossPct
	metricsStalled := !s.hostMetricsAt.IsZero() && time.Since(s.hostMetricsAt) > 5*time.Second
	if metricsStalled {
		actLoss = 25.0
	}
	if actSt, ok := s.probeRoutes[s.activeRouteKey]; ok && actSt != nil {
		if actRtt > 0 {
			actSt.rttMs = actRtt
		}
		actSt.jitterMs = float64(qStats.MeanDeviation.Microseconds()) / 1000.0
		actSt.lossPct = actLoss
		actSt.reachable = s.qConn.Context().Err() == nil
		actSt.score = computeRouteScore(actSt.rttMs, actSt.jitterMs, actSt.lossPct, actSt.cand.Kind)
		actSt.lastSeenAt = time.Now()
	}
	s.evaluateRouteSwitchLocked(time.Now(), actRtt, actLoss)
}

// applyMonitorBurstOutcome updates a monitored route's reachability, loss, and
// composite score from one probe burst using consecutive-miss hysteresis so a
// single delayed or dropped burst does not immediately flash unreachable.
func applyMonitorBurstOutcome(st *routeMonitorState, got, total int) {
	if st == nil || total <= 0 {
		return
	}
	if got > 0 {
		ratio := float64(got) / float64(total)
		burstLoss := (1.0 - math.Sqrt(ratio)) * 100.0
		st.reachable = true
		st.missedBursts = 0
		if st.lossPct == 0 || st.lossPct >= 100 {
			st.lossPct = burstLoss
		} else {
			st.lossPct = 0.5*st.lossPct + 0.5*burstLoss
		}
		st.score = computeRouteScore(st.rttMs, st.jitterMs, st.lossPct, st.cand.Kind)
		return
	}

	st.missedBursts++
	if !st.reachable || st.missedBursts >= monitorMissThreshold {
		st.reachable = false
		st.lossPct = 100
	} else {
		st.lossPct = math.Min(100.0, 0.5*st.lossPct+50.0)
	}
	st.score = computeRouteScore(st.rttMs, st.jitterMs, st.lossPct, st.cand.Kind)
}

// isRelayRttAcceptableForSwitch guards against sacrificing a responsive P2P session
// (e.g. ~90ms) for a much slower relay (e.g. 150ms+/200ms+).
// Note: reachable loopback/LAN probes can legitimately measure 0ms on coarse OS clocks.
func isRelayRttAcceptableForSwitch(p2pRttMs, relayRttMs float64) bool {
	if relayRttMs < 0 || math.IsNaN(relayRttMs) || math.IsInf(relayRttMs, 0) {
		return false
	}
	if p2pRttMs <= 0 {
		return relayRttMs <= 160.0
	}
	if p2pRttMs < 160.0 {
		if relayRttMs >= 150.0 && relayRttMs > p2pRttMs+35.0 {
			return false
		}
		if relayRttMs > p2pRttMs+45.0 {
			return false
		}
		return true
	}
	return relayRttMs <= p2pRttMs+20.0
}

func (s *ClientSession) effectiveActiveRttLocked() float64 {
	if s.hostRttMs > 0 {
		return s.hostRttMs
	}
	if s.qConn != nil {
		rtt := float64(s.qConn.ConnectionStats().SmoothedRTT.Microseconds()) / 1000.0
		if rtt > 0 {
			return rtt
		}
	}
	if s.activeRouteKey != "" {
		if st, ok := s.probeRoutes[s.activeRouteKey]; ok && st != nil && st.rttMs > 0 {
			return st.rttMs
		}
	}
	if st, ok := s.probeRoutes[s.activeRoute]; ok && st != nil && st.rttMs > 0 {
		return st.rttMs
	}
	for _, st := range s.probeRoutes {
		if st != nil && st.cand.Kind == s.activeRoute && st.rttMs > 0 {
			return st.rttMs
		}
	}
	return 0
}

func (s *ClientSession) bestHealthyRelayLocked(now time.Time, actRtt float64) (bestRelay *routeMonitorState, hasRelayProbes bool) {
	for _, st := range s.probeRoutes {
		if st == nil || !isRelayRoute(st.cand.Kind) {
			continue
		}
		if st.relayDisabled || s.isRelayAddrDisabledLocked(st.cand.Addr) {
			continue
		}
		hasRelayProbes = true
		if !st.reachable || st.lossPct > 2.0 {
			continue
		}
		if !st.lastSeenAt.IsZero() && now.Sub(st.lastSeenAt) > 12*time.Second {
			continue
		}
		if !isRelayRttAcceptableForSwitch(actRtt, st.rttMs) {
			continue
		}
		if bestRelay == nil || st.score < bestRelay.score {
			bestRelay = st
		}
	}
	return bestRelay, hasRelayProbes
}

func (s *ClientSession) evaluateRouteSwitchLocked(now time.Time, actRtt, actLoss float64) {
	if s.debugNetemPreset != "" {
		return
	}
	p2pToRelayAllowed := s.activeMode == ModeP2P &&
		!isRelayRoute(s.activeRoute) &&
		s.cfg.AllowRelayFallback &&
		!s.cfg.DisableAutoRelaySwitch

	// Find healthiest alternative route (distinguishing distinct server endpoints via routeKey = kind|addr).
	var bestAlt *routeMonitorState
	for rk, st := range s.probeRoutes {
		if rk == s.activeRouteKey || (s.activeRouteKey == "" && st.cand.Kind == s.activeRoute) || !st.reachable || st.lossPct > 5.0 {
			continue
		}
		if now.Sub(st.lastSeenAt) > 10*time.Second {
			continue
		}
		if s.cfg.Mode == ModeRelay && !isRelayRoute(st.cand.Kind) {
			continue
		}
		if st.relayDisabled || (isRelayRoute(st.cand.Kind) && s.isRelayAddrDisabledLocked(st.cand.Addr)) {
			continue
		}
		if !isRelayRoute(s.activeRoute) && isRelayRoute(st.cand.Kind) {
			if !p2pToRelayAllowed {
				continue
			}
			if !isRelayRttAcceptableForSwitch(actRtt, st.rttMs) {
				continue
			}
			relayWarranted := actLoss >= 25.0 ||
				(s.badP2PStreak >= 8 && !s.badP2PSince.IsZero() && now.Sub(s.badP2PSince) >= 8*time.Second) ||
				(actRtt >= 180.0 && st.rttMs+35.0 < actRtt && actLoss >= 4.0)
			if !relayWarranted {
				continue
			}
		}
		if bestAlt == nil || st.score < bestAlt.score {
			bestAlt = st
		}
	}

	if bestAlt == nil || now.Sub(s.startedAt) < 20*time.Second {
		if s.degradedStreak > 0 {
			s.degradedStreak--
		}
		return
	}

	actScore := computeRouteScore(actRtt, 0, actLoss, s.activeRoute)

	isTargetRelay := !isRelayRoute(s.activeRoute) && isRelayRoute(bestAlt.cand.Kind)
	var isDegraded bool
	if isTargetRelay {
		isDegraded = actLoss >= 25.0 ||
			(s.badP2PStreak >= 8 && !s.badP2PSince.IsZero() && now.Sub(s.badP2PSince) >= 8*time.Second) ||
			(actRtt >= 180.0 && bestAlt.rttMs+35.0 < actRtt && actLoss >= 4.0)
	} else {
		isDegraded = actLoss >= 4.0 ||
			(actLoss >= 2.5 && s.hostCwndKB > 0 && s.hostCwndKB <= 14) ||
			(actRtt >= 180 && bestAlt.rttMs+35.0 < actRtt)
	}

	if isDegraded && bestAlt.lossPct <= 2.0 && (bestAlt.score+15.0 < actScore || isTargetRelay) {
		s.degradedStreak++
	} else if s.degradedStreak > 0 {
		s.degradedStreak--
	}

	switchDueToImprove := false
	for _, st := range s.probeRoutes {
		if st != bestAlt {
			st.betterStreak = 0
		}
	}
	switch {
	case isRelayRoute(s.activeRoute) && !isRelayRoute(bestAlt.cand.Kind):
		// Returning from Relay -> P2P allows minor FEC-recoverable loss (<=3%) so clients
		// are not trapped on a slow relay by trivial cellular packet drops.
		if bestAlt.lossPct <= 3.0 &&
			((bestAlt.rttMs <= actRtt*0.9+5 && bestAlt.score+12.0 < actScore) ||
				(actRtt >= 150.0 && bestAlt.rttMs+25.0 < actRtt)) {
			bestAlt.betterStreak++
			if bestAlt.betterStreak >= 4 {
				switchDueToImprove = true
			}
		} else if bestAlt.betterStreak > 0 {
			bestAlt.betterStreak--
		}
	case !isRelayRoute(s.activeRoute) && !isRelayRoute(bestAlt.cand.Kind):
		if bestAlt.lossPct == 0 && bestAlt.rttMs+20.0 < actRtt && bestAlt.rttMs < actRtt*0.65 {
			bestAlt.betterStreak++
			if bestAlt.betterStreak >= 4 {
				switchDueToImprove = true
			}
		} else if bestAlt.betterStreak > 0 {
			bestAlt.betterStreak--
		}
	case isRelayRoute(s.activeRoute) && isRelayRoute(bestAlt.cand.Kind):
		if bestAlt.lossPct <= 1.0 &&
			bestAlt.rttMs+25.0 <= actRtt &&
			bestAlt.rttMs <= actRtt*0.78 &&
			bestAlt.score+20.0 <= actScore {
			bestAlt.betterStreak++
			if bestAlt.betterStreak >= 3 {
				switchDueToImprove = true
			}
		} else if bestAlt.betterStreak > 0 {
			bestAlt.betterStreak--
		}
	}

	if s.degradedStreak >= 3 {
		s.suggestSwitch = true
		if isRelayRoute(bestAlt.cand.Kind) && s.activeMode == ModeP2P {
			s.suggestRelay = true
		}
		s.recRoute = bestAlt.cand.Kind
		s.recAddr = bestAlt.cand.Addr
		s.switchReason = fmt.Sprintf("当前线路质量下降(RTT %.0fms / 丢包 %.1f%%)，切换至 %s (%s, %.0fms)",
			actRtt, actLoss, routeDisplayLabel(bestAlt.cand.Kind), bestAlt.cand.Addr, bestAlt.rttMs)
	} else if switchDueToImprove {
		s.suggestSwitch = true
		s.recRoute = bestAlt.cand.Kind
		s.recAddr = bestAlt.cand.Addr
		s.switchReason = fmt.Sprintf("发现更优线路 %s (%s, %.0fms < 当前 %.0fms)，自动切换",
			routeDisplayLabel(bestAlt.cand.Kind), bestAlt.cand.Addr, bestAlt.rttMs, actRtt)
	}
}

func verifyMutualAuthOverQUIC(
	ctx context.Context,
	qConn *quic.Conn,
	token string,
	clientFP string,
	hostFP string,
) error {
	authCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	st, err := qConn.OpenStreamSync(authCtx)
	if err != nil {
		return fmt.Errorf("打开认证通道失败: %w", err)
	}
	defer st.Close()

	tlsState := qConn.ConnectionState().TLS
	ekm, err := tlsState.ExportKeyingMaterial(tlsExporterLabel, nil, 32)
	if err != nil {
		return fmt.Errorf("导出 TLS 密钥绑定材料失败: %w", err)
	}

	var rawNonce [16]byte
	_, _ = rand.Read(rawNonce[:])
	nonceHex := hex.EncodeToString(rawNonce[:])
	clientProof := ComputeChannelBoundProof(token, ekm, "client", clientFP, hostFP, nonceHex)

	var req [49]byte
	req[0] = streamTypeAuthPing
	copy(req[1:17], rawNonce[:])
	copy(req[17:49], clientProof)
	if _, err := st.Write(req[:]); err != nil {
		return fmt.Errorf("发送双向通道认证失败: %w", err)
	}

	var resp [33]byte
	if _, err := io.ReadFull(st, resp[:]); err != nil {
		return fmt.Errorf("双向认证超时或被 Windows 主机拒绝: %w", err)
	}
	if resp[0] != 1 {
		return fmt.Errorf("房间密钥或客户端证书校验未通过，Windows 主机拒绝连接")
	}

	expectedServerProof := ComputeChannelBoundProof(token, ekm, "server", clientFP, hostFP, nonceHex)
	if !hmac.Equal(resp[1:33], expectedServerProof) {
		return fmt.Errorf("Windows 主机通道绑定签名验证失败（可能遭遇中间人或密钥不一致）")
	}
	return nil
}

func (s *ClientSession) acceptLocalTCP(ctx context.Context) {
	for {
		tcpConn, err := s.tcpLn.Accept()
		if err != nil {
			return
		}
		if s.qConn.Context().Err() != nil {
			_ = tcpConn.Close()
			_ = s.tcpLn.Close()
			return
		}
		go s.ForwardTCP(ctx, tcpConn)
	}
}

// ForwardTCP proxies an accepted local TCP connection (e.g. from a persistent local forwarder)
// over this ClientSession's QUIC tunnel until either side closes or ctx cancels.
func (s *ClientSession) ForwardTCP(ctx context.Context, tcpConn net.Conn) {
	if s == nil || tcpConn == nil {
		return
	}
	if s.qConn.Context().Err() != nil {
		_ = tcpConn.Close()
		return
	}
	openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	st, err := s.qConn.OpenStreamSync(openCtx)
	cancel()
	if err != nil {
		if isHostUpdatingQUICError(err) || isHostUpdatingQUICError(context.Cause(s.qConn.Context())) {
			s.markHostUpdating(HostUpdatingReason)
		} else {
			s.mu.Lock()
			s.lastError = err.Error()
			s.mu.Unlock()
		}
		_ = tcpConn.Close()
		return
	}
	if _, err := st.Write([]byte{streamTypeTCP}); err != nil {
		_ = st.Close()
		_ = tcpConn.Close()
		return
	}
	proxyStreamTCP(st, tcpConn)
}

func (s *ClientSession) acceptLocalStreamTCP(ctx context.Context) {
	for {
		tcpConn, err := s.streamTcpLn.Accept()
		if err != nil {
			return
		}
		if s.qConn.Context().Err() != nil {
			_ = tcpConn.Close()
			_ = s.streamTcpLn.Close()
			return
		}
		go func(c net.Conn) {
			openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			st, err := s.qConn.OpenStreamSync(openCtx)
			cancel()
			if err != nil {
				if isHostUpdatingQUICError(err) || isHostUpdatingQUICError(context.Cause(s.qConn.Context())) {
					s.markHostUpdating(HostUpdatingReason)
				} else {
					s.mu.Lock()
					s.lastError = err.Error()
					s.mu.Unlock()
				}
				_ = c.Close()
				return
			}
			onHostUpdating := func() {
				s.markHostUpdating(HostUpdatingReason)
			}
			if s.activeMode == ModeP2P && s.activeMux != nil {
				peerUDP, _ := s.qConn.RemoteAddr().(*net.UDPAddr)
				if peerUDP != nil {
					peerUDP = normalizeUDPAddr(peerUDP)
				}
				var mc *mediaCipher
				var mediaRxCh <-chan mediaRawPacket
				mediaOwned := false
				if peerUDP != nil {
					mc, _ = newMediaCipherFromEKM(s.qConn, false)
					if mc != nil {
						// Pre-register the client media channel before writing streamTypeStreamCtrlMedia so
						// host UDP packets fired immediately after ack[0]=1 are buffered instead of dropped.
						mediaRxCh = s.activeMux.Register(mc.sessionID)
						defer func() {
							if !mediaOwned {
								s.activeMux.UnregisterIf(mc.sessionID, mediaRxCh)
							}
						}()
					}
				}
				var req [3]byte
				req[0] = streamTypeStreamCtrlMedia
				binary.BigEndian.PutUint16(req[1:3], clampPercentX100(s.preDialLossPct))
				if _, err := st.Write(req[:]); err != nil {
					_ = st.Close()
					_ = c.Close()
					return
				}
				var ack [1]byte
				if _, err := io.ReadFull(st, ack[:]); err != nil {
					_ = st.Close()
					_ = c.Close()
					return
				}
				if ack[0] == 1 && mc != nil && peerUDP != nil {
					mediaOwned = true
					proxyStreamClientWithMediaRxCh(ctx, s.qConn, st, c, s.activeMux, mc, mediaRxCh, peerUDP,
						func(mcli *p2pMediaClient) {
							s.setMediaClient(mcli)
						},
						func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32) {
							s.recordHostMediaMetrics(rawLossPct, effLossPct, int(cwndKB), float64(rttMs), capKbps)
						},
						onHostUpdating,
					)
					return
				}
			} else {
				if _, err := st.Write([]byte{streamTypeStreamCtrl}); err != nil {
					_ = st.Close()
					_ = c.Close()
					return
				}
			}
			proxyStreamClientWithCallbacks(ctx, s.qConn, st, c, nil, nil, nil, nil,
				func(lossPct, _ float64, cwndKB uint16, rttMs uint16, capKbps uint32) {
					s.recordHostMediaMetrics(lossPct, lossPct, int(cwndKB), float64(rttMs), capKbps)
				},
				onHostUpdating,
			)
		}(tcpConn)
	}
}

func (s *ClientSession) LocalPort() int {
	if s.tcpLn == nil {
		return 0
	}
	return s.tcpLn.Addr().(*net.TCPAddr).Port
}

func (s *ClientSession) LocalStreamPort() int {
	if s.streamTcpLn == nil {
		return 0
	}
	return s.streamTcpLn.Addr().(*net.TCPAddr).Port
}

func (s *ClientSession) setMediaClient(mc *p2pMediaClient) {
	s.mu.Lock()
	s.mediaCli = mc
	s.mu.Unlock()
}

func (s *ClientSession) SetAutoSwitchRelay(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.DisableAutoRelaySwitch = !enabled
	if s.cfg.Mode == ModeP2P {
		s.cfg.AllowRelayFallback = enabled
	}
	if !enabled {
		s.badP2PStreak = 0
		s.badP2PSince = time.Time{}
		s.suggestRelay = false
		if isRelayRoute(s.recRoute) {
			s.suggestSwitch = false
			s.recRoute = ""
			s.recAddr = ""
			s.switchReason = ""
			s.degradedStreak = 0
		}
	}
}

// SetDebugNetem configures live P2P network-impairment simulation on the active session.
// While active, automatic route/relay switching is suspended so P2P impairment behavior can be evaluated directly.
func (s *ClientSession) SetDebugNetem(spec string) (NetemProfile, error) {
	prof, err := ParseNetemSpec(spec)
	if err != nil {
		return NetemProfile{}, err
	}
	if s == nil {
		return prof, nil
	}
	var peerUDP *net.UDPAddr
	if s.qConn != nil {
		if ua, ok := s.qConn.RemoteAddr().(*net.UDPAddr); ok {
			peerUDP = normalizeUDPAddr(ua)
		}
	}
	if s.activeMux != nil {
		s.activeMux.SetNetem(prof, peerUDP)
	}
	s.mu.Lock()
	if prof.IsEnabled() {
		s.debugNetemPreset = prof.Preset
		s.badP2PStreak = 0
		s.badP2PSince = time.Time{}
		s.suggestRelay = false
		s.suggestSwitch = false
		s.recRoute = ""
		s.recAddr = ""
		s.switchReason = ""
		s.degradedStreak = 0
	} else {
		s.debugNetemPreset = ""
	}
	s.mu.Unlock()
	return prof, nil
}

func (s *ClientSession) recordHostMetrics(lossPct float64, cwndKB int, capKbps uint32) {
	s.recordHostMediaMetrics(lossPct, lossPct, cwndKB, 0, capKbps)
}

func (s *ClientSession) markHostUpdating(reason string) {
	if s == nil {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = HostUpdatingReason
	}
	s.mu.Lock()
	s.hostUpdating = true
	s.hostUpdatingReason = reason
	s.mu.Unlock()
}

func (s *ClientSession) setLastErrorIfEmpty(msg string) {
	if s == nil || msg == "" {
		return
	}
	s.mu.Lock()
	if s.lastError == "" && !s.hostUpdating {
		s.lastError = msg
	}
	s.mu.Unlock()
}

// IsHostUpdating reports whether the remote host initiated a clean upgrade/reinstall shutdown.
func (s *ClientSession) IsHostUpdating() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	updating := s.hostUpdating
	s.mu.Unlock()
	if updating {
		return true
	}
	if s.qConn != nil && s.qConn.Context().Err() != nil {
		return isHostUpdatingQUICError(context.Cause(s.qConn.Context()))
	}
	return false
}

func (s *ClientSession) recordHostMediaMetrics(rawLossPct, effLossPct float64, cwndKB int, rttMs float64, capKbps uint32) {
	s.recordHostMediaMetricsAt(time.Now(), rawLossPct, effLossPct, cwndKB, rttMs, capKbps)
}

func (s *ClientSession) recordHostMediaMetricsAt(now time.Time, rawLossPct, _ float64, cwndKB int, rttMs float64, capKbps uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hostLossPct = rawLossPct
	s.hostCwndKB = cwndKB
	s.hostCapKbps = capKbps
	if rttMs > 0 {
		s.hostRttMs = rttMs
		if s.mediaMinRttMs == 0 || rttMs < s.mediaMinRttMs {
			s.mediaMinRttMs = rttMs
		}
	}
	s.hostMetricsAt = now
	if s.debugNetemPreset == "" && s.activeMode == ModeP2P && !isRelayRoute(s.activeRoute) && s.cfg.AllowRelayFallback && !s.cfg.DisableAutoRelaySwitch {
		if rawLossPct >= 25.0 {
			if s.badP2PStreak == 0 {
				s.badP2PSince = now
			}
			s.badP2PStreak++
			warmedUp := s.startedAt.IsZero() || now.Sub(s.startedAt) >= 20*time.Second
			sustained := s.badP2PStreak >= 8 && !s.badP2PSince.IsZero() && now.Sub(s.badP2PSince) >= 8*time.Second
			if warmedUp && sustained {
				actRtt := s.effectiveActiveRttLocked()
				bestRelay, hasRelayProbes := s.bestHealthyRelayLocked(now, actRtt)
				if bestRelay != nil {
					s.suggestRelay = true
					s.suggestSwitch = true
					s.recRoute = bestRelay.cand.Kind
					s.recAddr = bestRelay.cand.Addr
					s.switchReason = fmt.Sprintf("P2P 持续物理高丢包(%.1f%%)，自动切换至 %s (%.0fms)",
						rawLossPct, routeDisplayLabel(bestRelay.cand.Kind), bestRelay.rttMs)
				} else if !hasRelayProbes && len(s.probeRoutes) == 0 && !s.allRelaysDisabledLocked() && (actRtt <= 0 || actRtt >= 150.0) {
					s.suggestRelay = true
					if !s.suggestSwitch {
						s.suggestSwitch = true
						if len(s.srvAddrs6) > 0 && s.ds.tr6 != nil {
							s.recRoute = RouteRelayV6
						} else {
							s.recRoute = RouteRelayV4
						}
						s.switchReason = fmt.Sprintf("P2P 持续物理高丢包(%.1f%%)，自动切换至服务器中继", rawLossPct)
					}
				}
			}
		} else if s.badP2PStreak > 0 {
			s.badP2PStreak--
			if s.badP2PStreak == 0 {
				s.badP2PSince = time.Time{}
			}
		}
	}
}

func shouldExposeCandidateInStats(kind, addr, activeRouteKey string, reachable bool) bool {
	if isLanRoute(kind) {
		return reachable || routeKey(kind, addr) == activeRouteKey
	}
	return true
}

func (s *ClientSession) Status() TunnelStatus {
	var qStats quic.ConnectionStats
	if s.qConn != nil {
		qStats = s.qConn.ConnectionStats()
	}
	rtt := qStats.SmoothedRTT
	if rtt <= 0 {
		rtt = qStats.LatestRTT
	}

	s.mu.Lock()
	dSent := uint64(0)
	dLost := uint64(0)
	if qStats.PacketsSent >= s.prevSent {
		dSent = qStats.PacketsSent - s.prevSent
	}
	if qStats.PacketsLost >= s.prevLost {
		dLost = qStats.PacketsLost - s.prevLost
	}
	s.prevSent = qStats.PacketsSent
	s.prevLost = qStats.PacketsLost
	errMsg := s.lastError
	hostUpdating := s.hostUpdating
	hostUpdatingReason := s.hostUpdatingReason
	var hostLossPct float64
	var hostCwndKB int
	var hostCapKbps uint32
	var hostRttMs float64
	var mediaMinRttMs float64
	if !s.hostMetricsAt.IsZero() && time.Since(s.hostMetricsAt) < 4*time.Second {
		hostLossPct = s.hostLossPct
		hostCwndKB = s.hostCwndKB
		hostCapKbps = s.hostCapKbps
		hostRttMs = s.hostRttMs
		mediaMinRttMs = s.mediaMinRttMs
	}
	mc := s.mediaCli
	suggestRelay := s.suggestRelay
	suggestSwitch := s.suggestSwitch
	recRoute := s.recRoute
	recAddr := s.recAddr
	switchReason := s.switchReason
	debugNetemPreset := s.debugNetemPreset
	relayDisabled := s.allRelaysDisabledLocked()
	candStats := make([]RouteQualityMetric, 0, len(s.probeRoutes))
	for _, st := range s.probeRoutes {
		if !shouldExposeCandidateInStats(st.cand.Kind, st.cand.Addr, s.activeRouteKey, st.reachable) {
			continue
		}
		isRelDis := st.relayDisabled || (isRelayRoute(st.cand.Kind) && s.isRelayAddrDisabledLocked(st.cand.Addr))
		candStats = append(candStats, RouteQualityMetric{
			Kind:          st.cand.Kind,
			Label:         routeDisplayLabel(st.cand.Kind),
			NodeName:      s.resolveRelayNodeNameLocked(st.cand.Kind, st.cand.Addr),
			Addr:          st.cand.Addr,
			Reachable:     st.reachable && !isRelDis,
			RelayDisabled: isRelDis,
			RttMs:         st.rttMs,
			JitterMs:      st.jitterMs,
			LossPct:       st.lossPct,
			Score:         st.score,
		})
	}
	var relayOrderCopy map[string]int
	if len(s.relayOrder) > 0 {
		relayOrderCopy = make(map[string]int, len(s.relayOrder))
		for k, v := range s.relayOrder {
			relayOrderCopy[k] = v
		}
	}
	relayEntriesCopy := append([]RelayServerEntry(nil), s.relayEntries...)
	s.mu.Unlock()

	sortRouteQualityMetrics(candStats, relayOrderCopy)

	var lossPct float64
	if dSent > 0 {
		lossPct = (float64(dLost) / float64(dSent)) * 100.0
	} else if qStats.PacketsSent > 0 {
		lossPct = (float64(qStats.PacketsLost) / float64(qStats.PacketsSent)) * 100.0
	}
	if hostLossPct > lossPct {
		lossPct = hostLossPct
	}
	if lossPct < 0 {
		lossPct = 0
	} else if lossPct > 100 {
		lossPct = 100
	}

	minRtt := qStats.MinRTT
	rttOutMs := float64(rtt.Microseconds()) / 1000.0
	minRttOutMs := float64(minRtt.Microseconds()) / 1000.0
	if mc != nil && hostRttMs > 0 {
		_, mRecv := mc.BytesStats()
		if mRecv > 0 {
			rttOutMs = hostRttMs
		}
		if mediaMinRttMs > 0 && (minRttOutMs <= 0 || mediaMinRttMs < minRttOutMs) {
			minRttOutMs = mediaMinRttMs
		}
	}

	var connected bool
	var remoteAddrStr string
	if s.qConn != nil {
		connected = s.qConn.Context().Err() == nil
		remoteAddrStr = s.qConn.RemoteAddr().String()
		if !connected && !hostUpdating && isHostUpdatingQUICError(context.Cause(s.qConn.Context())) {
			hostUpdating = true
			hostUpdatingReason = HostUpdatingReason
		}
	}
	if hostUpdating && hostUpdatingReason == "" {
		hostUpdatingReason = HostUpdatingReason
	}
	var localFP string
	if s.identity != nil {
		localFP = s.identity.Fingerprint
	}
	var fwdStatuses []PortForwardRuleStatus
	var revUnsupported bool
	if s.fwdHub != nil {
		fwdStatuses = s.fwdHub.Statuses()
		revUnsupported = s.fwdHub.ReverseForwardUnsupported()
	}
	return TunnelStatus{
		Connected:        connected,
		Mode:             s.activeMode,
		ModeLabel:        s.modeLabel,
		ActiveRoute:      s.activeRoute,
		ActiveAddr:       s.activeAddr,
		ActiveFamily:     s.activeFamily,
		LocalPort:        s.LocalPort(),
		LocalStreamPort:  s.LocalStreamPort(),
		RemoteAddr:       remoteAddrStr,
		ObservedPublic:   s.observedPublic,
		PeerPublic:       s.peerPublic,
		LocalFingerprint: localFP,
		PeerFingerprint:  s.hostFP,
		ServerAddrs:      append([]string(nil), s.serverAddrs...),
		RelayServers:     relayEntriesCopy,
		RttMs:            rttOutMs,
		MinRttMs:         minRttOutMs,
		JitterMs:         float64(qStats.MeanDeviation.Microseconds()) / 1000.0,
		LossPercent:      lossPct,
		HostLossPercent:  hostLossPct,
		HostCwndKB:       hostCwndKB,
		HostCapKbps:      hostCapKbps,
		SuggestRelay:     suggestRelay,
		SuggestSwitch:    suggestSwitch,
		RecommendedRoute: recRoute,
		RecommendedAddr:  recAddr,
		SwitchReason:     switchReason,
		CandidateStats:            candStats,
		DebugNetemPreset:          debugNetemPreset,
		RelayDisabled:             relayDisabled,
		BytesSent:                 qStats.BytesSent,
		BytesReceived:             qStats.BytesReceived,
		HostUpdating:              hostUpdating,
		HostUpdatingReason:        hostUpdatingReason,
		PortForwardStatuses:       fwdStatuses,
		ReverseForwardUnsupported: revUnsupported,
		Error:                     errMsg,
	}
}

// SetPortForwardRules updates forward and reverse TCP port mappings live for this session.
func (s *ClientSession) SetPortForwardRules(rules []PortForwardRule) ([]PortForwardRuleStatus, error) {
	if s == nil || s.fwdHub == nil {
		return nil, errors.New("tunnel stopped")
	}
	if err := s.fwdHub.SetRules(rules); err != nil {
		return s.fwdHub.Statuses(), err
	}
	return s.fwdHub.Statuses(), nil
}

// PortForwardStatuses returns current runtime status for all configured port forward rules.
func (s *ClientSession) PortForwardStatuses() ([]PortForwardRuleStatus, bool) {
	if s == nil || s.fwdHub == nil {
		return nil, false
	}
	return s.fwdHub.Statuses(), s.fwdHub.ReverseForwardUnsupported()
}

// FileHub returns the session's bidirectional file transfer hub.
func (s *ClientSession) FileHub() *FileHub {
	if s == nil {
		return nil
	}
	return s.fileHub
}

// QUICConn returns the session's underlying active QUIC connection.
func (s *ClientSession) QUICConn() *quic.Conn {
	if s == nil {
		return nil
	}
	return s.qConn
}

func (s *ClientSession) acceptIncomingStreamsLoop(ctx context.Context) {
	if s == nil || s.qConn == nil {
		return
	}
	for {
		st, err := s.qConn.AcceptStream(ctx)
		if err != nil {
			return
		}
		go s.dispatchIncomingStream(st)
	}
}

func (s *ClientSession) dispatchIncomingStream(st *quic.Stream) {
	var hdr [1]byte
	if _, err := io.ReadFull(st, hdr[:]); err != nil {
		_ = st.Close()
		return
	}
	switch hdr[0] {
	case streamTypeForwardTCP:
		if s.fwdHub != nil {
			s.fwdHub.HandleIncomingStream(s, st)
			return
		}
	case streamTypeFileCtrl:
		if s.fileHub != nil {
			s.fileHub.HandleControlStream(st)
			return
		}
	case streamTypeFileData:
		if s.fileHub != nil {
			s.fileHub.HandleDataStream(st)
			return
		}
	}
	_ = st.Close()
}

func (s *ClientSession) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		if s.fwdHub != nil {
			if s.ownsFwdHub {
				s.fwdHub.Close()
			} else {
				s.fwdHub.DetachSession(s)
			}
		}
		if s.fileHub != nil {
			if s.ownsFileHub {
				s.fileHub.Close()
			} else {
				s.fileHub.DetachConn(s.qConn)
			}
		}
		if s.activeMux != nil {
			s.activeMux.SetNetem(NetemProfile{}, nil)
		}
		_ = s.tcpLn.Close()
		if s.streamTcpLn != nil {
			_ = s.streamTcpLn.Close()
		}
		_ = s.qConn.CloseWithError(0, "client closed")
		s.ds.close()
		if s.lanDS != nil {
			s.lanDS.close()
		}
	})
	return nil
}
