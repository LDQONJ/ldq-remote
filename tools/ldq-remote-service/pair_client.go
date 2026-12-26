package tunnel

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// pairTerminalError marks an authoritative host rejection or security failure during
// streamTypePairEnroll so concurrent transport paths do not retry or burn PIN attempts.
type pairTerminalError struct {
	err error
}

func (e pairTerminalError) Error() string {
	return e.err.Error()
}

func (e pairTerminalError) Unwrap() error {
	return e.err
}

type PairHostRequest struct {
	IdentityDir      string             `json:"identityDir"`
	DeviceName       string             `json:"deviceName"`
	DeviceType       string             `json:"deviceType,omitempty"`
	QRURI            string             `json:"qrUri,omitempty"`
	PinCode          string             `json:"pinCode,omitempty"`
	ServerAddr       string             `json:"serverAddr,omitempty"`
	RelayServers     []RelayServerEntry `json:"relayServers,omitempty"`
	ServerToken      string             `json:"serverToken,omitempty"`
	BindIP           string             `json:"bindIP,omitempty"`
	LanDiscoveryPort        int                 `json:"lanDiscoveryPort,omitempty"`
	PeerHintIPs             []string            `json:"peerHintIps,omitempty"`
	DisableOverlayDiscovery bool                `json:"disableOverlayDiscovery,omitempty"`
	InitiatorHost           *PeerHostDescriptor `json:"initiatorHost,omitempty"`
	AllowPeerControlMe      bool                `json:"allowPeerControlMe,omitempty"`
	Timeout            time.Duration
}

type PairHostResult struct {
	HostName              string             `json:"hostName"`
	HostFingerprint       string             `json:"hostFingerprint"`
	HostClientFingerprint string             `json:"hostClientFingerprint,omitempty"`
	AllowPeerControlMe    bool               `json:"allowPeerControlMe,omitempty"`
	LocalFP               string             `json:"localFingerprint"`
	ServerHost      string             `json:"serverHost"`
	ServerPort      int                `json:"serverPort"`
	ServerAddrs     []string           `json:"serverAddrs,omitempty"`
	RelayServers    []RelayServerEntry `json:"relayServers,omitempty"`
	Room            string             `json:"room"`
	Token           string             `json:"token"`
	ServerToken     string             `json:"serverToken,omitempty"`
	TargetPort      int                `json:"targetPort"`
	StreamPort      int                `json:"streamPort"`
	WallpaperBase64 string             `json:"wallpaperBase64,omitempty"`
	WallpaperHash   string             `json:"wallpaperHash,omitempty"`
	HostOS          string             `json:"hostOs,omitempty"`
	Headless        bool               `json:"headless,omitempty"`
	ScreenWidth           int                       `json:"screenWidth,omitempty"`
	ScreenHeight          int                       `json:"screenHeight,omitempty"`
	VideoEncoders         *VideoEncoderCapabilities `json:"videoEncoders,omitempty"`
	PairedAtMs            int64                     `json:"pairedAtMs,omitempty"`
	OverlayIPs            []string           `json:"overlayIps,omitempty"`
}

