package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"sort"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func newDesktopCLIForwardGroupID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "cli-fwd-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("cli-fwd-%d", time.Now().UnixNano())
}

func (a *App) startDesktopCLIBridge(ctx context.Context) {
	if a == nil {
		return
	}
	stop, err := tunnel.StartDesktopCLIBridgeServer(ctx, a.handleDesktopCLIBridgeConn)
	if err != nil {
		log.Printf("[cli-bridge] 启动桌面端 CLI 共享隧道通道失败: %v", err)
		return
	}
	a.cliBridgeStop = stop
	log.Printf("[cli-bridge] ✅ 已就绪 (%s)", tunnel.DesktopCLIBridgeAddr())
}

func (a *App) closeDesktopCLIBridge() {
	if a == nil || a.cliBridgeStop == nil {
		return
	}
	stop := a.cliBridgeStop
	a.cliBridgeStop = nil
	stop()
}

func tunnelSummaryFromSession(sess *tunnel.ClientSession) *tunnel.DesktopCLITunnelSummary {
	if sess == nil {
		return nil
	}
	st := sess.Status()
	return &tunnel.DesktopCLITunnelSummary{
		Connected:   st.Connected && !st.HostUpdating && st.SessionEndedReason == "",
		ModeLabel:   st.ModeLabel,
		ActiveRoute: st.ActiveRoute,
		ActiveAddr:  st.ActiveAddr,
		RttMs:       extractSessionLiveRttMs(st),
	}
}

