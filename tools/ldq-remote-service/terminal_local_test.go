package tunnel

import "testing"

func TestDetectCurrentLocalTerminalSessionIDFromEnv(t *testing.T) {
	t.Setenv("LDQ_TERM_SESSION", "term-1234567890abcdef")
	if got := DetectCurrentLocalTerminalSessionID(nil); got != "term-1234567890abcdef" {
		t.Fatalf("expected env session id, got %q", got)
	}
}
