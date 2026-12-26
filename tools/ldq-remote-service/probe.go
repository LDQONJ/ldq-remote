package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type HostProbeTarget struct {
	ProfileID        string             `json:"profileId"`
	TransportMode    string             `json:"transportMode"` // P2P_FIRST | RELAY_ONLY | DIRECT_TCP
	Host             string             `json:"host,omitempty"`
	Port             int                `json:"port,omitempty"`
	ServerAddr       string             `json:"serverAddr,omitempty"`
	RelayServers     []RelayServerEntry `json:"relayServers,omitempty"`
	Room             string             `json:"room,omitempty"`
	Token            string             `json:"token,omitempty"`
	ServerToken      string             `json:"serverToken,omitempty"`
	PeerFingerprint  string             `json:"peerFingerprint,omitempty"`
	PeerPairedAtMs   int64              `json:"peerPairedAtMs,omitempty"`
	IdentityDir             string   `json:"identityDir,omitempty"`
	BindIP                  string   `json:"bindIP,omitempty"`
	LanDiscoveryPort        int      `json:"lanDiscoveryPort,omitempty"`
	OverlayHintIPs          []string `json:"overlayHintIps,omitempty"`
	ForceOverlayScan        bool     `json:"forceOverlayScan,omitempty"`
	DisableOverlayDiscovery bool     `json:"disableOverlayDiscovery,omitempty"`
}

type HostProbeResult struct {
	ProfileID         string                 `json:"profileId"`
	Online            bool                   `json:"online"`
	LatencyMs         int64                  `json:"latencyMs,omitempty"`
	ProbeRoute        string                 `json:"probeRoute,omitempty"` // "lan" | "overlay" | "p2p" | "relay" | "direct"
	HostLastSeenMs    int64                  `json:"hostLastSeenMs,omitempty"`
	HostName          string                 `json:"hostName,omitempty"`
	WallpaperHash     string                 `json:"wallpaperHash,omitempty"`
	HostOS            string                 `json:"hostOs,omitempty"`
	Headless          bool                   `json:"headless,omitempty"`
	ScreenWidth       int                       `json:"screenWidth,omitempty"`
	ScreenHeight      int                       `json:"screenHeight,omitempty"`
	VideoEncoders     *VideoEncoderCapabilities `json:"videoEncoders,omitempty"`
	ActiveControllers []RemoteControllerInfo    `json:"activeControllers,omitempty"`
	ControlDenied       bool                   `json:"controlDenied,omitempty"`
	IdleAccessDenied    bool                   `json:"idleAccessDenied,omitempty"`
	IdleTerminalAllowed bool                   `json:"idleTerminalAllowed,omitempty"`
	PeerUnpaired        bool                   `json:"peerUnpaired,omitempty"`
	PeerUnpairedAtMs  int64                  `json:"peerUnpairedAtMs,omitempty"`
	PeerFP            string                 `json:"peerFingerprint,omitempty"`
	ServerAddrs       []string               `json:"serverAddrs,omitempty"`
	RelayServers      []RelayServerEntry     `json:"relayServers,omitempty"`
	RelayDisabled     bool                   `json:"relayDisabled,omitempty"`
	DirectAddr        string                 `json:"directAddr,omitempty"`
	OverlayIPs        []string               `json:"overlayIps,omitempty"`
	Error             string                 `json:"error,omitempty"`
}

var probeIdentityCache sync.Map // stateDir -> fingerprint

func resolveProbeClientFP(identityDir string) string {
	fp, _ := resolveProbeClientIdentity(identityDir)
	return fp
}

func resolveProbeClientIdentity(identityDir string) (string, bool) {
	dir := strings.TrimSpace(identityDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	if cached, ok := probeIdentityCache.Load(dir); ok {
		if fp, ok2 := cached.(string); ok2 && len(fp) == 64 {
			return fp, true
		}
	}
	if id, err := LoadOrCreateIdentity(filepath.Join(dir, "client_identity.json"), "ldq-rdp-client"); err == nil && len(id.Fingerprint) == 64 {
		probeIdentityCache.Store(dir, id.Fingerprint)
		return id.Fingerprint, true
	}
	return strings.Repeat("a", 64), false
}

// ProbeRemoteHosts performs lightweight parallel reachability checks across saved tunnel
// (via read-only MsgHostStatusQuery to the relay server) and DIRECT_TCP targets.
func ProbeRemoteHosts(parentCtx context.Context, targets []HostProbeTarget) []HostProbeResult {
	results := make([]HostProbeResult, len(targets))
	if len(targets) == 0 {
		return results
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(parentCtx, 1600*time.Millisecond)
	defer cancel()

	var (
		mu              sync.Mutex
		wg              sync.WaitGroup
		tunnelIndices   []int
	)
	tunnelResults := make([]HostProbeResult, len(targets))

	for i := range targets {
		results[i].ProfileID = targets[i].ProfileID
		mode := strings.ToUpper(strings.TrimSpace(targets[i].TransportMode))
		if mode == "DIRECT_TCP" {
			idx := i
			t := targets[i]
			if (strings.TrimSpace(t.ServerAddr) != "" || len(t.RelayServers) > 0 || strings.TrimSpace(t.Token) != "") && strings.TrimSpace(t.Room) != "" {
				tunnelIndices = append(tunnelIndices, i)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				host := strings.TrimSpace(t.Host)
				if host == "" {
					mu.Lock()
					results[idx].Error = "missing direct host"
					mu.Unlock()
					return
				}
				port := t.Port
				if port <= 0 || port > 65535 {
					port = 3389
				}
				addr := net.JoinHostPort(host, strconv.Itoa(port))
				start := time.Now()
				d := net.Dialer{Timeout: 1300 * time.Millisecond}
				c, err := d.DialContext(probeCtx, "tcp", addr)
				if err != nil {
					mu.Lock()
					results[idx].Online = false
					results[idx].Error = err.Error()
					mu.Unlock()
					return
				}
				_ = c.Close()
				lat := time.Since(start).Milliseconds()
				if lat < 1 {
					lat = 1
				}
				mu.Lock()
				results[idx].Online = true
				results[idx].LatencyMs = lat
				results[idx].ProbeRoute = "direct"
				mu.Unlock()
			}()
		} else {
			tunnelIndices = append(tunnelIndices, i)
		}
	}

	if len(tunnelIndices) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			probeTunnelTargets(probeCtx, targets, tunnelIndices, tunnelResults, &mu)
		}()
	}

	wg.Wait()

	for _, idx := range tunnelIndices {
		tr := tunnelResults[idx]
		mode := strings.ToUpper(strings.TrimSpace(targets[idx].TransportMode))
		if mode != "DIRECT_TCP" {
			tr.ProfileID = targets[idx].ProfileID
			results[idx] = tr
			continue
		}
		// Keep TCP dial Online/LatencyMs authoritative for DIRECT_TCP, while enriching paired metadata
		// such as WallpaperHash so wallpaper cache sync works even when the user switches to RDP 直连.
		if tr.Online {
			if tr.WallpaperHash != "" {
				results[idx].WallpaperHash = tr.WallpaperHash
			}
			if tr.HostOS != "" {
				results[idx].HostOS = tr.HostOS
			}
			if tr.Headless {
				results[idx].Headless = true
			}
			if tr.HostName != "" {
				results[idx].HostName = tr.HostName
			}
			if tr.PeerFP != "" {
				results[idx].PeerFP = tr.PeerFP
			}
			if len(tr.ServerAddrs) > 0 {
				results[idx].ServerAddrs = tr.ServerAddrs
			}
			if len(tr.RelayServers) > 0 {
				results[idx].RelayServers = tr.RelayServers
			}
		}
	}
	return results
}

