//go:build !darwin

package main

import "errors"

// GetMacAudioDriverStatus returns a stub status on non-macOS platforms.
func (a *App) GetMacAudioDriverStatus() MacAudioDriverStatus {
	return MacAudioDriverStatus{
		State:  "not_installed",
		Detail: "仅 macOS 被控端需要 LDQ Remote Audio 虚拟麦克风驱动",
	}
}

// InstallMacAudioDriver is only supported on macOS.
func (a *App) InstallMacAudioDriver() (MacAudioDriverActionResult, error) {
	return MacAudioDriverActionResult{}, errors.New("仅 macOS 支持安装 LDQ Remote Audio 虚拟麦克风驱动")
}

// UninstallMacAudioDriver is only supported on macOS.
func (a *App) UninstallMacAudioDriver() (MacAudioDriverActionResult, error) {
	return MacAudioDriverActionResult{}, errors.New("仅 macOS 支持卸载 LDQ Remote Audio 虚拟麦克风驱动")
}
