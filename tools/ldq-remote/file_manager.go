package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/quic-go/quic-go"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const remoteFilePipeTimeout = 15 * time.Second

type standaloneFileSession struct {
	profile      RemoteHostProfile
	sess         *tunnel.ClientSession
	tunnelCtx    context.Context
	tunnelCancel context.CancelFunc
	fileHub      *tunnel.FileHub
	closed       bool
}

type quickSendFileSession struct {
	mu          sync.Mutex
	profile     RemoteHostProfile
	sess        *tunnel.ClientSession
	tunnelCtx   context.Context
	fileHub     *tunnel.FileHub
	activeTasks map[string]bool
	starting    int
	holdingSlot bool
	closed      bool
}

type QuickSendResult struct {
	ProfileID  string                  `json:"profileId"`
	PeerID     string                  `json:"peerId"`
	DestDir    string                  `json:"destDir"`
	RouteLabel string                  `json:"routeLabel,omitempty"`
	Task       tunnel.FileTransferTask `json:"task"`
}

func formatProfileDisplayName(profile RemoteHostProfile) string {
	name := strings.TrimSpace(profile.Name)
	if name == "" {
		name = strings.TrimSpace(profile.TunnelRoom)
	}
	if name == "" {
		name = "被控设备"
	}
	return name
}

func resolveTargetDownloadsDir(roots tunnel.FileRootsResponse) string {
	for _, r := range roots.Roots {
		p := strings.TrimSpace(r.Path)
		if p == "" {
			continue
		}
		name := strings.TrimSpace(r.Name)
		kind := strings.TrimSpace(r.Kind)
		if name == "下载" || name == "下载目录" ||
			strings.EqualFold(name, "downloads") ||
			strings.EqualFold(name, "download") ||
			strings.EqualFold(kind, "downloads") {
			return p
		}
	}
	for _, r := range roots.Roots {
		p := strings.TrimSpace(r.Path)
		if p == "" {
			continue
		}
		trimmed := strings.TrimRight(p, "/\\")
		last := trimmed
		if idx := strings.LastIndexAny(trimmed, "/\\"); idx >= 0 {
			last = trimmed[idx+1:]
		}
		if strings.EqualFold(last, "downloads") || strings.EqualFold(last, "download") {
			return p
		}
	}
	if d := strings.TrimSpace(roots.DefaultDropDir); d != "" {
		return d
	}
	if h := strings.TrimSpace(roots.HomeDir); h != "" {
		return h
	}
	for _, r := range roots.Roots {
		if p := strings.TrimSpace(r.Path); p != "" {
			return p
		}
	}
	return ""
}

func quickSendRouteLabelFromStatus(st tunnel.TunnelStatus, mode string) string {
	if lbl := strings.TrimSpace(st.ModeLabel); lbl != "" {
		return lbl
	}
	switch {
	case strings.HasPrefix(strings.ToLower(strings.TrimSpace(st.ActiveRoute)), "lan"):
		return "LAN 直连"
	case strings.HasPrefix(strings.ToLower(strings.TrimSpace(st.ActiveRoute)), "overlay"):
		return "vLAN 直连"
	case mode == TransportRelayOnly || isRelayRouteKind(st.ActiveRoute):
		return "中继"
	default:
		return "P2P"
	}
}

func formatClientFilePeerSummary(peerID string, profile RemoteHostProfile, hub *tunnel.FileHub) tunnel.FilePeerSummary {
	name := strings.TrimSpace(profile.Name)
	if name == "" {
		name = profile.TunnelRoom
	}
	if name == "" {
		name = "被控设备"
	}
	fp := profile.PeerCertFingerprint
	return tunnel.FilePeerSummary{
		PeerID:           peerID,
		Mode:             "controlling",
		Name:             name,
		Fingerprint:      fp,
		ShortFingerprint: tunnel.ShortFingerprint(fp),
		DeviceType:       "pc",
		Unsupported:      hub.IsUnsupported(),
	}
}

type activeFilePeerEntry struct {
	hub  *tunnel.FileHub
	peer tunnel.FilePeerSummary
}

