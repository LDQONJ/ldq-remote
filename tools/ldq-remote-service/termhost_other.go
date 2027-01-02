//go:build !windows && !darwin && !linux

package tunnel

import (
	"io"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

func trySpawnTermHostBackend(spec terminalSpawnSpec, clientFP, clientName string) (terminalProcessBackend, termhostproto.SessionMeta, bool, error) {
	return nil, termhostproto.SessionMeta{}, false, nil
}

func discoverExternalTermHostIDs() []string {
	return nil
}

func attachExternalTermHost(sessionID string) (terminalProcessBackend, termhostproto.SessionMeta, error) {
	return nil, termhostproto.SessionMeta{}, errTermHostUnavailable
}

func attachExternalTermHostSized(sessionID string, cols, rows uint16) (terminalProcessBackend, termhostproto.SessionMeta, error) {
	return nil, termhostproto.SessionMeta{}, errTermHostUnavailable
}

func dialTermHostConn(sessionID string, timeout time.Duration) (io.ReadWriteCloser, error) {
	return nil, errTermHostUnavailable
}

func callTermHostRPC(sessionID string, req termhostproto.HelloRequest, timeout time.Duration) (termhostproto.HelloResponse, error) {
	return termhostproto.HelloResponse{}, errTermHostUnavailable
}

func locateTermHostExecutable() string {
	return ""
}
