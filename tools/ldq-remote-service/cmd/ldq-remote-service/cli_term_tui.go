package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/charmbracelet/x/term"
)

type tuiTermStream interface {
	SessionInfo() tunnel.TerminalSessionInfo
	Events() <-chan tunnel.RemoteTerminalEvent
	WriteInput(data []byte) error
	Resize(cols, rows uint16) error
	Kill() error
	Detach() error
}

type tuiTermBackend interface {
	List(ctx context.Context) (tunnel.TerminalOpenResponse, error)
	Open(ctx context.Context, req tunnel.TerminalOpenRequest) (tuiTermStream, tunnel.TerminalOpenResponse, error)
	Kill(ctx context.Context, sessionID string) (tunnel.TerminalOpenResponse, error)
	Rename(ctx context.Context, sessionID, title string) (tunnel.TerminalOpenResponse, error)
	StatusBrief() (connected bool, routeBrief string)
	IsHostUpdating() bool
	Reconnect(ctx context.Context) error
	IsLocal() bool
	DisplayName() string
	ReattachCmdHint() string
}

type remoteTermBackend struct {
	peerName string
	cfg      tunnel.ClientConfig
	mu       sync.RWMutex
	reconnMu sync.Mutex
	sess     *tunnel.ClientSession
}

func (b *remoteTermBackend) currentSession() *tunnel.ClientSession {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.sess
}

