package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	RouteLanV4     = "lan-v4"
	RouteLanV6     = "lan-v6"
	RouteOverlayV4 = "overlay-v4"
	RouteOverlayV6 = "overlay-v6"
	RouteP2PV4     = "p2p-v4"
	RouteP2PV6     = "p2p-v6"
	RouteRelayV4   = "relay-v4"
	RouteRelayV6   = "relay-v6"
	RouteDirectTCP = "direct-tcp"
)

func routeFamily(kind string) string {
	if strings.HasSuffix(kind, "-v6") {
		return "v6"
	}
	return "v4"
}

func routeKey(kind, addr string) string {
	return strings.TrimSpace(kind) + "|" + normalizeAddrOrRaw(addr)
}

func normalizeAddrOrRaw(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if ua, err := net.ResolveUDPAddr("udp", trimmed); err == nil {
		if norm := normalizeUDPAddr(ua); norm != nil {
			return norm.String()
		}
	}
	return trimmed
}

func sameUDPAddrString(a, b string) bool {
	na := normalizeAddrOrRaw(a)
	nb := normalizeAddrOrRaw(b)
	return na != "" && nb != "" && na == nb
}

func isRelayRoute(kind string) bool {
	return strings.HasPrefix(kind, "relay-")
}

func isLanRoute(kind string) bool {
	return strings.HasPrefix(kind, "lan-")
}

func isOverlayRoute(kind string) bool {
	return strings.HasPrefix(kind, "overlay-")
}

func routeDisplayLabel(kind string) string {
	switch kind {
	case RouteLanV4:
		return "LAN v4"
	case RouteLanV6:
		return "LAN v6"
	case RouteOverlayV4:
		return "vLAN v4"
	case RouteOverlayV6:
		return "vLAN v6"
	case RouteP2PV6:
		return "P2P v6"
	case RouteP2PV4:
		return "P2P v4"
	case RouteRelayV6:
		return "Relay v6"
	case RouteRelayV4:
		return "Relay v4"
	default:
		if isRelayRoute(kind) {
			return "Relay"
		}
		if isOverlayRoute(kind) {
			return "vLAN"
		}
		return "UDP P2P"
	}
}

func routeKindBiasMs(kind string) float64 {
	switch kind {
	case RouteLanV4, RouteLanV6:
		return 0.0
	case RouteP2PV6:
		return 0.5
	case RouteP2PV4:
		return 3.0
	case RouteOverlayV6:
		return 4.5
	case RouteOverlayV4:
		return 5.0
	case RouteRelayV6:
		return 28.0
	case RouteRelayV4:
		return 28.5
	default:
		return 6.0
	}
}

func computeRouteScore(rttMs, jitterMs, lossPct float64, kind string) float64 {
	if rttMs < 0 {
		rttMs = 0
	}
	if jitterMs < 0 {
		jitterMs = 0
	}
	if lossPct < 0 {
		lossPct = 0
	}
	return rttMs + 1.5*jitterMs + 15.0*lossPct + routeKindBiasMs(kind)
}

// normalizeUDPAddr converts IPv4-mapped IPv6 addresses (::ffff:a.b.c.d) to canonical
// 4-byte IPv4 addresses and clears zone names on non-link-local IPv6 addresses.
func normalizeUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil || addr.IP == nil {
		return nil
	}
	if na, ok := netip.AddrFromSlice(addr.IP); ok {
		na = na.Unmap()
		if na.Is4() {
			v4 := na.As4()
			return &net.UDPAddr{IP: net.IP(v4[:]), Port: addr.Port}
		}
		v6 := na.As16()
		zone := addr.Zone
		if !na.IsLinkLocalUnicast() && !na.IsLinkLocalMulticast() {
			zone = ""
		}
		return &net.UDPAddr{IP: net.IP(v6[:]), Port: addr.Port, Zone: zone}
	}
	return copyUDPAddr(addr)
}

func addrFamily(addr *net.UDPAddr) string {
	norm := normalizeUDPAddr(addr)
	if norm != nil && norm.IP.To4() == nil && norm.IP.To16() != nil {
		return "v6"
	}
	return "v4"
}

func normalizeIPString(ip net.IP) string {
	if ip == nil {
		return ""
	}
	if na, ok := netip.AddrFromSlice(ip); ok {
		return na.Unmap().String()
	}
	return ip.String()
}

func isGlobalUnicastIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	v16 := ip.To16()
	if v16 == nil {
		return false
	}
	if !v16.IsGlobalUnicast() || v16.IsPrivate() || v16.IsLinkLocalUnicast() || v16.IsMulticast() || v16.IsLoopback() {
		return false
	}
	// Exclude Teredo (2001:0000::/32) and legacy 6to4 (2002::/16) transition tunnels.
	if v16[0] == 0x20 && v16[1] == 0x01 && v16[2] == 0x00 && v16[3] == 0x00 {
		return false
	}
	if v16[0] == 0x20 && v16[1] == 0x02 {
		return false
	}
	return true
}

func isLocalLANOrPrivateIPv4(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && (v4.IsPrivate() || v4.IsLoopback())
}

var (
	localV6PrefixMu    sync.Mutex
	localV6PrefixAt    time.Time
	localV6PrefixCache [][8]byte
)

func collectLocalIPv6Prefixes() [][8]byte {
	localV6PrefixMu.Lock()
	if !localV6PrefixAt.IsZero() && time.Since(localV6PrefixAt) < 5*time.Second {
		cached := append([][8]byte(nil), localV6PrefixCache...)
		localV6PrefixMu.Unlock()
		return cached
	}
	localV6PrefixMu.Unlock()

	seen := make(map[[8]byte]struct{})
	var prefixes [][8]byte
	addIP := func(ip net.IP) {
		if !isGlobalUnicastIPv6(ip) {
			return
		}
		v16 := ip.To16()
		if v16 == nil {
			return
		}
		var p [8]byte
		copy(p[:], v16[:8])
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			prefixes = append(prefixes, p)
		}
	}

	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 || isVirtualInterfaceName(iface.Name) {
				continue
			}
			addrs, aErr := iface.Addrs()
			if aErr != nil {
				continue
			}
			for _, a := range addrs {
				ipNet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				addIP(ipNet.IP)
			}
		}
	}

	for _, raw := range getAndroidWifiHint().LocalIPv6s {
		if ip := net.ParseIP(raw); ip != nil {
			addIP(ip)
		}
	}

	// Android 11+ SELinux may block net.Interfaces(); fall back to a zero-packet UDP route lookup.
	if len(prefixes) == 0 {
		for _, probeTarget := range []string{"[2400:3200::1]:53", "[2402:4e00::]:53"} {
			if c, err := net.Dial("udp6", probeTarget); err == nil {
				if ua, ok := c.LocalAddr().(*net.UDPAddr); ok {
					addIP(ua.IP)
				}
				_ = c.Close()
			}
		}
	}

	localV6PrefixMu.Lock()
	localV6PrefixAt = time.Now()
	localV6PrefixCache = append([][8]byte(nil), prefixes...)
	localV6PrefixMu.Unlock()
	return prefixes
}

func invalidateLocalIPv6PrefixCache() {
	localV6PrefixMu.Lock()
	localV6PrefixAt = time.Time{}
	localV6PrefixCache = nil
	localV6PrefixMu.Unlock()
}

func ipv6HasSame64Prefix(ip net.IP, prefixes [][8]byte) bool {
	if !isGlobalUnicastIPv6(ip) || len(prefixes) == 0 {
		return false
	}
	v16 := ip.To16()
	if v16 == nil {
		return false
	}
	var target [8]byte
	copy(target[:], v16[:8])
	for _, p := range prefixes {
		if p == target {
			return true
		}
	}
	return false
}

