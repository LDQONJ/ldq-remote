package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

// multiStringFlag accumulates repeated flag values (e.g. multiple -L or -R flags).
type multiStringFlag []string

func (m *multiStringFlag) String() string {
	return strings.Join(*m, ",")
}

func (m *multiStringFlag) Set(val string) error {
	clean := strings.TrimSpace(val)
	if clean != "" {
		*m = append(*m, clean)
	}
	return nil
}

// reorderFlagsBeforePositionals allows placing flags after positional arguments
// (e.g. `term HUAWEI --shell pwsh` or `forward run HUAWEI -L 8080:80`) while still
// using Go's standard flag.FlagSet.
func reorderFlagsBeforePositionals(args []string, valueFlags map[string]bool) []string {
	var flags []string
	var positionals []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags = append(flags, arg)
			if !strings.Contains(arg, "=") {
				name := strings.TrimLeft(arg, "-")
				if valueFlags[name] && i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	return append(flags, positionals...)
}

func formatBytesShort(n uint64) string {
	const (
		kb = 1024.0
		mb = kb * 1024.0
		gb = mb * 1024.0
	)
	f := float64(n)
	switch {
	case f >= gb:
		return fmt.Sprintf("%.1fGB", f/gb)
	case f >= mb:
		return fmt.Sprintf("%.1fMB", f/mb)
	case f >= kb:
		return fmt.Sprintf("%.1fKB", f/kb)
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func formatHostOSLabel(hostOS string, headless bool) string {
	norm := tunnel.NormalizeHostOS(hostOS)
	if norm == "" {
		norm = "-"
	}
	if headless {
		if norm == "-" {
			return "linux(无桌面)"
		}
		return norm + "(无桌面)"
	}
	return norm
}

func formatRouteLabelShort(route string) string {
	switch strings.ToLower(strings.TrimSpace(route)) {
	case "lan", "lan-v4", "lan-v6":
		return "LAN"
	case "overlay", "overlay-v4", "overlay-v6":
		return "vLAN"
	case "p2p", "p2p-v4", "p2p-v6":
		return "P2P"
	case "relay", "relay-v4", "relay-v6":
		return "中继"
	case "direct":
		return "直连"
	default:
		return strings.TrimSpace(route)
	}
}

// quoteShellArg wraps s in POSIX double quotes if it contains whitespace or shell metacharacters,
// keeping UTF-8 names legible while making copy-pasted CLI hints safe to execute directly.
func quoteShellArg(s string) string {
	if s == "" {
		return `""`
	}
	needsQuote := false
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune("\"'\\$`()&;|<>?*[]{}!~#", r) {
			needsQuote = true
			break
		}
	}
	if !needsQuote {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\', '"', '$', '`':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func formatRuleEndpoint(r tunnel.PortForwardRule) string {
	if r.Direction == tunnel.PortForwardReverse {
		return fmt.Sprintf("远端 :%d -> 本机 %s:%d", r.RemotePort, r.LocalHost, r.LocalPort)
	}
	return fmt.Sprintf("本机 :%d -> 远端 %s:%d", r.LocalPort, r.RemoteHost, r.RemotePort)
}

func resolveControllerStateDir() (string, bool, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	st, writable, err := callServiceStatusAnyPipe(ctx, 0)
	cancel()
	if err == nil && strings.TrimSpace(st.StateDir) != "" {
		return st.StateDir, st.Config.DisableOverlayDiscovery, writable
	}
	dir, _ := tunnel.ResolveServiceStateDir("")
	var disableOverlay bool
	if cfg, cErr := tunnel.LoadServiceConfig(tunnel.ServiceConfigPath(dir)); cErr == nil {
		disableOverlay = cfg.DisableOverlayDiscovery
	}
	return dir, disableOverlay, false
}

func loadFullHeadlessPeerForDial(ctx context.Context, selector string) (tunnel.HeadlessPeerProfile, string, bool, error) {
	// Prefer fetching from the running daemon via the root control pipe so stateDir is authoritative.
	qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	st, writable, stErr := callServiceStatusAnyPipe(qCtx, 0)
	cancel()
	if stErr == nil && writable {
		cCtx, cCancel := context.WithTimeout(ctx, 4*time.Second)
		resp, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action:       tunnel.PipeActionHeadlessPeerCreds,
			PeerSelector: selector,
		})
		cCancel()
		if err != nil {
			return tunnel.HeadlessPeerProfile{}, "", false, err
		}
		if resp.HeadlessPeer == nil {
			return tunnel.HeadlessPeerProfile{}, "", false, errors.New("服务未返回目标设备凭据")
		}
		return *resp.HeadlessPeer, st.StateDir, st.Config.DisableOverlayDiscovery, nil
	}

	// Fallback: direct local read when service is stopped (requires read access to stateDir).
	stateDir, disableOverlay, _ := resolveControllerStateDir()
	peers, err := tunnel.LoadHeadlessPeers(stateDir)
	if err != nil {
		return tunnel.HeadlessPeerProfile{}, "", false, fmt.Errorf("无法读取远端设备档案（必要时请使用 sudo）: %w", err)
	}
	peer, _, err := tunnel.ResolveHeadlessPeer(peers, selector)
	if err != nil {
		return tunnel.HeadlessPeerProfile{}, "", false, err
	}
	return peer, stateDir, disableOverlay, nil
}

func callHeadlessReadPipe(ctx context.Context, req tunnel.PipeRequest) (tunnel.PipeResponse, error) {
	if resp, err := tunnel.CallControlPipe(ctx, tunnel.ControlPipeName, req); err == nil && resp.OK {
		return resp, nil
	}
	resp, err := tunnel.CallControlPipe(ctx, tunnel.StatusPipeName, req)
	if err != nil {
		return tunnel.PipeResponse{}, err
	}
	if !resp.OK {
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = "查询后台服务失败"
		}
		return resp, errors.New(msg)
	}
	return resp, nil
}

