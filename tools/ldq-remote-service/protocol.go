package tunnel

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// controlMagic prefixes every non-QUIC control/hole-punch datagram.
// Byte 0 (0x1D) intentionally clears QUIC's RFC 9000 Fixed Bit (0x40), guaranteeing
// zero collision with QUIC v1 long/short headers on a shared UDP socket.
var controlMagic = [4]byte{0x1D, 'L', 'D', 'Q'}

const controlVersion byte = 1

type MsgType string

const (
	MsgRegister        MsgType = "register"
	MsgJoin            MsgType = "join"
	MsgRegistered      MsgType = "registered"
	MsgPeerInfo        MsgType = "peer_info"
	MsgPunchPing       MsgType = "punch_ping"
	MsgPunchPong       MsgType = "punch_pong"
	MsgLanPairDiscover MsgType = "lan_pair_discover"
	MsgLanPairOffer    MsgType = "lan_pair_offer"
	MsgLanHostDiscover MsgType = "lan_host_discover"
	MsgLanHostOffer    MsgType = "lan_host_offer"
	MsgPairRegister    MsgType = "pair_register"
	MsgPairQuery       MsgType = "pair_query"
	MsgPairPeerInfo    MsgType = "pair_peer_info"
	MsgHostStatusQuery MsgType = "host_status_query"
	MsgHostStatusReply MsgType = "host_status_reply"
	MsgExtendBeacon    MsgType = "extend_beacon"
	MsgExtendInvite    MsgType = "extend_invite"
	MsgExtendAck       MsgType = "extend_ack"
	MsgPunchCoord      MsgType = "punch_coord"
	MsgNatProbe        MsgType = "nat_probe"
	MsgNatProbeResp    MsgType = "nat_probe_resp"
	MsgSessionKick     MsgType = "session_kick"
	MsgSessionKickAck  MsgType = "session_kick_ack"
	MsgError           MsgType = "error"
)

// AggressivePunchPlan carries peer-authenticated hole-punch coordination parameters
// sent from an aggressive-mode client to the peer host via signaling, relay, or QUIC stream.
type AggressivePunchPlan struct {
	Action     string `json:"act"`            // "burst" | "easy_sym" | "hard_sym"
	PunchID    string `json:"pid"`            // 16..32 hex transaction id
	ClientNat  string `json:"nat,omitempty"`  // "cone" | "easy_inc" | "easy_dec" | "hard_sym" | "unknown"
	PublicIP   string `json:"ip,omitempty"`   // client observed public IPv4
	BasePort   int    `json:"bp,omitempty"`   // base external port observed before spray
	StepDir    int    `json:"sd,omitempty"`   // +1 incremental, -1 decremental, 0 bidirectional
	PortSpan   int    `json:"ps,omitempty"`   // max ports to probe (bounded server-side)
	Round      int    `json:"rd,omitempty"`   // attempt round (1..N)
	PortSeed   uint32 `json:"seed,omitempty"` // shuffled port table start offset
	DurationMs int    `json:"dur,omitempty"`  // max coordination duration in ms
	WireVer    int    `json:"wv,omitempty"`   // 2 = peer supports AES-GCM encrypted punch v2 & neutral ALPN
}

const ErrRelayDisabledByServer = "当前节点仅提供P2P打洞直连远控，暂不提供中继服务"

type CandidateEndpoint struct {
	Kind string `json:"k"` // "lan-v4" | "lan-v6" | "p2p-v4" | "p2p-v6" | "relay-v4" | "relay-v6"
	Addr string `json:"a"`
}

type ExtendDisplayOptions struct {
	Width          int    `json:"width,omitempty"`
	Height         int    `json:"height,omitempty"`
	FPS            int    `json:"fps,omitempty"`
	BitrateMbps    int    `json:"bitrateMbps,omitempty"`
	ScalePercent   int    `json:"scalePercent,omitempty"`
	Orientation    string `json:"orientation,omitempty"` // "landscape" | "portrait"
	Placement      string `json:"placement,omitempty"`   // "right" | "left" | "top" | "bottom"
	AdaptiveCutout bool   `json:"adaptiveCutout,omitempty"`
	NativeMode     bool   `json:"nativeMode"`
}

