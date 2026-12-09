package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// PortForwardDirection identifies whether traffic originates on the controller ("forward")
// or on the remote host ("reverse").
type PortForwardDirection string

const (
	PortForwardForward PortForwardDirection = "forward"
	PortForwardReverse PortForwardDirection = "reverse"

	maxForwardHeaderBytes = 4096
)

var reservedHostForwardPorts = map[int]string{
	3389:  "RDP 服务端口",
	34880: "LDQ 隧道服务端口",
	34881: "LDQ 局域网发现端口",
	34890: "LDQ 视频串流端口",
}

// PortForwardRule configures a single TCP port forwarding mapping for a remote session.
type PortForwardRule struct {
	ID         string               `json:"id"`
	Name       string               `json:"name,omitempty"`
	Direction  PortForwardDirection `json:"direction"`            // "forward" | "reverse"
	Enabled    bool                 `json:"enabled"`
	LocalPort  int                  `json:"localPort"`            // Controller port (listen for forward, target for reverse)
	RemotePort int                  `json:"remotePort"`           // Host port (target for forward, listen for reverse)
	RemoteHost string               `json:"remoteHost,omitempty"` // Forward target host on host side (default 127.0.0.1)
	LocalHost  string               `json:"localHost,omitempty"`  // Reverse target host on controller side (default 127.0.0.1)
}

// PortForwardRuleStatus reports the live runtime state of one TCP port forwarding rule.
type PortForwardRuleStatus struct {
	RuleID      string               `json:"ruleId"`
	Direction   PortForwardDirection `json:"direction"`
	Enabled     bool                 `json:"enabled"`
	Active      bool                 `json:"active"`
	LocalPort   int                  `json:"localPort"`
	RemotePort  int                  `json:"remotePort"`
	ActiveConns int                  `json:"activeConns"`
	BytesTx     uint64               `json:"bytesTx"`
	BytesRx     uint64               `json:"bytesRx"`
	Error       string               `json:"error,omitempty"`
}

type fwdReverseSyncMsg struct {
	Rules []PortForwardRule `json:"rules"`
}

type fwdReverseStatusMsg struct {
	Statuses []PortForwardRuleStatus `json:"statuses"`
}

type fwdOpenHeader struct {
	Direction  PortForwardDirection `json:"dir"`
	RuleID     string               `json:"ruleId,omitempty"`
	TargetHost string               `json:"targetHost,omitempty"`
	TargetPort int                  `json:"targetPort"`
}

func newPortForwardRuleID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "pf-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("pf-%d", time.Now().UnixNano())
}

func normalizePortForwardDirection(dir PortForwardDirection) PortForwardDirection {
	if strings.EqualFold(strings.TrimSpace(string(dir)), string(PortForwardReverse)) {
		return PortForwardReverse
	}
	return PortForwardForward
}

func normalizeForwardTargetHost(raw string) string {
	clean := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]"))
	if clean == "" {
		return "127.0.0.1"
	}
	return clean
}

// NormalizePortForwardRules sanitizes IDs, directions, target hosts, and deduplicates rule IDs.
func NormalizePortForwardRules(rules []PortForwardRule) []PortForwardRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]PortForwardRule, 0, len(rules))
	seenIDs := make(map[string]bool, len(rules))
	for _, r := range rules {
		id := strings.TrimSpace(r.ID)
		if id == "" || seenIDs[id] {
			id = newPortForwardRuleID()
			for seenIDs[id] {
				id = newPortForwardRuleID()
			}
		}
		seenIDs[id] = true
		out = append(out, PortForwardRule{
			ID:         id,
			Name:       strings.TrimSpace(r.Name),
			Direction:  normalizePortForwardDirection(r.Direction),
			Enabled:    r.Enabled,
			LocalPort:  r.LocalPort,
			RemotePort: r.RemotePort,
			RemoteHost: normalizeForwardTargetHost(r.RemoteHost),
			LocalHost:  normalizeForwardTargetHost(r.LocalHost),
		})
	}
	return out
}

// ValidatePortForwardRules verifies port ranges, port uniqueness across active listeners,
// and prevents reverse bindings from colliding with reserved host service ports.
func ValidatePortForwardRules(rules []PortForwardRule) error {
	norm := NormalizePortForwardRules(rules)
	usedForwardLocal := make(map[int]string)
	usedReverseRemote := make(map[int]string)
	for _, r := range norm {
		if r.LocalPort < 1 || r.LocalPort > 65535 {
			return fmt.Errorf("本机端口 %d 无效（需在 1..65535 之间）", r.LocalPort)
		}
		if r.RemotePort < 1 || r.RemotePort > 65535 {
			return fmt.Errorf("被控端端口 %d 无效（需在 1..65535 之间）", r.RemotePort)
		}
		if r.Direction == PortForwardReverse {
			if desc, reserved := reservedHostForwardPorts[r.RemotePort]; reserved {
				return fmt.Errorf("被控端端口 %d 为 %s，不能用于反向监听映射", r.RemotePort, desc)
			}
			if r.Enabled {
				if prev, dup := usedReverseRemote[r.RemotePort]; dup {
					return fmt.Errorf("启用的反向规则存在重复的被控端监听端口 %d（%s）", r.RemotePort, prev)
				}
				usedReverseRemote[r.RemotePort] = r.ID
			}
		} else if r.Enabled {
			if prev, dup := usedForwardLocal[r.LocalPort]; dup {
				return fmt.Errorf("启用的正向规则存在重复的本机监听端口 %d（%s）", r.LocalPort, prev)
			}
			usedForwardLocal[r.LocalPort] = r.ID
		}
	}
	return nil
}

