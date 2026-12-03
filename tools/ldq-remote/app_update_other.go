//go:build !windows

package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func launchSilentSetupInstaller(installerPath string) error {
	lower := strings.ToLower(strings.TrimSpace(installerPath))
	if runtime.GOOS == "darwin" {
		if strings.HasSuffix(lower, ".dmg") || strings.HasSuffix(lower, ".pkg") {
			return exec.Command("open", installerPath).Start()
		}
		return exec.Command("open", filepath.Dir(installerPath)).Start()
	}
	return fmt.Errorf("当前平台不支持自动静默安装更新包 (%s)", filepath.Base(installerPath))
}

func launchPortableSelfUpdater(stagingDir, _ string) error {
	if runtime.GOOS == "darwin" {
		payloadDir := locatePortablePayloadDir(stagingDir)
		return exec.Command("open", payloadDir).Start()
	}
	return fmt.Errorf("当前平台请手动使用解压目录 (%s) 完成替换升级", stagingDir)
}

func openUpdateURLFallback(targetURL string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", targetURL).Start()
	}
	return exec.Command("xdg-open", targetURL).Start()
}
