package tunnel

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTermRingBufferWrapAndIncrementalSnapshot(t *testing.T) {
	rb := newTermRingBuffer(10)
	if seq := rb.Write([]byte("abcdef")); seq != 6 {
		t.Fatalf("expected seq=6, got %d", seq)
	}
	data, base, end := rb.SnapshotFrom(0)
	if string(data) != "abcdef" || base != 0 || end != 6 {
		t.Fatalf("unexpected snapshot: %q base=%d end=%d", string(data), base, end)
	}
	data, base, end = rb.SnapshotFrom(4)
	if string(data) != "ef" || base != 4 || end != 6 {
		t.Fatalf("unexpected incremental snapshot: %q base=%d end=%d", string(data), base, end)
	}

	// Overflow capacity (10): total 14 bytes -> retains "efghijklmn" (seq 4..14)
	if seq := rb.Write([]byte("ghijklmn")); seq != 14 {
		t.Fatalf("expected seq=14, got %d", seq)
	}
	data, base, end = rb.SnapshotFrom(0)
	if string(data) != "efghijklmn" || base != 4 || end != 14 {
		t.Fatalf("unexpected wrapped snapshot: %q base=%d end=%d", string(data), base, end)
	}
	data, base, end = rb.SnapshotFrom(10)
	if string(data) != "klmn" || base != 10 || end != 14 {
		t.Fatalf("unexpected wrapped incremental snapshot: %q base=%d end=%d", string(data), base, end)
	}
}

func TestOSCTitleScannerChunked(t *testing.T) {
	var sc oscTitleScanner
	if title, ok := sc.Feed([]byte("hello \x1b]0;管理员:Power")); ok || title != "" {
		t.Fatalf("unexpected early title: %q %v", title, ok)
	}
	if title, ok := sc.Feed([]byte("Shell\x07world")); !ok || title != "管理员:PowerShell" {
		t.Fatalf("expected BEL title, got %q %v", title, ok)
	}
	if title, ok := sc.Feed([]byte("\x1b]2;p2p\x1b\\next")); !ok || title != "p2p" {
		t.Fatalf("expected ST title, got %q %v", title, ok)
	}
}

func TestTerminalHubReorderSessions(t *testing.T) {
	hub := NewTerminalHub()
	hub.useExternalDaemon = false
	now := time.Now().UnixMilli()
	mk := func(id string, offsetMs int64) *TerminalSession {
		return &TerminalSession{
			hub:         hub,
			id:          id,
			title:       id,
			state:       "running",
			createdAtMs: now + offsetMs,
			ring:        newTermRingBuffer(1024),
			subs:        make(map[uint64]*termSubscriber),
			doneCh:      make(chan struct{}),
		}
	}
	hub.sessions["a"] = mk("a", 10)
	hub.sessions["b"] = mk("b", 20)
	hub.sessions["c"] = mk("c", 30)

	ordered := hub.ReorderSessions([]string{"c", "a"})
	if len(ordered) != 3 || ordered[0].SessionID != "c" || ordered[1].SessionID != "a" || ordered[2].SessionID != "b" {
		t.Fatalf("unexpected reorder result: %+v", ordered)
	}
	if ordered[0].SortOrder != 1 || ordered[1].SortOrder != 2 || ordered[2].SortOrder != 3 {
		t.Fatalf("unexpected sortOrder values: %d %d %d", ordered[0].SortOrder, ordered[1].SortOrder, ordered[2].SortOrder)
	}
	listed := hub.ListSessions()
	if listed[0].SessionID != "c" || listed[1].SessionID != "a" || listed[2].SessionID != "b" {
		t.Fatalf("unexpected list order after reorder: %+v", listed)
	}
}

