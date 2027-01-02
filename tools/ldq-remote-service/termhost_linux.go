//go:build linux

package tunnel

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

const termHostBinName = "ldq-term-host"

var linuxTermHostStageMu sync.Mutex

func locateTermHostExecutable() string {
	var cands []string
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		dir := filepath.Dir(exe)
		cands = append(cands, filepath.Join(dir, termHostBinName))
	}
	cands = append(cands,
		"/opt/ldq-remote/"+termHostBinName,
		"/opt/ldq-remote/bin/"+termHostBinName,
		"/usr/local/bin/"+termHostBinName,
		"/usr/bin/"+termHostBinName,
	)
	for _, cand := range cands {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func linuxTermHostStageRoot() string {
	if os.Geteuid() == 0 {
		return "/var/lib/ldq-remote/term-host"
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "ldq-remote", "term-host")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".local", "share", "ldq-remote", "term-host")
	}
	return filepath.Join(os.TempDir(), "ldq-remote-term-host")
}

func stageTermHostBinary() (string, error) {
	src := locateTermHostExecutable()
	if src == "" {
		return "", errTermHostUnavailable
	}
	linuxTermHostStageMu.Lock()
	defer linuxTermHostStageMu.Unlock()

	raw, err := os.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", src, err)
	}
	sum := sha256.Sum256(raw)
	hash12 := hex.EncodeToString(sum[:])[:12]

	root := linuxTermHostStageRoot()
	verDir := filepath.Join(root, hash12)
	dst := filepath.Join(verDir, termHostBinName)

	if st, err := os.Stat(dst); err != nil || st.Size() != int64(len(raw)) {
		if err := os.MkdirAll(verDir, 0o755); err != nil {
			return src, nil
		}
		tmp := dst + ".tmp"
		if err := os.WriteFile(tmp, raw, 0o755); err != nil {
			return src, nil
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			if _, sErr := os.Stat(dst); sErr != nil {
				return src, nil
			}
		}
		_ = os.Chmod(dst, 0o755)
	}
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if e.IsDir() && e.Name() != hash12 {
				_ = os.RemoveAll(filepath.Join(root, e.Name()))
			}
		}
	}
	return dst, nil
}