// resolveProbeLatencyAndRoute picks the authoritative probe latency and route tag
// strictly matching the user's selected transport mode:
//   - RELAY_ONLY: prefers 2-segment E2E RTT (client<->relay + relay<->host), never LAN/P2P, never RelayDisabled nodes.
//   - P2P_FIRST / default: prioritizes LAN RTT ("lan"), then direct WAN P2P RTT ("p2p");
//     if neither responded directly to the read-only probe, leaves LatencyMs=0 instead of
//     misrepresenting relay signaling RTT as direct P2P latency.
func resolveProbeLatencyAndRoute(
	mode string,
	relayDisabled bool,
	bestLanMs int64,
	bestWanP2PMs int64,
	bestRelayE2EMs int64,
	bestRelayClientMs int64,
) (int64, string) {
	return resolveProbeLatencyAndRouteWithOverlay(
		mode,
		relayDisabled,
		bestLanMs,
		bestWanP2PMs,
		0,
		bestRelayE2EMs,
		bestRelayClientMs,
	)
}

func resolveProbeLatencyAndRouteWithOverlay(
	mode string,
	relayDisabled bool,
	bestLanMs int64,
	bestWanP2PMs int64,
	bestOverlayMs int64,
	bestRelayE2EMs int64,
	bestRelayClientMs int64,
) (int64, string) {
	if mode == "RELAY_ONLY" {
		if relayDisabled {
			return 0, "relay"
		}
		if bestRelayE2EMs > 0 {
			return bestRelayE2EMs, "relay"
		}
		if bestRelayClientMs > 0 {
			return bestRelayClientMs, "relay"
		}
		return 0, "relay"
	}
	if bestLanMs > 0 {
		return bestLanMs, "lan"
	}
	if bestWanP2PMs > 0 && bestOverlayMs > 0 {
		wanScore := float64(bestWanP2PMs) + routeKindBiasMs(RouteP2PV4)
		ovScore := float64(bestOverlayMs) + routeKindBiasMs(RouteOverlayV4)
		if ovScore < wanScore {
			return bestOverlayMs, "overlay"
		}
		return bestWanP2PMs, "p2p"
	}
	if bestWanP2PMs > 0 {
		return bestWanP2PMs, "p2p"
	}
	if bestOverlayMs > 0 {
		return bestOverlayMs, "overlay"
	}
	return 0, "p2p"
}

func resolveLiteralRelayEntriesFast(entries []RelayServerEntry, defaultPort int) (srvAll []*net.UDPAddr, secrets map[string]string, needDNS bool) {
	norm := NormalizeRelayServerEntries(entries, defaultPort)
	if len(norm) == 0 {
		return nil, make(map[string]string), false
	}
	seen := make(map[string]bool, len(norm))
	secrets = make(map[string]string, len(norm))
	for _, entry := range norm {
		host, portStr, err := net.SplitHostPort(entry.Addr)
		if err != nil {
			needDNS = true
			return nil, make(map[string]string), true
		}
		ip := net.ParseIP(strings.Trim(strings.TrimSpace(host), "[]"))
		if ip == nil {
			needDNS = true
			return nil, make(map[string]string), true
		}
		portNum, pErr := strconv.Atoi(strings.TrimSpace(portStr))
		if pErr != nil || portNum <= 0 || portNum > 65535 {
			needDNS = true
			return nil, make(map[string]string), true
		}
		ua := normalizeUDPAddr(&net.UDPAddr{IP: ip, Port: portNum})
		if ua == nil {
			continue
		}
		key := ua.String()
		if !seen[key] {
			seen[key] = true
			srvAll = append(srvAll, ua)
		}
		if _, exists := secrets[key]; !exists || entry.Token != "" {
			secrets[key] = entry.Token
		}
	}
	return srvAll, secrets, false
}

