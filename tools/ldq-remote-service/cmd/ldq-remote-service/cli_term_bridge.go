package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func activeCLIBridgeCandidates(cc controllerContext) []string {
	var out []string
	if cc.Source == tunnel.ControllerSourceHeadless {
		if a := tunnel.HeadlessCLIBridgeAddr(); a != "" {
			out = append(out, a)
		}
		if a := tunnel.DesktopCLIBridgeAddr(); a != "" && a != tunnel.HeadlessCLIBridgeAddr() {
			out = append(out, a)
		}
	} else {
		if a := tunnel.DesktopCLIBridgeAddr(); a != "" {
			out = append(out, a)
		}
		if a := tunnel.HeadlessCLIBridgeAddr(); a != "" && a != tunnel.DesktopCLIBridgeAddr() {
			out = append(out, a)
		}
	}
	return out
}

func resolveActiveCLIBridge(ctx context.Context, cc controllerContext) (string, tunnel.DesktopCLIBridgeResponse, bool) {
	for _, addr := range activeCLIBridgeCandidates(cc) {
		pCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		resp, ok := tunnel.PingDesktopCLIBridgeAt(pCtx, addr)
		cancel()
		if ok {
			return addr, resp, true
		}
	}
	return "", tunnel.DesktopCLIBridgeResponse{}, false
}

type desktopBridgeTermStream struct {
	conn    io.ReadWriteCloser
	writeMu sync.Mutex
	events  chan tunnel.RemoteTerminalEvent
	closed  atomic.Bool
	closeCh chan struct{}
	info    tunnel.TerminalSessionInfo
}

func newDesktopBridgeTermStream(conn io.ReadWriteCloser, info tunnel.TerminalSessionInfo) *desktopBridgeTermStream {
	s := &desktopBridgeTermStream{
		conn:    conn,
		events:  make(chan tunnel.RemoteTerminalEvent, 256),
		closeCh: make(chan struct{}),
		info:    info,
	}
	go s.readLoop()
	return s
}

func (s *desktopBridgeTermStream) SessionInfo() tunnel.TerminalSessionInfo { return s.info }
func (s *desktopBridgeTermStream) Events() <-chan tunnel.RemoteTerminalEvent {
	return s.events
}

