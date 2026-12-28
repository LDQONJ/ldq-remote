//go:build !windows && !android

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

func DesktopCLIBridgeAddr() string {
	cand := filepath.Join(DefaultStateDir(), "run", "desktop-cli.sock")
	if len(cand) <= unixSocketMaxPathLen {
		return cand
	}
	tmpCand := filepath.Join(os.TempDir(), fmt.Sprintf("ldq-%d", os.Getuid()), "desktop-cli.sock")
	if len(tmpCand) <= unixSocketMaxPathLen {
		return tmpCand
	}
	return filepath.Join("/tmp", fmt.Sprintf("ldq-%d", os.Getuid()), "desktop-cli.sock")
}

func HeadlessCLIBridgeAddr() string {
	if runtime.GOOS == "linux" {
		if os.Geteuid() == 0 {
			return filepath.Join(LinuxSystemRunDir, "cli-bridge.sock")
		}
		sysSock := filepath.Join(LinuxSystemRunDir, "cli-bridge.sock")
		if _, err := os.Stat(sysSock); err == nil {
			return sysSock
		}
	}
	cand := filepath.Join(DefaultStateDir(), "run", "cli-bridge.sock")
	if len(cand) <= unixSocketMaxPathLen {
		return cand
	}
	return filepath.Join("/tmp", fmt.Sprintf("ldq-%d", os.Getuid()), "cli-bridge.sock")
}

func StartDesktopCLIBridgeServer(ctx context.Context, handler func(DesktopCLIBridgeRequest, io.ReadWriteCloser)) (func(), error) {
	return StartDesktopCLIBridgeServerAt(ctx, DesktopCLIBridgeAddr(), handler)
}

func StartDesktopCLIBridgeServerAt(ctx context.Context, sockPath string, handler func(DesktopCLIBridgeRequest, io.ReadWriteCloser)) (func(), error) {
	if handler == nil {
		return nil, errors.New("nil cli bridge handler")
	}
	if sockPath == "" {
		return nil, errors.New("empty cli bridge socket path")
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(sockPath, 0o600)

	srvCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-srvCtx.Done()
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				if srvCtx.Err() != nil {
					return
				}
				time.Sleep(100 * time.Millisecond)
				continue
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				var req DesktopCLIBridgeRequest
				if err := ReadDesktopCLIJSON(conn, &req); err != nil {
					return
				}
				handler(req, conn)
			}(c)
		}
	}()

	return func() {
		cancel()
		wg.Wait()
	}, nil
}

func DialDesktopCLIBridge(ctx context.Context) (io.ReadWriteCloser, error) {
	return DialDesktopCLIBridgeAt(ctx, DesktopCLIBridgeAddr())
}

func DialDesktopCLIBridgeAt(ctx context.Context, sockPath string) (io.ReadWriteCloser, error) {
	if sockPath == "" {
		return nil, errors.New("empty cli bridge socket path")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}
	var d net.Dialer
	return d.DialContext(ctx, "unix", sockPath)
}