func (a *App) activeControllingFilePeers() []activeFilePeerEntry {
	if a == nil {
		return nil
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	sessions := a.orderedActiveSessionsLocked()
	var entries []activeFilePeerEntry
	for _, s := range sessions {
		if s == nil || s.closed || s.fileHub == nil || s.profile.TransportMode == TransportDirectTCP {
			continue
		}
		entries = append(entries, activeFilePeerEntry{
			hub:  s.fileHub,
			peer: formatClientFilePeerSummary("client:"+s.profile.ID, s.profile, s.fileHub),
		})
	}
	return entries
}

func (a *App) activeControllingFilePeer() (*tunnel.FileHub, tunnel.FilePeerSummary, bool) {
	if a == nil {
		return nil, tunnel.FilePeerSummary{}, false
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	active := a.primaryActiveSessionLocked()
	if active != nil && !active.closed && active.fileHub != nil && active.profile.TransportMode != TransportDirectTCP {
		return active.fileHub, formatClientFilePeerSummary("client:"+active.profile.ID, active.profile, active.fileHub), true
	}
	for _, s := range a.orderedActiveSessionsLocked() {
		if s != nil && !s.closed && s.fileHub != nil && s.profile.TransportMode != TransportDirectTCP {
			return s.fileHub, formatClientFilePeerSummary("client:"+s.profile.ID, s.profile, s.fileHub), true
		}
	}
	return nil, tunnel.FilePeerSummary{}, false
}

func (a *App) standaloneFilePeerLocked() (*tunnel.FileHub, tunnel.FilePeerSummary, bool) {
	if a == nil {
		return nil, tunnel.FilePeerSummary{}, false
	}
	sf := a.standaloneFile
	if sf == nil || sf.closed || sf.fileHub == nil || sf.profile.TransportMode == TransportDirectTCP {
		return nil, tunnel.FilePeerSummary{}, false
	}
	if sf.sess != nil && !sf.sess.Status().Connected {
		return nil, tunnel.FilePeerSummary{}, false
	}
	return sf.fileHub, formatClientFilePeerSummary("file:"+sf.profile.ID, sf.profile, sf.fileHub), true
}

func (a *App) standaloneFilePeer() (*tunnel.FileHub, tunnel.FilePeerSummary, bool) {
	if a == nil {
		return nil, tunnel.FilePeerSummary{}, false
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	return a.standaloneFilePeerLocked()
}

func (a *App) teardownStandaloneFileSession(sf *standaloneFileSession) {
	if sf == nil {
		return
	}
	a.clientMu.Lock()
	if sf.closed {
		a.clientMu.Unlock()
		return
	}
	sf.closed = true
	fileHub := sf.fileHub
	sf.fileHub = nil
	tunCancel := sf.tunnelCancel
	sf.tunnelCancel = nil
	sess := sf.sess
	sf.sess = nil
	profileID := sf.profile.ID
	a.clientMu.Unlock()

	if fileHub != nil {
		if sess != nil && sess.FileHub() == fileHub {
			sess.SetFileHub(nil)
		}
		fileHub.Close()
	}
	if tunCancel != nil {
		tunCancel()
	}
	if sess != nil {
		a.releaseSharedTunnelHolder(profileID, sess, holderFile, false)
	}
}

func (a *App) quicConnForFileHub(hub *tunnel.FileHub) *quic.Conn {
	if a == nil || hub == nil {
		return nil
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	for _, s := range a.activeClients {
		if s != nil && !s.closed && s.fileHub == hub && s.sess != nil {
			return s.sess.QUICConn()
		}
	}
	if a.standaloneFile != nil && !a.standaloneFile.closed && a.standaloneFile.fileHub == hub && a.standaloneFile.sess != nil {
		return a.standaloneFile.sess.QUICConn()
	}
	for _, qs := range a.quickSendSessions {
		if qs != nil && !qs.closed && qs.fileHub == hub && qs.sess != nil {
			return qs.sess.QUICConn()
		}
	}
	return nil
}

func (a *App) detachQuickSendSessionLocked(profileID string) *quickSendFileSession {
	if a == nil || a.quickSendSessions == nil {
		return nil
	}
	qs := a.quickSendSessions[strings.TrimSpace(profileID)]
	if qs != nil {
		delete(a.quickSendSessions, strings.TrimSpace(profileID))
	}
	return qs
}

func (a *App) teardownQuickSendSession(qs *quickSendFileSession) {
	if qs == nil {
		return
	}
	qs.mu.Lock()
	if qs.closed {
		qs.mu.Unlock()
		return
	}
	qs.closed = true
	fileHub := qs.fileHub
	qs.fileHub = nil
	sess := qs.sess
	qs.sess = nil
	holdingSlot := qs.holdingSlot
	qs.holdingSlot = false
	qs.activeTasks = nil
	profileID := qs.profile.ID
	qs.mu.Unlock()

	if fileHub != nil {
		if sess != nil && sess.FileHub() == fileHub {
			sess.SetFileHub(nil)
		}
		fileHub.Close()
	}
	if holdingSlot && sess != nil {
		a.releaseSharedTunnelHolder(profileID, sess, holderQuickSend, false)
	}
}

func (a *App) teardownAllQuickSendSessions() {
	if a == nil {
		return
	}
	a.clientMu.Lock()
	list := make([]*quickSendFileSession, 0, len(a.quickSendSessions))
	for id, qs := range a.quickSendSessions {
		delete(a.quickSendSessions, id)
		if qs != nil {
			list = append(list, qs)
		}
	}
	a.clientMu.Unlock()
	for _, qs := range list {
		a.teardownQuickSendSession(qs)
	}
}

func (a *App) quickSendHubsSnapshot() []*tunnel.FileHub {
	if a == nil {
		return nil
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	if len(a.quickSendSessions) == 0 {
		return nil
	}
	out := make([]*tunnel.FileHub, 0, len(a.quickSendSessions))
	for _, qs := range a.quickSendSessions {
		if qs != nil && !qs.closed && qs.fileHub != nil {
			out = append(out, qs.fileHub)
		}
	}
	return out
}

func (a *App) emitQuickSendEvent(payload map[string]any) {
	if a == nil || a.ctx == nil {
		return
	}
	wailsruntime.EventsEmit(a.ctx, "ldq:quick-send-event", payload)
}

func (a *App) maybeReleaseQuickSendHolder(profileID string, qs *quickSendFileSession) {
	if a == nil || qs == nil {
		return
	}
	qs.mu.Lock()
	shouldRelease := !qs.closed && qs.holdingSlot && qs.starting == 0 && len(qs.activeTasks) == 0
	var sess *tunnel.ClientSession
	if shouldRelease {
		qs.holdingSlot = false
		sess = qs.sess
	}
	qs.mu.Unlock()
	if shouldRelease && sess != nil {
		a.releaseSharedTunnelHolder(profileID, sess, holderQuickSend, false)
	}
}

func (a *App) activeControlledFilePeerForProfile(profileID string) (tunnel.FilePeerSummary, bool) {
	if a == nil {
		return tunnel.FilePeerSummary{}, false
	}
	id := strings.TrimSpace(profileID)
	if id == "" {
		return tunnel.FilePeerSummary{}, false
	}
	stateDir := a.resolveClientStateDir()
	profiles, err := loadRemoteProfilesFromPath(filepath.Join(stateDir, clientProfilesFileName))
	if err != nil {
		return tunnel.FilePeerSummary{}, false
	}
	var prof *RemoteHostProfile
	for i := range profiles {
		if profiles[i].ID == id {
			cp := profiles[i]
			prof = &cp
			break
		}
	}
	if prof == nil {
		return tunnel.FilePeerSummary{}, false
	}

	var (
		peers       []tunnel.FilePeerSummary
		authClients []tunnel.AuthorizedClientInfo
	)
	pipeCtx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	statusResp, statusErr := a.callStatusPipe(pipeCtx, 0)
	cancel()
	if statusErr == nil && statusResp.OK && statusResp.Status != nil {
		peers = statusResp.Status.ActiveFilePeers
		authClients = statusResp.Status.AuthorizedClients
	}
	if len(peers) == 0 {
		if resp, pErr := a.callInteractivePipeActionWithTimeout(tunnel.PipeRequest{Action: tunnel.PipeActionFilePeers}, 700*time.Millisecond); pErr == nil && resp.OK && resp.FileResp != nil {
			peers = resp.FileResp.Peers
		}
	}
	if len(peers) == 0 {
		return tunnel.FilePeerSummary{}, false
	}

	candidateFPs := make(map[string]bool, 4)
	if cliFP := tunnel.NormalizeFingerprint(prof.PeerClientFingerprint); len(cliFP) == 64 {
		candidateFPs[cliFP] = true
	}
	if hostFP := tunnel.NormalizeFingerprint(prof.PeerCertFingerprint); len(hostFP) == 64 {
		for _, c := range authClients {
			if tunnel.NormalizeFingerprint(c.PeerHostFingerprint) == hostFP {
				if fp := tunnel.NormalizeFingerprint(c.Fingerprint); len(fp) == 64 {
					candidateFPs[fp] = true
				}
			}
		}
		if len(candidateFPs) == 0 {
			store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(stateDir), nil)
			for fp, rec := range store.DynamicRecords() {
				if tunnel.NormalizeFingerprint(rec.PeerHostFingerprint) == hostFP {
					if norm := tunnel.NormalizeFingerprint(fp); len(norm) == 64 {
						candidateFPs[norm] = true
					}
				}
			}
		}
	}
	if len(candidateFPs) == 0 {
		return tunnel.FilePeerSummary{}, false
	}
	for _, peer := range peers {
		fp := tunnel.NormalizeFingerprint(peer.Fingerprint)
		if len(fp) == 64 && candidateFPs[fp] && peer.PeerID != "" {
			return peer, true
		}
	}
	return tunnel.FilePeerSummary{}, false
}

func (a *App) ensureLocalFileSourceBridge(paths []string) (addr, token string) {
	if a == nil || len(paths) == 0 {
		return "", ""
	}
	a.localFileBridgeMu.Lock()
	defer a.localFileBridgeMu.Unlock()
	if a.localFileBridge == nil {
		b, err := tunnel.StartLocalFileSourceBridge()
		if err != nil {
			return "", ""
		}
		a.localFileBridge = b
	}
	a.localFileBridge.AllowPaths(paths)
	return a.localFileBridge.Addr(), a.localFileBridge.Token()
}

func (a *App) closeLocalFileSourceBridge() {
	if a == nil {
		return
	}
	a.localFileBridgeMu.Lock()
	b := a.localFileBridge
	a.localFileBridge = nil
	a.localFileBridgeMu.Unlock()
	if b != nil {
		_ = b.Close()
	}
}

func (a *App) prepareControlledUploadFileReq(peerID string, localPaths []string, destDir, conflictPolicy string) *tunnel.FilePipeRequest {
	bridgeAddr, bridgeToken := a.ensureLocalFileSourceBridge(localPaths)
	return &tunnel.FilePipeRequest{
		PeerID:            peerID,
		Paths:             localPaths,
		DestDir:           destDir,
		ConflictPolicy:    conflictPolicy,
		SourceBridgeAddr:  bridgeAddr,
		SourceBridgeToken: bridgeToken,
	}
}

func (a *App) quickSendViaControlledFilePeer(profileID string, peer tunnel.FilePeerSummary, localPaths []string) (QuickSendResult, error) {
	routeLabel := "当前远控"
	a.emitQuickSendEvent(map[string]any{
		"profileId":  profileID,
		"phase":      "resolving",
		"routeLabel": routeLabel,
	})
	rootsResp, rErr := a.callControlledFilePipe(tunnel.PipeRequest{
		Action:  tunnel.PipeActionFileRoots,
		FileReq: &tunnel.FilePipeRequest{PeerID: peer.PeerID},
	})
	if rErr != nil {
		return QuickSendResult{}, rErr
	}
	if rootsResp.Roots == nil {
		return QuickSendResult{}, errors.New("对端未返回存储根目录")
	}
	if rootsResp.PermissionDenied || rootsResp.Roots.PermissionDenied {
		hint := strings.TrimSpace(rootsResp.PermissionHint)
		if hint == "" {
			hint = strings.TrimSpace(rootsResp.Roots.PermissionHint)
		}
		if hint == "" {
			hint = "目标设备无文件写入权限"
		}
		return QuickSendResult{}, errors.New(hint)
	}
	downloadsDir := resolveTargetDownloadsDir(*rootsResp.Roots)
	if downloadsDir == "" {
		return QuickSendResult{}, errors.New("无法定位目标设备的下载文件夹")
	}
	upResp, upErr := a.callControlledFilePipe(tunnel.PipeRequest{
		Action:        tunnel.PipeActionFileStartTransfer,
		FileDirection: "upload",
		FileReq:       a.prepareControlledUploadFileReq(peer.PeerID, localPaths, downloadsDir, tunnel.FileConflictRename),
	})
	if upErr != nil {
		return QuickSendResult{}, upErr
	}
	if upResp.Task == nil {
		return QuickSendResult{}, errors.New("未能创建上传任务")
	}
	a.emitQuickSendEvent(map[string]any{
		"profileId":  profileID,
		"phase":      "task",
		"routeLabel": routeLabel,
		"destDir":    downloadsDir,
		"task":       *upResp.Task,
	})
	return QuickSendResult{
		ProfileID:  profileID,
		PeerID:     peer.PeerID,
		DestDir:    downloadsDir,
		RouteLabel: routeLabel,
		Task:       *upResp.Task,
	}, nil
}

// QuickSendFilesToProfile uploads dropped local files directly to profileID's Downloads folder,
// reusing an active control/file session, an active incoming remote-control session, or an idle standby shared tunnel without opening a new tab.
func (a *App) QuickSendFilesToProfile(profileID string, localPaths []string) (QuickSendResult, error) {
	id := strings.TrimSpace(profileID)
	if id == "" {
		return QuickSendResult{}, errors.New("未识别到目标设备")
	}
	cleanedPaths := make([]string, 0, len(localPaths))
	for _, p := range localPaths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			cleanedPaths = append(cleanedPaths, trimmed)
		}
	}
	if len(cleanedPaths) == 0 {
		return QuickSendResult{}, errors.New("请拖入本地文件或文件夹")
	}

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)

	var (
		hub         *tunnel.FileHub
		peerID      string
		displayName string
		routeLabel  string
		qsEntry     *quickSendFileSession
		targetProf  *RemoteHostProfile
	)

	a.clientMu.Lock()
	if cur := a.activeClients[id]; cur != nil && !cur.closed {
		if cur.profile.TransportMode == TransportDirectTCP || cur.fileHub == nil {
			a.clientMu.Unlock()
			return QuickSendResult{}, errors.New("IP 直连模式不支持文件发送，请切换至 P2P 或中继模式")
		}
		hub = cur.fileHub
		peerID = "client:" + id
		displayName = formatProfileDisplayName(cur.profile)
		if cur.sess != nil {
			routeLabel = quickSendRouteLabelFromStatus(cur.sess.Status(), cur.profile.TransportMode)
		}
		a.clientMu.Unlock()
	} else if _, sp, ok := a.standaloneFilePeerLocked(); ok && a.standaloneFile.profile.ID == id {
		hub = a.standaloneFile.fileHub
		peerID = sp.PeerID
		displayName = sp.Name
		if a.standaloneFile.sess != nil {
			routeLabel = quickSendRouteLabelFromStatus(a.standaloneFile.sess.Status(), a.standaloneFile.profile.TransportMode)
		}
		a.clientMu.Unlock()
	} else {
		a.clientMu.Unlock()
		if controlledPeer, ok := a.activeControlledFilePeerForProfile(id); ok {
			return a.quickSendViaControlledFilePeer(id, controlledPeer, cleanedPaths)
		}
		if a.isProfileControlDenied(id) {
			return QuickSendResult{}, errors.New("对方未允许你控制此设备")
		}
		if a.isProfileIdleAccessDenied(id) {
			return QuickSendResult{}, errors.New("对方未开启“允许未远控本机时查看文件或转发端口”")
		}
		a.clientMu.Lock()
		if existing := a.quickSendSessions[id]; existing != nil && !existing.closed && existing.fileHub != nil && existing.sess != nil {
			st := existing.sess.Status()
			if st.Connected && !st.HostUpdating && st.SessionEndedReason == "" {
				existing.mu.Lock()
				existing.starting++
				existing.mu.Unlock()
				qsEntry = existing
				hub = existing.fileHub
				peerID = "quick:" + id
				displayName = formatProfileDisplayName(existing.profile)
				routeLabel = quickSendRouteLabelFromStatus(st, existing.profile.TransportMode)
				a.clientMu.Unlock()
			}
		}
		if hub == nil {
			profiles, err := loadRemoteProfilesFromPath(profilesPath)
			if err != nil {
				a.clientMu.Unlock()
				return QuickSendResult{}, err
			}
			for i := range profiles {
				if profiles[i].ID == id {
					cp := profiles[i]
					targetProf = &cp
					break
				}
			}
			a.clientMu.Unlock()
			if targetProf == nil {
				return QuickSendResult{}, errors.New("未找到指定的远端设备配置")
			}
		}
	}

	if hub == nil && targetProf != nil {
		profile := normalizeRemoteProfile(*targetProf)
		if profile.TransportMode == TransportDirectTCP {
			return QuickSendResult{}, errors.New("IP 直连模式不支持文件发送，请切换至 P2P 或中继模式")
		}
		if (profile.TunnelServer == "" && len(profile.RelayServers) == 0) || profile.TunnelToken == "" {
			return QuickSendResult{}, errors.New("请先完善中转服务器地址和房间密钥，或使用配对码绑定")
		}
		displayName = formatProfileDisplayName(profile)
		a.emitQuickSendEvent(map[string]any{
			"profileId": id,
			"phase":     "connecting",
		})

		newHub := tunnel.NewFileHub()
		qs := &quickSendFileSession{
			profile:     profile,
			fileHub:     newHub,
			activeTasks: make(map[string]bool),
			starting:    1,
		}
		newHub.SetOnTaskEvent(func(task tunnel.FileTransferTask) {
			finished := task.Status == "done" || task.Status == "failed" || task.Status == "canceled"
			if finished {
				qs.mu.Lock()
				if qs.activeTasks != nil {
					delete(qs.activeTasks, task.ID)
				}
				qs.mu.Unlock()
				a.maybeReleaseQuickSendHolder(id, qs)
			}
			qs.mu.Lock()
			curSess := qs.sess
			curMode := qs.profile.TransportMode
			qs.mu.Unlock()
			rl := ""
			if curSess != nil {
				rl = quickSendRouteLabelFromStatus(curSess.Status(), curMode)
			}
			a.emitQuickSendEvent(map[string]any{
				"profileId":  id,
				"phase":      "task",
				"routeLabel": rl,
				"task":       task,
			})
		})

		started, tCtx, _, dialErr := a.acquireSharedTunnelForHolder(profile, holderQuickSend, nil, newHub)
		if dialErr != nil {
			newHub.Close()
			return QuickSendResult{}, dialErr
		}
		st := started.Status()
		if st.PeerFingerprint != "" && profile.PeerCertFingerprint == "" {
			profile.PeerCertFingerprint = tunnel.NormalizeFingerprint(st.PeerFingerprint)
			a.persistUpdatedRemoteProfile(profilesPath, profile)
		}
		newHub.AttachConn(started.QUICConn(), "quick:"+id, displayName)

		var prevQuick *quickSendFileSession
		a.clientMu.Lock()
		if a.quickSendSessions == nil {
			a.quickSendSessions = make(map[string]*quickSendFileSession)
		}
		prevQuick = a.quickSendSessions[id]
		qs.mu.Lock()
		qs.profile = profile
		qs.sess = started
		qs.tunnelCtx = tCtx
		qs.holdingSlot = true
		qs.mu.Unlock()
		a.quickSendSessions[id] = qs
		a.clientMu.Unlock()

		if prevQuick != nil && prevQuick != qs {
			a.teardownQuickSendSession(prevQuick)
		}
		qsEntry = qs
		hub = newHub
		peerID = "quick:" + id
		routeLabel = quickSendRouteLabelFromStatus(st, profile.TransportMode)
	}

	if qsEntry != nil {
		// Ensure newly attached quick-send session acquires holderQuickSend if a previous task released it.
		a.clientMu.Lock()
		slot := a.sharedTunnels[id]
		qsEntry.mu.Lock()
		needReacquire := !qsEntry.holdingSlot && !qsEntry.closed
		sessRef := qsEntry.sess
		profCopy := qsEntry.profile
		qsEntry.mu.Unlock()
		if needReacquire && slot != nil && !slot.closed && slot.sess == sessRef && sessRef != nil && sessRef.Status().Connected {
			slot.holders |= holderQuickSend
			sessRef.SetIdleStandby(false)
			qsEntry.mu.Lock()
			qsEntry.holdingSlot = true
			qsEntry.mu.Unlock()
			a.clientMu.Unlock()
		} else {
			a.clientMu.Unlock()
			if needReacquire {
				started, tCtx, _, dialErr := a.acquireSharedTunnelForHolder(profCopy, holderQuickSend, nil, hub)
				if dialErr != nil {
					qsEntry.mu.Lock()
					if qsEntry.starting > 0 {
						qsEntry.starting--
					}
					qsEntry.mu.Unlock()
					a.maybeReleaseQuickSendHolder(id, qsEntry)
					return QuickSendResult{}, dialErr
				}
				hub.AttachConn(started.QUICConn(), "quick:"+id, displayName)
				qsEntry.mu.Lock()
				qsEntry.sess = started
				qsEntry.tunnelCtx = tCtx
				qsEntry.holdingSlot = true
				qsEntry.mu.Unlock()
				routeLabel = quickSendRouteLabelFromStatus(started.Status(), profCopy.TransportMode)
			}
		}
	}

	releaseStarting := func() {
		if qsEntry != nil {
			qsEntry.mu.Lock()
			if qsEntry.starting > 0 {
				qsEntry.starting--
			}
			qsEntry.mu.Unlock()
			a.maybeReleaseQuickSendHolder(id, qsEntry)
		}
	}

	a.emitQuickSendEvent(map[string]any{
		"profileId":  id,
		"phase":      "resolving",
		"routeLabel": routeLabel,
	})
	rootsCtx, cancelRoots := context.WithTimeout(context.Background(), remoteFilePipeTimeout)
	roots, rErr := hub.RemoteRoots(rootsCtx)
	cancelRoots()
	if rErr != nil {
		releaseStarting()
		return QuickSendResult{}, rErr
	}
	if roots.PermissionDenied {
		releaseStarting()
		hint := strings.TrimSpace(roots.PermissionHint)
		if hint == "" {
			hint = "目标设备无文件写入权限"
		}
		return QuickSendResult{}, errors.New(hint)
	}
	downloadsDir := resolveTargetDownloadsDir(roots)
	if downloadsDir == "" {
		releaseStarting()
		return QuickSendResult{}, errors.New("无法定位目标设备的下载文件夹")
	}

	task, upErr := hub.StartUpload(peerID, displayName, cleanedPaths, downloadsDir, tunnel.FileConflictRename)
	if qsEntry != nil {
		qsEntry.mu.Lock()
		if upErr == nil && qsEntry.activeTasks != nil &&
			(task.Status == "queued" || task.Status == "scanning" || task.Status == "running") {
			qsEntry.activeTasks[task.ID] = true
		}
		if qsEntry.starting > 0 {
			qsEntry.starting--
		}
		qsEntry.mu.Unlock()
		a.maybeReleaseQuickSendHolder(id, qsEntry)
	}
	if upErr != nil {
		return QuickSendResult{}, upErr
	}
	a.emitQuickSendEvent(map[string]any{
		"profileId":  id,
		"phase":      "task",
		"routeLabel": routeLabel,
		"destDir":    downloadsDir,
		"task":       task,
	})
	return QuickSendResult{
		ProfileID:  id,
		PeerID:     peerID,
		DestDir:    downloadsDir,
		RouteLabel: routeLabel,
		Task:       task,
	}, nil
}

// ConnectRemoteFileTransfer ensures a P2P/Relay file-transfer tunnel to profile id is ready without opening the remote desktop viewer.
func (a *App) ConnectRemoteFileTransfer(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("请选择要连接文件传输的远端设备")
	}

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)

	a.clientMu.Lock()
	if cur := a.activeClients[id]; cur != nil && !cur.closed {
		if cur.profile.TransportMode == TransportDirectTCP || cur.fileHub == nil {
			a.clientMu.Unlock()
			return "", errors.New("IP 直连模式不支持文件传输，请改用 P2P/中继隧道模式")
		}
		a.clientMu.Unlock()
		return "client:" + id, nil
	}
	if _, sp, ok := a.standaloneFilePeerLocked(); ok && a.standaloneFile.profile.ID == id {
		a.clientMu.Unlock()
		return sp.PeerID, nil
	}
	a.clientMu.Unlock()

	if controlledPeer, ok := a.activeControlledFilePeerForProfile(id); ok {
		return controlledPeer.PeerID, nil
	}
	if a.isProfileControlDenied(id) {
		return "", errors.New("对方未允许你控制此设备")
	}
	if a.isProfileIdleAccessDenied(id) {
		return "", errors.New("对方未开启“允许未远控本机时查看文件或转发端口”")
	}

	a.clientMu.Lock()
	if cur := a.activeClients[id]; cur != nil && !cur.closed {
		if cur.profile.TransportMode == TransportDirectTCP || cur.fileHub == nil {
			a.clientMu.Unlock()
			return "", errors.New("IP 直连模式不支持文件传输，请改用 P2P/中继隧道模式")
		}
		a.clientMu.Unlock()
		return "client:" + id, nil
	}
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		return "", err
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
		return "", errors.New("未找到指定的远端设备配置")
	}
	profile := normalizeRemoteProfile(*targetProfile)
	if profile.TransportMode == TransportDirectTCP {
		a.clientMu.Unlock()
		return "", errors.New("IP 直连模式不支持独立文件传输，请切换至 P2P 或中继模式")
	}
	if (profile.TunnelServer == "" && len(profile.RelayServers) == 0) || profile.TunnelToken == "" {
		a.clientMu.Unlock()
		return "", errors.New("请先完善中转服务器地址和房间密钥，或使用配对码绑定")
	}
	a.clientMu.Unlock()

	if err := a.verifyProfileConnectAuth(profile, "打开文件传输", false); err != nil {
		return "", err
	}

	a.clientMu.Lock()
	if cur := a.activeClients[id]; cur != nil && !cur.closed {
		if cur.profile.TransportMode == TransportDirectTCP || cur.fileHub == nil {
			a.clientMu.Unlock()
			return "", errors.New("IP 直连模式不支持文件传输，请改用 P2P/中继隧道模式")
		}
		a.clientMu.Unlock()
		return "client:" + id, nil
	}
	if _, sp, ok := a.standaloneFilePeerLocked(); ok && a.standaloneFile.profile.ID == id {
		a.clientMu.Unlock()
		return sp.PeerID, nil
	}
	prevStandalone := a.standaloneFile
	a.standaloneFile = nil
	a.clientMu.Unlock()

	if prevStandalone != nil {
		a.teardownStandaloneFileSession(prevStandalone)
	}

	fileHub := tunnel.NewFileHub()
	started, tCtx, _, dialErr := a.acquireSharedTunnelForHolder(profile, holderFile, nil, fileHub)
	if dialErr != nil {
		fileHub.Close()
		return "", dialErr
	}

	st := started.Status()
	if st.PeerFingerprint != "" && profile.PeerCertFingerprint == "" {
		profile.PeerCertFingerprint = tunnel.NormalizeFingerprint(st.PeerFingerprint)
		a.persistUpdatedRemoteProfile(profilesPath, profile)
	}

	displayName := strings.TrimSpace(profile.Name)
	if displayName == "" {
		displayName = profile.TunnelRoom
	}
	if displayName == "" {
		displayName = "被控设备"
	}
	fileHub.AttachConn(started.QUICConn(), "file:"+profile.ID, displayName)

	sf := &standaloneFileSession{
		profile:      profile,
		sess:         started,
		tunnelCtx:    tCtx,
		tunnelCancel: nil, // Owned by shared tunnel pool
		fileHub:      fileHub,
	}

	var replaced *standaloneFileSession
	a.clientMu.Lock()
	if cur := a.activeClients[id]; cur != nil && !cur.closed &&
		cur.fileHub != nil && cur.profile.TransportMode != TransportDirectTCP {
		a.clientMu.Unlock()
		a.teardownStandaloneFileSession(sf)
		return "client:" + id, nil
	}
	replaced = a.standaloneFile
	a.standaloneFile = sf
	a.clientMu.Unlock()

	if replaced != nil {
		a.teardownStandaloneFileSession(replaced)
	}
	return "file:" + profile.ID, nil
}

