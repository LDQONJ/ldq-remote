package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	stdruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	qrcode "github.com/skip2/go-qrcode"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type DashboardSnapshot struct {
	AppVersion            string                           `json:"appVersion"`
	ServiceInstalled      bool                             `json:"serviceInstalled"`
	ServiceRunning        bool                             `json:"serviceRunning"`
	ServiceState          string                           `json:"serviceState"`
	ServiceStartType      string                           `json:"serviceStartType"`
	ServiceBinaryPath     string                           `json:"serviceBinaryPath"`
	PipeConnected         bool                             `json:"pipeConnected"`
	HostRunning           bool                             `json:"hostRunning"`
	RemoteControlled      bool                             `json:"remoteControlled,omitempty"`
	ActiveControllers     []tunnel.RemoteControllerInfo    `json:"activeControllers,omitempty"`
	ActiveSessionID       uint32                           `json:"activeSessionId"`
	HostName              string                           `json:"hostName"`
	StateDir              string                           `json:"stateDir"`
	ConfigPath            string                           `json:"configPath"`
	LogPath               string                           `json:"logPath"`
	HostFingerprint       string                           `json:"hostFingerprint"`
	HostShortFP           string                           `json:"hostShortFingerprint"`
	Config                tunnel.ServiceConfig             `json:"config"`
	TokenConfigured       bool                             `json:"tokenConfigured,omitempty"`
	ServerTokenConfigured bool                             `json:"serverTokenConfigured,omitempty"`
	SecretsRedacted       bool                             `json:"secretsRedacted,omitempty"`
	AuthorizedClients     []tunnel.AuthorizedClientInfo    `json:"authorizedClients"`
	Pairing               *tunnel.PairingStatusReply       `json:"pairing,omitempty"`
	ExtendDisplay         *tunnel.ExtendDisplayStatusReply `json:"extendDisplay,omitempty"`
	ActiveFilePeers        []tunnel.FilePeerSummary         `json:"activeFilePeers,omitempty"`
	ActiveTerminalSessions []tunnel.TerminalSessionInfo     `json:"activeTerminalSessions,omitempty"`
	NetworkInterfaces      []tunnel.NetworkInterfaceInfo    `json:"networkInterfaces"`
	VDDInstalled          bool                             `json:"vddInstalled"`
	VDDDetail             string                           `json:"vddDetail"`
	MacPermissions        *MacPermissionsStatus            `json:"macPermissions,omitempty"`
	HostOS                      string                           `json:"hostOs,omitempty"`
	HostArch                    string                           `json:"hostArch"`
	AutostartEnabled            bool                             `json:"autostartEnabled"`
	ServiceAutostart            bool                             `json:"serviceAutostart"`
	LinuxSystemServiceInstalled bool                             `json:"linuxSystemServiceInstalled,omitempty"`
	IsAdmin                     bool                             `json:"isAdmin"`
	TunnelExePath         string                           `json:"tunnelExePath"`
	TunnelExeFound        bool                             `json:"tunnelExeFound"`
	RelayPool             []RelayPoolEntry                 `json:"relayPool"`
	HostRelayPoolIDs      []string                         `json:"hostRelayPoolIds"`
	DefaultPairRelayIDs   []string                         `json:"defaultPairRelayIds"`
	HostSyncPending       bool                             `json:"hostSyncPending,omitempty"`
	BidirectionalPaired   bool                             `json:"bidirectionalPaired,omitempty"`
	PeerUnpairedNames     []string                         `json:"peerUnpairedNames,omitempty"`
	RecentLogs            []string                         `json:"recentLogs"`
}

type PairingUIResult struct {
	Status    tunnel.PairingStatusReply `json:"status"`
	QRDataURL string                    `json:"qrDataUrl,omitempty"`
	Snapshot  *DashboardSnapshot        `json:"snapshot,omitempty"`
}

type ApplyResult struct {
	Method   string            `json:"method"` // "pipe" | "service_install"
	Message  string            `json:"message"`
	Snapshot DashboardSnapshot `json:"snapshot"`
}

type App struct {
	ctx             context.Context
	quitting        atomic.Bool
	windowVisible   atomic.Bool
	startMinimized  bool
	initialShowDone atomic.Bool
	showSeq         atomic.Uint64
	tray            *TrayController
	extendCascade   *extendCascadeController
	pipeName        string
	vddCache        atomic.Value
	vddLoaded       atomic.Bool

	nicCacheMu sync.Mutex
	nicCache   []tunnel.NetworkInterfaceInfo
	nicCacheAt time.Time

	tunnelExeCache atomic.Value

	serviceMetaMu sync.Mutex
	serviceMeta   serviceMetaEntry

	secretMaskMu               sync.Mutex
	lastSecretsRedacted        bool
	lastRedactedTokenSet       bool
	lastRedactedServerTokenSet bool
	lastRedactedRelayMap       map[string]bool
	cachedPairMu               sync.Mutex
	cachedPairing              *tunnel.PairingStatusReply
	cachedPairQR               string
	consumedPairKeys           map[string]bool
	lastSyncedClientFP         string

	clientIDMu    sync.Mutex
	clientIDCache clientIDCacheEntry

	clientMu                   sync.Mutex
	relayPoolMu                sync.Mutex
	activeClients              map[string]*activeClientSession
	focusedSessionID           string
	standaloneFile             *standaloneFileSession
	quickSendSessions          map[string]*quickSendFileSession
	localFileBridgeMu          sync.Mutex
	localFileBridge            *tunnel.LocalFileSourceBridge
	standalonePortForwards     map[string]*standalonePortForwardSession
	standalonePortForwardOrder []string
	standalonePFPersistMu      sync.Mutex
	desktopMounts              map[string]*desktopMountRunner
	desktopMountPersistMu      sync.Mutex
	desktopMountEmitPending    atomic.Bool
	desktopMountRunnerFn       func(context.Context, tunnel.ForegroundMountOptions) error
	desktopMountRetryBaseDelay time.Duration
	sharedTunnels              map[string]*sharedTunnelSlot
	stateDirOverride           string
	clientDialFn               func(context.Context, tunnel.ClientConfig) (*tunnel.ClientSession, error)
	clientLaunchRdp            func(RemoteHostProfile, string, int) (rdpLaunchResult, error)
	unpairRemotePeerFn         func(context.Context, tunnel.UnpairRemotePeerRequest) (tunnel.UnpairRemotePeerResult, error)

	prewarmMu           sync.Mutex
	prewarmRunning      bool
	prewarmCtx          context.Context
	prewarmCancel       context.CancelFunc
	prewarmWakeCh       chan struct{}
	prewarmQueueOrder   []string
	prewarmQueued       map[string]bool
	prewarmStates       map[string]*idlePrewarmState
	prewarmInFlightID   string
	prewarmInFlightStop context.CancelFunc
	prewarmInFlightDone chan struct{}

	hostStateMu          sync.Mutex
	hostStatusesLoaded   bool
	hostStatuses         map[string]RemoteHostLiveStatus
	wallpaperCache       map[string]wallpaperCacheEntry
	wallpaperAttemptAt   map[string]time.Time
	wallpaperAttemptHash map[string]string
	hostProbeMu          sync.Mutex
	hostProbeAt          time.Time
	hostProbeFn          func(context.Context, []tunnel.HostProbeTarget) []tunnel.HostProbeResult
	wallpaperFetchFn     func(context.Context, tunnel.ClientConfig, string) (tunnel.WallpaperSnapshot, bool, error)

	localHostStateMu       sync.RWMutex
	localActiveControllers []tunnel.RemoteControllerInfo
	localAuthClients       []tunnel.AuthorizedClientInfo

	updateMu            sync.Mutex
	freeP2PSyncMu       sync.Mutex
	updateState         AppUpdateStatus
	updatePrefsLoaded   bool
	updatePrefs         updatePreferences
	lastGoodMirror      string
	updateHTTPClient    *http.Client
	updateManifestURL   string
	freeP2PNodesURL     string
	updateExecInstaller func(string) error
	updateExecPortable  func(string, string) error
	uninstallExec       func(bool) error

	fileHelperMu         sync.Mutex
	iconExtractor        *winShellIconCache
	remoteFileEdits      *remoteFileEditManager
	dockOpenMu           sync.Mutex
	pendingDockOpenFiles []string

	uiMu                 sync.Mutex
	uiPrefsLoaded        bool
	uiPrefs              uiPreferences
	systemLightThemeFn   func() bool
	windowGeomMu         sync.Mutex
	windowGeomRestored   bool
	pendingStartMaximize atomic.Bool

	autoBootstrapOnce    sync.Once
	controlNotifyTracker remoteControlNotifyTracker

	termBridgeMu  sync.Mutex
	termBridge    *desktopTerminalBridge
	cliBridgeStop func()
}

type serviceMetaEntry struct {
	stateDir   string
	serverAddr string
	checkedAt  time.Time
}

type clientIDCacheEntry struct {
	path        string
	modTimeNano int64
	size        int64
	fp          string
	shortFP     string
}

type vddCacheEntry struct {
	installed bool
	detail    string
	checkedAt time.Time
}

func NewApp() *App {
	app := &App{
		pipeName: tunnel.ControlPipeName,
	}
	app.windowVisible.Store(true)
	return app
}

func (a *App) setWindowVisible(visible bool) {
	prev := a.windowVisible.Swap(visible)
	if a.tray != nil {
		a.tray.SetWindowVisible(visible)
	}
	if prev != visible && a.ctx != nil {
		runtime.EventsEmit(a.ctx, "ldq:visibility", visible)
	}
}

func (a *App) IsWindowVisible() bool {
	return a.windowVisible.Load()
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	platformInitWindowVisibility(a.startMinimized)
	platformInstallWebViewDragGuard()
	a.restoreMainWindowGeometry(!a.startMinimized && stdruntime.GOOS != "windows")
	tray, err := StartTray(TrayCallbacks{
		OnOpen:                   a.ShowWindow,
		OnHide:                   a.HideToTray,
		OnCloseToTray:            a.onDarwinWindowClosedToTray,
		OnStartService:           func() { a.controlServiceFromTray("start") },
		OnStopService:            func() { a.controlServiceFromTray("stop") },
		OnRestartHost:            func() { a.controlServiceFromTray("restart_host") },
		OnRestoreDisp:            func() { a.controlServiceFromTray("restore_displays") },
		OnToggleDesktopAutostart: a.toggleDesktopAutostartFromTray,
		OnToggleServiceAutostart: a.toggleServiceAutostartFromTray,
		OnOpenLogFolder:          func() { _ = a.OpenLogFolder() },
		OnOpenDevicesTab:         a.openDevicesTabFromTray,
		OnOpenFiles:              a.onTrayOpenFiles,
		OnFocusViewer:            func() { _ = a.FocusActiveRemoteViewer() },
		OnQuit:                   a.QuitApp,
		OnQuitAll:                a.QuitAll,
	})
	if err == nil {
		a.tray = tray
		a.tray.SetWindowVisible(a.windowVisible.Load())
	}
	if ec, ecErr := startExtendCascadeController(a); ecErr == nil {
		a.extendCascade = ec
	}
	runtime.OnFileDrop(ctx, func(x, y int, paths []string) {
		if len(paths) == 0 || a.ctx == nil {
			return
		}
		runtime.EventsEmit(a.ctx, "file_os_drop", map[string]any{
			"x":     x,
			"y":     y,
			"paths": paths,
		})
	})
	if stdruntime.GOOS == "darwin" {
		go func() {
			EnsureDesktopAutostartPlistSynced()
			EnsureDarwinAquaAgentPlistSynced()
		}()
	}
	go func() {
		a.maybeAutoBootstrapFreshHost()
		if a.maybeAutoBackfillFreeP2PPresets() && a.ctx != nil {
			runtime.EventsEmit(a.ctx, "ldq:dashboard-refresh", true)
		}
		_, _ = a.GetDashboard()
		go a.RestoreDesktopMounts()
		go a.RestoreStandalonePortForwards()
	}()
	go a.trayMonitorLoop(ctx)
	go a.triggerStartupUpdateCheck()
	go a.freeP2PAutoSyncLoop(ctx)
	a.StartIdleTunnelPrewarm(ctx)
	a.startDesktopCLIBridge(ctx)
}

