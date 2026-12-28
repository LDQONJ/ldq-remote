//go:build darwin

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	darwinSystemDaemonPlistPath       = "/Library/LaunchDaemons/" + LaunchdAgentLabel + ".plist"
	darwinLoginWindowAgentPlistPath   = "/Library/LaunchAgents/" + LaunchdLoginWindowAgentLabel + ".plist"
	darwinSystemSessionAgentPlistPath = "/Library/LaunchAgents/" + LaunchdSessionAgentLabel + ".plist"
	DarwinSystemDaemonPlistPath       = darwinSystemDaemonPlistPath
	DarwinSystemSessionAgentPlistPath = darwinSystemSessionAgentPlistPath
	DarwinLoginWindowAgentPlistPath   = darwinLoginWindowAgentPlistPath
)

func fileExistsRegular(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func isDarwinSystemDaemonInstalled() bool {
	return fileExistsRegular(darwinSystemDaemonPlistPath)
}

func isDarwinDaemonRunning() bool {
	if !isDarwinSystemDaemonInstalled() {
		return false
	}
	_, running, _ := LaunchdJobInfoInDomain(launchdSystemDomain(), LaunchdAgentLabel)
	return running
}

func resolveDarwinPreferredStateDir() string {
	if os.Geteuid() == 0 || isDarwinSystemDaemonInstalled() {
		return DarwinSystemStateDir
	}
	return ""
}

func resolveDarwinPreferredLogPath() string {
	if os.Geteuid() == 0 || isDarwinSystemDaemonInstalled() {
		return DarwinSystemLogPath
	}
	return ""
}

func IsLinuxSystemServiceInstalled() bool {
	return false
}

func legacyUserLaunchdPlistPathForHome(home string) string {
	if strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, "Library", "LaunchAgents", LaunchdAgentLabel+".plist")
}

func legacyUserLaunchdPlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("无法获取用户主目录: %w", err)
	}
	return legacyUserLaunchdPlistPathForHome(home), nil
}

func resolveDarwinConfiguredLoginUser(explicit string) string {
	if clean := strings.TrimSpace(explicit); clean != "" && clean != "root" {
		return clean
	}
	if cfg, err := LoadServiceConfig(ServiceConfigPath(DarwinSystemStateDir)); err == nil {
		if clean := strings.TrimSpace(cfg.DefaultLoginUser); clean != "" && clean != "root" {
			return clean
		}
	}
	if su := strings.TrimSpace(os.Getenv("SUDO_USER")); su != "" && su != "root" {
		return su
	}
	if uid, ok := currentDarwinConsoleUID(); ok && uid > 0 {
		if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil && u != nil && u.Username != "" && u.Username != "root" {
			return u.Username
		}
	}
	if u, err := user.Current(); err == nil && u != nil && u.Username != "" && u.Username != "root" {
		return u.Username
	}
	return ""
}

func QueryDarwinFileVaultActive() bool {
	cmd := exec.Command("/usr/bin/fdesetup", "isactive")
	err := cmd.Run()
	return err == nil
}

func copyFileAtomicMode(srcPath, dstPath string, perm os.FileMode) error {
	srcClean := filepath.Clean(strings.TrimSpace(srcPath))
	dstClean := filepath.Clean(strings.TrimSpace(dstPath))
	if srcClean == "" || dstClean == "" {
		return errors.New("源路径或目标路径为空")
	}
	if srcClean == dstClean {
		_ = os.Chmod(dstClean, perm)
		return nil
	}
	in, err := os.Open(srcClean)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dstClean), 0o755); err != nil {
		return err
	}
	tmpPath := dstClean + ".tmp"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	_ = os.Chmod(tmpPath, perm)
	_ = os.Chown(tmpPath, 0, 0)
	if err := os.Rename(tmpPath, dstClean); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func copyDarwinAppBundleAtomic(srcAppDir, dstAppDir string) error {
	srcClean := filepath.Clean(strings.TrimSpace(srcAppDir))
	dstClean := filepath.Clean(strings.TrimSpace(dstAppDir))
	if srcClean == "" || dstClean == "" {
		return errors.New("源应用包或目标应用包路径为空")
	}
	if srcClean == dstClean {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dstClean), 0o755); err != nil {
		return err
	}
	stageDir := dstClean + ".staging"
	backupDir := dstClean + ".backup"
	_ = os.RemoveAll(stageDir)
	_ = os.RemoveAll(backupDir)

	cmd := exec.Command("/usr/bin/ditto", srcClean, stageDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("复制后台服务应用包失败 (%s): %w", strings.TrimSpace(string(out)), err)
	}
	if os.Geteuid() == 0 {
		_ = exec.Command("/usr/sbin/chown", "-R", "root:wheel", stageDir).Run()
	}
	_ = os.Chmod(filepath.Join(stageDir, "Contents", "MacOS", "ldq-remote-service"), 0o755)

	hadDst := darwinDirExists(dstClean)
	if hadDst {
		if err := os.Rename(dstClean, backupDir); err != nil {
			_ = os.RemoveAll(stageDir)
			return fmt.Errorf("备份旧后台服务应用包失败: %w", err)
		}
	}
	if err := os.Rename(stageDir, dstClean); err != nil {
		if hadDst {
			_ = os.Rename(backupDir, dstClean)
		}
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("原子替换后台服务应用包失败: %w", err)
	}
	_ = os.RemoveAll(backupDir)
	return nil
}

func registerDarwinBundleWithLaunchServices(appDir string) {
	clean := filepath.Clean(strings.TrimSpace(appDir))
	if clean == "" || !darwinDirExists(clean) {
		return
	}
	const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	if fileExistsRegular(lsregister) {
		_ = exec.Command(lsregister, "-f", clean).Run()
	}
}

func resolveDarwinSourceBinaryPaths(explicit string) (svcExe, streamerExe, appExeDir string, err error) {
	if clean := strings.TrimSpace(explicit); clean != "" {
		abs, aErr := filepath.Abs(clean)
		if aErr != nil {
			return "", "", "", aErr
		}
		if IsDesktopGUIBinaryName(abs) {
			return "", "", "", fmt.Errorf("拒绝将桌面端 GUI 程序注册为后台服务 (%s)，请使用 ldq-remote-service", filepath.Base(abs))
		}
		if !fileExistsRegular(abs) {
			return "", "", "", fmt.Errorf("后台服务程序不存在: %s", abs)
		}
		if resolved, rErr := filepath.EvalSymlinks(abs); rErr == nil && strings.TrimSpace(resolved) != "" && fileExistsRegular(resolved) {
			abs = resolved
		}
		svcExe = abs
	} else {
		exe, eErr := os.Executable()
		if eErr != nil {
			return "", "", "", eErr
		}
		abs, _ := filepath.Abs(exe)
		if resolved, rErr := filepath.EvalSymlinks(abs); rErr == nil && strings.TrimSpace(resolved) != "" && fileExistsRegular(resolved) {
			abs = resolved
		}
		if IsDesktopGUIBinaryName(abs) {
			helperCand := filepath.Join(filepath.Dir(filepath.Dir(abs)), "Helpers", DarwinServiceHelperAppName, "Contents", "MacOS", "ldq-remote-service")
			cand := filepath.Join(filepath.Dir(abs), "ldq-remote-service")
			switch {
			case fileExistsRegular(helperCand):
				abs = helperCand
			case fileExistsRegular(cand):
				if resolved, rErr := filepath.EvalSymlinks(cand); rErr == nil && fileExistsRegular(resolved) {
					abs = resolved
				} else {
					abs = cand
				}
			default:
				return "", "", "", errors.New("请使用 ldq-remote-service 安装后台服务")
			}
		}
		svcExe = abs
	}

	// If caller pointed at Contents/MacOS/ldq-remote-service (non-symlink) while helper .app exists, prefer helper .app.
	if helperApp := resolveDarwinServiceBundleAppPath(svcExe); helperApp != "" {
		helperExe := filepath.Join(helperApp, "Contents", "MacOS", "ldq-remote-service")
		if fileExistsRegular(helperExe) {
			svcExe = helperExe
		}
	}

	dir := filepath.Dir(svcExe)
	sysBinDir := filepath.Join(DarwinSystemStateDir, "bin")
	if mainMacOS := resolveDarwinMainAppMacOSDir(svcExe); mainMacOS != "" {
		appExeDir = mainMacOS
	} else if filepath.Clean(dir) != filepath.Clean(sysBinDir) &&
		!strings.HasPrefix(filepath.Clean(dir), filepath.Clean(sysBinDir)+string(filepath.Separator)) {
		appExeDir = dir
	}
	streamerCands := make([]string, 0, 8)
	streamerCands = appendDarwinHelperBinaryCandidates(streamerCands, appExeDir, "ldq-remote-streamer")
	streamerCands = appendDarwinHelperBinaryCandidates(streamerCands, dir, "ldq-remote-streamer")
	streamerCands = appendDarwinHelperBinaryCandidates(streamerCands, "/Applications/LDQ远程.app/Contents/MacOS", "ldq-remote-streamer")
	streamerCands = append(streamerCands, filepath.Join(sysBinDir, "ldq-remote-streamer"))
	for _, cand := range streamerCands {
		if strings.TrimSpace(cand) != "" && fileExistsRegular(cand) {
			streamerExe = cand
			break
		}
	}
	return svcExe, streamerExe, appExeDir, nil
}

