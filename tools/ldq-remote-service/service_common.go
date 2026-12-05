package tunnel

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	ServiceName        = "LdqRemoteService"
	legacyServiceName  = "LdqTunnelService"
	ServiceDisplayName = "LDQ Remote Service"
	ServiceDescription = "LDQ 低延迟远程桌面与串流服务 (SYSTEM 会话托管，支持锁屏与 UAC 安全桌面控制)"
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
	DisableAutoStreamer bool
	BindIP              string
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
