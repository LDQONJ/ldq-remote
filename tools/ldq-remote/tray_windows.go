//go:build windows

package main

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmDestroy           = 0x0002
	wmTimer             = 0x0113
	wmCommand           = 0x0111
	wmNull             = 0x0000
	wmLButtonUp        = 0x0202
	wmLButtonDblClk    = 0x0203
	wmRButtonUp        = 0x0205
	wmContextMenu      = 0x007B
	wmAppTrayCallback  = 0x8000 + 42
	wmAppTrayQuit      = 0x8000 + 43
	wmAppTrayUpdate     = 0x8000 + 44
	wmAppTrayNotify     = 0x8000 + 45
	wmAppTrayVisibility = 0x8000 + 46
	nimAdd             = 0x00000000
	nimModify          = 0x00000001
	nimDelete          = 0x00000002
	nifMessage         = 0x00000001
	nifIcon            = 0x00000002
	nifTip             = 0x00000004
	nifInfo            = 0x00000010
	niifInfo           = 0x00000001
	niifUser           = 0x00000004
	niifLargeIcon      = 0x00000020
	ninBalloonUserClick = 0x0405
	mfString           = 0x00000000
	mfSeparator        = 0x00000800
	mfGrayed           = 0x00000001
	tpmRightButton     = 0x0002
	tpmBottomAlign     = 0x0020
	tpmReturnCmd       = 0x0100
	menuCmdOpen        = 1001
	menuCmdRestartHost = 1002
	menuCmdRestoreDisp = 1003
	menuCmdQuit         = 1004
	trayRetryTimerID       = 1
	trayRetryIntervalMs    = 800
	trayMaxAutoRetries     = 15
	trayDragPollTimerID    = 2
	trayDragPollIntervalMs = 80
	trayDragOpenDwell      = 220 * time.Millisecond
	vkLButton              = 0x01
	vkRButton              = 0x02
	smSwapButton           = 23
)

