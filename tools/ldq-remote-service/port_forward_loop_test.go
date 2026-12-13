package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testPinMutualPeers(hostA *HostService, clientAStateDir string, hostB *HostService, clientBStateDir string) error {
	cliAID, err := LoadOrCreateIdentity(filepath.Join(clientAStateDir, "client_identity.json"), "Peer-A")
	if err != nil {
		return err
	}
	cliBID, err := LoadOrCreateIdentity(filepath.Join(clientBStateDir, "client_identity.json"), "Peer-B")
	if err != nil {
		return err
	}
	if hostB != nil {
		hostB.trusted.PinOrUpdatePeer(cliAID.Fingerprint, "Peer-A", "pc", hostA.Fingerprint(), true)
	}
	if hostA != nil {
		hostA.trusted.PinOrUpdatePeer(cliBID.Fingerprint, "Peer-B", "pc", hostB.Fingerprint(), true)
	}
	return nil
}

func waitPortForwardRuleCondition(t *testing.T, timeout time.Duration, fn func() (PortForwardRuleStatus, bool)) PortForwardRuleStatus {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last PortForwardRuleStatus
	for time.Now().Before(deadline) {
		st, ok := fn()
		last = st
		if ok {
			return st
		}
		time.Sleep(35 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for rule condition; last=%+v", last)
	return last
}

func TestPortForwardLoopStartupDetectionAndRecovery(t *testing.T) {
	var tokBytes [12]byte
	_, _ = rand.Read(tokBytes[:])
	srvToken := hex.EncodeToString(tokBytes[:])
	tokA := srvToken + "-a"
	tokB := srvToken + "-b"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: srvToken})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()
	relayAddr := srv.Addr().String()

	echoPort, stopEcho := startTCPEchoServer(t, "ok:")
	defer stopEcho()

	dirHostA := filepath.Join(t.TempDir(), "hostA")
	dirCliA := filepath.Join(t.TempDir(), "cliA")
	dirHostB := filepath.Join(t.TempDir(), "hostB")
	dirCliB := filepath.Join(t.TempDir(), "cliB")

	hostA, err := StartHost(HostConfig{
		ServerAddr:          relayAddr,
		Room:                "loop-room-a-" + srvToken[:6],
		Token:               tokA,
		ServerToken:         srvToken,
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            dirHostA,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost A: %v", err)
	}
	defer hostA.Close()
	go func() { _ = hostA.Run(ctx) }()

	hostB, err := StartHost(HostConfig{
		ServerAddr:          relayAddr,
		Room:                "loop-room-b-" + srvToken[:6],
		Token:               tokB,
		ServerToken:         srvToken,
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            dirHostB,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost B: %v", err)
	}
	defer hostB.Close()
	go func() { _ = hostB.Run(ctx) }()

	if err := testPinMutualPeers(hostA, dirCliA, hostB, dirCliB); err != nil {
		t.Fatalf("testPinMutualPeers: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	portA := reserveFreeTCPPort(t)
	portB := reserveFreeTCPPort(t)

	// Device A -> Device B (portA -> B:portB) starts first cleanly.
	hubA := NewPortForwardHub([]PortForwardRule{{
		ID:         "rule-a",
		Direction:  PortForwardForward,
		Enabled:    true,
		LocalPort:  portA,
		RemotePort: portB,
		RemoteHost: "127.0.0.1",
	}})
	hubA.SetLocalLoopCoordinator(hostA.LoopCoordinator())
	defer hubA.Close()

	sessA, err := StartClient(ctx, ClientConfig{
		ServerAddr:      relayAddr,
		Room:            "loop-room-b-" + srvToken[:6],
		Token:           tokB,
		ServerToken:     srvToken,
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     dirCliA,
		PeerFingerprint: hostB.Fingerprint(),
		ForwardHub:      hubA,
	})
	if err != nil {
		t.Fatalf("StartClient A->B: %v", err)
	}
	defer sessA.Close()

	waitPortForwardRuleCondition(t, 5*time.Second, func() (PortForwardRuleStatus, bool) {
		for _, s := range hubA.Statuses() {
			if s.RuleID == "rule-a" {
				return s, s.Active && s.Error == ""
			}
		}
		return PortForwardRuleStatus{}, false
	})

	// Now Device B -> Device A (portB -> A:portA) starts and forms a symmetric loop!
	// Even before any TCP traffic hits portB, B's startup probe must detect the loop,
	// auto-close its listener on portB, and report the error.
	hubB := NewPortForwardHub([]PortForwardRule{{
		ID:         "rule-b",
		Direction:  PortForwardForward,
		Enabled:    true,
		LocalPort:  portB,
		RemotePort: portA,
		RemoteHost: "127.0.0.1",
	}})
	hubB.SetLocalLoopCoordinator(hostB.LoopCoordinator())
	defer hubB.Close()

	sessB, err := StartClient(ctx, ClientConfig{
		ServerAddr:      relayAddr,
		Room:            "loop-room-a-" + srvToken[:6],
		Token:           tokA,
		ServerToken:     srvToken,
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     dirCliB,
		PeerFingerprint: hostA.Fingerprint(),
		ForwardHub:      hubB,
	})
	if err != nil {
		t.Fatalf("StartClient B->A: %v", err)
	}
	defer sessB.Close()

	stB := waitPortForwardRuleCondition(t, 5*time.Second, func() (PortForwardRuleStatus, bool) {
		for _, s := range hubB.Statuses() {
			if s.RuleID == "rule-b" {
				return s, !s.Active && strings.Contains(s.Error, LoopDetectedErrPrefix)
			}
		}
		return PortForwardRuleStatus{}, false
	})
	if stB.Active {
		t.Fatalf("expected looping rule-b to be inactive, got %+v", stB)
	}

	// Verify portB listener is actually closed.
	if c, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", portB), 250*time.Millisecond); dErr == nil {
		_ = c.Close()
		t.Fatalf("expected portB listener %d to be closed after loop detection", portB)
	}

	// Verify Device A's rule-a remained healthy (unblocked) and fixing rule-b recovers both cleanly.
	if err := hubB.SetRules([]PortForwardRule{{
		ID:         "rule-b",
		Direction:  PortForwardForward,
		Enabled:    true,
		LocalPort:  portB,
		RemotePort: echoPort,
		RemoteHost: "127.0.0.1",
	}}); err != nil {
		t.Fatalf("hubB.SetRules fixed: %v", err)
	}

	waitPortForwardRuleCondition(t, 5*time.Second, func() (PortForwardRuleStatus, bool) {
		for _, s := range hubB.Statuses() {
			if s.RuleID == "rule-b" {
				return s, s.Active && s.Error == ""
			}
		}
		return PortForwardRuleStatus{}, false
	})
	assertTCPEchoRoundTrip(t, portA, "via-a-b-echo", "ok:")
}

func TestPortForwardLoopMultiHopRuntimeBreakAndDesktopPipeBridge(t *testing.T) {
	var tokBytes [12]byte
	_, _ = rand.Read(tokBytes[:])
	srvToken := hex.EncodeToString(tokBytes[:])
	tokB := srvToken + "-b"
	tokC := srvToken + "-c"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: srvToken})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()
	relayAddr := srv.Addr().String()

	echoPort, stopEcho := startTCPEchoServer(t, "hop:")
	defer stopEcho()

	dirHostB := filepath.Join(t.TempDir(), "hostB")
	dirCliA := filepath.Join(t.TempDir(), "cliA")
	dirHostC := filepath.Join(t.TempDir(), "hostC")
	dirCliB := filepath.Join(t.TempDir(), "cliB")

	hostB, err := StartHost(HostConfig{
		ServerAddr:          relayAddr,
		Room:                "mh-room-b-" + srvToken[:6],
		Token:               tokB,
		ServerToken:         srvToken,
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            dirHostB,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost B: %v", err)
	}
	defer hostB.Close()
	go func() { _ = hostB.Run(ctx) }()

	hostC, err := StartHost(HostConfig{
		ServerAddr:          relayAddr,
		Room:                "mh-room-c-" + srvToken[:6],
		Token:               tokC,
		ServerToken:         srvToken,
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            dirHostC,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost C: %v", err)
	}
	defer hostC.Close()
	go func() { _ = hostC.Run(ctx) }()

	cliAID, err := LoadOrCreateIdentity(filepath.Join(dirCliA, "client_identity.json"), "Peer-A")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity A: %v", err)
	}
	cliBID, err := LoadOrCreateIdentity(filepath.Join(dirCliB, "client_identity.json"), "Peer-B")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity B: %v", err)
	}
	hostB.trusted.PinOrUpdatePeer(cliAID.Fingerprint, "Peer-A", "pc", "", true)
	hostC.trusted.PinOrUpdatePeer(cliBID.Fingerprint, "Peer-B", "pc", hostB.Fingerprint(), true)

	// Start a redacted status pipe on hostB to exercise Desktop's two-process IPC bridge!
	pipeNameB := fmt.Sprintf(`\\.\pipe\ldq-pf-loop-test-%s`, srvToken[:8])
	stopPipeB, pipeErr := StartStatusPipeServer(ctx, pipeNameB, NewRedactedStatusPipeHandler(hostB))
	if pipeErr != nil {
		// On non-Windows in unix tests, a valid short socket path may be required; fallback to hostB direct if pipe listen unavailable.
		pipeNameB = filepath.Join(t.TempDir(), "b-status.sock")
		stopPipeB, pipeErr = StartStatusPipeServer(ctx, pipeNameB, NewRedactedStatusPipeHandler(hostB))
		if pipeErr != nil {
			t.Fatalf("StartStatusPipeServer B: %v", pipeErr)
		}
	}
	defer stopPipeB()

	time.Sleep(150 * time.Millisecond)

	portA := reserveFreeTCPPort(t)
	portB := reserveFreeTCPPort(t)

	// 1) Valid 2-hop relay: A(portA) -> B(portB) -> C(echoPort) MUST work without false loop detection.
	hubB := NewPortForwardHub([]PortForwardRule{{
		ID:         "b-to-c",
		Direction:  PortForwardForward,
		Enabled:    true,
		LocalPort:  portB,
		RemotePort: echoPort,
		RemoteHost: "127.0.0.1",
	}})
	hubB.SetLocalPipeNames(pipeNameB)
	defer hubB.Close()

	sessBC, err := StartClient(ctx, ClientConfig{
		ServerAddr:      relayAddr,
		Room:            "mh-room-c-" + srvToken[:6],
		Token:           tokC,
		ServerToken:     srvToken,
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     dirCliB,
		PeerFingerprint: hostC.Fingerprint(),
		ForwardHub:      hubB,
	})
	if err != nil {
		t.Fatalf("StartClient B->C: %v", err)
	}
	defer sessBC.Close()

	hubA := NewPortForwardHub([]PortForwardRule{{
		ID:         "a-to-b",
		Direction:  PortForwardForward,
		Enabled:    true,
		LocalPort:  portA,
		RemotePort: portB,
		RemoteHost: "127.0.0.1",
	}})
	defer hubA.Close()

	sessAB, err := StartClient(ctx, ClientConfig{
		ServerAddr:      relayAddr,
		Room:            "mh-room-b-" + srvToken[:6],
		Token:           tokB,
		ServerToken:     srvToken,
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     dirCliA,
		PeerFingerprint: hostB.Fingerprint(),
		ForwardHub:      hubA,
	})
	if err != nil {
		t.Fatalf("StartClient A->B: %v", err)
	}
	defer sessAB.Close()

	waitPortForwardRuleCondition(t, 5*time.Second, func() (PortForwardRuleStatus, bool) {
		for _, s := range hubA.Statuses() {
			if s.RuleID == "a-to-b" && s.Active {
				return s, true
			}
		}
		return PortForwardRuleStatus{}, false
	})
	waitPortForwardRuleCondition(t, 5*time.Second, func() (PortForwardRuleStatus, bool) {
		for _, s := range hubB.Statuses() {
			if s.RuleID == "b-to-c" && s.Active {
				return s, true
			}
		}
		return PortForwardRuleStatus{}, false
	})

	assertTCPEchoRoundTrip(t, portA, "multi-hop-ok", "hop:")

	// 2) Now test runtime hop tracing across the pipe bridge when a looping forward dial hits hubB!
	// Simulate an inbound tunnel dial on hostB carrying hubB's own hopID (such as A->B->C->B).
	bEdges := hubB.Statuses()
	if len(bEdges) != 1 || !bEdges[0].Active {
		t.Fatalf("expected active hubB rule, got %+v", bEdges)
	}
	hubBCoord := hostB.LoopCoordinator()
	if hubBCoord == nil {
		t.Fatalf("expected hostB LoopCoordinator non-nil")
	}
	hubBCoord.BeginPendingLoopbackDial(portB)
	loopDial, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", portB), 2*time.Second)
	if dErr != nil {
		hubBCoord.EndPendingLoopbackDial(portB)
		t.Fatalf("dial portB: %v", dErr)
	}
	tKey := hubBCoord.RegisterOutboundLoopbackDial(
		canonicalLoopAddrKey(loopDial.LocalAddr()),
		canonicalLoopAddrKey(loopDial.RemoteAddr()),
		portB,
		[]string{hubB.hubID + ":b-to-c"},
	)
	hubBCoord.EndPendingLoopbackDial(portB)
	defer func() {
		hubBCoord.RemoveOutboundLoopbackDial(tKey)
		_ = loopDial.Close()
	}()

	stLoop := waitPortForwardRuleCondition(t, 4*time.Second, func() (PortForwardRuleStatus, bool) {
		for _, s := range hubB.Statuses() {
			if s.RuleID == "b-to-c" {
				return s, !s.Active && strings.Contains(s.Error, LoopDetectedErrPrefix)
			}
		}
		return PortForwardRuleStatus{}, false
	})
	if stLoop.Active {
		t.Fatalf("expected runtime loop check over pipe bridge to close hubB listener, got %+v", stLoop)
	}
}

func TestPortForwardLocalForwardReverseSelfLoopBlocked(t *testing.T) {
	p1 := reserveFreeTCPPort(t)
	p2 := reserveFreeTCPPort(t)

	hub := NewPortForwardHub([]PortForwardRule{
		{
			ID:         "fwd-1",
			Direction:  PortForwardForward,
			Enabled:    true,
			LocalPort:  p1,
			RemoteHost: "127.0.0.1",
			RemotePort: p2,
		},
		{
			ID:         "rev-1",
			Direction:  PortForwardReverse,
			Enabled:    true,
			LocalHost:  "127.0.0.1",
			LocalPort:  p1,
			RemotePort: p2,
		},
	})
	defer hub.Close()

	st := waitPortForwardRuleCondition(t, 2*time.Second, func() (PortForwardRuleStatus, bool) {
		for _, s := range hub.Statuses() {
			if s.RuleID == "fwd-1" {
				return s, !s.Active && strings.Contains(s.Error, LoopDetectedErrPrefix)
			}
		}
		return PortForwardRuleStatus{}, false
	})
	if st.Active {
		t.Fatalf("expected forward+reverse self-loop to auto-close fwd-1, got %+v", st)
	}
}
