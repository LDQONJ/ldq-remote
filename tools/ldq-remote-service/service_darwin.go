//go:build darwin

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func launchdPlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("无法获取用户主目录: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents", LaunchdAgentLabel+".plist"), nil
}

func launchdServiceTarget() string {
	return launchdTargetForLabel(LaunchdAgentLabel)
}

func resolveDarwinServiceExecutable(explicit string) (string, error) {
	if clean := strings.TrimSpace(explicit); clean != "" {
		abs, err := filepath.Abs(clean)
		if err != nil {
			return "", err
		}
		if IsDesktopGUIBinaryName(abs) {
			return "", fmt.Errorf("拒绝将桌面端 GUI 程序注册为后台服务 (%s)，请使用 ldq-remote-service", filepath.Base(abs))
		}
		if st, err := os.Stat(abs); err != nil || st.IsDir() {
			return "", fmt.Errorf("后台服务程序不存在: %s", abs)
		}
		return abs, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return "", err
	}
	if IsDesktopGUIBinaryName(abs) {
		cand := filepath.Join(filepath.Dir(abs), "ldq-remote-service")
		if st, sErr := os.Stat(cand); sErr == nil && !st.IsDir() {
			return cand, nil
		}
		return "", fmt.Errorf("请使用 ldq-remote-service 安装后台服务")
	}
	return abs, nil
}

func isLaunchdAgentLoaded() (loaded bool, running bool) {
	l, r, _ := LaunchdJobInfo(LaunchdAgentLabel)
	return l, r
}

func resolveExistingOrPreferredDarwinServiceExe(plistPath, explicitExe string) (string, error) {
	if clean := strings.TrimSpace(explicitExe); clean != "" {
		return resolveDarwinServiceExecutable(clean)
	}
	if exe, err := resolveDarwinServiceExecutable(""); err == nil && exe != "" {
		return exe, nil
	}
	if raw, err := os.ReadFile(plistPath); err == nil {
		if _, progArgs, _, pErr := ParseLaunchAgentPlist(raw); pErr == nil && len(progArgs) > 0 {
			return resolveDarwinServiceExecutable(progArgs[0])
		}
	}
	return "", errors.New("无法定位 ldq-remote-service 可执行文件")
}

func writeDarwinServicePlist(exePath string, cfg ServiceConfig) (string, error) {
	runArgs, err := BuildServiceRunArgs(cfg.ToInstallOptions(!cfg.DisableBootAutostart))
	if err != nil {
		return "", err
	}
	plistPath, err := launchdPlistPath()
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
	plistPath, err := launchdPlistPath()
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(plistPath); errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	exePath, err := resolveExistingOrPreferredDarwinServiceExe(plistPath, explicitExe)
	if err != nil {
		return err
	}
	_, err = writeDarwinServicePlist(exePath, cfg)
	return err
}

func InstallService(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
	exePath, err := resolveDarwinServiceExecutable(opts.ServiceExePath)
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
	norm, err := ServiceConfigFromInstallOptions(opts).Normalized()
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	if sErr := SaveServiceConfigAtomic(ServiceConfigPath(stateDir), norm); sErr != nil {
		return ServiceStatusInfo{}, fmt.Errorf("保存服务配置失败: %w", sErr)
	}

	plistPath, err := writeDarwinServicePlist(exePath, norm)
	if err != nil {
		return ServiceStatusInfo{}, err
	}

	if opts.StartNow {
		_, _ = runLaunchctl("bootout", launchdServiceTarget())
		if out, bErr := runLaunchctl("bootstrap", launchdDomain(), plistPath); bErr != nil {
			return ServiceStatusInfo{}, fmt.Errorf("加载 LaunchAgent 失败 (%s): %w", out, bErr)
		}
		_, _ = runLaunchctl("kickstart", "-k", launchdServiceTarget())
	}

	return QueryServiceStatus()
}

func UninstallService() error {
	plistPath, err := launchdPlistPath()
	if err != nil {
		return err
	}
	_, _ = runLaunchctl("bootout", launchdServiceTarget())
	if rmErr := os.Remove(plistPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return fmt.Errorf("删除 LaunchAgent 配置失败: %w", rmErr)
	}
	return nil
}

func StartInstalledService() (ServiceStatusInfo, error) {
	plistPath, err := launchdPlistPath()
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	if _, statErr := os.Stat(plistPath); statErr != nil {
		return ServiceStatusInfo{}, fmt.Errorf("未安装 macOS LaunchAgent 服务 (%s)", plistPath)
	}
	_ = EnableLaunchdAgent(LaunchdAgentLabel)
	if loaded, _ := isLaunchdAgentLoaded(); !loaded {
		if out, bErr := runLaunchctl("bootstrap", launchdDomain(), plistPath); bErr != nil {
			return ServiceStatusInfo{}, fmt.Errorf("启动 LaunchAgent 失败 (%s): %w", out, bErr)
		}
	}
	_, _ = runLaunchctl("kickstart", "-k", launchdServiceTarget())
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
	_, err := runLaunchctl("bootout", launchdServiceTarget())
	if err != nil {
		if loaded, _ := isLaunchdAgentLoaded(); !loaded {
			return nil
		}
		return err
	}
	return nil
}

