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
	"syscall"

	tunnel "com.ldq/ldq-tunnel"
)

func openUpdateURLFallback(targetURL string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", targetURL).Start()
	}
	return exec.Command("xdg-open", targetURL).Start()
}

func installerHandlesGracefulCutover() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "linux"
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
	if runtime.GOOS == "linux" {
		kind := classifyLinuxUpdatePackage(clean)
		if kind == "deb" || kind == "rpm" || kind == "tar.gz" {
			return launchLinuxSelfUpdater(kind, clean, filepath.Dir(clean))
		}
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

func resolveDarwinConsoleUserInfo() (consoleUID int, consoleUser, consoleHome string) {
	consoleUID = os.Getuid()
	consoleHome, _ = os.UserHomeDir()
	if curUser, uErr := user.Current(); uErr == nil {
		consoleUser = curUser.Username
		if consoleHome == "" {
			consoleHome = curUser.HomeDir
		}
	}
	return consoleUID, consoleUser, consoleHome
}

func resolveDarwinCurrentAppBundle(hintAppDir string) string {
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
		}
	}
	return targetApp
}

func executeDarwinDetachedScript(
	workDirPrefix string,
	scriptName string,
	buildScript func(workDir string) string,
	needsAdmin bool,
	logPath string,
	cancelErrMsg string,
) error {
	sanitizeProcessTempDir()
	workDir, err := os.MkdirTemp("", workDirPrefix)
	if err != nil {
		return fmt.Errorf("创建临时工作目录失败: %w", err)
	}
	if needsAdmin {
		_ = os.Chmod(workDir, 0o755)
	}

	scriptPath := filepath.Join(workDir, scriptName)
	if err := os.WriteFile(scriptPath, []byte(buildScript(workDir)), 0o755); err != nil {
		_ = os.RemoveAll(workDir)
		return fmt.Errorf("写入 macOS 维护脚本失败: %w", err)
	}

	if !needsAdmin {
		cmd := exec.Command("/bin/bash", scriptPath)
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = nil
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			_ = os.RemoveAll(workDir)
			return fmt.Errorf("启动 macOS 维护脚本失败: %w", err)
		}
		_ = cmd.Process.Release()
		return nil
	}

	// Install & bootstrap a one-shot root LaunchDaemon inside the single administrator prompt so
	// launchd PID 1 owns the task independently of osascript/authtrampoline session teardown.
	bootstrapPath := filepath.Join(workDir, "launch-root.sh")
	bootstrapBody := buildDarwinAdminBootstrapScript(scriptPath, logPath)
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
			return errors.New(cancelErrMsg)
		}
		if msg == "" {
			return fmt.Errorf("管理员授权失败: %w", osaErr)
		}
		return fmt.Errorf("管理员授权失败: %s", msg)
	}
	return nil
}

func launchDarwinSelfUpdater(pkgKind, pkgPath, cleanupDir, hintAppDir string) error {
	targetApp := resolveDarwinCurrentAppBundle(hintAppDir)
	if targetApp == "" {
		return exec.Command("open", pkgPath).Start()
	}

	_, sysDaemonErr := os.Stat("/Library/LaunchDaemons/" + tunnel.LaunchdAgentLabel + ".plist")
	hasSystemDaemon := sysDaemonErr == nil

	consoleUID, consoleUser, consoleHome := resolveDarwinConsoleUserInfo()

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

	return executeDarwinDetachedScript(
		"ldq-remote-upd-work-*",
		"run-update.sh",
		func(workDir string) string {
			return buildDarwinSelfUpdateScript(plan, workDir)
		},
		needsAdmin,
		logPath,
		"已取消管理员授权，未安装更新",
	)
}

func launchDarwinAppUninstaller(purgeData bool) error {
	if runtime.GOOS != "darwin" {
		return errors.New("当前仅支持 macOS 应用内一键卸载")
	}
	targetApp := resolveDarwinCurrentAppBundle("")
	consoleUID, consoleUser, consoleHome := resolveDarwinConsoleUserInfo()

	hasSystemArtifacts := false
	for _, sysPath := range []string{
		"/Library/LaunchDaemons/" + tunnel.LaunchdAgentLabel + ".plist",
		"/Library/LaunchAgents/" + tunnel.LaunchdLoginWindowAgentLabel + ".plist",
		"/Library/LaunchAgents/" + tunnel.LaunchdSessionAgentLabel + ".plist",
		"/Library/Application Support/ldq-remote",
		"/Library/Logs/ldq-remote",
		"/var/run/ldq-remote",
	} {
		if _, err := os.Stat(sysPath); err == nil {
			hasSystemArtifacts = true
			break
		}
	}
	if !hasSystemArtifacts {
		if _, err := os.Stat("/Applications/LDQ远程.app"); err == nil && !darwinPathWritableForCurrentUser("/Applications/LDQ远程.app") {
			hasSystemArtifacts = true
		}
	}
	hasPkgReceipt := exec.Command("/usr/sbin/pkgutil", "--pkg-info", "com.ldq.remote.desktop.pkg").Run() == nil

	targetWritable := true
	if targetApp != "" {
		targetWritable = darwinPathWritableForCurrentUser(targetApp)
	}
	needsAdmin := shouldRequireAdminForDarwinUninstall(os.Geteuid(), hasSystemArtifacts, hasPkgReceipt, targetWritable)

	logPath := "/Library/Logs/ldq-remote/uninstall.log"
	if !needsAdmin && consoleHome != "" {
		logPath = filepath.Join(consoleHome, "Library", "Logs", "ldq-remote-uninstall.log")
	}

	plan := darwinUninstallPlan{
		TargetAppPath: targetApp,
		AppPID:        os.Getpid(),
		ConsoleUID:    consoleUID,
		ConsoleUser:   consoleUser,
		ConsoleHome:   consoleHome,
		PurgeData:     purgeData,
		NeedsAdmin:    needsAdmin,
		LogPath:       logPath,
	}

	return executeDarwinDetachedScript(
		"ldq-remote-uninst-work-*",
		"run-uninstall.sh",
		func(workDir string) string {
			return buildDarwinUninstallScript(plan, workDir)
		},
		needsAdmin,
		logPath,
		"已取消管理员授权，未卸载应用",
	)
}

