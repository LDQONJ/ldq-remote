//go:build !windows && (!darwin || !cgo)

package main

func listInstalledSystemFonts() []SystemFontOption {
	return nil
}
