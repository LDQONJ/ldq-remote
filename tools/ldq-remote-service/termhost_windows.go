//go:build windows

package tunnel

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/windows"
)

const (
	termHostExeName       = "ldq-term-host.exe"
	thCreateBreakawayJob  = 0x01000000
	thDetachedProcess     = 0x00000008
	thCreateNewProcGroup  = 0x00000200
)

var (
	termHostStageMu sync.Mutex
)

func locateTermHostExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	cand := filepath.Join(filepath.Dir(exe), termHostExeName)
	if st, err := os.Stat(cand); err == nil && !st.IsDir() {
		return cand
	}
	return ""
}

func termHostStageRoot() string {
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		return filepath.Join(pd, "LDQRemote", "term-host")
	}
	if la := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); la != "" {
		return filepath.Join(la, "LDQRemote", "term-host")
	}
	return filepath.Join(os.TempDir(), "LDQRemote", "term-host")
}

// stageTermHostBinary copies ldq-term-host.exe into a versioned <hash12>/ subdirectory
// so updating the service or ldq-term-host.exe never overwrites or kills live daemons.
func stageTermHostBinary() (string, error) {
	src := locateTermHostExecutable()
	if src == "" {
		return "", errTermHostUnavailable
	}
	termHostStageMu.Lock()
	defer termHostStageMu.Unlock()

	raw, err := os.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", src, err)
	}
	sum := sha256.Sum256(raw)
	hash12 := hex.EncodeToString(sum[:])[:12]

	root := termHostStageRoot()
	verDir := filepath.Join(root, hash12)
	dst := filepath.Join(verDir, termHostExeName)

	if st, err := os.Stat(dst); err != nil || st.Size() != int64(len(raw)) {
		if err := os.MkdirAll(verDir, 0755); err != nil {
			// Fallback to direct exe path if staging dir isn't writable.
			return src, nil
		}
		tmp := dst + ".tmp"
		if err := os.WriteFile(tmp, raw, 0755); err != nil {
			return src, nil
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			if _, sErr := os.Stat(dst); sErr != nil {
				return src, nil
			}
		}
	}

	// If an explicit side-by-side OpenConsole.exe exists next to ldq-term-host.exe,
	// stage it into verDir too so ResolveOpenConsolePath finds it beside the staged daemon.
	ocSrc := filepath.Join(filepath.Dir(src), "OpenConsole.exe")
	if ocRaw, ocErr := os.ReadFile(ocSrc); ocErr == nil && len(ocRaw) >= 64*1024 {
		ocDst := filepath.Join(verDir, "OpenConsole.exe")
		if st, sErr := os.Stat(ocDst); sErr != nil || st.Size() != int64(len(ocRaw)) {
			ocTmp := ocDst + ".tmp"
			if wErr := os.WriteFile(ocTmp, ocRaw, 0755); wErr == nil {
				if rErr := os.Rename(ocTmp, ocDst); rErr != nil {
					_ = os.Remove(ocTmp)
				}
			}
		}
	}

	// Best-effort prune of old inactive version directories (Windows blocks deleting running binaries).
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if e.IsDir() && e.Name() != hash12 {
				_ = os.RemoveAll(filepath.Join(root, e.Name()))
			}
		}
	}
	return dst, nil
}

type thOverlappedPipe struct {
	h      windows.Handle
	rEvent windows.Handle
	wEvent windows.Handle
	rOv    windows.Overlapped
	wOv    windows.Overlapped
	rN     uint32
	wN     uint32
	rBuf   []byte
	wBuf   []byte
	rMu    sync.Mutex
	wMu    sync.Mutex
	cOnce  sync.Once
	closed atomic.Bool
}

func newTHOverlappedPipe(h windows.Handle) (*thOverlappedPipe, error) {
	re, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	we, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(re)
		return nil, err
	}
	return &thOverlappedPipe{
		h:      h,
		rEvent: re,
		wEvent: we,
		rBuf:   make([]byte, 64*1024),
		wBuf:   make([]byte, 64*1024),
	}, nil
}

