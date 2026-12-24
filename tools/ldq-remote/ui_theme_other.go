//go:build !windows && !linux

package main

func detectSystemAppsUseLightTheme() bool {
	return false
}

func applyOwnMainWindowDWMTheme(_ bool) {
}
