package main

import (
	"bytes"
	"fmt"
	"image/color"
	"strings"
	"time"

	"charm.land/cvt"
	tunnel "com.ldq/ldq-tunnel"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
)

type tuiTrackedModes struct {
	cursorKeys          bool
	mouse1000           bool
	mouse1002           bool
	mouse1003           bool
	mouse1006           bool
	bracketedPaste      bool
	focusEvents         bool
	cursorStyleExplicit bool
}

func (m *tuiTrackedModes) set(mode ansi.Mode, enabled bool) {
	switch mode {
	case ansi.ModeCursorKeys:
		m.cursorKeys = enabled
	case ansi.ModeMouseNormal:
		if enabled {
			m.mouse1002 = false
			m.mouse1003 = false
		}
		m.mouse1000 = enabled
	case ansi.ModeMouseButtonEvent:
		if enabled {
			m.mouse1000 = false
			m.mouse1003 = false
		}
		m.mouse1002 = enabled
	case ansi.ModeMouseAnyEvent:
		if enabled {
			m.mouse1000 = false
			m.mouse1002 = false
		}
		m.mouse1003 = enabled
	case ansi.ModeMouseExtSgr:
		m.mouse1006 = enabled
	case ansi.ModeBracketedPaste:
		m.bracketedPaste = enabled
	case ansi.ModeFocusEvent:
		m.focusEvents = enabled
	}
}

func (m tuiTrackedModes) mouseActive() bool {
	return m.mouse1000 || m.mouse1002 || m.mouse1003
}

type tuiSelection struct {
	startRow int // absolute line index (0..sbLen-1 scrollback, sbLen..sbLen+paneH-1 screen)
	startCol int // 0-based column
	endRow   int
	endCol   int
	dragging bool
}

func (s *tuiSelection) normalized() (r0, c0, r1, c1 int) {
	r0, c0, r1, c1 = s.startRow, s.startCol, s.endRow, s.endCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	return
}

func (s *tuiSelection) isEmpty() bool {
	return s == nil || (s.startRow == s.endRow && s.startCol == s.endCol)
}

func (s *tuiSelection) contains(absRow, col int) bool {
	if s.isEmpty() {
		return false
	}
	r0, c0, r1, c1 := s.normalized()
	if absRow < r0 || absRow > r1 {
		return false
	}
	if r0 == r1 {
		return col >= c0 && col <= c1
	}
	if absRow == r0 {
		return col >= c0
	}
	if absRow == r1 {
		return col <= c1
	}
	return true
}

type tuiTab struct {
	sessionID   string
	title       string
	customTitle bool
	shellID     string
	shellLabel  string
	username    string
	elevated    bool
	state        string // "running" | "exited" | "disconnected"
	exitCode     int
	errMsg       string
	reconnecting bool

	cli          tuiTermStream
	emu          *cvt.Emulator
	modes        tuiTrackedModes
	scrollOffset int
	hasUnread    bool
	sel          *tuiSelection
	lastSentCols uint16
	lastSentRows uint16
}

func newTUITab(info tunnel.TerminalSessionInfo, cli tuiTermStream, paneW, paneH int) *tuiTab {
	if paneW < 10 {
		paneW = 80
	}
	if paneH < 3 {
		paneH = 24
	}
	emu := cvt.NewEmulator(paneW, paneH)
	emu.SetScrollbackSize(cvt.DefaultScrollbackSize)
	t := &tuiTab{
		sessionID:    info.SessionID,
		title:        strings.TrimSpace(info.Title),
		customTitle:  info.CustomTitle,
		shellID:      info.Shell,
		shellLabel:   info.ShellLabel,
		username:     info.Username,
		elevated:     info.Elevated,
		state:        info.State,
		exitCode:     info.ExitCode,
		cli:          cli,
		emu:          emu,
		lastSentCols: uint16(paneW),
		lastSentRows: uint16(paneH),
	}
	if t.state == "" {
		t.state = "running"
	}
	if t.title == "" {
		t.title = t.shellLabel
	}
	if t.title == "" {
		t.title = "终端"
	}
	emu.SetCallbacks(cvt.Callbacks{
		EnableMode: func(mode ansi.Mode) {
			t.modes.set(mode, true)
		},
		DisableMode: func(mode ansi.Mode) {
			t.modes.set(mode, false)
		},
		CursorStyle: func(_ cvt.CursorStyle, _ bool) {
			t.modes.cursorStyleExplicit = true
		},
	})
	// Always drain emulator responses so cvt.Write never blocks on DSR/DA queries
	// (the remote ldq-term-host already answers terminal queries locally).
	go func(e *cvt.Emulator) {
		buf := make([]byte, 512)
		for {
			if _, err := e.Read(buf); err != nil {
				return
			}
		}
	}(emu)
	return t
}

func (t *tuiTab) closeLocal() {
	if t == nil {
		return
	}
	if t.cli != nil {
		_ = t.cli.Detach()
		t.cli = nil
	}
	if t.emu != nil {
		_ = t.emu.Close()
		t.emu = nil
	}
}

