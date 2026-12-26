package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/mattn/go-runewidth"
	qrcode "github.com/skip2/go-qrcode"
)

type displayRelayRow struct {
	Name        string
	Addr        string
	IsFreeGroup bool
	P2POnly     bool
	FreeCount   int
}

func buildDisplayRelayRows(entries []tunnel.RelayServerEntry, fallbackServerAddr string) []displayRelayRow {
	if len(entries) == 0 {
		clean := strings.TrimSpace(fallbackServerAddr)
		if clean == "" {
			return nil
		}
		return []displayRelayRow{{Name: "", Addr: clean}}
	}
	freeCount := 0
	freeAllP2POnly := true
	for _, e := range entries {
		if tunnel.IsFreeP2PRelayServerEntry(e) {
			freeCount++
			if !e.P2POnly {
				freeAllP2POnly = false
			}
		}
	}
	out := make([]displayRelayRow, 0, len(entries))
	emittedFree := false
	for _, e := range entries {
		if tunnel.IsFreeP2PRelayServerEntry(e) {
			if !emittedFree {
				emittedFree = true
				out = append(out, displayRelayRow{
					Name:        "LDQ免费P2P节点",
					Addr:        "",
					IsFreeGroup: true,
					P2POnly:     freeAllP2POnly,
					FreeCount:   freeCount,
				})
			}
			continue
		}
		out = append(out, displayRelayRow{
			Name:    strings.TrimSpace(e.Name),
			Addr:    strings.TrimSpace(e.Addr),
			P2POnly: e.P2POnly,
		})
	}
	return out
}

func formatDisplayRelaySummaryLine(r displayRelayRow) string {
	if r.IsFreeGroup {
		if r.P2POnly {
			return "LDQ免费P2P节点 [仅P2P]"
		}
		return "LDQ免费P2P节点"
	}
	tag := ""
	if r.P2POnly {
		tag = " [仅P2P]"
	}
	if r.Name != "" && r.Addr != "" {
		return fmt.Sprintf("%s (%s)%s", r.Name, r.Addr, tag)
	}
	if r.Addr != "" {
		return r.Addr + tag
	}
	return r.Name + tag
}

func redactServiceConfigForDisplay(cfg tunnel.ServiceConfig) tunnel.ServiceConfig {
	out := cfg
	out.Token = ""
	out.ServerToken = ""
	if len(cfg.RelayServers) > 0 {
		rows := buildDisplayRelayRows(cfg.RelayServers, "")
		redacted := make([]tunnel.RelayServerEntry, 0, len(rows))
		customAddrs := make([]string, 0, len(rows))
		hasFree := false
		for _, r := range rows {
			if r.IsFreeGroup {
				hasFree = true
				redacted = append(redacted, tunnel.RelayServerEntry{
					Name:      r.Name,
					PresetKey: "__ldq_free_p2p__",
					P2POnly:   r.P2POnly,
				})
				continue
			}
			redacted = append(redacted, tunnel.RelayServerEntry{
				Name:    r.Name,
				Addr:    r.Addr,
				P2POnly: r.P2POnly,
			})
			if r.Addr != "" {
				customAddrs = append(customAddrs, r.Addr)
			}
		}
		out.RelayServers = redacted
		if hasFree && len(customAddrs) == 0 {
			out.ServerAddr = ""
		} else if hasFree {
			out.ServerAddr = strings.Join(customAddrs, ",")
		}
	}
	return out
}

func padDisplayRight(s string, width int) string {
	w := runewidth.StringWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func formatAlignedTable(headers []string, rows [][]string) string {
	cols := len(headers)
	widths := make([]int, cols)
	for i, h := range headers {
		widths[i] = runewidth.StringWidth(h)
	}
	for _, row := range rows {
		for i := 0; i < cols && i < len(row); i++ {
			if w := runewidth.StringWidth(row[i]); w > widths[i] {
				widths[i] = w
			}
		}
	}
	var b strings.Builder
	writeRow := func(cells []string) {
		for i := 0; i < cols; i++ {
			cell := ""
			if i < len(cells) {
				cell = cells[i]
			}
			if i == cols-1 {
				b.WriteString(cell)
			} else {
				b.WriteString(padDisplayRight(cell, widths[i]))
				b.WriteString("  ")
			}
		}
		b.WriteByte('\n')
	}
	writeRow(headers)
	for _, row := range rows {
		writeRow(row)
	}
	return b.String()
}

func callServiceStatusAnyPipe(ctx context.Context, logLines int) (tunnel.PipeStatusReply, bool, error) {
	req := tunnel.PipeRequest{
		Action:   tunnel.PipeActionGetStatus,
		LogLines: logLines,
	}
	if resp, err := tunnel.CallControlPipe(ctx, tunnel.ControlPipeName, req); err == nil && resp.OK && resp.Status != nil {
		return *resp.Status, true, nil
	}
	resp, err := tunnel.CallControlPipe(ctx, tunnel.StatusPipeName, req)
	if err != nil {
		return tunnel.PipeStatusReply{}, false, err
	}
	if !resp.OK || resp.Status == nil {
		msg := resp.Error
		if msg == "" {
			msg = "服务未返回状态信息"
		}
		return tunnel.PipeStatusReply{}, false, errors.New(msg)
	}
	return *resp.Status, false, nil
}

func callControlPipeChecked(ctx context.Context, req tunnel.PipeRequest) (tunnel.PipeResponse, error) {
	resp, err := tunnel.CallControlPipe(ctx, tunnel.ControlPipeName, req)
	if err != nil {
		return tunnel.PipeResponse{}, fmt.Errorf("无法连接后台服务控制通道（请确认服务已启动，且必要时使用 sudo）: %w", err)
	}
	if !resp.OK {
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = "服务拒绝执行该请求"
		}
		return resp, errors.New(msg)
	}
	return resp, nil
}

