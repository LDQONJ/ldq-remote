package tunnel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

type headlessForwardRunner struct {
	peerID     string
	hub        *PortForwardHub
	cancel     context.CancelFunc
	done       chan struct{}

	mu         sync.Mutex
	peer       HeadlessPeerProfile
	sess       *ClientSession
	connecting bool
	lastErr    string
}

func (r *headlessForwardRunner) setPeer(p HeadlessPeerProfile) {
	r.mu.Lock()
	r.peer = p
	r.mu.Unlock()
}

func (r *headlessForwardRunner) getPeer() HeadlessPeerProfile {
	r.mu.Lock()
	p := r.peer
	r.mu.Unlock()
	return p
}

func (r *headlessForwardRunner) statusSnapshot() HeadlessForwardPeerStatus {
	r.mu.Lock()
	p := r.peer
	sess := r.sess
	connecting := r.connecting
	lastErr := r.lastErr
	r.mu.Unlock()

	st := HeadlessForwardPeerStatus{
		PeerID:               p.ID,
		PeerName:             p.Name,
		PeerShortFingerprint: ShortFingerprint(p.PeerCertFingerprint),
		AutoStart:            p.PortForwardAutoStart,
		Running:              true,
		Connecting:           connecting,
		Error:                lastErr,
		Rules:                append([]PortForwardRule(nil), p.PortForwards...),
	}
	if sess != nil {
		ts := sess.Status()
		st.Connected = ts.Connected
		st.ModeLabel = ts.ModeLabel
		st.ActiveRoute = ts.ActiveRoute
		st.RttMs = ts.RttMs
		if ts.Connected {
			st.Connecting = false
			st.Error = ""
		} else if ts.Error != "" && st.Error == "" {
			st.Error = ts.Error
		}
	}
	if r.hub != nil {
		st.Statuses = r.hub.Statuses()
		st.ReverseForwardUnsupported = r.hub.ReverseForwardUnsupported()
	}
	return st
}

// HeadlessForwardManager supervises persistent standalone TCP port-forwarding tunnels
// inside the headless Linux daemon, preserving local listeners across reconnects and reboots.
type HeadlessForwardManager struct {
	stateDir     string
	hostProvider func() *HostService
	cfgProvider  func() ServiceConfig
	dialClientFn func(context.Context, ClientConfig) (*ClientSession, error)
	pool         *HeadlessTunnelPool

	mu      sync.Mutex
	closed  bool
	runners map[string]*headlessForwardRunner
}

// SetTunnelPool configures a shared HeadlessTunnelPool so persistent forwarding reuses
// the same single ClientSession per peer alongside FUSE mounts and CLI commands.
func (m *HeadlessForwardManager) SetTunnelPool(pool *HeadlessTunnelPool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.pool = pool
	m.mu.Unlock()
}

func NewHeadlessForwardManager(
	stateDir string,
	hostProvider func() *HostService,
	cfgProvider func() ServiceConfig,
) *HeadlessForwardManager {
	return &HeadlessForwardManager{
		stateDir:     strings.TrimSpace(stateDir),
		hostProvider: hostProvider,
		cfgProvider:  cfgProvider,
		dialClientFn: StartClient,
		runners:      make(map[string]*headlessForwardRunner),
	}
}

func (m *HeadlessForwardManager) effectiveStateDir() string {
	if m.cfgProvider != nil {
		if d := strings.TrimSpace(m.cfgProvider().StateDir); d != "" {
			return d
		}
	}
	if m.stateDir != "" {
		return m.stateDir
	}
	return DefaultStateDir()
}

func (m *HeadlessForwardManager) disableOverlayDiscovery() bool {
	if m.cfgProvider != nil {
		return m.cfgProvider().DisableOverlayDiscovery
	}
	return false
}

