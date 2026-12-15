package tunnel

import (
	"context"
	"net"
	"net/netip"
	"strconv"

	"github.com/quic-go/quic-go"
)

type overlayInterfaceTransport struct {
	iface OverlayInterface
	ds    *dualStackTransport
}

type overlayTransportPool struct {
	entries   []overlayInterfaceTransport
	selfAddrs []string
}

func newDualStackTransportFromBoundConns(conn4 *net.UDPConn, boundV4 string, conn6 *net.UDPConn, boundV6 string) *dualStackTransport {
	if conn4 == nil && conn6 == nil {
		return nil
	}
	dt := &dualStackTransport{
		conn4:   conn4,
		boundV4: boundV4,
		conn6:   conn6,
		boundV6: boundV6,
	}
	if conn4 != nil {
		dt.mux4 = newMediaMuxPacketConn(conn4)
		dt.tr4 = &quic.Transport{Conn: dt.mux4}
	}
	if conn6 != nil {
		dt.mux6 = newMediaMuxPacketConn(conn6)
		dt.tr6 = &quic.Transport{Conn: dt.mux6}
	}
	return dt
}

func buildOverlayDualStackTransport(oi OverlayInterface) *dualStackTransport {
	if oi.AndroidNetHandle != 0 {
		dt, err := newDualStackTransportWithNetHandle("", true, true, oi.AndroidNetHandle)
		if err == nil && dt != nil {
			if dt.boundV4 == "" && len(oi.IPv4s) > 0 {
				dt.boundV4 = oi.IPv4s[0].Addr().Unmap().String()
			}
			if dt.boundV6 == "" && len(oi.IPv6s) > 0 {
				dt.boundV6 = oi.IPv6s[0].Addr().Unmap().String()
			}
			return dt
		}
	}

	var (
		c4 *net.UDPConn
		c6 *net.UDPConn
		b4 string
		b6 string
	)
	for _, p := range oi.IPv4s {
		a := p.Addr().Unmap()
		if !a.IsValid() || !a.Is4() {
			continue
		}
		if conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP(a.AsSlice()), Port: 0}); err == nil {
			c4 = conn
			b4 = a.String()
			break
		}
	}
	for _, p := range oi.IPv6s {
		a := p.Addr().Unmap()
		if !a.IsValid() || !a.Is6() {
			continue
		}
		if conn, err := listenUDP6Strict(&net.UDPAddr{IP: net.IP(a.AsSlice()), Port: 0}); err == nil {
			c6 = conn
			b6 = a.String()
			break
		}
	}
	return newDualStackTransportFromBoundConns(c4, b4, c6, b6)
}

func newOverlayTransportPool(bindIP string, disabled bool) (*overlayTransportPool, OverlaySnapshot) {
	if disabled || !IsOverlayDiscoveryEnabled() {
		return nil, OverlaySnapshot{}
	}
	if isLoopbackBindIP(bindIP) && !hasOverlaySnapshotTestHook() {
		return nil, OverlaySnapshot{}
	}
	snap := GetOverlaySnapshot()
	if len(snap.Interfaces) == 0 {
		return nil, snap
	}

	pool := &overlayTransportPool{}
	seenAddrs := make(map[string]struct{}, 8)
	limit := len(snap.Interfaces)
	if limit > maxOverlayActiveInterfaces {
		limit = maxOverlayActiveInterfaces
	}
	for _, oi := range snap.Interfaces[:limit] {
		ds := buildOverlayDualStackTransport(oi)
		if ds == nil {
			continue
		}
		pool.entries = append(pool.entries, overlayInterfaceTransport{iface: oi, ds: ds})
		if p4 := ds.port4(); p4 > 0 {
			for _, p := range oi.IPv4s {
				if a := p.Addr().Unmap(); a.IsValid() && a.Is4() {
					hp := net.JoinHostPort(a.String(), strconv.Itoa(p4))
					if _, ok := seenAddrs[hp]; !ok {
						seenAddrs[hp] = struct{}{}
						pool.selfAddrs = append(pool.selfAddrs, hp)
					}
				}
			}
			if b4 := ds.boundV4Addr(); b4 != "" {
				hp := net.JoinHostPort(b4, strconv.Itoa(p4))
				if _, ok := seenAddrs[hp]; !ok {
					seenAddrs[hp] = struct{}{}
					pool.selfAddrs = append(pool.selfAddrs, hp)
				}
			}
		}
		if p6 := ds.port6(); p6 > 0 {
			for _, p := range oi.IPv6s {
				if a := p.Addr().Unmap(); a.IsValid() && a.Is6() {
					hp := formatHostPort(a.String(), p6)
					if _, ok := seenAddrs[hp]; !ok {
						seenAddrs[hp] = struct{}{}
						pool.selfAddrs = append(pool.selfAddrs, hp)
					}
				}
			}
		}
	}
	if len(pool.entries) == 0 {
		return nil, snap
	}
	return pool, snap
}