// RemoteControllerInfo describes an active remote-control session (DirectStream or RDP)
// currently attached to a remote host. Extended displays and standalone file transfers are excluded.
type RemoteControllerInfo struct {
	SessionID   string `json:"sessionId"`
	ClientFP    string `json:"clientFp"`             // 16-char lowercase hex prefix of controller cert fingerprint
	DeviceName  string `json:"deviceName"`           // Sanitized friendly device name
	DeviceType  string `json:"deviceType,omitempty"` // "android" | "pc" | "tablet" | "mobile" | ""
	HostOS      string `json:"hostOs,omitempty"`     // Controller OS ("windows" | "darwin" | "linux") when available
	Protocol    string `json:"protocol"`             // "stream" | "rdp"
	StartedAtMs int64  `json:"startedAtMs"`
}

type ControlPacket struct {
	Type             MsgType               `json:"t"`
	Room             string                `json:"r,omitempty"`
	Role             string                `json:"role,omitempty"`
	Mode             string                `json:"mode,omitempty"`
	CertFP           string                `json:"fp,omitempty"`
	Timestamp        int64                 `json:"ts,omitempty"`
	Nonce            string                `json:"nonce,omitempty"`
	Sig              string                `json:"sig,omitempty"`
	PeerSig          string                `json:"psig,omitempty"`
	Observed         string                `json:"obs,omitempty"`
	PeerPublic       string                `json:"pub,omitempty"`
	PeerFP           string                `json:"pfp,omitempty"`
	LocalAddrs       []string              `json:"locals,omitempty"`
	ServerAddrs      []string              `json:"srvs,omitempty"`
	Candidates       []CandidateEndpoint   `json:"cands,omitempty"`
	ProbeRoute       string                `json:"pr,omitempty"`
	Seq              int                   `json:"seq,omitempty"`
	SentNs           int64                 `json:"ns,omitempty"`
	PairKey          string                `json:"pk,omitempty"`
	HostName         string                `json:"hn,omitempty"`
	PairSalt         string                `json:"psalt,omitempty"`
	RemainingSec     int                   `json:"rem,omitempty"`
	Online           bool                  `json:"on,omitempty"`
	HostLastSeenMs   int64                 `json:"hls,omitempty"`
	WallpaperHash    string                `json:"wh,omitempty"`
	HostOS           string                `json:"hos,omitempty"`
	RelayRttMs       int64                 `json:"rrtt,omitempty"`
	RelayDisabled    bool                  `json:"rd,omitempty"`
	RelayMux         bool                  `json:"rmux,omitempty"`
	CtrlStatusBlob   string                `json:"csb,omitempty"`
	E2EBlob          string                `json:"eb,omitempty"`
	ExtendDeviceName string                `json:"edn,omitempty"`
	ExtendScreenW    int                   `json:"esw,omitempty"`
	ExtendScreenH    int                   `json:"esh,omitempty"`
	ExtendSessionID  string                `json:"esid,omitempty"`
	ExtendOptions    *ExtendDisplayOptions `json:"eopt,omitempty"`
	ExtendTransport  string                `json:"etran,omitempty"`
	AggressivePunch  bool                  `json:"ap,omitempty"`
	PunchID          string                `json:"pid,omitempty"`
	PunchPlan        *AggressivePunchPlan  `json:"pp,omitempty"`
	WireCaps         string                `json:"wc,omitempty"`
}

// relayMuxMagic prefixes UDP datagrams multiplexed between a Relay server and a Host
// so multiple clients sharing the same room on the same relay can maintain isolated
// QUIC connections without overwriting each other's route or dropping end-of-session frames.
// Byte 0 (0x1F) keeps QUIC Fixed Bit (0x40) clear and avoids control (0x1D) & media (0x1E).
var relayMuxMagic = [4]byte{0x1F, 'L', 'R', 'M'}

const relayMuxHeaderBytes = 8 // [4B magic][4B uint32BE slotID]

// NormalizeHostOS canonicalizes a host operating system tag across Windows, macOS (darwin), Linux, and Android.
func NormalizeHostOS(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "windows", "win", "win32":
		return "windows"
	case "darwin", "mac", "macos", "osx":
		return "darwin"
	case "linux":
		return "linux"
	case "android":
		return "android"
	default:
		return ""
	}
}

// CurrentHostOS returns the canonical OS identifier for the current process.
func CurrentHostOS() string {
	return NormalizeHostOS(runtime.GOOS)
}

