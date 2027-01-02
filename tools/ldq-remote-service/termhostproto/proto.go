package termhostproto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	ProtoVersion = 1

	PipePrefix = "ldq-term-v1-"

	MsgHello     byte = 0x01
	MsgHelloResp byte = 0x02
	MsgData      byte = 0x03
	MsgResize    byte = 0x04
	MsgExit      byte = 0x05
	MsgTitle     byte = 0x06
	MsgKill      byte = 0x09

	MaxFramePayload  = 4 * 1024 * 1024
	RingBufferBytes  = 2 * 1024 * 1024
	DefaultCols      = 120
	DefaultRows      = 30
	MinCols          = 20
	MinRows          = 5
	MaxCols          = 500
	MaxRows          = 200
)

// SessionMeta mirrors tunnel.TerminalSessionInfo fields on the stable daemon pipe.
type SessionMeta struct {
	SessionID     string `json:"sessionId"`
	Title         string `json:"title"`
	CustomTitle   bool   `json:"customTitle,omitempty"`
	Shell         string `json:"shell"`
	ShellLabel    string `json:"shellLabel"`
	Elevated      bool   `json:"elevated"`
	Username      string `json:"username,omitempty"`
	PID           uint32 `json:"pid,omitempty"`
	Cols          uint16 `json:"cols"`
	Rows          uint16 `json:"rows"`
	State         string `json:"state"`
	ExitCode      int    `json:"exitCode,omitempty"`
	CreatedAtMs   int64  `json:"createdAtMs"`
	LastActiveMs  int64  `json:"lastActiveMs"`
	AttachedCount int    `json:"attachedCount"`
	OwnerFP       string `json:"ownerFp,omitempty"`
	OwnerName     string `json:"ownerName,omitempty"`
	Seq           uint64 `json:"seq"`
	SortOrder     int64  `json:"sortOrder,omitempty"`
}

type HelloRequest struct {
	Action      string `json:"action"` // "info" | "attach" | "rename" | "set_order" | "kill" | "stage_paste"
	RenderMode  string `json:"renderMode,omitempty"` // "" (raw legacy) | "vt" (authoritative virtual screen)
	Title       string `json:"title,omitempty"`
	SortOrder   int64  `json:"sortOrder,omitempty"`
	Cols        uint16 `json:"cols,omitempty"`
	Rows        uint16 `json:"rows,omitempty"`
	LastSeq     uint64 `json:"lastSeq,omitempty"`
	PasteExt    string `json:"pasteExt,omitempty"`
	PasteKind   string `json:"pasteKind,omitempty"`
	PasteSize   int64  `json:"pasteSize,omitempty"`
	PasteSHA256 string `json:"pasteSha256,omitempty"`
}

type HelloResponse struct {
	OK            bool         `json:"ok"`
	Error         string       `json:"error,omitempty"`
	ProtoVersion  int          `json:"protoVersion"`
	RenderMode    string       `json:"renderMode,omitempty"`
	DaemonVersion string       `json:"daemonVersion,omitempty"`
	Info          *SessionMeta `json:"info,omitempty"`
	ReplayBaseSeq uint64       `json:"replayBaseSeq,omitempty"`
	CurrentSeq    uint64       `json:"currentSeq,omitempty"`
	StagedPath    string       `json:"stagedPath,omitempty"`
	PasteNeedData bool         `json:"pasteNeedData,omitempty"`
	AlreadyExists bool         `json:"alreadyExists,omitempty"`
}

func ClampSize(cols, rows uint16) (uint16, uint16) {
	if cols == 0 {
		cols = DefaultCols
	}
	if rows == 0 {
		rows = DefaultRows
	}
	if cols < MinCols {
		cols = MinCols
	} else if cols > MaxCols {
		cols = MaxCols
	}
	if rows < MinRows {
		rows = MinRows
	} else if rows > MaxRows {
		rows = MaxRows
	}
	return cols, rows
}

