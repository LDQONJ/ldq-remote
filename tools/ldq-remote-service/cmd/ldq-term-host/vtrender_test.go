//go:build windows || darwin || linux

package main

import (
	"bytes"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	"com.ldq/ldq-tunnel/termhostproto"
	"github.com/charmbracelet/x/ansi"
)

func TestComputeCropOriginAndFocusFilter(t *testing.T) {
	if got := computeCropOrigin(80, 120, 70); got != 0 {
		t.Fatalf("expected 0 when pty fits view, got %d", got)
	}
	if got := computeCropOrigin(120, 80, 10); got != 0 {
		t.Fatalf("expected 0 when cursor inside left range, got %d", got)
	}
	if got := computeCropOrigin(120, 80, 100); got != 21 {
		t.Fatalf("expected 21 to keep col 100 visible, got %d", got)
	}
	if got := computeCropOrigin(120, 80, 119); got != 40 {
		t.Fatalf("expected clamped maxOff 40, got %d", got)
	}
	if !isFocusReportOnly([]byte("\x1b[I")) || !isFocusReportOnly([]byte("\x1b[O\x1b[I")) {
		t.Fatalf("expected focus reports recognized")
	}
	if isFocusReportOnly([]byte("a")) || isFocusReportOnly([]byte("\x1b[Ia")) {
		t.Fatalf("expected real input not treated as focus report")
	}
}

func TestFramedRenderBorderCropAndCJKBoundary(t *testing.T) {
	emu := cvt.NewEmulator(12, 5)
	defer emu.Close()
	_, _ = emu.Write([]byte("你好世界\r\nABCDEFGH\x1b[2;5H"))

	// Larger passive viewport draws tmux-style border and bottom status bar.
	outLarge, stLarge := renderFramedFrame(emu, 20, 8, nil, newTrackedDECModes())
	sLarge := string(outLarge)
	if !strings.Contains(sLarge, "│") || !strings.Contains(sLarge, "─") || !strings.Contains(sLarge, "┘") {
		t.Fatalf("expected tmux-style border in larger viewport, got %q", sLarge)
	}
	if !strings.Contains(sLarge, "12×5") {
		t.Fatalf("expected remote size hint in status bar, got %q", sLarge)
	}
	if !strings.Contains(sLarge, "\x1b]7773;1\x1b\\") {
		t.Fatalf("expected framed full paint to emit OSC 7773;1 marker, got %q", sLarge)
	}
	// Diff render with no changes emits 0 bytes.
	diffEmpty, _ := renderFramedFrame(emu, 20, 8, stLarge, newTrackedDECModes())
	if len(diffEmpty) != 0 {
		t.Fatalf("expected empty diff frame, got %d bytes", len(diffEmpty))
	}

	// Smaller viewport crops safely and splits wide CJK char cleanly without panic or column shift.
	_, _ = emu.Write([]byte("\x1b[1;4H")) // cursor inside wide char column
	outSmall, stSmall := renderFramedFrame(emu, 6, 5, nil, newTrackedDECModes())
	if len(outSmall) == 0 || stSmall == nil {
		t.Fatalf("expected non-empty small crop frame")
	}
	if stSmall.rows[0][5].Width > 1 {
		t.Fatalf("expected right-edge split wide char neutralized")
	}
}

