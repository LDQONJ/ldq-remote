package tunnel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// BootstrapDefaultOptions configures automatic post-install default provisioning and service startup.
type BootstrapDefaultOptions struct {
	StartNow         bool
	Timeout          time.Duration
	FreeNodesURL     string
	StateDir         string
	DefaultLoginUser string
	DarwinAppExeDir  string
	UserAgentOnly    bool
	Headless         bool
	ServiceExePath   string
}

// BootstrapDefaultResult summarizes actions taken by BootstrapDefaultService.
type BootstrapDefaultResult struct {
	SkippedAlreadyInstalled bool
	Installed               bool
	GeneratedToken          bool
	AddedFreeP2PNodes       int
	Status                  ServiceStatusInfo
}

type bootstrapDefaultDeps struct {
	goos            string
	queryStatus     func() (ServiceStatusInfo, error)
	resolveStateDir func(string) (string, error)
	loadConfig      func(string) (ServiceConfig, error)
	lookupUserHome  func(string) string
	programDataDir  string
	fetchFreeNodes  func(context.Context, string) ([]NormalizedFreeP2PNode, string, error)
	genToken        func() string
	installService  func(ServiceInstallOptions) (ServiceStatusInfo, error)
}

func defaultBootstrapDefaultDeps() bootstrapDefaultDeps {
	progDataDir := ""
	if runtime.GOOS == "windows" {
		if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
			progDataDir = filepath.Join(pd, "ldq-remote")
		}
	}
	return bootstrapDefaultDeps{
		goos:            runtime.GOOS,
		queryStatus:     QueryServiceStatus,
		resolveStateDir: ResolveServiceStateDir,
		loadConfig:      LoadServiceConfig,
		lookupUserHome: func(username string) string {
			clean := strings.TrimSpace(username)
			if clean == "" || clean == "root" {
				return ""
			}
			u, err := user.Lookup(clean)
			if err != nil || u == nil {
				return ""
			}
			return u.HomeDir
		},
		programDataDir: progDataDir,
		fetchFreeNodes: func(ctx context.Context, targetURL string) ([]NormalizedFreeP2PNode, string, error) {
			return FetchFreeP2PNodesManifest(ctx, targetURL, nil, "ldq-remote-service")
		},
		genToken:       GenerateRandomToken,
		installService: InstallService,
	}
}

// BootstrapDefaultService idempotently ensures a fresh installation has a random room token,
// cloud free P2P nodes mounted to the host, and the background service installed and started.
// Existing service installations and persisted configurations are preserved untouched.
func BootstrapDefaultService(ctx context.Context, opts BootstrapDefaultOptions) (BootstrapDefaultResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return bootstrapDefaultServiceWithDeps(ctx, opts, defaultBootstrapDefaultDeps())
}

