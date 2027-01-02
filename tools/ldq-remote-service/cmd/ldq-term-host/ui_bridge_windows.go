//go:build windows

package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/windows"
)

func dialLocalSession(sessionID string, timeout time.Duration) (io.ReadWriteCloser, error) {
	return dialSessionPipeOverlapped(sessionID, timeout)
}

func listLocalDaemonSessions() []termhostproto.SessionMeta {
	ids := discoverSessionIDs()
	out := make([]termhostproto.SessionMeta, 0, len(ids))
	for _, id := range ids {
		pipe, err := dialSessionPipeOverlapped(id, 400*time.Millisecond)
		if err != nil {
			continue
		}
		_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHello, termhostproto.HelloRequest{Action: "info"})
		var resp termhostproto.HelloResponse
		err = termhostproto.ReadJSONFrame(pipe, termhostproto.MsgHelloResp, &resp)
		_ = pipe.Close()
		if err == nil && resp.OK && resp.Info != nil {
			out = append(out, *resp.Info)
		}
	}
	return out
}

func listLocalShellOptions() []uiShellOption {
	raw := discoverShells("")
	out := make([]uiShellOption, 0, len(raw))
	for _, s := range raw {
		out = append(out, uiShellOption{
			ID:    s.ID,
			Label: s.Label,
			Path:  s.Path,
		})
	}
	return out
}

func createLocalUIServerPipe(pipeName string) (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString(currentUserSDDL())
	if err != nil {
		return 0, err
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
	return windows.CreateNamedPipe(
		namePtr,
		winPipeAccessDuplex|windows.FILE_FLAG_OVERLAPPED,
		winPipeTypeByte|winPipeReadModeByte|winPipeWait|winPipeRejectRemote,
		1,
		winPipeBufSize,
		winPipeBufSize,
		5000,
		sa,
	)
}

func waitSinglePipeClient(h windows.Handle, timeout time.Duration) error {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ev)

	ov := &windows.Overlapped{HEvent: ev}
	dummy := new(uint32)
	var pinner runtime.Pinner
	pinner.Pin(ov)
	pinner.Pin(dummy)
	defer pinner.Unpin()

	cErr := windows.ConnectNamedPipe(h, ov)
	if cErr == nil || errors.Is(cErr, windows.ERROR_PIPE_CONNECTED) {
		return nil
	}
	if !errors.Is(cErr, windows.ERROR_IO_PENDING) {
		return cErr
	}
	ms := uint32(timeout / time.Millisecond)
	if ms == 0 {
		ms = 15000
	}
	res, wErr := windows.WaitForSingleObject(ev, ms)
	if wErr != nil {
		_, _, _ = procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
		_ = windows.GetOverlappedResult(h, ov, dummy, true)
		return wErr
	}
	if res == uint32(windows.WAIT_TIMEOUT) {
		_, _, _ = procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
		_ = windows.GetOverlappedResult(h, ov, dummy, true)
		return errors.New("等待本机终端窗口连接超时")
	}
	if err := windows.GetOverlappedResult(h, ov, dummy, true); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return err
	}
	return nil
}

func runServeUI(args []string) error {
	fs := flag.NewFlagSet("serve-ui", flag.ContinueOnError)
	pipeName := fs.String("pipe", "", "named pipe path to serve")
	theme := fs.String("theme", "dark", "initial theme (dark|light)")
	focusSID := fs.String("focus-session", "", "optional session id to focus")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pn := strings.TrimSpace(*pipeName)
	if pn == "" {
		return errors.New("用法: ldq-term-host serve-ui --pipe <pipePath> [--theme dark|light] [--focus-session sid]")
	}
	h, err := createLocalUIServerPipe(pn)
	if err != nil {
		return err
	}
	if err := waitSinglePipeClient(h, 15*time.Second); err != nil {
		_ = windows.CloseHandle(h)
		return err
	}
	pipe, err := newOverlappedPipe(h)
	if err != nil {
		_ = windows.CloseHandle(h)
		return err
	}
	serveLocalTermUIConn(pipe, "windows", uiBridgeOpts{
		theme:          *theme,
		focusSessionID: *focusSID,
	})
	_ = os.Stdout.Sync()
	return nil
}
