package tunnel

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBidirectionalPairingDefaultOffAndOptInOn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "bi-pair-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	tmpDir := t.TempDir()
	// Initiator A (owns client_identity in idDirA and HostService in hostDirA)
	idDirA := filepath.Join(tmpDir, "cliA")
	hostDirA := filepath.Join(tmpDir, "hostA")
	cliAID, err := LoadOrCreateIdentity(filepath.Join(idDirA, "client_identity.json"), "Device-A")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity A: %v", err)
	}
	hostA, err := StartHost(HostConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "room-device-a",
		Token:                 "tok-device-a",
		ServerToken:           "bi-pair-srv-secret",
		HostName:              "Device-A",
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

	// Target B (owns client_identity in idDirB and HostService in hostDirB)
	idDirB := filepath.Join(tmpDir, "cliB")
	hostDirB := filepath.Join(tmpDir, "hostB")
	cliBID, err := LoadOrCreateIdentity(filepath.Join(idDirB, "client_identity.json"), "Device-B")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity B: %v", err)
	}
	hostB, err := StartHost(HostConfig{
		ServerAddr:            srv.Addr().String(),
		Room:                  "room-device-b",
		Token:                 "tok-device-b",
		ServerToken:           "bi-pair-srv-secret",
		HostName:              "Device-B",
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

	var lanPortB int
	for i := 0; i < 40; i++ {
		if p := hostB.BoundLanPairPort(); p > 0 {
			lanPortB = p
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if lanPortB == 0 {
		t.Fatalf("expected Host B LAN pair port to bind")
	}

	// 1. PIN bidirectional pairing with AllowPeerControlMe = false (product default).
	pairPinSt, err := hostB.StartPairing()
	if err != nil {
		t.Fatalf("hostB.StartPairing(PIN): %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	descA := hostA.BuildLocalPeerHostDescriptor()
	if descA == nil || descA.Room != "room-device-a" || descA.HostFingerprint != hostA.Fingerprint() {
		t.Fatalf("unexpected descA: %+v", descA)
	}

	resDefaultOff, err := PairHost(ctx, PairHostRequest{
		IdentityDir:        idDirA,
		DeviceName:         "Device-A",
		DeviceType:         "pc",
		PinCode:            pairPinSt.PinCode,
		ServerAddr:         srv.Addr().String(),
		BindIP:             "127.0.0.1",
		LanDiscoveryPort:   lanPortB,
		InitiatorHost:      descA,
		AllowPeerControlMe: false,
		Timeout:            8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(PIN bidirectional): %v", err)
	}
	if resDefaultOff.AllowPeerControlMe {
		t.Fatalf("expected AllowPeerControlMe=false in PairHostResult")
	}
	if resDefaultOff.HostClientFingerprint != cliBID.Fingerprint {
		t.Fatalf("expected HostClientFingerprint=%s, got %s", cliBID.Fingerprint, resDefaultOff.HostClientFingerprint)
	}

	// Target B side: must see Consumed=true with Initiator A's host descriptor, allowControl=false, and peerClientFP=cliA.
	stB := hostB.PairingStatus()
	if !stB.Consumed || stB.PairedPeerAllowControl || stB.PairedPeerClientFP != cliAID.Fingerprint {
		t.Fatalf("unexpected Host B PairingStatus after PIN pair: %+v", stB)
	}
	if stB.PairedPeerHost == nil || stB.PairedPeerHost.Room != "room-device-a" || stB.PairedPeerHost.Token != "tok-device-a" || stB.PairedPeerHost.HostFingerprint != hostA.Fingerprint() {
		t.Fatalf("expected Host B to receive Host A descriptor, got %+v", stB.PairedPeerHost)
	}
	// Host B trusts Client A with control allowed, recording A's host fingerprint.
	if !hostB.trusted.IsAllowed(cliAID.Fingerprint) || !hostB.trusted.IsControlAllowed(cliAID.Fingerprint) {
		t.Fatalf("expected Host B to allow Client A control")
	}
	if rec, ok := hostB.trusted.DynamicRecords()[cliAID.Fingerprint]; !ok || rec.PeerHostFingerprint != hostA.Fingerprint() {
		t.Fatalf("expected Host B record for Client A to store PeerHostFingerprint=%s, got %+v", hostA.Fingerprint(), rec)
	}

	// Initiator A pins Host B's client identity respecting AllowPeerControlMe=false.
	hostA.trusted.PinOrUpdatePeer(cliBID.Fingerprint, resDefaultOff.HostName, "pc", hostB.Fingerprint(), resDefaultOff.AllowPeerControlMe)
	hostA.SyncTrustedClients()
	if !hostA.trusted.IsAllowed(cliBID.Fingerprint) {
		t.Fatalf("expected Host A to allow Host B client mTLS/status probe even when control denied")
	}
	if hostA.trusted.IsControlAllowed(cliBID.Fingerprint) || !hostA.trusted.IsControlDenied(cliBID.Fingerprint) {
		t.Fatalf("expected Host A to default-deny Host B control permission")
	}

	// Wait a short beat for Host A's updated sealed control status blob to reach server.
	time.Sleep(150 * time.Millisecond)

	// Target B probes Host A: MUST see Host A online with ControlDenied=true!
	probesBtoA := ProbeRemoteHosts(ctx, []HostProbeTarget{{
		ProfileID:        "prof-a",
		TransportMode:    "RELAY_ONLY",
		ServerAddr:       srv.Addr().String(),
		Room:             stB.PairedPeerHost.Room,
		Token:            stB.PairedPeerHost.Token,
		ServerToken:      stB.PairedPeerHost.ServerToken,
		PeerFingerprint:  stB.PairedPeerHost.HostFingerprint,
		IdentityDir:      idDirB,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
	}})
	if len(probesBtoA) != 1 || !probesBtoA[0].Online || !probesBtoA[0].ControlDenied {
		t.Fatalf("expected Host B probing Host A to show Online=true, ControlDenied=true, got %+v", probesBtoA)
	}

	// 2. QR re-pair with AllowPeerControlMe = true preserves/updates peer metadata cleanly.
	pairQRSt, err := hostB.StartPairing()
	if err != nil {
		t.Fatalf("hostB.StartPairing(QR): %v", err)
	}
	resOptInOn, err := PairHost(ctx, PairHostRequest{
		IdentityDir:        idDirA,
		DeviceName:         "Device-A-Renamed",
		DeviceType:         "pc",
		QRURI:              pairQRSt.URI,
		BindIP:             "127.0.0.1",
		LanDiscoveryPort:   lanPortB,
		InitiatorHost:      descA,
		AllowPeerControlMe: true,
		Timeout:            8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(QR bidirectional opt-in): %v", err)
	}
	if !resOptInOn.AllowPeerControlMe {
		t.Fatalf("expected AllowPeerControlMe=true in PairHostResult")
	}
	stB2 := hostB.PairingStatus()
	if !stB2.Consumed || !stB2.PairedPeerAllowControl || stB2.PairedPeerHost == nil {
		t.Fatalf("expected Host B PairingStatus to reflect PairedPeerAllowControl=true, got %+v", stB2)
	}

	// Host A toggles permission to true; probe from B flips ControlDenied back to false.
	if !hostA.SetClientControlAllowed(cliBID.Fingerprint, true) {
		t.Fatalf("hostA.SetClientControlAllowed(true) failed")
	}
	time.Sleep(150 * time.Millisecond)
	probesBtoA2 := ProbeRemoteHosts(ctx, []HostProbeTarget{{
		ProfileID:        "prof-a",
		TransportMode:    "RELAY_ONLY",
		ServerAddr:       srv.Addr().String(),
		Room:             stB2.PairedPeerHost.Room,
		Token:            stB2.PairedPeerHost.Token,
		ServerToken:      stB2.PairedPeerHost.ServerToken,
		PeerFingerprint:  stB2.PairedPeerHost.HostFingerprint,
		IdentityDir:      idDirB,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
	}})
	if len(probesBtoA2) != 1 || !probesBtoA2[0].Online || probesBtoA2[0].ControlDenied {
		t.Fatalf("expected Host B probing Host A after enabling control to show Online=true, ControlDenied=false, got %+v", probesBtoA2)
	}
}

func TestControlDeniedStaysOnlineEndsActiveAndRejectsWithoutEviction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "deny-srv-secret",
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
	hostDir := filepath.Join(tmpDir, "host")
	cli1Dir := filepath.Join(tmpDir, "cli1")
	cli2Dir := filepath.Join(tmpDir, "cli2")

	cli1ID, err := LoadOrCreateIdentity(filepath.Join(cli1Dir, "client_identity.json"), "Allowed-C1")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity 1: %v", err)
	}
	cli2ID, err := LoadOrCreateIdentity(filepath.Join(cli2Dir, "client_identity.json"), "Toggle-C2")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity 2: %v", err)
	}

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "deny-room",
		Token:               "deny-room-tok",
		ServerToken:         "deny-srv-secret",
		HostName:            "Guard-Host",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    streamerAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	hostSvc.trusted.PinOrUpdatePeer(cli1ID.Fingerprint, "Allowed-C1", "pc", "", true)
	hostSvc.trusted.PinOrUpdatePeer(cli2ID.Fingerprint, "Toggle-C2", "android", "", true)
	hostSvc.SyncTrustedClients()
	time.Sleep(150 * time.Millisecond)

	// 1. Client 2 opens an active stream session while allowed, then Host revokes C2 control permission.
	sess2Active, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "deny-room",
		Token:              "deny-room-tok",
		ServerToken:        "deny-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cli2Dir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		DeviceName:         "Toggle-C2",
		DeviceType:         "android",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient C2 active: %v", err)
	}
	stream2, err := sendStreamHelloAndWaitVideoInfo(t, sess2Active.LocalStreamPort())
	if err != nil {
		_ = sess2Active.Close()
		t.Fatalf("sendStreamHello C2: %v", err)
	}
	defer stream2.Close()

	// Wait briefly until C2 appears in Host active controllers.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(hostSvc.SnapshotControlStatus()) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(hostSvc.SnapshotControlStatus()) != 1 {
		_ = sess2Active.Close()
		t.Fatalf("expected C2 to be registered as active controller")
	}

	// Revoke control for C2: active control session must end with control_denied immediately!
	if !hostSvc.SetClientControlAllowed(cli2ID.Fingerprint, false) {
		_ = sess2Active.Close()
		t.Fatalf("SetClientControlAllowed(C2, false) failed")
	}
	deadlineEnd := time.Now().Add(3 * time.Second)
	var endReason string
	for time.Now().Before(deadlineEnd) {
		r, _ := sess2Active.SessionEnded()
		if r != "" {
			endReason = r
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = sess2Active.Close()
	if endReason != SessionEndedReasonControlDenied {
		t.Fatalf("expected C2 active session to end with %q, got %q", SessionEndedReasonControlDenied, endReason)
	}

	// 2. While C2 is denied, probing still shows Host Online=true with ControlDenied=true,
	// whereas C1 sees Online=true with ControlDenied=false.
	time.Sleep(150 * time.Millisecond)
	probes := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:        "c1",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             "deny-room",
			Token:            "deny-room-tok",
			ServerToken:      "deny-srv-secret",
			PeerFingerprint:  hostSvc.Fingerprint(),
			IdentityDir:      cli1Dir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		},
		{
			ProfileID:        "c2",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             "deny-room",
			Token:            "deny-room-tok",
			ServerToken:      "deny-srv-secret",
			PeerFingerprint:  hostSvc.Fingerprint(),
			IdentityDir:      cli2Dir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		},
	})
	if len(probes) != 2 {
		t.Fatalf("expected 2 probe results, got %d", len(probes))
	}
	if !probes[0].Online || probes[0].ControlDenied {
		t.Fatalf("expected C1 probe Online=true, ControlDenied=false, got %+v", probes[0])
	}
	if !probes[1].Online || !probes[1].ControlDenied {
		t.Fatalf("expected C2 probe Online=true, ControlDenied=true, got %+v", probes[1])
	}

	// 3. C1 establishes an active stream session. Then C2 attempts stream/RDP/file/kick while denied;
	// C2 must be rejected and C1's active stream session MUST NOT be evicted!
	sess1, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "deny-room",
		Token:              "deny-room-tok",
		ServerToken:        "deny-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cli1Dir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		DeviceName:         "Allowed-C1",
		DeviceType:         "pc",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient C1: %v", err)
	}
	defer sess1.Close()

	stream1, err := sendStreamHelloAndWaitVideoInfo(t, sess1.LocalStreamPort())
	if err != nil {
		t.Fatalf("sendStreamHello C1: %v", err)
	}
	defer stream1.Close()

	// KickRemoteSession from denied C2 must fail and leave C1 active.
	if _, kErr := KickRemoteSession(ctx, KickRemoteSessionRequest{
		ServerAddr:      srv.Addr().String(),
		Room:            "deny-room",
		Token:           "deny-room-tok",
		ServerToken:     "deny-srv-secret",
		PeerFingerprint: hostSvc.Fingerprint(),
		IdentityDir:     cli2Dir,
		BindIP:          "127.0.0.1",
	}); kErr == nil {
		t.Fatalf("expected KickRemoteSession from denied client C2 to fail")
	}

	// Attempting stream control from denied C2 must fail and record control_denied without kicking C1.
	sess2Denied, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "deny-room",
		Token:              "deny-room-tok",
		ServerToken:        "deny-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cli2Dir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		DeviceName:         "Toggle-C2",
		DeviceType:         "android",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err == nil {
		defer sess2Denied.Close()
		if sc, sErr := sendStreamHelloAndWaitVideoInfo(t, sess2Denied.LocalStreamPort()); sErr == nil {
			_ = sc.Close()
			t.Fatalf("expected C2 stream control while denied to fail")
		}
		// FileHub RPC while denied must fail too.
		if _, fErr := sess2Denied.FileHub().RemoteRoots(ctx); fErr == nil {
			t.Fatalf("expected C2 file hub while denied to fail")
		}
		// ForwardTCP (RDP) while denied must be rejected cleanly on first read/write.
		if rdpConn, dErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(sess2Denied.LocalPort())), 2*time.Second); dErr == nil {
			_, _ = rdpConn.Write([]byte("PING"))
			_ = rdpConn.SetReadDeadline(time.Now().Add(time.Second))
			var b [16]byte
			n, _ := rdpConn.Read(b[:])
			_ = rdpConn.Close()
			if n > 0 && string(b[:n]) == "PING" {
				t.Fatalf("expected denied C2 TCP/RDP proxy not to echo data")
			}
		}
	}

	// Verify C1 is STILL active and unharmed!
	r1, _ := sess1.SessionEnded()
	if r1 != "" {
		t.Fatalf("expected allowed C1 session to stay alive when denied C2 attempted takeover, got ended=%q", r1)
	}
	ctrls := hostSvc.SnapshotControlStatus()
	if len(ctrls) != 1 || !strings.HasPrefix(strings.ToLower(cli1ID.Fingerprint), ctrls[0].ClientFP) {
		t.Fatalf("expected C1 to remain sole active controller, got %+v", ctrls)
	}

	// 4. Re-allow C2: probe reflects ControlDenied=false and C2 can connect again.
	if !hostSvc.SetClientControlAllowed(cli2ID.Fingerprint, true) {
		t.Fatalf("SetClientControlAllowed(C2, true) failed")
	}
	time.Sleep(150 * time.Millisecond)
	probesAfter := ProbeRemoteHosts(ctx, []HostProbeTarget{{
		ProfileID:        "c2",
		TransportMode:    "RELAY_ONLY",
		ServerAddr:       srv.Addr().String(),
		Room:             "deny-room",
		Token:            "deny-room-tok",
		ServerToken:      "deny-srv-secret",
		PeerFingerprint:  hostSvc.Fingerprint(),
		IdentityDir:      cli2Dir,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
	}})
	if len(probesAfter) != 1 || !probesAfter[0].Online || probesAfter[0].ControlDenied {
		t.Fatalf("expected C2 probe after re-allow to show Online=true, ControlDenied=false, got %+v", probesAfter)
	}
}