func (t *tuiTab) maxScrollOffset() int {
	if t == nil || t.emu == nil || t.emu.IsAltScreen() {
		return 0
	}
	return t.emu.ScrollbackLen()
}

func (t *tuiTab) clampScroll() {
	if t == nil {
		return
	}
	maxOff := t.maxScrollOffset()
	if t.scrollOffset > maxOff {
		t.scrollOffset = maxOff
	}
	if t.scrollOffset < 0 {
		t.scrollOffset = 0
	}
}

// lineAt returns cells for absolute line index absRow (0..sbLen-1 scrollback, sbLen..sbLen+h-1 live screen).
func (t *tuiTab) lineAt(absRow, w int) []uv.Cell {
	row := make([]uv.Cell, w)
	if t == nil || t.emu == nil {
		for x := range row {
			row[x] = uv.EmptyCell
		}
		return row
	}
	sbLen := 0
	var sb *cvt.Scrollback
	if !t.emu.IsAltScreen() {
		sb = t.emu.Scrollback()
		if sb != nil {
			sbLen = sb.Len()
		}
	}
	if absRow < sbLen && sb != nil {
		src := sb.Line(absRow)
		for x := 0; x < w; x++ {
			if x < len(src) {
				row[x] = src[x]
			} else {
				row[x] = uv.EmptyCell
			}
		}
		return row
	}
	scrY := absRow - sbLen
	scrH := t.emu.Height()
	for x := 0; x < w; x++ {
		if scrY >= 0 && scrY < scrH {
			if c := t.emu.CellAt(x, scrY); c != nil {
				row[x] = *c
				continue
			}
		}
		row[x] = uv.EmptyCell
	}
	return row
}

// extractSelectionText collects UTF-8 text from the tab's current mouse selection.
func (t *tuiTab) extractSelectionText(paneW int) string {
	if t == nil || t.sel == nil || t.sel.isEmpty() {
		return ""
	}
	r0, c0, r1, c1 := t.sel.normalized()
	var lines []string
	for r := r0; r <= r1; r++ {
		cells := t.lineAt(r, paneW)
		startX := 0
		endX := paneW - 1
		if r == r0 {
			startX = c0
		}
		if r == r1 {
			endX = c1
		}
		if startX < 0 {
			startX = 0
		}
		if endX >= paneW {
			endX = paneW - 1
		}
		var b strings.Builder
		for x := startX; x <= endX; {
			c := cells[x]
			if c.Width == 0 && c.Content == "" {
				// Continuation cell of a wide rune.
				if x == startX && x > 0 && cells[x-1].Width > 1 {
					b.WriteString(cells[x-1].Content)
				}
				x++
				continue
			}
			if c.Content == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(c.Content)
			}
			if c.Width > 1 {
				x += c.Width
			} else {
				x++
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

type tuiHitRegion struct {
	startX int // 0-based inclusive
	endX   int // 0-based exclusive
	kind   string
	tabIdx int
}

type tuiModalKind int

const (
	tuiModalNone tuiModalKind = iota
	tuiModalShellPicker
	tuiModalRename
	tuiModalHelp
)

type tuiModalRect struct {
	x, y, w, h int // 0-based outer terminal coordinates
}

func (r tuiModalRect) contains(col0, row0 int) bool {
	return col0 >= r.x && col0 < r.x+r.w && row0 >= r.y && row0 < r.y+r.h
}

type tuiRenderedFrame struct {
	w, h                int
	rows                [][]uv.Cell
	curX, curY          int // 0-based outer terminal coords
	curVisible          bool
	cursorStyle         cvt.CursorStyle
	cursorBlink         bool
	cursorStyleExplicit bool
	hitRegions          []tuiHitRegion
	modalRect           tuiModalRect
	pickerItemRows      []int // outer 0-based Y row for each shell option
	pickerElevRow       int   // outer 0-based Y row for elevation toggle
}

var (
	colBarBg         = color.RGBA{22, 25, 32, 255}
	colBarFg         = color.RGBA{161, 161, 170, 255}
	colHostBg        = color.RGBA{34, 39, 50, 255}
	colHostFg        = color.RGBA{228, 228, 231, 255}
	colOnlineDot     = color.RGBA{52, 211, 153, 255}
	colWarnDot       = color.RGBA{251, 191, 36, 255}
	colDangerDot     = color.RGBA{248, 113, 113, 255}
	colTabActBg      = color.RGBA{244, 244, 245, 255}
	colTabActFg      = color.RGBA{17, 24, 39, 255}
	colTabActClose   = color.RGBA{107, 114, 128, 255}
	colTabInactBg    = color.RGBA{36, 40, 50, 255}
	colTabInactFg    = color.RGBA{180, 184, 194, 255}
	colTabInactClose = color.RGBA{113, 113, 122, 255}
	colBtnBg         = color.RGBA{42, 47, 58, 255}
	colBtnFg         = color.RGBA{228, 228, 231, 255}
	colPrefixBg      = color.RGBA{37, 99, 235, 255}
	colPrefixFg      = color.RGBA{255, 255, 255, 255}
	colScrollBg      = color.RGBA{180, 83, 9, 255}
	colScrollFg      = color.RGBA{255, 251, 235, 255}
	colToastBg       = color.RGBA{16, 120, 82, 255}
	colToastErrBg    = color.RGBA{185, 28, 28, 255}
	colToastFg       = color.RGBA{255, 255, 255, 255}
	colSelBg         = color.RGBA{38, 79, 120, 255}
	colSelFg         = color.RGBA{248, 250, 252, 255}
	colModalBg       = color.RGBA{24, 27, 35, 255}
	colModalBorder   = color.RGBA{75, 85, 105, 255}
	colModalTitle    = color.RGBA{244, 244, 245, 255}
	colModalText     = color.RGBA{209, 213, 219, 255}
	colModalMuted    = color.RGBA{138, 146, 160, 255}
	colModalSelBg    = color.RGBA{59, 130, 246, 255}
	colModalSelFg    = color.RGBA{255, 255, 255, 255}
	colInputBg       = color.RGBA{15, 18, 24, 255}
	colInputFg       = color.RGBA{250, 250, 250, 255}
	colExitBannerBg  = color.RGBA{55, 28, 32, 255}
	colExitBannerFg  = color.RGBA{254, 202, 202, 255}
)

func fillRow(w int, style uv.Style) []uv.Cell {
	row := make([]uv.Cell, w)
	for i := range row {
		row[i] = uv.Cell{Content: " ", Width: 1, Style: style}
	}
	return row
}

// writeTextToRow writes s into row starting at col x up to maxX (exclusive), returning next column.
func writeTextToRow(row []uv.Cell, x, maxX int, s string, style uv.Style) int {
	if maxX > len(row) {
		maxX = len(row)
	}
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if rw <= 0 {
			continue
		}
		if x+rw > maxX {
			break
		}
		row[x] = uv.Cell{Content: string(r), Width: rw, Style: style}
		if rw == 2 && x+1 < maxX {
			row[x+1] = uv.Cell{Content: "", Width: 0, Style: style}
		}
		x += rw
	}
	return x
}

func truncateDisplayWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= maxW {
		return s
	}
	if maxW <= 1 {
		return "…"
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if rw <= 0 {
			continue
		}
		if w+rw > maxW-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteRune('…')
	return b.String()
}

func tuiCursorStyleSeq(style cvt.CursorStyle, blink, explicit bool) string {
	if !explicit {
		return "\x1b[0 q"
	}
	switch style {
	case cvt.CursorUnderline:
		if blink {
			return "\x1b[3 q"
		}
		return "\x1b[4 q"
	case cvt.CursorBar:
		if blink {
			return "\x1b[5 q"
		}
		return "\x1b[6 q"
	default:
		if blink {
			return "\x1b[1 q"
		}
		return "\x1b[2 q"
	}
}

func tuiCellPlainBlank(c uv.Cell) bool {
	if c.Width > 1 {
		return false
	}
	if c.Content != "" && c.Content != " " {
		return false
	}
	return c.Style.IsZero() && c.Link.IsZero()
}

func tuiRowEqual(a, b []uv.Cell) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Equal(&b[i]) {
			return false
		}
	}
	return true
}

