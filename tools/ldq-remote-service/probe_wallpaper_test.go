package tunnel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf16"
)

func buildTestWallpaperPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / w),
				G: uint8((y * 255) / h),
				B: 180,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func buildTestWallpaperBMP(w, h int) []byte {
	rowStride := ((w*24 + 31) / 32) * 4
	pixSize := rowStride * h
	fileSize := 54 + pixSize
	out := make([]byte, fileSize)
	out[0], out[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(out[2:6], uint32(fileSize))
	binary.LittleEndian.PutUint32(out[10:14], 54)
	binary.LittleEndian.PutUint32(out[14:18], 40)
	binary.LittleEndian.PutUint32(out[18:22], uint32(w))
	binary.LittleEndian.PutUint32(out[22:26], uint32(h))
	binary.LittleEndian.PutUint16(out[26:28], 1)
	binary.LittleEndian.PutUint16(out[28:30], 24)
	for y := 0; y < h; y++ {
		off := 54 + y*rowStride
		for x := 0; x < w; x++ {
			out[off+x*3+0] = 220
			out[off+x*3+1] = 120
			out[off+x*3+2] = 40
		}
	}
	return out
}

func TestEncodeWallpaperThumbnailJPEGScalesAndHashes(t *testing.T) {
	pngBytes := buildTestWallpaperPNG(640, 480) // 4:3 -> 16:9 crop + scale
	jpg, hashHex, err := EncodeWallpaperThumbnailJPEG(pngBytes)
	if err != nil {
		t.Fatalf("EncodeWallpaperThumbnailJPEG(png): %v", err)
	}
	if len(hashHex) != 16 {
		t.Fatalf("expected 16-char hash, got %q", hashHex)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatalf("decode thumbnail jpeg: %v", err)
	}
	if decoded.Bounds().Dx() != wallpaperThumbWidth || decoded.Bounds().Dy() != wallpaperThumbHeight {
		t.Fatalf("unexpected scaled dimensions: %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}

	bmpBytes := buildTestWallpaperBMP(200, 120)
	jpg2, hash2, err := EncodeWallpaperThumbnailJPEG(bmpBytes)
	if err != nil {
		t.Fatalf("EncodeWallpaperThumbnailJPEG(bmp): %v", err)
	}
	if len(jpg2) == 0 || hash2 == "" || hash2 == hashHex {
		t.Fatalf("unexpected bmp thumbnail result len=%d hash=%q", len(jpg2), hash2)
	}
	if len(jpg) > wallpaperMaxTargetJPEG || len(jpg2) > wallpaperMaxTargetJPEG {
		t.Fatalf("wallpaper exceeds bounded target size: png=%d bmp=%d", len(jpg), len(jpg2))
	}
}

func TestProbeRemoteHostsAndWallpaperSync(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "probe-srv-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	dummyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer dummyLn.Close()
	go func() {
		for {
			c, aErr := dummyLn.Accept()
			if aErr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	wpRaw := buildTestWallpaperPNG(320, 180)
	wpJpg, wpHash, err := EncodeWallpaperThumbnailJPEG(wpRaw)
	if err != nil {
		t.Fatalf("EncodeWallpaperThumbnailJPEG: %v", err)
	}

	hostDir := t.TempDir()
	clientDir := t.TempDir()

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:     srv.Addr().String(),
		Room:           "probe-room",
		HostName:       "DESKTOP-PROBE",
		Token:          "probe-srv-secret",
		TargetAddr:     dummyLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       hostDir,
		StrictMTLS:     true,
		AutoPinClients: false,
		LanPairPort:    -1,
		WallpaperProvider: func() ([]byte, string, error) {
			return wpJpg, wpHash, nil
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	// Wait briefly for host registration to reach relay server.
	time.Sleep(180 * time.Millisecond)

	directLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen direct: %v", err)
	}
	directAddr := directLn.Addr().(*net.TCPAddr)
	defer directLn.Close()

	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen closed: %v", err)
	}
	closedPort := closedLn.Addr().(*net.TCPAddr).Port
	_ = closedLn.Close()

	// 1. Read-only probe must detect online host, offline room, fingerprint mismatch, open/closed DIRECT_TCP.
	probes := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:       "online-host",
			TransportMode:   "P2P_FIRST",
			ServerAddr:      srv.Addr().String(),
			Room:            "probe-room",
			Token:           "probe-srv-secret",
			PeerFingerprint: hostSvc.Fingerprint(),
			IdentityDir:     clientDir,
		},
		{
			ProfileID:       "wrong-fp-host",
			TransportMode:   "P2P_FIRST",
			ServerAddr:      srv.Addr().String(),
			Room:            "probe-room",
			Token:           "probe-srv-secret",
			PeerFingerprint: "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
			IdentityDir:     clientDir,
		},
		{
			ProfileID:     "missing-room",
			TransportMode: "RELAY_ONLY",
			ServerAddr:    srv.Addr().String(),
			Room:          "non-existent-room",
			Token:         "probe-srv-secret",
			IdentityDir:   clientDir,
		},
		{
			ProfileID:     "direct-open",
			TransportMode: "DIRECT_TCP",
			Host:          "127.0.0.1",
			Port:          directAddr.Port,
		},
		{
			ProfileID:     "direct-closed",
			TransportMode: "DIRECT_TCP",
			Host:          "127.0.0.1",
			Port:          closedPort,
		},
		{
			ProfileID:       "direct-paired-open",
			TransportMode:   "DIRECT_TCP",
			Host:            "127.0.0.1",
			Port:            directAddr.Port,
			ServerAddr:      srv.Addr().String(),
			Room:            "probe-room",
			Token:           "probe-srv-secret",
			PeerFingerprint: hostSvc.Fingerprint(),
			IdentityDir:     clientDir,
		},
		{
			ProfileID:       "direct-paired-closed",
			TransportMode:   "DIRECT_TCP",
			Host:            "127.0.0.1",
			Port:            closedPort,
			ServerAddr:      srv.Addr().String(),
			Room:            "probe-room",
			Token:           "probe-srv-secret",
			PeerFingerprint: hostSvc.Fingerprint(),
			IdentityDir:     clientDir,
		},
	})

	if len(probes) != 7 {
		t.Fatalf("expected 7 probe results, got %d", len(probes))
	}
	if !probes[0].Online || probes[0].HostName != "DESKTOP-PROBE" || probes[0].WallpaperHash != wpHash {
		t.Fatalf("expected online-host probe online with name+wallpaper hash %q, got %+v", wpHash, probes[0])
	}
	if probes[1].Online {
		t.Fatalf("expected mismatched peer fingerprint probe to report offline, got %+v", probes[1])
	}
	if probes[2].Online {
		t.Fatalf("expected missing-room probe to report offline, got %+v", probes[2])
	}
	if !probes[3].Online || probes[3].LatencyMs <= 0 {
		t.Fatalf("expected direct-open probe to report online, got %+v", probes[3])
	}
	if probes[4].Online {
		t.Fatalf("expected direct-closed probe to report offline, got %+v", probes[4])
	}
	if !probes[5].Online || probes[5].LatencyMs <= 0 || probes[5].WallpaperHash != wpHash {
		t.Fatalf("expected paired DIRECT_TCP open host to report online with relay wallpaper hash %q, got %+v", wpHash, probes[5])
	}
	if probes[6].Online {
		t.Fatalf("expected paired DIRECT_TCP closed port to keep Online=false, got %+v", probes[6])
	}

	// Verify read-only probe did NOT populate rm.client on the server.
	srv.mu.Lock()
	rm := srv.roomByNameLocked("probe-room")
	srvClientPresent := rm != nil && rm.client != nil
	srv.mu.Unlock()
	if srvClientPresent {
		t.Fatalf("expected read-only MsgHostStatusQuery not to register rm.client")
	}

	// 2. PairHost carries wallpaper snapshot directly in PairEnrollResponse.
	pairStatus, err := hostSvc.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	pairRes, err := PairHost(ctx, PairHostRequest{
		IdentityDir: clientDir,
		DeviceName:  "Tester-PC",
		PinCode:     pairStatus.PinCode,
		ServerAddr:  srv.Addr().String(),
		BindIP:      "127.0.0.1",
		Timeout:     8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost: %v", err)
	}
	if pairRes.WallpaperHash != wpHash || pairRes.WallpaperBase64 == "" {
		t.Fatalf("expected PairHostResult to include wallpaper hash %q and base64, got hash=%q b64Len=%d",
			wpHash, pairRes.WallpaperHash, len(pairRes.WallpaperBase64))
	}
	decodedPaired, err := base64.StdEncoding.DecodeString(pairRes.WallpaperBase64)
	if err != nil || !bytes.Equal(decodedPaired, wpJpg) {
		t.Fatalf("paired wallpaper bytes mismatch (err=%v len=%d)", err, len(decodedPaired))
	}

	// 3. Authenticated FetchRemoteWallpaper downloads bytes when hash is empty, skips download when matching.
	snap1, unchanged1, err := FetchRemoteWallpaper(ctx, ClientConfig{
		ServerAddr:      srv.Addr().String(),
		Room:            "probe-room",
		Token:           "probe-srv-secret",
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     clientDir,
		PeerFingerprint: hostSvc.Fingerprint(),
	}, "")
	if err != nil {
		t.Fatalf("FetchRemoteWallpaper(initial): %v", err)
	}
	if unchanged1 || snap1.Hash != wpHash || !bytes.Equal(snap1.JPEG, wpJpg) {
		t.Fatalf("unexpected initial wallpaper fetch: unchanged=%v hash=%q len=%d", unchanged1, snap1.Hash, len(snap1.JPEG))
	}

	snap2, unchanged2, err := FetchRemoteWallpaper(ctx, ClientConfig{
		ServerAddr:      srv.Addr().String(),
		Room:            "probe-room",
		Token:           "probe-srv-secret",
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     clientDir,
		PeerFingerprint: hostSvc.Fingerprint(),
	}, wpHash)
	if err != nil {
		t.Fatalf("FetchRemoteWallpaper(unchanged): %v", err)
	}
	if !unchanged2 || snap2.Hash != wpHash || len(snap2.JPEG) != 0 {
		t.Fatalf("expected unchanged=true without payload, got unchanged=%v hash=%q len=%d", unchanged2, snap2.Hash, len(snap2.JPEG))
	}

	// 4. Verify end-to-end RelayRttMs aggregation on server + probe.
	srv.mu.Lock()
	if rmProbe := srv.roomByNameLocked("probe-room"); rmProbe != nil && rmProbe.host != nil && rmProbe.host.v4 != nil {
		rmProbe.host.v4.hostRelayRttMs = 42
	}
	srv.mu.Unlock()

	relayProbe := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:       "relay-e2e-host",
			TransportMode:   "RELAY_ONLY",
			ServerAddr:      srv.Addr().String(),
			Room:            "probe-room",
			Token:           "probe-srv-secret",
			PeerFingerprint: hostSvc.Fingerprint(),
			IdentityDir:     clientDir,
		},
	})
	if len(relayProbe) != 1 || !relayProbe[0].Online || relayProbe[0].ProbeRoute != "relay" || relayProbe[0].LatencyMs < 43 {
		t.Fatalf("expected RELAY_ONLY end-to-end probe route=relay & latency >= 43ms (client-relay + 42ms host-relay), got %+v", relayProbe)
	}

	// 5. Verify P2P_FIRST with non-responding direct P2P & P2P-only node does NOT leak signaling RTT (~200ms) into LatencyMs.
	srvNoRelay, err := StartServer(ServerConfig{
		ListenAddr:   "127.0.0.1:0",
		Token:        "p2p-only-secret",
		DisableRelay: true,
	})
	if err != nil {
		t.Fatalf("StartServer(p2p-only): %v", err)
	}
	defer srvNoRelay.Close()
	go func() { _ = srvNoRelay.Run(ctx) }()

	blockDirectHost, err := StartHost(HostConfig{
		ServerAddr:     srvNoRelay.Addr().String(),
		Room:           "p2p-unpunched-room",
		HostName:       "NAT-BLOCKED-HOST",
		Token:          "p2p-only-secret",
		TargetAddr:     dummyLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       t.TempDir(),
		StrictMTLS:     true,
		AutoPinClients: false,
		LanPairPort:    -1,
	})
	if err != nil {
		t.Fatalf("StartHost(IgnorePunch): %v", err)
	}
	blockDirectHost.ignorePunch = true
	defer blockDirectHost.Close()
	go func() { _ = blockDirectHost.Run(ctx) }()

	regDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(regDeadline) {
		srvNoRelay.mu.Lock()
		rmBlocked := srvNoRelay.roomByNameLocked("p2p-unpunched-room")
		ready := rmBlocked != nil && rmBlocked.host != nil && rmBlocked.host.v4 != nil
		if ready {
			rmBlocked.host.v4.hostRelayRttMs = 180
		}
		srvNoRelay.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	p2pBlockedRes := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:       "p2p-unpunched",
			TransportMode:   "P2P_FIRST",
			ServerAddr:      srvNoRelay.Addr().String(),
			Room:            "p2p-unpunched-room",
			Token:           "p2p-only-secret",
			PeerFingerprint: blockDirectHost.Fingerprint(),
			IdentityDir:     clientDir,
			BindIP:          "127.0.0.1",
		},
	})
	if len(p2pBlockedRes) != 1 || !p2pBlockedRes[0].Online || !p2pBlockedRes[0].RelayDisabled || p2pBlockedRes[0].ProbeRoute != "p2p" || p2pBlockedRes[0].LatencyMs != 0 {
		t.Fatalf("expected P2P_FIRST unpunched probe to report online=true relayDisabled=true route=p2p latencyMs=0 (never 180+ms signaling RTT), got %+v", p2pBlockedRes)
	}
}