func (a *App) handleDesktopCLIBridgeConn(req tunnel.DesktopCLIBridgeRequest, conn io.ReadWriteCloser) {
	replyErr := func(msg string) {
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:    false,
			Error: msg,
		})
	}

	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "ping":
		stateDir := a.resolveClientStateDir()
		tunnels := make(map[string]tunnel.DesktopCLITunnelSummary)
		a.clientMu.Lock()
		for id, slot := range a.sharedTunnels {
			if slot == nil || slot.closed || slot.sess == nil {
				continue
			}
			if sum := tunnelSummaryFromSession(slot.sess); sum != nil && sum.Connected {
				tunnels[id] = *sum
			}
		}
		fwdViews := a.buildStandalonePortForwardViewsLocked()
		a.clientMu.Unlock()

		forwards := make(map[string]tunnel.DesktopCLIForwardSummary, len(fwdViews))
		for _, v := range fwdViews {
			forwards[v.ProfileID] = tunnel.DesktopCLIForwardSummary{
				ProfileID:   v.ProfileID,
				Enabled:     v.Enabled,
				Connecting:  v.Connecting,
				Connected:   v.Connected,
				ModeLabel:   v.ModeLabel,
				ActiveRoute: v.ActiveRoute,
				Error:       v.Error,
				Rules:       append([]tunnel.PortForwardRule(nil), v.PortForwards...),
				Statuses:    append([]tunnel.PortForwardRuleStatus(nil), v.PortForwardStatuses...),
			}
		}
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:       true,
			StateDir: stateDir,
			Tunnels:  tunnels,
			Forwards: forwards,
		})

	case "term_list":
		profile, err := a.findRemoteProfileByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		sess, _, _, err := a.acquireSharedTunnelForHolder(profile, holderCLI, nil, nil)
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer a.releaseSharedTunnelHolder(profile.ID, sess, holderCLI, false)

		qConn := sess.QUICConn()
		if qConn == nil {
			replyErr("共享隧道尚未就绪")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		termResp, lErr := tunnel.ListRemoteTerminals(ctx, qConn)
		cancel()
		if lErr != nil {
			replyErr(lErr.Error())
			return
		}
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:       true,
			Tunnel:   tunnelSummaryFromSession(sess),
			TermResp: &termResp,
		})

	case "term_kill":
		profile, err := a.findRemoteProfileByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		sess, _, _, err := a.acquireSharedTunnelForHolder(profile, holderCLI, nil, nil)
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer a.releaseSharedTunnelHolder(profile.ID, sess, holderCLI, false)

		qConn := sess.QUICConn()
		if qConn == nil {
			replyErr("共享隧道尚未就绪")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		termResp, kErr := tunnel.KillRemoteTerminal(ctx, qConn, req.SessionID)
		cancel()
		if kErr != nil {
			replyErr(kErr.Error())
			return
		}
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:       true,
			Tunnel:   tunnelSummaryFromSession(sess),
			TermResp: &termResp,
		})

	case "term_rename":
		profile, err := a.findRemoteProfileByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		sess, _, _, err := a.acquireSharedTunnelForHolder(profile, holderCLI, nil, nil)
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer a.releaseSharedTunnelHolder(profile.ID, sess, holderCLI, false)

		qConn := sess.QUICConn()
		if qConn == nil {
			replyErr("共享隧道尚未就绪")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		termResp, rErr := tunnel.RenameRemoteTerminal(ctx, qConn, req.SessionID, req.Title)
		cancel()
		if rErr != nil {
			replyErr(rErr.Error())
			return
		}
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:       true,
			Tunnel:   tunnelSummaryFromSession(sess),
			TermResp: &termResp,
		})

	case "term_open":
		if req.TermReq == nil {
			replyErr("缺少终端打开参数")
			return
		}
		profile, err := a.findRemoteProfileByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		sess, _, reused, err := a.acquireSharedTunnelForHolder(profile, holderCLI, nil, nil)
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer a.releaseSharedTunnelHolder(profile.ID, sess, holderCLI, false)

		qConn := sess.QUICConn()
		if qConn == nil {
			replyErr("共享隧道尚未就绪")
			return
		}
		openReq := *req.TermReq
		if strings.TrimSpace(openReq.ClientName) == "" {
			openReq.ClientName = tunnel.DefaultHostDisplayName()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cli, termResp, oErr := tunnel.OpenRemoteTerminal(ctx, qConn, openReq)
		cancel()
		if oErr != nil {
			_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
				OK:       false,
				Error:    oErr.Error(),
				Tunnel:   tunnelSummaryFromSession(sess),
				TermResp: &termResp,
			})
			return
		}
		defer cli.Detach()

		if reused {
			log.Printf("[cli-bridge] ⚡ CLI 终端复用共享长连接: profile=%s session=%s", profile.Name, cli.SessionInfo().SessionID)
		}
		if err := tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:       true,
			Tunnel:   tunnelSummaryFromSession(sess),
			TermResp: &termResp,
		}); err != nil {
			return
		}
		tunnel.BridgeRemoteTerminalStream(conn, cli)

	case "forward_run":
		if len(req.Rules) == 0 {
			replyErr("缺少端口映射规则")
			return
		}
		profile, err := a.findRemoteProfileByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		sess, _, reused, err := a.acquireSharedTunnelForHolder(profile, holderCLI, nil, nil)
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer a.releaseSharedTunnelHolder(profile.ID, sess, holderCLI, false)

		hub := sess.ForwardHub()
		createdHub := false
		if hub == nil {
			hub = tunnel.NewPortForwardHub(nil)
			hub.SetLocalPipeNames(tunnel.ControlPipeName, tunnel.StatusPipeName)
			hub.AttachSession(sess)
			sess.SetForwardHub(hub)
			createdHub = true
		}
		groupID := newDesktopCLIForwardGroupID()
		if err := hub.SetEphemeralRules(groupID, req.Rules); err != nil {
			if createdHub && !hub.HasBaseRules() && !hub.HasEphemeralRules() {
				sess.SetForwardHub(nil)
				hub.Close()
			}
			replyErr(err.Error())
			return
		}
		defer func() {
			hub.RemoveEphemeralRules(groupID)
			if createdHub && sess.ForwardHub() == hub && !hub.HasBaseRules() && !hub.HasEphemeralRules() {
				sess.SetForwardHub(nil)
				hub.Close()
			}
		}()

		if reused {
			log.Printf("[cli-bridge] ⚡ CLI 端口映射复用共享长连接: profile=%s rules=%d", profile.Name, len(req.Rules))
		}
		tunnel.BridgeForwardRunStream(conn, sess, hub, groupID)

	case "forward_status":
		statuses := a.buildDesktopForwardStatuses()
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:              true,
			ForwardStatuses: statuses,
		})

	case "forward_op":
		if req.ForwardOp == nil {
			replyErr("缺少端口映射操作参数")
			return
		}
		snap, statuses, opErr := a.handleDesktopForwardOp(*req.ForwardOp)
		if opErr != nil {
			_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
				OK:              false,
				Error:           opErr.Error(),
				ForwardStatuses: statuses,
			})
			return
		}
		if a.ctx != nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:              true,
			ForwardStatuses: statuses,
		})

	case "mount_status":
		statuses := a.buildDesktopMountStatuses()
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:            true,
			MountStatuses: statuses,
		})

	case "mount_op":
		if req.MountOp == nil {
			replyErr("缺少磁盘挂载操作参数")
			return
		}
		snap, statuses, opErr := a.handleDesktopMountOp(*req.MountOp)
		if opErr != nil {
			_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
				OK:            false,
				Error:         opErr.Error(),
				MountStatuses: statuses,
			})
			return
		}
		if a.ctx != nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
		_ = tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeResponse{
			OK:            true,
			MountStatuses: statuses,
		})

	default:
		replyErr("未知桌面端桥接动作: " + req.Action)
	}
}

