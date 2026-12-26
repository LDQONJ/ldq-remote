package tunnel

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestServiceConfigHeadlessNormalization(t *testing.T) {
	dir := t.TempDir()
	cfg := ServiceConfig{
		ServerAddr: "127.0.0.1:34880",
		Room:       "srv-node-1",
		Token:      "secret-token-1234",
		StateDir:   dir,
		Headless:   true,
	}
	norm, err := cfg.Normalized()
	if err != nil {
		t.Fatalf("Normalized() failed: %v", err)
	}
	if !norm.Headless {
		t.Fatalf("expected Headless=true")
	}
	if norm.TargetAddr != "off" {
		t.Fatalf("expected TargetAddr=off, got %q", norm.TargetAddr)
	}
	if norm.StreamTargetAddr != "off" {
		t.Fatalf("expected StreamTargetAddr=off, got %q", norm.StreamTargetAddr)
	}
	if !norm.DisableAutoStreamer {
		t.Fatalf("expected DisableAutoStreamer=true")
	}

	args, err := norm.ToHostArgs()
	if err != nil {
		t.Fatalf("ToHostArgs() failed: %v", err)
	}
	parsed := ServiceConfigFromInstallOptions(ParseServiceRunArgs(args))
	if !parsed.Headless || !parsed.DisableAutoStreamer || parsed.StreamTargetAddr != "off" || parsed.TargetAddr != "off" {
		t.Fatalf("round-trip ParseServiceRunArgs mismatch: %+v", parsed)
	}
}

func TestSealedControlStatusHeadlessRoundTrip(t *testing.T) {
	room := "headless-room"
	hostFP := strings.Repeat("a", 64)
	tok := "room-secret-key"

	blob := sealHostControlStatusWithCapabilitiesLimit(
		room, hostFP, tok, 42, "linux", true, false, 0, 0,
		nil, nil, nil, []string{strings.Repeat("b", 16)}, nil, VideoEncoderCapabilities{}, defaultMaxSealedCtrlStatusBlob,
	)
	if blob == "" {
		t.Fatalf("expected non-empty control status blob")
	}

	gen, hos, headless, updating, sw, sh, _, _, _, idleTerm, _, _, ok := OpenHostControlStatusFullWithCapabilities(room, hostFP, tok, blob)
	if !ok {
		t.Fatalf("OpenHostControlStatusFullWithCapabilities returned ok=false")
	}
	if gen != 42 || hos != "linux" || !headless || updating || sw != 0 || sh != 0 {
		t.Fatalf("unexpected decoded metadata: gen=%d hos=%q headless=%v updating=%v %dx%d", gen, hos, headless, updating, sw, sh)
	}
	if len(idleTerm) != 1 || idleTerm[0] != strings.Repeat("b", 16) {
		t.Fatalf("unexpected idleTerm allowlist: %v", idleTerm)
	}

	// Legacy decoder must remain 100% compatible with blobs containing the headless flag.
	gen2, hos2, upd2, _, _, _, _, _, idleTerm2, _, _, ok2 := OpenHostControlStatusFullWithEncodersAndTerminal(room, hostFP, tok, blob)
	if !ok2 || gen2 != 42 || hos2 != "linux" || upd2 || len(idleTerm2) != 1 {
		t.Fatalf("legacy decoder failed on headless blob: ok=%v gen=%d hos=%q", ok2, gen2, hos2)
	}
}

