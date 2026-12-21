//go:build android && cgo

package main

import (
	"context"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

type jniHandleLease struct {
	handle           int64
	slot             *jniSharedSlot
	ownsPortForwards bool
}

type jniSharedSlot struct {
	mu              sync.Mutex
	roomKey         string
	req             jniStartRequest
	sess            *tunnel.ClientSession
	sessCancel      context.CancelFunc
	monitorCancel   context.CancelFunc
	leases          map[int64]*jniHandleLease
	standbyEligible bool
	closed          bool
	upgrading       atomic.Bool
}

type jniReadyRoomInfo struct {
	Route       string  `json:"route,omitempty"`
	ModeLabel   string  `json:"modeLabel,omitempty"`
	IdleStandby bool    `json:"idleStandby,omitempty"`
	RttMs       float64 `json:"rttMs,omitempty"`
}

type pendingRoomPunchUpdate struct {
	strength    string
	updatedAtMs int64
}

var (
	sharedPoolMu     sync.Mutex
	sharedSlots      = make(map[string]*jniSharedSlot)
	handleLeases     = make(map[int64]*jniHandleLease)
	pendingRoomPunch = make(map[string]pendingRoomPunchUpdate)
)

func normalizeJNIMode(mode string) string {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == tunnel.ModeRelay || m == "relay_only" {
		return tunnel.ModeRelay
	}
	return tunnel.ModeP2P
}

func isCompatibleJNIStartReq(cached, target jniStartRequest) bool {
	if strings.TrimSpace(cached.Room) != strings.TrimSpace(target.Room) {
		return false
	}
	if strings.TrimSpace(cached.Token) != strings.TrimSpace(target.Token) {
		return false
	}
	if normalizeJNIMode(cached.Mode) != normalizeJNIMode(target.Mode) {
		return false
	}
	if strings.TrimSpace(cached.ServerHost) != strings.TrimSpace(target.ServerHost) {
		return false
	}
	cachedPort := cached.ServerPort
	if cachedPort <= 0 {
		cachedPort = 34880
	}
	targetPort := target.ServerPort
	if targetPort <= 0 {
		targetPort = 34880
	}
	if cachedPort != targetPort {
		return false
	}
	return true
}

func (s *jniSharedSlot) currentSession() *tunnel.ClientSession {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	sess := s.sess
	s.mu.Unlock()
	return sess
}

func (s *jniSharedSlot) closeDetached() {
	if s == nil {
		return
	}
	s.mu.Lock()
	monCancel := s.monitorCancel
	s.monitorCancel = nil
	sessCancel := s.sessCancel
	s.sessCancel = nil
	sess := s.sess
	s.sess = nil
	s.closed = true
	s.mu.Unlock()

	if monCancel != nil {
		monCancel()
	}
	if sessCancel != nil {
		sessCancel()
	}
	if sess != nil {
		_ = sess.Close()
	}
}

func lookupSessionByHandle(handle int64) *tunnel.ClientSession {
	if handle <= 0 {
		return nil
	}
	sharedPoolMu.Lock()
	lease := handleLeases[handle]
	var slot *jniSharedSlot
	if lease != nil {
		slot = lease.slot
	}
	sharedPoolMu.Unlock()
	if slot == nil {
		return nil
	}
	return slot.currentSession()
}

func findActiveSessionForRoom(room string) *tunnel.ClientSession {
	roomKey := strings.TrimSpace(room)
	if roomKey == "" {
		return nil
	}
	sharedPoolMu.Lock()
	slot := sharedSlots[roomKey]
	sharedPoolMu.Unlock()
	if slot == nil {
		return nil
	}
	sess := slot.currentSession()
	if sess == nil {
		return nil
	}
	st := sess.Status()
	if !st.Connected || st.HostUpdating || st.SessionEndedReason != "" {
		return nil
	}
	return sess
}

func tryReuseSharedSlot(req jniStartRequest) (int64, *tunnel.ClientSession, bool) {
	roomKey := strings.TrimSpace(req.Room)
	if roomKey == "" {
		return 0, nil, false
	}

	sharedPoolMu.Lock()
	slot := sharedSlots[roomKey]
	if slot == nil || slot.closed {
		sharedPoolMu.Unlock()
		return 0, nil, false
	}
	sess := slot.currentSession()
	if sess == nil || !isCompatibleJNIStartReq(slot.req, req) {
		sharedPoolMu.Unlock()
		return 0, nil, false
	}
	st := sess.Status()
	if !st.Connected || st.HostUpdating || st.SessionEndedReason != "" ||
		!matchesJNIReuseRoutePreference(req.PreferredRoute, req.PreferredAddr, st) {
		sharedPoolMu.Unlock()
		return 0, nil, false
	}
	if req.IdleStandby {
		sharedPoolMu.Unlock()
		return 0, sess, true
	}

	h := handleSeq.Add(1)
	lease := &jniHandleLease{
		handle:           h,
		slot:             slot,
		ownsPortForwards: len(req.PortForwards) > 0,
	}
	if slot.leases == nil {
		slot.leases = make(map[int64]*jniHandleLease)
	}
	slot.leases[h] = lease
	slot.req = req
	handleLeases[h] = lease
	sharedPoolMu.Unlock()

	sess.SetIdleStandby(false)
	if req.AutoSwitchRelay != nil {
		sess.SetAutoSwitchRelay(*req.AutoSwitchRelay)
	}
	if normalizeJNIMode(req.Mode) == tunnel.ModeP2P {
		reqStrength := strings.TrimSpace(req.PunchStrength)
		if reqStrength == "" && req.AggressivePunch != nil && !*req.AggressivePunch {
			reqStrength = tunnel.PunchStrengthNone
		}
		if reqStrength != "" && !strings.EqualFold(reqStrength, tunnel.PunchStrengthNone) {
			sess.SetPunchStrengthWithTimestamp(reqStrength, req.PunchStrengthUpdatedAtMs)
			go sess.SyncPunchStrengthToPeer()
		} else if req.AggressivePunch != nil {
			sess.SetAggressivePunch(*req.AggressivePunch)
		}
	} else {
		sess.SetAggressivePunch(false)
	}
	if len(req.PortForwards) > 0 {
		_, _ = sess.SetPortForwardRules(req.PortForwards)
	}
	log.Printf("[android-pool] ⚡ 复用共享长连接隧道: room=%s handle=%d route=%s addr=%s",
		roomKey, h, st.ActiveRoute, st.ActiveAddr)
	return h, sess, true
}

func registerNewSharedSlot(req jniStartRequest, sess *tunnel.ClientSession, sessCancel context.CancelFunc, standbyOnly bool) int64 {
	roomKey := strings.TrimSpace(req.Room)
	monCtx, monCancel := context.WithCancel(context.Background())
	slot := &jniSharedSlot{
		roomKey:         roomKey,
		req:             req,
		sess:            sess,
		sessCancel:      sessCancel,
		monitorCancel:   monCancel,
		leases:          make(map[int64]*jniHandleLease),
		standbyEligible: normalizeJNIMode(req.Mode) == tunnel.ModeP2P,
	}

	var h int64
	if !standbyOnly {
		h = handleSeq.Add(1)
		lease := &jniHandleLease{
			handle:           h,
			slot:             slot,
			ownsPortForwards: len(req.PortForwards) > 0,
		}
		slot.leases[h] = lease
	}

	var closeReplaced *jniSharedSlot
	sharedPoolMu.Lock()
	if h > 0 {
		handleLeases[h] = slot.leases[h]
	}
	if roomKey != "" {
		prev := sharedSlots[roomKey]
		if standbyOnly && prev != nil && !prev.closed {
			// A foreground session already established this room while standby dial was in flight.
			if prevSess := prev.currentSession(); prevSess != nil && prevSess.Status().Connected {
				sharedPoolMu.Unlock()
				slot.closeDetached()
				return 0
			}
		}
		if prev != nil && !prev.closed {
			if len(prev.leases) == 0 {
				prev.closed = true
				closeReplaced = prev
			}
			// If prev still has live leases (e.g. Make-Before-Break route switch), leave prev open
			// until its caller stops oldHandle, at which point releaseHandleLease closes prev.
		}
		sharedSlots[roomKey] = slot
	}
	var pendingPunch *pendingRoomPunchUpdate
	if roomKey != "" {
		if p, ok := pendingRoomPunch[roomKey]; ok {
			delete(pendingRoomPunch, roomKey)
			_, curTs := sess.PunchStrengthState()
			if p.updatedAtMs > curTs {
				pCopy := p
				pendingPunch = &pCopy
				slot.req.PunchStrength = p.strength
				slot.req.PunchStrengthUpdatedAtMs = p.updatedAtMs
			}
		}
	}
	sharedPoolMu.Unlock()

	if closeReplaced != nil {
		closeReplaced.closeDetached()
	}
	if pendingPunch != nil {
		sess.SetPunchStrengthWithTimestamp(pendingPunch.strength, pendingPunch.updatedAtMs)
		go sess.SyncPunchStrengthToPeer()
	}
	go monitorAndroidSharedSlot(monCtx, slot)
	return h
}

func updateLeasePortForwardsFlag(handle int64, active bool) {
	if handle <= 0 {
		return
	}
	sharedPoolMu.Lock()
	if lease := handleLeases[handle]; lease != nil {
		lease.ownsPortForwards = active
	}
	sharedPoolMu.Unlock()
}

func releaseHandleLease(handle int64) {
	if handle <= 0 {
		return
	}
	var (
		slot            *jniSharedSlot
		sess            *tunnel.ClientSession
		clearPF         bool
		closeCtrl       bool
		closeSlot       bool
		enterStandby    bool
		logRoom         string
		logRoute        string
	)
	sharedPoolMu.Lock()
	lease, ok := handleLeases[handle]
	if !ok || lease == nil {
		sharedPoolMu.Unlock()
		return
	}
	delete(handleLeases, handle)
	slot = lease.slot
	if slot != nil {
		delete(slot.leases, handle)
		sess = slot.currentSession()
		if lease.ownsPortForwards {
			otherPF := false
			for _, other := range slot.leases {
				if other != nil && other.ownsPortForwards {
					otherPF = true
					break
				}
			}
			clearPF = !otherPF
		}
		isCurrentSlot := slot.roomKey != "" && sharedSlots[slot.roomKey] == slot && !slot.closed
		if len(slot.leases) == 0 {
			closeCtrl = true
			if !isCurrentSlot {
				slot.closed = true
				closeSlot = true
			} else if slot.standbyEligible && sess != nil {
				st := sess.Status()
				if st.Connected && !st.HostUpdating && st.SessionEndedReason == "" {
					enterStandby = true
					logRoom = slot.roomKey
					logRoute = st.ActiveRoute
				} else {
					delete(sharedSlots, slot.roomKey)
					slot.closed = true
					closeSlot = true
				}
			} else {
				if isCurrentSlot {
					delete(sharedSlots, slot.roomKey)
				}
				slot.closed = true
				closeSlot = true
			}
		}
	}
	sharedPoolMu.Unlock()

	if clearPF && sess != nil {
		_, _ = sess.SetPortForwardRules(nil)
	}
	if closeCtrl && sess != nil {
		sess.CloseControlStreams()
	}
	if closeSlot && slot != nil {
		slot.closeDetached()
		return
	}
	if enterStandby && sess != nil {
		sess.SetIdleStandby(true)
		log.Printf("[android-pool] 💤 业务已断开，保留共享长连接进入低频待命态: room=%s route=%s", logRoom, logRoute)
	}
}

func closeStandbySlots() {
	var toClose []*jniSharedSlot
	sharedPoolMu.Lock()
	for room, slot := range sharedSlots {
		if slot == nil || slot.closed {
			delete(sharedSlots, room)
			continue
		}
		if len(slot.leases) == 0 {
			delete(sharedSlots, room)
			slot.closed = true
			toClose = append(toClose, slot)
		}
	}
	sharedPoolMu.Unlock()
	for _, slot := range toClose {
		slot.closeDetached()
	}
	if len(toClose) > 0 {
		log.Printf("[android-pool] 🌙 息屏/待机清理 %d 条闲时待命隧道", len(toClose))
	}
}

func closeSharedRoomIfStandby(room string) {
	roomKey := strings.TrimSpace(room)
	if roomKey == "" {
		return
	}
	var toClose *jniSharedSlot
	sharedPoolMu.Lock()
	if slot := sharedSlots[roomKey]; slot != nil && !slot.closed && len(slot.leases) == 0 {
		delete(sharedSlots, roomKey)
		slot.closed = true
		toClose = slot
	}
	sharedPoolMu.Unlock()
	if toClose != nil {
		toClose.closeDetached()
	}
}

func setSharedRoomPunchStrength(room, strength string, updatedAtMs int64) bool {
	roomKey := strings.TrimSpace(room)
	if roomKey == "" || updatedAtMs <= 0 {
		return false
	}
	sharedPoolMu.Lock()
	slot := sharedSlots[roomKey]
	var sess *tunnel.ClientSession
	if slot != nil && !slot.closed {
		sess = slot.currentSession()
		slot.req.PunchStrength = strength
		slot.req.PunchStrengthUpdatedAtMs = updatedAtMs
	}
	if sess == nil {
		// Buffer update so an in-flight dial applies and syncs it right after handshake completes.
		if prev, ok := pendingRoomPunch[roomKey]; !ok || updatedAtMs > prev.updatedAtMs {
			pendingRoomPunch[roomKey] = pendingRoomPunchUpdate{
				strength:    strength,
				updatedAtMs: updatedAtMs,
			}
		}
		sharedPoolMu.Unlock()
		return false
	}
	delete(pendingRoomPunch, roomKey)
	sharedPoolMu.Unlock()
	sess.SetPunchStrengthWithTimestamp(strength, updatedAtMs)
	go sess.SyncPunchStrengthToPeer()
	return true
}

func listReadySharedRooms() map[string]jniReadyRoomInfo {
	sharedPoolMu.Lock()
	slots := make([]*jniSharedSlot, 0, len(sharedSlots))
	for _, slot := range sharedSlots {
		if slot != nil && !slot.closed {
			slots = append(slots, slot)
		}
	}
	sharedPoolMu.Unlock()

	out := make(map[string]jniReadyRoomInfo, len(slots))
	for _, slot := range slots {
		sess := slot.currentSession()
		if sess == nil {
			continue
		}
		st := sess.Status()
		if !st.Connected || st.HostUpdating || st.SessionEndedReason != "" {
			continue
		}
		out[slot.roomKey] = jniReadyRoomInfo{
			Route:       st.ActiveRoute,
			ModeLabel:   st.ModeLabel,
			IdleStandby: st.IdleStandby,
			RttMs:       extractJNILiveRttMs(st),
		}
	}
	return out
}

func monitorAndroidSharedSlot(ctx context.Context, slot *jniSharedSlot) {
	if slot == nil {
		return
	}
	ticker := time.NewTicker(2500 * time.Millisecond)
	defer ticker.Stop()

	var lastUpgradeAttempt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		sharedPoolMu.Lock()
		isCurrent := !slot.closed && sharedSlots[slot.roomKey] == slot
		leaseCount := len(slot.leases)
		standbyEligible := slot.standbyEligible
		sharedPoolMu.Unlock()

		if !isCurrent {
			if leaseCount == 0 {
				slot.closeDetached()
				return
			}
			continue
		}

		sess := slot.currentSession()
		if sess == nil {
			continue
		}
		st := sess.Status()

		if strings.EqualFold(st.SessionEndedReason, tunnel.SessionEndedReasonControlDenied) ||
			strings.EqualFold(st.SessionEndedReason, tunnel.SessionEndedReasonIdleAccessDenied) {
			if leaseCount == 0 {
				closeSharedRoomIfStandby(slot.roomKey)
				return
			}
			continue
		}

		if !st.Connected {
			if leaseCount == 0 {
				closeSharedRoomIfStandby(slot.roomKey)
				log.Printf("[android-pool] 📴 闲时待命长连接已随对端离线断开: room=%s", slot.roomKey)
				return
			}
			continue
		}

		// Auto-upgrade pure-standby Relay tunnels to P2P once aggressiveUpgradeLoop succeeds.
		if leaseCount == 0 &&
			standbyEligible &&
			isJNIRelayRouteKind(st.ActiveRoute) &&
			st.SuggestSwitch &&
			st.RecommendedRoute != "" &&
			!isJNIRelayRouteKind(st.RecommendedRoute) &&
			time.Since(lastUpgradeAttempt) >= 15*time.Second &&
			slot.upgrading.CompareAndSwap(false, true) {
			lastUpgradeAttempt = time.Now()
			recRoute := st.RecommendedRoute
			recAddr := st.RecommendedAddr
			go func() {
				defer slot.upgrading.Store(false)
				upgradeAndroidStandbySlotToP2P(slot, recRoute, recAddr)
			}()
		}
	}
}

