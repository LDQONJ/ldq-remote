package termhostproto

import "testing"

func TestVTModeTrackerMouseAltScreenAndCursor(t *testing.T) {
	var tr VTModeTracker
	if tr.MouseTrackingActive() || tr.AltScreenActive() || tr.CursorHidden() {
		t.Fatalf("expected clean initial state")
	}

	// Combined DECSET split across chunks.
	tr.Feed([]byte("hello \x1b[?1049"))
	tr.Feed([]byte(";1002;1006h\x1b[?25l"))
	if !tr.AltScreenActive() || !tr.MouseTrackingActive() || !tr.SGRMouseActive() || !tr.CursorHidden() {
		t.Fatalf("unexpected state after enable: alt=%v mouse=%v sgr=%v hidden=%v",
			tr.AltScreenActive(), tr.MouseTrackingActive(), tr.SGRMouseActive(), tr.CursorHidden())
	}

	// Disabling only 1002 leaves SGR flag until 1006l, disables MouseTrackingActive.
	tr.Feed([]byte("\x1b[?1002l"))
	if tr.MouseTrackingActive() {
		t.Fatalf("expected mouse tracking disabled")
	}
	if !tr.SGRMouseActive() {
		t.Fatalf("expected sgr flag still tracked")
	}

	// Full disable.
	tr.Feed([]byte("\x1b[?1006;1049l\x1b[?25h"))
	if tr.AltScreenActive() || tr.SGRMouseActive() || tr.CursorHidden() {
		t.Fatalf("expected all modes cleared after disable")
	}
}

func TestVTModeTrackerRISAndNoise(t *testing.T) {
	var tr VTModeTracker
	tr.Feed([]byte("\x1b[?1000h\x1b[?1003h\x1b[?25l\x1b[?1047h"))
	// Unrelated CSI sequence must not alter tracked modes.
	tr.Feed([]byte("\x1b[38;2;255;0;0mcolor\x1b[0m\x1b[12;4H"))
	if !tr.MouseTrackingActive() || !tr.AltScreenActive() || !tr.CursorHidden() {
		t.Fatalf("unrelated CSI altered modes")
	}
	// ESC c resets everything.
	tr.Feed([]byte("\x1bc"))
	if tr.MouseTrackingActive() || tr.AltScreenActive() || tr.CursorHidden() || tr.SGRMouseActive() {
		t.Fatalf("RIS did not reset tracked modes")
	}
}

func TestVTModeTrackerRestorePrefix(t *testing.T) {
	var tr VTModeTracker
	if got := tr.RestorePrefix(); len(got) != 0 {
		t.Fatalf("expected empty prefix on default state, got %q", string(got))
	}
	tr.Feed([]byte("\x1b[?1049h\x1b[?1h\x1b[?1004h\x1b[?2004h\x1b[?9001h\x1b[?1002h\x1b[?1006h\x1b[?25l"))
	if !tr.Win32InputActive() || !tr.FocusReportActive() {
		t.Fatalf("expected Win32InputActive and FocusReportActive after ?9001h/?1004h")
	}
	got := string(tr.RestorePrefix())
	for _, want := range []string{"\x1b[?1049h\x1b[2J\x1b[H", "\x1b[?1h", "\x1b[?1004h", "\x1b[?2004h", "\x1b[?9001h", "\x1b[?1002h", "\x1b[?1006h", "\x1b[?25l"} {
		if !containsSubstr(got, want) {
			t.Fatalf("RestorePrefix missing %q: %q", want, got)
		}
	}
	tr.Feed([]byte("\x1b[?9001l\x1b[?1004l"))
	if tr.Win32InputActive() || tr.FocusReportActive() {
		t.Fatalf("expected Win32InputActive and FocusReportActive cleared after ?9001l/?1004l")
	}
}

func containsSubstr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && func() bool {
		for i := 0; i <= len(s)-len(sub); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	}())
}
