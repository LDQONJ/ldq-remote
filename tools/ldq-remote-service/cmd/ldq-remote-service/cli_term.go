package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"com.ldq/ldq-tunnel/termhostproto"
	"github.com/charmbracelet/x/term"
)

func printTermUsage() {
	fmt.Println(`LDQ 持久化终端客户端（支持本机多标签与远程设备）

用法:
  term [local] [options]                      打开本机多标签持久化 LDQ 终端（自动恢复已有标签页，支持跨端接管）
  term <peer> [options]                       连接远端设备的多标签持久化远程终端
  term list [peer|local] [-json]              列出本机或目标设备上运行中的持久化终端会话与可用 Shell
  term attach [peer] <session-id>             接入本机或目标设备上已有的持久化终端会话（支持 ID 前缀）
  term kill [peer] <session-id>               结束本机或目标设备上指定的持久化终端会话

常用选项:
  -new                   同时新建一个标签页（即使已有运行中的会话）
  -raw                   使用单会话纯透传模式（不显示顶部标签栏，适合脚本或原生滚屏）
  -shell <id>            指定 Shell（如 bash / zsh / pwsh / powershell / cmd）
  -attach <session-id>   聚焦或接入已有持久化会话（支持 ID 前缀）
  -admin                 请求以管理员 / root 权限启动终端
  -no-admin              请求以普通用户权限启动终端
  -user <username>       指定目标主机登录用户名（Windows 锁屏/指定用户时使用）
  -domain <domain>       指定 Windows 域（可选）
  -mode <p2p|relay>      覆盖本次远程连接的传输模式
  -detach-key <key>      快捷键模式: ctrl-]（默认）或 none

多标签 TUI 快捷键（先按 Ctrl+] 再按以下键，或点击顶部标签栏按钮）:
  n 新建标签   1-9 / ←→ 切换标签   r 重命名   x 关闭标签   [ ] 历史翻页   d 分离退出(保留后台)   ? 帮助`)
}

func isLocalTermAlias(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "local", "self", "localhost", ".":
		return true
	}
	return false
}

type parsedTermTarget struct {
	IsLocal   bool
	PeerSel   string
	AttachID  string
	KillID    string
	UsageErr  string
}

func resolveTermCLITarget(sub string, posArgs []string, flagAttach, flagKill string) parsedTermTarget {
	res := parsedTermTarget{
		AttachID: strings.TrimSpace(flagAttach),
		KillID:   strings.TrimSpace(flagKill),
	}
	switch sub {
	case "attach":
		switch len(posArgs) {
		case 0:
			if res.AttachID == "" {
				res.UsageErr = "用法: term attach [peer] <session-id>"
				return res
			}
			res.IsLocal = true
		case 1:
			if isLocalTermAlias(posArgs[0]) {
				if res.AttachID == "" {
					res.UsageErr = "用法: term attach [local] <session-id>"
					return res
				}
				res.IsLocal = true
			} else if res.AttachID != "" {
				res.PeerSel = strings.TrimSpace(posArgs[0])
			} else {
				res.IsLocal = true
				res.AttachID = strings.TrimSpace(posArgs[0])
			}
		default:
			if isLocalTermAlias(posArgs[0]) {
				res.IsLocal = true
			} else {
				res.PeerSel = strings.TrimSpace(posArgs[0])
			}
			if res.AttachID == "" {
				res.AttachID = strings.TrimSpace(posArgs[1])
			}
		}
		if res.AttachID == "" {
			res.UsageErr = "用法: term attach [peer] <session-id>"
		}
	case "kill":
		switch len(posArgs) {
		case 0:
			if res.KillID == "" {
				res.UsageErr = "用法: term kill [peer] <session-id>"
				return res
			}
			res.IsLocal = true
		case 1:
			if isLocalTermAlias(posArgs[0]) {
				if res.KillID == "" {
					res.UsageErr = "用法: term kill [local] <session-id>"
					return res
				}
				res.IsLocal = true
			} else if res.KillID != "" {
				res.PeerSel = strings.TrimSpace(posArgs[0])
			} else {
				res.IsLocal = true
				res.KillID = strings.TrimSpace(posArgs[0])
			}
		default:
			if isLocalTermAlias(posArgs[0]) {
				res.IsLocal = true
			} else {
				res.PeerSel = strings.TrimSpace(posArgs[0])
			}
			if res.KillID == "" {
				res.KillID = strings.TrimSpace(posArgs[1])
			}
		}
		if res.KillID == "" {
			res.UsageErr = "用法: term kill [peer] <session-id>"
		}
	default:
		// "open" or "list"
		if len(posArgs) == 0 || isLocalTermAlias(posArgs[0]) {
			res.IsLocal = true
		} else {
			res.PeerSel = strings.TrimSpace(posArgs[0])
		}
	}
	return res
}

