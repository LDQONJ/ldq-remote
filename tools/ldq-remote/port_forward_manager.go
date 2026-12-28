package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const standalonePortForwardsFileName = "standalone_port_forwards.json"

type persistedStandalonePortForwards struct {
	EnabledProfileIDs []string `json:"enabledProfileIds"`
}

func normalizePersistedProfileIDs(ids []string) []string {
	if len(ids) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (a *App) standalonePortForwardsFilePath() string {
	return filepath.Join(a.resolveClientStateDir(), standalonePortForwardsFileName)
}

func (a *App) loadPersistedStandalonePortForwardIDs() []string {
	a.standalonePFPersistMu.Lock()
	defer a.standalonePFPersistMu.Unlock()
	return a.loadPersistedStandalonePortForwardIDsLocked()
}

func (a *App) loadPersistedStandalonePortForwardIDsLocked() []string {
	data, err := os.ReadFile(a.standalonePortForwardsFilePath())
	if err != nil {
		return []string{}
	}
	var doc persistedStandalonePortForwards
	if err := json.Unmarshal(data, &doc); err != nil {
		return []string{}
	}
	return normalizePersistedProfileIDs(doc.EnabledProfileIDs)
}

func (a *App) savePersistedStandalonePortForwardIDsLocked(ids []string) error {
	path := a.standalonePortForwardsFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	doc := persistedStandalonePortForwards{
		EnabledProfileIDs: normalizePersistedProfileIDs(ids),
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a *App) addPersistedStandalonePortForwardID(id string) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return
	}
	a.standalonePFPersistMu.Lock()
	defer a.standalonePFPersistMu.Unlock()
	ids := a.loadPersistedStandalonePortForwardIDsLocked()
	for _, cur := range ids {
		if cur == cleanID {
			return
		}
	}
	ids = append(ids, cleanID)
	if err := a.savePersistedStandalonePortForwardIDsLocked(ids); err != nil {
		log.Printf("[port-forward] save persisted ID %s failed: %v", cleanID, err)
	}
}

func (a *App) removePersistedStandalonePortForwardID(id string) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return
	}
	a.standalonePFPersistMu.Lock()
	defer a.standalonePFPersistMu.Unlock()
	ids := a.loadPersistedStandalonePortForwardIDsLocked()
	if len(ids) == 0 {
		return
	}
	kept := make([]string, 0, len(ids))
	changed := false
	for _, cur := range ids {
		if cur == cleanID {
			changed = true
			continue
		}
		kept = append(kept, cur)
	}
	if !changed {
		return
	}
	if err := a.savePersistedStandalonePortForwardIDsLocked(kept); err != nil {
		log.Printf("[port-forward] remove persisted ID %s failed: %v", cleanID, err)
	}
}

func (a *App) clearPersistedStandalonePortForwardIDs() {
	a.standalonePFPersistMu.Lock()
	defer a.standalonePFPersistMu.Unlock()
	if err := a.savePersistedStandalonePortForwardIDsLocked(nil); err != nil {
		log.Printf("[port-forward] clear persisted IDs failed: %v", err)
	}
}

// StandalonePortForwardView summarizes an independently managed per-device port-forwarding tunnel.
type StandalonePortForwardView struct {
	ProfileID                 string                         `json:"profileId"`
	ProfileName               string                         `json:"profileName,omitempty"`
	HostOS                    string                         `json:"hostOs,omitempty"`
	Enabled                   bool                           `json:"enabled"`
	Connecting                bool                           `json:"connecting"`
	Connected                 bool                           `json:"connected"`
	HostUpdating              bool                           `json:"hostUpdating,omitempty"`
	ModeLabel                 string                         `json:"modeLabel,omitempty"`
	ActiveRoute               string                         `json:"activeRoute,omitempty"`
	ActiveAddr                string                         `json:"activeAddr,omitempty"`
	ActiveFamily              string                         `json:"activeFamily,omitempty"`
	RemoteAddr                string                         `json:"remoteAddr,omitempty"`
	BytesSent                 uint64                         `json:"bytesSent,omitempty"`
	BytesReceived             uint64                         `json:"bytesReceived,omitempty"`
	StartedAtMs               int64                          `json:"startedAtMs,omitempty"`
	Error                     string                         `json:"error,omitempty"`
	PortForwards              []tunnel.PortForwardRule       `json:"portForwards,omitempty"`
	PortForwardStatuses       []tunnel.PortForwardRuleStatus `json:"portForwardStatuses,omitempty"`
	ReverseForwardUnsupported bool                           `json:"reverseForwardUnsupported,omitempty"`
}

