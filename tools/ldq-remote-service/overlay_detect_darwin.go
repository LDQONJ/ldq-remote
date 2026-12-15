//go:build darwin

package tunnel

import (
	"context"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func collectDarwinRoutesByIfIndex() map[int][]OverlayRouteEntry {
	out := make(map[int][]OverlayRouteEntry)
	raw, err := route.FetchRIB(unix.AF_UNSPEC, route.RIBTypeRoute, 0)
	if err != nil {
		return out
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, raw)
	if err != nil {
		return out
	}
	for _, msg := range msgs {
		rm, ok := msg.(*route.RouteMessage)
		if !ok || rm == nil || (rm.Flags&darwinRTFUp) == 0 || rm.Index <= 0 {
			continue
		}
		if len(rm.Addrs) <= unix.RTAX_DST {
			continue
		}
		var maskAddr route.Addr
		if len(rm.Addrs) > unix.RTAX_NETMASK {
			maskAddr = rm.Addrs[unix.RTAX_NETMASK]
		}
		var gwAddr route.Addr
		if len(rm.Addrs) > unix.RTAX_GATEWAY {
			gwAddr = rm.Addrs[unix.RTAX_GATEWAY]
		}

		switch dst := rm.Addrs[unix.RTAX_DST].(type) {
		case *route.Inet4Addr:
			addr := netip.AddrFrom4(dst.IP)
			bits := 32
			if maskAddr != nil {
				if m4, okM := maskAddr.(*route.Inet4Addr); okM {
					ones, total := net.IPv4Mask(m4.IP[0], m4.IP[1], m4.IP[2], m4.IP[3]).Size()
					if total == 32 {
						bits = ones
					}
				}
			}
			prefix := netip.PrefixFrom(addr, bits).Masked()
			var gw netip.Addr
			if g4, okG := gwAddr.(*route.Inet4Addr); okG {
				gw = netip.AddrFrom4(g4.IP)
			}
			out[rm.Index] = append(out[rm.Index], OverlayRouteEntry{
				Prefix:      prefix,
				IsHostRoute: bits == 32 && !addr.IsUnspecified(),
				IsDefault:   isDefaultOrHalfSpacePrefix(prefix),
				Gateway:     gw,
			})
		case *route.Inet6Addr:
			addr := netip.AddrFrom16(dst.IP).Unmap()
			bits := 128
			if maskAddr != nil {
				if m6, okM := maskAddr.(*route.Inet6Addr); okM {
					ones, total := net.IPMask(m6.IP[:]).Size()
					if total == 128 {
						bits = ones
					}
				}
			}
			prefix := netip.PrefixFrom(addr, bits).Masked()
			var gw netip.Addr
			if g6, okG := gwAddr.(*route.Inet6Addr); okG {
				gw = netip.AddrFrom16(g6.IP).Unmap()
			}
			out[rm.Index] = append(out[rm.Index], OverlayRouteEntry{
				Prefix:      prefix,
				IsHostRoute: bits == 128 && !addr.IsUnspecified(),
				IsDefault:   isDefaultOrHalfSpacePrefix(prefix),
				Gateway:     gw,
			})
		}
	}
	return out
}

func collectOSOverlaySnapshot() OverlaySnapshot {
	snap := OverlaySnapshot{CapturedAt: time.Now()}
	ifaces, err := net.Interfaces()
	if err != nil {
		return snap
	}
	routesByIf := collectDarwinRoutesByIfIndex()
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
		routes := routesByIf[ifc.Index]
		isTunnelHint := strings.HasPrefix(strings.ToLower(ifc.Name), "utun") || isGenericTunnelKeyword(ifc.Name)
		appendClassifiedOSInterface(&snap, ifc.Name, "", ifc.Index, 0, isTunnelHint, v4s, v6s, nil, routes, nil)
	}
	return snap
}

func collectDesktopOverlayProviderIPs(ctx context.Context, snap OverlaySnapshot) []netip.Addr {
	if len(snap.Interfaces) == 0 {
		return nil
	}
	var out []netip.Addr
	if ips := queryTailscaleUnixSockets(ctx, []string{
		"/var/run/tailscale/tailscaled.sock",
		"/run/tailscale/tailscaled.sock",
	}); len(ips) > 0 {
		out = append(out, ips...)
	} else {
		cli := "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
		if _, err := os.Stat(cli); err == nil {
			cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			raw, rErr := exec.CommandContext(cctx, cli, "status", "--json").Output()
			cancel()
			if rErr == nil {
				out = append(out, parseTailscaleStatusPeersJSON(raw)...)
			}
		}
	}

	psCtx, psCancel := context.WithTimeout(ctx, 180*time.Millisecond)
	psOut, psErr := exec.CommandContext(psCtx, "ps", "-eo", "pid,args").Output()
	psCancel()
	if psErr == nil {
		for _, line := range strings.Split(string(psOut), "\n") {
			lower := strings.ToLower(line)
			if !strings.Contains(lower, "easytier-core") && !strings.Contains(lower, "easytier-gui") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			exePath := fields[1]
			cli := filepath.Join(filepath.Dir(exePath), "easytier-cli")
			if _, sErr := os.Stat(cli); sErr != nil {
				continue
			}
			portal := extractEasyTierPortalArg(fields[2:])
			cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			raw, rErr := exec.CommandContext(cctx, cli, "-p", portal, "-o", "json", "peer").Output()
			cancel()
			if rErr == nil {
				out = append(out, extractOverlayIPsFromText(string(raw))...)
			}
		}
	}
	return out
}