func isRelayMuxPacket(b []byte) bool {
	return len(b) > relayMuxHeaderBytes &&
		b[0] == relayMuxMagic[0] &&
		b[1] == relayMuxMagic[1] &&
		b[2] == relayMuxMagic[2] &&
		b[3] == relayMuxMagic[3]
}

func wrapRelayMuxPacket(dst, payload []byte, slotID uint32) []byte {
	need := relayMuxHeaderBytes + len(payload)
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	copy(dst[0:4], relayMuxMagic[:])
	binary.BigEndian.PutUint32(dst[4:8], slotID)
	copy(dst[relayMuxHeaderBytes:], payload)
	return dst
}

func unwrapRelayMuxPacket(raw []byte) (slotID uint32, inner []byte, ok bool) {
	if !isRelayMuxPacket(raw) {
		return 0, nil, false
	}
	slotID = binary.BigEndian.Uint32(raw[4:8])
	inner = raw[relayMuxHeaderBytes:]
	if slotID == 0 || len(inner) == 0 {
		return 0, nil, false
	}
	return slotID, inner, true
}

func isControlPacket(b []byte) bool {
	return len(b) >= 6 && b[0] == controlMagic[0] && b[1] == controlMagic[1] && b[2] == controlMagic[2] && b[3] == controlMagic[3]
}

func encodeControlPacket(p ControlPacket) ([]byte, error) {
	payload, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 6+len(payload))
	copy(out[0:4], controlMagic[:])
	out[4] = controlVersion
	out[5] = 0
	copy(out[6:], payload)
	return out, nil
}

func decodeControlPacket(b []byte) (ControlPacket, error) {
	var p ControlPacket
	if !isControlPacket(b) {
		return p, errors.New("not a control packet")
	}
	if b[4] != controlVersion {
		return p, errors.New("unsupported control version")
	}
	if err := json.Unmarshal(b[6:], &p); err != nil {
		return p, err
	}
	return p, nil
}

// Stream handshake frame: [1 byte type][2 byte uint16 len][token bytes]
const streamTypeTCPProxy byte = 1

func writeStreamHeader(buf []byte, token string) []byte {
	tokBytes := []byte(token)
	if len(tokBytes) > 256 {
		tokBytes = tokBytes[:256]
	}
	need := 3 + len(tokBytes)
	if cap(buf) < need {
		buf = make([]byte, need)
	} else {
		buf = buf[:need]
	}
	buf[0] = streamTypeTCPProxy
	binary.BigEndian.PutUint16(buf[1:3], uint16(len(tokBytes)))
	copy(buf[3:], tokBytes)
	return buf
}

const maxAdvertisedLocalIPv4s = 3

func selectLocalLANIPv4s(ips []net.IP, port int) []string {
	if port <= 0 || len(ips) == 0 {
		return nil
	}
	var valid []net.IP
	for _, raw := range ips {
		v4 := raw.To4()
		if v4 == nil || v4.IsUnspecified() || v4.IsMulticast() || isVirtualClashOrCGNATRange(v4) {
			continue
		}
		valid = append(valid, net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4())
	}
	if len(valid) == 0 {
		return nil
	}
	// Deterministic ascending byte order picks the primary lower-octet IP when a NIC/VNIC has multiple secondary IPs in the same /24.
	sort.Slice(valid, func(i, j int) bool {
		a, b := valid[i], valid[j]
		for k := 0; k < 4; k++ {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return false
	})

	type cand struct {
		addr  string
		score int
	}
	seenSubnet := make(map[[3]byte]struct{}, len(valid))
	var chosen []cand
	for _, v4 := range valid {
		subnet := [3]byte{v4[0], v4[1], v4[2]}
		if _, exists := seenSubnet[subnet]; exists {
			continue
		}
		seenSubnet[subnet] = struct{}{}
		addr := (&net.UDPAddr{IP: v4, Port: port}).String()
		chosen = append(chosen, cand{addr: addr, score: lanIPPriorityScore(addr)})
	}
	sort.SliceStable(chosen, func(i, j int) bool {
		return chosen[i].score < chosen[j].score
	})
	if len(chosen) > maxAdvertisedLocalIPv4s {
		chosen = chosen[:maxAdvertisedLocalIPv4s]
	}
	out := make([]string, len(chosen))
	for i := range chosen {
		out[i] = chosen[i].addr
	}
	return out
}

func collectLocalIPv4s(port int) []string {
	if port <= 0 {
		return nil
	}
	var ips []net.IP
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
				continue
			}
			if isVirtualInterfaceName(iface.Name) {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				ipNet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				ips = append(ips, ipNet.IP)
			}
		}
	}
	for _, raw := range getAndroidWifiHint().LocalIPv4s {
		if ip := net.ParseIP(raw); ip != nil {
			ips = append(ips, ip)
		}
	}
	return selectLocalLANIPv4s(ips, port)
}

