//go:build !windows && !darwin

package tunnel

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func collectLinuxProcRoutesByIfName() map[string][]OverlayRouteEntry {
	out := make(map[string][]OverlayRouteEntry)
	raw, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return out
	}
	const rtfUp = 0x1
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		if i == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		ifName := fields[0]
		destHex, dErr := strconv.ParseUint(fields[1], 16, 32)
		gwHex, gErr := strconv.ParseUint(fields[2], 16, 32)
		flags, fErr := strconv.ParseUint(fields[3], 16, 32)
		maskHex, mErr := strconv.ParseUint(fields[7], 16, 32)
		if dErr != nil || gErr != nil || fErr != nil || mErr != nil || (flags&rtfUp) == 0 {
			continue
		}
		var db, gb, mb [4]byte
		binary.NativeEndian.PutUint32(db[:], uint32(destHex))
		binary.NativeEndian.PutUint32(gb[:], uint32(gwHex))
		binary.NativeEndian.PutUint32(mb[:], uint32(maskHex))

		dst := netip.AddrFrom4(db)
		gw := netip.AddrFrom4(gb)
		ones, total := net.IPv4Mask(mb[0], mb[1], mb[2], mb[3]).Size()
		if total != 32 {
			continue
		}
		prefix := netip.PrefixFrom(dst, ones).Masked()
		out[ifName] = append(out[ifName], OverlayRouteEntry{
			Prefix:      prefix,
			IsHostRoute: ones == 32 && !dst.IsUnspecified(),
			IsDefault:   isDefaultOrHalfSpacePrefix(prefix),
			Gateway:     gw,
		})
	}
	return out
}

func collectLinuxArpByIfName() map[string][]netip.Addr {
	out := make(map[string][]netip.Addr)
	raw, err := os.ReadFile("/proc/net/arp")
	if err != nil {
		return out
	}
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		if i == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		flags := fields[2]
		if flags == "0x0" {
			continue
		}
		addr, aErr := netip.ParseAddr(strings.TrimSpace(fields[0]))
		if aErr != nil || !addr.IsValid() {
			continue
		}
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() {
			continue
		}
		out[fields[5]] = append(out[fields[5]], addr)
	}
	return out
}

func collectAndroidOverlaySnapshot() OverlaySnapshot {
	snap := OverlaySnapshot{CapturedAt: time.Now()}
	for _, cidr := range getAndroidWifiHint().Subnets {
		if p, err := netip.ParsePrefix(strings.TrimSpace(cidr)); err == nil && p.IsValid() {
			p = p.Masked()
			if p.Addr().Is4() {
				snap.PhysicalV4Subnets = append(snap.PhysicalV4Subnets, p)
			}
		}
	}

	vh := getAndroidVpnHint()
	if vh.NetworkHandle == 0 && len(vh.LocalIPv4s) == 0 && len(vh.Subnets) == 0 && len(vh.HostRoutes) == 0 && len(vh.LocalIPv6s) == 0 {
		return snap
	}
	if vh.HasFakeIp {
		hasKnownMesh := false
		for _, rawV4 := range vh.LocalIPv4s {
			if ip := net.ParseIP(strings.TrimSpace(rawV4)); ip != nil && isCGNATRFC6598(ip) {
				hasKnownMesh = true
				break
			}
		}
		if !hasKnownMesh {
			for _, rawV6 := range vh.LocalIPv6s {
				if ip := net.ParseIP(strings.TrimSpace(rawV6)); ip != nil && isTailscaleULA(ip) {
					hasKnownMesh = true
					break
				}
			}
		}
		if !hasKnownMesh {
			return snap
		}
	}

	var v4s []netip.Prefix
	var v6s []netip.Prefix
	var routes []OverlayRouteEntry
	var dns []netip.Addr

	for _, cidr := range vh.Subnets {
		p, err := netip.ParsePrefix(strings.TrimSpace(cidr))
		if err != nil || !p.IsValid() {
			continue
		}
		routes = append(routes, OverlayRouteEntry{
			Prefix:      p.Masked(),
			IsHostRoute: (p.Addr().Is4() && p.Bits() == 32) || (p.Addr().Is6() && p.Bits() == 128),
			IsDefault:   isDefaultOrHalfSpacePrefix(p),
		})
	}
	for _, rawHost := range vh.HostRoutes {
		a, err := netip.ParseAddr(strings.TrimSpace(rawHost))
		if err != nil || !a.IsValid() {
			continue
		}
		a = a.Unmap()
		bits := 32
		if a.Is6() {
			bits = 128
		}
		routes = append(routes, OverlayRouteEntry{
			Prefix:      netip.PrefixFrom(a, bits),
			IsHostRoute: true,
		})
	}
	for _, rawV4 := range vh.LocalIPv4s {
		a, err := netip.ParseAddr(strings.TrimSpace(rawV4))
		if err != nil || !a.IsValid() {
			continue
		}
		a = a.Unmap()
		if !a.Is4() {
			continue
		}
		matchedBits := 32
		for _, r := range routes {
			if !r.IsDefault && !isDefaultOrHalfSpacePrefix(r.Prefix) && r.Prefix.Addr().Is4() && r.Prefix.Contains(a) {
				if r.Prefix.Bits() < matchedBits {
					matchedBits = r.Prefix.Bits()
				}
			}
		}
		v4s = append(v4s, netip.PrefixFrom(a, matchedBits))
	}
	for _, rawV6 := range vh.LocalIPv6s {
		a, err := netip.ParseAddr(strings.TrimSpace(rawV6))
		if err != nil || !a.IsValid() {
			continue
		}
		a = a.Unmap()
		if !a.Is6() {
			continue
		}
		v6s = append(v6s, netip.PrefixFrom(a, 128))
	}
	for _, rawDns := range vh.DnsServers {
		if a, err := netip.ParseAddr(strings.TrimSpace(rawDns)); err == nil && a.IsValid() {
			dns = append(dns, a.Unmap())
		}
	}

	ifName := vh.InterfaceName
	if ifName == "" {
		ifName = "android-vpn"
	}
	cls, tag := classifyOverlayAdapter(ifName, "", true, v4s, v6s, dns, routes)
	if cls != InterfaceClassOverlay {
		return snap
	}
	snap.Interfaces = append(snap.Interfaces, OverlayInterface{
		Name:             ifName,
		Tag:              tag,
		IPv4s:            v4s,
		IPv6s:            v6s,
		Routes:           routes,
		AndroidNetHandle: vh.NetworkHandle,
	})
	return snap
}