func printPeersUsage() {
	fmt.Println(`LDQ 远端可连接设备管理（控制端）

用法:
  peers [list] [-no-probe] [-json]                     列出已配对的远端设备与在线状态
  peers show <peer>                                    查看指定远端设备的详细配置
  peers rename <peer> <new-name>                       重命名远端设备
  peers transport <peer> <p2p|relay> [options]         修改连接传输策略
  peers remove <peer>                                  移除远端设备并停止其后台端口映射

说明:
  <peer> 可使用列表序号、设备名称、名称前缀或指纹前缀（如 1、HUAWEI 或 464EED）
  transport 可选参数: -auto-switch=true|false  -punch=auto|gentle|aggressive`)
}

func runPeersCmd(ctx context.Context, args []string) {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	switch sub {
	case "help", "-h", "--help":
		printPeersUsage()
		return
	case "list", "ls":
		fs := flag.NewFlagSet("peers list", flag.ExitOnError)
		noProbe := fs.Bool("no-probe", false, "跳过实时在线探测，仅列出本地档案")
		asJSON := fs.Bool("json", false, "以 JSON 格式输出")
		_ = fs.Parse(rest)

		qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		resp, pipeErr := callHeadlessReadPipe(qCtx, tunnel.PipeRequest{Action: tunnel.PipeActionHeadlessPeersList})
		fwdResp, _ := callHeadlessReadPipe(qCtx, tunnel.PipeRequest{Action: tunnel.PipeActionHeadlessForwardStatus})
		cancel()

		var summaries []tunnel.HeadlessPeerSummary
		if pipeErr == nil {
			summaries = resp.HeadlessPeers
		} else {
			stateDir, _, _ := resolveControllerStateDir()
			if diskPeers, dErr := tunnel.LoadHeadlessPeers(stateDir); dErr == nil {
				for _, p := range diskPeers {
					summaries = append(summaries, tunnel.RedactHeadlessPeerSummary(p))
				}
			} else {
				log.Fatalf("读取远端设备列表失败: %v", pipeErr)
			}
		}

		fwdByID := make(map[string]tunnel.HeadlessForwardPeerStatus, len(fwdResp.HeadlessForwards))
		for _, f := range fwdResp.HeadlessForwards {
			fwdByID[f.PeerID] = f
		}

		probeByID := make(map[string]tunnel.HostProbeResult)
		probed := false
		if !*noProbe && len(summaries) > 0 {
			stateDir, disableOverlay, _ := resolveControllerStateDir()
			if fullPeers, err := tunnel.LoadHeadlessPeers(stateDir); err == nil && len(fullPeers) > 0 {
				targets := make([]tunnel.HostProbeTarget, 0, len(fullPeers))
				for _, p := range fullPeers {
					targets = append(targets, tunnel.BuildProbeTargetForHeadlessPeer(p, stateDir, disableOverlay))
				}
				pCtx, pCancel := context.WithTimeout(ctx, 3*time.Second)
				results := tunnel.ProbeRemoteHosts(pCtx, targets)
				pCancel()
				for _, r := range results {
					probeByID[r.ProfileID] = r
				}
				probed = true
			}
		}

		if *asJSON {
			type peerJSONRow struct {
				Peer    tunnel.HeadlessPeerSummary        `json:"peer"`
				Probe   *tunnel.HostProbeResult           `json:"probe,omitempty"`
				Forward *tunnel.HeadlessForwardPeerStatus `json:"forward,omitempty"`
			}
			out := make([]peerJSONRow, 0, len(summaries))
			for _, s := range summaries {
				row := peerJSONRow{Peer: s}
				if pr, ok := probeByID[s.ID]; ok {
					cp := pr
					row.Probe = &cp
				}
				if fw, ok := fwdByID[s.ID]; ok {
					cp := fw
					row.Forward = &cp
				}
				out = append(out, row)
			}
			blob, _ := json.MarshalIndent(out, "", "  ")
			fmt.Println(string(blob))
			return
		}

		if len(summaries) == 0 {
			fmt.Println("当前暂无远端可连接设备。")
			fmt.Println("提示: 使用 `ldq-agent pair-join <配对码>` 主动配对，或在对方扫码配对本机时勾选双向控制。")
			return
		}

		rows := make([][]string, 0, len(summaries))
		for i, s := range summaries {
			osLabel := formatHostOSLabel(s.HostOS, s.HostHeadless)
			statusStr := "-"
			routeStr := "P2P"
			if s.TransportMode == "RELAY_ONLY" {
				routeStr = "中继"
			}
			termStr := "-"
			fileStr := "-"

			if pr, ok := probeByID[s.ID]; ok {
				if pr.HostOS != "" || pr.Headless {
					osLabel = formatHostOSLabel(pr.HostOS, pr.Headless || s.HostHeadless)
				}
				if pr.Online {
					statusStr = "在线"
					rLbl := formatRouteLabelShort(pr.ProbeRoute)
					if pr.LatencyMs > 0 && rLbl != "" {
						routeStr = fmt.Sprintf("%dms · %s", pr.LatencyMs, rLbl)
					} else if pr.LatencyMs > 0 {
						routeStr = fmt.Sprintf("%dms", pr.LatencyMs)
					} else if rLbl != "" {
						routeStr = rLbl
					}
					switch {
					case pr.ControlDenied:
						termStr = "已禁用"
						fileStr = "已禁用"
					default:
						if pr.IdleTerminalAllowed {
							termStr = "允许"
						} else {
							termStr = "未开启"
						}
						if pr.IdleAccessDenied {
							fileStr = "未开启"
						} else {
							fileStr = "允许"
						}
					}
				} else {
					statusStr = "离线"
				}
			}

			fwdStr := "-"
			if fw, ok := fwdByID[s.ID]; ok {
				if fw.Running {
					activeCnt := 0
					for _, st := range fw.Statuses {
						if st.Active {
							activeCnt++
						}
					}
					if fw.Connected {
						fwdStr = fmt.Sprintf("运行中(%d条)", activeCnt)
					} else if fw.Connecting {
						fwdStr = "连接中"
					} else {
						fwdStr = "重连中"
					}
				} else if len(fw.Rules) > 0 {
					fwdStr = fmt.Sprintf("已配置(%d条)", len(fw.Rules))
				}
			} else if len(s.PortForwards) > 0 {
				fwdStr = fmt.Sprintf("已配置(%d条)", len(s.PortForwards))
			}

			rows = append(rows, []string{
				fmt.Sprintf("%d", i+1),
				s.Name,
				osLabel,
				statusStr,
				routeStr,
				termStr,
				fileStr,
				fwdStr,
			})
		}
		fmt.Print(formatAlignedTable(
			[]string{"序号", "设备名称", "系统", "状态", "线路/延迟", "终端", "文件/端口", "后台转发"},
			rows,
		))
		if !*noProbe && !probed {
			fmt.Println("提示: 当前无权读取凭据，跳过在线探测；使用 sudo ldq-agent peers 可查看实时在线状态与权限。")
		}

	case "show", "info":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "用法: peers show <peer>")
			os.Exit(2)
		}
		qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		resp, err := callHeadlessReadPipe(qCtx, tunnel.PipeRequest{Action: tunnel.PipeActionHeadlessPeersList})
		cancel()
		if err != nil {
			log.Fatalf("查询远端设备失败: %v", err)
		}
		tmpProfiles := make([]tunnel.HeadlessPeerProfile, 0, len(resp.HeadlessPeers))
		for _, s := range resp.HeadlessPeers {
			tmpProfiles = append(tmpProfiles, tunnel.HeadlessPeerProfile{
				ID:                  s.ID,
				Name:                s.Name,
				TunnelRoom:          s.TunnelRoom,
				PeerCertFingerprint: s.PeerCertFingerprint,
			})
		}
		_, idx, rErr := tunnel.ResolveHeadlessPeer(tmpProfiles, rest[0])
		if rErr != nil {
			log.Fatalf("%v", rErr)
		}
		s := resp.HeadlessPeers[idx]
		fmt.Printf("设备名称 : %s (%s)\n", s.Name, s.ID)
		fmt.Printf("目标系统 : %s\n", formatHostOSLabel(s.HostOS, s.HostHeadless))
		fmt.Printf("房间标识 : %s\n", s.TunnelRoom)
		fmt.Printf("主机指纹 : %s\n", s.PeerCertFingerprint)
		modeText := "P2P 直连优先"
		if s.TransportMode == "RELAY_ONLY" {
			modeText = "仅中继模式"
		}
		fmt.Printf("传输模式 : %s | 自动切中继=%v | 打洞=%s\n", modeText, s.AutoSwitchRelay, s.PunchStrength)
		displayRelays := buildDisplayRelayRows(s.RelayServers, "")
		if len(displayRelays) > 0 {
			parts := make([]string, 0, len(displayRelays))
			for _, dr := range displayRelays {
				parts = append(parts, formatDisplayRelaySummaryLine(dr))
			}
			fmt.Printf("信令节点 : %s\n", strings.Join(parts, ", "))
		}
		fmt.Printf("端口映射 : %d 条规则 | 开机自启=%v\n", len(s.PortForwards), s.PortForwardAutoStart)
		for i, r := range s.PortForwards {
			dirLbl := "正向"
			if r.Direction == tunnel.PortForwardReverse {
				dirLbl = "反向"
			}
			enLbl := "启用"
			if !r.Enabled {
				enLbl = "停用"
			}
			namePart := ""
			if r.Name != "" {
				namePart = " (" + r.Name + ")"
			}
			fmt.Printf("           %d. [%s][%s] %s%s  id=%s\n", i+1, dirLbl, enLbl, formatRuleEndpoint(r), namePart, r.ID)
		}
		fmt.Printf("远程挂载 : %d 条规则\n", len(s.Mounts))
		for i, m := range s.Mounts {
			perm := "读写"
			if m.ReadOnly {
				perm = "只读"
			}
			auto := "不自启"
			if m.AutoStart && m.Enabled {
				auto = "开机自启"
			}
			remoteShow := m.RemotePath
			if remoteShow == "" {
				remoteShow = "全部"
			}
			fmt.Printf("           %d. [%s][%s] %s -> %s  id=%s\n", i+1, perm, auto, remoteShow, m.MountPoint, m.ID)
		}

	case "rename":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "用法: peers rename <peer> <new-name>")
			os.Exit(2)
		}
		cCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		_, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action: tunnel.PipeActionHeadlessPeerManage,
			HeadlessPeerManage: &tunnel.HeadlessPeerManageRequest{
				Op:       "rename",
				Selector: rest[0],
				NewName:  strings.Join(rest[1:], " "),
			},
		})
		if err != nil {
			log.Fatalf("重命名远端设备失败: %v", err)
		}
		fmt.Printf("✅ 已将远端设备重命名为「%s」\n", strings.Join(rest[1:], " "))

	case "transport":
		reordered := reorderFlagsBeforePositionals(rest, map[string]bool{
			"auto-switch": true,
			"punch":       true,
		})
		fs := flag.NewFlagSet("peers transport", flag.ExitOnError)
		autoSwitch := fs.String("auto-switch", "", "是否允许网络劣化时自动切中继 (true|false)")
		punch := fs.String("punch", "", "打洞策略 (auto|gentle|aggressive)")
		_ = fs.Parse(reordered)
		if fs.NArg() < 2 {
			fmt.Fprintln(os.Stderr, "用法: peers transport <peer> <p2p|relay> [-auto-switch=true|false] [-punch=auto|gentle|aggressive]")
			os.Exit(2)
		}
		selector := fs.Arg(0)
		modeRaw := strings.ToLower(strings.TrimSpace(fs.Arg(1)))
		var transportMode string
		switch modeRaw {
		case "p2p", "p2p_first":
			transportMode = "P2P_FIRST"
		case "relay", "relay_only":
			transportMode = "RELAY_ONLY"
		default:
			log.Fatalf("无效传输模式 %q（请使用 p2p 或 relay）", fs.Arg(1))
		}
		req := &tunnel.HeadlessPeerManageRequest{
			Op:            "set_transport",
			Selector:      selector,
			TransportMode: transportMode,
		}
		if strings.TrimSpace(*autoSwitch) != "" {
			val, err := parseOnOffBool(*autoSwitch)
			if err != nil {
				log.Fatalf("无效 -auto-switch 参数: %v", err)
			}
			req.AutoSwitchRelay = &val
		}
		if strings.TrimSpace(*punch) != "" {
			switch strings.ToLower(strings.TrimSpace(*punch)) {
			case "auto", "gentle", "aggressive":
				req.PunchStrength = strings.ToLower(strings.TrimSpace(*punch))
			default:
				log.Fatalf("无效 -punch 参数 %q（请使用 auto / gentle / aggressive）", *punch)
			}
		}
		cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if _, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action:             tunnel.PipeActionHeadlessPeerManage,
			HeadlessPeerManage: req,
		}); err != nil {
			log.Fatalf("更新传输策略失败: %v", err)
		}
		fmt.Printf("✅ 已更新远端设备「%s」的传输模式为 %s\n", selector, transportMode)

	case "remove", "rm", "del", "unpair":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "用法: peers remove <peer>")
			os.Exit(2)
		}
		cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if _, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action: tunnel.PipeActionHeadlessPeerManage,
			HeadlessPeerManage: &tunnel.HeadlessPeerManageRequest{
				Op:       "remove",
				Selector: rest[0],
			},
		}); err != nil {
			log.Fatalf("移除远端设备失败: %v", err)
		}
		fmt.Printf("✅ 已移除远端设备「%s」\n", rest[0])

	default:
		fmt.Fprintf(os.Stderr, "未知 peers 子命令: %s\n\n", sub)
		printPeersUsage()
		os.Exit(2)
	}
}

