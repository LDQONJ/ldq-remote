//go:build darwin

package tunnel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	darwinAgentBridgeSocketName = "agent-bridge.sock"
	darwinBridgeRPCWait         = 6 * time.Second
)

type bridgeAgentMsg struct {
	Type           string `json:"type"`
	ReqID          string `json:"reqId,omitempty"`
	PID            int    `json:"pid,omitempty"`
	UID            uint32 `json:"uid,omitempty"`
	SessionType    string `json:"sessionType,omitempty"` // "LoginWindow" | "Aqua"
	User           string `json:"user,omitempty"`
	FileSocketPath string `json:"fileSocketPath,omitempty"`
	FileAuthToken  string `json:"fileAuthToken,omitempty"`
	PeerName       string `json:"peerName,omitempty"`
	TargetPath     string `json:"targetPath,omitempty"`
	ListenTarget   string `json:"listenTarget,omitempty"`
	AuthToken      string `json:"authToken,omitempty"`
	LoginUser      string `json:"loginUser,omitempty"`
	AppExeDir      string `json:"appExeDir,omitempty"`
	SessionMode    string `json:"sessionMode,omitempty"`
	StreamerID     string `json:"streamerId,omitempty"`
	Line           string `json:"line,omitempty"`
	OK             bool   `json:"ok,omitempty"`
	Error          string `json:"error,omitempty"`
}

type bridgePendingCall struct {
	ch chan bridgeAgentMsg
}

type bridgeStreamerHandle struct {
	id     string
	doneCh chan struct{}
	once   sync.Once
	onExit func()
}

func (h *bridgeStreamerHandle) markExited() {
	if h == nil {
		return
	}
	h.once.Do(func() {
		if h.onExit != nil {
			h.onExit()
		}
		close(h.doneCh)
	})
}

type connectedBridgeAgent struct {
	conn           net.Conn
	uid            uint32
	pid            int
	sessionType    string
	user           string
	sessionID      uint32
	fileSocketPath string
	fileAuthToken  string

	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]*bridgePendingCall

	streamersMu sync.Mutex
	streamers   map[string]*bridgeStreamerHandle

	closedCh chan struct{}
	closeOne sync.Once
}

func (a *connectedBridgeAgent) close() {
	a.closeOne.Do(func() {
		_ = a.conn.Close()
		close(a.closedCh)

		a.pendingMu.Lock()
		for id, p := range a.pending {
			select {
			case p.ch <- bridgeAgentMsg{Type: "err", ReqID: id, OK: false, Error: "session agent disconnected"}:
			default:
			}
			delete(a.pending, id)
		}
		a.pendingMu.Unlock()

		a.streamersMu.Lock()
		handles := make([]*bridgeStreamerHandle, 0, len(a.streamers))
		for id, h := range a.streamers {
			handles = append(handles, h)
			delete(a.streamers, id)
		}
		a.streamersMu.Unlock()

		for _, h := range handles {
			h.markExited()
		}
	})
}

func (a *connectedBridgeAgent) sendMsg(msg bridgeAgentMsg) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	_ = a.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, wErr := a.conn.Write(raw)
	_ = a.conn.SetWriteDeadline(time.Time{})
	return wErr
}

func (a *connectedBridgeAgent) callRPC(req bridgeAgentMsg, timeout time.Duration) (bridgeAgentMsg, error) {
	p := &bridgePendingCall{ch: make(chan bridgeAgentMsg, 1)}
	a.pendingMu.Lock()
	a.pending[req.ReqID] = p
	a.pendingMu.Unlock()

	defer func() {
		a.pendingMu.Lock()
		delete(a.pending, req.ReqID)
		a.pendingMu.Unlock()
	}()

	if err := a.sendMsg(req); err != nil {
		return bridgeAgentMsg{}, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-p.ch:
		return resp, nil
	case <-a.closedCh:
		return bridgeAgentMsg{}, errors.New("会话代理已断开")
	case <-timer.C:
		return bridgeAgentMsg{}, errors.New("等待会话代理响应超时")
	}
}

type DarwinSessionBridge struct {
	mu          sync.Mutex
	agents      map[*connectedBridgeAgent]struct{}
	agentNotify chan struct{}
	cfgMu       sync.RWMutex
	loginUser   string
	appExeDir   string
	reqSeq      atomic.Uint64
	sockPath    string
	ln          net.Listener
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	stopOnce    sync.Once
}