func PairHost(parentCtx context.Context, req PairHostRequest) (*PairHostResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 18 * time.Second
	}

	idDir := strings.TrimSpace(req.IdentityDir)
	if idDir == "" {
		idDir = DefaultStateDir()
	}
	identity, err := LoadOrCreateIdentity(filepath.Join(idDir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		return nil, fmt.Errorf("初始化本机设备证书失败: %w", err)
	}

	var (
		authKind       string
		pairSecret     string
		expectedHostFP string
		room           string
		serverAddrStr  string
		relayEntries   []RelayServerEntry
		initialLan     []string
	)
	reqRelays := NormalizeRelayServerEntries(req.RelayServers, 34880)
	reqServerToken := strings.TrimSpace(req.ServerToken)

	if strings.TrimSpace(req.QRURI) != "" {
		parsed, pErr := ParsePairURI(req.QRURI)
		if pErr != nil {
			return nil, pErr
		}
		authKind = "qr"
		pairSecret = parsed.QRSecret
		expectedHostFP = parsed.HostFingerprint
		room = parsed.Room
		serverAddrStr = strings.TrimSpace(parsed.ServerAddr)
		fallbackTok := strings.TrimSpace(parsed.ServerToken)
		if fallbackTok == "" {
			fallbackTok = reqServerToken
		}
		relayEntries = mergePairRelayEntries(parsed.RelayServers, reqRelays, parsed.ServerAddr, fallbackTok)
		if extraStr := strings.TrimSpace(req.ServerAddr); extraStr != "" {
			if serverAddrStr == "" {
				serverAddrStr = extraStr
			} else {
				serverAddrStr = mergeServerAddrStrings(serverAddrStr, []string{extraStr}, 34880)
			}
			relayEntries = mergePairRelayEntries(relayEntries, nil, extraStr, fallbackTok)
		}
		initialLan = parsed.LocalAddrs
	} else {
		pin := NormalizePinCode(req.PinCode)
		if !IsValidPinCode(pin) {
			return nil, errors.New("请输入完整的配对码或扫描二维码")
		}
		authKind = "pin"
		pairSecret = pin
		serverAddrStr = strings.TrimSpace(req.ServerAddr)
		if serverAddrStr == "" && len(reqRelays) > 0 {
			serverAddrStr = RelayServerAddrsString(reqRelays, 34880)
		}
		relayEntries = mergePairRelayEntries(reqRelays, nil, serverAddrStr, reqServerToken)
	}

	var srv4, srv6 []*net.UDPAddr
	srvSecrets := make(map[string]string)
	if len(relayEntries) > 0 {
		var rErr error
		srv4, srv6, _, _, srvSecrets, rErr = resolveRelayServerEndpointsOrdered(parentCtx, relayEntries, 34880)
		if rErr != nil && len(initialLan) == 0 && authKind == "qr" {
			return nil, fmt.Errorf("解析服务器地址失败: %w", rErr)
		}
	} else if serverAddrStr != "" {
		var rErr error
		srv4, srv6, rErr = resolveServerEndpoints(serverAddrStr, 34880)
		if rErr != nil && len(initialLan) == 0 && authKind == "qr" {
			return nil, fmt.Errorf("解析服务器地址失败: %w", rErr)
		}
	}
	srvAddrs := append(append([]*net.UDPAddr(nil), srv4...), srv6...)
	srvAddrSet := make(map[string]bool, len(srvAddrs)*2)
	for _, sa := range srvAddrs {
		if sa == nil {
			continue
		}
		k := sa.String()
		nk := normUDPAddrKey(sa)
		srvAddrSet[k] = true
		if nk != "" {
			srvAddrSet[nk] = true
			if sec := srvSecrets[k]; sec != "" && srvSecrets[nk] == "" {
				srvSecrets[nk] = sec
			}
		}
	}

	ds, err := newDualStackTransport(req.BindIP, true, true)
	if err != nil {
		return nil, fmt.Errorf("创建配对 UDP Socket 失败: %w", err)
	}
	defer ds.close()
	lanDS, wifiHint := newAndroidWifiCompanionTransport(req.BindIP, true, true)
	if lanDS != nil {
		defer lanDS.close()
	}
	overlayPool, overlaySnap := newOverlayTransportPool(req.BindIP, req.DisableOverlayDiscovery)
	var overlayWg sync.WaitGroup
	if overlayPool != nil {
		defer overlayPool.close()
	}

	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer func() {
		cancel()
		overlayWg.Wait()
	}()

	lanPort := req.LanDiscoveryPort
	if lanPort == 0 {
		lanPort = LanPairDiscoveryPort
	}

	lookupKey := ""
	udpPairSecret := pairSecret
	if authKind == "pin" {
		now := time.Now()
		lookupKey = PairLookupKeyAt(pairSecret, now)
		udpPairSecret = LanPairKeyHexAt(pairSecret, now)
	}

	type peerOffer struct {
		hostFP     string
		addrs      []*net.UDPAddr
		fromServer bool
	}
	type pairPunchTarget struct {
		addr       *net.UDPAddr
		roundsSent int
		confirmed  bool
	}

	const pairPunchRounds = 6

	offerCh := make(chan peerOffer, 8)
	punchReadyCh := make(chan *net.UDPAddr, 16)
	punchSignalCh := make(chan struct{}, 8)
	unconfirmedDialCh := make(chan struct{}, 2)
	aggStartCh := make(chan struct{}, 1)
	natObsCh := make(chan struct{}, 8)
	hostNatCh := make(chan struct{}, 4)
	replay := NewReplayGuard()

	aggressivePID := NewNonceHex()[:16]

	var (
		stateMu             sync.Mutex
		discoveredFP        = NormalizeFingerprint(expectedHostFP)
		serverReady         bool
		natProbeResponded   bool
		gotServerPeerInfo   bool
		gotLanOffer         bool
		activeSrvAddr       *net.UDPAddr
		inFlightDialKeys    = make(map[string]bool)
		dialedOnceKeys      = make(map[string]bool)
		punchTargets        []*pairPunchTarget
		punchTargetIdx      = make(map[string]int)
		gotDirectAck        bool
		fallbackScheduled   bool
		aggScheduled        bool
		aggStarted          bool
		pinCompatJoinSent   bool
		relayDisabledSrvs   = make(map[string]bool)
		relayEnabledSrvs    = make(map[string]bool)
		srvUnknownToken     = make(map[string]bool)
		natObsByTarget      = make(map[string]*net.UDPAddr)
		natProbeTargetSeen  = make(map[string]bool)
		natProbeSecrets     = make(map[string]string)
		natProbeTargets     []*net.UDPAddr
		natProbeSeqGen      int
		observedV4          string
		hostNAT             NATDetectionResult
		discoveredOvIPs     []string
	)

	secretForServer := func(addr *net.UDPAddr) (string, bool) {
		if addr == nil {
			return "", false
		}
		k := addr.String()
		nk := normUDPAddrKey(addr)
		if srvAddrSet[k] || (nk != "" && srvAddrSet[nk]) {
			sec := srvSecrets[k]
			if sec == "" && nk != "" {
				sec = srvSecrets[nk]
			}
			return sec, true
		}
		return "", false
	}

	effectiveProbeRoomLocked := func() string {
		if room != "" {
			return room
		}
		if lookupKey != "" {
			return "pair:" + lookupKey
		}
		return "pair-probe"
	}

	ingestNatObsAndFollowUpsLocked := func(
		udpRemote *net.UDPAddr,
		fam string,
		observed string,
		extraSpecs []string,
		sec string,
		allowTokenlessProbe bool,
	) []*net.UDPAddr {
		srcKey := normUDPAddrKey(udpRemote)
		if fam != "v6" && observed != "" {
			observedV4 = observed
			if ua, uErr := net.ResolveUDPAddr("udp4", observed); uErr == nil {
				if nu := normalizeUDPAddr(ua); nu != nil {
					if srcKey != "" {
						natObsByTarget[srcKey] = nu
					}
					select {
					case natObsCh <- struct{}{}:
					default:
					}
				}
			}
		}
		if sec == "" && !allowTokenlessProbe {
			return nil
		}
		var followUpTargets []*net.UDPAddr
		for _, spec := range extraSpecs {
			if pa := resolveNATProbeAddrSpec(spec, udpRemote); pa != nil {
				pk := normUDPAddrKey(pa)
				if pk == "" {
					pk = pa.String()
				}
				if !natProbeTargetSeen[pk] {
					natProbeTargetSeen[pk] = true
					natProbeSecrets[pk] = sec
					natProbeTargets = append(natProbeTargets, pa)
					followUpTargets = append(followUpTargets, pa)
				}
			}
		}
		return followUpTargets
	}

	sendNatProbeList := func(targets []*net.UDPAddr, secOverride string, useOverride bool) {
		if !ds.hasV4() || len(targets) == 0 {
			return
		}
		for _, ft := range targets {
			if ft == nil {
				continue
			}
			sec := secOverride
			if !useOverride {
				var known bool
				sec, known = secretForServer(ft)
				if !known {
					stateMu.Lock()
					sec = natProbeSecrets[normUDPAddrKey(ft)]
					stateMu.Unlock()
				}
			}
			stateMu.Lock()
			fk := normUDPAddrKey(ft)
			if fk == "" {
				fk = ft.String()
			}
			if srvUnknownToken[fk] {
				stateMu.Unlock()
				continue
			}
			natProbeSeqGen++
			pSeq := natProbeSeqGen
			pRoom := effectiveProbeRoomLocked()
			stateMu.Unlock()

			probe := ControlPacket{
				Type:   MsgNatProbe,
				Room:   pRoom,
				Role:   "client",
				CertFP: identity.Fingerprint,
				Seq:    pSeq,
				SentNs: time.Now().UnixNano(),
			}
			if sec != "" {
				SignControlPacket(&probe, "ldq-server", sec)
			} else {
				probe.Timestamp = time.Now().UnixMilli()
				probe.Nonce = NewNonceHex()
			}
			_ = ds.writeControl(probe, ft)
		}
	}

	pushOffer := func(o peerOffer) {
		select {
		case offerCh <- o:
		default:
		}
	}

	addDirectTargets := func(addrs []*net.UDPAddr, fromServer bool) {
		if len(addrs) == 0 {
			return
		}
		var added bool
		var scheduleFallback bool
		stateMu.Lock()
		for _, a := range addrs {
			if a == nil {
				continue
			}
			na := normalizeUDPAddr(a)
			if na == nil {
				continue
			}
			if tr, _, _ := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, na, "", wifiHint).forAddr(na); tr == nil {
				continue
			}
			k := na.String()
			if _, ok := punchTargetIdx[k]; !ok {
				punchTargetIdx[k] = len(punchTargets)
				punchTargets = append(punchTargets, &pairPunchTarget{addr: copyUDPAddr(na)})
				added = true
			}
		}
		if fromServer && added && !fallbackScheduled {
			fallbackScheduled = true
			scheduleFallback = true
		}
		stateMu.Unlock()
		if added {
			select {
			case punchSignalCh <- struct{}{}:
			default:
			}
		}
		if scheduleFallback {
			// Match client.go behavior: if return MsgPunchPong is lost after client finishes its
			// 6 punch bursts (~900ms), dial unconfirmed direct public endpoints as a backup.
			time.AfterFunc(950*time.Millisecond, func() {
				if ctx.Err() == nil {
					select {
					case unconfirmedDialCh <- struct{}{}:
					default:
					}
				}
			})
		}
	}

	if len(initialLan) > 0 {
		var addrs []*net.UDPAddr
		for _, raw := range initialLan {
			if u, rErr := net.ResolveUDPAddr("udp", raw); rErr == nil {
				if nu := normalizeUDPAddr(u); nu != nil {
					addrs = append(addrs, nu)
				}
			}
		}
		if len(addrs) > 0 {
			addDirectTargets(addrs, false)
			pushOffer(peerOffer{hostFP: expectedHostFP, addrs: addrs})
		}
	}

	// Multi-round staggered P2P punch loop matching StartClient (6 rounds @ 150ms until direct reply,
	// then 25ms fast burst for remaining quality/hole confirmation rounds).
	go func() {
		seq := 1
		for {
			if ctx.Err() != nil {
				return
			}
			stateMu.Lock()
			curRoom := room
			confirmedNow := gotDirectAck
			var pending []*net.UDPAddr
			for _, pt := range punchTargets {
				if pt != nil && pt.roundsSent < pairPunchRounds {
					pt.roundsSent++
					pending = append(pending, copyUDPAddr(pt.addr))
				}
			}
			stateMu.Unlock()

			if len(pending) == 0 {
				select {
				case <-ctx.Done():
					return
				case <-punchSignalCh:
					continue
				}
			}

			sentNs := time.Now().UnixNano()
			for _, dst := range pending {
				ping := ControlPacket{
					Type:   MsgPunchPing,
					Room:   curRoom,
					Role:   "client",
					CertFP: identity.Fingerprint,
					Seq:    seq,
					SentNs: sentNs,
				}
				SignControlPacket(&ping, "ldq-pair-punch", udpPairSecret)
				_ = selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, dst, "", wifiHint).writeControl(ping, dst)
			}
			seq++

			waitDur := 150 * time.Millisecond
			if confirmedNow {
				waitDur = 25 * time.Millisecond
			}
			t := time.NewTimer(waitDur)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-punchSignalCh:
				t.Stop()
			case <-t.C:
			}
		}
	}()

	enrollSem := make(chan struct{}, 1)
	var enrollWon atomic.Bool
	var enrollTerminal atomic.Bool

	sendPairPunchPong := func(rxDS *dualStackTransport, dst *net.UDPAddr, pRoom string, seq int, sentNs int64) {
		if rxDS == nil || dst == nil {
			return
		}
		pong := ControlPacket{
			Type:   MsgPunchPong,
			Room:   pRoom,
			Role:   "client",
			CertFP: identity.Fingerprint,
			Seq:    seq,
			SentNs: sentNs,
		}
		SignControlPacket(&pong, "ldq-pair-punch", udpPairSecret)
		_ = rxDS.writeControl(pong, dst)
	}

	handlePairPacket := func(raw []byte, udpRemote *net.UDPAddr, fam string, rxDS *dualStackTransport) {
		if !isControlPacket(raw) {
			return
		}
		pkt, decErr := decodeControlPacket(raw)
		if decErr != nil {
			return
		}

		switch pkt.Type {
		case MsgLanPairOffer:
			if authKind != "pin" {
				return
			}
			if replay.CheckAndRecord("lanoffer:"+ipKeyFromAddr(udpRemote), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if !VerifyControlHMAC(&pkt, "ldq-lan-offer", udpPairSecret) {
				return
			}
			fp := NormalizeFingerprint(pkt.CertFP)
			if len(fp) != 64 {
				return
			}
			var addrs []*net.UDPAddr
			for _, rawAddr := range pkt.LocalAddrs {
				if u, e := net.ResolveUDPAddr("udp", rawAddr); e == nil {
					if nu := normalizeUDPAddr(u); nu != nil {
						addrs = append(addrs, nu)
					}
				}
			}
			if len(addrs) == 0 && udpRemote != nil {
				addrs = append(addrs, copyUDPAddr(udpRemote))
			}
			normRemote := normalizeUDPAddr(udpRemote)
			stateMu.Lock()
			if discoveredFP == "" {
				discoveredFP = fp
			}
			gotLanOffer = true
			if normRemote != nil && (overlaySnap.IsOverlayIP(normRemote.IP) || isCGNATRFC6598(normRemote.IP) || isTailscaleULA(normRemote.IP)) {
				RecordOverlayActivePeer(normRemote.IP)
				discoveredOvIPs = append(discoveredOvIPs, normRemote.IP.String())
			}
			if ov := ExtractOverlayIPsFromAddrs(pkt.LocalAddrs, overlaySnap); len(ov) > 0 {
				discoveredOvIPs = append(discoveredOvIPs, ov...)
			}
			stateMu.Unlock()
			addDirectTargets(addrs, false)
			pushOffer(peerOffer{hostFP: fp, addrs: addrs})

		case MsgRegistered, MsgPairPeerInfo, MsgPeerInfo:
			sec, knownSrv := secretForServer(udpRemote)
			if !knownSrv {
				return
			}
			if (pkt.Type == MsgPeerInfo || pkt.Type == MsgRegistered) && sec != "" && !VerifyControlHMAC(&pkt, "ldq-server", sec) {
				return
			}
			if replay.CheckAndRecord("srvpair:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			fp := NormalizeFingerprint(pkt.PeerFP)
			var targets []*net.UDPAddr
			seenTargets := make(map[string]bool)
			addTarget := func(rawAddr string) {
				if rawAddr == "" {
					return
				}
				if u, e := net.ResolveUDPAddr("udp", rawAddr); e == nil {
					if nu := normalizeUDPAddr(u); nu != nil && !seenTargets[nu.String()] {
						seenTargets[nu.String()] = true
						targets = append(targets, nu)
					}
				}
			}
			for _, c := range pkt.Candidates {
				if !isRelayRoute(c.Kind) {
					addTarget(c.Addr)
				}
			}
			for _, l := range pkt.LocalAddrs {
				addTarget(l)
			}
			addTarget(pkt.PeerPublic)

			var (
				followUpTargets []*net.UDPAddr
				compatJoinRoom  string
				compatJoinFP    string
				scheduleAgg     bool
			)
			stateMu.Lock()
			recordRelayCapability(relayDisabledSrvs, relayEnabledSrvs, udpRemote, pkt.RelayDisabled)
			if sec == "" && pkt.Sig != "" {
				if nk := normUDPAddrKey(udpRemote); nk != "" {
					srvUnknownToken[nk] = true
				}
			}
			if fp != "" && discoveredFP == "" {
				discoveredFP = fp
			}
			if pkt.Room != "" && room == "" {
				room = pkt.Room
			}
			serverReady = true
			if activeSrvAddr == nil {
				activeSrvAddr = copyUDPAddr(udpRemote)
			}
			if len(targets) > 0 {
				gotServerPeerInfo = true
			}
			followUpTargets = ingestNatObsAndFollowUpsLocked(udpRemote, fam, pkt.Observed, pkt.ServerAddrs, sec, pkt.Sig == "")
			if authKind == "pin" && pkt.Type == MsgPairPeerInfo && discoveredFP != "" && room != "" && sec != "" && !pinCompatJoinSent {
				pinCompatJoinSent = true
				compatJoinRoom = room
				compatJoinFP = discoveredFP
			}
			if len(srv4) > 0 && ds.hasV4() && !aggScheduled && len(collectDirectV4TargetsFromAddrs(targets)) > 0 {
				aggScheduled = true
				scheduleAgg = true
			}
			stateMu.Unlock()

			if len(followUpTargets) > 0 {
				sendNatProbeList(followUpTargets, sec, true)
			}
			if compatJoinRoom != "" && compatJoinFP != "" {
				// Backwards compatibility for pre-existing signaling servers that only forward MsgPunchCoord via rm.clients.
				compatJoin := ControlPacket{
					Type:       MsgJoin,
					Room:       compatJoinRoom,
					Role:       "client",
					Mode:       ModeP2P,
					CertFP:     identity.Fingerprint,
					PeerFP:     compatJoinFP,
					LocalAddrs: collectCombinedLocalAddrsWithOverlay(ds, lanDS, overlayPool),
				}
				signServerControlPacket(&compatJoin, sec)
				_ = ds.writeControl(compatJoin, udpRemote)
			}
			if len(targets) > 0 {
				addDirectTargets(targets, true)
				pushOffer(peerOffer{hostFP: fp, addrs: targets, fromServer: true})
			}
			if scheduleAgg {
				time.AfterFunc(1050*time.Millisecond, func() {
					if ctx.Err() == nil && !enrollWon.Load() && !enrollTerminal.Load() {
						select {
						case aggStartCh <- struct{}{}:
						default:
						}
					}
				})
			}

		case MsgNatProbeResp:
			srcKey := normUDPAddrKey(udpRemote)
			sec, knownSrv := secretForServer(udpRemote)
			if !knownSrv {
				stateMu.Lock()
				s, ok := natProbeSecrets[srcKey]
				stateMu.Unlock()
				if !ok {
					return
				}
				sec = s
			}
			if sec != "" && !VerifyControlHMAC(&pkt, "ldq-server", sec) {
				return
			}
			if replay.CheckAndRecord("pairnatp:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			stateMu.Lock()
			natProbeResponded = true
			if sec == "" && pkt.Sig != "" && srcKey != "" {
				srvUnknownToken[srcKey] = true
			}
			followUpTargets := ingestNatObsAndFollowUpsLocked(udpRemote, fam, pkt.Observed, pkt.ServerAddrs, sec, pkt.Sig == "")
			stateMu.Unlock()
			if len(followUpTargets) > 0 {
				sendNatProbeList(followUpTargets, sec, true)
			}

		case MsgPunchCoord:
			if _, knownSrv := secretForServer(udpRemote); !knownSrv {
				return
			}
			sec, _ := secretForServer(udpRemote)
			if sec != "" && !VerifyControlHMAC(&pkt, "ldq-server", sec) {
				return
			}
			if replay.CheckAndRecord("paircoord:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			stateMu.Lock()
			wantFP := discoveredFP
			stateMu.Unlock()
			if wantFP != "" && NormalizeFingerprint(pkt.CertFP) != wantFP {
				return
			}
			if !VerifyPunchCoordPacket(&pkt, udpPairSecret) {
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
				stateMu.Lock()
				hostNAT = det
				stateMu.Unlock()
				var coordAddrs []*net.UDPAddr
				for _, l := range pkt.LocalAddrs {
					if ua, uErr := net.ResolveUDPAddr("udp4", strings.TrimSpace(l)); uErr == nil {
						if nu := normalizeUDPAddr(ua); nu != nil && nu.Port > 0 {
							coordAddrs = append(coordAddrs, nu)
						}
					}
				}
				for _, c := range pkt.Candidates {
					if !isRelayRoute(c.Kind) && c.Addr != "" {
						if ua, uErr := net.ResolveUDPAddr("udp", c.Addr); uErr == nil {
							if nu := normalizeUDPAddr(ua); nu != nil && nu.Port > 0 {
								coordAddrs = append(coordAddrs, nu)
							}
						}
					}
				}
				if len(coordAddrs) > 0 {
					addDirectTargets(coordAddrs, true)
				}
				select {
				case hostNatCh <- struct{}{}:
				default:
				}
			}

		case MsgPunchPing, MsgPunchPong:
			if replay.CheckAndRecord("pairpunch:"+ipKeyFromAddr(udpRemote), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if !VerifyControlHMAC(&pkt, "ldq-pair-punch", udpPairSecret) {
				return
			}
			stateMu.Lock()
			wantFP := discoveredFP
			if udpRemote != nil {
				rk := udpRemote.String()
				if idx, ok := punchTargetIdx[rk]; ok && idx < len(punchTargets) && punchTargets[idx] != nil {
					punchTargets[idx].confirmed = true
				}
				gotDirectAck = true
			}
			stateMu.Unlock()
			select {
			case punchSignalCh <- struct{}{}:
			default:
			}
			if wantFP != "" && NormalizeFingerprint(pkt.CertFP) != wantFP {
				return
			}
			if pkt.Type == MsgPunchPing {
				sendPairPunchPong(rxDS, udpRemote, pkt.Room, pkt.Seq, pkt.SentNs)
			}
			select {
			case punchReadyCh <- copyUDPAddr(udpRemote):
			default:
			}
		}
	}
	ds.startControlLoops(ctx, func(raw []byte, udpRemote *net.UDPAddr, fam string) {
		handlePairPacket(raw, udpRemote, fam, ds)
	})
	if lanDS != nil {
		lanDS.startControlLoops(ctx, func(raw []byte, udpRemote *net.UDPAddr, fam string) {
			handlePairPacket(raw, udpRemote, fam, lanDS)
		})
	}
	if overlayPool != nil {
		for _, entry := range overlayPool.entries {
			if entry.ds != nil {
				entryDS := entry.ds
				entryDS.startControlLoops(ctx, func(raw []byte, udpRemote *net.UDPAddr, fam string) {
					handlePairPacket(raw, udpRemote, fam, entryDS)
				})
			}
		}
	}

	lanSendDS := ds
	if lanDS.hasV4() {
		lanSendDS = lanDS
	}
	_, _, lanSendConn4 := lanSendDS.forFamily("v4")
	ovPairPlan := buildOverlayDiscoveryPlanWithMatchMode(overlaySnap, req.PeerHintIPs, true, true)
	sendOverlayPairUnicast := func(addr netip.Addr) bool {
		if lanPort <= 0 || !addr.IsValid() {
			return false
		}
		nonce := NewNonceHex()
		disc := ControlPacket{
			Type:      MsgLanPairDiscover,
			Role:      "client",
			CertFP:    identity.Fingerprint,
			Timestamp: time.Now().UnixMilli(),
			Nonce:     nonce,
			Sig:       ComputeLanPairProbeWithKey(udpPairSecret, nonce),
		}
		return sendOverlayControlPacketToAddr(overlayPool, ds, overlaySnap, addr, lanPort, disc)
	}
	if authKind == "pin" && lanPort > 0 && lanSendConn4 != nil {
		overlayWg.Add(1)
		go func() {
			defer overlayWg.Done()
			bcasts := collectBroadcastTargets(lanPort, req.BindIP)
			for i := 0; i < 4; i++ {
				if ctx.Err() != nil {
					return
				}
				nonce := NewNonceHex()
				disc := ControlPacket{
					Type:      MsgLanPairDiscover,
					Role:      "client",
					CertFP:    identity.Fingerprint,
					Timestamp: time.Now().UnixMilli(),
					Nonce:     nonce,
					Sig:       ComputeLanPairProbeWithKey(udpPairSecret, nonce),
				}
				if raw, e := encodeControlPacket(disc); e == nil {
					for _, dst := range bcasts {
						_, _ = lanSendConn4.WriteToUDP(raw, dst)
					}
				}
				for _, addr := range ovPairPlan.Tier0Hints {
					sendOverlayPairUnicast(addr)
				}
				for _, addr := range ovPairPlan.Tier1Precise {
					sendOverlayPairUnicast(addr)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(320 * time.Millisecond):
				}
			}
		}()
	} else if authKind == "pin" && lanPort > 0 && ovPairPlan.HasWork() {
		overlayWg.Add(1)
		go func() {
			defer overlayWg.Done()
			for i := 0; i < 4; i++ {
				if ctx.Err() != nil {
					return
				}
				for _, addr := range ovPairPlan.Tier0Hints {
					sendOverlayPairUnicast(addr)
				}
				for _, addr := range ovPairPlan.Tier1Precise {
					sendOverlayPairUnicast(addr)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(320 * time.Millisecond):
				}
			}
		}()
	}

	if authKind == "pin" && lanPort > 0 && (overlayPool.hasAny() || len(req.PeerHintIPs) > 0) {
		overlayWg.Add(1)
		go func() {
			defer overlayWg.Done()
			t := time.NewTimer(55 * time.Millisecond)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			stateMu.Lock()
			doneNow := gotLanOffer || enrollWon.Load()
			stateMu.Unlock()
			if doneNow {
				return
			}
			tier2IPs := ResolveDesktopOverlayProviderIPs(ctx, overlaySnap, ovPairPlan.SelfIPs)
			for _, ip := range tier2IPs {
				if ctx.Err() != nil || enrollWon.Load() {
					return
				}
				sendOverlayPairUnicast(ip)
			}
			for _, sub := range ovPairPlan.Tier3Subnets {
				if ctx.Err() != nil || enrollWon.Load() {
					return
				}
				hosts := GeneratePrioritizedSubnetHosts(sub, ovPairPlan.SelfIPs)
				RunPacedOverlayUnicast(ctx, hosts, lanPort, func(ua *net.UDPAddr) bool {
					stateMu.Lock()
					doneNow = gotLanOffer || enrollWon.Load()
					stateMu.Unlock()
					if doneNow || ua == nil || ua.IP == nil {
						return false
					}
					if a, ok := netIPToNetipAddr(ua.IP); ok {
						sendOverlayPairUnicast(a)
					}
					return true
				})
			}
		}()
	}

	if len(srvAddrs) > 0 {
		// Probe NAT in parallel during Phase 1 for servers with known tokens so aggressive escalation has zero cold-start RTT.
		var authSrv4 []*net.UDPAddr
		stateMu.Lock()
		for _, sa := range srv4 {
			if sa == nil {
				continue
			}
			nk := normUDPAddrKey(sa)
			if nk == "" {
				nk = sa.String()
			}
			if sec, _ := secretForServer(sa); sec != "" {
				natProbeTargetSeen[nk] = true
				natProbeSecrets[nk] = sec
				authSrv4 = append(authSrv4, sa)
			}
		}
		stateMu.Unlock()
		if len(authSrv4) > 0 {
			sendNatProbeList(authSrv4, "", false)
		}

		go func() {
			for i := 0; i < 4; i++ {
				if ctx.Err() != nil {
					return
				}
				if authKind == "pin" {
					stateMu.Lock()
					doneLookup := gotServerPeerInfo
					stateMu.Unlock()
					if doneLookup {
						return
					}
				}
				if authKind == "qr" {
					for _, sa := range srvAddrs {
						if sa == nil {
							continue
						}
						join := ControlPacket{
							Type:       MsgJoin,
							Room:       room,
							Role:       "client",
							Mode:       ModeP2P,
							CertFP:     identity.Fingerprint,
							PeerFP:     expectedHostFP,
							LocalAddrs: collectCombinedLocalAddrsWithOverlay(ds, lanDS, overlayPool),
						}
						sec, _ := secretForServer(sa)
						signServerControlPacket(&join, sec)
						_ = ds.writeControl(join, sa)
					}
				} else {
					q := ControlPacket{
						Type:       MsgPairQuery,
						Role:       "client",
						Mode:       ModeP2P,
						CertFP:     identity.Fingerprint,
						LocalAddrs: collectCombinedLocalAddrsWithOverlay(ds, lanDS, overlayPool),
						PairKey:    lookupKey,
						Timestamp:  time.Now().UnixMilli(),
						Nonce:      NewNonceHex(),
					}
					for _, sa := range srvAddrs {
						_ = ds.writeControl(q, sa)
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(750 * time.Millisecond):
				}
			}
		}()
	}

	enrollOverQUICWithDS := func(dialCtx context.Context, customDS *dualStackTransport, dst *net.UDPAddr, pinHostFP string) (*PairHostResult, error) {
		var actualHostFP string
		dialDS := customDS
		if dialDS == nil {
			dialDS = selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, dst, "", wifiHint)
		}
		qConn, _, dErr := dialQUICWithALPNFallback(dialCtx, dialDS, dst, identity, pinHostFP, func(fp string) {
			actualHostFP = fp
		}, defaultQUICConfig(), false)
		if dErr != nil {
			return nil, dErr
		}
		defer qConn.CloseWithError(0, "pair finished")

		if enrollWon.Load() || enrollTerminal.Load() || ctx.Err() != nil {
			return nil, nil
		}
		// Race only QUIC/mTLS reachability across IPv4/IPv6/LAN/multi-relay endpoints;
		// serialize single-use streamTypePairEnroll so two connected paths from the same
		// PairHost attempt cannot consume the one-time code and trigger "已被使用" on each other.
		select {
		case enrollSem <- struct{}{}:
		case <-ctx.Done():
			return nil, nil
		}
		defer func() {
			<-enrollSem
		}()
		if enrollWon.Load() || enrollTerminal.Load() || ctx.Err() != nil {
			return nil, nil
		}

		if actualHostFP == "" {
			if fp, fpErr := extractPeerCertFingerprint(qConn); fpErr == nil {
				actualHostFP = fp
			}
		}

		streamCtx, streamCancel := context.WithTimeout(ctx, 6*time.Second)
		defer streamCancel()
		st, sErr := qConn.OpenStreamSync(streamCtx)
		if sErr != nil {
			return nil, fmt.Errorf("打开配对加密流失败: %w", sErr)
		}
		defer st.Close()

		if _, wErr := st.Write([]byte{streamTypePairEnroll}); wErr != nil {
			return nil, wErr
		}

		tlsState := qConn.ConnectionState().TLS
		ekm, eErr := tlsState.ExportKeyingMaterial(tlsExporterLabelPair, nil, 32)
		if eErr != nil {
			return nil, fmt.Errorf("导出配对 TLS EKM 失败: %w", eErr)
		}
		clientNonce := NewNonceHex()
		normInitiatorHost := NormalizePeerHostDescriptor(req.InitiatorHost)

		var resp PairEnrollResponse
		if authKind == "pin" {
			pakeState, msgA, pErr := StartSPAKE2Client(pairSecret, ekm, identity.Fingerprint, actualHostFP, clientNonce)
			if pErr != nil {
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: pErr}
			}
			reqFrame := PairEnrollRequest{
				AuthKind:         "pin",
				Protocol:         pairProtocolSPAKE2,
				DeviceName:       SanitizeDeviceName(req.DeviceName),
				DeviceType:       NormalizeDeviceType(req.DeviceType),
				ClientFP:         identity.Fingerprint,
				ClientNonce:      clientNonce,
				PakeMsgAHex:      hex.EncodeToString(msgA),
				InitiatorHost:    normInitiatorHost,
				AllowPeerControl: req.AllowPeerControlMe,
			}
			if wErr := writePairFrame(st, reqFrame); wErr != nil {
				return nil, wErr
			}
			_ = st.SetReadDeadline(pairStreamReadDeadline(ctx, 6*time.Second))
			var chal PairEnrollChallenge
			if rErr := readPairFrame(st, &chal); rErr != nil {
				return nil, fmt.Errorf("读取被控端配对响应失败: %w", rErr)
			}
			if !chal.OK {
				msg := strings.TrimSpace(chal.Error)
				if msg == "" {
					msg = "被控端拒绝配对请求"
				}
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New(msg)}
			}
			msgB, dErr1 := hex.DecodeString(strings.TrimSpace(chal.PakeMsgBHex))
			hostConf, dErr2 := hex.DecodeString(strings.TrimSpace(chal.HostConfirmHex))
			if dErr1 != nil || dErr2 != nil {
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New("被控端配对响应格式无效")}
			}
			clientConf, fErr := pakeState.Finish(msgB, hostConf)
			if fErr != nil {
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: fErr}
			}
			if wErr := writePairFrame(st, PairEnrollFinish{
				ClientConfirmHex: hex.EncodeToString(clientConf),
			}); wErr != nil {
				return nil, wErr
			}
			_ = st.SetReadDeadline(pairStreamReadDeadline(ctx, 10*time.Second))
			if rErr := readPairFrame(st, &resp); rErr != nil {
				return nil, fmt.Errorf("读取被控端配对响应失败: %w", rErr)
			}
			if !resp.OK {
				msg := strings.TrimSpace(resp.Error)
				if msg == "" {
					msg = "被控端拒绝配对请求"
				}
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New(msg)}
			}
		} else {
			proof := ComputePairEnrollProof(pairSecret, "client", ekm, identity.Fingerprint, actualHostFP, clientNonce)
			reqFrame := PairEnrollRequest{
				AuthKind:         authKind,
				DeviceName:       SanitizeDeviceName(req.DeviceName),
				DeviceType:       NormalizeDeviceType(req.DeviceType),
				ClientFP:         identity.Fingerprint,
				ClientNonce:      clientNonce,
				ProofHex:         hex.EncodeToString(proof),
				InitiatorHost:    normInitiatorHost,
				AllowPeerControl: req.AllowPeerControlMe,
			}
			if wErr := writePairFrame(st, reqFrame); wErr != nil {
				return nil, wErr
			}
			_ = st.SetReadDeadline(pairStreamReadDeadline(ctx, 10*time.Second))
			if rErr := readPairFrame(st, &resp); rErr != nil {
				return nil, fmt.Errorf("读取被控端配对响应失败: %w", rErr)
			}
			if !resp.OK {
				msg := strings.TrimSpace(resp.Error)
				if msg == "" {
					msg = "被控端拒绝配对请求"
				}
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New(msg)}
			}
			gotSrvProof, hErr := hex.DecodeString(resp.ServerProofHex)
			wantSrvProof := ComputePairEnrollProof(pairSecret, "server", ekm, identity.Fingerprint, actualHostFP, clientNonce)
			if hErr != nil || !hmac.Equal(gotSrvProof, wantSrvProof) {
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New("被控端配对响应签名校验失败（疑似中间人）")}
			}
		}

		enrollWon.Store(true)
		peerStr := "<nil>"
		if dst != nil {
			peerStr = dst.String()
		}
		via := classifyPairRouteKind(dst, srvAddrSet, overlaySnap)
		hostFP := NormalizeFingerprint(actualHostFP)
		log.Printf("[pair] ✅ 配对成功 (auth=%s via=%s peer=%s host=%q fp=%s)",
			authKind, via, peerStr, resp.HostName, ShortFingerprint(hostFP))

		mergedRelays := NormalizeRelayServerEntries(resp.RelayServers, 34880)
		var allSpecs []string
		if len(mergedRelays) > 0 {
			allSpecs = splitServerSpecs(RelayServerAddrsString(mergedRelays, 34880))
		} else if strings.TrimSpace(resp.ServerAddr) != "" || len(resp.ServerAddrs) > 0 {
			mergedServer := mergeServerAddrStrings(resp.ServerAddr, resp.ServerAddrs, 34880)
			allSpecs = splitServerSpecs(mergedServer)
			mergedRelays = ResolveEffectiveRelayEntries(nil, mergedServer, resp.ServerToken, resp.Token, 34880)
		} else {
			mergedRelays = NormalizeRelayServerEntries(relayEntries, 34880)
			if len(mergedRelays) == 0 && serverAddrStr != "" {
				mergedRelays = ResolveEffectiveRelayEntries(nil, serverAddrStr, resp.ServerToken, resp.Token, 34880)
			}
			allSpecs = splitServerSpecs(RelayServerAddrsString(mergedRelays, 34880))
		}

		primarySpec := ""
		if len(allSpecs) > 0 {
			primarySpec = allSpecs[0]
		}
		srvHost, srvPort := splitHostPortOrIP(primarySpec, 34880)
		if srvHost == "" && dst != nil {
			srvHost = normalizeIPString(dst.IP)
		}
		legacyPairSrvTok := resp.ServerToken
		if common, ok := uniformRelayServerToken(mergedRelays); ok {
			legacyPairSrvTok = common
		}

		var ovResult []string
		stateMu.Lock()
		ovResult = append(ovResult, discoveredOvIPs...)
		stateMu.Unlock()
		if dst != nil && dst.IP != nil && (overlaySnap.IsOverlayIP(dst.IP) || isCGNATRFC6598(dst.IP) || isTailscaleULA(dst.IP)) {
			RecordOverlayActivePeer(dst.IP)
			ovResult = append(ovResult, normalizeIPString(dst.IP))
		}
		ovResult = append(ovResult, NormalizeOverlayHintIPs(req.PeerHintIPs, maxOverlayHintIPs)...)

		return &PairHostResult{
			HostName:              resp.HostName,
			HostFingerprint:       NormalizeFingerprint(actualHostFP),
			HostClientFingerprint: NormalizeFingerprint(resp.HostClientFingerprint),
			AllowPeerControlMe:    req.AllowPeerControlMe,
			LocalFP:               identity.Fingerprint,
			ServerHost:      srvHost,
			ServerPort:      srvPort,
			ServerAddrs:     allSpecs,
			RelayServers:    mergedRelays,
			Room:            resp.Room,
			Token:           resp.Token,
			ServerToken:     legacyPairSrvTok,
			TargetPort:      resp.TargetPort,
			StreamPort:      resp.StreamPort,
			WallpaperBase64: resp.WallpaperBase64,
			WallpaperHash:   resp.WallpaperHash,
			HostOS:          NormalizeHostOS(resp.HostOS),
			Headless:        resp.Headless,
			ScreenWidth:     resp.ScreenWidth,
			ScreenHeight:    resp.ScreenHeight,
			VideoEncoders:   resp.VideoEncoders,
			PairedAtMs:      resp.PairedAtMs,
			OverlayIPs:      NormalizeOverlayHintIPs(ovResult, maxOverlayHintIPs),
		}, nil
	}

	resultCh := make(chan *PairHostResult, 1)
	errCh := make(chan error, 8)

	tryDial := func(dst *net.UDPAddr, waitDur time.Duration, forceRetryOnConfirmed bool) {
		if dst == nil {
			return
		}
		if tr, _, _ := selectTransportForTargetWithOverlay(ds, lanDS, overlayPool, dst, "", wifiHint).forAddr(dst); tr == nil {
			return
		}
		key := dst.String()
		stateMu.Lock()
		if inFlightDialKeys[key] || (!forceRetryOnConfirmed && dialedOnceKeys[key]) {
			stateMu.Unlock()
			return
		}
		inFlightDialKeys[key] = true
		dialedOnceKeys[key] = true
		fp := discoveredFP
		stateMu.Unlock()

		go func() {
			defer func() {
				stateMu.Lock()
				delete(inFlightDialKeys, key)
				stateMu.Unlock()
			}()
			dCtx, dCancel := context.WithTimeout(ctx, waitDur)
			defer dCancel()
			res, dErr := enrollOverQUICWithDS(dCtx, nil, dst, fp)
			stateMu.Lock()
			delete(inFlightDialKeys, key)
			stateMu.Unlock()
			if dErr == nil && res != nil {
				select {
				case resultCh <- res:
				default:
				}
				return
			}
			if dErr != nil {
				select {
				case errCh <- pairDialAttemptError{addr: key, err: dErr}:
				default:
				}
			}
		}()
	}

	startAggressivePunch := func() {
		stateMu.Lock()
		if aggStarted {
			stateMu.Unlock()
			return
		}
		aggStarted = true
		directAckNow := gotDirectAck
		stateMu.Unlock()

		// If direct pong already succeeded near Phase 1 end, allow in-flight QUIC/SPAKE2 a short grace window first.
		if directAckNow {
			grace := time.NewTimer(650 * time.Millisecond)
			select {
			case <-ctx.Done():
				grace.Stop()
				return
			case <-grace.C:
			}
			if enrollWon.Load() || enrollTerminal.Load() || ctx.Err() != nil {
				return
			}
		}

		// Probe additional server NAT endpoints if fewer than 2 same-socket observations have arrived.
		stateMu.Lock()
		needMoreObs := len(natObsByTarget) < 2 && len(srv4) >= 1
		var probeList []*net.UDPAddr
		if needMoreObs {
			probeList = append(probeList, srv4...)
			probeList = append(probeList, natProbeTargets...)
		}
		stateMu.Unlock()
		if len(probeList) > 0 {
			sendNatProbeList(probeList, "", false)
			waitNat := time.NewTimer(260 * time.Millisecond)
		waitPairNatLoop:
			for {
				stateMu.Lock()
				enough := len(natObsByTarget) >= 2
				stateMu.Unlock()
				if enough {
					break waitPairNatLoop
				}
				select {
				case <-natObsCh:
				case <-waitNat.C:
					break waitPairNatLoop
				case <-ctx.Done():
					waitNat.Stop()
					return
				}
			}
			waitNat.Stop()
		}

		stateMu.Lock()
		allAddrs := make([]*net.UDPAddr, 0, len(punchTargets))
		for _, pt := range punchTargets {
			if pt != nil && pt.addr != nil {
				allAddrs = append(allAddrs, copyUDPAddr(pt.addr))
			}
		}
		directV4Targets := collectDirectV4TargetsFromAddrs(allAddrs)
		curRoom := room
		curHostFP := discoveredFP
		if curHostFP == "" {
			curHostFP = expectedHostFP
		}
		sameSockObs := make([]*net.UDPAddr, 0, len(natObsByTarget))
		for _, ua := range natObsByTarget {
			if ua != nil {
				sameSockObs = append(sameSockObs, ua)
			}
		}
		var srvTargetForExtra *net.UDPAddr
		if len(natProbeTargets) > 0 {
			srvTargetForExtra = natProbeTargets[0]
		} else if len(srv4) > 0 {
			srvTargetForExtra = srv4[0]
		}
		srvExtraSec := ""
		if srvTargetForExtra != nil {
			ek := normUDPAddrKey(srvTargetForExtra)
			if srvUnknownToken[ek] {
				srvTargetForExtra = nil
			} else {
				srvExtraSec, _ = secretForServer(srvTargetForExtra)
				if srvExtraSec == "" {
					srvExtraSec = natProbeSecrets[ek]
				}
			}
		}
		var srvProbe *net.UDPAddr
		if len(srv4) > 0 {
			srvProbe = srv4[0]
		}
		srvProbeSec := ""
		if srvProbe != nil {
			pk := normUDPAddrKey(srvProbe)
			if srvUnknownToken[pk] {
				srvProbe = nil
			} else {
				srvProbeSec, _ = secretForServer(srvProbe)
			}
		}
		obsV4Fallback := strings.TrimSpace(observedV4)
		noUsableRelay := len(srvAddrs) == 0 || allRespondingRelaysDisabled(relayDisabledSrvs, relayEnabledSrvs)
		allowRelayDial := !noUsableRelay
		stateMu.Unlock()

		if len(directV4Targets) == 0 || curRoom == "" || udpPairSecret == "" {
			return
		}

		clientNAT := detectNATWithFallback(
			ctx,
			req.BindIP,
			sameSockObs,
			srvTargetForExtra,
			curRoom,
			identity.Fingerprint,
			srvExtraSec,
			defaultSTUNProbeAddrs,
		)

		var coordSeq int
		var coordMu sync.Mutex
		sendCoordWithLocalAddrs := func(plan AggressivePunchPlan, localAddrs []string, sendViaRelayPing bool) {
			if ctx.Err() != nil || enrollWon.Load() || enrollTerminal.Load() {
				return
			}
			stateMu.Lock()
			cRoom := room
			if cRoom == "" {
				cRoom = curRoom
			}
			cHostFP := discoveredFP
			if cHostFP == "" {
				cHostFP = curHostFP
			}
			disabledSnap := copyBoolMap(relayDisabledSrvs)
			enabledSnap := copyBoolMap(relayEnabledSrvs)
			stateMu.Unlock()

			pid := plan.PunchID
			if pid == "" {
				pid = aggressivePID
			}
			coordLocalAddrs := collectDistinctPublicEndpointStrings(append(append([]string(nil), localAddrs...), clientNAT.ObservedAddrs...), 8)
			sendCoordTargets := func(targets []*net.UDPAddr) {
				for _, sa := range targets {
					if sa == nil {
						continue
					}
					planCopy := plan
					coord := ControlPacket{
						Type:            MsgPunchCoord,
						Room:            cRoom,
						Role:            "client",
						Mode:            ModeP2P,
						CertFP:          identity.Fingerprint,
						PeerFP:          cHostFP,
						PairKey:         lookupKey,
						AggressivePunch: true,
						PunchID:         pid,
						PunchPlan:       &planCopy,
						LocalAddrs:      coordLocalAddrs,
					}
					SignPunchCoordPacket(&coord, udpPairSecret)
					if sec, _ := secretForServer(sa); sec != "" {
						SignControlPacket(&coord, "ldq-server", sec)
					} else {
						coord.Timestamp = time.Now().UnixMilli()
						coord.Nonce = NewNonceHex()
					}
					_ = ds.writeControl(coord, sa)
				}
			}

			var t4, t6 []*net.UDPAddr
			if ds.hasV4() {
				t4 = srv4
			}
			if ds.hasV6() {
				t6 = srv6
			}
			sendCoordTargets(t4)
			sendCoordTargets(t6)
			if (len(t4) > 0 || len(t6) > 0) &&
				(plan.Action == "host_pool" || plan.Action == "reverse_easy" || plan.Action == "easy_sym" || plan.Action == "hard_sym") {
				time.AfterFunc(45*time.Millisecond, func() {
					if ctx.Err() != nil || enrollWon.Load() || enrollTerminal.Load() {
						return
					}
					sendCoordTargets(t4)
					sendCoordTargets(t6)
				})
			}

			if sendViaRelayPing && !allRespondingRelaysDisabled(disabledSnap, enabledSnap) {
				targets := srv4
				if !ds.hasV4() {
					targets = srv6
				}
				for _, sa := range targets {
					if sa == nil || isAddrInBoolMap(sa.String(), disabledSnap) {
						continue
					}
					coordMu.Lock()
					coordSeq++
					pSeq := coordSeq
					coordMu.Unlock()
					planCopy := plan
					ping := ControlPacket{
						Type:            MsgPunchPing,
						Room:            cRoom,
						Role:            "client",
						Mode:            ModeRelay,
						ProbeRoute:      RouteRelayV4,
						CertFP:          identity.Fingerprint,
						PeerFP:          cHostFP,
						PairKey:         lookupKey,
						Seq:             pSeq,
						SentNs:          time.Now().UnixNano(),
						AggressivePunch: true,
						PunchID:         pid,
						PunchPlan:       &planCopy,
					}
					SignPunchCoordPacket(&ping, udpPairSecret)
					SignControlPacket(&ping, "ldq-pair-punch", udpPairSecret)
					_ = ds.writeControl(ping, sa)
				}
			}
		}

		poolWon, _ := orchestrateAggressivePunchV4(ctx, aggressiveOrchestratorConfig{
			BindIP:          req.BindIP,
			Room:            curRoom,
			ClientFP:        identity.Fingerprint,
			ExpectedHostFP:  curHostFP,
			PunchPurpose:    "ldq-pair-punch",
			PunchSecret:     udpPairSecret,
			PunchID:         aggressivePID,
			DirectV4Targets: directV4Targets,
			GetDirectV4Targets: func() []*net.UDPAddr {
				stateMu.Lock()
				all := make([]*net.UDPAddr, 0, len(punchTargets))
				for _, pt := range punchTargets {
					if pt != nil && pt.addr != nil {
						all = append(all, copyUDPAddr(pt.addr))
					}
				}
				stateMu.Unlock()
				return collectDirectV4TargetsFromAddrs(all)
			},
			NoUsableRelay:      noUsableRelay,
			AllowRelayDial:     allowRelayDial,
			ClientNAT:          clientNAT,
			SrvProbe:           srvProbe,
			SrvProbeSecret:     srvProbeSec,
			ObservedV4Fallback: obsV4Fallback,
			STUNSpecs:          defaultSTUNProbeAddrs,
			HasServerV4:        len(srv4) > 0 && ds.hasV4(),
			GetHostNAT: func() NATDetectionResult {
				stateMu.Lock()
				defer stateMu.Unlock()
				return hostNAT
			},
			WaitHostNAT: func(waitCtx context.Context, maxWait time.Duration) NATDetectionResult {
				waitT := time.NewTimer(maxWait)
				defer waitT.Stop()
				select {
				case <-hostNatCh:
				case <-waitT.C:
				case <-waitCtx.Done():
				}
				stateMu.Lock()
				defer stateMu.Unlock()
				return hostNAT
			},
			SendPunchCoordWithLocalAddrs: sendCoordWithLocalAddrs,
			ShouldAbort: func() bool {
				return enrollWon.Load() || enrollTerminal.Load()
			},
			LogPrefix: "[pair]",
		})

		if poolWon == nil || poolWon.conn == nil || poolWon.remote == nil {
			if noUsableRelay && ctx.Err() == nil && !enrollWon.Load() {
				log.Printf("[pair] ⚠️ 强力 P2P 打洞未命中且节点不支持中继 (pid=%s)", aggressivePID)
			}
			return
		}
		if ctx.Err() != nil || enrollWon.Load() || enrollTerminal.Load() {
			_ = poolWon.conn.Close()
			return
		}

		log.Printf("[pair] 🚀 强力 P2P 打洞命中，建立配对 QUIC 通道 (%s)", poolWon.remote.String())
		singleDS := newDualStackTransportFromV4Conn(poolWon.conn)
		if singleDS == nil {
			_ = poolWon.conn.Close()
			return
		}
		defer singleDS.close()
		singleDS.startControlLoops(ctx, func(raw []byte, udpRemote *net.UDPAddr, _ string) {
			if udpRemote == nil || !isControlPacket(raw) {
				return
			}
			pkt, decErr := decodeControlPacket(raw)
			if decErr != nil || pkt.Type != MsgPunchPing || !VerifyControlHMAC(&pkt, "ldq-pair-punch", udpPairSecret) {
				return
			}
			sendPairPunchPong(singleDS, udpRemote, pkt.Room, pkt.Seq, pkt.SentNs)
		})

		stateMu.Lock()
		fp := discoveredFP
		if fp == "" {
			fp = curHostFP
		}
		stateMu.Unlock()

		dCtx, dCancel := context.WithTimeout(ctx, 5*time.Second)
		res, dErr := enrollOverQUICWithDS(dCtx, singleDS, poolWon.remote, fp)
		dCancel()
		if dErr == nil && res != nil {
			select {
			case resultCh <- res:
			default:
			}
			return
		}
		if dErr != nil {
			select {
			case errCh <- dErr:
			default:
			}
		}
	}

	relayStarted := false
	relayRetried := false
	var activeRelayTarget *net.UDPAddr
	var activeRelayRoom string
	relayTimer := time.NewTimer(2000 * time.Millisecond)
	defer relayTimer.Stop()

	sendRelaySignaling := func(relayTarget *net.UDPAddr, curRoom string) {
		if relayTarget == nil || ctx.Err() != nil {
			return
		}
		if authKind == "qr" {
			join := ControlPacket{
				Type:   MsgJoin,
				Room:   curRoom,
				Role:   "client",
				Mode:   ModeRelay,
				CertFP: identity.Fingerprint,
				PeerFP: expectedHostFP,
			}
			sec, _ := secretForServer(relayTarget)
			signServerControlPacket(&join, sec)
			_ = ds.writeControl(join, relayTarget)
			return
		}
		q := ControlPacket{
			Type:      MsgPairQuery,
			Role:      "client",
			Mode:      ModeRelay,
			CertFP:    identity.Fingerprint,
			PairKey:   lookupKey,
			Timestamp: time.Now().UnixMilli(),
			Nonce:     NewNonceHex(),
		}
		_ = ds.writeControl(q, relayTarget)
	}

	relayDialBudget := func() time.Duration {
		budget := 10 * time.Second
		if dl, ok := ctx.Deadline(); ok {
			rem := time.Until(dl) - 200*time.Millisecond
			if rem < budget {
				budget = rem
			}
		}
		if budget < 2*time.Second {
			return 2 * time.Second
		}
		return budget
	}

	drainWin := func() *PairHostResult {
		select {
		case res := <-resultCh:
			return res
		default:
			return nil
		}
	}

	var lastNonTimeoutErr error
	for {
		if win := drainWin(); win != nil {
			return win, nil
		}
		select {
		case res := <-resultCh:
			return res, nil

		case dErr := <-errCh:
			if win := drainWin(); win != nil {
				return win, nil
			}
			if dErr != nil {
				var termErr pairTerminalError
				if errors.As(dErr, &termErr) {
					return nil, termErr.Unwrap()
				}
				msg := dErr.Error()
				if strings.Contains(msg, "已被使用") {
					time.Sleep(150 * time.Millisecond)
					if win := drainWin(); win != nil {
						return win, nil
					}
					return nil, dErr
				}
				if strings.Contains(msg, "配对码") || strings.Contains(msg, "二维码") ||
					strings.Contains(msg, "作废") || strings.Contains(msg, "尚未开启") ||
					strings.Contains(msg, "中间人") {
					return nil, dErr
				}
				if !isTransientPairDialErr(dErr) {
					lastNonTimeoutErr = dErr
				}
				var attemptErr pairDialAttemptError
				isRelayErr := errors.As(dErr, &attemptErr) && activeRelayTarget != nil && attemptErr.addr == activeRelayTarget.String()
				if relayStarted && isRelayErr && !relayRetried && !enrollWon.Load() && !enrollTerminal.Load() {
					if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > 2500*time.Millisecond {
						relayRetried = true
						rt := activeRelayTarget
						rRoom := activeRelayRoom
						sendRelaySignaling(rt, rRoom)
						time.AfterFunc(250*time.Millisecond, func() {
							if ctx.Err() == nil && !enrollWon.Load() && !enrollTerminal.Load() {
								tryDial(rt, relayDialBudget(), true)
							}
						})
					}
				}
			}

		case off := <-offerCh:
			for _, a := range off.addrs {
				if !off.fromServer || isPrivateIPv4(a.IP) || isGlobalUnicastIPv6(a.IP) {
					tryDial(a, 3*time.Second, false)
				}
			}

		case punched := <-punchReadyCh:
			tryDial(punched, 3*time.Second, true)

		case <-unconfirmedDialCh:
			stateMu.Lock()
			var backupTargets []*net.UDPAddr
			for _, pt := range punchTargets {
				if pt != nil && pt.addr != nil {
					backupTargets = append(backupTargets, copyUDPAddr(pt.addr))
				}
			}
			stateMu.Unlock()
			for _, a := range backupTargets {
				tryDial(a, 3*time.Second, false)
			}

		case <-aggStartCh:
			go startAggressivePunch()

		case <-relayTimer.C:
			if !relayStarted && len(srvAddrs) > 0 {
				stateMu.Lock()
				srvUp := serverReady
				curRoom := room
				relayTarget := selectEnabledRelayAddr(srvAddrs, activeSrvAddr, relayDisabledSrvs, relayEnabledSrvs)
				allDisabled := allRespondingRelaysDisabled(relayDisabledSrvs, relayEnabledSrvs)
				stateMu.Unlock()
				if allDisabled {
					relayStarted = true
					log.Printf("[pair] ⚠️ 所有已响应节点均为仅 P2P（禁中继）模式，跳过配对中继回退")
				} else if srvUp && relayTarget != nil {
					relayStarted = true
					activeRelayTarget = relayTarget
					activeRelayRoom = curRoom
					sendRelaySignaling(relayTarget, curRoom)
					time.AfterFunc(120*time.Millisecond, func() {
						if ctx.Err() == nil && !enrollWon.Load() && !enrollTerminal.Load() {
							// Re-emit relay signaling once alongside dial start in case the initial UDP packet was dropped.
							sendRelaySignaling(relayTarget, curRoom)
							tryDial(relayTarget, relayDialBudget(), false)
						}
					})
				} else if !srvUp {
					relayTimer.Reset(1200 * time.Millisecond)
				}
			}

		case <-ctx.Done():
			stateMu.Lock()
			srvUp := serverReady
			natUp := natProbeResponded
			peerFromSrv := gotServerPeerInfo
			lanOffer := gotLanOffer
			directAck := gotDirectAck
			relayDisabledAll := allRespondingRelaysDisabled(relayDisabledSrvs, relayEnabledSrvs)
			stateMu.Unlock()
			retErr := classifyPairTimeoutError(
				authKind,
				parentCtx.Err(),
				len(srvAddrs),
				srvUp,
				natUp,
				peerFromSrv,
				lanOffer,
				directAck,
				relayDisabledAll,
				lastNonTimeoutErr,
			)
			if !errors.Is(parentCtx.Err(), context.Canceled) {
				log.Printf("[pair] ⚠️ 配对超时结束 (auth=%s srv=%v nat=%v peer=%v lan=%v directAck=%v lastErr=%v -> %v)",
					authKind, srvUp, natUp, peerFromSrv, lanOffer, directAck, lastNonTimeoutErr, retErr)
			}
			return nil, retErr
		}
	}
}

