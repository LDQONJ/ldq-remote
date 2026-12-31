package tunnel

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/netip"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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
	PreferredRoute         string   // Optional route preference: "lan-v4" | "p2p-v6" | "p2p-v4" | "relay-v6" | "relay-v4" (or "kind|addr")
	PreferredAddr          string   // Optional exact remote endpoint ("ip:port" or "[ipv6]:port") when multiple servers share a route kind
	DirectHintAddrs        []string // Optional recently probed direct endpoints ("ip:port" or "[ipv6]:port") used to pre-open firewall pinholes before MsgJoin
	AllowRelayFallback     bool
	DisableAutoRelaySwitch bool // Disable runtime P2P -> Relay auto-failover during an active P2P session
	AggressivePunch        bool // Enable STUN NAT classification, port prediction, and multi-socket birthday-paradox punch + auto-coordination
	PunchStrength            string                                // Optional: "auto" (default) | "gentle" | "aggressive" (overrides AggressivePunch when set)
	PunchStrengthUpdatedAtMs int64                                 // Optional LWW timestamp (UnixMilli) for peer-synced punch capability
	OnPunchStrengthSynced    func(strength string, updatedAtMs int64) // Optional hook invoked when peer sends a newer punch capability
	IdlePrewarmMode        string   // Optional: "off" | "lan" (default) | "full"
	MeteredNetwork         bool     // True when running on cellular or metered Wi-Fi hotspot
	STUNProbeAddrs         []string // Optional override STUN servers; nil uses built-in defaults, empty non-nil disables external STUN
	BindIP                 string
	LanDiscoveryPort        int      // 0 = default 34881, -1 = disabled, >0 = custom UDP port
	OverlayHintIPs          []string // Optional cached peer overlay VPN IPs for zero-relay unicast discovery
	DisableOverlayDiscovery bool     // True disables overlay / mesh VPN socket binding & probing
	ListenAddr              string   // defaults to "127.0.0.1:0"
	StreamListenAddr      string // defaults to "127.0.0.1:0" (DirectStream local proxy)
	PunchTimeout          time.Duration
	DialTimeout           time.Duration // Optional per-candidate QUIC dial timeout override
	MaxTotalTimeout       time.Duration // Optional overall dial-phase deadline (never cancels established session)
	SkipUnreachableRelays bool          // Fail fast after Phase 1 when neither direct nor relay probes reply
	IdentityDir           string            // Directory storing persistent client_identity.json
	PeerFingerprint       string            // Optional pinned Windows host SHA-256 fingerprint (auto-discovered if empty)
	DeviceName            string            // Friendly client device name shared on host control-status display
	DeviceType            string            // Optional device type ("android" | "pc" | "tablet" | "mobile")
	PortForwardRules      []PortForwardRule // Initial bidirectional TCP port forwarding rules
	ForwardHub            *PortForwardHub   // Optional shared hub managed across hot route switches
	DeferForwardHubAttach bool              // When true with ForwardHub, caller calls AttachSession manually
	FileHub               *FileHub          // Optional shared bidirectional file transfer hub
	DeferFileHubAttach    bool              // When true with FileHub, caller attaches conn manually
	IdleStandby           bool              // Start in low-frequency standby mode (reduced keepalive/probe cadence)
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
	PeerHostOS       string               `json:"peerHostOs,omitempty"`
	PeerHeadless     bool                 `json:"peerHeadless,omitempty"`
	PeerScreenWidth  int                  `json:"peerScreenWidth,omitempty"`
	PeerScreenHeight int                  `json:"peerScreenHeight,omitempty"`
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
	SessionEndedReason        string                  `json:"sessionEndedReason,omitempty"` // "taken_over" | "kicked"
	SessionEndedBy            string                  `json:"sessionEndedBy,omitempty"`
	PortForwardStatuses       []PortForwardRuleStatus `json:"portForwardStatuses,omitempty"`
	ReverseForwardUnsupported bool                    `json:"reverseForwardUnsupported,omitempty"`
	OverlayIPs                []string                `json:"overlayIps,omitempty"`
	IdleStandby               bool                    `json:"idleStandby,omitempty"`
	PunchStrength             string                  `json:"punchStrength,omitempty"`
	PunchStrengthUpdatedAtMs  int64                   `json:"punchStrengthUpdatedAtMs,omitempty"`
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
	routeKey   string
	targetAddr *net.UDPAddr
	isDirect   bool
	sentAt     time.Time
}

