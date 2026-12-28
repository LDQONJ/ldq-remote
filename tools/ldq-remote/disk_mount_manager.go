package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const activeDiskMountsFileName = "active_disk_mounts.json"

type persistedDesktopMountRef struct {
	ProfileID string `json:"profileId"`
	RuleID    string `json:"ruleId"`
}

type persistedActiveDiskMounts struct {
	ActiveMounts []persistedDesktopMountRef `json:"activeMounts"`
}

func normalizePersistedDesktopMountRefs(refs []persistedDesktopMountRef) []persistedDesktopMountRef {
	if len(refs) == 0 {
		return []persistedDesktopMountRef{}
	}
	seen := make(map[string]struct{}, len(refs))
	out := make([]persistedDesktopMountRef, 0, len(refs))
	for _, r := range refs {
		pid := strings.TrimSpace(r.ProfileID)
		rid := strings.TrimSpace(r.RuleID)
		if pid == "" || rid == "" {
			continue
		}
		if _, dup := seen[rid]; dup {
			continue
		}
		seen[rid] = struct{}{}
		out = append(out, persistedDesktopMountRef{ProfileID: pid, RuleID: rid})
	}
	return out
}

func (a *App) activeDiskMountsFilePath() string {
	return filepath.Join(a.resolveClientStateDir(), activeDiskMountsFileName)
}

func (a *App) loadPersistedDesktopMountRefs() []persistedDesktopMountRef {
	a.desktopMountPersistMu.Lock()
	defer a.desktopMountPersistMu.Unlock()
	return a.loadPersistedDesktopMountRefsLocked()
}

func (a *App) loadPersistedDesktopMountRefsLocked() []persistedDesktopMountRef {
	data, err := os.ReadFile(a.activeDiskMountsFilePath())
	if err != nil {
		return []persistedDesktopMountRef{}
	}
	var doc persistedActiveDiskMounts
	if err := json.Unmarshal(data, &doc); err != nil {
		return []persistedDesktopMountRef{}
	}
	return normalizePersistedDesktopMountRefs(doc.ActiveMounts)
}