// DisconnectRemoteFileTransfer closes any standalone file-transfer tunnel without touching the remote desktop viewer.
func (a *App) DisconnectRemoteFileTransfer() (RemoteClientSnapshot, error) {
	a.clientMu.Lock()
	sf := a.standaloneFile
	a.standaloneFile = nil
	a.clientMu.Unlock()

	if sf != nil {
		a.teardownStandaloneFileSession(sf)
	}
	return a.GetRemoteClientSnapshot()
}

// GetFileTransferPeers lists all active file-transfer peers (remote desktop, standalone file tunnel, or controlled host peers).
func (a *App) GetFileTransferPeers() []tunnel.FilePeerSummary {
	var peers []tunnel.FilePeerSummary
	for _, entry := range a.activeControllingFilePeers() {
		peers = append(peers, entry.peer)
	}
	if _, sfPeer, ok := a.standaloneFilePeer(); ok {
		peers = append(peers, sfPeer)
	}
	if resp, err := a.callInteractivePipeActionWithTimeout(tunnel.PipeRequest{Action: tunnel.PipeActionFilePeers}, 700*time.Millisecond); err == nil && resp.OK && resp.FileResp != nil {
		peers = append(peers, resp.FileResp.Peers...)
	}
	return peers
}

func (a *App) ListLocalFileRoots() (tunnel.FileRootsResponse, error) {
	return tunnel.LocalFileRoots(), nil
}

