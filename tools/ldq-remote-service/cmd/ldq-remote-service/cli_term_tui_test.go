package main

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"charm.land/cvt"
	tunnel "com.ldq/ldq-tunnel"
	"github.com/mattn/go-runewidth"
)

func TestTUIInputParserSGRMouseAndBracketedPaste(t *testing.T) {
	var p tuiInputParser

	// Arrow key must flush immediately without waiting for ESC timeout.
	evs := p.Feed([]byte("\x1b[Ahello"))
	if len(evs) != 1 || evs[0].Kind != tuiInputBytes || string(evs[0].Bytes) != "\x1b[Ahello" {
		t.Fatalf("expected immediate arrow+text emission, got %#v", evs)
	}
	if p.HasPending() {
		t.Fatalf("expected no pending bytes after arrow key")
	}

	// SGR mouse split across two reads.
	evs1 := p.Feed([]byte("x\x1b[<0;12"))
	if len(evs1) != 1 || evs1[0].Kind != tuiInputBytes || string(evs1[0].Bytes) != "x" {
		t.Fatalf("expected leading 'x' emitted, got %#v", evs1)
	}
	if !p.HasPending() {
		t.Fatalf("expected incomplete SGR mouse to stay pending")
	}
	evs2 := p.Feed([]byte(";5M\x1b[<64;20;8M"))
	if len(evs2) != 2 || evs2[0].Kind != tuiInputMouse || evs2[1].Kind != tuiInputMouse {
		t.Fatalf("expected 2 mouse events, got %#v", evs2)
	}
	if evs2[0].Mouse.Button != 0 || evs2[0].Mouse.Col != 12 || evs2[0].Mouse.Row != 5 || evs2[0].Mouse.Release {
		t.Fatalf("unexpected first mouse event: %+v", evs2[0].Mouse)
	}
	if !evs2[1].Mouse.IsWheelUp() || evs2[1].Mouse.Col != 20 || evs2[1].Mouse.Row != 8 {
		t.Fatalf("unexpected wheel event: %+v", evs2[1].Mouse)
	}

	// Bracketed paste split across chunks, containing 0x1d (must not split paste).
	if out := p.Feed([]byte("\x1b[20")); len(out) != 0 {
		t.Fatalf("expected partial paste start buffered, got %#v", out)
	}
	if out := p.Feed([]byte("0~line1\n\x1dline2\x1b[20")); len(out) != 0 {
		t.Fatalf("expected paste body buffered until end marker, got %#v", out)
	}
	evs3 := p.Feed([]byte("1~after"))
	if len(evs3) != 2 || evs3[0].Kind != tuiInputPaste || string(evs3[0].Paste) != "line1\n\x1dline2" {
		t.Fatalf("unexpected paste event: %#v", evs3)
	}
	if evs3[1].Kind != tuiInputBytes || string(evs3[1].Bytes) != "after" {
		t.Fatalf("unexpected trailing bytes after paste: %#v", evs3[1])
	}

	// Lone ESC held pending, then flushed by FlushPending.
	if out := p.Feed([]byte{0x1b}); len(out) != 0 || !p.HasPending() {
		t.Fatalf("expected lone ESC pending, out=%#v pending=%v", out, p.HasPending())
	}
	flushed := p.FlushPending()
	if len(flushed) != 1 || flushed[0].Kind != tuiInputBytes || !bytes.Equal(flushed[0].Bytes, []byte{0x1b}) {
		t.Fatalf("expected flushed ESC, got %#v", flushed)
	}
}

func TestTUIMouseEncodeForRemoteOffset(t *testing.T) {
	m := tuiMouseEvent{Button: 0, Code: 0, Col: 10, Row: 2, Release: false}
	if got := string(m.EncodeForRemote(true)); got != "\x1b[<0;10;1M" {
		t.Fatalf("SGR remote encode mismatch: got %q", got)
	}
	if got := m.EncodeForRemote(false); !bytes.Equal(got, []byte{0x1b, '[', 'M', 32, 42, 33}) {
		t.Fatalf("X10 remote encode mismatch: got %#v", got)
	}
}

func TestTUISelectionExtractAndOSC52(t *testing.T) {
	tab := newTUITab(tunnel.TerminalSessionInfo{
		SessionID:  "term-1",
		Title:      "PowerShell",
		ShellLabel: "PowerShell",
		State:      "running",
	}, nil, 40, 4)
	defer tab.closeLocal()

	_, _ = tab.emu.Write([]byte("line1\r\n你好世界ABC\r\nline3\r\nline4\r\nline5"))
	if tab.emu.ScrollbackLen() < 1 {
		t.Fatalf("expected scrollback populated, got %d", tab.emu.ScrollbackLen())
	}

	// Reverse drag from end of row 1 ("你好世界ABC") up to col 0 of row 0 ("line1").
	tab.sel = &tuiSelection{
		startRow: 1,
		startCol: 10,
		endRow:   0,
		endCol:   0,
	}
	got := tab.extractSelectionText(40)
	want := "line1\n你好世界ABC"
	if got != want {
		t.Fatalf("selection text mismatch:\ngot:  %q\nwant: %q", got, want)
	}

	osc := buildOSC52CopySeq(got)
	wantOSC := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(got)) + "\x07"
	if osc != wantOSC {
		t.Fatalf("OSC 52 mismatch: got %q want %q", osc, wantOSC)
	}
}

