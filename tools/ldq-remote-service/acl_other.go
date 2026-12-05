//go:build !windows

package tunnel

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const macAdminGroupID = 80

func IsCurrentProcessElevatedOrSystem() bool {
	return os.Geteuid() == 0
}

func IsAccessDeniedError(err error) bool {
	return err != nil && errors.Is(err, os.ErrPermission)
}

func isInsideMacSystemStateDir(path string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	sysDir := filepath.Clean(DarwinSystemStateDir)
	return clean == sysDir || strings.HasPrefix(clean, sysDir+string(filepath.Separator))
}

func RestrictFileToServiceAdmins(path string) error {
	if runtime.GOOS == "darwin" && os.Geteuid() == 0 && isInsideMacSystemStateDir(path) {
		_ = os.Chown(path, 0, macAdminGroupID)
		return os.Chmod(path, 0o640)
	}
	return nil
}

func RestrictFileToCurrentUserAndAdmins(path string) error {
	return RestrictFileToServiceAdmins(path)
}
