package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

const (
	termUIMaxFramePayload = 16 * 1024 * 1024

	termUIMsgInit             byte = 0x01
	termUIMsgRouteStatus      byte = 0x02
	termUIMsgSessions         byte = 0x03
	termUIMsgTabOpened        byte = 0x04
	termUIMsgTabData          byte = 0x05
	termUIMsgTabTitle         byte = 0x06
	termUIMsgTabExit          byte = 0x07
	termUIMsgTabClosed        byte = 0x08
	termUIMsgTabError         byte = 0x09
	termUIMsgFocus            byte = 0x0A
	termUIMsgClose            byte = 0x0B
	termUIMsgCredsResult      byte = 0x0C
	termUIMsgNetworkStatus    byte = 0x0D
	termUIMsgStagePasteResult byte = 0x0E

	termUIMsgOpenTab      byte = 0x11
	termUIMsgTabInput     byte = 0x12
	termUIMsgTabResize    byte = 0x13
	termUIMsgTabKill      byte = 0x14
	termUIMsgTabDetach    byte = 0x15
	termUIMsgTabRename    byte = 0x16
	termUIMsgSyncSessions byte = 0x17
	termUIMsgSaveCreds    byte = 0x18
	termUIMsgTabReorder   byte = 0x19
	termUIMsgSwitchRoute  byte = 0x1A
	termUIMsgReconnect    byte = 0x1B
	termUIMsgApplyNetCfg  byte = 0x1C
	termUIMsgStagePaste   byte = 0x1D
)

type termUIConn interface {
	writeFrame(msgType byte, payload []byte) error
	writeJSON(msgType byte, v any) error
	readFrame() (byte, []byte, error)
	Close() error
}

func readTermUIFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	msgType := hdr[0]
	n := binary.LittleEndian.Uint32(hdr[1:5])
	if n > termUIMaxFramePayload {
		return 0, nil, fmt.Errorf("invalid frame length: %d", n)
	}
	if n == 0 {
		return msgType, nil, nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return msgType, buf, nil
}

func writeAllBytes(w io.Writer, buf []byte) error {
	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		buf = buf[n:]
	}
	return nil
}

func writeTermUIFrameLocked(w io.Writer, msgType byte, payload []byte) error {
	if uint64(len(payload)) > termUIMaxFramePayload {
		return fmt.Errorf("frame too large: %d", len(payload))
	}
	var hdr [5]byte
	hdr[0] = msgType
	binary.LittleEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if err := writeAllBytes(w, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		return writeAllBytes(w, payload)
	}
	return nil
}

type nativeTermUIProc struct {
	bridge          *desktopTerminalBridge
	profileID       string
	pipeName        string
	mu              sync.Mutex
	pipe            termUIConn
	tabs            map[uint32]*tunnel.RemoteTerminalClient
	tabGen          map[uint32]uint64
	closed          bool
	startedAtMs     int64
	lastSampleAt    time.Time
	lastRxBytes     uint64
	lastTxBytes     uint64
	lastNotice      string
	lastNoticeUntil time.Time
}

func (n *nativeTermUIProc) setNotice(msg string, ttl time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	clean := strings.TrimSpace(msg)
	n.lastNotice = clean
	if clean == "" || ttl <= 0 {
		n.lastNoticeUntil = time.Time{}
	} else {
		n.lastNoticeUntil = time.Now().Add(ttl)
	}
}

