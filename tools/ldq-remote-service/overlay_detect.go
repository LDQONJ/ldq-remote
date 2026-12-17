package tunnel

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type InterfaceClass string

const (
	InterfaceClassPhysical InterfaceClass = "physical"
	InterfaceClassExcluded InterfaceClass = "excluded"
	InterfaceClassOverlay  InterfaceClass = "overlay"
)

type OverlayTag string

const (
	OverlayTagTailscale OverlayTag = "tailscale"
	OverlayTagWireGuard OverlayTag = "wireguard"
	OverlayTagEasyTier  OverlayTag = "easytier"
	OverlayTagZeroTier  OverlayTag = "zerotier"
	OverlayTagGeneric   OverlayTag = "generic"
)

type OverlayRouteEntry struct {
	Prefix      netip.Prefix `json:"prefix"`
	IsHostRoute bool         `json:"isHostRoute,omitempty"`
	IsDefault   bool         `json:"isDefault,omitempty"`
	Gateway     netip.Addr   `json:"gateway,omitempty"`
}

type OverlayInterface struct {
	Name             string              `json:"name"`
	Description      string              `json:"description,omitempty"`
	IfIndex          int                 `json:"ifIndex,omitempty"`
	IPv6IfIndex      int                 `json:"ipv6IfIndex,omitempty"`
	Tag              OverlayTag          `json:"tag"`
	IPv4s            []netip.Prefix      `json:"ipv4s,omitempty"`
	IPv6s            []netip.Prefix      `json:"ipv6s,omitempty"`
	Routes           []OverlayRouteEntry `json:"routes,omitempty"`
	Neighbors        []netip.Addr        `json:"neighbors,omitempty"`
	AndroidNetHandle uint64              `json:"androidNetHandle,omitempty"`
}

type OverlaySnapshot struct {
	Interfaces        []OverlayInterface `json:"interfaces,omitempty"`
	PhysicalV4Subnets []netip.Prefix     `json:"physicalV4Subnets,omitempty"`
	CapturedAt        time.Time          `json:"capturedAt"`
}

// AndroidVpnHint carries active VPN interface addresses, routes, DNS, and NetworkHandle
// pushed from Java ConnectivityManager so Go sockets can use and bind past Android SELinux.
type AndroidVpnHint struct {
	NetworkHandle   uint64   `json:"networkHandle,omitempty"`
	InterfaceName   string   `json:"interfaceName,omitempty"`
	LocalIPv4s      []string `json:"localIPv4s,omitempty"`
	Subnets         []string `json:"subnets,omitempty"`
	HostRoutes      []string `json:"hostRoutes,omitempty"`
	LocalIPv6s      []string `json:"localIPv6s,omitempty"`
	DnsServers      []string `json:"dnsServers,omitempty"`
	HasDefaultRoute bool     `json:"hasDefaultRoute,omitempty"`
	HasFakeIp       bool     `json:"hasFakeIp,omitempty"`
}

const (
	overlaySnapshotCacheTTL    = 4 * time.Second
	overlayProviderCacheTTL    = 20 * time.Second
	overlaySubnetPeerCacheTTL  = 10 * time.Minute
	overlaySubnetFullScanCD    = 60 * time.Second
	maxOverlayHintIPs          = 4
	maxOverlayTier1Targets     = 64
	maxOverlayTier3Subnets     = 2
	maxOverlayActiveInterfaces = 16
)

var overlayDiscoveryEnabled atomic.Bool

func init() {
	overlayDiscoveryEnabled.Store(true)
}

func SetOverlayDiscoveryEnabled(enabled bool) {
	overlayDiscoveryEnabled.Store(enabled)
	InvalidateOverlaySnapshotCache()
}

func IsOverlayDiscoveryEnabled() bool {
	return overlayDiscoveryEnabled.Load()
}

func isLoopbackBindIP(bindIP string) bool {
	clean := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if clean == "" {
		return false
	}
	ip := net.ParseIP(clean)
	return ip != nil && ip.IsLoopback()
}

var (
	androidVpnHintMu sync.RWMutex
	androidVpnHint   AndroidVpnHint
)

func SetAndroidVpnHint(hint AndroidVpnHint) {
	cleaned := AndroidVpnHint{
		NetworkHandle:   hint.NetworkHandle,
		InterfaceName:   strings.TrimSpace(hint.InterfaceName),
		LocalIPv4s:      sanitizeVpnHintIPv4List(hint.LocalIPv4s),
		Subnets:         sanitizeVpnHintCIDRList(hint.Subnets),
		HostRoutes:      sanitizeVpnHintHostRouteList(hint.HostRoutes),
		LocalIPv6s:      sanitizeVpnHintIPv6List(hint.LocalIPv6s),
		DnsServers:      sanitizeVpnHintDnsList(hint.DnsServers),
		HasDefaultRoute: hint.HasDefaultRoute,
		HasFakeIp:       hint.HasFakeIp,
	}
	androidVpnHintMu.Lock()
	androidVpnHint = cleaned
	androidVpnHintMu.Unlock()
	InvalidateOverlaySnapshotCache()
}

func SetAndroidVpnHintJson(rawJson string) error {
	trimmed := strings.TrimSpace(rawJson)
	if trimmed == "" || trimmed == "{}" {
		SetAndroidVpnHint(AndroidVpnHint{})
		return nil
	}
	var hint AndroidVpnHint
	if err := json.Unmarshal([]byte(trimmed), &hint); err != nil {
		return err
	}
	SetAndroidVpnHint(hint)
	return nil
}

func getAndroidVpnHint() AndroidVpnHint {
	androidVpnHintMu.RLock()
	h := androidVpnHint
	androidVpnHintMu.RUnlock()
	h.LocalIPv4s = append([]string(nil), h.LocalIPv4s...)
	h.Subnets = append([]string(nil), h.Subnets...)
	h.HostRoutes = append([]string(nil), h.HostRoutes...)
	h.LocalIPv6s = append([]string(nil), h.LocalIPv6s...)
	h.DnsServers = append([]string(nil), h.DnsServers...)
	return h
}

