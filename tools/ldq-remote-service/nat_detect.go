package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	NATCone       = "cone"
	NATEasySymInc = "easy_inc"
	NATEasySymDec = "easy_dec"
	NATHardSym    = "hard_sym"
	NATUnknown    = "unknown"
)

var defaultSTUNProbeAddrs = []string{
	"stun.chat.bilibili.com:3478",
	"stun.miwifi.com:3478",
	"stun.cloudflare.com:3478",
	"global.stun.twilio.com:3478",
	"stun.l.google.com:19302",
	"stun.nextcloud.com:443",
	"stun.freeswitch.org:3478",
	"stun.voip.blackberry.com:3478",
}

type NATDetectionResult struct {
	Kind          string   `json:"kind"`
	PublicIP      string   `json:"publicIp,omitempty"`
	BasePort      int      `json:"basePort,omitempty"`
	StepDir       int      `json:"stepDir,omitempty"`
	ObservedAddrs []string `json:"observedAddrs,omitempty"`
}

// classifyNATObservations infers NAT mapping behavior from >=2 probes sent from the same
// local socket to distinct destinations, plus an optional second-socket probe to measure port step direction.
func classifyNATObservations(sameSocketAddrs []*net.UDPAddr, extraSocketAddr *net.UDPAddr) NATDetectionResult {
	var valid []*net.UDPAddr
	uniqueEndpoints := make(map[string]struct{})
	distinctIPs := make(map[string]struct{})
	var observed []string
	minPort, maxPort := 65536, 0

	for _, raw := range sameSocketAddrs {
		ua := normalizeUDPAddr(raw)
		if ua == nil || ua.IP == nil || ua.Port <= 0 {
			continue
		}
		v4 := ua.IP.To4()
		if v4 == nil {
			continue
		}
		norm := &net.UDPAddr{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: ua.Port}
		valid = append(valid, norm)
		s := norm.String()
		observed = append(observed, s)
		uniqueEndpoints[s] = struct{}{}
		distinctIPs[norm.IP.String()] = struct{}{}
		if norm.Port < minPort {
			minPort = norm.Port
		}
		if norm.Port > maxPort {
			maxPort = norm.Port
		}
	}

	if len(valid) == 0 {
		return NATDetectionResult{Kind: NATUnknown}
	}
	if len(valid) < 2 {
		return NATDetectionResult{
			Kind:          NATUnknown,
			PublicIP:      valid[0].IP.String(),
			BasePort:      valid[0].Port,
			ObservedAddrs: observed,
		}
	}
	if len(uniqueEndpoints) == 1 {
		return NATDetectionResult{
			Kind:          NATCone,
			PublicIP:      valid[0].IP.String(),
			BasePort:      valid[0].Port,
			ObservedAddrs: observed,
		}
	}

	if len(distinctIPs) != 1 {
		return NATDetectionResult{
			Kind:          NATHardSym,
			PublicIP:      valid[len(valid)-1].IP.String(),
			BasePort:      valid[len(valid)-1].Port,
			ObservedAddrs: observed,
		}
	}

	pubIP := valid[0].IP.String()
	if maxPort-minPort > 24 {
		return NATDetectionResult{
			Kind:          NATHardSym,
			PublicIP:      pubIP,
			BasePort:      maxPort,
			ObservedAddrs: observed,
		}
	}

	if extra := normalizeUDPAddr(extraSocketAddr); extra != nil && extra.IP != nil && extra.Port > 0 {
		if extraV4 := extra.IP.To4(); extraV4 != nil && extraV4.String() == pubIP {
			observed = append(observed, extra.String())
			ep := extra.Port
			if ep > maxPort && ep-maxPort < 128 {
				return NATDetectionResult{
					Kind:          NATEasySymInc,
					PublicIP:      pubIP,
					BasePort:      ep,
					StepDir:       1,
					ObservedAddrs: observed,
				}
			}
			if ep < minPort && minPort-ep < 128 {
				return NATDetectionResult{
					Kind:          NATEasySymDec,
					PublicIP:      pubIP,
					BasePort:      ep,
					StepDir:       -1,
					ObservedAddrs: observed,
				}
			}
			return NATDetectionResult{
				Kind:          NATHardSym,
				PublicIP:      pubIP,
				BasePort:      ep,
				ObservedAddrs: observed,
			}
		}
	}

	return NATDetectionResult{
		Kind:          NATHardSym,
		PublicIP:      pubIP,
		BasePort:      maxPort,
		ObservedAddrs: observed,
	}
}

type EgressNATObservation struct {
	PublicIP  string
	Kind      string
	BasePort  int
	StepDir   int
	Confirmed bool // true when >=2 same-socket observations or per-flow IP hopping proved this egress's NAT kind
}

func extractSTUNBindingRespTxID(raw []byte) ([12]byte, bool) {
	var txID [12]byte
	if len(raw) < 20 {
		return txID, false
	}
	if binary.BigEndian.Uint16(raw[0:2]) != 0x0101 || binary.BigEndian.Uint32(raw[4:8]) != stunMagicCookie {
		return txID, false
	}
	copy(txID[:], raw[8:20])
	return txID, true
}