func isSameLANIPWithSnapshot(ip net.IP, localV6Prefixes [][8]byte, ovSnap OverlaySnapshot) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		if hasOverlaySnapshotTestHook() && ovSnap.IsOverlayIP(ip) {
			return false
		}
		return true
	}
	if ovSnap.IsOverlayIP(ip) {
		return false
	}
	if na, ok := netip.AddrFromSlice(ip); ok {
		na = na.Unmap()
		if na.Is4() {
			v4 := na.As4()
			v4IP := net.IP(v4[:])
			if v4IP.IsLoopback() || v4IP.IsLinkLocalUnicast() {
				return true
			}
			return v4IP.IsPrivate() && !isVirtualClashOrCGNATRange(v4IP)
		}
		v6 := na.As16()
		v6IP := net.IP(v6[:])
		if v6IP.IsLoopback() || v6IP.IsLinkLocalUnicast() {
			return true
		}
		if v6IP.IsPrivate() && !isTailscaleULA(v6IP) && !isFakeIPRange(v6IP) {
			return true
		}
		return ipv6HasSame64Prefix(v6IP, localV6Prefixes)
	}
	return false
}

func isSameLANIPWithPrefixes(ip net.IP, localV6Prefixes [][8]byte) bool {
	if ip == nil {
		return false
	}
	var ovSnap OverlaySnapshot
	if (!ip.IsLoopback() && !ip.IsLinkLocalUnicast()) || hasOverlaySnapshotTestHook() {
		ovSnap = GetOverlaySnapshot()
	}
	return isSameLANIPWithSnapshot(ip, localV6Prefixes, ovSnap)
}

func isSameLANPeer(peer *net.UDPAddr) bool {
	norm := normalizeUDPAddr(peer)
	if norm == nil {
		return false
	}
	return isSameLANIPWithPrefixes(norm.IP, collectLocalIPv6Prefixes())
}

func classifyDirectCandidateKindWithSnapshot(rawKind string, addr *net.UDPAddr, localV6Prefixes [][8]byte, ovSnap OverlaySnapshot) string {
	norm := normalizeUDPAddr(addr)
	if norm == nil {
		return rawKind
	}
	if isRelayRoute(rawKind) {
		return rawKind
	}
	isAllowedOverlay := isOverlayCandidateIP(norm.IP) || (norm.IP.IsLoopback() && hasOverlaySnapshotTestHook())
	if isOverlayRoute(rawKind) && !isAllowedOverlay {
		rawKind = ""
	}
	if (isOverlayRoute(rawKind) && isAllowedOverlay) || isCGNATRFC6598(norm.IP) || isTailscaleULA(norm.IP) {
		if addrFamily(norm) == "v6" {
			return RouteOverlayV6
		}
		return RouteOverlayV4
	}
	if (!norm.IP.IsLoopback() || hasOverlaySnapshotTestHook()) && !norm.IP.IsLinkLocalUnicast() && ovSnap.IsOverlayIP(norm.IP) {
		if addrFamily(norm) == "v6" {
			return RouteOverlayV6
		}
		return RouteOverlayV4
	}
	if addrFamily(norm) == "v6" {
		if isSameLANIPWithSnapshot(norm.IP, localV6Prefixes, ovSnap) {
			return RouteLanV6
		}
		return RouteP2PV6
	}
	if isSameLANIPWithSnapshot(norm.IP, localV6Prefixes, ovSnap) {
		return RouteLanV4
	}
	if rawKind != "" {
		return rawKind
	}
	return RouteP2PV4
}

func classifyDirectCandidateKindWithPrefixes(rawKind string, addr *net.UDPAddr, localV6Prefixes [][8]byte) string {
	norm := normalizeUDPAddr(addr)
	if norm == nil {
		return rawKind
	}
	if isRelayRoute(rawKind) {
		return rawKind
	}
	var ovSnap OverlaySnapshot
	if (!norm.IP.IsLoopback() && !norm.IP.IsLinkLocalUnicast()) || hasOverlaySnapshotTestHook() {
		ovSnap = GetOverlaySnapshot()
	}
	return classifyDirectCandidateKindWithSnapshot(rawKind, norm, localV6Prefixes, ovSnap)
}

func classifyDirectCandidateKind(rawKind string, addr *net.UDPAddr) string {
	return classifyDirectCandidateKindWithPrefixes(rawKind, addr, collectLocalIPv6Prefixes())
}

func sameUDPAddr(a, b *net.UDPAddr) bool {
	na := normalizeUDPAddr(a)
	nb := normalizeUDPAddr(b)
	if na == nil || nb == nil {
		return false
	}
	return na.Port == nb.Port && na.IP.Equal(nb.IP)
}

func classifyObservedDirectKindWithSnapshot(addr *net.UDPAddr, localV6Prefixes [][8]byte, ovSnap OverlaySnapshot) string {
	norm := normalizeUDPAddr(addr)
	if norm == nil {
		return RouteP2PV4
	}
	fallback := RouteP2PV4
	if addrFamily(norm) == "v6" {
		fallback = RouteP2PV6
	} else if isLocalLANOrPrivateIPv4(norm.IP) {
		fallback = RouteLanV4
	}
	return classifyDirectCandidateKindWithSnapshot(fallback, norm, localV6Prefixes, ovSnap)
}

func classifyObservedDirectKind(addr *net.UDPAddr, localV6Prefixes [][8]byte) string {
	norm := normalizeUDPAddr(addr)
	if norm == nil {
		return RouteP2PV4
	}
	fallback := RouteP2PV4
	if addrFamily(norm) == "v6" {
		fallback = RouteP2PV6
	} else if isLocalLANOrPrivateIPv4(norm.IP) {
		fallback = RouteLanV4
	}
	return classifyDirectCandidateKindWithPrefixes(fallback, norm, localV6Prefixes)
}

func formatHostPort(host string, port int) string {
	trimmed := strings.TrimSpace(host)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	if trimmed == "" {
		return ""
	}
	return net.JoinHostPort(trimmed, strconv.Itoa(port))
}

func splitServerSpecs(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';'
	})
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		clean := strings.TrimSpace(p)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func splitHostPortOrIP(raw string, defPort int) (string, int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", defPort
	}
	if h, p, err := net.SplitHostPort(trimmed); err == nil {
		cleanH := strings.Trim(strings.TrimSpace(h), "[]")
		if pn, pErr := strconv.Atoi(strings.TrimSpace(p)); pErr == nil && pn > 0 && pn <= 65535 {
			return cleanH, pn
		}
		return cleanH, defPort
	}
	bare := strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
	if ip := net.ParseIP(bare); ip != nil {
		return normalizeIPString(ip), defPort
	}
	return bare, defPort
}

type serverDNSCacheEntry struct {
	ips       []net.IP
	expiresAt time.Time
}

const serverDNSCacheTTL = 3 * time.Minute

var (
	serverDNSCacheMu sync.Mutex
	serverDNSCache   = make(map[string]serverDNSCacheEntry)
)

// InvalidateServerDNSCache clears cached dual-stack node hostname resolutions (e.g. after network change).
func InvalidateServerDNSCache() {
	serverDNSCacheMu.Lock()
	clear(serverDNSCache)
	serverDNSCacheMu.Unlock()
}

func cloneIPSlice(src []net.IP) []net.IP {
	if len(src) == 0 {
		return nil
	}
	out := make([]net.IP, len(src))
	for i, ip := range src {
		if ip == nil {
			continue
		}
		cp := make(net.IP, len(ip))
		copy(cp, ip)
		out[i] = cp
	}
	return out
}

var dnsLookupDualStackFn = lookupDualStackIPsDefault

