package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"
)

type headlessTunnelSlot struct {
	key    string
	peerID string
	dialMu sync.Mutex

	peer    HeadlessPeerProfile
	sess    *ClientSession
	hub     *PortForwardHub
	holders map[string]struct{}
}

// HeadlessTunnelPool maintains at most one active long-lived ClientSession (and shared
// PortForwardHub) per target peer inside the headless daemon so forwarding, FUSE mounts,
// `ldq term`, and `ldq forward run` all multiplex over a single QUIC connection.
type HeadlessTunnelPool struct {
	stateDir     string
	hostProvider func() *HostService
	cfgProvider  func() ServiceConfig
	dialClientFn func(context.Context, ClientConfig) (*ClientSession, error)

	mu     sync.Mutex
	closed bool
	slots  map[string]*headlessTunnelSlot
}

func NewHeadlessTunnelPool(
	stateDir string,
	hostProvider func() *HostService,
	cfgProvider func() ServiceConfig,
) *HeadlessTunnelPool {
	return &HeadlessTunnelPool{
		stateDir:     strings.TrimSpace(stateDir),
		hostProvider: hostProvider,
		cfgProvider:  cfgProvider,
		dialClientFn: StartClient,
		slots:        make(map[string]*headlessTunnelSlot),
	}
}

func (p *HeadlessTunnelPool) effectiveStateDir() string {
	if p.cfgProvider != nil {
		if d := strings.TrimSpace(p.cfgProvider().StateDir); d != "" {
			return d
		}
	}
	if p.stateDir != "" {
		return p.stateDir
	}
	return DefaultStateDir()
}

func (p *HeadlessTunnelPool) disableOverlayDiscovery() bool {
	if p.cfgProvider != nil {
		return p.cfgProvider().DisableOverlayDiscovery
	}
	return false
}

func (p *HeadlessTunnelPool) bindIP() string {
	if p.cfgProvider != nil {
		return strings.TrimSpace(p.cfgProvider().BindIP)
	}
	return ""
}

func headlessPoolKey(peer HeadlessPeerProfile) string {
	if fp := NormalizeFingerprint(peer.PeerCertFingerprint); len(fp) == 64 {
		return "fp:" + fp
	}
	return "id:" + strings.TrimSpace(peer.ID)
}

func isSessionHealthyForReuse(sess *ClientSession) bool {
	if sess == nil {
		return false
	}
	st := sess.Status()
	reason, _ := sess.SessionEnded()
	return st.Connected && !sess.IsHostUpdating() && reason == ""
}

func (p *HeadlessTunnelPool) attachLocalLoopInfoLocked(hub *PortForwardHub) {
	if hub == nil || p.hostProvider == nil {
		return
	}
	if host := p.hostProvider(); host != nil {
		hub.SetLocalHostFP(host.Fingerprint())
		hub.SetLocalLoopCoordinator(host.LoopCoordinator())
	}
}