func (a *App) resolveDesktopForwardProfile(selector string) (RemoteHostProfile, error) {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return RemoteHostProfile{}, fmt.Errorf("请指定设备序号、名称或指纹前缀")
	}
	if prof, err := a.findRemoteProfileByID(sel); err == nil {
		return prof, nil
	}
	profiles, err := loadRemoteProfilesFromPath(a.clientProfilesFilePath())
	if err != nil {
		return RemoteHostProfile{}, err
	}
	peers := make([]tunnel.HeadlessPeerProfile, 0, len(profiles))
	for _, p := range profiles {
		peers = append(peers, tunnel.HeadlessPeerProfile{
			ID:                    p.ID,
			Name:                  p.Name,
			TunnelRoom:            p.TunnelRoom,
			PeerCertFingerprint:   p.PeerCertFingerprint,
			PeerClientFingerprint: p.PeerClientFingerprint,
		})
	}
	target, _, rErr := tunnel.ResolveHeadlessPeer(peers, sel)
	if rErr != nil {
		return RemoteHostProfile{}, rErr
	}
	for _, p := range profiles {
		if p.ID == target.ID {
			return normalizeRemoteProfile(p), nil
		}
	}
	return RemoteHostProfile{}, fmt.Errorf("未找到设备: %s", sel)
}

func (a *App) buildDesktopForwardStatuses() []tunnel.HeadlessForwardPeerStatus {
	if a == nil {
		return nil
	}
	profiles, _ := loadRemoteProfilesFromPath(a.clientProfilesFilePath())
	a.clientMu.Lock()
	views := a.buildStandalonePortForwardViewsLocked()
	rttByID := make(map[string]float64, len(a.standalonePortForwards))
	for id, s := range a.standalonePortForwards {
		if s != nil && !s.closed && s.sess != nil {
			rttByID[id] = extractSessionLiveRttMs(s.sess.Status())
		}
	}
	activeHubByID := make(map[string]struct {
		connected   bool
		modeLabel   string
		activeRoute string
		rttMs       float64
		statuses    []tunnel.PortForwardRuleStatus
		revUnsup    bool
	}, len(a.activeClients))
	for id, ac := range a.activeClients {
		if ac == nil || ac.closed || ac.fwdHub == nil {
			continue
		}
		var connected bool
		var modeLabel, activeRoute string
		var rttMs float64
		if ac.sess != nil {
			st := ac.sess.Status()
			connected = st.Connected
			modeLabel = st.ModeLabel
			activeRoute = st.ActiveRoute
			rttMs = extractSessionLiveRttMs(st)
		}
		activeHubByID[id] = struct {
			connected   bool
			modeLabel   string
			activeRoute string
			rttMs       float64
			statuses    []tunnel.PortForwardRuleStatus
			revUnsup    bool
		}{
			connected:   connected,
			modeLabel:   modeLabel,
			activeRoute: activeRoute,
			rttMs:       rttMs,
			statuses:    ac.fwdHub.Statuses(),
			revUnsup:    ac.fwdHub.ReverseForwardUnsupported(),
		}
	}
	a.clientMu.Unlock()

	viewByID := make(map[string]StandalonePortForwardView, len(views))
	for _, v := range views {
		viewByID[v.ProfileID] = v
	}

	byID := make(map[string]tunnel.HeadlessForwardPeerStatus, len(profiles))
	order := make([]string, 0, len(profiles))
	for _, p := range profiles {
		v, hasView := viewByID[p.ID]
		act, hasAct := activeHubByID[p.ID]
		if len(p.PortForwards) == 0 && !hasView {
			continue
		}
		item := tunnel.HeadlessForwardPeerStatus{
			PeerID:               p.ID,
			PeerName:             p.Name,
			PeerShortFingerprint: tunnel.ShortFingerprint(p.PeerCertFingerprint),
			Rules:                append([]tunnel.PortForwardRule(nil), p.PortForwards...),
		}
		if hasView {
			item.AutoStart = v.Enabled
			item.Running = v.Enabled
			item.Connecting = v.Connecting
			item.Connected = v.Connected
			item.ModeLabel = v.ModeLabel
			item.ActiveRoute = v.ActiveRoute
			item.RttMs = rttByID[p.ID]
			item.Error = v.Error
			item.Rules = append([]tunnel.PortForwardRule(nil), v.PortForwards...)
			item.Statuses = append([]tunnel.PortForwardRuleStatus(nil), v.PortForwardStatuses...)
			item.ReverseForwardUnsupported = v.ReverseForwardUnsupported
		} else if hasAct && len(p.PortForwards) > 0 {
			item.Running = true
			item.Connected = act.connected
			item.ModeLabel = act.modeLabel
			item.ActiveRoute = act.activeRoute
			item.RttMs = act.rttMs
			item.Statuses = append([]tunnel.PortForwardRuleStatus(nil), act.statuses...)
			item.ReverseForwardUnsupported = act.revUnsup
		}
		byID[p.ID] = item
		order = append(order, p.ID)
	}
	// Include any standalone forward whose profile was removed from disk concurrently.
	for _, v := range views {
		if _, exists := byID[v.ProfileID]; exists {
			continue
		}
		byID[v.ProfileID] = tunnel.HeadlessForwardPeerStatus{
			PeerID:                    v.ProfileID,
			PeerName:                  v.ProfileName,
			AutoStart:                 v.Enabled,
			Running:                   v.Enabled,
			Connecting:                v.Connecting,
			Connected:                 v.Connected,
			ModeLabel:                 v.ModeLabel,
			ActiveRoute:               v.ActiveRoute,
			RttMs:                     rttByID[v.ProfileID],
			Error:                     v.Error,
			Rules:                     append([]tunnel.PortForwardRule(nil), v.PortForwards...),
			Statuses:                  append([]tunnel.PortForwardRuleStatus(nil), v.PortForwardStatuses...),
			ReverseForwardUnsupported: v.ReverseForwardUnsupported,
		}
		order = append(order, v.ProfileID)
	}

	out := make([]tunnel.HeadlessForwardPeerStatus, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Running != out[j].Running {
			return out[i].Running
		}
		return strings.ToLower(out[i].PeerName) < strings.ToLower(out[j].PeerName)
	})
	return out
}

