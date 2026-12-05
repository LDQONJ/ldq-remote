package tunnel

import (
	"net"
	"sort"
	"strings"
)

type darwinIPv6Addr struct {
	ip              string
	secured         bool
	temporary       bool
	deprecated      bool
	tentative       bool
	detached        bool
	duplicated      bool
	anycast         bool
	preferredPrefix bool
}

type darwinAdapterSnapshot struct {
	name        string
	ifIndex     int
	isUp        bool
	isLoopback  bool
	isVirtual   bool
	default4    int
	default6    int
	ipv4s       []string
	ipv6s       []darwinIPv6Addr
}

type darwinDefaultRouteCandidate struct {
	ifIndex   int
	family    int
	gateway   net.IP
	isGateway bool
	isIfScope bool
}

func isPreferredDarwinNICName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if !strings.HasPrefix(lower, "en") || len(lower) < 3 {
		return false
	}
	return lower[2] >= '0' && lower[2] <= '9'
}

func selectBestDarwinDefaultRoute(routes []darwinDefaultRouteCandidate, family int, requireGateway bool) (int, net.IP) {
	bestIdx := -1
	bestScore := -1
	var bestGW net.IP
	for _, r := range routes {
		if r.family != family || r.ifIndex <= 0 {
			continue
		}
		hasValidGW := r.isGateway && r.gateway != nil && !r.gateway.IsUnspecified()
		if requireGateway && !hasValidGW {
			continue
		}
		score := 0
		if !r.isIfScope {
			// Primary unscoped default route outranks interface-scoped backup routes (RTF_IFSCOPE).
			score += 100
		}
		if hasValidGW {
			score += 10
		}
		if score > bestScore || (score == bestScore && (bestIdx <= 0 || r.ifIndex < bestIdx)) {
			bestScore = score
			bestIdx = r.ifIndex
			if hasValidGW {
				bestGW = append(net.IP(nil), r.gateway...)
			} else {
				bestGW = nil
			}
		}
	}
	if bestIdx <= 0 {
		return 0, nil
	}
	return bestIdx, bestGW
}

func rankDarwinIPv6Addr(a darwinIPv6Addr) (int, bool) {
	if a.tentative || a.duplicated || a.detached || a.anycast {
		return 0, false
	}
	parsed := net.ParseIP(strings.Trim(strings.TrimSpace(a.ip), "[]"))
	if !isGlobalUnicastIPv6(parsed) {
		return 0, false
	}
	tier := 10
	switch {
	case !a.deprecated && !a.temporary && a.secured:
		tier = 40
	case !a.deprecated && !a.temporary:
		tier = 30
	case !a.deprecated:
		tier = 20
	}
	if a.preferredPrefix {
		tier += 100
	}
	return tier, true
}

func bestDarwinIPv6FromList(addrs []darwinIPv6Addr) string {
	bestIP := ""
	bestTier := -1
	for _, a := range addrs {
		tier, ok := rankDarwinIPv6Addr(a)
		if !ok {
			continue
		}
		norm := normalizeIPString(net.ParseIP(strings.Trim(strings.TrimSpace(a.ip), "[]")))
		if norm == "" {
			continue
		}
		if bestIP == "" || tier > bestTier {
			bestIP = norm
			bestTier = tier
		}
	}
	return bestIP
}

func darwinIPv4CandidateScore(snap darwinAdapterSnapshot, v4 net.IP) (int, bool) {
	if !snap.isUp || snap.isLoopback || snap.isVirtual || v4 == nil {
		return 0, false
	}
	if v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() || v4.IsUnspecified() || isVirtualClashOrCGNATRange(v4) {
		return 0, false
	}
	score := 0
	if snap.default4 >= 2 {
		score += 400
	} else if snap.default4 == 1 {
		score += 200
	}
	if isPreferredDarwinNICName(snap.name) {
		score += 40
	}
	if !isLocalLANOrPrivateIPv4(v4) {
		score += 5
	}
	return score, true
}

func selectDarwinDefaultIPv4FromSnapshots(snaps []darwinAdapterSnapshot) string {
	type cand struct {
		ip      string
		score   int
		ifIndex int
		name    string
	}
	var cands []cand
	for _, s := range snaps {
		for _, raw := range s.ipv4s {
			v4 := net.ParseIP(strings.TrimSpace(raw)).To4()
			score, ok := darwinIPv4CandidateScore(s, v4)
			if !ok {
				continue
			}
			cands = append(cands, cand{
				ip:      v4.String(),
				score:   score,
				ifIndex: s.ifIndex,
				name:    s.name,
			})
		}
	}
	if len(cands) == 0 {
		return ""
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		if cands[i].ifIndex != cands[j].ifIndex {
			if cands[i].ifIndex == 0 {
				return false
			}
			if cands[j].ifIndex == 0 {
				return true
			}
			return cands[i].ifIndex < cands[j].ifIndex
		}
		return cands[i].name < cands[j].name
	})
	return cands[0].ip
}

