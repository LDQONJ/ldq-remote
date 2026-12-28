package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

type unifiedDevice struct {
	Peer    *tunnel.HeadlessPeerSummary
	Client  *tunnel.AuthorizedClientInfo
	Forward *tunnel.HeadlessForwardPeerStatus
	Role    string // "双向" | "仅被控" | "仅主控"
}

func (d unifiedDevice) DisplayName() string {
	if d.Peer != nil && strings.TrimSpace(d.Peer.Name) != "" {
		return strings.TrimSpace(d.Peer.Name)
	}
	if d.Client != nil && strings.TrimSpace(d.Client.Name) != "" {
		return strings.TrimSpace(d.Client.Name)
	}
	if d.Peer != nil && strings.TrimSpace(d.Peer.TunnelRoom) != "" {
		return strings.TrimSpace(d.Peer.TunnelRoom)
	}
	return "(未命名)"
}

func (d unifiedDevice) OSLabel(pr *tunnel.HostProbeResult) string {
	if d.Peer != nil {
		hostOS := d.Peer.HostOS
		headless := d.Peer.HostHeadless
		if pr != nil && (pr.HostOS != "" || pr.Headless) {
			hostOS = pr.HostOS
			headless = pr.Headless || headless
		}
		return formatHostOSLabel(hostOS, headless)
	}
	if d.Client != nil {
		if t := strings.TrimSpace(d.Client.EffectiveDeviceType); t != "" {
			return t
		}
		if t := strings.TrimSpace(d.Client.DeviceType); t != "" {
			return t
		}
	}
	return "-"
}

// mergeUnifiedDevices merges outbound peer profiles and inbound authorized client records
// by exact 64-hex host/client fingerprint links (never merging solely by display name).
func mergeUnifiedDevices(
	peers []tunnel.HeadlessPeerSummary,
	clients []tunnel.AuthorizedClientInfo,
	fwdByID map[string]tunnel.HeadlessForwardPeerStatus,
) []unifiedDevice {
	out := make([]unifiedDevice, 0, len(peers)+len(clients))
	byHostFP := make(map[string]int, len(peers))
	byCliFP := make(map[string]int, len(peers))

	for i := range peers {
		p := peers[i]
		idx := len(out)
		dev := unifiedDevice{
			Peer: &p,
			Role: "仅被控",
		}
		if fw, ok := fwdByID[p.ID]; ok {
			fwCopy := fw
			dev.Forward = &fwCopy
		}
		out = append(out, dev)
		if hfp := tunnel.NormalizeFingerprint(p.PeerCertFingerprint); len(hfp) == 64 {
			if _, exists := byHostFP[hfp]; !exists {
				byHostFP[hfp] = idx
			}
		}
		if cfp := tunnel.NormalizeFingerprint(p.PeerClientFingerprint); len(cfp) == 64 {
			if _, exists := byCliFP[cfp]; !exists {
				byCliFP[cfp] = idx
			}
		}
	}

	for i := range clients {
		c := clients[i]
		matchedIdx := -1
		if peerHostFP := tunnel.NormalizeFingerprint(c.PeerHostFingerprint); len(peerHostFP) == 64 {
			if idx, ok := byHostFP[peerHostFP]; ok && out[idx].Client == nil {
				matchedIdx = idx
			}
		}
		if matchedIdx < 0 {
			if cfp := tunnel.NormalizeFingerprint(c.Fingerprint); len(cfp) == 64 {
				if idx, ok := byCliFP[cfp]; ok && out[idx].Client == nil {
					matchedIdx = idx
				}
			}
		}
		if matchedIdx >= 0 {
			cCopy := c
			out[matchedIdx].Client = &cCopy
			out[matchedIdx].Role = "双向"
			continue
		}
		cCopy := c
		out = append(out, unifiedDevice{
			Client: &cCopy,
			Role:   "仅主控",
		})
	}
	return out
}