func renderTerminalQR(content string, invert bool) (string, error) {
	clean := strings.TrimSpace(content)
	if clean == "" {
		return "", errors.New("empty qr content")
	}
	qr, err := qrcode.New(clean, qrcode.Low)
	if err != nil {
		return "", err
	}
	qr.DisableBorder = false
	// On typical dark terminals, ToSmallString(false) renders a light quiet zone with dark modules
	// so phone cameras recognize it reliably. Passing -invert-qr flips polarity for light terminals.
	return qr.ToSmallString(invert), nil
}

func runStatusCmd(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "以 JSON 格式输出状态")
	_ = fs.Parse(args)

	svcInfo, _ := tunnel.QueryServiceStatus()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	st, writable, pipeErr := callServiceStatusAnyPipe(ctx, 0)
	cancel()

	if *asJSON {
		out := map[string]any{
			"version":       tunnel.AppVersion,
			"service":       svcInfo,
			"pipeReachable": pipeErr == nil,
			"pipeWritable":  writable,
		}
		if pipeErr == nil {
			redacted := st
			redacted.Config = redactServiceConfigForDisplay(st.Config)
			out["status"] = redacted
		} else {
			out["pipeError"] = pipeErr.Error()
		}
		blob, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(blob))
		return
	}

	fmt.Printf("LDQ Remote Service %s (%s/%s)\n", tunnel.AppVersion, runtime.GOOS, runtime.GOARCH)
	fmt.Printf("系统服务 : %s (%s", svcInfo.Name, svcInfo.State)
	if svcInfo.StartType != "" {
		fmt.Printf(", 开机自启: %s", svcInfo.StartType)
	}
	fmt.Println(")")
	if pipeErr != nil {
		fmt.Printf("实时通道 : 未连接 (%v)\n", pipeErr)
		if svcInfo.LogPath != "" {
			fmt.Printf("日志文件 : %s\n", svcInfo.LogPath)
		}
		return
	}

	modeLabel := "桌面完整模式"
	if st.Config.Headless {
		modeLabel = "无桌面模式 (被控 + 控制：远程终端 / 文件传输 / 端口映射 / 远程挂载)"
	}
	fmt.Printf("运行模式 : %s\n", modeLabel)
	fmt.Printf("主机状态 : 运行中=%v | 正在被控=%v\n", st.HostRunning, st.RemoteControlled)
	fmt.Printf("主机名称 : %s\n", st.HostName)
	fmt.Printf("房间标识 : %s\n", st.Config.Room)
	fmt.Printf("主机指纹 : %s\n", st.HostFingerprint)
	fmt.Printf("状态目录 : %s\n", st.StateDir)
	if strings.TrimSpace(st.Config.DefaultLoginUser) != "" {
		fmt.Printf("终端用户 : %s (非提权默认用户)\n", st.Config.DefaultLoginUser)
	}
	displayRelays := buildDisplayRelayRows(st.Config.RelayServers, st.Config.ServerAddr)
	if len(displayRelays) == 1 {
		fmt.Printf("信令节点 : %s\n", formatDisplayRelaySummaryLine(displayRelays[0]))
	} else if len(displayRelays) > 1 {
		fmt.Printf("信令节点 : %d 项\n", len(displayRelays))
		for i, r := range displayRelays {
			fmt.Printf("           %d. %s\n", i+1, formatDisplayRelaySummaryLine(r))
		}
	}
	fmt.Printf("授权设备 : %d 台 | 活跃终端会话: %d 个\n", len(st.AuthorizedClients), len(st.ActiveTerminalSessions))
	if len(st.ActiveTerminalSessions) > 0 {
		for _, ts := range st.ActiveTerminalSessions {
			fmt.Printf("           - [%s] %s (%s, user=%s, state=%s)\n",
				ts.SessionID, ts.Title, ts.ShellLabel, ts.Username, ts.State)
		}
	}
	if st.Config.Headless {
		runningPeers := 0
		activeRules := 0
		for _, fw := range st.HeadlessForwards {
			if fw.Running {
				runningPeers++
				for _, rs := range fw.Statuses {
					if rs.Active {
						activeRules++
					}
				}
			}
		}
		mountedCnt := 0
		for _, m := range st.HeadlessMounts {
			if m.Mounted {
				mountedCnt++
			}
		}
		fmt.Printf("远端设备 : %d 台 | 后台端口映射: %d 台运行中 (%d 条活跃规则) | 远程挂载: %d/%d 个已挂载\n",
			len(st.HeadlessPeers), runningPeers, activeRules, mountedCnt, len(st.HeadlessMounts))
		if len(st.HeadlessMounts) > 0 {
			for _, m := range st.HeadlessMounts {
				stTxt := "未挂载"
				if m.Mounted {
					stTxt = "已挂载"
				} else if m.Connecting {
					stTxt = "连接中"
				}
				fmt.Printf("           - [%s] %s -> %s (%s)\n", m.ID, m.PeerName, m.MountPoint, stTxt)
			}
		}
	}
}