func migrateUserStateToSystemDirOnce(srcDir, dstDir string) {
	if strings.TrimSpace(dstDir) == "" || strings.TrimSpace(srcDir) == "" {
		return
	}
	if filepath.Clean(srcDir) == filepath.Clean(dstDir) {
		return
	}
	// Preserve existing system host identity if already initialized.
	if fileExistsRegular(filepath.Join(dstDir, "host_identity.json")) {
		return
	}
	migrateLegacyStateDir(srcDir, dstDir)
	if entries, err := os.ReadDir(dstDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			_ = RestrictFileToServiceAdmins(filepath.Join(dstDir, e.Name()))
		}
	}
}

func cleanupLegacyUserLaunchAgentForUser(loginUser, explicitUserDir string) {
	var candidates []string
	var targetUID string

	if strings.TrimSpace(explicitUserDir) != "" {
		clean := filepath.Clean(explicitUserDir)
		// ~/Library/Application Support/ldq-remote -> ~
		home := filepath.Dir(filepath.Dir(filepath.Dir(clean)))
		if p := legacyUserLaunchdPlistPathForHome(home); p != "" {
			candidates = append(candidates, p)
		}
	}
	if cleanUser := strings.TrimSpace(loginUser); cleanUser != "" && cleanUser != "root" {
		if u, err := user.Lookup(cleanUser); err == nil && u != nil {
			targetUID = u.Uid
			if p := legacyUserLaunchdPlistPathForHome(u.HomeDir); p != "" {
				candidates = append(candidates, p)
			}
		}
	}
	if uid, ok := currentDarwinConsoleUID(); ok && uid > 0 && targetUID == "" {
		targetUID = strconv.FormatUint(uint64(uid), 10)
		if u, err := user.LookupId(targetUID); err == nil && u != nil {
			if p := legacyUserLaunchdPlistPathForHome(u.HomeDir); p != "" {
				candidates = append(candidates, p)
			}
		}
	}

	seen := make(map[string]bool)
	for _, plistPath := range candidates {
		if plistPath == "" || seen[plistPath] {
			continue
		}
		seen[plistPath] = true
		if fileExistsRegular(plistPath) {
			if targetUID != "" {
				_, _ = runLaunchctl("bootout", "gui/"+targetUID+"/"+LaunchdAgentLabel)
			}
			_ = os.Remove(plistPath)
		}
	}
}

func resolveDarwinSysDaemonServiceExe(explicit string) (string, error) {
	if clean := strings.TrimSpace(explicit); clean != "" {
		if helperApp := resolveDarwinServiceBundleAppPath(clean); helperApp != "" && isDarwinUnderApplications(helperApp) {
			return filepath.Join(helperApp, "Contents", "MacOS", "ldq-remote-service"), nil
		}
		return clean, nil
	}
	if raw, err := os.ReadFile(darwinSystemDaemonPlistPath); err == nil {
		if meta, pErr := ParseLaunchAgentPlistFull(raw); pErr == nil && len(meta.ProgramArgs) > 0 {
			cand := strings.TrimSpace(meta.ProgramArgs[0])
			if cand != "" && fileExistsRegular(cand) {
				return cand, nil
			}
		}
	}
	cands := []string{
		filepath.Join("/Applications/LDQ远程.app/Contents/Helpers", DarwinServiceHelperAppName, "Contents", "MacOS", "ldq-remote-service"),
		filepath.Join(DarwinSystemStateDir, "bin", DarwinServiceHelperAppName, "Contents", "MacOS", "ldq-remote-service"),
		filepath.Join(DarwinSystemStateDir, "bin", "ldq-remote-service"),
	}
	for _, c := range cands {
		if fileExistsRegular(c) {
			return c, nil
		}
	}
	svcExe, _, _, err := resolveDarwinSourceBinaryPaths(explicit)
	return svcExe, err
}

func writeDarwinSystemPlists(daemonExePath string, cfg ServiceConfig) error {
	if err := os.MkdirAll(filepath.Dir(darwinSystemDaemonPlistPath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(darwinLoginWindowAgentPlistPath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(DarwinSystemLogPath), 0o755); err != nil {
		return err
	}
	_ = os.Chown(filepath.Dir(DarwinSystemLogPath), 0, macAdminGroupID)
	_ = os.Chmod(filepath.Dir(DarwinSystemLogPath), 0o755)

	runArgs, err := BuildServiceRunArgs(cfg.ToInstallOptions(!cfg.DisableBootAutostart))
	if err != nil {
		return err
	}
	bootAuto := !cfg.DisableBootAutostart
	daemonBytes, err := RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                       LaunchdAgentLabel,
		ExePath:                     daemonExePath,
		Args:                        runArgs,
		LogPath:                     DarwinSystemLogPath,
		RunAtLoad:                   bootAuto,
		KeepAlive:                   bootAuto,
		AssociatedBundleIdentifiers: []string{DarwinDesktopBundleID},
	})
	if err != nil {
		return err
	}
	if wErr := os.WriteFile(darwinSystemDaemonPlistPath, daemonBytes, 0o644); wErr != nil {
		return fmt.Errorf("写入系统 LaunchDaemon 配置失败: %w", wErr)
	}
	_ = os.Chown(darwinSystemDaemonPlistPath, 0, 0)

	// Clean up legacy shared /Library/LaunchAgents/com.ldq.remote.agent.plist which conflicted across UIDs on log paths and TCC.
	if fileExistsRegular(darwinSystemSessionAgentPlistPath) {
		if uid, ok := currentDarwinConsoleUID(); ok && uid > 0 {
			_, _ = runLaunchctl("bootout", "gui/"+strconv.FormatUint(uint64(uid), 10)+"/"+LaunchdSessionAgentLabel)
		}
		_ = os.Remove(darwinSystemSessionAgentPlistPath)
	}

	loginAgentBytes, err := RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                       LaunchdLoginWindowAgentLabel,
		ExePath:                     daemonExePath,
		Args:                        []string{"session-agent", "-session-type=LoginWindow", "-state-dir=" + DarwinSystemStateDir},
		RunAtLoad:                   true,
		KeepAlive:                   true,
		LimitLoadToSessionTypes:     []string{"LoginWindow"},
		AssociatedBundleIdentifiers: []string{DarwinDesktopBundleID},
	})
	if err != nil {
		return err
	}
	if wErr := os.WriteFile(darwinLoginWindowAgentPlistPath, loginAgentBytes, 0o644); wErr != nil {
		return fmt.Errorf("写入 LoginWindow 会话代理配置失败: %w", wErr)
	}
	_ = os.Chown(darwinLoginWindowAgentPlistPath, 0, 0)

	loginUser := resolveDarwinConfiguredLoginUser(cfg.DefaultLoginUser)
	aquaExe := resolveDarwinAquaSessionAgentExe(cfg.DarwinAppExeDir, daemonExePath)
	if uErr := writeUserAquaSessionAgentPlist(loginUser, aquaExe); uErr != nil {
		log.Printf("[service] ⚠️ 写入用户 Aqua 会话代理配置失败 (user=%q): %v", loginUser, uErr)
	}

	if bootAuto {
		_ = EnableLaunchdJob(launchdSystemDomain(), LaunchdAgentLabel)
	}
	return nil
}

// DarwinUserSessionAgentPlistPath returns ~/Library/LaunchAgents/com.ldq.remote.agent.plist for the current user.
func DarwinUserSessionAgentPlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("无法获取用户主目录: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents", LaunchdSessionAgentLabel+".plist"), nil
}