func writeTUIRowCells(buf *bytes.Buffer, line []uv.Cell, trimTrailing bool) int {
	end := len(line)
	if trimTrailing {
		for end > 0 && tuiCellPlainBlank(line[end-1]) {
			if line[end-1].Width == 0 && line[end-1].Content == "" && end >= 2 && line[end-2].Width > 1 {
				break
			}
			end--
		}
	}
	var pen uv.Style
	var link uv.Link
	x := 0
	for x < end {
		c := line[x]
		if c.Width == 0 && c.Content == "" {
			if x > 0 && line[x-1].Width > 1 {
				x++
				continue
			}
			c.Content = " "
			c.Width = 1
		}
		if c.Content == "" {
			c.Content = " "
		}
		if !c.Link.Equal(&link) {
			if !link.IsZero() {
				buf.WriteString("\x1b]8;;\x07")
			}
			if !c.Link.IsZero() {
				fmt.Fprintf(buf, "\x1b]8;%s;%s\x07", c.Link.Params, c.Link.URL)
			}
			link = c.Link
		}
		if !c.Style.Equal(&pen) {
			buf.WriteString(c.Style.Diff(&pen))
			pen = c.Style
		}
		buf.WriteString(c.Content)
		if c.Width > 1 {
			x += c.Width
		} else {
			x++
		}
	}
	if !link.IsZero() {
		buf.WriteString("\x1b]8;;\x07")
	}
	if !pen.IsZero() {
		buf.WriteString("\x1b[0m")
	}
	return x
}

