//go:build windows

package tunnel

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"com.ldq/ldq-tunnel/winupdate"
)

var (
	serviceLogHandleMu sync.RWMutex
	serviceLogHandle   windows.Handle
)

func setServiceLogHandle(h windows.Handle) {
	serviceLogHandleMu.Lock()
	serviceLogHandle = h
	serviceLogHandleMu.Unlock()
}

func currentServiceLogHandle() windows.Handle {
	serviceLogHandleMu.RLock()
	h := serviceLogHandle
	serviceLogHandleMu.RUnlock()
	return h
}

type managedStreamerProc struct {
	sessionID    uint32
	listenTarget string
	cmd          *exec.Cmd
	process   windows.Handle
	job       windows.Handle
	stdin     io.WriteCloser
	authToken string
	doneCh    chan struct{}
	killOnce  sync.Once
}

func currentConsoleSessionID() uint32 {
	sid := windows.WTSGetActiveConsoleSessionId()
	if sid == 0xFFFFFFFF {
		return 0
	}
	return sid
}

func currentProcessSessionID() uint32 {
	var sid uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &sid); err == nil {
		return sid
	}
	return 0
}

func appendUniqueInheritableHandle(list []windows.Handle, h windows.Handle) []windows.Handle {
	if h == 0 || h == windows.InvalidHandle {
		return list
	}
	if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		return list
	}
	for _, existing := range list {
		if existing == h {
			return list
		}
	}
	return append(list, h)
}