func collectOSOverlaySnapshot() OverlaySnapshot {
	if runtime.GOOS == "android" {
		return collectAndroidOverlaySnapshot()
	}

	snap := OverlaySnapshot{CapturedAt: time.Now()}
	ifaces, err := net.Interfaces()
	if err != nil {
		return snap
	}
	routesByIf := collectLinuxProcRoutesByIfName()
	arpByIf := collectLinuxArpByIfName()

	for _, ifc := range ifaces {
		if (ifc.Flags&net.FlagUp) == 0 || (ifc.Flags&net.FlagLoopback) != 0 {
			continue
		}
		addrs, aErr := ifc.Addrs()
		if aErr != nil {
			continue
		}
		var v4s []netip.Prefix
		var v6s []netip.Prefix
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet == nil || ipNet.IP == nil {
				continue
			}
			p, pOk := parseProcOrTextPrefixMask(ipNet.IP, net.IP(ipNet.Mask))
			if !pOk {
				continue
			}
			addr := p.Addr().Unmap()
			if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() {
				continue
			}
			if addr.Is4() {
				v4s = append(v4s, netip.PrefixFrom(addr, p.Bits()))
			} else {
				v6s = append(v6s, netip.PrefixFrom(addr, p.Bits()))
			}
		}
		routes := routesByIf[ifc.Name]
		neighbors := arpByIf[ifc.Name]
		isTunnelHint := isGenericTunnelKeyword(ifc.Name)
		appendClassifiedOSInterface(&snap, ifc.Name, "", ifc.Index, 0, isTunnelHint, v4s, v6s, nil, routes, neighbors)
	}
	return snap
}

func collectDesktopOverlayProviderIPs(ctx context.Context, snap OverlaySnapshot) []netip.Addr {
	if runtime.GOOS == "android" || len(snap.Interfaces) == 0 {
		return nil
	}
	var out []netip.Addr
	out = append(out, queryTailscaleUnixSockets(ctx, []string{
		"/var/run/tailscale/tailscaled.sock",
		"/run/tailscale/tailscaled.sock",
	})...)

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return out
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		if _, pErr := strconv.Atoi(ent.Name()); pErr != nil {
			continue
		}
		cmdRaw, cErr := os.ReadFile(filepath.Join("/proc", ent.Name(), "cmdline"))
		if cErr != nil || len(cmdRaw) == 0 {
			continue
		}
		args := strings.Split(strings.TrimRight(string(cmdRaw), "\x00"), "\x00")
		if len(args) == 0 {
			continue
		}
		base := strings.ToLower(filepath.Base(args[0]))
		if base != "easytier-core" && base != "easytier-gui" {
			continue
		}
		exePath, eErr := os.Readlink(filepath.Join("/proc", ent.Name(), "exe"))
		if eErr != nil || exePath == "" {
			continue
		}
		cli := filepath.Join(filepath.Dir(exePath), "easytier-cli")
		if _, sErr := os.Stat(cli); sErr != nil {
			continue
		}
		portal := extractEasyTierPortalArg(args[1:])
		cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		raw, rErr := exec.CommandContext(cctx, cli, "-p", portal, "-o", "json", "peer").Output()
		cancel()
		if rErr == nil {
			out = append(out, extractOverlayIPsFromText(string(raw))...)
		}
	}
	return out
}