var darwinActiveBridge atomic.Pointer[DarwinSessionBridge]

func currentDarwinSessionBridge() *DarwinSessionBridge {
	return darwinActiveBridge.Load()
}

func darwinAgentBridgeSocketPath() string {
	return filepath.Join(DarwinSystemRunDir, darwinAgentBridgeSocketName)
}

func StartDarwinSessionBridge(ctx context.Context, loginUser, appExeDir string) (*DarwinSessionBridge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := os.MkdirAll(DarwinSystemRunDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建 macOS 运行目录失败: %w", err)
	}
	_ = os.Chmod(DarwinSystemRunDir, 0o755)

	sockPath := darwinAgentBridgeSocketPath()
	if _, err := os.Lstat(sockPath); err == nil {
		if c, dErr := net.DialTimeout("unix", sockPath, 150*time.Millisecond); dErr == nil {
			_ = c.Close()
		}
		_ = os.Remove(sockPath)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("监听会话桥接 Socket 失败 (%s): %w", sockPath, err)
	}
	_ = os.Chmod(sockPath, 0o666)

	bCtx, cancel := context.WithCancel(ctx)
	b := &DarwinSessionBridge{
		agents:      make(map[*connectedBridgeAgent]struct{}),
		agentNotify: make(chan struct{}, 8),
		loginUser:   strings.TrimSpace(loginUser),
		appExeDir:   strings.TrimSpace(appExeDir),
		sockPath:    sockPath,
		ln:          ln,
		ctx:         bCtx,
		cancel:      cancel,
	}
	darwinActiveBridge.Store(b)

	b.wg.Add(1)
	go b.acceptLoop()
	return b, nil
}

func (b *DarwinSessionBridge) UpdateMeta(loginUser, appExeDir string) {
	b.cfgMu.Lock()
	b.loginUser = strings.TrimSpace(loginUser)
	b.appExeDir = strings.TrimSpace(appExeDir)
	b.cfgMu.Unlock()
}

func (b *DarwinSessionBridge) currentMeta() (loginUser, appExeDir string) {
	b.cfgMu.RLock()
	defer b.cfgMu.RUnlock()
	return b.loginUser, b.appExeDir
}

func (b *DarwinSessionBridge) Stop() {
	b.stopOnce.Do(func() {
		darwinActiveBridge.CompareAndSwap(b, nil)
		b.cancel()
		_ = b.ln.Close()
		_ = os.Remove(b.sockPath)

		b.mu.Lock()
		all := make([]*connectedBridgeAgent, 0, len(b.agents))
		for a := range b.agents {
			all = append(all, a)
			delete(b.agents, a)
		}
		b.mu.Unlock()
		for _, a := range all {
			a.close()
		}
		b.wg.Wait()
	})
}

func (b *DarwinSessionBridge) acceptLoop() {
	defer b.wg.Done()
	for {
		conn, err := b.ln.Accept()
		if err != nil {
			if b.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(30 * time.Millisecond)
			continue
		}
		b.wg.Add(1)
		go func(c net.Conn) {
			defer b.wg.Done()
			b.serveAgentConn(c)
		}(conn)
	}
}

func readUnixConnPeerCred(conn net.Conn) (uid uint32, pid int, ok bool) {
	uc, isUnix := conn.(*net.UnixConn)
	if !isUnix {
		return 0, 0, false
	}
	rawConn, err := uc.SyscallConn()
	if err != nil {
		return 0, 0, false
	}
	var cred *unix.Xucred
	var credErr error
	var pidVal int
	_ = rawConn.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		pidVal, _ = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	})
	if credErr != nil || cred == nil {
		return 0, 0, false
	}
	return cred.Uid, pidVal, true
}

func (b *DarwinSessionBridge) notifyAgentChanged() {
	select {
	case b.agentNotify <- struct{}{}:
	default:
	}
}

