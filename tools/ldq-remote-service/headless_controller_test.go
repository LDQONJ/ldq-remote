package tunnel

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHeadlessPeersUpsertResolveAndRedact(t *testing.T) {
	dir := t.TempDir()
	fp1 := strings.Repeat("1", 64)
	fp2 := strings.Repeat("2", 64)

	p1, err := UpsertHeadlessPeerFromPairResult(dir, &PairHostResult{
		HostName:        "HUAWEI",
		HostFingerprint: fp1,
		HostOS:          "windows",
		ServerAddrs:     []string{"203.0.113.10:34880"},
		RelayServers: []RelayServerEntry{
			{Name: "CustomRelay", Addr: "203.0.113.10:34880", Token: "secret-relay-tok"},
		},
		Room:        "huawei-room",
		Token:       "secret-room-tok",
		ServerToken: "secret-relay-tok",
	})
	if err != nil {
		t.Fatalf("UpsertHeadlessPeerFromPairResult: %v", err)
	}
	if p1.Name != "HUAWEI" || p1.TransportMode != "P2P_FIRST" || !p1.AutoSwitchRelay {
		t.Fatalf("unexpected initial peer: %+v", p1)
	}

	// Add a custom name & port-forward rule, then re-pair the same fingerprint and verify preservation.
	_, err = MutateHeadlessPeers(dir, func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
		peers[0].Name = "My-Win-PC"
		peers[0].PortForwards = []PortForwardRule{{
			ID:         "pf-keep",
			Direction:  PortForwardForward,
			Enabled:    true,
			LocalPort:  18080,
			RemoteHost: "127.0.0.1",
			RemotePort: 80,
		}}
		peers[0].PortForwardAutoStart = true
		return peers, true, nil
	})
	if err != nil {
		t.Fatalf("MutateHeadlessPeers: %v", err)
	}

	rePaired, err := UpsertHeadlessPeerFromDescriptor(dir, &PeerHostDescriptor{
		HostName:        "HUAWEI-NEW",
		HostFingerprint: fp1,
		HostOS:          "windows",
		ServerAddr:      "203.0.113.11:34880",
		Room:            "huawei-room",
		Token:           "rotated-room-tok",
		ServerToken:     "rotated-srv-tok",
	}, strings.Repeat("c", 64))
	if err != nil {
		t.Fatalf("UpsertHeadlessPeerFromDescriptor: %v", err)
	}
	if rePaired.Name != "My-Win-PC" || len(rePaired.PortForwards) != 1 || !rePaired.PortForwardAutoStart {
		t.Fatalf("expected custom name & forwards preserved on re-pair, got %+v", rePaired)
	}
	if rePaired.TunnelToken != "rotated-room-tok" {
		t.Fatalf("expected rotated room token applied, got %q", rePaired.TunnelToken)
	}

	// Add second headless peer.
	_, err = UpsertHeadlessPeerFromDescriptor(dir, &PeerHostDescriptor{
		HostName:        "sg-server",
		HostFingerprint: fp2,
		HostOS:          "linux",
		Headless:        true,
		ServerAddr:      "203.0.113.10:34880",
		Room:            "sg-room",
		Token:           "sg-tok",
	}, "")
	if err != nil {
		t.Fatalf("upsert second peer: %v", err)
	}

	peers, err := LoadHeadlessPeers(dir)
	if err != nil || len(peers) != 2 {
		t.Fatalf("LoadHeadlessPeers: len=%d err=%v", len(peers), err)
	}
	if got, idx, err := ResolveHeadlessPeer(peers, "2"); err != nil || idx != 1 || got.Name != "sg-server" {
		t.Fatalf("resolve by index failed: got=%+v idx=%d err=%v", got, idx, err)
	}
	if got, _, err := ResolveHeadlessPeer(peers, "my-win"); err != nil || got.ID != p1.ID {
		t.Fatalf("resolve by name prefix failed: got=%+v err=%v", got, err)
	}
	if got, _, err := ResolveHeadlessPeer(peers, fp2[:8]); err != nil || got.Name != "sg-server" {
		t.Fatalf("resolve by fp prefix failed: got=%+v err=%v", got, err)
	}

	sum := RedactHeadlessPeerSummary(peers[0])
	if len(sum.RelayServers) == 0 || sum.RelayServers[0].Token != "" || !sum.RelayServers[0].TokenConfigured {
		t.Fatalf("expected relay token redacted with TokenConfigured=true, got %+v", sum.RelayServers)
	}
}

