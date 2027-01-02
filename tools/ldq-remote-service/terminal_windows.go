//go:build windows

package tunnel

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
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
	winLogonInteractive        = 2
	winLogonProviderDefault    = 0
	winProfileInfoNoUI         = 0x00000001
	winTokenElevationTypeLimit = 3 // TokenElevationTypeLimited
	winPipeOutbound            = 0x00000002
	winPipeInbound             = 0x00000001
	winPipeTypeByte            = 0x00000000
	winPipeReadModeByte        = 0x00000000
	winPipeWait                = 0x00000000
	winPipeBufSize             = 64 * 1024

	helperMsgInit  byte = 0x11
	helperMsgReady byte = 0x12
	helperMsgError byte = 0x13
	helperMsgData  byte = 0x14
	helperMsgResize byte = 0x15
	helperMsgExit  byte = 0x16
	helperMsgKill  byte = 0x17
)

var (
	modTermKernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procUpdateProcThreadAttribute  = modTermKernel32.NewProc("UpdateProcThreadAttribute")
	procCancelIoExTerm             = modTermKernel32.NewProc("CancelIoEx")
	procSetConsoleCtrlHandlerTerm  = modTermKernel32.NewProc("SetConsoleCtrlHandler")
	modTermAdvapi32                = windows.NewLazySystemDLL("advapi32.dll")
	procLogonUserW                 = modTermAdvapi32.NewProc("LogonUserW")
	modTermUserenv                 = windows.NewLazySystemDLL("userenv.dll")
	procLoadUserProfileW           = modTermUserenv.NewProc("LoadUserProfileW")
	procUnloadUserProfile          = modTermUserenv.NewProc("UnloadUserProfile")
	modTermWtsapi32                = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSEnumerateSessionsW      = modTermWtsapi32.NewProc("WTSEnumerateSessionsW")
	procWTSFreeMemory              = modTermWtsapi32.NewProc("WTSFreeMemory")
)

type winProfileInfoW struct {
	Size        uint32
	Flags       uint32
	UserName    *uint16
	ProfilePath *uint16
	DefaultPath *uint16
	ServerName  *uint16
	PolicyPath  *uint16
	Profile     windows.Handle
}

type winWTSSessionInfoW struct {
	SessionID       uint32
	WinStationName  *uint16
	State           uint32
}

func isCurrentProcessLocalSystem() bool {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return false
	}
	sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return false
	}
	return windows.EqualSid(tu.User.Sid, sysSID)
}

func discoverPlatformShells() []TerminalShellOption {
	return DiscoverWindowsShells("")
}