func (b *DarwinSessionBridge) serveAgentConn(conn net.Conn) {
	defer conn.Close()

	peerUID, peerPID, credOK := readUnixConnPeerCred(conn)
	if !credOK {
		return
	}
	if consoleUID, ok := currentDarwinConsoleUID(); ok && peerUID != 0 && peerUID != consoleUID {
		log.Printf("[bridge] ⛔ 拒绝非控制台用户 session-agent 连接 (peerUID=%d consoleUID=%d)", peerUID, consoleUID)
		return
	}

	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	br := bufio.NewReaderSize(conn, 64*1024)
	line, err := br.ReadBytes('\n')
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		return
	}
	var hello bridgeAgentMsg
	if uErr := json.Unmarshal(line, &hello); uErr != nil || hello.Type != "hello" {
		return
	}

	sessType := strings.TrimSpace(hello.SessionType)
	if peerUID == 0 {
		sessType = "LoginWindow"
	} else {
		sessType = "Aqua"
	}
	sid := darwinSessionIDForConsoleUID(peerUID)
	if peerPID <= 0 {
		peerPID = hello.PID
	}

	agent := &connectedBridgeAgent{
		conn:           conn,
		uid:            peerUID,
		pid:            peerPID,
		sessionType:    sessType,
		user:           strings.TrimSpace(hello.User),
		sessionID:      sid,
		fileSocketPath: strings.TrimSpace(hello.FileSocketPath),
		fileAuthToken:  strings.TrimSpace(hello.FileAuthToken),
		pending:        make(map[string]*bridgePendingCall),
		streamers:      make(map[string]*bridgeStreamerHandle),
		closedCh:       make(chan struct{}),
	}
	b.mu.Lock()
	// Replace any older agent from the same sessionType+uid cleanly.
	for existing := range b.agents {
		if existing.uid == agent.uid && existing.sessionType == agent.sessionType {
			delete(b.agents, existing)
			go existing.close()
		}
	}
	b.agents[agent] = struct{}{}
	b.mu.Unlock()
	b.notifyAgentChanged()
	log.Printf("[bridge] ✅ macOS 会话代理已连接: session=%s uid=%d user=%q pid=%d", agent.sessionType, agent.uid, agent.user, agent.pid)

	defer func() {
		b.mu.Lock()
		delete(b.agents, agent)
		b.mu.Unlock()
		agent.close()
		b.notifyAgentChanged()
	}()

	for {
		line, rErr := br.ReadBytes('\n')
		if rErr != nil {
			return
		}
		var msg bridgeAgentMsg
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "start_streamer_resp":
			agent.pendingMu.Lock()
			p := agent.pending[msg.ReqID]
			agent.pendingMu.Unlock()
			if p != nil {
				select {
				case p.ch <- msg:
				default:
				}
			}
		case "streamer_exited":
			agent.streamersMu.Lock()
			h := agent.streamers[msg.StreamerID]
			delete(agent.streamers, msg.StreamerID)
			agent.streamersMu.Unlock()
			if h != nil {
				h.markExited()
			}
		case "log":
			cleanLine := strings.TrimRight(msg.Line, "\r\n")
			if cleanLine == "" {
				continue
			}
			if strings.HasPrefix(cleanLine, "[") {
				log.Print(cleanLine)
			} else {
				log.Printf("[session-agent/%s] %s", agent.sessionType, cleanLine)
			}
		}
	}
}

func (b *DarwinSessionBridge) activeConsoleSessionID() uint32 {
	a := b.pickActiveAgentLocked()
	if a != nil {
		return a.sessionID
	}
	return 0
}

func (b *DarwinSessionBridge) pickActiveAgentLocked() *connectedBridgeAgent {
	consoleUID, hasConsole := currentDarwinConsoleUID()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.agents) == 0 {
		return nil
	}
	var best *connectedBridgeAgent
	for a := range b.agents {
		if hasConsole {
			if consoleUID == 0 && a.uid == 0 && a.sessionType == "LoginWindow" {
				return a
			}
			if consoleUID > 0 && a.uid == consoleUID && a.sessionType == "Aqua" {
				return a
			}
		}
		if best == nil || (best.uid == 0 && a.uid > 0) {
			best = a
		}
	}
	return best
}

func (b *DarwinSessionBridge) ensureActiveAgent(wait time.Duration) *connectedBridgeAgent {
	if a := b.pickActiveAgentLocked(); a != nil {
		return a
	}
	// If console has an active Aqua user but LaunchAgent isn't loaded yet, nudge launchd gently.
	if consoleUID, ok := currentDarwinConsoleUID(); ok && consoleUID > 0 {
		domain := "gui/" + strconv.FormatUint(uint64(consoleUID), 10)
		if loaded, _, _ := LaunchdJobInfoInDomain(domain, LaunchdSessionAgentLabel); !loaded {
			if plistPath := darwinSessionAgentPlistPathForUID(consoleUID); plistPath != "" {
				_, _ = runLaunchctl("bootstrap", domain, plistPath)
			}
		}
		_, _ = runLaunchctl("kickstart", launchdDomainTarget(domain, LaunchdSessionAgentLabel))
	}

	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		if a := b.pickActiveAgentLocked(); a != nil {
			return a
		}
		select {
		case <-b.ctx.Done():
			return nil
		case <-deadline.C:
			return b.pickActiveAgentLocked()
		case <-b.agentNotify:
		}
	}
}