func (b *remoteTermBackend) Close() {
	b.mu.Lock()
	s := b.sess
	b.sess = nil
	b.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func (b *remoteTermBackend) List(ctx context.Context) (tunnel.TerminalOpenResponse, error) {
	s := b.currentSession()
	if s == nil {
		return tunnel.TerminalOpenResponse{}, fmt.Errorf("未连接")
	}
	return tunnel.ListRemoteTerminals(ctx, s.QUICConn())
}

func (b *remoteTermBackend) Open(ctx context.Context, req tunnel.TerminalOpenRequest) (tuiTermStream, tunnel.TerminalOpenResponse, error) {
	s := b.currentSession()
	if s == nil {
		return nil, tunnel.TerminalOpenResponse{}, fmt.Errorf("未连接")
	}
	cli, resp, err := tunnel.OpenRemoteTerminal(ctx, s.QUICConn(), req)
	if err != nil {
		return nil, resp, err
	}
	return cli, resp, nil
}

func (b *remoteTermBackend) Kill(ctx context.Context, sessionID string) (tunnel.TerminalOpenResponse, error) {
	s := b.currentSession()
	if s == nil {
		return tunnel.TerminalOpenResponse{}, fmt.Errorf("未连接")
	}
	return tunnel.KillRemoteTerminal(ctx, s.QUICConn(), sessionID)
}

func (b *remoteTermBackend) Rename(ctx context.Context, sessionID, title string) (tunnel.TerminalOpenResponse, error) {
	s := b.currentSession()
	if s == nil {
		return tunnel.TerminalOpenResponse{}, fmt.Errorf("未连接")
	}
	return tunnel.RenameRemoteTerminal(ctx, s.QUICConn(), sessionID, title)
}

func (b *remoteTermBackend) StatusBrief() (bool, string) {
	s := b.currentSession()
	if s == nil {
		return false, "已断开"
	}
	st := s.Status()
	if !st.Connected {
		if s.IsHostUpdating() {
			return false, "更新中"
		}
		return false, "已断开"
	}
	rLbl := formatRouteLabelShort(st.ActiveRoute)
	if rLbl == "" {
		rLbl = st.ModeLabel
	}
	if st.RttMs > 0 {
		return true, fmt.Sprintf("%s %.0fms", rLbl, st.RttMs)
	}
	return true, rLbl
}

func (b *remoteTermBackend) IsHostUpdating() bool {
	s := b.currentSession()
	return s != nil && s.IsHostUpdating()
}

func (b *remoteTermBackend) Reconnect(ctx context.Context) error {
	b.reconnMu.Lock()
	defer b.reconnMu.Unlock()

	if cur := b.currentSession(); cur != nil && cur.Status().Connected && !cur.IsHostUpdating() {
		return nil
	}
	b.Close()
	cfg := b.cfg
	cfg.MaxTotalTimeout = 20 * time.Second
	next, err := tunnel.StartClient(ctx, cfg)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.sess = next
	b.mu.Unlock()
	return nil
}

func (b *remoteTermBackend) IsLocal() bool       { return false }
func (b *remoteTermBackend) DisplayName() string { return b.peerName }
func (b *remoteTermBackend) ReattachCmdHint() string {
	return "ldq term " + quoteShellArg(b.peerName)
}

type localTermBackend struct {
	hostName string
}

func newLocalTermBackend() *localTermBackend {
	name := strings.TrimSpace(tunnel.DefaultHostDisplayName())
	if name == "" {
		name = "本机"
	}
	return &localTermBackend{hostName: name}
}

func (b *localTermBackend) List(ctx context.Context) (tunnel.TerminalOpenResponse, error) {
	return tunnel.ListLocalTerminals(ctx)
}

func (b *localTermBackend) Open(ctx context.Context, req tunnel.TerminalOpenRequest) (tuiTermStream, tunnel.TerminalOpenResponse, error) {
	cli, resp, err := tunnel.OpenLocalTerminal(ctx, req)
	if err != nil {
		return nil, resp, err
	}
	return cli, resp, nil
}

func (b *localTermBackend) Kill(ctx context.Context, sessionID string) (tunnel.TerminalOpenResponse, error) {
	return tunnel.KillLocalTerminal(ctx, sessionID)
}

func (b *localTermBackend) Rename(ctx context.Context, sessionID, title string) (tunnel.TerminalOpenResponse, error) {
	return tunnel.RenameLocalTerminal(ctx, sessionID, title)
}

func (b *localTermBackend) StatusBrief() (bool, string) { return true, "本机" }
func (b *localTermBackend) IsHostUpdating() bool          { return false }
func (b *localTermBackend) Reconnect(context.Context) error { return nil }
func (b *localTermBackend) IsLocal() bool                 { return true }
func (b *localTermBackend) DisplayName() string         { return b.hostName }
func (b *localTermBackend) ReattachCmdHint() string     { return "ldq term" }

type termTUIOptions struct {
	PeerName       string
	Backend        tuiTermBackend
	HostOS         string
	Shells         []tunnel.TerminalShellOption
	InitialList    []tunnel.TerminalSessionInfo
	AttachID       string
	ForceNew       bool
	RequestedShell string
	ReqElevated    *bool
	Username       string
	Password       string
	Domain         string
	DisableDetach  bool
}

type tuiEventKind int

const (
	tuiEvStdin tuiEventKind = iota
	tuiEvStdinEOF
	tuiEvTabData
	tuiEvResize
	tuiEvAsync
)

type tuiEvent struct {
	kind      tuiEventKind
	data      []byte
	sessionID string
	tabEv     tunnel.RemoteTerminalEvent
	cols      int
	rows      int
	fn        func(*termTUI)
}

type termTUI struct {
	ctx    context.Context
	cancel context.CancelFunc

	peerName        string
	backend         tuiTermBackend
	isLocal         bool
	hostOS          string
	availableShells []tunnel.TerminalShellOption
	savedUser       string
	savedPass       string
	savedDomain     string
	reqElevated     *bool
	disableDetach   bool

	width           int
	height          int
	tabs            []*tuiTab
	activeIdx       int
	killedIDs          map[string]time.Time
	tunnelConnected    bool
	routeBrief         string
	hostUpdatingActive bool

	prefixArmed bool
	modal       tuiModalKind

	pickerIdx      int
	pickerElevated bool

	renameSessionID string
	renameBuf       []rune
	renameCursor    int

	toastMsg   string
	toastIsErr bool
	toastUntil time.Time

	parser    tuiInputParser
	prevFrame *tuiRenderedFrame
	dirty     bool
	quit      bool
	exitMsg   string

	evCh chan tuiEvent
}

func runTermTUI(parentCtx context.Context, opts termTUIOptions) error {
	stdinFd := os.Stdin.Fd()
	stdoutFd := os.Stdout.Fd()
	w, h := 120, 30
	if tw, th, err := term.GetSize(stdoutFd); err == nil && tw > 0 && th > 0 {
		w, h = tw, th
	} else if tw, th, err := term.GetSize(stdinFd); err == nil && tw > 0 && th > 0 {
		w, h = tw, th
	}
	if w < 20 {
		w = 20
	}
	if h < 5 {
		h = 5
	}
	paneW := uint16(w)
	paneH := uint16(h - 1)

	uiCtx, uiCancel := context.WithCancel(parentCtx)
	defer uiCancel()

	ui := &termTUI{
		ctx:             uiCtx,
		cancel:          uiCancel,
		peerName:        opts.PeerName,
		backend:         opts.Backend,
		isLocal:         opts.Backend != nil && opts.Backend.IsLocal(),
		hostOS:          opts.HostOS,
		availableShells: append([]tunnel.TerminalShellOption(nil), opts.Shells...),
		savedUser:       opts.Username,
		savedPass:       opts.Password,
		savedDomain:     opts.Domain,
		reqElevated:     opts.ReqElevated,
		disableDetach:   opts.DisableDetach,
		width:           w,
		height:          h,
		killedIDs:       make(map[string]time.Time),
		tunnelConnected: true,
		evCh:            make(chan tuiEvent, 256),
	}
	ui.refreshTunnelStatus()

	// Determine default elevation preference for Shell Picker.
	if opts.ReqElevated != nil {
		ui.pickerElevated = *opts.ReqElevated
	} else if ui.isLocal {
		ui.pickerElevated = runtime.GOOS == "windows" || os.Geteuid() == 0
	} else {
		ui.pickerElevated = strings.EqualFold(opts.HostOS, "windows")
	}

	clientName := tunnel.DefaultHostDisplayName()
	if ui.isLocal {
		clientName = "本机终端"
	}

	// Step 1: Attach all existing running sessions so we restore the exact tab bar.
	var runningInfos []tunnel.TerminalSessionInfo
	for _, s := range opts.InitialList {
		if strings.EqualFold(s.State, "running") {
			runningInfos = append(runningInfos, s)
		}
	}

	focusSessionID := ""
	if strings.TrimSpace(opts.AttachID) != "" {
		resolved, err := resolveRemoteTerminalSessionID(opts.InitialList, opts.AttachID)
		if err != nil {
			return err
		}
		focusSessionID = resolved
	}

	for _, info := range runningInfos {
		cli, resp, err := ui.backend.Open(uiCtx, tunnel.TerminalOpenRequest{
			Action:     "attach",
			SessionID:  info.SessionID,
			Cols:       paneW,
			Rows:       paneH,
			ClientName: clientName,
		})
		if err != nil {
			continue
		}
		if len(resp.AvailableShells) > 0 && len(ui.availableShells) == 0 {
			ui.availableShells = append([]tunnel.TerminalShellOption(nil), resp.AvailableShells...)
		}
		tab := newTUITab(cli.SessionInfo(), cli, int(paneW), int(paneH))
		ui.tabs = append(ui.tabs, tab)
		ui.startTabForwarder(tab)
	}

	// If explicit -attach targeted a session that wasn't already attached above, attach it now.
	if focusSessionID != "" && ui.findTabIndex(focusSessionID) < 0 {
		cli, resp, err := ui.backend.Open(uiCtx, tunnel.TerminalOpenRequest{
			Action:     "attach",
			SessionID:  focusSessionID,
			Cols:       paneW,
			Rows:       paneH,
			ClientName: clientName,
		})
		if err != nil {
			ui.closeAllTabs()
			return fmt.Errorf("接入终端会话 %s 失败: %w", focusSessionID, err)
		}
		if len(resp.AvailableShells) > 0 && len(ui.availableShells) == 0 {
			ui.availableShells = append([]tunnel.TerminalShellOption(nil), resp.AvailableShells...)
		}
		tab := newTUITab(cli.SessionInfo(), cli, int(paneW), int(paneH))
		ui.tabs = append(ui.tabs, tab)
		ui.startTabForwarder(tab)
	}

	needCreateInitial := len(ui.tabs) == 0 || opts.ForceNew || (strings.TrimSpace(opts.RequestedShell) != "" && focusSessionID == "")
	if needCreateInitial {
		openReq := tunnel.TerminalOpenRequest{
			Action:     "create",
			Shell:      strings.TrimSpace(opts.RequestedShell),
			Cols:       paneW,
			Rows:       paneH,
			Elevated:   opts.ReqElevated,
			Username:   ui.savedUser,
			Password:   ui.savedPass,
			Domain:     ui.savedDomain,
			ClientName: clientName,
		}
		cli, initResp, openErr := ui.backend.Open(uiCtx, openReq)
		if openErr != nil && (initResp.NeedsLogon || initResp.ErrorCode == tunnel.TerminalErrCodeAuthRequired) {
			u, pw, pErr := promptRemoteTerminalCredentials(openReq.Username, initResp.DefaultUser)
			if pErr != nil {
				ui.closeAllTabs()
				return fmt.Errorf("已取消登录凭据输入: %w", pErr)
			}
			ui.savedUser = u
			ui.savedPass = pw
			openReq.Username = u
			openReq.Password = pw
			openReq.ForceLogon = true
			cli, initResp, openErr = ui.backend.Open(uiCtx, openReq)
		}
		if openErr != nil {
			if len(ui.tabs) == 0 {
				ui.closeAllTabs()
				return fmt.Errorf("打开「%s」终端失败: %w", opts.PeerName, openErr)
			}
			ui.setToast("新建标签失败: "+openErr.Error(), true)
		} else {
			if len(initResp.AvailableShells) > 0 {
				ui.availableShells = append([]tunnel.TerminalShellOption(nil), initResp.AvailableShells...)
			}
			if initResp.HostOS != "" {
				ui.hostOS = initResp.HostOS
			}
			tab := newTUITab(cli.SessionInfo(), cli, int(paneW), int(paneH))
			ui.tabs = append(ui.tabs, tab)
			ui.startTabForwarder(tab)
			focusSessionID = tab.sessionID
		}
	}

	// Pick initial active tab index.
	if focusSessionID != "" {
		if idx := ui.findTabIndex(focusSessionID); idx >= 0 {
			ui.activeIdx = idx
		}
	} else if len(ui.tabs) > 0 {
		// Focus the most recently active running tab when restoring existing tabs.
		bestIdx := 0
		var bestTs int64
		for _, info := range runningInfos {
			if info.LastActiveMs > bestTs {
				if idx := ui.findTabIndex(info.SessionID); idx >= 0 {
					bestTs = info.LastActiveMs
					bestIdx = idx
				}
			}
		}
		ui.activeIdx = bestIdx
	}

	// Step 2: Enter raw mode + enable VT (Windows conhost) + alt-screen + SGR mouse + bracketed paste.
	prevState, err := term.MakeRaw(stdinFd)
	if err != nil {
		ui.closeAllTabs()
		return fmt.Errorf("切换终端原始模式失败: %w", err)
	}
	restoreVT := enableTerminalVT(stdinFd, stdoutFd)
	cleaned := false
	cleanupTTY := func() {
		if cleaned {
			return
		}
		cleaned = true
		_, _ = os.Stdout.WriteString(
			"\x1b[?2026l\x1b[0m\x1b[?1006l\x1b[?1003l\x1b[?1002l\x1b[?1000l\x1b[?2004l\x1b[?1004l\x1b[?1l\x1b[?1049l\x1b[0 q\x1b[?25h",
		)
		restoreVT()
		_ = term.Restore(stdinFd, prevState)
	}
	defer func() {
		ui.closeAllTabs()
		cleanupTTY()
		if ui.exitMsg != "" {
			fmt.Fprintln(os.Stderr, ui.exitMsg)
		}
	}()

	_, _ = os.Stdout.WriteString("\x1b[?1049h\x1b[?2004h\x1b[?1000h\x1b[?1002h\x1b[?1006h\x1b[2J\x1b[H\x1b[0 q")

	stopResize := watchTerminalResize(uiCtx, stdoutFd, stdinFd, func(c, r uint16) {
		select {
		case ui.evCh <- tuiEvent{kind: tuiEvResize, cols: int(c), rows: int(r)}:
		default:
		}
	})
	defer stopResize()

	// Stdin reader goroutine.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rErr := os.Stdin.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case ui.evCh <- tuiEvent{kind: tuiEvStdin, data: cp}:
				case <-uiCtx.Done():
					return
				}
			}
			if rErr != nil {
				if rErr == io.EOF {
					select {
					case ui.evCh <- tuiEvent{kind: tuiEvStdinEOF}:
					case <-uiCtx.Done():
					}
				}
				return
			}
		}
	}()

	// Ensure active tab takes over PTY dimensions immediately.
	if act := ui.activeTab(); act != nil && act.cli != nil {
		_ = act.cli.Resize(paneW, paneH)
		act.lastSentCols = paneW
		act.lastSentRows = paneH
	}

	ui.dirty = true
	ui.renderNow()
	ui.runLoop()
	return nil
}

