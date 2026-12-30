//go:build !windows

package main

import "errors"

// VBCableStatus reports local VB-CABLE driver readiness (Windows only).
type VBCableStatus struct {
	Installed        bool   `json:"installed"`
	Active           bool   `json:"active"`
	ActiveChecked    bool   `json:"activeChecked"`
	ArchiveAvailable bool   `json:"archiveAvailable"`
	OfficialURL      string `json:"officialUrl"`
	Detail           string `json:"detail"`
}

// VBCableInstallResult reports the result of installing VB-CABLE (Windows only).
type VBCableInstallResult struct {
	NeedsRestart bool          `json:"needsRestart"`
	Message      string        `json:"message"`
	Status       VBCableStatus `json:"status"`
}

// GetVBCableStatus returns an unavailable status on non-Windows platforms.
func (a *App) GetVBCableStatus() VBCableStatus {
	return VBCableStatus{
		OfficialURL: "https://www.vb-cable.com/",
		Detail:      "仅 Windows 被控端需要 VB-CABLE",
	}
}

// InstallVBCable is only supported on Windows.
func (a *App) InstallVBCable() (VBCableInstallResult, error) {
	return VBCableInstallResult{}, errors.New("仅 Windows 支持安装 VB-CABLE 虚拟麦克风驱动")
}
