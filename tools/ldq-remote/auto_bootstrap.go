package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type autoBootstrapHooks struct {
	goos                   string
	queryStatus            func() (tunnel.ServiceStatusInfo, error)
	resolveInstalledConfig func(tunnel.ServiceStatusInfo) tunnel.ServiceConfig
	defaultStateDir        func() string
	findServiceExe         func() string
	isElevated             func() bool
	currentUserShortName   func() string
	currentExecutableDir   func() string
	syncFreeP2PNodes        func() (FreeP2PSyncResult, error)
	installDarwinUserAgent  func(tunnel.ServiceConfig, string) error
	installLinuxUserService func(tunnel.ServiceConfig, string) error
	applyConfigWithPool     func(tunnel.ServiceConfig, []string) (ApplyResult, error)
	emitDashboardRefresh    func()
}

func defaultAutoBootstrapHooks(a *App) autoBootstrapHooks {
	return autoBootstrapHooks{
		goos:        stdruntime.GOOS,
		queryStatus: tunnel.QueryServiceStatus,
		resolveInstalledConfig: func(info tunnel.ServiceStatusInfo) tunnel.ServiceConfig {
			if strings.TrimSpace(a.stateDirOverride) != "" {
				dir := strings.TrimSpace(a.stateDirOverride)
				if cfg, err := tunnel.LoadServiceConfig(tunnel.ServiceConfigPath(dir)); err == nil {
					if cfg.StateDir == "" {
						cfg.StateDir = dir
					}
					return cfg
				}
				return tunnel.ServiceConfig{
					StateDir:       dir,
					UseUPnP:        true,
					StrictMTLS:     true,
					AutoPinClients: false,
				}
			}
			return tunnel.ResolveInstalledServiceConfig(info)
		},
		defaultStateDir: func() string {
			if strings.TrimSpace(a.stateDirOverride) != "" {
				return strings.TrimSpace(a.stateDirOverride)
			}
			return tunnel.DefaultStateDir()
		},
		findServiceExe:       FindTunnelBinaryPath,
		isElevated:           IsProcessElevated,
		currentUserShortName: currentHostUserShortName,
		currentExecutableDir: func() string {
			selfExe, err := os.Executable()
			if err != nil {
				return ""
			}
			if resolved, rErr := filepath.EvalSymlinks(selfExe); rErr == nil && strings.TrimSpace(resolved) != "" {
				selfExe = resolved
			}
			return filepath.Dir(selfExe)
		},
		syncFreeP2PNodes: a.SyncFreeP2PNodes,
		installDarwinUserAgent: func(cfg tunnel.ServiceConfig, svcExe string) error {
			normCfg, err := cfg.Normalized()
			if err != nil {
				return err
			}
			opts := normCfg.ToInstallOptions(true)
			opts.ServiceExePath = svcExe
			opts.UserAgentOnly = true
			_, err = tunnel.InstallService(opts)
			return err
		},
		installLinuxUserService: func(cfg tunnel.ServiceConfig, svcExe string) error {
			normCfg, err := cfg.Normalized()
			if err != nil {
				return err
			}
			opts := normCfg.ToInstallOptions(true)
			opts.ServiceExePath = svcExe
			opts.UserAgentOnly = true
			_, err = tunnel.InstallService(opts)
			return err
		},
		applyConfigWithPool: a.ApplyServiceConfigWithPool,
		emitDashboardRefresh: func() {
			if a.ctx != nil {
				runtime.EventsEmit(a.ctx, "ldq:dashboard-refresh", true)
			}
		},
	}
}

func (a *App) maybeAutoBootstrapFreshHost() {
	a.autoBootstrapOnce.Do(func() {
		if a.usesCustomTestPipe() || strings.TrimSpace(a.stateDirOverride) != "" {
			return
		}
		a.runAutoBootstrapFreshHostWithHooks(defaultAutoBootstrapHooks(a))
	})
}