func sanitizeVpnHintIPv4List(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	var out []string
	for _, s := range raw {
		ip := net.ParseIP(strings.TrimSpace(s))
		if ip == nil {
			continue
		}
		v4 := ip.To4()
		if v4 == nil || v4.IsUnspecified() || v4.IsMulticast() || v4.IsLoopback() || v4.IsLinkLocalUnicast() || isFakeIPRange(v4) || v4.Equal(net.IPv4bcast) {
			continue
		}
		norm := v4.String()
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	return out
}


func sanitizeVpnHintIPv6List(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	var out []string
	for _, s := range raw {
		ip := net.ParseIP(strings.Trim(strings.TrimSpace(s), "[]"))
		if ip == nil || ip.To4() != nil {
			continue
		}
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		if (!isUniqueLocalIPv6(ip) && !isGlobalUnicastIPv6(ip)) || isFakeIPRange(ip) {
			continue
		}
		norm := ip.String()
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	return out
}


func sanitizeVpnHintCIDRList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	var out []string
	for _, s := range raw {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil || !p.IsValid() {
			continue
		}
		p = p.Masked()
		addr := p.Addr().Unmap()
		if addr.Is4() {
			ip := net.IP(addr.AsSlice())
			if addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() || isFakeIPRange(ip) {
				continue
			}
			if p.Bits() > 0 {
				p = netip.PrefixFrom(addr, p.Bits())
			}
		} else if addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || isFakeIPRange(net.IP(addr.AsSlice())) {
			continue
		}
		norm := p.String()
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	return out
}


func sanitizeVpnHintHostRouteList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	var out []string
	for _, s := range raw {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		var addr netip.Addr
		if p, err := netip.ParsePrefix(trimmed); err == nil && p.IsValid() {
			addr = p.Addr().Unmap()
		} else if a, aErr := netip.ParseAddr(strings.Trim(trimmed, "[]")); aErr == nil {
			addr = a.Unmap()
		}
		if !addr.IsValid() {
			continue
		}
		ip := net.IP(addr.AsSlice())
		if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() || isFakeIPRange(ip) {
			continue
		}
		if addr.Is4() {
			b := addr.As4()
			if b == [4]byte{255, 255, 255, 255} {
				continue
			}
		}
		norm := addr.String()
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	return out
}


func sanitizeVpnHintDnsList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	var out []string
	for _, s := range raw {
		if a, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(s), "[]")); err == nil && a.IsValid() {
			norm := a.Unmap().String()
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
		}
	}
	return out
}


func netIPToNetipAddr(ip net.IP) (netip.Addr, bool) {
	if ip == nil {
		return netip.Addr{}, false
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

func isFakeIPRange(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4[0] == 28 || (v4[0] == 198 && (v4[1] == 18 || v4[1] == 19))
	}
	v16 := ip.To16()
	if v16 == nil {
		return false
	}
	// Clash / Mihomo / FlClash / sing-box default IPv6 TUN & Fake-IP ULA range (fdfe:dcba:9876::/48).
	return v16[0] == 0xfd && v16[1] == 0xfe && v16[2] == 0xdc && v16[3] == 0xba && v16[4] == 0x98 && v16[5] == 0x76
}

func isCGNATRFC6598(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 100 && (v4[1]&0xC0) == 64
}

func isTailscaleULA(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	v16 := ip.To16()
	if v16 == nil {
		return false
	}
	return v16[0] == 0xfd && v16[1] == 0x7a && v16[2] == 0x11 && v16[3] == 0x5c && v16[4] == 0xa1 && v16[5] == 0xe0
}

func isUniqueLocalIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	v16 := ip.To16()
	if v16 == nil {
		return false
	}
	return (v16[0] & 0xfe) == 0xfc
}

func isOverlayCandidateIP(ip net.IP) bool {
	a, ok := netIPToNetipAddr(ip)
	if !ok || !a.IsValid() {
		return false
	}
	if a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	if a.Is4() {
		rawIP := net.IP(a.AsSlice())
		if isFakeIPRange(rawIP) {
			return false
		}
		return isCGNATRFC6598(rawIP) || rawIP.IsPrivate()
	}
	rawIP := net.IP(a.AsSlice())
	if isFakeIPRange(rawIP) {
		return false
	}
	return isUniqueLocalIPv6(rawIP)
}