func waitActiveConsoleSessionID(maxWait time.Duration) uint32 {
	deadline := time.Now().Add(maxWait)
	for {
		if sid := currentConsoleSessionID(); sid != 0 {
			return sid
		}
		if time.Now().After(deadline) {
			return 0
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func newStreamerAuthToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func startStreamerProcessForHost(binPath, target string, onExit func()) (*managedStreamerProc, error) {
	authToken := newStreamerAuthToken()
	cliArgs := []string{"--listen", target, "--watch-stdin", "--require-auth-stdin"}
	selfSID := currentProcessSessionID()
	if selfSID != 0 {
		cmd := exec.Command(binPath, cliArgs...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		stdinPipe, pErr := cmd.StdinPipe()
		if pErr != nil {
			return nil, fmt.Errorf("创建 stdin 管道失败: %w", pErr)
		}
		if err := cmd.Start(); err != nil {
			_ = stdinPipe.Close()
			return nil, fmt.Errorf("启动 %s 失败: %w", binPath, err)
		}
		if cmd.Process != nil {
			if pH, oErr := windows.OpenProcess(windows.PROCESS_SET_INFORMATION|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid)); oErr == nil {
				_, _, _ = ConfigureProcessRealtimeScheduling(pH, windows.ABOVE_NORMAL_PRIORITY_CLASS)
				_ = windows.CloseHandle(pH)
			}
		}
		if _, wErr := io.WriteString(stdinPipe, "AUTH "+authToken+"\n"); wErr != nil {
			_ = stdinPipe.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			return nil, fmt.Errorf("传递串流密钥失败: %w", wErr)
		}
		doneCh := make(chan struct{})
		p := &managedStreamerProc{
			sessionID:    selfSID,
			listenTarget: target,
			cmd:          cmd,
			stdin:     stdinPipe,
			authToken: authToken,
			doneCh:    doneCh,
		}
		go func() {
			_ = cmd.Wait()
			if onExit != nil {
				onExit()
			}
			close(doneCh)
		}()
		log.Printf("[host] 🎬 已按需拉起串流捕获端 (Session %d): %s --listen %s", selfSID, binPath, target)
		return p, nil
	}

	reclaimConsoleSessionForStreamer()

	targetSID := waitActiveConsoleSessionID(2500 * time.Millisecond)
	if targetSID == 0 {
		return nil, fmt.Errorf("当前无活跃控制台会话，无法拉起 %s", binPath)
	}
	token, err := duplicateSystemTokenForSession(targetSID)
	if err != nil {
		return nil, fmt.Errorf("复制控制台会话 %d 令牌失败: %w", targetSID, err)
	}
	defer token.Close()

	ensureVddKeeperInSession(token, targetSID, filepath.Join(filepath.Dir(binPath), winupdate.VddKeeperExeName))

	var stdinR, stdinW windows.Handle
	if err := windows.CreatePipe(&stdinR, &stdinW, nil, 0); err != nil {
		return nil, fmt.Errorf("CreatePipe(streamer stdin): %w", err)
	}
	if err := windows.SetHandleInformation(stdinR, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		_ = windows.CloseHandle(stdinR)
		_ = windows.CloseHandle(stdinW)
		return nil, fmt.Errorf("SetHandleInformation(stdinR): %w", err)
	}
	_ = windows.SetHandleInformation(stdinW, windows.HANDLE_FLAG_INHERIT, 0)

	stdOutH := currentServiceLogHandle()
	stdErrH := stdOutH
	if stdOutH == 0 {
		stdOutH = windows.Handle(os.Stdout.Fd())
		stdErrH = windows.Handle(os.Stderr.Fd())
	}
	handles := make([]windows.Handle, 0, 3)
	handles = append(handles, stdinR)
	handles = appendUniqueInheritableHandle(handles, stdOutH)
	handles = appendUniqueInheritableHandle(handles, stdErrH)

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_ = windows.CloseHandle(stdinR)
		_ = windows.CloseHandle(stdinW)
		return nil, fmt.Errorf("NewProcThreadAttributeList: %w", err)
	}
	defer attrList.Delete()

	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handles[0]),
		uintptr(len(handles))*unsafe.Sizeof(handles[0]),
	); err != nil {
		_ = windows.CloseHandle(stdinR)
		_ = windows.CloseHandle(stdinW)
		return nil, fmt.Errorf("UpdateProcThreadAttribute: %w", err)
	}

	desktopPtr, _ := windows.UTF16PtrFromString("winsta0\\default")
	var si windows.StartupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	si.StartupInfo.Desktop = desktopPtr
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	si.StartupInfo.StdInput = stdinR
	for _, h := range handles {
		if h == stdOutH {
			si.StartupInfo.StdOutput = stdOutH
		}
		if h == stdErrH {
			si.StartupInfo.StdErr = stdErrH
		}
	}
	si.ProcThreadAttributeList = attrList.List()

	appPtr, err := windows.UTF16PtrFromString(binPath)
	if err != nil {
		_ = windows.CloseHandle(stdinR)
		_ = windows.CloseHandle(stdinW)
		return nil, err
	}
	cmdLine := buildEscapedCommandLine(binPath, cliArgs)
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		_ = windows.CloseHandle(stdinR)
		_ = windows.CloseHandle(stdinW)
		return nil, err
	}
	dirPtr, _ := windows.UTF16PtrFromString(filepath.Dir(binPath))

	job, _ := createKillOnCloseJob()
	var pi windows.ProcessInformation
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT |
		windows.CREATE_NO_WINDOW |
		windows.CREATE_SUSPENDED |
		windows.EXTENDED_STARTUPINFO_PRESENT)

	err = windows.CreateProcessAsUser(
		token,
		appPtr,
		cmdPtr,
		nil,
		nil,
		true,
		flags,
		nil,
		dirPtr,
		&si.StartupInfo,
		&pi,
	)
	runtime.KeepAlive(handles)
	runtime.KeepAlive(desktopPtr)
	runtime.KeepAlive(dirPtr)
	runtime.KeepAlive(attrList)
	_ = windows.CloseHandle(stdinR)
	if err != nil {
		_ = windows.CloseHandle(stdinW)
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		return nil, fmt.Errorf("CreateProcessAsUser(streamer session=%d): %w", targetSID, err)
	}
	if job != 0 {
		_ = windows.AssignProcessToJobObject(job, pi.Process)
	}
	_, _, _ = ConfigureProcessRealtimeScheduling(pi.Process, windows.ABOVE_NORMAL_PRIORITY_CLASS)
	_, _ = windows.ResumeThread(pi.Thread)
	_ = windows.CloseHandle(pi.Thread)

	stdinFile := os.NewFile(uintptr(stdinW), "streamer-stdin")
	if _, wErr := io.WriteString(stdinFile, "AUTH "+authToken+"\n"); wErr != nil {
		_ = stdinFile.Close()
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Process)
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		return nil, fmt.Errorf("传递串流密钥失败: %w", wErr)
	}

	doneCh := make(chan struct{})
	p := &managedStreamerProc{
		sessionID:    targetSID,
		listenTarget: target,
		process:      pi.Process,
		job:       job,
		stdin:     stdinFile,
		authToken: authToken,
		doneCh:    doneCh,
	}
	go func() {
		_, _ = windows.WaitForSingleObject(p.process, windows.INFINITE)
		if onExit != nil {
			onExit()
		}
		close(doneCh)
	}()
	log.Printf("[host] 🎬 已在 Console Session %d 拉起串流捕获端: %s --listen %s", targetSID, binPath, target)
	return p, nil
}