func (n *nativeTermUIProc) buildNetworkStatusPayload() map[string]any {
	app := n.bridge.app
	profile, pErr := app.findRemoteProfileByID(n.profileID)
	transportMode := string(TransportP2PFirst)
	autoSwitchRelay := true
	hasTunnelToken := false
	tunnelServer := ""
	tunnelRoom := ""
	var rawPoolIDs []string
	if pErr == nil {
		transportMode = string(normalizeTransportMode(profile.TransportMode))
		autoSwitchRelay = profile.AutoSwitchRelay
		hasTunnelToken = strings.TrimSpace(profile.TunnelToken) != ""
		tunnelServer = profile.TunnelServer
		tunnelRoom = profile.TunnelRoom
		rawPoolIDs = profile.RelayPoolIDs
	}

	poolEntries := app.viewerRelayPoolEntries()
	if poolEntries == nil {
		poolEntries = []viewerRelayPoolEntry{}
	}
	poolIDs := app.viewerRelayPoolIDs(rawPoolIDs)
	if poolIDs == nil {
		poolIDs = []string{}
	}

	sess := app.getHealthySharedSession(n.profileID)
	connected := false
	modeLabel := "未连接"
	activeRoute := ""
	activeAddr := ""
	rttMs := -1.0
	minRttMs := -1.0
	jitterMs := 0.0
	lossPct := 0.0
	totalRx := uint64(0)
	totalTx := uint64(0)
	relayDisabled := false
	errMsg := ""
	routes := []viewerRoutePayload{}

	if sess != nil {
		st := sess.Status()
		connected = st.Connected
		modeLabel = st.ModeLabel
		activeRoute = st.ActiveRoute
		activeAddr = st.ActiveAddr
		rttMs = st.RttMs
		minRttMs = st.MinRttMs
		jitterMs = st.JitterMs
		lossPct = st.LossPercent
		totalRx = st.BytesReceived
		totalTx = st.BytesSent
		relayDisabled = st.RelayDisabled
		if !st.Connected && st.Error != "" {
			errMsg = st.Error
		}
		routes = make([]viewerRoutePayload, 0, len(st.CandidateStats))
		for _, c := range st.CandidateStats {
			isCur := c.Kind == st.ActiveRoute && (c.Addr == "" || st.ActiveAddr == "" || c.Addr == st.ActiveAddr)
			routes = append(routes, viewerRoutePayload{
				Kind:          c.Kind,
				Label:         c.Label,
				NodeName:      c.NodeName,
				Addr:          c.Addr,
				Reachable:     c.Reachable,
				RelayDisabled: c.RelayDisabled,
				RttMs:         c.RttMs,
				LossPct:       c.LossPct,
				Current:       isCur,
			})
		}
	}

	now := time.Now()
	n.mu.Lock()
	if n.startedAtMs == 0 {
		n.startedAtMs = now.UnixMilli()
	}
	startedAt := n.startedAtMs
	var rxBps, txBps uint64
	if !n.lastSampleAt.IsZero() && now.After(n.lastSampleAt) {
		dt := now.Sub(n.lastSampleAt).Seconds()
		if dt >= 0.15 {
			if totalRx >= n.lastRxBytes {
				rxBps = uint64(float64(totalRx-n.lastRxBytes) / dt)
			}
			if totalTx >= n.lastTxBytes {
				txBps = uint64(float64(totalTx-n.lastTxBytes) / dt)
			}
		}
	}
	n.lastSampleAt = now
	n.lastRxBytes = totalRx
	n.lastTxBytes = totalTx
	notice := n.lastNotice
	if notice != "" && !n.lastNoticeUntil.IsZero() && now.After(n.lastNoticeUntil) {
		n.lastNotice = ""
		n.lastNoticeUntil = time.Time{}
		notice = ""
	}
	n.mu.Unlock()

	return map[string]any{
		"connected":       connected,
		"transportMode":   transportMode,
		"autoSwitchRelay": autoSwitchRelay,
		"hasTunnelToken":  hasTunnelToken,
		"tunnelServer":    tunnelServer,
		"tunnelRoom":      tunnelRoom,
		"relayPoolIds":    poolIDs,
		"relayPool":       poolEntries,
		"modeLabel":       modeLabel,
		"activeRoute":     activeRoute,
		"activeAddr":      activeAddr,
		"rttMs":           rttMs,
		"minRttMs":        minRttMs,
		"jitterMs":        jitterMs,
		"lossPct":         lossPct,
		"rxBytesPerSec":   rxBps,
		"txBytesPerSec":   txBps,
		"totalRxBytes":    totalRx,
		"totalTxBytes":    totalTx,
		"startedAtMs":     startedAt,
		"relayDisabled":   relayDisabled,
		"notice":          notice,
		"error":           errMsg,
		"routes":          routes,
	}
}