func (s *desktopBridgeTermStream) WriteInput(data []byte) error {
	if s == nil || len(data) == 0 || s.closed.Load() {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed.Load() {
		return io.ErrClosedPipe
	}
	return tunnel.WriteDesktopCLIFrame(s.conn, tunnel.DesktopCLIFrameInput, data)
}

func (s *desktopBridgeTermStream) Resize(cols, rows uint16) error {
	if s == nil || s.closed.Load() {
		return nil
	}
	var b [4]byte
	binary.LittleEndian.PutUint16(b[0:2], cols)
	binary.LittleEndian.PutUint16(b[2:4], rows)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed.Load() {
		return io.ErrClosedPipe
	}
	return tunnel.WriteDesktopCLIFrame(s.conn, tunnel.DesktopCLIFrameResize, b[:])
}

func (s *desktopBridgeTermStream) Kill() error {
	if s == nil {
		return nil
	}
	if s.closed.CompareAndSwap(false, true) {
		close(s.closeCh)
		s.writeMu.Lock()
		_ = tunnel.WriteDesktopCLIFrame(s.conn, tunnel.DesktopCLIFrameKill, nil)
		s.writeMu.Unlock()
		return s.conn.Close()
	}
	return nil
}

func (s *desktopBridgeTermStream) Detach() error {
	if s == nil {
		return nil
	}
	if s.closed.CompareAndSwap(false, true) {
		close(s.closeCh)
		s.writeMu.Lock()
		_ = tunnel.WriteDesktopCLIFrame(s.conn, tunnel.DesktopCLIFrameDetach, nil)
		s.writeMu.Unlock()
		return s.conn.Close()
	}
	return nil
}

func (s *desktopBridgeTermStream) push(ev tunnel.RemoteTerminalEvent) {
	select {
	case s.events <- ev:
	case <-s.closeCh:
	}
}

func (s *desktopBridgeTermStream) readLoop() {
	defer func() {
		s.closed.Store(true)
		close(s.events)
	}()
	for {
		msgType, payload, err := tunnel.ReadDesktopCLIFrame(s.conn)
		if err != nil {
			if !s.closed.Load() {
				s.push(tunnel.RemoteTerminalEvent{Kind: "closed", Err: err})
			}
			return
		}
		switch msgType {
		case tunnel.DesktopCLIFrameData:
			cp := make([]byte, len(payload))
			copy(cp, payload)
			s.push(tunnel.RemoteTerminalEvent{Kind: "data", Data: cp})
		case tunnel.DesktopCLIFrameTitle:
			s.push(tunnel.RemoteTerminalEvent{Kind: "title", Title: string(payload)})
		case tunnel.DesktopCLIFrameExit:
			code := 0
			if len(payload) >= 4 {
				code = int(int32(binary.LittleEndian.Uint32(payload[0:4])))
			}
			s.push(tunnel.RemoteTerminalEvent{Kind: "exit", ExitCode: code})
			return
		case tunnel.DesktopCLIFrameClosed:
			var closeErr error
			if msg := strings.TrimSpace(string(payload)); msg != "" {
				closeErr = errors.New(msg)
			}
			s.push(tunnel.RemoteTerminalEvent{Kind: "closed", Err: closeErr})
			return
		}
	}
}

type desktopBridgeTermBackend struct {
	addr      string
	peerName  string
	profileID string

	mu     sync.Mutex
	tunnel *tunnel.DesktopCLITunnelSummary
}

func (b *desktopBridgeTermBackend) bridgeAddr() string {
	if b.addr != "" {
		return b.addr
	}
	return tunnel.DesktopCLIBridgeAddr()
}

func (b *desktopBridgeTermBackend) setTunnelSummary(sum *tunnel.DesktopCLITunnelSummary) {
	if sum == nil {
		return
	}
	cp := *sum
	b.mu.Lock()
	b.tunnel = &cp
	b.mu.Unlock()
}

func (b *desktopBridgeTermBackend) currentSummary() *tunnel.DesktopCLITunnelSummary {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tunnel == nil {
		return nil
	}
	cp := *b.tunnel
	return &cp
}

func (b *desktopBridgeTermBackend) List(ctx context.Context) (tunnel.TerminalOpenResponse, error) {
	cCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	resp, err := tunnel.CallDesktopCLIBridgeAt(cCtx, b.bridgeAddr(), tunnel.DesktopCLIBridgeRequest{
		Action:    "term_list",
		ProfileID: b.profileID,
	})
	b.setTunnelSummary(resp.Tunnel)
	if err != nil {
		return tunnel.TerminalOpenResponse{}, err
	}
	if resp.TermResp == nil {
		return tunnel.TerminalOpenResponse{}, errors.New("未返回终端列表")
	}
	return *resp.TermResp, nil
}

func (b *desktopBridgeTermBackend) Open(ctx context.Context, req tunnel.TerminalOpenRequest) (tuiTermStream, tunnel.TerminalOpenResponse, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 28*time.Second)
	conn, err := tunnel.DialDesktopCLIBridgeAt(dialCtx, b.bridgeAddr())
	cancel()
	if err != nil {
		return nil, tunnel.TerminalOpenResponse{}, err
	}
	reqCopy := req
	if err := tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeRequest{
		Action:    "term_open",
		ProfileID: b.profileID,
		TermReq:   &reqCopy,
	}); err != nil {
		_ = conn.Close()
		return nil, tunnel.TerminalOpenResponse{}, err
	}
	var resp tunnel.DesktopCLIBridgeResponse
	if err := tunnel.ReadDesktopCLIJSON(conn, &resp); err != nil {
		_ = conn.Close()
		return nil, tunnel.TerminalOpenResponse{}, err
	}
	b.setTunnelSummary(resp.Tunnel)
	var termResp tunnel.TerminalOpenResponse
	if resp.TermResp != nil {
		termResp = *resp.TermResp
	}
	if !resp.OK || !termResp.OK || termResp.Session == nil {
		_ = conn.Close()
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = strings.TrimSpace(termResp.Error)
		}
		if msg == "" {
			msg = "打开远程终端失败"
		}
		return nil, termResp, errors.New(msg)
	}
	stream := newDesktopBridgeTermStream(conn, *termResp.Session)
	return stream, termResp, nil
}

func (b *desktopBridgeTermBackend) Kill(ctx context.Context, sessionID string) (tunnel.TerminalOpenResponse, error) {
	cCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := tunnel.CallDesktopCLIBridgeAt(cCtx, b.bridgeAddr(), tunnel.DesktopCLIBridgeRequest{
		Action:    "term_kill",
		ProfileID: b.profileID,
		SessionID: sessionID,
	})
	b.setTunnelSummary(resp.Tunnel)
	if err != nil {
		return tunnel.TerminalOpenResponse{}, err
	}
	if resp.TermResp == nil {
		return tunnel.TerminalOpenResponse{}, errors.New("未返回结果")
	}
	return *resp.TermResp, nil
}

func (b *desktopBridgeTermBackend) Rename(ctx context.Context, sessionID, title string) (tunnel.TerminalOpenResponse, error) {
	cCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := tunnel.CallDesktopCLIBridgeAt(cCtx, b.bridgeAddr(), tunnel.DesktopCLIBridgeRequest{
		Action:    "term_rename",
		ProfileID: b.profileID,
		SessionID: sessionID,
		Title:     title,
	})
	b.setTunnelSummary(resp.Tunnel)
	if err != nil {
		return tunnel.TerminalOpenResponse{}, err
	}
	if resp.TermResp == nil {
		return tunnel.TerminalOpenResponse{}, errors.New("未返回结果")
	}
	return *resp.TermResp, nil
}

