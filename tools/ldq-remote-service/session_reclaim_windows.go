//go:build windows

package tunnel

import (
	"fmt"
	"log"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modWinstaDLL           = windows.NewLazySystemDLL("winsta.dll")
	procWinStationConnectW = modWinstaDLL.NewProc("WinStationConnectW")
	procWTSConnectSessionW = modWtsapi32DLL.NewProc("WTSConnectSessionW")
)

type wtsSessionSnapshot struct {
	SessionID  uint32
	State      uint32
	WinStation string
	HasUserTok bool
}

type consoleReclaimOps struct {
	isServiceSessionZero func() bool
	consoleSessionID     func() uint32
	hasUserToken         func(sessionID uint32) bool
	listSessions         func() ([]wtsSessionSnapshot, error)
	connectSession       func(sourceSID, consoleSID uint32) error
	lockConsoleSession   func(targetSID uint32) error
	sleep                func(time.Duration)
}

func selectReclaimConsoleCandidate(sessions []wtsSessionSnapshot, consoleSID uint32) (uint32, string, bool) {
	var candidates []wtsSessionSnapshot
	for _, s := range sessions {
		if s.SessionID == 0 || s.SessionID == consoleSID || !s.HasUserTok {
			continue
		}
		switch s.State {
		case windows.WTSDisconnected, windows.WTSActive, windows.WTSConnected:
			candidates = append(candidates, s)
		}
	}
	if len(candidates) == 0 {
		return 0, "no_user_session", false
	}
	if len(candidates) > 1 {
		return 0, "multiple_user_sessions", false
	}
	return candidates[0].SessionID, candidates[0].WinStation, true
}

func sessionHasInteractiveUserToken(sessionID uint32) bool {
	if sessionID == 0 || sessionID == 0xFFFFFFFF {
		return false
	}
	var userTok windows.Token
	r1, _, _ := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&userTok)))
	if r1 == 0 || userTok == 0 {
		return false
	}
	_ = userTok.Close()
	return true
}

func enumerateWTSSessionSnapshots() ([]wtsSessionSnapshot, error) {
	var sessPtr *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &sessPtr, &count); err != nil {
		return nil, err
	}
	if sessPtr == nil || count == 0 {
		return nil, nil
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(sessPtr)))

	raw := unsafe.Slice(sessPtr, count)
	out := make([]wtsSessionSnapshot, 0, len(raw))
	for _, s := range raw {
		wsName := ""
		if s.WindowStationName != nil {
			wsName = strings.TrimSpace(windows.UTF16PtrToString(s.WindowStationName))
		}
		out = append(out, wtsSessionSnapshot{
			SessionID:  s.SessionID,
			State:      s.State,
			WinStation: wsName,
			HasUserTok: s.SessionID != 0 && sessionHasInteractiveUserToken(s.SessionID),
		})
	}
	return out, nil
}

func connectSessionToConsole(sourceSID, consoleSID uint32) error {
	enableRequiredServicePrivileges()
	emptyPwd, err := windows.UTF16PtrFromString("")
	if err != nil {
		return err
	}
	r1, _, err1 := procWTSConnectSessionW.Call(
		uintptr(sourceSID),
		uintptr(consoleSID),
		uintptr(unsafe.Pointer(emptyPwd)),
		1,
	)
	if uint32(r1) != 0 {
		return nil
	}

	r2, _, err2 := procWinStationConnectW.Call(
		0,
		uintptr(sourceSID),
		uintptr(consoleSID),
		uintptr(unsafe.Pointer(emptyPwd)),
		1,
	)
	if byte(r2) != 0 {
		return nil
	}
	return fmt.Errorf("WTSConnectSessionW(%d->%d) err=%v; WinStationConnectW(%d->%d) err=%v",
		sourceSID, consoleSID, err1, sourceSID, consoleSID, err2)
}

