//go:build windows

package termhostproto

import "strings"

const PipeRoot = `\\.\pipe\`

func PipePathForSession(sessionID string) string {
	return PipeRoot + PipePrefix + strings.TrimSpace(sessionID)
}

func SessionIDFromPipeName(name string) (string, bool) {
	trimmed := strings.TrimSpace(name)
	if !strings.HasPrefix(trimmed, PipePrefix) {
		return "", false
	}
	id := strings.TrimPrefix(trimmed, PipePrefix)
	if id == "" || strings.ContainsAny(id, `\/`) {
		return "", false
	}
	return id, true
}