func (a *App) trayMonitorLoop(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	tickCount := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if a.quitting.Load() {
				continue
			}
			tickCount++
			if a.windowVisible.Load() {
				a.refreshControlStateFast()
				continue
			}
			if tickCount%5 == 0 {
				a.refreshTrayLightweight()
			} else {
				a.refreshControlStateFast()
			}
		}
	}
}

func (a *App) refreshControlStateFast() {
	pipeCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	pipeReply, pipeErr := a.callStatusPipe(pipeCtx, 0)
	cancel()

	if pipeErr == nil && pipeReply.OK && pipeReply.Status != nil {
		st := pipeReply.Status
		a.updateLocalIncomingHostState(st.ActiveControllers, st.AuthorizedClients)
		if a.tray != nil {
			a.tray.UpdateStatus(st.ServiceRunning || st.HostRunning, "", "")
		}
		remoteControlled := a.isHostRemoteControlled(st.RemoteControlled, st.ExtendDisplay)
		a.maybeNotifyRemoteControlled(remoteControlled, st.ActiveControllers)
		return
	}
	a.clearLocalIncomingHostState()
	a.maybeNotifyRemoteControlled(a.isHostRemoteControlled(false, nil), nil)
}

func (a *App) refreshTrayLightweight() {
	if a.tray == nil {
		return
	}
	svcInfo, _ := tunnel.QueryServiceStatus()
	svcRunning := strings.Contains(svcInfo.State, "Running") || strings.Contains(svcInfo.State, "运行中")
	snap := DashboardSnapshot{
		ServiceInstalled: svcInfo.Installed,
		ServiceRunning:   svcRunning,
		ServiceStartType: svcInfo.StartType,
	}

	pipeCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	pipeReply, pipeErr := a.callStatusPipe(pipeCtx, 1)
	cancel()

	if pipeErr == nil && pipeReply.OK && pipeReply.Status != nil {
		a.updateLocalIncomingHostState(pipeReply.Status.ActiveControllers, pipeReply.Status.AuthorizedClients)
		snap.PipeConnected = true
		snap.ServiceRunning = pipeReply.Status.ServiceRunning
		snap.HostRunning = pipeReply.Status.HostRunning
		snap.ActiveControllers = pipeReply.Status.ActiveControllers
		snap.RemoteControlled = a.isHostRemoteControlled(pipeReply.Status.RemoteControlled, pipeReply.Status.ExtendDisplay)
		snap.Config = pipeReply.Status.Config
		a.storeServiceMeta(pipeReply.Status.StateDir, pipeReply.Status.Config.ServerAddr)
	} else {
		cfg := tunnel.ResolveInstalledServiceConfig(svcInfo)
		snap.Config = cfg
		a.storeServiceMeta(cfg.StateDir, cfg.ServerAddr)
		snap.RemoteControlled = a.isHostRemoteControlled(false, nil)
	}
	if auto, err := GetAutostartEnabled(); err == nil {
		snap.AutostartEnabled = auto
	}
	snap.ServiceAutostart = resolveServiceBootAutostart(snap.ServiceInstalled, snap.ServiceStartType, snap.Config)
	a.syncTraySummary(snap)
}

func (a *App) shutdown(_ context.Context) {
	a.persistCurrentMainWindowGeometry()
	a.fileHelperMu.Lock()
	edits := a.remoteFileEdits
	a.remoteFileEdits = nil
	icons := a.iconExtractor
	a.iconExtractor = nil
	a.fileHelperMu.Unlock()
	if edits != nil {
		edits.Close()
	}
	if icons != nil {
		icons.Close()
	}
	if a.extendCascade != nil {
		a.extendCascade.Close()
		a.extendCascade = nil
	}
	a.closeDesktopCLIBridge()
	a.closeTerminalBridge()
	_, _ = a.DisconnectRemoteClient()
	_, _ = a.DisconnectRemoteFileTransfer()
	a.teardownAllQuickSendSessions()
	a.closeLocalFileSourceBridge()
	a.shutdownDesktopMounts()
	a.shutdownStandalonePortForwards()
	a.CloseAllSharedTunnels()
	if a.tray != nil {
		a.tray.Close()
		a.tray = nil
	}
}

func (a *App) onDomReady(_ context.Context) {
	a.restoreMainWindowGeometry(!a.startMinimized && stdruntime.GOOS != "windows")
	mode := a.GetUITheme()
	a.applyNativeWindowTheme(mode, a.ResolveEffectiveIsLightTheme(mode))
	if a.startMinimized || a.quitting.Load() || !a.windowVisible.Load() {
		platformHideToTray()
		return
	}
	if !a.initialShowDone.CompareAndSwap(false, true) {
		return
	}
	a.applyPendingStartMaximizeIfNeeded()
	seq := a.showSeq.Add(1)
	go a.ensureForegroundWindowAfterShow(seq)
}

func (a *App) ensureForegroundWindowAfterShow(seq uint64) {
	for i := 0; i < 40; i++ {
		if a.quitting.Load() || !a.windowVisible.Load() || a.showSeq.Load() != seq {
			return
		}
		if bringOwnMainWindowToForegroundIfVisible(mainWindowTitle, a.IsLightTheme()) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func (a *App) ShowWindow() {
	if a.ctx == nil {
		return
	}
	a.restoreMainWindowGeometry(false)
	a.setWindowVisible(true)
	seq := a.showSeq.Add(1)
	platformShowMainWindow()
	if runtime.WindowIsMinimised(a.ctx) {
		runtime.WindowUnminimise(a.ctx)
	}
	runtime.WindowShow(a.ctx)
	a.applyPendingStartMaximizeIfNeeded()
	mode := a.GetUITheme()
	a.applyNativeWindowTheme(mode, a.ResolveEffectiveIsLightTheme(mode))
	go a.ensureForegroundWindowAfterShow(seq)
	go a.refreshTrayLightweight()
}

func (a *App) HideToTray() {
	a.persistCurrentMainWindowGeometry()
	a.HideExtendCascadeMenu()
	a.showSeq.Add(1)
	a.setWindowVisible(false)
	if a.ctx != nil {
		runtime.WindowHide(a.ctx)
	}
	platformHideToTray()
	go a.refreshTrayLightweight()
}

func (a *App) onDarwinWindowClosedToTray() {
	a.persistCurrentMainWindowGeometry()
	a.HideExtendCascadeMenu()
	a.showSeq.Add(1)
	a.setWindowVisible(false)
	go a.refreshTrayLightweight()
}

func (a *App) openDevicesTabFromTray() {
	a.ShowWindow()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "ldq:switch_tab", "remote")
	}
}

func (a *App) onTrayOpenFiles(paths []string) {
	cleaned := normalizeDockOpenPaths(paths)
	a.ShowWindow()
	if len(cleaned) == 0 {
		return
	}
	a.dockOpenMu.Lock()
	a.pendingDockOpenFiles = cleaned
	a.dockOpenMu.Unlock()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "ldq:switch_tab", "remote")
		runtime.EventsEmit(a.ctx, "ldq:dock-open-files", append([]string(nil), cleaned...))
	}
}

// ConsumePendingDockOpenFiles returns and clears files dropped onto the macOS Dock icon before UI bootstrap.
func (a *App) ConsumePendingDockOpenFiles() []string {
	a.dockOpenMu.Lock()
	defer a.dockOpenMu.Unlock()
	if len(a.pendingDockOpenFiles) == 0 {
		return nil
	}
	out := append([]string(nil), a.pendingDockOpenFiles...)
	a.pendingDockOpenFiles = nil
	return out
}

// ClearPendingDockOpenFiles discards any buffered macOS Dock dropped paths once handled or canceled in UI.
func (a *App) ClearPendingDockOpenFiles() {
	a.dockOpenMu.Lock()
	a.pendingDockOpenFiles = nil
	a.dockOpenMu.Unlock()
}

func (a *App) controlServiceFromTray(action string) {
	if _, err := a.ControlService(action); err != nil {
		a.emitTrayToast(fmt.Sprintf("操作失败：%v", err), true)
	} else {
		switch action {
		case "start":
			a.emitTrayToast("后台被控服务已启动", false)
		case "stop":
			a.emitTrayToast("后台被控服务已停止", false)
		case "restart_host":
			a.emitTrayToast("后台被控服务已重启", false)
		}
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "ldq:dashboard-refresh", true)
		}
	}
	a.refreshTrayLightweight()
}

func (a *App) toggleDesktopAutostartFromTray(want bool) {
	if actual, err := a.SetAutostart(want); err != nil {
		a.emitTrayToast(fmt.Sprintf("切换控制台开机自启失败：%v", err), true)
	} else {
		a.emitTrayToast(map[bool]string{true: "已开启控制台开机自启", false: "已关闭控制台开机自启"}[actual], false)
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "ldq:dashboard-refresh", true)
		}
	}
	a.refreshTrayLightweight()
}

func (a *App) toggleServiceAutostartFromTray(want bool) {
	if _, err := a.SetServiceAutostart(want); err != nil {
		a.emitTrayToast(fmt.Sprintf("切换后台服务开机自启失败：%v", err), true)
	} else {
		a.emitTrayToast(map[bool]string{true: "已开启后台服务开机自启", false: "已关闭后台服务开机自启"}[want], false)
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "ldq:dashboard-refresh", true)
		}
	}
	a.refreshTrayLightweight()
}

func (a *App) emitTrayToast(msg string, isErr bool) {
	if a.ctx != nil && strings.TrimSpace(msg) != "" {
		runtime.EventsEmit(a.ctx, "ldq:tray-toast", map[string]any{
			"message": msg,
			"isError": isErr,
		})
	}
}

func (a *App) QuitAll() {
	a.quitting.Store(true)
	_ = a.runTunnelServiceVerb("stop")
	a.QuitApp()
}

func (a *App) QuitApp() {
	a.persistCurrentMainWindowGeometry()
	a.quitting.Store(true)
	if a.extendCascade != nil {
		a.extendCascade.Close()
		a.extendCascade = nil
	}
	a.closeDesktopCLIBridge()
	a.closeTerminalBridge()
	_, _ = a.DisconnectRemoteClient()
	_, _ = a.DisconnectRemoteFileTransfer()
	a.teardownAllQuickSendSessions()
	a.closeLocalFileSourceBridge()
	a.shutdownDesktopMounts()
	a.shutdownStandalonePortForwards()
	a.CloseAllSharedTunnels()
	if a.tray != nil {
		a.tray.Close()
		a.tray = nil
	}
	if a.ctx != nil {
		runtime.Quit(a.ctx)
	}
}

// UninstallApp triggers macOS in-app complete uninstallation and quits the desktop UI cleanly.
func (a *App) UninstallApp(purgeData bool) error {
	execFn := a.uninstallExec
	if execFn == nil {
		if stdruntime.GOOS != "darwin" {
			return errors.New("当前仅支持 macOS 应用内一键卸载")
		}
		execFn = launchDarwinAppUninstaller
	}
	if err := execFn(purgeData); err != nil {
		return err
	}
	if a.uninstallExec == nil {
		go func() {
			time.Sleep(250 * time.Millisecond)
			a.QuitApp()
		}()
	}
	return nil
}

func (a *App) GetDashboard() (DashboardSnapshot, error) {
	return a.collectSnapshot(false)
}

func (a *App) RefreshDashboardFull() (DashboardSnapshot, error) {
	return a.collectSnapshot(true)
}

