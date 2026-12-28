//go:build linux && !android

package tunnel

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	linuxMutterVirtualDisplayReadyDetail   = "Linux 原生虚拟显示 (Mutter RecordVirtual) 已就绪，支持串流自适应分辨率与缩放（扩展屏暂未支持）"
	linuxX11VKMSVirtualDisplayReadyDetail  = "Linux X11 虚拟显示 (VKMS) 已就绪，支持自适应分辨率、缩放与隐私屏"
	linuxX11DRMForceVirtualDisplayReadyDet = "Linux X11 虚拟显示 (DRM) 已就绪，支持自适应分辨率、缩放与隐私屏"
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
	return fmt.Errorf("Linux Wayland (Mutter) 无需额外安装虚拟显示驱动")
}

func UninstallVDD() error {
	return fmt.Errorf("Linux 无需卸载虚拟显示驱动")
}

var linuxCheckMutterScreenCastOwnerFn = func() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx,
		"gdbus", "call", "--session",
		"--dest", "org.freedesktop.DBus",
		"--object-path", "/org/freedesktop/DBus",
		"--method", "org.freedesktop.DBus.NameHasOwner",
		"org.gnome.Mutter.ScreenCast",
	)
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	return strings.Contains(strings.ToLower(string(out)), "true"), nil
}

func hasLinuxWaylandSocket() bool {
	wd := strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY"))
	if wd == "" {
		return false
	}
	sock := wd
	if !filepath.IsAbs(wd) {
		rt := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))
		if rt == "" {
			return false
		}
		sock = filepath.Join(rt, wd)
	}
	_, err := os.Stat(sock)
	return err == nil
}

var linuxCheckPortalDesktopOwnerFn = func() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx,
		"gdbus", "call", "--session",
		"--dest", "org.freedesktop.DBus",
		"--object-path", "/org/freedesktop/DBus",
		"--method", "org.freedesktop.DBus.NameHasOwner",
		"org.freedesktop.portal.Desktop",
	)
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	return strings.Contains(strings.ToLower(string(out)), "true"), nil
}

var linuxProbeX11VDDSupportFn = probeLinuxX11VirtualDisplaySupport

func QueryVDDStatus() (bool, string) {
	sessionType := strings.ToLower(strings.TrimSpace(os.Getenv("XDG_SESSION_TYPE")))
	hasWayland := sessionType == "wayland" || strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != ""
	if !hasWayland {
		if ok, kindOrReason := linuxProbeX11VDDSupportFn(); ok {
			if kindOrReason == linuxX11VDDKindVKMS {
				return true, linuxX11VKMSVirtualDisplayReadyDetail
			}
			return true, linuxX11DRMForceVirtualDisplayReadyDet
		} else if kindOrReason != "" {
			return false, kindOrReason
		}
		return false, "当前 X11 会话暂不支持动态虚拟屏"
	}
	owned, err := linuxCheckMutterScreenCastOwnerFn()
	if err == nil {
		if owned {
			return true, linuxMutterVirtualDisplayReadyDetail
		}
		if portalOwned, pErr := linuxCheckPortalDesktopOwnerFn(); pErr == nil && portalOwned {
			return false, "当前 Wayland 会话通过 XDG Desktop Portal 串流（支持原生缩放，暂不支持动态创建虚拟屏）"
		}
		return false, "当前 Wayland 会话未检测到 Mutter ScreenCast (RecordVirtual)"
	}
	desktop := strings.ToLower(strings.TrimSpace(os.Getenv("XDG_CURRENT_DESKTOP")))
	if strings.Contains(desktop, "gnome") && hasLinuxWaylandSocket() {
		return true, linuxMutterVirtualDisplayReadyDetail
	}
	return false, "未检测到可用的 Mutter Wayland RecordVirtual"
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

func linuxDisplayBackupPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "ldq-remote", "display_backup.conf")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".config", "ldq-remote", "display_backup.conf")
	}
	return ""
}

func HasPendingStreamerRestoreBackup() bool {
	p := linuxDisplayBackupPath()
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func RestorePhysicalDisplaysViaStreamer() error {
	if !HasPendingStreamerRestoreBackup() {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	keeper := filepath.Join(filepath.Dir(self), "ldq-vdd-keeper")
	if st, sErr := os.Stat(keeper); sErr != nil || st.IsDir() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, keeper, "--restore-displays")
	if out, rErr := cmd.CombinedOutput(); rErr != nil {
		return fmt.Errorf("ldq-vdd-keeper --restore-displays failed: %v (%s)", rErr, strings.TrimSpace(string(out)))
	}
	return nil
}