func TestTerminalSessionCustomTitleSetAndRestoreAutoTitle(t *testing.T) {
	sess := &TerminalSession{
		id:        "term-test",
		title:     "管理员:PowerShell",
		autoTitle: "管理员:PowerShell",
		shell:     "pwsh",
		elevated:  true,
		ring:      newTermRingBuffer(128),
		subs:      make(map[uint64]*termSubscriber),
	}
	sub := &termSubscriber{id: 1, ch: make(chan termOutMsg, 8)}
	sess.subs[1] = sub

	info, changed := sess.SetCustomTitle("工作台")
	if !changed || !info.CustomTitle || info.Title != "工作台" {
		t.Fatalf("unexpected custom title info: changed=%v info=%+v", changed, info)
	}
	select {
	case msg := <-sub.ch:
		if msg.msgType != termMsgTitle || msg.title != "工作台" {
			t.Fatalf("unexpected broadcast: %+v", msg)
		}
	default:
		t.Fatalf("expected title broadcast on rename")
	}

	// Simulate an OSC update arriving while customTitle is active: autoTitle advances, visible title stays custom.
	if oscTitle, ok := sess.osc.Feed([]byte("\x1b]0;~/repo\x07")); ok {
		sess.autoTitle = oscTitle
	}
	if sess.title != "工作台" || sess.autoTitle != "~/repo" {
		t.Fatalf("unexpected state after OSC: title=%q auto=%q", sess.title, sess.autoTitle)
	}

	// Clearing custom title restores the latest OSC autoTitle and broadcasts it.
	info, changed = sess.SetCustomTitle("   ")
	if !changed || info.CustomTitle || info.Title != "~/repo" {
		t.Fatalf("expected restore to ~/repo: changed=%v info=%+v", changed, info)
	}
	select {
	case msg := <-sub.ch:
		if msg.msgType != termMsgTitle || msg.title != "~/repo" {
			t.Fatalf("unexpected restore broadcast: %+v", msg)
		}
	default:
		t.Fatalf("expected title broadcast on clear")
	}
}