func TestParsePortForwardSpec(t *testing.T) {
	r1, err := ParsePortForwardSpec(PortForwardForward, "8080:80")
	if err != nil || r1.Direction != PortForwardForward || r1.LocalPort != 8080 || r1.RemoteHost != "127.0.0.1" || r1.RemotePort != 80 {
		t.Fatalf("unexpected r1: %+v err=%v", r1, err)
	}

	r2, err := ParsePortForwardSpec(PortForwardForward, "5432:10.0.0.5:5432")
	if err != nil || r2.LocalPort != 5432 || r2.RemoteHost != "10.0.0.5" || r2.RemotePort != 5432 {
		t.Fatalf("unexpected r2: %+v err=%v", r2, err)
	}

	r3, err := ParsePortForwardSpec(PortForwardForward, "8443:[::1]:443")
	if err != nil || r3.LocalPort != 8443 || r3.RemoteHost != "::1" || r3.RemotePort != 443 {
		t.Fatalf("unexpected r3: %+v err=%v", r3, err)
	}

	r4, err := ParsePortForwardSpec(PortForwardReverse, "9000:3000")
	if err != nil || r4.Direction != PortForwardReverse || r4.RemotePort != 9000 || r4.LocalHost != "127.0.0.1" || r4.LocalPort != 3000 {
		t.Fatalf("unexpected r4: %+v err=%v", r4, err)
	}

	r5, err := ParsePortForwardSpec(PortForwardReverse, "9001:127.0.0.2:3001")
	if err != nil || r5.RemotePort != 9001 || r5.LocalHost != "127.0.0.2" || r5.LocalPort != 3001 {
		t.Fatalf("unexpected r5: %+v err=%v", r5, err)
	}

	if _, err := ParsePortForwardSpec(PortForwardReverse, "3389:3389"); err == nil {
		t.Fatalf("expected reserved reverse port 3389 to be rejected")
	}
	if _, err := ParsePortForwardSpec(PortForwardForward, "99999:80"); err == nil {
		t.Fatalf("expected invalid port 99999 to be rejected")
	}
}

