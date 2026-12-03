package main

import (
	"context"
	"embed"
	"flag"
	"io/fs"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

var appVersion = "v0.1.0"

//go:embed all:frontend
var frontendFS embed.FS

func main() {
	showVersion := flag.Bool("version", false, "输出版本号并退出")
	minimized := flag.Bool("minimized", false, "启动后直接隐藏到系统托盘")
	flag.Parse()

	if *showVersion {
		println("LDQ远程", appVersion)
		return
	}

	subFS, err := fs.Sub(frontendFS, "frontend")
	if err != nil {
		log.Fatalf("load frontend assets: %v", err)
	}

	app := NewApp()
	app.startMinimized = *minimized
	app.setWindowVisible(!*minimized)
	if !*minimized {
		allowExistingInstanceForeground(singleInstanceUniqueID)
	}
	initialThemeMode := app.GetUITheme()
	initialIsLight := app.ResolveEffectiveIsLightTheme(initialThemeMode)
	bgCol := &options.RGBA{R: 10, G: 10, B: 12, A: 255}
	if initialIsLight {
		bgCol = &options.RGBA{R: 244, G: 245, B: 247, A: 255}
	}
	appOpts := &options.App{
		Title:             mainWindowTitle,
		Width:             1020,
		Height:            680,
		MinWidth:          840,
		MinHeight:         560,
		StartHidden:       *minimized,
		HideWindowOnClose: true,
		BackgroundColour:  bgCol,
		AssetServer: &assetserver.Options{
			Assets: subFS,
		},
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop:  true,
			CSSDropProperty: "--wails-drop-target",
			CSSDropValue:    "drop",
		},
		OnStartup:  app.startup,
		OnDomReady: app.onDomReady,
		OnShutdown: app.shutdown,
		OnBeforeClose: func(ctx context.Context) bool {
			if app.quitting.Load() {
				return false
			}
			app.HideExtendCascadeMenu()
			app.showSeq.Add(1)
			app.setWindowVisible(false)
			runtime.WindowHide(ctx)
			return true
		},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: singleInstanceUniqueID,
			OnSecondInstanceLaunch: func(data options.SecondInstanceData) {
				if hasMinimizedArg(data.Args) {
					return
				}
				app.ShowWindow()
			},
		},
		Bind: []any{app},
	}
	configurePlatformWailsOptions(app, appOpts)
	err = wails.Run(appOpts)
	if err != nil {
		log.Fatal(err)
	}
}
