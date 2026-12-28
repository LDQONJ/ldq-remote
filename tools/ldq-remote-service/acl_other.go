//go:build !windows

package tunnel

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

const macAdminGroupID = 80

var (
	linuxAdminGIDOnce sync.Once
	linuxAdminGID     int
	linuxAdminGIDOK   bool
)

// linuxAdminGroupID resolves the standard desktop administrator group on Linux
// ("sudo" on Debian/Ubuntu, "wheel" on Fedora/RHEL/Arch/openSUSE, legacy "admin").
func linuxAdminGroupID() (int, bool) {
	if runtime.GOOS != "linux" {
		return 0, false
	}
	linuxAdminGIDOnce.Do(func() {
		for _, name := range []string{"sudo", "wheel", "admin"} {
			g, err := user.LookupGroup(name)
			if err != nil || g == nil {
				continue
			}
			gid, pErr := strconv.Atoi(strings.TrimSpace(g.Gid))
			if pErr == nil && gid > 0 {
				linuxAdminGID = gid
				linuxAdminGIDOK = true
				return
			}
		}
	})
	return linuxAdminGID, linuxAdminGIDOK
}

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

func isInsideLinuxSystemStateDir(path string) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	sysDir := filepath.Clean(LinuxSystemStateDir)
	return clean == sysDir || strings.HasPrefix(clean, sysDir+string(filepath.Separator))
}

func RestrictFileToServiceAdmins(path string) error {
	if runtime.GOOS == "darwin" && os.Geteuid() == 0 && isInsideMacSystemStateDir(path) {
		_ = os.Chown(path, 0, macAdminGroupID)
		return os.Chmod(path, 0o640)
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 && isInsideLinuxSystemStateDir(path) {
		if gid, ok := linuxAdminGroupID(); ok {
			_ = os.Chown(path, 0, gid)
			return os.Chmod(path, 0o640)
		}
		return os.Chmod(path, 0o600)
	}
	return nil
}

func RestrictFileToCurrentUserAndAdmins(path string) error {
	return RestrictFileToServiceAdmins(path)
}
