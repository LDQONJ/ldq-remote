package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	ServiceName          = "LdqRemoteService"
	legacyServiceName    = "LdqTunnelService"
	ServiceDisplayName   = "LDQ Remote Service"
	ServiceDescription   = "LDQ 低延迟远程桌面与串流服务 (SYSTEM 会话托管，支持锁屏与 UAC 安全桌面控制)"
	LinuxSystemdUnitName = "ldq-remote.service"
	LinuxSystemStateDir  = "/var/lib/ldq-remote"
	LinuxSystemRunDir    = "/run/ldq-remote"
	LinuxSystemLogPath   = "/var/log/ldq-remote/service.log"
)

type ServiceInstallOptions struct {
	ServiceExePath      string // Optional explicit service binary path (must be ldq-remote-service, never desktop GUI).
	ServerAddr          string
	RelayServers        []RelayServerEntry
	Room                string
	Token               string
	ServerToken         string
	TargetAddr          string
	StreamTargetAddr    string
	DisableAutoStreamer     bool
	Headless                bool
	DisableOverlayDiscovery bool
	BindIP                  string
	UseUPnP             bool
	StateDir            string
	AllowClients        []string
	StrictMTLS           bool
	AutoPinClients       bool
	DelayedAutoStart     bool
	DisableBootAutostart bool
	StartNow             bool
	DefaultLoginUser     string
	DarwinAppExeDir      string
	SourceUserStateDir   string
	UserAgentOnly        bool
}

type ServiceStatusInfo struct {
	Installed  bool   `json:"installed"`
	Name       string `json:"name"`
	State      string `json:"state"`
	StartType  string `json:"startType"`
	BinaryPath string `json:"binaryPath"`
	LogPath    string `json:"logPath"`
}

// ResolveInstalledServiceConfig loads service_config.json when present in the configured stateDir,
// otherwise parses the existing SCM BinaryPathName flags, and falls back to sensible defaults.
func ResolveInstalledServiceConfig(info ServiceStatusInfo) ServiceConfig {
	var parsed ServiceConfig
	var hasParsed bool
	if info.Installed && strings.TrimSpace(info.BinaryPath) != "" {
		parsed, hasParsed = ParseServiceBinaryCommand(info.BinaryPath)
	}
	if !hasParsed {
		defDir, _ := ResolveServiceStateDir("")
		parsed = applyServiceConfigDefaults(ServiceConfig{
			StateDir:       defDir,
			UseUPnP:        true,
			StrictMTLS:     true,
			AutoPinClients: false,
		})
	} else if parsed.StateDir == "" {
		defDir, _ := ResolveServiceStateDir("")
		parsed.StateDir = defDir
	}

	if cfgPath := ServiceConfigPath(parsed.StateDir); cfgPath != "" {
		if diskCfg, err := LoadServiceConfig(cfgPath); err == nil {
			if diskCfg.StateDir == "" {
				diskCfg.StateDir = parsed.StateDir
			}
			if diskCfg.Room == "" {
				if room, _, rErr := LoadOrCreateHostRoom(diskCfg.StateDir); rErr == nil && room != "" {
					diskCfg.Room = room
				} else {
					diskCfg.Room = FormatDefaultRoom("", "")
				}
			}
			return diskCfg
		}
	}
	if parsed.Room == "" {
		if room, _, rErr := LoadOrCreateHostRoom(parsed.StateDir); rErr == nil && room != "" {
			parsed.Room = room
		} else {
			parsed.Room = FormatDefaultRoom("", "")
		}
	}
	return parsed
}

// ServiceRuntimeConfigEqual reports whether two ServiceConfig values share the same
// host runtime/tunnel parameters, ignoring service boot autostart/delay settings.
func ServiceRuntimeConfigEqual(a, b ServiceConfig) bool {
	na := applyServiceConfigDefaults(a)
	nb := applyServiceConfigDefaults(b)
	na.DelayedAutoStart = false
	nb.DelayedAutoStart = false
	na.DisableBootAutostart = false
	nb.DisableBootAutostart = false
	na.LocalClientFingerprint = ""
	nb.LocalClientFingerprint = ""
	ja, errA := json.Marshal(na)
	jb, errB := json.Marshal(nb)
	if errA != nil || errB != nil {
		return false
	}
	return string(ja) == string(jb)
}

