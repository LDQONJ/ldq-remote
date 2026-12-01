package tunnel

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"sort"
	"strings"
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
	MsgError           MsgType = "error"
)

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
	RelayRttMs       int64                 `json:"rrtt,omitempty"`
	RelayDisabled    bool                  `json:"rd,omitempty"`
	ExtendDeviceName string                `json:"edn,omitempty"`
	ExtendScreenW    int                   `json:"esw,omitempty"`
	ExtendScreenH    int                   `json:"esh,omitempty"`
	ExtendSessionID  string                `json:"esid,omitempty"`
	ExtendOptions    *ExtendDisplayOptions `json:"eopt,omitempty"`
	ExtendTransport  string                `json:"etran,omitempty"`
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
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var ips []net.IP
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
	return selectLocalLANIPv4s(ips, port)
}

func collectLocalGlobalIPv6s(port int) []string {
	if port <= 0 {
		return nil
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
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
			if !isGlobalUnicastIPv6(ipNet.IP) {
				continue
			}
			addr := formatHostPort(ipNet.IP.String(), port)
			if _, exists := seen[addr]; exists {
				continue
			}
			seen[addr] = struct{}{}
			out = append(out, addr)
			if len(out) >= 2 {
				return out
			}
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
