//go:build darwin

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/unix"
)

func newSessionID() string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	return "term-" + hex.EncodeToString(raw[:])
}

func lookupDarwinConsoleUID() int {
	return termhostproto.LookupDarwinConsoleUID()
}

type darwinPTYProc struct {
	mu         sync.Mutex
	master     *os.File
	cmd        *exec.Cmd
	pid            uint32
	shellID        string
	shellLabel     string
	elevated       bool
	username       string
	homeDir        string
	uid            int
	gid            int
	suggestEnabled bool
	waitOnce       sync.Once
	exitCode   int
	closed     bool
}

type darwinSpawnOpts struct {
	SessionID string
	ShellReq  string
	Cwd       string
	Cols      uint16
	Rows      uint16
	TargetUID int // -1 = keep current EUID
	TargetGID int // -1 = resolve from TargetUID
	UserName  string
}

func startDarwinPTY(opts darwinSpawnOpts) (*darwinPTYProc, int, int, error) {
	cols, rows := termhostproto.ClampSize(opts.Cols, opts.Rows)
	uid, gid, groups, username, homeDir := termhostproto.ResolveDarwinSpawnUser(opts.TargetUID, opts.TargetGID, opts.UserName)
	defShell := termhostproto.LookupDarwinUserShell(username)
	shell, shellArgs, err := termhostproto.ResolveDarwinShell(opts.ShellReq, defShell)
	if err != nil {
		return nil, uid, gid, err
	}

	master, slave, err := termhostproto.OpenDarwinPTY()
	if err != nil {
		return nil, uid, gid, err
	}
	_ = unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
	if err := termhostproto.ChownPTYSlaveForUser(slave, uid); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, uid, gid, fmt.Errorf("chown pty slave for uid %d: %w", uid, err)
	}

	env := termhostproto.BuildDarwinPTYEnv(username, homeDir, shell.Path, opts.SessionID)
	shellArgs, env, suggestEnabled := prepareUnixShellIntegration(shell.ID, shellArgs, env, uid, gid)

	cmd := exec.Command(shell.Path, shellArgs...)
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = homeDir
	}
	if cwd != "" {
		if st, sErr := os.Stat(cwd); sErr == nil && st.IsDir() {
			cmd.Dir = cwd
		}
	}
	cmd.Env = env
	sysAttr := &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	if os.Geteuid() == 0 && uid != 0 {
		sysAttr.Credential = &syscall.Credential{
			Uid:    uint32(uid),
			Gid:    uint32(gid),
			Groups: groups,
		}
	}
	cmd.SysProcAttr = sysAttr

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, uid, gid, fmt.Errorf("start shell %s: %w", shell.Path, err)
	}
	_ = slave.Close()

	return &darwinPTYProc{
		master:         master,
		cmd:            cmd,
		pid:            uint32(cmd.Process.Pid),
		shellID:        shell.ID,
		shellLabel:     shell.Label,
		elevated:       uid == 0,
		username:       username,
		homeDir:        homeDir,
		uid:            uid,
		gid:            gid,
		suggestEnabled: suggestEnabled,
	}, uid, gid, nil
}

func (p *darwinPTYProc) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	n, err := p.master.Read(buf)
	if n > 0 {
		return n, nil
	}
	if err != nil {
		if errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed) {
			return 0, io.EOF
		}
		return 0, err
	}
	return 0, io.EOF
}

func (p *darwinPTYProc) Write(buf []byte) (int, error) {
	p.mu.Lock()
	m := p.master
	closed := p.closed
	p.mu.Unlock()
	if closed || m == nil || len(buf) == 0 {
		return 0, io.ErrClosedPipe
	}
	return m.Write(buf)
}

func (p *darwinPTYProc) Resize(cols, rows uint16) error {
	p.mu.Lock()
	m := p.master
	closed := p.closed
	p.mu.Unlock()
	if closed || m == nil {
		return nil
	}
	return unix.IoctlSetWinsize(int(m.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
}

func (p *darwinPTYProc) Kill() {
	p.mu.Lock()
	pid := int(p.pid)
	p.mu.Unlock()
	if pid <= 0 {
		return
	}
	_ = unix.Kill(-pid, unix.SIGHUP)
	go func(pgid int) {
		time.Sleep(250 * time.Millisecond)
		_ = unix.Kill(-pgid, unix.SIGKILL)
	}(pid)
}

func (p *darwinPTYProc) Wait() int {
	p.waitOnce.Do(func() {
		if p.cmd != nil {
			err := p.cmd.Wait()
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					p.exitCode = exitErr.ExitCode()
				} else {
					p.exitCode = 1
				}
			}
		}
	})
	return p.exitCode
}

func (p *darwinPTYProc) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	m := p.master
	p.master = nil
	p.mu.Unlock()
	if m != nil {
		_ = m.Close()
	}
}

func (p *darwinPTYProc) EchoEnabled() bool {
	p.mu.Lock()
	m := p.master
	closed := p.closed
	p.mu.Unlock()
	if closed || m == nil {
		return false
	}
	tios, err := unix.IoctlGetTermios(int(m.Fd()), unix.TIOCGETA)
	if err != nil || tios == nil {
		return true
	}
	// Interactive line editors (Zsh ZLE, Bash Readline) clear both ICANON and ECHO
	// because they echo characters themselves; kernel password prompts keep ICANON=1
	// while clearing ECHO=0.
	return (tios.Lflag&unix.ICANON) == 0 || (tios.Lflag&unix.ECHO) != 0
}

func (p *darwinPTYProc) Meta() daemonPTYMeta {
	return daemonPTYMeta{
		ShellID:        p.shellID,
		ShellLabel:     p.shellLabel,
		Elevated:       p.elevated,
		Username:       p.username,
		HomeDir:        p.homeDir,
		UID:            p.uid,
		GID:            p.gid,
		SuggestEnabled: p.suggestEnabled,
		PID:            p.pid,
	}
}
