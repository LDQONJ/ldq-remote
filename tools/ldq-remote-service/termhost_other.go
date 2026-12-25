//go:build !windows && !darwin && !linux

package tunnel

import "com.ldq/ldq-tunnel/termhostproto"

func trySpawnTermHostBackend(spec terminalSpawnSpec, clientFP, clientName string) (terminalProcessBackend, termhostproto.SessionMeta, bool, error) {
	return nil, termhostproto.SessionMeta{}, false, nil
}

func discoverExternalTermHostIDs() []string {
	return nil
}

func attachExternalTermHost(sessionID string) (terminalProcessBackend, termhostproto.SessionMeta, error) {
	return nil, termhostproto.SessionMeta{}, errTermHostUnavailable
}

func locateTermHostExecutable() string {
	return ""
}