// Acquire returns a healthy shared ClientSession and PortForwardHub for peer, dialing a new
// connection only if none exists (single-flight per peer). Callers must pair every successful
// Acquire with Release using the same holderKey.
func (p *HeadlessTunnelPool) Acquire(
	ctx context.Context,
	peer HeadlessPeerProfile,
	holderKey string,
	modeOverride string,
) (*ClientSession, *PortForwardHub, bool, error) {
	if p == nil {
		return nil, nil, false, errors.New("tunnel pool is nil")
	}
	norm := NormalizeHeadlessPeer(peer)
	key := headlessPoolKey(norm)
	holder := strings.TrimSpace(holderKey)
	if holder == "" {
		holder = "anon:" + newLoopTraceID("h")
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, false, errors.New("共享隧道池已关闭")
	}
	slot := p.slots[key]
	if slot == nil {
		slot = &headlessTunnelSlot{
			key:     key,
			peerID:  norm.ID,
			peer:    norm,
			holders: make(map[string]struct{}),
		}
		p.slots[key] = slot
	}
	if isSessionHealthyForReuse(slot.sess) {
		slot.peer = norm
		slot.holders[holder] = struct{}{}
		sess := slot.sess
		hub := slot.hub
		p.mu.Unlock()
		return sess, hub, true, nil
	}
	p.mu.Unlock()

	// Single-flight dial per target peer so concurrent mount/forward/term callers share one connection.
	slot.dialMu.Lock()
	defer slot.dialMu.Unlock()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, false, errors.New("共享隧道池已关闭")
	}
	// Re-ensure slot is still registered (it may have been deleted while waiting for dialMu).
	if cur := p.slots[key]; cur != slot {
		p.slots[key] = slot
	}
	if isSessionHealthyForReuse(slot.sess) {
		slot.peer = norm
		slot.holders[holder] = struct{}{}
		sess := slot.sess
		hub := slot.hub
		p.mu.Unlock()
		return sess, hub, true, nil
	}
	oldSess := slot.sess
	slot.sess = nil
	slot.peer = norm
	p.mu.Unlock()

	if oldSess != nil {
		_ = oldSess.Close()
	}

	dialFn := p.dialClientFn
	if dialFn == nil {
		dialFn = StartClient
	}
	cfg := BuildClientConfigForHeadlessPeer(norm, p.effectiveStateDir(), modeOverride, nil, p.disableOverlayDiscovery())
	if bindIP := p.bindIP(); bindIP != "" {
		cfg.BindIP = bindIP
	}
	cfg.MaxTotalTimeout = 22 * time.Second

	dialCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	sess, err := dialFn(dialCtx, cfg)
	cancel()
	if err != nil {
		p.mu.Lock()
		if len(slot.holders) == 0 && slot.sess == nil && p.slots[key] == slot {
			delete(p.slots, key)
			if slot.hub != nil {
				slot.hub.Close()
				slot.hub = nil
			}
		}
		p.mu.Unlock()
		return nil, nil, false, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = sess.Close()
		return nil, nil, false, errors.New("共享隧道池已关闭")
	}
	if slot.hub == nil {
		slot.hub = NewPortForwardHub(nil)
	}
	hub := slot.hub
	p.attachLocalLoopInfoLocked(hub)
	slot.sess = sess
	slot.peer = norm
	slot.holders[holder] = struct{}{}
	p.mu.Unlock()

	sess.SetForwardHub(hub)
	hub.AttachSession(sess)
	log.Printf("[headless-pool] ✅ 已建立共享长连接: peer=%s route=%s", norm.Name, sess.Status().ModeLabel)
	return sess, hub, false, nil
}

// GetHealthy returns the current live session and hub for peer if already connected, without dialing.
func (p *HeadlessTunnelPool) GetHealthy(peer HeadlessPeerProfile) (*ClientSession, *PortForwardHub) {
	if p == nil {
		return nil, nil
	}
	key := headlessPoolKey(NormalizeHeadlessPeer(peer))
	p.mu.Lock()
	defer p.mu.Unlock()
	slot := p.slots[key]
	if slot == nil || !isSessionHealthyForReuse(slot.sess) {
		return nil, nil
	}
	return slot.sess, slot.hub
}

// InvalidateSession closes deadSess only if it is still the active session for peer,
// preserving any newer replacement session or shared PortForwardHub rules.
func (p *HeadlessTunnelPool) InvalidateSession(peer HeadlessPeerProfile, deadSess *ClientSession) {
	if p == nil || deadSess == nil {
		return
	}
	key := headlessPoolKey(NormalizeHeadlessPeer(peer))
	p.mu.Lock()
	slot := p.slots[key]
	var toClose *ClientSession
	if slot != nil && slot.sess == deadSess {
		toClose = slot.sess
		slot.sess = nil
	}
	p.mu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

// Release releases one holder reference. The shared session and hub are torn down only when
// the last holder disconnects (and the hub holds no persistent or ephemeral rules).
func (p *HeadlessTunnelPool) Release(peer HeadlessPeerProfile, sess *ClientSession, holderKey string) {
	if p == nil {
		return
	}
	key := headlessPoolKey(NormalizeHeadlessPeer(peer))
	var (
		closeSess *ClientSession
		closeHub  *PortForwardHub
	)
	p.mu.Lock()
	slot := p.slots[key]
	if slot != nil {
		delete(slot.holders, strings.TrimSpace(holderKey))
		if len(slot.holders) == 0 && (slot.hub == nil || (!slot.hub.HasBaseRules() && !slot.hub.HasEphemeralRules())) {
			closeSess = slot.sess
			closeHub = slot.hub
			slot.sess = nil
			slot.hub = nil
			delete(p.slots, key)
		}
	}
	p.mu.Unlock()
	if closeHub != nil {
		closeHub.Close()
	}
	if closeSess != nil {
		_ = closeSess.Close()
	} else if sess != nil {
		// Never close a still-referenced shared session.
		_ = sess
	}
}

// Summaries returns live tunnel summaries keyed by peer ID for CLI status reuse.
func (p *HeadlessTunnelPool) Summaries() map[string]DesktopCLITunnelSummary {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]DesktopCLITunnelSummary, len(p.slots))
	for _, slot := range p.slots {
		if slot == nil || slot.sess == nil || !isSessionHealthyForReuse(slot.sess) {
			continue
		}
		st := slot.sess.Status()
		out[slot.peerID] = DesktopCLITunnelSummary{
			Connected:   true,
			ModeLabel:   st.ModeLabel,
			ActiveRoute: st.ActiveRoute,
			ActiveAddr:  st.ActiveAddr,
			RttMs:       st.RttMs,
		}
	}
	return out
}