func (b *DarwinSessionBridge) startStreamerViaActiveAgent(target, authToken string, onExit func()) (*managedStreamerProc, error) {
	agent := b.ensureActiveAgent(3500 * time.Millisecond)
	if agent == nil {
		return nil, errors.New("当前 macOS 图形会话代理未就绪（请确认系统级后台服务已正确安装并在运行）")
	}

	reqID := strconv.FormatUint(b.reqSeq.Add(1), 10)
	streamerID := "st-" + reqID
	handle := &bridgeStreamerHandle{
		id:     streamerID,
		doneCh: make(chan struct{}),
		onExit: onExit,
	}
	agent.streamersMu.Lock()
	agent.streamers[streamerID] = handle
	agent.streamersMu.Unlock()

	loginUser, appExeDir := b.currentMeta()
	if loginUser == "" && agent.uid > 0 && agent.user != "" {
		loginUser = agent.user
	}
	sessMode := "aqua"
	if agent.sessionType == "LoginWindow" {
		sessMode = "loginwindow"
	}

	resp, err := agent.callRPC(bridgeAgentMsg{
		Type:         "start_streamer",
		ReqID:        reqID,
		StreamerID:   streamerID,
		ListenTarget: target,
		AuthToken:    authToken,
		LoginUser:    loginUser,
		AppExeDir:    appExeDir,
		SessionMode:  sessMode,
	}, darwinBridgeRPCWait)
	if err != nil || !resp.OK {
		agent.streamersMu.Lock()
		delete(agent.streamers, streamerID)
		agent.streamersMu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("会话代理拉起串流端失败 (%s): %w", agent.sessionType, err)
		}
		return nil, fmt.Errorf("会话代理拉起串流端失败 (%s): %s", agent.sessionType, resp.Error)
	}

	log.Printf("[host] 🎬 已通过 %s 会话代理 (uid=%d) 拉起串流捕获端: --listen %s", agent.sessionType, agent.uid, target)
	return &managedStreamerProc{
		sessionID:    agent.sessionID,
		listenTarget: target,
		authToken:    authToken,
		doneCh:       handle.doneCh,
		killFn: func() {
			_ = agent.sendMsg(bridgeAgentMsg{
				Type:       "stop_streamer",
				StreamerID: streamerID,
			})
		},
	}, nil
}

func resolveSessionStreamerExecutable(appExeDir, sessMode string) (string, error) {
	cands := make([]string, 0, 8)
	addExe := func(dir string) {
		cands = appendDarwinHelperBinaryCandidates(cands, dir, "ldq-remote-streamer")
	}

	sysBinDir := filepath.Join(DarwinSystemStateDir, "bin")
	if sessMode == "loginwindow" {
		addExe(sysBinDir)
		addExe("/Applications/LDQ远程.app/Contents/MacOS")
		addExe(appExeDir)
	} else {
		// In logged-in Aqua session, prefer the app bundle executable so macOS reuses the user's
		// existing TCC Screen Recording & Accessibility permissions granted on LDQ远程.app.
		addExe(appExeDir)
		addExe("/Applications/LDQ远程.app/Contents/MacOS")
		if selfExe, err := os.Executable(); err == nil {
			if mainMacOS := resolveDarwinMainAppMacOSDir(selfExe); mainMacOS != "" {
				addExe(mainMacOS)
			}
			addExe(filepath.Dir(selfExe))
		}
		addExe(sysBinDir)
	}

	for _, cand := range cands {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return findStreamerBinary()
}

const agentLogRingCapacity = 32

type agentLogForwarder struct {
	mu      sync.Mutex
	partial string
	ring    []string
	liveCh  chan string
	rawErr  io.Writer
}

func newAgentLogForwarder(rawErr io.Writer) *agentLogForwarder {
	return &agentLogForwarder{rawErr: rawErr}
}

func (f *agentLogForwarder) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if f.rawErr != nil {
		_, _ = f.rawErr.Write(p)
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	f.partial += string(p)
	for {
		idx := strings.IndexByte(f.partial, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(f.partial[:idx], "\r")
		f.partial = f.partial[idx+1:]
		if line != "" {
			f.enqueueLocked(line)
		}
	}
	return len(p), nil
}

func (f *agentLogForwarder) enqueueLocked(line string) {
	if f.liveCh != nil {
		select {
		case f.liveCh <- line:
			return
		default:
		}
	}
	if len(f.ring) >= agentLogRingCapacity {
		copy(f.ring, f.ring[1:])
		f.ring[len(f.ring)-1] = line
	} else {
		f.ring = append(f.ring, line)
	}
}

func (f *agentLogForwarder) attach(ctx context.Context, uid uint32, sessType string, send func(bridgeAgentMsg) error) func() {
	f.mu.Lock()
	backlog := make([]string, len(f.ring))
	copy(backlog, f.ring)
	f.ring = f.ring[:0]
	ch := make(chan string, 256)
	f.liveCh = ch
	f.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, line := range backlog {
			if ctx.Err() != nil {
				return
			}
			_ = send(bridgeAgentMsg{Type: "log", UID: uid, SessionType: sessType, Line: line})
		}
		for line := range ch {
			if ctx.Err() != nil {
				return
			}
			_ = send(bridgeAgentMsg{Type: "log", UID: uid, SessionType: sessType, Line: line})
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			if f.liveCh == ch {
				f.liveCh = nil
				close(ch)
			}
			f.mu.Unlock()
			<-done
		})
	}
}