func lookupDualStackIPsDefault(ctx context.Context, host string) ([]net.IP, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cacheKey := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if cacheKey != "" {
		now := time.Now()
		serverDNSCacheMu.Lock()
		if ent, ok := serverDNSCache[cacheKey]; ok && len(ent.ips) > 0 && now.Before(ent.expiresAt) {
			cloned := cloneIPSlice(ent.ips)
			serverDNSCacheMu.Unlock()
			return cloned, nil
		}
		serverDNSCacheMu.Unlock()
	}
	type res struct {
		ips []net.IP
		err error
	}
	ch4 := make(chan res, 1)
	ch6 := make(chan res, 1)
	go func() {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupIP(c, "ip4", host)
		ch4 <- res{ips: ips, err: err}
	}()
	go func() {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupIP(c, "ip6", host)
		ch6 <- res{ips: ips, err: err}
	}()
	r4 := <-ch4
	r6 := <-ch6

	var combined []net.IP
	var fakeFallback []net.IP
	seen := make(map[string]struct{})
	seenFake := make(map[string]struct{})
	hasRealV4 := false
	sawFakeV4 := false
	add := func(ip net.IP) {
		norm := normalizeIPString(ip)
		if norm == "" {
			return
		}
		if isFakeIPRange(ip) {
			if ip.To4() != nil {
				sawFakeV4 = true
			}
			if _, ok := seenFake[norm]; !ok {
				seenFake[norm] = struct{}{}
				fakeFallback = append(fakeFallback, ip)
			}
			return
		}
		if ip.To4() != nil {
			hasRealV4 = true
		}
		if _, ok := seen[norm]; ok {
			return
		}
		seen[norm] = struct{}{}
		combined = append(combined, ip)
	}
	for _, ip := range r4.ips {
		add(ip)
	}
	for _, ip := range r6.ips {
		add(ip)
	}
	if sawFakeV4 && !hasRealV4 && ctx.Err() == nil {
		// System DNS returned a TUN Fake-IP (e.g. Clash/FlClash 28.0.0.0/8 or 198.18.0.0/15).
		// Because physical-NIC-bound UDP sockets bypass the TUN device, bypass Fake-IP via direct DNS.
		dnsCtx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
		directV4s := resolveIPv4ViaDirectDNS(dnsCtx, "auto", host)
		cancel()
		for _, ip := range directV4s {
			add(ip)
		}
	}
	if len(combined) > 0 {
		if cacheKey != "" {
			storeServerDNSCache(cacheKey, combined)
		}
		return combined, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Fallback to unified "ip" query in case OS stub resolver forbids explicit ip4/ip6 hints.
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if ips, err := net.DefaultResolver.LookupIP(c, "ip", host); err == nil && len(ips) > 0 {
		for _, ip := range ips {
			add(ip)
		}
		if sawFakeV4 && !hasRealV4 && ctx.Err() == nil {
			dnsCtx, dCancel := context.WithTimeout(ctx, 900*time.Millisecond)
			directV4s := resolveIPv4ViaDirectDNS(dnsCtx, "auto", host)
			dCancel()
			for _, ip := range directV4s {
				add(ip)
			}
		}
		if cacheKey != "" && len(combined) > 0 {
			storeServerDNSCache(cacheKey, combined)
		}
		if len(combined) > 0 {
			return combined, nil
		}
	}
	if len(fakeFallback) > 0 {
		return fakeFallback, nil
	}
	if r4.err != nil {
		return nil, r4.err
	}
	return nil, r6.err
}

func storeServerDNSCache(cacheKey string, ips []net.IP) {
	now := time.Now()
	serverDNSCacheMu.Lock()
	if len(serverDNSCache) >= 128 {
		for k, ent := range serverDNSCache {
			if !now.Before(ent.expiresAt) {
				delete(serverDNSCache, k)
			}
		}
		if len(serverDNSCache) >= 128 {
			for k := range serverDNSCache {
				delete(serverDNSCache, k)
				break
			}
		}
	}
	serverDNSCache[cacheKey] = serverDNSCacheEntry{
		ips:       cloneIPSlice(ips),
		expiresAt: now.Add(serverDNSCacheTTL),
	}
	serverDNSCacheMu.Unlock()
}

func normalizeServerSpec(raw string, defPort int) string {
	h, p := splitHostPortOrIP(raw, defPort)
	if h == "" {
		return ""
	}
	return formatHostPort(h, p)
}

// MergeServerAddrStrings 合并多个服务器入口列表并按规范格式去重（支持域名、IPv4 与 [IPv6]:port）。
func MergeServerAddrStrings(primary string, extra []string, defPort int) string {
	return mergeServerAddrStrings(primary, extra, defPort)
}

func mergeServerAddrStrings(primary string, extra []string, defPort int) string {
	seen := make(map[string]struct{})
	var specs []string
	add := func(s string) {
		norm := normalizeServerSpec(s, defPort)
		if norm == "" {
			return
		}
		if _, ok := seen[norm]; ok {
			return
		}
		seen[norm] = struct{}{}
		specs = append(specs, norm)
	}
	for _, s := range splitServerSpecs(primary) {
		add(s)
	}
	for _, s := range extra {
		for _, sub := range splitServerSpecs(s) {
			add(sub)
		}
	}
	return strings.Join(specs, ",")
}

// MergeJNIServerAddr 将单地址或逗号/分号分隔的多入口服务器配置规范化为标准的 host:port / [ipv6]:port 列表。
func MergeJNIServerAddr(serverHost string, port int) string {
	if port <= 0 || port > 65535 {
		port = 34880
	}
	return mergeServerAddrStrings(serverHost, nil, port)
}

// NormalizeRelayServerEntries splits multi-address specs per item, normalizes host:port,
// deduplicates entries by canonical Addr (keeping the first seen token), and clears runtime-only flags.
func NormalizeRelayServerEntries(entries []RelayServerEntry, defPort int) []RelayServerEntry {
	if defPort <= 0 || defPort > 65535 {
		defPort = 34880
	}
	if len(entries) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(entries))
	out := make([]RelayServerEntry, 0, len(entries))
	for _, e := range entries {
		name := strings.TrimSpace(e.Name)
		tok := e.Token
		if strings.TrimSpace(tok) == "" {
			tok = ""
		}
		for _, spec := range splitServerSpecs(e.Addr) {
			norm := normalizeServerSpec(spec, defPort)
			if norm == "" {
				continue
			}
			if _, ok := seen[norm]; ok {
				continue
			}
			seen[norm] = struct{}{}
			out = append(out, RelayServerEntry{
				Name:      name,
				Addr:      norm,
				Token:     tok,
				PresetKey: strings.TrimSpace(e.PresetKey),
				P2POnly:   e.P2POnly,
			})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// RelayServerAddrsString joins normalized RelayServerEntry addresses into a comma-separated ServerAddr string.
func RelayServerAddrsString(entries []RelayServerEntry, defPort int) string {
	norm := NormalizeRelayServerEntries(entries, defPort)
	if len(norm) == 0 {
		return ""
	}
	addrs := make([]string, len(norm))
	for i, e := range norm {
		addrs[i] = e.Addr
	}
	return strings.Join(addrs, ",")
}

func uniformRelayServerToken(entries []RelayServerEntry) (string, bool) {
	if len(entries) == 0 {
		return "", false
	}
	first := entries[0].Token
	for _, e := range entries[1:] {
		if e.Token != first {
			return "", false
		}
	}
	return first, true
}

// ResolveEffectiveRelayEntries returns per-server entries when explicit entries are present
// (keeping empty tokens unauthenticated without room-token fallback), or builds legacy uniform
// entries from fallbackAddr + fallbackServerToken (falling back to fallbackRoomToken for legacy configs).
func ResolveEffectiveRelayEntries(
	entries []RelayServerEntry,
	fallbackAddr string,
	fallbackServerToken string,
	fallbackRoomToken string,
	defPort int,
) []RelayServerEntry {
	if norm := NormalizeRelayServerEntries(entries, defPort); len(norm) > 0 {
		return norm
	}
	if defPort <= 0 || defPort > 65535 {
		defPort = 34880
	}
	if strings.TrimSpace(fallbackAddr) == "" {
		return nil
	}
	sec := fallbackServerToken
	if sec == "" {
		sec = fallbackRoomToken
	}
	var out []RelayServerEntry
	seen := make(map[string]struct{})
	for _, spec := range splitServerSpecs(fallbackAddr) {
		norm := normalizeServerSpec(spec, defPort)
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, RelayServerEntry{
			Addr:  norm,
			Token: sec,
		})
	}
	return out
}

// MergeDiscoveredRelayEntries appends newly discovered sibling relay addresses to existing entries,
// inheriting inheritedToken only for addresses not already configured.
func MergeDiscoveredRelayEntries(existing []RelayServerEntry, extraAddrs []string, inheritedToken string, defPort int) []RelayServerEntry {
	norm := NormalizeRelayServerEntries(existing, defPort)
	if len(extraAddrs) == 0 {
		return norm
	}
	if defPort <= 0 || defPort > 65535 {
		defPort = 34880
	}
	seen := make(map[string]struct{}, len(norm))
	for _, e := range norm {
		seen[e.Addr] = struct{}{}
	}
	out := append([]RelayServerEntry(nil), norm...)
	tok := inheritedToken
	if strings.TrimSpace(tok) == "" {
		tok = ""
	}
	for _, raw := range extraAddrs {
		for _, spec := range splitServerSpecs(raw) {
			addr := normalizeServerSpec(spec, defPort)
			if addr == "" {
				continue
			}
			if _, ok := seen[addr]; ok {
				continue
			}
			seen[addr] = struct{}{}
			out = append(out, RelayServerEntry{
				Addr:  addr,
				Token: tok,
			})
		}
	}
	return out
}

func signServerControlPacket(pkt *ControlPacket, secret string) {
	if pkt == nil {
		return
	}
	if secret != "" {
		SignControlPacket(pkt, "ldq-server", secret)
		return
	}
	if pkt.Timestamp == 0 {
		pkt.Timestamp = time.Now().UnixMilli()
	}
	if pkt.Nonce == "" {
		pkt.Nonce = NewNonceHex()
	}
	pkt.Sig = ""
}

func resolveServerEndpoints(serverAddrList string, defPort int) (v4 []*net.UDPAddr, v6 []*net.UDPAddr, err error) {
	v4, v6, _, err = resolveServerEndpointsDetailed(context.Background(), serverAddrList, defPort)
	return v4, v6, err
}

func resolveServerEndpointsDetailed(ctx context.Context, serverAddrList string, defPort int) (v4 []*net.UDPAddr, v6 []*net.UDPAddr, domainResolvedIPs map[string]bool, err error) {
	v4, v6, domainResolvedIPs, _, err = resolveServerEndpointsOrdered(ctx, serverAddrList, defPort)
	return v4, v6, domainResolvedIPs, err
}

func resolveServerEndpointsOrdered(ctx context.Context, serverAddrList string, defPort int) (v4 []*net.UDPAddr, v6 []*net.UDPAddr, domainResolvedIPs map[string]bool, addrOrder map[string]int, err error) {
	specs := splitServerSpecs(serverAddrList)
	if len(specs) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("empty server address")
	}
	entries := make([]RelayServerEntry, len(specs))
	for i, spec := range specs {
		entries[i] = RelayServerEntry{Addr: spec}
	}
	v4, v6, domainResolvedIPs, addrOrder, _, err = resolveRelayServerEndpointsOrdered(ctx, entries, defPort)
	return v4, v6, domainResolvedIPs, addrOrder, err
}

type resolvedRelayEndpoints struct {
	v4                []*net.UDPAddr
	v6                []*net.UDPAddr
	domainResolvedIPs map[string]bool
	addrOrder         map[string]int
	secretsByAddr     map[string]string
	namesByAddr       map[string]string
	p2pOnlyByAddr     map[string]bool
	siblingAddrs      map[string][]string
}

func resolveRelayServerEndpointsOrdered(
	ctx context.Context,
	entries []RelayServerEntry,
	defPort int,
) (v4 []*net.UDPAddr, v6 []*net.UDPAddr, domainResolvedIPs map[string]bool, addrOrder map[string]int, secretsByAddr map[string]string, err error) {
	res, err := resolveRelayServerEndpointsWithMeta(ctx, entries, defPort)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	return res.v4, res.v6, res.domainResolvedIPs, res.addrOrder, res.secretsByAddr, nil
}

func resolveRelayServerEndpointsWithMeta(
	ctx context.Context,
	entries []RelayServerEntry,
	defPort int,
) (resolvedRelayEndpoints, error) {
	normEntries := NormalizeRelayServerEntries(entries, defPort)
	if len(normEntries) == 0 {
		return resolvedRelayEndpoints{}, fmt.Errorf("empty server address")
	}

	type specResult struct {
		addrs     []*net.UDPAddr
		name      string
		secret    string
		p2pOnly   bool
		fromDNS   bool
		lookupErr error
	}
	results := make([]specResult, len(normEntries))
	var wg sync.WaitGroup
	for i, entry := range normEntries {
		i, entry := i, entry
		results[i].name = strings.TrimSpace(entry.Name)
		results[i].secret = entry.Token
		results[i].p2pOnly = entry.P2POnly
		wg.Add(1)
		go func() {
			defer wg.Done()
			host, port := splitHostPortOrIP(entry.Addr, defPort)
			if host == "" {
				return
			}
			if ip := net.ParseIP(host); ip != nil {
				if norm := normalizeUDPAddr(&net.UDPAddr{IP: ip, Port: port}); norm != nil {
					results[i].addrs = []*net.UDPAddr{norm}
				}
				return
			}
			ips, lErr := dnsLookupDualStackFn(ctx, host)
			if lErr != nil {
				results[i].lookupErr = lErr
				return
			}
			results[i].fromDNS = true
			for _, ip := range ips {
				if norm := normalizeUDPAddr(&net.UDPAddr{IP: ip, Port: port}); norm != nil {
					results[i].addrs = append(results[i].addrs, norm)
				}
			}
		}()
	}
	wg.Wait()

	var v4, v6 []*net.UDPAddr
	seen4 := make(map[string]struct{})
	seen6 := make(map[string]struct{})
	domainResolvedIPs := make(map[string]bool)
	addrOrder := make(map[string]int)
	secretsByAddr := make(map[string]string)
	namesByAddr := make(map[string]string)
	p2pOnlyByAddr := make(map[string]bool)
	nonP2POnlyAddrs := make(map[string]bool)
	siblingAddrs := make(map[string][]string)
	siblingSeen := make(map[string]map[string]bool)
	var lastErr error
	for specIdx, r := range results {
		if r.lookupErr != nil {
			lastErr = r.lookupErr
		}
		var specKeys []string
		specKeySeen := make(map[string]bool, len(r.addrs))
		for _, norm := range r.addrs {
			key := norm.String()
			if !specKeySeen[key] {
				specKeySeen[key] = true
				specKeys = append(specKeys, key)
			}
			if _, ok := addrOrder[key]; !ok {
				addrOrder[key] = specIdx
			}
			if _, ok := secretsByAddr[key]; !ok {
				secretsByAddr[key] = r.secret
			}
			if r.name != "" {
				if _, ok := namesByAddr[key]; !ok {
					namesByAddr[key] = r.name
				}
			}
			if r.p2pOnly {
				if !nonP2POnlyAddrs[key] {
					p2pOnlyByAddr[key] = true
				}
			} else {
				nonP2POnlyAddrs[key] = true
				delete(p2pOnlyByAddr, key)
			}
			if r.fromDNS {
				domainResolvedIPs[key] = true
			}
			if norm.IP.To4() != nil {
				if _, ok := seen4[key]; ok {
					continue
				}
				seen4[key] = struct{}{}
				v4 = append(v4, norm)
			} else if norm.IP.To16() != nil {
				if _, ok := seen6[key]; ok {
					continue
				}
				seen6[key] = struct{}{}
				v6 = append(v6, norm)
			}
		}
		if len(specKeys) > 1 {
			for _, a := range specKeys {
				seenForA := siblingSeen[a]
				if seenForA == nil {
					seenForA = make(map[string]bool, len(specKeys)-1)
					siblingSeen[a] = seenForA
				}
				for _, b := range specKeys {
					if a == b || seenForA[b] {
						continue
					}
					seenForA[b] = true
					siblingAddrs[a] = append(siblingAddrs[a], b)
				}
			}
		}
	}

	if len(v4) == 0 && len(v6) == 0 {
		summary := RelayServerAddrsString(normEntries, defPort)
		if lastErr != nil {
			return resolvedRelayEndpoints{}, fmt.Errorf("resolve server %q: %w", summary, lastErr)
		}
		return resolvedRelayEndpoints{}, fmt.Errorf("no IPv4 or IPv6 endpoints resolved for %q", summary)
	}
	return resolvedRelayEndpoints{
		v4:                v4,
		v6:                v6,
		domainResolvedIPs: domainResolvedIPs,
		addrOrder:         addrOrder,
		secretsByAddr:     secretsByAddr,
		namesByAddr:       namesByAddr,
		p2pOnlyByAddr:     p2pOnlyByAddr,
		siblingAddrs:      siblingAddrs,
	}, nil
}

// sortRouteQualityMetrics orders candidate telemetry metrics into a fixed display order:
// direct/P2P routes first (IPv4 before IPv6), followed by relay routes in configured fill order
// (falling back to IPv4 before IPv6 when multiple endpoints share the same relay entry).
func sortRouteQualityMetrics(candStats []RouteQualityMetric, relayOrder map[string]int) {
	if len(candStats) <= 1 {
		return
	}
	lookupRelayOrder := func(rawAddr string) (int, bool) {
		if len(relayOrder) == 0 {
			return 0, false
		}
		if ord, ok := relayOrder[rawAddr]; ok {
			return ord, true
		}
		norm := normalizeAddrOrRaw(rawAddr)
		ord, ok := relayOrder[norm]
		return ord, ok
	}
	sort.SliceStable(candStats, func(i, j int) bool {
		a, b := candStats[i], candStats[j]
		aRelay := isRelayRoute(a.Kind)
		bRelay := isRelayRoute(b.Kind)
		if aRelay != bRelay {
			return !aRelay
		}
		if aRelay {
			ordA, okA := lookupRelayOrder(a.Addr)
			ordB, okB := lookupRelayOrder(b.Addr)
			if okA != okB {
				return okA
			}
			if okA && ordA != ordB {
				return ordA < ordB
			}
			aV6 := routeFamily(a.Kind) == "v6"
			bV6 := routeFamily(b.Kind) == "v6"
			if aV6 != bV6 {
				return !aV6
			}
			if a.Kind != b.Kind {
				return a.Kind < b.Kind
			}
			return normalizeAddrOrRaw(a.Addr) < normalizeAddrOrRaw(b.Addr)
		}
		aV6 := routeFamily(a.Kind) == "v6"
		bV6 := routeFamily(b.Kind) == "v6"
		if aV6 != bV6 {
			return !aV6
		}
		aLan := isLanRoute(a.Kind)
		bLan := isLanRoute(b.Kind)
		if aLan != bLan {
			return aLan
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return normalizeAddrOrRaw(a.Addr) < normalizeAddrOrRaw(b.Addr)
	})
}

func routeStatHostKey(rawAddr string) string {
	norm := normalizeAddrOrRaw(rawAddr)
	if norm == "" {
		return ""
	}
	host := norm
	if h, _, err := net.SplitHostPort(norm); err == nil {
		host = h
	} else if strings.HasPrefix(norm, "[") && strings.HasSuffix(norm, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(norm, "["), "]")
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil {
		return addr.Unmap().String()
	}
	return strings.ToLower(strings.TrimSpace(host))
}

func routeMetricOutranksForDisplay(cand, best RouteQualityMetric, activeRouteKey string) bool {
	if activeRouteKey != "" {
		candActive := routeKey(cand.Kind, cand.Addr) == activeRouteKey
		bestActive := routeKey(best.Kind, best.Addr) == activeRouteKey
		if candActive != bestActive {
			return candActive
		}
	}
	if cand.Reachable != best.Reachable {
		return cand.Reachable
	}
	if cand.Reachable {
		candHasScore := cand.Score > 0
		bestHasScore := best.Score > 0
		if candHasScore != bestHasScore {
			return candHasScore
		}
		if candHasScore && cand.Score != best.Score {
			return cand.Score < best.Score
		}
		candHasRtt := cand.RttMs > 0
		bestHasRtt := best.RttMs > 0
		if candHasRtt != bestHasRtt {
			return candHasRtt
		}
		if candHasRtt && cand.RttMs != best.RttMs {
			return cand.RttMs < best.RttMs
		}
		if cand.LossPct != best.LossPct {
			return cand.LossPct < best.LossPct
		}
	}
	return normalizeAddrOrRaw(cand.Addr) < normalizeAddrOrRaw(best.Addr)
}

// dedupeCandidateStatsForDisplay collapses multiple ports sharing the same non-relay IP
// (e.g. multiple NAT-mapped P2P candidates for one peer IP) into at most one entry,
// preferring active, then reachable, then lowest score/RTT.
func dedupeCandidateStatsForDisplay(candStats []RouteQualityMetric, activeRouteKey string) []RouteQualityMetric {
	if len(candStats) <= 1 {
		return candStats
	}
	out := make([]RouteQualityMetric, 0, len(candStats))
	indexByKey := make(map[string]int, len(candStats))
	for _, c := range candStats {
		if isRelayRoute(c.Kind) {
			out = append(out, c)
			continue
		}
		hostKey := routeStatHostKey(c.Addr)
		if hostKey == "" {
			out = append(out, c)
			continue
		}
		dedupeKey := strings.ToLower(strings.TrimSpace(c.Kind)) + "|" + hostKey
		if idx, exists := indexByKey[dedupeKey]; exists {
			if routeMetricOutranksForDisplay(c, out[idx], activeRouteKey) {
				out[idx] = c
			}
			continue
		}
		indexByKey[dedupeKey] = len(out)
		out = append(out, c)
	}
	return out
}

func dedupeCandidates(cands []CandidateEndpoint) []CandidateEndpoint {
	if len(cands) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(cands))
	out := make([]CandidateEndpoint, 0, len(cands))
	for _, c := range cands {
		cleanAddr := strings.TrimSpace(c.Addr)
		cleanKind := strings.TrimSpace(c.Kind)
		if cleanAddr == "" || cleanKind == "" {
			continue
		}
		key := cleanKind + "|" + cleanAddr
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, CandidateEndpoint{Kind: cleanKind, Addr: cleanAddr})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return routeKindBiasMs(out[i].Kind) < routeKindBiasMs(out[j].Kind)
	})
	return out
}

