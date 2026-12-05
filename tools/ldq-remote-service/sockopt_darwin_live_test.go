//go:build darwin

package tunnel

import (
	"net"
	"strings"
	"testing"
)

func TestDarwinBindSkipsVirtualInterfacesAndSupportsLoopback(t *testing.T) {
	ifaces, err := ListBindableInterfaces()
	if err != nil {
		t.Fatalf("ListBindableInterfaces: %v", err)
	}
	for _, it := range ifaces {
		if it.Recommended && (it.IsVirtual || isVirtualInterfaceName(it.Name)) {
			t.Fatalf("recommended darwin interface must never be virtual: %+v", it)
		}
		if it.Family == "ipv6" && it.Recommended {
			ip := net.ParseIP(it.IP)
			if !isGlobalUnicastIPv6(ip) || strings.HasPrefix(strings.ToLower(it.IP), "fd") {
				t.Fatalf("recommended darwin IPv6 must be non-ULA global unicast: %+v", it)
			}
		}
	}

	c4, c6, b4, b6, err := listenDualStackWithBind("127.0.0.1", true, true)
	if err != nil {
		t.Fatalf("listenDualStackWithBind(127.0.0.1): %v", err)
	}
	if c4 == nil || b4 != "127.0.0.1" {
		t.Fatalf("expected bound 127.0.0.1 v4 conn, got conn=%v bind=%q", c4, b4)
	}
	_ = c4.Close()
	if c6 != nil {
		_ = c6.Close()
		t.Fatalf("expected explicit 127.0.0.1 bind to stay IPv4-only, got unexpected v6 bind=%q", b6)
	}
	v6Only4, v6Only6, _, b6Only, v6Err := listenDualStackWithBind("::1", false, true)
	if v6Err != nil {
		t.Fatalf("listenDualStackWithBind(::1): %v", v6Err)
	}
	if v6Only4 != nil {
		_ = v6Only4.Close()
		t.Fatalf("expected ::1 bind to stay IPv6-only")
	}
	if v6Only6 == nil || b6Only != "::1" {
		if v6Only6 != nil {
			_ = v6Only6.Close()
		}
		t.Fatalf("expected ::1 v6 socket, got conn=%v bind=%q", v6Only6, b6Only)
	}
	_ = v6Only6.Close()

	auto4, auto6, ab4, _, aErr := listenDualStackWithBind("auto", true, true)
	if aErr != nil {
		t.Fatalf("listenDualStackWithBind(auto): %v", aErr)
	}
	if auto4 != nil {
		_ = auto4.Close()
		if ip := net.ParseIP(ab4); ip != nil && isVirtualClashOrCGNATRange(ip) {
			t.Fatalf("auto bind must never choose virtual/CGNAT IP %q", ab4)
		}
	}
	if auto6 != nil {
		_ = auto6.Close()
	}
}