func (p *HeadlessTunnelPool) Close() {
	if p == nil {
		return
	}
	var (
		toCloseSess []*ClientSession
		toCloseHub  []*PortForwardHub
	)
	p.mu.Lock()
	p.closed = true
	for k, slot := range p.slots {
		if slot.hub != nil {
			toCloseHub = append(toCloseHub, slot.hub)
		}
		if slot.sess != nil {
			toCloseSess = append(toCloseSess, slot.sess)
		}
		delete(p.slots, k)
	}
	p.mu.Unlock()
	for _, h := range toCloseHub {
		h.Close()
	}
	for _, s := range toCloseSess {
		_ = s.Close()
	}
}

func headlessTunnelSummaryFromSess(sess *ClientSession) *DesktopCLITunnelSummary {
	if sess == nil {
		return nil
	}
	st := sess.Status()
	reason, _ := sess.SessionEnded()
	return &DesktopCLITunnelSummary{
		Connected:   st.Connected && !sess.IsHostUpdating() && reason == "",
		ModeLabel:   st.ModeLabel,
		ActiveRoute: st.ActiveRoute,
		ActiveAddr:  st.ActiveAddr,
		RttMs:       st.RttMs,
	}
}

// HandleCLIBridgeConn serves the shared CLI tunnel reuse protocol inside the headless daemon.
func (p *HeadlessTunnelPool) HandleCLIBridgeConn(
	fwdMgr *HeadlessForwardManager,
	req DesktopCLIBridgeRequest,
	conn io.ReadWriteCloser,
) {
	replyErr := func(msg string) {
		_ = WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{OK: false, Error: msg})
	}
	loadPeerByID := func(id string) (HeadlessPeerProfile, error) {
		peers, err := LoadHeadlessPeers(p.effectiveStateDir())
		if err != nil {
			return HeadlessPeerProfile{}, err
		}
		target, _, err := ResolveHeadlessPeer(peers, id)
		return target, err
	}

	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "ping":
		forwards := make(map[string]DesktopCLIForwardSummary)
		if fwdMgr != nil {
			for _, f := range fwdMgr.Statuses() {
				forwards[f.PeerID] = DesktopCLIForwardSummary{
					ProfileID:   f.PeerID,
					Enabled:     f.Running,
					Connecting:  f.Connecting,
					Connected:   f.Connected,
					ModeLabel:   f.ModeLabel,
					ActiveRoute: f.ActiveRoute,
					Error:       f.Error,
					Rules:       append([]PortForwardRule(nil), f.Rules...),
					Statuses:    append([]PortForwardRuleStatus(nil), f.Statuses...),
				}
			}
		}
		_ = WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
			OK:       true,
			StateDir: p.effectiveStateDir(),
			Tunnels:  p.Summaries(),
			Forwards: forwards,
		})

	case "term_list":
		peer, err := loadPeerByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		holderKey := "cli-term-list:" + newLoopTraceID("h")
		sess, _, _, err := p.Acquire(context.Background(), peer, holderKey, "")
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer p.Release(peer, sess, holderKey)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		termResp, lErr := ListRemoteTerminals(ctx, sess.QUICConn())
		cancel()
		if lErr != nil {
			replyErr(lErr.Error())
			return
		}
		_ = WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
			OK:       true,
			Tunnel:   headlessTunnelSummaryFromSess(sess),
			TermResp: &termResp,
		})

	case "term_kill":
		peer, err := loadPeerByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		holderKey := "cli-term-kill:" + newLoopTraceID("h")
		sess, _, _, err := p.Acquire(context.Background(), peer, holderKey, "")
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer p.Release(peer, sess, holderKey)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		termResp, kErr := KillRemoteTerminal(ctx, sess.QUICConn(), req.SessionID)
		cancel()
		if kErr != nil {
			replyErr(kErr.Error())
			return
		}
		_ = WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
			OK:       true,
			Tunnel:   headlessTunnelSummaryFromSess(sess),
			TermResp: &termResp,
		})

	case "term_rename":
		peer, err := loadPeerByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		holderKey := "cli-term-rename:" + newLoopTraceID("h")
		sess, _, _, err := p.Acquire(context.Background(), peer, holderKey, "")
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer p.Release(peer, sess, holderKey)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		termResp, rErr := RenameRemoteTerminal(ctx, sess.QUICConn(), req.SessionID, req.Title)
		cancel()
		if rErr != nil {
			replyErr(rErr.Error())
			return
		}
		_ = WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
			OK:       true,
			Tunnel:   headlessTunnelSummaryFromSess(sess),
			TermResp: &termResp,
		})

	case "term_open":
		if req.TermReq == nil {
			replyErr("缺少终端打开参数")
			return
		}
		peer, err := loadPeerByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		holderKey := "cli-term:" + newLoopTraceID("h")
		sess, _, reused, err := p.Acquire(context.Background(), peer, holderKey, "")
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer p.Release(peer, sess, holderKey)
		openReq := *req.TermReq
		if strings.TrimSpace(openReq.ClientName) == "" {
			openReq.ClientName = DefaultHostDisplayName()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cli, termResp, oErr := OpenRemoteTerminal(ctx, sess.QUICConn(), openReq)
		cancel()
		if oErr != nil {
			_ = WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
				OK:       false,
				Error:    oErr.Error(),
				Tunnel:   headlessTunnelSummaryFromSess(sess),
				TermResp: &termResp,
			})
			return
		}
		defer cli.Detach()
		if reused {
			log.Printf("[headless-pool] ⚡ CLI 终端复用共享长连接: peer=%s session=%s", peer.Name, cli.SessionInfo().SessionID)
		}
		if err := WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
			OK:       true,
			Tunnel:   headlessTunnelSummaryFromSess(sess),
			TermResp: &termResp,
		}); err != nil {
			return
		}
		bridgeRemoteTerminalStream(conn, cli)

	case "forward_run":
		if len(req.Rules) == 0 {
			replyErr("缺少端口映射规则")
			return
		}
		peer, err := loadPeerByID(req.ProfileID)
		if err != nil {
			replyErr(err.Error())
			return
		}
		holderKey := "cli-fwd:" + newLoopTraceID("h")
		sess, hub, reused, err := p.Acquire(context.Background(), peer, holderKey, "")
		if err != nil {
			replyErr(err.Error())
			return
		}
		defer p.Release(peer, sess, holderKey)
		if err := hub.SetEphemeralRules(holderKey, req.Rules); err != nil {
			replyErr(err.Error())
			return
		}
		defer hub.RemoveEphemeralRules(holderKey)
		if reused {
			log.Printf("[headless-pool] ⚡ CLI 端口映射复用共享长连接: peer=%s rules=%d", peer.Name, len(req.Rules))
		}
		bridgeForwardRunStream(conn, sess, hub, holderKey)

	default:
		replyErr("未知桥接动作: " + req.Action)
	}
}