func TestMatchedSnapshotIncludesScrollbackAndModes(t *testing.T) {
	emu := cvt.NewEmulator(40, 4)
	defer emu.Close()
	_, _ = emu.Write([]byte("line1\r\nline2\r\nline3\r\nline4\r\nline5"))

	modes := newTrackedDECModes()
	modes.set(ansi.ModeMouseNormal, true)
	modes.set(ansi.ModeMouseExtSgr, true)
	modes.set(ansi.ModeBracketedPaste, true)

	snap := renderMatchedSnapshot(emu, modes)
	for _, want := range []string{"line1", "line5", ansi.SetModeMouseNormal, ansi.SetModeMouseExtSgr, ansi.SetModeBracketedPaste, "\x1b[?25h", "\x1b[0 q"} {
		if !bytes.Contains(snap, []byte(want)) {
			t.Fatalf("snapshot missing %q: %q", want, string(snap))
		}
	}
	if bytes.Contains(snap, []byte("\x1b[1 q")) || bytes.Contains(snap, []byte("\x1b[2 q")) {
		t.Fatalf("default cursor style should emit DECSCUSR 0 instead of forcing block cursor: %q", string(snap))
	}
	if !bytes.Contains(snap, []byte("\x1b[?1049l\x1b[2J\x1b[3J\x1b[H")) {
		t.Fatalf("snapshot missing clean main screen reset")
	}
	if !bytes.Contains(snap, []byte("\x1b]7773;0\x1b\\")) {
		t.Fatalf("matched snapshot missing OSC 7773;0 marker: %q", string(snap))
	}

	// btop enables ?1002h while ?1000 and ?1003 are off; resets must precede ?1002h so
	// mutually-exclusive decoders (libvterm) keep drag mouse tracking enabled.
	modes.set(ansi.ModeMouseNormal, false)
	modes.set(ansi.ModeMouseButtonEvent, true)
	modes.set(ansi.ModeMouseAnyEvent, false)
	modes.set(ansi.ModeMouseExtSgr, true)
	snapBtop := renderMatchedSnapshot(emu, modes)
	idxSet1002 := bytes.LastIndex(snapBtop, []byte(ansi.SetModeMouseButtonEvent))
	idxReset1003 := bytes.LastIndex(snapBtop, []byte(ansi.ResetModeMouseAnyEvent))
	idxReset1000 := bytes.LastIndex(snapBtop, []byte(ansi.ResetModeMouseNormal))
	if idxSet1002 < 0 || idxReset1003 > idxSet1002 || idxReset1000 > idxSet1002 {
		t.Fatalf("expected mouse resets before ?1002h, got tail %q", string(snapBtop[max(0, len(snapBtop)-64):]))
	}
	// Switching 1002 -> 1003 then resetting 1003 must leave no stale mouse mode active.
	modes.set(ansi.ModeMouseAnyEvent, true)
	modes.set(ansi.ModeMouseAnyEvent, false)
	if modes.mouse1000 || modes.mouse1002 || modes.mouse1003 {
		t.Fatalf("expected all mouse modes cleared after switching and disabling 1003, got %+v", modes)
	}
}

func drainSubPendingForTest(sub *daemonSub) string {
	sub.qMu.Lock()
	defer sub.qMu.Unlock()
	out := string(sub.pendingData)
	sub.pendingData = nil
	return out
}

func TestActivateSubResizePreservesAlreadyMatchedClient(t *testing.T) {
	emu := cvt.NewEmulator(120, 30)
	defer emu.Close()
	_, _ = emu.Write([]byte("prompt>"))

	active := newDaemonSub(1, true)
	active.viewCols, active.viewRows, active.isFramed = 120, 30, false
	passive := newDaemonSub(2, true)
	passive.viewCols, passive.viewRows, passive.isFramed = 100, 25, true
	d := &sessionDaemon{
		ring:        termhostproto.NewRingBuffer(4096),
		emu:         emu,
		cols:        120,
		rows:        30,
		activeSubID: 1,
		state:       "running",
		subs:        map[uint64]*daemonSub{1: active, 2: passive},
	}

	// Resizing the already-active matched client must NOT overwrite it with a synthetic snapshot,
	// while still refreshing the passive framed client and signaling PTY resize.
	active.viewCols = 140
	active.viewRows = 40
	d.mu.Lock()
	needResize, rw, rh, dropped := d.activateSubLocked(active, false, true)
	d.mu.Unlock()
	if !needResize || rw != 140 || rh != 40 || len(dropped) != 0 {
		t.Fatalf("unexpected resize result: need=%v w=%d h=%d dropped=%d", needResize, rw, rh, len(dropped))
	}
	if got := drainSubPendingForTest(active); len(got) != 0 {
		t.Fatalf("expected active matched client not to receive synthetic snapshot on self-resize, got %d bytes", len(got))
	}
	if !active.needsPrimarySync {
		t.Fatalf("expected self-resize to queue needsPrimarySync for next alt-screen exit")
	}
	if got := drainSubPendingForTest(passive); len(got) == 0 {
		t.Fatalf("expected passive framed client to receive refreshed frame")
	}
}