func (ui *termTUI) activeTab() *tuiTab {
	if ui.activeIdx < 0 || ui.activeIdx >= len(ui.tabs) {
		return nil
	}
	return ui.tabs[ui.activeIdx]
}

func (ui *termTUI) findTabIndex(sessionID string) int {
	for i, t := range ui.tabs {
		if strings.EqualFold(t.sessionID, sessionID) {
			return i
		}
	}
	return -1
}

func (ui *termTUI) closeAllTabs() {
	for _, t := range ui.tabs {
		t.closeLocal()
	}
	ui.tabs = nil
}

func (ui *termTUI) setToast(msg string, isErr bool) {
	ui.toastMsg = msg
	ui.toastIsErr = isErr
	ui.toastUntil = time.Now().Add(2600 * time.Millisecond)
	ui.dirty = true
}

func (ui *termTUI) refreshTunnelStatus() {
	if ui.backend == nil {
		ui.tunnelConnected = false
		ui.routeBrief = "未连接"
		return
	}
	ui.tunnelConnected, ui.routeBrief = ui.backend.StatusBrief()
}

func (ui *termTUI) startTabForwarder(tab *tuiTab) {
	if tab == nil || tab.cli == nil {
		return
	}
	sid := tab.sessionID
	ch := tab.cli.Events()
	go func() {
		for ev := range ch {
			if len(ev.Data) > 0 {
				cp := make([]byte, len(ev.Data))
				copy(cp, ev.Data)
				ev.Data = cp
			}
			select {
			case ui.evCh <- tuiEvent{kind: tuiEvTabData, sessionID: sid, tabEv: ev}:
			case <-ui.ctx.Done():
				return
			}
		}
	}()
}

func (ui *termTUI) renderNow() {
	if ui.quit {
		return
	}
	next := ui.buildFrame()
	diff := renderTUIFrameDiff(ui.prevFrame, next)
	ui.prevFrame = next
	ui.dirty = false
	if len(diff) > 0 {
		_, _ = os.Stdout.Write(diff)
	}
}

func (ui *termTUI) runLoop() {
	renderTicker := time.NewTicker(16 * time.Millisecond)
	defer renderTicker.Stop()

	statusTicker := time.NewTicker(3 * time.Second)
	defer statusTicker.Stop()

	syncTicker := time.NewTicker(6 * time.Second)
	defer syncTicker.Stop()

	escTimer := time.NewTimer(time.Hour)
	if !escTimer.Stop() {
		<-escTimer.C
	}
	defer escTimer.Stop()
	escTimerActive := false

	armEscTimer := func() {
		if ui.parser.HasPending() {
			if !escTimerActive {
				escTimer.Reset(25 * time.Millisecond)
				escTimerActive = true
			}
		} else if escTimerActive {
			if !escTimer.Stop() {
				select {
				case <-escTimer.C:
				default:
				}
			}
			escTimerActive = false
		}
	}

	for !ui.quit {
		select {
		case <-ui.ctx.Done():
			ui.detachAndQuit("已断开远程终端连接。")
			return

		case <-escTimer.C:
			escTimerActive = false
			for _, inEv := range ui.parser.FlushPending() {
				ui.handleInputEvent(inEv)
			}
			if ui.dirty {
				ui.renderNow()
			}

		case <-renderTicker.C:
			if ui.toastMsg != "" && !time.Now().Before(ui.toastUntil) {
				ui.toastMsg = ""
				ui.dirty = true
			}
			if ui.dirty {
				ui.renderNow()
			}

		case <-statusTicker.C:
			prevBrief := ui.routeBrief
			prevConn := ui.tunnelConnected
			ui.refreshTunnelStatus()
			if ui.routeBrief != prevBrief || ui.tunnelConnected != prevConn {
				ui.dirty = true
			}

		case <-syncTicker.C:
			ui.triggerRemoteTabSync(false)

		case ev := <-ui.evCh:
			switch ev.kind {
			case tuiEvStdin:
				inEvents := ui.parser.Feed(ev.data)
				armEscTimer()
				for _, inEv := range inEvents {
					ui.handleInputEvent(inEv)
					if ui.quit {
						return
					}
				}
				if ui.dirty {
					ui.renderNow()
				}

			case tuiEvStdinEOF:
				ui.detachAndQuit("")
				return

			case tuiEvTabData:
				ui.handleTabEvent(ev.sessionID, ev.tabEv)

			case tuiEvResize:
				ui.handleResize(ev.cols, ev.rows)
				if ui.dirty {
					ui.renderNow()
				}

			case tuiEvAsync:
				if ev.fn != nil {
					ev.fn(ui)
				}
				if ui.dirty {
					ui.renderNow()
				}
			}
		}
	}
}

