package tunnel

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestP2PPolicySyncBidirectionalLWWAndControlDenied(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "policy-sync-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	hostDir := t.TempDir()
	clientDir := t.TempDir()
	clientID, err := LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "policy-sync-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	type syncEvt struct {
		fp  string
		str string
		ts  int64
	}
	var hostEventsMu sync.Mutex
	var hostEvents []syncEvt
	hostEvCh := make(chan syncEvt, 8)

	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "policy-sync-room",
		Token:               "policy-sync-room-tok",
		ServerToken:         "policy-sync-srv-tok",
		TargetAddr:          "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		LanPairPort:         -1,
		StateDir:            hostDir,
		AllowClients:        []string{clientID.Fingerprint},
		OnPeerPunchStrengthSync: func(peerClientFP, strength string, updatedAtMs int64) {
			ev := syncEvt{fp: peerClientFP, str: strength, ts: updatedAtMs}
			hostEventsMu.Lock()
			hostEvents = append(hostEvents, ev)
			hostEventsMu.Unlock()
			hostEvCh <- ev
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	// Ensure client record exists in dynamic store so UpdatePeerPunchStrength can persist it.
	host.trusted.PinOrUpdatePeer(clientID.Fingerprint, "policy-sync-client", "pc", "", true)
	time.Sleep(150 * time.Millisecond)

	// 1. Client newer ("gentle", 2000) pushes to host on connect.
	cli1Ctx, cli1Cancel := context.WithCancel(ctx)
	cli1, err := StartClient(cli1Ctx, ClientConfig{
		ServerAddr:               srv.Addr().String(),
		Room:                     "policy-sync-room",
		Token:                    "policy-sync-room-tok",
		ServerToken:              "policy-sync-srv-tok",
		Mode:                     ModeP2P,
		BindIP:                   "127.0.0.1",
		DisableOverlayDiscovery:  true,
		PeerFingerprint:          host.Fingerprint(),
		PunchStrength:            PunchStrengthGentle,
		PunchStrengthUpdatedAtMs: 2000,
		IdentityDir:              clientDir,
		ListenAddr:               "127.0.0.1:0",
		PunchTimeout:             1200 * time.Millisecond,
	})
	if err != nil {
		cli1Cancel()
		t.Fatalf("StartClient #1: %v", err)
	}
	select {
	case ev := <-hostEvCh:
		if ev.fp != NormalizeFingerprint(clientID.Fingerprint) || ev.str != PunchStrengthGentle || ev.ts != 2000 {
			t.Fatalf("unexpected host sync event #1: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		cli1Cancel()
		_ = cli1.Close()
		t.Fatal("timed out waiting for host sync event #1")
	}
	if gs, gts := host.trusted.GetPeerPunchStrength(clientID.Fingerprint); gs != PunchStrengthGentle || gts != 2000 {
		t.Fatalf("host store mismatch after #1: got (%q, %d)", gs, gts)
	}
	// Invalid/stale updates must be ignored without re-broadcast or regression.
	if cli1.applySyncedPunchStrength(PunchStrengthNone, 9999) {
		t.Fatal("expected applySyncedPunchStrength to ignore 'none'")
	}
	if cli1.applySyncedPunchStrength(PunchStrengthAggressive, 2000) {
		t.Fatal("expected applySyncedPunchStrength to ignore equal timestamp")
	}
	_ = cli1.Close()
	cli1Cancel()

	// 2. Host newer ("aggressive", 5000) overrides older client ("auto", 3000) on connect.
	adopted, winStr, winTs := host.trusted.UpdatePeerPunchStrength(clientID.Fingerprint, PunchStrengthAggressive, 5000)
	if !adopted || winStr != PunchStrengthAggressive || winTs != 5000 {
		t.Fatalf("UpdatePeerPunchStrength host newer failed: %v %q %d", adopted, winStr, winTs)
	}

	var clientSyncCount atomic.Int32
	cliEvCh := make(chan syncEvt, 8)
	cli2Ctx, cli2Cancel := context.WithCancel(ctx)
	cli2, err := StartClient(cli2Ctx, ClientConfig{
		ServerAddr:               srv.Addr().String(),
		Room:                     "policy-sync-room",
		Token:                    "policy-sync-room-tok",
		ServerToken:              "policy-sync-srv-tok",
		Mode:                     ModeP2P,
		BindIP:                   "127.0.0.1",
		DisableOverlayDiscovery:  true,
		PeerFingerprint:          host.Fingerprint(),
		PunchStrength:            PunchStrengthAuto,
		PunchStrengthUpdatedAtMs: 3000,
		IdentityDir:              clientDir,
		ListenAddr:               "127.0.0.1:0",
		PunchTimeout:             1200 * time.Millisecond,
		OnPunchStrengthSynced: func(strength string, updatedAtMs int64) {
			clientSyncCount.Add(1)
			cliEvCh <- syncEvt{str: strength, ts: updatedAtMs}
		},
	})
	if err != nil {
		cli2Cancel()
		t.Fatalf("StartClient #2: %v", err)
	}
	defer func() {
		_ = cli2.Close()
		cli2Cancel()
	}()
	select {
	case ev := <-cliEvCh:
		if ev.str != PunchStrengthAggressive || ev.ts != 5000 {
			t.Fatalf("unexpected client sync event #2: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client sync event #2")
	}
	if gs, gts := cli2.PunchStrengthState(); gs != PunchStrengthAggressive || gts != 5000 {
		t.Fatalf("client session mismatch after #2: got (%q, %d)", gs, gts)
	}
	st := cli2.Status()
	if st.PunchStrength != PunchStrengthAggressive || st.PunchStrengthUpdatedAtMs != 5000 {
		t.Fatalf("TunnelStatus mismatch after #2: got (%q, %d)", st.PunchStrength, st.PunchStrengthUpdatedAtMs)
	}
	// Host store must not have been overwritten by stale client timestamp (3000).
	if gs, gts := host.trusted.GetPeerPunchStrength(clientID.Fingerprint); gs != PunchStrengthAggressive || gts != 5000 {
		t.Fatalf("host store regressed after stale client sync: got (%q, %d)", gs, gts)
	}

	// 3. Live update from client pushes immediately over the open tunnel.
	cli2.SetPunchStrengthWithTimestamp(PunchStrengthGentle, 9000)
	cli2.SyncPunchStrengthToPeer()
	select {
	case ev := <-hostEvCh:
		if ev.str != PunchStrengthGentle || ev.ts != 9000 {
			t.Fatalf("unexpected host sync event #3: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for host sync event #3")
	}
	if gs, gts := host.trusted.GetPeerPunchStrength(clientID.Fingerprint); gs != PunchStrengthGentle || gts != 9000 {
		t.Fatalf("host store mismatch after #3: got (%q, %d)", gs, gts)
	}
	if got := clientSyncCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 client sync callback (no loop), got %d", got)
	}

	// 4. Denied control client cannot modify host policy store.
	if !host.trusted.SetControlAllowed(clientID.Fingerprint, false) {
		t.Fatal("expected SetControlAllowed(false) to succeed")
	}
	cli2.SetPunchStrengthWithTimestamp(PunchStrengthAggressive, 12000)
	cli2.SyncPunchStrengthToPeer()
	time.Sleep(150 * time.Millisecond)
	if gs, gts := host.trusted.GetPeerPunchStrength(clientID.Fingerprint); gs != PunchStrengthGentle || gts != 9000 {
		t.Fatalf("control-denied client must not update host store: got (%q, %d)", gs, gts)
	}
	hostEventsMu.Lock()
	evCount := len(hostEvents)
	hostEventsMu.Unlock()
	if evCount != 2 {
		t.Fatalf("expected exactly 2 host sync events, got %d (%+v)", evCount, hostEvents)
	}
}

func TestP2PPolicySyncViaSignalingOnP2POnlyServer(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:        "policy-sig-srv-tok",
		DisableRelay: true,
	})
	if err != nil {
		t.Fatalf("StartServer -p2p-only: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	hostDir := t.TempDir()
	clientDir := t.TempDir()
	clientID, err := LoadOrCreateIdentity(filepath.Join(clientDir, "client_identity.json"), "sig-sync-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	hostEvCh := make(chan struct {
		str string
		ts  int64
	}, 4)
	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "sig-policy-room",
		Token:               "sig-policy-room-tok",
		ServerToken:         "policy-sig-srv-tok",
		TargetAddr:          "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		LanPairPort:         -1,
		StateDir:            hostDir,
		AllowClients:        []string{clientID.Fingerprint},
		OnPeerPunchStrengthSync: func(_ string, strength string, updatedAtMs int64) {
			hostEvCh <- struct {
				str string
				ts  int64
			}{str: strength, ts: updatedAtMs}
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	host.trusted.PinOrUpdatePeer(clientID.Fingerprint, "sig-sync-client", "tablet", "", true)
	time.Sleep(150 * time.Millisecond)

	// 1. Push "gentle"/4000 via -p2p-only signaling WITHOUT opening any QUIC tunnel.
	syncCtx, syncCancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer syncCancel()
	res, err := SyncPeerPunchStrengthViaSignaling(syncCtx, SyncPunchStrengthRequest{
		ServerAddr:       srv.Addr().String(),
		Room:             "sig-policy-room",
		Token:            "sig-policy-room-tok",
		ServerToken:      "policy-sig-srv-tok",
		PeerFingerprint:  host.Fingerprint(),
		IdentityDir:      clientDir,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		PunchStrength:    PunchStrengthGentle,
		UpdatedAtMs:      4000,
	})
	if err != nil {
		t.Fatalf("SyncPeerPunchStrengthViaSignaling #1: %v", err)
	}
	if res.PunchStrength != PunchStrengthGentle || res.UpdatedAtMs != 4000 {
		t.Fatalf("unexpected signaling ack #1: %+v", res)
	}
	select {
	case ev := <-hostEvCh:
		if ev.str != PunchStrengthGentle || ev.ts != 4000 {
			t.Fatalf("unexpected host callback #1: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for host signaling callback")
	}

	// 2. Host has newer "aggressive"/8000 -> stale client push returns host's winner in Ack.
	host.trusted.UpdatePeerPunchStrength(clientID.Fingerprint, PunchStrengthAggressive, 8000)
	res2, err := SyncPeerPunchStrengthViaSignaling(syncCtx, SyncPunchStrengthRequest{
		ServerAddr:       srv.Addr().String(),
		Room:             "sig-policy-room",
		Token:            "sig-policy-room-tok",
		ServerToken:      "policy-sig-srv-tok",
		PeerFingerprint:  host.Fingerprint(),
		IdentityDir:      clientDir,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		PunchStrength:    PunchStrengthAuto,
		UpdatedAtMs:      5000,
	})
	if err != nil {
		t.Fatalf("SyncPeerPunchStrengthViaSignaling #2: %v", err)
	}
	if res2.PunchStrength != PunchStrengthAggressive || res2.UpdatedAtMs != 8000 {
		t.Fatalf("expected host winner aggressive/8000, got %+v", res2)
	}

	// 3. Control-denied client is rejected over signaling too.
	host.trusted.SetControlAllowed(clientID.Fingerprint, false)
	if _, err := SyncPeerPunchStrengthViaSignaling(syncCtx, SyncPunchStrengthRequest{
		ServerAddr:       srv.Addr().String(),
		Room:             "sig-policy-room",
		Token:            "sig-policy-room-tok",
		ServerToken:      "policy-sig-srv-tok",
		PeerFingerprint:  host.Fingerprint(),
		IdentityDir:      clientDir,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		PunchStrength:    PunchStrengthGentle,
		UpdatedAtMs:      9999,
	}); err == nil {
		t.Fatal("expected control-denied signaling sync to fail")
	}
	if gs, gts := host.trusted.GetPeerPunchStrength(clientID.Fingerprint); gs != PunchStrengthAggressive || gts != 8000 {
		t.Fatalf("host store must stay aggressive/8000 after denied signaling sync, got (%q, %d)", gs, gts)
	}
}