func TestAltScreenExitAfterSelfResizeResyncsCursorAndClearsGhost(t *testing.T) {
	pty := &mockQueryPTY{readCh: make(chan []byte, 16), writeCh: make(chan []byte, 16)}
	emu := cvt.NewEmulator(80, 24)
	d := newSessionDaemon("s-alt-resize", "linux", pty, "bash", "", "", 80, 24)
	d.emu.Close()
	d.emu = emu

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.readLoop()
	}()

	var fill strings.Builder
	for i := 0; i < 30; i++ {
		fill.WriteString("line\r\n")
	}
	fill.WriteString("prompt$ btop\r\n\x1b[?1049h\x1b[?25l\x1b[Hinside-btop")
	pty.readCh <- []byte(fill.String())
	time.Sleep(40 * time.Millisecond)

	sub := newDaemonSub(1, true)
	sub.viewCols, sub.viewRows = 80, 24
	d.mu.Lock()
	d.subs[1] = sub
	d.activeSubID = 1
	// Resize down 1 row and back up while inside alt screen as active matched client.
	sub.viewRows = 23
	d.activateSubLocked(sub, false, true)
	sub.viewRows = 24
	d.activateSubLocked(sub, false, true)
	if !sub.needsPrimarySync {
		d.mu.Unlock()
		t.Fatalf("expected needsPrimarySync to be set after alt-screen self-resize")
	}
	d.mu.Unlock()

	pty.readCh <- []byte("\x1b[2J\x1b[0;0f\x1b[?1049l\x1b[?25h")
	time.Sleep(40 * time.Millisecond)

	got := drainSubPendingForTest(sub)
	// Authoritative cvt cursor row is 23 (1-based row 24), col 0 (1-based col 1).
	if !strings.Contains(got, "\x1b[24;1H") || !strings.Contains(got, "\x1b]7771;c\x1b\\") {
		t.Fatalf("expected authoritative cursor resync and ghost clear on btop exit, got %q", got)
	}

	close(pty.readCh)
	<-done
}

func TestFramedDiffPreservesRightmostColumn(t *testing.T) {
	emu := cvt.NewEmulator(12, 4)
	defer emu.Close()
	_, _ = emu.Write([]byte("123456789012\r\nABCDEFGHIJKL"))

	full, st := renderFramedFrame(emu, 10, 4, nil, newTrackedDECModes())
	outer := cvt.NewEmulator(10, 4)
	defer outer.Close()
	_, _ = outer.Write(full)

	// Update row 0 so all 10 visible columns are occupied (cursor at col 1 keeps crop origin = 0), then diff-render.
	_, _ = emu.Write([]byte("\x1b[1;1Habcdefghij\x1b[1;1H"))
	diff, _ := renderFramedFrame(emu, 10, 4, st, newTrackedDECModes())
	if bytes.Contains(diff, []byte("abcdefghij\x1b[0m\x1b[K")) {
		t.Fatalf("framed diff must not emit EL0 after full-width row: %q", string(diff))
	}
	_, _ = outer.Write(diff)
	if c := outer.CellAt(9, 0); c == nil || c.Content != "j" {
		t.Fatalf("framed diff erased rightmost column char: %#v", c)
	}
}

func TestAltSnapshotShowsCursorBefore1049h(t *testing.T) {
	emu := cvt.NewEmulator(40, 6)
	defer emu.Close()
	_, _ = emu.Write([]byte("\x1b[?1049h\x1b[Hnano header"))

	modes := newTrackedDECModes()
	modes.set(ansi.ModeTextCursorEnable, false)
	snap := renderMatchedSnapshot(emu, modes)
	idxShow := bytes.Index(snap, []byte("\x1b[?25h"))
	idxAlt := bytes.Index(snap, []byte("\x1b[?1049h"))
	idxHide := bytes.Index(snap, []byte("\x1b[?25l"))
	if idxShow < 0 || idxAlt < 0 || idxHide < 0 || !(idxShow < idxAlt && idxAlt < idxHide) {
		t.Fatalf("alt snapshot must emit ?25h before ?1049h and ?25l after, got %q", string(snap))
	}
}

