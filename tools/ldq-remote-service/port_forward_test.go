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
	"strings"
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

func serveTCPEchoListener(ln net.Listener, prefix string) {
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
}

func startTCPEchoServer(t *testing.T, prefix string) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("start tcp echo server: %v", err)
	}
	serveTCPEchoListener(ln, prefix)
	return ln.Addr().(*net.TCPAddr).Port, func() { _ = ln.Close() }
}

func assertTCPEchoRoundTripAddr(t *testing.T, host string, port int, msg string, wantPrefix string) {
	t.Helper()
	var (
		conn net.Conn
		err  error
	)
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.DialTimeout("tcp", addr, 500*time.Millisecond)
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
	t.Fatalf("TCP echo roundtrip on %s failed (last err=%v)", addr, err)
}

func assertTCPEchoRoundTrip(t *testing.T, port int, msg string, wantPrefix string) {
	t.Helper()
	assertTCPEchoRoundTripAddr(t, "127.0.0.1", port, msg, wantPrefix)
}

type portForwardTestEnv struct {
	relayAddr      string
	room           string
	token          string
	clientStateDir string
	hostSvc        *HostService
	hub            *PortForwardHub
	sess           *ClientSession
	cancelClient   context.CancelFunc
	cleanup        func()
}

func startPortForwardTestHarness(t *testing.T, hostTargetPort int, rules []PortForwardRule) *portForwardTestEnv {
	t.Helper()
	var tok [12]byte
	_, _ = rand.Read(tok[:])
	token := hex.EncodeToString(tok[:])
	room := "pf-room-" + token[:6]

	srvCtx, srvCancel := context.WithCancel(context.Background())
	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: token})
	if err != nil {
		srvCancel()
		t.Fatalf("StartServer: %v", err)
	}
	go func() { _ = srv.Run(srvCtx) }()
	relayAddr := srv.Addr().String()

	hostStateDir := filepath.Join(t.TempDir(), "host")
	clientStateDir := filepath.Join(t.TempDir(), "client")

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          relayAddr,
		Room:                room,
		Token:               token,
		TargetAddr:          "127.0.0.1:" + strconv.Itoa(hostTargetPort),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostStateDir,
		AutoPinClients:      true,
		LanPairPort:         -1,
	})
	if err != nil {
		_ = srv.Close()
		srvCancel()
		t.Fatalf("StartHost: %v", err)
	}
	go func() { _ = hostSvc.Run(srvCtx) }()
	time.Sleep(150 * time.Millisecond)

	hub := NewPortForwardHub(rules)
	ctx, cancel := context.WithCancel(context.Background())
	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:  relayAddr,
		Room:        room,
		Token:       token,
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: clientStateDir,
		ForwardHub:  hub,
	})
	if err != nil {
		cancel()
		hub.Close()
		_ = hostSvc.Close()
		_ = srv.Close()
		srvCancel()
		t.Fatalf("StartClient: %v", err)
	}

	return &portForwardTestEnv{
		relayAddr:      relayAddr,
		room:           room,
		token:          token,
		clientStateDir: clientStateDir,
		hostSvc:        hostSvc,
		hub:            hub,
		sess:           sess,
		cancelClient:   cancel,
		cleanup: func() {
			_ = sess.Close()
			cancel()
			hub.Close()
			_ = hostSvc.Close()
			_ = srv.Close()
			srvCancel()
		},
	}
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
	hostEchoPort, stopHostEcho := startTCPEchoServer(t, "host:")
	defer stopHostEcho()
	ctrlEchoPort, stopCtrlEcho := startTCPEchoServer(t, "ctrl:")
	defer stopCtrlEcho()

	fwdLocalPort := reserveFreeTCPPort(t)
	revRemotePort := reserveFreeTCPPort(t)
	if _, reserved := isHostReservedReversePort(revRemotePort); reserved {
		revRemotePort = reserveFreeTCPPort(t)
	}

	initialRules := []PortForwardRule{
		{ID: "fwd-1", Name: "web", Direction: PortForwardForward, Enabled: true, LocalPort: fwdLocalPort, RemotePort: hostEchoPort},
		{ID: "rev-1", Name: "api", Direction: PortForwardReverse, Enabled: true, LocalPort: ctrlEchoPort, RemotePort: revRemotePort},
	}
	env := startPortForwardTestHarness(t, hostEchoPort, initialRules)
	defer env.cleanup()
	hub := env.hub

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
		ServerAddr:            env.relayAddr,
		Room:                  env.room,
		Token:                 env.token,
		Mode:                  ModeRelay,
		BindIP:                "127.0.0.1",
		IdentityDir:           env.clientStateDir,
		ForwardHub:            hub,
		DeferForwardHubAttach: true,
	})
	if err != nil {
		t.Fatalf("StartClient #2: %v", err)
	}
	defer sess2.Close()

	_ = env.sess.Close()
	env.cancelClient()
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
	badSt, err := env.hostSvc.qConnAnyForTest().OpenStreamSync(ctx2)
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

