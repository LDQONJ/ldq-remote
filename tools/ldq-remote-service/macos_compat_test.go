package tunnel

import (
	"context"
	"net"
	"os"
	"path/filepath"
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
		rm := srv.roomByNameLocked("live-hos-room")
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

	// Verify MsgPunchPong reply carries CurrentHostOS() and RemoteControllerInfo preserves HostOS.
	info := RemoteControllerInfo{
		SessionID:  "s-mac",
		ClientFP:   "0011223344556677",
		DeviceName: "MacBook-Pro",
		DeviceType: "pc",
		HostOS:     "darwin",
		Protocol:   "stream",
	}
	ctrlID := "mac-ctrl-fp"
	hostSvc.clientMetaMu.Lock()
	if hostSvc.clientMetaByFP == nil {
		hostSvc.clientMetaByFP = make(map[string]hostClientMeta)
	}
	hostSvc.clientMetaByFP[NormalizeFingerprint(ctrlID)] = hostClientMeta{
		DeviceName: info.DeviceName,
		DeviceType: info.DeviceType,
		HostOS:     info.HostOS,
	}
	hostSvc.clientMetaMu.Unlock()
	sid := hostSvc.registerControlSession(nil, ctrlID, "stream", nil, nil)
	snap := hostSvc.SnapshotControlStatus()
	hostSvc.unregisterControlSession(sid)
	if len(snap) != 1 || snap[0].HostOS != "darwin" {
		t.Fatalf("expected SnapshotControlStatus to preserve HostOS=darwin, got %+v", snap)
	}

	// Verify ClientSession.Status().PeerHostOS + Relay-only ProbeRemoteHosts via CtrlStatusBlob E2E metadata.
	cliSess, err := StartClient(ctx, ClientConfig{
		ServerAddr:       srv.Addr().String(),
		Room:             "live-hos-room",
		Token:            "hos-srv-secret",
		Mode:             ModeRelay,
		IdentityDir:      clientDir,
		PeerFingerprint:  pairRes.HostFingerprint,
		DeviceName:       "Tab-Tester",
		DeviceType:       "android",
		BindIP:           "127.0.0.1",
		LanDiscoveryPort: -1,
		PunchTimeout:     1500 * time.Millisecond,
		STUNProbeAddrs:   []string{},
	})
	if err != nil {
		t.Fatalf("StartClient relay: %v", err)
	}
	if st := cliSess.Status(); st.PeerHostOS != CurrentHostOS() {
		_ = cliSess.Close()
		t.Fatalf("ClientSession.Status().PeerHostOS = %q, want %q", st.PeerHostOS, CurrentHostOS())
	}
	_ = cliSess.Close()

	// Verify ProbeRemoteHosts recovers HostOS via CtrlStatusBlob even in Mode=RELAY_ONLY
	// and when srv HostStatusReply.HostOS was stripped by a legacy relay node.
	srv.mu.Lock()
	if rm := srv.roomByNameLocked("live-hos-room"); rm != nil && rm.host != nil {
		rm.host.hostOS = ""
	}
	srv.mu.Unlock()
	relayProbes := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:        "probe-csb",
			TransportMode:    "RELAY_ONLY",
			ServerAddr:       srv.Addr().String(),
			Room:             "live-hos-room",
			Token:            "hos-srv-secret",
			PeerFingerprint:  pairRes.HostFingerprint,
			IdentityDir:      clientDir,
			BindIP:           "127.0.0.1",
			LanDiscoveryPort: -1,
		},
	})
	if len(relayProbes) != 1 || !relayProbes[0].Online || relayProbes[0].HostOS != CurrentHostOS() {
		t.Fatalf("expected CtrlStatusBlob probe to recover HostOS=%q even with legacy relay, got %+v", CurrentHostOS(), relayProbes)
	}

	// Verify BeginHostUpdate marks relay registration as shutting-down/updating so probes do not report false Online=true.
	hostSvc.BeginHostUpdate()
	deadline := time.Now().Add(2 * time.Second)
	for {
		updatingProbes := ProbeRemoteHosts(ctx, []HostProbeTarget{
			{
				ProfileID:        "probe-updating",
				TransportMode:    "AUTO",
				ServerAddr:       srv.Addr().String(),
				Room:             "live-hos-room",
				Token:            "hos-srv-secret",
				PeerFingerprint:  pairRes.HostFingerprint,
				IdentityDir:      clientDir,
				BindIP:           "127.0.0.1",
				LanDiscoveryPort: -1,
			},
		})
		if len(updatingProbes) == 1 && !updatingProbes[0].Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected updating host probe to report Online=false, got %+v", updatingProbes)
		}
		time.Sleep(50 * time.Millisecond)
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

	multiRaw, err := RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                   LaunchdSessionAgentLabel,
		ExePath:                 "/Library/Application Support/ldq-remote/bin/ldq-remote-service",
		Args:                    []string{"session-agent", "-state-dir=" + DarwinSystemStateDir},
		LogPath:                 DarwinSystemAgentLogPath,
		RunAtLoad:               true,
		KeepAlive:               true,
		LimitLoadToSessionTypes: []string{"LoginWindow", "Aqua"},
	})
	if err != nil {
		t.Fatalf("RenderLaunchAgentPlistWithOptions multi-session: %v", err)
	}
	multiMeta, err := ParseLaunchAgentPlistFull(multiRaw)
	if err != nil {
		t.Fatalf("ParseLaunchAgentPlistFull multi-session: %v\n%s", err, string(multiRaw))
	}
	if !reflect.DeepEqual(multiMeta.LimitLoadToSessionTypes, []string{"LoginWindow", "Aqua"}) {
		t.Fatalf("LimitLoadToSessionTypes = %#v, want [LoginWindow Aqua]", multiMeta.LimitLoadToSessionTypes)
	}
	if !multiMeta.RunAtLoad || !multiMeta.KeepAlive {
		t.Fatalf("expected RunAtLoad=true KeepAlive=true, got %+v", multiMeta)
	}

	opts := ServiceInstallOptions{
		ServerAddr:       "relay.example.com:34880",
		Room:             "mac-mini",
		Token:            "tok",
		StateDir:         DarwinSystemStateDir,
		DefaultLoginUser: "demo-user",
		DarwinAppExeDir:  "/Applications/LDQ远程.app/Contents/MacOS",
	}
	builtArgs, err := BuildServiceRunArgs(opts)
	if err != nil {
		t.Fatalf("BuildServiceRunArgs: %v", err)
	}
	parsedBack := ParseServiceRunArgs(builtArgs[2:])
	if parsedBack.DefaultLoginUser != "demo-user" || parsedBack.DarwinAppExeDir != "/Applications/LDQ远程.app/Contents/MacOS" {
		t.Fatalf("darwin meta roundtrip mismatch: %+v", parsedBack)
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

func TestLaunchdPlistOptionsAndParseFull(t *testing.T) {
	exe := `/Applications/LDQ远程.app/Contents/MacOS/ldq-remote`
	rawDesktop, err := RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                  "com.ldq.remote.desktop",
		ExePath:                exe,
		Args:                   []string{"-minimized"},
		RunAtLoad:              true,
		KeepAlive:              false,
		LimitLoadToSessionType: "Aqua",
	})
	if err != nil {
		t.Fatalf("RenderLaunchAgentPlistWithOptions(desktop): %v", err)
	}
	metaDesktop, err := ParseLaunchAgentPlistFull(rawDesktop)
	if err != nil {
		t.Fatalf("ParseLaunchAgentPlistFull(desktop): %v\n%s", err, string(rawDesktop))
	}
	if !metaDesktop.HasRunAtLoad || !metaDesktop.RunAtLoad {
		t.Fatalf("expected RunAtLoad=true, got %+v", metaDesktop)
	}
	if !metaDesktop.HasKeepAlive || metaDesktop.KeepAlive {
		t.Fatalf("expected KeepAlive=false for desktop tray app, got %+v", metaDesktop)
	}
	if metaDesktop.LimitLoadToSessionType != "Aqua" {
		t.Fatalf("expected LimitLoadToSessionType=Aqua, got %q", metaDesktop.LimitLoadToSessionType)
	}
	if want := []string{exe, "-minimized"}; !reflect.DeepEqual(metaDesktop.ProgramArgs, want) {
		t.Fatalf("ProgramArgs = %#v, want %#v", metaDesktop.ProgramArgs, want)
	}

	rawManualSvc, err := RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                  LaunchdAgentLabel,
		ExePath:                `/Applications/LDQ远程.app/Contents/MacOS/ldq-remote-service`,
		Args:                   []string{"service", "run"},
		RunAtLoad:              false,
		KeepAlive:              false,
		LimitLoadToSessionType: "Aqua",
	})
	if err != nil {
		t.Fatalf("RenderLaunchAgentPlistWithOptions(manual svc): %v", err)
	}
	metaSvc, err := ParseLaunchAgentPlistFull(rawManualSvc)
	if err != nil {
		t.Fatalf("ParseLaunchAgentPlistFull(manual svc): %v", err)
	}
	if !metaSvc.HasRunAtLoad || metaSvc.RunAtLoad || !metaSvc.HasKeepAlive || metaSvc.KeepAlive {
		t.Fatalf("expected RunAtLoad=false KeepAlive=false, got %+v", metaSvc)
	}
}

