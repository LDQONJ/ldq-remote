package tunnel

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestControlStatusPrivacyPaddingAndAuth(t *testing.T) {
	room := "room-privacy"
	hostFP := strings.Repeat("AB", 32)
	roomToken := "super-secret-room-token"

	blob0 := SealHostControlStatusWithMeta(room, hostFP, roomToken, 1, "darwin", nil)
	if blob0 == "" {
		t.Fatalf("expected non-empty sealed status blob even with 0 controllers")
	}

	ctrl1 := []RemoteControllerInfo{
		{
			SessionID:   "s1-abcd",
			ClientFP:    strings.Repeat("12", 8),
			DeviceName:  "MacBook-Pro",
			DeviceType:  "pc",
			HostOS:      "darwin",
			Protocol:    "stream",
			StartedAtMs: 1733180000000,
		},
	}
	blob1 := SealHostControlStatusWithMeta(room, hostFP, roomToken, 2, "darwin", ctrl1)
	if blob1 == "" {
		t.Fatalf("expected non-empty sealed status blob for 1 controller")
	}
	// Fixed 128B+ bucket padding hides idle vs 1-controller difference from public relays.
	if len(blob0) != len(blob1) {
		t.Fatalf("expected equal ciphertext lengths for 0 vs 1 controller (padding leak!), got %d vs %d", len(blob0), len(blob1))
	}

	if SealHostControlStatus(room, hostFP, "", 1, ctrl1) != "" {
		t.Fatalf("must refuse sealing without room token (no plaintext fallback)")
	}
	if strings.Contains(blob1, "MacBook") || strings.Contains(blob1, "stream") {
		t.Fatalf("ciphertext leaked plaintext substrings")
	}

	if _, _, ok := OpenHostControlStatus(room, hostFP, "wrong-token", blob1); ok {
		t.Fatalf("expected wrong token to fail decryption")
	}
	if _, _, ok := OpenHostControlStatus(room, strings.Repeat("CD", 32), roomToken, blob1); ok {
		t.Fatalf("expected wrong host fingerprint AAD to fail decryption")
	}
	if _, _, ok := OpenHostControlStatus("other-room", hostFP, roomToken, blob1); ok {
		t.Fatalf("expected wrong room AAD to fail decryption")
	}
	// Flip a full 6-bit symbol in the ciphertext/tag body (the last base64 char carries 2 unused padding bits for 284B wire).
	tamperIdx := len(blob1) - 2
	tamperCh := byte('A')
	if blob1[tamperIdx] == 'A' {
		tamperCh = 'B'
	}
	tampered := blob1[:tamperIdx] + string([]byte{tamperCh}) + blob1[tamperIdx+1:]
	if _, _, ok := OpenHostControlStatus(room, hostFP, roomToken, tampered); ok {
		t.Fatalf("expected tampered ciphertext to fail AEAD auth")
	}

	gen0, metaOS0, out0, ok0 := OpenHostControlStatusWithMeta(room, hostFP, roomToken, blob0)
	if !ok0 || gen0 != 1 || metaOS0 != "darwin" || len(out0) != 0 {
		t.Fatalf("unexpected open result for 0 controllers: ok=%v gen=%d os=%q out=%+v", ok0, gen0, metaOS0, out0)
	}
	gen1, metaOS1, out1, ok1 := OpenHostControlStatusWithMeta(room, hostFP, roomToken, blob1)
	if !ok1 || gen1 != 2 || metaOS1 != "darwin" || len(out1) != 1 {
		t.Fatalf("unexpected open result for 1 controller: ok=%v gen=%d os=%q out=%+v", ok1, gen1, metaOS1, out1)
	}
	if out1[0].DeviceName != "MacBook-Pro" || out1[0].Protocol != "stream" || out1[0].SessionID != "s1-abcd" || out1[0].HostOS != "darwin" {
		t.Fatalf("decoded controller mismatch: %+v", out1[0])
	}

	blobUpd := SealHostControlStatusFull(room, hostFP, roomToken, 3, "darwin", true, nil)
	if blobUpd == "" {
		t.Fatalf("expected non-empty sealed updating status blob")
	}
	if len(blobUpd) != len(blob0) {
		t.Fatalf("expected equal ciphertext length when updating=true, got %d vs %d", len(blobUpd), len(blob0))
	}
	genU, metaOSU, updatingU, outU, okU := OpenHostControlStatusFull(room, hostFP, roomToken, blobUpd)
	if !okU || genU != 3 || metaOSU != "darwin" || !updatingU || len(outU) != 0 {
		t.Fatalf("unexpected open result for updating=true: ok=%v gen=%d os=%q updating=%v out=%+v", okU, genU, metaOSU, updatingU, outU)
	}

	encCaps := VideoEncoderCapabilities{
		Supported:    true,
		Detected:     true,
		CPUAvailable: true,
		HardwareEncoders: []HardwareEncoderInfo{
			{ID: "gpu:nvidia", Vendor: "nvidia", AdapterName: "NVIDIA GeForce GTX 1070", SupportsHEVC: true, SupportsH264: true},
			{ID: "gpu:intel", Vendor: "intel", AdapterName: "Intel(R) HD Graphics 630", SupportsHEVC: true, SupportsH264: true},
		},
	}
	blobEnc := SealHostControlStatusFullWithEncoders(room, hostFP, roomToken, 4, "windows", false, 1920, 1080, ctrl1, nil, nil, nil, encCaps)
	if blobEnc == "" {
		t.Fatalf("expected non-empty encoder capabilities control status blob")
	}
	genE, metaOSE, _, swE, shE, _, _, _, _, decEnc, okE := OpenHostControlStatusFullWithEncoders(room, hostFP, roomToken, blobEnc)
	if !okE || genE != 4 || metaOSE != "windows" || swE != 1920 || shE != 1080 || !decEnc.Detected || !decEnc.Supported || len(decEnc.HardwareEncoders) != 2 {
		t.Fatalf("unexpected encoder blob decode: ok=%v gen=%d os=%q sw=%d sh=%d enc=%+v", okE, genE, metaOSE, swE, shE, decEnc)
	}
	if decEnc.HardwareEncoders[0].ID != "gpu:nvidia" || decEnc.HardwareEncoders[0].AdapterName != "NVIDIA GeForce GTX 1070" {
		t.Fatalf("unexpected first decoded hardware encoder: %+v", decEnc.HardwareEncoders[0])
	}
}

