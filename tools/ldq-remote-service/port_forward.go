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
	"sort"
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
	Hops       []string             `json:"hops,omitempty"`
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
	hopID       string
	ln          net.Listener // non-nil when this side is actively listening for this rule (IPv4)
	ln6         net.Listener // optional IPv6 loopback companion listener
	activeConns atomic.Int32
	bytesTx     atomic.Uint64
	bytesRx     atomic.Uint64
	errMsg      string

	errMu       sync.Mutex
	lastDialErr string
	loopErr     string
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

func (rt *forwardRuleRuntime) setLoopErr(msg string) bool {
	if rt == nil {
		return false
	}
	rt.errMu.Lock()
	changed := rt.loopErr != msg
	rt.loopErr = msg
	rt.errMu.Unlock()
	return changed
}

func (rt *forwardRuleRuntime) getLoopErr() string {
	if rt == nil {
		return ""
	}
	rt.errMu.Lock()
	msg := rt.loopErr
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
		errStr = rt.getLoopErr()
	}
	if errStr == "" {
		errStr = rt.getDialErr()
	}
	active := bound
	if !rt.rule.Enabled || rt.getLoopErr() != "" {
		active = false
	}
	if !rt.rule.Enabled {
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
	mu                 sync.Mutex
	hubID              string
	closed             bool
	rules              []PortForwardRule // effective merged rules (baseRules + ephemeralGroups)
	baseRules          []PortForwardRule
	ephemeralGroups    map[string][]PortForwardRule
	forwardListeners   map[string]*forwardRuleRuntime
	reverseRuntimes    map[string]*forwardRuleRuntime
	hostRevStatus      map[string]PortForwardRuleStatus
	reverseUnsupported bool
	localHostFP        string
	localCoord         *ForwardLoopCoordinator
	localPipes         []string
	pendingProbeMu     sync.Mutex
	pendingProbes      map[string]chan fwdLoopDetectedMsg

	sess           *ClientSession
	sessCtrlMu     sync.Mutex
	sessCtrlStream *quic.Stream
	sessCancel     context.CancelFunc
	onChange       func()
}

func NewPortForwardHub(rules []PortForwardRule) *PortForwardHub {
	h := &PortForwardHub{
		hubID:            newLoopTraceID("hub"),
		ephemeralGroups:  make(map[string][]PortForwardRule),
		forwardListeners: make(map[string]*forwardRuleRuntime),
		reverseRuntimes:  make(map[string]*forwardRuleRuntime),
		hostRevStatus:    make(map[string]PortForwardRuleStatus),
		pendingProbes:    make(map[string]chan fwdLoopDetectedMsg),
	}
	_ = h.SetRules(rules)
	return h
}

func (h *PortForwardHub) SetLocalLoopCoordinator(coord *ForwardLoopCoordinator) {
	if h == nil {
		return
	}
	h.mu.Lock()
	prev := h.localCoord
	h.localCoord = coord
	hubID := h.hubID
	h.mu.Unlock()
	if prev != nil && prev != coord {
		prev.UnregisterRelayProbeHandler(hubID)
	}
	if coord != nil {
		coord.RegisterRelayProbeHandler(hubID, h.relayLoopProbeForCoord)
	}
	h.syncLocalLoopListeners()
}

func (h *PortForwardHub) SetLocalPipeNames(pipeNames ...string) {
	if h == nil {
		return
	}
	clean := make([]string, 0, len(pipeNames))
	for _, p := range pipeNames {
		if t := strings.TrimSpace(p); t != "" {
			clean = append(clean, t)
		}
	}
	h.mu.Lock()
	h.localPipes = clean
	h.mu.Unlock()
	h.syncLocalLoopListeners()
}

func (h *PortForwardHub) SetLocalHostFP(fp string) {
	if h == nil {
		return
	}
	norm := NormalizeFingerprint(fp)
	if norm == "" {
		return
	}
	h.mu.Lock()
	h.localHostFP = norm
	h.mu.Unlock()
}

func (h *PortForwardHub) resolveLoopBackend() (*ForwardLoopCoordinator, []string) {
	if h == nil {
		return nil, nil
	}
	h.mu.Lock()
	explicit := h.localCoord
	pipes := append([]string(nil), h.localPipes...)
	hubID := h.hubID
	h.mu.Unlock()
	if explicit != nil {
		explicit.RegisterRelayProbeHandler(hubID, h.relayLoopProbeForCoord)
		return explicit, nil
	}
	if single, ok := singleProcessHostLoopCoordinator(); ok {
		single.RegisterRelayProbeHandler(hubID, h.relayLoopProbeForCoord)
		return single, nil
	}
	return nil, pipes
}