func TestResolveProbeLatencyAndRouteByMode(t *testing.T) {
	cases := []struct {
		name              string
		mode              string
		relayDisabled     bool
		bestLanMs         int64
		bestWanP2PMs      int64
		bestRelayE2EMs    int64
		bestRelayClientMs int64
		wantLat           int64
		wantRoute         string
	}{
		{
			name:              "P2P_FIRST prefers LAN over WAN P2P and Relay",
			mode:              "P2P_FIRST",
			bestLanMs:         6,
			bestWanP2PMs:      28,
			bestRelayE2EMs:    195,
			bestRelayClientMs: 95,
			wantLat:           6,
			wantRoute:         "lan",
		},
		{
			name:              "P2P_FIRST uses direct WAN P2P when LAN unavailable",
			mode:              "P2P_FIRST",
			bestWanP2PMs:      31,
			bestRelayE2EMs:    210,
			bestRelayClientMs: 110,
			wantLat:           31,
			wantRoute:         "p2p",
		},
		{
			name:              "P2P_FIRST omits relay RTT when direct P2P unmeasured",
			mode:              "P2P_FIRST",
			relayDisabled:     false,
			bestRelayE2EMs:    200,
			bestRelayClientMs: 100,
			wantLat:           0,
			wantRoute:         "p2p",
		},
		{
			name:              "P2P_FIRST omits signaling RTT for P2P-only node",
			mode:              "P2P_FIRST",
			relayDisabled:     true,
			bestRelayE2EMs:    205,
			bestRelayClientMs: 105,
			wantLat:           0,
			wantRoute:         "p2p",
		},
		{
			name:              "RELAY_ONLY sums both relay legs and ignores LAN/P2P",
			mode:              "RELAY_ONLY",
			bestLanMs:         4,
			bestWanP2PMs:      20,
			bestRelayE2EMs:    145,
			bestRelayClientMs: 70,
			wantLat:           145,
			wantRoute:         "relay",
		},
		{
			name:              "RELAY_ONLY reports 0 when all servers disable relay",
			mode:              "RELAY_ONLY",
			relayDisabled:     true,
			bestRelayE2EMs:    145,
			bestRelayClientMs: 70,
			wantLat:           0,
			wantRoute:         "relay",
		},
	}
	for _, tc := range cases {
		gotLat, gotRoute := resolveProbeLatencyAndRoute(
			tc.mode,
			tc.relayDisabled,
			tc.bestLanMs,
			tc.bestWanP2PMs,
			tc.bestRelayE2EMs,
			tc.bestRelayClientMs,
		)
		if gotLat != tc.wantLat || gotRoute != tc.wantRoute {
			t.Fatalf("%s: got (%d, %q), want (%d, %q)", tc.name, gotLat, gotRoute, tc.wantLat, tc.wantRoute)
		}
	}
}