func isProxyTunnelKeyword(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return false
	}
	for _, kw := range []string{
		"clash", "mihomo", "sing-box", "singbox", "v2ray",
		"nekobox", "nekoray", "meta", "shadowrocket", "surge", "flclash",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isLocalVirtSwitchKeyword(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return false
	}
	for _, kw := range []string{
		"vethernet", "hyper-v", "vmware", "virtualbox", "wsl",
		"docker", "loopback", "npcap", "vboxnet", "vmnet",
		"bridge100", "awdl", "llw",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isWireGuardLikeName(lower string) bool {
	if strings.Contains(lower, "wireguard") || strings.Contains(lower, "wg-easy") || strings.Contains(lower, "amnezia") {
		return true
	}
	if strings.HasPrefix(lower, "wg") && len(lower) >= 3 {
		rest := lower[2]
		return (rest >= '0' && rest <= '9') || rest == '-' || rest == '_'
	}
	return false
}

func isZeroTierLikeName(lower string) bool {
	if strings.Contains(lower, "zerotier") {
		return true
	}
	return strings.HasPrefix(lower, "zt") && len(lower) >= 6
}

func isGenericTunnelKeyword(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return false
	}
	for _, kw := range []string{"tun", "tap", "wintun", "utun", "tailscale", "easytier", "zerotier", "wireguard", "nebula", "omniedge", "vpn"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return isWireGuardLikeName(lower) || isZeroTierLikeName(lower)
}

func isDefaultOrHalfSpacePrefix(p netip.Prefix) bool {
	if !p.IsValid() {
		return true
	}
	addr := p.Addr().Unmap()
	bits := p.Bits()
	if addr.Is4() {
		return bits <= 1
	}
	return bits <= 1
}

func isReservedOverlayServiceIP(addr netip.Addr) bool {
	a := addr.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsMulticast() || a.IsUnspecified() || a.IsLinkLocalUnicast() {
		return true
	}
	if isFakeIPRange(net.IP(a.AsSlice())) {
		return true
	}
	if a.Is4() {
		if a == netip.MustParseAddr("100.100.100.100") || a == netip.MustParseAddr("255.255.255.255") {
			return true
		}
	}
	return false
}

func classifyOverlayAdapter(
	name string,
	desc string,
	isTunnelOrVirtHint bool,
	v4s []netip.Prefix,
	v6s []netip.Prefix,
	dnsServers []netip.Addr,
	routes []OverlayRouteEntry,
) (InterfaceClass, OverlayTag) {
	combined := strings.ToLower(strings.TrimSpace(name) + " " + strings.TrimSpace(desc))
	if isProxyTunnelKeyword(combined) {
		return InterfaceClassExcluded, ""
	}
	if isLocalVirtSwitchKeyword(combined) {
		return InterfaceClassExcluded, ""
	}
	for _, d := range dnsServers {
		u := d.Unmap()
		if isFakeIPRange(net.IP(u.AsSlice())) {
			return InterfaceClassExcluded, ""
		}
	}
	for _, p := range v4s {
		a := p.Addr().Unmap()
		if isFakeIPRange(net.IP(a.AsSlice())) {
			return InterfaceClassExcluded, ""
		}
	}
	for _, p := range v6s {
		a := p.Addr().Unmap()
		if isFakeIPRange(net.IP(a.AsSlice())) {
			return InterfaceClassExcluded, ""
		}
	}
	for _, r := range routes {
		if r.IsDefault || isDefaultOrHalfSpacePrefix(r.Prefix) {
			continue
		}
		a := r.Prefix.Addr().Unmap()
		if isFakeIPRange(net.IP(a.AsSlice())) {
			return InterfaceClassExcluded, ""
		}
	}

	hasCGNAT := false
	hasTSULA := false
	hasUsableAddr := false
	hasTSDns := false
	for _, d := range dnsServers {
		if d.Unmap() == netip.MustParseAddr("100.100.100.100") {
			hasTSDns = true
			break
		}
	}
	for _, p := range v4s {
		a := p.Addr().Unmap()
		if !a.Is4() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
			continue
		}
		raw := net.IP(a.AsSlice())
		if isCGNATRFC6598(raw) {
			hasCGNAT = true
			hasUsableAddr = true
		} else if raw.IsPrivate() {
			hasUsableAddr = true
		}
	}
	for _, p := range v6s {
		a := p.Addr().Unmap()
		if !a.Is6() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
			continue
		}
		raw := net.IP(a.AsSlice())
		if isTailscaleULA(raw) {
			hasTSULA = true
			hasUsableAddr = true
		} else if isUniqueLocalIPv6(raw) {
			hasUsableAddr = true
		}
	}

	hasNonDefaultRoute := false
	for _, r := range routes {
		if !r.IsDefault && !isDefaultOrHalfSpacePrefix(r.Prefix) {
			a := r.Prefix.Addr().Unmap()
			if a.IsValid() && isOverlayCandidateIP(net.IP(a.AsSlice())) {
				hasNonDefaultRoute = true
				break
			}
		}
	}

	looksTunnel := isTunnelOrVirtHint || isGenericTunnelKeyword(combined) || hasCGNAT || hasTSULA
	if !looksTunnel {
		return InterfaceClassPhysical, ""
	}
	if !hasUsableAddr && !hasNonDefaultRoute {
		return InterfaceClassExcluded, ""
	}

	switch {
	case strings.Contains(combined, "tailscale") || (hasCGNAT && (hasTSULA || hasTSDns)):
		return InterfaceClassOverlay, OverlayTagTailscale
	case isWireGuardLikeName(combined):
		return InterfaceClassOverlay, OverlayTagWireGuard
	case strings.Contains(combined, "easytier") || strings.Contains(combined, "et_"):
		return InterfaceClassOverlay, OverlayTagEasyTier
	case isZeroTierLikeName(combined):
		return InterfaceClassOverlay, OverlayTagZeroTier
	default:
		return InterfaceClassOverlay, OverlayTagGeneric
	}
}

var (
	overlaySnapshotMu       sync.RWMutex
	overlaySnapshotCached   OverlaySnapshot
	overlaySnapshotCachedAt time.Time
	overlaySnapshotHookMu   sync.RWMutex
	overlaySnapshotHookFn   func() OverlaySnapshot
	desktopOverlayHookFn    func(context.Context, OverlaySnapshot) []netip.Addr
)

func InvalidateOverlaySnapshotCache() {
	overlaySnapshotMu.Lock()
	overlaySnapshotCached = OverlaySnapshot{}
	overlaySnapshotCachedAt = time.Time{}
	overlaySnapshotMu.Unlock()
}

func setOverlaySnapshotProviderForTest(fn func() OverlaySnapshot) func() {
	overlaySnapshotHookMu.Lock()
	prev := overlaySnapshotHookFn
	overlaySnapshotHookFn = fn
	overlaySnapshotHookMu.Unlock()
	InvalidateOverlaySnapshotCache()
	return func() {
		overlaySnapshotHookMu.Lock()
		overlaySnapshotHookFn = prev
		overlaySnapshotHookMu.Unlock()
		InvalidateOverlaySnapshotCache()
	}
}

