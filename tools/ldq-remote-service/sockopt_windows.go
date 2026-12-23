//go:build windows

package tunnel

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ipUnicastIf   = 31 // IP_UNICAST_IF (IPPROTO_IP), expects big-endian interface index
	ipv6UnicastIf = 31 // IPV6_UNICAST_IF (IPPROTO_IPV6), expects host-endian interface index
)

func listenUDP6Strict(laddr *net.UDPAddr) (*net.UDPConn, error) {
	if laddr == nil {
		laddr = &net.UDPAddr{IP: net.IPv6unspecified, Port: 0}
	}
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				sockErr = syscall.SetsockoptInt(syscall.Handle(fd), windows.IPPROTO_IPV6, windows.IPV6_V6ONLY, 1)
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp6", laddr.String())
	if err != nil {
		return nil, err
	}
	uc, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, fmt.Errorf("unexpected packet conn type %T", pc)
	}
	return uc, nil
}

func applyBypassSocketOptions(conn *net.UDPConn, ip net.IP, ifIndex int) error {
	if ifIndex <= 0 || ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return nil
	}
	rawConn, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var sockErr error
	if ip.To4() != nil {
		var idxBuf [4]byte
		// Windows IP_UNICAST_IF expects the 32-bit interface index in network byte order (big-endian).
		binary.BigEndian.PutUint32(idxBuf[:], uint32(ifIndex))
		val := *(*int32)(unsafe.Pointer(&idxBuf[0]))
		if ctrlErr := rawConn.Control(func(fd uintptr) {
			sockErr = syscall.SetsockoptInt(syscall.Handle(fd), windows.IPPROTO_IP, ipUnicastIf, int(val))
		}); ctrlErr != nil {
			return ctrlErr
		}
		if sockErr != nil {
			return fmt.Errorf("setsockopt IP_UNICAST_IF(ifIndex=%d): %w", ifIndex, sockErr)
		}
		return nil
	}

	// Windows IPV6_UNICAST_IF expects the 32-bit interface index in host byte order.
	if ctrlErr := rawConn.Control(func(fd uintptr) {
		sockErr = syscall.SetsockoptInt(syscall.Handle(fd), windows.IPPROTO_IPV6, ipv6UnicastIf, ifIndex)
	}); ctrlErr != nil {
		return ctrlErr
	}
	if sockErr != nil {
		return fmt.Errorf("setsockopt IPV6_UNICAST_IF(ifIndex=%d): %w", ifIndex, sockErr)
	}
	return nil
}

func listenUDPWithBind(bindIP string) (*net.UDPConn, string, error) {
	return listenUDPWithBindPort(bindIP, 0)
}

func listenUDPWithBindPort(bindIP string, preferredPort int) (*net.UDPConn, string, error) {
	resolvedIP := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if strings.EqualFold(resolvedIP, "auto") || resolvedIP == "" {
		resolvedIP = selectDefaultPhysicalIPv4()
	}
	tryListen := func(ip net.IP) (*net.UDPConn, error) {
		if preferredPort > 0 && preferredPort <= 65535 {
			if c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: preferredPort}); err == nil {
				return c, nil
			}
		}
		return net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: 0})
	}
	if resolvedIP == "" {
		conn, err := tryListen(net.IPv4zero)
		return conn, "", err
	}
	parsed := net.ParseIP(resolvedIP).To4()
	if parsed == nil {
		return nil, "", fmt.Errorf("invalid IPv4 bind address %q", resolvedIP)
	}
	ifIdx := findInterfaceIndex(parsed)
	conn, err := tryListen(parsed)
	if err != nil {
		return nil, "", err
	}
	if err := applyBypassSocketOptions(conn, parsed, ifIdx); err != nil {
		_ = conn.Close()
		return nil, "", err
	}
	return conn, parsed.String(), nil
}

func listenUDP6WithBind(bindIP string) (*net.UDPConn, string, error) {
	return listenUDP6WithBindPort(bindIP, 0)
}