func TestGlobalCursorVisibilitySurvivesAltScreenExit(t *testing.T) {
	pty := &mockQueryPTY{
		readCh:  make(chan []byte, 4),
		writeCh: make(chan []byte, 16),
	}
	d := newSessionDaemon("term-cursor-vis-test", "linux", pty, "", "", "", 80, 24)
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.readLoop()
	}()

	// Reproduces nano/TUI sequence: hide cursor -> enter alt -> show cursor -> leave alt.
	// cvt stores per-screen Hidden (so scrs[0].cur.Hidden would revert to true), but global
	// trackedDECModes.cursorVisible must remain true.
	pty.readCh <- []byte("prompt$ nano\r\n\x1b[?25l\x1b[?1049hALT\x1b[?25h\x1b[?1049l")
	time.Sleep(40 * time.Millisecond)

	d.mu.Lock()
	snap := renderMatchedSnapshot(d.emu, d.modes)
	vis := d.modes.cursorVisible
	d.mu.Unlock()
	if !vis {
		t.Fatalf("expected global modes.cursorVisible to stay true after ?25l ?1049h ?25h ?1049l")
	}
	if !bytes.HasSuffix(snap, []byte("\x1b[?25h")) {
		t.Fatalf("expected matched snapshot to end with ?25h, got tail %q", string(snap[max(0, len(snap)-32):]))
	}

	close(pty.readCh)
	<-done
}

func TestOSC133PromptHealsHiddenCursorAndStripsQueries(t *testing.T) {
	pty := &mockQueryPTY{
		readCh:  make(chan []byte, 8),
		writeCh: make(chan []byte, 64),
	}
	d := newSessionDaemon("term-osc133-query-test", "linux", pty, "", "", "", 80, 24)
	sub := newDaemonSub(1, true)
	sub.viewCols, sub.viewRows = 80, 24
	d.mu.Lock()
	d.subs[1] = sub
	d.activeSubID = 1
	d.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.readLoop()
	}()

	// Send CPR + DA1 queries along with a hidden cursor, then shell OSC 133;A prompt marker.
	pty.readCh <- []byte("hello\x1b[6n\x1b[c\x1b[?25l")
	pty.readCh <- []byte("\x1b]133;A\x07root@host# ")
	time.Sleep(50 * time.Millisecond)

	// 1. Daemon cvt must have replied to the PTY stdin.
	var ptyReplies bytes.Buffer
	for {
		select {
		case r := <-pty.writeCh:
			ptyReplies.Write(r)
		default:
			goto donePty
		}
	}
donePty:
	if !bytes.Contains(ptyReplies.Bytes(), []byte("R")) {
		t.Fatalf("expected cvt CPR reply written to PTY, got %q", ptyReplies.String())
	}

	// 2. Subscriber stream must NOT contain raw queries, and MUST contain healed ?25h.
	subOut := []byte(drainSubPendingForTest(sub))
	if bytes.Contains(subOut, []byte("\x1b[6n")) || bytes.Contains(subOut, []byte("\x1b[c")) {
		t.Fatalf("subscriber received raw terminal query bytes: %q", string(subOut))
	}
	if !bytes.Contains(subOut, []byte("\x1b[?25h")) {
		t.Fatalf("expected OSC 133;A to heal hidden cursor with ?25h, got %q", string(subOut))
	}

	d.mu.Lock()
	if !d.modes.cursorVisible {
		d.mu.Unlock()
		t.Fatalf("expected daemon modes.cursorVisible healed to true")
	}
	d.mu.Unlock()

	close(pty.readCh)
	<-done
}

func TestAltScreenExitSyncsPrimaryForAttachedSub(t *testing.T) {
	pty := &mockQueryPTY{
		readCh:  make(chan []byte, 8),
		writeCh: make(chan []byte, 16),
	}
	d := newSessionDaemon("term-altsync-test", "linux", pty, "", "", "", 80, 24)
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.readLoop()
	}()

	// Write several primary lines then enter alt screen before any client attaches.
	pty.readCh <- []byte("line1\r\nline2\r\nline3\r\nprompt$ nano\r\n\x1b[?1049h\x1b[HGNU nano")
	time.Sleep(40 * time.Millisecond)

	// Attach a new vtMode client while alt screen is active.
	sub := newDaemonSub(1, true)
	sub.viewCols, sub.viewRows = 80, 24
	d.mu.Lock()
	d.subs[1] = sub
	d.activeSubID = 1
	if d.emu.IsAltScreen() {
		sub.needsPrimarySync = true
	}
	d.mu.Unlock()

	// Exit alt screen -> daemon must push authoritative primary snapshot containing "line1" and "prompt$ nano".
	pty.readCh <- []byte("\x1b[?1049lnewprompt$ ")
	time.Sleep(40 * time.Millisecond)

	got := drainSubPendingForTest(sub)
	if !strings.Contains(got, "line1") || !strings.Contains(got, "prompt$ nano") || !strings.Contains(got, "newprompt$") || !strings.Contains(got, "\x1b[5;12H") {
		t.Fatalf("expected authoritative primary snapshot on alt-screen exit, got %q", got)
	}

	close(pty.readCh)
	<-done
}

