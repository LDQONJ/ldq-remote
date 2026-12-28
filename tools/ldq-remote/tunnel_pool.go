package main

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type sharedTunnelHolder uint8

const (
	holderDesktop sharedTunnelHolder = 1 << iota
	holderFile
	holderPortForward
	holderQuickSend
	holderTerminal
	holderDiskMount
	holderCLI
)

type sharedTunnelSlot struct {
	profileID     string
	profile       RemoteHostProfile
	sess          *tunnel.ClientSession
	tunnelCtx     context.Context
	tunnelCancel  context.CancelFunc
	monitorCancel context.CancelFunc
	holders       sharedTunnelHolder
	upgrading     atomic.Bool
	closed        bool
}

type idlePrewarmState struct {
	failCount   int
	nextRetryAt time.Time
	lastOnline  bool
}

func prewarmBackoffDuration(failCount int) time.Duration {
	switch {
	case failCount <= 1:
		return 30 * time.Second
	case failCount == 2:
		return 2 * time.Minute
	case failCount == 3:
		return 5 * time.Minute
	default:
		return 15 * time.Minute
	}
}

func isRelayRouteKind(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	return k == "relay" || strings.HasPrefix(k, "relay-")
}

func isTunnelProfileReusableMatch(cached, target RemoteHostProfile) bool {
	if strings.TrimSpace(cached.TunnelRoom) != strings.TrimSpace(target.TunnelRoom) {
		return false
	}
	if strings.TrimSpace(cached.TunnelToken) != strings.TrimSpace(target.TunnelToken) {
		return false
	}
	if strings.TrimSpace(cached.TunnelServer) != strings.TrimSpace(target.TunnelServer) {
		return false
	}
	if cached.TunnelPort != target.TunnelPort {
		return false
	}
	if cached.TransportMode != target.TransportMode {
		return false
	}
	return true
}

func (a *App) enrichProfileRelaysFromPool(profile RemoteHostProfile) RemoteHostProfile {
	a.relayPoolMu.Lock()
	poolSt, _, poolErr := loadRelayPoolStateFromPath(a.relayPoolFilePath())
	a.relayPoolMu.Unlock()
	if poolErr == nil && len(poolSt.Entries) > 0 {
		if len(profile.RelayServers) == 0 && strings.TrimSpace(profile.TunnelServer) != "" {
			profile.RelayServers = tunnel.ResolveEffectiveRelayEntries(
				nil,
				tunnel.MergeJNIServerAddr(profile.TunnelServer, profile.TunnelPort),
				profile.TunnelServerToken,
				profile.TunnelToken,
				profile.TunnelPort,
			)
		}
		if enriched, changed := enrichRelayEntriesFromPool(poolSt.Entries, profile.RelayServers, profile.RelayPoolIDs, profile.TunnelPort); changed {
			profile.RelayServers = enriched
		}
	}
	return profile
}

func (a *App) ensureSharedTunnelsLocked() {
	if a.sharedTunnels == nil {
		a.sharedTunnels = make(map[string]*sharedTunnelSlot)
	}
}

func (a *App) canKeepTunnelAsStandbyLocked(profileID string, profile RemoteHostProfile, sess *tunnel.ClientSession) bool {
	if a == nil || a.quitting.Load() || sess == nil || strings.TrimSpace(profileID) == "" {
		return false
	}
	if profile.TransportMode != TransportP2PFirst {
		return false
	}
	if a.isProfileControlDenied(profileID) || (a.isProfileIdleAccessDenied(profileID) && !a.isProfileIdleTerminalAllowed(profileID)) {
		return false
	}
	st := sess.Status()
	if !st.Connected || st.HostUpdating || st.SessionEndedReason != "" {
		return false
	}
	return true
}

func (a *App) getHealthySharedSession(profileID string) *tunnel.ClientSession {
	if a == nil || strings.TrimSpace(profileID) == "" {
		return nil
	}
	a.clientMu.Lock()
	slot := a.sharedTunnels[profileID]
	var sess *tunnel.ClientSession
	if slot != nil && !slot.closed && slot.sess != nil {
		sess = slot.sess
	}
	a.clientMu.Unlock()
	if sess == nil {
		return nil
	}
	st := sess.Status()
	if !st.Connected || st.HostUpdating || st.SessionEndedReason != "" {
		return nil
	}
	return sess
}

type sharedTunnelLiveSummary struct {
	ready     bool
	route     string
	modeLabel string
	rttMs     float64
}

func extractSessionLiveRttMs(st tunnel.TunnelStatus) float64 {
	if st.RttMs > 0 {
		return st.RttMs
	}
	for _, cs := range st.CandidateStats {
		if cs.Kind == st.ActiveRoute && (st.ActiveAddr == "" || cs.Addr == st.ActiveAddr) && cs.RttMs > 0 {
			return cs.RttMs
		}
	}
	return 0
}

func (a *App) getSharedTunnelLiveSummaryLocked(profileID string) sharedTunnelLiveSummary {
	if a == nil || a.sharedTunnels == nil {
		return sharedTunnelLiveSummary{}
	}
	slot := a.sharedTunnels[profileID]
	if slot == nil || slot.closed || slot.sess == nil {
		return sharedTunnelLiveSummary{}
	}
	st := slot.sess.Status()
	if !st.Connected || st.HostUpdating || st.SessionEndedReason != "" {
		return sharedTunnelLiveSummary{}
	}
	return sharedTunnelLiveSummary{
		ready:     true,
		route:     st.ActiveRoute,
		modeLabel: st.ModeLabel,
		rttMs:     extractSessionLiveRttMs(st),
	}
}