func TestLegacyPairingCompatibilityAndNonStrictControlDeny(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "legacy-bi-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliDir := filepath.Join(tmpDir, "cli")

	// Intentionally leave StrictMTLS=false to verify non-strict hosts still enforce explicit ControlDenied=true.
	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "legacy-compat-room",
		Token:               "legacy-compat-tok",
		ServerToken:         "legacy-bi-secret",
		HostName:            "Legacy-Host",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          false,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	// Legacy one-way pairing without InitiatorHost works cleanly.
	pairSt, err := hostSvc.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	time.Sleep(120 * time.Millisecond)

	res, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      cliDir,
		DeviceName:       "Legacy-Viewer",
		PinCode:          pairSt.PinCode,
		ServerAddr:       srv.Addr().String(),
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		Timeout:          8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost legacy: %v", err)
	}
	st := hostSvc.PairingStatus()
	if !st.Consumed || st.PairedPeerHost != nil {
		t.Fatalf("expected legacy one-way pair to have PairedPeerHost=nil, got %+v", st)
	}

	// PinOrUpdatePeer on re-pair preserves explicit ControlDenied when already denied, and upgrades PeerHostFingerprint.
	if !hostSvc.SetClientControlAllowed(res.LocalFP, false) {
		t.Fatalf("SetClientControlAllowed(false) failed")
	}
	if hostSvc.isControlAllowedForPeer(res.LocalFP) {
		t.Fatalf("expected non-strict host to deny control when ControlDenied=true")
	}
	fakePeerHostFP := strings.Repeat("E", 64)
	hostSvc.trusted.PinOrUpdatePeer(res.LocalFP, "Upgraded-Viewer", "pc", fakePeerHostFP, false)
	rec, ok := hostSvc.trusted.DynamicRecords()[res.LocalFP]
	if !ok || rec.Name != "Upgraded-Viewer" || rec.PeerHostFingerprint != fakePeerHostFP {
		t.Fatalf("expected PinOrUpdatePeer to update name & peerHostFingerprint, got %+v", rec)
	}
}

