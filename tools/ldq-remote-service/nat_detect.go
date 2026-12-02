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
	"stun.miwifi.com:3478",
	"stun.chat.bilibili.com:3478",
	"stun.cloudflare.com:3478",
	"stun.l.google.com:19302",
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

func probeSTUNMultiTarget(ctx context.Context, bindIP string, targets []*net.UDPAddr) ([]*net.UDPAddr, *net.UDPAddr) {
	if len(targets) == 0 {
		return nil, nil
	}
	conn, err := openProbeUDPSocket(bindIP, targets[0])
	if err != nil {
		return nil, nil
	}
	defer conn.Close()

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
		return nil, nil
	}

	deadline := time.Now().Add(480 * time.Millisecond)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	byTarget := make(map[string]*net.UDPAddr, len(targets))
	var firstTarget *net.UDPAddr
	buf := make([]byte, 1024)
	for len(byTarget) < len(pending) && time.Now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
		_ = conn.SetReadDeadline(deadline)
		n, _, rErr := conn.ReadFromUDP(buf)
		if rErr != nil {
			break
		}
		if n < 20 {
			continue
		}
		var tx [12]byte
		copy(tx[:], buf[8:20])
		info, exists := pending[tx]
		if !exists {
			continue
		}
		if mapped := parseSTUNBindingResponse(buf[:n], tx); mapped != nil {
			if _, seen := byTarget[info.target]; !seen {
				byTarget[info.target] = mapped
				for _, dst := range targets {
					if dst != nil && dst.String() == info.target && firstTarget == nil {
						firstTarget = dst
					}
				}
			}
		}
	}

	var out []*net.UDPAddr
	for _, dst := range targets {
		if dst == nil {
			continue
		}
		if m, ok := byTarget[dst.String()]; ok {
			out = append(out, m)
		}
	}
	return out, firstTarget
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
	if len(specs) == 0 || limit <= 0 {
		return nil
	}
	type item struct {
		idx  int
		addr *net.UDPAddr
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
					resCh <- item{idx: idx, addr: &net.UDPAddr{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: p}}
				}
				return
			}
			c, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
			defer cancel()
			ips, err := net.DefaultResolver.LookupIP(c, "ip4", h)
			if err != nil {
				return
			}
			for _, ip := range ips {
				if v4 := ip.To4(); v4 != nil {
					resCh <- item{idx: idx, addr: &net.UDPAddr{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: p}}
					return
				}
			}
		}(i, raw)
	}
	wg.Wait()
	close(resCh)

	ordered := make([]*net.UDPAddr, len(specs))
	for it := range resCh {
		ordered[it.idx] = it.addr
	}
	seen := make(map[string]bool)
	var out []*net.UDPAddr
	for _, a := range ordered {
		if a == nil {
			continue
		}
		k := a.String()
		if !seen[k] {
			seen[k] = true
			out = append(out, a)
			if len(out) >= limit {
				break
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
		if res.Kind == NATCone {
			return res
		}
		var extra *net.UDPAddr
		if serverTargetForExtra != nil {
			extra = probeExtraSocketLDQServer(ctx, bindIP, room, fp, extraSrvSecret, serverTargetForExtra)
		}
		return classifyNATObservations(sameSockServerObs, extra)
	}

	if len(stunSpecs) == 0 {
		return classifyNATObservations(sameSockServerObs, nil)
	}

	stunCtx, cancel := context.WithTimeout(ctx, 650*time.Millisecond)
	defer cancel()
	targets := resolveSTUNTargetSpecs(stunCtx, stunSpecs, 3)
	if len(targets) < 2 {
		return classifyNATObservations(sameSockServerObs, nil)
	}
	obs, firstTarget := probeSTUNMultiTarget(stunCtx, bindIP, targets)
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
	extra := probeExtraSocketSTUN(stunCtx, bindIP, firstTarget)
	return classifyNATObservations(obs, extra)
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
		targets := resolveSTUNTargetSpecs(c, stunSpecs, 2)
		for _, t := range targets {
			if obs := probeExtraSocketSTUN(c, bindIP, t); obs != nil {
				return obs.IP.String(), obs.Port
			}
		}
	}
	return "", 0
}