func resolveUnifiedDevice(devs []unifiedDevice, selector string) (unifiedDevice, int, error) {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return unifiedDevice{}, -1, errors.New("请指定设备序号、名称或指纹前缀")
	}
	if len(devs) == 0 {
		return unifiedDevice{}, -1, errors.New("当前暂无已配对设备")
	}
	if idx, err := strconv.Atoi(sel); err == nil && idx >= 1 && idx <= len(devs) {
		return devs[idx-1], idx - 1, nil
	}
	for i, d := range devs {
		if d.Peer != nil && strings.EqualFold(strings.TrimSpace(d.Peer.ID), sel) {
			return d, i, nil
		}
	}
	normHex := tunnel.NormalizeFingerprint(sel)
	if len(normHex) == 64 {
		for i, d := range devs {
			if matchesDeviceFullFP(d, normHex) {
				return d, i, nil
			}
		}
	}
	var exact []int
	for i, d := range devs {
		if matchesDeviceExactName(d, sel) {
			exact = append(exact, i)
		}
	}
	if len(exact) == 1 {
		return devs[exact[0]], exact[0], nil
	}
	if len(exact) > 1 {
		return unifiedDevice{}, -1, formatAmbiguousDeviceError(devs, exact, "匹配到多个同名设备，请使用序号或更长的指纹前缀")
	}

	lowerSel := strings.ToLower(sel)
	var prefix []int
	for i, d := range devs {
		if matchesDevicePrefix(d, lowerSel, normHex) {
			prefix = append(prefix, i)
		}
	}
	if len(prefix) == 1 {
		return devs[prefix[0]], prefix[0], nil
	}
	if len(prefix) > 1 {
		return unifiedDevice{}, -1, formatAmbiguousDeviceError(devs, prefix, "匹配到多个设备，请使用序号或更长的指纹前缀")
	}
	return unifiedDevice{}, -1, fmt.Errorf("未找到匹配的设备: %q", sel)
}

func matchesDeviceFullFP(d unifiedDevice, normHex string) bool {
	if d.Peer != nil {
		if tunnel.NormalizeFingerprint(d.Peer.PeerCertFingerprint) == normHex ||
			tunnel.NormalizeFingerprint(d.Peer.PeerClientFingerprint) == normHex {
			return true
		}
	}
	if d.Client != nil {
		if tunnel.NormalizeFingerprint(d.Client.Fingerprint) == normHex ||
			tunnel.NormalizeFingerprint(d.Client.PeerHostFingerprint) == normHex {
			return true
		}
	}
	return false
}

func matchesDeviceExactName(d unifiedDevice, sel string) bool {
	if d.Peer != nil {
		if strings.EqualFold(strings.TrimSpace(d.Peer.Name), sel) ||
			strings.EqualFold(strings.TrimSpace(d.Peer.TunnelRoom), sel) {
			return true
		}
	}
	if d.Client != nil && strings.EqualFold(strings.TrimSpace(d.Client.Name), sel) {
		return true
	}
	return false
}

func matchesDevicePrefix(d unifiedDevice, lowerSel, normHex string) bool {
	if len(normHex) >= 6 {
		if d.Peer != nil {
			if strings.HasPrefix(tunnel.NormalizeFingerprint(d.Peer.PeerCertFingerprint), normHex) ||
				strings.HasPrefix(tunnel.NormalizeFingerprint(d.Peer.PeerClientFingerprint), normHex) {
				return true
			}
		}
		if d.Client != nil {
			if strings.HasPrefix(tunnel.NormalizeFingerprint(d.Client.Fingerprint), normHex) ||
				strings.HasPrefix(tunnel.NormalizeFingerprint(d.Client.PeerHostFingerprint), normHex) {
				return true
			}
		}
	}
	if d.Peer != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(d.Peer.Name)), lowerSel) {
		return true
	}
	if d.Client != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(d.Client.Name)), lowerSel) {
		return true
	}
	return false
}

func formatAmbiguousDeviceError(devs []unifiedDevice, indices []int, prefix string) error {
	hints := make([]string, 0, len(indices))
	for _, idx := range indices {
		d := devs[idx]
		fp := ""
		if d.Peer != nil && d.Peer.PeerCertFingerprint != "" {
			fp = tunnel.ShortFingerprint(d.Peer.PeerCertFingerprint)
		} else if d.Client != nil && d.Client.Fingerprint != "" {
			fp = tunnel.ShortFingerprint(d.Client.Fingerprint)
		}
		if fp != "" {
			hints = append(hints, fmt.Sprintf("%d:%s (%s)", idx+1, d.DisplayName(), fp))
		} else {
			hints = append(hints, fmt.Sprintf("%d:%s", idx+1, d.DisplayName()))
		}
	}
	return fmt.Errorf("%s: %s", prefix, strings.Join(hints, ", "))
}

func formatInboundPermSummary(c *tunnel.AuthorizedClientInfo) string {
	if c == nil {
		return "-"
	}
	if c.ControlDenied {
		return "禁止"
	}
	parts := []string{"控"}
	if !c.IdleAccessDenied {
		parts = append(parts, "文")
	}
	if c.IdleTerminalAllowed {
		parts = append(parts, "终")
	}
	return strings.Join(parts, "·")
}