func TestParseLaunchdPrintDisabledAndJobPID(t *testing.T) {
	disabledSample := `
disabled services = {
	"com.ldq.remote.desktop" => disabled
	"com.ldq.remote.service" => enabled
}
`
	if found, disabled := ParseLaunchdPrintDisabled(disabledSample, "com.ldq.remote.desktop"); !found || !disabled {
		t.Fatalf("expected desktop agent found+disabled, got found=%v disabled=%v", found, disabled)
	}
	if found, disabled := ParseLaunchdPrintDisabled(disabledSample, "com.ldq.remote.service"); !found || disabled {
		t.Fatalf("expected service agent found+enabled, got found=%v disabled=%v", found, disabled)
	}
	if found, disabled := ParseLaunchdPrintDisabled(disabledSample, "com.example.other"); found || disabled {
		t.Fatalf("expected missing agent not found, got found=%v disabled=%v", found, disabled)
	}

	printSample := `
gui/502/com.ldq.remote.service = {
	state = running
	pid = 55562
}
`
	if got := ParseLaunchdJobPID(printSample); got != 55562 {
		t.Fatalf("ParseLaunchdJobPID = %d, want 55562", got)
	}
}

func TestServiceRuntimeConfigEqual(t *testing.T) {
	base := ServiceConfig{
		ServerAddr: "203.0.113.10:34880",
		Room:       "mac-host",
		Token:      "secret",
	}
	bootChanged := base
	bootChanged.DisableBootAutostart = true
	bootChanged.DelayedAutoStart = true
	if !ServiceRuntimeConfigEqual(base, bootChanged) {
		t.Fatalf("expected boot autostart/delay flags not to count as runtime config drift")
	}
	roomChanged := base
	roomChanged.Room = "mac-host-2"
	if ServiceRuntimeConfigEqual(base, roomChanged) {
		t.Fatalf("expected different Room to return false")
	}
}

