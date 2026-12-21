//go:build darwin

package tunnel

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/unix"
)

type darwinTargetIdentity struct {
	uid      int
	gid      int
	groups   []uint32
	username string
	homeDir  string
	elevated bool
}

func discoverPlatformShells() []TerminalShellOption {
	userName := ""
	if cid := termhostproto.LookupDarwinConsoleUID(); cid > 0 {
		if u, err := user.LookupId(strconv.Itoa(cid)); err == nil && u != nil {
			userName = u.Username
		}
	}
	if userName == "" {
		userName = resolveDarwinConfiguredLoginUser("")
	}
	defShell := termhostproto.LookupDarwinUserShell(userName)
	raw := termhostproto.DiscoverDarwinShells(defShell)
	out := make([]TerminalShellOption, 0, len(raw))
	for _, s := range raw {
		out = append(out, TerminalShellOption{
			ID:    s.ID,
			Label: s.Label,
			Path:  s.Path,
		})
	}
	return out
}

func verifyDarwinUserPassword(username, password string) error {
	cleanUser := strings.TrimSpace(username)
	if cleanUser == "" || password == "" {
		return errors.New("用户名或密码为空")
	}
	// Note: Keep CGO_ENABLED=0 compatibility; never log password arguments.
	cmd := exec.Command("/usr/bin/dscl", ".", "-authonly", cleanUser, password)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return err
		}
		return errors.New(msg)
	}
	return nil
}

func resolveDarwinTargetIdentity(spec terminalSpawnSpec) (darwinTargetIdentity, error) {
	euid := os.Geteuid()
	defaultUser := resolveDarwinConfiguredLoginUser("")
	if spec.ForceLogon {
		if strings.TrimSpace(spec.Username) == "" || spec.Password == "" {
			return darwinTargetIdentity{}, &terminalSpawnError{
				Code:        TerminalErrCodeAuthRequired,
				Message:     "请输入 macOS 用户名和密码",
				NeedsLogon:  true,
				DefaultUser: defaultUser,
			}
		}
		if err := verifyDarwinUserPassword(spec.Username, spec.Password); err != nil {
			return darwinTargetIdentity{}, &terminalSpawnError{
				Code:        TerminalErrCodeAuthFailed,
				Message:     fmt.Sprintf("macOS 账号验证失败: %v", err),
				NeedsLogon:  true,
				DefaultUser: strings.TrimSpace(spec.Username),
			}
		}
		u, err := user.Lookup(strings.TrimSpace(spec.Username))
		if err != nil {
			return darwinTargetIdentity{}, &terminalSpawnError{
				Code:    TerminalErrCodeAuthFailed,
				Message: fmt.Sprintf("未找到本地用户 %s: %v", spec.Username, err),
			}
		}
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		if euid != 0 && uid != euid {
			return darwinTargetIdentity{}, &terminalSpawnError{
				Code:    TerminalErrCodeSpawnFailed,
				Message: "当前后台服务以普通用户运行，无法切换到其他 macOS 账号；请先升级为系统级后台服务",
			}
		}
		return darwinTargetIdentity{
			uid:      uid,
			gid:      gid,
			groups:   termhostproto.LookupUserGroups(u),
			username: u.Username,
			homeDir:  u.HomeDir,
			elevated: uid == 0,
		}, nil
	}

	if euid == 0 {
		if spec.Elevated {
			uid, gid, groups, username, homeDir := termhostproto.ResolveDarwinSpawnUser(0, 0, "root")
			return darwinTargetIdentity{
				uid:      uid,
				gid:      gid,
				groups:   groups,
				username: username,
				homeDir:  homeDir,
				elevated: true,
			}, nil
		}
		targetUID := termhostproto.LookupDarwinConsoleUID()
		if targetUID > 0 {
			uid, gid, groups, username, homeDir := termhostproto.ResolveDarwinSpawnUser(targetUID, -1, "")
			return darwinTargetIdentity{
				uid:      uid,
				gid:      gid,
				groups:   groups,
				username: username,
				homeDir:  homeDir,
				elevated: uid == 0,
			}, nil
		}
		if defaultUser != "" {
			uid, gid, groups, username, homeDir := termhostproto.ResolveDarwinSpawnUser(-1, -1, defaultUser)
			return darwinTargetIdentity{
				uid:      uid,
				gid:      gid,
				groups:   groups,
				username: username,
				homeDir:  homeDir,
				elevated: uid == 0,
			}, nil
		}
		uid, gid, groups, username, homeDir := termhostproto.ResolveDarwinSpawnUser(0, 0, "root")
		return darwinTargetIdentity{
			uid:      uid,
			gid:      gid,
			groups:   groups,
			username: username,
			homeDir:  homeDir,
			elevated: true,
		}, nil
	}

	uid, gid, groups, username, homeDir := termhostproto.ResolveDarwinSpawnUser(-1, -1, "")
	return darwinTargetIdentity{
		uid:      uid,
		gid:      gid,
		groups:   groups,
		username: username,
		homeDir:  homeDir,
		elevated: false,
	}, nil
}

