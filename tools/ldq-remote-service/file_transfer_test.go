package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestResolveSafeTargetInDirAndConflictPolicy(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "dest")
	if err := os.MkdirAll(dest, 0755); err != nil {
		t.Fatal(err)
	}

	okPath, err := resolveSafeTargetInDir(dest, "sub/hello.txt")
	if err != nil {
		t.Fatalf("unexpected error for safe path: %v", err)
	}
	want := filepath.Join(dest, "sub", "hello.txt")
	if okPath != want {
		t.Fatalf("got %q, want %q", okPath, want)
	}

	badInputs := []string{
		"",
		"../escape.txt",
		"sub/../../escape.txt",
		"C:secret.txt",
		"bad*name.txt",
		`..\win_escape.txt`,
	}
	for _, bad := range badInputs {
		if got, rErr := resolveSafeTargetInDir(dest, bad); rErr == nil {
			t.Fatalf("expected error for unsafe relPath %q, got %q", bad, got)
		}
	}

	// Conflict resolution tests
	existing := filepath.Join(dest, "alpha.txt")
	if err := os.WriteFile(existing, []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}
	pRename, skip, ow, err := resolveConflictPath(existing, FileConflictRename)
	if err != nil || skip || ow || filepath.Base(pRename) != "alpha (1).txt" {
		t.Fatalf("rename mismatch: path=%q skip=%v ow=%v err=%v", pRename, skip, ow, err)
	}
	_, skip, ow, err = resolveConflictPath(existing, FileConflictSkip)
	if err != nil || !skip || ow {
		t.Fatalf("skip mismatch: skip=%v ow=%v err=%v", skip, ow, err)
	}
	pOw, skip, ow, err := resolveConflictPath(existing, FileConflictOverwrite)
	if err != nil || skip || !ow || pOw != existing {
		t.Fatalf("overwrite mismatch: path=%q skip=%v ow=%v err=%v", pOw, skip, ow, err)
	}

	// Dotfile auto-rename
	dot := filepath.Join(dest, ".env")
	if err := os.WriteFile(dot, []byte("k=v"), 0644); err != nil {
		t.Fatal(err)
	}
	dotRename, _, _, err := resolveConflictPath(dot, FileConflictRename)
	if err != nil || filepath.Base(dotRename) != ".env (1)" {
		t.Fatalf("dotfile rename mismatch: %q err=%v", dotRename, err)
	}
}

func TestLocalFileRootsAndDirListing(t *testing.T) {
	roots := LocalFileRoots()
	t.Logf("local roots defaultDrop=%q shortcuts/drives=%+v", roots.DefaultDropDir, roots.Roots)
	if roots.OS == "" || roots.DefaultDropDir == "" || len(roots.Roots) == 0 {
		t.Fatalf("unexpected local roots: %+v", roots)
	}
	for _, r := range roots.Roots {
		if r.Kind == "shortcut" && strings.TrimSpace(r.Path) != "" {
			if st, statErr := os.Stat(r.Path); statErr != nil || !st.IsDir() {
				t.Fatalf("shortcut root %q -> %q is not an existing dir: %v", r.Name, r.Path, statErr)
			}
		}
	}
	overview, err := LocalListDir("", false)
	if err != nil {
		t.Fatalf("LocalListDir(\"\"): %v", err)
	}
	if len(overview.Entries) == 0 {
		t.Fatalf("expected non-empty root overview entries")
	}

	dir := t.TempDir()
	created, err := LocalMkdir(dir, "新建测试")
	if err != nil || !created.IsDir || created.Name != "新建测试" {
		t.Fatalf("LocalMkdir: %+v err=%v", created, err)
	}
	renamed, err := LocalRename(created.Path, "重命名目录")
	if err != nil || renamed.Name != "重命名目录" {
		t.Fatalf("LocalRename: %+v err=%v", renamed, err)
	}
	deleted, err := LocalDelete([]string{renamed.Path})
	if err != nil || deleted != 1 {
		t.Fatalf("LocalDelete: deleted=%d err=%v", deleted, err)
	}
}

