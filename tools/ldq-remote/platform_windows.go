//go:build windows

package main

import (
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

func configurePlatformWailsOptions(app *App, appOpts *options.App) {
	if appOpts == nil {
		return
	}
	winTheme := windows.Dark
	if app != nil {
		switch app.GetUITheme() {
		case uiThemeLight:
			winTheme = windows.Light
		case uiThemeSystem:
			winTheme = windows.SystemDefault
		}
	}
	appOpts.Windows = &windows.Options{
		Theme: winTheme,
		CustomTheme: &windows.ThemeSettings{
			DarkModeTitleBar:           windows.RGB(10, 10, 12),
			DarkModeTitleBarInactive:   windows.RGB(15, 15, 18),
			DarkModeTitleText:          windows.RGB(250, 250, 250),
			DarkModeTitleTextInactive:  windows.RGB(161, 161, 170),
			DarkModeBorder:             windows.RGB(39, 39, 46),
			DarkModeBorderInactive:     windows.RGB(39, 39, 46),
			LightModeTitleBar:          windows.RGB(244, 245, 247),
			LightModeTitleBarInactive:  windows.RGB(236, 238, 242),
			LightModeTitleText:         windows.RGB(17, 24, 39),
			LightModeTitleTextInactive: windows.RGB(100, 116, 139),
			LightModeBorder:            windows.RGB(226, 228, 234),
			LightModeBorderInactive:    windows.RGB(226, 228, 234),
		},
		IsZoomControlEnabled: false,
		DisablePinchZoom:     true,
	}
}
