//go:build !windows && !android

package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	unixPipeMaxMsgBytes  = 8 * 1024 * 1024
	unixPipeReqTimeout   = 35 * time.Second
	unixPipeDefaultDial  = 5 * time.Second
	unixSocketMaxPathLen = 95 // Leave margin under macOS 104-byte sockaddr_un.sun_path limit.
)

func isDarwinCanonicalPipeName(trimmed string) bool {
	return trimmed == "" ||
		trimmed == ControlPipeName ||
		trimmed == StatusPipeName ||
		trimmed == HostControlPipeName
}

func isDarwinSystemSocketActive(trimmedPipe string) bool {
	if runtime.GOOS != "darwin" || !isDarwinCanonicalPipeName(trimmedPipe) {
		return false
	}
	if os.Geteuid() == 0 {
		return true
	}
	if _, err := os.Stat(filepath.Join(DarwinSystemRunDir, "status.sock")); err == nil {
		return true
	}
	if _, err := os.Stat("/Library/LaunchDaemons/" + LaunchdAgentLabel + ".plist"); err == nil {
		return true
	}
	return false
}

func isLinuxSystemSocketActive(trimmedPipe string) bool {
	if runtime.GOOS != "linux" || !isDarwinCanonicalPipeName(trimmedPipe) {
		return false
	}
	if os.Geteuid() == 0 {
		return true
	}
	if _, err := os.Stat(filepath.Join(LinuxSystemRunDir, "status.sock")); err == nil {
		return true
	}
	if IsLinuxSystemServiceInstalled() {
		return true
	}
	return false
}

func resolveUnixControlSocketPath(pipeName string) string {
	trimmed := strings.TrimSpace(pipeName)
	if strings.HasPrefix(trimmed, "/") {
		return filepath.Clean(trimmed)
	}

	var sockName string
	switch trimmed {
	case "", ControlPipeName:
		sockName = "ctl.sock"
	case StatusPipeName:
		sockName = "status.sock"
	case HostControlPipeName:
		sockName = "host-ctl.sock"
	default:
		safe := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
				return r
			default:
				return '-'
			}
		}, trimmed)
		safe = strings.Trim(safe, "-")
		if safe == "" {
			safe = "ctl"
		}
		if len(safe) > 20 {
			sum := sha256.Sum256([]byte(trimmed))
			sockName = "p-" + hex.EncodeToString(sum[:8]) + ".sock"
		} else {
			sockName = safe + ".sock"
		}
	}

	if isDarwinSystemSocketActive(trimmed) {
		return filepath.Join(DarwinSystemRunDir, sockName)
	}
	if isLinuxSystemSocketActive(trimmed) {
		return filepath.Join(LinuxSystemRunDir, sockName)
	}

	cand := filepath.Join(DefaultStateDir(), "run", sockName)
	if len(cand) <= unixSocketMaxPathLen {
		return cand
	}
	tmpCand := filepath.Join(os.TempDir(), fmt.Sprintf("ldq-%d", os.Getuid()), sockName)
	if len(tmpCand) <= unixSocketMaxPathLen {
		return tmpCand
	}
	return filepath.Join("/tmp", fmt.Sprintf("ldq-%d", os.Getuid()), sockName)
}

func StartControlPipeServer(ctx context.Context, pipeName string, handler ControlPipeHandler) (func(), error) {
	return startUnixControlPipeServer(ctx, pipeName, false, handler)
}

func StartAdminControlPipeServer(ctx context.Context, pipeName string, handler ControlPipeHandler) (func(), error) {
	return startUnixControlPipeServer(ctx, pipeName, false, handler)
}

func StartStatusPipeServer(ctx context.Context, pipeName string, handler ControlPipeHandler) (func(), error) {
	if pipeName == "" {
		pipeName = StatusPipeName
	}
	return startUnixControlPipeServer(ctx, pipeName, true, handler)
}

func StartControlPipeServerWithSDDL(ctx context.Context, pipeName, _ string, handler ControlPipeHandler) (func(), error) {
	return startUnixControlPipeServer(ctx, pipeName, false, handler)
}

