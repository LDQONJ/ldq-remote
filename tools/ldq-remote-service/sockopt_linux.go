//go:build linux && !android

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
)

type NetworkInterfaceInfo struct {
	Name        string `json:"name"`
	IP          string `json:"ip"`
	Family      string `json:"family,omitempty"`
	IsVirtual   bool   `json:"isVirtual"`
	Recommended bool   `json:"recommended"`
}

type linuxAdapterSnapshot struct {
	index        int
	name         string
	isUp         bool
	isLoopback   bool
	isVirtual    bool
	hasHardware  bool
	hasDefV4     bool
	defV4Metric  int
	hasDefV6     bool
	defV6Metric  int
	v4           []net.IP
	v6           []net.IP
	preferredV6  string
}

var linuxBindToDevicePermWarned atomic.Bool

func isLinuxTunDevice(name string) bool {
	if name == "" {
		return false
	}
	_, err := os.Stat(filepath.Join("/sys/class/net", name, "tun_flags"))
	return err == nil
}

func isLinuxHardwareDevice(name string) bool {
	if name == "" {
		return false
	}
	_, err := os.Stat(filepath.Join("/sys/class/net", name, "device"))
	return err == nil
}

func isLinuxVirtualInterfaceName(name string) bool {
	if isVirtualInterfaceName(name) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range []string{"veth", "virbr", "br-", "cni", "flannel", "kube", "podman", "utun", "wg", "sing"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func isLinuxVirtualInterface(name string) bool {
	return isLinuxVirtualInterfaceName(name) || isLinuxTunDevice(name)
}

func parseLinuxDefaultRoutesV4(content string, isVirt func(string) bool) map[string]int {
	const rtfUpGateway = 0x1 | 0x2
	out := make(map[string]int)
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if i == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		ifName := fields[0]
		if isVirt != nil && isVirt(ifName) {
			continue
		}
		dest, dErr := strconv.ParseUint(fields[1], 16, 32)
		gwHex, gErr := strconv.ParseUint(fields[2], 16, 32)
		flags, fErr := strconv.ParseUint(fields[3], 16, 32)
		metric, mErr := strconv.Atoi(fields[6])
		mask, kErr := strconv.ParseUint(fields[7], 16, 32)
		if dErr != nil || gErr != nil || fErr != nil || mErr != nil || kErr != nil {
			continue
		}
		if dest != 0 || mask != 0 || gwHex == 0 || (flags&rtfUpGateway) != rtfUpGateway {
			continue
		}
		if prev, ok := out[ifName]; !ok || metric < prev {
			out[ifName] = metric
		}
	}
	return out
}

func parseLinuxDefaultRoutesV6(content string, isVirt func(string) bool) map[string]int {
	const rtfUp = 0x1
	out := make(map[string]int)
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}
		if fields[0] != "00000000000000000000000000000000" || fields[1] != "00" {
			continue
		}
		ifName := fields[9]
		if isVirt != nil && isVirt(ifName) {
			continue
		}
		flags, fErr := strconv.ParseUint(fields[8], 16, 32)
		metric64, mErr := strconv.ParseUint(fields[5], 16, 32)
		if fErr != nil || mErr != nil || (flags&rtfUp) == 0 {
			continue
		}
		metric := int(metric64)
		if prev, ok := out[ifName]; !ok || metric < prev {
			out[ifName] = metric
		}
	}
	return out
}

// preferredLinuxIPv6SourceForInterface asks the kernel to pick the active RFC 6724
// IPv6 source address for ifName using a zero-packet UDP connect bound via SO_BINDTODEVICE.
func preferredLinuxIPv6SourceForInterface(ifName string) string {
	if ifName == "" {
		return ""
	}
	fd, err := unix.Socket(unix.AF_INET6, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return ""
	}
	defer unix.Close(fd)
	if err := unix.SetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, ifName); err != nil {
		return ""
	}
	probes := [][16]byte{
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
		s6, ok := lsa.(*unix.SockaddrInet6)
		if !ok {
			continue
		}
		srcIP := net.IP(s6.Addr[:])
		if isGlobalUnicastIPv6(srcIP) {
			return normalizeIPString(srcIP)
		}
	}
	return ""
}