type dualStackTransport struct {
	mu      sync.RWMutex
	closed  bool
	conn4   *net.UDPConn
	mux4    *mediaMuxPacketConn
	tr4     *quic.Transport
	boundV4 string

	conn6   *net.UDPConn
	mux6    *mediaMuxPacketConn
	tr6     *quic.Transport
	boundV6 string
}

type familyTransportSlot struct {
	fam        string
	conn       *net.UDPConn
	mux        *mediaMuxPacketConn
	tr         *quic.Transport
	bound      string
	cancel     context.CancelFunc
	stopListen func()
}

func (s *familyTransportSlot) port() int {
	if s == nil || s.conn == nil {
		return 0
	}
	if ua, ok := s.conn.LocalAddr().(*net.UDPAddr); ok {
		return ua.Port
	}
	return 0
}

func (s *familyTransportSlot) writeRaw(raw []byte, dst *net.UDPAddr) error {
	if s == nil || dst == nil || s.tr == nil || len(raw) == 0 {
		return net.ErrClosed
	}
	_, err := s.tr.WriteTo(raw, dst)
	return err
}

func (s *familyTransportSlot) writeControl(pkt ControlPacket, dst *net.UDPAddr) error {
	if s == nil || dst == nil || s.tr == nil {
		return net.ErrClosed
	}
	raw, err := encodeControlPacket(pkt)
	if err != nil {
		return err
	}
	_, err = s.tr.WriteTo(raw, dst)
	return err
}

