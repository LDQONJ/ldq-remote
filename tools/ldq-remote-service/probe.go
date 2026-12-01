package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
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
	IdentityDir      string             `json:"identityDir,omitempty"`
	BindIP           string             `json:"bindIP,omitempty"`
	LanDiscoveryPort int                `json:"lanDiscoveryPort,omitempty"`
}

type HostProbeResult struct {
	ProfileID      string             `json:"profileId"`
	Online         bool               `json:"online"`
	LatencyMs      int64              `json:"latencyMs,omitempty"`
	HostLastSeenMs int64              `json:"hostLastSeenMs,omitempty"`
	HostName       string             `json:"hostName,omitempty"`
	WallpaperHash  string             `json:"wallpaperHash,omitempty"`
	PeerFP         string             `json:"peerFingerprint,omitempty"`
	ServerAddrs    []string           `json:"serverAddrs,omitempty"`
	RelayServers   []RelayServerEntry `json:"relayServers,omitempty"`
	RelayDisabled  bool               `json:"relayDisabled,omitempty"`
	Error          string             `json:"error,omitempty"`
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
	probeCtx, cancel := context.WithTimeout(parentCtx, 1500*time.Millisecond)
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

func probeTunnelTargets(
	ctx context.Context,
	targets []HostProbeTarget,
	indices []int,
	results []HostProbeResult,
	mu *sync.Mutex,
) {
	type directPingTask struct {
		addr  *net.UDPAddr
		kind  string
		seq   int
		room  string
		token string
		cliFP string
	}
	type queryMeta struct {
		resultIdx         int
		room              string
		mode              string
		token             string
		expectedFP        string
		srvSecrets        map[string]string
		relayEntries      []RelayServerEntry
		cliFP             string
		allowP2P          bool
		lanEnabled        bool
		lanPort           int
		lanOfferSeen      bool
		srvAddrs          []*net.UDPAddr
		srvAddrSet        map[string]bool
		sentAt            time.Time
		repliedAddrs      map[string]bool
		relayDisabledSrvs map[string]bool
		relayEnabledSrvs  map[string]bool
		p2pPinged         map[string]bool
		onlineSeen        bool
		gatherDeadline    time.Time
		bestRelayE2EMs    int64
		bestClientRelayMs int64
		bestP2PMs         int64
		hostLastSeenMs    int64
		hostName          string
		wallpaperHash     string
		peerFP            string
		serverAddrs       []string
		settled           bool
	}

	metas := make(map[int]*queryMeta, len(indices))
	p2pMetas := make(map[int]*queryMeta)
	var activeSeqs []int
	sawLoopbackEvidence := false
	sawNonLoopback := false
	anyAllowP2P := false
	anyLanEnabled := false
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
		if targetBind == "127.0.0.1" {
			sawLoopbackEvidence = true
		} else if targetBind != "" {
			sawNonLoopback = true
		}

		var srvAll []*net.UDPAddr
		var srvSecrets map[string]string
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
			srv4, srv6, _, _, resolvedSecrets, rErr := resolveRelayServerEndpointsOrdered(ctx, effRelays, 34880)
			srvSecrets = resolvedSecrets
			srvAll = append(append([]*net.UDPAddr(nil), srv4...), srv6...)
			if rErr != nil || len(srvAll) == 0 {
				if !lanEnabled {
					mu.Lock()
					if rErr != nil {
						results[idx].Error = rErr.Error()
					} else {
						results[idx].Error = "no server endpoints resolved"
					}
					mu.Unlock()
					continue
				}
				srvAll = nil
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
			resultIdx:    idx,
			room:         room,
			mode:         mode,
			token:        t.Token,
			expectedFP:   NormalizeFingerprint(t.PeerFingerprint),
			srvSecrets:   srvSecrets,
			relayEntries: effRelays,
			cliFP:        cliFP,
			allowP2P:     allowP2P,
			lanEnabled:   lanEnabled,
			lanPort:      lanPort,
			srvAddrs:     srvAll,
			serverAddrs:  splitServerSpecs(RelayServerAddrsString(effRelays, 34880)),
			srvAddrSet:   addrSet,
			repliedAddrs: make(map[string]bool),
			p2pPinged:    make(map[string]bool),
		}
		activeSeqs = append(activeSeqs, seq)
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

	pending := len(activeSeqs)
	allSettled := make(chan struct{}, 1)
	var stateMu sync.Mutex

	// Caller must hold stateMu.
	finalizeLocked := func(qm *queryMeta, forceOffline bool) {
		if qm == nil || qm.settled {
			return
		}
		qm.settled = true
		pending--
		doneAll := pending <= 0

		online := qm.onlineSeen && !forceOffline
		var bestLat int64
		if online {
			bestLat = qm.bestRelayE2EMs
			if bestLat <= 0 {
				bestLat = qm.bestClientRelayMs
			}
			if (qm.allowP2P || qm.lanOfferSeen) && qm.bestP2PMs > 0 && (bestLat <= 0 || qm.bestP2PMs < bestLat) {
				bestLat = qm.bestP2PMs
			}
			if bestLat < 1 {
				bestLat = 1
			}
		}

		mu.Lock()
		r := &results[qm.resultIdx]
		r.Online = online
		r.RelayDisabled = allRespondingRelaysDisabled(qm.relayDisabledSrvs, qm.relayEnabledSrvs)
		if online {
			r.LatencyMs = bestLat
			r.HostLastSeenMs = qm.hostLastSeenMs
			r.HostName = qm.hostName
			r.WallpaperHash = qm.wallpaperHash
			r.PeerFP = qm.peerFP
			r.ServerAddrs = append([]string(nil), qm.serverAddrs...)
			r.RelayServers = append([]RelayServerEntry(nil), qm.relayEntries...)
		}
		mu.Unlock()

		if doneAll {
			select {
			case allSettled <- struct{}{}:
			default:
			}
		}
	}

	// Caller must hold stateMu.
	canSettleOnlineEarlyLocked := func(qm *queryMeta) bool {
		if !qm.onlineSeen {
			return false
		}
		if len(qm.srvAddrs) == 0 {
			return qm.lanOfferSeen
		}
		if len(qm.repliedAddrs) < len(qm.srvAddrs) {
			return false
		}
		if !qm.allowP2P {
			return true
		}
		return qm.bestP2PMs > 0 || len(qm.p2pPinged) == 0
	}

	ds.startControlLoops(ctx, func(raw []byte, udpRemote *net.UDPAddr, _ string) {
		if !isControlPacket(raw) || udpRemote == nil {
			return
		}
		pkt, decErr := decodeControlPacket(raw)
		if decErr != nil {
			return
		}

		if pkt.Type == MsgLanHostOffer {
			now := time.Now()
			nowNs := now.UnixNano()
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
			qm.lanOfferSeen = true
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
			if qm.bestP2PMs == 0 || lanMs < qm.bestP2PMs {
				qm.bestP2PMs = lanMs
			}
			if pkt.HostName != "" {
				qm.hostName = pkt.HostName
			}
			if pkt.WallpaperHash != "" {
				qm.wallpaperHash = pkt.WallpaperHash
			}
			qm.peerFP = offerFP
			if canSettleOnlineEarlyLocked(qm) {
				finalizeLocked(qm, false)
			}
			stateMu.Unlock()
			return
		}

		if pkt.Type == MsgPunchPong {
			nowNs := time.Now().UnixNano()
			stateMu.Lock()
			qm, ok := p2pMetas[pkt.Seq]
			if !ok || qm.settled || pkt.Room != qm.room {
				stateMu.Unlock()
				return
			}
			if !VerifyControlHMAC(&pkt, "ldq-punch", qm.token) {
				stateMu.Unlock()
				return
			}
			if pkt.SentNs > 0 {
				diffNs := nowNs - pkt.SentNs
				if diffNs > 0 && diffNs < int64(5*time.Second) {
					p2pMs := (diffNs + 500_000) / 1_000_000
					if p2pMs < 1 {
						p2pMs = 1
					}
					if qm.bestP2PMs == 0 || p2pMs < qm.bestP2PMs {
						qm.bestP2PMs = p2pMs
					}
				}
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
		if pkt.RelayRttMs > 0 {
			e2eMs := clientRelayMs + pkt.RelayRttMs
			if qm.bestRelayE2EMs == 0 || e2eMs < qm.bestRelayE2EMs {
				qm.bestRelayE2EMs = e2eMs
			}
		}
		if qm.bestClientRelayMs == 0 || clientRelayMs < qm.bestClientRelayMs {
			qm.bestClientRelayMs = clientRelayMs
		}

		if qm.hostName == "" && pkt.HostName != "" {
			qm.hostName = pkt.HostName
		}
		if pkt.WallpaperHash != "" {
			qm.wallpaperHash = pkt.WallpaperHash
		}
		if normPeer := NormalizeFingerprint(pkt.PeerFP); normPeer != "" {
			qm.peerFP = normPeer
		}
		if qm.hostLastSeenMs == 0 || pkt.HostLastSeenMs < qm.hostLastSeenMs {
			qm.hostLastSeenMs = pkt.HostLastSeenMs
		}

		if qm.allowP2P && len(pkt.Candidates) > 0 {
			for _, c := range pkt.Candidates {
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
				if tr, _, _ := ds.forAddr(ua); tr == nil {
					continue
				}
				key := ua.String()
				if qm.p2pPinged[key] {
					continue
				}
				qm.p2pPinged[key] = true
				p2pSeqGen++
				pSeq := p2pSeqGen
				p2pMetas[pSeq] = qm
				toPing = append(toPing, directPingTask{
					addr:  ua,
					kind:  c.Kind,
					seq:   pSeq,
					room:  qm.room,
					token: qm.token,
					cliFP: qm.cliFP,
				})
			}
		}

		if canSettleOnlineEarlyLocked(qm) {
			finalizeLocked(qm, false)
		}
		stateMu.Unlock()

		for _, task := range toPing {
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
			_ = ds.writeControl(ping, task.addr)
		}
	})

	bcastCache := make(map[int][]*net.UDPAddr)
	sendRound := func() {
		now := time.Now()
		for _, seq := range activeSeqs {
			stateMu.Lock()
			qm := metas[seq]
			if qm.settled {
				stateMu.Unlock()
				continue
			}
			if qm.sentAt.IsZero() {
				qm.sentAt = now
			}
			room := qm.room
			fp := qm.expectedFP
			tok := qm.token
			cliFP := qm.cliFP
			doLan := qm.lanEnabled && !qm.lanOfferSeen && ds.tr4 != nil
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
						_ = ds.writeControl(disc, bt)
					}
				}
			}

			if len(pendingSrvList) == 0 {
				continue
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
	}

	sweepExpiredGatherLocked := func(now time.Time) {
		for _, seq := range activeSeqs {
			qm := metas[seq]
			if qm != nil && !qm.settled && qm.onlineSeen && !now.Before(qm.gatherDeadline) {
				finalizeLocked(qm, false)
			}
		}
	}

	sendRound()
	retryDelays := []time.Duration{220 * time.Millisecond, 360 * time.Millisecond}
	retryIdx := 0
	nextRetryAt := time.Now().Add(retryDelays[0])
	gatherTick := time.NewTicker(40 * time.Millisecond)
	defer gatherTick.Stop()

waitLoop:
	for {
		select {
		case <-allSettled:
			break waitLoop
		case <-ctx.Done():
			break waitLoop
		case now := <-gatherTick.C:
			stateMu.Lock()
			sweepExpiredGatherLocked(now)
			stateMu.Unlock()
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
		ctx, cancel = context.WithTimeout(parentCtx, 9*time.Second)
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
