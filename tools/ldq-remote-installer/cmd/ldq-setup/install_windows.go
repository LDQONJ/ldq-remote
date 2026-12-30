//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	installer "com.ldq/ldq-installer"
	"com.ldq/ldq-tunnel/winupdate"
)

type SetupInstallConfig struct {
	Package           *installer.OpenedPackage
	InstallDir        string
	CreateDesktopIcon bool
	EnableAutostart   bool
	AddToPath         bool
	InstallVBCable    bool
	Silent            bool
	LaunchAfter       bool
	LaunchMinimized   bool
	NoRestart         bool
	LogPath           string
}

var ErrInstallCancelled = errors.New("已取消安装")

func isCancelled(cancelCh <-chan struct{}) bool {
	if cancelCh == nil {
		return false
	}
	select {
	case <-cancelCh:
		return true
	default:
		return false
	}
}

func RunSetupInstall(cfg SetupInstallConfig, cancelCh <-chan struct{}, emit func(winupdate.ProgressUpdate)) (bool, string, error) {
	logger := winupdate.OpenLogger(cfg.LogPath)
	defer logger.Close()

	appDir := strings.TrimRight(strings.TrimSpace(cfg.InstallDir), `\/`)
	if appDir == "" {
		appDir = winupdate.DetectDefaultInstallDir()
	}
	if abs, err := filepath.Abs(appDir); err == nil {
		appDir = abs
	}

	report := func(stage, detail string, pct int, cutover bool) {
		logger.Logf("[%d%%] %s: %s", pct, stage, detail)
		if emit != nil {
			emit(winupdate.ProgressUpdate{
				Stage:         stage,
				Detail:        detail,
				Percent:       pct,
				CutoverActive: cutover,
				LogPath:       logger.Path,
			})
		}
	}

	fail := func(err error, warning string) (bool, string, error) {
		logger.Logf("安装失败: %v", err)
		if emit != nil {
			emit(winupdate.ProgressUpdate{
				Stage:   "安装未完成",
				Detail:  err.Error(),
				Percent: 100,
				Done:    true,
				Warning: warning,
				Err:     err,
				LogPath: logger.Path,
			})
		}
		return false, logger.Path, err
	}

	pkg := cfg.Package
	if pkg == nil {
		return fail(errors.New("安装包载荷未加载"), "")
	}

	logger.Logf("=== 开始安装 %s %s (%s) -> %s (silent=%v) ===",
		winupdate.AppDisplayName, pkg.Manifest.VersionTag, pkg.Manifest.Arch, appDir, cfg.Silent)

	// 1. Validate directory & disk space before touching anything.
	report("准备中", "校验目标目录", 4, false)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return fail(fmt.Errorf("无法创建安装目录 %s: %w", appDir, err), "")
	}
	requiredSpace := uint64(pkg.Manifest.TotalSize) * 3
	if requiredSpace < 128<<20 {
		requiredSpace = 128 << 20
	}
	if freeBytes, err := winupdate.GetFreeDiskBytes(appDir); err == nil && freeBytes < requiredSpace {
		return fail(fmt.Errorf("目标磁盘可用空间不足（需要约 %d MB，当前可用 %d MB）",
			requiredSpace>>20, freeBytes>>20), "")
	}
	if isCancelled(cancelCh) {
		return fail(ErrInstallCancelled, "")
	}

	// 2. Stage-first: extract & SHA-256 verify everything while old service stays ONLINE.
	ts := time.Now().UnixNano()
	stagingDir := filepath.Join(appDir, fmt.Sprintf(".ldq-staging-%d", ts))
	backupDir := filepath.Join(appDir, fmt.Sprintf(".ldq-backup-%d", ts))
	cleanupStaging := func() {
		winupdate.CleanupDirOrDefer(stagingDir, logger.Logf)
	}

	report("校验文件", "准备新版本文件", 10, false)
	extractedRels, err := pkg.ExtractAndVerifyPayload(stagingDir, func(done, total int64, curFile string) {
		pct := 10
		if total > 0 {
			pct = 10 + int(done*45/total)
			if pct > 55 {
				pct = 55
			}
		}
		report("校验文件", curFile, pct, false)
	})
	if err != nil {
		cleanupStaging()
		return fail(fmt.Errorf("准备安装文件失败: %w", err), "")
	}
	if isCancelled(cancelCh) {
		cleanupStaging()
		return fail(ErrInstallCancelled, "")
	}

	// Extract payload-free stub as ldq-uninstall.exe into staging so it participates in atomic swap.
	stagedUninst := filepath.Join(stagingDir, winupdate.UninstallerExeName)
	if err := pkg.ExtractStubExecutable(stagedUninst); err != nil {
		cleanupStaging()
		return fail(fmt.Errorf("生成卸载程序失败: %w", err), "")
	}
	allRels := append(append([]string(nil), extractedRels...), winupdate.UninstallerExeName)

	// Skip replacing ldq-vdd-keeper.exe when unchanged so active virtual displays stay plugged
	// and physical monitors do not flash across app updates.
	skipKeeperSwap := false
	curKeeperPath := filepath.Join(appDir, winupdate.VddKeeperExeName)
	stagedKeeperPath := filepath.Join(stagingDir, winupdate.VddKeeperExeName)
	if fileExists(curKeeperPath) && fileExists(stagedKeeperPath) {
		curSum, curSz, err1 := winupdate.FileSHA256Hex(curKeeperPath)
		newSum, newSz, err2 := winupdate.FileSHA256Hex(stagedKeeperPath)
		if err1 == nil && err2 == nil && curSz == newSz && curSum == newSum {
			skipKeeperSwap = true
			filtered := make([]string, 0, len(allRels))
			for _, rel := range allRels {
				if strings.EqualFold(filepath.ToSlash(rel), winupdate.VddKeeperExeName) {
					continue
				}
				filtered = append(filtered, rel)
			}
			allRels = filtered
			logger.Logf("%s 未变化，升级期间保持虚拟屏保活进程运行", winupdate.VddKeeperExeName)
		}
	}

	// 3. Snapshot existing service & client state right before cutover.
	svc1Installed, svc1Running, _ := winupdate.ServiceQueryState(winupdate.ServiceName)
	svc2Installed, svc2Running, _ := winupdate.ServiceQueryState(winupdate.LegacyServiceName)
	wasServiceInstalled := svc1Installed || svc2Installed
	wasServiceRunning := svc1Running || svc2Running
	wasTrayRunning := winupdate.IsProcessRunning(winupdate.DesktopExeName)
	hadAutostartBefore := winupdate.GetAutostartEnabled()
	oldSvcExe := filepath.Join(appDir, winupdate.ServiceExeName)
	newSvcExe := filepath.Join(appDir, winupdate.ServiceExeName)
	svcPathAlreadyMatches := svc1Installed && !svc2Installed && winupdate.ServiceExeMatches(winupdate.ServiceName, newSvcExe)

	// Check before stopping the old service whether VDD driver files are unchanged and already installed,
	// avoiding a cold Defender-scanned launch of the newly written service binary during silent cutover.
	skipVddCheck := false
	if cfg.Silent && svc1Installed && fileExists(oldSvcExe) &&
		winupdate.AreDirsIdentical(filepath.Join(appDir, "vdd"), filepath.Join(stagingDir, "vdd")) {
		if rc, out, vErr := winupdate.RunHiddenExe(oldSvcExe, []string{"vdd", "status"}, appDir, 5*time.Second); vErr == nil && rc == 0 && strings.Contains(out, "虚拟显示驱动已安装: true") {
			skipVddCheck = true
			logger.Logf("VDD 驱动文件未变化且已就绪，跳过静默升级重复安装检查")
		}
	}

	enableAutostart := cfg.EnableAutostart
	if cfg.Silent && !enableAutostart && hadAutostartBefore {
		enableAutostart = true
	}

	logger.Logf("安装前状态: svc1=(inst=%v,run=%v) svc2=(inst=%v,run=%v) tray=%v autostart=%v pathMatch=%v skipVdd=%v",
		svc1Installed, svc1Running, svc2Installed, svc2Running, wasTrayRunning, hadAutostartBefore, svcPathAlreadyMatches, skipVddCheck)

	var stoppedSvcs []string
	restorePreviousRuntime := func() {
		for _, svcName := range stoppedSvcs {
			logger.Logf("回滚: 正在恢复服务 %s", svcName)
			if sErr := winupdate.StartServiceWait(svcName, 15*time.Second); sErr != nil {
				logger.Logf("回滚恢复服务 %s 失败: %v", svcName, sErr)
			}
		}
		if wasTrayRunning && !winupdate.IsProcessRunning(winupdate.DesktopExeName) {
			winupdate.LaunchDesktopViaService(appDir, true, logger.Logf)
		}
	}

	// 4. Cutover (NO Restart Manager, NO PcaSvc prompt, bounded timeouts, automatic rollback).
	if (svc1Running || svc2Running || winupdate.IsProcessRunning(winupdate.ServiceExeName)) && fileExists(oldSvcExe) {
		report("准备切换", "通知控制端", 60, true)
		_, _, _ = winupdate.RunHiddenExe(oldSvcExe, []string{"service", "notify-updating"}, appDir, 3*time.Second)
	}
	if skipKeeperSwap {
		winupdate.HoldVddKeeperForUpdate(20000)
	}

	if svc1Installed {
		report("停止服务", winupdate.ServiceName, 64, true)
		if svc1Running {
			if err := winupdate.StopServiceWait(winupdate.ServiceName, 20*time.Second); err != nil {
				logger.Logf("停止服务 %s 失败: %v", winupdate.ServiceName, err)
				cleanupStaging()
				return fail(fmt.Errorf("停止后台服务超时，原服务已保持在线: %w", err), "")
			}
			stoppedSvcs = append(stoppedSvcs, winupdate.ServiceName)
		}
	}
	if svc2Installed {
		report("停止服务", winupdate.LegacyServiceName, 68, true)
		if svc2Running {
			if err := winupdate.StopServiceWait(winupdate.LegacyServiceName, 15*time.Second); err != nil {
				logger.Logf("停止旧服务 %s 失败: %v", winupdate.LegacyServiceName, err)
				cleanupStaging()
				restorePreviousRuntime()
				return fail(fmt.Errorf("停止旧版后台服务超时，已恢复原服务: %w", err), "")
			}
			stoppedSvcs = append(stoppedSvcs, winupdate.LegacyServiceName)
		}
	}

	report("关闭进程", winupdate.DesktopExeName, 72, true)
	// Signal viewer/streamer helpers to exit immediately without blocking swap on slow D3D/MF/RDP
	// kernel teardown (atomic rename on the same NTFS volume works while an exiting exe drains).
	winupdate.TerminateProcessesByNames(
		[]string{winupdate.ViewerExeName, winupdate.TermViewerExeName, winupdate.StreamerExeName},
		0,
		logger.Logf,
	)
	if !skipKeeperSwap && winupdate.IsProcessRunning(winupdate.VddKeeperExeName) {
		logger.Logf("%s 已变更或首次安装，正在优雅关闭旧保活进程", winupdate.VddKeeperExeName)
		winupdate.ShutdownVddKeeper()
		winupdate.TerminateProcessesByNames([]string{winupdate.VddKeeperExeName}, 3*time.Second, logger.Logf)
	}
	winupdate.TerminateProcessesByNames(
		[]string{winupdate.DesktopExeName},
		5*time.Second,
		logger.Logf,
	)
	if _, active, _ := winupdate.ServiceQueryState(winupdate.ServiceName); !active {
		winupdate.TerminateProcessesByNames([]string{winupdate.ServiceExeName}, 5*time.Second, logger.Logf)
	}
	winupdate.CleanupStaleLDQWebDAVDrives(logger.Logf)

	report("更新文件", "替换程序文件", 78, true)
	swapOps := winupdate.SwapOps{
		Rename: winupdate.AtomicMoveFile,
		Log:    func(msg string) { logger.Logf("%s", msg) },
	}
	legacyExtras := []string{winupdate.LegacyInnoUninstallExe, winupdate.LegacyInnoUninstallDat}
	_, swapErr := winupdate.SwapFilesWithRollback(
		appDir,
		stagingDir,
		backupDir,
		allRels,
		legacyExtras,
		16,
		200*time.Millisecond,
		swapOps,
	)
	if swapErr != nil {
		logger.Logf("原子替换失败，正在恢复原有服务: %v", swapErr)
		cleanupStaging()
		winupdate.CleanupDirOrDefer(backupDir, logger.Logf)
		restorePreviousRuntime()
		return fail(fmt.Errorf("替换文件失败，已自动回滚并恢复原有版本与服务: %w", swapErr), "")
	}

	// From here on, the new version is cleanly in place. Clean staging/backup best-effort.
	cleanupStaging()
	winupdate.CleanupDirOrDefer(backupDir, logger.Logf)

	// 5. Post-install setup: bring the service & desktop back online as fast as possible, then
	// update registry/shortcuts so non-critical shell/COM calls never extend the outage window.
	var warnings []string
	needsRestart := false

	if wasServiceInstalled {
		if svcPathAlreadyMatches {
			if wasServiceRunning {
				report("启动服务", winupdate.ServiceName, 85, true)
				if sErr := winupdate.StartServiceWait(winupdate.ServiceName, 15*time.Second); sErr != nil {
					logger.Logf("快速启动服务 %s 失败，回退 sync-installed: %v", winupdate.ServiceName, sErr)
					rc, out, rErr := winupdate.RunHiddenExe(
						newSvcExe,
						[]string{"service", "sync-installed", "-notify-updating=false", "-start=true"},
						appDir,
						40*time.Second,
					)
					if rErr != nil || rc != 0 {
						logger.Logf("service sync-installed 失败 (rc=%d, err=%v, out=%s)", rc, rErr, out)
						warnings = append(warnings, fmt.Sprintf("后台服务配置同步或启动未完成（错误码 %d），请在打开 LDQ远程 后点击「开启被控」。", rc))
					}
				}
			}
		} else {
			startArg := "-start=false"
			if wasServiceRunning {
				startArg = "-start=true"
			}
			report("启动服务", winupdate.ServiceName, 85, true)
			rc, out, sErr := winupdate.RunHiddenExe(
				newSvcExe,
				[]string{"service", "sync-installed", "-notify-updating=false", startArg},
				appDir,
				40*time.Second,
			)
			if sErr != nil || rc != 0 {
				logger.Logf("service sync-installed 失败 (rc=%d, err=%v, out=%s)", rc, sErr, out)
				if wasServiceRunning {
					if fbErr := winupdate.StartServiceWait(winupdate.ServiceName, 15*time.Second); fbErr != nil {
						logger.Logf("回退启动服务失败: %v", fbErr)
						warnings = append(warnings, fmt.Sprintf("后台服务配置同步或启动未完成（错误码 %d），请在打开 LDQ远程 后点击「开启被控」。", rc))
					}
				} else {
					warnings = append(warnings, fmt.Sprintf("后台服务配置同步未完成（错误码 %d）。", rc))
				}
			}
		}
	} else {
		report("初始化服务", "启动后台服务", 85, true)
		rc, out, bErr := winupdate.RunHiddenExe(
			newSvcExe,
			[]string{"service", "bootstrap-default", "-timeout-sec=10", "-start=true"},
			appDir,
			35*time.Second,
		)
		if bErr != nil || rc != 0 {
			logger.Logf("service bootstrap-default 未完成（非致命，rc=%d, err=%v, out=%s）", rc, bErr, out)
		}
	}

	// Verify VDD after the service is already back online so an unchanged driver check never
	// extends the remote-control outage window during upgrades.
	if !skipVddCheck && fileExists(newSvcExe) {
		report("配置环境", "检查虚拟显示器驱动", 90, true)
		rc, out, vErr := winupdate.RunHiddenExe(newSvcExe, []string{"vdd", "install", "-if-missing"}, appDir, 45*time.Second)
		if rc == winupdate.VddExitRebootRequired {
			needsRestart = true
			logger.Logf("VDD 驱动安装需要重启系统生效: %s", out)
		} else if vErr != nil || rc != 0 {
			logger.Logf("VDD 自动安装未完成 (rc=%d, err=%v, out=%s)", rc, vErr, out)
			if pkg.Manifest.Arch == "arm64" {
				warnings = append(warnings, fmt.Sprintf("虚拟显示器驱动未自动安装（错误码 %d，Windows ARM64 需开启测试模式），可稍后在「高级设置」中修复。", rc))
			} else {
				warnings = append(warnings, fmt.Sprintf("虚拟显示器驱动未自动安装（错误码 %d），可稍后在「高级设置」中点击「安装 / 修复驱动」。", rc))
			}
		}
	}

	if cfg.InstallVBCable {
		report("配置环境", "安装虚拟麦克风驱动 VB-CABLE", 93, true)
		reboot, audioErr := installVBCable(appDir, pkg.Manifest.Files, vbCableInstalled, winupdate.RunHiddenExe, logger.Logf)
		needsRestart = needsRestart || reboot
		if audioErr != nil {
			logger.Logf("VB-CABLE 安装未完成: %v", audioErr)
			warnings = append(warnings, "虚拟麦克风未就绪，可稍后在设置页或重新运行安装程序安装。")
		}
	} else {
		logger.Logf("未勾选安装 VB-CABLE 虚拟麦克风驱动，跳过")
	}

	// Launch desktop GUI right after the service is back online (don't wait for shortcut/registry writes).
	if cfg.Silent {
		if cfg.LaunchAfter {
			winupdate.LaunchDesktopViaService(appDir, cfg.LaunchMinimized, logger.Logf)
		}
	} else if !needsRestart && wasTrayRunning && !cfg.LaunchAfter && !winupdate.IsProcessRunning(winupdate.DesktopExeName) {
		winupdate.LaunchDesktopViaService(appDir, true, logger.Logf)
	}

	report("完成配置", "写入快捷方式与启动项", 95, true)
	if err := winupdate.WriteUninstallRegistry(appDir, pkg.Manifest.Version, pkg.Manifest.VersionTag, uint64(pkg.Manifest.TotalSize)); err != nil {
		logger.Logf("写入卸载注册表失败: %v", err)
		warnings = append(warnings, "写入系统卸载注册表失败: "+err.Error())
	}
	if cfg.Silent && svcPathAlreadyMatches && winupdate.WindowsShortcutsExist(cfg.CreateDesktopIcon) {
		logger.Logf("快捷方式已存在且安装路径未变，跳过静默升级重写")
	} else {
		winupdate.CreateWindowsShortcuts(appDir, cfg.CreateDesktopIcon, logger.Logf)
	}
	if cfg.Silent {
		if enableAutostart {
			_ = winupdate.SetAutostartEnabled(appDir, true)
		}
	} else {
		_ = winupdate.SetAutostartEnabled(appDir, enableAutostart)
	}
	if err := winupdate.SetInstallDirInSystemPath(appDir, cfg.AddToPath); err != nil {
		logger.Logf("更新系统 PATH 失败 (enabled=%v): %v", cfg.AddToPath, err)
		warnings = append(warnings, "更新系统环境变量 PATH 失败: "+err.Error())
	}

	warnMsg := strings.Join(warnings, "\n")
	logger.Logf("=== 安装完成 (needsRestart=%v, warnings=%d) ===", needsRestart, len(warnings))
	if emit != nil {
		detail := fmt.Sprintf("已安装 %s %s", winupdate.AppDisplayName, pkg.Manifest.VersionTag)
		if needsRestart {
			detail = "驱动变更需重启电脑生效"
		}
		emit(winupdate.ProgressUpdate{
			Stage:        "安装完成",
			Detail:       detail,
			Percent:      100,
			Done:         true,
			NeedsRestart: needsRestart,
			Warning:      warnMsg,
			LogPath:      logger.Path,
		})
	}
	return needsRestart, logger.Path, nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