func setDesktopOverlayProviderForTest(fn func(context.Context, OverlaySnapshot) []netip.Addr) func() {
	overlaySnapshotHookMu.Lock()
	prev := desktopOverlayHookFn
	desktopOverlayHookFn = fn
	overlaySnapshotHookMu.Unlock()
	return func() {
		overlaySnapshotHookMu.Lock()
		desktopOverlayHookFn = prev
		overlaySnapshotHookMu.Unlock()
	}
}

func hasOverlaySnapshotTestHook() bool {
	overlaySnapshotHookMu.RLock()
	has := overlaySnapshotHookFn != nil
	overlaySnapshotHookMu.RUnlock()
	return has
}

func cloneOverlaySnapshot(s OverlaySnapshot) OverlaySnapshot {
	out := OverlaySnapshot{
		CapturedAt:        s.CapturedAt,
		PhysicalV4Subnets: append([]netip.Prefix(nil), s.PhysicalV4Subnets...),
	}
	if len(s.Interfaces) > 0 {
		out.Interfaces = make([]OverlayInterface, len(s.Interfaces))
		for i, oi := range s.Interfaces {
			oiCopy := oi
			oiCopy.IPv4s = append([]netip.Prefix(nil), oi.IPv4s...)
			oiCopy.IPv6s = append([]netip.Prefix(nil), oi.IPv6s...)
			oiCopy.Routes = append([]OverlayRouteEntry(nil), oi.Routes...)
			oiCopy.Neighbors = append([]netip.Addr(nil), oi.Neighbors...)
			out.Interfaces[i] = oiCopy
		}
	}
	return out
}


func GetOverlaySnapshot() OverlaySnapshot {
	if !IsOverlayDiscoveryEnabled() {
		return OverlaySnapshot{}
	}
	overlaySnapshotHookMu.RLock()
	hook := overlaySnapshotHookFn
	overlaySnapshotHookMu.RUnlock()
	if hook != nil {
		return cloneOverlaySnapshot(hook())
	}

	now := time.Now()
	overlaySnapshotMu.RLock()
	if !overlaySnapshotCachedAt.IsZero() && now.Sub(overlaySnapshotCachedAt) < overlaySnapshotCacheTTL {
		snap := cloneOverlaySnapshot(overlaySnapshotCached)
		overlaySnapshotMu.RUnlock()
		return snap
	}
	overlaySnapshotMu.RUnlock()

	fresh := collectOSOverlaySnapshot()
	if fresh.CapturedAt.IsZero() {
		fresh.CapturedAt = now
	}
	overlaySnapshotMu.Lock()
	overlaySnapshotCached = cloneOverlaySnapshot(fresh)
	overlaySnapshotCachedAt = now
	overlaySnapshotMu.Unlock()
	return fresh
}

func (s OverlaySnapshot) MatchTarget(ip net.IP) (*OverlayInterface, bool) {
	if len(s.Interfaces) == 0 {
		return nil, false
	}
	addr, ok := netIPToNetipAddr(ip)
	if !ok || !addr.IsValid() {
		return nil, false
	}
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return nil, false
	}
	if addr.IsLoopback() && !hasOverlaySnapshotTestHook() {
		return nil, false
	}
	rawIP := net.IP(addr.AsSlice())
	isTestLoopback := addr.IsLoopback() && hasOverlaySnapshotTestHook()
	if !isTestLoopback && !isOverlayCandidateIP(rawIP) {
		return nil, false
	}

	physBits := 0
	if addr.Is4() {
		for _, phys := range s.PhysicalV4Subnets {
			if phys.IsValid() && phys.Contains(addr) && phys.Bits() > physBits {
				physBits = phys.Bits()
			}
		}
	}

	var bestIdx = -1
	bestBits := 0
	for idx, oi := range s.Interfaces {
		if addr.Is4() {
			for _, p := range oi.IPv4s {
				masked := p.Masked()
				if masked.IsValid() && !isDefaultOrHalfSpacePrefix(masked) && masked.Contains(addr) && masked.Bits() > bestBits {
					bestBits = masked.Bits()
					bestIdx = idx
				}
			}
		} else {
			for _, p := range oi.IPv6s {
				masked := p.Masked()
				if masked.IsValid() && !isDefaultOrHalfSpacePrefix(masked) && masked.Contains(addr) && masked.Bits() > bestBits {
					bestBits = masked.Bits()
					bestIdx = idx
				}
			}
		}
		for _, r := range oi.Routes {
			if r.IsDefault || isDefaultOrHalfSpacePrefix(r.Prefix) {
				continue
			}
			masked := r.Prefix.Masked()
			if masked.IsValid() && masked.Contains(addr) && masked.Bits() > bestBits {
				bestBits = masked.Bits()
				bestIdx = idx
			}
		}
	}

	if bestIdx < 0 {
		if addr.Is4() && isCGNATRFC6598(rawIP) {
			for idx, oi := range s.Interfaces {
				for _, p := range oi.IPv4s {
					if isCGNATRFC6598(net.IP(p.Addr().Unmap().AsSlice())) {
						bestIdx = idx
						bestBits = 10
						break
					}
				}
				if bestIdx >= 0 {
					break
				}
			}
		} else if addr.Is6() && isTailscaleULA(rawIP) {
			for idx, oi := range s.Interfaces {
				for _, p := range oi.IPv6s {
					if isTailscaleULA(net.IP(p.Addr().Unmap().AsSlice())) {
						bestIdx = idx
						bestBits = 48
						break
					}
				}
				if bestIdx >= 0 {
					break
				}
			}
		}
	}

	if bestIdx < 0 || bestBits == 0 {
		return nil, false
	}
	if physBits >= bestBits {
		return nil, false
	}
	oi := s.Interfaces[bestIdx]
	return &oi, true
}

func (s OverlaySnapshot) IsOverlayIP(ip net.IP) bool {
	_, ok := s.MatchTarget(ip)
	return ok
}