type termEscapeAction int

const (
	termEscapeNone termEscapeAction = iota
	termEscapeDetach
	termEscapeKill
)

// termEscapeFilter intercepts the two-key escape sequence (0x1d followed by 'd'/'.' to detach,
// 'k' to kill, or 0x1d to emit a literal 0x1d) without breaking normal terminal input.
type termEscapeFilter struct {
	enabled bool
	pending bool
}

func (f *termEscapeFilter) Process(in []byte) ([]byte, termEscapeAction) {
	if !f.enabled || len(in) == 0 {
		return in, termEscapeNone
	}
	out := make([]byte, 0, len(in)+1)
	for _, b := range in {
		if f.pending {
			f.pending = false
			switch b {
			case 'd', 'D', '.':
				return out, termEscapeDetach
			case 'k', 'K':
				return out, termEscapeKill
			case 0x1d:
				out = append(out, 0x1d)
			default:
				out = append(out, 0x1d, b)
			}
			continue
		}
		if b == 0x1d {
			f.pending = true
			continue
		}
		out = append(out, b)
	}
	return out, termEscapeNone
}

var (
	legacyTermHostDefaultCursorSeq = []byte("\x1b[?7h\x1b[1 q")
	defaultCursorResetSeq          = []byte("\x1b[?7h\x1b[0 q")
)

// normalizeLegacyDefaultCursorSeq rewrites the older ldq-term-host VT snapshot trailer
// ("\x1b[?7h\x1b[1 q", emitted when the remote shell never set a custom cursor style)
// to DECSCUSR 0 ("\x1b[?7h\x1b[0 q") so the local terminal keeps its configured cursor shape.
func normalizeLegacyDefaultCursorSeq(data []byte) []byte {
	if !bytes.Contains(data, legacyTermHostDefaultCursorSeq) {
		return data
	}
	return bytes.ReplaceAll(data, legacyTermHostDefaultCursorSeq, defaultCursorResetSeq)
}

func resolveRemoteTerminalSessionID(sessions []tunnel.TerminalSessionInfo, selector string) (string, error) {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return "", errors.New("请指定终端会话序号、ID 或标题")
	}
	if idx, err := strconv.Atoi(sel); err == nil && idx >= 1 && idx <= len(sessions) {
		return sessions[idx-1].SessionID, nil
	}
	for _, s := range sessions {
		if strings.EqualFold(s.SessionID, sel) {
			return s.SessionID, nil
		}
	}
	var exactTitle []string
	for _, s := range sessions {
		if strings.EqualFold(strings.TrimSpace(s.Title), sel) {
			exactTitle = append(exactTitle, s.SessionID)
		}
	}
	if len(exactTitle) == 1 {
		return exactTitle[0], nil
	}
	if len(exactTitle) > 1 {
		return "", fmt.Errorf("匹配到多个同名会话 (%s)，请使用序号或会话 ID 前缀", strings.Join(exactTitle, ", "))
	}

	var matches []string
	lowerSel := strings.ToLower(sel)
	for _, s := range sessions {
		if strings.HasPrefix(strings.ToLower(s.SessionID), lowerSel) ||
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(s.Title)), lowerSel) {
			matches = append(matches, s.SessionID)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("匹配到多个会话 (%s)，请使用序号或更长前缀", strings.Join(matches, ", "))
	}
	return "", fmt.Errorf("未找到匹配的终端会话: %q", sel)
}

