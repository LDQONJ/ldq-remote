//go:build darwin

package tunnel

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

const (
	darwinIPBoundIF       = 25         // IP_BOUND_IF (<netinet/in.h>)
	darwinIPv6BoundIF     = 125        // IPV6_BOUND_IF (<netinet6/in6.h>)
	darwinSIOCGIFAFLAGIN6 = 0xc1206949 // SIOCGIFAFLAG_IN6 (<netinet6/in6_var.h>)
	darwinIN6IFFAnycast   = 0x0001
	darwinIN6IFFTentative = 0x0002
	darwinIN6IFFDupl      = 0x0004
	darwinIN6IFFDetached  = 0x0008
	darwinIN6IFFDeprec    = 0x0010
	darwinIN6IFFTemp      = 0x0080
	darwinIN6IFFSecured   = 0x0400
	darwinRTFUp           = 0x1
	darwinRTFGateway      = 0x2
	darwinRTFIfScope      = 0x1000000
	darwinIn6IfreqSize    = 288
	darwinIn6IfreqIfruOff = 16
	darwinSockaddrIn6Len  = 28
	darwinAFInet6         = 30
)

type NetworkInterfaceInfo struct {
	Name        string `json:"name"`
	IP          string `json:"ip"`
	Family      string `json:"family"`
	IsVirtual   bool   `json:"isVirtual"`
	Recommended bool   `json:"recommended"`
}

func listenUDP6Strict(laddr *net.UDPAddr) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var setErr error
			if err := c.Control(func(fd uintptr) {
				setErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 1)
			}); err != nil {
				return err
			}
			return setErr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp6", laddr.String())
	if err != nil {
		return nil, err
	}
	uc, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, fmt.Errorf("unexpected packet conn %T", pc)
	}
	return uc, nil
}

func applyDarwinBypassSocketOptions(conn *net.UDPConn, ip net.IP, ifIndex int) error {
	if conn == nil || ifIndex <= 0 || (ip != nil && ip.IsLoopback()) {
		return nil
	}
	rc, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var sockErr error
	if err := rc.Control(func(fd uintptr) {
		if ip != nil && ip.To4() == nil {
			sockErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, darwinIPv6BoundIF, ifIndex)
			return
		}
		sockErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, darwinIPBoundIF, ifIndex)
	}); err != nil {
		return err
	}
	return sockErr
}

func fetchDarwinDefaultRouteRanks() (def4 map[int]int, def6 map[int]int, primaryGW4 net.IP, primaryGWIfIdx4 int) {
	def4 = make(map[int]int)
	def6 = make(map[int]int)
	raw, err := route.FetchRIB(unix.AF_UNSPEC, route.RIBTypeRoute, 0)
	if err != nil {
		return def4, def6, nil, 0
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, raw)
	if err != nil {
		return def4, def6, nil, 0
	}

	ifaces, _ := net.Interfaces()
	virtByIdx := make(map[int]bool, len(ifaces))
	for _, ifc := range ifaces {
		if (ifc.Flags&net.FlagUp) == 0 || (ifc.Flags&net.FlagLoopback) != 0 || isVirtualInterfaceName(ifc.Name) {
			virtByIdx[ifc.Index] = true
		}
	}

	var v4Cands []darwinDefaultRouteCandidate
	for _, msg := range msgs {
		rm, ok := msg.(*route.RouteMessage)
		if !ok || rm == nil || (rm.Flags&darwinRTFUp) == 0 || rm.Index <= 0 || virtByIdx[rm.Index] {
			continue
		}
		if len(rm.Addrs) <= unix.RTAX_NETMASK {
			continue
		}
		dstAddr := rm.Addrs[unix.RTAX_DST]
		maskAddr := rm.Addrs[unix.RTAX_NETMASK]
		var gwAddr route.Addr
		if len(rm.Addrs) > unix.RTAX_GATEWAY {
			gwAddr = rm.Addrs[unix.RTAX_GATEWAY]
		}
		isIfScope := (rm.Flags & darwinRTFIfScope) != 0
		isGW := (rm.Flags & darwinRTFGateway) != 0
		rank := 2
		if isIfScope {
			rank = 1
		}

		switch dst := dstAddr.(type) {
		case *route.Inet4Addr:
			if dst.IP != [4]byte{0, 0, 0, 0} {
				continue
			}
			if maskAddr != nil {
				if m4, ok := maskAddr.(*route.Inet4Addr); ok && m4.IP != [4]byte{0, 0, 0, 0} {
					continue
				}
			}
			if rank > def4[rm.Index] {
				def4[rm.Index] = rank
			}
			var gwIP net.IP
			if g4, ok := gwAddr.(*route.Inet4Addr); ok {
				candGW := net.IPv4(g4.IP[0], g4.IP[1], g4.IP[2], g4.IP[3]).To4()
				if candGW != nil && !candGW.IsUnspecified() && !candGW.IsLoopback() {
					gwIP = candGW
				}
			}
			v4Cands = append(v4Cands, darwinDefaultRouteCandidate{
				ifIndex:   rm.Index,
				family:    unix.AF_INET,
				gateway:   gwIP,
				isGateway: isGW && gwIP != nil,
				isIfScope: isIfScope,
			})
		case *route.Inet6Addr:
			var zero6 [16]byte
			if dst.IP != zero6 {
				continue
			}
			if maskAddr != nil {
				if m6, ok := maskAddr.(*route.Inet6Addr); ok && m6.IP != zero6 {
					continue
				}
			}
			if rank > def6[rm.Index] {
				def6[rm.Index] = rank
			}
		}
	}
	primaryGWIfIdx4, primaryGW4 = selectBestDarwinDefaultRoute(v4Cands, unix.AF_INET, true)
	return def4, def6, primaryGW4, primaryGWIfIdx4
}

