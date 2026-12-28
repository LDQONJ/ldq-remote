//go:build !windows && !darwin && (!linux || android)

package tunnel

import "fmt"

type CustomVddMode struct {
	Width  uint32
	Height uint32
	Hz     uint32
}

func DefaultCustomVddModes() []CustomVddMode {
	return nil
}

func InstallVDD() error {
	return fmt.Errorf("虚拟显示驱动仅支持 Windows")
}

func UninstallVDD() error {
	return fmt.Errorf("虚拟显示驱动仅支持 Windows")
}

func QueryVDDStatus() (bool, string) {
	return false, "仅支持 Windows"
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

func HasPendingStreamerRestoreBackup() bool {
	return false
}

func RestorePhysicalDisplaysViaStreamer() error {
	return nil
}
