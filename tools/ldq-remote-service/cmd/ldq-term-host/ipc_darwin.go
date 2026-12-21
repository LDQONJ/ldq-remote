//go:build darwin

package main

import (
	"fmt"
	"net"
	"os"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

func dialSessionSocketPath(sockPath string, timeout time.Duration) (net.Conn, error) {
	deadline := time.Now().Add(timeout)
	for {
		c, err := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
		if err == nil {
			return c, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func dialSessionSocket(sessionID string, timeout time.Duration) (net.Conn, error) {
	consoleUID := lookupDarwinConsoleUID()
	deadline := time.Now().Add(timeout)
	for {
		if path := termhostproto.FindSocketPathForSession(sessionID, consoleUID); path != "" {
			if c, err := net.DialTimeout("unix", path, 500*time.Millisecond); err == nil {
				return c, nil
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("未找到或无法连接会话 %s", sessionID)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func listenSessionSocket(sockDir, sessionID string, ownerUID, ownerGID int) (net.Listener, string, error) {
	dir := sockDir
	if dir == "" {
		dir = termhostproto.DefaultSocketDir()
	}
	dirOwnerUID, dirOwnerGID := os.Geteuid(), os.Getegid()
	dirMode := os.FileMode(0o700)
	if dir == termhostproto.SystemSocketDir {
		dirOwnerUID, dirOwnerGID = 0, 0
		// Allow local non-root users to traverse and connect to their own 0600 sockets.
		dirMode = 0o755
	}
	if err := termhostproto.EnsureSocketDir(dir, dirOwnerUID, dirOwnerGID, dirMode); err != nil {
		return nil, "", fmt.Errorf("prepare socket dir %s: %w", dir, err)
	}
	sockPath := termhostproto.SocketPathForSession(dir, sessionID)
	if len(sockPath) >= 103 {
		return nil, "", fmt.Errorf("socket path too long (%d bytes): %s", len(sockPath), sockPath)
	}
	if _, err := os.Lstat(sockPath); err == nil {
		// If an active daemon responds on this path, don't clobber it.
		if c, dErr := net.DialTimeout("unix", sockPath, 200*time.Millisecond); dErr == nil {
			_ = c.Close()
			return nil, "", fmt.Errorf("session socket already active: %s", sockPath)
		}
		_ = os.Remove(sockPath)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, "", fmt.Errorf("listen %s: %w", sockPath, err)
	}
	if os.Geteuid() == 0 && ownerUID >= 0 {
		_ = os.Chown(sockPath, ownerUID, ownerGID)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return nil, "", err
	}
	return ln, sockPath, nil
}