func TestRelayMuxMultiClientConcurrent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliADir := filepath.Join(tmpDir, "cliA")
	cliBDir := filepath.Join(tmpDir, "cliB")

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "mux-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	cliAID, err := LoadOrCreateIdentity(filepath.Join(cliADir, "client_identity.json"), "mux-cli-a")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity A: %v", err)
	}
	cliBID, err := LoadOrCreateIdentity(filepath.Join(cliBDir, "client_identity.json"), "mux-cli-b")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity B: %v", err)
	}

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "mux-room",
		Token:               "mux-room-tok",
		ServerToken:         "mux-srv-secret",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliAID.Fingerprint, cliBID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	sessA, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "mux-room",
		Token:              "mux-room-tok",
		ServerToken:        "mux-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliADir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		DeviceName:         "Galaxy Tab S8+",
		DeviceType:         "android",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient A: %v", err)
	}
	defer sessA.Close()

	// Connect Client A's RDP-style proxy first so it holds a live relay control session.
	connA, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(sessA.LocalPort())), 3*time.Second)
	if err != nil {
		t.Fatalf("dial sessA LocalPort: %v", err)
	}
	defer connA.Close()
	if _, err := connA.Write([]byte("PING-A-1")); err != nil {
		t.Fatalf("write connA: %v", err)
	}
	bufA := make([]byte, 8)
	if _, err := io.ReadFull(connA, bufA); err != nil || string(bufA) != "PING-A-1" {
		t.Fatalf("expected echo PING-A-1, got %q err=%v", string(bufA), err)
	}

	// While Client A is actively controlling over relay, Client B connects concurrently over the same
	// relay for standalone file transfer / wallpaper fetch (no streamTypeTCP/streamTypeStreamCtrl opened).
	sessB, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "mux-room",
		Token:              "mux-room-tok",
		ServerToken:        "mux-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliBDir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		DeviceName:         "Standalone Files Phone",
		DeviceType:         "android",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient B: %v", err)
	}
	defer sessB.Close()

	// Both Client B file RPC AND Client A's existing relayed TCP session must stay alive concurrently!
	roots, rErr := sessB.FileHub().RemoteRoots(ctx)
	if rErr != nil || len(roots.Roots) == 0 {
		t.Fatalf("expected Client B RemoteRoots to succeed concurrently over relay, got roots=%+v err=%v", roots, rErr)
	}
	if _, err := connA.Write([]byte("PING-A-2")); err != nil {
		t.Fatalf("write connA after Client B joined relay: %v", err)
	}
	if _, err := io.ReadFull(connA, bufA); err != nil || string(bufA) != "PING-A-2" {
		t.Fatalf("expected Client A relay session to remain uninterrupted after Client B joined, got %q err=%v", string(bufA), err)
	}

	// Probe from Client B must decrypt Host's active controller list showing Client A.
	probeRes := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:        "p1",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             "mux-room",
			Token:            "mux-room-tok",
			ServerToken:      "mux-srv-secret",
			PeerFingerprint:  hostSvc.Fingerprint(),
			IdentityDir:      cliBDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		},
	})
	if len(probeRes) != 1 || !probeRes[0].Online {
		t.Fatalf("expected probe online, got %+v", probeRes)
	}
	if len(probeRes[0].ActiveControllers) != 1 || probeRes[0].ActiveControllers[0].DeviceName != "Galaxy Tab S8+" {
		t.Fatalf("expected probed ActiveControllers=[Galaxy Tab S8+], got %+v", probeRes[0].ActiveControllers)
	}
}

