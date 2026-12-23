//go:build windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	tunnel "com.ldq/ldq-tunnel"
	"golang.org/x/sys/windows"
)

const termViewerExeName = "ldq-term-viewer.exe"

var (
	modKernel32TermUI     = windows.NewLazySystemDLL("kernel32.dll")
	procCancelIoExTermUI  = modKernel32TermUI.NewProc("CancelIoEx")
	procConnectNamedPipeU = modKernel32TermUI.NewProc("ConnectNamedPipe")
)

const (
	winUIPipeAccessDuplex = 0x00000003
	winUIPipeTypeByte     = 0x00000000
	winUIPipeReadModeByte = 0x00000000
	winUIPipeWait         = 0x00000000
	winUIPipeRejectRemote = 0x00000008
	winUIPipeBufSize      = 64 * 1024
)

type termUIOverlappedPipe struct {
	h      windows.Handle
	rEvent windows.Handle
	wEvent windows.Handle
	// Heap-allocated overlapped state and scratch buffers stay pinned across ERROR_IO_PENDING
	// so Go goroutine stack copies can never invalidate pointers held by the Windows kernel.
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

func newTermUIOverlappedPipe(h windows.Handle) (*termUIOverlappedPipe, error) {
	re, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	we, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(re)
		return nil, err
	}
	return &termUIOverlappedPipe{
		h:      h,
		rEvent: re,
		wEvent: we,
		rBuf:   make([]byte, winUIPipeBufSize),
		wBuf:   make([]byte, winUIPipeBufSize),
	}, nil
}