func (s OverlaySnapshot) MatchLocalAddrForPeer(peerIP net.IP) (netip.Addr, bool) {
	oi, ok := s.MatchTarget(peerIP)
	if !ok || oi == nil {
		return netip.Addr{}, false
	}
	if peerIP.To4() != nil {
		for _, p := range oi.IPv4s {
			if a := p.Addr().Unmap(); a.IsValid() && a.Is4() {
				return a, true
			}
		}
		return netip.Addr{}, false
	}
	for _, p := range oi.IPv6s {
		if a := p.Addr().Unmap(); a.IsValid() && a.Is6() {
			return a, true
		}
	}
	return netip.Addr{}, false
}

var (
	overlayPeerCacheMu          sync.Mutex
	overlaySubnetPeerCache      = make(map[string]map[netip.Addr]time.Time)
	overlaySubnetLastFullScanAt = make(map[string]time.Time)
)

func overlayCacheBucketKey(addr netip.Addr) string {
	u := addr.Unmap()
	if !u.IsValid() {
		return ""
	}
	if u.Is4() {
		p := netip.PrefixFrom(u, 24).Masked()
		return p.String()
	}
	p := netip.PrefixFrom(u, 64).Masked()
	return p.String()
}

func RecordOverlayActivePeer(ip net.IP) {
	a, ok := netIPToNetipAddr(ip)
	if !ok || !a.IsValid() {
		return
	}
	a = a.Unmap()
	if a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return
	}
	if isReservedOverlayServiceIP(a) {
		return
	}
	bucket := overlayCacheBucketKey(a)
	if bucket == "" {
		return
	}
	now := time.Now()
	overlayPeerCacheMu.Lock()
	peers := overlaySubnetPeerCache[bucket]
	if peers == nil {
		peers = make(map[netip.Addr]time.Time)
		overlaySubnetPeerCache[bucket] = peers
	}
	peers[a] = now.Add(overlaySubnetPeerCacheTTL)
	overlayPeerCacheMu.Unlock()
}

func lookupCachedOverlayPeersForBucket(bucket string, now time.Time) []netip.Addr {
	overlayPeerCacheMu.Lock()
	defer overlayPeerCacheMu.Unlock()
	peers := overlaySubnetPeerCache[bucket]
	if len(peers) == 0 {
		return nil
	}
	var out []netip.Addr
	for addr, exp := range peers {
		if now.After(exp) {
			delete(peers, addr)
			continue
		}
		out = append(out, addr)
	}
	if len(peers) == 0 {
		delete(overlaySubnetPeerCache, bucket)
	}
	return out
}


func shouldScanOverlaySubnetNow(prefix netip.Prefix, force bool, now time.Time) bool {
	if !prefix.IsValid() {
		return false
	}
	key := prefix.Masked().String()
	overlayPeerCacheMu.Lock()
	defer overlayPeerCacheMu.Unlock()
	last := overlaySubnetLastFullScanAt[key]
	if !force && !last.IsZero() && now.Sub(last) < overlaySubnetFullScanCD {
		return false
	}
	overlaySubnetLastFullScanAt[key] = now
	return true
}

func clearOverlayPeerCacheForTest() {
	overlayPeerCacheMu.Lock()
	overlaySubnetPeerCache = make(map[string]map[netip.Addr]time.Time)
	overlaySubnetLastFullScanAt = make(map[string]time.Time)
	overlayPeerCacheMu.Unlock()
}

type OverlayDiscoveryPlan struct {
	Tier0Hints   []netip.Addr
	Tier1Precise []netip.Addr
	Tier2Provider []netip.Addr
	Tier3Subnets []netip.Prefix
	SelfIPs      map[netip.Addr]struct{}
}

func (p OverlayDiscoveryPlan) HasWork() bool {
	return len(p.Tier0Hints) > 0 || len(p.Tier1Precise) > 0 || len(p.Tier2Provider) > 0 || len(p.Tier3Subnets) > 0
}

func collectOverlaySelfIPs(snap OverlaySnapshot) map[netip.Addr]struct{} {
	self := make(map[netip.Addr]struct{}, 8)
	for _, oi := range snap.Interfaces {
		for _, p := range oi.IPv4s {
			if a := p.Addr().Unmap(); a.IsValid() {
				self[a] = struct{}{}
			}
		}
		for _, p := range oi.IPv6s {
			if a := p.Addr().Unmap(); a.IsValid() {
				self[a] = struct{}{}
			}
		}
	}
	return self
}

func isUsableOverlayPeerTarget(addr netip.Addr, selfIPs map[netip.Addr]struct{}, allowLoopback bool) bool {
	u := addr.Unmap()
	if !u.IsValid() {
		return false
	}
	if _, isSelf := selfIPs[u]; isSelf {
		return false
	}
	if u.IsLoopback() {
		return allowLoopback
	}
	return !isReservedOverlayServiceIP(u)
}

func isScannableOverlayPrefix(p netip.Prefix) bool {
	if !p.IsValid() {
		return false
	}
	m := p.Masked()
	addr := m.Addr().Unmap()
	if !addr.Is4() {
		return false
	}
	bits := m.Bits()
	if bits < 24 || bits > 30 {
		return false
	}
	raw := net.IP(addr.AsSlice())
	if isCGNATRFC6598(raw) || isFakeIPRange(raw) || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	return raw.IsPrivate()
}

func BuildOverlayDiscoveryPlan(snap OverlaySnapshot, hintIPs []string, allowFullSubnetScan bool) OverlayDiscoveryPlan {
	return buildOverlayDiscoveryPlanWithMatchMode(snap, hintIPs, allowFullSubnetScan, false)
}

