//go:build darwin

package tunnel

import (
	"fmt"
	"os/exec"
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

func RestorePhysicalDisplaysViaStreamer() error {
	exe, err := findStreamerBinary()
	if err != nil || exe == "" {
		return nil
	}
	out, err := exec.Command(exe, "--restore-displays").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, string(out))
	}
	return nil
}
