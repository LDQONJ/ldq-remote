//go:build windows || darwin || linux

package main

import "bytes"

// vtQueryStripper removes terminal query escape sequences that ldq-term-host's
// authoritative cvt.Emulator has already answered directly into the PTY.
// Forwarding those queries to attached viewers (libvterm, Termux TerminalEmulator,
// Windows Terminal, etc.) or storing them in replay rings causes duplicate / late
// responses (such as stray ";3R" CPR fragments after exiting agy/vim/nano).
type vtQueryStripper struct {
	state uint8
	buf   []byte
	escST bool
}

const (
	vtqGround uint8 = iota
	vtqEsc
	vtqCSI
	vtqOSC
	vtqDCS
)

func (s *vtQueryStripper) Filter(chunk []byte) []byte {
	if len(chunk) == 0 {
		return chunk
	}
	// Fast path: if idle and chunk contains no ESC byte, return slice untouched.
	if s.state == vtqGround && bytes.IndexByte(chunk, 0x1b) < 0 {
		return chunk
	}

	out := make([]byte, 0, len(chunk)+len(s.buf))
	flushBuf := func() {
		if len(s.buf) > 0 {
			out = append(out, s.buf...)
			s.buf = s.buf[:0]
		}
		s.state = vtqGround
		s.escST = false
	}

	for _, b := range chunk {
		switch s.state {
		case vtqGround:
			if b == 0x1b {
				s.buf = append(s.buf[:0], b)
				s.state = vtqEsc
			} else {
				out = append(out, b)
			}

		case vtqEsc:
			switch b {
			case '[':
				s.buf = append(s.buf, b)
				s.state = vtqCSI
			case ']':
				s.buf = append(s.buf, b)
				s.state = vtqOSC
				s.escST = false
			case 'P':
				s.buf = append(s.buf, b)
				s.state = vtqDCS
				s.escST = false
			case 0x1b:
				out = append(out, s.buf...)
				s.buf = append(s.buf[:0], b)
			default:
				s.buf = append(s.buf, b)
				flushBuf()
			}

		case vtqCSI:
			if b == 0x1b {
				out = append(out, s.buf...)
				s.buf = append(s.buf[:0], b)
				s.state = vtqEsc
				continue
			}
			s.buf = append(s.buf, b)
			if b >= 0x40 && b <= 0x7e {
				if isCSITerminalQuery(s.buf[2:]) {
					s.buf = s.buf[:0]
					s.state = vtqGround
				} else {
					flushBuf()
				}
			} else if b < 0x20 || b > 0x3f || len(s.buf) > 48 {
				flushBuf()
			}

		case vtqOSC:
			if s.escST {
				s.escST = false
				s.buf = append(s.buf, b)
				if b == '\\' {
					if isOSCTerminalQuery(s.buf[2 : len(s.buf)-2]) {
						s.buf = s.buf[:0]
						s.state = vtqGround
					} else {
						flushBuf()
					}
				} else if b == 0x1b {
					out = append(out, s.buf[:len(s.buf)-1]...)
					s.buf = append(s.buf[:0], b)
					s.state = vtqEsc
				} else {
					flushBuf()
				}
				continue
			}
			if b == 0x07 {
				s.buf = append(s.buf, b)
				if isOSCTerminalQuery(s.buf[2 : len(s.buf)-1]) {
					s.buf = s.buf[:0]
					s.state = vtqGround
				} else {
					flushBuf()
				}
				continue
			}
			if b == 0x1b {
				s.buf = append(s.buf, b)
				s.escST = true
				continue
			}
			s.buf = append(s.buf, b)
			if !couldBeOSCTerminalQueryPrefix(s.buf[2:]) || len(s.buf) > 40 {
				flushBuf()
			}

		case vtqDCS:
			if s.escST {
				s.escST = false
				s.buf = append(s.buf, b)
				if b == '\\' {
					if isDCSTerminalQuery(s.buf[2 : len(s.buf)-2]) {
						s.buf = s.buf[:0]
						s.state = vtqGround
					} else {
						flushBuf()
					}
				} else if b == 0x1b {
					out = append(out, s.buf[:len(s.buf)-1]...)
					s.buf = append(s.buf[:0], b)
					s.state = vtqEsc
				} else {
					flushBuf()
				}
				continue
			}
			if b == 0x1b {
				s.buf = append(s.buf, b)
				s.escST = true
				continue
			}
			s.buf = append(s.buf, b)
			if !couldBeDCSTerminalQueryPrefix(s.buf[2:]) || len(s.buf) > 256 {
				flushBuf()
			}
		}
	}
	return out
}

