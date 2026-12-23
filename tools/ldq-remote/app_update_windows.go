//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"com.ldq/ldq-tunnel/winupdate"
	"golang.org/x/sys/windows"
)

func init() {
	go winupdate.CleanupStalePortableTempDirs(time.Hour)
}

func installerHandlesGracefulCutover() bool {
	return true
}

func launchSilentSetupInstaller(installerPath string) error {
	args := []string{"/silent", "/norestart"}
	if updateRelaunchMinimized.Load() {
		args = append(args, "/minimized")
	} else {
		args = append(args, "/show")
	}

	// Use ShellExecuteExW("runas") so non-elevated desktop processes don't hit
	// ERROR_ELEVATION_REQUIRED (740) when launching the requireAdministrator setup exe.
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(installerPath)
	if err != nil {
		return err
	}
	var joined strings.Builder
	for i, a := range args {
		if i > 0 {
			joined.WriteByte(' ')
		}
		joined.WriteString(syscall.EscapeArg(a))
	}
	paramsPtr, err := windows.UTF16PtrFromString(joined.String())
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(filepath.Dir(installerPath))
	if err != nil {
		return err
	}
	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProc,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		lpDirectory:  dirPtr,
		nShow:        swHide,
	}
	r1, _, callErr := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&sei)))
	if r1 == 0 {
		if callErr == windows.ERROR_CANCELLED {
			return errors.New("已取消管理员权限授权")
		}
		return fmt.Errorf("启动安装程序失败: %v", callErr)
	}
	if sei.hProcess != 0 {
		_ = windows.CloseHandle(sei.hProcess)
	}
	return nil
}

func launchPortableSelfUpdater(stagingDir, appDir string) error {
	payloadDir := locatePortablePayloadDir(stagingDir)
	parentTemp := filepath.Dir(stagingDir)

	// Prefer the new service binary from the downloaded zip as the out-of-directory updater host
	// so it never locks files in appDir and reuses the shared atomic swap/rollback engine.
	updaterSrc := filepath.Join(payloadDir, winupdate.ServiceExeName)
	if st, err := os.Stat(updaterSrc); err != nil || st.IsDir() {
		updaterSrc = filepath.Join(appDir, winupdate.ServiceExeName)
	}
	if st, err := os.Stat(updaterSrc); err != nil || st.IsDir() {
		return fmt.Errorf("未找到更新执行组件 %s", winupdate.ServiceExeName)
	}

	updaterExe := filepath.Join(parentTemp, "ldq-updater.exe")
	if err := winupdate.CopyFileAtomic(updaterSrc, updaterExe); err != nil {
		return fmt.Errorf("准备便携更新执行程序失败: %w", err)
	}

	args := []string{
		"apply-portable-update",
		"-staging", payloadDir,
		"-app", appDir,
		"-wait-pid", fmt.Sprintf("%d", os.Getpid()),
	}
	if updateRelaunchMinimized.Load() {
		args = append(args, "-minimized")
	}

	cmd := exec.Command(updaterExe, args...)
	cmd.Dir = parentTemp
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000 | windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	return cmd.Start()
}

func openUpdateURLFallback(targetURL string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL).Start()
}

func launchDarwinAppUninstaller(_ bool) error {
	return errors.New("当前仅支持 macOS 应用内一键卸载")
}