func appleScriptQuoted(s string) string {
	esc := strings.ReplaceAll(s, `\`, `\\`)
	esc = strings.ReplaceAll(esc, `"`, `\"`)
	return `"` + esc + `"`
}

func linuxDirWritableForCurrentUser(dir string) bool {
	if os.Geteuid() == 0 {
		return true
	}
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return false
	}
	probe, err := os.CreateTemp(clean, ".ldq-write-probe-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	// Atomic directory swap also requires write permission on parent directory.
	parent := filepath.Dir(clean)
	if parent != clean {
		pProbe, pErr := os.CreateTemp(parent, ".ldq-write-probe-*")
		if pErr != nil {
			return false
		}
		pName := pProbe.Name()
		_ = pProbe.Close()
		_ = os.Remove(pName)
	}
	return true
}

func launchLinuxSelfUpdater(pkgKind, pkgPath, cleanupDir string) error {
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return exec.Command("xdg-open", pkgPath).Start()
	}
	if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil && strings.TrimSpace(resolved) != "" {
		exePath = resolved
	}
	targetDir := filepath.Dir(exePath)
	consoleUID, consoleUser, consoleHome := resolveDarwinConsoleUserInfo()

	_, sysUnitErr := os.Stat("/etc/systemd/system/" + tunnel.LinuxSystemdUnitName)
	hasSystemUnit := sysUnitErr == nil
	needsAdmin := shouldRequireAdminForLinuxUpdate(
		pkgKind,
		os.Geteuid(),
		hasSystemUnit,
		linuxDirWritableForCurrentUser(targetDir),
	)

	logPath := "/var/log/ldq-remote-update.log"
	if !needsAdmin && consoleHome != "" {
		logPath = filepath.Join(consoleHome, ".local", "state", "ldq-remote", "update.log")
	}

	plan := linuxUpdatePlan{
		PkgKind:      pkgKind,
		PkgPath:      pkgPath,
		CleanupDir:   cleanupDir,
		TargetDir:    targetDir,
		AppPID:       os.Getpid(),
		ConsoleUID:   consoleUID,
		ConsoleUser:  consoleUser,
		ConsoleHome:  consoleHome,
		WasMinimized: updateRelaunchMinimized.Load(),
		NeedsAdmin:   needsAdmin,
		LogPath:      logPath,
	}

	sanitizeProcessTempDir()
	workDir, err := os.MkdirTemp("", "ldq-remote-upd-work-*")
	if err != nil {
		return fmt.Errorf("创建临时工作目录失败: %w", err)
	}
	if needsAdmin {
		_ = os.Chmod(workDir, 0o755)
	}
	scriptPath := filepath.Join(workDir, "run-update.sh")
	if err := os.WriteFile(scriptPath, []byte(buildLinuxSelfUpdateScript(plan, workDir)), 0o755); err != nil {
		_ = os.RemoveAll(workDir)
		return fmt.Errorf("写入 Linux 更新脚本失败: %w", err)
	}

	if !needsAdmin {
		cmd := exec.Command("/bin/bash", scriptPath)
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = nil
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			_ = os.RemoveAll(workDir)
			return fmt.Errorf("启动 Linux 更新脚本失败: %w", err)
		}
		_ = cmd.Process.Release()
		return nil
	}

	pkexecPath, lkErr := exec.LookPath("pkexec")
	if lkErr != nil {
		_ = os.RemoveAll(workDir)
		return errors.New("未找到图形提权工具 pkexec，请手动使用 sudo 安装更新包")
	}
	bootstrapPath := filepath.Join(workDir, "launch-root.sh")
	if err := os.WriteFile(bootstrapPath, []byte(buildLinuxAdminBootstrapScript(scriptPath, logPath)), 0o755); err != nil {
		_ = os.RemoveAll(workDir)
		return fmt.Errorf("写入提权引导脚本失败: %w", err)
	}

	cmd := exec.Command(pkexecPath, "/bin/bash", bootstrapPath)
	out, pkErr := cmd.CombinedOutput()
	if pkErr != nil {
		_ = os.RemoveAll(workDir)
		var exitErr *exec.ExitError
		if errors.As(pkErr, &exitErr) && (exitErr.ExitCode() == 126 || exitErr.ExitCode() == 127) {
			return errors.New("已取消管理员授权，未安装更新")
		}
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return fmt.Errorf("管理员授权失败: %w", pkErr)
		}
		return fmt.Errorf("管理员授权失败: %s", msg)
	}
	return nil
}
