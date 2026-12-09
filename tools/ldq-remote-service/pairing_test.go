package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestTrustedClientStoreLegacyMigrationRenameAndReload(t *testing.T) {
	dir := t.TempDir()
	path := AuthorizedClientsFilePath(dir)
	fp1 := strings.Repeat("A", 64)
	fp2 := strings.Repeat("B", 64)

	// Legacy JSON []string format
	legacyBlob, _ := json.Marshal([]string{fp1})
	if err := os.WriteFile(path, legacyBlob, 0o600); err != nil {
		t.Fatalf("write legacy file: %v", err)
	}

	store := NewTrustedClientStore(path, []string{fp2})
	if !store.IsAllowed(fp1) || !store.IsAllowed(fp2) {
		t.Fatalf("expected legacy dynamic and static fingerprints allowed")
	}

	if !store.Rename(fp1, "Xiaomi Pad 7") {
		t.Fatalf("Rename existing client failed")
	}
	if !store.Rename(fp2, "My Phone") {
		t.Fatalf("Rename static client failed")
	}

	reloaded := NewTrustedClientStore(path, []string{fp2})
	recs := reloaded.DynamicRecords()
	if recs[fp1].Name != "Xiaomi Pad 7" || recs[fp2].Name != "My Phone" {
		t.Fatalf("unexpected reloaded names: %+v", recs)
	}
}

func TestPairingManagerSingleUseAndFiveStrikeLockout(t *testing.T) {
	mgr := NewPairingManager()
	st, err := mgr.Start(PairingStartOptions{
		HostName:        "DevBox",
		ServerAddr:      "203.0.113.10:34880",
		Room:            "room-xyz",
		Token:           "super-secret-room-token",
		ServerToken:     "srv-only-secret",
		HostFingerprint: strings.Repeat("C", 64),
		LocalAddrs:      []string{"192.168.1.5:50000"},
		TTL:             3 * time.Minute,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !st.Active || !IsValidPinCode(st.PinCode) || len(st.PinCode) != pairingPinGenLen || st.RemainingSec <= 0 {
		t.Fatalf("unexpected pairing status: %+v", st)
	}
	if strings.ContainsAny(st.PinCode, "0O1IL") {
		t.Fatalf("generated PIN %q must avoid ambiguous characters 0/O/1/I/L", st.PinCode)
	}
	if st.FormattedPinCode != FormatPinCode(st.PinCode) || !strings.Contains(st.FormattedPinCode, "-") {
		t.Fatalf("expected grouped PIN display, got %q (raw=%q)", st.FormattedPinCode, st.PinCode)
	}
	if NormalizePinCode(" k7m3p - 9wq2r ") != "K7M3P9WQ2R" || IsValidPinCode("123456") || !IsValidPinCode("k7m3p-9wq2r") {
		t.Fatalf("unexpected PIN normalization/validation behavior")
	}

	// QR URI must never carry the room master token when ServerToken is distinct.
	if strings.Contains(st.URI, "super-secret-room-token") {
		t.Fatalf("URI leaked master room token when ServerToken was distinct: %s", st.URI)
	}
	parsed, err := ParsePairURI(st.URI)
	if err != nil || parsed.Room != "room-xyz" || parsed.ServerToken != "srv-only-secret" {
		t.Fatalf("ParsePairURI failed: %+v err=%v", parsed, err)
	}

	ekm := make([]byte, 32)
	_, _ = rand.Read(ekm)
	clientFP := strings.Repeat("D", 64)
	hostFP := strings.Repeat("C", 64)
	nonce := NewNonceHex()
	badProof := make([]byte, 32)

	// Legacy 1-RTT PIN pairing must be rejected as downgraded without consuming active PIN attempts.
	if _, legacyErr := mgr.VerifyAndConsumeEnroll("pin", ekm, clientFP, hostFP, nonce, badProof, "Legacy"); legacyErr == nil {
		t.Fatalf("expected legacy 1-RTT PIN enroll to be rejected")
	}
	if !mgr.HasActiveSession() {
		t.Fatalf("expected legacy downgrade rejection to leave active session intact")
	}

	wrongPin := "Z9X8W7V6U5"
	if st.PinCode == wrongPin {
		wrongPin = "N2M3P4Q5R6"
	}
	for i := 0; i < 4; i++ {
		_, msgA, sErr := StartSPAKE2Client(wrongPin, ekm, clientFP, hostFP, nonce)
		if sErr != nil {
			t.Fatalf("StartSPAKE2Client: %v", sErr)
		}
		_, _, wantConf, bErr := mgr.BeginPinSPAKE2(ekm, clientFP, hostFP, nonce, msgA)
		if bErr != nil {
			t.Fatalf("BeginPinSPAKE2 %d: %v", i+1, bErr)
		}
		if _, fErr := mgr.FinishPinSPAKE2(make([]byte, 32), wantConf, "Bad", clientFP); fErr == nil {
			t.Fatalf("expected failure on wrong pin SPAKE2 finish %d", i+1)
		}
		if !mgr.HasActiveSession() {
			t.Fatalf("expected session still active before 5th wrong attempt")
		}
	}
	_, msgA5, sErr := StartSPAKE2Client(wrongPin, ekm, clientFP, hostFP, nonce)
	if sErr != nil {
		t.Fatalf("StartSPAKE2Client 5: %v", sErr)
	}
	_, _, wantConf5, bErr := mgr.BeginPinSPAKE2(ekm, clientFP, hostFP, nonce, msgA5)
	if bErr != nil {
		t.Fatalf("BeginPinSPAKE2 5: %v", bErr)
	}
	if _, fErr := mgr.FinishPinSPAKE2(make([]byte, 32), wantConf5, "Bad", clientFP); fErr == nil {
		t.Fatalf("expected failure on 5th wrong SPAKE2 finish attempt")
	}
	if mgr.HasActiveSession() {
		t.Fatalf("expected pairing session invalidated after 5 failed attempts")
	}

	// Start fresh session and consume via SPAKE2 PIN once.
	stPin, err := mgr.Start(PairingStartOptions{
		HostName:        "DevBox",
		ServerAddr:      "127.0.0.1:34880",
		Room:            "room-xyz",
		Token:           "super-secret-room-token",
		HostFingerprint: hostFP,
		TTL:             time.Minute,
	})
	if err != nil {
		t.Fatalf("Start SPAKE2 PIN: %v", err)
	}
	cState, pA, err := StartSPAKE2Client(stPin.PinCode, ekm, clientFP, hostFP, nonce)
	if err != nil {
		t.Fatalf("StartSPAKE2Client valid: %v", err)
	}
	pB, hostConf, wantClientConf, err := mgr.BeginPinSPAKE2(ekm, clientFP, hostFP, nonce, pA)
	if err != nil {
		t.Fatalf("BeginPinSPAKE2 valid: %v", err)
	}
	// Wrong EKM (MitM channel) must fail HostConfirm verification on the client side!
	ekmOther := make([]byte, 32)
	_, _ = rand.Read(ekmOther)
	mitmState, _, err := StartSPAKE2Client(stPin.PinCode, ekmOther, clientFP, hostFP, nonce)
	if err != nil {
		t.Fatalf("StartSPAKE2Client mitm: %v", err)
	}
	if _, mErr := mitmState.Finish(pB, hostConf); mErr == nil {
		t.Fatalf("expected MitM wrong-EKM SPAKE2 finish to fail host confirmation")
	}
	clientConf, err := cState.Finish(pB, hostConf)
	if err != nil {
		t.Fatalf("SPAKE2 client Finish: %v", err)
	}
	if _, err := mgr.FinishPinSPAKE2(clientConf, wantClientConf, "SPAKE2 Tablet", clientFP); err != nil {
		t.Fatalf("FinishPinSPAKE2: %v", err)
	}
	if mgr.HasActiveSession() {
		t.Fatalf("expected PIN session consumed after valid SPAKE2 pairing")
	}

	// Start fresh session and consume via QR once.
	st2, err := mgr.Start(PairingStartOptions{
		HostName:        "DevBox",
		ServerAddr:      "127.0.0.1:34880",
		Room:            "room-xyz",
		Token:           "super-secret-room-token",
		HostFingerprint: hostFP,
		TTL:             time.Minute,
	})
	if err != nil {
		t.Fatalf("Start 2: %v", err)
	}
	parsed2, err := ParsePairURI(st2.URI)
	if err != nil {
		t.Fatalf("ParsePairURI 2: %v", err)
	}
	goodProof := ComputePairEnrollProof(parsed2.QRSecret, "client", ekm, clientFP, hostFP, nonce)
	if _, vErr := mgr.VerifyAndConsumeEnroll("qr", ekm, clientFP, hostFP, nonce, goodProof, "OnePlus Pad"); vErr != nil {
		t.Fatalf("expected valid QR enroll to succeed: %v", vErr)
	}
	// Replay/second scan must be rejected immediately.
	if _, vErr := mgr.VerifyAndConsumeEnroll("qr", ekm, clientFP, hostFP, nonce, goodProof, "Attacker"); vErr == nil {
		t.Fatalf("expected second use of consumed pairing session to fail")
	}
	snap := mgr.Status()
	if !snap.Consumed || snap.Active || snap.PairedDeviceName != "OnePlus Pad" || snap.PairedFingerprint != clientFP {
		t.Fatalf("unexpected consumed snapshot: %+v", snap)
	}
}

func TestEndToEndQRPairingLANAndCrossRelayWithStrictMTLS(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Server uses its own global HMAC token, independent from room token!
	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "global-srv-hmac"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "studio-pc",
		HostName:            "Studio-PC",
		Token:               "room-master-secret-abc",
		ServerToken:         "global-srv-hmac",
		TargetAddr:          echoAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          true,
		AutoPinClients:      false,
		LanPairPort:         -2,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// Wait for LAN listener to bind before starting pairing.
	var lanPort int
	for i := 0; i < 40; i++ {
		if p := host.BoundLanPairPort(); p > 0 {
			lanPort = p
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if lanPort == 0 {
		t.Fatalf("expected ephemeral LAN pair port to bind")
	}

	// 1) Unpaired client must be rejected under StrictMTLS when pairing is off.
	unpairedDir := t.TempDir()
	if _, cErr := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "studio-pc",
		Token:              "room-master-secret-abc",
		ServerToken:        "global-srv-hmac",
		Mode:               ModeRelay,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        unpairedDir,
		PunchTimeout:       400 * time.Millisecond,
	}); cErr == nil {
		t.Fatalf("expected unpaired client to be rejected under StrictMTLS")
	}

	// 2) Start QR + PIN pairing session and enroll Tablet 1 via QR over relay (without LAN).
	pairSt, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	qrParsed, err := ParsePairURI(pairSt.URI)
	if err != nil {
		t.Fatalf("ParsePairURI: %v", err)
	}
	// Strip LAN addresses from QR URI to verify pure cross-internet server relay QR path!
	crossNetQR := BuildPairURI(PairingStartOptions{
		HostName:        qrParsed.HostName,
		ServerAddr:      srv.Addr().String(),
		Room:            qrParsed.Room,
		ServerToken:     qrParsed.ServerToken,
		HostFingerprint: qrParsed.HostFingerprint,
	}, qrParsed.QRSecret)

	tab1Dir := t.TempDir()
	res1, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      tab1Dir,
		DeviceName:       "Xiaomi Pad 6S Pro",
		QRURI:            crossNetQR,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		Timeout:          8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(QR cross-net): %v", err)
	}
	if res1.Room != "studio-pc" || res1.Token != "room-master-secret-abc" ||
		res1.ServerToken != "global-srv-hmac" || res1.HostFingerprint != host.Fingerprint() {
		t.Fatalf("unexpected QR pair result: %+v", res1)
	}

	// Connect immediately using paired credentials.
	cli1, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               res1.Room,
		Token:              res1.Token,
		ServerToken:        res1.ServerToken,
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        tab1Dir,
		PeerFingerprint:    res1.HostFingerprint,
		PunchTimeout:       time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient after QR pair failed: %v", err)
	}
	verifyProxyEcho(t, cli1.LocalPort())
	_ = cli1.Close()

	// 3) Start fresh pairing session and enroll Phone 2 via 6-digit PIN over LAN discovery.
	pairSt2, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing 2: %v", err)
	}
	phone2Dir := t.TempDir()
	res2, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      phone2Dir,
		DeviceName:       "Find X8",
		PinCode:          pairSt2.PinCode,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		Timeout:          6 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(LAN PIN): %v", err)
	}
	if res2.Room != "studio-pc" || res2.Token != "room-master-secret-abc" {
		t.Fatalf("unexpected LAN PIN pair result: %+v", res2)
	}

	// 4) Start 3rd session and verify 6-digit PIN works over server directory even when LAN discovery is disabled!
	pairSt3, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing 3: %v", err)
	}
	time.Sleep(150 * time.Millisecond) // allow MsgPairRegister to reach local mock server
	tab3Dir := t.TempDir()
	res3, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      tab3Dir,
		DeviceName:       "Remote Tab 3",
		PinCode:          pairSt3.PinCode,
		ServerAddr:       srv.Addr().String(),
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		Timeout:          8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(Server PIN): %v", err)
	}
	if res3.HostName != "Studio-PC" || res3.Room != "studio-pc" || res3.Token != "room-master-secret-abc" {
		t.Fatalf("unexpected Server PIN pair result: %+v", res3)
	}

	// Verify metadata saved in authorized_clients.json
	authList := BuildAuthorizedClientList(ServiceConfig{StateDir: hostDir})
	if len(authList) != 3 {
		t.Fatalf("expected 3 paired devices in allowlist, got %d: %+v", len(authList), authList)
	}

	// Unpairing Phone 2 rejects future connections immediately.
	host.trusted.Unpin(res2.LocalFP)
	if host.trusted.IsAllowed(res2.LocalFP) {
		t.Fatalf("expected unpaired Phone 2 to be disallowed")
	}

	// 5) Guessing wrong PIN 5 times via LAN discovery locks out and invalidates the pairing code.
	pairSt4, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing 4: %v", err)
	}
	wrongPin := "X9W8V7U6T5"
	if pairSt4.PinCode == wrongPin {
		wrongPin = "M2N3P4Q5R6"
	}
	attackerDir := t.TempDir()
	for i := 0; i < 6; i++ {
		_, _ = PairHost(ctx, PairHostRequest{
			IdentityDir:      attackerDir,
			DeviceName:       "Attacker",
			PinCode:          wrongPin,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: lanPort,
			Timeout:          250 * time.Millisecond,
		})
		if !host.pairing.HasActiveSession() {
			break
		}
	}
	if host.pairing.HasActiveSession() {
		t.Fatalf("expected pairing session to auto-invalidate after repeated wrong PIN attempts: %+v", host.PairingStatus())
	}
}