func TestLaunchdPlistAssociatedBundlesAndNoLogPath(t *testing.T) {
	loginRaw, err := RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                       LaunchdLoginWindowAgentLabel,
		ExePath:                     "/Library/Application Support/ldq-remote/bin/ldq-remote-service",
		Args:                        []string{"session-agent", "-session-type=LoginWindow", "-state-dir=" + DarwinSystemStateDir},
		RunAtLoad:                   true,
		KeepAlive:                   true,
		LimitLoadToSessionTypes:     []string{"LoginWindow"},
		AssociatedBundleIdentifiers: []string{DarwinDesktopBundleID},
	})
	if err != nil {
		t.Fatalf("RenderLaunchAgentPlistWithOptions(loginagent): %v", err)
	}
	if strings.Contains(string(loginRaw), "StandardOutPath") || strings.Contains(string(loginRaw), "StandardErrorPath") {
		t.Fatalf("expected loginagent plist to omit stdout/stderr paths to avoid EX_CONFIG across UIDs:\n%s", string(loginRaw))
	}
	meta, err := ParseLaunchAgentPlistFull(loginRaw)
	if err != nil {
		t.Fatalf("ParseLaunchAgentPlistFull(loginagent): %v", err)
	}
	if meta.LogPath != "" {
		t.Fatalf("expected empty LogPath, got %q", meta.LogPath)
	}
	if !reflect.DeepEqual(meta.AssociatedBundleIdentifiers, []string{DarwinDesktopBundleID}) {
		t.Fatalf("AssociatedBundleIdentifiers = %#v, want [%s]", meta.AssociatedBundleIdentifiers, DarwinDesktopBundleID)
	}
	if !reflect.DeepEqual(meta.LimitLoadToSessionTypes, []string{"LoginWindow"}) {
		t.Fatalf("LimitLoadToSessionTypes = %#v, want [LoginWindow]", meta.LimitLoadToSessionTypes)
	}
}