func probeTunnelTargets(
	ctx context.Context,
	targets []HostProbeTarget,
	indices []int,
	results []HostProbeResult,
	mu *sync.Mutex,
) {
	type directPingTask struct {
		addr       *net.UDPAddr
		kind       string
		routeGroup string // "lan" | "overlay" | "wan"
		seq        int
		room       string
		token      string
		cliFP      string
	}
	type queryMeta struct {
		resultIdx             int
		room                  string
		mode                  string
		token                 string
		expectedFP            string
		srvSecrets            map[string]string
		relayEntries          []RelayServerEntry
		cliFP                 string
		allowP2P              bool
		lanEnabled            bool
		lanPort               int
		lanOfferSeen          bool
		overlayEnabled        bool
		overlayHintIPs        []string
		forceOverlayScan      bool
		overlayOfferSeen      bool
		overlayUnicastPending bool
		overlaySentIPs        map[string]bool
		overlayDiscoveredIPs  []string
		overlayPlanBuilt      bool
		overlayPlan           OverlayDiscoveryPlan
		dnsPending            bool
		dnsErr                error
		srvAddrs              []*net.UDPAddr
		srvAddrSet            map[string]bool
		sentAt                time.Time
		repliedAddrs          map[string]bool
		relayDisabledSrvs     map[string]bool
		relayEnabledSrvs      map[string]bool
		p2pPinged             map[string]bool
		retryP2PAt            time.Time
		retryP2PCount         int
		retryP2PTasks         []directPingTask
		lanUnicastPending     bool
		onlineSeen            bool
		gatherDeadline        time.Time
		bestRelayE2EMs        int64
		bestClientRelayMs     int64
		bestLanMs             int64
		bestLanUnicastMs      int64
		bestOverlayMs         int64
		bestOverlayUnicastMs  int64
		bestWanP2PMs          int64
		bestLanAddr           string
		bestOverlayAddr       string
		bestWanP2PAddr        string
		hostLastSeenMs        int64
		hostName              string
		wallpaperHash         string
		hostOS                string
		headless              bool
		screenW               int
		screenH               int
		videoEncoders         VideoEncoderCapabilities
		ctrlStatusSeen        bool
		ctrlStatusGen         uint64
		activeControllers     []RemoteControllerInfo
		controlDenied         bool
		idleAccessDenied      bool
		idleTerminalAllowed   bool
		peerPairedAtMs        int64
		peerUnpaired          bool
		peerUnpairedAtMs      int64
		peerFP                string
		serverAddrs           []string
		settled               bool
	}
	type p2pPingMeta struct {
		qm         *queryMeta
		targetAddr *net.UDPAddr
		routeGroup string
	}

	metas := make(map[int]*queryMeta, len(indices))
	p2pMetas := make(map[int]p2pPingMeta)
	var activeSeqs []int
	var dnsSeqs []int
	sawLoopbackEvidence := false
	sawNonLoopback := false
	anyAllowP2P := false
	anyLanEnabled := false
	anyOverlayEnabled := false
	hasV4 := false
	hasV6 := false
	p2pSeqGen := 100000

	for k, idx := range indices {
		t := targets[idx]
		room := strings.TrimSpace(t.Room)
		if room == "" {
			room = "win-pc"
		}
		effRelays := ResolveEffectiveRelayEntries(t.RelayServers, t.ServerAddr, t.ServerToken, t.Token, 34880)
		mode := strings.ToUpper(strings.TrimSpace(t.TransportMode))
		cliFP, hasRealID := resolveProbeClientIdentity(t.IdentityDir)
		allowP2P := mode != "RELAY_ONLY" && mode != "DIRECT_TCP" && strings.TrimSpace(t.Token) != "" && hasRealID
		if allowP2P {
			anyAllowP2P = true
		}

		lanPort := t.LanDiscoveryPort
		lanEnabled := mode != "RELAY_ONLY" && strings.TrimSpace(t.Token) != "" && hasRealID && lanPort >= 0
		targetBind := strings.TrimSpace(t.BindIP)
		if lanEnabled && lanPort == 0 {
			if targetBind == "127.0.0.1" {
				lanEnabled = false
			} else {
				lanPort = LanPairDiscoveryPort
			}
		}
		if lanEnabled {
			anyLanEnabled = true
			hasV4 = true
		}
		overlayEnabled := lanEnabled && !t.DisableOverlayDiscovery
		if overlayEnabled {
			anyOverlayEnabled = true
			hasV4 = true
			hasV6 = true
		}
		if targetBind == "127.0.0.1" {
			sawLoopbackEvidence = true
		} else if targetBind != "" {
			sawNonLoopback = true
		}

		var srvAll []*net.UDPAddr
		var srvSecrets map[string]string
		dnsPending := false
		if len(effRelays) == 0 {
			if !lanEnabled || mode == "RELAY_ONLY" {
				mu.Lock()
				results[idx].Error = "missing tunnel server"
				mu.Unlock()
				continue
			}
			if targetBind != "127.0.0.1" {
				sawNonLoopback = true
			}
		} else {
			litAddrs, litSecrets, needDNS := resolveLiteralRelayEntriesFast(effRelays, 34880)
			if !needDNS {
				srvAll = litAddrs
				srvSecrets = litSecrets
				if len(srvAll) == 0 && !lanEnabled {
					mu.Lock()
					results[idx].Error = "no server endpoints resolved"
					mu.Unlock()
					continue
				}
			} else {
				dnsPending = true
				hasV4 = true
				hasV6 = true
				if targetBind != "127.0.0.1" {
					sawNonLoopback = true
				}
			}
		}

		addrSet := make(map[string]bool, len(srvAll))
		for _, sa := range srvAll {
			if sa != nil {
				addrSet[sa.String()] = true
				if sa.IP.IsLoopback() {
					sawLoopbackEvidence = true
				} else {
					sawNonLoopback = true
				}
				if addrFamily(sa) == "v6" {
					hasV6 = true
				} else {
					hasV4 = true
				}
			}
		}
		if srvSecrets == nil {
			srvSecrets = make(map[string]string)
		}
		seq := k + 1
		metas[seq] = &queryMeta{
			resultIdx:        idx,
			room:             room,
			mode:             mode,
			token:            t.Token,
			expectedFP:       NormalizeFingerprint(t.PeerFingerprint),
			peerPairedAtMs:   t.PeerPairedAtMs,
			srvSecrets:       srvSecrets,
			relayEntries:     effRelays,
			cliFP:            cliFP,
			allowP2P:         allowP2P,
			lanEnabled:       lanEnabled,
			lanPort:          lanPort,
			overlayEnabled:   overlayEnabled,
			overlayHintIPs:   NormalizeOverlayHintIPs(t.OverlayHintIPs, maxOverlayHintIPs),
			forceOverlayScan: t.ForceOverlayScan,
			overlaySentIPs:   make(map[string]bool),
			dnsPending:       dnsPending,
			srvAddrs:         srvAll,
			serverAddrs:      splitServerSpecs(RelayServerAddrsString(effRelays, 34880)),
			srvAddrSet:       addrSet,
			repliedAddrs:     make(map[string]bool),
			p2pPinged:        make(map[string]bool),
		}
		activeSeqs = append(activeSeqs, seq)
		if dnsPending {
			dnsSeqs = append(dnsSeqs, seq)
		}
	}

	if len(activeSeqs) == 0 {
		return
	}

	allLoopback := sawLoopbackEvidence && !sawNonLoopback
	if !allLoopback && (anyAllowP2P || anyLanEnabled) {
		hasV4 = true
		hasV6 = true
	}
	bindIP := ""
	if allLoopback {
		bindIP = "127.0.0.1"
	}
	ds, err := newDualStackTransport(bindIP, hasV4, hasV6)
	if err != nil {
		mu.Lock()
		for _, seq := range activeSeqs {
			results[metas[seq].resultIdx].Error = err.Error()
		}
		mu.Unlock()
		return
	}
	defer ds.close()
	lanDS, wifiHint := newAndroidWifiCompanionTransport(bindIP, hasV4, hasV6)
	if lanDS != nil {
		defer lanDS.close()
	}
	overlayPool, overlaySnap := newOverlayTransportPool(bindIP, !anyOverlayEnabled || !IsOverlayDiscoveryEnabled())
	if overlayPool != nil {
		defer overlayPool.close()
	}

	pending := len(activeSeqs)
	allSettled := make(chan struct{}, 1)
	tierCtx, tierCancel := context.WithCancel(ctx)
	var tierWg sync.WaitGroup
	defer tierWg.Wait()
	defer tierCancel()
	dnsDoneCh := make(chan int, len(activeSeqs)+1)
	var stateMu sync.Mutex
	localV6Prefixes := collectLocalIPv6Prefixes()

	// Caller must hold stateMu.
	finalizeLocked := func(qm *queryMeta, forceOffline bool) {
		if qm == nil || qm.settled {
			return
		}
		qm.settled = true
		pending--
		doneAll := pending <= 0

		online := qm.onlineSeen && !forceOffline && !qm.peerUnpaired
		relayDis := allRespondingRelaysDisabled(qm.relayDisabledSrvs, qm.relayEnabledSrvs)
		var bestLat int64
		var probeRoute string
		if online {
			effectiveLanMs := qm.bestLanUnicastMs
			if effectiveLanMs <= 0 {
				effectiveLanMs = qm.bestLanMs
			}
			effectiveOverlayMs := qm.bestOverlayUnicastMs
			if effectiveOverlayMs <= 0 {
				effectiveOverlayMs = qm.bestOverlayMs
			}
			bestLat, probeRoute = resolveProbeLatencyAndRouteWithOverlay(
				qm.mode,
				relayDis,
				effectiveLanMs,
				qm.bestWanP2PMs,
				effectiveOverlayMs,
				qm.bestRelayE2EMs,
				qm.bestClientRelayMs,
			)
		}

		mu.Lock()
		r := &results[qm.resultIdx]
		r.Online = online
		r.PeerUnpaired = qm.peerUnpaired
		if qm.peerUnpaired {
			r.PeerUnpairedAtMs = qm.peerUnpairedAtMs
		}
		r.RelayDisabled = relayDis
		if online {
			r.LatencyMs = bestLat
			r.ProbeRoute = probeRoute
			switch probeRoute {
			case "lan":
				r.DirectAddr = qm.bestLanAddr
			case "overlay":
				r.DirectAddr = qm.bestOverlayAddr
			case "p2p":
				r.DirectAddr = qm.bestWanP2PAddr
			}
			if len(qm.overlayDiscoveredIPs) > 0 {
				r.OverlayIPs = NormalizeOverlayHintIPs(qm.overlayDiscoveredIPs, maxOverlayHintIPs)
			}
			r.HostLastSeenMs = qm.hostLastSeenMs
			r.HostName = qm.hostName
			r.WallpaperHash = qm.wallpaperHash
			r.HostOS = qm.hostOS
			r.Headless = qm.headless
			r.ScreenWidth = qm.screenW
			r.ScreenHeight = qm.screenH
			if qm.videoEncoders.Detected {
				capsCopy := qm.videoEncoders
				capsCopy.HardwareEncoders = append([]HardwareEncoderInfo(nil), qm.videoEncoders.HardwareEncoders...)
				r.VideoEncoders = &capsCopy
			}
			if len(qm.activeControllers) > 0 {
				r.ActiveControllers = append([]RemoteControllerInfo(nil), qm.activeControllers...)
			}
			r.ControlDenied = qm.controlDenied
			r.IdleAccessDenied = qm.controlDenied || qm.idleAccessDenied
			r.IdleTerminalAllowed = !qm.controlDenied && qm.idleTerminalAllowed
			r.PeerFP = qm.peerFP
			r.ServerAddrs = append([]string(nil), qm.serverAddrs...)
			r.RelayServers = append([]RelayServerEntry(nil), qm.relayEntries...)
		} else if qm.dnsErr != nil && r.Error == "" {
			r.Error = qm.dnsErr.Error()
		}
		mu.Unlock()

		if doneAll {
			select {
			case allSettled <- struct{}{}:
			default:
			}
		}
	}

	applyDecodedCtrlStatusLocked := func(qm *queryMeta, gen uint64, metaOS string, headless bool, sw, sh int, ctrls []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, idleTermAllowedShortFPs []string, revoked []RevokedClientRecord, encCaps VideoEncoderCapabilities, overwriteHostOS bool) {
		if qm == nil {
			return
		}
		cliShortFP := normalizeShortStatusFP(qm.cliFP)
		if cliShortFP != "" && len(revoked) > 0 {
			for _, rev := range revoked {
				if normalizeShortStatusFP(rev.Fingerprint) == cliShortFP && rev.UnpairedAtMs > qm.peerPairedAtMs {
					qm.peerUnpaired = true
					if rev.UnpairedAtMs > qm.peerUnpairedAtMs {
						qm.peerUnpairedAtMs = rev.UnpairedAtMs
					}
				}
			}
		}
		if qm.ctrlStatusSeen && gen < qm.ctrlStatusGen {
			return
		}
		qm.ctrlStatusSeen = true
		qm.ctrlStatusGen = gen
		qm.activeControllers = ctrls
		denied := false
		idleDenied := false
		idleTermAllowed := false
		if cliShortFP != "" {
			for _, fp := range deniedShortFPs {
				if normalizeShortStatusFP(fp) == cliShortFP {
					denied = true
					break
				}
			}
			for _, fp := range idleDeniedShortFPs {
				if normalizeShortStatusFP(fp) == cliShortFP {
					idleDenied = true
					break
				}
			}
			for _, fp := range idleTermAllowedShortFPs {
				if normalizeShortStatusFP(fp) == cliShortFP {
					idleTermAllowed = true
					break
				}
			}
		}
		qm.controlDenied = denied
		qm.idleAccessDenied = denied || idleDenied
		qm.idleTerminalAllowed = !denied && idleTermAllowed
		qm.headless = headless
		if sw > 0 && sh > 0 {
			qm.screenW = sw
			qm.screenH = sh
		}
		if hos := NormalizeHostOS(metaOS); hos != "" && (overwriteHostOS || qm.hostOS == "") {
			qm.hostOS = hos
		}
		if encCaps.Detected {
			qm.videoEncoders = encCaps
		}
	}

	// Caller must hold stateMu.
	canSettleOnlineEarlyLocked := func(qm *queryMeta) bool {
		if !qm.onlineSeen {
			return false
		}
		if qm.dnsPending {
			return false
		}
		if qm.lanUnicastPending && qm.bestLanUnicastMs == 0 {
			return false
		}
		if qm.overlayUnicastPending && qm.bestOverlayUnicastMs == 0 {
			return false
		}
		if len(qm.srvAddrs) == 0 {
			return qm.lanOfferSeen || qm.overlayOfferSeen
		}
		if len(qm.repliedAddrs) < len(qm.srvAddrs) {
			return false
		}
		if !qm.allowP2P {
			return true
		}
		return qm.bestLanUnicastMs > 0 || qm.bestLanMs > 0 || qm.bestOverlayUnicastMs > 0 || qm.bestOverlayMs > 0 || qm.bestWanP2PMs > 0 || len(qm.p2pPinged) == 0
	}

	classifyProbeRouteGroup := func(kind string, ua *net.UDPAddr) string {
		if ua == nil || ua.IP == nil {
			return "wan"
		}
		if isOverlayRoute(kind) || overlaySnap.IsOverlayIP(ua.IP) || isCGNATRFC6598(ua.IP) || isTailscaleULA(ua.IP) {
			return "overlay"
		}
		if isLanRoute(kind) || isLocalLANOrPrivateIPv4(ua.IP) || isSameLANIPWithSnapshot(ua.IP, localV6Prefixes, overlaySnap) || shouldUseAndroidWifiTransport(ua, kind, lanDS, wifiHint) {
			return "lan"
		}
		return "wan"
	}

	// Caller must hold stateMu.
	enqueueDirectPingsLocked := func(qm *queryMeta, cands []CandidateEndpoint, now time.Time) []directPingTask {
		if qm == nil || !qm.allowP2P || len(cands) == 0 {
			return nil
		}
		var out []directPingTask
		for _, c := range cands {
			if isRelayRoute(c.Kind) {
				continue
			}
			ua, rErr := net.ResolveUDPAddr("udp", c.Addr)
			if rErr != nil {
				continue
			}
			ua = normalizeUDPAddr(ua)
			if ua == nil {
				continue
			}
			rg := classifyProbeRouteGroup(c.Kind, ua)
			effKind := c.Kind
			if rg == "overlay" && !isOverlayRoute(effKind) {
				if addrFamily(ua) == "v6" {
					effKind = RouteOverlayV6
				} else {
					effKind = RouteOverlayV4
				}
			}
			if tr, _, _ := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, ua, effKind, wifiHint).forAddr(ua); tr == nil {
				continue
			}
			key := ua.String()
			if qm.p2pPinged[key] {
				continue
			}
			qm.p2pPinged[key] = true
			p2pSeqGen++
			pSeq := p2pSeqGen
			p2pMetas[pSeq] = p2pPingMeta{qm: qm, targetAddr: copyUDPAddr(ua), routeGroup: rg}
			task := directPingTask{
				addr:       ua,
				kind:       effKind,
				routeGroup: rg,
				seq:        pSeq,
				room:       qm.room,
				token:      qm.token,
				cliFP:      qm.cliFP,
			}
			out = append(out, task)
			qm.retryP2PTasks = append(qm.retryP2PTasks, task)
			if rg == "lan" {
				qm.lanUnicastPending = true
			} else if rg == "overlay" {
				qm.overlayUnicastPending = true
				qm.overlayDiscoveredIPs = append(qm.overlayDiscoveredIPs, ua.IP.String())
			}
		}
		if len(out) > 0 && qm.retryP2PAt.IsZero() {
			qm.retryP2PAt = now.Add(75 * time.Millisecond)
		}
		return out
	}

	sendDirectPings := func(tasks []directPingTask) {
		for _, task := range tasks {
			ping := ControlPacket{
				Type:       MsgPunchPing,
				Room:       task.room,
				Role:       "client",
				Mode:       ModeP2P,
				ProbeRoute: task.kind,
				CertFP:     task.cliFP,
				Seq:        task.seq,
				SentNs:     time.Now().UnixNano(),
			}
			SignControlPacket(&ping, "ldq-punch", task.token)
			_ = selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, task.addr, task.kind, wifiHint).writeControl(ping, task.addr)
		}
	}

	handleProbePacket := func(raw []byte, udpRemote *net.UDPAddr, _ string) {
		if (!isControlPacket(raw) && !isCandidateEncryptedPunchPacket(raw)) || udpRemote == nil {
			return
		}
		if isCandidateEncryptedPunchPacket(raw) {
			return
		}
		pkt, decErr := decodeControlPacket(raw)
		if decErr != nil {
			return
		}

		if pkt.Type == MsgLanHostOffer {
			now := time.Now()
			nowNs := now.UnixNano()
			var lanPingTasks []directPingTask
			stateMu.Lock()
			qm, ok := metas[pkt.Seq]
			if !ok || qm.settled || !qm.lanEnabled || pkt.Room != qm.room || qm.token == "" {
				stateMu.Unlock()
				return
			}
			if !VerifyControlHMAC(&pkt, "ldq-lan-offer", qm.token) {
				stateMu.Unlock()
				return
			}
			offerFP := NormalizeFingerprint(pkt.CertFP)
			if offerFP == "" || (qm.expectedFP != "" && offerFP != qm.expectedFP) {
				stateMu.Unlock()
				return
			}
			var (
				lanCtrlGen        uint64
				lanCtrlOS         string
				lanCtrlHeadless   bool
				lanCtrlSW         int
				lanCtrlSH         int
				lanCtrls          []RemoteControllerInfo
				lanCtrlDenied     []string
				lanCtrlIdleDenied      []string
				lanCtrlIdleTermAllowed []string
				lanCtrlRevoked         []RevokedClientRecord
				lanCtrlEncCaps         VideoEncoderCapabilities
				lanCtrlDecOk           bool
			)
			if pkt.CtrlStatusBlob != "" && offerFP != "" && qm.token != "" {
				if gen, metaOS, headless, updating, sw, sh, ctrls, denied, idleDenied, idleTermAllowed, revoked, encCaps, decOk := OpenHostControlStatusFullWithCapabilities(qm.room, offerFP, qm.token, pkt.CtrlStatusBlob); decOk {
					if updating {
						stateMu.Unlock()
						return
					}
					lanCtrlGen = gen
					lanCtrlOS = metaOS
					lanCtrlHeadless = headless
					lanCtrlSW = sw
					lanCtrlSH = sh
					lanCtrls = ctrls
					lanCtrlDenied = denied
					lanCtrlIdleDenied = idleDenied
					lanCtrlIdleTermAllowed = idleTermAllowed
					lanCtrlRevoked = revoked
					lanCtrlEncCaps = encCaps
					lanCtrlDecOk = true
				}
			}
			isTombstoneOnlyOffer := !pkt.Online && len(pkt.LocalAddrs) == 0
			if isTombstoneOnlyOffer {
				if lanCtrlDecOk {
					applyDecodedCtrlStatusLocked(qm, lanCtrlGen, lanCtrlOS, lanCtrlHeadless, lanCtrlSW, lanCtrlSH, lanCtrls, lanCtrlDenied, lanCtrlIdleDenied, lanCtrlIdleTermAllowed, lanCtrlRevoked, lanCtrlEncCaps, true)
				}
				if qm.peerUnpaired {
					finalizeLocked(qm, true)
				}
				stateMu.Unlock()
				return
			}
			normUdp := normalizeUDPAddr(udpRemote)
			fromOverlay := normUdp != nil && (overlaySnap.IsOverlayIP(normUdp.IP) || isCGNATRFC6598(normUdp.IP) || isTailscaleULA(normUdp.IP))
			ovFromLocal := ExtractOverlayIPsFromAddrs(pkt.LocalAddrs, overlaySnap)
			if !fromOverlay && len(pkt.LocalAddrs) > 0 && len(ovFromLocal) == len(pkt.LocalAddrs) {
				fromOverlay = true
			}
			if fromOverlay && normUdp != nil {
				RecordOverlayActivePeer(normUdp.IP)
				qm.overlayOfferSeen = true
				qm.overlayDiscoveredIPs = append(qm.overlayDiscoveredIPs, normUdp.IP.String())
			} else {
				qm.lanOfferSeen = true
			}
			if len(ovFromLocal) > 0 {
				qm.overlayDiscoveredIPs = append(qm.overlayDiscoveredIPs, ovFromLocal...)
			}
			if !qm.onlineSeen {
				qm.onlineSeen = true
				qm.gatherDeadline = now.Add(180 * time.Millisecond)
			}
			var lanMs int64
			if pkt.SentNs > 0 {
				diffNs := nowNs - pkt.SentNs
				if diffNs > 0 && diffNs < int64(5*time.Second) {
					lanMs = (diffNs + 500_000) / 1_000_000
				}
			}
			if lanMs <= 0 {
				lanMs = now.Sub(qm.sentAt).Milliseconds()
			}
			if lanMs < 1 {
				lanMs = 1
			}
			if fromOverlay {
				if qm.bestOverlayMs == 0 || lanMs < qm.bestOverlayMs {
					qm.bestOverlayMs = lanMs
					if qm.bestOverlayAddr == "" {
						qm.bestOverlayAddr = udpRemote.String()
					}
				}
			} else {
				if qm.bestLanMs == 0 || lanMs < qm.bestLanMs {
					qm.bestLanMs = lanMs
					if qm.bestLanAddr == "" {
						qm.bestLanAddr = udpRemote.String()
					}
				}
			}
			if pkt.HostName != "" {
				qm.hostName = pkt.HostName
			}
			if pkt.WallpaperHash != "" {
				qm.wallpaperHash = pkt.WallpaperHash
			}
			if hos := NormalizeHostOS(pkt.HostOS); hos != "" {
				qm.hostOS = hos
			}
			if lanCtrlDecOk {
				applyDecodedCtrlStatusLocked(qm, lanCtrlGen, lanCtrlOS, lanCtrlHeadless, lanCtrlSW, lanCtrlSH, lanCtrls, lanCtrlDenied, lanCtrlIdleDenied, lanCtrlIdleTermAllowed, lanCtrlRevoked, lanCtrlEncCaps, true)
			}
			if qm.peerUnpaired {
				finalizeLocked(qm, true)
				stateMu.Unlock()
				return
			}
			qm.peerFP = offerFP
			if len(pkt.LocalAddrs) > 0 {
				offerCands := make([]CandidateEndpoint, 0, len(pkt.LocalAddrs))
				for _, rawAddr := range pkt.LocalAddrs {
					if u, uErr := net.ResolveUDPAddr("udp", rawAddr); uErr == nil {
						if nu := normalizeUDPAddr(u); nu != nil {
							offerCands = append(offerCands, CandidateEndpoint{
								Kind: classifyDirectCandidateKindWithSnapshot("", nu, localV6Prefixes, overlaySnap),
								Addr: nu.String(),
							})
						}
					}
				}
				lanPingTasks = enqueueDirectPingsLocked(qm, offerCands, now)
				if len(lanPingTasks) > 0 {
					minDeadline := now.Add(140 * time.Millisecond)
					if qm.gatherDeadline.Before(minDeadline) {
						qm.gatherDeadline = minDeadline
					}
				}
			}
			if canSettleOnlineEarlyLocked(qm) {
				finalizeLocked(qm, false)
			}
			stateMu.Unlock()
			sendDirectPings(lanPingTasks)
			return
		}

		if pkt.Type == MsgPunchPong {
			now := time.Now()
			nowNs := now.UnixNano()
			normRemote := normalizeUDPAddr(udpRemote)
			var followUpTasks []directPingTask
			stateMu.Lock()
			pmeta, ok := p2pMetas[pkt.Seq]
			qm := pmeta.qm
			if !ok || qm == nil || qm.settled || pkt.Room != qm.room {
				stateMu.Unlock()
				return
			}
			if !VerifyControlHMAC(&pkt, "ldq-punch", qm.token) {
				stateMu.Unlock()
				return
			}
			delete(p2pMetas, pkt.Seq)
			if pmeta.targetAddr != nil && normRemote != nil && !sameUDPAddr(pmeta.targetAddr, normRemote) {
				// Responder IP/port differs from queried target (e.g. dual-IPv6 [::] source mismatch
				// or NAT port shift). Do not report unverified direct latency on a non-matching tuple;
				// instead send one follow-up direct ping to the actual responder tuple.
				if !qm.p2pPinged[normRemote.String()] && len(qm.p2pPinged) < 16 {
					followKind := classifyObservedDirectKindWithSnapshot(normRemote, localV6Prefixes, overlaySnap)
					if tr, _, _ := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, normRemote, followKind, wifiHint).forAddr(normRemote); tr != nil {
						qm.p2pPinged[normRemote.String()] = true
						followRG := classifyProbeRouteGroup(followKind, normRemote)
						p2pSeqGen++
						followSeq := p2pSeqGen
						p2pMetas[followSeq] = p2pPingMeta{qm: qm, targetAddr: copyUDPAddr(normRemote), routeGroup: followRG}
						followTask := directPingTask{
							addr:       copyUDPAddr(normRemote),
							kind:       followKind,
							routeGroup: followRG,
							seq:        followSeq,
							room:       qm.room,
							token:      qm.token,
							cliFP:      qm.cliFP,
						}
						followUpTasks = append(followUpTasks, followTask)
						qm.retryP2PTasks = append(qm.retryP2PTasks, followTask)
						if minDeadline := now.Add(260 * time.Millisecond); qm.gatherDeadline.IsZero() || qm.gatherDeadline.Before(minDeadline) {
							qm.gatherDeadline = minDeadline
						}
					}
				}
				stateMu.Unlock()
				sendDirectPings(followUpTasks)
				return
			}
			if pkt.SentNs > 0 {
				diffNs := nowNs - pkt.SentNs
				if diffNs > 0 && diffNs < int64(5*time.Second) {
					p2pMs := (diffNs + 500_000) / 1_000_000
					if p2pMs < 1 {
						p2pMs = 1
					}
					switch pmeta.routeGroup {
					case "lan":
						if qm.bestLanUnicastMs == 0 || p2pMs < qm.bestLanUnicastMs {
							qm.bestLanUnicastMs = p2pMs
							qm.bestLanAddr = normRemote.String()
						}
						if qm.bestLanMs == 0 || p2pMs < qm.bestLanMs {
							qm.bestLanMs = p2pMs
						}
					case "overlay":
						RecordOverlayActivePeer(normRemote.IP)
						qm.overlayDiscoveredIPs = append(qm.overlayDiscoveredIPs, normRemote.IP.String())
						if qm.bestOverlayUnicastMs == 0 || p2pMs < qm.bestOverlayUnicastMs {
							qm.bestOverlayUnicastMs = p2pMs
							qm.bestOverlayAddr = normRemote.String()
						}
						if qm.bestOverlayMs == 0 || p2pMs < qm.bestOverlayMs {
							qm.bestOverlayMs = p2pMs
						}
					default:
						if qm.bestWanP2PMs == 0 || p2pMs < qm.bestWanP2PMs {
							qm.bestWanP2PMs = p2pMs
							qm.bestWanP2PAddr = normRemote.String()
						}
					}
				}
			}
			if hos := NormalizeHostOS(pkt.HostOS); hos != "" {
				qm.hostOS = hos
			}
			if canSettleOnlineEarlyLocked(qm) {
				finalizeLocked(qm, false)
			}
			stateMu.Unlock()
			return
		}

		if pkt.Type != MsgHostStatusReply {
			return
		}

		now := time.Now()
		nowNs := now.UnixNano()
		var toPing []directPingTask

		stateMu.Lock()
		qm, ok := metas[pkt.Seq]
		if !ok || qm.settled || pkt.Room != qm.room || !qm.srvAddrSet[udpRemote.String()] {
			stateMu.Unlock()
			return
		}
		srvSec := qm.srvSecrets[udpRemote.String()]
		if srvSec != "" && !VerifyControlHMAC(&pkt, "ldq-server", srvSec) {
			stateMu.Unlock()
			return
		}

		online := pkt.Online
		if online && qm.expectedFP != "" && pkt.PeerFP != "" &&
			NormalizeFingerprint(pkt.PeerFP) != qm.expectedFP {
			online = false
		}
		normPeer := NormalizeFingerprint(pkt.PeerFP)
		targetHostFP := normPeer
		if targetHostFP == "" {
			targetHostFP = qm.expectedFP
		}
		var (
			ctrlGen        uint64
			ctrlMetaOS     string
			ctrlHeadless   bool
			ctrlSW         int
			ctrlSH         int
			ctrlList       []RemoteControllerInfo
			ctrlDenied          []string
			ctrlIdleDenied      []string
			ctrlIdleTermAllowed []string
			ctrlRevoked         []RevokedClientRecord
			ctrlEncCaps         VideoEncoderCapabilities
			ctrlDecOk           bool
		)
		if online && pkt.CtrlStatusBlob != "" && targetHostFP != "" && qm.token != "" {
			if gen, metaOS, headless, updating, sw, sh, ctrls, denied, idleDenied, idleTermAllowed, revoked, encCaps, decOk := OpenHostControlStatusFullWithCapabilities(qm.room, targetHostFP, qm.token, pkt.CtrlStatusBlob); decOk {
				if updating {
					online = false
				} else {
					ctrlGen = gen
					ctrlMetaOS = metaOS
					ctrlHeadless = headless
					ctrlSW = sw
					ctrlSH = sh
					ctrlList = ctrls
					ctrlDenied = denied
					ctrlIdleDenied = idleDenied
					ctrlIdleTermAllowed = idleTermAllowed
					ctrlRevoked = revoked
					ctrlEncCaps = encCaps
					ctrlDecOk = true
				}
			}
		}
		qm.repliedAddrs[udpRemote.String()] = true
		if qm.relayDisabledSrvs == nil {
			qm.relayDisabledSrvs = make(map[string]bool)
		}
		if qm.relayEnabledSrvs == nil {
			qm.relayEnabledSrvs = make(map[string]bool)
		}
		recordRelayCapability(qm.relayDisabledSrvs, qm.relayEnabledSrvs, udpRemote, pkt.RelayDisabled)
		allServersReplied := len(qm.repliedAddrs) >= len(qm.srvAddrs)

		if !online {
			if allServersReplied && !qm.onlineSeen {
				finalizeLocked(qm, true)
			} else if qm.onlineSeen && canSettleOnlineEarlyLocked(qm) {
				finalizeLocked(qm, false)
			}
			stateMu.Unlock()
			return
		}

		var clientRelayMs int64
		if pkt.SentNs > 0 {
			diffNs := nowNs - pkt.SentNs
			if diffNs > 0 && diffNs < int64(5*time.Second) {
				clientRelayMs = (diffNs + 500_000) / 1_000_000
			}
		}
		if clientRelayMs <= 0 {
			clientRelayMs = now.Sub(qm.sentAt).Milliseconds()
		}
		if clientRelayMs < 1 {
			clientRelayMs = 1
		}

		if !qm.onlineSeen {
			qm.onlineSeen = true
			qm.gatherDeadline = now.Add(280 * time.Millisecond)
		}
		if !pkt.RelayDisabled {
			if pkt.RelayRttMs > 0 {
				e2eMs := clientRelayMs + pkt.RelayRttMs
				if qm.bestRelayE2EMs == 0 || e2eMs < qm.bestRelayE2EMs {
					qm.bestRelayE2EMs = e2eMs
				}
			}
			if qm.bestClientRelayMs == 0 || clientRelayMs < qm.bestClientRelayMs {
				qm.bestClientRelayMs = clientRelayMs
			}
		}

		if qm.hostName == "" && pkt.HostName != "" {
			qm.hostName = pkt.HostName
		}
		if pkt.WallpaperHash != "" {
			qm.wallpaperHash = pkt.WallpaperHash
		}
		if hos := NormalizeHostOS(pkt.HostOS); hos != "" {
			qm.hostOS = hos
		}
		if normPeer != "" {
			qm.peerFP = normPeer
		}
		if ctrlDecOk {
			applyDecodedCtrlStatusLocked(qm, ctrlGen, ctrlMetaOS, ctrlHeadless, ctrlSW, ctrlSH, ctrlList, ctrlDenied, ctrlIdleDenied, ctrlIdleTermAllowed, ctrlRevoked, ctrlEncCaps, false)
			if qm.peerUnpaired {
				finalizeLocked(qm, true)
				stateMu.Unlock()
				return
			}
		}
		if qm.hostLastSeenMs == 0 || pkt.HostLastSeenMs < qm.hostLastSeenMs {
			qm.hostLastSeenMs = pkt.HostLastSeenMs
		}

		if qm.allowP2P && (len(pkt.Candidates) > 0 || len(pkt.LocalAddrs) > 0) {
			candsForPing := make([]CandidateEndpoint, 0, len(pkt.Candidates)+len(pkt.LocalAddrs))
			candsForPing = append(candsForPing, pkt.Candidates...)
			for _, rawLocal := range pkt.LocalAddrs {
				if ua, uErr := net.ResolveUDPAddr("udp", rawLocal); uErr == nil {
					if nu := normalizeUDPAddr(ua); nu != nil && (overlaySnap.IsOverlayIP(nu.IP) || isCGNATRFC6598(nu.IP) || isTailscaleULA(nu.IP)) {
						kind := RouteOverlayV4
						if addrFamily(nu) == "v6" {
							kind = RouteOverlayV6
						}
						candsForPing = append(candsForPing, CandidateEndpoint{Kind: kind, Addr: nu.String()})
					}
				}
			}
			toPing = enqueueDirectPingsLocked(qm, candsForPing, now)
		}

		if canSettleOnlineEarlyLocked(qm) {
			finalizeLocked(qm, false)
		}
		stateMu.Unlock()

		sendDirectPings(toPing)
	}
	ds.startControlLoops(ctx, handleProbePacket)
	if lanDS != nil {
		lanDS.startControlLoops(ctx, handleProbePacket)
	}
	if overlayPool != nil {
		overlayPool.startControlLoops(ctx, handleProbePacket)
	}

	lanSendDS := ds
	if lanDS.hasV4() {
		lanSendDS = lanDS
	}
	bcastCache := make(map[int][]*net.UDPAddr)
	sendQueriesForSeq := func(seq int) {
		now := time.Now()
		stateMu.Lock()
		qm := metas[seq]
		if qm == nil || qm.settled {
			stateMu.Unlock()
			return
		}
		if qm.sentAt.IsZero() {
			qm.sentAt = now
		}
		room := qm.room
		fp := qm.expectedFP
		tok := qm.token
		cliFP := qm.cliFP
		doLan := qm.lanEnabled && !qm.lanOfferSeen && lanSendDS.hasV4()
		doOverlay := qm.overlayEnabled && !qm.overlayOfferSeen && overlayPool.hasAny()
		var ovPlan OverlayDiscoveryPlan
		if doOverlay {
			if !qm.overlayPlanBuilt {
				qm.overlayPlan = BuildOverlayDiscoveryPlan(overlaySnap, qm.overlayHintIPs, qm.forceOverlayScan)
				qm.overlayPlanBuilt = true
			}
			ovPlan = qm.overlayPlan
		}
		lanPort := qm.lanPort
		var pendingSrvList []*net.UDPAddr
		pendingSecrets := make(map[string]string)
		for _, sa := range qm.srvAddrs {
			if sa != nil && !qm.repliedAddrs[sa.String()] {
				pendingSrvList = append(pendingSrvList, sa)
				pendingSecrets[sa.String()] = qm.srvSecrets[sa.String()]
			}
		}
		stateMu.Unlock()

		if doLan {
			targetsLan, ok := bcastCache[lanPort]
			if !ok {
				targetsLan = collectBroadcastTargets(lanPort, bindIP)
				bcastCache[lanPort] = targetsLan
			}
			if len(targetsLan) > 0 {
				disc := ControlPacket{
					Type:   MsgLanHostDiscover,
					Room:   room,
					Role:   "client",
					CertFP: cliFP,
					PeerFP: fp,
					Seq:    seq,
					SentNs: time.Now().UnixNano(),
				}
				SignControlPacket(&disc, "ldq-lan-discover", tok)
				for _, bt := range targetsLan {
					_ = lanSendDS.writeControl(disc, bt)
				}
			}
		}

		if doOverlay {
			sendOvTier := func(addrs []netip.Addr) {
				for _, addr := range addrs {
					disc := ControlPacket{
						Type:   MsgLanHostDiscover,
						Room:   room,
						Role:   "client",
						CertFP: cliFP,
						PeerFP: fp,
						Seq:    seq,
						SentNs: time.Now().UnixNano(),
					}
					SignControlPacket(&disc, "ldq-lan-discover", tok)
					_ = sendOverlayControlPacketToAddr(overlayPool, ds, overlaySnap, addr, lanPort, disc)
				}
			}
			sendOvTier(ovPlan.Tier0Hints)
			sendOvTier(ovPlan.Tier1Precise)
		}

		for _, sa := range pendingSrvList {
			pkt := ControlPacket{
				Type:   MsgHostStatusQuery,
				Room:   room,
				Role:   "client",
				CertFP: cliFP,
				PeerFP: fp,
				Seq:    seq,
				SentNs: time.Now().UnixNano(),
			}
			signServerControlPacket(&pkt, pendingSecrets[sa.String()])
			_ = ds.writeControl(pkt, sa)
		}
	}
	sendRound := func() {
		for _, seq := range activeSeqs {
			sendQueriesForSeq(seq)
		}
	}

	dnsCtx, dnsCancel := context.WithCancel(ctx)
	var dnsWg sync.WaitGroup
	defer dnsWg.Wait()
	defer dnsCancel()
	for _, seq := range dnsSeqs {
		seq := seq
		dnsWg.Add(1)
		go func() {
			defer dnsWg.Done()
			stateMu.Lock()
			qm := metas[seq]
			entries := qm.relayEntries
			stateMu.Unlock()
			resolveCtx := dnsCtx
			var resolveCancel context.CancelFunc
			if dl, hasDL := dnsCtx.Deadline(); hasDL {
				rem := time.Until(dl)
				dnsBudget := rem / 2
				if dnsBudget > 750*time.Millisecond {
					dnsBudget = 750 * time.Millisecond
				}
				if dnsBudget >= 150*time.Millisecond {
					resolveCtx, resolveCancel = context.WithTimeout(dnsCtx, dnsBudget)
				}
			} else {
				resolveCtx, resolveCancel = context.WithTimeout(dnsCtx, 750*time.Millisecond)
			}
			srv4, srv6, _, _, resolvedSecrets, rErr := resolveRelayServerEndpointsOrdered(resolveCtx, entries, 34880)
			if resolveCancel != nil {
				resolveCancel()
			}
			srvAll := append(append([]*net.UDPAddr(nil), srv4...), srv6...)
			stateMu.Lock()
			if qm != nil && !qm.settled {
				qm.dnsPending = false
				if rErr != nil && len(srvAll) == 0 {
					qm.dnsErr = rErr
					if !qm.lanEnabled {
						finalizeLocked(qm, true)
					} else if canSettleOnlineEarlyLocked(qm) {
						finalizeLocked(qm, false)
					}
				} else {
					qm.srvAddrs = srvAll
					qm.srvSecrets = resolvedSecrets
					if qm.srvAddrSet == nil {
						qm.srvAddrSet = make(map[string]bool, len(srvAll))
					}
					for _, sa := range srvAll {
						if sa != nil {
							qm.srvAddrSet[sa.String()] = true
						}
					}
					if len(srvAll) == 0 && !qm.lanEnabled {
						qm.dnsErr = errors.New("no server endpoints resolved")
						finalizeLocked(qm, true)
					} else if canSettleOnlineEarlyLocked(qm) {
						finalizeLocked(qm, false)
					}
				}
			}
			stateMu.Unlock()
			if dnsCtx.Err() == nil {
				select {
				case dnsDoneCh <- seq:
				default:
				}
			}
		}()
	}

	sweepExpiredGatherLocked := func(now time.Time) {
		for _, seq := range activeSeqs {
			qm := metas[seq]
			if qm != nil && !qm.settled && qm.onlineSeen && !now.Before(qm.gatherDeadline) {
				finalizeLocked(qm, false)
			}
		}
	}

	collectDueP2PRetriesLocked := func(now time.Time) []directPingTask {
		var due []directPingTask
		for _, seq := range activeSeqs {
			qm := metas[seq]
			if qm == nil || qm.settled || !qm.allowP2P || qm.bestLanUnicastMs > 0 || qm.bestOverlayUnicastMs > 0 || qm.bestWanP2PMs > 0 {
				continue
			}
			if qm.retryP2PCount >= 1 || qm.retryP2PAt.IsZero() || now.Before(qm.retryP2PAt) {
				continue
			}
			qm.retryP2PCount++
			for _, tpl := range qm.retryP2PTasks {
				p2pSeqGen++
				pSeq := p2pSeqGen
				p2pMetas[pSeq] = p2pPingMeta{qm: qm, targetAddr: copyUDPAddr(tpl.addr), routeGroup: tpl.routeGroup}
				tpl.seq = pSeq
				due = append(due, tpl)
			}
		}
		return due
	}

	sendRound()
	if overlayPool.hasAny() {
		tierWg.Add(1)
		go func() {
			defer tierWg.Done()
			timer := time.NewTimer(65 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-tierCtx.Done():
				return
			case <-timer.C:
			}

			stateMu.Lock()
			needTier2 := false
			for _, seq := range activeSeqs {
				qm := metas[seq]
				if qm != nil && !qm.settled && qm.overlayEnabled && !qm.lanOfferSeen && !qm.overlayOfferSeen {
					needTier2 = true
					break
				}
			}
			stateMu.Unlock()
			if !needTier2 {
				return
			}

			selfIPs := collectOverlaySelfIPs(overlaySnap)
			tier2IPs := ResolveDesktopOverlayProviderIPs(tierCtx, overlaySnap, selfIPs)
			if len(tier2IPs) > 0 {
				type tier2Target struct {
					seq   int
					room  string
					tok   string
					cliFP string
					fp    string
					port  int
				}
				stateMu.Lock()
				var batch []tier2Target
				for _, seq := range activeSeqs {
					qm := metas[seq]
					if qm != nil && !qm.settled && qm.overlayEnabled && !qm.lanOfferSeen && !qm.overlayOfferSeen {
						batch = append(batch, tier2Target{seq: seq, room: qm.room, tok: qm.token, cliFP: qm.cliFP, fp: qm.expectedFP, port: qm.lanPort})
					}
				}
				stateMu.Unlock()
				for _, ip := range tier2IPs {
					if tierCtx.Err() != nil {
						return
					}
					for _, t := range batch {
						disc := ControlPacket{
							Type:   MsgLanHostDiscover,
							Room:   t.room,
							Role:   "client",
							CertFP: t.cliFP,
							PeerFP: t.fp,
							Seq:    t.seq,
							SentNs: time.Now().UnixNano(),
						}
						SignControlPacket(&disc, "ldq-lan-discover", t.tok)
						_ = sendOverlayControlPacketToAddr(overlayPool, ds, overlaySnap, ip, t.port, disc)
					}
				}
			}

			t3Timer := time.NewTimer(65 * time.Millisecond)
			defer t3Timer.Stop()
			select {
			case <-tierCtx.Done():
				return
			case <-t3Timer.C:
			}

			subnetOrder := make([]netip.Prefix, 0, maxOverlayTier3Subnets)
			seenSubs := make(map[netip.Prefix]bool)
			stateMu.Lock()
			for _, seq := range activeSeqs {
				qm := metas[seq]
				if qm == nil || qm.settled || !qm.overlayEnabled || qm.lanOfferSeen || qm.overlayOfferSeen {
					continue
				}
				if !qm.overlayPlanBuilt {
					qm.overlayPlan = BuildOverlayDiscoveryPlan(overlaySnap, qm.overlayHintIPs, qm.forceOverlayScan)
					qm.overlayPlanBuilt = true
				}
				for _, sub := range qm.overlayPlan.Tier3Subnets {
					if !seenSubs[sub] {
						seenSubs[sub] = true
						subnetOrder = append(subnetOrder, sub)
					}
				}
			}
			stateMu.Unlock()

			for _, sub := range subnetOrder {
				if tierCtx.Err() != nil {
					return
				}
				hosts := GeneratePrioritizedSubnetHosts(sub, selfIPs)
				if len(hosts) == 0 {
					continue
				}
				RunPacedOverlayUnicast(tierCtx, hosts, LanPairDiscoveryPort, func(ua *net.UDPAddr) bool {
					if ua == nil || ua.IP == nil {
						return false
					}
					type sendItem struct {
						seq   int
						room  string
						tok   string
						cliFP string
						fp    string
						port  int
					}
					stateMu.Lock()
					var items []sendItem
					for _, seq := range activeSeqs {
						qm := metas[seq]
						if qm == nil || qm.settled || !qm.overlayEnabled || qm.lanOfferSeen || qm.overlayOfferSeen {
							continue
						}
						items = append(items, sendItem{seq: seq, room: qm.room, tok: qm.token, cliFP: qm.cliFP, fp: qm.expectedFP, port: qm.lanPort})
					}
					stateMu.Unlock()
					if len(items) == 0 {
						return false
					}
					addr, _ := netIPToNetipAddr(ua.IP)
					for _, item := range items {
						disc := ControlPacket{
							Type:   MsgLanHostDiscover,
							Room:   item.room,
							Role:   "client",
							CertFP: item.cliFP,
							PeerFP: item.fp,
							Seq:    item.seq,
							SentNs: time.Now().UnixNano(),
						}
						SignControlPacket(&disc, "ldq-lan-discover", item.tok)
						_ = sendOverlayControlPacketToAddr(overlayPool, ds, overlaySnap, addr, item.port, disc)
					}
					return true
				})
			}
		}()
	}
	retryDelays := []time.Duration{70 * time.Millisecond, 170 * time.Millisecond, 340 * time.Millisecond}
	retryIdx := 0
	nextRetryAt := time.Now().Add(retryDelays[0])
	gatherTick := time.NewTicker(35 * time.Millisecond)
	defer gatherTick.Stop()

