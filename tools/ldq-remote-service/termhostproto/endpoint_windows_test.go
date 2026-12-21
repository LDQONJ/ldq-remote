//go:build windows

package termhostproto

import "testing"

func TestPipeNameRoundTrip(t *testing.T) {
	id := "term-0123456789abcdef"
	p := PipePathForSession(id)
	if p != `\\.\pipe\ldq-term-v1-term-0123456789abcdef` {
		t.Fatalf("unexpected pipe path: %q", p)
	}
	got, ok := SessionIDFromPipeName("ldq-term-v1-" + id)
	if !ok || got != id {
		t.Fatalf("unexpected parsed id: %q %v", got, ok)
	}
	if _, ok := SessionIDFromPipeName("other-pipe"); ok {
		t.Fatalf("should reject unrelated pipe")
	}
}
