//go:build windows || darwin || linux

package main

import (
	"bytes"
	"fmt"
	"image/color"
	"slices"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
)

type trackedDECModes struct {
	cursorKeys          bool
	mouse1000           bool
	mouse1002           bool
	mouse1003           bool
	mouse1006           bool
	focusReport         bool
	bracketedPaste      bool
	win32Input          bool
	cursorStyleExplicit bool
	cursorVisible       bool
}

func newTrackedDECModes() trackedDECModes {
	return trackedDECModes{cursorVisible: true}
}

func (m trackedDECModes) hasAnyMouse() bool {
	return m.mouse1000 || m.mouse1002 || m.mouse1003
}

func (m *trackedDECModes) set(mode ansi.Mode, enabled bool) {
	switch mode {
	case ansi.ModeTextCursorEnable:
		m.cursorVisible = enabled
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
	case ansi.ModeFocusEvent:
		m.focusReport = enabled
	case ansi.ModeBracketedPaste:
		m.bracketedPaste = enabled
	case ansi.ModeWin32Input:
		m.win32Input = enabled
	}
}

func (m trackedDECModes) writeTo(buf *bytes.Buffer) {
	writeToggle := func(on bool, setSeq, resetSeq string) {
		if on {
			buf.WriteString(setSeq)
		} else {
			buf.WriteString(resetSeq)
		}
	}
	writeToggle(m.cursorKeys, ansi.SetModeCursorKeys, ansi.ResetModeCursorKeys)
	writeToggle(m.focusReport, ansi.SetModeFocusEvent, ansi.ResetModeFocusEvent)
	writeToggle(m.bracketedPaste, ansi.SetModeBracketedPaste, ansi.ResetModeBracketedPaste)
	writeToggle(m.win32Input, ansi.SetModeWin32Input, ansi.ResetModeWin32Input)
	// Reset inactive mouse tracking modes before enabling the active one so emulators
	// that treat ?1000/?1002/?1003 as mutually exclusive (e.g. libvterm) don't wipe it.
	if !m.mouse1000 {
		buf.WriteString(ansi.ResetModeMouseNormal)
	}
	if !m.mouse1002 {
		buf.WriteString(ansi.ResetModeMouseButtonEvent)
	}
	if !m.mouse1003 {
		buf.WriteString(ansi.ResetModeMouseAnyEvent)
	}
	switch {
	case m.mouse1003:
		buf.WriteString(ansi.SetModeMouseAnyEvent)
	case m.mouse1002:
		buf.WriteString(ansi.SetModeMouseButtonEvent)
	case m.mouse1000:
		buf.WriteString(ansi.SetModeMouseNormal)
	}
	writeToggle(m.mouse1006, ansi.SetModeMouseExtSgr, ansi.ResetModeMouseExtSgr)
}

