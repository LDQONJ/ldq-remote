//go:build linux && !android

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	linuxSystemSystemdDir = "/etc/systemd/system"
	linuxSystemUnitPath   = linuxSystemSystemdDir + "/" + LinuxSystemdUnitName
)

func isLinuxSystemMode() bool {
	return os.Geteuid() == 0
}

func IsLinuxSystemServiceInstalled() bool {
	return fileExistsRegularLinux(linuxSystemUnitPath)
}

func linuxUserSystemdUnitPathForHome(home string) string {
	cleanHome := strings.TrimSpace(home)
	if cleanHome == "" {
		return ""
	}
	return filepath.Join(cleanHome, ".config", "systemd", "user", LinuxSystemdUnitName)
}

func linuxUserSystemdUnitPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(cfgDir) == "" {
		home, hErr := os.UserHomeDir()
		if hErr != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("无法定位用户配置目录")
		}
		cfgDir = filepath.Join(home, ".config")
	}
	return filepath.Join(cfgDir, "systemd", "user", LinuxSystemdUnitName), nil
}

func linuxSystemdUnitPath() (string, error) {
	if isLinuxSystemMode() {
		return linuxSystemUnitPath, nil
	}
	return linuxUserSystemdUnitPath()
}

func runSystemctlScope(systemMode bool, args ...string) (string, error) {
	cmdArgs := make([]string, 0, len(args)+1)
	if !systemMode {
		cmdArgs = append(cmdArgs, "--user")
	}
	cmdArgs = append(cmdArgs, args...)
	cmd := exec.Command("systemctl", cmdArgs...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func runSystemctl(args ...string) (string, error) {
	return runSystemctlScope(isLinuxSystemMode(), args...)
}

func systemdQuoteArg(s string) string {
	// Quote systemd ExecStart argument per systemd.syntax(7).
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\n\"\\'") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteByte(s[i])
		case '%':
			b.WriteString("%%")
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func renderLinuxSystemdUnit(exePath, stateDir string, systemMode bool) string {
	execStart := systemdQuoteArg(exePath) + " service run " + systemdQuoteArg("-state-dir="+stateDir)
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=LDQ Remote Background Service\n")
	if systemMode {
		b.WriteString("After=network-online.target\n")
		b.WriteString("Wants=network-online.target\n")
	} else {
		b.WriteString("After=graphical-session.target network-online.target\n")
	}
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("ExecStart=" + execStart + "\n")
	b.WriteString("Restart=always\n")
	b.WriteString("RestartSec=3\n")
	b.WriteString("KillMode=process\n")
	if systemMode {
		b.WriteString("\n[Install]\n")
		b.WriteString("WantedBy=multi-user.target\n")
	} else {
		b.WriteString("\n[Install]\n")
		b.WriteString("WantedBy=default.target\n")
	}
	return b.String()
}

func readExecStartFromUnitFile(unitPath string) string {
	raw, err := os.ReadFile(unitPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "ExecStart=") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "ExecStart="))
		}
	}
	return ""
}

func linuxServiceLogPath() string {
	if isLinuxSystemMode() || IsLinuxSystemServiceInstalled() {
		return LinuxSystemLogPath
	}
	if stateDir := strings.TrimSpace(DefaultStateDir()); stateDir != "" {
		return filepath.Join(stateDir, "service.log")
	}
	return filepath.Join(os.TempDir(), "ldq-remote-service.log")
}

func fileExistsRegularLinux(path string) bool {
	st, err := os.Stat(strings.TrimSpace(path))
	return err == nil && !st.IsDir()
}

func ensureLinuxSystemDirPerms(dir string, mode os.FileMode) error {
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	if os.Geteuid() == 0 {
		if gid, ok := linuxAdminGroupID(); ok {
			_ = os.Chown(dir, 0, gid)
		}
		_ = os.Chmod(dir, mode)
	}
	return nil
}

func resolveLinuxConfiguredLoginUser(explicit string) string {
	if clean := strings.TrimSpace(explicit); clean != "" && clean != "root" {
		return clean
	}
	if cfg, err := LoadServiceConfig(ServiceConfigPath(LinuxSystemStateDir)); err == nil {
		if clean := strings.TrimSpace(cfg.DefaultLoginUser); clean != "" && clean != "root" {
			return clean
		}
	}
	if pkUID := strings.TrimSpace(os.Getenv("PKEXEC_UID")); pkUID != "" && pkUID != "0" {
		if u, err := user.LookupId(pkUID); err == nil && u != nil && u.Username != "" && u.Username != "root" {
			return u.Username
		}
	}
	if su := strings.TrimSpace(os.Getenv("SUDO_USER")); su != "" && su != "root" {
		return su
	}
	if sess, ok := detectActiveLinuxGraphicalSession(); ok && sess.sessClass != "greeter" {
		if clean := strings.TrimSpace(sess.username); clean != "" && clean != "root" && clean != "gdm" && clean != "sddm" && clean != "lightdm" {
			return clean
		}
	}
	if u, err := user.Current(); err == nil && u != nil && u.Username != "" && u.Username != "root" {
		return u.Username
	}
	return ""
}