func startUnixControlPipeServer(ctx context.Context, pipeName string, readOnlyStatus bool, handler ControlPipeHandler) (func(), error) {
	if handler == nil {
		return nil, errors.New("nil control pipe handler")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	trimmed := strings.TrimSpace(pipeName)
	isDarwinSysSock := isDarwinSystemSocketActive(trimmed)
	isLinuxSysSock := isLinuxSystemSocketActive(trimmed)
	isSysDaemonSock := isDarwinSysSock || isLinuxSysSock
	sockPath := resolveUnixControlSocketPath(pipeName)
	sockDir := filepath.Dir(sockPath)
	dirPerm := os.FileMode(0o700)
	if isSysDaemonSock {
		dirPerm = 0o755
	}
	if err := os.MkdirAll(sockDir, dirPerm); err != nil {
		return nil, fmt.Errorf("创建 Unix Socket 目录失败: %w", err)
	}
	_ = os.Chmod(sockDir, dirPerm)

	// Check if another active daemon owns sockPath before removing a stale socket file.
	if _, statErr := os.Lstat(sockPath); statErr == nil {
		if probeConn, dialErr := net.DialTimeout("unix", sockPath, 150*time.Millisecond); dialErr == nil {
			_ = probeConn.Close()
			return nil, fmt.Errorf("本地控制通道已在使用中: %s", sockPath)
		}
		if rmErr := os.Remove(sockPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return nil, fmt.Errorf("清理旧 Unix Socket 失败: %w", rmErr)
		}
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("监听 Unix Socket 失败 (%s): %w", sockPath, err)
	}
	if isDarwinSysSock && os.Geteuid() == 0 {
		if readOnlyStatus {
			_ = os.Chmod(sockPath, 0o666)
		} else {
			_ = os.Chown(sockPath, 0, macAdminGroupID)
			_ = os.Chmod(sockPath, 0o660)
		}
	} else if isLinuxSysSock && os.Geteuid() == 0 {
		if readOnlyStatus {
			_ = os.Chmod(sockPath, 0o666)
		} else if gid, ok := linuxAdminGroupID(); ok {
			_ = os.Chown(sockPath, 0, gid)
			_ = os.Chmod(sockPath, 0o660)
		} else {
			_ = os.Chmod(sockPath, 0o600)
		}
	} else {
		_ = os.Chmod(sockPath, 0o600)
	}

	srvCtx, cancel := context.WithCancel(ctx)
	var stopOnce sync.Once
	var wg sync.WaitGroup

	stopFn := func() {
		stopOnce.Do(func() {
			cancel()
			_ = ln.Close()
			_ = os.Remove(sockPath)
			wg.Wait()
		})
	}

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
			conn, aErr := ln.Accept()
			if aErr != nil {
				if srvCtx.Err() != nil || errors.Is(aErr, net.ErrClosed) {
					return
				}
				time.Sleep(30 * time.Millisecond)
				continue
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				handleUnixControlPipeConn(srvCtx, c, handler)
			}(conn)
		}
	}()

	return stopFn, nil
}

func handleUnixControlPipeConn(ctx context.Context, c net.Conn, handler ControlPipeHandler) {
	defer c.Close()

	reqCtx, cancel := context.WithTimeout(ctx, unixPipeReqTimeout)
	defer cancel()
	if dl, ok := reqCtx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}

	line, err := readUnixPipeLine(c)
	if err != nil {
		return
	}
	var req PipeRequest
	var resp PipeResponse
	if uErr := json.Unmarshal(line, &req); uErr != nil {
		resp = PipeResponse{OK: false, Error: "非法请求格式: " + uErr.Error()}
	} else {
		resp = handler.HandleControlPipeRequest(req)
	}

	rawResp, err := encodePipeMessage(resp)
	if err != nil {
		rawResp, _ = encodePipeMessage(PipeResponse{OK: false, Error: err.Error()})
	}
	_, _ = c.Write(rawResp)
}

func readUnixPipeLine(r io.Reader) ([]byte, error) {
	br := bufio.NewReader(io.LimitReader(r, unixPipeMaxMsgBytes))
	line, err := br.ReadBytes('\n')
	trimmed := bytes.TrimSpace(line)
	if err == io.EOF && len(trimmed) > 0 {
		return trimmed, nil
	}
	if err != nil {
		return nil, err
	}
	if len(trimmed) == 0 {
		return nil, io.EOF
	}
	return trimmed, nil
}

func CallControlPipe(ctx context.Context, pipeName string, req PipeRequest) (PipeResponse, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), unixPipeDefaultDial)
		defer cancel()
	}

	sockPath := resolveUnixControlSocketPath(pipeName)
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return PipeResponse{}, err
	}
	defer conn.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(unixPipeDefaultDial))
	}

	rawReq, err := encodePipeMessage(req)
	if err != nil {
		return PipeResponse{}, err
	}
	if _, wErr := conn.Write(rawReq); wErr != nil {
		return PipeResponse{}, wErr
	}

	line, rErr := readUnixPipeLine(conn)
	if rErr != nil {
		return PipeResponse{}, rErr
	}
	var resp PipeResponse
	if uErr := json.Unmarshal(line, &resp); uErr != nil {
		return PipeResponse{}, fmt.Errorf("解析服务控制通道响应失败: %w", uErr)
	}
	return resp, nil
}