func isHostReservedReversePort(port int) (string, bool) {
	desc, ok := reservedHostForwardPorts[port]
	return desc, ok
}

const forwardOpenAckTimeout = 8 * time.Second

func writeForwardOpenStream(st *quic.Stream, hdr fwdOpenHeader) error {
	raw, err := json.Marshal(hdr)
	if err != nil {
		return err
	}
	if len(raw) > maxForwardHeaderBytes {
		return fmt.Errorf("forward header too large (%d bytes)", len(raw))
	}
	buf := make([]byte, 3+len(raw))
	buf[0] = streamTypeForwardTCP
	binary.BigEndian.PutUint16(buf[1:3], uint16(len(raw)))
	copy(buf[3:], raw)
	if err := writeAll(st, buf); err != nil {
		return err
	}
	_ = st.SetReadDeadline(time.Now().Add(forwardOpenAckTimeout))
	defer func() { _ = st.SetReadDeadline(time.Time{}) }()
	var ack [2]byte
	if _, err := io.ReadFull(st, ack[:]); err != nil {
		return err
	}
	if ack[0] == 1 {
		return nil
	}
	errLen := int(ack[1])
	if errLen <= 0 {
		return errors.New("目标连接失败")
	}
	msg := make([]byte, errLen)
	if _, err := io.ReadFull(st, msg); err != nil {
		return errors.New("目标连接失败")
	}
	return errors.New(string(msg))
}