func (a *App) ListLocalFiles(dirPath string, showHidden bool) (tunnel.FileListResponse, error) {
	return tunnel.LocalListDir(dirPath, showHidden)
}

func (a *App) CreateLocalFolder(parentPath, name string) (tunnel.FileEntry, error) {
	return tunnel.LocalMkdir(parentPath, name)
}

func (a *App) RenameLocalFile(oldPath, newName string) (tunnel.FileEntry, error) {
	return tunnel.LocalRename(oldPath, newName)
}

func (a *App) DeleteLocalFiles(paths []string) (int, error) {
	return tunnel.LocalDelete(paths)
}

func (a *App) resolveRemoteFileRoute(peerID string) (useController bool, hub *tunnel.FileHub, effPeerID string, effPeerName string, err error) {
	cleanID := strings.TrimSpace(peerID)
	ctrlEntries := a.activeControllingFilePeers()
	sHub, sPeer, hasStandalone := a.standaloneFilePeer()

	if strings.HasPrefix(cleanID, "file:") {
		if hasStandalone && cleanID == sPeer.PeerID {
			return true, sHub, sPeer.PeerID, sPeer.Name, nil
		}
		targetProfID := strings.TrimPrefix(cleanID, "file:")
		for _, entry := range ctrlEntries {
			if strings.TrimPrefix(entry.peer.PeerID, "client:") == targetProfID {
				return true, entry.hub, entry.peer.PeerID, entry.peer.Name, nil
			}
		}
		return false, nil, "", "", errors.New("该文件传输连接已断开")
	}

	if cleanID == "" || strings.HasPrefix(cleanID, "client:") {
		for _, entry := range ctrlEntries {
			if cleanID == "" || cleanID == entry.peer.PeerID {
				return true, entry.hub, entry.peer.PeerID, entry.peer.Name, nil
			}
		}
		if hasStandalone {
			targetProfID := strings.TrimPrefix(cleanID, "client:")
			if cleanID == "" || strings.TrimPrefix(sPeer.PeerID, "file:") == targetProfID {
				return true, sHub, sPeer.PeerID, sPeer.Name, nil
			}
		}
		if cleanID != "" {
			return false, nil, "", "", errors.New("该远控会话已断开")
		}
	}

	if strings.HasPrefix(cleanID, "host:") || cleanID == "" {
		return false, nil, cleanID, "", nil
	}
	return false, nil, "", "", fmt.Errorf("未识别的对端标识: %s", peerID)
}