func (ui *termTUI) handleTabEvent(sessionID string, ev tunnel.RemoteTerminalEvent) {
	idx := ui.findTabIndex(sessionID)
	if idx < 0 {
		return
	}
	tab := ui.tabs[idx]
	switch ev.Kind {
	case "data":
		if len(ev.Data) > 0 && tab.emu != nil {
			clean := normalizeLegacyDefaultCursorSeq(ev.Data)
			prevSb := tab.emu.ScrollbackLen()
			_, _ = tab.emu.Write(clean)
			// If the remote explicitly reset DECSCUSR to 0 (e.g. exiting vim), restore terminal default cursor shape.
			if idxReset := lastCursorResetIndex(clean); idxReset >= 0 && !hasExplicitCursorStyleAfter(clean[idxReset+4:]) {
				tab.modes.cursorStyleExplicit = false
			}
			// Keep user's scrollback viewport pinned if they are currently reading history.
			if tab.scrollOffset > 0 && !tab.emu.IsAltScreen() {
				if delta := tab.emu.ScrollbackLen() - prevSb; delta > 0 {
					tab.scrollOffset += delta
					tab.clampScroll()
				}
			}
			if idx == ui.activeIdx {
				ui.dirty = true
			} else if !tab.hasUnread {
				tab.hasUnread = true
				ui.dirty = true
			}
		}
	case "title":
		if !tab.customTitle && strings.TrimSpace(ev.Title) != "" && ev.Title != tab.title {
			tab.title = strings.TrimSpace(ev.Title)
			ui.dirty = true
		}
	case "exit":
		tab.state = "exited"
		tab.exitCode = ev.ExitCode
		if tab.cli != nil {
			_ = tab.cli.Detach()
			tab.cli = nil
		}
		ui.dirty = true
	case "closed":
		if tab.state == "running" {
			tab.state = "disconnected"
			tab.cli = nil
			isUpdating := !ui.isLocal && (ui.backend.IsHostUpdating() || tunnel.IsHostUpdatingError(ev.Err))
			if isUpdating {
				tab.errMsg = "对端正在更新，等待自动重连..."
				ui.refreshTunnelStatus()
				ui.dirty = true
				ui.scheduleHostUpdatingReconnect()
				return
			}
			if ev.Err != nil {
				tab.errMsg = ev.Err.Error()
			} else {
				tab.errMsg = "连接关闭"
			}
			ui.refreshTunnelStatus()
			ui.dirty = true
		}
	}
}

func lastCursorResetIndex(data []byte) int {
	a := bytes.LastIndex(data, []byte("\x1b[0 q"))
	b := bytes.LastIndex(data, []byte("\x1b[ q"))
	if b > a {
		return b
	}
	return a
}

func hasExplicitCursorStyleAfter(tail []byte) bool {
	for _, seq := range [][]byte{
		[]byte("\x1b[1 q"), []byte("\x1b[2 q"),
		[]byte("\x1b[3 q"), []byte("\x1b[4 q"),
		[]byte("\x1b[5 q"), []byte("\x1b[6 q"),
	} {
		if bytes.Contains(tail, seq) {
			return true
		}
	}
	return false
}

func (ui *termTUI) handleResize(cols, rows int) {
	if cols < 20 {
		cols = 20
	}
	if rows < 5 {
		rows = 5
	}
	if cols == ui.width && rows == ui.height {
		return
	}
	ui.width = cols
	ui.height = rows
	paneW := cols
	paneH := rows - 1
	for _, t := range ui.tabs {
		if t.emu != nil {
			t.emu.Resize(paneW, paneH)
			t.clampScroll()
		}
		t.sel = nil
	}
	if act := ui.activeTab(); act != nil && act.cli != nil {
		_ = act.cli.Resize(uint16(paneW), uint16(paneH))
		act.lastSentCols = uint16(paneW)
		act.lastSentRows = uint16(paneH)
	}
	ui.prevFrame = nil // force full clean repaint
	ui.dirty = true
}

func (ui *termTUI) switchToTab(idx int) {
	if idx < 0 || idx >= len(ui.tabs) {
		return
	}
	ui.activeIdx = idx
	tab := ui.tabs[idx]
	tab.hasUnread = false
	paneW := uint16(max(20, ui.width))
	paneH := uint16(max(4, ui.height-1))
	if tab.cli != nil && (tab.lastSentCols != paneW || tab.lastSentRows != paneH) {
		_ = tab.cli.Resize(paneW, paneH)
		tab.lastSentCols = paneW
		tab.lastSentRows = paneH
	}
	ui.dirty = true
}

func (ui *termTUI) detachAndQuit(customMsg string) {
	runningCnt := 0
	for _, t := range ui.tabs {
		if t.state == "running" {
			runningCnt++
		}
	}
	if customMsg != "" {
		ui.exitMsg = customMsg
	} else if runningCnt > 0 {
		if ui.isLocal {
			ui.exitMsg = fmt.Sprintf("✅ 已分离本机终端「%s」（%d 个标签页仍在后台运行，随时执行 `ldq term` 恢复）",
				ui.peerName, runningCnt)
		} else {
			cmdHint := "ldq term " + quoteShellArg(ui.peerName)
			if ui.backend != nil {
				cmdHint = ui.backend.ReattachCmdHint()
			}
			ui.exitMsg = fmt.Sprintf("✅ 已分离远程终端「%s」（%d 个标签页仍在对端后台运行，随时执行 `%s` 恢复）",
				ui.peerName, runningCnt, cmdHint)
		}
	} else {
		if ui.isLocal {
			ui.exitMsg = fmt.Sprintf("已退出本机终端「%s」。", ui.peerName)
		} else {
			ui.exitMsg = fmt.Sprintf("已退出远程终端「%s」。", ui.peerName)
		}
	}
	ui.quit = true
}

func (ui *termTUI) pickerShellOptions() []tunnel.TerminalShellOption {
	if len(ui.availableShells) > 0 {
		return ui.availableShells
	}
	if strings.EqualFold(ui.hostOS, "windows") {
		return []tunnel.TerminalShellOption{
			{ID: "", Label: "默认 Shell (自动)"},
			{ID: "pwsh", Label: "PowerShell 7"},
			{ID: "powershell", Label: "Windows PowerShell"},
			{ID: "cmd", Label: "命令提示符 (CMD)"},
		}
	}
	return []tunnel.TerminalShellOption{
		{ID: "", Label: "默认 Shell"},
		{ID: "bash", Label: "Bash"},
		{ID: "zsh", Label: "Zsh"},
		{ID: "sh", Label: "POSIX sh"},
	}
}

func (ui *termTUI) openShellPicker() {
	ui.modal = tuiModalShellPicker
	ui.pickerIdx = 0
	ui.prefixArmed = false
	ui.dirty = true
}

func (ui *termTUI) openRenameModal() {
	tab := ui.activeTab()
	if tab == nil {
		return
	}
	ui.modal = tuiModalRename
	ui.renameSessionID = tab.sessionID
	ui.renameBuf = []rune(tab.title)
	ui.renameCursor = len(ui.renameBuf)
	ui.prefixArmed = false
	ui.dirty = true
}

func isTerminalSessionMissingError(resp tunnel.TerminalOpenResponse, err error) bool {
	code := strings.ToLower(strings.TrimSpace(resp.ErrorCode))
	if code == "not_found" || code == "session_not_found" || code == "exited" || code == "closed" {
		return true
	}
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "no such session") ||
		strings.Contains(msg, "不存在") ||
		strings.Contains(msg, "已结束") ||
		strings.Contains(msg, "已退出")
}