func listenUDP6WithBindPort(bindIP string, preferredPort int) (*net.UDPConn, string, error) {
	resolvedIP := strings.Trim(strings.TrimSpace(bindIP), "[]")
	var parsed net.IP
	if strings.EqualFold(resolvedIP, "auto") || resolvedIP == "" {
		if g := selectDefaultPhysicalIPv6(); g != "" {
			parsed = net.ParseIP(g)
		}
	} else {
		parsed = net.ParseIP(resolvedIP)
		if parsed == nil || parsed.To4() != nil {
			return nil, "", fmt.Errorf("invalid IPv6 bind address %q", bindIP)
		}
	}
	tryListen6 := func(ip net.IP) (*net.UDPConn, error) {
		if preferredPort > 0 && preferredPort <= 65535 {
			if c, err := listenUDP6Strict(&net.UDPAddr{IP: ip, Port: preferredPort}); err == nil {
				return c, nil
			}
		}
		return listenUDP6Strict(&net.UDPAddr{IP: ip, Port: 0})
	}
	if parsed == nil {
		// Still bind [::]:0 strictly v6-only so loopback/local IPv6 connections can bind cleanly;
		// without a physical GUA IPv6 we do not advertise public IPv6 candidates.
		conn, err := tryListen6(net.IPv6unspecified)
		return conn, "", err
	}
	ifIdx := findInterfaceIndex(parsed)
	conn, err := tryListen6(parsed)
	if err != nil {
		return nil, "", err
	}
	if err := applyBypassSocketOptions(conn, parsed, ifIdx); err != nil {
		_ = conn.Close()
		return nil, "", err
	}
	return conn, normalizeIPString(parsed), nil
}

func listenDualStackWithBind(bindIP string, wantV4, wantV6 bool) (*net.UDPConn, *net.UDPConn, string, string, error) {
	return listenDualStackWithPreferredPorts(bindIP, wantV4, wantV6, 0, 0)
}

func listenDualStackWithPreferredPorts(bindIP string, wantV4, wantV6 bool, prefV4, prefV6 int) (*net.UDPConn, *net.UDPConn, string, string, error) {
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if resolved != "" && !strings.EqualFold(resolved, "auto") {
		parsed := net.ParseIP(resolved)
		if parsed == nil {
			return nil, nil, "", "", fmt.Errorf("invalid bind address %q", bindIP)
		}
		if parsed.To4() != nil {
			var c4 *net.UDPConn
			var b4 string
			if wantV4 {
				var err error
				c4, b4, err = listenUDPWithBindPort(resolved, prefV4)
				if err != nil {
					return nil, nil, "", "", err
				}
			}
			// When explicit physical IPv4 NIC is pinned, also enable matching NIC's global IPv6 if present.
			var c6 *net.UDPConn
			var b6 string
			if wantV6 && !parsed.IsLoopback() {
				if v6 := findMatchingInterfaceIPv6(parsed); v6 != "" {
					if uc6, ub6, e6 := listenUDP6WithBindPort(v6, prefV6); e6 == nil {
						c6, b6 = uc6, ub6
					}
				} else if uc6, e6 := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6unspecified, Port: 0}); e6 == nil {
					c6, b6 = uc6, ""
				}
			}
			if c4 == nil && c6 == nil {
				return nil, nil, "", "", fmt.Errorf("failed to bind any UDP transport for %q", bindIP)
			}
			return c4, c6, b4, b6, nil
		}
		if !wantV6 {
			return nil, nil, "", "", fmt.Errorf("bind address %q is IPv6 but v6 transport disabled", bindIP)
		}
		c6, b6, err := listenUDP6WithBindPort(resolved, prefV6)
		if err != nil {
			return nil, nil, "", "", err
		}
		return nil, c6, "", b6, nil
	}

	var (
		c4, c6 *net.UDPConn
		b4, b6 string
		e4, e6 error
	)
	if wantV4 {
		c4, b4, e4 = listenUDPWithBindPort("auto", prefV4)
	}
	if wantV6 {
		c6, b6, e6 = listenUDP6WithBindPort("auto", prefV6)
	}
	if c4 == nil && c6 == nil {
		if e4 != nil {
			return nil, nil, "", "", e4
		}
		return nil, nil, "", "", e6
	}
	return c4, c6, b4, b6, nil
}

type NetworkInterfaceInfo struct {
	Name        string `json:"name"`
	IP          string `json:"ip"`
	Family      string `json:"family,omitempty"`
	IsVirtual   bool   `json:"isVirtual"`
	Recommended bool   `json:"recommended"`
}

type windowsAdapterSnapshot struct {
	index      int
	ipv6Index  int
	name       string
	isUp       bool
	isLoopback bool
	isVirtual  bool
	isPref     bool
	v4         []net.IP
	v6         []net.IP
}

