package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"com.ldq/ldq-tunnel/winupdate"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "version", "-v", "--version", "-version":
		fmt.Printf("LDQ Remote Service %s\n", tunnel.AppVersion)
		return
	case "server":
		runServer(ctx, os.Args[2:])
	case "host":
		runHost(ctx, os.Args[2:])
	case "service":
		runServiceCmd(os.Args[2:])
	case "status":
		runStatusCmd(os.Args[2:])
	case "pair":
		runPairCmd(ctx, os.Args[2:])
	case "pair-join":
		runPairJoinCmd(ctx, os.Args[2:])
	case "clients":
		runClientsCmd(os.Args[2:])
	case "peers":
		runPeersCmd(ctx, os.Args[2:])
	case "term", "terminal":
		runTermCmd(ctx, os.Args[2:])
	case "forward", "fwd":
		runForwardCmd(ctx, os.Args[2:])
	case "mount":
		runMountCmd(ctx, os.Args[2:])
	case "umount", "unmount":
		runUmountCmd(os.Args[2:])
	case "relay":
		runRelayCmd(os.Args[2:])
	case "config":
		runConfigCmd(os.Args[2:])
	case "vdd":
		runVddCmd(os.Args[2:])
	case "session-agent":
		runSessionAgent(ctx, os.Args[2:])
	case "desktop-launch":
		runDesktopLaunch(os.Args[2:])
	case "apply-portable-update":
		runApplyPortableUpdate(os.Args[2:])
	case "terminal-helper":
		if err := tunnel.RunTerminalHelper(os.Args[2:]); err != nil {
			os.Exit(1)
		}
	case "client":
		runClient(ctx, os.Args[2:])
	default:
		printUsage()
		os.Exit(2)
	}
}

type hostFlagValues struct {
	server         *string
	room           *string
	token          *string
	serverToken    *string
	target         *string
	streamTarget   *string
	noAutoStreamer *bool
	headless       *bool
	loginUser      *string
	disableOverlay *bool
	bind           *string
	upnp           *bool
	stateDir       *string
	allowClient    *string
	strictMTLS     *bool
	autoPin        *bool
}

func registerHostFlags(fs *flag.FlagSet) *hostFlagValues {
	return &hostFlagValues{
		server:         fs.String("server", "", "公网服务器地址，支持单入口或逗号分隔多入口 (如 203.0.113.10:34880,[2001:db8::1]:34880)"),
		room:           fs.String("room", "", "主机房间标识 (留空首次自动生成 主机名-公钥指纹前缀 并持久化)"),
		token:          fs.String("token", "", "房间端到端认证密钥 (不填且无白名单时自动生成强随机密钥)"),
		serverToken:    fs.String("server-token", "", "可选中转服务器密钥 (默认复用 -token)"),
		target:         fs.String("target", "127.0.0.1:3389", "本地 RDP 服务地址 (仅 Windows)"),
		streamTarget:   fs.String("stream-target", "127.0.0.1:34890", "本地串流捕获端地址 (off 禁用)"),
		noAutoStreamer: fs.Bool("no-auto-streamer", false, "禁用按需自动启动同目录 ldq-remote-streamer"),
		headless:       fs.Bool("headless", false, "无桌面仅被控模式（禁用桌面串流与 RDP，配对后默认允许远程终端、文件传输与端口映射）"),
		loginUser:      fs.String("login-user", "", "Linux root 运行时非提权远程终端的默认目标用户（如 ubuntu）"),
		disableOverlay: fs.Bool("disable-overlay-discovery", false, "禁用虚拟组网（EasyTier/WireGuard/Tailscale）自动发现"),
		bind:           fs.String("bind", "auto", "绑定物理网卡 IPv4/IPv6 (auto 自动跳过 Clash/TUN 虚拟网卡)"),
		upnp:           fs.Bool("upnp", true, "自动申请路由器 UPnP UDP 端口映射并定时续租"),
		stateDir:       fs.String("state-dir", "", "证书与白名单持久化目录 (默认用户配置目录)"),
		allowClient:    fs.String("allow-client", "", "逗号分隔的允许连接的客户端 SHA-256 证书指纹白名单"),
		strictMTLS:     fs.Bool("strict-mtls", true, "严格白名单模式 (仅放行已绑定客户端证书指纹，未绑定设备在 TLS 握手阶段即拒绝)"),
		autoPin:        fs.Bool("auto-pin", false, "首次双向认证通过后自动记录客户端证书指纹到 authorized_clients.json"),
	}
}

func parseAllowClients(raw string) []string {
	var allowed []string
	for _, item := range strings.Split(raw, ",") {
		if norm := tunnel.NormalizeFingerprint(item); len(norm) == 64 {
			allowed = append(allowed, norm)
		}
	}
	return allowed
}

func envStringDefault(getenv func(string) string, key, fallback string) string {
	if getenv == nil {
		return fallback
	}
	if raw := strings.TrimSpace(getenv(key)); raw != "" {
		return raw
	}
	return fallback
}

