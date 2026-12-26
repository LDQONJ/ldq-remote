package tunnel

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const serviceConfigFileName = "service_config.json"

// RelayServerEntry pairs one relay endpoint specification (host[:port], IPv4[:port], or [IPv6]:port)
// with its optional human-readable label and "ldq-server" HMAC authentication token. Empty Token means no server-level HMAC.
type RelayServerEntry struct {
	Name            string `json:"name,omitempty"`
	Addr            string `json:"addr"`
	Token           string `json:"token,omitempty"`
	TokenConfigured bool   `json:"tokenConfigured,omitempty"`
	PresetKey       string `json:"presetKey,omitempty"`
	P2POnly         bool   `json:"p2pOnly,omitempty"`
}

// ServiceConfig is the canonical JSON configuration persisted inside stateDir
// and exchanged between LdqTunnelService and the desktop control UI.
type ServiceConfig struct {
	ServerAddr           string             `json:"serverAddr"`
	RelayServers         []RelayServerEntry `json:"relayServers,omitempty"`
	Room                 string             `json:"room"`
	Token                string             `json:"token"`
	ServerToken          string             `json:"serverToken,omitempty"`
	TargetAddr           string             `json:"targetAddr"`
	StreamTargetAddr     string             `json:"streamTargetAddr"`
	DisableAutoStreamer     bool               `json:"disableAutoStreamer"`
	Headless                bool               `json:"headless,omitempty"`
	DisableOverlayDiscovery bool               `json:"disableOverlayDiscovery,omitempty"`
	BindIP                  string             `json:"bindIP"`
	UseUPnP              bool               `json:"useUPnP"`
	StateDir             string             `json:"stateDir"`
	AllowClients         []string           `json:"allowClients"`
	StrictMTLS           bool               `json:"strictMTLS"`
	AutoPinClients       bool               `json:"autoPinClients"`
	DelayedAutoStart     bool               `json:"delayedAutoStart"`
	DisableBootAutostart bool               `json:"disableBootAutostart,omitempty"`
	DefaultLoginUser       string `json:"defaultLoginUser,omitempty"`
	DarwinAppExeDir        string `json:"darwinAppExeDir,omitempty"`
	UserAgentOnly          bool   `json:"userAgentOnly,omitempty"`
	LocalClientFingerprint string `json:"localClientFingerprint,omitempty"`
}

func ServiceConfigPath(stateDir string) string {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, serviceConfigFileName)
}

func ServiceConfigFromInstallOptions(opts ServiceInstallOptions) ServiceConfig {
	cfg := ServiceConfig{
		ServerAddr:          strings.TrimSpace(opts.ServerAddr),
		RelayServers:        NormalizeRelayServerEntries(opts.RelayServers, 34880),
		Room:                strings.TrimSpace(opts.Room),
		Token:               opts.Token,
		ServerToken:         opts.ServerToken,
		TargetAddr:          strings.TrimSpace(opts.TargetAddr),
		StreamTargetAddr:    strings.TrimSpace(opts.StreamTargetAddr),
		DisableAutoStreamer:     opts.DisableAutoStreamer,
		Headless:                opts.Headless,
		DisableOverlayDiscovery: opts.DisableOverlayDiscovery,
		BindIP:                  strings.TrimSpace(opts.BindIP),
		UseUPnP:             opts.UseUPnP,
		StateDir:            strings.TrimSpace(opts.StateDir),
		AllowClients:        normalizeFingerprintList(opts.AllowClients),
		StrictMTLS:           opts.StrictMTLS,
		AutoPinClients:       opts.AutoPinClients,
		DelayedAutoStart:     opts.DelayedAutoStart,
		DisableBootAutostart: opts.DisableBootAutostart,
		DefaultLoginUser:     strings.TrimSpace(opts.DefaultLoginUser),
		DarwinAppExeDir:      strings.TrimSpace(opts.DarwinAppExeDir),
		UserAgentOnly:        opts.UserAgentOnly,
	}
	return applyServiceConfigDefaults(cfg)
}

