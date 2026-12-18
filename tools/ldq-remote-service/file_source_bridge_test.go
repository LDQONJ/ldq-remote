package tunnel

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalFileSourceBridgeAuthAndPathGuard(t *testing.T) {
	bridge, err := StartLocalFileSourceBridge()
	if err != nil {
		t.Fatalf("StartLocalFileSourceBridge: %v", err)
	}
	defer bridge.Close()

	allowedDir := t.TempDir()
	allowedFile := filepath.Join(allowedDir, "sub", "hello.txt")
	if err := os.MkdirAll(filepath.Dir(allowedFile), 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	wantBytes := []byte("hello-tcc-bridge")
	if err := os.WriteFile(allowedFile, wantBytes, 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	secretFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0600); err != nil {
		t.Fatalf("WriteFile secret: %v", err)
	}

	bridge.AllowPaths([]string{allowedDir})

	badClient := newLocalFileSourceBridgeClient(bridge.Addr(), "wrong-token")
	if _, err := badClient.Walk(context.Background(), []string{allowedDir}); err == nil {
		t.Fatalf("expected Walk with wrong token to fail")
	}
	if _, err := badClient.Open(context.Background(), allowedFile); err == nil {
		t.Fatalf("expected Open with wrong token to fail")
	}

	goodClient := newLocalFileSourceBridgeClient(bridge.Addr(), bridge.Token())
	if _, err := goodClient.Walk(context.Background(), []string{secretFile}); err == nil {
		t.Fatalf("expected Walk on unapproved path to fail")
	}
	if _, err := goodClient.Open(context.Background(), secretFile); err == nil {
		t.Fatalf("expected Open on unapproved path to fail")
	}

	walkRes, err := goodClient.Walk(context.Background(), []string{allowedDir})
	if err != nil {
		t.Fatalf("goodClient.Walk failed: %v", err)
	}
	if walkRes.TotalFiles != 1 || walkRes.TotalBytes != int64(len(wantBytes)) {
		t.Fatalf("unexpected walkRes: %+v", walkRes)
	}

	rc, err := goodClient.Open(context.Background(), allowedFile)
	if err != nil {
		t.Fatalf("goodClient.Open failed: %v", err)
	}
	gotBytes, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(gotBytes) != string(wantBytes) {
		t.Fatalf("expected %q, got %q", wantBytes, gotBytes)
	}

	// Verify direct HTTP request without token gets 403.
	resp, err := (&http.Client{}).Get("http://" + bridge.Addr() + "/open?path=" + allowedFile)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 without token, got %d", resp.StatusCode)
		}
	}
}
