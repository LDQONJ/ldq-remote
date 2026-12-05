package tunnel

import (
	"net"
	"testing"
)

func TestSelectDarwinDefaultPhysicalNICPrefersPrimaryEn0OverEn1AndUtun(t *testing.T) {
	snaps := []darwinAdapterSnapshot{
		{
			name:      "utun6",
			ifIndex:   18,
			isUp:      true,
			isVirtual: true,
			ipv4s:     []string{"198.18.0.1"},
			ipv6s: []darwinIPv6Addr{
				{ip: "fd00:db8::1", secured: true},
			},
		},
		{
			name:     "en1",
			ifIndex:  8,
			isUp:     true,
			default4: 1, // RTF_IFSCOPE backup default route
			default6: 1,
			ipv4s:    []string{"192.168.10.237"},
			ipv6s: []darwinIPv6Addr{
				{ip: "2001:db8:1::237", secured: true},
			},
		},
		{
			name:     "en0",
			ifIndex:  7,
			isUp:     true,
			default4: 2, // unscoped primary default route
			default6: 2,
			ipv4s:    []string{"192.168.10.175"},
			ipv6s: []darwinIPv6Addr{
				{ip: "2001:db8:1::10", secured: true, preferredPrefix: true},
				{ip: "2001:db8:1::11", temporary: true, preferredPrefix: true},
				{ip: "2001:db8:2::20", secured: true},
				{ip: "2001:db8:2::21", temporary: true},
			},
		},
	}

	gotV4 := selectDarwinDefaultIPv4FromSnapshots(snaps)
	if gotV4 != "192.168.10.175" {
		t.Fatalf("expected primary en0 IPv4 192.168.10.175, got %q", gotV4)
	}

	gotV6 := selectDarwinDefaultIPv6FromSnapshots(snaps, gotV4)
	if gotV6 != "2001:db8:1::10" {
		t.Fatalf("expected stable secured en0 IPv6 2001:db8:1::10, got %q", gotV6)
	}

	wantV4, wantV6, trackV4, trackV6 := desiredDarwinAutoBindIPsFromSnapshots(snaps, "auto", true, true)
	if !trackV4 || !trackV6 || wantV4 != gotV4 || wantV6 != gotV6 {
		t.Fatalf("unexpected desired auto bind: got=(%q,%q,%v,%v)", wantV4, wantV6, trackV4, trackV6)
	}

	// Explicit physical IPv4 bind still pairs the matching NIC's stable IPv6.
	expV4, expV6, tr4, tr6 := desiredDarwinAutoBindIPsFromSnapshots(snaps, "192.168.10.237", true, true)
	if tr4 || expV4 != "" || !tr6 || expV6 != "2001:db8:1::237" {
		t.Fatalf("unexpected explicit IPv4 desired v6: got=(%q,%q,%v,%v)", expV4, expV6, tr4, tr6)
	}

	// Loopback bindIP used in tests must leave IPv6 tracking disabled.
	lbV4, lbV6, lbTr4, lbTr6 := desiredDarwinAutoBindIPsFromSnapshots(snaps, "127.0.0.1", true, true)
	if lbTr4 || lbTr6 || lbV4 != "" || lbV6 != "" {
		t.Fatalf("expected loopback bindIP not to track physical NICs, got=(%q,%q,%v,%v)", lbV4, lbV6, lbTr4, lbTr6)
	}
}

func TestSelectDarwinIPv6SkipsTentativeDeprecatedTemporaryAndPicksActivePrefix(t *testing.T) {
	snaps := []darwinAdapterSnapshot{
		{
			name:     "en0",
			ifIndex:  7,
			isUp:     true,
			default6: 2,
			ipv4s:    []string{"192.168.10.175"},
			ipv6s: []darwinIPv6Addr{
				// Deprecated and tentative addresses must not beat healthy secured address.
				{ip: "2001:db8:1::1", deprecated: true, secured: true, preferredPrefix: true},
				{ip: "2001:db8:1::2", tentative: true, secured: true, preferredPrefix: true},
				{ip: "2001:db8:1::3", detached: true, secured: true, preferredPrefix: true},
				// Old prefix secured vs active prefix non-temporary SLAAC.
				{ip: "2001:db8:2::10", secured: true, preferredPrefix: false},
				{ip: "2001:db8:1::4", secured: false, temporary: false, deprecated: false, preferredPrefix: true},
				{ip: "2001:db8:1::5", temporary: true, preferredPrefix: true},
			},
		},
	}

	got := selectDarwinDefaultIPv6FromSnapshots(snaps, "192.168.10.175")
	if got != "2001:db8:1::4" {
		t.Fatalf("expected active-prefix non-temporary IPv6 2001:db8:1::4, got %q", got)
	}
}

func TestSelectBestDarwinDefaultRoutePrefersUnscopedGateway(t *testing.T) {
	routes := []darwinDefaultRouteCandidate{
		{
			ifIndex:   8,
			family:    4,
			gateway:   net.ParseIP("192.168.10.1").To4(),
			isGateway: true,
			isIfScope: true, // en1 backup default
		},
		{
			ifIndex:   5,
			family:    4,
			isGateway: false, // link-only entry
			isIfScope: false,
		},
		{
			ifIndex:   7,
			family:    4,
			gateway:   net.ParseIP("192.168.10.1").To4(),
			isGateway: true,
			isIfScope: false, // en0 primary default
		},
	}

	ifIdx, gw := selectBestDarwinDefaultRoute(routes, 4, true)
	if ifIdx != 7 || gw == nil || gw.String() != "192.168.10.1" {
		t.Fatalf("expected unscoped gateway on ifIndex 7, got ifIndex=%d gw=%v", ifIdx, gw)
	}
}