func (ui *termTUI) scheduleHostUpdatingReconnect() {
	if ui.isLocal || ui.hostUpdatingActive {
		return
	}
	ui.hostUpdatingActive = true
	ui.setToast("对端正在更新，将在恢复后自动重连...", false)
	go func() {
		const maxAttempts = 20
		// Wait briefly for the remote host to finish replacing binaries and restart.
		select {
		case <-ui.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		var lastErr error
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			if ui.ctx.Err() != nil {
				return
			}
			rCtx, rCancel := context.WithTimeout(ui.ctx, 12*time.Second)
			err := ui.backend.Reconnect(rCtx)
			rCancel()
			if err == nil {
				ui.postAsync(func(u *termTUI) {
					u.hostUpdatingActive = false
					u.refreshTunnelStatus()
					u.setToast("对端更新完成，正在恢复原终端会话...", false)
					for _, t := range u.tabs {
						if t.state == "disconnected" {
							u.reattachTabAsync(t.sessionID, false)
						}
					}
					u.triggerRemoteTabSync(false)
				})
				return
			}
			lastErr = err
			select {
			case <-ui.ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		ui.postAsync(func(u *termTUI) {
			u.hostUpdatingActive = false
			u.refreshTunnelStatus()
			msg := "对端更新后重连失败，按 Enter 重试"
			if lastErr != nil {
				msg = fmt.Sprintf("对端更新后重连失败 (%v)，按 Enter 重试", lastErr)
			}
			for _, t := range u.tabs {
				if t.state == "disconnected" {
					t.errMsg = msg
				}
			}
			u.setToast(msg, true)
		})
	}()
}

func (ui *termTUI) reattachTabAsync(sessionID string, allowFallbackCreate bool) {
	idx := ui.findTabIndex(sessionID)
	if idx < 0 {
		return
	}
	tab := ui.tabs[idx]
	if tab.reconnecting || tab.state == "running" {
		return
	}
	tab.reconnecting = true
	tab.errMsg = "正在重连原会话..."
	ui.dirty = true

	paneW := uint16(max(20, ui.width))
	paneH := uint16(max(4, ui.height-1))
	shellID := tab.shellID
	elevated := tab.elevated
	clientName := tunnel.DefaultHostDisplayName()
	if ui.isLocal {
		clientName = "本机终端"
	}

	go func() {
		if !ui.isLocal {
			connOK, _ := ui.backend.StatusBrief()
			if !connOK || ui.backend.IsHostUpdating() {
				rCtx, rCancel := context.WithTimeout(ui.ctx, 18*time.Second)
				rErr := ui.backend.Reconnect(rCtx)
				rCancel()
				if rErr != nil {
					ui.postAsync(func(u *termTUI) {
						u.refreshTunnelStatus()
						if ti := u.findTabIndex(sessionID); ti >= 0 {
							t := u.tabs[ti]
							t.reconnecting = false
							t.errMsg = "重连对端失败: " + rErr.Error()
						}
						u.setToast("重连失败: "+rErr.Error(), true)
					})
					return
				}
			}
		}

		oCtx, oCancel := context.WithTimeout(ui.ctx, 10*time.Second)
		cli, resp, err := ui.backend.Open(oCtx, tunnel.TerminalOpenRequest{
			Action:     "attach",
			SessionID:  sessionID,
			Cols:       paneW,
			Rows:       paneH,
			ClientName: clientName,
		})
		oCancel()

		ui.postAsync(func(u *termTUI) {
			u.refreshTunnelStatus()
			ti := u.findTabIndex(sessionID)
			if ti < 0 {
				if cli != nil {
					_ = cli.Detach()
				}
				return
			}
			t := u.tabs[ti]
			t.reconnecting = false
			if err != nil {
				if allowFallbackCreate && isTerminalSessionMissingError(resp, err) {
					u.setToast("原会话已不存在，正在新建标签页...", false)
					u.createNewTabAsync(shellID, elevated, ti)
					return
				}
				t.errMsg = "接入原会话失败: " + err.Error()
				u.setToast(t.errMsg, true)
				return
			}
			if len(resp.AvailableShells) > 0 {
				u.availableShells = append([]tunnel.TerminalShellOption(nil), resp.AvailableShells...)
			}
			if t.cli != nil {
				_ = t.cli.Detach()
			}
			t.cli = cli
			t.state = "running"
			t.errMsg = ""
			t.lastSentCols = paneW
			t.lastSentRows = paneH
			u.startTabForwarder(t)
			u.setToast("已恢复原会话: "+t.title, false)
		})
	}()
}

func (ui *termTUI) createNewTabAsync(shellID string, elevated bool, replaceIdx int) {
	paneW := uint16(max(20, ui.width))
	paneH := uint16(max(4, ui.height-1))
	elev := elevated
	clientName := tunnel.DefaultHostDisplayName()
	if ui.isLocal {
		clientName = "本机终端"
	}
	req := tunnel.TerminalOpenRequest{
		Action:     "create",
		Shell:      strings.TrimSpace(shellID),
		Cols:       paneW,
		Rows:       paneH,
		Elevated:   &elev,
		Username:   ui.savedUser,
		Password:   ui.savedPass,
		Domain:     ui.savedDomain,
		ForceLogon: ui.savedUser != "" && ui.savedPass != "",
		ClientName: clientName,
	}
	ui.setToast("正在新建标签页...", false)
	go func() {
		cli, resp, err := ui.backend.Open(ui.ctx, req)
		ui.postAsync(func(u *termTUI) {
			if err != nil {
				u.setToast("新建失败: "+err.Error(), true)
				return
			}
			if len(resp.AvailableShells) > 0 {
				u.availableShells = append([]tunnel.TerminalShellOption(nil), resp.AvailableShells...)
			}
			tab := newTUITab(cli.SessionInfo(), cli, int(paneW), int(paneH))
			if replaceIdx >= 0 && replaceIdx < len(u.tabs) {
				u.tabs[replaceIdx].closeLocal()
				u.tabs[replaceIdx] = tab
				u.activeIdx = replaceIdx
			} else {
				u.tabs = append(u.tabs, tab)
				u.activeIdx = len(u.tabs) - 1
			}
			u.startTabForwarder(tab)
			u.setToast("已新建标签页: "+tab.title, false)
		})
	}()
}

func (ui *termTUI) killTab(idx int) {
	if idx < 0 || idx >= len(ui.tabs) {
		return
	}
	tab := ui.tabs[idx]
	sid := tab.sessionID
	title := tab.title
	ui.killedIDs[sid] = time.Now()
	if tab.cli != nil {
		_ = tab.cli.Kill()
	} else {
		go func(id string) {
			ctx, cancel := context.WithTimeout(ui.ctx, 5*time.Second)
			defer cancel()
			_, _ = ui.backend.Kill(ctx, id)
		}(sid)
	}
	tab.closeLocal()
	ui.tabs = append(ui.tabs[:idx], ui.tabs[idx+1:]...)
	if len(ui.tabs) == 0 {
		kind := "远程终端"
		if ui.isLocal {
			kind = "本机终端"
		}
		ui.detachAndQuit(fmt.Sprintf("已关闭最后一个标签页「%s」，退出%s。", title, kind))
		return
	}
	if ui.activeIdx >= len(ui.tabs) {
		ui.activeIdx = len(ui.tabs) - 1
	}
	ui.switchToTab(ui.activeIdx)
	ui.setToast("已关闭标签页: "+title, false)
}

func (ui *termTUI) submitRename() {
	newTitle := strings.TrimSpace(string(ui.renameBuf))
	sid := ui.renameSessionID
	ui.modal = tuiModalNone
	ui.dirty = true
	if newTitle == "" || sid == "" {
		return
	}
	if idx := ui.findTabIndex(sid); idx >= 0 {
		ui.tabs[idx].title = newTitle
		ui.tabs[idx].customTitle = true
	}
	ui.setToast("已重命名为 "+newTitle, false)
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 6*time.Second)
		defer cancel()
		resp, err := ui.backend.Rename(ctx, sid, newTitle)
		if err != nil || !resp.OK {
			msg := "重命名同步失败"
			if err != nil {
				msg += ": " + err.Error()
			} else if resp.Error != "" {
				msg += ": " + resp.Error
			}
			ui.postAsync(func(u *termTUI) {
				u.setToast(msg, true)
			})
		}
	}()
}

