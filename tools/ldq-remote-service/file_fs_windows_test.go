//go:build windows

package tunnel

import "testing"

func TestExpandAndSelectKnownFolderCandidate(t *testing.T) {
	envVars := map[string]string{
		"USERPROFILE": `C:\Users\47848`,
	}
	existing := map[string]bool{
		`E:\Desktop`:       true,
		`D:\Downloads`:     true,
		`C:\Users\47848`:   true,
		`C:\Users\47848\x`: false,
	}
	isDir := func(p string) bool {
		return existing[p]
	}

	// Custom redirected folder takes precedence over default %USERPROFILE% path when both or first exists
	got := expandAndSelectKnownFolderCandidate(
		[]string{`E:\Desktop`, `%USERPROFILE%\Desktop`},
		envVars,
		isDir,
	)
	if got != `E:\Desktop` {
		t.Fatalf("expected E:\\Desktop, got %q", got)
	}

	// Missing custom path falls back to next valid expanded %USERPROFILE% path
	existing[`C:\Users\47848\Desktop`] = true
	got = expandAndSelectKnownFolderCandidate(
		[]string{`Z:\Missing\Desktop`, `%USERPROFILE%\Desktop`},
		envVars,
		isDir,
	)
	if got != `C:\Users\47848\Desktop` {
		t.Fatalf("expected C:\\Users\\47848\\Desktop, got %q", got)
	}

	// Returns empty string when no candidate directory exists
	got = expandAndSelectKnownFolderCandidate(
		[]string{"", `Z:\Missing\Only`, `%USERPROFILE%\x`},
		envVars,
		isDir,
	)
	if got != "" {
		t.Fatalf("expected empty fallback, got %q", got)
	}
}