func snapshotLinuxInterfaces() ([]linuxAdapterSnapshot, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var defV4 map[string]int
	if raw4, rErr := os.ReadFile("/proc/net/route"); rErr == nil {
		defV4 = parseLinuxDefaultRoutesV4(string(raw4), isLinuxVirtualInterface)
	}
	var defV6 map[string]int
	if raw6, rErr := os.ReadFile("/proc/net/ipv6_route"); rErr == nil {
		defV6 = parseLinuxDefaultRoutesV6(string(raw6), isLinuxVirtualInterface)
	}

	snaps := make([]linuxAdapterSnapshot, 0, len(ifaces))
	for _, ifc := range ifaces {
		snap := linuxAdapterSnapshot{
			index:       ifc.Index,
			name:        ifc.Name,
			isUp:        (ifc.Flags & net.FlagUp) != 0,
			isLoopback:  (ifc.Flags & net.FlagLoopback) != 0,
			isVirtual:   isLinuxVirtualInterface(ifc.Name),
			hasHardware: isLinuxHardwareDevice(ifc.Name),
		}
		if m, ok := defV4[ifc.Name]; ok {
			snap.hasDefV4 = true
			snap.defV4Metric = m
		}
		if m, ok := defV6[ifc.Name]; ok {
			snap.hasDefV6 = true
			snap.defV6Metric = m
		}
		addrs, aErr := ifc.Addrs()
		if aErr != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet == nil || ipNet.IP == nil {
				continue
			}
			ip := ipNet.IP
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				snap.v4 = append(snap.v4, append(net.IP(nil), v4...))
			} else if isGlobalUnicastIPv6(ip) {
				snap.v6 = append(snap.v6, append(net.IP(nil), ip.To16()...))
			}
		}
		if !snap.isVirtual && !snap.isLoopback && snap.isUp && len(snap.v6) > 1 {
			snap.preferredV6 = preferredLinuxIPv6SourceForInterface(snap.name)
		}
		snaps = append(snaps, snap)
	}
	return snaps, nil
}

func selectLinuxDefaultIPv4FromSnapshots(snaps []linuxAdapterSnapshot) string {
	var (
		bestDefIP     string
		bestDefMetric = int(^uint(0) >> 1)
		bestHWIP      string
		fallbackIP    string
	)
	for _, s := range snaps {
		if !s.isUp || s.isLoopback || s.isVirtual {
			continue
		}
		for _, v4 := range s.v4 {
			if v4 == nil || isVirtualClashOrCGNATRange(v4) {
				continue
			}
			ipStr := v4.String()
			if s.hasDefV4 {
				if bestDefIP == "" || s.defV4Metric < bestDefMetric {
					bestDefIP = ipStr
					bestDefMetric = s.defV4Metric
				}
			}
			if s.hasHardware && bestHWIP == "" {
				bestHWIP = ipStr
			}
			if fallbackIP == "" {
				fallbackIP = ipStr
			}
		}
	}
	if bestDefIP != "" {
		return bestDefIP
	}
	if bestHWIP != "" {
		return bestHWIP
	}
	return fallbackIP
}

func pickSnapshotIPv6(s linuxAdapterSnapshot) string {
	if len(s.v6) == 0 {
		return ""
	}
	if s.preferredV6 != "" {
		for _, ip := range s.v6 {
			if normalizeIPString(ip) == s.preferredV6 {
				return s.preferredV6
			}
		}
	}
	return normalizeIPString(s.v6[0])
}

func findLinuxMatchingIPv6FromSnapshots(snaps []linuxAdapterSnapshot, matchIP net.IP) string {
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
		if matched {
			if chosen := pickSnapshotIPv6(s); chosen != "" {
				return chosen
			}
		}
	}
	return ""
}