func TestResolveDarwinInstallAppDir(t *testing.T) {
	root := t.TempDir()
	newMacOSDir := filepath.Join(root, "Applications", "LDQ远程.app", "Contents", "MacOS")
	oldMacOSDir := filepath.Join(root, "Downloads", "LDQ远程.app", "Contents", "MacOS")
	sysBinDir := filepath.Join(root, "Library", "Application Support", "ldq-remote", "bin")
	if err := os.MkdirAll(newMacOSDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(oldMacOSDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sysBinDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeDummy := func(path string) {
		if err := os.WriteFile(path, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeDummy(filepath.Join(newMacOSDir, "ldq-remote"))
	newSvcExe := filepath.Join(newMacOSDir, "ldq-remote-service")
	writeDummy(newSvcExe)
	writeDummy(filepath.Join(oldMacOSDir, "ldq-remote"))
	sysSvcExe := filepath.Join(sysBinDir, "ldq-remote-service")
	writeDummy(sysSvcExe)

	// 1. Invoked from the relocated/upgraded .app bundle -> overrides stale old Downloads path.
	if got := resolveDarwinInstallAppDir(oldMacOSDir, newSvcExe, oldMacOSDir); got != newMacOSDir {
		t.Fatalf("resolveDarwinInstallAppDir(bundle selfExe) = %q, want %q", got, newMacOSDir)
	}

	// 2. Invoked from system /Library bin dir -> keeps valid explicit .app directory.
	if got := resolveDarwinInstallAppDir(oldMacOSDir, sysSvcExe, ""); got != oldMacOSDir {
		t.Fatalf("resolveDarwinInstallAppDir(system selfExe, valid explicit) = %q, want %q", got, oldMacOSDir)
	}

	// 3. Deleted explicit directory -> falls back to discoveredDir.
	deletedDir := filepath.Join(root, "Deleted", "LDQ远程.app", "Contents", "MacOS")
	if got := resolveDarwinInstallAppDir(deletedDir, sysSvcExe, newMacOSDir); got != newMacOSDir {
		t.Fatalf("resolveDarwinInstallAppDir(deleted explicit) = %q, want %q", got, newMacOSDir)
	}

	// 4. Bundle with streamer placed in Contents/Helpers satisfies darwinAppExeDirHasBundleBinaries.
	helpersBundle := filepath.Join(root, "HelpersOnly", "LDQ远程.app", "Contents")
	helpersMacOS := filepath.Join(helpersBundle, "MacOS")
	helpersDir := filepath.Join(helpersBundle, "Helpers")
	if err := os.MkdirAll(helpersMacOS, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(helpersDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeDummy(filepath.Join(helpersDir, "ldq-remote-streamer"))
	if !darwinAppExeDirHasBundleBinaries(helpersMacOS) {
		t.Fatalf("expected darwinAppExeDirHasBundleBinaries(%q) to detect Contents/Helpers/ldq-remote-streamer", helpersMacOS)
	}
	cands := appendDarwinHelperBinaryCandidates(nil, helpersMacOS, "ldq-remote-streamer")
	wantHelper := filepath.Join(helpersDir, "ldq-remote-streamer")
	if len(cands) != 2 || cands[0] != wantHelper || cands[1] != filepath.Join(helpersMacOS, "ldq-remote-streamer") {
		t.Fatalf("appendDarwinHelperBinaryCandidates = %v, want [%q %q]", cands, wantHelper, filepath.Join(helpersMacOS, "ldq-remote-streamer"))
	}

	// 5. Nested helper app bundle (Contents/Helpers/LDQ远程后台服务.app) resolves back to main app Contents/MacOS.
	svcAppBundle := filepath.Join(newMacOSDir, "..", "Helpers", DarwinServiceHelperAppName)
	svcAppMacOS := filepath.Join(svcAppBundle, "Contents", "MacOS")
	if err := os.MkdirAll(svcAppMacOS, 0o755); err != nil {
		t.Fatal(err)
	}
	svcHelperExe := filepath.Join(svcAppMacOS, "ldq-remote-service")
	writeDummy(svcHelperExe)
	writeDummy(filepath.Join(svcAppBundle, "Contents", "Info.plist"))

	if got := resolveDarwinMainAppMacOSDir(svcHelperExe); filepath.Clean(got) != filepath.Clean(newMacOSDir) {
		t.Fatalf("resolveDarwinMainAppMacOSDir(svcHelperExe) = %q, want %q", got, newMacOSDir)
	}
	if got := resolveDarwinServiceBundleAppPath(svcHelperExe); filepath.Clean(got) != filepath.Clean(svcAppBundle) {
		t.Fatalf("resolveDarwinServiceBundleAppPath(svcHelperExe) = %q, want %q", got, svcAppBundle)
	}
	if got := resolveDarwinServiceBundleAppPath(filepath.Join(newMacOSDir, "ldq-remote-service")); filepath.Clean(got) != filepath.Clean(svcAppBundle) {
		t.Fatalf("resolveDarwinServiceBundleAppPath(mainMacOS svc) = %q, want %q", got, svcAppBundle)
	}
	if got := resolveDarwinInstallAppDir(oldMacOSDir, svcHelperExe, ""); filepath.Clean(got) != filepath.Clean(newMacOSDir) {
		t.Fatalf("resolveDarwinInstallAppDir(svcHelperExe) = %q, want %q", got, newMacOSDir)
	}
}

func TestResolveUserConfigBaseDirIgnoresRootPollutedHome(t *testing.T) {
	got := resolveUserConfigBaseDir(
		"darwin",
		503,
		"/var/root",
		"/Users/alice",
		"/var/root/Library/Application Support",
	)
	want := defaultUserConfigDirForHome("darwin", "/Users/alice")
	if got != want {
		t.Fatalf("resolveUserConfigBaseDir(darwin, polluted /var/root) = %q, want %q", got, want)
	}

	gotCustom := resolveUserConfigBaseDir(
		"darwin",
		503,
		"/tmp/custom-home",
		"/Users/alice",
		"/tmp/custom-home/Library/Application Support",
	)
	if gotCustom != "/tmp/custom-home/Library/Application Support" {
		t.Fatalf("resolveUserConfigBaseDir(custom test HOME) = %q", gotCustom)
	}
}
