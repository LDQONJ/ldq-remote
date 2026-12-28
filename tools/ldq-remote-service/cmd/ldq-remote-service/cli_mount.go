package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func printMountUsage() {
	var title, backendNote, targetHint string
	switch runtime.GOOS {
	case "windows":
		title = "LDQ 远程文件系统挂载管理（Windows 优先 WinFsp 原生挂载 / 自动降级 WebDAV）"
		targetHint = "[盘符]"
		backendNote = `  • 已安装 WinFsp 时自动优先使用 WinFsp 原生挂载（无 50 MB 缓存上限、显示远端真实磁盘容量）。
  • 未安装 WinFsp 时自动降级为零驱动本地回环 WebDAV（无需管理员权限，受 WebClient 50 MB 缓存上限影响）。`
	case "darwin":
		title = "LDQ 远程文件系统挂载管理（macOS 零驱动本地回环 NFSv3，免内核扩展）"
		targetHint = "[本地目录]"
		backendNote = `  • 无需安装 macFUSE 或降级系统安全性（仅绑定 127.0.0.1 随机端口，使用系统自带 mount_nfs）。`
	default:
		title = "LDQ 远程文件系统挂载管理（Linux 纯 Go FUSE，无需 CGO / 外置依赖）"
		targetHint = "[本地目录]"
		backendNote = `  • Windows 设备（未指定 -remote）: 挂载根目录自动列出 C / D / E 等磁盘目录
  • Linux / macOS 设备（未指定 -remote）: 挂载根目录对应远端 /
  • Android 设备（未指定 -remote）: 挂载根目录对应内部存储 (/storage/emulated/0)`
	}
	fmt.Printf(`%s

用法:
  mount                                                查看所有已配置与活跃的远程挂载点
  mount <设备> %s [options]                  挂载远端设备（桌面端/后台服务运行时自动后台托管并同步）
  mount list [-json]                                   列出所有远程挂载规则与实时连接状态
  mount run <设备> %s [options]              前台临时挂载（Ctrl+C 自动卸载，不保存规则）
  mount add <设备> %s [options]              添加后台持久化挂载规则（默认立即挂载）
  mount start <id|挂载点|设备|序号>                    启动并挂载指定规则
  mount stop <id|挂载点|设备|序号|all>                 卸载并停止指定挂载（别名: umount）
  mount enable <id|挂载点|设备|序号>                   启用该挂载的自动挂载
  mount disable <id|挂载点|设备|序号>                  关闭自动挂载并卸载
  mount remove <id|挂载点|设备|序号>                   卸载并删除该挂载规则
  umount <id|盘符|挂载点|设备|序号|all>                卸载指定挂载

常用选项:
  -remote <path>        仅挂载远端指定目录（如 D:\Work 或 /home/user；留空则挂载整台设备）
  -ro                   以只读模式挂载
  -allow-other          允许本机其他非当前用户访问挂载点（Linux）
  -autostart            启动时自动挂载（用于 add / 快捷挂载）
  -no-start             仅保存规则，暂不立即挂载（用于 add）
  -fg                   强制前台运行（等同于 mount run）
  -name <名称>          为挂载规则设置备注名称
  -mode <p2p|relay>     覆盖前台挂载的连接传输模式（用于 run / -fg）
  -cache-ttl <秒数>     目录与属性缓存秒数（默认 3，用于 run / -fg）
  -cache-mb <MiB>       本地只读文件磁盘缓存上限（默认 256，用于 run / -fg）

说明:
%s
  • 桌面端（LDQ远程）运行时，CLI 与设备详情卡片中的「磁盘挂载」磁贴实时双向同步。
`, title, targetHint, targetHint, targetHint, backendNote)
}

