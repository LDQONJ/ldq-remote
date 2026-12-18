//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

var (
	clsidCUIAutomation = ole.NewGUID("{FF48DBA4-60EF-4201-AA87-54103EEF594E}")
	iidIUIAutomation   = ole.NewGUID("{30CBE57D-D9D0-452A-AB13-7AC5AC4825EE}")

	procGetWindowRectTray = user32TrayDLL.NewProc("GetWindowRect")
)

const (
	uiaTreeScopeDescendants = 4

	// Vtable indices for IUIAutomation (after QueryInterface/AddRef/Release):
	uiaVtElementFromHandle     = 6
	uiaVtCreateTrueCondition   = 21
	uiaElVtFindAll             = 6
	uiaElVtCurrentName         = 23
	uiaElVtCurrentAutomationId = 29
	uiaElVtCurrentBoundingRect = 43
	uiaArrVtLength             = 3
	uiaArrVtGetElement         = 4
)

type taskbarButtonCache struct {
	checkedAt time.Time
	rect      rectW
	hasRect   bool
}

type comVtblObj struct {
	vtbl *[64]uintptr
}

func cursorOverWindowsTaskbar(pt point) (windows.Handle, bool) {
	clsPrimary, _ := windows.UTF16PtrFromString("Shell_TrayWnd")
	if tb := findWindowClassAtPoint(clsPrimary, pt); tb != 0 {
		return tb, true
	}
	clsSecondary, _ := windows.UTF16PtrFromString("Shell_SecondaryTrayWnd")
	if tb := findWindowClassAtPoint(clsSecondary, pt); tb != 0 {
		return tb, true
	}
	return 0, false
}

func findWindowClassAtPoint(clsPtr *uint16, pt point) windows.Handle {
	hRaw, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(clsPtr)), 0)
	h := windows.Handle(hRaw)
	if h == 0 {
		return 0
	}
	var rc rectW
	ok, _, _ := procGetWindowRectTray.Call(uintptr(h), uintptr(unsafe.Pointer(&rc)))
	if ok == 0 {
		return 0
	}
	if pt.x >= rc.left && pt.x < rc.right && pt.y >= rc.top && pt.y < rc.bottom {
		return h
	}
	return 0
}

func oleBstrToStringAndFree(bstr uintptr) string {
	if bstr == 0 {
		return ""
	}
	s := ole.BstrToString((*uint16)(unsafe.Pointer(bstr)))
	_ = ole.SysFreeString((*int16)(unsafe.Pointer(bstr)))
	return s
}

func queryTaskbarButtonRect(tbHwnd windows.Handle, exePath string) (rectW, bool) {
	if tbHwnd == 0 {
		return rectW{}, false
	}
	_ = ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)

	unk, err := ole.CreateInstance(clsidCUIAutomation, iidIUIAutomation)
	if err != nil || unk == nil {
		return rectW{}, false
	}
	uia := (*comVtblObj)(unsafe.Pointer(unk))
	defer comRelease(uintptr(unsafe.Pointer(uia)))

	var tbEl *comVtblObj
	hr, _, _ := syscall.SyscallN(uia.vtbl[uiaVtElementFromHandle], uintptr(unsafe.Pointer(uia)), uintptr(tbHwnd), uintptr(unsafe.Pointer(&tbEl)))
	if int32(hr) < 0 || tbEl == nil {
		return rectW{}, false
	}
	defer comRelease(uintptr(unsafe.Pointer(tbEl)))

	var trueCond *comVtblObj
	hr, _, _ = syscall.SyscallN(uia.vtbl[uiaVtCreateTrueCondition], uintptr(unsafe.Pointer(uia)), uintptr(unsafe.Pointer(&trueCond)))
	if int32(hr) < 0 || trueCond == nil {
		return rectW{}, false
	}
	defer comRelease(uintptr(unsafe.Pointer(trueCond)))

	var arr *comVtblObj
	hr, _, _ = syscall.SyscallN(tbEl.vtbl[uiaElVtFindAll], uintptr(unsafe.Pointer(tbEl)), uiaTreeScopeDescendants, uintptr(unsafe.Pointer(trueCond)), uintptr(unsafe.Pointer(&arr)))
	if int32(hr) < 0 || arr == nil {
		return rectW{}, false
	}
	defer comRelease(uintptr(unsafe.Pointer(arr)))

	var count int32
	hr, _, _ = syscall.SyscallN(arr.vtbl[uiaArrVtLength], uintptr(unsafe.Pointer(arr)), uintptr(unsafe.Pointer(&count)))
	if int32(hr) < 0 || count <= 0 {
		return rectW{}, false
	}

	lowerExePath := strings.ToLower(strings.TrimSpace(exePath))
	lowerExeBase := strings.ToLower(filepath.Base(lowerExePath))

	for i := int32(0); i < count; i++ {
		var el *comVtblObj
		hr, _, _ = syscall.SyscallN(arr.vtbl[uiaArrVtGetElement], uintptr(unsafe.Pointer(arr)), uintptr(i), uintptr(unsafe.Pointer(&el)))
		if int32(hr) < 0 || el == nil {
			continue
		}

		var bstrAutoID uintptr
		_, _, _ = syscall.SyscallN(el.vtbl[uiaElVtCurrentAutomationId], uintptr(unsafe.Pointer(el)), uintptr(unsafe.Pointer(&bstrAutoID)))
		autoID := oleBstrToStringAndFree(bstrAutoID)
		lowerAutoID := strings.ToLower(strings.TrimSpace(autoID))

		var bstrName uintptr
		_, _, _ = syscall.SyscallN(el.vtbl[uiaElVtCurrentName], uintptr(unsafe.Pointer(el)), uintptr(unsafe.Pointer(&bstrName)))
		name := oleBstrToStringAndFree(bstrName)

		matched := false
		if lowerAutoID != "notifyitemicon" && strings.HasPrefix(lowerAutoID, "appid:") {
			if (lowerExePath != "" && strings.Contains(lowerAutoID, lowerExePath)) ||
				(lowerExeBase != "" && strings.Contains(lowerAutoID, lowerExeBase)) {
				matched = true
			}
		}
		if !matched && strings.HasPrefix(name, "LDQ远程 -") {
			matched = true
		}

		var rc rectW
		hasRect := false
		if matched {
			hr, _, _ = syscall.SyscallN(el.vtbl[uiaElVtCurrentBoundingRect], uintptr(unsafe.Pointer(el)), uintptr(unsafe.Pointer(&rc)))
			if int32(hr) >= 0 && rc.right > rc.left && rc.bottom > rc.top {
				hasRect = true
			}
		}
		comRelease(uintptr(unsafe.Pointer(el)))
		if hasRect {
			return rc, true
		}
	}
	return rectW{}, false
}

func currentProcessExePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}