func TestCompactPairURIV2AndLegacyV1Compatibility(t *testing.T) {
	fp := strings.Repeat("A", 64)
	secret := "0123456789abcdef0123456789abcdef"
	compact := BuildPairURI(PairingStartOptions{
		HostName:        "我的超长中文电脑名DESKTOP-XYZ",
		ServerAddr:      "203.0.113.10:34880",
		Room:            "win-pc",
		ServerToken:     "srv-hmac-tok-1234",
		HostFingerprint: fp,
		LocalAddrs:      []string{"172.18.0.1:52341", "192.168.1.8:52341", "10.0.0.2:52341", "198.18.0.5:52341"},
	}, secret)

	if len(compact) > 170 {
		t.Fatalf("expected compact QR URI <= 170 chars, got len=%d (%s)", len(compact), compact)
	}
	if strings.Contains(compact, "%3A") || strings.Contains(compact, "%2C") {
		t.Fatalf("expected unescaped delimiters in compact QR URI: %s", compact)
	}

	parsed, err := ParsePairURI(compact)
	if err != nil {
		t.Fatalf("ParsePairURI(v2): %v", err)
	}
	if parsed.Version != 2 || parsed.Room != "win-pc" || parsed.HostFingerprint != fp || parsed.QRSecret != secret ||
		parsed.ServerAddr != "203.0.113.10:34880" || parsed.ServerToken != "srv-hmac-tok-1234" {
		t.Fatalf("unexpected parsed v2 URI: %+v", parsed)
	}
	if len(parsed.LocalAddrs) != 3 || parsed.LocalAddrs[0] != "192.168.1.8:52341" {
		t.Fatalf("expected prioritized local addrs starting with 192.168.1.8:52341, got %v", parsed.LocalAddrs)
	}

	legacy := "ldq://pair?v=1&s=203.0.113.10%3A34880&r=lab-pc&hfp=" + fp + "&ps=" + secret + "&n=Studio&lan=192.168.1.8%3A52341%2C10.0.0.2%3A52341&st=tok"
	compacted := CompactPairURI(legacy)
	if len(compacted) >= len(legacy) {
		t.Fatalf("expected CompactPairURI to shrink legacy URI: old=%d new=%d", len(legacy), len(compacted))
	}
	legacyParsed, err := ParsePairURI(legacy)
	if err != nil || legacyParsed.HostFingerprint != fp || legacyParsed.QRSecret != secret || len(legacyParsed.LocalAddrs) != 2 {
		t.Fatalf("legacy ParsePairURI regression: %+v err=%v", legacyParsed, err)
	}
	compactedParsed, err := ParsePairURI(compacted)
	if err != nil || compactedParsed.HostFingerprint != fp || compactedParsed.QRSecret != secret || compactedParsed.Room != "lab-pc" {
		t.Fatalf("compacted ParsePairURI mismatch: %+v err=%v", compactedParsed, err)
	}
}