func readForwardOpenHeader(st *quic.Stream) (fwdOpenHeader, error) {
	var lenBuf [2]byte
	if _, err := io.ReadFull(st, lenBuf[:]); err != nil {
		return fwdOpenHeader{}, err
	}
	n := int(binary.BigEndian.Uint16(lenBuf[:]))
	if n <= 0 || n > maxForwardHeaderBytes {
		return fwdOpenHeader{}, fmt.Errorf("invalid forward header size: %d", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(st, payload); err != nil {
		return fwdOpenHeader{}, err
	}
	var hdr fwdOpenHeader
	if err := json.Unmarshal(payload, &hdr); err != nil {
		return fwdOpenHeader{}, err
	}
	return hdr, nil
}

func writeForwardOpenAck(st *quic.Stream, err error) error {
	if err == nil {
		return writeAll(st, []byte{1, 0})
	}
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	buf := make([]byte, 2+len(msg))
	buf[0] = 0
	buf[1] = byte(len(msg))
	copy(buf[2:], msg)
	return writeAll(st, buf)
}

// listenForwardLoopback binds 127.0.0.1:port (required) and best-effort [::1]:port so local
// tools resolving "localhost" to IPv6 loopback work alongside explicit 127.0.0.1 callers.
func listenForwardLoopback(port int) (net.Listener, net.Listener, error) {
	addr4 := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ln4, err4 := net.Listen("tcp4", addr4)
	if err4 != nil {
		return nil, nil, err4
	}
	addr6 := net.JoinHostPort("::1", strconv.Itoa(port))
	ln6, _ := net.Listen("tcp6", addr6)
	return ln4, ln6, nil
}

// dialForwardTarget connects to targetHost:port and falls back to [::1]:port when loopback
// services only listen on IPv6.
func dialForwardTarget(targetHost string, port int, timeout time.Duration) (net.Conn, string, error) {
	normHost := normalizeForwardTargetHost(targetHost)
	primaryAddr := net.JoinHostPort(normHost, strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", primaryAddr, timeout)
	if err == nil {
		return conn, primaryAddr, nil
	}
	if strings.EqualFold(normHost, "127.0.0.1") || strings.EqualFold(normHost, "localhost") {
		fallbackAddr := net.JoinHostPort("::1", strconv.Itoa(port))
		fallbackTimeout := 750 * time.Millisecond
		if timeout > 0 && timeout < fallbackTimeout {
			fallbackTimeout = timeout
		}
		if conn6, err6 := net.DialTimeout("tcp", fallbackAddr, fallbackTimeout); err6 == nil {
			return conn6, fallbackAddr, nil
		}
	}
	return nil, primaryAddr, err
}

type forwardRuleRuntime struct {
	rule        PortForwardRule
	ln          net.Listener // non-nil when this side is actively listening for this rule (IPv4)
	ln6         net.Listener // optional IPv6 loopback companion listener
	activeConns atomic.Int32
	bytesTx     atomic.Uint64
	bytesRx     atomic.Uint64
	errMsg      string

	errMu       sync.Mutex
	lastDialErr string
}

func (rt *forwardRuleRuntime) setDialErr(msg string) bool {
	if rt == nil {
		return false
	}
	rt.errMu.Lock()
	changed := rt.lastDialErr != msg
	rt.lastDialErr = msg
	rt.errMu.Unlock()
	return changed
}

func (rt *forwardRuleRuntime) getDialErr() string {
	if rt == nil {
		return ""
	}
	rt.errMu.Lock()
	msg := rt.lastDialErr
	rt.errMu.Unlock()
	return msg
}

func (rt *forwardRuleRuntime) appendListeners(dst []net.Listener) []net.Listener {
	if rt == nil {
		return dst
	}
	if rt.ln != nil {
		dst = append(dst, rt.ln)
	}
	if rt.ln6 != nil {
		dst = append(dst, rt.ln6)
	}
	return dst
}

func (rt *forwardRuleRuntime) snapshot(bound bool) PortForwardRuleStatus {
	errStr := rt.errMsg
	if errStr == "" {
		errStr = rt.getDialErr()
	}
	active := bound
	if !rt.rule.Enabled {
		active = false
		errStr = ""
	}
	return PortForwardRuleStatus{
		RuleID:      rt.rule.ID,
		Direction:   rt.rule.Direction,
		Enabled:     rt.rule.Enabled,
		Active:      active,
		LocalPort:   rt.rule.LocalPort,
		RemotePort:  rt.rule.RemotePort,
		ActiveConns: int(rt.activeConns.Load()),
		BytesTx:     rt.bytesTx.Load(),
		BytesRx:     rt.bytesRx.Load(),
		Error:       errStr,
	}
}

// PortForwardHub owns controller-side local forward listeners and rule runtimes so listeners
// survive seamless QUIC route switches without dropping or failing re-binds.
type PortForwardHub struct {
	mu               sync.Mutex
	closed           bool
	rules            []PortForwardRule
	forwardListeners map[string]*forwardRuleRuntime
	reverseRuntimes  map[string]*forwardRuleRuntime
	hostRevStatus    map[string]PortForwardRuleStatus
	reverseUnsupported bool

	sess           *ClientSession
	sessCtrlMu     sync.Mutex
	sessCtrlStream *quic.Stream
	sessCancel     context.CancelFunc
	onChange       func()
}

func NewPortForwardHub(rules []PortForwardRule) *PortForwardHub {
	h := &PortForwardHub{
		forwardListeners: make(map[string]*forwardRuleRuntime),
		reverseRuntimes:  make(map[string]*forwardRuleRuntime),
		hostRevStatus:    make(map[string]PortForwardRuleStatus),
	}
	_ = h.SetRules(rules)
	return h
}

func (h *PortForwardHub) SetOnChange(fn func()) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.onChange = fn
	h.mu.Unlock()
}

func (h *PortForwardHub) notifyChange() {
	h.mu.Lock()
	fn := h.onChange
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (h *PortForwardHub) SetRules(rawRules []PortForwardRule) error {
	if h == nil {
		return nil
	}
	norm := NormalizePortForwardRules(rawRules)
	if err := ValidatePortForwardRules(norm); err != nil {
		return err
	}

	var toClose []net.Listener
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return errors.New("forward hub closed")
	}
	h.rules = norm

	desiredForward := make(map[string]PortForwardRule)
	desiredReverse := make(map[string]PortForwardRule)
	for _, r := range norm {
		if r.Direction == PortForwardReverse {
			desiredReverse[r.ID] = r
		} else {
			desiredForward[r.ID] = r
		}
	}

	// Tear down removed, disabled, or port-changed forward listeners cleanly before rebinding.
	for id, rt := range h.forwardListeners {
		next, ok := desiredForward[id]
		if !ok || !next.Enabled || next.LocalPort != rt.rule.LocalPort {
			toClose = rt.appendListeners(toClose)
			delete(h.forwardListeners, id)
		} else {
			if rt.rule.RemoteHost != next.RemoteHost || rt.rule.RemotePort != next.RemotePort {
				rt.setDialErr("")
			}
			rt.rule = next
		}
	}

	// Keep reverse runtime metrics/errors for unchanged enabled rules.
	for id, rt := range h.reverseRuntimes {
		next, ok := desiredReverse[id]
		if !ok || !next.Enabled || next.LocalPort != rt.rule.LocalPort || next.RemotePort != rt.rule.RemotePort {
			delete(h.reverseRuntimes, id)
			delete(h.hostRevStatus, id)
		} else {
			if rt.rule.LocalHost != next.LocalHost || rt.rule.LocalPort != next.LocalPort {
				rt.setDialErr("")
			}
			rt.rule = next
		}
	}
	for id, r := range desiredReverse {
		if r.Enabled {
			if _, exists := h.reverseRuntimes[id]; !exists {
				h.reverseRuntimes[id] = &forwardRuleRuntime{rule: r}
			}
		}
	}
	h.mu.Unlock()

	for _, ln := range toClose {
		_ = ln.Close()
	}

	// Start newly added / changed enabled forward listeners outside the lock, then install.
	for _, r := range norm {
		if r.Direction != PortForwardForward || !r.Enabled {
			continue
		}
		h.mu.Lock()
		existing := h.forwardListeners[r.ID]
		h.mu.Unlock()
		if existing != nil && existing.ln != nil {
			continue
		}
		ln, ln6, bindErr := listenForwardLoopback(r.LocalPort)
		rt := &forwardRuleRuntime{rule: r, ln: ln, ln6: ln6}
		if bindErr != nil {
			rt.errMsg = fmt.Sprintf("监听 127.0.0.1:%d 失败: %v", r.LocalPort, bindErr)
			log.Printf("[forward] 规则 %s %s", r.ID, rt.errMsg)
		}
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			if ln != nil {
				_ = ln.Close()
			}
			if ln6 != nil {
				_ = ln6.Close()
			}
			return errors.New("forward hub closed")
		}
		h.forwardListeners[r.ID] = rt
		h.mu.Unlock()
		if ln != nil {
			go h.acceptForwardLoop(rt, ln)
		}
		if ln6 != nil {
			go h.acceptForwardLoop(rt, ln6)
		}
	}

	h.pushReverseRulesToAttachedSession()
	h.notifyChange()
	return nil
}

func (h *PortForwardHub) clearDialErrorsLocked() {
	for _, rt := range h.forwardListeners {
		rt.setDialErr("")
	}
	for _, rt := range h.reverseRuntimes {
		rt.setDialErr("")
	}
}

func (h *PortForwardHub) AttachSession(sess *ClientSession) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	prevCancel := h.sessCancel
	prevCtrl := h.sessCtrlStream
	h.sess = sess
	h.sessCtrlStream = nil
	h.sessCancel = nil
	h.reverseUnsupported = false
	h.hostRevStatus = make(map[string]PortForwardRuleStatus)
	h.clearDialErrorsLocked()
	var sessCtx context.Context
	var cancel context.CancelFunc
	if sess != nil && sess.qConn != nil {
		sessCtx, cancel = context.WithCancel(sess.qConn.Context())
		h.sessCancel = cancel
	}
	h.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	if prevCtrl != nil {
		_ = prevCtrl.Close()
	}
	if sess != nil && sessCtx != nil {
		go h.runSessionReverseControlLoop(sessCtx, sess)
	}
	h.notifyChange()
}

