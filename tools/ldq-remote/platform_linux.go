//go:build linux

package main

import (
	"io/fs"

	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
)

func configurePlatformWailsOptions(_ *App, appOpts *options.App) {
	if appOpts == nil {
		return
	}
	setLinuxAppIdentity()
	installLinuxFramelessCsdHook()
	iconBytes, _ := fs.ReadFile(frontendFS, "frontend/icon.png")
	appOpts.Frameless = true
	appOpts.BackgroundColour = &options.RGBA{R: 0, G: 0, B: 0, A: 0}
	appOpts.Linux = &linux.Options{
		Icon:                iconBytes,
		WindowIsTranslucent: true,
		ProgramName:         "ldq-remote",
		WebviewGpuPolicy:    linux.WebviewGpuPolicyNever,
	}
}