var (
	user32TrayDLL            = windows.NewLazySystemDLL("user32.dll")
	shell32TrayDLL           = windows.NewLazySystemDLL("shell32.dll")
	procRegisterClassExW     = user32TrayDLL.NewProc("RegisterClassExW")
	procCreateWindowExW      = user32TrayDLL.NewProc("CreateWindowExW")
	procDestroyWindow        = user32TrayDLL.NewProc("DestroyWindow")
	procDefWindowProcW       = user32TrayDLL.NewProc("DefWindowProcW")
	procGetMessageW          = user32TrayDLL.NewProc("GetMessageW")
	procTranslateMessage     = user32TrayDLL.NewProc("TranslateMessage")
	procDispatchMessageW     = user32TrayDLL.NewProc("DispatchMessageW")
	procPostMessageW         = user32TrayDLL.NewProc("PostMessageW")
	procPostQuitMessage      = user32TrayDLL.NewProc("PostQuitMessage")
	procSetForegroundWindow  = user32TrayDLL.NewProc("SetForegroundWindow")
	procGetCursorPos         = user32TrayDLL.NewProc("GetCursorPos")
	procCreatePopupMenu      = user32TrayDLL.NewProc("CreatePopupMenu")
	procDestroyMenu          = user32TrayDLL.NewProc("DestroyMenu")
	procAppendMenuW          = user32TrayDLL.NewProc("AppendMenuW")
	procSetMenuDefaultItem   = user32TrayDLL.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu       = user32TrayDLL.NewProc("TrackPopupMenu")
	procSetTimer             = user32TrayDLL.NewProc("SetTimer")
	procKillTimer              = user32TrayDLL.NewProc("KillTimer")
	procRegisterWindowMsgW     = user32TrayDLL.NewProc("RegisterWindowMessageW")
	procGetAsyncKeyState       = user32TrayDLL.NewProc("GetAsyncKeyState")
	procGetSystemMetricsTray   = user32TrayDLL.NewProc("GetSystemMetrics")
	procShellNotifyIconW       = shell32TrayDLL.NewProc("Shell_NotifyIconW")
	procShellNotifyIconGetRect = shell32TrayDLL.NewProc("Shell_NotifyIconGetRect")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type point struct {
	x int32
	y int32
}

type rectW struct {
	left   int32
	top    int32
	right  int32
	bottom int32
}

type notifyIconIdentifierW struct {
	cbSize   uint32
	hWnd     windows.Handle
	uID      uint32
	guidItem windows.GUID
}

// trayDragHoverTracker distinguishes dragging an external item onto the hidden tray icon
// from normal clicks/hovering directly inside the tray icon.
type trayDragHoverTracker struct {
	dragObservedOutside bool
	hoverStart          time.Time
	triggeredThisDrag   bool
}

func (tr *trayDragHoverTracker) Reset() {
	tr.dragObservedOutside = false
	tr.hoverStart = time.Time{}
	tr.triggeredThisDrag = false
}

func (tr *trayDragHoverTracker) Step(
	now time.Time,
	primaryDown bool,
	hasRect bool,
	cursorX, cursorY int32,
	rc rectW,
) bool {
	if !primaryDown {
		tr.Reset()
		return false
	}
	if tr.triggeredThisDrag {
		return false
	}
	inside := hasRect &&
		rc.right > rc.left &&
		rc.bottom > rc.top &&
		cursorX >= rc.left &&
		cursorX < rc.right &&
		cursorY >= rc.top &&
		cursorY < rc.bottom
	if !inside {
		tr.dragObservedOutside = true
		tr.hoverStart = time.Time{}
		return false
	}
	if !tr.dragObservedOutside {
		return false
	}
	if tr.hoverStart.IsZero() {
		tr.hoverStart = now
		return false
	}
	if now.Sub(tr.hoverStart) >= trayDragOpenDwell {
		tr.triggeredThisDrag = true
		tr.hoverStart = time.Time{}
		return true
	}
	return false
}

type winMsg struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             windows.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

type TrayController struct {
	mu                sync.RWMutex
	hwnd              windows.Handle
	iconOnline        windows.Handle
	iconStandby       windows.Handle
	iconBalloon       windows.Handle
	online            bool
	windowVisible     bool
	statusLabel       string
	tip               string
	stateSeq          uint64
	syncedSeq         uint64
	shellAdded        bool
	retryCount        int
	pendingNotifTitle string
	pendingNotifBody  string
	hasPendingNotif   bool
	exePath           string
	tbCache           taskbarButtonCache
	dragHover         trayDragHoverTracker
	callbacks         TrayCallbacks
	taskbarMsg        uint32
	doneCh            chan struct{}
	shellNotifyFn     func(action uint32, nid *notifyIconDataW) bool
	postUpdateFn      func(hwnd windows.Handle) bool
}

func StartTray(cb TrayCallbacks) (*TrayController, error) {
	tc := &TrayController{
		statusLabel:   "状态：检测中...",
		tip:           "LDQ远程",
		stateSeq:      1,
		windowVisible: true,
		exePath:       currentProcessExePath(),
		callbacks:     cb,
		doneCh:        make(chan struct{}),
	}

	readyCh := make(chan error, 1)
	go tc.runLoop(readyCh)
	if err := <-readyCh; err != nil {
		return nil, err
	}
	return tc, nil
}

func (t *TrayController) UpdateStatus(online bool, statusLabel, tooltip string) {
	t.mu.Lock()
	changed := t.online != online ||
		(statusLabel != "" && t.statusLabel != statusLabel) ||
		(tooltip != "" && t.tip != tooltip)
	needsSync := !t.shellAdded || t.syncedSeq != t.stateSeq
	if !changed && !needsSync {
		t.mu.Unlock()
		return
	}
	if changed {
		t.online = online
		if statusLabel != "" {
			t.statusLabel = statusLabel
		}
		if tooltip != "" {
			t.tip = tooltip
		}
		t.stateSeq++
	}
	hwnd := t.hwnd
	postFn := t.postUpdateFn
	t.mu.Unlock()

	if hwnd != 0 {
		if postFn != nil {
			postFn(hwnd)
		} else {
			_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppTrayUpdate, 0, 0)
		}
	}
}