func (h *PortForwardHub) DetachSession(sess *ClientSession) {
	if h == nil || sess == nil {
		return
	}
	h.mu.Lock()
	if h.sess != sess {
		h.mu.Unlock()
		return
	}
	cancel := h.sessCancel
	ctrl := h.sessCtrlStream
	h.sess = nil
	h.sessCtrlStream = nil
	h.sessCancel = nil
	h.hostRevStatus = make(map[string]PortForwardRuleStatus)
	h.clearDialErrorsLocked()
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if ctrl != nil {
		_ = ctrl.Close()
	}
	h.notifyChange()
}

func (h *PortForwardHub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	cancel := h.sessCancel
	ctrl := h.sessCtrlStream
	h.sess = nil
	h.sessCtrlStream = nil
	h.sessCancel = nil
	var toClose []net.Listener
	for _, rt := range h.forwardListeners {
		toClose = rt.appendListeners(toClose)
	}
	h.forwardListeners = make(map[string]*forwardRuleRuntime)
	h.reverseRuntimes = make(map[string]*forwardRuleRuntime)
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if ctrl != nil {
		_ = ctrl.Close()
	}
	for _, ln := range toClose {
		_ = ln.Close()
	}
}

func (h *PortForwardHub) ReverseForwardUnsupported() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reverseUnsupported
}

func (h *PortForwardHub) Statuses() []PortForwardRuleStatus {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.rules) == 0 {
		return nil
	}
	out := make([]PortForwardRuleStatus, 0, len(h.rules))
	connected := h.sess != nil && h.sess.qConn != nil && h.sess.qConn.Context().Err() == nil
	for _, r := range h.rules {
		if r.Direction == PortForwardForward {
			rt := h.forwardListeners[r.ID]
			if rt == nil || !r.Enabled {
				out = append(out, PortForwardRuleStatus{
					RuleID:     r.ID,
					Direction:  r.Direction,
					Enabled:    r.Enabled,
					Active:     false,
					LocalPort:  r.LocalPort,
					RemotePort: r.RemotePort,
				})
				continue
			}
			st := rt.snapshot(rt.ln != nil)
			if st.Error == "" && !connected && st.Active {
				st.Active = false
				st.Error = "等待隧道连接"
			}
			out = append(out, st)
			continue
		}

		// Reverse rule
		if !r.Enabled {
			out = append(out, PortForwardRuleStatus{
				RuleID:     r.ID,
				Direction:  r.Direction,
				Enabled:    false,
				Active:     false,
				LocalPort:  r.LocalPort,
				RemotePort: r.RemotePort,
			})
			continue
		}
		rt := h.reverseRuntimes[r.ID]
		hostSt, hasHost := h.hostRevStatus[r.ID]
		st := PortForwardRuleStatus{
			RuleID:     r.ID,
			Direction:  r.Direction,
			Enabled:    true,
			LocalPort:  r.LocalPort,
			RemotePort: r.RemotePort,
		}
		if rt != nil {
			st.ActiveConns = int(rt.activeConns.Load())
			st.BytesTx = rt.bytesTx.Load()
			st.BytesRx = rt.bytesRx.Load()
		}
		switch {
		case h.reverseUnsupported:
			st.Active = false
			st.Error = "被控端版本暂不支持反向映射"
		case hasHost:
			st.Active = hostSt.Active
			st.Error = hostSt.Error
			if st.Error == "" && rt != nil {
				st.Error = rt.getDialErr()
			}
		case !connected:
			st.Active = false
			st.Error = "等待隧道连接"
		default:
			st.Active = false
			st.Error = "正在同步到被控端..."
		}
		out = append(out, st)
	}
	return out
}