type mockQueryPTY struct {
	readCh  chan []byte
	writeCh chan []byte
}

func (m *mockQueryPTY) Read(buf []byte) (int, error) {
	d, ok := <-m.readCh
	if !ok {
		return 0, bytes.ErrTooLarge
	}
	return copy(buf, d), nil
}

func (m *mockQueryPTY) Write(buf []byte) (int, error) {
	cp := append([]byte(nil), buf...)
	select {
	case m.writeCh <- cp:
	default:
	}
	return len(buf), nil
}

func (m *mockQueryPTY) Resize(uint16, uint16) error { return nil }
func (m *mockQueryPTY) Kill()                       {}
func (m *mockQueryPTY) Wait() int                   { return 0 }
func (m *mockQueryPTY) Close()                      {}
func (m *mockQueryPTY) Meta() daemonPTYMeta         { return daemonPTYMeta{ShellID: "sh", ShellLabel: "Sh"} }

type recordingResizePTY struct {
	mockQueryPTY
	lastCols uint16
	lastRows uint16
	calls    int
}

func (r *recordingResizePTY) Resize(c, rows uint16) error {
	r.lastCols = c
	r.lastRows = rows
	r.calls++
	return nil
}

func TestSyncPTYSizeAlwaysAppliesLatestAuthoritativeDims(t *testing.T) {
	pty := &recordingResizePTY{
		mockQueryPTY: mockQueryPTY{
			readCh:  make(chan []byte, 4),
			writeCh: make(chan []byte, 4),
		},
	}
	d := newSessionDaemon("term-resize-sync", "linux", pty, "", "", "", 177, 49)
	defer d.emu.Close()

	// Simulate state changing 177x49 -> 170x48 while an earlier goroutine still intends to sync.
	d.mu.Lock()
	d.cols = 170
	d.rows = 48
	d.emu.Resize(170, 48)
	d.mu.Unlock()

	if !d.syncPTYSize() {
		t.Fatalf("expected syncPTYSize to issue resize ioctl")
	}
	if pty.lastCols != 170 || pty.lastRows != 48 || pty.calls != 1 {
		t.Fatalf("unexpected resize state: %dx%d calls=%d", pty.lastCols, pty.lastRows, pty.calls)
	}
	// Redundant syncPTYSize at same dims must be a no-op.
	if d.syncPTYSize() || pty.calls != 1 {
		t.Fatalf("expected redundant syncPTYSize to be skipped, calls=%d", pty.calls)
	}
}

func TestDrainEmuResponsesDoesNotDeadlockOnQueryBurst(t *testing.T) {
	pty := &mockQueryPTY{
		readCh:  make(chan []byte, 4),
		writeCh: make(chan []byte, 256),
	}
	d := newSessionDaemon("term-deadlock-test", "linux", pty, "", "", "", 120, 25)
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.readLoop()
	}()

	// Emit a burst of DA1/DA2/DSR/CPR/DECRQM queries that write into cvt's unbuffered io.Pipe.
	var burst bytes.Buffer
	for i := 0; i < 40; i++ {
		burst.WriteString("\x1b[c\x1b[>c\x1b[5n\x1b[6n\x1b[?2026$p")
	}
	pty.readCh <- burst.Bytes()

	infoCh := make(chan termhostproto.SessionMeta, 1)
	go func() {
		infoCh <- d.info()
	}()

	select {
	case <-infoCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon deadlocked holding d.mu during terminal query burst")
	}

	// Drain verification: at least one response must reach PTY stdin.
	select {
	case got := <-pty.writeCh:
		if len(got) == 0 {
			t.Fatalf("expected non-empty query response")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected emulator query response written back to PTY")
	}

	close(pty.readCh)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("readLoop did not exit cleanly")
	}
}