func runTermCmd(ctx context.Context, args []string) {
	sub := "open"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "help":
			printTermUsage()
			return
		case "list", "ls":
			sub = "list"
			rest = args[1:]
		case "attach":
			sub = "attach"
			rest = args[1:]
		case "kill":
			sub = "kill"
			rest = args[1:]
		}
	} else if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		printTermUsage()
		return
	}

	reordered := reorderFlagsBeforePositionals(rest, map[string]bool{
		"shell":      true,
		"attach":     true,
		"kill":       true,
		"user":       true,
		"domain":     true,
		"mode":       true,
		"detach-key": true,
	})
	fs := flag.NewFlagSet("term", flag.ExitOnError)
	listOnly := fs.Bool("list", false, "仅列出终端会话与可用 Shell")
	rawMode := fs.Bool("raw", false, "使用单会话纯透传模式（关闭多标签 TUI）")
	forceNew := fs.Bool("new", false, "打开时新建一个终端标签页")
	attachID := fs.String("attach", "", "接入已有持久化终端会话 ID")
	killID := fs.String("kill", "", "结束指定持久化终端会话 ID")
	shellID := fs.String("shell", "", "指定 Shell（如 bash / zsh / pwsh / powershell / cmd）")
	reqAdmin := fs.Bool("admin", false, "请求管理员 / root 权限终端")
	reqNoAdmin := fs.Bool("no-admin", false, "请求普通用户权限终端")
	userName := fs.String("user", "", "目标登录用户名（可选）")
	domain := fs.String("domain", "", "Windows 域（可选）")
	modeOverride := fs.String("mode", "", "覆盖传输模式 (p2p|relay)")
	detachKey := fs.String("detach-key", "ctrl-]", "快捷键模式: ctrl-] 或 none")
	asJSON := fs.Bool("json", false, "以 JSON 输出（用于 list）")
	_ = fs.Parse(reordered)

	if sub == "list" {
		*listOnly = true
	}

	target := resolveTermCLITarget(sub, fs.Args(), *attachID, *killID)
	if target.UsageErr != "" {
		fmt.Fprintln(os.Stderr, target.UsageErr)
		os.Exit(2)
	}

	var (
		backend            tuiTermBackend
		targetName         string
		remoteModeLabel    string
		remoteRttMs        float64
		remoteHostHeadless bool
	)
	if target.IsLocal {
		lb := newLocalTermBackend()
		backend = lb
		targetName = lb.DisplayName()
	} else {
		peer, stateDir, disableOverlay, err := loadFullPeerForDial(ctx, target.PeerSel)
		if err != nil {
			log.Fatalf("加载目标设备失败: %v", err)
		}
		remoteHostHeadless = peer.HostHeadless
		targetName = peer.Name

		// Reuse the running desktop GUI or headless daemon's shared long-lived tunnel pool
		// (unless the user explicitly requested a transport mode override via -mode).
		cc := resolveControllerContext()
		var bridgeBackend *desktopBridgeTermBackend
		if strings.TrimSpace(*modeOverride) == "" {
			if bridgeAddr, pingResp, ok := resolveActiveCLIBridge(ctx, cc); ok {
				bridgeBackend = &desktopBridgeTermBackend{
					addr:      bridgeAddr,
					peerName:  peer.Name,
					profileID: peer.ID,
				}
				if sum, has := pingResp.Tunnels[peer.ID]; has {
					cp := sum
					bridgeBackend.setTunnelSummary(&cp)
					remoteModeLabel = sum.ModeLabel
					remoteRttMs = sum.RttMs
				} else {
					remoteModeLabel = "已连接"
				}
				backend = bridgeBackend
			}
		}

		if bridgeBackend == nil {
			cfg := tunnel.BuildClientConfigForHeadlessPeer(peer, stateDir, *modeOverride, nil, disableOverlay)
			cfg.MaxTotalTimeout = 25 * time.Second

			if !*asJSON {
				fmt.Fprintf(os.Stderr, "⏳ 正在连接「%s」...\n", peer.Name)
			}
			sess, err := tunnel.StartClient(ctx, cfg)
			if err != nil {
				log.Fatalf("连接「%s」失败: %v", peer.Name, err)
			}
			rb := &remoteTermBackend{peerName: peer.Name, cfg: cfg, sess: sess}
			defer rb.Close()
			st := sess.Status()
			remoteModeLabel = st.ModeLabel
			remoteRttMs = st.RttMs
			backend = rb
		}
	}

	termKind := "远程终端"
	if target.IsLocal {
		termKind = "本机终端"
	}

	if *listOnly {
		resp, lErr := backend.List(ctx)
		if lErr != nil {
			log.Fatalf("查询%s列表失败: %v", termKind, lErr)
		}
		if !resp.OK {
			log.Fatalf("查询%s列表被拒绝: %s", termKind, resp.Error)
		}
		if *asJSON {
			blob, _ := json.MarshalIndent(resp, "", "  ")
			fmt.Println(string(blob))
			return
		}
		if target.IsLocal {
			fmt.Printf("本机设备: %s (%s, 本机直连)\n", targetName, formatHostOSLabel(resp.HostOS, false))
		} else {
			if bb, ok := backend.(*desktopBridgeTermBackend); ok {
				if sum := bb.currentSummary(); sum != nil && sum.ModeLabel != "" {
					remoteModeLabel = sum.ModeLabel
					remoteRttMs = sum.RttMs
				}
			}
			fmt.Printf("目标设备: %s (%s, %s)\n", targetName, formatHostOSLabel(resp.HostOS, remoteHostHeadless), remoteModeLabel)
		}
		if len(resp.AvailableShells) > 0 {
			shells := make([]string, 0, len(resp.AvailableShells))
			for _, sh := range resp.AvailableShells {
				shells = append(shells, fmt.Sprintf("%s(%s)", sh.ID, sh.Label))
			}
			fmt.Printf("可用 Shell: %s\n", strings.Join(shells, ", "))
		}
		if len(resp.Sessions) == 0 {
			fmt.Printf("当前没有运行中的%s持久化会话。\n", termKind)
			return
		}
		rows := make([][]string, 0, len(resp.Sessions))
		for i, s := range resp.Sessions {
			rows = append(rows, []string{
				fmt.Sprintf("%d", i+1),
				s.SessionID,
				s.Title,
				s.ShellLabel,
				s.Username,
				s.State,
				fmt.Sprintf("%d", s.AttachedCount),
			})
		}
		fmt.Print(formatAlignedTable(
			[]string{"序号", "会话ID", "标题", "Shell", "用户", "状态", "连接数"},
			rows,
		))
		return
	}

	if target.KillID != "" {
		targetID := target.KillID
		if listResp, lErr := backend.List(ctx); lErr == nil && listResp.OK && len(listResp.Sessions) > 0 {
			if resolved, rErr := resolveRemoteTerminalSessionID(listResp.Sessions, targetID); rErr == nil {
				targetID = resolved
			}
		}
		resp, kErr := backend.Kill(ctx, targetID)
		if kErr != nil {
			log.Fatalf("结束%s失败: %v", termKind, kErr)
		}
		if !resp.OK {
			log.Fatalf("结束%s失败: %s", termKind, resp.Error)
		}
		fmt.Printf("✅ 已结束「%s」的%s会话 %s\n", targetName, termKind, targetID)
		return
	}

	cols, rows := uint16(120), uint16(30)
	stdinFd := os.Stdin.Fd()
	stdoutFd := os.Stdout.Fd()
	isTTY := term.IsTerminal(stdinFd) && term.IsTerminal(stdoutFd)

	var elevPtr *bool
	if *reqAdmin {
		v := true
		elevPtr = &v
	} else if *reqNoAdmin {
		v := false
		elevPtr = &v
	}

	if target.IsLocal {
		var cachedSessions []tunnel.TerminalSessionInfo
		if listResp, lErr := backend.List(ctx); lErr == nil && listResp.OK {
			cachedSessions = listResp.Sessions
		}
		if selfSID := tunnel.DetectCurrentLocalTerminalSessionID(cachedSessions); selfSID != "" {
			fmt.Fprintf(os.Stderr, "⚠️ 当前已处于本机 LDQ 持久化终端内部（会话 %s），禁止嵌套打开本机终端（会导致画面无限刷屏循环）。\n", selfSID)
			fmt.Fprintln(os.Stderr, "   • 请先按 Ctrl+B 再按 d（或 Ctrl+] 再按 d）分离退回到外层终端，再执行 `ldq term`")
			fmt.Fprintln(os.Stderr, "   • 如需连接其他远端设备，可直接执行: ldq term <设备名>")
			fmt.Fprintln(os.Stderr, "   • 如需查看或管理本机终端列表，可执行: ldq term list")
			os.Exit(1)
		}
	}

	// Default on interactive TTYs: launch the multi-tab persistent TUI that restores all
	// existing tabs and keeps them running when detaching.
	if isTTY && !*rawMode {
		listResp, lErr := backend.List(ctx)
		if lErr != nil {
			log.Fatalf("查询%s会话失败: %v", termKind, lErr)
		}
		if !listResp.OK {
			log.Fatalf("拒绝%s访问: %s", termKind, listResp.Error)
		}
		if err := runTermTUI(ctx, termTUIOptions{
			PeerName:       targetName,
			Backend:        backend,
			HostOS:         listResp.HostOS,
			Shells:         listResp.AvailableShells,
			InitialList:    listResp.Sessions,
			AttachID:       target.AttachID,
			ForceNew:       *forceNew,
			RequestedShell: strings.TrimSpace(*shellID),
			ReqElevated:    elevPtr,
			Username:       strings.TrimSpace(*userName),
			Domain:         strings.TrimSpace(*domain),
			DisableDetach:  strings.EqualFold(strings.TrimSpace(*detachKey), "none"),
		}); err != nil {
			log.Fatalf("%v", err)
		}
		return
	}

	if isTTY {
		if w, h, sErr := term.GetSize(stdoutFd); sErr == nil && w > 0 && h > 0 {
			cols, rows = uint16(w), uint16(h)
		} else if w, h, sErr := term.GetSize(stdinFd); sErr == nil && w > 0 && h > 0 {
			cols, rows = uint16(w), uint16(h)
		}
	}

	clientName := tunnel.DefaultHostDisplayName()
	if target.IsLocal {
		clientName = "本机终端"
	}
	openReq := tunnel.TerminalOpenRequest{
		Action:     "create",
		Shell:      strings.TrimSpace(*shellID),
		Cols:       cols,
		Rows:       rows,
		Elevated:   elevPtr,
		Username:   strings.TrimSpace(*userName),
		Domain:     strings.TrimSpace(*domain),
		ClientName: clientName,
	}

	if target.AttachID != "" {
		targetID := target.AttachID
		if listResp, lErr := backend.List(ctx); lErr == nil && listResp.OK {
			resolved, rErr := resolveRemoteTerminalSessionID(listResp.Sessions, targetID)
			if rErr != nil {
				log.Fatalf("%v", rErr)
			}
			targetID = resolved
		}
		openReq.Action = "attach"
		openReq.SessionID = targetID
	}

	cli, initResp, openErr := backend.Open(ctx, openReq)
	if openErr != nil && (initResp.NeedsLogon || initResp.ErrorCode == tunnel.TerminalErrCodeAuthRequired) && isTTY {
		u, pw, pErr := promptRemoteTerminalCredentials(openReq.Username, initResp.DefaultUser)
		if pErr != nil {
			log.Fatalf("已取消登录凭据输入: %v", pErr)
		}
		openReq.Username = u
		openReq.Password = pw
		openReq.ForceLogon = true
		cli, initResp, openErr = backend.Open(ctx, openReq)
	}
	if openErr != nil {
		log.Fatalf("打开「%s」%s失败: %v", targetName, termKind, openErr)
	}
	defer cli.Detach()

	cliInfo := cli.SessionInfo()
	escapeEnabled := !strings.EqualFold(strings.TrimSpace(*detachKey), "none")
	if target.IsLocal {
		fmt.Fprintf(os.Stderr, "✅ 已进入本机终端「%s」· 会话 %s (%s)\n", targetName, cliInfo.SessionID, cliInfo.ShellLabel)
	} else {
		if bb, ok := backend.(*desktopBridgeTermBackend); ok {
			if sum := bb.currentSummary(); sum != nil && sum.ModeLabel != "" {
				remoteModeLabel = sum.ModeLabel
				remoteRttMs = sum.RttMs
			}
		}
		fmt.Fprintf(os.Stderr, "✅ 已连接「%s」(%s", targetName, remoteModeLabel)
		if remoteRttMs > 0 {
			fmt.Fprintf(os.Stderr, ", %.0fms", remoteRttMs)
		}
		fmt.Fprintf(os.Stderr, ") · 会话 %s (%s)\n", cliInfo.SessionID, cliInfo.ShellLabel)
	}
	if escapeEnabled && isTTY {
		fmt.Fprintln(os.Stderr, "   快捷键: Ctrl+] 然后按 d 分离（保持后台运行） | Ctrl+] 然后按 k 结束会话")
	}

	var prevTermState *term.State
	var restoreVT func()
	var modeTracker termhostproto.VTModeTracker
	var ttyCleaned bool
	restoreTTY := func() {
		if restoreVT != nil {
			restoreVT()
			restoreVT = nil
		}
		if prevTermState != nil {
			_ = term.Restore(stdinFd, prevTermState)
			prevTermState = nil
		}
		if isTTY && !ttyCleaned {
			ttyCleaned = true
			var cleanup strings.Builder
			// Reset SGR, bracketed paste, focus reporting, DECCKM, and DECSCUSR (0 = terminal default cursor shape).
			cleanup.WriteString("\x1b[0m\x1b[?2004l\x1b[?1004l\x1b[?1l\x1b[0 q")
			if modeTracker.MouseTrackingActive() || modeTracker.SGRMouseActive() {
				cleanup.WriteString("\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l")
			}
			if modeTracker.AltScreenActive() {
				cleanup.WriteString("\x1b[?1049l")
			}
			cleanup.WriteString("\x1b[?25h")
			_, _ = os.Stdout.WriteString(cleanup.String())
		}
	}
	if isTTY {
		if st, rawErr := term.MakeRaw(stdinFd); rawErr == nil {
			prevTermState = st
		}
		restoreVT = enableTerminalVT(stdinFd, stdoutFd)
		defer restoreTTY()
	}

	termCtx, termCancel := context.WithCancel(ctx)
	defer termCancel()

	if isTTY {
		stopResize := watchTerminalResize(termCtx, stdoutFd, stdinFd, func(c, r uint16) {
			_ = cli.Resize(c, r)
		})
		defer stopResize()
	}

	inputActionCh := make(chan termEscapeAction, 1)
	go func() {
		filter := &termEscapeFilter{enabled: escapeEnabled && isTTY}
		buf := make([]byte, 4096)
		for {
			n, rErr := os.Stdin.Read(buf)
			if n > 0 {
				toSend, act := filter.Process(buf[:n])
				if len(toSend) > 0 {
					if wErr := cli.WriteInput(toSend); wErr != nil {
						return
					}
				}
				if act != termEscapeNone {
					select {
					case inputActionCh <- act:
					default:
					}
					return
				}
			}
			if rErr != nil {
				if rErr != io.EOF {
					return
				}
				// For non-TTY piped input, give remote output a brief window to flush.
				if !isTTY {
					return
				}
				return
			}
		}
	}()

	for {
		select {
		case act := <-inputActionCh:
			if act == termEscapeKill {
				_ = cli.Kill()
				restoreTTY()
				fmt.Fprintf(os.Stderr, "\n✅ 已结束%s会话 %s\n", termKind, cliInfo.SessionID)
				return
			}
			_ = cli.Detach()
			restoreTTY()
			if target.IsLocal {
				fmt.Fprintf(os.Stderr, "\n✅ 已分离本机终端（会话 %s 仍在后台运行，可用 `ldq term attach %s` 重连）\n",
					cliInfo.SessionID, cliInfo.SessionID)
			} else {
				fmt.Fprintf(os.Stderr, "\n✅ 已分离远程终端（会话 %s 仍在对端后台运行，可用 `ldq term attach %s %s` 重连）\n",
					cliInfo.SessionID, quoteShellArg(targetName), cliInfo.SessionID)
			}
			return

		case <-termCtx.Done():
			_ = cli.Detach()
			restoreTTY()
			fmt.Fprintf(os.Stderr, "\n已断开%s。\n", termKind)
			return

		case ev, ok := <-cli.Events():
			if !ok {
				restoreTTY()
				return
			}
			switch ev.Kind {
			case "data":
				if len(ev.Data) > 0 {
					outData := normalizeLegacyDefaultCursorSeq(ev.Data)
					modeTracker.Feed(outData)
					_, _ = os.Stdout.Write(outData)
				}
			case "exit":
				restoreTTY()
				fmt.Fprintf(os.Stderr, "\n[%s已退出, exitCode=%d]\n", termKind, ev.ExitCode)
				if ev.ExitCode != 0 {
					os.Exit(ev.ExitCode)
				}
				return
			case "closed":
				restoreTTY()
				if ev.Err != nil {
					fmt.Fprintf(os.Stderr, "\n⚠️ %s连接已断开: %v\n", termKind, ev.Err)
					os.Exit(1)
				}
				return
			}
		}
	}
}

func promptRemoteTerminalCredentials(prefillUser, defaultUser string) (string, string, error) {
	reader := bufio.NewReader(os.Stdin)
	def := strings.TrimSpace(prefillUser)
	if def == "" {
		def = strings.TrimSpace(defaultUser)
	}
	if def != "" {
		fmt.Fprintf(os.Stderr, "目标主机需要账户登录凭据，用户名 [%s]: ", def)
	} else {
		fmt.Fprint(os.Stderr, "目标主机需要账户登录凭据，用户名: ")
	}
	line, err := reader.ReadString('\n')
	if err != nil {
		return "", "", err
	}
	user := strings.TrimSpace(line)
	if user == "" {
		user = def
	}
	if user == "" {
		return "", "", errors.New("用户名不能为空")
	}
	fmt.Fprint(os.Stderr, "密码: ")
	pwBytes, err := term.ReadPassword(os.Stdin.Fd())
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", "", err
	}
	return user, string(pwBytes), nil
}
