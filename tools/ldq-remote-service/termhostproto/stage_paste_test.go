package termhostproto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSanitizePasteExt(t *testing.T) {
	cases := []struct {
		raw, kind, want string
	}{
		{".PNG", "image", ".png"},
		{"jpg", "image", ".jpg"},
		{"foo/bar/pic.WebP", "image", ".webp"},
		{"../../etc/passwd", "image", ".png"},
		{"../../etc/passwd", "file", ".bin"},
		{".png;rm -rf /", "image", ".png"},
		{"", "image", ".png"},
		{"", "file", ".bin"},
		{".tar.gz", "file", ".gz"},
	}
	for _, tc := range cases {
		if got := SanitizePasteExt(tc.raw, tc.kind); got != tc.want {
			t.Fatalf("SanitizePasteExt(%q, %q) = %q, want %q", tc.raw, tc.kind, got, tc.want)
		}
	}
}

func TestStagePasteDedupAndCleanup(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("fake-png-bytes-1234567890")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	p1, h1, err := StagePasteFromReader(dir, ".png", "image", hexSum, int64(len(payload)), -1, -1, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("StagePasteFromReader: %v", err)
	}
	if h1 != hexSum {
		t.Fatalf("hash mismatch: got %s want %s", h1, hexSum)
	}
	if !strings.HasSuffix(p1, "-"+hexSum[:12]+".png") {
		t.Fatalf("unexpected staged filename: %s", p1)
	}

	// Dedup lookup hits the exact same file.
	if found := FindExistingStagedPaste(dir, ".png", hexSum, int64(len(payload))); found != p1 {
		t.Fatalf("FindExistingStagedPaste = %q, want %q", found, p1)
	}

	// Create an expired file and two extra files to test TTL + maxFiles cleanup.
	oldFile := filepath.Join(dir, "img-old-000000000001.png")
	if err := os.WriteFile(oldFile, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(oldFile, oldTime, oldTime)

	midFile := filepath.Join(dir, "img-mid-000000000002.png")
	if err := os.WriteFile(midFile, []byte("mid-payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	midTime := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(midFile, midTime, midTime)

	newFile := filepath.Join(dir, "img-new-000000000003.png")
	if err := os.WriteFile(newFile, []byte("new-payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	newTime := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(newFile, newTime, newTime)

	// Cap at 2 files (keepPath p1 + newest 1 file) and 24h TTL.
	CleanupPasteDir(dir, 24*time.Hour, StagePasteMaxDirBytes, 2, p1)
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expected expired file to be removed")
	}
	if _, err := os.Stat(midFile); !os.IsNotExist(err) {
		t.Fatalf("expected oldest excess file to be evicted")
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("expected newest file to survive: %v", err)
	}
	if _, err := os.Stat(p1); err != nil {
		t.Fatalf("expected keepPath to survive: %v", err)
	}
}

func TestFormatStagedPathsForShell(t *testing.T) {
	if got := FormatStagedPathsForShell([]string{"/tmp/ldq-paste-1000/img-20270101-120000-abcdef123456.png"}, "linux"); got != "/tmp/ldq-paste-1000/img-20270101-120000-abcdef123456.png" {
		t.Fatalf("linux bare path: got %q", got)
	}
	if got := FormatStagedPathsForShell([]string{`C:\Users\ldq\AppData\Local\Temp\ldq-paste\img-1.png`}, "windows"); got != `C:\Users\ldq\AppData\Local\Temp\ldq-paste\img-1.png` {
		t.Fatalf("windows bare path: got %q", got)
	}
	if got := FormatStagedPathsForShell([]string{`C:\Users\John Doe\Temp\a.png`, `C:\a.png`}, "windows"); got != `"C:\Users\John Doe\Temp\a.png" C:\a.png` {
		t.Fatalf("windows spaced path: got %q", got)
	}
	if got := FormatStagedPathsForShell([]string{"/tmp/my pic's.png"}, "darwin"); got != `'/tmp/my pic'\''s.png'` {
		t.Fatalf("unix quoted path: got %q", got)
	}
}

func TestDataFrameReaderRoundTrip(t *testing.T) {
	var wire bytes.Buffer
	_ = WriteFrame(&wire, MsgData, []byte("hello "))
	_ = WriteFrame(&wire, MsgData, []byte("world!"))
	r := NewDataFrameReader(&wire, MsgData, 12)
	var out bytes.Buffer
	if _, err := out.ReadFrom(r); err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if out.String() != "hello world!" {
		t.Fatalf("got %q want %q", out.String(), "hello world!")
	}
}
