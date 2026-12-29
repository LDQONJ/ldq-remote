//go:build !windows && !darwin

package tunnel

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func isGatewayVirtualIface(name string) bool {
	if isVirtualInterfaceName(name) {
		return true
	}
	_, err := os.Stat(filepath.Join("/sys/class/net", name, "tun_flags"))
	return err == nil
}

func findDefaultIPv4Gateway(bindIP string) (gwIP net.IP, internalIP string, err error) {
	raw, readErr := os.ReadFile("/proc/net/route")
	if readErr != nil {
		return nil, "", fmt.Errorf("read /proc/net/route: %w", readErr)
	}
	gw, gwIface, gwErr := parseProcNetRouteDefaultGatewayWithIface(string(raw))
	if gwErr != nil {
		return nil, "", gwErr
	}
	local := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if local == "" || strings.EqualFold(local, "auto") {
		if gwIface != "" {
			if ifc, ifErr := net.InterfaceByName(gwIface); ifErr == nil {
				if addrs, aErr := ifc.Addrs(); aErr == nil {
					for _, a := range addrs {
						if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil {
							if v4 := ipNet.IP.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsLinkLocalUnicast() && !isVirtualClashOrCGNATRange(v4) {
								local = v4.String()
								break
							}
						}
					}
				}
			}
		}
		if local == "" {
			if c, dErr := net.Dial("udp4", net.JoinHostPort(gw.String(), "5351")); dErr == nil {
				if ua, ok := c.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil {
					if v4 := ua.IP.To4(); v4 != nil && !isVirtualClashOrCGNATRange(v4) {
						local = v4.String()
					}
				}
				_ = c.Close()
			}
		}
	}
	return gw, local, nil
}

func parseProcNetRouteDefaultGateway(content string) (net.IP, error) {
	gw, _, err := parseProcNetRouteDefaultGatewayWithIface(content)
	return gw, err
}

func parseProcNetRouteDefaultGatewayWithIface(content string) (net.IP, string, error) {
	const rtfUpGateway = 0x1 | 0x2
	bestMetric := int(^uint(0) >> 1)
	var bestGW net.IP
	var bestIface string
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if i == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		if isGatewayVirtualIface(fields[0]) {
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
		var b [4]byte
		binary.NativeEndian.PutUint32(b[:], uint32(gwHex))
		ip := net.IPv4(b[0], b[1], b[2], b[3]).To4()
		if ip == nil || ip.IsUnspecified() {
			continue
		}
		if bestGW == nil || metric < bestMetric {
			bestMetric = metric
			bestGW = ip
			bestIface = fields[0]
		}
	}
	if bestGW == nil {
		return nil, "", fmt.Errorf("no IPv4 default gateway found in /proc/net/route")
	}
	return bestGW, bestIface, nil
}
