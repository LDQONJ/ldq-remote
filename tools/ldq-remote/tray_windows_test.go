//go:build windows

package main

import (
	"testing"
	"time"
	"unsafe"
)

func TestTrayNotifyIconIdentifierABISize(t *testing.T) {
	want := uintptr(40)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 28
	}
	if got := unsafe.Sizeof(notifyIconIdentifierW{}); got != want {
		t.Fatalf("unexpected notifyIconIdentifierW size: got %d, want %d", got, want)
	}
}

func TestTrayDragHoverTrackerStateMachine(t *testing.T) {
	rc := rectW{left: 1600, top: 1040, right: 1624, bottom: 1064}
	base := time.Unix(1700000000, 0)

	// 1. Clicking inside the tray icon (never observed outside with button down) must NOT trigger drag-open.
	var tr trayDragHoverTracker
	if tr.Step(base, true, true, 1610, 1050, rc) {
		t.Fatalf("click inside icon must not trigger initially")
	}
	if tr.Step(base.Add(300*time.Millisecond), true, true, 1610, 1050, rc) {
		t.Fatalf("holding button pressed inside icon without entering from outside must not trigger")
	}

	// 2. Dragging in from outside -> dwell >= trayDragOpenDwell triggers once per drag.
	if tr.Step(base.Add(350*time.Millisecond), false, true, 1610, 1050, rc) {
		t.Fatalf("releasing mouse button must not trigger")
	}
	if tr.Step(base.Add(400*time.Millisecond), true, true, 1400, 800, rc) {
		t.Fatalf("button down outside tray icon must not trigger")
	}
	if tr.Step(base.Add(450*time.Millisecond), true, true, 1610, 1050, rc) {
		t.Fatalf("first entry into tray icon must start dwell timer without immediate trigger")
	}
	if tr.Step(base.Add(550*time.Millisecond), true, true, 1612, 1052, rc) {
		t.Fatalf("hover shorter than dwell must not trigger yet")
	}
	if !tr.Step(base.Add(700*time.Millisecond), true, true, 1612, 1052, rc) {
		t.Fatalf("hover >= trayDragOpenDwell after entering from outside must trigger")
	}
	// Stays suppressed for remainder of the same drag until button is released.
	if tr.Step(base.Add(1100*time.Millisecond), true, true, 1612, 1052, rc) {
		t.Fatalf("must not re-trigger repeatedly during the same drag")
	}

	// 3. Moving back out before dwell completes resets dwell cleanly.
	_ = tr.Step(base.Add(1200*time.Millisecond), false, true, 1612, 1052, rc)
	_ = tr.Step(base.Add(1250*time.Millisecond), true, true, 1500, 900, rc)
	_ = tr.Step(base.Add(1300*time.Millisecond), true, true, 1610, 1050, rc)
	_ = tr.Step(base.Add(1380*time.Millisecond), true, true, 1590, 1050, rc) // left rect
	if tr.Step(base.Add(1450*time.Millisecond), true, true, 1610, 1050, rc) {
		t.Fatalf("re-entering must restart dwell instead of keeping stale start time")
	}
	if !tr.Step(base.Add(1700*time.Millisecond), true, true, 1610, 1050, rc) {
		t.Fatalf("full dwell after re-entry must trigger")
	}

	// 4. Missing/invalid tray rect never triggers.
	_ = tr.Step(base.Add(1800*time.Millisecond), false, true, 1610, 1050, rc)
	_ = tr.Step(base.Add(1850*time.Millisecond), true, true, 1400, 800, rc)
	if tr.Step(base.Add(2500*time.Millisecond), true, false, 1610, 1050, rc) {
		t.Fatalf("missing tray rect must not trigger")
	}
}

func TestQueryTaskbarButtonRectSafeGuards(t *testing.T) {
	if rc, ok := queryTaskbarButtonRect(0, `C:\nonexistent\ldq-remote.exe`); ok || rc != (rectW{}) {
		t.Fatalf("expected zero hwnd to return false, got rc=%+v ok=%v", rc, ok)
	}
}
