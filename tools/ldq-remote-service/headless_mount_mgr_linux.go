//go:build linux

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

	"github.com/hanwen/go-fuse/v2/fuse"
)

// RunForegroundRemoteMount connects to opts.Peer, mounts its remote filesystem at opts.MountPoint,
// and blocks until ctx is canceled or the mount is externally unmounted.
func RunForegroundRemoteMount(ctx context.Context, opts ForegroundMountOptions) error {
	peer := NormalizeHeadlessPeer(opts.Peer)
	mp := strings.TrimSpace(opts.MountPoint)
	if mp == "" {
		mp = DefaultMountPointForPeer(peer.Name)
	}
	rule := NormalizeMountRule(MountRule{
		RemotePath: opts.RemotePath,
		MountPoint: mp,
		ReadOnly:   opts.ReadOnly,
		AllowOther: opts.AllowOther,
		Enabled:    true,
	}, peer.Name)
	if err := ValidateMountRule(rule); err != nil {
		return err
	}

	diskCache, err := newMountDiskCache(opts.DiskCacheMaxMiB)
	if err != nil {
		return fmt.Errorf("初始化本地缓存目录失败: %w", err)
	}
	defer diskCache.Close()

	provider := newReconnectingMountConnProviderWithHooks(
		ctx,
		peer,
		opts.StateDir,
		opts.ModeOverride,
		opts.DisableOverlay,
		opts.BindIP,
		opts.AcquireSession,
		opts.ReleaseSession,
		opts.InvalidateSession,
	)
	if opts.OnStatusFn != nil {
		opts.OnStatusFn(provider.Status)
	}
	defer provider.Close()

	initCtx, initCancel := context.WithTimeout(ctx, 25*time.Second)
	conn, err := provider.Conn(initCtx)
	if err != nil {
		initCancel()
		return fmt.Errorf("连接「%s」失败: %w", peer.Name, err)
	}
	roots, err := RemoteFileRootsOnConn(initCtx, conn)
	if err != nil {
		initCancel()
		return fmt.Errorf("获取「%s」远端文件系统根目录失败: %w", peer.Name, err)
	}

	mfs := newLDQMountFS(peer.Name, provider, roots, rule.RemotePath, rule.ReadOnly, opts.CacheTTL, diskCache)
	if opts.OnSpaceFn != nil {
		opts.OnSpaceFn(mfs.spaceSnapshot)
	}
	if rule.RemotePath != "" {
		targetRemote, isVRoot, ok := mfs.mapper.MountRelToRemote("")
		if !ok {
			initCancel()
			return fmt.Errorf("无效的远端目录路径: %q", rule.RemotePath)
		}
		if !isVRoot {
			ent, exists, sErr := mfs.statRemote(initCtx, targetRemote, false)
			if sErr != nil {
				initCancel()
				return fmt.Errorf("检查远端目录 %s 失败: %w", targetRemote, sErr)
			}
			if !exists {
				initCancel()
				return fmt.Errorf("远端目录不存在: %s", targetRemote)
			}
			if !ent.IsDir {
				initCancel()
				return fmt.Errorf("远端路径不是目录: %s", targetRemote)
			}
		}
	}
	initCancel()

	rootNode := &ldqMountNode{fs: mfs}
	srv, err := mountFUSEServer(rule.MountPoint, rootNode, peer.Name, rule.ReadOnly, rule.AllowOther, opts.CacheTTL)
	if err != nil {
		return err
	}

	if opts.OnReady != nil {
		var drives []string
		for _, d := range mfs.mapper.DriveEntriesFromRoots(roots) {
			drives = append(drives, d.Name)
		}
		opts.OnReady(ForegroundMountReadyInfo{
			PeerName:   peer.Name,
			MountPoint: rule.MountPoint,
			RemoteOS:   roots.OS,
			RemoteRoot: mfs.mapper.DisplayRoot(),
			Backend:    "fuse",
			ReadOnly:   rule.ReadOnly,
			Drives:     drives,
		})
	}

	waitCh := make(chan struct{})
	go func() {
		srv.Wait()
		close(waitCh)
	}()

	select {
	case <-waitCh:
		return nil
	case <-ctx.Done():
		if opts.OnUnmounting != nil {
			opts.OnUnmounting()
		}
		lazy := unmountFUSEPathVerbose(srv, rule.MountPoint)
		select {
		case <-waitCh:
		case <-time.After(3 * time.Second):
		}
		if opts.OnUnmounted != nil {
			opts.OnUnmounted(lazy)
		}
		return nil
	}
}

