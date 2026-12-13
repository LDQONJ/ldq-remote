//go:build windows

package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWatchStopEventHandleTriggersCancel(t *testing.T) {
	evt, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	defer windows.CloseHandle(evt)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	WatchStopEventHandle(ctx, uint64(evt), cancel)

	if err := SignalEventHandle(uint64(evt)); err != nil {
		t.Fatalf("SignalEventHandle: %v", err)
	}

	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatalf("expected WatchStopEventHandle to cancel context on SetEvent")
	}
}

func TestHostSASEventInterceptsCtrlAltDelOverQUIC(t *testing.T) {
	sasEvt, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		t.Fatalf("CreateEvent(sas): %v", err)
	}
	defer windows.CloseHandle(sasEvt)

	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: "tok"})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock streamer: %v", err)
	}
	defer ln.Close()

	forwardedCh := make(chan byte, 4)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = writeFramedPacket(conn, 0x03, []byte{0x07, 0x80, 0x04, 0x38, 0x07, 0x80, 0x04, 0x38, 60, 1})
		for {
			mt, pl, err := readFramedPacket(conn)
			if err != nil {
				return
			}
			if mt == streamMsgSpecialAction && len(pl) > 0 {
				forwardedCh <- pl[0]
			}
		}
	}()

	host, err := StartHost(HostConfig{
		ServerAddr:          srv.Addr().String(),
		Room:                "win-sas",
		Token:               "tok",
		StreamTargetAddr:    ln.Addr().String(),
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		SASEventHandle:      uint64(sasEvt),
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	cli, err := StartClient(ctx, ClientConfig{
		ServerAddr:         srv.Addr().String(),
		Room:               "win-sas",
		Token:              "tok",
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		BindIP:             "127.0.0.1",
		IdentityDir:        t.TempDir(),
		PunchTimeout:       time.Second,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer cli.Close()

	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(cli.LocalStreamPort())), 3*time.Second)
	if err != nil {
		t.Fatalf("dial stream: %v", err)
	}
	defer c.Close()

	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	mt, _, err := readFramedPacket(c)
	if err != nil || mt != 0x03 {
		t.Fatalf("expected initial MSG_VIDEO_INFO, got mt=%d err=%v", mt, err)
	}

	_ = writeFramedPacket(c, streamMsgSpecialAction, []byte{streamSpecialCtrlAltDel})
	_ = writeFramedPacket(c, streamMsgSpecialAction, []byte{0x01})

	res, wErr := windows.WaitForSingleObject(sasEvt, 3000)
	if wErr != nil || res != windows.WAIT_OBJECT_0 {
		t.Fatalf("expected sasEvt signaled on Ctrl+Alt+Del, res=%d err=%v", res, wErr)
	}

	select {
	case act := <-forwardedCh:
		if act != 0x01 {
			t.Fatalf("expected Win tap 0x01 (Ctrl+Alt+Del should stay intercepted), got %d", act)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for Win tap pass-through")
	}
}

func TestBuildEscapedCommandLineAndSignalZero(t *testing.T) {
	cmd := buildEscapedCommandLine(
		`C:\Program Files\LDQ\ldq-tunnel.exe`,
		[]string{"host", "-state-dir=C:\\Data Dir\\ldq", `-token=a"b`},
	)
	if !strings.Contains(cmd, `"C:\Program Files\LDQ\ldq-tunnel.exe"`) {
		t.Fatalf("expected quoted exe path, got %q", cmd)
	}
	if !strings.Contains(cmd, `"-state-dir=C:\Data Dir\ldq"`) {
		t.Fatalf("expected escaped state-dir arg, got %q", cmd)
	}
	if err := SignalEventHandle(0); err == nil {
		t.Fatalf("expected error for zero event handle")
	}

	modes := DefaultCustomVddModes()
	if len(modes) != 5 || modes[0].Width != 3840 || modes[0].Height != 2160 {
		t.Fatalf("unexpected DefaultCustomVddModes: %+v", modes)
	}
	mttModes := DefaultCustomMttVddModes()
	if len(mttModes) != 5 || mttModes[4].Width != 1280 || mttModes[4].Height != 720 {
		t.Fatalf("unexpected DefaultCustomMttVddModes: %+v", mttModes)
	}
}

func TestServiceConfigParsingAndAtomicPersistence(t *testing.T) {
	dir := t.TempDir()
	fpA := "98F0DD3E29444364BC48EF28B4515334E33EDE8D3252EEF3C5B2900F98F45F04"
	fpB := "FDE5918E77273FDF60D6B6E38A2E8F8AA529CEFD8E58AD8B62B58AA808C669A7"
	cmdLine := fmt.Sprintf(
		`"C:\Program Files\LDQ Remote\ldq-remote-service.exe" service run -server=203.0.113.10:34880 -room=win-pc -target=127.0.0.1:3389 -stream-target=127.0.0.1:34890 -bind=192.168.1.20 -upnp=true -no-auto-streamer=false -state-dir="%s" -strict-mtls=true -auto-pin=true -token=secretTok -allow-client=%s,%s`,
		dir, fpA, fpB,
	)

	cfg, ok := ParseServiceBinaryCommand(cmdLine)
	if !ok {
		t.Fatalf("ParseServiceBinaryCommand returned false")
	}
	if cfg.ServerAddr != "203.0.113.10:34880" || cfg.Room != "win-pc" || cfg.BindIP != "192.168.1.20" {
		t.Fatalf("unexpected parsed fields: %+v", cfg)
	}
	if !cfg.StrictMTLS || !cfg.UseUPnP || !cfg.AutoPinClients || cfg.Token != "secretTok" {
		t.Fatalf("unexpected parsed booleans/token: %+v", cfg)
	}
	if len(cfg.AllowClients) != 2 || cfg.AllowClients[0] != fpA || cfg.AllowClients[1] != fpB {
		t.Fatalf("unexpected parsed allowClients: %v", cfg.AllowClients)
	}

	cfgPath := ServiceConfigPath(dir)
	if err := SaveServiceConfigAtomic(cfgPath, cfg); err != nil {
		t.Fatalf("SaveServiceConfigAtomic: %v", err)
	}
	loaded, err := LoadServiceConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadServiceConfig: %v", err)
	}
	if loaded.ServerAddr != cfg.ServerAddr || loaded.StateDir != dir || len(loaded.AllowClients) != 2 {
		t.Fatalf("roundtrip mismatch: %+v", loaded)
	}
}

func TestControlPipeRoundtripAndReload(t *testing.T) {
	dir := t.TempDir()
	fpA := "98F0DD3E29444364BC48EF28B4515334E33EDE8D3252EEF3C5B2900F98F45F04"
	handler := &ldqSvcHandler{
		reloadCh:     make(chan struct{}, 1),
		cfg:          ServiceConfig{ServerAddr: "127.0.0.1:34880", Room: "win-pc", StateDir: dir, BindIP: "auto", TargetAddr: "127.0.0.1:3389", StreamTargetAddr: "127.0.0.1:34890"},
		configPath:   ServiceConfigPath(dir),
		hostRunning:  true,
		activeSessID: 1,
	}

	// Pin an initial dynamic client to verify unpin_client over pipe.
	store := NewTrustedClientStore(AuthorizedClientsFilePath(dir), nil)
	store.Pin(fpA)

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-tunnel-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopPipe, err := StartControlPipeServer(ctx, pipeName, handler)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stopPipe()

	resp1, err := CallControlPipe(ctx, pipeName, PipeRequest{Action: PipeActionGetStatus, LogLines: 10})
	if err != nil {
		t.Fatalf("CallControlPipe(get_status): %v", err)
	}
	if !resp1.OK || resp1.Status == nil || !resp1.Status.PipeReachable || !resp1.Status.HostRunning {
		t.Fatalf("unexpected get_status response: %+v", resp1)
	}
	if len(resp1.Status.AuthorizedClients) != 1 || resp1.Status.AuthorizedClients[0].Fingerprint != fpA {
		t.Fatalf("expected pinned client %s, got %+v", fpA, resp1.Status.AuthorizedClients)
	}

	updated := resp1.Status.Config
	updated.Room = "office-pc"
	updated.StrictMTLS = true
	resp2, err := CallControlPipe(ctx, pipeName, PipeRequest{Action: PipeActionApplyConfig, Config: &updated})
	if err != nil {
		t.Fatalf("CallControlPipe(apply_config): %v", err)
	}
	if !resp2.OK || resp2.Status == nil || resp2.Status.Config.Room != "office-pc" || !resp2.Status.Config.StrictMTLS {
		t.Fatalf("unexpected apply_config response: %+v", resp2)
	}
	select {
	case <-handler.reloadCh:
	case <-time.After(time.Second):
		t.Fatalf("expected apply_config to signal reloadCh")
	}

	resp3, err := CallControlPipe(ctx, pipeName, PipeRequest{Action: PipeActionUnpinClient, Fingerprint: fpA})
	if err != nil {
		t.Fatalf("CallControlPipe(unpin_client): %v", err)
	}
	if !resp3.OK || resp3.Status == nil || len(resp3.Status.AuthorizedClients) != 0 {
		t.Fatalf("expected client unpinned, got %+v", resp3)
	}
	if _, err := os.Stat(filepath.Join(dir, "service_config.json")); err != nil {
		t.Fatalf("expected service_config.json written: %v", err)
	}
}

func TestWatchSignalEventHandleFiresMultipleTimes(t *testing.T) {
	evt, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	defer windows.CloseHandle(evt)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := make(chan struct{}, 4)
	WatchSignalEventHandle(ctx, uint64(evt), func() {
		ch <- struct{}{}
	})

	for i := 0; i < 2; i++ {
		if err := SignalEventHandle(uint64(evt)); err != nil {
			t.Fatalf("SignalEventHandle(%d): %v", i, err)
		}
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for WatchSignalEventHandle signal %d", i)
		}
	}
}