func envIntDefault(getenv func(string) string, key string, fallback int) int {
	if getenv == nil {
		return fallback
	}
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

func envBoolDefault(getenv func(string) string, key string, fallback bool) bool {
	if getenv == nil {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func parseServerConfig(args []string, getenv func(string) string) (tunnel.ServerConfig, bool) {
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	listen := fs.String("listen", ":34880", "公网 UDP 双栈监听地址 (如 :34880 或 0.0.0.0:34880)")
	probeListen := fs.String("probe-listen", envStringDefault(getenv, "LDQ_PROBE_LISTEN", ""), "可选双端口 NAT 探测辅助 IPv4 UDP 监听地址 (留空默认主端口+1，off 禁用，环境变量: LDQ_PROBE_LISTEN)")
	publicV4 := fs.String("public-v4", "", "可选公网 IPv4 通告入口 (host:port)")
	publicV6 := fs.String("public-v6", "", "可选公网 IPv6 通告入口 ([ipv6]:port，默认自动识别公网 GUA IPv6)")
	token := fs.String("token", "", "信令 HMAC 鉴权密钥 (强烈建议配置，未通过验签的包静默丢弃)")
	allowOpen := fs.Bool("allow-insecure-open", false, "允许无密钥开放信令 (仅限本地调试，不建议公网使用)")
	maxRelayMbps := fs.Int("max-relay-mbps", 200, "单个房间中转速率上限 (Mbps，-1 表示不限制)")
	maxRooms := fs.Int("max-rooms", envIntDefault(getenv, "LDQ_MAX_ROOMS", 1024), "最大同时在线房间数 (环境变量: LDQ_MAX_ROOMS)")
	maxReplayCache := fs.Int("max-replay-cache", envIntDefault(getenv, "LDQ_MAX_REPLAY_CACHE", 65536), "全局 180 秒窗口防重放缓存上限 (环境变量: LDQ_MAX_REPLAY_CACHE)")
	maxReplayPerScope := fs.Int("max-replay-per-scope", envIntDefault(getenv, "LDQ_MAX_REPLAY_PER_SCOPE", 2048), "单源 IP 作用域 180 秒防重放上限 (环境变量: LDQ_MAX_REPLAY_PER_SCOPE)")
	udpBufKB := fs.Int("udp-buffer-kb", envIntDefault(getenv, "LDQ_UDP_BUFFER_KB", 7168), "UDP 收发缓冲区大小 KiB (-1 保持系统默认，环境变量: LDQ_UDP_BUFFER_KB)")
	p2pOnly := fs.Bool("p2p-only", envBoolDefault(getenv, "LDQ_P2P_ONLY", false), "仅协助 P2P 打洞与信令/配对/状态/副屏功能，不提供中继流量转发 (环境变量: LDQ_P2P_ONLY)")
	_ = fs.Parse(args)

	effectiveToken := strings.TrimSpace(*token)
	autoGen := false
	if effectiveToken == "" && !*allowOpen {
		effectiveToken = tunnel.NewNonceHex()
		autoGen = true
	}

	var maxRelayBps int64
	if *maxRelayMbps < 0 {
		maxRelayBps = -1
	} else if *maxRelayMbps > 0 {
		maxRelayBps = int64(*maxRelayMbps) * 1024 * 1024 / 8
	}

	effRooms := *maxRooms
	if effRooms <= 0 {
		log.Printf("[server] ⚠️ -max-rooms=%d 非法，已回退安全默认值 1024", effRooms)
		effRooms = 1024
	}
	effReplayCache := *maxReplayCache
	if effReplayCache <= 0 {
		log.Printf("[server] ⚠️ -max-replay-cache=%d 非法，已回退安全默认值 65536", effReplayCache)
		effReplayCache = 65536
	}
	effReplayPerScope := *maxReplayPerScope
	if effReplayPerScope <= 0 {
		log.Printf("[server] ⚠️ -max-replay-per-scope=%d 非法，已回退安全默认值 2048", effReplayPerScope)
		effReplayPerScope = 2048
	}

	return tunnel.ServerConfig{
		ListenAddr:         *listen,
		ProbeListenAddr:    strings.TrimSpace(*probeListen),
		PublicV4:           *publicV4,
		PublicV6:           *publicV6,
		Token:              effectiveToken,
		MaxRooms:           effRooms,
		MaxRelayBpsPerRoom: maxRelayBps,
		MaxReplayEntries:   effReplayCache,
		MaxReplayPerScope:  effReplayPerScope,
		UDPBufferKB:        *udpBufKB,
		DisableRelay:       *p2pOnly,
	}, autoGen
}

func runServer(ctx context.Context, args []string) {
	cfg, autoGen := parseServerConfig(args, os.Getenv)
	if autoGen {
		log.Printf("[server] ⚠️ 未传入 -token 且未开启 -allow-insecure-open，已自动生成本次临时信令密钥 (-server-token): %s", cfg.Token)
	}

	srv, err := tunnel.StartServer(cfg)
	if err != nil {
		log.Fatalf("启动服务端失败: %v", err)
	}
	defer srv.Close()
	if err := srv.Run(ctx); err != nil {
		log.Fatalf("服务端退出: %v", err)
	}
}

func runHost(ctx context.Context, args []string) {
	defer tunnel.EnableHostRealtimeScheduling()()
	fs := flag.NewFlagSet("host", flag.ExitOnError)
	hf := registerHostFlags(fs)
	stopEventHandle := fs.Uint64("stop-event-handle", 0, "内部参数: Windows 服务停止事件句柄")
	sasEventHandle := fs.Uint64("sas-event-handle", 0, "内部参数: Windows 服务 SendSAS 事件句柄")
	sessionEventHandle := fs.Uint64("session-event-handle", 0, "内部参数: Windows 控制台会话切换通知句柄")
	_ = fs.Parse(args)

	if strings.TrimSpace(*hf.server) == "" {
		log.Printf("[host] 未配置 -server，以纯局域网无中转直连模式运行")
	}

	h, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:          *hf.server,
		Room:                *hf.room,
		Token:               *hf.token,
		ServerToken:         *hf.serverToken,
		TargetAddr:          *hf.target,
		StreamTargetAddr:    *hf.streamTarget,
		DisableAutoStreamer:     *hf.noAutoStreamer,
		Headless:                *hf.headless,
		DefaultLoginUser:        strings.TrimSpace(*hf.loginUser),
		DisableOverlayDiscovery: *hf.disableOverlay,
		BindIP:                  *hf.bind,
		UseUPnP:             *hf.upnp,
		StateDir:            *hf.stateDir,
		AllowClients:        parseAllowClients(*hf.allowClient),
		StrictMTLS:          *hf.strictMTLS,
		AutoPinClients:      *hf.autoPin,
		StopEventHandle:     *stopEventHandle,
		SASEventHandle:      *sasEventHandle,
		SessionEventHandle:  *sessionEventHandle,
	})
	if err != nil {
		log.Fatalf("启动被控端失败: %v", err)
	}
	defer h.Close()

	if err := h.Run(ctx); err != nil {
		log.Fatalf("被控端运行错误: %v", err)
	}
}

func serviceLabelForOS(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "windows":
		return "Windows 服务"
	case "darwin":
		return "macOS 后台服务"
	case "linux":
		return "Linux 后台服务"
	default:
		return "后台服务"
	}
}