func (a *App) collectSharedTunnelSummaries(profiles []RemoteHostProfile) map[string]sharedTunnelLiveSummary {
	if a == nil || len(profiles) == 0 {
		return nil
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	if len(a.sharedTunnels) == 0 {
		return nil
	}
	out := make(map[string]sharedTunnelLiveSummary, len(a.sharedTunnels))
	for _, p := range profiles {
		if sum := a.getSharedTunnelLiveSummaryLocked(p.ID); sum.ready {
			out[p.ID] = sum
		}
	}
	return out
}

func (a *App) detachDeadSharedSlotCancelLocked(profileID string, deadSess *tunnel.ClientSession) context.CancelFunc {
	if a == nil || deadSess == nil || a.sharedTunnels == nil {
		return nil
	}
	slot := a.sharedTunnels[strings.TrimSpace(profileID)]
	if slot == nil || slot.closed || slot.sess != deadSess {
		return nil
	}
	cancel := slot.tunnelCancel
	slot.tunnelCancel = nil
	return cancel
}

func (a *App) closeSharedSlotDetached(slot *sharedTunnelSlot) {
	if slot == nil {
		return
	}
	if slot.monitorCancel != nil {
		slot.monitorCancel()
	}
	if slot.tunnelCancel != nil {
		slot.tunnelCancel()
	}
	if slot.sess != nil {
		_ = slot.sess.Close()
	}
}

// acquireSharedTunnelForHolder reuses a live shared tunnel for profileID when compatible,
// or dials a new shared ClientSession and registers it in the shared pool.
func (a *App) acquireSharedTunnelForHolder(
	profile RemoteHostProfile,
	holder sharedTunnelHolder,
	fwdHub *tunnel.PortForwardHub,
	fileHub *tunnel.FileHub,
) (sess *tunnel.ClientSession, tCtx context.Context, reused bool, err error) {
	profileID := strings.TrimSpace(profile.ID)
	if profileID == "" {
		return nil, nil, false, errors.New("无效的远端设备 ID")
	}

	// Preempt any in-flight background pre-warm dial for this exact profile so the user's
	// foreground connect does not compete for the host's aggressive punch slot.
	a.cancelInFlightPrewarm(profileID, 350*time.Millisecond)

	a.clientMu.Lock()
	a.ensureSharedTunnelsLocked()
	if slot := a.sharedTunnels[profileID]; slot != nil && !slot.closed && slot.sess != nil {
		if isTunnelProfileReusableMatch(slot.profile, profile) {
			st := slot.sess.Status()
			if st.Connected && !st.HostUpdating && st.SessionEndedReason == "" {
				slot.holders |= holder
				slot.profile = profile
				reusedSess := slot.sess
				reusedCtx := slot.tunnelCtx
				a.clientMu.Unlock()

				reusedSess.SetIdleStandby(false)
				reusedSess.SetAutoSwitchRelay(profile.AutoSwitchRelay)
				if profile.TransportMode == TransportP2PFirst {
					reusedSess.SetPunchStrengthWithTimestamp(profile.PunchStrength, profile.PunchStrengthUpdatedAtMs)
					go reusedSess.SyncPunchStrengthToPeer()
				} else {
					reusedSess.SetAggressivePunch(false)
				}
				if fwdHub != nil {
					reusedSess.SetForwardHub(fwdHub)
				}
				if fileHub != nil {
					reusedSess.SetFileHub(fileHub)
				}
				a.resetPrewarmBackoff(profileID)
				log.Printf("[tunnel-pool] ⚡ 复用已有长连接隧道: profile=%s holder=%d route=%s addr=%s",
					profileID, holder, st.ActiveRoute, st.ActiveAddr)
				return reusedSess, reusedCtx, true, nil
			}
		}
	}
	dialFn := a.clientDialFn
	if dialFn == nil {
		dialFn = defaultStartTunnelClient
	}
	a.clientMu.Unlock()

	enriched := a.enrichProfileRelaysFromPool(profile)
	if enriched.TunnelServer == "" && len(enriched.RelayServers) == 0 || enriched.TunnelToken == "" {
		return nil, nil, false, errors.New("请先完善中转服务器地址和房间密钥，或使用配对码绑定")
	}

	stateDir := a.resolveClientStateDir()
	a.reconcilePunchStrengthFromHostStore(stateDir, &enriched)
	newCtx, newCancel := context.WithCancel(context.Background())
	dialCfg := buildClientTunnelConfig(enriched, stateDir, "", "", "127.0.0.1:0")
	dialCfg.DirectHintAddrs = a.cachedDirectHintsForProfile(profileID)
	dialCfg.MeteredNetwork = a.IsEffectiveMeteredNetwork()
	a.attachPunchStrengthSyncCallback(&dialCfg, profileID)
	dialCfg.ForwardHub = fwdHub
	dialCfg.DeferForwardHubAttach = true
	dialCfg.FileHub = fileHub
	dialCfg.DeferFileHubAttach = true

	started, dialErr := dialFn(newCtx, dialCfg)
	if dialErr != nil {
		newCancel()
		return nil, nil, false, dialErr
	}

	monCtx, monCancel := context.WithCancel(context.Background())
	newSlot := &sharedTunnelSlot{
		profileID:     profileID,
		profile:       enriched,
		sess:          started,
		tunnelCtx:     newCtx,
		tunnelCancel:  newCancel,
		monitorCancel: monCancel,
		holders:       holder,
	}

	var replaced *sharedTunnelSlot
	a.clientMu.Lock()
	a.ensureSharedTunnelsLocked()
	if prev := a.sharedTunnels[profileID]; prev != nil && !prev.closed {
		// If another foreground holder attached concurrently while we were dialing, carry its bit
		// over only if its session is already dead; otherwise keep the live previous tunnel to avoid
		// breaking an in-progress sibling business.
		if prev.holders != 0 && prev.sess != nil && prev.sess.Status().Connected && isTunnelProfileReusableMatch(prev.profile, enriched) {
			prev.holders |= holder
			prev.profile = enriched
			keepSess := prev.sess
			keepCtx := prev.tunnelCtx
			a.clientMu.Unlock()

			monCancel()
			newCancel()
			_ = started.Close()
			keepSess.SetIdleStandby(false)
			if fwdHub != nil {
				keepSess.SetForwardHub(fwdHub)
			}
			if fileHub != nil {
				keepSess.SetFileHub(fileHub)
			}
			a.resetPrewarmBackoff(profileID)
			return keepSess, keepCtx, true, nil
		}
		prev.closed = true
		replaced = prev
	}
	a.sharedTunnels[profileID] = newSlot
	a.clientMu.Unlock()

	if replaced != nil {
		a.closeSharedSlotDetached(replaced)
	}
	if profiles, pErr := loadRemoteProfilesFromPath(a.clientProfilesFilePath()); pErr == nil {
		for _, p := range profiles {
			if p.ID == profileID && p.TransportMode == TransportP2PFirst && p.PunchStrengthUpdatedAtMs > dialCfg.PunchStrengthUpdatedAtMs {
				started.SetPunchStrengthWithTimestamp(p.PunchStrength, p.PunchStrengthUpdatedAtMs)
				go started.SyncPunchStrengthToPeer()
				break
			}
		}
	}
	a.resetPrewarmBackoff(profileID)
	go a.monitorSharedTunnel(monCtx, newSlot)
	return started, newCtx, false, nil
}

// adoptSessionIntoSharedPool installs a newly rebuilt ClientSession (from route switch or
// recovery) into the profile's shared tunnel slot and seamlessly migrates any sibling file
// or standalone port-forward hubs onto it. When the replaced slot owned oldSess, its
// tunnelCancel is returned so the caller can cancel it when closing oldSess.
func (a *App) adoptSessionIntoSharedPool(
	profile RemoteHostProfile,
	oldSess *tunnel.ClientSession,
	sess *tunnel.ClientSession,
	tCtx context.Context,
	tCancel context.CancelFunc,
	holder sharedTunnelHolder,
) context.CancelFunc {
	if a == nil || sess == nil || strings.TrimSpace(profile.ID) == "" {
		return nil
	}
	profileID := strings.TrimSpace(profile.ID)
	monCtx, monCancel := context.WithCancel(context.Background())

	var (
		oldSlot      *sharedTunnelSlot
		migratePF    *standalonePortForwardSession
		migrateFile  *standaloneFileSession
		migrateQuick *quickSendFileSession
		fileDispName string
	)
	a.clientMu.Lock()
	a.ensureSharedTunnelsLocked()
	var mergedHolders sharedTunnelHolder = holder
	if prev := a.sharedTunnels[profileID]; prev != nil && !prev.closed {
		mergedHolders |= prev.holders
		prev.closed = true
		oldSlot = prev
	}
	newSlot := &sharedTunnelSlot{
		profileID:     profileID,
		profile:       profile,
		sess:          sess,
		tunnelCtx:     tCtx,
		tunnelCancel:  tCancel,
		monitorCancel: monCancel,
		holders:       mergedHolders,
	}
	a.sharedTunnels[profileID] = newSlot

	if spf := a.standalonePortForwards[profileID]; spf != nil && !spf.closed {
		spf.sess = sess
		spf.tunnelCtx = tCtx
		spf.tunnelCancel = nil
		spf.profile = profile
		spf.connecting = false
		spf.hostUpdating = false
		spf.lastError = ""
		migratePF = spf
	}
	if a.standaloneFile != nil && !a.standaloneFile.closed && a.standaloneFile.profile.ID == profileID {
		a.standaloneFile.sess = sess
		a.standaloneFile.tunnelCtx = tCtx
		a.standaloneFile.tunnelCancel = nil
		a.standaloneFile.profile = profile
		migrateFile = a.standaloneFile
		fileDispName = formatProfileDisplayName(profile)
	}
	if qs := a.quickSendSessions[profileID]; qs != nil && !qs.closed {
		qs.sess = sess
		qs.tunnelCtx = tCtx
		qs.profile = profile
		if migrateFile == nil {
			migrateQuick = qs
			fileDispName = formatProfileDisplayName(profile)
		}
	}
	a.clientMu.Unlock()

	if migratePF != nil && migratePF.fwdHub != nil {
		sess.SetForwardHub(migratePF.fwdHub)
		migratePF.fwdHub.AttachSession(sess)
	}
	if migrateFile != nil && migrateFile.fileHub != nil {
		sess.SetFileHub(migrateFile.fileHub)
		migrateFile.fileHub.AttachConn(sess.QUICConn(), "file:"+profileID, fileDispName)
	} else if migrateQuick != nil && migrateQuick.fileHub != nil {
		sess.SetFileHub(migrateQuick.fileHub)
		migrateQuick.fileHub.AttachConn(sess.QUICConn(), "quick:"+profileID, fileDispName)
	}

	var oldSessCancel context.CancelFunc
	if oldSlot != nil {
		if oldSlot.monitorCancel != nil {
			oldSlot.monitorCancel()
		}
		if oldSlot.sess == oldSess {
			oldSessCancel = oldSlot.tunnelCancel
		} else {
			if oldSlot.tunnelCancel != nil {
				oldSlot.tunnelCancel()
			}
			if oldSlot.sess != nil {
				_ = oldSlot.sess.Close()
			}
		}
	}
	go a.monitorSharedTunnel(monCtx, newSlot)
	return oldSessCancel
}

// releaseSharedTunnelHolder releases one business holder from profileID's shared tunnel.
// When no active business holders remain, a healthy P2P-first tunnel is retained in low-frequency
// IdleStandby mode until the remote device goes offline or forceClose is requested.
func (a *App) releaseSharedTunnelHolder(profileID string, sess *tunnel.ClientSession, holder sharedTunnelHolder, forceClose bool) {
	if a == nil {
		if sess != nil {
			_ = sess.Close()
		}
		return
	}
	profileID = strings.TrimSpace(profileID)
	if holder == holderDesktop && sess != nil {
		// Always close remote-desktop/DirectStream control proxies immediately so the host
		// stops screen capture/encoding and exits ctrlSessions without tearing down the QUIC tunnel.
		sess.CloseControlStreams()
	}

	var (
		closeOrphan *tunnel.ClientSession
		closeSlot   *sharedTunnelSlot
		enterIdle   *tunnel.ClientSession
		logRoute    string
	)
	a.clientMu.Lock()
	slot := a.sharedTunnels[profileID]
	if slot == nil || slot.closed {
		closeOrphan = sess
	} else if sess != nil && slot.sess != sess {
		// Superseded session; clear only the orphan without disturbing the live replacement slot.
		closeOrphan = sess
	} else {
		slot.holders &^= holder
		if !forceClose && !a.quitting.Load() {
			if slot.holders != 0 {
				// Sibling business (file / port forward / desktop) still actively owns this tunnel.
			} else if a.canKeepTunnelAsStandbyLocked(profileID, slot.profile, slot.sess) {
				enterIdle = slot.sess
				if enterIdle != nil {
					logRoute = enterIdle.Status().ActiveRoute
				}
			} else {
				delete(a.sharedTunnels, profileID)
				slot.closed = true
				closeSlot = slot
			}
		} else {
			if slot.holders == 0 || forceClose {
				delete(a.sharedTunnels, profileID)
				slot.closed = true
				closeSlot = slot
			}
		}
	}
	a.clientMu.Unlock()

	if closeOrphan != nil {
		_ = closeOrphan.Close()
	}
	if closeSlot != nil {
		a.closeSharedSlotDetached(closeSlot)
	}
	if enterIdle != nil {
		enterIdle.SetIdleStandby(true)
		log.Printf("[tunnel-pool] 💤 远控/业务已退出，保留共享长连接进入低频待命态: profile=%s route=%s", profileID, logRoute)
	}
}

// CloseSharedTunnelForProfile forcefully closes and removes any shared/standby tunnel for profileID.
func (a *App) CloseSharedTunnelForProfile(profileID string) {
	if a == nil {
		return
	}
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return
	}
	a.cancelInFlightPrewarm(profileID, 150*time.Millisecond)
	var toClose *sharedTunnelSlot
	a.clientMu.Lock()
	if slot := a.sharedTunnels[profileID]; slot != nil {
		delete(a.sharedTunnels, profileID)
		if !slot.closed {
			slot.closed = true
			toClose = slot
		}
	}
	a.clientMu.Unlock()
	if toClose != nil {
		a.closeSharedSlotDetached(toClose)
	}
}