// RenderDarwinAquaSessionAgentPlist renders the per-user Aqua LaunchAgent plist for com.ldq.remote.agent.
func RenderDarwinAquaSessionAgentPlist(exePath string) ([]byte, error) {
	return RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                       LaunchdSessionAgentLabel,
		ExePath:                     strings.TrimSpace(exePath),
		Args:                        []string{"session-agent", "-session-type=Aqua", "-state-dir=" + DarwinSystemStateDir},
		RunAtLoad:                   true,
		KeepAlive:                   true,
		LimitLoadToSessionType:      "Aqua",
		AssociatedBundleIdentifiers: []string{DarwinDesktopBundleID},
	})
}

func resolveDarwinAquaSessionAgentExe(appExeDir, fallbackDaemonExe string) string {
	var cands []string
	if clean := strings.TrimSpace(appExeDir); clean != "" {
		// Prefer the signed .app desktop binary so TCC and ScreenCaptureKit alerts
		// attribute screen/input access directly to "LDQ远程" (com.ldq.remote.desktop).
		cands = append(cands,
			filepath.Join(clean, "ldq-remote"),
			filepath.Join(clean, "ldq-remote-service"),
		)
	}
	cands = append(cands,
		"/Applications/LDQ远程.app/Contents/MacOS/ldq-remote",
		"/Applications/LDQ远程.app/Contents/MacOS/ldq-remote-service",
		fallbackDaemonExe,
	)
	for _, c := range cands {
		if strings.TrimSpace(c) != "" && fileExistsRegular(c) {
			return c
		}
	}
	return fallbackDaemonExe
}

func darwinSessionAgentPlistPathForUID(uid uint32) string {
	if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil && u != nil && strings.TrimSpace(u.HomeDir) != "" {
		cand := filepath.Join(u.HomeDir, "Library", "LaunchAgents", LaunchdSessionAgentLabel+".plist")
		if fileExistsRegular(cand) {
			return cand
		}
	}
	if fileExistsRegular(darwinSystemSessionAgentPlistPath) {
		return darwinSystemSessionAgentPlistPath
	}
	return ""
}

func ensureDirOwnedByUser(dir string, uid, gid int) error {
	var missing []string
	cur := dir
	for cur != "" && cur != "/" && cur != "." {
		if _, err := os.Stat(cur); err == nil {
			break
		}
		missing = append(missing, cur)
		cur = filepath.Dir(cur)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for i := len(missing) - 1; i >= 0; i-- {
		_ = os.Chown(missing[i], uid, gid)
		_ = os.Chmod(missing[i], 0o755)
	}
	return nil
}

func writeUserAquaSessionAgentPlist(loginUser, exePath string) error {
	cleanUser := strings.TrimSpace(loginUser)
	var u *user.User
	var err error
	if cleanUser != "" && cleanUser != "root" {
		u, err = user.Lookup(cleanUser)
	} else if cid, ok := currentDarwinConsoleUID(); ok && cid > 0 {
		u, err = user.LookupId(strconv.FormatUint(uint64(cid), 10))
	}
	if err != nil || u == nil || strings.TrimSpace(u.HomeDir) == "" {
		if err != nil {
			return err
		}
		return errors.New("未识别到桌面登录用户")
	}

	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	launchAgentsDir := filepath.Join(u.HomeDir, "Library", "LaunchAgents")
	if os.Geteuid() == 0 && uid > 0 {
		if mkErr := ensureDirOwnedByUser(launchAgentsDir, uid, gid); mkErr != nil {
			return mkErr
		}
	} else if mkErr := os.MkdirAll(launchAgentsDir, 0o755); mkErr != nil {
		return mkErr
	}

	data, err := RenderDarwinAquaSessionAgentPlist(exePath)
	if err != nil {
		return err
	}
	plistPath := filepath.Join(launchAgentsDir, LaunchdSessionAgentLabel+".plist")
	if wErr := os.WriteFile(plistPath, data, 0o644); wErr != nil {
		return wErr
	}
	if os.Geteuid() == 0 && uid > 0 {
		_ = os.Chown(plistPath, uid, gid)
		_ = os.Chmod(plistPath, 0o644)
	}
	_ = EnableLaunchdJob("gui/"+u.Uid, LaunchdSessionAgentLabel)
	return nil
}

func ensureLaunchdJobRunningAfterBootstrap(domain, label string) {
	if _, running, _ := LaunchdJobInfoInDomain(domain, label); running {
		return
	}
	_, _ = runLaunchctl("kickstart", launchdDomainTarget(domain, label))
}

func bootstrapActiveConsoleSessionAgent() {
	if uid, ok := currentDarwinConsoleUID(); ok {
		if uid > 0 {
			domain := "gui/" + strconv.FormatUint(uint64(uid), 10)
			_ = EnableLaunchdJob(domain, LaunchdSessionAgentLabel)
			if plistPath := darwinSessionAgentPlistPathForUID(uid); plistPath != "" {
				_, _ = RebootstrapLaunchdJob(domain, LaunchdSessionAgentLabel, plistPath)
				ensureLaunchdJobRunningAfterBootstrap(domain, LaunchdSessionAgentLabel)
			}
		} else if fileExistsRegular(darwinLoginWindowAgentPlistPath) {
			_, _ = RebootstrapLaunchdJob("loginwindow", LaunchdLoginWindowAgentLabel, darwinLoginWindowAgentPlistPath)
			ensureLaunchdJobRunningAfterBootstrap("loginwindow", LaunchdLoginWindowAgentLabel)
		}
	}
}

func writeLegacyUserServicePlist(exePath string, cfg ServiceConfig) (string, error) {
	runArgs, err := BuildServiceRunArgs(cfg.ToInstallOptions(!cfg.DisableBootAutostart))
	if err != nil {
		return "", err
	}
	plistPath, err := legacyUserLaunchdPlistPath()
	if err != nil {
		return "", err
	}
	if mkErr := os.MkdirAll(filepath.Dir(plistPath), 0o755); mkErr != nil {
		return "", fmt.Errorf("创建 LaunchAgents 目录失败: %w", mkErr)
	}
	logPath := DefaultServiceLogPath()
	_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	bootAuto := !cfg.DisableBootAutostart
	plistBytes, err := RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:                  LaunchdAgentLabel,
		ExePath:                exePath,
		Args:                   runArgs,
		LogPath:                logPath,
		RunAtLoad:              bootAuto,
		KeepAlive:              bootAuto,
		LimitLoadToSessionType: "Aqua",
	})
	if err != nil {
		return "", err
	}
	if wErr := os.WriteFile(plistPath, plistBytes, 0o644); wErr != nil {
		return "", fmt.Errorf("写入 LaunchAgent 配置失败: %w", wErr)
	}
	if bootAuto {
		_ = EnableLaunchdAgent(LaunchdAgentLabel)
	}
	return plistPath, nil
}

func syncDarwinServicePlist(cfg ServiceConfig, explicitExe string) error {
	if isDarwinSystemDaemonInstalled() || os.Geteuid() == 0 {
		daemonExe, err := resolveDarwinSysDaemonServiceExe(explicitExe)
		if err != nil {
			return err
		}
		if os.Geteuid() != 0 {
			return fmt.Errorf("修改系统级 Daemon 启动配置需要管理员权限: %w", os.ErrPermission)
		}
		return writeDarwinSystemPlists(daemonExe, cfg)
	}
	plistPath, err := legacyUserLaunchdPlistPath()
	if err != nil {
		return err
	}
	if !fileExistsRegular(plistPath) {
		return nil
	}
	svcExe := strings.TrimSpace(explicitExe)
	if svcExe == "" {
		if raw, rErr := os.ReadFile(plistPath); rErr == nil {
			if _, progArgs, _, pErr := ParseLaunchAgentPlist(raw); pErr == nil && len(progArgs) > 0 {
				svcExe = progArgs[0]
			}
		}
	}
	if svcExe == "" {
		resolved, _, _, rErr := resolveDarwinSourceBinaryPaths("")
		if rErr != nil {
			return rErr
		}
		svcExe = resolved
	}
	_, err = writeLegacyUserServicePlist(svcExe, cfg)
	return err
}