func serviceIdentifierForOS(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin":
		return tunnel.LaunchdAgentLabel
	case "linux":
		return tunnel.LinuxSystemdUnitName
	default:
		return tunnel.ServiceName
	}
}

func formatServiceActionMessage(action, suffix, goos string) string {
	label := serviceLabelForOS(goos)
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "windows", "darwin", "linux":
		return fmt.Sprintf("%s %s%s", action, label, suffix)
	default:
		return fmt.Sprintf("%s%s%s", action, label, suffix)
	}
}

func runServiceCmd(args []string) {
	if len(args) == 0 {
		printServiceUsage()
		os.Exit(2)
	}
	goos := runtime.GOOS
	svcIdent := serviceIdentifierForOS(goos)
	switch args[0] {
	case "install":
		runServiceInstall(args[1:])
	case "bootstrap-default":
		runServiceBootstrapDefault(args[1:])
	case "init-config":
		runServiceInitConfig(args[1:])
	case "uninstall", "remove":
		if err := tunnel.UninstallService(); err != nil {
			log.Fatalf("%s: %v", formatServiceActionMessage("卸载", "失败", goos), err)
		}
		fmt.Printf("%s %s\n", formatServiceActionMessage("已停止并卸载", "", goos), svcIdent)
	case "start":
		info, err := tunnel.StartInstalledService()
		if err != nil {
			log.Fatalf("%s: %v", formatServiceActionMessage("启动", "失败", goos), err)
		}
		printServiceStatus(info)
	case "stop":
		if err := tunnel.StopInstalledService(); err != nil {
			log.Fatalf("%s: %v", formatServiceActionMessage("停止", "失败", goos), err)
		}
		fmt.Printf("%s %s\n", formatServiceActionMessage("已停止", "", goos), svcIdent)
	case "restart":
		info, err := tunnel.RestartInstalledService()
		if err != nil {
			log.Fatalf("%s: %v", formatServiceActionMessage("重启", "失败", goos), err)
		}
		printServiceStatus(info)
	case "status":
		info, err := tunnel.QueryServiceStatus()
		if err != nil {
			log.Fatalf("%s: %v", formatServiceActionMessage("查询", "状态失败", goos), err)
		}
		printServiceStatus(info)
	case "logs":
		fs := flag.NewFlagSet("service logs", flag.ExitOnError)
		lines := fs.Int("n", 80, "显示末尾日志行数")
		_ = fs.Parse(args[1:])
		logPath := tunnel.DefaultServiceLogPath()
		out, err := tunnel.ReadLastLogLines(logPath, *lines)
		if err != nil {
			log.Fatalf("读取服务日志失败 (%s): %v", logPath, err)
		}
		fmt.Printf("=== %s (最近 %d 行) ===\n", logPath, len(out))
		for _, line := range out {
			fmt.Println(line)
		}
	case "run":
		if err := tunnel.RunService(args[1:]); err != nil {
			log.Fatalf("%s: %v", formatServiceActionMessage("运行", "失败", goos), err)
		}
	case "apply-file":
		runServiceApplyFile(args[1:])
	case "sync-installed":
		runServiceSyncInstalled(args[1:])
	case "notify-updating":
		runServiceNotifyUpdating(args[1:])
	case "ctl":
		runServiceCtlFile(args[1:])
	case "boot-autostart":
		runServiceBootAutostart(args[1:])
	default:
		printServiceUsage()
		os.Exit(2)
	}
}