func RestartInstalledService() (ServiceStatusInfo, error) {
	_ = StopInstalledService()
	time.Sleep(150 * time.Millisecond)
	return StartInstalledService()
}

func QueryServiceStatus() (ServiceStatusInfo, error) {
	plistPath, err := launchdPlistPath()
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
	info.StartType = "登录自启 (LaunchAgent)"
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
			info.StartType = "延迟登录自启 (LaunchAgent)"
		}
	} else if IsLaunchdJobDisabled(LaunchdAgentLabel) {
		info.StartType = "已禁用 (LaunchAgent)"
	}
	if _, running := isLaunchdAgentLoaded(); running {
		info.State = "运行中"
	} else {
		info.State = "已停止"
	}
	return info, nil
}

type darwinSvcHandler struct {
	mu          sync.RWMutex
	cfg         ServiceConfig
	configPath  string
	hostRunning bool
	activeHost  *HostService
	reloadCh    chan struct{}
}

func (h *darwinSvcHandler) currentConfig() (ServiceConfig, string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cfg, h.configPath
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
	remoteControlled := false
	if hostRunning && host != nil {
		st := host.PairingStatus()
		pairing = &st
		ext := host.ExtendDisplayStatus()
		extendStatus = &ext
		remoteControlled = host.IsRemoteControlled()
		activeFilePeers = host.ActiveFilePeers()
	}

	return PipeStatusReply{
		PipeReachable:         true,
		ServiceRunning:        true,
		HostRunning:           hostRunning,
		RemoteControlled:      remoteControlled,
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
		Pairing:               pairing,
		ExtendDisplay:         extendStatus,
		ActiveFilePeers:       activeFilePeers,
		RecentLogs:            lines,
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
		curCfg, _ := h.currentConfig()
		incoming := *req.Config
		PreserveRedactedConfigSecrets(&incoming, curCfg, req.PreserveEmptyToken, req.PreserveEmptyServerToken, req.PreserveEmptyRelayAddrs)
		if strings.TrimSpace(incoming.StateDir) == "" {
			incoming.StateDir = curCfg.StateDir
		}
		norm, err := incoming.Normalized()
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		cfgPath := ServiceConfigPath(norm.StateDir)
		if err := SaveServiceConfigAtomic(cfgPath, norm); err != nil {
			return PipeResponse{OK: false, Error: fmt.Sprintf("保存配置失败: %v", err)}
		}
		h.mu.Lock()
		h.cfg = norm
		h.configPath = cfgPath
		h.mu.Unlock()
		if sErr := syncDarwinServicePlist(norm, ""); sErr != nil {
			log.Printf("[service] ⚠️ 同步 macOS LaunchAgent 配置失败: %v", sErr)
		}
		if !ServiceRuntimeConfigEqual(norm, curCfg) {
			h.triggerReload()
		}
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
		return PipeResponse{OK: false, Error: "显示器恢复仅支持 Windows"}

	case PipeActionUnpinClient:
		targetFP := NormalizeFingerprint(req.Fingerprint)
		if len(targetFP) != 64 {
			return PipeResponse{OK: false, Error: "无效的 SHA-256 指纹"}
		}
		curCfg, cfgPath := h.currentConfig()
		store := NewTrustedClientStore(AuthorizedClientsFilePath(curCfg.StateDir), curCfg.AllowClients)
		removedDyn := store.Unpin(targetFP)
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
		} else if removedDyn {
			if host := h.getActiveHost(); host != nil {
				host.SyncTrustedClients()
			}
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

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

	case PipeActionStartPairing:
		curCfg, cfgPath := h.currentConfig()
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

	case PipeActionSyncClients, PipeActionHostUpdating,
		PipeActionExtendStatus, PipeActionExtendConnect, PipeActionExtendUpdate, PipeActionExtendDisconnect,
		PipeActionFilePeers, PipeActionFileRoots, PipeActionFileList,
		PipeActionFileMkdir, PipeActionFileRename, PipeActionFileDelete,
		PipeActionFileStartTransfer, PipeActionFileCancelTransfer, PipeActionFileRetryTransfer,
		PipeActionFileClearTransfers, PipeActionFileTransfers:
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

	handler := &darwinSvcHandler{
		cfg:        norm,
		configPath: cfgPath,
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
			DisableAutoStreamer: curCfg.DisableAutoStreamer,
			BindIP:              curCfg.BindIP,
			UseUPnP:             curCfg.UseUPnP,
			StateDir:            curCfg.StateDir,
			AllowClients:        append([]string(nil), curCfg.AllowClients...),
			StrictMTLS:          curCfg.StrictMTLS,
			AutoPinClients:      curCfg.AutoPinClients,
			InServiceMode:       true,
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
	guiExe := ""
	for _, cand := range []string{
		filepath.Join(dir, "ldq-remote"),
		filepath.Join(dir, "ldq-remote-darwin-arm64"),
		filepath.Join(dir, "ldq-remote-darwin-amd64"),
	} {
		if st, sErr := os.Stat(cand); sErr == nil && !st.IsDir() {
			guiExe = cand
			break
		}
	}
	if guiExe == "" {
		return fmt.Errorf("未找到桌面控制台二进制 (%s/ldq-remote)", dir)
	}
	cmd := exec.Command(guiExe, args...)
	cmd.Dir = dir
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