func (t *TrayController) UpdateState(st TrayState) {
	if t == nil {
		return
	}
	t.SetWindowVisible(st.WindowVisible)
	t.UpdateStatus(st.Online, st.StatusLabel, st.Tooltip)
}

func (t *TrayController) SetWindowVisible(visible bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	changed := t.windowVisible != visible
	t.windowVisible = visible
	hwnd := t.hwnd
	t.mu.Unlock()

	if changed && hwnd != 0 && t.shellNotifyFn == nil {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppTrayVisibility, 0, 0)
	}
}

func (t *TrayController) ShowNotification(title, body string) {
	if t == nil {
		return
	}
	cleanTitle := strings.TrimSpace(title)
	cleanBody := strings.TrimSpace(body)
	if cleanTitle == "" && cleanBody == "" {
		return
	}
	if cleanTitle == "" {
		cleanTitle = "LDQ远程"
	}
	t.mu.Lock()
	t.pendingNotifTitle = cleanTitle
	t.pendingNotifBody = cleanBody
	t.hasPendingNotif = true
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppTrayNotify, 0, 0)
	}
}

func (t *TrayController) ClearNotification() {}

func platformHideToTray() {}

func platformShowMainWindow() {}

func platformInitWindowVisibility(_ bool) {}

func platformHasActiveTray() bool { return true }

func (t *TrayController) Close() {
	t.mu.RLock()
	hwnd := t.hwnd
	t.mu.RUnlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppTrayQuit, 0, 0)
		<-t.doneCh
	}
}

func (t *TrayController) runLoop(readyCh chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.doneCh)

	var hInst windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &hInst)

	t.iconOnline = createMinimalAppIcon(true)
	t.iconStandby = createMinimalAppIcon(false)
	t.iconBalloon = createLargeBalloonAppIcon()
	defer func() {
		destroyAppIcon(t.iconOnline)
		destroyAppIcon(t.iconStandby)
		destroyAppIcon(t.iconBalloon)
	}()

	msgName, _ := windows.UTF16PtrFromString("TaskbarCreated")
	tbMsg, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(msgName)))
	t.taskbarMsg = uint32(tbMsg)

	classNamePtr, _ := windows.UTF16PtrFromString(fmt.Sprintf("LdqRemoteTrayClass_%d", windows.GetCurrentThreadId()))
	titlePtr, _ := windows.UTF16PtrFromString("LDQ Remote Tray")

	wndProc := syscall.NewCallback(func(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
		return t.handleWindowMsg(hwnd, msg, wParam, lParam)
	})

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProc,
		hInstance:     hInst,
		lpszClassName: classNamePtr,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		readyCh <- fmt.Errorf("RegisterClassExW: %v", regErr)
		return
	}

	hwndRaw, _, winErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classNamePtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		0,
		0, 0, 0, 0,
		0, 0,
		uintptr(hInst),
		0,
	)
	if hwndRaw == 0 {
		readyCh <- fmt.Errorf("CreateWindowExW: %v", winErr)
		return
	}
	hwnd := windows.Handle(hwndRaw)
	t.mu.Lock()
	t.hwnd = hwnd
	t.mu.Unlock()

	t.applyNotifyIcon(nimAdd)
	t.applyBalloonNotification()
	readyCh <- nil

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	t.applyNotifyIcon(nimDelete)
	t.mu.Lock()
	t.hwnd = 0
	t.mu.Unlock()
}