func dialTermHostSocket(sessionID string, timeout time.Duration) (net.Conn, error) {
	activeUID := termhostproto.LookupLinuxActiveUID()
	deadline := time.Now().Add(timeout)
	for {
		if path := termhostproto.FindSocketPathForSession(sessionID, activeUID); path != "" {
			if c, err := net.DialTimeout("unix", path, 500*time.Millisecond); err == nil {
				return c, nil
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("connect term-host %s timeout", sessionID)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func dialTermHostConn(sessionID string, timeout time.Duration) (io.ReadWriteCloser, error) {
	return dialTermHostSocket(sessionID, timeout)
}

func callTermHostRPC(sessionID string, req termhostproto.HelloRequest, timeout time.Duration) (termhostproto.HelloResponse, error) {
	conn, err := dialTermHostSocket(sessionID, timeout)
	if err != nil {
		return termhostproto.HelloResponse{}, err
	}
	defer conn.Close()
	rpcTimeout := timeout
	if rpcTimeout <= 0 {
		rpcTimeout = 2 * time.Second
	}
	_ = conn.SetDeadline(time.Now().Add(rpcTimeout))
	if err := termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, req); err != nil {
		return termhostproto.HelloResponse{}, err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp); err != nil {
		return termhostproto.HelloResponse{}, err
	}
	return resp, nil
}

func discoverExternalTermHostIDs() []string {
	socks := termhostproto.DiscoverSessionSockets(termhostproto.LookupLinuxActiveUID())
	if len(socks) == 0 {
		return nil
	}
	out := make([]string, 0, len(socks))
	for _, s := range socks {
		c, err := net.DialTimeout("unix", s.Path, 200*time.Millisecond)
		if err != nil {
			_ = os.Remove(s.Path)
			continue
		}
		_ = c.Close()
		out = append(out, s.SessionID)
	}
	return out
}

type termHostBackend struct {
	sessionID string
	conn      net.Conn
	metaMu    sync.Mutex
	meta      termhostproto.SessionMeta

	wMu      sync.Mutex
	closed   atomic.Bool
	detached atomic.Bool
	exitCode atomic.Int32
	exitSeen atomic.Bool
	eof      bool
	readBuf  []byte

	titleCbMu sync.Mutex
	onTitle   func(title string)
}

func attachExternalTermHost(sessionID string) (terminalProcessBackend, termhostproto.SessionMeta, error) {
	return attachExternalTermHostSized(sessionID, 0, 0)
}

func attachExternalTermHostSized(sessionID string, cols, rows uint16) (terminalProcessBackend, termhostproto.SessionMeta, error) {
	conn, err := dialTermHostSocket(sessionID, 4*time.Second)
	if err != nil {
		return nil, termhostproto.SessionMeta{}, err
	}
	// Bound the hello handshake so a hung/deadlocked term-host daemon can never stall
	// get_status, ctl.sock/status.sock, or service shutdown.
	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	req := termhostproto.HelloRequest{
		Action:     "attach",
		RenderMode: "vt",
		LastSeq:    0,
	}
	if cols > 0 && rows > 0 {
		req.Cols, req.Rows = termhostproto.ClampSize(cols, rows)
	}
	if err := termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, req); err != nil {
		_ = conn.Close()
		return nil, termhostproto.SessionMeta{}, err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp); err != nil {
		_ = conn.Close()
		return nil, termhostproto.SessionMeta{}, err
	}
	_ = conn.SetDeadline(time.Time{})
	if !resp.OK || resp.Info == nil {
		_ = conn.Close()
		msg := resp.Error
		if msg == "" {
			msg = "attach daemon failed"
		}
		return nil, termhostproto.SessionMeta{}, errors.New(msg)
	}
	b := &termHostBackend{
		sessionID: sessionID,
		conn:      conn,
		meta:      *resp.Info,
	}
	return b, *resp.Info, nil
}

func (b *termHostBackend) SetTitleCallback(fn func(title string)) {
	b.titleCbMu.Lock()
	b.onTitle = fn
	b.titleCbMu.Unlock()
}

func (b *termHostBackend) IsDetached() bool {
	return b.detached.Load()
}

func (b *termHostBackend) SawExit() bool {
	return b.exitSeen.Load()
}

func (b *termHostBackend) Detach() error {
	b.detached.Store(true)
	b.closed.Store(true)
	return b.conn.Close()
}

func (b *termHostBackend) Rename(title string) (TerminalSessionInfo, bool) {
	resp, err := callTermHostRPC(b.sessionID, termhostproto.HelloRequest{
		Action: "rename",
		Title:  title,
	}, 3*time.Second)
	if err != nil || !resp.OK || resp.Info == nil {
		return TerminalSessionInfo{}, false
	}
	b.metaMu.Lock()
	b.meta = *resp.Info
	info := sessionMetaToInfo(b.meta)
	b.metaMu.Unlock()
	return info, true
}

func (b *termHostBackend) SetSortOrder(order int64) bool {
	resp, err := callTermHostRPC(b.sessionID, termhostproto.HelloRequest{
		Action:    "set_order",
		SortOrder: order,
	}, 2*time.Second)
	if err != nil || !resp.OK || resp.Info == nil {
		return false
	}
	b.metaMu.Lock()
	b.meta = *resp.Info
	b.metaMu.Unlock()
	return true
}

func (b *termHostBackend) Snapshot() ([]byte, bool) {
	conn, err := dialTermHostSocket(b.sessionID, 3*time.Second)
	if err != nil {
		return nil, false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action:     "snapshot",
		RenderMode: "vt",
	}); err != nil {
		return nil, false
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp); err != nil || !resp.OK {
		return nil, false
	}
	var out []byte
	for {
		mt, payload, err := termhostproto.ReadFrame(conn)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, len(out) > 0
			}
			return nil, false
		}
		if mt != termhostproto.MsgData || len(payload) <= 8 {
			continue
		}
		chunk := payload[8:]
		if len(out)+len(chunk) > termMaxFramePayload {
			return nil, false
		}
		out = append(out, chunk...)
	}
}