func runPairCmd(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	wait := fs.Bool("wait", true, "持续等待直至配对完成或窗口过期 (Ctrl+C 取消)")
	noQR := fs.Bool("no-qr", false, "不渲染终端二维码，仅输出配对码")
	invertQR := fs.Bool("invert-qr", false, "反转二维码黑白极性（浅色终端背景时使用）")
	showURI := fs.Bool("show-uri", false, "输出原始配对链接 URI（默认隐藏以免暴露托管节点地址）")
	cancelOnly := fs.Bool("cancel", false, "取消当前打开的配对窗口")
	joinPin := fs.String("join", "", "主动输入对方配对码发起反向配对（与 pair-join 等效）")
	serverAddr := fs.String("server", "", "反向配对时可选指定信令服务器地址")
	serverTok := fs.String("server-token", "", "反向配对时可选指定信令服务器密钥")
	deviceName := fs.String("name", "", "反向配对时可选覆盖本机显示名称")
	_ = fs.Parse(args)

	if strings.TrimSpace(*joinPin) != "" {
		var joinArgs []string
		joinArgs = append(joinArgs, "-pin", strings.TrimSpace(*joinPin))
		if strings.TrimSpace(*serverAddr) != "" {
			joinArgs = append(joinArgs, "-server", strings.TrimSpace(*serverAddr))
		}
		if strings.TrimSpace(*serverTok) != "" {
			joinArgs = append(joinArgs, "-server-token", strings.TrimSpace(*serverTok))
		}
		if strings.TrimSpace(*deviceName) != "" {
			joinArgs = append(joinArgs, "-name", strings.TrimSpace(*deviceName))
		}
		runPairJoinCmd(ctx, joinArgs)
		return
	}

	if *cancelOnly {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := callControlPipeChecked(cctx, tunnel.PipeRequest{Action: tunnel.PipeActionCancelPairing}); err != nil {
			log.Fatalf("取消配对窗口失败: %v", err)
		}
		fmt.Println("✅ 已关闭当前配对窗口")
		return
	}

	startCtx, startCancel := context.WithTimeout(ctx, 10*time.Second)
	resp, err := callControlPipeChecked(startCtx, tunnel.PipeRequest{Action: tunnel.PipeActionStartPairing})
	startCancel()
	if err != nil {
		log.Fatalf("开启配对窗口失败: %v", err)
	}
	p := resp.Pairing
	if p == nil && resp.Status != nil {
		p = resp.Status.Pairing
	}
	if p == nil || !p.Active {
		log.Fatalf("后台服务未返回有效的配对窗口")
	}

	isHeadless := resp.Status != nil && resp.Status.Config.Headless
	fmt.Println("============================================================")
	fmt.Println("  LDQ远程 设备配对")
	fmt.Println("============================================================")
	if !*noQR && strings.TrimSpace(p.URI) != "" {
		if qrStr, qrErr := renderTerminalQR(p.URI, *invertQR); qrErr == nil && qrStr != "" {
			fmt.Println()
			fmt.Print(qrStr)
		}
	}
	pinDisplay := p.FormattedPinCode
	if pinDisplay == "" {
		pinDisplay = tunnel.FormatPinCode(p.PinCode)
	}
	fmt.Printf("\n  配对码   : %s\n", pinDisplay)
	if p.HostName != "" {
		fmt.Printf("  本机名称 : %s\n", p.HostName)
	}
	if p.HostFingerprint != "" {
		fmt.Printf("  本机指纹 : %s\n", tunnel.ShortFingerprint(p.HostFingerprint))
	}
	if resp.Status != nil {
		pairRelays := buildDisplayRelayRows(resp.Status.Config.RelayServers, p.ServerAddr)
		if len(pairRelays) > 0 {
			parts := make([]string, 0, len(pairRelays))
			for _, r := range pairRelays {
				parts = append(parts, formatDisplayRelaySummaryLine(r))
			}
			fmt.Printf("  信令节点 : %s\n", strings.Join(parts, ", "))
		}
	} else if p.ServerAddr != "" {
		fmt.Printf("  信令节点 : %s\n", p.ServerAddr)
	}
	fmt.Printf("  有效期   : %d 秒\n", p.RemainingSec)
	if isHeadless {
		fmt.Println("  权限策略 : 无桌面模式（配对后自动允许远程终端、文件传输与端口映射）")
	}
	if *showURI && strings.TrimSpace(p.URI) != "" {
		fmt.Printf("  配对链接 : %s\n", p.URI)
	}
	fmt.Println("============================================================")

	if !*wait {
		return
	}

	fmt.Println("⏳ 正在等待主控端配对... (按 Ctrl+C 可取消)")
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = tunnel.CallControlPipe(cctx, tunnel.ControlPipeName, tunnel.PipeRequest{Action: tunnel.PipeActionCancelPairing})
			cancel()
			fmt.Println("\n已取消配对窗口。")
			return
		case <-ticker.C:
			qctx, qcancel := context.WithTimeout(context.Background(), 4*time.Second)
			qresp, qerr := tunnel.CallControlPipe(qctx, tunnel.ControlPipeName, tunnel.PipeRequest{Action: tunnel.PipeActionGetPairing})
			qcancel()
			if qerr != nil || !qresp.OK {
				continue
			}
			cur := qresp.Pairing
			if cur == nil && qresp.Status != nil {
				cur = qresp.Status.Pairing
			}
			if cur == nil {
				continue
			}
			if cur.Consumed {
				devName := strings.TrimSpace(cur.PairedDeviceName)
				if devName == "" {
					devName = "未命名设备"
				}
				fmt.Printf("\n✅ 配对成功！已授权设备: %s (%s)\n", devName, tunnel.ShortFingerprint(cur.PairedFingerprint))
				if isHeadless {
					fmt.Println("   现在可在主控端直接打开本机的「远程终端」「文件传输」或「端口映射」。")
					if cur.PairedPeerHost != nil {
						peerName := strings.TrimSpace(cur.PairedPeerHost.HostName)
						if peerName == "" {
							peerName = devName
						}
						quotedPeer := quoteShellArg(peerName)
						fmt.Printf("   已同步添加远端设备「%s」，可执行 `ldq-agent term %s`、`ldq-agent mount %s` 或 `ldq-agent forward` 连接对方。\n", peerName, quotedPeer, quotedPeer)
					}
				}
				return
			}
			if cur.Expired || !cur.Active {
				reason := strings.TrimSpace(cur.InvalidReason)
				if reason == "" {
					reason = "配对窗口已过期"
				}
				fmt.Printf("\n⚠️ %s，请重新执行配对命令。\n", reason)
				os.Exit(1)
			}
		}
	}
}