func TestHandleClientDetachSubClosesPipe(t *testing.T) {
	pty := &mockQueryPTY{
		readCh:  make(chan []byte, 4),
		writeCh: make(chan []byte, 4),
	}
	d := newSessionDaemon("term-detach-close-test", "linux", pty, "", "", "", 100, 24)
	defer d.emu.Close()

	c, s := net.Pipe()
	defer c.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.handleClient(s)
	}()

	if err := termhostproto.WriteJSONFrame(c, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action:     "attach",
		RenderMode: "vt",
		Cols:       100,
		Rows:       24,
	}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(c, termhostproto.MsgHelloResp, &resp); err != nil || !resp.OK {
		t.Fatalf("read hello resp failed: resp=%+v err=%v", resp, err)
	}
	// Drain initial matched VT snapshot frame so handleClient enters its ReadFrame loop.
	_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, _, _ = termhostproto.ReadFrame(c)
	_ = c.SetReadDeadline(time.Time{})

	// Find subscriber registered in d.subs, then simulate slow-subscriber eviction.
	var target *daemonSub
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		for _, sub := range d.subs {
			target = sub
		}
		d.mu.Unlock()
		if target != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if target == nil {
		t.Fatalf("subscriber was not registered")
	}
	d.detachSub(target)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("handleClient hung after detachSub instead of closing pipe")
	}

	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := termhostproto.ReadFrame(c); err == nil {
		t.Fatalf("expected client read to receive EOF after detachSub")
	}
}

func TestTrackedDECModesWin32InputSnapshot(t *testing.T) {
	emu := cvt.NewEmulator(80, 24)
	defer emu.Close()
	modes := newTrackedDECModes()
	emu.SetCallbacks(cvt.Callbacks{
		EnableMode:  func(m ansi.Mode) { modes.set(m, true) },
		DisableMode: func(m ansi.Mode) { modes.set(m, false) },
	})
	_, _ = emu.Write([]byte("\x1b[?9001h\x1b[?2004h\x1b[?1004hhello"))
	snapOn := string(renderMatchedSnapshot(emu, modes))
	if !strings.Contains(snapOn, "\x1b[?9001h") || !strings.Contains(snapOn, "\x1b[?2004h") || !strings.Contains(snapOn, "\x1b[?1004h") {
		t.Fatalf("expected matched snapshot to restore ?9001h, ?2004h, and ?1004h, got %q", snapOn)
	}
	framed, _ := renderFramedFrame(emu, 60, 20, nil, modes)
	framedStr := string(framed)
	if !strings.Contains(framedStr, "\x1b[?1004l") || !strings.Contains(framedStr, "\x1b[?2004h") || !strings.Contains(framedStr, "\x1b[?9001h") {
		t.Fatalf("expected framed full paint to reset ?1004l while preserving ?2004h and ?9001h, got %q", framedStr)
	}
	_, _ = emu.Write([]byte("\x1b[?9001l\x1b[?2004l\x1b[?1004l"))
	snapOff := string(renderMatchedSnapshot(emu, modes))
	if !strings.Contains(snapOff, "\x1b[?9001l") || !strings.Contains(snapOff, "\x1b[?2004l") || !strings.Contains(snapOff, "\x1b[?1004l") {
		t.Fatalf("expected matched snapshot to reset ?9001l, ?2004l, and ?1004l, got %q", snapOff)
	}
}

