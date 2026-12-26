//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/windows"
)

const consoleClearMask = windows.ENABLE_ECHO_INPUT |
	windows.ENABLE_LINE_INPUT |
	windows.ENABLE_PROCESSED_INPUT |
	windows.ENABLE_WINDOW_INPUT

func applyAttachInputMode(stdinH windows.Handle, origInMode uint32, mouseTracking bool) {
	var mode uint32
	if mouseTracking {
		mode = (origInMode | windows.ENABLE_VIRTUAL_TERMINAL_INPUT | windows.ENABLE_MOUSE_INPUT | windows.ENABLE_EXTENDED_FLAGS) &^
			(consoleClearMask | windows.ENABLE_QUICK_EDIT_MODE)
	} else {
		// Default shell mode: keep QuickEdit enabled and MouseInput off so Windows Terminal
		// handles drag/double-click selection, right-click copy/paste, and mouse wheel scrollback natively.
		mode = (origInMode | windows.ENABLE_VIRTUAL_TERMINAL_INPUT | windows.ENABLE_QUICK_EDIT_MODE | windows.ENABLE_EXTENDED_FLAGS) &^
			(consoleClearMask | windows.ENABLE_MOUSE_INPUT)
	}
	_ = windows.SetConsoleMode(stdinH, mode)
}

func queryConsoleSize(stdout windows.Handle) (uint16, uint16) {
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(stdout, &info); err != nil {
		return termhostproto.DefaultCols, termhostproto.DefaultRows
	}
	w := int(info.Window.Right-info.Window.Left) + 1
	h := int(info.Window.Bottom-info.Window.Top) + 1
	if w < termhostproto.MinCols {
		w = termhostproto.DefaultCols
	}
	if h < termhostproto.MinRows {
		h = termhostproto.DefaultRows
	}
	return termhostproto.ClampSize(uint16(w), uint16(h))
}