func migrateLinuxUserStateToSystemDirOnce(srcDir, dstDir string) {
	if strings.TrimSpace(dstDir) == "" || strings.TrimSpace(srcDir) == "" {
		return
	}
	if filepath.Clean(srcDir) == filepath.Clean(dstDir) {
		return
	}
	if fileExistsRegularLinux(filepath.Join(dstDir, "host_identity.json")) {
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

func cleanupLegacyLinuxUserServiceForUser(loginUser, explicitUserDir string) {
	if os.Geteuid() != 0 {
		return
	}
	type candidate struct {
		unitPath string
		wants    string
		u        *user.User
	}
	var cands []candidate
	seen := make(map[string]bool)
	addUnit := func(unitPath string, u *user.User) {
		clean := filepath.Clean(strings.TrimSpace(unitPath))
		if clean == "" || clean == "." || seen[clean] {
			return
		}
		seen[clean] = true
		cands = append(cands, candidate{
			unitPath: clean,
			wants:    filepath.Join(filepath.Dir(clean), "default.target.wants", LinuxSystemdUnitName),
			u:        u,
		})
	}

	var targetUser *user.User
	if cleanUser := strings.TrimSpace(loginUser); cleanUser != "" && cleanUser != "root" {
		if u, err := user.Lookup(cleanUser); err == nil && u != nil {
			targetUser = u
			if p := linuxUserSystemdUnitPathForHome(u.HomeDir); p != "" {
				addUnit(p, u)
			}
		}
	}
	if strings.TrimSpace(explicitUserDir) != "" {
		// ~/.config/ldq-remote -> ~/.config/systemd/user/ldq-remote.service
		cfgParent := filepath.Dir(filepath.Clean(explicitUserDir))
		addUnit(filepath.Join(cfgParent, "systemd", "user", LinuxSystemdUnitName), targetUser)
	}

	stoppedAny := false
	runuserBin, _ := exec.LookPath("runuser")
	for _, c := range cands {
		if !fileExistsRegularLinux(c.unitPath) && !fileExistsRegularLinux(c.wants) {
			continue
		}
		if c.u != nil && runuserBin != "" {
			rtDir := "/run/user/" + c.u.Uid
			busPath := filepath.Join(rtDir, "bus")
			if _, stErr := os.Stat(busPath); stErr == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				cmd := exec.CommandContext(ctx, runuserBin, "-u", c.u.Username, "--",
					"env", "XDG_RUNTIME_DIR="+rtDir, "DBUS_SESSION_BUS_ADDRESS=unix:path="+busPath,
					"systemctl", "--user", "disable", "--now", LinuxSystemdUnitName)
				_ = cmd.Run()
				cancel()
				stoppedAny = true
			}
		}
		_ = os.Remove(c.wants)
		_ = os.Remove(c.unitPath)
		if c.u != nil && runuserBin != "" {
			rtDir := "/run/user/" + c.u.Uid
			busPath := filepath.Join(rtDir, "bus")
			if _, stErr := os.Stat(busPath); stErr == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				cmd := exec.CommandContext(ctx, runuserBin, "-u", c.u.Username, "--",
					"env", "XDG_RUNTIME_DIR="+rtDir, "DBUS_SESSION_BUS_ADDRESS=unix:path="+busPath,
					"systemctl", "--user", "daemon-reload")
				_ = cmd.Run()
				cancel()
			}
		}
	}
	if stoppedAny {
		time.Sleep(180 * time.Millisecond)
	}
}

func applyLinuxSystemdAutostartState(systemMode bool, enabled bool) error {
	verb := "disable"
	if enabled {
		verb = "enable"
	}
	if out, err := runSystemctlScope(systemMode, verb, LinuxSystemdUnitName); err != nil {
		return fmt.Errorf("修改服务开机自启失败: %s (%w)", out, err)
	}
	return nil
}