func (p *overlayTransportPool) hasAny() bool {
	return p != nil && len(p.entries) > 0
}

func (p *overlayTransportPool) startControlLoops(ctx context.Context, onPacket func(raw []byte, remote *net.UDPAddr, fam string)) {
	if p == nil {
		return
	}
	for _, entry := range p.entries {
		if entry.ds != nil {
			entry.ds.startControlLoops(ctx, onPacket)
		}
	}
}

func (p *overlayTransportPool) localAddrs() []string {
	if p == nil || len(p.selfAddrs) == 0 {
		return nil
	}
	return append([]string(nil), p.selfAddrs...)
}

func (p *overlayTransportPool) close() {
	if p == nil {
		return
	}
	for _, entry := range p.entries {
		if entry.ds != nil {
			entry.ds.close()
		}
	}
	p.entries = nil
	p.selfAddrs = nil
}

func overlayEntryMatchScore(oi OverlayInterface, dst netip.Addr, fam string) int {
	rawIP := net.IP(dst.AsSlice())
	isTestLoopback := dst.IsLoopback() && hasOverlaySnapshotTestHook()
	if !isTestLoopback && !isOverlayCandidateIP(rawIP) {
		return 0
	}
	bestBits := 0
	if addrMatch := dst.Is4(); addrMatch {
		for _, p := range oi.IPv4s {
			m := p.Masked()
			if m.IsValid() && !isDefaultOrHalfSpacePrefix(m) && m.Contains(dst) && m.Bits() > bestBits {
				bestBits = m.Bits()
			}
		}
	} else {
		for _, p := range oi.IPv6s {
			m := p.Masked()
			if m.IsValid() && !isDefaultOrHalfSpacePrefix(m) && m.Contains(dst) && m.Bits() > bestBits {
				bestBits = m.Bits()
			}
		}
	}
	for _, r := range oi.Routes {
		if r.IsDefault || isDefaultOrHalfSpacePrefix(r.Prefix) {
			continue
		}
		m := r.Prefix.Masked()
		if m.IsValid() && m.Contains(dst) && m.Bits() > bestBits {
			bestBits = m.Bits()
		}
	}
	if bestBits > 0 {
		return bestBits
	}
	if fam == "v4" && isCGNATRFC6598(rawIP) {
		for _, p := range oi.IPv4s {
			if isCGNATRFC6598(net.IP(p.Addr().Unmap().AsSlice())) {
				return 10
			}
		}
	}
	if fam == "v6" && isTailscaleULA(rawIP) {
		for _, p := range oi.IPv6s {
			if isTailscaleULA(net.IP(p.Addr().Unmap().AsSlice())) {
				return 48
			}
		}
	}
	return 0
}

