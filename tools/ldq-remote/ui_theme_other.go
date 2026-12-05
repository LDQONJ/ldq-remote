//go:build !windows

package main

func detectSystemAppsUseLightTheme() bool {
	return false
}

func applyOwnMainWindowDWMTheme(_ bool) {
}