func startMockStreamerTCPServer(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock streamer: %v", err)
	}
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				for {
					msgType, _, rErr := readFramedPacket(conn)
					if rErr != nil {
						return
					}
					if msgType == streamMsgHello {
						// Minimal 14-byte MSG_VIDEO_INFO (0x02) payload matching DirectStreamProtocol.parseVideoInfo.
						var info [14]byte
						binary.BigEndian.PutUint16(info[0:2], 1920)
						binary.BigEndian.PutUint16(info[2:4], 1080)
						binary.BigEndian.PutUint16(info[4:6], 1920)
						binary.BigEndian.PutUint16(info[6:8], 1080)
						binary.BigEndian.PutUint16(info[8:10], 60)
						_ = writeFramedPacket(conn, 0x02, info[:])
					}
				}
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func sendStreamHelloAndWaitVideoInfo(t *testing.T, port int) (net.Conn, error) {
	t.Helper()
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(port)), 3*time.Second)
	if err != nil {
		return nil, err
	}
	var hello [12]byte
	binary.BigEndian.PutUint16(hello[0:2], 1920)
	binary.BigEndian.PutUint16(hello[2:4], 1080)
	hello[4] = 60
	hello[5] = 10
	hello[6] = 0 // non-extend remote control
	if wErr := writeFramedPacket(c, streamMsgHello, hello[:]); wErr != nil {
		_ = c.Close()
		return nil, wErr
	}
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	msgType, _, rErr := readFramedPacket(c)
	_ = c.SetReadDeadline(time.Time{})
	if rErr != nil {
		_ = c.Close()
		return nil, rErr
	}
	if msgType != 0x02 {
		_ = c.Close()
		return nil, errors.New("unexpected first streamer message")
	}
	return c, nil
}

func TestSessionTakeoverAndSameDeviceReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliADir := filepath.Join(tmpDir, "cliA")
	cliBDir := filepath.Join(tmpDir, "cliB")

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "take-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	cliAID, err := LoadOrCreateIdentity(filepath.Join(cliADir, "client_identity.json"), "take-cli-a")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity A: %v", err)
	}
	cliBID, err := LoadOrCreateIdentity(filepath.Join(cliBDir, "client_identity.json"), "take-cli-b")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity B: %v", err)
	}

	streamerAddr, stopStreamer := startMockStreamerTCPServer(t)
	defer stopStreamer()
	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "take-room",
		Token:               "take-room-tok",
		ServerToken:         "take-srv-secret",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    streamerAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliAID.Fingerprint, cliBID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	sessA1, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "take-room",
		Token:              "take-room-tok",
		ServerToken:        "take-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliADir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		DeviceName:         "Galaxy Tab S8+",
		DeviceType:         "android",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient A1: %v", err)
	}
	defer sessA1.Close()

	streamA1, err := sendStreamHelloAndWaitVideoInfo(t, sessA1.LocalStreamPort())
	if err != nil {
		t.Fatalf("sendStreamHello A1: %v", err)
	}
	defer streamA1.Close()

	// Same-device reconnect (same cliADir fingerprint) must silently replace without TAKEN_OVER.
	sessA2, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "take-room",
		Token:              "take-room-tok",
		ServerToken:        "take-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliADir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		DeviceName:         "Galaxy Tab S8+",
		DeviceType:         "android",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient A2: %v", err)
	}
	defer sessA2.Close()

	streamA2, err := sendStreamHelloAndWaitVideoInfo(t, sessA2.LocalStreamPort())
	if err != nil {
		t.Fatalf("sendStreamHello A2: %v", err)
	}
	defer streamA2.Close()

	_ = streamA1.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		mt, _, rErr := readFramedPacket(streamA1)
		if rErr != nil {
			break
		}
		if mt == streamMsgSessionEnded {
			t.Fatalf("same-device reconnect must NOT emit streamMsgSessionEnded")
		}
	}
	if reasonA1, _ := sessA1.SessionEnded(); reasonA1 != "" {
		t.Fatalf("same-device reconnect must NOT mark sessionEnded, got %q", reasonA1)
	}
	sessA1.Close()

	// Now Client B (different device) connects and takes over DirectStream over relay!
	sessB, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "take-room",
		Token:              "take-room-tok",
		ServerToken:        "take-srv-secret",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        cliBDir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		DeviceName:         "Pixel 9 Pro",
		DeviceType:         "android",
		PunchTimeout:       600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartClient B: %v", err)
	}
	defer sessB.Close()

	streamB, err := sendStreamHelloAndWaitVideoInfo(t, sessB.LocalStreamPort())
	if err != nil {
		t.Fatalf("sendStreamHello B: %v", err)
	}
	defer streamB.Close()

	var gotStreamEnd bool
	var gotEndReason, gotEndBy string
	_ = streamA2.SetReadDeadline(time.Now().Add(4 * time.Second))
	for {
		mt, pl, rErr := readFramedPacket(streamA2)
		if rErr != nil {
			break
		}
		if mt == streamMsgSessionEnded {
			gotEndReason, gotEndBy = decodeSessionEndedPayload(pl)
			gotStreamEnd = true
			break
		}
	}
	if !gotStreamEnd || gotEndReason != SessionEndedReasonTakenOver || gotEndBy != "Pixel 9 Pro" {
		t.Fatalf("expected A2 stream to receive TAKEN_OVER by 'Pixel 9 Pro', got seen=%v reason=%q by=%q", gotStreamEnd, gotEndReason, gotEndBy)
	}

	deadline := time.Now().Add(3 * time.Second)
	var stReason, stBy string
	for time.Now().Before(deadline) {
		st := sessA2.Status()
		if st.SessionEndedReason != "" {
			stReason = st.SessionEndedReason
			stBy = st.SessionEndedBy
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if stReason != SessionEndedReasonTakenOver || stBy != "Pixel 9 Pro" {
		t.Fatalf("expected sessA2 status TAKEN_OVER by 'Pixel 9 Pro', got reason=%q by=%q", stReason, stBy)
	}

	snap := hostSvc.SnapshotControlStatus()
	if len(snap) != 1 || snap[0].DeviceName != "Pixel 9 Pro" {
		t.Fatalf("expected Host SnapshotControlStatus=[Pixel 9 Pro], got %+v", snap)
	}
}

func TestSessionKickStrictSecurityAndRelayAndLan(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	hostDir := filepath.Join(tmpDir, "host")
	cliADir := filepath.Join(tmpDir, "cliA")
	cliBDir := filepath.Join(tmpDir, "cliB")
	rogueDir := filepath.Join(tmpDir, "rogue")

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "kick-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	cliAID, err := LoadOrCreateIdentity(filepath.Join(cliADir, "client_identity.json"), "kick-cli-a")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity A: %v", err)
	}
	cliBID, err := LoadOrCreateIdentity(filepath.Join(cliBDir, "client_identity.json"), "kick-cli-b")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity B: %v", err)
	}
	if _, err := LoadOrCreateIdentity(filepath.Join(rogueDir, "client_identity.json"), "rogue"); err != nil {
		t.Fatalf("LoadOrCreateIdentity Rogue: %v", err)
	}

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "kick-room",
		Token:               "kick-room-tok",
		ServerToken:         "kick-srv-secret",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		AllowClients:        []string{cliAID.Fingerprint, cliBID.Fingerprint},
		StrictMTLS:          true,
		LanPairPort:         -2, // ephemeral loopback LAN port
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(180 * time.Millisecond)

	startControlledA := func() (*ClientSession, net.Conn) {
		sessA, sErr := StartClient(ctx, ClientConfig{
			ServerAddr:         srv.Addr().String(),
			Room:               "kick-room",
			Token:              "kick-room-tok",
			ServerToken:        "kick-srv-secret",
			Mode:               ModeRelay,
			AllowRelayFallback: true,
			BindIP:             "127.0.0.1",
			IdentityDir:        cliADir,
			PeerFingerprint:    hostSvc.Fingerprint(),
			DeviceName:         "Desktop A",
			DeviceType:         "pc",
			PunchTimeout:       600 * time.Millisecond,
		})
		if sErr != nil {
			t.Fatalf("StartClient A: %v", sErr)
		}
		connA, cErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(sessA.LocalPort())), 3*time.Second)
		if cErr != nil {
			t.Fatalf("dial A tcp: %v", cErr)
		}
		if _, wErr := connA.Write([]byte("HELLO")); wErr != nil {
			t.Fatalf("write A tcp: %v", wErr)
		}
		var b [5]byte
		if _, rErr := io.ReadFull(connA, b[:]); rErr != nil {
			t.Fatalf("read A tcp: %v", rErr)
		}
		return sessA, connA
	}

	sessA, connA := startControlledA()
	defer sessA.Close()
	defer connA.Close()

	// 1. Rogue untrusted device MUST be rejected even while StartPairing() window is active!
	if _, pErr := hostSvc.StartPairing(); pErr != nil {
		t.Fatalf("StartPairing: %v", pErr)
	}
	rogueCtx, rogueCancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	_, rogueErr := KickRemoteSession(rogueCtx, KickRemoteSessionRequest{
		ServerAddr:       srv.Addr().String(),
		Room:             "kick-room",
		Token:            "kick-room-tok",
		ServerToken:      "kick-srv-secret",
		PeerFingerprint:  hostSvc.Fingerprint(),
		IdentityDir:      rogueDir,
		SessionID:        "*",
		DeviceName:       "Rogue Device",
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
	})
	rogueCancel()
	if rogueErr == nil {
		t.Fatalf("expected untrusted rogue device to be denied even during open pairing window")
	}
	hostSvc.CancelPairing()

	// 2. Wrong room token must fail (silent drop / timeout) without disturbing Client A.
	badTokCtx, badTokCancel := context.WithTimeout(ctx, 900*time.Millisecond)
	_, badTokErr := KickRemoteSession(badTokCtx, KickRemoteSessionRequest{
		ServerAddr:       srv.Addr().String(),
		Room:             "kick-room",
		Token:            "wrong-room-tok",
		ServerToken:      "kick-srv-secret",
		PeerFingerprint:  hostSvc.Fingerprint(),
		IdentityDir:      cliBDir,
		SessionID:        "*",
		DeviceName:       "Bad Token",
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
	})
	badTokCancel()
	if badTokErr == nil {
		t.Fatalf("expected wrong token kick request to fail")
	}
	if !sessA.Status().Connected {
		t.Fatalf("expected Client A to remain connected after invalid kick attempts")
	}

	// 3. Trusted Client B kicks specific SessionID over Relay.
	snap := hostSvc.SnapshotControlStatus()
	if len(snap) != 1 {
		t.Fatalf("expected 1 active controller before kick, got %+v", snap)
	}
	resRelay, kErr := KickRemoteSession(ctx, KickRemoteSessionRequest{
		ServerAddr:       srv.Addr().String(),
		Room:             "kick-room",
		Token:            "kick-room-tok",
		ServerToken:      "kick-srv-secret",
		PeerFingerprint:  hostSvc.Fingerprint(),
		IdentityDir:      cliBDir,
		SessionID:        snap[0].SessionID,
		DeviceName:       "Admin Phone",
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
	})
	if kErr != nil {
		t.Fatalf("KickRemoteSession over relay: %v", kErr)
	}
	if resRelay.KickedCount != 1 || len(resRelay.Controllers) != 0 {
		t.Fatalf("unexpected relay kick result: %+v", resRelay)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r, b := sessA.SessionEnded(); r == SessionEndedReasonKicked && b == "Admin Phone" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if r, b := sessA.SessionEnded(); r != SessionEndedReasonKicked || b != "Admin Phone" {
		t.Fatalf("expected sessA kicked by 'Admin Phone', got reason=%q by=%q", r, b)
	}
	_ = connA.Close()
	sessA.Close()

	// 4. Trusted Client B kicks all ("*") directly over LAN without any relay server.
	sessA2, connA2 := startControlledA()
	defer sessA2.Close()
	defer connA2.Close()

	resLan, lErr := KickRemoteSession(ctx, KickRemoteSessionRequest{
		Room:             "kick-room",
		Token:            "kick-room-tok",
		PeerFingerprint:  hostSvc.Fingerprint(),
		IdentityDir:      cliBDir,
		SessionID:        "*",
		DeviceName:       "LAN Controller",
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: hostSvc.BoundLanPairPort(),
	})
	if lErr != nil {
		t.Fatalf("KickRemoteSession over LAN: %v", lErr)
	}
	if resLan.KickedCount != 1 || len(resLan.Controllers) != 0 {
		t.Fatalf("unexpected LAN kick result: %+v", resLan)
	}
	var unused bytes.Buffer
	_ = unused
}

