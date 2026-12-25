//go:build linux

package main

import (
	"os/exec"
	"strings"
)

func detectSystemAppsUseLightTheme() bool {
	// 1. Standard cross-desktop XDG Desktop Portal Settings (KDE Plasma 6, GNOME, Hyprland, etc.)
	//    color-scheme: 0 = no preference, 1 = prefer dark, 2 = prefer light
	if out, err := exec.Command(
		"gdbus", "call", "--session",
		"--dest", "org.freedesktop.portal.Desktop",
		"--object-path", "/org/freedesktop/portal/desktop",
		"--method", "org.freedesktop.portal.Settings.Read",
		"org.freedesktop.appearance", "color-scheme",
	).Output(); err == nil {
		val := strings.ToLower(strings.TrimSpace(string(out)))
		if strings.Contains(val, "uint32 1") {
			return false
		}
		if strings.Contains(val, "uint32 2") {
			return true
		}
	}
	// 2. Fallback to GNOME gsettings
	if out, err := exec.Command("gsettings", "get", "org.gnome.desktop.interface", "color-scheme").Output(); err == nil {
		val := strings.ToLower(strings.TrimSpace(string(out)))
		if strings.Contains(val, "prefer-dark") {
			return false
		}
		if strings.Contains(val, "prefer-light") {
			return true
		}
	}
	if out, err := exec.Command("gsettings", "get", "org.gnome.desktop.interface", "gtk-theme").Output(); err == nil {
		val := strings.ToLower(strings.TrimSpace(string(out)))
		if strings.Contains(val, "dark") {
			return false
		}
		if val != "" && val != "''" {
			return true
		}
	}
	return false
}

func applyOwnMainWindowDWMTheme(_ bool) {
	syncLinuxWindowRoundedCorners()
}
