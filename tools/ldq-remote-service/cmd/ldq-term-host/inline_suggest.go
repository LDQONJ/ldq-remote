//go:build windows || darwin || linux

package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
)

type echoAwarePTY interface {
	EchoEnabled() bool
}

type ghostSuggestionState struct {
	active   bool
	row      int
	col      int
	curAtEnd bool
	suffix   string
}

const (
	internalOSC7772Prefix = "\x1b]7772;"
	maxInternalOSCBytes   = 128 * 1024
)

type inlineSuggestEngine struct {
	enabled         bool
	shellDisabled   bool
	isCmdMode       bool
	inInput         bool
	promptEndAbsRow int
	promptEndCol    int
	last            ghostSuggestionState
	ownerUID        string
	activeCtx       string
	history         *termHistoryStore
	ctxHistories    map[string]*termHistoryStore

	// Streaming OSC 7772 filter state (consumes internal subshell history seeds before ring/viewers).
	oscHold    []byte
	inOsc7772  bool
	osc7772Esc bool
	osc7772Buf []byte
}

func newInlineSuggestEngine(meta daemonPTYMeta) *inlineSuggestEngine {
	sid := strings.ToLower(strings.TrimSpace(meta.ShellID))
	eng := &inlineSuggestEngine{
		enabled:       meta.SuggestEnabled,
		shellDisabled: meta.SuggestStandby,
		isCmdMode:     sid == "cmd",
		ownerUID:      strconv.Itoa(meta.UID),
	}
	if eng.enabled {
		eng.history = newTermHistoryStore(meta.ShellID, meta.HomeDir, meta.UID, meta.GID)
	}
	return eng
}

func (e *inlineSuggestEngine) activeHistory() *termHistoryStore {
	if e == nil {
		return nil
	}
	if e.activeCtx != "" && e.activeCtx != e.ownerUID {
		if e.ctxHistories == nil {
			e.ctxHistories = make(map[string]*termHistoryStore)
		}
		h := e.ctxHistories[e.activeCtx]
		if h == nil {
			h = newMemoryTermHistoryStore()
			e.ctxHistories[e.activeCtx] = h
		}
		return h
	}
	return e.history
}

func (e *inlineSuggestEngine) setActiveUIDContext(uid string) {
	uid = strings.TrimSpace(uid)
	if uid == "" || uid == e.ownerUID {
		e.activeCtx = ""
		return
	}
	e.activeCtx = uid
}

