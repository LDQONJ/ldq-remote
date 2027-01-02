//go:build windows

package main

import (
	"errors"
	"flag"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/windows"
)

func (p *conptyProc) Meta() daemonPTYMeta {
	return daemonPTYMeta{
		ShellID:        p.shellID,
		ShellLabel:     p.shellLabel,
		Elevated:       p.elevated,
		Username:       p.username,
		HomeDir:        p.homeDir,
		SuggestEnabled: p.suggestEnabled,
		SuggestStandby: p.suggestStandby,
		PID:            p.pid,
	}
}

type winSessionDaemon struct {
	*sessionDaemon
	pipeName string
	sddl     string
}

func (d *winSessionDaemon) createPipeInstance() (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString(d.sddl)
	if err != nil {
		return 0, err
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	namePtr, err := windows.UTF16PtrFromString(d.pipeName)
	if err != nil {
		return 0, err
	}
	return windows.CreateNamedPipe(
		namePtr,
		winPipeAccessDuplex|windows.FILE_FLAG_OVERLAPPED,
		winPipeTypeByte|winPipeReadModeByte|winPipeWait|winPipeRejectRemote,
		winPipeUnlimitedMaxInst,
		winPipeBufSize,
		winPipeBufSize,
		5000,
		sa,
	)
}

func (d *winSessionDaemon) serve() {
	go d.readLoop()
	for {
		select {
		case <-d.stopCh:
			return
		default:
		}
		h, err := d.createPipeInstance()
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			_ = windows.CloseHandle(h)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		ov := &windows.Overlapped{HEvent: ev}
		dummy := new(uint32)
		var pinner runtime.Pinner
		pinner.Pin(ov)
		pinner.Pin(dummy)
		cErr := windows.ConnectNamedPipe(h, ov)
		connected := false
		if cErr == nil || errors.Is(cErr, windows.ERROR_PIPE_CONNECTED) {
			connected = true
		} else if errors.Is(cErr, windows.ERROR_IO_PENDING) {
			stopHandle := make(chan struct{})
			cancelDone := make(chan struct{})
			go func() {
				defer close(cancelDone)
				select {
				case <-d.stopCh:
					_, _, _ = procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
				case <-stopHandle:
				}
			}()
			gErr := windows.GetOverlappedResult(h, ov, dummy, true)
			close(stopHandle)
			<-cancelDone
			if gErr == nil || errors.Is(gErr, windows.ERROR_PIPE_CONNECTED) {
				connected = true
			}
		}
		pinner.Unpin()
		_ = windows.CloseHandle(ev)
		if !connected {
			_ = windows.CloseHandle(h)
			select {
			case <-d.stopCh:
				return
			default:
				continue
			}
		}
		pipe, err := newOverlappedPipe(h)
		if err != nil {
			_ = windows.CloseHandle(h)
			continue
		}
		go d.handleClient(pipe)
	}
}

func runDaemon(args []string) error {
	runtime.LockOSThread()
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	sessionID := fs.String("session", "", "session id")
	shellReq := fs.String("shell", "", "pwsh|powershell|cmd")
	titleFlag := fs.String("title", "", "initial custom title")
	colsFlag := fs.Int("cols", termhostproto.DefaultCols, "cols")
	rowsFlag := fs.Int("rows", termhostproto.DefaultRows, "rows")
	cwdFlag := fs.String("cwd", "", "initial working dir")
	ownerFP := fs.String("owner-fp", "", "owner fingerprint")
	ownerName := fs.String("owner-name", "", "owner display name")
	sddlFlag := fs.String("pipe-sddl", "", "named pipe SDDL")
	if err := fs.Parse(args); err != nil {
		return err
	}

	sid := strings.TrimSpace(*sessionID)
	if sid == "" {
		sid = newSessionID()
	}
	shell, shellArgs, err := resolveShell(*shellReq)
	if err != nil {
		return err
	}
	cwd := strings.TrimSpace(*cwdFlag)
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	cols, rows := termhostproto.ClampSize(uint16(*colsFlag), uint16(*rowsFlag))
	proc, err := startConPTY(shell, shellArgs, cwd, sid, cols, rows)
	if err != nil {
		return err
	}

	sddl := strings.TrimSpace(*sddlFlag)
	if sddl == "" {
		sddl = currentUserSDDL()
	}
	core := newSessionDaemon(sid, "windows", proc, *titleFlag, *ownerFP, *ownerName, cols, rows)
	d := &winSessionDaemon{
		sessionDaemon: core,
		pipeName:      termhostproto.PipePathForSession(sid),
		sddl:          sddl,
	}
	d.serve()
	return nil
}