func runServiceBootstrapDefault(args []string) {
	fs := flag.NewFlagSet("service bootstrap-default", flag.ExitOnError)
	startNow := fs.Bool("start", true, "初始化完成后立即启动后台服务")
	timeoutSec := fs.Int("timeout-sec", 10, "拉取云端免费 P2P 节点超时（秒）")
	freeNodesURL := fs.String("free-nodes-url", "", "可选覆盖免费 P2P 节点清单 URL")
	stateDir := fs.String("state-dir", "", "可选显式状态目录")
	loginUser := fs.String("login-user", "", "目标登录用户名（macOS 登录态 / Linux 终端默认用户）")
	appExeDir := fs.String("app-exe-dir", "", "macOS 应用二进制目录 (Contents/MacOS)")
	userAgentOnly := fs.Bool("user-agent", false, "macOS 仅安装当前用户登录态 LaunchAgent")
	headless := fs.Bool("headless", false, "无桌面仅被控模式（禁用桌面串流与 RDP，配对后默认允许远程终端）")
	_ = fs.Parse(args)

	timeout := time.Duration(*timeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	res, err := tunnel.BootstrapDefaultService(context.Background(), tunnel.BootstrapDefaultOptions{
		StartNow:         *startNow,
		Timeout:          timeout,
		FreeNodesURL:     *freeNodesURL,
		StateDir:         *stateDir,
		DefaultLoginUser: *loginUser,
		DarwinAppExeDir:  *appExeDir,
		UserAgentOnly:    *userAgentOnly,
		Headless:         *headless,
	})
	if err != nil {
		log.Fatalf("%s: %v", formatServiceActionMessage("初始化默认", "失败", runtime.GOOS), err)
	}
	if res.SkippedAlreadyInstalled {
		fmt.Printf("ℹ️ 已检测到安装好的%s (%s)，跳过默认初始化\n", serviceLabelForOS(runtime.GOOS), res.Status.Name)
		return
	}
	fmt.Printf("✅ 已完成默认初始化并安装%s: %s (%s), 随机密钥=%t, 免费P2P节点=%d\n",
		serviceLabelForOS(runtime.GOOS), res.Status.Name, res.Status.State, res.GeneratedToken, res.AddedFreeP2PNodes)
}

type serviceApplyFilePayload struct {
	Config                   tunnel.ServiceConfig `json:"config"`
	PreserveEmptyToken       bool                 `json:"preserveEmptyToken,omitempty"`
	PreserveEmptyServerToken bool                 `json:"preserveEmptyServerToken,omitempty"`
	PreserveEmptyRelayAddrs  []string             `json:"preserveEmptyRelayAddrs,omitempty"`
}

func runServiceApplyFile(args []string) {
	fs := flag.NewFlagSet("service apply-file", flag.ExitOnError)
	filePath := fs.String("file", "", "配置 JSON 文件路径")
	installIfOffline := fs.Bool("install", true, "服务未就绪时自动安装或更新服务")
	forceReinstall := fs.Bool("force-reinstall", false, "跳过在线热更新通道并重新部署服务与配置")
	_ = fs.Parse(args)

	cleanPath := strings.TrimSpace(*filePath)
	if cleanPath == "" {
		log.Fatalf("service apply-file 缺少 -file 参数")
	}
	raw, readErr := os.ReadFile(cleanPath)
	_ = os.Remove(cleanPath)
	if readErr != nil {
		log.Fatalf("读取配置文件失败: %v", readErr)
	}

	var wrapped serviceApplyFilePayload
	var hasWrapper struct {
		Config *tunnel.ServiceConfig `json:"config"`
	}
	if err := json.Unmarshal(raw, &hasWrapper); err == nil && hasWrapper.Config != nil {
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			log.Fatalf("解析配置包装结构失败: %v", err)
		}
	} else {
		var plainCfg tunnel.ServiceConfig
		if err := json.Unmarshal(raw, &plainCfg); err != nil {
			log.Fatalf("解析配置失败: %v", err)
		}
		wrapped.Config = plainCfg
	}

	rawCfg := wrapped.Config
	if _, err := rawCfg.Normalized(); err != nil {
		log.Fatalf("配置校验失败: %v", err)
	}

	if !*forceReinstall {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		resp, pipeErr := tunnel.CallControlPipe(ctx, tunnel.ControlPipeName, tunnel.PipeRequest{
			Action:                   tunnel.PipeActionApplyConfig,
			Config:                   &rawCfg,
			PreserveEmptyToken:       wrapped.PreserveEmptyToken,
			PreserveEmptyServerToken: wrapped.PreserveEmptyServerToken,
			PreserveEmptyRelayAddrs:  wrapped.PreserveEmptyRelayAddrs,
		})
		cancel()
		if pipeErr == nil {
			if !resp.OK {
				log.Fatalf("应用配置失败: %s", resp.Error)
			}
			return
		}
		if !*installIfOffline {
			log.Fatalf("连接服务控制通道失败: %v", pipeErr)
		}
	}

	if wrapped.PreserveEmptyToken || wrapped.PreserveEmptyServerToken || len(wrapped.PreserveEmptyRelayAddrs) > 0 {
		info, _ := tunnel.QueryServiceStatus()
		existing := tunnel.ResolveInstalledServiceConfig(info)
		if existing.StateDir == "" {
			existing.StateDir = rawCfg.StateDir
		}
		if diskCfg, dErr := tunnel.LoadServiceConfig(tunnel.ServiceConfigPath(existing.StateDir)); dErr == nil {
			existing = diskCfg
		} else if strings.TrimSpace(rawCfg.StateDir) != "" && filepath.Clean(rawCfg.StateDir) != filepath.Clean(existing.StateDir) {
			if userCfg, uErr := tunnel.LoadServiceConfig(tunnel.ServiceConfigPath(rawCfg.StateDir)); uErr == nil {
				existing = userCfg
			}
		}
		tunnel.PreserveRedactedConfigSecrets(&rawCfg, existing, wrapped.PreserveEmptyToken, wrapped.PreserveEmptyServerToken, wrapped.PreserveEmptyRelayAddrs)
	}
	norm, err := rawCfg.Normalized()
	if err != nil {
		log.Fatalf("配置校验失败: %v", err)
	}

	opts := norm.ToInstallOptions(true)
	if strings.TrimSpace(rawCfg.StateDir) != "" {
		opts.SourceUserStateDir = rawCfg.StateDir
	}
	if _, err := tunnel.InstallService(opts); err != nil {
		log.Fatalf("更新并启动服务失败: %v", err)
	}
}

func runServiceSyncInstalled(args []string) {
	fs := flag.NewFlagSet("service sync-installed", flag.ExitOnError)
	startNow := fs.Bool("start", false, "同步服务路径后是否启动服务")
	notifyUpdating := fs.Bool("notify-updating", true, "更新替换前先通知在线主控端进入无感重连等待")
	_ = fs.Parse(args)

	info, err := tunnel.QueryServiceStatus()
	if err != nil {
		log.Fatalf("查询服务状态失败: %v", err)
	}
	if !info.Installed {
		return
	}
	if *notifyUpdating {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		if tunnel.NotifyServiceHostUpdating(ctx) == nil {
			time.Sleep(200 * time.Millisecond)
		}
		cancel()
	}
	cfg := tunnel.ResolveInstalledServiceConfig(info)
	if strings.TrimSpace(cfg.ServerAddr) == "" {
		if *startNow {
			if _, sErr := tunnel.StartInstalledService(); sErr != nil {
				log.Fatalf("启动已有服务失败: %v", sErr)
			}
		}
		return
	}
	if _, iErr := tunnel.InstallService(cfg.ToInstallOptions(*startNow)); iErr != nil {
		log.Fatalf("更新服务安装路径失败: %v", iErr)
	}
}

