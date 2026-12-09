package tunnel

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBidirectionalUnpairOnlineControlDeniedAndIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "bi-unpair-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	streamerAddr, stopStreamer := startMockStreamerTCPServer(t)
	defer stopStreamer()
	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	tmpDir := t.TempDir()
	idDirA := filepath.Join(tmpDir, "cliA")
	hostDirA := filepath.Join(tmpDir, "hostA")
	cliAID, err := LoadOrCreateIdentity(filepath.Join(idDirA, "client_identity.json"), "Device-A")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity A: %v", err)
	}
	hostA, err := StartHost(HostConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "unpair-room-a",
		Token:                 "unpair-tok-a",
		ServerToken:           "bi-unpair-srv-secret",
		HostName:              "Device-A",
		TargetAddr:            echoAddr,
		StreamTargetAddr:      streamerAddr,
		DisableAutoStreamer:   true,
		BindIP:                "127.0.0.1",
		StateDir:              hostDirA,
		StrictMTLS:            true,
		LanPairPort:           -1,
		HostClientFingerprint: cliAID.Fingerprint,
	})
	if err != nil {
		t.Fatalf("StartHost A: %v", err)
	}
	defer hostA.Close()
	go func() { _ = hostA.Run(ctx) }()

	idDirB := filepath.Join(tmpDir, "cliB")
	hostDirB := filepath.Join(tmpDir, "hostB")
	cliBID, err := LoadOrCreateIdentity(filepath.Join(idDirB, "client_identity.json"), "Device-B")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity B: %v", err)
	}
	hostB, err := StartHost(HostConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "unpair-room-b",
		Token:                 "unpair-tok-b",
		ServerToken:           "bi-unpair-srv-secret",
		HostName:              "Device-B",
		TargetAddr:            echoAddr,
		StreamTargetAddr:      streamerAddr,
		DisableAutoStreamer:   true,
		BindIP:                "127.0.0.1",
		StateDir:              hostDirB,
		StrictMTLS:            true,
		LanPairPort:           -2,
		HostClientFingerprint: cliBID.Fingerprint,
	})
	if err != nil {
		t.Fatalf("StartHost B: %v", err)
	}
	defer hostB.Close()
	go func() { _ = hostB.Run(ctx) }()

	lanPortB := waitForBoundLanPairPort(t, hostB)

	pairSt, err := hostB.StartPairing()
	if err != nil {
		t.Fatalf("hostB.StartPairing: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	descA := hostA.BuildLocalPeerHostDescriptor()
	if descA == nil || descA.PairedAtMs <= 0 {
		t.Fatalf("expected BuildLocalPeerHostDescriptor with PairedAtMs > 0, got %+v", descA)
	}

	resAB, err := PairHost(ctx, PairHostRequest{
		IdentityDir:        idDirA,
		DeviceName:         "Device-A",
		DeviceType:         "pc",
		PinCode:            pairSt.PinCode,
		ServerAddr:         srv.Addr().String(),
		BindIP:             "127.0.0.1",
		LanDiscoveryPort:   lanPortB,
		InitiatorHost:      descA,
		AllowPeerControlMe: false,
		Timeout:            8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost A->B: %v", err)
	}
	if resAB.PairedAtMs <= 0 {
		t.Fatalf("expected resAB.PairedAtMs > 0, got %d", resAB.PairedAtMs)
	}
	stB := hostB.PairingStatus()
	if stB.PairedPeerHost == nil || stB.PairedPeerHost.PairedAtMs <= 0 {
		t.Fatalf("expected hostB PairingStatus().PairedPeerHost.PairedAtMs > 0, got %+v", stB.PairedPeerHost)
	}

	// Ensure A is explicitly control-denied on B, yet unpair still succeeds immediately.
	_ = hostB.SetClientControlAllowed(cliAID.Fingerprint, false)
	if !hostB.trusted.IsControlDenied(cliAID.Fingerprint) {
		t.Fatalf("expected A to have ControlDenied=true on B")
	}

	unpairTs := resAB.PairedAtMs + 100
	unpairRes, err := UnpairRemotePeer(ctx, UnpairRemotePeerRequest{
		ServerAddr:           srv.Addr().String(),
		Room:                 "unpair-room-b",
		Token:                "unpair-tok-b",
		ServerToken:          "bi-unpair-srv-secret",
		PeerFingerprint:      hostB.Fingerprint(),
		IdentityDir:          idDirA,
		LocalHostFingerprint: hostA.Fingerprint(),
		DeviceName:           "Device-A",
		UnpairedAtMs:         unpairTs,
		BindIP:               "127.0.0.1",
		LanDiscoveryPort:     lanPortB,
	})
	if err != nil {
		t.Fatalf("UnpairRemotePeer(ControlDenied=true): %v", err)
	}
	if !unpairRes.Acked {
		t.Fatalf("expected Acked=true from B")
	}

	// Verify A is removed from B's trusted clients, B recorded PendingUnpair, and B wrote NO reverse tombstone.
	for _, tc := range hostB.TrustedClients() {
		if strings.EqualFold(tc.Fingerprint, cliAID.Fingerprint) {
			t.Fatalf("expected A removed from B TrustedClients, still present: %+v", tc)
		}
	}
	if hostB.trusted.IsRevoked(cliAID.Fingerprint) {
		t.Fatalf("expected passive unpair on B NOT to write reverse tombstone")
	}
	pending := hostB.PendingUnpairs()
	if len(pending) != 1 ||
		!strings.EqualFold(pending[0].ClientFingerprint, cliAID.Fingerprint) ||
		!strings.EqualFold(pending[0].HostFingerprint, hostA.Fingerprint()) ||
		pending[0].UnpairedAtMs != unpairTs {
		t.Fatalf("unexpected PendingUnpairs on B: %+v", pending)
	}

	// Replaying with same/older UnpairedAtMs stays idempotent and keeps no reverse tombstone.
	unpairReplay, err := UnpairRemotePeer(ctx, UnpairRemotePeerRequest{
		ServerAddr:           srv.Addr().String(),
		Room:                 "unpair-room-b",
		Token:                "unpair-tok-b",
		ServerToken:          "bi-unpair-srv-secret",
		PeerFingerprint:      hostB.Fingerprint(),
		IdentityDir:          idDirA,
		LocalHostFingerprint: hostA.Fingerprint(),
		DeviceName:           "Device-A",
		UnpairedAtMs:         unpairTs - 1,
		BindIP:               "127.0.0.1",
		LanDiscoveryPort:     lanPortB,
	})
	if err != nil || !unpairReplay.Acked {
		t.Fatalf("expected idempotent replay ACK, res=%+v err=%v", unpairReplay, err)
	}
	if len(hostB.PendingUnpairs()) != 1 {
		t.Fatalf("expected PendingUnpairs count to stay 1 on replay, got %+v", hostB.PendingUnpairs())
	}
	if hostB.trusted.IsRevoked(cliAID.Fingerprint) {
		t.Fatalf("expected replay NOT to write reverse tombstone")
	}

	if !hostB.AckPendingUnpairs([]string{cliAID.Fingerprint}, pending[0].UnpairedAtMs) {
		t.Fatalf("AckPendingUnpairs failed")
	}
	if len(hostB.PendingUnpairs()) != 0 {
		t.Fatalf("expected PendingUnpairs cleared after AckPendingUnpairs, got %+v", hostB.PendingUnpairs())
	}

	// Also verify active session termination sends SessionEndedReasonPeerUnpaired on unpair.
	hostB.trusted.PinOrUpdatePeer(cliAID.Fingerprint, "Device-A", "pc", hostA.Fingerprint(), true)
	if !hostB.SetClientControlAllowed(cliAID.Fingerprint, true) {
		t.Fatalf("SetClientControlAllowed(A, true) failed")
	}
	hostB.SyncTrustedClients()
	time.Sleep(150 * time.Millisecond)

	sessA, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "unpair-room-b",
		Token:              "unpair-tok-b",
		ServerToken:        "bi-unpair-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        idDirA,
		PeerFingerprint:    hostB.Fingerprint(),
		DeviceName:         "Device-A",
		DeviceType:         "pc",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient A->B: %v", err)
	}
	streamA, err := sendStreamHelloAndWaitVideoInfo(t, sessA.LocalStreamPort())
	if err != nil {
		_ = sessA.Close()
		t.Fatalf("sendStreamHelloAndWaitVideoInfo: %v", err)
	}
	defer streamA.Close()

	deadlineCtrl := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadlineCtrl) {
		if len(hostB.SnapshotControlStatus()) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(hostB.SnapshotControlStatus()) != 1 {
		_ = sessA.Close()
		t.Fatalf("expected live controller A on hostB")
	}

	unpairLiveTs := time.Now().UnixMilli() + 5000
	liveRes, err := UnpairRemotePeer(ctx, UnpairRemotePeerRequest{
		ServerAddr:           srv.Addr().String(),
		Room:                 "unpair-room-b",
		Token:                "unpair-tok-b",
		ServerToken:          "bi-unpair-srv-secret",
		PeerFingerprint:      hostB.Fingerprint(),
		IdentityDir:          idDirA,
		LocalHostFingerprint: hostA.Fingerprint(),
		DeviceName:           "Device-A",
		UnpairedAtMs:         unpairLiveTs,
		BindIP:               "127.0.0.1",
		LanDiscoveryPort:     lanPortB,
	})
	if err != nil || !liveRes.Acked {
		_ = sessA.Close()
		t.Fatalf("UnpairRemotePeer while live session active failed: res=%+v err=%v", liveRes, err)
	}

	deadlineEnd := time.Now().Add(4 * time.Second)
	var endReason string
	for time.Now().Before(deadlineEnd) {
		r, _ := sessA.SessionEnded()
		if r != "" {
			endReason = r
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = sessA.Close()
	if endReason != SessionEndedReasonPeerUnpaired {
		t.Fatalf("expected active session to end with %q, got %q", SessionEndedReasonPeerUnpaired, endReason)
	}
}

func TestBidirectionalUnpairOfflineTombstoneRelayAndLanStrictMTLS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "tombstone-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	tmpDir := t.TempDir()
	idDirA := filepath.Join(tmpDir, "cliA")
	hostDirA := filepath.Join(tmpDir, "hostA")
	cliAID, err := LoadOrCreateIdentity(filepath.Join(idDirA, "client_identity.json"), "Device-A")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity A: %v", err)
	}
	hostA, err := StartHost(HostConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "tombstone-room-a",
		Token:                 "tombstone-tok-a",
		ServerToken:           "tombstone-srv-secret",
		HostName:              "Host-A",
		TargetAddr:            echoAddr,
		StreamTargetAddr:      "off",
		DisableAutoStreamer:   true,
		BindIP:                "127.0.0.1",
		StateDir:              hostDirA,
		StrictMTLS:            true,
		LanPairPort:           -1,
		HostClientFingerprint: cliAID.Fingerprint,
	})
	if err != nil {
		t.Fatalf("StartHost A: %v", err)
	}
	defer hostA.Close()
	go func() { _ = hostA.Run(ctx) }()

	idDirB := filepath.Join(tmpDir, "cliB")
	hostDirB := filepath.Join(tmpDir, "hostB")
	cliBID, err := LoadOrCreateIdentity(filepath.Join(idDirB, "client_identity.json"), "Device-B")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity B: %v", err)
	}
	hostB, err := StartHost(HostConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "tombstone-room-b",
		Token:                 "tombstone-tok-b",
		ServerToken:           "tombstone-srv-secret",
		HostName:              "Host-B",
		TargetAddr:            echoAddr,
		StreamTargetAddr:      "off",
		DisableAutoStreamer:   true,
		BindIP:                "127.0.0.1",
		StateDir:              hostDirB,
		StrictMTLS:            true,
		LanPairPort:           -2,
		HostClientFingerprint: cliBID.Fingerprint,
	})
	if err != nil {
		t.Fatalf("StartHost B: %v", err)
	}
	defer hostB.Close()
	go func() { _ = hostB.Run(ctx) }()

	lanPortB := waitForBoundLanPairPort(t, hostB)
	pairSt, err := hostB.StartPairing()
	if err != nil {
		t.Fatalf("hostB.StartPairing: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	descA := hostA.BuildLocalPeerHostDescriptor()
	resAB, err := PairHost(ctx, PairHostRequest{
		IdentityDir:        idDirA,
		DeviceName:         "Device-A",
		DeviceType:         "pc",
		PinCode:            pairSt.PinCode,
		ServerAddr:         srv.Addr().String(),
		BindIP:             "127.0.0.1",
		LanDiscoveryPort:   lanPortB,
		InitiatorHost:      descA,
		AllowPeerControlMe: true,
		Timeout:            8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost A->B: %v", err)
	}
	hostA.trusted.PinOrUpdatePeer(cliBID.Fingerprint, resAB.HostName, "pc", hostB.Fingerprint(), resAB.AllowPeerControlMe)
	hostA.SyncTrustedClients()

	stB := hostB.PairingStatus()
	if stB.PairedPeerHost == nil || stB.PairedPeerHost.PairedAtMs <= 0 {
		t.Fatalf("expected hostB PairedPeerHost with PairedAtMs > 0, got %+v", stB.PairedPeerHost)
	}
	pairedAtOnA := stB.PairedPeerHost.PairedAtMs

	// Relay path: A deletes B (UnpinClient records tombstone and updates CtrlStatusBlob).
	if !hostA.UnpinClient(cliBID.Fingerprint) {
		t.Fatalf("hostA.UnpinClient failed")
	}
	if !hostA.trusted.IsRevoked(cliBID.Fingerprint) {
		t.Fatalf("expected tombstone recorded on hostA for B")
	}

	var relayProbe HostProbeResult
	deadlineRelay := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadlineRelay) {
		res := ProbeRemoteHosts(ctx, []HostProbeTarget{{
			ProfileID:        "p-relay",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             stB.PairedPeerHost.Room,
			Token:            stB.PairedPeerHost.Token,
			ServerToken:      stB.PairedPeerHost.ServerToken,
			PeerFingerprint:  stB.PairedPeerHost.HostFingerprint,
			PeerPairedAtMs:   pairedAtOnA,
			IdentityDir:      idDirB,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		}})
		if len(res) == 1 && res[0].PeerUnpaired {
			relayProbe = res[0]
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !relayProbe.PeerUnpaired || relayProbe.PeerUnpairedAtMs <= pairedAtOnA {
		t.Fatalf("expected Relay probe PeerUnpaired=true with PeerUnpairedAtMs > %d, got %+v", pairedAtOnA, relayProbe)
	}

	// LAN-only strict mTLS path: returns minimal Online=false tombstone offer for revoked peer B,
	// while keeping stranger C completely dark.
	hostDirL := filepath.Join(tmpDir, "hostL")
	hostL, err := StartHost(HostConfig{
		ServerAddr:          "",
		Room:                "lan-unpair-room",
		Token:               "lan-unpair-tok",
		HostName:            "LAN-Host",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDirL,
		StrictMTLS:          true,
		LanPairPort:         -2,
	})
	if err != nil {
		t.Fatalf("StartHost LAN: %v", err)
	}
	defer hostL.Close()
	go func() { _ = hostL.Run(ctx) }()

	lanPortL := waitForBoundLanPairPort(t, hostL)
	if !hostL.trusted.PinWithDeviceMeta(cliBID.Fingerprint, "Device-B", "pc") {
		t.Fatalf("PinWithDeviceMeta B failed")
	}
	pairedAtOnL := hostL.trusted.PairedAtMs(cliBID.Fingerprint)
	if pairedAtOnL <= 0 {
		t.Fatalf("expected pairedAtOnL > 0, got %d", pairedAtOnL)
	}
	if !hostL.UnpinClient(cliBID.Fingerprint) {
		t.Fatalf("hostL.UnpinClient failed")
	}

	idDirC := filepath.Join(tmpDir, "cliC")
	if _, err := LoadOrCreateIdentity(filepath.Join(idDirC, "client_identity.json"), "Stranger-C"); err != nil {
		t.Fatalf("LoadOrCreateIdentity C: %v", err)
	}

	lanResB := ProbeRemoteHosts(ctx, []HostProbeTarget{{
		ProfileID:        "p-lan-b",
		TransportMode:    "P2P_FIRST",
		Room:             "lan-unpair-room",
		Token:            "lan-unpair-tok",
		PeerFingerprint:  hostL.Fingerprint(),
		PeerPairedAtMs:   pairedAtOnL,
		IdentityDir:      idDirB,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPortL,
	}})
	if len(lanResB) != 1 || lanResB[0].Online || !lanResB[0].PeerUnpaired || lanResB[0].PeerUnpairedAtMs <= pairedAtOnL {
		t.Fatalf("expected LAN strict mTLS tombstone for B (Online=false, PeerUnpaired=true), got %+v", lanResB)
	}

	lanResC := ProbeRemoteHosts(ctx, []HostProbeTarget{{
		ProfileID:        "p-lan-c",
		TransportMode:    "P2P_FIRST",
		Room:             "lan-unpair-room",
		Token:            "lan-unpair-tok",
		PeerFingerprint:  hostL.Fingerprint(),
		IdentityDir:      idDirC,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPortL,
	}})
	if len(lanResC) != 1 || lanResC[0].Online || lanResC[0].PeerUnpaired {
		t.Fatalf("expected stranger C ignored under strict mTLS, got %+v", lanResC)
	}
}

func TestBidirectionalUnpairRePairAfterUnpairIgnoresStaleTombstone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "repair-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	tmpDir := t.TempDir()
	idDirA := filepath.Join(tmpDir, "cliA")
	hostDirA := filepath.Join(tmpDir, "hostA")
	cliAID, err := LoadOrCreateIdentity(filepath.Join(idDirA, "client_identity.json"), "Device-A")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity A: %v", err)
	}
	hostA, err := StartHost(HostConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "repair-room-a",
		Token:                 "repair-tok-a",
		ServerToken:           "repair-srv-secret",
		HostName:              "Host-A",
		TargetAddr:            echoAddr,
		StreamTargetAddr:      "off",
		DisableAutoStreamer:   true,
		BindIP:                "127.0.0.1",
		StateDir:              hostDirA,
		StrictMTLS:            true,
		LanPairPort:           -1,
		HostClientFingerprint: cliAID.Fingerprint,
	})
	if err != nil {
		t.Fatalf("StartHost A: %v", err)
	}
	defer hostA.Close()
	go func() { _ = hostA.Run(ctx) }()

	idDirB := filepath.Join(tmpDir, "cliB")
	hostDirB := filepath.Join(tmpDir, "hostB")
	cliBID, err := LoadOrCreateIdentity(filepath.Join(idDirB, "client_identity.json"), "Device-B")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity B: %v", err)
	}
	hostB, err := StartHost(HostConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "repair-room-b",
		Token:                 "repair-tok-b",
		ServerToken:           "repair-srv-secret",
		HostName:              "Host-B",
		TargetAddr:            echoAddr,
		StreamTargetAddr:      "off",
		DisableAutoStreamer:   true,
		BindIP:                "127.0.0.1",
		StateDir:              hostDirB,
		StrictMTLS:            true,
		LanPairPort:           -2,
		HostClientFingerprint: cliBID.Fingerprint,
	})
	if err != nil {
		t.Fatalf("StartHost B: %v", err)
	}
	defer hostB.Close()
	go func() { _ = hostB.Run(ctx) }()

	lanPortB := waitForBoundLanPairPort(t, hostB)
	pair1, err := hostB.StartPairing()
	if err != nil {
		t.Fatalf("hostB.StartPairing 1: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	descA1 := hostA.BuildLocalPeerHostDescriptor()
	res1, err := PairHost(ctx, PairHostRequest{
		IdentityDir:        idDirA,
		DeviceName:         "Device-A",
		DeviceType:         "pc",
		PinCode:            pair1.PinCode,
		ServerAddr:         srv.Addr().String(),
		BindIP:             "127.0.0.1",
		LanDiscoveryPort:   lanPortB,
		InitiatorHost:      descA1,
		AllowPeerControlMe: false,
		Timeout:            8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost 1: %v", err)
	}
	hostA.trusted.PinOrUpdatePeer(cliBID.Fingerprint, res1.HostName, "pc", hostB.Fingerprint(), res1.AllowPeerControlMe)
	hostA.SyncTrustedClients()

	// A unpins B -> tombstone t1.
	if !hostA.UnpinClient(cliBID.Fingerprint) {
		t.Fatalf("hostA.UnpinClient failed")
	}
	revList := hostA.trusted.RevokedClients()
	if len(revList) == 0 {
		t.Fatalf("expected non-empty RevokedClients after UnpinClient")
	}
	t1 := revList[0].UnpairedAtMs

	// Re-pair A <-> B -> clears tombstone on B and sets newer PairedAtMs t2 > t1.
	pair2, err := hostB.StartPairing()
	if err != nil {
		t.Fatalf("hostB.StartPairing 2: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	descA2 := hostA.BuildLocalPeerHostDescriptor()
	if descA2 == nil || descA2.PairedAtMs <= t1 {
		t.Fatalf("expected fresh PairedAtMs t2 > t1 (%d), got %+v", t1, descA2)
	}
	t2 := descA2.PairedAtMs

	if _, err := PairHost(ctx, PairHostRequest{
		IdentityDir:        idDirA,
		DeviceName:         "Device-A",
		DeviceType:         "pc",
		PinCode:            pair2.PinCode,
		ServerAddr:         srv.Addr().String(),
		BindIP:             "127.0.0.1",
		LanDiscoveryPort:   lanPortB,
		InitiatorHost:      descA2,
		AllowPeerControlMe: false,
		Timeout:            8 * time.Second,
	}); err != nil {
		t.Fatalf("PairHost 2: %v", err)
	}

	// Simulate clearing/re-adding A trusting B (as initiator onboarding does via PinOrUpdatePeer),
	// verifying PinOrUpdatePeer removes B's tombstone and probing with t2 shows Online=true & PeerUnpaired=false.
	hostA.trusted.PinOrUpdatePeer(cliBID.Fingerprint, "Device-B", "pc", hostB.Fingerprint(), false)
	if hostA.trusted.IsRevoked(cliBID.Fingerprint) {
		t.Fatalf("expected PinOrUpdatePeer on re-pair to clear tombstone on A")
	}
	hostA.SyncTrustedClients()

	// Even if a client still held an older blob or refreshed blob, probing with t2 reports Online=true & PeerUnpaired=false.
	var probeAfterRepair HostProbeResult
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		res := ProbeRemoteHosts(ctx, []HostProbeTarget{{
			ProfileID:        "p-repair",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             descA2.Room,
			Token:            descA2.Token,
			ServerToken:      descA2.ServerToken,
			PeerFingerprint:  hostA.Fingerprint(),
			PeerPairedAtMs:   t2,
			IdentityDir:      idDirB,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		}})
		if len(res) == 1 && res[0].Online {
			probeAfterRepair = res[0]
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !probeAfterRepair.Online || probeAfterRepair.PeerUnpaired {
		t.Fatalf("expected Online=true, PeerUnpaired=false after re-pair, got %+v", probeAfterRepair)
	}
}

type unpairStatusPipeStub struct {
	ackCalled bool
	ackFPs    []string
	ackMaxMs  int64
}

func (s *unpairStatusPipeStub) HandleControlPipeRequest(req PipeRequest) PipeResponse {
	switch req.Action {
	case PipeActionAckPendingUnpairs:
		s.ackCalled = true
		s.ackFPs = append([]string(nil), req.Fingerprints...)
		s.ackMaxMs = req.MaxUnpairedAtMs
		return PipeResponse{OK: true}
	case PipeActionUnpinClient:
		return PipeResponse{OK: true}
	default:
		return PipeResponse{OK: true}
	}
}

func TestRedactedStatusPipeAllowsAckPendingUnpairsButRejectsUnpin(t *testing.T) {
	inner := &unpairStatusPipeStub{}
	redacted := NewRedactedStatusPipeHandler(inner)

	ackResp := redacted.HandleControlPipeRequest(PipeRequest{
		Action:          PipeActionAckPendingUnpairs,
		Fingerprints:    []string{strings.Repeat("A", 64)},
		MaxUnpairedAtMs: 123456789,
	})
	if !ackResp.OK || !inner.ackCalled || len(inner.ackFPs) != 1 || inner.ackMaxMs != 123456789 {
		t.Fatalf("expected AckPendingUnpairs allowed on redacted status pipe, resp=%+v inner=%+v", ackResp, inner)
	}

	unpinResp := redacted.HandleControlPipeRequest(PipeRequest{
		Action:      PipeActionUnpinClient,
		Fingerprint: strings.Repeat("A", 64),
	})
	if unpinResp.OK {
		t.Fatalf("expected UnpinClient rejected on redacted status pipe")
	}
}