func FormatDefaultTitleForOS(shellLabel string, elevated bool, goos string) string {
	lbl := strings.TrimSpace(shellLabel)
	if goos == "darwin" {
		if lbl == "" {
			lbl = "Zsh"
		}
		if elevated {
			return "root:" + lbl
		}
		return lbl
	}
	if goos == "linux" {
		if lbl == "" {
			lbl = "Bash"
		}
		if elevated {
			return "root:" + lbl
		}
		return lbl
	}
	if lbl == "" {
		lbl = "PowerShell"
	}
	if elevated {
		return "管理员:" + lbl
	}
	return lbl
}

func FormatDefaultTitle(shellLabel string, elevated bool) string {
	return FormatDefaultTitleForOS(shellLabel, elevated, "windows")
}

func SanitizeTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= 96 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// NormalizeAutoTitle shortens full Windows executable paths emitted by ConPTY/shells
// (for example "管理员:C:\Program Files\PowerShell\7\pwsh.exe" -> "管理员:PowerShell")
// while leaving custom or non-executable titles intact.
func NormalizeAutoTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	prefix := ""
	rest := s
	switch {
	case strings.HasPrefix(rest, "管理员:"):
		prefix = "管理员:"
		rest = strings.TrimLeft(strings.TrimPrefix(rest, "管理员:"), " \t")
	case strings.HasPrefix(rest, "管理员："):
		prefix = "管理员:"
		rest = strings.TrimLeft(strings.TrimPrefix(rest, "管理员："), " \t")
	case strings.HasPrefix(rest, "Administrator:"):
		prefix = "Administrator:"
		rest = strings.TrimLeft(strings.TrimPrefix(rest, "Administrator:"), " \t")
	}

	exePart := rest
	suffix := ""
	if idx := strings.Index(rest, " - "); idx >= 0 {
		exePart = strings.TrimSpace(rest[:idx])
		suffix = rest[idx:]
	}
	if len(exePart) >= 2 && exePart[0] == '"' && exePart[len(exePart)-1] == '"' {
		exePart = strings.TrimSpace(exePart[1 : len(exePart)-1])
	}

	isDrivePath := len(exePart) >= 7 &&
		((exePart[0] >= 'A' && exePart[0] <= 'Z') || (exePart[0] >= 'a' && exePart[0] <= 'z')) &&
		exePart[1] == ':' && (exePart[2] == '\\' || exePart[2] == '/')
	isUNCPath := len(exePart) >= 7 && strings.HasPrefix(exePart, `\\`)
	if (!isDrivePath && !isUNCPath) || !strings.HasSuffix(strings.ToLower(exePart), ".exe") {
		return s
	}

	sepIdx := strings.LastIndexAny(exePart, `\/`)
	if sepIdx < 0 || sepIdx+1 >= len(exePart) {
		return s
	}
	base := exePart[sepIdx+1:]
	if len(base) <= 4 {
		return s
	}
	short := base[:len(base)-4]
	switch strings.ToLower(base) {
	case "pwsh.exe", "pwsh-preview.exe":
		short = "PowerShell"
	case "powershell.exe":
		short = "Windows PowerShell"
	case "cmd.exe":
		short = "命令提示符"
	}
	return prefix + short + suffix
}

func WriteAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		p = p[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func WriteFrame(w io.Writer, msgType byte, payload []byte) error {
	if len(payload) > MaxFramePayload {
		return fmt.Errorf("frame too large: %d", len(payload))
	}
	var hdr [5]byte
	hdr[0] = msgType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if err := WriteAll(w, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		return WriteAll(w, payload)
	}
	return nil
}

func ReadFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	msgType := hdr[0]
	n := binary.BigEndian.Uint32(hdr[1:5])
	if n > MaxFramePayload {
		return 0, nil, fmt.Errorf("frame exceeds limit: %d", n)
	}
	if n == 0 {
		return msgType, nil, nil
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return msgType, payload, nil
}

func WriteJSONFrame(w io.Writer, msgType byte, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFrame(w, msgType, data)
}

func ReadJSONFrame(r io.Reader, expectedType byte, out any) error {
	mt, payload, err := ReadFrame(r)
	if err != nil {
		return err
	}
	if mt != expectedType {
		return errors.New("unexpected frame type")
	}
	return json.Unmarshal(payload, out)
}

// RingBuffer stores the latest N bytes of ConPTY output with monotonic sequence offsets.
type RingBuffer struct {
	buf     []byte
	cap     int
	start   int
	length  int
	baseSeq uint64
	endSeq  uint64
}

func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = RingBufferBytes
	}
	return &RingBuffer{buf: make([]byte, capacity), cap: capacity}
}