func InstallService(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
	if !isLinuxSystemMode() && IsLinuxSystemServiceInstalled() && !opts.UserAgentOnly {
		return ServiceStatusInfo{}, fmt.Errorf("修改或升级系统级 Linux 后台服务需要管理员权限: %w", os.ErrPermission)
	}

	exePath := strings.TrimSpace(opts.ServiceExePath)
	if exePath == "" {
		selfExe, err := os.Executable()
		if err != nil {
			return ServiceStatusInfo{}, fmt.Errorf("无法定位当前程序路径: %w", err)
		}
		exePath = selfExe
	}
	if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil && strings.TrimSpace(resolved) != "" {
		exePath = resolved
	}
	if abs, aErr := filepath.Abs(exePath); aErr == nil {
		exePath = abs
	}
	if IsDesktopGUIBinaryName(exePath) {
		return ServiceStatusInfo{}, fmt.Errorf("拒绝将桌面控制台程序 (%s) 注册为后台服务", filepath.Base(exePath))
	}

	var stateDir string
	var loginUser string
	var srcUserDir string
	if isLinuxSystemMode() {
		loginUser = resolveLinuxConfiguredLoginUser(opts.DefaultLoginUser)
		srcUserDir = strings.TrimSpace(opts.SourceUserStateDir)
		if srcUserDir == "" && strings.TrimSpace(opts.StateDir) != "" &&
			filepath.Clean(opts.StateDir) != filepath.Clean(LinuxSystemStateDir) {
			srcUserDir = strings.TrimSpace(opts.StateDir)
		}
		if srcUserDir == "" && loginUser != "" {
			if u, uErr := user.Lookup(loginUser); uErr == nil && u != nil && strings.TrimSpace(u.HomeDir) != "" {
				srcUserDir = filepath.Join(u.HomeDir, ".config", "ldq-remote")
			}
		}

		// Preserve an explicit non-user system state dir (e.g. headless custom -state-dir)
		// while redirecting user ~/.config/ldq-remote installs into canonical /var/lib/ldq-remote.
		explicitDir := strings.TrimSpace(opts.StateDir)
		if explicitDir != "" && srcUserDir != "" && filepath.Clean(explicitDir) == filepath.Clean(srcUserDir) {
			stateDir = LinuxSystemStateDir
		} else if explicitDir != "" {
			var rErr error
			stateDir, rErr = ResolveServiceStateDir(explicitDir)
			if rErr != nil {
				return ServiceStatusInfo{}, fmt.Errorf("解析 state-dir 失败: %w", rErr)
			}
		} else {
			stateDir = LinuxSystemStateDir
		}

		if mkErr := ensureLinuxSystemDirPerms(stateDir, 0o751); mkErr != nil {
			return ServiceStatusInfo{}, fmt.Errorf("创建系统状态目录失败: %w", mkErr)
		}
		_ = ensureLinuxSystemDirPerms(filepath.Dir(LinuxSystemLogPath), 0o750)
		migrateLinuxUserStateToSystemDirOnce(srcUserDir, stateDir)

		opts.StateDir = stateDir
		if loginUser != "" {
			opts.DefaultLoginUser = loginUser
		}
		opts.UserAgentOnly = false
	} else {
		var err error
		stateDir, err = ResolveServiceStateDir(opts.StateDir)
		if err != nil {
			return ServiceStatusInfo{}, fmt.Errorf("解析 state-dir 失败: %w", err)
		}
		opts.StateDir = stateDir
	}

	if strings.TrimSpace(opts.Room) == "" {
		if room, _, rErr := LoadOrCreateHostRoom(stateDir); rErr == nil && room != "" {
			opts.Room = room
		}
	}
	norm, err := ServiceConfigFromInstallOptions(opts).Normalized()
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	cfgPath := ServiceConfigPath(norm.StateDir)
	if err := SaveServiceConfigAtomic(cfgPath, norm); err != nil {
		return ServiceStatusInfo{}, fmt.Errorf("保存服务配置失败: %w", err)
	}
	_ = RestrictFileToServiceAdmins(cfgPath)

	if isLinuxSystemMode() {
		if isLinuxSystemSocketActive(ControlPipeName) {
			nCtx, nCancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
			if NotifyServiceHostUpdating(nCtx) == nil {
				time.Sleep(180 * time.Millisecond)
			}
			nCancel()
		}
		cleanupLegacyLinuxUserServiceForUser(loginUser, srcUserDir)
	}

	unitPath, err := linuxSystemdUnitPath()
	if err != nil {
		return ServiceStatusInfo{}, err
	}
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return ServiceStatusInfo{}, fmt.Errorf("创建 systemd 目录失败: %w", err)
	}
	unitContent := renderLinuxSystemdUnit(exePath, norm.StateDir, isLinuxSystemMode())
	tmp := unitPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(unitContent), 0o644); err != nil {
		return ServiceStatusInfo{}, fmt.Errorf("写入 systemd unit 失败: %w", err)
	}
	if err := os.Rename(tmp, unitPath); err != nil {
		_ = os.Remove(tmp)
		return ServiceStatusInfo{}, fmt.Errorf("安装 systemd unit 失败: %w", err)
	}

	if out, dErr := runSystemctl("daemon-reload"); dErr != nil {
		return ServiceStatusInfo{}, fmt.Errorf("systemctl daemon-reload 失败: %s (%w)", out, dErr)
	}
	if norm.DisableBootAutostart {
		_, _ = runSystemctl("disable", LinuxSystemdUnitName)
	} else if out, eErr := runSystemctl("enable", LinuxSystemdUnitName); eErr != nil {
		log.Printf("[service] ⚠️ systemctl enable %s 失败: %s (%v)", LinuxSystemdUnitName, out, eErr)
	}
	if opts.StartNow {
		if out, rErr := runSystemctl("restart", LinuxSystemdUnitName); rErr != nil {
			return ServiceStatusInfo{}, fmt.Errorf("启动服务失败: %s (%w)", out, rErr)
		}
	}
	return QueryServiceStatus()
}