func (a *App) collectSnapshot(forceVDD bool) (DashboardSnapshot, error) {
	svcInfo, _ := tunnel.QueryServiceStatus()
	svcRunning := strings.Contains(svcInfo.State, "Running") || strings.Contains(svcInfo.State, "运行中")

	snap := DashboardSnapshot{
		AppVersion:        appVersion,
		ServiceInstalled:  svcInfo.Installed,
		ServiceRunning:    svcRunning,
		ServiceState:      svcInfo.State,
		ServiceStartType:  svcInfo.StartType,
		ServiceBinaryPath: svcInfo.BinaryPath,
		LogPath:           svcInfo.LogPath,
		IsAdmin:           IsProcessElevated(),
		TunnelExePath:     a.cachedTunnelBinaryPath(),
	}
	snap.HostOS = stdruntime.GOOS
	snap.HostArch = stdruntime.GOARCH
	snap.TunnelExeFound = snap.TunnelExePath != ""

	// Try fast local Named Pipe RPC (admin pipe first, then read-only status pipe fallback).
	pipeCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	pipeReply, pipeErr := a.callStatusPipe(pipeCtx, 120)
	cancel()

	if pipeErr == nil && pipeReply.OK && pipeReply.Status != nil {
		st := pipeReply.Status
		a.updateLocalIncomingHostState(st.ActiveControllers, st.AuthorizedClients)
		snap.PipeConnected = true
		snap.ServiceRunning = st.ServiceRunning
		snap.HostRunning = st.HostRunning
		snap.ActiveSessionID = st.ActiveSessionID
		snap.HostName = st.HostName
		snap.StateDir = st.StateDir
		snap.ConfigPath = st.ConfigPath
		if st.LogPath != "" {
			snap.LogPath = st.LogPath
		}
		snap.HostFingerprint = st.HostFingerprint
		snap.HostShortFP = st.HostShortFP
		snap.Config = st.Config
		snap.TokenConfigured = st.TokenConfigured || strings.TrimSpace(st.Config.Token) != ""
		snap.ServerTokenConfigured = st.ServerTokenConfigured || strings.TrimSpace(st.Config.ServerToken) != "" || anyRelayTokenConfigured(st.Config.RelayServers)
		snap.SecretsRedacted = st.SecretsRedacted
		snap.AuthorizedClients = st.AuthorizedClients
		snap.Pairing = a.mergeCachedPairing(st.Pairing)
		snap.ExtendDisplay = st.ExtendDisplay
		snap.ActiveControllers = st.ActiveControllers
		snap.ActiveFilePeers = st.ActiveFilePeers
		snap.ActiveTerminalSessions = st.ActiveTerminalSessions
		snap.RemoteControlled = a.isHostRemoteControlled(st.RemoteControlled, st.ExtendDisplay)
		if snap.ExtendDisplay != nil && snap.RemoteControlled && !snap.ExtendDisplay.RemoteControlled {
			extCopy := *snap.ExtendDisplay
			extCopy.RemoteControlled = true
			snap.ExtendDisplay = &extCopy
		}
		snap.RecentLogs = st.RecentLogs
		if a.maybeConsumeBidirectionalPairing(snap.Pairing) {
			snap.BidirectionalPaired = true
		}
		if names := a.maybeConsumePendingUnpairs(st.PendingUnpairs, false, ""); len(names) > 0 {
			snap.PeerUnpairedNames = names
		}
		a.maybeConsumePeerPunchStrengths(snap.AuthorizedClients)
		go a.syncLocalClientFingerprintToServiceOnce()
		a.recordRedactedSecretFlags(st.SecretsRedacted, snap.TokenConfigured, snap.ServerTokenConfigured)
		a.recordRedactedRelayFlags(st.SecretsRedacted, snap.Config.RelayServers)
	} else {
		snap.RemoteControlled = a.isHostRemoteControlled(false, nil)
		// Graceful fallback against an older/stopped service or unconfigured host.
		cfg := tunnel.ResolveInstalledServiceConfig(svcInfo)
		snap.HostName = tunnel.DefaultHostDisplayName()
		snap.Config = cfg
		snap.TokenConfigured = strings.TrimSpace(cfg.Token) != ""
		snap.ServerTokenConfigured = strings.TrimSpace(cfg.ServerToken) != "" || anyRelayTokenConfigured(cfg.RelayServers)
		snap.StateDir = cfg.StateDir
		snap.ConfigPath = tunnel.ServiceConfigPath(cfg.StateDir)
		snap.AuthorizedClients = tunnel.BuildAuthorizedClientList(cfg)
		if cfg.StateDir != "" {
			if id, err := tunnel.LoadOrCreateIdentity(tunnel.HostIdentityFilePath(cfg.StateDir), "ldq-rdp-host-"+cfg.Room); err == nil {
				snap.HostFingerprint = id.Fingerprint
				snap.HostShortFP = tunnel.ShortFingerprint(id.Fingerprint)
			} else if tunnel.IsAccessDeniedError(err) {
				snap.SecretsRedacted = true
				snap.TokenConfigured = true
			}
		}
		if snap.LogPath != "" {
			if lines, err := tunnel.ReadLastLogLines(snap.LogPath, 120); err == nil {
				snap.RecentLogs = lines
			}
		}
		if names := a.maybeConsumePendingUnpairs(nil, true, snap.StateDir); len(names) > 0 {
			snap.PeerUnpairedNames = names
		}
		a.maybeConsumePeerPunchStrengths(snap.AuthorizedClients)
		a.recordRedactedSecretFlags(snap.SecretsRedacted, snap.TokenConfigured, snap.ServerTokenConfigured)
		a.recordRedactedRelayFlags(snap.SecretsRedacted, snap.Config.RelayServers)
	}

	tunnel.SetOverlayDiscoveryEnabled(!snap.Config.DisableOverlayDiscovery)
	a.storeServiceMeta(snap.StateDir, snap.Config.ServerAddr)
	if poolSt, poolErr := a.ensureRelayPoolBootstrapped(&snap.Config, snap.SecretsRedacted); poolErr == nil {
		snap.RelayPool = poolSt.Entries
		snap.HostRelayPoolIDs = poolSt.HostRelayIDs
		snap.DefaultPairRelayIDs = poolSt.DefaultPairIDs
		snap.HostSyncPending = poolSt.HostSyncPending
	} else {
		snap.RelayPool = []RelayPoolEntry{}
	}
	snap.NetworkInterfaces = a.queryBindableInterfacesCached(forceVDD)
	if auto, err := GetAutostartEnabled(); err == nil {
		snap.AutostartEnabled = auto
	}
	snap.ServiceAutostart = resolveServiceBootAutostart(snap.ServiceInstalled, snap.ServiceStartType, snap.Config)

	snap.VDDInstalled, snap.VDDDetail = a.queryVDDCached(forceVDD)
	if stdruntime.GOOS == "darwin" {
		perms := QueryMacPermissions()
		snap.MacPermissions = &perms
	} else if stdruntime.GOOS == "linux" {
		snap.LinuxSystemServiceInstalled = tunnel.IsLinuxSystemServiceInstalled()
	}
	a.syncTraySummary(snap)
	return snap, nil
}

func (a *App) cachedTunnelBinaryPath() string {
	if v, ok := a.tunnelExeCache.Load().(string); ok && v != "" {
		return v
	}
	resolved := FindTunnelBinaryPath()
	if resolved != "" {
		a.tunnelExeCache.Store(resolved)
	}
	return resolved
}

func (a *App) storeServiceMeta(stateDir, serverAddr string) {
	a.serviceMetaMu.Lock()
	a.serviceMeta = serviceMetaEntry{
		stateDir:   strings.TrimSpace(stateDir),
		serverAddr: strings.TrimSpace(serverAddr),
		checkedAt:  time.Now(),
	}
	a.serviceMetaMu.Unlock()
}

func (a *App) resolveServiceMeta() (stateDir, serverAddr string) {
	a.serviceMetaMu.Lock()
	cached := a.serviceMeta
	a.serviceMetaMu.Unlock()
	if !cached.checkedAt.IsZero() && time.Since(cached.checkedAt) < 15*time.Second && cached.stateDir != "" {
		return cached.stateDir, cached.serverAddr
	}

	pipeCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	pipeReply, pipeErr := a.callStatusPipe(pipeCtx, 1)
	cancel()

	if pipeErr == nil && pipeReply.OK && pipeReply.Status != nil {
		stateDir = strings.TrimSpace(pipeReply.Status.StateDir)
		serverAddr = strings.TrimSpace(pipeReply.Status.Config.ServerAddr)
	} else {
		svcInfo, _ := tunnel.QueryServiceStatus()
		cfg := tunnel.ResolveInstalledServiceConfig(svcInfo)
		stateDir = strings.TrimSpace(cfg.StateDir)
		serverAddr = strings.TrimSpace(cfg.ServerAddr)
	}
	a.storeServiceMeta(stateDir, serverAddr)
	return stateDir, serverAddr
}

func (a *App) queryBindableInterfacesCached(force bool) []tunnel.NetworkInterfaceInfo {
	a.nicCacheMu.Lock()
	cached := a.nicCache
	checkedAt := a.nicCacheAt
	a.nicCacheMu.Unlock()

	if !force && !checkedAt.IsZero() && time.Since(checkedAt) < 15*time.Second {
		return cached
	}
	ifaces, err := tunnel.ListBindableInterfaces()
	if err != nil {
		return cached
	}
	a.nicCacheMu.Lock()
	a.nicCache = ifaces
	a.nicCacheAt = time.Now()
	a.nicCacheMu.Unlock()
	return ifaces
}

func (a *App) queryVDDCached(force bool) (bool, string) {
	if !force && a.vddLoaded.Load() {
		if v, ok := a.vddCache.Load().(vddCacheEntry); ok && time.Since(v.checkedAt) < 2*time.Minute {
			return v.installed, v.detail
		}
	}
	installed, detail := tunnel.QueryParsecVDDStatus()
	a.vddCache.Store(vddCacheEntry{
		installed: installed,
		detail:    detail,
		checkedAt: time.Now(),
	})
	a.vddLoaded.Store(true)
	return installed, detail
}

func resolveServiceBootAutostart(installed bool, startType string, cfg tunnel.ServiceConfig) bool {
	if !installed {
		return false
	}
	if cfg.DisableBootAutostart {
		return false
	}
	if strings.Contains(startType, "手动") || strings.Contains(startType, "禁用") {
		return false
	}
	return true
}