// CloseAllSharedTunnels stops the idle pre-warm scheduler and tears down all shared/standby tunnels.
func (a *App) CloseAllSharedTunnels() {
	if a == nil {
		return
	}
	a.StopIdleTunnelPrewarm()
	var toClose []*sharedTunnelSlot
	a.clientMu.Lock()
	for id, slot := range a.sharedTunnels {
		delete(a.sharedTunnels, id)
		if slot != nil && !slot.closed {
			slot.closed = true
			toClose = append(toClose, slot)
		}
	}
	a.clientMu.Unlock()
	for _, slot := range toClose {
		a.closeSharedSlotDetached(slot)
	}
}

func (a *App) monitorSharedTunnel(ctx context.Context, slot *sharedTunnelSlot) {
	if a == nil || slot == nil {
		return
	}
	ticker := time.NewTicker(2500 * time.Millisecond)
	defer ticker.Stop()

	var (
		lastUpgradeAttempt time.Time
		lastEmittedRttMs   int64
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		a.clientMu.Lock()
		if slot.closed || a.sharedTunnels[slot.profileID] != slot {
			a.clientMu.Unlock()
			return
		}
		sess := slot.sess
		holders := slot.holders
		profile := slot.profile
		a.clientMu.Unlock()

		if sess == nil {
			continue
		}
		st := sess.Status()

		// 1. Permission revoked on host: tear down standby/shared tunnel immediately.
		if strings.EqualFold(st.SessionEndedReason, tunnel.SessionEndedReasonControlDenied) ||
			a.isProfileControlDenied(slot.profileID) {
			if holders == 0 {
				a.CloseSharedTunnelForProfile(slot.profileID)
				a.recordPrewarmFailure(slot.profileID)
				return
			}
			continue
		}
		if strings.EqualFold(st.SessionEndedReason, tunnel.SessionEndedReasonIdleAccessDenied) && holders == 0 {
			a.CloseSharedTunnelForProfile(slot.profileID)
			a.recordPrewarmFailure(slot.profileID)
			return
		}

		if st.Connected && holders == 0 {
			curRtt := int64(extractSessionLiveRttMs(st) + 0.5)
			if curRtt > 0 && lastEmittedRttMs == 0 && a.ctx != nil {
				lastEmittedRttMs = curRtt
				if snap, err := a.GetRemoteClientSnapshot(); err == nil {
					wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
				}
			}
		}

		// 2. Peer went offline (e.g. mobile screen off / idle timeout): clean up pure standby slot.
		if !st.Connected {
			if holders == 0 {
				var deadSlot *sharedTunnelSlot
				a.clientMu.Lock()
				if !slot.closed && a.sharedTunnels[slot.profileID] == slot && slot.holders == 0 {
					delete(a.sharedTunnels, slot.profileID)
					slot.closed = true
					deadSlot = slot
				}
				a.clientMu.Unlock()
				if deadSlot != nil {
					a.closeSharedSlotDetached(deadSlot)
					log.Printf("[tunnel-pool] 📴 闲时待命长连接已随对端离线断开: profile=%s", slot.profileID)
					if a.ctx != nil {
						if snap, err := a.GetRemoteClientSnapshot(); err == nil {
							wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
						}
					}
					return
				}
			}
			continue
		}

		// 3. When no desktop session monitor owns route switching, automatically upgrade a Relay
		// shared tunnel (pure standby, standalone file, or standalone port forward) to P2P as soon
		// as aggressiveUpgradeLoop succeeds.
		if (holders&holderDesktop) == 0 &&
			profile.TransportMode == TransportP2PFirst &&
			isRelayRouteKind(st.ActiveRoute) &&
			st.SuggestSwitch &&
			st.RecommendedRoute != "" &&
			!isRelayRouteKind(st.RecommendedRoute) &&
			time.Since(lastUpgradeAttempt) >= 15*time.Second &&
			slot.upgrading.CompareAndSwap(false, true) {
			lastUpgradeAttempt = time.Now()
			recRoute := st.RecommendedRoute
			recAddr := st.RecommendedAddr
			go func() {
				defer slot.upgrading.Store(false)
				a.upgradeSharedTunnelToP2P(slot, recRoute, recAddr)
			}()
		}
	}
}

