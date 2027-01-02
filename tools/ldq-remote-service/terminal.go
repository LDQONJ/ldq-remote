package tunnel

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
	"github.com/quic-go/quic-go"
)

const (
	termMsgHello     byte = 0x01
	termMsgHelloResp byte = 0x02
	termMsgData      byte = 0x03
	termMsgResize    byte = 0x04
	termMsgExit      byte = 0x05
	termMsgTitle     byte = 0x06
	termMsgPing      byte = 0x07
	termMsgPong      byte = 0x08
	termMsgKill      byte = 0x09

	termMaxFramePayload     = 4 * 1024 * 1024
	termRingCapacityBytes   = 2 * 1024 * 1024 // 2 MiB scrollback per terminal session
	termReplayChunkBytes    = 32 * 1024
	termSubscriberChanCap   = 2048
	termMaxSessions         = 16
	termDefaultCols       = 120
	termDefaultRows       = 30
	termMinCols           = 20
	termMinRows           = 5
	termMaxCols           = 500
	termMaxRows           = 200

	TerminalErrCodeDenied        = "terminal_denied"
	TerminalErrCodeUnsupportedOS = "unsupported_os"
	TerminalErrCodeAuthRequired  = "auth_required"
	TerminalErrCodeAuthFailed    = "auth_failed"
	TerminalErrCodeNotFound      = "not_found"
	TerminalErrCodeLimitReached  = "limit_reached"
	TerminalErrCodeSpawnFailed   = "spawn_failed"

	idleTerminalDeniedErrMsg = "对方未开启“允许未远控本机时使用终端”"
	terminalUnsupportedOSMsg = "目标设备暂不支持远程终端"
)

type TerminalShellOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path,omitempty"`
}

type TerminalSessionInfo struct {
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
	State         string `json:"state"` // "running" | "exited"
	ExitCode      int    `json:"exitCode,omitempty"`
	CreatedAtMs   int64  `json:"createdAtMs"`
	LastActiveMs  int64  `json:"lastActiveMs"`
	AttachedCount int    `json:"attachedCount"`
	OwnerFP       string `json:"ownerFp,omitempty"`
	OwnerName     string `json:"ownerName,omitempty"`
	Seq           uint64 `json:"seq"`
	SortOrder     int64  `json:"sortOrder,omitempty"`
}

type TerminalOpenRequest struct {
	Action      string   `json:"action"` // "list" | "create" | "attach" | "kill" | "rename" | "reorder" | "stage_paste"
	SessionID   string   `json:"sessionId,omitempty"`
	SessionIDs  []string `json:"sessionIds,omitempty"`
	Shell       string   `json:"shell,omitempty"` // "" (auto: pwsh->powershell->cmd) | "pwsh" | "powershell" | "cmd"
	Title       string   `json:"title,omitempty"`
	Cols        uint16   `json:"cols,omitempty"`
	Rows        uint16   `json:"rows,omitempty"`
	Elevated    *bool    `json:"elevated,omitempty"` // nil -> default true
	Username    string   `json:"username,omitempty"`
	Password    string   `json:"password,omitempty"`
	Domain      string   `json:"domain,omitempty"`
	ForceLogon  bool     `json:"forceLogon,omitempty"`
	LastSeq     uint64   `json:"lastSeq,omitempty"`
	ClientName  string   `json:"clientName,omitempty"`
	PasteExt    string   `json:"pasteExt,omitempty"`
	PasteKind   string   `json:"pasteKind,omitempty"`
	PasteSize   int64    `json:"pasteSize,omitempty"`
	PasteSHA256 string   `json:"pasteSha256,omitempty"`
}

type TerminalOpenResponse struct {
	OK              bool                  `json:"ok"`
	HostOS          string                `json:"hostOs,omitempty"`
	Error           string                `json:"error,omitempty"`
	ErrorCode       string                `json:"errorCode,omitempty"`
	Session         *TerminalSessionInfo  `json:"session,omitempty"`
	Sessions        []TerminalSessionInfo `json:"sessions,omitempty"`
	AvailableShells []TerminalShellOption `json:"availableShells,omitempty"`
	ReplayBaseSeq   uint64                `json:"replayBaseSeq,omitempty"`
	CurrentSeq      uint64                `json:"currentSeq,omitempty"`
	NeedsLogon      bool                  `json:"needsLogon,omitempty"`
	DefaultUser     string                `json:"defaultUser,omitempty"`
	StagedPath      string                `json:"stagedPath,omitempty"`
	PasteNeedData   bool                  `json:"pasteNeedData,omitempty"`
	AlreadyExists   bool                  `json:"alreadyExists,omitempty"`
}

type terminalSpawnSpec struct {
	SessionID        string
	Title            string
	Shell            string
	Cwd              string
	Cols             uint16
	Rows             uint16
	Elevated         bool
	Username         string
	DefaultLoginUser string
	Password         string
	Domain           string
	ForceLogon       bool
}

var errTermHostUnavailable = errors.New("ldq-term-host unavailable")

type detachableTerminalBackend interface {
	Detach() error
	IsDetached() bool
}

type exitReportedTerminalBackend interface {
	SawExit() bool
}

type renamableTerminalBackend interface {
	Rename(title string) (TerminalSessionInfo, bool)
}

type orderableTerminalBackend interface {
	SetSortOrder(order int64) bool
}

type titleCallbackBackend interface {
	SetTitleCallback(fn func(title string))
}

type forceResizableBackend interface {
	ForceResize(cols, rows uint16) error
}

type snapshottableTerminalBackend interface {
	Snapshot() ([]byte, bool)
}

func sessionMetaToInfo(m termhostproto.SessionMeta) TerminalSessionInfo {
	return TerminalSessionInfo{
		SessionID:     m.SessionID,
		Title:         m.Title,
		CustomTitle:   m.CustomTitle,
		Shell:         m.Shell,
		ShellLabel:    m.ShellLabel,
		Elevated:      m.Elevated,
		Username:      m.Username,
		PID:           m.PID,
		Cols:          m.Cols,
		Rows:          m.Rows,
		State:         m.State,
		ExitCode:      m.ExitCode,
		CreatedAtMs:   m.CreatedAtMs,
		LastActiveMs:  m.LastActiveMs,
		AttachedCount: m.AttachedCount,
		OwnerFP:       m.OwnerFP,
		OwnerName:     m.OwnerName,
		Seq:           m.Seq,
		SortOrder:     m.SortOrder,
	}
}

type terminalSpawnError struct {
	Code        string
	Message     string
	NeedsLogon  bool
	DefaultUser string
}

