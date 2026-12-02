package tunnel

import (
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	natPMPVersion        byte = 0
	natPMPOpExternalAddr byte = 0
	natPMPOpMapUDP       byte = 1
	natPMPPort                = 5351
	natPMPLeaseSeconds        = 600
	natPMPIOTimeout           = 600 * time.Millisecond
)

func setupNATPMPMapping(bindIP string, internalPort int) (*upnpMapping, error) {
	if internalPort <= 0 || internalPort > 65535 {
		return nil, fmt.Errorf("invalid NAT-PMP internal port %d", internalPort)
	}
	gwIP, inferredLocal, err := findDefaultIPv4Gateway(bindIP)
	if err != nil {
		return nil, err
	}
	internalIP := strings.TrimSpace(bindIP)
	if internalIP == "" || strings.EqualFold(internalIP, "auto") {
		internalIP = inferredLocal
	}
	return setupNATPMPMappingWithGateway(gwIP.String(), net.JoinHostPort(gwIP.String(), strconv.Itoa(natPMPPort)), internalIP, internalPort, natPMPLeaseSeconds)
}

func setupNATPMPMappingWithGateway(gatewayAddr, dialTarget, internalIP string, internalPort, leaseSeconds int) (*upnpMapping, error) {
	if internalPort <= 0 || internalPort > 65535 {
		return nil, fmt.Errorf("invalid NAT-PMP internal port %d", internalPort)
	}
	if leaseSeconds <= 0 {
		leaseSeconds = natPMPLeaseSeconds
	}
	if dialTarget == "" {
		dialTarget = net.JoinHostPort(gatewayAddr, strconv.Itoa(natPMPPort))
	}
	extIP, err := queryNATPMPExternalIP(dialTarget, internalIP)
	if err != nil {
		return nil, err
	}
	extPort, grantedLease, err := requestNATPMPMapping(dialTarget, internalIP, internalPort, internalPort, leaseSeconds)
	if err != nil {
		return nil, err
	}
	if extPort <= 0 {
		extPort = internalPort
	}
	if grantedLease <= 0 {
		grantedLease = leaseSeconds
	}
	return &upnpMapping{
		backend:       "nat-pmp",
		gatewayAddr:   dialTarget,
		externalIP:    extIP,
		externalPort:  extPort,
		internalIP:    internalIP,
		internalPort:  internalPort,
		leaseDuration: grantedLease,
	}, nil
}

func dialNATPMPConn(dialTarget, bindIP string) (*net.UDPConn, error) {
	raddr, err := net.ResolveUDPAddr("udp4", dialTarget)
	if err != nil {
		return nil, err
	}
	var laddr *net.UDPAddr
	if ip := net.ParseIP(strings.Trim(strings.TrimSpace(bindIP), "[]")).To4(); ip != nil && !ip.IsLoopback() {
		laddr = &net.UDPAddr{IP: ip, Port: 0}
	}
	return net.DialUDP("udp4", laddr, raddr)
}

func exchangeNATPMP(dialTarget, bindIP string, req []byte, expectOp byte, minRespLen int) ([]byte, error) {
	conn, err := dialNATPMPConn(dialTarget, bindIP)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	buf := make([]byte, 32)
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if _, wErr := conn.Write(req); wErr != nil {
			lastErr = wErr
			continue
		}
		_ = conn.SetReadDeadline(time.Now().Add(natPMPIOTimeout))
		n, rErr := conn.Read(buf)
		if rErr != nil {
			lastErr = rErr
			continue
		}
		if n < minRespLen {
			lastErr = fmt.Errorf("short NAT-PMP response (%d bytes)", n)
			continue
		}
		if buf[0] != natPMPVersion || buf[1] != (0x80|expectOp) {
			lastErr = fmt.Errorf("unexpected NAT-PMP header v=%d op=0x%02x", buf[0], buf[1])
			continue
		}
		rc := binary.BigEndian.Uint16(buf[2:4])
		if rc != 0 {
			return nil, fmt.Errorf("NAT-PMP error code %d", rc)
		}
		out := make([]byte, n)
		copy(out, buf[:n])
		return out, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("NAT-PMP request timeout")
	}
	return nil, lastErr
}

func queryNATPMPExternalIP(dialTarget, bindIP string) (string, error) {
	req := []byte{natPMPVersion, natPMPOpExternalAddr}
	resp, err := exchangeNATPMP(dialTarget, bindIP, req, natPMPOpExternalAddr, 12)
	if err != nil {
		return "", err
	}
	ip := net.IPv4(resp[8], resp[9], resp[10], resp[11]).To4()
	if ip == nil || ip.IsUnspecified() {
		return "", fmt.Errorf("NAT-PMP returned invalid external IP")
	}
	return ip.String(), nil
}

func requestNATPMPMapping(dialTarget, bindIP string, internalPort, externalPort, leaseSeconds int) (mappedPort int, grantedLease int, err error) {
	var req [12]byte
	req[0] = natPMPVersion
	req[1] = natPMPOpMapUDP
	binary.BigEndian.PutUint16(req[4:6], uint16(internalPort))
	if externalPort > 0 && externalPort <= 65535 {
		binary.BigEndian.PutUint16(req[6:8], uint16(externalPort))
	}
	if leaseSeconds > 0 {
		binary.BigEndian.PutUint32(req[8:12], uint32(leaseSeconds))
	}
	resp, err := exchangeNATPMP(dialTarget, bindIP, req[:], natPMPOpMapUDP, 16)
	if err != nil {
		return 0, 0, err
	}
	return int(binary.BigEndian.Uint16(resp[10:12])), int(binary.BigEndian.Uint32(resp[12:16])), nil
}