func TestHostServicePipeKickControllerAndStatusSnapshot(t *testing.T) {
	fpA := strings.Repeat("1", 64)
	fpB := strings.Repeat("2", 64)
	hostSvc := &HostService{
		ctrlSessions:   make(map[string]*hostControlSession),
		regNotifyCh:    make(chan struct{}, 1),
		clientMetaByFP: map[string]hostClientMeta{
			fpA: {DeviceName: "HUAWEI S25 Ultra", DeviceType: "mobile", HostOS: "android"},
			fpB: {DeviceName: "Mac Mini M4", DeviceType: "pc", HostOS: "darwin"},
		},
	}

	var endedReasons []string
	var endedMu sync.Mutex
	sidA := hostSvc.registerControlSession(nil, fpA, "stream", nil, func(reason, _ string) {
		endedMu.Lock()
		endedReasons = append(endedReasons, reason)
		endedMu.Unlock()
	})
	sidB := hostSvc.registerControlSession(nil, fpB, "rdp", nil, func(reason, _ string) {
		endedMu.Lock()
		endedReasons = append(endedReasons, reason)
		endedMu.Unlock()
	})
	// Unregister inside cancel-style hook? Here conn/cancel are nil so kickMatchingControlSessions cleans up safely.
	snap := hostSvc.SnapshotControlStatus()
	if !hostSvc.IsRemoteControlled() || len(snap) != 2 {
		t.Fatalf("expected 2 active controllers, got rc=%v snap=%+v", hostSvc.IsRemoteControlled(), snap)
	}

	redactedHandler := NewRedactedStatusPipeHandler(hostSvc)
	respA := redactedHandler.HandleControlPipeRequest(PipeRequest{
		Action:    PipeActionKickController,
		SessionID: sidA,
	})
	if !respA.OK {
		t.Fatalf("expected PipeActionKickController(sidA) OK, got err=%s", respA.Error)
	}
	snapAfterA := hostSvc.SnapshotControlStatus()
	if len(snapAfterA) != 1 || snapAfterA[0].SessionID != sidB || !hostSvc.IsRemoteControlled() {
		t.Fatalf("expected only sidB remaining after kicking sidA, got %+v", snapAfterA)
	}

	respAll := redactedHandler.HandleControlPipeRequest(PipeRequest{
		Action:    PipeActionKickController,
		SessionID: "",
	})
	if !respAll.OK {
		t.Fatalf("expected PipeActionKickController(*) OK, got err=%s", respAll.Error)
	}
	if hostSvc.IsRemoteControlled() || len(hostSvc.SnapshotControlStatus()) != 0 {
		t.Fatalf("expected no controllers remaining after kick all, got %+v", hostSvc.SnapshotControlStatus())
	}

	endedMu.Lock()
	gotReasons := append([]string(nil), endedReasons...)
	endedMu.Unlock()
	if len(gotReasons) != 2 || gotReasons[0] != SessionEndedReasonKicked || gotReasons[1] != SessionEndedReasonKicked {
		t.Fatalf("expected both controllers notified with %q, got %+v", SessionEndedReasonKicked, gotReasons)
	}
}

