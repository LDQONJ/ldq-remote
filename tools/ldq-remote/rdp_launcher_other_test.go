//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaunchPreferredRemoteViewerRejectsRDPBeforeBinaryLookup(t *testing.T) {
	tmpDir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("Chdir(%q): %v", tmpDir, err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// Place a dummy ldq-remote-viewer executable in cwd so FindViewerBinaryPath() resolves non-empty.
	dummyViewer := filepath.Join(tmpDir, "ldq-remote-viewer")
	if err := os.WriteFile(dummyViewer, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("WriteFile dummy viewer: %v", err)
	}
	if got := FindViewerBinaryPath(); got == "" {
		t.Fatalf("expected FindViewerBinaryPath to find dummy viewer in %s", tmpDir)
	}

	_, err = LaunchPreferredRemoteViewer(&App{}, RemoteHostProfile{
		ID:              "rdp-test",
		Name:            "Windows RDP Host",
		SessionProtocol: SessionProtocolRDP,
	}, "127.0.0.1", 3389)
	if err == nil || !strings.Contains(err.Error(), "DirectStream") {
		t.Fatalf("expected DirectStream protocol rejection error for RDP on non-Windows even when viewer exists, got: %v", err)
	}
}