func mergePairRelayEntries(base, extra []RelayServerEntry, extraAddrsStr, fallbackToken string) []RelayServerEntry {
	out := NormalizeRelayServerEntries(base, 34880)
	idxByAddr := make(map[string]int, len(out))
	for i, e := range out {
		idxByAddr[e.Addr] = i
	}
	for _, e := range NormalizeRelayServerEntries(extra, 34880) {
		if idx, exists := idxByAddr[e.Addr]; exists {
			if out[idx].Token == "" && e.Token != "" {
				out[idx].Token = e.Token
			}
			continue
		}
		idxByAddr[e.Addr] = len(out)
		out = append(out, e)
	}
	if strings.TrimSpace(extraAddrsStr) != "" {
		out = MergeDiscoveredRelayEntries(out, splitServerSpecs(extraAddrsStr), strings.TrimSpace(fallbackToken), 34880)
	}
	return out
}

func selectEnabledRelayAddr(
	srvAddrs []*net.UDPAddr,
	preferred *net.UDPAddr,
	disabledMap, enabledMap map[string]bool,
) *net.UDPAddr {
	if allRespondingRelaysDisabled(disabledMap, enabledMap) {
		return nil
	}
	if preferred != nil && isAddrInBoolMap(preferred.String(), enabledMap) {
		return preferred
	}
	for _, sa := range srvAddrs {
		if sa != nil && isAddrInBoolMap(sa.String(), enabledMap) {
			return sa
		}
	}
	if preferred != nil && !isAddrInBoolMap(preferred.String(), disabledMap) {
		return preferred
	}
	for _, sa := range srvAddrs {
		if sa != nil && !isAddrInBoolMap(sa.String(), disabledMap) {
			return sa
		}
	}
	return nil
}