func (a *App) upgradeSharedTunnelToP2P(slot *sharedTunnelSlot, recRoute, recAddr string) {
	if a == nil || slot == nil {
		return
	}
	a.clientMu.Lock()
	if slot.closed || a.sharedTunnels[slot.profileID] != slot || (slot.holders&holderDesktop) != 0 {
		a.clientMu.Unlock()
		return
	}
	profile := slot.profile
	oldSess := slot.sess
	oldCancel := slot.tunnelCancel
	isStandbyOnly := slot.holders == 0
	dialFn := a.clientDialFn
	if dialFn == nil {
		dialFn = defaultStartTunnelClient
	}
	var pfHub *tunnel.PortForwardHub
	if spf := a.standalonePortForwards[slot.profileID]; spf != nil && !spf.closed {
		pfHub = spf.fwdHub
	}
	var fileHub *tunnel.FileHub
	if a.standaloneFile != nil && !a.standaloneFile.closed && a.standaloneFile.profile.ID == slot.profileID {
		fileHub = a.standaloneFile.fileHub
	} else if qs := a.quickSendSessions[slot.profileID]; qs != nil && !qs.closed {
		fileHub = qs.fileHub
	}
	a.clientMu.Unlock()

	enriched := a.enrichProfileRelaysFromPool(profile)
	stateDir := a.resolveClientStateDir()
	a.reconcilePunchStrengthFromHostStore(stateDir, &enriched)
	nextCtx, nextCancel := context.WithCancel(context.Background())
	dialCfg := buildClientTunnelConfig(enriched, stateDir, recRoute, recAddr, "127.0.0.1:0")
	dialCfg.DirectHintAddrs = a.cachedDirectHintsForProfile(slot.profileID)
	dialCfg.IdleStandby = isStandbyOnly
	dialCfg.MeteredNetwork = a.IsEffectiveMeteredNetwork()
	a.attachPunchStrengthSyncCallback(&dialCfg, slot.profileID)
	dialCfg.ForwardHub = pfHub
	dialCfg.DeferForwardHubAttach = true
	dialCfg.FileHub = fileHub
	dialCfg.DeferFileHubAttach = true

	nextSess, err := dialFn(nextCtx, dialCfg)
	if err != nil {
		nextCancel()
		return
	}

	var (
		migratePF    *standalonePortForwardSession
		migrateFile  *standaloneFileSession
		migrateQuick *quickSendFileSession
		fileDispName string
	)
	a.clientMu.Lock()
	if slot.closed || a.sharedTunnels[slot.profileID] != slot || (slot.holders&holderDesktop) != 0 {
		a.clientMu.Unlock()
		nextCancel()
		_ = nextSess.Close()
		return
	}
	slot.sess = nextSess
	slot.tunnelCtx = nextCtx
	slot.tunnelCancel = nextCancel
	slot.profile = enriched
	idleNow := slot.holders == 0
	if spf := a.standalonePortForwards[slot.profileID]; spf != nil && !spf.closed {
		spf.sess = nextSess
		spf.tunnelCtx = nextCtx
		spf.tunnelCancel = nil
		spf.connecting = false
		spf.lastError = ""
		migratePF = spf
	}
	if a.standaloneFile != nil && !a.standaloneFile.closed && a.standaloneFile.profile.ID == slot.profileID {
		a.standaloneFile.sess = nextSess
		a.standaloneFile.tunnelCtx = nextCtx
		a.standaloneFile.tunnelCancel = nil
		migrateFile = a.standaloneFile
		fileDispName = formatProfileDisplayName(enriched)
	}
	if qs := a.quickSendSessions[slot.profileID]; qs != nil && !qs.closed {
		qs.sess = nextSess
		qs.tunnelCtx = nextCtx
		if migrateFile == nil {
			migrateQuick = qs
			fileDispName = formatProfileDisplayName(enriched)
		}
	}
	a.clientMu.Unlock()

	nextSess.SetIdleStandby(idleNow)
	if migratePF != nil && migratePF.fwdHub != nil {
		nextSess.SetForwardHub(migratePF.fwdHub)
		migratePF.fwdHub.AttachSession(nextSess)
	}
	if migrateFile != nil && migrateFile.fileHub != nil {
		nextSess.SetFileHub(migrateFile.fileHub)
		migrateFile.fileHub.AttachConn(nextSess.QUICConn(), "file:"+slot.profileID, fileDispName)
	} else if migrateQuick != nil && migrateQuick.fileHub != nil {
		nextSess.SetFileHub(migrateQuick.fileHub)
		migrateQuick.fileHub.AttachConn(nextSess.QUICConn(), "quick:"+slot.profileID, fileDispName)
	}
	if oldCancel != nil {
		oldCancel()
	}
	if oldSess != nil {
		_ = oldSess.Close()
	}
	st := nextSess.Status()
	log.Printf("[tunnel-pool] 🚀 后台共享长连接已自动从 Relay 升级为 P2P: profile=%s route=%s addr=%s",
		slot.profileID, st.ActiveRoute, st.ActiveAddr)
	if a.ctx != nil {
		if snap, sErr := a.GetRemoteClientSnapshot(); sErr == nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}
}