func (s *familyTransportSlot) start(
	parentCtx context.Context,
	tlsCfg *tls.Config,
	qCfg *quic.Config,
	onPacket func(raw []byte, remote *net.UDPAddr, fam string),
	onConn func(conn *quic.Conn, mux *mediaMuxPacketConn, fam string),
) error {
	var muxHandler func(raw []byte, remote *net.UDPAddr, fam string, relaySlot uint32)
	if onPacket != nil {
		muxHandler = func(raw []byte, remote *net.UDPAddr, fam string, _ uint32) {
			onPacket(raw, remote, fam)
		}
	}
	return s.startWithMux(parentCtx, tlsCfg, qCfg, muxHandler, onConn)
}

func (s *familyTransportSlot) startWithMux(
	parentCtx context.Context,
	tlsCfg *tls.Config,
	qCfg *quic.Config,
	onPacket func(raw []byte, remote *net.UDPAddr, fam string, relaySlot uint32),
	onConn func(conn *quic.Conn, mux *mediaMuxPacketConn, fam string),
) error {
	if s == nil {
		return nil
	}
	slotCtx, cancel := context.WithCancel(parentCtx)
	stopListen, err := listenAndServeQUICSlot(slotCtx, s.tr, s.mux, s.fam, tlsCfg, qCfg, onConn)
	if err != nil {
		cancel()
		return err
	}
	s.cancel = cancel
	s.stopListen = stopListen
	startControlLoopSlotWithMux(slotCtx, s.tr, s.mux, s.fam, onPacket)
	return nil
}