func (b *desktopBridgeTermBackend) StatusBrief() (bool, string) {
	sum := b.currentSummary()
	if sum == nil || !sum.Connected {
		return false, "重连中"
	}
	rLbl := formatRouteLabelShort(sum.ActiveRoute)
	if rLbl == "" {
		rLbl = sum.ModeLabel
	}
	if sum.RttMs > 0 {
		return true, fmt.Sprintf("%s %.0fms", rLbl, sum.RttMs)
	}
	return true, rLbl
}

func (b *desktopBridgeTermBackend) IsHostUpdating() bool {
	return false
}

func (b *desktopBridgeTermBackend) Reconnect(ctx context.Context) error {
	_, err := b.List(ctx)
	return err
}

func (b *desktopBridgeTermBackend) IsLocal() bool        { return false }
func (b *desktopBridgeTermBackend) DisplayName() string  { return b.peerName }
func (b *desktopBridgeTermBackend) ReattachCmdHint() string {
	return "ldq term " + quoteShellArg(b.peerName)
}

func runForwardViaBridge(ctx context.Context, bridgeAddr string, peer tunnel.HeadlessPeerProfile, rules []tunnel.PortForwardRule) bool {
	dialCtx, cancel := context.WithTimeout(ctx, 28*time.Second)
	conn, err := tunnel.DialDesktopCLIBridgeAt(dialCtx, bridgeAddr)
	cancel()
	if err != nil {
		return false
	}
	defer conn.Close()

	if err := tunnel.WriteDesktopCLIJSON(conn, 0x01, tunnel.DesktopCLIBridgeRequest{
		Action:    "forward_run",
		ProfileID: peer.ID,
		Rules:     rules,
	}); err != nil {
		return false
	}
	var resp tunnel.DesktopCLIBridgeResponse
	if err := tunnel.ReadDesktopCLIJSON(conn, &resp); err != nil {
		return false
	}
	if !resp.OK {
		if strings.Contains(resp.Error, "未知桌面端桥接动作") || strings.Contains(resp.Error, "未知桥接动作") {
			return false
		}
		log.Fatalf("启动共享端口映射失败: %s", resp.Error)
	}

	modeLbl := "已连接"
	rttMs := 0.0
	if resp.Tunnel != nil {
		if resp.Tunnel.ModeLabel != "" {
			modeLbl = resp.Tunnel.ModeLabel
		}
		rttMs = resp.Tunnel.RttMs
	}
	fmt.Fprintf(os.Stderr, "✅ 已连接「%s」(%s", peer.Name, modeLbl)
	if rttMs > 0 {
		fmt.Fprintf(os.Stderr, ", %.0fms", rttMs)
	}
	fmt.Fprintln(os.Stderr, ")，按 Ctrl+C 停止端口映射:")
	for _, r := range rules {
		dirLbl := "正向"
		if r.Direction == tunnel.PortForwardReverse {
			dirLbl = "反向"
		}
		fmt.Fprintf(os.Stderr, "   [%s] %s\n", dirLbl, formatRuleEndpoint(r))
	}

	warnedErrs := make(map[string]string)
	printWarnings := func(revUnsup bool, statuses []tunnel.PortForwardRuleStatus) {
		if revUnsup && warnedErrs["__rev__"] == "" {
			warnedErrs["__rev__"] = "1"
			fmt.Fprintln(os.Stderr, "⚠️ 对端版本暂不支持反向端口映射")
		}
		for _, rs := range statuses {
			if rs.Error != "" && warnedErrs[rs.RuleID] != rs.Error {
				warnedErrs[rs.RuleID] = rs.Error
				fmt.Fprintf(os.Stderr, "⚠️ 规则 %s 异常: %s\n", rs.RuleID, rs.Error)
			}
		}
	}
	printWarnings(resp.ReverseForwardUnsupported, resp.Statuses)

	evCh := make(chan tunnel.DesktopCLIForwardRunEvent, 16)
	errCh := make(chan error, 1)
	go func() {
		for {
			msgType, payload, rErr := tunnel.ReadDesktopCLIFrame(conn)
			if rErr != nil {
				errCh <- rErr
				return
			}
			if msgType != tunnel.DesktopCLIFrameForwardStatus {
				continue
			}
			var ev tunnel.DesktopCLIForwardRunEvent
			if json.Unmarshal(payload, &ev) == nil {
				select {
				case evCh <- ev:
				default:
				}
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			_ = tunnel.WriteDesktopCLIFrame(conn, tunnel.DesktopCLIFrameDetach, nil)
			fmt.Fprintln(os.Stderr, "\n已停止前台端口映射。")
			return true
		case ev := <-evCh:
			if !ev.Connected {
				msg := ev.Error
				if msg == "" {
					msg = "共享隧道连接已断开"
				}
				log.Fatalf("端口映射中断: %s", msg)
			}
			printWarnings(ev.ReverseForwardUnsupported, ev.Statuses)
		case rErr := <-errCh:
			log.Fatalf("端口映射连接已断开: %v", rErr)
		}
	}
}
