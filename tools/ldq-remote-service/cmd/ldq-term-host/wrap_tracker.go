package main

import (
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

// softWrapTracker mirrors the primary screen's DECAWM auto-wrap state alongside
// charm.land/cvt (which does not expose per-row soft-wrap flags) so that
// renderMatchedSnapshot can re-emit soft-wrapped lines via natural ?7h wrap
// instead of flattening them into hard CRLF breaks on reconnect/takeover.
type softWrapTracker struct {
	w, h          int
	maxScrollback int

	curX, curY     int
	savedX, savedY int
	scrollTop      int
	scrollBot      int
	autoWrap       bool
	altScreen      bool
	atPhantom      bool

	// screenWrap[y] is true when primary screen row y soft-wrapped onto row y+1.
	screenWrap []bool
	// screenNonEmpty[y] mirrors cvt.Screen.isLineEmpty for ED 2 ClearWithScrollback.
	screenNonEmpty []bool

	// sbWrap is a ring buffer aligned with cvt.Scrollback: sbWrapAt(i) is true when
	// scrollback line i soft-wrapped onto scrollback line i+1 (or screen row 0 for the last entry).
	sbWrap []bool
	sbHead int

	parser *ansi.Parser
}

func newSoftWrapTracker(w, h, maxScrollback int) *softWrapTracker {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if maxScrollback <= 0 {
		maxScrollback = 10000
	}
	t := &softWrapTracker{
		w:              w,
		h:              h,
		maxScrollback:  maxScrollback,
		scrollTop:      0,
		scrollBot:      h - 1,
		autoWrap:       true,
		screenWrap:     make([]bool, h),
		screenNonEmpty: make([]bool, h),
		sbWrap:         make([]bool, 0, min(maxScrollback, 1024)),
	}
	p := ansi.NewParser()
	p.SetParamsSize(parser.MaxParamsSize)
	p.SetDataSize(64 * 1024)
	p.SetHandler(ansi.Handler{
		Print:     t.onPrint,
		Execute:   t.onExecute,
		HandleCsi: t.onCsi,
		HandleEsc: t.onEsc,
	})
	t.parser = p
	return t
}

func (t *softWrapTracker) Resize(w, h int) {
	if t == nil {
		return
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	widthChanged := w != t.w
	oldWrap := t.screenWrap
	oldNonEmpty := t.screenNonEmpty
	t.w = w
	t.h = h
	t.scrollTop = 0
	t.scrollBot = h - 1
	t.screenWrap = make([]bool, h)
	t.screenNonEmpty = make([]bool, h)
	if !widthChanged {
		n := min(len(oldWrap), h)
		copy(t.screenWrap[:n], oldWrap[:n])
		copy(t.screenNonEmpty[:n], oldNonEmpty[:n])
	}
	if t.curX >= w {
		t.curX = w - 1
	}
	if t.curY >= h {
		t.curY = h - 1
	}
	t.atPhantom = false
}

func (t *softWrapTracker) ResetFromReflow(w, h, curX, curY int, screenWrap, screenNonEmpty, sbWrap []bool) {
	if t == nil {
		return
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	t.w = w
	t.h = h
	t.scrollTop = 0
	t.scrollBot = h - 1
	t.curX = curX
	t.curY = curY
	if t.curX < 0 {
		t.curX = 0
	} else if t.curX >= w {
		t.curX = w - 1
	}
	if t.curY < 0 {
		t.curY = 0
	} else if t.curY >= h {
		t.curY = h - 1
	}
	t.atPhantom = false
	t.screenWrap = make([]bool, h)
	copy(t.screenWrap, screenWrap)
	t.screenNonEmpty = make([]bool, h)
	copy(t.screenNonEmpty, screenNonEmpty)
	t.sbWrap = make([]bool, len(sbWrap))
	copy(t.sbWrap, sbWrap)
	t.sbHead = 0
}

// Feed advances the wrap tracker with raw PTY output and aligns scrollback length
// with emu.ScrollbackLen() as a self-healing safeguard.
func (t *softWrapTracker) Feed(data []byte, actualScrollbackLen int) {
	if t == nil || len(data) == 0 {
		return
	}
	t.parser.Parse(data)
	t.syncScrollbackLen(actualScrollbackLen)
}

func (t *softWrapTracker) syncScrollbackLen(actualLen int) {
	if actualLen < 0 {
		return
	}
	cur := len(t.sbWrap)
	if cur == actualLen {
		return
	}
	if actualLen == 0 {
		t.sbWrap = t.sbWrap[:0]
		t.sbHead = 0
		return
	}
	if cur < actualLen {
		// Pad missing oldest entries with false (non-wrapped) if ever under-counted.
		pad := actualLen - cur
		ordered := make([]bool, 0, min(actualLen, t.maxScrollback))
		for i := 0; i < pad && len(ordered) < t.maxScrollback; i++ {
			ordered = append(ordered, false)
		}
		for i := 0; i < cur && len(ordered) < t.maxScrollback; i++ {
			ordered = append(ordered, t.sbAt(i))
		}
		t.sbWrap = ordered
		t.sbHead = 0
		return
	}
	// cur > actualLen: keep the most recent actualLen entries.
	drop := cur - actualLen
	ordered := make([]bool, actualLen)
	for i := 0; i < actualLen; i++ {
		ordered[i] = t.sbAt(drop + i)
	}
	t.sbWrap = ordered
	t.sbHead = 0
}

func (t *softWrapTracker) pushScrollback(wrapped bool) {
	if t.maxScrollback <= 0 {
		return
	}
	if len(t.sbWrap) < t.maxScrollback {
		t.sbWrap = append(t.sbWrap, wrapped)
		return
	}
	t.sbWrap[t.sbHead] = wrapped
	t.sbHead++
	if t.sbHead >= len(t.sbWrap) {
		t.sbHead = 0
	}
}

func (t *softWrapTracker) sbAt(idx int) bool {
	n := len(t.sbWrap)
	if idx < 0 || idx >= n {
		return false
	}
	pos := t.sbHead + idx
	if pos >= n {
		pos -= n
	}
	return t.sbWrap[pos]
}

// RowWraps reports whether logical index `idx` in the combined [scrollback..., screen...]
// buffer soft-wrapped onto `idx+1`.
func (t *softWrapTracker) RowWraps(idx, sbLen int) bool {
	if t == nil || idx < 0 {
		return false
	}
	if idx < sbLen {
		// Align against the tail of sbWrap in case of minor drift.
		offset := len(t.sbWrap) - sbLen
		return t.sbAt(offset + idx)
	}
	screenY := idx - sbLen
	if screenY >= 0 && screenY < len(t.screenWrap) {
		return t.screenWrap[screenY]
	}
	return false
}

func (t *softWrapTracker) scrollUpPrimary(n int) {
	if n <= 0 || t.h <= 0 {
		return
	}
	top, bot := t.scrollTop, t.scrollBot
	if top < 0 {
		top = 0
	}
	if bot >= t.h {
		bot = t.h - 1
	}
	if top > bot {
		return
	}
	regionH := bot - top + 1
	if n > regionH {
		n = regionH
	}
	fullScreen := (top == 0 && bot == t.h-1)
	if fullScreen {
		for i := 0; i < n; i++ {
			t.pushScrollback(t.screenWrap[i])
		}
	}
	copy(t.screenWrap[top:bot+1-n], t.screenWrap[top+n:bot+1])
	copy(t.screenNonEmpty[top:bot+1-n], t.screenNonEmpty[top+n:bot+1])
	for y := bot + 1 - n; y <= bot; y++ {
		t.screenWrap[y] = false
		t.screenNonEmpty[y] = false
	}
}

func (t *softWrapTracker) scrollDownPrimary(n int) {
	if n <= 0 || t.h <= 0 {
		return
	}
	top, bot := t.scrollTop, t.scrollBot
	if top < 0 {
		top = 0
	}
	if bot >= t.h {
		bot = t.h - 1
	}
	if top > bot {
		return
	}
	regionH := bot - top + 1
	if n > regionH {
		n = regionH
	}
	copy(t.screenWrap[top+n:bot+1], t.screenWrap[top:bot+1-n])
	copy(t.screenNonEmpty[top+n:bot+1], t.screenNonEmpty[top:bot+1-n])
	for y := top; y < top+n; y++ {
		t.screenWrap[y] = false
		t.screenNonEmpty[y] = false
	}
}

func (t *softWrapTracker) indexPrimary() {
	if t.curY == t.scrollBot {
		t.scrollUpPrimary(1)
	} else if t.curY < t.h-1 {
		t.curY++
	}
	t.atPhantom = false
}

func (t *softWrapTracker) onPrint(r rune) {
	if t.altScreen || t.w <= 0 || t.h <= 0 {
		return
	}
	var cw int
	if r >= 0x20 && r < 0x7F {
		cw = 1
	} else {
		var tmp [4]byte
		n := utf8.EncodeRune(tmp[:], r)
		cw = ansi.GraphemeWidth.StringWidth(string(tmp[:n]))
		if cw == 0 {
			// Combining mark attaches to previous cell without moving cursor.
			return
		}
	}
	if cw > t.w {
		cw = t.w
	}
	if (t.atPhantom && t.autoWrap) || (t.curX+cw > t.w && t.autoWrap && t.curX > 0) {
		if t.curY >= 0 && t.curY < len(t.screenWrap) {
			t.screenWrap[t.curY] = true
		}
		t.indexPrimary()
		t.curX = 0
	}
	if r != ' ' && t.curY >= 0 && t.curY < len(t.screenNonEmpty) {
		t.screenNonEmpty[t.curY] = true
	}
	if t.curX+cw >= t.w {
		t.curX = t.w - 1
		t.atPhantom = true
	} else {
		t.curX += cw
		t.atPhantom = false
	}
}

func (t *softWrapTracker) onExecute(b byte) {
	if t.altScreen {
		return
	}
	switch b {
	case '\r':
		t.curX = 0
		t.atPhantom = false
	case '\n', '\v', '\f':
		if t.curY >= 0 && t.curY < len(t.screenWrap) {
			t.screenWrap[t.curY] = false
		}
		t.indexPrimary()
	case '\b':
		if t.curX > 0 {
			t.curX--
		}
		t.atPhantom = false
	case '\t':
		next := ((t.curX / 8) + 1) * 8
		if next >= t.w {
			next = t.w - 1
		}
		t.curX = next
		t.atPhantom = false
	}
}

func (t *softWrapTracker) onEsc(cmd ansi.Cmd) {
	if cmd.Intermediate() != 0 {
		return
	}
	switch cmd.Final() {
	case 'c': // RIS full reset
		t.altScreen = false
		t.autoWrap = true
		t.curX, t.curY = 0, 0
		t.savedX, t.savedY = 0, 0
		t.scrollTop, t.scrollBot = 0, t.h-1
		t.atPhantom = false
		clear(t.screenWrap)
		clear(t.screenNonEmpty)
	case '7': // DECSC
		if !t.altScreen {
			t.savedX, t.savedY = t.curX, t.curY
		}
	case '8': // DECRC
		if !t.altScreen {
			t.curX, t.curY = t.savedX, t.savedY
			t.atPhantom = false
		}
	case 'D': // IND
		if !t.altScreen {
			if t.curY >= 0 && t.curY < len(t.screenWrap) {
				t.screenWrap[t.curY] = false
			}
			t.indexPrimary()
		}
	case 'E': // NEL
		if !t.altScreen {
			if t.curY >= 0 && t.curY < len(t.screenWrap) {
				t.screenWrap[t.curY] = false
			}
			t.curX = 0
			t.indexPrimary()
		}
	case 'M': // RI
		if !t.altScreen {
			if t.curY == t.scrollTop {
				t.scrollDownPrimary(1)
			} else if t.curY > 0 {
				t.curY--
			}
			t.atPhantom = false
		}
	}
}

func (t *softWrapTracker) onCsi(cmd ansi.Cmd, params ansi.Params) {
	prefix := cmd.Prefix()
	final := cmd.Final()
	if prefix == '?' && (final == 'h' || final == 'l') {
		enable := (final == 'h')
		for i := 0; i < len(params); i++ {
			mode, _, ok := params.Param(i, 0)
			if !ok {
				continue
			}
			switch mode {
			case 7:
				t.autoWrap = enable
			case 47, 1047, 1049:
				t.altScreen = enable
				t.atPhantom = false
			}
		}
		return
	}
	if prefix != 0 || cmd.Intermediate() != 0 || t.altScreen {
		return
	}

	p0, _, _ := params.Param(0, 0)
	p1, _, _ := params.Param(1, 0)

	switch final {
	case 'H', 'f': // CUP / HVP
		row := p0
		if row < 1 {
			row = 1
		}
		col := p1
		if col < 1 {
			col = 1
		}
		t.curY = min(row-1, t.h-1)
		t.curX = min(col-1, t.w-1)
		t.atPhantom = false
	case 'A': // CUU
		n := max(p0, 1)
		t.curY = max(t.curY-n, t.scrollTop)
		t.atPhantom = false
	case 'B': // CUD
		n := max(p0, 1)
		t.curY = min(t.curY+n, t.scrollBot)
		t.atPhantom = false
	case 'C': // CUF
		n := max(p0, 1)
		t.curX = min(t.curX+n, t.w-1)
		t.atPhantom = false
	case 'D': // CUB
		n := max(p0, 1)
		t.curX = max(t.curX-n, 0)
		t.atPhantom = false
	case 'E': // CNL
		n := max(p0, 1)
		t.curY = min(t.curY+n, t.h-1)
		t.curX = 0
		t.atPhantom = false
	case 'F': // CPL
		n := max(p0, 1)
		t.curY = max(t.curY-n, 0)
		t.curX = 0
		t.atPhantom = false
	case 'G', '`': // CHA / HPA
		col := max(p0, 1)
		t.curX = min(col-1, t.w-1)
		t.atPhantom = false
	case 'd': // VPA
		row := max(p0, 1)
		t.curY = min(row-1, t.h-1)
		t.atPhantom = false
	case 's': // SCOSC
		t.savedX, t.savedY = t.curX, t.curY
	case 'u': // SCORC
		t.curX, t.curY = t.savedX, t.savedY
		t.atPhantom = false
	case 'r': // DECSTBM
		top := p0
		if top < 1 {
			top = 1
		}
		bot := p1
		if bot < 1 || bot > t.h {
			bot = t.h
		}
		if top < bot {
			t.scrollTop = top - 1
			t.scrollBot = bot - 1
		} else {
			t.scrollTop = 0
			t.scrollBot = t.h - 1
		}
		t.curX, t.curY = 0, 0
		t.atPhantom = false
	case 'S': // SU
		t.scrollUpPrimary(max(p0, 1))
	case 'T': // SD
		t.scrollDownPrimary(max(p0, 1))
	case 'L': // IL
		if t.curY >= t.scrollTop && t.curY <= t.scrollBot {
			n := min(max(p0, 1), t.scrollBot-t.curY+1)
			copy(t.screenWrap[t.curY+n:t.scrollBot+1], t.screenWrap[t.curY:t.scrollBot+1-n])
			copy(t.screenNonEmpty[t.curY+n:t.scrollBot+1], t.screenNonEmpty[t.curY:t.scrollBot+1-n])
			for y := t.curY; y < t.curY+n; y++ {
				t.screenWrap[y] = false
				t.screenNonEmpty[y] = false
			}
			t.atPhantom = false
		}
	case 'M': // DL
		if t.curY >= t.scrollTop && t.curY <= t.scrollBot {
			n := min(max(p0, 1), t.scrollBot-t.curY+1)
			copy(t.screenWrap[t.curY:t.scrollBot+1-n], t.screenWrap[t.curY+n:t.scrollBot+1])
			copy(t.screenNonEmpty[t.curY:t.scrollBot+1-n], t.screenNonEmpty[t.curY+n:t.scrollBot+1])
			for y := t.scrollBot + 1 - n; y <= t.scrollBot; y++ {
				t.screenWrap[y] = false
				t.screenNonEmpty[y] = false
			}
			t.atPhantom = false
		}
	case 'K': // EL
		switch p0 {
		case 0: // cursor to end of line
			if t.curY >= 0 && t.curY < len(t.screenWrap) {
				t.screenWrap[t.curY] = false
				if t.curX == 0 {
					t.screenNonEmpty[t.curY] = false
				}
			}
		case 2: // entire line
			if t.curY >= 0 && t.curY < len(t.screenWrap) {
				t.screenWrap[t.curY] = false
				t.screenNonEmpty[t.curY] = false
			}
		}
		t.atPhantom = false
	case 'J': // ED
		switch p0 {
		case 0:
			for y := t.curY; y < t.h; y++ {
				t.screenWrap[y] = false
				if y > t.curY || t.curX == 0 {
					t.screenNonEmpty[y] = false
				}
			}
		case 1:
			for y := 0; y <= t.curY && y < t.h; y++ {
				t.screenWrap[y] = false
				if y < t.curY {
					t.screenNonEmpty[y] = false
				}
			}
		case 2:
			// Matches cvt's ClearWithScrollback(): pushes only non-empty screen lines.
			lastPushedIdx := -1
			for y := 0; y < t.h; y++ {
				if t.screenNonEmpty[y] {
					t.pushScrollback(t.screenWrap[y])
					lastPushedIdx = len(t.sbWrap) - 1
				}
			}
			// Ensure the final line pushed before clearing does not wrap onto the cleared screen.
			if lastPushedIdx >= 0 && len(t.sbWrap) > 0 {
				pos := t.sbHead - 1
				if pos < 0 {
					pos = len(t.sbWrap) - 1
				}
				if len(t.sbWrap) < t.maxScrollback {
					pos = len(t.sbWrap) - 1
				}
				t.sbWrap[pos] = false
			}
			clear(t.screenWrap)
			clear(t.screenNonEmpty)
		case 3:
			clear(t.screenWrap)
			clear(t.screenNonEmpty)
			t.sbWrap = t.sbWrap[:0]
			t.sbHead = 0
		}
		t.atPhantom = false
	}
}