func (b *termHostBackend) Read(p []byte) (int, error) {
	if len(b.readBuf) > 0 {
		n := copy(p, b.readBuf)
		b.readBuf = b.readBuf[n:]
		return n, nil
	}
	if b.eof {
		return 0, io.EOF
	}
	for {
		mt, payload, err := termhostproto.ReadFrame(b.conn)
		if err != nil {
			b.eof = true
			return 0, err
		}
		switch mt {
		case termhostproto.MsgData:
			if len(payload) <= 8 {
				continue
			}
			data := payload[8:]
			n := copy(p, data)
			if n < len(data) {
				b.readBuf = append(b.readBuf[:0], data[n:]...)
			}
			return n, nil
		case termhostproto.MsgTitle:
			title := string(payload)
			b.metaMu.Lock()
			b.meta.Title = title
			b.metaMu.Unlock()
			b.titleCbMu.Lock()
			cb := b.onTitle
			b.titleCbMu.Unlock()
			if cb != nil {
				cb(title)
			}
		case termhostproto.MsgExit:
			if len(payload) >= 4 {
				b.exitCode.Store(int32(binary.BigEndian.Uint32(payload[:4])))
				b.exitSeen.Store(true)
			}
			b.eof = true
			return 0, io.EOF
		}
	}
}

func (b *termHostBackend) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.wMu.Lock()
	defer b.wMu.Unlock()
	if b.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	if err := termhostproto.WriteFrame(b.conn, termhostproto.MsgData, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (b *termHostBackend) Resize(cols, rows uint16) error {
	b.wMu.Lock()
	defer b.wMu.Unlock()
	if b.closed.Load() {
		return nil
	}
	var buf [4]byte
	binary.BigEndian.PutUint16(buf[0:2], cols)
	binary.BigEndian.PutUint16(buf[2:4], rows)
	return termhostproto.WriteFrame(b.conn, termhostproto.MsgResize, buf[:])
}

func (b *termHostBackend) ForceResize(cols, rows uint16) error {
	return b.Resize(cols, rows)
}

func (b *termHostBackend) Kill() error {
	_, _ = callTermHostRPC(b.sessionID, termhostproto.HelloRequest{Action: "kill"}, 3*time.Second)
	b.closed.Store(true)
	return b.conn.Close()
}

func (b *termHostBackend) Wait() int {
	return int(b.exitCode.Load())
}

func (b *termHostBackend) Close() error {
	b.closed.Store(true)
	return b.conn.Close()
}

func (b *termHostBackend) PID() uint32 {
	b.metaMu.Lock()
	defer b.metaMu.Unlock()
	return b.meta.PID
}

func (b *termHostBackend) ShellID() string {
	b.metaMu.Lock()
	defer b.metaMu.Unlock()
	return b.meta.Shell
}

func (b *termHostBackend) ShellLabel() string {
	b.metaMu.Lock()
	defer b.metaMu.Unlock()
	return b.meta.ShellLabel
}

func (b *termHostBackend) ResolvedElevated() bool {
	b.metaMu.Lock()
	defer b.metaMu.Unlock()
	return b.meta.Elevated
}

func (b *termHostBackend) ResolvedUsername() string {
	b.metaMu.Lock()
	defer b.metaMu.Unlock()
	return b.meta.Username
}

func linuxTermHostLogPath() string {
	if os.Geteuid() == 0 {
		return "/var/log/ldq-remote/term-host.log"
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "ldq-remote", "term-host.log")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".config", "ldq-remote", "term-host.log")
	}
	return filepath.Join(os.TempDir(), "ldq-term-host.log")
}

