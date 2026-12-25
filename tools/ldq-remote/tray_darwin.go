//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework Cocoa -framework UserNotifications
#include <stdlib.h>
#include "tray_bridge_darwin.h"
*/
import "C"

import (
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

type TrayController struct {
	mu          sync.RWMutex
	online      bool
	statusLabel string
	tip         string
	lastState   TrayState
	hasState    bool
	closed      bool
	callbacks   TrayCallbacks
}

var activeDarwinTray atomic.Pointer[TrayController]

func StartTray(cb TrayCallbacks) (*TrayController, error) {
	tc := &TrayController{
		statusLabel: "状态：检测中...",
		tip:         "LDQ远程",
		callbacks:   cb,
	}
	activeDarwinTray.Store(tc)

	png1x := renderHollowTrayIconTemplatePNG(18)
	png2x := renderHollowTrayIconTemplatePNG(36)
	var ptr1x, ptr2x unsafe.Pointer
	if len(png1x) > 0 {
		ptr1x = unsafe.Pointer(&png1x[0])
	}
	if len(png2x) > 0 {
		ptr2x = unsafe.Pointer(&png2x[0])
	}
	C.ldqDarwinTrayInit(ptr1x, C.size_t(len(png1x)), ptr2x, C.size_t(len(png2x)))
	return tc, nil
}

func (t *TrayController) UpdateStatus(online bool, statusLabel, tooltip string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	changed := t.online != online ||
		(statusLabel != "" && t.statusLabel != statusLabel) ||
		(tooltip != "" && t.tip != tooltip)
	if !changed {
		t.mu.Unlock()
		return
	}
	t.online = online
	if statusLabel != "" {
		t.statusLabel = statusLabel
	}
	if tooltip != "" {
		t.tip = tooltip
	}
	st := t.lastState
	st.Online = t.online
	st.StatusLabel = t.statusLabel
	st.Tooltip = t.tip
	t.lastState = st
	t.hasState = true
	closed := t.closed
	t.mu.Unlock()

	if !closed && activeDarwinTray.Load() == t {
		pushDarwinTrayState(st)
	}
}

func (t *TrayController) UpdateState(st TrayState) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if st.StatusLabel == "" {
		st.StatusLabel = t.statusLabel
	}
	if st.Tooltip == "" {
		st.Tooltip = t.tip
	}
	if t.hasState && t.lastState == st {
		t.mu.Unlock()
		return
	}
	t.online = st.Online
	t.statusLabel = st.StatusLabel
	t.tip = st.Tooltip
	t.lastState = st
	t.hasState = true
	closed := t.closed
	t.mu.Unlock()

	if !closed && activeDarwinTray.Load() == t {
		pushDarwinTrayState(st)
	}
}

func (t *TrayController) SetWindowVisible(_ bool) {}

func (t *TrayController) ShowNotification(title, body string) {
	if t == nil {
		return
	}
	t.mu.RLock()
	closed := t.closed
	t.mu.RUnlock()
	if closed || activeDarwinTray.Load() != t {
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
	cTitle := C.CString(cleanTitle)
	cBody := C.CString(cleanBody)
	defer C.free(unsafe.Pointer(cTitle))
	defer C.free(unsafe.Pointer(cBody))
	C.ldqDarwinShowNotification(cTitle, cBody)
}

func (t *TrayController) ClearNotification() {
	if t == nil {
		return
	}
	t.mu.RLock()
	closed := t.closed
	t.mu.RUnlock()
	if closed || activeDarwinTray.Load() != t {
		return
	}
	C.ldqDarwinClearNotification()
}

func pushDarwinTrayState(st TrayState) {
	cLabel := C.CString(st.StatusLabel)
	cTip := C.CString(st.Tooltip)
	defer C.free(unsafe.Pointer(cLabel))
	defer C.free(unsafe.Pointer(cTip))

	C.ldqDarwinTrayUpdateState(C.LdqDarwinTrayState{
		online:           C.bool(st.Online),
		serviceInstalled: C.bool(st.ServiceInstalled),
		serviceRunning:   C.bool(st.ServiceRunning),
		hostRunning:      C.bool(st.HostRunning),
		remoteControlled: C.bool(st.RemoteControlled),
		activeViewer:     C.bool(st.ActiveViewer),
		windowVisible:    C.bool(st.WindowVisible),
		desktopAutostart: C.bool(st.DesktopAutostart),
		serviceAutostart: C.bool(st.ServiceAutostart),
		statusLabel:      cLabel,
		tooltip:          cTip,
	})
}

func (t *TrayController) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	alreadyClosed := t.closed
	t.closed = true
	t.mu.Unlock()
	if alreadyClosed {
		return
	}
	if activeDarwinTray.CompareAndSwap(t, nil) {
		C.ldqDarwinTrayClose()
	}
}

