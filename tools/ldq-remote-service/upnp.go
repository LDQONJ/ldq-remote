package tunnel

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const ssdpMulticastAddr = "239.255.255.250:1900"

type upnpMapping struct {
	controlURL    string
	serviceType   string
	externalIP    string
	externalPort  int
	internalIP    string
	internalPort  int
	leaseDuration int
	httpClient    *http.Client
}

func (m *upnpMapping) Renew() error {
	if m == nil || m.controlURL == "" {
		return nil
	}
	return addUPnPPortMapping(m.httpClient, m.controlURL, m.serviceType, m.internalIP, m.internalPort, m.leaseDuration)
}

func (m *upnpMapping) Close() error {
	if m == nil || m.controlURL == "" {
		return nil
	}
	body := fmt.Sprintf(
		`<u:DeletePortMapping xmlns:u="%s"><NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>UDP</NewProtocol></u:DeletePortMapping>`,
		m.serviceType, m.externalPort,
	)
	_, err := callUPnPSoap(m.httpClient, m.controlURL, m.serviceType, "DeletePortMapping", body)
	return err
}

func setupUPnPMapping(bindIP string, internalPort int) (*upnpMapping, error) {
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
	if internalIP == "" {
		internalIP, err = inferLocalIPForURL(controlURL)
		if err != nil {
			return nil, err
		}
	}

	extIP, _ := queryUPnPExternalIP(httpClient, controlURL, serviceType)

	lease := 600
	if err := addUPnPPortMapping(httpClient, controlURL, serviceType, internalIP, internalPort, lease); err != nil {
		if strings.Contains(err.Error(), "725") || strings.Contains(strings.ToLower(err.Error()), "permanent") {
			lease = 0
			err = addUPnPPortMapping(httpClient, controlURL, serviceType, internalIP, internalPort, 0)
		}
		if err != nil {
			return nil, err
		}
	}

	return &upnpMapping{
		controlURL:    controlURL,
		serviceType:   serviceType,
		externalIP:    extIP,
		externalPort:  internalPort,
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

func addUPnPPortMapping(client *http.Client, controlURL, serviceType, internalIP string, port int, leaseDuration int) error {
	body := fmt.Sprintf(
		`<u:AddPortMapping xmlns:u="%s"><NewRemoteHost></NewRemoteHost><NewExternalPort>%s</NewExternalPort><NewProtocol>UDP</NewProtocol><NewInternalPort>%s</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>ldq-rdp-tunnel</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration></u:AddPortMapping>`,
		serviceType, strconv.Itoa(port), strconv.Itoa(port), internalIP, leaseDuration,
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