func InstallService(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
	if opts.UserAgentOnly && os.Geteuid() != 0 {
		svcExe, _, appExeDir, err := resolveDarwinSourceBinaryPaths(opts.ServiceExePath)
		if err != nil {
			return ServiceStatusInfo{}, err
		}
		stateDir, err := ResolveServiceStateDir(opts.StateDir)
		if err != nil {
			return ServiceStatusInfo{}, err
		}
		if mkErr := os.MkdirAll(stateDir, 0o700); mkErr != nil {
			return ServiceStatusInfo{}, mkErr
		}
		opts.StateDir = stateDir
		if strings.TrimSpace(opts.DarwinAppExeDir) == "" {
			opts.DarwinAppExeDir = appExeDir
		}
		norm, err := ServiceConfigFromInstallOptions(opts).Normalized()
		if err != nil {
			return ServiceStatusInfo{}, err
		}
		if sErr := SaveServiceConfigAtomic(ServiceConfigPath(stateDir), norm); sErr != nil {
			return ServiceStatusInfo{}, fmt.Errorf("保存服务配置失败: %w", sErr)
		}
		plistPath, err := writeLegacyUserServicePlist(svcExe, norm)
		if err != nil {
			return ServiceStatusInfo{}, err
		}
		if opts.StartNow {
			if out, bErr := RebootstrapLaunchdJob(launchdDomain(), LaunchdAgentLabel, plistPath); bErr != nil {
				return ServiceStatusInfo{}, fmt.Errorf("加载 LaunchAgent 失败 (%s): %w", out, bErr)
			}
			ensureLaunchdJobRunningAfterBootstrap(launchdDomain(), LaunchdAgentLabel)
		}
		return QueryServiceStatus()
	}

	if os.Geteuid() != 0 {
		return ServiceStatusInfo{}, fmt.Errorf("安装系统级 macOS 后台服务（支持开机未登录可控）需要管理员权限: %w", os.ErrPermission)
	}

	srcSvcExe, srcStreamerExe, discoveredAppDir, err := resolveDarwinSourceBinaryPaths(opts.ServiceExePath)
	if err != nil {
		return ServiceStatusInfo{}, err
	}

	loginUser := resolveDarwinConfiguredLoginUser(opts.DefaultLoginUser)
	srcUserDir := strings.TrimSpace(opts.SourceUserStateDir)
	if srcUserDir == "" && strings.TrimSpace(opts.StateDir) != "" &&
		filepath.Clean(opts.StateDir) != filepath.Clean(DarwinSystemStateDir) {
		srcUserDir = strings.TrimSpace(opts.StateDir)
	}
	if srcUserDir == "" && loginUser != "" {
		if u, uErr := user.Lookup(loginUser); uErr == nil && u != nil {
			srcUserDir = filepath.Join(u.HomeDir, "Library", "Application Support", "ldq-remote")
		}
	}

	stateDir := DarwinSystemStateDir
	if mkErr := os.MkdirAll(stateDir, 0o751); mkErr != nil {
		return ServiceStatusInfo{}, mkErr
	}
	_ = os.Chown(stateDir, 0, macAdminGroupID)
	_ = os.Chmod(stateDir, 0o751)

	migrateUserStateToSystemDirOnce(srcUserDir, stateDir)

	sysBinDir := filepath.Join(stateDir, "bin")
	legacySysSvcExe := filepath.Join(sysBinDir, "ldq-remote-service")
	sysSvcBundleApp := filepath.Join(sysBinDir, DarwinServiceHelperAppName)
	var daemonSvcExe string

	if srcSvcApp := resolveDarwinServiceBundleAppPath(srcSvcExe); srcSvcApp != "" {
		if isDarwinUnderApplications(srcSvcApp) {
			// Run directly from the signed helper .app bundle inside /Applications/LDQ远程.app
			// so macOS TCC / Login Items displays our icon & localized name ("LDQ远程后台服务").
			daemonSvcExe = filepath.Join(srcSvcApp, "Contents", "MacOS", "ldq-remote-service")
			registerDarwinBundleWithLaunchServices(srcSvcApp)
			_ = os.Remove(legacySysSvcExe)
			_ = os.RemoveAll(sysSvcBundleApp)
		} else {
			// Portable/non-/Applications install: preserve resilience by staging the full signed
			// helper .app bundle into /Library/Application Support/ldq-remote/bin/.
			if cErr := copyDarwinAppBundleAtomic(srcSvcApp, sysSvcBundleApp); cErr != nil {
				return ServiceStatusInfo{}, fmt.Errorf("同步系统服务应用包失败: %w", cErr)
			}
			daemonSvcExe = filepath.Join(sysSvcBundleApp, "Contents", "MacOS", "ldq-remote-service")
			registerDarwinBundleWithLaunchServices(sysSvcBundleApp)
			_ = os.Remove(legacySysSvcExe)
		}
	} else {
		if cErr := copyFileAtomicMode(srcSvcExe, legacySysSvcExe, 0o755); cErr != nil {
			return ServiceStatusInfo{}, fmt.Errorf("同步系统服务二进制失败: %w", cErr)
		}
		daemonSvcExe = legacySysSvcExe
	}
	if srcStreamerExe != "" {
		sysStreamerExe := filepath.Join(sysBinDir, "ldq-remote-streamer")
		if cErr := copyFileAtomicMode(srcStreamerExe, sysStreamerExe, 0o755); cErr != nil {
			log.Printf("[service] ⚠️ 同步系统串流端二进制失败: %v", cErr)
		}
	}
	if srcTermHostExe := locateTermHostExecutable(); srcTermHostExe != "" {
		sysTermHostExe := filepath.Join(sysBinDir, "ldq-term-host")
		if cErr := copyFileAtomicMode(srcTermHostExe, sysTermHostExe, 0o755); cErr != nil {
			log.Printf("[service] ⚠️ 同步系统终端守护二进制失败: %v", cErr)
		}
	}

	selfExe, _ := os.Executable()
	appDir := resolveDarwinInstallAppDir(opts.DarwinAppExeDir, selfExe, discoveredAppDir)
	opts.StateDir = stateDir
	opts.DefaultLoginUser = loginUser
	opts.DarwinAppExeDir = appDir
	opts.UserAgentOnly = false

	norm, err := ServiceConfigFromInstallOptions(opts).Normalized()
	if err != nil {
		return ServiceStatusInfo{}, err
	}

	if isDarwinSystemSocketActive(ControlPipeName) {
		nCtx, nCancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		if NotifyServiceHostUpdating(nCtx) == nil {
			time.Sleep(180 * time.Millisecond)
		}
		nCancel()
	}
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	if sErr := SaveServiceConfigAtomic(ServiceConfigPath(stateDir), norm); sErr != nil {
		return ServiceStatusInfo{}, fmt.Errorf("保存系统服务配置失败: %w", sErr)
	}

	cleanupLegacyUserLaunchAgentForUser(loginUser, srcUserDir)

	if err := writeDarwinSystemPlists(daemonSvcExe, norm); err != nil {
		return ServiceStatusInfo{}, err
	}

	if opts.StartNow {
		if out, bErr := RebootstrapLaunchdJob(launchdSystemDomain(), LaunchdAgentLabel, darwinSystemDaemonPlistPath); bErr != nil {
			return ServiceStatusInfo{}, fmt.Errorf("加载系统 LaunchDaemon 失败 (%s): %w", out, bErr)
		}
		ensureLaunchdJobRunningAfterBootstrap(launchdSystemDomain(), LaunchdAgentLabel)
		bootstrapActiveConsoleSessionAgent()
	}

	return QueryServiceStatus()
}

func UninstallService() error {
	if isDarwinSystemDaemonInstalled() || isDarwinSessionAgentInstalled() {
		if os.Geteuid() != 0 {
			return fmt.Errorf("卸载系统级 macOS 服务需要管理员权限: %w", os.ErrPermission)
		}
		if uid, ok := currentDarwinConsoleUID(); ok && uid > 0 {
			uidStr := strconv.FormatUint(uint64(uid), 10)
			_, _ = runLaunchctl("bootout", "gui/"+uidStr+"/"+LaunchdSessionAgentLabel)
			if u, uErr := user.LookupId(uidStr); uErr == nil && u != nil && u.HomeDir != "" {
				_ = os.Remove(filepath.Join(u.HomeDir, "Library", "LaunchAgents", LaunchdSessionAgentLabel+".plist"))
			}
		}
		if loginUser := resolveDarwinConfiguredLoginUser(""); loginUser != "" {
			if u, uErr := user.Lookup(loginUser); uErr == nil && u != nil {
				_, _ = runLaunchctl("bootout", "gui/"+u.Uid+"/"+LaunchdSessionAgentLabel)
				_ = os.Remove(filepath.Join(u.HomeDir, "Library", "LaunchAgents", LaunchdSessionAgentLabel+".plist"))
			}
		}
		_, _ = runLaunchctl("bootout", "loginwindow/"+LaunchdLoginWindowAgentLabel)
		_, _ = runLaunchctl("bootout", launchdDomainTarget(launchdSystemDomain(), LaunchdAgentLabel))
		if rmErr := os.Remove(darwinLoginWindowAgentPlistPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("删除 LoginWindow LaunchAgent 配置失败: %w", rmErr)
		}
		if rmErr := os.Remove(darwinSystemSessionAgentPlistPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("删除遗留会话 LaunchAgent 配置失败: %w", rmErr)
		}
		if rmErr := os.Remove(darwinSystemDaemonPlistPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("删除系统 LaunchDaemon 配置失败: %w", rmErr)
		}
		return nil
	}

	plistPath, err := legacyUserLaunchdPlistPath()
	if err != nil {
		return err
	}
	_, _ = runLaunchctl("bootout", launchdTargetForLabel(LaunchdAgentLabel))
	if rmErr := os.Remove(plistPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return fmt.Errorf("删除 LaunchAgent 配置失败: %w", rmErr)
	}
	return nil
}