// StartIdleTunnelPrewarm starts the single-worker serial background pre-warm loop.
// Calling it multiple times is idempotent.
func (a *App) StartIdleTunnelPrewarm(parentCtx context.Context) {
	if a == nil {
		return
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	a.prewarmMu.Lock()
	if a.prewarmRunning {
		a.prewarmMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parentCtx)
	a.prewarmRunning = true
	a.prewarmCtx = ctx
	a.prewarmCancel = cancel
	a.prewarmWakeCh = make(chan struct{}, 1)
	if a.prewarmQueued == nil {
		a.prewarmQueued = make(map[string]bool)
	}
	if a.prewarmStates == nil {
		a.prewarmStates = make(map[string]*idlePrewarmState)
	}
	a.prewarmMu.Unlock()

	go a.idlePrewarmLoop(ctx)
}

// StopIdleTunnelPrewarm stops the background pre-warm scheduler and any in-flight pre-warm dial.
func (a *App) StopIdleTunnelPrewarm() {
	if a == nil {
		return
	}
	a.prewarmMu.Lock()
	cancel := a.prewarmCancel
	inStop := a.prewarmInFlightStop
	a.prewarmRunning = false
	a.prewarmCancel = nil
	a.prewarmCtx = nil
	a.prewarmQueueOrder = nil
	a.prewarmQueued = nil
	a.prewarmMu.Unlock()
	if inStop != nil {
		inStop()
	}
	if cancel != nil {
		cancel()
	}
}

func (a *App) wakePrewarmWorker() {
	a.prewarmMu.Lock()
	ch := a.prewarmWakeCh
	running := a.prewarmRunning
	a.prewarmMu.Unlock()
	if running && ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (a *App) resetPrewarmBackoff(profileID string) {
	profileID = strings.TrimSpace(profileID)
	if a == nil || profileID == "" {
		return
	}
	a.prewarmMu.Lock()
	if a.prewarmStates != nil {
		if st, ok := a.prewarmStates[profileID]; ok && st != nil {
			st.failCount = 0
			st.nextRetryAt = time.Time{}
		}
	}
	a.prewarmMu.Unlock()
}

func (a *App) recordPrewarmFailure(profileID string) {
	profileID = strings.TrimSpace(profileID)
	if a == nil || profileID == "" {
		return
	}
	now := time.Now()
	a.prewarmMu.Lock()
	if a.prewarmStates == nil {
		a.prewarmStates = make(map[string]*idlePrewarmState)
	}
	st := a.prewarmStates[profileID]
	if st == nil {
		st = &idlePrewarmState{}
		a.prewarmStates[profileID] = st
	}
	st.failCount++
	st.nextRetryAt = now.Add(prewarmBackoffDuration(st.failCount))
	a.prewarmMu.Unlock()
}

func (a *App) cancelInFlightPrewarm(profileID string, wait time.Duration) {
	profileID = strings.TrimSpace(profileID)
	if a == nil || profileID == "" {
		return
	}
	a.prewarmMu.Lock()
	if a.prewarmInFlightID != profileID {
		a.prewarmMu.Unlock()
		return
	}
	stopFn := a.prewarmInFlightStop
	doneCh := a.prewarmInFlightDone
	a.prewarmMu.Unlock()

	if stopFn != nil {
		stopFn()
	}
	if doneCh != nil && wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-doneCh:
		case <-t.C:
		}
	}
}

