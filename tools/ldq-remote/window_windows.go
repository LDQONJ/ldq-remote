//go:build windows

package main

import (
	"os"
	stdruntime "runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wailsWindowClassName = "wailsWindow"
	wincFormClassName    = "winc_Form"

	swShow          = 5
	swRestore       = 9
	swShowMaximized = 3
	smRemoteSession = 0x1000
	asfwAny  uint32 = 0xFFFFFFFF

	hwndNoTopMost         = ^uintptr(1) // -2
	swpNoSize             = 0x0001
	swpNoMove             = 0x0002
	wpfRestoreToMaximized = 0x0002
	monitorDefaultNearest = 2
)

var (
	user32WinDLL                 = windows.NewLazySystemDLL("user32.dll")
	kernel32WinDLL               = windows.NewLazySystemDLL("kernel32.dll")
	procFindWindowW              = user32WinDLL.NewProc("FindWindowW")
	procEnumWindows              = user32WinDLL.NewProc("EnumWindows")
	procGetWindowThreadProcessId = user32WinDLL.NewProc("GetWindowThreadProcessId")
	procAllowSetForegroundWindow = user32WinDLL.NewProc("AllowSetForegroundWindow")
	procGetForegroundWindow      = user32WinDLL.NewProc("GetForegroundWindow")
	procSetForegroundWindowWin   = user32WinDLL.NewProc("SetForegroundWindow")
	procBringWindowToTop         = user32WinDLL.NewProc("BringWindowToTop")
	procSetFocusWin              = user32WinDLL.NewProc("SetFocus")
	procShowWindowWin            = user32WinDLL.NewProc("ShowWindow")
	procSetWindowPosWin          = user32WinDLL.NewProc("SetWindowPos")
	procIsWindowWin              = user32WinDLL.NewProc("IsWindow")
	procIsWindowVisibleWin       = user32WinDLL.NewProc("IsWindowVisible")
	procIsIconicWin              = user32WinDLL.NewProc("IsIconic")
	procIsZoomedWin              = user32WinDLL.NewProc("IsZoomed")
	procGetWindowPlacementWin    = user32WinDLL.NewProc("GetWindowPlacement")
	procGetWindowRectWin         = user32WinDLL.NewProc("GetWindowRect")
	procMonitorFromRectWin       = user32WinDLL.NewProc("MonitorFromRect")
	procGetMonitorInfoWWin       = user32WinDLL.NewProc("GetMonitorInfoW")
	procGetClassNameW            = user32WinDLL.NewProc("GetClassNameW")
	procGetWindowTextW           = user32WinDLL.NewProc("GetWindowTextW")
	procAttachThreadInput        = user32WinDLL.NewProc("AttachThreadInput")
	procGetCurrentThreadID       = kernel32WinDLL.NewProc("GetCurrentThreadId")
)

type winPoint struct {
	X int32
	Y int32
}

type windowPlacement struct {
	Length           uint32
	Flags            uint32
	ShowCmd          uint32
	PtMinPosition    winPoint
	PtMaxPosition    winPoint
	RcNormalPosition winRect
}

type windowEnumState struct {
	targetPID   uint32
	targetClass string
	targetTitle string
	found       windows.Handle
}

var (
	windowEnumMu    sync.Mutex
	activeWinEnum   windowEnumState
	windowEnumCB    = syscall.NewCallback(enumWindowsMatchProc)
)

func enumWindowsMatchProc(hwnd, _ uintptr) uintptr {
	h := windows.Handle(hwnd)
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	if pid != activeWinEnum.targetPID {
		return 1
	}
	cls := getWindowClassName(h)
	title := getWindowTitleText(h)
	if isExpectedMainWindow(pid, activeWinEnum.targetPID, cls, title, activeWinEnum.targetClass, activeWinEnum.targetTitle) {
		activeWinEnum.found = h
		return 0
	}
	return 1
}

func wailsSingleInstanceClassAndWindow(uniqueID string) (className, windowName string) {
	id := "wails-app-" + uniqueID
	return id + "-sic", id + "-siw"
}

func bringOwnMainWindowToForegroundIfVisible(title string, isLight bool) bool {
	hwnd := findOwnMainWindow(title)
	if hwnd != 0 && isWindowVisible(hwnd) && !isWindowIconic(hwnd) {
		applyMainWindowDWMTheme(hwnd, isLight)
		bringWindowToForeground(hwnd)
		return true
	}
	return false
}

