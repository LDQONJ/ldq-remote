package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/quic-go/quic-go"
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
	sess := sf.sess
	a.clientMu.Unlock()

	if fileHub != nil {
		fileHub.Close()
	}
	if tunCancel != nil {
		tunCancel()
	}
	if sess != nil {
		_ = sess.Close()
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
	return nil
}

// ConnectRemoteFileTransfer ensures a P2P/Relay file-transfer tunnel to profile id is ready without opening the remote desktop viewer.
func (a *App) ConnectRemoteFileTransfer(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("请选择要连接文件传输的远端设备")
	}
	if a.isProfileControlDenied(id) {
		return "", errors.New("对方未允许你控制此设备")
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
	if a.isProfileIdleAccessDenied(id) {
		a.clientMu.Unlock()
		return "", errors.New("对方未开启“允许未远控本机时查看文件或转发端口”")
	}
	if _, sp, ok := a.standaloneFilePeerLocked(); ok && a.standaloneFile.profile.ID == id {
		a.clientMu.Unlock()
		return sp.PeerID, nil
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
	prevStandalone := a.standaloneFile
	a.standaloneFile = nil
	dialFn := a.clientDialFn
	if dialFn == nil {
		dialFn = defaultStartTunnelClient
	}
	a.clientMu.Unlock()

	if prevStandalone != nil {
		a.teardownStandaloneFileSession(prevStandalone)
	}

	profile := normalizeRemoteProfile(*targetProfile)
	if profile.TransportMode == TransportDirectTCP {
		return "", errors.New("IP 直连模式不支持独立文件传输，请切换至 P2P 或中继模式")
	}
	if profile.TunnelServer == "" || profile.TunnelToken == "" {
		return "", errors.New("请先完善中转服务器地址和房间密钥，或使用配对码绑定")
	}

	fileHub := tunnel.NewFileHub()
	tCtx, tunnelCancel := context.WithCancel(context.Background())
	dialCfg := buildClientTunnelConfig(profile, stateDir, "", "", "127.0.0.1:0")
	dialCfg.FileHub = fileHub
	dialCfg.DeferFileHubAttach = true

	started, dialErr := dialFn(tCtx, dialCfg)
	if dialErr != nil {
		tunnelCancel()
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
		tunnelCancel: tunnelCancel,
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
		FileReq: &tunnel.FilePipeRequest{
			PeerID:         effID,
			Paths:          localPaths,
			DestDir:        remoteDestDir,
			ConflictPolicy: conflictPolicy,
		},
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
			all = append(all, sHub.ListTransfers()...)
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
	_, _ = a.callInteractivePipeActionWithTimeout(tunnel.PipeRequest{Action: tunnel.PipeActionFileClearTransfers}, 800*time.Millisecond)
	return nil
}