// ServiceConfigOnlyRelaysChanged reports whether two ServiceConfig values are identical
// on all host runtime parameters except relay/signaling server fields (RelayServers,
// ServerAddr, ServerToken). Changes meeting this check can be hot-applied to a running
// HostService without tearing down active client sessions.
func ServiceConfigOnlyRelaysChanged(a, b ServiceConfig) bool {
	na := applyServiceConfigDefaults(a)
	nb := applyServiceConfigDefaults(b)
	na.DelayedAutoStart = false
	nb.DelayedAutoStart = false
	na.DisableBootAutostart = false
	nb.DisableBootAutostart = false
	na.LocalClientFingerprint = ""
	nb.LocalClientFingerprint = ""
	na.ServerAddr = ""
	nb.ServerAddr = ""
	na.ServerToken = ""
	nb.ServerToken = ""
	na.RelayServers = nil
	nb.RelayServers = nil
	ja, errA := json.Marshal(na)
	jb, errB := json.Marshal(nb)
	if errA != nil || errB != nil {
		return false
	}
	return string(ja) == string(jb)
}

// ResolveServiceStateDir picks a persistent absolute state directory for SYSTEM service execution.
// When an ordinary user installs the service without -state-dir, reusing their existing
// %AppData%\ldq-remote directory preserves the host certificate fingerprint and client allowlist.
func ResolveServiceStateDir(explicitDir string) (string, error) {
	trimmed := strings.TrimSpace(explicitDir)
	if trimmed != "" {
		return filepath.Abs(trimmed)
	}

	def := DefaultStateDir()
	if runtime.GOOS == "darwin" {
		if sysDir := resolveDarwinPreferredStateDir(); sysDir != "" {
			return filepath.Abs(sysDir)
		}
		return filepath.Abs(def)
	}
	if runtime.GOOS == "linux" && (os.Geteuid() == 0 || IsLinuxSystemServiceInstalled()) {
		// Prefer the canonical FHS system state dir for system/root daemons unless
		// a legacy root config dir already holds service_config.json and the new dir does not.
		if _, err := os.Stat(ServiceConfigPath(LinuxSystemStateDir)); err == nil {
			return filepath.Abs(LinuxSystemStateDir)
		}
		if os.Geteuid() == 0 && def != "" && filepath.Clean(def) != filepath.Clean(LinuxSystemStateDir) {
			if _, err := os.Stat(ServiceConfigPath(def)); err == nil {
				return filepath.Abs(def)
			}
		}
		return filepath.Abs(LinuxSystemStateDir)
	}
	lowerDef := strings.ToLower(def)
	if def != "" && !strings.Contains(lowerDef, "systemprofile") {
		return filepath.Abs(def)
	}

	if progData := strings.TrimSpace(os.Getenv("ProgramData")); progData != "" {
		targetDir := filepath.Join(progData, "ldq-remote")
		legacyDir := filepath.Join(progData, "ldq-tunnel")
		migrateLegacyProgDataOnce(legacyDir, targetDir)
		return filepath.Abs(targetDir)
	}
	return filepath.Abs(def)
}

// DefaultServiceLogPath returns the canonical log file path used by LdqRemoteService.
func DefaultServiceLogPath() string {
	if runtime.GOOS == "darwin" {
		if logPath := resolveDarwinPreferredLogPath(); logPath != "" {
			return logPath
		}
	}
	if runtime.GOOS == "linux" && (os.Geteuid() == 0 || IsLinuxSystemServiceInstalled()) {
		return LinuxSystemLogPath
	}
	if progData := strings.TrimSpace(os.Getenv("ProgramData")); progData != "" {
		return filepath.Join(progData, "ldq-remote", "service.log")
	}
	if stateDir := strings.TrimSpace(DefaultStateDir()); stateDir != "" {
		return filepath.Join(stateDir, "service.log")
	}
	return filepath.Join(os.TempDir(), "ldq-remote-service.log")
}