func runAttach(args []string) error {
	if len(args) < 1 {
		return errors.New("用法: ldq-term-host attach <sessionId>")
	}
	sid := strings.TrimSpace(args[0])
	if sid == "" {
		return errors.New("sessionId 不能为空")
	}

	pipe, err := dialSessionPipeOverlapped(sid, 8*time.Second)
	if err != nil {
		return fmt.Errorf("连接会话 %s 失败: %w", sid, err)
	}
	defer pipe.Close()

	stdinH := windows.Handle(os.Stdin.Fd())
	stdoutH := windows.Handle(os.Stdout.Fd())
	var origInMode, origOutMode uint32
	hasInMode := windows.GetConsoleMode(stdinH, &origInMode) == nil
	hasOutMode := windows.GetConsoleMode(stdoutH, &origOutMode) == nil
	curMouseMode := false
	if hasInMode {
		applyAttachInputMode(stdinH, origInMode, false)
		defer windows.SetConsoleMode(stdinH, origInMode)
	}
	if hasOutMode {
		newOut := origOutMode | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING | windows.DISABLE_NEWLINE_AUTO_RETURN
		_ = windows.SetConsoleMode(stdoutH, newOut)
		defer windows.SetConsoleMode(stdoutH, origOutMode)
	}

	var modeTracker termhostproto.VTModeTracker
	defer func() {
		var cleanup strings.Builder
		if modeTracker.MouseTrackingActive() || modeTracker.SGRMouseActive() {
			cleanup.WriteString("\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l")
		}
		if modeTracker.AltScreenActive() {
			cleanup.WriteString("\x1b[?1049l")
		}
		if modeTracker.CursorHidden() {
			cleanup.WriteString("\x1b[?25h")
		}
		cleanup.WriteString("\x1b[0 q")
		if cleanup.Len() > 0 {
			_, _ = os.Stdout.WriteString(cleanup.String())
		}
	}()

	cols, rows := queryConsoleSize(stdoutH)
	if err := termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action:     "attach",
		RenderMode: "vt",
		Cols:       cols,
		Rows:       rows,
		LastSeq:    0,
	}); err != nil {
		return err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(pipe, termhostproto.MsgHelloResp, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	if resp.Info != nil && resp.Info.Title != "" {
		_, _ = fmt.Fprintf(os.Stdout, "\x1b]0;%s\x07", resp.Info.Title)
	}

	var writeMu sync.Mutex
	sendFrame := func(msgType byte, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return termhostproto.WriteFrame(pipe, msgType, payload)
	}
	sendResize := func(c, r uint16) error {
		var buf [4]byte
		binary.BigEndian.PutUint16(buf[0:2], c)
		binary.BigEndian.PutUint16(buf[2:4], r)
		return sendFrame(termhostproto.MsgResize, buf[:])
	}

	vtMode := strings.EqualFold(resp.RenderMode, "vt")
	if !vtMode {
		_, _ = os.Stdout.WriteString("\x1b[0m\x1b[2J\x1b[3J\x1b[H")
	}
	replayTargetSeq := resp.CurrentSeq
	needResize := !vtMode && (resp.Info == nil || resp.Info.Cols != cols || resp.Info.Rows != rows)
	var replayDone atomic.Bool
	if vtMode || resp.CurrentSeq <= resp.ReplayBaseSeq {
		replayDone.Store(true)
		if needResize {
			_ = sendResize(cols, rows)
			needResize = false
		}
	}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(stopCh) }) }

	// Periodic console size watcher (simple, zero input-buffer races).
	go func() {
		lastCols, lastRows := cols, rows
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if !replayDone.Load() {
					continue
				}
				c, r := queryConsoleSize(stdoutH)
				if c != lastCols || r != lastRows {
					lastCols, lastRows = c, r
					if err := sendResize(c, r); err != nil {
						return
					}
				}
			}
		}
	}()

	// Stdin -> pipe (supports Ctrl+B then 'd' to detach cleanly without killing the session).
	go func() {
		buf := make([]byte, 4096)
		prefixArmed := false
		for {
			n, rErr := os.Stdin.Read(buf)
			if n > 0 {
				var out []byte
				detached := false
				for i := 0; i < n; i++ {
					b := buf[i]
					if prefixArmed {
						prefixArmed = false
						if b == 'd' || b == 'D' {
							detached = true
							break
						}
						out = append(out, 0x02, b)
						continue
					}
					if b == 0x02 { // Ctrl+B
						prefixArmed = true
						continue
					}
					out = append(out, b)
				}
				if len(out) > 0 {
					if err := sendFrame(termhostproto.MsgData, out); err != nil {
						stop()
						return
					}
				}
				if detached {
					_ = pipe.Close()
					stop()
					return
				}
			}
			if rErr != nil {
				_ = pipe.Close()
				stop()
				return
			}
		}
	}()

	// Pipe -> stdout.
	for {
		mt, payload, err := termhostproto.ReadFrame(pipe)
		if err != nil {
			break
		}
		switch mt {
		case termhostproto.MsgData:
			if len(payload) > 8 {
				seq := binary.BigEndian.Uint64(payload[:8])
				data := payload[8:]
				modeTracker.Feed(data)
				_, _ = os.Stdout.Write(data)
				if hasInMode {
					wantMouse := modeTracker.MouseTrackingActive()
					if wantMouse != curMouseMode {
						curMouseMode = wantMouse
						applyAttachInputMode(stdinH, origInMode, curMouseMode)
					}
				}
				if !replayDone.Load() && seq >= replayTargetSeq {
					replayDone.Store(true)
					if needResize {
						curCols, curRows := queryConsoleSize(stdoutH)
						if resp.Info == nil || resp.Info.Cols != curCols || resp.Info.Rows != curRows {
							_ = sendResize(curCols, curRows)
						}
						needResize = false
					}
				}
			}
		case termhostproto.MsgTitle:
			if len(payload) > 0 {
				_, _ = fmt.Fprintf(os.Stdout, "\x1b]0;%s\x07", string(payload))
			}
		case termhostproto.MsgExit:
			stop()
			return nil
		}
	}
	stop()
	return nil
}

