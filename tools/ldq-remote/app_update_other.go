//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	tunnel "com.ldq/ldq-tunnel"
)

func openUpdateURLFallback(targetURL string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", targetURL).Start()
	}
	return exec.Command("xdg-open", targetURL).Start()
}

func launchSilentSetupInstaller(installerPath string) error {
	clean := strings.TrimSpace(installerPath)
	if clean == "" {
		return errors.New("安装包路径为空")
	}
	if runtime.GOOS == "darwin" {
		kind := classifyDarwinUpdatePackage(clean)
		if kind == "dmg" || kind == "pkg" || kind == "tar.gz" {
			return launchDarwinSelfUpdater(kind, clean, filepath.Dir(clean), "")
		}
		return exec.Command("open", clean).Start()
	}
	return exec.Command("xdg-open", clean).Start()
}

func launchPortableSelfUpdater(stagingDir, appDir string) error {
	cleanStage := strings.TrimSpace(stagingDir)
	if cleanStage == "" {
		return errors.New("便携更新包暂存目录为空")
	}
	if runtime.GOOS == "darwin" {
		cleanupDir := filepath.Dir(cleanStage)
		if filepath.Base(cleanStage) != "extracted" {
			cleanupDir = cleanStage
		}
		return launchDarwinSelfUpdater("zip_staged", cleanStage, cleanupDir, appDir)
	}
	return exec.Command("xdg-open", locatePortablePayloadDir(cleanStage)).Start()
}

func darwinPathWritableForCurrentUser(path string) bool {
	if os.Geteuid() == 0 {
		return true
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return false
	}
	checkDir := filepath.Dir(clean)
	if _, err := os.Stat(clean); err == nil {
		// Verify both bundle root and its Contents/MacOS binary dir aren't root-locked.
		macDir := filepath.Join(clean, "Contents", "MacOS")
		if _, mErr := os.Stat(macDir); mErr == nil {
			checkDir = macDir
		} else {
			checkDir = clean
		}
	}
	probe, err := os.CreateTemp(checkDir, ".ldq-write-probe-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

func launchDarwinSelfUpdater(pkgKind, pkgPath, cleanupDir, hintAppDir string) error {
	exePath, _ := os.Executable()
	if abs, err := filepath.Abs(exePath); err == nil {
		exePath = abs
	}
	targetApp := resolveDarwinEnclosingAppBundle(hintAppDir)
	if targetApp == "" {
		targetApp = resolveDarwinEnclosingAppBundle(exePath)
	}
	if targetApp == "" {
		if _, err := os.Stat("/Applications/LDQ远程.app"); err == nil {
			targetApp = "/Applications/LDQ远程.app"
		} else {
			return exec.Command("open", pkgPath).Start()
		}
	}

	_, sysDaemonErr := os.Stat("/Library/LaunchDaemons/" + tunnel.LaunchdAgentLabel + ".plist")
	hasSystemDaemon := sysDaemonErr == nil

	consoleUID := os.Getuid()
	consoleUser := ""
	consoleHome, _ := os.UserHomeDir()
	if curUser, uErr := user.Current(); uErr == nil {
		consoleUser = curUser.Username
		if consoleHome == "" {
			consoleHome = curUser.HomeDir
		}
	}

	userSvcPlist := ""
	if consoleHome != "" {
		userSvcPlist = filepath.Join(consoleHome, "Library", "LaunchAgents", tunnel.LaunchdAgentLabel+".plist")
	}
	hasUserServicePlist := false
	if userSvcPlist != "" {
		if _, err := os.Stat(userSvcPlist); err == nil {
			hasUserServicePlist = true
		}
	}

	needsAdmin := shouldRequireAdminForDarwinUpdate(
		pkgKind,
		os.Geteuid(),
		hasSystemDaemon,
		hasUserServicePlist,
		darwinPathWritableForCurrentUser(targetApp),
	)

	sanitizeProcessTempDir()
	workDir, err := os.MkdirTemp("", "ldq-remote-upd-work-*")
	if err != nil {
		return fmt.Errorf("创建更新工作目录失败: %w", err)
	}
	if needsAdmin {
		_ = os.Chmod(workDir, 0o755)
	}

	logPath := "/Library/Logs/ldq-remote/update.log"
	if !needsAdmin && consoleHome != "" {
		logPath = filepath.Join(consoleHome, "Library", "Logs", "ldq-remote-update.log")
	}

	plan := darwinUpdatePlan{
		PkgKind:       pkgKind,
		PkgPath:       pkgPath,
		CleanupDir:    cleanupDir,
		TargetAppPath: targetApp,
		AppPID:        os.Getpid(),
		ConsoleUID:    consoleUID,
		ConsoleUser:   consoleUser,
		ConsoleHome:   consoleHome,
		WasMinimized:  updateRelaunchMinimized.Load(),
		NeedsAdmin:    needsAdmin,
		LogPath:       logPath,
	}

	scriptPath := filepath.Join(workDir, "run-update.sh")
	if err := os.WriteFile(scriptPath, []byte(buildDarwinSelfUpdateScript(plan, workDir)), 0o755); err != nil {
		_ = os.RemoveAll(workDir)
		return fmt.Errorf("写入 macOS 自更新脚本失败: %w", err)
	}

	if !needsAdmin {
		cmd := exec.Command("/bin/bash", scriptPath)
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Start(); err != nil {
			_ = os.RemoveAll(workDir)
			return fmt.Errorf("启动 macOS 自更新脚本失败: %w", err)
		}
		_ = cmd.Process.Release()
		return nil
	}

	// Launch detached root worker via a single administrator prompt; osascript returns immediately
	// after spawning background nohup script so the GUI exits cleanly without hanging the prompt.
	bootstrapPath := filepath.Join(workDir, "launch-root.sh")
	bootstrapBody := fmt.Sprintf("#!/bin/bash\n/usr/bin/nohup /bin/bash %s </dev/null >/dev/null 2>&1 &\n", shellSingleQuote(scriptPath))
	if err := os.WriteFile(bootstrapPath, []byte(bootstrapBody), 0o755); err != nil {
		_ = os.RemoveAll(workDir)
		return fmt.Errorf("写入提权引导脚本失败: %w", err)
	}

	osaCmd := exec.Command(
		"/usr/bin/osascript",
		"-e",
		`do shell script "/bin/bash " & quoted form of `+appleScriptQuoted(bootstrapPath)+` with administrator privileges`,
	)
	out, osaErr := osaCmd.CombinedOutput()
	if osaErr != nil {
		_ = os.RemoveAll(workDir)
		msg := strings.TrimSpace(string(out))
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "user canceled") || strings.Contains(msg, "-128") {
			return errors.New("已取消管理员授权，未安装更新")
		}
		if msg == "" {
			return fmt.Errorf("管理员授权失败: %w", osaErr)
		}
		return fmt.Errorf("管理员授权失败: %s", msg)
	}
	return nil
}

func appleScriptQuoted(s string) string {
	esc := strings.ReplaceAll(s, `\`, `\\`)
	esc = strings.ReplaceAll(esc, `"`, `\"`)
	return `"` + esc + `"`
}