func printForwardUsage() {
	fmt.Println(`LDQ TCP 端口映射管理（控制端）

用法:
  forward [list|status] [peer] [-json]                 查看端口映射规则与实时运行状态
  forward run <peer> -L <spec> [-R <spec>] [options]   前台临时运行端口映射（Ctrl+C 停止）
  forward add <peer> -L <spec> | -R <spec> [options]   添加持久化端口映射规则
  forward remove <peer> <rule>                         删除指定规则（支持序号或规则 ID）
  forward enable <peer> <rule>                         启用指定规则
  forward disable <peer> <rule>                        停用指定规则
  forward start <peer>                                 启动后台持久化端口映射（随服务开机自启）
  forward stop <peer | -all>                           停止后台端口映射并关闭自启

映射格式:
  -L <localPort>:[remoteHost:]<remotePort>             正向：监听本机端口 -> 转发到远端目标
  -R <remotePort>:[localHost:]<localPort>              反向：监听远端端口 -> 转发到本机目标
  （省略目标主机默认 127.0.0.1，示例: -L 8080:80、-L 5432:10.0.0.2:5432、-R 9000:3000）

可选参数:
  add: -name <备注>  -disabled  -start（添加后立即后台启动）
  run: -mode <p2p|relay>（覆盖传输模式）`)
}

