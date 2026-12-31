//go:build !windows && !linux && !(darwin && cgo)

package main

func applyOwnMainWindowGeometry(_ string, _ windowGeometry, _ bool, _ bool) bool {
	return false
}

func captureOwnMainWindowGeometry(_ string) (windowGeometry, bool) {
	return windowGeometry{}, false
}