waitLoop:
	for {
		select {
		case <-allSettled:
			break waitLoop
		case <-ctx.Done():
			break waitLoop
		case seq := <-dnsDoneCh:
			sendQueriesForSeq(seq)
		case now := <-gatherTick.C:
			stateMu.Lock()
			sweepExpiredGatherLocked(now)
			dueP2P := collectDueP2PRetriesLocked(now)
			stateMu.Unlock()
			sendDirectPings(dueP2P)
			if retryIdx < len(retryDelays) && !now.Before(nextRetryAt) {
				sendRound()
				retryIdx++
				if retryIdx < len(retryDelays) {
					nextRetryAt = now.Add(retryDelays[retryIdx])
				}
			}
		}
	}

	stateMu.Lock()
	for _, seq := range activeSeqs {
		qm := metas[seq]
		if qm != nil && !qm.settled && qm.onlineSeen {
			finalizeLocked(qm, false)
		}
	}
	stateMu.Unlock()
}

// FetchWallpaper retrieves the host's compressed 16:9 wallpaper thumbnail over an existing
// mutually authenticated ClientSession QUIC connection.
func (s *ClientSession) FetchWallpaper(ctx context.Context, knownHash string) (WallpaperSnapshot, bool, error) {
	if s == nil || s.qConn == nil {
		return WallpaperSnapshot{}, false, errors.New("tunnel session not connected")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	openCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	st, err := s.qConn.OpenStreamSync(openCtx)
	if err != nil {
		return WallpaperSnapshot{}, false, err
	}
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(4 * time.Second))

	cleanHash := strings.TrimSpace(knownHash)
	if len(cleanHash) > 64 {
		cleanHash = cleanHash[:64]
	}
	req := make([]byte, 2+len(cleanHash))
	req[0] = streamTypeWallpaper
	req[1] = byte(len(cleanHash))
	copy(req[2:], cleanHash)
	if _, err := st.Write(req); err != nil {
		return WallpaperSnapshot{}, false, err
	}

	var statusBuf [1]byte
	if _, err := io.ReadFull(st, statusBuf[:]); err != nil {
		return WallpaperSnapshot{}, false, err
	}
	status := statusBuf[0]
	if status == wallpaperStatusUnavailable {
		return WallpaperSnapshot{}, false, nil
	}
	if status != wallpaperStatusUpdated && status != wallpaperStatusUnchanged {
		return WallpaperSnapshot{}, false, fmt.Errorf("unexpected wallpaper status %d", status)
	}

	var hlBuf [1]byte
	if _, err := io.ReadFull(st, hlBuf[:]); err != nil {
		return WallpaperSnapshot{}, false, err
	}
	hashLen := int(hlBuf[0])
	if hashLen > 64 {
		return WallpaperSnapshot{}, false, fmt.Errorf("invalid wallpaper hash length %d", hashLen)
	}
	var curHash string
	if hashLen > 0 {
		hb := make([]byte, hashLen)
		if _, err := io.ReadFull(st, hb); err != nil {
			return WallpaperSnapshot{}, false, err
		}
		curHash = string(hb)
	}

	if status == wallpaperStatusUnchanged {
		return WallpaperSnapshot{Hash: curHash}, true, nil
	}

	var lenBuf [4]byte
	if _, err := io.ReadFull(st, lenBuf[:]); err != nil {
		return WallpaperSnapshot{}, false, err
	}
	jpegLen := int(binary.BigEndian.Uint32(lenBuf[:]))
	if jpegLen <= 0 || jpegLen > maxWallpaperFrameBytes {
		return WallpaperSnapshot{}, false, fmt.Errorf("invalid wallpaper jpeg size %d", jpegLen)
	}
	jpegBytes := make([]byte, jpegLen)
	if _, err := io.ReadFull(st, jpegBytes); err != nil {
		return WallpaperSnapshot{}, false, err
	}
	if curHash == "" {
		curHash = ComputeWallpaperHash(jpegBytes)
	}
	return WallpaperSnapshot{JPEG: jpegBytes, Hash: curHash}, false, nil
}

// FetchRemoteWallpaper establishes a short-lived authenticated QUIC tunnel, fetches the host's
// compressed wallpaper thumbnail (skipping download if knownHash matches), and closes immediately.
func FetchRemoteWallpaper(parentCtx context.Context, cfg ClientConfig, knownHash string) (WallpaperSnapshot, bool, error) {
	ctx := parentCtx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parentCtx, 15*time.Second)
		defer cancel()
	}
	if cfg.PunchTimeout <= 0 {
		cfg.PunchTimeout = 1100 * time.Millisecond
	}
	cfg.ListenAddr = ""
	cfg.StreamListenAddr = ""
	sess, err := StartClient(ctx, cfg)
	if err != nil {
		return WallpaperSnapshot{}, false, err
	}
	defer sess.Close()
	return sess.FetchWallpaper(ctx, knownHash)
}