func TestRemoteServiceNamesPathsAndLegacyMigration(t *testing.T) {
	if ServiceName != "LdqRemoteService" {
		t.Fatalf("expected ServiceName LdqRemoteService, got %q", ServiceName)
	}
	if !strings.HasSuffix(strings.ToLower(DefaultStateDir()), filepath.Join("ldq-remote")) {
		t.Fatalf("expected DefaultStateDir to end with ldq-remote, got %q", DefaultStateDir())
	}
	logPath := DefaultServiceLogPath()
	if !strings.Contains(strings.ToLower(logPath), "ldq-remote") {
		t.Fatalf("expected DefaultServiceLogPath under ldq-remote, got %q", logPath)
	}

	root := t.TempDir()
	legacyDir := filepath.Join(root, "ldq-tunnel")
	targetDir := filepath.Join(root, "ldq-remote")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatalf("mkdir legacy: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "host.token"), []byte("tok1234567890"), 0o600); err != nil {
		t.Fatalf("write host.token: %v", err)
	}
	legacyCfg := fmt.Sprintf(`{"serverAddr":"127.0.0.1:34880","room":"win-pc","stateDir":%q}`, legacyDir)
	if err := os.WriteFile(filepath.Join(legacyDir, "service_config.json"), []byte(legacyCfg), 0o600); err != nil {
		t.Fatalf("write service_config.json: %v", err)
	}
	// Pre-existing file in targetDir must never be overwritten.
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "authorized_clients.json"), []byte(`{"existing":true}`), 0o600); err != nil {
		t.Fatalf("write target authorized_clients.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "authorized_clients.json"), []byte(`{"legacy":true}`), 0o600); err != nil {
		t.Fatalf("write legacy authorized_clients.json: %v", err)
	}

	migrateLegacyStateDir(legacyDir, targetDir)

	tok, err := os.ReadFile(filepath.Join(targetDir, "host.token"))
	if err != nil || string(tok) != "tok1234567890" {
		t.Fatalf("expected host.token migrated, got %q err=%v", string(tok), err)
	}
	cfg, err := LoadServiceConfig(filepath.Join(targetDir, "service_config.json"))
	if err != nil || filepath.Clean(cfg.StateDir) != filepath.Clean(targetDir) {
		t.Fatalf("expected migrated service_config stateDir=%q, got %+v err=%v", targetDir, cfg, err)
	}
	auth, err := os.ReadFile(filepath.Join(targetDir, "authorized_clients.json"))
	if err != nil || string(auth) != `{"existing":true}` {
		t.Fatalf("expected existing target file preserved, got %q err=%v", string(auth), err)
	}
}

