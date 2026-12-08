package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

type mockFilePipeHandler struct {
	mu          sync.Mutex
	unsupported bool
	peers       []tunnel.FilePeerSummary
	lastReq     tunnel.PipeRequest
	tasks       []tunnel.FileTransferTask
}

func (m *mockFilePipeHandler) HandleControlPipeRequest(req tunnel.PipeRequest) tunnel.PipeResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastReq = req
	switch req.Action {
	case tunnel.PipeActionGetStatus:
		return tunnel.PipeResponse{
			OK: true,
			Status: &tunnel.PipeStatusReply{
				PipeReachable:    true,
				ServiceRunning:   true,
				HostRunning:      true,
				RemoteControlled: len(m.peers) > 0,
				ActiveFilePeers:  append([]tunnel.FilePeerSummary(nil), m.peers...),
			},
		}
	case tunnel.PipeActionFilePeers:
		return tunnel.PipeResponse{
			OK:       true,
			FileResp: &tunnel.FilePipeResponse{Peers: append([]tunnel.FilePeerSummary(nil), m.peers...)},
		}
	case tunnel.PipeActionFileRoots:
		if m.unsupported {
			return tunnel.PipeResponse{
				OK:       false,
				Error:    tunnel.ErrFileTransferUnsupported.Error(),
				FileResp: &tunnel.FilePipeResponse{Unsupported: true},
			}
		}
		return tunnel.PipeResponse{
			OK: true,
			FileResp: &tunnel.FilePipeResponse{
				Roots: &tunnel.FileRootsResponse{
					OS:             "android",
					PathSep:        "/",
					HomeDir:        "/storage/emulated/0",
					DefaultDropDir: "/storage/emulated/0/Download",
				},
			},
		}
	case tunnel.PipeActionFileList:
		p := ""
		if req.FileReq != nil {
			p = req.FileReq.Path
		}
		return tunnel.PipeResponse{
			OK: true,
			FileResp: &tunnel.FilePipeResponse{
				List: &tunnel.FileListResponse{
					CurrentPath: p,
					ParentPath:  "/storage/emulated/0",
					PathSep:     "/",
					Entries: []tunnel.FileEntry{
						{Name: "demo.apk", Path: "/storage/emulated/0/Download/demo.apk", Size: 1024},
					},
				},
			},
		}
	case tunnel.PipeActionFileStartTransfer:
		dir := "upload"
		if req.FileDirection != "" {
			dir = req.FileDirection
		}
		task := tunnel.FileTransferTask{
			ID:          "ft-mock-1",
			PeerID:      req.FileReq.PeerID,
			Direction:   dir,
			DisplayName: "demo.apk",
			SourcePaths: req.FileReq.Paths,
			DestDir:     req.FileReq.DestDir,
			Status:      "done",
			CreatedAtMs: time.Now().UnixMilli(),
		}
		m.tasks = append(m.tasks, task)
		return tunnel.PipeResponse{
			OK:       true,
			FileResp: &tunnel.FilePipeResponse{Task: &task},
		}
	case tunnel.PipeActionFileTransfers:
		return tunnel.PipeResponse{
			OK:       true,
			FileResp: &tunnel.FilePipeResponse{Tasks: append([]tunnel.FileTransferTask(nil), m.tasks...)},
		}
	default:
		return tunnel.PipeResponse{OK: true}
	}
}