type standalonePortForwardSession struct {
	profile       RemoteHostProfile
	sess          *tunnel.ClientSession
	tunnelCtx     context.Context
	tunnelCancel  context.CancelFunc
	fwdHub        *tunnel.PortForwardHub
	monitorCancel context.CancelFunc
	startedAtMs   int64
	connecting    bool
	hostUpdating  bool
	lastError     string
	closed        bool
	closedBytesTx uint64
	closedBytesRx uint64
	notifyPending atomic.Bool
}

func (a *App) resolveForwardLoopPipeNames() []string {
	if a == nil {
		return nil
	}
	trimmed := strings.TrimSpace(a.pipeName)
	if trimmed == "" {
		return nil
	}
	if trimmed == tunnel.ControlPipeName {
		if tunnel.StatusPipeName != "" {
			return []string{tunnel.StatusPipeName, tunnel.ControlPipeName}
		}
		return []string{tunnel.ControlPipeName}
	}
	return []string{trimmed}
}

func (a *App) hasStandalonePortForwardLocked(profileID string) bool {
	if a == nil || profileID == "" {
		return false
	}
	s := a.standalonePortForwards[profileID]
	return s != nil && !s.closed
}

func (a *App) standalonePortForwardHubForProfileLocked(profileID string) (*tunnel.PortForwardHub, bool) {
	if a == nil || profileID == "" {
		return nil, false
	}
	s := a.standalonePortForwards[profileID]
	if s == nil || s.closed || s.fwdHub == nil {
		return nil, false
	}
	return s.fwdHub, true
}

func (a *App) detachStandalonePortForwardLocked(id string) *standalonePortForwardSession {
	if a == nil || a.standalonePortForwards == nil {
		return nil
	}
	s := a.standalonePortForwards[id]
	if s == nil {
		return nil
	}
	delete(a.standalonePortForwards, id)
	kept := a.standalonePortForwardOrder[:0]
	for _, item := range a.standalonePortForwardOrder {
		if item != id {
			kept = append(kept, item)
		}
	}
	a.standalonePortForwardOrder = kept
	return s
}

func (a *App) addStandalonePortForwardLocked(s *standalonePortForwardSession) {
	if a == nil || s == nil {
		return
	}
	if a.standalonePortForwards == nil {
		a.standalonePortForwards = make(map[string]*standalonePortForwardSession)
	}
	id := s.profile.ID
	a.standalonePortForwards[id] = s
	exists := false
	for _, item := range a.standalonePortForwardOrder {
		if item == id {
			exists = true
			break
		}
	}
	if !exists {
		a.standalonePortForwardOrder = append(a.standalonePortForwardOrder, id)
	}
}

