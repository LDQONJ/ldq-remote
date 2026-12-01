package main

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

const (
	stunBindingRequest  = 0x0001
	stunBindingResponse = 0x0101
	stunMagicCookie     = 0x2112A442
	attrMappedAddress   = 0x0001
	attrXorMappedAddr   = 0x0020
)

// QueryStunEndpoint sends a single 20-byte RFC 5389 STUN Binding Request from the given
// already-bound UDP socket so NAT mapping behavior can be compared across distinct server IPs.
func QueryStunEndpoint(conn *net.UDPConn, stunHostPort string, timeout time.Duration) (string, error) {
	remote, err := net.ResolveUDPAddr("udp4", stunHostPort)
	if err != nil {
		return "", fmt.Errorf("resolve stun %q: %w", stunHostPort, err)
	}

	req := make([]byte, 20)
	binary.BigEndian.PutUint16(req[0:2], stunBindingRequest)
	binary.BigEndian.PutUint16(req[2:4], 0)
	binary.BigEndian.PutUint32(req[4:8], stunMagicCookie)
	if _, err := rand.Read(req[8:20]); err != nil {
		return "", err
	}

	txID := string(req[8:20])
	deadline := time.Now().Add(timeout)

	// Retry up to 2 times in case of single UDP loss
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := conn.WriteToUDP(req, remote); err != nil {
			return "", err
		}
		buf := make([]byte, 1024)
		for time.Now().Before(deadline) {
			_ = conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					break
				}
				return "", err
			}
			addr, ok := parseStunBindingResponse(buf[:n], txID)
			if ok {
				return addr, nil
			}
		}
	}
	return "", fmt.Errorf("stun %s timeout", stunHostPort)
}

func parseStunBindingResponse(pkt []byte, expectedTxID string) (string, bool) {
	if len(pkt) < 20 {
		return "", false
	}
	if binary.BigEndian.Uint16(pkt[0:2]) != stunBindingResponse {
		return "", false
	}
	if binary.BigEndian.Uint32(pkt[4:8]) != stunMagicCookie {
		return "", false
	}
	if string(pkt[8:20]) != expectedTxID {
		return "", false
	}
	msgLen := int(binary.BigEndian.Uint16(pkt[2:4]))
	if 20+msgLen > len(pkt) {
		msgLen = len(pkt) - 20
	}

	var mappedFallback string
	offset := 20
	end := 20 + msgLen
	for offset+4 <= end {
		attrType := binary.BigEndian.Uint16(pkt[offset : offset+2])
		attrLen := int(binary.BigEndian.Uint16(pkt[offset+2 : offset+4]))
		offset += 4
		if offset+attrLen > end {
			break
		}
		val := pkt[offset : offset+attrLen]
		switch attrType {
		case attrXorMappedAddr:
			if addr, ok := parseXorMappedIPv4(val); ok {
				return addr, true
			}
		case attrMappedAddress:
			if addr, ok := parseMappedIPv4(val); ok {
				mappedFallback = addr
			}
		}
		// Attributes are padded to 4-byte boundaries.
		padded := (attrLen + 3) &^ 3
		offset += padded
	}
	if mappedFallback != "" {
		return mappedFallback, true
	}
	return "", false
}

func parseXorMappedIPv4(val []byte) (string, bool) {
	if len(val) < 8 || val[1] != 0x01 {
		return "", false
	}
	port := binary.BigEndian.Uint16(val[2:4]) ^ uint16(stunMagicCookie>>16)
	ip := make(net.IP, 4)
	xorIP := binary.BigEndian.Uint32(val[4:8]) ^ stunMagicCookie
	binary.BigEndian.PutUint32(ip, xorIP)
	return net.JoinHostPort(ip.String(), fmt.Sprintf("%d", port)), true
}

func parseMappedIPv4(val []byte) (string, bool) {
	if len(val) < 8 || val[1] != 0x01 {
		return "", false
	}
	port := binary.BigEndian.Uint16(val[2:4])
	ip := net.IPv4(val[4], val[5], val[6], val[7])
	return net.JoinHostPort(ip.String(), fmt.Sprintf("%d", port)), true
}

func runMultiIPNatProbe(serverHost string, port1, port2 int, bindIP string, stunServers []string) error {
	conn, err := listenUDPWithOptionalBind(bindIP)
	if err != nil {
		return err
	}
	defer conn.Close()

	localPort := conn.LocalAddr().(*net.UDPAddr).Port
	fmt.Printf("本端绑定单 Socket: UDP :%d\n", localPort)

	if serverHost != "" {
		o1, err1 := queryProbeServer(conn, fmt.Sprintf("%s:%d", serverHost, port1), MsgRegister)
		o2, err2 := queryProbeServer(conn, fmt.Sprintf("%s:%d", serverHost, port2), MsgNatCheck)
		if err1 == nil {
			fmt.Printf("  -> %-24s 返回公网地址: %s\n", fmt.Sprintf("%s:%d", serverHost, port1), o1)
		} else {
			fmt.Printf("  -> %-24s 失败: %v\n", fmt.Sprintf("%s:%d", serverHost, port1), err1)
		}
		if err2 == nil {
			fmt.Printf("  -> %-24s 返回公网地址: %s\n", fmt.Sprintf("%s:%d", serverHost, port2), o2)
		} else {
			fmt.Printf("  -> %-24s 失败: %v\n", fmt.Sprintf("%s:%d", serverHost, port2), err2)
		}
	}

	for _, s := range stunServers {
		ep, err := QueryStunEndpoint(conn, s, 2*time.Second)
		if err != nil {
			fmt.Printf("  -> STUN %-19s 失败: %v\n", s, err)
		} else {
			fmt.Printf("  -> STUN %-19s 返回公网地址: %s\n", s, ep)
		}
	}
	return nil
}

func queryProbeServer(conn *net.UDPConn, hostPort string, typ MsgType) (string, error) {
	remote, err := net.ResolveUDPAddr("udp4", hostPort)
	if err != nil {
		return "", err
	}
	msgType := MsgNatCheck
	roomName := "_nat_"
	if typ == MsgRegister {
		msgType = MsgRegister
		roomName = "_nat_probe_"
	}
	pkt, _ := encodePacket(Packet{Type: msgType, Room: roomName, Role: "probe"})
	if _, err := conn.WriteToUDP(pkt, remote); err != nil {
		return "", err
	}
	buf := make([]byte, 2048)
	_ = conn.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	n, _, err := conn.ReadFromUDP(buf)
	if err != nil {
		return "", err
	}
	resp, err := decodePacket(buf[:n])
	if err != nil || resp.Observed == "" {
		return "", errors.New("unexpected response")
	}
	return resp.Observed, nil
}