type statusPipeRedactionTestHandler struct {
	syncCalledWith string
	cfg            ServiceConfig
	pairing        *PairingStatusReply
}

func (s *statusPipeRedactionTestHandler) HandleControlPipeRequest(req PipeRequest) PipeResponse {
	switch req.Action {
	case PipeActionGetStatus:
		return PipeResponse{
			OK: true,
			Status: &PipeStatusReply{
				PipeReachable: true,
				Config:        s.cfg,
				Pairing:       s.pairing,
			},
		}
	case PipeActionGetPairing:
		return PipeResponse{
			OK:      true,
			Pairing: s.pairing,
		}
	case PipeActionSyncLocalClientFP:
		s.syncCalledWith = NormalizeFingerprint(req.ClientFingerprint)
		s.cfg.LocalClientFingerprint = s.syncCalledWith
		return PipeResponse{
			OK: true,
			Status: &PipeStatusReply{
				PipeReachable: true,
				Config:        s.cfg,
			},
		}
	default:
		return PipeResponse{OK: true}
	}
}

func TestRedactedStatusPipePreservesPairedPeerHostAndAllowsClientFPSync(t *testing.T) {
	peerHostFP := strings.Repeat("F", 64)
	peerCliFP := strings.Repeat("C", 64)
	localCliFP := strings.Repeat("A", 64)
	inner := &statusPipeRedactionTestHandler{
		cfg: ServiceConfig{
			Room:        "hk-win-room",
			Token:       "local-host-secret-token",
			ServerToken: "local-srv-secret-token",
			RelayServers: []RelayServerEntry{
				{Name: "Relay1", Addr: "203.0.113.10:34880", Token: "relay-secret-1"},
			},
		},
		pairing: &PairingStatusReply{
			Active:           false,
			Consumed:         true,
			PinCode:          "ABCD1234",
			FormattedPinCode: "ABCD-1234",
			URI:              "ldq://pair?v=2&secret=should-redact",
			PairedPeerHost: &PeerHostDescriptor{
				HostName:        "HUAWEI",
				HostFingerprint: peerHostFP,
				HostOS:          "windows",
				ServerAddr:      "203.0.113.20:34880",
				RelayServers: []RelayServerEntry{
					{Name: "PeerRelay", Addr: "203.0.113.20:34880", Token: "peer-relay-token"},
				},
				Room:        "huawei-room",
				Token:       "peer-host-room-token",
				ServerToken: "peer-srv-token",
			},
			PairedPeerClientFP:     peerCliFP,
			PairedPeerAllowControl: false,
		},
	}
	redacted := NewRedactedStatusPipeHandler(inner)

	stResp := redacted.HandleControlPipeRequest(PipeRequest{Action: PipeActionGetStatus})
	if !stResp.OK || stResp.Status == nil {
		t.Fatalf("GetStatus failed: %+v", stResp)
	}
	if !stResp.Status.SecretsRedacted || stResp.Status.Config.Token != "" || stResp.Status.Config.ServerToken != "" {
		t.Fatalf("expected local service secrets redacted, got %+v", stResp.Status.Config)
	}
	if len(stResp.Status.Config.RelayServers) != 1 || stResp.Status.Config.RelayServers[0].Token != "" || !stResp.Status.Config.RelayServers[0].TokenConfigured {
		t.Fatalf("expected local relay token redacted with TokenConfigured=true, got %+v", stResp.Status.Config.RelayServers)
	}
	if stResp.Status.Pairing == nil || stResp.Status.Pairing.PinCode != "" || stResp.Status.Pairing.URI != "" {
		t.Fatalf("expected active PinCode/URI redacted, got %+v", stResp.Status.Pairing)
	}
	if stResp.Status.Pairing.PairedPeerHost == nil ||
		stResp.Status.Pairing.PairedPeerHost.Token != "peer-host-room-token" ||
		stResp.Status.Pairing.PairedPeerHost.ServerToken != "peer-srv-token" ||
		len(stResp.Status.Pairing.PairedPeerHost.RelayServers) != 1 ||
		stResp.Status.Pairing.PairedPeerHost.RelayServers[0].Token != "peer-relay-token" {
		t.Fatalf("expected PairedPeerHost tokens preserved for non-admin bidirectional onboarding, got %+v", stResp.Status.Pairing.PairedPeerHost)
	}

	pResp := redacted.HandleControlPipeRequest(PipeRequest{Action: PipeActionGetPairing})
	if !pResp.OK || pResp.Pairing == nil || pResp.Pairing.PairedPeerHost == nil || pResp.Pairing.PairedPeerHost.Token != "peer-host-room-token" {
		t.Fatalf("expected GetPairing to preserve PairedPeerHost.Token, got %+v", pResp.Pairing)
	}

	syncResp := redacted.HandleControlPipeRequest(PipeRequest{
		Action:            PipeActionSyncLocalClientFP,
		ClientFingerprint: localCliFP,
	})
	if !syncResp.OK || syncResp.Status == nil || inner.syncCalledWith != localCliFP {
		t.Fatalf("expected SyncLocalClientFP allowed on status pipe, got %+v syncCalledWith=%q", syncResp, inner.syncCalledWith)
	}
	if !syncResp.Status.SecretsRedacted || syncResp.Status.Config.Token != "" {
		t.Fatalf("expected SyncLocalClientFP status reply still redacted, got %+v", syncResp.Status)
	}
	if blocked := redacted.HandleControlPipeRequest(PipeRequest{Action: PipeActionStartPairing}); blocked.OK {
		t.Fatalf("expected StartPairing rejected on redacted status pipe")
	}
}