func normalizeAgentSessionType(explicit string, uid uint32) string {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case "loginwindow":
		return "LoginWindow"
	case "aqua":
		return "Aqua"
	}
	if uid == 0 {
		return "LoginWindow"
	}
	return "Aqua"
}

// RunDarwinSessionAgent connects the current GUI session (LoginWindow or Aqua) to the
// root LaunchDaemon bridge and launches ldq-remote-streamer on demand inside this session.
func RunDarwinSessionAgent(ctx context.Context, stateDir string) error {
	return RunDarwinSessionAgentWithType(ctx, stateDir, "")
}

// RunDarwinSessionAgentWithType connects the specified GUI session type (LoginWindow or Aqua)
// to the root LaunchDaemon bridge and launches ldq-remote-streamer on demand inside this session.
func RunDarwinSessionAgentWithType(ctx context.Context, _ string, explicitSessionType string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	uid := uint32(os.Getuid())
	sessType := normalizeAgentSessionType(explicitSessionType, uid)
	userName := ""
	if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil && u != nil {
		userName = u.Username
	}

	origFlags := log.Flags()
	origOut := log.Writer()
	fwd := newAgentLogForwarder(os.Stderr)
	log.SetFlags(0)
	log.SetOutput(fwd)
	defer func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	}()

	log.Printf("[session-agent] 启动 macOS 会话代理: session=%s uid=%d user=%q pid=%d", sessType, uid, userName, os.Getpid())

	var fileSrv *darwinAgentFileServer
	if sessType == "Aqua" && uid > 0 {
		var fsErr error
		fileSrv, fsErr = startDarwinAgentFileServer(ctx, uid)
		if fsErr != nil {
			log.Printf("[session-agent] ⚠️ 启动 Aqua 文件访问代理失败: %v", fsErr)
		} else {
			defer fileSrv.Close()
		}
	}

	sockPath := darwinAgentBridgeSocketPath()
	for {
		if ctx.Err() != nil {
			return nil
		}
		var d net.Dialer
		conn, err := d.DialContext(ctx, "unix", sockPath)
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(600 * time.Millisecond):
				continue
			}
		}

		runErr := serveSingleAgentBridgeSession(ctx, conn, uid, sessType, userName, fileSrv.SocketPath(), fileSrv.Token(), fwd)
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil
		}
		if runErr != nil {
			log.Printf("[session-agent] 桥接连接断开 (%v)，准备重连...", runErr)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
}

type agentOwnedStreamer struct {
	id     string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	cancel sync.Once
}

func (s *agentOwnedStreamer) kill() {
	if s == nil {
		return
	}
	s.cancel.Do(func() {
		if s.stdin != nil {
			_ = s.stdin.Close()
		}
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
	})
}