func cursorStyleSeq(style cvt.CursorStyle, blink bool, explicit bool) string {
	if !explicit {
		// Preserve the attached terminal emulator's configured default cursor shape (e.g. bar in Windows Terminal).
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

func isCellPlainBlank(c uv.Cell) bool {
	if c.Width > 1 {
		return false
	}
	if c.Content != "" && c.Content != " " {
		return false
	}
	return c.Style.IsZero() && c.Link.IsZero()
}

func writeCellSlice(buf *bytes.Buffer, line []uv.Cell, trimTrailing bool) int {
	end := len(line)
	if trimTrailing {
		for end > 0 && isCellPlainBlank(line[end-1]) {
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

func snapshotEmulatorRow(emu *cvt.Emulator, y, w int) []uv.Cell {
	row := make([]uv.Cell, w)
	for x := 0; x < w; x++ {
		if c := emu.CellAt(x, y); c != nil {
			row[x] = *c
		} else {
			row[x] = uv.EmptyCell
		}
	}
	return row
}

func rowHasVisibleCell(line []uv.Cell) bool {
	for i := range line {
		if !isCellPlainBlank(line[i]) {
			return true
		}
	}
	return false
}

// renderMatchedSnapshot produces a clean, self-contained VT stream restoring scrollback,
// current screen contents, exact cursor position/style, and DEC modes for a client
// whose viewport matches emu.Width() x emu.Height().
func renderMatchedSnapshot(emu *cvt.Emulator, modes trackedDECModes) []byte {
	return renderMatchedSnapshotWithWraps(emu, modes, nil)
}

func renderMatchedSnapshotWithWraps(emu *cvt.Emulator, modes trackedDECModes, wraps *softWrapTracker) []byte {
	var buf bytes.Buffer
	w, h := emu.Width(), emu.Height()
	alt := emu.IsAltScreen()
	cur := emu.CursorPosition()
	// Track DECTCEM globally via modes.cursorVisible (matching XTerm/VT100) rather than
	// cvt's per-screen cur.Hidden, which can stick hidden when a TUI emits ?25l before ?1049h
	// and ?25h before ?1049l.
	curHidden := !modes.cursorVisible
	curStyle, curBlink := emu.CursorStyle()

	// Always reset attributes and disable stale mouse/focus/paste/win32-input/wrap before painting.
	// Signal OSC 7773;0 so viewers know this is a matched (non-framed) stream.
	buf.WriteString("\x1b]7773;0\x1b\\\x1b[0m\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1004l\x1b[?1006l\x1b[?2004l\x1b[?9001l\x1b[?7l")
	if alt {
		// Emit ?25h before ?1049h so emulators like libvterm save cursor_visible=1 on alt-screen
		// entry; hide cursor only after entering alt-screen so exiting nano/vim/agy never restores
		// a permanently hidden cursor.
		buf.WriteString("\x1b[?25h\x1b[?1049h\x1b[?25l\x1b[2J\x1b[H")
		for y := 0; y < h; y++ {
			if y > 0 {
				buf.WriteString("\r\n")
			}
			writeCellSlice(&buf, snapshotEmulatorRow(emu, y, w), true)
		}
	} else {
		buf.WriteString("\x1b[?25l\x1b[?1049l\x1b[2J\x1b[3J\x1b[H")
		sb := emu.Scrollback()
		sbLen := 0
		if sb != nil {
			sbLen = sb.Len()
		}

		lastRow := cur.Y
		if sbLen > 0 {
			lastRow = h - 1
		} else {
			for y := h - 1; y > lastRow; y-- {
				row := snapshotEmulatorRow(emu, y, w)
				for _, c := range row {
					if !isCellPlainBlank(c) {
						lastRow = y
						break
					}
				}
			}
		}
		if lastRow >= h {
			lastRow = h - 1
		}
		if lastRow < 0 {
			lastRow = 0
		}

		total := sbLen + lastRow + 1
		getLine := func(idx int) []uv.Cell {
			if idx < sbLen {
				return sb.Line(idx)
			}
			return snapshotEmulatorRow(emu, idx-sbLen, w)
		}

		autoWrapOn := false
		prevWrapped := false
		for idx := 0; idx < total; idx++ {
			line := getLine(idx)
			var nextLine []uv.Cell
			wrappedToNext := false
			if idx+1 < total && wraps != nil && wraps.RowWraps(idx, sbLen) {
				nextLine = getLine(idx + 1)
				if rowHasVisibleCell(line) && rowHasVisibleCell(nextLine) {
					wrappedToNext = true
				}
			}

			if idx > 0 && !prevWrapped {
				buf.WriteString("\r\n")
			}

			wantAutoWrap := prevWrapped || wrappedToNext
			if wantAutoWrap != autoWrapOn {
				if wantAutoWrap {
					buf.WriteString("\x1b[?7h")
				} else {
					buf.WriteString("\x1b[?7l")
				}
				autoWrapOn = wantAutoWrap
			}

			if wrappedToNext {
				nextStartsWide := len(nextLine) > 0 && nextLine[0].Width > 1
				paintSlice := line
				if len(paintSlice) > w {
					paintSlice = paintSlice[:w]
				}
				if nextStartsWide && len(paintSlice) == w && isCellPlainBlank(paintSlice[w-1]) {
					// Wide char wrapped from col w-1 to next row col 0: omit trailing blank cell
					// so DECAWM wraps the wide glyph naturally without inserting a bogus space.
					paintSlice = paintSlice[:w-1]
				}
				written := writeCellSlice(&buf, paintSlice, false)
				targetCols := w
				if nextStartsWide && written == w-1 {
					targetCols = w - 1
				}
				// Reconstruct trailing spaces trimmed by cvt.Scrollback on soft-wrapped rows
				// so the cursor reaches column w-1 (pending wrap) and preserves word separators.
				for written < targetCols {
					buf.WriteByte(' ')
					written++
				}
			} else {
				writeCellSlice(&buf, line, true)
			}

			prevWrapped = wrappedToNext
		}
	}

	cx := cur.X
	cy := cur.Y
	if cx < 0 {
		cx = 0
	} else if cx >= w && w > 0 {
		cx = w - 1
	}
	if cy < 0 {
		cy = 0
	} else if cy >= h && h > 0 {
		cy = h - 1
	}
	fmt.Fprintf(&buf, "\x1b[%d;%dH", cy+1, cx+1)
	buf.WriteString("\x1b[?7h")
	buf.WriteString(cursorStyleSeq(curStyle, curBlink, modes.cursorStyleExplicit))
	modes.writeTo(&buf)
	if !curHidden {
		buf.WriteString("\x1b[?25h")
	}
	return buf.Bytes()
}

func computeCropOrigin(ptyDim, viewDim, cur int) int {
	if ptyDim <= viewDim || viewDim <= 0 {
		return 0
	}
	off := 0
	if cur >= viewDim {
		off = cur - viewDim + 1
	}
	maxOff := ptyDim - viewDim
	if off > maxOff {
		off = maxOff
	}
	if off < 0 {
		off = 0
	}
	return off
}

func rowCellsEqual(a, b []uv.Cell) bool {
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

type framedScreenState struct {
	w           int
	h           int
	rows        [][]uv.Cell
	curX        int
	curY        int
	curVisible  bool
	cursorStyle         cvt.CursorStyle
	cursorBlink         bool
	cursorStyleExplicit bool
}

var (
	frameBorderStyle = uv.Style{
		Fg:    color.RGBA{R: 110, G: 118, B: 129, A: 255},
		Attrs: uv.AttrFaint,
	}
	frameStatusStyle = uv.Style{
		Fg: color.RGBA{R: 201, G: 209, B: 217, A: 255},
		Bg: color.RGBA{R: 33, G: 38, B: 45, A: 255},
	}
)

func buildStatusRow(w int, text string) []uv.Cell {
	row := make([]uv.Cell, w)
	for x := 0; x < w; x++ {
		row[x] = uv.Cell{Content: " ", Width: 1, Style: frameStatusStyle}
	}
	if w <= 0 || text == "" {
		return row
	}
	x := 0
	for _, r := range text {
		rw := runewidth.RuneWidth(r)
		if rw <= 0 {
			continue
		}
		if x+rw > w {
			break
		}
		row[x] = uv.Cell{Content: string(r), Width: rw, Style: frameStatusStyle}
		if rw == 2 && x+1 < w {
			row[x+1] = uv.Cell{Content: "", Width: 0, Style: frameStatusStyle}
		}
		x += rw
	}
	return row
}

// buildFramedGrid constructs a viewW x viewH cell grid representing emu's authoritative
// ptyW x ptyH screen, drawing subtle tmux-style borders when larger, cropping around
// the cursor (safely neutralizing split CJK wide chars) when smaller, and adding a
// compact bottom status bar whenever pty size differs from viewport size.
func buildFramedGrid(emu *cvt.Emulator, viewW, viewH int, modes trackedDECModes) *framedScreenState {
	ptyW, ptyH := emu.Width(), emu.Height()
	cur := emu.CursorPosition()
	curHidden := !modes.cursorVisible
	curStyle, curBlink := emu.CursorStyle()

	showBar := (ptyW != viewW || ptyH != viewH) && viewH >= 4
	contentH := viewH
	if showBar {
		contentH = viewH - 1
	}

	offX := computeCropOrigin(ptyW, viewW, cur.X)
	offY := computeCropOrigin(ptyH, contentH, cur.Y)

	rows := make([][]uv.Cell, viewH)
	for vy := 0; vy < contentH; vy++ {
		row := make([]uv.Cell, viewW)
		sy := offY + vy
		for vx := 0; vx < viewW; vx++ {
			sx := offX + vx
			if sy < ptyH && sx < ptyW {
				c := emu.CellAt(sx, sy)
				if c == nil {
					row[vx] = uv.EmptyCell
					continue
				}
				cell := *c
				// Prevent a CJK wide character split across the crop edge from shifting columns.
				if vx == 0 && cell.Width == 0 && cell.Content == "" {
					cell.Content = " "
					cell.Width = 1
				} else if cell.Width > 1 && vx+cell.Width > viewW {
					cell.Content = " "
					cell.Width = 1
				}
				row[vx] = cell
			} else if sy < ptyH && sx == ptyW {
				row[vx] = uv.Cell{Content: "│", Width: 1, Style: frameBorderStyle}
			} else if sy == ptyH && sx < ptyW {
				row[vx] = uv.Cell{Content: "─", Width: 1, Style: frameBorderStyle}
			} else if sy == ptyH && sx == ptyW {
				row[vx] = uv.Cell{Content: "┘", Width: 1, Style: frameBorderStyle}
			} else {
				row[vx] = uv.EmptyCell
			}
		}
		rows[vy] = row
	}
	if showBar {
		label := fmt.Sprintf(" 活跃端尺寸 %d×%d · 本机 %d×%d · 输入即可接管本机尺寸", ptyW, ptyH, viewW, viewH)
		rows[viewH-1] = buildStatusRow(viewW, label)
	}

	visCurX := cur.X - offX
	visCurY := cur.Y - offY
	curVis := !curHidden && visCurX >= 0 && visCurX < viewW && visCurY >= 0 && visCurY < contentH
	if visCurX < 0 {
		visCurX = 0
	} else if visCurX >= viewW && viewW > 0 {
		visCurX = viewW - 1
	}
	if visCurY < 0 {
		visCurY = 0
	} else if visCurY >= contentH && contentH > 0 {
		visCurY = contentH - 1
	}

	return &framedScreenState{
		w:                   viewW,
		h:                   viewH,
		rows:                rows,
		curX:                visCurX,
		curY:                visCurY,
		curVisible:          curVis,
		cursorStyle:         curStyle,
		cursorBlink:         curBlink,
		cursorStyleExplicit: modes.cursorStyleExplicit,
	}
}

// renderFramedFrame emits either a full framed alt-screen paint (when prev is nil or resized)
// or minimal changed-row diffs against prev. Mouse tracking is kept off on passive clients so
// Windows Terminal QuickEdit selection stays usable while observing another client's layout.
func renderFramedFrame(emu *cvt.Emulator, viewW, viewH int, prev *framedScreenState, modes trackedDECModes) ([]byte, *framedScreenState) {
	if viewW <= 0 || viewH <= 0 {
		return nil, prev
	}
	next := buildFramedGrid(emu, viewW, viewH, modes)
	fullPaint := prev == nil || prev.w != viewW || prev.h != viewH

	var changedRows []int
	if !fullPaint {
		for y := 0; y < viewH; y++ {
			if !rowCellsEqual(prev.rows[y], next.rows[y]) {
				changedRows = append(changedRows, y)
			}
		}
		cursorUnchanged := prev.curX == next.curX &&
			prev.curY == next.curY &&
			prev.curVisible == next.curVisible &&
			prev.cursorStyle == next.cursorStyle &&
			prev.cursorBlink == next.cursorBlink &&
			prev.cursorStyleExplicit == next.cursorStyleExplicit
		if len(changedRows) == 0 && cursorUnchanged {
			return nil, next
		}
	}

	var buf bytes.Buffer
	if fullPaint {
		// Signal OSC 7773;1 so viewers still claim active PTY size on click/scroll while
		// skipping synthetic alt-screen Up/Down arrow emission during the framed transition.
		buf.WriteString("\x1b]7773;1\x1b\\\x1b[0m\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1004l\x1b[?1006l\x1b[?2004l\x1b[?9001l\x1b[?25h\x1b[?1049h\x1b[?7l\x1b[?25l\x1b[2J\x1b[H")
		for y := 0; y < viewH; y++ {
			fmt.Fprintf(&buf, "\x1b[%d;1H", y+1)
			writeCellSlice(&buf, next.rows[y], true)
		}
	} else {
		buf.WriteString("\x1b[?7l\x1b[?25l")
		for _, y := range changedRows {
			fmt.Fprintf(&buf, "\x1b[%d;1H", y+1)
			written := writeCellSlice(&buf, next.rows[y], true)
			if written < len(next.rows[y]) {
				buf.WriteString("\x1b[0m\x1b[K")
			}
		}
	}

	fmt.Fprintf(&buf, "\x1b[%d;%dH", next.curY+1, next.curX+1)
	buf.WriteString("\x1b[?7h")
	buf.WriteString(cursorStyleSeq(next.cursorStyle, next.cursorBlink, next.cursorStyleExplicit))
	// Preserve viewport-independent input modes (?2004 bracketed paste and ?9001 win32-input)
	// even on framed full paints so a passive viewer's very first paste or shortcut works.
	if fullPaint {
		if modes.bracketedPaste {
			buf.WriteString(ansi.SetModeBracketedPaste)
		}
		if modes.win32Input {
			buf.WriteString(ansi.SetModeWin32Input)
		}
	}
	if next.curVisible {
		buf.WriteString("\x1b[?25h")
	}
	return buf.Bytes(), next
}

func cloneFramedRows(s *framedScreenState) *framedScreenState {
	if s == nil {
		return nil
	}
	out := *s
	out.rows = make([][]uv.Cell, len(s.rows))
	for i, r := range s.rows {
		out.rows[i] = slices.Clone(r)
	}
	return &out
}

// isFocusReportOnly returns true when payload consists solely of terminal focus-in/out
// notifications (CSI I / CSI O), so merely alt-tabbing does not steal active PTY size.
func isFocusReportOnly(payload []byte) bool {
	if len(payload) == 0 || len(payload)%3 != 0 {
		return false
	}
	for i := 0; i < len(payload); i += 3 {
		if payload[i] != 0x1b || payload[i+1] != '[' || (payload[i+2] != 'I' && payload[i+2] != 'O') {
			return false
		}
	}
	return true
}