func readFileTailLine(path string, maxBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, sErr := f.Stat(); sErr == nil && st.Size() > maxBytes {
		_, _ = f.Seek(st.Size()-maxBytes, io.SeekStart)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

func trySpawnTermHostBackend(spec terminalSpawnSpec, clientFP, clientName string) (terminalProcessBackend, termhostproto.SessionMeta, bool, error) {
	exePath, err := stageTermHostBinary()
	if err != nil {
		if errors.Is(err, errTermHostUnavailable) {
			return nil, termhostproto.SessionMeta{}, false, nil
		}
		return nil, termhostproto.SessionMeta{}, false, err
	}

	ident, iErr := resolveLinuxTargetIdentity(spec)
	if iErr != nil {
		return nil, termhostproto.SessionMeta{}, true, iErr
	}

	cols, rows := termhostproto.ClampSize(spec.Cols, spec.Rows)
	args := []string{
		"daemon",
		"-session", spec.SessionID,
		"-cols", fmt.Sprintf("%d", cols),
		"-rows", fmt.Sprintf("%d", rows),
		"-uid", fmt.Sprintf("%d", ident.uid),
		"-gid", fmt.Sprintf("%d", ident.gid),
	}
	if ident.username != "" {
		args = append(args, "-user", ident.username)
	}
	cwd := strings.TrimSpace(spec.Cwd)
	if cwd == "" {
		cwd = ident.homeDir
	}
	if cwd != "" {
		args = append(args, "-cwd", cwd)
	}
	if strings.TrimSpace(spec.Shell) != "" {
		args = append(args, "-shell", strings.TrimSpace(spec.Shell))
	}
	if strings.TrimSpace(spec.Title) != "" {
		args = append(args, "-title", strings.TrimSpace(spec.Title))
	}
	if strings.TrimSpace(clientFP) != "" {
		args = append(args, "-owner-fp", normalizeShortStatusFP(clientFP))
	}
	if strings.TrimSpace(clientName) != "" {
		args = append(args, "-owner-name", SanitizeDeviceName(clientName))
	}

	logPath := linuxTermHostLogPath()
	var stderrFile *os.File
	if mkErr := os.MkdirAll(filepath.Dir(logPath), 0o755); mkErr == nil {
		if f, oErr := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); oErr == nil {
			stderrFile = f
		}
	}

	cmd := exec.Command(exePath, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = stderrFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	startErr := cmd.Start()
	if stderrFile != nil {
		_ = stderrFile.Close()
	}
	if startErr != nil {
		return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{
			Code:    TerminalErrCodeSpawnFailed,
			Message: fmt.Sprintf("启动常驻终端守护进程失败: %v", startErr),
		}
	}

	exitCh := make(chan error, 1)
	go func() {
		exitCh <- cmd.Wait()
	}()

	activeUID := termhostproto.LookupLinuxActiveUID()
	deadline := time.Now().Add(4 * time.Second)
	var aErr error
	for {
		if path := termhostproto.FindSocketPathForSession(spec.SessionID, activeUID); path != "" {
			var b terminalProcessBackend
			var meta termhostproto.SessionMeta
			b, meta, aErr = attachExternalTermHost(spec.SessionID)
			if aErr == nil {
				return b, meta, true, nil
			}
		}
		select {
		case wErr := <-exitCh:
			tail := readFileTailLine(logPath, 4096)
			log.Printf("[terminal] ldq-term-host 提前退出: session=%s err=%v tail=%s", spec.SessionID, wErr, tail)
			msg := fmt.Sprintf("常驻终端守护进程提前退出: %v", wErr)
			if tail != "" {
				msg = fmt.Sprintf("常驻终端守护进程启动失败: %s", tail)
			}
			return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{
				Code:    TerminalErrCodeSpawnFailed,
				Message: msg,
			}
		default:
		}
		if time.Now().After(deadline) {
			tail := readFileTailLine(logPath, 4096)
			log.Printf("[terminal] 连接 ldq-term-host 超时: session=%s err=%v tail=%s", spec.SessionID, aErr, tail)
			msg := fmt.Sprintf("连接常驻终端守护进程超时: %s", spec.SessionID)
			if tail != "" {
				msg = fmt.Sprintf("连接常驻终端守护进程超时 (%s)", tail)
			}
			return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{
				Code:    TerminalErrCodeSpawnFailed,
				Message: msg,
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
}