type pairDialAttemptError struct {
	addr string
	err  error
}

func (e pairDialAttemptError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e pairDialAttemptError) Unwrap() error {
	return e.err
}

func pairStreamReadDeadline(ctx context.Context, preferred time.Duration) time.Time {
	dl := time.Now().Add(preferred)
	if ctx != nil {
		if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
			return ctxDL
		}
	}
	return dl
}

func isTransientPairDialErr(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "deadline exceeded") ||
		strings.Contains(low, "context canceled") ||
		strings.Contains(low, "i/o timeout") ||
		strings.Contains(low, "no recent network activity") ||
		strings.Contains(low, "timed out") ||
		strings.Contains(low, "timeout") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "closed network connection")
}

func classifyPairTimeoutError(
	authKind string,
	parentErr error,
	srvCount int,
	serverReady, natProbeResponded, gotServerPeerInfo, gotLanOffer, gotDirectAck, relayDisabledAll bool,
	lastNonTimeoutErr error,
) error {
	if errors.Is(parentErr, context.Canceled) {
		return errors.New("配对已取消")
	}
	if lastNonTimeoutErr != nil && !isTransientPairDialErr(lastNonTimeoutErr) {
		return lastNonTimeoutErr
	}
	if srvCount == 0 {
		if authKind == "pin" {
			return errors.New("未配置公网信令服务器，且局域网内未发现该配对码对应的设备。请确认双方设备处于同一 Wi-Fi，或在设置中配置信令服务器")
		}
		return errors.New("未配置可用信令服务器，且局域网直连超时。请确认双方设备处于同一 Wi-Fi，或重新生成包含服务器信息的二维码")
	}
	if !serverReady && !natProbeResponded && !gotDirectAck {
		return errors.New("无法连接配对信令服务器（或服务器口令不匹配），且局域网内未收到目标设备响应。请检查网络状态、服务器地址及口令后重试")
	}
	if (serverReady || natProbeResponded) && !gotServerPeerInfo && !gotDirectAck {
		if authKind == "pin" {
			return errors.New("已连接信令服务器，但未找到匹配该配对码的设备。请确认被控端已打开配对页面（配对码未过期）且输入无误")
		}
		return errors.New("已连接信令服务器，但被控端暂未在线或二维码已过期，请在被控端确认服务运行并重新扫码")
	}
	if relayDisabledAll {
		return errors.New("已发现配对设备并尝试常规及强力 P2P 打洞，但当前节点均为仅 P2P（禁中继）模式且直连建立超时。请确认设备防火墙或网络允许 UDP 通信，或切换支持中继的节点 / 同一局域网后重试")
	}
	if !gotDirectAck && !gotServerPeerInfo && gotLanOffer {
		return errors.New("局域网配对连接超时，请确认双方处于同一 Wi-Fi 且网络允许 UDP 通信")
	}
	if authKind == "pin" {
		return errors.New("已发现配对设备，但 P2P 打洞与服务器中继握手均超时。请检查防火墙是否拦截 UDP 流量，或稍后重试")
	}
	return errors.New("已发现配对设备，但 P2P 打洞与中继建立配对加密通道均超时。请确认被控端配对页面保持开启并允许 UDP 通信后重试")
}