func TestWindowsWallpaperMetadataHelpers(t *testing.T) {
	// 1. TranscodedImageCache UTF-16LE decoder (24-byte header + UTF-16LE path + NUL).
	samplePath := `C:\Users\Administrator\AppData\Roaming\Wallpaper\sunset.jpg`
	u16 := utf16.Encode([]rune(samplePath))
	raw := make([]byte, 24+len(u16)*2+6)
	for i, code := range u16 {
		binary.LittleEndian.PutUint16(raw[24+i*2:24+i*2+2], code)
	}
	gotPath := parseTranscodedImageCachePath(raw)
	if gotPath != samplePath {
		t.Fatalf("parseTranscodedImageCachePath=%q, want %q", gotPath, samplePath)
	}
	if parseTranscodedImageCachePath(make([]byte, 24)) != "" {
		t.Fatalf("expected empty result when TranscodedImageCache has no payload")
	}

	// 2. Variable expansion and .theme INI Wallpaper extraction.
	vars := map[string]string{
		"SYSTEMROOT": `C:\Windows`,
		"USERPROFILE": `C:\Users\alice`,
	}
	themeINI := "\xef\xbb\xbf[Theme]\r\nDisplayName=Dark\r\n[Control Panel\\Desktop]\r\nWallpaper=%SystemRoot%\\web\\wallpaper\\Windows\\img19.jpg\r\n"
	gotThemeWP := parseThemeWallpaperINI(themeINI, vars, func(string) string { return "" })
	if gotThemeWP != `C:\Windows\web\wallpaper\Windows\img19.jpg` {
		t.Fatalf("parseThemeWallpaperINI=%q", gotThemeWP)
	}

	// 3. Solid color RGB parser and JPEG encoder.
	r, g, b, ok := parseRGBColorString("0 120 215")
	if !ok || r != 0 || g != 120 || b != 215 {
		t.Fatalf("parseRGBColorString unexpected: (%d,%d,%d,%v)", r, g, b, ok)
	}
	jpg, h, err := EncodeSolidColorThumbnailJPEG(r, g, b)
	if err != nil || len(jpg) == 0 || len(h) != 16 {
		t.Fatalf("EncodeSolidColorThumbnailJPEG failed: len=%d hash=%q err=%v", len(jpg), h, err)
	}
}