func collectLocalGlobalIPv6s(port int) []string {
	if port <= 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	appendIPv6 := func(ip net.IP) bool {
		if !isGlobalUnicastIPv6(ip) {
			return false
		}
		addr := formatHostPort(ip.String(), port)
		if _, exists := seen[addr]; exists {
			return false
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
		return len(out) >= 2
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
				continue
			}
			if isVirtualInterfaceName(iface.Name) {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				ipNet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				if appendIPv6(ipNet.IP) {
					return out
				}
			}
		}
	}
	for _, raw := range getAndroidWifiHint().LocalIPv6s {
		if ip := net.ParseIP(raw); ip != nil && appendIPv6(ip) {
			return out
		}
	}
	return out
}

func collectLocalDualStackAddrs(port4, port6 int) []string {
	v4s := collectLocalIPv4s(port4)
	v6s := collectLocalGlobalIPv6s(port6)
	out := make([]string, 0, len(v4s)+len(v6s))
	out = append(out, v4s...)
	out = append(out, v6s...)
	return out
}

func isVirtualInterfaceName(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range []string{
		"clash", "mihomo", "meta", "tun", "tap", "wireguard", "zerotier",
		"easytier", "tailscale", "vethernet", "hyper-v", "vmware", "virtualbox", "wsl", "docker", "loopback",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isVirtualClashOrCGNATRange(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return true
	}
	// Fake-IP ranges commonly used by Clash/Mihomo TUN adapters (28.0.0.0/8, 198.18.0.0/15).
	if v4[0] == 28 || (v4[0] == 198 && (v4[1] == 18 || v4[1] == 19)) {
		return true
	}
	return v4.IsLoopback() || v4.IsLinkLocalUnicast()
}

// AndroidWifiHint carries active Wi-Fi interface addresses and Android NetworkHandle
// pushed from Java ConnectivityManager so Go sockets can bind past VPN TUN routes and
// discover LAN subnets even when Android SELinux blocks net.Interfaces().
type AndroidWifiHint struct {
	NetworkHandle  uint64   `json:"networkHandle,omitempty"`
	LocalIPv4s     []string `json:"localIPv4s,omitempty"`
	BroadcastIPv4s []string `json:"broadcastIPv4s,omitempty"`
	Subnets        []string `json:"subnets,omitempty"`
	LocalIPv6s     []string `json:"localIPv6s,omitempty"`
}

var (
	androidWifiHintMu sync.RWMutex
	androidWifiHint   AndroidWifiHint
)

func sanitizeHintIPv4List(raw []string, allowBroadcast bool) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		ip := net.ParseIP(strings.TrimSpace(s))
		if ip == nil {
			continue
		}
		v4 := ip.To4()
		if v4 == nil || v4.IsUnspecified() || v4.IsMulticast() || isVirtualClashOrCGNATRange(v4) {
			continue
		}
		if !allowBroadcast && v4.Equal(net.IPv4bcast) {
			continue
		}
		norm := v4.String()
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func sanitizeHintIPv6List(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		ip := net.ParseIP(strings.Trim(strings.TrimSpace(s), "[]"))
		if !isGlobalUnicastIPv6(ip) {
			continue
		}
		norm := ip.String()
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func sanitizeHintCIDRList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		ip, ipNet, err := net.ParseCIDR(strings.TrimSpace(s))
		if err != nil || ipNet == nil {
			continue
		}
		v4 := ip.To4()
		if v4 == nil || v4.IsUnspecified() || v4.IsMulticast() || isVirtualClashOrCGNATRange(v4) {
			continue
		}
		normNet := &net.IPNet{IP: v4.Mask(ipNet.Mask), Mask: ipNet.Mask}
		norm := normNet.String()
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

// SetAndroidWifiHint stores the sanitized active Wi-Fi network snapshot from Android.
func SetAndroidWifiHint(hint AndroidWifiHint) {
	cleaned := AndroidWifiHint{
		NetworkHandle:  hint.NetworkHandle,
		LocalIPv4s:     sanitizeHintIPv4List(hint.LocalIPv4s, false),
		BroadcastIPv4s: sanitizeHintIPv4List(hint.BroadcastIPv4s, true),
		Subnets:        sanitizeHintCIDRList(hint.Subnets),
		LocalIPv6s:     sanitizeHintIPv6List(hint.LocalIPv6s),
	}
	androidWifiHintMu.Lock()
	androidWifiHint = cleaned
	androidWifiHintMu.Unlock()
	invalidateLocalIPv6PrefixCache()
}

// SetAndroidWifiHintJson parses and applies an AndroidWifiHint JSON payload (clearing when blank).
func SetAndroidWifiHintJson(rawJson string) error {
	trimmed := strings.TrimSpace(rawJson)
	if trimmed == "" || trimmed == "{}" {
		SetAndroidWifiHint(AndroidWifiHint{})
		return nil
	}
	var hint AndroidWifiHint
	if err := json.Unmarshal([]byte(trimmed), &hint); err != nil {
		return err
	}
	SetAndroidWifiHint(hint)
	return nil
}

func getAndroidWifiHint() AndroidWifiHint {
	androidWifiHintMu.RLock()
	h := androidWifiHint
	androidWifiHintMu.RUnlock()
	if len(h.LocalIPv4s) > 0 {
		h.LocalIPv4s = append([]string(nil), h.LocalIPv4s...)
	}
	if len(h.BroadcastIPv4s) > 0 {
		h.BroadcastIPv4s = append([]string(nil), h.BroadcastIPv4s...)
	}
	if len(h.Subnets) > 0 {
		h.Subnets = append([]string(nil), h.Subnets...)
	}
	if len(h.LocalIPv6s) > 0 {
		h.LocalIPv6s = append([]string(nil), h.LocalIPv6s...)
	}
	return h
}

func sameIPv6Prefix64(a, b net.IP) bool {
	a16 := a.To16()
	b16 := b.To16()
	if a16 == nil || b16 == nil || a.To4() != nil || b.To4() != nil {
		return false
	}
	for i := 0; i < 8; i++ {
		if a16[i] != b16[i] {
			return false
		}
	}
	return true
}

func isIPv4InWifiHint(v4 net.IP, hint AndroidWifiHint) bool {
	if v4 == nil {
		return false
	}
	if len(hint.Subnets) > 0 {
		for _, cidr := range hint.Subnets {
			if _, ipNet, err := net.ParseCIDR(cidr); err == nil && ipNet.Contains(v4) {
				return true
			}
		}
		return false
	}
	if len(hint.LocalIPv4s) > 0 {
		for _, raw := range hint.LocalIPv4s {
			if wip := net.ParseIP(raw).To4(); wip != nil && wip[0] == v4[0] && wip[1] == v4[1] && wip[2] == v4[2] {
				return true
			}
		}
		return false
	}
	return isLocalLANOrPrivateIPv4(v4)
}

func shouldUseAndroidWifiTransport(addr *net.UDPAddr, routeKind string, lanDS *dualStackTransport, hint AndroidWifiHint) bool {
	if lanDS == nil || addr == nil || addr.IP == nil || isRelayRoute(routeKind) {
		return false
	}
	if isOverlayRoute(routeKind) || isCGNATRFC6598(addr.IP) || isTailscaleULA(addr.IP) {
		return false
	}
	if (!addr.IP.IsLoopback() || hasOverlaySnapshotTestHook()) && !addr.IP.IsLinkLocalUnicast() && GetOverlaySnapshot().IsOverlayIP(addr.IP) {
		return false
	}
	if v4 := addr.IP.To4(); v4 != nil {
		if !lanDS.hasV4() || v4.IsLoopback() || isVirtualClashOrCGNATRange(v4) {
			return false
		}
		if len(hint.Subnets) > 0 || len(hint.LocalIPv4s) > 0 {
			return isIPv4InWifiHint(v4, hint)
		}
		return isLanRoute(routeKind) || isLocalLANOrPrivateIPv4(v4)
	}
	if !lanDS.hasV6() || addr.IP.IsLoopback() {
		return false
	}
	if isLanRoute(routeKind) {
		return true
	}
	for _, rawV6 := range hint.LocalIPv6s {
		if wip := net.ParseIP(rawV6); wip != nil && sameIPv6Prefix64(addr.IP, wip) {
			return true
		}
	}
	return false
}
