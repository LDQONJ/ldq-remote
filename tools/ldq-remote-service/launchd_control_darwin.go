//go:build darwin

package tunnel

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func launchdDomain() string {
	return "gui/" + strconv.Itoa(os.Getuid())
}

func launchdTargetForLabel(label string) string {
	clean := strings.TrimSpace(label)
	if clean == "" {
		clean = LaunchdAgentLabel
	}
	return launchdDomain() + "/" + clean
}

func runLaunchctl(args ...string) (string, error) {
	cmd := exec.Command("/bin/launchctl", args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// IsLaunchdJobDisabled checks whether macOS launchd disabled overrides mark label disabled.
func IsLaunchdJobDisabled(label string) bool {
	out, err := runLaunchctl("print-disabled", launchdDomain())
	if err != nil && out == "" {
		return false
	}
	found, disabled := ParseLaunchdPrintDisabled(out, label)
	return found && disabled
}

// EnableLaunchdAgent clears any user disabled override for label in launchd.
func EnableLaunchdAgent(label string) error {
	_, err := runLaunchctl("enable", launchdTargetForLabel(label))
	return err
}

// DisableLaunchdAgent marks label disabled in launchd overrides.
func DisableLaunchdAgent(label string) error {
	_, err := runLaunchctl("disable", launchdTargetForLabel(label))
	return err
}

// LaunchdJobInfo returns loaded status, running state, and PID for label in gui/<uid>.
func LaunchdJobInfo(label string) (loaded bool, running bool, pid int) {
	out, err := runLaunchctl("print", launchdTargetForLabel(label))
	if err != nil {
		return false, false, 0
	}
	pid = ParseLaunchdJobPID(out)
	running = strings.Contains(out, "state = running") || pid > 0
	return true, running, pid
}

// BootoutLaunchdAgentIfNotSelf unloads label from launchd unless its running PID is the current process.
func BootoutLaunchdAgentIfNotSelf(label string, selfPID int) error {
	loaded, _, pid := LaunchdJobInfo(label)
	if !loaded {
		return nil
	}
	if selfPID > 0 && pid == selfPID {
		return nil
	}
	_, err := runLaunchctl("bootout", launchdTargetForLabel(label))
	if err != nil {
		if stillLoaded, _, _ := LaunchdJobInfo(label); !stillLoaded {
			return nil
		}
		return err
	}
	return nil
}