func buildOfflineMountStatuses(stateDir string, headless bool) ([]tunnel.HeadlessMountStatus, error) {
	peers, err := tunnel.LoadMountPeersForMode(stateDir, headless)
	if err != nil {
		return nil, err
	}
	var mounts []tunnel.HeadlessMountStatus
	for _, p := range peers {
		for _, r := range p.Mounts {
			mounts = append(mounts, tunnel.HeadlessMountStatus{
				ID:                   r.ID,
				PeerID:               p.ID,
				PeerName:             p.Name,
				PeerShortFingerprint: tunnel.ShortFingerprint(p.PeerCertFingerprint),
				Name:                 r.Name,
				RemotePath:           r.RemotePath,
				MountPoint:           r.MountPoint,
				AutoMountPoint:       strings.TrimSpace(r.MountPoint) == "",
				ReadOnly:             r.ReadOnly,
				AllowOther:           r.AllowOther,
				AutoStart:            r.AutoStart,
				Enabled:              r.Enabled,
				Mounted:              false,
				RemoteOS:             p.HostOS,
			})
		}
	}
	sort.SliceStable(mounts, func(i, j int) bool {
		if mounts[i].PeerName != mounts[j].PeerName {
			return mounts[i].PeerName < mounts[j].PeerName
		}
		if mounts[i].MountPoint != mounts[j].MountPoint {
			return mounts[i].MountPoint < mounts[j].MountPoint
		}
		return mounts[i].ID < mounts[j].ID
	})
	return mounts, nil
}

func mutateDesktopMountRulesOffline(stateDir string, req tunnel.HeadlessMountOpRequest) ([]tunnel.HeadlessMountStatus, error) {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	switch op {
	case "start", "stop", "stop_all":
		return nil, errors.New("LDQ远程 桌面端未运行，请先启动桌面端或使用 `ldq mount run <设备>` 前台挂载")
	case "add":
		if req.Rule == nil {
			return nil, errors.New("缺少挂载规则参数")
		}
		_, err := tunnel.MutateMountPeersForMode(stateDir, false, func(peers []tunnel.HeadlessPeerProfile) ([]tunnel.HeadlessPeerProfile, bool, error) {
			target, idx, rErr := tunnel.ResolveHeadlessPeer(peers, req.PeerSelector)
			if rErr != nil {
				return nil, false, rErr
			}
			nr := tunnel.NormalizeMountRuleForOS(*req.Rule, target.Name, runtime.GOOS)
			if vErr := tunnel.ValidateMountRuleForOS(nr, runtime.GOOS); vErr != nil {
				return nil, false, vErr
			}
			if nr.MountPoint != "" {
				for _, r := range target.Mounts {
					if strings.EqualFold(r.MountPoint, nr.MountPoint) {
						return nil, false, fmt.Errorf("本地挂载点已存在: %s", nr.MountPoint)
					}
				}
			}
			peers[idx].Mounts = append(peers[idx].Mounts, nr)
			return peers, true, nil
		})
		if err != nil {
			return nil, err
		}
		return buildOfflineMountStatuses(stateDir, false)
	case "enable", "disable", "remove":
		_, err := tunnel.MutateMountPeersForMode(stateDir, false, func(peers []tunnel.HeadlessPeerProfile) ([]tunnel.HeadlessPeerProfile, bool, error) {
			pi, ri, rErr := tunnel.ResolveSavedMountRule(peers, req.PeerSelector, req.Selector)
			if rErr != nil {
				return nil, false, rErr
			}
			switch op {
			case "enable":
				peers[pi].Mounts[ri].Enabled = true
				peers[pi].Mounts[ri].AutoStart = true
			case "disable":
				peers[pi].Mounts[ri].Enabled = false
				peers[pi].Mounts[ri].AutoStart = false
			case "remove":
				m := peers[pi].Mounts
				peers[pi].Mounts = append(m[:ri], m[ri+1:]...)
			}
			return peers, true, nil
		})
		if err != nil {
			return nil, err
		}
		return buildOfflineMountStatuses(stateDir, false)
	default:
		return nil, fmt.Errorf("未知磁盘挂载操作: %s", req.Op)
	}
}

func execMountOp(ctx context.Context, req tunnel.HeadlessMountOpRequest) (statuses []tunnel.HeadlessMountStatus, live bool, err error) {
	cc := resolveControllerContext()
	if cc.Source == tunnel.ControllerSourceDesktop {
		if bridgeAddr, ok := resolveDesktopGUIBridge(ctx); ok {
			cCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
			resp, bErr := tunnel.CallDesktopCLIBridgeAt(cCtx, bridgeAddr, tunnel.DesktopCLIBridgeRequest{
				Action:  "mount_op",
				MountOp: &req,
			})
			cancel()
			return resp.MountStatuses, true, bErr
		}
		off, oErr := mutateDesktopMountRulesOffline(cc.StateDir, req)
		return off, false, oErr
	}
	cCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	resp, cErr := callControlPipeChecked(cCtx, tunnel.PipeRequest{
		Action:          tunnel.PipeActionHeadlessMountOp,
		HeadlessMountOp: &req,
	})
	cancel()
	if cErr != nil {
		return nil, false, cErr
	}
	return resp.HeadlessMounts, true, nil
}

