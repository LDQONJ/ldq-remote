//go:build darwin

package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNormalizeAgentSessionType(t *testing.T) {
	if got := normalizeAgentSessionType("LoginWindow", 502); got != "LoginWindow" {
		t.Fatalf("explicit LoginWindow = %q, want LoginWindow", got)
	}
	if got := normalizeAgentSessionType("aqua", 0); got != "Aqua" {
		t.Fatalf("explicit Aqua = %q, want Aqua", got)
	}
	if got := normalizeAgentSessionType("", 0); got != "LoginWindow" {
		t.Fatalf("uid 0 fallback = %q, want LoginWindow", got)
	}
	if got := normalizeAgentSessionType("", 502); got != "Aqua" {
		t.Fatalf("uid 502 fallback = %q, want Aqua", got)
	}
}

func TestAgentLogForwarderBuffersAndStreams(t *testing.T) {
	var rawBuf bytes.Buffer
	fwd := newAgentLogForwarder(&rawBuf)
	_, _ = fwd.Write([]byte("[session-agent] boot\r\n[vdd] partial"))
	_, _ = fwd.Write([]byte(" line\n"))

	var mu sync.Mutex
	var got []string
	ctx, cancel := context.WithCancel(context.Background())
	detach := fwd.attach(ctx, 502, "Aqua", func(msg bridgeAgentMsg) error {
		if msg.Type == "log" {
			mu.Lock()
			got = append(got, msg.Line)
			mu.Unlock()
		}
		return nil
	})

	_, _ = fwd.Write([]byte("[session] ScreenCaptureKit started\n"))
	detach()
	cancel()

	want := []string{
		"[session-agent] boot",
		"[vdd] partial line",
		"[session] ScreenCaptureKit started",
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("forwarded lines = %#v, want %#v", got, want)
	}
}

