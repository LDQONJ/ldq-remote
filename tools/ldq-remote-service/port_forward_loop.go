package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxForwardLoopHops           = 8
	maxSyncedClientListeners     = 128
	maxOutboundLoopTraces        = 1024
	outboundLoopTraceTTL         = 15 * time.Second
	syncedClientListenerTTL      = 35 * time.Second
	pendingLoopbackDialWaitLimit = 25 * time.Millisecond

	LoopDetectedErrPrefix = "检测到循环端口映射"
	LoopDetectedErrMsg    = LoopDetectedErrPrefix + "，已自动关闭"
)

// ForwardLoopListenerEdge describes one active local forward/reverse listener and its
// next-hop target so control-plane probes and runtime hop checks can detect cycles.
type ForwardLoopListenerEdge struct {
	OwnerID      string               `json:"ownerId"`
	RuleID       string               `json:"ruleId"`
	HopID        string               `json:"hopId"`
	Direction    PortForwardDirection `json:"direction"`
	ListenPort   int                  `json:"listenPort"`
	TargetHost   string               `json:"targetHost,omitempty"`
	TargetPort   int                  `json:"targetPort"`
	TargetPeerFP string               `json:"targetPeerFp,omitempty"`
}

type ForwardSyncListenersRequest struct {
	ClientID  string                    `json:"clientId"`
	Listeners []ForwardLoopListenerEdge `json:"listeners,omitempty"`
}

type ForwardLoopTraceRequest struct {
	Op         string   `json:"op"` // "begin_pending" | "register" | "end_pending" | "lookup"
	TargetPort int      `json:"targetPort,omitempty"`
	LocalAddr  string   `json:"localAddr,omitempty"`
	RemoteAddr string   `json:"remoteAddr,omitempty"`
	Hops       []string `json:"hops,omitempty"`
}

type ForwardLoopPipeResponse struct {
	LocalHostFP string   `json:"localHostFp,omitempty"`
	Found       bool     `json:"found,omitempty"`
	Hops        []string `json:"hops,omitempty"`
}

type fwdLoopHop struct {
	HostFP string `json:"hostFp,omitempty"`
	Port   int    `json:"port"`
	HopID  string `json:"hopId"`
}

type fwdLoopProbeMsg struct {
	ProbeID      string       `json:"probeId"`
	OriginRuleID string       `json:"originRuleId"`
	TargetHost   string       `json:"targetHost,omitempty"`
	TargetPort   int          `json:"targetPort"`
	Visited      []fwdLoopHop `json:"visited"`
}

type fwdLoopDetectedMsg struct {
	ProbeID      string `json:"probeId,omitempty"`
	OriginRuleID string `json:"originRuleId"`
	Detected     bool   `json:"detected"`
	Reason       string `json:"reason,omitempty"`
}

type listenerOwnerBucket struct {
	edges     []ForwardLoopListenerEdge
	expiresAt time.Time // zero means no expiry (in-process owner)
}

type outboundLoopTraceEntry struct {
	hops       []string
	targetPort int
	expiresAt  time.Time
}

// ForwardLoopCoordinator tracks active port-forwarding listeners and loopback outbound
// TCP connections on a single host machine so forwarding loops can be broken both at
// startup/sync time and at TCP dial/accept runtime.
type ForwardLoopCoordinator struct {
	mu            sync.Mutex
	signalMu      sync.Mutex
	waiters       []chan struct{}
	localHostFP   string
	listeners     map[string]listenerOwnerBucket
	pendingByPort map[int]int
	outbound      map[string]outboundLoopTraceEntry
	relayProbes   map[string]func(edge ForwardLoopListenerEdge, probe fwdLoopProbeMsg) (bool, string)
}

func NewForwardLoopCoordinator(localHostFP string) *ForwardLoopCoordinator {
	return &ForwardLoopCoordinator{
		localHostFP:   NormalizeFingerprint(localHostFP),
		listeners:     make(map[string]listenerOwnerBucket),
		pendingByPort: make(map[int]int),
		outbound:      make(map[string]outboundLoopTraceEntry),
	}
}