func collectBroadcastTargets(port int, bindIP string) []*net.UDPAddr {
	seen := make(map[string]struct{})
	var out []*net.UDPAddr
	add := func(ip net.IP) {
		v4 := ip.To4()
		if v4 == nil {
			return
		}
		s := (&net.UDPAddr{IP: v4, Port: port}).String()
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, &net.UDPAddr{IP: v4, Port: port})
	}

	if strings.TrimSpace(bindIP) == "127.0.0.1" {
		add(net.ParseIP("127.0.0.1"))
		return out
	}

	subnetAdded := false
	for _, rawBcast := range getAndroidWifiHint().BroadcastIPv4s {
		if ip := net.ParseIP(rawBcast); ip != nil {
			prevLen := len(out)
			add(ip)
			if len(out) > prevLen {
				subnetAdded = true
			}
		}
	}

	add(net.IPv4bcast)
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 || isVirtualInterfaceName(iface.Name) {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				ipNet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				v4 := ipNet.IP.To4()
				mask := ipNet.Mask
				if v4 == nil || len(mask) != 4 || isVirtualClashOrCGNATRange(v4) {
					continue
				}
				bcast := net.IPv4(v4[0]|^mask[0], v4[1]|^mask[1], v4[2]|^mask[2], v4[3]|^mask[3])
				add(bcast)
				subnetAdded = true
			}
		}
	}

	// Fallback for Android 11+ SELinux where net.Interfaces() is restricted:
	// deduce active LAN /24 directed broadcast from zero-packet UDP route lookup.
	if !subnetAdded {
		for _, probeDst := range []string{"192.168.1.1:80", "192.168.0.1:80", "10.0.0.1:80", "172.16.0.1:80", "1.1.1.1:80"} {
			if c, err := net.Dial("udp4", probeDst); err == nil {
				if ua, ok := c.LocalAddr().(*net.UDPAddr); ok {
					if v4 := ua.IP.To4(); v4 != nil && isLocalLANOrPrivateIPv4(v4) && !v4.IsLoopback() && !isVirtualClashOrCGNATRange(v4) {
						add(net.IPv4(v4[0], v4[1], v4[2], 255))
					}
				}
				_ = c.Close()
			}
		}
	}
	return out
}

func classifyPairRouteKind(dst *net.UDPAddr, srvAddrSet map[string]bool, overlaySnap OverlaySnapshot) string {
	if dst == nil {
		return "unknown"
	}
	nk := normUDPAddrKey(dst)
	if srvAddrSet[dst.String()] || (nk != "" && srvAddrSet[nk]) {
		return "relay"
	}
	if dst.IP != nil {
		if overlaySnap.IsOverlayIP(dst.IP) || isCGNATRFC6598(dst.IP) || isTailscaleULA(dst.IP) {
			return "vLAN"
		}
		if dst.IP.IsPrivate() || dst.IP.IsLoopback() || dst.IP.IsLinkLocalUnicast() || isSameLANIPWithPrefixes(dst.IP, collectLocalIPv6Prefixes()) {
			return "lan"
		}
	}
	return "p2p"
}

func isPrivateIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4.IsPrivate() || v4.IsLoopback()
}

func splitHostPortWithDefault(addr string, defPort int) (string, int) {
	return splitHostPortOrIP(addr, defPort)
}