func (h *PortForwardHub) acceptForwardLoop(rt *forwardRuleRuntime, ln net.Listener) {
	if ln == nil {
		return
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go h.handleAcceptedForwardConn(rt, c)
	}
}

func (h *PortForwardHub) handleAcceptedForwardConn(rt *forwardRuleRuntime, tcpConn net.Conn) {
	h.mu.Lock()
	sess := h.sess
	r := rt.rule
	h.mu.Unlock()
	if sess == nil || sess.qConn == nil || sess.qConn.Context().Err() != nil {
		log.Printf("[forward] 规则 %s (%d->%s:%d) 收到连接但隧道未就绪", r.ID, r.LocalPort, r.RemoteHost, r.RemotePort)
		_ = tcpConn.Close()
		return
	}

	openCtx, cancel := context.WithTimeout(sess.qConn.Context(), 5*time.Second)
	st, err := sess.qConn.OpenStreamSync(openCtx)
	cancel()
	if err != nil {
		if isHostUpdatingQUICError(err) || isHostUpdatingQUICError(context.Cause(sess.qConn.Context())) {
			sess.markHostUpdating(HostUpdatingReason)
		}
		msg := fmt.Sprintf("打开隧道流失败: %v", err)
		log.Printf("[forward] 规则 %s (%d->%s:%d) %s", r.ID, r.LocalPort, r.RemoteHost, r.RemotePort, msg)
		if rt.setDialErr(msg) {
			h.notifyChange()
		}
		_ = tcpConn.Close()
		return
	}
	hdr := fwdOpenHeader{
		Direction:  PortForwardForward,
		RuleID:     r.ID,
		TargetHost: normalizeForwardTargetHost(r.RemoteHost),
		TargetPort: r.RemotePort,
	}
	if err := writeForwardOpenStream(st, hdr); err != nil {
		msg := fmt.Sprintf("转发连接失败: %v", err)
		log.Printf("[forward] 规则 %s (%d->%s:%d) %s", r.ID, r.LocalPort, r.RemoteHost, r.RemotePort, msg)
		if rt.setDialErr(msg) {
			h.notifyChange()
		}
		closeQUICStreamBothHalves(st)
		_ = tcpConn.Close()
		return
	}
	rt.setDialErr("")
	rt.activeConns.Add(1)
	h.notifyChange()
	defer func() {
		rt.activeConns.Add(-1)
		h.notifyChange()
	}()
	proxyStreamTCPWithCounters(
		st,
		tcpConn,
		func(n uint64) { rt.bytesRx.Add(n) },
		func(n uint64) { rt.bytesTx.Add(n) },
	)
}

func (h *PortForwardHub) enabledReverseRulesSnapshot() []PortForwardRule {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []PortForwardRule
	for _, r := range h.rules {
		if r.Direction == PortForwardReverse && r.Enabled {
			out = append(out, r)
		}
	}
	return out
}

func (h *PortForwardHub) runSessionReverseControlLoop(ctx context.Context, sess *ClientSession) {
	if sess == nil || sess.qConn == nil {
		return
	}
	openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	st, err := sess.qConn.OpenStreamSync(openCtx)
	cancel()
	if err != nil {
		return
	}
	if err := writeAll(st, []byte{streamTypeForwardCtrl}); err != nil {
		closeQUICStreamBothHalves(st)
		return
	}

	h.mu.Lock()
	if h.closed || h.sess != sess {
		h.mu.Unlock()
		closeQUICStreamBothHalves(st)
		return
	}
	h.sessCtrlStream = st
	h.mu.Unlock()

	defer func() {
		closeQUICStreamBothHalves(st)
		h.mu.Lock()
		if h.sessCtrlStream == st {
			h.sessCtrlStream = nil
		}
		h.mu.Unlock()
	}()

	// Send initial reverse rules right after opening streamTypeForwardCtrl so host sets up listeners even if initial list is empty.
	h.sendReverseRulesOnStream(st, h.enabledReverseRulesSnapshot())

	var readPackets int
	for {
		msgType, payload, err := readFramedPacket(st)
		if err != nil {
			if ctx.Err() == nil && errors.Is(err, io.EOF) && readPackets == 0 {
				h.mu.Lock()
				if h.sess == sess {
					h.reverseUnsupported = true
				}
				h.mu.Unlock()
				h.notifyChange()
			}
			return
		}
		readPackets++
		if msgType == fwdCtrlReverseStatus {
			var resp fwdReverseStatusMsg
			if uErr := json.Unmarshal(payload, &resp); uErr == nil {
				h.mu.Lock()
				if h.sess == sess {
					nextMap := make(map[string]PortForwardRuleStatus, len(resp.Statuses))
					for _, s := range resp.Statuses {
						nextMap[s.RuleID] = s
					}
					h.hostRevStatus = nextMap
					h.reverseUnsupported = false
				}
				h.mu.Unlock()
				h.notifyChange()
			}
		}
	}
}

