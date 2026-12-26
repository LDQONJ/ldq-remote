//go:build !linux

package tunnel

func detectAncestorLocalTermSessionID(_ []TerminalSessionInfo) string {
	return ""
}