func isDarwinSessionAgentInstalled() bool {
	return fileExistsRegular(darwinLoginWindowAgentPlistPath) || fileExistsRegular(darwinSystemSessionAgentPlistPath)
}

func StartInstalledService() (ServiceStatusInfo, error) {
	if isDarwinSystemDaemonInstalled() {
		if os.Geteuid() != 0 {
			return ServiceStatusInfo{}, fmt.Errorf("启动系统级 macOS 服务需要管理员权限: %w", os.ErrPermission)
		}
		sysTarget := launchdDomainTarget(launchdSystemDomain(), LaunchdAgentLabel)
		_ = EnableLaunchdJob(launchdSystemDomain(), LaunchdAgentLabel)
		if loaded, _, _ := LaunchdJobInfoInDomain(launchdSystemDomain(), LaunchdAgentLabel); !loaded {
			if out, bErr := BootstrapLaunchdJobWithRetry(launchdSystemDomain(), LaunchdAgentLabel, darwinSystemDaemonPlistPath); bErr != nil {
				return ServiceStatusInfo{}, fmt.Errorf("启动系统 LaunchDaemon 失败 (%s): %w", out, bErr)
			}
		}
		_, _ = runLaunchctl("kickstart", "-k", sysTarget)
		bootstrapActiveConsoleSessionAgent()
		return QueryServiceStatus()
	}

	plistPath, err := legacyUserLaunchdPlistPath()
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	if !fileExistsRegular(plistPath) {
		return ServiceStatusInfo{}, fmt.Errorf("未安装 macOS 后台服务 (%s)", plistPath)
	}
	_ = EnableLaunchdAgent(LaunchdAgentLabel)
	if loaded, _, _ := LaunchdJobInfo(LaunchdAgentLabel); !loaded {
		if out, bErr := BootstrapLaunchdJobWithRetry(launchdDomain(), LaunchdAgentLabel, plistPath); bErr != nil {
			return ServiceStatusInfo{}, fmt.Errorf("启动 LaunchAgent 失败 (%s): %w", out, bErr)
		}
	}
	_, _ = runLaunchctl("kickstart", "-k", launchdTargetForLabel(LaunchdAgentLabel))
	return QueryServiceStatus()
}

func SetInstalledServiceAutostart(enabled bool) error {
	info, err := QueryServiceStatus()
	if err != nil {
		return err
	}
	if !info.Installed {
		return errors.New("请先保存并配置一次本机被控服务，再切换开机自启")
	}
	if isDarwinSystemDaemonInstalled() && os.Geteuid() != 0 {
		return fmt.Errorf("修改系统级 macOS 服务开机自启需要管理员权限: %w", os.ErrPermission)
	}
	cfg := ResolveInstalledServiceConfig(info)
	if cfg.ServerAddr == "" {
		return errors.New("服务配置不完整，请先在控制台应用一次配置")
	}
	cfg.DisableBootAutostart = !enabled
	norm, err := cfg.Normalized()
	if err != nil {
		return err
	}
	if err := SaveServiceConfigAtomic(ServiceConfigPath(norm.StateDir), norm); err != nil {
		return fmt.Errorf("保存服务配置失败: %w", err)
	}
	return syncDarwinServicePlist(norm, "")
}

func StopInstalledService() error {
	if isDarwinSystemDaemonInstalled() {
		if os.Geteuid() != 0 {
			return fmt.Errorf("停止系统级 macOS 服务需要管理员权限: %w", os.ErrPermission)
		}
		wasLoaded, _, _ := LaunchdJobInfoInDomain(launchdSystemDomain(), LaunchdAgentLabel)
		sysTarget := launchdDomainTarget(launchdSystemDomain(), LaunchdAgentLabel)
		_, err := runLaunchctl("bootout", sysTarget)
		waitLaunchdJobUnloaded(launchdSystemDomain(), LaunchdAgentLabel, wasLoaded, 5*time.Second)
		if err != nil {
			if loaded, _, _ := LaunchdJobInfoInDomain(launchdSystemDomain(), LaunchdAgentLabel); !loaded {
				return nil
			}
			return err
		}
		return nil
	}

	wasLoaded, _, _ := LaunchdJobInfo(LaunchdAgentLabel)
	_, err := runLaunchctl("bootout", launchdTargetForLabel(LaunchdAgentLabel))
	waitLaunchdJobUnloaded(launchdDomain(), LaunchdAgentLabel, wasLoaded, 5*time.Second)
	if err != nil {
		if loaded, _, _ := LaunchdJobInfo(LaunchdAgentLabel); !loaded {
			return nil
		}
		return err
	}
	return nil
}

func RestartInstalledService() (ServiceStatusInfo, error) {
	if err := StopInstalledService(); err != nil {
		return ServiceStatusInfo{}, err
	}
	time.Sleep(150 * time.Millisecond)
	return StartInstalledService()
}

func QueryServiceStatus() (ServiceStatusInfo, error) {
	if isDarwinSystemDaemonInstalled() {
		info := ServiceStatusInfo{
			Name:      LaunchdAgentLabel,
			Installed: true,
			LogPath:   DarwinSystemLogPath,
			StartType: "系统级自启 (开机未登录可控)",
		}
		raw, _ := os.ReadFile(darwinSystemDaemonPlistPath)
		var delayedBoot bool
		if diskCfg, dErr := LoadServiceConfig(ServiceConfigPath(DarwinSystemStateDir)); dErr == nil {
			delayedBoot = diskCfg.DelayedAutoStart
		}
		if len(raw) > 0 {
			if meta, pErr := ParseLaunchAgentPlistFull(raw); pErr == nil {
				info.BinaryPath = FormatServiceCommandLine(meta.ProgramArgs)
				if meta.LogPath != "" {
					info.LogPath = meta.LogPath
				}
				if IsLaunchdJobDisabledInDomain(launchdSystemDomain(), LaunchdAgentLabel) {
					info.StartType = "已禁用 (系统级 Daemon)"
				} else if meta.HasRunAtLoad && !meta.RunAtLoad {
					info.StartType = "手动启动 (系统级 Daemon)"
				} else if delayedBoot {
					info.StartType = "系统级延迟自启 (开机未登录可控)"
				}
			}
		} else if IsLaunchdJobDisabledInDomain(launchdSystemDomain(), LaunchdAgentLabel) {
			info.StartType = "已禁用 (系统级 Daemon)"
		}
		if _, running, _ := LaunchdJobInfoInDomain(launchdSystemDomain(), LaunchdAgentLabel); running {
			info.State = "运行中"
		} else {
			info.State = "已停止"
		}
		return info, nil
	}

	plistPath, err := legacyUserLaunchdPlistPath()
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	info := ServiceStatusInfo{
		Name:    LaunchdAgentLabel,
		LogPath: DefaultServiceLogPath(),
	}
	raw, readErr := os.ReadFile(plistPath)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			info.State = "未安装"
			return info, nil
		}
		return ServiceStatusInfo{}, readErr
	}
	info.Installed = true
	info.StartType = "登录自启 (仅登录后 · LaunchAgent)"
	var delayedBoot bool
	if stateDir, sErr := ResolveServiceStateDir(""); sErr == nil {
		if diskCfg, dErr := LoadServiceConfig(ServiceConfigPath(stateDir)); dErr == nil {
			delayedBoot = diskCfg.DelayedAutoStart
		}
	}
	if meta, pErr := ParseLaunchAgentPlistFull(raw); pErr == nil {
		info.BinaryPath = FormatServiceCommandLine(meta.ProgramArgs)
		if meta.LogPath != "" {
			info.LogPath = meta.LogPath
		}
		if IsLaunchdJobDisabled(LaunchdAgentLabel) {
			info.StartType = "已禁用 (LaunchAgent)"
		} else if meta.HasRunAtLoad && !meta.RunAtLoad {
			info.StartType = "手动启动 (LaunchAgent)"
		} else if delayedBoot {
			info.StartType = "延迟登录自启 (仅登录后 · LaunchAgent)"
		}
	} else if IsLaunchdJobDisabled(LaunchdAgentLabel) {
		info.StartType = "已禁用 (LaunchAgent)"
	}
	if _, running, _ := LaunchdJobInfo(LaunchdAgentLabel); running {
		info.State = "运行中"
	} else {
		info.State = "已停止"
	}
	return info, nil
}