func (rb *RingBuffer) EndSeq() uint64 { return rb.endSeq }

func (rb *RingBuffer) Write(p []byte) uint64 {
	n := len(p)
	if n == 0 {
		return rb.endSeq
	}
	if n >= rb.cap {
		copy(rb.buf, p[n-rb.cap:])
		rb.start = 0
		rb.length = rb.cap
		rb.endSeq += uint64(n)
		rb.baseSeq = rb.endSeq - uint64(rb.cap)
		return rb.endSeq
	}
	overflow := rb.length + n - rb.cap
	if overflow > 0 {
		rb.start = (rb.start + overflow) % rb.cap
		rb.length -= overflow
		rb.baseSeq += uint64(overflow)
	}
	writePos := (rb.start + rb.length) % rb.cap
	first := rb.cap - writePos
	if first >= n {
		copy(rb.buf[writePos:writePos+n], p)
	} else {
		copy(rb.buf[writePos:], p[:first])
		copy(rb.buf[:n-first], p[first:])
	}
	rb.length += n
	rb.endSeq += uint64(n)
	return rb.endSeq
}

func (rb *RingBuffer) SnapshotFrom(sinceSeq uint64) (data []byte, baseSeq uint64, endSeq uint64) {
	endSeq = rb.endSeq
	baseSeq = rb.baseSeq
	if rb.length == 0 || sinceSeq >= rb.endSeq {
		return nil, baseSeq, endSeq
	}
	eff := sinceSeq
	if eff < rb.baseSeq {
		eff = rb.baseSeq
	}
	skip := int(eff - rb.baseSeq)
	avail := rb.length - skip
	if avail <= 0 {
		return nil, baseSeq, endSeq
	}
	out := make([]byte, avail)
	readPos := (rb.start + skip) % rb.cap
	first := rb.cap - readPos
	if first >= avail {
		copy(out, rb.buf[readPos:readPos+avail])
	} else {
		copy(out, rb.buf[readPos:])
		copy(out[first:], rb.buf[:avail-first])
	}
	return out, eff, endSeq
}

// OSCTitleScanner extracts OSC 0 / OSC 2 titles across arbitrary chunk boundaries.
type OSCTitleScanner struct {
	state uint8
	param byte
	buf   []byte
}

func (s *OSCTitleScanner) Feed(chunk []byte) (lastTitle string, changed bool) {
	for _, b := range chunk {
		switch s.state {
		case 0:
			if b == 0x1b {
				s.state = 1
			}
		case 1:
			if b == ']' {
				s.state = 2
				s.param = 0
				s.buf = s.buf[:0]
			} else if b != 0x1b {
				s.state = 0
			}
		case 2:
			if b == '0' || b == '2' {
				s.param = b
			} else if b == ';' && (s.param == '0' || s.param == '2') {
				s.state = 3
				s.buf = s.buf[:0]
			} else {
				s.state = 0
			}
		case 3:
			if b == 0x07 {
				if t := SanitizeTitle(string(s.buf)); t != "" {
					lastTitle = t
					changed = true
				}
				s.buf = s.buf[:0]
				s.state = 0
			} else if b == 0x1b {
				s.state = 4
			} else if len(s.buf) < 256 {
				s.buf = append(s.buf, b)
			}
		case 4:
			if b == '\\' {
				if t := SanitizeTitle(string(s.buf)); t != "" {
					lastTitle = t
					changed = true
				}
				s.buf = s.buf[:0]
				s.state = 0
			} else {
				s.buf = s.buf[:0]
				s.state = 0
			}
		}
	}
	return lastTitle, changed
}
