//go:build !windows

package main

func allowExistingInstanceForeground(_ string) bool {
	return false
}

func bringOwnMainWindowToForegroundIfVisible(_ string, _ bool) bool {
	return true
}

func allowProcessForeground(_ int) {}