type darwinSvcHandler struct {
	configWriteMu sync.Mutex
	mu            sync.RWMutex
	cfg           ServiceConfig
	configPath  string
	hostRunning bool
	activeHost  *HostService
	bridge      *DarwinSessionBridge
	reloadCh    chan struct{}
}

func (h *darwinSvcHandler) currentConfig() (ServiceConfig, string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cfg, h.configPath
}

func (h *darwinSvcHandler) applyConfigRuntimeDelta(norm, curCfg ServiceConfig) {
	if !ServiceRuntimeConfigEqual(norm, curCfg) {
		if host := h.getActiveHost(); host != nil && ServiceConfigOnlyRelaysChanged(norm, curCfg) {
			effRelays := ResolveEffectiveRelayEntries(norm.RelayServers, norm.ServerAddr, norm.ServerToken, norm.Token, 34880)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := host.UpdateRelayServers(ctx, effRelays)
			cancel()
			if err != nil {
				log.Printf("[service] ⚠️ 节点列表无缝热更新失败，回退重建宿主: %v", err)
				h.triggerReload()
			} else if norm.LocalClientFingerprint != "" {
				host.SetHostClientFingerprint(norm.LocalClientFingerprint)
			}
			return
		}
		h.triggerReload()
		return
	}
	if host := h.getActiveHost(); host != nil && norm.LocalClientFingerprint != "" {
		host.SetHostClientFingerprint(norm.LocalClientFingerprint)
	}
}

func (h *darwinSvcHandler) applyFreeP2PRelays(ctx context.Context, nextRelays []RelayServerEntry, _ string) error {
	h.configWriteMu.Lock()
	curCfg, cfgPath := h.currentConfig()
	effCur := ResolveEffectiveRelayEntries(curCfg.RelayServers, curCfg.ServerAddr, curCfg.ServerToken, curCfg.Token, 34880)
	if !HasFreeP2PRelayServerEntries(effCur) || RelayServerEntriesEqual(effCur, nextRelays) {
		h.configWriteMu.Unlock()
		return nil
	}
	norm, err := ApplyRelayServersToServiceConfig(curCfg, nextRelays)
	if err != nil {
		h.configWriteMu.Unlock()
		return err
	}
	if strings.TrimSpace(cfgPath) == "" {
		cfgPath = ServiceConfigPath(norm.StateDir)
	}
	if err := SaveServiceConfigAtomic(cfgPath, norm); err != nil {
		h.configWriteMu.Unlock()
		return err
	}
	h.mu.Lock()
	h.cfg = norm
	h.configPath = cfgPath
	if h.bridge != nil {
		h.bridge.UpdateMeta(norm.DefaultLoginUser, norm.DarwinAppExeDir)
	}
	h.mu.Unlock()
	h.configWriteMu.Unlock()

	if sErr := syncDarwinServicePlist(norm, ""); sErr != nil {
		log.Printf("[service] ⚠️ 同步 macOS 启动配置失败: %v", sErr)
	}
	if host := h.getActiveHost(); host != nil {
		updCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err := host.UpdateRelayServers(updCtx, norm.RelayServers); err != nil {
			return err
		}
	}
	return nil
}

func (h *darwinSvcHandler) triggerReload() {
	select {
	case h.reloadCh <- struct{}{}:
	default:
	}
}

func (h *darwinSvcHandler) getActiveHost() *HostService {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.activeHost
}

func (h *darwinSvcHandler) buildStatusReply(logLines int) PipeStatusReply {
	cfg, cfgPath := h.currentConfig()
	logPath := DefaultServiceLogPath()
	lines, _ := ReadLastLogLines(logPath, logLines)

	var hostFP string
	if cfg.StateDir != "" {
		if id, err := LoadOrCreateIdentity(HostIdentityFilePath(cfg.StateDir), "ldq-rdp-host-"+cfg.Room); err == nil {
			hostFP = id.Fingerprint
		}
	}

	h.mu.RLock()
	hostRunning := h.hostRunning
	host := h.activeHost
	h.mu.RUnlock()

	var pairing *PairingStatusReply
	var extendStatus *ExtendDisplayStatusReply
	var activeFilePeers []FilePeerSummary
	var activeControllers []RemoteControllerInfo
	var activeTerminals []TerminalSessionInfo
	remoteControlled := false
	if hostRunning && host != nil {
		st := host.PairingStatus()
		pairing = &st
		ext := host.ExtendDisplayStatus()
		extendStatus = &ext
		remoteControlled = host.IsRemoteControlled()
		activeControllers = host.SnapshotControlStatus()
		activeFilePeers = host.ActiveFilePeers()
		activeTerminals = host.ActiveTerminalSessions()
	}

	return PipeStatusReply{
		PipeReachable:         true,
		ServiceRunning:        true,
		HostRunning:           hostRunning,
		RemoteControlled:      remoteControlled,
		ActiveControllers:     activeControllers,
		ActiveSessionID:       currentConsoleSessionID(),
		HostName:              DefaultHostDisplayName(),
		StateDir:              cfg.StateDir,
		ConfigPath:            cfgPath,
		LogPath:               logPath,
		HostFingerprint:       hostFP,
		HostShortFP:           ShortFingerprint(hostFP),
		Config:                cfg,
		TokenConfigured:       strings.TrimSpace(cfg.Token) != "",
		ServerTokenConfigured: strings.TrimSpace(cfg.ServerToken) != "",
		AuthorizedClients:     BuildAuthorizedClientList(cfg),
		PendingUnpairs:        LoadPendingUnpairs(cfg.StateDir),
		Pairing:               pairing,
		ExtendDisplay:         extendStatus,
		ActiveFilePeers:        activeFilePeers,
		ActiveTerminalSessions: activeTerminals,
		RecentLogs:             lines,
		UpdatedAtUnixMs:       time.Now().UnixMilli(),
	}
}

