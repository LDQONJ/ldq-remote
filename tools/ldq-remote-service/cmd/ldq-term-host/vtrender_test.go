//go:build windows || darwin || linux

package main

import (
	"bytes"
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
	outLarge, stLarge := renderFramedFrame(emu, 20, 8, nil, false)
	sLarge := string(outLarge)
	if !strings.Contains(sLarge, "│") || !strings.Contains(sLarge, "─") || !strings.Contains(sLarge, "┘") {
		t.Fatalf("expected tmux-style border in larger viewport, got %q", sLarge)
	}
	if !strings.Contains(sLarge, "12×5") {
		t.Fatalf("expected remote size hint in status bar, got %q", sLarge)
	}
	// Diff render with no changes emits 0 bytes.
	diffEmpty, _ := renderFramedFrame(emu, 20, 8, stLarge, false)
	if len(diffEmpty) != 0 {
		t.Fatalf("expected empty diff frame, got %d bytes", len(diffEmpty))
	}

	// Smaller viewport crops safely and splits wide CJK char cleanly without panic or column shift.
	_, _ = emu.Write([]byte("\x1b[1;4H")) // cursor inside wide char column
	outSmall, stSmall := renderFramedFrame(emu, 6, 5, nil, false)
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

	var modes trackedDECModes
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

func TestActivateSubResizePreservesAlreadyMatchedClient(t *testing.T) {
	emu := cvt.NewEmulator(120, 30)
	defer emu.Close()
	_, _ = emu.Write([]byte("prompt>"))

	active := &daemonSub{id: 1, ch: make(chan daemonOutMsg, 64), vtMode: true, viewCols: 120, viewRows: 30, isFramed: false}
	passive := &daemonSub{id: 2, ch: make(chan daemonOutMsg, 64), vtMode: true, viewCols: 100, viewRows: 25, isFramed: true}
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
	if len(active.ch) != 0 {
		t.Fatalf("expected active matched client not to receive synthetic snapshot on self-resize, got %d msgs", len(active.ch))
	}
	if len(passive.ch) == 0 {
		t.Fatalf("expected passive framed client to receive refreshed frame")
	}
}

func TestFramedDiffPreservesRightmostColumn(t *testing.T) {
	emu := cvt.NewEmulator(12, 4)
	defer emu.Close()
	_, _ = emu.Write([]byte("123456789012\r\nABCDEFGHIJKL"))

	full, st := renderFramedFrame(emu, 10, 4, nil, false)
	outer := cvt.NewEmulator(10, 4)
	defer outer.Close()
	_, _ = outer.Write(full)

	// Update row 0 so all 10 visible columns are occupied (cursor at col 1 keeps crop origin = 0), then diff-render.
	_, _ = emu.Write([]byte("\x1b[1;1Habcdefghij\x1b[1;1H"))
	diff, _ := renderFramedFrame(emu, 10, 4, st, false)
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

	var modes trackedDECModes
	snap := renderMatchedSnapshot(emu, modes)
	idxShow := bytes.Index(snap, []byte("\x1b[?25h"))
	idxAlt := bytes.Index(snap, []byte("\x1b[?1049h"))
	idxHide := bytes.Index(snap, []byte("\x1b[?25l"))
	if idxShow < 0 || idxAlt < 0 || idxHide < 0 || !(idxShow < idxAlt && idxAlt < idxHide) {
		t.Fatalf("alt snapshot must emit ?25h before ?1049h and ?25l after, got %q", string(snap))
	}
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