func ensureVddKeeperInSession(token windows.Token, targetSID uint32, keeperPath string) {
	if targetSID == 0 || keeperPath == "" {
		return
	}
	if _, err := os.Stat(keeperPath); err != nil {
		return
	}
	if winupdate.IsVddKeeperPipeListening(targetSID) {
		return
	}
	desktopPtr, _ := windows.UTF16PtrFromString("winsta0\\default")
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktopPtr
	appPtr, err := windows.UTF16PtrFromString(keeperPath)
	if err != nil {
		return
	}
	cmdPtr, err := windows.UTF16PtrFromString(`"` + keeperPath + `"`)
	if err != nil {
		return
	}
	dirPtr, _ := windows.UTF16PtrFromString(filepath.Dir(keeperPath))
	var pi windows.ProcessInformation
	// Deliberately NOT attached to any kill-on-close Job object so the keeper survives
	// streamer restarts, crashes, watchdog kills, and app updates without unplugging VDD.
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP)
	if err := windows.CreateProcessAsUser(token, appPtr, cmdPtr, nil, nil, false, flags, nil, dirPtr, &si, &pi); err != nil {
		log.Printf("[host] ⚠️ 拉起 ldq-vdd-keeper.exe 失败 (Session %d): %v", targetSID, err)
		return
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if winupdate.IsVddKeeperPipeListening(targetSID) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	log.Printf("[host] 🛡️ 已在 Console Session %d 启动虚拟屏保活进程: %s", targetSID, keeperPath)
}

const (
	streamerGracefulKillWait   = 4 * time.Second
	streamerUpdateGracefulWait = 400 * time.Millisecond
)

func (p *managedStreamerProc) kill() {
	p.killWithGrace(streamerGracefulKillWait)
}

func (p *managedStreamerProc) killFast() {
	p.killWithGrace(streamerUpdateGracefulWait)
}

func (p *managedStreamerProc) killWithGrace(grace time.Duration) {
	if p == nil {
		return
	}
	p.killOnce.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.doneCh != nil {
			select {
			case <-p.doneCh:
			case <-time.After(grace):
			}
		}
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		if p.process != 0 {
			_ = windows.TerminateProcess(p.process, 0)
		}
		if p.doneCh != nil {
			select {
			case <-p.doneCh:
			case <-time.After(400 * time.Millisecond):
			}
		}
		if p.job != 0 {
			_ = windows.CloseHandle(p.job)
			p.job = 0
		}
		if p.process != 0 {
			_ = windows.CloseHandle(p.process)
			p.process = 0
		}
	})
}

func runOneShotInConsoleSessionIfService(binPath string, args ...string) error {
	if currentProcessSessionID() != 0 {
		out, runErr := exec.Command(binPath, args...).CombinedOutput()
		if runErr != nil {
			return fmt.Errorf("%v (%s)", runErr, string(out))
		}
		return nil
	}
	targetSID := currentConsoleSessionID()
	if targetSID == 0 {
		return nil
	}
	token, err := duplicateSystemTokenForSession(targetSID)
	if err != nil {
		return err
	}
	defer token.Close()

	desktopPtr, _ := windows.UTF16PtrFromString("winsta0\\default")
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktopPtr

	appPtr, err := windows.UTF16PtrFromString(binPath)
	if err != nil {
		return err
	}
	cmdPtr, err := windows.UTF16PtrFromString(buildEscapedCommandLine(binPath, args))
	if err != nil {
		return err
	}
	dirPtr, _ := windows.UTF16PtrFromString(filepath.Dir(binPath))
	var pi windows.ProcessInformation
	err = windows.CreateProcessAsUser(
		token,
		appPtr,
		cmdPtr,
		nil,
		nil,
		false,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW,
		nil,
		dirPtr,
		&si,
		&pi,
	)
	runtime.KeepAlive(desktopPtr)
	runtime.KeepAlive(dirPtr)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	_, _ = windows.WaitForSingleObject(pi.Process, 5000)
	var code uint32
	_ = windows.GetExitCodeProcess(pi.Process, &code)
	if code != 0 {
		return fmt.Errorf("exit code %d", code)
	}
	return nil
}