type headlessMountRunner struct {
	ruleID   string
	peerID   string
	cancel   context.CancelFunc
	done     chan struct{}
	readyCh  chan error

	mu         sync.Mutex
	peer       HeadlessPeerProfile
	rule       MountRule
	provider   *reconnectingMountConnProvider
	mfs        *ldqMountFS
	srv        *fuse.Server
	diskCache  *mountDiskCache
	mounted    bool
	remoteOS   string
	lastErr    string
}

func (r *headlessMountRunner) statusSnapshot() HeadlessMountStatus {
	r.mu.Lock()
	p := r.peer
	rule := r.rule
	prov := r.provider
	mfs := r.mfs
	mounted := r.mounted
	remoteOS := r.remoteOS
	lastErr := r.lastErr
	r.mu.Unlock()

	st := HeadlessMountStatus{
		ID:                   rule.ID,
		PeerID:               p.ID,
		PeerName:             p.Name,
		PeerShortFingerprint: ShortFingerprint(p.PeerCertFingerprint),
		Name:                 rule.Name,
		RemotePath:           rule.RemotePath,
		MountPoint:           rule.MountPoint,
		ReadOnly:             rule.ReadOnly,
		AllowOther:           rule.AllowOther,
		AutoStart:            rule.AutoStart,
		Enabled:              rule.Enabled,
		Mounted:              mounted,
		RemoteOS:             remoteOS,
		Error:                lastErr,
	}
	if prov != nil {
		conn, connecting, modeLbl, route, rtt, pErr := prov.Status()
		st.Connected = conn
		st.Connecting = connecting
		st.ModeLabel = modeLbl
		st.ActiveRoute = route
		st.RttMs = rtt
		if st.Error == "" && pErr != "" {
			st.Error = pErr
		}
		if st.Mounted && st.Connected {
			st.Error = ""
		}
	}
	if mounted && mfs != nil {
		if total, free, ok := mfs.spaceSnapshot(); ok {
			st.TotalBytes = total
			st.FreeBytes = free
		}
	}
	return st
}

// HeadlessMountManager supervises persistent background FUSE remote mounts inside the
// headless Linux daemon, supporting autostart on boot and clean unmount on shutdown.
type HeadlessMountManager struct {
	stateDir     string
	cfgProvider  func() ServiceConfig
	dialClientFn func(context.Context, ClientConfig) (*ClientSession, error)
	pool         *HeadlessTunnelPool

	mu      sync.Mutex
	closed  bool
	runners map[string]*headlessMountRunner // keyed by MountRule.ID
}

// SetTunnelPool configures a shared HeadlessTunnelPool so background FUSE mounts reuse
// the same single ClientSession per peer alongside forwarding and CLI commands.
func (m *HeadlessMountManager) SetTunnelPool(pool *HeadlessTunnelPool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.pool = pool
	m.mu.Unlock()
}

func NewHeadlessMountManager(stateDir string, cfgProvider func() ServiceConfig) *HeadlessMountManager {
	return &HeadlessMountManager{
		stateDir:     strings.TrimSpace(stateDir),
		cfgProvider:  cfgProvider,
		dialClientFn: StartClient,
		runners:      make(map[string]*headlessMountRunner),
	}
}