func (ui *termTUI) buildFrame() *tuiRenderedFrame {
	w, h := ui.width, ui.height
	if w < 20 {
		w = 20
	}
	if h < 4 {
		h = 4
	}
	paneH := h - 1
	rows := make([][]uv.Cell, h)
	frame := &tuiRenderedFrame{
		w:             w,
		h:             h,
		rows:          rows,
		pickerElevRow: -1,
	}

	// Row 0: top tab bar.
	rows[0], frame.hitRegions = ui.buildTabBarRow(w)

	// Rows 1..h-1: active tab viewport.
	tab := ui.activeTab()
	if tab != nil && tab.emu != nil {
		tab.clampScroll()
		sbLen := 0
		if !tab.emu.IsAltScreen() {
			sbLen = tab.emu.ScrollbackLen()
		}
		topAbsRow := sbLen - tab.scrollOffset
		if topAbsRow < 0 {
			topAbsRow = 0
		}
		for py := 0; py < paneH; py++ {
			absRow := topAbsRow + py
			line := tab.lineAt(absRow, w)
			if tab.sel != nil && !tab.sel.isEmpty() {
				for x := 0; x < w; x++ {
					if tab.sel.contains(absRow, x) {
						line[x].Style.Bg = colSelBg
						line[x].Style.Fg = colSelFg
					}
				}
			}
			rows[py+1] = line
		}

		// If the active tab's remote process has exited, render a compact action bar on the bottom row.
		if tab.state != "running" && paneH >= 2 {
			bannerStyle := uv.Style{Fg: colExitBannerFg, Bg: colExitBannerBg, Attrs: uv.AttrBold}
			bRow := fillRow(w, bannerStyle)
			msg := fmt.Sprintf(" 会话已退出 (exitCode=%d) · 按 Enter 重开新会话 | x 关闭标签 | d 分离 ", tab.exitCode)
			if tab.state == "disconnected" {
				if tab.reconnecting {
					msg = fmt.Sprintf(" %s | d 分离 ", tab.errMsg)
				} else {
					msg = fmt.Sprintf(" 会话连接已断开 (%s) · 按 Enter 重连 | x 关闭 | d 分离 ", tab.errMsg)
				}
			}
			writeTextToRow(bRow, 0, w, truncateDisplayWidth(msg, w), bannerStyle)
			rows[h-1] = bRow
		}

		// Cursor position for live viewport.
		if ui.modal == tuiModalNone && tab.scrollOffset == 0 && tab.state == "running" {
			cur := tab.emu.CursorPosition()
			cx, cy := cur.X, cur.Y
			if cx < 0 {
				cx = 0
			} else if cx >= w {
				cx = w - 1
			}
			if cy < 0 {
				cy = 0
			} else if cy >= paneH {
				cy = paneH - 1
			}
			frame.curX = cx
			frame.curY = cy + 1 // +1 for tab bar
			frame.curVisible = !tab.emu.CursorHidden()
			frame.cursorStyle, frame.cursorBlink = tab.emu.CursorStyle()
			frame.cursorStyleExplicit = tab.modes.cursorStyleExplicit
		}
	} else {
		emptyStyle := uv.Style{Fg: colModalMuted}
		for py := 0; py < paneH; py++ {
			rows[py+1] = make([]uv.Cell, w)
			for x := 0; x < w; x++ {
				rows[py+1][x] = uv.EmptyCell
			}
		}
		if paneH >= 3 {
			msg := "暂无打开的终端标签页 · 按 Ctrl+] n 新建，或 Ctrl+] d 退出"
			startX := (w - runewidth.StringWidth(msg)) / 2
			if startX < 0 {
				startX = 0
			}
			writeTextToRow(rows[paneH/2+1], startX, w, msg, emptyStyle)
		}
	}

	// Optional modal overlay painted on top of rows.
	switch ui.modal {
	case tuiModalShellPicker:
		ui.drawShellPickerModal(frame)
	case tuiModalRename:
		ui.drawRenameModal(frame)
	case tuiModalHelp:
		ui.drawHelpModal(frame)
	}

	return frame
}