func (a *App) checkStandaloneForwardPortConflictLocked(excludeProfileID string, rules []tunnel.PortForwardRule) error {
	if len(rules) == 0 {
		return nil
	}
	wanted := make(map[int]struct{})
	for _, r := range rules {
		if r.Enabled && r.Direction == tunnel.PortForwardForward {
			wanted[r.LocalPort] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}

	checkAgainst := func(prof RemoteHostProfile) error {
		if prof.ID == excludeProfileID {
			return nil
		}
		for _, r := range prof.PortForwards {
			if !r.Enabled || r.Direction != tunnel.PortForwardForward {
				continue
			}
			if _, hit := wanted[r.LocalPort]; hit {
				devName := strings.TrimSpace(prof.Name)
				if devName == "" {
					devName = strings.TrimSpace(prof.TunnelRoom)
				}
				if devName == "" {
					devName = "另一台设备"
				}
				return fmt.Errorf("本机端口 %d 已被设备「%s」的端口映射占用", r.LocalPort, devName)
			}
		}
		return nil
	}

	for id, s := range a.standalonePortForwards {
		if id == excludeProfileID || s == nil || s.closed {
			continue
		}
		if err := checkAgainst(s.profile); err != nil {
			return err
		}
	}
	for id, ac := range a.activeClients {
		if id == excludeProfileID || ac == nil || ac.closed || ac.fwdHub == nil {
			continue
		}
		if err := checkAgainst(ac.profile); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) buildStandalonePortForwardViewsLocked() []StandalonePortForwardView {
	if a == nil || len(a.standalonePortForwards) == 0 {
		return []StandalonePortForwardView{}
	}
	out := make([]StandalonePortForwardView, 0, len(a.standalonePortForwards))
	seen := make(map[string]bool, len(a.standalonePortForwards))
	appendEntry := func(s *standalonePortForwardSession) {
		if s == nil || s.closed {
			return
		}
		seen[s.profile.ID] = true
		v := StandalonePortForwardView{
			ProfileID:    s.profile.ID,
			ProfileName:  s.profile.Name,
			HostOS:       s.profile.HostOS,
			Enabled:      true,
			Connecting:   s.connecting,
			HostUpdating: s.hostUpdating,
			StartedAtMs:  s.startedAtMs,
			Error:        s.lastError,
			PortForwards: append([]tunnel.PortForwardRule(nil), s.profile.PortForwards...),
			BytesSent:    s.closedBytesTx,
			BytesReceived: s.closedBytesRx,
		}
		if s.fwdHub != nil {
			v.PortForwardStatuses = s.fwdHub.Statuses()
			v.ReverseForwardUnsupported = s.fwdHub.ReverseForwardUnsupported()
		}
		if s.sess != nil {
			st := s.sess.Status()
			v.Connected = st.Connected
			v.ModeLabel = st.ModeLabel
			v.ActiveRoute = st.ActiveRoute
			v.ActiveAddr = st.ActiveAddr
			v.ActiveFamily = st.ActiveFamily
			v.RemoteAddr = st.RemoteAddr
			v.BytesSent += st.BytesSent
			v.BytesReceived += st.BytesReceived
			if v.Error == "" && st.Error != "" && !st.Connected {
				v.Error = st.Error
			}
		}
		out = append(out, v)
	}
	for _, id := range a.standalonePortForwardOrder {
		if s := a.standalonePortForwards[id]; s != nil && !seen[id] {
			appendEntry(s)
		}
	}
	for id, s := range a.standalonePortForwards {
		if !seen[id] {
			appendEntry(s)
		}
	}
	return out
}

func (a *App) teardownStandalonePortForwardSession(s *standalonePortForwardSession) {
	if s == nil {
		return
	}
	a.clientMu.Lock()
	if s.closed {
		a.clientMu.Unlock()
		return
	}
	s.closed = true
	monCancel := s.monitorCancel
	s.monitorCancel = nil
	fwdHub := s.fwdHub
	s.fwdHub = nil
	tunCancel := s.tunnelCancel
	s.tunnelCancel = nil
	sess := s.sess
	s.sess = nil
	profileID := s.profile.ID
	a.clientMu.Unlock()

	if monCancel != nil {
		monCancel()
	}
	if fwdHub != nil {
		if sess != nil && sess.ForwardHub() == fwdHub {
			sess.SetForwardHub(nil)
		}
		fwdHub.Close()
	}
	if tunCancel != nil {
		tunCancel()
	}
	if sess != nil {
		a.releaseSharedTunnelHolder(profileID, sess, holderPortForward, false)
	}
}

func (a *App) bindActiveSessionForwardHubCallback(active *activeClientSession, hub *tunnel.PortForwardHub) {
	if a == nil || active == nil || hub == nil {
		return
	}
	hub.SetOnChange(func() {
		a.clientMu.Lock()
		var br *viewerSessionBridge
		if a.isActiveSessionLocked(active) {
			br = active.viewerBridge
		}
		a.clientMu.Unlock()
		if br != nil {
			go br.SendStats(a.buildSessionViewSnapshot(active))
		}
	})
}

func (a *App) scheduleStandalonePortForwardEmit(s *standalonePortForwardSession) {
	if a == nil || s == nil {
		return
	}
	if !s.notifyPending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		time.Sleep(80 * time.Millisecond)
		s.notifyPending.Store(false)

		a.clientMu.Lock()
		closed := s.closed
		pid := s.profile.ID
		active := a.activeClients[pid]
		var bridge *viewerSessionBridge
		var activeView RemoteClientSessionView
		if active != nil && !active.closed && active.viewerBridge != nil {
			bridge = active.viewerBridge
			activeView = a.buildSessionViewForSessionLocked(active)
		}
		a.clientMu.Unlock()

		if closed {
			return
		}
		if bridge != nil {
			bridge.SendStats(activeView)
		}
		if snap, err := a.GetRemoteClientSnapshot(); err == nil && a.ctx != nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}()
}

// StartStandalonePortForward opens or attaches a persistent tunnel dedicated to port forwarding
// for profile id without initiating remote screen capture or RDP.
func (a *App) StartStandalonePortForward(id string) (RemoteClientSnapshot, error) {
	return a.startStandalonePortForwardInternal(id, false)
}

// RestoreStandalonePortForwards automatically re-enables previously persisted standalone
// port-forward mappings after an app restart, update, or OS reboot.
func (a *App) RestoreStandalonePortForwards() {
	if a == nil || a.quitting.Load() {
		return
	}
	ids := a.loadPersistedStandalonePortForwardIDs()
	if len(ids) == 0 {
		return
	}
	restored := 0
	for _, id := range ids {
		if a.quitting.Load() {
			return
		}
		if _, err := a.startStandalonePortForwardInternal(id, true); err != nil {
			log.Printf("[port-forward] auto-restore %s skipped: %v", id, err)
			continue
		}
		restored++
	}
	if restored > 0 && a.ctx != nil {
		if snap, err := a.GetRemoteClientSnapshot(); err == nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}
}

func (a *App) startStandalonePortForwardInternal(id string, isAutoRestore bool) (RemoteClientSnapshot, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return RemoteClientSnapshot{}, errors.New("请选择要开启端口映射的设备")
	}
	if a.isProfileControlDenied(id) {
		if isAutoRestore {
			a.removePersistedStandalonePortForwardID(id)
		}
		return RemoteClientSnapshot{}, errors.New("对方未允许你控制此设备")
	}
	if a.isProfileIdleAccessDenied(id) {
		if isAutoRestore {
			a.removePersistedStandalonePortForwardID(id)
		}
		return RemoteClientSnapshot{}, errors.New("对方未开启“允许未远控本机时查看文件或转发端口”")
	}

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)

	a.clientMu.Lock()
	if existing := a.standalonePortForwards[id]; existing != nil && !existing.closed {
		a.clientMu.Unlock()
		return a.GetRemoteClientSnapshot()
	}
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}
	var targetProfile *RemoteHostProfile
	for i := range profiles {
		if profiles[i].ID == id {
			cp := profiles[i]
			targetProfile = &cp
			break
		}
	}
	if targetProfile == nil {
		a.clientMu.Unlock()
		if isAutoRestore {
			a.removePersistedStandalonePortForwardID(id)
		}
		return RemoteClientSnapshot{}, errors.New("未找到指定的远端设备配置")
	}
	profile := normalizeRemoteProfile(*targetProfile)
	if profile.TransportMode == TransportDirectTCP {
		a.clientMu.Unlock()
		if isAutoRestore {
			a.removePersistedStandalonePortForwardID(id)
		}
		return RemoteClientSnapshot{}, errors.New("IP 直连模式未使用加密隧道，暂不支持独立端口映射")
	}
	if err := tunnel.ValidatePortForwardRules(profile.PortForwards); err != nil {
		a.clientMu.Unlock()
		if isAutoRestore {
			a.removePersistedStandalonePortForwardID(id)
		}
		return RemoteClientSnapshot{}, err
	}
	if err := a.checkStandaloneForwardPortConflictLocked(id, profile.PortForwards); err != nil {
		a.clientMu.Unlock()
		if isAutoRestore {
			a.removePersistedStandalonePortForwardID(id)
		}
		return RemoteClientSnapshot{}, err
	}
	if profile.RequireAuthBeforeConnect && !isAutoRestore {
		a.clientMu.Unlock()
		if err := a.verifyProfileConnectAuth(profile, "开启端口映射", false); err != nil {
			return RemoteClientSnapshot{}, err
		}
		a.clientMu.Lock()
		if existing := a.standalonePortForwards[id]; existing != nil && !existing.closed {
			a.clientMu.Unlock()
			return a.GetRemoteClientSnapshot()
		}
		if err := a.checkStandaloneForwardPortConflictLocked(id, profile.PortForwards); err != nil {
			a.clientMu.Unlock()
			return RemoteClientSnapshot{}, err
		}
	}

	// Prefer handing off an active remote session's PortForwardHub directly so listeners
	// stay bound uninterrupted without hitting local socket bind collisions (WSAEADDRINUSE).
	var (
		prevActive       *activeClientSession
		prevActiveSess   *tunnel.ClientSession
		fwdHub           *tunnel.PortForwardHub
		handedFromActive bool
	)
	if active := a.activeClients[id]; active != nil && !active.closed {
		prevActive = active
		prevActiveSess = active.sess
		if active.fwdHub != nil {
			fwdHub = active.fwdHub
			active.fwdHub = nil
			handedFromActive = true
		}
	}

	if fwdHub == nil {
		// Create hub with empty rules first; any fallback session listeners are cleared before binding.
		fwdHub = tunnel.NewPortForwardHub(nil)
		if pipes := a.resolveForwardLoopPipeNames(); len(pipes) > 0 {
			fwdHub.SetLocalPipeNames(pipes...)
		}
	}
	spf := &standalonePortForwardSession{
		profile:     profile,
		fwdHub:      fwdHub,
		startedAtMs: time.Now().UnixMilli(),
		connecting:  true,
	}
	fwdHub.SetOnChange(func() {
		a.scheduleStandalonePortForwardEmit(spf)
	})
	a.addStandalonePortForwardLocked(spf)
	a.clientMu.Unlock()

	if !handedFromActive {
		if prevActiveSess != nil {
			_, _ = prevActiveSess.SetPortForwardRules(nil)
		}
		if err := fwdHub.SetRules(profile.PortForwards); err != nil {
			a.clientMu.Lock()
			if a.standalonePortForwards[id] == spf {
				a.detachStandalonePortForwardLocked(id)
			}
			a.clientMu.Unlock()
			a.teardownStandalonePortForwardSession(spf)
			if prevActiveSess != nil {
				a.restorePortForwardsToRemoteSession(id)
			}
			if isAutoRestore {
				a.removePersistedStandalonePortForwardID(id)
			}
			return RemoteClientSnapshot{}, err
		}
	}

	abortStart := func() {
		var restoreBridge *viewerSessionBridge
		var restoreView RemoteClientSessionView
		a.clientMu.Lock()
		if handedFromActive && prevActive != nil && !prevActive.closed &&
			a.activeClients[id] == prevActive && prevActive.fwdHub == nil && spf.fwdHub == fwdHub {
			prevActive.fwdHub = fwdHub
			spf.fwdHub = nil
			a.bindActiveSessionForwardHubCallback(prevActive, fwdHub)
			if prevActive.viewerBridge != nil {
				restoreBridge = prevActive.viewerBridge
				restoreView = a.buildSessionViewForSessionLocked(prevActive)
			}
		}
		if a.standalonePortForwards[id] == spf {
			a.detachStandalonePortForwardLocked(id)
		}
		a.clientMu.Unlock()
		a.teardownStandalonePortForwardSession(spf)
		if !handedFromActive && prevActiveSess != nil {
			a.restorePortForwardsToRemoteSession(id)
		} else if restoreBridge != nil {
			restoreBridge.SendStats(restoreView)
		}
	}

	profile = a.enrichProfileRelaysFromPool(profile)
	if profile.TunnelServer == "" && len(profile.RelayServers) == 0 || profile.TunnelToken == "" {
		abortStart()
		if isAutoRestore {
			a.removePersistedStandalonePortForwardID(id)
		}
		return RemoteClientSnapshot{}, errors.New("请先完善中转服务器地址和房间密钥，或使用配对码绑定")
	}

	started, tCtx, _, dialErr := a.acquireSharedTunnelForHolder(profile, holderPortForward, fwdHub, nil)
	if dialErr == nil && started != nil {
		if existing := started.ForwardHub(); existing != nil && existing != fwdHub {
			fwdHub.MergeEphemeralFrom(existing)
		}
	}
	if dialErr != nil {
		if !isAutoRestore {
			abortStart()
			return RemoteClientSnapshot{}, dialErr
		}
		// Keep local listeners bound and enter background reconnect loop so transient
		// network unavailability right after reboot/update recovers automatically.
		monCtx, monCancel := context.WithCancel(context.Background())
		a.clientMu.Lock()
		if spf.closed || a.standalonePortForwards[id] != spf {
			a.clientMu.Unlock()
			monCancel()
			return a.GetRemoteClientSnapshot()
		}
		spf.profile = profile
		spf.monitorCancel = monCancel
		spf.connecting = true
		spf.lastError = dialErr.Error()
		a.clientMu.Unlock()
		go a.monitorStandalonePortForward(monCtx, spf)
		a.scheduleStandalonePortForwardEmit(spf)
		return a.GetRemoteClientSnapshot()
	}

	st := started.Status()
	if st.PeerFingerprint != "" && profile.PeerCertFingerprint == "" {
		profile.PeerCertFingerprint = tunnel.NormalizeFingerprint(st.PeerFingerprint)
		a.persistUpdatedRemoteProfile(profilesPath, profile)
	}

	monCtx, monCancel := context.WithCancel(context.Background())
	var bridgeToSync *viewerSessionBridge
	var bridgeView RemoteClientSessionView

	a.clientMu.Lock()
	if spf.closed || a.standalonePortForwards[id] != spf {
		a.clientMu.Unlock()
		monCancel()
		a.releaseSharedTunnelHolder(id, started, holderPortForward, false)
		return a.GetRemoteClientSnapshot()
	}
	spf.profile = profile
	spf.sess = started
	spf.tunnelCtx = tCtx
	spf.tunnelCancel = nil // Owned by shared tunnel pool
	spf.monitorCancel = monCancel
	spf.connecting = false
	spf.lastError = ""
	if active := a.activeClients[id]; active != nil && !active.closed && active.viewerBridge != nil {
		bridgeToSync = active.viewerBridge
		bridgeView = a.buildSessionViewForSessionLocked(active)
	}
	a.clientMu.Unlock()

	a.addPersistedStandalonePortForwardID(id)
	if handedFromActive {
		if prevActiveSess != nil && prevActiveSess != started {
			fwdHub.DetachSession(prevActiveSess)
		}
		_ = fwdHub.SetRules(profile.PortForwards)
	}
	fwdHub.AttachSession(started)
	go a.monitorStandalonePortForward(monCtx, spf)
	if bridgeToSync != nil {
		bridgeToSync.SendStats(bridgeView)
	}
	return a.GetRemoteClientSnapshot()
}