func buildOverlayDiscoveryPlanWithMatchMode(
	snap OverlaySnapshot,
	hintIPs []string,
	allowFullSubnetScan bool,
	allowUnmatchedHints bool,
) OverlayDiscoveryPlan {
	plan := OverlayDiscoveryPlan{
		SelfIPs: collectOverlaySelfIPs(snap),
	}
	if len(snap.Interfaces) == 0 && !allowUnmatchedHints {
		return plan
	}

	now := time.Now()
	testHook := hasOverlaySnapshotTestHook()
	seen := make(map[netip.Addr]struct{}, 32)
	addUnique := func(dst *[]netip.Addr, addr netip.Addr, capLimit int, checkOverlay bool) {
		if capLimit > 0 && len(*dst) >= capLimit {
			return
		}
		u := addr.Unmap()
		if !isUsableOverlayPeerTarget(u, plan.SelfIPs, testHook) {
			return
		}
		if checkOverlay && len(snap.Interfaces) > 0 {
			if !snap.IsOverlayIP(net.IP(u.AsSlice())) {
				return
			}
		}
		if _, exists := seen[u]; exists {
			return
		}
		seen[u] = struct{}{}
		*dst = append(*dst, u)
	}

	for _, raw := range hintIPs {
		host, _ := splitHostPortOrIP(strings.TrimSpace(raw), 0)
		if host == "" {
			continue
		}
		if a, err := netip.ParseAddr(host); err == nil {
			addUnique(&plan.Tier0Hints, a, 8, !allowUnmatchedHints)
		}
	}

	seenBuckets := make(map[string]struct{}, 8)
	var candidateSubnets []netip.Prefix
	seenSubnets := make(map[netip.Prefix]struct{}, 4)

	addCandidateSubnet := func(p netip.Prefix) {
		if !isScannableOverlayPrefix(p) {
			return
		}
		for _, phys := range snap.PhysicalV4Subnets {
			pm := phys.Masked()
			if pm.IsValid() && pm.Overlaps(p) && pm.Bits() >= p.Bits() {
				return
			}
		}
		if _, ok := seenSubnets[p]; !ok {
			seenSubnets[p] = struct{}{}
			candidateSubnets = append(candidateSubnets, p)
		}
	}

	for _, oi := range snap.Interfaces {
		for _, r := range oi.Routes {
			if r.IsDefault || isDefaultOrHalfSpacePrefix(r.Prefix) {
				continue
			}
			m := r.Prefix.Masked()
			addr := m.Addr().Unmap()
			if (r.IsHostRoute || (addr.Is4() && m.Bits() == 32) || (addr.Is6() && m.Bits() == 128)) && addr.IsValid() {
				addUnique(&plan.Tier1Precise, addr, maxOverlayTier1Targets, false)
				continue
			}
			addCandidateSubnet(m)
		}
		for _, nb := range oi.Neighbors {
			addUnique(&plan.Tier1Precise, nb, maxOverlayTier1Targets, false)
		}
		for _, p := range oi.IPv4s {
			u := p.Addr().Unmap()
			if bucket := overlayCacheBucketKey(u); bucket != "" {
				if _, ok := seenBuckets[bucket]; !ok {
					seenBuckets[bucket] = struct{}{}
					for _, cp := range lookupCachedOverlayPeersForBucket(bucket, now) {
						addUnique(&plan.Tier1Precise, cp, maxOverlayTier1Targets, false)
					}
				}
			}
			addCandidateSubnet(p.Masked())
		}
		for _, p := range oi.IPv6s {
			u := p.Addr().Unmap()
			if bucket := overlayCacheBucketKey(u); bucket != "" {
				if _, ok := seenBuckets[bucket]; !ok {
					seenBuckets[bucket] = struct{}{}
					for _, cp := range lookupCachedOverlayPeersForBucket(bucket, now) {
						addUnique(&plan.Tier1Precise, cp, maxOverlayTier1Targets, false)
					}
				}
			}
		}
	}

	sort.SliceStable(candidateSubnets, func(i, j int) bool {
		return candidateSubnets[i].Bits() > candidateSubnets[j].Bits()
	})
	for _, sub := range candidateSubnets {
		if len(plan.Tier3Subnets) >= maxOverlayTier3Subnets {
			break
		}
		if shouldScanOverlaySubnetNow(sub, allowFullSubnetScan, now) {
			plan.Tier3Subnets = append(plan.Tier3Subnets, sub)
		}
	}
	return plan
}

func ResolveDesktopOverlayProviderIPs(ctx context.Context, snap OverlaySnapshot, selfIPs map[netip.Addr]struct{}) []netip.Addr {
	if !IsOverlayDiscoveryEnabled() || len(snap.Interfaces) == 0 {
		return nil
	}
	overlaySnapshotHookMu.RLock()
	hook := desktopOverlayHookFn
	overlaySnapshotHookMu.RUnlock()

	var raw []netip.Addr
	if hook != nil {
		raw = hook(ctx, snap)
	} else {
		raw = resolveCachedDesktopProviderIPs(ctx, snap, collectDesktopOverlayProviderIPs)
	}
	if len(raw) == 0 {
		return nil
	}
	testHook := hasOverlaySnapshotTestHook()
	seen := make(map[netip.Addr]struct{}, len(raw))
	out := make([]netip.Addr, 0, len(raw))
	for _, a := range raw {
		u := a.Unmap()
		if !isUsableOverlayPeerTarget(u, selfIPs, testHook) {
			continue
		}
		if _, ok := seen[u]; !ok {
			seen[u] = struct{}{}
			out = append(out, u)
		}
	}
	return out
}


var (
	desktopProviderCacheMu sync.Mutex
	desktopProviderCacheAt time.Time
	desktopProviderCache   []netip.Addr
	desktopProviderWaitCh  chan struct{}
)

