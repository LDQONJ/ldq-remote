//go:build !darwin || !cgo

package main

// MacPermissionsStatus describes macOS TCC grants needed by LDQRemote host streaming and input injection.
type MacPermissionsStatus struct {
	ScreenRecordingGranted bool `json:"screenRecordingGranted"`
	AccessibilityGranted   bool `json:"accessibilityGranted"`
}

// QueryMacPermissions returns granted=true on platforms without macOS TCC gates.
func QueryMacPermissions() MacPermissionsStatus {
	return MacPermissionsStatus{
		ScreenRecordingGranted: true,
		AccessibilityGranted:   true,
	}
}

// OpenMacPrivacySettingsPane is a no-op outside macOS GUI builds.
func OpenMacPrivacySettingsPane(_ string) error {
	return nil
}