func TestResolveDarwinAquaSessionAgentExePrefersAppBundle(t *testing.T) {
	appMacOS := filepath.Join(t.TempDir(), "LDQ远程.app", "Contents", "MacOS")
	if err := os.MkdirAll(appMacOS, 0o755); err != nil {
		t.Fatal(err)
	}
	desktopExe := filepath.Join(appMacOS, "ldq-remote")
	svcExe := filepath.Join(appMacOS, "ldq-remote-service")
	if err := os.WriteFile(desktopExe, []byte("desktop"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svcExe, []byte("service"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := resolveDarwinAquaSessionAgentExe(appMacOS, "/Library/Application Support/ldq-remote/bin/ldq-remote-service")
	if got != desktopExe {
		t.Fatalf("resolveDarwinAquaSessionAgentExe = %q, want %q", got, desktopExe)
	}

	_ = os.Remove(desktopExe)
	gotFallback := resolveDarwinAquaSessionAgentExe(appMacOS, "/Library/Application Support/ldq-remote/bin/ldq-remote-service")
	if gotFallback != svcExe {
		t.Fatalf("resolveDarwinAquaSessionAgentExe without ldq-remote = %q, want %q", gotFallback, svcExe)
	}
}

func TestDarwinAgentFileServerEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	uid := uint32(os.Getuid())
	srv, err := startDarwinAgentFileServerWithOpts(ctx, uid, true)
	if err != nil {
		t.Fatalf("startDarwinAgentFileServerWithOpts: %v", err)
	}
	defer srv.Close()

	if len(srv.SocketPath()) > 96 {
		t.Fatalf("file bridge socket path exceeds safe sun_path limit: %d (%s)", len(srv.SocketPath()), srv.SocketPath())
	}

	tmpDir := t.TempDir()
	agent := &connectedBridgeAgent{
		uid:            uid,
		fileSocketPath: srv.SocketPath(),
		fileAuthToken:  srv.Token(),
	}

	// 1) Invalid token must be rejected cleanly.
	badAgent := &connectedBridgeAgent{
		uid:            uid,
		fileSocketPath: srv.SocketPath(),
		fileAuthToken:  "deadbeef",
	}
	badConn, err := dialDarwinAquaFileAgent(badAgent, "ctrl", "BadPeer")
	if err != nil {
		t.Fatalf("dial badAgent: %v", err)
	}
	_ = writeFramedJSON(badConn, fileCtrlReqMsg, fileCtrlRequest{Op: "list", Path: tmpDir})
	if _, _, rErr := readFramedPacket(badConn); rErr == nil {
		_ = badConn.Close()
		t.Fatalf("expected invalid token connection to be closed")
	}
	_ = badConn.Close()

	// 2) Ctrl RPC: mkdir + list + rename.
	callCtrl := func(req fileCtrlRequest) fileCtrlResponse {
		t.Helper()
		c, dErr := dialDarwinAquaFileAgent(agent, "ctrl", "TestPeer")
		if dErr != nil {
			t.Fatalf("dialDarwinAquaFileAgent(ctrl): %v", dErr)
		}
		defer c.Close()
		if !writeFramedJSON(c, fileCtrlReqMsg, req) {
			t.Fatalf("writeFramedJSON req failed")
		}
		mt, raw, rErr := readFramedPacket(c)
		if rErr != nil || mt != fileCtrlRespMsg {
			t.Fatalf("readFramedPacket resp: mt=%d err=%v", mt, rErr)
		}
		var resp fileCtrlResponse
		if uErr := json.Unmarshal(raw, &resp); uErr != nil {
			t.Fatalf("unmarshal resp: %v", uErr)
		}
		return resp
	}

	mkResp := callCtrl(fileCtrlRequest{Op: "mkdir", ParentPath: tmpDir, Name: "alpha"})
	if !mkResp.OK || mkResp.Entry == nil || mkResp.Entry.Name != "alpha" {
		t.Fatalf("mkdir resp = %+v", mkResp)
	}

	listResp := callCtrl(fileCtrlRequest{Op: "list", Path: tmpDir})
	if !listResp.OK || listResp.List == nil || len(listResp.List.Entries) != 1 || listResp.List.Entries[0].Name != "alpha" {
		t.Fatalf("list resp = %+v", listResp)
	}

	// 3) Data stream: push a file, then pull it back and verify byte-for-byte equality.
	payload := []byte("hello darwin aqua file bridge!\n0123456789")
	pushConn, err := dialDarwinAquaFileAgent(agent, "data", "TestPeer")
	if err != nil {
		t.Fatalf("dial push: %v", err)
	}
	if err := writeAll(pushConn, []byte{fileDataModePush}); err != nil {
		t.Fatalf("write push mode: %v", err)
	}
	if !writeFramedJSON(pushConn, fileDataPushHdrMsg, filePushHeader{
		TransferID:     "tx-1",
		DestDir:        tmpDir,
		RelPath:        "alpha/sample.txt",
		Size:           int64(len(payload)),
		ConflictPolicy: FileConflictOverwrite,
	}) {
		t.Fatalf("write push hdr failed")
	}
	mt, ackRaw, err := readFramedPacket(pushConn)
	if err != nil || mt != fileDataPushAckMsg {
		t.Fatalf("read push ack: mt=%d err=%v", mt, err)
	}
	var pushAck filePushAck
	if err := json.Unmarshal(ackRaw, &pushAck); err != nil || !pushAck.OK {
		t.Fatalf("push ack = %+v err=%v", pushAck, err)
	}
	if err := writeAll(pushConn, payload); err != nil {
		t.Fatalf("write push payload: %v", err)
	}
	mt, commitRaw, err := readFramedPacket(pushConn)
	_ = pushConn.Close()
	if err != nil || mt != fileDataPushCommitMsg {
		t.Fatalf("read push commit: mt=%d err=%v", mt, err)
	}
	var commit filePushCommit
	if err := json.Unmarshal(commitRaw, &commit); err != nil || !commit.OK || commit.BytesWritten != int64(len(payload)) {
		t.Fatalf("push commit = %+v err=%v", commit, err)
	}

	pullConn, err := dialDarwinAquaFileAgent(agent, "data", "TestPeer")
	if err != nil {
		t.Fatalf("dial pull: %v", err)
	}
	defer pullConn.Close()
	if err := writeAll(pullConn, []byte{fileDataModePull}); err != nil {
		t.Fatalf("write pull mode: %v", err)
	}
	if !writeFramedJSON(pullConn, fileDataPullHdrMsg, filePullHeader{
		TransferID: "tx-2",
		SrcPath:    filepath.Join(tmpDir, "alpha", "sample.txt"),
	}) {
		t.Fatalf("write pull hdr failed")
	}
	mt, pullAckRaw, err := readFramedPacket(pullConn)
	if err != nil || mt != fileDataPullAckMsg {
		t.Fatalf("read pull ack: mt=%d err=%v", mt, err)
	}
	var pullAck filePullAck
	if err := json.Unmarshal(pullAckRaw, &pullAck); err != nil || !pullAck.OK || pullAck.Length != int64(len(payload)) {
		t.Fatalf("pull ack = %+v err=%v", pullAck, err)
	}
	gotBytes, err := io.ReadAll(io.LimitReader(pullConn, pullAck.Length))
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("pulled bytes = %q err=%v, want %q", gotBytes, err, payload)
	}
}

func TestDarwinFilePermissionPromptThrottleAndHint(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("prompt throttle test runs in non-root user context")
	}
	hint := darwinFilePermissionHint("/Users/demo/Desktop")
	if !strings.Contains(hint, "完全磁盘访问权限") || !strings.Contains(hint, "LDQ远程") {
		t.Fatalf("unexpected darwinFilePermissionHint: %q", hint)
	}

	darwinFilePermPromptMu.Lock()
	darwinFilePermPromptLastAt = time.Time{}
	darwinFilePermPromptMu.Unlock()
	darwinFilePermPromptInFlight.Store(false)

	var calls int
	var mu sync.Mutex
	doneCh := make(chan struct{}, 2)
	SetDarwinFilePermissionPromptHandler(func(peerName, targetPath string) {
		mu.Lock()
		calls++
		mu.Unlock()
		doneCh <- struct{}{}
	})
	defer SetDarwinFilePermissionPromptHandler(nil)

	notifyDarwinFilePermissionDenied("iPad", "/Users/demo/Desktop")
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected prompt handler to be invoked")
	}
	// Immediate second call within cooldown must be suppressed.
	notifyDarwinFilePermissionDenied("iPad", "/Users/demo/Documents")
	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("expected throttled prompt calls=1, got %d", gotCalls)
	}
}