func queryDarwinIPv6Flags(ctlFD int, ifName string, ip net.IP) (uint32, bool) {
	if ctlFD < 0 || ip == nil {
		return 0, false
	}
	v6 := ip.To16()
	if v6 == nil || ip.To4() != nil || len(ifName) == 0 || len(ifName) >= 16 {
		return 0, false
	}
	var req [darwinIn6IfreqSize]byte
	copy(req[:15], ifName)
	sa := req[darwinIn6IfreqIfruOff : darwinIn6IfreqIfruOff+darwinSockaddrIn6Len]
	sa[0] = darwinSockaddrIn6Len
	sa[1] = darwinAFInet6
	copy(sa[8:24], v6)

	_, _, errno := unix.Syscall(
		unix.SYS_IOCTL,
		uintptr(ctlFD),
		uintptr(darwinSIOCGIFAFLAGIN6),
		uintptr(unsafe.Pointer(&req[0])),
	)
	if errno != 0 {
		return 0, false
	}
	flags := binary.NativeEndian.Uint32(req[darwinIn6IfreqIfruOff : darwinIn6IfreqIfruOff+4])
	return flags, true
}

// preferredDarwinIPv6PrefixForInterface lets the kernel pick the active default
// IPv6 source address for an outbound path via IPV6_BOUND_IF (UDP connect sends
// zero network packets) so multi-prefix SLAAC NICs prefer the active prefix.
func preferredDarwinIPv6PrefixForInterface(ifIndex int) (prefix [8]byte, ok bool) {
	if ifIndex <= 0 {
		return prefix, false
	}
	fd, err := unix.Socket(unix.AF_INET6, unix.SOCK_DGRAM, 0)
	if err != nil {
		return prefix, false
	}
	defer unix.Close(fd)
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, darwinIPv6BoundIF, ifIndex); err != nil {
		return prefix, false
	}
	probes := [][16]byte{
		// Public DNS IPv6 literals across major Chinese/global backbones (connect sends no packets).
		{0x24, 0x00, 0x32, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1},
		{0x20, 0x01, 0x48, 0x60, 0x48, 0x60, 0, 0, 0, 0, 0, 0, 0, 0, 0x88, 0x88},
	}
	for _, dst := range probes {
		sa := &unix.SockaddrInet6{Port: 53, Addr: dst}
		if err := unix.Connect(fd, sa); err != nil {
			continue
		}
		lsa, gErr := unix.Getsockname(fd)
		if gErr != nil {
			continue
		}
		s6, okS := lsa.(*unix.SockaddrInet6)
		if !okS {
			continue
		}
		srcIP := net.IP(s6.Addr[:])
		if isGlobalUnicastIPv6(srcIP) {
			copy(prefix[:], srcIP.To16()[:8])
			return prefix, true
		}
	}
	return prefix, false
}