// BuildServiceRunArgs encodes host options into deterministic CLI arguments for "service run".
func BuildServiceRunArgs(opts ServiceInstallOptions) ([]string, error) {
	server := strings.TrimSpace(opts.ServerAddr)
	if server == "" {
		return nil, fmt.Errorf("-server 为必填参数")
	}

	stateDir, err := ResolveServiceStateDir(opts.StateDir)
	if err != nil {
		return nil, fmt.Errorf("解析 state-dir 失败: %w", err)
	}

	room := strings.TrimSpace(opts.Room)
	if room == "" {
		resolvedRoom, _, rErr := LoadOrCreateHostRoom(stateDir)
		if rErr != nil {
			return nil, rErr
		}
		room = resolvedRoom
	}
	target := strings.TrimSpace(opts.TargetAddr)
	if target == "" {
		target = "127.0.0.1:3389"
	}
	streamTarget := strings.TrimSpace(opts.StreamTargetAddr)
	if streamTarget == "" {
		streamTarget = "127.0.0.1:34890"
	}
	bind := strings.TrimSpace(opts.BindIP)
	if bind == "" {
		bind = "auto"
	}

	args := []string{
		"service",
		"run",
		"-server=" + server,
		"-room=" + room,
		"-target=" + target,
		"-stream-target=" + streamTarget,
		"-bind=" + bind,
		fmt.Sprintf("-upnp=%v", opts.UseUPnP),
		fmt.Sprintf("-no-auto-streamer=%v", opts.DisableAutoStreamer),
		"-state-dir=" + stateDir,
		fmt.Sprintf("-strict-mtls=%v", opts.StrictMTLS),
		fmt.Sprintf("-auto-pin=%v", opts.AutoPinClients),
	}
	if len(opts.AllowClients) > 0 {
		args = append(args, "-allow-client="+strings.Join(opts.AllowClients, ","))
	}
	if loginUser := strings.TrimSpace(opts.DefaultLoginUser); loginUser != "" {
		args = append(args, "-login-user="+loginUser)
	}
	if appExeDir := strings.TrimSpace(opts.DarwinAppExeDir); appExeDir != "" {
		args = append(args, "-app-exe-dir="+appExeDir)
	}
	if opts.Headless {
		args = append(args, "-headless=true")
	}
	if opts.DisableOverlayDiscovery {
		args = append(args, "-disable-overlay-discovery=true")
	}
	return args, nil
}

// IsDesktopGUIBinaryName reports whether path refers to the Wails desktop GUI executable
// rather than the headless Windows service daemon.
func IsDesktopGUIBinaryName(path string) bool {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(strings.TrimSpace(path))))
	if base == "" {
		return false
	}
	return base == "ldq-remote" ||
		base == "ldq-remote.exe" ||
		strings.HasPrefix(base, "ldq-remote-darwin-") ||
		strings.HasPrefix(base, "ldq-remote-linux-") ||
		(strings.HasPrefix(base, "ldq-remote-windows-") && strings.HasSuffix(base, ".exe"))
}

// ExtractServiceBinaryExe extracts the executable path token from an SCM BinaryPathName command line.
func ExtractServiceBinaryExe(cmdLine string) string {
	tokens := SplitWindowsCommandLine(strings.TrimSpace(cmdLine))
	if len(tokens) == 0 {
		return ""
	}
	return strings.TrimSpace(tokens[0])
}

