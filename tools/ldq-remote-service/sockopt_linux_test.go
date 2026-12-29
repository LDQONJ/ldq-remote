//go:build linux && !android

package tunnel

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestParseLinuxDefaultRoutesV4AndV6SkipsVirtual(t *testing.T) {
	route4 := `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
FlClash	00000000	0200001C	0003	0	0	10	00000000	0	0	0
wlp3s0	00000000	0101A8C0	0003	0	0	20600	00000000	0	0	0
enp2s0	00000000	0101A8C0	0003	0	0	100	00000000	0	0	0
Easytier-16	0000100A	00000000	0001	0	0	0	00FFFFFF	0	0	0
`
	m4 := parseLinuxDefaultRoutesV4(route4, isLinuxVirtualInterfaceName)
	if _, hasClash := m4["FlClash"]; hasClash {
		t.Fatalf("FlClash should be excluded from default routes")
	}
	if m4["wlp3s0"] != 20600 || m4["enp2s0"] != 100 {
		t.Fatalf("unexpected v4 default metrics: %#v", m4)
	}

	route6 := `00000000000000000000000000000000 00 00000000000000000000000000000000 00 fdfedcba987600000000000000000002 00000400 00000003 00000000 00000003  FlClash
00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00005078 00000001 00000000 00000003  wlp3s0
`
	m6 := parseLinuxDefaultRoutesV6(route6, isLinuxVirtualInterfaceName)
	if _, hasClash := m6["FlClash"]; hasClash {
		t.Fatalf("FlClash should be excluded from v6 default routes")
	}
	if m6["wlp3s0"] != 0x5078 {
		t.Fatalf("unexpected v6 default metric: %#v", m6)
	}
}

func TestSelectLinuxDefaultPhysicalFromSnapshots(t *testing.T) {
	snaps := []linuxAdapterSnapshot{
		{
			name:      "FlClash",
			isUp:      true,
			isVirtual: true,
			hasDefV4:  true,
			v4:        []net.IP{net.ParseIP("28.0.0.1").To4()},
		},
		{
			name:      "Easytier-16",
			isUp:      true,
			isVirtual: true,
			v4:        []net.IP{net.ParseIP("10.16.0.3").To4()},
		},
		{
			name:        "wlp3s0",
			isUp:        true,
			hasHardware: true,
			hasDefV4:    true,
			defV4Metric: 20600,
			hasDefV6:    true,
			defV6Metric: 20600,
			v4:          []net.IP{net.ParseIP("192.168.1.4").To4()},
			v6:          []net.IP{net.ParseIP("240e:3b7:3247:4fb0::1"), net.ParseIP("240e:3b7:3247:4fb0::2")},
			preferredV6: "240e:3b7:3247:4fb0::2",
		},
	}

	got4 := selectLinuxDefaultIPv4FromSnapshots(snaps)
	if got4 != "192.168.1.4" {
		t.Fatalf("want 192.168.1.4, got %q", got4)
	}
	got6 := selectLinuxDefaultIPv6FromSnapshots(snaps, got4)
	if got6 != "240e:3b7:3247:4fb0::2" {
		t.Fatalf("want preferred v6 240e:3b7:3247:4fb0::2, got %q", got6)
	}
	want4, want6, tr4, tr6 := desiredAutoBindIPsFromSnapshots(snaps, "auto", true, true)
	if !tr4 || !tr6 || want4 != "192.168.1.4" || want6 != "240e:3b7:3247:4fb0::2" {
		t.Fatalf("unexpected desiredAutoBindIPs: %q %q %v %v", want4, want6, tr4, tr6)
	}
}

func TestLinuxLiveAutoBindBypassesVirtualInterfaces(t *testing.T) {
	list, err := ListBindableInterfaces()
	if err != nil {
		t.Fatalf("ListBindableInterfaces: %v", err)
	}
	for _, it := range list {
		if it.Recommended && (it.IsVirtual || isLinuxVirtualInterface(it.Name)) {
			t.Fatalf("recommended interface must never be virtual: %+v", it)
		}
	}

	c4, c6, b4, b6, err := listenDualStackWithBind("auto", true, true)
	if err != nil {
		t.Fatalf("listenDualStackWithBind(auto): %v", err)
	}
	if c4 != nil {
		defer c4.Close()
		if b4 != "" {
			if ip4 := net.ParseIP(b4); ip4 == nil || isVirtualClashOrCGNATRange(ip4) {
				t.Fatalf("auto bound v4 IP must not be Clash/TUN range: %q", b4)
			}
			rc, rErr := c4.SyscallConn()
			if rErr == nil {
				var boundDev string
				_ = rc.Control(func(fd uintptr) {
					if dev, gErr := unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE); gErr == nil {
						boundDev = strings.TrimRight(dev, "\x00")
					}
				})
				if boundDev != "" && isLinuxVirtualInterface(boundDev) {
					t.Fatalf("SO_BINDTODEVICE bound to virtual interface %q", boundDev)
				}
			}
		}
	}
	if c6 != nil {
		defer c6.Close()
		_ = b6
	}

	// Explicit loopback must still bind cleanly without SO_BINDTODEVICE errors.
	lo4, lb4, err := listenUDPWithBind("127.0.0.1")
	if err != nil {
		t.Fatalf("listenUDPWithBind(127.0.0.1): %v", err)
	}
	lo4.Close()
	if lb4 != "127.0.0.1" {
		t.Fatalf("unexpected loopback bind %q", lb4)
	}
}

func TestLookupDualStackIPsBypassesFakeIPOnLinux(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sysIPs, err := net.DefaultResolver.LookupIP(ctx, "ip4", "stun.chat.bilibili.com")
	if err != nil || len(sysIPs) == 0 {
		t.Skip("system DNS unavailable for live Fake-IP test")
	}
	hasFake := false
	for _, ip := range sysIPs {
		if isFakeIPRange(ip) {
			hasFake = true
			break
		}
	}
	if !hasFake {
		t.Skip("host DNS is not returning Fake-IP for stun.chat.bilibili.com")
	}
	InvalidateServerDNSCache()
	ips, err := lookupDualStackIPsDefault(ctx, "stun.chat.bilibili.com")
	if err != nil {
		t.Fatalf("lookupDualStackIPsDefault failed: %v", err)
	}
	if len(ips) == 0 {
		t.Fatalf("expected non-empty resolved IPs")
	}
	for _, ip := range ips {
		if isFakeIPRange(ip) {
			t.Fatalf("expected Fake-IP to be bypassed via direct DNS, still got %v", ips)
		}
	}
}