func (t *TrayController) handleWindowMsg(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	if t.taskbarMsg != 0 && msg == t.taskbarMsg {
		t.mu.Lock()
		t.shellAdded = false
		t.retryCount = 0
		t.mu.Unlock()
		t.applyNotifyIcon(nimAdd)
		return 0
	}

	switch msg {
	case wmAppTrayUpdate:
		t.mu.Lock()
		t.retryCount = 0
		t.mu.Unlock()
		t.applyNotifyIcon(nimModify)
		return 0

	case wmTimer:
		if wParam == trayRetryTimerID {
			t.mu.RLock()
			synced := t.shellAdded && t.syncedSeq == t.stateSeq
			t.mu.RUnlock()
			if synced {
				_, _, _ = procKillTimer.Call(uintptr(hwnd), trayRetryTimerID)
			} else {
				t.applyNotifyIcon(nimModify)
			}
			return 0
		}
		if wParam == trayDragPollTimerID {
			t.handleTrayDragPollTimer(hwnd)
			return 0
		}

	case wmAppTrayVisibility:
		t.syncDragPollTimer(hwnd)
		return 0

	case wmAppTrayNotify:
		t.applyBalloonNotification()
		return 0

	case wmAppTrayQuit:
		_, _, _ = procKillTimer.Call(uintptr(hwnd), trayRetryTimerID)
		_, _, _ = procKillTimer.Call(uintptr(hwnd), trayDragPollTimerID)
		t.applyNotifyIcon(nimDelete)
		_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
		return 0

	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0

	case wmAppTrayCallback:
		ev := uint32(lParam & 0xFFFF)
		switch ev {
		case wmLButtonUp, wmLButtonDblClk, ninBalloonUserClick:
			if t.callbacks.OnOpen != nil {
				go t.callbacks.OnOpen()
			}
		case wmRButtonUp, wmContextMenu:
			t.showContextMenu(hwnd)
		}
		return 0

	case wmCommand:
		t.dispatchMenuCommand(uint32(wParam & 0xFFFF))
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return ret
}

func (t *TrayController) invokeShellNotify(action uint32, nid *notifyIconDataW) bool {
	if t.shellNotifyFn != nil {
		return t.shellNotifyFn(action, nid)
	}
	ret, _, _ := procShellNotifyIconW.Call(uintptr(action), uintptr(unsafe.Pointer(nid)))
	return ret != 0
}

func (t *TrayController) applyNotifyIcon(action uint32) {
	t.mu.RLock()
	hwnd := t.hwnd
	online := t.online
	tip := t.tip
	seq := t.stateSeq
	shellAdded := t.shellAdded
	icon := t.iconStandby
	if online && t.iconOnline != 0 {
		icon = t.iconOnline
	}
	t.mu.RUnlock()

	if hwnd == 0 {
		return
	}

	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmAppTrayCallback
	nid.hIcon = icon
	copyUTF16Fixed(nid.szTip[:], tip)

	if action == nimDelete {
		_ = t.invokeShellNotify(nimDelete, &nid)
		t.mu.Lock()
		t.shellAdded = false
		t.mu.Unlock()
		return
	}

	effectiveAction := action
	if effectiveAction == nimModify && !shellAdded {
		effectiveAction = nimAdd
	}
	ok := t.invokeShellNotify(effectiveAction, &nid)
	if !ok && effectiveAction == nimModify {
		// Explorer may have dropped the icon entry or missed registration; re-add cleanly.
		ok = t.invokeShellNotify(nimAdd, &nid)
	}

	t.mu.Lock()
	if ok {
		t.shellAdded = true
		if seq > t.syncedSeq {
			t.syncedSeq = seq
		}
		t.retryCount = 0
		needTimer := t.syncedSeq != t.stateSeq
		t.mu.Unlock()
		if !needTimer && t.shellNotifyFn == nil {
			_, _, _ = procKillTimer.Call(uintptr(hwnd), trayRetryTimerID)
		}
		if t.shellNotifyFn == nil {
			_, _, _ = procSetTimer.Call(uintptr(hwnd), trayDragPollTimerID, trayDragPollIntervalMs, 0)
		}
		return
	}
	t.retryCount++
	shouldArmTimer := t.retryCount <= trayMaxAutoRetries
	t.mu.Unlock()

	if shouldArmTimer && t.shellNotifyFn == nil {
		_, _, _ = procSetTimer.Call(uintptr(hwnd), trayRetryTimerID, trayRetryIntervalMs, 0)
	}
}

func (t *TrayController) applyBalloonNotification() {
	t.mu.Lock()
	if !t.hasPendingNotif || t.hwnd == 0 {
		t.mu.Unlock()
		return
	}
	title := t.pendingNotifTitle
	body := t.pendingNotifBody
	t.hasPendingNotif = false
	hwnd := t.hwnd
	online := t.online
	tip := t.tip
	seq := t.stateSeq
	shellAdded := t.shellAdded
	icon := t.iconStandby
	if online && t.iconOnline != 0 {
		icon = t.iconOnline
	}
	balloonIcon := t.iconBalloon
	if balloonIcon == 0 {
		balloonIcon = t.iconOnline
	}
	t.mu.Unlock()

	if !shellAdded {
		t.applyNotifyIcon(nimAdd)
	}

	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip | nifInfo
	nid.uCallbackMessage = wmAppTrayCallback
	nid.hIcon = icon
	copyUTF16Fixed(nid.szTip[:], tip)
	copyUTF16Fixed(nid.szInfoTitle[:], title)
	copyUTF16Fixed(nid.szInfo[:], body)
	if balloonIcon != 0 {
		nid.dwInfoFlags = niifUser | niifLargeIcon
		nid.hBalloonIcon = balloonIcon
	} else {
		nid.dwInfoFlags = niifInfo
	}
	if t.invokeShellNotify(nimModify, &nid) {
		t.mu.Lock()
		t.shellAdded = true
		if seq > t.syncedSeq {
			t.syncedSeq = seq
		}
		t.mu.Unlock()
	}
}

func (t *TrayController) showContextMenu(hwnd windows.Handle) {
	hMenuRaw, _, _ := procCreatePopupMenu.Call()
	if hMenuRaw == 0 {
		return
	}
	hMenu := windows.Handle(hMenuRaw)
	defer procDestroyMenu.Call(uintptr(hMenu))

	t.mu.RLock()
	statusText := t.statusLabel
	t.mu.RUnlock()

	appendTrayMenuItem(hMenu, mfString, menuCmdOpen, "打开 LDQ远程控制台")
	_, _, _ = procSetMenuDefaultItem.Call(uintptr(hMenu), uintptr(menuCmdOpen), 0)
	appendTrayMenuItem(hMenu, mfString|mfGrayed, 0, statusText)
	appendTrayMenuItem(hMenu, mfSeparator, 0, "")
	appendTrayMenuItem(hMenu, mfString, menuCmdRestartHost, "重启隧道子进程")
	appendTrayMenuItem(hMenu, mfString, menuCmdRestoreDisp, "恢复电脑物理显示器")
	appendTrayMenuItem(hMenu, mfSeparator, 0, "")
	appendTrayMenuItem(hMenu, mfString, menuCmdQuit, "退出界面（保留后台服务）")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))

	cmd, _, _ := procTrackPopupMenu.Call(
		uintptr(hMenu),
		tpmRightButton|tpmBottomAlign|tpmReturnCmd,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		uintptr(hwnd),
		0,
	)
	_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmNull, 0, 0)
	if cmd != 0 {
		t.dispatchMenuCommand(uint32(cmd))
	}
}