func newLoopTraceID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return prefix + "-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

func isLoopbackForwardHost(host string) bool {
	norm := normalizeForwardTargetHost(host)
	if norm == "" || strings.EqualFold(norm, "localhost") {
		return true
	}
	ip := net.ParseIP(norm)
	return ip != nil && ip.IsLoopback()
}

func canonicalLoopAddrKey(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	if ta, ok := addr.(*net.TCPAddr); ok && ta != nil {
		return canonicalHostPort(ta.IP, ta.Port)
	}
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr.String()))
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return canonicalHostPort(ip, port)
	}
	return net.JoinHostPort(strings.ToLower(strings.TrimSpace(host)), strconv.Itoa(port))
}

func canonicalLoopAddrString(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return canonicalHostPort(ip, port)
	}
	return net.JoinHostPort(strings.ToLower(strings.TrimSpace(host)), strconv.Itoa(port))
}

func canonicalHostPort(ip net.IP, port int) string {
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(port))
}

func makeLoopTracePairKey(localAddr, remoteAddr string) string {
	if localAddr == "" || remoteAddr == "" {
		return ""
	}
	return localAddr + "->" + remoteAddr
}

func containsHopID(hops []string, hopID string) bool {
	if hopID == "" {
		return false
	}
	for _, h := range hops {
		if h == hopID {
			return true
		}
	}
	return false
}

func appendHopID(hops []string, hopID string) []string {
	out := make([]string, 0, len(hops)+1)
	for _, h := range hops {
		if h != "" {
			out = append(out, h)
			if len(out) >= maxForwardLoopHops+1 {
				return out
			}
		}
	}
	if hopID != "" {
		out = append(out, hopID)
	}
	return out
}

func isLoopDetectedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, LoopDetectedErrPrefix) || strings.Contains(msg, "循环回环")
}

func formatLoopDetectedReason(listenPort, targetPort int) string {
	if listenPort > 0 && targetPort > 0 {
		return fmt.Sprintf("%s (%d ↔ %d)，已自动关闭", LoopDetectedErrPrefix, listenPort, targetPort)
	}

	return LoopDetectedErrMsg
}

func (c *ForwardLoopCoordinator) SetLocalHostFP(fp string) {
	if c == nil {
		return
	}
	norm := NormalizeFingerprint(fp)
	if norm == "" {
		return
	}
	c.mu.Lock()
	c.localHostFP = norm
	c.mu.Unlock()
}

func (c *ForwardLoopCoordinator) LocalHostFP() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.localHostFP
}

func (c *ForwardLoopCoordinator) RegisterRelayProbeHandler(ownerID string, fn func(edge ForwardLoopListenerEdge, probe fwdLoopProbeMsg) (bool, string)) {
	if c == nil || ownerID == "" || fn == nil {
		return
	}
	c.mu.Lock()
	if c.relayProbes == nil {
		c.relayProbes = make(map[string]func(edge ForwardLoopListenerEdge, probe fwdLoopProbeMsg) (bool, string))
	}
	c.relayProbes[ownerID] = fn
	c.mu.Unlock()
}

func (c *ForwardLoopCoordinator) UnregisterRelayProbeHandler(ownerID string) {
	if c == nil || ownerID == "" {
		return
	}
	c.mu.Lock()
	delete(c.relayProbes, ownerID)
	c.mu.Unlock()
}

func (c *ForwardLoopCoordinator) broadcastSignal() {
	c.signalMu.Lock()
	waiters := c.waiters
	c.waiters = nil
	c.signalMu.Unlock()
	for _, ch := range waiters {
		close(ch)
	}
}

func (c *ForwardLoopCoordinator) subscribeSignal() chan struct{} {
	ch := make(chan struct{})
	c.signalMu.Lock()
	c.waiters = append(c.waiters, ch)
	c.signalMu.Unlock()
	return ch
}

func (c *ForwardLoopCoordinator) unsubscribeSignal(ch chan struct{}) {
	c.signalMu.Lock()
	kept := c.waiters[:0]
	for _, item := range c.waiters {
		if item != ch {
			kept = append(kept, item)
		}
	}
	c.waiters = kept
	c.signalMu.Unlock()
}