func TestTUIRenderFrameTabBarHitsModalsAndDiff(t *testing.T) {
	t1 := newTUITab(tunnel.TerminalSessionInfo{SessionID: "t1", Title: "PowerShell", State: "running"}, nil, 80, 23)
	t2 := newTUITab(tunnel.TerminalSessionInfo{SessionID: "t2", Title: "CMD", State: "running"}, nil, 80, 23)
	defer t1.closeLocal()
	defer t2.closeLocal()
	_, _ = t1.emu.Write([]byte("PS C:\\> dir"))

	ui := &termTUI{
		peerName:        "HUAWEI",
		hostOS:          "windows",
		tunnelConnected: true,
		routeBrief:      "P2P 22ms",
		width:           80,
		height:          24,
		tabs:            []*tuiTab{t1, t2},
		activeIdx:       0,
		availableShells: []tunnel.TerminalShellOption{
			{ID: "pwsh", Label: "PowerShell 7"},
			{ID: "cmd", Label: "CMD"},
		},
	}

	f1 := ui.buildFrame()
	if f1.w != 80 || f1.h != 24 || !f1.curVisible {
		t.Fatalf("unexpected frame metadata: w=%d h=%d curVis=%v", f1.w, f1.h, f1.curVisible)
	}
	if f1.curY != 1 {
		t.Fatalf("expected active cursor offset by +1 row for tab bar, got curY=%d", f1.curY)
	}
	seenKinds := make(map[string]int)
	for _, hr := range f1.hitRegions {
		seenKinds[hr.kind]++
	}
	for _, k := range []string{"tab", "close", "new", "prefix", "help", "detach"} {
		if seenKinds[k] == 0 {
			t.Fatalf("missing hit region %q in tab bar: %+v", k, f1.hitRegions)
		}
	}

	fullOut := renderTUIFrameDiff(nil, f1)
	if !bytes.Contains(fullOut, []byte("\x1b[?2026h")) || !bytes.Contains(fullOut, []byte("\x1b[?2026l")) {
		t.Fatalf("expected synchronized output wrapper")
	}
	if !bytes.Contains(fullOut, []byte("\x1b[0 q")) {
		t.Fatalf("expected default DECSCUSR 0 when remote cursor style not explicitly changed")
	}
	// Identical frame diff must produce 0 bytes.
	if emptyDiff := renderTUIFrameDiff(f1, ui.buildFrame()); len(emptyDiff) != 0 {
		t.Fatalf("expected empty diff for identical frame, got %d bytes", len(emptyDiff))
	}

	// Render all 3 modals on a compact viewport without panicking.
	ui.width, ui.height = 46, 14
	for _, m := range []tuiModalKind{tuiModalShellPicker, tuiModalRename, tuiModalHelp} {
		ui.modal = m
		if m == tuiModalRename {
			ui.renameBuf = []rune("测试标签")
			ui.renameCursor = 2
		}
		mf := ui.buildFrame()
		out := renderTUIFrameDiff(nil, mf)
		if len(out) == 0 {
			t.Fatalf("modal %v produced empty output", m)
		}
		if m == tuiModalRename && !mf.curVisible {
			t.Fatalf("rename modal must display cursor inside input box")
		}
	}
	if !strings.Contains(string(renderTUIFrameDiff(nil, ui.buildFrame())), "快捷键") {
		t.Fatalf("help modal should include shortcut legend")
	}

	// Verify prefix-armed hints across wide and compact terminal widths.
	ui.modal = tuiModalNone
	ui.prefixArmed = true
	for _, tc := range []struct {
		w    int
		want string
	}{
		{140, "Ctrl+] 快捷键: n新建  1-9/←→切换  r重命名  x关闭  d分离  ?帮助  Esc取消"},
		{90, "Ctrl+]: n新建 1-9/←→切换 r重命名 x关闭 d分离 ?帮助 Esc取消"},
		{70, "Ctrl+]: n新建 1-9切换 r重命名 x关闭 d分离 ?帮助"},
		{50, "Ctrl+]: n新建 x关闭 d分离 ?帮助"},
	} {
		ui.width = tc.w
		pf := ui.buildFrame()
		var rowText strings.Builder
		for _, cell := range pf.rows[0] {
			if cell.Width > 0 {
				rowText.WriteString(cell.Content)
			}
		}
		if !strings.Contains(rowText.String(), tc.want) {
			t.Fatalf("width=%d: expected prefix hint %q in top bar, got %q", tc.w, tc.want, rowText.String())
		}
	}

	// Verify full-width right-edge characters (ASCII and wide CJK) are NOT erased by EL0 (\x1b[K)
	// when DECAWM (\x1b[?7l) keeps the cursor on the rightmost column.
	ui.prefixArmed = false
	ui.width, ui.height = 20, 4
	tEdge := newTUITab(tunnel.TerminalSessionInfo{SessionID: "edge", Title: "Edge", State: "running"}, nil, 20, 3)
	defer tEdge.closeLocal()
	_, _ = tEdge.emu.Write([]byte("\x1b[1;1H123456789012345xhigh\x1b[2;1H123456789012345678中"))
	ui.tabs = []*tuiTab{tEdge}
	ui.activeIdx = 0

	edgeFullFrame := ui.buildFrame()
	edgeFullOut := renderTUIFrameDiff(nil, edgeFullFrame)
	if bytes.Contains(edgeFullOut, []byte("xhigh\x1b[0m\x1b[K")) || bytes.Contains(edgeFullOut, []byte("中\x1b[0m\x1b[K")) {
		t.Fatalf("full paint must not emit EL0 after full-width right-edge row: %q", string(edgeFullOut))
	}
	outer := cvt.NewEmulator(20, 4)
	defer outer.Close()
	_, _ = outer.Write(edgeFullOut)
	if c := outer.CellAt(19, 1); c == nil || c.Content != "h" {
		t.Fatalf("full paint lost rightmost ASCII char at col 19: %#v", c)
	}
	if c := outer.CellAt(18, 2); c == nil || c.Content != "中" {
		t.Fatalf("full paint lost rightmost CJK char at col 18: %#v", c)
	}

	// Incremental diff updating a full-width row must preserve col 19, while shrinking a row clears tail.
	_, _ = tEdge.emu.Write([]byte("\x1b[1;1HABCDEFGHIJKLMNOPQRSh\x1b[2;1Hshort\x1b[K"))
	edgeDiffFrame := ui.buildFrame()
	edgeDiffOut := renderTUIFrameDiff(edgeFullFrame, edgeDiffFrame)
	if bytes.Contains(edgeDiffOut, []byte("QRSh\x1b[0m\x1b[K")) {
		t.Fatalf("diff paint must not emit EL0 after full-width right-edge row: %q", string(edgeDiffOut))
	}
	if !bytes.Contains(edgeDiffOut, []byte("short\x1b[0m\x1b[K")) {
		t.Fatalf("diff paint must emit EL0 after shortened row to clear stale tail: %q", string(edgeDiffOut))
	}
	_, _ = outer.Write(edgeDiffOut)
	if c := outer.CellAt(19, 1); c == nil || c.Content != "h" {
		t.Fatalf("diff paint lost rightmost ASCII char at col 19: %#v", c)
	}
	if c := outer.CellAt(18, 2); c != nil && c.Content != "" && c.Content != " " {
		t.Fatalf("diff paint failed to clear stale right tail on shortened row: %#v", c)
	}
}