func (ui *termTUI) buildTabBarRow(w int) ([]uv.Cell, []tuiHitRegion) {
	barStyle := uv.Style{Fg: colBarFg, Bg: colBarBg}
	row := fillRow(w, barStyle)
	var hits []tuiHitRegion

	// Right status / hint segment (compute width first so tabs never collide with it).
	now := time.Now()
	type rightSeg struct {
		text  string
		style uv.Style
		kind  string
	}
	var rightSegs []rightSeg
	active := ui.activeTab()
	if ui.prefixArmed {
		var hint string
		switch {
		case w >= 116:
			hint = " Ctrl+] 快捷键: n新建  1-9/←→切换  r重命名  x关闭  d分离  ?帮助  Esc取消 "
		case w >= 88:
			hint = " Ctrl+]: n新建 1-9/←→切换 r重命名 x关闭 d分离 ?帮助 Esc取消 "
		case w >= 66:
			hint = " Ctrl+]: n新建 1-9切换 r重命名 x关闭 d分离 ?帮助 "
		case w >= 48:
			hint = " Ctrl+]: n新建 x关闭 d分离 ?帮助 "
		default:
			hint = " Ctrl+]: n/x/d/? "
		}
		rightSegs = append(rightSegs, rightSeg{
			text:  hint,
			style: uv.Style{Fg: colPrefixFg, Bg: colPrefixBg, Attrs: uv.AttrBold},
		})
	} else if ui.toastMsg != "" && now.Before(ui.toastUntil) {
		bg := colToastBg
		if ui.toastIsErr {
			bg = colToastErrBg
		}
		rightSegs = append(rightSegs, rightSeg{
			text:  " " + truncateDisplayWidth(ui.toastMsg, max(12, w/2)) + " ",
			style: uv.Style{Fg: colToastFg, Bg: bg, Attrs: uv.AttrBold},
		})
	} else {
		if active != nil && active.scrollOffset > 0 {
			rightSegs = append(rightSegs, rightSeg{
				text:  fmt.Sprintf(" 历史 -%d行 (回到底部) ", active.scrollOffset),
				style: uv.Style{Fg: colScrollFg, Bg: colScrollBg, Attrs: uv.AttrBold},
				kind:  "scroll_bottom",
			})
		}
		if w >= 76 {
			if !ui.disableDetach {
				rightSegs = append(rightSegs,
					rightSeg{text: " Ctrl+] 快捷键 ", style: uv.Style{Fg: colBarFg, Bg: colBarBg}, kind: "prefix"},
				)
			}
			rightSegs = append(rightSegs,
				rightSeg{text: " 帮助 ", style: uv.Style{Fg: colBtnFg, Bg: colTabInactBg}, kind: "help"},
				rightSeg{text: " ", style: barStyle},
				rightSeg{text: " 分离 ", style: uv.Style{Fg: colBtnFg, Bg: colBtnBg}, kind: "detach"},
			)
		} else if w >= 54 {
			if !ui.disableDetach {
				rightSegs = append(rightSegs,
					rightSeg{text: " Ctrl+] ", style: uv.Style{Fg: colBarFg, Bg: colBarBg}, kind: "prefix"},
				)
			}
			rightSegs = append(rightSegs,
				rightSeg{text: " 帮助 ", style: uv.Style{Fg: colBtnFg, Bg: colTabInactBg}, kind: "help"},
				rightSeg{text: " ", style: barStyle},
				rightSeg{text: " 分离 ", style: uv.Style{Fg: colBtnFg, Bg: colBtnBg}, kind: "detach"},
			)
		} else if w >= 36 {
			rightSegs = append(rightSegs,
				rightSeg{text: " 帮助 ", style: uv.Style{Fg: colBtnFg, Bg: colTabInactBg}, kind: "help"},
				rightSeg{text: " ", style: barStyle},
				rightSeg{text: " 分离 ", style: uv.Style{Fg: colBtnFg, Bg: colBtnBg}, kind: "detach"},
			)
		}
	}

	rightWidth := 0
	for _, rs := range rightSegs {
		rightWidth += runewidth.StringWidth(rs.text)
	}
	if rightWidth > w-12 {
		rightSegs = nil
		rightWidth = 0
	}
	rightStartX := w - rightWidth
	if rightWidth > 0 {
		rx := rightStartX
		for _, rs := range rightSegs {
			segStart := rx
			rx = writeTextToRow(row, rx, w, rs.text, rs.style)
			if rs.kind != "" {
				hits = append(hits, tuiHitRegion{startX: segStart, endX: rx, kind: rs.kind, tabIdx: -1})
			}
		}
	}

	// Left host badge: " ● HUAWEI P2P 22ms "
	x := 0
	dotColor := colOnlineDot
	if !ui.tunnelConnected {
		dotColor = colWarnDot
	}
	hostStyle := uv.Style{Fg: colHostFg, Bg: colHostBg, Attrs: uv.AttrBold}
	hostSubStyle := uv.Style{Fg: colBarFg, Bg: colHostBg}
	maxHostText := max(8, min(22, rightStartX/4))
	hostLabel := truncateDisplayWidth(ui.peerName, maxHostText)
	if x+3 < rightStartX {
		x = writeTextToRow(row, x, rightStartX, " ", hostStyle)
		x = writeTextToRow(row, x, rightStartX, "●", uv.Style{Fg: dotColor, Bg: colHostBg})
		x = writeTextToRow(row, x, rightStartX, " "+hostLabel, hostStyle)
		if ui.routeBrief != "" && rightStartX-x > runewidth.StringWidth(ui.routeBrief)+26 {
			x = writeTextToRow(row, x, rightStartX, " "+ui.routeBrief, hostSubStyle)
		}
		x = writeTextToRow(row, x, rightStartX, " ", hostStyle)
		x = writeTextToRow(row, x, rightStartX, " ", barStyle)
	}

	// Middle tabs area: reserve 4 cols for " + " button.
	plusText := " + "
	plusW := runewidth.StringWidth(plusText)
	tabBudgetEnd := rightStartX - plusW - 1
	if tabBudgetEnd < x {
		tabBudgetEnd = x
	}

	// Compute dynamic max title width per tab so all tabs fit nicely when possible.
	maxTitleW := 18
	if len(ui.tabs) > 0 && tabBudgetEnd > x {
		avail := tabBudgetEnd - x
		perTab := avail/len(ui.tabs) - 6 // overhead for " 1: " + " × " + spacer
		if perTab < maxTitleW {
			maxTitleW = perTab
		}
		if maxTitleW < 6 {
			maxTitleW = 6
		}
	}

	// Determine visible tab slice centered/anchored around ui.activeIdx if overflow.
	startIdx := 0
	if ui.activeIdx >= 0 && ui.activeIdx < len(ui.tabs) {
		estWidth := func(idx int) int {
			lbl := truncateDisplayWidth(ui.tabs[idx].title, maxTitleW)
			return runewidth.StringWidth(fmt.Sprintf(" %d:%s × ", idx+1, lbl)) + 1
		}
		total := 0
		for i := range ui.tabs {
			total += estWidth(i)
		}
		if total > tabBudgetEnd-x {
			// Shift startIdx forward until activeIdx fits comfortably.
			for startIdx < ui.activeIdx {
				span := 0
				for i := startIdx; i <= ui.activeIdx; i++ {
					span += estWidth(i)
				}
				if span <= tabBudgetEnd-x-2 {
					break
				}
				startIdx++
			}
		}
	}

	if startIdx > 0 && x+2 <= tabBudgetEnd {
		x = writeTextToRow(row, x, tabBudgetEnd, "‹ ", barStyle)
	}

	for i := startIdx; i < len(ui.tabs); i++ {
		t := ui.tabs[i]
		isAct := i == ui.activeIdx
		bg := colTabInactBg
		fg := colTabInactFg
		closeFg := colTabInactClose
		var attrs uint8
		if isAct {
			bg = colTabActBg
			fg = colTabActFg
			closeFg = colTabActClose
			attrs = uv.AttrBold
		}
		tStyle := uv.Style{Fg: fg, Bg: bg, Attrs: attrs}
		cStyle := uv.Style{Fg: closeFg, Bg: bg}

		title := truncateDisplayWidth(t.title, maxTitleW)
		prefix := fmt.Sprintf(" %d:", i+1)
		dotStr := ""
		dotCol := colOnlineDot
		if t.state != "running" {
			dotStr = "!"
			dotCol = colDangerDot
		} else if t.hasUnread && !isAct {
			dotStr = "•"
			dotCol = colOnlineDot
		}
		needW := runewidth.StringWidth(prefix+dotStr+title) + 3 // " × "
		if x+needW > tabBudgetEnd && i > startIdx {
			if x+1 <= tabBudgetEnd {
				x = writeTextToRow(row, x, tabBudgetEnd, "›", barStyle)
			}
			break
		}
		tabStart := x
		x = writeTextToRow(row, x, tabBudgetEnd, prefix, tStyle)
		if dotStr != "" {
			x = writeTextToRow(row, x, tabBudgetEnd, dotStr, uv.Style{Fg: dotCol, Bg: bg, Attrs: attrs})
		}
		x = writeTextToRow(row, x, tabBudgetEnd, title+" ", tStyle)
		closeStart := x
		x = writeTextToRow(row, x, tabBudgetEnd, "×", cStyle)
		x = writeTextToRow(row, x, tabBudgetEnd, " ", tStyle)
		hits = append(hits,
			tuiHitRegion{startX: tabStart, endX: closeStart, kind: "tab", tabIdx: i},
			tuiHitRegion{startX: closeStart, endX: x, kind: "close", tabIdx: i},
		)
		if x < tabBudgetEnd {
			x = writeTextToRow(row, x, tabBudgetEnd, " ", barStyle)
		}
	}

	// "+" new tab button right after tabs.
	if x+plusW <= rightStartX {
		plusStart := x
		x = writeTextToRow(row, x, rightStartX, plusText, uv.Style{Fg: colBtnFg, Bg: colBtnBg, Attrs: uv.AttrBold})
		hits = append(hits, tuiHitRegion{startX: plusStart, endX: x, kind: "new", tabIdx: -1})
	}

	return row, hits
}

