package tunnel

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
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
	IdentityDir      string `json:"identityDir"`
	DeviceName       string `json:"deviceName"`
	DeviceType       string `json:"deviceType,omitempty"`
	QRURI            string `json:"qrUri,omitempty"`
	PinCode          string `json:"pinCode,omitempty"`
	ServerAddr       string `json:"serverAddr,omitempty"`
	BindIP           string `json:"bindIP,omitempty"`
	LanDiscoveryPort int    `json:"lanDiscoveryPort,omitempty"`
	Timeout          time.Duration
}

type PairHostResult struct {
	HostName        string             `json:"hostName"`
	HostFingerprint string             `json:"hostFingerprint"`
	LocalFP         string             `json:"localFingerprint"`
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
}

func PairHost(parentCtx context.Context, req PairHostRequest) (*PairHostResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 12 * time.Second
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
		relayEntries = NormalizeRelayServerEntries(parsed.RelayServers, 34880)
		if serverAddrStr == "" {
			serverAddrStr = strings.TrimSpace(req.ServerAddr)
		} else if strings.TrimSpace(req.ServerAddr) != "" {
			serverAddrStr = mergeServerAddrStrings(serverAddrStr, []string{req.ServerAddr}, 34880)
		}
		if extra := splitServerSpecs(req.ServerAddr); len(extra) > 0 {
			relayEntries = MergeDiscoveredRelayEntries(relayEntries, extra, parsed.ServerToken, 34880)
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
		relayEntries = ResolveEffectiveRelayEntries(nil, serverAddrStr, "", "", 34880)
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
	srvAddrSet := make(map[string]bool, len(srvAddrs))
	for _, sa := range srvAddrs {
		if sa != nil {
			srvAddrSet[sa.String()] = true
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

	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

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
	replay := NewReplayGuard()

	var (
		stateMu             sync.Mutex
		discoveredFP        = NormalizeFingerprint(expectedHostFP)
		serverReady         bool
		activeSrvAddr       *net.UDPAddr
		inFlightDialKeys    = make(map[string]bool)
		dialedOnceKeys      = make(map[string]bool)
		punchTargets        []*pairPunchTarget
		punchTargetIdx      = make(map[string]int)
		gotDirectAck        bool
		fallbackScheduled   bool
	)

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
			if tr, _, _ := selectTransportForTarget(ds, lanDS, na, "", wifiHint).forAddr(na); tr == nil {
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
				_ = selectTransportForTarget(ds, lanDS, dst, "", wifiHint).writeControl(ping, dst)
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

	handlePairPacket := func(raw []byte, udpRemote *net.UDPAddr, _ string, rxDS *dualStackTransport) {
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
			stateMu.Lock()
			if discoveredFP == "" {
				discoveredFP = fp
			}
			stateMu.Unlock()
			addDirectTargets(addrs, false)
			pushOffer(peerOffer{hostFP: fp, addrs: addrs})

		case MsgRegistered, MsgPairPeerInfo, MsgPeerInfo:
			if !srvAddrSet[udpRemote.String()] {
				return
			}
			sec := ""
			if srvSecrets != nil {
				sec = srvSecrets[udpRemote.String()]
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

			stateMu.Lock()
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
			stateMu.Unlock()

			if len(targets) > 0 {
				addDirectTargets(targets, true)
				pushOffer(peerOffer{hostFP: fp, addrs: targets, fromServer: true})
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
				pong := ControlPacket{
					Type:   MsgPunchPong,
					Room:   pkt.Room,
					Role:   "client",
					CertFP: identity.Fingerprint,
					Seq:    pkt.Seq,
					SentNs: pkt.SentNs,
				}
				SignControlPacket(&pong, "ldq-pair-punch", udpPairSecret)
				_ = rxDS.writeControl(pong, udpRemote)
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

	lanSendDS := ds
	if lanDS.hasV4() {
		lanSendDS = lanDS
	}
	_, _, lanSendConn4 := lanSendDS.forFamily("v4")
	if authKind == "pin" && lanPort > 0 && lanSendConn4 != nil {
		go func() {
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
				select {
				case <-ctx.Done():
					return
				case <-time.After(320 * time.Millisecond):
				}
			}
		}()
	}

	if len(srvAddrs) > 0 {
		go func() {
			for i := 0; i < 4; i++ {
				if ctx.Err() != nil {
					return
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
							LocalAddrs: collectCombinedLocalDualStackAddrs(ds, lanDS),
						}
						signServerControlPacket(&join, srvSecrets[sa.String()])
						_ = ds.writeControl(join, sa)
					}
				} else {
					q := ControlPacket{
						Type:       MsgPairQuery,
						Role:       "client",
						Mode:       ModeP2P,
						CertFP:     identity.Fingerprint,
						LocalAddrs: collectCombinedLocalDualStackAddrs(ds, lanDS),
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

	enrollSem := make(chan struct{}, 1)
	var enrollWon atomic.Bool
	var enrollTerminal atomic.Bool

	enrollOverQUIC := func(dialCtx context.Context, dst *net.UDPAddr, pinHostFP string) (*PairHostResult, error) {
		var actualHostFP string
		tlsCfg := clientMutualTLSConfig(identity, pinHostFP, func(fp string) {
			actualHostFP = fp
		})
		dialDS := selectTransportForTarget(ds, lanDS, dst, "", wifiHint)
		qConn, _, dErr := dialDS.dial(dialCtx, dst, tlsCfg, defaultQUICConfig())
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

		streamCtx, streamCancel := context.WithTimeout(ctx, 5*time.Second)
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

		var resp PairEnrollResponse
		if authKind == "pin" {
			pakeState, msgA, pErr := StartSPAKE2Client(pairSecret, ekm, identity.Fingerprint, actualHostFP, clientNonce)
			if pErr != nil {
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: pErr}
			}
			reqFrame := PairEnrollRequest{
				AuthKind:    "pin",
				Protocol:    pairProtocolSPAKE2,
				DeviceName:  SanitizeDeviceName(req.DeviceName),
				DeviceType:  NormalizeDeviceType(req.DeviceType),
				ClientFP:    identity.Fingerprint,
				ClientNonce: clientNonce,
				PakeMsgAHex: hex.EncodeToString(msgA),
			}
			if wErr := writePairFrame(st, reqFrame); wErr != nil {
				return nil, wErr
			}
			_ = st.SetReadDeadline(time.Now().Add(4 * time.Second))
			var chal PairEnrollChallenge
			if rErr := readPairFrame(st, &chal); rErr != nil {
				return nil, fmt.Errorf("读取电脑端配对响应失败: %w", rErr)
			}
			if !chal.OK {
				msg := strings.TrimSpace(chal.Error)
				if msg == "" {
					msg = "电脑端拒绝配对请求"
				}
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New(msg)}
			}
			msgB, dErr1 := hex.DecodeString(strings.TrimSpace(chal.PakeMsgBHex))
			hostConf, dErr2 := hex.DecodeString(strings.TrimSpace(chal.HostConfirmHex))
			if dErr1 != nil || dErr2 != nil {
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New("电脑端配对响应格式无效")}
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
			_ = st.SetReadDeadline(time.Now().Add(4 * time.Second))
			if rErr := readPairFrame(st, &resp); rErr != nil {
				return nil, fmt.Errorf("读取电脑端配对响应失败: %w", rErr)
			}
			if !resp.OK {
				msg := strings.TrimSpace(resp.Error)
				if msg == "" {
					msg = "电脑端拒绝配对请求"
				}
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New(msg)}
			}
		} else {
			proof := ComputePairEnrollProof(pairSecret, "client", ekm, identity.Fingerprint, actualHostFP, clientNonce)
			reqFrame := PairEnrollRequest{
				AuthKind:    authKind,
				DeviceName:  SanitizeDeviceName(req.DeviceName),
				DeviceType:  NormalizeDeviceType(req.DeviceType),
				ClientFP:    identity.Fingerprint,
				ClientNonce: clientNonce,
				ProofHex:    hex.EncodeToString(proof),
			}
			if wErr := writePairFrame(st, reqFrame); wErr != nil {
				return nil, wErr
			}
			_ = st.SetReadDeadline(time.Now().Add(4 * time.Second))
			if rErr := readPairFrame(st, &resp); rErr != nil {
				return nil, fmt.Errorf("读取电脑端配对响应失败: %w", rErr)
			}
			if !resp.OK {
				msg := strings.TrimSpace(resp.Error)
				if msg == "" {
					msg = "电脑端拒绝配对请求"
				}
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New(msg)}
			}
			gotSrvProof, hErr := hex.DecodeString(resp.ServerProofHex)
			wantSrvProof := ComputePairEnrollProof(pairSecret, "server", ekm, identity.Fingerprint, actualHostFP, clientNonce)
			if hErr != nil || !hmac.Equal(gotSrvProof, wantSrvProof) {
				enrollTerminal.Store(true)
				return nil, pairTerminalError{err: errors.New("电脑端配对响应签名校验失败（疑似中间人）")}
			}
		}

		enrollWon.Store(true)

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

		return &PairHostResult{
			HostName:        resp.HostName,
			HostFingerprint: NormalizeFingerprint(actualHostFP),
			LocalFP:         identity.Fingerprint,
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
		}, nil
	}

	resultCh := make(chan *PairHostResult, 1)
	errCh := make(chan error, 8)

	tryDial := func(dst *net.UDPAddr, waitDur time.Duration, forceRetryOnConfirmed bool) {
		if dst == nil {
			return
		}
		if tr, _, _ := selectTransportForTarget(ds, lanDS, dst, "", wifiHint).forAddr(dst); tr == nil {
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
			res, dErr := enrollOverQUIC(dCtx, dst, fp)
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
		}()
	}

	relayStarted := false
	relayTimer := time.NewTimer(1800 * time.Millisecond)
	defer relayTimer.Stop()

	drainWin := func() *PairHostResult {
		select {
		case res := <-resultCh:
			return res
		default:
			return nil
		}
	}

	var lastFatalErr error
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
				lastFatalErr = dErr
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

		case <-relayTimer.C:
			if !relayStarted && len(srvAddrs) > 0 {
				stateMu.Lock()
				srvUp := serverReady
				curRoom := room
				relayTarget := activeSrvAddr
				stateMu.Unlock()
				if srvUp {
					if relayTarget == nil {
						relayTarget = srvAddrs[0]
					}
					relayStarted = true
					if authKind == "qr" {
						join := ControlPacket{
							Type:   MsgJoin,
							Room:   curRoom,
							Role:   "client",
							Mode:   ModeRelay,
							CertFP: identity.Fingerprint,
							PeerFP: expectedHostFP,
						}
						signServerControlPacket(&join, srvSecrets[relayTarget.String()])
						_ = ds.writeControl(join, relayTarget)
					} else {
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
					time.AfterFunc(100*time.Millisecond, func() {
						if ctx.Err() == nil {
							tryDial(relayTarget, 5*time.Second, false)
						}
					})
				} else if authKind == "pin" {
					relayTimer.Reset(1200 * time.Millisecond)
				}
			}

		case <-ctx.Done():
			if lastFatalErr != nil {
				return nil, lastFatalErr
			}
			if authKind == "pin" {
				return nil, errors.New("未找到匹配该配对码的电脑。请确认电脑已打开配对页面，且处于同一 Wi-Fi（或公网服务器已支持配对码路由），也可直接使用扫二维码配对")
			}
			return nil, errors.New("配对连接超时，请确认电脑端服务正在运行且二维码未过期")
		}
	}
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