func runPairJoinCmd(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("pair-join", flag.ExitOnError)
	pin := fs.String("pin", "", "对方主控端展示的配对码")
	qrURI := fs.String("uri", "", "可选：对方展示的 ldq://pair?... 链接")
	serverAddr := fs.String("server", "", "可选：信令服务器地址（留空默认复用本机已配置节点）")
	serverTok := fs.String("server-token", "", "可选：信令服务器密钥")
	deviceName := fs.String("name", "", "可选：本机展示给对方的设备名称")
	_ = fs.Parse(args)

	rawPin := strings.TrimSpace(*pin)
	rawURI := strings.TrimSpace(*qrURI)
	if rawPin == "" && rawURI == "" && fs.NArg() > 0 {
		arg := strings.TrimSpace(fs.Arg(0))
		if strings.HasPrefix(strings.ToLower(arg), "ldq://") {
			rawURI = arg
		} else {
			rawPin = arg
		}
	}
	if rawPin == "" && rawURI == "" {
		fmt.Fprintln(os.Stderr, "错误: 请提供对方配对码，例如: ldq-remote-service pair-join -pin ABCDE-12345")
		os.Exit(2)
	}

	stCtx, stCancel := context.WithTimeout(ctx, 5*time.Second)
	st, _, stErr := callServiceStatusAnyPipe(stCtx, 0)
	stCancel()
	if stErr != nil {
		log.Fatalf("无法连接后台服务: %v", stErr)
	}

	devName := strings.TrimSpace(*deviceName)
	if devName == "" {
		devName = st.HostName
	}
	if devName == "" {
		devName = tunnel.DefaultHostDisplayName()
	}

	effServer := strings.TrimSpace(*serverAddr)
	effRelays := st.Config.RelayServers
	effSrvTok := strings.TrimSpace(*serverTok)
	if effServer != "" {
		effRelays = nil
	} else if len(effRelays) == 0 {
		effServer = st.Config.ServerAddr
	}

	fmt.Println("⏳ 正在向对端发起配对握手...")
	pCtx, pCancel := context.WithTimeout(ctx, 25*time.Second)
	resp, err := callControlPipeChecked(pCtx, tunnel.PipeRequest{
		Action:             tunnel.PipeActionPairOutbound,
		AllowPeerControlMe: true,
		PairRequest: &tunnel.PairHostRequest{
			IdentityDir:  st.StateDir,
			DeviceName:   devName,
			DeviceType:   "pc",
			PinCode:      rawPin,
			QRURI:        rawURI,
			ServerAddr:   effServer,
			RelayServers: effRelays,
			ServerToken:  effSrvTok,
			Timeout:      18 * time.Second,
		},
	})
	pCancel()
	if err != nil {
		log.Fatalf("反向配对失败: %v", err)
	}
	if resp.PairResult != nil {
		fmt.Printf("✅ 已与「%s」(%s) 完成双向配对！\n",
			resp.PairResult.HostName, tunnel.ShortFingerprint(resp.PairResult.HostFingerprint))
		if st.Config.Headless {
			quotedPeer := quoteShellArg(resp.PairResult.HostName)
			fmt.Printf("   已保存为远端设备，可执行 `ldq-agent term %s`、`ldq-agent mount %s` 或 `ldq-agent forward add %s -L ...` 连接对方。\n",
				quotedPeer, quotedPeer, quotedPeer)
		}
	} else {
		fmt.Println("✅ 反向配对完成！")
	}
}

func resolveAuthorizedClientTarget(clients []tunnel.AuthorizedClientInfo, selector string) (tunnel.AuthorizedClientInfo, error) {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return tunnel.AuthorizedClientInfo{}, errors.New("请指定设备序号、名称或指纹前缀")
	}
	if idx, err := strconv.Atoi(sel); err == nil && idx >= 1 && idx <= len(clients) {
		return clients[idx-1], nil
	}
	normHex := tunnel.NormalizeFingerprint(sel)
	if len(normHex) == 64 {
		for _, c := range clients {
			if tunnel.NormalizeFingerprint(c.Fingerprint) == normHex {
				return c, nil
			}
		}
	}
	var exactName []tunnel.AuthorizedClientInfo
	for _, c := range clients {
		if strings.EqualFold(strings.TrimSpace(c.Name), sel) {
			exactName = append(exactName, c)
		}
	}
	if len(exactName) == 1 {
		return exactName[0], nil
	}
	if len(exactName) > 1 {
		var hints []string
		for _, m := range exactName {
			hints = append(hints, fmt.Sprintf("%s (%s)", m.Name, tunnel.ShortFingerprint(m.Fingerprint)))
		}
		return tunnel.AuthorizedClientInfo{}, fmt.Errorf("匹配到多个同名设备，请使用序号或更长的指纹前缀: %s", strings.Join(hints, ", "))
	}

	lowerSel := strings.ToLower(sel)
	var matches []tunnel.AuthorizedClientInfo
	for _, c := range clients {
		fp := tunnel.NormalizeFingerprint(c.Fingerprint)
		if len(normHex) >= 6 && strings.HasPrefix(fp, normHex) {
			matches = append(matches, c)
			continue
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Name)), lowerSel) {
			matches = append(matches, c)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) == 0 {
		return tunnel.AuthorizedClientInfo{}, fmt.Errorf("未找到匹配的已授权设备: %q", sel)
	}
	var hints []string
	for _, m := range matches {
		hints = append(hints, fmt.Sprintf("%s (%s)", m.Name, tunnel.ShortFingerprint(m.Fingerprint)))
	}
	return tunnel.AuthorizedClientInfo{}, fmt.Errorf("匹配到多个设备，请使用序号或更长的指纹前缀: %s", strings.Join(hints, ", "))
}

func parseOnOffBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "1", "true", "yes", "allow", "enable":
		return true, nil
	case "off", "0", "false", "no", "deny", "disable":
		return false, nil
	default:
		return false, fmt.Errorf("无效开关值 %q（请使用 on 或 off）", raw)
	}
}

func printClientsUsage() {
	fmt.Println(`LDQ 已授权主控设备管理

用法:
  clients [list] [-json]                          列出所有已授权设备与权限
  clients terminal <序号|name|fp> <on|off>        开关未远控时远程终端权限
  clients file <序号|name|fp> <on|off>            开关未远控时文件/端口权限
  clients control <序号|name|fp> <on|off>         开关允许该设备控制本机
  clients rename <序号|name|fp> <new-name>        重命名已授权设备
  clients unpair <序号|name|fp>                   解除设备绑定`)
}

func runClientsCmd(args []string) {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	switch sub {
	case "help", "-h", "--help":
		printClientsUsage()
		return
	case "list", "ls":
		fs := flag.NewFlagSet("clients list", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "以 JSON 输出")
		_ = fs.Parse(rest)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st, _, err := callServiceStatusAnyPipe(ctx, 0)
		cancel()
		if err != nil {
			log.Fatalf("查询已授权设备失败: %v", err)
		}
		if *asJSON {
			blob, _ := json.MarshalIndent(st.AuthorizedClients, "", "  ")
			fmt.Println(string(blob))
			return
		}
		if len(st.AuthorizedClients) == 0 {
			fmt.Println("当前暂无已授权主控设备。可运行 `pair` 命令开始配对。")
			return
		}
		rows := make([][]string, 0, len(st.AuthorizedClients))
		for i, c := range st.AuthorizedClients {
			name := strings.TrimSpace(c.Name)
			if name == "" {
				name = "(未命名)"
			}
			devType := c.DeviceType
			if devType == "" {
				devType = "-"
			}
			ctrlStr := "允许"
			if c.ControlDenied {
				ctrlStr = "禁止"
			}
			fileStr := "允许"
			if c.ControlDenied || c.IdleAccessDenied {
				fileStr = "禁止"
			}
			termStr := "禁止"
			if !c.ControlDenied && c.IdleTerminalAllowed {
				termStr = "允许"
			}
			rows = append(rows, []string{
				fmt.Sprintf("%d", i+1),
				name,
				tunnel.ShortFingerprint(c.Fingerprint),
				devType,
				ctrlStr,
				fileStr,
				termStr,
			})
		}
		fmt.Print(formatAlignedTable([]string{"序号", "设备名称", "指纹", "类型", "控制", "文件/端口", "终端"}, rows))

	case "terminal", "allow-terminal", "file", "allow-file", "control", "allow-control":
		if len(rest) < 2 {
			printClientsUsage()
			os.Exit(2)
		}
		allowed, err := parseOnOffBool(rest[1])
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		st, _, err := callServiceStatusAnyPipe(ctx, 0)
		cancel()
		if err != nil {
			log.Fatalf("无法获取已授权设备列表: %v", err)
		}
		target, err := resolveAuthorizedClientTarget(st.AuthorizedClients, rest[0])
		if err != nil {
			log.Fatal(err)
		}
		req := tunnel.PipeRequest{Fingerprint: target.Fingerprint}
		label := ""
		switch sub {
		case "terminal", "allow-terminal":
			req.Action = tunnel.PipeActionSetClientIdleTerminal
			req.AllowIdleTerminal = allowed
			label = "闲时远程终端"
		case "file", "allow-file":
			req.Action = tunnel.PipeActionSetClientIdleAccess
			req.AllowIdleAccess = allowed
			label = "闲时文件/端口"
		case "control", "allow-control":
			req.Action = tunnel.PipeActionSetClientControl
			req.AllowControl = allowed
			label = "控制本机"
		}
		cctx, ccancel := context.WithTimeout(context.Background(), 6*time.Second)
		_, err = callControlPipeChecked(cctx, req)
		ccancel()
		if err != nil {
			log.Fatalf("更新权限失败: %v", err)
		}
		stateText := "已禁止"
		if allowed {
			stateText = "已允许"
		}
		fmt.Printf("✅ 设备 %s (%s) 的「%s」权限%s\n", target.Name, tunnel.ShortFingerprint(target.Fingerprint), label, stateText)

	case "rename":
		if len(rest) < 2 {
			printClientsUsage()
			os.Exit(2)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		st, _, err := callServiceStatusAnyPipe(ctx, 0)
		cancel()
		if err != nil {
			log.Fatalf("无法获取已授权设备列表: %v", err)
		}
		target, err := resolveAuthorizedClientTarget(st.AuthorizedClients, rest[0])
		if err != nil {
			log.Fatal(err)
		}
		newName := strings.TrimSpace(strings.Join(rest[1:], " "))
		cctx, ccancel := context.WithTimeout(context.Background(), 6*time.Second)
		_, err = callControlPipeChecked(cctx, tunnel.PipeRequest{
			Action:      tunnel.PipeActionRenameClient,
			Fingerprint: target.Fingerprint,
			ClientName:  newName,
		})
		ccancel()
		if err != nil {
			log.Fatalf("重命名设备失败: %v", err)
		}
		fmt.Printf("✅ 已将设备 %s 重命名为 %s\n", tunnel.ShortFingerprint(target.Fingerprint), newName)

	case "unpair", "remove", "rm":
		if len(rest) < 1 {
			printClientsUsage()
			os.Exit(2)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		st, _, err := callServiceStatusAnyPipe(ctx, 0)
		cancel()
		if err != nil {
			log.Fatalf("无法获取已授权设备列表: %v", err)
		}
		target, err := resolveAuthorizedClientTarget(st.AuthorizedClients, rest[0])
		if err != nil {
			log.Fatal(err)
		}
		cctx, ccancel := context.WithTimeout(context.Background(), 6*time.Second)
		_, err = callControlPipeChecked(cctx, tunnel.PipeRequest{
			Action:      tunnel.PipeActionUnpinClient,
			Fingerprint: target.Fingerprint,
		})
		ccancel()
		if err != nil {
			log.Fatalf("解除绑定失败: %v", err)
		}
		fmt.Printf("✅ 已解除授权设备: %s (%s)\n", target.Name, tunnel.ShortFingerprint(target.Fingerprint))

	default:
		printClientsUsage()
		os.Exit(2)
	}
}

func printRelayUsage() {
	fmt.Println(`LDQ 信令与中继节点管理

用法:
  relay [list]                                查看当前配置的节点列表
  relay set -server <addr> [-server-token <k>]
                                              热切换为自定义信令/中继节点
  relay sync-free [-url <manifest-url>]       拉取并应用云端免费 P2P 节点`)
}

func applyLiveOrDiskServiceConfig(mutate func(cfg *tunnel.ServiceConfig) error, preserveEmptyToken, preserveEmptyServerToken bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	st, writable, pipeErr := callServiceStatusAnyPipe(ctx, 0)
	cancel()
	if pipeErr == nil && writable {
		next := st.Config
		if err := mutate(&next); err != nil {
			return err
		}
		actx, acancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := callControlPipeChecked(actx, tunnel.PipeRequest{
			Action:                   tunnel.PipeActionApplyConfig,
			Config:                   &next,
			PreserveEmptyToken:       preserveEmptyToken,
			PreserveEmptyServerToken: preserveEmptyServerToken,
		})
		acancel()
		return err
	}

	stateDir, err := tunnel.ResolveServiceStateDir("")
	if err != nil {
		return err
	}
	cfgPath := tunnel.ServiceConfigPath(stateDir)
	cur, err := tunnel.LoadServiceConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("后台服务未运行且未找到配置文件 (%s): %w", cfgPath, err)
	}
	if err := mutate(&cur); err != nil {
		return err
	}
	return tunnel.SaveServiceConfigAtomic(cfgPath, cur)
}

func runRelayCmd(args []string) {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	switch sub {
	case "help", "-h", "--help":
		printRelayUsage()
		return
	case "list", "ls":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st, _, err := callServiceStatusAnyPipe(ctx, 0)
		cancel()
		if err != nil {
			log.Fatalf("查询节点列表失败: %v", err)
		}
		displayRows := buildDisplayRelayRows(st.Config.RelayServers, st.Config.ServerAddr)
		if len(displayRows) == 0 {
			fmt.Println("当前未配置任何信令/中继节点。")
			return
		}
		rows := make([][]string, 0, len(displayRows))
		for i, r := range displayRows {
			name := r.Name
			if name == "" {
				name = "-"
			}
			addr := r.Addr
			kind := "自定义"
			if r.IsFreeGroup {
				addr = "自动同步（隐藏地址）"
				if r.P2POnly {
					kind = "自动同步 · 仅P2P"
				} else {
					kind = "自动同步"
				}
			} else if r.P2POnly {
				kind = "仅P2P"
			}
			rows = append(rows, []string{fmt.Sprintf("%d", i+1), name, addr, kind})
		}
		fmt.Print(formatAlignedTable([]string{"序号", "名称", "地址", "模式"}, rows))

	case "set":
		fs := flag.NewFlagSet("relay set", flag.ExitOnError)
		serverAddr := fs.String("server", "", "信令/中继地址（多个以逗号分隔）")
		serverTok := fs.String("server-token", "", "可选服务端信令 HMAC 密钥")
		name := fs.String("name", "", "可选节点显示名称")
		p2pOnly := fs.Bool("p2p-only", false, "标记为仅 P2P 节点")
		_ = fs.Parse(rest)

		cleanServer := strings.TrimSpace(*serverAddr)
		if cleanServer == "" {
			fmt.Fprintln(os.Stderr, "错误: 请通过 -server 指定信令/中继服务器地址")
			os.Exit(2)
		}
		entries := tunnel.ResolveEffectiveRelayEntries(nil, cleanServer, strings.TrimSpace(*serverTok), "", 34880)
		for i := range entries {
			if strings.TrimSpace(*name) != "" {
				entries[i].Name = strings.TrimSpace(*name)
			}
			entries[i].P2POnly = *p2pOnly
		}
		if err := applyLiveOrDiskServiceConfig(func(cfg *tunnel.ServiceConfig) error {
			cfg.RelayServers = entries
			cfg.ServerAddr = tunnel.RelayServerAddrsString(entries, 34880)
			cfg.ServerToken = strings.TrimSpace(*serverTok)
			return nil
		}, true, false); err != nil {
			log.Fatalf("更新信令节点失败: %v", err)
		}
		fmt.Printf("✅ 已更新信令节点 (%d 个): %s\n", len(entries), tunnel.RelayServerAddrsString(entries, 34880))

	case "sync-free":
		fs := flag.NewFlagSet("relay sync-free", flag.ExitOnError)
		manifestURL := fs.String("url", "", "可选覆盖免费 P2P 节点清单 URL")
		timeoutSec := fs.Int("timeout-sec", 12, "拉取超时（秒）")
		_ = fs.Parse(rest)

		timeout := time.Duration(*timeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 12 * time.Second
		}
		fctx, fcancel := context.WithTimeout(context.Background(), timeout)
		nodes, _, err := tunnel.FetchFreeP2PNodesManifest(fctx, tunnel.EffectiveFreeP2PNodesURL(*manifestURL), nil, "ldq-remote-service")
		fcancel()
		if err != nil {
			log.Fatalf("拉取云端免费 P2P 节点失败: %v", err)
		}
		entries := tunnel.FreeP2PNodesToRelayServerEntries(nodes)
		if len(entries) == 0 {
			log.Fatalf("云端免费 P2P 节点清单为空")
		}
		if err := applyLiveOrDiskServiceConfig(func(cfg *tunnel.ServiceConfig) error {
			cfg.RelayServers = entries
			cfg.ServerAddr = tunnel.RelayServerAddrsString(entries, 34880)
			cfg.ServerToken = ""
			return nil
		}, true, false); err != nil {
			log.Fatalf("应用免费 P2P 节点失败: %v", err)
		}
		fmt.Printf("✅ 已同步并应用 %d 个云端免费 P2P 节点\n", len(entries))

	default:
		printRelayUsage()
		os.Exit(2)
	}
}

func printConfigUsage() {
	fmt.Println(`LDQ 后台服务配置管理

用法:
  config show                                 查看当前脱敏配置
  config set [options...]                     热修改后台服务配置

常用选项:
  -headless=true|false                        开关无桌面仅被控模式
  -login-user <user>                          设置 Linux 远程终端默认用户
  -upnp=true|false                            开关路由器 UPnP 映射
  -disable-overlay-discovery=true|false       开关虚拟组网自动发现`)
}

func runConfigCmd(args []string) {
	sub := "show"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	switch sub {
	case "help", "-h", "--help":
		printConfigUsage()
		return
	case "show":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st, _, err := callServiceStatusAnyPipe(ctx, 0)
		cancel()
		var cfg tunnel.ServiceConfig
		if err == nil {
			cfg = st.Config
		} else {
			stateDir, sErr := tunnel.ResolveServiceStateDir("")
			if sErr != nil {
				log.Fatalf("定位状态目录失败: %v", sErr)
			}
			loaded, lErr := tunnel.LoadServiceConfig(tunnel.ServiceConfigPath(stateDir))
			if lErr != nil {
				log.Fatalf("读取服务配置失败: %v", lErr)
			}
			cfg = loaded
		}
		redacted := redactServiceConfigForDisplay(cfg)
		blob, _ := json.MarshalIndent(redacted, "", "  ")
		fmt.Println(string(blob))

	case "set":
		fs := flag.NewFlagSet("config set", flag.ExitOnError)
		headless := fs.Bool("headless", false, "是否启用无桌面仅被控模式")
		loginUser := fs.String("login-user", "", "Linux root 运行时远程终端默认用户")
		upnp := fs.Bool("upnp", true, "是否启用 UPnP")
		disableOverlay := fs.Bool("disable-overlay-discovery", false, "是否禁用虚拟组网自动发现")
		_ = fs.Parse(rest)

		visited := make(map[string]bool)
		fs.Visit(func(f *flag.Flag) {
			visited[f.Name] = true
		})
		if len(visited) == 0 {
			printConfigUsage()
			os.Exit(2)
		}
		if err := applyLiveOrDiskServiceConfig(func(cfg *tunnel.ServiceConfig) error {
			if visited["headless"] {
				cfg.Headless = *headless
				if *headless {
					cfg.TargetAddr = "off"
					cfg.StreamTargetAddr = "off"
					cfg.DisableAutoStreamer = true
				} else {
					cfg.TargetAddr = "127.0.0.1:3389"
					cfg.StreamTargetAddr = "127.0.0.1:34890"
					cfg.DisableAutoStreamer = false
				}
			}
			if visited["login-user"] {
				cfg.DefaultLoginUser = strings.TrimSpace(*loginUser)
			}
			if visited["upnp"] {
				cfg.UseUPnP = *upnp
			}
			if visited["disable-overlay-discovery"] {
				cfg.DisableOverlayDiscovery = *disableOverlay
			}
			return nil
		}, true, true); err != nil {
			log.Fatalf("更新服务配置失败: %v", err)
		}
		fmt.Println("✅ 配置已更新并生效")

	default:
		printConfigUsage()
		os.Exit(2)
	}
}

type initConfigOptions struct {
	StateDir         string
	ServerAddr       string
	ServerToken      string
	Room             string
	Token            string
	DefaultLoginUser string
	FreeNodesURL     string
	Timeout          time.Duration
	Headless         bool
	UseUPnP          bool
	UseUPnPSet       bool
	DisableOverlay   bool
	DisableOvSet     bool
	ForceRelayUpdate bool
}

func initServiceConfigOnly(ctx context.Context, opts initConfigOptions) (tunnel.ServiceConfig, string, bool, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	stateDir, err := tunnel.ResolveServiceStateDir(opts.StateDir)
	if err != nil {
		return tunnel.ServiceConfig{}, "", false, 0, fmt.Errorf("解析状态目录失败: %w", err)
	}
	cfgPath := tunnel.ServiceConfigPath(stateDir)

	var (
		cfg            tunnel.ServiceConfig
		loadedExisting bool
	)
	if existing, lErr := tunnel.LoadServiceConfig(cfgPath); lErr == nil {
		cfg = existing
		loadedExisting = true
	} else {
		cfg = tunnel.ServiceConfig{
			UseUPnP:        true,
			StrictMTLS:     true,
			AutoPinClients: false,
		}
	}

	cfg.StateDir = stateDir
	if opts.Headless {
		cfg.Headless = true
		cfg.TargetAddr = "off"
		cfg.StreamTargetAddr = "off"
		cfg.DisableAutoStreamer = true
	}
	if strings.TrimSpace(opts.Room) != "" {
		cfg.Room = strings.TrimSpace(opts.Room)
	}
	if strings.TrimSpace(opts.Token) != "" {
		cfg.Token = strings.TrimSpace(opts.Token)
	}
	if strings.TrimSpace(opts.DefaultLoginUser) != "" {
		cfg.DefaultLoginUser = strings.TrimSpace(opts.DefaultLoginUser)
	}
	if opts.UseUPnPSet {
		cfg.UseUPnP = opts.UseUPnP
	}
	if opts.DisableOvSet {
		cfg.DisableOverlayDiscovery = opts.DisableOverlay
	}

	generatedToken := false
	if strings.TrimSpace(cfg.Token) == "" {
		cfg.Token = tunnel.GenerateRandomToken()
		generatedToken = true
	}

	addedFreeNodes := 0
	if cleanServer := strings.TrimSpace(opts.ServerAddr); cleanServer != "" {
		entries := tunnel.ResolveEffectiveRelayEntries(nil, cleanServer, strings.TrimSpace(opts.ServerToken), "", 34880)
		cfg.RelayServers = entries
		cfg.ServerAddr = tunnel.RelayServerAddrsString(entries, 34880)
		cfg.ServerToken = strings.TrimSpace(opts.ServerToken)
	} else if opts.ForceRelayUpdate || (len(cfg.RelayServers) == 0 && strings.TrimSpace(cfg.ServerAddr) == "") {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = 12 * time.Second
		}
		fctx, cancel := context.WithTimeout(ctx, timeout)
		nodes, _, fErr := tunnel.FetchFreeP2PNodesManifest(fctx, tunnel.EffectiveFreeP2PNodesURL(opts.FreeNodesURL), nil, "ldq-remote-service")
		cancel()
		if fErr != nil {
			return tunnel.ServiceConfig{}, cfgPath, generatedToken, 0, fmt.Errorf("拉取云端免费 P2P 节点清单失败（也可通过 -server 手动指定自建中继节点）: %w", fErr)
		}
		entries := tunnel.FreeP2PNodesToRelayServerEntries(nodes)
		if len(entries) == 0 {
			return tunnel.ServiceConfig{}, cfgPath, generatedToken, 0, errors.New("云端免费 P2P 节点清单为空")
		}
		cfg.RelayServers = entries
		cfg.ServerAddr = tunnel.RelayServerAddrsString(entries, 34880)
		cfg.ServerToken = ""
		addedFreeNodes = len(entries)
	}

	norm, err := cfg.Normalized()
	if err != nil {
		return tunnel.ServiceConfig{}, cfgPath, generatedToken, addedFreeNodes, err
	}
	// Pre-create host identity so fingerprint is immediately available after init-config.
	_, _ = tunnel.LoadOrCreateIdentity(tunnel.HostIdentityFilePath(norm.StateDir), "ldq-rdp-host-"+norm.Room)
	if err := tunnel.SaveServiceConfigAtomic(cfgPath, norm); err != nil {
		return tunnel.ServiceConfig{}, cfgPath, generatedToken, addedFreeNodes, fmt.Errorf("保存配置文件失败: %w", err)
	}
	_ = loadedExisting
	return norm, cfgPath, generatedToken, addedFreeNodes, nil
}

