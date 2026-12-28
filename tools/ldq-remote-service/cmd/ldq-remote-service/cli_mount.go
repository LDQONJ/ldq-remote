package main

import (
	"context"
	"encoding/json"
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
	switch runtime.GOOS {
	case "windows":
		fmt.Println(`LDQ 远程文件系统挂载管理（Windows 零驱动本地回环 WebDAV）

用法:
  mount <设备> [盘符] [options]                        挂载远端设备为本地盘符（默认自动选空闲盘符，如 Z:；Ctrl+C 自动卸载）
  mount run <设备> [盘符] [options]                    同上（前台运行）
  mount list                                           查看当前已挂载的 LDQ 本地 WebDAV 盘符
  umount <盘符>                                        手动卸载指定盘符（如 Z:）

常用选项:
  -remote <path>        仅挂载远端指定目录（如 D:\Work 或 /home/user；留空则挂载整台设备）
  -ro                   以只读模式挂载
  -mode <p2p|relay>     覆盖连接传输模式
  -cache-ttl <秒数>     目录与属性缓存秒数（默认 3）
  -cache-mb <MiB>       本地只读文件磁盘缓存上限（默认 256）

说明:
  • 无需安装 WinFsp 或管理员权限（仅绑定 127.0.0.1 随机端口与随机路径前缀）。
  • 默认受 Windows WebClient 单文件缓存 50 MiB 上限影响；如需重度随机写/大文件，后续可选装 WinFsp 后端。`)
	case "darwin":
		fmt.Println(`LDQ 远程文件系统挂载管理（macOS 零驱动本地回环 NFSv3，免内核扩展）

用法:
  mount <设备> [本地目录] [options]                    挂载远端设备到本地目录（默认 ~/ldq-mounts/<设备>；Ctrl+C 自动卸载）
  mount run <设备> [本地目录] [options]                同上（前台运行）
  mount list                                           查看当前已挂载的 LDQ 本地 NFSv3 目录
  umount <本地目录>                                    手动卸载指定挂载目录

常用选项:
  -remote <path>        仅挂载远端指定目录（如 D:\Work 或 /home/user；留空则挂载整台设备）
  -ro                   以只读模式挂载
  -mode <p2p|relay>     覆盖连接传输模式
  -cache-ttl <秒数>     目录与属性缓存秒数（默认 3）
  -cache-mb <MiB>       本地只读文件磁盘缓存上限（默认 256）

说明:
  • 无需安装 macFUSE 或降级系统安全性（仅绑定 127.0.0.1 随机端口，使用系统自带 mount_nfs）。`)
	default:
		fmt.Println(`LDQ 远程文件系统挂载管理（Linux 纯 Go FUSE，无需 CGO / 外置依赖）

用法:
  mount                                                查看所有已配置与活跃的远程挂载点
  mount <peer> [mountpoint] [options]                  挂载远端设备到本地目录（由后台服务托管，默认 /mnt/ldq/<设备>）
  mount list [-json]                                   列出所有远程挂载规则与实时连接状态
  mount run <peer> [mountpoint] [options]              前台临时挂载（Ctrl+C 自动卸载，不保存规则）
  mount add <peer> [mountpoint] [options]              添加后台持久化挂载规则（默认立即挂载）
  mount start <id|mountpoint|peer|序号>                启动并挂载指定规则
  mount stop <id|mountpoint|peer|序号|all>             卸载并停止指定挂载（别名: umount）
  mount enable <id|mountpoint|peer|序号>               启用该挂载的开机自动挂载
  mount disable <id|mountpoint|peer|序号>              关闭开机自动挂载并卸载
  mount remove <id|mountpoint|peer|序号>               卸载并删除该挂载规则

常用选项:
  -remote <path>        仅挂载远端指定目录（如 D:\Work 或 /home/user；留空则挂载整台设备）
  -ro                   以只读模式挂载
  -allow-other          允许本机其他非当前用户访问挂载点
  -autostart            开机自启时自动挂载（用于 add / 快捷挂载）
  -no-start             仅保存规则，暂不立即挂载（用于 add）
  -fg                   强制前台运行（等同于 mount run）
  -name <名称>          为挂载规则设置备注名称
  -mode <p2p|relay>     覆盖前台挂载的连接传输模式（用于 run / -fg）
  -cache-ttl <秒数>     目录与属性缓存秒数（默认 3，用于 run / -fg）
  -cache-mb <MiB>       本地只读文件磁盘缓存上限（默认 256，用于 run / -fg）

远端目录映射说明:
  • Windows 设备（未指定 -remote）: 挂载根目录自动列出 C / D / E 等磁盘目录
  • Linux / macOS 设备（未指定 -remote）: 挂载根目录对应远端 /
  • Android 设备（未指定 -remote）: 挂载根目录对应内部存储 (/storage/emulated/0)`)
	}
}