func UninstallService() error {
	if IsLinuxSystemServiceInstalled() && !isLinuxSystemMode() {
		return fmt.Errorf("卸载系统级 Linux 后台服务需要管理员权限: %w", os.ErrPermission)
	}
	_, _ = runSystemctl("disable", "--now", LinuxSystemdUnitName)
	unitPath, err := linuxSystemdUnitPath()
	if err == nil {
		if rmErr := os.Remove(unitPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("移除 systemd unit 失败: %w", rmErr)
		}
	}
	_, _ = runSystemctl("daemon-reload")
	return nil
}

func StartInstalledService() (ServiceStatusInfo, error) {
	if IsLinuxSystemServiceInstalled() && !isLinuxSystemMode() {
		return ServiceStatusInfo{}, fmt.Errorf("启动系统级 Linux 后台服务需要管理员权限: %w", os.ErrPermission)
	}
	if out, err := runSystemctl("start", LinuxSystemdUnitName); err != nil {
		return ServiceStatusInfo{}, fmt.Errorf("启动服务失败: %s (%w)", out, err)
	}
	return QueryServiceStatus()
}

func StopInstalledService() error {
	if IsLinuxSystemServiceInstalled() && !isLinuxSystemMode() {
		return fmt.Errorf("停止系统级 Linux 后台服务需要管理员权限: %w", os.ErrPermission)
	}
	if out, err := runSystemctl("stop", LinuxSystemdUnitName); err != nil {
		return fmt.Errorf("停止服务失败: %s (%w)", out, err)
	}
	return nil
}

func RestartInstalledService() (ServiceStatusInfo, error) {
	if IsLinuxSystemServiceInstalled() && !isLinuxSystemMode() {
		return ServiceStatusInfo{}, fmt.Errorf("重启系统级 Linux 后台服务需要管理员权限: %w", os.ErrPermission)
	}
	if out, err := runSystemctl("restart", LinuxSystemdUnitName); err != nil {
		return ServiceStatusInfo{}, fmt.Errorf("重启服务失败: %s (%w)", out, err)
	}
	return QueryServiceStatus()
}

func SetInstalledServiceAutostart(enabled bool) error {
	sysInstalled := IsLinuxSystemServiceInstalled()
	if sysInstalled && !isLinuxSystemMode() {
		return fmt.Errorf("修改系统级 Linux 服务开机自启需要管理员权限: %w", os.ErrPermission)
	}
	info, err := QueryServiceStatus()
	if err == nil && info.Installed {
		cfg := ResolveInstalledServiceConfig(info)
		if strings.TrimSpace(cfg.ServerAddr) != "" {
			cfg.DisableBootAutostart = !enabled
			if norm, nErr := cfg.Normalized(); nErr == nil {
				cfgPath := ServiceConfigPath(norm.StateDir)
				_ = SaveServiceConfigAtomic(cfgPath, norm)
				_ = RestrictFileToServiceAdmins(cfgPath)
			}
		}
	}
	return applyLinuxSystemdAutostartState(sysInstalled || isLinuxSystemMode(), enabled)
}