func (s *familyTransportSlot) close() {
	if s == nil {
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
	if s.stopListen != nil {
		s.stopListen()
	}
	if s.tr != nil {
		_ = s.tr.Close()
	}
	if s.mux != nil {
		_ = s.mux.Close()
	} else if s.conn != nil {
		_ = s.conn.Close()
	}
}

func newFamilyTransportSlot(fam, bindIP string) (*familyTransportSlot, error) {
	wantV4 := fam == "v4"
	wantV6 := fam == "v6"
	c4, c6, b4, b6, err := listenDualStackWithBind(bindIP, wantV4, wantV6)
	if err != nil {
		return nil, err
	}
	var conn *net.UDPConn
	var bound string
	if wantV4 {
		conn = c4
		bound = b4
		if c6 != nil {
			_ = c6.Close()
		}
	} else {
		conn = c6
		bound = b6
		if c4 != nil {
			_ = c4.Close()
		}
	}
	if conn == nil {
		return nil, fmt.Errorf("no %s UDP socket bound for %q", fam, bindIP)
	}
	mux := newMediaMuxPacketConn(conn)
	tr := &quic.Transport{Conn: mux}
	return &familyTransportSlot{
		fam:   fam,
		conn:  conn,
		mux:   mux,
		tr:    tr,
		bound: bound,
	}, nil
}

func buildDualStackSnapshot(s4, s6 *familyTransportSlot) *dualStackTransport {
	dt := &dualStackTransport{}
	if s4 != nil {
		dt.conn4 = s4.conn
		dt.mux4 = s4.mux
		dt.tr4 = s4.tr
		dt.boundV4 = s4.bound
	}
	if s6 != nil {
		dt.conn6 = s6.conn
		dt.mux6 = s6.mux
		dt.tr6 = s6.tr
		dt.boundV6 = s6.bound
	}
	return dt
}

func newDualStackTransport(bindIP string, wantV4, wantV6 bool) (*dualStackTransport, error) {
	return newDualStackTransportWithPreferredPorts(bindIP, wantV4, wantV6, 0, 0, 0)
}

func newDualStackTransportWithNetHandle(bindIP string, wantV4, wantV6 bool, netHandle uint64) (*dualStackTransport, error) {
	return newDualStackTransportWithPreferredPorts(bindIP, wantV4, wantV6, 0, 0, netHandle)
}

func newDualStackTransportWithPreferredPorts(bindIP string, wantV4, wantV6 bool, prefV4, prefV6 int, netHandle uint64) (*dualStackTransport, error) {
	conn4, conn6, boundV4, boundV6, err := listenDualStackWithPreferredPorts(bindIP, wantV4, wantV6, prefV4, prefV6)
	if err != nil {
		return nil, err
	}
	if netHandle != 0 && strings.TrimSpace(bindIP) != "127.0.0.1" {
		var firstBindErr error
		if conn4 != nil {
			if err4 := bindUDPConnToAndroidNetwork(conn4, netHandle); err4 != nil {
				firstBindErr = err4
				_ = conn4.Close()
				conn4 = nil
				boundV4 = ""
			}
		}
		if conn6 != nil {
			if err6 := bindUDPConnToAndroidNetwork(conn6, netHandle); err6 != nil {
				if firstBindErr == nil {
					firstBindErr = err6
				}
				_ = conn6.Close()
				conn6 = nil
				boundV6 = ""
			}
		}
		if conn4 == nil && conn6 == nil {
			return nil, fmt.Errorf("bind udp transport to android network %d: %w", netHandle, firstBindErr)
		}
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
	return dt, nil
}

// newDualStackTransportFromV4Conn wraps a single already-bound UDPv4 socket (such as a
// NAT-punched socket returned by aggressive punching) without replacing the caller's primary socket.
func newDualStackTransportFromV4Conn(conn *net.UDPConn) *dualStackTransport {
	if conn == nil {
		return nil
	}
	boundV4 := ""
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil && !ua.IP.IsUnspecified() && !ua.IP.IsLoopback() {
		boundV4 = normalizeIPString(ua.IP)
	}
	dt := &dualStackTransport{
		conn4:   conn,
		boundV4: boundV4,
	}
	dt.mux4 = newMediaMuxPacketConn(conn)
	dt.tr4 = &quic.Transport{Conn: dt.mux4}
	return dt
}

type androidWifiBindWarnState struct {
	mu      sync.Mutex
	errKeys map[uint64]string
}

var defaultAndroidWifiBindWarn = &androidWifiBindWarnState{
	errKeys: make(map[uint64]string),
}

func androidWifiBindErrKey(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, syscall.EPERM) {
		return "eperm"
	}
	return err.Error()
}

func (s *androidWifiBindWarnState) shouldLog(handle uint64, err error) bool {
	if s == nil || handle == 0 || err == nil {
		return false
	}
	key := androidWifiBindErrKey(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.errKeys == nil {
		s.errKeys = make(map[uint64]string)
	}
	if s.errKeys[handle] == key {
		return false
	}
	if len(s.errKeys) >= 32 {
		clear(s.errKeys)
	}
	s.errKeys[handle] = key
	return true
}

func (s *androidWifiBindWarnState) clear(handle uint64) {
	if s == nil || handle == 0 {
		return
	}
	s.mu.Lock()
	delete(s.errKeys, handle)
	s.mu.Unlock()
}

func newAndroidWifiCompanionTransport(bindIP string, wantV4, wantV6 bool) (*dualStackTransport, AndroidWifiHint) {
	return newAndroidWifiCompanionTransportWithBinder(
		bindIP,
		wantV4,
		wantV6,
		getAndroidWifiHint,
		newDualStackTransportWithNetHandle,
		defaultAndroidWifiBindWarn,
		log.Printf,
	)
}

func newAndroidWifiCompanionTransportWithBinder(
	bindIP string,
	wantV4, wantV6 bool,
	hintProvider func() AndroidWifiHint,
	binder func(bindIP string, wantV4, wantV6 bool, netHandle uint64) (*dualStackTransport, error),
	warnState *androidWifiBindWarnState,
	logf func(string, ...any),
) (*dualStackTransport, AndroidWifiHint) {
	if hintProvider == nil || binder == nil {
		return nil, AndroidWifiHint{}
	}
	hint := hintProvider()
	if hint.NetworkHandle == 0 || strings.TrimSpace(bindIP) == "127.0.0.1" {
		return nil, AndroidWifiHint{}
	}
	dt, err := binder(bindIP, wantV4, wantV6, hint.NetworkHandle)
	if err != nil {
		if logf != nil && (warnState == nil || warnState.shouldLog(hint.NetworkHandle, err)) {
			logf("[net] ⚠️ 绑定 Wi-Fi 物理网络套接字失败 (handle=%d): %v（后续同句柄同类错误将静默，已自动降级主通道）", hint.NetworkHandle, err)
		}
		return nil, AndroidWifiHint{}
	}
	if warnState != nil {
		warnState.clear(hint.NetworkHandle)
	}
	return dt, hint
}

func selectTransportForTarget(
	primary *dualStackTransport,
	lanDS *dualStackTransport,
	dst *net.UDPAddr,
	routeKind string,
	hint AndroidWifiHint,
) *dualStackTransport {
	if dst != nil && shouldUseAndroidWifiTransport(dst, routeKind, lanDS, hint) {
		if tr, _, _ := lanDS.forAddr(dst); tr != nil {
			return lanDS
		}
	}
	return primary
}

func (d *dualStackTransport) localAddrs() []string {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	b4, b6 := d.boundV4, d.boundV6
	p4, p6 := 0, 0
	if d.conn4 != nil {
		if ua, ok := d.conn4.LocalAddr().(*net.UDPAddr); ok {
			p4 = ua.Port
		}
	}
	if d.conn6 != nil {
		if ua, ok := d.conn6.LocalAddr().(*net.UDPAddr); ok {
			p6 = ua.Port
		}
	}
	d.mu.RUnlock()

	var out []string
	if p4 > 0 {
		if ip4 := net.ParseIP(b4); ip4 != nil && ip4.To4() != nil && !ip4.IsUnspecified() && !ip4.IsLoopback() {
			out = append(out, net.JoinHostPort(ip4.To4().String(), strconv.Itoa(p4)))
		} else {
			out = append(out, collectLocalIPv4s(p4)...)
		}
	}
	if p6 > 0 {
		// When bound to a specific non-loopback GUA (e.g. primary physical NIC or Windows BindIP),
		// do not advertise unrelated/temporary SLAAC addresses that the bound socket cannot receive on.
		if ip6 := net.ParseIP(b6); ip6 != nil && ip6.To4() == nil && !ip6.IsUnspecified() && !ip6.IsLoopback() {
			out = append(out, formatHostPort(ip6.String(), p6))
		} else {
			out = append(out, collectLocalGlobalIPv6s(p6)...)
		}
	}
	return out
}

func collectCombinedLocalDualStackAddrs(primary, companion *dualStackTransport) []string {
	seen := make(map[string]struct{}, 8)
	var out []string
	appendFrom := func(d *dualStackTransport) {
		if d == nil {
			return
		}
		for _, a := range d.localAddrs() {
			if _, ok := seen[a]; ok {
				continue
			}
			seen[a] = struct{}{}
			out = append(out, a)
		}
	}
	appendFrom(companion)
	appendFrom(primary)
	return out
}

func (d *dualStackTransport) hasV4() bool {
	if d == nil {
		return false
	}
	d.mu.RLock()
	ok := d.tr4 != nil && d.conn4 != nil
	d.mu.RUnlock()
	return ok
}

func (d *dualStackTransport) hasV6() bool {
	if d == nil {
		return false
	}
	d.mu.RLock()
	ok := d.tr6 != nil && d.conn6 != nil
	d.mu.RUnlock()
	return ok
}

func (d *dualStackTransport) boundV4Addr() string {
	if d == nil {
		return ""
	}
	d.mu.RLock()
	b := d.boundV4
	d.mu.RUnlock()
	return b
}

func (d *dualStackTransport) port4() int {
	if d == nil {
		return 0
	}
	d.mu.RLock()
	conn := d.conn4
	d.mu.RUnlock()
	if conn == nil {
		return 0
	}
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return ua.Port
	}
	return 0
}

func (d *dualStackTransport) port6() int {
	if d == nil {
		return 0
	}
	d.mu.RLock()
	conn := d.conn6
	d.mu.RUnlock()
	if conn == nil {
		return 0
	}
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return ua.Port
	}
	return 0
}