// onHostStatusesProbedForPrewarm updates per-profile pre-warm state after ProbeRemoteHosts
// and enqueues eligible online P2P-first devices into the serial pre-warm queue.
func (a *App) onHostStatusesProbedForPrewarm(profiles []RemoteHostProfile, statuses map[string]RemoteHostLiveStatus) {
	if a == nil || a.quitting.Load() {
		return
	}

	// Clean up pure standby tunnels whose peer became ControlDenied or switched away from P2PFirst.
	for _, p := range profiles {
		st := statuses[p.ID]
		if st.ControlDenied || p.TransportMode != TransportP2PFirst {
			a.clientMu.Lock()
			slot := a.sharedTunnels[p.ID]
			shouldDrop := slot != nil && !slot.closed && slot.holders == 0
			a.clientMu.Unlock()
			if shouldDrop {
				a.CloseSharedTunnelForProfile(p.ID)
			}
		}
	}

	a.prewarmMu.Lock()
	if !a.prewarmRunning {
		a.prewarmMu.Unlock()
		return
	}
	if a.prewarmStates == nil {
		a.prewarmStates = make(map[string]*idlePrewarmState)
	}
	if a.prewarmQueued == nil {
		a.prewarmQueued = make(map[string]bool)
	}
	now := time.Now()
	// Prioritize recently updated/used profiles first.
	ordered := append([]RemoteHostProfile(nil), profiles...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].UpdatedAtMs != ordered[j].UpdatedAtMs {
			return ordered[i].UpdatedAtMs > ordered[j].UpdatedAtMs
		}
		return ordered[i].ID < ordered[j].ID
	})

	enqueuedAny := false
	for _, p := range ordered {
		st, ok := statuses[p.ID]
		pst := a.prewarmStates[p.ID]
		if pst == nil {
			pst = &idlePrewarmState{}
			a.prewarmStates[p.ID] = pst
		}
		wasOnline := pst.lastOnline
		isOnline := ok && st.Online
		pst.lastOnline = isOnline

		if !isOnline {
			// Device went offline (e.g. phone screen turned off): clear failure backoff so when
			// it comes back online later we can pre-warm immediately.
			pst.failCount = 0
			pst.nextRetryAt = time.Time{}
			continue
		}
		if !wasOnline {
			pst.failCount = 0
			pst.nextRetryAt = time.Time{}
		}
		if !isProfileEligibleForIdlePrewarmBasic(p, st) {
			continue
		}
		if !pst.nextRetryAt.IsZero() && now.Before(pst.nextRetryAt) {
			continue
		}
		if !a.prewarmQueued[p.ID] {
			a.prewarmQueued[p.ID] = true
			a.prewarmQueueOrder = append(a.prewarmQueueOrder, p.ID)
			enqueuedAny = true
		}
	}
	a.prewarmMu.Unlock()

	if enqueuedAny {
		a.wakePrewarmWorker()
	}
}