func (p *thOverlappedPipe) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	p.rMu.Lock()
	defer p.rMu.Unlock()
	if p.closed.Load() {
		return 0, io.EOF
	}
	nWant := len(buf)
	if nWant > len(p.rBuf) {
		nWant = len(p.rBuf)
	}
	_ = windows.ResetEvent(p.rEvent)
	p.rOv = windows.Overlapped{HEvent: p.rEvent}
	p.rN = 0

	var pinner runtime.Pinner
	pinner.Pin(&p.rOv)
	pinner.Pin(&p.rN)
	pinner.Pin(&p.rBuf[0])
	defer pinner.Unpin()

	err := windows.ReadFile(p.h, p.rBuf[:nWant], &p.rN, &p.rOv)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		err = windows.GetOverlappedResult(p.h, &p.rOv, &p.rN, true)
	} else if err == nil && p.rN == 0 && p.rOv.InternalHigh > 0 {
		p.rN = uint32(p.rOv.InternalHigh)
	}
	n := int(p.rN)
	if n > nWant {
		n = nWant
	}
	if n > 0 {
		copy(buf, p.rBuf[:n])
	}
	runtime.KeepAlive(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) || errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			return n, io.EOF
		}
		return n, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (p *thOverlappedPipe) Write(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	p.wMu.Lock()
	defer p.wMu.Unlock()

	var pinner runtime.Pinner
	pinner.Pin(&p.wOv)
	pinner.Pin(&p.wN)
	pinner.Pin(&p.wBuf[0])
	defer pinner.Unpin()

	total := 0
	for total < len(buf) {
		if p.closed.Load() {
			return total, io.ErrClosedPipe
		}
		chunk := len(buf) - total
		if chunk > len(p.wBuf) {
			chunk = len(p.wBuf)
		}
		copy(p.wBuf[:chunk], buf[total:total+chunk])
		_ = windows.ResetEvent(p.wEvent)
		p.wOv = windows.Overlapped{HEvent: p.wEvent}
		p.wN = 0
		err := windows.WriteFile(p.h, p.wBuf[:chunk], &p.wN, &p.wOv)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			err = windows.GetOverlappedResult(p.h, &p.wOv, &p.wN, true)
		} else if err == nil && p.wN == 0 && p.wOv.InternalHigh > 0 {
			p.wN = uint32(p.wOv.InternalHigh)
		}
		n := int(p.wN)
		runtime.KeepAlive(p)
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (p *thOverlappedPipe) Close() error {
	p.cOnce.Do(func() {
		p.closed.Store(true)
		rLocked, wLocked := false, false
		deadline := time.Now().Add(400 * time.Millisecond)
		for (!rLocked || !wLocked) && time.Now().Before(deadline) {
			_, _, _ = procCancelIoExTerm.Call(uintptr(p.h), 0)
			if !rLocked {
				rLocked = p.rMu.TryLock()
			}
			if !wLocked {
				wLocked = p.wMu.TryLock()
			}
			if !rLocked || !wLocked {
				time.Sleep(5 * time.Millisecond)
			}
		}
		_ = windows.CloseHandle(p.h)
		if rLocked && wLocked {
			_ = windows.CloseHandle(p.rEvent)
			_ = windows.CloseHandle(p.wEvent)
			p.wMu.Unlock()
			p.rMu.Unlock()
		} else {
			if wLocked {
				p.wMu.Unlock()
			}
			if rLocked {
				p.rMu.Unlock()
			}
			go func() {
				p.rMu.Lock()
				p.wMu.Lock()
				_ = windows.CloseHandle(p.rEvent)
				_ = windows.CloseHandle(p.wEvent)
				p.wMu.Unlock()
				p.rMu.Unlock()
			}()
		}
	})
	return nil
}

func dialTermHostPipe(sessionID string, timeout time.Duration) (*thOverlappedPipe, error) {
	namePtr, err := windows.UTF16PtrFromString(termhostproto.PipePathForSession(sessionID))
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		h, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if err == nil {
			p, pErr := newTHOverlappedPipe(h)
			if pErr != nil {
				_ = windows.CloseHandle(h)
				return nil, pErr
			}
			return p, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		if errors.Is(err, windows.ERROR_PIPE_BUSY) {
			time.Sleep(25 * time.Millisecond)
		} else {
			time.Sleep(40 * time.Millisecond)
		}
	}
}

func dialTermHostConn(sessionID string, timeout time.Duration) (io.ReadWriteCloser, error) {
	return dialTermHostPipe(sessionID, timeout)
}

func callTermHostRPC(sessionID string, req termhostproto.HelloRequest, timeout time.Duration) (termhostproto.HelloResponse, error) {
	p, err := dialTermHostPipe(sessionID, timeout)
	if err != nil {
		return termhostproto.HelloResponse{}, err
	}
	defer p.Close()
	if err := termhostproto.WriteJSONFrame(p, termhostproto.MsgHello, req); err != nil {
		return termhostproto.HelloResponse{}, err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(p, termhostproto.MsgHelloResp, &resp); err != nil {
		return termhostproto.HelloResponse{}, err
	}
	return resp, nil
}

func discoverExternalTermHostIDs() []string {
	pattern, err := windows.UTF16PtrFromString(termhostproto.PipeRoot + termhostproto.PipePrefix + "*")
	if err != nil {
		return nil
	}
	var fd windows.Win32finddata
	h, err := windows.FindFirstFile(pattern, &fd)
	if err != nil {
		return nil
	}
	defer windows.FindClose(h)

	var out []string
	for {
		name := windows.UTF16ToString(fd.FileName[:])
		if id, ok := termhostproto.SessionIDFromPipeName(name); ok {
			out = append(out, id)
		}
		if err := windows.FindNextFile(h, &fd); err != nil {
			break
		}
	}
	return out
}

type termHostBackend struct {
	sessionID string
	pipe      *thOverlappedPipe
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
	p, err := dialTermHostPipe(sessionID, 4*time.Second)
	if err != nil {
		return nil, termhostproto.SessionMeta{}, err
	}
	req := termhostproto.HelloRequest{
		Action:     "attach",
		RenderMode: "vt",
		LastSeq:    0,
	}
	if cols > 0 && rows > 0 {
		req.Cols, req.Rows = termhostproto.ClampSize(cols, rows)
	}
	if err := termhostproto.WriteJSONFrame(p, termhostproto.MsgHello, req); err != nil {
		_ = p.Close()
		return nil, termhostproto.SessionMeta{}, err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(p, termhostproto.MsgHelloResp, &resp); err != nil {
		_ = p.Close()
		return nil, termhostproto.SessionMeta{}, err
	}
	if !resp.OK || resp.Info == nil {
		_ = p.Close()
		msg := resp.Error
		if msg == "" {
			msg = "attach daemon failed"
		}
		return nil, termhostproto.SessionMeta{}, errors.New(msg)
	}
	b := &termHostBackend{
		sessionID: sessionID,
		pipe:      p,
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
	return b.pipe.Close()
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
	p, err := dialTermHostPipe(b.sessionID, 3*time.Second)
	if err != nil {
		return nil, false
	}
	defer p.Close()
	if err := termhostproto.WriteJSONFrame(p, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action:     "snapshot",
		RenderMode: "vt",
	}); err != nil {
		return nil, false
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(p, termhostproto.MsgHelloResp, &resp); err != nil || !resp.OK {
		return nil, false
	}
	var out []byte
	for {
		mt, payload, err := termhostproto.ReadFrame(p)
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
		mt, payload, err := termhostproto.ReadFrame(b.pipe)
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
	if err := termhostproto.WriteFrame(b.pipe, termhostproto.MsgData, p); err != nil {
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
	return termhostproto.WriteFrame(b.pipe, termhostproto.MsgResize, buf[:])
}

func (b *termHostBackend) ForceResize(cols, rows uint16) error {
	return b.Resize(cols, rows)
}

func (b *termHostBackend) Kill() error {
	_, _ = callTermHostRPC(b.sessionID, termhostproto.HelloRequest{Action: "kill"}, 3*time.Second)
	b.closed.Store(true)
	return b.pipe.Close()
}

func (b *termHostBackend) Wait() int {
	return int(b.exitCode.Load())
}

func (b *termHostBackend) Close() error {
	b.closed.Store(true)
	return b.pipe.Close()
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

func trySpawnTermHostBackend(spec terminalSpawnSpec, clientFP, clientName string) (terminalProcessBackend, termhostproto.SessionMeta, bool, error) {
	exePath, err := stageTermHostBinary()
	if err != nil {
		if errors.Is(err, errTermHostUnavailable) {
			return nil, termhostproto.SessionMeta{}, false, nil
		}
		return nil, termhostproto.SessionMeta{}, false, err
	}

	var (
		baseTok  windows.Token
		spawnTok windows.Token
		logonTok windows.Token
		profileH windows.Handle
		useUser  bool
		sddl     = systemAdminOnlyPipeSDDL
		cwd      string
		envPtr   *uint16
		envUTF16 []uint16
	)

	if isCurrentProcessLocalSystem() {
		useUser = true
		useExplicitLogon := spec.ForceLogon
		if !useExplicitLogon {
			var sid uint32
			baseTok, sid, err = queryActiveLoggedInUserToken()
			if err == nil {
				log.Printf("[terminal] daemon 复用活跃桌面会话令牌 (session=%d, elevated=%v)", sid, spec.Elevated)
			} else if spec.Username != "" && spec.Password != "" {
				useExplicitLogon = true
			} else {
				defaultUser := ""
				if uc := resolveConsoleUserContext(); uc.profileDir != "" {
					defaultUser = filepath.Base(uc.profileDir)
				}
				return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{
					Code:        TerminalErrCodeAuthRequired,
					Message:     "目标设备当前尚未登录桌面会话，请输入 Windows 用户名和密码（将在后台登录并保持锁屏）",
					NeedsLogon:  true,
					DefaultUser: defaultUser,
				}
			}
		}
		if useExplicitLogon {
			if spec.Username == "" || spec.Password == "" {
				return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{
					Code:       TerminalErrCodeAuthRequired,
					Message:    "请输入 Windows 用户名和密码",
					NeedsLogon: true,
				}
			}
			var cleanUser string
			logonTok, cleanUser, err = logonWindowsInteractiveUser(spec.Username, spec.Domain, spec.Password)
			if err != nil {
				return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{
					Code:       TerminalErrCodeAuthFailed,
					Message:    fmt.Sprintf("Windows 登录验证失败: %v（Microsoft 账户请使用账户密码，不支持 PIN）", err),
					NeedsLogon: true,
				}
			}
			baseTok = logonTok
			userPtr, _ := windows.UTF16PtrFromString(cleanUser)
			pi := winProfileInfoW{
				Size:     uint32(unsafe.Sizeof(winProfileInfoW{})),
				Flags:    winProfileInfoNoUI,
				UserName: userPtr,
			}
			if r1, _, lErr := procLoadUserProfileW.Call(uintptr(logonTok), uintptr(unsafe.Pointer(&pi))); r1 != 0 {
				profileH = pi.Profile
			} else {
				log.Printf("[terminal] ⚠️ daemon LoadUserProfileW 失败 (继续尝试): %v", lErr)
			}
		}
		if logonTok == 0 {
			defer baseTok.Close()
		}
		spawnTok, _, err = resolveElevatedOrBasePrimaryToken(baseTok, spec.Elevated)
		if err != nil {
			if profileH != 0 && logonTok != 0 {
				_, _, _ = procUnloadUserProfile.Call(uintptr(logonTok), uintptr(profileH))
			}
			if logonTok != 0 {
				_ = logonTok.Close()
			}
			return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: err.Error()}
		}
		defer spawnTok.Close()

		if sidStr := tokenUserSIDString(baseTok); sidStr != "" {
			sddl = fmt.Sprintf("D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;%s)", sidStr)
		}
		cwd = getTokenProfileDir(baseTok)
		if cwd == "" {
			cwd = resolveConsoleUserHomeDir()
		}
		var rawEnvBlock unsafe.Pointer
		if er1, _, eErr := procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&rawEnvBlock)), uintptr(baseTok), 0); er1 != 0 && rawEnvBlock != nil {
			envEntries := parseUTF16EnvBlock(rawEnvBlock)
			_, _, _ = procDestroyEnvBlock.Call(uintptr(rawEnvBlock))
			envUTF16 = encodeUTF16EnvBlock(envEntries)
			if len(envUTF16) > 0 {
				envPtr = &envUTF16[0]
			}
		} else {
			log.Printf("[terminal] ⚠️ daemon CreateEnvironmentBlock 失败，将回退继承默认环境: %v", eErr)
		}
	} else {
		cwd, _ = os.UserHomeDir()
		if tu, tErr := windows.GetCurrentProcessToken().GetTokenUser(); tErr == nil && tu != nil && tu.User.Sid != nil {
			if sidStr := tu.User.Sid.String(); sidStr != "" {
				sddl = fmt.Sprintf("D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;%s)", sidStr)
			}
		}
	}

	cols, rows := termhostproto.ClampSize(spec.Cols, spec.Rows)
	args := []string{
		"daemon",
		"-session", spec.SessionID,
		"-cols", fmt.Sprintf("%d", cols),
		"-rows", fmt.Sprintf("%d", rows),
		"-pipe-sddl", sddl,
	}
	if strings.TrimSpace(spec.Shell) != "" {
		args = append(args, "-shell", strings.TrimSpace(spec.Shell))
	}
	if strings.TrimSpace(spec.Title) != "" {
		args = append(args, "-title", strings.TrimSpace(spec.Title))
	}
	if strings.TrimSpace(cwd) != "" {
		args = append(args, "-cwd", cwd)
	}
	if strings.TrimSpace(clientFP) != "" {
		args = append(args, "-owner-fp", normalizeShortStatusFP(clientFP))
	}
	if strings.TrimSpace(clientName) != "" {
		args = append(args, "-owner-name", SanitizeDeviceName(clientName))
	}

	appPtr, _ := windows.UTF16PtrFromString(exePath)
	cmdPtr, err := windows.UTF16PtrFromString(buildEscapedCommandLine(exePath, args))
	if err != nil {
		return nil, termhostproto.SessionMeta{}, true, err
	}
	var cwdPtr *uint16
	if cwd != "" {
		cwdPtr, _ = windows.UTF16PtrFromString(cwd)
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE
	var pi windows.ProcessInformation

	// Omit CREATE_NEW_PROCESS_GROUP because it sets an inherited IGNORE_CTRL_C flag
	// that causes child ConPTY processes (e.g. ping.exe) to ignore Ctrl+C.
	flags := uint32(windows.CREATE_NO_WINDOW | thCreateBreakawayJob | thDetachedProcess | windows.CREATE_UNICODE_ENVIRONMENT)
	if useUser {
		err = windows.CreateProcessAsUser(spawnTok, appPtr, cmdPtr, nil, nil, false, flags, envPtr, cwdPtr, &si, &pi)
		if err != nil {
			flags &^= thCreateBreakawayJob
			err = windows.CreateProcessAsUser(spawnTok, appPtr, cmdPtr, nil, nil, false, flags, envPtr, cwdPtr, &si, &pi)
		}
	} else {
		err = windows.CreateProcess(appPtr, cmdPtr, nil, nil, false, flags, envPtr, cwdPtr, &si, &pi)
		if err != nil {
			flags &^= thCreateBreakawayJob
			err = windows.CreateProcess(appPtr, cmdPtr, nil, nil, false, flags, envPtr, cwdPtr, &si, &pi)
		}
	}
	if err != nil {
		if profileH != 0 && logonTok != 0 {
			_, _, _ = procUnloadUserProfile.Call(uintptr(logonTok), uintptr(profileH))
		}
		if logonTok != 0 {
			_ = logonTok.Close()
		}
		return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{
			Code:    TerminalErrCodeSpawnFailed,
			Message: fmt.Sprintf("启动常驻终端守护进程失败: %v", err),
		}
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)

	// Attach immediately to wait for readiness and start streaming.
	b, meta, aErr := attachExternalTermHost(spec.SessionID)
	if aErr != nil {
		return nil, termhostproto.SessionMeta{}, true, &terminalSpawnError{
			Code:    TerminalErrCodeSpawnFailed,
			Message: fmt.Sprintf("连接常驻终端守护进程失败: %v", aErr),
		}
	}
	return b, meta, true, nil
}