func runServiceInitConfig(args []string) {
	fs := flag.NewFlagSet("service init-config", flag.ExitOnError)
	stateDir := fs.String("state-dir", "", "状态与配置文件持久化目录")
	server := fs.String("server", "", "可选自定义信令/中继节点地址（留空自动拉取云端免费 P2P 节点）")
	serverToken := fs.String("server-token", "", "可选自定义信令服务器密钥")
	room := fs.String("room", "", "可选主机房间标识（留空自动生成并持久化）")
	token := fs.String("token", "", "可选房间端到端认证密钥（留空自动生成随机密钥）")
	loginUser := fs.String("login-user", "", "可选 Linux 远程终端默认目标用户名")
	freeNodesURL := fs.String("free-nodes-url", "", "可选覆盖免费 P2P 节点清单 URL")
	timeoutSec := fs.Int("timeout-sec", 12, "拉取云端免费 P2P 节点超时（秒）")
	headless := fs.Bool("headless", true, "是否启用无桌面仅被控模式（默认 true）")
	upnp := fs.Bool("upnp", true, "是否启用 UPnP")
	disableOverlay := fs.Bool("disable-overlay-discovery", false, "是否禁用虚拟组网自动发现")
	refreshFree := fs.Bool("refresh-free-nodes", false, "强制重新拉取云端免费 P2P 节点列表")
	_ = fs.Parse(args)

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	cfg, cfgPath, genTok, addedNodes, err := initServiceConfigOnly(context.Background(), initConfigOptions{
		StateDir:         *stateDir,
		ServerAddr:       *server,
		ServerToken:      *serverToken,
		Room:             *room,
		Token:            *token,
		DefaultLoginUser: *loginUser,
		FreeNodesURL:     *freeNodesURL,
		Timeout:          time.Duration(*timeoutSec) * time.Second,
		Headless:         *headless,
		UseUPnP:          *upnp,
		UseUPnPSet:       visited["upnp"],
		DisableOverlay:   *disableOverlay,
		DisableOvSet:     visited["disable-overlay-discovery"],
		ForceRelayUpdate: *refreshFree,
	})
	if err != nil {
		log.Fatalf("初始化服务配置失败: %v", err)
	}
	fmt.Printf("✅ 服务配置已就绪: %s\n", cfgPath)
	fmt.Printf("   运行模式 : headless=%v | 房间=%s | 随机密钥=%v | 免费P2P节点=%d\n",
		cfg.Headless, cfg.Room, genTok, addedNodes)
	if id, iErr := tunnel.LoadOrCreateIdentity(tunnel.HostIdentityFilePath(cfg.StateDir), "ldq-rdp-host-"+cfg.Room); iErr == nil {
		fmt.Printf("   主机指纹 : %s\n", id.Fingerprint)
	}
}

