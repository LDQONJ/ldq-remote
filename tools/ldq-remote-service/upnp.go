package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const ssdpMulticastAddr = "239.255.255.250:1900"

type upnpMapping struct {
	mu            sync.Mutex
	backend       string // "upnp" | "nat-pmp"
	gatewayAddr   string
	controlURL    string
	serviceType   string
	externalIP    string
	externalPort  int
	internalIP    string
	internalPort  int
	leaseDuration int
	httpClient    *http.Client
}

func isPublicRoutableIPv4(ip net.IP) bool {
	if ip == nil {
		return false
	}
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4.IsUnspecified() || v4.IsLoopback() || v4.IsPrivate() || v4.IsMulticast() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() {
		return false
	}
	// Exclude RFC 6598 CGNAT (100.64.0.0/10) and TEST/benchmark/Fake-IP non-public blocks.
	if (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127) || isFakeIPRange(v4) {
		return false
	}
	return true
}

func (m *upnpMapping) ExternalAddr() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	extPort := m.externalPort
	extIP := m.externalIP
	m.mu.Unlock()
	if extPort <= 0 || extPort > 65535 {
		return ""
	}
	ip := net.ParseIP(strings.TrimSpace(extIP))
	if !isPublicRoutableIPv4(ip) {
		return ""
	}
	return net.JoinHostPort(ip.To4().String(), strconv.Itoa(extPort))
}

func (m *upnpMapping) ExternalPort() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	p := m.externalPort
	m.mu.Unlock()
	return p
}

func (m *upnpMapping) Summary() (extIP string, extPort int, intIP string, intPort int) {
	if m == nil {
		return "", 0, "", 0
	}
	m.mu.Lock()
	extIP = m.externalIP
	extPort = m.externalPort
	intIP = m.internalIP
	intPort = m.internalPort
	m.mu.Unlock()
	return extIP, extPort, intIP, intPort
}

func (m *upnpMapping) Renew() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	backend := m.backend
	gatewayAddr := m.gatewayAddr
	controlURL := m.controlURL
	serviceType := m.serviceType
	internalIP := m.internalIP
	internalPort := m.internalPort
	externalPort := m.externalPort
	leaseDuration := m.leaseDuration
	httpClient := m.httpClient
	m.mu.Unlock()

	if backend == "nat-pmp" {
		if gatewayAddr == "" {
			return nil
		}
		extPort, grantedLease, err := requestNATPMPMapping(gatewayAddr, internalIP, internalPort, externalPort, leaseDuration)
		if err != nil {
			return err
		}
		if extPort > 0 || grantedLease > 0 {
			m.mu.Lock()
			if extPort > 0 {
				m.externalPort = extPort
			}
			if grantedLease > 0 {
				m.leaseDuration = grantedLease
			}
			m.mu.Unlock()
		}
		return nil
	}
	if controlURL == "" {
		return nil
	}
	return addUPnPPortMapping(httpClient, controlURL, serviceType, internalIP, internalPort, externalPort, leaseDuration)
}

func (m *upnpMapping) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	backend := m.backend
	gatewayAddr := m.gatewayAddr
	controlURL := m.controlURL
	serviceType := m.serviceType
	internalIP := m.internalIP
	internalPort := m.internalPort
	externalPort := m.externalPort
	httpClient := m.httpClient
	m.mu.Unlock()

	if backend == "nat-pmp" {
		if gatewayAddr == "" {
			return nil
		}
		_, _, err := requestNATPMPMapping(gatewayAddr, internalIP, internalPort, 0, 0)
		return err
	}
	if controlURL == "" {
		return nil
	}
	body := fmt.Sprintf(
		`<u:DeletePortMapping xmlns:u="%s"><NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>UDP</NewProtocol></u:DeletePortMapping>`,
		serviceType, externalPort,
	)
	_, err := callUPnPSoap(httpClient, controlURL, serviceType, "DeletePortMapping", body)
	return err
}

func setupUPnPMapping(bindIP string, internalPort int) (*upnpMapping, error) {
	igdMapping, igdErr := setupUPnPIGDMapping(bindIP, internalPort)
	if igdErr == nil {
		return igdMapping, nil
	}
	pmpMapping, pmpErr := setupNATPMPMapping(bindIP, internalPort)
	if pmpErr == nil {
		return pmpMapping, nil
	}
	return nil, fmt.Errorf("UPnP IGD (%v); NAT-PMP (%v)", igdErr, pmpErr)
}

