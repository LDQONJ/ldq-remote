//go:build windows

package main

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	swShowNormal            = 1
	seErrNoAssoc            = 31
	errWindowsNoAssociation = syscall.Errno(1155)
)

func openPathWithSystemShell(targetPath string) error {
	clean := filepath.Clean(strings.TrimSpace(targetPath))
	if clean == "" {
		return errors.New("文件路径为空")
	}
	verbPtr, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	filePtr, err := syscall.UTF16PtrFromString(clean)
	if err != nil {
		return err
	}
	dir := filepath.Dir(clean)
	var dirPtr *uint16
	if dir != "" && dir != "." {
		dirPtr, _ = syscall.UTF16PtrFromString(dir)
	}
	r1, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		uintptr(unsafe.Pointer(dirPtr)),
		swShowNormal,
	)
	if r1 > 32 {
		return nil
	}
	if r1 == seErrNoAssoc || errors.Is(callErr, errWindowsNoAssociation) {
		cmd := exec.Command("rundll32.exe", "shell32.dll,OpenAs_RunDLL", clean)
		if startErr := cmd.Start(); startErr != nil {
			return fmt.Errorf("打开系统“打开方式”对话框失败: %w", startErr)
		}
		return nil
	}
	if callErr != nil && callErr != syscall.Errno(0) {
		return fmt.Errorf("调用系统打开文件失败: %w", callErr)
	}
	return fmt.Errorf("调用系统打开文件失败 (code=%d)", r1)
}