type directDarwinPTYBackend struct {
	mu         sync.Mutex
	master     *os.File
	cmd        *exec.Cmd
	pid        uint32
	shellID    string
	shellLabel string
	elevated   bool
	username   string
	waitOnce   sync.Once
	exitCode   int
	closed     bool
}

func spawnPlatformTerminalBackend(spec terminalSpawnSpec) (terminalProcessBackend, error) {
	ident, err := resolveDarwinTargetIdentity(spec)
	if err != nil {
		return nil, err
	}
	cols, rows := clampTerminalSize(spec.Cols, spec.Rows)
	defShell := termhostproto.LookupDarwinUserShell(ident.username)
	shell, shellArgs, err := termhostproto.ResolveDarwinShell(spec.Shell, defShell)
	if err != nil {
		return nil, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: err.Error()}
	}
	master, slave, err := termhostproto.OpenDarwinPTY()
	if err != nil {
		return nil, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: err.Error()}
	}
	_ = unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
	if err := termhostproto.ChownPTYSlaveForUser(slave, ident.uid); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: fmt.Sprintf("设置终端权限失败: %v", err)}
	}

	cmd := exec.Command(shell.Path, shellArgs...)
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	if ident.homeDir != "" {
		if st, sErr := os.Stat(ident.homeDir); sErr == nil && st.IsDir() {
			cmd.Dir = ident.homeDir
		}
	}
	cmd.Env = termhostproto.BuildDarwinPTYEnv(ident.username, ident.homeDir, shell.Path, spec.SessionID)
	sysAttr := &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	if os.Geteuid() == 0 && ident.uid != 0 {
		sysAttr.Credential = &syscall.Credential{
			Uid:    uint32(ident.uid),
			Gid:    uint32(ident.gid),
			Groups: ident.groups,
		}
	}
	cmd.SysProcAttr = sysAttr
	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, &terminalSpawnError{Code: TerminalErrCodeSpawnFailed, Message: fmt.Sprintf("启动终端进程失败: %v", err)}
	}
	_ = slave.Close()
	return &directDarwinPTYBackend{
		master:     master,
		cmd:        cmd,
		pid:        uint32(cmd.Process.Pid),
		shellID:    shell.ID,
		shellLabel: shell.Label,
		elevated:   ident.elevated,
		username:   ident.username,
	}, nil
}

func (b *directDarwinPTYBackend) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n, err := b.master.Read(p)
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

func (b *directDarwinPTYBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	m := b.master
	closed := b.closed
	b.mu.Unlock()
	if closed || m == nil || len(p) == 0 {
		return 0, io.ErrClosedPipe
	}
	return m.Write(p)
}

func (b *directDarwinPTYBackend) Resize(cols, rows uint16) error {
	b.mu.Lock()
	m := b.master
	closed := b.closed
	b.mu.Unlock()
	if closed || m == nil {
		return nil
	}
	return unix.IoctlSetWinsize(int(m.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
}

func (b *directDarwinPTYBackend) Kill() error {
	pid := int(b.pid)
	if pid <= 0 {
		return nil
	}
	_ = unix.Kill(-pid, unix.SIGHUP)
	go func(pgid int) {
		time.Sleep(250 * time.Millisecond)
		_ = unix.Kill(-pgid, unix.SIGKILL)
	}(pid)
	return nil
}

func (b *directDarwinPTYBackend) Wait() int {
	b.waitOnce.Do(func() {
		if b.cmd != nil {
			if err := b.cmd.Wait(); err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					b.exitCode = exitErr.ExitCode()
				} else {
					b.exitCode = 1
				}
			}
		}
	})
	return b.exitCode
}

func (b *directDarwinPTYBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	m := b.master
	b.master = nil
	b.mu.Unlock()
	if m != nil {
		return m.Close()
	}
	return nil
}

func (b *directDarwinPTYBackend) PID() uint32              { return b.pid }
func (b *directDarwinPTYBackend) ShellID() string          { return b.shellID }
func (b *directDarwinPTYBackend) ShellLabel() string       { return b.shellLabel }
func (b *directDarwinPTYBackend) ResolvedElevated() bool   { return b.elevated }
func (b *directDarwinPTYBackend) ResolvedUsername() string { return b.username }

func RunTerminalHelper(args []string) error {
	return errors.New("terminal-helper is only supported on Windows")
}