func (a *App) savePersistedDesktopMountRefsLocked(refs []persistedDesktopMountRef) error {
	p := a.activeDiskMountsFilePath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	doc := persistedActiveDiskMounts{
		ActiveMounts: normalizePersistedDesktopMountRefs(refs),
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (a *App) addPersistedDesktopMountRef(profileID, ruleID string) {
	pid := strings.TrimSpace(profileID)
	rid := strings.TrimSpace(ruleID)
	if pid == "" || rid == "" {
		return
	}
	a.desktopMountPersistMu.Lock()
	defer a.desktopMountPersistMu.Unlock()
	refs := a.loadPersistedDesktopMountRefsLocked()
	for i := range refs {
		if refs[i].RuleID == rid {
			if refs[i].ProfileID == pid {
				return
			}
			refs[i].ProfileID = pid
			if err := a.savePersistedDesktopMountRefsLocked(refs); err != nil {
				log.Printf("[mount] update persisted ref %s failed: %v", rid, err)
			}
			return
		}
	}
	refs = append(refs, persistedDesktopMountRef{ProfileID: pid, RuleID: rid})
	if err := a.savePersistedDesktopMountRefsLocked(refs); err != nil {
		log.Printf("[mount] save persisted ref %s failed: %v", rid, err)
	}
}

func (a *App) removePersistedDesktopMountRef(ruleID string) {
	rid := strings.TrimSpace(ruleID)
	if rid == "" {
		return
	}
	a.desktopMountPersistMu.Lock()
	defer a.desktopMountPersistMu.Unlock()
	refs := a.loadPersistedDesktopMountRefsLocked()
	if len(refs) == 0 {
		return
	}
	kept := make([]persistedDesktopMountRef, 0, len(refs))
	changed := false
	for _, r := range refs {
		if r.RuleID == rid {
			changed = true
			continue
		}
		kept = append(kept, r)
	}
	if !changed {
		return
	}
	if err := a.savePersistedDesktopMountRefsLocked(kept); err != nil {
		log.Printf("[mount] remove persisted ref %s failed: %v", rid, err)
	}
}

func (a *App) removePersistedDesktopMountRefsForProfile(profileID string) {
	pid := strings.TrimSpace(profileID)
	if pid == "" {
		return
	}
	a.desktopMountPersistMu.Lock()
	defer a.desktopMountPersistMu.Unlock()
	refs := a.loadPersistedDesktopMountRefsLocked()
	if len(refs) == 0 {
		return
	}
	kept := make([]persistedDesktopMountRef, 0, len(refs))
	changed := false
	for _, r := range refs {
		if r.ProfileID == pid {
			changed = true
			continue
		}
		kept = append(kept, r)
	}
	if !changed {
		return
	}
	if err := a.savePersistedDesktopMountRefsLocked(kept); err != nil {
		log.Printf("[mount] remove persisted refs for %s failed: %v", pid, err)
	}
}

func (a *App) clearPersistedDesktopMountRefs() {
	a.desktopMountPersistMu.Lock()
	defer a.desktopMountPersistMu.Unlock()
	if err := a.savePersistedDesktopMountRefsLocked(nil); err != nil {
		log.Printf("[mount] clear persisted refs failed: %v", err)
	}
}

func (a *App) clearDesktopMountAutoStart(ruleID, profileID string, clearAll bool) {
	stateDir := a.resolveClientStateDir()
	byPeer, err := tunnel.LoadDesktopMounts(stateDir)
	if err != nil {
		return
	}
	for pid, rules := range byPeer {
		if !clearAll && profileID != "" && pid != profileID {
			continue
		}
		changed := false
		next := append([]tunnel.MountRule(nil), rules...)
		for i := range next {
			if clearAll || (ruleID != "" && next[i].ID == ruleID) || (ruleID == "" && profileID != "" && pid == profileID) {
				if next[i].AutoStart {
					next[i].AutoStart = false
					changed = true
				}
			}
		}
		if changed {
			if err := tunnel.SaveDesktopMountRules(stateDir, pid, next); err != nil {
				log.Printf("[mount] clear autoStart for %s failed: %v", pid, err)
			}
		}
	}
}

type desktopMountRunner struct {
	ruleID    string
	profileID string
	cancel    context.CancelFunc
	done      chan struct{}
	readyCh   chan error
	readyOnce sync.Once

	mu               sync.Mutex
	profile          RemoteHostProfile
	rule             tunnel.MountRule
	statusFn         tunnel.MountStatusFunc
	spaceFn          tunnel.MountSpaceFunc
	mounted          bool
	connecting       bool
	actualMountPoint string
	remoteOS         string
	backend          string
	lastErr          string
}

func (r *desktopMountRunner) signalReady(err error) {
	r.readyOnce.Do(func() {
		r.readyCh <- err
		close(r.readyCh)
	})
}

func (r *desktopMountRunner) statusSnapshot() tunnel.HeadlessMountStatus {
	r.mu.Lock()
	p := r.profile
	rule := r.rule
	fn := r.statusFn
	spaceFn := r.spaceFn
	mounted := r.mounted
	connecting := r.connecting
	actualMP := r.actualMountPoint
	remoteOS := r.remoteOS
	backend := r.backend
	lastErr := r.lastErr
	r.mu.Unlock()

	mp := rule.MountPoint
	autoMP := strings.TrimSpace(rule.MountPoint) == ""
	if mounted && actualMP != "" {
		mp = actualMP
	}
	if remoteOS == "" {
		remoteOS = p.HostOS
	}
	st := tunnel.HeadlessMountStatus{
		ID:                   rule.ID,
		PeerID:               p.ID,
		PeerName:             p.Name,
		PeerShortFingerprint: tunnel.ShortFingerprint(p.PeerCertFingerprint),
		Name:                 rule.Name,
		RemotePath:           rule.RemotePath,
		MountPoint:           mp,
		AutoMountPoint:       autoMP,
		ReadOnly:             rule.ReadOnly,
		AllowOther:           rule.AllowOther,
		AutoStart:            rule.AutoStart,
		Enabled:              rule.Enabled,
		Mounted:              mounted,
		Connecting:           connecting,
		RemoteOS:             remoteOS,
		Backend:              backend,
		Error:                lastErr,
	}
	if fn != nil {
		conn, fnConnecting, modeLbl, route, rtt, pErr := fn()
		st.Connected = conn
		st.Connecting = fnConnecting || (connecting && !mounted)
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
	if mounted && spaceFn != nil {
		if total, free, ok := spaceFn(); ok {
			st.TotalBytes = total
			st.FreeBytes = free
		}
	}
	return st
}

func (a *App) scheduleDesktopMountsEmit() {
	if a == nil || a.quitting.Load() {
		return
	}
	if !a.desktopMountEmitPending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		time.Sleep(80 * time.Millisecond)
		a.desktopMountEmitPending.Store(false)
		if a.quitting.Load() || a.ctx == nil {
			return
		}
		if snap, err := a.GetRemoteClientSnapshot(); err == nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}()
}

func mountRuleEqualConfig(a, b tunnel.MountRule) bool {
	return a.RemotePath == b.RemotePath &&
		a.MountPoint == b.MountPoint &&
		a.ReadOnly == b.ReadOnly &&
		a.AllowOther == b.AllowOther
}

func (a *App) remoteProfileToHeadlessPeer(p RemoteHostProfile) tunnel.HeadlessPeerProfile {
	norm := normalizeRemoteProfile(a.enrichProfileRelaysFromPool(p))
	return tunnel.HeadlessPeerProfile{
		ID:                    norm.ID,
		Name:                  norm.Name,
		HostOS:                norm.HostOS,
		TunnelServer:          norm.TunnelServer,
		TunnelRoom:            norm.TunnelRoom,
		TunnelToken:           norm.TunnelToken,
		RelayServers:          append([]tunnel.RelayServerEntry(nil), norm.RelayServers...),
		TransportMode:         string(norm.TransportMode),
		AutoSwitchRelay:       norm.AutoSwitchRelay,
		PunchStrength:         norm.PunchStrength,
		PeerCertFingerprint:   norm.PeerCertFingerprint,
		PeerClientFingerprint: norm.PeerClientFingerprint,
	}
}

func (a *App) checkDesktopMountPointConflictLocked(excludeRuleID, mountPoint string) error {
	mp := strings.TrimSpace(mountPoint)
	if mp == "" {
		return nil
	}
	cleanTarget := strings.ToUpper(mp)
	if stdruntime.GOOS != "windows" {
		cleanTarget = filepath.Clean(mp)
	}
	for id, r := range a.desktopMounts {
		if r == nil || id == excludeRuleID {
			continue
		}
		r.mu.Lock()
		curMP := r.rule.MountPoint
		if r.actualMountPoint != "" {
			curMP = r.actualMountPoint
		}
		peerName := r.profile.Name
		r.mu.Unlock()
		if strings.TrimSpace(curMP) == "" {
			continue
		}
		cleanCur := strings.ToUpper(strings.TrimSpace(curMP))
		if stdruntime.GOOS != "windows" {
			cleanCur = filepath.Clean(curMP)
		}
		if cleanCur == cleanTarget {
			return fmt.Errorf("本地挂载点 %s 已被设备「%s」使用", curMP, peerName)
		}
	}
	return nil
}

func (a *App) buildDesktopMountStatuses() []tunnel.HeadlessMountStatus {
	if a == nil {
		return nil
	}
	stateDir := a.resolveClientStateDir()
	profiles, _ := loadRemoteProfilesFromPath(filepath.Join(stateDir, clientProfilesFileName))
	byPeer, _ := tunnel.LoadDesktopMounts(stateDir)

	profByID := make(map[string]RemoteHostProfile, len(profiles))
	for _, p := range profiles {
		profByID[p.ID] = p
	}

	a.clientMu.Lock()
	runners := make(map[string]*desktopMountRunner, len(a.desktopMounts))
	for id, r := range a.desktopMounts {
		if r != nil {
			runners[id] = r
		}
	}
	a.clientMu.Unlock()

	seenRule := make(map[string]bool)
	out := make([]tunnel.HeadlessMountStatus, 0, len(runners)+4)
	for _, p := range profiles {
		for _, r := range byPeer[p.ID] {
			seenRule[r.ID] = true
			if run := runners[r.ID]; run != nil {
				st := run.statusSnapshot()
				st.Name = r.Name
				st.AutoStart = r.AutoStart
				st.Enabled = r.Enabled
				st.PeerName = p.Name
				st.PeerShortFingerprint = tunnel.ShortFingerprint(p.PeerCertFingerprint)
				out = append(out, st)
				continue
			}
			out = append(out, tunnel.HeadlessMountStatus{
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
	// Include any active runner whose rule was concurrently removed or belongs to an orphan profile.
	for id, run := range runners {
		if seenRule[id] {
			continue
		}
		st := run.statusSnapshot()
		if p, ok := profByID[st.PeerID]; ok {
			st.PeerName = p.Name
		}
		out = append(out, st)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].PeerName != out[j].PeerName {
			return out[i].PeerName < out[j].PeerName
		}
		if out[i].MountPoint != out[j].MountPoint {
			return out[i].MountPoint < out[j].MountPoint
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (a *App) loadDesktopMountPeers(stateDir string) ([]tunnel.HeadlessPeerProfile, map[string]RemoteHostProfile, error) {
	profiles, err := loadRemoteProfilesFromPath(filepath.Join(stateDir, clientProfilesFileName))
	if err != nil {
		return nil, nil, err
	}
	byPeer, err := tunnel.LoadDesktopMounts(stateDir)
	if err != nil {
		return nil, nil, err
	}
	profMap := make(map[string]RemoteHostProfile, len(profiles))
	peers := make([]tunnel.HeadlessPeerProfile, 0, len(profiles))
	for _, p := range profiles {
		profMap[p.ID] = p
		hp := a.remoteProfileToHeadlessPeer(p)
		if rules, ok := byPeer[p.ID]; ok {
			hp.Mounts = append([]tunnel.MountRule(nil), rules...)
		}
		peers = append(peers, hp)
	}
	return peers, profMap, nil
}

func (a *App) launchDesktopMountRunner(profile RemoteHostProfile, rule tunnel.MountRule, waitReady bool, isAutoRestore bool) error {
	normProf := normalizeRemoteProfile(a.enrichProfileRelaysFromPool(profile))
	normRule := tunnel.NormalizeMountRuleForOS(rule, normProf.Name, stdruntime.GOOS)
	if normProf.TransportMode == TransportDirectTCP {
		if isAutoRestore {
			a.removePersistedDesktopMountRef(normRule.ID)
		}
		return errors.New("IP 直连模式未使用加密隧道，暂不支持磁盘挂载")
	}
	if err := tunnel.ValidateMountRuleForOS(normRule, stdruntime.GOOS); err != nil {
		if isAutoRestore {
			a.removePersistedDesktopMountRef(normRule.ID)
		}
		return err
	}
	if a.isProfileControlDenied(normProf.ID) {
		if isAutoRestore {
			a.removePersistedDesktopMountRef(normRule.ID)
		}
		return errors.New("对方未允许你控制此设备")
	}
	if a.isProfileIdleAccessDenied(normProf.ID) {
		if isAutoRestore {
			a.removePersistedDesktopMountRef(normRule.ID)
		}
		return errors.New("对方未开启“允许未远控本机时查看文件或转发端口”")
	}
	if (normProf.TunnelServer == "" && len(normProf.RelayServers) == 0) || normProf.TunnelToken == "" {
		if isAutoRestore {
			a.removePersistedDesktopMountRef(normRule.ID)
		}
		return errors.New("请先完善中转服务器地址和房间密钥，或使用配对码绑定")
	}

	a.clientMu.Lock()
	if a.desktopMounts == nil {
		a.desktopMounts = make(map[string]*desktopMountRunner)
	}
	if existing := a.desktopMounts[normRule.ID]; existing != nil {
		a.clientMu.Unlock()
		return nil
	}
	if err := a.checkDesktopMountPointConflictLocked(normRule.ID, normRule.MountPoint); err != nil {
		a.clientMu.Unlock()
		return err
	}
	rCtx, cancel := context.WithCancel(context.Background())
	runner := &desktopMountRunner{
		ruleID:     normRule.ID,
		profileID:  normProf.ID,
		cancel:     cancel,
		done:       make(chan struct{}),
		readyCh:    make(chan error, 1),
		profile:    normProf,
		rule:       normRule,
		connecting: true,
	}
	a.desktopMounts[normRule.ID] = runner
	mountFn := a.desktopMountRunnerFn
	retryBase := a.desktopMountRetryBaseDelay
	a.clientMu.Unlock()
	a.scheduleDesktopMountsEmit()

	if mountFn == nil {
		mountFn = tunnel.RunForegroundRemoteMount
	}
	if retryBase <= 0 {
		retryBase = 2 * time.Second
	}
	stateDir := a.resolveClientStateDir()
	peer := a.remoteProfileToHeadlessPeer(normProf)

	go func() {
		defer close(runner.done)
		retryAttempt := 0
		for {
			err := mountFn(rCtx, tunnel.ForegroundMountOptions{
				Peer:            peer,
				StateDir:        stateDir,
				RemotePath:      normRule.RemotePath,
				MountPoint:      normRule.MountPoint,
				ReadOnly:        normRule.ReadOnly,
				AllowOther:      normRule.AllowOther,
				CacheTTL:        3 * time.Second,
				DiskCacheMaxMiB: 256,
				AcquireSession: func(ctx context.Context, _ tunnel.HeadlessPeerProfile) (*tunnel.ClientSession, error) {
					if a.quitting.Load() {
						return nil, errors.New("桌面端正在退出")
					}
					latestProf := normProf
					if cur, fErr := a.findRemoteProfileByID(normProf.ID); fErr == nil {
						latestProf = normalizeRemoteProfile(a.enrichProfileRelaysFromPool(cur))
					}
					sess, _, _, dErr := a.acquireSharedTunnelForHolder(latestProf, holderDiskMount, nil, nil)
					if dErr != nil {
						return nil, dErr
					}
					return sess, nil
				},
				ReleaseSession: func(_ tunnel.HeadlessPeerProfile, sess *tunnel.ClientSession) {
					a.releaseSharedTunnelHolder(normProf.ID, sess, holderDiskMount, false)
				},
				InvalidateSession: func(_ tunnel.HeadlessPeerProfile, sess *tunnel.ClientSession) {
					a.releaseSharedTunnelHolder(normProf.ID, sess, holderDiskMount, true)
				},
				OnStatusFn: func(fn tunnel.MountStatusFunc) {
					runner.mu.Lock()
					runner.statusFn = fn
					runner.mu.Unlock()
				},
				OnSpaceFn: func(fn tunnel.MountSpaceFunc) {
					runner.mu.Lock()
					runner.spaceFn = fn
					runner.mu.Unlock()
				},
				OnReady: func(info tunnel.ForegroundMountReadyInfo) {
					retryAttempt = 0
					runner.mu.Lock()
					runner.mounted = true
					runner.connecting = false
					runner.actualMountPoint = info.MountPoint
					if info.RemoteOS != "" {
						runner.remoteOS = info.RemoteOS
					}
					if info.Backend != "" {
						runner.backend = info.Backend
					}
					runner.lastErr = ""
					runner.mu.Unlock()
					a.addPersistedDesktopMountRef(normProf.ID, normRule.ID)
					runner.signalReady(nil)
					a.scheduleDesktopMountsEmit()
				},
				OnUnmounted: func(_ bool) {
					runner.mu.Lock()
					runner.mounted = false
					runner.actualMountPoint = ""
					runner.mu.Unlock()
					a.scheduleDesktopMountsEmit()
				},
			})

			if rCtx.Err() != nil || a.quitting.Load() {
				runner.mu.Lock()
				runner.mounted = false
				runner.connecting = false
				runner.actualMountPoint = ""
				runner.mu.Unlock()
				runner.signalReady(nil)
				break
			}

			if err != nil {
				runner.mu.Lock()
				runner.mounted = false
				runner.actualMountPoint = ""
				runner.lastErr = err.Error()
				runner.connecting = isAutoRestore
				runner.mu.Unlock()

				if isAutoRestore && !a.isProfileControlDenied(normProf.ID) && !a.isProfileIdleAccessDenied(normProf.ID) &&
					!strings.Contains(err.Error(), tunnel.SessionEndedReasonControlDenied) &&
					!strings.Contains(err.Error(), tunnel.SessionEndedReasonIdleAccessDenied) {
					backoff := retryBase
					if retryAttempt >= 2 {
						backoff = retryBase * 2
					}
					if retryAttempt >= 5 {
						backoff = retryBase * 5
					}
					if backoff > 20*time.Second {
						backoff = 20 * time.Second
					}
					retryAttempt++
					log.Printf("[mount] auto-restore「%s」暂未就绪: %v（%s 后重试）", normProf.Name, err, backoff)
					a.scheduleDesktopMountsEmit()
					select {
					case <-rCtx.Done():
						runner.signalReady(nil)
						goto cleanup
					case <-time.After(backoff):
						continue
					}
				}

				if isAutoRestore {
					a.removePersistedDesktopMountRef(normRule.ID)
				}
				runner.mu.Lock()
				runner.connecting = false
				runner.mu.Unlock()
				runner.signalReady(err)
				log.Printf("[mount] 挂载「%s」失败: %v", normProf.Name, err)
				break
			}

			runner.mu.Lock()
			runner.mounted = false
			runner.connecting = false
			runner.actualMountPoint = ""
			runner.mu.Unlock()
			runner.signalReady(nil)
			break
		}

	cleanup:
		a.clientMu.Lock()
		if a.desktopMounts[runner.ruleID] == runner {
			delete(a.desktopMounts, runner.ruleID)
		}
		a.clientMu.Unlock()
		a.scheduleDesktopMountsEmit()
	}()

	if !waitReady {
		return nil
	}
	select {
	case err := <-runner.readyCh:
		return err
	case <-time.After(30 * time.Second):
		return errors.New("等待磁盘挂载就绪超时，请稍后刷新查看状态")
	}
}

func (a *App) stopDesktopMountRunner(ruleID string) {
	a.clientMu.Lock()
	runner := a.desktopMounts[ruleID]
	if runner != nil {
		delete(a.desktopMounts, ruleID)
	}
	a.clientMu.Unlock()
	if runner == nil {
		return
	}
	runner.cancel()
	select {
	case <-runner.done:
	case <-time.After(8 * time.Second):
		log.Printf("[mount] 等待卸载挂载规则 %s 超时", ruleID)
	}
}

func (a *App) stopAndRemoveDesktopMountsForProfile(profileID string) {
	a.clientMu.Lock()
	var toStop []*desktopMountRunner
	for id, r := range a.desktopMounts {
		if r != nil && r.profileID == profileID {
			toStop = append(toStop, r)
			delete(a.desktopMounts, id)
		}
	}
	a.clientMu.Unlock()
	for _, r := range toStop {
		r.cancel()
	}
	for _, r := range toStop {
		select {
		case <-r.done:
		case <-time.After(8 * time.Second):
		}
	}
	a.removePersistedDesktopMountRefsForProfile(profileID)
	_ = tunnel.RemoveDesktopMountsForPeer(a.resolveClientStateDir(), profileID)
}

// shutdownDesktopMounts unmounts active desktop mounts on app exit, update, or reboot
// WITHOUT clearing the persisted active list so they automatically resume on next launch.
func (a *App) shutdownDesktopMounts() {
	if a == nil {
		return
	}
	a.clientMu.Lock()
	runners := make([]*desktopMountRunner, 0, len(a.desktopMounts))
	for id, r := range a.desktopMounts {
		if r != nil {
			runners = append(runners, r)
		}
		delete(a.desktopMounts, id)
	}
	a.clientMu.Unlock()
	for _, r := range runners {
		r.cancel()
	}
	for _, r := range runners {
		select {
		case <-r.done:
		case <-time.After(6 * time.Second):
		}
	}
}

// RestoreDesktopMounts automatically restores mount rules that remained active before exit/update/reboot
// as well as rules explicitly marked AutoStart && Enabled.
func (a *App) RestoreDesktopMounts() {
	if a == nil || a.quitting.Load() {
		return
	}
	stateDir := a.resolveClientStateDir()
	profiles, err := loadRemoteProfilesFromPath(filepath.Join(stateDir, clientProfilesFileName))
	if err != nil {
		return
	}
	byPeer, err := tunnel.LoadDesktopMounts(stateDir)
	if err != nil {
		return
	}
	profByID := make(map[string]RemoteHostProfile, len(profiles))
	ruleByID := make(map[string]struct {
		prof RemoteHostProfile
		rule tunnel.MountRule
	})
	for _, p := range profiles {
		profByID[p.ID] = p
		for _, r := range byPeer[p.ID] {
			ruleByID[r.ID] = struct {
				prof RemoteHostProfile
				rule tunnel.MountRule
			}{prof: p, rule: r}
		}
	}

	seen := make(map[string]bool)
	// First restore all previously active mounts recorded in active_disk_mounts.json.
	for _, ref := range a.loadPersistedDesktopMountRefs() {
		if a.quitting.Load() {
			return
		}
		item, exists := ruleByID[ref.RuleID]
		if !exists {
			a.removePersistedDesktopMountRef(ref.RuleID)
			continue
		}
		if _, pOK := profByID[item.prof.ID]; !pOK || !item.rule.Enabled {
			a.removePersistedDesktopMountRef(ref.RuleID)
			continue
		}
		seen[ref.RuleID] = true
		if lErr := a.launchDesktopMountRunner(item.prof, item.rule, false, true); lErr != nil {
			log.Printf("[mount] auto-restore %s/%s skipped: %v", item.prof.Name, item.rule.ID, lErr)
		}
	}
	// Also launch any rules explicitly marked Enabled && AutoStart.
	for _, p := range profiles {
		if a.quitting.Load() {
			return
		}
		for _, r := range byPeer[p.ID] {
			if seen[r.ID] || !r.Enabled || !r.AutoStart {
				continue
			}
			a.addPersistedDesktopMountRef(p.ID, r.ID)
			if lErr := a.launchDesktopMountRunner(p, r, false, true); lErr != nil {
				log.Printf("[mount] auto-restore %s/%s skipped: %v", p.Name, r.ID, lErr)
			}
		}
	}
}

// StartDesktopMountRule starts a single persisted mount rule for profileID.
func (a *App) StartDesktopMountRule(profileID, ruleID string) (RemoteClientSnapshot, error) {
	prof, err := a.findRemoteProfileByID(strings.TrimSpace(profileID))
	if err != nil {
		return RemoteClientSnapshot{}, err
	}
	if prof.RequireAuthBeforeConnect {
		if err := a.verifyProfileConnectAuth(prof, "挂载远程磁盘", false); err != nil {
			return RemoteClientSnapshot{}, err
		}
	}
	byPeer, err := tunnel.LoadDesktopMounts(a.resolveClientStateDir())
	if err != nil {
		return RemoteClientSnapshot{}, err
	}
	var target *tunnel.MountRule
	for i := range byPeer[prof.ID] {
		if byPeer[prof.ID][i].ID == strings.TrimSpace(ruleID) {
			cp := byPeer[prof.ID][i]
			target = &cp
			break
		}
	}
	if target == nil {
		return RemoteClientSnapshot{}, errors.New("未找到指定的磁盘挂载配置")
	}
	if err := a.launchDesktopMountRunner(prof, *target, true, false); err != nil {
		return RemoteClientSnapshot{}, err
	}
	a.addPersistedDesktopMountRef(prof.ID, target.ID)
	return a.GetRemoteClientSnapshot()
}

// StopDesktopMountRule unmounts and stops a single active mount rule and clears its auto-restore state.
func (a *App) StopDesktopMountRule(profileID, ruleID string) (RemoteClientSnapshot, error) {
	rid := strings.TrimSpace(ruleID)
	a.removePersistedDesktopMountRef(rid)
	a.clearDesktopMountAutoStart(rid, strings.TrimSpace(profileID), false)
	a.stopDesktopMountRunner(rid)
	return a.GetRemoteClientSnapshot()
}

// StartDesktopMountsForProfile mounts all enabled rules for profileID, creating a default
// full-device mount rule when the profile has no saved rules yet.
func (a *App) StartDesktopMountsForProfile(profileID string) (RemoteClientSnapshot, error) {
	prof, err := a.findRemoteProfileByID(strings.TrimSpace(profileID))
	if err != nil {
		return RemoteClientSnapshot{}, err
	}
	if prof.TransportMode == TransportDirectTCP {
		return RemoteClientSnapshot{}, errors.New("IP 直连模式未使用加密隧道，暂不支持磁盘挂载")
	}
	if prof.RequireAuthBeforeConnect {
		if err := a.verifyProfileConnectAuth(prof, "挂载远程磁盘", false); err != nil {
			return RemoteClientSnapshot{}, err
		}
	}
	stateDir := a.resolveClientStateDir()
	byPeer, err := tunnel.LoadDesktopMounts(stateDir)
	if err != nil {
		return RemoteClientSnapshot{}, err
	}
	rules := append([]tunnel.MountRule(nil), byPeer[prof.ID]...)
	if len(rules) == 0 {
		defRule := tunnel.NormalizeMountRuleForOS(tunnel.MountRule{
			ID:      tunnel.NewMountRuleID(),
			Enabled: true,
		}, prof.Name, stdruntime.GOOS)
		rules = []tunnel.MountRule{defRule}
		if err := tunnel.SaveDesktopMountRules(stateDir, prof.ID, rules); err != nil {
			return RemoteClientSnapshot{}, err
		}
	} else {
		anyEnabled := false
		for _, r := range rules {
			if r.Enabled {
				anyEnabled = true
				break
			}
		}
		if !anyEnabled {
			for i := range rules {
				rules[i].Enabled = true
			}
			if err := tunnel.SaveDesktopMountRules(stateDir, prof.ID, rules); err != nil {
				return RemoteClientSnapshot{}, err
			}
		}
	}

	var firstErr error
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if lErr := a.launchDesktopMountRunner(prof, r, true, false); lErr != nil && firstErr == nil {
			firstErr = lErr
		} else if lErr == nil {
			a.addPersistedDesktopMountRef(prof.ID, r.ID)
		}
	}
	snap, sErr := a.GetRemoteClientSnapshot()
	if firstErr != nil {
		return snap, firstErr
	}
	return snap, sErr
}

// StopDesktopMountsForProfile unmounts all active mount rules for profileID and clears their auto-restore state.
func (a *App) StopDesktopMountsForProfile(profileID string) (RemoteClientSnapshot, error) {
	pid := strings.TrimSpace(profileID)
	a.removePersistedDesktopMountRefsForProfile(pid)
	a.clearDesktopMountAutoStart("", pid, false)
	a.clientMu.Lock()
	var ids []string
	for id, r := range a.desktopMounts {
		if r != nil && r.profileID == pid {
			ids = append(ids, id)
		}
	}
	a.clientMu.Unlock()
	for _, id := range ids {
		a.stopDesktopMountRunner(id)
	}
	return a.GetRemoteClientSnapshot()
}

// GetWinFspStatus probes whether WinFsp is installed on Windows for the disk mount modal.
func (a *App) GetWinFspStatus() tunnel.WinFspStatus {
	return tunnel.DetectWinFsp()
}

// StopAllDesktopMounts unmounts all active desktop mounts across all devices and clears auto-restore state.
func (a *App) StopAllDesktopMounts() (RemoteClientSnapshot, error) {
	a.clearPersistedDesktopMountRefs()
	a.clearDesktopMountAutoStart("", "", true)
	a.shutdownDesktopMounts()
	return a.GetRemoteClientSnapshot()
}

// SaveProfileMountRules validates, saves, and hot-reconciles persisted mount rules for profileID.
func (a *App) SaveProfileMountRules(profileID string, rules []tunnel.MountRule) (RemoteClientSnapshot, error) {
	prof, err := a.findRemoteProfileByID(strings.TrimSpace(profileID))
	if err != nil {
		return RemoteClientSnapshot{}, err
	}
	stateDir := a.resolveClientStateDir()

	normRules := make([]tunnel.MountRule, 0, len(rules))
	seenID := make(map[string]bool, len(rules))
	seenMP := make(map[string]bool, len(rules))
	for _, raw := range rules {
		nr := tunnel.NormalizeMountRuleForOS(raw, prof.Name, stdruntime.GOOS)
		if err := tunnel.ValidateMountRuleForOS(nr, stdruntime.GOOS); err != nil {
			return RemoteClientSnapshot{}, err
		}
		if seenID[nr.ID] {
			nr.ID = tunnel.NewMountRuleID()
		}
		seenID[nr.ID] = true
		if nr.MountPoint != "" {
			key := strings.ToUpper(nr.MountPoint)
			if stdruntime.GOOS != "windows" {
				key = filepath.Clean(nr.MountPoint)
			}
			if seenMP[key] {
				return RemoteClientSnapshot{}, fmt.Errorf("本地挂载点重复: %s", nr.MountPoint)
			}
			seenMP[key] = true
		}
		normRules = append(normRules, nr)
	}

	if err := tunnel.SaveDesktopMountRules(stateDir, prof.ID, normRules); err != nil {
		return RemoteClientSnapshot{}, err
	}

	byID := make(map[string]tunnel.MountRule, len(normRules))
	for _, r := range normRules {
		byID[r.ID] = r
	}

	a.clientMu.Lock()
	var toStop []string
	var toRestart []tunnel.MountRule
	for id, run := range a.desktopMounts {
		if run == nil || run.profileID != prof.ID {
			continue
		}
		nextRule, exists := byID[id]
		if !exists || !nextRule.Enabled {
			a.removePersistedDesktopMountRef(id)
			toStop = append(toStop, id)
			continue
		}
		run.mu.Lock()
		oldRule := run.rule
		run.rule.Name = nextRule.Name
		run.rule.AutoStart = nextRule.AutoStart
		run.rule.Enabled = nextRule.Enabled
		run.mu.Unlock()
		if !mountRuleEqualConfig(oldRule, nextRule) {
			toStop = append(toStop, id)
			toRestart = append(toRestart, nextRule)
		}
	}
	a.clientMu.Unlock()

	for _, id := range toStop {
		a.stopDesktopMountRunner(id)
	}
	var firstErr error
	for _, r := range toRestart {
		if lErr := a.launchDesktopMountRunner(prof, r, true, false); lErr != nil && firstErr == nil {
			firstErr = lErr
		}
	}
	snap, sErr := a.GetRemoteClientSnapshot()
	if firstErr != nil {
		return snap, firstErr
	}
	return snap, sErr
}

func (a *App) handleDesktopMountOp(req tunnel.HeadlessMountOpRequest) (RemoteClientSnapshot, []tunnel.HeadlessMountStatus, error) {
	stateDir := a.resolveClientStateDir()
	op := strings.ToLower(strings.TrimSpace(req.Op))

	switch op {
	case "stop_all":
		snap, err := a.StopAllDesktopMounts()
		return snap, a.buildDesktopMountStatuses(), err

	case "add":
		if req.Rule == nil {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), errors.New("缺少挂载规则参数")
		}
		prof, err := a.resolveDesktopForwardProfile(req.PeerSelector)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
		}
		if prof.TransportMode == TransportDirectTCP {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), errors.New("IP 直连模式未使用加密隧道，暂不支持磁盘挂载")
		}
		nr := tunnel.NormalizeMountRuleForOS(*req.Rule, prof.Name, stdruntime.GOOS)
		if err := tunnel.ValidateMountRuleForOS(nr, stdruntime.GOOS); err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
		}
		byPeer, err := tunnel.LoadDesktopMounts(stateDir)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
		}
		existing := append([]tunnel.MountRule(nil), byPeer[prof.ID]...)
		if req.ReuseExisting {
			for _, r := range existing {
				if r.RemotePath == nr.RemotePath && (nr.MountPoint == "" || strings.EqualFold(r.MountPoint, nr.MountPoint)) {
					if req.StartNow {
						if err := a.launchDesktopMountRunner(prof, r, true, false); err != nil {
							return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
						}
						a.addPersistedDesktopMountRef(prof.ID, r.ID)
					}
					snap, sErr := a.GetRemoteClientSnapshot()
					return snap, a.buildDesktopMountStatuses(), sErr
				}
			}
		}
		if nr.MountPoint != "" {
			for _, r := range existing {
				if strings.EqualFold(r.MountPoint, nr.MountPoint) {
					return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), fmt.Errorf("本地挂载点已存在: %s", nr.MountPoint)
				}
			}
		}
		nextRules := append(existing, nr)
		snap, err := a.SaveProfileMountRules(prof.ID, nextRules)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
		}
		if req.StartNow && nr.Enabled {
			if lErr := a.launchDesktopMountRunner(prof, nr, true, false); lErr != nil {
				return snap, a.buildDesktopMountStatuses(), lErr
			}
			a.addPersistedDesktopMountRef(prof.ID, nr.ID)
			snap, _ = a.GetRemoteClientSnapshot()
		}
		return snap, a.buildDesktopMountStatuses(), nil

	case "start", "stop", "enable", "disable", "remove":
		peers, profMap, err := a.loadDesktopMountPeers(stateDir)
		if err != nil {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
		}
		// Copy into a match-only slice augmented with live auto-selected drive letters/paths
		// so commands like `ldq umount Z:` match rules configured with mountPoint="".
		matchPeers := make([]tunnel.HeadlessPeerProfile, len(peers))
		a.clientMu.Lock()
		for i := range peers {
			cp := peers[i]
			cp.Mounts = append([]tunnel.MountRule(nil), peers[i].Mounts...)
			for j := range cp.Mounts {
				if run := a.desktopMounts[cp.Mounts[j].ID]; run != nil {
					run.mu.Lock()
					if run.actualMountPoint != "" && strings.TrimSpace(cp.Mounts[j].MountPoint) == "" {
						cp.Mounts[j].MountPoint = run.actualMountPoint
					}
					run.mu.Unlock()
				}
			}
			matchPeers[i] = cp
		}
		a.clientMu.Unlock()
		pi, ri, rErr := tunnel.ResolveSavedMountRule(matchPeers, req.PeerSelector, req.Selector)
		if rErr != nil {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), rErr
		}
		peer := peers[pi]
		prof, ok := profMap[peer.ID]
		if !ok {
			return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), errors.New("未找到对应的远端设备")
		}
		rule := peer.Mounts[ri]
		switch op {
		case "start":
			if !rule.Enabled {
				next := append([]tunnel.MountRule(nil), peer.Mounts...)
				next[ri].Enabled = true
				if _, err := a.SaveProfileMountRules(prof.ID, next); err != nil {
					return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
				}
				rule.Enabled = true
			}
			if err := a.launchDesktopMountRunner(prof, rule, true, false); err != nil {
				return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
			}
			a.addPersistedDesktopMountRef(prof.ID, rule.ID)
		case "stop":
			a.removePersistedDesktopMountRef(rule.ID)
			a.clearDesktopMountAutoStart(rule.ID, prof.ID, false)
			a.stopDesktopMountRunner(rule.ID)
		case "enable":
			next := append([]tunnel.MountRule(nil), peer.Mounts...)
			next[ri].Enabled = true
			next[ri].AutoStart = true
			if _, err := a.SaveProfileMountRules(prof.ID, next); err != nil {
				return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
			}
			if req.StartNow {
				if err := a.launchDesktopMountRunner(prof, next[ri], true, false); err != nil {
					return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
				}
				a.addPersistedDesktopMountRef(prof.ID, next[ri].ID)
			}
		case "disable":
			a.removePersistedDesktopMountRef(rule.ID)
			next := append([]tunnel.MountRule(nil), peer.Mounts...)
			next[ri].AutoStart = false
			next[ri].Enabled = false
			if _, err := a.SaveProfileMountRules(prof.ID, next); err != nil {
				return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
			}
			a.stopDesktopMountRunner(rule.ID)
		case "remove":
			a.removePersistedDesktopMountRef(rule.ID)
			next := append([]tunnel.MountRule(nil), peer.Mounts[:ri]...)
			next = append(next, peer.Mounts[ri+1:]...)
			if _, err := a.SaveProfileMountRules(prof.ID, next); err != nil {
				return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), err
			}
			a.stopDesktopMountRunner(rule.ID)
		}
		snap, sErr := a.GetRemoteClientSnapshot()
		return snap, a.buildDesktopMountStatuses(), sErr

	default:
		return RemoteClientSnapshot{}, a.buildDesktopMountStatuses(), fmt.Errorf("未知磁盘挂载操作: %s", req.Op)
	}
}