func (a *App) callControlledFilePipe(req tunnel.PipeRequest) (tunnel.FilePipeResponse, error) {
	resp, err := a.callInteractivePipeActionWithTimeout(req, remoteFilePipeTimeout)
	if err != nil {
		return tunnel.FilePipeResponse{}, err
	}
	if !resp.OK {
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = "被控端文件操作失败"
		}
		if resp.FileResp != nil && resp.FileResp.Unsupported {
			return *resp.FileResp, fmt.Errorf("%w: %s", tunnel.ErrFileTransferUnsupported, msg)
		}
		if resp.FileResp != nil && resp.FileResp.PermissionDenied {
			return *resp.FileResp, fmt.Errorf("%w: %s", tunnel.ErrFilePermissionDenied, msg)
		}
		return tunnel.FilePipeResponse{}, errors.New(msg)
	}
	if resp.FileResp == nil {
		return tunnel.FilePipeResponse{}, nil
	}
	return *resp.FileResp, nil
}

func (a *App) ListRemoteFileRoots(peerID string) (tunnel.FileRootsResponse, error) {
	useCtrl, hub, effID, _, err := a.resolveRemoteFileRoute(peerID)
	if err != nil {
		return tunnel.FileRootsResponse{}, err
	}
	if useCtrl {
		ctx, cancel := context.WithTimeout(context.Background(), remoteFilePipeTimeout)
		defer cancel()
		return hub.RemoteRoots(ctx)
	}
	fResp, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action:  tunnel.PipeActionFileRoots,
		FileReq: &tunnel.FilePipeRequest{PeerID: effID},
	})
	if err != nil {
		return tunnel.FileRootsResponse{}, err
	}
	if fResp.Roots == nil {
		return tunnel.FileRootsResponse{}, errors.New("对端未返回存储根目录")
	}
	return *fResp.Roots, nil
}

