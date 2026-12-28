//go:build !windows && !darwin && (!linux || android)

package tunnel

import (
	"context"
	"fmt"
)

func InstallService(_ ServiceInstallOptions) (ServiceStatusInfo, error) {
	return ServiceStatusInfo{}, fmt.Errorf("后台服务模式仅支持在 Windows 和 macOS 平台安装")
}

func UninstallService() error {
	return fmt.Errorf("后台服务模式仅支持在 Windows 和 macOS 平台卸载")
}

func StartInstalledService() (ServiceStatusInfo, error) {
	return ServiceStatusInfo{}, fmt.Errorf("后台服务模式仅支持在 Windows 和 macOS 平台启动")
}

func StopInstalledService() error {
	return fmt.Errorf("后台服务模式仅支持在 Windows 和 macOS 平台停止")
}

func RestartInstalledService() (ServiceStatusInfo, error) {
	return ServiceStatusInfo{}, fmt.Errorf("后台服务模式仅支持在 Windows 和 macOS 平台重启")
}

func QueryServiceStatus() (ServiceStatusInfo, error) {
	return ServiceStatusInfo{}, fmt.Errorf("后台服务模式仅支持在 Windows 和 macOS 平台查询")
}

func RunService(_ []string) error {
	return fmt.Errorf("后台服务模式仅支持在 Windows 和 macOS 平台运行")
}

func WatchStopEventHandle(_ context.Context, _ uint64, _ context.CancelFunc) {}

func WatchSignalEventHandle(_ context.Context, _ uint64, _ func()) {}

func SignalEventHandle(_ uint64) error {
	return fmt.Errorf("event handles are only supported on Windows")
}

func CleanupStaleUserStreamer() {}

func LaunchDesktopDetached(_ []string) error {
	return fmt.Errorf("detached desktop launch is only supported on Windows")
}

func SetInstalledServiceAutostart(_ bool) error {
	return fmt.Errorf("当前平台不支持修改服务开机自启")
}

func resolveDarwinPreferredStateDir() string {
	return ""
}

func resolveDarwinPreferredLogPath() string {
	return ""
}

func IsLinuxSystemServiceInstalled() bool {
	return false
}
