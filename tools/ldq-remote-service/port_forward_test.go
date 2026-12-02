package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func reserveFreeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free tcp port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func startTCPEchoServer(t *testing.T, prefix string) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("start tcp echo server: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, rErr := conn.Read(buf)
					if n > 0 {
						reply := append([]byte(prefix), buf[:n]...)
						if _, wErr := conn.Write(reply); wErr != nil {
							return
						}
					}
					if rErr != nil {
						return
					}
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, func() { _ = ln.Close() }
}

func assertTCPEchoRoundTrip(t *testing.T, port int, msg string, wantPrefix string) {
	t.Helper()
	var (
		conn net.Conn
		err  error
	)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 500*time.Millisecond)
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			if _, wErr := conn.Write([]byte(msg)); wErr == nil {
				want := wantPrefix + msg
				buf := make([]byte, len(want))
				if _, rErr := io.ReadFull(conn, buf); rErr == nil && string(buf) == want {
					_ = conn.Close()
					return
				} else {
					err = rErr
				}
			} else {
				err = wErr
			}
			_ = conn.Close()
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("TCP echo roundtrip on 127.0.0.1:%d failed (last err=%v)", port, err)
}

func waitRuleActive(t *testing.T, statusesFn func() []PortForwardRuleStatus, ruleID string, wantActive bool) PortForwardRuleStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last PortForwardRuleStatus
	for time.Now().Before(deadline) {
		for _, s := range statusesFn() {
			if s.RuleID == ruleID {
				last = s
				if s.Active == wantActive {
					return s
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("rule %s did not reach active=%v; last=%+v", ruleID, wantActive, last)
	return last
}

func TestValidatePortForwardRules(t *testing.T) {
	if err := ValidatePortForwardRules([]PortForwardRule{
		{ID: "f1", Direction: PortForwardForward, Enabled: true, LocalPort: 18080, RemotePort: 80},
		{ID: "r1", Direction: PortForwardReverse, Enabled: true, LocalPort: 3000, RemotePort: 19000},
	}); err != nil {
		t.Fatalf("expected valid rules, got %v", err)
	}

	if err := ValidatePortForwardRules([]PortForwardRule{
		{ID: "r1", Direction: PortForwardReverse, Enabled: true, LocalPort: 3000, RemotePort: 3389},
	}); err == nil {
		t.Fatal("expected reserved host port 3389 to be rejected for reverse rule")
	}

	if err := ValidatePortForwardRules([]PortForwardRule{
		{ID: "f1", Direction: PortForwardForward, Enabled: true, LocalPort: 18080, RemotePort: 80},
		{ID: "f2", Direction: PortForwardForward, Enabled: true, LocalPort: 18080, RemotePort: 81},
	}); err == nil {
		t.Fatal("expected duplicate forward localPort to be rejected")
	}

	if err := ValidatePortForwardRules([]PortForwardRule{
		{ID: "r1", Direction: PortForwardReverse, Enabled: true, LocalPort: 3000, RemotePort: 19001},
		{ID: "r2", Direction: PortForwardReverse, Enabled: true, LocalPort: 3001, RemotePort: 19001},
	}); err == nil {
		t.Fatal("expected duplicate reverse remotePort to be rejected")
	}

	// Disabled duplicates are permitted until enabled.
	if err := ValidatePortForwardRules([]PortForwardRule{
		{ID: "f1", Direction: PortForwardForward, Enabled: true, LocalPort: 18080, RemotePort: 80},
		{ID: "f2", Direction: PortForwardForward, Enabled: false, LocalPort: 18080, RemotePort: 81},
	}); err != nil {
		t.Fatalf("disabled duplicate should be allowed: %v", err)
	}
}

func TestBidirectionalPortForwardAndHotSwap(t *testing.T) {
	var tok [12]byte
	_, _ = rand.Read(tok[:])
	token := hex.EncodeToString(tok[:])
	room := "pf-room-" + token[:6]

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: token})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(srvCtx) }()
	relayAddr := srv.Addr().String()

	hostEchoPort, stopHostEcho := startTCPEchoServer(t, "host:")
	defer stopHostEcho()
	ctrlEchoPort, stopCtrlEcho := startTCPEchoServer(t, "ctrl:")
	defer stopCtrlEcho()

	fwdLocalPort := reserveFreeTCPPort(t)
	revRemotePort := reserveFreeTCPPort(t)
	// Avoid accidental collision with reserved host ports.
	if _, reserved := isHostReservedReversePort(revRemotePort); reserved {
		revRemotePort = reserveFreeTCPPort(t)
	}

	hostStateDir := filepath.Join(t.TempDir(), "host")
	clientStateDir := filepath.Join(t.TempDir(), "client")

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          relayAddr,
		Room:                room,
		Token:               token,
		TargetAddr:          "127.0.0.1:" + strconv.Itoa(hostEchoPort),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostStateDir,
		AutoPinClients:      true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(srvCtx) }()
	time.Sleep(150 * time.Millisecond)

	initialRules := []PortForwardRule{
		{ID: "fwd-1", Name: "web", Direction: PortForwardForward, Enabled: true, LocalPort: fwdLocalPort, RemotePort: hostEchoPort},
		{ID: "rev-1", Name: "api", Direction: PortForwardReverse, Enabled: true, LocalPort: ctrlEchoPort, RemotePort: revRemotePort},
	}

	hub := NewPortForwardHub(initialRules)
	defer hub.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess1, err := StartClient(ctx, ClientConfig{
		ServerAddr:  relayAddr,
		Room:        room,
		Token:       token,
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: clientStateDir,
		ForwardHub:  hub,
	})
	if err != nil {
		t.Fatalf("StartClient #1: %v", err)
	}

	waitRuleActive(t, hub.Statuses, "fwd-1", true)
	waitRuleActive(t, hub.Statuses, "rev-1", true)

	assertTCPEchoRoundTrip(t, fwdLocalPort, "hello-forward", "host:")
	assertTCPEchoRoundTrip(t, revRemotePort, "hello-reverse", "ctrl:")

	// Check non-zero byte counters were recorded.
	deadline := time.Now().Add(2 * time.Second)
	for {
		var fwdOk, revOk bool
		for _, s := range hub.Statuses() {
			if s.RuleID == "fwd-1" && s.BytesTx > 0 && s.BytesRx > 0 {
				fwdOk = true
			}
			if s.RuleID == "rev-1" && s.BytesTx > 0 && s.BytesRx > 0 {
				revOk = true
			}
		}
		if fwdOk && revOk {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected non-zero byte counters on forward and reverse rules, got %+v", hub.Statuses())
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Simulate route hot-swap with DeferForwardHubAttach: keep local forward listener alive across oldSess -> nextSess!
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	sess2, err := StartClient(ctx2, ClientConfig{
		ServerAddr:            relayAddr,
		Room:                  room,
		Token:                 token,
		Mode:                  ModeRelay,
		BindIP:                "127.0.0.1",
		IdentityDir:           clientStateDir,
		ForwardHub:            hub,
		DeferForwardHubAttach: true,
	})
	if err != nil {
		t.Fatalf("StartClient #2: %v", err)
	}
	defer sess2.Close()

	_ = sess1.Close()
	cancel()
	hub.AttachSession(sess2)

	waitRuleActive(t, hub.Statuses, "fwd-1", true)
	waitRuleActive(t, hub.Statuses, "rev-1", true)
	assertTCPEchoRoundTrip(t, fwdLocalPort, "after-swap-fwd", "host:")
	assertTCPEchoRoundTrip(t, revRemotePort, "after-swap-rev", "ctrl:")

	// Live rule update: disable forward rule & reject unconfigured reverse stream.
	disabledRules := []PortForwardRule{
		{ID: "fwd-1", Name: "web", Direction: PortForwardForward, Enabled: false, LocalPort: fwdLocalPort, RemotePort: hostEchoPort},
		{ID: "rev-1", Name: "api", Direction: PortForwardReverse, Enabled: true, LocalPort: ctrlEchoPort, RemotePort: revRemotePort},
	}
	if err := hub.SetRules(disabledRules); err != nil {
		t.Fatalf("SetRules disable: %v", err)
	}
	waitRuleActive(t, hub.Statuses, "fwd-1", false)
	if c, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwdLocalPort), 250*time.Millisecond); dialErr == nil {
		_ = c.Close()
		t.Fatalf("expected disabled forward listener %d to refuse connections", fwdLocalPort)
	}
	assertTCPEchoRoundTrip(t, revRemotePort, "still-active-rev", "ctrl:")

	// Security check: unconfigured reverse RuleID must be rejected cleanly by controller.
	badSt, err := hostSvc.qConnAnyForTest().OpenStreamSync(ctx2)
	if err == nil {
		errOpen := writeForwardOpenStream(badSt, fwdOpenHeader{
			Direction:  PortForwardReverse,
			RuleID:     "nonexistent-rule",
			TargetHost: "127.0.0.1",
			TargetPort: ctrlEchoPort,
		})
		_ = badSt.Close()
		if errOpen == nil || errors.Is(errOpen, io.EOF) {
			t.Fatalf("expected unconfigured reverse RuleID to be rejected with explicit error, got %v", errOpen)
		}
	}
}

func (h *HostService) qConnAnyForTest() *quic.Conn {
	h.activeConnsMu.Lock()
	defer h.activeConnsMu.Unlock()
	for c := range h.activeConns {
		return c
	}
	return nil
}