func TestHeadlessInboundBidirectionalPairingSavesPeerAndForwardsTCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Start a local signaling/relay server.
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "ctrl-e2e-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	// Remote host (target being controlled by our headless Linux controller).
	remoteDir := t.TempDir()
	remoteHost, err := StartHost(HostConfig{
		ServerAddr:              srv.Addr().String(),
		Room:                    "remote-target-room",
		HostName:                "Remote-Target",
		Token:                   "remote-target-tok",
		ServerToken:             "ctrl-e2e-srv-tok",
		Headless:                true,
		DisableOverlayDiscovery: true,
		BindIP:                  "127.0.0.1",
		STUNProbeAddrs:          []string{},
		LanPairPort:             -1,
		UseUPnP:                 false,
		StateDir:                remoteDir,
		StrictMTLS:              true,
	})
	if err != nil {
		t.Fatalf("StartHost(remote): %v", err)
	}
	defer remoteHost.Close()
	go func() { _ = remoteHost.Run(ctx) }()

	// Local headless Linux node acting as controller (and also hosting with OnPairedPeerHost).
	localDir := t.TempDir()
	localCliFP, err := EnsureHeadlessClientIdentity(localDir)
	if err != nil {
		t.Fatalf("EnsureHeadlessClientIdentity: %v", err)
	}

	var savedPeerMu sync.Mutex
	var savedPeer *HeadlessPeerProfile
	localHost, err := StartHost(HostConfig{
		ServerAddr:              srv.Addr().String(),
		Room:                    "local-headless-room",
		HostName:                "Local-Headless",
		Token:                   "local-headless-tok",
		ServerToken:             "ctrl-e2e-srv-tok",
		Headless:                true,
		DisableOverlayDiscovery: true,
		BindIP:                  "127.0.0.1",
		STUNProbeAddrs:          []string{},
		LanPairPort:             -1,
		UseUPnP:                 false,
		StateDir:                localDir,
		StrictMTLS:              true,
		HostClientFingerprint:   localCliFP,
		OnPairedPeerHost: func(peerClientFP string, peerHost *PeerHostDescriptor, _ bool) {
			if p, uErr := UpsertHeadlessPeerFromDescriptor(localDir, peerHost, peerClientFP); uErr == nil {
				savedPeerMu.Lock()
				savedPeer = &p
				savedPeerMu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("StartHost(local): %v", err)
	}
	defer localHost.Close()
	go func() { _ = localHost.Run(ctx) }()

	// Wait briefly for relay registration.
	time.Sleep(350 * time.Millisecond)

	// Step 1: Test inbound bidirectional pairing triggers OnPairedPeerHost & persists headless_peers.json.
	localPin, err := localHost.StartPairing()
	if err != nil {
		t.Fatalf("localHost.StartPairing: %v", err)
	}
	if _, err := PairHost(ctx, PairHostRequest{
		ServerAddr:              srv.Addr().String(),
		ServerToken:             "ctrl-e2e-srv-tok",
		PinCode:                 localPin.PinCode,
		IdentityDir:             remoteDir,
		DeviceName:              "Remote-Target",
		DeviceType:              "pc",
		AllowPeerControlMe:      true,
		InitiatorHost:           remoteHost.BuildLocalPeerHostDescriptor(),
		BindIP:                  "127.0.0.1",
		DisableOverlayDiscovery: true,
		Timeout:                 8 * time.Second,
	}); err != nil {
		t.Fatalf("PairHost(inbound): %v", err)
	}

	// Pin local controller cert on remoteHost (as the remote initiator would after consuming HostClientFingerprint).
	remoteStore := NewTrustedClientStore(AuthorizedClientsFilePath(remoteDir), nil)
	remoteStore.PinOrUpdatePeer(localCliFP, "Local-Headless", "pc", localHost.Fingerprint(), true)
	remoteStore.SetIdleTerminalAllowed(localCliFP, true)
	remoteHost.SyncTrustedClients()

	savedPeerMu.Lock()
	gotSaved := savedPeer
	savedPeerMu.Unlock()
	if gotSaved == nil || gotSaved.Name != "Remote-Target" || !gotSaved.HostHeadless {
		t.Fatalf("expected OnPairedPeerHost to persist Remote-Target, got %+v", gotSaved)
	}

	// Step 2: Start a dummy TCP echo server simulating a service on the remote host.
	echoLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen(echo): %v", err)
	}
	defer echoLn.Close()
	echoPort := echoLn.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Allocate a free local port on controller side for forwarding.
	probeLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen(probe): %v", err)
	}
	localFwdPort := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	// Step 3: Start HeadlessForwardManager, add forward rule with StartNow=true, verify TCP round-trip.
	mgr := NewHeadlessForwardManager(localDir, func() *HostService { return localHost }, func() ServiceConfig {
		return ServiceConfig{
			StateDir:                localDir,
			BindIP:                  "127.0.0.1",
			DisableOverlayDiscovery: true,
		}
	})
	defer mgr.Close()

	rule, err := ParsePortForwardSpec(PortForwardForward, fmt.Sprintf("%d:127.0.0.1:%d", localFwdPort, echoPort))
	if err != nil {
		t.Fatalf("ParsePortForwardSpec: %v", err)
	}
	if _, err := mgr.HandleForwardOp(HeadlessForwardOpRequest{
		Op:           "add",
		PeerSelector: "Remote-Target",
		Rule:         &rule,
		StartNow:     true,
	}); err != nil {
		t.Fatalf("HandleForwardOp(add): %v", err)
	}

	// Wait until runner reports connected + active.
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		for _, st := range mgr.Statuses() {
			if st.PeerName == "Remote-Target" && st.Connected {
				for _, rs := range st.Statuses {
					if rs.Active {
						ready = true
						break
					}
				}
			}
		}
		if ready {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("headless forward runner did not become active in time: %+v", mgr.Statuses())
	}

	verifyEcho := func() {
		conn, dErr := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", localFwdPort), 3*time.Second)
		if dErr != nil {
			t.Fatalf("dial forwarded port: %v", dErr)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		msg := "hello-headless-forward"
		if _, wErr := conn.Write([]byte(msg)); wErr != nil {
			t.Fatalf("write forwarded port: %v", wErr)
		}
		buf := make([]byte, len(msg))
		if _, rErr := io.ReadFull(conn, buf); rErr != nil {
			t.Fatalf("read forwarded port: %v", rErr)
		}
		if string(buf) != msg {
			t.Fatalf("echo mismatch: got %q want %q", string(buf), msg)
		}
	}
	verifyEcho()

	// Step 4: Simulate daemon restart -> StartAutoForwardPeers must auto-restore the mapping!
	mgr.Close()

	mgr2 := NewHeadlessForwardManager(localDir, func() *HostService { return localHost }, func() ServiceConfig {
		return ServiceConfig{
			StateDir:                localDir,
			BindIP:                  "127.0.0.1",
			DisableOverlayDiscovery: true,
		}
	})
	defer mgr2.Close()
	mgr2.StartAutoForwardPeers()

	deadline2 := time.Now().Add(10 * time.Second)
	ready2 := false
	for time.Now().Before(deadline2) {
		for _, st := range mgr2.Statuses() {
			if st.PeerName == "Remote-Target" && st.Connected {
				for _, rs := range st.Statuses {
					if rs.Active {
						ready2 = true
						break
					}
				}
			}
		}
		if ready2 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !ready2 {
		t.Fatalf("StartAutoForwardPeers did not restore forward runner: %+v", mgr2.Statuses())
	}
	verifyEcho()
}
