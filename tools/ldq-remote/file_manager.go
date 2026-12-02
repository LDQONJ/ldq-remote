//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

const remoteFilePipeTimeout = 15 * time.Second

func (a *App) activeControllingFilePeer() (*tunnel.FileHub, tunnel.FilePeerSummary, bool) {
	if a == nil {
		return nil, tunnel.FilePeerSummary{}, false
	}
	a.clientMu.Lock()
	active := a.activeClient
	if active == nil || active.closed || active.fileHub == nil || active.profile.TransportMode == TransportDirectTCP {
		a.clientMu.Unlock()
		return nil, tunnel.FilePeerSummary{}, false
	}
	hub := active.fileHub
	pid := "client:" + active.profile.ID
	name := strings.TrimSpace(active.profile.Name)
	if name == "" {
		name = active.profile.TunnelRoom
	}
	if name == "" {
		name = "被控电脑"
	}
	fp := active.profile.PeerCertFingerprint
	a.clientMu.Unlock()

	return hub, tunnel.FilePeerSummary{
		PeerID:           pid,
		Mode:             "controlling",
		Name:             name,
		Fingerprint:      fp,
		ShortFingerprint: tunnel.ShortFingerprint(fp),
		DeviceType:       "pc",
		Unsupported:      hub.IsUnsupported(),
	}, true
}

// GetFileTransferPeers lists all active remote-control peers (either controlled by this PC or controlling this PC).
func (a *App) GetFileTransferPeers() []tunnel.FilePeerSummary {
	var peers []tunnel.FilePeerSummary
	if _, ctrlPeer, ok := a.activeControllingFilePeer(); ok {
		peers = append(peers, ctrlPeer)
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
	cHub, cPeer, hasCtrl := a.activeControllingFilePeer()

	if cleanID == "" || strings.HasPrefix(cleanID, "client:") {
		if hasCtrl && (cleanID == "" || cleanID == cPeer.PeerID) {
			return true, cHub, cPeer.PeerID, cPeer.Name, nil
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
	if hub, _, ok := a.activeControllingFilePeer(); ok && hub != nil {
		all = append(all, hub.ListTransfers()...)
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
	if hub, cPeer, ok := a.activeControllingFilePeer(); ok && hub != nil {
		if peerID == "" || peerID == cPeer.PeerID || strings.HasPrefix(peerID, "client:") {
			if hub.CancelTransfer(cleanTask) {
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
		a.clientMu.Lock()
		active := a.activeClient
		a.clientMu.Unlock()
		if active != nil && active.sess != nil {
			return hub.RetryTransfer(cleanTask, active.sess.QUICConn())
		}
		return hub.RetryTransfer(cleanTask, nil)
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
	if hub, _, ok := a.activeControllingFilePeer(); ok && hub != nil {
		hub.ClearFinishedTransfers()
	}
	_, _ = a.callInteractivePipeActionWithTimeout(tunnel.PipeRequest{Action: tunnel.PipeActionFileClearTransfers}, 800*time.Millisecond)
	return nil
}