func TestDualStackIPv6PairURIAndCompactEncoding(t *testing.T) {
	fp := strings.Repeat("F", 64)
	secret := "fedcba9876543210fedcba9876543210"
	uri := BuildPairURI(PairingStartOptions{
		HostName:        "Workstation-V6",
		ServerAddr:      "203.0.113.10:34880,[2001:db8:5678::1]:34880",
		Room:            "v6-room",
		ServerToken:     "srv-dual-tok",
		HostFingerprint: fp,
		LocalAddrs: []string{
			"192.168.1.20:51234",
			"[2001:db8:abcd::20]:51234",
		},
	}, secret)

	parsed, err := ParsePairURI(uri)
	if err != nil {
		t.Fatalf("ParsePairURI dualstack: %v (uri=%s)", err, uri)
	}
	if parsed.Room != "v6-room" || parsed.HostFingerprint != fp || parsed.QRSecret != secret {
		t.Fatalf("unexpected parsed fields: %+v", parsed)
	}
	if len(parsed.ServerAddrs) != 2 ||
		parsed.ServerAddrs[0] != "203.0.113.10:34880" ||
		parsed.ServerAddrs[1] != "[2001:db8:5678::1]:34880" {
		t.Fatalf("expected both v4 and v6 server addrs, got %+v", parsed.ServerAddrs)
	}
	if len(parsed.LocalAddrs) != 2 || parsed.LocalAddrs[1] != "[2001:db8:abcd::20]:51234" {
		t.Fatalf("expected IPv6 LAN addr preserved, got %+v", parsed.LocalAddrs)
	}
	if !strings.Contains(parsed.ServerAddr, "[2001:db8:5678::1]:34880") {
		t.Fatalf("expected merged ServerAddr string to include IPv6, got %q", parsed.ServerAddr)
	}
}

func TestPinPairingSPAKE2EndToEndBlocksMitMAndLegacyDowngrade(t *testing.T) {
	day1 := time.Date(2026, 5, 10, 23, 55, 0, 0, time.UTC)
	day2 := time.Date(2026, 5, 11, 0, 5, 0, 0, time.UTC)
	if PairLookupKeyAt("K7M3P-9WQ2R", day1) == PairLookupKeyAt("K7M3P9WQ2R", day2) {
		t.Fatalf("expected Argon2id daily PairLookupKey to rotate across UTC days")
	}
	lanK1 := LanPairKeyHexAt("K7M3P-9WQ2R", day1)
	lanK2 := LanPairKeyHexAt("K7M3P9WQ2R", day2)
	if lanK1 == "" || lanK1 == lanK2 {
		t.Fatalf("expected non-empty distinct daily LAN keys: k1=%q k2=%q", lanK1, lanK2)
	}
	nonce := NewNonceHex()
	probeSig := ComputeLanPairProbeWithKey(lanK1, nonce)
	if !VerifyLanPairProbeWithKey(lanK1, nonce, probeSig) || VerifyLanPairProbeWithKey(lanK2, nonce, probeSig) {
		t.Fatalf("expected VerifyLanPairProbeWithKey to accept matching daily key and reject other day")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "spake2-srv-hmac"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	// Intentionally leave StrictMTLS=false and AutoPinClients=false to verify dynamic allowlist lockdown
	// activates automatically once a client has paired.
	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		HostName:            "SPAKE2-Host",
		ServerAddr:          srv.Addr().String(),
		Room:                "spake2-room",
		Token:               "spake2-room-secret",
		ServerToken:         "spake2-srv-hmac",
		TargetAddr:          echoLn.Addr().String(),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		UseUPnP:             false,
		StateDir:            hostDir,
		StrictMTLS:          false,
		AutoPinClients:      false,
		LanPairPort:         -2,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	st, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}

	// 1) Downgrade attempt (legacy 1-RTT authKind="pin" without SPAKE2) must be rejected.
	legacyDir := t.TempDir()
	legacyID, err := LoadOrCreateIdentity(filepath.Join(legacyDir, "client_identity.json"), "legacy-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(legacy): %v", err)
	}
	ds, err := newDualStackTransport("127.0.0.1", true, false)
	if err != nil {
		t.Fatalf("newDualStackTransport: %v", err)
	}
	defer ds.close()

	hostQUICAddr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: host.LocalPort()}
	dCtx, dCancel := context.WithTimeout(ctx, 3*time.Second)
	qConn, _, err := ds.dial(dCtx, hostQUICAddr, clientMutualTLSConfig(legacyID, "", nil), defaultQUICConfig())
	dCancel()
	if err != nil {
		t.Fatalf("dial host for legacy downgrade test: %v", err)
	}
	pairStream, err := qConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatalf("OpenStreamSync: %v", err)
	}
	_, _ = pairStream.Write([]byte{streamTypePairEnroll})
	_ = writePairFrame(pairStream, PairEnrollRequest{
		AuthKind:    "pin",
		DeviceName:  "LegacyClient",
		ClientFP:    legacyID.Fingerprint,
		ClientNonce: NewNonceHex(),
		ProofHex:    hex.EncodeToString(make([]byte, 32)),
	})
	var legacyResp PairEnrollResponse
	_ = pairStream.SetReadDeadline(time.Now().Add(2 * time.Second))
	if rErr := readPairFrame(pairStream, &legacyResp); rErr != nil || legacyResp.OK {
		t.Fatalf("expected legacy 1-RTT pin response rejection, got err=%v resp=%+v", rErr, legacyResp)
	}
	_ = pairStream.Close()
	_ = qConn.CloseWithError(0, "done")

	// 2) Aborted SPAKE2 Round-2 probe (sending msgA then disconnecting before Finish) counts as failure.
	qConn2, _, err := ds.dial(ctx, hostQUICAddr, clientMutualTLSConfig(legacyID, "", nil), defaultQUICConfig())
	if err != nil {
		t.Fatalf("dial host for abort probe: %v", err)
	}
	abortStream, err := qConn2.OpenStreamSync(ctx)
	if err != nil {
		t.Fatalf("OpenStreamSync abort: %v", err)
	}
	_, _ = abortStream.Write([]byte{streamTypePairEnroll})
	tlsState2 := qConn2.ConnectionState().TLS
	ekm2, err := tlsState2.ExportKeyingMaterial(tlsExporterLabelPair, nil, 32)
	if err != nil {
		t.Fatalf("EKM 2: %v", err)
	}
	n2 := NewNonceHex()
	_, msgA2, err := StartSPAKE2Client(st.PinCode, ekm2, legacyID.Fingerprint, host.identity.Fingerprint, n2)
	if err != nil {
		t.Fatalf("StartSPAKE2Client abort: %v", err)
	}
	_ = writePairFrame(abortStream, PairEnrollRequest{
		AuthKind:    "pin",
		Protocol:    pairProtocolSPAKE2,
		DeviceName:  "AbortProbe",
		ClientFP:    legacyID.Fingerprint,
		ClientNonce: n2,
		PakeMsgAHex: hex.EncodeToString(msgA2),
	})
	var chal PairEnrollChallenge
	_ = abortStream.SetReadDeadline(time.Now().Add(2 * time.Second))
	if rErr := readPairFrame(abortStream, &chal); rErr != nil || !chal.OK {
		t.Fatalf("expected SPAKE2 challenge ok, got err=%v chal=%+v", rErr, chal)
	}
	_ = abortStream.Close()
	_ = qConn2.CloseWithError(0, "abort")
	time.Sleep(80 * time.Millisecond)
	if statusAfterAbort := host.PairingStatus(); statusAfterAbort.FailedAttempts < 1 {
		t.Fatalf("expected aborted SPAKE2 finish to record failed attempt, got %+v", statusAfterAbort)
	}

	// 3) Full 2-RTT SPAKE2 pairing with legitimate client succeeds over LAN discovery.
	goodDir := t.TempDir()
	res, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      goodDir,
		DeviceName:       "Legit Tablet",
		PinCode:          st.PinCode,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: host.BoundLanPairPort(),
		Timeout:          6 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost SPAKE2 PIN: %v", err)
	}
	if res.Token != "spake2-room-secret" || !host.trusted.IsAllowed(res.LocalFP) {
		t.Fatalf("unexpected PairHost result or unpinned FP: %+v", res)
	}

	// 4) Dynamic strict allowlist must now reject an un-paired stranger even when it knows the room Token!
	if !host.isStrictAllowlistActive() {
		t.Fatalf("expected dynamic strict allowlist active after pairing when AutoPinClients=false")
	}
	strangerDir := t.TempDir()
	_, strangerErr := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "spake2-room",
		Token:              "spake2-room-secret",
		ServerToken:        "spake2-srv-hmac",
		Mode:               ModeRelay,
		AllowRelayFallback: false,
		BindIP:             "127.0.0.1",
		IdentityDir:        strangerDir,
		PunchTimeout:       400 * time.Millisecond,
	})
	if strangerErr == nil {
		t.Fatalf("expected un-paired stranger with room token to be rejected by dynamic strict allowlist")
	}
}