func (a *App) hasActiveBuiltInViewer() bool {
	if a == nil {
		return false
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	for _, s := range a.activeClients {
		if s != nil && !s.closed && s.viewerBridge != nil {
			return true
		}
	}
	return false
}

func (a *App) FocusActiveRemoteViewer() bool {
	return a.FocusRemoteHost("")
}

func (a *App) maybeNotifyRemoteControlled(remoteControlled bool, controllers []tunnel.RemoteControllerInfo) {
	if a == nil {
		return
	}
	title, body, ok := a.controlNotifyTracker.evaluate(remoteControlled, controllers)
	if a.tray == nil || a.quitting.Load() {
		return
	}
	if !remoteControlled {
		a.tray.ClearNotification()
		return
	}
	if !ok {
		return
	}
	a.tray.ShowNotification(title, body)
}

func (a *App) syncTraySummary(snap DashboardSnapshot) {
	a.maybeNotifyRemoteControlled(snap.RemoteControlled, snap.ActiveControllers)
	if a.tray == nil {
		return
	}
	online := snap.ServiceRunning || (snap.PipeConnected && snap.HostRunning)
	var label, tip string
	switch {
	case snap.PipeConnected && snap.HostRunning:
		label = fmt.Sprintf("状态：运行中 · %s", snap.Config.Room)
		tip = "LDQ远程：运行中 (" + snap.Config.Room + ")"
	case snap.ServiceRunning:
		label = fmt.Sprintf("状态：运行中 (%s)", snap.Config.Room)
		tip = "LDQ远程：服务运行中"
	case snap.ServiceInstalled:
		label = "状态：服务已停止"
		tip = "LDQ远程：服务已停止"
	default:
		label = "状态：未安装后台服务"
		tip = "LDQ远程：未安装服务"
	}
	a.tray.UpdateState(TrayState{
		Online:           online,
		ServiceInstalled: snap.ServiceInstalled,
		ServiceRunning:   snap.ServiceRunning,
		HostRunning:      snap.HostRunning,
		RemoteControlled: snap.RemoteControlled,
		ActiveViewer:     a.hasActiveBuiltInViewer(),
		WindowVisible:    a.windowVisible.Load(),
		DesktopAutostart: snap.AutostartEnabled,
		ServiceAutostart: snap.ServiceAutostart,
		StatusLabel:      label,
		Tooltip:          tip,
	})
}

func (a *App) callStatusPipe(ctx context.Context, logLines int) (tunnel.PipeResponse, error) {
	req := tunnel.PipeRequest{
		Action:   tunnel.PipeActionGetStatus,
		LogLines: logLines,
	}
	resp, err := tunnel.CallControlPipe(ctx, a.pipeName, req)
	if err == nil {
		return resp, nil
	}
	if a.pipeName == tunnel.ControlPipeName && tunnel.StatusPipeName != "" {
		return tunnel.CallControlPipe(ctx, tunnel.StatusPipeName, req)
	}
	return tunnel.PipeResponse{}, err
}

func (a *App) callPairingStatusPipe(ctx context.Context) (tunnel.PipeResponse, error) {
	req := tunnel.PipeRequest{Action: tunnel.PipeActionGetPairing}
	resp, err := tunnel.CallControlPipe(ctx, a.pipeName, req)
	if err == nil {
		return resp, nil
	}
	if a.pipeName == tunnel.ControlPipeName && tunnel.StatusPipeName != "" {
		return tunnel.CallControlPipe(ctx, tunnel.StatusPipeName, req)
	}
	return tunnel.PipeResponse{}, err
}

func (a *App) callInteractivePipeAction(req tunnel.PipeRequest) (tunnel.PipeResponse, error) {
	return a.callInteractivePipeActionWithTimeout(req, 5*time.Second)
}

func (a *App) callInteractivePipeActionWithTimeout(req tunnel.PipeRequest, timeout time.Duration) (tunnel.PipeResponse, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	resp, err := tunnel.CallControlPipe(ctx, a.pipeName, req)
	if err == nil {
		return resp, nil
	}
	if a.pipeName == tunnel.ControlPipeName && tunnel.StatusPipeName != "" && tunnel.IsAccessDeniedError(err) {
		return tunnel.CallControlPipe(ctx, tunnel.StatusPipeName, req)
	}
	return tunnel.PipeResponse{}, err
}

func (a *App) OpenFileTransferForPeer(peerID string) {
	a.ShowWindow()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "open_file_transfer", map[string]any{
			"peerId": strings.TrimSpace(peerID),
		})
	}
}

var desktopRemoteSessionFn = isDesktopRemoteSession

func (a *App) isHostRemoteControlled(pipeRemoteControlled bool, ext *tunnel.ExtendDisplayStatusReply) bool {
	return pipeRemoteControlled || (ext != nil && ext.RemoteControlled) || desktopRemoteSessionFn()
}

func (a *App) GetExtendDisplayStatus() (tunnel.ExtendDisplayStatusReply, error) {
	resp, err := a.callInteractivePipeAction(tunnel.PipeRequest{Action: tunnel.PipeActionExtendStatus})
	if err != nil {
		return tunnel.ExtendDisplayStatusReply{}, err
	}
	if !resp.OK {
		return tunnel.ExtendDisplayStatusReply{}, fmt.Errorf("%s", resp.Error)
	}
	if resp.Extend != nil {
		ext := *resp.Extend
		ext.RemoteControlled = a.isHostRemoteControlled(false, &ext)
		return ext, nil
	}
	return tunnel.ExtendDisplayStatusReply{
		RemoteControlled: a.isHostRemoteControlled(false, nil),
		Placement:        "right",
	}, nil
}

func (a *App) ConnectExtendDisplay(fingerprint string, placement string) (tunnel.ExtendDisplayStatusReply, error) {
	if a.isHostRemoteControlled(false, nil) {
		return tunnel.ExtendDisplayStatusReply{}, errors.New(tunnel.ErrExtendBlockedByRemoteControl)
	}
	resp, err := a.callInteractivePipeAction(tunnel.PipeRequest{
		Action:          tunnel.PipeActionExtendConnect,
		Fingerprint:     fingerprint,
		ExtendPlacement: placement,
	})
	if err != nil {
		return tunnel.ExtendDisplayStatusReply{}, err
	}
	if !resp.OK {
		return tunnel.ExtendDisplayStatusReply{}, fmt.Errorf("%s", resp.Error)
	}
	if resp.Extend != nil {
		return *resp.Extend, nil
	}
	return tunnel.ExtendDisplayStatusReply{Placement: tunnel.NormalizeExtendPlacement(placement)}, nil
}

func (a *App) UpdateExtendDisplay(opts tunnel.ExtendDisplayOptions) (tunnel.ExtendDisplayStatusReply, error) {
	resp, err := a.callInteractivePipeAction(tunnel.PipeRequest{
		Action:          tunnel.PipeActionExtendUpdate,
		ExtendOptions:   &opts,
		ExtendPlacement: opts.Placement,
	})
	if err != nil {
		return tunnel.ExtendDisplayStatusReply{}, err
	}
	if !resp.OK {
		return tunnel.ExtendDisplayStatusReply{}, fmt.Errorf("%s", resp.Error)
	}
	if resp.Extend != nil {
		return *resp.Extend, nil
	}
	return tunnel.ExtendDisplayStatusReply{Placement: tunnel.NormalizeExtendPlacement(opts.Placement)}, nil
}

func (a *App) DisconnectExtendDisplay() (tunnel.ExtendDisplayStatusReply, error) {
	resp, err := a.callInteractivePipeAction(tunnel.PipeRequest{Action: tunnel.PipeActionExtendDisconnect})
	if err != nil {
		return tunnel.ExtendDisplayStatusReply{}, err
	}
	if !resp.OK {
		return tunnel.ExtendDisplayStatusReply{}, fmt.Errorf("%s", resp.Error)
	}
	if resp.Extend != nil {
		return *resp.Extend, nil
	}
	return tunnel.ExtendDisplayStatusReply{Placement: "right"}, nil
}

func (a *App) SyncExtendCascadeMenu(req ExtendCascadeMenuRequest) {
	if a.extendCascade != nil {
		a.extendCascade.Sync(req)
	}
}

func (a *App) HideExtendCascadeMenu() {
	if a.extendCascade != nil {
		a.extendCascade.Hide()
	}
}

func (a *App) KickLocalController(sessionID string) (DashboardSnapshot, error) {
	resp, err := a.callInteractivePipeAction(tunnel.PipeRequest{
		Action:    tunnel.PipeActionKickController,
		SessionID: strings.TrimSpace(sessionID),
	})
	if err != nil {
		return DashboardSnapshot{}, err
	}
	if !resp.OK {
		errMsg := strings.TrimSpace(resp.Error)
		if errMsg == "" {
			errMsg = "断开被控连接失败"
		}
		return DashboardSnapshot{}, fmt.Errorf("%s", errMsg)
	}
	return a.collectSnapshot(false)
}

func (a *App) KillLocalTerminalSession(sessionID string) (DashboardSnapshot, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "*"
	}
	resp, err := a.callInteractivePipeAction(tunnel.PipeRequest{
		Action:    tunnel.PipeActionTerminalKill,
		SessionID: sid,
	})
	if err != nil {
		return DashboardSnapshot{}, err
	}
	if !resp.OK {
		errMsg := strings.TrimSpace(resp.Error)
		if errMsg == "" {
			errMsg = "结束终端会话失败"
		}
		return DashboardSnapshot{}, fmt.Errorf("%s", errMsg)
	}
	return a.collectSnapshot(false)
}

func (a *App) RenameLocalTerminalSession(sessionID, title string) (DashboardSnapshot, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return DashboardSnapshot{}, fmt.Errorf("终端会话 ID 不能为空")
	}
	resp, err := a.callInteractivePipeAction(tunnel.PipeRequest{
		Action:    tunnel.PipeActionTerminalRename,
		SessionID: sid,
		Title:     strings.TrimSpace(title),
	})
	if err != nil {
		return DashboardSnapshot{}, err
	}
	if !resp.OK {
		errMsg := strings.TrimSpace(resp.Error)
		if errMsg == "" {
			errMsg = "重命名终端会话失败"
		}
		return DashboardSnapshot{}, fmt.Errorf("%s", errMsg)
	}
	return a.collectSnapshot(false)
}

func (a *App) ReorderLocalTerminalSessions(sessionIDs []string) (DashboardSnapshot, error) {
	if len(sessionIDs) == 0 {
		return a.collectSnapshot(false)
	}
	resp, err := a.callInteractivePipeAction(tunnel.PipeRequest{
		Action:     tunnel.PipeActionTerminalReorder,
		SessionIDs: sessionIDs,
	})
	if err != nil {
		return DashboardSnapshot{}, err
	}
	if !resp.OK {
		errMsg := strings.TrimSpace(resp.Error)
		if errMsg == "" {
			errMsg = "调整终端顺序失败"
		}
		return DashboardSnapshot{}, fmt.Errorf("%s", errMsg)
	}
	return a.collectSnapshot(false)
}

func resolveDesktopTermHostExe() (string, error) {
	if stdruntime.GOOS == "darwin" {
		var cands []string
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			dir := filepath.Dir(exe)
			cands = append(cands,
				filepath.Join(dir, "ldq-term-host"),
				filepath.Clean(filepath.Join(dir, "..", "Helpers", "ldq-term-host")),
			)
		}
		cands = append(cands,
			"/Library/Application Support/ldq-remote/bin/ldq-term-host",
			"/Applications/LDQ远程.app/Contents/Helpers/ldq-term-host",
		)
		for _, p := range cands {
			if st, sErr := os.Stat(p); sErr == nil && !st.IsDir() {
				return p, nil
			}
		}
		var stageRoots []string
		stageRoots = append(stageRoots, "/Library/Application Support/LDQRemote/term-host")
		if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
			stageRoots = append(stageRoots, filepath.Join(home, "Library", "Application Support", "LDQRemote", "term-host"))
		}
		for _, root := range stageRoots {
			if entries, rErr := os.ReadDir(root); rErr == nil {
				var bestPath string
				var bestTime int64
				for _, e := range entries {
					if !e.IsDir() {
						continue
					}
					p := filepath.Join(root, e.Name(), "ldq-term-host")
					if st, sErr := os.Stat(p); sErr == nil && !st.IsDir() {
						if mt := st.ModTime().UnixNano(); mt >= bestTime {
							bestTime = mt
							bestPath = p
						}
					}
				}
				if bestPath != "" {
					return bestPath, nil
				}
			}
		}
		return "", fmt.Errorf("未找到 ldq-term-host，请重新安装或更新本机组件")
	}

	if stdruntime.GOOS == "linux" {
		var cands []string
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			cands = append(cands, filepath.Join(filepath.Dir(exe), "ldq-term-host"))
		}
		cands = append(cands,
			"/opt/ldq-remote/bin/ldq-term-host",
			"/usr/local/bin/ldq-term-host",
			"/usr/bin/ldq-term-host",
		)
		for _, p := range cands {
			if st, sErr := os.Stat(p); sErr == nil && !st.IsDir() {
				return p, nil
			}
		}
		return "", fmt.Errorf("未找到 ldq-term-host，请确认它与 ldq-remote 位于同一目录")
	}

	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cand := filepath.Join(filepath.Dir(exe), "ldq-term-host.exe")
	if st, sErr := os.Stat(cand); sErr == nil && !st.IsDir() {
		return cand, nil
	}
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		root := filepath.Join(pd, "LDQRemote", "term-host")
		if entries, rErr := os.ReadDir(root); rErr == nil {
			var bestPath string
			var bestTime int64
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				p := filepath.Join(root, e.Name(), "ldq-term-host.exe")
				if st, sErr := os.Stat(p); sErr == nil && !st.IsDir() {
					if mt := st.ModTime().UnixNano(); mt >= bestTime {
						bestTime = mt
						bestPath = p
					}
				}
			}
			if bestPath != "" {
				return bestPath, nil
			}
		}
	}
	return "", fmt.Errorf("未找到 ldq-term-host.exe，请重新安装或更新本机组件")
}