func TestPortForwardErrorSurfacingAndRecovery(t *testing.T) {
	liveEchoPort, stopLiveEcho := startTCPEchoServer(t, "host:")
	defer stopLiveEcho()
	deadTargetPort := reserveFreeTCPPort(t)
	fwdLocalPort := reserveFreeTCPPort(t)

	rules := []PortForwardRule{
		{ID: "fwd-err", Name: "adb", Direction: PortForwardForward, Enabled: true, LocalPort: fwdLocalPort, RemotePort: deadTargetPort},
	}
	env := startPortForwardTestHarness(t, liveEchoPort, rules)
	defer env.cleanup()
	waitRuleActive(t, env.hub.Statuses, "fwd-err", true)

	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(fwdLocalPort)), time.Second)
	if err != nil {
		t.Fatalf("dial local forward port: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = conn.Write([]byte("trigger"))
	var buf [16]byte
	_, _ = conn.Read(buf[:])
	_ = conn.Close()

	var reportedErr string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range env.hub.Statuses() {
			if s.RuleID == "fwd-err" && s.Error != "" {
				reportedErr = s.Error
				break
			}
		}
		if reportedErr != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if reportedErr == "" || !strings.Contains(reportedErr, "连接目标") {
		t.Fatalf("expected forward status to surface remote dial error, got %q (statuses=%+v)", reportedErr, env.hub.Statuses())
	}

	if err := env.hub.SetRules([]PortForwardRule{
		{ID: "fwd-err", Name: "adb", Direction: PortForwardForward, Enabled: true, LocalPort: fwdLocalPort, RemotePort: liveEchoPort},
	}); err != nil {
		t.Fatalf("SetRules update target port: %v", err)
	}
	assertTCPEchoRoundTrip(t, fwdLocalPort, "recovered", "host:")
	for _, s := range env.hub.Statuses() {
		if s.RuleID == "fwd-err" && s.Error != "" {
			t.Fatalf("expected error to clear after target port recovery, got %+v", s)
		}
	}
}

func TestPortForwardDualStackLoopback(t *testing.T) {
	ln6Target, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	serveTCPEchoListener(ln6Target, "v6:")
	defer ln6Target.Close()
	v6TargetPort := ln6Target.Addr().(*net.TCPAddr).Port

	var fwdLocalPort int
	for i := 0; i < 8; i++ {
		cand := reserveFreeTCPPort(t)
		if probe6, pErr := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(cand))); pErr == nil {
			_ = probe6.Close()
			fwdLocalPort = cand
			break
		}
	}
	if fwdLocalPort == 0 {
		t.Skip("no dual-stack ephemeral loopback port available")
	}

	rules := []PortForwardRule{
		{ID: "fwd-v6", Name: "v6-target", Direction: PortForwardForward, Enabled: true, LocalPort: fwdLocalPort, RemoteHost: "127.0.0.1", RemotePort: v6TargetPort},
	}
	env := startPortForwardTestHarness(t, v6TargetPort, rules)
	defer env.cleanup()
	waitRuleActive(t, env.hub.Statuses, "fwd-v6", true)

	assertTCPEchoRoundTripAddr(t, "127.0.0.1", fwdLocalPort, "from-v4", "v6:")
	assertTCPEchoRoundTripAddr(t, "::1", fwdLocalPort, "from-v6", "v6:")
}