func TestBuildAndParsePairURI_DistinctPerServerTokens(t *testing.T) {
	fp := strings.Repeat("A1B2C3D4", 8)
	secret := strings.Repeat("deadbeef", 4)

	cases := []struct {
		name   string
		relays []RelayServerEntry
	}{
		{
			name: "two distinct secrets",
			relays: []RelayServerEntry{
				{Addr: "relay1.example.com:34880", Token: "srv1-secret"},
				{Addr: "[2001:db8::1]:34881", Token: "srv2-secret"},
			},
		},
		{
			name: "first authed second open",
			relays: []RelayServerEntry{
				{Addr: "relay1.example.com:34880", Token: "srv1-secret"},
				{Addr: "relay2.example.com:34880", Token: ""},
			},
		},
		{
			name: "first open second authed",
			relays: []RelayServerEntry{
				{Addr: "relay1.example.com:34880", Token: ""},
				{Addr: "relay2.example.com:34880", Token: "srv2-secret"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uri := BuildPairURI(PairingStartOptions{
				HostName:        "MY-PC",
				RelayServers:    tc.relays,
				Room:            "room-pair",
				Token:           "room-secret-should-not-leak",
				HostFingerprint: fp,
			}, secret)
			parsed, err := ParsePairURI(uri)
			if err != nil {
				t.Fatalf("ParsePairURI(%q): %v", uri, err)
			}
			if len(parsed.RelayServers) != 2 {
				t.Fatalf("expected 2 RelayServers, got %+v", parsed.RelayServers)
			}
			for i := range tc.relays {
				if parsed.RelayServers[i].Addr != tc.relays[i].Addr || parsed.RelayServers[i].Token != tc.relays[i].Token {
					t.Fatalf("slot %d mismatch: want %+v, got %+v (uri=%s)", i, tc.relays[i], parsed.RelayServers[i], uri)
				}
			}
		})
	}
}

func TestPairingPreservesRelayServerNames(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv1, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok-1"})
	if err != nil {
		t.Fatalf("StartServer(1): %v", err)
	}
	defer srv1.Close()
	go func() { _ = srv1.Run(ctx) }()

	srv2, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok-2", DisableRelay: true})
	if err != nil {
		t.Fatalf("StartServer(2): %v", err)
	}
	defer srv2.Close()
	go func() { _ = srv2.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	hostRelays := []RelayServerEntry{
		{Name: "腾讯云广州", Addr: srv1.Addr().String(), Token: "tok-1"},
		{Name: "LDQ免费P2P节点-1", Addr: srv2.Addr().String(), Token: "tok-2"},
	}
	host, err := StartHost(HostConfig{
		RelayServers:        hostRelays,
		Room:                "named-pair-room",
		HostName:            "Named-PC",
		Token:               "room-secret-named",
		TargetAddr:          echoAddr,
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	pairSt, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	res, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      t.TempDir(),
		DeviceName:       "Pad",
		PinCode:          pairSt.PinCode,
		ServerAddr:       srv1.Addr().String(),
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		Timeout:          8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost: %v", err)
	}
	if len(res.RelayServers) != 2 {
		t.Fatalf("expected 2 relay servers, got %+v", res.RelayServers)
	}
	if res.RelayServers[0].Name != "腾讯云广州" || res.RelayServers[0].Addr != srv1.Addr().String() {
		t.Fatalf("expected relay 0 name '腾讯云广州', got %+v", res.RelayServers[0])
	}
	if res.RelayServers[1].Name != "LDQ免费P2P节点-1" || res.RelayServers[1].Addr != srv2.Addr().String() {
		t.Fatalf("expected relay 1 name 'LDQ免费P2P节点-1', got %+v", res.RelayServers[1])
	}
}

func TestResolveAndPersistClientDeviceType(t *testing.T) {
	cases := []struct {
		name     string
		explicit string
		want     string
	}{
		{name: "HUAWEI", explicit: "", want: "pc"},
		{name: "DESKTOP-8K29LA", explicit: "", want: "pc"},
		{name: "LAPTOP-OFFICE", explicit: "", want: "pc"},
		{name: "HUAWEI MateBook X Pro", explicit: "", want: "pc"},
		{name: "samsung SM-X800", explicit: "", want: "tablet"},
		{name: "Xiaomi Pad 7", explicit: "", want: "tablet"},
		{name: "HUAWEI MatePad Pro", explicit: "", want: "tablet"},
		{name: "samsung SM-S9080", explicit: "", want: "mobile"},
		{name: "HUAWEI ALN-AL00", explicit: "", want: "mobile"},
		{name: "我的设备", explicit: "pc", want: "pc"},
		{name: "HUAWEI", explicit: "mobile", want: "mobile"},
	}
	for _, tc := range cases {
		if got := ResolveClientDeviceType(tc.name, tc.explicit); got != tc.want {
			t.Fatalf("ResolveClientDeviceType(%q, %q) = %q, want %q", tc.name, tc.explicit, got, tc.want)
		}
	}

	dir := t.TempDir()
	store := NewTrustedClientStore(AuthorizedClientsFilePath(dir), nil)
	fpPC := strings.Repeat("A", 64)
	fpTab := strings.Repeat("B", 64)
	if !store.PinWithDeviceMeta(fpPC, "HUAWEI", "pc") {
		t.Fatalf("expected PinWithDeviceMeta to insert new pc record")
	}
	if !store.PinWithDeviceMeta(fpTab, "samsung SM-X800", "") {
		t.Fatalf("expected PinWithDeviceMeta to insert legacy/empty type record")
	}

	list := BuildAuthorizedClientList(ServiceConfig{StateDir: dir})
	if len(list) != 2 {
		t.Fatalf("expected 2 authorized clients, got %+v", list)
	}
	byFP := map[string]AuthorizedClientInfo{}
	for _, item := range list {
		byFP[item.Fingerprint] = item
	}
	if byFP[fpPC].DeviceType != "pc" || byFP[fpPC].EffectiveDeviceType != "pc" {
		t.Fatalf("expected explicit pc type preserved, got %+v", byFP[fpPC])
	}
	if byFP[fpTab].DeviceType != "" || byFP[fpTab].EffectiveDeviceType != "tablet" {
		t.Fatalf("expected inferred tablet type for SM-X800, got %+v", byFP[fpTab])
	}

	if !store.UpdateMetadata(fpPC, "办公室电脑", "pc", true) {
		t.Fatalf("expected UpdateMetadata to succeed")
	}
	storeReloaded := NewTrustedClientStore(AuthorizedClientsFilePath(dir), nil)
	if got := storeReloaded.DynamicRecords()[fpPC]; got.Name != "办公室电脑" || got.DeviceType != "pc" {
		t.Fatalf("expected persisted name and deviceType, got %+v", got)
	}
}

func TestPairHostPersistsClientDeviceType(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		Room:                "type-pair-room",
		HostName:            "Host-PC",
		Token:               "room-secret-type",
		TargetAddr:          "127.0.0.1:3389",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          true,
		LanPairPort:         34886,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()
	time.Sleep(120 * time.Millisecond)

	pairSt, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	if _, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      t.TempDir(),
		DeviceName:       "MyWorkPC",
		DeviceType:       "pc",
		PinCode:          pairSt.PinCode,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: 34886,
		Timeout:          8 * time.Second,
	}); err != nil {
		t.Fatalf("PairHost: %v", err)
	}

	list := BuildAuthorizedClientList(ServiceConfig{StateDir: hostDir})
	if len(list) != 1 || list[0].Name != "MyWorkPC" || list[0].DeviceType != "pc" || list[0].EffectiveDeviceType != "pc" {
		t.Fatalf("expected paired deviceType=pc persisted, got %+v", list)
	}
}

func TestPairingMultiRoundP2PPunchRecoversFromDroppedInitialPackets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. P2P-only signaling server (DisableRelay=true): pairing must succeed via direct P2P without relay forwarding.
	srv, err := StartServer(ServerConfig{
		ListenAddr:   "127.0.0.1:0",
		Token:        "p2p-only-srv-tok",
		DisableRelay: true,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		HostName:            "P2P-Only-Host",
		ServerAddr:          srv.Addr().String(),
		Room:                "p2p-pair-room",
		Token:               "p2p-pair-room-secret",
		ServerToken:         "p2p-only-srv-tok",
		TargetAddr:          "127.0.0.1:3389",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		UseUPnP:             false,
		StateDir:            hostDir,
		StrictMTLS:          true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// Verify both QR and PIN succeed over P2P-only server even when LAN discovery is disabled.
	pairStQR, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing(QR): %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	qrRes, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      t.TempDir(),
		DeviceName:       "QR-P2P-Phone",
		QRURI:            pairStQR.URI,
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		Timeout:          6 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(QR over DisableRelay server): %v", err)
	}
	if qrRes.HostFingerprint != host.Fingerprint() {
		t.Fatalf("unexpected QR FP: %q", qrRes.HostFingerprint)
	}

	// 2. Host multi-round punch burst sends multiple staggered MsgPunchPing packets and stops on pairing close.
	pairStBurst, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing(HostBurst): %v", err)
	}
	mockPeerConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP(mockPeer): %v", err)
	}
	defer mockPeerConn.Close()
	mockAddr := mockPeerConn.LocalAddr().(*net.UDPAddr)
	active, lanKey, _, _, _ := host.pairing.ActiveLanPairKeys()
	if !active || lanKey == "" {
		t.Fatalf("expected active LAN pairing key")
	}
	var recvSeqs []int
	var recvMu sync.Mutex
	burstDone := make(chan struct{})
	go func() {
		defer close(burstDone)
		buf := make([]byte, 2048)
		_ = mockPeerConn.SetReadDeadline(time.Now().Add(2500 * time.Millisecond))
		for {
			n, _, rErr := mockPeerConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if !isControlPacket(buf[:n]) {
				continue
			}
			pkt, dErr := decodeControlPacket(buf[:n])
			if dErr == nil && pkt.Type == MsgPunchPing && VerifyControlHMAC(&pkt, "ldq-pair-punch", lanKey) {
				recvMu.Lock()
				recvSeqs = append(recvSeqs, pkt.Seq)
				count := len(recvSeqs)
				recvMu.Unlock()
				if count >= 4 {
					return
				}
			}
		}
	}()
	host.launchHostPunchBurst([]*net.UDPAddr{mockAddr}, strings.Repeat("C", 64), "ldq-pair-punch", lanKey, true, lanKey)
	<-burstDone
	_ = host.CancelPairing()
	recvMu.Lock()
	gotCount := len(recvSeqs)
	recvMu.Unlock()
	if gotCount < 4 {
		t.Fatalf("expected host multi-round pairing punch to emit >=4 packets, got %d (%v)", gotCount, recvSeqs)
	}

	// 3. Simulated stateful NAT gate dropping first 2 MsgPunchPing & any unpunched QUIC packets:
	// single-shot pairing would fail here, while 6-round pairing recovers on punch #3.
	pairStGate, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing(Gate): %v", err)
	}
	hostRealAddr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: host.LocalPort()}

	gateConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP(gate): %v", err)
	}
	defer gateConn.Close()
	gateAddr := gateConn.LocalAddr().(*net.UDPAddr)

	var clientAddrMu sync.Mutex
	var lastClientAddr *net.UDPAddr
	var pingCount atomic.Int32
	var gateOpen atomic.Bool
	go func() {
		buf := make([]byte, 8192)
		for {
			n, from, rErr := gateConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if from.Port == hostRealAddr.Port {
				clientAddrMu.Lock()
				cliDst := lastClientAddr
				clientAddrMu.Unlock()
				if cliDst != nil && gateOpen.Load() {
					_, _ = gateConn.WriteToUDP(buf[:n], cliDst)
				}
				continue
			}
			clientAddrMu.Lock()
			lastClientAddr = copyUDPAddr(from)
			clientAddrMu.Unlock()
			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil && pkt.Type == MsgPunchPing {
					c := pingCount.Add(1)
					if c < 3 {
						continue // Drop first 2 MsgPunchPing attempts!
					}
					gateOpen.Store(true)
				}
			}
			if !gateOpen.Load() {
				continue // Drop unpunched QUIC/control packets before round 3 opens the firewall.
			}
			_, _ = gateConn.WriteToUDP(buf[:n], hostRealAddr)
		}
	}()

	mockSrvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP(mockSrv): %v", err)
	}
	defer mockSrvConn.Close()
	var repliedOnce atomic.Bool
	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := mockSrvConn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if !isControlPacket(buf[:n]) {
				continue
			}
			pkt, dErr := decodeControlPacket(buf[:n])
			if dErr != nil || pkt.Type != MsgPairQuery {
				continue
			}
			// Reply ONLY ONCE to prove recovery comes from client's multi-round punch loop, not signaling retries.
			if !repliedOnce.CompareAndSwap(false, true) {
				continue
			}
			resp := ControlPacket{
				Type:       MsgPairPeerInfo,
				Room:       "p2p-pair-room",
				Role:       "host",
				PeerPublic: gateAddr.String(),
				PeerFP:     host.Fingerprint(),
				Candidates: []CandidateEndpoint{{Kind: RouteP2PV4, Addr: gateAddr.String()}},
				HostName:   "P2P-Only-Host",
				Mode:       ModeP2P,
				PairKey:    pkt.PairKey,
				Timestamp:  time.Now().UnixMilli(),
				Nonce:      NewNonceHex(),
			}
			if raw, eErr := encodeControlPacket(resp); eErr == nil {
				_, _ = mockSrvConn.WriteToUDP(raw, remote)
			}
		}
	}()

	resGate, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      t.TempDir(),
		DeviceName:       "Lossy-NAT-Phone",
		PinCode:          pairStGate.PinCode,
		ServerAddr:       mockSrvConn.LocalAddr().String(),
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		Timeout:          6 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(gate drop first 2 pings) failed (expected multi-round punch recovery): %v (pings=%d)", err, pingCount.Load())
	}
	if resGate.HostFingerprint != host.Fingerprint() || pingCount.Load() < 3 {
		t.Fatalf("unexpected gated pairing result: fp=%q pings=%d", resGate.HostFingerprint, pingCount.Load())
	}
	_ = pairStBurst
}