func randomFallbackExternalPort() int {
	var b [2]byte
	if _, err := rand.Read(b[:]); err == nil {
		return 30000 + int(binary.BigEndian.Uint16(b[:]))%30000
	}
	return 43880
}

func setupUPnPIGDMapping(bindIP string, internalPort int) (*upnpMapping, error) {
	location, err := discoverIGDLocation(bindIP, 2500*time.Millisecond)
	if err != nil {
		return nil, err
	}

	httpClient := newUPnPHTTPClient(bindIP, 4*time.Second)
	resp, err := httpClient.Get(location)
	if err != nil {
		return nil, fmt.Errorf("fetch IGD descriptor %s: %w", location, err)
	}
	descBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read IGD descriptor: %w", readErr)
	}

	controlURL, serviceType, err := parseUPnPControlService(location, string(descBytes))
	if err != nil {
		return nil, err
	}

	internalIP := strings.TrimSpace(bindIP)
	if internalIP == "" || strings.EqualFold(internalIP, "auto") {
		internalIP, err = inferLocalIPForURL(controlURL)
		if err != nil {
			return nil, err
		}
	}

	extIP, _ := queryUPnPExternalIP(httpClient, controlURL, serviceType)

	tryExternalPorts := []int{internalPort}
	for i := 0; i < 3; i++ {
		cand := randomFallbackExternalPort()
		if cand != internalPort {
			tryExternalPorts = append(tryExternalPorts, cand)
		}
	}

	lease := 600
	chosenExtPort := 0
	var lastMapErr error
	for _, extPort := range tryExternalPorts {
		curLease := 600
		mapErr := addUPnPPortMapping(httpClient, controlURL, serviceType, internalIP, internalPort, extPort, curLease)
		if mapErr != nil && (strings.Contains(mapErr.Error(), "725") || strings.Contains(strings.ToLower(mapErr.Error()), "permanent")) {
			curLease = 0
			mapErr = addUPnPPortMapping(httpClient, controlURL, serviceType, internalIP, internalPort, extPort, 0)
		}
		if mapErr == nil {
			chosenExtPort = extPort
			lease = curLease
			lastMapErr = nil
			break
		}
		lastMapErr = mapErr
	}
	if lastMapErr != nil || chosenExtPort <= 0 {
		return nil, lastMapErr
	}

	return &upnpMapping{
		backend:       "upnp",
		controlURL:    controlURL,
		serviceType:   serviceType,
		externalIP:    extIP,
		externalPort:  chosenExtPort,
		internalIP:    internalIP,
		internalPort:  internalPort,
		leaseDuration: lease,
		httpClient:    httpClient,
	}, nil
}

func newUPnPHTTPClient(bindIP string, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout}
	if parsed := net.ParseIP(strings.TrimSpace(bindIP)).To4(); parsed != nil {
		dialer.LocalAddr = &net.TCPAddr{IP: parsed}
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
			DisableKeepAlives: true,
		},
	}
}

func discoverIGDLocation(bindIP string, timeout time.Duration) (string, error) {
	conn, _, err := listenUDPWithBind(bindIP)
	if err != nil {
		return "", fmt.Errorf("ssdp socket: %w", err)
	}
	defer conn.Close()

	mcastAddr, err := net.ResolveUDPAddr("udp4", ssdpMulticastAddr)
	if err != nil {
		return "", err
	}

	targets := []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:service:WANPPPConnection:1",
	}
	for round := 0; round < 2; round++ {
		for _, st := range targets {
			req := fmt.Sprintf(
				"M-SEARCH * HTTP/1.1\r\nHOST: %s\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: %s\r\n\r\n",
				ssdpMulticastAddr, st,
			)
			_, _ = conn.WriteToUDP([]byte(req), mcastAddr)
		}
		time.Sleep(120 * time.Millisecond)
	}

	deadline := time.Now().Add(timeout)
	buf := make([]byte, 4096)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		if loc := parseSSDPHeader(string(buf[:n]), "location"); loc != "" {
			return loc, nil
		}
	}
	return "", fmt.Errorf("未在局域网发现支持 UPnP IGD 的路由器")
}