func printForwardStatusTable(items []tunnel.HeadlessForwardPeerStatus, filterPeer string) {
	cleanFilter := strings.TrimSpace(filterPeer)
	var filtered []tunnel.HeadlessForwardPeerStatus
	for _, it := range items {
		if cleanFilter != "" {
			if !strings.EqualFold(it.PeerName, cleanFilter) &&
				!strings.EqualFold(it.PeerID, cleanFilter) &&
				!strings.HasPrefix(strings.ToLower(it.PeerName), strings.ToLower(cleanFilter)) {
				continue
			}
		}
		filtered = append(filtered, it)
	}
	if len(filtered) == 0 {
		fmt.Println("当前暂无已配置的端口映射规则。")
		fmt.Println("示例: ldq-agent forward add <设备名> -L 8080:80 -start")
		fmt.Println("      ldq-agent forward run <设备名> -L 8080:80")
		return
	}

	for idx, it := range filtered {
		if idx > 0 {
			fmt.Println()
		}
		stateLbl := "已停止"
		if it.Running {
			if it.Connected {
				routePart := it.ModeLabel
				if routePart == "" {
					routePart = formatRouteLabelShort(it.ActiveRoute)
				}
				if it.RttMs > 0 {
					stateLbl = fmt.Sprintf("运行中 (%s, %.0fms)", routePart, it.RttMs)
				} else if routePart != "" {
					stateLbl = fmt.Sprintf("运行中 (%s)", routePart)
				} else {
					stateLbl = "运行中"
				}
			} else if it.Connecting {
				stateLbl = "正在连接..."
			} else if it.Error != "" {
				stateLbl = "重连中: " + it.Error
			} else {
				stateLbl = "重连中..."
			}
		}
		autoLbl := "否"
		if it.AutoStart {
			autoLbl = "是"
		}
		fmt.Printf("设备: %s (%s) | 隧道状态: %s | 开机自启: %s\n",
			it.PeerName, it.PeerShortFingerprint, stateLbl, autoLbl)
		if it.ReverseForwardUnsupported {
			fmt.Println("  ⚠️ 提示: 对端版本暂不支持反向端口映射")
		}
		statusByID := make(map[string]tunnel.PortForwardRuleStatus, len(it.Statuses))
		for _, st := range it.Statuses {
			statusByID[st.RuleID] = st
		}
		rows := make([][]string, 0, len(it.Rules))
		for i, r := range it.Rules {
			dirLbl := "正向"
			if r.Direction == tunnel.PortForwardReverse {
				dirLbl = "反向"
			}
			nameLbl := r.Name
			if nameLbl == "" {
				nameLbl = "-"
			}
			runLbl := "停用"
			trafficLbl := "-"
			if r.Enabled {
				if !it.Running {
					runLbl = "待启动"
				} else if st, ok := statusByID[r.ID]; ok {
					switch {
					case st.Error != "":
						runLbl = "异常: " + st.Error
					case st.Active:
						runLbl = fmt.Sprintf("活跃(%d连接)", st.ActiveConns)
						trafficLbl = fmt.Sprintf("↑%s ↓%s", formatBytesShort(st.BytesTx), formatBytesShort(st.BytesRx))
					default:
						runLbl = "同步中"
					}
				} else {
					runLbl = "同步中"
				}
			}
			rows = append(rows, []string{
				fmt.Sprintf("%d", i+1),
				r.ID,
				dirLbl,
				formatRuleEndpoint(r),
				nameLbl,
				runLbl,
				trafficLbl,
			})
		}
		fmt.Print(formatAlignedTable(
			[]string{"序号", "规则ID", "方向", "映射关系", "备注", "状态", "流量"},
			rows,
		))
	}
}