func TestPairingMultiRelayConcurrentPathsNeverReturnsAlreadyUsed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv1, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "multi-relay-tok-1"})
	if err != nil {
		t.Fatalf("StartServer(1): %v", err)
	}
	defer srv1.Close()
	go func() { _ = srv1.Run(ctx) }()

	srv2, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "multi-relay-tok-2"})
	if err != nil {
		t.Fatalf("StartServer(2): %v", err)
	}
	defer srv2.Close()
	go func() { _ = srv2.Run(ctx) }()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	slowJpg, slowHash, wpErr := EncodeWallpaperThumbnailJPEG(buildTestWallpaperPNG(64, 64))
	if wpErr != nil {
		t.Fatalf("EncodeWallpaperThumbnailJPEG: %v", wpErr)
	}

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		HostName: "MultiRelay-Host",
		RelayServers: []RelayServerEntry{
			{Name: "Relay-1", Addr: srv1.Addr().String(), Token: "multi-relay-tok-1"},
			{Name: "Relay-2", Addr: srv2.Addr().String(), Token: "multi-relay-tok-2"},
		},
		Room:                "multi-relay-pair-room",
		Token:               "multi-relay-room-secret",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          true,
		LanPairPort:         -2,
		WallpaperProvider: func() ([]byte, string, error) {
			// Exceed the legacy 150ms error-wait window to reproduce the slow-commit race.
			time.Sleep(250 * time.Millisecond)
			return slowJpg, slowHash, nil
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	var lanPort int
	for i := 0; i < 40; i++ {
		if p := host.BoundLanPairPort(); p > 0 {
			lanPort = p
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if lanPort == 0 {
		t.Fatalf("expected LAN pair port to bind")
	}

	// 1) Multi-relay + LAN concurrent PairHost must never fail with "已被使用".
	pairSt1, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing(1): %v", err)
	}
	time.Sleep(120 * time.Millisecond)

	res1, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      t.TempDir(),
		DeviceName:       "Dual-Relay-ARM",
		DeviceType:       "pc",
		PinCode:          pairSt1.PinCode,
		ServerAddr:       srv1.Addr().String() + "," + srv2.Addr().String(),
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: lanPort,
		Timeout:          10 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(2 relays + LAN + slow wallpaper): %v", err)
	}
	if res1.HostFingerprint != host.Fingerprint() || len(res1.RelayServers) != 2 || res1.WallpaperHash != slowHash {
		t.Fatalf("unexpected 2-relay pairing result: %+v", res1)
	}
	if st := host.PairingStatus(); st.FailedAttempts != 0 || !st.Consumed {
		t.Fatalf("expected clean single-flight enrollment without spurious failures, got %+v", st)
	}

	// 2) Host-side defense for older un-updated dual-path clients:
	// Two concurrent SPAKE2 streams from the SAME mTLS fingerprint must not deliver "已被使用"
	// on the losing stream before the winning stream finishes committing and writing PairEnrollResponse.
	pairSt2, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing(2): %v", err)
	}
	oldClientDir := t.TempDir()
	oldID, err := LoadOrCreateIdentity(filepath.Join(oldClientDir, "client_identity.json"), "legacy-dual-path")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	ds, err := newDualStackTransport("127.0.0.1", true, false)
	if err != nil {
		t.Fatalf("newDualStackTransport: %v", err)
	}
	defer ds.close()

	hostAddr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: host.LocalPort()}
	type dualStreamResult struct {
		idx        int
		ok         bool
		errMsg     string
		finishedAt time.Time
		readErr    error
	}
	openChallenge := func(idx int) (*quic.Conn, *quic.Stream, *SPAKE2ClientState, []byte) {
		qConn, _, dErr := ds.dial(ctx, hostAddr, clientMutualTLSConfig(oldID, host.Fingerprint(), nil), defaultQUICConfig())
		if dErr != nil {
			t.Fatalf("dial %d: %v", idx, dErr)
		}
		st, sErr := qConn.OpenStreamSync(ctx)
		if sErr != nil {
			t.Fatalf("open stream %d: %v", idx, sErr)
		}
		if _, wErr := st.Write([]byte{streamTypePairEnroll}); wErr != nil {
			t.Fatalf("write type %d: %v", idx, wErr)
		}
		tlsState := qConn.ConnectionState().TLS
		ekm, eErr := tlsState.ExportKeyingMaterial(tlsExporterLabelPair, nil, 32)
		if eErr != nil {
			t.Fatalf("ekm %d: %v", idx, eErr)
		}
		nonce := NewNonceHex()
		pakeState, msgA, pErr := StartSPAKE2Client(pairSt2.PinCode, ekm, oldID.Fingerprint, host.Fingerprint(), nonce)
		if pErr != nil {
			t.Fatalf("StartSPAKE2Client %d: %v", idx, pErr)
		}
		if wErr := writePairFrame(st, PairEnrollRequest{
			AuthKind:    "pin",
			Protocol:    pairProtocolSPAKE2,
			DeviceName:  "Old-DualPath-Client",
			DeviceType:  "pc",
			ClientFP:    oldID.Fingerprint,
			ClientNonce: nonce,
			PakeMsgAHex: hex.EncodeToString(msgA),
		}); wErr != nil {
			t.Fatalf("write req %d: %v", idx, wErr)
		}
		var chal PairEnrollChallenge
		_ = st.SetReadDeadline(time.Now().Add(3 * time.Second))
		if rErr := readPairFrame(st, &chal); rErr != nil || !chal.OK {
			t.Fatalf("challenge %d failed: err=%v chal=%+v", idx, rErr, chal)
		}
		msgB, _ := hex.DecodeString(chal.PakeMsgBHex)
		hostConf, _ := hex.DecodeString(chal.HostConfirmHex)
		clientConf, fErr := pakeState.Finish(msgB, hostConf)
		if fErr != nil {
			t.Fatalf("pake finish %d: %v", idx, fErr)
		}
		return qConn, st, pakeState, clientConf
	}

	c0, s0, _, conf0 := openChallenge(0)
	defer c0.CloseWithError(0, "done")
	defer s0.Close()
	c1, s1, _, conf1 := openChallenge(1)
	defer c1.CloseWithError(0, "done")
	defer s1.Close()

	raceCh := make(chan dualStreamResult, 2)
	submitFinish := func(idx int, st *quic.Stream, conf []byte, delay time.Duration) {
		if delay > 0 {
			time.Sleep(delay)
		}
		if wErr := writePairFrame(st, PairEnrollFinish{ClientConfirmHex: hex.EncodeToString(conf)}); wErr != nil {
			raceCh <- dualStreamResult{idx: idx, readErr: wErr, finishedAt: time.Now()}
			return
		}
		var resp PairEnrollResponse
		_ = st.SetReadDeadline(time.Now().Add(4 * time.Second))
		rErr := readPairFrame(st, &resp)
		raceCh <- dualStreamResult{
			idx:        idx,
			ok:         rErr == nil && resp.OK,
			errMsg:     resp.Error,
			readErr:    rErr,
			finishedAt: time.Now(),
		}
	}
	go submitFinish(0, s0, conf0, 0)
	go submitFinish(1, s1, conf1, 25*time.Millisecond)

	rA := <-raceCh
	rB := <-raceCh
	if rA.readErr != nil || rB.readErr != nil {
		t.Fatalf("unexpected stream read error: rA=%+v rB=%+v", rA, rB)
	}
	var winner, loser dualStreamResult
	if rA.ok && !rB.ok {
		winner, loser = rA, rB
	} else if rB.ok && !rA.ok {
		winner, loser = rB, rA
	} else {
		t.Fatalf("expected strictly one winner and one loser: rA=%+v rB=%+v", rA, rB)
	}
	if !strings.Contains(loser.errMsg, "已被使用") {
		t.Fatalf("expected loser to report consumed error, got %+v", loser)
	}
	if loser.finishedAt.Before(winner.finishedAt.Add(-5 * time.Millisecond)) {
		t.Fatalf("expected host to finish writing winning PairEnrollResponse before sending consumed error to sibling stream (winner=%v loser=%v)",
			winner.finishedAt, loser.finishedAt)
	}
}

