package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

type tuiInputKind int

const (
	tuiInputBytes tuiInputKind = iota
	tuiInputMouse
	tuiInputPaste
)

type tuiMouseEvent struct {
	Button  int  // 0=left, 1=middle, 2=right, 64=wheelUp, 65=wheelDown, 66=wheelLeft, 67=wheelRight, 3=none(motion)
	Code    int  // raw SGR Pb code
	Col     int  // 1-based column
	Row     int  // 1-based row
	Release bool // true for 'm', false for 'M'
	Motion  bool // Pb & 32 != 0
	Shift   bool // Pb & 4 != 0
	Alt     bool // Pb & 8 != 0
	Ctrl    bool // Pb & 16 != 0
}

func (m tuiMouseEvent) IsWheelUp() bool   { return !m.Release && !m.Motion && (m.Code&67) == 64 }
func (m tuiMouseEvent) IsWheelDown() bool { return !m.Release && !m.Motion && (m.Code&67) == 65 }

// EncodeForRemote re-encodes the mouse event for a remote viewport whose top row is offset by 1
// (because row 1 of the outer terminal is our TUI tab bar).
func (m tuiMouseEvent) EncodeForRemote(sgr bool) []byte {
	remoteRow := m.Row - 1
	if remoteRow < 1 {
		remoteRow = 1
	}
	remoteCol := m.Col
	if remoteCol < 1 {
		remoteCol = 1
	}
	if sgr {
		termCh := 'M'
		if m.Release {
			termCh = 'm'
		}
		return []byte(fmt.Sprintf("\x1b[<%d;%d;%d%c", m.Code, remoteCol, remoteRow, termCh))
	}
	// Legacy X10 / normal mouse encoding (only valid up to 223).
	if remoteCol > 223 || remoteRow > 223 {
		return nil
	}
	cb := m.Code
	if m.Release {
		cb = (m.Code & ^3) | 3
	}
	return []byte{0x1b, '[', 'M', byte(cb + 32), byte(remoteCol + 32), byte(remoteRow + 32)}
}

type tuiInputEvent struct {
	Kind  tuiInputKind
	Bytes []byte
	Mouse tuiMouseEvent
	Paste []byte
}

const (
	bracketedPasteStart = "\x1b[200~"
	bracketedPasteEnd   = "\x1b[201~"
	maxPasteBufferBytes = 4 * 1024 * 1024
)

// tuiInputParser splits raw terminal stdin into normal byte chunks, SGR mouse events,
// and bracketed-paste payloads while keeping zero latency for ordinary keys/arrows.
type tuiInputParser struct {
	buf      []byte
	inPaste  bool
	pasteBuf []byte
}

func (p *tuiInputParser) HasPending() bool {
	return !p.inPaste && len(p.buf) > 0
}

// FlushPending flushes an incomplete ESC prefix after an escape timeout (e.g. standalone Esc key).
func (p *tuiInputParser) FlushPending() []tuiInputEvent {
	if p.inPaste || len(p.buf) == 0 {
		return nil
	}
	out := make([]byte, len(p.buf))
	copy(out, p.buf)
	p.buf = p.buf[:0]
	return []tuiInputEvent{{Kind: tuiInputBytes, Bytes: out}}
}