func hasLoopbackUDPAddr(addrs []*net.UDPAddr) bool {
	for _, a := range addrs {
		if ua := normalizeUDPAddr(a); ua != nil && ua.IP != nil && ua.IP.IsLoopback() {
			return true
		}
	}
	return false
}

func mergeObservedAddrStrings(existing []string, extra []*net.UDPAddr) []string {
	seen := make(map[string]bool, len(existing)+len(extra))
	var out []string
	addStr := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, s := range existing {
		addStr(s)
	}
	for _, raw := range extra {
		if ua := normalizeUDPAddr(raw); ua != nil && ua.IP != nil && ua.Port > 0 {
			addStr(ua.String())
		}
	}
	return out
}

func collectDistinctPublicEndpointsFromStrings(rawAddrs []string, maxCount int) []*net.UDPAddr {
	if maxCount <= 0 {
		maxCount = 8
	}
	seen := make(map[string]bool, len(rawAddrs))
	out := make([]*net.UDPAddr, 0, min(len(rawAddrs), maxCount))
	for _, raw := range rawAddrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		ua, err := net.ResolveUDPAddr("udp4", trimmed)
		if err != nil {
			continue
		}
		norm := normalizeUDPAddr(ua)
		if norm == nil || norm.IP == nil || norm.Port <= 0 || norm.Port > 65535 {
			continue
		}
		v4 := norm.IP.To4()
		if v4 == nil || !isPublicRoutableIPv4(v4) {
			continue
		}
		k := norm.String()
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, norm)
		if len(out) >= maxCount {
			break
		}
	}
	return out
}

func collectDistinctPublicEndpointStrings(rawAddrs []string, maxCount int) []string {
	eps := collectDistinctPublicEndpointsFromStrings(rawAddrs, maxCount)
	out := make([]string, 0, len(eps))
	for _, ep := range eps {
		out = append(out, ep.String())
	}
	return out
}

func countDistinctPublicIPv4s(primaryIP string, rawAddrs []string) int {
	seen := make(map[string]bool, 4)
	if ip := net.ParseIP(strings.Trim(strings.TrimSpace(primaryIP), "[]")); ip != nil {
		if v4 := ip.To4(); v4 != nil && isPublicRoutableIPv4(v4) {
			seen[v4.String()] = true
		}
	}
	for _, ep := range collectDistinctPublicEndpointsFromStrings(rawAddrs, 12) {
		if ep != nil && ep.IP != nil {
			if v4 := ep.IP.To4(); v4 != nil {
				seen[v4.String()] = true
			}
		}
	}
	return len(seen)
}

const stunMagicCookie uint32 = 0x2112A442

func buildSTUNBindingRequest(txID [12]byte) []byte {
	req := make([]byte, 20)
	binary.BigEndian.PutUint16(req[0:2], 0x0001) // Binding Request
	binary.BigEndian.PutUint16(req[2:4], 0)      // Length
	binary.BigEndian.PutUint32(req[4:8], stunMagicCookie)
	copy(req[8:20], txID[:])
	return req
}

func parseSTUNBindingResponse(raw []byte, expectTx [12]byte) *net.UDPAddr {
	if len(raw) < 20 {
		return nil
	}
	msgType := binary.BigEndian.Uint16(raw[0:2])
	msgLen := int(binary.BigEndian.Uint16(raw[2:4]))
	cookie := binary.BigEndian.Uint32(raw[4:8])
	if msgType != 0x0101 || cookie != stunMagicCookie {
		return nil
	}
	if 20+msgLen > len(raw) {
		return nil
	}
	for i := 0; i < 12; i++ {
		if raw[8+i] != expectTx[i] {
			return nil
		}
	}

	var fallbackMapped *net.UDPAddr
	pos := 20
	end := 20 + msgLen
	for pos+4 <= end {
		attrType := binary.BigEndian.Uint16(raw[pos : pos+2])
		attrLen := int(binary.BigEndian.Uint16(raw[pos+2 : pos+4]))
		pos += 4
		if pos+attrLen > end {
			break
		}
		val := raw[pos : pos+attrLen]
		switch attrType {
		case 0x0020: // XOR-MAPPED-ADDRESS
			if len(val) >= 8 && val[1] == 0x01 {
				xport := binary.BigEndian.Uint16(val[2:4]) ^ uint16(stunMagicCookie>>16)
				var ip [4]byte
				ip[0] = val[4] ^ byte((stunMagicCookie>>24)&0xff)
				ip[1] = val[5] ^ byte((stunMagicCookie>>16)&0xff)
				ip[2] = val[6] ^ byte((stunMagicCookie>>8)&0xff)
				ip[3] = val[7] ^ byte(stunMagicCookie&0xff)
				return &net.UDPAddr{IP: net.IPv4(ip[0], ip[1], ip[2], ip[3]).To4(), Port: int(xport)}
			}
		case 0x0001: // MAPPED-ADDRESS
			if len(val) >= 8 && val[1] == 0x01 {
				port := binary.BigEndian.Uint16(val[2:4])
				ip := net.IPv4(val[4], val[5], val[6], val[7]).To4()
				fallbackMapped = &net.UDPAddr{IP: ip, Port: int(port)}
			}
		}
		padded := (attrLen + 3) &^ 3
		pos += padded
	}
	return fallbackMapped
}