func selectLinuxDefaultIPv6FromSnapshots(snaps []linuxAdapterSnapshot, pref4Str string) string {
	if pref4 := net.ParseIP(pref4Str); pref4 != nil {
		if sameNIC := findLinuxMatchingIPv6FromSnapshots(snaps, pref4); sameNIC != "" {
			return sameNIC
		}
	}
	var (
		bestDefIP     string
		bestDefMetric = int(^uint(0) >> 1)
		bestHWIP      string
		fallbackIP    string
	)
	for _, s := range snaps {
		if !s.isUp || s.isLoopback || s.isVirtual || len(s.v6) == 0 {
			continue
		}
		ipStr := pickSnapshotIPv6(s)
		if ipStr == "" {
			continue
		}
		if s.hasDefV6 {
			if bestDefIP == "" || s.defV6Metric < bestDefMetric {
				bestDefIP = ipStr
				bestDefMetric = s.defV6Metric
			}
		}
		if s.hasHardware && bestHWIP == "" {
			bestHWIP = ipStr
		}
		if fallbackIP == "" {
			fallbackIP = ipStr
		}
	}
	if bestDefIP != "" {
		return bestDefIP
	}
	if bestHWIP != "" {
		return bestHWIP
	}
	return fallbackIP
}

func findLinuxInterfaceNameFromSnapshots(snaps []linuxAdapterSnapshot, ip net.IP) string {
	target := normalizeIPString(ip)
	if target == "" {
		return ""
	}
	wantV4 := ip.To4() != nil
	for _, s := range snaps {
		if wantV4 {
			for _, v4 := range s.v4 {
				if normalizeIPString(v4) == target {
					return s.name
				}
			}
		} else {
			for _, v6 := range s.v6 {
				if normalizeIPString(v6) == target {
					return s.name
				}
			}
		}
	}
	return ""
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
	snaps, err := snapshotLinuxInterfaces()
	if err != nil {
		return nil, err
	}
	rec4 := selectLinuxDefaultIPv4FromSnapshots(snaps)
	rec6 := selectLinuxDefaultIPv6FromSnapshots(snaps, rec4)

	var list []NetworkInterfaceInfo
	for _, s := range snaps {
		if !s.isUp || s.isLoopback {
			continue
		}
		for _, v4 := range s.v4 {
			isVirt := s.isVirtual || isVirtualClashOrCGNATRange(v4)
			ipStr := v4.String()
			list = append(list, NetworkInterfaceInfo{
				Name:        s.name,
				IP:          ipStr,
				Family:      "ipv4",
				IsVirtual:   isVirt,
				Recommended: !isVirt && ipStr == rec4,
			})
		}
		for _, v6 := range s.v6 {
			ipStr := normalizeIPString(v6)
			if ipStr == "" {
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

func applyLinuxBindToDeviceOnFD(fd int, ifName string) error {
	if ifName == "" {
		return nil
	}
	err := unix.SetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, ifName)
	if err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			if linuxBindToDevicePermWarned.CompareAndSwap(false, true) {
				log.Printf("[net] SO_BINDTODEVICE(%s) 权限受限，将降级为仅绑定物理源 IP: %v", ifName, err)
			}
			return nil
		}
		return fmt.Errorf("setsockopt SO_BINDTODEVICE(%s): %w", ifName, err)
	}
	return nil
}

func listenLinuxUDP4(ip net.IP, port int, ifName string) (*net.UDPConn, error) {
	if ip == nil {
		ip = net.IPv4zero
	}
	bindDev := ""
	if ifName != "" && !ip.IsLoopback() && !ip.IsUnspecified() {
		bindDev = ifName
	}
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			if bindDev == "" {
				return nil
			}
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				sockErr = applyLinuxBindToDeviceOnFD(int(fd), bindDev)
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	addr := &net.UDPAddr{IP: ip, Port: port}
	pc, err := lc.ListenPacket(context.Background(), "udp4", addr.String())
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

func listenLinuxUDP6(laddr *net.UDPAddr, ifName string) (*net.UDPConn, error) {
	if laddr == nil {
		laddr = &net.UDPAddr{IP: net.IPv6unspecified, Port: 0}
	}
	bindDev := ""
	if ifName != "" && laddr.IP != nil && !laddr.IP.IsLoopback() && !laddr.IP.IsUnspecified() {
		bindDev = ifName
	}
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				if err := unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 1); err != nil {
					sockErr = err
					return
				}
				if bindDev != "" {
					sockErr = applyLinuxBindToDeviceOnFD(int(fd), bindDev)
				}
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

func listenUDP6Strict(laddr *net.UDPAddr) (*net.UDPConn, error) {
	return listenLinuxUDP6(laddr, "")
}

func listenUDPWithBind(bindIP string) (*net.UDPConn, string, error) {
	snaps, _ := snapshotLinuxInterfaces()
	return listenUDPWithBindPortSnapshots(bindIP, 0, snaps)
}

func listenUDPWithBindPortSnapshots(bindIP string, preferredPort int, snaps []linuxAdapterSnapshot) (*net.UDPConn, string, error) {
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	tryListen := func(ip net.IP, ifName string) (*net.UDPConn, error) {
		if preferredPort > 0 && preferredPort <= 65535 {
			if c, err := listenLinuxUDP4(ip, preferredPort, ifName); err == nil {
				return c, nil
			}
		}
		return listenLinuxUDP4(ip, 0, ifName)
	}
	if resolved == "" || strings.EqualFold(resolved, "auto") {
		if pref := selectLinuxDefaultIPv4FromSnapshots(snaps); pref != "" {
			if pIP := net.ParseIP(pref).To4(); pIP != nil {
				ifName := findLinuxInterfaceNameFromSnapshots(snaps, pIP)
				if conn, err := tryListen(pIP, ifName); err == nil {
					return conn, pIP.String(), nil
				}
			}
		}
		conn, err := tryListen(net.IPv4zero, "")
		return conn, "", err
	}
	parsed := net.ParseIP(resolved).To4()
	if parsed == nil {
		return nil, "", fmt.Errorf("invalid IPv4 bind address %q", resolved)
	}
	ifName := ""
	if !parsed.IsLoopback() {
		ifName = findLinuxInterfaceNameFromSnapshots(snaps, parsed)
	}
	conn, err := tryListen(parsed, ifName)
	return conn, parsed.String(), err
}

func listenUDP6WithBindPortSnapshots(bindIP string, preferredPort int, snaps []linuxAdapterSnapshot, pref4 string) (*net.UDPConn, string, error) {
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	tryListen6 := func(ip net.IP, ifName string) (*net.UDPConn, error) {
		if preferredPort > 0 && preferredPort <= 65535 {
			if c, err := listenLinuxUDP6(&net.UDPAddr{IP: ip, Port: preferredPort}, ifName); err == nil {
				return c, nil
			}
		}
		return listenLinuxUDP6(&net.UDPAddr{IP: ip, Port: 0}, ifName)
	}
	if resolved == "" || strings.EqualFold(resolved, "auto") {
		if pref := selectLinuxDefaultIPv6FromSnapshots(snaps, pref4); pref != "" {
			if pIP := net.ParseIP(pref); pIP != nil && pIP.To4() == nil {
				ifName := findLinuxInterfaceNameFromSnapshots(snaps, pIP)
				if conn, err := tryListen6(pIP, ifName); err == nil {
					return conn, normalizeIPString(pIP), nil
				}
			}
		}
		conn, err := tryListen6(net.IPv6unspecified, "")
		return conn, "", err
	}
	parsed := net.ParseIP(resolved)
	if parsed == nil || parsed.To4() != nil {
		return nil, "", fmt.Errorf("invalid IPv6 bind address %q", bindIP)
	}
	ifName := ""
	if !parsed.IsLoopback() {
		ifName = findLinuxInterfaceNameFromSnapshots(snaps, parsed)
	}
	conn, err := tryListen6(parsed, ifName)
	return conn, normalizeIPString(parsed), err
}

func listenDualStackWithBind(bindIP string, wantV4, wantV6 bool) (*net.UDPConn, *net.UDPConn, string, string, error) {
	return listenDualStackWithPreferredPorts(bindIP, wantV4, wantV6, 0, 0)
}

func listenDualStackWithPreferredPorts(bindIP string, wantV4, wantV6 bool, prefV4, prefV6 int) (*net.UDPConn, *net.UDPConn, string, string, error) {
	snaps, _ := snapshotLinuxInterfaces()
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if resolved != "" && !strings.EqualFold(resolved, "auto") {
		parsed := net.ParseIP(resolved)
		if parsed == nil {
			return nil, nil, "", "", fmt.Errorf("invalid bind address %q", bindIP)
		}
		if v4 := parsed.To4(); v4 != nil {
			var c4 *net.UDPConn
			var b4 string
			if wantV4 {
				var err error
				c4, b4, err = listenUDPWithBindPortSnapshots(resolved, prefV4, snaps)
				if err != nil {
					return nil, nil, "", "", err
				}
			}
			var c6 *net.UDPConn
			var b6 string
			if wantV6 && !v4.IsLoopback() {
				if v6 := findLinuxMatchingIPv6FromSnapshots(snaps, v4); v6 != "" {
					if uc6, ub6, e6 := listenUDP6WithBindPortSnapshots(v6, prefV6, snaps, v4.String()); e6 == nil {
						c6 = uc6
						b6 = ub6
					}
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
		c6, b6, err := listenUDP6WithBindPortSnapshots(resolved, prefV6, snaps, "")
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
	pref4 := ""
	if wantV4 {
		c4, b4, e4 = listenUDPWithBindPortSnapshots("auto", prefV4, snaps)
		pref4 = b4
	} else {
		pref4 = selectLinuxDefaultIPv4FromSnapshots(snaps)
	}
	if wantV6 {
		c6, b6, e6 = listenUDP6WithBindPortSnapshots("auto", prefV6, snaps, pref4)
	}
	if c4 == nil && c6 == nil {
		if e4 != nil {
			return nil, nil, "", "", e4
		}
		return nil, nil, "", "", e6
	}
	return c4, c6, b4, b6, nil
}

func desiredAutoBindIPsFromSnapshots(snaps []linuxAdapterSnapshot, bindIP string, wantV4, wantV6 bool) (wantIPv4, wantIPv6 string, trackV4, trackV6 bool) {
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if resolved == "" || strings.EqualFold(resolved, "auto") {
		if wantV4 {
			wantIPv4 = selectLinuxDefaultIPv4FromSnapshots(snaps)
		}
		if wantV6 {
			wantIPv6 = selectLinuxDefaultIPv6FromSnapshots(snaps, wantIPv4)
		}
		return wantIPv4, wantIPv6, wantV4, wantV6
	}
	parsed := net.ParseIP(resolved)
	if parsed == nil || parsed.IsLoopback() {
		return "", "", false, false
	}
	if parsed.To4() != nil && wantV6 {
		return "", findLinuxMatchingIPv6FromSnapshots(snaps, parsed), false, true
	}
	return "", "", false, false
}

func desiredAutoBindIPs(bindIP string, wantV4, wantV6 bool) (wantIPv4, wantIPv6 string, trackV4, trackV6 bool) {
	snaps, err := snapshotLinuxInterfaces()
	if err != nil {
		return "", "", false, false
	}
	return desiredAutoBindIPsFromSnapshots(snaps, bindIP, wantV4, wantV6)
}