func TestFetchRemoteWallpaperOverP2POnlyServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvNoRelay, err := StartServer(ServerConfig{
		ListenAddr:   "127.0.0.1:0",
		Token:        "p2p-wp-secret",
		DisableRelay: true,
	})
	if err != nil {
		t.Fatalf("StartServer(p2p-only): %v", err)
	}
	defer srvNoRelay.Close()
	go func() { _ = srvNoRelay.Run(ctx) }()

	dummyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer dummyLn.Close()
	go func() {
		for {
			c, aErr := dummyLn.Accept()
			if aErr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	wpRaw := buildTestWallpaperPNG(320, 180)
	wpJpg, wpHash, err := EncodeWallpaperThumbnailJPEG(wpRaw)
	if err != nil {
		t.Fatalf("EncodeWallpaperThumbnailJPEG: %v", err)
	}

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:     srvNoRelay.Addr().String(),
		Room:           "p2p-wp-room",
		HostName:       "P2P-WP-HOST",
		Token:          "p2p-wp-secret",
		TargetAddr:     dummyLn.Addr().String(),
		BindIP:         "127.0.0.1",
		StateDir:       t.TempDir(),
		AutoPinClients: true,
		LanPairPort:    -1,
		WallpaperProvider: func() ([]byte, string, error) {
			return wpJpg, wpHash, nil
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	// Wait until host finishes registering on signaling server.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		srvNoRelay.mu.Lock()
		rm := srvNoRelay.roomByNameLocked("p2p-wp-room")
		ready := rm != nil && rm.host != nil && rm.host.v4 != nil
		srvNoRelay.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	clientDir := t.TempDir()
	snap, unchanged, err := FetchRemoteWallpaper(ctx, ClientConfig{
		ServerAddr:         srvNoRelay.Addr().String(),
		Room:               "p2p-wp-room",
		Token:              "p2p-wp-secret",
		Mode:               ModeP2P,
		AllowRelayFallback: true,
		AggressivePunch:    true,
		PunchTimeout:       1100 * time.Millisecond,
		BindIP:             "127.0.0.1",
		IdentityDir:        clientDir,
		PeerFingerprint:    hostSvc.Fingerprint(),
		STUNProbeAddrs:     []string{},
	}, "")
	if err != nil {
		t.Fatalf("FetchRemoteWallpaper(P2P-only): %v", err)
	}
	if unchanged || snap.Hash != wpHash || !bytes.Equal(snap.JPEG, wpJpg) {
		t.Fatalf("unexpected P2P-only wallpaper fetch: unchanged=%v hash=%q len=%d", unchanged, snap.Hash, len(snap.JPEG))
	}
}

func buildTestWallpaperJPEG(w, h int, accent uint8) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / w),
				G: uint8((y * 255) / h),
				B: accent,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82})
	return buf.Bytes()
}

