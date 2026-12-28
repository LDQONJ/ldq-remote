//go:build windows

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	firewallRuleName        = "LDQ Remote Service"
	legacyFirewallRuleName  = "LDQ Tunnel Service"
	maxServiceLogBytes      = 5 * 1024 * 1024
	wtsConsoleConnectEvent  = 1
	wtsSessionLogonEvent    = 5
	childGracefulStopWait   = 10 * time.Second
	childRestartBackoffWait = 3 * time.Second
)

var (
	modSasDLL                  = windows.NewLazySystemDLL("sas.dll")
	procSendSA                 = modSasDLL.NewProc("SendSAS")
	modWtsapi32DLL             = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQueryUserToken      = modWtsapi32DLL.NewProc("WTSQueryUserToken")
	modUserenvDLL              = windows.NewLazySystemDLL("userenv.dll")
	procCreateEnvironmentBlock = modUserenvDLL.NewProc("CreateEnvironmentBlock")
	procDestroyEnvBlock        = modUserenvDLL.NewProc("DestroyEnvironmentBlock")
)

func resolveDarwinPreferredStateDir() string {
	return ""
}

func resolveDarwinPreferredLogPath() string {
	return ""
}

func IsLinuxSystemServiceInstalled() bool {
	return false
}

func InstallService(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
	runArgs, err := BuildServiceRunArgs(opts)
	if err != nil {
		return ServiceStatusInfo{}, err
	}

	exePath, err := resolveInstallServiceExecutablePath(opts.ServiceExePath)
	if err != nil {
		return ServiceStatusInfo{}, err
	}

	if !opts.DisableAutoStreamer && !strings.EqualFold(strings.TrimSpace(opts.StreamTargetAddr), "off") {
		dir := filepath.Dir(exePath)
		st1, err1 := os.Stat(filepath.Join(dir, "ldq-remote-streamer.exe"))
		st2, err2 := os.Stat(filepath.Join(dir, "ldq-streamer.exe"))
		if (err1 != nil || st1.IsDir()) && (err2 != nil || st2.IsDir()) {
			log.Printf("[service] ⚠️ 提示: 未在 %s 找到同目录 ldq-remote-streamer.exe，串流功能需同目录放置该文件", dir)
		}
	}

	m, err := mgr.Connect()
	if err != nil {
		return ServiceStatusInfo{}, wrapAdminPrivilegeError("连接 Windows 服务管理器失败", err)
	}
	defer m.Disconnect()

	binCmd := buildEscapedCommandLine(exePath, runArgs)
	startType := uint32(mgr.StartAutomatic)
	if opts.DisableBootAutostart {
		startType = mgr.StartManual
	}
	svcCfg := mgr.Config{
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:        startType,
		ErrorControl:     mgr.ErrorNormal,
		BinaryPathName:   binCmd,
		DisplayName:      ServiceDisplayName,
		Description:      ServiceDescription,
		ServiceStartName: "LocalSystem",
		DelayedAutoStart: !opts.DisableBootAutostart && opts.DelayedAutoStart,
	}

	// Clean up legacy LdqTunnelService before registering LdqRemoteService so they do not conflict.
	cleanupLegacyTunnelService(m)

	var s *mgr.Service
	existing, openErr := m.OpenService(ServiceName)
	if openErr == nil {
		if stopErr := stopServiceAndWait(existing, 20*time.Second); stopErr != nil {
			existing.Close()
			return ServiceStatusInfo{}, fmt.Errorf("停止旧服务失败: %w", stopErr)
		}
		if err := existing.UpdateConfig(svcCfg); err != nil {
			existing.Close()
			return ServiceStatusInfo{}, fmt.Errorf("更新服务配置失败: %w", err)
		}
		s = existing
	} else {
		created, createErr := m.CreateService(ServiceName, exePath, svcCfg, runArgs...)
		if createErr != nil {
			return ServiceStatusInfo{}, wrapAdminPrivilegeError("创建 Windows 服务失败", createErr)
		}
		s = created
	}
	defer s.Close()

	_ = configureServiceRecovery(s)
	if err := ensureSoftwareSASPolicy(); err != nil {
		log.Printf("[service] ⚠️ 设置 SoftwareSASGeneration 策略失败 (不影响基础锁屏抓屏): %v", err)
	}
	ensureFirewallRule(exePath)

	cfg := ServiceConfigFromInstallOptions(opts)
	normCfg, nErr := cfg.Normalized()
	if nErr != nil {
		return ServiceStatusInfo{}, nErr
	}
	if cErr := SaveServiceConfigAtomic(ServiceConfigPath(normCfg.StateDir), normCfg); cErr != nil {
		return ServiceStatusInfo{}, fmt.Errorf("写入受保护的服务配置文件失败: %w", cErr)
	}

	if opts.StartNow {
		CleanupStaleUserStreamer()
		if err := s.Start(); err != nil {
			return ServiceStatusInfo{}, fmt.Errorf("服务已安装但启动失败: %w", err)
		}
		if err := waitServiceState(s, svc.Running, 15*time.Second); err != nil {
			return ServiceStatusInfo{}, fmt.Errorf("等待服务进入运行态失败: %w (请检查日志 %s)", err, DefaultServiceLogPath())
		}
	}

	return inspectService(s)
}

func cleanupLegacyTunnelService(m *mgr.Mgr) {
	if legacyServiceName == "" || legacyServiceName == ServiceName {
		return
	}
	legacy, err := m.OpenService(legacyServiceName)
	if err != nil {
		return
	}
	defer legacy.Close()
	_ = stopServiceAndWait(legacy, 15*time.Second)
	_ = legacy.Delete()
	_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+legacyFirewallRuleName).Run()
}