func (e *terminalSpawnError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type terminalProcessBackend interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows uint16) error
	Kill() error
	Wait() int
	Close() error
	PID() uint32
	ShellID() string
	ShellLabel() string
	ResolvedElevated() bool
	ResolvedUsername() string
}

func clampTerminalSize(cols, rows uint16) (uint16, uint16) {
	if cols == 0 {
		cols = termDefaultCols
	}
	if rows == 0 {
		rows = termDefaultRows
	}
	if cols < termMinCols {
		cols = termMinCols
	} else if cols > termMaxCols {
		cols = termMaxCols
	}
	if rows < termMinRows {
		rows = termMinRows
	} else if rows > termMaxRows {
		rows = termMaxRows
	}
	return cols, rows
}

func formatDefaultTerminalTitle(shellLabel string, elevated bool) string {
	return termhostproto.FormatDefaultTitleForOS(shellLabel, elevated, runtime.GOOS)
}

func sanitizeTerminalTitle(raw string) string {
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

func newTerminalSessionID() string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	return "term-" + hex.EncodeToString(raw[:])
}

func writeTermFrame(w io.Writer, msgType byte, payload []byte) error {
	if len(payload) > termMaxFramePayload {
		return fmt.Errorf("terminal frame too large: %d", len(payload))
	}
	var hdr [5]byte
	hdr[0] = msgType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if err := writeAll(w, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		return writeAll(w, payload)
	}
	return nil
}

func readTermFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	msgType := hdr[0]
	n := binary.BigEndian.Uint32(hdr[1:5])
	if n > termMaxFramePayload {
		return 0, nil, fmt.Errorf("terminal frame exceeds limit: %d", n)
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

func writeTermJSONFrame(w io.Writer, msgType byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeTermFrame(w, msgType, raw)
}

func readTermJSONFrame(r io.Reader, expectedType byte, out any) error {
	msgType, payload, err := readTermFrame(r)
	if err != nil {
		return err
	}
	if msgType != expectedType {
		return fmt.Errorf("unexpected terminal frame type: got=%d want=%d", msgType, expectedType)
	}
	return json.Unmarshal(payload, out)
}

// termRingBuffer stores the trailing capacity bytes of terminal output with monotonic byte sequence numbers.
type termRingBuffer struct {
	buf     []byte
	cap     int
	start   int
	length  int
	baseSeq uint64
	endSeq  uint64
}

func newTermRingBuffer(capacity int) *termRingBuffer {
	if capacity <= 0 {
		capacity = termRingCapacityBytes
	}
	return &termRingBuffer{
		buf: make([]byte, capacity),
		cap: capacity,
	}
}

func (rb *termRingBuffer) Write(p []byte) uint64 {
	if len(p) == 0 {
		return rb.endSeq
	}
	n := len(p)
	if n >= rb.cap {
		tail := p[n-rb.cap:]
		copy(rb.buf, tail)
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

func (rb *termRingBuffer) SnapshotFrom(sinceSeq uint64) (data []byte, baseSeq uint64, endSeq uint64) {
	endSeq = rb.endSeq
	baseSeq = rb.baseSeq
	if rb.length == 0 || sinceSeq >= rb.endSeq {
		return nil, baseSeq, endSeq
	}
	effectiveStartSeq := sinceSeq
	if effectiveStartSeq < rb.baseSeq {
		effectiveStartSeq = rb.baseSeq
	}
	skip := int(effectiveStartSeq - rb.baseSeq)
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
	return out, effectiveStartSeq, endSeq
}

// oscTitleScanner incrementally scans VT100/xterm OSC 0 and OSC 2 title sequences across chunk boundaries.
type oscTitleScanner struct {
	state uint8 // 0=normal, 1=sawESC, 2=sawOSCParam, 3=inTitle, 4=inTitleSawESC
	param byte
	buf   []byte
}

func (s *oscTitleScanner) Feed(chunk []byte) (lastTitle string, changed bool) {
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
			if b == 0x07 { // BEL terminates OSC
				if t := sanitizeTerminalTitle(string(s.buf)); t != "" {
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
			if b == '\\' { // ST (ESC \) terminates OSC
				if t := sanitizeTerminalTitle(string(s.buf)); t != "" {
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

type termOutMsg struct {
	msgType  byte
	seqEnd   uint64
	data     []byte
	title    string
	exitCode int
}

type termSubscriber struct {
	id       uint64
	ch       chan termOutMsg
	closed   atomic.Bool
	onDetach atomic.Pointer[func()]
}

func (sub *termSubscriber) setOnDetach(fn func()) {
	if sub == nil || fn == nil {
		return
	}
	sub.onDetach.Store(&fn)
	if sub.closed.Load() {
		if p := sub.onDetach.Swap(nil); p != nil {
			(*p)()
		}
	}
}

func (sub *termSubscriber) trySend(msg termOutMsg) bool {
	if sub == nil || sub.closed.Load() {
		return false
	}
	select {
	case sub.ch <- msg:
		return true
	default:
		return false
	}
}

type TerminalSession struct {
	hub *TerminalHub

	mu           sync.Mutex
	id           string
	title        string
	autoTitle    string
	customTitle  bool
	shell        string
	shellLabel   string
	elevated     bool
	username     string
	cols         uint16
	rows         uint16
	createdAtMs  int64
	lastActiveMs int64
	sortOrder    int64
	ownerFP      string
	ownerName    string
	state        string // "running" | "exited"
	exitCode     int
	exitedAt     time.Time
	killed       bool

	backend terminalProcessBackend
	ring    *termRingBuffer
	osc     oscTitleScanner
	modes   termhostproto.VTModeTracker
	subs    map[uint64]*termSubscriber
	subSeq  uint64
	doneCh  chan struct{}
}

func (s *TerminalSession) infoLocked() TerminalSessionInfo {
	var pid uint32
	if s.backend != nil {
		pid = s.backend.PID()
	}
	return TerminalSessionInfo{
		SessionID:     s.id,
		Title:         s.title,
		CustomTitle:   s.customTitle,
		Shell:         s.shell,
		ShellLabel:    s.shellLabel,
		Elevated:      s.elevated,
		Username:      s.username,
		PID:           pid,
		Cols:          s.cols,
		Rows:          s.rows,
		State:         s.state,
		ExitCode:      s.exitCode,
		CreatedAtMs:   s.createdAtMs,
		LastActiveMs:  s.lastActiveMs,
		AttachedCount: len(s.subs),
		OwnerFP:       s.ownerFP,
		OwnerName:     s.ownerName,
		Seq:           s.ring.endSeq,
		SortOrder:     s.sortOrder,
	}
}

func (s *TerminalSession) Info() TerminalSessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.infoLocked()
}

func (s *TerminalSession) SetSortOrder(order int64) bool {
	if order < 0 {
		return false
	}
	s.mu.Lock()
	changed := s.sortOrder != order
	s.sortOrder = order
	backend := s.backend
	s.mu.Unlock()
	if ob, ok := backend.(orderableTerminalBackend); ok {
		ob.SetSortOrder(order)
	}
	return changed
}

func (s *TerminalSession) SetCustomTitle(title string) (TerminalSessionInfo, bool) {
	clean := sanitizeTerminalTitle(title)
	s.mu.Lock()
	backend := s.backend
	s.mu.Unlock()
	if rb, ok := backend.(renamableTerminalBackend); ok {
		info, renamed := rb.Rename(clean)
		if !renamed {
			return s.Info(), false
		}
		s.mu.Lock()
		changed := s.title != info.Title || s.customTitle != info.CustomTitle
		s.title = info.Title
		s.customTitle = info.CustomTitle
		if !info.CustomTitle {
			s.autoTitle = info.Title
		}
		s.lastActiveMs = time.Now().UnixMilli()
		outInfo := s.infoLocked()
		var subs []*termSubscriber
		if changed {
			subs = make([]*termSubscriber, 0, len(s.subs))
			for _, sub := range s.subs {
				subs = append(subs, sub)
			}
		}
		s.mu.Unlock()
		for _, sub := range subs {
			sub.trySend(termOutMsg{msgType: termMsgTitle, title: info.Title})
		}
		return outInfo, changed
	}

	s.mu.Lock()
	var nextTitle string
	var changed bool
	if clean == "" {
		restored := s.autoTitle
		if restored == "" {
			restored = formatDefaultTerminalTitle(s.shellLabel, s.elevated)
		}
		changed = s.customTitle || s.title != restored
		s.customTitle = false
		s.title = restored
		nextTitle = restored
	} else {
		changed = !s.customTitle || s.title != clean
		s.title = clean
		s.customTitle = true
		nextTitle = clean
	}
	s.lastActiveMs = time.Now().UnixMilli()
	info := s.infoLocked()
	var subs []*termSubscriber
	if changed {
		subs = make([]*termSubscriber, 0, len(s.subs))
		for _, sub := range s.subs {
			subs = append(subs, sub)
		}
	}
	s.mu.Unlock()

	for _, sub := range subs {
		sub.trySend(termOutMsg{msgType: termMsgTitle, title: nextTitle})
	}
	return info, changed
}

func (s *TerminalSession) applyRemoteTitle(title string) {
	clean := sanitizeTerminalTitle(title)
	if clean == "" {
		return
	}
	s.mu.Lock()
	if s.title == clean {
		s.mu.Unlock()
		return
	}
	s.title = clean
	if !s.customTitle {
		s.autoTitle = clean
	}
	s.lastActiveMs = time.Now().UnixMilli()
	subs := make([]*termSubscriber, 0, len(s.subs))
	for _, sub := range s.subs {
		subs = append(subs, sub)
	}
	s.mu.Unlock()
	for _, sub := range subs {
		sub.trySend(termOutMsg{msgType: termMsgTitle, title: clean})
	}
	if s.hub != nil {
		s.hub.notifyChange()
	}
}

func (s *TerminalSession) WriteInput(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	s.mu.Lock()
	if s.state != "running" || s.backend == nil {
		s.mu.Unlock()
		return errors.New("terminal session is not running")
	}
	backend := s.backend
	s.lastActiveMs = time.Now().UnixMilli()
	s.mu.Unlock()
	_, err := backend.Write(p)
	return err
}

func (s *TerminalSession) Resize(cols, rows uint16) error {
	cols, rows = clampTerminalSize(cols, rows)
	s.mu.Lock()
	if s.state != "running" || s.backend == nil {
		s.mu.Unlock()
		return nil
	}
	// External ldq-term-host daemons can be resized by other attached clients (e.g. desktop
	// ldq-term-viewer) without updating s.cols/s.rows here, so never suppress client resize
	// claims against a forceResizableBackend.
	_, external := s.backend.(forceResizableBackend)
	if !external && s.cols == cols && s.rows == rows {
		s.mu.Unlock()
		return nil
	}
	s.cols = cols
	s.rows = rows
	s.lastActiveMs = time.Now().UnixMilli()
	backend := s.backend
	s.mu.Unlock()
	if fr, ok := backend.(forceResizableBackend); ok {
		return fr.ForceResize(cols, rows)
	}
	return backend.Resize(cols, rows)
}

func (s *TerminalSession) ForceResize(cols, rows uint16) error {
	cols, rows = clampTerminalSize(cols, rows)
	s.mu.Lock()
	if s.state != "running" || s.backend == nil {
		s.mu.Unlock()
		return nil
	}
	s.cols = cols
	s.rows = rows
	s.lastActiveMs = time.Now().UnixMilli()
	backend := s.backend
	s.mu.Unlock()
	if fr, ok := backend.(forceResizableBackend); ok {
		return fr.ForceResize(cols, rows)
	}
	return backend.Resize(cols, rows)
}

func (s *TerminalSession) Terminate() {
	s.mu.Lock()
	s.killed = true
	backend := s.backend
	s.mu.Unlock()

	if backend != nil {
		_ = backend.Kill()
	}
	select {
	case <-s.doneCh:
	case <-time.After(3 * time.Second):
	}
	if backend != nil {
		_ = backend.Close()
	}
}

func (s *TerminalSession) DetachBackend() {
	s.mu.Lock()
	backend := s.backend
	s.mu.Unlock()
	if db, ok := backend.(detachableTerminalBackend); ok {
		_ = db.Detach()
	} else {
		s.Terminate()
		return
	}
	select {
	case <-s.doneCh:
	case <-time.After(2 * time.Second):
	}
}

func (s *TerminalSession) readLoop() {
	defer close(s.doneCh)
	_, isExternal := s.backend.(renamableTerminalBackend)
	buf := make([]byte, 16*1024)
	for {
		n, err := s.backend.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			nowMs := time.Now().UnixMilli()

			s.mu.Lock()
			seqEnd := s.ring.Write(chunk)
			s.modes.Feed(chunk)
			s.lastActiveMs = nowMs
			var newTitle string
			if !isExternal {
				if t, ok := s.osc.Feed(chunk); ok {
					s.autoTitle = t
					if !s.customTitle && t != s.title {
						s.title = t
						newTitle = t
					}
				}
			}
			subs := make([]*termSubscriber, 0, len(s.subs))
			for _, sub := range s.subs {
				subs = append(subs, sub)
			}
			s.mu.Unlock()

			for _, sub := range subs {
				if !sub.trySend(termOutMsg{msgType: termMsgData, seqEnd: seqEnd, data: chunk}) {
					// Subscriber fell far behind: detach it so ConPTY readLoop never stalls.
					log.Printf("[terminal] ⚠️ 订阅者输出积压已踢出: id=%s sub=%d seq=%d chanCap=%d", s.id, sub.id, seqEnd, cap(sub.ch))
					s.detachSubscriber(sub)
				} else if newTitle != "" {
					sub.trySend(termOutMsg{msgType: termMsgTitle, title: newTitle})
				}
			}
			if newTitle != "" && s.hub != nil {
				s.hub.notifyChange()
			}
		}
		if err != nil {
			break
		}
	}

	if db, ok := s.backend.(detachableTerminalBackend); ok && db.IsDetached() {
		return
	}
	if eb, ok := s.backend.(exitReportedTerminalBackend); ok && !eb.SawExit() {
		// External daemon pipe/socket ended without MsgExit (e.g. slow subscriber detach).
		// Never fabricate exitCode=0: close subscriber streams so clients reconnect, and let
		// the hub immediately re-discover and re-attach if the daemon is still running.
		s.mu.Lock()
		backend := s.backend
		killed := s.killed
		subs := make([]*termSubscriber, 0, len(s.subs))
		for _, sub := range s.subs {
			subs = append(subs, sub)
		}
		s.subs = make(map[uint64]*termSubscriber)
		s.mu.Unlock()

		if backend != nil {
			_ = backend.Close()
		}
		for _, sub := range subs {
			if sub.closed.CompareAndSwap(false, true) {
				close(sub.ch)
			}
		}
		if s.hub != nil {
			removed := false
			s.hub.mu.Lock()
			if cur, exists := s.hub.sessions[s.id]; exists && cur == s {
				delete(s.hub.sessions, s.id)
				removed = true
			}
			s.hub.mu.Unlock()
			if removed {
				s.hub.notifyChange()
			}
			if !killed {
				go s.hub.SyncExternalSessions()
			}
		}
		return
	}

	exitCode := 0
	if s.backend != nil {
		exitCode = s.backend.Wait()
		_ = s.backend.Close()
	}

	s.mu.Lock()
	s.state = "exited"
	s.exitCode = exitCode
	s.exitedAt = time.Now()
	s.lastActiveMs = s.exitedAt.UnixMilli()
	killed := s.killed
	subs := make([]*termSubscriber, 0, len(s.subs))
	for _, sub := range s.subs {
		subs = append(subs, sub)
	}
	s.subs = make(map[uint64]*termSubscriber)
	s.mu.Unlock()

	for _, sub := range subs {
		sub.trySend(termOutMsg{msgType: termMsgExit, exitCode: exitCode})
		if sub.closed.CompareAndSwap(false, true) {
			close(sub.ch)
		}
	}

	if s.hub != nil {
		if killed {
			s.hub.removeSession(s.id)
		} else {
			s.hub.scheduleExitedCleanup(s.id, exitCode)
		}
	}
}

func (s *TerminalSession) attachSubscriber(sinceSeq uint64) (sub *termSubscriber, info TerminalSessionInfo, snapPrefix []byte, replay []byte, replayBase, endSeq uint64, exited bool, exitCode int) {
	s.mu.Lock()
	backend := s.backend
	needSnap := s.state == "running" && ((sinceSeq == 0 && s.ring.length > 0) || sinceSeq < s.ring.baseSeq)
	ringSeqBefore := s.ring.endSeq
	s.mu.Unlock()

	var authSnap []byte
	if needSnap {
		if sb, ok := backend.(snapshottableTerminalBackend); ok {
			if data, okSnap := sb.Snapshot(); okSnap && len(data) > 0 {
				authSnap = data
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	exited = s.state != "running"
	exitCode = s.exitCode
	if len(authSnap) > 0 && !exited {
		snapPrefix = authSnap
		replay, _, endSeq = s.ring.SnapshotFrom(ringSeqBefore)
		replayBase = ringSeqBefore
	} else {
		replay, replayBase, endSeq = s.ring.SnapshotFrom(sinceSeq)
		if sinceSeq < s.ring.baseSeq {
			snapPrefix = s.modes.RestorePrefix()
		}
	}
	if !exited {
		s.subSeq++
		sub = &termSubscriber{
			id: s.subSeq,
			ch: make(chan termOutMsg, termSubscriberChanCap),
		}
		s.subs[sub.id] = sub
	}
	info = s.infoLocked()
	return sub, info, snapPrefix, replay, replayBase, endSeq, exited, exitCode
}

func (s *TerminalSession) detachSubscriber(sub *termSubscriber) {
	if sub == nil {
		return
	}
	s.mu.Lock()
	delete(s.subs, sub.id)
	exited := s.state != "running"
	remaining := len(s.subs)
	s.mu.Unlock()

	if sub.closed.CompareAndSwap(false, true) {
		close(sub.ch)
		if p := sub.onDetach.Swap(nil); p != nil {
			(*p)()
		}
	}
	if exited && remaining == 0 && s.hub != nil {
		s.hub.removeSession(s.id)
	}
}

type TerminalHub struct {
	mu                sync.Mutex
	syncMu            sync.Mutex
	sessions          map[string]*TerminalSession
	closed            bool
	useExternalDaemon bool
	defaultLoginUser  string
	spawnFn           func(spec terminalSpawnSpec) (terminalProcessBackend, error)
	shellsFn          func() []TerminalShellOption
	onChange          func()
}

func NewTerminalHub() *TerminalHub {
	return &TerminalHub{
		sessions:          make(map[string]*TerminalSession),
		useExternalDaemon: true,
		spawnFn:           spawnPlatformTerminalBackend,
		shellsFn:          discoverPlatformShells,
	}
}

func (h *TerminalHub) SetDefaultLoginUser(username string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.defaultLoginUser = strings.TrimSpace(username)
	h.mu.Unlock()
}

// SyncExternalSessions discovers surviving or locally-created ldq-term-host.exe sessions
// over Named Pipes and attaches them without interrupting running shells.
func (h *TerminalHub) SyncExternalSessions() {
	if h == nil || !h.useExternalDaemon {
		return
	}
	h.syncMu.Lock()
	defer h.syncMu.Unlock()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()

	ids := discoverExternalTermHostIDs()
	if len(ids) == 0 {
		return
	}
	added := 0
	for _, id := range ids {
		h.mu.Lock()
		_, exists := h.sessions[id]
		isClosed := h.closed
		h.mu.Unlock()
		if exists || isClosed {
			continue
		}
		backend, meta, err := attachExternalTermHost(id)
		if err != nil {
			continue
		}
		if meta.State != "running" {
			_ = backend.Close()
			continue
		}
		defaultTitle := formatDefaultTerminalTitle(meta.ShellLabel, meta.Elevated)
		autoTitle := defaultTitle
		if !meta.CustomTitle && meta.Title != "" {
			autoTitle = meta.Title
		}
		sess := &TerminalSession{
			hub:          h,
			id:           meta.SessionID,
			title:        meta.Title,
			autoTitle:    autoTitle,
			customTitle:  meta.CustomTitle,
			shell:        meta.Shell,
			shellLabel:   meta.ShellLabel,
			elevated:     meta.Elevated,
			username:     meta.Username,
			cols:         meta.Cols,
			rows:         meta.Rows,
			createdAtMs:  meta.CreatedAtMs,
			lastActiveMs: meta.LastActiveMs,
			sortOrder:    meta.SortOrder,
			ownerFP:      meta.OwnerFP,
			ownerName:    meta.OwnerName,
			state:        meta.State,
			backend:      backend,
			ring:         newTermRingBuffer(termRingCapacityBytes),
			subs:         make(map[uint64]*termSubscriber),
			doneCh:       make(chan struct{}),
		}
		if tc, ok := backend.(titleCallbackBackend); ok {
			tc.SetTitleCallback(sess.applyRemoteTitle)
		}

		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			if db, ok := backend.(detachableTerminalBackend); ok {
				_ = db.Detach()
			} else {
				_ = backend.Close()
			}
			return
		}
		if _, dup := h.sessions[sess.id]; dup {
			h.mu.Unlock()
			if db, ok := backend.(detachableTerminalBackend); ok {
				_ = db.Detach()
			} else {
				_ = backend.Close()
			}
			continue
		}
		h.sessions[sess.id] = sess
		h.mu.Unlock()

		go sess.readLoop()
		added++
	}
	if added > 0 {
		h.notifyChange()
	}
}

func (h *TerminalHub) SetOnChange(fn func()) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.onChange = fn
	h.mu.Unlock()
}

func (h *TerminalHub) notifyChange() {
	if h == nil {
		return
	}
	h.mu.Lock()
	fn := h.onChange
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (h *TerminalHub) AvailableShells() []TerminalShellOption {
	if h == nil || h.shellsFn == nil {
		return nil
	}
	return h.shellsFn()
}

func (h *TerminalHub) ListSessions() []TerminalSessionInfo {
	if h == nil {
		return nil
	}
	h.SyncExternalSessions()
	h.mu.Lock()
	list := make([]*TerminalSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		list = append(list, s)
	}
	h.mu.Unlock()

	out := make([]TerminalSessionInfo, 0, len(list))
	for _, s := range list {
		out = append(out, s.Info())
	}
	sort.Slice(out, func(i, j int) bool {
		oi, oj := out[i].SortOrder, out[j].SortOrder
		if oi > 0 && oj > 0 && oi != oj {
			return oi < oj
		}
		if oi > 0 && oj <= 0 {
			return true
		}
		if oi <= 0 && oj > 0 {
			return false
		}
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs < out[j].CreatedAtMs
		}
		return out[i].SessionID < out[j].SessionID
	})
	return out
}

func (h *TerminalHub) ReorderSessions(sessionIDs []string) []TerminalSessionInfo {
	if h == nil {
		return nil
	}
	h.SyncExternalSessions()
	current := h.ListSessions()
	if len(current) == 0 {
		return nil
	}
	h.mu.Lock()
	byID := make(map[string]*TerminalSession, len(h.sessions))
	for id, s := range h.sessions {
		byID[id] = s
	}
	h.mu.Unlock()

	ordered := make([]*TerminalSession, 0, len(current))
	seen := make(map[string]struct{}, len(current))
	for _, rawID := range sessionIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		if s := byID[id]; s != nil {
			seen[id] = struct{}{}
			ordered = append(ordered, s)
		}
	}
	for _, info := range current {
		if _, dup := seen[info.SessionID]; dup {
			continue
		}
		if s := byID[info.SessionID]; s != nil {
			seen[info.SessionID] = struct{}{}
			ordered = append(ordered, s)
		}
	}

	changed := false
	for idx, s := range ordered {
		if s.SetSortOrder(int64(idx + 1)) {
			changed = true
		}
	}
	if changed {
		h.notifyChange()
	}
	return h.ListSessions()
}

func (h *TerminalHub) getSession(id string) *TerminalSession {
	if h == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	key := strings.TrimSpace(id)
	h.mu.Lock()
	sess := h.sessions[key]
	h.mu.Unlock()
	if sess != nil {
		return sess
	}
	h.SyncExternalSessions()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions[key]
}

func (h *TerminalHub) removeSession(id string) {
	if h == nil || strings.TrimSpace(id) == "" {
		return
	}
	h.mu.Lock()
	_, existed := h.sessions[id]
	delete(h.sessions, id)
	h.mu.Unlock()
	if existed {
		h.notifyChange()
	}
}

func (h *TerminalHub) scheduleExitedCleanup(id string, exitCode int) {
	delay := 15 * time.Second
	if exitCode != 0 {
		delay = 3 * time.Minute
	}
	time.AfterFunc(delay, func() {
		sess := h.getSession(id)
		if sess == nil {
			return
		}
		sess.mu.Lock()
		canDrop := sess.state != "running" && len(sess.subs) == 0
		sess.mu.Unlock()
		if canDrop {
			h.removeSession(id)
		}
	})
	h.notifyChange()
}

func (h *TerminalHub) KillSession(sessionID string) bool {
	if h == nil {
		return false
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return false
	}
	if id == "*" {
		h.SyncExternalSessions()
		h.mu.Lock()
		targets := make([]*TerminalSession, 0, len(h.sessions))
		for _, s := range h.sessions {
			targets = append(targets, s)
		}
		h.sessions = make(map[string]*TerminalSession)
		h.mu.Unlock()
		for _, s := range targets {
			s.Terminate()
		}
		if len(targets) > 0 {
			h.notifyChange()
		}
		return len(targets) > 0
	}

	h.mu.Lock()
	sess := h.sessions[id]
	if sess != nil {
		delete(h.sessions, id)
	}
	h.mu.Unlock()
	if sess == nil {
		return false
	}
	sess.Terminate()
	h.notifyChange()
	return true
}

func (h *TerminalHub) KillSessionsByOwner(ownerFP string) int {
	if h == nil {
		return 0
	}
	norm := normalizeShortStatusFP(ownerFP)
	if norm == "" {
		return 0
	}
	h.mu.Lock()
	var targets []*TerminalSession
	for id, s := range h.sessions {
		s.mu.Lock()
		match := s.ownerFP == norm
		s.mu.Unlock()
		if match {
			targets = append(targets, s)
			delete(h.sessions, id)
		}
	}
	h.mu.Unlock()
	for _, s := range targets {
		s.Terminate()
	}
	if len(targets) > 0 {
		h.notifyChange()
	}
	return len(targets)
}

func (h *TerminalHub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	targets := make([]*TerminalSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		targets = append(targets, s)
	}
	h.sessions = make(map[string]*TerminalSession)
	h.mu.Unlock()

	for _, s := range targets {
		// Preserve persistent ldq-term-host.exe daemons across service restarts/updates.
		s.DetachBackend()
	}
}

func (h *TerminalHub) createSession(req TerminalOpenRequest, clientFP, clientName string) (*TerminalSession, error) {
	if h == nil {
		return nil, &terminalSpawnError{Code: TerminalErrCodeUnsupportedOS, Message: terminalUnsupportedOSMsg}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: "终端服务已关闭"}
	}
	defaultLoginUser := h.defaultLoginUser
	runningCount := 0
	for _, s := range h.sessions {
		s.mu.Lock()
		if s.state == "running" {
			runningCount++
		}
		s.mu.Unlock()
	}
	h.mu.Unlock()
	if runningCount >= termMaxSessions {
		return nil, &terminalSpawnError{
			Code:    TerminalErrCodeLimitReached,
			Message: fmt.Sprintf("同时运行的终端数量已达上限 (%d)", termMaxSessions),
		}
	}

	cols, rows := clampTerminalSize(req.Cols, req.Rows)
	elevated := true
	if req.Elevated != nil {
		elevated = *req.Elevated
	}
	sessID := newTerminalSessionID()
	ownerName := SanitizeDeviceName(req.ClientName)
	if ownerName == "" {
		ownerName = SanitizeDeviceName(clientName)
	}
	spec := terminalSpawnSpec{
		SessionID:        sessID,
		Title:            sanitizeTerminalTitle(req.Title),
		Shell:            strings.TrimSpace(req.Shell),
		Cols:             cols,
		Rows:             rows,
		Elevated:         elevated,
		Username:         strings.TrimSpace(req.Username),
		DefaultLoginUser: defaultLoginUser,
		Password:         req.Password,
		Domain:           strings.TrimSpace(req.Domain),
		ForceLogon:       req.ForceLogon,
	}
	var (
		backend terminalProcessBackend
		err     error
	)
	usedExternal := false
	if h.useExternalDaemon {
		var meta termhostproto.SessionMeta
		backend, meta, usedExternal, err = trySpawnTermHostBackend(spec, clientFP, ownerName)
		if err != nil {
			return nil, err
		}
		if usedExternal && meta.SessionID != "" {
			sessID = meta.SessionID
		}
	}
	if !usedExternal {
		backend, err = h.spawnFn(spec)
		if err != nil {
			return nil, err
		}
	}

	nowMs := time.Now().UnixMilli()
	defaultTitle := formatDefaultTerminalTitle(backend.ShellLabel(), backend.ResolvedElevated())
	title := sanitizeTerminalTitle(req.Title)
	customTitle := title != ""
	if title == "" {
		title = defaultTitle
	}
	sess := &TerminalSession{
		hub:          h,
		id:           sessID,
		title:        title,
		autoTitle:    defaultTitle,
		customTitle:  customTitle,
		shell:        backend.ShellID(),
		shellLabel:   backend.ShellLabel(),
		elevated:     backend.ResolvedElevated(),
		username:     backend.ResolvedUsername(),
		cols:         cols,
		rows:         rows,
		createdAtMs:  nowMs,
		lastActiveMs: nowMs,
		ownerFP:      normalizeShortStatusFP(clientFP),
		ownerName:    ownerName,
		state:        "running",
		backend:      backend,
		ring:         newTermRingBuffer(termRingCapacityBytes),
		subs:         make(map[uint64]*termSubscriber),
		doneCh:       make(chan struct{}),
	}
	if tc, ok := backend.(titleCallbackBackend); ok {
		tc.SetTitleCallback(sess.applyRemoteTitle)
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = backend.Kill()
		_ = backend.Close()
		return nil, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: "终端服务已关闭"}
	}
	h.sessions[sess.id] = sess
	h.mu.Unlock()

	go sess.readLoop()
	h.notifyChange()
	log.Printf("[terminal] ✅ 创建终端会话: id=%s shell=%s elevated=%v user=%s pid=%d owner=%s",
		sess.id, sess.shell, sess.elevated, sess.username, backend.PID(), sess.ownerName)
	return sess, nil
}

func (h *TerminalHub) RejectStream(rw io.ReadWriter, errorCode, errMsg string) {
	// Read the client's hello request (best-effort) before replying so client's write does not reset early.
	var req TerminalOpenRequest
	_ = readTermJSONFrame(rw, termMsgHello, &req)
	_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
		OK:        false,
		HostOS:    runtime.GOOS,
		ErrorCode: errorCode,
		Error:     errMsg,
	})
}

func (h *TerminalHub) HandleStream(rw io.ReadWriter, clientFP, clientName string) {
	var req TerminalOpenRequest
	if err := readTermJSONFrame(rw, termMsgHello, &req); err != nil {
		return
	}

	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" && runtime.GOOS != "linux" && h.spawnFn == nil {
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:        false,
			HostOS:    runtime.GOOS,
			ErrorCode: TerminalErrCodeUnsupportedOS,
			Error:     terminalUnsupportedOSMsg,
		})
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "list"
	}

	switch action {
	case "list":
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:              true,
			HostOS:          runtime.GOOS,
			Sessions:        h.ListSessions(),
			AvailableShells: h.AvailableShells(),
		})
		return

	case "kill":
		ok := h.KillSession(req.SessionID)
		resp := TerminalOpenResponse{
			OK:       ok,
			HostOS:   runtime.GOOS,
			Sessions: h.ListSessions(),
		}
		if !ok {
			resp.ErrorCode = TerminalErrCodeNotFound
			resp.Error = "终端会话不存在或已结束"
		}
		_ = writeTermJSONFrame(rw, termMsgHelloResp, resp)
		return

	case "rename":
		sess := h.getSession(req.SessionID)
		if sess == nil {
			_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
				OK:        false,
				HostOS:    runtime.GOOS,
				ErrorCode: TerminalErrCodeNotFound,
				Error:     "终端会话不存在或已结束",
			})
			return
		}
		info, changed := sess.SetCustomTitle(req.Title)
		if changed {
			h.notifyChange()
		}
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:      true,
			HostOS:  runtime.GOOS,
			Session: &info,
		})
		return

	case "reorder":
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:       true,
			HostOS:   runtime.GOOS,
			Sessions: h.ReorderSessions(req.SessionIDs),
		})
		return

	case "create":
		sess, err := h.createSession(req, clientFP, clientName)
		if err != nil {
			resp := TerminalOpenResponse{
				OK:              false,
				HostOS:          runtime.GOOS,
				ErrorCode:       TerminalErrCodeSpawnFailed,
				Error:           err.Error(),
				AvailableShells: h.AvailableShells(),
			}
			var se *terminalSpawnError
			if errors.As(err, &se) {
				resp.ErrorCode = se.Code
				resp.Error = se.Message
				resp.NeedsLogon = se.NeedsLogon
				resp.DefaultUser = se.DefaultUser
			}
			_ = writeTermJSONFrame(rw, termMsgHelloResp, resp)
			return
		}
		h.serveAttachedSession(rw, sess, req)
		return

	case "attach":
		sess := h.getSession(req.SessionID)
		if sess == nil {
			_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
				OK:              false,
				HostOS:          runtime.GOOS,
				ErrorCode:       TerminalErrCodeNotFound,
				Error:           "终端会话不存在或已结束",
				Sessions:        h.ListSessions(),
				AvailableShells: h.AvailableShells(),
			})
			return
		}
		h.serveAttachedSession(rw, sess, req)
		return

	case "stage_paste":
		h.serveStagePaste(rw, req)
		return

	default:
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:        false,
			HostOS:    runtime.GOOS,
			ErrorCode: "invalid_action",
			Error:     "不支持的终端操作: " + action,
		})
	}
}

