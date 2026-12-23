//go:build windows

package winupdate

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	VddKeeperExeName         = "ldq-vdd-keeper.exe"
	VddKeeperProtocolVersion = 1
)

var (
	modKernel32Keeper = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipe = modKernel32Keeper.NewProc("WaitNamedPipeW")
)

func waitNamedPipe(name *uint16, timeoutMs uint32) error {
	r1, _, e1 := procWaitNamedPipe.Call(uintptr(unsafe.Pointer(name)), uintptr(timeoutMs))
	if r1 != 0 {
		return nil
	}
	if e1 != nil && e1 != windows.ERROR_SUCCESS {
		return e1
	}
	return windows.ERROR_GEN_FAILURE
}

func VddKeeperPipePath(sessionID uint32) string {
	return fmt.Sprintf(`\\.\pipe\ldq-vdd-keeper-s%d`, sessionID)
}

func activeConsoleSessionID() uint32 {
	sid := windows.WTSGetActiveConsoleSessionId()
	if sid == 0xFFFFFFFF {
		return 0
	}
	return sid
}

// IsVddKeeperPipeListening reports whether the per-session keeper pipe is currently reachable.
func IsVddKeeperPipeListening(sessionID uint32) bool {
	if sessionID == 0 {
		return false
	}
	p, err := windows.UTF16PtrFromString(VddKeeperPipePath(sessionID))
	if err != nil {
		return false
	}
	err = waitNamedPipe(p, 50)
	return err == nil || err == windows.ERROR_SEM_TIMEOUT
}

// SendVddKeeperCommand sends a single line command to the session keeper named pipe and returns its reply line.
func SendVddKeeperCommand(sessionID uint32, cmd string, waitBusy time.Duration) (string, error) {
	if sessionID == 0 {
		return "", fmt.Errorf("invalid session id 0")
	}
	pipePath := VddKeeperPipePath(sessionID)
	pPtr, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(waitBusy)
	var h windows.Handle
	for {
		h, err = windows.CreateFile(
			pPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err == nil {
			break
		}
		if err != windows.ERROR_PIPE_BUSY || time.Now().After(deadline) {
			return "", err
		}
		_ = waitNamedPipe(pPtr, 100)
	}
	defer windows.CloseHandle(h)

	req := []byte(cmd + "\n")
	var written uint32
	if err := windows.WriteFile(h, req, &written, nil); err != nil {
		return "", err
	}

	var buf [512]byte
	var out []byte
	for len(out) < 512 {
		var n uint32
		err := windows.ReadFile(h, buf[:1], &n, nil)
		if err != nil || n == 0 {
			if len(out) > 0 {
				break
			}
			return "", err
		}
		if buf[0] == '\n' {
			break
		}
		if buf[0] != '\r' {
			out = append(out, buf[0])
		}
	}
	return string(out), nil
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

// IsVddKeeperHoldingDisplay reports whether the active console session keeper currently holds an active virtual display.
func IsVddKeeperHoldingDisplay() bool {
	sid := activeConsoleSessionID()
	if sid == 0 {
		return false
	}
	reply, err := SendVddKeeperCommand(sid, "STATUS", 200*time.Millisecond)
	if err != nil || !strings.HasPrefix(reply, "OK ") {
		return false
	}
	return parseKeeperKVBool(reply, "active")
}

// HoldVddKeeperForUpdate requests the active console session keeper to keep any active virtual display
// alive for holdMs milliseconds across service/streamer restarts.
func HoldVddKeeperForUpdate(holdMs int) bool {
	sid := activeConsoleSessionID()
	if sid == 0 {
		return false
	}
	if holdMs < 1000 {
		holdMs = 1000
	}
	if holdMs > 30000 {
		holdMs = 30000
	}
	reply, err := SendVddKeeperCommand(sid, "HOLD ms="+strconv.Itoa(holdMs), 300*time.Millisecond)
	if err != nil || !strings.HasPrefix(reply, "OK") {
		return false
	}
	return true
}

// ShutdownVddKeeper asks the active console session keeper (if running) to restore physical displays,
// unplug any virtual display, and exit cleanly.
func ShutdownVddKeeper() {
	sid := activeConsoleSessionID()
	if sid == 0 {
		return
	}
	_, _ = SendVddKeeperCommand(sid, "SHUTDOWN", 500*time.Millisecond)
}
