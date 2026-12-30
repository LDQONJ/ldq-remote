//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	installer "com.ldq/ldq-installer"
	"com.ldq/ldq-tunnel/winupdate"
	"golang.org/x/sys/windows"
)

func acquireSingleInstanceMutex() (windows.Handle, bool) {
	namePtr, err := windows.UTF16PtrFromString(`Local\LdqRemoteInstallerMutex`)
	if err != nil {
		return 0, true
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return 0, true
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return h, false
	}
	return h, true
}

func showFatalBox(msg string) {
	tPtr, _ := windows.UTF16PtrFromString(winupdate.AppDisplayName + " 安装程序")
	mPtr, _ := windows.UTF16PtrFromString(msg)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), 0x10)
}

func main() {
	exePath, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	opts := winupdate.ParseCLIOptions(os.Args[1:], exePath)

	// Read-only VB-CABLE status query (used by desktop settings UI without elevation or mutex).
	if opts.VBCableStatus {
		fmt.Println(vbCableStatusJSON())
		os.Exit(0)
	}

	// Guard against accidentally running two concurrent setup/uninstall transactions.
	mtx, acquired := acquireSingleInstanceMutex()
	if mtx != 0 {
		defer windows.CloseHandle(mtx)
	}
	if !acquired {
		if opts.Silent {
			logger := winupdate.OpenLogger("")
			logger.Logf("检测到另一个安装/卸载进程正在运行，本次静默启动退出")
			logger.Close()
			os.Exit(0)
		}
		showFatalBox("安装或卸载程序已在运行中，请等待当前操作完成。")
		os.Exit(0)
	}

	// Standalone elevated VB-CABLE driver installation from an already installed directory.
	if opts.VBCableOnly {
		appDir := opts.InstallDir
		if appDir == "" {
			appDir = filepath.Dir(exePath)
		}
		logger := winupdate.OpenLogger("")
		defer logger.Close()
		logger.Logf("=== 独立安装 VB-CABLE 驱动: %s ===", appDir)
		reboot, vbErr := installVBCableFromInstalledDir(appDir, vbCableInstalled, winupdate.RunHiddenExe, logger.Logf)
		if vbErr != nil {
			logger.Logf("VB-CABLE 安装失败: %v", vbErr)
			os.Exit(1)
		}
		if reboot {
			logger.Logf("VB-CABLE 安装成功，需要重启系统生效")
			os.Exit(winupdate.VddExitRebootRequired)
		}
		logger.Logf("VB-CABLE 已安装，无需重复操作")
		os.Exit(0)
	}

	// Uninstall mode (either ldq-uninstall.exe or /uninstall flag).
	if opts.Uninstall {
		appDir := opts.InstallDir
		if appDir == "" {
			appDir = filepath.Dir(exePath)
		}
		if opts.Silent {
			if err := winupdate.RunUninstall(winupdate.UninstallOptions{
				AppDir:         appDir,
				RemoveUserData: opts.RemoveUserData,
				RemoveVDD:      opts.RemoveVDD,
			}, nil); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
		os.Exit(runInstallerGUI(nil, true, opts))
	}

	// Install / upgrade mode: inspect embedded payload.
	pkg, err := installer.OpenPackage(exePath)
	if err != nil {
		if errors.Is(err, installer.ErrNoEmbeddedPayload) {
			// Running bare stub directly defaults to uninstaller UI if installed here.
			os.Exit(runInstallerGUI(nil, true, opts))
		}
		if opts.Silent {
			logger := winupdate.OpenLogger("")
			logger.Logf("打开安装包失败: %v", err)
			logger.Close()
			os.Exit(1)
		}
		showFatalBox(fmt.Sprintf("安装包损坏或无法读取：%v\n请重新下载完整安装包后重试。", err))
		os.Exit(1)
	}

	if opts.Silent {
		installDir := opts.InstallDir
		if installDir == "" {
			installDir = winupdate.DetectDefaultInstallDir()
		}
		// In silent upgrades, default to launching minimized so remote sessions aren't interrupted.
		launchMin := true
		for _, a := range os.Args[1:] {
			if a == "/show" || a == "--show" {
				launchMin = false
				break
			}
		}
		addToPath := true
		if winupdate.HasExistingInstallInDir(installDir) {
			addToPath = winupdate.GetInstallDirInSystemPath(installDir)
		}
		if opts.AddToPathSet {
			addToPath = opts.AddToPath
		}
		cfg := SetupInstallConfig{
			Package:           pkg,
			InstallDir:        installDir,
			CreateDesktopIcon: opts.DesktopIcon,
			EnableAutostart:   opts.Autostart,
			AddToPath:         addToPath,
			InstallVBCable:    opts.InstallVBCable,
			Silent:            true,
			LaunchAfter:       true,
			LaunchMinimized:   launchMin,
			NoRestart:         opts.NoRestart,
		}
		// Slight settle when parent ldq-remote.exe just called QuitApp().
		time.Sleep(150 * time.Millisecond)
		_, _, runErr := RunSetupInstall(cfg, nil, nil)
		if runErr != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	os.Exit(runInstallerGUI(pkg, false, opts))
}
