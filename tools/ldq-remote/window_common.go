package main

import "strings"

const (
	mainWindowTitle        = "LDQ远程控制台"
	singleInstanceUniqueID = "com.ldq.rdp.desktop.control"
)

func hasMinimizedArg(args []string) bool {
	for _, a := range args {
		trimmed := strings.TrimSpace(a)
		if strings.EqualFold(trimmed, "-minimized") || strings.EqualFold(trimmed, "--minimized") {
			return true
		}
	}
	return false
}
