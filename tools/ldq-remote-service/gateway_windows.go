//go:build windows

package tunnel

import (
	"fmt"
	"net"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const gaaFlagIncludeGateways = 0x0080

func findDefaultIPv4Gateway(bindIP string) (gwIP net.IP, internalIP string, err error) {
	const flags = windows.GAA_FLAG_SKIP_ANYCAST |
		windows.GAA_FLAG_SKIP_MULTICAST |
		windows.GAA_FLAG_SKIP_DNS_SERVER |
		gaaFlagIncludeGateways
	size := uint32(15000)
	var buf []byte
	for i := 0; i < 4; i++ {
		if size == 0 {
			return nil, "", fmt.Errorf("GetAdaptersAddresses returned empty size")
		}
		buf = make([]byte, size)
		err = windows.GetAdaptersAddresses(windows.AF_INET, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW || i == 3 {
			return nil, "", fmt.Errorf("GetAdaptersAddresses gateways: %w", err)
		}
	}

	wantBind := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if strings.EqualFold(wantBind, "auto") {
		wantBind = ""
	}
	var wantIP net.IP
	if wantBind != "" {
		wantIP = net.ParseIP(wantBind).To4()
	}

	type gwCandidate struct {
		gw       net.IP
		internal string
		score    int
	}
	var candidates []gwCandidate

	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		name := ""
		if aa.FriendlyName != nil {
			name = windows.UTF16PtrToString(aa.FriendlyName)
		}
		if isVirtualInterfaceName(name) {
			continue
		}

		var adapterV4s []net.IP
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			ip := ua.Address.IP()
			if ip == nil {
				continue
			}
			v4 := ip.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || isVirtualClashOrCGNATRange(v4) {
				continue
			}
			cp := net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4()
			adapterV4s = append(adapterV4s, cp)
		}
		if len(adapterV4s) == 0 {
			continue
		}

		matchedBind := wantIP == nil
		chosenLocal := adapterV4s[0]
		if wantIP != nil {
			for _, v4 := range adapterV4s {
				if v4.Equal(wantIP) {
					matchedBind = true
					chosenLocal = v4
					break
				}
			}
		}
		if !matchedBind {
			continue
		}

		for ga := aa.FirstGatewayAddress; ga != nil; ga = ga.Next {
			gip := ga.Address.IP()
			if gip == nil {
				continue
			}
			gv4 := gip.To4()
			if gv4 == nil || gv4.IsUnspecified() || gv4.IsLoopback() {
				continue
			}
			score := lanIPPriorityScore(chosenLocal.String())
			if isPreferredNICName(name) {
				score -= 20
			}
			candidates = append(candidates, gwCandidate{
				gw:       net.IPv4(gv4[0], gv4[1], gv4[2], gv4[3]).To4(),
				internal: chosenLocal.String(),
				score:    score,
			})
			break
		}
	}

	if len(candidates) == 0 {
		return nil, "", fmt.Errorf("未找到活跃物理网卡的 IPv4 默认网关")
	}
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.score < best.score {
			best = c
		}
	}
	return best.gw, best.internal, nil
}