func (ui *termTUI) triggerRemoteTabSync(manual bool) {
	if ui.backend == nil || !ui.tunnelConnected {
		return
	}
	paneW := uint16(max(20, ui.width))
	paneH := uint16(max(4, ui.height-1))
	clientName := tunnel.DefaultHostDisplayName()
	if ui.isLocal {
		clientName = "本机终端"
	}
	go func() {
		ctx, cancel := context.WithTimeout(ui.ctx, 5*time.Second)
		defer cancel()
		resp, err := ui.backend.List(ctx)
		if err != nil || !resp.OK {
			if manual {
				ui.postAsync(func(u *termTUI) {
					u.setToast("同步标签页失败", true)
				})
			}
			return
		}
		ui.postAsync(func(u *termTUI) {
			if len(resp.AvailableShells) > 0 {
				u.availableShells = append([]tunnel.TerminalShellOption(nil), resp.AvailableShells...)
			}
			now := time.Now()
			for k, ts := range u.killedIDs {
				if now.Sub(ts) > 15*time.Second {
					delete(u.killedIDs, k)
				}
			}
			var toAttach []tunnel.TerminalSessionInfo
			for _, s := range resp.Sessions {
				if !strings.EqualFold(s.State, "running") {
					continue
				}
				if _, killed := u.killedIDs[s.SessionID]; killed {
					continue
				}
				if idx := u.findTabIndex(s.SessionID); idx >= 0 {
					if s.CustomTitle && s.Title != "" && s.Title != u.tabs[idx].title {
						u.tabs[idx].title = s.Title
						u.tabs[idx].customTitle = true
						u.dirty = true
					}
					continue
				}
				toAttach = append(toAttach, s)
			}
			if manual && len(toAttach) == 0 {
				u.setToast(fmt.Sprintf("已同步，共 %d 个标签页", len(u.tabs)), false)
			}
			for _, info := range toAttach {
				go func(si tunnel.TerminalSessionInfo) {
					cli, _, aErr := u.backend.Open(u.ctx, tunnel.TerminalOpenRequest{
						Action:     "attach",
						SessionID:  si.SessionID,
						Cols:       paneW,
						Rows:       paneH,
						ClientName: clientName,
					})
					if aErr != nil {
						return
					}
					u.postAsync(func(u2 *termTUI) {
						if u2.findTabIndex(si.SessionID) >= 0 {
							_ = cli.Detach()
							return
						}
						tab := newTUITab(cli.SessionInfo(), cli, int(paneW), int(paneH))
						tab.hasUnread = true
						u2.tabs = append(u2.tabs, tab)
						u2.startTabForwarder(tab)
						u2.setToast("已同步新标签: "+tab.title, false)
					})
				}(info)
			}
		})
	}()
}

func (ui *termTUI) postAsync(fn func(*termTUI)) {
	select {
	case ui.evCh <- tuiEvent{kind: tuiEvAsync, fn: fn}:
	case <-ui.ctx.Done():
	}
}

func (ui *termTUI) handleInputEvent(ev tuiInputEvent) {
	switch ev.Kind {
	case tuiInputMouse:
		ui.handleMouseEvent(ev.Mouse)
	case tuiInputPaste:
		ui.handlePasteEvent(ev.Paste)
	case tuiInputBytes:
		ui.handleKeyBytes(ev.Bytes)
	}
}

func (ui *termTUI) handlePasteEvent(data []byte) {
	if len(data) == 0 {
		return
	}
	if ui.modal == tuiModalRename {
		clean := strings.ReplaceAll(strings.ReplaceAll(string(data), "\r", ""), "\n", " ")
		ins := []rune(clean)
		if len(ins) > 0 {
			next := make([]rune, 0, len(ui.renameBuf)+len(ins))
			next = append(next, ui.renameBuf[:ui.renameCursor]...)
			next = append(next, ins...)
			next = append(next, ui.renameBuf[ui.renameCursor:]...)
			ui.renameBuf = next
			ui.renameCursor += len(ins)
			ui.dirty = true
		}
		return
	}
	if ui.modal != tuiModalNone {
		return
	}
	ui.prefixArmed = false
	tab := ui.activeTab()
	if tab == nil || tab.cli == nil || tab.state != "running" {
		return
	}
	if tab.scrollOffset > 0 {
		tab.scrollOffset = 0
		ui.dirty = true
	}
	tab.sel = nil
	if tab.modes.bracketedPaste {
		var wrapped bytes.Buffer
		wrapped.Grow(len(data) + 12)
		wrapped.WriteString(bracketedPasteStart)
		wrapped.Write(data)
		wrapped.WriteString(bracketedPasteEnd)
		_ = tab.cli.WriteInput(wrapped.Bytes())
	} else {
		_ = tab.cli.WriteInput(data)
	}
}