func spawnDetachedDaemonSelf(sid, shellReq, title string, cols, rows uint16, cwd string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{
		"daemon",
		"-session", sid,
		"-cols", fmt.Sprintf("%d", cols),
		"-rows", fmt.Sprintf("%d", rows),
		"-owner-name", "本机终端",
	}
	if strings.TrimSpace(shellReq) != "" {
		args = append(args, "-shell", strings.TrimSpace(shellReq))
	}
	if strings.TrimSpace(title) != "" {
		args = append(args, "-title", strings.TrimSpace(title))
	}
	if strings.TrimSpace(cwd) != "" {
		args = append(args, "-cwd", strings.TrimSpace(cwd))
	}

	appPtr, _ := windows.UTF16PtrFromString(exe)
	cmdPtr, err := windows.UTF16PtrFromString(buildCmdLine(exe, args))
	if err != nil {
		return err
	}
	var cwdPtr *uint16
	if strings.TrimSpace(cwd) != "" {
		cwdPtr, _ = windows.UTF16PtrFromString(cwd)
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE
	var pi windows.ProcessInformation

	// Try breaking away from Windows Terminal's KillOnJobClose job object first.
	// Deliberately omit CREATE_NEW_PROCESS_GROUP because Windows sets an inherited
	// SetConsoleCtrlHandler(NULL, TRUE) flag that breaks Ctrl+C in child ConPTY sessions.
	flags := uint32(windows.CREATE_NO_WINDOW | winCreateBreakawayJob | winDetachedProcess)
	err = windows.CreateProcess(appPtr, cmdPtr, nil, nil, false, flags, nil, cwdPtr, &si, &pi)
	if err != nil {
		flags = uint32(windows.CREATE_NO_WINDOW | winDetachedProcess)
		err = windows.CreateProcess(appPtr, cmdPtr, nil, nil, false, flags, nil, cwdPtr, &si, &pi)
		if err != nil {
			return err
		}
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	return nil
}

func runNew(args []string) error {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	shellReq := fs.String("shell", "", "pwsh|powershell|cmd")
	titleFlag := fs.String("title", "", "optional custom title")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sid := newSessionID()
	cwd, _ := os.Getwd()
	cols, rows := queryConsoleSize(windows.Handle(os.Stdout.Fd()))
	if err := spawnDetachedDaemonSelf(sid, *shellReq, *titleFlag, cols, rows, cwd); err != nil {
		return fmt.Errorf("启动守护终端失败: %w", err)
	}
	// Wait briefly until daemon pipe answers info handshake.
	pipe, err := dialSessionPipeOverlapped(sid, 8*time.Second)
	if err != nil {
		return fmt.Errorf("等待守护终端就绪失败: %w", err)
	}
	_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHello, termhostproto.HelloRequest{Action: "info"})
	var resp termhostproto.HelloResponse
	_ = termhostproto.ReadJSONFrame(pipe, termhostproto.MsgHelloResp, &resp)
	_ = pipe.Close()

	return runAttach([]string{sid})
}

func runList() error {
	ids := discoverSessionIDs()
	if len(ids) == 0 {
		fmt.Println("当前没有运行中的 LDQ 托管终端会话")
		return nil
	}
	for _, id := range ids {
		pipe, err := dialSessionPipeOverlapped(id, 500*time.Millisecond)
		if err != nil {
			continue
		}
		_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHello, termhostproto.HelloRequest{Action: "info"})
		var resp termhostproto.HelloResponse
		err = termhostproto.ReadJSONFrame(pipe, termhostproto.MsgHelloResp, &resp)
		_ = pipe.Close()
		if err == nil && resp.OK && resp.Info != nil {
			m := resp.Info
			fmt.Printf("%s\t%s\t%s\tpid=%d\tattached=%d\tstate=%s\n", m.SessionID, m.Title, m.ShellLabel, m.PID, m.AttachedCount, m.State)
		}
	}
	return nil
}

func runRename(args []string) error {
	if len(args) < 2 {
		return errors.New("用法: ldq-term-host rename <sessionId> <title>")
	}
	pipe, err := dialSessionPipeOverlapped(args[0], 2*time.Second)
	if err != nil {
		return err
	}
	defer pipe.Close()
	if err := termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action: "rename",
		Title:  strings.Join(args[1:], " "),
	}); err != nil {
		return err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(pipe, termhostproto.MsgHelloResp, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	return nil
}

func runKill(args []string) error {
	if len(args) < 1 {
		return errors.New("用法: ldq-term-host kill <sessionId>")
	}
	pipe, err := dialSessionPipeOverlapped(args[0], 2*time.Second)
	if err != nil {
		return err
	}
	defer pipe.Close()
	if err := termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHello, termhostproto.HelloRequest{Action: "kill"}); err != nil {
		return err
	}
	var resp termhostproto.HelloResponse
	_ = termhostproto.ReadJSONFrame(pipe, termhostproto.MsgHelloResp, &resp)
	return nil
}