func UninstallService() error {
	m, err := mgr.Connect()
	if err != nil {
		return wrapAdminPrivilegeError("连接 Windows 服务管理器失败", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			cleanupLegacyTunnelService(m)
			return fmt.Errorf("服务 %s 尚未安装", ServiceName)
		}
		return wrapAdminPrivilegeError("打开服务失败", err)
	}
	defer s.Close()

	if err := stopServiceAndWait(s, 20*time.Second); err != nil {
		return fmt.Errorf("停止服务失败: %w", err)
	}
	if err := s.Delete(); err != nil {
		return wrapAdminPrivilegeError("删除服务失败", err)
	}
	cleanupLegacyTunnelService(m)
	removeFirewallRule()
	CleanupStaleUserStreamer()
	return nil
}

func StartInstalledService() (ServiceStatusInfo, error) {
	m, err := mgr.Connect()
	if err != nil {
		return ServiceStatusInfo{}, wrapAdminPrivilegeError("连接 Windows 服务管理器失败", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return ServiceStatusInfo{}, wrapServiceOpenError(err)
	}
	defer s.Close()

	st, err := s.Query()
	if err == nil && st.State == svc.Running {
		return inspectService(s)
	}
	if cfg, cfgErr := s.Config(); cfgErr == nil {
		if regExe := ExtractServiceBinaryExe(cfg.BinaryPathName); IsDesktopGUIBinaryName(regExe) {
			return ServiceStatusInfo{}, fmt.Errorf(
				"服务当前注册的启动程序是桌面控制台 %s 而非 ldq-remote-service.exe，请先重新在界面应用配置或以管理员身份运行 ldq-remote-service.exe service install",
				filepath.Base(regExe),
			)
		}
	}
	CleanupStaleUserStreamer()
	if err := s.Start(); err != nil {
		return ServiceStatusInfo{}, fmt.Errorf("启动服务失败: %w", err)
	}
	if err := waitServiceState(s, svc.Running, 15*time.Second); err != nil {
		return ServiceStatusInfo{}, err
	}
	return inspectService(s)
}

func StopInstalledService() error {
	m, err := mgr.Connect()
	if err != nil {
		return wrapAdminPrivilegeError("连接 Windows 服务管理器失败", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return wrapServiceOpenError(err)
	}
	defer s.Close()

	if err := stopServiceAndWait(s, 20*time.Second); err != nil {
		return err
	}
	CleanupStaleUserStreamer()
	return nil
}

func RestartInstalledService() (ServiceStatusInfo, error) {
	if err := StopInstalledService(); err != nil {
		return ServiceStatusInfo{}, err
	}
	return StartInstalledService()
}

func updateWindowsServiceBootConfig(autostart, delayed bool) error {
	m, err := mgr.Connect()
	if err != nil {
		return wrapAdminPrivilegeError("连接 Windows 服务管理器失败", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return wrapServiceOpenError(err)
	}
	defer s.Close()

	cfg, err := s.Config()
	if err != nil {
		return err
	}
	if autostart {
		cfg.StartType = mgr.StartAutomatic
		cfg.DelayedAutoStart = delayed
	} else {
		cfg.StartType = mgr.StartManual
		cfg.DelayedAutoStart = false
	}
	return s.UpdateConfig(cfg)
}

func SetInstalledServiceAutostart(enabled bool) error {
	info, _ := QueryServiceStatus()
	cfg := ResolveInstalledServiceConfig(info)
	if cfg.StateDir != "" {
		cfg.DisableBootAutostart = !enabled
		_ = SaveServiceConfigAtomic(ServiceConfigPath(cfg.StateDir), cfg)
	}
	return updateWindowsServiceBootConfig(enabled, cfg.DelayedAutoStart)
}

func QueryServiceStatus() (ServiceStatusInfo, error) {
	scmHandle, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return ServiceStatusInfo{}, wrapAdminPrivilegeError("连接 Windows 服务管理器失败", err)
	}
	defer windows.CloseServiceHandle(scmHandle)

	svcPtr, err := windows.UTF16PtrFromString(ServiceName)
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	svcHandle, err := windows.OpenService(
		scmHandle,
		svcPtr,
		windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return ServiceStatusInfo{
				Installed: false,
				Name:      ServiceName,
				State:     "未安装",
				LogPath:   DefaultServiceLogPath(),
			}, nil
		}
		return ServiceStatusInfo{}, wrapServiceOpenError(err)
	}
	s := &mgr.Service{Name: ServiceName, Handle: svcHandle}
	defer s.Close()
	return inspectService(s)
}

func RunService(hostArgs []string) error {
	isSvc, err := svc.IsWindowsService()
	if err != nil {
		return fmt.Errorf("检测 Windows 服务上下文失败: %w", err)
	}
	if !isSvc {
		return fmt.Errorf("`service run` 仅供 Windows SCM 服务管理器在后台调用；请先以管理员身份执行 `ldq-remote-service.exe service install ...`")
	}

	exePath, err := resolvedExecutablePath()
	if err != nil {
		return err
	}
	exeDir := filepath.Dir(exePath)
	_ = os.Chdir(exeDir)

	logPath := DefaultServiceLogPath()
	logFile, logHandle, err := openInheritableLogFile(logPath)
	if err != nil {
		return fmt.Errorf("打开服务日志文件 %s 失败: %w", logPath, err)
	}
	defer logFile.Close()
	log.SetOutput(logFile)
	log.SetFlags(log.LstdFlags)
	setServiceLogHandle(logHandle)
	defer setServiceLogHandle(0)

	log.Printf("[service] 启动 %s (exe=%s, args=%d)", ServiceName, exePath, len(hostArgs))
	enableRequiredServicePrivileges()

	handler := &ldqSvcHandler{
		exePath:   exePath,
		exeDir:    exeDir,
		hostArgs:  append([]string(nil), hostArgs...),
		logHandle: logHandle,
		reloadCh:  make(chan struct{}, 1),
	}
	handler.initConfigFromArgs()
	return svc.Run(ServiceName, handler)
}

func WatchStopEventHandle(ctx context.Context, handleVal uint64, cancel context.CancelFunc) {
	if handleVal == 0 || cancel == nil {
		return
	}
	h := windows.Handle(handleVal)
	go func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			res, err := windows.WaitForSingleObject(h, 500)
			if res == windows.WAIT_OBJECT_0 || err != nil {
				cancel()
				return
			}
		}
	}()
}

