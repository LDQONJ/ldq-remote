//go:build !darwin

package tunnel

import "github.com/quic-go/quic-go"

// SetDarwinFilePermissionPromptHandler is a no-op outside macOS.
func SetDarwinFilePermissionPromptHandler(_ func(peerName, targetPath string)) {}

// ProbeDarwinFullDiskAccessNonPrompting returns true on platforms without macOS Full Disk Access TCC.
func ProbeDarwinFullDiskAccessNonPrompting() bool {
	return true
}

func darwinFilePermissionHint(_ string) string {
	return ""
}

func resolveDarwinFallbackUserHomeDir() string {
	return ""
}

func notifyDarwinFilePermissionDenied(_, _ string) {}

func tryHandleDarwinDelegatedFileControlStream(_ *quic.Stream, _ string) bool {
	return false
}

func tryHandleDarwinDelegatedFileDataStream(_ *quic.Stream, _ string) bool {
	return false
}