func upgradeAndroidStandbySlotToP2P(slot *jniSharedSlot, recRoute, recAddr string) {
	if slot == nil {
		return
	}
	sharedPoolMu.Lock()
	if slot.closed || sharedSlots[slot.roomKey] != slot || len(slot.leases) > 0 {
		sharedPoolMu.Unlock()
		return
	}
	req := slot.req
	sharedPoolMu.Unlock()

	srvAddr := ""
	if strings.TrimSpace(req.ServerHost) != "" {
		port := req.ServerPort
		if port <= 0 {
			port = 34880
		}
		srvAddr = tunnel.MergeJNIServerAddr(req.ServerHost, port)
	}
	timeout := time.Duration(req.PunchTimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2800 * time.Millisecond
	}

	nextCtx, nextCancel := context.WithCancel(context.Background())
	dialCtx, finishDialSlot, acquired := roomDialCoord.Acquire(req.Room, nextCtx, false)
	if !acquired {
		nextCancel()
		return
	}
	keepCtx := false
	defer func() {
		finishDialSlot(keepCtx)
		if !keepCtx {
			nextCancel()
		}
	}()

	nextSess, err := tunnel.StartClient(dialCtx, tunnel.ClientConfig{
		ServerAddr:              srvAddr,
		RelayServers:            req.RelayServers,
		Room:                    req.Room,
		Token:                   req.Token,
		ServerToken:             req.ServerToken,
		Mode:                    tunnel.ModeP2P,
		PreferredRoute:          recRoute,
		PreferredAddr:           recAddr,
		AllowRelayFallback:      false,
		DisableAutoRelaySwitch:  req.AutoSwitchRelay != nil && !*req.AutoSwitchRelay,
		AggressivePunch:          req.AggressivePunch != nil && *req.AggressivePunch,
		PunchStrength:            req.PunchStrength,
		PunchStrengthUpdatedAtMs: req.PunchStrengthUpdatedAtMs,
		IdlePrewarmMode:          req.IdlePrewarmMode,
		MeteredNetwork:           req.MeteredNetwork,
		IdleStandby:             true,
		DeferForwardHubAttach:   true,
		PunchTimeout:            timeout,
		MaxTotalTimeout:         12 * time.Second,
		IdentityDir:             req.IdentityDir,
		PeerFingerprint:         req.PeerFingerprint,
		DeviceName:              req.DeviceName,
		DeviceType:              req.DeviceType,
		OverlayHintIPs:          req.OverlayHintIPs,
		DisableOverlayDiscovery: req.DisableOverlayDiscovery,
	})
	if err != nil {
		return
	}
	finishDialSlot(true)
	if dialCtx.Err() != nil {
		_ = nextSess.Close()
		return
	}

	var oldSess *tunnel.ClientSession
	var oldCancel context.CancelFunc
	sharedPoolMu.Lock()
	if slot.closed || sharedSlots[slot.roomKey] != slot || len(slot.leases) > 0 {
		sharedPoolMu.Unlock()
		_ = nextSess.Close()
		return
	}
	slot.mu.Lock()
	oldSess = slot.sess
	oldCancel = slot.sessCancel
	slot.sess = nextSess
	slot.sessCancel = nextCancel
	slot.mu.Unlock()
	keepCtx = true
	sharedPoolMu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldSess != nil {
		_ = oldSess.Close()
	}
	st := nextSess.Status()
	log.Printf("[android-pool] 🚀 后台共享待命长连接已自动从 Relay 升级为 P2P: room=%s route=%s addr=%s",
		slot.roomKey, st.ActiveRoute, st.ActiveAddr)
}