func TestTermHostDaemonSurvivesHubRestartAndSyncsTitle(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	tmpBin := filepath.Join(t.TempDir(), "ldq-term-host.exe")
	build := exec.Command("go", "build", "-o", tmpBin, "./cmd/ldq-term-host")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build ldq-term-host failed: %v\n%s", err, string(out))
	}

	sid := newTerminalSessionID()
	daemonCmd := exec.Command(tmpBin, "daemon", "-session", sid, "-shell", "cmd", "-cols", "100", "-rows", "24", "-owner-name", "TestWT")
	if err := daemonCmd.Start(); err != nil {
		t.Fatalf("start daemon failed: %v", err)
	}
	t.Cleanup(func() {
		_ = exec.Command(tmpBin, "kill", sid).Run()
		_ = daemonCmd.Process.Kill()
		_, _ = daemonCmd.Process.Wait()
	})

	// Wait for daemon pipe and verify hub1 discovers it.
	hub1 := NewTerminalHub()
	deadline := time.Now().Add(8 * time.Second)
	var sess1 *TerminalSession
	for time.Now().Before(deadline) {
		sess1 = hub1.getSession(sid)
		if sess1 != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if sess1 == nil {
		t.Fatalf("hub1 failed to discover daemon session %s", sid)
	}

	// Rename through hub1 -> verify daemon persists custom title.
	info, ok := sess1.SetCustomTitle("保活测试")
	if !ok || !info.CustomTitle || info.Title != "保活测试" {
		t.Fatalf("rename via hub1 failed: ok=%v info=%+v", ok, info)
	}

	// Write marker command via hub1 and wait until marker appears in hub1's output.
	marker := "LDQ_DAEMON_SURVIVE_778899"
	sub1, _, _, _, _, _, _, _ := sess1.attachSubscriber(0)
	if err := sess1.WriteInput([]byte("echo " + marker + "\r\n")); err != nil {
		t.Fatalf("write marker failed: %v", err)
	}
	var got1 bytes.Buffer
	waitMarker1 := time.Now().Add(8 * time.Second)
	for time.Now().Before(waitMarker1) {
		select {
		case msg := <-sub1.ch:
			if msg.msgType == termMsgData {
				got1.Write(msg.data)
				if strings.Contains(got1.String(), marker) {
					goto markerSeen1
				}
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Fatalf("did not see marker in hub1 output: %q", got1.String())
markerSeen1:
	sess1.detachSubscriber(sub1)

	// Simulate ldq-remote-service restart/update: close hub1 WITHOUT killing daemon.
	hub1.Close()

	// Spin up hub2 (simulating restarted service) -> must rediscover session, title, AND replay buffer!
	hub2 := NewTerminalHub()
	defer hub2.Close()
	sess2 := hub2.getSession(sid)
	if sess2 == nil {
		t.Fatalf("hub2 failed to rediscover surviving daemon session %s after hub1.Close()", sid)
	}
	if got := sess2.Info(); !got.CustomTitle || got.Title != "保活测试" {
		t.Fatalf("hub2 lost custom title after restart: %+v", got)
	}

	// Verify replay includes marker written before hub1.Close().
	sub2, _, snapPrefix, replay, _, _, _, _ := sess2.attachSubscriber(0)
	defer sess2.detachSubscriber(sub2)
	var replayed bytes.Buffer
	replayed.Write(snapPrefix)
	replayed.Write(replay)
	waitReplay := time.Now().Add(5 * time.Second)
	for !strings.Contains(replayed.String(), marker) && time.Now().Before(waitReplay) {
		select {
		case msg := <-sub2.ch:
			if msg.msgType == termMsgData {
				replayed.Write(msg.data)
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !strings.Contains(replayed.String(), marker) {
		t.Fatalf("hub2 replay missing marker %q: %q", marker, replayed.String())
	}

	// Explicit kill terminates the daemon and removes the session cleanly.
	if !hub2.KillSession(sid) {
		t.Fatalf("hub2.KillSession(%s) returned false", sid)
	}
	_ = os.Remove(tmpBin)
}

func TestWindowsShellDiscoveryPriority(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	shells := discoverPlatformShells()
	if len(shells) < 2 {
		t.Fatalf("expected at least powershell and cmd on windows, got %+v", shells)
	}
	// Verify order respects pwsh -> powershell -> cmd
	rank := map[string]int{"pwsh": 0, "powershell": 1, "cmd": 2}
	prev := -1
	for _, s := range shells {
		r, ok := rank[s.ID]
		if !ok {
			t.Fatalf("unexpected shell id: %s", s.ID)
		}
		if r <= prev {
			t.Fatalf("shells out of priority order: %+v", shells)
		}
		prev = r
	}
}

func TestTerminalHubLiveConPTYDetachReattachAndKill(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows ConPTY live test")
	}
	hub := NewTerminalHub()
	defer hub.Close()

	// 1. Create a live cmd session over an in-memory net.Pipe
	c1, s1 := net.Pipe()
	serverDone1 := make(chan struct{})
	go func() {
		defer close(serverDone1)
		defer s1.Close()
		hub.HandleStream(s1, strings.Repeat("a", 64), "TestClient")
	}()

	if err := writeTermJSONFrame(c1, termMsgHello, TerminalOpenRequest{
		Action: "create",
		Shell:  "cmd",
		Cols:   100,
		Rows:   24,
	}); err != nil {
		t.Fatalf("write create hello: %v", err)
	}
	var resp TerminalOpenResponse
	if err := readTermJSONFrame(c1, termMsgHelloResp, &resp); err != nil {
		t.Fatalf("read create resp: %v", err)
	}
	if !resp.OK || resp.Session == nil || resp.Session.SessionID == "" {
		t.Fatalf("create failed: %+v", resp)
	}
	sessID := resp.Session.SessionID

	// Send echo command and verify output arrives
	marker := "LDQ_TERM_CONPTY_OK_12345"
	if err := writeTermFrame(c1, termMsgData, []byte("echo "+marker+"\r\n")); err != nil {
		t.Fatalf("write stdin: %v", err)
	}

	var collected bytes.Buffer
	var lastSeq uint64
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
		mt, payload, err := readTermFrame(c1)
		if err != nil {
			t.Fatalf("read frame waiting for marker: %v (collected=%q)", err, collected.String())
		}
		if mt == termMsgData && len(payload) > 8 {
			lastSeq = binary.BigEndian.Uint64(payload[:8])
			collected.Write(payload[8:])
			if strings.Contains(collected.String(), marker) {
				break
			}
		}
	}
	if !strings.Contains(collected.String(), marker) {
		t.Fatalf("did not receive marker %q in output: %q", marker, collected.String())
	}

	// Send resize frame
	var rz [4]byte
	binary.BigEndian.PutUint16(rz[0:2], 120)
	binary.BigEndian.PutUint16(rz[2:4], 32)
	if err := writeTermFrame(c1, termMsgResize, rz[:]); err != nil {
		t.Fatalf("write resize: %v", err)
	}

	// 2. Detach (close connection WITHOUT kill) -> session MUST remain running!
	_ = c1.Close()
	<-serverDone1

	list := hub.ListSessions()
	if len(list) != 1 || list[0].SessionID != sessID || list[0].State != "running" {
		t.Fatalf("expected detached session to remain running, got %+v", list)
	}

	// 3. Reattach from scratch (LastSeq=0) -> MUST replay marker!
	c2, s2 := net.Pipe()
	serverDone2 := make(chan struct{})
	go func() {
		defer close(serverDone2)
		defer s2.Close()
		hub.HandleStream(s2, strings.Repeat("a", 64), "TestClient")
	}()
	if err := writeTermJSONFrame(c2, termMsgHello, TerminalOpenRequest{
		Action:    "attach",
		SessionID: sessID,
		LastSeq:   0,
		Cols:      120,
		Rows:      32,
	}); err != nil {
		t.Fatalf("write attach hello: %v", err)
	}
	var attachResp TerminalOpenResponse
	if err := readTermJSONFrame(c2, termMsgHelloResp, &attachResp); err != nil {
		t.Fatalf("read attach resp: %v", err)
	}
	if !attachResp.OK || attachResp.CurrentSeq < lastSeq {
		t.Fatalf("unexpected attach resp: %+v (lastSeq=%d)", attachResp, lastSeq)
	}

	var replayed bytes.Buffer
	replayDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(replayDeadline) {
		_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
		mt, payload, err := readTermFrame(c2)
		if err != nil {
			t.Fatalf("read replay frame: %v", err)
		}
		if mt == termMsgData && len(payload) > 8 {
			replayed.Write(payload[8:])
			if strings.Contains(replayed.String(), marker) {
				break
			}
		}
	}
	if !strings.Contains(replayed.String(), marker) {
		t.Fatalf("reattach replay missing marker %q: %q", marker, replayed.String())
	}

	// 4. Send explicit Kill -> session must terminate and disappear from hub.
	if err := writeTermFrame(c2, termMsgKill, nil); err != nil {
		t.Fatalf("write kill: %v", err)
	}
	_ = c2.Close()
	<-serverDone2

	if remaining := hub.ListSessions(); len(remaining) != 0 {
		t.Fatalf("expected 0 sessions after kill, got %+v", remaining)
	}
}

func TestIdleTerminalPermissionDefaultFalseAndStatusSeal(t *testing.T) {
	dir := t.TempDir()
	fp := strings.Repeat("b", 64)
	hostFP := strings.Repeat("c", 64)
	store := NewTrustedClientStore(AuthorizedClientsFilePath(dir), nil)
	if !store.PinOrUpdatePeer(fp, "MyPhone", "mobile", "", true) {
		t.Fatalf("failed to pin peer")
	}
	if store.IsIdleTerminalAllowed(fp) {
		t.Fatalf("expected idle terminal to default to false even when control is allowed")
	}
	if !store.SetIdleTerminalAllowed(fp, true) {
		t.Fatalf("failed to enable idle terminal")
	}
	if !store.IsIdleTerminalAllowed(fp) {
		t.Fatalf("expected idle terminal to be true after enabling")
	}
	allowedFPs := store.IdleTerminalAllowedClientShortFPs()
	if len(allowedFPs) != 1 || allowedFPs[0] != fp[:16] {
		t.Fatalf("unexpected IdleTerminalAllowedClientShortFPs: %+v", allowedFPs)
	}

	blob := SealHostControlStatusFullWithEncodersAndTerminal(
		"room-test", hostFP, "secret-token-1234", 7, "windows", false, 1920, 1080,
		nil, nil, nil, allowedFPs, nil, VideoEncoderCapabilities{},
	)
	if blob == "" {
		t.Fatalf("expected non-empty sealed status blob")
	}
	_, hos, _, _, _, _, _, _, termAllowed, _, _, ok := OpenHostControlStatusFullWithEncodersAndTerminal(
		"room-test", hostFP, "secret-token-1234", blob,
	)
	if !ok || hos != "windows" || len(termAllowed) != 1 || termAllowed[0] != fp[:16] {
		t.Fatalf("unexpected decoded status: ok=%v hos=%q termAllowed=%+v", ok, hos, termAllowed)
	}

	// Disabling control must also revoke idle terminal permission.
	if !store.SetControlAllowed(fp, false) {
		t.Fatalf("failed to disable control")
	}
	if store.IsIdleTerminalAllowed(fp) {
		t.Fatalf("expected disabling control to clear idle terminal permission")
	}
	if store.SetIdleTerminalAllowed(fp, true) {
		t.Fatalf("expected enabling idle terminal while control denied to fail")
	}
}

func TestTerminalHubNaturalExitEmitsExitCode(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows ConPTY live test")
	}
	hub := NewTerminalHub()
	defer hub.Close()

	c1, s1 := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer s1.Close()
		hub.HandleStream(s1, strings.Repeat("d", 64), "NaturalExitTest")
	}()

	if err := writeTermJSONFrame(c1, termMsgHello, TerminalOpenRequest{
		Action: "create",
		Shell:  "cmd",
		Cols:   80,
		Rows:   24,
	}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	var resp TerminalOpenResponse
	if err := readTermJSONFrame(c1, termMsgHelloResp, &resp); err != nil || !resp.OK {
		t.Fatalf("create failed: resp=%+v err=%v", resp, err)
	}

	if err := writeTermFrame(c1, termMsgData, []byte("exit 0\r\n")); err != nil {
		t.Fatalf("write exit command: %v", err)
	}

	sawExit := false
	gotCode := -1
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
		mt, payload, err := readTermFrame(c1)
		if err != nil {
			t.Fatalf("waiting for exit frame failed: %v", err)
		}
		if mt == termMsgExit && len(payload) >= 4 {
			gotCode = int(int32(binary.BigEndian.Uint32(payload[:4])))
			sawExit = true
			break
		}
	}
	_ = c1.Close()
	<-done
	if !sawExit || gotCode != 0 {
		t.Fatalf("expected exit code 0, sawExit=%v gotCode=%d", sawExit, gotCode)
	}
}

type fakeSnapBackend struct {
	snap []byte
}

func (f *fakeSnapBackend) Read([]byte) (int, error)       { return 0, io.EOF }
func (f *fakeSnapBackend) Write(p []byte) (int, error)    { return len(p), nil }
func (f *fakeSnapBackend) Resize(uint16, uint16) error    { return nil }
func (f *fakeSnapBackend) Kill() error                    { return nil }
func (f *fakeSnapBackend) Wait() int                      { return 0 }
func (f *fakeSnapBackend) Close() error                   { return nil }
func (f *fakeSnapBackend) PID() uint32                    { return 1234 }
func (f *fakeSnapBackend) ShellID() string                { return "pwsh" }
func (f *fakeSnapBackend) ShellLabel() string             { return "PowerShell" }
func (f *fakeSnapBackend) ResolvedElevated() bool         { return false }
func (f *fakeSnapBackend) ResolvedUsername() string       { return "user" }
func (f *fakeSnapBackend) Snapshot() ([]byte, bool)       { return f.snap, len(f.snap) > 0 }

func TestAttachSubscriberPrefersSnapshotAndRestoresAltScreenOnEviction(t *testing.T) {
	// Case 1: authoritative snapshot wins on sinceSeq == 0.
	auth := []byte("\x1b[?1049h\x1b[2J\x1b[HACTIVE_TUI")
	s1 := &TerminalSession{
		id:      "snap-1",
		state:   "running",
		backend: &fakeSnapBackend{snap: auth},
		ring:    newTermRingBuffer(64),
		subs:    make(map[uint64]*termSubscriber),
	}
	s1.ring.Write([]byte("\x1b[?1049hstale-redraw-noise"))
	s1.modes.Feed([]byte("\x1b[?1049h"))

	sub1, _, snap1, replay1, base1, end1, _, _ := s1.attachSubscriber(0)
	defer s1.detachSubscriber(sub1)
	if !bytes.Equal(snap1, auth) {
		t.Fatalf("expected authoritative snapshot %q, got %q", auth, snap1)
	}
	if len(replay1) != 0 || base1 != end1 {
		t.Fatalf("expected empty delta replay when ring unchanged, got len=%d base=%d end=%d", len(replay1), base1, end1)
	}

	// Case 2: fallback without snapshot when ring buffer overflow evicted \x1b[?1049h.
	s2 := &TerminalSession{
		id:      "snap-2",
		state:   "running",
		backend: &fakeSnapBackend{snap: nil},
		ring:    newTermRingBuffer(16),
		subs:    make(map[uint64]*termSubscriber),
	}
	enter := []byte("\x1b[?1049h\x1b[?1002h\x1b[?1006h")
	tail := []byte("0123456789abcdefTAIL")
	s2.ring.Write(enter)
	s2.modes.Feed(enter)
	s2.ring.Write(tail)
	s2.modes.Feed(tail)

	sub2, _, snap2, replay2, base2, _, _, _ := s2.attachSubscriber(0)
	defer s2.detachSubscriber(sub2)
	if base2 == 0 {
		t.Fatalf("expected evicted ring baseSeq > 0")
	}
	if !bytes.Contains(snap2, []byte("\x1b[?1049h\x1b[2J\x1b[H")) || !bytes.Contains(snap2, []byte("\x1b[?1002h")) {
		t.Fatalf("expected alt-screen & mouse restore prefix, got %q", snap2)
	}
	if bytes.Contains(replay2, []byte("\x1b[?1049h")) {
		t.Fatalf("test setup should have evicted original 1049h from replay tail")
	}
}

type fakeExitReportedBackend struct {
	sawExit bool
	code    int
}

func (f *fakeExitReportedBackend) Read([]byte) (int, error) { return 0, io.EOF }
func (f *fakeExitReportedBackend) Write(p []byte) (int, error) { return len(p), nil }
func (f *fakeExitReportedBackend) Resize(uint16, uint16) error { return nil }
func (f *fakeExitReportedBackend) Kill() error                 { return nil }
func (f *fakeExitReportedBackend) Wait() int                   { return f.code }
func (f *fakeExitReportedBackend) Close() error                { return nil }
func (f *fakeExitReportedBackend) PID() uint32                 { return 4321 }
func (f *fakeExitReportedBackend) ShellID() string             { return "pwsh" }
func (f *fakeExitReportedBackend) ShellLabel() string          { return "PowerShell" }
func (f *fakeExitReportedBackend) ResolvedElevated() bool      { return false }
func (f *fakeExitReportedBackend) ResolvedUsername() string    { return "user" }
func (f *fakeExitReportedBackend) SawExit() bool               { return f.sawExit }

func TestExternalBackendUnexpectedEOFDoesNotEmitExit(t *testing.T) {
	// Case 1: EOF without MsgExit must NOT fabricate exitCode=0; close sub channel cleanly and drop hub entry.
	hub := &TerminalHub{sessions: make(map[string]*TerminalSession)}
	s1 := &TerminalSession{
		hub:     hub,
		id:      "ext-eof",
		state:   "running",
		backend: &fakeExitReportedBackend{sawExit: false, code: 0},
		ring:    newTermRingBuffer(64),
		subs:    make(map[uint64]*termSubscriber),
		doneCh:  make(chan struct{}),
	}
	sub1 := &termSubscriber{id: 1, ch: make(chan termOutMsg, 4)}
	s1.subs[sub1.id] = sub1
	hub.sessions[s1.id] = s1

	s1.readLoop()
	for msg := range sub1.ch {
		if msg.msgType == termMsgExit {
			t.Fatalf("unexpected termMsgExit on daemon EOF without MsgExit: code=%d", msg.exitCode)
		}
	}
	if s1.state != "running" {
		t.Fatalf("expected session state to remain running (not exited), got %q", s1.state)
	}
	if _, exists := hub.sessions[s1.id]; exists {
		t.Fatalf("expected broken external wrapper to be removed from hub.sessions")
	}

	// Case 2: EOF after real MsgExit must still emit termMsgExit with the real exit code.
	s2 := &TerminalSession{
		id:      "ext-exit",
		state:   "running",
		backend: &fakeExitReportedBackend{sawExit: true, code: 7},
		ring:    newTermRingBuffer(64),
		subs:    make(map[uint64]*termSubscriber),
		doneCh:  make(chan struct{}),
	}
	sub2 := &termSubscriber{id: 1, ch: make(chan termOutMsg, 4)}
	s2.subs[sub2.id] = sub2

	s2.readLoop()
	gotExit := false
	gotCode := -1
	for msg := range sub2.ch {
		if msg.msgType == termMsgExit {
			gotExit = true
			gotCode = msg.exitCode
		}
	}
	if !gotExit || gotCode != 7 {
		t.Fatalf("expected real exit code 7, gotExit=%v gotCode=%d", gotExit, gotCode)
	}
}

type fakeForceResizeBackend struct {
	fakeExitReportedBackend
	forceCalls int
	lastCols   uint16
	lastRows   uint16
}

func (f *fakeForceResizeBackend) ForceResize(cols, rows uint16) error {
	f.forceCalls++
	f.lastCols = cols
	f.lastRows = rows
	return nil
}

func TestTerminalSessionResizeForwardsSameDimsToExternalDaemon(t *testing.T) {
	fb := &fakeForceResizeBackend{}
	s := &TerminalSession{
		id:      "ext-resize-same",
		state:   "running",
		cols:    170,
		rows:    48,
		backend: fb,
		ring:    newTermRingBuffer(64),
		subs:    make(map[uint64]*termSubscriber),
		doneCh:  make(chan struct{}),
	}

	// Even when s.cols/s.rows already equal 170x48 (e.g. desktop viewer resized the external
	// ldq-term-host daemon directly to 177x49), Resize() must still forward via ForceResize.
	if err := s.Resize(170, 48); err != nil {
		t.Fatalf("Resize returned error: %v", err)
	}
	if fb.forceCalls != 1 || fb.lastCols != 170 || fb.lastRows != 48 {
		t.Fatalf("expected ForceResize(170,48) called once, got calls=%d dims=%dx%d", fb.forceCalls, fb.lastCols, fb.lastRows)
	}
}

type blockingStreamBackend struct {
	readCh chan []byte
}

func (b *blockingStreamBackend) Read(p []byte) (int, error) {
	chunk, ok := <-b.readCh
	if !ok {
		return 0, io.EOF
	}
	return copy(p, chunk), nil
}
func (b *blockingStreamBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *blockingStreamBackend) Resize(uint16, uint16) error { return nil }
func (b *blockingStreamBackend) Kill() error                 { return nil }
func (b *blockingStreamBackend) Wait() int                   { return 0 }
func (b *blockingStreamBackend) Close() error                { return nil }
func (b *blockingStreamBackend) PID() uint32                 { return 9999 }
func (b *blockingStreamBackend) ShellID() string             { return "pwsh" }
func (b *blockingStreamBackend) ShellLabel() string          { return "PowerShell" }
func (b *blockingStreamBackend) ResolvedElevated() bool      { return false }
func (b *blockingStreamBackend) ResolvedUsername() string    { return "user" }

func TestServeAttachedSessionSlowSubscriberClosesStream(t *testing.T) {
	hub := NewTerminalHub()
	hub.useExternalDaemon = false
	backend := &blockingStreamBackend{readCh: make(chan []byte, termSubscriberChanCap+64)}
	sess := &TerminalSession{
		hub:     hub,
		id:      "slow-sub-test",
		title:   "slow",
		state:   "running",
		backend: backend,
		ring:    newTermRingBuffer(4096),
		subs:    make(map[uint64]*termSubscriber),
		doneCh:  make(chan struct{}),
	}
	hub.sessions[sess.id] = sess
	go sess.readLoop()
	defer close(backend.readCh)

	c, s := net.Pipe()
	defer c.Close()
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		hub.HandleStream(s, strings.Repeat("e", 64), "SlowClient")
	}()

	if err := writeTermJSONFrame(c, termMsgHello, TerminalOpenRequest{
		Action:    "attach",
		SessionID: sess.id,
	}); err != nil {
		t.Fatalf("write attach hello: %v", err)
	}
	var resp TerminalOpenResponse
	if err := readTermJSONFrame(c, termMsgHelloResp, &resp); err != nil || !resp.OK {
		t.Fatalf("read attach resp failed: resp=%+v err=%v", resp, err)
	}

	// Verify channel capacity matches termSubscriberChanCap.
	sess.mu.Lock()
	if len(sess.subs) != 1 {
		sess.mu.Unlock()
		t.Fatalf("expected 1 subscriber, got %d", len(sess.subs))
	}
	for _, sub := range sess.subs {
		if cap(sub.ch) != termSubscriberChanCap {
			sess.mu.Unlock()
			t.Fatalf("expected sub.ch cap %d, got %d", termSubscriberChanCap, cap(sub.ch))
		}
	}
	sess.mu.Unlock()

	// Stop reading on client side and overflow sub.ch so readLoop evicts the slow subscriber.
	payload := []byte("burst-line\r\n")
	for i := 0; i < termSubscriberChanCap+32; i++ {
		backend.readCh <- payload
	}

	select {
	case <-serverDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("HandleStream hung after slow subscriber eviction instead of closing stream")
	}

	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := readTermFrame(c); err == nil {
		t.Fatalf("expected client read to fail with EOF/closed after slow subscriber eviction")
	}
}



