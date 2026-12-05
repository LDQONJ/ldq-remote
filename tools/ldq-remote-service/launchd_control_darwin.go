//go:build darwin

package tunnel

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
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

type launchdOps struct {
	run     func(args ...string) (string, error)
	jobInfo func(domain, label string) (loaded bool, running bool, pid int)
	enable  func(domain, label string) error
	sleep   func(time.Duration)
}

func defaultLaunchdOps() launchdOps {
	return launchdOps{
		run:     runLaunchctl,
		jobInfo: LaunchdJobInfoInDomain,
		enable:  EnableLaunchdJob,
		sleep:   time.Sleep,
	}
}

// BootoutAndWaitLaunchdJob sends launchctl bootout for domain/label and waits up to
// timeout for launchd to finish asynchronous service teardown so a subsequent bootstrap does not hit EIO (5).
func BootoutAndWaitLaunchdJob(domain, label string, timeout time.Duration) {
	bootoutAndWaitLaunchdJobWith(defaultLaunchdOps(), domain, label, timeout)
}

func bootoutAndWaitLaunchdJobWith(ops launchdOps, domain, label string, timeout time.Duration) {
	wasLoaded, _, _ := ops.jobInfo(domain, label)
	_, _ = ops.run("bootout", launchdDomainTarget(domain, label))
	waitLaunchdJobUnloadedWith(ops, domain, label, wasLoaded, timeout)
}

func waitLaunchdJobUnloaded(domain, label string, wasLoaded bool, timeout time.Duration) {
	waitLaunchdJobUnloadedWith(defaultLaunchdOps(), domain, label, wasLoaded, timeout)
}

func waitLaunchdJobUnloadedWith(ops launchdOps, domain, label string, wasLoaded bool, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		loaded, _, pid := ops.jobInfo(domain, label)
		if !loaded && pid == 0 {
			if wasLoaded {
				ops.sleep(150 * time.Millisecond)
			}
			return
		}
		ops.sleep(100 * time.Millisecond)
	}
}

// BootstrapLaunchdJobWithRetry enables domain/label and retries launchctl bootstrap briefly
// to ride out transient launchd EIO (exit status 5) races immediately after bootout.
func BootstrapLaunchdJobWithRetry(domain, label, plistPath string) (string, error) {
	return bootstrapLaunchdJobWithRetryUsing(defaultLaunchdOps(), domain, label, plistPath)
}

func bootstrapLaunchdJobWithRetryUsing(ops launchdOps, domain, label, plistPath string) (string, error) {
	_ = ops.enable(domain, label)
	var lastOut string
	var lastErr error
	const maxAttempts = 16
	for attempt := 0; attempt < maxAttempts; attempt++ {
		out, err := ops.run("bootstrap", domain, plistPath)
		if err == nil {
			return out, nil
		}
		lastOut = out
		lastErr = err
		if loaded, _, _ := ops.jobInfo(domain, label); loaded {
			return out, nil
		}
		if attempt+1 < maxAttempts {
			delay := 150 * time.Millisecond
			if attempt >= 8 {
				delay = 250 * time.Millisecond
			}
			ops.sleep(delay)
		}
	}
	return lastOut, lastErr
}

// RebootstrapLaunchdJob unloads any active instance of domain/label, waits for teardown completion,
// enables the job, and bootstraps plistPath cleanly.
func RebootstrapLaunchdJob(domain, label, plistPath string) (string, error) {
	return rebootstrapLaunchdJobWith(defaultLaunchdOps(), domain, label, plistPath, 5*time.Second)
}

func rebootstrapLaunchdJobWith(ops launchdOps, domain, label, plistPath string, timeout time.Duration) (string, error) {
	bootoutAndWaitLaunchdJobWith(ops, domain, label, timeout)
	return bootstrapLaunchdJobWithRetryUsing(ops, domain, label, plistPath)
}