func (h *PortForwardHub) pushReverseRulesToAttachedSession() {
	h.mu.Lock()
	st := h.sessCtrlStream
	h.mu.Unlock()
	if st == nil {
		return
	}
	h.sendReverseRulesOnStream(st, h.enabledReverseRulesSnapshot())
}

func (h *PortForwardHub) sendReverseRulesOnStream(st *quic.Stream, rules []PortForwardRule) {
	if st == nil {
		return
	}
	payload, err := json.Marshal(fwdReverseSyncMsg{Rules: rules})
	if err != nil {
		return
	}
	h.sessCtrlMu.Lock()
	_ = writeFramedPacket(st, fwdCtrlSyncReverse, payload)
	h.sessCtrlMu.Unlock()
}

// HandleIncomingStream processes one host-initiated stream whose leading streamTypeForwardTCP
// byte has already been consumed by ClientSession's stream dispatcher.
func (h *PortForwardHub) HandleIncomingStream(sess *ClientSession, st *quic.Stream) {
	defer closeQUICStreamBothHalves(st)

	openHdr, err := readForwardOpenHeader(st)
	if err != nil || openHdr.Direction != PortForwardReverse {
		_ = writeForwardOpenAck(st, errors.New("无效的反向端口转发请求"))
		return
	}

	h.mu.Lock()
	var matchedRule *PortForwardRule
	var rt *forwardRuleRuntime
	for i := range h.rules {
		if h.rules[i].ID == openHdr.RuleID && h.rules[i].Direction == PortForwardReverse && h.rules[i].Enabled {
			cp := h.rules[i]
			matchedRule = &cp
			rt = h.reverseRuntimes[cp.ID]
			break
		}
	}
	h.mu.Unlock()

	if matchedRule == nil {
		_ = writeForwardOpenAck(st, errors.New("未匹配到启用的反向转发规则"))
		return
	}

	tcpConn, targetAddr, err := dialForwardTarget(matchedRule.LocalHost, matchedRule.LocalPort, 5*time.Second)
	if err != nil {
		msg := fmt.Sprintf("连接本机 %s 失败: %v", targetAddr, err)
		log.Printf("[forward] 反向规则 %s (%d->%s:%d) %s", matchedRule.ID, matchedRule.RemotePort, matchedRule.LocalHost, matchedRule.LocalPort, msg)
		if rt != nil && rt.setDialErr(msg) {
			h.notifyChange()
		}
		_ = writeForwardOpenAck(st, errors.New(msg))
		return
	}
	if err := writeForwardOpenAck(st, nil); err != nil {
		_ = tcpConn.Close()
		return
	}

	if rt != nil {
		rt.setDialErr("")
		rt.activeConns.Add(1)
		h.notifyChange()
		defer func() {
			rt.activeConns.Add(-1)
			h.notifyChange()
		}()
	}
	proxyStreamTCPWithCounters(
		st,
		tcpConn,
		func(n uint64) {
			if rt != nil {
				rt.bytesRx.Add(n)
			}
		},
		func(n uint64) {
			if rt != nil {
				rt.bytesTx.Add(n)
			}
		},
	)
}

type hostReverseClaim struct {
	owner    *hostForwardConn
	clientFP string
	ln       net.Listener
}

// hostForwardConn manages dynamic reverse TCP listeners and forwards host-bound streams for a single authenticated QUIC client.
type hostReverseBinding struct {
	rule        PortForwardRule
	ln          net.Listener
	activeConns atomic.Int32
	bytesTx     atomic.Uint64
	bytesRx     atomic.Uint64
	errMsg      string
}

type hostForwardConn struct {
	host     *HostService
	conn     *quic.Conn
	clientFP string

	mu       sync.Mutex
	closed   bool
	ctrlMu   sync.Mutex
	ctrlSt   *quic.Stream
	bindings map[string]*hostReverseBinding
}

func (h *HostService) newHostForwardConn(conn *quic.Conn, clientFP string) *hostForwardConn {
	return &hostForwardConn{
		host:     h,
		conn:     conn,
		clientFP: clientFP,
		bindings: make(map[string]*hostReverseBinding),
	}
}

func (hc *hostForwardConn) Close() {
	if hc == nil {
		return
	}
	hc.mu.Lock()
	if hc.closed {
		hc.mu.Unlock()
		return
	}
	hc.closed = true
	var toClose []net.Listener
	for _, b := range hc.bindings {
		if b != nil && b.ln != nil {
			toClose = append(toClose, b.ln)
		}
	}
	portsToRelease := make([]int, 0, len(hc.bindings))
	for _, b := range hc.bindings {
		if b != nil && b.ln != nil {
			portsToRelease = append(portsToRelease, b.rule.RemotePort)
		}
	}
	hc.bindings = make(map[string]*hostReverseBinding)
	ctrl := hc.ctrlSt
	hc.ctrlSt = nil
	hc.mu.Unlock()

	if ctrl != nil {
		_ = ctrl.Close()
	}
	for _, p := range portsToRelease {
		hc.host.releaseReversePortOwner(p, hc)
	}
	for _, ln := range toClose {
		_ = ln.Close()
	}
}