func (c ServiceConfig) Normalized() (ServiceConfig, error) {
	norm := applyServiceConfigDefaults(c)
	if norm.ServerAddr == "" {
		return ServiceConfig{}, fmt.Errorf("公网服务器地址 (serverAddr) 不能为空")
	}
	resolvedStateDir, err := ResolveServiceStateDir(norm.StateDir)
	if err != nil {
		return ServiceConfig{}, fmt.Errorf("解析状态目录失败: %w", err)
	}
	norm.StateDir = resolvedStateDir
	if norm.Room == "" {
		room, _, rErr := LoadOrCreateHostRoom(norm.StateDir)
		if rErr != nil {
			return ServiceConfig{}, rErr
		}
		norm.Room = room
	}
	return norm, nil
}

func (c ServiceConfig) ToInstallOptions(startNow bool) ServiceInstallOptions {
	norm := applyServiceConfigDefaults(c)
	if norm.StateDir == "" {
		if resolved, err := ResolveServiceStateDir(""); err == nil {
			norm.StateDir = resolved
		}
	}
	if norm.Room == "" {
		if room, _, err := LoadOrCreateHostRoom(norm.StateDir); err == nil && room != "" {
			norm.Room = room
		} else {
			norm.Room = FormatDefaultRoom("", "")
		}
	}
	return ServiceInstallOptions{
		ServerAddr:          norm.ServerAddr,
		RelayServers:        append([]RelayServerEntry(nil), norm.RelayServers...),
		Room:                norm.Room,
		Token:               norm.Token,
		ServerToken:         norm.ServerToken,
		TargetAddr:          norm.TargetAddr,
		StreamTargetAddr:    norm.StreamTargetAddr,
		DisableAutoStreamer:     norm.DisableAutoStreamer,
		Headless:                norm.Headless,
		DisableOverlayDiscovery: norm.DisableOverlayDiscovery,
		BindIP:                  norm.BindIP,
		UseUPnP:             norm.UseUPnP,
		StateDir:            norm.StateDir,
		AllowClients:        append([]string(nil), norm.AllowClients...),
		StrictMTLS:           norm.StrictMTLS,
		AutoPinClients:       norm.AutoPinClients,
		DelayedAutoStart:     norm.DelayedAutoStart,
		DisableBootAutostart: norm.DisableBootAutostart,
		DefaultLoginUser:     norm.DefaultLoginUser,
		DarwinAppExeDir:      norm.DarwinAppExeDir,
		UserAgentOnly:        norm.UserAgentOnly,
		StartNow:             startNow,
	}
}

func (c ServiceConfig) ToHostArgs() ([]string, error) {
	runArgs, err := BuildServiceRunArgs(c.ToInstallOptions(false))
	if err != nil {
		return nil, err
	}
	if len(runArgs) >= 2 && runArgs[0] == "service" && runArgs[1] == "run" {
		return runArgs[2:], nil
	}
	return runArgs, nil
}

func LoadServiceConfig(filePath string) (ServiceConfig, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return ServiceConfig{}, err
	}
	var cfg ServiceConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ServiceConfig{}, fmt.Errorf("解析服务配置失败: %w", err)
	}
	norm := applyServiceConfigDefaults(cfg)
	if norm.Room == "" {
		dir := norm.StateDir
		if dir == "" {
			dir = filepath.Dir(filePath)
		}
		if room, _, rErr := LoadOrCreateHostRoom(dir); rErr == nil && room != "" {
			norm.Room = room
		}
	}
	return norm, nil
}

func SaveServiceConfigAtomic(filePath string, cfg ServiceConfig) error {
	norm, err := cfg.Normalized()
	if err != nil {
		return err
	}
	if filePath == "" {
		filePath = ServiceConfigPath(norm.StateDir)
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return err
	}
	blob, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return err
	}
	blob = append(blob, '\n')
	tmpPath := filePath + ".tmp"
	if err := os.WriteFile(tmpPath, blob, 0o600); err != nil {
		return err
	}
	_ = RestrictFileToServiceAdmins(tmpPath)
	if err := os.Rename(tmpPath, filePath); err != nil {
		_ = os.Remove(filePath)
		if rErr := os.Rename(tmpPath, filePath); rErr != nil {
			return rErr
		}
	}
	return RestrictFileToServiceAdmins(filePath)
}