func platformHideToTray() {
	C.ldqDarwinHideToTray()
}

func platformShowMainWindow() {
	C.ldqDarwinShowMainWindow()
}

func platformInitWindowVisibility(startMinimized bool) {
	C.ldqDarwinInitWindowVisibility(C.bool(startMinimized))
}

func platformHasActiveTray() bool { return true }

//export ldqTrayDispatchAction
func ldqTrayDispatchAction(actionCode C.int, arg C.int) {
	t := activeDarwinTray.Load()
	if t == nil {
		return
	}
	t.mu.RLock()
	cb := t.callbacks
	closed := t.closed
	t.mu.RUnlock()
	if closed {
		return
	}

	switch int(actionCode) {
	case C.LDQ_TRAY_ACT_OPEN:
		if cb.OnOpen != nil {
			go cb.OnOpen()
		}
	case C.LDQ_TRAY_ACT_HIDE:
		if cb.OnHide != nil {
			go cb.OnHide()
		}
	case C.LDQ_TRAY_ACT_CLOSE_TO_TRAY:
		if cb.OnCloseToTray != nil {
			go cb.OnCloseToTray()
		} else if cb.OnHide != nil {
			go cb.OnHide()
		}
	case C.LDQ_TRAY_ACT_START_SERVICE:
		if cb.OnStartService != nil {
			go cb.OnStartService()
		}
	case C.LDQ_TRAY_ACT_STOP_SERVICE:
		if cb.OnStopService != nil {
			go cb.OnStopService()
		}
	case C.LDQ_TRAY_ACT_RESTART_HOST:
		if cb.OnRestartHost != nil {
			go cb.OnRestartHost()
		}
	case C.LDQ_TRAY_ACT_CONFIG_SERVICE:
		if cb.OnOpenDevicesTab != nil {
			go cb.OnOpenDevicesTab()
		} else if cb.OnOpen != nil {
			go cb.OnOpen()
		}
	case C.LDQ_TRAY_ACT_TOGGLE_DESKTOP_AUTOSTART:
		if cb.OnToggleDesktopAutostart != nil {
			go cb.OnToggleDesktopAutostart(int(arg) != 0)
		}
	case C.LDQ_TRAY_ACT_TOGGLE_SERVICE_AUTOSTART:
		if cb.OnToggleServiceAutostart != nil {
			go cb.OnToggleServiceAutostart(int(arg) != 0)
		}
	case C.LDQ_TRAY_ACT_OPEN_LOGS:
		if cb.OnOpenLogFolder != nil {
			go cb.OnOpenLogFolder()
		}
	case C.LDQ_TRAY_ACT_FOCUS_VIEWER:
		if cb.OnFocusViewer != nil {
			go cb.OnFocusViewer()
		}
	case C.LDQ_TRAY_ACT_QUIT:
		if cb.OnQuit != nil {
			go cb.OnQuit()
		}
	case C.LDQ_TRAY_ACT_QUIT_ALL:
		if cb.OnQuitAll != nil {
			go cb.OnQuitAll()
		} else if cb.OnQuit != nil {
			go cb.OnQuit()
		}
	}
}

//export ldqTrayDispatchOpenFiles
func ldqTrayDispatchOpenFiles(cPaths *C.char) {
	if cPaths == nil {
		return
	}
	paths := parseDockOpenFilePayload(C.GoString(cPaths))
	t := activeDarwinTray.Load()
	if t == nil {
		return
	}
	t.mu.RLock()
	cb := t.callbacks
	closed := t.closed
	t.mu.RUnlock()
	if closed {
		return
	}
	if len(paths) > 0 && cb.OnOpenFiles != nil {
		go cb.OnOpenFiles(paths)
		return
	}
	if cb.OnOpen != nil {
		go cb.OnOpen()
	}
}