func isProfileEligibleForIdlePrewarmBasic(p RemoteHostProfile, st RemoteHostLiveStatus) bool {
	if p.TransportMode != TransportP2PFirst {
		return false
	}
	if tunnel.NormalizeIdlePrewarmMode(p.IdlePrewarmMode) == tunnel.IdlePrewarmOff {
		return false
	}
	if strings.TrimSpace(p.TunnelToken) == "" {
		return false
	}
	if strings.TrimSpace(p.TunnelServer) == "" && len(p.RelayServers) == 0 {
		return false
	}
	if !st.Online || st.ControlDenied {
		return false
	}
	return true
}

func (a *App) idlePrewarmLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		if a.quitting.Load() || ctx.Err() != nil {
			return
		}
		profileID, ok := a.popNextPrewarmCandidate()
		if ok {
			a.runOneSerialPrewarm(ctx, profileID)
			// Brief breather between devices so NAT mapping tables stay calm.
			pause := time.NewTimer(500 * time.Millisecond)
			select {
			case <-ctx.Done():
				pause.Stop()
				return
			case <-pause.C:
			}
			continue
		}

		a.prewarmMu.Lock()
		wakeCh := a.prewarmWakeCh
		a.prewarmMu.Unlock()

		select {
		case <-ctx.Done():
			return
		case <-wakeCh:
		case <-ticker.C:
			a.refreshAndEnqueueIdlePrewarm(ctx)
		}
	}
}

func (a *App) popNextPrewarmCandidate() (string, bool) {
	a.prewarmMu.Lock()
	defer a.prewarmMu.Unlock()
	for len(a.prewarmQueueOrder) > 0 {
		id := a.prewarmQueueOrder[0]
		a.prewarmQueueOrder = a.prewarmQueueOrder[1:]
		delete(a.prewarmQueued, id)
		if id != "" {
			return id, true
		}
	}
	return "", false
}

func (a *App) refreshAndEnqueueIdlePrewarm(ctx context.Context) {
	if a == nil || a.quitting.Load() || ctx.Err() != nil {
		return
	}
	profilesPath := a.clientProfilesFilePath()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil || len(profiles) == 0 {
		return
	}

	needProbe := false
	for _, p := range profiles {
		if p.TransportMode == TransportP2PFirst &&
			strings.TrimSpace(p.TunnelToken) != "" &&
			(strings.TrimSpace(p.TunnelServer) != "" || len(p.RelayServers) > 0) &&
			a.getHealthySharedSession(p.ID) == nil {
			needProbe = true
			break
		}
	}
	if !needProbe {
		return
	}

	a.hostStateMu.Lock()
	lastProbe := a.hostProbeAt
	statusesCopy := cloneHostStatusesMap(a.hostStatuses)
	a.hostStateMu.Unlock()

	// When the desktop window is minimized to tray and frontend JS isn't polling, perform a
	// lightweight periodic status probe so newly awakened devices (e.g. phone screen on) are
	// discovered and pre-warmed automatically.
	if lastProbe.IsZero() || time.Since(lastProbe) >= 25*time.Second {
		_, _ = a.ProbeRemoteHosts()
		return
	}
	a.onHostStatusesProbedForPrewarm(profiles, statusesCopy)
}