func (a *App) monitorStandalonePortForward(ctx context.Context, spf *standalonePortForwardSession) {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	retryAttempt := 0

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		a.clientMu.Lock()
		if spf.closed || a.standalonePortForwards[spf.profile.ID] != spf {
			a.clientMu.Unlock()
			return
		}
		sess := spf.sess
		profile := spf.profile
		fwdHub := spf.fwdHub
		a.clientMu.Unlock()

		if sess != nil {
			st := sess.Status()
			if strings.EqualFold(st.SessionEndedReason, tunnel.SessionEndedReasonControlDenied) ||
				strings.EqualFold(st.SessionEndedReason, tunnel.SessionEndedReasonIdleAccessDenied) ||
				a.isProfileControlDenied(profile.ID) ||
				a.isProfileIdleAccessDenied(profile.ID) {
				a.removePersistedStandalonePortForwardID(profile.ID)
				a.clientMu.Lock()
				if a.standalonePortForwards[profile.ID] == spf {
					a.detachStandalonePortForwardLocked(profile.ID)
				}
				a.clientMu.Unlock()
				a.teardownStandalonePortForwardSession(spf)
				if snap, err := a.GetRemoteClientSnapshot(); err == nil && a.ctx != nil {
					wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
				}
				return
			}
			if st.Connected {
				retryAttempt = 0
				a.clientMu.Lock()
				if !spf.closed {
					spf.hostUpdating = false
					spf.lastError = ""
				}
				a.clientMu.Unlock()
				continue
			}

			// Session disconnected unexpectedly: bank traffic counters and tear down dead session.
			if fwdHub != nil {
				fwdHub.DetachSession(sess)
			}
			a.clientMu.Lock()
			if !spf.closed && spf.sess == sess {
				spf.closedBytesTx += st.BytesSent
				spf.closedBytesRx += st.BytesReceived
				spf.hostUpdating = st.HostUpdating
				if st.HostUpdating {
					spf.lastError = "被控端正在更新，等待自动重连"
				} else if st.Error != "" {
					spf.lastError = st.Error
				} else {
					spf.lastError = "隧道连接已断开，正在重连"
				}
				tunCancel := spf.tunnelCancel
				spf.sess = nil
				spf.tunnelCtx = nil
				spf.tunnelCancel = nil
				spf.connecting = true
				a.clientMu.Unlock()
				if tunCancel != nil {
					tunCancel()
				}
				a.releaseSharedTunnelHolder(profile.ID, sess, holderPortForward, false)
			} else {
				a.clientMu.Unlock()
			}
			a.scheduleStandalonePortForwardEmit(spf)
		}

		// Reconnect with backoff while standalone port forward stays enabled.
		backoff := 2 * time.Second
		if retryAttempt >= 2 {
			backoff = 5 * time.Second
		}
		if retryAttempt >= 5 {
			backoff = 10 * time.Second
		}
		retryAttempt++
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}

		a.clientMu.Lock()
		if spf.closed || a.standalonePortForwards[profile.ID] != spf {
			a.clientMu.Unlock()
			return
		}
		curProf := spf.profile
		fwdHub = spf.fwdHub
		a.clientMu.Unlock()

		if a.isProfileControlDenied(curProf.ID) || a.isProfileIdleAccessDenied(curProf.ID) {
			a.removePersistedStandalonePortForwardID(curProf.ID)
			a.clientMu.Lock()
			if a.standalonePortForwards[curProf.ID] == spf {
				a.detachStandalonePortForwardLocked(curProf.ID)
			}
			a.clientMu.Unlock()
			a.teardownStandalonePortForwardSession(spf)
			return
		}

		started, tCtx, _, dialErr := a.acquireSharedTunnelForHolder(curProf, holderPortForward, fwdHub, nil)
		if dialErr != nil {
			a.clientMu.Lock()
			if !spf.closed {
				spf.lastError = dialErr.Error()
				spf.connecting = false
			}
			a.clientMu.Unlock()
			a.scheduleStandalonePortForwardEmit(spf)
			continue
		}

		a.clientMu.Lock()
		if spf.closed || a.standalonePortForwards[curProf.ID] != spf {
			a.clientMu.Unlock()
			a.releaseSharedTunnelHolder(curProf.ID, started, holderPortForward, false)
			return
		}
		spf.sess = started
		spf.tunnelCtx = tCtx
		spf.tunnelCancel = nil // Owned by shared tunnel pool
		spf.connecting = false
		spf.hostUpdating = false
		spf.lastError = ""
		a.clientMu.Unlock()

		if fwdHub != nil {
			fwdHub.AttachSession(started)
		}
		a.scheduleStandalonePortForwardEmit(spf)
	}
}

