//go:build !windows && !(darwin && cgo)

package main

// detectSystemMeteredNetwork returns false on platforms without a metered-network API;
// users can still toggle the manual "meteredMode" preference ("auto" | "on" | "off").
func detectSystemMeteredNetwork() bool {
	return false
}