func (a *App) ListRemoteFiles(peerID, dirPath string, showHidden bool) (tunnel.FileListResponse, error) {
	useCtrl, hub, effID, _, err := a.resolveRemoteFileRoute(peerID)
	if err != nil {
		return tunnel.FileListResponse{}, err
	}
	if useCtrl {
		ctx, cancel := context.WithTimeout(context.Background(), remoteFilePipeTimeout)
		defer cancel()
		return hub.RemoteListDir(ctx, dirPath, showHidden)
	}
	fResp, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action: tunnel.PipeActionFileList,
		FileReq: &tunnel.FilePipeRequest{
			PeerID:     effID,
			Path:       dirPath,
			ShowHidden: showHidden,
		},
	})
	if err != nil {
		return tunnel.FileListResponse{}, err
	}
	if fResp.List == nil {
		return tunnel.FileListResponse{}, errors.New("对端未返回目录内容")
	}
	return *fResp.List, nil
}

func (a *App) CreateRemoteFolder(peerID, parentPath, name string) (tunnel.FileEntry, error) {
	useCtrl, hub, effID, _, err := a.resolveRemoteFileRoute(peerID)
	if err != nil {
		return tunnel.FileEntry{}, err
	}
	if useCtrl {
		ctx, cancel := context.WithTimeout(context.Background(), remoteFilePipeTimeout)
		defer cancel()
		return hub.RemoteMkdir(ctx, parentPath, name)
	}
	fResp, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action: tunnel.PipeActionFileMkdir,
		FileReq: &tunnel.FilePipeRequest{
			PeerID:     effID,
			ParentPath: parentPath,
			Name:       name,
		},
	})
	if err != nil {
		return tunnel.FileEntry{}, err
	}
	if fResp.Entry == nil {
		return tunnel.FileEntry{}, nil
	}
	return *fResp.Entry, nil
}

