//go:build !windows

package main

func detectSystemAppsUseLightTheme() bool {
	return false
}

func applyOwnMainWindowDWMTheme(_ bool) {
}

func (a *App) syncActiveViewerTheme(_ string, _ bool) {
}