func (h *HostService) claimOrEvictReversePort(port int, owner *hostForwardConn, clientFP string) {
	if h == nil {
		return
	}
	var staleLn net.Listener
	h.revPortsMu.Lock()
	if h.revPorts == nil {
		h.revPorts = make(map[int]*hostReverseClaim)
	}
	prev := h.revPorts[port]
	if prev != nil && prev.owner != owner && prev.clientFP == clientFP {
		staleLn = prev.ln
		delete(h.revPorts, port)
	}
	h.revPortsMu.Unlock()
	if staleLn != nil {
		_ = staleLn.Close()
	}
}

func (h *HostService) registerReversePortOwner(port int, owner *hostForwardConn, clientFP string, ln net.Listener) {
	if h == nil || ln == nil {
		return
	}
	h.revPortsMu.Lock()
	if h.revPorts == nil {
		h.revPorts = make(map[int]*hostReverseClaim)
	}
	h.revPorts[port] = &hostReverseClaim{owner: owner, clientFP: clientFP, ln: ln}
	h.revPortsMu.Unlock()
}

func (h *HostService) releaseReversePortOwner(port int, owner *hostForwardConn) {
	if h == nil {
		return
	}
	h.revPortsMu.Lock()
	if cur, ok := h.revPorts[port]; ok && cur.owner == owner {
		delete(h.revPorts, port)
	}
	h.revPortsMu.Unlock()
}

func (hc *hostForwardConn) handleControlStream(st *quic.Stream) {
	defer closeQUICStreamBothHalves(st)
	hc.mu.Lock()
	if hc.closed {
		hc.mu.Unlock()
		return
	}
	if prev := hc.ctrlSt; prev != nil && prev != st {
		_ = prev.Close()
	}
	hc.ctrlSt = st
	hc.mu.Unlock()

	defer func() {
		hc.mu.Lock()
		if hc.ctrlSt == st {
			hc.ctrlSt = nil
		}
		hc.mu.Unlock()
	}()

	for {
		msgType, payload, err := readFramedPacket(st)
		if err != nil {
			return
		}
		if msgType == fwdCtrlSyncReverse {
			var syncMsg fwdReverseSyncMsg
			if uErr := json.Unmarshal(payload, &syncMsg); uErr != nil {
				continue
			}
			hc.applyReverseRules(syncMsg.Rules)
			hc.pushReverseStatus()
		}
	}
}

func (hc *hostForwardConn) applyReverseRules(rawRules []PortForwardRule) {
	norm := NormalizePortForwardRules(rawRules)
	desired := make(map[string]PortForwardRule)
	for _, r := range norm {
		if r.Direction == PortForwardReverse && r.Enabled {
			desired[r.ID] = r
		}
	}

	var toClose []net.Listener
	var releasePorts []int

	hc.mu.Lock()
	if hc.closed {
		hc.mu.Unlock()
		return
	}
	for id, b := range hc.bindings {
		next, ok := desired[id]
		if !ok || next.RemotePort != b.rule.RemotePort || next.LocalPort != b.rule.LocalPort {
			if b.ln != nil {
				toClose = append(toClose, b.ln)
				releasePorts = append(releasePorts, b.rule.RemotePort)
			}
			delete(hc.bindings, id)
		} else {
			b.rule = next
		}
	}
	hc.mu.Unlock()

	for _, p := range releasePorts {
		hc.host.releaseReversePortOwner(p, hc)
	}
	for _, ln := range toClose {
		_ = ln.Close()
	}

	usedPorts := make(map[int]bool)
	for _, r := range norm {
		if r.Direction != PortForwardReverse || !r.Enabled {
			continue
		}
		hc.mu.Lock()
		existing := hc.bindings[r.ID]
		hc.mu.Unlock()
		if existing != nil && existing.ln != nil {
			usedPorts[r.RemotePort] = true
			continue
		}

		b := &hostReverseBinding{rule: r}
		if r.RemotePort < 1 || r.RemotePort > 65535 {
			b.errMsg = fmt.Sprintf("无效端口 %d", r.RemotePort)
		} else if desc, reserved := isHostReservedReversePort(r.RemotePort); reserved {
			b.errMsg = fmt.Sprintf("保留端口(%s)不可监听", desc)
		} else if usedPorts[r.RemotePort] {
			b.errMsg = fmt.Sprintf("端口 %d 存在冲突", r.RemotePort)
		} else {
			usedPorts[r.RemotePort] = true
			hc.host.claimOrEvictReversePort(r.RemotePort, hc, hc.clientFP)
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(r.RemotePort))
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				// Retry briefly once in case an immediate route-handoff listener is draining.
				time.Sleep(45 * time.Millisecond)
				ln, err = net.Listen("tcp", addr)
			}
			if err != nil {
				b.errMsg = fmt.Sprintf("监听 %s 失败: %v", addr, err)
			} else {
				b.ln = ln
				hc.host.registerReversePortOwner(r.RemotePort, hc, hc.clientFP, ln)
			}
		}

		hc.mu.Lock()
		if hc.closed {
			hc.mu.Unlock()
			if b.ln != nil {
				hc.host.releaseReversePortOwner(r.RemotePort, hc)
				_ = b.ln.Close()
			}
			return
		}
		hc.bindings[r.ID] = b
		hc.mu.Unlock()
		if b.ln != nil {
			go hc.acceptReverseConnLoop(b)
		}
	}
}

