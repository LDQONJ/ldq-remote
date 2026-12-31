package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassifyMacAudioDriverStatus(t *testing.T) {
	cases := []struct {
		name           string
		probe          macAudioDriverProbe
		wantState      string
		wantDetailPart string
	}{
		{
			name: "ready without update",
			probe: macAudioDriverProbe{
				Installed:        true,
				Active:           true,
				BundledAvailable: true,
			},
			wantState:      "ready",
			wantDetailPart: "LDQ Remote Microphone",
		},
		{
			name: "ready with update available",
			probe: macAudioDriverProbe{
				Installed:        true,
				Active:           true,
				BundledAvailable: true,
				UpdateAvailable:  true,
			},
			wantState:      "update_available",
			wantDetailPart: "新版驱动",
		},
		{
			name: "installed but not loaded by coreaudiod",
			probe: macAudioDriverProbe{
				Installed:        true,
				Active:           false,
				BundledAvailable: true,
			},
			wantState:      "not_loaded",
			wantDetailPart: "尚未加载",
		},
		{
			name: "not installed but blackhole fallback present",
			probe: macAudioDriverProbe{
				Installed:          false,
				Active:             false,
				BundledAvailable:   true,
				BlackHoleAvailable: true,
			},
			wantState:      "blackhole_fallback",
			wantDetailPart: "BlackHole 2ch",
		},
		{
			name: "not installed with bundled driver available",
			probe: macAudioDriverProbe{
				Installed:        false,
				Active:           false,
				BundledAvailable: true,
			},
			wantState:      "not_installed",
			wantDetailPart: "一键安装",
		},
		{
			name:           "not installed without bundled driver",
			probe:          macAudioDriverProbe{},
			wantState:      "not_installed",
			wantDetailPart: ".pkg",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyMacAudioDriverStatus(tc.probe)
			if got.State != tc.wantState {
				t.Fatalf("state=%q, want %q (detail=%q)", got.State, tc.wantState, got.Detail)
			}
			if !strings.Contains(got.Detail, tc.wantDetailPart) {
				t.Fatalf("detail=%q does not contain %q", got.Detail, tc.wantDetailPart)
			}
		})
	}
}

func writeFakeMacAudioDriver(t *testing.T, binBytes []byte, plistXML string) string {
	t.Helper()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "Contents", "MacOS")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if binBytes != nil {
		if err := os.WriteFile(filepath.Join(binDir, "LDQRemoteAudio"), binBytes, 0o755); err != nil {
			t.Fatalf("write binary: %v", err)
		}
	}
	if plistXML != "" {
		if err := os.WriteFile(filepath.Join(dir, "Contents", "Info.plist"), []byte(plistXML), 0o644); err != nil {
			t.Fatalf("write plist: %v", err)
		}
	}
	return dir
}

func TestReadMacAudioDriverFingerprint(t *testing.T) {
	plistA := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>CFBundleVersion</key>
  <string>0.3.9</string>
  <key>Nested</key>
  <dict>
    <key>LDQDriverContentSHA256</key>
    <string>wrong-nested</string>
  </dict>
  <key>LDQDriverContentSHA256</key>
  <string>  abc123def456  </string>
</dict>
</plist>`
	plistASameNewVer := strings.Replace(plistA, "0.3.9", "0.3.10", 1)
	plistB := strings.Replace(plistA, "abc123def456", "999888777666", 1)
	plistNoKey := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleVersion</key><string>0.3.9</string></dict></plist>`

	// Same content SHA must match even when binary signature bytes and app version differ.
	drvA1 := writeFakeMacAudioDriver(t, []byte("signed-at-t1"), plistA)
	drvA2 := writeFakeMacAudioDriver(t, []byte("signed-at-t2"), plistASameNewVer)
	fpA1 := readMacAudioDriverFingerprint(drvA1)
	fpA2 := readMacAudioDriverFingerprint(drvA2)
	if fpA1 != "content:abc123def456" {
		t.Fatalf("fpA1=%q, want content:abc123def456", fpA1)
	}
	if fpA1 != fpA2 {
		t.Fatalf("expected matching fingerprints across version/signature changes: %q vs %q", fpA1, fpA2)
	}

	// Changed content SHA must trigger an update.
	drvB := writeFakeMacAudioDriver(t, []byte("signed-at-t1"), plistB)
	if fpB := readMacAudioDriverFingerprint(drvB); fpB != "content:999888777666" || fpB == fpA1 {
		t.Fatalf("fpB=%q, want distinct content:999888777666", fpB)
	}

	// Legacy bundle without content hash falls back to binary SHA-256 and differs from content-hashed bundle.
	drvOld := writeFakeMacAudioDriver(t, []byte("signed-at-t1"), plistNoKey)
	fpOld := readMacAudioDriverFingerprint(drvOld)
	if !strings.HasPrefix(fpOld, "bin:") {
		t.Fatalf("fpOld=%q, want bin: prefix", fpOld)
	}
	if fpOld == fpA1 {
		t.Fatalf("expected legacy bin fingerprint to differ from content fingerprint")
	}

	// Missing binary returns empty string even if Info.plist exists.
	drvNoBin := writeFakeMacAudioDriver(t, nil, plistA)
	if fpNoBin := readMacAudioDriverFingerprint(drvNoBin); fpNoBin != "" {
		t.Fatalf("fpNoBin=%q, want empty", fpNoBin)
	}
}