func (a *App) markRelayPoolAutoBootstrapDone(hostSyncPending *bool) {
	poolPath := a.relayPoolFilePath()
	a.relayPoolMu.Lock()
	defer a.relayPoolMu.Unlock()
	st, _, err := loadRelayPoolStateFromPath(poolPath)
	if err != nil {
		return
	}
	dirty := false
	if !st.AutoBootstrapDone {
		st.AutoBootstrapDone = true
		dirty = true
	}
	if hostSyncPending != nil && st.HostSyncPending != *hostSyncPending {
		st.HostSyncPending = *hostSyncPending
		dirty = true
	}
	if dirty {
		_ = saveRelayPoolStateAtomic(poolPath, st)
	}
}

func (a *App) runAutoBootstrapFreshHostWithHooks(hooks autoBootstrapHooks) {
	svcExe := ""
	if hooks.findServiceExe != nil {
		svcExe = hooks.findServiceExe()
	}
	if strings.TrimSpace(svcExe) == "" {
		return
	}
	if hooks.queryStatus != nil {
		if info, err := hooks.queryStatus(); err == nil && info.Installed {
			a.markRelayPoolAutoBootstrapDone(nil)
			return
		}
	}

	poolPath := a.relayPoolFilePath()
	profilesPath := a.clientProfilesFilePath()

	a.clientMu.Lock()
	profiles, _ := loadRemoteProfilesFromPath(profilesPath)
	a.relayPoolMu.Lock()
	st, _, poolErr := loadRelayPoolStateFromPath(poolPath)
	a.relayPoolMu.Unlock()
	a.clientMu.Unlock()
	if poolErr != nil {
		return
	}

	if st.AutoBootstrapDone {
		return
	}

	var svcInfo tunnel.ServiceStatusInfo
	var existingCfg tunnel.ServiceConfig
	if hooks.resolveInstalledConfig != nil {
		existingCfg = hooks.resolveInstalledConfig(svcInfo)
	}
	if len(st.Entries) > 0 || len(profiles) > 0 || strings.TrimSpace(existingCfg.ServerAddr) != "" {
		a.markRelayPoolAutoBootstrapDone(nil)
		return
	}

	if hooks.syncFreeP2PNodes == nil {
		return
	}
	syncRes, syncErr := hooks.syncFreeP2PNodes()
	if syncErr != nil {
		log.Printf("[auto-bootstrap] 拉取免费 P2P 节点失败（将在下次联网启动或点击开启被控时重试）: %v", syncErr)
		return
	}
	if len(syncRes.HostRelayPoolIDs) == 0 {
		log.Printf("[auto-bootstrap] 云端未返回可用免费 P2P 节点")
		return
	}

	a.relayPoolMu.Lock()
	st, _, poolErr = loadRelayPoolStateFromPath(poolPath)
	if poolErr != nil {
		a.relayPoolMu.Unlock()
		return
	}
	hostIDs := append([]string(nil), st.HostRelayIDs...)
	relays, validIDs := expandPoolIDsToRelayServers(st.Entries, hostIDs)
	st.AutoBootstrapDone = true
	_ = saveRelayPoolStateAtomic(poolPath, st)
	a.relayPoolMu.Unlock()

	if len(relays) == 0 {
		return
	}

	cfg := existingCfg
	cfg.RelayServers = relays
	cfg.ServerAddr = tunnel.RelayServerAddrsString(relays, 34880)
	cfg.ServerToken = uniformTokenFromRelayEntries(relays)
	cfg.UseUPnP = true
	cfg.StrictMTLS = true
	cfg.AutoPinClients = false
	cfg.DisableAutoStreamer = false
	cfg.DisableBootAutostart = false
	if strings.TrimSpace(cfg.Token) == "" {
		cfg.Token = tunnel.GenerateRandomToken()
	}

	if hooks.defaultStateDir != nil && strings.TrimSpace(cfg.StateDir) == "" {
		cfg.StateDir = strings.TrimSpace(hooks.defaultStateDir())
	}
	if hooks.goos == "darwin" || hooks.goos == "linux" {
		if strings.TrimSpace(cfg.DefaultLoginUser) == "" && hooks.currentUserShortName != nil {
			cfg.DefaultLoginUser = strings.TrimSpace(hooks.currentUserShortName())
		}
	}
	if hooks.goos == "darwin" {
		if strings.TrimSpace(cfg.DarwinAppExeDir) == "" && hooks.currentExecutableDir != nil {
			cfg.DarwinAppExeDir = strings.TrimSpace(hooks.currentExecutableDir())
		}
	}

	// Persist a local user-space draft config so even if Windows UAC is dismissed on portable runs,
	// opening Settings still shows the generated random token and pre-selected free P2P nodes.
	if draftDir := strings.TrimSpace(cfg.StateDir); draftDir != "" {
		draftPath := tunnel.ServiceConfigPath(draftDir)
		if draftPath != "" {
			if _, stErr := os.Stat(draftPath); os.IsNotExist(stErr) {
				draftCfg := cfg
				if strings.TrimSpace(draftCfg.Room) == "" {
					if r, _, rErr := tunnel.LoadOrCreateHostRoom(draftDir); rErr == nil && r != "" {
						draftCfg.Room = r
					}
				}
				_ = tunnel.SaveServiceConfigAtomic(draftPath, draftCfg)
			}
		}
	}

	elevated := hooks.isElevated != nil && hooks.isElevated()
	var applyErr error
	var appliedService bool

	if hooks.goos == "darwin" && !elevated {
		if hooks.installDarwinUserAgent != nil {
			userCfg := cfg
			userCfg.UserAgentOnly = true
			if hooks.defaultStateDir != nil {
				if userDir := strings.TrimSpace(hooks.defaultStateDir()); userDir != "" {
					userCfg.StateDir = userDir
				}
			}
			applyErr = hooks.installDarwinUserAgent(userCfg, svcExe)
			if applyErr == nil {
				appliedService = true
				pending := false
				a.markRelayPoolAutoBootstrapDone(&pending)
			}
		}
	} else if elevated || !a.startMinimized {
		if hooks.applyConfigWithPool != nil {
			_, applyErr = hooks.applyConfigWithPool(cfg, validIDs)
			if applyErr == nil {
				appliedService = true
			}
		}
		// On Linux, if the user dismissed the pkexec dialog (or pkexec is absent), fall back
		// seamlessly to a user-level systemd service so remote control works immediately after login,
		// while Settings offers one-click upgrade to the system-level service for pre-login control.
		if applyErr != nil && hooks.goos == "linux" && !elevated && hooks.installLinuxUserService != nil {
			userCfg := cfg
			userCfg.UserAgentOnly = true
			if hooks.defaultStateDir != nil {
				if userDir := strings.TrimSpace(hooks.defaultStateDir()); userDir != "" {
					userCfg.StateDir = userDir
				}
			}
			if fbErr := hooks.installLinuxUserService(userCfg, svcExe); fbErr == nil {
				applyErr = nil
				appliedService = true
				pending := false
				a.markRelayPoolAutoBootstrapDone(&pending)
			}
		}
	} else {
		pending := true
		a.markRelayPoolAutoBootstrapDone(&pending)
	}

	if applyErr != nil {
		log.Printf("[auto-bootstrap] 自动安装并启动后台服务未完成（保留配置待手动开启）: %v", applyErr)
		pending := true
		a.markRelayPoolAutoBootstrapDone(&pending)
	}

	if appliedService {
		// Briefly yield so the newly started pipe server can accept connections before snapshot refresh.
		if hooks.queryStatus != nil {
			deadline := time.Now().Add(1500 * time.Millisecond)
			for time.Now().Before(deadline) {
				if info, err := hooks.queryStatus(); err == nil && info.Installed &&
					(strings.Contains(info.State, "Running") || strings.Contains(info.State, "运行中")) {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		a.emitTrayToast("已自动配置随机密钥、挂载免费 P2P 节点并启动后台服务", false)
	}
	if hooks.emitDashboardRefresh != nil {
		hooks.emitDashboardRefresh()
	}
	if a.ctx != nil {
		if snap, err := a.GetRemoteClientSnapshot(); err == nil {
			runtime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}
	a.refreshTrayLightweight()
}

func (a *App) autoInstallAndStartService() (DashboardSnapshot, error) {
	return a.autoInstallAndStartServiceWithHooks(defaultAutoBootstrapHooks(a))
}

func (a *App) autoInstallAndStartServiceWithHooks(hooks autoBootstrapHooks) (DashboardSnapshot, error) {
	svcExe := ""
	if hooks.findServiceExe != nil {
		svcExe = hooks.findServiceExe()
	}
	if strings.TrimSpace(svcExe) == "" {
		return DashboardSnapshot{}, missingServiceBinaryError(hooks.goos, stdruntime.GOARCH)
	}

	var svcInfo tunnel.ServiceStatusInfo
	if hooks.queryStatus != nil {
		info, qErr := hooks.queryStatus()
		svcInfo = info
		if qErr == nil && info.Installed {
			if err := a.runTunnelServiceVerb("start"); err != nil {
				return DashboardSnapshot{}, err
			}
			return a.collectSnapshot(false)
		}
	}

	poolPath := a.relayPoolFilePath()
	a.relayPoolMu.Lock()
	st, _, poolErr := loadRelayPoolStateFromPath(poolPath)
	a.relayPoolMu.Unlock()
	if poolErr != nil {
		return DashboardSnapshot{}, poolErr
	}

	if len(st.HostRelayIDs) == 0 {
		if len(st.Entries) == 0 {
			if hooks.syncFreeP2PNodes == nil {
				return DashboardSnapshot{}, fmt.Errorf("后台服务尚未安装且暂无可用中转节点")
			}
			if _, syncErr := hooks.syncFreeP2PNodes(); syncErr != nil {
				return DashboardSnapshot{}, fmt.Errorf(
					"后台服务尚未安装且暂无可用中转节点（拉取免费 P2P 节点失败：%v），请联网重试或在「设置 -> 中转服务器列表」手动添加节点",
					syncErr,
				)
			}
		}
		a.relayPoolMu.Lock()
		st, _, poolErr = loadRelayPoolStateFromPath(poolPath)
		if poolErr != nil {
			a.relayPoolMu.Unlock()
			return DashboardSnapshot{}, poolErr
		}
		if len(st.HostRelayIDs) == 0 && len(st.Entries) > 0 {
			var presetIDs, allIDs []string
			for _, e := range st.Entries {
				allIDs = append(allIDs, e.ID)
				if strings.TrimSpace(e.PresetKey) != "" {
					presetIDs = append(presetIDs, e.ID)
				}
			}
			if len(presetIDs) > 0 {
				st.HostRelayIDs = presetIDs
			} else {
				st.HostRelayIDs = allIDs
			}
			if len(st.DefaultPairIDs) == 0 {
				st.DefaultPairIDs = append([]string(nil), st.HostRelayIDs...)
			}
			st.BootstrappedFromV1 = true
			_ = saveRelayPoolStateAtomic(poolPath, st)
		}
		a.relayPoolMu.Unlock()
	}

	relays, validIDs := expandPoolIDsToRelayServers(st.Entries, st.HostRelayIDs)
	if len(relays) == 0 || len(validIDs) == 0 {
		return DashboardSnapshot{}, fmt.Errorf("后台服务尚未安装，请先在「设置 -> 中转服务器列表」添加并勾选至少一个中转节点")
	}

	var cfg tunnel.ServiceConfig
	if hooks.resolveInstalledConfig != nil {
		cfg = hooks.resolveInstalledConfig(svcInfo)
	}
	cfg.RelayServers = relays
	cfg.ServerAddr = tunnel.RelayServerAddrsString(relays, 34880)
	cfg.ServerToken = uniformTokenFromRelayEntries(relays)
	cfg.UseUPnP = true
	cfg.StrictMTLS = true
	cfg.AutoPinClients = false
	cfg.DisableAutoStreamer = false
	if strings.TrimSpace(cfg.Token) == "" {
		cfg.Token = tunnel.GenerateRandomToken()
	}
	if strings.TrimSpace(cfg.StateDir) == "" && hooks.defaultStateDir != nil {
		cfg.StateDir = strings.TrimSpace(hooks.defaultStateDir())
	}

	a.markRelayPoolAutoBootstrapDone(nil)

	if hooks.applyConfigWithPool == nil {
		return DashboardSnapshot{}, fmt.Errorf("无法安装并启动后台服务：缺少配置应用入口")
	}
	res, err := hooks.applyConfigWithPool(cfg, validIDs)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	return res.Snapshot, nil
}