func (c *ForwardLoopCoordinator) SyncListeners(ownerID string, edges []ForwardLoopListenerEdge, ttl time.Duration) {
	if c == nil || ownerID == "" {
		return
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listeners == nil {
		c.listeners = make(map[string]listenerOwnerBucket)
	}
	for k, b := range c.listeners {
		if !b.expiresAt.IsZero() && now.After(b.expiresAt) {
			delete(c.listeners, k)
		}
	}
	if len(edges) == 0 {
		delete(c.listeners, ownerID)
		return
	}
	if len(edges) > maxSyncedClientListeners {
		edges = edges[:maxSyncedClientListeners]
	}
	copied := make([]ForwardLoopListenerEdge, len(edges))
	for i, e := range edges {
		e.OwnerID = ownerID
		e.TargetPeerFP = NormalizeFingerprint(e.TargetPeerFP)
		e.TargetHost = normalizeForwardTargetHost(e.TargetHost)
		copied[i] = e
	}
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	c.listeners[ownerID] = listenerOwnerBucket{
		edges:     copied,
		expiresAt: exp,
	}
}

func (c *ForwardLoopCoordinator) snapshotListenersLocked(now time.Time) []ForwardLoopListenerEdge {
	var out []ForwardLoopListenerEdge
	for k, b := range c.listeners {
		if !b.expiresAt.IsZero() && now.After(b.expiresAt) {
			delete(c.listeners, k)
			continue
		}
		out = append(out, b.edges...)
	}
	return out
}

func (c *ForwardLoopCoordinator) HasLocalListenerWithHop(port int, hops []string) (ForwardLoopListenerEdge, bool) {
	if c == nil || port <= 0 || len(hops) == 0 {
		return ForwardLoopListenerEdge{}, false
	}
	now := time.Now()
	c.mu.Lock()
	edges := c.snapshotListenersLocked(now)
	c.mu.Unlock()
	for _, e := range edges {
		if e.ListenPort == port && containsHopID(hops, e.HopID) {
			return e, true
		}
	}
	return ForwardLoopListenerEdge{}, false
}

// CheckProbeCycle checks whether a control-plane loop probe targeting this machine's TargetHost:TargetPort
// hits any active LDQ forwarding listener that loops back to a previously visited hop.
func (c *ForwardLoopCoordinator) CheckProbeCycle(probe fwdLoopProbeMsg) (bool, string) {
	if c == nil || probe.TargetPort <= 0 || !isLoopbackForwardHost(probe.TargetHost) {
		return false, ""
	}
	if len(probe.Visited) >= maxForwardLoopHops {
		return true, LoopDetectedErrMsg
	}

	now := time.Now()
	c.mu.Lock()
	edges := c.snapshotListenersLocked(now)
	localFP := c.localHostFP
	relayMap := make(map[string]func(edge ForwardLoopListenerEdge, probe fwdLoopProbeMsg) (bool, string), len(c.relayProbes))
	for k, fn := range c.relayProbes {
		relayMap[k] = fn
	}
	c.mu.Unlock()

	for _, e := range edges {
		if e.ListenPort != probe.TargetPort {
			continue
		}
		for _, v := range probe.Visited {
			if v.HopID != "" && v.HopID == e.HopID {
				return true, formatLoopDetectedReason(v.Port, probe.TargetPort)
			}
			if e.TargetPeerFP != "" && v.HostFP != "" &&
				strings.EqualFold(e.TargetPeerFP, v.HostFP) &&
				isLoopbackForwardHost(e.TargetHost) &&
				e.TargetPort == v.Port {
				return true, formatLoopDetectedReason(v.Port, probe.TargetPort)
			}
		}
		relayFn := relayMap[e.OwnerID]
		if relayFn != nil && e.Direction == PortForwardForward && isLoopbackForwardHost(e.TargetHost) {
			nextVisited := make([]fwdLoopHop, len(probe.Visited), len(probe.Visited)+1)
			copy(nextVisited, probe.Visited)
			nextVisited = append(nextVisited, fwdLoopHop{
				HostFP: localFP,
				Port:   e.ListenPort,
				HopID:  e.HopID,
			})
			nextProbe := fwdLoopProbeMsg{
				ProbeID:      probe.ProbeID,
				OriginRuleID: probe.OriginRuleID,
				TargetHost:   e.TargetHost,
				TargetPort:   e.TargetPort,
				Visited:      nextVisited,
			}
			if cycle, reason := relayFn(e, nextProbe); cycle {
				return true, reason
			}
		}
	}
	return false, ""
}

// CheckLocalRuleSetCycle checks for direct cycles contained entirely inside this coordinator's
// synced listeners (for example, a profile that has forward A:8080->B:9000 AND reverse B:9000->A:8080).
func (c *ForwardLoopCoordinator) CheckLocalRuleSetCycle(rule PortForwardRule, hopID string, peerHostFP string) (bool, string) {
	if c == nil || !rule.Enabled {
		return false, ""
	}
	now := time.Now()
	c.mu.Lock()
	edges := c.snapshotListenersLocked(now)
	c.mu.Unlock()

	normPeer := NormalizeFingerprint(peerHostFP)
	if rule.Direction == PortForwardForward {
		if !isLoopbackForwardHost(rule.RemoteHost) {
			return false, ""
		}
		for _, e := range edges {
			if e.HopID == hopID {
				continue
			}
			if e.Direction == PortForwardReverse &&
				isLoopbackForwardHost(e.TargetHost) &&
				e.TargetPort == rule.LocalPort &&
				e.ListenPort == rule.RemotePort {
				if normPeer == "" || e.TargetPeerFP == "" || strings.EqualFold(normPeer, e.TargetPeerFP) {
					return true, formatLoopDetectedReason(rule.LocalPort, rule.RemotePort)
				}
			}
		}
		return false, ""
	}

	if !isLoopbackForwardHost(rule.LocalHost) {
		return false, ""
	}
	for _, e := range edges {
		if e.HopID == hopID {
			continue
		}
		if e.Direction == PortForwardForward &&
			isLoopbackForwardHost(e.TargetHost) &&
			e.ListenPort == rule.LocalPort &&
			e.TargetPort == rule.RemotePort {
			if normPeer == "" || e.TargetPeerFP == "" || strings.EqualFold(normPeer, e.TargetPeerFP) {
				return true, formatLoopDetectedReason(rule.LocalPort, rule.RemotePort)
			}
		}
	}
	return false, ""
}

func (c *ForwardLoopCoordinator) BeginPendingLoopbackDial(targetPort int) {
	if c == nil || targetPort <= 0 {
		return
	}
	c.mu.Lock()
	if c.pendingByPort == nil {
		c.pendingByPort = make(map[int]int)
	}
	c.pendingByPort[targetPort]++
	c.mu.Unlock()
}

func (c *ForwardLoopCoordinator) EndPendingLoopbackDial(targetPort int) {
	if c == nil || targetPort <= 0 {
		return
	}
	c.mu.Lock()
	if c.pendingByPort != nil {
		if cur := c.pendingByPort[targetPort]; cur <= 1 {
			delete(c.pendingByPort, targetPort)
		} else {
			c.pendingByPort[targetPort] = cur - 1
		}
	}
	c.mu.Unlock()
	c.broadcastSignal()
}

func (c *ForwardLoopCoordinator) RegisterOutboundLoopbackDial(localAddr, remoteAddr string, targetPort int, hops []string) string {
	if c == nil {
		return ""
	}
	normLocal := canonicalLoopAddrString(localAddr)
	normRemote := canonicalLoopAddrString(remoteAddr)
	key := makeLoopTracePairKey(normLocal, normRemote)
	if key == "" {
		return ""
	}
	now := time.Now()
	copiedHops := appendHopID(hops, "")

	c.mu.Lock()
	if c.outbound == nil {
		c.outbound = make(map[string]outboundLoopTraceEntry)
	}
	for k, ent := range c.outbound {
		if now.After(ent.expiresAt) {
			delete(c.outbound, k)
		}
	}
	if len(c.outbound) >= maxOutboundLoopTraces {
		for k := range c.outbound {
			delete(c.outbound, k)
			if len(c.outbound) < maxOutboundLoopTraces {
				break
			}
		}
	}
	c.outbound[key] = outboundLoopTraceEntry{
		hops:       copiedHops,
		targetPort: targetPort,
		expiresAt:  now.Add(outboundLoopTraceTTL),
	}
	c.mu.Unlock()
	c.broadcastSignal()
	return key
}

func (c *ForwardLoopCoordinator) RemoveOutboundLoopbackDial(key string) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	delete(c.outbound, key)
	c.mu.Unlock()
}