func runForwardCmd(ctx context.Context, args []string) {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cand := strings.ToLower(strings.TrimSpace(args[0]))
		switch cand {
		case "help", "list", "ls", "status", "add", "remove", "rm", "del", "enable", "disable", "start", "stop", "run":
			sub = cand
			rest = args[1:]
		default:
			// Allow shorthand: `forward <peer> -L 8080:80`
			hasSpecFlag := false
			for _, a := range args[1:] {
				if a == "-L" || a == "-R" || strings.HasPrefix(a, "-L=") || strings.HasPrefix(a, "-R=") {
					hasSpecFlag = true
					break
				}
			}
			if hasSpecFlag {
				sub = "run"
				rest = args
			} else {
				sub = cand
				rest = args[1:]
			}
		}
	}

	switch sub {
	case "help", "-h", "--help":
		printForwardUsage()
		return

	case "list", "ls", "status":
		reordered := reorderFlagsBeforePositionals(rest, nil)
		fs := flag.NewFlagSet("forward list", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "以 JSON 格式输出")
		_ = fs.Parse(reordered)
		filterPeer := ""
		if fs.NArg() > 0 {
			filterPeer = fs.Arg(0)
		}
		qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		resp, err := callHeadlessReadPipe(qCtx, tunnel.PipeRequest{Action: tunnel.PipeActionHeadlessForwardStatus})
		cancel()
		if err != nil {
			log.Fatalf("查询端口映射状态失败: %v", err)
		}
		if *asJSON {
			blob, _ := json.MarshalIndent(resp.HeadlessForwards, "", "  ")
			fmt.Println(string(blob))
			return
		}
		printForwardStatusTable(resp.HeadlessForwards, filterPeer)

	case "add":
		reordered := reorderFlagsBeforePositionals(rest, map[string]bool{
			"L":    true,
			"R":    true,
			"name": true,
		})
		fs := flag.NewFlagSet("forward add", flag.ExitOnError)
		var lSpecs multiStringFlag
		var rSpecs multiStringFlag
		name := fs.String("name", "", "规则备注名称")
		disabled := fs.Bool("disabled", false, "以停用状态添加规则")
		startNow := fs.Bool("start", false, "添加后立即启动后台持久化映射")
		fs.Var(&lSpecs, "L", "正向映射 localPort:[remoteHost:]remotePort")
		fs.Var(&rSpecs, "R", "反向映射 remotePort:[localHost:]localPort")
		_ = fs.Parse(reordered)

		if fs.NArg() < 1 || (len(lSpecs) == 0 && len(rSpecs) == 0) {
			fmt.Fprintln(os.Stderr, "用法: forward add <peer> -L <localPort:[host:]remotePort> | -R <remotePort:[host:]localPort> [-name <备注>] [-start]")
			os.Exit(2)
		}
		peerSel := fs.Arg(0)
		var newRules []tunnel.PortForwardRule
		for _, sp := range lSpecs {
			r, err := tunnel.ParsePortForwardSpec(tunnel.PortForwardForward, sp)
			if err != nil {
				log.Fatalf("解析 -L %q 失败: %v", sp, err)
			}
			r.Name = strings.TrimSpace(*name)
			r.Enabled = !*disabled
			newRules = append(newRules, r)
		}
		for _, sp := range rSpecs {
			r, err := tunnel.ParsePortForwardSpec(tunnel.PortForwardReverse, sp)
			if err != nil {
				log.Fatalf("解析 -R %q 失败: %v", sp, err)
			}
			r.Name = strings.TrimSpace(*name)
			r.Enabled = !*disabled
			newRules = append(newRules, r)
		}

		var lastStatuses []tunnel.HeadlessForwardPeerStatus
		for i, r := range newRules {
			rCopy := r
			cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			resp, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
				Action: tunnel.PipeActionHeadlessForwardOp,
				HeadlessForwardOp: &tunnel.HeadlessForwardOpRequest{
					Op:           "add",
					PeerSelector: peerSel,
					Rule:         &rCopy,
					StartNow:     *startNow && i == len(newRules)-1,
				},
			})
			cancel()
			if err != nil {
				log.Fatalf("添加端口映射规则失败: %v", err)
			}
			lastStatuses = resp.HeadlessForwards
		}
		fmt.Printf("✅ 已为「%s」添加 %d 条端口映射规则。\n", peerSel, len(newRules))
		if *startNow {
			fmt.Println("🚀 已触发后台持久化端口映射（随服务开机自启）。")
		}
		printForwardStatusTable(lastStatuses, peerSel)

	case "remove", "rm", "del":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "用法: forward remove <peer> <rule-id|index>")
			os.Exit(2)
		}
		cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		resp, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action: tunnel.PipeActionHeadlessForwardOp,
			HeadlessForwardOp: &tunnel.HeadlessForwardOpRequest{
				Op:           "remove",
				PeerSelector: rest[0],
				RuleSelector: rest[1],
			},
		})
		if err != nil {
			log.Fatalf("删除端口映射规则失败: %v", err)
		}
		fmt.Printf("✅ 已删除「%s」的端口映射规则 %s\n", rest[0], rest[1])
		printForwardStatusTable(resp.HeadlessForwards, rest[0])

	case "enable", "disable":
		if len(rest) < 2 {
			fmt.Fprintf(os.Stderr, "用法: forward %s <peer> <rule-id|index>\n", sub)
			os.Exit(2)
		}
		cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		resp, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action: tunnel.PipeActionHeadlessForwardOp,
			HeadlessForwardOp: &tunnel.HeadlessForwardOpRequest{
				Op:           sub,
				PeerSelector: rest[0],
				RuleSelector: rest[1],
			},
		})
		if err != nil {
			log.Fatalf("更新规则状态失败: %v", err)
		}
		fmt.Printf("✅ 已更新「%s」的规则 %s 为 %s\n", rest[0], rest[1], map[string]string{"enable": "启用", "disable": "停用"}[sub])
		printForwardStatusTable(resp.HeadlessForwards, rest[0])

	case "start":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "用法: forward start <peer>")
			os.Exit(2)
		}
		cCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		resp, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action: tunnel.PipeActionHeadlessForwardOp,
			HeadlessForwardOp: &tunnel.HeadlessForwardOpRequest{
				Op:           "start",
				PeerSelector: rest[0],
			},
		})
		if err != nil {
			log.Fatalf("启动后台端口映射失败: %v", err)
		}
		fmt.Printf("✅ 已启动「%s」的后台持久化端口映射（随服务开机自启）。\n", rest[0])
		printForwardStatusTable(resp.HeadlessForwards, rest[0])

	case "stop":
		reordered := reorderFlagsBeforePositionals(rest, nil)
		fs := flag.NewFlagSet("forward stop", flag.ExitOnError)
		stopAll := fs.Bool("all", false, "停止所有设备的后台端口映射")
		_ = fs.Parse(reordered)
		if !*stopAll && fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "用法: forward stop <peer | -all>")
			os.Exit(2)
		}
		opReq := &tunnel.HeadlessForwardOpRequest{Op: "stop"}
		if *stopAll {
			opReq.Op = "stop_all"
		} else {
			opReq.PeerSelector = fs.Arg(0)
		}
		cCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action:            tunnel.PipeActionHeadlessForwardOp,
			HeadlessForwardOp: opReq,
		}); err != nil {
			log.Fatalf("停止后台端口映射失败: %v", err)
		}
		if *stopAll {
			fmt.Println("✅ 已停止所有设备的后台端口映射")
		} else {
			fmt.Printf("✅ 已停止「%s」的后台端口映射\n", fs.Arg(0))
		}

	case "run":
		runForwardForeground(ctx, rest)

	default:
		fmt.Fprintf(os.Stderr, "未知 forward 子命令: %s\n\n", sub)
		printForwardUsage()
		os.Exit(2)
	}
}