// StartAutoForwardPeers starts background forwarding runners for all saved peers with
// PortForwardAutoStart enabled and at least one enabled forwarding rule.
func (m *HeadlessForwardManager) StartAutoForwardPeers() {
	if m == nil {
		return
	}
	peers, err := LoadHeadlessPeers(m.effectiveStateDir())
	if err != nil {
		log.Printf("[headless-fwd] ⚠️ 加载远端设备档案失败: %v", err)
		return
	}
	for _, p := range peers {
		if p.PortForwardAutoStart && hasEnabledPortForwardRule(p.PortForwards) {
			if _, sErr := m.ensureRunner(p); sErr != nil {
				log.Printf("[headless-fwd] ⚠️ 自动启动端口映射失败 (peer=%s): %v", p.Name, sErr)
			}
		}
	}
}

func (m *HeadlessForwardManager) ensureRunner(peer HeadlessPeerProfile) (HeadlessForwardPeerStatus, error) {
	norm := NormalizeHeadlessPeer(peer)
	if !hasEnabledPortForwardRule(norm.PortForwards) {
		return HeadlessForwardPeerStatus{}, errors.New("该设备暂无启用中的端口映射规则，请先添加并启用规则")
	}
	if err := ValidatePortForwardRules(norm.PortForwards); err != nil {
		return HeadlessForwardPeerStatus{}, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return HeadlessForwardPeerStatus{}, errors.New("端口映射管理器已关闭")
	}
	if existing := m.runners[norm.ID]; existing != nil {
		existing.setPeer(norm)
		if existing.hub != nil {
			_ = existing.hub.SetRules(norm.PortForwards)
		}
		st := existing.statusSnapshot()
		m.mu.Unlock()
		return st, nil
	}

	hub := NewPortForwardHub(norm.PortForwards)
	if m.hostProvider != nil {
		if host := m.hostProvider(); host != nil {
			hub.SetLocalHostFP(host.Fingerprint())
			hub.SetLocalLoopCoordinator(host.LoopCoordinator())
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	runner := &headlessForwardRunner{
		peerID:     norm.ID,
		hub:        hub,
		cancel:     cancel,
		done:       make(chan struct{}),
		peer:       norm,
		connecting: true,
	}
	m.runners[norm.ID] = runner
	m.mu.Unlock()

	go m.superviseRunner(ctx, runner)
	return runner.statusSnapshot(), nil
}

func (m *HeadlessForwardManager) superviseRunner(ctx context.Context, r *headlessForwardRunner) {
	defer close(r.done)
	m.mu.Lock()
	pool := m.pool
	m.mu.Unlock()
	holderKey := "fwd:" + r.peerID

	defer func() {
		r.mu.Lock()
		sess := r.sess
		peer := r.peer
		r.sess = nil
		r.connecting = false
		r.mu.Unlock()
		if pool != nil {
			if r.hub != nil {
				_ = r.hub.SetRules(nil)
			}
			pool.Release(peer, sess, holderKey)
		} else {
			if sess != nil {
				_ = sess.Close()
			}
			if r.hub != nil {
				r.hub.Close()
			}
		}
	}()

	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		peer := r.getPeer()
		r.mu.Lock()
		r.connecting = true
		r.mu.Unlock()

		var (
			sess *ClientSession
			err  error
		)
		if pool != nil {
			var sharedHub *PortForwardHub
			sess, sharedHub, _, err = pool.Acquire(ctx, peer, holderKey, "")
			if err == nil && sharedHub != nil {
				r.mu.Lock()
				oldHub := r.hub
				r.hub = sharedHub
				r.mu.Unlock()
				if oldHub != nil && oldHub != sharedHub {
					sharedHub.MergeEphemeralFrom(oldHub)
					oldHub.Close()
				}
				_ = sharedHub.SetRules(peer.PortForwards)
			}
		} else {
			if m.hostProvider != nil && r.hub != nil {
				if host := m.hostProvider(); host != nil {
					r.hub.SetLocalHostFP(host.Fingerprint())
					r.hub.SetLocalLoopCoordinator(host.LoopCoordinator())
				}
			}

			dialFn := m.dialClientFn
			if dialFn == nil {
				dialFn = StartClient
			}
			cfg := BuildClientConfigForHeadlessPeer(peer, m.effectiveStateDir(), "", r.hub, m.disableOverlayDiscovery())
			if m.cfgProvider != nil {
				if bindIP := strings.TrimSpace(m.cfgProvider().BindIP); bindIP != "" {
					cfg.BindIP = bindIP
				}
			}
			cfg.MaxTotalTimeout = 20 * time.Second

			dialCtx, dialCancel := context.WithTimeout(ctx, 22*time.Second)
			sess, err = dialFn(dialCtx, cfg)
			dialCancel()
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.mu.Lock()
			r.connecting = false
			r.lastErr = err.Error()
			r.mu.Unlock()
			log.Printf("[headless-fwd] ⚠️ 连接 %s 失败: %v（%s 后重试）", peer.Name, err, backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
			continue
		}

		backoff = 2 * time.Second
		if pool == nil && r.hub != nil {
			r.hub.AttachSession(sess)
		}
		r.mu.Lock()
		r.sess = sess
		r.connecting = false
		r.lastErr = ""
		r.mu.Unlock()
		log.Printf("[headless-fwd] ✅ 端口映射隧道已就绪: peer=%s route=%s", peer.Name, sess.Status().ModeLabel)

		ticker := time.NewTicker(2 * time.Second)
		disconnected := false
		for !disconnected {
			select {
			case <-ctx.Done():
				ticker.Stop()
				return
			case <-ticker.C:
				st := sess.Status()
				reason, _ := sess.SessionEnded()
				if !st.Connected || reason != "" {
					errMsg := st.Error
					if errMsg == "" && reason != "" {
						errMsg = "对端已结束会话 (" + reason + ")"
					}
					if errMsg == "" {
						errMsg = "端口映射隧道已断开"
					}
					r.mu.Lock()
					r.lastErr = errMsg
					r.sess = nil
					r.mu.Unlock()
					if pool != nil {
						pool.InvalidateSession(peer, sess)
					} else {
						_ = sess.Close()
					}
					disconnected = true
				}
			}
		}
		ticker.Stop()

		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// StartPeer persists PortForwardAutoStart=true and starts (or updates) the background runner.
func (m *HeadlessForwardManager) StartPeer(selector string) (HeadlessForwardPeerStatus, error) {
	if m == nil {
		return HeadlessForwardPeerStatus{}, errors.New("端口映射管理器未初始化")
	}
	var target HeadlessPeerProfile
	_, err := MutateHeadlessPeers(m.effectiveStateDir(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
		p, idx, rErr := ResolveHeadlessPeer(peers, selector)
		if rErr != nil {
			return peers, false, rErr
		}
		if !hasEnabledPortForwardRule(p.PortForwards) {
			return peers, false, fmt.Errorf("设备「%s」暂无启用中的端口映射规则，请先执行 forward add 添加规则", p.Name)
		}
		if vErr := ValidatePortForwardRules(p.PortForwards); vErr != nil {
			return peers, false, vErr
		}
		p.PortForwardAutoStart = true
		p.UpdatedAtMs = time.Now().UnixMilli()
		peers[idx] = p
		target = p
		return peers, true, nil
	})
	if err != nil {
		return HeadlessForwardPeerStatus{}, err
	}
	return m.ensureRunner(target)
}

// StopPeer stops the background runner for a peer and optionally clears PortForwardAutoStart.
func (m *HeadlessForwardManager) StopPeer(selector string, persistDisable bool) error {
	if m == nil {
		return nil
	}
	var targetID string
	if persistDisable {
		_, err := MutateHeadlessPeers(m.effectiveStateDir(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			p, idx, rErr := ResolveHeadlessPeer(peers, selector)
			if rErr != nil {
				return peers, false, rErr
			}
			targetID = p.ID
			if !p.PortForwardAutoStart {
				return peers, false, nil
			}
			p.PortForwardAutoStart = false
			p.UpdatedAtMs = time.Now().UnixMilli()
			peers[idx] = p
			return peers, true, nil
		})
		if err != nil {
			return err
		}
	} else {
		peers, _ := LoadHeadlessPeers(m.effectiveStateDir())
		if p, _, rErr := ResolveHeadlessPeer(peers, selector); rErr == nil {
			targetID = p.ID
		} else {
			targetID = strings.TrimSpace(selector)
		}
	}
	return m.stopRunnerByID(targetID)
}

func (m *HeadlessForwardManager) stopRunnerByID(peerID string) error {
	if m == nil || strings.TrimSpace(peerID) == "" {
		return nil
	}
	m.mu.Lock()
	r := m.runners[peerID]
	delete(m.runners, peerID)
	m.mu.Unlock()
	if r != nil {
		r.cancel()
		<-r.done
	}
	return nil
}

// StopAll stops all background forward runners and optionally clears PortForwardAutoStart on all peers.
func (m *HeadlessForwardManager) StopAll(persistDisable bool) {
	if m == nil {
		return
	}
	if persistDisable {
		_, _ = MutateHeadlessPeers(m.effectiveStateDir(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			changed := false
			now := time.Now().UnixMilli()
			for i := range peers {
				if peers[i].PortForwardAutoStart {
					peers[i].PortForwardAutoStart = false
					peers[i].UpdatedAtMs = now
					changed = true
				}
			}
			return peers, changed, nil
		})
	}
	m.mu.Lock()
	toStop := make([]*headlessForwardRunner, 0, len(m.runners))
	for id, r := range m.runners {
		toStop = append(toStop, r)
		delete(m.runners, id)
	}
	m.mu.Unlock()
	for _, r := range toStop {
		r.cancel()
		<-r.done
	}
}

// SyncPeer updates an active runner's rules or stops it if no enabled rules remain.
func (m *HeadlessForwardManager) SyncPeer(peer HeadlessPeerProfile) {
	if m == nil {
		return
	}
	norm := NormalizeHeadlessPeer(peer)
	m.mu.Lock()
	r := m.runners[norm.ID]
	m.mu.Unlock()
	if r == nil {
		return
	}
	if !hasEnabledPortForwardRule(norm.PortForwards) {
		_ = m.stopRunnerByID(norm.ID)
		return
	}
	r.setPeer(norm)
	if r.hub != nil {
		_ = r.hub.SetRules(norm.PortForwards)
	}
}

// HandleForwardOp executes an administrative port-forwarding mutation (add/remove/enable/disable/start/stop/stop_all).
func (m *HeadlessForwardManager) HandleForwardOp(req HeadlessForwardOpRequest) ([]HeadlessForwardPeerStatus, error) {
	if m == nil {
		return nil, errors.New("端口映射管理器未初始化")
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))
	switch op {
	case "stop_all":
		m.StopAll(true)
		return m.Statuses(), nil
	case "start":
		if _, err := m.StartPeer(req.PeerSelector); err != nil {
			return nil, err
		}
		return m.Statuses(), nil
	case "stop":
		if err := m.StopPeer(req.PeerSelector, true); err != nil {
			return nil, err
		}
		return m.Statuses(), nil
	case "add":
		if req.Rule == nil {
			return nil, errors.New("缺少端口映射规则参数")
		}
		var updatedPeer HeadlessPeerProfile
		_, err := MutateHeadlessPeers(m.effectiveStateDir(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			p, idx, rErr := ResolveHeadlessPeer(peers, req.PeerSelector)
			if rErr != nil {
				return peers, false, rErr
			}
			nextRules := append([]PortForwardRule(nil), p.PortForwards...)
			nextRules = append(nextRules, *req.Rule)
			normRules := NormalizePortForwardRules(nextRules)
			if vErr := ValidatePortForwardRules(normRules); vErr != nil {
				return peers, false, vErr
			}
			p.PortForwards = normRules
			if req.StartNow && hasEnabledPortForwardRule(normRules) {
				p.PortForwardAutoStart = true
			}
			p.UpdatedAtMs = time.Now().UnixMilli()
			peers[idx] = p
			updatedPeer = p
			return peers, true, nil
		})
		if err != nil {
			return nil, err
		}
		if req.StartNow && hasEnabledPortForwardRule(updatedPeer.PortForwards) {
			if _, sErr := m.ensureRunner(updatedPeer); sErr != nil {
				return nil, sErr
			}
		} else {
			m.SyncPeer(updatedPeer)
		}
		return m.Statuses(), nil
	case "remove":
		var updatedPeer HeadlessPeerProfile
		_, err := MutateHeadlessPeers(m.effectiveStateDir(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			p, idx, rErr := ResolveHeadlessPeer(peers, req.PeerSelector)
			if rErr != nil {
				return peers, false, rErr
			}
			_, rIdx, ruleErr := ResolvePortForwardRule(p.PortForwards, req.RuleSelector)
			if ruleErr != nil {
				return peers, false, ruleErr
			}
			nextRules := append([]PortForwardRule(nil), p.PortForwards[:rIdx]...)
			nextRules = append(nextRules, p.PortForwards[rIdx+1:]...)
			p.PortForwards = nextRules
			if !hasEnabledPortForwardRule(nextRules) {
				p.PortForwardAutoStart = false
			}
			p.UpdatedAtMs = time.Now().UnixMilli()
			peers[idx] = p
			updatedPeer = p
			return peers, true, nil
		})
		if err != nil {
			return nil, err
		}
		m.SyncPeer(updatedPeer)
		return m.Statuses(), nil
	case "enable", "disable":
		enable := op == "enable"
		var updatedPeer HeadlessPeerProfile
		_, err := MutateHeadlessPeers(m.effectiveStateDir(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			p, idx, rErr := ResolveHeadlessPeer(peers, req.PeerSelector)
			if rErr != nil {
				return peers, false, rErr
			}
			_, rIdx, ruleErr := ResolvePortForwardRule(p.PortForwards, req.RuleSelector)
			if ruleErr != nil {
				return peers, false, ruleErr
			}
			nextRules := append([]PortForwardRule(nil), p.PortForwards...)
			nextRules[rIdx].Enabled = enable
			if vErr := ValidatePortForwardRules(nextRules); vErr != nil {
				return peers, false, vErr
			}
			p.PortForwards = nextRules
			p.UpdatedAtMs = time.Now().UnixMilli()
			peers[idx] = p
			updatedPeer = p
			return peers, true, nil
		})
		if err != nil {
			return nil, err
		}
		m.SyncPeer(updatedPeer)
		return m.Statuses(), nil
	default:
		return nil, fmt.Errorf("未知端口映射操作: %s", req.Op)
	}
}

// Statuses returns the combined saved rules and live runtime status for all peers with rules or active runners.
func (m *HeadlessForwardManager) Statuses() []HeadlessForwardPeerStatus {
	if m == nil {
		return nil
	}
	peers, _ := LoadHeadlessPeers(m.effectiveStateDir())
	byID := make(map[string]HeadlessForwardPeerStatus, len(peers))
	order := make([]string, 0, len(peers))
	for _, p := range peers {
		if len(p.PortForwards) == 0 && !p.PortForwardAutoStart {
			continue
		}
		byID[p.ID] = HeadlessForwardPeerStatus{
			PeerID:               p.ID,
			PeerName:             p.Name,
			PeerShortFingerprint: ShortFingerprint(p.PeerCertFingerprint),
			AutoStart:            p.PortForwardAutoStart,
			Rules:                append([]PortForwardRule(nil), p.PortForwards...),
		}
		order = append(order, p.ID)
	}

	m.mu.Lock()
	runners := make([]*headlessForwardRunner, 0, len(m.runners))
	for _, r := range m.runners {
		runners = append(runners, r)
	}
	m.mu.Unlock()

	for _, r := range runners {
		st := r.statusSnapshot()
		if _, exists := byID[st.PeerID]; !exists {
			order = append(order, st.PeerID)
		}
		byID[st.PeerID] = st
	}

	out := make([]HeadlessForwardPeerStatus, 0, len(order))
	for _, id := range order {
		if st, ok := byID[id]; ok {
			out = append(out, st)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Running != out[j].Running {
			return out[i].Running
		}
		return strings.ToLower(out[i].PeerName) < strings.ToLower(out[j].PeerName)
	})
	return out
}

// Close shuts down all active port-forwarding runners without clearing persistent autostart flags.
func (m *HeadlessForwardManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	toStop := make([]*headlessForwardRunner, 0, len(m.runners))
	for id, r := range m.runners {
		toStop = append(toStop, r)
		delete(m.runners, id)
	}
	m.mu.Unlock()
	for _, r := range toStop {
		r.cancel()
		<-r.done
	}
}