func probeSTUNBindingAddr(ctx context.Context, conn *net.UDPConn, target *net.UDPAddr, timeout time.Duration) (*net.UDPAddr, error) {
	if conn == nil || target == nil {
		return nil, fmt.Errorf("invalid STUN probe arguments")
	}
	var txID [12]byte
	_, _ = rand.Read(txID[:])
	req := buildSTUNBindingRequest(txID)
	if _, err := conn.WriteToUDP(req, target); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	buf := make([]byte, 1024)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			return nil, err
		}
		if mapped := parseSTUNBindingResponse(buf[:n], txID); mapped != nil {
			return mapped, nil
		}
	}
	return nil, fmt.Errorf("STUN probe timeout")
}

func openProbeUDPSocket(bindIP string, sampleTarget *net.UDPAddr) (*net.UDPConn, error) {
	clean := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if (clean == "" || strings.EqualFold(clean, "auto")) && sampleTarget != nil && sampleTarget.IP != nil && sampleTarget.IP.IsLoopback() {
		return net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	}
	conn, _, err := listenUDPWithBind(bindIP)
	return conn, err
}

func probeSTUNTargetsOnConn(
	ctx context.Context,
	conn *net.UDPConn,
	targets []*net.UDPAddr,
	timeout time.Duration,
) (obs []*net.UDPAddr, obsByIP map[string][]*net.UDPAddr, firstTargetByIP map[string]*net.UDPAddr, firstTarget *net.UDPAddr) {
	if conn == nil || len(targets) == 0 {
		return nil, nil, nil, nil
	}
	type inflight struct {
		target string
	}
	pending := make(map[[12]byte]inflight, len(targets))
	for _, dst := range targets {
		if dst == nil {
			continue
		}
		var tx [12]byte
		_, _ = rand.Read(tx[:])
		req := buildSTUNBindingRequest(tx)
		pending[tx] = inflight{target: dst.String()}
		_, _ = conn.WriteToUDP(req, dst)
	}
	if len(pending) == 0 {
		return nil, nil, nil, nil
	}

	if timeout <= 0 {
		timeout = 520 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	byTarget := make(map[string]*net.UDPAddr, len(targets))
	buf := make([]byte, 1024)
	deadlineShrunk := false
	for len(byTarget) < len(pending) && time.Now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
		_ = conn.SetReadDeadline(deadline)
		n, _, rErr := conn.ReadFromUDP(buf)
		if rErr != nil {
			break
		}
		tx, ok := extractSTUNBindingRespTxID(buf[:n])
		if !ok {
			continue
		}
		info, exists := pending[tx]
		if !exists {
			continue
		}
		if mapped := parseSTUNBindingResponse(buf[:n], tx); mapped != nil {
			if _, seen := byTarget[info.target]; !seen {
				byTarget[info.target] = mapped
				if !deadlineShrunk && len(pending) > 1 {
					deadlineShrunk = true
					if shortDL := time.Now().Add(240 * time.Millisecond); shortDL.Before(deadline) {
						deadline = shortDL
					}
				}
			}
		}
	}

	obsByIP = make(map[string][]*net.UDPAddr)
	firstTargetByIP = make(map[string]*net.UDPAddr)
	for _, dst := range targets {
		if dst == nil {
			continue
		}
		m, ok := byTarget[dst.String()]
		if !ok || m == nil {
			continue
		}
		obs = append(obs, m)
		if firstTarget == nil {
			firstTarget = dst
		}
		if v4 := m.IP.To4(); v4 != nil {
			ipStr := v4.String()
			obsByIP[ipStr] = append(obsByIP[ipStr], m)
			if _, ok := firstTargetByIP[ipStr]; !ok {
				firstTargetByIP[ipStr] = dst
			}
		}
	}
	return obs, obsByIP, firstTargetByIP, firstTarget
}

func probeSTUNMultiTargetDetailed(
	ctx context.Context,
	bindIP string,
	targets []*net.UDPAddr,
) (obs []*net.UDPAddr, obsByIP map[string][]*net.UDPAddr, firstTargetByIP map[string]*net.UDPAddr, firstTarget *net.UDPAddr) {
	if len(targets) == 0 {
		return nil, nil, nil, nil
	}
	conn, err := openProbeUDPSocket(bindIP, targets[0])
	if err != nil {
		return nil, nil, nil, nil
	}
	defer conn.Close()
	return probeSTUNTargetsOnConn(ctx, conn, targets, 480*time.Millisecond)
}

func probeSTUNMultiTarget(ctx context.Context, bindIP string, targets []*net.UDPAddr) ([]*net.UDPAddr, *net.UDPAddr) {
	obs, _, _, firstTarget := probeSTUNMultiTargetDetailed(ctx, bindIP, targets)
	return obs, firstTarget
}

