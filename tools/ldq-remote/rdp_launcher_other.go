//go:build !windows

package main

import (
	"errors"
	"runtime"
)

func LaunchPreferredRemoteViewer(app *App, profile RemoteHostProfile, targetHost string, targetPort int) (rdpLaunchResult, error) {
	if normalizeSessionProtocol(profile.SessionProtocol) != SessionProtocolDirectStream {
		if runtime.GOOS == "darwin" {
			return rdpLaunchResult{}, errors.New("macOS 端暂不支持内置 Windows RDP 查看器，请切换为串流模式 (DirectStream)")
		}
		if runtime.GOOS == "linux" {
			return rdpLaunchResult{}, errors.New("Linux 端暂不支持内置 Windows RDP 查看器，请切换为串流模式 (DirectStream)")
		}
		return rdpLaunchResult{}, errors.New("当前平台暂不支持内置 RDP 查看器，请切换为串流模式 (DirectStream)")
	}
	if viewerExe := FindViewerBinaryPath(); viewerExe != "" {
		return launchBuiltInViewerProcess(app, viewerExe, profile, targetHost, targetPort)
	}
	if runtime.GOOS == "darwin" {
		return rdpLaunchResult{}, errors.New("未找到内置远控查看器 ldq-remote-viewer，当前版本尚未安装 macOS 原生查看器组件")
	}
	if runtime.GOOS == "linux" {
		return rdpLaunchResult{}, errors.New("未找到内置远控查看器 ldq-remote-viewer，当前版本尚未安装 Linux 原生查看器组件")
	}
	return rdpLaunchResult{}, errors.New("未找到内置远控查看器 ldq-remote-viewer，无法启动串流会话")
}

func DeleteTemporaryRdpCredential(_ string) {}