func TestHostServiceKickControlSessionUsesHostDisplayNameWhenByEmpty(t *testing.T) {
	fp := strings.Repeat("3", 64)
	hostSvc := &HostService{
		hostName:     "HUAWEI Tab S9 Plus",
		ctrlSessions: make(map[string]*hostControlSession),
		regNotifyCh:  make(chan struct{}, 1),
	}
	var endedReason, endedBy string
	sid := hostSvc.registerControlSession(nil, fp, "stream", nil, func(reason, by string) {
		endedReason = reason
		endedBy = by
	})

	if kicked := hostSvc.KickControlSession(sid, ""); kicked != 1 {
		t.Fatalf("expected 1 kicked session, got %d", kicked)
	}
	if endedReason != SessionEndedReasonKicked || endedBy != "HUAWEI Tab S9 Plus" {
		t.Fatalf("expected reason=%q by=%q, got reason=%q by=%q", SessionEndedReasonKicked, "HUAWEI Tab S9 Plus", endedReason, endedBy)
	}
}

func TestRegisterPacketRespectsSafeUDPMTUBudgetAndPriority(t *testing.T) {
	room := "win-pc"
	tok := "room-token-secret"
	srvSecret := "relay-secret-123"
	hostFP := strings.Repeat("E4", 32)
	dir := t.TempDir()
	authPath := filepath.Join(dir, "authorized_clients.json")
	store := NewTrustedClientStore(authPath, nil)
	macFP := strings.Repeat("28", 32)
	tabFP := strings.Repeat("98", 32)
	armFP := strings.Repeat("AE", 32)
	hkFP := strings.Repeat("6F", 32)
	phoneFP := strings.Repeat("C9", 32)
	for _, fp := range []string{macFP, tabFP, armFP, hkFP, phoneFP} {
		store.PinOrUpdatePeer(fp, "dev-"+fp[:4], "pc", "", true)
	}
	store.SetIdleAccessAllowed(macFP, false)
	store.SetIdleTerminalAllowed(macFP, true)
	store.SetIdleTerminalAllowed(tabFP, true)
	store.SetIdleTerminalAllowed(phoneFP, true)
	store.SetControlAllowed(armFP, false)
	store.SetControlAllowed(hkFP, false)
	for i := 1; i <= 4; i++ {
		store.UnpinWithOptions(strings.Repeat(string(rune('0'+i))+"F", 32), true)
	}
	// Put 4 revoked tombstones directly on disk so they exercise oldest-first trimming.
	rev := []RevokedClientRecord{
		{Fingerprint: strings.Repeat("9E", 32), UnpairedAtMs: 1797607053596},
		{Fingerprint: strings.Repeat("A0", 32), UnpairedAtMs: 1796996620115},
		{Fingerprint: strings.Repeat("74", 32), UnpairedAtMs: 1796798004496},
	}
	persistJSONStateFileLocked(RevokedClientsFilePath(dir), rev)
	store.Reload()

	srvAddr, err := net.ResolveUDPAddr("udp4", "119.29.89.144:34890")
	if err != nil {
		t.Fatalf("ResolveUDPAddr: %v", err)
	}
	h := &HostService{
		cfg: HostConfig{
			Room:  room,
			Token: tok,
		},
		identity:          &DeviceIdentity{Fingerprint: hostFP},
		hostName:          "HUAWEI",
		trusted:           store,
		ctrlSessions:      make(map[string]*hostControlSession),
		regNotifyCh:       make(chan struct{}, 1),
		configuredSecrets: map[string]string{srvAddr.String(): srvSecret},
		srvSecrets:        map[string]string{srvAddr.String(): srvSecret},
		videoEncCaps: VideoEncoderCapabilities{
			Supported:    true,
			Detected:     true,
			CPUAvailable: true,
			HardwareEncoders: []HardwareEncoderInfo{
				{ID: "gpu:nvidia", Vendor: "nvidia", AdapterName: "NVIDIA GeForce GTX 1070", SupportsHEVC: true, SupportsH264: true},
				{ID: "gpu:intel", Vendor: "intel", AdapterName: "Intel(R) HD Graphics 630", SupportsHEVC: true, SupportsH264: true},
			},
		},
	}
	h.ctrlStatusGen.Store(1797831000000000)
	h.ctrlSessions["s1-e31d"] = &hostControlSession{
		id:          "s1-e31d",
		clientFP:    tabFP,
		deviceName:  "HUAWEI Tab S9 Plus",
		deviceType:  "android",
		hostOS:      "android",
		protocol:    "stream",
		startedAtMs: 1797830223109,
	}

	base := ControlPacket{
		Type:           MsgRegister,
		Room:           room,
		Role:           "host",
		CertFP:         hostFP,
		HostName:       "HUAWEI",
		WallpaperHash:  "de174a56a4fa825f",
		HostOS:         "windows",
		RelayMux:       true,
		CtrlStatusBlob: h.sealedControlStatusBlob(),
		LocalAddrs: []string{
			"100.64.202.230:61316",
			"192.168.1.4:61316",
			"10.2.0.102:61316",
			"10.3.0.102:61316",
			"10.11.0.102:61316",
			"10.16.0.3:61316",
			"[240e:3b7:3245:25e0:25e2:e1ed:450c:c32e]:61317",
		},
		SentNs:     time.Now().UnixNano(),
		RelayRttMs: 10,
		WireCaps:   currentWireCaps,
	}

	raw, err := h.encodeRegisterPacketWithinLimit(base, srvAddr, safeRegisterDatagramBytes)
	if err != nil {
		t.Fatalf("encodeRegisterPacketWithinLimit(1400): %v", err)
	}
	if len(raw) > safeRegisterDatagramBytes {
		t.Fatalf("expected MsgRegister <= %d bytes, got %d", safeRegisterDatagramBytes, len(raw))
	}
	dec, err := decodeControlPacket(raw)
	if err != nil {
		t.Fatalf("decodeControlPacket: %v", err)
	}
	if !VerifyControlHMAC(&dec, "ldq-server", srvSecret) {
		t.Fatalf("expected re-signed MsgRegister HMAC to remain valid")
	}
	if dec.CtrlStatusBlob == "" {
		t.Fatalf("expected non-empty CtrlStatusBlob in compacted MsgRegister")
	}
	_, _, _, _, _, ctrls, denied, _, idleTerm, _, _, ok := OpenHostControlStatusFullWithEncodersAndTerminal(room, hostFP, tok, dec.CtrlStatusBlob)
	if !ok {
		t.Fatalf("expected CtrlStatusBlob to decrypt cleanly")
	}
	if len(ctrls) != 1 || ctrls[0].SessionID != "s1-e31d" {
		t.Fatalf("expected active controller s1-e31d preserved, got %+v", ctrls)
	}
	macShort := normalizeShortStatusFP(macFP)
	for _, d := range denied {
		if d == macShort {
			t.Fatalf("expected allowed macFP %s absent from denied list %+v", macShort, denied)
		}
	}
	foundMacTA := false
	for _, ta := range idleTerm {
		if ta == macShort {
			foundMacTA = true
			break
		}
	}
	if !foundMacTA {
		t.Fatalf("expected macFP %s present in idleTerminalAllowed list %+v", macShort, idleTerm)
	}

	rawSmall, err := h.encodeRegisterPacketWithinLimit(base, srvAddr, fallbackRegisterDatagramBytes)
	if err != nil {
		t.Fatalf("encodeRegisterPacketWithinLimit(1200): %v", err)
	}
	if len(rawSmall) > fallbackRegisterDatagramBytes {
		t.Fatalf("expected fallback MsgRegister <= %d bytes, got %d", fallbackRegisterDatagramBytes, len(rawSmall))
	}
	decSmall, err := decodeControlPacket(rawSmall)
	if err != nil {
		t.Fatalf("decodeControlPacket(fallback): %v", err)
	}
	if !VerifyControlHMAC(&decSmall, "ldq-server", srvSecret) {
		t.Fatalf("expected fallback MsgRegister HMAC to remain valid")
	}
}