func (p *overlayTransportPool) transportForTarget(dst *net.UDPAddr, routeKind string) *dualStackTransport {
	if p == nil || len(p.entries) == 0 || dst == nil || dst.IP == nil || isRelayRoute(routeKind) {
		return nil
	}
	addr, ok := netIPToNetipAddr(dst.IP)
	if !ok || !addr.IsValid() {
		return nil
	}
	fam := addrFamily(dst)

	var bestDS *dualStackTransport
	bestScore := 0
	for _, entry := range p.entries {
		if entry.ds == nil {
			continue
		}
		if tr, _, _ := entry.ds.forFamily(fam); tr == nil {
			continue
		}
		sc := overlayEntryMatchScore(entry.iface, addr, fam)
		if sc > bestScore {
			bestScore = sc
			bestDS = entry.ds
		}
	}
	if bestDS != nil {
		return bestDS
	}
	if isOverlayRoute(routeKind) {
		for _, entry := range p.entries {
			if entry.ds == nil {
				continue
			}
			// Never hijack another isolated desktop virtual-NIC socket (e.g. Easytier-15) for an
			// unmatched target subnet (e.g. Easytier-2); only permit fallback for single Android VPN
			// netHandle bindings or loopback test hooks.
			allowFallback := entry.iface.AndroidNetHandle != 0 || (addr.IsLoopback() && hasOverlaySnapshotTestHook())
			if !allowFallback {
				continue
			}
			if tr, _, _ := entry.ds.forFamily(fam); tr != nil {
				return entry.ds
			}
		}
	}
	return nil
}

func (p *overlayTransportPool) transportsForDiscovery(dst *net.UDPAddr, snap OverlaySnapshot) []*dualStackTransport {
	if p == nil || len(p.entries) == 0 || dst == nil || dst.IP == nil {
		return nil
	}
	if exact := p.transportForTarget(dst, RouteOverlayV4); exact != nil {
		return []*dualStackTransport{exact}
	}
	fam := addrFamily(dst)
	var out []*dualStackTransport
	for _, entry := range p.entries {
		if entry.ds == nil {
			continue
		}
		if tr, _, _ := entry.ds.forFamily(fam); tr != nil {
			out = append(out, entry.ds)
		}
	}
	_ = snap
	return out
}

func selectTransportForTargetWithOverlay(
	primary *dualStackTransport,
	lanDS *dualStackTransport,
	overlayPool *overlayTransportPool,
	dst *net.UDPAddr,
	routeKind string,
	wifiHint AndroidWifiHint,
) *dualStackTransport {
	if !isRelayRoute(routeKind) && overlayPool != nil {
		if ov := overlayPool.transportForTarget(dst, routeKind); ov != nil {
			return ov
		}
	}
	return selectTransportForTarget(primary, lanDS, dst, routeKind, wifiHint)
}

func sendOverlayControlPacketToAddr(
	pool *overlayTransportPool,
	primary *dualStackTransport,
	snap OverlaySnapshot,
	ip netip.Addr,
	port int,
	pkt ControlPacket,
) bool {
	if port <= 0 || port > 65535 || !ip.IsValid() {
		return false
	}
	ua := &net.UDPAddr{IP: net.IP(ip.Unmap().AsSlice()), Port: port}
	sent := false
	if pool != nil {
		for _, ds := range pool.transportsForDiscovery(ua, snap) {
			if ds != nil && ds.writeControl(pkt, ua) == nil {
				sent = true
			}
		}
	}
	if !sent && primary != nil {
		if tr, _, _ := primary.forAddr(ua); tr != nil {
			if primary.writeControl(pkt, ua) == nil {
				sent = true
			}
		}
	}
	return sent
}

func collectCombinedLocalAddrsWithOverlay(primary, companion *dualStackTransport, overlayPool *overlayTransportPool) []string {
	base := collectCombinedLocalDualStackAddrs(primary, companion)
	ov := overlayPool.localAddrs()
	if len(ov) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base)+len(ov))
	out := make([]string, 0, len(base)+len(ov))
	for _, a := range ov {
		if a == "" {
			continue
		}
		if _, ok := seen[a]; !ok {
			seen[a] = struct{}{}
			out = append(out, a)
		}
	}
	for _, a := range base {
		if a == "" {
			continue
		}
		if _, ok := seen[a]; !ok {
			seen[a] = struct{}{}
			out = append(out, a)
		}
	}
	return out
}
