//go:build !darwin

package tunnel

import "context"

const (
	DarwinSystemSessionAgentPlistPath = "/Library/LaunchAgents/" + LaunchdSessionAgentLabel + ".plist"
	DarwinLoginWindowAgentPlistPath   = "/Library/LaunchAgents/" + LaunchdLoginWindowAgentLabel + ".plist"
)

// RunDarwinSessionAgent is only supported on macOS.
func RunDarwinSessionAgent(_ context.Context, _ string) error {
	return nil
}

// RunDarwinSessionAgentWithType is only supported on macOS.
func RunDarwinSessionAgentWithType(_ context.Context, _, _ string) error {
	return nil
}

// DarwinUserSessionAgentPlistPath is only used on macOS.
func DarwinUserSessionAgentPlistPath() (string, error) {
	return "", nil
}

// RenderDarwinAquaSessionAgentPlist is only used on macOS.
func RenderDarwinAquaSessionAgentPlist(exePath string) ([]byte, error) {
	return RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                  LaunchdSessionAgentLabel,
		ExePath:                exePath,
		Args:                   []string{"session-agent", "-session-type=Aqua", "-state-dir=" + DarwinSystemStateDir},
		RunAtLoad:              true,
		KeepAlive:              true,
		LimitLoadToSessionType: "Aqua",
	})
}

// QueryDarwinFileVaultActive always returns false outside macOS.
func QueryDarwinFileVaultActive() bool {
	return false
}
