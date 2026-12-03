//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	tunnel "com.ldq/ldq-tunnel"
)

const darwinDesktopAutostartLabel = "com.ldq.remote.desktop"

func IsProcessElevated() bool {
	return os.Geteuid() == 0
}

func findFirstBinaryCandidate(candidates []string) string {
	for _, p := range candidates {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if st, err := os.Stat(abs); err == nil && !st.IsDir() {
			return abs
		}
	}
	return ""
}

func appendBinaryCandidates(dst []string, dirs []string, names []string) []string {
	for _, dir := range dirs {
		for _, name := range names {
			if name != "" {
				dst = append(dst, filepath.Join(dir, name))
			}
		}
	}
	return dst
}

func appendDistBinaryCandidates(dst []string, names []string) []string {
	platformDir := runtime.GOOS + "-" + runtime.GOARCH
	stageDir := filepath.Join("build", "stage", platformDir)
	archDir := filepath.Join("dist", platformDir)
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		dst = appendBinaryCandidates(dst, []string{
			dir,
			filepath.Join(dir, "..", "Resources"),
			filepath.Join(dir, stageDir),
			filepath.Join(dir, "..", "..", stageDir),
			filepath.Join(dir, archDir),
			filepath.Join(dir, "..", "..", archDir),
			filepath.Join(dir, "..", "ldq-remote-service"),
		}, names)
	}
	if wd, err := os.Getwd(); err == nil {
		dst = appendBinaryCandidates(dst, []string{
			wd,
			filepath.Join(wd, stageDir),
			filepath.Join(wd, "..", "..", stageDir),
			filepath.Join(wd, archDir),
			filepath.Join(wd, "..", "..", archDir),
			filepath.Join(wd, "dist"),
		}, names)
	}
	return dst
}

func FindTunnelBinaryPath() string {
	platformDir := runtime.GOOS + "-" + runtime.GOARCH
	names := []string{
		"ldq-remote-service-" + platformDir,
		"ldq-remote-service",
		"ldq-tunnel-" + platformDir,
		"ldq-tunnel",
	}
	return findFirstBinaryCandidate(appendDistBinaryCandidates(make([]string, 0, 24), names))
}

func FindViewerBinaryPath() string {
	platformDir := runtime.GOOS + "-" + runtime.GOARCH
	names := []string{
		"ldq-remote-viewer-" + platformDir,
		"ldq-remote-viewer",
		"ldq-viewer-" + platformDir,
		"ldq-viewer",
	}
	return findFirstBinaryCandidate(appendDistBinaryCandidates(make([]string, 0, 24), names))
}

func RunElevatedCommand(exePath string, args []string) (int, error) {
	if strings.TrimSpace(exePath) == "" {
		return -1, fmt.Errorf("未找到 ldq-remote-service，请确保与控制台位于同目录")
	}
	cmd := exec.Command(exePath, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		exitCode := -1
		if cmd.ProcessState != nil {
			exitCode = cmd.ProcessState.ExitCode()
		}
		trimmed := strings.TrimSpace(string(out))
		if trimmed != "" {
			return exitCode, fmt.Errorf("%s: %w", trimmed, err)
		}
		return exitCode, err
	}
	return 0, nil
}

func desktopAutostartPlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("无法定位用户主目录")
	}
	return filepath.Join(home, "Library", "LaunchAgents", darwinDesktopAutostartLabel+".plist"), nil
}

func GetAutostartEnabled() (bool, error) {
	if runtime.GOOS != "darwin" {
		return false, nil
	}
	plistPath, err := desktopAutostartPlistPath()
	if err != nil {
		return false, nil
	}
	_, statErr := os.Stat(plistPath)
	return statErr == nil, nil
}

func SetAutostartEnabled(enabled bool) error {
	if runtime.GOOS != "darwin" {
		return errors.New("当前系统暂不支持开机自启配置")
	}
	plistPath, err := desktopAutostartPlistPath()
	if err != nil {
		return err
	}
	if !enabled {
		if rmErr := os.Remove(plistPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if abs, aErr := filepath.Abs(exe); aErr == nil {
		exe = abs
	}
	if mkErr := os.MkdirAll(filepath.Dir(plistPath), 0o755); mkErr != nil {
		return mkErr
	}
	data, err := tunnel.RenderLaunchAgentPlist(darwinDesktopAutostartLabel, exe, []string{"-minimized"}, "")
	if err != nil {
		return err
	}
	return os.WriteFile(plistPath, data, 0o644)
}

func openDirectoryInFileManager(dir string) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return errors.New("目录路径为空")
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", clean).Start()
	}
	return exec.Command("xdg-open", clean).Start()
}

func openSystemDisplaySettings() error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", "x-apple.systempreferences:com.apple.Displays-Settings.extension").Start()
	}
	return errors.New("当前系统不支持快速打开显示设置")
}
