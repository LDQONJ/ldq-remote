//go:build windows

package main

import (
	"os"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWailsSingleInstanceClassAndWindowNames(t *testing.T) {
	cls, win := wailsSingleInstanceClassAndWindow(singleInstanceUniqueID)
	wantCls := "wails-app-com.ldq.rdp.desktop.control-sic"
	wantWin := "wails-app-com.ldq.rdp.desktop.control-siw"
	if cls != wantCls || win != wantWin {
		t.Fatalf("unexpected Wails IPC identifiers: got (%q, %q), want (%q, %q)", cls, win, wantCls, wantWin)
	}
}

func TestHasMinimizedArg(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{}, false},
		{[]string{"-version"}, false},
		{[]string{"-minimized"}, true},
		{[]string{"  --minimized "}, true},
		{[]string{"-Minimized"}, true},
	}
	for _, tc := range cases {
		if got := hasMinimizedArg(tc.args); got != tc.want {
			t.Fatalf("hasMinimizedArg(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestIsExpectedMainWindow(t *testing.T) {
	if !isExpectedMainWindow(1234, 1234, wailsWindowClassName, mainWindowTitle, wailsWindowClassName, mainWindowTitle) {
		t.Fatalf("expected matching pid/wailsWindow class/title to succeed")
	}
	if !isExpectedMainWindow(1234, 1234, wincFormClassName, mainWindowTitle, wincFormClassName, mainWindowTitle) {
		t.Fatalf("expected matching pid/winc_Form class/title to succeed")
	}
	if isExpectedMainWindow(1235, 1234, wailsWindowClassName, mainWindowTitle, wailsWindowClassName, mainWindowTitle) {
		t.Fatalf("expected mismatched pid to be rejected")
	}
	if isExpectedMainWindow(1234, 1234, "LdqRemoteTrayWindow", mainWindowTitle, wailsWindowClassName, mainWindowTitle) {
		t.Fatalf("expected tray class window to be rejected")
	}
	if isExpectedMainWindow(1234, 1234, wailsWindowClassName, "Other Window", wailsWindowClassName, mainWindowTitle) {
		t.Fatalf("expected non-matching title to be rejected")
	}
}

func TestFindWindowAndAllowForegroundZeroGuards(t *testing.T) {
	if bringWindowToForeground(0) {
		t.Fatalf("expected bringWindowToForeground(0) to return false")
	}
	if findWindowByProcessAndClassTitle(0, wincFormClassName, mainWindowTitle) != 0 {
		t.Fatalf("expected zero targetPID lookup to return 0")
	}
	if allowExistingInstanceForeground("nonexistent.ldq.remote.test.id.999999") {
		t.Fatalf("expected missing single-instance window lookup to return false")
	}
}

func TestFindAndRestoreSyntheticWin32Window(t *testing.T) {
	const (
		clsName = "LdqRemoteWindowHelperTestCls"
		winName = "LdqRemoteWindowHelperTestTitle"
		wsPopup = 0x80000000
	)
	clsPtr, _ := windows.UTF16PtrFromString(clsName)
	winPtr, _ := windows.UTF16PtrFromString(winName)

	var hMod windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &hMod)
	cb := syscall.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
		ret, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("DefWindowProcW").Call(hwnd, msg, wp, lp)
		return ret
	})

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   cb,
		hInstance:     hMod,
		lpszClassName: clsPtr,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		t.Fatalf("RegisterClassExW failed: %v", err)
	}

	hwndRaw, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(winPtr)),
		wsPopup,
		0, 0, 120, 80,
		0, 0, uintptr(hMod), 0,
	)
	hwnd := windows.Handle(hwndRaw)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW failed: %v", createErr)
	}
	defer procDestroyWindow.Call(uintptr(hwnd))

	got := findWindowByProcessAndClassTitle(uint32(os.Getpid()), clsName, winName)
	if got != hwnd {
		t.Fatalf("findWindowByProcessAndClassTitle = 0x%X, want 0x%X", got, hwnd)
	}

	// Verify findOwnMainWindow locates Wails v2 "wailsWindow" class windows cleanly.
	wailsClsPtr, _ := windows.UTF16PtrFromString(wailsWindowClassName)
	wailsWinPtr, _ := windows.UTF16PtrFromString(mainWindowTitle)
	wailsAtom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   cb,
		hInstance:     hMod,
		lpszClassName: wailsClsPtr,
	})))
	if wailsAtom != 0 {
		wHwndRaw, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(wailsClsPtr)),
			uintptr(unsafe.Pointer(wailsWinPtr)),
			wsPopup,
			0, 0, 100, 80,
			0, 0, uintptr(hMod), 0,
		)
		wHwnd := windows.Handle(wHwndRaw)
		if wHwnd != 0 {
			defer procDestroyWindow.Call(uintptr(wHwnd))
			if found := findOwnMainWindow(mainWindowTitle); found != wHwnd {
				t.Fatalf("findOwnMainWindow = 0x%X, want 0x%X", found, wHwnd)
			}
		}
	}

	// Verify minimized window is restored synchronously without calling AlwaysOnTop toggles.
	_, _, _ = procShowWindowWin.Call(uintptr(hwnd), 6) // SW_MINIMIZE
	_ = bringWindowToForeground(hwnd)
	if isWindowIconic(hwnd) {
		t.Fatalf("expected synthetic window to no longer be iconic after bringWindowToForeground")
	}
}
