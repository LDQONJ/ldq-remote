//go:build darwin

package tunnel

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const darwinLoginWindowSessionID uint32 = 1

type managedStreamerProc struct {
	sessionID    uint32
	listenTarget string
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	authToken    string
	doneCh       chan struct{}
	killFn       func()
	killOnce     sync.Once
}

func currentDarwinConsoleUID() (uint32, bool) {
	var st syscall.Stat_t
	if err := syscall.Stat("/dev/console", &st); err != nil {
		return 0, false
	}
	return st.Uid, true
}

func darwinSessionIDForConsoleUID(uid uint32) uint32 {
	if uid == 0 {
		return darwinLoginWindowSessionID
	}
	return 100000 + uid
}

func currentConsoleSessionID() uint32 {
	if bridge := currentDarwinSessionBridge(); bridge != nil {
		if sid := bridge.activeConsoleSessionID(); sid != 0 {
			return sid
		}
	}
	if uid, ok := currentDarwinConsoleUID(); ok {
		if isDarwinDaemonRunning() || os.Geteuid() == 0 {
			return darwinSessionIDForConsoleUID(uid)
		}
	}
	return 0
}

func newDarwinStreamerAuthToken() string {
	var rnd [32]byte
	_, _ = rand.Read(rnd[:])
	return hex.EncodeToString(rnd[:])
}

func startStreamerProcessForHost(binPath, target string, onExit func()) (*managedStreamerProc, error) {
	authToken := newDarwinStreamerAuthToken()

	if bridge := currentDarwinSessionBridge(); bridge != nil && os.Geteuid() == 0 {
		proc, err := bridge.startStreamerViaActiveAgent(target, authToken, onExit)
		if err == nil {
			return proc, nil
		}
		// Only fall back to direct local launch if system isn't running under launchd GUI split
		// or bridge genuinely has no GUI session yet.
		return nil, err
	}

	mode := "aqua"
	if uid, ok := currentDarwinConsoleUID(); ok && uid == 0 && os.Geteuid() == 0 {
		mode = "loginwindow"
	}
	args := []string{
		"--listen", target,
		"--watch-stdin",
		"--require-auth-stdin",
		"--session-mode", mode,
	}
	if loginUser := strings.TrimSpace(resolveDarwinConfiguredLoginUser("")); loginUser != "" {
		args = append(args, "--login-user", loginUser)
	}

	cmd := exec.Command(binPath, args...)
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
	if _, wErr := io.WriteString(stdinPipe, "AUTH "+authToken+"\n"); wErr != nil {
		_ = stdinPipe.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return nil, fmt.Errorf("传递串流密钥失败: %w", wErr)
	}

	doneCh := make(chan struct{})
	p := &managedStreamerProc{
		sessionID:    currentConsoleSessionID(),
		listenTarget: target,
		cmd:          cmd,
		stdin:        stdinPipe,
		authToken:    authToken,
		doneCh:       doneCh,
	}
	go func() {
		_ = cmd.Wait()
		if onExit != nil {
			onExit()
		}
		close(doneCh)
	}()
	log.Printf("[host] 🎬 已按需拉起 macOS 串流捕获端: %s --listen %s", binPath, target)
	return p, nil
}

func (p *managedStreamerProc) killFast() {
	p.kill()
}

func (p *managedStreamerProc) kill() {
	if p == nil {
		return
	}
	p.killOnce.Do(func() {
		if p.killFn != nil {
			p.killFn()
		} else {
			if p.stdin != nil {
				_ = p.stdin.Close()
			}
			if p.cmd != nil && p.cmd.Process != nil {
				_ = p.cmd.Process.Kill()
			}
		}
		if p.doneCh != nil {
			select {
			case <-p.doneCh:
			case <-time.After(1500 * time.Millisecond):
			}
		}
	})
}