func (d *dualStackTransport) forFamily(fam string) (*quic.Transport, *mediaMuxPacketConn, *net.UDPConn) {
	if d == nil {
		return nil, nil, nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if fam == "v6" {
		return d.tr6, d.mux6, d.conn6
	}
	return d.tr4, d.mux4, d.conn4
}

func (d *dualStackTransport) forAddr(addr *net.UDPAddr) (*quic.Transport, *mediaMuxPacketConn, *net.UDPConn) {
	if addr == nil {
		return nil, nil, nil
	}
	return d.forFamily(addrFamily(addr))
}

func (d *dualStackTransport) writeRaw(raw []byte, dst *net.UDPAddr) error {
	return d.writeRawToAddr(raw, dst)
}

func (d *dualStackTransport) writeControl(pkt ControlPacket, dst *net.UDPAddr) error {
	raw, err := encodeControlPacket(pkt)
	if err != nil {
		return err
	}
	return d.writeRawToAddr(raw, dst)
}

func (d *dualStackTransport) writeRawToAddr(raw []byte, dst net.Addr) error {
	if len(raw) == 0 || dst == nil {
		return net.ErrClosed
	}
	var ua *net.UDPAddr
	switch v := dst.(type) {
	case *net.UDPAddr:
		ua = v
	case *relayMuxAddr:
		if v != nil {
			ua = v.server
		}
	}
	if ua == nil {
		return net.ErrClosed
	}
	tr, _, _ := d.forAddr(ua)
	if tr == nil {
		return fmt.Errorf("no %s socket available for %s", addrFamily(ua), ua.String())
	}
	_, err := tr.WriteTo(raw, dst)
	return err
}

func (d *dualStackTransport) writeControlToAddr(pkt ControlPacket, dst net.Addr) error {
	raw, err := encodeControlPacket(pkt)
	if err != nil {
		return err
	}
	return d.writeRawToAddr(raw, dst)
}

func (d *dualStackTransport) dial(
	ctx context.Context,
	dst *net.UDPAddr,
	tlsCfg *tls.Config,
	qCfg *quic.Config,
) (*quic.Conn, *mediaMuxPacketConn, error) {
	tr, mux, _ := d.forAddr(dst)
	if tr == nil {
		return nil, nil, fmt.Errorf("no %s transport available for %s", addrFamily(dst), dst.String())
	}
	c, err := tr.Dial(ctx, dst, tlsCfg, qCfg)
	if err != nil {
		return nil, nil, err
	}
	return c, mux, nil
}

func startControlLoopSlot(
	ctx context.Context,
	tr *quic.Transport,
	mux *mediaMuxPacketConn,
	fam string,
	onPacket func(raw []byte, remote *net.UDPAddr, fam string),
) {
	var muxHandler func(raw []byte, remote *net.UDPAddr, fam string, relaySlot uint32)
	if onPacket != nil {
		muxHandler = func(raw []byte, remote *net.UDPAddr, fam string, _ uint32) {
			onPacket(raw, remote, fam)
		}
	}
	startControlLoopSlotWithMux(ctx, tr, mux, fam, muxHandler)
}

func startControlLoopSlotWithMux(
	ctx context.Context,
	tr *quic.Transport,
	mux *mediaMuxPacketConn,
	fam string,
	onPacket func(raw []byte, remote *net.UDPAddr, fam string, relaySlot uint32),
) {
	if tr == nil || mux == nil {
		return
	}
	mux.EnableControlChannel()
	// Consumer for full-size (up to 4KB) control packets intercepted before quic-go's 1452B buffer.
	go func() {
		ctrlCh := mux.CtrlChan()
		closedCh := mux.ClosedChan()
		for {
			select {
			case <-ctx.Done():
				return
			case <-closedCh:
				return
			case pkt := <-ctrlCh:
				if pkt.addr == nil || len(pkt.data) == 0 || onPacket == nil {
					continue
				}
				normRemote := normalizeUDPAddr(pkt.addr)
				if normRemote == nil {
					continue
				}
				onPacket(pkt.data, normRemote, fam, pkt.relaySlot)
			}
		}
	}()
	// Keep quic.Transport's ReadFrom receive pump active while no active QUIC handshake owns it.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, err := tr.ReadNonQUICPacket(ctx, buf)
			if err != nil {
				return
			}
			var udpRemote *net.UDPAddr
			var relaySlot uint32
			switch r := remote.(type) {
			case *net.UDPAddr:
				udpRemote = r
			case *relayMuxAddr:
				if r != nil {
					udpRemote = r.server
					relaySlot = r.slotID
				}
			}
			if udpRemote == nil || onPacket == nil {
				continue
			}
			normRemote := normalizeUDPAddr(udpRemote)
			if normRemote == nil {
				continue
			}
			pktCopy := make([]byte, n)
			copy(pktCopy, buf[:n])
			onPacket(pktCopy, normRemote, fam, relaySlot)
		}
	}()
}

