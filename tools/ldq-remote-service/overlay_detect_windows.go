//go:build windows

package tunnel

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winIfTypePropVirtual = 53
	winIfTypeTunnel      = 131

	winNlnsStale     = 4
	winNlnsReachable = 5
	winNlnsPermanent = 6

	winTcpTableOwnerPidListener = 3
)

type winMibIpNetRow2 struct {
	Address               windows.RawSockaddrInet
	InterfaceIndex        uint32
	InterfaceLuid         uint64
	PhysicalAddress       [32]byte
	PhysicalAddressLength uint32
	State                 uint32
	Flags                 uint8
	ReachabilityTime      uint32
}

type winMibIpNetTable2 struct {
	NumEntries uint32
	Table      [1]winMibIpNetRow2
}

type winMibTcpRowOwnerPid struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPid  uint32
}

type winMibTcpTableOwnerPid struct {
	NumEntries uint32
	Table      [1]winMibTcpRowOwnerPid
}

var (
	modIphlpapi        = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetIpNetTable2 = modIphlpapi.NewProc("GetIpNetTable2")
	procGetExtTcpTable = modIphlpapi.NewProc("GetExtendedTcpTable")
)

func rawSockaddrInetToAddr(sa windows.RawSockaddrInet) (netip.Addr, bool) {
	switch sa.Family {
	case windows.AF_INET:
		s4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(&sa))
		return netip.AddrFrom4(s4.Addr).Unmap(), true
	case windows.AF_INET6:
		s6 := (*windows.RawSockaddrInet6)(unsafe.Pointer(&sa))
		return netip.AddrFrom16(s6.Addr).Unmap(), true
	default:
		return netip.Addr{}, false
	}
}

func collectWindowsRoutesByIfIndex() map[uint32][]OverlayRouteEntry {
	out := make(map[uint32][]OverlayRouteEntry)
	var tbl *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_UNSPEC, &tbl); err != nil || tbl == nil {
		return out
	}
	defer windows.FreeMibTable(unsafe.Pointer(tbl))

	for _, row := range tbl.Rows() {
		if row.Loopback != 0 || row.InterfaceIndex == 0 {
			continue
		}
		dstAddr, ok := rawSockaddrInetToAddr(row.DestinationPrefix.Prefix)
		if !ok || !dstAddr.IsValid() {
			continue
		}
		bits := int(row.DestinationPrefix.PrefixLength)
		maxBits := 32
		if dstAddr.Is6() {
			maxBits = 128
		}
		if bits < 0 || bits > maxBits {
			continue
		}
		prefix := netip.PrefixFrom(dstAddr, bits).Masked()
		gwAddr, _ := rawSockaddrInetToAddr(row.NextHop)
		isDefault := isDefaultOrHalfSpacePrefix(prefix)
		isHost := bits == maxBits && !dstAddr.IsUnspecified()
		out[row.InterfaceIndex] = append(out[row.InterfaceIndex], OverlayRouteEntry{
			Prefix:      prefix,
			IsHostRoute: isHost,
			IsDefault:   isDefault,
			Gateway:     gwAddr,
		})
	}
	return out
}

func collectWindowsNeighborsByIfIndex() map[uint32][]netip.Addr {
	out := make(map[uint32][]netip.Addr)
	if procGetIpNetTable2.Find() != nil {
		return out
	}
	var tbl *winMibIpNetTable2
	r1, _, _ := procGetIpNetTable2.Call(uintptr(windows.AF_UNSPEC), uintptr(unsafe.Pointer(&tbl)))
	if r1 != 0 || tbl == nil {
		return out
	}
	defer windows.FreeMibTable(unsafe.Pointer(tbl))

	count := int(tbl.NumEntries)
	if count <= 0 || count > 65536 {
		return out
	}
	rows := unsafe.Slice(&tbl.Table[0], count)
	for _, row := range rows {
		if row.InterfaceIndex == 0 {
			continue
		}
		if row.State != winNlnsStale && row.State != winNlnsReachable && row.State != winNlnsPermanent {
			continue
		}
		addr, ok := rawSockaddrInetToAddr(row.Address)
		if !ok || !addr.IsValid() {
			continue
		}
		if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() {
			continue
		}
		out[row.InterfaceIndex] = append(out[row.InterfaceIndex], addr)
	}
	return out
}