func TestTUITabBarFlushRightUnderEastAsianLocale(t *testing.T) {
	prevEA := runewidth.DefaultCondition.EastAsianWidth
	runewidth.DefaultCondition.EastAsianWidth = true
	defer func() {
		runewidth.DefaultCondition.EastAsianWidth = prevEA
	}()

	tab := newTUITab(tunnel.TerminalSessionInfo{SessionID: "t1", Title: "btop4win++", State: "running"}, nil, 99, 9)
	defer tab.closeLocal()
	ui := &termTUI{
		peerName:        "HUAWEI",
		tunnelConnected: true,
		routeBrief:      "中继 19ms",
		width:           100,
		height:          10,
		tabs:            []*tuiTab{tab},
		activeIdx:       0,
	}

	frame := ui.buildFrame()
	// Ambiguous symbols ● and × must occupy exactly 1 logical cell to match narrow terminal rendering.
	foundDot, foundClose := false, false
	for _, c := range frame.rows[0] {
		if c.Content == "●" {
			foundDot = true
			if c.Width != 1 {
				t.Fatalf("expected ● width=1, got %d", c.Width)
			}
		}
		if c.Content == "×" {
			foundClose = true
			if c.Width != 1 {
				t.Fatalf("expected × width=1, got %d", c.Width)
			}
		}
	}
	if !foundDot || !foundClose {
		t.Fatalf("expected ● and × in tab bar row (dot=%v close=%v)", foundDot, foundClose)
	}

	out := renderTUIFrameDiff(nil, frame)
	outer := cvt.NewEmulator(100, 10)
	defer outer.Close()
	_, _ = outer.Write(out)

	// Rightmost column must still be the styled "分离" button trailing space (not blank background gap).
	if c := outer.CellAt(99, 0); c == nil || c.Content != " " || c.Style.Bg == nil {
		t.Fatalf("tab bar right edge cell at col 99 lost button background: %#v", c)
	}
	// Verify every click hitbox aligns with the rendered glyph position in the narrow-width emulator.
	for _, hr := range frame.hitRegions {
		switch hr.kind {
		case "close":
			if c := outer.CellAt(hr.startX, 0); c == nil || c.Content != "×" {
				t.Fatalf("close hitbox startX=%d misaligned, rendered=%#v", hr.startX, c)
			}
		case "detach":
			if c := outer.CellAt(hr.startX+1, 0); c == nil || c.Content != "分" {
				t.Fatalf("detach hitbox startX=%d misaligned, rendered=%#v", hr.startX, c)
			}
		}
	}
}