// handoffPortForwardToActiveSessionLocked restores port forwarding onto an open remote-control
// session when standalone port forwarding is disabled mid-session.
func (a *App) restorePortForwardsToRemoteSession(profileID string) {
	a.clientMu.Lock()
	if a.hasStandalonePortForwardLocked(profileID) {
		a.clientMu.Unlock()
		return
	}
	active := a.activeClients[profileID]
	if active == nil || active.closed || active.profile.TransportMode == TransportDirectTCP {
		a.clientMu.Unlock()
		return
	}
	rules := append([]tunnel.PortForwardRule(nil), active.profile.PortForwards...)
	hub := active.fwdHub
	sess := active.sess
	a.clientMu.Unlock()

	if hub != nil {
		_ = hub.SetRules(rules)
	} else if sess != nil {
		_, _ = sess.SetPortForwardRules(rules)
	}

	a.clientMu.Lock()
	var bridge *viewerSessionBridge
	var activeView RemoteClientSessionView
	if a.isActiveSessionLocked(active) && active.viewerBridge != nil {
		bridge = active.viewerBridge
		activeView = a.buildSessionViewForSessionLocked(active)
	}
	a.clientMu.Unlock()
	if bridge != nil {
		bridge.SendStats(activeView)
	}
}

func (a *App) stopAndRestoreStandalonePortForward(s *standalonePortForwardSession, profileID string) {
	if s == nil {
		if profileID != "" {
			a.restorePortForwardsToRemoteSession(profileID)
		}
		return
	}
	if profileID == "" {
		profileID = s.profile.ID
	}

	var (
		handedHub        *tunnel.PortForwardHub
		oldActiveHub     *tunnel.PortForwardHub
		prevSpfSess      *tunnel.ClientSession
		targetActive     *activeClientSession
		targetActiveSess *tunnel.ClientSession
		targetRules      []tunnel.PortForwardRule
	)

	a.clientMu.Lock()
	if !s.closed && s.fwdHub != nil && !a.hasStandalonePortForwardLocked(profileID) {
		if active := a.activeClients[profileID]; active != nil && !active.closed && active.profile.TransportMode != TransportDirectTCP {
			handedHub = s.fwdHub
			s.fwdHub = nil
			oldActiveHub = active.fwdHub
			active.fwdHub = handedHub
			prevSpfSess = s.sess
			targetActive = active
			targetActiveSess = active.sess
			targetRules = append([]tunnel.PortForwardRule(nil), active.profile.PortForwards...)
		}
	}
	a.clientMu.Unlock()

	if handedHub != nil {
		if oldActiveHub != nil {
			oldActiveHub.Close()
		}
		if targetActiveSess != nil {
			targetActiveSess.SetForwardHub(handedHub)
		}
		a.bindActiveSessionForwardHubCallback(targetActive, handedHub)
		if prevSpfSess != nil && prevSpfSess != targetActiveSess {
			handedHub.DetachSession(prevSpfSess)
		}
		_ = handedHub.SetRules(targetRules)
		if targetActiveSess != nil {
			handedHub.AttachSession(targetActiveSess)
		}
		a.teardownStandalonePortForwardSession(s)

		a.clientMu.Lock()
		var bridge *viewerSessionBridge
		var activeView RemoteClientSessionView
		if a.isActiveSessionLocked(targetActive) && targetActive.viewerBridge != nil {
			bridge = targetActive.viewerBridge
			activeView = a.buildSessionViewForSessionLocked(targetActive)
		}
		a.clientMu.Unlock()
		if bridge != nil {
			bridge.SendStats(activeView)
		}
		return
	}

	a.teardownStandalonePortForwardSession(s)
	if profileID != "" {
		a.restorePortForwardsToRemoteSession(profileID)
	}
}