func snapshotNetworkInterfaces() ([]windowsAdapterSnapshot, error) {
	const flags = windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	size := uint32(15000)
	var buf []byte
	for i := 0; i < 4; i++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW || i == 3 {
			return nil, err
		}
	}

	var snaps []windowsAdapterSnapshot
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		idx := int(aa.IfIndex)
		v6Idx := int(aa.Ipv6IfIndex)
		if idx == 0 {
			idx = v6Idx
		}
		name := ""
		if aa.FriendlyName != nil {
			name = windows.UTF16PtrToString(aa.FriendlyName)
		}
		snap := windowsAdapterSnapshot{
			index:      idx,
			ipv6Index:  v6Idx,
			name:       name,
			isUp:       aa.OperStatus == windows.IfOperStatusUp,
			isLoopback: aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK,
			isVirtual:  isVirtualInterfaceName(name),
			isPref:     isPreferredNICName(name),
		}
		var stableV6 []net.IP
		var tempV6 []net.IP
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			ip := ua.Address.IP()
			if ip == nil {
				continue
			}
			if ua.DadState == windows.IpDadStateInvalid ||
				ua.DadState == windows.IpDadStateDuplicate ||
				ua.DadState == windows.IpDadStateDeprecated {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				v4Copy := make(net.IP, len(v4))
				copy(v4Copy, v4)
				snap.v4 = append(snap.v4, v4Copy)
			} else if isGlobalUnicastIPv6(ip) {
				// Ignore deprecated/tentative IPv6 prefixes left behind after modem PPPoE reconnects.
				if ua.DadState != windows.IpDadStatePreferred || ua.PreferredLifetime == 0 {
					continue
				}
				v6Copy := make(net.IP, len(ip))
				copy(v6Copy, ip)
				if ua.SuffixOrigin == windows.IpSuffixOriginRandom {
					tempV6 = append(tempV6, v6Copy)
				} else {
					stableV6 = append(stableV6, v6Copy)
				}
			}
		}
		snap.v6 = append(stableV6, tempV6...)
		snaps = append(snaps, snap)
	}
	return snaps, nil
}

func ListBindableIPv4s() ([]NetworkInterfaceInfo, error) {
	all, err := ListBindableInterfaces()
	if err != nil {
		return nil, err
	}
	out := make([]NetworkInterfaceInfo, 0, len(all))
	for _, item := range all {
		if item.Family == "ipv4" {
			out = append(out, item)
		}
	}
	return out, nil
}

func ListBindableInterfaces() ([]NetworkInterfaceInfo, error) {
	snaps, err := snapshotNetworkInterfaces()
	if err != nil {
		return nil, err
	}
	rec4 := selectDefaultPhysicalIPv4FromSnapshots(snaps)
	rec6 := selectDefaultPhysicalIPv6FromSnapshots(snaps, rec4)
	var list []NetworkInterfaceInfo
	for _, s := range snaps {
		if !s.isUp || s.isLoopback {
			continue
		}
		for _, v4 := range s.v4 {
			ipStr := v4.String()
			isVirt := s.isVirtual || isVirtualClashOrCGNATRange(v4)
			list = append(list, NetworkInterfaceInfo{
				Name:        s.name,
				IP:          ipStr,
				Family:      "ipv4",
				IsVirtual:   isVirt,
				Recommended: ipStr == rec4,
			})
		}
		for _, v6 := range s.v6 {
			ipStr := normalizeIPString(v6)
			list = append(list, NetworkInterfaceInfo{
				Name:        s.name,
				IP:          ipStr,
				Family:      "ipv6",
				IsVirtual:   s.isVirtual,
				Recommended: ipStr == rec6,
			})
		}
	}
	return list, nil
}

func isPreferredNICName(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "wlan") ||
		strings.Contains(lower, "wi-fi") ||
		strings.Contains(lower, "ethernet") ||
		strings.Contains(lower, "以太网")
}

func selectDefaultPhysicalIPv4() string {
	snaps, err := snapshotNetworkInterfaces()
	if err != nil {
		return ""
	}
	return selectDefaultPhysicalIPv4FromSnapshots(snaps)
}