func (m *HeadlessMountManager) effectiveStateDir() string {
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

func (m *HeadlessMountManager) effectiveBindIP() string {
	if m.cfgProvider != nil {
		return strings.TrimSpace(m.cfgProvider().BindIP)
	}
	return ""
}

func (m *HeadlessMountManager) disableOverlayDiscovery() bool {
	if m.cfgProvider != nil {
		return m.cfgProvider().DisableOverlayDiscovery
	}
	return false
}

func (m *HeadlessMountManager) isHeadlessMode() bool {
	if m == nil || m.cfgProvider == nil {
		return true
	}
	return m.cfgProvider().Headless
}

// StartAutoMounts launches all saved mounts with Enabled && AutoStart asynchronously on boot.
func (m *HeadlessMountManager) StartAutoMounts() {
	if m == nil {
		return
	}
	peers, err := LoadMountPeersForMode(m.effectiveStateDir(), m.isHeadlessMode())
	if err != nil {
		log.Printf("[headless-mount] ⚠️ 加载远端设备挂载配置失败: %v", err)
		return
	}
	for _, p := range peers {
		for _, rule := range p.Mounts {
			if rule.Enabled && rule.AutoStart {
				if err := m.startRunner(p, rule, false); err != nil {
					log.Printf("[headless-mount] ⚠️ 自动挂载 %s -> %s 启动失败: %v", p.Name, rule.MountPoint, err)
				}
			}
		}
	}
}

func (m *HeadlessMountManager) startRunner(peer HeadlessPeerProfile, rule MountRule, waitReady bool) error {
	normPeer := NormalizeHeadlessPeer(peer)
	normRule := NormalizeMountRule(rule, normPeer.Name)
	if err := ValidateMountRule(normRule); err != nil {
		return err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("远程挂载管理器已关闭")
	}
	if existing := m.runners[normRule.ID]; existing != nil {
		existing.mu.Lock()
		alreadyMounted := existing.mounted
		existing.peer = normPeer
		existing.rule = normRule
		if existing.provider != nil {
			existing.provider.SetPeer(normPeer)
		}
		existing.mu.Unlock()
		m.mu.Unlock()
		if alreadyMounted {
			return nil
		}
		return nil
	}
	// Reject conflicting active mount at the exact same local mountpoint.
	for _, other := range m.runners {
		other.mu.Lock()
		otherMP := other.rule.MountPoint
		other.mu.Unlock()
		if otherMP == normRule.MountPoint {
			m.mu.Unlock()
			return fmt.Errorf("挂载目录 %s 已被另一个活跃挂载占用", normRule.MountPoint)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	r := &headlessMountRunner{
		ruleID:  normRule.ID,
		peerID:  normPeer.ID,
		cancel:  cancel,
		done:    make(chan struct{}),
		readyCh: make(chan error, 1),
		peer:    normPeer,
		rule:    normRule,
	}
	m.runners[normRule.ID] = r
	m.mu.Unlock()

	go m.runMountLifecycle(ctx, r)

	if waitReady {
		select {
		case err := <-r.readyCh:
			if err != nil {
				_ = m.stopRunnerByID(normRule.ID)
				return err
			}
			return nil
		case <-time.After(22 * time.Second):
			return fmt.Errorf("等待挂载「%s」(%s) 超时，后台仍在继续重试，请用 `ldq mount list` 查看状态", normPeer.Name, normRule.MountPoint)
		}
	}
	return nil
}

func (m *HeadlessMountManager) runMountLifecycle(ctx context.Context, r *headlessMountRunner) {
	defer func() {
		m.mu.Lock()
		if cur, ok := m.runners[r.ruleID]; ok && cur == r {
			delete(m.runners, r.ruleID)
		}
		m.mu.Unlock()
		close(r.done)
	}()

	signalReady := func(err error) {
		select {
		case r.readyCh <- err:
		default:
		}
	}

	diskCache, err := newMountDiskCache(256)
	if err != nil {
		r.mu.Lock()
		r.lastErr = fmt.Sprintf("初始化缓存失败: %v", err)
		r.mu.Unlock()
		signalReady(err)
		return
	}
	defer diskCache.Close()

	r.mu.Lock()
	peer := r.peer
	rule := r.rule
	r.diskCache = diskCache
	r.mu.Unlock()

	m.mu.Lock()
	pool := m.pool
	m.mu.Unlock()
	provider := newReconnectingMountConnProvider(
		ctx,
		peer,
		m.effectiveStateDir(),
		"",
		m.disableOverlayDiscovery(),
		m.effectiveBindIP(),
		m.dialClientFn,
	)
	provider.pool = pool
	provider.holderKey = "mnt:" + rule.ID
	r.mu.Lock()
	r.provider = provider
	r.mu.Unlock()
	defer provider.Close()

	// Wait for initial connection & roots (retry cleanly if boot autostart fires before peer is online).
	var roots FileRootsResponse
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			signalReady(ctx.Err())
			return
		}
		probeCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
		conn, cErr := provider.Conn(probeCtx)
		if cErr == nil {
			var rErr error
			roots, rErr = RemoteFileRootsOnConn(probeCtx, conn)
			cErr = rErr
		}
		cancel()
		if cErr == nil {
			break
		}
		r.mu.Lock()
		r.lastErr = cErr.Error()
		r.mu.Unlock()
		signalReady(cErr)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}

	mfs := newLDQMountFS(peer.Name, provider, roots, rule.RemotePath, rule.ReadOnly, mountDefaultCacheTTL, diskCache)
	if rule.RemotePath != "" {
		targetRemote, isVRoot, ok := mfs.mapper.MountRelToRemote("")
		if !ok {
			e := fmt.Errorf("无效的远端目录路径: %q", rule.RemotePath)
			r.mu.Lock()
			r.lastErr = e.Error()
			r.mu.Unlock()
			signalReady(e)
			return
		}
		if !isVRoot {
			chkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			ent, exists, sErr := mfs.statRemote(chkCtx, targetRemote, false)
			cancel()
			if sErr != nil {
				r.mu.Lock()
				r.lastErr = sErr.Error()
				r.mu.Unlock()
				signalReady(sErr)
				return
			}
			if !exists || !ent.IsDir {
				e := fmt.Errorf("远端目录不存在或不是文件夹: %s", targetRemote)
				r.mu.Lock()
				r.lastErr = e.Error()
				r.mu.Unlock()
				signalReady(e)
				return
			}
		}
	}

	rootNode := &ldqMountNode{fs: mfs}
	srv, err := mountFUSEServer(rule.MountPoint, rootNode, peer.Name, rule.ReadOnly, rule.AllowOther, mountDefaultCacheTTL)
	if err != nil {
		r.mu.Lock()
		r.lastErr = err.Error()
		r.mu.Unlock()
		signalReady(err)
		return
	}

	r.mu.Lock()
	r.srv = srv
	r.mfs = mfs
	r.mounted = true
	r.remoteOS = roots.OS
	r.lastErr = ""
	r.mu.Unlock()
	signalReady(nil)
	log.Printf("[headless-mount] ✅ 已挂载远端文件系统: %s (%s) -> %s (ro=%v)", peer.Name, mfs.mapper.DisplayRoot(), rule.MountPoint, rule.ReadOnly)

	waitCh := make(chan struct{})
	go func() {
		srv.Wait()
		close(waitCh)
	}()

	select {
	case <-waitCh:
		log.Printf("[headless-mount] ℹ️ 挂载点已卸载: %s (%s)", peer.Name, rule.MountPoint)
	case <-ctx.Done():
		unmountFUSEPath(srv, rule.MountPoint)
		select {
		case <-waitCh:
		case <-time.After(3 * time.Second):
		}
		log.Printf("[headless-mount] ⏹️ 已卸载远端文件系统: %s (%s)", peer.Name, rule.MountPoint)
	}

	r.mu.Lock()
	r.mounted = false
	r.srv = nil
	r.mu.Unlock()
}

func (m *HeadlessMountManager) stopRunnerByID(ruleID string) error {
	m.mu.Lock()
	r := m.runners[ruleID]
	m.mu.Unlock()
	if r == nil {
		return nil
	}
	r.cancel()
	<-r.done
	return nil
}

func (m *HeadlessMountManager) StopPeer(peerID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	var targets []*headlessMountRunner
	for _, r := range m.runners {
		if r.peerID == peerID {
			targets = append(targets, r)
		}
	}
	m.mu.Unlock()
	for _, r := range targets {
		r.cancel()
		<-r.done
	}
}

func (m *HeadlessMountManager) SyncPeer(peer HeadlessPeerProfile) {
	if m == nil {
		return
	}
	norm := NormalizeHeadlessPeer(peer)
	m.mu.Lock()
	for _, r := range m.runners {
		if r.peerID == norm.ID {
			r.mu.Lock()
			r.peer = norm
			if r.provider != nil {
				r.provider.SetPeer(norm)
			}
			r.mu.Unlock()
		}
	}
	m.mu.Unlock()
}

func (m *HeadlessMountManager) Statuses() []HeadlessMountStatus {
	if m == nil {
		return nil
	}
	peers, _ := LoadMountPeersForMode(m.effectiveStateDir(), m.isHeadlessMode())

	m.mu.Lock()
	activeByID := make(map[string]*headlessMountRunner, len(m.runners))
	for id, r := range m.runners {
		activeByID[id] = r
	}
	m.mu.Unlock()

	seen := make(map[string]bool)
	var out []HeadlessMountStatus
	for _, p := range peers {
		for _, rule := range p.Mounts {
			seen[rule.ID] = true
			if r, ok := activeByID[rule.ID]; ok {
				out = append(out, r.statusSnapshot())
			} else {
				out = append(out, HeadlessMountStatus{
					ID:                   rule.ID,
					PeerID:               p.ID,
					PeerName:             p.Name,
					PeerShortFingerprint: ShortFingerprint(p.PeerCertFingerprint),
					Name:                 rule.Name,
					RemotePath:           rule.RemotePath,
					MountPoint:           rule.MountPoint,
					ReadOnly:             rule.ReadOnly,
					AllowOther:           rule.AllowOther,
					AutoStart:            rule.AutoStart,
					Enabled:              rule.Enabled,
					Mounted:              false,
					RemoteOS:             p.HostOS,
				})
			}
		}
	}
	for id, r := range activeByID {
		if !seen[id] {
			out = append(out, r.statusSnapshot())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PeerName != out[j].PeerName {
			return out[i].PeerName < out[j].PeerName
		}
		return out[i].MountPoint < out[j].MountPoint
	})
	return out
}

func (m *HeadlessMountManager) HandleMountOp(req HeadlessMountOpRequest) ([]HeadlessMountStatus, error) {
	if m == nil {
		return nil, errors.New("远程挂载管理器未初始化")
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))
	stateDir := m.effectiveStateDir()

	switch op {
	case "add":
		if req.Rule == nil {
			return nil, errors.New("缺少挂载规则参数")
		}
		var targetPeer HeadlessPeerProfile
		var addedRule MountRule
		var needRestart bool
		_, err := MutateMountPeersForMode(stateDir, m.isHeadlessMode(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			p, idx, rErr := ResolveHeadlessPeer(peers, req.PeerSelector)
			if rErr != nil {
				return peers, false, rErr
			}
			nr := NormalizeMountRule(*req.Rule, p.Name)
			if err := ValidateMountRule(nr); err != nil {
				return peers, false, err
			}
			// Check for duplicate mount point across all peers; reuse if same peer+remotePath and ReuseExisting is set.
			for opi, otherP := range peers {
				for ori, otherR := range otherP.Mounts {
					if otherR.MountPoint != nr.MountPoint {
						continue
					}
					if req.ReuseExisting && otherP.ID == p.ID && strings.EqualFold(otherR.RemotePath, nr.RemotePath) {
						changed := false
						if !otherR.Enabled {
							otherR.Enabled = true
							changed = true
						}
						if nr.ReadOnly != otherR.ReadOnly {
							otherR.ReadOnly = nr.ReadOnly
							changed = true
							needRestart = true
						}
						if nr.AllowOther != otherR.AllowOther {
							otherR.AllowOther = nr.AllowOther
							changed = true
							needRestart = true
						}
						if nr.AutoStart && !otherR.AutoStart {
							otherR.AutoStart = true
							changed = true
						}
						if nr.Name != "" && nr.Name != otherR.Name {
							otherR.Name = nr.Name
							changed = true
						}
						if changed {
							peers[opi].Mounts[ori] = otherR
							peers[opi].UpdatedAtMs = time.Now().UnixMilli()
						}
						targetPeer = peers[opi]
						addedRule = otherR
						return peers, changed, nil
					}
					return peers, false, fmt.Errorf("挂载目录 %s 已配置给设备「%s」(%s)，请先执行 `ldq mount start %s` 或 `ldq mount remove %s`", nr.MountPoint, otherP.Name, otherR.ID, otherR.ID, otherR.ID)
				}
			}
			p.Mounts = append(p.Mounts, nr)
			p.UpdatedAtMs = time.Now().UnixMilli()
			peers[idx] = p
			targetPeer = p
			addedRule = nr
			return peers, true, nil
		})
		if err != nil {
			return nil, err
		}
		if needRestart {
			_ = m.stopRunnerByID(addedRule.ID)
		}
		if req.StartNow && addedRule.Enabled {
			if sErr := m.startRunner(targetPeer, addedRule, true); sErr != nil {
				return m.Statuses(), sErr
			}
		}
		return m.Statuses(), nil

	case "remove":
		var removedID string
		_, err := MutateMountPeersForMode(stateDir, m.isHeadlessMode(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			pi, ri, rErr := resolveSavedMountRule(peers, req.PeerSelector, req.Selector)
			if rErr != nil {
				return peers, false, rErr
			}
			removedID = peers[pi].Mounts[ri].ID
			peers[pi].Mounts = append(peers[pi].Mounts[:ri], peers[pi].Mounts[ri+1:]...)
			peers[pi].UpdatedAtMs = time.Now().UnixMilli()
			return peers, true, nil
		})
		if err != nil {
			return nil, err
		}
		_ = m.stopRunnerByID(removedID)
		return m.Statuses(), nil

	case "enable", "disable":
		enable := op == "enable"
		var targetPeer HeadlessPeerProfile
		var targetRule MountRule
		_, err := MutateMountPeersForMode(stateDir, m.isHeadlessMode(), func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
			pi, ri, rErr := resolveSavedMountRule(peers, req.PeerSelector, req.Selector)
			if rErr != nil {
				return peers, false, rErr
			}
			peers[pi].Mounts[ri].Enabled = enable
			peers[pi].Mounts[ri].AutoStart = enable
			peers[pi].UpdatedAtMs = time.Now().UnixMilli()
			targetPeer = peers[pi]
			targetRule = peers[pi].Mounts[ri]
			return peers, true, nil
		})
		if err != nil {
			return nil, err
		}
		if !enable {
			_ = m.stopRunnerByID(targetRule.ID)
		} else if req.StartNow {
			if sErr := m.startRunner(targetPeer, targetRule, true); sErr != nil {
				return m.Statuses(), sErr
			}
		}
		return m.Statuses(), nil

	case "start":
		peers, err := LoadMountPeersForMode(stateDir, m.isHeadlessMode())
		if err != nil {
			return nil, err
		}
		pi, ri, err := resolveSavedMountRule(peers, req.PeerSelector, req.Selector)
		if err != nil {
			return nil, err
		}
		if err := m.startRunner(peers[pi], peers[pi].Mounts[ri], true); err != nil {
			return m.Statuses(), err
		}
		return m.Statuses(), nil

	case "stop":
		peers, err := LoadMountPeersForMode(stateDir, m.isHeadlessMode())
		if err != nil {
			return nil, err
		}
		pi, ri, err := resolveSavedMountRule(peers, req.PeerSelector, req.Selector)
		if err != nil {
			return nil, err
		}
		_ = m.stopRunnerByID(peers[pi].Mounts[ri].ID)
		return m.Statuses(), nil

	case "stop_all":
		m.mu.Lock()
		all := make([]*headlessMountRunner, 0, len(m.runners))
		for _, r := range m.runners {
			all = append(all, r)
		}
		m.mu.Unlock()
		for _, r := range all {
			r.cancel()
			<-r.done
		}
		return m.Statuses(), nil

	default:
		return nil, fmt.Errorf("未知远程挂载操作: %s", req.Op)
	}
}

func (m *HeadlessMountManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	all := make([]*headlessMountRunner, 0, len(m.runners))
	for _, r := range m.runners {
		all = append(all, r)
	}
	m.mu.Unlock()
	for _, r := range all {
		r.cancel()
		<-r.done
	}
}