func (p *tuiInputParser) Feed(chunk []byte) []tuiInputEvent {
	if len(chunk) == 0 {
		return nil
	}
	p.buf = append(p.buf, chunk...)
	var events []tuiInputEvent
	var plain []byte
	flushPlain := func() {
		if len(plain) > 0 {
			cp := make([]byte, len(plain))
			copy(cp, plain)
			events = append(events, tuiInputEvent{Kind: tuiInputBytes, Bytes: cp})
			plain = plain[:0]
		}
	}

	for len(p.buf) > 0 {
		if p.inPaste {
			idx := bytes.Index(p.buf, []byte(bracketedPasteEnd))
			if idx >= 0 {
				p.appendPaste(p.buf[:idx])
				p.buf = p.buf[idx+len(bracketedPasteEnd):]
				p.inPaste = false
				cp := make([]byte, len(p.pasteBuf))
				copy(cp, p.pasteBuf)
				p.pasteBuf = p.pasteBuf[:0]
				events = append(events, tuiInputEvent{Kind: tuiInputPaste, Paste: cp})
				continue
			}
			// Keep up to len(bracketedPasteEnd)-1 trailing bytes in case the end marker splits across reads.
			keep := len(bracketedPasteEnd) - 1
			if len(p.buf) > keep {
				cut := len(p.buf) - keep
				p.appendPaste(p.buf[:cut])
				p.buf = p.buf[cut:]
			}
			break
		}

		escIdx := bytes.IndexByte(p.buf, 0x1b)
		if escIdx < 0 {
			plain = append(plain, p.buf...)
			p.buf = p.buf[:0]
			break
		}
		if escIdx > 0 {
			plain = append(plain, p.buf[:escIdx]...)
			p.buf = p.buf[escIdx:]
		}

		// Now p.buf[0] == 0x1b.
		if len(p.buf) == 1 {
			// Incomplete lone ESC at end of chunk; wait briefly for follow-up bytes.
			break
		}
		if p.buf[1] != '[' {
			// Not CSI (e.g. SS3 \x1bO or Alt+key). Emit ESC and continue immediately.
			plain = append(plain, p.buf[0])
			p.buf = p.buf[1:]
			continue
		}
		if len(p.buf) == 2 {
			// "\x1b[" could be start of SGR mouse or bracketed paste.
			break
		}

		// Case 1: SGR mouse "\x1b[<Pb;Px;PyM" or "...m".
		if p.buf[2] == '<' {
			ev, consumed, status := parseSGRMouseSeq(p.buf)
			if status == sgrMouseComplete {
				flushPlain()
				events = append(events, tuiInputEvent{Kind: tuiInputMouse, Mouse: ev})
				p.buf = p.buf[consumed:]
				continue
			}
			if status == sgrMouseIncomplete {
				break
			}
			// Malformed: emit ESC as plain and move on.
			plain = append(plain, p.buf[0])
			p.buf = p.buf[1:]
			continue
		}

		// Case 2: Bracketed paste start "\x1b[200~".
		if bytes.HasPrefix(p.buf, []byte(bracketedPasteStart)) {
			flushPlain()
			p.buf = p.buf[len(bracketedPasteStart):]
			p.inPaste = true
			p.pasteBuf = p.pasteBuf[:0]
			continue
		}
		if len(p.buf) < len(bracketedPasteStart) && bytes.HasPrefix([]byte(bracketedPasteStart), p.buf) {
			// Still matching prefix of "\x1b[200~".
			break
		}

		// Ordinary CSI sequence (e.g. \x1b[A, \x1b[1;5C): emit ESC and let outer loop drain remaining bytes immediately.
		plain = append(plain, p.buf[0])
		p.buf = p.buf[1:]
	}

	flushPlain()
	return events
}

func (p *tuiInputParser) appendPaste(data []byte) {
	if len(data) == 0 || len(p.pasteBuf) >= maxPasteBufferBytes {
		return
	}
	remain := maxPasteBufferBytes - len(p.pasteBuf)
	if len(data) > remain {
		data = data[:remain]
	}
	p.pasteBuf = append(p.pasteBuf, data...)
}

type sgrMouseStatus int

const (
	sgrMouseIncomplete sgrMouseStatus = iota
	sgrMouseComplete
	sgrMouseInvalid
)

func parseSGRMouseSeq(buf []byte) (tuiMouseEvent, int, sgrMouseStatus) {
	// buf starts with "\x1b[<"
	if len(buf) < 3 || buf[0] != 0x1b || buf[1] != '[' || buf[2] != '<' {
		return tuiMouseEvent{}, 0, sgrMouseInvalid
	}
	maxScan := len(buf)
	if maxScan > 36 {
		maxScan = 36
	}
	for i := 3; i < maxScan; i++ {
		b := buf[i]
		if b == 'M' || b == 'm' {
			body := string(buf[3:i])
			parts := strings.Split(body, ";")
			if len(parts) != 3 {
				return tuiMouseEvent{}, 0, sgrMouseInvalid
			}
			pb, err1 := strconv.Atoi(parts[0])
			px, err2 := strconv.Atoi(parts[1])
			py, err3 := strconv.Atoi(parts[2])
			if err1 != nil || err2 != nil || err3 != nil || pb < 0 || px < 1 || py < 1 {
				return tuiMouseEvent{}, 0, sgrMouseInvalid
			}
			btn := pb & 3
			if pb&64 != 0 {
				btn = 64 + (pb & 3)
			}
			return tuiMouseEvent{
				Button:  btn,
				Code:    pb,
				Col:     px,
				Row:     py,
				Release: b == 'm',
				Motion:  pb&32 != 0,
				Shift:   pb&4 != 0,
				Alt:     pb&8 != 0,
				Ctrl:    pb&16 != 0,
			}, i + 1, sgrMouseComplete
		}
		if (b < '0' || b > '9') && b != ';' {
			return tuiMouseEvent{}, 0, sgrMouseInvalid
		}
	}
	if len(buf) >= 36 {
		return tuiMouseEvent{}, 0, sgrMouseInvalid
	}
	return tuiMouseEvent{}, 0, sgrMouseIncomplete
}

// buildOSC52CopySeq encodes text as an OSC 52 clipboard write sequence understood by
// Windows Terminal, iTerm2, WezTerm, Alacritty, Kitty, and tmux over SSH.
func buildOSC52CopySeq(text string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	return "\x1b]52;c;" + encoded + "\x07"
}
