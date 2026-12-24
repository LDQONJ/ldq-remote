//go:build !windows && (!darwin || !cgo) && !linux

package main

func listInstalledSystemFonts() []SystemFontOption {
	return nil
}