func collectOSOverlaySnapshot() OverlaySnapshot {
	snap := OverlaySnapshot{CapturedAt: time.Now()}
	const flags = windows.GAA_FLAG_INCLUDE_PREFIX |
		windows.GAA_FLAG_SKIP_ANYCAST |
		windows.GAA_FLAG_SKIP_MULTICAST

	size := uint32(16384)
	var buf []byte
	for i := 0; i < 4; i++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW || i == 3 {
			return snap
		}
	}

	routesByIf := collectWindowsRoutesByIfIndex()
	neighborsByIf := collectWindowsNeighborsByIfIndex()

	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		idx := int(aa.IfIndex)
		v6Idx := int(aa.Ipv6IfIndex)
		if idx == 0 {
			idx = v6Idx
		}
		name := ""
		if aa.FriendlyName != nil {
			name = windows.UTF16PtrToString(aa.FriendlyName)
		}
		desc := ""
		if aa.Description != nil {
			desc = windows.UTF16PtrToString(aa.Description)
		}

		var v4s []netip.Prefix
		var v6s []netip.Prefix
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			ip := ua.Address.IP()
			if ip == nil {
				continue
			}
			if ua.DadState == windows.IpDadStateInvalid ||
				ua.DadState == windows.IpDadStateDuplicate ||
				ua.DadState == windows.IpDadStateDeprecated {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				if v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsUnspecified() {
					continue
				}
				addr, ok := netip.AddrFromSlice(v4)
				if !ok {
					continue
				}
				bits := int(ua.OnLinkPrefixLength)
				if bits <= 0 || bits > 32 {
					bits = 32
				}
				v4s = append(v4s, netip.PrefixFrom(addr.Unmap(), bits))
			} else if ip.To16() != nil {
				if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
					continue
				}
				if ua.DadState != windows.IpDadStatePreferred || ua.PreferredLifetime == 0 {
					continue
				}
				addr, ok := netip.AddrFromSlice(ip)
				if !ok {
					continue
				}
				bits := int(ua.OnLinkPrefixLength)
				if bits <= 0 || bits > 128 {
					bits = 128
				}
				v6s = append(v6s, netip.PrefixFrom(addr.Unmap(), bits))
			}
		}

		var dnsServers []netip.Addr
		for da := aa.FirstDnsServerAddress; da != nil; da = da.Next {
			if ip := da.Address.IP(); ip != nil {
				if a, ok := netIPToNetipAddr(ip); ok && a.IsValid() {
					dnsServers = append(dnsServers, a)
				}
			}
		}

		var routes []OverlayRouteEntry
		if idx > 0 {
			routes = append(routes, routesByIf[uint32(idx)]...)
		}
		if v6Idx > 0 && v6Idx != idx {
			routes = append(routes, routesByIf[uint32(v6Idx)]...)
		}

		var neighbors []netip.Addr
		if idx > 0 {
			neighbors = append(neighbors, neighborsByIf[uint32(idx)]...)
		}
		if v6Idx > 0 && v6Idx != idx {
			neighbors = append(neighbors, neighborsByIf[uint32(v6Idx)]...)
		}

		isTunnelHint := aa.IfType == winIfTypeTunnel || aa.IfType == winIfTypePropVirtual || aa.TunnelType != 0
		appendClassifiedOSInterface(&snap, name, desc, idx, v6Idx, isTunnelHint, v4s, v6s, dnsServers, routes, neighbors)
	}
	return snap
}

type winRunningProc struct {
	pid     uint32
	exeName string
	exePath string
}

func findWindowsRunningProcesses(names map[string]struct{}) []winRunningProc {
	hSnap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(hSnap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(hSnap, &pe); err != nil {
		return nil
	}

	var out []winRunningProc
	for {
		exe := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		if _, match := names[exe]; match {
			proc := winRunningProc{pid: pe.ProcessID, exeName: exe}
			if hProc, oErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID); oErr == nil {
				var buf [windows.MAX_PATH * 2]uint16
				sz := uint32(len(buf))
				if qErr := windows.QueryFullProcessImageName(hProc, 0, &buf[0], &sz); qErr == nil && sz > 0 {
					proc.exePath = windows.UTF16ToString(buf[:sz])
				}
				_ = windows.CloseHandle(hProc)
			}
			out = append(out, proc)
		}
		if err := windows.Process32Next(hSnap, &pe); err != nil {
			break
		}
	}
	return out
}

func findWindowsLoopbackTCPPortsByPID(pid uint32) []int {
	if pid == 0 || procGetExtTcpTable.Find() != nil {
		return nil
	}
	var size uint32 = 8192
	for i := 0; i < 4; i++ {
		buf := make([]byte, size)
		r1, _, _ := procGetExtTcpTable.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
			0,
			uintptr(windows.AF_INET),
			uintptr(winTcpTableOwnerPidListener),
			0,
		)
		if r1 == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if r1 != 0 {
			return nil
		}
		tbl := (*winMibTcpTableOwnerPid)(unsafe.Pointer(&buf[0]))
		cnt := int(tbl.NumEntries)
		if cnt <= 0 || cnt > 65536 {
			return nil
		}
		rows := unsafe.Slice(&tbl.Table[0], cnt)
		seen := make(map[int]struct{})
		var ports []int
		for _, r := range rows {
			if r.OwningPid != pid {
				continue
			}
			var ipB [4]byte
			binary.NativeEndian.PutUint32(ipB[:], r.LocalAddr)
			// Accept 127.0.0.1 or 0.0.0.0 loopback listeners.
			if ipB != [4]byte{127, 0, 0, 1} && ipB != [4]byte{0, 0, 0, 0} {
				continue
			}
			port := int(binary.BigEndian.Uint16([]byte{byte(r.LocalPort), byte(r.LocalPort >> 8)}))
			if port > 0 && port <= 65535 {
				if _, ok := seen[port]; !ok {
					seen[port] = struct{}{}
					ports = append(ports, port)
				}
			}
		}
		sort.Ints(ports)
		return ports
	}
	return nil
}

