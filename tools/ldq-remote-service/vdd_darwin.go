//go:build darwin

package tunnel

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

type CustomVddMode struct {
	Width  uint32
	Height uint32
	Hz     uint32
}

func DefaultCustomVddModes() []CustomVddMode {
	return nil
}

func InstallVDD() error {
	return nil
}

func UninstallVDD() error {
	return nil
}

func QueryVDDStatus() (bool, string) {
	return true, "macOS 原生虚拟显示 (CGVirtualDisplay) 已就绪"
}

func InstallParsecVDD() error {
	return InstallVDD()
}

func UninstallParsecVDD() error {
	return UninstallVDD()
}

func QueryParsecVDDStatus() (bool, string) {
	return QueryVDDStatus()
}

func findDarwinStreamerForRestore() (string, error) {
	if exe, err := findStreamerBinary(); err == nil && strings.TrimSpace(exe) != "" {
		return exe, nil
	}
	sysCand := filepath.Join(DarwinSystemStateDir, "bin", "ldq-remote-streamer")
	if fileExistsRegular(sysCand) {
		return sysCand, nil
	}
	return "", fmt.Errorf("未找到 macOS 串流端二进制文件 ldq-remote-streamer")
}

// HasPendingStreamerRestoreBackup defaults to true on macOS to preserve existing recovery checks.
func HasPendingStreamerRestoreBackup() bool {
	return true
}

// RestorePhysicalDisplaysViaStreamer restores physical display topology (and any stale audio mute
// backup) inside the logged-in user's Aqua session so CoreGraphics and user AppSupport align cleanly.
func RestorePhysicalDisplaysViaStreamer() error {
	exe, err := findDarwinStreamerForRestore()
	if err != nil {
		return err
	}

	if os.Geteuid() == 0 {
		if uid, ok := currentDarwinConsoleUID(); ok && uid > 0 {
			uidStr := strconv.FormatUint(uint64(uid), 10)
			cmd := exec.Command("/bin/launchctl", "asuser", uidStr, exe, "--restore-displays", "--restore-audio")
			if u, uErr := user.LookupId(uidStr); uErr == nil && u != nil && strings.TrimSpace(u.HomeDir) != "" {
				env := append([]string{}, os.Environ()...)
				env = append(env, "HOME="+u.HomeDir)
				if u.Username != "" {
					env = append(env, "USER="+u.Username, "LOGNAME="+u.Username)
				}
				cmd.Env = env
			}
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				return fmt.Errorf("%w: %s", runErr, strings.TrimSpace(string(out)))
			}
			return nil
		}
	}

	out, runErr := exec.Command(exe, "--restore-displays", "--restore-audio").CombinedOutput()
	if runErr != nil {
		return fmt.Errorf("%w: %s", runErr, strings.TrimSpace(string(out)))
	}
	return nil
}