func TestHeadlessHostPairGrantsIdleTerminalAndReportsHeadless(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "srv-tok-headless",
	})
	if err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	hostStateDir := t.TempDir()
	srvAddr := srv.Addr().String()
	hostSvc, err := StartHost(HostConfig{
		ServerAddr:              srvAddr,
		Room:                    "headless-linux-box",
		Token:                   "room-tok-headless",
		ServerToken:             "srv-tok-headless",
		BindIP:                  "127.0.0.1",
		UseUPnP:                 false,
		StateDir:                hostStateDir,
		StrictMTLS:              true,
		Headless:                true,
		HostOS:                  "linux",
		LanPairPort:             -1,
		DisableOverlayDiscovery: true,
	})
	if err != nil {
		t.Fatalf("StartHost failed: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	// Headless mode without custom WallpaperProvider must immediately return empty wallpaper.
	if wp := hostSvc.currentWallpaperSnapshot(); len(wp.JPEG) != 0 || wp.Hash != "" {
		t.Fatalf("expected empty wallpaper in headless mode, got %d bytes hash=%q", len(wp.JPEG), wp.Hash)
	}

	time.Sleep(350 * time.Millisecond)

	pairStatus, err := hostSvc.StartPairing()
	if err != nil || !pairStatus.Active || pairStatus.PinCode == "" {
		t.Fatalf("StartPairing failed: err=%v status=%+v", err, pairStatus)
	}

	clientDir := t.TempDir()
	pairRes, err := PairHost(ctx, PairHostRequest{
		IdentityDir:             clientDir,
		DeviceName:              "Controller-PC",
		DeviceType:              "pc",
		PinCode:                 pairStatus.PinCode,
		ServerAddr:              srvAddr,
		ServerToken:             "srv-tok-headless",
		BindIP:                  "127.0.0.1",
		LanDiscoveryPort:        -1,
		DisableOverlayDiscovery: true,
		Timeout:                 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost failed: %v", err)
	}
	if !pairRes.Headless {
		t.Fatalf("expected PairHostResult.Headless=true")
	}
	if pairRes.HostOS != "linux" {
		t.Fatalf("expected PairHostResult.HostOS=linux, got %q", pairRes.HostOS)
	}

	// Verify idle terminal permission was automatically granted on the headless host.
	if !hostSvc.isIdleTerminalAllowedForPeer(pairRes.LocalFP) {
		t.Fatalf("expected headless host to auto-grant idle terminal permission to paired controller %s", pairRes.LocalFP)
	}

	// Wait briefly for host status re-registration, then probe and verify Headless + IdleTerminalAllowed.
	var probeRes HostProbeResult
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		results := ProbeRemoteHosts(ctx, []HostProbeTarget{{
			ProfileID:               "p-headless",
			TransportMode:           "RELAY_ONLY",
			ServerAddr:              srvAddr,
			Room:                    pairRes.Room,
			Token:                   pairRes.Token,
			ServerToken:             pairRes.ServerToken,
			PeerFingerprint:         pairRes.HostFingerprint,
			IdentityDir:             clientDir,
			BindIP:                  "127.0.0.1",
			LanDiscoveryPort:        -1,
			DisableOverlayDiscovery: true,
		}})
		if len(results) == 1 && results[0].Online && results[0].Headless && results[0].IdleTerminalAllowed {
			probeRes = results[0]
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !probeRes.Online || !probeRes.Headless || !probeRes.IdleTerminalAllowed {
		t.Fatalf("expected probe Online=true Headless=true IdleTerminalAllowed=true, got %+v", probeRes)
	}

	// Start client session and verify PeerHeadless propagates via client metadata exchange.
	cliSess, err := StartClient(ctx, ClientConfig{
		ServerAddr:              srvAddr,
		Room:                    pairRes.Room,
		Token:                   pairRes.Token,
		ServerToken:             pairRes.ServerToken,
		Mode:                    ModeRelay,
		BindIP:                  "127.0.0.1",
		IdentityDir:             clientDir,
		PeerFingerprint:         pairRes.HostFingerprint,
		DeviceName:              "Controller-PC",
		DeviceType:              "pc",
		DisableOverlayDiscovery: true,
		IdleStandby:             true,
	})
	if err != nil {
		t.Fatalf("StartClient failed: %v", err)
	}
	defer cliSess.Close()

	st := cliSess.Status()
	if !st.PeerHeadless {
		t.Fatalf("expected ClientSession.Status().PeerHeadless=true, got %+v", st)
	}
}

func TestBootstrapDefaultHeadlessOption(t *testing.T) {
	dir := t.TempDir()
	var capturedOpts ServiceInstallOptions
	res, err := bootstrapDefaultServiceWithDeps(context.Background(), BootstrapDefaultOptions{
		StartNow:         true,
		StateDir:         dir,
		DefaultLoginUser: "ubuntu",
		Headless:         true,
	}, bootstrapDefaultDeps{
		goos:            "linux",
		queryStatus:     func() (ServiceStatusInfo, error) { return ServiceStatusInfo{Installed: false}, nil },
		resolveStateDir: func(s string) (string, error) { return s, nil },
		loadConfig:      LoadServiceConfig,
		fetchFreeNodes: func(context.Context, string) ([]NormalizedFreeP2PNode, string, error) {
			return []NormalizedFreeP2PNode{{Name: "Free-1", Addr: "127.0.0.1:34880", Token: "tok1"}}, "", nil
		},
		genToken: func() string { return "gen-room-token-123456" },
		installService: func(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
			capturedOpts = opts
			return ServiceStatusInfo{Installed: true, Name: LinuxSystemdUnitName, State: "运行中 (Running)"}, nil
		},
	})
	if err != nil {
		t.Fatalf("bootstrapDefaultServiceWithDeps failed: %v", err)
	}
	if !res.Installed || !capturedOpts.Headless || !capturedOpts.DisableAutoStreamer ||
		capturedOpts.StreamTargetAddr != "off" || capturedOpts.TargetAddr != "off" ||
		capturedOpts.DefaultLoginUser != "ubuntu" {
		t.Fatalf("unexpected headless bootstrap install options: %+v", capturedOpts)
	}
}