func resolveCachedDesktopProviderIPs(
	ctx context.Context,
	snap OverlaySnapshot,
	fetchFn func(context.Context, OverlaySnapshot) []netip.Addr,
) []netip.Addr {
	if fetchFn == nil {
		return nil
	}
	desktopProviderCacheMu.Lock()
	if !desktopProviderCacheAt.IsZero() && time.Since(desktopProviderCacheAt) < overlayProviderCacheTTL {
		cached := append([]netip.Addr(nil), desktopProviderCache...)
		desktopProviderCacheMu.Unlock()
		return cached
	}
	if waitCh := desktopProviderWaitCh; waitCh != nil {
		desktopProviderCacheMu.Unlock()
		select {
		case <-waitCh:
		case <-ctx.Done():
			return nil
		}
		desktopProviderCacheMu.Lock()
		cached := append([]netip.Addr(nil), desktopProviderCache...)
		desktopProviderCacheMu.Unlock()
		return cached
	}
	waitCh := make(chan struct{})
	desktopProviderWaitCh = waitCh
	desktopProviderCacheMu.Unlock()

	defer func() {
		close(waitCh)
		desktopProviderCacheMu.Lock()
		if desktopProviderWaitCh == waitCh {
			desktopProviderWaitCh = nil
		}
		desktopProviderCacheMu.Unlock()
	}()

	fresh := fetchFn(ctx, snap)
	desktopProviderCacheMu.Lock()
	desktopProviderCache = append([]netip.Addr(nil), fresh...)
	desktopProviderCacheAt = time.Now()
	desktopProviderCacheMu.Unlock()
	return fresh
}

func GeneratePrioritizedSubnetHosts(prefix netip.Prefix, selfIPs map[netip.Addr]struct{}) []netip.Addr {
	if !prefix.IsValid() {
		return nil
	}
	m := prefix.Masked()
	addr := m.Addr().Unmap()
	if !addr.Is4() || m.Bits() < 24 || m.Bits() > 30 {
		return nil
	}
	b := addr.As4()
	base := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	hostCount := uint32(1) << (32 - m.Bits())
	if hostCount <= 2 {
		return nil
	}
	netAddr := base
	bcastAddr := base + hostCount - 1

	var selfHosts []uint32
	for s := range selfIPs {
		su := s.Unmap()
		if su.Is4() && m.Contains(su) {
			sb := su.As4()
			selfHosts = append(selfHosts, uint32(sb[0])<<24|uint32(sb[1])<<16|uint32(sb[2])<<8|uint32(sb[3]))
		}
	}

	added := make(map[uint32]struct{}, hostCount)
	out := make([]netip.Addr, 0, hostCount-2)
	addHost := func(val uint32) {
		if val <= netAddr || val >= bcastAddr {
			return
		}
		if _, ok := added[val]; ok {
			return
		}
		ipAddr := netip.AddrFrom4([4]byte{byte(val >> 24), byte(val >> 16), byte(val >> 8), byte(val)})
		if _, isSelf := selfIPs[ipAddr]; isSelf {
			return
		}
		added[val] = struct{}{}
		out = append(out, ipAddr)
	}

	// Phase 1: low host offsets (.1 .. .32), where most mesh tools allocate initial peers.
	for off := uint32(1); off <= 32 && base+off < bcastAddr; off++ {
		addHost(base + off)
	}
	// Phase 2: neighbors near local node IP (+-1..16).
	for _, sh := range selfHosts {
		for d := uint32(1); d <= 16; d++ {
			if sh+d < bcastAddr {
				addHost(sh + d)
			}
			if sh > netAddr+d {
				addHost(sh - d)
			}
		}
	}
	// Phase 3: remaining hosts in ascending order.
	for val := netAddr + 1; val < bcastAddr; val++ {
		addHost(val)
	}
	return out
}


func RunPacedOverlayUnicast(ctx context.Context, addrs []netip.Addr, port int, sendFn func(*net.UDPAddr) bool) {
	if len(addrs) == 0 || port <= 0 || port > 65535 || sendFn == nil {
		return
	}
	const batchSize = 16
	const batchDelay = 15 * time.Millisecond

	for i := 0; i < len(addrs); i += batchSize {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		end := i + batchSize
		if end > len(addrs) {
			end = len(addrs)
		}
		for _, a := range addrs[i:end] {
			if ctx != nil && ctx.Err() != nil {
				return
			}
			ua := &net.UDPAddr{IP: net.IP(a.Unmap().AsSlice()), Port: port}
			if !sendFn(ua) {
				return
			}
		}
		if end < len(addrs) {
			if ctx == nil {
				time.Sleep(batchDelay)
			} else {
				select {
				case <-ctx.Done():
					return
				case <-time.After(batchDelay):
				}
			}
		}
	}
}

func NormalizeOverlayHintIPs(raw []string, maxCount int) []string {
	return normalizeHintIPs(raw, maxCount, false)
}

// NormalizeManualHintIPs normalizes user-entered peer hint IPs while preserving explicit valid unicast IPs.
func NormalizeManualHintIPs(raw []string, maxCount int) []string {
	return normalizeHintIPs(raw, maxCount, true)
}

func normalizeHintIPs(raw []string, maxCount int, allowGlobalUnicast bool) []string {
	if len(raw) == 0 {
		return nil
	}
	if maxCount <= 0 {
		maxCount = maxOverlayHintIPs
	}
	seen := make(map[string]struct{}, len(raw))
	var out []string
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		host, _ := splitHostPortOrIP(trimmed, 0)
		if host == "" {
			host = strings.Trim(trimmed, "[]")
		}
		a, err := netip.ParseAddr(strings.Trim(host, "[]"))
		if err != nil || !a.IsValid() {
			continue
		}
		a = a.Unmap()
		rawIP := net.IP(a.AsSlice())
		allowed := isOverlayCandidateIP(rawIP) || (a.IsLoopback() && hasOverlaySnapshotTestHook())
		if !allowed && allowGlobalUnicast {
			allowed = !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsLinkLocalMulticast() &&
				!a.IsMulticast() && !a.IsUnspecified() && !isFakeIPRange(rawIP) && !(a.Is4() && rawIP.Equal(net.IPv4bcast))
		}
		if !allowed {
			continue
		}
		norm := a.String()
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
			if len(out) >= maxCount {
				break
			}
		}
	}
	return out
}