func selectDefaultPhysicalIPv4FromSnapshots(snaps []windowsAdapterSnapshot) string {
	var fallback string
	for _, s := range snaps {
		if !s.isUp || s.isLoopback || s.isVirtual {
			continue
		}
		for _, v4 := range s.v4 {
			if isVirtualClashOrCGNATRange(v4) {
				continue
			}
			if s.isPref {
				return v4.String()
			}
			if fallback == "" {
				fallback = v4.String()
			}
		}
	}
	return fallback
}

func selectDefaultPhysicalIPv6() string {
	snaps, err := snapshotNetworkInterfaces()
	if err != nil {
		return ""
	}
	pref4 := selectDefaultPhysicalIPv4FromSnapshots(snaps)
	return selectDefaultPhysicalIPv6FromSnapshots(snaps, pref4)
}

func selectDefaultPhysicalIPv6FromSnapshots(snaps []windowsAdapterSnapshot, pref4Str string) string {
	// Prefer a GUA IPv6 residing on the same NIC as the preferred physical IPv4 interface.
	if pref4 := net.ParseIP(pref4Str); pref4 != nil {
		if sameNIC := findMatchingInterfaceIPv6FromSnapshots(snaps, pref4); sameNIC != "" {
			return sameNIC
		}
	}
	var fallback string
	for _, s := range snaps {
		if !s.isUp || s.isLoopback || s.isVirtual {
			continue
		}
		for _, v6 := range s.v6 {
			ipStr := normalizeIPString(v6)
			if s.isPref {
				return ipStr
			}
			if fallback == "" {
				fallback = ipStr
			}
		}
	}
	return fallback
}

func desiredAutoBindIPsFromSnapshots(snaps []windowsAdapterSnapshot, bindIP string, wantV4, wantV6 bool) (wantIPv4, wantIPv6 string, trackV4, trackV6 bool) {
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if resolved == "" || strings.EqualFold(resolved, "auto") {
		if wantV4 {
			wantIPv4 = selectDefaultPhysicalIPv4FromSnapshots(snaps)
		}
		if wantV6 {
			wantIPv6 = selectDefaultPhysicalIPv6FromSnapshots(snaps, wantIPv4)
		}
		return wantIPv4, wantIPv6, wantV4, wantV6
	}
	parsed := net.ParseIP(resolved)
	if parsed == nil || parsed.IsLoopback() {
		return "", "", false, false
	}
	if parsed.To4() != nil && wantV6 {
		return "", findMatchingInterfaceIPv6FromSnapshots(snaps, parsed), false, true
	}
	return "", "", false, false
}

func desiredAutoBindIPs(bindIP string, wantV4, wantV6 bool) (wantIPv4, wantIPv6 string, trackV4, trackV6 bool) {
	snaps, err := snapshotNetworkInterfaces()
	if err != nil {
		return "", "", false, false
	}
	return desiredAutoBindIPsFromSnapshots(snaps, bindIP, wantV4, wantV6)
}

func findMatchingInterfaceIPv6(matchIP net.IP) string {
	snaps, err := snapshotNetworkInterfaces()
	if err != nil {
		return ""
	}
	return findMatchingInterfaceIPv6FromSnapshots(snaps, matchIP)
}

func findMatchingInterfaceIPv6FromSnapshots(snaps []windowsAdapterSnapshot, matchIP net.IP) string {
	target := normalizeIPString(matchIP)
	if target == "" {
		return ""
	}
	for _, s := range snaps {
		matched := false
		for _, v4 := range s.v4 {
			if normalizeIPString(v4) == target {
				matched = true
				break
			}
		}
		if !matched {
			for _, v6 := range s.v6 {
				if normalizeIPString(v6) == target {
					matched = true
					break
				}
			}
		}
		if matched && len(s.v6) > 0 {
			return normalizeIPString(s.v6[0])
		}
	}
	return ""
}

func findInterfaceIndex(ip net.IP) int {
	target := normalizeIPString(ip)
	if target == "" {
		return 0
	}
	snaps, err := snapshotNetworkInterfaces()
	if err != nil {
		return 0
	}
	wantV4 := ip.To4() != nil
	for _, s := range snaps {
		if wantV4 {
			for _, v4 := range s.v4 {
				if normalizeIPString(v4) == target {
					return s.index
				}
			}
		} else {
			for _, v6 := range s.v6 {
				if normalizeIPString(v6) == target {
					if s.ipv6Index > 0 {
						return s.ipv6Index
					}
					return s.index
				}
			}
		}
	}
	return 0
}
