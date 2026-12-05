//go:build darwin

package tunnel

import (
	"errors"
	"testing"
	"time"
)

func TestRebootstrapLaunchdJobWaitsAndRetriesTransientEIO(t *testing.T) {
	infoChecks := 0
	bootstrapCalls := 0
	enableCalled := false
	bootoutCalled := false

	ops := launchdOps{
		run: func(args ...string) (string, error) {
			if len(args) > 0 && args[0] == "bootout" {
				bootoutCalled = true
				return "", nil
			}
			if len(args) > 0 && args[0] == "bootstrap" {
				bootstrapCalls++
				if bootstrapCalls < 3 {
					return "Bootstrap failed: 5: Input/output error", errors.New("exit status 5")
				}
				return "", nil
			}
			return "", nil
		},
		jobInfo: func(domain, label string) (bool, bool, int) {
			infoChecks++
			// Initial pre-check (check 1) + first two post-bootout polls still tearing down.
			if infoChecks <= 3 {
				return true, true, 999
			}
			// Subsequent polls see unloaded cleanly.
			return false, false, 0
		},
		enable: func(domain, label string) error {
			enableCalled = true
			return nil
		},
		sleep: func(time.Duration) {},
	}

	out, err := rebootstrapLaunchdJobWith(ops, "system", LaunchdAgentLabel, "/Library/LaunchDaemons/com.ldq.remote.service.plist", time.Second)
	if err != nil {
		t.Fatalf("expected rebootstrap to succeed after retries, got err=%v out=%q", err, out)
	}
	if !bootoutCalled || !enableCalled {
		t.Fatalf("expected bootout=%v and enable=%v to be called", bootoutCalled, enableCalled)
	}
	if bootstrapCalls != 3 {
		t.Fatalf("expected 3 bootstrap attempts (2 EIO retries + 1 success), got %d", bootstrapCalls)
	}
}