func TestMatchedSnapshotPreservesSoftWrapAcrossScreenAndScrollback(t *testing.T) {
	// Width 10, Height 4:
	// Row 0..1 (scrollback): "echo abcd " + "efgh" -> wraps at explicit trailing space (col 9)
	// Row 2 (scrollback): "0123456789" + "\r\n" -> exact full width, HARD newline (must NOT wrap!)
	// Row 3..4 (screen): "abcdefghi中" -> '中' (width 2) wraps from col 9 to next row col 0!
	// Row 5 (screen): "done"
	const w, h = 10, 4
	emu := cvt.NewEmulator(w, h)
	defer emu.Close()
	emu.SetScrollbackSize(100)
	wraps := newSoftWrapTracker(w, h, 100)
	modes := newTrackedDECModes()

	feed := func(s string) {
		b := []byte(s)
		_, _ = emu.Write(b)
		wraps.Feed(b, emu.ScrollbackLen())
	}

	feed("echo abcd efgh\r\n")
	feed("0123456789\r\n")
	feed("abcdefghi中\r\n")
	feed("done")

	sbLen := emu.ScrollbackLen()
	if sbLen < 2 {
		t.Fatalf("expected at least 2 scrollback lines, got %d", sbLen)
	}
	if !wraps.RowWraps(0, sbLen) {
		t.Fatalf("expected row 0 ('echo abcd ') to soft-wrap onto row 1 ('efgh')")
	}
	if wraps.RowWraps(1, sbLen) {
		t.Fatalf("expected row 1 ('efgh') to end with hard break")
	}
	if wraps.RowWraps(2, sbLen) {
		t.Fatalf("expected exact-width row 2 ('0123456789') to end with hard break")
	}
	if !wraps.RowWraps(3, sbLen) {
		t.Fatalf("expected row 3 ('abcdefghi' + wide wrap) to soft-wrap onto row 4 ('中')")
	}
	if wraps.RowWraps(4, sbLen) {
		t.Fatalf("expected row 4 ('中') to end with hard break")
	}

	snap := renderMatchedSnapshotWithWraps(emu, modes, wraps)

	// Replay snapshot into a fresh emulator + fresh wrap tracker (simulating a reconnecting client).
	emu2 := cvt.NewEmulator(w, h)
	defer emu2.Close()
	emu2.SetScrollbackSize(100)
	wraps2 := newSoftWrapTracker(w, h, 100)
	_, _ = emu2.Write(snap)
	wraps2.Feed(snap, emu2.ScrollbackLen())

	sbLen2 := emu2.ScrollbackLen()
	if sbLen2 != sbLen {
		t.Fatalf("scrollback len mismatch after snapshot replay: got %d want %d (snap=%q)", sbLen2, sbLen, string(snap))
	}
	for i := 0; i < sbLen+h; i++ {
		if wraps2.RowWraps(i, sbLen2) != wraps.RowWraps(i, sbLen) {
			t.Fatalf("row %d wrap mismatch after replay: got %v want %v (snap=%q)",
				i, wraps2.RowWraps(i, sbLen2), wraps.RowWraps(i, sbLen), string(snap))
		}
	}
	// Verify cell contents match row-for-row, including '中' at col 0 of the wrapped row.
	rowStr := func(e *cvt.Emulator, y int) string {
		var b strings.Builder
		for x := 0; x < w; x++ {
			if c := e.CellAt(x, y); c != nil && c.Content != "" {
				b.WriteString(c.Content)
			} else if c != nil && c.Width == 0 {
				continue
			} else {
				b.WriteByte(' ')
			}
		}
		return strings.TrimRight(b.String(), " ")
	}
	for y := 0; y < h; y++ {
		if got, want := rowStr(emu2, y), rowStr(emu, y); got != want {
			t.Fatalf("screen row %d mismatch after replay: got %q want %q", y, got, want)
		}
	}
}

func TestResizeEmulatorWithReflowHeightShrinkAndGrowMatchesConPTY(t *testing.T) {
	emu := cvt.NewEmulator(80, 20)
	defer emu.Close()
	emu.SetScrollbackSize(1000)
	wraps := newSoftWrapTracker(80, 20, 1000)

	var sb strings.Builder
	for i := 1; i <= 30; i++ {
		sb.WriteString(fmt.Sprintf("LINE-%02d\r\n", i))
	}
	sb.WriteString("PS C:\\> ")
	raw := []byte(sb.String())
	_, _ = emu.Write(raw)
	wraps.Feed(raw, emu.ScrollbackLen())

	rowText := func(e *cvt.Emulator, y int) string {
		var b strings.Builder
		for x := 0; x < e.Width(); x++ {
			if c := e.CellAt(x, y); c != nil && c.Width > 0 && c.Content != "" {
				b.WriteString(c.Content)
			} else if c == nil || c.Width != 0 {
				b.WriteByte(' ')
			}
		}
		return strings.TrimRight(b.String(), " ")
	}

	if cur := emu.CursorPosition(); cur.X != 8 || cur.Y != 19 {
		t.Fatalf("initial cursor want (8,19) got (%d,%d)", cur.X, cur.Y)
	}
	if emu.ScrollbackLen() != 11 {
		t.Fatalf("initial scrollback want 11 got %d", emu.ScrollbackLen())
	}

	// Shrink 80x20 -> 80x10: top 10 screen rows (LINE-12..LINE-21) must push to scrollback,
	// keeping LINE-22..LINE-30 + "PS C:\> " on screen and cursor at (8,9).
	resizeEmulatorWithReflow(emu, wraps, 80, 10)
	if emu.ScrollbackLen() != 21 {
		t.Fatalf("after shrink scrollback want 21 got %d", emu.ScrollbackLen())
	}
	if cur := emu.CursorPosition(); cur.X != 8 || cur.Y != 9 {
		t.Fatalf("after shrink cursor want (8,9) got (%d,%d)", cur.X, cur.Y)
	}
	if got := rowText(emu, 0); got != "LINE-22" {
		t.Fatalf("after shrink row 0 want LINE-22 got %q", got)
	}
	if got := rowText(emu, 9); got != "PS C:\\>" {
		t.Fatalf("after shrink row 9 want 'PS C:\\>' got %q", got)
	}

	// Grow 80x10 -> 80x20: LINE-22..PS C:\> stays at rows 0..9, rows 10..19 stay blank,
	// cursor stays at (8,9) — matching OpenConsole ConPTY so reconnect snapshots never
	// place old history under the live prompt cursor.
	resizeEmulatorWithReflow(emu, wraps, 80, 20)
	if cur := emu.CursorPosition(); cur.X != 8 || cur.Y != 9 {
		t.Fatalf("after grow cursor want (8,9) got (%d,%d)", cur.X, cur.Y)
	}
	if got := rowText(emu, 0); got != "LINE-22" || rowText(emu, 9) != "PS C:\\>" || rowText(emu, 10) != "" {
		t.Fatalf("after grow unexpected screen rows: r0=%q r9=%q r10=%q", rowText(emu, 0), rowText(emu, 9), rowText(emu, 10))
	}
}