func probeSTUNTargetsViaMux(
	ctx context.Context,
	d *dualStackTransport,
	bindIP string,
	specs []string,
	targetsOverride []*net.UDPAddr,
	timeout time.Duration,
) (obs []*net.UDPAddr, obsByIP map[string][]*net.UDPAddr, firstTargetByIP map[string]*net.UDPAddr) {
	if d == nil {
		return nil, nil, nil
	}
	d.mu.RLock()
	mux := d.mux4
	d.mu.RUnlock()
	if mux == nil {
		return nil, nil, nil
	}
	targets := targetsOverride
	if len(targets) == 0 && len(specs) > 0 {
		targets = resolveSTUNTargetSpecsForBind(ctx, bindIP, specs, 12)
	}
	if len(targets) == 0 {
		return nil, nil, nil
	}
	if timeout <= 0 {
		timeout = 520 * time.Millisecond
	}

	respCh := make(chan stunRespPacket, len(targets)*2)
	txToTarget := make(map[[12]byte]string, len(targets))
	defer func() {
		for tx := range txToTarget {
			mux.UnregisterSTUNWaiter(tx)
		}
	}()

	for _, dst := range targets {
		if dst == nil {
			continue
		}
		var tx [12]byte
		_, _ = rand.Read(tx[:])
		req := buildSTUNBindingRequest(tx)
		txToTarget[tx] = dst.String()
		mux.RegisterSTUNWaiter(tx, respCh)
		_ = mux.WriteRawUDP(req, dst)
	}
	if len(txToTarget) == 0 {
		return nil, nil, nil
	}

	byTarget := make(map[string]*net.UDPAddr, len(txToTarget))
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	deadlineShrunk := false
collectLoop:
	for len(byTarget) < len(txToTarget) {
		select {
		case <-ctx.Done():
			break collectLoop
		case <-mux.ClosedChan():
			break collectLoop
		case <-timer.C:
			break collectLoop
		case resp := <-respCh:
			tKey, ok := txToTarget[resp.txID]
			if !ok || resp.mapped == nil {
				continue
			}
			if _, seen := byTarget[tKey]; !seen {
				byTarget[tKey] = normalizeUDPAddr(resp.mapped)
				if !deadlineShrunk && len(txToTarget) > 1 {
					deadlineShrunk = true
					timer.Reset(420 * time.Millisecond)
				}
			}
		}
	}

	obsByIP = make(map[string][]*net.UDPAddr)
	firstTargetByIP = make(map[string]*net.UDPAddr)
	for _, dst := range targets {
		if dst == nil {
			continue
		}
		m, ok := byTarget[dst.String()]
		if !ok || m == nil {
			continue
		}
		obs = append(obs, m)
		if v4 := m.IP.To4(); v4 != nil {
			ipStr := v4.String()
			obsByIP[ipStr] = append(obsByIP[ipStr], m)
			if _, exists := firstTargetByIP[ipStr]; !exists {
				firstTargetByIP[ipStr] = dst
			}
		}
	}
	return obs, obsByIP, firstTargetByIP
}

var directPublicDNSServers = []string{
	"223.5.5.5:53",
	"119.29.29.29:53",
	"114.114.114.114:53",
	"1.1.1.1:53",
}

func buildDNSAQuery(id uint16, host string) ([]byte, error) {
	trimmed := strings.TrimSuffix(strings.TrimSpace(host), ".")
	if trimmed == "" || len(trimmed) > 253 {
		return nil, fmt.Errorf("invalid dns host")
	}
	labels := strings.Split(trimmed, ".")
	qLen := 12 + 4 + 1
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 {
			return nil, fmt.Errorf("invalid dns label")
		}
		qLen += 1 + len(lbl)
	}
	pkt := make([]byte, 0, qLen)
	var hdr [12]byte
	binary.BigEndian.PutUint16(hdr[0:2], id)
	binary.BigEndian.PutUint16(hdr[2:4], 0x0100) // Standard query, recursion desired
	binary.BigEndian.PutUint16(hdr[4:6], 1)      // QDCOUNT = 1
	pkt = append(pkt, hdr[:]...)
	for _, lbl := range labels {
		pkt = append(pkt, byte(len(lbl)))
		pkt = append(pkt, lbl...)
	}
	pkt = append(pkt, 0)                      // Root label
	pkt = append(pkt, 0x00, 0x01, 0x00, 0x01) // QTYPE=A, QCLASS=IN
	return pkt, nil
}

func skipDNSName(raw []byte, pos int) (int, bool) {
	jumps := 0
	for {
		if pos >= len(raw) || jumps >= 32 {
			return 0, false
		}
		b := raw[pos]
		if b == 0 {
			return pos + 1, true
		}
		if b&0xC0 == 0xC0 {
			if pos+1 >= len(raw) {
				return 0, false
			}
			return pos + 2, true
		}
		if b&0xC0 != 0 {
			return 0, false
		}
		pos += 1 + int(b)
		jumps++
	}
}

