//go:build linux

package winupdate

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	VddKeeperExeName         = "ldq-vdd-keeper"
	VddKeeperProtocolVersion = 1
)

// VddKeeperSocketPath returns the per-user Unix domain socket path for ldq-vdd-keeper.
func VddKeeperSocketPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		return filepath.Join(xdg, "ldq-remote", "ldq-vdd-keeper.sock")
	}
	uid := os.Getuid()
	if uid > 0 {
		return filepath.Join("/run/user", strconv.Itoa(uid), "ldq-remote", "ldq-vdd-keeper.sock")
	}
	return filepath.Join("/tmp", fmt.Sprintf("ldq-remote-%d", uid), "ldq-vdd-keeper.sock")
}

// IsVddKeeperPipeListening reports whether the per-user keeper Unix socket is currently reachable.
func IsVddKeeperPipeListening(_ uint32) bool {
	reply, err := SendVddKeeperCommand(0, "PING", 150*time.Millisecond)
	return err == nil && strings.HasPrefix(reply, "OK ")
}

// SendVddKeeperCommand sends a single line command to the per-user keeper Unix socket and returns its reply line.
func SendVddKeeperCommand(_ uint32, cmd string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 300 * time.Millisecond
	}
	sockPath := VddKeeperSocketPath()
	conn, err := net.DialTimeout("unix", sockPath, timeout)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write([]byte(cmd + "\n")); err != nil {
		return "", err
	}
	line, err := bufio.NewReaderSize(conn, 1024).ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func parseKeeperKVBool(line, key string) bool {
	needle := key + "="
	for _, tok := range strings.Fields(line) {
		if strings.HasPrefix(tok, needle) {
			return tok[len(needle):] == "1"
		}
	}
	return false
}

// IsVddKeeperHoldingDisplay reports whether the per-user keeper currently holds an active virtual display.
func IsVddKeeperHoldingDisplay() bool {
	reply, err := SendVddKeeperCommand(0, "STATUS", 200*time.Millisecond)
	if err != nil || !strings.HasPrefix(reply, "OK ") {
		return false
	}
	return parseKeeperKVBool(reply, "active")
}

// HoldVddKeeperForUpdate requests the per-user keeper to keep any active virtual display
// alive for holdMs milliseconds across service/streamer restarts.
func HoldVddKeeperForUpdate(holdMs int) bool {
	if holdMs < 1000 {
		holdMs = 1000
	}
	if holdMs > 30000 {
		holdMs = 30000
	}
	reply, err := SendVddKeeperCommand(0, "HOLD ms="+strconv.Itoa(holdMs), 300*time.Millisecond)
	return err == nil && strings.HasPrefix(reply, "OK")
}

// ShutdownVddKeeper asks the per-user keeper (if running) to restore physical displays,
// unplug any virtual display, and exit cleanly.
func ShutdownVddKeeper() {
	_, _ = SendVddKeeperCommand(0, "SHUTDOWN", 500*time.Millisecond)
}