func isCSITerminalQuery(seq []byte) bool {
	if len(seq) == 0 {
		return false
	}
	final := seq[len(seq)-1]
	body := seq[:len(seq)-1]
	switch final {
	case 'c':
		// DA1 (CSI c / CSI 0 c), DA2 (CSI > c / CSI > 0 c), DA3 (CSI = c / CSI = 0 c).
		return len(body) == 0 || bytes.Equal(body, []byte("0")) ||
			bytes.Equal(body, []byte(">")) || bytes.Equal(body, []byte(">0")) ||
			bytes.Equal(body, []byte("=")) || bytes.Equal(body, []byte("=0"))
	case 'n':
		// DSR / CPR / DECXCPR: CSI 5 n, CSI 6 n, CSI ? 5 n, CSI ? 6 n.
		return bytes.Equal(body, []byte("5")) || bytes.Equal(body, []byte("6")) ||
			bytes.Equal(body, []byte("?5")) || bytes.Equal(body, []byte("?6"))
	case 'p':
		// DECRQM: CSI Ps $ p or CSI ? Ps $ p.
		if len(body) < 2 || body[len(body)-1] != '$' {
			return false
		}
		p := body[:len(body)-1]
		if len(p) > 0 && p[0] == '?' {
			p = p[1:]
		}
		if len(p) == 0 {
			return false
		}
		for _, ch := range p {
			if ch < '0' || ch > '9' {
				return false
			}
		}
		return true
	case 'q':
		// XTVERSION: CSI > q / CSI > 0 q.
		return bytes.Equal(body, []byte(">")) || bytes.Equal(body, []byte(">0"))
	case 'u':
		// Kitty keyboard protocol query: CSI ? u (strictly query; do not touch push/pop/set).
		return bytes.Equal(body, []byte("?"))
	case 't':
		// XTWINOPS report queries (11,13,14,16,18,19,20,21); preserve 22/23 title stack ops.
		return bytes.Equal(body, []byte("11")) || bytes.Equal(body, []byte("13")) ||
			bytes.Equal(body, []byte("14")) || bytes.Equal(body, []byte("16")) ||
			bytes.Equal(body, []byte("18")) || bytes.Equal(body, []byte("19")) ||
			bytes.Equal(body, []byte("20")) || bytes.Equal(body, []byte("21"))
	}
	return false
}

var oscQueryTargets = [][]byte{
	[]byte("10;?"),
	[]byte("11;?"),
	[]byte("12;?"),
	[]byte("1337;ReportCellSize"),
}

func couldBeOSCTerminalQueryPrefix(body []byte) bool {
	for _, target := range oscQueryTargets {
		if len(body) <= len(target) && bytes.HasPrefix(target, body) {
			return true
		}
	}
	return false
}

func isOSCTerminalQuery(body []byte) bool {
	for _, target := range oscQueryTargets {
		if bytes.Equal(body, target) {
			return true
		}
	}
	return false
}

func couldBeDCSTerminalQueryPrefix(body []byte) bool {
	if len(body) == 0 {
		return true
	}
	if len(body) == 1 {
		return body[0] == '$' || body[0] == '+'
	}
	return (body[0] == '$' || body[0] == '+') && body[1] == 'q'
}

func isDCSTerminalQuery(body []byte) bool {
	return len(body) >= 2 && (body[0] == '$' || body[0] == '+') && body[1] == 'q'
}
