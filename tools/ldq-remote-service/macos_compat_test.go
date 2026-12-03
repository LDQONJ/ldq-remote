package tunnel

import (
	"context"
	"net"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestHostOSNormalizationAndStreamerBinaryNames(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"windows", "windows"},
		{"WIN32", "windows"},
		{" win ", "windows"},
		{"darwin", "darwin"},
		{"macOS", "darwin"},
		{"mac", "darwin"},
		{"OSX", "darwin"},
		{"linux", "linux"},
		{"freebsd", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeHostOS(tc.in); got != tc.want {
			t.Fatalf("NormalizeHostOS(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if got := CurrentHostOS(); got != NormalizeHostOS(runtime.GOOS) {
		t.Fatalf("CurrentHostOS() = %q, want %q", got, NormalizeHostOS(runtime.GOOS))
	}

	if got := streamerBinaryCandidateNames("windows"); !reflect.DeepEqual(got, []string{"ldq-remote-streamer.exe", "ldq-streamer.exe"}) {
		t.Fatalf("windows streamer candidates = %v", got)
	}
	if got := streamerBinaryCandidateNames("darwin"); !reflect.DeepEqual(got, []string{"ldq-remote-streamer", "ldq-streamer"}) {
		t.Fatalf("darwin streamer candidates = %v", got)
	}
}

func TestHostOSPropagationAcrossProbePairAndPrivacy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "hos-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	// 1) Verify server stores HostOS on MsgRegister, redacts it when PeerFP is omitted,
	// and propagates arbitrary HostOS (e.g. "darwin") to authenticated probes.
	hostSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP host: %v", err)
	}
	defer hostSock.Close()
	cliSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP client: %v", err)
	}
	defer cliSock.Close()

	macHostFP := strings.Repeat("12", 32)
	cliFP := strings.Repeat("34", 32)
	reg := ControlPacket{
		Type:          MsgRegister,
		Room:          "mac-room",
		Role:          "host",
		CertFP:        macHostFP,
		HostName:      "MacBook-Pro",
		HostOS:        "darwin",
		WallpaperHash: "wpabcd",
	}
	SignControlPacket(&reg, "ldq-server", "hos-srv-secret")
	rawReg, _ := encodeControlPacket(reg)
	_, _ = hostSock.WriteToUDP(rawReg, srv.Addr())
	time.Sleep(50 * time.Millisecond)

	// Unauthenticated query (without PeerFP) must redact HostOS alongside HostName/WallpaperHash.
	qNoFP := ControlPacket{Type: MsgHostStatusQuery, Room: "mac-room", Role: "client", CertFP: cliFP, Seq: 1}
	SignControlPacket(&qNoFP, "ldq-server", "hos-srv-secret")
	rawQ, _ := encodeControlPacket(qNoFP)
	_, _ = cliSock.WriteToUDP(rawQ, srv.Addr())

	buf := make([]byte, 4096)
	_ = cliSock.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := cliSock.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("ReadFromUDP unauthenticated reply: %v", err)
	}
	repNoFP, err := decodeControlPacket(buf[:n])
	if err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if !repNoFP.Online || repNoFP.HostOS != "" || repNoFP.HostName != "" {
		t.Fatalf("expected HostOS/HostName redacted when PeerFP is empty, got %+v", repNoFP)
	}

	// Authenticated ProbeRemoteHosts against the same room returns HostOS="darwin".
	clientDir := t.TempDir()
	probes := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:        "mac-prof",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             "mac-room",
			Token:            "hos-srv-secret",
			PeerFingerprint:  macHostFP,
			IdentityDir:      clientDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		},
	})
	if len(probes) != 1 || !probes[0].Online || probes[0].HostOS != "darwin" || probes[0].HostName != "MacBook-Pro" {
		t.Fatalf("expected ProbeRemoteHosts to report online darwin MacBook-Pro, got %+v", probes)
	}

	// 2) Verify live HostService advertises CurrentHostOS() during pairing and probes.
	echoAddr, stopEcho := startLoopbackEchoServer(t)
	defer stopEcho()

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "live-hos-room",
		HostName:            "LIVE-HOST",
		Token:               "hos-srv-secret",
		TargetAddr:          echoAddr,
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		StrictMTLS:          true,
		LanPairPort:         -1,
		STUNProbeAddrs:      []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	waitDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitDeadline) {
		srv.mu.Lock()
		rm := srv.rooms["live-hos-room"]
		ready := rm != nil && rm.host != nil
		srv.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	pairSt, err := hostSvc.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	pairRes, err := PairHost(ctx, PairHostRequest{
		IdentityDir:      clientDir,
		DeviceName:       "Tester",
		PinCode:          pairSt.PinCode,
		ServerAddr:       srv.Addr().String(),
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		Timeout:          6 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost: %v", err)
	}
	if pairRes.HostOS != CurrentHostOS() {
		t.Fatalf("PairHostResult.HostOS = %q, want %q", pairRes.HostOS, CurrentHostOS())
	}
}

func TestLaunchdPlistRoundTripWithSpecialChars(t *testing.T) {
	exe := `/Applications/LDQ Remote & Co.app/Contents/MacOS/ldq-remote-service`
	args := []string{
		"service",
		"run",
		"-room=team <alpha>",
		`-state-dir=/Users/demo/Library/Application Support/ldq-remote`,
	}
	logPath := `/Users/demo/Library/Application Support/ldq-remote/service & host.log`

	raw, err := RenderLaunchAgentPlist(LaunchdAgentLabel, exe, args, logPath)
	if err != nil {
		t.Fatalf("RenderLaunchAgentPlist: %v", err)
	}

	label, progArgs, parsedLog, err := ParseLaunchAgentPlist(raw)
	if err != nil {
		t.Fatalf("ParseLaunchAgentPlist: %v\n%s", err, string(raw))
	}
	if label != LaunchdAgentLabel {
		t.Fatalf("label = %q, want %q", label, LaunchdAgentLabel)
	}
	wantArgs := append([]string{exe}, args...)
	if !reflect.DeepEqual(progArgs, wantArgs) {
		t.Fatalf("programArgs = %#v, want %#v", progArgs, wantArgs)
	}
	if parsedLog != logPath {
		t.Fatalf("logPath = %q, want %q", parsedLog, logPath)
	}

	cmdLine := FormatServiceCommandLine(progArgs)
	if parsed, ok := ParseServiceBinaryCommand(cmdLine); !ok || parsed.Room != "team <alpha>" {
		t.Fatalf("ParseServiceBinaryCommand roundtrip failed: ok=%v parsed=%+v cmd=%q", ok, parsed, cmdLine)
	}
}

func TestMacKeymapBijectionAndSwapCmdCtrl(t *testing.T) {
	seenWin := make(map[WindowsScancode]struct{}, len(baseKeymapEntries))
	seenMac := make(map[uint16]struct{}, len(baseKeymapEntries))
	for _, entry := range baseKeymapEntries {
		if _, dup := seenWin[entry.win]; dup {
			t.Fatalf("duplicate Windows scancode in baseKeymapEntries: %+v", entry.win)
		}
		if _, dup := seenMac[entry.mac]; dup {
			t.Fatalf("duplicate macOS keyCode in baseKeymapEntries: 0x%02X", entry.mac)
		}
		seenWin[entry.win] = struct{}{}
		seenMac[entry.mac] = struct{}{}

		gotMac, ok := WindowsScancodeToMacKeyCode(entry.win.Code, entry.win.Extended, false)
		if !ok || gotMac != entry.mac {
			t.Fatalf("WindowsScancodeToMacKeyCode(%+v) = (0x%02X, %v), want 0x%02X", entry.win, gotMac, ok, entry.mac)
		}
		gotCode, gotExt, ok2 := MacKeyCodeToWindowsScancode(entry.mac, false)
		if !ok2 || gotCode != entry.win.Code || gotExt != entry.win.Extended {
			t.Fatalf("MacKeyCodeToWindowsScancode(0x%02X) = (0x%02X, %v, %v), want %+v", entry.mac, gotCode, gotExt, ok2, entry.win)
		}
	}

	// Verify swapCmdCtrl toggles Left/Right Ctrl <-> Command.
	if mac, ok := WindowsScancodeToMacKeyCode(0x1D, false, true); !ok || mac != 0x37 {
		t.Fatalf("LCtrl with swapCmdCtrl should map to kVK_Command (0x37), got 0x%02X ok=%v", mac, ok)
	}
	if mac, ok := WindowsScancodeToMacKeyCode(0x5B, true, true); !ok || mac != 0x3B {
		t.Fatalf("LWin with swapCmdCtrl should map to kVK_Control (0x3B), got 0x%02X ok=%v", mac, ok)
	}
	if code, ext, ok := MacKeyCodeToWindowsScancode(0x37, true); !ok || code != 0x1D || ext {
		t.Fatalf("kVK_Command with swapCmdCtrl should map to LCtrl (0x1D, false), got (0x%02X, %v, %v)", code, ext, ok)
	}
	if code, ext, ok := MacKeyCodeToWindowsScancode(0x3B, true); !ok || code != 0x5B || !ext {
		t.Fatalf("kVK_Control with swapCmdCtrl should map to LWin (0x5B, true), got (0x%02X, %v, %v)", code, ext, ok)
	}
}