func (h *TerminalHub) serveAttachedSession(rw io.ReadWriter, sess *TerminalSession, req TerminalOpenRequest) {
	sub, info, snapPrefix, replay, replayBase, endSeq, exited, exitCode := sess.attachSubscriber(req.LastSeq)
	var (
		writeMu   sync.Mutex
		closeOnce sync.Once
	)
	closeStream := func(resetWrite bool) {
		closeOnce.Do(func() {
			if st, ok := rw.(*quic.Stream); ok {
				if resetWrite {
					st.CancelWrite(0)
				}
				st.CancelRead(0)
				_ = st.Close()
				return
			}
			if c, ok := rw.(io.Closer); ok {
				_ = c.Close()
			}
		})
	}
	if sub != nil {
		// Register before HelloResp/replay so slow-subscriber eviction can immediately
		// unblock any stalled Write or ReadFrame call at any point after attach.
		sub.setOnDetach(func() {
			closeStream(true)
		})
		defer func() {
			sess.detachSubscriber(sub)
			h.notifyChange()
		}()
		h.notifyChange()
	}

	if err := writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
		OK:              true,
		HostOS:          runtime.GOOS,
		Session:         &info,
		AvailableShells: h.AvailableShells(),
		ReplayBaseSeq:   replayBase,
		CurrentSeq:      endSeq,
	}); err != nil {
		return
	}

	writeFrameLocked := func(msgType byte, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeTermFrame(rw, msgType, payload)
	}
	writeReplayLocked := func() error {
		// Snapshot/mode-restore prefix bytes are synthetic and must NOT advance the ring sequence cursor.
		for offset := 0; offset < len(snapPrefix); offset += termReplayChunkBytes {
			end := offset + termReplayChunkBytes
			if end > len(snapPrefix) {
				end = len(snapPrefix)
			}
			chunk := snapPrefix[offset:end]
			pkt := make([]byte, 8+len(chunk))
			binary.BigEndian.PutUint64(pkt[:8], replayBase)
			copy(pkt[8:], chunk)
			if err := writeFrameLocked(termMsgData, pkt); err != nil {
				return err
			}
		}
		sentOffset := replayBase
		for offset := 0; offset < len(replay); offset += termReplayChunkBytes {
			end := offset + termReplayChunkBytes
			if end > len(replay) {
				end = len(replay)
			}
			chunk := replay[offset:end]
			sentOffset += uint64(len(chunk))
			pkt := make([]byte, 8+len(chunk))
			binary.BigEndian.PutUint64(pkt[:8], sentOffset)
			copy(pkt[8:], chunk)
			if err := writeFrameLocked(termMsgData, pkt); err != nil {
				return err
			}
		}
		return nil
	}

	if exited || sub == nil {
		if err := writeReplayLocked(); err != nil {
			return
		}
		var codeBuf [4]byte
		binary.BigEndian.PutUint32(codeBuf[:], uint32(int32(exitCode)))
		_ = writeFrameLocked(termMsgExit, codeBuf[:])
		return
	}

	// Stream replay + live output concurrently so client input/resize/kill frames are never blocked.
	go func() {
		resetWrite := true
		defer func() {
			// Always close the transport stream when the writer exits (e.g. slow-subscriber
			// detach closing sub.ch, external EOF, or write error) so readTermFrame unblocks
			// and the remote client receives EOF/reset to trigger auto-reconnect.
			closeStream(resetWrite)
		}()
		if err := writeReplayLocked(); err != nil {
			return
		}
		if req.Cols > 0 && req.Rows > 0 {
			_ = sess.ForceResize(req.Cols, req.Rows)
		}
		for msg := range sub.ch {
			switch msg.msgType {
			case termMsgData:
				if msg.seqEnd <= endSeq {
					continue
				}
				pkt := make([]byte, 8+len(msg.data))
				binary.BigEndian.PutUint64(pkt[:8], msg.seqEnd)
				copy(pkt[8:], msg.data)
				if err := writeFrameLocked(termMsgData, pkt); err != nil {
					return
				}
				endSeq = msg.seqEnd
			case termMsgTitle:
				if err := writeFrameLocked(termMsgTitle, []byte(msg.title)); err != nil {
					return
				}
			case termMsgExit:
				var codeBuf [4]byte
				binary.BigEndian.PutUint32(codeBuf[:], uint32(int32(msg.exitCode)))
				if err := writeFrameLocked(termMsgExit, codeBuf[:]); err == nil {
					resetWrite = false
				}
				return
			}
		}
	}()

	// Read client frames until stream EOF (detach) or explicit kill.
	for {
		msgType, payload, err := readTermFrame(rw)
		if err != nil {
			return
		}
		switch msgType {
		case termMsgData:
			if len(payload) > 0 {
				if err := sess.WriteInput(payload); err != nil {
					return
				}
			}
		case termMsgResize:
			if len(payload) >= 4 {
				cols := binary.BigEndian.Uint16(payload[0:2])
				rows := binary.BigEndian.Uint16(payload[2:4])
				_ = sess.Resize(cols, rows)
			}
		case termMsgPing:
			_ = writeFrameLocked(termMsgPong, payload)
		case termMsgKill:
			h.KillSession(sess.id)
			return
		}
	}
}