func (e *inlineSuggestEngine) handleInternalOSC7772(payload string) {
	if e == nil || !e.enabled || payload == "" {
		return
	}
	// Format: seed;<shellKind>;<uid>;<base64>
	if !strings.HasPrefix(payload, "seed;") {
		return
	}
	rest := payload[len("seed;"):]
	p1 := strings.IndexByte(rest, ';')
	if p1 <= 0 {
		return
	}
	shellKind := rest[:p1]
	rest = rest[p1+1:]
	p2 := strings.IndexByte(rest, ';')
	if p2 <= 0 {
		return
	}
	uid := strings.TrimSpace(rest[:p2])
	b64 := rest[p2+1:]
	if uid == "" || uid == e.ownerUID || b64 == "" {
		return
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(decoded) == 0 {
		return
	}
	if e.ctxHistories == nil {
		e.ctxHistories = make(map[string]*termHistoryStore)
	}
	store := e.ctxHistories[uid]
	if store == nil {
		store = newMemoryTermHistoryStore()
		e.ctxHistories[uid] = store
	}
	store.SeedRawHistory(shellKind, string(decoded), len(decoded) >= 49150)
}

// FilterInternalOSCs strips private `\x1b]7772;...\x1b\\` frames (used for subshell history
// seeding such as `sudo -i`) from raw PTY chunks before they reach the replay ring, emulator,
// or viewers. Bare single-byte `\x1b` is never buffered so interactive Escape has zero latency.
func (e *inlineSuggestEngine) FilterInternalOSCs(raw []byte) []byte {
	if e == nil || !e.enabled || len(raw) == 0 {
		return raw
	}
	if !e.inOsc7772 && len(e.oscHold) == 0 && bytes.Index(raw, []byte("\x1b]")) < 0 {
		return raw
	}
	var src []byte
	if len(e.oscHold) > 0 {
		src = make([]byte, len(e.oscHold)+len(raw))
		copy(src, e.oscHold)
		copy(src[len(e.oscHold):], raw)
		e.oscHold = e.oscHold[:0]
	} else {
		src = raw
	}

	out := make([]byte, 0, len(src))
	i := 0
	for i < len(src) {
		if e.inOsc7772 {
			b := src[i]
			i++
			if e.osc7772Esc {
				e.osc7772Esc = false
				if b == '\\' {
					e.handleInternalOSC7772(string(e.osc7772Buf))
					e.inOsc7772 = false
					e.osc7772Buf = e.osc7772Buf[:0]
					continue
				}
				// Unexpected byte after ESC inside 7772: abort and preserve ESC + byte.
				e.inOsc7772 = false
				e.osc7772Buf = e.osc7772Buf[:0]
				out = append(out, 0x1b, b)
				continue
			}
			if b == 0x07 {
				e.handleInternalOSC7772(string(e.osc7772Buf))
				e.inOsc7772 = false
				e.osc7772Buf = e.osc7772Buf[:0]
				continue
			}
			if b == 0x1b {
				e.osc7772Esc = true
				continue
			}
			if len(e.osc7772Buf) < maxInternalOSCBytes {
				e.osc7772Buf = append(e.osc7772Buf, b)
			}
			continue
		}

		idx := bytes.Index(src[i:], []byte("\x1b]"))
		if idx < 0 {
			out = append(out, src[i:]...)
			break
		}
		if idx > 0 {
			out = append(out, src[i:i+idx]...)
			i += idx
		}
		rem := src[i:]
		if len(rem) < len(internalOSC7772Prefix) {
			if bytes.HasPrefix([]byte(internalOSC7772Prefix), rem) {
				e.oscHold = append(e.oscHold[:0], rem...)
				break
			}
			out = append(out, rem[0], rem[1])
			i += 2
			continue
		}
		if bytes.HasPrefix(rem, []byte(internalOSC7772Prefix)) {
			e.inOsc7772 = true
			e.osc7772Esc = false
			e.osc7772Buf = e.osc7772Buf[:0]
			i += len(internalOSC7772Prefix)
			continue
		}
		out = append(out, rem[0], rem[1])
		i += 2
	}
	return out
}

func procEchoEnabled(proc daemonPTYProc) bool {
	if ep, ok := proc.(echoAwarePTY); ok {
		return ep.EchoEnabled()
	}
	return true
}

func (e *inlineSuggestEngine) formatOSC(st ghostSuggestionState) []byte {
	if !st.active || st.suffix == "" {
		return []byte("\x1b]7771;c\x1b\\")
	}
	curFlag := 0
	if st.curAtEnd {
		curFlag = 1
	}
	enc := base64.StdEncoding.EncodeToString([]byte(st.suffix))
	return []byte(fmt.Sprintf("\x1b]7771;s;%d;%d;%d;%s\x1b\\", st.row, st.col, curFlag, enc))
}

// HandleOSC133 runs synchronously inside emu.Write at the exact byte offset where OSC 133 arrives,
// giving pixel-exact cursor coordinates for prompt boundaries.
func (e *inlineSuggestEngine) HandleOSC133(emu *cvt.Emulator, proc daemonPTYProc, data []byte) {
	if e == nil || !e.enabled || emu == nil {
		return
	}
	payload := string(data)
	if strings.HasPrefix(payload, "133;") {
		payload = payload[4:]
	}
	if payload == "" {
		return
	}
	kind := payload[0]
	switch kind {
	case 'A':
		e.inInput = false
	case 'B':
		cur := emu.CursorPosition()
		e.promptEndAbsRow = emu.ScrollbackLen() + cur.Y
		e.promptEndCol = cur.X
		e.inInput = !e.shellDisabled
		if hist := e.activeHistory(); hist != nil {
			hist.SyncIncremental()
		}
	case 'C':
		if hist := e.activeHistory(); e.inInput && !e.shellDisabled && hist != nil && procEchoEnabled(proc) && !emu.IsAltScreen() {
			if cmd, _, _, _, ok := extractShellInputFromEmu(emu, e.promptEndAbsRow, e.promptEndCol, true); ok {
				hist.Add(cmd)
			}
		}
		e.inInput = false
	case 'D':
		e.inInput = false
	case 'P':
		rest := payload[1:]
		if strings.HasPrefix(rest, ";") {
			rest = rest[1:]
		}
		for _, part := range strings.Split(rest, ";") {
			switch {
			case part == "ldq_autosuggest=0":
				e.shellDisabled = true
				e.inInput = false
			case part == "ldq_autosuggest=1":
				e.shellDisabled = false
			case part == "ldq_cmd_mode=1":
				e.isCmdMode = true
			case part == "ldq_cmd_mode=0":
				e.isCmdMode = false
			case strings.HasPrefix(part, "ldq_uid="):
				e.setActiveUIDContext(part[len("ldq_uid="):])
			}
		}
	}
}

// OnUserInput handles cmd.exe Enter submission (since cmd.exe lacks an OSC 133;C preexec hook).
// Returns an OSC 7771 clear sequence if active ghost text must be cleared immediately.
func (e *inlineSuggestEngine) OnUserInput(emu *cvt.Emulator, proc daemonPTYProc, payload []byte) []byte {
	if e == nil || !e.enabled || e.shellDisabled || !e.isCmdMode || !e.inInput || emu == nil {
		return nil
	}
	if !bytes.ContainsAny(payload, "\r\n") {
		return nil
	}
	if hist := e.activeHistory(); hist != nil && procEchoEnabled(proc) && !emu.IsAltScreen() {
		if cmd, _, _, _, ok := extractShellInputFromEmu(emu, e.promptEndAbsRow, e.promptEndCol, true); ok {
			hist.Add(cmd)
		}
	}
	e.inInput = false
	if e.last.active {
		e.last = ghostSuggestionState{}
		return e.formatOSC(e.last)
	}
	return nil
}

// Evaluate computes the latest ghost suggestion state from emu and returns an OSC 7771 update
// only when the state has changed since the last broadcast.
func (e *inlineSuggestEngine) Evaluate(emu *cvt.Emulator, modes trackedDECModes, proc daemonPTYProc) ([]byte, bool) {
	if e == nil || !e.enabled {
		return nil, false
	}
	next := e.computeLocked(emu, modes, proc)
	if next == e.last {
		return nil, false
	}
	e.last = next
	return e.formatOSC(next), true
}

func (e *inlineSuggestEngine) computeLocked(emu *cvt.Emulator, modes trackedDECModes, proc daemonPTYProc) ghostSuggestionState {
	hist := e.activeHistory()
	if !e.enabled || e.shellDisabled || !e.inInput || emu == nil || hist == nil {
		return ghostSuggestionState{}
	}
	if emu.IsAltScreen() || emu.CursorHidden() || modes.hasAnyMouse() || !procEchoEnabled(proc) {
		return ghostSuggestionState{}
	}
	input, endRow, endCol, curAtEnd, ok := extractShellInputFromEmu(emu, e.promptEndAbsRow, e.promptEndCol, false)
	if !ok || input == "" || strings.TrimSpace(input) == "" {
		return ghostSuggestionState{}
	}
	suffix, matched := hist.MatchPrefix(input)
	if !matched || suffix == "" {
		return ghostSuggestionState{}
	}
	return ghostSuggestionState{
		active:   true,
		row:      endRow,
		col:      endCol,
		curAtEnd: curAtEnd,
		suffix:   suffix,
	}
}

func (e *inlineSuggestEngine) CurrentOSCBytes() []byte {
	if e == nil || !e.enabled || !e.last.active {
		return nil
	}
	return e.formatOSC(e.last)
}

func (e *inlineSuggestEngine) CurrentOSCBytesFramed(offX, offY, viewW, viewH int) []byte {
	if e == nil || !e.enabled {
		return nil
	}
	if !e.last.active {
		return []byte("\x1b]7771;c\x1b\\")
	}
	r := e.last.row - offY
	c := e.last.col - offX
	if r < 0 || r >= viewH || c < 0 || c >= viewW {
		return []byte("\x1b]7771;c\x1b\\")
	}
	shifted := e.last
	shifted.row = r
	shifted.col = c
	return e.formatOSC(shifted)
}

func isCellContentBlank(c *uv.Cell) bool {
	if c == nil {
		return true
	}
	if c.Width == 0 {
		return true
	}
	return c.Content == "" || c.Content == " "
}

// extractShellInputFromEmu reads the live single-line (possibly soft-wrapped) shell input starting
// from (startAbsRow, startCol) and returns the extracted text, its logical end coordinates, and
// whether the terminal cursor currently sits at the end of the input.
// When forSubmit is true (called on OSC 133;C / Enter), the trailing blank line emitted by
// Readline/ZLE's "\r\n" immediately before PS0/preexec is tolerated cleanly.
func extractShellInputFromEmu(emu *cvt.Emulator, startAbsRow, startCol int, forSubmit bool) (input string, endRow, endCol int, curAtEnd bool, ok bool) {
	w, h := emu.Width(), emu.Height()
	if w <= 0 || h <= 0 {
		return "", 0, 0, false, false
	}
	startRow := startAbsRow - emu.ScrollbackLen()
	if startRow < 0 || startRow >= h || startCol < 0 || startCol >= w {
		return "", 0, 0, false, false
	}
	cur := emu.CursorPosition()
	if cur.Y < startRow || (cur.Y == startRow && cur.X < startCol) || cur.Y >= h {
		return "", 0, 0, false, false
	}

	const maxWrappedRows = 4
	maxRow := startRow + maxWrappedRows - 1
	if maxRow >= h {
		maxRow = h - 1
	}

	lastRow := startRow
	lastCol := startCol
	hasAnyNonBlank := false
	prevFilledToEdge := false

	for y := startRow; y <= maxRow; y++ {
		colStart := 0
		if y == startRow {
			colStart = startCol
		}
		rowLastEnd := -1
		for x := colStart; x < w; x++ {
			c := emu.CellAt(x, y)
			if c == nil || c.Width == 0 {
				continue
			}
			if !isCellContentBlank(c) {
				span := c.Width
				if span < 1 {
					span = 1
				}
				rowLastEnd = x + span
			}
		}

		if y > startRow {
			if rowLastEnd < 0 && (y > cur.Y || forSubmit) {
				break
			}
			if !prevFilledToEdge {
				// Hard newline / continuation prompt (multi-line input) -> disable single-line suggestion.
				return "", 0, 0, false, false
			}
		}

		if rowLastEnd >= 0 {
			hasAnyNonBlank = true
			lastRow = y
			lastCol = rowLastEnd
		}

		// Check whether this row reached the right edge (allowing wide char padding at w-1).
		lastCell := emu.CellAt(w-1, y)
		prevCell := emu.CellAt(w-2, y)
		prevFilledToEdge = (rowLastEnd >= w) ||
			(lastCell != nil && (!isCellContentBlank(lastCell) || lastCell.Width == 0)) ||
			(w >= 2 && rowLastEnd == w-1 && prevCell != nil && !isCellContentBlank(prevCell))

		if y >= cur.Y && !prevFilledToEdge {
			break
		}
		if forSubmit && !prevFilledToEdge {
			break
		}
	}

	if !hasAnyNonBlank {
		return "", startRow, startCol, cur.Y == startRow && cur.X == startCol, false
	}

	// Preserve intentional trailing spaces typed up to the current cursor position (e.g., "git ").
	endRow = lastRow
	endCol = lastCol
	if !forSubmit && (cur.Y > endRow || (cur.Y == endRow && cur.X > endCol)) {
		// Make sure cursor didn't jump across a hard newline.
		if cur.Y > lastRow {
			if !prevFilledToEdge {
				return "", 0, 0, false, false
			}
		}
		endRow = cur.Y
		endCol = cur.X
	}

	// Normalize endCol == w (pending wrap) to the start of the next line if room exists.
	if endCol >= w {
		if endRow+1 < h {
			endRow++
			endCol = 0
		} else {
			endCol = w - 1
		}
	}

	var sb strings.Builder
	for y := startRow; y <= endRow; y++ {
		cFrom := 0
		if y == startRow {
			cFrom = startCol
		}
		cTo := w
		if y == endRow {
			cTo = endCol
		}
		for x := cFrom; x < cTo; x++ {
			c := emu.CellAt(x, y)
			if c == nil {
				sb.WriteByte(' ')
				continue
			}
			if c.Width == 0 {
				continue
			}
			if c.Content == "" {
				sb.WriteByte(' ')
			} else {
				sb.WriteString(c.Content)
			}
		}
	}

	input = sb.String()
	// Verify cursor sits at the input end (or right at the pending-wrap boundary when full width).
	curAtEnd = (cur.Y == endRow && cur.X == endCol) ||
		(endCol == 0 && endRow == cur.Y+1 && cur.X >= w-1)
	return input, endRow, endCol, curAtEnd, true
}
