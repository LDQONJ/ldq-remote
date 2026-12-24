//go:build !windows && !darwin && !linux

package tunnel

import "errors"

func discoverPlatformShells() []TerminalShellOption {
	return nil
}

func spawnPlatformTerminalBackend(spec terminalSpawnSpec) (terminalProcessBackend, error) {
	return nil, &terminalSpawnError{
		Code:    TerminalErrCodeUnsupportedOS,
		Message: terminalUnsupportedOSMsg,
	}
}

func RunTerminalHelper(args []string) error {
	return errors.New("terminal-helper is only supported on Windows")
}