func printUnmanagedOSMounts() {
	switch runtime.GOOS {
	case "windows":
		out, err := exec.Command("net", "use").CombinedOutput()
		if err != nil {
			return
		}
		var lines []string
		for _, ln := range strings.Split(string(out), "\n") {
			low := strings.ToLower(ln)
			if strings.Contains(low, "/ldq-") || strings.Contains(low, `\ldq-`) || strings.Contains(low, "davwwwroot") {
				lines = append(lines, strings.TrimRight(ln, "\r"))
			}
		}
		if len(lines) > 0 {
			fmt.Println("\n当前系统活跃的 LDQ WebDAV 盘符:")
			for _, ln := range lines {
				fmt.Println("  " + ln)
			}
		}
	case "darwin":
		out, err := exec.Command("mount").CombinedOutput()
		if err != nil {
			return
		}
		var lines []string
		for _, ln := range strings.Split(string(out), "\n") {
			if strings.Contains(ln, "127.0.0.1:/") && strings.Contains(ln, "nfs") {
				lines = append(lines, strings.TrimRight(ln, "\r"))
			}
		}
		if len(lines) > 0 {
			fmt.Println("\n当前系统活跃的 LDQ NFSv3 目录:")
			for _, ln := range lines {
				fmt.Println("  " + ln)
			}
		}
	}
}

func runMountCmd(ctx context.Context, args []string) {
	if len(args) == 0 {
		runMountListCmd(ctx, nil)
		return
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "help", "-h", "--help":
		printMountUsage()
	case "list", "ls", "status":
		runMountListCmd(ctx, args[1:])
	case "run", "fg":
		runMountForegroundCmd(ctx, args[1:])
	case "add":
		runMountAddCmd(ctx, args[1:], false)
	case "start":
		runMountSimpleOpCmd(ctx, "start", args[1:])
	case "stop", "umount", "unmount":
		runMountSimpleOpCmd(ctx, "stop", args[1:])
	case "enable":
		runMountSimpleOpCmd(ctx, "enable", args[1:])
	case "disable":
		runMountSimpleOpCmd(ctx, "disable", args[1:])
	case "remove", "rm", "del", "delete":
		runMountSimpleOpCmd(ctx, "remove", args[1:])
	default:
		// Shorthand: `ldq mount <peer> [mountpoint] [flags...]`
		// If -fg / -foreground is present, run in foreground.
		for _, a := range args {
			low := strings.ToLower(strings.TrimSpace(a))
			if low == "-fg" || low == "--fg" || low == "-foreground" || low == "--foreground" {
				runMountForegroundCmd(ctx, args)
				return
			}
		}
		cc := resolveControllerContext()
		if cc.Source == tunnel.ControllerSourceDesktop {
			if _, ok := resolveDesktopGUIBridge(ctx); ok {
				runMountAddCmd(ctx, args, true)
				return
			}
			if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
				runMountForegroundCmd(ctx, args)
				return
			}
		}
		runMountAddCmd(ctx, args, true)
	}
}

func directOSUnmount(target string) error {
	if runtime.GOOS == "windows" {
		drive := strings.TrimRight(strings.TrimSpace(target), `\/`)
		if len(drive) == 1 {
			drive += ":"
		}
		out, err := exec.Command("net", "use", drive, "/delete", "/y").CombinedOutput()
		if err != nil {
			return fmt.Errorf("卸载盘符 %s 失败: %s", drive, strings.Join(strings.Fields(string(out)), " "))
		}
		fmt.Printf("✅ 已卸载盘符 %s\n", drive)
		return nil
	}
	if runtime.GOOS == "darwin" {
		mp := strings.TrimSpace(target)
		if out, err := exec.Command("umount", mp).CombinedOutput(); err != nil {
			if fOut, fErr := exec.Command("diskutil", "unmount", "force", mp).CombinedOutput(); fErr != nil {
				return fmt.Errorf("卸载 %s 失败: %s / %s", mp, strings.Join(strings.Fields(string(out)), " "), strings.Join(strings.Fields(string(fOut)), " "))
			}
		}
		fmt.Printf("✅ 已卸载 %s\n", mp)
		return nil
	}
	return errors.New("未找到匹配的远程挂载规则")
}

