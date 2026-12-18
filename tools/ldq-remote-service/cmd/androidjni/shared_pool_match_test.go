package main

import (
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestMatchesJNIReuseRoutePreference(t *testing.T) {
	p2pSt := tunnel.TunnelStatus{
		Connected:   true,
		ActiveRoute: tunnel.RouteP2PV4,
		ActiveAddr:  "42.228.231.6:58619",
		RemoteAddr:  "42.228.231.6:58619",
	}
	lanSt := tunnel.TunnelStatus{
		Connected:   true,
		ActiveRoute: tunnel.RouteLanV4,
		ActiveAddr:  "192.168.1.9:54010",
		RemoteAddr:  "192.168.1.9:54010",
	}
	relaySt := tunnel.TunnelStatus{
		Connected:   true,
		ActiveRoute: tunnel.RouteRelayV4,
		ActiveAddr:  "119.29.89.144:34890",
		RemoteAddr:  "119.29.89.144:34890",
	}

	if !matchesJNIReuseRoutePreference("", "", p2pSt) {
		t.Fatalf("empty preference must reuse live slot")
	}
	if !matchesJNIReuseRoutePreference("p2p", "", p2pSt) {
		t.Fatalf("coarse probeRoute 'p2p' must reuse live p2p-v4 slot")
	}
	if !matchesJNIReuseRoutePreference("p2p", "", lanSt) {
		t.Fatalf("coarse probeRoute 'p2p' must reuse live lan-v4 slot")
	}
	if matchesJNIReuseRoutePreference("p2p", "", relaySt) {
		t.Fatalf("coarse probeRoute 'p2p' must not reuse relay-v4 slot")
	}
	if matchesJNIReuseRoutePreference(tunnel.RouteRelayV4, "", p2pSt) {
		t.Fatalf("explicit switch to relay-v4 must bypass live p2p-v4 slot")
	}
	if !matchesJNIReuseRoutePreference(tunnel.RouteP2PV4, "42.228.231.6:58619", p2pSt) {
		t.Fatalf("matching route+addr must reuse live slot")
	}
	if matchesJNIReuseRoutePreference(tunnel.RouteP2PV4, "42.228.231.6:59999", p2pSt) {
		t.Fatalf("explicitly requested different addr must bypass live slot")
	}
	if matchesJNIReuseRoutePreference("p2p-v4|42.228.231.6:59999", "", p2pSt) {
		t.Fatalf("pipe-qualified different addr must bypass live slot")
	}
}

func TestExtractJNILiveRttMs(t *testing.T) {
	if got := extractJNILiveRttMs(tunnel.TunnelStatus{RttMs: 12.5, ActiveRoute: tunnel.RouteP2PV4}); got != 12.5 {
		t.Fatalf("expected direct status RttMs=12.5, got %v", got)
	}
	candFallback := tunnel.TunnelStatus{
		RttMs:       0,
		ActiveRoute: tunnel.RouteP2PV4,
		ActiveAddr:  "42.228.231.6:58619",
		CandidateStats: []tunnel.RouteQualityMetric{
			{Kind: tunnel.RouteRelayV4, Addr: "119.29.89.144:34890", RttMs: 44.0},
			{Kind: tunnel.RouteP2PV4, Addr: "42.228.231.6:58619", RttMs: 1.4},
		},
	}
	if got := extractJNILiveRttMs(candFallback); got != 1.4 {
		t.Fatalf("expected candidate fallback RttMs=1.4, got %v", got)
	}
}