func drawModalBox(rows [][]uv.Cell, x, y, boxW, boxH int, title string) {
	if boxW < 6 || boxH < 3 {
		return
	}
	bgStyle := uv.Style{Fg: colModalText, Bg: colModalBg}
	borderStyle := uv.Style{Fg: colModalBorder, Bg: colModalBg}
	titleStyle := uv.Style{Fg: colModalTitle, Bg: colModalBg, Attrs: uv.AttrBold}

	for dy := 0; dy < boxH; dy++ {
		ry := y + dy
		if ry < 0 || ry >= len(rows) {
			continue
		}
		row := rows[ry]
		for dx := 0; dx < boxW; dx++ {
			rx := x + dx
			if rx < 0 || rx >= len(row) {
				continue
			}
			ch := " "
			st := bgStyle
			switch {
			case dy == 0 && dx == 0:
				ch, st = "╭", borderStyle
			case dy == 0 && dx == boxW-1:
				ch, st = "╮", borderStyle
			case dy == boxH-1 && dx == 0:
				ch, st = "╰", borderStyle
			case dy == boxH-1 && dx == boxW-1:
				ch, st = "╯", borderStyle
			case dy == 0 || dy == boxH-1:
				ch, st = "─", borderStyle
			case dx == 0 || dx == boxW-1:
				ch, st = "│", borderStyle
			}
			row[rx] = uv.Cell{Content: ch, Width: 1, Style: st}
		}
	}
	if title != "" && y >= 0 && y < len(rows) {
		t := " " + truncateDisplayWidth(title, boxW-4) + " "
		writeTextToRow(rows[y], x+2, x+boxW-2, t, titleStyle)
	}
}