func TestResizeEmulatorWithReflowWidthCJKAndSoftWrap(t *testing.T) {
	emu := cvt.NewEmulator(12, 8)
	defer emu.Close()
	emu.SetScrollbackSize(100)
	wraps := newSoftWrapTracker(12, 8, 100)

	raw := []byte("echo abcd efgh\r\nabcdefghi中文字end")
	_, _ = emu.Write(raw)
	wraps.Feed(raw, emu.ScrollbackLen())

	// Narrow 12x8 -> 7x8 -> widen 7x8 -> 24x8 and verify full logical reconstruction + cursor.
	resizeEmulatorWithReflow(emu, wraps, 7, 8)
	resizeEmulatorWithReflow(emu, wraps, 24, 8)

	rowText := func(e *cvt.Emulator, y int) string {
		var b strings.Builder
		for x := 0; x < e.Width(); x++ {
			if c := e.CellAt(x, y); c != nil && c.Width > 0 && c.Content != "" {
				b.WriteString(c.Content)
			} else if c == nil || c.Width != 0 {
				b.WriteByte(' ')
			}
		}
		return strings.TrimRight(b.String(), " ")
	}
	if got := rowText(emu, 0); got != "echo abcd efgh" {
		t.Fatalf("row 0 after reflow want 'echo abcd efgh' got %q", got)
	}
	if got := rowText(emu, 1); got != "abcdefghi中文字end" {
		t.Fatalf("row 1 after reflow want 'abcdefghi中文字end' got %q", got)
	}
	// Display width of "abcdefghi中文字end" = 9 + 6 + 3 = 18.
	if cur := emu.CursorPosition(); cur.X != 18 || cur.Y != 1 {
		t.Fatalf("cursor after reflow want (18,1) got (%d,%d)", cur.X, cur.Y)
	}
}

func TestDaemonSubBurstCoalescesAndResyncsInsteadOfDropping(t *testing.T) {
	sub := newDaemonSub(1, true)
	chunk := bytes.Repeat([]byte("A"), 64*1024)
	// Push 8 MiB (> maxSubPendingBytes = 4 MiB) without draining.
	for i := 0; i < 128; i++ {
		if !sub.enqueueData(uint64(i+1), chunk) {
			t.Fatalf("vtMode subscriber must not be dropped on burst overflow (iter %d)", i)
		}
	}
	sub.qMu.Lock()
	resync := sub.needsResync
	pend := len(sub.pendingData)
	sub.qMu.Unlock()
	if !resync || pend != 0 {
		t.Fatalf("expected vtMode burst overflow to clear pendingData and set needsResync=true, got resync=%v pend=%d", resync, pend)
	}
	// A full snapshot supersedes needsResync cleanly.
	if !sub.enqueueSnapshot(999, []byte("\x1b[2J\x1b[Hok")) {
		t.Fatalf("expected enqueueSnapshot to succeed")
	}
	sub.qMu.Lock()
	if sub.needsResync || string(sub.pendingData) != "\x1b[2J\x1b[Hok" {
		sub.qMu.Unlock()
		t.Fatalf("expected snapshot to clear needsResync and set pendingData")
	}
	sub.qMu.Unlock()
}
