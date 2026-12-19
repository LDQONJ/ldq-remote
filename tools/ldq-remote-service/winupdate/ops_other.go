//go:build !windows

package winupdate

import (
	"errors"
	"os"
	"time"
)

func clearReadOnlyBestEffort(_ string) {}

func CleanupStalePortableTempDirs(_ time.Duration) {}

func ApplyPortableUpdate(_ PortableUpdateConfig) error {
	return errors.New("apply-portable-update 仅支持 Windows")
}

func AtomicMoveFile(src, dst string) error {
	return os.Rename(src, dst)
}
