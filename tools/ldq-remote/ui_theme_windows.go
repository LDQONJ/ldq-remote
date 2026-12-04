//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	dwmAttrUseImmersiveDarkModePre = 19
	dwmAttrUseImmersiveDarkMode    = 20
	dwmAttrCaptionColor            = 35
	dwmAttrTextColor               = 36
	personalizeRegPath             = `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`
)

func detectSystemAppsUseLightTheme() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, personalizeRegPath, registry.QUERY_VALUE)
	if err != nil {
		return true
	}
	defer k.Close()
	val, _, err := k.GetIntegerValue("AppsUseLightTheme")
	if err != nil {
		return true
	}
	return val != 0
}

func applyOwnMainWindowDWMTheme(isLight bool) {
	hwnd := findOwnMainWindow(mainWindowTitle)
	if hwnd == 0 {
		return
	}
	applyMainWindowDWMTheme(hwnd, isLight)
}

func applyMainWindowDWMTheme(hwnd windows.Handle, isLight bool) {
	if hwnd == 0 {
		return
	}
	darkFlag := uint32(1)
	captionCol := colorRGB(10, 10, 12)
	textCol := colorRGB(250, 250, 250)
	borderCol := colorRGB(39, 39, 46)
	if isLight {
		darkFlag = 0
		captionCol = colorRGB(244, 245, 247)
		textCol = colorRGB(17, 24, 39)
		borderCol = colorRGB(226, 228, 234)
	}
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), dwmAttrUseImmersiveDarkMode, uintptr(unsafe.Pointer(&darkFlag)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), dwmAttrUseImmersiveDarkModePre, uintptr(unsafe.Pointer(&darkFlag)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), dwmAttrCaptionColor, uintptr(unsafe.Pointer(&captionCol)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), dwmAttrTextColor, uintptr(unsafe.Pointer(&textCol)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), dwmAttrBorderColor, uintptr(unsafe.Pointer(&borderCol)), 4)
}

func (a *App) syncActiveViewerTheme(mode string, isLight bool) {
	a.clientMu.Lock()
	var br *viewerSessionBridge
	if a.activeClient != nil && !a.activeClient.closed {
		br = a.activeClient.viewerBridge
	}
	a.clientMu.Unlock()
	if br != nil {
		br.SendTheme(mode, isLight)
	}
}