func runForwardForeground(ctx context.Context, args []string) {
	reordered := reorderFlagsBeforePositionals(args, map[string]bool{
		"L":    true,
		"R":    true,
		"mode": true,
	})
	fs := flag.NewFlagSet("forward run", flag.ExitOnError)
	var lSpecs multiStringFlag
	var rSpecs multiStringFlag
	modeOverride := fs.String("mode", "", "可选覆盖传输模式 (p2p|relay)")
	fs.Var(&lSpecs, "L", "正向映射 localPort:[remoteHost:]remotePort（可重复指定）")
	fs.Var(&rSpecs, "R", "反向映射 remotePort:[localHost:]localPort（可重复指定）")
	_ = fs.Parse(reordered)

	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "用法: forward run <peer> -L <localPort:[host:]remotePort> [-R <remotePort:[host:]localPort>] [-mode p2p|relay]")
		os.Exit(2)
	}
	peerSel := fs.Arg(0)
	peer, stateDir, disableOverlay, err := loadFullHeadlessPeerForDial(ctx, peerSel)
	if err != nil {
		log.Fatalf("加载目标设备失败: %v", err)
	}

	var rules []tunnel.PortForwardRule
	for _, sp := range lSpecs {
		r, pErr := tunnel.ParsePortForwardSpec(tunnel.PortForwardForward, sp)
		if pErr != nil {
			log.Fatalf("解析 -L %q 失败: %v", sp, pErr)
		}
		rules = append(rules, r)
	}
	for _, sp := range rSpecs {
		r, pErr := tunnel.ParsePortForwardSpec(tunnel.PortForwardReverse, sp)
		if pErr != nil {
			log.Fatalf("解析 -R %q 失败: %v", sp, pErr)
		}
		rules = append(rules, r)
	}
	if len(rules) == 0 {
		for _, r := range peer.PortForwards {
			if r.Enabled {
				rules = append(rules, r)
			}
		}
	}
	if len(rules) == 0 {
		log.Fatalf("未指定 -L / -R 映射规则，且设备「%s」无已保存的启用规则", peer.Name)
	}
	rules = tunnel.NormalizePortForwardRules(rules)
	if err := tunnel.ValidatePortForwardRules(rules); err != nil {
		log.Fatalf("端口映射规则校验失败: %v", err)
	}

	hub := tunnel.NewPortForwardHub(rules)
	defer hub.Close()
	hub.SetLocalPipeNames(tunnel.ControlPipeName, tunnel.StatusPipeName)

	cfg := tunnel.BuildClientConfigForHeadlessPeer(peer, stateDir, *modeOverride, hub, disableOverlay)
	cfg.MaxTotalTimeout = 25 * time.Second

	fmt.Fprintf(os.Stderr, "⏳ 正在连接「%s」建立端口映射隧道...\n", peer.Name)
	sess, err := tunnel.StartClient(ctx, cfg)
	if err != nil {
		log.Fatalf("建立隧道失败: %v", err)
	}
	defer sess.Close()
	hub.AttachSession(sess)

	st := sess.Status()
	fmt.Fprintf(os.Stderr, "✅ 已连接「%s」(%s", peer.Name, st.ModeLabel)
	if st.RttMs > 0 {
		fmt.Fprintf(os.Stderr, ", %.0fms", st.RttMs)
	}
	fmt.Fprintln(os.Stderr, ")，按 Ctrl+C 停止端口映射:")
	for _, r := range rules {
		dirLbl := "正向"
		if r.Direction == tunnel.PortForwardReverse {
			dirLbl = "反向"
		}
		fmt.Fprintf(os.Stderr, "   [%s] %s\n", dirLbl, formatRuleEndpoint(r))
	}

	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	warnedErrs := make(map[string]string)
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(os.Stderr, "\n已停止前台端口映射。")
			return
		case <-ticker.C:
			cur := sess.Status()
			reason, _ := sess.SessionEnded()
			if !cur.Connected || reason != "" {
				msg := cur.Error
				if msg == "" && reason != "" {
					msg = "对端结束了会话 (" + reason + ")"
				}
				if msg == "" {
					msg = "隧道连接已断开"
				}
				log.Fatalf("端口映射中断: %s", msg)
			}
			statuses := hub.Statuses()
			revUnsup := hub.ReverseForwardUnsupported()
			if revUnsup && warnedErrs["__rev__"] == "" {
				warnedErrs["__rev__"] = "1"
				fmt.Fprintln(os.Stderr, "⚠️ 对端版本暂不支持反向端口映射")
			}
			for _, rs := range statuses {
				if rs.Error != "" && warnedErrs[rs.RuleID] != rs.Error {
					warnedErrs[rs.RuleID] = rs.Error
					fmt.Fprintf(os.Stderr, "⚠️ 规则 %s 异常: %s\n", rs.RuleID, rs.Error)
				}
			}
		}
	}
}