func selectDarwinDefaultIPv6FromSnapshots(snaps []darwinAdapterSnapshot, pref4Str string) string {
	if pref4Str != "" {
		if prefV4 := net.ParseIP(strings.TrimSpace(pref4Str)).To4(); prefV4 != nil {
			for _, s := range snaps {
				if !s.isUp || s.isLoopback || s.isVirtual {
					continue
				}
				matched := false
				for _, raw4 := range s.ipv4s {
					if v4 := net.ParseIP(strings.TrimSpace(raw4)).To4(); v4 != nil && v4.Equal(prefV4) {
						matched = true
						break
					}
				}
				if matched {
					if best := bestDarwinIPv6FromList(s.ipv6s); best != "" {
						return best
					}
				}
			}
		}
	}

	type cand struct {
		ip      string
		score   int
		ifIndex int
		name    string
	}
	var cands []cand
	for _, s := range snaps {
		if !s.isUp || s.isLoopback || s.isVirtual {
			continue
		}
		best := bestDarwinIPv6FromList(s.ipv6s)
		if best == "" {
			continue
		}
		tier := 0
		for _, a := range s.ipv6s {
			if normalizeIPString(net.ParseIP(strings.Trim(strings.TrimSpace(a.ip), "[]"))) == best {
				tier, _ = rankDarwinIPv6Addr(a)
				break
			}
		}
		score := tier
		if s.default6 >= 2 {
			score += 400
		} else if s.default6 == 1 {
			score += 200
		}
		if isPreferredDarwinNICName(s.name) {
			score += 40
		}
		cands = append(cands, cand{
			ip:      best,
			score:   score,
			ifIndex: s.ifIndex,
			name:    s.name,
		})
	}
	if len(cands) == 0 {
		return ""
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		if cands[i].ifIndex != cands[j].ifIndex {
			return cands[i].ifIndex < cands[j].ifIndex
		}
		return cands[i].name < cands[j].name
	})
	return cands[0].ip
}

func findDarwinMatchingIPv6FromSnapshots(snaps []darwinAdapterSnapshot, matchIP net.IP) string {
	if matchIP == nil {
		return ""
	}
	matchV4 := matchIP.To4()
	for _, s := range snaps {
		if !s.isUp || s.isLoopback {
			continue
		}
		matched := false
		if matchV4 != nil {
			for _, raw4 := range s.ipv4s {
				if v4 := net.ParseIP(strings.TrimSpace(raw4)).To4(); v4 != nil && v4.Equal(matchV4) {
					matched = true
					break
				}
			}
		} else {
			for _, raw6 := range s.ipv6s {
				if p6 := net.ParseIP(strings.Trim(strings.TrimSpace(raw6.ip), "[]")); p6 != nil && p6.Equal(matchIP) {
					matched = true
					break
				}
			}
		}
		if matched {
			return bestDarwinIPv6FromList(s.ipv6s)
		}
	}
	return ""
}

func desiredDarwinAutoBindIPsFromSnapshots(snaps []darwinAdapterSnapshot, bindIP string, wantV4, wantV6 bool) (wantIPv4, wantIPv6 string, trackV4, trackV6 bool) {
	resolved := strings.Trim(strings.TrimSpace(bindIP), "[]")
	if resolved != "" && !strings.EqualFold(resolved, "auto") {
		parsed := net.ParseIP(resolved)
		if parsed != nil && parsed.To4() != nil && !parsed.IsLoopback() && wantV6 {
			wantIPv6 = findDarwinMatchingIPv6FromSnapshots(snaps, parsed)
			return "", wantIPv6, false, wantIPv6 != ""
		}
		return "", "", false, false
	}
	pref4 := selectDarwinDefaultIPv4FromSnapshots(snaps)
	if wantV4 {
		wantIPv4 = pref4
		trackV4 = wantIPv4 != ""
	}
	if wantV6 {
		wantIPv6 = selectDarwinDefaultIPv6FromSnapshots(snaps, pref4)
		trackV6 = wantIPv6 != ""
	}
	return wantIPv4, wantIPv6, trackV4, trackV6
}

func findDarwinInterfaceIndexFromSnapshots(snaps []darwinAdapterSnapshot, ip net.IP) int {
	if ip == nil {
		return 0
	}
	v4 := ip.To4()
	for _, s := range snaps {
		if s.ifIndex <= 0 {
			continue
		}
		if v4 != nil {
			for _, raw := range s.ipv4s {
				if p := net.ParseIP(strings.TrimSpace(raw)).To4(); p != nil && p.Equal(v4) {
					return s.ifIndex
				}
			}
		} else {
			for _, raw := range s.ipv6s {
				if p := net.ParseIP(strings.Trim(strings.TrimSpace(raw.ip), "[]")); p != nil && p.Equal(ip) {
					return s.ifIndex
				}
			}
		}
	}
	return 0
}