func TestFileWallpaperProviderPortraitPreservedAndUpdated(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "portrait-wp-secret",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	dummyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer dummyLn.Close()
	go func() {
		for {
			c, aErr := dummyLn.Accept()
			if aErr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	hostDir := t.TempDir()
	clientDir := t.TempDir()
	wpPath := filepath.Join(hostDir, HostWallpaperFileName)
	portrait1 := buildTestWallpaperJPEG(450, 960, 140)
	if len(portrait1) == 0 || len(portrait1) > wallpaperMaxTargetJPEG {
		t.Fatalf("unexpected portrait1 jpeg size=%d", len(portrait1))
	}
	if err := os.WriteFile(wpPath, portrait1, 0o600); err != nil {
		t.Fatalf("WriteFile(portrait1): %v", err)
	}
	hash1 := ComputeWallpaperHash(portrait1)

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:        srv.Addr().String(),
		Room:              "portrait-wp-room",
		HostName:          "ANDROID-PHONE",
		Token:             "portrait-wp-secret",
		TargetAddr:        dummyLn.Addr().String(),
		BindIP:            "127.0.0.1",
		StateDir:          hostDir,
		StrictMTLS:        true,
		AutoPinClients:    false,
		LanPairPort:       -1,
		WallpaperProvider: NewFileWallpaperProvider(wpPath),
		STUNProbeAddrs:    []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		rm := srv.roomByNameLocked("portrait-wp-room")
		ready := rm != nil && rm.host != nil && rm.host.v4 != nil
		srv.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	probes := ProbeRemoteHosts(ctx, []HostProbeTarget{
		{
			ProfileID:       "android-phone",
			TransportMode:   "RELAY_ONLY",
			ServerAddr:      srv.Addr().String(),
			Room:            "portrait-wp-room",
			Token:           "portrait-wp-secret",
			PeerFingerprint: hostSvc.Fingerprint(),
			IdentityDir:     clientDir,
			BindIP:          "127.0.0.1",
		},
	})
	if len(probes) != 1 || !probes[0].Online || probes[0].WallpaperHash != hash1 {
		t.Fatalf("expected probe WallpaperHash %q, got %+v", hash1, probes)
	}

	pairStatus, err := hostSvc.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	pairRes, err := PairHost(ctx, PairHostRequest{
		IdentityDir: clientDir,
		DeviceName:  "Controller-PC",
		PinCode:     pairStatus.PinCode,
		ServerAddr:  srv.Addr().String(),
		BindIP:      "127.0.0.1",
		Timeout:     8 * time.Second,
	})
	if err != nil {
		t.Fatalf("PairHost: %v", err)
	}
	if pairRes.WallpaperHash != hash1 || pairRes.WallpaperBase64 == "" {
		t.Fatalf("expected paired portrait wallpaper hash %q, got hash=%q b64Len=%d", hash1, pairRes.WallpaperHash, len(pairRes.WallpaperBase64))
	}
	pairedBytes, err := base64.StdEncoding.DecodeString(pairRes.WallpaperBase64)
	if err != nil || !bytes.Equal(pairedBytes, portrait1) {
		t.Fatalf("paired wallpaper bytes mismatch: err=%v len=%d", err, len(pairedBytes))
	}
	pairedImg, err := jpeg.Decode(bytes.NewReader(pairedBytes))
	if err != nil || pairedImg.Bounds().Dx() != 450 || pairedImg.Bounds().Dy() != 960 {
		t.Fatalf("expected preserved portrait 450x960 dimensions, got err=%v bounds=%v", err, func() image.Rectangle {
			if pairedImg == nil {
				return image.Rectangle{}
			}
			return pairedImg.Bounds()
		}())
	}

	cfg := ClientConfig{
		ServerAddr:      srv.Addr().String(),
		Room:            "portrait-wp-room",
		Token:           "portrait-wp-secret",
		Mode:            ModeRelay,
		BindIP:          "127.0.0.1",
		IdentityDir:     clientDir,
		PeerFingerprint: hostSvc.Fingerprint(),
		STUNProbeAddrs:  []string{},
	}
	snap1, unchanged1, err := FetchRemoteWallpaper(ctx, cfg, "")
	if err != nil {
		t.Fatalf("FetchRemoteWallpaper(initial): %v", err)
	}
	if unchanged1 || snap1.Hash != hash1 || !bytes.Equal(snap1.JPEG, portrait1) {
		t.Fatalf("unexpected initial fetch: unchanged=%v hash=%q len=%d", unchanged1, snap1.Hash, len(snap1.JPEG))
	}
	snapSame, unchangedSame, err := FetchRemoteWallpaper(ctx, cfg, hash1)
	if err != nil {
		t.Fatalf("FetchRemoteWallpaper(unchanged): %v", err)
	}
	if !unchangedSame || snapSame.Hash != hash1 || len(snapSame.JPEG) != 0 {
		t.Fatalf("expected unchanged=true when knownHash matches, got unchanged=%v hash=%q len=%d", unchangedSame, snapSame.Hash, len(snapSame.JPEG))
	}

	portrait2 := buildTestWallpaperJPEG(420, 900, 230)
	if err := os.WriteFile(wpPath, portrait2, 0o600); err != nil {
		t.Fatalf("WriteFile(portrait2): %v", err)
	}
	// Ensure modtime/size change triggers refresh after cache invalidation.
	hostSvc.InvalidateWallpaperCache()
	hash2 := ComputeWallpaperHash(portrait2)
	snap2, unchanged2, err := FetchRemoteWallpaper(ctx, cfg, hash1)
	if err != nil {
		t.Fatalf("FetchRemoteWallpaper(updated): %v", err)
	}
	if unchanged2 || snap2.Hash != hash2 || !bytes.Equal(snap2.JPEG, portrait2) {
		t.Fatalf("unexpected updated wallpaper fetch: unchanged=%v hash=%q len=%d wantHash=%q", unchanged2, snap2.Hash, len(snap2.JPEG), hash2)
	}
	img2, err := jpeg.Decode(bytes.NewReader(snap2.JPEG))
	if err != nil || img2.Bounds().Dx() != 420 || img2.Bounds().Dy() != 900 {
		t.Fatalf("expected updated 420x900 portrait dimensions, got err=%v img=%v", err, img2)
	}

	if err := os.Remove(wpPath); err != nil {
		t.Fatalf("Remove(wpPath): %v", err)
	}
	hostSvc.InvalidateWallpaperCache()
	cleared := hostSvc.currentWallpaperSnapshot()
	if len(cleared.JPEG) != 0 || cleared.Hash != "" {
		t.Fatalf("expected cleared snapshot after file removal, got len=%d hash=%q", len(cleared.JPEG), cleared.Hash)
	}
}