// shutdownStandalonePortForwards closes live standalone port-forwarding tunnels during
// app exit, update, or reboot WITHOUT clearing the persisted enabled list so they
// automatically resume on the next launch.
func (a *App) shutdownStandalonePortForwards() {
	a.clientMu.Lock()
	var toStop []*standalonePortForwardSession
	for _, s := range a.standalonePortForwards {
		if s != nil {
			toStop = append(toStop, s)
		}
	}
	a.standalonePortForwards = nil
	a.standalonePortForwardOrder = nil
	a.clientMu.Unlock()

	for _, s := range toStop {
		a.teardownStandalonePortForwardSession(s)
	}
}

// StopStandalonePortForward stops the standalone port-forward tunnel for profile id
// without disturbing any active remote desktop viewer session, and hands any active
// port-forward rules back to an open remote-control session if one exists.
func (a *App) StopStandalonePortForward(id string) (RemoteClientSnapshot, error) {
	cleanID := strings.TrimSpace(id)
	a.removePersistedStandalonePortForwardID(cleanID)
	a.clientMu.Lock()
	s := a.detachStandalonePortForwardLocked(cleanID)
	a.clientMu.Unlock()

	a.stopAndRestoreStandalonePortForward(s, cleanID)
	return a.GetRemoteClientSnapshot()
}