func runMountCmd(ctx context.Context, args []string) {
	if len(args) == 0 {
		runMountListCmd(nil)
		return
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "help", "-h", "--help":
		printMountUsage()
	case "list", "ls", "status":
		runMountListCmd(args[1:])
	case "run", "fg":
		runMountForegroundCmd(ctx, args[1:])
	case "add":
		runMountAddCmd(args[1:], false)
	case "start":
		runMountSimpleOpCmd("start", args[1:])
	case "stop", "umount", "unmount":
		runMountSimpleOpCmd("stop", args[1:])
	case "enable":
		runMountSimpleOpCmd("enable", args[1:])
	case "disable":
		runMountSimpleOpCmd("disable", args[1:])
	case "remove", "rm", "del", "delete":
		runMountSimpleOpCmd("remove", args[1:])
	default:
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			runMountForegroundCmd(ctx, args)
			return
		}
		// Shorthand: `ldq mount <peer> [mountpoint] [flags...]`
		// If -fg / -foreground is present, run in foreground; otherwise add/start via daemon.
		for _, a := range args {
			low := strings.ToLower(strings.TrimSpace(a))
			if low == "-fg" || low == "--fg" || low == "-foreground" || low == "--foreground" {
				runMountForegroundCmd(ctx, args)
				return
			}
		}
		runMountAddCmd(args, true)
	}
}

func runUmountCmd(args []string) {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || strings.EqualFold(args[0], "help"))) {
		if runtime.GOOS == "windows" {
			fmt.Println("用法: ldq umount <盘符>（如 Z:）")
		} else {
			fmt.Println("用法: ldq umount <id|mountpoint|peer|序号|all>")
		}
		return
	}
	if runtime.GOOS == "windows" {
		drive := strings.TrimRight(strings.TrimSpace(args[0]), `\/`)
		if len(drive) == 1 {
			drive += ":"
		}
		out, err := exec.Command("net", "use", drive, "/delete", "/y").CombinedOutput()
		if err != nil {
			log.Fatalf("卸载盘符 %s 失败: %s", drive, strings.Join(strings.Fields(string(out)), " "))
		}
		fmt.Printf("✅ 已卸载盘符 %s\n", drive)
		return
	}
	if runtime.GOOS == "darwin" {
		target := strings.TrimSpace(args[0])
		if out, err := exec.Command("umount", target).CombinedOutput(); err != nil {
			if fOut, fErr := exec.Command("diskutil", "unmount", "force", target).CombinedOutput(); fErr != nil {
				log.Fatalf("卸载 %s 失败: %s / %s", target, strings.Join(strings.Fields(string(out)), " "), strings.Join(strings.Fields(string(fOut)), " "))
			}
		}
		fmt.Printf("✅ 已卸载 %s\n", target)
		return
	}
	runMountSimpleOpCmd("stop", args)
}

func runMountListCmd(args []string) {
	if runtime.GOOS == "windows" {
		out, err := exec.Command("net", "use").CombinedOutput()
		if err != nil {
			log.Fatalf("查询已挂载盘符失败: %v", err)
		}
		found := false
		for _, ln := range strings.Split(string(out), "\n") {
			low := strings.ToLower(ln)
			if strings.Contains(low, "/ldq-") || strings.Contains(low, `\ldq-`) || strings.Contains(low, "davwwwroot") {
				fmt.Println(strings.TrimRight(ln, "\r"))
				found = true
			}
		}
		if !found {
			fmt.Println("当前暂无活跃的 LDQ 远程挂载盘。可执行 `ldq mount <设备> [盘符]`（如 `ldq mount 1 Z:`）。")
		}
		return
	}
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("mount").CombinedOutput()
		if err != nil {
			log.Fatalf("查询已挂载目录失败: %v", err)
		}
		found := false
		for _, ln := range strings.Split(string(out), "\n") {
			if strings.Contains(ln, "127.0.0.1:/") && strings.Contains(ln, "nfs") {
				fmt.Println(strings.TrimRight(ln, "\r"))
				found = true
			}
		}
		if !found {
			fmt.Println("当前暂无活跃的 LDQ 远程挂载目录。可执行 `ldq mount <设备> [目录]`。")
		}
		return
	}
	fs := flag.NewFlagSet("mount list", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	_ = fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	var mounts []tunnel.HeadlessMountStatus
	resp, err := tunnel.CallControlPipe(ctx, tunnel.StatusPipeName, tunnel.PipeRequest{
		Action: tunnel.PipeActionHeadlessMountStatus,
	})
	if err == nil && resp.OK {
		mounts = resp.HeadlessMounts
	} else {
		// Fallback to local file when service isn't running.
		cc := resolveControllerContext()
		peers, lErr := tunnel.LoadMountPeersForMode(cc.StateDir, cc.Source == tunnel.ControllerSourceHeadless)
		if lErr != nil {
			log.Fatalf("读取远程挂载列表失败: %v", lErr)
		}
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
					ReadOnly:             r.ReadOnly,
					AllowOther:           r.AllowOther,
					AutoStart:            r.AutoStart,
					Enabled:              r.Enabled,
					Mounted:              false,
					RemoteOS:             p.HostOS,
				})
			}
		}
		sort.Slice(mounts, func(i, j int) bool {
			if mounts[i].PeerName != mounts[j].PeerName {
				return mounts[i].PeerName < mounts[j].PeerName
			}
			return mounts[i].MountPoint < mounts[j].MountPoint
		})
	}

	if *asJSON {
		blob, _ := json.MarshalIndent(mounts, "", "  ")
		fmt.Println(string(blob))
		return
	}
	printHeadlessMountTable(mounts)
}