func WatchSignalEventHandle(ctx context.Context, handleVal uint64, onSignal func()) {
	if handleVal == 0 || onSignal == nil {
		return
	}
	h := windows.Handle(handleVal)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			res, err := windows.WaitForSingleObject(h, 500)
			if res == windows.WAIT_OBJECT_0 {
				onSignal()
				continue
			}
			if err != nil {
				return
			}
		}
	}()
}

func SignalEventHandle(handleVal uint64) error {
	if handleVal == 0 {
		return fmt.Errorf("invalid event handle 0")
	}
	return windows.SetEvent(windows.Handle(handleVal))
}

// CleanupStaleUserStreamer terminates leftover ldq-remote-streamer.exe (and legacy ldq-streamer.exe) processes
// so the Session 1 SYSTEM host can spawn an elevated SYSTEM capture daemon on clean start.
func CleanupStaleUserStreamer() {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return
	}
	for {
		name := windows.UTF16ToString(pe.ExeFile[:])
		if strings.EqualFold(name, "ldq-remote-streamer.exe") || strings.EqualFold(name, "ldq-streamer.exe") {
			if proc, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pe.ProcessID); err == nil {
				_ = windows.TerminateProcess(proc, 0)
				_, _ = windows.WaitForSingleObject(proc, 1000)
				_ = windows.CloseHandle(proc)
			}
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
}

type ldqSvcHandler struct {
	exePath      string
	exeDir       string
	hostArgs     []string
	logHandle    windows.Handle
	reloadCh      chan struct{}
	configWriteMu sync.Mutex
	mu            sync.RWMutex
	cfg          ServiceConfig
	configPath   string
	hostRunning  bool
	activeSessID uint32
	lastExitCode uint32
	activeHostMu sync.Mutex
	activeHost   *HostService
	updating     atomic.Bool
}

func (h *ldqSvcHandler) setActiveHost(host *HostService) {
	h.activeHostMu.Lock()
	h.activeHost = host
	h.activeHostMu.Unlock()
}

func (h *ldqSvcHandler) getActiveHost() *HostService {
	h.activeHostMu.Lock()
	host := h.activeHost
	h.activeHostMu.Unlock()
	return host
}

func (h *ldqSvcHandler) initConfigFromArgs() {
	opts := ParseServiceRunArgs(h.hostArgs)
	cfg := ServiceConfigFromInstallOptions(opts)
	if dir, err := ResolveServiceStateDir(cfg.StateDir); err == nil && dir != "" {
		cfg.StateDir = dir
	}
	cfgPath := ServiceConfigPath(cfg.StateDir)
	if cfgPath != "" {
		if diskCfg, err := LoadServiceConfig(cfgPath); err == nil {
			if diskCfg.StateDir == "" {
				diskCfg.StateDir = cfg.StateDir
			}
			cfg = diskCfg
		}
	}
	if cfg.Room == "" {
		if room, _, err := LoadOrCreateHostRoom(cfg.StateDir); err == nil && room != "" {
			cfg.Room = room
		} else {
			cfg.Room = FormatDefaultRoom("", "")
		}
	}
	h.mu.Lock()
	h.cfg = cfg
	h.configPath = cfgPath
	h.mu.Unlock()
}

func (h *ldqSvcHandler) currentConfig() (ServiceConfig, string) {
	h.mu.RLock()
	cfg := h.cfg
	cfgPath := h.configPath
	h.mu.RUnlock()

	if cfgPath != "" {
		if diskCfg, err := LoadServiceConfig(cfgPath); err == nil {
			if diskCfg.StateDir == "" {
				diskCfg.StateDir = cfg.StateDir
			}
			h.mu.Lock()
			h.cfg = diskCfg
			h.mu.Unlock()
			return diskCfg, cfgPath
		}
	}
	return cfg, cfgPath
}

