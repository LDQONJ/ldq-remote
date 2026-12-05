//go:build darwin && cgo

package main

import (
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestMacTrayUpdateStateDeduplicated(t *testing.T) {
	tc := &TrayController{
		online:      false,
		statusLabel: "状态：检测中...",
		tip:         "LDQ远程",
	}
	tc.UpdateStatus(true, "状态：运行中 · m4", "LDQ远程：运行中 (m4)")
	if !tc.online || tc.statusLabel != "状态：运行中 · m4" || tc.tip != "LDQ远程：运行中 (m4)" {
		t.Fatalf("expected UpdateStatus to apply, got online=%v label=%q tip=%q", tc.online, tc.statusLabel, tc.tip)
	}

	st := TrayState{
		Online:           true,
		ServiceInstalled: true,
		ServiceRunning:   true,
		HostRunning:      true,
		ActiveViewer:     true,
		WindowVisible:    false,
		DesktopAutostart: true,
		ServiceAutostart: true,
		StatusLabel:      "状态：运行中 · m4",
		Tooltip:          "LDQ远程：运行中 (m4)",
	}
	tc.UpdateState(st)
	if !tc.hasState || tc.lastState != st {
		t.Fatalf("expected UpdateState to store full TrayState, got %+v", tc.lastState)
	}
	// Identical state update short-circuits cleanly without calling into Cocoa AppKit.
	tc.UpdateState(st)
}

func TestRenderDesktopAutostartPlistKeepAliveFalse(t *testing.T) {
	exe := "/Applications/LDQ远程.app/Contents/MacOS/ldq-remote"
	raw, err := renderDesktopAutostartPlistBytes(exe)
	if err != nil {
		t.Fatalf("renderDesktopAutostartPlistBytes: %v", err)
	}
	meta, err := tunnel.ParseLaunchAgentPlistFull(raw)
	if err != nil {
		t.Fatalf("ParseLaunchAgentPlistFull: %v", err)
	}
	if meta.Label != darwinDesktopAutostartLabel {
		t.Fatalf("label = %q, want %q", meta.Label, darwinDesktopAutostartLabel)
	}
	if !meta.RunAtLoad || meta.KeepAlive || meta.LimitLoadToSessionType != "Aqua" {
		t.Fatalf("unexpected desktop LaunchAgent flags: %+v", meta)
	}
}