func parseDNSAResponse(raw []byte, expectID uint16) []net.IP {
	if len(raw) < 12 {
		return nil
	}
	if binary.BigEndian.Uint16(raw[0:2]) != expectID {
		return nil
	}
	flags := binary.BigEndian.Uint16(raw[2:4])
	if (flags&0x8000) == 0 || (flags&0x000F) != 0 {
		return nil
	}
	qdCount := int(binary.BigEndian.Uint16(raw[4:6]))
	anCount := int(binary.BigEndian.Uint16(raw[6:8]))
	if anCount <= 0 {
		return nil
	}
	pos := 12
	for i := 0; i < qdCount; i++ {
		next, ok := skipDNSName(raw, pos)
		if !ok || next+4 > len(raw) {
			return nil
		}
		pos = next + 4
	}
	var ips []net.IP
	seen := make(map[string]bool)
	for i := 0; i < anCount; i++ {
		next, ok := skipDNSName(raw, pos)
		if !ok || next+10 > len(raw) {
			break
		}
		pos = next
		rType := binary.BigEndian.Uint16(raw[pos : pos+2])
		rClass := binary.BigEndian.Uint16(raw[pos+2 : pos+4])
		rdLen := int(binary.BigEndian.Uint16(raw[pos+8 : pos+10]))
		pos += 10
		if pos+rdLen > len(raw) {
			break
		}
		if rType == 1 && rClass == 1 && rdLen == 4 {
			ip := net.IPv4(raw[pos], raw[pos+1], raw[pos+2], raw[pos+3]).To4()
			if ip != nil && !ip.IsUnspecified() && !ip.IsMulticast() && !isVirtualClashOrCGNATRange(ip) {
				k := ip.String()
				if !seen[k] {
					seen[k] = true
					ips = append(ips, ip)
				}
			}
		}
		pos += rdLen
	}
	return ips
}

func resolveIPv4ViaDirectDNS(ctx context.Context, bindIP, host string) []net.IP {
	var idBytes [2]byte
	_, _ = rand.Read(idBytes[:])
	baseID := binary.BigEndian.Uint16(idBytes[:])
	sample := &net.UDPAddr{IP: net.IPv4(223, 5, 5, 5), Port: 53}
	conn, err := openProbeUDPSocket(bindIP, sample)
	if err != nil {
		return nil
	}
	defer conn.Close()

	validIDs := make(map[uint16]bool, len(directPublicDNSServers))
	for i, srv := range directPublicDNSServers {
		ua, uErr := net.ResolveUDPAddr("udp4", srv)
		if uErr != nil || ua == nil {
			continue
		}
		qid := baseID + uint16(i)
		q, qErr := buildDNSAQuery(qid, host)
		if qErr != nil {
			continue
		}
		validIDs[qid] = true
		_, _ = conn.WriteToUDP(q, ua)
	}
	if len(validIDs) == 0 {
		return nil
	}

	deadline := time.Now().Add(200 * time.Millisecond)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	replied := make(map[uint16]bool, len(validIDs))
	var firstReplyAt time.Time
	buf := make([]byte, 1500)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
		readDL := deadline
		if !firstReplyAt.IsZero() {
			if grace := firstReplyAt.Add(50 * time.Millisecond); grace.Before(readDL) {
				readDL = grace
			}
		}
		_ = conn.SetReadDeadline(readDL)
		n, _, rErr := conn.ReadFromUDP(buf)
		if rErr != nil {
			break
		}
		if n < 12 {
			continue
		}
		rid := binary.BigEndian.Uint16(buf[0:2])
		if !validIDs[rid] {
			continue
		}
		if ips := parseDNSAResponse(buf[:n], rid); len(ips) > 0 {
			return ips
		}
		replied[rid] = true
		if len(replied) >= len(validIDs) {
			break
		}
		if firstReplyAt.IsZero() {
			firstReplyAt = time.Now()
		}
	}
	return nil
}

type stunCachedDNS struct {
	ips       []net.IP
	expiresAt time.Time
}

var (
	stunDNSCacheMu sync.Mutex
	stunDNSCache   = make(map[string]stunCachedDNS)
)

const stunDNSCacheTTL = 5 * time.Minute

func cloneIPv4Slice(src []net.IP) []net.IP {
	if len(src) == 0 {
		return nil
	}
	out := make([]net.IP, 0, len(src))
	for _, ip := range src {
		if v4 := ip.To4(); v4 != nil {
			out = append(out, net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4())
		}
	}
	return out
}

var fallbackSTUNDomainIPv4s = map[string][]net.IP{
	"stun.miwifi.com":          {net.IPv4(111, 206, 174, 2).To4()},
	"stun.chat.bilibili.com":   {net.IPv4(106, 12, 251, 52).To4(), net.IPv4(106, 12, 251, 31).To4(), net.IPv4(106, 13, 249, 54).To4()},
	"stun.cloudflare.com":      {net.IPv4(162, 159, 207, 0).To4()},
	"global.stun.twilio.com":   {net.IPv4(54, 65, 63, 229).To4()},
	"stun.nextcloud.com":       {net.IPv4(46, 225, 95, 169).To4()},
	"stun.freeswitch.org":      {net.IPv4(143, 198, 60, 79).To4()},
	"stun.voip.blackberry.com": {net.IPv4(20, 93, 239, 167).To4()},
}