func printHeadlessMountTable(mounts []tunnel.HeadlessMountStatus) {
	if len(mounts) == 0 {
		fmt.Println("暂无远程挂载规则。可执行 `ldq mount <设备> [本地目录]` 挂载远端文件系统。")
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
		rows = append(rows, []string{
			fmt.Sprintf("%d", i+1),
			m.ID,
			m.PeerName,
			remoteShow,
			m.MountPoint,
			perm,
			auto,
			state,
			route,
		})
	}
	fmt.Print(formatAlignedTable(
		[]string{"序号", "规则ID", "设备", "远端路径", "本地挂载点", "权限", "自启", "状态", "线路"},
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
			fmt.Fprintf(os.Stderr, "✅ 已挂载「%s」(%s, %s) -> %s\n", info.PeerName, info.RemoteRoot, perm, actualMountPoint)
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

func runMountAddCmd(args []string, allowReuseExisting bool) {
	reordered := reorderFlagsBeforePositionals(args, map[string]bool{
		"remote": true,
		"name":   true,
	})
	fs := flag.NewFlagSet("mount add", flag.ExitOnError)
	remotePath := fs.String("remote", "", "远端起始目录（留空挂载整台设备）")
	readOnly := fs.Bool("ro", false, "以只读模式挂载")
	readOnlyLong := fs.Bool("read-only", false, "以只读模式挂载")
	allowOther := fs.Bool("allow-other", false, "允许其他本机用户访问挂载点")
	autoStart := fs.Bool("autostart", false, "开机自动挂载")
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

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rule := tunnel.MountRule{
		Name:       strings.TrimSpace(*name),
		RemotePath: strings.TrimSpace(*remotePath),
		MountPoint: strings.TrimSpace(mountPoint),
		ReadOnly:   ro,
		AllowOther: *allowOther,
		AutoStart:  *autoStart,
		Enabled:    true,
	}

	resp, err := callControlPipeChecked(ctx, tunnel.PipeRequest{
		Action: tunnel.PipeActionHeadlessMountOp,
		HeadlessMountOp: &tunnel.HeadlessMountOpRequest{
			Op:            "add",
			PeerSelector:  peerSel,
			Rule:          &rule,
			StartNow:      startNow,
			ReuseExisting: allowReuseExisting,
		},
	})
	if err != nil {
		log.Fatalf("添加/启动远程挂载失败: %v（如需免 sudo 直接前台挂载，可执行 `ldq mount run %s`）", err, quoteShellArg(peerSel))
	}
	if startNow {
		fmt.Println("✅ 远程文件系统已挂载（后台运行，可执行 `ldq umount <设备>` 卸载）")
	} else {
		fmt.Println("✅ 已保存远程挂载规则")
	}
	printHeadlessMountTable(resp.HeadlessMounts)
}

func runMountSimpleOpCmd(op string, args []string) {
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

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := callControlPipeChecked(ctx, tunnel.PipeRequest{
		Action: tunnel.PipeActionHeadlessMountOp,
		HeadlessMountOp: &tunnel.HeadlessMountOpRequest{
			Op:           reqOp,
			PeerSelector: peerSel,
			Selector:     sel,
			StartNow:     *startNow,
		},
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
		fmt.Println("✅ 已启用开机自动挂载")
	case "disable":
		fmt.Println("✅ 已关闭开机自动挂载并卸载")
	case "remove":
		fmt.Println("✅ 已卸载并删除远程挂载规则")
	}
	printHeadlessMountTable(resp.HeadlessMounts)
}