func TestTrustedClientStoreReloadIfChanged(t *testing.T) {
	dir := t.TempDir()
	authPath := filepath.Join(dir, "authorized_clients.json")
	fp := strings.Repeat("28", 32)

	writerA := NewTrustedClientStore(authPath, nil)
	writerA.PinOrUpdatePeer(fp, "M4-Mac", "pc", "", false)

	hostStore := NewTrustedClientStore(authPath, nil)
	if hostStore.IsControlAllowed(fp) {
		t.Fatalf("expected initial controlDenied=true")
	}
	if hostStore.ReloadIfChanged() {
		t.Fatalf("expected ReloadIfChanged=false when file unchanged")
	}

	// Simulate an external writer (e.g. desktop fallback) flipping permissions on disk.
	time.Sleep(15 * time.Millisecond)
	writerB := NewTrustedClientStore(authPath, nil)
	if !writerB.SetControlAllowed(fp, true) || !writerB.SetIdleTerminalAllowed(fp, true) {
		t.Fatalf("expected external writer update to succeed")
	}
	// Ensure distinct modTime even on coarse filesystem timestamps.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(authPath, future, future)

	if !hostStore.ReloadIfChanged() {
		t.Fatalf("expected ReloadIfChanged=true after external modification")
	}
	if !hostStore.IsControlAllowed(fp) || !hostStore.IsIdleTerminalAllowed(fp) {
		t.Fatalf("expected reloaded permissions allowControl=true idleTerminal=true")
	}
	if hostStore.ReloadIfChanged() {
		t.Fatalf("expected second ReloadIfChanged=false when unchanged")
	}
}
