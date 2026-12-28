package tunnel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestChooseControllerProfileSource(t *testing.T) {
	cases := []struct {
		name            string
		goos            string
		env             string
		desktopExists   bool
		headlessExists  bool
		svcHeadless     bool
		isLinuxRoot     bool
		want            ControllerProfileSource
	}{
		{name: "env forces desktop", goos: "linux", env: "desktop", headlessExists: true, svcHeadless: true, isLinuxRoot: true, want: ControllerSourceDesktop},
		{name: "env forces headless", goos: "windows", env: "headless", desktopExists: true, want: ControllerSourceHeadless},
		{name: "headless service wins", goos: "linux", desktopExists: true, headlessExists: true, svcHeadless: true, want: ControllerSourceHeadless},
		{name: "desktop profiles win when not headless svc", goos: "linux", desktopExists: true, headlessExists: true, want: ControllerSourceDesktop},
		{name: "windows defaults to desktop", goos: "windows", want: ControllerSourceDesktop},
		{name: "darwin defaults to desktop", goos: "darwin", want: ControllerSourceDesktop},
		{name: "linux root defaults to headless", goos: "linux", isLinuxRoot: true, want: ControllerSourceHeadless},
		{name: "linux user defaults to desktop", goos: "linux", isLinuxRoot: false, want: ControllerSourceDesktop},
		{name: "existing headless peers used when no desktop file", goos: "linux", headlessExists: true, want: ControllerSourceHeadless},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ChooseControllerProfileSource(tc.goos, tc.env, tc.desktopExists, tc.headlessExists, tc.svcHeadless, tc.isLinuxRoot)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDesktopClientProfilesRoundTripPreservesUnknownFields(t *testing.T) {
	stateDir := t.TempDir()

	encTok, err := ProtectProfileSecretForStateDir(stateDir, "room-secret-123")
	if err != nil {
		t.Fatalf("ProtectProfileSecret tunnelToken: %v", err)
	}
	encSrvTok, err := ProtectProfileSecretForStateDir(stateDir, "srv-secret-456")
	if err != nil {
		t.Fatalf("ProtectProfileSecret serverToken: %v", err)
	}
	encRelayTok, err := ProtectProfileSecretForStateDir(stateDir, "srv-secret-456")
	if err != nil {
		t.Fatalf("ProtectProfileSecret relayToken: %v", err)
	}
	encRDPPass, err := ProtectProfileSecretForStateDir(stateDir, "rdp-pass-keep-me")
	if err != nil {
		t.Fatalf("ProtectProfileSecret rdpPass: %v", err)
	}

	rawProfiles := []map[string]any{
		{
			"id":                  "prof-1",
			"name":                "Office-Win",
			"hostOs":              "windows",
			"transportMode":       "P2P_FIRST",
			"autoSwitchRelay":     true,
			"aggressivePunch":     true,
			"punchStrength":       "auto",
			"tunnelServer":        "relay.example.com:34880",
			"tunnelPort":          34880,
			"tunnelRoom":          "office-win-abcd1234",
			"tunnelToken":         encTok,
			"tunnelServerToken":   encSrvTok,
			"peerCertFingerprint": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			"relayServers": []map[string]any{
				{"name": "Primary", "addr": "relay.example.com:34880", "token": encRelayTok},
			},
			"password":          encRDPPass,
			"wallpaperHash":     "deadbeef",
			"streamFps":         60,
			"selectedDisplayId": "DISPLAY1",
			"displayOverrides":  map[string]any{"DISPLAY1": map[string]any{"width": 2560, "height": 1440, "scalePercent": 150}},
		},
		{
			"id":            "prof-2",
			"name":          "Direct-LAN",
			"hostOs":        "linux",
			"transportMode": "DIRECT_TCP",
			"host":          "192.168.1.20",
			"port":          3389,
		},
	}
	blob, err := json.MarshalIndent(rawProfiles, "", "  ")
	if err != nil {
		t.Fatalf("marshal seed profiles: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, DesktopClientProfilesFileName), blob, 0o600); err != nil {
		t.Fatalf("write seed client_profiles.json: %v", err)
	}

	// Load & verify decryption + DIRECT_TCP preservation.
	peers, err := LoadDesktopClientPeers(stateDir)
	if err != nil {
		t.Fatalf("LoadDesktopClientPeers: %v", err)
	}
	if len(peers) != 2 {
		t.Fatalf("expected 2 peers, got %d", len(peers))
	}
	if peers[0].TunnelToken != "room-secret-123" {
		t.Fatalf("unexpected tunnelToken: %q", peers[0].TunnelToken)
	}
	if peers[0].TunnelServerToken != "srv-secret-456" {
		t.Fatalf("unexpected tunnelServerToken: %q", peers[0].TunnelServerToken)
	}
	if len(peers[0].RelayServers) != 1 || peers[0].RelayServers[0].Token != "srv-secret-456" {
		t.Fatalf("unexpected relay token: %+v", peers[0].RelayServers)
	}
	if !peers[0].HasTunnelCredentials() {
		t.Fatalf("expected prof-1 to have tunnel credentials")
	}
	if peers[1].TransportMode != "DIRECT_TCP" || peers[1].HasTunnelCredentials() {
		t.Fatalf("expected prof-2 DIRECT_TCP without tunnel credentials, got mode=%q has=%v", peers[1].TransportMode, peers[1].HasTunnelCredentials())
	}

	// Rename & update transport, then verify untouched GUI fields & ciphertexts stayed intact.
	if _, err := RenameDesktopClientProfile(stateDir, "1", "Office-Renamed"); err != nil {
		t.Fatalf("RenameDesktopClientProfile: %v", err)
	}
	autoOff := false
	if _, err := SetDesktopClientTransport(stateDir, "Office-Renamed", "RELAY_ONLY", &autoOff, "gentle"); err != nil {
		t.Fatalf("SetDesktopClientTransport: %v", err)
	}

	afterBytes, err := os.ReadFile(filepath.Join(stateDir, DesktopClientProfilesFileName))
	if err != nil {
		t.Fatalf("read mutated profiles: %v", err)
	}
	var afterRaw []map[string]json.RawMessage
	if err := json.Unmarshal(afterBytes, &afterRaw); err != nil {
		t.Fatalf("unmarshal mutated profiles: %v", err)
	}
	if decodeRawStringField(afterRaw[0], "name") != "Office-Renamed" {
		t.Fatalf("name not updated: %s", string(afterRaw[0]["name"]))
	}
	if decodeRawStringField(afterRaw[0], "transportMode") != "RELAY_ONLY" {
		t.Fatalf("transportMode not updated: %s", string(afterRaw[0]["transportMode"]))
	}
	if decodeRawBoolField(afterRaw[0], "autoSwitchRelay", true) != false {
		t.Fatalf("autoSwitchRelay not updated: %s", string(afterRaw[0]["autoSwitchRelay"]))
	}
	if decodeRawBoolField(afterRaw[0], "aggressivePunch", true) != false {
		t.Fatalf("expected aggressivePunch=false for gentle punchStrength")
	}
	if decodeRawStringField(afterRaw[0], "wallpaperHash") != "deadbeef" {
		t.Fatalf("wallpaperHash lost: %s", string(afterRaw[0]["wallpaperHash"]))
	}
	if decodeRawIntField(afterRaw[0], "streamFps") != 60 {
		t.Fatalf("streamFps lost: %s", string(afterRaw[0]["streamFps"]))
	}
	if decodeRawStringField(afterRaw[0], "password") != encRDPPass {
		t.Fatalf("encrypted password changed unexpectedly")
	}
	if decodeRawStringField(afterRaw[0], "tunnelToken") != encTok {
		t.Fatalf("encrypted tunnelToken changed unexpectedly")
	}
	if _, ok := afterRaw[0]["displayOverrides"]; !ok {
		t.Fatalf("displayOverrides lost after mutation")
	}

	// Remove second entry and confirm first remains.
	rem, err := RemoveDesktopClientProfile(stateDir, "Direct-LAN")
	if err != nil {
		t.Fatalf("RemoveDesktopClientProfile: %v", err)
	}
	if rem.ID != "prof-2" {
		t.Fatalf("unexpected removed ID: %q", rem.ID)
	}
	peersAfter, err := LoadDesktopClientPeers(stateDir)
	if err != nil || len(peersAfter) != 1 || peersAfter[0].ID != "prof-1" {
		t.Fatalf("unexpected peers after remove: %+v err=%v", peersAfter, err)
	}
}

func TestDesktopMountsIsolatedFromClientProfiles(t *testing.T) {
	stateDir := t.TempDir()
	encTok, err := ProtectProfileSecretForStateDir(stateDir, "room-tok")
	if err != nil {
		t.Fatalf("ProtectProfileSecret: %v", err)
	}
	seed := []map[string]any{
		{
			"id":            "prof-linux",
			"name":          "Mac-Mini",
			"hostOs":        "darwin",
			"transportMode": "P2P_FIRST",
			"tunnelRoom":    "mac-room",
			"tunnelToken":   encTok,
			"tunnelServer":  "relay.example.com:34880",
			"tunnelPort":    34880,
		},
	}
	blob, err := json.MarshalIndent(seed, "", "  ")
	if err != nil {
		t.Fatalf("marshal seed: %v", err)
	}
	profPath := filepath.Join(stateDir, DesktopClientProfilesFileName)
	if err := os.WriteFile(profPath, blob, 0o600); err != nil {
		t.Fatalf("write client_profiles.json: %v", err)
	}
	origBytes, err := os.ReadFile(profPath)
	if err != nil {
		t.Fatalf("read orig client_profiles.json: %v", err)
	}

	// Add a mount rule in desktop mode (headless=false).
	if _, err := MutateMountPeersForMode(stateDir, false, func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
		p, idx, rErr := ResolveHeadlessPeer(peers, "1")
		if rErr != nil {
			return peers, false, rErr
		}
		p.Mounts = append(p.Mounts, NormalizeMountRule(MountRule{
			ID:         "mnt-test-1",
			MountPoint: filepath.Join(stateDir, "mnt-mac"),
			ReadOnly:   true,
			Enabled:    true,
		}, p.Name))
		peers[idx] = p
		return peers, true, nil
	}); err != nil {
		t.Fatalf("MutateMountPeersForMode add: %v", err)
	}

	// Verify client_profiles.json stayed byte-for-byte untouched.
	afterBytes, err := os.ReadFile(profPath)
	if err != nil {
		t.Fatalf("read after client_profiles.json: %v", err)
	}
	if string(afterBytes) != string(origBytes) {
		t.Fatalf("client_profiles.json was modified unexpectedly:\nbefore=%s\nafter=%s", origBytes, afterBytes)
	}

	// Verify LoadMountPeersForMode merges desktop_mounts.json back cleanly.
	loaded, err := LoadMountPeersForMode(stateDir, false)
	if err != nil {
		t.Fatalf("LoadMountPeersForMode: %v", err)
	}
	if len(loaded) != 1 || len(loaded[0].Mounts) != 1 || loaded[0].Mounts[0].ID != "mnt-test-1" || !loaded[0].Mounts[0].ReadOnly {
		t.Fatalf("unexpected loaded desktop mounts: %+v", loaded)
	}

	// Verify removing clears desktop_mounts.json entry.
	if _, err := MutateMountPeersForMode(stateDir, false, func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
		pi, ri, rErr := resolveSavedMountRule(peers, "", "mnt-test-1")
		if rErr != nil {
			return peers, false, rErr
		}
		peers[pi].Mounts = append(peers[pi].Mounts[:ri], peers[pi].Mounts[ri+1:]...)
		return peers, true, nil
	}); err != nil {
		t.Fatalf("MutateMountPeersForMode remove: %v", err)
	}
	mountsMap, err := LoadDesktopMounts(stateDir)
	if err != nil || len(mountsMap) != 0 {
		t.Fatalf("expected empty desktop_mounts.json after remove, got %+v err=%v", mountsMap, err)
	}
}