func (ui *termTUI) handleMouseEvent(m tuiMouseEvent) {
	col0 := m.Col - 1
	row0 := m.Row - 1

	if ui.prefixArmed && !m.Release && !m.Motion {
		ui.prefixArmed = false
		ui.dirty = true
	}

	// Modal mouse routing.
	if ui.modal != tuiModalNone {
		if m.Release || m.Motion {
			return
		}
		if ui.modal == tuiModalHelp {
			ui.modal = tuiModalNone
			ui.dirty = true
			return
		}
		if ui.prevFrame != nil && !ui.prevFrame.modalRect.contains(col0, row0) {
			ui.modal = tuiModalNone
			ui.dirty = true
			return
		}
		if ui.modal == tuiModalShellPicker && ui.prevFrame != nil {
			shells := ui.pickerShellOptions()
			if m.IsWheelUp() && ui.pickerIdx > 0 {
				ui.pickerIdx--
				ui.dirty = true
				return
			}
			if m.IsWheelDown() && ui.pickerIdx < len(shells)-1 {
				ui.pickerIdx++
				ui.dirty = true
				return
			}
			if m.Button == 0 {
				if row0 == ui.prevFrame.pickerElevRow {
					ui.pickerElevated = !ui.pickerElevated
					ui.dirty = true
					return
				}
				for i, ry := range ui.prevFrame.pickerItemRows {
					if ry == row0 && i < len(shells) {
						ui.modal = tuiModalNone
						ui.dirty = true
						ui.createNewTabAsync(shells[i].ID, ui.pickerElevated, -1)
						return
					}
				}
			}
		}
		return
	}

	// Row 0: top tab bar clicks & wheel switching.
	if row0 == 0 {
		if m.Release || m.Motion {
			return
		}
		if m.IsWheelUp() && len(ui.tabs) > 1 {
			ui.switchToTab((ui.activeIdx - 1 + len(ui.tabs)) % len(ui.tabs))
			return
		}
		if m.IsWheelDown() && len(ui.tabs) > 1 {
			ui.switchToTab((ui.activeIdx + 1) % len(ui.tabs))
			return
		}
		if ui.prevFrame == nil {
			return
		}
		for _, hr := range ui.prevFrame.hitRegions {
			if col0 >= hr.startX && col0 < hr.endX {
				switch hr.kind {
				case "tab":
					if m.Button == 1 {
						ui.killTab(hr.tabIdx)
					} else if m.Button == 0 {
						ui.switchToTab(hr.tabIdx)
					}
				case "close":
					if m.Button == 0 || m.Button == 1 {
						ui.killTab(hr.tabIdx)
					}
				case "new":
					if m.Button == 0 {
						ui.openShellPicker()
					}
				case "scroll_bottom":
					if tab := ui.activeTab(); tab != nil {
						tab.scrollOffset = 0
						ui.dirty = true
					}
				case "prefix":
					if m.Button == 0 && !ui.disableDetach {
						ui.prefixArmed = true
						ui.dirty = true
					}
				case "help":
					if m.Button == 0 {
						ui.modal = tuiModalHelp
						ui.dirty = true
					}
				case "detach":
					if m.Button == 0 {
						ui.detachAndQuit("")
					}
				}
				return
			}
		}
		return
	}

	// Pane mouse events (row0 >= 1).
	tab := ui.activeTab()
	if tab == nil || tab.emu == nil {
		return
	}

	// Forward mouse to remote interactive app (e.g. btop/vim/tmux) when it requested mouse tracking.
	if tab.state == "running" && tab.cli != nil && tab.scrollOffset == 0 && !m.Shift && tab.modes.mouseActive() {
		if encoded := m.EncodeForRemote(tab.modes.mouse1006); len(encoded) > 0 {
			_ = tab.cli.WriteInput(encoded)
		}
		return
	}

	// Wheel scrolling: scrollback history on main screen, or Up/Down arrows on alt-screen (less/man).
	if m.IsWheelUp() {
		if tab.emu.IsAltScreen() {
			if tab.cli != nil && tab.state == "running" {
				seq := []byte("\x1b[A\x1b[A\x1b[A")
				if tab.modes.cursorKeys {
					seq = []byte("\x1bOA\x1bOA\x1bOA")
				}
				_ = tab.cli.WriteInput(seq)
			}
			return
		}
		tab.scrollOffset += 3
		tab.clampScroll()
		ui.dirty = true
		return
	}
	if m.IsWheelDown() {
		if tab.emu.IsAltScreen() {
			if tab.cli != nil && tab.state == "running" {
				seq := []byte("\x1b[B\x1b[B\x1b[B")
				if tab.modes.cursorKeys {
					seq = []byte("\x1bOB\x1bOB\x1bOB")
				}
				_ = tab.cli.WriteInput(seq)
			}
			return
		}
		if tab.scrollOffset > 0 {
			tab.scrollOffset -= 3
			tab.clampScroll()
			ui.dirty = true
		}
		return
	}

	// Built-in mouse drag selection + OSC 52 copy to local clipboard across SSH.
	paneRow := row0 - 1
	sbLen := 0
	if !tab.emu.IsAltScreen() {
		sbLen = tab.emu.ScrollbackLen()
	}
	absRow := sbLen - tab.scrollOffset + paneRow
	if absRow < 0 {
		absRow = 0
	}
	if col0 < 0 {
		col0 = 0
	}
	if col0 >= ui.width {
		col0 = ui.width - 1
	}

	if m.Button == 0 && !m.Release && !m.Motion {
		tab.sel = &tuiSelection{
			startRow: absRow,
			startCol: col0,
			endRow:   absRow,
			endCol:   col0,
			dragging: true,
		}
		ui.dirty = true
		return
	}
	if m.Motion && !m.Release && tab.sel != nil && tab.sel.dragging {
		if tab.sel.endRow != absRow || tab.sel.endCol != col0 {
			tab.sel.endRow = absRow
			tab.sel.endCol = col0
			ui.dirty = true
		}
		return
	}
	if m.Release && tab.sel != nil && tab.sel.dragging {
		tab.sel.dragging = false
		tab.sel.endRow = absRow
		tab.sel.endCol = col0
		if !tab.sel.isEmpty() {
			if copied := tab.extractSelectionText(ui.width); copied != "" {
				_, _ = os.Stdout.WriteString(buildOSC52CopySeq(copied))
				ui.setToast(fmt.Sprintf("已复制 %d 字符到剪贴板", utf8.RuneCountInString(copied)), false)
			}
		} else {
			tab.sel = nil
		}
		ui.dirty = true
		return
	}
	if m.Button == 2 && !m.Release && !m.Motion && tab.sel != nil && !tab.sel.isEmpty() {
		if copied := tab.extractSelectionText(ui.width); copied != "" {
			_, _ = os.Stdout.WriteString(buildOSC52CopySeq(copied))
			ui.setToast(fmt.Sprintf("已复制 %d 字符到剪贴板", utf8.RuneCountInString(copied)), false)
		}
		tab.sel = nil
		ui.dirty = true
	}
}

func (ui *termTUI) handleKeyBytes(data []byte) {
	if len(data) == 0 {
		return
	}
	switch ui.modal {
	case tuiModalHelp:
		ui.modal = tuiModalNone
		ui.dirty = true
		return
	case tuiModalShellPicker:
		ui.handleShellPickerKeys(data)
		return
	case tuiModalRename:
		ui.handleRenameKeys(data)
		return
	}

	// Prefix mode consumes the command sequence.
	if ui.prefixArmed {
		ui.prefixArmed = false
		ui.dirty = true
		ui.handlePrefixCommand(data)
		return
	}

	// Scan for Ctrl+] (0x1d) prefix when detach/shortcuts are enabled.
	if !ui.disableDetach {
		if idx := bytes.IndexByte(data, 0x1d); idx >= 0 {
			if idx > 0 {
				ui.forwardBytesToActiveTab(data[:idx])
			}
			rest := data[idx+1:]
			if len(rest) == 0 {
				ui.prefixArmed = true
				ui.dirty = true
				return
			}
			ui.handlePrefixCommand(rest)
			return
		}
	}

	// When active tab has exited or disconnected, allow quick recovery keys.
	tab := ui.activeTab()
	if tab != nil && tab.state != "running" {
		switch {
		case bytes.Equal(data, []byte{'\r'}) || bytes.Equal(data, []byte{'\n'}):
			if tab.state == "disconnected" {
				ui.reattachTabAsync(tab.sessionID, true)
			} else {
				ui.createNewTabAsync(tab.shellID, tab.elevated, ui.activeIdx)
			}
		case bytes.Equal(data, []byte{'x'}) || bytes.Equal(data, []byte{'X'}):
			ui.killTab(ui.activeIdx)
		case bytes.Equal(data, []byte{'d'}) || bytes.Equal(data, []byte{'D'}) || bytes.Equal(data, []byte{'q'}):
			ui.detachAndQuit("")
		}
		return
	}

	// Scrollback navigation keys when currently scrolled up.
	if tab != nil && tab.scrollOffset > 0 {
		halfPage := max(3, (ui.height-1)/2)
		switch {
		case bytes.Equal(data, []byte("\x1b[5~")): // PgUp
			tab.scrollOffset += halfPage
			tab.clampScroll()
			ui.dirty = true
			return
		case bytes.Equal(data, []byte("\x1b[6~")): // PgDn
			tab.scrollOffset -= halfPage
			tab.clampScroll()
			ui.dirty = true
			return
		case bytes.Equal(data, []byte{0x1b}) || bytes.Equal(data, []byte("\x1b[F")) || bytes.Equal(data, []byte("\x1bOF")):
			tab.scrollOffset = 0
			ui.dirty = true
			return
		}
	}

	ui.forwardBytesToActiveTab(data)
}

func (ui *termTUI) forwardBytesToActiveTab(data []byte) {
	if len(data) == 0 {
		return
	}
	tab := ui.activeTab()
	if tab == nil || tab.cli == nil || tab.state != "running" {
		return
	}
	if tab.scrollOffset > 0 {
		tab.scrollOffset = 0
		ui.dirty = true
	}
	if tab.sel != nil {
		tab.sel = nil
		ui.dirty = true
	}
	_ = tab.cli.WriteInput(data)
}