func (h *ldqSvcHandler) currentHostArgs() []string {
	cfg, _ := h.currentConfig()
	if args, err := cfg.ToHostArgs(); err == nil && len(args) > 0 {
		return args
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return append([]string(nil), h.hostArgs...)
}

func (h *ldqSvcHandler) setRuntimeState(running bool, sessID uint32, exitCode uint32) {
	h.mu.Lock()
	h.hostRunning = running
	h.activeSessID = sessID
	h.lastExitCode = exitCode
	h.mu.Unlock()
}

func (h *ldqSvcHandler) applyConfigRuntimeDelta(norm, curCfg ServiceConfig) {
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

func (h *ldqSvcHandler) applyFreeP2PRelays(ctx context.Context, nextRelays []RelayServerEntry, _ string) error {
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
	if args, aErr := norm.ToHostArgs(); aErr == nil {
		h.hostArgs = args
	}
	h.mu.Unlock()
	h.configWriteMu.Unlock()

	if host := h.getActiveHost(); host != nil {
		updCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err := host.UpdateRelayServers(updCtx, norm.RelayServers); err != nil {
			return err
		}
	}
	return nil
}

func (h *ldqSvcHandler) triggerReload() {
	if h.reloadCh == nil {
		return
	}
	select {
	case h.reloadCh <- struct{}{}:
	default:
	}
}

func (h *ldqSvcHandler) HandleControlPipeRequest(req PipeRequest) PipeResponse {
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
		if strings.TrimSpace(incoming.StateDir) == "" {
			incoming.StateDir = curCfg.StateDir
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
		if args, aErr := norm.ToHostArgs(); aErr == nil {
			h.hostArgs = args
		}
		h.mu.Unlock()
		h.configWriteMu.Unlock()

		log.Printf("[service] 🔄 收到桌面控制台配置热更新 (room=%s server=%s strictMTLS=%v bootAuto=%v delayed=%v)",
			norm.Room, norm.ServerAddr, norm.StrictMTLS, !norm.DisableBootAutostart, norm.DelayedAutoStart)
		if norm.DisableBootAutostart != curCfg.DisableBootAutostart || norm.DelayedAutoStart != curCfg.DelayedAutoStart {
			if sErr := updateWindowsServiceBootConfig(!norm.DisableBootAutostart, norm.DelayedAutoStart); sErr != nil {
				log.Printf("[service] ⚠️ 更新服务启动类型失败: %v", sErr)
			}
		}
		h.applyConfigRuntimeDelta(norm, curCfg)
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionRestartHost:
		log.Printf("[service] 🔄 收到桌面控制台重启请求，重启 host 子进程...")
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
		removedDynamic := store.UnpinWithOptions(targetFP, !req.SkipTombstone)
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
			if args, aErr := curCfg.ToHostArgs(); aErr == nil {
				h.hostArgs = args
			}
			h.mu.Unlock()
			h.triggerReload()
		} else if removedDynamic || !req.SkipTombstone {
			h.syncRunningHostClients()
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
		h.syncRunningHostClients()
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
				if args, aErr := curCfg.ToHostArgs(); aErr == nil {
					h.hostArgs = args
				}
				h.mu.Unlock()
				h.triggerReload()
				time.Sleep(350 * time.Millisecond)
			}
		}
		pairReq := PipeRequest{
			Action:            PipeActionStartPairing,
			ClientFingerprint: curCfg.LocalClientFingerprint,
		}
		if strings.TrimSpace(req.ClientFingerprint) != "" {
			pairReq.ClientFingerprint = req.ClientFingerprint
		}
		pairResp, pErr := h.callActiveHostWithRetry(pairReq, 2500*time.Millisecond)
		if pErr != nil {
			return PipeResponse{OK: false, Error: fmt.Sprintf("开启配对失败，请确认后台服务已运行：%v", pErr)}
		}
		if !pairResp.OK || pairResp.Pairing == nil {
			return PipeResponse{OK: false, Error: pairResp.Error}
		}
		reply := h.buildStatusReply(req.LogLines)
		reply.Pairing = pairResp.Pairing
		return PipeResponse{OK: true, Pairing: pairResp.Pairing, Status: &reply}

	case PipeActionCancelPairing, PipeActionGetPairing:
		pairResp, pErr := h.callActiveHostWithRetry(PipeRequest{Action: req.Action}, 600*time.Millisecond)
		if pErr != nil {
			if req.Action == PipeActionGetPairing {
				st := PairingStatusReply{MaxAttempts: pairingMaxAttempts}
				return PipeResponse{OK: true, Pairing: &st}
			}
			return PipeResponse{OK: false, Error: pErr.Error()}
		}
		if !pairResp.OK {
			return PipeResponse{OK: false, Error: pairResp.Error}
		}
		reply := h.buildStatusReply(req.LogLines)
		reply.Pairing = pairResp.Pairing
		return PipeResponse{OK: true, Pairing: pairResp.Pairing, Status: &reply}

	case PipeActionSyncClients:
		h.syncRunningHostClients()
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionKickController:
		if host := h.getActiveHost(); host != nil {
			resp := host.HandleControlPipeRequest(req)
			if !resp.OK {
				return resp
			}
		}
		reply := h.buildStatusReply(req.LogLines)
		return PipeResponse{OK: true, Status: &reply}

	case PipeActionForwardSyncClientListeners, PipeActionForwardLoopTrace:
		if host := h.getActiveHost(); host != nil {
			return host.HandleControlPipeRequest(req)
		}
		return PipeResponse{OK: false, Error: "后台 HostService 尚未就绪"}

	case PipeActionLaunchDesktopTray:
		if lErr := launchInteractiveUserTray(h.exeDir, !req.ShowWindow); lErr != nil {
			return PipeResponse{OK: false, Error: lErr.Error()}
		}
		return PipeResponse{OK: true}

	case PipeActionHostUpdating:
		h.updating.Store(true)
		if host := h.getActiveHost(); host != nil {
			host.BeginHostUpdate()
		}
		return PipeResponse{OK: true}

	case PipeActionExtendStatus, PipeActionExtendConnect, PipeActionExtendUpdate, PipeActionExtendDisconnect:
		maxWait := 1200 * time.Millisecond
		if req.Action == PipeActionExtendStatus {
			maxWait = 350 * time.Millisecond
		}
		extResp, extErr := h.callActiveHostWithRetry(req, maxWait)
		if extErr != nil {
			return PipeResponse{OK: false, Error: extErr.Error()}
		}
		return PipeResponse{OK: extResp.OK, Error: extResp.Error, Extend: extResp.Extend}

	case PipeActionFilePeers, PipeActionFileRoots, PipeActionFileList,
		PipeActionFileMkdir, PipeActionFileRename, PipeActionFileDelete,
		PipeActionFileStartTransfer, PipeActionFileCancelTransfer, PipeActionFileRetryTransfer,
		PipeActionFileClearTransfers, PipeActionFileTransfers:
		maxWait := 1200 * time.Millisecond
		if req.Action == PipeActionFilePeers || req.Action == PipeActionFileTransfers {
			maxWait = 350 * time.Millisecond
		}
		fResp, fErr := h.callActiveHostWithRetry(req, maxWait)
		if fErr != nil {
			return PipeResponse{OK: false, Error: fErr.Error()}
		}
		return PipeResponse{OK: fResp.OK, Error: fResp.Error, FileResp: fResp.FileResp}

	default:
		return PipeResponse{OK: false, Error: fmt.Sprintf("未知控制指令: %s", req.Action)}
	}
}