func TestAppLocalFileOpsAndPipeRouting(t *testing.T) {
	dir := t.TempDir()
	app := NewApp()

	roots, err := app.ListLocalFileRoots()
	if err != nil || roots.OS != runtime.GOOS || len(roots.Roots) == 0 {
		t.Fatalf("ListLocalFileRoots unexpected: %+v err=%v", roots, err)
	}

	created, err := app.CreateLocalFolder(dir, "测试文件夹")
	if err != nil || !created.IsDir || created.Name != "测试文件夹" {
		t.Fatalf("CreateLocalFolder: %+v err=%v", created, err)
	}
	renamed, err := app.RenameLocalFile(created.Path, "重命名文件夹")
	if err != nil || renamed.Name != "重命名文件夹" {
		t.Fatalf("RenameLocalFile: %+v err=%v", renamed, err)
	}
	lst, err := app.ListLocalFiles(dir, false)
	if err != nil || len(lst.Entries) != 1 || lst.Entries[0].Name != "重命名文件夹" {
		t.Fatalf("ListLocalFiles: %+v err=%v", lst, err)
	}
	deleted, err := app.DeleteLocalFiles([]string{renamed.Path})
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteLocalFiles: deleted=%d err=%v", deleted, err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "重命名文件夹")); !os.IsNotExist(statErr) {
		t.Fatalf("expected deleted directory to be removed")
	}

	// Wire controlled-peer mock over isolated Named Pipe.
	var randBuf [6]byte
	_, _ = rand.Read(randBuf[:])
	pipeName := `\\.\pipe\ldq-file-test-` + hex.EncodeToString(randBuf[:])
	handler := &mockFilePipeHandler{
		peers: []tunnel.FilePeerSummary{
			{PeerID: "host:AABBCC", Mode: "controlled", Name: "我的安卓平板", ShortFingerprint: "AA..CC", DeviceType: "tablet"},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopPipe, err := tunnel.StartControlPipeServer(ctx, pipeName, handler)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stopPipe()
	app.pipeName = pipeName

	// Direct_TCP active session must NOT show up as a file transfer peer.
	app.setActiveSessionForTest(&activeClientSession{
		profile: RemoteHostProfile{ID: "p-direct", TransportMode: TransportDirectTCP},
	})
	peers := app.GetFileTransferPeers()
	if len(peers) != 1 || peers[0].PeerID != "host:AABBCC" {
		t.Fatalf("expected only controlled host peer, got %+v", peers)
	}

	remRoots, err := app.ListRemoteFileRoots("host:AABBCC")
	if err != nil || remRoots.OS != "android" || remRoots.DefaultDropDir != "/storage/emulated/0/Download" {
		t.Fatalf("ListRemoteFileRoots: %+v err=%v", remRoots, err)
	}
	remList, err := app.ListRemoteFiles("host:AABBCC", "/storage/emulated/0/Download", false)
	if err != nil || len(remList.Entries) != 1 || remList.Entries[0].Name != "demo.apk" {
		t.Fatalf("ListRemoteFiles: %+v err=%v", remList, err)
	}

	task, err := app.StartFileDownload("host:AABBCC", []string{"/storage/emulated/0/Download/demo.apk"}, dir, tunnel.FileConflictRename)
	if err != nil || task.Direction != "download" {
		t.Fatalf("StartFileDownload: %+v err=%v", task, err)
	}
	tasks := app.ListFileTransfers()
	if len(tasks) != 1 || tasks[0].ID != "ft-mock-1" {
		t.Fatalf("ListFileTransfers: %+v", tasks)
	}

	// Unsupported version mapping over pipe
	handler.mu.Lock()
	handler.unsupported = true
	handler.mu.Unlock()
	if _, err := app.ListRemoteFileRoots("host:AABBCC"); !tunnel.IsFileTransferUnsupported(err) {
		t.Fatalf("expected ErrFileTransferUnsupported, got %v", err)
	}
}

func TestStandaloneFileTransferRouting(t *testing.T) {
	dir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = dir
	app.pipeName = `\\.\pipe\ldq-nonexistent-file-test-pipe`

	hub := tunnel.NewFileHub()
	defer hub.Close()
	app.standaloneFile = &standaloneFileSession{
		profile: RemoteHostProfile{
			ID:            "p-standalone",
			Name:          "办公室电脑",
			TransportMode: TransportP2PFirst,
			TunnelRoom:    "office-pc",
		},
		fileHub: hub,
	}

	peers := app.GetFileTransferPeers()
	if len(peers) != 1 || peers[0].PeerID != "file:p-standalone" || peers[0].Name != "办公室电脑" {
		t.Fatalf("expected standalone file peer, got %+v", peers)
	}

	useCtrl, gotHub, effID, effName, err := app.resolveRemoteFileRoute("file:p-standalone")
	if err != nil || !useCtrl || gotHub != hub || effID != "file:p-standalone" || effName != "办公室电脑" {
		t.Fatalf("resolveRemoteFileRoute(file:p-standalone) = (%v,%v,%q,%q,%v)", useCtrl, gotHub, effID, effName, err)
	}

	// Connecting standalone file transfer when an active session already handles the profile reuses client:<id>.
	ctrlHub := tunnel.NewFileHub()
	defer ctrlHub.Close()
	app.setActiveSessionForTest(&activeClientSession{
		profile: RemoteHostProfile{
			ID:            "p-active",
			Name:          "主力工作站",
			TransportMode: TransportP2PFirst,
		},
		fileHub: ctrlHub,
	})
	peerID, err := app.ConnectRemoteFileTransfer("p-active")
	if err != nil || peerID != "client:p-active" {
		t.Fatalf("expected reuse of active client peer, got peerID=%q err=%v", peerID, err)
	}

	// Direct TCP active session rejects standalone file transfer.
	app.setActiveSessionForTest(&activeClientSession{
		profile: RemoteHostProfile{
			ID:            "p-tcp",
			TransportMode: TransportDirectTCP,
		},
	})
	if _, err := app.ConnectRemoteFileTransfer("p-tcp"); err == nil {
		t.Fatalf("expected error for DirectTCP file transfer")
	}

	snap, err := app.DisconnectRemoteFileTransfer()
	if err != nil {
		t.Fatalf("DisconnectRemoteFileTransfer error: %v", err)
	}
	if snap.StandaloneFilePeer != nil {
		t.Fatalf("expected standalone file peer cleared after disconnect, got %+v", snap.StandaloneFilePeer)
	}
	if _, _, _, _, err := app.resolveRemoteFileRoute("file:p-standalone"); err == nil {
		t.Fatalf("expected resolved error after DisconnectRemoteFileTransfer")
	}
}
