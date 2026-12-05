//go:build !darwin

package tunnel

// IsLaunchdJobDisabled is a no-op outside macOS.
func IsLaunchdJobDisabled(_ string) bool {
	return false
}

// EnableLaunchdAgent is a no-op outside macOS.
func EnableLaunchdAgent(_ string) error {
	return nil
}

// DisableLaunchdAgent is a no-op outside macOS.
func DisableLaunchdAgent(_ string) error {
	return nil
}

// LaunchdJobInfo is a no-op outside macOS.
func LaunchdJobInfo(_ string) (bool, bool, int) {
	return false, false, 0
}

// BootoutLaunchdAgentIfNotSelf is a no-op outside macOS.
func BootoutLaunchdAgentIfNotSelf(_ string, _ int) error {
	return nil
}