func (a *App) handleDesktopForwardOp(req tunnel.HeadlessForwardOpRequest) (RemoteClientSnapshot, []tunnel.HeadlessForwardPeerStatus, error) {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	switch op {
	case "stop_all":
		snap, err := a.StopAllStandalonePortForwards()
		return snap, a.buildDesktopForwardStatuses(), err

	case "start":
		prof, err := a.resolveDesktopForwardProfile(req.PeerSelector)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), err
		}
		snap, err := a.StartStandalonePortForward(prof.ID)
		return snap, a.buildDesktopForwardStatuses(), err

	case "stop":
		prof, err := a.resolveDesktopForwardProfile(req.PeerSelector)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), err
		}
		snap, err := a.StopStandalonePortForward(prof.ID)
		return snap, a.buildDesktopForwardStatuses(), err

	case "add":
		if req.Rule == nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), fmt.Errorf("缺少端口映射规则")
		}
		prof, err := a.resolveDesktopForwardProfile(req.PeerSelector)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), err
		}
		nextRules := append([]tunnel.PortForwardRule(nil), prof.PortForwards...)
		nextRules = append(nextRules, *req.Rule)
		snap, err := a.SaveProfilePortForwards(prof.ID, nextRules)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), err
		}
		if req.StartNow {
			if sSnap, sErr := a.StartStandalonePortForward(prof.ID); sErr != nil {
				return snap, a.buildDesktopForwardStatuses(), sErr
			} else {
				snap = sSnap
			}
		}
		return snap, a.buildDesktopForwardStatuses(), nil

	case "remove":
		prof, err := a.resolveDesktopForwardProfile(req.PeerSelector)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), err
		}
		_, rIdx, rErr := tunnel.ResolvePortForwardRule(prof.PortForwards, req.RuleSelector)
		if rErr != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), rErr
		}
		nextRules := append([]tunnel.PortForwardRule(nil), prof.PortForwards[:rIdx]...)
		nextRules = append(nextRules, prof.PortForwards[rIdx+1:]...)
		snap, err := a.SaveProfilePortForwards(prof.ID, nextRules)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), err
		}
		hasEnabled := false
		for _, r := range nextRules {
			if r.Enabled {
				hasEnabled = true
				break
			}
		}
		if !hasEnabled {
			if sSnap, sErr := a.StopStandalonePortForward(prof.ID); sErr == nil {
				snap = sSnap
			}
		}
		return snap, a.buildDesktopForwardStatuses(), nil

	case "enable", "disable":
		enable := op == "enable"
		prof, err := a.resolveDesktopForwardProfile(req.PeerSelector)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), err
		}
		_, rIdx, rErr := tunnel.ResolvePortForwardRule(prof.PortForwards, req.RuleSelector)
		if rErr != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), rErr
		}
		nextRules := append([]tunnel.PortForwardRule(nil), prof.PortForwards...)
		nextRules[rIdx].Enabled = enable
		snap, err := a.SaveProfilePortForwards(prof.ID, nextRules)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), err
		}
		return snap, a.buildDesktopForwardStatuses(), nil

	default:
		return RemoteClientSnapshot{}, a.buildDesktopForwardStatuses(), fmt.Errorf("未知端口映射操作: %s", req.Op)
	}
}