func runUmountCmd(ctx context.Context, args []string) {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || strings.EqualFold(args[0], "help"))) {
		if runtime.GOOS == "windows" {
			fmt.Println("用法: ldq umount <id|盘符|设备|序号|all>（如 Z: 或 1）")
		} else {
			fmt.Println("用法: ldq umount <id|挂载点|设备|序号|all>")
		}
		return
	}
	cc := resolveControllerContext()
	if cc.Source == tunnel.ControllerSourceDesktop {
		target := strings.TrimSpace(args[0])
		if _, ok := resolveDesktopGUIBridge(ctx); ok {
			reqOp := "stop"
			sel := target
			if strings.EqualFold(target, "all") {
				reqOp = "stop_all"
				sel = ""
			}
			statuses, _, err := execMountOp(ctx, tunnel.HeadlessMountOpRequest{
				Op:       reqOp,
				Selector: sel,
			})
			if err == nil {
				if reqOp == "stop_all" {
					fmt.Println("✅ 已卸载全部后台远程挂载")
				} else {
					fmt.Println("✅ 远程挂载已卸载")
				}
				printHeadlessMountTable(statuses)
				return
			}
			if reqOp == "stop" && (runtime.GOOS == "windows" || runtime.GOOS == "darwin") {
				if uErr := directOSUnmount(target); uErr == nil {
					return
				}
			}
			log.Fatalf("卸载失败: %v", err)
		}
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			if err := directOSUnmount(target); err != nil {
				log.Fatalf("%v", err)
			}
			return
		}
	}
	runMountSimpleOpCmd(ctx, "stop", args)
}

