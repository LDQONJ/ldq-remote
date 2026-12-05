//go:build !darwin || !cgo

package main

// MacPermissionsStatus describes macOS TCC grants and system daemon capabilities.
type MacPermissionsStatus struct {
	ScreenRecordingGranted  bool `json:"screenRecordingGranted"`
	AccessibilityGranted    bool `json:"accessibilityGranted"`
	SystemDaemonInstalled   bool `json:"systemDaemonInstalled"`
	SystemDaemonNeedsRepair bool `json:"systemDaemonNeedsRepair"`
	FileVaultEnabled        bool `json:"fileVaultEnabled"`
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