func escapePosixSingleQuoted(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func escapeAppleScriptString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func (a *App) OpenLocalTerminalWindow(focusSessionID string) error {
	sid := strings.TrimSpace(focusSessionID)
	if stdruntime.GOOS != "windows" && stdruntime.GOOS != "darwin" && stdruntime.GOOS != "linux" {
		return fmt.Errorf("当前平台暂不支持原生本机终端窗口")
	}
	// On macOS, a non-root ldq-term-viewer cannot dial root-owned session sockets; fall back to Terminal.app with sudo.
	if stdruntime.GOOS == "darwin" && sid != "" && os.Geteuid() != 0 {
		if snap, sErr := a.collectSnapshot(false); sErr == nil {
			for _, ts := range snap.ActiveTerminalSessions {
				if ts.SessionID == sid && ts.Elevated {
					return a.OpenLocalTerminalSessionInHost(sid, ts.Title)
				}
			}
		}
	}
	viewerExe := FindTermViewerBinaryPath()
	if viewerExe == "" {
		if sid != "" {
			return a.OpenLocalTerminalSessionInHost(sid, "")
		}
		if stdruntime.GOOS == "darwin" || stdruntime.GOOS == "linux" {
			return fmt.Errorf("未找到原生终端程序 ldq-term-viewer，请重新安装或更新客户端")
		}
		return fmt.Errorf("未找到原生终端程序 ldq-term-viewer.exe，请重新安装或更新客户端")
	}
	theme := "dark"
	if a.ResolveEffectiveIsLightTheme(a.GetUITheme()) {
		theme = "light"
	}
	args := []string{"--local", "--theme", theme}
	if sid != "" {
		args = append(args, "--focus-session", sid)
	}
	cmd := exec.Command(viewerExe, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动本机终端窗口失败: %w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

func (a *App) OpenLocalTerminalSession(sessionID, title string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return fmt.Errorf("终端会话 ID 不能为空")
	}
	if FindTermViewerBinaryPath() != "" {
		return a.OpenLocalTerminalWindow(sid)
	}
	return a.OpenLocalTerminalSessionInHost(sid, title)
}

func (a *App) OpenLocalTerminalSessionInHost(sessionID, title string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return fmt.Errorf("终端会话 ID 不能为空")
	}
	termExe, err := resolveDesktopTermHostExe()
	if err != nil {
		return err
	}
	if stdruntime.GOOS == "darwin" {
		shellCmd := escapePosixSingleQuoted(termExe) + " attach " + escapePosixSingleQuoted(sid)
		if snap, sErr := a.collectSnapshot(false); sErr == nil {
			for _, ts := range snap.ActiveTerminalSessions {
				if ts.SessionID == sid && ts.Elevated && os.Geteuid() != 0 {
					shellCmd = "sudo " + shellCmd
					break
				}
			}
		}
		script := fmt.Sprintf(`tell application "Terminal"
activate
do script "%s"
end tell`, escapeAppleScriptString(shellCmd))
		return exec.Command("/usr/bin/osascript", "-e", script).Start()
	}
	if stdruntime.GOOS == "linux" {
		attachCmd := escapePosixSingleQuoted(termExe) + " attach " + escapePosixSingleQuoted(sid)
		for _, cand := range []struct {
			bin  string
			args []string
		}{
			{"gnome-terminal", []string{"--", "sh", "-c", attachCmd}},
			{"konsole", []string{"-e", "sh", "-c", attachCmd}},
			{"xfce4-terminal", []string{"-e", "sh -c " + escapePosixSingleQuoted(attachCmd)}},
			{"x-terminal-emulator", []string{"-e", "sh", "-c", attachCmd}},
			{"xterm", []string{"-e", "sh", "-c", attachCmd}},
		} {
			if binPath, lErr := exec.LookPath(cand.bin); lErr == nil && binPath != "" {
				if err := exec.Command(binPath, cand.args...).Start(); err == nil {
					return nil
				}
			}
		}
		return fmt.Errorf("未找到可用的系统终端模拟器")
	}
	if stdruntime.GOOS != "windows" {
		return fmt.Errorf("当前平台暂不支持打开本机终端接管")
	}
	tabTitle := strings.TrimSpace(title)
	if tabTitle == "" {
		tabTitle = "LDQ远程终端"
	}
	if wt, wErr := exec.LookPath("wt.exe"); wErr == nil && wt != "" {
		cmd := exec.Command(wt, "new-tab", "--title", tabTitle, termExe, "attach", sid)
		if err := cmd.Start(); err == nil {
			return nil
		}
	}
	cmd := exec.Command("cmd.exe", "/c", "start", tabTitle, termExe, "attach", sid)
	return cmd.Start()
}

func (a *App) InstallWindowsTerminalProfile() error {
	if stdruntime.GOOS != "windows" {
		return fmt.Errorf("仅 Windows 支持写入 Windows Terminal 配置")
	}
	termExe, err := resolveDesktopTermHostExe()
	if err != nil {
		return err
	}
	out, err := exec.Command(termExe, "install-wt-profile").CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func anyRelayTokenConfigured(entries []tunnel.RelayServerEntry) bool {
	for _, e := range entries {
		if e.TokenConfigured || strings.TrimSpace(e.Token) != "" {
			return true
		}
	}
	return false
}

func (a *App) recordRedactedSecretFlags(redacted, tokSet, srvTokSet bool) {
	a.secretMaskMu.Lock()
	a.lastSecretsRedacted = redacted
	a.lastRedactedTokenSet = tokSet
	a.lastRedactedServerTokenSet = srvTokSet
	a.secretMaskMu.Unlock()
}

func (a *App) recordRedactedRelayFlags(redacted bool, entries []tunnel.RelayServerEntry) {
	a.secretMaskMu.Lock()
	if !redacted {
		a.lastRedactedRelayMap = nil
		a.secretMaskMu.Unlock()
		return
	}
	m := make(map[string]bool, len(entries))
	for _, e := range entries {
		if !e.TokenConfigured && strings.TrimSpace(e.Token) == "" {
			continue
		}
		if norm := tunnel.MergeJNIServerAddr(e.Addr, 34880); norm != "" {
			for _, part := range strings.Split(norm, ",") {
				if p := strings.TrimSpace(part); p != "" {
					m[p] = true
				}
			}
		}
	}
	a.lastRedactedRelayMap = m
	a.secretMaskMu.Unlock()
}

func (a *App) resolvePreserveEmptyFlags(cfg tunnel.ServiceConfig) (preserveTok, preserveSrvTok bool) {
	a.secretMaskMu.Lock()
	redacted := a.lastSecretsRedacted
	tokSet := a.lastRedactedTokenSet
	srvTokSet := a.lastRedactedServerTokenSet
	a.secretMaskMu.Unlock()
	if !redacted {
		return false, false
	}
	preserveTok = tokSet && strings.TrimSpace(cfg.Token) == ""
	preserveSrvTok = srvTokSet && strings.TrimSpace(cfg.ServerToken) == "" && len(cfg.RelayServers) == 0
	return preserveTok, preserveSrvTok
}

func (a *App) resolvePreserveEmptyRelayAddrs(cfg tunnel.ServiceConfig) []string {
	if len(cfg.RelayServers) == 0 {
		return nil
	}
	a.secretMaskMu.Lock()
	redacted := a.lastSecretsRedacted
	srvTokSet := a.lastRedactedServerTokenSet
	relayMap := make(map[string]bool, len(a.lastRedactedRelayMap))
	for k, v := range a.lastRedactedRelayMap {
		relayMap[k] = v
	}
	a.secretMaskMu.Unlock()
	if !redacted {
		return nil
	}
	var preserve []string
	for _, e := range cfg.RelayServers {
		if strings.TrimSpace(e.Token) != "" {
			continue
		}
		if !e.TokenConfigured {
			continue
		}
		norm := tunnel.MergeJNIServerAddr(e.Addr, 34880)
		for _, part := range strings.Split(norm, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			if relayMap[p] || (len(relayMap) == 0 && srvTokSet) {
				preserve = append(preserve, p)
			}
		}
	}
	return preserve
}

func (a *App) cachePairingStatus(st *tunnel.PairingStatusReply, qrDataURL string) {
	a.cachedPairMu.Lock()
	defer a.cachedPairMu.Unlock()
	if st == nil || !st.Active || st.Consumed {
		a.cachedPairing = nil
		a.cachedPairQR = ""
		return
	}
	cp := *st
	a.cachedPairing = &cp
	if qrDataURL != "" {
		a.cachedPairQR = qrDataURL
	}
}

func (a *App) mergeCachedPairing(st *tunnel.PairingStatusReply) *tunnel.PairingStatusReply {
	if st == nil {
		return nil
	}
	cp := *st
	a.cachedPairMu.Lock()
	defer a.cachedPairMu.Unlock()
	if !cp.Active || cp.Consumed {
		a.cachedPairing = nil
		a.cachedPairQR = ""
		return &cp
	}
	if cp.PinCode == "" && a.cachedPairing != nil && a.cachedPairing.Active {
		cp.PinCode = a.cachedPairing.PinCode
		cp.FormattedPinCode = a.cachedPairing.FormattedPinCode
		cp.URI = a.cachedPairing.URI
	}
	return &cp
}

func (a *App) cachedQRDataURLFor(st tunnel.PairingStatusReply) string {
	if !st.Active || st.Consumed {
		return ""
	}
	if st.URI != "" {
		return encodeQRDataURL(st.URI)
	}
	a.cachedPairMu.Lock()
	defer a.cachedPairMu.Unlock()
	return a.cachedPairQR
}

func (a *App) usesCustomTestPipe() bool {
	return a.pipeName != "" && a.pipeName != tunnel.ControlPipeName
}

func (a *App) execAdminPipeAction(req tunnel.PipeRequest) (tunnel.PipeResponse, error) {
	return a.execAdminPipeActionWithTimeout(req, 5*time.Second)
}

func (a *App) execAdminPipeActionWithTimeout(req tunnel.PipeRequest, timeout time.Duration) (tunnel.PipeResponse, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	resp, err := tunnel.CallControlPipe(ctx, a.pipeName, req)
	if err == nil {
		return resp, nil
	}
	if a.pipeName != tunnel.ControlPipeName || !tunnel.IsAccessDeniedError(err) || IsProcessElevated() {
		return tunnel.PipeResponse{}, err
	}
	return a.runElevatedPipeCtl(req, timeout)
}

func (a *App) runElevatedPipeCtl(req tunnel.PipeRequest, timeout time.Duration) (tunnel.PipeResponse, error) {
	svcExe := FindTunnelBinaryPath()
	if svcExe == "" {
		return tunnel.PipeResponse{}, fmt.Errorf("未找到后台服务程序 %s", serviceBinaryNameForOS(stdruntime.GOOS))
	}
	reqFile, err := os.CreateTemp("", "ldq-ctl-req-*.json")
	if err != nil {
		return tunnel.PipeResponse{}, err
	}
	reqPath := reqFile.Name()
	_ = reqFile.Close()
	defer os.Remove(reqPath)

	respFile, err := os.CreateTemp("", "ldq-ctl-resp-*.json")
	if err != nil {
		return tunnel.PipeResponse{}, err
	}
	respPath := respFile.Name()
	_ = respFile.Close()
	defer os.Remove(respPath)

	rawReq, err := json.Marshal(req)
	if err != nil {
		return tunnel.PipeResponse{}, err
	}
	if err := os.WriteFile(reqPath, rawReq, 0o600); err != nil {
		return tunnel.PipeResponse{}, err
	}

	timeoutMs := int(timeout.Milliseconds())
	if timeoutMs < 10000 {
		timeoutMs = 10000
	} else if timeoutMs > 60000 {
		timeoutMs = 60000
	}
	_, runErr := RunElevatedCommand(svcExe, []string{
		"service", "ctl",
		"-req-file", reqPath,
		"-resp-file", respPath,
		"-timeout-ms", strconv.Itoa(timeoutMs),
	})
	if rawResp, rErr := os.ReadFile(respPath); rErr == nil && len(bytes.TrimSpace(rawResp)) > 0 {
		var resp tunnel.PipeResponse
		if json.Unmarshal(rawResp, &resp) == nil {
			if runErr == nil || !resp.OK {
				return resp, nil
			}
		}
	}
	if runErr != nil {
		return tunnel.PipeResponse{}, runErr
	}
	return tunnel.PipeResponse{OK: true}, nil
}

func (a *App) ApplyConfig(cfg tunnel.ServiceConfig) (ApplyResult, error) {
	norm, err := cfg.Normalized()
	if err != nil {
		return ApplyResult{}, err
	}

	preserveTok, preserveSrvTok := a.resolvePreserveEmptyFlags(cfg)
	preserveRelays := a.resolvePreserveEmptyRelayAddrs(cfg)
	if len(preserveRelays) > 0 && len(norm.RelayServers) > 0 {
		preserveSet := make(map[string]bool, len(preserveRelays))
		for _, p := range preserveRelays {
			preserveSet[p] = true
		}
		for i := range norm.RelayServers {
			if strings.TrimSpace(norm.RelayServers[i].Token) == "" && preserveSet[norm.RelayServers[i].Addr] {
				norm.RelayServers[i].TokenConfigured = true
			}
		}
	}

	resp, pipeErr := a.execAdminPipeAction(tunnel.PipeRequest{
		Action:                   tunnel.PipeActionApplyConfig,
		Config:                   &norm,
		PreserveEmptyToken:       preserveTok,
		PreserveEmptyServerToken: preserveSrvTok,
		PreserveEmptyRelayAddrs:  preserveRelays,
	})
	if pipeErr == nil {
		if !resp.OK {
			return ApplyResult{}, fmt.Errorf("%s", resp.Error)
		}
		snap, _ := a.collectSnapshot(false)
		return ApplyResult{
			Method:   "pipe",
			Message:  "已保存并更新服务配置",
			Snapshot: snap,
		}, nil
	}
	if a.usesCustomTestPipe() {
		return ApplyResult{}, pipeErr
	}

	// Write protected config directly only when privileged, otherwise hand off over temp file to elevated service helper.
	if err := a.runServiceInstallWithApplyPayload(norm, preserveTok, preserveSrvTok, preserveRelays); err != nil {
		return ApplyResult{}, err
	}
	snap, _ := a.collectSnapshot(true)
	return ApplyResult{
		Method:   "service_install",
		Message:  serviceApplySuccessMessage(stdruntime.GOOS),
		Snapshot: snap,
	}, nil
}

func (a *App) runServiceInstallWithApplyPayload(cfg tunnel.ServiceConfig, preserveTok, preserveSrvTok bool, preserveRelays []string) error {
	return a.runServiceInstallWithApplyPayloadMode(cfg, preserveTok, preserveSrvTok, preserveRelays, false)
}

func (a *App) runServiceInstallWithApplyPayloadMode(cfg tunnel.ServiceConfig, preserveTok, preserveSrvTok bool, preserveRelays []string, forceReinstall bool) error {
	svcExe := FindTunnelBinaryPath()
	if svcExe == "" {
		return missingServiceBinaryError(stdruntime.GOOS, stdruntime.GOARCH)
	}
	a.tunnelExeCache.Store(svcExe)
	if stdruntime.GOOS == "darwin" || stdruntime.GOOS == "linux" {
		if strings.TrimSpace(cfg.DefaultLoginUser) == "" {
			cfg.DefaultLoginUser = currentHostUserShortName()
		}
		if strings.TrimSpace(cfg.StateDir) == "" {
			cfg.StateDir = tunnel.DefaultStateDir()
		}
	}
	if stdruntime.GOOS == "darwin" {
		if strings.TrimSpace(cfg.DarwinAppExeDir) == "" {
			if selfExe, err := os.Executable(); err == nil {
				if resolved, rErr := filepath.EvalSymlinks(selfExe); rErr == nil && strings.TrimSpace(resolved) != "" {
					selfExe = resolved
				}
				cfg.DarwinAppExeDir = filepath.Dir(selfExe)
			}
		}
	}
	if IsProcessElevated() {
		if preserveTok || preserveSrvTok || len(preserveRelays) > 0 {
			info, _ := tunnel.QueryServiceStatus()
			existing := tunnel.ResolveInstalledServiceConfig(info)
			tunnel.PreserveRedactedConfigSecrets(&cfg, existing, preserveTok, preserveSrvTok, preserveRelays)
		}
		normCfg, normErr := cfg.Normalized()
		if normErr != nil {
			return normErr
		}
		opts := normCfg.ToInstallOptions(true)
		opts.ServiceExePath = svcExe
		_, err := tunnel.InstallService(opts)
		return err
	}
	// On Linux, if the user already runs a user-level systemd service and isn't explicitly
	// requesting system-service upgrade (forceReinstall), update it in-process without prompting pkexec.
	if stdruntime.GOOS == "linux" && !forceReinstall && !tunnel.IsLinuxSystemServiceInstalled() {
		if info, qErr := tunnel.QueryServiceStatus(); qErr == nil && info.Installed {
			if preserveTok || preserveSrvTok || len(preserveRelays) > 0 {
				existing := tunnel.ResolveInstalledServiceConfig(info)
				tunnel.PreserveRedactedConfigSecrets(&cfg, existing, preserveTok, preserveSrvTok, preserveRelays)
			}
			normCfg, normErr := cfg.Normalized()
			if normErr != nil {
				return normErr
			}
			opts := normCfg.ToInstallOptions(true)
			opts.ServiceExePath = svcExe
			opts.UserAgentOnly = true
			_, err := tunnel.InstallService(opts)
			return err
		}
	}
	payload := struct {
		Config                   tunnel.ServiceConfig `json:"config"`
		PreserveEmptyToken       bool                 `json:"preserveEmptyToken,omitempty"`
		PreserveEmptyServerToken bool                 `json:"preserveEmptyServerToken,omitempty"`
		PreserveEmptyRelayAddrs  []string             `json:"preserveEmptyRelayAddrs,omitempty"`
	}{
		Config:                   cfg,
		PreserveEmptyToken:       preserveTok,
		PreserveEmptyServerToken: preserveSrvTok,
		PreserveEmptyRelayAddrs:  preserveRelays,
	}
	tmpFile, err := os.CreateTemp("", "ldq-apply-cfg-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmpPath, raw, 0o600); err != nil {
		return err
	}
	args := []string{"service", "apply-file", "-file", tmpPath, "-install=true"}
	if forceReinstall {
		args = append(args, "-force-reinstall=true")
	}
	_, err = RunElevatedCommand(svcExe, args)
	return err
}

func (a *App) runServiceInstallWithCfg(cfg tunnel.ServiceConfig) error {
	return a.runServiceInstallWithApplyPayload(cfg, false, false, nil)
}

func (a *App) ControlService(action string) (DashboardSnapshot, error) {
	switch action {
	case "restart_host":
		resp, err := a.execAdminPipeAction(tunnel.PipeRequest{Action: tunnel.PipeActionRestartHost})
		if err == nil {
			if !resp.OK {
				return DashboardSnapshot{}, fmt.Errorf("%s", resp.Error)
			}
			return a.collectSnapshot(false)
		}
		if a.usesCustomTestPipe() {
			return DashboardSnapshot{}, err
		}
		if err := a.runTunnelServiceVerb("restart"); err != nil {
			return DashboardSnapshot{}, err
		}
		return a.collectSnapshot(false)

	case "restore_displays":
		_, _ = a.DisconnectExtendDisplay()
		resp, err := a.execAdminPipeAction(tunnel.PipeRequest{Action: tunnel.PipeActionRestoreDisplays})
		if err == nil {
			if !resp.OK {
				return DashboardSnapshot{}, fmt.Errorf("%s", resp.Error)
			}
			return a.collectSnapshot(false)
		}
		if a.usesCustomTestPipe() {
			return DashboardSnapshot{}, err
		}
		if err := tunnel.RestorePhysicalDisplaysViaStreamer(); err != nil {
			return DashboardSnapshot{}, err
		}
		return a.collectSnapshot(false)

	case "upgrade_system_daemon":
		return a.upgradeOrRepairSystemDaemon()

	case "start":
		if !a.usesCustomTestPipe() {
			if info, qErr := tunnel.QueryServiceStatus(); qErr == nil && !info.Installed {
				return a.autoInstallAndStartService()
			}
		}
		if err := a.runTunnelServiceVerb(action); err != nil {
			return DashboardSnapshot{}, err
		}
		return a.collectSnapshot(false)

	case "stop", "restart":
		if err := a.runTunnelServiceVerb(action); err != nil {
			return DashboardSnapshot{}, err
		}
		return a.collectSnapshot(false)

	case "install_vdd":
		if stdruntime.GOOS != "windows" {
			return DashboardSnapshot{}, errors.New("仅 Windows 支持安装虚拟显示器驱动")
		}
		if IsProcessElevated() {
			if err := tunnel.InstallVDD(); err != nil {
				return DashboardSnapshot{}, err
			}
		} else {
			svcExe := FindTunnelBinaryPath()
			if svcExe == "" {
				return DashboardSnapshot{}, missingServiceBinaryError(stdruntime.GOOS, stdruntime.GOARCH)
			}
			if rc, err := RunElevatedCommand(svcExe, []string{"vdd", "install"}); err != nil {
				if rc == tunnel.VddExitRebootRequired {
					return DashboardSnapshot{}, fmt.Errorf("%w (退出码 %d)", tunnel.ErrVddRebootRequired, rc)
				}
				return DashboardSnapshot{}, err
			}
		}
		return a.collectSnapshot(true)

	default:
		return DashboardSnapshot{}, fmt.Errorf("未知操作: %s", action)
	}
}

func (a *App) upgradeOrRepairSystemDaemon() (DashboardSnapshot, error) {
	if stdruntime.GOOS != "darwin" && stdruntime.GOOS != "linux" {
		return DashboardSnapshot{}, errors.New("仅 macOS 和 Linux 支持系统级后台服务升级")
	}
	snap, err := a.collectSnapshot(false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	cfg := snap.Config
	if strings.TrimSpace(cfg.ServerAddr) == "" {
		return DashboardSnapshot{}, errors.New("请先保存一次服务器与房间配置，再安装系统级后台服务")
	}
	preserveTok, preserveSrvTok := a.resolvePreserveEmptyFlags(cfg)
	preserveRelays := a.resolvePreserveEmptyRelayAddrs(cfg)
	if err := a.runServiceInstallWithApplyPayloadMode(cfg, preserveTok, preserveSrvTok, preserveRelays, true); err != nil {
		return DashboardSnapshot{}, err
	}
	return a.collectSnapshot(false)
}

func (a *App) runTunnelServiceVerb(verb string) error {
	if verb == "start" || verb == "restart" {
		if stdruntime.GOOS == "darwin" && QueryMacPermissions().SystemDaemonNeedsRepair {
			_, err := a.upgradeOrRepairSystemDaemon()
			return err
		}
		if info, qErr := tunnel.QueryServiceStatus(); qErr == nil && info.Installed && serviceBinaryNeedsRepair(info.BinaryPath) {
			if repairedCfg, ok := buildRepairServiceConfig(info); ok {
				return a.runServiceInstallWithCfg(repairedCfg)
			}
		}
	}
	if IsProcessElevated() || (stdruntime.GOOS == "linux" && !tunnel.IsLinuxSystemServiceInstalled()) {
		switch verb {
		case "start":
			_, err := tunnel.StartInstalledService()
			return err
		case "stop":
			return tunnel.StopInstalledService()
		case "restart":
			_, err := tunnel.RestartInstalledService()
			return err
		}
	}
	_, err := RunElevatedCommand(FindTunnelBinaryPath(), []string{"service", verb})
	return err
}

func serviceBinaryNeedsRepair(binaryPath string) bool {
	exe := tunnel.ExtractServiceBinaryExe(binaryPath)
	if exe == "" || tunnel.IsDesktopGUIBinaryName(exe) {
		return true
	}
	st, err := os.Stat(exe)
	return err != nil || st.IsDir()
}

func buildRepairServiceConfig(info tunnel.ServiceStatusInfo) (tunnel.ServiceConfig, bool) {
	cfg := tunnel.ResolveInstalledServiceConfig(info)
	if strings.TrimSpace(cfg.ServerAddr) == "" {
		return tunnel.ServiceConfig{}, false
	}
	if strings.Contains(info.StartType, "延迟") {
		cfg.DelayedAutoStart = true
	}
	return cfg, true
}

func (a *App) AddAllowClient(rawFP string) (DashboardSnapshot, error) {
	norm := tunnel.NormalizeFingerprint(rawFP)
	if len(norm) != 64 {
		return DashboardSnapshot{}, fmt.Errorf("请输入完整的 64 位 SHA-256 证书指纹（可带冒号/空格）")
	}
	snap, err := a.collectSnapshot(false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	cfg := snap.Config
	for _, existing := range cfg.AllowClients {
		if tunnel.NormalizeFingerprint(existing) == norm {
			return snap, nil
		}
	}
	cfg.AllowClients = append(cfg.AllowClients, norm)
	res, err := a.ApplyConfig(cfg)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	return res.Snapshot, nil
}

func (a *App) RemoveClient(rawFP string) (DashboardSnapshot, error) {
	norm := tunnel.NormalizeFingerprint(rawFP)
	if len(norm) != 64 {
		return DashboardSnapshot{}, fmt.Errorf("无效指纹")
	}

	resp, pipeErr := a.execAdminPipeAction(tunnel.PipeRequest{
		Action:      tunnel.PipeActionUnpinClient,
		Fingerprint: norm,
	})
	if pipeErr == nil {
		if !resp.OK {
			return DashboardSnapshot{}, fmt.Errorf("%s", resp.Error)
		}
		return a.collectSnapshot(false)
	}
	if tunnel.IsAccessDeniedError(pipeErr) {
		return DashboardSnapshot{}, pipeErr
	}

	snap, err := a.collectSnapshot(false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(snap.StateDir), nil)
	store.Unpin(norm)

	filtered := make([]string, 0, len(snap.Config.AllowClients))
	removedStatic := false
	for _, fp := range snap.Config.AllowClients {
		if tunnel.NormalizeFingerprint(fp) == norm {
			removedStatic = true
			continue
		}
		filtered = append(filtered, fp)
	}
	if removedStatic {
		snap.Config.AllowClients = filtered
		res, err := a.ApplyConfig(snap.Config)
		if err != nil {
			return DashboardSnapshot{}, err
		}
		return res.Snapshot, nil
	}
	return a.collectSnapshot(false)
}

func (a *App) RenameClient(rawFP, name string) (DashboardSnapshot, error) {
	return a.updateClientMetadata(rawFP, name, "", false)
}

func (a *App) SetClientControlAllowed(rawFP string, allowed bool) (DashboardSnapshot, error) {
	norm := tunnel.NormalizeFingerprint(rawFP)
	if len(norm) != 64 {
		return DashboardSnapshot{}, fmt.Errorf("无效指纹")
	}
	resp, pipeErr := a.execAdminPipeAction(tunnel.PipeRequest{
		Action:       tunnel.PipeActionSetClientControl,
		Fingerprint:  norm,
		AllowControl: allowed,
	})
	if pipeErr == nil {
		if !resp.OK {
			return DashboardSnapshot{}, fmt.Errorf("%s", resp.Error)
		}
		return a.collectSnapshot(false)
	}
	if tunnel.IsAccessDeniedError(pipeErr) {
		return DashboardSnapshot{}, pipeErr
	}
	snap, err := a.collectSnapshot(false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(snap.StateDir), snap.Config.AllowClients)
	if !store.SetControlAllowed(norm, allowed) {
		return DashboardSnapshot{}, fmt.Errorf("未找到对应配对设备")
	}
	return a.collectSnapshot(false)
}

func (a *App) SetClientIdleAccessAllowed(rawFP string, allowed bool) (DashboardSnapshot, error) {
	norm := tunnel.NormalizeFingerprint(rawFP)
	if len(norm) != 64 {
		return DashboardSnapshot{}, fmt.Errorf("无效指纹")
	}
	resp, pipeErr := a.execAdminPipeAction(tunnel.PipeRequest{
		Action:          tunnel.PipeActionSetClientIdleAccess,
		Fingerprint:     norm,
		AllowIdleAccess: allowed,
	})
	if pipeErr == nil {
		if !resp.OK {
			return DashboardSnapshot{}, fmt.Errorf("%s", resp.Error)
		}
		return a.collectSnapshot(false)
	}
	if tunnel.IsAccessDeniedError(pipeErr) {
		return DashboardSnapshot{}, pipeErr
	}
	snap, err := a.collectSnapshot(false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(snap.StateDir), snap.Config.AllowClients)
	if allowed && !store.IsControlAllowed(norm) {
		return DashboardSnapshot{}, fmt.Errorf("请先开启“允许该设备控制本机”")
	}
	if !store.SetIdleAccessAllowed(norm, allowed) {
		return DashboardSnapshot{}, fmt.Errorf("未找到对应配对设备")
	}
	return a.collectSnapshot(false)
}

func (a *App) SetClientIdleTerminalAllowed(rawFP string, allowed bool) (DashboardSnapshot, error) {
	norm := tunnel.NormalizeFingerprint(rawFP)
	if len(norm) != 64 {
		return DashboardSnapshot{}, fmt.Errorf("无效指纹")
	}
	resp, pipeErr := a.execAdminPipeAction(tunnel.PipeRequest{
		Action:            tunnel.PipeActionSetClientIdleTerminal,
		Fingerprint:       norm,
		AllowIdleTerminal: allowed,
	})
	if pipeErr == nil {
		if !resp.OK {
			return DashboardSnapshot{}, fmt.Errorf("%s", resp.Error)
		}
		return a.collectSnapshot(false)
	}
	if tunnel.IsAccessDeniedError(pipeErr) {
		return DashboardSnapshot{}, pipeErr
	}
	snap, err := a.collectSnapshot(false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(snap.StateDir), snap.Config.AllowClients)
	if allowed && !store.IsControlAllowed(norm) {
		return DashboardSnapshot{}, fmt.Errorf("请先开启“允许该设备控制本机”")
	}
	if !store.SetIdleTerminalAllowed(norm, allowed) {
		return DashboardSnapshot{}, fmt.Errorf("未找到对应配对设备")
	}
	return a.collectSnapshot(false)
}

func (a *App) syncLocalClientFingerprintToServiceOnce() {
	if strings.TrimSpace(a.stateDirOverride) != "" {
		return
	}
	stateDir := a.resolveClientStateDir()
	localFP, _ := a.loadClientIdentityCached(stateDir)
	normFP := tunnel.NormalizeFingerprint(localFP)
	if len(normFP) != 64 {
		return
	}
	a.cachedPairMu.Lock()
	already := a.lastSyncedClientFP == normFP
	a.cachedPairMu.Unlock()
	if already {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	req := tunnel.PipeRequest{
		Action:            tunnel.PipeActionSyncLocalClientFP,
		ClientFingerprint: normFP,
	}
	resp, err := tunnel.CallControlPipe(ctx, a.pipeName, req)
	if err != nil && a.pipeName == tunnel.ControlPipeName && tunnel.StatusPipeName != "" {
		resp, err = tunnel.CallControlPipe(ctx, tunnel.StatusPipeName, req)
	}
	if err == nil && resp.OK {
		a.cachedPairMu.Lock()
		a.lastSyncedClientFP = normFP
		a.cachedPairMu.Unlock()
	}
}

func (a *App) maybeConsumePendingUnpairs(pipePending []tunnel.PendingUnpairRecord, fromOffline bool, stateDirHint string) []string {
	pending := pipePending
	localStoreDir := ""
	if fromOffline {
		if strings.TrimSpace(a.stateDirOverride) != "" {
			localStoreDir = a.stateDirOverride
		} else {
			localStoreDir = strings.TrimSpace(stateDirHint)
		}
		if localStoreDir != "" && len(pending) == 0 {
			pending = tunnel.LoadPendingUnpairs(localStoreDir)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	var removedNames []string
	seenNames := make(map[string]struct{}, len(pending))
	ackFPs := make([]string, 0, len(pending))
	var maxUnpairedMs int64

	for _, rec := range pending {
		cliFP := tunnel.NormalizeFingerprint(rec.ClientFingerprint)
		hostFP := tunnel.NormalizeFingerprint(rec.HostFingerprint)
		if len(cliFP) != 64 && len(hostFP) != 64 {
			continue
		}
		if len(cliFP) == 64 {
			ackFPs = append(ackFPs, cliFP)
		}
		if rec.UnpairedAtMs > maxUnpairedMs {
			maxUnpairedMs = rec.UnpairedAtMs
		}
		removed := a.applyPassiveUnpair(func(p RemoteHostProfile) bool {
			pCli := tunnel.NormalizeFingerprint(p.PeerClientFingerprint)
			pHost := tunnel.NormalizeFingerprint(p.PeerCertFingerprint)
			return (len(hostFP) == 64 && pHost == hostFP) || (len(cliFP) == 64 && pCli == cliFP)
		}, rec.UnpairedAtMs)
		for _, rp := range removed {
			name := strings.TrimSpace(rp.Name)
			if name == "" {
				name = strings.TrimSpace(rec.DeviceName)
			}
			if name == "" {
				name = firstNonEmptyStr(strings.TrimSpace(rp.TunnelRoom), "已配对设备")
			}
			if _, dup := seenNames[name]; !dup {
				seenNames[name] = struct{}{}
				removedNames = append(removedNames, name)
			}
		}
	}

	if len(ackFPs) > 0 {
		if fromOffline {
			if localStoreDir != "" && isDirWritableForClient(localStoreDir) {
				store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(localStoreDir), nil)
				_ = store.AckPendingUnpairs(ackFPs, maxUnpairedMs)
			}
		} else if strings.TrimSpace(a.pipeName) != "" {
			_, _ = a.callInteractivePipeActionWithTimeout(tunnel.PipeRequest{
				Action:          tunnel.PipeActionAckPendingUnpairs,
				Fingerprints:    ackFPs,
				MaxUnpairedAtMs: maxUnpairedMs,
			}, 1200*time.Millisecond)
		}
	}
	return removedNames
}

func (a *App) maybeConsumeBidirectionalPairing(st *tunnel.PairingStatusReply) bool {
	if st == nil || !st.Consumed || st.PairedPeerHost == nil {
		return false
	}
	normHostFP := tunnel.NormalizeFingerprint(st.PairedPeerHost.HostFingerprint)
	if len(normHostFP) != 64 {
		return false
	}
	key := fmt.Sprintf("%s|%s|%d", normHostFP, tunnel.NormalizeFingerprint(st.PairedPeerClientFP), st.ExpiresAtUnixMs)
	a.cachedPairMu.Lock()
	if a.consumedPairKeys == nil {
		a.consumedPairKeys = make(map[string]bool)
	}
	if a.consumedPairKeys[key] {
		a.cachedPairMu.Unlock()
		return false
	}
	a.consumedPairKeys[key] = true
	a.cachedPairMu.Unlock()

	_, updated := a.upsertProfileFromPairedPeerHost(st.PairedPeerHost, st.PairedPeerClientFP, st.PairedPeerAllowControl)
	return updated
}

func (a *App) UpdateClientMeta(rawFP, name, deviceType string) (DashboardSnapshot, error) {
	return a.updateClientMetadata(rawFP, name, deviceType, true)
}

func (a *App) updateClientMetadata(rawFP, name, deviceType string, updateType bool) (DashboardSnapshot, error) {
	norm := tunnel.NormalizeFingerprint(rawFP)
	cleanName := tunnel.SanitizeDeviceName(name)
	if len(norm) != 64 || cleanName == "" {
		return DashboardSnapshot{}, fmt.Errorf("设备名称不能为空且指纹需有效")
	}
	cleanType := tunnel.NormalizeDeviceType(deviceType)

	resp, pipeErr := a.execAdminPipeAction(tunnel.PipeRequest{
		Action:           tunnel.PipeActionRenameClient,
		Fingerprint:      norm,
		ClientName:       cleanName,
		ClientDeviceType: cleanType,
		UpdateDeviceType: updateType,
	})
	if pipeErr == nil {
		if !resp.OK {
			return DashboardSnapshot{}, fmt.Errorf("%s", resp.Error)
		}
		return a.collectSnapshot(false)
	}
	if tunnel.IsAccessDeniedError(pipeErr) {
		return DashboardSnapshot{}, pipeErr
	}

	snap, err := a.collectSnapshot(false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(snap.StateDir), snap.Config.AllowClients)
	if !store.UpdateMetadata(norm, cleanName, cleanType, updateType) {
		return DashboardSnapshot{}, fmt.Errorf("未找到要编辑的设备")
	}
	return a.collectSnapshot(false)
}

func encodeQRDataURL(uri string) string {
	trimmed := strings.TrimSpace(uri)
	if trimmed == "" {
		return ""
	}
	trimmed = tunnel.CompactPairURI(trimmed)
	q, err := qrcode.New(trimmed, qrcode.Low)
	if err != nil {
		return ""
	}
	bitmap := q.Bitmap()
	modules := len(bitmap)
	if modules == 0 {
		return ""
	}
	// Render each QR module with an exact integer pixel block size so edges never
	// suffer uneven scaling blur on desktop/tablet screens.
	cellPx := 560 / modules
	if cellPx < 8 {
		cellPx = 8
	}
	size := modules * cellPx
	img := image.NewPaletted(image.Rect(0, 0, size, size), color.Palette{color.White, color.Black})
	for my, row := range bitmap {
		y0 := my * cellPx
		for mx, black := range row {
			if !black {
				continue
			}
			x0 := mx * cellPx
			for dy := 0; dy < cellPx; dy++ {
				rowOff := img.PixOffset(x0, y0+dy)
				for dx := 0; dx < cellPx; dx++ {
					img.Pix[rowOff+dx] = 1
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func (a *App) StartPairing() (PairingUIResult, error) {
	stateDir := a.resolveClientStateDir()
	localFP, _ := a.loadClientIdentityCached(stateDir)
	resp, err := a.execAdminPipeAction(tunnel.PipeRequest{
		Action:            tunnel.PipeActionStartPairing,
		ClientFingerprint: localFP,
	})
	if err != nil {
		return PairingUIResult{}, fmt.Errorf("请先启动后台服务后再开启配对: %w", err)
	}
	if !resp.OK || resp.Pairing == nil {
		return PairingUIResult{}, fmt.Errorf("%s", resp.Error)
	}
	st := *resp.Pairing
	qrDataURL := encodeQRDataURL(st.URI)
	a.cachePairingStatus(&st, qrDataURL)
	return PairingUIResult{
		Status:    st,
		QRDataURL: qrDataURL,
	}, nil
}

func (a *App) GetPairingStatus() (PairingUIResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := a.callPairingStatusPipe(ctx)
	if err != nil {
		return PairingUIResult{}, err
	}
	if !resp.OK {
		return PairingUIResult{}, fmt.Errorf("%s", resp.Error)
	}
	var st tunnel.PairingStatusReply
	if resp.Pairing != nil {
		st = *resp.Pairing
	}
	if merged := a.mergeCachedPairing(&st); merged != nil {
		st = *merged
	}
	a.maybeConsumeBidirectionalPairing(&st)
	res := PairingUIResult{
		Status:    st,
		QRDataURL: a.cachedQRDataURLFor(st),
	}
	if st.Consumed {
		snap, sErr := a.collectSnapshot(false)
		if sErr == nil {
			res.Snapshot = &snap
		}
	}
	return res, nil
}

func (a *App) CancelPairing() (PairingUIResult, error) {
	a.cachePairingStatus(nil, "")
	resp, err := a.execAdminPipeAction(tunnel.PipeRequest{
		Action: tunnel.PipeActionCancelPairing,
	})
	if err != nil {
		return PairingUIResult{}, err
	}
	if !resp.OK {
		return PairingUIResult{}, fmt.Errorf("%s", resp.Error)
	}
	var st tunnel.PairingStatusReply
	if resp.Pairing != nil {
		st = *resp.Pairing
	}
	return PairingUIResult{Status: st}, nil
}

func (a *App) SetAutostart(enabled bool) (bool, error) {
	if err := SetAutostartEnabled(enabled); err != nil {
		return false, err
	}
	actual, err := GetAutostartEnabled()
	go a.refreshTrayLightweight()
	return actual, err
}

func (a *App) SetServiceAutostart(enabled bool) (DashboardSnapshot, error) {
	svcInfo, err := tunnel.QueryServiceStatus()
	if err != nil {
		return DashboardSnapshot{}, err
	}
	if !svcInfo.Installed {
		return DashboardSnapshot{}, errors.New("请先在「本机被控」保存配置并启动一次后台服务")
	}
	snap, err := a.collectSnapshot(false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	cfg := snap.Config
	cfg.DisableBootAutostart = !enabled
	preserveTok, preserveSrvTok := a.resolvePreserveEmptyFlags(cfg)
	preserveRelays := a.resolvePreserveEmptyRelayAddrs(cfg)

	if snap.PipeConnected {
		resp, pipeErr := a.execAdminPipeAction(tunnel.PipeRequest{
			Action:                   tunnel.PipeActionApplyConfig,
			Config:                   &cfg,
			PreserveEmptyToken:       preserveTok,
			PreserveEmptyServerToken: preserveSrvTok,
			PreserveEmptyRelayAddrs:  preserveRelays,
		})
		if pipeErr == nil {
			if !resp.OK {
				return DashboardSnapshot{}, fmt.Errorf("%s", resp.Error)
			}
			return a.collectSnapshot(false)
		}
	}

	if IsProcessElevated() {
		if err := tunnel.SetInstalledServiceAutostart(enabled); err != nil {
			return DashboardSnapshot{}, err
		}
		return a.collectSnapshot(false)
	}
	if stdruntime.GOOS == "darwin" || stdruntime.GOOS == "linux" {
		if err := tunnel.SetInstalledServiceAutostart(enabled); err == nil {
			return a.collectSnapshot(false)
		} else if !tunnel.IsAccessDeniedError(err) {
			return DashboardSnapshot{}, err
		}
	}

	svcExe := FindTunnelBinaryPath()
	if svcExe == "" {
		return DashboardSnapshot{}, missingServiceBinaryError(stdruntime.GOOS, stdruntime.GOARCH)
	}
	if _, err := RunElevatedCommand(svcExe, []string{"service", "boot-autostart", fmt.Sprintf("-enabled=%v", enabled)}); err != nil {
		return DashboardSnapshot{}, err
	}
	return a.collectSnapshot(false)
}

func serviceBinaryNameForOS(goos string) string {
	if strings.EqualFold(strings.TrimSpace(goos), "windows") {
		return "ldq-remote-service.exe"
	}
	return "ldq-remote-service"
}

func missingServiceBinaryError(goos, goarch string) error {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "windows":
		return fmt.Errorf("未找到 ldq-remote-service.exe，请确保与桌面程序同目录或位于 build/stage/windows-%s", goarch)
	case "darwin":
		return errors.New("未找到 ldq-remote-service，请确保应用包完整（Contents/MacOS/ldq-remote-service）")
	default:
		return errors.New("未找到 ldq-remote-service，请确保与桌面程序同目录")
	}
}

func serviceApplySuccessMessage(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "windows":
		return "已更新并启动 LdqRemoteService 后台服务"
	case "darwin":
		return "已更新并启动 macOS 后台服务"
	case "linux":
		return "已更新并启动 Linux 后台服务"
	default:
		return "已更新并启动后台服务"
	}
}

func (a *App) GenerateRandomToken() string {
	return tunnel.GenerateRandomToken()
}

var clipboardGetText = runtime.ClipboardGetText

func (a *App) CopyText(text string) error {
	if a.ctx != nil {
		return runtime.ClipboardSetText(a.ctx, text)
	}
	return nil
}

// GetClipboardText returns plain Unicode text from the system clipboard,
// treating empty or non-text clipboard contents as an empty string rather than an error.
func (a *App) GetClipboardText() (string, error) {
	if a.ctx == nil {
		return "", nil
	}
	text, err := clipboardGetText(a.ctx)
	if err != nil {
		// Ignore benign non-text/empty clipboard states (e.g. Wails win32 returning syscall.Errno(0) when CF_UNICODETEXT is absent).
		return "", nil
	}
	return text, nil
}

func (a *App) OpenLogFolder() error {
	logPath := tunnel.DefaultServiceLogPath()
	dir := filepath.Dir(logPath)
	return openDirectoryInFileManager(dir)
}

func (a *App) OpenWindowsDisplaySettings() error {
	return openSystemDisplaySettings()
}

func (a *App) GetMacPermissionsStatus() MacPermissionsStatus {
	return QueryMacPermissions()
}

func (a *App) RequestMacPermission(kind string) (MacPermissionsStatus, error) {
	if stdruntime.GOOS != "darwin" {
		return QueryMacPermissions(), nil
	}
	perms := QueryMacPermissions()
	clean := strings.ToLower(strings.TrimSpace(kind))
	switch clean {
	case "screen", "screen_recording", "screenrecording":
		if !perms.ScreenRecordingGranted {
			if err := OpenMacPrivacySettingsPane("screen"); err != nil {
				return QueryMacPermissions(), err
			}
		}
	case "full_disk", "fulldisk", "all_files", "allfiles", "files", "disk":
		if !perms.FullDiskAccessGranted {
			if err := OpenMacPrivacySettingsPane("full_disk"); err != nil {
				return QueryMacPermissions(), err
			}
		}
	default:
		if !perms.AccessibilityGranted {
			if err := OpenMacPrivacySettingsPane("accessibility"); err != nil {
				return QueryMacPermissions(), err
			}
		}
	}
	return QueryMacPermissions(), nil
}

func (a *App) OpenMacPrivacySettings(kind string) error {
	return OpenMacPrivacySettingsPane(kind)
}

// BuildServiceInstallCLIArgs converts ServiceConfig into "service install <flags...>" CLI arguments.
func BuildServiceInstallCLIArgs(cfg tunnel.ServiceConfig) ([]string, error) {
	runArgs, err := tunnel.BuildServiceRunArgs(cfg.ToInstallOptions(true))
	if err != nil {
		return nil, err
	}
	args := []string{"service", "install", "-vdd=false", "-start=true"}
	if cfg.DelayedAutoStart {
		args = append(args, "-delayed=true")
	}
	if len(runArgs) > 2 {
		args = append(args, runArgs[2:]...)
	}
	return args, nil
}