func bootstrapDefaultServiceWithDeps(
	ctx context.Context,
	opts BootstrapDefaultOptions,
	deps bootstrapDefaultDeps,
) (BootstrapDefaultResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if deps.queryStatus == nil || deps.resolveStateDir == nil || deps.loadConfig == nil ||
		deps.fetchFreeNodes == nil || deps.genToken == nil || deps.installService == nil {
		return BootstrapDefaultResult{}, errors.New("bootstrap-default 内部依赖未完整初始化")
	}

	if info, err := deps.queryStatus(); err == nil && info.Installed {
		return BootstrapDefaultResult{
			SkippedAlreadyInstalled: true,
			Status:                  info,
		}, nil
	}

	var stateDir string
	if cleanDir := strings.TrimSpace(opts.StateDir); cleanDir != "" {
		resolved, err := deps.resolveStateDir(cleanDir)
		if err != nil {
			return BootstrapDefaultResult{}, fmt.Errorf("解析状态目录失败: %w", err)
		}
		stateDir = resolved
	} else {
		resolved, err := deps.resolveStateDir("")
		if err != nil {
			return BootstrapDefaultResult{}, fmt.Errorf("解析状态目录失败: %w", err)
		}
		stateDir = resolved
		if deps.goos == "darwin" && !opts.UserAgentOnly && strings.TrimSpace(stateDir) == "" {
			stateDir = DarwinSystemStateDir
		}
	}

	var (
		cfg                ServiceConfig
		loadedExisting     bool
		sourceUserStateDir string
	)
	if cfgPath := ServiceConfigPath(stateDir); cfgPath != "" {
		if existing, err := deps.loadConfig(cfgPath); err == nil {
			cfg = existing
			loadedExisting = true
		}
	}
	if !loadedExisting && deps.goos == "darwin" && strings.TrimSpace(opts.DefaultLoginUser) != "" && deps.lookupUserHome != nil {
		if homeDir := strings.TrimSpace(deps.lookupUserHome(opts.DefaultLoginUser)); homeDir != "" {
			candUserDir := filepath.Join(homeDir, "Library", "Application Support", "ldq-remote")
			if filepath.Clean(candUserDir) != filepath.Clean(stateDir) {
				if existing, err := deps.loadConfig(ServiceConfigPath(candUserDir)); err == nil {
					cfg = existing
					loadedExisting = true
					sourceUserStateDir = candUserDir
				}
			}
		}
	}
	if !loadedExisting && deps.goos == "windows" && strings.TrimSpace(deps.programDataDir) != "" &&
		filepath.Clean(stateDir) != filepath.Clean(deps.programDataDir) {
		if existing, err := deps.loadConfig(ServiceConfigPath(deps.programDataDir)); err == nil {
			cfg = existing
			loadedExisting = true
		}
	}
	if !loadedExisting {
		cfg = ServiceConfig{
			UseUPnP:              true,
			StrictMTLS:           true,
			AutoPinClients:       false,
			DisableAutoStreamer:  opts.Headless,
			Headless:             opts.Headless,
			DisableBootAutostart: false,
		}
		if opts.Headless {
			cfg.TargetAddr = "off"
			cfg.StreamTargetAddr = "off"
		}
	} else if opts.Headless {
		cfg.Headless = true
		cfg.TargetAddr = "off"
		cfg.StreamTargetAddr = "off"
		cfg.DisableAutoStreamer = true
	}

	var res BootstrapDefaultResult
	if strings.TrimSpace(cfg.Token) == "" {
		tok := strings.TrimSpace(deps.genToken())
		if tok == "" {
			tok = GenerateRandomToken()
		}
		cfg.Token = tok
		res.GeneratedToken = true
	}

	if len(cfg.RelayServers) == 0 && strings.TrimSpace(cfg.ServerAddr) == "" {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		fetchCtx, cancel := context.WithTimeout(ctx, timeout)
		nodes, _, fetchErr := deps.fetchFreeNodes(fetchCtx, EffectiveFreeP2PNodesURL(opts.FreeNodesURL))
		cancel()
		if fetchErr != nil {
			return BootstrapDefaultResult{}, fmt.Errorf("拉取免费 P2P 节点清单失败: %w", fetchErr)
		}
		entries := FreeP2PNodesToRelayServerEntries(nodes)
		if len(entries) == 0 {
			return BootstrapDefaultResult{}, errors.New("云端免费 P2P 节点清单为空，无法初始化默认节点")
		}
		cfg.RelayServers = entries
		cfg.ServerAddr = RelayServerAddrsString(entries, 34880)
		if commonTok, uniform := uniformRelayServerToken(entries); uniform {
			cfg.ServerToken = commonTok
		} else {
			cfg.ServerToken = ""
		}
		res.AddedFreeP2PNodes = len(entries)
	}

	cfg.StateDir = stateDir
	if loginUser := strings.TrimSpace(opts.DefaultLoginUser); loginUser != "" {
		cfg.DefaultLoginUser = loginUser
	}
	if appExeDir := strings.TrimSpace(opts.DarwinAppExeDir); appExeDir != "" {
		cfg.DarwinAppExeDir = appExeDir
	}
	cfg.UserAgentOnly = opts.UserAgentOnly

	installOpts := cfg.ToInstallOptions(opts.StartNow)
	installOpts.ServiceExePath = strings.TrimSpace(opts.ServiceExePath)
	installOpts.SourceUserStateDir = sourceUserStateDir

	info, err := deps.installService(installOpts)
	if err != nil {
		return BootstrapDefaultResult{}, err
	}
	res.Installed = true
	res.Status = info
	return res, nil
}
