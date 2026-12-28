package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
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

	default:
		replyErr("未知桌面端桥接动作: " + req.Action)
	}
}