func (h *PortForwardHub) snapshotLoopListenerEdges() (ownerID string, peerHostFP string, edges []ForwardLoopListenerEdge) {
	if h == nil {
		return "", "", nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ownerID = h.hubID
	if h.sess != nil {
		peerHostFP = NormalizeFingerprint(h.sess.hostFP)
	}
	if h.closed {
		return ownerID, peerHostFP, nil
	}
	for _, r := range h.rules {
		if !r.Enabled {
			continue
		}
		if r.Direction == PortForwardForward {
			rt := h.forwardListeners[r.ID]
			if rt == nil || rt.ln == nil || rt.getLoopErr() != "" {
				continue
			}
			edges = append(edges, ForwardLoopListenerEdge{
				OwnerID:      ownerID,
				RuleID:       r.ID,
				HopID:        rt.hopID,
				Direction:    PortForwardForward,
				ListenPort:   r.LocalPort,
				TargetHost:   normalizeForwardTargetHost(r.RemoteHost),
				TargetPort:   r.RemotePort,
				TargetPeerFP: peerHostFP,
			})
		}
	}
	return ownerID, peerHostFP, edges
}

func (h *PortForwardHub) syncLocalLoopListeners() {
	if h == nil {
		return
	}
	ownerID, _, edges := h.snapshotLoopListenerEdges()
	coord, pipes := h.resolveLoopBackend()
	if coord != nil {
		coord.SyncListeners(ownerID, edges, 0)
		if fp := coord.LocalHostFP(); fp != "" {
			h.SetLocalHostFP(fp)
		}
		return
	}
	if len(pipes) > 0 {
		resp, ok := callDesktopLoopPipe(pipes, PipeRequest{
			Action: PipeActionForwardSyncClientListeners,
			FwdSync: &ForwardSyncListenersRequest{
				ClientID:  ownerID,
				Listeners: edges,
			},
		})
		if ok && resp.FwdResp != nil && resp.FwdResp.LocalHostFP != "" {
			h.SetLocalHostFP(resp.FwdResp.LocalHostFP)
		}
	}
}

func (h *PortForwardHub) checkLocalRuleSetLoop(rule PortForwardRule, hopID string, peerHostFP string) (bool, string) {
	coord, _ := h.resolveLoopBackend()
	if coord != nil {
		if cycle, reason := coord.CheckLocalRuleSetCycle(rule, hopID, peerHostFP); cycle {
			return true, reason
		}
	}
	// Also check self-loop within this hub's own forward + reverse rules.
	h.mu.Lock()
	rulesCopy := append([]PortForwardRule(nil), h.rules...)
	h.mu.Unlock()
	if rule.Direction == PortForwardForward && isLoopbackForwardHost(rule.RemoteHost) {
		for _, other := range rulesCopy {
			if other.ID != rule.ID && other.Enabled && other.Direction == PortForwardReverse &&
				isLoopbackForwardHost(other.LocalHost) &&
				other.LocalPort == rule.LocalPort &&
				other.RemotePort == rule.RemotePort {
				return true, formatLoopDetectedReason(rule.LocalPort, rule.RemotePort)
			}
		}
	} else if rule.Direction == PortForwardReverse && isLoopbackForwardHost(rule.LocalHost) {
		for _, other := range rulesCopy {
			if other.ID != rule.ID && other.Enabled && other.Direction == PortForwardForward &&
				isLoopbackForwardHost(other.RemoteHost) &&
				other.LocalPort == rule.LocalPort &&
				other.RemotePort == rule.RemotePort {
				return true, formatLoopDetectedReason(rule.LocalPort, rule.RemotePort)
			}
		}
	}
	return false, ""
}

func (h *PortForwardHub) lookupInboundLoopbackTrace(remoteAddr, localAddr net.Addr, targetPort int) ([]string, bool) {
	remStr := canonicalLoopAddrKey(remoteAddr)
	locStr := canonicalLoopAddrKey(localAddr)
	if remStr == "" || locStr == "" {
		return nil, false
	}
	coord, pipes := h.resolveLoopBackend()
	if coord != nil {
		return coord.LookupInboundLoopbackTrace(remStr, locStr, targetPort)
	}
	if len(pipes) > 0 {
		resp, ok := callDesktopLoopPipe(pipes, PipeRequest{
			Action: PipeActionForwardLoopTrace,
			FwdTrace: &ForwardLoopTraceRequest{
				Op:         "lookup",
				TargetPort: targetPort,
				LocalAddr:  locStr,
				RemoteAddr: remStr,
			},
		})
		if ok && resp.FwdResp != nil && resp.FwdResp.Found {
			return resp.FwdResp.Hops, true
		}
	}
	return nil, false
}

func (h *PortForwardHub) beginPendingLoopbackDial(targetPort int) {
	coord, pipes := h.resolveLoopBackend()
	if coord != nil {
		coord.BeginPendingLoopbackDial(targetPort)
		return
	}
	if len(pipes) > 0 {
		_, _ = callDesktopLoopPipe(pipes, PipeRequest{
			Action: PipeActionForwardLoopTrace,
			FwdTrace: &ForwardLoopTraceRequest{
				Op:         "begin_pending",
				TargetPort: targetPort,
			},
		})
	}
}

func (h *PortForwardHub) endPendingLoopbackDial(targetPort int) {
	coord, pipes := h.resolveLoopBackend()
	if coord != nil {
		coord.EndPendingLoopbackDial(targetPort)
		return
	}
	if len(pipes) > 0 {
		_, _ = callDesktopLoopPipe(pipes, PipeRequest{
			Action: PipeActionForwardLoopTrace,
			FwdTrace: &ForwardLoopTraceRequest{
				Op:         "end_pending",
				TargetPort: targetPort,
			},
		})
	}
}

func (h *PortForwardHub) registerOutboundLoopbackDial(localAddr, remoteAddr net.Addr, targetPort int, hops []string) string {
	locStr := canonicalLoopAddrKey(localAddr)
	remStr := canonicalLoopAddrKey(remoteAddr)
	if locStr == "" || remStr == "" {
		return ""
	}
	coord, pipes := h.resolveLoopBackend()
	if coord != nil {
		return coord.RegisterOutboundLoopbackDial(locStr, remStr, targetPort, hops)
	}
	if len(pipes) > 0 {
		_, _ = callDesktopLoopPipe(pipes, PipeRequest{
			Action: PipeActionForwardLoopTrace,
			FwdTrace: &ForwardLoopTraceRequest{
				Op:         "register",
				TargetPort: targetPort,
				LocalAddr:  locStr,
				RemoteAddr: remStr,
				Hops:       hops,
			},
		})
	}
	return ""
}

func (h *PortForwardHub) removeOutboundLoopbackDial(key string) {
	if key == "" {
		return
	}
	coord, _ := h.resolveLoopBackend()
	if coord != nil {
		coord.RemoveOutboundLoopbackDial(key)
	}
}

func (h *PortForwardHub) hasLocalListenerWithHop(port int, hops []string) bool {
	if port <= 0 || len(hops) == 0 {
		return false
	}
	coord, _ := h.resolveLoopBackend()
	if coord != nil {
		if _, hit := coord.HasLocalListenerWithHop(port, hops); hit {
			return true
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, rt := range h.forwardListeners {
		if rt != nil && rt.rule.LocalPort == port && containsHopID(hops, rt.hopID) {
			return true
		}
	}
	return false
}

func (h *PortForwardHub) markForwardRuleLoopBlocked(ruleID string, reason string) {
	if h == nil || ruleID == "" {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = LoopDetectedErrMsg
	}
	var toClose []net.Listener
	changed := false
	h.mu.Lock()
	if rt := h.forwardListeners[ruleID]; rt != nil {
		toClose = rt.appendListeners(toClose)
		rt.ln = nil
		rt.ln6 = nil
		if rt.setLoopErr(reason) {
			changed = true
		}
		if len(toClose) > 0 {
			changed = true
		}
	}
	h.mu.Unlock()

	for _, ln := range toClose {
		_ = ln.Close()
	}
	if changed {
		log.Printf("[forward] ⛔ 规则 %s %s", ruleID, reason)
		h.syncLocalLoopListeners()
		h.notifyChange()
	}
}

func (h *PortForwardHub) relayLoopProbeForCoord(edge ForwardLoopListenerEdge, probe fwdLoopProbeMsg) (bool, string) {
	h.mu.Lock()
	st := h.sessCtrlStream
	closed := h.closed
	h.mu.Unlock()
	if closed || st == nil {
		return false, ""
	}
	probeID := newLoopTraceID("lp")
	probe.ProbeID = probeID
	ch := make(chan fwdLoopDetectedMsg, 1)
	h.pendingProbeMu.Lock()
	if h.pendingProbes == nil {
		h.pendingProbes = make(map[string]chan fwdLoopDetectedMsg)
	}
	h.pendingProbes[probeID] = ch
	h.pendingProbeMu.Unlock()
	defer func() {
		h.pendingProbeMu.Lock()
		delete(h.pendingProbes, probeID)
		h.pendingProbeMu.Unlock()
	}()

	payload, err := json.Marshal(probe)
	if err != nil {
		return false, ""
	}
	h.sessCtrlMu.Lock()
	sendErr := writeFramedPacket(st, fwdCtrlLoopProbe, payload)
	h.sessCtrlMu.Unlock()
	if sendErr != nil {
		return false, ""
	}

	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	select {
	case rep := <-ch:
		return rep.Detected, rep.Reason
	case <-timer.C:
		return false, ""
	}
}

func (h *PortForwardHub) probeLoopOnAttachedSession() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	st := h.sessCtrlStream
	localFP := h.localHostFP
	var peerFP string
	if h.sess != nil {
		peerFP = NormalizeFingerprint(h.sess.hostFP)
	}
	type probeItem struct {
		rule  PortForwardRule
		hopID string
	}
	var items []probeItem
	for _, r := range h.rules {
		if !r.Enabled {
			continue
		}
		if r.Direction == PortForwardForward {
			if rt := h.forwardListeners[r.ID]; rt != nil && rt.ln != nil && rt.getLoopErr() == "" {
				items = append(items, probeItem{rule: r, hopID: rt.hopID})
			}
		} else if r.Direction == PortForwardReverse {
			items = append(items, probeItem{rule: r, hopID: h.hubID + ":" + r.ID})
		}
	}
	h.mu.Unlock()

	for _, it := range items {
		if cycle, reason := h.checkLocalRuleSetLoop(it.rule, it.hopID, peerFP); cycle {
			if it.rule.Direction == PortForwardForward {
				h.markForwardRuleLoopBlocked(it.rule.ID, reason)
			} else {
				h.mu.Lock()
				if rt := h.reverseRuntimes[it.rule.ID]; rt != nil {
					rt.setLoopErr(reason)
				}
				h.mu.Unlock()
				h.notifyChange()
			}
			continue
		}
		if st == nil || it.rule.Direction != PortForwardForward || !isLoopbackForwardHost(it.rule.RemoteHost) {
			continue
		}
		probe := fwdLoopProbeMsg{
			ProbeID:      newLoopTraceID("lp"),
			OriginRuleID: it.rule.ID,
			TargetHost:   normalizeForwardTargetHost(it.rule.RemoteHost),
			TargetPort:   it.rule.RemotePort,
			Visited: []fwdLoopHop{
				{
					HostFP: localFP,
					Port:   it.rule.LocalPort,
					HopID:  it.hopID,
				},
			},
		}
		if payload, err := json.Marshal(probe); err == nil {
			h.sessCtrlMu.Lock()
			_ = writeFramedPacket(st, fwdCtrlLoopProbe, payload)
			h.sessCtrlMu.Unlock()
		}
	}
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

func (h *PortForwardHub) mergeEffectiveRulesLocked(base []PortForwardRule, eph map[string][]PortForwardRule) []PortForwardRule {
	out := make([]PortForwardRule, 0, len(base))
	for _, r := range base {
		out = append(out, r)
	}
	if len(eph) > 0 {
		keys := make([]string, 0, len(eph))
		for k := range eph {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, eph[k]...)
		}
	}
	return NormalizePortForwardRules(out)
}

func cloneEphemeralMap(src map[string][]PortForwardRule) map[string][]PortForwardRule {
	if len(src) == 0 {
		return make(map[string][]PortForwardRule)
	}
	out := make(map[string][]PortForwardRule, len(src))
	for k, v := range src {
		cp := make([]PortForwardRule, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out
}

func (h *PortForwardHub) SetRules(rawRules []PortForwardRule) error {
	if h == nil {
		return nil
	}
	normBase := NormalizePortForwardRules(rawRules)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return errors.New("forward hub closed")
	}
	merged := h.mergeEffectiveRulesLocked(normBase, h.ephemeralGroups)
	if err := ValidatePortForwardRules(merged); err != nil {
		h.mu.Unlock()
		return err
	}
	h.baseRules = normBase
	h.mu.Unlock()
	return h.applyEffectiveRules(merged)
}

// SetEphemeralRules attaches or replaces a transient rule group (e.g. from `ldq forward run`)
// on this shared hub without disturbing persistent base rules or sibling groups.
func (h *PortForwardHub) SetEphemeralRules(groupID string, rawRules []PortForwardRule) error {
	if h == nil {
		return errors.New("forward hub is nil")
	}
	gid := strings.TrimSpace(groupID)
	if gid == "" {
		return errors.New("empty ephemeral group id")
	}
	normGroup := NormalizePortForwardRules(rawRules)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return errors.New("forward hub closed")
	}
	nextEph := cloneEphemeralMap(h.ephemeralGroups)
	if len(normGroup) == 0 {
		delete(nextEph, gid)
	} else {
		nextEph[gid] = normGroup
	}
	merged := h.mergeEffectiveRulesLocked(h.baseRules, nextEph)
	if err := ValidatePortForwardRules(merged); err != nil {
		h.mu.Unlock()
		return err
	}
	h.ephemeralGroups = nextEph
	h.mu.Unlock()
	return h.applyEffectiveRules(merged)
}

// RemoveEphemeralRules removes a transient rule group and closes only its listeners.
func (h *PortForwardHub) RemoveEphemeralRules(groupID string) {
	if h == nil {
		return
	}
	gid := strings.TrimSpace(groupID)
	if gid == "" {
		return
	}
	h.mu.Lock()
	if h.closed || len(h.ephemeralGroups[gid]) == 0 {
		delete(h.ephemeralGroups, gid)
		h.mu.Unlock()
		return
	}
	delete(h.ephemeralGroups, gid)
	merged := h.mergeEffectiveRulesLocked(h.baseRules, h.ephemeralGroups)
	h.mu.Unlock()
	_ = h.applyEffectiveRules(merged)
}

// MergeEphemeralFrom transfers active ephemeral CLI rule groups from other into h,
// releasing other's listeners first so the ports can be rebound cleanly on h.
func (h *PortForwardHub) MergeEphemeralFrom(other *PortForwardHub) {
	if h == nil || other == nil || h == other {
		return
	}
	other.mu.Lock()
	copied := cloneEphemeralMap(other.ephemeralGroups)
	if len(copied) == 0 {
		other.mu.Unlock()
		return
	}
	other.ephemeralGroups = make(map[string][]PortForwardRule)
	otherMerged := other.mergeEffectiveRulesLocked(other.baseRules, other.ephemeralGroups)
	other.mu.Unlock()
	_ = other.applyEffectiveRules(otherMerged)

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	nextEph := cloneEphemeralMap(h.ephemeralGroups)
	for k, v := range copied {
		nextEph[k] = v
	}
	merged := h.mergeEffectiveRulesLocked(h.baseRules, nextEph)
	if ValidatePortForwardRules(merged) != nil {
		h.mu.Unlock()
		return
	}
	h.ephemeralGroups = nextEph
	h.mu.Unlock()
	_ = h.applyEffectiveRules(merged)
}

func (h *PortForwardHub) HasBaseRules() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.baseRules) > 0
}

