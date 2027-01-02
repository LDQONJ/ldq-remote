package tunnel

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"testing"

	"com.ldq/ldq-tunnel/termhostproto"
)

func TestTerminalHubStagePasteUploadAndDedup(t *testing.T) {
	hub := NewTerminalHub()
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "shot.png")
	payload := bytes.Repeat([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, 1024)
	if err := os.WriteFile(srcFile, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	size, shaHex, err := termhostproto.ComputeFileSHA256AndSize(srcFile)
	if err != nil {
		t.Fatal(err)
	}

	runOnce := func() TerminalOpenResponse {
		c, s := net.Pipe()
		defer c.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer s.Close()
			hub.HandleStream(s, "fp-test", "tester")
		}()
		resp, err := stagePasteOverReadWriter(c, "", srcFile, ".png", "image", shaHex, size)
		if err != nil {
			t.Fatalf("stagePasteOverReadWriter failed: %v", err)
		}
		_ = c.Close()
		<-done
		return resp
	}

	first := runOnce()
	if !first.OK || first.StagedPath == "" {
		t.Fatalf("unexpected first stage response: %+v", first)
	}
	defer os.Remove(first.StagedPath)
	gotBytes, err := os.ReadFile(first.StagedPath)
	if err != nil {
		t.Fatalf("read staged file: %v", err)
	}
	if !bytes.Equal(gotBytes, payload) {
		t.Fatalf("staged file content mismatch")
	}

	// Second upload of identical file must deduplicate without re-uploading bytes.
	second := runOnce()
	if !second.OK || !second.AlreadyExists || second.StagedPath != first.StagedPath {
		t.Fatalf("expected dedup hit on second upload, got %+v (first=%+v)", second, first)
	}
}