func (c *ForwardLoopCoordinator) LookupInboundLoopbackTrace(remoteAddr, localAddr string, targetPort int) ([]string, bool) {
	if c == nil {
		return nil, false
	}
	normRemote := canonicalLoopAddrString(remoteAddr)
	normLocal := canonicalLoopAddrString(localAddr)
	key := makeLoopTracePairKey(normRemote, normLocal)
	if key == "" {
		return nil, false
	}

	deadline := time.Now().Add(pendingLoopbackDialWaitLimit)
	for {
		now := time.Now()
		c.mu.Lock()
		ent, ok := c.outbound[key]
		if ok && !now.After(ent.expiresAt) {
			out := append([]string(nil), ent.hops...)
			c.mu.Unlock()
			return out, true
		}
		if ok {
			delete(c.outbound, key)
		}
		pending := c.pendingByPort[targetPort] > 0
		c.mu.Unlock()

		if !pending || !now.Before(deadline) {
			return nil, false
		}
		ch := c.subscribeSignal()
		// Re-check after subscribing so we never miss a concurrent broadcast.
		c.mu.Lock()
		ent, ok = c.outbound[key]
		stillPending := c.pendingByPort[targetPort] > 0
		c.mu.Unlock()
		if ok {
			c.unsubscribeSignal(ch)
			return append([]string(nil), ent.hops...), true
		}
		if !stillPending {
			c.unsubscribeSignal(ch)
			return nil, false
		}

		rem := time.Until(deadline)
		if rem <= 0 {
			c.unsubscribeSignal(ch)
			return nil, false
		}
		timer := time.NewTimer(rem)
		select {
		case <-ch:
			timer.Stop()
		case <-timer.C:
		}
		c.unsubscribeSignal(ch)
	}
}