func (ui *termTUI) handlePrefixCommand(seq []byte) {
	if len(seq) == 0 {
		return
	}
	// Multi-byte arrow / PgUp / PgDn commands after Ctrl+].
	if bytes.Equal(seq, []byte("\x1b[D")) || bytes.Equal(seq, []byte("\x1bOD")) {
		if len(ui.tabs) > 1 {
			ui.switchToTab((ui.activeIdx - 1 + len(ui.tabs)) % len(ui.tabs))
		}
		return
	}
	if bytes.Equal(seq, []byte("\x1b[C")) || bytes.Equal(seq, []byte("\x1bOC")) {
		if len(ui.tabs) > 1 {
			ui.switchToTab((ui.activeIdx + 1) % len(ui.tabs))
		}
		return
	}
	if bytes.Equal(seq, []byte("\x1b[5~")) {
		if tab := ui.activeTab(); tab != nil && !tab.emu.IsAltScreen() {
			tab.scrollOffset += max(3, (ui.height-1)/2)
			tab.clampScroll()
			ui.dirty = true
		}
		return
	}
	if bytes.Equal(seq, []byte("\x1b[6~")) {
		if tab := ui.activeTab(); tab != nil && tab.scrollOffset > 0 {
			tab.scrollOffset -= max(3, (ui.height-1)/2)
			tab.clampScroll()
			ui.dirty = true
		}
		return
	}

	b := seq[0]
	switch b {
	case 'd', 'D', 'q', 'Q', '.':
		ui.detachAndQuit("")
	case 'n', 'N', 'c', 'C':
		ui.openShellPicker()
	case 'r', 'R':
		ui.openRenameModal()
	case 'x', 'X', 'k', 'K':
		ui.killTab(ui.activeIdx)
	case '?', '/':
		ui.modal = tuiModalHelp
		ui.dirty = true
	case 's', 'S':
		ui.triggerRemoteTabSync(true)
	case 'p', 'P', 'h', 'H':
		if len(ui.tabs) > 1 {
			ui.switchToTab((ui.activeIdx - 1 + len(ui.tabs)) % len(ui.tabs))
		}
	case '\t', 'l', 'L':
		if len(ui.tabs) > 1 {
			ui.switchToTab((ui.activeIdx + 1) % len(ui.tabs))
		}
	case '[':
		if tab := ui.activeTab(); tab != nil && !tab.emu.IsAltScreen() {
			tab.scrollOffset += max(3, (ui.height-1)/2)
			tab.clampScroll()
			ui.dirty = true
		}
	case ']':
		if tab := ui.activeTab(); tab != nil && tab.scrollOffset > 0 {
			tab.scrollOffset -= max(3, (ui.height-1)/2)
			tab.clampScroll()
			ui.dirty = true
		}
	case 0x1d:
		// Send literal Ctrl+].
		ui.forwardBytesToActiveTab([]byte{0x1d})
	case 0x1b:
		// Cancel prefix cleanly.
	default:
		if b >= '1' && b <= '9' {
			target := int(b - '1')
			if target < len(ui.tabs) {
				ui.switchToTab(target)
			} else {
				ui.setToast(fmt.Sprintf("标签页 %d 不存在", target+1), false)
			}
		}
	}
}

func (ui *termTUI) handleShellPickerKeys(data []byte) {
	shells := ui.pickerShellOptions()
	switch {
	case bytes.Equal(data, []byte{0x1b}) || bytes.Equal(data, []byte{0x03}) || bytes.Equal(data, []byte{'q'}):
		ui.modal = tuiModalNone
		ui.dirty = true
	case bytes.Equal(data, []byte("\x1b[A")) || bytes.Equal(data, []byte("\x1bOA")) || bytes.Equal(data, []byte{'k'}):
		if ui.pickerIdx > 0 {
			ui.pickerIdx--
			ui.dirty = true
		}
	case bytes.Equal(data, []byte("\x1b[B")) || bytes.Equal(data, []byte("\x1bOB")) || bytes.Equal(data, []byte{'j'}):
		if ui.pickerIdx < len(shells)-1 {
			ui.pickerIdx++
			ui.dirty = true
		}
	case bytes.Equal(data, []byte{' '}) || bytes.Equal(data, []byte{'a'}) || bytes.Equal(data, []byte{'A'}):
		ui.pickerElevated = !ui.pickerElevated
		ui.dirty = true
	case bytes.Equal(data, []byte{'\r'}) || bytes.Equal(data, []byte{'\n'}):
		if ui.pickerIdx >= 0 && ui.pickerIdx < len(shells) {
			sh := shells[ui.pickerIdx]
			ui.modal = tuiModalNone
			ui.dirty = true
			ui.createNewTabAsync(sh.ID, ui.pickerElevated, -1)
		}
	default:
		if len(data) == 1 && data[0] >= '1' && data[0] <= '9' {
			idx := int(data[0] - '1')
			if idx < len(shells) {
				ui.modal = tuiModalNone
				ui.dirty = true
				ui.createNewTabAsync(shells[idx].ID, ui.pickerElevated, -1)
			}
		}
	}
}

func (ui *termTUI) handleRenameKeys(data []byte) {
	switch {
	case bytes.Equal(data, []byte{0x1b}) || bytes.Equal(data, []byte{0x03}):
		ui.modal = tuiModalNone
		ui.dirty = true
	case bytes.Equal(data, []byte{'\r'}) || bytes.Equal(data, []byte{'\n'}):
		ui.submitRename()
	case bytes.Equal(data, []byte{0x7f}) || bytes.Equal(data, []byte{0x08}): // Backspace
		if ui.renameCursor > 0 {
			ui.renameBuf = append(ui.renameBuf[:ui.renameCursor-1], ui.renameBuf[ui.renameCursor:]...)
			ui.renameCursor--
			ui.dirty = true
		}
	case bytes.Equal(data, []byte("\x1b[3~")): // Delete
		if ui.renameCursor < len(ui.renameBuf) {
			ui.renameBuf = append(ui.renameBuf[:ui.renameCursor], ui.renameBuf[ui.renameCursor+1:]...)
			ui.dirty = true
		}
	case bytes.Equal(data, []byte("\x1b[D")) || bytes.Equal(data, []byte("\x1bOD")): // Left
		if ui.renameCursor > 0 {
			ui.renameCursor--
			ui.dirty = true
		}
	case bytes.Equal(data, []byte("\x1b[C")) || bytes.Equal(data, []byte("\x1bOC")): // Right
		if ui.renameCursor < len(ui.renameBuf) {
			ui.renameCursor++
			ui.dirty = true
		}
	case bytes.Equal(data, []byte{0x01}) || bytes.Equal(data, []byte("\x1b[H")) || bytes.Equal(data, []byte("\x1bOH")): // Home / Ctrl+A
		ui.renameCursor = 0
		ui.dirty = true
	case bytes.Equal(data, []byte{0x05}) || bytes.Equal(data, []byte("\x1b[F")) || bytes.Equal(data, []byte("\x1bOF")): // End / Ctrl+E
		ui.renameCursor = len(ui.renameBuf)
		ui.dirty = true
	case bytes.Equal(data, []byte{0x15}): // Ctrl+U clear line
		ui.renameBuf = nil
		ui.renameCursor = 0
		ui.dirty = true
	default:
		if data[0] == 0x1b {
			return
		}
		var added []rune
		for _, r := range string(data) {
			if r >= 0x20 && r != 0x7f {
				added = append(added, r)
			}
		}
		if len(added) > 0 && len(ui.renameBuf)+len(added) <= 48 {
			next := make([]rune, 0, len(ui.renameBuf)+len(added))
			next = append(next, ui.renameBuf[:ui.renameCursor]...)
			next = append(next, added...)
			next = append(next, ui.renameBuf[ui.renameCursor:]...)
			ui.renameBuf = next
			ui.renameCursor += len(added)
			ui.dirty = true
		}
	}
}
