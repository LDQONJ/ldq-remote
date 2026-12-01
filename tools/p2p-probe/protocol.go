package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

type MsgType string

const (
	MsgRegister  MsgType = "register"
	MsgWelcome   MsgType = "welcome"
	MsgNatCheck  MsgType = "nat_check"
	MsgNatResult MsgType = "nat_result"
	MsgPeerInfo  MsgType = "peer_info"
	MsgRelayPing MsgType = "relay_ping"
	MsgRelayPong MsgType = "relay_pong"
	MsgPunchPing MsgType = "punch_ping"
	MsgPunchPong MsgType = "punch_pong"
	MsgEchoPing  MsgType = "echo_ping"
	MsgEchoPong  MsgType = "echo_pong"
)

type NatType string

const (
	NatUnknown   NatType = "Unknown"
	NatCone      NatType = "Cone (可尝试单端口打洞)"
	NatSymmetric NatType = "Symmetric (对称NAT, 需走中继)"
)

type Packet struct {
	Type        MsgType  `json:"t"`
	Room        string   `json:"room,omitempty"`
	Role        string   `json:"role,omitempty"`
	Seq         int      `json:"seq,omitempty"`
	SentNs      int64    `json:"sent_ns,omitempty"`
	Observed    string   `json:"obs,omitempty"`
	PeerRole    string   `json:"peer_role,omitempty"`
	PeerPublic  string   `json:"peer_pub,omitempty"`
	PeerPublic2 string   `json:"peer_pub2,omitempty"`
	LocalAddrs  []string `json:"local_addrs,omitempty"`
	Timestamp   int64    `json:"ts,omitempty"`
	Nonce       string   `json:"nonce,omitempty"`
	Sig         string   `json:"sig,omitempty"`
}

const maxProbeClockSkewMs = int64(120 * 1000)

func NewProbeNonceHex() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func canonicalProbeString(p *Packet) string {
	return fmt.Sprintf("%s|%s|%s|%d|%d|%s|%s|%s|%s|%s|%d|%s",
		p.Type,
		p.Room,
		p.Role,
		p.Seq,
		p.SentNs,
		p.Observed,
		p.PeerRole,
		p.PeerPublic,
		p.PeerPublic2,
		strings.Join(p.LocalAddrs, ","),
		p.Timestamp,
		p.Nonce,
	)
}

func SignProbePacket(p *Packet, token string) {
	if token == "" {
		return
	}
	if p.Timestamp == 0 {
		p.Timestamp = time.Now().UnixMilli()
	}
	if p.Nonce == "" {
		p.Nonce = NewProbeNonceHex()
	}
	key := sha256.Sum256([]byte("ldq-probe-v1|" + token))
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(canonicalProbeString(p)))
	p.Sig = hex.EncodeToString(mac.Sum(nil))
}

func VerifyProbePacket(p *Packet, token string, nowMs int64) bool {
	if token == "" {
		return true
	}
	if len(p.Nonce) < 16 || p.Timestamp <= 0 || p.Sig == "" {
		return false
	}
	skew := nowMs - p.Timestamp
	if skew < 0 {
		skew = -skew
	}
	if skew > maxProbeClockSkewMs {
		return false
	}
	got, err := hex.DecodeString(p.Sig)
	if err != nil {
		return false
	}
	key := sha256.Sum256([]byte("ldq-probe-v1|" + token))
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(canonicalProbeString(p)))
	return hmac.Equal(mac.Sum(nil), got)
}

func encodeSignedPacket(p Packet, token string) ([]byte, error) {
	SignProbePacket(&p, token)
	return encodePacket(p)
}

func encodePacket(p Packet) ([]byte, error) {
	return json.Marshal(p)
}

func decodePacket(data []byte) (Packet, error) {
	var p Packet
	err := json.Unmarshal(data, &p)
	return p, err
}

// ClassifyNat compares external endpoints observed across two distinct server UDP ports
// from the exact same local UDP socket.
func ClassifyNat(addrPort1, addrPort2 string) NatType {
	if addrPort1 == "" || addrPort2 == "" {
		return NatUnknown
	}
	h1, p1, err1 := net.SplitHostPort(addrPort1)
	h2, p2, err2 := net.SplitHostPort(addrPort2)
	if err1 != nil || err2 != nil {
		return NatUnknown
	}
	if h1 == h2 && p1 == p2 {
		return NatCone
	}
	return NatSymmetric
}

func collectLocalIPv4s(boundPort int) []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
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
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			// Skip common VPN/TUN interface names when collecting physical LAN hints
			lower := strings.ToLower(iface.Name)
			if strings.Contains(lower, "tun") || strings.Contains(lower, "easytier") || strings.Contains(lower, "wg") || strings.Contains(lower, "clash") || strings.Contains(lower, "meta") {
				continue
			}
			out = append(out, net.JoinHostPort(v4.String(), strconv.Itoa(boundPort)))
		}
	}
	return out
}

func listenUDPWithOptionalBind(bindIP string) (*net.UDPConn, error) {
	if bindIP == "" {
		return net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	}
	parsed := net.ParseIP(bindIP).To4()
	if parsed == nil {
		return nil, net.InvalidAddrError("invalid IPv4 bind address: " + bindIP)
	}
	ifIdx := 0
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP.To4() != nil && ipNet.IP.To4().Equal(parsed) {
					ifIdx = iface.Index
					break
				}
			}
			if ifIdx > 0 {
				break
			}
		}
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: parsed, Port: 0})
	if err != nil {
		return nil, err
	}
	if err := applyBypassSocketOptions(conn, parsed, ifIdx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}