// ParseServiceRunArgs extracts structured options from CLI args used by "service run" or "host".
func ParseServiceRunArgs(args []string) ServiceInstallOptions {
	fs := flag.NewFlagSet("parse-service-run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	server := fs.String("server", "", "")
	room := fs.String("room", "", "")
	token := fs.String("token", "", "")
	serverToken := fs.String("server-token", "", "")
	target := fs.String("target", "127.0.0.1:3389", "")
	streamTarget := fs.String("stream-target", "127.0.0.1:34890", "")
	noAutoStreamer := fs.Bool("no-auto-streamer", false, "")
	headless := fs.Bool("headless", false, "")
	disableOverlay := fs.Bool("disable-overlay-discovery", false, "")
	bind := fs.String("bind", "auto", "")
	upnp := fs.Bool("upnp", true, "")
	stateDir := fs.String("state-dir", "", "")
	allowClient := fs.String("allow-client", "", "")
	strictMTLS := fs.Bool("strict-mtls", true, "")
	autoPin := fs.Bool("auto-pin", false, "")
	loginUser := fs.String("login-user", "", "")
	appExeDir := fs.String("app-exe-dir", "", "")

	_ = fs.Parse(args)

	return ServiceInstallOptions{
		ServerAddr:          strings.TrimSpace(*server),
		Room:                strings.TrimSpace(*room),
		Token:               *token,
		ServerToken:         *serverToken,
		TargetAddr:          strings.TrimSpace(*target),
		StreamTargetAddr:    strings.TrimSpace(*streamTarget),
		DisableAutoStreamer:     *noAutoStreamer,
		Headless:                *headless,
		DisableOverlayDiscovery: *disableOverlay,
		BindIP:                  strings.TrimSpace(*bind),
		UseUPnP:             *upnp,
		StateDir:            strings.TrimSpace(*stateDir),
		AllowClients:        splitAllowClientCSV(*allowClient),
		StrictMTLS:          *strictMTLS,
		AutoPinClients:      *autoPin,
		DefaultLoginUser:    strings.TrimSpace(*loginUser),
		DarwinAppExeDir:     strings.TrimSpace(*appExeDir),
	}
}

// ParseServiceBinaryCommand parses SCM BinaryPathName ("<exe> service run <flags...>") into ServiceConfig.
func ParseServiceBinaryCommand(cmdLine string) (ServiceConfig, bool) {
	tokens := SplitWindowsCommandLine(cmdLine)
	if len(tokens) == 0 {
		return ServiceConfig{}, false
	}
	flagStart := 0
	for i := 0; i < len(tokens); i++ {
		if strings.HasPrefix(tokens[i], "-") {
			flagStart = i
			break
		}
		if i == len(tokens)-1 {
			flagStart = len(tokens)
		}
	}
	if flagStart >= len(tokens) {
		return ServiceConfig{}, false
	}
	opts := ParseServiceRunArgs(tokens[flagStart:])
	return ServiceConfigFromInstallOptions(opts), true
}

// SplitWindowsCommandLine splits a Windows CreateProcess command line into unescaped argv tokens.
func SplitWindowsCommandLine(cmd string) []string {
	var args []string
	var cur strings.Builder
	inToken := false
	inQuotes := false
	backslashes := 0

	flushBackslashes := func(n int) {
		for i := 0; i < n; i++ {
			cur.WriteByte('\\')
		}
	}

	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if ch == '\\' {
			backslashes++
			inToken = true
			continue
		}
		if ch == '"' {
			inToken = true
			flushBackslashes(backslashes / 2)
			if backslashes%2 == 1 {
				cur.WriteByte('"')
			} else {
				inQuotes = !inQuotes
			}
			backslashes = 0
			continue
		}
		if backslashes > 0 {
			flushBackslashes(backslashes)
			backslashes = 0
		}
		if !inQuotes && (ch == ' ' || ch == '\t') {
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		inToken = true
		cur.WriteByte(ch)
	}
	if backslashes > 0 {
		flushBackslashes(backslashes)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

func applyServiceConfigDefaults(cfg ServiceConfig) ServiceConfig {
	cfg.ServerAddr = strings.TrimSpace(cfg.ServerAddr)
	if len(cfg.RelayServers) > 0 {
		cfg.RelayServers = NormalizeRelayServerEntries(cfg.RelayServers, 34880)
		if len(cfg.RelayServers) > 0 {
			cfg.ServerAddr = RelayServerAddrsString(cfg.RelayServers, 34880)
			if commonTok, uniform := uniformRelayServerToken(cfg.RelayServers); uniform {
				cfg.ServerToken = commonTok
			} else {
				cfg.ServerToken = ""
			}
		} else {
			cfg.RelayServers = nil
		}
	}
	cfg.Room = sanitizePersistedRoom(cfg.Room)
	if cfg.Headless {
		cfg.TargetAddr = "off"
		cfg.StreamTargetAddr = "off"
		cfg.DisableAutoStreamer = true
	} else {
		cfg.TargetAddr = strings.TrimSpace(cfg.TargetAddr)
		if cfg.TargetAddr == "" {
			cfg.TargetAddr = "127.0.0.1:3389"
		}
		cfg.StreamTargetAddr = strings.TrimSpace(cfg.StreamTargetAddr)
		if cfg.StreamTargetAddr == "" {
			cfg.StreamTargetAddr = "127.0.0.1:34890"
		}
	}
	cfg.BindIP = strings.TrimSpace(cfg.BindIP)
	if cfg.BindIP == "" {
		cfg.BindIP = "auto"
	}
	cfg.StateDir = strings.TrimSpace(cfg.StateDir)
	cfg.DefaultLoginUser = strings.TrimSpace(cfg.DefaultLoginUser)
	cfg.DarwinAppExeDir = strings.TrimSpace(cfg.DarwinAppExeDir)
	cfg.AllowClients = normalizeFingerprintList(cfg.AllowClients)
	if normFP := NormalizeFingerprint(cfg.LocalClientFingerprint); len(normFP) == 64 {
		cfg.LocalClientFingerprint = normFP
	} else {
		cfg.LocalClientFingerprint = ""
	}
	return cfg
}

// PreserveRedactedConfigSecrets restores redacted Token, ServerToken, and per-entry
// RelayServers tokens from existing when incoming fields were masked over a non-admin status pipe.
func PreserveRedactedConfigSecrets(
	incoming *ServiceConfig,
	existing ServiceConfig,
	preserveTok bool,
	preserveSrvTok bool,
	preserveRelayAddrs []string,
) {
	if incoming == nil {
		return
	}
	if preserveTok && strings.TrimSpace(incoming.Token) == "" {
		incoming.Token = existing.Token
	}
	if strings.TrimSpace(incoming.LocalClientFingerprint) == "" && strings.TrimSpace(existing.LocalClientFingerprint) != "" {
		incoming.LocalClientFingerprint = existing.LocalClientFingerprint
	}
	if preserveSrvTok && strings.TrimSpace(incoming.ServerToken) == "" {
		incoming.ServerToken = existing.ServerToken
	}
	if len(incoming.RelayServers) == 0 {
		return
	}
	preserveSet := make(map[string]bool, len(preserveRelayAddrs))
	for _, addr := range preserveRelayAddrs {
		for _, spec := range splitServerSpecs(addr) {
			if norm := normalizeServerSpec(spec, 34880); norm != "" {
				preserveSet[norm] = true
			}
		}
	}
	existingRelayMap := make(map[string]string)
	for _, ce := range existing.RelayServers {
		for _, spec := range splitServerSpecs(ce.Addr) {
			if norm := normalizeServerSpec(spec, 34880); norm != "" && ce.Token != "" {
				existingRelayMap[norm] = ce.Token
			}
		}
	}
	if len(existingRelayMap) == 0 && strings.TrimSpace(existing.ServerToken) != "" {
		for _, spec := range splitServerSpecs(existing.ServerAddr) {
			if norm := normalizeServerSpec(spec, 34880); norm != "" {
				existingRelayMap[norm] = existing.ServerToken
			}
		}
	}
	for i := range incoming.RelayServers {
		if strings.TrimSpace(incoming.RelayServers[i].Token) == "" &&
			(incoming.RelayServers[i].TokenConfigured || preserveSrvTok || len(preserveSet) > 0) {
			for _, spec := range splitServerSpecs(incoming.RelayServers[i].Addr) {
				norm := normalizeServerSpec(spec, 34880)
				if norm == "" {
					continue
				}
				if preserveSet[norm] || incoming.RelayServers[i].TokenConfigured || preserveSrvTok {
					if oldTok, ok := existingRelayMap[norm]; ok && oldTok != "" {
						incoming.RelayServers[i].Token = oldTok
						break
					}
				}
			}
		}
		incoming.RelayServers[i].TokenConfigured = false
	}
}

func splitAllowClientCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return normalizeFingerprintList(strings.Split(raw, ","))
}

func normalizeFingerprintList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		norm := NormalizeFingerprint(raw)
		if len(norm) != 64 {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}