var (
	processHostsMu sync.Mutex
	processHosts   []*ForwardLoopCoordinator
	processHostSeq atomic.Int32
)

func registerProcessHostLoopCoordinator(c *ForwardLoopCoordinator) {
	if c == nil {
		return
	}
	processHostsMu.Lock()
	processHosts = append(processHosts, c)
	processHostSeq.Store(int32(len(processHosts)))
	processHostsMu.Unlock()
}

func unregisterProcessHostLoopCoordinator(c *ForwardLoopCoordinator) {
	if c == nil {
		return
	}
	processHostsMu.Lock()
	kept := processHosts[:0]
	for _, item := range processHosts {
		if item != c {
			kept = append(kept, item)
		}
	}
	processHosts = kept
	processHostSeq.Store(int32(len(processHosts)))
	processHostsMu.Unlock()
}

func singleProcessHostLoopCoordinator() (*ForwardLoopCoordinator, bool) {
	processHostsMu.Lock()
	defer processHostsMu.Unlock()
	if len(processHosts) == 1 {
		return processHosts[0], true
	}
	return nil, false
}

// callDesktopLoopPipe invokes a short-lived local pipe call against the first reachable pipe name.
func callDesktopLoopPipe(pipeNames []string, req PipeRequest) (PipeResponse, bool) {
	for _, p := range pipeNames {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
		resp, err := CallControlPipe(ctx, trimmed, req)
		cancel()
		if err == nil && resp.OK {
			return resp, true
		}
	}
	return PipeResponse{}, false
}