func (a *App) runOneSerialPrewarm(parentCtx context.Context, profileID string) {
	if a == nil || a.quitting.Load() || parentCtx.Err() != nil || strings.TrimSpace(profileID) == "" {
		return
	}
	if a.getHealthySharedSession(profileID) != nil {
		return
	}

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		return
	}
	var target *RemoteHostProfile
	for i := range profiles {
		if profiles[i].ID == profileID {
			cp := normalizeRemoteProfile(profiles[i])
			target = &cp
			break
		}
	}
	if target == nil {
		return
	}

	a.hostStateMu.Lock()
	st := a.hostStatuses[profileID]
	a.hostStateMu.Unlock()
	if !isProfileEligibleForIdlePrewarmBasic(*target, st) {
		return
	}

	a.prewarmMu.Lock()
	if pst := a.prewarmStates[profileID]; pst != nil && !pst.nextRetryAt.IsZero() && time.Now().Before(pst.nextRetryAt) {
		a.prewarmMu.Unlock()
		return
	}
	dialCtx, dialCancel := context.WithCancel(parentCtx)
	doneCh := make(chan struct{})
	a.prewarmInFlightID = profileID
	a.prewarmInFlightStop = dialCancel
	a.prewarmInFlightDone = doneCh
	a.prewarmMu.Unlock()

	defer func() {
		a.prewarmMu.Lock()
		if a.prewarmInFlightID == profileID && a.prewarmInFlightDone == doneCh {
			a.prewarmInFlightID = ""
			a.prewarmInFlightStop = nil
			a.prewarmInFlightDone = nil
		}
		a.prewarmMu.Unlock()
		close(doneCh)
	}()

	enriched := a.enrichProfileRelaysFromPool(*target)
	a.clientMu.Lock()
	dialFn := a.clientDialFn
	if dialFn == nil {
		dialFn = defaultStartTunnelClient
	}
	a.clientMu.Unlock()

	a.reconcilePunchStrengthFromHostStore(stateDir, &enriched)
	dialCfg := buildClientTunnelConfig(enriched, stateDir, "", "", "127.0.0.1:0")
	dialCfg.DirectHintAddrs = a.cachedDirectHintsForProfile(profileID)
	dialCfg.IdleStandby = true
	dialCfg.MeteredNetwork = a.IsEffectiveMeteredNetwork()
	a.attachPunchStrengthSyncCallback(&dialCfg, profileID)
	dialCfg.DeferForwardHubAttach = true
	dialCfg.MaxTotalTimeout = 18 * time.Second

	log.Printf("[tunnel-pool] 🔥 后台串行预打洞建连开始: profile=%s name=%q mode=%s", profileID, enriched.Name, enriched.TransportMode)
	started, dialErr := dialFn(dialCtx, dialCfg)
	if dialErr != nil {
		wasCanceled := parentCtx.Err() != nil || dialCtx.Err() != nil
		dialCancel()
		if !wasCanceled {
			a.recordPrewarmFailure(profileID)
			log.Printf("[tunnel-pool] ⏳ 后台预打洞未连通（将按退避稍后重试）: profile=%s err=%v", profileID, dialErr)
		}
		return
	}

	// Ensure a foreground connect didn't race and establish a slot while we were dialing.
	monCtx, monCancel := context.WithCancel(context.Background())
	newSlot := &sharedTunnelSlot{
		profileID:     profileID,
		profile:       enriched,
		sess:          started,
		tunnelCtx:     dialCtx,
		tunnelCancel:  dialCancel,
		monitorCancel: monCancel,
		holders:       0,
	}

	installed := false
	a.clientMu.Lock()
	a.ensureSharedTunnelsLocked()
	prev := a.sharedTunnels[profileID]
	if prev == nil || prev.closed || prev.sess == nil || !prev.sess.Status().Connected {
		if prev != nil && !prev.closed {
			prev.closed = true
			go a.closeSharedSlotDetached(prev)
		}
		a.sharedTunnels[profileID] = newSlot
		installed = true
	}
	a.clientMu.Unlock()

	if !installed {
		monCancel()
		dialCancel()
		_ = started.Close()
		return
	}

	if profiles, pErr := loadRemoteProfilesFromPath(a.clientProfilesFilePath()); pErr == nil {
		for _, p := range profiles {
			if p.ID == profileID && p.TransportMode == TransportP2PFirst && p.PunchStrengthUpdatedAtMs > dialCfg.PunchStrengthUpdatedAtMs {
				started.SetPunchStrengthWithTimestamp(p.PunchStrength, p.PunchStrengthUpdatedAtMs)
				go started.SyncPunchStrengthToPeer()
				break
			}
		}
	}

	a.resetPrewarmBackoff(profileID)
	sessSt := started.Status()
	if sessSt.PeerFingerprint != "" && enriched.PeerCertFingerprint == "" {
		enriched.PeerCertFingerprint = tunnel.NormalizeFingerprint(sessSt.PeerFingerprint)
		a.persistUpdatedRemoteProfile(profilesPath, enriched)
	}
	log.Printf("[tunnel-pool] ✅ 后台预打洞长连接就绪 (低频待命): profile=%s route=%s addr=%s rtt=%.1fms",
		profileID, sessSt.ActiveRoute, sessSt.ActiveAddr, sessSt.RttMs)

	go a.monitorSharedTunnel(monCtx, newSlot)
	a.syncSessionWallpaperAsync(stateDir, enriched, started)
	if a.ctx != nil {
		if snap, sErr := a.GetRemoteClientSnapshot(); sErr == nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}
}