func (ui *termTUI) drawShellPickerModal(frame *tuiRenderedFrame) {
	shells := ui.pickerShellOptions()
	boxW := min(48, frame.w-4)
	if boxW < 26 {
		boxW = frame.w
	}
	// Rows: border top + blank + N shells + blank + elev toggle + footer hint + border bottom
	boxH := len(shells) + 6
	if boxH > frame.h-2 {
		boxH = frame.h - 2
	}
	x := (frame.w - boxW) / 2
	y := 1 + (frame.h-1-boxH)/2
	if y < 1 {
		y = 1
	}
	frame.modalRect = tuiModalRect{x: x, y: y, w: boxW, h: boxH}
	pickerTitle := "新建远程终端标签页"
	if ui.isLocal {
		pickerTitle = "新建本机终端标签页"
	}
	drawModalBox(frame.rows, x, y, boxW, boxH, pickerTitle)

	frame.pickerItemRows = make([]int, len(shells))
	for i, sh := range shells {
		ry := y + 2 + i
		frame.pickerItemRows[i] = ry
		if ry >= y+boxH-2 || ry >= len(frame.rows) {
			break
		}
		isSel := i == ui.pickerIdx
		st := uv.Style{Fg: colModalText, Bg: colModalBg}
		if isSel {
			st = uv.Style{Fg: colModalSelFg, Bg: colModalSelBg, Attrs: uv.AttrBold}
			for rx := x + 2; rx < x+boxW-2; rx++ {
				frame.rows[ry][rx] = uv.Cell{Content: " ", Width: 1, Style: st}
			}
		}
		prefix := "  "
		if isSel {
			prefix = "▸ "
		}
		label := fmt.Sprintf("%s%d. %s", prefix, i+1, sh.Label)
		if sh.ID != "" {
			label += fmt.Sprintf(" (%s)", sh.ID)
		}
		writeTextToRow(frame.rows[ry], x+2, x+boxW-2, truncateDisplayWidth(label, boxW-4), st)
	}

	elevRow := y + boxH - 3
	if elevRow > y+1 && elevRow < len(frame.rows) {
		frame.pickerElevRow = elevRow
		mark := "[ ]"
		if ui.pickerElevated {
			mark = "[x]"
		}
		elevLabel := fmt.Sprintf("  %s 管理员 / root 权限启动 (按 a 或 Space 切换)", mark)
		writeTextToRow(frame.rows[elevRow], x+2, x+boxW-2, truncateDisplayWidth(elevLabel, boxW-4), uv.Style{Fg: colModalText, Bg: colModalBg})
	}
	hintRow := y + boxH - 2
	if hintRow > y+1 && hintRow < len(frame.rows) {
		hint := "  ↑↓选择  Enter确认  1-9直选  Esc取消"
		writeTextToRow(frame.rows[hintRow], x+2, x+boxW-2, truncateDisplayWidth(hint, boxW-4), uv.Style{Fg: colModalMuted, Bg: colModalBg})
	}
}

func (ui *termTUI) drawRenameModal(frame *tuiRenderedFrame) {
	boxW := min(50, frame.w-4)
	if boxW < 24 {
		boxW = frame.w
	}
	boxH := 6
	x := (frame.w - boxW) / 2
	y := 1 + (frame.h-1-boxH)/2
	if y < 1 {
		y = 1
	}
	frame.modalRect = tuiModalRect{x: x, y: y, w: boxW, h: boxH}
	drawModalBox(frame.rows, x, y, boxW, boxH, "重命名标签页")

	inputRow := y + 2
	inputX := x + 2
	inputW := boxW - 4
	inStyle := uv.Style{Fg: colInputFg, Bg: colInputBg}
	for rx := inputX; rx < inputX+inputW && rx < len(frame.rows[inputRow]); rx++ {
		frame.rows[inputRow][rx] = uv.Cell{Content: " ", Width: 1, Style: inStyle}
	}

	runes := ui.renameBuf
	curPos := ui.renameCursor
	if curPos < 0 {
		curPos = 0
	}
	if curPos > len(runes) {
		curPos = len(runes)
	}
	// Scroll horizontally inside input box if text is wider than inputW-1.
	viewStart := 0
	for {
		wBeforeCur := runewidth.StringWidth(string(runes[viewStart:curPos]))
		if wBeforeCur < inputW-1 || viewStart >= curPos {
			break
		}
		viewStart++
	}
	visText := string(runes[viewStart:])
	writeTextToRow(frame.rows[inputRow], inputX, inputX+inputW, visText, inStyle)
	curScreenX := inputX + runewidth.StringWidth(string(runes[viewStart:curPos]))
	if curScreenX >= inputX+inputW {
		curScreenX = inputX + inputW - 1
	}
	frame.curX = curScreenX
	frame.curY = inputRow
	frame.curVisible = true
	frame.cursorStyleExplicit = false

	hintRow := y + 4
	if hintRow < len(frame.rows) {
		writeTextToRow(frame.rows[hintRow], x+2, x+boxW-2, truncateDisplayWidth("Enter 保存  Ctrl+U 清空  Esc 取消", boxW-4), uv.Style{Fg: colModalMuted, Bg: colModalBg})
	}
}