func resolveDomainIPv4sForBind(ctx context.Context, bindIP, host string) []net.IP {
	normHost := strings.ToLower(strings.TrimSpace(host))
	if normHost == "" {
		return nil
	}
	cacheKey := strings.TrimSpace(bindIP) + "|" + normHost
	now := time.Now()
	stunDNSCacheMu.Lock()
	if ent, ok := stunDNSCache[cacheKey]; ok && len(ent.ips) > 0 && now.Before(ent.expiresAt) {
		cloned := cloneIPv4Slice(ent.ips)
		stunDNSCacheMu.Unlock()
		return cloned
	}
	stunDNSCacheMu.Unlock()

	c, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	ips, err := net.DefaultResolver.LookupIP(c, "ip4", host)
	cancel()
	var valid []net.IP
	seen := make(map[string]bool)
	if err == nil {
		for _, ip := range ips {
			v4 := ip.To4()
			if v4 == nil || isVirtualClashOrCGNATRange(v4) || v4.IsUnspecified() {
				continue
			}
			norm := net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4()
			k := norm.String()
			if !seen[k] {
				seen[k] = true
				valid = append(valid, norm)
			}
		}
	}
	if len(valid) == 0 {
		valid = resolveIPv4ViaDirectDNS(ctx, bindIP, host)
	}
	storeCache := func(entries []net.IP, ttl time.Duration) {
		stunDNSCacheMu.Lock()
		if len(stunDNSCache) >= 64 {
			for k, ent := range stunDNSCache {
				if !now.Before(ent.expiresAt) {
					delete(stunDNSCache, k)
				}
			}
			if len(stunDNSCache) >= 64 {
				for k := range stunDNSCache {
					delete(stunDNSCache, k)
					break
				}
			}
		}
		stunDNSCache[cacheKey] = stunCachedDNS{
			ips:       cloneIPv4Slice(entries),
			expiresAt: time.Now().Add(ttl),
		}
		stunDNSCacheMu.Unlock()
	}
	if len(valid) > 0 {
		storeCache(valid, stunDNSCacheTTL)
		return cloneIPv4Slice(valid)
	}
	// Last-resort literal IP fallback when captive/public WiFi blocks external UDP:53 while local DNS uses Fake-IP.
	if fb := fallbackSTUNDomainIPv4s[normHost]; len(fb) > 0 {
		storeCache(fb, 45*time.Second)
		return cloneIPv4Slice(fb)
	}
	return nil
}

func resolveNATProbeAddrSpec(spec string, origin *net.UDPAddr) *net.UDPAddr {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, ":") {
		port, err := strconv.Atoi(strings.TrimPrefix(trimmed, ":"))
		if err != nil || port <= 0 || port > 65535 || origin == nil || origin.IP == nil {
			return nil
		}
		return normalizeUDPAddr(&net.UDPAddr{IP: origin.IP, Port: port})
	}
	ua, err := net.ResolveUDPAddr("udp4", trimmed)
	if err != nil {
		return nil
	}
	return normalizeUDPAddr(ua)
}

func resolveSTUNTargetSpecs(ctx context.Context, specs []string, limit int) []*net.UDPAddr {
	return resolveSTUNTargetSpecsForBind(ctx, "", specs, limit)
}

func resolveSTUNTargetSpecsForBind(ctx context.Context, bindIP string, specs []string, limit int) []*net.UDPAddr {
	if len(specs) == 0 || limit <= 0 {
		return nil
	}
	type item struct {
		idx   int
		addrs []*net.UDPAddr
	}
	resCh := make(chan item, len(specs))
	var wg sync.WaitGroup
	for i, raw := range specs {
		wg.Add(1)
		go func(idx int, s string) {
			defer wg.Done()
			h, p := splitHostPortOrIP(s, 3478)
			if h == "" {
				return
			}
			if ip := net.ParseIP(h); ip != nil {
				if v4 := ip.To4(); v4 != nil {
					resCh <- item{
						idx:   idx,
						addrs: []*net.UDPAddr{{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: p}},
					}
				}
				return
			}
			ips := resolveDomainIPv4sForBind(ctx, bindIP, h)
			var resolved []*net.UDPAddr
			for _, v4 := range ips {
				resolved = append(resolved, &net.UDPAddr{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: p})
				if len(resolved) >= 3 {
					break
				}
			}
			if len(resolved) > 0 {
				resCh <- item{idx: idx, addrs: resolved}
			}
		}(i, raw)
	}
	wg.Wait()
	close(resCh)

	ordered := make([][]*net.UDPAddr, len(specs))
	maxRound := 0
	for it := range resCh {
		ordered[it.idx] = it.addrs
		if len(it.addrs) > maxRound {
			maxRound = len(it.addrs)
		}
	}
	seen := make(map[string]bool)
	var out []*net.UDPAddr
	// Emit one IP per STUN provider first so multiple ISPs/providers are always covered before adding a second IP per provider.
	for round := 0; round < maxRound && len(out) < limit; round++ {
		for _, addrs := range ordered {
			if round >= len(addrs) || addrs[round] == nil {
				continue
			}
			a := addrs[round]
			k := a.String()
			if !seen[k] {
				seen[k] = true
				out = append(out, a)
				if len(out) >= limit {
					break
				}
			}
		}
	}
	return out
}

func probeExtraSocketSTUN(ctx context.Context, bindIP string, target *net.UDPAddr) *net.UDPAddr {
	if target == nil {
		return nil
	}
	conn, err := openProbeUDPSocket(bindIP, target)
	if err != nil {
		return nil
	}
	defer conn.Close()
	mapped, err := probeSTUNBindingAddr(ctx, conn, target, 350*time.Millisecond)
	if err != nil {
		return nil
	}
	return mapped
}