func TestIsDesktopGUIBinaryAndExtractServiceBinaryExe(t *testing.T) {
	if !IsDesktopGUIBinaryName(`C:\Program Files\LDQ\ldq-remote.exe`) {
		t.Fatalf("expected ldq-remote.exe to be detected as desktop GUI binary")
	}
	if !IsDesktopGUIBinaryName(`D:\arm64\ldq-remote-windows-arm64.exe`) {
		t.Fatalf("expected ldq-remote-windows-arm64.exe to be detected as desktop GUI binary")
	}
	for _, svcExe := range []string{
		`D:\arm64\ldq-remote-service.exe`,
		`D:\arm64\ldq-remote-service-windows-arm64.exe`,
		`D:\legacy\ldq-tunnel.exe`,
		`D:\legacy\ldq-tunnel-windows-arm64.exe`,
	} {
		if IsDesktopGUIBinaryName(svcExe) {
			t.Fatalf("did not expect service binary %q to be classified as GUI binary", svcExe)
		}
	}

	gotQuoted := ExtractServiceBinaryExe(`"C:\Program Files\LDQ Remote\ldq-remote.exe" service run -server=1.2.3.4:34880`)
	if gotQuoted != `C:\Program Files\LDQ Remote\ldq-remote.exe` {
		t.Fatalf("unexpected quoted exe extraction: %q", gotQuoted)
	}
	gotUnquoted := ExtractServiceBinaryExe(`D:\ldq\ldq-remote-service.exe service run -room=win-pc`)
	if gotUnquoted != `D:\ldq\ldq-remote-service.exe` {
		t.Fatalf("unexpected unquoted exe extraction: %q", gotUnquoted)
	}
}

func TestResolveInstallServiceExecutablePath(t *testing.T) {
	dir := t.TempDir()
	svcExe := filepath.Join(dir, "ldq-remote-service-windows-arm64.exe")
	guiExe := filepath.Join(dir, "ldq-remote.exe")
	if err := os.WriteFile(svcExe, []byte("MZ"), 0o755); err != nil {
		t.Fatalf("write dummy service exe: %v", err)
	}
	if err := os.WriteFile(guiExe, []byte("MZ"), 0o755); err != nil {
		t.Fatalf("write dummy gui exe: %v", err)
	}

	resolved, err := resolveInstallServiceExecutablePath(svcExe)
	if err != nil || !strings.EqualFold(filepath.Base(resolved), "ldq-remote-service-windows-arm64.exe") {
		t.Fatalf("expected valid service exe resolved, got %q err=%v", resolved, err)
	}

	if _, err := resolveInstallServiceExecutablePath(guiExe); err == nil {
		t.Fatalf("expected desktop GUI binary %q to be rejected for service installation", guiExe)
	}
	if _, err := resolveInstallServiceExecutablePath(filepath.Join(dir, "missing.exe")); err == nil {
		t.Fatalf("expected missing explicit exe path to fail")
	}
	if _, err := resolveInstallServiceExecutablePath(dir); err == nil {
		t.Fatalf("expected directory path to fail")
	}
	fallback, err := resolveInstallServiceExecutablePath("")
	if err != nil || fallback == "" {
		t.Fatalf("expected empty explicit exe to fall back to current executable, got %q err=%v", fallback, err)
	}
}