func parseSSDPHeader(raw, headerName string) string {
	want := strings.ToLower(headerName) + ":"
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(trimmed), want) {
			return strings.TrimSpace(trimmed[len(want):])
		}
	}
	return ""
}

type upnpRootXML struct {
	Device upnpDeviceXML `xml:"device"`
}

type upnpDeviceXML struct {
	ServiceList []upnpServiceXML `xml:"serviceList>service"`
	DeviceList  []upnpDeviceXML  `xml:"deviceList>device"`
}

type upnpServiceXML struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

func parseUPnPControlService(locationURL, descXML string) (controlURL, serviceType string, err error) {
	base, err := url.Parse(locationURL)
	if err != nil {
		return "", "", fmt.Errorf("parse IGD location %q: %w", locationURL, err)
	}
	var root upnpRootXML
	if err := xml.Unmarshal([]byte(descXML), &root); err != nil {
		return "", "", fmt.Errorf("decode IGD xml: %w", err)
	}
	preferred := []string{
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:service:WANPPPConnection:1",
		"urn:schemas-upnp-org:service:WANIPConnection:2",
		"urn:schemas-upnp-org:service:WANPPPConnection:2",
	}
	var found []upnpServiceXML
	var walk func(d upnpDeviceXML)
	walk = func(d upnpDeviceXML) {
		found = append(found, d.ServiceList...)
		for _, sub := range d.DeviceList {
			walk(sub)
		}
	}
	walk(root.Device)

	for _, wantType := range preferred {
		for _, svc := range found {
			if strings.TrimSpace(svc.ServiceType) == wantType && strings.TrimSpace(svc.ControlURL) != "" {
				rel, err := url.Parse(strings.TrimSpace(svc.ControlURL))
				if err != nil {
					continue
				}
				return base.ResolveReference(rel).String(), wantType, nil
			}
		}
	}
	return "", "", fmt.Errorf("IGD XML 中未找到 WANIPConnection/WANPPPConnection 服务")
}

func inferLocalIPForURL(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host = net.JoinHostPort(host, "80")
	}
	c, err := net.DialTimeout("tcp4", host, 2*time.Second)
	if err != nil {
		return "", fmt.Errorf("infer local IP for %s: %w", host, err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.TCPAddr).IP.String(), nil
}

func queryUPnPExternalIP(client *http.Client, controlURL, serviceType string) (string, error) {
	body := fmt.Sprintf(`<u:GetExternalIPAddress xmlns:u="%s"></u:GetExternalIPAddress>`, serviceType)
	respBytes, err := callUPnPSoap(client, controlURL, serviceType, "GetExternalIPAddress", body)
	if err != nil {
		return "", err
	}
	const startTag = "<NewExternalIPAddress>"
	const endTag = "</NewExternalIPAddress>"
	s := string(respBytes)
	i := strings.Index(s, startTag)
	j := strings.Index(s, endTag)
	if i >= 0 && j > i+len(startTag) {
		return strings.TrimSpace(s[i+len(startTag) : j]), nil
	}
	return "", nil
}

func addUPnPPortMapping(client *http.Client, controlURL, serviceType, internalIP string, internalPort, externalPort int, leaseDuration int) error {
	if externalPort <= 0 || externalPort > 65535 {
		externalPort = internalPort
	}
	body := fmt.Sprintf(
		`<u:AddPortMapping xmlns:u="%s"><NewRemoteHost></NewRemoteHost><NewExternalPort>%s</NewExternalPort><NewProtocol>UDP</NewProtocol><NewInternalPort>%s</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>ldq-rdp-tunnel</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration></u:AddPortMapping>`,
		serviceType, strconv.Itoa(externalPort), strconv.Itoa(internalPort), internalIP, leaseDuration,
	)
	_, err := callUPnPSoap(client, controlURL, serviceType, "AddPortMapping", body)
	return err
}

func callUPnPSoap(client *http.Client, controlURL, serviceType, action, bodyXML string) ([]byte, error) {
	envelope := fmt.Sprintf(
		`<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>%s</s:Body></s:Envelope>`,
		bodyXML,
	)
	req, err := http.NewRequest(http.MethodPost, controlURL, bytes.NewBufferString(envelope))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPACTION", fmt.Sprintf(`"%s#%s"`, serviceType, action))

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("UPnP %s request failed: %w", action, err)
	}
	respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("UPnP %s HTTP %d: %s", action, resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return respBytes, nil
}
