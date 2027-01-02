//go:build windows

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/windows"
)

const (
	winPipeAccessDuplex     = 0x00000003
	winPipeTypeByte         = 0x00000000
	winPipeReadModeByte     = 0x00000000
	winPipeWait             = 0x00000000
	winPipeRejectRemote     = 0x00000008
	winPipeBufSize          = 64 * 1024
	winPipeUnlimitedMaxInst = 32
	winCreateBreakawayJob   = 0x01000000
	winDetachedProcess      = 0x00000008
	winCreateNewProcGroup   = 0x00000200
)

var (
	modKernel32                   = windows.NewLazySystemDLL("kernel32.dll")
	procUpdateProcThreadAttribute = modKernel32.NewProc("UpdateProcThreadAttribute")
	procCancelIoEx                = modKernel32.NewProc("CancelIoEx")
	procSetConsoleCtrlHandler     = modKernel32.NewProc("SetConsoleCtrlHandler")
)

type shellOption struct {
	ID    string
	Label string
	Path  string
}

func findExe(name string, extraDirs []string) string {
	for _, d := range extraDirs {
		d = strings.TrimSpace(d)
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

func discoverShells(extraPath string) []shellOption {
	var extraDirs []string
	if strings.TrimSpace(extraPath) != "" {
		extraDirs = append(extraDirs, filepath.SplitList(extraPath)...)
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

	var out []shellOption
	if p := findExe("pwsh.exe", pwshDirs); p != "" {
		out = append(out, shellOption{ID: "pwsh", Label: "PowerShell 7", Path: p})
	}
	psDirs := append([]string{filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0")}, extraDirs...)
	if p := findExe("powershell.exe", psDirs); p != "" {
		out = append(out, shellOption{ID: "powershell", Label: "PowerShell", Path: p})
	}
	cmdDirs := append([]string{filepath.Join(sysRoot, "System32")}, extraDirs...)
	if p := findExe("cmd.exe", cmdDirs); p != "" {
		out = append(out, shellOption{ID: "cmd", Label: "命令提示符", Path: p})
	}
	return out
}

func resolveShell(requested string) (shellOption, []string, error) {
	shells := discoverShells("")
	if len(shells) == 0 {
		return shellOption{}, nil, errors.New("未找到可用的 Windows 终端程序 (pwsh/powershell/cmd)")
	}
	want := strings.ToLower(strings.TrimSpace(requested))
	var chosen shellOption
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
			return shellOption{}, nil, fmt.Errorf("未找到指定的终端程序: %s", requested)
		}
	}
	var args []string
	if chosen.ID == "pwsh" || chosen.ID == "powershell" {
		args = []string{"-NoLogo"}
	}
	return chosen, args, nil
}

func escapeWinArg(arg string) string {
	if arg == "" {
		return `""`
	}
	if !strings.ContainsAny(arg, " \t\"") {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	bs := 0
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		if c == '\\' {
			bs++
			continue
		}
		if c == '"' {
			b.WriteString(strings.Repeat(`\`, bs*2+1))
			b.WriteByte('"')
			bs = 0
			continue
		}
		if bs > 0 {
			b.WriteString(strings.Repeat(`\`, bs))
			bs = 0
		}
		b.WriteByte(c)
	}
	if bs > 0 {
		b.WriteString(strings.Repeat(`\`, bs*2))
	}
	b.WriteByte('"')
	return b.String()
}

func buildCmdLine(exe string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, escapeWinArg(exe))
	for _, a := range args {
		parts = append(parts, escapeWinArg(a))
	}
	return strings.Join(parts, " ")
}

func encodeUTF16Env(entries []string) []uint16 {
	var out []uint16
	for _, kv := range entries {
		if kv == "" {
			continue
		}
		u, err := windows.UTF16FromString(kv)
		if err != nil {
			continue
		}
		out = append(out, u...)
	}
	out = append(out, 0)
	return out
}

func mergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	seen := make(map[string]int, len(base)+len(overrides))
	for _, kv := range base {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			seen[strings.ToUpper(kv[:idx])] = len(out)
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		up := strings.ToUpper(strings.TrimSpace(k))
		if up == "" {
			continue
		}
		entry := k + "=" + v
		if idx, ok := seen[up]; ok {
			out[idx] = entry
		} else {
			seen[up] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func lookupCurrentAccountName() string {
	tok := windows.GetCurrentProcessToken()
	tu, err := tok.GetTokenUser()
	if err == nil && tu != nil && tu.User.Sid != nil {
		if name, dom, _, aErr := tu.User.Sid.LookupAccount(""); aErr == nil && name != "" {
			if dom != "" {
				return dom + `\` + name
			}
			return name
		}
	}
	u := strings.TrimSpace(os.Getenv("USERNAME"))
	d := strings.TrimSpace(os.Getenv("USERDOMAIN"))
	if d != "" && u != "" {
		return d + `\` + u
	}
	return u
}

func currentUserSDDL() string {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err == nil && tu != nil && tu.User.Sid != nil {
		if sidStr := tu.User.Sid.String(); sidStr != "" {
			return fmt.Sprintf("D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;%s)", sidStr)
		}
	}
	return "D:(A;;GA;;;SY)(A;;GA;;;BA)"
}

func newSessionID() string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	return "term-" + hex.EncodeToString(raw[:])
}

type handleRW struct {
	h windows.Handle
}

func (w handleRW) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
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

func (w handleRW) Write(p []byte) (int, error) {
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

type conptyProc struct {
	mu         sync.Mutex
	hpc        *termhostproto.PseudoConsole
	inWrite    windows.Handle
	outRead    windows.Handle
	procHandle windows.Handle
	jobHandle  windows.Handle
	pid            uint32
	shellID        string
	shellLabel     string
	elevated       bool
	username       string
	homeDir        string
	suggestEnabled bool
	suggestStandby bool
	da1Replied     atomic.Bool
	waitOnce       sync.Once
	exitCode   int
	closed     bool
}

func startConPTY(shell shellOption, args []string, cwd, sessionID string, cols, rows uint16) (*conptyProc, error) {
	cols, rows = termhostproto.ClampSize(cols, rows)
	// Clear any inherited IGNORE_CTRL_C attribute (e.g. from CREATE_NEW_PROCESS_GROUP or a parent
	// service) so the shell and child commands like ping.exe receive CTRL_C_EVENT normally.
	_, _, _ = procSetConsoleCtrlHandler.Call(0, 0)

	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}

	hpc, err := termhostproto.CreatePseudoConsole(cols, rows, inRead, outWrite)
	if err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
		return nil, fmt.Errorf("CreatePseudoConsole: %w", err)
	}
	_ = windows.CloseHandle(inRead)
	_ = windows.CloseHandle(outWrite)

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		hpc.Close()
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, err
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
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, fmt.Errorf("UpdateProcThreadAttribute: %w", callErr)
	}

	args, envOverrides, suggestEnabled, suggestStandby := prepareWindowsShellIntegration(shell.ID, args, map[string]string{
		"TERM":       "xterm-256color",
		"COLORTERM":  "truecolor",
		"WT_SESSION": sessionID,
	})
	cmdPtr, err := windows.UTF16PtrFromString(buildCmdLine(shell.Path, args))
	if err != nil {
		hpc.Close()
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, err
	}
	var cwdPtr *uint16
	if strings.TrimSpace(cwd) != "" {
		if st, sErr := os.Stat(cwd); sErr == nil && st.IsDir() {
			cwdPtr, _ = windows.UTF16PtrFromString(cwd)
		}
	}
	envBlock := encodeUTF16Env(mergeEnv(os.Environ(), envOverrides))
	var envPtr *uint16
	if len(envBlock) > 0 {
		envPtr = &envBlock[0]
	}

	var si windows.StartupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	si.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_SUSPENDED)
	if err := windows.CreateProcess(nil, cmdPtr, nil, nil, false, flags, envPtr, cwdPtr, &si.StartupInfo, &pi); err != nil {
		hpc.Close()
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, fmt.Errorf("CreateProcess shell: %w", err)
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

	homeDir, _ := os.UserHomeDir()
	p := &conptyProc{
		hpc:            hpc,
		inWrite:        inWrite,
		outRead:        outRead,
		procHandle:     pi.Process,
		jobHandle:      job,
		pid:            pi.ProcessId,
		shellID:        shell.ID,
		shellLabel:     shell.Label,
		elevated:       windows.GetCurrentProcessToken().IsElevated(),
		username:       lookupCurrentAccountName(),
		homeDir:        homeDir,
		suggestEnabled: suggestEnabled,
		suggestStandby: suggestStandby,
	}
	if hpc.Backend() != "openconsole" {
		p.da1Replied.Store(true)
	}
	go func() {
		p.Wait()
		time.Sleep(80 * time.Millisecond)
		p.mu.Lock()
		h := p.hpc
		p.hpc = nil
		p.mu.Unlock()
		if h != nil {
			h.Close()
		}
	}()
	return p, nil
}

func (p *conptyProc) Read(buf []byte) (int, error) {
	for {
		n, err := handleRW{h: p.outRead}.Read(buf)
		if n > 0 && !p.da1Replied.Load() {
			if idx := bytes.Index(buf[:n], []byte("\x1b[c")); idx >= 0 {
				if p.da1Replied.CompareAndSwap(false, true) {
					// OpenConsole.exe 1.23/1.24 emits DA1 (\x1b[c) on startup and blocks console
					// attachment up to 3s waiting for a response. Reply immediately and strip this
					// host handshake probe so cvt does not emit a second duplicate DA1 response.
					_, _ = p.Write([]byte("\x1b[?62;1;6;22c"))
					copy(buf[idx:n-3], buf[idx+3:n])
					n -= 3
					if n == 0 && err == nil {
						continue
					}
				}
			}
		}
		return n, err
	}
}

func (p *conptyProc) Write(buf []byte) (int, error) {
	p.mu.Lock()
	h := p.inWrite
	p.mu.Unlock()
	if h == 0 || len(buf) == 0 {
		return 0, io.ErrClosedPipe
	}
	return handleRW{h: h}.Write(buf)
}

func (p *conptyProc) Resize(cols, rows uint16) error {
	p.mu.Lock()
	hpc := p.hpc
	p.mu.Unlock()
	if hpc == nil {
		return nil
	}
	return hpc.Resize(cols, rows)
}

func (p *conptyProc) Kill() {
	p.mu.Lock()
	job := p.jobHandle
	proc := p.procHandle
	inH := p.inWrite
	p.inWrite = 0
	hpc := p.hpc
	p.hpc = nil
	p.mu.Unlock()

	if inH != 0 {
		_ = windows.CloseHandle(inH)
	}
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	} else if proc != 0 {
		_ = windows.TerminateProcess(proc, 1)
	}
	if hpc != nil {
		go hpc.Close()
	}
}

func (p *conptyProc) Wait() int {
	p.waitOnce.Do(func() {
		if p.procHandle != 0 {
			_, _ = windows.WaitForSingleObject(p.procHandle, windows.INFINITE)
			var code uint32
			if err := windows.GetExitCodeProcess(p.procHandle, &code); err == nil {
				p.exitCode = int(int32(code))
			}
		}
	})
	return p.exitCode
}

func (p *conptyProc) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	hpc := p.hpc
	p.hpc = nil
	inH := p.inWrite
	p.inWrite = 0
	outH := p.outRead
	p.outRead = 0
	proc := p.procHandle
	p.procHandle = 0
	job := p.jobHandle
	p.jobHandle = 0
	p.mu.Unlock()

	if inH != 0 {
		_ = windows.CloseHandle(inH)
	}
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
		_, _, _ = procCancelIoEx.Call(uintptr(outH), 0)
		_ = windows.CloseHandle(outH)
	}
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
	if proc != 0 {
		_ = windows.CloseHandle(proc)
	}
}

func openSessionPipe(sessionID string, timeout time.Duration) (windows.Handle, error) {
	pipePath := termhostproto.PipePathForSession(sessionID)
	namePtr, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return 0, err
	}
	deadline := time.Now().Add(timeout)
	for {
		h, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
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
		if errors.Is(err, windows.ERROR_PIPE_BUSY) {
			time.Sleep(25 * time.Millisecond)
		} else {
			time.Sleep(40 * time.Millisecond)
		}
	}
}

func discoverSessionIDs() []string {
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