func runMountListCmd(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("mount list", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	_ = fs.Parse(args)

	cc := resolveControllerContext()
	var (
		mounts      []tunnel.HeadlessMountStatus
		liveFromGUI bool
	)
	if cc.Source == tunnel.ControllerSourceDesktop {
		if bridgeAddr, ok := resolveDesktopGUIBridge(ctx); ok {
			qCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			resp, bErr := tunnel.CallDesktopCLIBridgeAt(qCtx, bridgeAddr, tunnel.DesktopCLIBridgeRequest{
				Action: "mount_status",
			})
			cancel()
			if bErr == nil {
				mounts = resp.MountStatuses
				liveFromGUI = true
			}
		}
		if !liveFromGUI {
			off, oErr := buildOfflineMountStatuses(cc.StateDir, false)
			if oErr != nil {
				log.Fatalf("读取远程挂载列表失败: %v", oErr)
			}
			mounts = off
		}
	} else {
		qCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		resp, err := tunnel.CallControlPipe(qCtx, tunnel.StatusPipeName, tunnel.PipeRequest{
			Action: tunnel.PipeActionHeadlessMountStatus,
		})
		cancel()
		if err == nil && resp.OK {
			mounts = resp.HeadlessMounts
		} else {
			off, oErr := buildOfflineMountStatuses(cc.StateDir, true)
			if oErr != nil {
				log.Fatalf("读取远程挂载列表失败: %v", oErr)
			}
			mounts = off
		}
	}

	if *asJSON {
		blob, _ := json.MarshalIndent(mounts, "", "  ")
		fmt.Println(string(blob))
		return
	}
	printHeadlessMountTable(mounts)
	if cc.Source == tunnel.ControllerSourceDesktop && !liveFromGUI {
		printUnmanagedOSMounts()
		if len(mounts) > 0 {
			fmt.Println("提示: LDQ远程 桌面端未运行，以上为已保存规则；启动桌面端后可实时联动，或用 `ldq mount run <设备>` 前台运行。")
		}
	}
}

func formatMountSpaceShort(n uint64) string {
	const (
		kb = 1024.0
		mb = kb * 1024.0
		gb = mb * 1024.0
		tb = gb * 1024.0
	)
	f := float64(n)
	switch {
	case f >= tb:
		return fmt.Sprintf("%.2fT", f/tb)
	case f >= 100*gb:
		return fmt.Sprintf("%.0fG", f/gb)
	case f >= gb:
		return fmt.Sprintf("%.1fG", f/gb)
	case f >= mb:
		return fmt.Sprintf("%.0fM", f/mb)
	case f >= kb:
		return fmt.Sprintf("%.0fK", f/kb)
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func formatMountSpacePair(total, free uint64) string {
	if total == 0 {
		return "-"
	}
	var used uint64
	if free < total {
		used = total - free
	}
	return formatMountSpaceShort(used) + "/" + formatMountSpaceShort(total)
}

func printHeadlessMountTable(mounts []tunnel.HeadlessMountStatus) {
	if len(mounts) == 0 {
		fmt.Println("暂无远程挂载规则。可执行 `ldq mount <设备> [盘符/目录]` 挂载远端文件系统。")
		return
	}
	rows := make([][]string, 0, len(mounts))
	for i, m := range mounts {
		remoteShow := m.RemotePath
		if remoteShow == "" {
			if strings.EqualFold(m.RemoteOS, "windows") {
				remoteShow = "全部磁盘"
			} else if strings.EqualFold(m.RemoteOS, "android") {
				remoteShow = "内部存储"
			} else {
				remoteShow = "/"
			}
		}
		mpShow := m.MountPoint
		if mpShow == "" {
			if runtime.GOOS == "windows" {
				mpShow = "自动盘符"
			} else {
				mpShow = "默认目录"
			}
		}
		perm := "读写"
		if m.ReadOnly {
			perm = "只读"
		}
		auto := "关"
		if m.AutoStart && m.Enabled {
			auto = "开"
		}
		state := "未挂载"
		switch {
		case m.Mounted && m.Connected:
			state = "已挂载"
		case m.Mounted && !m.Connected:
			state = "重连中"
		case m.Connecting:
			state = "连接中"
		case m.Error != "":
			state = "异常: " + m.Error
		}
		route := "-"
		if m.Connected {
			rLbl := formatRouteLabelShort(m.ActiveRoute)
			if rLbl == "" {
				rLbl = m.ModeLabel
			}
			if m.RttMs > 0 {
				route = fmt.Sprintf("%s %.0fms", rLbl, m.RttMs)
			} else if rLbl != "" {
				route = rLbl
			}
		}
		space := "-"
		if m.Mounted && m.TotalBytes > 0 {
			space = formatMountSpacePair(m.TotalBytes, m.FreeBytes)
		}
		rows = append(rows, []string{
			fmt.Sprintf("%d", i+1),
			m.ID,
			m.PeerName,
			remoteShow,
			mpShow,
			perm,
			auto,
			state,
			space,
			route,
		})
	}
	fmt.Print(formatAlignedTable(
		[]string{"序号", "规则ID", "设备", "远端路径", "本地挂载点", "权限", "自启", "状态", "空间", "线路"},
		rows,
	))
}

func runMountForegroundCmd(ctx context.Context, args []string) {
	reordered := reorderFlagsBeforePositionals(args, map[string]bool{
		"remote":    true,
		"mode":      true,
		"cache-ttl": true,
		"cache-mb":  true,
		"name":      true,
	})
	fs := flag.NewFlagSet("mount run", flag.ExitOnError)
	remotePath := fs.String("remote", "", "远端起始目录（留空挂载整台设备）")
	readOnly := fs.Bool("ro", false, "以只读模式挂载")
	readOnlyLong := fs.Bool("read-only", false, "以只读模式挂载")
	allowOther := fs.Bool("allow-other", false, "允许其他本机用户访问挂载点")
	modeOverride := fs.String("mode", "", "覆盖传输模式 (p2p|relay)")
	cacheTTLSec := fs.Int("cache-ttl", 3, "目录/属性缓存秒数")
	cacheMiB := fs.Int("cache-mb", 256, "本地只读磁盘缓存上限 (MiB)")
	_ = fs.Bool("fg", true, "前台运行")
	_ = fs.Bool("foreground", true, "前台运行")
	_ = fs.String("name", "", "备注名称（前台模式忽略）")
	_ = fs.Parse(reordered)

	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "用法: ldq mount run <peer> [mountpoint] [-remote <path>] [-ro] [-allow-other]")
		os.Exit(2)
	}
	peerSel := fs.Arg(0)
	mountPoint := ""
	if fs.NArg() >= 2 {
		mountPoint = fs.Arg(1)
	}

	peer, stateDir, disableOverlay, err := loadFullPeerForDial(ctx, peerSel)
	if err != nil {
		log.Fatalf("加载目标设备失败: %v", err)
	}
	if mountPoint == "" && runtime.GOOS != "windows" {
		mountPoint = tunnel.DefaultMountPointForPeer(peer.Name)
	}
	ro := *readOnly || *readOnlyLong

	actualMountPoint := mountPoint
	if actualMountPoint == "" {
		fmt.Fprintf(os.Stderr, "⏳ 正在连接「%s」并自动选择空闲盘符挂载 ...\n", peer.Name)
	} else {
		fmt.Fprintf(os.Stderr, "⏳ 正在连接「%s」并挂载到 %s ...\n", peer.Name, actualMountPoint)
	}
	unmountReported := false
	err = tunnel.RunForegroundRemoteMount(ctx, tunnel.ForegroundMountOptions{
		Peer:            peer,
		StateDir:        stateDir,
		ModeOverride:    *modeOverride,
		DisableOverlay:  disableOverlay,
		RemotePath:      strings.TrimSpace(*remotePath),
		MountPoint:      mountPoint,
		ReadOnly:        ro,
		AllowOther:      *allowOther,
		CacheTTL:        time.Duration(max(1, *cacheTTLSec)) * time.Second,
		DiskCacheMaxMiB: *cacheMiB,
		OnReady: func(info tunnel.ForegroundMountReadyInfo) {
			if info.MountPoint != "" {
				actualMountPoint = info.MountPoint
			}
			perm := "读写"
			if info.ReadOnly {
				perm = "只读"
			}
			backendTag := ""
			switch strings.ToLower(strings.TrimSpace(info.Backend)) {
			case "winfsp":
				backendTag = " [WinFsp]"
			case "webdav":
				backendTag = " [WebDAV]"
			case "nfsv3":
				backendTag = " [NFSv3]"
			case "fuse":
				backendTag = " [FUSE]"
			}
			fmt.Fprintf(os.Stderr, "✅ 已挂载「%s」(%s, %s)%s -> %s\n", info.PeerName, info.RemoteRoot, perm, backendTag, actualMountPoint)
			if len(info.Drives) > 0 {
				fmt.Fprintf(os.Stderr, "   可用磁盘目录: %s\n", strings.Join(info.Drives, ", "))
			}
			fmt.Fprintln(os.Stderr, "   前台运行中，按 Ctrl+C 自动安全卸载并退出。")
		},
		OnUnmounting: func() {
			// Put a newline after echoed ^C so subsequent log lines start cleanly at column 0.
			fmt.Fprintln(os.Stderr)
		},
		OnUnmounted: func(lazy bool) {
			unmountReported = true
			if lazy {
				fmt.Fprintf(os.Stderr, "✅ 已延迟卸载 %s（仍有程序打开该目录，关闭相关窗口后将自动回收）。\n", actualMountPoint)
			} else {
				fmt.Fprintf(os.Stderr, "✅ 已安全卸载 %s。\n", actualMountPoint)
			}
		},
	})
	if err != nil {
		log.Fatalf("远程挂载失败: %v", err)
	}
	if !unmountReported {
		fmt.Fprintf(os.Stderr, "\n✅ 已安全卸载 %s。\n", actualMountPoint)
	}
}

func runMountAddCmd(ctx context.Context, args []string, allowReuseExisting bool) {
	reordered := reorderFlagsBeforePositionals(args, map[string]bool{
		"remote": true,
		"name":   true,
	})
	fs := flag.NewFlagSet("mount add", flag.ExitOnError)
	remotePath := fs.String("remote", "", "远端起始目录（留空挂载整台设备）")
	readOnly := fs.Bool("ro", false, "以只读模式挂载")
	readOnlyLong := fs.Bool("read-only", false, "以只读模式挂载")
	allowOther := fs.Bool("allow-other", false, "允许其他本机用户访问挂载点")
	autoStart := fs.Bool("autostart", false, "启动时自动挂载")
	noStart := fs.Bool("no-start", false, "仅添加规则，暂不立即挂载")
	startFlag := fs.Bool("start", true, "添加后立即挂载")
	name := fs.String("name", "", "挂载规则备注名称")
	_ = fs.Parse(reordered)

	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "用法: ldq mount add <peer> [mountpoint] [-remote <path>] [-ro] [-allow-other] [-autostart]")
		os.Exit(2)
	}
	peerSel := fs.Arg(0)
	mountPoint := ""
	if fs.NArg() >= 2 {
		mountPoint = fs.Arg(1)
	}
	startNow := *startFlag && !*noStart
	ro := *readOnly || *readOnlyLong

	rule := tunnel.MountRule{
		Name:       strings.TrimSpace(*name),
		RemotePath: strings.TrimSpace(*remotePath),
		MountPoint: strings.TrimSpace(mountPoint),
		ReadOnly:   ro,
		AllowOther: *allowOther,
		AutoStart:  *autoStart,
		Enabled:    true,
	}

	statuses, live, err := execMountOp(ctx, tunnel.HeadlessMountOpRequest{
		Op:            "add",
		PeerSelector:  peerSel,
		Rule:          &rule,
		StartNow:      startNow,
		ReuseExisting: allowReuseExisting,
	})
	if err != nil {
		log.Fatalf("添加/启动远程挂载失败: %v（如需前台临时挂载，可执行 `ldq mount run %s`）", err, quoteShellArg(peerSel))
	}
	if live && startNow {
		fmt.Println("✅ 远程文件系统已挂载（后台运行，已同步到桌面端/服务；可执行 `ldq umount <设备>` 卸载）")
	} else if !live {
		fmt.Println("✅ 已保存远程挂载规则（LDQ远程 桌面端未运行，启动桌面端后可开启或用 `ldq mount run` 前台挂载）")
	} else {
		fmt.Println("✅ 已保存远程挂载规则")
	}
	printHeadlessMountTable(statuses)
}