func TestPinPairingOverRelayOnlyPreservesRelayRouteUntilDelivered(t *testing.T) {
	srvToken := "relay-only-pin-srv-tok"
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      srvToken,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	// Proxy between PairHost and srv: strips direct host addresses from MsgPairPeerInfo so
	// direct P2P cannot bypass srv.pairRelays, forcing the entire SPAKE2 + large wallpaper
	// PairEnrollResponse flow through srv's relay forwarding path.
	cliSrvProxy, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP(cliSrvProxy): %v", err)
	}
	defer cliSrvProxy.Close()

	toSrvFromProxy, err := net.DialUDP("udp4", nil, srv.Addr())
	if err != nil {
		t.Fatalf("DialUDP(srv): %v", err)
	}
	defer toSrvFromProxy.Close()

	var cliAddrMu sync.Mutex
	var lastCliAddr *net.UDPAddr
	var relayModeQuerySeen atomic.Bool

	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, rErr := cliSrvProxy.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			cliAddrMu.Lock()
			lastCliAddr = copyUDPAddr(from)
			cliAddrMu.Unlock()
			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil && pkt.Type == MsgPairQuery && pkt.Mode == ModeRelay {
					relayModeQuerySeen.Store(true)
				}
			}
			_, _ = toSrvFromProxy.Write(buf[:n])
		}
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rErr := toSrvFromProxy.Read(buf)
			if rErr != nil {
				return
			}
			out := buf[:n]
			if isControlPacket(out) {
				if pkt, dErr := decodeControlPacket(out); dErr == nil {
					if pkt.Type == MsgPunchCoord {
						continue
					}
					if pkt.Type == MsgPairPeerInfo || pkt.Type == MsgPeerInfo || pkt.Type == MsgRegistered {
						pkt.LocalAddrs = nil
						pkt.Candidates = nil
						pkt.PeerPublic = ""
						pkt.Sig = ""
						SignControlPacket(&pkt, "ldq-server", srvToken)
						if encoded, eErr := encodeControlPacket(pkt); eErr == nil {
							out = encoded
						}
					}
				}
			}
			cliAddrMu.Lock()
			dst := copyUDPAddr(lastCliAddr)
			cliAddrMu.Unlock()
			if dst != nil {
				_, _ = cliSrvProxy.WriteToUDP(out, dst)
			}
		}
	}()

	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	bigPayload := bytes.Repeat([]byte{0x5A}, 110*1024)
	const bigHash = "relay-pin-110k-hash"

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		HostName:            "Mac-Relay-Pin-Host",
		ServerAddr:          srv.Addr().String(),
		Room:                "mac-relay-pin-room",
		Token:               "mac-relay-pin-secret",
		ServerToken:         srvToken,
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          true,
		LanPairPort:         -1,
		WallpaperProvider: func() ([]byte, string, error) {
			return bigPayload, bigHash, nil
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	host.ignorePunch = true
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	pairSt, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	res, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      t.TempDir(),
		DeviceName:       "HUAWEI",
		DeviceType:       "pc",
		PinCode:          pairSt.PinCode,
		RelayServers:     []RelayServerEntry{{Name: "Relay", Addr: cliSrvProxy.LocalAddr().String(), Token: srvToken}},
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		Timeout:          10 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost(PIN over relay only): %v", err)
	}
	if !relayModeQuerySeen.Load() {
		t.Fatalf("expected PairHost to fall back to ModeRelay MsgPairQuery through srv")
	}
	if res.HostFingerprint != host.Fingerprint() || res.Token != "mac-relay-pin-secret" || res.WallpaperHash != bigHash {
		t.Fatalf("unexpected relay PIN pair result: %+v", res)
	}
	if !host.trusted.IsAllowed(res.LocalFP) {
		t.Fatalf("expected paired client %s in host allowlist", res.LocalFP)
	}

	lookupKey := PairLookupKey(pairSt.PinCode)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		_, stillRegistered := srv.pairEntries[lookupKey]
		srv.mu.Unlock()
		if !stillRegistered {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	srv.mu.Lock()
	_, stillRegistered := srv.pairEntries[lookupKey]
	srv.mu.Unlock()
	if stillRegistered {
		t.Fatalf("expected host to cancel server pairEntries[%s] after client finished receiving response", lookupKey)
	}
}