func TestWaitForStreamerDialTimeoutsAndEarlyExit(t *testing.T) {
	if directStreamerListenTimeout < 8*time.Second {
		t.Fatalf("directStreamerListenTimeout=%v too short for cross-session streamer cold start", directStreamerListenTimeout)
	}
	if streamerStartupWatchdogTimeout < 10*time.Second {
		t.Fatalf("streamerStartupWatchdogTimeout=%v too short for VDD + MFT cold init", streamerStartupWatchdogTimeout)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	addr := ln.Addr().String()
	doneAccept := make(chan struct{})
	go func() {
		defer close(doneAccept)
		if c, aErr := ln.Accept(); aErr == nil {
			_ = c.Close()
		}
	}()

	conn, err := waitForStreamerDial(addr, "ldq-remote-streamer.exe", 2*time.Second, func() bool { return false })
	if err != nil {
		t.Fatalf("expected loopback dial to succeed, got: %v", err)
	}
	_ = conn.Close()
	_ = ln.Close()
	<-doneAccept

	start := time.Now()
	_, err = waitForStreamerDial("127.0.0.1:1", "ldq-remote-streamer.exe", 5*time.Second, func() bool { return true })
	if err == nil || !strings.Contains(err.Error(), "意外提前退出") {
		t.Fatalf("expected early exit error when streamerExited=true, got: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("expected early exit without waiting full timeout, elapsed=%v", elapsed)
	}
}

func TestMatchInstalledVddKind(t *testing.T) {
	cases := []struct {
		name     string
		hwIDs    []string
		friendly string
		desc     string
		mfg      string
		wantKind string
		wantOK   bool
	}{
		{
			name:     "ParsecVDA",
			hwIDs:    []string{`Root\Parsec\VDA`},
			friendly: "Parsec Virtual Display Adapter",
			mfg:      "Parsec Cloud, Inc.",
			wantKind: vddKindParsec,
			wantOK:   true,
		},
		{
			name:     "MttVDD-ARM64",
			hwIDs:    []string{`Root\MttVDD`},
			desc:     "Virtual Display Driver",
			mfg:      "MikeTheTech",
			wantKind: vddKindMtt,
			wantOK:   true,
		},
		{
			name:     "MttVDD-AltHWID",
			hwIDs:    []string{`MttVDD`},
			wantKind: vddKindMtt,
			wantOK:   true,
		},
		{
			name:     "Microsoft-RDP-IDD-Ignored",
			hwIDs:    []string{`RdpIdd_IndirectDisplay`},
			desc:     "Microsoft Remote Display Adapter",
			mfg:      "Microsoft",
			wantKind: "",
			wantOK:   false,
		},
		{
			name:     "Physical-GPU-Ignored",
			hwIDs:    []string{`PCI\VEN_10DE&DEV_2684`},
			desc:     "NVIDIA GeForce RTX 4090",
			mfg:      "NVIDIA",
			wantKind: "",
			wantOK:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, ok := matchInstalledVddKind(tc.hwIDs, tc.friendly, tc.desc, tc.mfg)
			if ok != tc.wantOK || kind != tc.wantKind {
				t.Fatalf("matchInstalledVddKind(%+v) = (%q, %v), want (%q, %v)", tc.hwIDs, kind, ok, tc.wantKind, tc.wantOK)
			}
		})
	}
}

func TestMergeMttVddSettingsXML(t *testing.T) {
	baseXML := "<?xml version='1.0' encoding='utf-8'?>\r\n<vdd_settings>\r\n" +
		"    <monitors>\r\n        <count>2</count>\r\n    </monitors>\r\n" +
		"    <!-- keep user comment -->\r\n" +
		"    <resolutions>\r\n" +
		"        <resolution>\r\n            <width>1920</width>\r\n            <height>1080</height>\r\n            <refresh_rate>60</refresh_rate>\r\n        </resolution>\r\n" +
		"        <resolution>\r\n            <width>2560</width>\r\n            <height>1440</height>\r\n            <refresh_rate>60</refresh_rate>\r\n        </resolution>\r\n" +
		"    </resolutions>\r\n</vdd_settings>\r\n"

	merged, modified := mergeMttVddSettingsXML(baseXML, []CustomVddMode{
		{Width: 2560, Height: 1440, Hz: 60}, // already exists, must not duplicate
		{Width: 1920, Height: 1200, Hz: 60}, // new standard resolution
	})
	if !modified {
		t.Fatalf("expected missing 1920x1200 resolution to modify XML")
	}
	if !strings.Contains(merged, "<!-- keep user comment -->") || !strings.Contains(merged, "<count>2</count>") {
		t.Fatalf("expected comments and user monitor count to be preserved, got:\n%s", merged)
	}
	if strings.Count(merged, "<width>2560</width>") != 1 {
		t.Fatalf("expected existing 2560x1440 not to be duplicated, got:\n%s", merged)
	}
	if !strings.Contains(merged, "<width>1920</width>") || !strings.Contains(merged, "<height>1200</height>") {
		t.Fatalf("expected inserted 1920x1200 mode, got:\n%s", merged)
	}

	merged2, modified2 := mergeMttVddSettingsXML(merged, []CustomVddMode{
		{Width: 2560, Height: 1440, Hz: 60},
		{Width: 1920, Height: 1200, Hz: 60},
	})
	if modified2 || merged2 != merged {
		t.Fatalf("expected idempotent merge when all modes already exist")
	}
}

func TestReadCatalogCertificatesMttVDD(t *testing.T) {
	catPath := filepath.Join("assets", "vdd-arm64", mttVddCatFileName)
	certs, err := readCatalogCertificates(catPath)
	if err != nil {
		t.Fatalf("readCatalogCertificates(%s): %v", catPath, err)
	}
	if len(certs) == 0 {
		t.Fatalf("expected embedded certificates in %s", catPath)
	}
	foundLeaf := false
	for _, c := range certs {
		t.Logf("cat cert: subject=%q isCA=%v thumbprint=%s", c.Subject, c.IsCA, c.Thumbprint)
		if !c.IsCA && strings.Contains(c.Subject, "SignPath") {
			foundLeaf = true
		}
	}
	if !foundLeaf {
		t.Fatalf("expected non-CA SignPath Foundation publisher certificate in %s, got: %+v", catPath, certs)
	}
}

func TestParsePnputilDisplayDrivers(t *testing.T) {
	sample := `Microsoft PnP Utility

Published Name:     oem8.inf
Original Name:      viogpudo.inf
Provider Name:      Red Hat, Inc.
Class Name:         Display

Published Name:     oem14.inf
Original Name:      mttvdd.inf
Provider Name:      MikeTheTech
Class Name:         Display
`
	oems := parsePnputilOemInfForOriginalNames(sample, "MttVDD.inf")
	if len(oems) != 1 || oems[0] != "oem14.inf" {
		t.Fatalf("expected [oem14.inf], got %v", oems)
	}
}

func TestFormatMttVddInstallErrorSignatureGuidance(t *testing.T) {
	raw := "Failed to add driver package: The publisher of an Authenticode(tm) signed catalog was not established as trusted. winapi error #3758096963"
	err := formatMttVddInstallError(raw, fmt.Errorf("exit status 1"), nil)
	if err == nil || !strings.Contains(err.Error(), "0xE0000243") || !strings.Contains(err.Error(), "F7") {
		t.Fatalf("expected clear ARM64 driver signature guidance, got: %v", err)
	}
}

func TestPlanMttVddNodes(t *testing.T) {
	cases := []struct {
		name       string
		nodes      []vddDeviceInfo
		wantKeep   string
		wantRemove []string
	}{
		{
			name:       "Empty",
			nodes:      nil,
			wantKeep:   "",
			wantRemove: nil,
		},
		{
			name: "SingleFailedUnboundNodeGetsCleanedUp",
			nodes: []vddDeviceInfo{
				{Kind: vddKindMtt, InstanceID: `ROOT\DISPLAY\0000`, StatusText: "Error(28)", HasDriver: false},
			},
			wantKeep:   "",
			wantRemove: []string{`ROOT\DISPLAY\0000`},
		},
		{
			name: "BoundPlusUnboundOrphan",
			nodes: []vddDeviceInfo{
				{Kind: vddKindMtt, InstanceID: `ROOT\DISPLAY\0002`, StatusText: "Error(28)", HasDriver: false},
				{Kind: vddKindMtt, InstanceID: `ROOT\DISPLAY\0000`, StatusText: "OK", HasDriver: true},
			},
			wantKeep:   `ROOT\DISPLAY\0000`,
			wantRemove: []string{`ROOT\DISPLAY\0002`},
		},
		{
			name: "DuplicateHealthyNodesPreferLowestInstanceID",
			nodes: []vddDeviceInfo{
				{Kind: vddKindMtt, InstanceID: `ROOT\DISPLAY\0002`, StatusText: "OK", HasDriver: true},
				{Kind: vddKindMtt, InstanceID: `ROOT\DISPLAY\0000`, StatusText: "OK", HasDriver: true},
			},
			wantKeep:   `ROOT\DISPLAY\0000`,
			wantRemove: []string{`ROOT\DISPLAY\0002`},
		},
		{
			name: "HealthyNodePreferredOverBrokenBoundNode",
			nodes: []vddDeviceInfo{
				{Kind: vddKindMtt, InstanceID: `ROOT\DISPLAY\0000`, StatusText: "Error(43)", HasDriver: true},
				{Kind: vddKindMtt, InstanceID: `ROOT\DISPLAY\0002`, StatusText: "OK", HasDriver: true},
			},
			wantKeep:   `ROOT\DISPLAY\0002`,
			wantRemove: []string{`ROOT\DISPLAY\0000`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keep, remove := planMttVddNodes(tc.nodes)
			if keep != tc.wantKeep {
				t.Fatalf("planMttVddNodes keep = %q, want %q", keep, tc.wantKeep)
			}
			if len(remove) != len(tc.wantRemove) {
				t.Fatalf("planMttVddNodes remove = %v, want %v", remove, tc.wantRemove)
			}
			for i := range remove {
				if remove[i] != tc.wantRemove[i] {
					t.Fatalf("planMttVddNodes remove[%d] = %q, want %q (all=%v)", i, remove[i], tc.wantRemove[i], remove)
				}
			}
		})
	}
}

func TestControlPipeAdminOnlyAndRedactedStatusPipe(t *testing.T) {
	dir := t.TempDir()
	handler := &ldqSvcHandler{
		reloadCh:     make(chan struct{}, 1),
		cfg:          ServiceConfig{ServerAddr: "127.0.0.1:34880", Room: "win-pc", Token: "super-secret-room-tok", ServerToken: "super-secret-srv-tok", StateDir: dir, BindIP: "auto", TargetAddr: "127.0.0.1:3389", StreamTargetAddr: "127.0.0.1:34890"},
		configPath:   ServiceConfigPath(dir),
		hostRunning:  true,
		activeSessID: 1,
	}
	host := &HostService{
		cfg:      HostConfig{Room: "win-pc", Token: "super-secret-room-tok", ServerToken: "super-secret-srv-tok"},
		hostName: "SecTest-PC",
		identity: &DeviceIdentity{Fingerprint: strings.Repeat("AB", 32)},
		pairing:  NewPairingManager(),
	}
	if _, err := host.pairing.Start(PairingStartOptions{
		HostName:        "SecTest-PC",
		ServerAddr:      "127.0.0.1:34880",
		Room:            "win-pc",
		Token:           "super-secret-room-tok",
		HostFingerprint: host.identity.Fingerprint,
	}); err != nil {
		t.Fatalf("pairing.Start: %v", err)
	}
	handler.setActiveHost(host)

	// Start read-only redacted status pipe.
	statusPipeName := fmt.Sprintf(`\\.\pipe\ldq-status-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopStatus, err := StartStatusPipeServer(ctx, statusPipeName, NewRedactedStatusPipeHandler(handler))
	if err != nil {
		t.Fatalf("StartStatusPipeServer: %v", err)
	}
	defer stopStatus()

	// GetStatus over status pipe must redact Token, ServerToken, PinCode, and URI while preserving TokenConfigured.
	resp, err := CallControlPipe(ctx, statusPipeName, PipeRequest{Action: PipeActionGetStatus, LogLines: 10})
	if err != nil || !resp.OK || resp.Status == nil {
		t.Fatalf("CallControlPipe(get_status): err=%v resp=%+v", err, resp)
	}
	st := resp.Status
	if !st.SecretsRedacted || !st.TokenConfigured || !st.ServerTokenConfigured {
		t.Fatalf("expected SecretsRedacted/TokenConfigured/ServerTokenConfigured=true, got %+v", st)
	}
	if st.Config.Token != "" || st.Config.ServerToken != "" {
		t.Fatalf("expected secrets cleared on status pipe, got token=%q srvToken=%q", st.Config.Token, st.Config.ServerToken)
	}
	if st.Pairing == nil || !st.Pairing.Active || st.Pairing.PinCode != "" || st.Pairing.FormattedPinCode != "" || st.Pairing.URI != "" {
		t.Fatalf("expected active pairing credentials redacted on status pipe, got %+v", st.Pairing)
	}

	// Write actions must be rejected on read-only status pipe.
	for _, action := range []PipeAction{PipeActionApplyConfig, PipeActionStartPairing, PipeActionCancelPairing, PipeActionUnpinClient, PipeActionRenameClient, PipeActionRestartHost} {
		wResp, wErr := CallControlPipe(ctx, statusPipeName, PipeRequest{Action: action})
		if wErr != nil || wResp.OK {
			t.Fatalf("expected action %s rejected on status pipe, got wErr=%v resp=%+v", action, wErr, wResp)
		}
	}

	// ApplyConfig with PreserveEmptyToken keeps existing Token intact.
	adminPipeName := fmt.Sprintf(`\\.\pipe\ldq-admin-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	stopAdmin, err := StartControlPipeServer(ctx, adminPipeName, handler)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stopAdmin()

	nextCfg := st.Config
	nextCfg.Room = "renamed-room"
	applyResp, err := CallControlPipe(ctx, adminPipeName, PipeRequest{
		Action:                   PipeActionApplyConfig,
		Config:                   &nextCfg,
		PreserveEmptyToken:       true,
		PreserveEmptyServerToken: true,
	})
	if err != nil || !applyResp.OK || applyResp.Status == nil {
		t.Fatalf("admin apply_config failed: err=%v resp=%+v", err, applyResp)
	}
	if applyResp.Status.Config.Room != "renamed-room" ||
		applyResp.Status.Config.Token != "super-secret-room-tok" ||
		applyResp.Status.Config.ServerToken != "super-secret-srv-tok" {
		t.Fatalf("expected preserved secrets and updated room, got %+v", applyResp.Status.Config)
	}
}

func TestRestrictFileACLAndLoadIdentityPermissionError(t *testing.T) {
	dir := t.TempDir()
	secFile := filepath.Join(dir, "host.token")
	if err := os.WriteFile(secFile, []byte("original-secret-token\n"), 0o600); err != nil {
		t.Fatalf("write secFile: %v", err)
	}
	if err := RestrictFileToServiceAdmins(secFile); err != nil {
		t.Fatalf("RestrictFileToServiceAdmins: %v", err)
	}
	if err := RestrictFileToCurrentUserAndAdmins(secFile); err != nil {
		t.Fatalf("RestrictFileToCurrentUserAndAdmins: %v", err)
	}

	// Verify inherited Users / Everyone read rights are stripped (Protected DACL).
	sd, err := windows.GetNamedSecurityInfo(secFile, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	sddl := sd.String()
	if !strings.HasPrefix(sddl, "D:P") {
		t.Fatalf("expected protected DACL (D:P prefix), got %q", sddl)
	}
	for _, broad := range []string{";;;BU)", ";;;WD)", ";;;AU)", ";;;IU)"} {
		if strings.Contains(sddl, broad) {
			t.Fatalf("expected broad access %s removed from ACL, got %q", broad, sddl)
		}
	}

	// Verify LoadOrCreateIdentity / LoadOrCreateHostToken NEVER overwrite a file on permission denied.
	idFile := filepath.Join(dir, "host_identity.json")
	if err := os.WriteFile(idFile, []byte(`{"certPem":"PRESERVE","keyPem":"PRESERVE"}`), 0o600); err != nil {
		t.Fatalf("write idFile: %v", err)
	}
	t.Cleanup(func() {
		_ = RestrictFileToCurrentUserAndAdmins(idFile)
		_ = RestrictFileToCurrentUserAndAdmins(secFile)
	})
	sid, err := currentProcessUserSIDString()
	if err != nil {
		t.Fatalf("currentProcessUserSIDString: %v", err)
	}
	// Explicitly deny current user Read while keeping owner WRITE_DAC so cleanup can restore it.
	denySDDL := fmt.Sprintf("D:P(D;;FR;;;%s)(A;;FA;;;SY)(A;;FA;;;BA)", sid)
	if err := applyProtectedFileSDDL(idFile, denySDDL); err != nil {
		t.Fatalf("applyProtectedFileSDDL(idFile): %v", err)
	}
	if err := applyProtectedFileSDDL(secFile, denySDDL); err != nil {
		t.Fatalf("applyProtectedFileSDDL(secFile): %v", err)
	}

	if _, idErr := LoadOrCreateIdentity(idFile, "test"); !IsAccessDeniedError(idErr) {
		t.Fatalf("expected IsAccessDeniedError from LoadOrCreateIdentity, got %v", idErr)
	}
	if _, tokErr := LoadOrCreateHostToken(secFile); !IsAccessDeniedError(tokErr) {
		t.Fatalf("expected IsAccessDeniedError from LoadOrCreateHostToken, got %v", tokErr)
	}

	// Restore current user access and verify neither file was overwritten!
	if err := RestrictFileToCurrentUserAndAdmins(idFile); err != nil {
		t.Fatalf("restore idFile ACL: %v", err)
	}
	if err := RestrictFileToCurrentUserAndAdmins(secFile); err != nil {
		t.Fatalf("restore secFile ACL: %v", err)
	}
	rawID, _ := os.ReadFile(idFile)
	rawTok, _ := os.ReadFile(secFile)
	if !strings.Contains(string(rawID), "PRESERVE") || strings.TrimSpace(string(rawTok)) != "original-secret-token" {
		t.Fatalf("permission error caused file overwrite: id=%q tok=%q", string(rawID), string(rawTok))
	}
}

func TestStreamerBinaryRequiresStdinAuth(t *testing.T) {
	exePath := filepath.Join("..", "..", "build", "stage", "windows-amd64", "ldq-remote-streamer.exe")
	if _, err := os.Stat(exePath); err != nil {
		fallback := filepath.Join("..", "..", "dist", "windows-amd64", "ldq-remote-streamer.exe")
		if _, fErr := os.Stat(fallback); fErr == nil {
			exePath = fallback
		} else {
			t.Fatalf("missing %s (build ldq-remote-streamer first): %v", exePath, err)
		}
	}

	t.Run("MissingStdinTokenExitsNonZero", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exePath, "--listen", "127.0.0.1:0", "--require-auth-stdin")
		cmd.Stdin = strings.NewReader("INVALID\n")
		if err := cmd.Run(); err == nil {
			t.Fatalf("expected non-zero exit when stdin auth token is invalid/missing")
		}
	})

	t.Run("RejectsUnauthenticatedAndAcceptsValidToken", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("reserve free port: %v", err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		validTok := strings.Repeat("a1", 32)
		wrongTok := strings.Repeat("b2", 32)

		cmd := exec.Command(exePath, "--listen", addr, "--watch-stdin", "--require-auth-stdin")
		stdinPipe, err := cmd.StdinPipe()
		if err != nil {
			t.Fatalf("StdinPipe: %v", err)
		}
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		if err := cmd.Start(); err != nil {
			_ = pw.Close()
			_ = pr.Close()
			_ = stdinPipe.Close()
			t.Fatalf("Start streamer: %v", err)
		}

		waitDone := make(chan struct{})
		var waitErr error
		go func() {
			waitErr = cmd.Wait()
			_ = pw.Close()
			close(waitDone)
		}()

		readyCh := make(chan struct{})
		go func() {
			sc := bufio.NewScanner(pr)
			signaled := false
			for sc.Scan() {
				if !signaled && strings.Contains(sc.Text(), "listening on") {
					signaled = true
					close(readyCh)
				}
			}
			_ = pr.Close()
		}()

		t.Cleanup(func() {
			_ = stdinPipe.Close()
			select {
			case <-waitDone:
			case <-time.After(3 * time.Second):
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				<-waitDone
			}
			_ = pr.Close()
		})

		if _, err := fmt.Fprintf(stdinPipe, "AUTH %s\n", validTok); err != nil {
			t.Fatalf("write stdin auth: %v", err)
		}

		select {
		case <-readyCh:
		case <-waitDone:
			t.Fatalf("streamer exited before listening: %v", waitErr)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for streamer listening line")
		}

		assertRejected := func(label string, send func(net.Conn) error) {
			t.Helper()
			c, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				t.Fatalf("%s: dial failed: %v", label, err)
			}
			defer c.Close()
			if err := send(c); err != nil {
				t.Fatalf("%s: send failed: %v", label, err)
			}
			_ = c.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
			var buf [1]byte
			_, rErr := c.Read(buf[:])
			if rErr == nil {
				t.Fatalf("%s: expected connection close, got data", label)
			}
			if ne, ok := rErr.(net.Error); ok && ne.Timeout() {
				t.Fatalf("%s: expected immediate close instead of read timeout (%v)", label, rErr)
			}
		}

		assertRejected("NoAuthHello", func(c net.Conn) error {
			return writeFramedPacket(c, streamMsgHello, []byte{1, 2, 3, 4})
		})
		assertRejected("WrongAuthToken", func(c net.Conn) error {
			return writeFramedPacket(c, streamMsgAuth, []byte(wrongTok))
		})

		c, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("ValidAuth: dial failed: %v", err)
		}
		defer c.Close()
		if err := writeFramedPacket(c, streamMsgAuth, []byte(validTok)); err != nil {
			t.Fatalf("ValidAuth: writeFramedPacket failed: %v", err)
		}
		_ = c.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		var buf [1]byte
		_, rErr := c.Read(buf[:])
		if ne, ok := rErr.(net.Error); !ok || !ne.Timeout() {
			t.Fatalf("ValidAuth: expected connection to stay open awaiting HELLO (timeout), got err=%v", rErr)
		}
		_ = c.Close()

		_ = stdinPipe.Close()
		select {
		case <-waitDone:
			if waitErr != nil {
				t.Fatalf("expected clean exit on stdin close, got %v", waitErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for streamer exit after stdin close")
		}
	})
}

func TestServiceConfigAutoRoomAndLegacyCompat(t *testing.T) {
	dir := t.TempDir()
	norm, err := ServiceConfig{
		ServerAddr: "127.0.0.1:34880",
		StateDir:   dir,
	}.Normalized()
	if err != nil {
		t.Fatalf("Normalized: %v", err)
	}
	id, err := LoadOrCreateIdentity(HostIdentityFilePath(dir), "ldq-rdp-host")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	wantSuffix := "-" + strings.ToLower(id.Fingerprint[:defaultRoomFingerprintChars])
	if !strings.HasSuffix(norm.Room, wantSuffix) || norm.Room == "win-pc" {
		t.Fatalf("expected auto-generated <host>-<fp[:8]> room, got %q (suffix=%q)", norm.Room, wantSuffix)
	}

	args, err := BuildServiceRunArgs(norm.ToInstallOptions(false))
	if err != nil {
		t.Fatalf("BuildServiceRunArgs: %v", err)
	}
	parsed := ServiceConfigFromInstallOptions(ParseServiceRunArgs(args[2:]))
	if parsed.Room != norm.Room {
		t.Fatalf("expected roundtrip room %q, got %q", norm.Room, parsed.Room)
	}

	// Clearing Room back to empty string must resolve back to the persisted host room,
	// even if service_config.json previously held an explicit custom/legacy room.
	if err := SaveServiceConfigAtomic(ServiceConfigPath(dir), ServiceConfig{
		ServerAddr: "127.0.0.1:34880",
		Room:       "win-pc",
		StateDir:   dir,
	}); err != nil {
		t.Fatalf("SaveServiceConfigAtomic legacy: %v", err)
	}
	loadedLegacy, err := LoadServiceConfig(ServiceConfigPath(dir))
	if err != nil || loadedLegacy.Room != "win-pc" {
		t.Fatalf("expected existing win-pc config preserved on load, got %+v (err=%v)", loadedLegacy, err)
	}
	resetNorm, err := ServiceConfig{
		ServerAddr: "127.0.0.1:34880",
		Room:       "",
		StateDir:   dir,
	}.Normalized()
	if err != nil || resetNorm.Room != norm.Room {
		t.Fatalf("expected empty room reset to persisted default %q, got %q (err=%v)", norm.Room, resetNorm.Room, err)
	}
}

func TestConfigureProcessRealtimeScheduling(t *testing.T) {
	if cls, execOff, timerHonor := ConfigureProcessRealtimeScheduling(0, windows.HIGH_PRIORITY_CLASS); cls != 0 || execOff || timerHonor {
		t.Fatalf("expected zero results for invalid process handle, got cls=%d execOff=%v timerHonor=%v", cls, execOff, timerHonor)
	}

	self := windows.CurrentProcess()
	origClass, err := windows.GetPriorityClass(self)
	if err != nil || origClass == 0 {
		t.Fatalf("GetPriorityClass: cls=%d err=%v", origClass, err)
	}
	t.Cleanup(func() {
		_ = windows.SetPriorityClass(self, origClass)
	})

	applied, execOff, timerHonor := ConfigureProcessRealtimeScheduling(self, windows.ABOVE_NORMAL_PRIORITY_CLASS)
	if applied != windows.ABOVE_NORMAL_PRIORITY_CLASS {
		t.Fatalf("expected ABOVE_NORMAL_PRIORITY_CLASS (%#x), got %#x", windows.ABOVE_NORMAL_PRIORITY_CLASS, applied)
	}
	if !execOff {
		t.Fatalf("expected EcoQoS execution-speed throttling opt-out to succeed (timerHonor=%v)", timerHonor)
	}
	gotClass, err := windows.GetPriorityClass(self)
	if err != nil || gotClass != applied {
		t.Fatalf("expected OS priority class %#x, got %#x (err=%v)", applied, gotClass, err)
	}

	cleanup := EnableHostRealtimeScheduling()
	if cleanup == nil {
		t.Fatal("expected non-nil cleanup from EnableHostRealtimeScheduling")
	}
	elevatedClass, err := windows.GetPriorityClass(self)
	if err != nil || (elevatedClass != windows.HIGH_PRIORITY_CLASS && elevatedClass != windows.ABOVE_NORMAL_PRIORITY_CLASS) {
		t.Fatalf("unexpected priority class after EnableHostRealtimeScheduling: %#x (err=%v)", elevatedClass, err)
	}
	// Cleanup must be safe and idempotent across repeated invocations.
	cleanup()
	cleanup()
}

func TestDesiredAutoBindIPsFromSnapshots(t *testing.T) {
	snaps := []windowsAdapterSnapshot{
		{
			index:     9,
			name:      "FlClash",
			isUp:      true,
			isVirtual: true,
			v4:        []net.IP{net.ParseIP("28.0.0.1")},
		},
		{
			index:     15,
			ipv6Index: 15,
			name:      "WLAN",
			isUp:      true,
			isPref:    true,
			v4:        []net.IP{net.ParseIP("192.168.1.3")},
			v6:        []net.IP{net.ParseIP("2001:db8:3241:80d0::101")},
		},
	}

	v4, v6, track4, track6 := desiredAutoBindIPsFromSnapshots(snaps, "auto", true, true)
	if !track4 || !track6 || v4 != "192.168.1.3" || v6 != "2001:db8:3241:80d0::101" {
		t.Fatalf("unexpected auto desired IPs: v4=%q(track=%v) v6=%q(track=%v)", v4, track4, v6, track6)
	}

	// Simulate modem rotating IPv6 prefix while physical IPv4 stays identical.
	snaps[1].v6 = []net.IP{net.ParseIP("2001:db8:9999:1111::1234")}
	v4Next, v6Next, _, _ := desiredAutoBindIPsFromSnapshots(snaps, "auto", true, true)
	if v4Next != "192.168.1.3" || v6Next == v6 || v6Next != "2001:db8:9999:1111::1234" {
		t.Fatalf("expected IPv6 prefix rotation detection, got v4=%q v6=%q", v4Next, v6Next)
	}

	// Explicit physical IPv4 should still track its matching NIC IPv6 changes.
	p4, p6, t4, t6 := desiredAutoBindIPsFromSnapshots(snaps, "192.168.1.3", true, true)
	if t4 || !t6 || p4 != "" || p6 != "2001:db8:9999:1111::1234" {
		t.Fatalf("expected pinned v4 to track NIC v6 only, got v4=%q(%v) v6=%q(%v)", p4, t4, p6, t6)
	}

	// Loopback must never track physical NIC changes.
	l4, l6, lt4, lt6 := desiredAutoBindIPsFromSnapshots(snaps, "127.0.0.1", true, true)
	if lt4 || lt6 || l4 != "" || l6 != "" {
		t.Fatalf("expected loopback bind tracking disabled, got v4=%q(%v) v6=%q(%v)", l4, lt4, l6, lt6)
	}
}

type delayedStackGrowthPipeHandler struct {
	delay time.Duration
	reply PipeStatusReply
}

func (h *delayedStackGrowthPipeHandler) HandleControlPipeRequest(req PipeRequest) PipeResponse {
	if req.Action == PipeActionGetStatus {
		if h.delay > 0 {
			time.Sleep(h.delay)
		}
		cp := h.reply
		return PipeResponse{OK: true, Status: &cp}
	}
	return PipeResponse{OK: false, Error: "unsupported"}
}

func TestControlPipeOverlappedIOUnderStackGrowth(t *testing.T) {
	handler := &delayedStackGrowthPipeHandler{
		delay: 2 * time.Millisecond,
		reply: PipeStatusReply{
			PipeReachable:   true,
			HostRunning:     true,
			StateDir:        t.TempDir(),
			HostName:        "STACK-GROWTH-TEST-HOST",
			HostFingerprint: strings.Repeat("AB", 32),
			RecentLogs: []string{
				strings.Repeat("overlapped-pipe-log-payload-01-", 12),
				strings.Repeat("overlapped-pipe-log-payload-02-", 12),
				strings.Repeat("overlapped-pipe-log-payload-03-", 12),
			},
			Config: ServiceConfig{
				ServerAddr:       "127.0.0.1:34880",
				Room:             "win-stack-growth",
				Token:            "stack-growth-tok",
				BindIP:           "auto",
				TargetAddr:       "127.0.0.1:3389",
				StreamTargetAddr: "127.0.0.1:34890",
			},
		},
	}

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-stack-growth-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopPipe, err := StartControlPipeServer(ctx, pipeName, handler)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stopPipe()

	type callResult struct {
		resp PipeResponse
		err  error
	}

	// Each fresh goroutine starts with the minimum 2KB Go stack, forcing stack growth inside
	// pipeOverlappedOp while ReadFile has returned ERROR_IO_PENDING with an active kernel IRP.
	for i := 0; i < 20; i++ {
		ch := make(chan callResult, 1)
		go func() {
			callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
			defer callCancel()
			resp, cErr := CallControlPipe(callCtx, pipeName, PipeRequest{Action: PipeActionGetStatus, LogLines: 1})
			ch <- callResult{resp: resp, err: cErr}
		}()
		res := <-ch
		if res.err != nil {
			t.Fatalf("iter %d CallControlPipe error: %v", i, res.err)
		}
		if !res.resp.OK || res.resp.Status == nil || res.resp.Status.Config.ServerAddr != "127.0.0.1:34880" {
			t.Fatalf("iter %d unexpected response: %+v", i, res.resp)
		}
	}
}

func TestWindowsServiceStatusPipeForwardsLoopSyncAndTraceToActiveHost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hostSvc, err := StartHost(HostConfig{
		Room:                "win-pipe-loop-room",
		Token:               "win-pipe-loop-tok",
		TargetAddr:          "off",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            t.TempDir(),
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()

	svcHandler := &ldqSvcHandler{
		activeHost: hostSvc,
	}
	statusPipe := fmt.Sprintf(`\\.\pipe\ldq-status-loop-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	stopStatus, err := StartStatusPipeServer(ctx, statusPipe, NewRedactedStatusPipeHandler(svcHandler))
	if err != nil {
		t.Fatalf("StartStatusPipeServer: %v", err)
	}
	defer stopStatus()

	peerFP := strings.Repeat("a", 64)
	callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
	defer callCancel()
	syncResp, err := CallControlPipe(callCtx, statusPipe, PipeRequest{
		Action: PipeActionForwardSyncClientListeners,
		FwdSync: &ForwardSyncListenersRequest{
			ClientID: "win-hub-1",
			Listeners: []ForwardLoopListenerEdge{{
				RuleID:       "r1",
				HopID:        "win-hub-1:r1",
				Direction:    PortForwardForward,
				ListenPort:   8787,
				TargetHost:   "127.0.0.1",
				TargetPort:   8787,
				TargetPeerFP: peerFP,
			}},
		},
	})
	if err != nil {
		t.Fatalf("CallControlPipe sync: %v", err)
	}
	if !syncResp.OK || syncResp.FwdResp == nil || syncResp.FwdResp.LocalHostFP != hostSvc.Fingerprint() {
		t.Fatalf("unexpected sync response: %+v (want fp=%s)", syncResp, hostSvc.Fingerprint())
	}

	// Register and look up a loopback trace through ldqSvcHandler -> HostService.
	regResp, err := CallControlPipe(callCtx, statusPipe, PipeRequest{
		Action: PipeActionForwardLoopTrace,
		FwdTrace: &ForwardLoopTraceRequest{
			Op:         "register",
			TargetPort: 8787,
			LocalAddr:  "127.0.0.1:50001",
			RemoteAddr: "127.0.0.1:8787",
			Hops:       []string{"win-hub-1:r1", "peer-hub:r2"},
		},
	})
	if err != nil || !regResp.OK {
		t.Fatalf("CallControlPipe register trace failed: resp=%+v err=%v", regResp, err)
	}
	lookResp, err := CallControlPipe(callCtx, statusPipe, PipeRequest{
		Action: PipeActionForwardLoopTrace,
		FwdTrace: &ForwardLoopTraceRequest{
			Op:         "lookup",
			TargetPort: 8787,
			LocalAddr:  "127.0.0.1:8787",
			RemoteAddr: "127.0.0.1:50001",
		},
	})
	if err != nil || !lookResp.OK || lookResp.FwdResp == nil || !lookResp.FwdResp.Found || len(lookResp.FwdResp.Hops) != 2 {
		t.Fatalf("CallControlPipe lookup trace failed: resp=%+v err=%v", lookResp, err)
	}
}
