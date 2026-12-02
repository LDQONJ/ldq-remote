package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	aggressiveEasySymPoolSize        = 32
	aggressiveHardSymPoolSize        = 64
	aggressiveP2POnlyHardSymPoolSize = 128
	aggressiveHostPoolMaxSize        = 128
	aggressiveEasySymMaxSpan         = 128
	aggressiveHardSymMaxSpan         = 800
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
		span := plan.PortSpan
		if span <= 0 {
			span = 480
		}
		if span > aggressiveHardSymMaxSpan {
			span = aggressiveHardSymMaxSpan
		}
		table := getShuffledPunchPorts()
		if testHardSymPortTable != nil {
			if custom := testHardSymPortTable(); len(custom) > 0 {
				table = custom
			}
		}
		if len(table) == 0 {
			return nil
		}
		start := int(plan.PortSeed) % len(table)
		out := make([]int, 0, span)
		for i := 0; i < span; i++ {
			out = append(out, int(table[(start+i)%len(table)]))
		}
		return out
	}
	return nil
}

type punchCoordStreamReq struct {
	Plan AggressivePunchPlan `json:"plan"`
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

func parkPrePunchedSocket(room, hostFP string, conn *net.UDPConn, remote *net.UDPAddr, routeKind, clientFP, token string, rttMs float64) {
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
			SignControlPacket(&ping, "ldq-punch", token)
			if raw, err := encodeControlPacket(ping); err == nil {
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
	conn   *net.UDPConn
	remote *net.UDPAddr
	rttMs  float64
}

func buildSignedPunchPing(room, role, mode, probeRoute, certFP, token, punchID string, seq int, sentNs int64) ControlPacket {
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
	SignControlPacket(&pkt, "ldq-punch", token)
	return pkt
}

func decodeVerifiedPunchControl(raw []byte, room, expectedNormFP, token string) (ControlPacket, bool) {
	if !isControlPacket(raw) {
		return ControlPacket{}, false
	}
	pkt, decErr := decodeControlPacket(raw)
	if decErr != nil || pkt.Room != room {
		return ControlPacket{}, false
	}
	if pkt.Type != MsgPunchPing && pkt.Type != MsgPunchPong {
		return ControlPacket{}, false
	}
	if expectedNormFP != "" && NormalizeFingerprint(pkt.CertFP) != expectedNormFP {
		return ControlPacket{}, false
	}
	if !VerifyControlHMAC(&pkt, "ldq-punch", token) {
		return ControlPacket{}, false
	}
	if (&ReplayGuard{}).ValidateFreshness(pkt.Timestamp, pkt.Nonce) != nil {
		return ControlPacket{}, false
	}
	return pkt, true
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
	if poolSize <= 0 || len(targets) == 0 {
		return nil, errors.New("no aggressive punch pool targets")
	}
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

	mappedIP := ""
	mappedPort := 0
	if la, ok := firstConn.LocalAddr().(*net.UDPAddr); ok && la != nil {
		mappedPort = la.Port
		if la.IP != nil && !la.IP.IsUnspecified() {
			mappedIP = la.IP.String()
		}
	}
	if serverProbeTarget != nil {
		if obs := querySingleSocketServerMapped(ctx, firstConn, room, clientFP, serverSecret, serverProbeTarget); obs != nil {
			if obs.IP != nil && !obs.IP.IsUnspecified() {
				mappedIP = obs.IP.String()
			}
			if obs.Port > 0 {
				mappedPort = obs.Port
			}
		}
	}
	if onFirstSocketMapped != nil {
		onFirstSocketMapped(mappedIP, mappedPort)
	}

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
				pkt, ok := decodeVerifiedPunchControl(buf[:n], room, expectedNormFP, token)
				if !ok {
					continue
				}
				select {
				case winCh <- winEvent{idx: idx, remote: copyUDPAddr(normRemote), sentNs: pkt.SentNs}:
				default:
				}
				return
			}
		}(i, c)
	}

	sendRound := func(seq int) {
		sentNs := time.Now().UnixNano()
		for _, conn := range conns {
			if poolCtx.Err() != nil {
				return
			}
			for _, dst := range targets {
				if dst == nil {
					continue
				}
				pkt := buildSignedPunchPing(room, "client", ModeP2P, RouteP2PV4, clientFP, token, punchID, seq, sentNs)
				if raw, eErr := encodeControlPacket(pkt); eErr == nil {
					_, _ = conn.WriteToUDP(raw, dst)
				}
			}
		}
	}

	var senderWg sync.WaitGroup
	senderWg.Add(1)
	go func() {
		defer senderWg.Done()
		seq := 1
		sendRound(seq)
		ticker := time.NewTicker(500 * time.Millisecond)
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
	rttMs := verifyTwoWayPunchedConn(ctx, winConn, won.remote, room, clientFP, expectedNormFP, token, punchID)
	if rttMs < 0 {
		_ = winConn.Close()
		return nil, errors.New("aggressive punched socket failed 2-way confirmation")
	}
	return &aggressivePoolResult{
		conn:   winConn,
		remote: won.remote,
		rttMs:  rttMs,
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
	if conn == nil || remote == nil {
		return -1
	}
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
		SignControlPacket(&ping, "ldq-punch", token)
		if raw, err := encodeControlPacket(ping); err == nil {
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
		if !isControlPacket(buf[:n]) {
			continue
		}
		pkt, decErr := decodeControlPacket(buf[:n])
		if decErr != nil || pkt.Room != room || pkt.Type != MsgPunchPong {
			continue
		}
		if expectedHostFP != "" && NormalizeFingerprint(pkt.CertFP) != expectedHostFP {
			continue
		}
		if !VerifyControlHMAC(&pkt, "ldq-punch", token) {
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
	conn   *net.UDPConn
	remote *net.UDPAddr
	seq    int
	sentNs int64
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
	if len(targetAddrs) == 0 {
		return nil, errors.New("no reverse aggressive scan ports")
	}

	sampleTarget := serverProbeTarget
	if sampleTarget == nil {
		sampleTarget = targetAddrs[0]
	}
	revConn, err := openProbeUDPSocket(bindIP, sampleTarget)
	if err != nil {
		return nil, err
	}

	mappedIP := ""
	mappedPort := 0
	if la, ok := revConn.LocalAddr().(*net.UDPAddr); ok && la != nil {
		if la.IP != nil && isPublicRoutableIPv4(la.IP) && la.Port > 0 {
			mappedIP = la.IP.String()
			mappedPort = la.Port
		}
	}
	mappedByProbe := false
	if serverProbeTarget != nil {
		if obs := querySingleSocketServerMapped(ctx, revConn, room, clientFP, serverSecret, serverProbeTarget); obs != nil {
			if obs.IP != nil && !obs.IP.IsUnspecified() {
				mappedIP = obs.IP.String()
			}
			if obs.Port > 0 {
				mappedPort = obs.Port
				mappedByProbe = true
			}
		}
	}
	if !mappedByProbe && len(stunSpecs) > 0 {
		stunCtx, stunCancel := context.WithTimeout(ctx, 750*time.Millisecond)
		for _, t := range resolveSTUNTargetSpecs(stunCtx, stunSpecs, 2) {
			if obs, sErr := probeSTUNBindingAddr(stunCtx, revConn, t, 350*time.Millisecond); sErr == nil && obs != nil {
				if obs.IP != nil && !obs.IP.IsUnspecified() {
					mappedIP = obs.IP.String()
				}
				if obs.Port > 0 {
					mappedPort = obs.Port
				}
				break
			}
		}
		stunCancel()
		_ = revConn.SetReadDeadline(time.Time{})
	}
	if onSocketMapped != nil {
		onSocketMapped(mappedIP, mappedPort)
	}

	type winEvent struct {
		remote *net.UDPAddr
		sentNs int64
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
			pkt, ok := decodeVerifiedPunchControl(buf[:n], room, expectedNormFP, token)
			if !ok {
				continue
			}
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
				SignControlPacket(&pong, "ldq-punch", token)
				if rawPong, eErr := encodeControlPacket(pong); eErr == nil {
					_, _ = revConn.WriteToUDP(rawPong, normRemote)
				}
				if requirePong {
					ping := buildSignedPunchPing(room, "client", ModeP2P, RouteP2PV4, clientFP, token, punchID, pkt.Seq+1, time.Now().UnixNano())
					if rawPing, eErr := encodeControlPacket(ping); eErr == nil {
						_, _ = revConn.WriteToUDP(rawPing, normRemote)
					}
					continue
				}
			}
			select {
			case winCh <- winEvent{remote: copyUDPAddr(normRemote), sentNs: pkt.SentNs}:
			default:
			}
			return
		}
	}()

	var senderWg sync.WaitGroup
	senderWg.Add(1)
	go func() {
		defer senderWg.Done()
		seq := 100
		sendPass := func() {
			sentNs := time.Now().UnixNano()
			for idx, dst := range targetAddrs {
				if scanCtx.Err() != nil {
					return
				}
				if idx%16 == 0 && scanCtx.Err() != nil {
					return
				}
				seq++
				pkt := buildSignedPunchPing(room, "client", ModeP2P, RouteP2PV4, clientFP, token, punchID, seq, sentNs)
				if raw, eErr := encodeControlPacket(pkt); eErr == nil {
					_, _ = revConn.WriteToUDP(raw, dst)
				}
				if len(targetAddrs) <= 128 {
					if (idx+1)%2 == 0 {
						time.Sleep(1 * time.Millisecond)
					}
				} else if (idx+1)%4 == 0 {
					time.Sleep(1 * time.Millisecond)
				}
			}
		}
		sendPass()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-scanCtx.Done():
				return
			case <-ticker.C:
				sendPass()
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

	rttMs := verifyTwoWayPunchedConn(ctx, revConn, won.remote, room, clientFP, expectedNormFP, token, punchID)
	if rttMs < 0 {
		_ = revConn.Close()
		return nil, errors.New("reverse aggressive punched socket failed 2-way confirmation")
	}
	return &aggressivePoolResult{
		conn:   revConn,
		remote: won.remote,
		rttMs:  rttMs,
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
	if target == nil || target.Port <= 0 {
		return nil, errors.New("no host punch pool target")
	}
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
		c, cErr := openSock(bindIP, target)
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
				pkt, ok := decodeVerifiedPunchControl(buf[:n], room, expectedNormFP, token)
				if !ok {
					continue
				}
				select {
				case winCh <- winEvent{idx: idx, remote: copyUDPAddr(normRemote), seq: pkt.Seq, sentNs: pkt.SentNs}:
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
			for _, conn := range conns {
				if poolCtx.Err() != nil {
					return
				}
				pkt := buildSignedPunchPing(room, "host", "", "", hostFP, token, punchID, seq, sentNs)
				if raw, eErr := encodeControlPacket(pkt); eErr == nil {
					_, _ = conn.WriteToUDP(raw, target)
				}
			}
		}
		sendRound()
		ticker := time.NewTicker(250 * time.Millisecond)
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
		conn:   winConn,
		remote: won.remote,
		seq:    won.seq,
		sentNs: won.sentNs,
	}, nil
}