type namedPipeConn struct {
	f *os.File
}

func (c *namedPipeConn) Read(b []byte) (int, error)         { return c.f.Read(b) }
func (c *namedPipeConn) Write(b []byte) (int, error)        { return c.f.Write(b) }
func (c *namedPipeConn) Close() error                       { return c.f.Close() }
func (c *namedPipeConn) LocalAddr() net.Addr                { return &net.UnixAddr{Name: "pipe", Net: "pipe"} }
func (c *namedPipeConn) RemoteAddr() net.Addr               { return &net.UnixAddr{Name: "pipe", Net: "pipe"} }
func (c *namedPipeConn) SetDeadline(t time.Time) error      { return nil }
func (c *namedPipeConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *namedPipeConn) SetWriteDeadline(t time.Time) error { return nil }

func queryTailscaleLocalAPIPipe(ctx context.Context) []netip.Addr {
	const pipePath = `\\.\pipe\ProtectedPrefix\Administrators\Tailscale\tailscaled`
	p16, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil
	}
	h, err := windows.CreateFile(
		p16,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil
	}
	f := os.NewFile(uintptr(h), pipePath)
	conn := &namedPipeConn{f: f}
	defer conn.Close()

	reqCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
				return conn, nil
			},
		},
		Timeout: 200 * time.Millisecond,
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/status", nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil || resp == nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil
	}
	return parseTailscaleStatusPeersJSON(body)
}

func runHiddenDesktopCommand(ctx context.Context, exePath string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cctx, exePath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Output()
}

func queryTailscaleWindowsProvider(ctx context.Context, procs []winRunningProc) []netip.Addr {
	if ips := queryTailscaleLocalAPIPipe(ctx); len(ips) > 0 {
		return ips
	}
	var candidates []string
	for _, p := range procs {
		if p.exeName == "tailscaled.exe" || p.exeName == "tailscale-ipn.exe" {
			if p.exePath != "" {
				candidates = append(candidates, filepath.Join(filepath.Dir(p.exePath), "tailscale.exe"))
			}
		}
	}
	candidates = append(candidates, `C:\Program Files\Tailscale\tailscale.exe`)
	for _, cli := range candidates {
		if _, err := os.Stat(cli); err != nil {
			continue
		}
		if raw, err := runHiddenDesktopCommand(ctx, cli, "status", "--json"); err == nil {
			if ips := parseTailscaleStatusPeersJSON(raw); len(ips) > 0 {
				return ips
			}
		}
	}
	return nil
}

func queryEasyTierWindowsProvider(ctx context.Context, procs []winRunningProc) []netip.Addr {
	for _, p := range procs {
		if p.exeName != "easytier-core.exe" && p.exeName != "easytier-gui.exe" {
			continue
		}
		if p.exePath == "" {
			continue
		}
		cli := filepath.Join(filepath.Dir(p.exePath), "easytier-cli.exe")
		if _, err := os.Stat(cli); err != nil {
			continue
		}
		ports := findWindowsLoopbackTCPPortsByPID(p.pid)
		tried := make(map[int]struct{})
		ports = append(ports, 15888)
		for _, port := range ports {
			if _, ok := tried[port]; ok {
				continue
			}
			tried[port] = struct{}{}
			rpcPortal := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
			if raw, err := runHiddenDesktopCommand(ctx, cli, "-p", rpcPortal, "-o", "json", "peer"); err == nil {
				if ips := extractOverlayIPsFromText(string(raw)); len(ips) > 0 {
					return ips
				}
			}
			if raw, err := runHiddenDesktopCommand(ctx, cli, "-p", rpcPortal, "peer"); err == nil {
				if ips := extractOverlayIPsFromText(string(raw)); len(ips) > 0 {
					return ips
				}
			}
		}
	}
	return nil
}

func collectDesktopOverlayProviderIPs(ctx context.Context, snap OverlaySnapshot) []netip.Addr {
	if len(snap.Interfaces) == 0 {
		return nil
	}
	hasTS := false
	hasET := false
	for _, oi := range snap.Interfaces {
		switch oi.Tag {
		case OverlayTagTailscale:
			hasTS = true
		case OverlayTagEasyTier:
			hasET = true
		}
	}

	procs := findWindowsRunningProcesses(map[string]struct{}{
		"tailscaled.exe":    {},
		"tailscale-ipn.exe": {},
		"easytier-core.exe": {},
		"easytier-gui.exe":  {},
	})

	var out []netip.Addr
	if hasTS || len(procs) > 0 {
		out = append(out, queryTailscaleWindowsProvider(ctx, procs)...)
	}
	if hasET || len(procs) > 0 {
		out = append(out, queryEasyTierWindowsProvider(ctx, procs)...)
	}
	return out
}
