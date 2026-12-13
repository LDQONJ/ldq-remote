//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	smCxIcon   = 11
	smCxSmIcon = 49
	smCySmIcon = 50
)

var (
	user32IconDLL           = windows.NewLazySystemDLL("user32.dll")
	procCreateIconFromResEx = user32IconDLL.NewProc("CreateIconFromResourceEx")
	procGetSystemMetrics    = user32IconDLL.NewProc("GetSystemMetrics")
	procDestroyIcon         = user32IconDLL.NewProc("DestroyIcon")
)

// createMinimalAppIcon renders a backgroundless, hollow foreground-only tray HICON
// matching the LDQ monitor + "L" silhouette at the current system small-icon DPI metric.
func createMinimalAppIcon(online bool) windows.Handle {
	cx := int(getSmallIconMetric(smCxSmIcon, 32))
	cy := int(getSmallIconMetric(smCySmIcon, 32))
	size := cx
	if cy > size {
		size = cy
	}
	if size < 16 {
		size = 16
	} else if size > 64 {
		size = 64
	}

	raw := renderHollowTrayIconPNG(size, online)
	if len(raw) == 0 {
		return 0
	}
	h, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&raw[0])),
		uintptr(len(raw)),
		1,          // fIcon = TRUE
		0x00030000, // dwVersion
		uintptr(cx),
		uintptr(cy),
		0x00008000,
	)
	return windows.Handle(h)
}

// createLargeBalloonAppIcon renders a high-DPI colored app icon for Windows toast/balloon
// notifications so Windows does not upscale the small 16px/20px tray icon.
func createLargeBalloonAppIcon() windows.Handle {
	cx := int(getSmallIconMetric(smCxIcon, 64))
	size := cx * 2
	if size < 128 {
		size = 128
	} else if size > 256 {
		size = 256
	}
	raw := renderAppBalloonIconPNG(size)
	if len(raw) == 0 {
		return 0
	}
	h, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&raw[0])),
		uintptr(len(raw)),
		1,          // fIcon = TRUE
		0x00030000, // dwVersion
		uintptr(size),
		uintptr(size),
		0x00000000,
	)
	return windows.Handle(h)
}

func getSmallIconMetric(metric int, fallback uintptr) uintptr {
	v, _, _ := procGetSystemMetrics.Call(uintptr(metric))
	if v == 0 {
		return fallback
	}
	return v
}

func destroyAppIcon(h windows.Handle) {
	if h != 0 {
		_, _, _ = procDestroyIcon.Call(uintptr(h))
	}
}
