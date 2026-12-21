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