func isExpectedMainWindow(pid, targetPID uint32, cls, title, targetClass, targetTitle string) bool {
	if pid == 0 || pid != targetPID {
		return false
	}
	if targetClass != "" && !strings.EqualFold(strings.TrimSpace(cls), targetClass) {
		return false
	}
	if targetTitle != "" && strings.TrimSpace(title) != targetTitle {
		return false
	}
	return true
}

func getWindowClassName(hwnd windows.Handle) string {
	var buf [128]uint16
	n, _, _ := procGetClassNameW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func getWindowTitleText(hwnd windows.Handle) string {
	var buf [256]uint16
	n, _, _ := procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func findWindowByClassAndTitle(className, windowName string) windows.Handle {
	var clsPtr, winPtr *uint16
	if className != "" {
		clsPtr, _ = windows.UTF16PtrFromString(className)
	}
	if windowName != "" {
		winPtr, _ = windows.UTF16PtrFromString(windowName)
	}
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(clsPtr)), uintptr(unsafe.Pointer(winPtr)))
	stdruntime.KeepAlive(clsPtr)
	stdruntime.KeepAlive(winPtr)
	return windows.Handle(h)
}

func findOwnMainWindow(title string) windows.Handle {
	pid := uint32(os.Getpid())
	if hw := findWindowByProcessAndClassTitle(pid, wailsWindowClassName, title); hw != 0 {
		return hw
	}
	return findWindowByProcessAndClassTitle(pid, wincFormClassName, title)
}

func findWindowByProcessAndClassTitle(targetPID uint32, targetClass, targetTitle string) windows.Handle {
	if targetPID == 0 {
		return 0
	}
	windowEnumMu.Lock()
	defer windowEnumMu.Unlock()
	activeWinEnum = windowEnumState{
		targetPID:   targetPID,
		targetClass: targetClass,
		targetTitle: targetTitle,
	}
	_, _, _ = procEnumWindows.Call(windowEnumCB, 0)
	found := activeWinEnum.found
	activeWinEnum = windowEnumState{}
	return found
}

// allowExistingInstanceForeground transfers foreground activation permission from a
// newly launched second instance to the already-running single-instance process before
// Wails' SetupSingleInstance triggers WM_COPYDATA and exits.
func allowExistingInstanceForeground(uniqueID string) bool {
	cls, win := wailsSingleInstanceClassAndWindow(uniqueID)
	ipcHwnd := findWindowByClassAndTitle(cls, win)
	if ipcHwnd == 0 {
		return false
	}
	var targetPID uint32
	_, _, _ = procGetWindowThreadProcessId.Call(uintptr(ipcHwnd), uintptr(unsafe.Pointer(&targetPID)))
	if targetPID == 0 {
		targetPID = asfwAny
	}
	r, _, _ := procAllowSetForegroundWindow.Call(uintptr(targetPID))
	return r != 0
}

func allowProcessForeground(pid int) {
	if pid <= 0 {
		_, _, _ = procAllowSetForegroundWindow.Call(uintptr(asfwAny))
		return
	}
	_, _, _ = procAllowSetForegroundWindow.Call(uintptr(uint32(pid)))
}

func isWindowHandleValid(hwnd windows.Handle) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindowWin.Call(uintptr(hwnd))
	return r != 0
}

func isWindowVisible(hwnd windows.Handle) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindowVisibleWin.Call(uintptr(hwnd))
	return r != 0
}

func isWindowIconic(hwnd windows.Handle) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsIconicWin.Call(uintptr(hwnd))
	return r != 0
}

func getForegroundWindow() windows.Handle {
	r, _, _ := procGetForegroundWindow.Call()
	return windows.Handle(r)
}

func getWindowThreadID(hwnd windows.Handle) uint32 {
	if hwnd == 0 {
		return 0
	}
	tid, _, _ := procGetWindowThreadProcessId.Call(uintptr(hwnd), 0)
	return uint32(tid)
}

func getCurrentThreadID() uint32 {
	tid, _, _ := procGetCurrentThreadID.Call()
	return uint32(tid)
}

func attachThreadInput(idAttach, idAttachTo uint32, attach bool) bool {
	if idAttach == 0 || idAttachTo == 0 || idAttach == idAttachTo {
		return false
	}
	flag := uintptr(0)
	if attach {
		flag = 1
	}
	r, _, _ := procAttachThreadInput.Call(uintptr(idAttach), uintptr(idAttachTo), flag)
	return r != 0
}

