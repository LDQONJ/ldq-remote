package termhostproto

// VTModeTracker scans a ConPTY/VT output stream and tracks DEC private modes
// needed to keep a local Windows console host's input mode (QuickEdit vs mouse
// reporting) and exit cleanup synchronized with the attached remote shell/TUI.
type VTModeTracker struct {
	state int
	buf   []byte

	mouse1000      bool
	mouse1002      bool
	mouse1003      bool
	mouse1006      bool
	focusReport    bool
	cursorKeys     bool
	bracketedPaste bool
	win32Input     bool
	altScreen      bool
	cursorHidden   bool
}

const (
	vtStateGround = iota
	vtStateEsc
	vtStateCSI
	vtStateCSIPrivate
)

func (t *VTModeTracker) MouseTrackingActive() bool {
	return t.mouse1000 || t.mouse1002 || t.mouse1003
}

func (t *VTModeTracker) SGRMouseActive() bool {
	return t.mouse1006
}

func (t *VTModeTracker) AltScreenActive() bool {
	return t.altScreen
}

func (t *VTModeTracker) CursorHidden() bool {
	return t.cursorHidden
}

func (t *VTModeTracker) Win32InputActive() bool {
	return t.win32Input
}

func (t *VTModeTracker) FocusReportActive() bool {
	return t.focusReport
}

// RestorePrefix builds a minimal DEC private mode prefix suitable for prepending
// to a truncated replay tail whose original enter-alt-screen/mode sequences were evicted.
func (t *VTModeTracker) RestorePrefix() []byte {
	if !t.altScreen && !t.cursorKeys && !t.focusReport && !t.bracketedPaste && !t.win32Input && !t.MouseTrackingActive() && !t.mouse1006 && !t.cursorHidden {
		return nil
	}
	out := make([]byte, 0, 64)
	if t.altScreen {
		out = append(out, "\x1b[?1049h\x1b[2J\x1b[H"...)
	}
	if t.cursorKeys {
		out = append(out, "\x1b[?1h"...)
	}
	if t.focusReport {
		out = append(out, "\x1b[?1004h"...)
	}
	if t.bracketedPaste {
		out = append(out, "\x1b[?2004h"...)
	}
	if t.win32Input {
		out = append(out, "\x1b[?9001h"...)
	}
	if t.mouse1000 {
		out = append(out, "\x1b[?1000h"...)
	}
	if t.mouse1002 {
		out = append(out, "\x1b[?1002h"...)
	}
	if t.mouse1003 {
		out = append(out, "\x1b[?1003h"...)
	}
	if t.mouse1006 {
		out = append(out, "\x1b[?1006h"...)
	}
	if t.cursorHidden {
		out = append(out, "\x1b[?25l"...)
	}
	return out
}

func (t *VTModeTracker) Reset() {
	t.state = vtStateGround
	t.buf = t.buf[:0]
	t.mouse1000 = false
	t.mouse1002 = false
	t.mouse1003 = false
	t.mouse1006 = false
	t.focusReport = false
	t.cursorKeys = false
	t.bracketedPaste = false
	t.win32Input = false
	t.altScreen = false
	t.cursorHidden = false
}

func (t *VTModeTracker) Feed(p []byte) {
	for _, b := range p {
		switch t.state {
		case vtStateGround:
			if b == 0x1b {
				t.state = vtStateEsc
			}
		case vtStateEsc:
			switch b {
			case '[':
				t.state = vtStateCSI
				t.buf = t.buf[:0]
			case 'c':
				// RIS (Reset to Initial State)
				t.Reset()
			case 0x1b:
				t.state = vtStateEsc
			default:
				t.state = vtStateGround
			}
		case vtStateCSI:
			if b == '?' {
				t.state = vtStateCSIPrivate
				t.buf = t.buf[:0]
			} else if b == 0x1b {
				t.state = vtStateEsc
			} else if b >= 0x40 && b <= 0x7e {
				t.state = vtStateGround
			} else if b < 0x20 || b > 0x3f {
				t.state = vtStateGround
			}
		case vtStateCSIPrivate:
			if (b >= '0' && b <= '9') || b == ';' {
				if len(t.buf) < 64 {
					t.buf = append(t.buf, b)
				} else {
					t.state = vtStateGround
					t.buf = t.buf[:0]
				}
			} else if b == 'h' || b == 'l' {
				t.applyPrivateMode(b == 'h')
				t.state = vtStateGround
				t.buf = t.buf[:0]
			} else if b == 0x1b {
				t.state = vtStateEsc
				t.buf = t.buf[:0]
			} else {
				t.state = vtStateGround
				t.buf = t.buf[:0]
			}
		}
	}
}

func (t *VTModeTracker) applyPrivateMode(enable bool) {
	if len(t.buf) == 0 {
		return
	}
	val := 0
	hasDigit := false
	flush := func() {
		if !hasDigit {
			val = 0
			return
		}
		switch val {
		case 1:
			t.cursorKeys = enable
		case 2004:
			t.bracketedPaste = enable
		case 9001:
			t.win32Input = enable
		case 1000:
			t.mouse1000 = enable
		case 1002:
			t.mouse1002 = enable
		case 1003:
			t.mouse1003 = enable
		case 1006:
			t.mouse1006 = enable
		case 1004:
			t.focusReport = enable
		case 1049, 1047, 47:
			t.altScreen = enable
		case 25:
			t.cursorHidden = !enable
		}
		val = 0
		hasDigit = false
	}
	for _, b := range t.buf {
		if b == ';' {
			flush()
			continue
		}
		if b >= '0' && b <= '9' {
			val = val*10 + int(b-'0')
			hasDigit = true
		}
	}
	flush()
}