type ClientSession struct {
	cfg            ClientConfig
	identity       *DeviceIdentity
	ds             *dualStackTransport
	lanDS          *dualStackTransport
	overlayPool    *overlayTransportPool
	wifiHint       AndroidWifiHint
	overlayIPsInit []string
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
	peerHostOS     string
	peerHeadless   bool
	peerScreenW    int
	peerScreenH    int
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
	sessionEndedReason string
	sessionEndedBy     string
	prevSent        uint64
	prevLost        uint64
	mediaCli        *p2pMediaClient
	closedMediaSent uint64
	closedMediaRecv uint64
	hostLossPct     float64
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
	p2pOnlySrvs       map[string]bool
	relaySiblings     map[string][]string
	relayDisabledSrvs map[string]bool
	relayEnabledSrvs  map[string]bool
	pendingProbes     map[int]pendingProbe
	probeSeqGen       int
	debugNetemPreset  string
	replay                 *ReplayGuard
	clientNAT              NATDetectionResult
	hostNAT                NATDetectionResult
	stunLocalAddrs         []string
	aggressiveNotifyCh     chan struct{}
	aggressiveUpgradeReady bool
	idleStandby            atomic.Bool
	metered                atomic.Bool
	peerEncV2              atomic.Bool
	punchStrength            atomic.Value
	punchStrengthUpdatedAtMs atomic.Int64
	idleNotifyCh           chan struct{}
	ctrlConns              map[net.Conn]struct{}
	closeOnce              sync.Once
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

func recordRelayCapabilityWithSiblings(
	disabledMap, enabledMap map[string]bool,
	siblings map[string][]string,
	remote *net.UDPAddr,
	relayDisabled bool,
) []string {
	recordRelayCapability(disabledMap, enabledMap, remote, relayDisabled)
	if !relayDisabled || len(siblings) == 0 {
		return nil
	}
	k := normUDPAddrKey(remote)
	if k == "" {
		return nil
	}
	var propagated []string
	for _, sib := range siblings[k] {
		sibKey := normAddrStringKey(sib)
		if sibKey == "" || sibKey == k || isAddrInBoolMap(sibKey, enabledMap) {
			continue
		}
		if disabledMap != nil && !disabledMap[sibKey] {
			disabledMap[sibKey] = true
			propagated = append(propagated, sibKey)
		}
	}
	return propagated
}

func isRelayEndpointDisabled(rawAddr string, disabledMap, p2pOnlyMap, enabledMap map[string]bool) bool {
	if isAddrInBoolMap(rawAddr, enabledMap) {
		return false
	}
	return isAddrInBoolMap(rawAddr, disabledMap) || isAddrInBoolMap(rawAddr, p2pOnlyMap)
}

func allRespondingRelaysDisabled(disabledMap, enabledMap map[string]bool) bool {
	return len(disabledMap) > 0 && len(enabledMap) == 0
}

func allConfiguredRelaysDisabled(
	srv4, srv6 []*net.UDPAddr,
	disabledMap, p2pOnlyMap, enabledMap map[string]bool,
) bool {
	if len(enabledMap) > 0 {
		return false
	}
	if len(disabledMap) > 0 {
		return true
	}
	if len(srv4)+len(srv6) == 0 || len(p2pOnlyMap) == 0 {
		return false
	}
	for _, a := range srv4 {
		if a != nil && !isRelayEndpointDisabled(a.String(), disabledMap, p2pOnlyMap, enabledMap) {
			return false
		}
	}
	for _, a := range srv6 {
		if a != nil && !isRelayEndpointDisabled(a.String(), disabledMap, p2pOnlyMap, enabledMap) {
			return false
		}
	}
	return true
}

func countDisabledSrvTargets(srvSet, disabledMap, p2pOnlyMap, enabledMap map[string]bool) int {
	n := 0
	for k := range srvSet {
		if isRelayEndpointDisabled(k, disabledMap, p2pOnlyMap, enabledMap) {
			n++
		}
	}
	return n
}

func isAddrInSlice(raw string, list []string) bool {
	for _, item := range list {
		if sameUDPAddrString(raw, item) {
			return true
		}
	}
	return false
}

func copyBoolMap(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func copyStringSliceMap(src map[string][]string) map[string][]string {
	out := make(map[string][]string, len(src))
	for k, v := range src {
		out[k] = append([]string(nil), v...)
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
	if cfg.STUNProbeAddrs == nil {
		cfg.STUNProbeAddrs = append([]string(nil), defaultSTUNProbeAddrs...)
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
	lanMonitorEnabled := strings.TrimSpace(cfg.Token) != "" && cfg.LanDiscoveryPort >= 0
	if lanMonitorEnabled && lanPort == 0 {
		if isLoopbackBindIP(cfg.BindIP) {
			lanMonitorEnabled = false
		} else {
			lanPort = LanPairDiscoveryPort
		}
	}
	lanDiscEnabled := cfg.Mode == ModeP2P && lanMonitorEnabled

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
	p2pOnlySrvs := make(map[string]bool)
	relaySiblings := make(map[string][]string)
	var resolveRelayErr error
	if len(effRelays) > 0 {
		resolvedRelays, rErr := resolveRelayServerEndpointsWithMeta(dialPhaseCtx, effRelays, 34880)
		srv4 = resolvedRelays.v4
		srv6 = resolvedRelays.v6
		initialRelayOrder = resolvedRelays.addrOrder
		srvSecrets = resolvedRelays.secretsByAddr
		initialRelayNames = resolvedRelays.namesByAddr
		p2pOnlySrvs = resolvedRelays.p2pOnlyByAddr
		relaySiblings = resolvedRelays.siblingAddrs
		if srvSecrets == nil {
			srvSecrets = make(map[string]string)
		}
		if initialRelayNames == nil {
			initialRelayNames = make(map[string]string)
		}
		if p2pOnlySrvs == nil {
			p2pOnlySrvs = make(map[string]bool)
		}
		if relaySiblings == nil {
			relaySiblings = make(map[string][]string)
		}
		resolveRelayErr = rErr
	}
	if initialRelayOrder == nil {
		initialRelayOrder = make(map[string]int)
	}

	replay := NewReplayGuard()
	expectedHostFP := NormalizeFingerprint(cfg.PeerFingerprint)
	lanDS, wifiHint := newAndroidWifiCompanionTransport(cfg.BindIP, true, true)
	overlayPool, overlaySnap := newOverlayTransportPool(cfg.BindIP, cfg.DisableOverlayDiscovery)
	overlayDiscEnabled := strings.TrimSpace(cfg.Token) != "" && cfg.LanDiscoveryPort >= 0 && overlayPool.hasAny()
	overlayDiscPort := lanPort
	if overlayDiscPort <= 0 {
		overlayDiscPort = LanPairDiscoveryPort
	}
	var overlayPlan OverlayDiscoveryPlan
	if overlayDiscEnabled {
		overlayPlan = BuildOverlayDiscoveryPlan(overlaySnap, cfg.OverlayHintIPs, false)
	}

	if cfg.Mode == ModeP2P && expectedHostFP != "" && !isRelayRoute(strings.TrimSpace(cfg.PreferredRoute)) {
		if preConn, preRemote, preRtt, ok := takePrePunchedSocket(cfg.Room, expectedHostFP, strings.TrimSpace(cfg.PreferredAddr)); ok {
			preDS, preErr := newDualStackTransport(cfg.BindIP, false, true)
			if preErr != nil {
				preDS = &dualStackTransport{}
			}
			preDS.replaceV4Conn(ctx, preConn, nil)
			var preVerifiedFP string
			fastDialDur := 2200 * time.Millisecond
			if cfg.DialTimeout > 0 && cfg.DialTimeout < fastDialDur {
				fastDialDur = cfg.DialTimeout
			}
			fastDialCtx, fastDialCancel := context.WithTimeout(dialPhaseCtx, fastDialDur)
			qc, qMux, qErr := dialQUICWithALPNFallback(fastDialCtx, preDS, preRemote, identity, expectedHostFP, func(fp string) {
				preVerifiedFP = fp
			}, quicConfigForClient(cfg.IdleStandby), false)
			fastDialCancel()
			if qErr == nil {
				if preVerifiedFP == "" {
					if fp, fpErr := extractPeerCertFingerprint(qc); fpErr == nil {
						preVerifiedFP = fp
					}
				}
				if authErr := verifyMutualAuthOverQUIC(dialPhaseCtx, qc, cfg.Token, identity.Fingerprint, preVerifiedFP); authErr == nil {
					peerMeta := sendClientMetadataOverQUIC(dialPhaseCtx, qc, cfg.DeviceName, cfg.DeviceType)
					if sess, sErr := finishPrePunchedSession(
						ctx, cancel, cfg, identity, preDS, lanDS, wifiHint, qMux, qc, preRemote, preRtt,
						expectedHostFP, preVerifiedFP, peerMeta, splitServerSpecs(cfg.ServerAddr), effRelays, srv4, srv6, srvSecrets,
						initialRelayOrder, initialRelayNames, p2pOnlySrvs, relaySiblings, replay,
					); sErr == nil {
						log.Printf("[client] ⚡ 复用后台强力 P2P 预打洞通道秒连成功 (%s, RTT=%.1fms)", preRemote.String(), preRtt)
						return sess, nil
					}
				}
				_ = qc.CloseWithError(1, "pre-punched auth failed")
			}
			preDS.close()
		}
	}

	if len(effRelays) == 0 {
		if !lanDiscEnabled {
			cancel()
			if lanDS != nil {
				lanDS.close()
			}
			if overlayPool != nil {
				overlayPool.close()
			}
			return nil, fmt.Errorf("未配置中转服务器地址")
		}
		log.Printf("[client] 未配置中转服务器地址，优先尝试局域网无中转直连发现 (room=%s)", cfg.Room)
	} else if resolveRelayErr != nil {
		if !lanDiscEnabled {
			cancel()
			if lanDS != nil {
				lanDS.close()
			}
			if overlayPool != nil {
				overlayPool.close()
			}
			return nil, fmt.Errorf("解析中转服务器地址失败: %w", resolveRelayErr)
		}
		log.Printf("[client] ⚠️ 暂无法解析中转服务器 %q (%v)，先尝试局域网无中转直连 (room=%s)", cfg.ServerAddr, resolveRelayErr, cfg.Room)
	}

	ds, err := newDualStackTransport(cfg.BindIP, true, true)
	if err != nil {
		cancel()
		if lanDS != nil {
			lanDS.close()
		}
		if overlayPool != nil {
			overlayPool.close()
		}
		return nil, fmt.Errorf("创建本地 UDP Socket 失败: %w", err)
	}

	var overlayBgCancel context.CancelFunc
	var overlayBgWg sync.WaitGroup
	cleanupOnErr := func() {
		if overlayBgCancel != nil {
			overlayBgCancel()
		}
		cancel()
		overlayBgWg.Wait()
		ds.close()
		if lanDS != nil {
			lanDS.close()
		}
		if overlayPool != nil {
			overlayPool.close()
		}
	}

	var (
		sigMu                sync.Mutex
		srvSet               = make(map[string]bool)
		relayDisabledSrvs    = make(map[string]bool)
		relayEnabledSrvs     = make(map[string]bool)
		observedByFam        = make(map[string]string)
		peerPubByFam         = make(map[string]string)
		signaledHostFP       string
		hostNAT              NATDetectionResult
		hostNatCh            = make(chan struct{}, 4)
		clientStunAddrs      []string
		lanDiscovered        bool
		lanSeqGen            = 9000
		natProbeSeqGen       = 70000
		natProbeSecrets      = make(map[string]string)
		natObsByTarget       = make(map[string]*net.UDPAddr)
		natProbeTargets      []*net.UDPAddr
		natProbeTargetSeen   = make(map[string]bool)
		natObsCh             = make(chan struct{}, 8)
		rawCandidates        []CandidateEndpoint
		seenCands            = make(map[string]bool)
		directPunched        = make(map[string]*net.UDPAddr)
		probeInFlight        = make(map[int]pendingProbe)
		probeResults         = make(map[string][]float64)
		directSentCounts     = make(map[string]int)
		altPongProbed        = make(map[string]bool)
		earlyDirectPunched   = make(map[string]bool)
		v6FirstProbeAt       time.Time
		altProbeSeq          = 900000
		localV6Prefixes      = collectLocalIPv6Prefixes()
		peerInfoCh           = make(chan struct{}, 4)
		punchReadyCh         = make(chan struct{}, 8)
		localAddrs           = collectCombinedLocalAddrsWithOverlay(ds, lanDS, overlayPool)
		discoveredOvIPs      []string
	)
	lanSendDS := ds
	if lanDS.hasV4() {
		lanSendDS = lanDS
	}
	var lanTargets []*net.UDPAddr
	if lanMonitorEnabled && lanSendDS.hasV4() {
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

	type preparedDirectPing struct {
		dst  *net.UDPAddr
		kind string
		ping ControlPacket
		rk   string
	}
	var peerEncV2 atomic.Bool
	var peerLegacyFallbackSent atomic.Bool
	queueDirectPingLocked := func(dst *net.UDPAddr, kind string, now time.Time) (preparedDirectPing, bool) {
		if dst == nil || kind == "" || isRelayRoute(kind) {
			return preparedDirectPing{}, false
		}
		if tr, _, _ := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, dst, kind, wifiHint).forAddr(dst); tr == nil {
			return preparedDirectPing{}, false
		}
		altProbeSeq++
		seq := altProbeSeq
		rk := routeKey(kind, dst.String())
		ping := ControlPacket{
			Type:       MsgPunchPing,
			Room:       cfg.Room,
			Role:       "client",
			Mode:       ModeP2P,
			ProbeRoute: kind,
			CertFP:     identity.Fingerprint,
			Seq:        seq,
			SentNs:     now.UnixNano(),
		}
		probeInFlight[seq] = pendingProbe{
			routeKey:   rk,
			targetAddr: copyUDPAddr(dst),
			isDirect:   true,
			sentAt:     now,
		}
		return preparedDirectPing{
			dst:  copyUDPAddr(dst),
			kind: kind,
			ping: ping,
			rk:   rk,
		}, true
	}
	sendPreparedDirectPing := func(p preparedDirectPing) bool {
		if p.dst == nil {
			return false
		}
		tr := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, p.dst, p.kind, wifiHint)
		raw, eErr := encodePunchPacketCompat(p.ping, "ldq-punch", cfg.Token, true)
		if eErr != nil {
			return false
		}
		if wErr := tr.writeRaw(raw, p.dst); wErr == nil {
			sigMu.Lock()
			directSentCounts[p.rk]++
			if !isRelayRoute(p.kind) && p.dst.IP != nil && p.dst.IP.To4() == nil && v6FirstProbeAt.IsZero() {
				v6FirstProbeAt = time.Now()
			}
			sigMu.Unlock()
			return true
		}
		return false
	}

	handleClientPacket := func(raw []byte, udpRemote *net.UDPAddr, fam string) {
		isLegacyCtrl := isControlPacket(raw)
		isCandEnc := !isLegacyCtrl && isCandidateEncryptedPunchPacket(raw)
		if !isLegacyCtrl && !isCandEnc {
			return
		}
		var pkt ControlPacket
		isEncPunch := false
		if isCandEnc {
			p, encOK := decodeEncryptedPunchPacket(raw, cfg.Room, "ldq-punch", cfg.Token)
			if !encOK {
				return
			}
			pkt = p
			isEncPunch = true
		} else {
			var decErr error
			pkt, decErr = decodeControlPacket(raw)
			if decErr != nil || pkt.Room != cfg.Room {
				return
			}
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

			sessMu.RLock()
			dialPhaseActive := activeSess == nil
			sessMu.RUnlock()
			var earlyPings []preparedDirectPing
			sigMu.Lock()
			recordRelayCapabilityWithSiblings(relayDisabledSrvs, relayEnabledSrvs, relaySiblings, udpRemote, pkt.RelayDisabled)
			if hasWireCap(pkt.WireCaps, wireCapEncPunchV2) {
				peerEncV2.Store(true)
			}
			if pkt.Observed != "" {
				observedByFam[fam] = pkt.Observed
				if fam != "v6" {
					if ua, uErr := net.ResolveUDPAddr("udp4", pkt.Observed); uErr == nil {
						if nu := normalizeUDPAddr(ua); nu != nil {
							natObsByTarget[normUDPAddrKey(udpRemote)] = nu
							select {
							case natObsCh <- struct{}{}:
							default:
							}
						}
					}
				}
			}
			if pkt.PeerFP != "" {
				signaledHostFP = NormalizeFingerprint(pkt.PeerFP)
			}
			for _, rawLocal := range pkt.LocalAddrs {
				if ua, uErr := net.ResolveUDPAddr("udp", rawLocal); uErr == nil {
					if nu := normalizeUDPAddr(ua); nu != nil {
						if addrFamily(nu) == "v4" && isPublicRoutableIPv4(nu.IP) {
							mergeCandidateAddr(&rawCandidates, seenCands, RouteP2PV4, nu.String())
						} else if overlaySnap.IsOverlayIP(nu.IP) || isCGNATRFC6598(nu.IP) || isTailscaleULA(nu.IP) {
							kind := classifyDirectCandidateKindWithSnapshot(RouteOverlayV4, nu, localV6Prefixes, overlaySnap)
							mergeCandidateAddr(&rawCandidates, seenCands, kind, nu.String())
							discoveredOvIPs = append(discoveredOvIPs, nu.IP.String())
						}
					}
				}
			}
			if pkt.PeerPublic != "" {
				peerPubByFam[fam] = pkt.PeerPublic
				guessKind := RouteP2PV4
				if u, uErr := net.ResolveUDPAddr("udp", pkt.PeerPublic); uErr == nil {
					guessKind = classifyDirectCandidateKindWithSnapshot(RouteP2PV4, normalizeUDPAddr(u), localV6Prefixes, overlaySnap)
				}
				mergeCandidateAddr(&rawCandidates, seenCands, guessKind, pkt.PeerPublic)
			}
			for _, c := range pkt.Candidates {
				kind := c.Kind
				if !isRelayRoute(kind) {
					if u, uErr := net.ResolveUDPAddr("udp", c.Addr); uErr == nil {
						kind = classifyDirectCandidateKindWithSnapshot(c.Kind, normalizeUDPAddr(u), localV6Prefixes, overlaySnap)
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
			if dialPhaseActive && cfg.Mode == ModeP2P && !isRelayRoute(strings.TrimSpace(cfg.PreferredRoute)) {
				for _, c := range rawCandidates {
					if isRelayRoute(c.Kind) {
						continue
					}
					ek := c.Kind + "|" + c.Addr
					if earlyDirectPunched[ek] || len(earlyDirectPunched) >= 32 {
						continue
					}
					ua, uErr := net.ResolveUDPAddr("udp", c.Addr)
					if uErr != nil {
						continue
					}
					nu := normalizeUDPAddr(ua)
					if nu == nil {
						continue
					}
					earlyDirectPunched[ek] = true
					if pp, ok := queueDirectPingLocked(nu, c.Kind, time.Now()); ok {
						earlyPings = append(earlyPings, pp)
					}
				}
			}
			sigMu.Unlock()
			for _, pp := range earlyPings {
				sendPreparedDirectPing(pp)
			}

			// Notify active RouteMonitor & capability state if peer/server replied mid-session
			sessMu.RLock()
			s := activeSess
			sessMu.RUnlock()
			if s != nil {
				s.recordServerRelayCapability(udpRemote, pkt.RelayDisabled)
				extraCands := make([]CandidateEndpoint, 0, len(pkt.Candidates)+len(pkt.LocalAddrs))
				extraCands = append(extraCands, pkt.Candidates...)
				for _, l := range pkt.LocalAddrs {
					if ua, err := net.ResolveUDPAddr("udp4", l); err == nil {
						if nu := normalizeUDPAddr(ua); nu != nil && isPublicRoutableIPv4(nu.IP) {
							extraCands = append(extraCands, CandidateEndpoint{Kind: RouteP2PV4, Addr: nu.String()})
						}
					}
				}
				s.ingestPeerCandidates(extraCands, pkt.PeerPublic)
			}

		case MsgPunchCoord:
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
			if expectedHostFP != "" && NormalizeFingerprint(pkt.CertFP) != expectedHostFP {
				return
			}
			if !VerifyPunchCoordPacket(&pkt, cfg.Token) {
				return
			}
			if pkt.PunchPlan != nil && pkt.PunchPlan.Action == "host_nat" &&
				pkt.PunchPlan.ClientNat != "" && pkt.PunchPlan.ClientNat != NATUnknown {
				det := NATDetectionResult{
					Kind:          pkt.PunchPlan.ClientNat,
					PublicIP:      pkt.PunchPlan.PublicIP,
					BasePort:      pkt.PunchPlan.BasePort,
					StepDir:       pkt.PunchPlan.StepDir,
					ObservedAddrs: collectDistinctPublicEndpointStrings(pkt.LocalAddrs, 8),
				}
				var coordPings []preparedDirectPing
				sessMu.RLock()
				s := activeSess
				sessMu.RUnlock()
				dialPhaseActive := s == nil

				sigMu.Lock()
				hostNAT = det
				ingestAddr := func(kind, raw string) {
					ua, uErr := net.ResolveUDPAddr("udp", strings.TrimSpace(raw))
					if uErr != nil {
						return
					}
					nu := normalizeUDPAddr(ua)
					if nu == nil || nu.Port <= 0 {
						return
					}
					effKind := kind
					if effKind == "" || !isRelayRoute(effKind) {
						effKind = classifyDirectCandidateKindWithSnapshot(RouteP2PV4, nu, localV6Prefixes, overlaySnap)
					}
					mergeCandidateAddr(&rawCandidates, seenCands, effKind, nu.String())
					if dialPhaseActive && cfg.Mode == ModeP2P && !isRelayRoute(strings.TrimSpace(cfg.PreferredRoute)) {
						ek := effKind + "|" + nu.String()
						if !earlyDirectPunched[ek] && len(earlyDirectPunched) < 40 {
							earlyDirectPunched[ek] = true
							if pp, ok := queueDirectPingLocked(nu, effKind, time.Now()); ok {
								coordPings = append(coordPings, pp)
							}
						}
					}
				}
				for _, l := range pkt.LocalAddrs {
					ingestAddr(RouteP2PV4, l)
				}
				for _, c := range pkt.Candidates {
					if !isRelayRoute(c.Kind) {
						ingestAddr(c.Kind, c.Addr)
					}
				}
				sigMu.Unlock()
				for _, pp := range coordPings {
					sendPreparedDirectPing(pp)
				}
				select {
				case hostNatCh <- struct{}{}:
				default:
				}
				if s != nil {
					s.mu.Lock()
					s.hostNAT = det
					s.mu.Unlock()
					allSessCands := append([]CandidateEndpoint(nil), pkt.Candidates...)
					for _, l := range pkt.LocalAddrs {
						if l != "" {
							allSessCands = append(allSessCands, CandidateEndpoint{Kind: RouteP2PV4, Addr: l})
						}
					}
					s.ingestPeerCandidates(allSessCands, "")
				}
			}

		case MsgNatProbeResp:
			srcKey := normUDPAddrKey(udpRemote)
			srcSecret, knownSrv := secretForServer(udpRemote)
			if !knownSrv {
				sigMu.Lock()
				sec, ok := natProbeSecrets[srcKey]
				sigMu.Unlock()
				if !ok {
					return
				}
				srcSecret = sec
			}
			if srcSecret != "" && !VerifyControlHMAC(&pkt, "ldq-server", srcSecret) {
				return
			}
			if replay.CheckAndRecord("natp:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			var followUpTargets []*net.UDPAddr
			var followUpSec string
			sigMu.Lock()
			if fam != "v6" && pkt.Observed != "" {
				if ua, uErr := net.ResolveUDPAddr("udp4", pkt.Observed); uErr == nil {
					if nu := normalizeUDPAddr(ua); nu != nil {
						natObsByTarget[srcKey] = nu
						select {
						case natObsCh <- struct{}{}:
						default:
						}
					}
				}
			}
			for _, spec := range pkt.ServerAddrs {
				if pa := resolveNATProbeAddrSpec(spec, udpRemote); pa != nil {
					pk := pa.String()
					if !natProbeTargetSeen[pk] {
						natProbeTargetSeen[pk] = true
						natProbeSecrets[pk] = srcSecret
						followUpSec = srcSecret
						natProbeTargets = append(natProbeTargets, pa)
						followUpTargets = append(followUpTargets, pa)
					}
				}
			}
			sigMu.Unlock()
			for _, ft := range followUpTargets {
				sigMu.Lock()
				natProbeSeqGen++
				pSeq := natProbeSeqGen
				sigMu.Unlock()
				probe := ControlPacket{
					Type:   MsgNatProbe,
					Room:   cfg.Room,
					Role:   "client",
					CertFP: identity.Fingerprint,
					Seq:    pSeq,
					SentNs: time.Now().UnixNano(),
				}
				if followUpSec != "" {
					SignControlPacket(&probe, "ldq-server", followUpSec)
				} else {
					probe.Timestamp = time.Now().UnixMilli()
					probe.Nonce = NewNonceHex()
				}
				_ = ds.writeControl(probe, ft)
			}

		case MsgLanHostOffer:
			if !lanMonitorEnabled && !overlayDiscEnabled {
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
							Kind: classifyDirectCandidateKindWithSnapshot("", nu, localV6Prefixes, overlaySnap),
							Addr: nu.String(),
						})
					}
				}
			}
			if len(lanCands) == 0 {
				return
			}
			normOfferRemote := normalizeUDPAddr(udpRemote)
			sigMu.Lock()
			if signaledHostFP == "" {
				signaledHostFP = offerFP
			}
			for _, c := range lanCands {
				mergeCandidateAddr(&rawCandidates, seenCands, c.Kind, c.Addr)
				if isOverlayRoute(c.Kind) {
					hostPart, _ := splitHostPortOrIP(c.Addr, 0)
					if hostPart != "" {
						discoveredOvIPs = append(discoveredOvIPs, hostPart)
					}
				}
			}
			if normOfferRemote != nil && (overlaySnap.IsOverlayIP(normOfferRemote.IP) || isCGNATRFC6598(normOfferRemote.IP) || isTailscaleULA(normOfferRemote.IP)) {
				RecordOverlayActivePeer(normOfferRemote.IP)
				discoveredOvIPs = append(discoveredOvIPs, normOfferRemote.IP.String())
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
			scope := "punch:" + ipKeyFromAddr(udpRemote)
			if pkt.AggressivePunch && pkt.PunchID != "" {
				if pid := sanitizePunchID(pkt.PunchID); pid != "" {
					scope = "apunch:" + ipKeyFromAddr(udpRemote) + ":" + pid
				}
			}
			if replay.CheckAndRecord(scope, pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if !isEncPunch && !VerifyControlHMAC(&pkt, "ldq-punch", cfg.Token) {
				return
			}
			if expectedHostFP != "" && NormalizeFingerprint(pkt.CertFP) != expectedHostFP {
				return
			}
			if isEncPunch || hasWireCap(pkt.WireCaps, wireCapEncPunchV2) {
				peerEncV2.Store(true)
			}
			now := time.Now()

			sessMu.RLock()
			s := activeSess
			sessMu.RUnlock()
			if s != nil && pkt.Type == MsgPunchPong {
				if isEncPunch {
					s.peerEncV2.Store(true)
				}
				s.handleMonitorPong(pkt, now)
				return
			}

			normRemote := normalizeUDPAddr(udpRemote)
			var confirmPing *preparedDirectPing

			sigMu.Lock()
			knownSrv := isKnownServerLocked(udpRemote)
			if !knownSrv && normRemote != nil {
				directPunched[normRemote.String()] = copyUDPAddr(normRemote)
				select {
				case punchReadyCh <- struct{}{}:
				default:
				}
			}
			if pkt.Type == MsgPunchPong {
				if pend, ok := probeInFlight[pkt.Seq]; ok {
					delete(probeInFlight, pkt.Seq)
					rtt := float64(now.Sub(pend.sentAt).Microseconds()) / 1000.0
					if pkt.SentNs > 0 {
						nsRtt := float64(now.UnixNano()-pkt.SentNs) / 1e6
						if nsRtt > 0 && nsRtt < 10000 {
							rtt = nsRtt
						}
					}
					if !pend.isDirect || pend.targetAddr == nil || normRemote == nil || sameUDPAddr(pend.targetAddr, normRemote) {
						probeResults[pend.routeKey] = append(probeResults[pend.routeKey], rtt)
					} else if !knownSrv {
						// Responder replied from a different IP/port than probed (e.g. dual-IPv6 [::] source
						// mismatch or NAT port remap). Do not credit the unconfirmed target tuple; send
						// an immediate confirmation ping directly to the actual responder tuple instead.
						respKind := classifyObservedDirectKindWithSnapshot(normRemote, localV6Prefixes, overlaySnap)
						respKey := routeKey(respKind, normRemote.String())
						if !altPongProbed[respKey] && len(altPongProbed) < 16 {
							altPongProbed[respKey] = true
							if pp, ok := queueDirectPingLocked(normRemote, respKind, now); ok {
								confirmPing = &pp
							}
						}
					}
				}
			}
			sigMu.Unlock()

			if confirmPing != nil {
				sendPreparedDirectPing(*confirmPing)
			}

			if pkt.Type == MsgPunchPing && !knownSrv {
				pong := ControlPacket{
					Type:            MsgPunchPong,
					Room:            cfg.Room,
					Role:            "client",
					Mode:            ModeP2P,
					ProbeRoute:      pkt.ProbeRoute,
					CertFP:          identity.Fingerprint,
					Seq:             pkt.Seq,
					SentNs:          pkt.SentNs,
					AggressivePunch: pkt.AggressivePunch,
					PunchID:         pkt.PunchID,
				}
				if rawPong, eErr := encodePunchPacketCompat(pong, "ldq-punch", cfg.Token, isEncPunch || peerEncV2.Load()); eErr == nil {
					if dst := normalizeUDPAddr(udpRemote); dst != nil {
						_ = selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, dst, "", wifiHint).writeRaw(rawPong, dst)
					}
				}
			}
		}
	}
	ds.startControlLoops(ctx, handleClientPacket)
	if lanDS != nil {
		lanDS.startControlLoops(ctx, handleClientPacket)
	}
	if overlayPool != nil {
		overlayPool.startControlLoops(ctx, handleClientPacket)
	}

	sendJoinTo := func(mode string, targets []*net.UDPAddr) {
		curLocalAddrs := collectCombinedLocalAddrsWithOverlay(ds, lanDS, overlayPool)
		if len(curLocalAddrs) == 0 {
			curLocalAddrs = localAddrs
		}
		sigMu.Lock()
		stunSnapshot := append([]string(nil), clientStunAddrs...)
		sigMu.Unlock()
		if len(stunSnapshot) > 0 {
			seenJ := make(map[string]bool, len(stunSnapshot)+len(curLocalAddrs))
			merged := make([]string, 0, len(stunSnapshot)+len(curLocalAddrs))
			for _, s := range stunSnapshot {
				if s != "" && !seenJ[s] {
					seenJ[s] = true
					merged = append(merged, s)
				}
			}
			for _, a := range curLocalAddrs {
				if a != "" && !seenJ[a] {
					seenJ[a] = true
					merged = append(merged, a)
				}
			}
			curLocalAddrs = merged
		}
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
				LocalAddrs: curLocalAddrs,
				WireCaps:   currentWireCaps,
			}
			sec, _ := secretForServer(sa)
			signServerControlPacket(&pkt, sec)
			_ = ds.writeControl(pkt, sa)
		}
	}

	sendNatProbes := func() {
		if !cfg.AggressivePunch || cfg.Mode != ModeP2P || !ds.hasV4() {
			return
		}
		sigMu.Lock()
		targets := append([]*net.UDPAddr(nil), srv4...)
		targets = append(targets, natProbeTargets...)
		sigMu.Unlock()
		for _, sa := range targets {
			if sa == nil {
				continue
			}
			sec, _ := secretForServer(sa)
			sigMu.Lock()
			k := sa.String()
			natProbeSecrets[k] = sec
			natProbeTargetSeen[k] = true
			natProbeSeqGen++
			seq := natProbeSeqGen
			sigMu.Unlock()
			pkt := ControlPacket{
				Type:   MsgNatProbe,
				Room:   cfg.Room,
				Role:   "client",
				CertFP: identity.Fingerprint,
				Seq:    seq,
				SentNs: time.Now().UnixNano(),
			}
			if sec != "" {
				SignControlPacket(&pkt, "ldq-server", sec)
			} else {
				pkt.Timestamp = time.Now().UnixMilli()
				pkt.Nonce = NewNonceHex()
			}
			_ = ds.writeControl(pkt, sa)
		}
	}

	sentJoin := make(map[string]bool)
	sendJoinAll := func(mode string, onlyUnsent bool) int {
		sigMu.Lock()
		allSrv := make([]*net.UDPAddr, 0, len(srv4)+len(srv6))
		if ds.hasV4() {
			for _, a := range srv4 {
				if a != nil && (!onlyUnsent || !sentJoin[a.String()]) {
					sentJoin[a.String()] = true
					allSrv = append(allSrv, a)
				}
			}
		}
		if ds.hasV6() {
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

	var overlayBgOnce sync.Once
	sendLanDiscover := func() {
		sigMu.Lock()
		alreadyDiscovered := lanDiscovered
		lanSeqGen++
		seq := lanSeqGen
		sigMu.Unlock()
		if alreadyDiscovered {
			return
		}
		if lanMonitorEnabled && lanSendDS.hasV4() && len(lanTargets) > 0 {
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
		if overlayDiscEnabled {
			sendOvIP := func(addr netip.Addr) bool {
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
				return sendOverlayControlPacketToAddr(overlayPool, ds, overlaySnap, addr, overlayDiscPort, pkt)
			}
			for _, addr := range overlayPlan.Tier0Hints {
				sendOvIP(addr)
			}
			for _, addr := range overlayPlan.Tier1Precise {
				sendOvIP(addr)
			}
			overlayBgOnce.Do(func() {
				var bgCtx context.Context
				bgCtx, overlayBgCancel = context.WithCancel(dialPhaseCtx)
				overlayBgWg.Add(1)
				go func() {
					defer overlayBgWg.Done()
					t := time.NewTimer(55 * time.Millisecond)
					defer t.Stop()
					select {
					case <-bgCtx.Done():
						return
					case <-t.C:
					}
					sigMu.Lock()
					doneNow := lanDiscovered
					sigMu.Unlock()
					if doneNow {
						return
					}
					tier2IPs := ResolveDesktopOverlayProviderIPs(bgCtx, overlaySnap, overlayPlan.SelfIPs)
					for _, ip := range tier2IPs {
						if bgCtx.Err() != nil {
							return
						}
						sigMu.Lock()
						doneNow = lanDiscovered
						sigMu.Unlock()
						if doneNow {
							return
						}
						sendOvIP(ip)
					}
					if len(srv4)+len(srv6) > 0 {
						t2 := time.NewTimer(160 * time.Millisecond)
						select {
						case <-bgCtx.Done():
							t2.Stop()
							return
						case <-t2.C:
						}
					}
					for _, sub := range overlayPlan.Tier3Subnets {
						if bgCtx.Err() != nil {
							return
						}
						hosts := GeneratePrioritizedSubnetHosts(sub, overlayPlan.SelfIPs)
						RunPacedOverlayUnicast(bgCtx, hosts, overlayDiscPort, func(ua *net.UDPAddr) bool {
							sigMu.Lock()
							doneNow = lanDiscovered
							sigMu.Unlock()
							if doneNow || ua == nil || ua.IP == nil {
								return false
							}
							if a, ok := netIPToNetipAddr(ua.IP); ok {
								sendOvIP(a)
							}
							return true
						})
					}
				}()
			})
		}
	}

	// Pre-open stateful firewall IPv6/direct pinholes for known literal direct hints BEFORE MsgJoin,
	// so host launchHostPunchBurst cannot beat client outbound traffic and poison the IPv6 4-tuple.
	if cfg.Mode == ModeP2P && !isRelayRoute(strings.TrimSpace(cfg.PreferredRoute)) {
		hintSpecs := make([]string, 0, len(cfg.DirectHintAddrs)+1)
		hintSpecs = append(hintSpecs, cfg.DirectHintAddrs...)
		if pref := strings.TrimSpace(cfg.PreferredAddr); pref != "" {
			hintSpecs = append(hintSpecs, pref)
		}
		var hintPings []preparedDirectPing
		hintNow := time.Now()
		sigMu.Lock()
		for _, spec := range hintSpecs {
			clean := strings.TrimSpace(spec)
			if clean == "" {
				continue
			}
			hostStr, portStr, sErr := net.SplitHostPort(clean)
			if sErr != nil || net.ParseIP(hostStr) == nil {
				continue
			}
			ua, rErr := net.ResolveUDPAddr("udp", net.JoinHostPort(hostStr, portStr))
			if rErr != nil {
				continue
			}
			nu := normalizeUDPAddr(ua)
			if nu == nil {
				continue
			}
			kind := classifyObservedDirectKindWithSnapshot(nu, localV6Prefixes, overlaySnap)
			if nu.IP.To4() != nil || isRelayRoute(kind) {
				continue
			}
			ek := kind + "|" + nu.String()
			if earlyDirectPunched[ek] {
				continue
			}
			earlyDirectPunched[ek] = true
			if pp, ok := queueDirectPingLocked(nu, kind, hintNow); ok {
				hintPings = append(hintPings, pp)
			}
		}
		sigMu.Unlock()
		sentV6Hint := false
		for _, pp := range hintPings {
			if sendPreparedDirectPing(pp) && pp.dst != nil && pp.dst.IP.To4() == nil {
				sentV6Hint = true
			}
		}
		if sentV6Hint {
			time.Sleep(15 * time.Millisecond)
		}
	}

	joinDeadline := time.Now().Add(4 * time.Second)
	if len(srv4)+len(srv6) == 0 && (lanDiscEnabled || overlayDiscEnabled) {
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
	sigMu.Lock()
	srv4Init := append([]*net.UDPAddr(nil), srv4...)
	sigMu.Unlock()
	// STUN probing is strictly deferred until Phase 1 direct punching actually fails
	// and aggressive hole punching is both enabled and allowed by policy.
	_ = srv4Init
	for time.Now().Before(joinDeadline) {
		sendJoinAll(cfg.Mode, false)
		sendLanDiscover()
		select {
		case <-peerInfoCh:
			sigMu.Lock()
			gotLanOnly := lanDiscovered && len(observedByFam) == 0
			hasRelayTargets := len(srv4)+len(srv6) > 0
			sigMu.Unlock()
			if gotLanOnly && cfg.Mode == ModeP2P {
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
			if sendJoinAll(cfg.Mode, true) > 0 || (len(srv4) > 0 && len(srv6) > 0 && ds.hasV4() && ds.hasV6()) {
				select {
				case <-time.After(180 * time.Millisecond):
				case <-dialPhaseCtx.Done():
					cleanupOnErr()
					return nil, dialPhaseCtx.Err()
				}
			}
			if cfg.Mode == ModeRelay || isRelayRoute(cfg.PreferredRoute) {
				sigMu.Lock()
				needWaitOtherRelays := len(relayDisabledSrvs) > 0 && len(relayEnabledSrvs) == 0 && countDisabledSrvTargets(srvSet, relayDisabledSrvs, p2pOnlySrvs, relayEnabledSrvs) < len(srvSet)
				sigMu.Unlock()
				if needWaitOtherRelays {
					waitRel := time.NewTimer(320 * time.Millisecond)
				waitRelLoop:
					for {
						sigMu.Lock()
						doneRel := len(relayEnabledSrvs) > 0 || countDisabledSrvTargets(srvSet, relayDisabledSrvs, p2pOnlySrvs, relayEnabledSrvs) >= len(srvSet)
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
	if overlayBgCancel != nil {
		overlayBgCancel()
	}
	overlayBgWg.Wait()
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
			return nil, fmt.Errorf("未在局域网发现设备 (房间 [%s])，请确认双方设备处于同一局域网并已完成配对", cfg.Room)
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
	prewarmLanOnly := cfg.IdleStandby && !isExplicitRelayReq && NormalizeIdlePrewarmMode(cfg.IdlePrewarmMode) == IdlePrewarmLan
	allowRelayDial := !prewarmLanOnly && (isExplicitRelayReq || (cfg.AllowRelayFallback && !cfg.DisableAutoRelaySwitch))
	if isExplicitRelayReq {
		if prefAddrCheck != "" {
			if isRelayEndpointDisabled(prefAddrCheck, relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) {
				cleanupOnErr()
				return nil, errors.New(ErrRelayDisabledByServer)
			}
		} else if allConfiguredRelaysDisabled(sigSrv4, sigSrv6, relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) {
			cleanupOnErr()
			return nil, errors.New(ErrRelayDisabledByServer)
		}
	}

	if curObserved == "" && curLanDiscovered {
		curObserved = "lan-direct"
	}
	if len(candsSnapshot) == 0 && curPeerPub == "" {
		cleanupOnErr()
		return nil, fmt.Errorf("未找到在线的被控设备 (房间 [%s])，请确认被控端已启动远控服务", cfg.Room)
	}

	// Enforce strict host fingerprint pinning if either profile already pinned one OR both expected & signaled conflict.
	pinFP := expectedHostFP
	if pinFP != "" && curSignaledHostFP != "" && pinFP != curSignaledHostFP {
		cleanupOnErr()
		return nil, fmt.Errorf("房间主机证书指纹不匹配 (本地锁定 %s, 服务端返回 %s)",
			ShortFingerprint(pinFP), ShortFingerprint(curSignaledHostFP))
	}

	var verifiedHostFP string
	_ = verifiedHostFP

	// Assemble unified runnable candidate list (direct + relay) filtered by local stack capability.
	var candidates []probedRoute
	candSeen := make(map[string]bool)
	addCand := func(kind string, addr *net.UDPAddr) {
		if addr == nil {
			return
		}
		if prewarmLanOnly && !isLanRoute(kind) && !isOverlayRoute(kind) {
			return
		}
		if tr, _, _ := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, addr, kind, wifiHint).forAddr(addr); tr == nil {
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
	var disabledRelays []CandidateEndpoint
	disabledSeen := make(map[string]bool)
	recordDisabledRelay := func(kind string, addr *net.UDPAddr) {
		if addr == nil {
			return
		}
		if tr, _, _ := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, addr, kind, wifiHint).forAddr(addr); tr == nil {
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
		if a != nil && isRelayEndpointDisabled(a.String(), relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) {
			recordDisabledRelay(RouteRelayV6, a)
			continue
		}
		addCand(RouteRelayV6, a)
	}
	for _, a := range sigSrv4 {
		if a != nil && isRelayEndpointDisabled(a.String(), relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) {
			recordDisabledRelay(RouteRelayV4, a)
			continue
		}
		addCand(RouteRelayV4, a)
	}
	if prewarmLanOnly && len(candidates) == 0 {
		cleanupOnErr()
		return nil, fmt.Errorf("仅局域网预热：未发现同局域网候选地址")
	}

	// Send multi-candidate hole-punch & RTT quality probes concurrently.
	seqCounter := 100
	syncDirectPunchedToCandidates := func() {
		sigMu.Lock()
		rawSnap := append([]CandidateEndpoint(nil), rawCandidates...)
		discovered := make([]*net.UDPAddr, 0, len(directPunched))
		for _, dpAddr := range directPunched {
			if dpAddr != nil {
				discovered = append(discovered, copyUDPAddr(dpAddr))
			}
		}
		sigMu.Unlock()
		for _, c := range rawSnap {
			if !isRelayRoute(c.Kind) {
				if ua, uErr := net.ResolveUDPAddr("udp", c.Addr); uErr == nil {
					addCand(c.Kind, ua)
				}
			}
		}
		for _, dpAddr := range discovered {
			addCand(classifyObservedDirectKindWithSnapshot(dpAddr, localV6Prefixes, overlaySnap), dpAddr)
		}
	}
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
		sigMu.Lock()
		probeInFlight[seq] = pendingProbe{
			routeKey:   routeKey,
			targetAddr: copyUDPAddr(pr.addr),
			isDirect:   !isRelayRoute(pr.cand.Kind),
			sentAt:     now,
		}
		sigMu.Unlock()
		tr := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, pr.addr, pr.cand.Kind, wifiHint)
		// Direct peer-to-peer probes use AES-GCM encrypted v2 wire format by default.
		// Relay-mode probes stay legacy because deployed relay servers parse controlMagic.
		useEnc := mode == ModeP2P && !(peerLegacyFallbackSent.Load() && !peerEncV2.Load())
		var wErr error
		if raw, eErr := encodePunchPacketCompat(ping, "ldq-punch", cfg.Token, useEnc); eErr == nil {
			wErr = tr.writeRaw(raw, pr.addr)
		} else {
			SignControlPacket(&ping, "ldq-punch", cfg.Token)
			wErr = tr.writeControl(ping, pr.addr)
		}
		if wErr == nil {
			pr.sent++
			sigMu.Lock()
			directSentCounts[routeKey]++
			if !isRelayRoute(pr.cand.Kind) && pr.addr != nil && pr.addr.IP.To4() == nil && v6FirstProbeAt.IsZero() {
				v6FirstProbeAt = now
			}
			sigMu.Unlock()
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

	var clientNAT NATDetectionResult
	var aggressivePID string
	coordResendCtx, coordResendCancel := context.WithCancel(dialPhaseCtx)
	defer coordResendCancel()
	sendPunchCoordWithLocalAddrs := func(plan AggressivePunchPlan, extraLocalAddrs []string, sendViaRelayPing bool) {
		if cfg.Mode != ModeP2P {
			return
		}
		pid := sanitizePunchID(plan.PunchID)
		if pid == "" {
			pid = NewNonceHex()[:16]
		}
		plan.PunchID = pid
		sigMu.Lock()
		all4 := append([]*net.UDPAddr(nil), srv4...)
		all6 := append([]*net.UDPAddr(nil), srv6...)
		stunSnap := append([]string(nil), clientStunAddrs...)
		sigMu.Unlock()

		var rawCoordAddrs []string
		rawCoordAddrs = append(rawCoordAddrs, extraLocalAddrs...)
		rawCoordAddrs = append(rawCoordAddrs, stunSnap...)
		rawCoordAddrs = append(rawCoordAddrs, clientNAT.ObservedAddrs...)
		coordLocalAddrs := collectDistinctPublicEndpointStrings(rawCoordAddrs, 8)

		type coordTarget struct {
			addr *net.UDPAddr
			sec  string
		}
		buildCoordTargets := func(addrs []*net.UDPAddr, trPresent bool) []coordTarget {
			if !trPresent || len(addrs) == 0 {
				return nil
			}
			out := make([]coordTarget, 0, len(addrs))
			for _, sa := range addrs {
				if sa == nil {
					continue
				}
				sec, _ := secretForServer(sa)
				out = append(out, coordTarget{addr: sa, sec: sec})
			}
			return out
		}
		t4 := buildCoordTargets(all4, ds.hasV4())
		t6 := buildCoordTargets(all6, ds.hasV6())

		// Channel 1: MsgPunchCoord via signaling servers (works on p2pOnly servers).
		sendCoordList := func(targets []coordTarget) {
			for _, ct := range targets {
				planCopy := plan
				coord := ControlPacket{
					Type:            MsgPunchCoord,
					Room:            cfg.Room,
					Role:            "client",
					Mode:            ModeP2P,
					CertFP:          identity.Fingerprint,
					PeerFP:          expectedHostFP,
					AggressivePunch: true,
					PunchID:         pid,
					PunchPlan:       &planCopy,
					LocalAddrs:      coordLocalAddrs,
				}
				SignPunchCoordPacket(&coord, cfg.Token)
				if ct.sec != "" {
					SignControlPacket(&coord, "ldq-server", ct.sec)
				}
				_ = ds.writeControl(coord, ct.addr)
			}
		}
		sendCoordList(t4)
		sendCoordList(t6)
		if (len(t4) > 0 || len(t6) > 0) &&
			(plan.Action == "burst" || plan.Action == "host_pool" || plan.Action == "reverse_easy" || plan.Action == "easy_sym" || plan.Action == "hard_sym") {
			// Single redundant UDP signaling send guards against one-packet drop on cellular/overseas links;
			// Host deduplicates by (fp, pid, action, round).
			time.AfterFunc(45*time.Millisecond, func() {
				if coordResendCtx.Err() != nil {
					return
				}
				sendCoordList(t4)
				sendCoordList(t6)
			})
		}

		// Channel 2: Legacy-relay fallback carrying PeerSig inside ModeRelay MsgPunchPing.
		if sendViaRelayPing && !allConfiguredRelaysDisabled(sigSrv4, sigSrv6, relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) {
			targets := all4
			if !ds.hasV4() {
				targets = all6
			}
			for _, sa := range targets {
				if sa == nil {
					continue
				}
				if isRelayEndpointDisabled(sa.String(), relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) {
					continue
				}
				planCopy := plan
				seqCounter++
				ping := ControlPacket{
					Type:            MsgPunchPing,
					Room:            cfg.Room,
					Role:            "client",
					Mode:            ModeRelay,
					ProbeRoute:      RouteRelayV4,
					CertFP:          identity.Fingerprint,
					PeerFP:          expectedHostFP,
					Seq:             seqCounter,
					SentNs:          time.Now().UnixNano(),
					AggressivePunch: true,
					PunchID:         pid,
					PunchPlan:       &planCopy,
				}
				SignPunchCoordPacket(&ping, cfg.Token)
				SignControlPacket(&ping, "ldq-punch", cfg.Token)
				_ = ds.writeControl(ping, sa)
			}
		}
	}

	if cfg.AggressivePunch && cfg.Mode == ModeP2P {
		aggressivePID = NewNonceHex()[:16]
	}

	var runForegroundAggressivePool func() *probedRoute
	aggressivePoolAttempted := false

	if len(candidates) > 0 {
		relayCount := 0
		for i := range candidates {
			if isRelayRoute(candidates[i].cand.Kind) {
				relayCount++
			}
		}
		noUsableRelay := !allowRelayDial || relayCount == 0 || allConfiguredRelaysDisabled(sigSrv4, sigSrv6, relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap)

		// Ensure all configured relay servers (including slower cross-region nodes) received MsgJoin before bursting probes.
		if len(sigSrv4)+len(sigSrv6) > 1 {
			sendJoinAll(cfg.Mode, false)
		}
		// Phase 1: Run pure lightweight direct hole punch first with zero NAT-detection overhead.
		wantDirectDialWait := cfg.Mode == ModeP2P && !isExplicitRelayReq
		firstPunchWait := cfg.PunchTimeout
		if !hasDirectCand || !wantDirectDialWait {
			firstPunchWait = 250 * time.Millisecond
		}
		phase1Start := time.Now()
		punchEnd := phase1Start.Add(firstPunchWait)
		round := 0
		gotFirstDirect := !hasDirectCand || !wantDirectDialWait
		hardSymEarlyExit := false
		isDirectV6Cand := func(pr probedRoute) bool {
			return !isRelayRoute(pr.cand.Kind) && pr.addr != nil && pr.addr.IP != nil && pr.addr.IP.To4() == nil
		}
		hasRotatableP2PV6 := false
		for i := range candidates {
			if isDirectV6Cand(candidates[i]) && (!candidates[i].addr.IP.IsLoopback() || strings.TrimSpace(cfg.BindIP) == "::1") {
				if candidates[i].cand.Kind == RouteP2PV6 || strings.TrimSpace(cfg.BindIP) == "::1" {
					hasRotatableP2PV6 = true
					break
				}
			}
		}
		v6Rotated := false
		var v6RotatedAt time.Time
		shouldEarlyExitHardSymPhase1 := func() bool {
			if !cfg.AggressivePunch || cfg.Mode != ModeP2P || !noUsableRelay || gotFirstDirect {
				return false
			}
			if round < probeRounds || time.Since(phase1Start) < 1000*time.Millisecond {
				return false
			}
			// Protect IPv6 Phase 1: never abort early into IPv4 aggressive scanning while a
			// public IPv6 candidate is still pending rotation or awaiting its post-rotation reply.
			if hasRotatableP2PV6 && (!v6Rotated || (!v6RotatedAt.IsZero() && time.Since(v6RotatedAt) < 450*time.Millisecond)) {
				return false
			}
			if clientNAT.Kind == NATHardSym || clientNAT.Kind == NATEasySymInc || clientNAT.Kind == NATEasySymDec {
				return true
			}
			sigMu.Lock()
			hk := hostNAT.Kind
			hostPubIP := hostNAT.PublicIP
			hostObs := append([]string(nil), hostNAT.ObservedAddrs...)
			obsCount := len(natObsByTarget)
			var obs []*net.UDPAddr
			if obsCount >= 2 {
				obs = make([]*net.UDPAddr, 0, obsCount)
				for _, ua := range natObsByTarget {
					if ua != nil {
						obs = append(obs, ua)
					}
				}
			}
			sigMu.Unlock()
			if hk == NATHardSym || hk == NATEasySymInc || hk == NATEasySymDec {
				return true
			}
			if countDistinctPublicIPv4s(hostPubIP, hostObs) > 1 {
				return true
			}
			if len(obs) >= 2 {
				det := classifyNATObservations(obs, nil)
				if det.Kind != "" && det.Kind != NATUnknown && det.Kind != NATCone {
					return true
				}
			}
			return false
		}

		hasDirectV6Pong := func() bool {
			sigMu.Lock()
			defer sigMu.Unlock()
			for i := range candidates {
				if isDirectV6Cand(candidates[i]) {
					rk := routeKey(candidates[i].cand.Kind, candidates[i].addr.String())
					if len(probeResults[rk]) > 0 {
						return true
					}
				}
			}
			for _, dpAddr := range directPunched {
				if dpAddr != nil && dpAddr.IP != nil && dpAddr.IP.To4() == nil {
					rk := classifyObservedDirectKindWithSnapshot(dpAddr, localV6Prefixes, overlaySnap) + "|" + dpAddr.String()
					if len(probeResults[rk]) > 0 {
						return true
					}
				}
			}
			return false
		}
		v6PostRotateJoined := false
		rotatePoisonedV6Socket := func() {
			if v6Rotated || cfg.Mode != ModeP2P || !ds.hasV6() || !hasRotatableP2PV6 {
				return
			}
			sigMu.Lock()
			firstAt := v6FirstProbeAt
			sigMu.Unlock()
			if firstAt.IsZero() || time.Since(firstAt) < 220*time.Millisecond || hasDirectV6Pong() {
				return
			}
			_, freshC6, _, _, fErr := listenDualStackWithBind(cfg.BindIP, false, true)
			v6Rotated = true
			if fErr != nil || freshC6 == nil {
				return
			}
			ds.replaceV6Conn(ctx, freshC6, handleClientPacket)
			v6RotatedAt = time.Now()
			// Reset stale send counters from the poisoned socket so route loss metrics reflect the new socket.
			sigMu.Lock()
			for i := range candidates {
				if isDirectV6Cand(candidates[i]) {
					delete(directSentCounts, routeKey(candidates[i].cand.Kind, candidates[i].addr.String()))
				}
			}
			sigMu.Unlock()
			for i := range candidates {
				if isDirectV6Cand(candidates[i]) {
					candidates[i].sent = 0
					sendProbeFor(&candidates[i])
				}
			}
			time.Sleep(15 * time.Millisecond)
			for i := range candidates {
				if isDirectV6Cand(candidates[i]) {
					sendProbeFor(&candidates[i])
				}
			}
			if extEnd := time.Now().Add(600 * time.Millisecond); extEnd.After(punchEnd) {
				if dl, hasDL := dialPhaseCtx.Deadline(); !hasDL || extEnd.Before(dl) {
					punchEnd = extEnd
				} else {
					punchEnd = dl
				}
			}
		}

		for time.Now().Before(punchEnd) {
			syncDirectPunchedToCandidates()
			if round >= 3 && !gotFirstDirect && !peerEncV2.Load() {
				// One-shot legacy fallback for un-upgraded hosts that cannot decrypt v2 punch packets.
				peerLegacyFallbackSent.Store(true)
			}
			for i := range candidates {
				sendProbeFor(&candidates[i])
			}
			round++
			if wantDirectDialWait && !v6Rotated && round >= 3 && (!gotFirstDirect || strings.TrimSpace(cfg.PreferredRoute) == RouteP2PV6) {
				rotatePoisonedV6Socket()
			} else if wantDirectDialWait && v6Rotated && !v6PostRotateJoined && !hasDirectV6Pong() && !gotFirstDirect && !v6RotatedAt.IsZero() && time.Since(v6RotatedAt) >= 150*time.Millisecond {
				// Fresh v6 socket has already opened client pinhole; notify host once in case host also runs an SPI firewall.
				v6PostRotateJoined = true
				sendJoinAll(cfg.Mode, false)
			}
			if shouldEarlyExitHardSymPhase1() {
				hardSymEarlyExit = true
				break
			}
			waitMs := 45 * time.Millisecond
			if gotFirstDirect {
				if round >= probeRounds {
					break
				}
				waitMs = 30 * time.Millisecond
			} else if v6Rotated && time.Since(v6RotatedAt) < 300*time.Millisecond {
				waitMs = 45 * time.Millisecond
			} else if cfg.AggressivePunch {
				waitMs = 60 * time.Millisecond
			} else if round < 3 {
				waitMs = 75 * time.Millisecond
			} else {
				waitMs = 130 * time.Millisecond
			}
			select {
			case <-punchReadyCh:
				gotFirstDirect = true
				if round >= probeRounds {
					break
				}
			case <-hostNatCh:
				if shouldEarlyExitHardSymPhase1() {
					hardSymEarlyExit = true
				}
			case <-dialPhaseCtx.Done():
				cleanupOnErr()
				return nil, dialPhaseCtx.Err()
			case <-time.After(waitMs):
			}
			if hardSymEarlyExit || (gotFirstDirect && round >= probeRounds) {
				break
			}
		}

		// Finish remaining quality burst probes if a direct candidate answered on its very first round.
		for !hardSymEarlyExit && round < probeRounds {
			syncDirectPunchedToCandidates()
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
		sigMu.Lock()
		directCountBeforeWait := len(directPunched)
		sigMu.Unlock()
		if hardSymEarlyExit {
			lateWait = 40 * time.Millisecond
		} else if cfg.SkipUnreachableRelays || !allowRelayDial {
			if directCountBeforeWait > 0 {
				lateWait = 120 * time.Millisecond
			} else if !allowRelayDial {
				lateWait = 120 * time.Millisecond
			} else {
				lateWait = 200 * time.Millisecond
			}
		} else if relayCount > 1 || cfg.Mode == ModeRelay || directCountBeforeWait == 0 {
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

		// Foreground multi-socket aggressive hole punch if conventional direct punch failed
		// (only skip when at least one direct candidate completed a 2-way Pong RTT check).
		syncDirectPunchedToCandidates()
		hasReachableDirectAfterPhase1 := false
		sigMu.Lock()
		for i := range candidates {
			if isRelayRoute(candidates[i].cand.Kind) {
				continue
			}
			rk := candidates[i].cand.Kind + "|" + candidates[i].addr.String()
			if len(probeResults[rk]) > 0 {
				hasReachableDirectAfterPhase1 = true
				break
			}
		}
		if !hasReachableDirectAfterPhase1 {
			for _, dpAddr := range directPunched {
				if dpAddr == nil {
					continue
				}
				rk := classifyObservedDirectKindWithSnapshot(dpAddr, localV6Prefixes, overlaySnap) + "|" + dpAddr.String()
				if len(probeResults[rk]) > 0 {
					hasReachableDirectAfterPhase1 = true
					break
				}
			}
		}
		sigMu.Unlock()
		runForegroundAggressivePool = func() *probedRoute {
			localHasPubV6 := len(localV6Prefixes) > 0
			if !localHasPubV6 && observedByFam["v6"] != "" {
				if ua, uErr := net.ResolveUDPAddr("udp", observedByFam["v6"]); uErr == nil && ua != nil && isGlobalUnicastIPv6(ua.IP) {
					localHasPubV6 = true
				}
			}
			peerHasPubV6 := false
			for i := range candidates {
				if !isRelayRoute(candidates[i].cand.Kind) && candidates[i].addr != nil && isGlobalUnicastIPv6(candidates[i].addr.IP) {
					peerHasPubV6 = true
					break
				}
			}
			bothPubV6 := localHasPubV6 && peerHasPubV6
			normStrength := NormalizePunchStrength(cfg.PunchStrength, cfg.AggressivePunch)
			effStrength := EffectivePunchStrength(cfg.PunchStrength, cfg.AggressivePunch, cfg.IdleStandby, cfg.MeteredNetwork, cfg.IdlePrewarmMode, bothPubV6)
			if aggressivePoolAttempted || effStrength == PunchStrengthNone || cfg.Mode != ModeP2P || !noUsableRelay || !ds.hasV4() || dialPhaseCtx.Err() != nil {
				return nil
			}
			aggressivePoolAttempted = true
			manualEscalate := effStrength == PunchStrengthAggressive && normStrength == PunchStrengthAggressive
			isGentle := manualEscalate || effStrength == PunchStrengthGentle
			encWire := peerEncV2.Load() || !peerLegacyFallbackSent.Load()
			sigMu.Lock()
			needInitialNatProbe := len(natObsByTarget) < 2
			sigMu.Unlock()
			if len(srv4) >= 1 && needInitialNatProbe {
				sendNatProbes()
				waitNat := time.NewTimer(260 * time.Millisecond)
			waitDeferredNatLoop:
				for {
					sigMu.Lock()
					enoughObs := len(natObsByTarget) >= 2
					sigMu.Unlock()
					if enoughObs {
						break waitDeferredNatLoop
					}
					select {
					case <-natObsCh:
					case <-waitNat.C:
						break waitDeferredNatLoop
					case <-dialPhaseCtx.Done():
						waitNat.Stop()
						return nil
					}
				}
				waitNat.Stop()
			}
			sigMu.Lock()
			sameSockObs := make([]*net.UDPAddr, 0, len(natObsByTarget))
			for _, ua := range natObsByTarget {
				if ua != nil {
					sameSockObs = append(sameSockObs, ua)
				}
			}
			var srvTargetForExtra *net.UDPAddr
			if len(natProbeTargets) > 0 {
				srvTargetForExtra = natProbeTargets[0]
			} else if len(sigSrv4) > 0 {
				srvTargetForExtra = sigSrv4[0]
			}
			srvExtraSec := ""
			if srvTargetForExtra != nil {
				srvExtraSec = srvSecrets[normUDPAddrKey(srvTargetForExtra)]
			}
			sigMu.Unlock()

			clientNAT = detectNATWithFallback(
				dialPhaseCtx,
				cfg.BindIP,
				sameSockObs,
				srvTargetForExtra,
				cfg.Room,
				identity.Fingerprint,
				srvExtraSec,
				cfg.STUNProbeAddrs,
			)
			if len(collectDirectV4TargetsFromProbed(candidates)) == 0 {
				return nil
			}
			var srvProbe *net.UDPAddr
			if len(sigSrv4) > 0 {
				srvProbe = sigSrv4[0]
			}
			srvProbeSec := ""
			if srvProbe != nil {
				srvProbeSec = srvSecrets[normUDPAddrKey(srvProbe)]
			}
			getLiveDirectV4Targets := func() []*net.UDPAddr {
				sigMu.Lock()
				rawSnap := append([]CandidateEndpoint(nil), rawCandidates...)
				sigMu.Unlock()
				combined := make([]probedRoute, 0, len(rawSnap)+len(candidates))
				combined = append(combined, candidates...)
				for _, c := range rawSnap {
					if isRelayRoute(c.Kind) {
						continue
					}
					if ua, uErr := net.ResolveUDPAddr("udp", c.Addr); uErr == nil {
						if nu := normalizeUDPAddr(ua); nu != nil && nu.Port > 0 {
							combined = append(combined, probedRoute{cand: c, addr: nu})
						}
					}
				}
				return collectDirectV4TargetsFromProbed(combined)
			}
			orchCfg := aggressiveOrchestratorConfig{
				BindIP:             cfg.BindIP,
				Room:               cfg.Room,
				ClientFP:           identity.Fingerprint,
				ExpectedHostFP:     expectedHostFP,
				PunchPurpose:       "ldq-punch",
				PunchSecret:        cfg.Token,
				PunchID:            aggressivePID,
				DirectV4Targets:    collectDirectV4TargetsFromProbed(candidates),
				GetDirectV4Targets: getLiveDirectV4Targets,
				GetClientLocalAddrs: func() []string {
					sigMu.Lock()
					defer sigMu.Unlock()
					out := append([]string(nil), clientStunAddrs...)
					for _, ua := range natObsByTarget {
						if ua != nil {
							out = append(out, ua.String())
						}
					}
					return out
				},
				NoUsableRelay:      noUsableRelay,
				AllowRelayDial:     allowRelayDial,
				IdleStandby:        cfg.IdleStandby,
				Gentle:             isGentle,
				EncryptWire:        encWire,
				ClientNAT:          clientNAT,
				SrvProbe:           srvProbe,
				SrvProbeSecret:     srvProbeSec,
				ObservedV4Fallback: strings.TrimSpace(observedByFam["v4"]),
				STUNSpecs:          cfg.STUNProbeAddrs,
				HasServerV4:        len(sigSrv4) > 0,
				GetHostNAT: func() NATDetectionResult {
					sigMu.Lock()
					defer sigMu.Unlock()
					return hostNAT
				},
				WaitHostNAT: func(waitCtx context.Context, maxWait time.Duration) NATDetectionResult {
					waitHostNat := time.NewTimer(maxWait)
					defer waitHostNat.Stop()
					select {
					case <-hostNatCh:
					case <-waitHostNat.C:
					case <-waitCtx.Done():
					}
					sigMu.Lock()
					defer sigMu.Unlock()
					return hostNAT
				},
				SendPunchCoordWithLocalAddrs: sendPunchCoordWithLocalAddrs,
				LogPrefix:                    "[client]",
			}
			poolWon, _ := orchestrateAggressivePunchV4(dialPhaseCtx, orchCfg)
			if manualEscalate && (poolWon == nil || poolWon.conn == nil || poolWon.remote == nil) && dialPhaseCtx.Err() == nil {
				log.Printf("[client] 温和打洞未命中，按手动「强力」设置自动升级全速强力打洞")
				orchCfg.Gentle = false
				orchCfg.PunchID = NewNonceHex()[:16]
				poolWon, _ = orchestrateAggressivePunchV4(dialPhaseCtx, orchCfg)
			}
			coordResendCancel()
			if poolWon == nil || poolWon.conn == nil || poolWon.remote == nil {
				return nil
			}
			ds.replaceV4Conn(ctx, poolWon.conn, handleClientPacket)
			addCand(RouteP2PV4, poolWon.remote)
			rk := RouteP2PV4 + "|" + poolWon.remote.String()
			sigMu.Lock()
			directPunched[poolWon.remote.String()] = copyUDPAddr(poolWon.remote)
			probeResults[rk] = append(probeResults[rk], poolWon.rttMs)
			sigMu.Unlock()
			for i := range candidates {
				if candidates[i].cand.Kind == RouteP2PV4 && candidates[i].addr.String() == poolWon.remote.String() {
					candidates[i].sent++
				}
			}
			log.Printf("[client] ✅ 强力多端口 P2P 打洞命中对端 %s (RTT=%.1fms)", poolWon.remote.String(), poolWon.rttMs)
			return &probedRoute{
				cand:      CandidateEndpoint{Kind: RouteP2PV4, Addr: poolWon.remote.String()},
				addr:      poolWon.remote,
				sent:      1,
				rttsMs:    []float64{poolWon.rttMs},
				reachable: true,
				medianRtt: poolWon.rttMs,
			}
		}

		if !hasReachableDirectAfterPhase1 {
			_ = runForegroundAggressivePool()
		}
		if dialPhaseCtx.Err() != nil {
			cleanupOnErr()
			return nil, dialPhaseCtx.Err()
		}
	}

	// Ensure any authenticated direct source observed in directPunched (including NAT-remapped ports)
	// is present in candidates before route scoring and dialOrder construction.
	syncDirectPunchedToCandidates()

	// Score all probed routes.
	sigMu.Lock()
	for i := range candidates {
		rk := candidates[i].cand.Kind + "|" + candidates[i].addr.String()
		if cnt := directSentCounts[rk]; cnt > candidates[i].sent {
			candidates[i].sent = cnt
		}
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

	sigMu.Lock()
	relayDisabledSnap = copyBoolMap(relayDisabledSrvs)
	relayEnabledSnap = copyBoolMap(relayEnabledSrvs)
	sigMu.Unlock()
	allowRelayDialNow := allowRelayDial && !allConfiguredRelaysDisabled(sigSrv4, sigSrv6, relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap)

	// Build dial priority: reachable routes by score first, then unreachable relays as final safety net
	// only when automatic relay fallback or explicit relay mode is permitted.
	for _, c := range candidates {
		if isExplicitRelayReq && !isRelayRoute(c.cand.Kind) {
			continue
		}
		if isRelayRoute(c.cand.Kind) && (!allowRelayDialNow || isRelayEndpointDisabled(c.addr.String(), relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap)) {
			continue
		}
		if c.reachable {
			if cfg.Mode == ModeP2P && !isRelayRoute(c.cand.Kind) && len(c.rttsMs) == 1 && c.sent >= 6 && allowRelayDialNow {
				// Severely broken P2P (>83% burst loss): push behind healthy relays.
				continue
			}
			dialOrder = append(dialOrder, c)
		}
	}
	if !cfg.SkipUnreachableRelays && allowRelayDialNow {
		for _, c := range candidates {
			if !isRelayRoute(c.cand.Kind) || isRelayEndpointDisabled(c.addr.String(), relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) {
				continue
			}
			already := false
			for _, d := range dialOrder {
				if d.cand.Kind == c.cand.Kind && d.addr.String() == c.addr.String() {
					already = true
					break
				}
			}
			if !already {
				dialOrder = append(dialOrder, c)
			}
		}
	}
	if cfg.AggressivePunch && cfg.Mode == ModeP2P && !allowRelayDialNow && len(dialOrder) == 0 {
		var wanFallback *probedRoute
		var nonRelayFallback *probedRoute
		for i := range candidates {
			c := candidates[i]
			if isRelayRoute(c.cand.Kind) {
				continue
			}
			if nonRelayFallback == nil {
				nonRelayFallback = &c
			}
			if !isLanRoute(c.cand.Kind) && wanFallback == nil {
				wanFallback = &c
				break
			}
		}
		if wanFallback != nil {
			dialOrder = append(dialOrder, *wanFallback)
		} else if nonRelayFallback != nil && !isLanRoute(nonRelayFallback.cand.Kind) {
			dialOrder = append(dialOrder, *nonRelayFallback)
		}
	}

	dialCandidate := func(cand probedRoute) (bool, error) {
		if isRelayRoute(cand.cand.Kind) {
			sigMu.Lock()
			relayDisabledNow := allConfiguredRelaysDisabled(sigSrv4, sigSrv6, relayDisabledSrvs, p2pOnlySrvs, relayEnabledSrvs) ||
				isRelayEndpointDisabled(cand.addr.String(), relayDisabledSrvs, p2pOnlySrvs, relayEnabledSrvs)
			sigMu.Unlock()
			if relayDisabledNow {
				return false, nil
			}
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
		dialDS := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, cand.addr, cand.cand.Kind, wifiHint)
		dialCtx, dialCancel := context.WithTimeout(dialPhaseCtx, timeoutDur)
		c, mux, dialErr := dialQUICWithALPNFallback(dialCtx, dialDS, cand.addr, identity, pinFP, func(fp string) {
			verifiedHostFP = fp
		}, quicConfigForClient(cfg.IdleStandby), peerEncV2.Load())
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
			return true, nil
		}
		if pinFP != "" && strings.Contains(dialErr.Error(), "指纹不匹配") {
			cleanupOnErr()
			return false, dialErr
		}
		log.Printf("[client] 尝试线路 %s (%s) QUIC 握手失败: %v", cand.cand.Kind, cand.addr.String(), dialErr)
		return false, nil
	}

	for _, cand := range dialOrder {
		won, fatalErr := dialCandidate(cand)
		if fatalErr != nil {
			return nil, fatalErr
		}
		if won {
			break
		}
	}

	if qConn == nil && runForegroundAggressivePool != nil && !aggressivePoolAttempted && dialPhaseCtx.Err() == nil {
		// Rescue when Phase 1 saw a misleading tiny UDP pong (e.g. MTU blackhole or stale NAT mapping)
		// and skipped multi-socket hole punching, only for direct QUIC dial to time out.
		if wonCand := runForegroundAggressivePool(); wonCand != nil {
			_, fatalErr := dialCandidate(*wonCand)
			if fatalErr != nil {
				return nil, fatalErr
			}
		}
	}

	if qConn == nil {
		sigMu.Lock()
		relayDisabledSnap = copyBoolMap(relayDisabledSrvs)
		relayEnabledSnap = copyBoolMap(relayEnabledSrvs)
		sigMu.Unlock()
		cleanupOnErr()
		if isExplicitRelayReq && (allConfiguredRelaysDisabled(sigSrv4, sigSrv6, relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) || (prefAddrCheck != "" && isRelayEndpointDisabled(prefAddrCheck, relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap))) {
			return nil, errors.New(ErrRelayDisabledByServer)
		}
		if cfg.Mode == ModeP2P && allConfiguredRelaysDisabled(sigSrv4, sigSrv6, relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap) {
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
	peerMeta := sendClientMetadataOverQUIC(dialPhaseCtx, qConn, cfg.DeviceName, cfg.DeviceType)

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
		isRelDis := isRelayRoute(c.cand.Kind) && isRelayEndpointDisabled(c.addr.String(), relayDisabledSnap, p2pOnlySrvs, relayEnabledSnap)
		routeMap[rk] = &routeMonitorState{
			cand:          c.cand,
			addr:          copyUDPAddr(c.addr),
			rttMs:         c.medianRtt,
			jitterMs:      c.jitterMs,
			lossPct:       c.lossPct,
			score:         c.score,
			reachable:     c.reachable && !isRelDis,
			relayDisabled: isRelDis,
			lastSeenAt:    time.Now(),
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

	sigMu.Lock()
	sessHostNAT := hostNAT
	sigMu.Unlock()
	sigMu.Lock()
	discoveredOvSnap := append([]string(nil), discoveredOvIPs...)
	sigMu.Unlock()
	sess := &ClientSession{
		cfg:                cfg,
		identity:           identity,
		ds:                 ds,
		lanDS:              lanDS,
		overlayPool:        overlayPool,
		wifiHint:           wifiHint,
		overlayIPsInit:     NormalizeOverlayHintIPs(discoveredOvSnap, maxOverlayHintIPs),
		activeMux:          activeMux,
		qConn:              qConn,
		tcpLn:              tcpLn,
		streamTcpLn:        streamTcpLn,
		fwdHub:             fwdHub,
		ownsFwdHub:         ownsFwdHub,
		fileHub:            fileHub,
		ownsFileHub:        ownsFileHub,
		activeMode:         activeMode,
		activeRoute:        activeRoute,
		activeAddr:         activeAddr,
		activeRouteKey:     routeKey(activeRoute, activeAddr),
		activeFamily:       activeFamily,
		modeLabel:          modeLabel,
		observedPublic:     curObserved,
		peerPublic:         qConn.RemoteAddr().String(),
		hostFP:             verifiedHostFP,
		peerHostOS:         peerMeta.hostOS,
		peerHeadless:       peerMeta.headless,
		peerScreenW:        peerMeta.screenW,
		peerScreenH:        peerMeta.screenH,
		serverAddrs:        allSrvNames,
		relayEntries:       relayEntriesSnap,
		srvAddrs4:          sigSrv4,
		srvAddrs6:          sigSrv6,
		srvSecrets:         srvSecretsSnap,
		preDialLossPct:     preDialLossPct,
		startedAt:          time.Now(),
		cancel:             cancel,
		probeRoutes:        routeMap,
		relayOrder:         relayOrderSnap,
		relayNames:         relayNamesSnap,
		p2pOnlySrvs:        copyBoolMap(p2pOnlySrvs),
		relaySiblings:      copyStringSliceMap(relaySiblings),
		relayDisabledSrvs:  relayDisabledSnap,
		relayEnabledSrvs:   relayEnabledSnap,
		pendingProbes:      make(map[int]pendingProbe),
		probeSeqGen:        5000,
		replay:             replay,
		clientNAT:          clientNAT,
		hostNAT:            sessHostNAT,
		stunLocalAddrs: func() []string {
			sigMu.Lock()
			defer sigMu.Unlock()
			return append([]string(nil), clientStunAddrs...)
		}(),
		aggressiveNotifyCh: make(chan struct{}, 2),
		idleNotifyCh:       make(chan struct{}, 1),
		ctrlConns:          make(map[net.Conn]struct{}),
	}
	sess.idleStandby.Store(cfg.IdleStandby)
	sess.metered.Store(cfg.MeteredNetwork)
	sess.peerEncV2.Store(peerEncV2.Load())
	sess.punchStrength.Store(NormalizePunchStrength(cfg.PunchStrength, cfg.AggressivePunch))
	sess.punchStrengthUpdatedAtMs.Store(cfg.PunchStrengthUpdatedAtMs)

	sessMu.Lock()
	activeSess = sess
	sessMu.Unlock()

	go func() {
		select {
		case <-qConn.Context().Done():
			cause := context.Cause(qConn.Context())
			if isHostUpdatingQUICError(cause) {
				sess.markHostUpdating(HostUpdatingReason)
			} else if endReason, endBy, ok := isSessionEndedQUICError(cause); ok {
				sess.markSessionEnded(endReason, endBy)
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
	go sess.aggressiveUpgradeLoop(ctx)
	go sess.SyncPunchStrengthToPeer()
	if !cfg.DeferForwardHubAttach && (!cfg.IdleStandby || cfg.ForwardHub != nil || hasEnabledPortForwardRule(cfg.PortForwardRules)) {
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
	return selectTransportForTargetWithOverlay(s.ds, s.lanDS, s.overlayPool, addr, kind, s.wifiHint)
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
	propagated := recordRelayCapabilityWithSiblings(s.relayDisabledSrvs, s.relayEnabledSrvs, s.relaySiblings, remote, relayDisabled)
	for _, st := range s.probeRoutes {
		if st == nil || !isRelayRoute(st.cand.Kind) {
			continue
		}
		if sameUDPAddrString(st.cand.Addr, k) || (relayDisabled && isAddrInSlice(st.cand.Addr, propagated)) {
			st.relayDisabled = relayDisabled
			if relayDisabled {
				st.reachable = false
				st.betterStreak = 0
			}
		}
	}
	if relayDisabled && isRelayRoute(s.recRoute) && (s.recAddr == "" && s.allRelaysDisabledLocked() || sameUDPAddrString(s.recAddr, k) || isAddrInSlice(s.recAddr, propagated)) {
		s.suggestRelay = false
		s.suggestSwitch = false
		s.recRoute = ""
		s.recAddr = ""
		s.switchReason = ""
		s.degradedStreak = 0
	}
}

func (s *ClientSession) isRelayAddrDisabledLocked(rawAddr string) bool {
	return isRelayEndpointDisabled(rawAddr, s.relayDisabledSrvs, s.p2pOnlySrvs, s.relayEnabledSrvs)
}

func (s *ClientSession) allRelaysDisabledLocked() bool {
	return allConfiguredRelaysDisabled(s.srvAddrs4, s.srvAddrs6, s.relayDisabledSrvs, s.p2pOnlySrvs, s.relayEnabledSrvs)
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
	initialDelay := 800 * time.Millisecond
	if s.idleStandby.Load() {
		initialDelay = 6 * time.Second
	}
	timer := time.NewTimer(initialDelay)
	defer timer.Stop()

	lastJoinAt := time.Now()
	const (
		activeProbeInterval     = 3 * time.Second
		activeJoinInterval      = 18 * time.Second
		idleRelayProbeInterval  = 30 * time.Second
		idleDirectProbeInterval = 90 * time.Second
		idleRelayJoinInterval   = 90 * time.Second
	)
	isOnDirectRoute := func() bool {
		s.mu.Lock()
		r := s.activeRoute
		s.mu.Unlock()
		return r != "" && !isRelayRoute(r)
	}
	resetTimer := func(d time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.idleNotifyCh:
			if s.idleStandby.Load() {
				if isOnDirectRoute() {
					resetTimer(idleDirectProbeInterval)
				} else {
					resetTimer(idleRelayProbeInterval)
				}
			} else {
				// Immediately resume active probing on promotion from idle standby.
				if time.Since(lastJoinAt) >= activeJoinInterval {
					s.sendKeepaliveJoin()
					lastJoinAt = time.Now()
				}
				s.probeAlternativeRoutes(ctx)
				resetTimer(activeProbeInterval)
			}
		case <-timer.C:
			idle := s.idleStandby.Load()
			if idle {
				if isOnDirectRoute() {
					s.probeAlternativeRoutes(ctx)
					resetTimer(idleDirectProbeInterval)
					continue
				}
				if time.Since(lastJoinAt) >= idleRelayJoinInterval {
					s.sendKeepaliveJoin()
					lastJoinAt = time.Now()
				}
				s.probeAlternativeRoutes(ctx)
				resetTimer(idleRelayProbeInterval)
				continue
			}
			if time.Since(lastJoinAt) >= activeJoinInterval {
				s.sendKeepaliveJoin()
				lastJoinAt = time.Now()
			}
			s.probeAlternativeRoutes(ctx)
			resetTimer(activeProbeInterval)
		}
	}
}

func (s *ClientSession) sendKeepaliveJoin() {
	if len(s.srvAddrs4) == 0 && len(s.srvAddrs6) == 0 {
		return
	}
	localAddrs := collectCombinedLocalAddrsWithOverlay(s.ds, s.lanDS, s.overlayPool)
	s.mu.Lock()
	stunSnap := append([]string(nil), s.stunLocalAddrs...)
	s.mu.Unlock()
	if len(stunSnap) > 0 {
		seenJ := make(map[string]bool, len(stunSnap)+len(localAddrs))
		merged := make([]string, 0, len(stunSnap)+len(localAddrs))
		for _, a := range stunSnap {
			if a != "" && !seenJ[a] {
				seenJ[a] = true
				merged = append(merged, a)
			}
		}
		for _, a := range localAddrs {
			if a != "" && !seenJ[a] {
				seenJ[a] = true
				merged = append(merged, a)
			}
		}
		localAddrs = merged
	}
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
	if s.ds.hasV4() {
		sendTo(s.srvAddrs4)
	}
	if s.ds.hasV6() {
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
			useEnc := mode == ModeP2P && s.peerEncV2.Load()
			if raw, eErr := encodePunchPacketCompat(ping, "ldq-punch", s.cfg.Token, useEnc); eErr == nil {
				_ = s.transportForRoute(t.cand.Kind, t.addr).writeRaw(raw, t.addr)
			} else {
				SignControlPacket(&ping, "ldq-punch", s.cfg.Token)
				_ = s.transportForRoute(t.cand.Kind, t.addr).writeControl(ping, t.addr)
			}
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
	if s.aggressiveUpgradeReady && isRelayRoute(s.activeRoute) && hasPrePunchedSocket(s.cfg.Room, s.hostFP) {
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
	defer closeQUICStreamBothHalves(st)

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

type clientPeerMetaResult struct {
	hostOS   string
	headless bool
	screenW  int
	screenH  int
}

func sendClientMetadataOverQUIC(ctx context.Context, qConn *quic.Conn, deviceName, deviceType string) clientPeerMetaResult {
	if qConn == nil {
		return clientPeerMetaResult{}
	}
	cleanName := SanitizeDeviceName(deviceName)
	rawType := strings.TrimSpace(deviceType)
	hostOS := CurrentHostOS()
	if cleanName == "" && rawType == "" && hostOS == "" {
		return clientPeerMetaResult{}
	}
	metaJSON, err := json.Marshal(hostClientMeta{
		DeviceName: cleanName,
		DeviceType: sanitizeControllerDeviceType(cleanName, rawType),
		HostOS:     hostOS,
	})
	if err != nil || len(metaJSON) == 0 || len(metaJSON) > 512 {
		return clientPeerMetaResult{}
	}
	metaCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	st, err := qConn.OpenStreamSync(metaCtx)
	if err != nil {
		return clientPeerMetaResult{}
	}
	defer closeQUICStreamBothHalves(st)
	_ = st.SetDeadline(time.Now().Add(600 * time.Millisecond))

	pkt := make([]byte, 3+len(metaJSON))
	pkt[0] = streamTypeClientMeta
	binary.BigEndian.PutUint16(pkt[1:3], uint16(len(metaJSON)))
	copy(pkt[3:], metaJSON)
	if _, err := st.Write(pkt); err != nil {
		return clientPeerMetaResult{}
	}
	// Read 1-byte ACK followed by optional JSON host metadata; EOF from legacy hosts is ignored.
	var ack [1]byte
	if _, err := io.ReadFull(st, ack[:]); err != nil {
		return clientPeerMetaResult{}
	}
	var lenBuf [2]byte
	if _, err := io.ReadFull(st, lenBuf[:]); err != nil {
		return clientPeerMetaResult{}
	}
	sz := int(binary.BigEndian.Uint16(lenBuf[:]))
	if sz == 0 || sz > 512 {
		return clientPeerMetaResult{}
	}
	replyBuf := make([]byte, sz)
	if _, err := io.ReadFull(st, replyBuf); err != nil {
		return clientPeerMetaResult{}
	}
	var reply hostClientMetaReply
	if err := json.Unmarshal(replyBuf, &reply); err != nil {
		return clientPeerMetaResult{}
	}
	sw, sh := reply.ScreenWidth, reply.ScreenHeight
	if sw <= 0 || sh <= 0 {
		sw, sh = 0, 0
	}
	return clientPeerMetaResult{
		hostOS:   NormalizeHostOS(reply.HostOS),
		headless: reply.Headless,
		screenW:  sw,
		screenH:  sh,
	}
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

func (s *ClientSession) trackCtrlConn(c net.Conn) {
	if s == nil || c == nil {
		return
	}
	s.mu.Lock()
	if s.ctrlConns == nil {
		s.ctrlConns = make(map[net.Conn]struct{})
	}
	s.ctrlConns[c] = struct{}{}
	s.mu.Unlock()
}

func (s *ClientSession) untrackCtrlConn(c net.Conn) {
	if s == nil || c == nil {
		return
	}
	s.mu.Lock()
	delete(s.ctrlConns, c)
	s.mu.Unlock()
}

// CloseControlStreams terminates any active remote-desktop / DirectStream local control TCP
// proxies so the host releases capture/encoding and exits ctrlSessions immediately, while
// keeping the underlying QUIC tunnel, FileHub, and PortForwardHub alive for reuse.
func (s *ClientSession) CloseControlStreams() {
	if s == nil {
		return
	}
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.ctrlConns))
	for c := range s.ctrlConns {
		conns = append(conns, c)
	}
	s.ctrlConns = make(map[net.Conn]struct{})
	if s.mediaCli != nil {
		mSent, mRecv := s.mediaCli.BytesStats()
		s.closedMediaSent += mSent
		s.closedMediaRecv += mRecv
		s.mediaCli = nil
	}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// SetIdleStandby switches the session between low-frequency standby probing and active probing.
func (s *ClientSession) SetIdleStandby(idle bool) {
	if s == nil {
		return
	}
	prev := s.idleStandby.Swap(idle)
	if prev == idle {
		return
	}
	if s.idleNotifyCh != nil {
		select {
		case s.idleNotifyCh <- struct{}{}:
		default:
		}
	}
	// Promoting back to active while on Relay wakes aggressiveUpgradeLoop immediately.
	if !idle {
		s.mu.Lock()
		wakeAgg := s.cfg.AggressivePunch && s.cfg.Mode == ModeP2P && isRelayRoute(s.activeRoute)
		ch := s.aggressiveNotifyCh
		s.mu.Unlock()
		if wakeAgg && ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}

// IsIdleStandby reports whether this session is currently in low-frequency idle standby mode.
func (s *ClientSession) IsIdleStandby() bool {
	if s == nil {
		return false
	}
	return s.idleStandby.Load()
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
	s.trackCtrlConn(tcpConn)
	defer s.untrackCtrlConn(tcpConn)
	openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	st, err := s.qConn.OpenStreamSync(openCtx)
	cancel()
	if err != nil {
		if isHostUpdatingQUICError(err) || isHostUpdatingQUICError(context.Cause(s.qConn.Context())) {
			s.markHostUpdating(HostUpdatingReason)
		} else if endReason, endBy, ok := isSessionEndedQUICError(err); ok {
			s.markSessionEnded(endReason, endBy)
		} else if endReason, endBy, ok := isSessionEndedQUICError(context.Cause(s.qConn.Context())); ok {
			s.markSessionEnded(endReason, endBy)
		} else {
			s.mu.Lock()
			s.lastError = err.Error()
			s.mu.Unlock()
		}
		_ = tcpConn.Close()
		return
	}
	if _, err := st.Write([]byte{streamTypeTCP}); err != nil {
		closeQUICStreamBothHalves(st)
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
			s.trackCtrlConn(c)
			defer s.untrackCtrlConn(c)
			openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			st, err := s.qConn.OpenStreamSync(openCtx)
			cancel()
			if err != nil {
				if isHostUpdatingQUICError(err) || isHostUpdatingQUICError(context.Cause(s.qConn.Context())) {
					s.markHostUpdating(HostUpdatingReason)
				} else if endReason, endBy, ok := isSessionEndedQUICError(err); ok {
					s.markSessionEnded(endReason, endBy)
				} else if endReason, endBy, ok := isSessionEndedQUICError(context.Cause(s.qConn.Context())); ok {
					s.markSessionEnded(endReason, endBy)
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
			onSessionEnded := func(endReason, endBy string) {
				s.markSessionEnded(endReason, endBy)
			}
			if (s.activeMode == ModeP2P || s.activeMode == ModeRelay) && s.activeMux != nil {
				peerAddr := normalizeMediaPeerAddr(s.qConn.RemoteAddr())
				isRelay := s.activeMode == ModeRelay || isRelayRoute(s.activeRoute)
				var mc *mediaCipher
				var mediaRxCh <-chan mediaRawPacket
				mediaOwned := false
				if peerAddr != nil {
					mc, _ = newMediaCipherFromEKM(s.qConn, false)
					if mc != nil {
						// Pre-register the client media channel before writing streamTypeStreamCtrlMedia so
						// host UDP packets (including relay media probe pings) are buffered instead of dropped.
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
				var ackErr error
				if isRelay && mc != nil && peerAddr != nil {
					ack[0], ackErr = waitClientCtrlAckWithMediaProbe(ctx, st, s.activeMux, mc, mediaRxCh, peerAddr)
				} else {
					_, ackErr = io.ReadFull(st, ack[:])
				}
				if ackErr != nil {
					_ = st.Close()
					_ = c.Close()
					return
				}
				if ack[0] == 1 && mc != nil && peerAddr != nil {
					mediaOwned = true
					proxyStreamClientWithMediaRxChModeAndEnded(ctx, s.qConn, st, c, s.activeMux, mc, mediaRxCh, peerAddr, isRelay,
						func(mcli *p2pMediaClient) {
							s.setMediaClient(mcli)
						},
						func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32) {
							s.recordHostMediaMetrics(rawLossPct, effLossPct, int(cwndKB), float64(rttMs), capKbps)
						},
						onHostUpdating,
						onSessionEnded,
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
			proxyStreamClientWithCallbacksAndEnded(ctx, s.qConn, st, c, nil, nil, nil, nil,
				func(lossPct, _ float64, cwndKB uint16, rttMs uint16, capKbps uint32) {
					s.recordHostMediaMetrics(lossPct, lossPct, int(cwndKB), float64(rttMs), capKbps)
				},
				onHostUpdating,
				onSessionEnded,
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
	if s.mediaCli != nil && s.mediaCli != mc {
		// Bank wire bytes from retiring/replaced UDP media channels so session
		// totals remain monotonic across DirectStream media restarts.
		mSent, mRecv := s.mediaCli.BytesStats()
		s.closedMediaSent += mSent
		s.closedMediaRecv += mRecv
	}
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

func (s *ClientSession) markSessionEnded(reason, by string) {
	if s == nil {
		return
	}
	cleanReason := normalizeSessionEndedReason(reason)
	if cleanReason == "" {
		cleanReason = SessionEndedReasonKicked
	}
	cleanBy := SanitizeDeviceName(by)
	s.mu.Lock()
	if s.sessionEndedReason == "" {
		s.sessionEndedReason = cleanReason
		s.sessionEndedBy = cleanBy
	}
	s.mu.Unlock()
	// Stop route monitor / keepalive MsgJoin ticks right away so the kicked client stops contesting.
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *ClientSession) SessionEnded() (reason, by string) {
	if s == nil {
		return "", ""
	}
	s.mu.Lock()
	reason = s.sessionEndedReason
	by = s.sessionEndedBy
	s.mu.Unlock()
	if reason != "" {
		return reason, by
	}
	if s.qConn != nil && s.qConn.Context().Err() != nil {
		if r, b, ok := isSessionEndedQUICError(context.Cause(s.qConn.Context())); ok {
			return r, b
		}
	}
	return "", ""
}

func (s *ClientSession) setLastErrorIfEmpty(msg string) {
	if s == nil || msg == "" {
		return
	}
	s.mu.Lock()
	if s.lastError == "" && !s.hostUpdating && s.sessionEndedReason == "" {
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
						if len(s.srvAddrs6) > 0 && s.ds.hasV6() {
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
	sessionEndedReason := s.sessionEndedReason
	sessionEndedBy := s.sessionEndedBy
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
	mediaSent := s.closedMediaSent
	mediaRecv := s.closedMediaRecv
	var curMediaRecv uint64
	if mc != nil {
		var mSent uint64
		mSent, curMediaRecv = mc.BytesStats()
		mediaSent += mSent
		mediaRecv += curMediaRecv
	}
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
	activeRouteKey := s.activeRouteKey
	s.mu.Unlock()

	candStats = dedupeCandidateStatsForDisplay(candStats, activeRouteKey)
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
		if curMediaRecv > 0 {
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
		if !connected && sessionEndedReason == "" {
			if r, b, ok := isSessionEndedQUICError(context.Cause(s.qConn.Context())); ok {
				sessionEndedReason = r
				sessionEndedBy = b
			}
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
	if hub := s.currentForwardHub(); hub != nil {
		fwdStatuses = hub.Statuses()
		revUnsupported = hub.ReverseForwardUnsupported()
	}
	var candOverlayIPs []string
	candOverlayIPs = append(candOverlayIPs, s.overlayIPsInit...)
	for _, cs := range candStats {
		if isOverlayRoute(cs.Kind) {
			candOverlayIPs = append(candOverlayIPs, cs.Addr)
		}
	}
	if isOverlayRoute(s.activeRoute) && s.activeAddr != "" {
		candOverlayIPs = append(candOverlayIPs, s.activeAddr)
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
		PeerHostOS:       s.peerHostOS,
		PeerHeadless:     s.peerHeadless,
		PeerScreenWidth:  s.peerScreenW,
		PeerScreenHeight: s.peerScreenH,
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
		BytesSent:                 qStats.BytesSent + mediaSent,
		BytesReceived:             qStats.BytesReceived + mediaRecv,
		HostUpdating:              hostUpdating,
		HostUpdatingReason:        hostUpdatingReason,
		SessionEndedReason:        sessionEndedReason,
		SessionEndedBy:            sessionEndedBy,
		PortForwardStatuses:       fwdStatuses,
		ReverseForwardUnsupported: revUnsupported,
		OverlayIPs:                NormalizeOverlayHintIPs(candOverlayIPs, maxOverlayHintIPs),
		IdleStandby:               s.idleStandby.Load(),
		PunchStrength:             func() string { ps, _ := s.PunchStrengthState(); return ps }(),
		PunchStrengthUpdatedAtMs:  s.punchStrengthUpdatedAtMs.Load(),
		Error:                     errMsg,
	}
}

func (s *ClientSession) currentForwardHub() *PortForwardHub {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	hub := s.fwdHub
	s.mu.Unlock()
	return hub
}

// ForwardHub returns the session's current PortForwardHub.
func (s *ClientSession) ForwardHub() *PortForwardHub {
	return s.currentForwardHub()
}

// SetForwardHub replaces the session's PortForwardHub reference without claiming its lifecycle.
func (s *ClientSession) SetForwardHub(hub *PortForwardHub) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.fwdHub = hub
	s.ownsFwdHub = false
	s.mu.Unlock()
}

// SetPortForwardRules updates forward and reverse TCP port mappings live for this session.
func (s *ClientSession) SetPortForwardRules(rules []PortForwardRule) ([]PortForwardRuleStatus, error) {
	hub := s.currentForwardHub()
	if hub == nil {
		return nil, errors.New("tunnel stopped")
	}
	if err := hub.SetRules(rules); err != nil {
		return hub.Statuses(), err
	}
	if len(rules) == 0 {
		hub.DetachSession(s)
	} else if hasEnabledPortForwardRule(rules) && !hub.IsAttachedTo(s) {
		hub.AttachSession(s)
	}
	return hub.Statuses(), nil
}

// PortForwardStatuses returns current runtime status for all configured port forward rules.
func (s *ClientSession) PortForwardStatuses() ([]PortForwardRuleStatus, bool) {
	hub := s.currentForwardHub()
	if hub == nil {
		return nil, false
	}
	return hub.Statuses(), hub.ReverseForwardUnsupported()
}

// FileHub returns the session's bidirectional file transfer hub.
func (s *ClientSession) FileHub() *FileHub {
	return s.currentFileHub()
}

func (s *ClientSession) currentFileHub() *FileHub {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	hub := s.fileHub
	s.mu.Unlock()
	return hub
}

// SetFileHub replaces the session's FileHub reference without claiming its lifecycle.
func (s *ClientSession) SetFileHub(hub *FileHub) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.fileHub = hub
	s.ownsFileHub = false
	s.mu.Unlock()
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
	defer closeQUICStreamBothHalves(st)
	var hdr [1]byte
	if _, err := io.ReadFull(st, hdr[:]); err != nil {
		return
	}
	switch hdr[0] {
	case streamTypeForwardTCP:
		if hub := s.currentForwardHub(); hub != nil {
			hub.HandleIncomingStream(s, st)
			return
		}
	case streamTypeFileCtrl:
		if hub := s.currentFileHub(); hub != nil {
			hub.HandleControlStream(st)
			return
		}
	case streamTypeFileData:
		if hub := s.currentFileHub(); hub != nil {
			hub.HandleDataStream(st)
			return
		}
	case streamTypeP2PPolicySync:
		s.handleIncomingP2PPolicySync(st)
		return
	}
}

func (s *ClientSession) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		s.CloseControlStreams()
		s.mu.Lock()
		fwdHub := s.fwdHub
		ownsFwdHub := s.ownsFwdHub
		fileHub := s.fileHub
		ownsFileHub := s.ownsFileHub
		s.mu.Unlock()
		if fwdHub != nil {
			if ownsFwdHub {
				fwdHub.Close()
			} else {
				fwdHub.DetachSession(s)
			}
		}
		if fileHub != nil {
			if ownsFileHub {
				fileHub.Close()
			} else {
				fileHub.DetachConn(s.qConn)
			}
		}
		if s.activeMux != nil {
			s.activeMux.SetNetem(NetemProfile{}, nil)
		}
		_ = s.tcpLn.Close()
		if s.streamTcpLn != nil {
			_ = s.streamTcpLn.Close()
		}
		if s.qConn != nil {
			wasOpen := s.qConn.Context().Err() == nil
			_ = s.qConn.CloseWithError(0, "client closed")
			if wasOpen {
				// Let quic-go write the CONNECTION_CLOSE datagram before closing underlying UDP sockets.
				time.Sleep(10 * time.Millisecond)
			}
		}
		s.ds.close()
		if s.lanDS != nil {
			s.lanDS.close()
		}
		if s.overlayPool != nil {
			s.overlayPool.close()
		}
	})
	return nil
}

func isPrivateOrLoopbackIPv4(ip net.IP) bool {
	if ip == nil {
		return true
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return true
	}
	return ip4.IsLoopback() || ip4.IsPrivate() || ip4.IsLinkLocalUnicast() || ip4.IsLinkLocalMulticast() || ip4.IsUnspecified()
}

func collectDirectV4TargetsFromProbed(candidates []probedRoute) []*net.UDPAddr {
	var wanTargets []*net.UDPAddr
	var lanTargets []*net.UDPAddr
	seen := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		if isRelayRoute(c.cand.Kind) {
			continue
		}
		norm := normalizeUDPAddr(c.addr)
		if norm == nil || norm.Port <= 0 {
			continue
		}
		ip4 := norm.IP.To4()
		if ip4 == nil || ip4.IsUnspecified() || ip4.IsMulticast() {
			continue
		}
		k := norm.String()
		if seen[k] {
			continue
		}
		seen[k] = true
		if isPrivateOrLoopbackIPv4(ip4) {
			lanTargets = append(lanTargets, norm)
		} else {
			wanTargets = append(wanTargets, norm)
		}
	}
	out := make([]*net.UDPAddr, 0, len(wanTargets)+len(lanTargets))
	out = append(out, wanTargets...)
	out = append(out, lanTargets...)
	return out
}

func finishPrePunchedSession(
	ctx context.Context,
	cancel context.CancelFunc,
	cfg ClientConfig,
	identity *DeviceIdentity,
	preDS *dualStackTransport,
	lanDS *dualStackTransport,
	wifiHint AndroidWifiHint,
	qMux *mediaMuxPacketConn,
	qc *quic.Conn,
	preRemote *net.UDPAddr,
	preRtt float64,
	expectedHostFP string,
	verifiedHostFP string,
	peerMeta clientPeerMetaResult,
	allSrvNames []string,
	effRelays []RelayServerEntry,
	srv4 []*net.UDPAddr,
	srv6 []*net.UDPAddr,
	srvSecrets map[string]string,
	initialRelayOrder map[string]int,
	initialRelayNames map[string]string,
	p2pOnlySrvs map[string]bool,
	relaySiblings map[string][]string,
	replay *ReplayGuard,
) (*ClientSession, error) {
	if replay == nil {
		replay = &ReplayGuard{}
	}
	if verifiedHostFP == "" {
		if fp, fpErr := extractPeerCertFingerprint(qc); fpErr == nil {
			verifiedHostFP = fp
		}
	}
	tcpLn, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("绑定本地转发端口失败: %w", err)
	}
	streamTcpLn, err := net.Listen("tcp", cfg.StreamListenAddr)
	if err != nil {
		_ = tcpLn.Close()
		return nil, fmt.Errorf("绑定本地串流转发端口失败: %w", err)
	}

	normRemote := normalizeUDPAddr(preRemote)
	if normRemote == nil {
		normRemote = preRemote
	}
	activeRoute := classifyDirectCandidateKind(RouteP2PV4, normRemote)
	activeAddr := normRemote.String()
	activeFamily := addrFamily(normRemote)
	modeLabel := routeDisplayLabel(activeRoute)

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

	now := time.Now()
	routeMap := make(map[string]*routeMonitorState, 1+len(srv4)+len(srv6))
	activeRK := routeKey(activeRoute, activeAddr)
	routeMap[activeRK] = &routeMonitorState{
		cand:       CandidateEndpoint{Kind: activeRoute, Addr: activeAddr},
		addr:       copyUDPAddr(normRemote),
		rttMs:      preRtt,
		score:      preRtt,
		reachable:  true,
		lastSeenAt: now,
	}
	for _, sa := range srv4 {
		if nsa := normalizeUDPAddr(sa); nsa != nil {
			rk := routeKey(RouteRelayV4, nsa.String())
			routeMap[rk] = &routeMonitorState{
				cand:          CandidateEndpoint{Kind: RouteRelayV4, Addr: nsa.String()},
				addr:          copyUDPAddr(nsa),
				relayDisabled: isRelayEndpointDisabled(nsa.String(), nil, p2pOnlySrvs, nil),
			}
		}
	}
	for _, sa := range srv6 {
		if nsa := normalizeUDPAddr(sa); nsa != nil {
			rk := routeKey(RouteRelayV6, nsa.String())
			routeMap[rk] = &routeMonitorState{
				cand:          CandidateEndpoint{Kind: RouteRelayV6, Addr: nsa.String()},
				addr:          copyUDPAddr(nsa),
				relayDisabled: isRelayEndpointDisabled(nsa.String(), nil, p2pOnlySrvs, nil),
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
		cfg:                cfg,
		identity:           identity,
		ds:                 preDS,
		lanDS:              lanDS,
		wifiHint:           wifiHint,
		activeMux:          qMux,
		qConn:              qc,
		tcpLn:              tcpLn,
		streamTcpLn:        streamTcpLn,
		fwdHub:             fwdHub,
		ownsFwdHub:         ownsFwdHub,
		fileHub:            fileHub,
		ownsFileHub:        ownsFileHub,
		activeMode:         ModeP2P,
		activeRoute:        activeRoute,
		activeAddr:         activeAddr,
		activeRouteKey:     activeRK,
		activeFamily:       activeFamily,
		modeLabel:          modeLabel,
		peerPublic:         qc.RemoteAddr().String(),
		hostFP:             verifiedHostFP,
		peerHostOS:         peerMeta.hostOS,
		peerHeadless:       peerMeta.headless,
		peerScreenW:        peerMeta.screenW,
		peerScreenH:        peerMeta.screenH,
		serverAddrs:        append([]string(nil), allSrvNames...),
		relayEntries:       append([]RelayServerEntry(nil), effRelays...),
		srvAddrs4:          append([]*net.UDPAddr(nil), srv4...),
		srvAddrs6:          append([]*net.UDPAddr(nil), srv6...),
		srvSecrets:         srvSecretsSnap,
		startedAt:          now,
		cancel:             cancel,
		probeRoutes:        routeMap,
		relayOrder:         relayOrderSnap,
		relayNames:         relayNamesSnap,
		p2pOnlySrvs:        copyBoolMap(p2pOnlySrvs),
		relaySiblings:      copyStringSliceMap(relaySiblings),
		relayDisabledSrvs:  make(map[string]bool),
		relayEnabledSrvs:   make(map[string]bool),
		pendingProbes:      make(map[int]pendingProbe),
		probeSeqGen:        5000,
		replay:             replay,
		aggressiveNotifyCh: make(chan struct{}, 2),
		idleNotifyCh:       make(chan struct{}, 1),
		ctrlConns:          make(map[net.Conn]struct{}),
	}
	sess.idleStandby.Store(cfg.IdleStandby)
	sess.metered.Store(cfg.MeteredNetwork)
	sess.peerEncV2.Store(qc.ConnectionState().TLS.NegotiatedProtocol == quicALPNV2)
	sess.punchStrength.Store(NormalizePunchStrength(cfg.PunchStrength, cfg.AggressivePunch))
	sess.punchStrengthUpdatedAtMs.Store(cfg.PunchStrengthUpdatedAtMs)

	handlePreCtrl := func(raw []byte, udpRemote *net.UDPAddr, _ string) {
		isLegacyCtrl := isControlPacket(raw)
		isCandEnc := !isLegacyCtrl && isCandidateEncryptedPunchPacket(raw)
		if !isLegacyCtrl && !isCandEnc {
			return
		}
		var pkt ControlPacket
		isEncPunch := false
		if isCandEnc {
			p, encOK := decodeEncryptedPunchPacket(raw, cfg.Room, "ldq-punch", cfg.Token)
			if !encOK {
				return
			}
			pkt = p
			isEncPunch = true
		} else {
			var decErr error
			pkt, decErr = decodeControlPacket(raw)
			if decErr != nil || pkt.Room != cfg.Room {
				return
			}
		}
		switch pkt.Type {
		case MsgRegistered, MsgPeerInfo:
			sec := ""
			knownSrv := false
			if sKey := normUDPAddrKey(udpRemote); sKey != "" {
				sec = srvSecretsSnap[sKey]
				if _, ok := srvSecretsSnap[sKey]; ok {
					knownSrv = true
				}
			}
			if !knownSrv {
				return
			}
			if sec != "" && !VerifyControlHMAC(&pkt, "ldq-server", sec) {
				return
			}
			if replay.CheckAndRecord("srv:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			sess.recordServerRelayCapability(udpRemote, pkt.RelayDisabled)
			if hasWireCap(pkt.WireCaps, wireCapEncPunchV2) {
				sess.peerEncV2.Store(true)
			}
			if pkt.Observed != "" {
				sess.mu.Lock()
				if sess.observedPublic == "" {
					sess.observedPublic = pkt.Observed
				}
				sess.mu.Unlock()
			}
			if pkt.PeerFP == "" || expectedHostFP == "" || NormalizeFingerprint(pkt.PeerFP) == expectedHostFP {
				sess.ingestPeerCandidates(pkt.Candidates, pkt.PeerPublic)
			}

		case MsgPunchPong:
			if replay.CheckAndRecord("punch:"+ipKeyFromAddr(udpRemote), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if !isEncPunch && !VerifyControlHMAC(&pkt, "ldq-punch", cfg.Token) {
				return
			}
			if expectedHostFP != "" && NormalizeFingerprint(pkt.CertFP) != expectedHostFP {
				return
			}
			if isEncPunch || hasWireCap(pkt.WireCaps, wireCapEncPunchV2) {
				sess.peerEncV2.Store(true)
			}
			sess.handleMonitorPong(pkt, time.Now())

		case MsgPunchPing:
			scope := "punch:" + ipKeyFromAddr(udpRemote)
			if pkt.AggressivePunch && pkt.PunchID != "" {
				scope = "apunch:" + ipKeyFromAddr(udpRemote) + ":" + sanitizePunchID(pkt.PunchID)
			}
			if replay.CheckAndRecord(scope, pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if !isEncPunch && !VerifyControlHMAC(&pkt, "ldq-punch", cfg.Token) {
				return
			}
			if expectedHostFP != "" && NormalizeFingerprint(pkt.CertFP) != expectedHostFP {
				return
			}
			if isEncPunch || hasWireCap(pkt.WireCaps, wireCapEncPunchV2) {
				sess.peerEncV2.Store(true)
			}
			pong := ControlPacket{
				Type:       MsgPunchPong,
				Room:       cfg.Room,
				Role:       "client",
				Mode:       ModeP2P,
				ProbeRoute: pkt.ProbeRoute,
				CertFP:     identity.Fingerprint,
				Seq:        pkt.Seq,
				SentNs:     pkt.SentNs,
				PunchID:    pkt.PunchID,
			}
			if rawPong, eErr := encodePunchPacketCompat(pong, "ldq-punch", cfg.Token, isEncPunch || sess.peerEncV2.Load()); eErr == nil {
				if dst := normalizeUDPAddr(udpRemote); dst != nil {
					if lanDS != nil && isLANAddrForDS(dst, lanDS) {
						_ = lanDS.writeRaw(rawPong, dst)
					} else {
						_ = preDS.writeRaw(rawPong, dst)
					}
				}
			}
		}
	}
	preDS.startControlLoops(ctx, handlePreCtrl)
	if lanDS != nil {
		lanDS.startControlLoops(ctx, handlePreCtrl)
	}

	go func() {
		select {
		case <-qc.Context().Done():
			cause := context.Cause(qc.Context())
			if isHostUpdatingQUICError(cause) {
				sess.markHostUpdating(HostUpdatingReason)
			} else if endReason, endBy, ok := isSessionEndedQUICError(cause); ok {
				sess.markSessionEnded(endReason, endBy)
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
	go sess.aggressiveUpgradeLoop(ctx)
	go sess.sendKeepaliveJoin()
	go sess.SyncPunchStrengthToPeer()
	if !cfg.DeferForwardHubAttach && (!cfg.IdleStandby || cfg.ForwardHub != nil || hasEnabledPortForwardRule(cfg.PortForwardRules)) {
		fwdHub.AttachSession(sess)
	}
	if !cfg.DeferFileHubAttach {
		fileHub.AttachConn(qc, verifiedHostFP, cfg.Room)
	}
	return sess, nil
}

func isLANAddrForDS(ua *net.UDPAddr, lanDS *dualStackTransport) bool {
	if ua == nil || lanDS == nil {
		return false
	}
	if ua.IP.To4() != nil {
		return lanDS.hasV4() && (ua.IP.IsPrivate() || ua.IP.IsLoopback() || ua.IP.IsLinkLocalUnicast())
	}
	return lanDS.hasV6() && isSameLANIPWithPrefixes(ua.IP, collectLocalIPv6Prefixes())
}

func (s *ClientSession) bothHavePublicV6() bool {
	if s == nil || s.ds == nil || !s.ds.hasV6() || len(collectLocalIPv6Prefixes()) == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.probeRoutes {
		if st != nil && !isRelayRoute(st.cand.Kind) && st.addr != nil && isGlobalUnicastIPv6(st.addr.IP) {
			return true
		}
	}
	return false
}

func (s *ClientSession) effectivePunchStrength() string {
	if s == nil {
		return PunchStrengthNone
	}
	bothPubV6 := s.bothHavePublicV6()
	s.mu.Lock()
	rawStrength, _ := s.punchStrength.Load().(string)
	if rawStrength == "" {
		rawStrength = s.cfg.PunchStrength
	}
	legacyAgg := s.cfg.AggressivePunch
	prewarmMode := s.cfg.IdlePrewarmMode
	s.mu.Unlock()
	return EffectivePunchStrength(rawStrength, legacyAgg, s.idleStandby.Load(), s.metered.Load(), prewarmMode, bothPubV6)
}

func (s *ClientSession) SetMeteredNetwork(metered bool) {
	if s == nil {
		return
	}
	s.metered.Store(metered)
}

func (s *ClientSession) SetPunchStrength(strength string) {
	if s == nil {
		return
	}
	norm := NormalizePunchStrength(strength, true)
	s.punchStrength.Store(norm)
	s.SetAggressivePunch(norm != PunchStrengthNone && norm != PunchStrengthGentle)
}

func (s *ClientSession) SetAggressivePunch(enabled bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.cfg.AggressivePunch = enabled
	if !enabled {
		if s.aggressiveUpgradeReady && isRelayRoute(s.activeRoute) {
			s.suggestSwitch = false
			s.recRoute = ""
			s.recAddr = ""
			s.switchReason = ""
		}
		s.aggressiveUpgradeReady = false
		clearPrePunchedSocket(s.cfg.Room, s.hostFP)
	}
	ch := s.aggressiveNotifyCh
	s.mu.Unlock()
	if enabled && ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *ClientSession) aggressiveUpgradeLoop(ctx context.Context) {
	if s == nil {
		return
	}
	activeBackoffs := []time.Duration{
		4 * time.Second,
		15 * time.Second,
		35 * time.Second,
		75 * time.Second,
		150 * time.Second,
	}
	idleBackoffs := []time.Duration{
		10 * time.Second,
		30 * time.Second,
		75 * time.Second,
		150 * time.Second,
		300 * time.Second,
	}
	pickBackoff := func(idx int) time.Duration {
		list := activeBackoffs
		if s.idleStandby.Load() {
			list = idleBackoffs
		}
		if idx < 0 {
			idx = 0
		}
		if idx >= len(list) {
			idx = len(list) - 1
		}
		return list[idx]
	}
	const maxConsecutiveUpgradeFailures = 5
	backoffIdx := 0
	consecutiveFails := 0

	waitNext := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-s.aggressiveNotifyCh:
			backoffIdx = 0
			consecutiveFails = 0
			return true
		case <-t.C:
			return true
		}
	}

	if !waitNext(pickBackoff(0)) {
		return
	}

	for ctx.Err() == nil {
		s.mu.Lock()
		enabled := s.cfg.AggressivePunch
		mode := s.cfg.Mode
		activeRoute := s.activeRoute
		hostFP := s.hostFP
		debugNetem := s.debugNetemPreset
		alreadyReady := s.aggressiveUpgradeReady
		s.mu.Unlock()

		if !enabled || mode != ModeP2P || !isRelayRoute(activeRoute) || hostFP == "" || debugNetem != "" {
			backoffIdx = 0
			consecutiveFails = 0
			if !waitNext(5 * time.Second) {
				return
			}
			continue
		}

		if hasPrePunchedSocket(s.cfg.Room, hostFP) {
			consecutiveFails = 0
			if !alreadyReady {
				s.mu.Lock()
				s.aggressiveUpgradeReady = true
				s.mu.Unlock()
			}
			if !waitNext(4 * time.Second) {
				return
			}
			continue
		}

		if alreadyReady {
			s.mu.Lock()
			if s.aggressiveUpgradeReady && isRelayRoute(s.activeRoute) && !hasPrePunchedSocket(s.cfg.Room, hostFP) {
				s.aggressiveUpgradeReady = false
				s.suggestSwitch = false
				s.recRoute = ""
				s.recAddr = ""
				s.switchReason = ""
			}
			s.mu.Unlock()
		}

		if consecutiveFails >= maxConsecutiveUpgradeFailures {
			// Instead of giving up permanently, switch to a low-frequency recovery cadence so
			// network/NAT changes still heal automatically without spamming packets.
			recoveryWait := 5 * time.Minute
			if s.idleStandby.Load() {
				recoveryWait = 15 * time.Minute
			}
			if !waitNext(recoveryWait) {
				return
			}
			continue
		}

		s.runOneAggressiveUpgradeRound(ctx, hostFP)

		if hasPrePunchedSocket(s.cfg.Room, hostFP) {
			consecutiveFails = 0
			if !waitNext(5 * time.Second) {
				return
			}
			continue
		}

		consecutiveFails++
		if backoffIdx < len(activeBackoffs)-1 {
			backoffIdx++
		}
		if !waitNext(pickBackoff(backoffIdx)) {
			return
		}
	}
}

func (s *ClientSession) runOneAggressiveUpgradeRound(ctx context.Context, hostFP string) {
	if s == nil || s.qConn == nil || s.qConn.Context().Err() != nil {
		return
	}
	rawStrength, _ := s.punchStrength.Load().(string)
	if rawStrength == "" {
		rawStrength = s.cfg.PunchStrength
	}
	normStrength := NormalizePunchStrength(rawStrength, s.cfg.AggressivePunch)
	effStrength := s.effectivePunchStrength()
	if effStrength == PunchStrengthNone {
		return
	}
	manualEscalate := effStrength == PunchStrengthAggressive && normStrength == PunchStrengthAggressive
	isGentle := manualEscalate || effStrength == PunchStrengthGentle
	useEnc := s.peerEncV2.Load()
	wireVer := 0
	if useEnc {
		wireVer = 2
	}
	baseCtx := ctx
	ctx = withPunchWireOpts(baseCtx, useEnc, isGentle)

	s.mu.Lock()
	cfg := s.cfg
	natRes := s.clientNAT
	curHostNAT := s.hostNAT
	obsPub := s.observedPublic
	srv4Copy := append([]*net.UDPAddr(nil), s.srvAddrs4...)
	srvSecretsCopy := make(map[string]string, len(s.srvSecrets))
	for k, v := range s.srvSecrets {
		srvSecretsCopy[k] = v
	}
	qConn := s.qConn
	ds := s.ds
	s.mu.Unlock()

	stunSpecs := cfg.STUNProbeAddrs
	if stunSpecs == nil {
		stunSpecs = defaultSTUNProbeAddrs
	}
	s.mu.Lock()
	stunLocalCopy := append([]string(nil), s.stunLocalAddrs...)
	s.mu.Unlock()
	if len(stunLocalCopy) == 0 && ds != nil && ds.hasV4() && len(stunSpecs) > 0 && !hasLoopbackUDPAddr(srv4Copy) {
		muxCtx, muxCancel := context.WithTimeout(ctx, 480*time.Millisecond)
		obs, _, _ := probeSTUNTargetsViaMux(muxCtx, ds, cfg.BindIP, stunSpecs, nil, 380*time.Millisecond)
		muxCancel()
		if len(obs) > 0 {
			var raw []string
			for _, o := range obs {
				if o != nil {
					raw = append(raw, o.String())
				}
			}
			stunLocalCopy = collectDistinctPublicEndpointStrings(raw, 6)
			if len(stunLocalCopy) > 0 {
				s.mu.Lock()
				s.stunLocalAddrs = append([]string(nil), stunLocalCopy...)
				s.mu.Unlock()
			}
		}
	}
	if natRes.Kind == "" || natRes.Kind == NATUnknown {
		var extraSrv *net.UDPAddr
		extraSec := ""
		if len(srv4Copy) > 0 {
			extraSrv = srv4Copy[0]
			extraSec = srvSecretsCopy[normUDPAddrKey(extraSrv)]
		}
		natRes = detectNATWithFallback(ctx, cfg.BindIP, nil, extraSrv, cfg.Room, s.identity.Fingerprint, extraSec, stunSpecs)
		s.mu.Lock()
		s.clientNAT = natRes
		s.mu.Unlock()
	}

	buildCoordLocalAddrs := func(extra []string) []string {
		var raw []string
		raw = append(raw, extra...)
		raw = append(raw, stunLocalCopy...)
		raw = append(raw, natRes.ObservedAddrs...)
		return collectDistinctPublicEndpointStrings(raw, 8)
	}

	sendStreamCoord := func(plan AggressivePunchPlan, coordLocalAddrs []string) ([]CandidateEndpoint, *NATDetectionResult, bool) {
		if qConn == nil || qConn.Context().Err() != nil {
			return nil, nil, false
		}
		stCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		st, err := qConn.OpenStreamSync(stCtx)
		if err != nil {
			return nil, nil, false
		}
		defer closeQUICStreamBothHalves(st)
		_ = st.SetDeadline(time.Now().Add(2500 * time.Millisecond))
		if _, err := st.Write([]byte{streamTypePunchCoord}); err != nil {
			return nil, nil, false
		}
		if err := writeLenPrefixedJSON(st, punchCoordStreamReq{Plan: plan, LocalAddrs: coordLocalAddrs}); err != nil {
			return nil, nil, false
		}
		var resp punchCoordStreamResp
		if err := readLenPrefixedJSON(st, &resp); err != nil {
			return nil, nil, false
		}
		return resp.Candidates, resp.HostNat, resp.Ok
	}

	sendUDPCoord := func(plan AggressivePunchPlan, coordLocalAddrs []string) {
		if ds == nil || len(srv4Copy) == 0 {
			return
		}
		for _, sa := range srv4Copy {
			if sa == nil {
				continue
			}
			sec := srvSecretsCopy[normUDPAddrKey(sa)]
			pkt := ControlPacket{
				Type:            MsgPunchCoord,
				Room:            cfg.Room,
				Role:            "client",
				Mode:            ModeP2P,
				CertFP:          s.identity.Fingerprint,
				PeerFP:          hostFP,
				PunchID:         plan.PunchID,
				PunchPlan:       &plan,
				AggressivePunch: true,
				LocalAddrs:      coordLocalAddrs,
			}
			signServerControlPacket(&pkt, sec)
			SignPunchCoordPacket(&pkt, cfg.Token)
			_ = ds.writeControl(pkt, sa)
		}
	}

	// Discover fresh direct candidates and host NAT classification over the active QUIC relay stream.
	if freshCands, discHostNAT, ok := sendStreamCoord(AggressivePunchPlan{
		Action:  "discover",
		PunchID: NewNonceHex()[:16],
	}, buildCoordLocalAddrs(nil)); ok {
		if len(freshCands) > 0 {
			s.ingestPeerCandidates(freshCands, "")
		}
		if discHostNAT != nil && discHostNAT.Kind != "" {
			curHostNAT = *discHostNAT
			s.mu.Lock()
			s.hostNAT = curHostNAT
			s.mu.Unlock()
		}
	}

	collectSessionDirectV4Targets := func() []*net.UDPAddr {
		s.mu.Lock()
		var probed []probedRoute
		for _, st := range s.probeRoutes {
			if st == nil || st.addr == nil {
				continue
			}
			probed = append(probed, probedRoute{cand: st.cand, addr: st.addr})
		}
		s.mu.Unlock()
		return collectDirectV4TargetsFromProbed(probed)
	}

	directTargets := collectSessionDirectV4Targets()
	if len(directTargets) == 0 {
		return
	}

	var srvProbe *net.UDPAddr
	srvProbeSec := ""
	if len(srv4Copy) > 0 {
		srvProbe = srv4Copy[0]
		srvProbeSec = srvSecretsCopy[normUDPAddrKey(srvProbe)]
	}

	type stepSpec struct {
		act            string
		reverse        bool
		poolSz         int
		span           int
		stepDir        int
		round          int
		dur            time.Duration
		hostFirstDelay time.Duration
	}
	var steps []stepSpec
	hostHasMultiEgress := len(collectHostSeedsForReverse(curHostNAT, directTargets)) > 1
	switch {
	case (curHostNAT.Kind == NATEasySymInc || curHostNAT.Kind == NATEasySymDec) && natRes.Kind != NATHardSym:
		steps = []stepSpec{
			{act: "reverse_easy", reverse: true, span: 120, stepDir: curHostNAT.StepDir, round: 1, dur: 2400 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
			{act: "burst", poolSz: 12, span: 64, stepDir: 0, round: 2, dur: 2200 * time.Millisecond, hostFirstDelay: 240 * time.Millisecond},
			{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 3, dur: 4200 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
		}
	case curHostNAT.Kind == NATHardSym:
		steps = []stepSpec{
			{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 1, dur: 4200 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
			{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 2, dur: 4200 * time.Millisecond},
		}
	case natRes.Kind == NATEasySymInc:
		if hostHasMultiEgress {
			steps = []stepSpec{
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 1, dur: 4000 * time.Millisecond},
				{act: "easy_sym", poolSz: 16, span: 160, stepDir: 1, round: 1, dur: 2500 * time.Millisecond},
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 2, dur: 4000 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
			}
		} else {
			steps = []stepSpec{
				{act: "easy_sym", poolSz: 16, span: 160, stepDir: 1, round: 1, dur: 2500 * time.Millisecond},
				{act: "burst", poolSz: 12, span: 64, stepDir: 0, round: 2, dur: 2200 * time.Millisecond, hostFirstDelay: 240 * time.Millisecond},
				{act: "hard_sym", poolSz: 64, span: 960, stepDir: 0, round: 3, dur: 4500 * time.Millisecond},
			}
		}
	case natRes.Kind == NATEasySymDec:
		if hostHasMultiEgress {
			steps = []stepSpec{
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 1, dur: 4000 * time.Millisecond},
				{act: "easy_sym", poolSz: 16, span: 160, stepDir: -1, round: 1, dur: 2500 * time.Millisecond},
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 2, dur: 4000 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
			}
		} else {
			steps = []stepSpec{
				{act: "easy_sym", poolSz: 16, span: 160, stepDir: -1, round: 1, dur: 2500 * time.Millisecond},
				{act: "burst", poolSz: 12, span: 64, stepDir: 0, round: 2, dur: 2200 * time.Millisecond, hostFirstDelay: 240 * time.Millisecond},
				{act: "hard_sym", poolSz: 64, span: 960, stepDir: 0, round: 3, dur: 4500 * time.Millisecond},
			}
		}
	case natRes.Kind == NATCone:
		if hostHasMultiEgress {
			steps = []stepSpec{
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 1, dur: 4000 * time.Millisecond},
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 2, dur: 4000 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
				{act: "burst", poolSz: 12, span: 64, stepDir: 0, round: 3, dur: 2200 * time.Millisecond, hostFirstDelay: 240 * time.Millisecond},
			}
		} else {
			steps = []stepSpec{
				{act: "burst", poolSz: 12, span: 64, stepDir: 0, round: 1, dur: 2000 * time.Millisecond, hostFirstDelay: 240 * time.Millisecond},
				{act: "reverse_easy", reverse: true, span: 96, stepDir: 0, round: 2, dur: 2000 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 3, dur: 3800 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
				{act: "easy_sym", poolSz: 24, span: 160, stepDir: 1, round: 4, dur: 2400 * time.Millisecond},
			}
		}
	default:
		if hostHasMultiEgress {
			steps = []stepSpec{
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 1, dur: 4200 * time.Millisecond},
				{act: "hard_sym", poolSz: 64, span: 960, stepDir: 0, round: 1, dur: 4200 * time.Millisecond},
				{act: "host_pool", reverse: true, span: 1280, stepDir: 0, round: 2, dur: 4200 * time.Millisecond, hostFirstDelay: 220 * time.Millisecond},
			}
		} else {
			steps = []stepSpec{
				{act: "burst", poolSz: 12, span: 64, stepDir: 0, round: 1, dur: 2200 * time.Millisecond, hostFirstDelay: 240 * time.Millisecond},
				{act: "hard_sym", poolSz: 64, span: 960, stepDir: 0, round: 2, dur: 4800 * time.Millisecond},
			}
		}
	}

	buildCoordSender := func(pid string, stp stepSpec, seed uint32, coordSpan int) func(pubIP string, basePort int, extraAddrs []string) {
		return func(pubIP string, basePort int, extraAddrs []string) {
			effPub := pubIP
			if effPub == "" {
				effPub = natRes.PublicIP
			}
			if effPub == "" {
				effPub = extractIPv4FromObserved(obsPub)
			}
			effBase := basePort
			if effBase <= 0 {
				effBase = natRes.BasePort
			}
			plan := AggressivePunchPlan{
				Action:     stp.act,
				PunchID:    pid,
				ClientNat:  natRes.Kind,
				PublicIP:   effPub,
				BasePort:   effBase,
				StepDir:    stp.stepDir,
				PortSpan:   coordSpan,
				Round:      stp.round,
				PortSeed:   seed,
				DurationMs: int(stp.dur.Milliseconds()),
				WireVer:    wireVer,
			}
			coordLocalAddrs := buildCoordLocalAddrs(extraAddrs)
			go sendStreamCoord(plan, coordLocalAddrs)
			sendUDPCoord(plan, coordLocalAddrs)
		}
	}

	runSteps := func(gentlePass bool) bool {
		passCtx := withPunchWireOpts(baseCtx, useEnc, gentlePass)
		passSteps := steps
		if gentlePass && len(passSteps) > 1 {
			passSteps = passSteps[:1]
		}
		isIdleUpgrade := gentlePass

		for _, stp := range passSteps {
			if passCtx.Err() != nil {
				return false
			}
			effNow := s.effectivePunchStrength()
			s.mu.Lock()
			stillOn := effNow != PunchStrengthNone && isRelayRoute(s.activeRoute)
			if s.hostNAT.Kind != "" && s.hostNAT.Kind != NATUnknown {
				curHostNAT = s.hostNAT
			}
			s.mu.Unlock()
			if !stillOn {
				return true
			}
			if latest := collectSessionDirectV4Targets(); len(latest) > 0 {
				directTargets = latest
			}

			if isIdleUpgrade {
				if stp.span > 960 {
					stp.span = 960
				}
				if stp.poolSz > 64 {
					stp.poolSz = 64
				}
				if stp.dur > 2600*time.Millisecond {
					stp.dur = 2600 * time.Millisecond
				}
			}

			pid := NewNonceHex()[:16]
			var seedBytes [4]byte
			_, _ = rand.Read(seedBytes[:])
			seed := binary.BigEndian.Uint32(seedBytes[:])

			var res *aggressivePoolResult
			var err error
			stepCtx := passCtx
			if stp.hostFirstDelay > 0 {
				stepCtx = withPunchHostFirstDelay(passCtx, stp.hostFirstDelay)
			}
			if stp.reverse {
				scanAct := "easy_sym"
				coordSpan := stp.span
				if stp.act == "host_pool" {
					scanAct = "host_pool"
					if isIdleUpgrade {
						coordSpan = 160
					} else {
						coordSpan = aggressiveHostPoolMaxSize
					}
				}
				buildUpgradeScan := func() ([]*net.UDPAddr, string) {
					s.mu.Lock()
					hn := s.hostNAT
					s.mu.Unlock()
					if hn.Kind != "" && hn.Kind != NATUnknown {
						curHostNAT = hn
					}
					if latest := collectSessionDirectV4Targets(); len(latest) > 0 {
						directTargets = latest
					}
					seeds := collectHostSeedsForReverse(curHostNAT, directTargets)
					if len(seeds) == 0 {
						return nil, ""
					}
					addrs, uSeeds := buildMultiTargetReverseScanAddrs(seeds, scanAct, stp.stepDir, stp.span, stp.round, seed)
					return addrs, joinHostSeedSig(uSeeds)
				}
				scanAddrs, _ := buildUpgradeScan()
				if len(scanAddrs) == 0 {
					continue
				}
				var refreshFn func() ([]*net.UDPAddr, string)
				if stp.act == "host_pool" {
					refreshFn = buildUpgradeScan
				}
				res, err = runReverseAggressiveScanTargetsDynamicWithPurpose(
					stepCtx,
					cfg.BindIP,
					stp.dur,
					cfg.Room,
					s.identity.Fingerprint,
					hostFP,
					"ldq-punch",
					cfg.Token,
					pid,
					scanAddrs,
					stp.act == "host_pool",
					srvProbe,
					srvProbeSec,
					stunSpecs,
					buildCoordSender(pid, stp, seed, coordSpan),
					refreshFn,
				)
			} else {
				res, err = runAggressivePunchPoolMultiMappedWithPurpose(
					stepCtx,
					cfg.BindIP,
					stp.poolSz,
					stp.dur,
					cfg.Room,
					s.identity.Fingerprint,
					hostFP,
					"ldq-punch",
					cfg.Token,
					pid,
					directTargets,
					srvProbe,
					srvProbeSec,
					stunSpecs,
					buildCoordSender(pid, stp, seed, stp.span),
				)
			}
			if err != nil || res == nil || res.conn == nil || res.remote == nil {
				continue
			}

			routeKind := classifyDirectCandidateKind(RouteP2PV4, res.remote)
			parkPrePunchedSocketWithEnc(cfg.Room, hostFP, res.conn, res.remote, routeKind, s.identity.Fingerprint, cfg.Token, res.rttMs, res.encrypted)

			norm := normalizeUDPAddr(res.remote)
			if norm == nil {
				norm = res.remote
			}
			addrStr := norm.String()
			rk := routeKey(routeKind, addrStr)

			effAfter := s.effectivePunchStrength()
			s.mu.Lock()
			if existing, ok := s.probeRoutes[rk]; ok && existing != nil {
				existing.rttMs = res.rttMs
				existing.lossPct = 0
				existing.score = res.rttMs
				existing.reachable = true
				existing.lastSeenAt = time.Now()
			} else {
				s.probeRoutes[rk] = &routeMonitorState{
					cand:       CandidateEndpoint{Kind: routeKind, Addr: addrStr},
					addr:       copyUDPAddr(norm),
					rttMs:      res.rttMs,
					score:      res.rttMs,
					reachable:  true,
					lastSeenAt: time.Now(),
				}
			}
			if effAfter != PunchStrengthNone && isRelayRoute(s.activeRoute) {
				s.aggressiveUpgradeReady = true
				s.suggestSwitch = true
				s.suggestRelay = false
				s.recRoute = routeKind
				s.recAddr = addrStr
				s.switchReason = fmt.Sprintf("强力 P2P 打洞成功，升级为%s (%.0fms)", routeDisplayLabel(routeKind), res.rttMs)
			}
			s.mu.Unlock()

			log.Printf("[client] 🔁 后台强力 P2P 打洞打通 %s (%s, RTT=%.1fms)，准备无感升级", routeKind, addrStr, res.rttMs)
			return true
		}
		return false
	}

	if manualEscalate {
		if runSteps(true) {
			return
		}
		if baseCtx.Err() == nil {
			log.Printf("[client] 温和升级未命中，按手动「强力」设置自动升级全速强力打洞")
			_ = runSteps(false)
		}
		return
	}
	_ = runSteps(isGentle)
}

func extractIPv4FromObserved(raw string) string {
	for _, part := range strings.Split(raw, ",") {
		clean := strings.TrimSpace(part)
		if clean == "" {
			continue
		}
		host := clean
		if h, _, err := net.SplitHostPort(clean); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		if ip := net.ParseIP(host); ip != nil {
			if ip4 := ip.To4(); ip4 != nil && !ip4.IsUnspecified() {
				return ip4.String()
			}
		}
	}
	return ""
}