// StopAllStandalonePortForwards closes all standalone port-forwarding tunnels across devices
// without touching remote desktop sessions, handing rules back to any open remote-control sessions.
func (a *App) StopAllStandalonePortForwards() (RemoteClientSnapshot, error) {
	a.clearPersistedStandalonePortForwardIDs()
	a.clientMu.Lock()
	var toStop []*standalonePortForwardSession
	for _, s := range a.standalonePortForwards {
		if s != nil {
			toStop = append(toStop, s)
		}
	}
	a.standalonePortForwards = nil
	a.standalonePortForwardOrder = nil
	a.clientMu.Unlock()

	for _, s := range toStop {
		a.stopAndRestoreStandalonePortForward(s, s.profile.ID)
	}
	return a.GetRemoteClientSnapshot()
}

// SaveProfilePortForwards updates and persists a device's port forwarding rules,
// hot-applying to any active standalone port-forward tunnel or live remote control session.
func (a *App) SaveProfilePortForwards(id string, rules []tunnel.PortForwardRule) (RemoteClientSnapshot, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return RemoteClientSnapshot{}, errors.New("无效的设备 ID")
	}
	norm := tunnel.NormalizePortForwardRules(rules)
	if norm == nil {
		norm = []tunnel.PortForwardRule{}
	}
	if err := tunnel.ValidatePortForwardRules(norm); err != nil {
		return RemoteClientSnapshot{}, err
	}

	profilesPath := a.clientProfilesFilePath()
	a.clientMu.Lock()
	spf := a.standalonePortForwards[cleanID]
	active := a.activeClients[cleanID]
	if (spf != nil && !spf.closed) || (active != nil && !active.closed) {
		if err := a.checkStandaloneForwardPortConflictLocked(cleanID, norm); err != nil {
			a.clientMu.Unlock()
			return RemoteClientSnapshot{}, err
		}
	}

	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	if loadErr != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, loadErr
	}
	found := false
	for i := range profiles {
		if profiles[i].ID == cleanID {
			profiles[i].PortForwards = append([]tunnel.PortForwardRule(nil), norm...)
			profiles[i].UpdatedAtMs = time.Now().UnixMilli()
			found = true
			break
		}
	}
	if !found {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, errors.New("未找到指定的远端设备配置")
	}
	if err := saveRemoteProfilesAtomic(profilesPath, profiles); err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}

	var targetHub *tunnel.PortForwardHub
	var fallbackSess *tunnel.ClientSession
	if spf != nil && !spf.closed {
		spf.profile.PortForwards = append([]tunnel.PortForwardRule(nil), norm...)
		targetHub = spf.fwdHub
	}
	if active != nil && !active.closed {
		active.profile.PortForwards = append([]tunnel.PortForwardRule(nil), norm...)
		if targetHub == nil {
			targetHub = active.fwdHub
			if targetHub == nil && active.profile.TransportMode != TransportDirectTCP {
				fallbackSess = active.sess
			}
		}
	}
	a.clientMu.Unlock()

	var applyErr error
	if targetHub != nil {
		applyErr = targetHub.SetRules(norm)
	} else if fallbackSess != nil {
		_, applyErr = fallbackSess.SetPortForwardRules(norm)
	}

	a.clientMu.Lock()
	var bridge *viewerSessionBridge
	var activeView RemoteClientSessionView
	if active != nil && !active.closed && active.viewerBridge != nil {
		bridge = active.viewerBridge
		activeView = a.buildSessionViewForSessionLocked(active)
	}
	a.clientMu.Unlock()

	if bridge != nil {
		if applyErr != nil {
			bridge.SendPortForwardsFailed(applyErr.Error())
		} else {
			bridge.SendStats(activeView)
		}
	}
	if applyErr != nil {
		return RemoteClientSnapshot{}, applyErr
	}
	return a.GetRemoteClientSnapshot()
}