// BridgeRemoteTerminalStream pumps duplex terminal events and input frames over conn.
func BridgeRemoteTerminalStream(conn io.ReadWriteCloser, cli *RemoteTerminalClient) {
	bridgeRemoteTerminalStream(conn, cli)
}

func bridgeRemoteTerminalStream(conn io.ReadWriteCloser, cli *RemoteTerminalClient) {
	var writeMu sync.Mutex
	doneCh := make(chan struct{})
	var closeOnce sync.Once
	signalDone := func() { closeOnce.Do(func() { close(doneCh) }) }

	go func() {
		defer signalDone()
		for {
			msgType, payload, rErr := ReadDesktopCLIFrame(conn)
			if rErr != nil {
				return
			}
			switch msgType {
			case DesktopCLIFrameInput:
				if len(payload) > 0 {
					_ = cli.WriteInput(payload)
				}
			case DesktopCLIFrameResize:
				if len(payload) >= 4 {
					cols := binary.LittleEndian.Uint16(payload[0:2])
					rows := binary.LittleEndian.Uint16(payload[2:4])
					_ = cli.Resize(cols, rows)
				}
			case DesktopCLIFrameKill:
				_ = cli.Kill()
				return
			case DesktopCLIFrameDetach:
				_ = cli.Detach()
				return
			}
		}
	}()

	for {
		select {
		case <-doneCh:
			return
		case ev, ok := <-cli.Events():
			if !ok {
				signalDone()
				return
			}
			writeMu.Lock()
			var wErr error
			switch ev.Kind {
			case "data":
				if len(ev.Data) > 0 {
					wErr = WriteDesktopCLIFrame(conn, DesktopCLIFrameData, ev.Data)
				}
			case "title":
				wErr = WriteDesktopCLIFrame(conn, DesktopCLIFrameTitle, []byte(ev.Title))
			case "exit":
				var b [4]byte
				binary.LittleEndian.PutUint32(b[:], uint32(int32(ev.ExitCode)))
				wErr = WriteDesktopCLIFrame(conn, DesktopCLIFrameExit, b[:])
			case "closed":
				errText := ""
				if ev.Err != nil {
					errText = ev.Err.Error()
				}
				wErr = WriteDesktopCLIFrame(conn, DesktopCLIFrameClosed, []byte(errText))
			}
			writeMu.Unlock()
			if wErr != nil || ev.Kind == "exit" || ev.Kind == "closed" {
				signalDone()
				return
			}
		}
	}
}