func (a *App) RenameRemoteFile(peerID, oldPath, newName string) (tunnel.FileEntry, error) {
	useCtrl, hub, effID, _, err := a.resolveRemoteFileRoute(peerID)
	if err != nil {
		return tunnel.FileEntry{}, err
	}
	if useCtrl {
		ctx, cancel := context.WithTimeout(context.Background(), remoteFilePipeTimeout)
		defer cancel()
		return hub.RemoteRename(ctx, oldPath, newName)
	}
	fResp, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action: tunnel.PipeActionFileRename,
		FileReq: &tunnel.FilePipeRequest{
			PeerID:  effID,
			Path:    oldPath,
			NewName: newName,
		},
	})
	if err != nil {
		return tunnel.FileEntry{}, err
	}
	if fResp.Entry == nil {
		return tunnel.FileEntry{}, nil
	}
	return *fResp.Entry, nil
}

func (a *App) DeleteRemoteFiles(peerID string, paths []string) (int, error) {
	useCtrl, hub, effID, _, err := a.resolveRemoteFileRoute(peerID)
	if err != nil {
		return 0, err
	}
	if useCtrl {
		ctx, cancel := context.WithTimeout(context.Background(), remoteFilePipeTimeout)
		defer cancel()
		return hub.RemoteDelete(ctx, paths)
	}
	fResp, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action: tunnel.PipeActionFileDelete,
		FileReq: &tunnel.FilePipeRequest{
			PeerID: effID,
			Paths:  paths,
		},
	})
	return fResp.Deleted, err
}

func (a *App) StartFileUpload(peerID string, localPaths []string, remoteDestDir, conflictPolicy string) (tunnel.FileTransferTask, error) {
	useCtrl, hub, effID, effName, err := a.resolveRemoteFileRoute(peerID)
	if err != nil {
		return tunnel.FileTransferTask{}, err
	}
	if useCtrl {
		return hub.StartUpload(effID, effName, localPaths, remoteDestDir, conflictPolicy)
	}
	fResp, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action:        tunnel.PipeActionFileStartTransfer,
		FileDirection: "upload",
		FileReq:       a.prepareControlledUploadFileReq(effID, localPaths, remoteDestDir, conflictPolicy),
	})
	if err != nil {
		return tunnel.FileTransferTask{}, err
	}
	if fResp.Task == nil {
		return tunnel.FileTransferTask{}, errors.New("未能创建上传任务")
	}
	return *fResp.Task, nil
}

func (a *App) StartFileDownload(peerID string, remotePaths []string, localDestDir, conflictPolicy string) (tunnel.FileTransferTask, error) {
	useCtrl, hub, effID, effName, err := a.resolveRemoteFileRoute(peerID)
	if err != nil {
		return tunnel.FileTransferTask{}, err
	}
	if useCtrl {
		return hub.StartDownload(effID, effName, remotePaths, localDestDir, conflictPolicy)
	}
	fResp, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action:        tunnel.PipeActionFileStartTransfer,
		FileDirection: "download",
		FileReq: &tunnel.FilePipeRequest{
			PeerID:         effID,
			Paths:          remotePaths,
			DestDir:        localDestDir,
			ConflictPolicy: conflictPolicy,
		},
	})
	if err != nil {
		return tunnel.FileTransferTask{}, err
	}
	if fResp.Task == nil {
		return tunnel.FileTransferTask{}, errors.New("未能创建下载任务")
	}
	return *fResp.Task, nil
}