func TestPairingAggressivePunchThroughSymNATOnP2POnlyServer(t *testing.T) {
	srvToken := "pair-agg-srv-tok"
	room := "pair-agg-room"

	srv, err := StartServer(ServerConfig{
		ListenAddr:      "127.0.0.1:0",
		ProbeListenAddr: "127.0.0.1:0",
		Token:           srvToken,
		DisableRelay:    true,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	srvMainAddr := normalizeUDPAddr(srv.Addr())
	echoAddr := "127.0.0.1:3389"

	// P_host proxy: forwards only host <-> server signaling (strips LocalAddrs so client only sees P_host's WAN addr)
	// and drops ALL non-server inbound datagrams to host's main socket, forcing aggressive host_pool + serveEphemeralPunchedSocket.
	pHostIn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen pHostIn: %v", err)
	}
	defer pHostIn.Close()
	pHostWan, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen pHostWan: %v", err)
	}
	defer pHostWan.Close()

	var pHostMu sync.Mutex
	var hostRealAddr *net.UDPAddr
	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostIn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			pHostMu.Lock()
			hostRealAddr = copyUDPAddr(norm)
			pHostMu.Unlock()
			if isControlPacket(buf[:n]) {
				if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil {
					if (pkt.Type == MsgPunchPing || pkt.Type == MsgPunchPong) && pkt.Mode != ModeRelay {
						continue
					}
					if pkt.Type == MsgRegister || pkt.Type == MsgPairRegister {
						pkt.LocalAddrs = nil
						SignControlPacket(&pkt, "ldq-server", srvToken)
						if raw, eErr := encodeControlPacket(pkt); eErr == nil {
							_, _ = pHostWan.WriteToUDP(raw, srvMainAddr)
						}
						continue
					}
				}
			}
			_, _ = pHostWan.WriteToUDP(buf[:n], srvMainAddr)
		}
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := pHostWan.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			norm := normalizeUDPAddr(remote)
			if norm == nil || !sameUDPAddrString(norm.String(), srvMainAddr.String()) {
				continue // Strictly block all direct Phase-1 client packets to host main socket.
			}
			pHostMu.Lock()
			dst := copyUDPAddr(hostRealAddr)
			pHostMu.Unlock()
			if dst != nil {
				_, _ = pHostIn.WriteToUDP(buf[:n], dst)
			}
		}
	}()

	hostDir := t.TempDir()
	host, err := StartHost(HostConfig{
		ServerAddr:          pHostIn.LocalAddr().String(),
		Room:                room,
		Token:               "host-room-tok",
		ServerToken:         srvToken,
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostDir,
		StrictMTLS:          true,
		UseUPnP:             false,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	regDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(regDeadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked(room)
		regOK := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if regOK {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Per-subtest symmetric NAT proxy in front of client signaling + NAT probes.
	startClientSymProxy := func() (srvProxyAddr string, stopFn func()) {
		pSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen pSrv: %v", err)
		}
		pSrvProbe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen pSrvProbe: %v", err)
		}
		natUp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("listen natUp: %v", err)
		}

		var proxyMu sync.Mutex
		var clientMainAddr *net.UDPAddr
		seenProbePorts := make(map[int]string)

		handleSigRelay := func(pkt *ControlPacket, raw []byte, norm *net.UDPAddr) {
			if pkt.Type == MsgJoin || pkt.Type == MsgPairQuery {
				proxyMu.Lock()
				clientMainAddr = copyUDPAddr(norm)
				proxyMu.Unlock()
				pkt.LocalAddrs = nil
				if pkt.Type == MsgJoin {
					SignControlPacket(pkt, "ldq-server", srvToken)
				}
				if out, eErr := encodeControlPacket(*pkt); eErr == nil {
					_, _ = natUp.WriteToUDP(out, srvMainAddr)
					return
				}
			}
			_, _ = natUp.WriteToUDP(raw, srvMainAddr)
		}

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := pSrv.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if !isControlPacket(buf[:n]) {
					continue
				}
				pkt, dErr := decodeControlPacket(buf[:n])
				if dErr != nil {
					continue
				}
				switch pkt.Type {
				case MsgJoin, MsgPairQuery, MsgPunchCoord:
					handleSigRelay(&pkt, buf[:n], norm)
				case MsgNatProbe:
					proxyMu.Lock()
					isMain := clientMainAddr != nil && norm.Port == clientMainAddr.Port
					obs := norm.String()
					if isMain || clientMainAddr == nil {
						clientMainAddr = copyUDPAddr(norm)
						obs = "127.0.0.1:20010"
					}
					proxyMu.Unlock()
					resp := ControlPacket{
						Type:        MsgNatProbeResp,
						Room:        pkt.Room,
						Observed:    obs,
						ServerAddrs: []string{pSrvProbe.LocalAddr().String()},
						Seq:         pkt.Seq,
						SentNs:      pkt.SentNs,
					}
					SignControlPacket(&resp, "ldq-server", srvToken)
					if raw, eErr := encodeControlPacket(resp); eErr == nil {
						_, _ = pSrv.WriteToUDP(raw, norm)
					}
				}
			}
		}()

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := pSrvProbe.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if !isControlPacket(buf[:n]) {
					continue
				}
				pkt, dErr := decodeControlPacket(buf[:n])
				if dErr != nil || pkt.Type != MsgNatProbe {
					continue
				}
				proxyMu.Lock()
				isMain := clientMainAddr != nil && norm.Port == clientMainAddr.Port
				var obs string
				if isMain {
					obs = "127.0.0.1:20035"
				} else if existing, ok := seenProbePorts[norm.Port]; ok {
					obs = existing
				} else if len(seenProbePorts) == 0 {
					// Extra step socket during detectNATWithFallback: non-sequential step => NATHardSym.
					obs = "127.0.0.1:20091"
					seenProbePorts[norm.Port] = obs
				} else {
					obs = norm.String()
					seenProbePorts[norm.Port] = obs
				}
				proxyMu.Unlock()
				resp := ControlPacket{
					Type:     MsgNatProbeResp,
					Room:     pkt.Room,
					Observed: obs,
					Seq:      pkt.Seq,
					SentNs:   pkt.SentNs,
				}
				SignControlPacket(&resp, "ldq-server", srvToken)
				if raw, eErr := encodeControlPacket(resp); eErr == nil {
					_, _ = pSrvProbe.WriteToUDP(raw, norm)
				}
			}
		}()

		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := natUp.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				norm := normalizeUDPAddr(remote)
				if norm == nil || !sameUDPAddrString(norm.String(), srvMainAddr.String()) {
					continue
				}
				proxyMu.Lock()
				dst := copyUDPAddr(clientMainAddr)
				proxyMu.Unlock()
				if dst == nil {
					continue
				}
				if isControlPacket(buf[:n]) {
					if pkt, dErr := decodeControlPacket(buf[:n]); dErr == nil &&
						(pkt.Type == MsgRegistered || pkt.Type == MsgPeerInfo || pkt.Type == MsgPairPeerInfo) {
						pkt.Observed = "127.0.0.1:20010"
						pkt.ServerAddrs = []string{pSrvProbe.LocalAddr().String()}
						SignControlPacket(&pkt, "ldq-server", srvToken)
						if raw, eErr := encodeControlPacket(pkt); eErr == nil {
							_, _ = pSrv.WriteToUDP(raw, dst)
						}
						continue
					}
				}
				_, _ = pSrv.WriteToUDP(buf[:n], dst)
			}
		}()

		return pSrv.LocalAddr().String(), func() {
			_ = pSrv.Close()
			_ = pSrvProbe.Close()
			_ = natUp.Close()
		}
	}

	t.Run("PIN_Over_SymNAT_P2POnly_HostPool", func(t *testing.T) {
		proxyAddr, stopProxy := startClientSymProxy()
		defer stopProxy()

		pairSt, err := host.StartPairing()
		if err != nil {
			t.Fatalf("StartPairing(PIN): %v", err)
		}
		res, pErr := PairHost(ctx, PairHostRequest{
			IdentityDir:      t.TempDir(),
			DeviceName:       "SymNAT-PIN-Phone",
			DeviceType:       "mobile",
			PinCode:          pairSt.PinCode,
			RelayServers:     []RelayServerEntry{{Addr: proxyAddr, Token: srvToken}},
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			Timeout:          12 * time.Second,
		})
		if pErr != nil {
			t.Fatalf("PairHost(PIN over symNAT + p2p-only) failed: %v", pErr)
		}
		if res.HostFingerprint != host.Fingerprint() || res.Room != room {
			t.Fatalf("unexpected PIN aggressive pairing result: fp=%q room=%q", res.HostFingerprint, res.Room)
		}
	})

	t.Run("QR_Over_SymNAT_P2POnly_HostPool", func(t *testing.T) {
		proxyAddr, stopProxy := startClientSymProxy()
		defer stopProxy()

		pairSt, err := host.StartPairing()
		if err != nil {
			t.Fatalf("StartPairing(QR): %v", err)
		}
		parsed, pErr := ParsePairURI(pairSt.URI)
		if pErr != nil {
			t.Fatalf("ParsePairURI: %v", pErr)
		}
		qrWithProxy := BuildPairURI(PairingStartOptions{
			HostName:        parsed.HostName,
			ServerAddr:      proxyAddr,
			Room:            parsed.Room,
			ServerToken:     parsed.ServerToken,
			HostFingerprint: parsed.HostFingerprint,
		}, parsed.QRSecret)
		res, err := PairHost(ctx, PairHostRequest{
			IdentityDir:      t.TempDir(),
			DeviceName:       "SymNAT-QR-Phone",
			DeviceType:       "mobile",
			QRURI:            qrWithProxy,
			ServerToken:      srvToken,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			Timeout:          12 * time.Second,
		})
		if err != nil {
			t.Fatalf("PairHost(QR over symNAT + p2p-only) failed: %v", err)
		}
		if res.HostFingerprint != host.Fingerprint() || res.Room != room {
			t.Fatalf("unexpected QR aggressive pairing result: fp=%q room=%q", res.HostFingerprint, res.Room)
		}
	})
}

