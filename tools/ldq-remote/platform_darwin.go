//go:build darwin

package main

import (
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
)

func configurePlatformWailsOptions(app *App, appOpts *options.App) {
	if appOpts == nil {
		return
	}
	appearance := mac.NSAppearanceNameDarkAqua
	if app != nil {
		switch app.GetUITheme() {
		case uiThemeLight:
			appearance = mac.NSAppearanceNameAqua
		case uiThemeSystem:
			appearance = mac.DefaultAppearance
		}
	}
	appOpts.Mac = &mac.Options{
		TitleBar:                     mac.TitleBarDefault(),
		Appearance:                   appearance,
		DisableZoom:                  true,
		DisableEscapeExitsFullscreen: true,
	}
}