func (h *PortForwardHub) HasEphemeralRules() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.ephemeralGroups) > 0
}

func (h *PortForwardHub) StatusesForGroup(groupID string) []PortForwardRuleStatus {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	groupRules := append([]PortForwardRule(nil), h.ephemeralGroups[strings.TrimSpace(groupID)]...)
	h.mu.Unlock()
	if len(groupRules) == 0 {
		return nil
	}
	ids := make(map[string]struct{}, len(groupRules))
	for _, r := range groupRules {
		ids[r.ID] = struct{}{}
	}
	all := h.Statuses()
	out := make([]PortForwardRuleStatus, 0, len(groupRules))
	for _, st := range all {
		if _, ok := ids[st.RuleID]; ok {
			out = append(out, st)
		}
	}
	return out
}

func (h *PortForwardHub) applyEffectiveRules(norm []PortForwardRule) error {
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
				rt.setLoopErr("")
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
				rt.setLoopErr("")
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
		rt := &forwardRuleRuntime{rule: r, hopID: h.hubID + ":" + r.ID, ln: ln, ln6: ln6}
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
	h.syncLocalLoopListeners()
	h.probeLoopOnAttachedSession()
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

func (h *PortForwardHub) IsAttachedTo(sess *ClientSession) bool {
	if h == nil || sess == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.closed && h.sess == sess
}

func hasEnabledPortForwardRule(rules []PortForwardRule) bool {
	for _, r := range rules {
		if r.Enabled {
			return true
		}
	}
	return false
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
	h.syncLocalLoopListeners()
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
	explicitCoord := h.localCoord
	hubID := h.hubID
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
	h.syncLocalLoopListeners()
	if explicitCoord != nil {
		explicitCoord.UnregisterRelayProbeHandler(hubID)
	}
	if single, ok := singleProcessHostLoopCoordinator(); ok {
		single.UnregisterRelayProbeHandler(hubID)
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
		case rt != nil && rt.getLoopErr() != "":
			st.Active = false
			st.Error = rt.getLoopErr()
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
	hopID := rt.hopID
	loopBlocked := rt.getLoopErr() != ""
	h.mu.Unlock()
	if loopBlocked {
		_ = tcpConn.Close()
		return
	}
	if sess == nil || sess.qConn == nil || sess.qConn.Context().Err() != nil {
		log.Printf("[forward] 规则 %s (%d->%s:%d) 收到连接但隧道未就绪", r.ID, r.LocalPort, r.RemoteHost, r.RemotePort)
		_ = tcpConn.Close()
		return
	}

	var incomingHops []string
	if rem := tcpConn.RemoteAddr(); rem != nil {
		if remHost, _, splitErr := net.SplitHostPort(rem.String()); splitErr == nil && isLoopbackForwardHost(remHost) {
			if traced, found := h.lookupInboundLoopbackTrace(rem, tcpConn.LocalAddr(), r.LocalPort); found {
				if containsHopID(traced, hopID) || len(traced) >= maxForwardLoopHops {
					_ = tcpConn.Close()
					h.markForwardRuleLoopBlocked(r.ID, LoopDetectedErrMsg)
					return
				}
				incomingHops = traced
			}
		}
	}
	nextHops := appendHopID(incomingHops, hopID)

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
		Hops:       nextHops,
	}
	if err := writeForwardOpenStream(st, hdr); err != nil {
		closeQUICStreamBothHalves(st)
		_ = tcpConn.Close()
		if isLoopDetectedError(err) {
			h.markForwardRuleLoopBlocked(r.ID, err.Error())
			return
		}
		msg := fmt.Sprintf("转发连接失败: %v", err)
		log.Printf("[forward] 规则 %s (%d->%s:%d) %s", r.ID, r.LocalPort, r.RemoteHost, r.RemotePort, msg)
		if rt.setDialErr(msg) {
			h.notifyChange()
		}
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
	h.syncLocalLoopListeners()
	go h.probeLoopOnAttachedSession()

	stopKeepalive := make(chan struct{})
	defer close(stopKeepalive)
	go func() {
		ticker := time.NewTicker(12 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopKeepalive:
				return
			case <-ticker.C:
				h.syncLocalLoopListeners()
			}
		}
	}()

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
		switch msgType {
		case fwdCtrlReverseStatus:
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
		case fwdCtrlLoopDetected:
			var det fwdLoopDetectedMsg
			if uErr := json.Unmarshal(payload, &det); uErr == nil {
				if det.ProbeID != "" {
					h.pendingProbeMu.Lock()
					waitCh := h.pendingProbes[det.ProbeID]
					h.pendingProbeMu.Unlock()
					if waitCh != nil {
						select {
						case waitCh <- det:
						default:
						}
					}
				}
				if det.Detected && det.OriginRuleID != "" {
					reason := strings.TrimSpace(det.Reason)
					if reason == "" {
						reason = LoopDetectedErrMsg
					}
					h.markForwardRuleLoopBlocked(det.OriginRuleID, reason)
				}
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
	if len(openHdr.Hops) >= maxForwardLoopHops {
		_ = writeForwardOpenAck(st, errors.New(LoopDetectedErrMsg))
		return
	}
	isLoopTarget := isLoopbackForwardHost(matchedRule.LocalHost)
	if isLoopTarget && h.hasLocalListenerWithHop(matchedRule.LocalPort, openHdr.Hops) {
		_ = writeForwardOpenAck(st, errors.New(LoopDetectedErrMsg))
		return
	}

	if isLoopTarget {
		h.beginPendingLoopbackDial(matchedRule.LocalPort)
	}
	tcpConn, targetAddr, err := dialForwardTarget(matchedRule.LocalHost, matchedRule.LocalPort, 5*time.Second)
	var traceKey string
	if err == nil && isLoopTarget {
		traceKey = h.registerOutboundLoopbackDial(tcpConn.LocalAddr(), tcpConn.RemoteAddr(), matchedRule.LocalPort, openHdr.Hops)
	}
	if isLoopTarget {
		h.endPendingLoopbackDial(matchedRule.LocalPort)
	}
	if traceKey != "" {
		defer h.removeOutboundLoopbackDial(traceKey)
	}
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
	hopID       string
	ln          net.Listener
	activeConns atomic.Int32
	bytesTx     atomic.Uint64
	bytesRx     atomic.Uint64
	errMsg      string
}

const idleAccessDeniedErrMsg = "对方未开启“允许未远控本机时查看文件或转发端口”"

type hostForwardConn struct {
	host       *HostService
	hostConnID string
	conn       *quic.Conn
	clientFP   string

	mu           sync.Mutex
	closed       bool
	ctrlMu       sync.Mutex
	ctrlSt       *quic.Stream
	ctrlWakeCh   chan struct{}
	lastRawRules []PortForwardRule
	hasLastRules bool
	bindings     map[string]*hostReverseBinding
}

func (h *HostService) newHostForwardConn(conn *quic.Conn, clientFP string) *hostForwardConn {
	return &hostForwardConn{
		host:       h,
		hostConnID: newLoopTraceID("hc"),
		conn:       conn,
		clientFP:   clientFP,
		ctrlWakeCh: make(chan struct{}, 1),
		bindings:   make(map[string]*hostReverseBinding),
	}
}

func (hc *hostForwardConn) notifyControlSessionChanged() {
	if hc == nil {
		return
	}
	select {
	case hc.ctrlWakeCh <- struct{}{}:
	default:
	}
	hc.mu.Lock()
	closed := hc.closed
	hasRules := hc.hasLastRules
	rules := append([]PortForwardRule(nil), hc.lastRawRules...)
	hc.mu.Unlock()
	if closed || !hasRules {
		return
	}
	go func() {
		hc.applyReverseRules(rules)
		hc.pushReverseStatus()
	}()
}

func (hc *hostForwardConn) disableReverseForIdleDenied() {
	if hc == nil {
		return
	}
	var toClose []net.Listener
	var releasePorts []int
	changed := false
	hc.mu.Lock()
	if hc.closed {
		hc.mu.Unlock()
		return
	}
	for _, b := range hc.bindings {
		if b == nil {
			continue
		}
		if b.ln != nil {
			toClose = append(toClose, b.ln)
			releasePorts = append(releasePorts, b.rule.RemotePort)
			b.ln = nil
			changed = true
		}
		if b.errMsg != idleAccessDeniedErrMsg {
			b.errMsg = idleAccessDeniedErrMsg
			changed = true
		}
	}
	hc.mu.Unlock()
	for _, p := range releasePorts {
		hc.host.releaseReversePortOwner(p, hc)
	}
	for _, ln := range toClose {
		_ = ln.Close()
	}
	if changed {
		hc.syncReverseListenersToCoord()
		hc.pushReverseStatus()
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
	hc.host.loopCoordinator().SyncListeners(hc.hostConnID, nil, 0)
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
		switch msgType {
		case fwdCtrlSyncReverse:
			var syncMsg fwdReverseSyncMsg
			if uErr := json.Unmarshal(payload, &syncMsg); uErr != nil {
				continue
			}
			hc.applyReverseRules(syncMsg.Rules)
			hc.pushReverseStatus()
		case fwdCtrlLoopProbe:
			var probe fwdLoopProbeMsg
			if uErr := json.Unmarshal(payload, &probe); uErr == nil {
				go hc.handleForwardLoopProbe(st, probe)
			}
		}
	}
}

func (hc *hostForwardConn) syncReverseListenersToCoord() {
	if hc == nil || hc.host == nil {
		return
	}
	var peerHostFP string
	if hc.host.trusted != nil {
		if rec, ok := hc.host.trusted.DynamicRecords()[NormalizeFingerprint(hc.clientFP)]; ok && rec.PeerHostFingerprint != "" {
			peerHostFP = NormalizeFingerprint(rec.PeerHostFingerprint)
		}
	}
	hc.mu.Lock()
	var edges []ForwardLoopListenerEdge
	if !hc.closed {
		for _, b := range hc.bindings {
			if b != nil && b.ln != nil && b.rule.Enabled {
				edges = append(edges, ForwardLoopListenerEdge{
					OwnerID:      hc.hostConnID,
					RuleID:       b.rule.ID,
					HopID:        b.hopID,
					Direction:    PortForwardReverse,
					ListenPort:   b.rule.RemotePort,
					TargetHost:   normalizeForwardTargetHost(b.rule.LocalHost),
					TargetPort:   b.rule.LocalPort,
					TargetPeerFP: peerHostFP,
				})
			}
		}
	}
	hc.mu.Unlock()
	hc.host.loopCoordinator().SyncListeners(hc.hostConnID, edges, 0)
}

func (hc *hostForwardConn) handleForwardLoopProbe(st *quic.Stream, probe fwdLoopProbeMsg) {
	if hc == nil || hc.host == nil || st == nil {
		return
	}
	detected, reason := hc.host.loopCoordinator().CheckProbeCycle(probe)
	resp := fwdLoopDetectedMsg{
		ProbeID:      probe.ProbeID,
		OriginRuleID: probe.OriginRuleID,
		Detected:     detected,
		Reason:       reason,
	}
	payload, err := json.Marshal(resp)
	if err != nil {
		return
	}
	hc.ctrlMu.Lock()
	_ = writeFramedPacket(st, fwdCtrlLoopDetected, payload)
	hc.ctrlMu.Unlock()
}

func (hc *hostForwardConn) markReverseRuleLoopBlocked(b *hostReverseBinding, reason string) {
	if hc == nil || b == nil {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = LoopDetectedErrMsg
	}
	var lnToClose net.Listener
	changed := false
	hc.mu.Lock()
	if cur := hc.bindings[b.rule.ID]; cur == b {
		if b.ln != nil {
			lnToClose = b.ln
			b.ln = nil
			changed = true
		}
		if b.errMsg != reason {
			b.errMsg = reason
			changed = true
		}
	}
	hc.mu.Unlock()
	if lnToClose != nil {
		hc.host.releaseReversePortOwner(b.rule.RemotePort, hc)
		_ = lnToClose.Close()
	}
	if changed {
		hc.syncReverseListenersToCoord()
		hc.pushReverseStatus()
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

	hc.mu.Lock()
	if hc.closed {
		hc.mu.Unlock()
		return
	}
	hc.lastRawRules = append([]PortForwardRule(nil), rawRules...)
	hc.hasLastRules = true
	hc.mu.Unlock()

	if len(desired) > 0 && hc.host != nil && !hc.host.canAccessFileOrPortForPeer(hc.clientFP) {
		// If a remote-control session is currently starting on this peer, allow a brief
		// grace window for streamTypeStreamCtrl / streamTypeTCP to register before rejecting.
		waitDeadline := time.NewTimer(1500 * time.Millisecond)
		pollTicker := time.NewTicker(40 * time.Millisecond)
		allowed := false
	waitLoop:
		for {
			if hc.host.canAccessFileOrPortForPeer(hc.clientFP) {
				allowed = true
				break
			}
			hc.mu.Lock()
			isClosed := hc.closed
			hc.mu.Unlock()
			if isClosed || (hc.conn != nil && hc.conn.Context().Err() != nil) {
				break
			}
			select {
			case <-hc.ctrlWakeCh:
			case <-pollTicker.C:
			case <-waitDeadline.C:
				break waitLoop
			}
		}
		waitDeadline.Stop()
		pollTicker.Stop()
		if !allowed && !hc.host.canAccessFileOrPortForPeer(hc.clientFP) {
			var toClose []net.Listener
			var releasePorts []int
			hc.mu.Lock()
			if hc.closed {
				hc.mu.Unlock()
				return
			}
			for id, b := range hc.bindings {
				if b != nil && b.ln != nil {
					toClose = append(toClose, b.ln)
					releasePorts = append(releasePorts, b.rule.RemotePort)
				}
				delete(hc.bindings, id)
			}
			for _, r := range norm {
				if r.Direction == PortForwardReverse && r.Enabled {
					hc.bindings[r.ID] = &hostReverseBinding{
						rule:   r,
						hopID:  hc.hostConnID + ":" + r.ID,
						errMsg: idleAccessDeniedErrMsg,
					}
				}
			}
			hc.mu.Unlock()
			for _, p := range releasePorts {
				hc.host.releaseReversePortOwner(p, hc)
			}
			for _, ln := range toClose {
				_ = ln.Close()
			}
			hc.syncReverseListenersToCoord()
			return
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
		if !ok || b.ln == nil || next.RemotePort != b.rule.RemotePort || next.LocalPort != b.rule.LocalPort ||
			normalizeForwardTargetHost(next.LocalHost) != normalizeForwardTargetHost(b.rule.LocalHost) {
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

		b := &hostReverseBinding{rule: r, hopID: hc.hostConnID + ":" + r.ID}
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
	hc.syncReverseListenersToCoord()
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
	var incomingHops []string
	if rem := tcpConn.RemoteAddr(); rem != nil {
		if remHost, _, splitErr := net.SplitHostPort(rem.String()); splitErr == nil && isLoopbackForwardHost(remHost) {
			if traced, found := hc.host.loopCoordinator().LookupInboundLoopbackTrace(
				canonicalLoopAddrKey(rem),
				canonicalLoopAddrKey(tcpConn.LocalAddr()),
				b.rule.RemotePort,
			); found {
				if containsHopID(traced, b.hopID) || len(traced) >= maxForwardLoopHops {
					_ = tcpConn.Close()
					hc.markReverseRuleLoopBlocked(b, LoopDetectedErrMsg)
					return
				}
				incomingHops = traced
			}
		}
	}
	nextHops := appendHopID(incomingHops, b.hopID)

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
		Hops:       nextHops,
	}
	if err := writeForwardOpenStream(st, hdr); err != nil {
		closeQUICStreamBothHalves(st)
		_ = tcpConn.Close()
		if isLoopDetectedError(err) {
			hc.markReverseRuleLoopBlocked(b, err.Error())
			return
		}
		log.Printf("[host] 反向端口转发 %d->%d 握手失败: %v", b.rule.RemotePort, b.rule.LocalPort, err)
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
	if len(openHdr.Hops) >= maxForwardLoopHops {
		_ = writeForwardOpenAck(stream, errors.New(LoopDetectedErrMsg))
		return
	}
	coord := h.loopCoordinator()
	isLoopTarget := isLoopbackForwardHost(openHdr.TargetHost)
	if isLoopTarget {
		if _, hit := coord.HasLocalListenerWithHop(openHdr.TargetPort, openHdr.Hops); hit {
			_ = writeForwardOpenAck(stream, errors.New(LoopDetectedErrMsg))
			return
		}
		coord.BeginPendingLoopbackDial(openHdr.TargetPort)
	}
	tcpConn, targetAddr, err := dialForwardTarget(openHdr.TargetHost, openHdr.TargetPort, 5*time.Second)
	var traceKey string
	if err == nil && isLoopTarget {
		traceKey = coord.RegisterOutboundLoopbackDial(
			canonicalLoopAddrKey(tcpConn.LocalAddr()),
			canonicalLoopAddrKey(tcpConn.RemoteAddr()),
			openHdr.TargetPort,
			openHdr.Hops,
		)
	}
	if isLoopTarget {
		coord.EndPendingLoopbackDial(openHdr.TargetPort)
	}
	if traceKey != "" {
		defer coord.RemoveOutboundLoopbackDial(traceKey)
	}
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