func TestPairingTimeoutFriendlyErrorsNoDeadlineLeak(t *testing.T) {
	assertFriendlyNoDeadline := func(t *testing.T, err error, wantSubstr string) {
		t.Helper()
		if err == nil {
			t.Fatalf("expected non-nil error containing %q", wantSubstr)
		}
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "context deadline exceeded") || strings.Contains(low, "i/o timeout") {
			t.Fatalf("raw timeout error leaked to user: %q", err.Error())
		}
		if !strings.Contains(err.Error(), wantSubstr) {
			t.Fatalf("expected error containing %q, got %q", wantSubstr, err.Error())
		}
	}

	t.Run("NoServerConfigured", func(t *testing.T) {
		_, err := PairHost(context.Background(), PairHostRequest{
			IdentityDir:      t.TempDir(),
			DeviceName:       "Offline-Phone",
			PinCode:          "AB12CD34",
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			Timeout:          350 * time.Millisecond,
		})
		assertFriendlyNoDeadline(t, err, "未配置公网信令服务器")
	})

	t.Run("UnreachableServer", func(t *testing.T) {
		closedConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP: %v", err)
		}
		closedAddr := closedConn.LocalAddr().String()
		_ = closedConn.Close()

		_, pErr := PairHost(context.Background(), PairHostRequest{
			IdentityDir:      t.TempDir(),
			DeviceName:       "Phone",
			PinCode:          "AB12CD34",
			RelayServers:     []RelayServerEntry{{Addr: closedAddr, Token: "tok"}},
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			Timeout:          450 * time.Millisecond,
		})
		assertFriendlyNoDeadline(t, pErr, "无法连接配对信令服务器")
	})

	t.Run("ServerReachablePinNotFound", func(t *testing.T) {
		srvToken := "tok-pair-err-check"
		srv, err := StartServer(ServerConfig{
			ListenAddr:      "127.0.0.1:0",
			ProbeListenAddr: "127.0.0.1:0",
			Token:           srvToken,
			DisableRelay:    true,
		})
		if err != nil {
			t.Fatalf("StartServer: %v", err)
		}
		defer srv.Close()
		srvCtx, srvCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer srvCancel()
		go func() { _ = srv.Run(srvCtx) }()

		_, pErr := PairHost(context.Background(), PairHostRequest{
			IdentityDir:      t.TempDir(),
			DeviceName:       "Phone",
			PinCode:          "ZX98CV76",
			RelayServers:     []RelayServerEntry{{Addr: srv.Addr().String(), Token: srvToken}},
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			Timeout:          700 * time.Millisecond,
		})
		assertFriendlyNoDeadline(t, pErr, "未找到匹配该配对码的设备")
	})

	t.Run("P2POnlyNodeWithBlockedDirectUDP", func(t *testing.T) {
		blackhole, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP(blackhole): %v", err)
		}
		defer blackhole.Close()

		srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP(srvConn): %v", err)
		}
		defer srvConn.Close()
		srvToken := "p2p-only-err-tok"
		hostFP := strings.Repeat("E", 64)
		go func() {
			buf := make([]byte, 4096)
			for {
				n, remote, rErr := srvConn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				if !isControlPacket(buf[:n]) {
					continue
				}
				pkt, dErr := decodeControlPacket(buf[:n])
				if dErr != nil {
					continue
				}
				if pkt.Type == MsgPairQuery {
					resp := ControlPacket{
						Type:          MsgPairPeerInfo,
						Room:          "err-room",
						Role:          "host",
						Observed:      remote.String(),
						PeerPublic:    blackhole.LocalAddr().String(),
						PeerFP:        hostFP,
						Candidates:    []CandidateEndpoint{{Kind: RouteP2PV4, Addr: blackhole.LocalAddr().String()}},
						RelayDisabled: true,
						PairKey:       pkt.PairKey,
					}
					SignControlPacket(&resp, "ldq-server", srvToken)
					if out, eErr := encodeControlPacket(resp); eErr == nil {
						_, _ = srvConn.WriteToUDP(out, remote)
					}
				}
			}
		}()

		_, pErr := PairHost(context.Background(), PairHostRequest{
			IdentityDir:      t.TempDir(),
			DeviceName:       "Phone",
			PinCode:          "QWER1234",
			RelayServers:     []RelayServerEntry{{Addr: srvConn.LocalAddr().String(), Token: srvToken}},
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
			Timeout:          2400 * time.Millisecond,
		})
		assertFriendlyNoDeadline(t, pErr, "禁中继")
	})
}

func TestPinPairingSurvivesBeyondFiveSecondAuthTimerAndCapsOversizedWallpaper(t *testing.T) {
	echoAddr, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	oversizedRaw := bytes.Repeat([]byte{0x42}, 200*1024)
	host, err := StartHost(HostConfig{
		HostName:            "SlowRelayHost",
		Room:                "slow-pair-room",
		Token:               "slow-pair-secret",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		StrictMTLS:          true,
		LanPairPort:         -1,
		WallpaperProvider: func() ([]byte, string, error) {
			return oversizedRaw, "oversized-wp-hash", nil
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go func() { _ = host.Run(ctx) }()

	pairSt, err := host.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}

	clientID, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli.json"), "slow-pair-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	ds, err := newDualStackTransport("127.0.0.1", true, false)
	if err != nil {
		t.Fatalf("newDualStackTransport: %v", err)
	}
	defer ds.close()

	hostAddr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: host.LocalPort()}
	qConn, _, err := ds.dial(ctx, hostAddr, clientMutualTLSConfig(clientID, host.Fingerprint(), nil), defaultQUICConfig())
	if err != nil {
		t.Fatalf("dial host: %v", err)
	}
	defer qConn.CloseWithError(0, "done")

	st, err := qConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatalf("OpenStreamSync: %v", err)
	}
	defer st.Close()
	if _, err := st.Write([]byte{streamTypePairEnroll}); err != nil {
		t.Fatalf("write stream type: %v", err)
	}

	tlsState := qConn.ConnectionState().TLS
	ekm, err := tlsState.ExportKeyingMaterial(tlsExporterLabelPair, nil, 32)
	if err != nil {
		t.Fatalf("EKM: %v", err)
	}
	nonce := NewNonceHex()
	pakeState, msgA, err := StartSPAKE2Client(pairSt.PinCode, ekm, clientID.Fingerprint, host.Fingerprint(), nonce)
	if err != nil {
		t.Fatalf("StartSPAKE2Client: %v", err)
	}
	if err := writePairFrame(st, PairEnrollRequest{
		AuthKind:    "pin",
		Protocol:    pairProtocolSPAKE2,
		DeviceName:  "MacSlowLink",
		DeviceType:  "pc",
		ClientFP:    clientID.Fingerprint,
		ClientNonce: nonce,
		PakeMsgAHex: hex.EncodeToString(msgA),
	}); err != nil {
		t.Fatalf("write req: %v", err)
	}
	var chal PairEnrollChallenge
	_ = st.SetReadDeadline(time.Now().Add(4 * time.Second))
	if err := readPairFrame(st, &chal); err != nil || !chal.OK {
		t.Fatalf("read challenge failed: err=%v chal=%+v", err, chal)
	}
	msgB, _ := hex.DecodeString(chal.PakeMsgBHex)
	hostConf, _ := hex.DecodeString(chal.HostConfirmHex)
	clientConf, err := pakeState.Finish(msgB, hostConf)
	if err != nil {
		t.Fatalf("pake finish: %v", err)
	}

	// Cross the old 5s authTimer and 4s readPairFrame(&fin) boundaries to verify pairing succeeds cleanly.
	time.Sleep(5250 * time.Millisecond)

	if err := writePairFrame(st, PairEnrollFinish{ClientConfirmHex: hex.EncodeToString(clientConf)}); err != nil {
		t.Fatalf("write finish after 5.25s: %v", err)
	}
	var resp PairEnrollResponse
	_ = st.SetReadDeadline(time.Now().Add(6 * time.Second))
	if err := readPairFrame(st, &resp); err != nil {
		t.Fatalf("read PairEnrollResponse after 5.25s failed: %v", err)
	}
	if !resp.OK || resp.HostFingerprint != host.Fingerprint() {
		t.Fatalf("unexpected PairEnrollResponse: %+v", resp)
	}
	if resp.WallpaperBase64 != "" {
		t.Fatalf("expected oversized >180KB base64 wallpaper to be omitted in PairEnrollResponse, got len=%d", len(resp.WallpaperBase64))
	}
	if !host.trusted.IsAllowed(clientID.Fingerprint) {
		t.Fatalf("expected client %s in host allowlist", clientID.Fingerprint)
	}
}