func (t *TrayController) syncDragPollTimer(hwnd windows.Handle) {
	if hwnd == 0 || t.shellNotifyFn != nil {
		return
	}
	t.mu.RLock()
	active := t.shellAdded
	t.mu.RUnlock()
	if active {
		_, _, _ = procSetTimer.Call(uintptr(hwnd), trayDragPollTimerID, trayDragPollIntervalMs, 0)
	} else {
		_, _, _ = procKillTimer.Call(uintptr(hwnd), trayDragPollTimerID)
	}
}

func primaryMouseButtonDown() bool {
	vk := uintptr(vkLButton)
	if swapped, _, _ := procGetSystemMetricsTray.Call(smSwapButton); swapped != 0 {
		vk = vkRButton
	}
	state, _, _ := procGetAsyncKeyState.Call(vk)
	return (uint16(state) & 0x8000) != 0
}

func queryTrayIconScreenRect(hwnd windows.Handle) (rectW, bool) {
	if hwnd == 0 {
		return rectW{}, false
	}
	var nii notifyIconIdentifierW
	nii.cbSize = uint32(unsafe.Sizeof(nii))
	nii.hWnd = hwnd
	nii.uID = 1
	var rc rectW
	hr, _, _ := procShellNotifyIconGetRect.Call(uintptr(unsafe.Pointer(&nii)), uintptr(unsafe.Pointer(&rc)))
	if int32(hr) != 0 {
		return rectW{}, false
	}
	return rc, rc.right > rc.left && rc.bottom > rc.top
}