func runServiceNotifyUpdating(args []string) {
	fs := flag.NewFlagSet("service notify-updating", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "可选指定状态目录（用于 root 提权更新时定位桌面用户控制 socket）")
	_ = fs.Parse(args)

	// Best-effort hold so any detached display/privacy keeper survives service/streamer restart
	// even if the control socket is slow or unavailable.
	_ = winupdate.HoldVddKeeperForUpdate(20000)

	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	if dir := strings.TrimSpace(*stateDir); dir != "" {
		sockPath := filepath.Join(dir, "run", "ctl.sock")
		if resp, err := tunnel.CallControlPipe(ctx, sockPath, tunnel.PipeRequest{Action: tunnel.PipeActionHostUpdating}); err == nil && resp.OK {
			return
		}
	}
	if err := tunnel.NotifyServiceHostUpdating(ctx); err != nil {
		// Best-effort during upgrades; older or stopped services must never block installation.
		return
	}
}

func runServiceCtlFile(args []string) {
	fs := flag.NewFlagSet("service ctl", flag.ExitOnError)
	reqPath := fs.String("req-file", "", "请求 JSON 文件路径")
	respPath := fs.String("resp-file", "", "响应 JSON 文件路径")
	timeoutMs := fs.Int("timeout-ms", 35000, "控制管道调用超时（毫秒）")
	_ = fs.Parse(args)

	cleanReq := strings.TrimSpace(*reqPath)
	if cleanReq == "" {
		log.Fatalf("service ctl 缺少 -req-file 参数")
	}
	raw, readErr := os.ReadFile(cleanReq)
	_ = os.Remove(cleanReq)
	if readErr != nil {
		log.Fatalf("读取控制请求失败: %v", readErr)
	}

	var req tunnel.PipeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		log.Fatalf("解析控制请求失败: %v", err)
	}

	ms := *timeoutMs
	if ms < 5000 {
		ms = 5000
	} else if ms > 60000 {
		ms = 60000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(ms)*time.Millisecond)
	defer cancel()
	resp, pipeErr := tunnel.CallControlPipe(ctx, tunnel.ControlPipeName, req)
	if pipeErr != nil {
		resp = tunnel.PipeResponse{OK: false, Error: pipeErr.Error()}
	}
	if cleanResp := strings.TrimSpace(*respPath); cleanResp != "" {
		blob, _ := json.Marshal(resp)
		blob = append(blob, '\n')
		if wErr := os.WriteFile(cleanResp, blob, 0o600); wErr != nil {
			log.Fatalf("写入响应文件失败: %v", wErr)
		}
	}
	if pipeErr != nil {
		log.Fatalf("执行服务控制指令失败: %v", pipeErr)
	}
	if !resp.OK {
		log.Fatalf("服务返回错误: %s", resp.Error)
	}
}

func runServiceBootAutostart(args []string) {
	fs := flag.NewFlagSet("service boot-autostart", flag.ExitOnError)
	enabled := fs.Bool("enabled", true, "是否开机自启后台服务")
	_ = fs.Parse(args)
	if err := tunnel.SetInstalledServiceAutostart(*enabled); err != nil {
		log.Fatalf("设置服务开机自启失败: %v", err)
	}
}