func QueryServiceStatus() (ServiceStatusInfo, error) {
	info := ServiceStatusInfo{
		Name:    LinuxSystemdUnitName,
		State:   "未安装",
		LogPath: linuxServiceLogPath(),
	}

	var unitPath string
	var querySystem bool
	if IsLinuxSystemServiceInstalled() {
		unitPath = linuxSystemUnitPath
		querySystem = true
	} else if !isLinuxSystemMode() {
		p, err := linuxUserSystemdUnitPath()
		if err != nil || !fileExistsRegularLinux(p) {
			return info, nil
		}
		unitPath = p
		querySystem = false
	} else {
		return info, nil
	}

	info.Installed = true
	info.BinaryPath = readExecStartFromUnitFile(unitPath)
	info.StartType = "手动"
	info.State = "已停止"

	out, sErr := runSystemctlScope(querySystem, "show", LinuxSystemdUnitName, "--property=ActiveState,UnitFileState")
	if sErr == nil && out != "" {
		props := make(map[string]string, 4)
		for _, line := range strings.Split(out, "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
				props[k] = v
			}
		}
		if props["ActiveState"] == "active" {
			info.State = "运行中 (Running)"
		} else if props["ActiveState"] == "activating" {
			info.State = "启动中"
		}
		switch props["UnitFileState"] {
		case "enabled", "enabled-runtime":
			info.StartType = "自动"
		}
	}
	return info, nil
}

type linuxSvcHandler struct {
	configWriteMu sync.Mutex
	mu            sync.RWMutex
	cfg           ServiceConfig
	configPath    string
	hostRunning   bool
	activeHost    *HostService
	reloadCh      chan struct{}
	pool          *HeadlessTunnelPool
	fwdMgr        *HeadlessForwardManager
	mntMgr        *HeadlessMountManager
}

func (h *linuxSvcHandler) currentConfig() (ServiceConfig, string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cfg, h.configPath
}

func (h *linuxSvcHandler) triggerReload() {
	select {
	case h.reloadCh <- struct{}{}:
	default:
	}
}

func (h *linuxSvcHandler) getActiveHost() *HostService {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.activeHost
}