func (t *TrayController) resolveCachedTaskbarButtonRect(tbHwnd windows.Handle, now time.Time) (rectW, bool) {
	t.mu.RLock()
	cached := t.tbCache
	exePath := t.exePath
	t.mu.RUnlock()

	if !cached.checkedAt.IsZero() && now.Sub(cached.checkedAt) < 400*time.Millisecond {
		return cached.rect, cached.hasRect
	}
	rc, ok := queryTaskbarButtonRect(tbHwnd, exePath)
	t.mu.Lock()
	t.tbCache = taskbarButtonCache{
		checkedAt: now,
		rect:      rc,
		hasRect:   ok,
	}
	t.mu.Unlock()
	return rc, ok
}

func (t *TrayController) handleTrayDragPollTimer(hwnd windows.Handle) {
	t.mu.RLock()
	shouldPoll := t.shellAdded
	hiddenToTray := !t.windowVisible
	t.mu.RUnlock()
	if !shouldPoll {
		_, _, _ = procKillTimer.Call(uintptr(hwnd), trayDragPollTimerID)
		return
	}

	now := time.Now()
	primaryDown := primaryMouseButtonDown()
	if !primaryDown {
		t.mu.Lock()
		t.dragHover.Reset()
		t.mu.Unlock()
		return
	}

	// Skip hover activation when the main window is already visible, unminimized, and foreground.
	if !hiddenToTray {
		mainHwnd := findOwnMainWindow(mainWindowTitle)
		if mainHwnd != 0 && isWindowVisible(mainHwnd) && !isWindowIconic(mainHwnd) && getForegroundWindow() == mainHwnd {
			t.mu.Lock()
			t.dragHover.Reset()
			t.mu.Unlock()
			return
		}
	}

	var pt point
	var targetRc rectW
	var hasTargetRect bool
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		if trayRc, okTray := queryTrayIconScreenRect(hwnd); okTray &&
			pt.x >= trayRc.left && pt.x < trayRc.right && pt.y >= trayRc.top && pt.y < trayRc.bottom {
			targetRc = trayRc
			hasTargetRect = true
		} else if tbHwnd, inTB := cursorOverWindowsTaskbar(pt); inTB {
			if btnRc, okBtn := t.resolveCachedTaskbarButtonRect(tbHwnd, now); okBtn {
				targetRc = btnRc
				hasTargetRect = true
			}
		}
	}

	t.mu.Lock()
	var openCB func()
	if t.shellAdded {
		if t.dragHover.Step(now, true, hasTargetRect, pt.x, pt.y, targetRc) {
			openCB = t.callbacks.OnOpen
		}
	}
	t.mu.Unlock()

	if openCB != nil {
		go openCB()
	}
}

func (t *TrayController) dispatchMenuCommand(id uint32) {
	switch id {
	case menuCmdOpen:
		if t.callbacks.OnOpen != nil {
			go t.callbacks.OnOpen()
		}
	case menuCmdRestartHost:
		if t.callbacks.OnRestartHost != nil {
			go t.callbacks.OnRestartHost()
		}
	case menuCmdRestoreDisp:
		if t.callbacks.OnRestoreDisp != nil {
			go t.callbacks.OnRestoreDisp()
		}
	case menuCmdQuit:
		if t.callbacks.OnQuit != nil {
			go t.callbacks.OnQuit()
		}
	}
}

func appendTrayMenuItem(hMenu windows.Handle, flags uint32, id uintptr, text string) {
	if text == "" {
		_, _, _ = procAppendMenuW.Call(uintptr(hMenu), uintptr(flags), id, 0)
		return
	}
	ptr, _ := windows.UTF16PtrFromString(text)
	_, _, _ = procAppendMenuW.Call(uintptr(hMenu), uintptr(flags), id, uintptr(unsafe.Pointer(ptr)))
}

func copyUTF16Fixed(dst []uint16, s string) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	n := len(dst) - 1
	if len(u) <= n {
		copy(dst, u)
		return
	}
	copy(dst[:n], u[:n])
	dst[n] = 0
}