func snapshotDarwinInterfaces() ([]darwinAdapterSnapshot, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	def4, def6, _, _ := fetchDarwinDefaultRouteRanks()
	ctlFD, _ := unix.Socket(unix.AF_INET6, unix.SOCK_DGRAM, 0)
	if ctlFD >= 0 {
		defer unix.Close(ctlFD)
	}

	snaps := make([]darwinAdapterSnapshot, 0, len(ifaces))
	for _, ifc := range ifaces {
		isUp := (ifc.Flags & net.FlagUp) != 0
		isLoopback := (ifc.Flags & net.FlagLoopback) != 0
		isVirt := isVirtualInterfaceName(ifc.Name)
		if !isUp || isLoopback {
			continue
		}
		addrs, aErr := ifc.Addrs()
		if aErr != nil {
			continue
		}
		var prefIPv6 net.IP
		if !isVirt && (def6[ifc.Index] > 0 || def4[ifc.Index] > 0) {
			if prefPrefix, ok := preferredDarwinIPv6PrefixForInterface(ifc.Index); ok {
				prefIPv6 = make(net.IP, net.IPv6len)
				copy(prefIPv6, prefPrefix[:])
			}
		}

		snap := darwinAdapterSnapshot{
			name:      ifc.Name,
			ifIndex:   ifc.Index,
			isUp:      isUp,
			isVirtual: isVirt,
			default4:  def4[ifc.Index],
			default6:  def6[ifc.Index],
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			if v4 := ipNet.IP.To4(); v4 != nil {
				if !v4.IsLoopback() && !v4.IsLinkLocalUnicast() && !v4.IsUnspecified() {
					snap.ipv4s = append(snap.ipv4s, v4.String())
				}
				continue
			}
			if !isGlobalUnicastIPv6(ipNet.IP) {
				continue
			}
			entry := darwinIPv6Addr{
				ip:              normalizeIPString(ipNet.IP),
				preferredPrefix: prefIPv6 != nil && sameIPv6Prefix64(ipNet.IP, prefIPv6),
			}
			if flags, okF := queryDarwinIPv6Flags(ctlFD, ifc.Name, ipNet.IP); okF {
				entry.anycast = (flags & darwinIN6IFFAnycast) != 0
				entry.tentative = (flags & darwinIN6IFFTentative) != 0
				entry.duplicated = (flags & darwinIN6IFFDupl) != 0
				entry.detached = (flags & darwinIN6IFFDetached) != 0
				entry.deprecated = (flags & darwinIN6IFFDeprec) != 0
				entry.temporary = (flags & darwinIN6IFFTemp) != 0
				entry.secured = (flags & darwinIN6IFFSecured) != 0
			}
			snap.ipv6s = append(snap.ipv6s, entry)
		}
		if len(snap.ipv4s) > 0 || len(snap.ipv6s) > 0 {
			snaps = append(snaps, snap)
		}
	}
	return snaps, nil
}

func ListBindableIPv4s() ([]NetworkInterfaceInfo, error) {
	all, err := ListBindableInterfaces()
	if err != nil {
		return nil, err
	}
	out := make([]NetworkInterfaceInfo, 0, len(all))
	for _, it := range all {
		if it.Family == "ipv4" {
			out = append(out, it)
		}
	}
	return out, nil
}

func ListBindableInterfaces() ([]NetworkInterfaceInfo, error) {
	snaps, err := snapshotDarwinInterfaces()
	if err != nil {
		return nil, err
	}
	rec4 := selectDarwinDefaultIPv4FromSnapshots(snaps)
	rec6 := selectDarwinDefaultIPv6FromSnapshots(snaps, rec4)
	var list []NetworkInterfaceInfo
	for _, s := range snaps {
		for _, raw := range s.ipv4s {
			v4 := net.ParseIP(strings.TrimSpace(raw)).To4()
			if v4 == nil {
				continue
			}
			ipStr := v4.String()
			isVirt := s.isVirtual || isVirtualClashOrCGNATRange(v4)
			list = append(list, NetworkInterfaceInfo{
				Name:        s.name,
				IP:          ipStr,
				Family:      "ipv4",
				IsVirtual:   isVirt,
				Recommended: !isVirt && ipStr == rec4,
			})
		}
		for _, a := range s.ipv6s {
			ipStr := a.ip
			if ipStr == "" {
				continue
			}
			if _, ok := rankDarwinIPv6Addr(a); !ok {
				continue
			}
			list = append(list, NetworkInterfaceInfo{
				Name:        s.name,
				IP:          ipStr,
				Family:      "ipv6",
				IsVirtual:   s.isVirtual,
				Recommended: !s.isVirtual && ipStr == rec6,
			})
		}
	}
	return list, nil
}

func listenUDPWithBind(bindIP string) (*net.UDPConn, string, error) {
	snaps, _ := snapshotDarwinInterfaces()
	return listenUDPWithBindSnapshots(bindIP, snaps)
}

func listenUDPWithBindSnapshots(bindIP string, snaps []darwinAdapterSnapshot) (*net.UDPConn, string, error) {
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if resolved == "" || strings.EqualFold(resolved, "auto") {
		if pref := selectDarwinDefaultIPv4FromSnapshots(snaps); pref != "" {
			if pIP := net.ParseIP(pref).To4(); pIP != nil {
				if conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: pIP, Port: 0}); err == nil {
					if ifIdx := findDarwinInterfaceIndexFromSnapshots(snaps, pIP); ifIdx > 0 {
						_ = applyDarwinBypassSocketOptions(conn, pIP, ifIdx)
					}
					return conn, pIP.String(), nil
				}
			}
		}
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
		return conn, "", err
	}
	parsed := net.ParseIP(resolved).To4()
	if parsed == nil {
		return nil, "", fmt.Errorf("invalid IPv4 bind address %q", resolved)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: parsed, Port: 0})
	if err != nil {
		return nil, "", err
	}
	if !parsed.IsLoopback() {
		if ifIdx := findDarwinInterfaceIndexFromSnapshots(snaps, parsed); ifIdx > 0 {
			_ = applyDarwinBypassSocketOptions(conn, parsed, ifIdx)
		}
	}
	return conn, parsed.String(), nil
}