func lockConsoleSessionWithUserToken(targetSID uint32) error {
	binPath, err := findStreamerBinary()
	if err != nil {
		return err
	}
	var userTok windows.Token
	r1, _, callErr := procWTSQueryUserToken.Call(uintptr(targetSID), uintptr(unsafe.Pointer(&userTok)))
	if r1 == 0 || userTok == 0 {
		return fmt.Errorf("WTSQueryUserToken(session=%d): %v", targetSID, callErr)
	}
	defer userTok.Close()

	cmdPtr, err := windows.UTF16PtrFromString(fmt.Sprintf(`"%s" --lock-workstation`, binPath))
	if err != nil {
		return err
	}
	desktopPtr, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return err
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktopPtr
	si.Flags = windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(
		userTok,
		nil,
		cmdPtr,
		nil,
		nil,
		false,
		windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT,
		nil,
		nil,
		&si,
		&pi,
	); err != nil {
		return fmt.Errorf("CreateProcessAsUser(--lock-workstation): %w", err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)

	waitSt, err := windows.WaitForSingleObject(pi.Process, 3000)
	if waitSt != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(pi.Process, 1)
		if err != nil {
			return err
		}
		return fmt.Errorf("lock-workstation helper wait status=%d", waitSt)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(pi.Process, &code); err == nil && code != 0 {
		return fmt.Errorf("lock-workstation exited with code %d", code)
	}
	return nil
}

func defaultConsoleReclaimOps() consoleReclaimOps {
	return consoleReclaimOps{
		isServiceSessionZero: func() bool { return currentProcessSessionID() == 0 },
		consoleSessionID:     currentConsoleSessionID,
		hasUserToken:         sessionHasInteractiveUserToken,
		listSessions:         enumerateWTSSessionSnapshots,
		connectSession:       connectSessionToConsole,
		lockConsoleSession:   lockConsoleSessionWithUserToken,
		sleep:                time.Sleep,
	}
}

// reclaimConsoleSessionForStreamer reattaches an unambiguous disconnected/RDP user session
// onto the physical console BEFORE launching ldq-remote-streamer.exe so unlocking stays within
// that session instead of tearing down ParsecVDA mid-cross-session transition.
func reclaimConsoleSessionForStreamer() bool {
	return reclaimConsoleSessionForStreamerWithOps(defaultConsoleReclaimOps())
}

func reclaimConsoleSessionForStreamerWithOps(ops consoleReclaimOps) bool {
	if ops.isServiceSessionZero == nil || !ops.isServiceSessionZero() {
		return false
	}
	consoleSID := ops.consoleSessionID()
	if consoleSID != 0 && consoleSID != 0xFFFFFFFF && ops.hasUserToken(consoleSID) {
		return false
	}

	sessions, err := ops.listSessions()
	if err != nil {
		log.Printf("[streamer] ⚠️ 枚举 WTS 会话失败，跳过控制台会话归位: %v", err)
		return false
	}
	targetSID, info, ok := selectReclaimConsoleCandidate(sessions, consoleSID)
	if !ok {
		if info == "multiple_user_sessions" {
			log.Printf("[streamer] 检测到多个已登录用户会话，保留当前控制台会话 (consoleSID=%d)", consoleSID)
		}
		return false
	}

	log.Printf("[streamer] 🔄 检测到原 RDP/独立用户会话 Session %d 未挂载到物理控制台 (当前 Console Session %d 无用户令牌，station=%q)，先执行无缝接管至控制台再启动串流...",
		targetSID, consoleSID, info)
	if err := ops.connectSession(targetSID, consoleSID); err != nil {
		log.Printf("[streamer] ⚠️ 自动接管 Session %d 至控制台失败 (%v)，将按当前控制台会话继续启动", targetSID, err)
		return false
	}

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if ops.consoleSessionID() == targetSID {
			break
		}
		ops.sleep(50 * time.Millisecond)
	}

	// Ensure the reclaimed user session stays locked on its own Winlogon screen
	// until the DirectStream client unlocks (prevents bypassing Windows lock screen).
	if ops.lockConsoleSession != nil {
		if err := ops.lockConsoleSession(targetSID); err != nil && err != syscall.Errno(0) {
			log.Printf("[streamer] ⚠️ 已接管 Session %d 至控制台，但确保锁屏状态失败: %v", targetSID, err)
		}
	}
	ops.sleep(250 * time.Millisecond)
	log.Printf("[streamer] ✅ 已将用户会话 Session %d 安全接管至控制台，避免登录 unlock 后跨会话撕裂显示驱动", targetSID)
	return true
}