func runServiceInstall(args []string) {
	fs := flag.NewFlagSet("service install", flag.ExitOnError)
	hf := registerHostFlags(fs)
	delayed := fs.Bool("delayed", false, "延迟开机自启动 (等待网络就绪)")
	startNow := fs.Bool("start", true, "安装完成后立即启动服务")
	installVDD := fs.Bool("vdd", true, "若未安装虚拟屏驱动则一并安装 (x64 用 ParsecVDA，ARM64 用 MttVDD)")
	userAgentOnly := fs.Bool("user-agent", false, "macOS 仅安装当前用户登录态 LaunchAgent（不安装系统级 LaunchDaemon）")
	_ = fs.Parse(args)

	if *hf.server == "" {
		fmt.Fprintln(os.Stderr, "错误: -server 为必填参数")
		fs.Usage()
		os.Exit(2)
	}

	resolvedStateDir, err := tunnel.ResolveServiceStateDir(*hf.stateDir)
	if err != nil {
		log.Fatalf("解析 state-dir 失败: %v", err)
	}

	if *installVDD && runtime.GOOS == "windows" {
		installed, detail := tunnel.QueryVDDStatus()
		if !installed {
			fmt.Println("⏳ 正在自动安装虚拟显示驱动 (VDD)...")
			if vErr := tunnel.InstallVDD(); vErr != nil {
				if tunnel.IsVddRebootRequiredError(vErr) {
					log.Printf("⏳ 虚拟屏驱动变更需要重启电脑以生效 (仍将继续安装后台服务): %v", vErr)
				} else {
					log.Printf("⚠️ 虚拟屏驱动安装未完成 (仍会继续安装后台服务，可稍后单独运行 `ldq-remote-service vdd install`): %v", vErr)
				}
			} else {
				_, newDetail := tunnel.QueryVDDStatus()
				fmt.Printf("✅ 虚拟显示驱动已就绪: %s\n", newDetail)
			}
		} else {
			fmt.Printf("✅ 检测到虚拟显示驱动已就绪: %s\n", detail)
		}
	}

	opts := tunnel.ServiceInstallOptions{
		ServerAddr:          *hf.server,
		Room:                *hf.room,
		Token:               *hf.token,
		ServerToken:         *hf.serverToken,
		TargetAddr:          *hf.target,
		StreamTargetAddr:    *hf.streamTarget,
		DisableAutoStreamer:     *hf.noAutoStreamer,
		Headless:                *hf.headless,
		DefaultLoginUser:        strings.TrimSpace(*hf.loginUser),
		DisableOverlayDiscovery: *hf.disableOverlay,
		BindIP:                  *hf.bind,
		UseUPnP:             *hf.upnp,
		StateDir:            resolvedStateDir,
		AllowClients:        parseAllowClients(*hf.allowClient),
		StrictMTLS:          *hf.strictMTLS,
		AutoPinClients:      *hf.autoPin,
		DelayedAutoStart:    *delayed,
		StartNow:            *startNow,
		UserAgentOnly:       *userAgentOnly,
	}

	info, err := tunnel.InstallService(opts)
	if err != nil {
		log.Fatalf("安装后台服务失败: %v", err)
	}

	fmt.Printf("✅ 已安装后台服务: %s (%s)\n", info.Name, info.State)
	fmt.Printf("   启动类型: %s\n", info.StartType)
	fmt.Printf("   状态目录: %s\n", resolvedStateDir)
	fmt.Printf("   服务日志: %s\n", info.LogPath)

	idPath := filepath.Join(resolvedStateDir, "host_identity.json")
	if *startNow {
		for i := 0; i < 15; i++ {
			if _, stErr := os.Stat(idPath); stErr == nil {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	if _, stErr := os.Stat(idPath); stErr == nil {
		if id, idErr := tunnel.LoadOrCreateIdentity(idPath, "ldq-rdp-host-"+*hf.room); idErr == nil {
			fmt.Printf("   主机指纹: %s\n", id.Fingerprint)
		}
	}
	fmt.Println("   常用命令: ldq-remote-service service status | logs | restart | stop | uninstall")
}

func printServiceStatus(info tunnel.ServiceStatusInfo) {
	fmt.Printf("服务名称: %s\n", info.Name)
	fmt.Printf("安装状态: %v\n", info.Installed)
	fmt.Printf("当前状态: %s\n", info.State)
	if info.StartType != "" {
		fmt.Printf("启动方式: %s\n", info.StartType)
	}
	if info.BinaryPath != "" {
		fmt.Printf("启动命令: %s\n", info.BinaryPath)
	}
	if info.LogPath != "" {
		fmt.Printf("日志文件: %s\n", info.LogPath)
	}
}

func formatServiceUsageForOS(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin":
		return `LDQ macOS 后台服务管理 (LaunchDaemon / LaunchAgent，支持开机未登录可控与锁屏串流)

用法:
  自动初始化默认配置并安装服务 (随机密钥 + 免费 P2P 节点，系统级需 sudo):
    sudo ldq-remote-service service bootstrap-default

  安装并立即启动服务 (参数与 host 命令完全一致):
    sudo ldq-remote-service service install -server 203.0.113.10:34880 -room mac-host -token <房间密钥> -allow-client <主控端SHA256指纹> -strict-mtls

  管理命令:
    ldq-remote-service service status          查看服务运行状态与启动命令行
    ldq-remote-service service logs [-n 80]    查看最近服务运行日志
    ldq-remote-service service start           启动服务
    ldq-remote-service service stop            停止服务
    ldq-remote-service service restart         重启服务
    ldq-remote-service service uninstall       停止并卸载服务`
	case "windows":
		return `LDQ Windows 服务管理 (SYSTEM 会话托管，支持开机自启、锁屏界面串流与 UAC 控制)

用法 (需以管理员身份运行 PowerShell):
  自动初始化默认配置并安装服务 (随机密钥 + 免费 P2P 节点):
    ldq-remote-service.exe service bootstrap-default

  安装并立即启动服务 (参数与 host 命令完全一致):
    ldq-remote-service.exe service install -server 203.0.113.10:34880 -room win-pc -token <房间密钥> -allow-client <主控端SHA256指纹> -strict-mtls

  管理命令:
    ldq-remote-service.exe service status          查看服务运行状态与启动命令行
    ldq-remote-service.exe service logs [-n 80]    查看最近服务运行日志
    ldq-remote-service.exe service start           启动服务
    ldq-remote-service.exe service stop            停止服务
    ldq-remote-service.exe service restart         重启服务
    ldq-remote-service.exe service uninstall       停止并卸载服务`
	case "linux":
		return `LDQ Linux 后台服务管理 (systemd / 无桌面服务器与桌面端通用)

用法:
  自动初始化无桌面仅被控配置并安装服务 (随机密钥 + 免费 P2P 节点，系统级需 sudo):
    sudo ldq-remote-service service bootstrap-default -headless

  仅初始化配置文件不注册 systemd（适合 OpenRC / SysVinit / OpenWrt / Docker）:
    sudo ldq-remote-service service init-config -headless

  手动指定节点安装并启动服务:
    sudo ldq-remote-service service install -headless -server 203.0.113.10:34880 -server-token <服务端密钥>

  管理命令:
    ldq-remote-service status                  查看实时状态、房间、指纹与活跃终端
    ldq-remote-service pair                    生成终端二维码与配对码等待绑定
    ldq-remote-service clients                 查看与管理已授权主控设备权限
    ldq-remote-service relay                   查看或热切换信令/中继节点
    ldq-remote-service service status|logs|start|stop|restart|uninstall`
	default:
		return `LDQ 后台服务管理

管理命令:
  ldq-remote-service service bootstrap-default 初始化默认配置并安装服务
  ldq-remote-service service status            查看服务运行状态
  ldq-remote-service service logs [-n 80]      查看最近服务运行日志
  ldq-remote-service service start             启动服务
  ldq-remote-service service stop              停止服务
  ldq-remote-service service restart           重启服务
  ldq-remote-service service uninstall         停止并卸载服务`
	}
}

func printServiceUsage() {
	fmt.Println(formatServiceUsageForOS(runtime.GOOS))
}

func runSessionAgent(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("session-agent", flag.ExitOnError)
	stateDir := fs.String("state-dir", "", "系统状态目录")
	sessionType := fs.String("session-type", "", "会话类型 (LoginWindow | Aqua)")
	_ = fs.Parse(args)
	if err := tunnel.RunDarwinSessionAgentWithType(ctx, strings.TrimSpace(*stateDir), strings.TrimSpace(*sessionType)); err != nil {
		log.Fatalf("macOS 会话代理退出失败: %v", err)
	}
}

func runDesktopLaunch(args []string) {
	minimized := false
	for _, a := range args {
		if strings.TrimSpace(a) == "-minimized" || strings.TrimSpace(a) == "--minimized" {
			minimized = true
			break
		}
	}
	if info, qErr := tunnel.QueryServiceStatus(); qErr == nil && info.Installed && (strings.Contains(info.State, "Running") || strings.Contains(info.State, "运行中")) {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			resp, pipeErr := tunnel.CallControlPipe(ctx, tunnel.ControlPipeName, tunnel.PipeRequest{
				Action:     tunnel.PipeActionLaunchDesktopTray,
				ShowWindow: !minimized,
			})
			cancel()
			if pipeErr == nil && resp.OK {
				return
			}
			if tunnel.IsAccessDeniedError(pipeErr) {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	if err := tunnel.LaunchDesktopDetached(args); err != nil {
		log.Fatalf("启动桌面控制台失败: %v", err)
	}
}

func runApplyPortableUpdate(args []string) {
	fs := flag.NewFlagSet("apply-portable-update", flag.ExitOnError)
	staging := fs.String("staging", "", "解压后的新版本文件目录")
	appDir := fs.String("app", "", "目标便携版程序目录")
	waitPID := fs.Int("wait-pid", 0, "等待退出的父进程 PID")
	minimized := fs.Bool("minimized", false, "更新完成后最小化到系统托盘启动")
	logPath := fs.String("log", "", "可选日志文件路径")
	_ = fs.Parse(args)

	if err := winupdate.ApplyPortableUpdate(winupdate.PortableUpdateConfig{
		StagingDir: *staging,
		AppDir:     *appDir,
		WaitPID:    *waitPID,
		Minimized:  *minimized,
		LogPath:    *logPath,
	}); err != nil {
		log.Fatalf("便携版更新失败: %v", err)
	}
}

func runVddCmd(args []string) {
	if len(args) == 0 {
		printVddUsage()
		os.Exit(2)
	}
	switch args[0] {
	case "install":
		vddFs := flag.NewFlagSet("vdd install", flag.ExitOnError)
		ifMissing := vddFs.Bool("if-missing", false, "仅在未安装虚拟显示驱动时执行安装")
		_ = vddFs.Parse(args[1:])
		if *ifMissing {
			if installed, detail := tunnel.QueryVDDStatus(); installed {
				fmt.Printf("✅ 检测到虚拟显示驱动已就绪: %s\n", detail)
				return
			}
		}
		if err := tunnel.InstallVDD(); err != nil {
			if tunnel.IsVddRebootRequiredError(err) {
				fmt.Printf("⏳ %v\n", err)
				os.Exit(tunnel.VddExitRebootRequired)
			}
			log.Fatalf("安装虚拟显示驱动失败: %v", err)
		}
		_, detail := tunnel.QueryVDDStatus()
		fmt.Printf("✅ 已安装虚拟显示驱动: %s\n", detail)
	case "uninstall", "remove":
		if err := tunnel.UninstallVDD(); err != nil {
			log.Fatalf("卸载虚拟显示驱动失败: %v", err)
		}
		fmt.Println("✅ 已卸载虚拟显示驱动并恢复显示器")
	case "status":
		installed, detail := tunnel.QueryVDDStatus()
		fmt.Printf("虚拟显示驱动已安装: %v\n状态详情: %s\n", installed, detail)
	case "restore":
		if err := tunnel.RestorePhysicalDisplaysViaStreamer(); err != nil {
			log.Fatalf("恢复显示器失败: %v", err)
		}
		fmt.Println("✅ 已尝试恢复物理显示器拓扑")
	default:
		printVddUsage()
		os.Exit(2)
	}
}

func printVddUsage() {
	fmt.Println(`LDQ 虚拟显示驱动 & 隐私屏管理 (支持 x64 ParsecVDA / ARM64 MttVDD)

用法 (需以管理员身份运行 PowerShell):
  ldq-remote-service vdd install     安装并配置虚拟屏驱动 (含标准分辨率预设)
  ldq-remote-service vdd status      查看虚拟屏驱动状态
  ldq-remote-service vdd restore     应急恢复被隐私屏关闭的物理显示器
  ldq-remote-service vdd uninstall   卸载虚拟屏驱动`)
}

func runClient(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("client", flag.ExitOnError)
	server := fs.String("server", "", "公网服务器 IP:Port")
	room := fs.String("room", "win-pc", "主机房间标识")
	token := fs.String("token", "", "房间密钥")
	serverToken := fs.String("server-token", "", "可选服务端信令 HMAC 密钥")
	mode := fs.String("mode", "p2p", "传输模式: p2p 或 relay")
	fallback := fs.Bool("fallback", true, "P2P 失败后自动回退服务器中继")
	listen := fs.String("listen", "127.0.0.1:13389", "本地 TCP 映射监听地址")
	stateDir := fs.String("state-dir", "", "客户端证书目录")
	peerFP := fs.String("peer-fp", "", "可选锁定电脑端 SHA-256 证书指纹")
	_ = fs.Parse(args)

	if *server == "" {
		fmt.Fprintln(os.Stderr, "错误: -server 为必填参数")
		fs.Usage()
		os.Exit(2)
	}

	dir := *stateDir
	if dir == "" {
		dir = tunnel.DefaultStateDir()
	}
	if id, err := tunnel.LoadOrCreateIdentity(filepath.Join(dir, "client_identity.json"), "ldq-rdp-client"); err == nil {
		log.Printf("[client] 本机设备证书指纹 (SHA-256): %s", id.Fingerprint)
	}

	sess, err := tunnel.StartClient(ctx, tunnel.ClientConfig{
		ServerAddr:         *server,
		Room:               *room,
		Token:              *token,
		ServerToken:        *serverToken,
		Mode:               *mode,
		AllowRelayFallback: *fallback,
		ListenAddr:         *listen,
		IdentityDir:        dir,
		PeerFingerprint:    *peerFP,
	})
	if err != nil {
		log.Fatalf("建立隧道失败: %v", err)
	}
	defer sess.Close()

	st := sess.Status()
	log.Printf("[client] 隧道已就绪: 模式=%s 远端=%s 对端证书=%s 本地RDP入口=127.0.0.1:%d",
		st.ModeLabel, st.RemoteAddr, tunnel.ShortFingerprint(st.PeerFingerprint), st.LocalPort)

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cur := sess.Status()
			log.Printf("[client] 状态=%v 模式=%s RTT=%.1fms 抖动=%.1fms 丢包=%.2f%%",
				cur.Connected, cur.ModeLabel, cur.RttMs, cur.JitterMs, cur.LossPercent)
		}
	}
}

func formatMainUsageForOS(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin":
		return `LDQ REMOTE 中继 QUIC 隧道与远程服务

用法:
  1. 公网服务器启动信令与透明中继 (放行 UDP 34880):
     ldq-tunnel server -listen 0.0.0.0:34880 -token <服务端密钥>
     # 仅协助 P2P 打洞与信令/配对/副屏（高并发扩容参数示例）:
     ldq-tunnel server -listen 0.0.0.0:34880 -token <服务端密钥> -p2p-only -max-rooms 8192 -max-replay-cache 524288

  2. macOS 被控端启动 (默认自动绕过 TUN + UPnP + 双向 mTLS):
     ldq-remote-service host -server 203.0.113.10:34880 -room mac-host -token <房间密钥>
     # 严格白名单模式 (仅放行指定主控端证书指纹):
     ldq-remote-service host -server 203.0.113.10:34880 -room mac-host -token <房间密钥> -allow-client <主控端SHA256指纹> -strict-mtls

  3. macOS 后台服务模式 (推荐: 开机未登录可控 + 锁屏界面串流，安装系统级服务需 sudo):
     sudo ldq-remote-service service install -server 203.0.113.10:34880 -room mac-host -token <房间密钥> -allow-client <主控端SHA256指纹> -strict-mtls
     ldq-remote-service service status | logs | restart | stop | uninstall

  4. 桌面客户端命令行调试:
     ldq-remote-service client -server 203.0.113.10:34880 -room mac-host -token <房间密钥> -mode p2p`
	case "windows":
		return `LDQ REMOTE 中继 QUIC 隧道与远程服务

用法:
  1. 公网服务器启动信令与透明中继 (放行 UDP 34880):
     ldq-tunnel server -listen 0.0.0.0:34880 -token <服务端密钥>
     # 仅协助 P2P 打洞与信令/配对/副屏（高并发扩容参数示例）:
     ldq-tunnel server -listen 0.0.0.0:34880 -token <服务端密钥> -p2p-only -max-rooms 8192 -max-replay-cache 524288

  2. Windows 被控端启动 (默认自动绕过 TUN + UPnP + 双向 mTLS):
     ldq-remote-service.exe host -server 203.0.113.10:34880 -room win-pc -token <房间密钥>
     # 严格白名单模式 (仅放行指定主控端证书指纹):
     ldq-remote-service.exe host -server 203.0.113.10:34880 -room win-pc -token <房间密钥> -allow-client <主控端SHA256指纹> -strict-mtls

  3. Windows 后台 SYSTEM 服务模式 (推荐: 开机自启 + 锁屏界面串流与 UAC 控制，需管理员 PowerShell):
     ldq-remote-service.exe service install -server 203.0.113.10:34880 -room win-pc -token <房间密钥> -allow-client <主控端SHA256指纹> -strict-mtls
     ldq-remote-service.exe service status | logs | restart | stop | uninstall

  4. 桌面客户端命令行调试:
     ldq-remote-service.exe client -server 203.0.113.10:34880 -room win-pc -token <房间密钥> -mode p2p`
	default:
		return `LDQ REMOTE 中继 QUIC 隧道与远程服务

用法:
  1. 公网服务器启动信令与透明中继 (放行 UDP 34880):
     ldq-tunnel server -listen 0.0.0.0:34880 -token <服务端密钥>
     # 仅协助 P2P 打洞与信令/配对/副屏（高并发扩容参数示例）:
     ldq-tunnel server -listen 0.0.0.0:34880 -token <服务端密钥> -p2p-only -max-rooms 8192 -max-replay-cache 524288

  2. 被控端启动 (默认自动绕过 TUN + UPnP + 双向 mTLS；无桌面服务器可加 -headless):
     ldq-remote-service host -headless -server 203.0.113.10:34880 -room my-server -token <房间密钥>

  3. 后台服务与无桌面运维命令:
     ldq-remote-service service bootstrap-default -headless   初始化配置并注册开机自启服务
     ldq-remote-service status                                查看实时运行状态与主机指纹
     ldq-remote-service pair                                  生成配对码与终端二维码
     ldq-remote-service clients                               管理已授权设备及终端/文件/端口权限
     ldq-remote-service peers                                 管理可连接的远端设备
     ldq-remote-service term [peer]                           打开本机或远端设备的多标签持久化终端
     ldq-remote-service forward                               管理前台或后台持久化 TCP 端口映射
     ldq-remote-service mount [peer] [mountpoint]             通过纯 Go FUSE 挂载远端设备文件系统
     ldq-remote-service relay                                 管理信令/中继节点

  4. 桌面客户端命令行调试:
     ldq-remote-service client -server 203.0.113.10:34880 -room my-host -token <房间密钥> -mode p2p`
	}
}

func printUsage() {
	fmt.Println(formatMainUsageForOS(runtime.GOOS))
}