func (h *ldqSvcHandler) syncRunningHostClients() {
	if host := h.getActiveHost(); host != nil {
		host.SyncTrustedClients()
	}
}

func (h *ldqSvcHandler) callActiveHostWithRetry(req PipeRequest, maxWait time.Duration) (PipeResponse, error) {
	deadline := time.Now().Add(maxWait)
	for {
		if host := h.getActiveHost(); host != nil {
			return host.HandleControlPipeRequest(req), nil
		}
		if time.Now().After(deadline) {
			return PipeResponse{}, fmt.Errorf("后台 HostService 尚未就绪")
		}
		time.Sleep(80 * time.Millisecond)
	}
}

func (h *ldqSvcHandler) buildStatusReply(logLines int) PipeStatusReply {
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
	sessID := h.activeSessID
	exitCode := h.lastExitCode
	h.mu.RUnlock()

	var pairing *PairingStatusReply
	var extendStatus *ExtendDisplayStatusReply
	var activeFilePeers []FilePeerSummary
	var activeControllers []RemoteControllerInfo
	var activeTerminals []TerminalSessionInfo
	remoteControlled := false
	if hostRunning {
		if host := h.getActiveHost(); host != nil {
			st := host.PairingStatus()
			pairing = &st
			ext := host.ExtendDisplayStatus()
			extendStatus = &ext
			remoteControlled = host.IsRemoteControlled()
			activeControllers = host.SnapshotControlStatus()
			activeFilePeers = host.ActiveFilePeers()
			activeTerminals = host.ActiveTerminalSessions()
		}
	}

	return PipeStatusReply{
		PipeReachable:         true,
		ServiceRunning:        true,
		HostRunning:           hostRunning,
		RemoteControlled:      remoteControlled,
		ActiveControllers:     activeControllers,
		ActiveSessionID:       sessID,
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
		LastHostExitCode:      exitCode,
		UpdatedAtUnixMs:       time.Now().UnixMilli(),
	}
}

func (h *ldqSvcHandler) buildInProcessHostConfig() HostConfig {
	cfg, _ := h.currentConfig()
	if cfg.ServerAddr == "" && len(h.hostArgs) > 0 {
		parsed := ServiceConfigFromInstallOptions(ParseServiceRunArgs(h.hostArgs))
		if cfg.StateDir != "" && parsed.StateDir == "" {
			parsed.StateDir = cfg.StateDir
		}
		cfg = parsed
	}
	return HostConfig{
		ServerAddr:          cfg.ServerAddr,
		RelayServers:        append([]RelayServerEntry(nil), cfg.RelayServers...),
		Room:                cfg.Room,
		Token:               cfg.Token,
		ServerToken:         cfg.ServerToken,
		TargetAddr:          cfg.TargetAddr,
		StreamTargetAddr:    cfg.StreamTargetAddr,
		DisableAutoStreamer:     cfg.DisableAutoStreamer,
		DisableOverlayDiscovery: cfg.DisableOverlayDiscovery,
		BindIP:                  cfg.BindIP,
		UseUPnP:             cfg.UseUPnP,
		StateDir:              cfg.StateDir,
		AllowClients:          append([]string(nil), cfg.AllowClients...),
		StrictMTLS:            cfg.StrictMTLS,
		AutoPinClients:        cfg.AutoPinClients,
		HostClientFingerprint: cfg.LocalClientFingerprint,
		InServiceMode:         true,
		OnSendSAS: func() error {
			err := CallSendSAS(false)
			if err == nil {
				log.Printf("[service] 🔑 已通过 Session 0 SYSTEM 服务触发 Ctrl+Alt+Del (SendSAS)")
			}
			return err
		},
	}
}