// ReadLastLogLines returns at most the trailing maxLines lines from logPath
// by reading a bounded tail chunk when the file is large.
func ReadLastLogLines(logPath string, maxLines int) ([]string, error) {
	if maxLines <= 0 {
		maxLines = 80
	}
	f, err := os.Open(logPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := st.Size()
	if fileSize == 0 {
		return nil, nil
	}

	tailBytes := int64(128 * 1024)
	for {
		offset := int64(0)
		if fileSize > tailBytes {
			offset = fileSize - tailBytes
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(f)
		if err != nil {
			return nil, err
		}
		norm := strings.ReplaceAll(string(raw), "\r\n", "\n")
		trimmed := strings.TrimRight(norm, "\n")
		if trimmed == "" {
			return nil, nil
		}
		lines := strings.Split(trimmed, "\n")
		if offset > 0 && len(lines) > 1 {
			// Discard potentially truncated leading line from mid-file seek offset.
			lines = lines[1:]
		}
		if len(lines) >= maxLines || offset == 0 {
			if len(lines) > maxLines {
				lines = lines[len(lines)-maxLines:]
			}
			return lines, nil
		}
		tailBytes *= 4
	}
}

func inferInitialPeerDeviceType(hostOS, hostName string) string {
	switch NormalizeHostOS(hostOS) {
	case "windows", "darwin", "linux":
		return "pc"
	default:
		return NormalizeDeviceType(ResolveClientDeviceType(hostName, ""))
	}
}

func buildInitiatorHostDescriptorFromService(cfg ServiceConfig, activeHost *HostService) *PeerHostDescriptor {
	if activeHost != nil {
		if desc := activeHost.BuildLocalPeerHostDescriptor(); desc != nil {
			return desc
		}
	}
	if strings.TrimSpace(cfg.StateDir) == "" {
		return nil
	}
	room := sanitizePersistedRoom(cfg.Room)
	hostName := DefaultHostDisplayName()
	idPath := HostIdentityFilePath(cfg.StateDir)
	id, err := LoadOrCreateIdentity(idPath, "ldq-rdp-host-"+room)
	if err != nil || id == nil {
		return nil
	}
	if room == "" {
		room = FormatDefaultRoom(hostName, id.Fingerprint)
	}
	tok := strings.TrimSpace(cfg.Token)
	if tok == "" {
		if loadedTok, tokErr := LoadOrCreateHostToken(HostTokenFilePath(cfg.StateDir)); tokErr == nil {
			tok = loadedTok
		}
	}
	if tok == "" {
		return nil
	}
	_, targetPort := splitHostPortOrIP(cfg.TargetAddr, 3389)
	_, streamPort := splitHostPortOrIP(cfg.StreamTargetAddr, 34890)
	effRelays := ResolveEffectiveRelayEntries(cfg.RelayServers, cfg.ServerAddr, cfg.ServerToken, tok, 34880)
	effServerStr := RelayServerAddrsString(effRelays, 34880)
	legacySrvTok := cfg.ServerToken
	if common, ok := uniformRelayServerToken(effRelays); ok {
		legacySrvTok = common
	}
	store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
	return NormalizePeerHostDescriptor(&PeerHostDescriptor{
		HostName:        hostName,
		HostFingerprint: id.Fingerprint,
		HostOS:          CurrentHostOS(),
		Headless:        cfg.Headless,
		ServerAddr:      effServerStr,
		ServerAddrs:     splitServerSpecs(effServerStr),
		RelayServers:    effRelays,
		Room:            room,
		Token:           tok,
		ServerToken:     legacySrvTok,
		TargetPort:      targetPort,
		StreamPort:      streamPort,
		PairedAtMs:      store.NextMonotonicTimestampMs(),
	})
}

func syncServiceLocalClientFP(cfg *ServiceConfig, cfgPath string, activeHost *HostService, rawFP string, persistInMem func(ServiceConfig)) bool {
	if cfg == nil {
		return false
	}
	normFP := normalizeFullFingerprintOrEmpty(rawFP)
	if normFP == "" {
		return false
	}
	if activeHost != nil {
		activeHost.SetHostClientFingerprint(normFP)
	}
	if cfg.LocalClientFingerprint == normFP {
		return true
	}
	cfg.LocalClientFingerprint = normFP
	if cfgPath != "" {
		_ = SaveServiceConfigAtomic(cfgPath, *cfg)
	}
	if persistInMem != nil {
		persistInMem(*cfg)
	}
	return true
}

func executeServiceSetClientControl(cfg ServiceConfig, activeHost *HostService, req PipeRequest) (bool, string) {
	targetFP := NormalizeFingerprint(req.Fingerprint)
	if len(targetFP) != 64 {
		return false, "无效设备指纹"
	}
	store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
	if !store.SetControlAllowed(targetFP, req.AllowControl) {
		return false, "未找到该已授权设备"
	}
	log.Printf("[service] 🔐 更新设备控制权限: fp=%s allowControl=%v", ShortFingerprint(targetFP), req.AllowControl)
	if activeHost != nil {
		activeHost.SyncTrustedClients()
	}
	return true, ""
}

func executeServiceSetPeerPunchStrength(cfg ServiceConfig, activeHost *HostService, req PipeRequest) (bool, string) {
	cleanStr := normalizeSyncablePunchStrength(req.PunchStrength)
	if cleanStr == "" || req.PunchStrengthUpdatedAtMs <= 0 {
		return false, "无效打洞能力参数"
	}
	store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
	adopted, _, _ := store.UpdatePeerPunchStrengthForPeer(req.Fingerprint, req.PeerHostFingerprint, cleanStr, req.PunchStrengthUpdatedAtMs)
	if adopted && activeHost != nil {
		activeHost.SyncTrustedClients()
	}
	return true, ""
}

func executeServiceSetClientIdleAccess(cfg ServiceConfig, activeHost *HostService, req PipeRequest) (bool, string) {
	targetFP := NormalizeFingerprint(req.Fingerprint)
	if len(targetFP) != 64 {
		return false, "无效设备指纹"
	}
	store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
	if !store.IsAllowed(targetFP) {
		return false, "未找到该已授权设备"
	}
	if req.AllowIdleAccess && !store.IsControlAllowed(targetFP) {
		return false, "请先开启“允许该设备控制本机”"
	}
	if !store.SetIdleAccessAllowed(targetFP, req.AllowIdleAccess) {
		return false, "更新文件与端口权限失败"
	}
	log.Printf("[service] 🔐 更新设备闲时文件/端口权限: fp=%s allowIdleAccess=%v", ShortFingerprint(targetFP), req.AllowIdleAccess)
	if activeHost != nil {
		activeHost.SyncTrustedClients()
	}
	return true, ""
}

func executeServiceSetClientIdleTerminal(cfg ServiceConfig, activeHost *HostService, req PipeRequest) (bool, string) {
	targetFP := NormalizeFingerprint(req.Fingerprint)
	if len(targetFP) != 64 {
		return false, "无效设备指纹"
	}
	store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
	if !store.IsAllowed(targetFP) {
		return false, "未找到该已授权设备"
	}
	if req.AllowIdleTerminal && !store.IsControlAllowed(targetFP) {
		return false, "请先开启“允许该设备控制本机”"
	}
	if !store.SetIdleTerminalAllowed(targetFP, req.AllowIdleTerminal) {
		return false, "更新远程终端权限失败"
	}
	log.Printf("[service] 🔐 更新设备闲时远程终端权限: fp=%s allowIdleTerminal=%v", ShortFingerprint(targetFP), req.AllowIdleTerminal)
	if activeHost != nil {
		activeHost.SyncTrustedClients()
	}
	return true, ""
}

func executeServiceAckPendingUnpairs(cfg ServiceConfig, activeHost *HostService, req PipeRequest) {
	if activeHost != nil {
		_ = activeHost.AckPendingUnpairs(req.Fingerprints, req.MaxUnpairedAtMs)
		return
	}
	if strings.TrimSpace(cfg.StateDir) != "" {
		store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
		_ = store.AckPendingUnpairs(req.Fingerprints, req.MaxUnpairedAtMs)
	}
}

func executeServicePairOutbound(cfg ServiceConfig, activeHost *HostService, req PipeRequest) PipeResponse {
	if req.PairRequest == nil {
		return PipeResponse{OK: false, Error: "缺少 pairRequest 参数"}
	}
	pairReq := *req.PairRequest
	pairReq.AllowPeerControlMe = pairReq.AllowPeerControlMe || req.AllowPeerControlMe
	pairReq.DisableOverlayDiscovery = pairReq.DisableOverlayDiscovery || cfg.DisableOverlayDiscovery
	if pairReq.InitiatorHost == nil {
		pairReq.InitiatorHost = buildInitiatorHostDescriptorFromService(cfg, activeHost)
	} else {
		pairReq.InitiatorHost = NormalizePeerHostDescriptor(pairReq.InitiatorHost)
	}
	if cliFP := normalizeFullFingerprintOrEmpty(req.ClientFingerprint); cliFP != "" && activeHost != nil {
		activeHost.SetHostClientFingerprint(cliFP)
	} else if cfg.LocalClientFingerprint != "" && activeHost != nil {
		activeHost.SetHostClientFingerprint(cfg.LocalClientFingerprint)
	}
	timeout := pairReq.Timeout
	if timeout <= 0 || timeout > 20*time.Second {
		timeout = 18 * time.Second
	}
	pairReq.Timeout = timeout

	ctx, cancel := context.WithTimeout(context.Background(), timeout+2*time.Second)
	defer cancel()
	res, err := PairHost(ctx, pairReq)
	if err != nil {
		return PipeResponse{OK: false, Error: err.Error()}
	}
	if bClientFP := normalizeFullFingerprintOrEmpty(res.HostClientFingerprint); bClientFP != "" && strings.TrimSpace(cfg.StateDir) != "" {
		store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
		_ = store.PinOrUpdatePeer(
			bClientFP,
			res.HostName,
			inferInitialPeerDeviceType(res.HostOS, res.HostName),
			res.HostFingerprint,
			pairReq.AllowPeerControlMe,
		)
		if cfg.Headless && pairReq.AllowPeerControlMe {
			_ = store.SetIdleTerminalAllowed(bClientFP, true)
		}
		if activeHost != nil {
			activeHost.SyncTrustedClients()
		}
	}
	if cfg.Headless && strings.TrimSpace(cfg.StateDir) != "" {
		if _, uErr := UpsertHeadlessPeerFromPairResult(cfg.StateDir, res); uErr != nil {
			log.Printf("[service] ⚠️ 保存配对远端设备档案失败: %v", uErr)
		}
	}
	return PipeResponse{OK: true, PairResult: res}
}