// bringWindowToForeground restores and activates hwnd cleanly without toggling
// HWND_TOPMOST/HWND_NOTOPMOST, which otherwise flashes the window to front and
// drops it behind the active foreground window when foreground lock is absent.
func bringWindowToForeground(hwnd windows.Handle) bool {
	if !isWindowHandleValid(hwnd) {
		return false
	}
	if isWindowIconic(hwnd) {
		_, _, _ = procShowWindowWin.Call(uintptr(hwnd), swRestore)
	} else if !isWindowVisible(hwnd) {
		_, _, _ = procShowWindowWin.Call(uintptr(hwnd), swShow)
	}

	if getForegroundWindow() == hwnd {
		return true
	}

	stdruntime.LockOSThread()
	defer stdruntime.UnlockOSThread()

	curTid := getCurrentThreadID()
	wndTid := getWindowThreadID(hwnd)
	fgHwnd := getForegroundWindow()
	fgTid := getWindowThreadID(fgHwnd)

	attachedCurToFG := attachThreadInput(curTid, fgTid, true)
	if attachedCurToFG {
		defer attachThreadInput(curTid, fgTid, false)
	}
	attachedWndToFG := false
	if wndTid != curTid {
		attachedWndToFG = attachThreadInput(wndTid, fgTid, true)
		if attachedWndToFG {
			defer attachThreadInput(wndTid, fgTid, false)
		}
	}
	attachedCurToWnd := attachThreadInput(curTid, wndTid, true)
	if attachedCurToWnd {
		defer attachThreadInput(curTid, wndTid, false)
	}

	_, _, _ = procBringWindowToTop.Call(uintptr(hwnd))
	_, _, _ = procSetForegroundWindowWin.Call(uintptr(hwnd))
	_, _, _ = procSetFocusWin.Call(uintptr(hwnd))
	if getForegroundWindow() == hwnd {
		return true
	}

	// Fallback when another process (e.g. Explorer during OLE DoDragDrop) holds foreground lock:
	// momentarily pulse HWND_TOPMOST -> HWND_NOTOPMOST so the window rises above Explorer.
	_, _, _ = procSetWindowPosWin.Call(
		uintptr(hwnd), hwndTopmost, 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoActivate|swpShowWindow,
	)
	_, _, _ = procSetWindowPosWin.Call(
		uintptr(hwnd), hwndNoTopMost, 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoActivate|swpShowWindow,
	)
	_, _, _ = procBringWindowToTop.Call(uintptr(hwnd))
	return getForegroundWindow() == hwnd
}

func isDesktopRemoteSession() bool {
	r, _, _ := procGetSystemMetrics.Call(uintptr(smRemoteSession))
	return r != 0
}

func mulDivInt(n, num, den int) int {
	if den == 0 {
		return n
	}
	v := int64(n) * int64(num)
	if v >= 0 {
		return int((v + int64(den)/2) / int64(den))
	}
	return int((v - int64(den)/2) / int64(den))
}

func getWindowDPIOr96(hwnd windows.Handle) int {
	if hwnd != 0 && procGetDpiForWnd.Find() == nil {
		if dpi, _, _ := procGetDpiForWnd.Call(uintptr(hwnd)); dpi > 0 {
			return int(dpi)
		}
	}
	return 96
}

func getMonitorDPIOrFallback(mon windows.Handle, fallback int) int {
	if fallback <= 0 {
		fallback = 96
	}
	if mon != 0 && procGetDpiForMonitorPriv.Find() == nil {
		var dx, dy uint32
		if hr, _, _ := procGetDpiForMonitorPriv.Call(
			uintptr(mon), uintptr(mdtEffectiveDpi),
			uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy)),
		); hr == 0 && dx > 0 {
			return int(dx)
		}
	}
	return fallback
}

func resolvePlacementScreenOrigin(wp windowPlacement) (int, int, int) {
	mon, _, _ := procMonitorFromRectWin.Call(uintptr(unsafe.Pointer(&wp.RcNormalPosition)), monitorDefaultNearest)
	offX, offY := 0, 0
	if mon != 0 {
		var mi monitorInfo
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procGetMonitorInfoWWin.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			offX = int(mi.RcWork.Left - mi.RcMonitor.Left)
			offY = int(mi.RcWork.Top - mi.RcMonitor.Top)
		}
	}
	return int(wp.RcNormalPosition.Left) + offX, int(wp.RcNormalPosition.Top) + offY, getMonitorDPIOrFallback(windows.Handle(mon), 96)
}

