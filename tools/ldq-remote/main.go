package main

import (
	"context"
	"embed"
	"flag"
	"io/fs"
	"log"
	"os"
	"os/signal"
	stdruntime "runtime"
	"strings"
	"syscall"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

var appVersion = "v0.1.0"

//go:embed all:frontend
var frontendFS embed.FS

func tryRunDarwinSessionAgentCLI(args []string) bool {
	var flagArgs []string
	switch {
	case len(args) > 1 && strings.TrimSpace(args[1]) == "session-agent":
		flagArgs = args[2:]
	case len(args) > 1 && (strings.TrimSpace(args[1]) == "-session-agent" || strings.TrimSpace(args[1]) == "--session-agent"):
		flagArgs = args[2:]
	default:
		return false
	}

	fs := flag.NewFlagSet("session-agent", flag.ExitOnError)
	stateDir := fs.String("state-dir", "", "系统状态目录")
	sessionType := fs.String("session-type", "", "会话类型 (LoginWindow | Aqua)")
	_ = fs.Parse(flagArgs)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	tunnel.SetDarwinFilePermissionPromptHandler(ShowDarwinFilePermissionAlert)
	if err := tunnel.RunDarwinSessionAgentWithType(ctx, strings.TrimSpace(*stateDir), strings.TrimSpace(*sessionType)); err != nil {
		log.Fatalf("macOS 会话代理退出失败: %v", err)
	}
	return true
}

func main() {
	sanitizeProcessTempDir()
	tunnel.SetDarwinFilePermissionPromptHandler(ShowDarwinFilePermissionAlert)
	if len(os.Args) > 1 {
		filtered := make([]string, 0, len(os.Args))
		filtered = append(filtered, os.Args[0])
		for _, arg := range os.Args[1:] {
			if strings.HasPrefix(arg, "-psn_") {
				continue
			}
			filtered = append(filtered, arg)
		}
		os.Args = filtered
	}
	if tryRunDarwinSessionAgentCLI(os.Args) {
		return
	}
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
	initW, initH := app.initialMainWindowSize()
	startState := options.Normal
	if geom, ok := app.GetSavedWindowGeometry(); ok && geom.Maximized {
		if *minimized {
			app.pendingStartMaximize.Store(true)
		} else if stdruntime.GOOS == "windows" {
			startState = options.Maximised
		}
	}
	appOpts := &options.App{
		Title:             mainWindowTitle,
		Width:             initW,
		Height:            initH,
		MinWidth:          minMainWindowWidth,
		MinHeight:         minMainWindowHeight,
		WindowStartState:  startState,
		StartHidden:       *minimized,
		HideWindowOnClose: stdruntime.GOOS == "windows",
		BackgroundColour:  bgCol,
		AssetServer: &assetserver.Options{
			Assets:  subFS,
			Handler: app.privacyImageHTTPHandler(),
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
			app.persistCurrentMainWindowGeometry()
			if app.quitting.Load() {
				return false
			}
			if stdruntime.GOOS == "windows" || (stdruntime.GOOS == "linux" && platformHasActiveTray()) {
				app.HideToTray()
				return true
			}
			return false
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
	if stdruntime.GOOS == "linux" {
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-sigCh
			time.AfterFunc(2*time.Second, func() { os.Exit(0) })
			app.QuitApp()
		}()
	}
	err = wails.Run(appOpts)
	if err != nil {
		log.Fatal(err)
	}
}
