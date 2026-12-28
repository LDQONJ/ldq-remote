package tunnel

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPortForwardHubEphemeralGroupsIsolatedFromBaseRules(t *testing.T) {
	hub := NewPortForwardHub(nil)
	defer hub.Close()

	base := []PortForwardRule{
		{ID: "base-1", Direction: PortForwardForward, LocalPort: 38101, RemoteHost: "127.0.0.1", RemotePort: 80, Enabled: true},
	}
	if err := hub.SetRules(base); err != nil {
		t.Fatalf("SetRules base: %v", err)
	}
	eph := []PortForwardRule{
		{ID: "eph-1", Direction: PortForwardForward, LocalPort: 38102, RemoteHost: "127.0.0.1", RemotePort: 81, Enabled: true},
	}
	if err := hub.SetEphemeralRules("cli-1", eph); err != nil {
		t.Fatalf("SetEphemeralRules: %v", err)
	}
	conflict := []PortForwardRule{
		{ID: "eph-conflict", Direction: PortForwardForward, LocalPort: 38101, RemoteHost: "127.0.0.1", RemotePort: 82, Enabled: true},
	}
	if err := hub.SetEphemeralRules("cli-2", conflict); err == nil {
		t.Fatalf("expected port conflict error against base rule")
	}
	if err := hub.SetRules(nil); err != nil {
		t.Fatalf("SetRules(nil): %v", err)
	}
	if hub.HasBaseRules() || !hub.HasEphemeralRules() {
		t.Fatalf("expected base=false eph=true, got base=%v eph=%v", hub.HasBaseRules(), hub.HasEphemeralRules())
	}
	if got := hub.StatusesForGroup("cli-1"); len(got) != 1 || got[0].RuleID != "eph-1" {
		t.Fatalf("expected ephemeral status preserved, got %+v", got)
	}
	hub.RemoveEphemeralRules("cli-1")
	if hub.HasEphemeralRules() {
		t.Fatalf("expected ephemeral rules cleared after RemoveEphemeralRules")
	}
}

func TestPortForwardHubMergeEphemeralFrom(t *testing.T) {
	oldHub := NewPortForwardHub(nil)
	defer oldHub.Close()
	if err := oldHub.SetEphemeralRules("cli-a", []PortForwardRule{
		{ID: "ea", Direction: PortForwardForward, LocalPort: 38105, RemoteHost: "127.0.0.1", RemotePort: 22, Enabled: true},
	}); err != nil {
		t.Fatalf("oldHub.SetEphemeralRules: %v", err)
	}
	newHub := NewPortForwardHub([]PortForwardRule{
		{ID: "b1", Direction: PortForwardForward, LocalPort: 38106, RemoteHost: "127.0.0.1", RemotePort: 80, Enabled: true},
	})
	defer newHub.Close()
	newHub.MergeEphemeralFrom(oldHub)
	if !newHub.HasBaseRules() || !newHub.HasEphemeralRules() {
		t.Fatalf("expected merged hub to keep both base and ephemeral rules")
	}
	if got := newHub.StatusesForGroup("cli-a"); len(got) != 1 || got[0].RuleID != "ea" {
		t.Fatalf("expected cli-a rule merged into newHub, got %+v", got)
	}
}

func TestHeadlessTunnelPoolSingleFlightAndTargetPunchCheck(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "pool-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	clientID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "pool-cli")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	host, err := StartHost(HostConfig{
		ServerAddr:              srv.Addr().String(),
		Room:                    "pool-room",
		Token:                   "pool-tok",
		ServerToken:             "pool-srv-tok",
		RelayServers:            []RelayServerEntry{{Addr: srv.Addr().String(), Token: "pool-srv-tok"}},
		TargetAddr:              echoLn.Addr().String(),
		StreamTargetAddr:        "off",
		DisableAutoStreamer:     true,
		DisableOverlayDiscovery: true,
		BindIP:                  "127.0.0.1",
		LanPairPort:             -1,
		StateDir:                hostDir,
		AllowClients:            []string{clientID.Fingerprint},
		StrictMTLS:              true,
		STUNProbeAddrs:          []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	time.Sleep(200 * time.Millisecond)

	var dials atomic.Int32
	pool := NewHeadlessTunnelPool(cliDir, nil, func() ServiceConfig {
		return ServiceConfig{StateDir: cliDir, BindIP: "127.0.0.1", DisableOverlayDiscovery: true}
	})
	pool.dialClientFn = func(dCtx context.Context, cfg ClientConfig) (*ClientSession, error) {
		dials.Add(1)
		return StartClient(dCtx, cfg)
	}
	defer pool.Close()

	peer := HeadlessPeerProfile{
		ID:                  "p1",
		Name:                "LoopHost",
		TunnelServer:        srv.Addr().String(),
		RelayServers:        []RelayServerEntry{{Addr: srv.Addr().String(), Token: "pool-srv-tok"}},
		TunnelRoom:          "pool-room",
		TunnelToken:         "pool-tok",
		TunnelServerToken:   "pool-srv-tok",
		PeerCertFingerprint: host.Fingerprint(),
	}

	var wg sync.WaitGroup
	var s1, s2 *ClientSession
	var h1, h2 *PortForwardHub
	var e1, e2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		s1, h1, _, e1 = pool.Acquire(ctx, peer, "fwd:p1", "")
	}()
	go func() {
		defer wg.Done()
		s2, h2, _, e2 = pool.Acquire(ctx, peer, "mnt:m1", "")
	}()
	wg.Wait()
	if e1 != nil || e2 != nil {
		t.Fatalf("concurrent Acquire failed: e1=%v e2=%v", e1, e2)
	}
	if dials.Load() != 1 {
		t.Fatalf("expected single-flight dial count=1, got %d", dials.Load())
	}
	if s1 != s2 || h1 != h2 {
		t.Fatalf("expected identical shared session and hub")
	}

	// Verify host punch-suppression matches exact source endpoint, not just client fingerprint.
	if s1.QUICConn() != nil {
		actualAddr := s1.QUICConn().LocalAddr().String()
		if !host.hasHealthyDirectConnForPeerTargets(clientID.Fingerprint, actualAddr) {
			t.Fatalf("expected exact matching endpoint %s to be suppressed", actualAddr)
		}
		if host.hasHealthyDirectConnForPeerTargets(clientID.Fingerprint, "127.0.0.1:59999") {
			t.Fatalf("expected different ephemeral port NOT to be suppressed")
		}
	}

	// Releasing one holder keeps the shared tunnel alive; releasing the last tears it down.
	pool.Release(peer, s1, "fwd:p1")
	if gotSess, _ := pool.GetHealthy(peer); gotSess != s1 {
		t.Fatalf("expected shared session retained while mnt:m1 still holds it")
	}
	if sums := pool.Summaries(); len(sums) != 1 || !sums["p1"].Connected {
		t.Fatalf("expected live summary for p1, got %+v", sums)
	}
	pool.Release(peer, s2, "mnt:m1")
	if gotSess, _ := pool.GetHealthy(peer); gotSess != nil {
		t.Fatalf("expected shared session cleared after final Release")
	}
}