func serveSingleAgentBridgeSession(ctx context.Context, conn net.Conn, uid uint32, sessType, userName, fileSocketPath, fileAuthToken string, fwd *agentLogForwarder) error {
	var writeMu sync.Mutex
	send := func(msg bridgeAgentMsg) error {
		raw, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		raw = append(raw, '\n')
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		_, wErr := conn.Write(raw)
		_ = conn.SetWriteDeadline(time.Time{})
		return wErr
	}

	if err := send(bridgeAgentMsg{
		Type:           "hello",
		PID:            os.Getpid(),
		UID:            uid,
		SessionType:    sessType,
		User:           userName,
		FileSocketPath: strings.TrimSpace(fileSocketPath),
		FileAuthToken:  strings.TrimSpace(fileAuthToken),
	}); err != nil {
		return err
	}

	sessCtx, sessCancel := context.WithCancel(ctx)
	defer sessCancel()
	if fwd != nil {
		detachLogs := fwd.attach(sessCtx, uid, sessType, send)
		defer detachLogs()
	}

	var mu sync.Mutex
	owned := make(map[string]*agentOwnedStreamer)
	cleanupAll := func() {
		mu.Lock()
		all := make([]*agentOwnedStreamer, 0, len(owned))
		for k, s := range owned {
			all = append(all, s)
			delete(owned, k)
		}
		mu.Unlock()
		for _, s := range all {
			s.kill()
		}
	}
	defer cleanupAll()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	br := bufio.NewReaderSize(conn, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return err
		}
		var msg bridgeAgentMsg
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "start_streamer":
			binPath, bErr := resolveSessionStreamerExecutable(msg.AppExeDir, msg.SessionMode)
			if bErr != nil {
				_ = send(bridgeAgentMsg{
					Type:  "start_streamer_resp",
					ReqID: msg.ReqID,
					OK:    false,
					Error: bErr.Error(),
				})
				continue
			}
			args := []string{
				"--listen", msg.ListenTarget,
				"--watch-stdin",
				"--require-auth-stdin",
			}
			if strings.TrimSpace(msg.SessionMode) != "" {
				args = append(args, "--session-mode", strings.TrimSpace(msg.SessionMode))
			}
			if strings.TrimSpace(msg.LoginUser) != "" {
				args = append(args, "--login-user", strings.TrimSpace(msg.LoginUser))
			}

			cmd := exec.Command(binPath, args...)
			if fwd != nil {
				cmd.Stdout = fwd
				cmd.Stderr = fwd
			} else {
				cmd.Stdout = os.Stdout
				cmd.Stderr = os.Stderr
			}
			stdinPipe, pErr := cmd.StdinPipe()
			if pErr != nil {
				_ = send(bridgeAgentMsg{
					Type:  "start_streamer_resp",
					ReqID: msg.ReqID,
					OK:    false,
					Error: pErr.Error(),
				})
				continue
			}
			if sErr := cmd.Start(); sErr != nil {
				_ = stdinPipe.Close()
				_ = send(bridgeAgentMsg{
					Type:  "start_streamer_resp",
					ReqID: msg.ReqID,
					OK:    false,
					Error: sErr.Error(),
				})
				continue
			}
			if _, wErr := io.WriteString(stdinPipe, "AUTH "+msg.AuthToken+"\n"); wErr != nil {
				_ = stdinPipe.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				_ = send(bridgeAgentMsg{
					Type:  "start_streamer_resp",
					ReqID: msg.ReqID,
					OK:    false,
					Error: wErr.Error(),
				})
				continue
			}

			st := &agentOwnedStreamer{
				id:    msg.StreamerID,
				cmd:   cmd,
				stdin: stdinPipe,
			}
			mu.Lock()
			owned[msg.StreamerID] = st
			mu.Unlock()

			go func(id string, c *exec.Cmd) {
				_ = c.Wait()
				mu.Lock()
				delete(owned, id)
				mu.Unlock()
				_ = send(bridgeAgentMsg{
					Type:       "streamer_exited",
					StreamerID: id,
				})
			}(msg.StreamerID, cmd)

			_ = send(bridgeAgentMsg{
				Type:         "start_streamer_resp",
				ReqID:        msg.ReqID,
				OK:           true,
				ListenTarget: msg.ListenTarget,
			})

		case "stop_streamer":
			mu.Lock()
			st := owned[msg.StreamerID]
			delete(owned, msg.StreamerID)
			mu.Unlock()
			if st != nil {
				st.kill()
			}

		case "notify_file_perm":
			notifyDarwinFilePermissionDenied(msg.PeerName, msg.TargetPath)
		}
	}
}