func probeExtraSocketLDQServer(ctx context.Context, bindIP, room, fp, serverSecret string, target *net.UDPAddr) *net.UDPAddr {
	if target == nil || room == "" || len(NormalizeFingerprint(fp)) != 64 {
		return nil
	}
	conn, err := openProbeUDPSocket(bindIP, target)
	if err != nil {
		return nil
	}
	defer conn.Close()

	seq := 71001
	pkt := ControlPacket{
		Type:   MsgNatProbe,
		Room:   room,
		Role:   "client",
		CertFP: fp,
		Seq:    seq,
		SentNs: time.Now().UnixNano(),
	}
	if serverSecret != "" {
		SignControlPacket(&pkt, "ldq-server", serverSecret)
	} else {
		pkt.Timestamp = time.Now().UnixMilli()
		pkt.Nonce = NewNonceHex()
	}
	raw, err := encodeControlPacket(pkt)
	if err != nil {
		return nil
	}
	if _, err := conn.WriteToUDP(raw, target); err != nil {
		return nil
	}
	deadline := time.Now().Add(350 * time.Millisecond)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	buf := make([]byte, 2048)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		n, _, rErr := conn.ReadFromUDP(buf)
		if rErr != nil {
			break
		}
		if !isControlPacket(buf[:n]) {
			continue
		}
		resp, decErr := decodeControlPacket(buf[:n])
		if decErr != nil || resp.Type != MsgNatProbeResp || resp.Seq != seq || resp.Observed == "" {
			continue
		}
		if serverSecret != "" && !VerifyControlHMAC(&resp, "ldq-server", serverSecret) {
			continue
		}
		if ua, uErr := net.ResolveUDPAddr("udp4", resp.Observed); uErr == nil {
			return normalizeUDPAddr(ua)
		}
	}
	return nil
}

func analyzePerEgressNAT(
	ctx context.Context,
	bindIP string,
	obsByIP map[string][]*net.UDPAddr,
	firstTargetByIP map[string]*net.UDPAddr,
	skipIP string,
) []EgressNATObservation {
	var keys []string
	for ipStr, ipObs := range obsByIP {
		if ipStr == "" || ipStr == skipIP || len(ipObs) == 0 {
			continue
		}
		keys = append(keys, ipStr)
	}
	if len(keys) == 0 {
		return nil
	}
	out := make([]EgressNATObservation, len(keys))
	var discoveredMu sync.Mutex
	var discoveredExtra []EgressNATObservation
	var wg sync.WaitGroup
	for i, ipStr := range keys {
		wg.Add(1)
		go func(idx int, ip string, ipObs []*net.UDPAddr, ft *net.UDPAddr) {
			defer wg.Done()
			if len(ipObs) == 1 {
				kind := NATUnknown
				stepDir := 0
				basePort := ipObs[0].Port
				confirmed := false
				if ft != nil {
					if extra := probeExtraSocketSTUN(ctx, bindIP, ft); extra != nil && extra.Port > 0 {
						extraIP := ""
						var extraV4 net.IP
						if v4 := extra.IP.To4(); v4 != nil {
							extraV4 = v4
							extraIP = v4.String()
						}
						if extraIP != "" && extraIP != ip {
							// Same destination routed to a different egress IP on a second socket: proves per-flow IP hopping.
							kind = NATHardSym
							confirmed = true
							if extraIP != skipIP && isPublicRoutableIPv4(extraV4) {
								discoveredMu.Lock()
								discoveredExtra = append(discoveredExtra, EgressNATObservation{
									PublicIP:  extraIP,
									Kind:      NATHardSym,
									BasePort:  extra.Port,
									Confirmed: true,
								})
								discoveredMu.Unlock()
							}
						} else if extra.Port == basePort {
							kind = NATCone
						} else {
							// Only 1 same-socket observation exists on this IP; a different local socket
							// naturally gets a different external port even on Cone NAT, so keep Confirmed=false
							// to preserve mux4's live port for Phase 1 while saving extra.Port as a host_pool hint.
							kind = NATUnknown
							basePort = extra.Port
						}
					}
				}
				out[idx] = EgressNATObservation{
					PublicIP:  ip,
					Kind:      kind,
					BasePort:  basePort,
					StepDir:   stepDir,
					Confirmed: confirmed,
				}
				return
			}
			res := classifyNATObservations(ipObs, nil)
			if res.Kind != NATCone && ft != nil {
				if extra := probeExtraSocketSTUN(ctx, bindIP, ft); extra != nil {
					res = classifyNATObservations(ipObs, extra)
				}
			}
			out[idx] = EgressNATObservation{
				PublicIP:  ip,
				Kind:      res.Kind,
				BasePort:  res.BasePort,
				StepDir:   res.StepDir,
				Confirmed: res.Kind != "" && res.Kind != NATUnknown,
			}
		}(i, ipStr, obsByIP[ipStr], firstTargetByIP[ipStr])
	}
	wg.Wait()
	if len(discoveredExtra) > 0 {
		seenOut := make(map[string]bool, len(out))
		for _, ex := range out {
			seenOut[ex.PublicIP] = true
		}
		for _, dex := range discoveredExtra {
			if dex.PublicIP != "" && !seenOut[dex.PublicIP] {
				seenOut[dex.PublicIP] = true
				out = append(out, dex)
			}
		}
	}
	return out
}