func (h *ldqSvcHandler) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPreShutdown | svc.AcceptSessionChange
	changes <- svc.Status{State: svc.StartPending}
	changes <- svc.Status{State: svc.Running, Accepts: accepted}

	defer EnableHostRealtimeScheduling()()

	pipeCtx, pipeCancel := context.WithCancel(context.Background())
	stopPipe, pipeErr := StartAdminControlPipeServer(pipeCtx, ControlPipeName, h)
	if pipeErr != nil {
		log.Printf("[service] ⚠️ 管理员控制管道启动失败: %v", pipeErr)
	}
	stopStatusPipe, statusPipeErr := StartStatusPipeServer(pipeCtx, StatusPipeName, NewRedactedStatusPipeHandler(h))
	if statusPipeErr != nil {
		log.Printf("[service] ⚠️ 只读状态管道启动失败: %v", statusPipeErr)
	}
	defer func() {
		pipeCancel()
		if stopPipe != nil {
			stopPipe()
		}
		if stopStatusPipe != nil {
			stopStatusPipe()
		}
	}()
	go RunServiceFreeP2PAutoSyncLoop(pipeCtx, ServiceFreeP2PSyncOptions{
		GetConfig:   h.currentConfig,
		ApplyRelays: h.applyFreeP2PRelays,
	})

	for {
		if h.updating.Load() {
			if h.waitRetryOrStop(30*time.Second, r, changes) {
				return false, 0
			}
			h.updating.Store(false)
			continue
		}
		consoleSID := currentConsoleSessionID()
		hostCfg := h.buildInProcessHostConfig()
		hostSvc, err := StartHost(hostCfg)
		if err != nil {
			h.setActiveHost(nil)
			h.setRuntimeState(false, consoleSID, 1)
			log.Printf("[service] ⚠️ 在 Session 0 启动服务内宿主失败: %v (将在 3 秒后重试)", err)
			if h.waitRetryOrStop(childRestartBackoffWait, r, changes) {
				return false, 0
			}
			continue
		}

		hostCtx, hostCancel := context.WithCancel(context.Background())
		hostDoneCh := make(chan error, 1)
		go func() {
			hostDoneCh <- hostSvc.Run(hostCtx)
		}()

		h.setActiveHost(hostSvc)
		h.setRuntimeState(true, consoleSID, 0)
		log.Printf("[service] ✅ 已在 Session 0 SYSTEM 服务进程内启动 HostService (当前控制台 Session %d, room=%s)",
			consoleSID, hostCfg.Room)

		shouldRestart, immediate, shouldExit := h.superviseInProcessHost(hostSvc, hostCancel, hostDoneCh, consoleSID, r, changes)
		if shouldExit {
			h.setRuntimeState(false, currentConsoleSessionID(), 0)
			log.Printf("[service] 🛑 服务已停止")
			return false, 0
		}
		if !shouldRestart {
			return false, 0
		}
		if h.updating.Load() {
			if h.waitRetryOrStop(30*time.Second, r, changes) {
				return false, 0
			}
			h.updating.Store(false)
			continue
		}
		if !immediate && h.waitRetryOrStop(childRestartBackoffWait, r, changes) {
			return false, 0
		}
	}
}

func stopInProcessHost(hostSvc *HostService, hostCancel context.CancelFunc, hostDoneCh <-chan error, timeout time.Duration) {
	if hostCancel != nil {
		hostCancel()
	}
	if hostSvc != nil {
		_ = hostSvc.Close()
	}
	if hostDoneCh == nil {
		return
	}
	select {
	case <-hostDoneCh:
	case <-time.After(timeout):
	}
}

func (h *ldqSvcHandler) superviseInProcessHost(
	hostSvc *HostService,
	hostCancel context.CancelFunc,
	hostDoneCh <-chan error,
	curSID uint32,
	r <-chan svc.ChangeRequest,
	changes chan<- svc.Status,
) (restart bool, immediate bool, exit bool) {
	for {
		select {
		case runErr := <-hostDoneCh:
			h.setActiveHost(nil)
			_ = hostSvc.Close()
			var exitCode uint32
			if runErr != nil {
				exitCode = 1
			}
			h.setRuntimeState(false, curSID, exitCode)
			log.Printf("[service] ⚠️ Session 0 服务内宿主退出 (err=%v)", runErr)
			return true, false, false

		case <-h.reloadCh:
			h.setActiveHost(nil)
			h.setRuntimeState(false, curSID, 0)
			log.Printf("[service] ♻️ 应用最新配置并立即重建服务内宿主...")
			stopInProcessHost(hostSvc, hostCancel, hostDoneCh, 8*time.Second)
			return true, true, false

		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus

			case svc.Stop, svc.Shutdown, svc.PreShutdown:
				changes <- svc.Status{State: svc.StopPending, WaitHint: 15000}
				h.setActiveHost(nil)
				stopInProcessHost(hostSvc, hostCancel, hostDoneCh, childGracefulStopWait)
				return false, false, true

			case svc.SessionChange:
				newID := currentConsoleSessionID()
				if newID != 0 && newID != curSID {
					prevID := curSID
					curSID = newID
					h.setRuntimeState(true, newID, 0)
					log.Printf("[service] 🔄 控制台会话切换: Session %d -> Session %d，通知宿主无缝迁移捕获端 (保持加密隧道不断连)...", prevID, newID)
					go hostSvc.NotifyConsoleSessionChanged()
				}
			}
		}
	}
}

func (h *ldqSvcHandler) waitRetryOrStop(d time.Duration, r <-chan svc.ChangeRequest, changes chan<- svc.Status) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return false
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown, svc.PreShutdown:
				changes <- svc.Status{State: svc.StopPending, WaitHint: 5000}
				return true
			case svc.SessionChange:
				if windows.WTSGetActiveConsoleSessionId() != 0xFFFFFFFF {
					return false
				}
			}
		}
	}
}

func CallSendSAS(asUser bool) error {
	if err := modSasDLL.Load(); err != nil {
		return err
	}
	if err := procSendSA.Find(); err != nil {
		return err
	}
	var flag uintptr
	if asUser {
		flag = 1
	}
	_, _, _ = procSendSA.Call(flag)
	return nil
}

func duplicateSystemTokenForSession(consoleSessionID uint32) (windows.Token, error) {
	var curToken windows.Token
	if err := windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ADJUST_PRIVILEGES,
		&curToken,
	); err != nil {
		return 0, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer curToken.Close()

	_ = enableTokenPrivilege(curToken, "SeTcbPrivilege")
	_ = enableTokenPrivilege(curToken, "SeAssignPrimaryTokenPrivilege")
	_ = enableTokenPrivilege(curToken, "SeIncreaseQuotaPrivilege")

	var newToken windows.Token
	if err := windows.DuplicateTokenEx(
		curToken,
		windows.TOKEN_ALL_ACCESS,
		nil,
		windows.SecurityImpersonation,
		windows.TokenPrimary,
		&newToken,
	); err != nil {
		return 0, fmt.Errorf("DuplicateTokenEx: %w", err)
	}

	if consoleSessionID != 0 {
		if err := windows.SetTokenInformation(
			newToken,
			windows.TokenSessionId,
			(*byte)(unsafe.Pointer(&consoleSessionID)),
			uint32(unsafe.Sizeof(consoleSessionID)),
		); err != nil {
			_ = newToken.Close()
			return 0, fmt.Errorf("SetTokenInformation(TokenSessionId=%d): %w", consoleSessionID, err)
		}
	}
	return newToken, nil
}

