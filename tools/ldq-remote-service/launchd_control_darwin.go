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

func launchdSystemDomain() string {
	return "system"
}

func launchdDomainTarget(domain, label string) string {
	cleanDomain := strings.TrimSpace(domain)
	if cleanDomain == "" {
		cleanDomain = launchdDomain()
	}
	cleanLabel := strings.TrimSpace(label)
	if cleanLabel == "" {
		cleanLabel = LaunchdAgentLabel
	}
	return cleanDomain + "/" + cleanLabel
}

func launchdTargetForLabel(label string) string {
	return launchdDomainTarget(launchdDomain(), label)
}

func runLaunchctl(args ...string) (string, error) {
	cmd := exec.Command("/bin/launchctl", args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// IsLaunchdJobDisabledInDomain checks whether launchd disabled overrides mark label disabled in domain.
func IsLaunchdJobDisabledInDomain(domain, label string) bool {
	if strings.TrimSpace(domain) == "" {
		domain = launchdDomain()
	}
	out, err := runLaunchctl("print-disabled", domain)
	if err != nil && out == "" {
		return false
	}
	found, disabled := ParseLaunchdPrintDisabled(out, label)
	return found && disabled
}

// IsLaunchdJobDisabled checks whether macOS launchd disabled overrides mark label disabled.
func IsLaunchdJobDisabled(label string) bool {
	return IsLaunchdJobDisabledInDomain(launchdDomain(), label)
}

// EnableLaunchdJob clears any disabled override for label in domain.
func EnableLaunchdJob(domain, label string) error {
	_, err := runLaunchctl("enable", launchdDomainTarget(domain, label))
	return err
}

// EnableLaunchdAgent clears any user disabled override for label in launchd.
func EnableLaunchdAgent(label string) error {
	return EnableLaunchdJob(launchdDomain(), label)
}

// DisableLaunchdJob marks label disabled in domain overrides.
func DisableLaunchdJob(domain, label string) error {
	_, err := runLaunchctl("disable", launchdDomainTarget(domain, label))
	return err
}

// DisableLaunchdAgent marks label disabled in launchd overrides.
func DisableLaunchdAgent(label string) error {
	return DisableLaunchdJob(launchdDomain(), label)
}

// LaunchdJobInfoInDomain returns loaded status, running state, and PID for label in domain.
func LaunchdJobInfoInDomain(domain, label string) (loaded bool, running bool, pid int) {
	out, err := runLaunchctl("print", launchdDomainTarget(domain, label))
	if err != nil {
		return false, false, 0
	}
	pid = ParseLaunchdJobPID(out)
	running = strings.Contains(out, "state = running") || pid > 0
	return true, running, pid
}

// LaunchdJobInfo returns loaded status, running state, and PID for label in gui/<uid>.
func LaunchdJobInfo(label string) (loaded bool, running bool, pid int) {
	return LaunchdJobInfoInDomain(launchdDomain(), label)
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