func (n *nativeTermUIProc) sendControlEvent(ev map[string]any) {
	if n == nil {
		return
	}
	n.mu.Lock()
	p := n.pipe
	n.mu.Unlock()
	if p == nil {
		return
	}
	typ, _ := ev["type"].(string)
	switch typ {
	case "focus":
		_ = p.writeFrame(termUIMsgFocus, nil)
	case "close":
		_ = p.writeFrame(termUIMsgClose, nil)
	}
}

func (n *nativeTermUIProc) beginTabOpen(localID uint32) uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.tabGen == nil {
		n.tabGen = make(map[uint32]uint64)
	}
	gen := n.tabGen[localID] + 1
	n.tabGen[localID] = gen
	return gen
}

func (n *nativeTermUIProc) isCurrentTabGen(localID uint32, gen uint64) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return !n.closed && n.tabGen[localID] == gen
}

func (n *nativeTermUIProc) attachTabClient(localID uint32, gen uint64, cli *tunnel.RemoteTerminalClient) bool {
	n.mu.Lock()
	if n.closed || n.tabGen[localID] != gen {
		n.mu.Unlock()
		_ = cli.Detach()
		return false
	}
	prev := n.tabs[localID]
	n.tabs[localID] = cli
	n.mu.Unlock()
	if prev != nil && prev != cli {
		go prev.Detach()
	}
	return true
}

func (n *nativeTermUIProc) getTabClient(localID uint32) *tunnel.RemoteTerminalClient {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.tabs[localID]
}

func (n *nativeTermUIProc) removeTabClient(localID uint32, expected *tunnel.RemoteTerminalClient) *tunnel.RemoteTerminalClient {
	n.mu.Lock()
	defer n.mu.Unlock()
	cur := n.tabs[localID]
	if expected != nil && cur != expected {
		return nil
	}
	delete(n.tabs, localID)
	return cur
}

func (n *nativeTermUIProc) closeAllTabs() {
	n.mu.Lock()
	n.closed = true
	clis := make([]*tunnel.RemoteTerminalClient, 0, len(n.tabs))
	for _, c := range n.tabs {
		clis = append(clis, c)
	}
	n.tabs = make(map[uint32]*tunnel.RemoteTerminalClient)
	p := n.pipe
	n.pipe = nil
	n.mu.Unlock()

	for _, c := range clis {
		_ = c.Detach()
	}
	if p != nil {
		_ = p.Close()
	}
}

