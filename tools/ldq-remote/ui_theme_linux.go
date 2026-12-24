//go:build linux

package main

import (
	"os/exec"
	"strings"
)

func detectSystemAppsUseLightTheme() bool {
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

func applyOwnMainWindowDWMTheme(_ bool) {}