// BridgeForwardRunStream publishes initial status and periodic updates until conn closes or session drops.
func BridgeForwardRunStream(conn io.ReadWriteCloser, sess *ClientSession, hub *PortForwardHub, groupID string) {
	bridgeForwardRunStream(conn, sess, hub, groupID)
}

func bridgeForwardRunStream(conn io.ReadWriteCloser, sess *ClientSession, hub *PortForwardHub, groupID string) {
	if err := WriteDesktopCLIJSON(conn, 0x01, DesktopCLIBridgeResponse{
		OK:                        true,
		Tunnel:                    headlessTunnelSummaryFromSess(sess),
		Statuses:                  hub.StatusesForGroup(groupID),
		ReverseForwardUnsupported: hub.ReverseForwardUnsupported(),
	}); err != nil {
		return
	}

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		for {
			msgType, _, err := ReadDesktopCLIFrame(conn)
			if err != nil || msgType == DesktopCLIFrameDetach || msgType == DesktopCLIFrameKill {
				return
			}
		}
	}()

	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-doneCh:
			return
		case <-ticker.C:
			st := sess.Status()
			reason, _ := sess.SessionEnded()
			ev := DesktopCLIForwardRunEvent{
				Connected:                 st.Connected && reason == "",
				ReverseForwardUnsupported: hub.ReverseForwardUnsupported(),
				Statuses:                  hub.StatusesForGroup(groupID),
			}
			if !ev.Connected {
				if st.Error != "" {
					ev.Error = st.Error
				} else if reason != "" {
					ev.Error = fmt.Sprintf("对端结束了会话 (%s)", reason)
				} else {
					ev.Error = "共享隧道连接已断开"
				}
			}
			if err := WriteDesktopCLIJSON(conn, DesktopCLIFrameForwardStatus, ev); err != nil {
				return
			}
			if !ev.Connected {
				return
			}
		}
	}
}
