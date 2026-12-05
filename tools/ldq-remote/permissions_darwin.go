//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework ApplicationServices -framework CoreGraphics
#include <stdbool.h>
#include <ApplicationServices/ApplicationServices.h>
#include <CoreGraphics/CoreGraphics.h>

static bool ldqHasMacAccessibility(void) {
	return AXIsProcessTrusted();
}

static bool ldqHasMacScreenRecording(void) {
	return CGPreflightScreenCaptureAccess();
}
*/
import "C"

import (
	"os/exec"
	"strings"
)

// MacPermissionsStatus describes macOS TCC grants needed by LDQRemote host streaming and input injection.
type MacPermissionsStatus struct {
	ScreenRecordingGranted bool `json:"screenRecordingGranted"`
	AccessibilityGranted   bool `json:"accessibilityGranted"`
}

// QueryMacPermissions reads current Screen Recording and Accessibility grants without prompting.
func QueryMacPermissions() MacPermissionsStatus {
	return MacPermissionsStatus{
		ScreenRecordingGranted: bool(C.ldqHasMacScreenRecording()),
		AccessibilityGranted:   bool(C.ldqHasMacAccessibility()),
	}
}

// OpenMacPrivacySettingsPane opens System Settings directly on the requested Privacy & Security pane.
func OpenMacPrivacySettingsPane(kind string) error {
	target := "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "screen", "screen_recording", "screenrecording":
		target = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	}
	return exec.Command("open", target).Start()
}