func (d *dualStackTransport) startControlLoops(ctx context.Context, onPacket func(raw []byte, remote *net.UDPAddr, fam string)) {
	if d == nil {
		return
	}
	d.mu.RLock()
	tr4, mux4 := d.tr4, d.mux4
	tr6, mux6 := d.tr6, d.mux6
	d.mu.RUnlock()
	startControlLoopSlot(ctx, tr4, mux4, "v4", onPacket)
	startControlLoopSlot(ctx, tr6, mux6, "v6", onPacket)
}

func listenAndServeQUICSlot(
	ctx context.Context,
	tr *quic.Transport,
	mux *mediaMuxPacketConn,
	fam string,
	tlsCfg *tls.Config,
	qCfg *quic.Config,
	onConn func(conn *quic.Conn, mux *mediaMuxPacketConn, fam string),
) (closeFn func(), err error) {
	if tr == nil {
		return nil, fmt.Errorf("no %s UDP transport available to listen", fam)
	}
	ln, lErr := tr.Listen(tlsCfg, qCfg)
	if lErr != nil {
		return nil, fmt.Errorf("quic listen %s: %w", fam, lErr)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, aErr := ln.Accept(ctx)
			if aErr != nil {
				return
			}
			onConn(conn, mux, fam)
		}
	}()
	return func() {
		_ = ln.Close()
		wg.Wait()
	}, nil
}

func (d *dualStackTransport) listenAndServeQUIC(
	ctx context.Context,
	tlsCfg *tls.Config,
	qCfg *quic.Config,
	onConn func(conn *quic.Conn, mux *mediaMuxPacketConn, fam string),
) (closeFn func(), err error) {
	if d == nil {
		return nil, fmt.Errorf("no UDP transport available to listen")
	}
	d.mu.RLock()
	tr4, mux4 := d.tr4, d.mux4
	tr6, mux6 := d.tr6, d.mux6
	d.mu.RUnlock()
	var stopFns []func()
	if tr4 != nil {
		stop4, lErr := listenAndServeQUICSlot(ctx, tr4, mux4, "v4", tlsCfg, qCfg, onConn)
		if lErr != nil {
			return nil, lErr
		}
		stopFns = append(stopFns, stop4)
	}
	if tr6 != nil {
		stop6, lErr := listenAndServeQUICSlot(ctx, tr6, mux6, "v6", tlsCfg, qCfg, onConn)
		if lErr != nil {
			for _, s := range stopFns {
				s()
			}
			return nil, lErr
		}
		stopFns = append(stopFns, stop6)
	}
	if len(stopFns) == 0 {
		return nil, fmt.Errorf("no UDP transport available to listen")
	}
	return func() {
		for _, s := range stopFns {
			s()
		}
	}, nil
}

func (d *dualStackTransport) replaceFamilyConn(
	ctx context.Context,
	fam string,
	newConn *net.UDPConn,
	onPacket func(raw []byte, remote *net.UDPAddr, fam string),
) {
	if d == nil || newConn == nil || (fam != "v4" && fam != "v6") {
		return
	}
	newMux := newMediaMuxPacketConn(newConn)
	newTr := &quic.Transport{Conn: newMux}
	newBound := ""
	if ua, ok := newConn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil && !ua.IP.IsUnspecified() && !ua.IP.IsLoopback() {
		newBound = normalizeIPString(ua.IP)
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = newTr.Close()
		_ = newMux.Close()
		return
	}
	var oldTr *quic.Transport
	var oldMux *mediaMuxPacketConn
	var oldConn *net.UDPConn
	if fam == "v6" {
		oldTr, oldMux, oldConn = d.tr6, d.mux6, d.conn6
		d.conn6 = newConn
		d.mux6 = newMux
		d.tr6 = newTr
		d.boundV6 = newBound
	} else {
		oldTr, oldMux, oldConn = d.tr4, d.mux4, d.conn4
		d.conn4 = newConn
		d.mux4 = newMux
		d.tr4 = newTr
		d.boundV4 = newBound
	}
	d.mu.Unlock()

	if ctx != nil && onPacket != nil {
		startControlLoopSlot(ctx, newTr, newMux, fam, onPacket)
	}
	if oldTr != nil {
		_ = oldTr.Close()
	}
	if oldMux != nil {
		_ = oldMux.Close()
	} else if oldConn != nil {
		_ = oldConn.Close()
	}
}

func (d *dualStackTransport) replaceV4Conn(
	ctx context.Context,
	newConn *net.UDPConn,
	onPacket func(raw []byte, remote *net.UDPAddr, fam string),
) {
	d.replaceFamilyConn(ctx, "v4", newConn, onPacket)
}

func (d *dualStackTransport) replaceV6Conn(
	ctx context.Context,
	newConn *net.UDPConn,
	onPacket func(raw []byte, remote *net.UDPAddr, fam string),
) {
	d.replaceFamilyConn(ctx, "v6", newConn, onPacket)
}

func (d *dualStackTransport) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	tr4, tr6 := d.tr4, d.tr6
	mux4, mux6 := d.mux4, d.mux6
	conn4, conn6 := d.conn4, d.conn6
	d.mu.Unlock()

	if tr4 != nil {
		_ = tr4.Close()
	}
	if tr6 != nil {
		_ = tr6.Close()
	}
	if mux4 != nil {
		_ = mux4.Close()
	} else if conn4 != nil {
		_ = conn4.Close()
	}
	if mux6 != nil {
		_ = mux6.Close()
	} else if conn6 != nil {
		_ = conn6.Close()
	}
}
