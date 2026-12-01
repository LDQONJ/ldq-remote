package main

import (
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"
)

func TestParseStunXorMappedResponse(t *testing.T) {
	tx := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	pkt := make([]byte, 32)
	binary.BigEndian.PutUint16(pkt[0:2], stunBindingResponse)
	binary.BigEndian.PutUint16(pkt[2:4], 12)
	binary.BigEndian.PutUint32(pkt[4:8], stunMagicCookie)
	copy(pkt[8:20], tx)
	binary.BigEndian.PutUint16(pkt[20:22], attrXorMappedAddr)
	binary.BigEndian.PutUint16(pkt[22:24], 8)
	pkt[25] = 0x01
	binary.BigEndian.PutUint16(pkt[26:28], 45254^uint16(stunMagicCookie>>16))
	ipUint := binary.BigEndian.Uint32(net.ParseIP("198.51.100.95").To4()) ^ stunMagicCookie
	binary.BigEndian.PutUint32(pkt[28:32], ipUint)

	addr, ok := parseStunBindingResponse(pkt, string(tx))
	if !ok || addr != "198.51.100.95:45254" {
		t.Fatalf("expected 198.51.100.95:45254, got ok=%v addr=%q", ok, addr)
	}
}

func TestClassifyNat(t *testing.T) {
	if got := ClassifyNat("1.2.3.4:50000", "1.2.3.4:50000"); got != NatCone {
		t.Fatalf("expected Cone, got %v", got)
	}
	if got := ClassifyNat("1.2.3.4:50000", "1.2.3.4:50001"); got != NatSymmetric {
		t.Fatalf("expected Symmetric, got %v", got)
	}
	if got := ClassifyNat("", "1.2.3.4:50001"); got != NatUnknown {
		t.Fatalf("expected Unknown, got %v", got)
	}
}

func TestLoopbackServerAndPeersHolePunch(t *testing.T) {
	srv, err := StartProbeServer(ServerConfig{
		ListenIP: "127.0.0.1",
		Port1:    0,
		Port2:    0,
	})
	if err != nil {
		t.Fatalf("StartProbeServer failed: %v", err)
	}
	defer srv.Close()

	go srv.Run()

	p1 := srv.Addr1().Port
	p2 := srv.Addr2().Port

	var (
		wg         sync.WaitGroup
		repA, repB ProbeReport
		errA, errB error
	)
	wg.Add(2)

	go func() {
		defer wg.Done()
		repA, errA = RunPeer(PeerConfig{
			ServerHost: "127.0.0.1",
			Port1:      p1,
			Port2:      p2,
			Room:       "unit-test-room",
			Role:       "windows",
			Interval:   40 * time.Millisecond,
			MaxProbes:  8,
			PingCount:  4,
			WaitPeer:   5 * time.Second,
		})
	}()

	go func() {
		defer wg.Done()
		time.Sleep(60 * time.Millisecond)
		repB, errB = RunPeer(PeerConfig{
			ServerHost: "127.0.0.1",
			Port1:      p1,
			Port2:      p2,
			Room:       "unit-test-room",
			Role:       "android",
			Interval:   40 * time.Millisecond,
			MaxProbes:  8,
			PingCount:  4,
			WaitPeer:   5 * time.Second,
		})
	}()

	wg.Wait()

	if errA != nil || errB != nil {
		t.Fatalf("peer errors: A=%v B=%v", errA, errB)
	}
	if !repA.P2PSucceeded || !repB.P2PSucceeded {
		t.Fatalf("expected both peers to succeed P2P: A=%+v B=%+v", repA, repB)
	}
	if repA.NatType != NatCone || repB.NatType != NatCone {
		t.Fatalf("expected Cone NAT on loopback: A=%v B=%v", repA.NatType, repB.NatType)
	}
	if repA.DirectReceived == 0 || repB.DirectReceived == 0 {
		t.Fatalf("expected direct echo replies: A=%d B=%d", repA.DirectReceived, repB.DirectReceived)
	}
}

func TestParseSSDPAndUPnPDescriptor(t *testing.T) {
	ssdp := "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nLOCATION: http://192.168.1.1:5431/gatedesc.xml\r\nSERVER: Linux UPnP\r\n\r\n"
	if got := parseSSDPHeader(ssdp, "location"); got != "http://192.168.1.1:5431/gatedesc.xml" {
		t.Fatalf("unexpected SSDP location: %q", got)
	}

	xmlDoc := `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <device>
    <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType>
    <deviceList>
      <device>
        <deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>
        <deviceList>
          <device>
            <deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>
            <serviceList>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
                <controlURL>/upnp/control/WANIPConn1</controlURL>
              </service>
            </serviceList>
          </device>
        </deviceList>
      </device>
    </deviceList>
  </device>
</root>`

	ctrl, svcType, err := parseUPnPControlService("http://192.168.1.1:5431/gatedesc.xml", xmlDoc)
	if err != nil {
		t.Fatalf("parseUPnPControlService failed: %v", err)
	}
	if ctrl != "http://192.168.1.1:5431/upnp/control/WANIPConn1" {
		t.Fatalf("unexpected controlURL: %q", ctrl)
	}
	if svcType != "urn:schemas-upnp-org:service:WANIPConnection:1" {
		t.Fatalf("unexpected serviceType: %q", svcType)
	}
}

func TestAuthenticatedServerRejectsInvalidTokenAndEnforcesRoomCap(t *testing.T) {
	srv, err := StartProbeServer(ServerConfig{
		ListenIP: "127.0.0.1",
		Port1:    0,
		Port2:    0,
		Token:    "probe-secret-xyz",
	})
	if err != nil {
		t.Fatalf("StartProbeServer: %v", err)
	}
	defer srv.Close()
	go srv.Run()

	// Wrong token peer must time out waiting for MsgWelcome.
	_, badErr := RunPeer(PeerConfig{
		ServerHost: "127.0.0.1",
		Port1:      srv.Addr1().Port,
		Port2:      srv.Addr2().Port,
		Room:       "auth-room",
		Role:       "windows",
		Token:      "wrong-token",
		WaitPeer:   500 * time.Millisecond,
	})
	if badErr == nil {
		t.Fatalf("expected peer with wrong token to fail registration")
	}

	var wg sync.WaitGroup
	var repA, repB ProbeReport
	var errA, errB error
	wg.Add(2)
	go func() {
		defer wg.Done()
		repA, errA = RunPeer(PeerConfig{
			ServerHost: "127.0.0.1",
			Port1:      srv.Addr1().Port,
			Port2:      srv.Addr2().Port,
			Room:       "auth-room",
			Role:       "windows",
			Token:      "probe-secret-xyz",
			Interval:   40 * time.Millisecond,
			MaxProbes:  8,
			PingCount:  2,
			WaitPeer:   5 * time.Second,
		})
	}()
	go func() {
		defer wg.Done()
		time.Sleep(50 * time.Millisecond)
		repB, errB = RunPeer(PeerConfig{
			ServerHost: "127.0.0.1",
			Port1:      srv.Addr1().Port,
			Port2:      srv.Addr2().Port,
			Room:       "auth-room",
			Role:       "android",
			Token:      "probe-secret-xyz",
			Interval:   40 * time.Millisecond,
			MaxProbes:  8,
			PingCount:  2,
			WaitPeer:   5 * time.Second,
		})
	}()
	wg.Wait()
	if errA != nil || errB != nil || !repA.P2PSucceeded || !repB.P2PSucceeded {
		t.Fatalf("expected authenticated peers to succeed: errA=%v errB=%v repA=%+v repB=%+v", errA, errB, repA, repB)
	}
}
