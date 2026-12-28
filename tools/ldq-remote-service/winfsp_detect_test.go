//go:build windows

package tunnel

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindWinFspDLLAndLiveDetect(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if got := findWinFspDLL(dir, "amd64"); got != "" {
		t.Fatalf("expected empty dll path on empty dir, got %q", got)
	}
	dllPath := filepath.Join(binDir, "winfsp-x64.dll")
	if err := os.WriteFile(dllPath, []byte("stub"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := findWinFspDLL(dir, "amd64"); got != dllPath {
		t.Fatalf("expected %q, got %q", dllPath, got)
	}
	st := DetectWinFsp()
	if !st.Supported {
		t.Fatalf("expected Supported=true on windows")
	}
	if st.Installed && st.DLLPath == "" {
		t.Fatalf("expected non-empty DLLPath when Installed=true: %+v", st)
	}
}