func (ui *termTUI) drawHelpModal(frame *tuiRenderedFrame) {
	lines := []string{
		"快捷键（先按 Ctrl+] 再按以下按键）:",
		"  n / c      新建标签页",
		"  1..9       切换到第 1~9 个标签页",
		"  ← / → /Tab 切换到上一个 / 下一个标签页",
		"  r          重命名当前标签页",
		"  x / k      关闭当前标签页",
		"  [ / ]      向上 / 向下翻看历史",
		"  s          手动同步远端标签页",
		"  d / q      退出远程终端（标签页在远端后台运行）",
		"  Ctrl+]     透传 Ctrl+] 到远端",
		"",
		"鼠标与剪贴板:",
		"  点击标题切换标签页 · 点 × 关闭 · 点 + 新建",
		"  鼠标滚轮翻看历史 · 左键拖选自动复制",
		"  按住 Shift 拖动可用外层终端原生选字/粘贴",
		"  粘贴请用外层 Ctrl+Shift+V",
	}
	boxW := min(54, frame.w-4)
	if boxW < 28 {
		boxW = frame.w
	}
	boxH := min(len(lines)+4, frame.h-2)
	x := (frame.w - boxW) / 2
	y := 1 + (frame.h-1-boxH)/2
	if y < 1 {
		y = 1
	}
	frame.modalRect = tuiModalRect{x: x, y: y, w: boxW, h: boxH}
	drawModalBox(frame.rows, x, y, boxW, boxH, "LDQ远程终端帮助")

	for i, ln := range lines {
		ry := y + 2 + i
		if ry >= y+boxH-1 || ry >= len(frame.rows) {
			break
		}
		st := uv.Style{Fg: colModalText, Bg: colModalBg}
		if strings.HasSuffix(ln, ":") {
			st = uv.Style{Fg: colModalTitle, Bg: colModalBg, Attrs: uv.AttrBold}
		}
		writeTextToRow(frame.rows[ry], x+2, x+boxW-2, truncateDisplayWidth(ln, boxW-4), st)
	}
	if y+boxH-1 < len(frame.rows) {
		foot := " 按任意键或点击关闭 "
		fx := x + (boxW-runewidth.StringWidth(foot))/2
		if fx > x+1 {
			writeTextToRow(frame.rows[y+boxH-1], fx, x+boxW-1, foot, uv.Style{Fg: colModalMuted, Bg: colModalBg})
		}
	}
}

func renderTUIFrameDiff(prev, next *tuiRenderedFrame) []byte {
	if next == nil {
		return nil
	}
	full := prev == nil || prev.w != next.w || prev.h != next.h
	var changed []int
	if !full {
		for y := 0; y < next.h; y++ {
			if !tuiRowEqual(prev.rows[y], next.rows[y]) {
				changed = append(changed, y)
			}
		}
		cursorSame := prev.curX == next.curX &&
			prev.curY == next.curY &&
			prev.curVisible == next.curVisible &&
			prev.cursorStyle == next.cursorStyle &&
			prev.cursorBlink == next.cursorBlink &&
			prev.cursorStyleExplicit == next.cursorStyleExplicit
		if len(changed) == 0 && cursorSame {
			return nil
		}
	}

	var buf bytes.Buffer
	// Synchronized output avoids any tearing/flicker on Windows Terminal / modern terminals.
	buf.WriteString("\x1b[?2026h\x1b[?25l\x1b[?7l")
	if full {
		buf.WriteString("\x1b[0m\x1b[2J\x1b[H")
		for y := 0; y < next.h; y++ {
			fmt.Fprintf(&buf, "\x1b[%d;1H", y+1)
			writeTUIRowCells(&buf, next.rows[y], y > 0)
		}
	} else {
		for _, y := range changed {
			fmt.Fprintf(&buf, "\x1b[%d;1H", y+1)
			written := writeTUIRowCells(&buf, next.rows[y], y > 0)
			// Only emit EL0 (\x1b[K) when trailing blank cells were trimmed; under DECAWM off (\x1b[?7l),
			// writing the rightmost column leaves the cursor ON the last cell, so \x1b[K would erase it.
			if y > 0 && written < len(next.rows[y]) {
				buf.WriteString("\x1b[0m\x1b[K")
			}
		}
	}
	fmt.Fprintf(&buf, "\x1b[%d;%dH", next.curY+1, next.curX+1)
	buf.WriteString("\x1b[?7h")
	buf.WriteString(tuiCursorStyleSeq(next.cursorStyle, next.cursorBlink, next.cursorStyleExplicit))
	if next.curVisible {
		buf.WriteString("\x1b[?25h")
	}
	buf.WriteString("\x1b[?2026l")
	return buf.Bytes()
}