func formatOutboundPermSummary(pr *tunnel.HostProbeResult) string {
	if pr == nil || !pr.Online {
		return "-"
	}
	if pr.ControlDenied {
		return "禁止"
	}
	var parts []string
	if !pr.IdleAccessDenied {
		parts = append(parts, "文")
	}
	if pr.IdleTerminalAllowed {
		parts = append(parts, "终")
	}
	if len(parts) == 0 {
		return "无"
	}
	return strings.Join(parts, "·")
}

type loadedDevicesState struct {
	cc      controllerContext
	devices []unifiedDevice
	peers   []tunnel.HeadlessPeerProfile // populated when readable locally
	fwdByID map[string]tunnel.HeadlessForwardPeerStatus
}

func loadUnifiedDevicesState(ctx context.Context) (loadedDevicesState, error) {
	cc := resolveControllerContext()
	res := loadedDevicesState{
		cc:      cc,
		fwdByID: make(map[string]tunnel.HeadlessForwardPeerStatus),
	}

	var peerSummaries []tunnel.HeadlessPeerSummary
	if cc.Source == tunnel.ControllerSourceDesktop {
		fullPeers, err := tunnel.LoadDesktopClientPeers(cc.StateDir)
		if err != nil {
			return res, fmt.Errorf("读取桌面端设备列表失败 (%s): %w", tunnel.DesktopClientProfilesFilePath(cc.StateDir), err)
		}
		res.peers = fullPeers
		peerSummaries = make([]tunnel.HeadlessPeerSummary, 0, len(fullPeers))
		for _, p := range fullPeers {
			peerSummaries = append(peerSummaries, tunnel.RedactHeadlessPeerSummary(p))
		}
	} else {
		qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		resp, pipeErr := callHeadlessReadPipe(qCtx, tunnel.PipeRequest{Action: tunnel.PipeActionHeadlessPeersList})
		fwdResp, _ := callHeadlessReadPipe(qCtx, tunnel.PipeRequest{Action: tunnel.PipeActionHeadlessForwardStatus})
		cancel()

		if pipeErr == nil {
			peerSummaries = resp.HeadlessPeers
		} else if diskPeers, dErr := tunnel.LoadHeadlessPeers(cc.StateDir); dErr == nil {
			res.peers = diskPeers
			peerSummaries = make([]tunnel.HeadlessPeerSummary, 0, len(diskPeers))
			for _, p := range diskPeers {
				peerSummaries = append(peerSummaries, tunnel.RedactHeadlessPeerSummary(p))
			}
		} else if cc.Status == nil {
			return res, fmt.Errorf("读取设备列表失败: %w", pipeErr)
		}

		for _, f := range fwdResp.HeadlessForwards {
			res.fwdByID[f.PeerID] = f
		}
		if len(res.peers) == 0 {
			if fullPeers, err := tunnel.LoadHeadlessPeers(cc.StateDir); err == nil {
				res.peers = fullPeers
			}
		}
	}

	var clients []tunnel.AuthorizedClientInfo
	if cc.Status != nil {
		clients = cc.Status.AuthorizedClients
	}
	res.devices = mergeUnifiedDevices(peerSummaries, clients, res.fwdByID)
	return res, nil
}

type deviceListEntry struct {
	Index    int // 1-based stable index in state.devices
	Device   unifiedDevice
	Probe    *tunnel.HostProbeResult
	Tunnel   *tunnel.DesktopCLITunnelSummary
	IsActive bool
	IsProbed bool
	IsOnline bool
}

func (e deviceListEntry) isOffline() bool {
	return e.IsProbed && !e.IsOnline
}

func (e deviceListEntry) sortRank() int {
	if e.IsActive {
		return 0
	}
	if e.IsOnline {
		return 1
	}
	if !e.isOffline() {
		return 2
	}
	return 3
}

// sortDeviceListEntries mirrors the desktop UI order:
// active connections -> online -> unknown/unprobed -> offline, keeping stable profile index order within each group.
func sortDeviceListEntries(entries []deviceListEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		ri, rj := entries[i].sortRank(), entries[j].sortRank()
		if ri != rj {
			return ri < rj
		}
		return entries[i].Index < entries[j].Index
	})
}

