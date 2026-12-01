package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"time"
)

var appVersion = "v0.1.0"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	switch os.Args[1] {
	case "version", "-v", "--version", "-version":
		fmt.Printf("LDQ P2P Probe %s\n", appVersion)
		return
	case "server":
		runServerCmd(os.Args[2:])
	case "peer":
		runPeerCmd(os.Args[2:])
	case "nat":
		runNatCmd(os.Args[2:])
	default:
		printUsage()
		os.Exit(2)
	}
}

func isLoopbackListenIP(raw string) bool {
	ip := net.ParseIP(strings.TrimSpace(raw))
	return ip != nil && ip.IsLoopback()
}

func runServerCmd(args []string) {
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	listen := fs.String("listen", "0.0.0.0", "监听地址")
	port1 := fs.Int("port", 34780, "主 UDP 信令与中继测速端口")
	port2 := fs.Int("port2", 34781, "辅助 UDP NAT 检测端口 (用于判别 Cone vs Symmetric)")
	token := fs.String("token", "", "鉴权密钥 (公网监听时强烈建议配置)")
	allowOpen := fs.Bool("allow-open", false, "允许无密钥开放探测 (仅限本地调试)")
	_ = fs.Parse(args)

	effToken := strings.TrimSpace(*token)
	if effToken == "" && !*allowOpen && !isLoopbackListenIP(*listen) {
		effToken = NewProbeNonceHex()
		log.Printf("⚠️ 非回环监听且未指定 -token，已自动生成本次探测密钥 (-token): %s", effToken)
	}

	srv, err := StartProbeServer(ServerConfig{
		ListenIP:  *listen,
		Port1:     *port1,
		Port2:     *port2,
		Token:     effToken,
		AllowOpen: *allowOpen,
	})
	if err != nil {
		log.Fatalf("启动服务端失败: %v", err)
	}
	defer srv.Close()
	srv.Run()
}

func runPeerCmd(args []string) {
	fs := flag.NewFlagSet("peer", flag.ExitOnError)
	serverHost := fs.String("server", "", "公网服务器 IP 或域名 (必填)")
	port1 := fs.Int("port", 34780, "服务端主 UDP 端口")
	port2 := fs.Int("port2", 34781, "服务端辅助 NAT 检测端口")
	room := fs.String("room", "rdp-test", "房间名 (两端需一致)")
	role := fs.String("role", "", "本端角色名，如 android 或 windows (必填且两端不同)")
	token := fs.String("token", "", "可选与服务端一致的鉴权密钥")
	bindIP := fs.String("bind", "", "可选绑定物理网卡 IPv4（Windows 下指定如 192.168.1.5 可绕过 FlClash/TUN 虚拟网卡）")
	interval := fs.Duration("interval", 250*time.Millisecond, "打洞发包间隔 (克制频率防公共Wi-Fi封禁)")
	maxProbes := fs.Int("max-probes", 12, "最大打洞探测次数 (到达上限即停，绝不扫端口)")
	pingCount := fs.Int("ping-count", 10, "打洞成功后直连测速包数")
	waitPeer := fs.Duration("wait", 60*time.Second, "等待对端加入超时")
	tryLan := fs.Bool("try-lan", false, "是否额外尝试对端内网 IP (公共Wi-Fi下建议保持 false)")
	useUPnP := fs.Bool("upnp", false, "尝试在路由器开启 UPnP UDP 端口映射 (Windows 家庭宽带下推荐启用)")
	_ = fs.Parse(args)

	if *serverHost == "" || *role == "" {
		fmt.Fprintln(os.Stderr, "错误: -server 和 -role 为必填参数")
		fs.Usage()
		os.Exit(2)
	}

	report, err := RunPeer(PeerConfig{
		ServerHost: *serverHost,
		Port1:      *port1,
		Port2:      *port2,
		Room:       *room,
		Role:       *role,
		Token:      strings.TrimSpace(*token),
		BindIP:     *bindIP,
		Interval:   *interval,
		MaxProbes:  *maxProbes,
		PingCount:  *pingCount,
		WaitPeer:   *waitPeer,
		TryLan:     *tryLan,
		UseUPnP:    *useUPnP,
	})
	if err != nil {
		log.Fatalf("测试失败: %v", err)
	}

	fmt.Println("\n========== P2P 打洞测试结果 ==========")
	fmt.Printf("本端本地端口 : UDP :%d\n", report.LocalPort)
	if report.UPnPExternal != "" {
		fmt.Printf("路由器 UPnP  : %s -> :%d\n", report.UPnPExternal, report.LocalPort)
	}
	fmt.Printf("本端公网映射1: %s\n", report.ObservedPublic1)
	fmt.Printf("本端公网映射2: %s\n", report.ObservedPublic2)
	fmt.Printf("本端 NAT 类型: %s\n", report.NatType)
	fmt.Printf("对端公网映射 : %s (%s)\n", report.PeerPublic, report.PeerNatType)
	if report.RelayAvgRttMs > 0 {
		fmt.Printf("经服务器中继 RTT: %.1f ms\n", report.RelayAvgRttMs)
	}
	if report.P2PSucceeded {
		lossPct := 0.0
		if report.DirectSent > 0 {
			lossPct = float64(report.DirectSent-report.DirectReceived) * 100.0 / float64(report.DirectSent)
		}
		fmt.Printf("结论: ✅ UDP P2P 打洞成功！直连地址=%s\n", report.DirectAddr)
		fmt.Printf("直连 Echo 测试: %d/%d 收包 (丢包 %.1f%%), 延迟 min=%.1f / avg=%.1f / max=%.1f ms\n",
			report.DirectReceived, report.DirectSent, lossPct,
			report.DirectMinRttMs, report.DirectAvgRttMs, report.DirectMaxRttMs)
	} else {
		fmt.Println("结论: ⚠️ UDP P2P 打洞未通（多为对称 NAT 或当前 Wi-Fi 拦截了外部 UDP 回包），建议直接走单条 QUIC/WSS 服务器中继。")
	}
}

func printUsage() {
	fmt.Println(`LDQ P2P 单端口克制型打洞测试工具

用法:
  1. 公网服务器启动信令端 (需放行 UDP 34780, 34781):
     p2p-probe server -port 34780 -port2 34781

  2. Windows 端运行:
     p2p-probe peer -server <服务器IP> -room test1 -role windows

  3. Android 端运行 (adb shell 或 Termux):
     ./p2p-probe peer -server <服务器IP> -room test1 -role android

  4. 多目标 IP 跨网 NAT 深度检测 (同时测自建服务器 + 多个 STUN IP):
     p2p-probe nat -server <服务器IP>`)
}

func runNatCmd(args []string) {
	fs := flag.NewFlagSet("nat", flag.ExitOnError)
	serverHost := fs.String("server", "", "可选自建探测服务器 IP")
	port1 := fs.Int("port", 34780, "服务端主 UDP 端口")
	port2 := fs.Int("port2", 34781, "服务端副 UDP 端口")
	bindIP := fs.String("bind", "", "可选绑定物理网卡 IPv4（Windows 下可绕过 FlClash/TUN）")
	stuns := fs.String("stun", "stun.qq.com:3478,stun.miwifi.com:3478,stun.cloudflare.com:3478", "逗号分隔的公网 STUN 服务器列表")
	_ = fs.Parse(args)

	var list []string
	for _, s := range strings.Split(*stuns, ",") {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			list = append(list, trimmed)
		}
	}
	if err := runMultiIPNatProbe(*serverHost, *port1, *port2, *bindIP, list); err != nil {
		log.Fatalf("NAT 探测失败: %v", err)
	}
}