func listenUDP6WithBind(bindIP string, snaps []darwinAdapterSnapshot, pref4 string) (*net.UDPConn, string, error) {
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if resolved == "" || strings.EqualFold(resolved, "auto") {
		if pref := selectDarwinDefaultIPv6FromSnapshots(snaps, pref4); pref != "" {
			if pIP := net.ParseIP(pref); pIP != nil && pIP.To4() == nil {
				if conn, err := listenUDP6Strict(&net.UDPAddr{IP: pIP, Port: 0}); err == nil {
					if ifIdx := findDarwinInterfaceIndexFromSnapshots(snaps, pIP); ifIdx > 0 {
						_ = applyDarwinBypassSocketOptions(conn, pIP, ifIdx)
					}
					return conn, normalizeIPString(pIP), nil
				}
			}
		}
		conn, err := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6unspecified, Port: 0})
		return conn, "", err
	}
	parsed := net.ParseIP(resolved)
	if parsed == nil || parsed.To4() != nil {
		return nil, "", fmt.Errorf("invalid IPv6 bind address %q", resolved)
	}
	conn, err := listenUDP6Strict(&net.UDPAddr{IP: parsed, Port: 0})
	if err != nil {
		return nil, "", err
	}
	if !parsed.IsLoopback() {
		if ifIdx := findDarwinInterfaceIndexFromSnapshots(snaps, parsed); ifIdx > 0 {
			_ = applyDarwinBypassSocketOptions(conn, parsed, ifIdx)
		}
	}
	return conn, normalizeIPString(parsed), nil
}

func listenDualStackWithPreferredPorts(bindIP string, wantV4, wantV6 bool, _, _ int) (*net.UDPConn, *net.UDPConn, string, string, error) {
	return listenDualStackWithBind(bindIP, wantV4, wantV6)
}

func listenDualStackWithBind(bindIP string, wantV4, wantV6 bool) (*net.UDPConn, *net.UDPConn, string, string, error) {
	snaps, _ := snapshotDarwinInterfaces()
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if resolved != "" && !strings.EqualFold(resolved, "auto") {
		parsed := net.ParseIP(resolved)
		if parsed == nil {
			return nil, nil, "", "", fmt.Errorf("invalid bind address %q", bindIP)
		}
		if v4 := parsed.To4(); v4 != nil {
			if !wantV4 {
				return nil, nil, "", "", fmt.Errorf("bind address %q is IPv4 but v4 transport disabled", bindIP)
			}
			c4, b4, err := listenUDPWithBindSnapshots(resolved, snaps)
			if err != nil {
				return nil, nil, "", "", err
			}
			var c6 *net.UDPConn
			var b6 string
			if wantV6 && !v4.IsLoopback() {
				if v6 := findDarwinMatchingIPv6FromSnapshots(snaps, v4); v6 != "" {
					if uc6, ub6, e6 := listenUDP6WithBind(v6, snaps, v4.String()); e6 == nil {
						c6 = uc6
						b6 = ub6
					}
				}
			}
			return c4, c6, b4, b6, nil
		}
		if !wantV6 {
			return nil, nil, "", "", fmt.Errorf("bind address %q is IPv6 but v6 transport disabled", bindIP)
		}
		c6, b6, err := listenUDP6WithBind(resolved, snaps, "")
		if err != nil {
			return nil, nil, "", "", err
		}
		return nil, c6, "", b6, nil
	}

	var (
		c4 *net.UDPConn
		c6 *net.UDPConn
		b4 string
		b6 string
		e4 error
		e6 error
	)
	pref4 := ""
	if wantV4 {
		c4, b4, e4 = listenUDPWithBindSnapshots("auto", snaps)
		pref4 = b4
	} else {
		pref4 = selectDarwinDefaultIPv4FromSnapshots(snaps)
	}
	if wantV6 {
		c6, b6, e6 = listenUDP6WithBind("auto", snaps, pref4)
	}
	if c4 == nil && c6 == nil {
		if e4 != nil {
			return nil, nil, "", "", e4
		}
		return nil, nil, "", "", e6
	}
	return c4, c6, b4, b6, nil
}

func desiredAutoBindIPs(bindIP string, wantV4, wantV6 bool) (wantIPv4, wantIPv6 string, trackV4, trackV6 bool) {
	snaps, _ := snapshotDarwinInterfaces()
	return desiredDarwinAutoBindIPsFromSnapshots(snaps, bindIP, wantV4, wantV6)
}
