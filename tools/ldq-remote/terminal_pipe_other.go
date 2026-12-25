//go:build !windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

type termUIStreamConn struct {
	conn net.Conn
	wMu  sync.Mutex
}

func (c *termUIStreamConn) writeFrame(msgType byte, payload []byte) error {
	c.wMu.Lock()
	defer c.wMu.Unlock()
	return writeTermUIFrameLocked(c.conn, msgType, payload)
}

func (c *termUIStreamConn) writeJSON(msgType byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.writeFrame(msgType, raw)
}

func (c *termUIStreamConn) readFrame() (byte, []byte, error) {
	return readTermUIFrame(c.conn)
}

func (c *termUIStreamConn) Close() error {
	return c.conn.Close()
}

func FindTermViewerBinaryPath() string {
	platformDir := runtime.GOOS + "-" + runtime.GOARCH
	names := []string{
		filepath.Join("LDQ远程终端.app", "Contents", "MacOS", "ldq-term-viewer"),
		"ldq-term-viewer-" + platformDir,
		"ldq-term-viewer",
	}
	return findFirstBinaryCandidate(appendDistBinaryCandidates(make([]string, 0, 24), names))
}

func createTermUISocketListener() (string, net.Listener, error) {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", nil, err
	}
	// Keep path compact to stay well below macOS sockaddr_un.sun_path limit (104 bytes).
	baseDir := "/tmp"
	if st, err := os.Stat(baseDir); err != nil || !st.IsDir() {
		baseDir = os.TempDir()
	}
	sockPath := filepath.Join(baseDir, fmt.Sprintf("ldq-tu-%d-%s.sock", os.Getpid(), hex.EncodeToString(rnd[:])))
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return "", nil, err
	}
	_ = os.Chmod(sockPath, 0o600)
	return sockPath, ln, nil
}

func waitUnixSocketClient(ln net.Listener, timeout time.Duration) (net.Conn, error) {
	if ul, ok := ln.(*net.UnixListener); ok {
		_ = ul.SetDeadline(time.Now().Add(timeout))
	}
	conn, err := ln.Accept()
	if err != nil {
		return nil, fmt.Errorf("等待原生终端窗口连接失败: %w", err)
	}
	return conn, nil
}

func (b *desktopTerminalBridge) launchNativeTerminalWindow(profileID string, sess *tunnel.ClientSession) (*exec.Cmd, *nativeTermUIProc, error) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return nil, nil, errors.New("当前平台暂不支持原生远程终端窗口")
	}
	viewerExe := FindTermViewerBinaryPath()
	if viewerExe == "" {
		return nil, nil, errors.New("未找到原生终端程序 ldq-term-viewer，请重新安装最新版客户端")
	}
	sockPath, ln, err := createTermUISocketListener()
	if err != nil {
		return nil, nil, fmt.Errorf("创建终端本地套接字失败: %w", err)
	}

	effectiveTheme := "dark"
	if b.app.ResolveEffectiveIsLightTheme(b.app.GetUITheme()) {
		effectiveTheme = "light"
	}
	cmd := exec.Command(viewerExe,
		"--socket", sockPath,
		"--profile", profileID,
		"--theme", effectiveTheme,
	)
	if err := cmd.Start(); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return nil, nil, fmt.Errorf("启动原生终端窗口失败: %w", err)
	}

	native := &nativeTermUIProc{
		bridge:    b,
		profileID: profileID,
		pipeName:  sockPath,
		tabs:      make(map[uint32]*tunnel.RemoteTerminalClient),
		tabGen:    make(map[uint32]uint64),
	}

	go func() {
		defer native.closeAllTabs()
		defer func() {
			_ = ln.Close()
			_ = os.Remove(sockPath)
		}()
		conn, err := waitUnixSocketClient(ln, 12*time.Second)
		if err != nil {
			log.Printf("[term-pipe] unix connect failed: %v", err)
			return
		}
		sc := &termUIStreamConn{conn: conn}
		native.mu.Lock()
		if native.closed {
			native.mu.Unlock()
			_ = sc.Close()
			return
		}
		native.pipe = sc
		native.mu.Unlock()

		b.serveNativeTermUI(native, sc)
	}()

	_ = sess
	return cmd, native, nil
}