func (h *TerminalHub) serveStagePaste(rw io.ReadWriter, req TerminalOpenRequest) {
	ext := termhostproto.SanitizePasteExt(req.PasteExt, req.PasteKind)
	shaHex := termhostproto.NormalizePasteSHA256(req.PasteSHA256)
	if req.PasteSize <= 0 || req.PasteSize > termhostproto.StagePasteMaxBytes {
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:        false,
			HostOS:    runtime.GOOS,
			ErrorCode: "paste_too_large",
			Error:     fmt.Sprintf("粘贴文件大小超出限制（最大 %d MB）", termhostproto.StagePasteMaxBytes/(1024*1024)),
		})
		return
	}

	// Prefer delegating to the session's ldq-term-host daemon so the staged file lives inside
	// the exact target user's %TEMP% / /tmp/ldq-paste-<uid> with matching ownership and ACLs.
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		if dConn, err := dialTermHostConn(sid, 2*time.Second); err == nil {
			delegated, handled := forwardStagePasteToDaemon(rw, dConn, ext, req.PasteKind, shaHex, req.PasteSize)
			_ = dConn.Close()
			if delegated || handled {
				return
			}
		}
	}

	// Fallback: stage directly in ldq-remote-service (e.g. in-process session or legacy daemon).
	dir := termhostproto.ResolvePasteDir(runtime.GOOS, -1)
	if err := termhostproto.EnsurePasteDir(dir, -1, -1); err != nil {
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:        false,
			HostOS:    runtime.GOOS,
			ErrorCode: "stage_failed",
			Error:     "创建临时目录失败: " + err.Error(),
		})
		return
	}
	if existing := termhostproto.FindExistingStagedPaste(dir, ext, shaHex, req.PasteSize); existing != "" {
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:            true,
			HostOS:        runtime.GOOS,
			StagedPath:    existing,
			AlreadyExists: true,
		})
		return
	}
	if err := writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
		OK:            true,
		HostOS:        runtime.GOOS,
		PasteNeedData: true,
	}); err != nil {
		return
	}
	reader := termhostproto.NewDataFrameReader(rw, termMsgData, req.PasteSize)
	stagedPath, _, err := termhostproto.StagePasteFromReader(dir, ext, req.PasteKind, shaHex, req.PasteSize, -1, -1, reader)
	if err != nil {
		_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
			OK:        false,
			HostOS:    runtime.GOOS,
			ErrorCode: "stage_failed",
			Error:     err.Error(),
		})
		return
	}
	_ = writeTermJSONFrame(rw, termMsgHelloResp, TerminalOpenResponse{
		OK:         true,
		HostOS:     runtime.GOOS,
		StagedPath: stagedPath,
	})
}