func TestIdleAccessPermissionHierarchyAndHostEnforcement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "idle-perm-srv",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliDir := filepath.Join(tmpDir, "cli")

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "idle-perm-room",
		Token:               "idle-perm-tok",
		ServerToken:         "idle-perm-srv",
		HostName:            "IdlePerm-Host",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "idle-cli")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(cli): %v", err)
	}

	// 1. Trust store hierarchy: disabling control closes idle access too; enabling idle access while control disabled fails.
	hostSvc.trusted.PinOrUpdatePeer(cliID.Fingerprint, "Peer-Client", "tablet", "", true)
	if !hostSvc.trusted.IsControlAllowed(cliID.Fingerprint) || !hostSvc.trusted.IsIdleAccessAllowed(cliID.Fingerprint) {
		t.Fatalf("expected peer allowed with control + idle access initially")
	}
	if !hostSvc.SetClientControlAllowed(cliID.Fingerprint, false) {
		t.Fatalf("SetClientControlAllowed(false) failed")
	}
	if hostSvc.trusted.IsIdleAccessAllowed(cliID.Fingerprint) || !hostSvc.trusted.IsIdleAccessDenied(cliID.Fingerprint) {
		t.Fatalf("expected idle access closed when control disabled")
	}
	if hostSvc.SetClientIdleAccessAllowed(cliID.Fingerprint, true) {
		t.Fatalf("expected SetClientIdleAccessAllowed(true) rejected while control disabled")
	}
	if !hostSvc.SetClientControlAllowed(cliID.Fingerprint, true) {
		t.Fatalf("SetClientControlAllowed(true) failed")
	}
	// Turning control back on keeps idle access closed until explicitly enabled.
	if !hostSvc.trusted.IsIdleAccessDenied(cliID.Fingerprint) {
		t.Fatalf("expected idle access to stay closed when control re-enabled")
	}
	hostSvc.SyncTrustedClients()
	time.Sleep(150 * time.Millisecond)

	// 2. Probe sees ControlDenied=false and IdleAccessDenied=true.
	probes := ProbeRemoteHosts(ctx, []HostProbeTarget{{
		ProfileID:        "idle-check",
		TransportMode:    "RELAY_ONLY",
		ServerAddr:       srv.Addr().String(),
		Room:             "idle-perm-room",
		Token:            "idle-perm-tok",
		ServerToken:      "idle-perm-srv",
		PeerFingerprint:  hostSvc.Fingerprint(),
		IdentityDir:      cliDir,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
	}})
	if len(probes) != 1 || !probes[0].Online || probes[0].ControlDenied || !probes[0].IdleAccessDenied {
		t.Fatalf("expected probe Online=true, ControlDenied=false, IdleAccessDenied=true, got %+v", probes)
	}

	// 3. Standalone connection (no active remote control): file control is rejected with ErrFilePermissionDenied.
	standaloneSess, err := StartClient(ctx, ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "idle-perm-room",
		Token:       "idle-perm-tok",
		ServerToken: "idle-perm-srv",
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: cliDir,
	})
	if err != nil {
		t.Fatalf("StartClient standalone: %v", err)
	}
	if _, fErr := CallFileControlRPCOnConn(ctx, standaloneSess.QUICConn(), fileCtrlRequest{Op: "roots"}); !IsFilePermissionDenied(fErr) {
		t.Fatalf("expected standalone file roots denied with ErrFilePermissionDenied, got %v", fErr)
	}
	_ = standaloneSess.Close()

	// 4. Remote control connection (open RDP TCP stream so client is actively controlling host):
	//    while controlling, BOTH file roots AND reverse port forwarding succeed!
	revPort := reserveFreeTCPPort(t)
	if _, reserved := isHostReservedReversePort(revPort); reserved {
		revPort = reserveFreeTCPPort(t)
	}
	_, echoPortStr, _ := net.SplitHostPort(echoAddr)
	echoPort, _ := strconv.Atoi(echoPortStr)
	fwdHub := NewPortForwardHub([]PortForwardRule{
		{ID: "rev-idle-check", Direction: PortForwardReverse, Enabled: true, LocalPort: echoPort, RemotePort: revPort},
	})
	defer fwdHub.Close()

	rcSess, err := StartClient(ctx, ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "idle-perm-room",
		Token:       "idle-perm-tok",
		ServerToken: "idle-perm-srv",
		Mode:        ModeP2P,
		BindIP:      "127.0.0.1",
		IdentityDir: cliDir,
		ForwardHub:  fwdHub,
	})
	if err != nil {
		t.Fatalf("StartClient rc: %v", err)
	}
	defer rcSess.Close()

	// Open active RDP control stream so HostService registers remote control session.
	rdpConn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(rcSess.LocalPort()), 3*time.Second)
	if err != nil {
		t.Fatalf("dial rc proxy: %v", err)
	}
	defer rdpConn.Close()
	_, _ = rdpConn.Write([]byte("hello"))
	var rdpEcho [5]byte
	if _, err := io.ReadFull(rdpConn, rdpEcho[:]); err != nil {
		t.Fatalf("read rc echo: %v", err)
	}

	if _, fErr := CallFileControlRPCOnConn(ctx, rcSess.QUICConn(), fileCtrlRequest{Op: "roots"}); fErr != nil {
		t.Fatalf("expected file roots allowed during active remote control, got %v", fErr)
	}
	revDeadline := time.Now().Add(4 * time.Second)
	var revActive bool
	for time.Now().Before(revDeadline) {
		for _, st := range fwdHub.Statuses() {
			if st.RuleID == "rev-idle-check" && st.Active {
				revActive = true
				break
			}
		}
		if revActive {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !revActive {
		t.Fatalf("expected reverse port forward active while controlling host, statuses=%+v", fwdHub.Statuses())
	}

	// 5. Stop RC while idle access is still denied -> standalone tunnel is terminated with IdleAccessDenied.
	standaloneWhileRC, err := StartClient(ctx, ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "idle-perm-room",
		Token:       "idle-perm-tok",
		ServerToken: "idle-perm-srv",
		Mode:        ModeP2P,
		BindIP:      "127.0.0.1",
		IdentityDir: cliDir,
	})
	if err != nil {
		t.Fatalf("StartClient standaloneWhileRC: %v", err)
	}
	defer standaloneWhileRC.Close()

	_ = rdpConn.Close()
	_ = rcSess.Close()

	idleEndDeadline := time.Now().Add(3 * time.Second)
	var endReason string
	for time.Now().Before(idleEndDeadline) {
		endReason, _ = standaloneWhileRC.SessionEnded()
		if endReason != "" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if endReason != SessionEndedReasonIdleAccessDenied {
		t.Fatalf("expected standalone tunnel to end with %q after RC stops, got %q", SessionEndedReasonIdleAccessDenied, endReason)
	}

	// 6. Re-enable idle access -> probe clears IdleAccessDenied.
	if !hostSvc.SetClientIdleAccessAllowed(cliID.Fingerprint, true) {
		t.Fatalf("SetClientIdleAccessAllowed(true) failed")
	}
	probeDeadline := time.Now().Add(3 * time.Second)
	var probesAfter []HostProbeResult
	for time.Now().Before(probeDeadline) {
		probesAfter = ProbeRemoteHosts(ctx, []HostProbeTarget{{
			ProfileID:        "idle-check",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             "idle-perm-room",
			Token:            "idle-perm-tok",
			ServerToken:      "idle-perm-srv",
			PeerFingerprint:  hostSvc.Fingerprint(),
			IdentityDir:      cliDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		}})
		if len(probesAfter) == 1 && probesAfter[0].Online && !probesAfter[0].ControlDenied && !probesAfter[0].IdleAccessDenied {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if len(probesAfter) != 1 || !probesAfter[0].Online || probesAfter[0].ControlDenied || probesAfter[0].IdleAccessDenied {
		t.Fatalf("expected probe IdleAccessDenied=false after enabling, got %+v", probesAfter)
	}
}