func (hc *hostForwardConn) statusSnapshot() []PortForwardRuleStatus {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	out := make([]PortForwardRuleStatus, 0, len(hc.bindings))
	for _, b := range hc.bindings {
		out = append(out, PortForwardRuleStatus{
			RuleID:      b.rule.ID,
			Direction:   PortForwardReverse,
			Enabled:     b.rule.Enabled,
			Active:      b.ln != nil,
			LocalPort:   b.rule.LocalPort,
			RemotePort:  b.rule.RemotePort,
			ActiveConns: int(b.activeConns.Load()),
			BytesTx:     b.bytesTx.Load(),
			BytesRx:     b.bytesRx.Load(),
			Error:       b.errMsg,
		})
	}
	return out
}

func (hc *hostForwardConn) pushReverseStatus() {
	if hc == nil {
		return
	}
	hc.mu.Lock()
	st := hc.ctrlSt
	hc.mu.Unlock()
	if st == nil {
		return
	}
	payload, err := json.Marshal(fwdReverseStatusMsg{Statuses: hc.statusSnapshot()})
	if err != nil {
		return
	}
	hc.ctrlMu.Lock()
	_ = writeFramedPacket(st, fwdCtrlReverseStatus, payload)
	hc.ctrlMu.Unlock()
}

func (hc *hostForwardConn) acceptReverseConnLoop(b *hostReverseBinding) {
	ln := b.ln
	if ln == nil {
		return
	}
	for {
		tcpConn, err := ln.Accept()
		if err != nil {
			return
		}
		go hc.handleAcceptedReverseConn(b, tcpConn)
	}
}

func (hc *hostForwardConn) handleAcceptedReverseConn(b *hostReverseBinding, tcpConn net.Conn) {
	if hc.conn == nil || hc.conn.Context().Err() != nil {
		_ = tcpConn.Close()
		return
	}
	openCtx, cancel := context.WithTimeout(hc.conn.Context(), 5*time.Second)
	st, err := hc.conn.OpenStreamSync(openCtx)
	cancel()
	if err != nil {
		log.Printf("[host] 反向端口转发 %d->%d 打开隧道流失败: %v", b.rule.RemotePort, b.rule.LocalPort, err)
		_ = tcpConn.Close()
		return
	}
	hdr := fwdOpenHeader{
		Direction:  PortForwardReverse,
		RuleID:     b.rule.ID,
		TargetHost: normalizeForwardTargetHost(b.rule.LocalHost),
		TargetPort: b.rule.LocalPort,
	}
	if err := writeForwardOpenStream(st, hdr); err != nil {
		log.Printf("[host] 反向端口转发 %d->%d 握手失败: %v", b.rule.RemotePort, b.rule.LocalPort, err)
		closeQUICStreamBothHalves(st)
		_ = tcpConn.Close()
		return
	}

	b.activeConns.Add(1)
	hc.pushReverseStatus()
	defer func() {
		b.activeConns.Add(-1)
		hc.pushReverseStatus()
	}()
	proxyStreamTCPWithCounters(
		st,
		tcpConn,
		func(n uint64) { b.bytesRx.Add(n) },
		func(n uint64) { b.bytesTx.Add(n) },
	)
}

func (h *HostService) handleForwardTCPStream(stream *quic.Stream) {
	defer closeQUICStreamBothHalves(stream)

	openHdr, err := readForwardOpenHeader(stream)
	if err != nil {
		log.Printf("[host] 正向端口转发头解析失败: %v", err)
		_ = writeForwardOpenAck(stream, fmt.Errorf("端口转发头解析失败: %w", err))
		return
	}
	if openHdr.Direction != PortForwardForward {
		_ = writeForwardOpenAck(stream, errors.New("仅接受正向转发请求"))
		return
	}
	if openHdr.TargetPort < 1 || openHdr.TargetPort > 65535 {
		_ = writeForwardOpenAck(stream, fmt.Errorf("无效目标端口 %d", openHdr.TargetPort))
		return
	}
	tcpConn, targetAddr, err := dialForwardTarget(openHdr.TargetHost, openHdr.TargetPort, 5*time.Second)
	if err != nil {
		log.Printf("[host] 正向端口转发连接目标 %s 失败 (rule=%s): %v", targetAddr, openHdr.RuleID, err)
		_ = writeForwardOpenAck(stream, fmt.Errorf("连接目标 %s 失败: %w", targetAddr, err))
		return
	}
	if err := writeForwardOpenAck(stream, nil); err != nil {
		log.Printf("[host] 正向端口转发写入应答失败 (%s): %v", targetAddr, err)
		_ = tcpConn.Close()
		return
	}
	proxyStreamTCP(stream, tcpConn)
}