func (a *App) uploadDroppedFilesToSession(active *activeClientSession, localPaths []string) (tunnel.FileTransferTask, error) {
	if a == nil || active == nil {
		return tunnel.FileTransferTask{}, errors.New("当前远控会话不支持拖放上传（或连接已断开）")
	}
	a.clientMu.Lock()
	ok := a.isActiveSessionLocked(active) && active.fileHub != nil && active.profile.TransportMode != TransportDirectTCP
	hub := active.fileHub
	prof := active.profile
	a.clientMu.Unlock()
	if !ok || hub == nil {
		return tunnel.FileTransferTask{}, errors.New("当前远控会话不支持拖放上传（或连接已断开）")
	}
	peer := formatClientFilePeerSummary("client:"+prof.ID, prof, hub)
	return hub.StartUpload(peer.PeerID, peer.Name, localPaths, "", tunnel.FileConflictRename)
}

// UploadDroppedFilesToActiveSession uploads files dropped onto the viewer window to the remote host's default drop dir (Desktop).
func (a *App) UploadDroppedFilesToActiveSession(localPaths []string) (tunnel.FileTransferTask, error) {
	hub, peer, ok := a.activeControllingFilePeer()
	if !ok || hub == nil {
		return tunnel.FileTransferTask{}, errors.New("当前远控会话不支持拖放上传（或连接已断开）")
	}
	return hub.StartUpload(peer.PeerID, peer.Name, localPaths, "", tunnel.FileConflictRename)
}

func (a *App) ListFileTransfers() []tunnel.FileTransferTask {
	var all []tunnel.FileTransferTask
	seenHubs := make(map[*tunnel.FileHub]struct{})
	for _, entry := range a.activeControllingFilePeers() {
		if entry.hub != nil {
			seenHubs[entry.hub] = struct{}{}
			all = append(all, entry.hub.ListTransfers()...)
		}
	}
	if sHub, _, ok := a.standaloneFilePeer(); ok && sHub != nil {
		if _, dup := seenHubs[sHub]; !dup {
			seenHubs[sHub] = struct{}{}
			all = append(all, sHub.ListTransfers()...)
		}
	}
	for _, qHub := range a.quickSendHubsSnapshot() {
		if qHub != nil {
			if _, dup := seenHubs[qHub]; !dup {
				seenHubs[qHub] = struct{}{}
				all = append(all, qHub.ListTransfers()...)
			}
		}
	}
	if resp, err := a.callInteractivePipeActionWithTimeout(tunnel.PipeRequest{Action: tunnel.PipeActionFileTransfers}, 700*time.Millisecond); err == nil && resp.OK && resp.FileResp != nil {
		all = append(all, resp.FileResp.Tasks...)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedAtMs != all[j].CreatedAtMs {
			return all[i].CreatedAtMs > all[j].CreatedAtMs
		}
		return all[i].UpdatedAtMs > all[j].UpdatedAtMs
	})
	return all
}

func (a *App) CancelFileTransfer(peerID, taskID string) error {
	cleanTask := strings.TrimSpace(taskID)
	if cleanTask == "" {
		return errors.New("无效的任务 ID")
	}
	for _, entry := range a.activeControllingFilePeers() {
		if entry.hub != nil && (peerID == "" || peerID == "client:" || peerID == entry.peer.PeerID) {
			if entry.hub.CancelTransfer(cleanTask) {
				return nil
			}
		}
	}
	if sHub, sPeer, ok := a.standaloneFilePeer(); ok && sHub != nil {
		if peerID == "" || peerID == sPeer.PeerID || strings.HasPrefix(peerID, "file:") {
			if sHub.CancelTransfer(cleanTask) {
				return nil
			}
		}
	}
	for _, qHub := range a.quickSendHubsSnapshot() {
		if qHub != nil && qHub.CancelTransfer(cleanTask) {
			return nil
		}
	}
	_, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action: tunnel.PipeActionFileCancelTransfer,
		FileReq: &tunnel.FilePipeRequest{
			PeerID: peerID,
			TaskID: cleanTask,
		},
	})
	return err
}

func (a *App) RetryFileTransfer(peerID, taskID string) (tunnel.FileTransferTask, error) {
	cleanTask := strings.TrimSpace(taskID)
	if cleanTask == "" {
		return tunnel.FileTransferTask{}, errors.New("无效的任务 ID")
	}
	if useCtrl, hub, _, _, err := a.resolveRemoteFileRoute(peerID); err == nil && useCtrl && hub != nil {
		return hub.RetryTransfer(cleanTask, a.quicConnForFileHub(hub))
	}
	if strings.HasPrefix(strings.TrimSpace(peerID), "quick:") {
		id := strings.TrimPrefix(strings.TrimSpace(peerID), "quick:")
		a.clientMu.Lock()
		qs := a.quickSendSessions[id]
		a.clientMu.Unlock()
		if qs != nil && !qs.closed && qs.fileHub != nil {
			return qs.fileHub.RetryTransfer(cleanTask, a.quicConnForFileHub(qs.fileHub))
		}
	}
	fResp, err := a.callControlledFilePipe(tunnel.PipeRequest{
		Action: tunnel.PipeActionFileRetryTransfer,
		FileReq: &tunnel.FilePipeRequest{
			PeerID: peerID,
			TaskID: cleanTask,
		},
	})
	if err != nil {
		return tunnel.FileTransferTask{}, err
	}
	if fResp.Task == nil {
		return tunnel.FileTransferTask{}, errors.New("重试失败")
	}
	return *fResp.Task, nil
}

func (a *App) ClearFinishedFileTransfers() error {
	for _, entry := range a.activeControllingFilePeers() {
		if entry.hub != nil {
			entry.hub.ClearFinishedTransfers()
		}
	}
	if sHub, _, ok := a.standaloneFilePeer(); ok && sHub != nil {
		sHub.ClearFinishedTransfers()
	}
	for _, qHub := range a.quickSendHubsSnapshot() {
		if qHub != nil {
			qHub.ClearFinishedTransfers()
		}
	}
	_, _ = a.callInteractivePipeActionWithTimeout(tunnel.PipeRequest{Action: tunnel.PipeActionFileClearTransfers}, 800*time.Millisecond)
	return nil
}
