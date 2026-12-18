package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

type mockFilePipeHandler struct {
	mu          sync.Mutex
	unsupported bool
	peers       []tunnel.FilePeerSummary
	authClients []tunnel.AuthorizedClientInfo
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
				PipeReachable:     true,
				ServiceRunning:    true,
				HostRunning:       true,
				RemoteControlled:  len(m.peers) > 0,
				ActiveFilePeers:   append([]tunnel.FilePeerSummary(nil), m.peers...),
				AuthorizedClients: append([]tunnel.AuthorizedClientInfo(nil), m.authClients...),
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

func TestResolveTargetDownloadsDir(t *testing.T) {
	winRoots := tunnel.FileRootsResponse{
		OS:             "windows",
		HomeDir:        `C:\Users\Alice`,
		DefaultDropDir: `C:\Users\Alice\Desktop`,
		Roots: []tunnel.FileRoot{
			{Name: "桌面", Path: `C:\Users\Alice\Desktop`, Kind: "shortcut"},
			{Name: "下载", Path: `D:\Downloads`, Kind: "shortcut"},
		},
	}
	if got := resolveTargetDownloadsDir(winRoots); got != `D:\Downloads` {
		t.Fatalf("windows Downloads mismatch: got %q", got)
	}

	macRoots := tunnel.FileRootsResponse{
		OS:             "darwin",
		HomeDir:        "/Users/alice",
		DefaultDropDir: "/Users/alice/Desktop",
		Roots: []tunnel.FileRoot{
			{Name: "Custom", Path: "/Users/alice/Downloads", Kind: "custom"},
		},
	}
	if got := resolveTargetDownloadsDir(macRoots); got != "/Users/alice/Downloads" {
		t.Fatalf("segment fallback mismatch: got %q", got)
	}

	fallbackRoots := tunnel.FileRootsResponse{
		OS:             "linux",
		HomeDir:        "/home/alice",
		DefaultDropDir: "/home/alice/Desktop",
		Roots: []tunnel.FileRoot{
			{Name: "Home", Path: "/home/alice", Kind: "home"},
		},
	}
	if got := resolveTargetDownloadsDir(fallbackRoots); got != "/home/alice/Desktop" {
		t.Fatalf("DefaultDropDir fallback mismatch: got %q", got)
	}
}

func TestQuickSendFilesToProfileValidationAndStandbyReuse(t *testing.T) {
	stateDir := t.TempDir()
	hostDir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = stateDir
	app.pipeName = `\\.\pipe\ldq-nonexistent-quicksend-test`
	t.Cleanup(func() {
		app.teardownAllQuickSendSessions()
		app.CloseAllSharedTunnels()
	})

	if _, err := app.QuickSendFilesToProfile("", []string{"demo.txt"}); err == nil {
		t.Fatalf("expected error for blank profileId")
	}
	if _, err := app.QuickSendFilesToProfile("p1", nil); err == nil {
		t.Fatalf("expected error for empty localPaths")
	}

	app.hostStateMu.Lock()
	app.hostStatuses = map[string]RemoteHostLiveStatus{
		"p-denied":      {ProfileID: "p-denied", Online: true, Probed: true, ControlDenied: true},
		"p-idle-denied": {ProfileID: "p-idle-denied", Online: true, Probed: true, IdleAccessDenied: true},
	}
	app.hostStateMu.Unlock()

	if _, err := app.QuickSendFilesToProfile("p-denied", []string{"demo.txt"}); err == nil {
		t.Fatalf("expected error for controlDenied profile")
	}

	srv, err := tunnel.StartServer(tunnel.ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "qs-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	go func() { _ = srv.Run(srvCtx) }()

	clientID, err := tunnel.LoadOrCreateIdentity(filepath.Join(stateDir, "client_identity.json"), "qs-desktop")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	host, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "qs-room",
		Token:       "qs-room-tok",
		ServerToken: "qs-srv-tok",
		TargetAddr:  "127.0.0.1:3389",
		BindIP:      "127.0.0.1",
		StateDir:    hostDir,
		HostOS:      runtime.GOOS,
		AllowClients: []string{
			clientID.Fingerprint,
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(srvCtx) }()
	time.Sleep(200 * time.Millisecond)

	srvHost, srvPortStr, _ := net.SplitHostPort(srv.Addr().String())
	srvPort, _ := strconv.Atoi(srvPortStr)
	app.clientDialFn = func(dCtx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
		cfg.BindIP = "127.0.0.1"
		cfg.DisableOverlayDiscovery = true
		return tunnel.StartClient(dCtx, cfg)
	}

	profDirect := RemoteHostProfile{
		ID:            "p-direct",
		Name:          "Direct",
		Host:          "127.0.0.1",
		TransportMode: TransportDirectTCP,
	}
	profIdleDenied := RemoteHostProfile{
		ID:                  "p-idle-denied",
		Name:                "IdleDenied",
		Host:                "127.0.0.1",
		Port:                3389,
		TransportMode:       TransportP2PFirst,
		TunnelServer:        srvHost,
		TunnelPort:          srvPort,
		TunnelRoom:          "qs-room",
		TunnelToken:         "qs-room-tok",
		TunnelServerToken:   "qs-srv-tok",
		PeerCertFingerprint: host.Fingerprint(),
	}
	profQuick := RemoteHostProfile{
		ID:                  "p-quick",
		Name:                "QuickTarget",
		Host:                "127.0.0.1",
		Port:                3389,
		TransportMode:       TransportP2PFirst,
		TunnelServer:        srvHost,
		TunnelPort:          srvPort,
		TunnelRoom:          "qs-room",
		TunnelToken:         "qs-room-tok",
		TunnelServerToken:   "qs-srv-tok",
		PeerCertFingerprint: host.Fingerprint(),
		AutoSwitchRelay:     true,
	}
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	if err := saveRemoteProfilesAtomic(profilesPath, []RemoteHostProfile{profDirect, profIdleDenied, profQuick}); err != nil {
		t.Fatalf("saveRemoteProfilesAtomic: %v", err)
	}

	if _, err := app.QuickSendFilesToProfile("p-direct", []string{"demo.txt"}); err == nil {
		t.Fatalf("expected error for DirectTCP profile")
	}
	if _, err := app.QuickSendFilesToProfile("p-idle-denied", []string{"demo.txt"}); err == nil {
		t.Fatalf("expected error for idleAccessDenied profile")
	}

	// Pre-populate a live standby tunnel (holders == 0) to verify zero-redial reuse + return to standby.
	sess, tCtx, reused, err := app.acquireSharedTunnelForHolder(normalizeRemoteProfile(profQuick), 0, nil, nil)
	if err != nil || reused || sess == nil || tCtx == nil {
		t.Fatalf("prewarm acquireSharedTunnelForHolder failed: sess=%v reused=%v err=%v", sess, reused, err)
	}
	sess.SetIdleStandby(true)

	srcDir := t.TempDir()
	var tokenBytes [6]byte
	_, _ = rand.Read(tokenBytes[:])
	uniqueName := "ldq-quicksend-test-" + hex.EncodeToString(tokenBytes[:]) + ".txt"
	srcFile := filepath.Join(srcDir, uniqueName)
	if err := os.WriteFile(srcFile, []byte("hello quick drop"), 0600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	res, err := app.QuickSendFilesToProfile("p-quick", []string{srcFile})
	if err != nil {
		t.Fatalf("QuickSendFilesToProfile failed: %v", err)
	}
	t.Cleanup(func() {
		if res.DestDir != "" {
			_ = os.Remove(filepath.Join(res.DestDir, uniqueName))
		}
	})
	if res.ProfileID != "p-quick" || res.PeerID != "quick:p-quick" || res.DestDir == "" {
		t.Fatalf("unexpected QuickSendResult: %+v", res)
	}
	wantDir := resolveTargetDownloadsDir(tunnel.LocalFileRoots())
	if wantDir != "" && res.DestDir != wantDir {
		t.Fatalf("expected Downloads dir %q, got %q", wantDir, res.DestDir)
	}

	deadline := time.Now().Add(8 * time.Second)
	var finalTask tunnel.FileTransferTask
	for time.Now().Before(deadline) {
		for _, task := range app.ListFileTransfers() {
			if task.ID == res.Task.ID {
				finalTask = task
				break
			}
		}
		if finalTask.Status == "done" || finalTask.Status == "failed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finalTask.Status != "done" {
		t.Fatalf("expected quick send task status=done, got %+v", finalTask)
	}

	// Verify shared tunnel slot reused original session and returned holderQuickSend back to 0 (standby).
	deadlineHolders := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadlineHolders) {
		app.clientMu.Lock()
		slot := app.sharedTunnels["p-quick"]
		holders := sharedTunnelHolder(0)
		sameSess := false
		if slot != nil {
			holders = slot.holders
			sameSess = slot.sess == sess
		}
		app.clientMu.Unlock()
		if sameSess && holders == 0 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	app.clientMu.Lock()
	slot := app.sharedTunnels["p-quick"]
	app.clientMu.Unlock()
	t.Fatalf("expected quick-send to reuse standby session and release holder back to 0, slot=%+v", slot)
}

func TestQuickSendAndStandaloneFileTransferReuseControlledPeer(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("named pipe test requires Windows")
	}
	stateDir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = stateDir
	pipeName := `\\.\pipe\ldq-test-controlled-quick-send-` + strconv.FormatInt(time.Now().UnixNano(), 10)

	cliFP1 := "1111111111111111111111111111111111111111111111111111111111111111"
	cliFP2 := "2222222222222222222222222222222222222222222222222222222222222222"
	hostFP2 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	handler := &mockFilePipeHandler{
		peers: []tunnel.FilePeerSummary{
			{PeerID: "host:CTRL01", Mode: "controlled", Name: "我的平板", Fingerprint: cliFP1},
			{PeerID: "host:CTRL02", Mode: "controlled", Name: "Mac云电脑", Fingerprint: cliFP2},
		},
		authClients: []tunnel.AuthorizedClientInfo{
			{Fingerprint: cliFP2, PeerHostFingerprint: hostFP2},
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

	profDirectCliMatch := RemoteHostProfile{
		ID:                    "p-ctrl-1",
		Name:                  "我的平板",
		TransportMode:         TransportP2PFirst,
		TunnelRoom:            "room-1",
		TunnelToken:           "tok-1",
		PeerClientFingerprint: cliFP1,
	}
	profLegacyAuthMatch := RemoteHostProfile{
		ID:                  "p-ctrl-2",
		Name:                "Mac云电脑",
		TransportMode:       TransportP2PFirst,
		TunnelRoom:          "room-2",
		TunnelToken:         "tok-2",
		PeerCertFingerprint: hostFP2,
	}
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	if err := saveRemoteProfilesAtomic(profilesPath, []RemoteHostProfile{profDirectCliMatch, profLegacyAuthMatch}); err != nil {
		t.Fatalf("saveRemoteProfilesAtomic: %v", err)
	}

	app.hostStateMu.Lock()
	app.hostStatuses = map[string]RemoteHostLiveStatus{
		"p-ctrl-1": {ProfileID: "p-ctrl-1", Online: true, Probed: true, ControlDenied: true, IdleAccessDenied: true},
		"p-ctrl-2": {ProfileID: "p-ctrl-2", Online: true, Probed: true, IdleAccessDenied: true},
	}
	app.hostStateMu.Unlock()

	srcFile := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(srcFile, []byte("png"), 0600); err != nil {
		t.Fatalf("write srcFile: %v", err)
	}

	res1, err := app.QuickSendFilesToProfile("p-ctrl-1", []string{srcFile})
	if err != nil {
		t.Fatalf("QuickSendFilesToProfile(p-ctrl-1) failed: %v", err)
	}
	if res1.PeerID != "host:CTRL01" || res1.RouteLabel != "当前远控" || res1.DestDir != "/storage/emulated/0/Download" {
		t.Fatalf("unexpected QuickSendResult for p-ctrl-1: %+v", res1)
	}
	handler.mu.Lock()
	lastReq := handler.lastReq
	handler.mu.Unlock()
	if lastReq.FileReq == nil || lastReq.FileReq.SourceBridgeAddr == "" || lastReq.FileReq.SourceBridgeToken == "" {
		t.Fatalf("expected SourceBridgeAddr and SourceBridgeToken populated on FilePipeRequest, got %+v", lastReq.FileReq)
	}
	app.closeLocalFileSourceBridge()
	peerID1, err := app.ConnectRemoteFileTransfer("p-ctrl-1")
	if err != nil || peerID1 != "host:CTRL01" {
		t.Fatalf("expected ConnectRemoteFileTransfer(p-ctrl-1) = host:CTRL01, got %q err=%v", peerID1, err)
	}

	res2, err := app.QuickSendFilesToProfile("p-ctrl-2", []string{srcFile})
	if err != nil {
		t.Fatalf("QuickSendFilesToProfile(p-ctrl-2) failed: %v", err)
	}
	if res2.PeerID != "host:CTRL02" {
		t.Fatalf("unexpected QuickSendResult for p-ctrl-2: %+v", res2)
	}

	// Once peer stops controlling this host, idleAccessDenied / controlDenied blocks both again.
	handler.mu.Lock()
	handler.peers = nil
	handler.mu.Unlock()

	if _, err := app.QuickSendFilesToProfile("p-ctrl-1", []string{srcFile}); err == nil {
		t.Fatalf("expected QuickSendFilesToProfile(p-ctrl-1) blocked when no longer controlling")
	}
	if _, err := app.QuickSendFilesToProfile("p-ctrl-2", []string{srcFile}); err == nil {
		t.Fatalf("expected QuickSendFilesToProfile(p-ctrl-2) blocked when no longer controlling")
	}
	if _, err := app.ConnectRemoteFileTransfer("p-ctrl-2"); err == nil {
		t.Fatalf("expected ConnectRemoteFileTransfer(p-ctrl-2) blocked when no longer controlling")
	}
}