func (p *termUIOverlappedPipe) Read(buf []byte) (int, error) {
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
	err := windows.ReadFile(p.h, p.rBuf[:nWant], &p.rN, &p.rOv)
	if err == windows.ERROR_IO_PENDING {
		err = windows.GetOverlappedResult(p.h, &p.rOv, &p.rN, true)
	}
	n := int(p.rN)
	if n > 0 {
		if n > nWant {
			n = nWant
		}
		copy(buf, p.rBuf[:n])
	}
	runtime.KeepAlive(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
			return n, io.EOF
		}
		return n, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (p *termUIOverlappedPipe) writeLocked(buf []byte) (int, error) {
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
		if err == windows.ERROR_IO_PENDING {
			err = windows.GetOverlappedResult(p.h, &p.wOv, &p.wN, true)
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

func (p *termUIOverlappedPipe) Write(buf []byte) (int, error) {
	p.wMu.Lock()
	defer p.wMu.Unlock()
	return p.writeLocked(buf)
}

func (p *termUIOverlappedPipe) writeFrame(msgType byte, payload []byte) error {
	p.wMu.Lock()
	defer p.wMu.Unlock()
	return writeTermUIFrameLocked(termUIWriterFunc(p.writeLocked), msgType, payload)
}

type termUIWriterFunc func([]byte) (int, error)

func (f termUIWriterFunc) Write(b []byte) (int, error) { return f(b) }

func (p *termUIOverlappedPipe) writeJSON(msgType byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return p.writeFrame(msgType, raw)
}

func (p *termUIOverlappedPipe) readFrame() (byte, []byte, error) {
	return readTermUIFrame(p)
}

func (p *termUIOverlappedPipe) Close() error {
	p.cOnce.Do(func() {
		p.closed.Store(true)
		rLocked, wLocked := false, false
		deadline := time.Now().Add(400 * time.Millisecond)
		for (!rLocked || !wLocked) && time.Now().Before(deadline) {
			_, _, _ = procCancelIoExTermUI.Call(uintptr(p.h), 0)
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
			// Wait on locks in background before releasing events if a syscall was still unwinding.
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

func currentUserPipeSDDL() string {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err == nil && tu != nil && tu.User.Sid != nil {
		if sidStr := tu.User.Sid.String(); sidStr != "" {
			return fmt.Sprintf("D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;%s)", sidStr)
		}
	}
	return "D:(A;;GA;;;SY)(A;;GA;;;BA)"
}

func createTermUIPipeListener() (string, windows.Handle, error) {
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", 0, err
	}
	pipeName := fmt.Sprintf(`\\.\pipe\ldq-term-ui-%d-%s`, os.Getpid(), hex.EncodeToString(rnd[:]))
	sd, err := windows.SecurityDescriptorFromString(currentUserPipeSDDL())
	if err != nil {
		return "", 0, err
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	namePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return "", 0, err
	}
	h, err := windows.CreateNamedPipe(
		namePtr,
		winUIPipeAccessDuplex|windows.FILE_FLAG_OVERLAPPED,
		winUIPipeTypeByte|winUIPipeReadModeByte|winUIPipeWait|winUIPipeRejectRemote,
		1,
		winUIPipeBufSize,
		winUIPipeBufSize,
		5000,
		sa,
	)
	if err != nil {
		return "", 0, err
	}
	return pipeName, h, nil
}

func waitNamedPipeClient(h windows.Handle, timeout time.Duration) error {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ev)

	ov := &windows.Overlapped{HEvent: ev}
	r1, _, callErr := procConnectNamedPipeU.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
	if r1 != 0 {
		runtime.KeepAlive(ov)
		return nil
	}
	if callErr == windows.ERROR_PIPE_CONNECTED {
		runtime.KeepAlive(ov)
		return nil
	}
	if callErr != windows.ERROR_IO_PENDING {
		runtime.KeepAlive(ov)
		return callErr
	}
	ms := uint32(timeout / time.Millisecond)
	if ms == 0 {
		ms = 10000
	}
	res, wErr := windows.WaitForSingleObject(ev, ms)
	if wErr != nil {
		_, _, _ = procCancelIoExTermUI.Call(uintptr(h), 0)
		runtime.KeepAlive(ov)
		return wErr
	}
	if res == uint32(windows.WAIT_TIMEOUT) {
		_, _, _ = procCancelIoExTermUI.Call(uintptr(h), 0)
		runtime.KeepAlive(ov)
		return errors.New("等待原生终端窗口连接超时")
	}
	dummy := new(uint32)
	err = windows.GetOverlappedResult(h, ov, dummy, false)
	runtime.KeepAlive(ov)
	runtime.KeepAlive(dummy)
	if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return err
	}
	return nil
}

func FindTermViewerBinaryPath() string {
	exePath, err := os.Executable()
	if err != nil {
		return ""
	}
	cand := filepath.Join(filepath.Dir(exePath), termViewerExeName)
	if st, err := os.Stat(cand); err == nil && !st.IsDir() {
		return cand
	}
	return ""
}

func (b *desktopTerminalBridge) resolveNativeViewerExePath() string {
	return FindTermViewerBinaryPath()
}

func (b *desktopTerminalBridge) launchNativeTerminalWindow(profileID string, sess *tunnel.ClientSession) (*exec.Cmd, *nativeTermUIProc, error) {
	viewerExe := b.resolveNativeViewerExePath()
	if viewerExe == "" {
		return nil, nil, nil
	}
	pipeName, pipeH, err := createTermUIPipeListener()
	if err != nil {
		return nil, nil, fmt.Errorf("创建终端命名管道失败: %w", err)
	}

	effectiveTheme := "dark"
	if b.app.ResolveEffectiveIsLightTheme(b.app.GetUITheme()) {
		effectiveTheme = "light"
	}
	cmd := exec.Command(viewerExe,
		"--pipe", pipeName,
		"--profile", profileID,
		"--theme", effectiveTheme,
	)
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(pipeH)
		return nil, nil, fmt.Errorf("启动原生终端窗口失败: %w", err)
	}
	if cmd.Process != nil {
		allowProcessForeground(cmd.Process.Pid)
	}

	native := &nativeTermUIProc{
		bridge:    b,
		profileID: profileID,
		pipeName:  pipeName,
		tabs:      make(map[uint32]*tunnel.RemoteTerminalClient),
		tabGen:    make(map[uint32]uint64),
	}

	go func() {
		defer native.closeAllTabs()
		if err := waitNamedPipeClient(pipeH, 12*time.Second); err != nil {
			_ = windows.CloseHandle(pipeH)
			log.Printf("[term-pipe] connect failed: %v", err)
			return
		}
		p, err := newTermUIOverlappedPipe(pipeH)
		if err != nil {
			_ = windows.CloseHandle(pipeH)
			log.Printf("[term-pipe] wrap failed: %v", err)
			return
		}
		native.mu.Lock()
		if native.closed {
			native.mu.Unlock()
			_ = p.Close()
			return
		}
		native.pipe = p
		native.mu.Unlock()

		b.serveNativeTermUI(native, p)
	}()

	_ = sess
	return cmd, native, nil
}