func enableRequiredServicePrivileges() {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		log.Printf("[service] ⚠️ OpenProcessToken 失败: %v", err)
		return
	}
	defer tok.Close()
	for _, priv := range []string{"SeTcbPrivilege", "SeAssignPrimaryTokenPrivilege", "SeIncreaseQuotaPrivilege"} {
		if err := enableTokenPrivilege(tok, priv); err != nil {
			log.Printf("[service] ⚠️ 启用特权 %s 失败: %v", priv, err)
		}
	}
}

func enableTokenPrivilege(tok windows.Token, privName string) error {
	ptr, err := windows.UTF16PtrFromString(privName)
	if err != nil {
		return err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, ptr, &luid); err != nil {
		return err
	}
	tp := windows.Tokenprivileges{
		PrivilegeCount: 1,
		Privileges: [1]windows.LUIDAndAttributes{
			{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED},
		},
	}
	return windows.AdjustTokenPrivileges(tok, false, &tp, uint32(unsafe.Sizeof(tp)), nil, nil)
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func openInheritableLogFile(logPath string) (*os.File, windows.Handle, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return nil, 0, err
	}
	if st, err := os.Stat(logPath); err == nil && st.Size() >= maxServiceLogBytes {
		prev := logPath + ".prev"
		_ = os.Remove(prev)
		_ = os.Rename(logPath, prev)
	}
	pathPtr, err := windows.UTF16PtrFromString(logPath)
	if err != nil {
		return nil, 0, err
	}
	sa := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	h, err := windows.CreateFile(
		pathPtr,
		windows.FILE_APPEND_DATA|windows.SYNCHRONIZE|windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		&sa,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, 0, err
	}
	f := os.NewFile(uintptr(h), logPath)
	return f, windows.Handle(f.Fd()), nil
}