func findExeInPaths(name string, extraDirs []string) string {
	for _, dir := range extraDirs {
		d := strings.TrimSpace(dir)
		if d == "" {
			continue
		}
		cand := filepath.Join(d, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(name); err == nil && strings.TrimSpace(p) != "" {
		return p
	}
	return ""
}

// DiscoverWindowsShells locates available Windows shells in priority order:
// pwsh.exe -> powershell.exe -> cmd.exe.
func DiscoverWindowsShells(extraPathEnv string) []TerminalShellOption {
	var extraDirs []string
	if strings.TrimSpace(extraPathEnv) != "" {
		extraDirs = append(extraDirs, filepath.SplitList(extraPathEnv)...)
	}
	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	progFiles := strings.TrimSpace(os.Getenv("ProgramFiles"))
	if progFiles == "" {
		progFiles = `C:\Program Files`
	}
	progFiles86 := strings.TrimSpace(os.Getenv("ProgramFiles(x86)"))
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))

	pwshDirs := append([]string{}, extraDirs...)
	pwshDirs = append(pwshDirs,
		filepath.Join(progFiles, "PowerShell", "7"),
		filepath.Join(progFiles, "PowerShell", "7-preview"),
	)
	if progFiles86 != "" {
		pwshDirs = append(pwshDirs, filepath.Join(progFiles86, "PowerShell", "7"))
	}
	if localAppData != "" {
		pwshDirs = append(pwshDirs, filepath.Join(localAppData, "Microsoft", "WindowsApps"))
	}

	var out []TerminalShellOption
	if pwsh := findExeInPaths("pwsh.exe", pwshDirs); pwsh != "" {
		out = append(out, TerminalShellOption{
			ID:    "pwsh",
			Label: "PowerShell 7",
			Path:  pwsh,
		})
	}

	psDirs := append([]string{filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0")}, extraDirs...)
	if ps := findExeInPaths("powershell.exe", psDirs); ps != "" {
		out = append(out, TerminalShellOption{
			ID:    "powershell",
			Label: "PowerShell",
			Path:  ps,
		})
	}

	cmdDirs := append([]string{filepath.Join(sysRoot, "System32")}, extraDirs...)
	if cmd := findExeInPaths("cmd.exe", cmdDirs); cmd != "" {
		out = append(out, TerminalShellOption{
			ID:    "cmd",
			Label: "命令提示符",
			Path:  cmd,
		})
	}
	return out
}

func resolveWindowsShell(requested, extraPathEnv string) (TerminalShellOption, []string, error) {
	shells := DiscoverWindowsShells(extraPathEnv)
	if len(shells) == 0 {
		return TerminalShellOption{}, nil, errors.New("未找到可用的 Windows 终端程序 (pwsh/powershell/cmd)")
	}
	want := strings.ToLower(strings.TrimSpace(requested))
	var chosen TerminalShellOption
	if want == "" || want == "auto" {
		chosen = shells[0]
	} else {
		found := false
		for _, s := range shells {
			if strings.EqualFold(s.ID, want) {
				chosen = s
				found = true
				break
			}
		}
		if !found {
			return TerminalShellOption{}, nil, fmt.Errorf("未找到指定的终端程序: %s", requested)
		}
	}
	var args []string
	switch chosen.ID {
	case "pwsh", "powershell":
		args = []string{"-NoLogo"}
	}
	return chosen, args, nil
}

func parseUTF16EnvBlock(block unsafe.Pointer) []string {
	if block == nil {
		return nil
	}
	var res []string
	ptr := (*uint16)(block)
	for {
		if *ptr == 0 {
			break
		}
		var chars []uint16
		for *ptr != 0 {
			chars = append(chars, *ptr)
			ptr = (*uint16)(unsafe.Add(unsafe.Pointer(ptr), 2))
		}
		res = append(res, windows.UTF16ToString(chars))
		ptr = (*uint16)(unsafe.Add(unsafe.Pointer(ptr), 2))
	}
	return res
}

func mergeEnvSlice(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	seen := make(map[string]int, len(base)+len(overrides))
	for _, entry := range base {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		k := strings.ToUpper(entry[:idx])
		seen[k] = len(out)
		out = append(out, entry)
	}
	for k, v := range overrides {
		up := strings.ToUpper(strings.TrimSpace(k))
		if up == "" {
			continue
		}
		pair := k + "=" + v
		if pos, ok := seen[up]; ok {
			out[pos] = pair
		} else {
			seen[up] = len(out)
			out = append(out, pair)
		}
	}
	return out
}

func encodeUTF16EnvBlock(entries []string) []uint16 {
	var buf []uint16
	for _, e := range entries {
		u16, err := windows.UTF16FromString(e)
		if err != nil {
			continue
		}
		buf = append(buf, u16...)
	}
	buf = append(buf, 0)
	return buf
}

func lookupEnvValue(entries []string, key string) string {
	for _, e := range entries {
		idx := strings.IndexByte(e, '=')
		if idx > 0 && strings.EqualFold(e[:idx], key) {
			return e[idx+1:]
		}
	}
	return ""
}

func lookupTokenAccountName(tok windows.Token) string {
	tu, err := tok.GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return ""
	}
	acc, dom, _, err := tu.User.Sid.LookupAccount("")
	if err != nil {
		return ""
	}
	if dom != "" && !strings.EqualFold(dom, "BUILTIN") {
		return dom + `\` + acc
	}
	return acc
}

func getTokenProfileDir(tok windows.Token) string {
	var n uint32 = 260
	for attempt := 0; attempt < 2; attempt++ {
		buf := make([]uint16, n)
		r1, _, _ := procGetUserProfileDirW.Call(
			uintptr(tok),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&n)),
		)
		if r1 != 0 {
			return strings.TrimSpace(windows.UTF16ToString(buf))
		}
		if n == 0 || n > 4096 {
			break
		}
	}
	return ""
}

func resolveElevatedOrBasePrimaryToken(baseTok windows.Token, wantElevated bool) (windows.Token, bool, error) {
	srcTok := baseTok
	var linkedTok windows.Token

	if wantElevated {
		var elevType uint32
		var outLen uint32
		err := windows.GetTokenInformation(baseTok, windows.TokenElevationType, (*byte)(unsafe.Pointer(&elevType)), uint32(unsafe.Sizeof(elevType)), &outLen)
		if err == nil && elevType == winTokenElevationTypeLimit {
			var linked struct {
				Token windows.Token
			}
			var linkedLen uint32
			if lErr := windows.GetTokenInformation(baseTok, windows.TokenLinkedToken, (*byte)(unsafe.Pointer(&linked)), uint32(unsafe.Sizeof(linked)), &linkedLen); lErr == nil && linked.Token != 0 {
				linkedTok = linked.Token
				srcTok = linkedTok
			}
		}
	}
	if linkedTok != 0 {
		defer linkedTok.Close()
	}

	var primary windows.Token
	if err := windows.DuplicateTokenEx(
		srcTok,
		windows.MAXIMUM_ALLOWED,
		nil,
		windows.SecurityImpersonation,
		windows.TokenPrimary,
		&primary,
	); err != nil {
		return 0, false, fmt.Errorf("复制用户令牌失败: %w", err)
	}
	return primary, primary.IsElevated(), nil
}

func queryActiveLoggedInUserToken() (windows.Token, uint32, error) {
	trySession := func(sid uint32) (windows.Token, bool) {
		if sid == 0 || sid == 0xFFFFFFFF {
			return 0, false
		}
		var tok windows.Token
		r1, _, _ := procWTSQueryUserToken.Call(uintptr(sid), uintptr(unsafe.Pointer(&tok)))
		if r1 != 0 && tok != 0 {
			return tok, true
		}
		return 0, false
	}

	if sid := currentConsoleSessionID(); sid != 0 {
		if tok, ok := trySession(sid); ok {
			return tok, sid, nil
		}
	}

	var pInfo *winWTSSessionInfoW
	var count uint32
	r1, _, _ := procWTSEnumerateSessionsW.Call(0, 0, 1, uintptr(unsafe.Pointer(&pInfo)), uintptr(unsafe.Pointer(&count)))
	if r1 != 0 && pInfo != nil {
		defer procWTSFreeMemory.Call(uintptr(unsafe.Pointer(pInfo)))
		sessions := unsafe.Slice(pInfo, count)
		// Prefer WTSActive (0) first, then WTSDisconnected (4).
		for _, wantState := range []uint32{0, 4} {
			for _, s := range sessions {
				if s.SessionID == 0 || s.State != wantState {
					continue
				}
				if tok, ok := trySession(s.SessionID); ok {
					return tok, s.SessionID, nil
				}
			}
		}
	}
	return 0, 0, errors.New("no logged-in desktop session")
}

func logonWindowsInteractiveUser(rawUser, rawDomain, password string) (windows.Token, string, error) {
	user := strings.TrimSpace(rawUser)
	domain := strings.TrimSpace(rawDomain)
	if user == "" {
		return 0, "", errors.New("未填写 Windows 用户名")
	}
	if domain == "" {
		if idx := strings.IndexByte(user, '\\'); idx > 0 {
			domain = strings.TrimSpace(user[:idx])
			user = strings.TrimSpace(user[idx+1:])
		}
	}

	tryLogon := func(u, d, p string) (windows.Token, error) {
		uPtr, err := windows.UTF16PtrFromString(u)
		if err != nil {
			return 0, err
		}
		var dPtr *uint16
		if d != "" {
			dPtr, err = windows.UTF16PtrFromString(d)
			if err != nil {
				return 0, err
			}
		}
		pPtr, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return 0, err
		}
		var tok windows.Token
		r1, _, callErr := procLogonUserW.Call(
			uintptr(unsafe.Pointer(uPtr)),
			uintptr(unsafe.Pointer(dPtr)),
			uintptr(unsafe.Pointer(pPtr)),
			winLogonInteractive,
			winLogonProviderDefault,
			uintptr(unsafe.Pointer(&tok)),
		)
		if r1 == 0 || tok == 0 {
			return 0, callErr
		}
		return tok, nil
	}

	var tok windows.Token
	var err error
	if domain != "" {
		tok, err = tryLogon(user, domain, password)
	} else if strings.Contains(user, "@") {
		tok, err = tryLogon(user, "", password)
	} else {
		tok, err = tryLogon(user, ".", password)
		if err != nil {
			if tok2, err2 := tryLogon(user, "", password); err2 == nil {
				tok, err = tok2, nil
			}
		}
	}
	if err != nil {
		return 0, "", err
	}
	return tok, user, nil
}

// =========================================================================
// Direct in-process ConPTY backend (used in terminal-helper or non-SYSTEM mode)
// =========================================================================

type directConPTYBackend struct {
	mu           sync.Mutex
	hpc          *termhostproto.PseudoConsole
	ptyInWrite   windows.Handle
	ptyOutRead   windows.Handle
	procHandle   windows.Handle
	jobHandle    windows.Handle
	pid          uint32
	shellID      string
	shellLabel   string
	elevated     bool
	username     string
	closed       bool
	da1Replied   atomic.Bool
	waitOnce     sync.Once
	exitCode     int
}

func startDirectConPTY(shell TerminalShellOption, args []string, cwd string, cols, rows uint16, envOverrides map[string]string) (*directConPTYBackend, error) {
	cols, rows = clampTerminalSize(cols, rows)
	// Ensure Ctrl+C is not ignored by child ConPTY processes even if the parent process
	// inherited SetConsoleCtrlHandler(NULL, TRUE).
	_, _, _ = procSetConsoleCtrlHandlerTerm.Call(0, 0)

	var ptyInRead, ptyInWrite windows.Handle
	if err := windows.CreatePipe(&ptyInRead, &ptyInWrite, nil, 0); err != nil {
		return nil, fmt.Errorf("创建终端输入管道失败: %w", err)
	}
	var ptyOutRead, ptyOutWrite windows.Handle
	if err := windows.CreatePipe(&ptyOutRead, &ptyOutWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(ptyInRead)
		_ = windows.CloseHandle(ptyInWrite)
		return nil, fmt.Errorf("创建终端输出管道失败: %w", err)
	}

	hpc, err := termhostproto.CreatePseudoConsole(cols, rows, ptyInRead, ptyOutWrite)
	if err != nil {
		_ = windows.CloseHandle(ptyInRead)
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		_ = windows.CloseHandle(ptyOutWrite)
		return nil, fmt.Errorf("创建 Windows ConPTY 失败: %w", err)
	}
	// Parent closes the ConPTY-owned ends immediately so EOF propagates properly on exit.
	_ = windows.CloseHandle(ptyInRead)
	_ = windows.CloseHandle(ptyOutWrite)

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		hpc.Close()
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, fmt.Errorf("初始化 ConPTY 属性列表失败: %w", err)
	}
	defer attrList.Delete()

	hpcHandle := hpc.Handle()
	r1, _, callErr := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		hpcHandle,
		unsafe.Sizeof(hpcHandle),
		0,
		0,
	)
	if r1 == 0 {
		hpc.Close()
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, fmt.Errorf("绑定 ConPTY 属性失败: %w", callErr)
	}

	cmdLine := buildEscapedCommandLine(shell.Path, args)
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		hpc.Close()
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, err
	}
	var cwdPtr *uint16
	if strings.TrimSpace(cwd) != "" {
		if st, sErr := os.Stat(cwd); sErr == nil && st.IsDir() {
			cwdPtr, _ = windows.UTF16PtrFromString(cwd)
		}
	}

	envEntries := mergeEnvSlice(os.Environ(), envOverrides)
	envUTF16 := encodeUTF16EnvBlock(envEntries)
	var envPtr *uint16
	if len(envUTF16) > 0 {
		envPtr = &envUTF16[0]
	}

	var si windows.StartupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	// Clear inherited redirected stdio handles so the child binds to the PseudoConsole's CONIN$/CONOUT$.
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	si.StartupInfo.StdInput = 0
	si.StartupInfo.StdOutput = 0
	si.StartupInfo.StdErr = 0
	si.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_SUSPENDED)
	if err := windows.CreateProcess(
		nil,
		cmdPtr,
		nil,
		nil,
		false,
		flags,
		envPtr,
		cwdPtr,
		&si.StartupInfo,
		&pi,
	); err != nil {
		hpc.Close()
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, fmt.Errorf("启动终端进程失败: %w", err)
	}

	job, jobErr := createKillOnCloseJob()
	if jobErr == nil {
		if aErr := windows.AssignProcessToJobObject(job, pi.Process); aErr != nil {
			_ = windows.CloseHandle(job)
			job = 0
		}
	}
	_, _ = windows.ResumeThread(pi.Thread)
	_ = windows.CloseHandle(pi.Thread)

	userName := lookupTokenAccountName(windows.GetCurrentProcessToken())
	if userName == "" {
		userName = strings.TrimSpace(os.Getenv("USERNAME"))
	}

	b := &directConPTYBackend{
		hpc:        hpc,
		ptyInWrite: ptyInWrite,
		ptyOutRead: ptyOutRead,
		procHandle: pi.Process,
		jobHandle:  job,
		pid:        pi.ProcessId,
		shellID:    shell.ID,
		shellLabel: shell.Label,
		elevated:   windows.GetCurrentProcessToken().IsElevated(),
		username:   userName,
	}
	if hpc.Backend() != "openconsole" {
		b.da1Replied.Store(true)
	}
	// Watch the root shell process: once it exits naturally (e.g. `exit`), wait briefly for final
	// output flush and close ConPTY so ReadFile on ptyOutRead unblocks promptly.
	go func() {
		b.Wait()
		time.Sleep(80 * time.Millisecond)
		b.mu.Lock()
		h := b.hpc
		b.hpc = nil
		b.mu.Unlock()
		if h != nil {
			h.Close()
		}
	}()
	return b, nil
}

func (b *directConPTYBackend) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		var n uint32
		err := windows.ReadFile(b.ptyOutRead, p, &n, nil)
		if n > 0 {
			// OpenConsole.exe 1.23/1.24 emits DA1 (\x1b[c) on startup and waits up to 3s for a reply.
			// Answer once directly and strip the probe so startup is instant and no duplicate reply occurs.
			if !b.da1Replied.Load() {
				if idx := bytes.Index(p[:n], []byte("\x1b[c")); idx >= 0 {
					if b.da1Replied.CompareAndSwap(false, true) {
						_, _ = b.Write([]byte("\x1b[?62;1;6;22c"))
						copy(p[idx:int(n)-3], p[idx+3:int(n)])
						n -= 3
						if n == 0 && err == nil {
							continue
						}
					}
				}
			}
			return int(n), nil
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
}

func (b *directConPTYBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	h := b.ptyInWrite
	b.mu.Unlock()
	if h == 0 || len(p) == 0 {
		return 0, io.ErrClosedPipe
	}
	total := 0
	for total < len(p) {
		var n uint32
		err := windows.WriteFile(h, p[total:], &n, nil)
		total += int(n)
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (b *directConPTYBackend) Resize(cols, rows uint16) error {
	b.mu.Lock()
	hpc := b.hpc
	b.mu.Unlock()
	if hpc == nil {
		return nil
	}
	return hpc.Resize(cols, rows)
}

func (b *directConPTYBackend) Kill() error {
	b.mu.Lock()
	job := b.jobHandle
	proc := b.procHandle
	inH := b.ptyInWrite
	b.ptyInWrite = 0
	hpc := b.hpc
	b.hpc = nil
	b.mu.Unlock()

	if inH != 0 {
		_ = windows.CloseHandle(inH)
	}
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	} else if proc != 0 {
		_ = windows.TerminateProcess(proc, 1)
	}
	if hpc != nil {
		// readLoop is actively draining ptyOutRead, so closing ConPTY asynchronously
		// cleanly signals OpenConsole/conhost to close ptyOutWrite without risking deadlock.
		go hpc.Close()
	}
	return nil
}

func (b *directConPTYBackend) Wait() int {
	b.waitOnce.Do(func() {
		if b.procHandle != 0 {
			_, _ = windows.WaitForSingleObject(b.procHandle, windows.INFINITE)
			var code uint32
			if err := windows.GetExitCodeProcess(b.procHandle, &code); err == nil {
				b.exitCode = int(int32(code))
			}
		}
	})
	return b.exitCode
}

func (b *directConPTYBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	hpc := b.hpc
	b.hpc = nil
	inH := b.ptyInWrite
	b.ptyInWrite = 0
	outH := b.ptyOutRead
	b.ptyOutRead = 0
	proc := b.procHandle
	b.procHandle = 0
	job := b.jobHandle
	b.jobHandle = 0
	b.mu.Unlock()

	if inH != 0 {
		_ = windows.CloseHandle(inH)
	}
	// Drain ConPTY output concurrently while closing ConPTY to prevent ConPTY teardown deadlocks.
	if hpc != nil {
		if outH != 0 {
			go func(h windows.Handle) {
				var sink [4096]byte
				for {
					var n uint32
					if err := windows.ReadFile(h, sink[:], &n, nil); err != nil || n == 0 {
						break
					}
				}
				_ = windows.CloseHandle(h)
			}(outH)
			outH = 0
		}
		hpc.Close()
	}
	if outH != 0 {
		_, _, _ = procCancelIoExTerm.Call(uintptr(outH), 0)
		_ = windows.CloseHandle(outH)
	}
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
	if proc != 0 {
		_ = windows.CloseHandle(proc)
	}
	return nil
}

func (b *directConPTYBackend) PID() uint32            { return b.pid }
func (b *directConPTYBackend) ShellID() string        { return b.shellID }
func (b *directConPTYBackend) ShellLabel() string     { return b.shellLabel }
func (b *directConPTYBackend) ResolvedElevated() bool { return b.elevated }
func (b *directConPTYBackend) ResolvedUsername() string { return b.username }

// =========================================================================
// Cross-session helper ConPTY backend (used when running as LocalSystem)
// =========================================================================

type helperInitPayload struct {
	ShellPath    string            `json:"shellPath"`
	ShellID      string            `json:"shellId"`
	ShellLabel   string            `json:"shellLabel"`
	ShellArgs    []string          `json:"shellArgs,omitempty"`
	Cwd          string            `json:"cwd,omitempty"`
	Cols         uint16            `json:"cols"`
	Rows         uint16            `json:"rows"`
	EnvOverrides map[string]string `json:"envOverrides,omitempty"`
}

type helperReadyPayload struct {
	PID      uint32 `json:"pid"`
	Elevated bool   `json:"elevated"`
	Username string `json:"username,omitempty"`
}

type winHandleRW struct {
	h windows.Handle
}

func (w winHandleRW) Read(p []byte) (int, error) {
	var n uint32
	err := windows.ReadFile(w.h, p, &n, nil)
	if n > 0 {
		return int(n), nil
	}
	if err != nil {
		return 0, err
	}
	return 0, io.EOF
}

func (w winHandleRW) Write(p []byte) (int, error) {
	total := 0
	for total < len(p) {
		var n uint32
		err := windows.WriteFile(w.h, p[total:], &n, nil)
		total += int(n)
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

type helperConPTYBackend struct {
	mu           sync.Mutex
	inPipe       windows.Handle // server writes -> helper reads
	outPipe      windows.Handle // helper writes -> server reads
	helperProc   windows.Handle
	jobHandle    windows.Handle
	logonTok     windows.Token
	profileH     windows.Handle
	pid          uint32
	shellID      string
	shellLabel   string
	elevated     bool
	username     string
	closed       bool
	exitCode     atomic.Int32
	exitSeen     atomic.Bool
	readBuf      []byte
	eof          bool
}

func createHelperNamedPipe(pipeName, sddl string, openMode uint32) (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return 0, fmt.Errorf("解析终端管道 SDDL 失败: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	namePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateNamedPipe(
		namePtr,
		openMode,
		winPipeTypeByte|winPipeReadModeByte|winPipeWait|pipeRejectRemoteClients,
		1,
		winPipeBufSize,
		winPipeBufSize,
		5000,
		sa,
	)
	if err != nil {
		return 0, err
	}
	return h, nil
}

func connectPipeWithTimeout(h windows.Handle, timeout time.Duration) error {
	done := make(chan error, 1)
	go func() {
		err := windows.ConnectNamedPipe(h, nil)
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			done <- err
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		_, _, _ = procCancelIoExTerm.Call(uintptr(h), 0)
		return errors.New("等待终端辅助进程连接管道超时")
	}
}

func startHelperConPTY(spec terminalSpawnSpec, baseTok, spawnTok windows.Token, resolvedElevated bool, logonTok windows.Token, profileH windows.Handle) (*helperConPTYBackend, error) {
	cleanupProfile := func() {
		if profileH != 0 && logonTok != 0 {
			_, _, _ = procUnloadUserProfile.Call(uintptr(logonTok), uintptr(profileH))
		}
		if logonTok != 0 {
			_ = logonTok.Close()
		}
	}

	userSID := tokenUserSIDString(baseTok)
	sddl := systemAdminOnlyPipeSDDL
	if userSID != "" {
		sddl = fmt.Sprintf("D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;%s)", userSID)
	}

	var rnd [16]byte
	_, _ = rand.Read(rnd[:])
	pipePrefix := `\\.\pipe\ldq-term-` + hex.EncodeToString(rnd[:])
	inPipeName := pipePrefix + "-in"
	outPipeName := pipePrefix + "-out"

	inPipe, err := createHelperNamedPipe(inPipeName, sddl, winPipeOutbound)
	if err != nil {
		cleanupProfile()
		return nil, fmt.Errorf("创建终端输入命名管道失败: %w", err)
	}
	outPipe, err := createHelperNamedPipe(outPipeName, sddl, winPipeInbound)
	if err != nil {
		_ = windows.CloseHandle(inPipe)
		cleanupProfile()
		return nil, fmt.Errorf("创建终端输出命名管道失败: %w", err)
	}

	var rawEnvBlock unsafe.Pointer
	var envEntries []string
	if er1, _, eErr := procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&rawEnvBlock)), uintptr(baseTok), 0); er1 != 0 && rawEnvBlock != nil {
		envEntries = parseUTF16EnvBlock(rawEnvBlock)
		_, _, _ = procDestroyEnvBlock.Call(uintptr(rawEnvBlock))
	} else {
		log.Printf("[terminal] ⚠️ helper CreateEnvironmentBlock 失败，将回退继承默认环境: %v", eErr)
		envEntries = os.Environ()
	}

	extraPath := lookupEnvValue(envEntries, "PATH")
	shell, shellArgs, err := resolveWindowsShell(spec.Shell, extraPath)
	if err != nil {
		_ = windows.CloseHandle(inPipe)
		_ = windows.CloseHandle(outPipe)
		cleanupProfile()
		return nil, err
	}

	cwd := getTokenProfileDir(baseTok)
	if cwd == "" {
		cwd = lookupEnvValue(envEntries, "USERPROFILE")
	}
	if cwd == "" {
		cwd = resolveConsoleUserHomeDir()
	}
	envOverrides := map[string]string{
		"TERM":       "xterm-256color",
		"COLORTERM":  "truecolor",
		"WT_SESSION": spec.SessionID,
	}
	mergedEnv := mergeEnvSlice(envEntries, envOverrides)
	envUTF16 := encodeUTF16EnvBlock(mergedEnv)
	var envPtr *uint16
	if len(envUTF16) > 0 {
		envPtr = &envUTF16[0]
	}

	exePath, err := os.Executable()
	if err != nil {
		_ = windows.CloseHandle(inPipe)
		_ = windows.CloseHandle(outPipe)
		cleanupProfile()
		return nil, fmt.Errorf("获取服务程序路径失败: %w", err)
	}
	cmdLine := buildEscapedCommandLine(exePath, []string{"terminal-helper", "-pipe", pipePrefix})
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		_ = windows.CloseHandle(inPipe)
		_ = windows.CloseHandle(outPipe)
		cleanupProfile()
		return nil, err
	}
	appPtr, _ := windows.UTF16PtrFromString(exePath)
	var cwdPtr *uint16
	if cwd != "" {
		cwdPtr, _ = windows.UTF16PtrFromString(cwd)
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE

	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(
		spawnTok,
		appPtr,
		cmdPtr,
		nil,
		nil,
		false,
		windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_SUSPENDED,
		envPtr,
		cwdPtr,
		&si,
		&pi,
	); err != nil {
		_ = windows.CloseHandle(inPipe)
		_ = windows.CloseHandle(outPipe)
		cleanupProfile()
		return nil, fmt.Errorf("在目标用户会话启动终端辅助进程失败: %w", err)
	}

	job, jobErr := createKillOnCloseJob()
	if jobErr == nil {
		if aErr := windows.AssignProcessToJobObject(job, pi.Process); aErr != nil {
			_ = windows.CloseHandle(job)
			job = 0
		}
	}
	_, _ = windows.ResumeThread(pi.Thread)
	_ = windows.CloseHandle(pi.Thread)

	failCleanup := func(cause error) (*helperConPTYBackend, error) {
		if job != 0 {
			_ = windows.TerminateJobObject(job, 1)
			_ = windows.CloseHandle(job)
		} else {
			_ = windows.TerminateProcess(pi.Process, 1)
		}
		_ = windows.CloseHandle(pi.Process)
		_ = windows.CloseHandle(inPipe)
		_ = windows.CloseHandle(outPipe)
		cleanupProfile()
		return nil, cause
	}

	errCh := make(chan error, 2)
	go func() { errCh <- connectPipeWithTimeout(inPipe, 10*time.Second) }()
	go func() { errCh <- connectPipeWithTimeout(outPipe, 10*time.Second) }()
	for i := 0; i < 2; i++ {
		if cErr := <-errCh; cErr != nil {
			return failCleanup(cErr)
		}
	}

	initMsg := helperInitPayload{
		ShellPath:    shell.Path,
		ShellID:      shell.ID,
		ShellLabel:   shell.Label,
		ShellArgs:    shellArgs,
		Cwd:          cwd,
		Cols:         spec.Cols,
		Rows:         spec.Rows,
		EnvOverrides: envOverrides,
	}
	if err := writeTermJSONFrame(winHandleRW{h: inPipe}, helperMsgInit, initMsg); err != nil {
		return failCleanup(fmt.Errorf("发送终端初始化参数失败: %w", err))
	}

	msgType, payload, err := readTermFrame(winHandleRW{h: outPipe})
	if err != nil {
		return failCleanup(fmt.Errorf("等待终端辅助进程就绪失败: %w", err))
	}
	if msgType == helperMsgError {
		return failCleanup(errors.New(string(payload)))
	}
	if msgType != helperMsgReady {
		return failCleanup(fmt.Errorf("终端辅助进程返回异常消息类型: %d", msgType))
	}
	var ready helperReadyPayload
	if err := json.Unmarshal(payload, &ready); err != nil {
		return failCleanup(fmt.Errorf("解析终端辅助进程就绪信息失败: %w", err))
	}

	username := strings.TrimSpace(ready.Username)
	if username == "" {
		username = lookupTokenAccountName(baseTok)
	}
	return &helperConPTYBackend{
		inPipe:     inPipe,
		outPipe:    outPipe,
		helperProc: pi.Process,
		jobHandle:  job,
		logonTok:   logonTok,
		profileH:   profileH,
		pid:        ready.PID,
		shellID:    shell.ID,
		shellLabel: shell.Label,
		elevated:   ready.Elevated || resolvedElevated,
		username:   username,
	}, nil
}

func (b *helperConPTYBackend) Read(p []byte) (int, error) {
	if len(b.readBuf) > 0 {
		n := copy(p, b.readBuf)
		b.readBuf = b.readBuf[n:]
		return n, nil
	}
	if b.eof {
		return 0, io.EOF
	}
	for {
		msgType, payload, err := readTermFrame(winHandleRW{h: b.outPipe})
		if err != nil {
			b.eof = true
			return 0, err
		}
		switch msgType {
		case helperMsgData:
			if len(payload) == 0 {
				continue
			}
			n := copy(p, payload)
			if n < len(payload) {
				b.readBuf = append(b.readBuf[:0], payload[n:]...)
			}
			return n, nil
		case helperMsgExit:
			if len(payload) >= 4 {
				b.exitCode.Store(int32(binary.BigEndian.Uint32(payload[:4])))
				b.exitSeen.Store(true)
			}
			b.eof = true
			return 0, io.EOF
		}
	}
}

func (b *helperConPTYBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.inPipe == 0 {
		return 0, io.ErrClosedPipe
	}
	if err := writeTermFrame(winHandleRW{h: b.inPipe}, helperMsgData, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (b *helperConPTYBackend) Resize(cols, rows uint16) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.inPipe == 0 {
		return nil
	}
	var buf [4]byte
	binary.BigEndian.PutUint16(buf[0:2], cols)
	binary.BigEndian.PutUint16(buf[2:4], rows)
	return writeTermFrame(winHandleRW{h: b.inPipe}, helperMsgResize, buf[:])
}

func (b *helperConPTYBackend) Kill() error {
	b.mu.Lock()
	inP := b.inPipe
	job := b.jobHandle
	proc := b.helperProc
	b.mu.Unlock()

	if inP != 0 {
		_ = writeTermFrame(winHandleRW{h: inP}, helperMsgKill, nil)
	}
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	} else if proc != 0 {
		_ = windows.TerminateProcess(proc, 1)
	}
	return nil
}

func (b *helperConPTYBackend) Wait() int {
	if b.exitSeen.Load() {
		return int(b.exitCode.Load())
	}
	if b.helperProc != 0 {
		_, _ = windows.WaitForSingleObject(b.helperProc, 5000)
		var code uint32
		if err := windows.GetExitCodeProcess(b.helperProc, &code); err == nil {
			return int(int32(code))
		}
	}
	return int(b.exitCode.Load())
}

func (b *helperConPTYBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	inP := b.inPipe
	b.inPipe = 0
	outP := b.outPipe
	b.outPipe = 0
	job := b.jobHandle
	b.jobHandle = 0
	proc := b.helperProc
	b.helperProc = 0
	logonTok := b.logonTok
	b.logonTok = 0
	profileH := b.profileH
	b.profileH = 0
	b.mu.Unlock()

	if inP != 0 {
		_ = windows.CloseHandle(inP)
	}
	if outP != 0 {
		_, _, _ = procCancelIoExTerm.Call(uintptr(outP), 0)
		_ = windows.CloseHandle(outP)
	}
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
	}
	if proc != 0 {
		_ = windows.CloseHandle(proc)
	}
	if profileH != 0 && logonTok != 0 {
		_, _, _ = procUnloadUserProfile.Call(uintptr(logonTok), uintptr(profileH))
	}
	if logonTok != 0 {
		_ = logonTok.Close()
	}
	return nil
}

func (b *helperConPTYBackend) PID() uint32              { return b.pid }
func (b *helperConPTYBackend) ShellID() string          { return b.shellID }
func (b *helperConPTYBackend) ShellLabel() string       { return b.shellLabel }
func (b *helperConPTYBackend) ResolvedElevated() bool   { return b.elevated }
func (b *helperConPTYBackend) ResolvedUsername() string { return b.username }

func spawnPlatformTerminalBackend(spec terminalSpawnSpec) (terminalProcessBackend, error) {
	if isCurrentProcessLocalSystem() {
		var (
			baseTok  windows.Token
			logonTok windows.Token
			profileH windows.Handle
			err      error
		)
		useExplicitLogon := spec.ForceLogon
		if !useExplicitLogon {
			var sid uint32
			baseTok, sid, err = queryActiveLoggedInUserToken()
			if err == nil {
				log.Printf("[terminal] 复用活跃桌面会话令牌 (session=%d, elevated=%v, 保持锁屏状态)", sid, spec.Elevated)
			} else if spec.Username != "" && spec.Password != "" {
				log.Printf("[terminal] 未检测到已登录桌面会话，使用提供的 Windows 凭据后台登录 (保持锁屏)")
				useExplicitLogon = true
			} else {
				defaultUser := ""
				if uc := resolveConsoleUserContext(); uc.profileDir != "" {
					defaultUser = filepath.Base(uc.profileDir)
				}
				return nil, &terminalSpawnError{
					Code:        TerminalErrCodeAuthRequired,
					Message:     "目标设备当前尚未登录桌面会话，请输入 Windows 用户名和密码（将在后台登录并保持锁屏）",
					NeedsLogon:  true,
					DefaultUser: defaultUser,
				}
			}
		}

		if useExplicitLogon {
			if spec.Username == "" || spec.Password == "" {
				return nil, &terminalSpawnError{
					Code:       TerminalErrCodeAuthRequired,
					Message:    "请输入 Windows 用户名和密码",
					NeedsLogon: true,
				}
			}
			var cleanUser string
			logonTok, cleanUser, err = logonWindowsInteractiveUser(spec.Username, spec.Domain, spec.Password)
			if err != nil {
				return nil, &terminalSpawnError{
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
				log.Printf("[terminal] ⚠️ LoadUserProfileW 失败 (继续尝试): %v", lErr)
			}
		}

		if logonTok == 0 {
			defer baseTok.Close()
		}
		spawnTok, resolvedElevated, err := resolveElevatedOrBasePrimaryToken(baseTok, spec.Elevated)
		if err != nil {
			if profileH != 0 && logonTok != 0 {
				_, _, _ = procUnloadUserProfile.Call(uintptr(logonTok), uintptr(profileH))
			}
			if logonTok != 0 {
				_ = logonTok.Close()
			}
			return nil, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: err.Error()}
		}
		defer spawnTok.Close()

		return startHelperConPTY(spec, baseTok, spawnTok, resolvedElevated, logonTok, profileH)
	}

	// Non-SYSTEM mode (portable/dev/test run directly inside current user session).
	shell, shellArgs, err := resolveWindowsShell(spec.Shell, "")
	if err != nil {
		return nil, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: err.Error()}
	}
	cwd, _ := os.UserHomeDir()
	envOverrides := map[string]string{
		"TERM":       "xterm-256color",
		"COLORTERM":  "truecolor",
		"WT_SESSION": spec.SessionID,
	}
	return startDirectConPTY(shell, shellArgs, cwd, spec.Cols, spec.Rows, envOverrides)
}

func openHelperClientPipe(pipeName string, access uint32) (windows.Handle, error) {
	namePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return 0, err
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		h, err := windows.CreateFile(
			namePtr,
			access,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err == nil {
			return h, nil
		}
		if time.Now().After(deadline) {
			return 0, err
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// RunTerminalHelper runs the per-session headless ConPTY worker spawned inside the target user's session.
func RunTerminalHelper(args []string) error {
	runtime.LockOSThread()
	fs := flag.NewFlagSet("terminal-helper", flag.ContinueOnError)
	pipePrefix := fs.String("pipe", "", "named pipe prefix")
	if err := fs.Parse(args); err != nil {
		return err
	}
	prefix := strings.TrimSpace(*pipePrefix)
	if prefix == "" {
		return errors.New("missing -pipe")
	}

	inPipe, err := openHelperClientPipe(prefix+"-in", windows.GENERIC_READ)
	if err != nil {
		return fmt.Errorf("open helper in pipe: %w", err)
	}
	defer windows.CloseHandle(inPipe)

	outPipe, err := openHelperClientPipe(prefix+"-out", windows.GENERIC_WRITE)
	if err != nil {
		return fmt.Errorf("open helper out pipe: %w", err)
	}
	defer windows.CloseHandle(outPipe)

	var initCfg helperInitPayload
	if err := readTermJSONFrame(winHandleRW{h: inPipe}, helperMsgInit, &initCfg); err != nil {
		return fmt.Errorf("read helper init: %w", err)
	}

	shell := TerminalShellOption{
		ID:    initCfg.ShellID,
		Label: initCfg.ShellLabel,
		Path:  initCfg.ShellPath,
	}
	backend, err := startDirectConPTY(shell, initCfg.ShellArgs, initCfg.Cwd, initCfg.Cols, initCfg.Rows, initCfg.EnvOverrides)
	if err != nil {
		_ = writeTermFrame(winHandleRW{h: outPipe}, helperMsgError, []byte(err.Error()))
		return err
	}
	defer backend.Close()

	var outMu sync.Mutex
	writeOut := func(msgType byte, payload []byte) error {
		outMu.Lock()
		defer outMu.Unlock()
		return writeTermFrame(winHandleRW{h: outPipe}, msgType, payload)
	}

	readyBytes, _ := json.Marshal(helperReadyPayload{
		PID:      backend.PID(),
		Elevated: backend.ResolvedElevated(),
		Username: backend.ResolvedUsername(),
	})
	if err := writeOut(helperMsgReady, readyBytes); err != nil {
		_ = backend.Kill()
		return err
	}

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		for {
			msgType, payload, rErr := readTermFrame(winHandleRW{h: inPipe})
			if rErr != nil {
				_ = backend.Kill()
				return
			}
			switch msgType {
			case helperMsgData:
				if len(payload) > 0 {
					_, _ = backend.Write(payload)
				}
			case helperMsgResize:
				if len(payload) >= 4 {
					cols := binary.BigEndian.Uint16(payload[0:2])
					rows := binary.BigEndian.Uint16(payload[2:4])
					_ = backend.Resize(cols, rows)
				}
			case helperMsgKill:
				_ = backend.Kill()
				return
			}
		}
	}()

	buf := make([]byte, 16*1024)
	for {
		n, rErr := backend.Read(buf)
		if n > 0 {
			if wErr := writeOut(helperMsgData, buf[:n]); wErr != nil {
				_ = backend.Kill()
				break
			}
		}
		if rErr != nil {
			break
		}
	}

	code := backend.Wait()
	var codeBuf [4]byte
	binary.BigEndian.PutUint32(codeBuf[:], uint32(int32(code)))
	_ = writeOut(helperMsgExit, codeBuf[:])
	_ = windows.CloseHandle(inPipe)
	<-doneCh
	return nil
}