func runMountSimpleOpCmd(ctx context.Context, op string, args []string) {
	fs := flag.NewFlagSet("mount "+op, flag.ExitOnError)
	startNow := fs.Bool("start", true, "启用时立即挂载")
	_ = fs.Parse(reorderFlagsBeforePositionals(args, nil))

	if fs.NArg() < 1 {
		fmt.Fprintf(os.Stderr, "用法: ldq mount %s <id|mountpoint|peer|序号>\n", op)
		os.Exit(2)
	}
	sel := strings.TrimSpace(fs.Arg(0))
	peerSel := ""
	if fs.NArg() >= 2 {
		peerSel = sel
		sel = strings.TrimSpace(fs.Arg(1))
	}

	reqOp := op
	if op == "stop" && strings.EqualFold(sel, "all") {
		reqOp = "stop_all"
		sel = ""
	}

	statuses, live, err := execMountOp(ctx, tunnel.HeadlessMountOpRequest{
		Op:           reqOp,
		PeerSelector: peerSel,
		Selector:     sel,
		StartNow:     *startNow,
	})
	if err != nil {
		log.Fatalf("执行 mount %s 失败: %v", op, err)
	}
	switch reqOp {
	case "start":
		fmt.Println("✅ 远程挂载已启动")
	case "stop":
		fmt.Println("✅ 远程挂载已卸载")
	case "stop_all":
		fmt.Println("✅ 已卸载全部后台远程挂载")
	case "enable":
		if live {
			fmt.Println("✅ 已启用自动挂载")
		} else {
			fmt.Println("✅ 已保存自动挂载设置（桌面端启动后生效）")
		}
	case "disable":
		if live {
			fmt.Println("✅ 已关闭自动挂载并卸载")
		} else {
			fmt.Println("✅ 已保存关闭自动挂载（桌面端未运行）")
		}
	case "remove":
		if live {
			fmt.Println("✅ 已卸载并删除远程挂载规则")
		} else {
			fmt.Println("✅ 已删除远程挂载规则（桌面端未运行）")
		}
	}
	printHeadlessMountTable(statuses)
}