func ensureSoftwareSASPolicy() error {
	k, _, err := registry.CreateKey(
		registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`,
		registry.QUERY_VALUE|registry.SET_VALUE,
	)
	if err != nil {
		return err
	}
	defer k.Close()

	val, _, err := k.GetIntegerValue("SoftwareSASGeneration")
	if err == nil && val >= 1 {
		return nil
	}
	return k.SetDWordValue("SoftwareSASGeneration", 1)
}

func ensureFirewallRule(exePath string) {
	_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+legacyFirewallRuleName).Run()
	_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+firewallRuleName).Run()
	_ = exec.Command(
		"netsh", "advfirewall", "firewall", "add", "rule",
		"name="+firewallRuleName,
		"dir=in",
		"action=allow",
		"program="+exePath,
		"enable=yes",
		"profile=any",
	).Run()
}

func removeFirewallRule() {
	_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+firewallRuleName).Run()
	_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+legacyFirewallRuleName).Run()
}

func configureServiceRecovery(s *mgr.Service) error {
	actions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
	}
	if err := s.SetRecoveryActions(actions, 86400); err != nil {
		return err
	}
	return s.SetRecoveryActionsOnNonCrashFailures(true)
}

func stopServiceAndWait(s *mgr.Service, timeout time.Duration) error {
	st, err := s.Query()
	if err == nil && st.State == svc.Stopped {
		return nil
	}
	if _, err := s.Control(svc.Stop); err != nil {
		st2, qErr := s.Query()
		if qErr == nil && st2.State == svc.Stopped {
			return nil
		}
		if !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) && !errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) {
			return err
		}
	}
	return waitServiceState(s, svc.Stopped, timeout)
}

func waitServiceState(s *mgr.Service, target svc.State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == target {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("等待服务状态超时 (%s)", formatSvcState(target))
}

func inspectService(s *mgr.Service) (ServiceStatusInfo, error) {
	st, err := s.Query()
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	cfg, cfgErr := s.Config()
	info := ServiceStatusInfo{
		Installed: true,
		Name:      ServiceName,
		State:     formatSvcState(st.State),
		LogPath:   DefaultServiceLogPath(),
	}
	if cfgErr == nil {
		info.BinaryPath = cfg.BinaryPathName
		info.StartType = formatStartType(cfg.StartType, cfg.DelayedAutoStart)
	}
	return info, nil
}

func formatSvcState(st svc.State) string {
	switch st {
	case svc.Stopped:
		return "已停止 (Stopped)"
	case svc.StartPending:
		return "正在启动 (StartPending)"
	case svc.StopPending:
		return "正在停止 (StopPending)"
	case svc.Running:
		return "运行中 (Running)"
	case svc.ContinuePending:
		return "继续中 (ContinuePending)"
	case svc.PausePending:
		return "暂停中 (PausePending)"
	case svc.Paused:
		return "已暂停 (Paused)"
	default:
		return fmt.Sprintf("未知 (%d)", st)
	}
}

func formatStartType(startType uint32, delayed bool) string {
	switch startType {
	case mgr.StartAutomatic:
		if delayed {
			return "开机延迟自动启动"
		}
		return "开机自动启动"
	case mgr.StartManual:
		return "手动启动"
	case mgr.StartDisabled:
		return "已禁用"
	default:
		return fmt.Sprintf("类型=%d", startType)
	}
}

func resolveInstallServiceExecutablePath(explicitExe string) (string, error) {
	var exePath string
	if trimmed := strings.TrimSpace(explicitExe); trimmed != "" {
		if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
			trimmed = resolved
		}
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			return "", fmt.Errorf("解析服务可执行文件路径失败: %w", err)
		}
		st, err := os.Stat(abs)
		if err != nil {
			return "", fmt.Errorf("指定的服务可执行文件不可用 (%s): %w", abs, err)
		}
		if st.IsDir() {
			return "", fmt.Errorf("指定的服务路径是目录而非可执行文件: %s", abs)
		}
		exePath = abs
	} else {
		var err error
		exePath, err = resolvedExecutablePath()
		if err != nil {
			return "", fmt.Errorf("定位当前可执行文件失败: %w", err)
		}
	}
	if IsDesktopGUIBinaryName(exePath) {
		return "", fmt.Errorf("不能将桌面控制台 %s 注册为后台服务，请确保同目录存在 ldq-remote-service.exe", filepath.Base(exePath))
	}
	return exePath, nil
}

func resolvedExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Abs(exe)
}

func buildEscapedCommandLine(exe string, args []string) string {
	var b strings.Builder
	b.WriteString(syscall.EscapeArg(exe))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(syscall.EscapeArg(a))
	}
	return b.String()
}

func wrapAdminPrivilegeError(prefix string, err error) error {
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("%s: 权限不足，请右键“以管理员身份运行” PowerShell 后重试 (%w)", prefix, err)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func wrapServiceOpenError(err error) error {
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return fmt.Errorf("服务 %s 尚未安装，请先以管理员身份运行 `ldq-remote-service.exe service install -server ...`", ServiceName)
	}
	return wrapAdminPrivilegeError("打开服务失败", err)
}

// LaunchDesktopDetached starts the sibling ldq-remote.exe GUI/tray process without inheriting
// caller handles and outside parent Job objects so installers/updaters exit immediately.
func LaunchDesktopDetached(args []string) error {
	selfExe, err := resolvedExecutablePath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(selfExe)
	guiExe := filepath.Join(dir, "ldq-remote.exe")
	st, err := os.Stat(guiExe)
	if err != nil || st.IsDir() {
		return fmt.Errorf("未找到 %s: %w", guiExe, err)
	}

	appPtr, err := windows.UTF16PtrFromString(guiExe)
	if err != nil {
		return err
	}
	cmdLine := buildEscapedCommandLine(guiExe, args)
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	baseFlags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT)
	tryCreate := func(flags uint32) (windows.ProcessInformation, error) {
		var pi windows.ProcessInformation
		cErr := windows.CreateProcess(
			appPtr,
			cmdPtr,
			nil,
			nil,
			false,
			flags,
			nil,
			dirPtr,
			&si,
			&pi,
		)
		return pi, cErr
	}

	pi, err := tryCreate(baseFlags | windows.CREATE_BREAKAWAY_FROM_JOB)
	if err != nil {
		pi, err = tryCreate(baseFlags)
		if err != nil {
			return fmt.Errorf("独立启动 %s 失败: %w", guiExe, err)
		}
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	return nil
}

func launchInteractiveUserTray(exeDir string, minimized bool) error {
	cleanDir := strings.TrimSpace(exeDir)
	if cleanDir == "" {
		if selfExe, err := resolvedExecutablePath(); err == nil {
			cleanDir = filepath.Dir(selfExe)
		}
	}
	guiExe := filepath.Join(cleanDir, "ldq-remote.exe")
	st, err := os.Stat(guiExe)
	if err != nil || st.IsDir() {
		return fmt.Errorf("未找到 %s: %w", guiExe, err)
	}

	sessionID := currentConsoleSessionID()
	if sessionID == 0 {
		return fmt.Errorf("当前无活跃桌面会话，跳过拉起托盘")
	}

	var userTok windows.Token
	r1, _, callErr := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&userTok)))
	if r1 == 0 || userTok == 0 {
		return fmt.Errorf("查询 Session %d 桌面用户令牌失败: %v", sessionID, callErr)
	}
	defer userTok.Close()

	var envBlock unsafe.Pointer
	if er1, _, _ := procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&envBlock)), uintptr(userTok), 0); er1 != 0 && envBlock != nil {
		defer procDestroyEnvBlock.Call(uintptr(envBlock))
	} else {
		envBlock = nil
	}

	var args []string
	if minimized {
		args = []string{"-minimized"}
	}
	appPtr, err := windows.UTF16PtrFromString(guiExe)
	if err != nil {
		return err
	}
	cmdLine := buildEscapedCommandLine(guiExe, args)
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(cleanDir)
	if err != nil {
		return err
	}
	desktopPtr, _ := windows.UTF16PtrFromString("winsta0\\default")

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktopPtr

	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NEW_PROCESS_GROUP)
	var pi windows.ProcessInformation
	err = windows.CreateProcessAsUser(
		userTok,
		appPtr,
		cmdPtr,
		nil,
		nil,
		false,
		flags,
		(*uint16)(envBlock),
		dirPtr,
		&si,
		&pi,
	)
	runtime.KeepAlive(desktopPtr)
	runtime.KeepAlive(appPtr)
	runtime.KeepAlive(cmdPtr)
	runtime.KeepAlive(dirPtr)
	runtime.KeepAlive(envBlock)
	if err != nil {
		return fmt.Errorf("在桌面 Session %d 启动托盘失败: %w", sessionID, err)
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	log.Printf("[service] 🖥️ 已在桌面 Session %d 以交互用户身份拉起托盘控制台 (minimized=%v)", sessionID, minimized)
	return nil
}