// detectNATWithFallback probes external port mapping behavior via STUN (after or alongside server observations)
// to distinguish cone, predictable symmetric, and hard symmetric NAT within a strict time budget.
func detectNATWithFallback(
	ctx context.Context,
	bindIP string,
	sameSockServerObs []*net.UDPAddr,
	serverTargetForExtra *net.UDPAddr,
	room, fp, extraSrvSecret string,
	stunSpecs []string,
) NATDetectionResult {
	if len(sameSockServerObs) >= 2 {
		res := classifyNATObservations(sameSockServerObs, nil)
		if res.Kind != NATCone && serverTargetForExtra != nil {
			extra := probeExtraSocketLDQServer(ctx, bindIP, room, fp, extraSrvSecret, serverTargetForExtra)
			res = classifyNATObservations(sameSockServerObs, extra)
		}
		// Even if relay servers show Cone or Multi-IP on overseas paths, also discover
		// secondary policy-routed ISP egress IPs (e.g. domestic CMCC/Unicom split) via STUN.
		if !hasLoopbackUDPAddr(sameSockServerObs) && len(stunSpecs) > 0 {
			stunCtx, cancel := context.WithTimeout(ctx, 480*time.Millisecond)
			targets := resolveSTUNTargetSpecsForBind(stunCtx, bindIP, stunSpecs, 12)
			if len(targets) > 0 {
				stunObs, _, _, _ := probeSTUNMultiTargetDetailed(stunCtx, bindIP, targets)
				res.ObservedAddrs = mergeObservedAddrStrings(res.ObservedAddrs, stunObs)
			}
			cancel()
		}
		return res
	}

	if len(stunSpecs) == 0 {
		return classifyNATObservations(sameSockServerObs, nil)
	}

	stunCtx, cancel := context.WithTimeout(ctx, 650*time.Millisecond)
	defer cancel()
	targets := resolveSTUNTargetSpecsForBind(stunCtx, bindIP, stunSpecs, 12)
	if len(targets) < 2 {
		return classifyNATObservations(sameSockServerObs, nil)
	}
	obs, obsByIP, firstTargetByIP, firstTarget := probeSTUNMultiTargetDetailed(stunCtx, bindIP, targets)
	if len(obs) < 2 {
		if len(obs) == 1 && len(sameSockServerObs) == 0 {
			return classifyNATObservations(obs, nil)
		}
		return classifyNATObservations(sameSockServerObs, nil)
	}

	initial := classifyNATObservations(obs, nil)
	if initial.Kind == NATCone {
		return initial
	}
	// If multiple public egress IPs responded across STUN providers, classify the dominant
	// egress IP with a second socket so policy-routed multi-WAN does not falsely hide easy_inc/cone.
	if len(obsByIP) > 1 {
		bestIP := ""
		bestLen := 0
		for ipStr, ipObs := range obsByIP {
			if len(ipObs) > bestLen {
				bestLen = len(ipObs)
				bestIP = ipStr
			}
		}
		if bestIP != "" && bestLen >= 2 {
			domRes := classifyNATObservations(obsByIP[bestIP], nil)
			if domRes.Kind != NATCone {
				if ft := firstTargetByIP[bestIP]; ft != nil {
					extra := probeExtraSocketSTUN(stunCtx, bindIP, ft)
					domRes = classifyNATObservations(obsByIP[bestIP], extra)
				}
			}
			domRes.ObservedAddrs = mergeObservedAddrStrings(domRes.ObservedAddrs, obs)
			return domRes
		}
	}
	extra := probeExtraSocketSTUN(stunCtx, bindIP, firstTarget)
	res := classifyNATObservations(obs, extra)
	res.ObservedAddrs = mergeObservedAddrStrings(res.ObservedAddrs, obs)
	return res
}

func resolveExternalBasePortViaNATTargets(
	ctx context.Context,
	bindIP string,
	room, fp string,
	srvTargets []*net.UDPAddr,
	srvSecrets map[string]string,
	stunSpecs []string,
) (publicIP string, basePort int) {
	if len(srvTargets) > 0 && room != "" && len(NormalizeFingerprint(fp)) == 64 {
		t := srvTargets[0]
		sec := ""
		if srvSecrets != nil {
			sec = srvSecrets[t.String()]
		}
		if obs := probeExtraSocketLDQServer(ctx, bindIP, room, fp, sec, t); obs != nil {
			return obs.IP.String(), obs.Port
		}
	}
	if len(stunSpecs) > 0 {
		c, cancel := context.WithTimeout(ctx, 450*time.Millisecond)
		defer cancel()
		targets := resolveSTUNTargetSpecsForBind(c, bindIP, stunSpecs, 4)
		for _, t := range targets {
			if obs := probeExtraSocketSTUN(c, bindIP, t); obs != nil {
				return obs.IP.String(), obs.Port
			}
		}
	}
	return "", 0
}