func (b *desktopTerminalBridge) serveNativeTermUI(n *nativeTermUIProc, p termUIConn) {
	profile, err := b.app.findRemoteProfileByID(n.profileID)
	deviceName := "远程设备"
	hostOS := ""
	savedUser, savedDomain, defaultUser := "", "", ""
	hasSaved := false
	if err == nil {
		deviceName = formatProfileDisplayName(profile)
		hostOS = tunnel.NormalizeHostOS(profile.HostOS)
		savedUser = strings.TrimSpace(profile.TerminalUsername)
		savedDomain = strings.TrimSpace(profile.TerminalDomain)
		hasSaved = savedUser != "" && profile.TerminalPassword != ""
		defaultUser = savedUser
		if defaultUser == "" {
			defaultUser = strings.TrimSpace(profile.Username)
		}
	}
	connected, routeLabel, rttMs := b.resolveRouteSummary(n.profileID)
	theme := "dark"
	if b.app.ResolveEffectiveIsLightTheme(b.app.GetUITheme()) {
		theme = "light"
	}
	_ = p.writeJSON(termUIMsgInit, map[string]any{
		"profileId":       n.profileID,
		"deviceName":      deviceName,
		"hostOs":          hostOS,
		"theme":           theme,
		"connected":       connected,
		"routeLabel":      routeLabel,
		"rttMs":           rttMs,
		"hasSavedCreds":   hasSaved,
		"savedUsername":   savedUser,
		"savedDomain":     savedDomain,
		"defaultUsername": defaultUser,
	})
	_ = p.writeJSON(termUIMsgNetworkStatus, n.buildNetworkStatusPayload())

	stopCh := make(chan struct{})
	defer close(stopCh)

	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				c, rl, rtt := b.resolveRouteSummary(n.profileID)
				th := "dark"
				if b.app.ResolveEffectiveIsLightTheme(b.app.GetUITheme()) {
					th = "light"
				}
				if wErr := p.writeJSON(termUIMsgRouteStatus, map[string]any{
					"connected":  c,
					"routeLabel": rl,
					"rttMs":      rtt,
					"theme":      th,
				}); wErr != nil {
					log.Printf("[term-pipe] route status write stopped: profile=%s err=%v", n.profileID, wErr)
					return
				}
				if wErr := p.writeJSON(termUIMsgNetworkStatus, n.buildNetworkStatusPayload()); wErr != nil {
					return
				}
			}
		}
	}()

	for {
		msgType, payload, rErr := p.readFrame()
		if rErr != nil {
			log.Printf("[term-pipe] read loop exited: profile=%s err=%v", n.profileID, rErr)
			return
		}
		switch msgType {
		case termUIMsgSyncSessions:
			var req struct {
				Passive bool `json:"passive"`
			}
			_ = json.Unmarshal(payload, &req)
			go n.handleSyncSessions(p, req.Passive)

		case termUIMsgOpenTab:
			var req struct {
				LocalID       uint32 `json:"localId"`
				Action        string `json:"action"`
				SessionID     string `json:"sessionId"`
				Shell         string `json:"shell"`
				Title         string `json:"title"`
				Cols          uint16 `json:"cols"`
				Rows          uint16 `json:"rows"`
				Elevated      *bool  `json:"elevated"`
				LastSeq       uint64 `json:"lastSeq"`
				UseSavedCreds bool   `json:"useSavedCreds"`
				Username      string `json:"username"`
				Password      string `json:"password"`
				Domain        string `json:"domain"`
				ForceLogon    bool   `json:"forceLogon"`
			}
			if json.Unmarshal(payload, &req) == nil && req.LocalID > 0 {
				go n.handleOpenTab(p, req.LocalID, tunnel.TerminalOpenRequest{
					Action:     req.Action,
					SessionID:  req.SessionID,
					Shell:      req.Shell,
					Title:      req.Title,
					Cols:       req.Cols,
					Rows:       req.Rows,
					Elevated:   req.Elevated,
					LastSeq:    req.LastSeq,
					ForceLogon: req.ForceLogon,
					Username:   req.Username,
					Password:   req.Password,
					Domain:     req.Domain,
					ClientName: tunnel.DefaultHostDisplayName(),
				}, req.UseSavedCreds)
			}

		case termUIMsgTabInput:
			if len(payload) > 4 {
				localID := binary.LittleEndian.Uint32(payload[:4])
				if cli := n.getTabClient(localID); cli != nil {
					_ = cli.WriteInput(payload[4:])
				}
			}

		case termUIMsgTabResize:
			if len(payload) >= 8 {
				localID := binary.LittleEndian.Uint32(payload[:4])
				cols := binary.LittleEndian.Uint16(payload[4:6])
				rows := binary.LittleEndian.Uint16(payload[6:8])
				if cols > 0 && rows > 0 {
					if cli := n.getTabClient(localID); cli != nil {
						_ = cli.Resize(cols, rows)
					}
				}
			}

		case termUIMsgTabDetach:
			if len(payload) >= 4 {
				localID := binary.LittleEndian.Uint32(payload[:4])
				if cli := n.removeTabClient(localID, nil); cli != nil {
					go cli.Detach()
				}
			}

		case termUIMsgTabKill:
			var req struct {
				LocalID   uint32 `json:"localId"`
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(payload, &req) == nil {
				cli := n.removeTabClient(req.LocalID, nil)
				if cli != nil {
					go cli.Kill()
				} else if strings.TrimSpace(req.SessionID) != "" {
					go func(sid string) {
						if s, err := b.acquireOrReuseTunnel(n.profileID); err == nil {
							ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
							defer cancel()
							_, _ = tunnel.KillRemoteTerminal(ctx, s.QUICConn(), sid)
						}
					}(strings.TrimSpace(req.SessionID))
				}
			}

		case termUIMsgTabRename:
			var req struct {
				LocalID   uint32 `json:"localId"`
				SessionID string `json:"sessionId"`
				Title     string `json:"title"`
			}
			if json.Unmarshal(payload, &req) == nil && strings.TrimSpace(req.SessionID) != "" {
				go func(localID uint32, sid, title string) {
					s, err := b.acquireOrReuseTunnel(n.profileID)
					if err != nil {
						return
					}
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					resp, err := tunnel.RenameRemoteTerminal(ctx, s.QUICConn(), sid, title)
					if err == nil && resp.OK && resp.Session != nil {
						_ = p.writeJSON(termUIMsgTabTitle, map[string]any{
							"localId":     localID,
							"sessionId":   sid,
							"title":       resp.Session.Title,
							"customTitle": resp.Session.CustomTitle,
						})
					}
				}(req.LocalID, strings.TrimSpace(req.SessionID), req.Title)
			}

		case termUIMsgTabReorder:
			var req struct {
				SessionIDs []string `json:"sessionIds"`
			}
			if json.Unmarshal(payload, &req) == nil && len(req.SessionIDs) > 0 {
				go func(ids []string) {
					s, err := b.acquireOrReuseTunnel(n.profileID)
					if err != nil {
						return
					}
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					resp, err := tunnel.ReorderRemoteTerminals(ctx, s.QUICConn(), ids)
					if err == nil && resp.OK {
						connected, routeLabel, rttMs := b.resolveRouteSummary(n.profileID)
						respHostOS := tunnel.NormalizeHostOS(resp.HostOS)
						if respHostOS == "" {
							if prof, pErr := b.app.findRemoteProfileByID(n.profileID); pErr == nil {
								respHostOS = tunnel.NormalizeHostOS(prof.HostOS)
							}
						}
						_ = p.writeJSON(termUIMsgSessions, map[string]any{
							"ok":         true,
							"hostOs":     respHostOS,
							"passive":    true,
							"sessions":   resp.Sessions,
							"connected":  connected,
							"routeLabel": routeLabel,
							"rttMs":      rttMs,
						})
					}
				}(req.SessionIDs)
			}

		case termUIMsgSaveCreds:
			var body struct {
				Username string `json:"username"`
				Password string `json:"password"`
				Domain   string `json:"domain"`
				Clear    bool   `json:"clear"`
			}
			if json.Unmarshal(payload, &body) == nil {
				go n.handleSaveCreds(p, body.Username, body.Password, body.Domain, body.Clear)
			}

		case termUIMsgSwitchRoute:
			var req struct {
				Kind string `json:"kind"`
				Addr string `json:"addr"`
			}
			if json.Unmarshal(payload, &req) == nil {
				go func(kind, addr string) {
					n.setNotice("正在切换通信线路...", 5*time.Second)
					_ = p.writeJSON(termUIMsgNetworkStatus, n.buildNetworkStatusPayload())
					if err := b.app.switchTerminalRoute(n.profileID, kind, addr); err != nil {
						n.setNotice(err.Error(), 6*time.Second)
					} else {
						n.setNotice("已切换通信线路，终端会话将自动恢复", 4*time.Second)
						go n.handleSyncSessions(p, true)
					}
					_ = p.writeJSON(termUIMsgNetworkStatus, n.buildNetworkStatusPayload())
				}(req.Kind, req.Addr)
			}

		case termUIMsgReconnect:
			go func() {
				n.setNotice("正在重新建立连接...", 5*time.Second)
				_ = p.writeJSON(termUIMsgNetworkStatus, n.buildNetworkStatusPayload())
				if err := b.app.reconnectTerminalTunnel(n.profileID); err != nil {
					n.setNotice(err.Error(), 6*time.Second)
				} else {
					n.setNotice("已重新连接", 3*time.Second)
					go n.handleSyncSessions(p, true)
				}
				_ = p.writeJSON(termUIMsgNetworkStatus, n.buildNetworkStatusPayload())
			}()

		case termUIMsgApplyNetCfg:
			var req viewerInboundCmd
			if json.Unmarshal(payload, &req) == nil {
				go func(cmd viewerInboundCmd) {
					if err := b.app.applyTerminalNetworkConfig(n.profileID, cmd); err != nil {
						n.setNotice(err.Error(), 6*time.Second)
					} else if cmd.ReconnectNow {
						n.setNotice("已应用新通道参数，正在重新连接", 4*time.Second)
						go n.handleSyncSessions(p, true)
					}
					_ = p.writeJSON(termUIMsgNetworkStatus, n.buildNetworkStatusPayload())
				}(req)
			}

		case termUIMsgStagePaste:
			var req struct {
				ReqID           uint32   `json:"reqId"`
				LocalID         uint32   `json:"localId"`
				Paths           []string `json:"paths"`
				Kind            string   `json:"kind"`
				DeleteAfterSend bool     `json:"deleteAfterSend"`
			}
			if json.Unmarshal(payload, &req) == nil && len(req.Paths) > 0 {
				go n.handleStagePaste(p, req.ReqID, req.LocalID, req.Paths, req.Kind, req.DeleteAfterSend)
			}
		}
	}
}