func waitTransferFinished(t *testing.T, listFn func() []FileTransferTask, taskID string, timeout time.Duration) FileTransferTask {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last FileTransferTask
	for time.Now().Before(deadline) {
		for _, item := range listFn() {
			if item.ID == taskID {
				last = item
				if item.Status == "done" || item.Status == "failed" || item.Status == "canceled" {
					return item
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("transfer %s timed out; last=%+v", taskID, last)
	return last
}

func TestBidirectionalFileTransferWithHostAndPortForwardCoexistence(t *testing.T) {
	var tok [12]byte
	_, _ = rand.Read(tok[:])
	token := hex.EncodeToString(tok[:])
	room := "ft-room-" + token[:6]

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: token})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(srvCtx) }()
	relayAddr := srv.Addr().String()

	// Keep a dummy RDP target open so opening one localPort connection puts HostService in RemoteControlled state.
	hostTargetPort, stopHostTarget := startTCPEchoServer(t, "rdp:")
	defer stopHostTarget()
	ctrlEchoPort, stopCtrlEcho := startTCPEchoServer(t, "ctrl:")
	defer stopCtrlEcho()
	revRemotePort := reserveFreeTCPPort(t)
	if _, reserved := isHostReservedReversePort(revRemotePort); reserved {
		revRemotePort = reserveFreeTCPPort(t)
	}

	hostStateDir := filepath.Join(t.TempDir(), "host")
	clientStateDir := filepath.Join(t.TempDir(), "client")

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          relayAddr,
		Room:                room,
		Token:               token,
		TargetAddr:          "127.0.0.1:" + strconv.Itoa(hostTargetPort),
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		BindIP:              "127.0.0.1",
		StateDir:            hostStateDir,
		AutoPinClients:      true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(srvCtx) }()
	time.Sleep(150 * time.Millisecond)

	fwdHub := NewPortForwardHub([]PortForwardRule{
		{ID: "rev-coexist", Direction: PortForwardReverse, Enabled: true, LocalPort: ctrlEchoPort, RemotePort: revRemotePort},
	})
	defer fwdHub.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:  relayAddr,
		Room:        room,
		Token:       token,
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: clientStateDir,
		ForwardHub:  fwdHub,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer sess.Close()

	// Verify PortForwardHub reverse mapping works alongside ClientSession.acceptIncomingStreamsLoop.
	waitRuleActive(t, fwdHub.Statuses, "rev-coexist", true)
	assertTCPEchoRoundTrip(t, revRemotePort, "coexist-ok", "ctrl:")

	// Open one session TCP stream so HostService transitions into IsRemoteControlled() == true
	// and sets filePeer.remoteControl = true.
	rdpConn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(sess.LocalPort()), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local RDP proxy: %v", err)
	}
	defer rdpConn.Close()
	_, _ = rdpConn.Write([]byte("ping"))
	var rdpEchoBuf [8]byte
	if _, err := io.ReadFull(rdpConn, rdpEchoBuf[:]); err != nil {
		t.Fatalf("read rdp echo: %v", err)
	}

	redactedPipe := NewRedactedStatusPipeHandler(hostSvc)
	deadlinePeers := time.Now().Add(3 * time.Second)
	var peersResp PipeResponse
	for time.Now().Before(deadlinePeers) {
		peersResp = redactedPipe.HandleControlPipeRequest(PipeRequest{Action: PipeActionFilePeers})
		if peersResp.OK && peersResp.FileResp != nil && len(peersResp.FileResp.Peers) > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !peersResp.OK || peersResp.FileResp == nil || len(peersResp.FileResp.Peers) == 0 {
		t.Fatalf("expected active file peer on controlled host, got %+v", peersResp)
	}
	hostPeerID := peersResp.FileResp.Peers[0].PeerID

	hub := sess.FileHub()
	if hub == nil {
		t.Fatal("sess.FileHub() is nil")
	}

	// Prepare temp directories on both sides.
	hostWorkspace := filepath.Join(t.TempDir(), "host-work")
	ctrlWorkspace := filepath.Join(t.TempDir(), "ctrl-work")
	if err := os.MkdirAll(hostWorkspace, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ctrlWorkspace, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. Controller RPCs -> Host FS (Mkdir / List / Rename / Delete)
	mkEnt, err := hub.RemoteMkdir(ctx, hostWorkspace, "ctrl-created")
	if err != nil || !mkEnt.IsDir {
		t.Fatalf("RemoteMkdir: %+v err=%v", mkEnt, err)
	}
	renEnt, err := hub.RemoteRename(ctx, mkEnt.Path, "ctrl-renamed")
	if err != nil || renEnt.Name != "ctrl-renamed" {
		t.Fatalf("RemoteRename: %+v err=%v", renEnt, err)
	}
	lst, err := hub.RemoteListDir(ctx, hostWorkspace, false)
	if err != nil || len(lst.Entries) != 1 || lst.Entries[0].Name != "ctrl-renamed" {
		t.Fatalf("RemoteListDir: %+v err=%v", lst, err)
	}
	if delCnt, dErr := hub.RemoteDelete(ctx, []string{renEnt.Path}); dErr != nil || delCnt != 1 {
		t.Fatalf("RemoteDelete: cnt=%d err=%v", delCnt, dErr)
	}

	// 2. Controller Upload (PUSH) nested folder + empty dir + 0-byte file -> Host
	srcBundle := filepath.Join(ctrlWorkspace, "bundle")
	emptySub := filepath.Join(srcBundle, "empty_sub")
	nestedSub := filepath.Join(srcBundle, "nested")
	if err := os.MkdirAll(emptySub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nestedSub, 0755); err != nil {
		t.Fatal(err)
	}
	payloadA := bytes.Repeat([]byte("LDQ-FILE-UPLOAD-"), 8192)
	fileA := filepath.Join(srcBundle, "alpha.bin")
	fileEmpty := filepath.Join(nestedSub, "zero.txt")
	if err := os.WriteFile(fileA, payloadA, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileEmpty, nil, 0644); err != nil {
		t.Fatal(err)
	}
	fixedTime := time.Date(2025, 6, 15, 10, 30, 0, 0, time.UTC)
	_ = os.Chtimes(fileA, fixedTime, fixedTime)

	upTask, err := hub.StartUpload("client:test", "Host", []string{srcBundle}, hostWorkspace, FileConflictRename)
	if err != nil {
		t.Fatalf("StartUpload: %v", err)
	}
	upDone := waitTransferFinished(t, hub.ListTransfers, upTask.ID, 10*time.Second)
	if upDone.Status != "done" || upDone.TotalBytes != int64(len(payloadA)) || upDone.DoneFiles != 2 {
		t.Fatalf("unexpected upload result: %+v", upDone)
	}

	gotA, err := os.ReadFile(filepath.Join(hostWorkspace, "bundle", "alpha.bin"))
	if err != nil || !bytes.Equal(gotA, payloadA) {
		t.Fatalf("uploaded alpha.bin mismatch: err=%v len=%d", err, len(gotA))
	}
	if stEmptySub, err := os.Stat(filepath.Join(hostWorkspace, "bundle", "empty_sub")); err != nil || !stEmptySub.IsDir() {
		t.Fatalf("expected empty_sub dir on host: err=%v", err)
	}
	if stZero, err := os.Stat(filepath.Join(hostWorkspace, "bundle", "nested", "zero.txt")); err != nil || stZero.Size() != 0 {
		t.Fatalf("expected zero.txt on host: err=%v", err)
	}
	if stA, err := os.Stat(filepath.Join(hostWorkspace, "bundle", "alpha.bin")); err != nil || stA.ModTime().Unix() != fixedTime.Unix() {
		t.Fatalf("expected mtime preserved: got=%v want=%v err=%v", stA.ModTime(), fixedTime, err)
	}

	// 3. Upload conflict policies: rename, skip, overwrite
	if err := os.WriteFile(fileA, []byte("v2-conflict"), 0644); err != nil {
		t.Fatal(err)
	}
	upRenameTask, err := hub.StartUpload("client:test", "Host", []string{fileA}, filepath.Join(hostWorkspace, "bundle"), FileConflictRename)
	if err != nil {
		t.Fatal(err)
	}
	if res := waitTransferFinished(t, hub.ListTransfers, upRenameTask.ID, 10*time.Second); res.Status != "done" {
		t.Fatalf("conflict rename failed: %+v", res)
	}
	if gotCopy, err := os.ReadFile(filepath.Join(hostWorkspace, "bundle", "alpha (1).bin")); err != nil || string(gotCopy) != "v2-conflict" {
		t.Fatalf("expected alpha (1).bin with v2 content, got %q err=%v", string(gotCopy), err)
	}

	upSkipTask, _ := hub.StartUpload("client:test", "Host", []string{fileA}, filepath.Join(hostWorkspace, "bundle"), FileConflictSkip)
	if res := waitTransferFinished(t, hub.ListTransfers, upSkipTask.ID, 10*time.Second); res.Status != "done" || res.SkippedFiles != 1 {
		t.Fatalf("expected skip result, got %+v", res)
	}

	upOwTask, _ := hub.StartUpload("client:test", "Host", []string{fileA}, filepath.Join(hostWorkspace, "bundle"), FileConflictOverwrite)
	if res := waitTransferFinished(t, hub.ListTransfers, upOwTask.ID, 10*time.Second); res.Status != "done" {
		t.Fatalf("overwrite failed: %+v", res)
	}
	if gotOw, err := os.ReadFile(filepath.Join(hostWorkspace, "bundle", "alpha.bin")); err != nil || string(gotOw) != "v2-conflict" {
		t.Fatalf("expected overwritten alpha.bin, got %q err=%v", string(gotOw), err)
	}

	// 4. Controller Download (PULL) nested folder back from Host -> Ctrl
	dlDest := filepath.Join(ctrlWorkspace, "downloaded")
	dlTask, err := hub.StartDownload("client:test", "Host", []string{filepath.Join(hostWorkspace, "bundle")}, dlDest, FileConflictRename)
	if err != nil {
		t.Fatalf("StartDownload: %v", err)
	}
	if res := waitTransferFinished(t, hub.ListTransfers, dlTask.ID, 10*time.Second); res.Status != "done" {
		t.Fatalf("download failed: %+v", res)
	}
	if gotDl, err := os.ReadFile(filepath.Join(dlDest, "bundle", "alpha (1).bin")); err != nil || string(gotDl) != "v2-conflict" {
		t.Fatalf("downloaded alpha (1).bin mismatch: %q err=%v", string(gotDl), err)
	}

	// 5. Host -> Controller via Redacted Status Named Pipe RPC (non-admin simulation)
	pipeList := redactedPipe.HandleControlPipeRequest(PipeRequest{
		Action:  PipeActionFileList,
		FileReq: &FilePipeRequest{PeerID: hostPeerID, Path: ctrlWorkspace},
	})
	if !pipeList.OK || pipeList.FileResp == nil || pipeList.FileResp.List == nil || len(pipeList.FileResp.List.Entries) == 0 {
		t.Fatalf("host pipe list ctrl workspace failed: %+v", pipeList)
	}

	// Host pushes a new file directly onto Controller's workspace
	hostOutFile := filepath.Join(hostWorkspace, "from-host.txt")
	if err := os.WriteFile(hostOutFile, []byte("hello-from-controlled-pc"), 0644); err != nil {
		t.Fatal(err)
	}
	hostUpResp := redactedPipe.HandleControlPipeRequest(PipeRequest{
		Action:        PipeActionFileStartTransfer,
		FileDirection: "upload",
		FileReq: &FilePipeRequest{
			PeerID:         hostPeerID,
			Paths:          []string{hostOutFile},
			DestDir:        ctrlWorkspace,
			ConflictPolicy: FileConflictRename,
		},
	})
	if !hostUpResp.OK || hostUpResp.FileResp == nil || hostUpResp.FileResp.Task == nil {
		t.Fatalf("host pipe start upload failed: %+v", hostUpResp)
	}
	hostTaskDone := waitTransferFinished(t, func() []FileTransferTask {
		r := redactedPipe.HandleControlPipeRequest(PipeRequest{Action: PipeActionFileTransfers})
		if r.FileResp != nil {
			return r.FileResp.Tasks
		}
		return nil
	}, hostUpResp.FileResp.Task.ID, 10*time.Second)
	if hostTaskDone.Status != "done" {
		t.Fatalf("host->ctrl upload failed: %+v", hostTaskDone)
	}
	if gotCtrl, err := os.ReadFile(filepath.Join(ctrlWorkspace, "from-host.txt")); err != nil || string(gotCtrl) != "hello-from-controlled-pc" {
		t.Fatalf("ctrl received host file mismatch: %q err=%v", string(gotCtrl), err)
	}

	// Host downloads from Controller via PULL
	hostDlDest := filepath.Join(hostWorkspace, "pulled-by-host")
	hostDlResp := redactedPipe.HandleControlPipeRequest(PipeRequest{
		Action:        PipeActionFileStartTransfer,
		FileDirection: "download",
		FileReq: &FilePipeRequest{
			PeerID:         hostPeerID,
			Paths:          []string{filepath.Join(ctrlWorkspace, "bundle", "alpha.bin")},
			DestDir:        hostDlDest,
			ConflictPolicy: FileConflictOverwrite,
		},
	})
	if !hostDlResp.OK || hostDlResp.FileResp == nil || hostDlResp.FileResp.Task == nil {
		t.Fatalf("host pipe start download failed: %+v", hostDlResp)
	}
	hostDlDone := waitTransferFinished(t, func() []FileTransferTask {
		r := redactedPipe.HandleControlPipeRequest(PipeRequest{Action: PipeActionFileTransfers})
		if r.FileResp != nil {
			return r.FileResp.Tasks
		}
		return nil
	}, hostDlResp.FileResp.Task.ID, 10*time.Second)
	if hostDlDone.Status != "done" {
		t.Fatalf("host download failed: %+v", hostDlDone)
	}

	// 6. Cancel large transfer mid-flight & verify no .ldqpart temp files remain
	bigSrc := filepath.Join(ctrlWorkspace, "huge.bin")
	bigData := make([]byte, 32*1024*1024)
	if err := os.WriteFile(bigSrc, bigData, 0644); err != nil {
		t.Fatal(err)
	}
	cancelDest := filepath.Join(hostWorkspace, "cancel-dest")
	if err := os.MkdirAll(cancelDest, 0755); err != nil {
		t.Fatal(err)
	}
	cancelTask, err := hub.StartUpload("client:test", "Host", []string{bigSrc}, cancelDest, FileConflictRename)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	hub.CancelTransfer(cancelTask.ID)
	cancelDone := waitTransferFinished(t, hub.ListTransfers, cancelTask.ID, 5*time.Second)
	if cancelDone.Status != "canceled" && cancelDone.Status != "done" {
		t.Fatalf("expected canceled (or fast done on loopback), got %+v", cancelDone)
	}
	// Give receiver goroutine a moment to unlink .ldqpart on stream reset.
	time.Sleep(150 * time.Millisecond)
	if ents, err := os.ReadDir(cancelDest); err == nil {
		for _, de := range ents {
			if strings.Contains(de.Name(), ".ldqpart.") {
				t.Fatalf("unexpected lingering temp part file after cancel: %s", de.Name())
			}
		}
	}

	// Ensure PortForwardHub reverse tunnel stayed completely healthy after heavy file transfers.
	assertTCPEchoRoundTrip(t, revRemotePort, "after-files-ok", "ctrl:")
	if errors.Is(ErrFileTransferUnsupported, ErrFilePermissionDenied) {
		t.Fatal("sentinel errors collided")
	}
}

func TestHostFilePeersSurviveAuxiliaryConnCloseAndPreferRemoteControl(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const (
		room      = "file-peer-multi-conn-room"
		roomToken = "file-peer-multi-conn-tok"
		srvToken  = "file-peer-multi-conn-srv-tok"
	)

	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      srvToken,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(ctx) }()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				_, _ = nc.Write([]byte("ok"))
				_, _ = io.Copy(io.Discard, nc)
			}(c)
		}
	}()

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "multi-conn-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:   srv.Addr().String(),
		Room:         room,
		Token:        roomToken,
		ServerToken:  srvToken,
		TargetAddr:   echoLn.Addr().String(),
		BindIP:       "127.0.0.1",
		StateDir:     hostDir,
		AllowClients: []string{cliID.Fingerprint},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	sessPrimary, err := StartClient(ctx, ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        room,
		Token:       roomToken,
		ServerToken: srvToken,
		Mode:        ModeP2P,
		BindIP:      "127.0.0.1",
		IdentityDir: cliDir,
	})
	if err != nil {
		t.Fatalf("StartClient primary: %v", err)
	}
	defer sessPrimary.Close()

	// Promote sessPrimary into remoteControl=true via RDP TCP stream.
	rdpConn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(sessPrimary.LocalPort()), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local RDP proxy: %v", err)
	}
	defer rdpConn.Close()
	var okBuf [2]byte
	if _, err := io.ReadFull(rdpConn, okBuf[:]); err != nil {
		t.Fatalf("read rdp banner: %v", err)
	}

	// Open a second auxiliary/idle connection sharing the exact same client fingerprint,
	// without attaching a usable FileHub to it.
	sessAux, err := StartClient(ctx, ClientConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        room,
		Token:       roomToken,
		ServerToken: srvToken,
		Mode:        ModeRelay,
		IdleStandby: true,
		BindIP:      "127.0.0.1",
		IdentityDir: cliDir,
	})
	if err != nil {
		t.Fatalf("StartClient aux: %v", err)
	}
	sessAux.SetFileHub(nil)

	ctrlDir := t.TempDir()
	probeFile := filepath.Join(ctrlDir, "from-primary.txt")
	if err := os.WriteFile(probeFile, []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}

	pipeHandler := NewRedactedStatusPipeHandler(hostSvc)

	// Wait until both connections are registered on hostSvc, then verify:
	// 1. ActiveFilePeers deduplicates to 1 entry;
	// 2. Host reverse file listing selects sessPrimary (with remoteControl=true & FileHub) over sessAux.
	deadline := time.Now().Add(3 * time.Second)
	for {
		hostSvc.filePeersMu.Lock()
		nPeers := len(hostSvc.filePeers)
		hostSvc.filePeersMu.Unlock()
		if nPeers >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	hostSvc.filePeersMu.Lock()
	nPeers := len(hostSvc.filePeers)
	hostSvc.filePeersMu.Unlock()
	if nPeers < 2 {
		t.Fatalf("expected >= 2 tracked hostFilePeer connections for same fingerprint, got %d", nPeers)
	}

	peersResp := pipeHandler.HandleControlPipeRequest(PipeRequest{Action: PipeActionFilePeers})
	if !peersResp.OK || peersResp.FileResp == nil || len(peersResp.FileResp.Peers) != 1 {
		t.Fatalf("expected exactly 1 deduplicated ActiveFilePeer, got %+v", peersResp)
	}
	peerID := peersResp.FileResp.Peers[0].PeerID

	listResp := pipeHandler.HandleControlPipeRequest(PipeRequest{
		Action: PipeActionFileList,
		FileReq: &FilePipeRequest{
			PeerID: peerID,
			Path:   ctrlDir,
		},
	})
	if !listResp.OK || listResp.FileResp == nil || listResp.FileResp.List == nil || len(listResp.FileResp.List.Entries) != 1 {
		t.Fatalf("expected host reverse list to route over remote-controlled primary conn, got %+v", listResp)
	}

	// Close the auxiliary connection and verify the active primary peer survives.
	_ = sessAux.Close()
	deadlineGone := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadlineGone) {
		hostSvc.filePeersMu.Lock()
		curN := len(hostSvc.filePeers)
		hostSvc.filePeersMu.Unlock()
		if curN == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	peersAfterAux := pipeHandler.HandleControlPipeRequest(PipeRequest{Action: PipeActionFilePeers})
	if !peersAfterAux.OK || peersAfterAux.FileResp == nil || len(peersAfterAux.FileResp.Peers) != 1 {
		t.Fatalf("expected primary ActiveFilePeer to survive auxiliary conn close, got %+v", peersAfterAux)
	}
	listAfterAux := pipeHandler.HandleControlPipeRequest(PipeRequest{
		Action: PipeActionFileList,
		FileReq: &FilePipeRequest{
			PeerID: peerID,
			Path:   ctrlDir,
		},
	})
	if !listAfterAux.OK || listAfterAux.FileResp == nil || listAfterAux.FileResp.List == nil || len(listAfterAux.FileResp.List.Entries) != 1 {
		t.Fatalf("expected host reverse list to still succeed after auxiliary conn close, got %+v", listAfterAux)
	}
}