func buildSortedDeviceListEntries(
	devices []unifiedDevice,
	probeByID map[string]tunnel.HostProbeResult,
	sharedTunnels map[string]tunnel.DesktopCLITunnelSummary,
) []deviceListEntry {
	entries := make([]deviceListEntry, 0, len(devices))
	for i, d := range devices {
		entry := deviceListEntry{
			Index:  i + 1,
			Device: d,
		}
		if d.Peer != nil {
			if pr, ok := probeByID[d.Peer.ID]; ok {
				cp := pr
				entry.Probe = &cp
				entry.IsProbed = true
				entry.IsOnline = pr.Online
			}
			if st, ok := sharedTunnels[d.Peer.ID]; ok && st.Connected {
				cp := st
				entry.Tunnel = &cp
				entry.IsActive = true
				entry.IsProbed = true
				entry.IsOnline = true
			}
		}
		entries = append(entries, entry)
	}
	sortDeviceListEntries(entries)
	return entries
}

func printDevicesUsage() {
	fmt.Println(`LDQ 统一设备管理（双向配对设备 · 远程连接与本机授权）

用法:
  devices [list] [-no-probe] [-json]                   列出全部已配对设备、在线状态与双向权限
  devices show <device>                                查看指定设备的出站连接与入站授权详情
  devices rename <device> <new-name>                   重命名设备（有权限时同步更新双方记录）
  devices transport <device> <p2p|relay> [options]     修改出站连接传输策略
  devices control <device> <on|off>                    开关允许该设备控制本机（需管理员/sudo）
  devices file <device> <on|off>                       开关闲时文件/端口访问权限（需管理员/sudo）
  devices terminal <device> <on|off>                   开关闲时远程终端访问权限（需管理员/sudo）
  devices remove|unpair <device>                       移除设备并解除绑定

说明:
  <device> 支持列表序号、设备ID、设备名称、名称前缀或指纹前缀（如 1、HUAWEI 或 464EED）
  transport 可选参数: -auto-switch=true|false  -punch=auto|gentle|aggressive
  权限列简写: 控=控制本机  文=文件/端口  终=远程终端`)
}

