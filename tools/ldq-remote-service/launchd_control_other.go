//go:build !darwin

package tunnel

// IsLaunchdJobDisabledInDomain is a no-op outside macOS.
func IsLaunchdJobDisabledInDomain(_, _ string) bool {
	return false
}

// IsLaunchdJobDisabled is a no-op outside macOS.
func IsLaunchdJobDisabled(_ string) bool {
	return false
}

// EnableLaunchdJob is a no-op outside macOS.
func EnableLaunchdJob(_, _ string) error {
	return nil
}

// EnableLaunchdAgent is a no-op outside macOS.
func EnableLaunchdAgent(_ string) error {
	return nil
}

// DisableLaunchdJob is a no-op outside macOS.
func DisableLaunchdJob(_, _ string) error {
	return nil
}

// DisableLaunchdAgent is a no-op outside macOS.
func DisableLaunchdAgent(_ string) error {
	return nil
}

// LaunchdJobInfoInDomain is a no-op outside macOS.
func LaunchdJobInfoInDomain(_, _ string) (bool, bool, int) {
	return false, false, 0
}

// LaunchdJobInfo is a no-op outside macOS.
func LaunchdJobInfo(_ string) (bool, bool, int) {
	return false, false, 0
}

// BootoutLaunchdAgentIfNotSelf is a no-op outside macOS.
func BootoutLaunchdAgentIfNotSelf(_ string, _ int) error {
	return nil
}

// RebootstrapLaunchdJob is a no-op outside macOS.
func RebootstrapLaunchdJob(_, _, _ string) (string, error) {
	return "", nil
}