func (h *linuxSvcHandler) applyConfigRuntimeDelta(norm, curCfg ServiceConfig) {
	if !ServiceRuntimeConfigEqual(norm, curCfg) {
		if host := h.getActiveHost(); host != nil && ServiceConfigOnlyRelaysChanged(norm, curCfg) {
			effRelays := ResolveEffectiveRelayEntries(norm.RelayServers, norm.ServerAddr, norm.ServerToken, norm.Token, 34880)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := host.UpdateRelayServers(ctx, effRelays)
			cancel()
			if err != nil {
				log.Printf("[service] ⚠️ 节点列表热更新失败，回退重建宿主: %v", err)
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

func (h *linuxSvcHandler) applyFreeP2PRelays(ctx context.Context, nextRelays []RelayServerEntry, _ string) error {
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

func (h *linuxSvcHandler) buildStatusReply(logLines int) PipeStatusReply {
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

	var headlessPeers []HeadlessPeerSummary
	var headlessForwards []HeadlessForwardPeerStatus
	var headlessMounts []HeadlessMountStatus
	if cfg.Headless {
		if list, lErr := LoadHeadlessPeers(cfg.StateDir); lErr == nil && len(list) > 0 {
			headlessPeers = make([]HeadlessPeerSummary, 0, len(list))
			for _, p := range list {
				headlessPeers = append(headlessPeers, RedactHeadlessPeerSummary(p))
			}
		}
		if h.fwdMgr != nil {
			headlessForwards = h.fwdMgr.Statuses()
		}
		if h.mntMgr != nil {
			headlessMounts = h.mntMgr.Statuses()
		}
	}

	return PipeStatusReply{
		PipeReachable:          true,
		ServiceRunning:         true,
		HostRunning:            hostRunning,
		RemoteControlled:       remoteControlled,
		ActiveControllers:      activeControllers,
		ActiveSessionID:        currentConsoleSessionID(),
		HostName:               DefaultHostDisplayName(),
		StateDir:               cfg.StateDir,
		ConfigPath:             cfgPath,
		LogPath:                logPath,
		HostFingerprint:        hostFP,
		HostShortFP:            ShortFingerprint(hostFP),
		Config:                 cfg,
		TokenConfigured:        strings.TrimSpace(cfg.Token) != "",
		ServerTokenConfigured:  strings.TrimSpace(cfg.ServerToken) != "",
		AuthorizedClients:      BuildAuthorizedClientList(cfg),
		PendingUnpairs:         LoadPendingUnpairs(cfg.StateDir),
		Pairing:                pairing,
		ExtendDisplay:          extendStatus,
		ActiveFilePeers:        activeFilePeers,
		ActiveTerminalSessions: activeTerminals,
		HeadlessPeers:          headlessPeers,
		HeadlessForwards:       headlessForwards,
		HeadlessMounts:         headlessMounts,
		RecentLogs:             lines,
		UpdatedAtUnixMs:        time.Now().UnixMilli(),
	}
}

func (h *linuxSvcHandler) HandleControlPipeRequest(req PipeRequest) PipeResponse {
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
		_ = RestrictFileToServiceAdmins(cfgPath)
		if norm.DisableBootAutostart != curCfg.DisableBootAutostart {
			if aErr := applyLinuxSystemdAutostartState(isLinuxSystemMode(), !norm.DisableBootAutostart); aErr != nil {
				log.Printf("[service] ⚠️ 同步开机自启状态失败: %v", aErr)
			}
		}
		h.mu.Lock()
		h.cfg = norm
		h.configPath = cfgPath
		h.mu.Unlock()
		h.configWriteMu.Unlock()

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

	case PipeActionHeadlessPeersList:
		curCfg, _ := h.currentConfig()
		list, err := LoadHeadlessPeers(curCfg.StateDir)
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		summaries := make([]HeadlessPeerSummary, 0, len(list))
		for _, p := range list {
			summaries = append(summaries, RedactHeadlessPeerSummary(p))
		}
		return PipeResponse{OK: true, HeadlessPeers: summaries}

	case PipeActionHeadlessPeerCreds:
		curCfg, _ := h.currentConfig()
		list, err := LoadHeadlessPeers(curCfg.StateDir)
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		target, _, err := ResolveHeadlessPeer(list, req.PeerSelector)
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		return PipeResponse{OK: true, HeadlessPeer: &target}

	case PipeActionHeadlessPeerManage:
		if req.HeadlessPeerManage == nil {
			return PipeResponse{OK: false, Error: "缺少 headlessPeerManage 参数"}
		}
		curCfg, _ := h.currentConfig()
		mreq := *req.HeadlessPeerManage
		var removedPeer *HeadlessPeerProfile
		var updatedPeer *HeadlessPeerProfile
		var transportChanged bool
		nextList, err := MutateHeadlessPeers(curCfg.StateDir, func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			p, idx, rErr := ResolveHeadlessPeer(peers, mreq.Selector)
			if rErr != nil {
				return peers, false, rErr
			}
			switch strings.ToLower(strings.TrimSpace(mreq.Op)) {
			case "rename":
				clean := SanitizeDeviceName(mreq.NewName)
				if clean == "" {
					return peers, false, errors.New("新设备名称不能为空")
				}
				p.Name = clean
				p.UpdatedAtMs = time.Now().UnixMilli()
				peers[idx] = p
				cp := p
				updatedPeer = &cp
				return peers, true, nil
			case "set_transport":
				if strings.TrimSpace(mreq.TransportMode) != "" {
					p.TransportMode = normalizeHeadlessTransportMode(mreq.TransportMode)
				}
				if mreq.AutoSwitchRelay != nil {
					p.AutoSwitchRelay = *mreq.AutoSwitchRelay
				}
				if strings.TrimSpace(mreq.PunchStrength) != "" {
					p.PunchStrength = normalizeHeadlessPunchStrength(mreq.PunchStrength)
				}
				p.UpdatedAtMs = time.Now().UnixMilli()
				peers[idx] = p
				cp := p
				updatedPeer = &cp
				transportChanged = true
				return peers, true, nil
			case "remove":
				cp := p
				removedPeer = &cp
				out := append([]HeadlessPeerProfile(nil), peers[:idx]...)
				out = append(out, peers[idx+1:]...)
				return out, true, nil
			default:
				return peers, false, fmt.Errorf("未知远端设备操作: %s", mreq.Op)
			}
		})
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		if removedPeer != nil {
			if h.fwdMgr != nil {
				_ = h.fwdMgr.StopPeer(removedPeer.ID, false)
			}
			if h.mntMgr != nil {
				h.mntMgr.StopPeer(removedPeer.ID)
			}
			go func(rem HeadlessPeerProfile, stateDir string, hostFP string) {
				if rem.TunnelRoom == "" || rem.TunnelToken == "" || len(rem.PeerCertFingerprint) != 64 {
					return
				}
				relays := ResolveEffectiveRelayEntries(rem.RelayServers, rem.TunnelServer, rem.TunnelServerToken, rem.TunnelToken, rem.TunnelPort)
				uCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				_, _ = UnpairRemotePeer(uCtx, UnpairRemotePeerRequest{
					ServerAddr:           RelayServerAddrsString(relays, rem.TunnelPort),
					RelayServers:         relays,
					Room:                 rem.TunnelRoom,
					Token:                rem.TunnelToken,
					ServerToken:          rem.TunnelServerToken,
					PeerFingerprint:      rem.PeerCertFingerprint,
					IdentityDir:          stateDir,
					LocalHostFingerprint: hostFP,
					DeviceName:           DefaultHostDisplayName(),
					UnpairedAtMs:         time.Now().UnixMilli(),
				})
			}(*removedPeer, curCfg.StateDir, func() string {
				if host := h.getActiveHost(); host != nil {
					return host.Fingerprint()
				}
				return ""
			}())
		} else if updatedPeer != nil {
			if h.fwdMgr != nil {
				if transportChanged && updatedPeer.PortForwardAutoStart && hasEnabledPortForwardRule(updatedPeer.PortForwards) {
					_ = h.fwdMgr.StopPeer(updatedPeer.ID, false)
					_, _ = h.fwdMgr.StartPeer(updatedPeer.ID)
				} else {
					h.fwdMgr.SyncPeer(*updatedPeer)
				}
			}
			if h.mntMgr != nil {
				h.mntMgr.SyncPeer(*updatedPeer)
			}
		}
		summaries := make([]HeadlessPeerSummary, 0, len(nextList))
		for _, p := range nextList {
			summaries = append(summaries, RedactHeadlessPeerSummary(p))
		}
		return PipeResponse{OK: true, HeadlessPeers: summaries}

	case PipeActionHeadlessForwardStatus:
		if h.fwdMgr == nil {
			return PipeResponse{OK: true}
		}
		return PipeResponse{OK: true, HeadlessForwards: h.fwdMgr.Statuses()}

	case PipeActionHeadlessForwardOp:
		if req.HeadlessForwardOp == nil {
			return PipeResponse{OK: false, Error: "缺少 headlessForwardOp 参数"}
		}
		if h.fwdMgr == nil {
			return PipeResponse{OK: false, Error: "后台端口映射管理器未就绪"}
		}
		statuses, err := h.fwdMgr.HandleForwardOp(*req.HeadlessForwardOp)
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		return PipeResponse{OK: true, HeadlessForwards: statuses}

	case PipeActionHeadlessMountStatus:
		if h.mntMgr == nil {
			return PipeResponse{OK: true}
		}
		return PipeResponse{OK: true, HeadlessMounts: h.mntMgr.Statuses()}

	case PipeActionHeadlessMountOp:
		if req.HeadlessMountOp == nil {
			return PipeResponse{OK: false, Error: "缺少 headlessMountOp 参数"}
		}
		if h.mntMgr == nil {
			return PipeResponse{OK: false, Error: "后台远程挂载管理器未就绪"}
		}
		statuses, err := h.mntMgr.HandleMountOp(*req.HeadlessMountOp)
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error(), HeadlessMounts: statuses}
		}
		return PipeResponse{OK: true, HeadlessMounts: statuses}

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
		return PipeResponse{OK: false, Error: fmt.Sprintf("Linux 服务暂不支持控制动作: %s", req.Action)}
	}
}

func RunService(hostArgs []string) error {
	logPath := linuxServiceLogPath()
	logDirPerm := os.FileMode(0o700)
	logFilePerm := os.FileMode(0o600)
	if isLinuxSystemMode() {
		logDirPerm = 0o750
		if _, ok := linuxAdminGroupID(); ok {
			logFilePerm = 0o640
		}
	}
	if mkErr := ensureLinuxSystemDirPerms(filepath.Dir(logPath), logDirPerm); mkErr == nil {
		if lf, oErr := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, logFilePerm); oErr == nil {
			if isLinuxSystemMode() {
				if gid, ok := linuxAdminGroupID(); ok {
					_ = os.Chown(logPath, 0, gid)
				}
				_ = os.Chmod(logPath, logFilePerm)
			}
			defer lf.Close()
			log.SetOutput(io.MultiWriter(os.Stderr, lf))
		}
	}

	parsed := ServiceConfigFromInstallOptions(ParseServiceRunArgs(hostArgs))
	stateDir, err := ResolveServiceStateDir(parsed.StateDir)
	if err != nil {
		return err
	}
	if isLinuxSystemMode() && isInsideLinuxSystemStateDir(stateDir) {
		_ = ensureLinuxSystemDirPerms(stateDir, 0o751)
		if entries, rErr := os.ReadDir(stateDir); rErr == nil {
			for _, e := range entries {
				if !e.IsDir() {
					_ = RestrictFileToServiceAdmins(filepath.Join(stateDir, e.Name()))
				}
			}
		}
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
	if norm.Headless && strings.TrimSpace(norm.LocalClientFingerprint) == "" {
		if cliFP, cErr := EnsureHeadlessClientIdentity(norm.StateDir); cErr == nil && cliFP != "" {
			norm.LocalClientFingerprint = cliFP
			_ = SaveServiceConfigAtomic(cfgPath, norm)
		} else if cErr != nil {
			log.Printf("[service] ⚠️ 初始化控制端客户端证书失败: %v", cErr)
		}
	}

	if isLinuxSystemMode() {
		cleanupOrphanedLinuxX11VirtualDisplay()
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	handler := &linuxSvcHandler{
		cfg:        norm,
		configPath: cfgPath,
		reloadCh:   make(chan struct{}, 4),
	}
	handler.pool = NewHeadlessTunnelPool(norm.StateDir, handler.getActiveHost, func() ServiceConfig {
		c, _ := handler.currentConfig()
		return c
	})
	defer handler.pool.Close()
	handler.fwdMgr = NewHeadlessForwardManager(norm.StateDir, handler.getActiveHost, func() ServiceConfig {
		c, _ := handler.currentConfig()
		return c
	})
	handler.fwdMgr.SetTunnelPool(handler.pool)
	defer handler.fwdMgr.Close()
	handler.mntMgr = NewHeadlessMountManager(norm.StateDir, func() ServiceConfig {
		c, _ := handler.currentConfig()
		return c
	})
	handler.mntMgr.SetTunnelPool(handler.pool)
	defer handler.mntMgr.Close()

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
	if norm.Headless {
		if stopBridge, brErr := StartDesktopCLIBridgeServerAt(ctx, HeadlessCLIBridgeAddr(), func(req DesktopCLIBridgeRequest, conn io.ReadWriteCloser) {
			handler.pool.HandleCLIBridgeConn(handler.fwdMgr, req, conn)
		}); brErr == nil {
			defer stopBridge()
		} else {
			log.Printf("[service] ⚠️ CLI 共享隧道通道启动失败: %v", brErr)
		}
	}
	go RunServiceFreeP2PAutoSyncLoop(ctx, ServiceFreeP2PSyncOptions{
		GetConfig:   handler.currentConfig,
		ApplyRelays: handler.applyFreeP2PRelays,
	})

	log.Printf("[service] 🚀 Linux 后台服务已启动: room=%s stateDir=%s userMode=%v", norm.Room, norm.StateDir, !isLinuxSystemMode())

	if norm.Headless {
		go handler.fwdMgr.StartAutoForwardPeers()
	}
	go handler.mntMgr.StartAutoMounts()

	for {
		if ctx.Err() != nil {
			return nil
		}
		curCfg, _ := handler.currentConfig()
		hostCtx, hostCancel := context.WithCancel(ctx)
		hostSvc, hErr := StartHost(HostConfig{
			ServerAddr:              curCfg.ServerAddr,
			RelayServers:            append([]RelayServerEntry(nil), curCfg.RelayServers...),
			Room:                    curCfg.Room,
			Token:                   curCfg.Token,
			ServerToken:             curCfg.ServerToken,
			TargetAddr:              curCfg.TargetAddr,
			StreamTargetAddr:        curCfg.StreamTargetAddr,
			DisableAutoStreamer:     curCfg.DisableAutoStreamer,
			Headless:                curCfg.Headless,
			DefaultLoginUser:        curCfg.DefaultLoginUser,
			DisableOverlayDiscovery: curCfg.DisableOverlayDiscovery,
			BindIP:                  curCfg.BindIP,
			UseUPnP:                 curCfg.UseUPnP,
			StateDir:                curCfg.StateDir,
			AllowClients:            append([]string(nil), curCfg.AllowClients...),
			StrictMTLS:              curCfg.StrictMTLS,
			AutoPinClients:          curCfg.AutoPinClients,
			HostClientFingerprint:   curCfg.LocalClientFingerprint,
			InServiceMode:           true,
			OnPairedPeerHost: func(peerClientFP string, peerHost *PeerHostDescriptor, _ bool) {
				if !curCfg.Headless || peerHost == nil {
					return
				}
				if saved, uErr := UpsertHeadlessPeerFromDescriptor(curCfg.StateDir, peerHost, peerClientFP); uErr == nil {
					log.Printf("[service] 🔗 双向配对已保存远端设备档案: %s (%s)", saved.Name, ShortFingerprint(saved.PeerCertFingerprint))
				} else {
					log.Printf("[service] ⚠️ 保存远端设备档案失败: %v", uErr)
				}
			},
		})
		if hErr != nil {
			hostCancel()
			log.Printf("[service] ⚠️ 启动 Linux Host 失败: %v", hErr)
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
		if isLinuxSystemMode() && !curCfg.Headless {
			go startLinuxSessionWatcher(hostCtx, hostSvc)
		}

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
				log.Printf("[service] ⚠️ Linux Host 退出 (%v)，3 秒后重启", rErr)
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
	for _, name := range []string{"ldq-remote", "ldq-remote-linux-amd64", "ldq-remote-linux-arm64"} {
		cand := filepath.Join(dir, name)
		if fileExistsRegularLinux(cand) {
			guiExe = cand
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
		return fmt.Errorf("启动 Linux 桌面控制台失败: %w", err)
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func resolveDarwinPreferredStateDir() string {
	return ""
}

func resolveDarwinPreferredLogPath() string {
	return ""
}
