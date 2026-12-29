//go:build !windows && !darwin && (!linux || android)

package tunnel

import (
	"context"
	"fmt"
	"net"
	"strings"
	"syscall"
)

type NetworkInterfaceInfo struct {
	Name        string `json:"name"`
	IP          string `json:"ip"`
	Family      string `json:"family,omitempty"`
	IsVirtual   bool   `json:"isVirtual"`
	Recommended bool   `json:"recommended"`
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
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var list []NetworkInterfaceInfo
	rec4Idx := -1
	rec6Idx := -1
	for _, ifc := range ifaces {
		if (ifc.Flags&net.FlagUp) == 0 || (ifc.Flags&net.FlagLoopback) != 0 {
			continue
		}
		addrs, addrErr := ifc.Addrs()
		if addrErr != nil {
			continue
		}
		ifaceVirt := isVirtualInterfaceName(ifc.Name)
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
				isVirt := ifaceVirt || isVirtualClashOrCGNATRange(v4)
				list = append(list, NetworkInterfaceInfo{
					Name:      ifc.Name,
					IP:        v4.String(),
					Family:    "ipv4",
					IsVirtual: isVirt,
				})
				if !isVirt && rec4Idx < 0 {
					rec4Idx = len(list) - 1
				}
			} else if isGlobalUnicastIPv6(ip) {
				ipStr := normalizeIPString(ip)
				if ipStr == "" {
					continue
				}
				list = append(list, NetworkInterfaceInfo{
					Name:      ifc.Name,
					IP:        ipStr,
					Family:    "ipv6",
					IsVirtual: ifaceVirt,
				})
				if !ifaceVirt && rec6Idx < 0 {
					rec6Idx = len(list) - 1
				}
			}
		}
	}
	if rec4Idx >= 0 {
		list[rec4Idx].Recommended = true
	}
	if rec6Idx >= 0 {
		list[rec6Idx].Recommended = true
	}
	return list, nil
}

func listenUDP6Strict(laddr *net.UDPAddr) (*net.UDPConn, error) {
	if laddr == nil {
		laddr = &net.UDPAddr{IP: net.IPv6unspecified, Port: 0}
	}
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				sockErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, 1)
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

func listenUDPWithBind(bindIP string) (*net.UDPConn, string, error) {
	resolved := strings.TrimSpace(bindIP)
	if resolved == "" || strings.EqualFold(resolved, "auto") {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
		return conn, "", err
	}
	parsed := net.ParseIP(strings.Trim(resolved, "[]")).To4()
	if parsed == nil {
		return nil, "", fmt.Errorf("invalid IPv4 bind address %q", resolved)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: parsed, Port: 0})
	return conn, parsed.String(), err
}

func listenDualStackWithPreferredPorts(bindIP string, wantV4, wantV6 bool, _, _ int) (*net.UDPConn, *net.UDPConn, string, string, error) {
	return listenDualStackWithBind(bindIP, wantV4, wantV6)
}

func listenDualStackWithBind(bindIP string, wantV4, wantV6 bool) (*net.UDPConn, *net.UDPConn, string, string, error) {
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
			c4, err := net.ListenUDP("udp4", &net.UDPAddr{IP: v4, Port: 0})
			if err != nil {
				return nil, nil, "", "", err
			}
			return c4, nil, v4.String(), "", nil
		}
		if !wantV6 {
			return nil, nil, "", "", fmt.Errorf("bind address %q is IPv6 but v6 transport disabled", bindIP)
		}
		c6, err := listenUDP6Strict(&net.UDPAddr{IP: parsed, Port: 0})
		if err != nil {
			return nil, nil, "", "", err
		}
		return nil, c6, "", normalizeIPString(parsed), nil
	}

	var (
		c4      *net.UDPConn
		c6      *net.UDPConn
		err4    error
		err6    error
		boundV4 string
		boundV6 string
	)
	if wantV4 {
		c4, err4 = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	}
	if wantV6 {
		c6, err6 = listenUDP6Strict(&net.UDPAddr{IP: net.IPv6unspecified, Port: 0})
	}
	if c4 == nil && c6 == nil {
		if err4 != nil {
			return nil, nil, "", "", err4
		}
		return nil, nil, "", "", err6
	}
	return c4, c6, boundV4, boundV6, nil
}

func desiredAutoBindIPs(bindIP string, wantV4, wantV6 bool) (wantIPv4, wantIPv6 string, trackV4, trackV6 bool) {
	return "", "", false, false
}