// forwardStagePasteToDaemon proxies a stage_paste handshake and data frames to ldq-term-host.
// Returns (false, false) only when the daemon closed before answering (legacy daemon) so caller
// can cleanly fall back to local staging.
func forwardStagePasteToDaemon(clientRW io.ReadWriter, daemonRW io.ReadWriter, ext, kind, shaHex string, size int64) (bool, bool) {
	if err := termhostproto.WriteJSONFrame(daemonRW, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action:      "stage_paste",
		PasteExt:    ext,
		PasteKind:   kind,
		PasteSize:   size,
		PasteSHA256: shaHex,
	}); err != nil {
		return false, false
	}
	var dResp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(daemonRW, termhostproto.MsgHelloResp, &dResp); err != nil {
		return false, false
	}
	if !dResp.OK {
		_ = writeTermJSONFrame(clientRW, termMsgHelloResp, TerminalOpenResponse{
			OK:        false,
			HostOS:    runtime.GOOS,
			ErrorCode: "stage_failed",
			Error:     dResp.Error,
		})
		return true, true
	}
	if !dResp.PasteNeedData && dResp.StagedPath != "" {
		_ = writeTermJSONFrame(clientRW, termMsgHelloResp, TerminalOpenResponse{
			OK:            true,
			HostOS:        runtime.GOOS,
			StagedPath:    dResp.StagedPath,
			AlreadyExists: dResp.AlreadyExists,
		})
		return true, true
	}
	if err := writeTermJSONFrame(clientRW, termMsgHelloResp, TerminalOpenResponse{
		OK:            true,
		HostOS:        runtime.GOOS,
		PasteNeedData: true,
	}); err != nil {
		return true, true
	}
	var remaining int64 = size
	for remaining > 0 {
		mt, payload, err := readTermFrame(clientRW)
		if err != nil {
			return true, true
		}
		if mt != termMsgData || len(payload) == 0 {
			_ = writeTermJSONFrame(clientRW, termMsgHelloResp, TerminalOpenResponse{
				OK:        false,
				HostOS:    runtime.GOOS,
				ErrorCode: "stage_failed",
				Error:     "粘贴数据流中断",
			})
			return true, true
		}
		if int64(len(payload)) > remaining {
			payload = payload[:remaining]
		}
		if err := termhostproto.WriteFrame(daemonRW, termhostproto.MsgData, payload); err != nil {
			_ = writeTermJSONFrame(clientRW, termMsgHelloResp, TerminalOpenResponse{
				OK:        false,
				HostOS:    runtime.GOOS,
				ErrorCode: "stage_failed",
				Error:     "写入终端宿主进程失败: " + err.Error(),
			})
			return true, true
		}
		remaining -= int64(len(payload))
	}
	var finalResp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(daemonRW, termhostproto.MsgHelloResp, &finalResp); err != nil {
		_ = writeTermJSONFrame(clientRW, termMsgHelloResp, TerminalOpenResponse{
			OK:        false,
			HostOS:    runtime.GOOS,
			ErrorCode: "stage_failed",
			Error:     "读取终端宿主响应失败: " + err.Error(),
		})
		return true, true
	}
	_ = writeTermJSONFrame(clientRW, termMsgHelloResp, TerminalOpenResponse{
		OK:            finalResp.OK,
		HostOS:        runtime.GOOS,
		Error:         finalResp.Error,
		StagedPath:    finalResp.StagedPath,
		AlreadyExists: finalResp.AlreadyExists,
	})
	return true, true
}