func TestPortForwardRepeatedDialFailuresDoNotExhaustQUICStreams(t *testing.T) {
	closedLocalPort := reserveFreeTCPPort(t)
	closedRemotePort := reserveFreeTCPPort(t)
	revRemotePort := reserveFreeTCPPort(t)
	fwdLocalPort := reserveFreeTCPPort(t)

	liveClientEchoPort, stopCliEcho := startTCPEchoServer(t, "cli:")
	defer stopCliEcho()
	liveHostEchoPort, stopHostEcho := startTCPEchoServer(t, "host:")
	defer stopHostEcho()

	rules := []PortForwardRule{
		{ID: "rev-leak", Name: "adb-rev", Direction: PortForwardReverse, Enabled: true, LocalPort: closedLocalPort, RemotePort: revRemotePort},
		{ID: "fwd-leak", Name: "adb-fwd", Direction: PortForwardForward, Enabled: true, LocalPort: fwdLocalPort, RemotePort: closedRemotePort},
	}
	env := startPortForwardTestHarness(t, liveHostEchoPort, rules)
	defer env.cleanup()

	waitRuleActive(t, env.hub.Statuses, "rev-leak", true)
	waitRuleActive(t, env.hub.Statuses, "fwd-leak", true)

	drainFailedDial := func(port int, kind string) {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		var oneByte [1]byte
		for i := 0; i < 300; i++ {
			c, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				t.Fatalf("%s iter %d dial failed: %v", kind, i, err)
			}
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			_, rErr := c.Read(oneByte[:])
			_ = c.Close()
			if rErr == nil {
				t.Fatalf("%s iter %d unexpectedly succeeded instead of failing cleanly", kind, i)
			}
			if ne, ok := rErr.(net.Error); ok && ne.Timeout() {
				t.Fatalf("%s iter %d stalled/timed out waiting for close (stream credit exhaustion?): %v", kind, i, rErr)
			}
		}
	}

	// Stress reverse forward > MaxIncomingStreams (256) against an unreachable client port.
	drainFailedDial(revRemotePort, "reverse")

	if err := env.hub.SetRules([]PortForwardRule{
		{ID: "rev-leak", Name: "adb-rev", Direction: PortForwardReverse, Enabled: true, LocalPort: liveClientEchoPort, RemotePort: revRemotePort},
		{ID: "fwd-leak", Name: "adb-fwd", Direction: PortForwardForward, Enabled: true, LocalPort: fwdLocalPort, RemotePort: closedRemotePort},
	}); err != nil {
		t.Fatalf("SetRules recover reverse: %v", err)
	}
	waitRuleActive(t, env.hub.Statuses, "rev-leak", true)
	assertTCPEchoRoundTrip(t, revRemotePort, "after-300-rev-fails", "cli:")

	// Stress forward mapping > MaxIncomingStreams (256) against an unreachable host port.
	drainFailedDial(fwdLocalPort, "forward")

	if err := env.hub.SetRules([]PortForwardRule{
		{ID: "rev-leak", Name: "adb-rev", Direction: PortForwardReverse, Enabled: true, LocalPort: liveClientEchoPort, RemotePort: revRemotePort},
		{ID: "fwd-leak", Name: "adb-fwd", Direction: PortForwardForward, Enabled: true, LocalPort: fwdLocalPort, RemotePort: liveHostEchoPort},
	}); err != nil {
		t.Fatalf("SetRules recover forward: %v", err)
	}
	waitRuleActive(t, env.hub.Statuses, "fwd-leak", true)
	assertTCPEchoRoundTrip(t, fwdLocalPort, "after-300-fwd-fails", "host:")
}

func (h *HostService) qConnAnyForTest() *quic.Conn {
	h.activeConnsMu.Lock()
	defer h.activeConnsMu.Unlock()
	for c := range h.activeConns {
		return c
	}
	return nil
}
