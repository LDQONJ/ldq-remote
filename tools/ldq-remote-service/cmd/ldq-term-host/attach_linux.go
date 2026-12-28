//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/unix"
)

func queryTTYSize(fd int) (uint16, uint16) {
	ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
	if err != nil || ws == nil || ws.Col == 0 || ws.Row == 0 {
		return termhostproto.DefaultCols, termhostproto.DefaultRows
	}
	return termhostproto.ClampSize(ws.Col, ws.Row)
}

func makeRawTermios(orig unix.Termios) unix.Termios {
	raw := orig
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	return raw
}

func runAttach(args []string) error {
	if len(args) < 1 {
		return errors.New("用法: ldq-term-host attach <sessionId>")
	}
	sid := strings.TrimSpace(args[0])
	if sid == "" {
		return errors.New("sessionId 不能为空")
	}
	if cur := strings.TrimSpace(os.Getenv("LDQ_TERM_SESSION")); cur != "" && strings.EqualFold(cur, sid) {
		return fmt.Errorf("当前已处于终端会话 %s 内部，禁止自嵌套接入（请先按 Ctrl+B d 分离后再接入）", sid)
	}
	conn, err := dialSessionSocket(sid, 8*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	stdinFD := int(os.Stdin.Fd())
	stdoutFD := int(os.Stdout.Fd())
	var origTermios *unix.Termios
	if t, tErr := unix.IoctlGetTermios(stdinFD, unix.TCGETS); tErr == nil && t != nil {
		origCopy := *t
		origTermios = &origCopy
		raw := makeRawTermios(*t)
		_ = unix.IoctlSetTermios(stdinFD, unix.TCSETS, &raw)
		defer func() {
			_ = unix.IoctlSetTermios(stdinFD, unix.TCSETS, origTermios)
		}()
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

	cols, rows := queryTTYSize(stdoutFD)
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action:     "attach",
		RenderMode: "vt",
		Cols:       cols,
		Rows:       rows,
		LastSeq:    0,
	}); err != nil {
		return err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp); err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Time{})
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
		return termhostproto.WriteFrame(conn, msgType, payload)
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
	var replayDone atomic.Bool
	if vtMode || resp.CurrentSeq <= resp.ReplayBaseSeq {
		replayDone.Store(true)
	}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(stopCh) }) }

	winchCh := make(chan os.Signal, 4)
	signal.Notify(winchCh, syscall.SIGWINCH)
	defer signal.Stop(winchCh)
	go func() {
		lastCols, lastRows := cols, rows
		for {
			select {
			case <-stopCh:
				return
			case <-winchCh:
				if !replayDone.Load() {
					continue
				}
				c, r := queryTTYSize(stdoutFD)
				if c != lastCols || r != lastRows {
					lastCols, lastRows = c, r
					_ = sendResize(c, r)
				}
			}
		}
	}()

	// Stdin -> socket (Ctrl+B then 'd' detaches cleanly without killing the session).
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
					if b == 0x02 {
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
					_ = conn.Close()
					stop()
					return
				}
			}
			if rErr != nil {
				_ = conn.Close()
				stop()
				return
			}
		}
	}()

	for {
		mt, payload, err := termhostproto.ReadFrame(conn)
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
				if !replayDone.Load() && seq >= replayTargetSeq {
					replayDone.Store(true)
					c, r := queryTTYSize(stdoutFD)
					if resp.Info == nil || resp.Info.Cols != c || resp.Info.Rows != r {
						_ = sendResize(c, r)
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
	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func runNew(args []string) error {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	shellReq := fs.String("shell", "", "bash|zsh|fish|pwsh|sh")
	titleFlag := fs.String("title", "", "optional custom title")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sid := newSessionID()
	cwd, _ := os.Getwd()
	cols, rows := queryTTYSize(int(os.Stdout.Fd()))
	if err := spawnDetachedDaemonSelf(sid, *shellReq, *titleFlag, cols, rows, cwd); err != nil {
		return fmt.Errorf("启动守护终端失败: %w", err)
	}
	conn, err := dialSessionSocket(sid, 8*time.Second)
	if err != nil {
		return fmt.Errorf("等待守护终端就绪失败: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(1 * time.Second))
	_ = termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, termhostproto.HelloRequest{Action: "info"})
	var resp termhostproto.HelloResponse
	_ = termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp)
	_ = conn.Close()
	return runAttach([]string{sid})
}

func runList() error {
	socks := termhostproto.DiscoverSessionSockets(lookupLinuxActiveUID())
	if len(socks) == 0 {
		fmt.Println("当前没有运行中的 LDQ 托管终端会话")
		return nil
	}
	found := 0
	for _, s := range socks {
		conn, err := dialSessionSocketPath(s.Path, 500*time.Millisecond)
		if err != nil {
			_ = os.Remove(s.Path)
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
		_ = termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, termhostproto.HelloRequest{Action: "info"})
		var resp termhostproto.HelloResponse
		err = termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp)
		_ = conn.Close()
		if err == nil && resp.OK && resp.Info != nil {
			m := resp.Info
			fmt.Printf("%s\t%s\t%s\tpid=%d\tattached=%d\tstate=%s\n", m.SessionID, m.Title, m.ShellLabel, m.PID, m.AttachedCount, m.State)
			found++
		}
	}
	if found == 0 {
		fmt.Println("当前没有运行中的 LDQ 托管终端会话")
	}
	return nil
}

func runRename(args []string) error {
	if len(args) < 2 {
		return errors.New("用法: ldq-term-host rename <sessionId> <title>")
	}
	conn, err := dialSessionSocket(args[0], 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if err := termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action: "rename",
		Title:  strings.Join(args[1:], " "),
	}); err != nil {
		return err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp); err != nil {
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
	conn, err := dialSessionSocket(args[0], 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if err := termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, termhostproto.HelloRequest{Action: "kill"}); err != nil {
		return err
	}
	var resp termhostproto.HelloResponse
	_ = termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp)
	return nil
}