func runDevicesCmd(ctx context.Context, args []string) {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	switch sub {
	case "help", "-h", "--help":
		printDevicesUsage()
		return

	case "list", "ls":
		fs := flag.NewFlagSet("devices list", flag.ExitOnError)
		noProbe := fs.Bool("no-probe", false, "跳过实时在线探测")
		asJSON := fs.Bool("json", false, "以 JSON 格式输出")
		_ = fs.Parse(rest)

		state, err := loadUnifiedDevicesState(ctx)
		if err != nil {
			log.Fatalf("%v", err)
		}

		probeByID := make(map[string]tunnel.HostProbeResult)
		sharedTunnels := make(map[string]tunnel.DesktopCLITunnelSummary)
		if _, pingResp, ok := resolveActiveCLIBridge(ctx, state.cc); ok {
			for id, sum := range pingResp.Tunnels {
				if sum.Connected {
					sharedTunnels[id] = sum
				}
			}
			for i := range state.devices {
				if state.devices[i].Peer != nil {
					if fw, has := pingResp.Forwards[state.devices[i].Peer.ID]; has {
						state.devices[i].Forward = &tunnel.HeadlessForwardPeerStatus{
							PeerID:      fw.ProfileID,
							PeerName:    state.devices[i].DisplayName(),
							Running:     fw.Enabled,
							Connected:   fw.Connected,
							Connecting:  fw.Connecting,
							ModeLabel:   fw.ModeLabel,
							ActiveRoute: fw.ActiveRoute,
							Error:       fw.Error,
							Rules:       fw.Rules,
							Statuses:    fw.Statuses,
						}
					}
				}
			}
		}
		probed := false
		if !*noProbe && len(state.peers) > 0 {
			targets := make([]tunnel.HostProbeTarget, 0, len(state.peers))
			for _, p := range state.peers {
				// Skip probing devices that already have a healthy shared long-lived tunnel.
				if _, alreadyConnected := sharedTunnels[p.ID]; alreadyConnected {
					continue
				}
				if p.HasTunnelCredentials() {
					targets = append(targets, tunnel.BuildProbeTargetForHeadlessPeer(p, state.cc.StateDir, state.cc.DisableOverlay))
				}
			}
			if len(targets) > 0 {
				pCtx, pCancel := context.WithTimeout(ctx, 3*time.Second)
				results := tunnel.ProbeRemoteHosts(pCtx, targets)
				pCancel()
				for _, r := range results {
					probeByID[r.ProfileID] = r
				}
			}
			probed = true
		} else if state.cc.Source == tunnel.ControllerSourceDesktop {
			probed = true
		}

		entries := buildSortedDeviceListEntries(state.devices, probeByID, sharedTunnels)

		if *asJSON {
			type deviceJSONRow struct {
				Index   int                               `json:"index"`
				Role    string                            `json:"role"`
				Peer    *tunnel.HeadlessPeerSummary       `json:"peer,omitempty"`
				Client  *tunnel.AuthorizedClientInfo      `json:"client,omitempty"`
				Probe   *tunnel.HostProbeResult           `json:"probe,omitempty"`
				Forward *tunnel.HeadlessForwardPeerStatus `json:"forward,omitempty"`
			}
			out := make([]deviceJSONRow, 0, len(entries))
			for _, e := range entries {
				out = append(out, deviceJSONRow{
					Index:   e.Index,
					Role:    e.Device.Role,
					Peer:    e.Device.Peer,
					Client:  e.Device.Client,
					Probe:   e.Probe,
					Forward: e.Device.Forward,
				})
			}
			blob, _ := json.MarshalIndent(out, "", "  ")
			fmt.Println(string(blob))
			return
		}

		if len(entries) == 0 {
			fmt.Println("当前暂无已配对设备。")
			if state.cc.Source == tunnel.ControllerSourceDesktop {
				fmt.Println("提示: 可在 LDQ远程 桌面端添加/配对设备，或以管理员/sudo 运行 `ldq pair-join <配对码>`。")
			} else {
				fmt.Println("提示: 可执行 `ldq pair` 生成配对码，或 `ldq pair-join <配对码>` 主动配对。")
			}
			return
		}

		rows := make([][]string, 0, len(entries))
		for _, e := range entries {
			d := e.Device
			prPtr := e.Probe
			statusStr := "-"
			routeStr := "-"
			if d.Peer != nil {
				switch d.Peer.TransportMode {
				case "RELAY_ONLY":
					routeStr = "中继"
				case "DIRECT_TCP":
					routeStr = "直连"
				default:
					routeStr = "P2P"
				}
				if prPtr != nil {
					if prPtr.Online {
						statusStr = "在线"
						rLbl := formatRouteLabelShort(prPtr.ProbeRoute)
						if prPtr.LatencyMs > 0 && rLbl != "" {
							routeStr = fmt.Sprintf("%dms · %s", prPtr.LatencyMs, rLbl)
						} else if prPtr.LatencyMs > 0 {
							routeStr = fmt.Sprintf("%dms", prPtr.LatencyMs)
						} else if rLbl != "" {
							routeStr = rLbl
						}
					} else {
						statusStr = "离线"
					}
				}
				if e.Tunnel != nil && e.Tunnel.Connected {
					statusStr = "在线"
					rLbl := formatRouteLabelShort(e.Tunnel.ActiveRoute)
					if rLbl == "" {
						rLbl = e.Tunnel.ModeLabel
					}
					if e.Tunnel.RttMs > 0 && rLbl != "" {
						routeStr = fmt.Sprintf("%.0fms · %s", e.Tunnel.RttMs, rLbl)
					} else if rLbl != "" {
						routeStr = rLbl
					}
				}
			}
			fwdStr := "-"
			if d.Forward != nil {
				if d.Forward.Running {
					activeCnt := 0
					for _, st := range d.Forward.Statuses {
						if st.Active {
							activeCnt++
						}
					}
					if d.Forward.Connected {
						fwdStr = fmt.Sprintf("运行中(%d条)", activeCnt)
					} else if d.Forward.Connecting {
						fwdStr = "连接中"
					} else {
						fwdStr = "重连中"
					}
				} else if len(d.Forward.Rules) > 0 {
					fwdStr = fmt.Sprintf("已配置(%d条)", len(d.Forward.Rules))
				}
			} else if d.Peer != nil && len(d.Peer.PortForwards) > 0 {
				fwdStr = fmt.Sprintf("已配置(%d条)", len(d.Peer.PortForwards))
			}

			rows = append(rows, []string{
				fmt.Sprintf("%d", e.Index),
				d.DisplayName(),
				d.OSLabel(prPtr),
				d.Role,
				statusStr,
				routeStr,
				formatOutboundPermSummary(prPtr),
				formatInboundPermSummary(d.Client),
				fwdStr,
			})
		}
		fmt.Print(formatAlignedTable(
			[]string{"序号", "设备名称", "系统", "关系", "状态", "线路/延迟", "远程权限", "本机授权", "后台转发"},
			rows,
		))
		if !*noProbe && !probed && state.cc.Source == tunnel.ControllerSourceHeadless {
			fmt.Println("提示: 当前无权读取凭据，跳过在线探测；使用 sudo ldq devices 可查看实时在线状态与远程权限。")
		}

	case "show", "info":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "用法: devices show <device>")
			os.Exit(2)
		}
		state, err := loadUnifiedDevicesState(ctx)
		if err != nil {
			log.Fatalf("%v", err)
		}
		d, _, rErr := resolveUnifiedDevice(state.devices, rest[0])
		if rErr != nil {
			log.Fatalf("%v", rErr)
		}
		fmt.Printf("设备名称 : %s\n", d.DisplayName())
		fmt.Printf("配对关系 : %s\n", d.Role)
		fmt.Printf("系统类型 : %s\n", d.OSLabel(nil))
		if d.Peer != nil {
			fmt.Println("--- 出站连接（本机 -> 对端）---")
			fmt.Printf("档案标识 : %s\n", d.Peer.ID)
			fmt.Printf("房间标识 : %s\n", d.Peer.TunnelRoom)
			fmt.Printf("主机指纹 : %s\n", d.Peer.PeerCertFingerprint)
			modeText := "P2P 直连优先"
			switch d.Peer.TransportMode {
			case "RELAY_ONLY":
				modeText = "仅中继模式"
			case "DIRECT_TCP":
				modeText = "局域网直连 (DIRECT_TCP)"
			}
			fmt.Printf("传输模式 : %s | 自动切中继=%v | 打洞=%s\n", modeText, d.Peer.AutoSwitchRelay, d.Peer.PunchStrength)
			displayRelays := buildDisplayRelayRows(d.Peer.RelayServers, "")
			if len(displayRelays) > 0 {
				parts := make([]string, 0, len(displayRelays))
				for _, dr := range displayRelays {
					parts = append(parts, formatDisplayRelaySummaryLine(dr))
				}
				fmt.Printf("信令节点 : %s\n", strings.Join(parts, ", "))
			}
			fmt.Printf("端口映射 : %d 条规则 | 开机自启=%v\n", len(d.Peer.PortForwards), d.Peer.PortForwardAutoStart)
			for i, r := range d.Peer.PortForwards {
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
			if len(d.Peer.Mounts) > 0 {
				fmt.Printf("远程挂载 : %d 条规则\n", len(d.Peer.Mounts))
				for i, m := range d.Peer.Mounts {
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
			}
		}
		if d.Client != nil {
			fmt.Println("--- 入站授权（对端 -> 本机）---")
			fmt.Printf("授权指纹 : %s\n", d.Client.Fingerprint)
			fmt.Printf("来源类型 : %s | 设备类型: %s\n", d.Client.Source, d.Client.EffectiveDeviceType)
			ctrlStr := "允许"
			if d.Client.ControlDenied {
				ctrlStr = "禁止"
			}
			fileStr := "允许"
			if d.Client.ControlDenied || d.Client.IdleAccessDenied {
				fileStr = "禁止"
			}
			termStr := "禁止"
			if !d.Client.ControlDenied && d.Client.IdleTerminalAllowed {
				termStr = "允许"
			}
			fmt.Printf("本机权限 : 控制=%s | 闲时文件/端口=%s | 闲时远程终端=%s\n", ctrlStr, fileStr, termStr)
		}

	case "rename":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "用法: devices rename <device> <new-name>")
			os.Exit(2)
		}
		state, err := loadUnifiedDevicesState(ctx)
		if err != nil {
			log.Fatalf("%v", err)
		}
		d, _, rErr := resolveUnifiedDevice(state.devices, rest[0])
		if rErr != nil {
			log.Fatalf("%v", rErr)
		}
		newName := strings.TrimSpace(strings.Join(rest[1:], " "))
		var peerDone, clientDone, clientNeedAdmin bool

		if d.Peer != nil {
			if state.cc.Source == tunnel.ControllerSourceDesktop {
				if _, err := tunnel.RenameDesktopClientProfile(state.cc.StateDir, d.Peer.ID, newName); err != nil {
					log.Fatalf("重命名桌面端设备失败: %v", err)
				}
				peerDone = true
			} else {
				cCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
				_, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
					Action: tunnel.PipeActionHeadlessPeerManage,
					HeadlessPeerManage: &tunnel.HeadlessPeerManageRequest{
						Op:       "rename",
						Selector: d.Peer.ID,
						NewName:  newName,
					},
				})
				cancel()
				if err != nil {
					log.Fatalf("重命名远端设备失败: %v", err)
				}
				peerDone = true
			}
		}

		if d.Client != nil {
			if state.cc.PipeWritable {
				cCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
				_, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
					Action:      tunnel.PipeActionRenameClient,
					Fingerprint: d.Client.Fingerprint,
					ClientName:  newName,
				})
				cancel()
				if err != nil {
					if peerDone {
						fmt.Printf("⚠️ 已更新出站名称，但同步本机授权记录名称失败: %v\n", err)
					} else {
						log.Fatalf("重命名授权设备失败: %v", err)
					}
				} else {
					clientDone = true
				}
			} else {
				clientNeedAdmin = true
			}
		}

		if !peerDone && clientNeedAdmin {
			log.Fatalf("重命名该授权设备需要管理员/sudo 权限（请在管理员终端运行，或在 LDQ远程 桌面端操作）")
		}
		fmt.Printf("✅ 已将设备「%s」重命名为「%s」", d.DisplayName(), newName)
		if peerDone && clientDone {
			fmt.Println("（已同步出站档案与本机授权记录）")
		} else if peerDone && clientNeedAdmin {
			fmt.Println("（如需同步本机授权记录名称，请在管理员/sudo 终端执行）")
		} else {
			fmt.Println()
		}

	case "transport":
		reordered := reorderFlagsBeforePositionals(rest, map[string]bool{
			"auto-switch": true,
			"punch":       true,
		})
		fs := flag.NewFlagSet("devices transport", flag.ExitOnError)
		autoSwitch := fs.String("auto-switch", "", "是否允许网络劣化时自动切中继 (true|false)")
		punch := fs.String("punch", "", "打洞策略 (auto|gentle|aggressive)")
		_ = fs.Parse(reordered)
		if fs.NArg() < 2 {
			fmt.Fprintln(os.Stderr, "用法: devices transport <device> <p2p|relay> [-auto-switch=true|false] [-punch=auto|gentle|aggressive]")
			os.Exit(2)
		}
		state, err := loadUnifiedDevicesState(ctx)
		if err != nil {
			log.Fatalf("%v", err)
		}
		d, _, rErr := resolveUnifiedDevice(state.devices, fs.Arg(0))
		if rErr != nil {
			log.Fatalf("%v", rErr)
		}
		if d.Peer == nil {
			log.Fatalf("设备「%s」当前仅为入站授权设备，没有可调整的出站连接策略", d.DisplayName())
		}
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
		var autoSwitchPtr *bool
		if strings.TrimSpace(*autoSwitch) != "" {
			val, err := parseOnOffBool(*autoSwitch)
			if err != nil {
				log.Fatalf("无效 -auto-switch 参数: %v", err)
			}
			autoSwitchPtr = &val
		}
		punchVal := ""
		if strings.TrimSpace(*punch) != "" {
			switch strings.ToLower(strings.TrimSpace(*punch)) {
			case "auto", "gentle", "aggressive":
				punchVal = strings.ToLower(strings.TrimSpace(*punch))
			default:
				log.Fatalf("无效 -punch 参数 %q（请使用 auto / gentle / aggressive）", *punch)
			}
		}
		if state.cc.Source == tunnel.ControllerSourceDesktop {
			if _, err := tunnel.SetDesktopClientTransport(state.cc.StateDir, d.Peer.ID, transportMode, autoSwitchPtr, punchVal); err != nil {
				log.Fatalf("更新传输策略失败: %v", err)
			}
			fmt.Printf("✅ 已更新设备「%s」的传输模式为 %s（若 LDQ远程 窗口正在运行，请刷新界面）\n", d.DisplayName(), transportMode)
			return
		}
		cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if _, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
			Action: tunnel.PipeActionHeadlessPeerManage,
			HeadlessPeerManage: &tunnel.HeadlessPeerManageRequest{
				Op:              "set_transport",
				Selector:        d.Peer.ID,
				TransportMode:   transportMode,
				AutoSwitchRelay: autoSwitchPtr,
				PunchStrength:   punchVal,
			},
		}); err != nil {
			log.Fatalf("更新传输策略失败: %v", err)
		}
		fmt.Printf("✅ 已更新设备「%s」的传输模式为 %s\n", d.DisplayName(), transportMode)

	case "terminal", "allow-terminal", "file", "allow-file", "control", "allow-control":
		if len(rest) < 2 {
			fmt.Fprintf(os.Stderr, "用法: devices %s <device> <on|off>\n", sub)
			os.Exit(2)
		}
		allowed, err := parseOnOffBool(rest[1])
		if err != nil {
			log.Fatal(err)
		}
		state, err := loadUnifiedDevicesState(ctx)
		if err != nil {
			log.Fatalf("%v", err)
		}
		d, _, rErr := resolveUnifiedDevice(state.devices, rest[0])
		if rErr != nil {
			log.Fatalf("%v", rErr)
		}
		if d.Client == nil {
			log.Fatalf("设备「%s」未出现在本机授权列表中（关系: %s），无法修改入站权限", d.DisplayName(), d.Role)
		}
		req := tunnel.PipeRequest{Fingerprint: d.Client.Fingerprint}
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
		cCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		if _, err := callControlPipeChecked(cCtx, req); err != nil {
			log.Fatalf("更新权限失败: %v", err)
		}
		stateText := "已禁止"
		if allowed {
			stateText = "已允许"
		}
		fmt.Printf("✅ 设备「%s」(%s) 的「%s」权限%s\n", d.DisplayName(), tunnel.ShortFingerprint(d.Client.Fingerprint), label, stateText)

	case "remove", "unpair", "rm", "del":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "用法: devices remove|unpair <device>")
			os.Exit(2)
		}
		state, err := loadUnifiedDevicesState(ctx)
		if err != nil {
			log.Fatalf("%v", err)
		}
		d, _, rErr := resolveUnifiedDevice(state.devices, rest[0])
		if rErr != nil {
			log.Fatalf("%v", rErr)
		}

		var peerDone, clientDone, clientNeedAdmin bool
		if d.Peer != nil {
			if state.cc.Source == tunnel.ControllerSourceDesktop {
				rem, err := tunnel.RemoveDesktopClientProfile(state.cc.StateDir, d.Peer.ID)
				if err != nil {
					log.Fatalf("移除桌面端设备失败: %v", err)
				}
				if rem.HasTunnelCredentials() && len(rem.PeerCertFingerprint) == 64 {
					relays := tunnel.ResolveEffectiveRelayEntries(rem.RelayServers, rem.TunnelServer, rem.TunnelServerToken, rem.TunnelToken, rem.TunnelPort)
					hostFP := ""
					if state.cc.Status != nil {
						hostFP = state.cc.Status.HostFingerprint
					}
					uCtx, uCancel := context.WithTimeout(ctx, 6*time.Second)
					_, _ = tunnel.UnpairRemotePeer(uCtx, tunnel.UnpairRemotePeerRequest{
						ServerAddr:           tunnel.RelayServerAddrsString(relays, rem.TunnelPort),
						RelayServers:         relays,
						Room:                 rem.TunnelRoom,
						Token:                rem.TunnelToken,
						ServerToken:          rem.TunnelServerToken,
						PeerFingerprint:      rem.PeerCertFingerprint,
						IdentityDir:          state.cc.StateDir,
						LocalHostFingerprint: hostFP,
						DeviceName:           tunnel.DefaultHostDisplayName(),
						UnpairedAtMs:         time.Now().UnixMilli(),
					})
					uCancel()
				}
				peerDone = true
			} else {
				cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				_, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
					Action: tunnel.PipeActionHeadlessPeerManage,
					HeadlessPeerManage: &tunnel.HeadlessPeerManageRequest{
						Op:       "remove",
						Selector: d.Peer.ID,
					},
				})
				cancel()
				if err != nil {
					log.Fatalf("移除远端设备失败: %v", err)
				}
				peerDone = true
			}
		}

		if d.Client != nil {
			if state.cc.PipeWritable {
				cCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
				_, err := callControlPipeChecked(cCtx, tunnel.PipeRequest{
					Action:      tunnel.PipeActionUnpinClient,
					Fingerprint: d.Client.Fingerprint,
				})
				cancel()
				if err != nil {
					if peerDone {
						fmt.Printf("⚠️ 已移除出站档案，但解除本机授权失败: %v\n", err)
					} else {
						log.Fatalf("解除本机授权失败: %v", err)
					}
				} else {
					clientDone = true
				}
			} else {
				clientNeedAdmin = true
			}
		}

		if !peerDone && clientNeedAdmin {
			log.Fatalf("解除该授权设备需要管理员/sudo 权限（请在管理员终端运行，或在 LDQ远程 桌面端操作）")
		}
		fmt.Printf("✅ 已移除设备「%s」", d.DisplayName())
		if peerDone && clientDone {
			fmt.Println("（已同时解除出站档案与本机授权）")
		} else if peerDone && clientNeedAdmin {
			fmt.Println("（如需同时撤销本机入站授权，请在管理员/sudo 终端或 LDQ远程 界面中解除授权）")
		} else {
			fmt.Println()
		}

	default:
		fmt.Fprintf(os.Stderr, "未知 devices 子命令: %s\n\n", sub)
		printDevicesUsage()
		os.Exit(2)
	}
}
