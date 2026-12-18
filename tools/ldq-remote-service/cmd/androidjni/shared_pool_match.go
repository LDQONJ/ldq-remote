package main

import (
	"net"
	"strings"

	tunnel "com.ldq/ldq-tunnel"
)

func isJNIRelayRouteKind(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	return k == "relay" || strings.HasPrefix(k, "relay-")
}

func extractJNILiveRttMs(st tunnel.TunnelStatus) float64 {
	if st.RttMs > 0 {
		return st.RttMs
	}
	for _, cs := range st.CandidateStats {
		if cs.Kind == st.ActiveRoute && (st.ActiveAddr == "" || cs.Addr == st.ActiveAddr) && cs.RttMs > 0 {
			return cs.RttMs
		}
	}
	return 0
}

func sameJNIEndpointAddr(a, b string) bool {
	ca := strings.TrimSpace(a)
	cb := strings.TrimSpace(b)
	if ca == "" || cb == "" {
		return false
	}
	if strings.EqualFold(ca, cb) {
		return true
	}
	ua, errA := net.ResolveUDPAddr("udp", ca)
	ub, errB := net.ResolveUDPAddr("udp", cb)
	if errA != nil || errB != nil || ua == nil || ub == nil || ua.Port != ub.Port {
		return false
	}
	return ua.IP.Equal(ub.IP)
}

func matchesJNIPreferredRoute(prefRoute, activeRoute string) bool {
	pref := strings.ToLower(strings.TrimSpace(prefRoute))
	active := strings.ToLower(strings.TrimSpace(activeRoute))
	if pref == "" {
		return true
	}
	if active == "" {
		return false
	}
	switch pref {
	case "p2p", "direct":
		return !isJNIRelayRouteKind(active)
	case "lan":
		return strings.HasPrefix(active, "lan")
	case "overlay":
		return strings.HasPrefix(active, "overlay")
	case "relay":
		return isJNIRelayRouteKind(active)
	default:
		return strings.EqualFold(pref, active)
	}
}

func matchesJNIReuseRoutePreference(prefRouteRaw, prefAddrRaw string, st tunnel.TunnelStatus) bool {
	prefRoute := strings.TrimSpace(prefRouteRaw)
	prefAddr := strings.TrimSpace(prefAddrRaw)
	if idx := strings.Index(prefRoute, "|"); idx > 0 {
		if prefAddr == "" {
			prefAddr = strings.TrimSpace(prefRoute[idx+1:])
		}
		prefRoute = strings.TrimSpace(prefRoute[:idx])
	}
	if prefAddr != "" {
		if !sameJNIEndpointAddr(prefAddr, st.ActiveAddr) && !sameJNIEndpointAddr(prefAddr, st.RemoteAddr) {
			return false
		}
	}
	if prefRoute != "" && !matchesJNIPreferredRoute(prefRoute, st.ActiveRoute) {
		return false
	}
	return true
}