func (h *darwinSvcHandler) HandleControlPipeRequest(req PipeRequest) PipeResponse {
	switch req.Action {
	case PipeActionPing, PipeActionGetStatus:
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionApplyConfig:
		if req.Config == nil {
			return PipeResponse{OK: false, Error: "缺少 config 参数"}
		}
		h.configWriteMu.Lock()
		curCfg, _ := h.currentConfig()
		incoming := *req.Config
		PreserveRedactedConfigSecrets(&incoming, curCfg, req.PreserveEmptyToken, req.PreserveEmptyServerToken, req.PreserveEmptyRelayAddrs)
		if strings.TrimSpace(incoming.StateDir) == "" || (os.Geteuid() == 0 && filepath.Clean(curCfg.StateDir) == filepath.Clean(DarwinSystemStateDir)) {
			incoming.StateDir = curCfg.StateDir
		}
		if strings.TrimSpace(incoming.DefaultLoginUser) == "" {
			incoming.DefaultLoginUser = curCfg.DefaultLoginUser
		}
		if strings.TrimSpace(incoming.DarwinAppExeDir) == "" {
			incoming.DarwinAppExeDir = curCfg.DarwinAppExeDir
		}
		norm, err := incoming.Normalized()
		if err != nil {
			h.configWriteMu.Unlock()
			return PipeResponse{OK: false, Error: err.Error()}
		}
		cfgPath := ServiceConfigPath(norm.StateDir)
		if err := SaveServiceConfigAtomic(cfgPath, norm); err != nil {
			h.configWriteMu.Unlock()
			return PipeResponse{OK: false, Error: fmt.Sprintf("保存配置失败: %v", err)}
		}
		h.mu.Lock()
		h.cfg = norm
		h.configPath = cfgPath
		if h.bridge != nil {
			h.bridge.UpdateMeta(norm.DefaultLoginUser, norm.DarwinAppExeDir)
		}
		h.mu.Unlock()
		h.configWriteMu.Unlock()
		if sErr := syncDarwinServicePlist(norm, ""); sErr != nil {
			log.Printf("[service] ⚠️ 同步 macOS 启动配置失败: %v", sErr)
		}
		h.applyConfigRuntimeDelta(norm, curCfg)
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionLaunchDesktopTray:
		var args []string
		if !req.ShowWindow {
			args = []string{"-minimized"}
		}
		if lErr := LaunchDesktopDetached(args); lErr != nil {
			return PipeResponse{OK: false, Error: lErr.Error()}
		}
		return PipeResponse{OK: true}

	case PipeActionRestartHost:
		h.triggerReload()
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionRestoreDisplays:
		if err := RestorePhysicalDisplaysViaStreamer(); err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		return PipeResponse{OK: true}

	case PipeActionUnpinClient:
		targetFP := NormalizeFingerprint(req.Fingerprint)
		if len(targetFP) != 64 {
			return PipeResponse{OK: false, Error: "无效的 SHA-256 指纹"}
		}
		curCfg, cfgPath := h.currentConfig()
		store := NewTrustedClientStore(AuthorizedClientsFilePath(curCfg.StateDir), curCfg.AllowClients)
		removedDyn := store.UnpinWithOptions(targetFP, !req.SkipTombstone)
		removedStatic := false
		filtered := make([]string, 0, len(curCfg.AllowClients))
		for _, fp := range curCfg.AllowClients {
			if NormalizeFingerprint(fp) == targetFP {
				removedStatic = true
				continue
			}
			filtered = append(filtered, fp)
		}
		if removedStatic {
			curCfg.AllowClients = filtered
			_ = SaveServiceConfigAtomic(cfgPath, curCfg)
			h.mu.Lock()
			h.cfg = curCfg
			h.mu.Unlock()
			h.triggerReload()
		} else if removedDyn || !req.SkipTombstone {
			if host := h.getActiveHost(); host != nil {
				host.SyncTrustedClients()
			}
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionAckPendingUnpairs:
		curCfg, _ := h.currentConfig()
		executeServiceAckPendingUnpairs(curCfg, h.getActiveHost(), req)
		return PipeResponse{OK: true}

	case PipeActionSetPeerPunchStrength:
		curCfg, _ := h.currentConfig()
		if ok, errMsg := executeServiceSetPeerPunchStrength(curCfg, h.getActiveHost(), req); !ok {
			return PipeResponse{OK: false, Error: errMsg}
		}
		return PipeResponse{OK: true}

	case PipeActionRenameClient:
		targetFP := NormalizeFingerprint(req.Fingerprint)
		cleanName := SanitizeDeviceName(req.ClientName)
		if len(targetFP) != 64 || cleanName == "" {
			return PipeResponse{OK: false, Error: "无效设备指纹或设备名称为空"}
		}
		curCfg, _ := h.currentConfig()
		store := NewTrustedClientStore(AuthorizedClientsFilePath(curCfg.StateDir), curCfg.AllowClients)
		if !store.UpdateMetadata(targetFP, cleanName, req.ClientDeviceType, req.UpdateDeviceType) {
			return PipeResponse{OK: false, Error: "未找到该已授权设备"}
		}
		if host := h.getActiveHost(); host != nil {
			host.SyncTrustedClients()
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionSetClientControl:
		curCfg, _ := h.currentConfig()
		if ok, errMsg := executeServiceSetClientControl(curCfg, h.getActiveHost(), req); !ok {
			return PipeResponse{OK: false, Error: errMsg}
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionSetClientIdleAccess:
		curCfg, _ := h.currentConfig()
		if ok, errMsg := executeServiceSetClientIdleAccess(curCfg, h.getActiveHost(), req); !ok {
			return PipeResponse{OK: false, Error: errMsg}
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionSetClientIdleTerminal:
		curCfg, _ := h.currentConfig()
		if ok, errMsg := executeServiceSetClientIdleTerminal(curCfg, h.getActiveHost(), req); !ok {
			return PipeResponse{OK: false, Error: errMsg}
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionTerminalKill, PipeActionTerminalRename, PipeActionTerminalReorder:
		if host := h.getActiveHost(); host != nil {
			resp := host.HandleControlPipeRequest(req)
			if !resp.OK {
				return resp
			}
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionSyncLocalClientFP:
		curCfg, cfgPath := h.currentConfig()
		_ = syncServiceLocalClientFP(&curCfg, cfgPath, h.getActiveHost(), req.ClientFingerprint, func(updated ServiceConfig) {
			h.mu.Lock()
			h.cfg = updated
			h.mu.Unlock()
		})
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionPairOutbound:
		curCfg, cfgPath := h.currentConfig()
		_ = syncServiceLocalClientFP(&curCfg, cfgPath, h.getActiveHost(), req.ClientFingerprint, func(updated ServiceConfig) {
			h.mu.Lock()
			h.cfg = updated
			h.mu.Unlock()
		})
		resp := executeServicePairOutbound(curCfg, h.getActiveHost(), req)
		if resp.OK {
			reply := h.buildStatusReply(req.LogLines)
			resp.Status = &reply
		}
		return resp

	case PipeActionStartPairing:
		curCfg, cfgPath := h.currentConfig()
		_ = syncServiceLocalClientFP(&curCfg, cfgPath, h.getActiveHost(), req.ClientFingerprint, func(updated ServiceConfig) {
			h.mu.Lock()
			h.cfg = updated
			h.mu.Unlock()
		})
		if strings.TrimSpace(curCfg.Token) == "" {
			if genTok, tokErr := LoadOrCreateHostToken(HostTokenFilePath(curCfg.StateDir)); tokErr == nil {
				curCfg.Token = genTok
				_ = SaveServiceConfigAtomic(cfgPath, curCfg)
				h.mu.Lock()
				h.cfg = curCfg
				h.mu.Unlock()
				h.triggerReload()
				time.Sleep(250 * time.Millisecond)
			}
		}
		host := h.getActiveHost()
		if host == nil {
			return PipeResponse{OK: false, Error: "被控服务尚未就绪"}
		}
		if strings.TrimSpace(req.ClientFingerprint) == "" && curCfg.LocalClientFingerprint != "" {
			req.ClientFingerprint = curCfg.LocalClientFingerprint
		}
		resp := host.HandleControlPipeRequest(req)
		reply := h.buildStatusReply(req.LogLines)
		reply.Pairing = resp.Pairing
		resp.Status = &reply
		return resp

	case PipeActionCancelPairing, PipeActionGetPairing:
		host := h.getActiveHost()
		if host == nil {
			return PipeResponse{OK: false, Error: "被控服务尚未就绪"}
		}
		resp := host.HandleControlPipeRequest(req)
		reply := h.buildStatusReply(req.LogLines)
		if resp.Pairing != nil {
			reply.Pairing = resp.Pairing
		}
		resp.Status = &reply
		return resp

	case PipeActionKickController:
		if host := h.getActiveHost(); host != nil {
			resp := host.HandleControlPipeRequest(req)
			if !resp.OK {
				return resp
			}
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionSyncClients, PipeActionHostUpdating,
		PipeActionExtendStatus, PipeActionExtendConnect, PipeActionExtendUpdate, PipeActionExtendDisconnect,
		PipeActionFilePeers, PipeActionFileRoots, PipeActionFileList,
		PipeActionFileMkdir, PipeActionFileRename, PipeActionFileDelete,
		PipeActionFileStartTransfer, PipeActionFileCancelTransfer, PipeActionFileRetryTransfer,
		PipeActionFileClearTransfers, PipeActionFileTransfers,
		PipeActionForwardSyncClientListeners, PipeActionForwardLoopTrace:
		host := h.getActiveHost()
		if host == nil {
			return PipeResponse{OK: false, Error: "被控服务尚未就绪"}
		}
		return host.HandleControlPipeRequest(req)

	default:
		return PipeResponse{OK: false, Error: fmt.Sprintf("macOS 服务暂不支持控制动作: %s", req.Action)}
	}
}

func RunService(hostArgs []string) error {
	defer EnableHostRealtimeScheduling()()
	parsed := ServiceConfigFromInstallOptions(ParseServiceRunArgs(hostArgs))
	stateDir, err := ResolveServiceStateDir(parsed.StateDir)
	if err != nil {
		return err
	}
	parsed.StateDir = stateDir
	cfgPath := ServiceConfigPath(stateDir)
	if diskCfg, dErr := LoadServiceConfig(cfgPath); dErr == nil {
		parsed = diskCfg
		if parsed.StateDir == "" {
			parsed.StateDir = stateDir
		}
	}
	norm, err := parsed.Normalized()
	if err != nil {
		return err
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	var bridge *DarwinSessionBridge
	if os.Geteuid() == 0 {
		var bErr error
		bridge, bErr = StartDarwinSessionBridge(ctx, norm.DefaultLoginUser, norm.DarwinAppExeDir)
		if bErr != nil {
			log.Printf("[service] ⚠️ 启动 macOS 会话桥接服务失败: %v", bErr)
		} else {
			defer bridge.Stop()
		}
	}

	handler := &darwinSvcHandler{
		cfg:        norm,
		configPath: cfgPath,
		bridge:     bridge,
		reloadCh:   make(chan struct{}, 4),
	}

	stopCtl, ctlErr := StartControlPipeServer(ctx, ControlPipeName, handler)
	if ctlErr != nil {
		return ctlErr
	}
	defer stopCtl()

	if stopStatus, stErr := StartStatusPipeServer(ctx, StatusPipeName, NewRedactedStatusPipeHandler(handler)); stErr == nil {
		defer stopStatus()
	} else {
		log.Printf("[service] ⚠️ 状态只读通道启动失败: %v", stErr)
	}
	go RunServiceFreeP2PAutoSyncLoop(ctx, ServiceFreeP2PSyncOptions{
		GetConfig:   handler.currentConfig,
		ApplyRelays: handler.applyFreeP2PRelays,
	})

	// Watch /dev/console ownership transitions (LoginWindow <-> Aqua) so active Remote Desktop
	// sessions rebind cleanly to the new interactive session without dropping QUIC tunnels.
	if os.Geteuid() == 0 {
		go func() {
			lastUID, hasLast := currentDarwinConsoleUID()
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					curUID, ok := currentDarwinConsoleUID()
					if !ok {
						continue
					}
					if !hasLast {
						lastUID = curUID
						hasLast = true
						continue
					}
					if curUID != lastUID {
						prevUID := lastUID
						prevSID := darwinSessionIDForConsoleUID(prevUID)
						newSID := darwinSessionIDForConsoleUID(curUID)
						lastUID = curUID
						log.Printf("[service] 🔄 控制台会话切换 (uid %d/sid %d -> uid %d/sid %d)，无缝迁移串流捕获端...",
							prevUID, prevSID, curUID, newSID)
						if curUID > 0 {
							bootstrapActiveConsoleSessionAgent()
						}
						if host := handler.getActiveHost(); host != nil {
							go host.NotifyConsoleSessionChanged()
						}
					}
				}
			}
		}()
	}

	waitDarwinBootNetworkIfDelayed(ctx, norm, handler.reloadCh)

	for {
		if ctx.Err() != nil {
			return nil
		}
		curCfg, _ := handler.currentConfig()
		hostCtx, hostCancel := context.WithCancel(ctx)
		hostSvc, hErr := StartHost(HostConfig{
			ServerAddr:          curCfg.ServerAddr,
			RelayServers:        append([]RelayServerEntry(nil), curCfg.RelayServers...),
			Room:                curCfg.Room,
			Token:               curCfg.Token,
			ServerToken:         curCfg.ServerToken,
			TargetAddr:          curCfg.TargetAddr,
			StreamTargetAddr:    curCfg.StreamTargetAddr,
			DisableAutoStreamer:     curCfg.DisableAutoStreamer,
			DisableOverlayDiscovery: curCfg.DisableOverlayDiscovery,
			BindIP:                  curCfg.BindIP,
			UseUPnP:             curCfg.UseUPnP,
			StateDir:              curCfg.StateDir,
			AllowClients:          append([]string(nil), curCfg.AllowClients...),
			StrictMTLS:            curCfg.StrictMTLS,
			AutoPinClients:        curCfg.AutoPinClients,
			HostClientFingerprint: curCfg.LocalClientFingerprint,
			InServiceMode:         true,
		})
		if hErr != nil {
			hostCancel()
			log.Printf("[service] ⚠️ 启动 macOS Host 失败: %v", hErr)
			select {
			case <-ctx.Done():
				return nil
			case <-handler.reloadCh:
				continue
			case <-time.After(3 * time.Second):
				continue
			}
		}

		handler.mu.Lock()
		handler.activeHost = hostSvc
		handler.hostRunning = true
		handler.mu.Unlock()

		runDone := make(chan error, 1)
		go func() {
			runDone <- hostSvc.Run(hostCtx)
		}()

		select {
		case <-ctx.Done():
			hostCancel()
			_ = hostSvc.Close()
			<-runDone
			handler.mu.Lock()
			handler.hostRunning = false
			handler.activeHost = nil
			handler.mu.Unlock()
			return nil

		case <-handler.reloadCh:
			hostCancel()
			_ = hostSvc.Close()
			<-runDone
			handler.mu.Lock()
			handler.hostRunning = false
			handler.activeHost = nil
			handler.mu.Unlock()

		case rErr := <-runDone:
			hostCancel()
			_ = hostSvc.Close()
			handler.mu.Lock()
			handler.hostRunning = false
			handler.activeHost = nil
			handler.mu.Unlock()
			if rErr != nil && ctx.Err() == nil {
				log.Printf("[service] ⚠️ macOS Host 退出 (%v)，3 秒后重启", rErr)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-handler.reloadCh:
			case <-time.After(3 * time.Second):
			}
		}
	}
}

func WatchStopEventHandle(_ context.Context, _ uint64, _ context.CancelFunc) {}

func WatchSignalEventHandle(_ context.Context, _ uint64, _ func()) {}

func SignalEventHandle(_ uint64) error {
	return errors.New("event handles are only supported on Windows")
}

func CleanupStaleUserStreamer() {}

func LaunchDesktopDetached(args []string) error {
	selfExe, err := os.Executable()
	if err != nil {
		return err
	}
	if abs, aErr := filepath.Abs(selfExe); aErr == nil {
		selfExe = abs
	}
	dir := filepath.Dir(selfExe)
	candDirs := make([]string, 0, 4)
	if mainMacOS := resolveDarwinMainAppMacOSDir(selfExe); mainMacOS != "" {
		candDirs = append(candDirs, mainMacOS)
	}
	candDirs = append(candDirs, dir)
	if cfg, cErr := LoadServiceConfig(ServiceConfigPath(DarwinSystemStateDir)); cErr == nil && cfg.DarwinAppExeDir != "" {
		candDirs = append(candDirs, cfg.DarwinAppExeDir)
	}
	candDirs = append(candDirs, "/Applications/LDQ远程.app/Contents/MacOS")

	guiExe := ""
	for _, d := range candDirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		for _, name := range []string{"ldq-remote", "ldq-remote-darwin-arm64", "ldq-remote-darwin-amd64"} {
			cand := filepath.Join(d, name)
			if fileExistsRegular(cand) {
				guiExe = cand
				break
			}
		}
		if guiExe != "" {
			break
		}
	}
	if guiExe == "" {
		return fmt.Errorf("未找到桌面控制台二进制 (%s/ldq-remote)", dir)
	}
	cmd := exec.Command(guiExe, args...)
	cmd.Dir = filepath.Dir(guiExe)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 macOS 桌面控制台失败: %w", err)
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func macSystemUptime() (time.Duration, bool) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil || tv == nil || tv.Sec <= 0 {
		return 0, false
	}
	bootAt := time.Unix(int64(tv.Sec), int64(tv.Usec)*1000)
	up := time.Since(bootAt)
	if up < 0 {
		return 0, false
	}
	return up, true
}

func hasReadyDarwinPhysicalIP() bool {
	ifaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualInterfaceName(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet == nil || ipNet.IP == nil {
				continue
			}
			ip := ipNet.IP
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			if ip.To4() != nil || (ip.IsGlobalUnicast() && !ip.IsPrivate()) {
				return true
			}
		}
	}
	return false
}

func waitDarwinBootNetworkIfDelayed(ctx context.Context, cfg ServiceConfig, reloadCh <-chan struct{}) {
	if !cfg.DelayedAutoStart {
		return
	}
	uptime, ok := macSystemUptime()
	if !ok || uptime >= 45*time.Second {
		return
	}
	if hasReadyDarwinPhysicalIP() {
		return
	}
	log.Printf("[service] ⏳ 系统刚开机 (uptime=%s) 且已启用延迟启动，等待物理网卡就绪后再上线...", uptime.Round(time.Second))
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-reloadCh:
			return
		case <-deadline.C:
			return
		case <-ticker.C:
			if hasReadyDarwinPhysicalIP() {
				return
			}
		}
	}
}
