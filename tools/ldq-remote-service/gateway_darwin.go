//go:build darwin

package tunnel

import (
	"fmt"
	"net"
	"strings"
)

func findDefaultIPv4Gateway(bindIP string) (gwIP net.IP, internalIP string, err error) {
	_, _, gw, gwIfIdx := fetchDarwinDefaultRouteRanks()
	if gw == nil {
		return nil, "", fmt.Errorf("no physical IPv4 default gateway found")
	}
	local := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if local == "" || strings.EqualFold(local, "auto") {
		if gwIfIdx > 0 {
			if ifc, ifErr := net.InterfaceByIndex(gwIfIdx); ifErr == nil {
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
			snaps, _ := snapshotDarwinInterfaces()
			local = selectDarwinDefaultIPv4FromSnapshots(snaps)
		}
	}
	return gw, local, nil
}