func (n *nativeTermUIProc) handleSyncSessions(p termUIConn, passive bool) {
	var sess *tunnel.ClientSession
	var err error
	if passive {
		sess = n.bridge.app.getHealthySharedSession(n.profileID)
		if sess == nil {
			_ = p.writeJSON(termUIMsgSessions, map[string]any{
				"ok":        false,
				"passive":   true,
				"errorCode": "tunnel_disconnected",
				"error":     "tunnel_disconnected",
			})
			return
		}
	} else {
		sess, err = n.bridge.acquireOrReuseTunnel(n.profileID)
		if err != nil {
			_ = p.writeJSON(termUIMsgSessions, map[string]any{
				"ok":      false,
				"passive": false,
				"error":   err.Error(),
			})
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := tunnel.ListRemoteTerminals(ctx, sess.QUICConn())
	if err != nil {
		_ = p.writeJSON(termUIMsgSessions, map[string]any{
			"ok":        false,
			"passive":   passive,
			"error":     err.Error(),
			"errorCode": resp.ErrorCode,
		})
		return
	}
	connected, routeLabel, rttMs := n.bridge.resolveRouteSummary(n.profileID)
	respHostOS := tunnel.NormalizeHostOS(resp.HostOS)
	if respHostOS == "" {
		if prof, pErr := n.bridge.app.findRemoteProfileByID(n.profileID); pErr == nil {
			respHostOS = tunnel.NormalizeHostOS(prof.HostOS)
		}
	}
	_ = p.writeJSON(termUIMsgSessions, map[string]any{
		"ok":         resp.OK,
		"hostOs":     respHostOS,
		"passive":    passive,
		"error":      resp.Error,
		"errorCode":  resp.ErrorCode,
		"sessions":   resp.Sessions,
		"shells":     resp.AvailableShells,
		"connected":  connected,
		"routeLabel": routeLabel,
		"rttMs":      rttMs,
	})
}

func (n *nativeTermUIProc) handleOpenTab(p termUIConn, localID uint32, req tunnel.TerminalOpenRequest, useSavedCreds bool) {
	gen := n.beginTabOpen(localID)
	profile, err := n.bridge.app.findRemoteProfileByID(n.profileID)
	if err != nil {
		if n.isCurrentTabGen(localID, gen) {
			_ = p.writeJSON(termUIMsgTabError, map[string]any{"localId": localID, "action": req.Action, "error": err.Error()})
		}
		return
	}
	if req.Username == "" || req.Password == "" {
		if useSavedCreds {
			if strings.TrimSpace(profile.TerminalUsername) != "" && profile.TerminalPassword != "" {
				req.Username = strings.TrimSpace(profile.TerminalUsername)
				req.Password = profile.TerminalPassword
				req.Domain = strings.TrimSpace(profile.TerminalDomain)
			} else if strings.TrimSpace(profile.Username) != "" && profile.Password != "" {
				req.Username = strings.TrimSpace(profile.Username)
				req.Password = profile.Password
				req.Domain = strings.TrimSpace(profile.Domain)
			}
		}
	}
	sess, err := n.bridge.acquireOrReuseTunnel(n.profileID)
	if err != nil {
		log.Printf("[term-pipe] openTab tunnel error: profile=%s localId=%d action=%s err=%v", n.profileID, localID, req.Action, err)
		if n.isCurrentTabGen(localID, gen) {
			_ = p.writeJSON(termUIMsgTabError, map[string]any{"localId": localID, "action": req.Action, "error": err.Error()})
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	cli, resp, err := tunnel.OpenRemoteTerminal(ctx, sess.QUICConn(), req)
	cancel()
	if err != nil {
		log.Printf("[term-pipe] openTab rpc error: profile=%s localId=%d action=%s code=%s err=%v", n.profileID, localID, req.Action, resp.ErrorCode, err)
		if n.isCurrentTabGen(localID, gen) {
			_ = p.writeJSON(termUIMsgTabError, map[string]any{
				"localId":     localID,
				"action":      req.Action,
				"error":       err.Error(),
				"errorCode":   resp.ErrorCode,
				"defaultUser": resp.DefaultUser,
				"needsLogon":  resp.NeedsLogon,
			})
		}
		return
	}
	if !n.attachTabClient(localID, gen, cli) {
		return
	}
	connected, routeLabel, rttMs := n.bridge.resolveRouteSummary(n.profileID)
	respHostOS := tunnel.NormalizeHostOS(resp.HostOS)
	if respHostOS == "" {
		respHostOS = tunnel.NormalizeHostOS(profile.HostOS)
	}
	if err := p.writeJSON(termUIMsgTabOpened, map[string]any{
		"localId":         localID,
		"hostOs":          respHostOS,
		"session":         resp.Session,
		"availableShells": resp.AvailableShells,
		"replayBaseSeq":   resp.ReplayBaseSeq,
		"currentSeq":      resp.CurrentSeq,
		"connected":       connected,
		"routeLabel":      routeLabel,
		"rttMs":           rttMs,
	}); err != nil {
		log.Printf("[term-pipe] tabOpened write error: profile=%s localId=%d err=%v", n.profileID, localID, err)
		n.removeTabClient(localID, cli)
		_ = cli.Detach()
		return
	}

	defer func() {
		n.removeTabClient(localID, cli)
		_ = cli.Detach()
	}()
	for ev := range cli.Events() {
		if n.getTabClient(localID) != cli {
			return
		}
		switch ev.Kind {
		case "data":
			if len(ev.Data) == 0 {
				continue
			}
			pkt := make([]byte, 12+len(ev.Data))
			binary.LittleEndian.PutUint32(pkt[0:4], localID)
			binary.LittleEndian.PutUint64(pkt[4:12], ev.Seq)
			copy(pkt[12:], ev.Data)
			if err := p.writeFrame(termUIMsgTabData, pkt); err != nil {
				log.Printf("[term-pipe] tabData write error: profile=%s localId=%d err=%v", n.profileID, localID, err)
				return
			}
		case "title":
			if err := p.writeJSON(termUIMsgTabTitle, map[string]any{
				"localId": localID,
				"title":   ev.Title,
			}); err != nil {
				log.Printf("[term-pipe] tabTitle write error: profile=%s localId=%d err=%v", n.profileID, localID, err)
				return
			}
		case "exit":
			_ = p.writeJSON(termUIMsgTabExit, map[string]any{
				"localId":  localID,
				"exitCode": ev.ExitCode,
			})
			return
		case "closed":
			msg := ""
			if ev.Err != nil {
				msg = ev.Err.Error()
			}
			log.Printf("[term-pipe] tabClosed: profile=%s localId=%d err=%s", n.profileID, localID, msg)
			_ = p.writeJSON(termUIMsgTabClosed, map[string]any{
				"localId": localID,
				"error":   msg,
			})
			return
		}
	}
}

func (n *nativeTermUIProc) handleSaveCreds(p termUIConn, username, password, domain string, clear bool) {
	hasSaved, savedUser, savedDomain, err := n.bridge.app.saveTerminalCredentials(n.profileID, username, password, domain, clear)
	if err != nil {
		_ = p.writeJSON(termUIMsgCredsResult, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = p.writeJSON(termUIMsgCredsResult, map[string]any{
		"ok":            true,
		"hasSavedCreds": hasSaved,
		"savedUsername": savedUser,
		"savedDomain":   savedDomain,
	})
}

func (n *nativeTermUIProc) handleStagePaste(p termUIConn, reqID, localID uint32, paths []string, kind string, deleteAfterSend bool) {
	if deleteAfterSend {
		defer func() {
			for _, fp := range paths {
				if strings.TrimSpace(fp) != "" {
					_ = os.Remove(fp)
				}
			}
		}()
	}
	sendErr := func(msg string, unsupported bool) {
		_ = p.writeJSON(termUIMsgStagePasteResult, map[string]any{
			"reqId":       reqID,
			"localId":     localID,
			"ok":          false,
			"error":       msg,
			"unsupported": unsupported,
		})
	}
	s, err := n.bridge.acquireOrReuseTunnel(n.profileID)
	if err != nil {
		sendErr("隧道未连接: "+err.Error(), false)
		return
	}
	conn := s.QUICConn()
	if conn == nil {
		sendErr("隧道尚未就绪", false)
		return
	}
	sessionID := ""
	hostOS := ""
	if cli := n.getTabClient(localID); cli != nil {
		sessionID = cli.SessionInfo().SessionID
		hostOS = tunnel.NormalizeHostOS(cli.InitResp.HostOS)
	}
	if hostOS == "" {
		if prof, pErr := n.bridge.app.findRemoteProfileByID(n.profileID); pErr == nil {
			hostOS = tunnel.NormalizeHostOS(prof.HostOS)
		}
	}

	const maxFilesPerDrop = 16
	if len(paths) > maxFilesPerDrop {
		paths = paths[:maxFilesPerDrop]
	}
	stagedPaths := make([]string, 0, len(paths))
	for _, raw := range paths {
		lp := strings.TrimSpace(raw)
		if lp == "" {
			continue
		}
		resp, sErr := tunnel.StageRemoteTerminalPaste(context.Background(), conn, sessionID, lp, kind)
		if sErr != nil {
			sendErr(sErr.Error(), resp.ErrorCode == "invalid_action")
			return
		}
		if rOS := tunnel.NormalizeHostOS(resp.HostOS); rOS != "" {
			hostOS = rOS
		}
		if resp.StagedPath != "" {
			stagedPaths = append(stagedPaths, resp.StagedPath)
		}
	}
	if len(stagedPaths) == 0 {
		sendErr("没有可上传的有效文件", false)
		return
	}
	_ = p.writeJSON(termUIMsgStagePasteResult, map[string]any{
		"reqId":       reqID,
		"localId":     localID,
		"ok":          true,
		"pasteText":   tunnel.FormatStagedPathsForShell(stagedPaths, hostOS),
		"stagedPaths": stagedPaths,
		"count":       len(stagedPaths),
	})
}