func applyOwnMainWindowGeometry(title string, saved windowGeometry, hasSaved bool, _ bool) bool {
	hwnd := findOwnMainWindow(title)
	if hwnd == 0 {
		return false
	}
	if !hasSaved {
		return true
	}
	dpi := getWindowDPIOr96(hwnd)
	winW := mulDivInt(saved.Width, dpi, 96)
	winH := mulDivInt(saved.Height, dpi, 96)
	minWinW := mulDivInt(minMainWindowWidth, dpi, 96)
	minWinH := mulDivInt(minMainWindowHeight, dpi, 96)
	if !saved.HasPos {
		return true
	}

	probe := winRect{
		Left:   int32(saved.X),
		Top:    int32(saved.Y),
		Right:  int32(saved.X + winW),
		Bottom: int32(saved.Y + winH),
	}
	mon, _, _ := procMonitorFromRectWin.Call(uintptr(unsafe.Pointer(&probe)), monitorDefaultNearest)
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	if mon == 0 {
		return true
	}
	if ok, _, _ := procGetMonitorInfoWWin.Call(mon, uintptr(unsafe.Pointer(&mi))); ok == 0 {
		return true
	}
	monDPI := getMonitorDPIOrFallback(windows.Handle(mon), dpi)
	winW = mulDivInt(saved.Width, monDPI, 96)
	winH = mulDivInt(saved.Height, monDPI, 96)
	minWinW = mulDivInt(minMainWindowWidth, monDPI, 96)
	minWinH = mulDivInt(minMainWindowHeight, monDPI, 96)
	workW := int(mi.RcWork.Right - mi.RcWork.Left)
	workH := int(mi.RcWork.Bottom - mi.RcWork.Top)
	maxW := workW
	if maxW < minWinW {
		maxW = minWinW
	}
	maxH := workH
	if maxH < minWinH {
		maxH = minWinH
	}
	winW = clampInt(winW, minWinW, maxW)
	winH = clampInt(winH, minWinH, maxH)
	targetX, targetY := clampWindowPosToRect(
		saved.X, saved.Y, winW, winH,
		int(mi.RcWork.Left), int(mi.RcWork.Top),
		int(mi.RcWork.Right), int(mi.RcWork.Bottom),
	)
	_, _, _ = procSetWindowPosWin.Call(
		uintptr(hwnd), 0,
		uintptr(int32(targetX)), uintptr(int32(targetY)),
		uintptr(int32(winW)), uintptr(int32(winH)),
		swpNoZOrder|swpNoActivate,
	)
	return true
}

func captureOwnMainWindowGeometry(title string) (windowGeometry, bool) {
	hwnd := findOwnMainWindow(title)
	if hwnd == 0 || !isWindowVisible(hwnd) {
		return windowGeometry{}, false
	}
	var wp windowPlacement
	wp.Length = uint32(unsafe.Sizeof(wp))
	if ok, _, _ := procGetWindowPlacementWin.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&wp))); ok == 0 {
		return windowGeometry{}, false
	}
	zoomedR, _, _ := procIsZoomedWin.Call(uintptr(hwnd))
	maximized := zoomedR != 0 || wp.ShowCmd == swShowMaximized || (wp.Flags&wpfRestoreToMaximized) != 0

	var pxW, pxH, posX, posY, dpi int
	hasPos := false
	if !maximized && !isWindowIconic(hwnd) {
		var wr winRect
		if ok, _, _ := procGetWindowRectWin.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&wr))); ok != 0 {
			pxW = int(wr.Right - wr.Left)
			pxH = int(wr.Bottom - wr.Top)
			posX = int(wr.Left)
			posY = int(wr.Top)
			dpi = getWindowDPIOr96(hwnd)
			hasPos = pxW > 0 && pxH > 0
		}
	}
	if pxW <= 0 || pxH <= 0 {
		pxW = int(wp.RcNormalPosition.Right - wp.RcNormalPosition.Left)
		pxH = int(wp.RcNormalPosition.Bottom - wp.RcNormalPosition.Top)
		if pxW > 0 && pxH > 0 {
			posX, posY, dpi = resolvePlacementScreenOrigin(wp)
			hasPos = true
		}
	}
	if pxW <= 0 || pxH <= 0 {
		return windowGeometry{}, false
	}
	if dpi <= 0 {
		dpi = getWindowDPIOr96(hwnd)
	}
	g := windowGeometry{
		Width:     mulDivInt(pxW, 96, dpi),
		Height:    mulDivInt(pxH, 96, dpi),
		Maximized: maximized,
		HasPos:    hasPos,
		X:         posX,
		Y:         posY,
	}
	return normalizeWindowGeometry(g)
}
