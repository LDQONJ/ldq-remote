//go:build !windows && !darwin && (!linux || android)

package tunnel

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type managedStreamerProc struct {
	sessionID    uint32
	listenTarget string
	cmd          *exec.Cmd
	stdin     io.WriteCloser
	authToken string
	doneCh    chan struct{}
	killOnce  sync.Once
}

func currentConsoleSessionID() uint32 { return 0 }

func startStreamerProcessForHost(binPath, target string, onExit func()) (*managedStreamerProc, error) {
	var rnd [32]byte
	_, _ = rand.Read(rnd[:])
	authToken := hex.EncodeToString(rnd[:])

	cmd := exec.Command(binPath, "--listen", target, "--watch-stdin", "--require-auth-stdin")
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
	log.Printf("[host] 🎬 已按需拉起串流捕获端: %s --listen %s", binPath, target)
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
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Signal(syscall.SIGTERM)
			if p.doneCh != nil {
				select {
				case <-p.doneCh:
					return
				case <-time.After(400 * time.Millisecond):
				}
			}
			_ = p.cmd.Process.Kill()
		}
		if p.doneCh != nil {
			select {
			case <-p.doneCh:
			case <-time.After(400 * time.Millisecond):
			}
		}
	})
}