func ExtractOverlayIPsFromAddrs(addrs []string, snap OverlaySnapshot) []string {
	if len(addrs) == 0 {
		return nil
	}
	var cands []string
	for _, raw := range addrs {
		host, _ := splitHostPortOrIP(strings.TrimSpace(raw), 0)
		if host == "" {
			continue
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if ip == nil {
			continue
		}
		if snap.IsOverlayIP(ip) || isCGNATRFC6598(ip) || isTailscaleULA(ip) {
			cands = append(cands, host)
		}
	}
	return NormalizeOverlayHintIPs(cands, maxOverlayHintIPs)
}

func parseProcOrTextPrefixMask(ip net.IP, maskIP net.IP) (netip.Prefix, bool) {
	a, ok := netIPToNetipAddr(ip)
	if !ok || !a.IsValid() {
		return netip.Prefix{}, false
	}
	if maskIP == nil {
		return netip.Prefix{}, false
	}
	if a.Is4() {
		m4 := maskIP.To4()
		if m4 == nil {
			return netip.Prefix{}, false
		}
		ones, bits := net.IPv4Mask(m4[0], m4[1], m4[2], m4[3]).Size()
		if bits != 32 {
			return netip.Prefix{}, false
		}
		return netip.PrefixFrom(a, ones).Masked(), true
	}
	m16 := maskIP.To16()
	if m16 == nil || len(m16) != 16 {
		return netip.Prefix{}, false
	}
	ones, bits := net.IPMask(m16).Size()
	if bits != 128 {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, ones).Masked(), true
}

func parseTailscaleStatusPeersJSON(raw []byte) []netip.Addr {
	var parsed struct {
		Peer map[string]struct {
			Online       bool     `json:"Online"`
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Peer"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	var out []netip.Addr
	for _, peer := range parsed.Peer {
		if !peer.Online {
			continue
		}
		for _, ipStr := range peer.TailscaleIPs {
			if a, err := netip.ParseAddr(strings.TrimSpace(ipStr)); err == nil && a.IsValid() {
				out = append(out, a.Unmap())
			}
		}
	}
	return out
}


func extractOverlayIPsFromText(text string) []netip.Addr {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var out []netip.Addr
	seen := make(map[netip.Addr]struct{})
	fields := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case ' ', '\t', '\r', '\n', ',', ';', '"', '\'', '[', ']', '{', '}', '(', ')', '|', '/':
			return true
		default:
			return false
		}
	})
	for _, f := range fields {
		clean := strings.TrimSpace(f)
		if clean == "" {
			continue
		}
		if host, portStr, err := net.SplitHostPort(clean); err == nil {
			if _, pErr := strconv.Atoi(portStr); pErr == nil {
				clean = host
			}
		}
		a, err := netip.ParseAddr(clean)
		if err != nil || !a.IsValid() {
			continue
		}
		a = a.Unmap()
		if !isOverlayCandidateIP(net.IP(a.AsSlice())) {
			continue
		}
		if _, ok := seen[a]; !ok {
			seen[a] = struct{}{}
			out = append(out, a)
		}
	}
	return out
}


func appendClassifiedOSInterface(
	snap *OverlaySnapshot,
	name string,
	desc string,
	ifIndex int,
	v6IfIndex int,
	isTunnelHint bool,
	v4s []netip.Prefix,
	v6s []netip.Prefix,
	dnsServers []netip.Addr,
	routes []OverlayRouteEntry,
	neighbors []netip.Addr,
) {
	if snap == nil {
		return
	}
	cls, tag := classifyOverlayAdapter(name, desc, isTunnelHint, v4s, v6s, dnsServers, routes)
	switch cls {
	case InterfaceClassPhysical:
		for _, p := range v4s {
			if p.Bits() >= 8 && p.Bits() <= 30 && !isFakeIPRange(net.IP(p.Addr().AsSlice())) {
				snap.PhysicalV4Subnets = append(snap.PhysicalV4Subnets, p.Masked())
			}
		}
	case InterfaceClassOverlay:
		if len(snap.Interfaces) >= maxOverlayActiveInterfaces {
			return
		}
		snap.Interfaces = append(snap.Interfaces, OverlayInterface{
			Name:        name,
			Description: desc,
			IfIndex:     ifIndex,
			IPv6IfIndex: v6IfIndex,
			Tag:         tag,
			IPv4s:       v4s,
			IPv6s:       v6s,
			Routes:      routes,
			Neighbors:   neighbors,
		})
	}
}

func queryTailscaleUnixSockets(ctx context.Context, sockPaths []string) []netip.Addr {
	for _, sock := range sockPaths {
		if _, err := os.Stat(sock); err != nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		client := &http.Client{
			Transport: &http.Transport{
				DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(dctx, "unix", sock)
				},
			},
			Timeout: 200 * time.Millisecond,
		}
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/status", nil)
		if err != nil {
			cancel()
			continue
		}
		resp, err := client.Do(req)
		if err != nil || resp == nil {
			cancel()
			continue
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		_ = resp.Body.Close()
		cancel()
		if rErr == nil && resp.StatusCode == http.StatusOK {
			if ips := parseTailscaleStatusPeersJSON(body); len(ips) > 0 {
				return ips
			}
		}
	}
	return nil
}

func extractEasyTierPortalArg(args []string) string {
	for i := 0; i < len(args); i++ {
		if (args[i] == "-p" || args[i] == "--rpc-portal") && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], "--rpc-portal=") {
			return strings.TrimPrefix(args[i], "--rpc-portal=")
		}
	}
	return "127.0.0.1:15888"
}
