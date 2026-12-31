import AppKit
import Foundation
import LdqStreamerCore
import MetalKit
import Network

private final class ViewerMainWindow: NSWindow {
    var customConstrainFrameRect: ((NSRect, NSScreen?) -> NSRect)?

    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { true }

    override func constrainFrameRect(_ frameRect: NSRect, to screen: NSScreen?) -> NSRect {
        if let customConstrainFrameRect {
            return customConstrainFrameRect(frameRect, screen)
        }
        return super.constrainFrameRect(frameRect, to: screen)
    }

    func superConstrainFrameRect(_ frameRect: NSRect, to screen: NSScreen?) -> NSRect {
        super.constrainFrameRect(frameRect, to: screen)
    }
}

/// Primary NSApplicationDelegate and window coordinator for `ldq-remote-viewer`.
final class ViewerAppController: NSObject, NSApplicationDelegate, NSWindowDelegate, ViewerHudActionDelegate {
    private var config: ViewerConfig
    private var mainWindow: NSWindow!
    private var rootView: NSView!
    private var canvasView: RemoteCanvasView!
    private var primaryRenderer: MetalVideoRenderer?

    private var streamClient: DirectStreamClient!
    private var controlClient: DesktopControlClient?
    private let shortcutInterceptor = ShortcutInterceptor()
    private let hudController: ViewerHudController
    private let floatingController = ViewerFloatingWindowController()
    private var pathMonitor: NWPathMonitor?
    private var screenParamsObserver: NSObjectProtocol?
    private var appResignObserver: NSObjectProtocol?
    private var appBecomeObserver: NSObjectProtocol?
    private var sessionResignObserver: NSObjectProtocol?
    private var screenLockObserver: NSObjectProtocol?
    private var streamRecoverTimer: Timer?

    private var isFullscreenMode: Bool = false
    private var windowedFrame: NSRect?
    private var lastNormalContentSize: NSSize?
    private var lastNormalWindowFrame: NSRect?
    private var startZoomed: Bool = false
    private var windowReadyForSave: Bool = false
    private var windowGeometrySaved: Bool = false
    private let windowedStyleMask: NSWindow.StyleMask = [.titled, .closable, .miniaturizable, .resizable]
    private var inPipMode: Bool = false
    private var isViewOnlyMode: Bool = false
    private var currentStreamW: Int = 1920
    private var currentStreamH: Int = 1080
    private var currentStreamIsHevc: Bool = false
    private var remoteCursorRefHeightPx: Int = 0
    private var remoteHostScalePercent: Int = 0
    private var hasVideoInfo: Bool = false
    private var hostDiscreteResolution: Bool = false
    private var discreteSnapWorkItem: DispatchWorkItem?
    private var hasReceivedFirstFrame: Bool = false
    private var hasEstablishedSession: Bool = false
    private var needSyncAndroidHostToggles: Bool = true
    private var isHostUpdatingState: Bool = false
    private var isSessionEndedState: Bool = false
    private var isLiveResizingWindow: Bool = false
    private var isComputingWindowWillResize: Bool = false
    private var liveResizeAxisState = WindowLiveResizeAxisState()
    private var liveResizeTargetScreen: NSScreen?
    private var isClampingLiveOrigin: Bool = false
    private var suppressDynamicViewportSync: Bool = false
    private var shuttingDown: Bool = false

    init(config: ViewerConfig) {
        var resolvedConfig = config
        let defaultsKey = Self.swapCmdCtrlDefaultsKey(for: resolvedConfig.profileId)
        if !resolvedConfig.isHostDarwin && !resolvedConfig.swapCmdCtrl,
           let savedSwap = UserDefaults.standard.object(forKey: defaultsKey) as? Bool {
            resolvedConfig.swapCmdCtrl = savedSwap
        }
        self.config = resolvedConfig
        self.hudController = ViewerHudController(config: resolvedConfig)
        super.init()
    }

    private static func swapCmdCtrlDefaultsKey(for profileId: String) -> String {
        profileId.isEmpty ? "ldq.viewer.swapCmdCtrl.default" : "ldq.viewer.swapCmdCtrl.\(profileId)"
    }

    private static let lastWindowPositionDefaultsKey = "ldq.viewer.lastWindowPosition"

    private static func windowSizeDefaultsKey(for profileId: String, isHostAndroid: Bool) -> String {
        if !profileId.isEmpty {
            return "ldq.viewer.windowSize.\(profileId)"
        }
        return isHostAndroid ? "ldq.viewer.windowSize.default.android" : "ldq.viewer.windowSize.default.desktop"
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        _ = notification
        signal(SIGPIPE, SIG_IGN)
        loadAppIconIfPresent()
        setupAppMenu()
        buildMainWindow()
        wireCallbacks()

        controlClient = config.ctrlAddr.isEmpty
            ? nil
            : DesktopControlClient(ctrlAddr: config.ctrlAddr, ctrlToken: config.ctrlToken)
        wireControlClient()

        NSApp.setActivationPolicy(.accessory)
        loadAppIconIfPresent()
        if !config.fullscreen {
            updateWindowAspectConstraint()
        }
        mainWindow.makeKeyAndOrderFront(nil)
        if !config.fullscreen && startZoomed {
            mainWindow.zoom(nil)
        }
        windowReadyForSave = true
        mainWindow.makeFirstResponder(canvasView)
        NSApp.activate(ignoringOtherApps: true)

        if config.fullscreen, let screen = activeTargetScreen() {
            let scale = max(1.0, Double(screen.backingScaleFactor))
            let w = Int((Double(screen.frame.width) * scale).rounded())
            let h = Int((Double(screen.frame.height) * scale).rounded())
            streamClient.updateClientViewportSize(width: w, height: h, allowDynamicSync: false)
        } else {
            reportCanvasViewportSize(allowDynamicSync: false)
        }

        streamClient.start()
        controlClient?.start()
        startNetworkPathMonitor()
        startScreenParametersObserver()
        startFocusAndLockObservers()
        syncInterceptorAndWindowSize()

        if (config.host.isEmpty || config.port <= 0) && controlClient == nil {
            hudController.showAlertModal(
                title: "LDQ远程串流启动失败",
                message: "未提供有效的远程桌面主机地址或连接端口，请从主程序重新发起连接。",
                badgeText: "启动失败",
                isDanger: true,
                buttonTitle: "退出"
            ) { [weak self] in
                self?.performShutdownAndTerminate(notifyBridge: true)
            }
        }

        if config.fullscreen {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) { [weak self] in
                guard let self, !self.shuttingDown, !self.inPipMode else { return }
                self.setBorderlessFullscreen(true, persistToBridge: false)
            }
        }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        _ = sender
        return !inPipMode
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        _ = sender
        if !shuttingDown {
            performShutdownAndTerminate(notifyBridge: true)
            return .terminateCancel
        }
        return .terminateNow
    }

    func applicationWillTerminate(_ notification: Notification) {
        _ = notification
        performShutdown(notifyBridge: !shuttingDown)
    }

    // MARK: - NSWindowDelegate

    func windowWillStartLiveResize(_ notification: Notification) {
        _ = notification
        discreteSnapWorkItem?.cancel()
        discreteSnapWorkItem = nil
        isLiveResizingWindow = true
        let frame = mainWindow.frame
        let contentRect = mainWindow.contentRect(forFrameRect: frame)
        liveResizeAxisState = WindowLiveResizeAxisState(
            startContentW: max(1.0, Double(contentRect.width)),
            startContentH: max(1.0, Double(contentRect.height)),
            widthDrives: nil
        )
        liveResizeTargetScreen = activeTargetScreen()
    }

    func windowWillResize(_ sender: NSWindow, to frameSize: NSSize) -> NSSize {
        guard sender == mainWindow,
              !isFullscreenMode,
              !sender.styleMask.contains(.fullScreen),
              !inPipMode,
              !isComputingWindowWillResize else {
            return frameSize
        }
        isComputingWindowWillResize = true
        defer { isComputingWindowWillResize = false }

        let targetScreen = liveResizeTargetScreen ?? activeTargetScreen()
        let visible = targetScreen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let frame = sender.frame
        let contentRect = sender.contentRect(forFrameRect: frame)
        let chromeW = max(0.0, Double(frame.width - contentRect.width))
        let chromeH = max(0.0, Double(frame.height - contentRect.height))
        let aspect = currentLockedWindowAspect()
        let navReserve = currentAndroidBottomNavReservePoints()
        let effectiveChromeH = chromeH + navReserve
        let clamped: (width: Double, height: Double)
        if sender.inLiveResize || isLiveResizingWindow {
            clamped = clampWindowResizeFrameSizeLocked(
                proposedFrameW: Double(frameSize.width),
                proposedFrameH: Double(frameSize.height),
                currentFrameW: Double(frame.width),
                currentFrameH: Double(frame.height),
                chromeW: chromeW,
                chromeH: effectiveChromeH,
                aspectW: aspect?.width,
                aspectH: aspect?.height,
                visibleW: Double(visible.width),
                visibleH: Double(visible.height),
                axisState: &liveResizeAxisState
            )
        } else {
            clamped = clampWindowResizeFrameSizeForAspect(
                proposedFrameW: Double(frameSize.width),
                proposedFrameH: Double(frameSize.height),
                currentFrameW: Double(frame.width),
                currentFrameH: Double(frame.height),
                chromeW: chromeW,
                chromeH: effectiveChromeH,
                aspectW: aspect?.width,
                aspectH: aspect?.height,
                visibleW: Double(visible.width),
                visibleH: Double(visible.height)
            )
        }
        return NSSize(width: clamped.width, height: clamped.height)
    }

    private func clampLiveFrameOriginIfNeeded() {
        guard mainWindow != nil,
              !isFullscreenMode,
              !mainWindow.styleMask.contains(.fullScreen),
              !inPipMode,
              !isClampingLiveOrigin else { return }
        let strict = hasVirtualDisplayActive() || mainWindow.inLiveResize || isLiveResizingWindow
        guard strict else { return }
        let screens: [NSScreen]
        if (mainWindow.inLiveResize || isLiveResizingWindow), let anchor = liveResizeTargetScreen {
            screens = [anchor]
        } else {
            screens = activeDisplayScreens()
        }
        let visibleRects = screens.map { scr -> ViewerWindowRect in
            let vf = scr.visibleFrame
            return ViewerWindowRect(x: Double(vf.minX), y: Double(vf.minY), width: Double(vf.width), height: Double(vf.height))
        }
        let cur = mainWindow.frame
        let clamped = constrainWindowFrameToActiveVisibleScreens(
            proposedX: Double(cur.origin.x),
            proposedY: Double(cur.origin.y),
            proposedW: Double(cur.width),
            proposedH: Double(cur.height),
            activeVisibleScreens: visibleRects,
            strictBounds: true
        )
        if abs(cur.origin.x - clamped.x) >= 1.0 || abs(cur.origin.y - clamped.y) >= 1.0 {
            isClampingLiveOrigin = true
            mainWindow.setFrameOrigin(NSPoint(x: clamped.x, y: clamped.y))
            isClampingLiveOrigin = false
        }
    }

    func windowDidResize(_ notification: Notification) {
        _ = notification
        clampLiveFrameOriginIfNeeded()
        captureNormalContentSize()
        hudController.layoutOverlaySubviews()
        let allowSync = !inPipMode && !mainWindow.inLiveResize && !isLiveResizingWindow && !suppressDynamicViewportSync
        reportCanvasViewportSize(allowDynamicSync: allowSync)
    }

    func windowDidEndLiveResize(_ notification: Notification) {
        _ = notification
        isLiveResizingWindow = false
        liveResizeAxisState = WindowLiveResizeAxisState()
        liveResizeTargetScreen = nil
        ensureMainWindowVisibleForRecall(preferCursorScreen: false)
        updateWindowAspectConstraint()
        captureNormalContentSize()
        if !inPipMode && isDynamicViewportSyncEnabled() {
            reportCanvasViewportSize(allowDynamicSync: false)
            let sent = streamClient.syncWindowResolutionIfDynamic(forceResync: false)
            if hostDiscreteResolution && hasVideoInfo {
                if sent {
                    scheduleDiscreteAspectSnapFallback()
                } else {
                    snapWindowToHostStreamAspectIfNeeded()
                }
            }
        } else {
            reportCanvasViewportSize(allowDynamicSync: !inPipMode)
        }
    }

    func windowDidMove(_ notification: Notification) {
        _ = notification
        clampLiveFrameOriginIfNeeded()
        captureNormalContentSize()
        hudController.layoutOverlaySubviews()
    }

    func windowDidChangeBackingProperties(_ notification: Notification) {
        _ = notification
        canvasView.viewDidChangeBackingProperties()
        reportCanvasViewportSize(allowDynamicSync: false)
    }

    func windowDidChangeScreen(_ notification: Notification) {
        _ = notification
        canvasView.viewDidChangeBackingProperties()
        hudController.layoutOverlaySubviews()
        if !mainWindow.inLiveResize && !isLiveResizingWindow {
            reportCanvasViewportSize(allowDynamicSync: false)
            updateWindowAspectConstraint()
        }
    }

    func windowDidBecomeKey(_ notification: Notification) {
        _ = notification
        if isFullscreenMode {
            NSApp.presentationOptions = [.autoHideMenuBar, .autoHideDock]
        }
        mainWindow.makeFirstResponder(canvasView)
        canvasView.syncCapsLockStateFromSystem()
        if shortcutInterceptor.isTempBypassed {
            shortcutInterceptor.setTempBypassed(false)
        }
        streamClient.syncLocalClipboardNow(force: false)
        syncInterceptorAndWindowSize()
    }

    func windowDidResignKey(_ notification: Notification) {
        _ = notification
        handleFocusOrSessionLost()
    }

    func windowDidMiniaturize(_ notification: Notification) {
        _ = notification
        syncAudioFocusMuteState()
    }

    func windowDidDeminiaturize(_ notification: Notification) {
        _ = notification
        syncAudioFocusMuteState()
    }

    func windowDidEnterFullScreen(_ notification: Notification) {
        _ = notification
        isFullscreenMode = true
        config.fullscreen = true
        hudController.updateConfig(config, rebuildPanelIfOpen: false)
        hudController.setFullscreenState(true)
        controlClient?.sendSaveDisplay(config)
        reportCanvasViewportSize()
        syncInterceptorAndWindowSize()
    }

    func windowDidExitFullScreen(_ notification: Notification) {
        _ = notification
        isFullscreenMode = false
        config.fullscreen = false
        mainWindow.title = resolvedWindowTitle()
        mainWindow.titleVisibility = .visible
        mainWindow.titlebarAppearsTransparent = false
        hudController.updateConfig(config, rebuildPanelIfOpen: false)
        hudController.setFullscreenState(false)
        controlClient?.sendSaveDisplay(config)
        reportCanvasViewportSize()
        syncInterceptorAndWindowSize()
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        _ = sender
        performShutdownAndTerminate(notifyBridge: true)
        return false
    }

    // MARK: - ViewerHudActionDelegate

    func hudDidUpdateConfig(_ newConfig: ViewerConfig, sendToRemote: Bool, saveToBridge: Bool) {
        let prevUseVdd = config.useVirtualDisplay
        let prevPrivacy = config.privacyScreen
        let interceptChanged = (config.interceptSystemKeys != newConfig.interceptSystemKeys)
        let swapChanged = (config.swapCmdCtrl != newConfig.swapCmdCtrl)
        config = newConfig
        if swapChanged && !newConfig.isHostDarwin {
            UserDefaults.standard.set(newConfig.swapCmdCtrl, forKey: Self.swapCmdCtrlDefaultsKey(for: newConfig.profileId))
        }
        if sendToRemote {
            streamClient.applyConfig(newConfig)
            if !newConfig.isHostAndroid && (prevUseVdd != newConfig.useVirtualDisplay || (!prevPrivacy && newConfig.privacyScreen)) {
                let targetId = newConfig.selectedDisplayId
                if targetId == "vdd" {
                    streamClient.selectDisplay(displayId: "vdd", width: newConfig.width, height: newConfig.height, scalePercent: newConfig.scalePercent)
                } else {
                    let ov = newConfig.overrideForDisplay(targetId)
                    streamClient.selectDisplay(
                        displayId: targetId,
                        width: ov.width,
                        height: ov.height,
                        scalePercent: ov.scalePercent,
                        followWindow: ov.followWindow
                    )
                }
            }
        }
        if saveToBridge {
            controlClient?.sendSaveDisplay(newConfig)
        }
        floatingController.updateAudioEnabled(newConfig.redirectAudio)
        updateWindowAspectConstraint()
        syncInterceptorAndWindowSize()
        if interceptChanged && (!newConfig.interceptSystemKeys || shortcutInterceptor.isAccessibilityTrusted) {
            hudController.notifyInterceptToggled(
                enabled: newConfig.interceptSystemKeys,
                accessibilityGranted: shortcutInterceptor.isAccessibilityTrusted
            )
        }
    }

    func hudDidSelectDisplay(_ displayId: String) {
        guard !config.isHostAndroid else { return }
        config.selectedDisplayId = displayId
        if displayId == "vdd" {
            streamClient.selectDisplay(
                displayId: "vdd",
                width: config.width,
                height: config.height,
                scalePercent: config.scalePercent
            )
        } else {
            let ov = config.overrideForDisplay(displayId)
            streamClient.selectDisplay(
                displayId: displayId,
                width: ov.width,
                height: ov.height,
                scalePercent: ov.scalePercent,
                followWindow: ov.followWindow
            )
        }
        controlClient?.sendSaveDisplay(config)
        hudController.updateConfig(config, rebuildPanelIfOpen: true)
        updateWindowAspectConstraint()
    }

    func hudDidApplyVideoEncoder(_ encoderPref: String) {
        guard config.supportsHostVideoEncoderSelection else { return }
        config.videoEncoder = normalizeViewerVideoEncoder(encoderPref)
        streamClient.setVideoEncoder(encoderPref: config.videoEncoder)
        controlClient?.sendSaveDisplay(config)
        hudController.updateConfig(config, rebuildPanelIfOpen: true)
    }

    func hudDidUpdatePhysicalDisplay(
        _ displayId: String,
        width: Int,
        height: Int,
        scalePercent: Int,
        followWindow: Bool
    ) {
        guard !config.isHostAndroid else { return }
        config.selectedDisplayId = displayId
        config.setDisplayOverride(
            displayId,
            width: followWindow ? 0 : width,
            height: followWindow ? 0 : height,
            scalePercent: scalePercent,
            followWindow: followWindow
        )
        streamClient.selectDisplay(
            displayId: displayId,
            width: followWindow ? 0 : width,
            height: followWindow ? 0 : height,
            scalePercent: scalePercent,
            followWindow: followWindow
        )
        controlClient?.sendSaveDisplay(config)
        hudController.updateConfig(config, rebuildPanelIfOpen: true)
        updateWindowAspectConstraint()
    }

    func hudDidRequestSwitchRoute(kind: String, addr: String) {
        controlClient?.sendSwitchRoute(kind: kind, addr: addr)
    }

    func hudDidRequestPortForwards(_ rules: [ViewerPortForwardRule]) {
        controlClient?.sendSetPortForwards(rules)
    }

    func hudDidRequestToggleFullscreen() {
        toggleBorderlessFullscreen(persistToBridge: true)
    }

    func hudDidToggleMicrophone(_ enabled: Bool) {
        guard !enabled || (hasVideoInfo && !isViewOnlyMode && !inPipMode) else { return }
        streamClient.setMicrophoneEnabled(enabled)
    }

    func hudDidSetAudioVolume(_ volume: Int, persist: Bool) {
        config.audioVolume = clampAudioVolume(volume)
        streamClient.setAudioVolume(config.audioVolume)
        if persist {
            controlClient?.sendSaveDisplay(config)
        }
    }

    func hudDidSetMicrophoneCodec(_ codec: String) {
        config.microphoneCodec = normalizeMicrophoneCodec(codec)
        streamClient.setMicrophoneCodec(config.microphoneCodec)
        controlClient?.sendSaveDisplay(config)
    }

    func hudDidToggleShowMicFloating(_ enabled: Bool) {
        config.showMicFloatingButton = enabled
        controlClient?.sendSaveDisplay(config)
        hudController.updateConfig(config, rebuildPanelIfOpen: false)
    }

    func hudDidToggleRedirectClipboard(_ enabled: Bool) {
        config.redirectClipboard = enabled
        streamClient.setRedirectClipboard(enabled)
        controlClient?.sendSaveDisplay(config)
        hudController.updateConfig(config, rebuildPanelIfOpen: false)
    }

    func hudQueryMicLevel() -> Float {
        streamClient.currentMicLevel()
    }

    func hudDidRequestToggleViewOnly() {
        isViewOnlyMode.toggle()
        if isViewOnlyMode {
            streamClient.setMicrophoneEnabled(false)
            canvasView.clearAllInputState()
        }
        canvasView.refreshCursorAfterViewOnlyChange()
        hudController.setViewOnlyState(isViewOnlyMode)
        syncInterceptorAndWindowSize()
        if isViewOnlyMode {
            let msg = "已开启仅观看模式（已阻止键鼠输入到被控端）"
            hudController.showToast(msg)
            hudController.setTransientStatusNotice(msg, duration: 3.5)
        } else {
            hudController.clearTransientStatusNotice()
        }
    }

    func hudDidRequestEnterFloatingPip() {
        enterFloatingPipMode()
    }

    func hudDidRequestOpenFileTransfer() {
        controlClient?.sendOpenFileTransfer()
    }

    func hudDidRequestSpecialAction(_ action: UInt8) {
        if isViewOnlyMode {
            let allowDisplayToggle =
                action == SpecialAction.androidKeepUnlockedOn ||
                action == SpecialAction.androidKeepUnlockedOff ||
                action == SpecialAction.androidDimScreenOn ||
                action == SpecialAction.androidDimScreenOff
            guard allowDisplayToggle else { return }
        }
        streamClient.sendSpecialAction(action)
        guard config.isHostAndroid else { return }
        switch action {
        case SpecialAction.androidKeepUnlockedOn:
            config.androidKeepUnlocked = true
            hudController.updateConfig(config, rebuildPanelIfOpen: false)
            controlClient?.sendSaveDisplay(config)
        case SpecialAction.androidKeepUnlockedOff:
            config.androidKeepUnlocked = false
            hudController.updateConfig(config, rebuildPanelIfOpen: false)
            controlClient?.sendSaveDisplay(config)
        case SpecialAction.androidDimScreenOn:
            config.androidDimScreen = true
            hudController.updateConfig(config, rebuildPanelIfOpen: false)
            controlClient?.sendSaveDisplay(config)
        case SpecialAction.androidDimScreenOff:
            config.androidDimScreen = false
            hudController.updateConfig(config, rebuildPanelIfOpen: false)
            controlClient?.sendSaveDisplay(config)
        default:
            break
        }
    }

    func hudDidToggleAndroidBottomNav(_ enabled: Bool) {
        guard config.isHostAndroid else { return }
        let prevReserve = currentAndroidBottomNavReservePoints()
        config.androidBottomNav = enabled
        hudController.updateConfig(config, rebuildPanelIfOpen: false)
        syncAndroidBottomNavLayout(resizeWindowDelta: true, prevReservePoints: prevReserve)
        controlClient?.sendSaveDisplay(config)
    }

    func hudDidToggleRequireAuth(_ enabled: Bool) {
        controlClient?.sendSetRequireAuth(enabled)
    }

    func hudDidSwipeFromBottomNav(phase: Int, downX: Double, downY: Double, curX: Double, curY: Double) {
        guard !isViewOnlyMode, config.isHostAndroid, hasVideoInfo else { return }
        let fit = canvasView.currentVideoFitRectTopDown()
        let dims = streamClient.currentStreamDimensions()
        guard fit.width > 0, fit.height > 0, dims.width > 0, dims.height > 0 else { return }
        let pt = hudComputeAndroidBottomNavCanvasSwipePoint(
            isStart: phase == 0,
            downX: downX,
            downY: downY,
            currentX: curX,
            currentY: curY,
            canvasWidth: fit.width,
            canvasHeight: fit.height
        )
        let mapped = mapClientPointToStreamCoords(
            clientX: fit.x + pt.x,
            clientY: fit.y + pt.y,
            fit: fit,
            streamWidth: dims.width,
            streamHeight: dims.height
        )
        switch phase {
        case 0:
            streamClient.sendMouseButton(button: 1, isDown: true, normX: mapped.x, normY: mapped.y)
        case 1:
            streamClient.sendMouseMove(normX: mapped.x, normY: mapped.y)
        case 2, 3:
            streamClient.sendMouseButton(button: 1, isDown: false, normX: mapped.x, normY: mapped.y)
        default:
            break
        }
    }

    func hudDidRequestDarwinSpotlight() {
        guard !isViewOnlyMode else { return }
        // Remote Command+Space (Command down + Space tap + Command up)
        let lCmd = WinScancode(code: 0x5B, extended: true)
        let space = WinScancode(code: 0x39, extended: false)
        streamClient.sendKey(scancode: lCmd, isDown: true)
        streamClient.sendKey(scancode: space, isDown: true)
        streamClient.sendKey(scancode: space, isDown: false)
        streamClient.sendKey(scancode: lCmd, isDown: false)
    }

    func hudDidRequestDarwinAppSwitch() {
        guard !isViewOnlyMode else { return }
        let lCmd = WinScancode(code: 0x5B, extended: true)
        let tab = WinScancode(code: 0x0F, extended: false)
        streamClient.sendKey(scancode: lCmd, isDown: true)
        streamClient.sendKey(scancode: tab, isDown: true)
        streamClient.sendKey(scancode: tab, isDown: false)
        streamClient.sendKey(scancode: lCmd, isDown: false)
    }

    func hudDidRequestSyncClipboard() {
        streamClient.syncLocalClipboardNow(force: true)
    }

    func hudDidRequestRetryReconnect() {
        if isSessionEndedState {
            hudController.setModalRetryFeedback("正在重新接管...")
            controlClient?.sendRetryReconnect()
            if controlClient == nil && !config.host.isEmpty && config.port > 0 {
                isSessionEndedState = false
                streamClient.reconnect(host: config.host, port: config.port)
            }
            return
        }
        if isHostUpdatingState {
            hudController.setModalRetryFeedback("正在检测服务状态")
            controlClient?.sendRetryReconnect()
            if controlClient == nil && !config.host.isEmpty && config.port > 0 {
                isHostUpdatingState = false
                streamClient.reconnect(host: config.host, port: config.port)
            }
            return
        }
        hudController.setModalRetryFeedback("正在重新连接")
        controlClient?.sendRetryReconnect()
        if controlClient == nil && !config.host.isEmpty && config.port > 0 {
            streamClient.reconnect(host: config.host, port: config.port)
        }
    }

    func hudDidRequestDisconnect() {
        performShutdownAndTerminate(notifyBridge: true)
    }

    func hudDidRequestReconnectSession() {
        isHostUpdatingState = false
        isSessionEndedState = false
        hasVideoInfo = false
        hasReceivedFirstFrame = false
        hudController.setPanelOpen(false)
        hudController.setModalState(.reconnecting(message: "正在重新建立远控连接..."))
        scheduleStreamAutoRecoverIfNeeded(delay: 8.0)
        if let ctrl = controlClient {
            ctrl.sendReconnectSession()
        } else if !config.host.isEmpty && config.port > 0 {
            streamClient.reconnect(host: config.host, port: config.port)
        }
    }

    func hudDidRequestApplyNetworkConfig(_ update: ViewerNetworkConfigUpdate) {
        if let autoSw = update.autoSwitchRelay {
            config.autoSwitchRelay = autoSw
        }
        if let agg = update.aggressivePunch {
            config.aggressivePunch = agg
        }
        if let pre = update.idlePrewarmMode, !pre.isEmpty {
            config.idlePrewarmMode = pre
        }
        if let str = update.punchStrength, !str.isEmpty {
            config.punchStrength = str
            config.aggressivePunch = (str != "gentle")
        }
        if update.reconnectNow {
            if let proto = update.sessionProtocol, !proto.isEmpty {
                config.sessionProtocol = proto
            }
            if let mode = update.transportMode, !mode.isEmpty {
                config.transportMode = mode
            }
            if let ids = update.relayPoolIds {
                config.relayPoolIds = ids
            }
            if let room = update.tunnelRoom, !room.isEmpty {
                config.tunnelRoom = room
            }
            isHostUpdatingState = false
            isSessionEndedState = false
            hasVideoInfo = false
            hasReceivedFirstFrame = false
            hudController.setPanelOpen(false)
            hudController.setModalState(.reconnecting(message: "正在应用网络与通道配置并重连..."))
            scheduleStreamAutoRecoverIfNeeded(delay: 8.0)
        }
        hudController.updateConfig(config, rebuildPanelIfOpen: false)
        controlClient?.sendApplyNetworkConfig(update)
    }

    func hudDidRequestRotateResolution() {
        if config.isHostAndroid {
            hudController.showToast("Android 设备请在手机端旋转屏幕方向")
            return
        }
        if streamClient.isActiveDisplayPhysical() {
            if !config.isHostLinux {
                hudController.showToast("物理显示器模式暂不支持直接旋转屏幕方向")
                return
            }
            guard let dispId = resolveActivePhysicalDisplayId(), !dispId.isEmpty, dispId != "vdd" else {
                hudController.showToast("当前显示器暂不支持旋转方向")
                return
            }
            let ov = config.overrideForDisplay(dispId)
            let curW = currentStreamW > 0 ? currentStreamW : (ov.width > 0 ? ov.width : 1920)
            let curH = currentStreamH > 0 ? currentStreamH : (ov.height > 0 ? ov.height : 1080)
            let wantPortrait = !(curH > curW)
            let rotated = computeRotatedStreamDimensions(currentWidth: curW, currentHeight: curH, wantPortrait: wantPortrait)

            if ov.followWindow && !isFullscreenMode && !mainWindow.styleMask.contains(.fullScreen) && !inPipMode {
                if mainWindow.isZoomed {
                    mainWindow.zoom(nil)
                }
                let visible = activeTargetScreen()?.visibleFrame ?? mainWindow.frame
                let frame = mainWindow.frame
                let contentRect = mainWindow.contentRect(forFrameRect: frame)
                let chromeW = max(0.0, Double(frame.width - contentRect.width))
                let chromeH = max(0.0, Double(frame.height - contentRect.height))
                let curCW = max(1.0, Double(contentRect.width))
                let curCH = max(1.0, Double(contentRect.height))
                let maxCW = max(320, Int((Double(visible.width) - chromeW).rounded(.down)))
                let maxCH = max(240, Int((Double(visible.height) - chromeH).rounded(.down)))
                let ratio = Double(rotated.width) / Double(max(1, rotated.height))
                let desiredCW = Int((sqrt(curCW * curCH * ratio)).rounded())
                let nextContent = fitClientSizeToAspectInBounds(
                    desiredWidth: desiredCW,
                    desiredHeight: 0,
                    aspectWidth: rotated.width,
                    aspectHeight: rotated.height,
                    maxWidth: maxCW,
                    maxHeight: maxCH
                )
                let nextWinW = Double(nextContent.width) + chromeW
                let nextWinH = Double(nextContent.height) + chromeH
                let cx = Double(frame.midX)
                let cy = Double(frame.midY)
                let minX = Double(visible.minX)
                let minY = Double(visible.minY)
                let maxX = max(minX, Double(visible.maxX) - nextWinW)
                let maxY = max(minY, Double(visible.maxY) - nextWinH)
                let nextX = min(max(cx - nextWinW * 0.5, minX), maxX)
                let nextY = min(max(cy - nextWinH * 0.5, minY), maxY)
                suppressDynamicViewportSync = true
                mainWindow.setFrame(NSRect(x: nextX, y: nextY, width: nextWinW, height: nextWinH), display: true)
                suppressDynamicViewportSync = false
                hudController.layoutOverlaySubviews()
                hudController.setAdaptingResolution(true)
                reportCanvasViewportSize(allowDynamicSync: false)
                streamClient.syncWindowResolutionIfDynamic(forceResync: true)
                hudController.updateConfig(config, rebuildPanelIfOpen: true)
                hudController.showToast("已请求切换为 \(rotated.width)×\(rotated.height)")
                return
            }

            config.selectedDisplayId = dispId
            config.setDisplayOverride(
                dispId,
                width: rotated.width,
                height: rotated.height,
                scalePercent: ov.scalePercent,
                followWindow: false
            )
            streamClient.selectDisplay(
                displayId: dispId,
                width: rotated.width,
                height: rotated.height,
                scalePercent: ov.scalePercent,
                followWindow: false
            )
            controlClient?.sendSaveDisplay(config)
            hudController.setAdaptingResolution(true)
            hudController.updateConfig(config, rebuildPanelIfOpen: true)
            updateWindowAspectConstraint()
            hudController.showToast("已请求切换为 \(rotated.width)×\(rotated.height)")
            return
        }
        let baseW = (config.width > 0 && config.height > 0) ? config.width : currentStreamW
        let baseH = (config.width > 0 && config.height > 0) ? config.height : currentStreamH
        let clamped = clampSymmetricStreamEnvelope(width: max(640, baseH), height: max(480, baseW))
        config.width = clamped.width
        config.height = clamped.height
        config.dynamicResolution = false
        streamClient.applyConfig(config)
        controlClient?.sendSaveDisplay(config)
        hudController.setAdaptingResolution(true)
        hudController.updateConfig(config, rebuildPanelIfOpen: true)
        updateWindowAspectConstraint()
        hudController.showToast("已请求切换为 \(clamped.width)×\(clamped.height)")
    }

    func hudDidResumeTempIntercept() {
        shortcutInterceptor.setTempBypassed(false)
        syncInterceptorAndWindowSize()
    }

    func hudDidTogglePanel(open: Bool) {
        if open {
            canvasView.clearAllInputState()
        } else {
            mainWindow.makeFirstResponder(canvasView)
            mainWindow.invalidateCursorRects(for: canvasView)
        }
        syncInterceptorAndWindowSize()
    }

    // MARK: - Private Construction & Wiring

    private func buildMainWindow() {
        let screenWork = activeTargetScreen()?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let initNavReserve = (config.isHostAndroid && config.androidBottomNav) ? hudAndroidBottomNavBarHeight : 0.0
        let initialSize = resolveInitialWindowedContentSize(
            configWidth: config.width,
            configHeight: config.height,
            hostScreenWidth: config.hostScreenWidth,
            hostScreenHeight: config.hostScreenHeight,
            isHostAndroid: config.isHostAndroid,
            visibleW: Double(screenWork.width),
            visibleH: max(240.0, Double(screenWork.height) - initNavReserve)
        )
        var desiredW = initialSize.width
        var desiredH = initialSize.height + initNavReserve
        let sizeKey = Self.windowSizeDefaultsKey(for: config.profileId, isHostAndroid: config.isHostAndroid)
        if let saved = UserDefaults.standard.dictionary(forKey: sizeKey),
           let savedW = (saved["w"] as? NSNumber)?.doubleValue,
           let savedH = (saved["h"] as? NSNumber)?.doubleValue,
           savedW.isFinite, savedH.isFinite, savedW >= 180.0, savedH >= 240.0 {
            let minW: Double = config.isHostAndroid ? 180.0 : 320.0
            let minH: Double = 240.0
            desiredW = min(max(savedW, minW), max(minW, Double(screenWork.width)))
            desiredH = min(max(savedH, minH), max(minH, Double(screenWork.height)))
            startZoomed = (saved["zoomed"] as? Bool) ?? false
        }
        lastNormalContentSize = NSSize(width: desiredW, height: desiredH)
        let frame = NSRect(
            x: screenWork.midX - desiredW * 0.5,
            y: screenWork.midY - desiredH * 0.5,
            width: desiredW,
            height: desiredH
        )

        let win = ViewerMainWindow(
            contentRect: frame,
            styleMask: windowedStyleMask,
            backing: .buffered,
            defer: false
        )
        if let savedPos = UserDefaults.standard.dictionary(forKey: Self.lastWindowPositionDefaultsKey),
           let savedX = (savedPos["x"] as? NSNumber)?.doubleValue,
           let savedTopY = (savedPos["topY"] as? NSNumber)?.doubleValue,
           savedX.isFinite, savedTopY.isFinite {
            let curFrame = win.frame
            let proposedY = savedTopY - Double(curFrame.height)
            let visibleRects = activeDisplayScreens().map { scr -> ViewerWindowRect in
                let vf = scr.visibleFrame
                return ViewerWindowRect(
                    x: Double(vf.minX),
                    y: Double(vf.minY),
                    width: Double(vf.width),
                    height: Double(vf.height)
                )
            }
            let constrained = constrainWindowFrameToActiveVisibleScreens(
                proposedX: savedX,
                proposedY: proposedY,
                proposedW: Double(curFrame.width),
                proposedH: Double(curFrame.height),
                activeVisibleScreens: visibleRects,
                strictBounds: true
            )
            win.setFrame(
                NSRect(x: constrained.x, y: constrained.y, width: constrained.width, height: constrained.height),
                display: false
            )
        }
        lastNormalWindowFrame = win.frame
        win.title = resolvedWindowTitle()
        win.titleVisibility = .visible
        win.titlebarAppearsTransparent = false
        win.contentMinSize = NSSize(width: config.isHostAndroid ? 180 : 320, height: 240)
        win.collectionBehavior = [.fullScreenPrimary]
        win.backgroundColor = .black
        win.delegate = self
        win.customConstrainFrameRect = { [weak self, weak win] proposed, requestedScreen in
            guard let self, let win else { return proposed }
            if self.isFullscreenMode || win.styleMask.contains(.fullScreen) || self.inPipMode {
                return win.superConstrainFrameRect(proposed, to: requestedScreen)
            }
            let active = self.activeDisplayScreens()
            let visibleRects = active.map { scr -> ViewerWindowRect in
                let vf = scr.visibleFrame
                return ViewerWindowRect(
                    x: Double(vf.minX),
                    y: Double(vf.minY),
                    width: Double(vf.width),
                    height: Double(vf.height)
                )
            }
            let strict = self.hasVirtualDisplayActive() || win.inLiveResize || self.isLiveResizingWindow
            if !strict {
                let superConstrained = win.superConstrainFrameRect(proposed, to: requestedScreen)
                let constrained = constrainWindowFrameToActiveVisibleScreens(
                    proposedX: Double(superConstrained.origin.x),
                    proposedY: Double(superConstrained.origin.y),
                    proposedW: Double(superConstrained.width),
                    proposedH: Double(superConstrained.height),
                    activeVisibleScreens: visibleRects,
                    strictBounds: false
                )
                return NSRect(x: constrained.x, y: constrained.y, width: constrained.width, height: constrained.height)
            }
            let targetScreens: [ViewerWindowRect]
            if win.inLiveResize || self.isLiveResizingWindow, let anchor = self.liveResizeTargetScreen {
                let vf = anchor.visibleFrame
                targetScreens = [ViewerWindowRect(x: Double(vf.minX), y: Double(vf.minY), width: Double(vf.width), height: Double(vf.height))]
            } else {
                targetScreens = visibleRects
            }
            let constrained = constrainWindowFrameToActiveVisibleScreens(
                proposedX: Double(proposed.origin.x),
                proposedY: Double(proposed.origin.y),
                proposedW: Double(proposed.width),
                proposedH: Double(proposed.height),
                activeVisibleScreens: targetScreens,
                strictBounds: true
            )
            return NSRect(x: constrained.x, y: constrained.y, width: constrained.width, height: constrained.height)
        }

        let container = NSView(frame: NSRect(origin: .zero, size: frame.size))
        container.wantsLayer = true
        container.autoresizingMask = [.width, .height]

        let canvas = RemoteCanvasView(frame: container.bounds, device: MTLCreateSystemDefaultDevice())
        canvas.autoresizingMask = [.width, .height]
        container.addSubview(canvas)

        hudController.overlayView.frame = container.bounds
        container.addSubview(hudController.overlayView)

        win.contentView = container
        self.mainWindow = win
        self.rootView = container
        self.canvasView = canvas
        self.primaryRenderer = MetalVideoRenderer(mtkView: canvas)
        self.streamClient = DirectStreamClient(config: config, renderer: primaryRenderer)
        canvas.streamClient = streamClient
        hudController.delegate = self
        hudController.videoFitRectProvider = { [weak canvas] in
            canvas?.currentVideoFitRectTopDown()
                ?? AspectFitRect(x: 0, y: 0, width: 1, height: 1)
        }
        syncAndroidBottomNavLayout(resizeWindowDelta: false, prevReservePoints: 0)
        hudController.layoutOverlaySubviews()
    }

    private func wireCallbacks() {
        canvasView.hudHitTest = { [weak self] pt in
            guard let self else { return false }
            let hudPt = self.hudController.overlayView.convert(pt, from: self.canvasView)
            return self.hudController.overlayView.hitsInteractiveElement(at: hudPt)
        }
        canvasView.isPanelOpenProvider = { [weak self] in
            self?.hudController.isPanelOpen ?? false
        }
        canvasView.isViewOnlyProvider = { [weak self] in
            self?.isViewOnlyMode ?? false
        }
        canvasView.isInterceptActiveProvider = { [weak self] in
            guard let self else { return false }
            return self.config.interceptSystemKeys
                && !self.shortcutInterceptor.isTempBypassed
                && self.shortcutInterceptor.isTapActive
                && !self.hudController.isPanelOpen
                && !self.isViewOnlyMode
        }
        canvasView.onFilesDropped = { [weak self] paths in
            guard let self, !paths.isEmpty, self.config.transportMode != "DIRECT_TCP" else { return }
            self.controlClient?.sendUploadDroppedFiles(paths: paths)
            let msg = "已开始上传 \(paths.count) 项到被控端桌面"
            self.hudController.showToast(msg, duration: 3.2)
            self.hudController.setTransientStatusNotice(msg, duration: 4.5)
        }
        canvasView.onCanvasClicked = { [weak self] in
            guard let self, self.shortcutInterceptor.isTempBypassed else { return }
            self.shortcutInterceptor.setTempBypassed(false)
            self.syncInterceptorAndWindowSize()
        }
        canvasView.onImeCompositionChanged = { [weak self] text, cursorOffset, avoidRect, viewSize in
            self?.hudController.setImeComposition(
                text: text,
                cursorPos: cursorOffset,
                avoidRectAppKit: avoidRect,
                canvasSize: viewSize
            )
        }

        shortcutInterceptor.onRawKeyIntercepted = { [weak self] keyCode, isDown, isRepeat in
            self?.canvasView.handleInterceptedCGKey(keyCode: keyCode, isDown: isDown, isRepeat: isRepeat)
        }
        shortcutInterceptor.onFlagsIntercepted = { [weak self] keyCode, flagsRaw in
            self?.canvasView.handleInterceptedCGFlags(keyCode: keyCode, flagsRaw: flagsRaw)
        }
        shortcutInterceptor.onTempBypassChanged = { [weak self] bypassed in
            guard let self else { return }
            if bypassed {
                self.canvasView.clearAllInputState()
            }
            self.hudController.setInterceptTempBypassed(bypassed)
            self.syncInterceptorAndWindowSize()
        }
        shortcutInterceptor.onAccessibilityMissing = { [weak self] in
            guard let self else { return }
            let msg = "未授予系统“辅助功能”权限，Cmd/全局快捷键拦截暂无法生效"
            self.hudController.showToast(msg, duration: 4.0)
            self.hudController.setTransientStatusNotice(msg, duration: 6.0)
        }
        shortcutInterceptor.onToggleFullscreenRequested = { [weak self] in
            self?.toggleBorderlessFullscreen(persistToBridge: true)
        }
        shortcutInterceptor.onOpenHudRequested = { [weak self] in
            self?.hudController.setPanelOpen(true)
        }
        shortcutInterceptor.onTapCreateFailed = { [weak self] in
            guard let self else { return }
            let msg = "系统当前阻止了全局快捷键拦截（可能处于安全输入状态）"
            self.hudController.showToast(msg, duration: 4.0)
            self.hudController.setTransientStatusNotice(msg, duration: 6.0)
            self.syncInterceptorAndWindowSize()
        }

        streamClient.microphone.onState = { [weak self] state in
            self?.hudController.setMicrophoneState(state)
        }
        streamClient.onConnectionStateChanged = { [weak self] connected, text in
            guard let self else { return }
            guard !self.isSessionEndedState && !self.isHostUpdatingState else { return }
            if !connected || !self.hasReceivedFirstFrame {
                if !connected {
                    self.discreteSnapWorkItem?.cancel()
                    self.discreteSnapWorkItem = nil
                    self.hasVideoInfo = false
                    self.hostDiscreteResolution = false
                    self.hasReceivedFirstFrame = false
                    self.needSyncAndroidHostToggles = true
                }
                if self.hasEstablishedSession {
                    self.hudController.setModalState(.reconnecting(message: text))
                } else {
                    self.hudController.setModalState(.connecting(message: text))
                }
            }
        }
        streamClient.onVideoInfoChanged = { [weak self] info in
            guard let self else { return }
            self.discreteSnapWorkItem?.cancel()
            self.discreteSnapWorkItem = nil
            self.currentStreamW = info.streamWidth
            self.currentStreamH = info.streamHeight
            self.currentStreamIsHevc = info.isHevc
            self.hostDiscreteResolution = info.discreteResolution
            self.remoteCursorRefHeightPx = info.cursorRefHeightPx
            self.remoteHostScalePercent = info.hostScalePercent
            self.hasVideoInfo = true
            let effScale = self.remoteHostScalePercent > 0 ? self.remoteHostScalePercent : self.config.scalePercent
            self.canvasView.updateRemoteCursorMetrics(
                remoteScalePercent: effScale,
                remoteCursorRefHeightPx: self.remoteCursorRefHeightPx
            )
            self.hudController.setAdaptingResolution(false)
            self.hudController.updateDecodeStats(
                fps: 0,
                mbps: 0,
                streamW: info.streamWidth,
                streamH: info.streamHeight,
                captureW: info.captureWidth,
                captureH: info.captureHeight,
                isHevc: info.isHevc
            )
            self.floatingController.updateVideoAspect(width: info.streamWidth, height: info.streamHeight)
            if !self.mainWindow.inLiveResize && !self.isLiveResizingWindow {
                self.updateWindowAspectConstraint()
                if self.hostDiscreteResolution && self.isDynamicViewportSyncEnabled() {
                    self.snapWindowToHostStreamAspectIfNeeded()
                }
            }
            if self.config.isHostAndroid && self.needSyncAndroidHostToggles {
                self.needSyncAndroidHostToggles = false
                if self.config.androidKeepUnlocked {
                    self.streamClient.sendSpecialAction(SpecialAction.androidKeepUnlockedOn)
                }
                if self.config.androidDimScreen {
                    self.streamClient.sendSpecialAction(SpecialAction.androidDimScreenOn)
                }
            }
            if self.config.isHostAndroid && info.captureWidth > 0 && info.captureHeight > 0 {
                let changed = (self.config.hostScreenWidth != info.captureWidth || self.config.hostScreenHeight != info.captureHeight)
                if changed {
                    self.config.hostScreenWidth = info.captureWidth
                    self.config.hostScreenHeight = info.captureHeight
                    self.hudController.updateConfig(self.config, rebuildPanelIfOpen: true)
                    self.controlClient?.sendSaveDisplay(self.config)
                }
                if normalizeAndroidResolutionMode(self.config.androidResolutionMode) == "auto"
                    && !self.inPipMode
                    && !self.mainWindow.inLiveResize
                    && !self.isLiveResizingWindow {
                    self.reportCanvasViewportSize()
                }
            }
            if self.config.isHostAndroid {
                self.canvasView.syncControllerImeState()
            }
        }
        streamClient.onFirstFrameRendered = { [weak self] in
            guard let self else { return }
            self.cancelStreamAutoRecover()
            self.isHostUpdatingState = false
            self.isSessionEndedState = false
            self.hasEstablishedSession = true
            self.hasReceivedFirstFrame = true
            self.hudController.setAdaptingResolution(false)
            self.hudController.setModalState(.hidden)
        }
        streamClient.onCursorStateChanged = { [weak self] state in
            guard let self else { return }
            let effScale = self.remoteHostScalePercent > 0 ? self.remoteHostScalePercent : self.config.scalePercent
            self.canvasView.applyRemoteCursorState(
                state,
                remoteScalePercent: effScale,
                remoteCursorRefHeightPx: self.remoteCursorRefHeightPx
            )
        }
        streamClient.onCursorMetricsChanged = { [weak self] cm in
            guard let self else { return }
            self.remoteCursorRefHeightPx = cm.cursorRefHeightPx
            self.remoteHostScalePercent = cm.hostScalePercent
            let effScale = self.remoteHostScalePercent > 0 ? self.remoteHostScalePercent : self.config.scalePercent
            self.canvasView.updateRemoteCursorMetrics(
                remoteScalePercent: effScale,
                remoteCursorRefHeightPx: self.remoteCursorRefHeightPx
            )
        }
        streamClient.onDisplayListChanged = { [weak self] list in
            guard let self else { return }
            self.hudController.updateDisplayList(list)
            if !self.mainWindow.inLiveResize && !self.isLiveResizingWindow {
                self.updateWindowAspectConstraint()
            }
        }
        streamClient.onEncoderListChanged = { [weak self] list in
            guard let self else { return }
            self.hudController.updateEncoderList(list)
            guard self.config.supportsHostVideoEncoderSelection else { return }
            if list.detected {
                let nextCaps = HostVideoEncoderCapabilities(
                    supported: true,
                    detected: true,
                    cpuAvailable: list.cpuAvailable,
                    hardwareEncoders: list.hardwareEncoders
                )
                if self.config.hostVideoEncoders != nextCaps {
                    self.config.hostVideoEncoders = nextCaps
                    self.controlClient?.sendSaveDisplay(self.config)
                    self.hudController.updateConfig(self.config, rebuildPanelIfOpen: true)
                }
            }
        }
        streamClient.onCaretPosChanged = { [weak self] caret in
            self?.canvasView.updateRemoteCaret(caret)
            self?.hudController.setRemoteImeShown(caret.imeShown)
        }
        streamClient.onImeToggleRequested = { [weak self] mode in
            guard let self, self.config.isHostAndroid else { return }
            self.canvasView.toggleControllerImeMode(requestedMode: mode)
        }
        streamClient.onTunnelMetrics = { [weak self] metrics in
            self?.hudController.updateTunnelMetrics(metrics)
        }
        streamClient.onDecodeStats = { [weak self] fps, mbps in
            guard let self else { return }
            self.hudController.updateDecodeStats(
                fps: fps,
                mbps: mbps,
                streamW: self.currentStreamW,
                streamH: self.currentStreamH,
                captureW: 0,
                captureH: 0,
                isHevc: self.currentStreamIsHevc
            )
        }
        streamClient.onHevcFallbackToH264 = { [weak self] in
            guard let self else { return }
            self.config.preferHevc = false
            self.currentStreamIsHevc = false
            self.hudController.updateConfig(self.config, rebuildPanelIfOpen: true)
            self.hudController.showToast("HEVC 硬解异常，已自动切换到 H.264 兼容性模式")
        }
        streamClient.onHostUpdating = { [weak self] in
            guard let self, !self.isSessionEndedState else { return }
            if self.inPipMode {
                self.exitFloatingPipMode()
            }
            self.cancelStreamAutoRecover()
            self.isHostUpdatingState = true
            self.hasReceivedFirstFrame = false
            self.canvasView.clearAllInputState()
            self.remoteCursorRefHeightPx = 0
            self.remoteHostScalePercent = 0
            self.canvasView.resetRemoteCursorState()
            self.hudController.setRemoteImeShown(false)
            self.hudController.setImeComposition(text: "", cursorPos: 0, avoidRectAppKit: ViewerWindowRect(x: 0, y: 0, width: 2, height: 20), canvasSize: .zero)
            self.hudController.setModalState(.hostUpdating(waitSec: 0, message: "更新完成后将自动重连"))
        }
        streamClient.onAwaitingConsent = { [weak self] hostName, _ in
            guard let self, !self.hasVideoInfo, !self.isSessionEndedState, !self.isHostUpdatingState else { return }
            if self.inPipMode {
                self.exitFloatingPipMode()
            }
            self.cancelStreamAutoRecover()
            let target = hostName.isEmpty ? self.config.profileName : hostName
            let msg = target.isEmpty ? "等待对方确认屏幕共享…" : "等待 \(target) 确认屏幕共享…"
            self.hudController.setModalState(.connecting(message: msg))
        }
        streamClient.onSessionEnded = { [weak self] reason, by in
            guard let self else { return }
            if self.inPipMode {
                self.exitFloatingPipMode()
            }
            self.cancelStreamAutoRecover()
            self.isSessionEndedState = true
            self.isHostUpdatingState = false
            self.hasVideoInfo = false
            self.hasReceivedFirstFrame = false
            self.canvasView.clearAllInputState()
            self.remoteCursorRefHeightPx = 0
            self.remoteHostScalePercent = 0
            self.canvasView.resetRemoteCursorState()
            self.hudController.setRemoteImeShown(false)
            self.hudController.setImeComposition(text: "", cursorPos: 0, avoidRectAppKit: ViewerWindowRect(x: 0, y: 0, width: 2, height: 20), canvasSize: .zero)
            self.hudController.setModalState(.sessionEnded(reason: reason, by: by, message: ""))
        }
        streamClient.onStreamTransportDropped = { [weak self] _ in
            guard let self else { return }
            if self.inPipMode {
                self.exitFloatingPipMode()
            }
            self.scheduleStreamAutoRecoverIfNeeded(delay: 1.8)
        }
        streamClient.onResolutionAdaptingChanged = { [weak self] adapting in
            self?.hudController.setAdaptingResolution(adapting)
        }

        floatingController.onRestoreMainWindow = { [weak self] in
            self?.exitFloatingPipMode()
        }
        floatingController.onDisconnectRequested = { [weak self] in
            self?.hudDidRequestDisconnect()
        }
        floatingController.onToggleAudioRequested = { [weak self] in
            guard let self else { return }
            var updated = self.config
            updated.redirectAudio.toggle()
            self.hudDidUpdateConfig(updated, sendToRemote: true, saveToBridge: true)
            self.hudController.updateConfig(self.config, rebuildPanelIfOpen: true)
        }
    }

    private func wireControlClient() {
        controlClient?.onDisconnected = { [weak self] in
            guard let self, !self.shuttingDown else { return }
            self.controlClient = nil
            if !self.hasReceivedFirstFrame && !self.isSessionEndedState && !self.isHostUpdatingState {
                self.cancelStreamAutoRecover()
                if self.config.host.isEmpty || self.config.port <= 0 {
                    self.hudController.setModalState(.connecting(message: "主程序控制通道已断开，无法继续建立连接"))
                } else {
                    self.hudController.showToast("主程序控制通道已断开，尝试直连当前媒体端点")
                }
            } else {
                self.hudController.showToast("主程序控制通道已断开")
            }
        }
        controlClient?.onMessage = { [weak self] msg in
            guard let self else { return }
            switch msg {
            case let .stats(tm, themeMode, lightTheme):
                self.streamClient.updateRTT(tm.rttMs)
                if let proto = tm.sessionProtocol, !proto.isEmpty {
                    self.config.sessionProtocol = proto
                }
                if let mode = tm.transportMode, !mode.isEmpty {
                    self.config.transportMode = mode
                }
                if let autoSw = tm.autoSwitchRelay {
                    self.config.autoSwitchRelay = autoSw
                }
                if let agg = tm.aggressivePunch {
                    self.config.aggressivePunch = agg
                }
                if let pre = tm.idlePrewarmMode, !pre.isEmpty {
                    self.config.idlePrewarmMode = pre
                }
                if let str = tm.punchStrength, !str.isEmpty {
                    self.config.punchStrength = str
                }
                if let srv = tm.tunnelServer {
                    self.config.tunnelServer = srv
                }
                if let port = tm.tunnelPort, port > 0 {
                    self.config.tunnelPort = port
                }
                if let room = tm.tunnelRoom, !room.isEmpty {
                    self.config.tunnelRoom = room
                }
                if let tok = tm.hasTunnelToken {
                    self.config.hasTunnelToken = tok
                }
                if let pwd = tm.hasPassword {
                    self.config.hasPassword = pwd
                }
                if let ids = tm.relayPoolIds {
                    self.config.relayPoolIds = ids
                }
                if let pool = tm.relayPool {
                    self.config.relayPool = pool
                }
                self.config.portForwards = tm.portForwards
                self.hudController.updateConfig(self.config, rebuildPanelIfOpen: false)
                self.hudController.updateTelemetry(tm)
                if let themeMode {
                    self.hudController.updateTheme(mode: themeMode, lightTheme: lightTheme)
                }
                if let uiFont = tm.uiFont {
                    self.config.uiFont = uiFont
                    self.hudController.updateUiFont(uiFont)
                }
                if self.floatingController.isVisible {
                    let rttStr = tm.rttMs > 0 ? String(format: "%.0fms", tm.rttMs) : "--"
                    let meta = "\(tm.modeLabel.isEmpty ? "已连接" : tm.modeLabel) · \(rttStr)"
                    self.floatingController.updateTelemetry(
                        title: self.config.profileName,
                        meta: meta,
                        palette: self.hudController.currentPalette()
                    )
                }

            case let .reconnect(host, port):
                self.isHostUpdatingState = false
                self.isSessionEndedState = false
                self.config.host = host
                self.config.port = port
                self.hasVideoInfo = false
                self.hasReceivedFirstFrame = false
                self.needSyncAndroidHostToggles = true
                self.hudController.setModalState(.reconnecting(message: "正在重新连接远程画面..."))
                self.scheduleStreamAutoRecoverIfNeeded(delay: 8.0)
                self.streamClient.reconnect(host: host, port: port)

            case let .hostUpdating(waitSec, message):
                guard !self.isSessionEndedState else { break }
                self.cancelStreamAutoRecover()
                self.isHostUpdatingState = true
                self.hasReceivedFirstFrame = false
                self.canvasView.clearAllInputState()
                self.hudController.setModalState(.hostUpdating(waitSec: waitSec, message: message))

            case let .sessionEnded(reason, by, message):
                self.cancelStreamAutoRecover()
                self.isSessionEndedState = true
                self.isHostUpdatingState = false
                self.hasVideoInfo = false
                self.hasReceivedFirstFrame = false
                self.canvasView.clearAllInputState()
                self.hudController.setModalState(.sessionEnded(reason: reason, by: by, message: message))

            case let .setIntercept(enabled):
                let changed = (self.config.interceptSystemKeys != enabled)
                self.config.interceptSystemKeys = enabled
                self.hudController.updateConfig(self.config, rebuildPanelIfOpen: true)
                self.syncInterceptorAndWindowSize()
                if changed && (!enabled || self.shortcutInterceptor.isAccessibilityTrusted) {
                    self.hudController.notifyInterceptToggled(
                        enabled: enabled,
                        accessibilityGranted: self.shortcutInterceptor.isAccessibilityTrusted
                    )
                }

            case let .setTheme(mode, lightTheme):
                self.hudController.updateTheme(mode: mode, lightTheme: lightTheme)

            case let .setFont(uiFont):
                self.config.uiFont = uiFont ?? ""
                self.hudController.updateUiFont(uiFont)

            case let .streamConfig(sc):
                let oldW = self.config.width
                let oldH = self.config.height
                let prevUseVdd = self.config.useVirtualDisplay
                let oldAndroidMode = normalizeAndroidResolutionMode(self.config.androidResolutionMode)
                let oldLinuxScaleMode = normalizeLinuxScaleMode(self.config.linuxScaleMode)
                if let w = sc.width { self.config.width = w }
                if let h = sc.height { self.config.height = h }
                if let sw = sc.hostScreenWidth, sw > 0 { self.config.hostScreenWidth = sw }
                if let sh = sc.hostScreenHeight, sh > 0 { self.config.hostScreenHeight = sh }
                if let am = sc.androidResolutionMode, !am.isEmpty {
                    self.config.androidResolutionMode = normalizeAndroidResolutionMode(am)
                }
                if let lm = sc.linuxScaleMode, !lm.isEmpty {
                    self.config.linuxScaleMode = normalizeLinuxScaleMode(lm)
                }
                self.config.dynamicResolution = (self.config.width <= 0 || self.config.height <= 0)
                if let s = sc.scalePercent { self.config.scalePercent = s }
                if let fps = sc.streamFps { self.config.streamFps = fps }
                if let bps = sc.targetBitrateMbps { self.config.targetBitrateMbps = bps }
                let prevEncoder = normalizeViewerVideoEncoder(self.config.videoEncoder)
                if let hevc = sc.preferHevc { self.config.preferHevc = hevc }
                if let enc = sc.videoEncoder { self.config.videoEncoder = normalizeViewerVideoEncoder(enc) }
                let encoderPrefChanged = (self.config.videoEncoder != prevEncoder)
                if let vd = sc.useVirtualDisplay { self.config.useVirtualDisplay = vd }
                if let priv = sc.privacyScreen { self.config.privacyScreen = priv }
                if let aud = sc.redirectAudio { self.config.redirectAudio = aud }
                if let vol = sc.audioVolume {
                    self.config.audioVolume = clampAudioVolume(vol)
                    self.streamClient.setAudioVolume(self.config.audioVolume)
                }
                if let micCodec = sc.microphoneCodec {
                    self.config.microphoneCodec = normalizeMicrophoneCodec(micCodec)
                    self.streamClient.setMicrophoneCodec(self.config.microphoneCodec)
                }
                if let showMicFloating = sc.showMicFloatingButton {
                    self.config.showMicFloatingButton = showMicFloating
                }
                if let clip = sc.redirectClipboard { self.config.redirectClipboard = clip }
                if let lock = sc.lockOnDisconnect { self.config.lockOnDisconnect = lock }
                if let reqAuth = sc.requireAuthBeforeConnect { self.config.requireAuthBeforeConnect = reqAuth }
                if let blk = sc.blockHostInput { self.config.blockHostInput = blk }
                if let muteUnfocused = sc.muteWhenUnfocused {
                    self.config.muteWhenUnfocused = muteUnfocused
                }
                var dispSelChanged = false
                if let selId = sc.selectedDisplayId {
                    if self.config.selectedDisplayId != selId {
                        self.config.selectedDisplayId = selId
                        dispSelChanged = true
                    }
                }
                if let ovs = sc.displayOverrides {
                    if self.config.displayOverrides != ovs {
                        self.config.displayOverrides = ovs
                        dispSelChanged = true
                    }
                }
                if self.config.isHostAndroid {
                    if let keep = sc.androidKeepUnlocked {
                        let changed = (self.config.androidKeepUnlocked != keep)
                        self.config.androidKeepUnlocked = keep
                        if changed && self.hasVideoInfo {
                            self.streamClient.sendSpecialAction(
                                keep ? SpecialAction.androidKeepUnlockedOn : SpecialAction.androidKeepUnlockedOff
                            )
                        }
                    }
                    if let dim = sc.androidDimScreen {
                        let changed = (self.config.androidDimScreen != dim)
                        self.config.androidDimScreen = dim
                        if changed && self.hasVideoInfo {
                            self.streamClient.sendSpecialAction(
                                dim ? SpecialAction.androidDimScreenOn : SpecialAction.androidDimScreenOff
                            )
                        }
                    }
                    if let bottomNav = sc.androidBottomNav {
                        let prevReserve = self.currentAndroidBottomNavReservePoints()
                        let changed = (self.config.androidBottomNav != bottomNav)
                        self.config.androidBottomNav = bottomNav
                        if changed {
                            self.syncAndroidBottomNavLayout(resizeWindowDelta: true, prevReservePoints: prevReserve)
                        }
                    }
                } else {
                    self.config.androidKeepUnlocked = false
                    self.config.androidDimScreen = false
                    self.config.androidBottomNav = false
                }
                let androidModeChanged = self.config.isHostAndroid
                    && normalizeAndroidResolutionMode(self.config.androidResolutionMode) != oldAndroidMode
                let linuxScaleModeChanged = self.config.isHostLinux
                    && normalizeLinuxScaleMode(self.config.linuxScaleMode) != oldLinuxScaleMode
                if (self.config.width > 0 && self.config.height > 0 && (self.config.width != oldW || self.config.height != oldH))
                    || androidModeChanged
                    || linuxScaleModeChanged {
                    self.hudController.setAdaptingResolution(true)
                }
                self.streamClient.applyConfig(self.config)
                if self.config.supportsHostVideoEncoderSelection && encoderPrefChanged {
                    self.streamClient.setVideoEncoder(encoderPref: self.config.videoEncoder)
                }
                if !self.config.isHostAndroid && (dispSelChanged || prevUseVdd != self.config.useVirtualDisplay) {
                    let targetId = self.config.selectedDisplayId
                    if targetId == "vdd" || (targetId.isEmpty && self.config.useVirtualDisplay) {
                        self.streamClient.selectDisplay(
                            displayId: targetId,
                            width: self.config.width,
                            height: self.config.height,
                            scalePercent: self.config.scalePercent
                        )
                    } else {
                        let ov = self.config.overrideForDisplay(targetId)
                        self.streamClient.selectDisplay(
                            displayId: targetId,
                            width: ov.width,
                            height: ov.height,
                            scalePercent: ov.scalePercent,
                            followWindow: ov.followWindow
                        )
                    }
                }
                self.floatingController.updateAudioEnabled(self.config.redirectAudio)
                self.hudController.updateConfig(self.config, rebuildPanelIfOpen: true)
                self.updateWindowAspectConstraint()

            case let .noticeAlert(cmd, message):
                let trimmed = message.trimmingCharacters(in: .whitespacesAndNewlines)
                let resolved: String
                if !trimmed.isEmpty {
                    resolved = trimmed
                } else if cmd == "route_switch_failed" {
                    resolved = "切换线路失败"
                } else if cmd == "port_forwards_failed" {
                    resolved = "端口映射设置失败"
                } else {
                    resolved = ""
                }
                if !resolved.isEmpty {
                    let duration: TimeInterval = (cmd == "file_transfer_notice") ? 4.5 : 5.0
                    self.hudController.showToast(resolved)
                    self.hudController.setTransientStatusNotice(resolved, duration: duration)
                }

            case .focus:
                self.bringViewerWindowToFront()

            case .close:
                self.performShutdownAndTerminate(notifyBridge: false)

            case .unknown:
                break
            }
        }
    }

    // MARK: - Window Modes, Menus & Helpers

    private var prePipFullscreen: Bool = false

    private func enterFloatingPipMode() {
        streamClient.setMicrophoneEnabled(false)
        captureNormalContentSize()
        prePipFullscreen = isFullscreenMode
        inPipMode = true
        syncAndroidBottomNavLayout(resizeWindowDelta: false, prevReservePoints: 0)
        canvasView.clearAllInputState()
        if isFullscreenMode {
            setBorderlessFullscreen(false, persistToBridge: false)
        }
        let sourceScreen = mainWindow.screen ?? activeTargetScreen()
        let snapshot = primaryRenderer?.snapshotCurrentPixelBuffer()
        mainWindow.orderOut(nil)
        floatingController.show(
            streamWidth: currentStreamW,
            streamHeight: currentStreamH,
            title: config.profileName.isEmpty ? "LDQ远程" : config.profileName,
            meta: "小窗监控中",
            palette: hudController.currentPalette(),
            preferredScreen: sourceScreen
        )
        floatingController.updateAudioEnabled(config.redirectAudio)
        streamClient.setRenderer(floatingController.renderer)
        if let snapshot {
            floatingController.renderer?.present(pixelBuffer: snapshot)
        }
        syncInterceptorAndWindowSize()
    }

    private func exitFloatingPipMode() {
        let shouldRestoreFullscreen = prePipFullscreen
        prePipFullscreen = false
        inPipMode = false
        syncAndroidBottomNavLayout(resizeWindowDelta: false, prevReservePoints: 0)
        let snapshot = floatingController.renderer?.snapshotCurrentPixelBuffer()
        floatingController.hide()
        streamClient.setRenderer(primaryRenderer)
        if let snapshot {
            primaryRenderer?.present(pixelBuffer: snapshot)
        }
        mainWindow.makeKeyAndOrderFront(nil)
        mainWindow.makeFirstResponder(canvasView)
        NSApp.activate(ignoringOtherApps: true)
        if shouldRestoreFullscreen {
            setBorderlessFullscreen(true, persistToBridge: false)
        }
        updateWindowAspectConstraint()
        reportCanvasViewportSize()
        syncInterceptorAndWindowSize()
    }

    private func currentAndroidBottomNavReservePoints() -> Double {
        (!inPipMode && config.isHostAndroid && config.androidBottomNav) ? hudAndroidBottomNavBarHeight : 0.0
    }

    private func syncAndroidBottomNavLayout(resizeWindowDelta: Bool, prevReservePoints: Double) {
        let nextReserve = currentAndroidBottomNavReservePoints()
        canvasView?.bottomReservePoints = CGFloat(nextReserve)
        primaryRenderer?.updateBottomReservePoints(nextReserve)
        if resizeWindowDelta,
           abs(nextReserve - prevReservePoints) > 0.1,
           mainWindow != nil,
           !isFullscreenMode,
           !mainWindow.styleMask.contains(.fullScreen),
           !inPipMode,
           !mainWindow.isZoomed {
            let visible = activeTargetScreen()?.visibleFrame ?? mainWindow.frame
            let frame = mainWindow.frame
            let contentRect = mainWindow.contentRect(forFrameRect: frame)
            let chromeW = max(0.0, Double(frame.width - contentRect.width))
            let chromeH = max(0.0, Double(frame.height - contentRect.height))
            let curVideoW = max(1.0, Double(contentRect.width))
            let curVideoH = max(1.0, Double(contentRect.height) - prevReservePoints)
            let desiredH = curVideoH + nextReserve + chromeH
            let maxH = max(240.0, Double(visible.height))
            let nextFrameH = min(desiredH, maxH)
            let nextVideoH = max(1.0, nextFrameH - chromeH - nextReserve)
            var nextFrameW = max(180.0, Double(frame.width))
            if desiredH > maxH,
               let aspect = currentLockedWindowAspect(),
               aspect.width > 0, aspect.height > 0 {
                let ratio = Double(aspect.width) / Double(aspect.height)
                nextFrameW = min(max(180.0, (nextVideoH * ratio).rounded() + chromeW), Double(visible.width))
            }
            let nextX = min(max(Double(frame.minX), Double(visible.minX)), max(Double(visible.minX), Double(visible.maxX) - nextFrameW))
            // Keep window top edge anchored (AppKit maxY) so the video stays stationary while the bottom bar expands/collapses.
            let desiredY = Double(frame.maxY) - nextFrameH
            let nextY = min(max(desiredY, Double(visible.minY)), max(Double(visible.minY), Double(visible.maxY) - nextFrameH))
            suppressDynamicViewportSync = true
            mainWindow.setFrame(NSRect(x: nextX, y: nextY, width: nextFrameW, height: nextFrameH), display: true)
            suppressDynamicViewportSync = false
        }
        hudController.layoutOverlaySubviews()
        if mainWindow != nil {
            updateWindowAspectConstraint()
        }
    }

    private func resolveActivePhysicalDisplayId() -> String? {
        let sel = config.selectedDisplayId.trimmingCharacters(in: .whitespacesAndNewlines)
        if !sel.isEmpty && sel != "vdd" {
            return sel
        }
        if let active = streamClient.activeDisplayId(), !active.isEmpty && active != "vdd" {
            return active
        }
        return nil
    }

    private func currentLockedWindowAspect() -> (width: Int, height: Int)? {
        let isPhys = !config.isHostAndroid && streamClient.isActiveDisplayPhysical()
        let isPhysFollow = isPhys && streamClient.isActivePhysicalDisplayFollowWindow()
        let effCfgW: Int
        let effCfgH: Int
        if isPhys && !isPhysFollow {
            let ov = resolveActivePhysicalDisplayId().map { config.overrideForDisplay($0) }
            effCfgW = ov?.width ?? 0
            effCfgH = ov?.height ?? 0
        } else {
            effCfgW = config.width
            effCfgH = config.height
        }
        return resolveLockedWindowAspectSize(
            configWidth: effCfgW,
            configHeight: effCfgH,
            streamWidth: currentStreamW,
            streamHeight: currentStreamH,
            hasVideoInfo: hasVideoInfo,
            isAdaptingResolution: hudController.isAdaptingResolution,
            lockToStreamAspectWhenDynamic: config.isHostAndroid,
            physicalDisplayFollowWindow: isPhysFollow,
            physicalDisplayLocked: isPhys && !isPhysFollow
        )
    }

    private func updateWindowAspectConstraint() {
        guard mainWindow != nil else { return }
        if isFullscreenMode || mainWindow.styleMask.contains(.fullScreen) || inPipMode {
            mainWindow.contentMinSize = NSSize(width: 320, height: 240)
            mainWindow.contentMaxSize = NSSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
            mainWindow.contentAspectRatio = .zero
            mainWindow.resizeIncrements = NSSize(width: 1, height: 1)
            return
        }
        guard !mainWindow.inLiveResize && !isLiveResizingWindow else { return }

        let visible = activeTargetScreen()?.visibleFrame ?? mainWindow.frame
        let frame = mainWindow.frame
        let contentRect = mainWindow.contentRect(forFrameRect: frame)
        let chromeW = max(0.0, Double(frame.width - contentRect.width))
        let navReserve = currentAndroidBottomNavReservePoints()
        let chromeH = max(0.0, Double(frame.height - contentRect.height)) + navReserve

        guard let aspect = currentLockedWindowAspect() else {
            let bounds = resolveWindowContentMinMaxSizes(
                aspectW: 0,
                aspectH: 0,
                visibleW: Double(visible.width),
                visibleH: Double(visible.height),
                chromeW: chromeW,
                chromeH: chromeH
            )
            mainWindow.contentMinSize = NSSize(width: bounds.minW, height: bounds.minH + navReserve)
            mainWindow.contentMaxSize = NSSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
            mainWindow.contentAspectRatio = .zero
            mainWindow.resizeIncrements = NSSize(width: 1, height: 1)
            return
        }

        let bounds = resolveWindowContentMinMaxSizes(
            aspectW: aspect.width,
            aspectH: aspect.height,
            visibleW: Double(visible.width),
            visibleH: Double(visible.height),
            chromeW: chromeW,
            chromeH: chromeH
        )
        mainWindow.contentMinSize = NSSize(width: bounds.minW, height: bounds.minH + navReserve)
        mainWindow.contentMaxSize = NSSize(width: bounds.maxW, height: bounds.maxH + navReserve)
        // Clear AppKit's built-in contentAspectRatio so it never fights windowWillResize or breaks aspect at maxH.
        mainWindow.contentAspectRatio = .zero
        mainWindow.resizeIncrements = NSSize(width: 1, height: 1)
        guard !mainWindow.isZoomed else { return }

        if let snapped = snapWindowedFrameToFixedAspect(
            currentX: Double(frame.origin.x),
            currentY: Double(frame.origin.y),
            currentW: Double(frame.width),
            currentH: Double(frame.height),
            chromeW: chromeW,
            chromeH: chromeH,
            aspectW: aspect.width,
            aspectH: aspect.height,
            visibleMinX: Double(visible.minX),
            visibleMinY: Double(visible.minY),
            visibleW: Double(visible.width),
            visibleH: Double(visible.height)
        ) {
            suppressDynamicViewportSync = true
            mainWindow.setFrame(
                NSRect(x: snapped.x, y: snapped.y, width: snapped.width, height: snapped.height),
                display: true
            )
            suppressDynamicViewportSync = false
            hudController.layoutOverlaySubviews()
            reportCanvasViewportSize(allowDynamicSync: false)
        }
    }

    private func isDynamicViewportSyncEnabled() -> Bool {
        if config.isHostAndroid {
            return normalizeAndroidResolutionMode(config.androidResolutionMode) == "auto"
        }
        if streamClient.isActivePhysicalDisplayFollowWindow() {
            return true
        }
        return !streamClient.isActiveDisplayPhysical() && config.width == 0 && config.height == 0 && config.dynamicResolution
    }

    private func scheduleDiscreteAspectSnapFallback() {
        discreteSnapWorkItem?.cancel()
        let work = DispatchWorkItem { [weak self] in
            guard let self else { return }
            self.discreteSnapWorkItem = nil
            guard self.hostDiscreteResolution, self.hasVideoInfo, self.isDynamicViewportSyncEnabled() else { return }
            self.snapWindowToHostStreamAspectIfNeeded()
        }
        discreteSnapWorkItem = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.9, execute: work)
    }

    private func snapWindowToHostStreamAspectIfNeeded() {
        guard mainWindow != nil,
              hasVideoInfo,
              currentStreamW > 0,
              currentStreamH > 0,
              !isFullscreenMode,
              !mainWindow.styleMask.contains(.fullScreen),
              !inPipMode,
              !mainWindow.isZoomed,
              !mainWindow.inLiveResize,
              !isLiveResizingWindow else {
            return
        }
        let visible = activeTargetScreen()?.visibleFrame ?? mainWindow.frame
        let frame = mainWindow.frame
        let contentRect = mainWindow.contentRect(forFrameRect: frame)
        let chromeW = max(0.0, Double(frame.width - contentRect.width))
        let navReserve = currentAndroidBottomNavReservePoints()
        let chromeH = max(0.0, Double(frame.height - contentRect.height)) + navReserve
        if let snapped = snapWindowedFrameToFixedAspect(
            currentX: Double(frame.origin.x),
            currentY: Double(frame.origin.y),
            currentW: Double(frame.width),
            currentH: Double(frame.height),
            chromeW: chromeW,
            chromeH: chromeH,
            aspectW: currentStreamW,
            aspectH: currentStreamH,
            visibleMinX: Double(visible.minX),
            visibleMinY: Double(visible.minY),
            visibleW: Double(visible.width),
            visibleH: Double(visible.height),
            aspectToleranceRatio: 0.002
        ) {
            suppressDynamicViewportSync = true
            mainWindow.setFrame(
                NSRect(x: snapped.x, y: snapped.y, width: snapped.width, height: snapped.height),
                display: true
            )
            suppressDynamicViewportSync = false
            hudController.layoutOverlaySubviews()
            reportCanvasViewportSize(allowDynamicSync: false)
        }
    }

    private func reportCanvasViewportSize(allowDynamicSync: Bool? = nil) {
        let scale = max(1.0, Double(mainWindow.backingScaleFactor))
        let w = Int((Double(canvasView.bounds.width) * scale).rounded())
        let h = Int((Double(canvasView.bounds.height) * scale).rounded())
        streamClient.updateClientViewportSize(width: w, height: h, allowDynamicSync: allowDynamicSync ?? !inPipMode)
    }

    private func computeAudioWindowFocused() -> Bool {
        if inPipMode {
            return true
        }
        guard NSApp.isActive else { return false }
        return mainWindow != nil && !mainWindow.isMiniaturized && NSApp.keyWindow != nil
    }

    private func syncAudioFocusMuteState() {
        let shouldFocusMute = config.muteWhenUnfocused && !computeAudioWindowFocused()
        streamClient.setLocalAudioMuted(shouldFocusMute)
    }

    private func syncInterceptorAndWindowSize() {
        syncAudioFocusMuteState()
        let focused = mainWindow.isKeyWindow && NSApp.isActive && !inPipMode
        let interceptEnabled = config.interceptSystemKeys && !isViewOnlyMode
        shortcutInterceptor.updateState(
            enabled: interceptEnabled,
            focused: focused,
            panelOpen: hudController.isPanelOpen
        )
        let active = interceptEnabled
            && focused
            && !hudController.isPanelOpen
            && !shortcutInterceptor.isTempBypassed
            && shortcutInterceptor.isTapActive
        hudController.setInterceptActive(active)
        if config.isHostAndroid {
            canvasView.syncControllerImeState()
        }
    }

    private func startFocusAndLockObservers() {
        let nc = NotificationCenter.default
        if appResignObserver == nil {
            appResignObserver = nc.addObserver(
                forName: NSApplication.didResignActiveNotification,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                self?.handleFocusOrSessionLost()
            }
        }
        if appBecomeObserver == nil {
            appBecomeObserver = nc.addObserver(
                forName: NSApplication.didBecomeActiveNotification,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                self?.syncInterceptorAndWindowSize()
            }
        }
        if sessionResignObserver == nil {
            sessionResignObserver = NSWorkspace.shared.notificationCenter.addObserver(
                forName: NSWorkspace.sessionDidResignActiveNotification,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                self?.handleFocusOrSessionLost()
            }
        }
        if screenLockObserver == nil {
            screenLockObserver = DistributedNotificationCenter.default().addObserver(
                forName: Notification.Name("com.apple.screenIsLocked"),
                object: nil,
                queue: .main
            ) { [weak self] _ in
                self?.handleFocusOrSessionLost()
            }
        }
    }

    private func handleFocusOrSessionLost() {
        if isFullscreenMode {
            NSApp.presentationOptions = []
        }
        canvasView.clearAllInputState()
        syncInterceptorAndWindowSize()
        if config.isHostAndroid {
            streamClient.sendControllerImeState(.unknown)
        }
    }

    private func startNetworkPathMonitor() {
        let monitor = NWPathMonitor()
        monitor.pathUpdateHandler = { [weak self] path in
            let label: String
            if path.status != .satisfied {
                label = "Offline"
            } else if path.usesInterfaceType(.wifi) {
                label = "Wi-Fi"
            } else if path.usesInterfaceType(.wiredEthernet) {
                label = "Ethernet"
            } else if path.usesInterfaceType(.cellular) {
                label = "Mobile Data"
            } else {
                label = "Network"
            }
            DispatchQueue.main.async { [weak self] in
                self?.hudController.setLocalNetworkLabel(label)
            }
        }
        monitor.start(queue: DispatchQueue.global(qos: .utility))
        pathMonitor = monitor
    }

    private func resolvedWindowTitle() -> String {
        config.profileName.isEmpty ? "LDQ远程桌面" : "LDQ远程桌面 - \(config.profileName)"
    }

    private func hasVirtualDisplayActive() -> Bool {
        NSScreen.screens.contains { $0.localizedName == "LDQ 虚拟显示器" }
    }

    private func activeDisplayScreens() -> [NSScreen] {
        let allScreens = NSScreen.screens
        guard !allScreens.isEmpty else { return [] }
        let activeIndices = resolveActiveFloatingScreenIndices(displayNames: allScreens.map(\.localizedName))
        let filtered = activeIndices.compactMap { idx -> NSScreen? in
            (idx >= 0 && idx < allScreens.count) ? allScreens[idx] : nil
        }
        return filtered.isEmpty ? allScreens : filtered
    }

    private func activeTargetScreen() -> NSScreen? {
        let allowed = activeDisplayScreens()
        if let winScreen = mainWindow?.screen, allowed.contains(winScreen) {
            return winScreen
        }
        if let keyScreen = NSScreen.main, allowed.contains(keyScreen) {
            return keyScreen
        }
        return allowed.first ?? NSScreen.main ?? NSScreen.screens.first
    }

    private func startScreenParametersObserver() {
        guard screenParamsObserver == nil else { return }
        screenParamsObserver = NotificationCenter.default.addObserver(
            forName: NSApplication.didChangeScreenParametersNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.handleScreenParametersChanged()
        }
    }

    private func handleScreenParametersChanged() {
        guard !shuttingDown else { return }
        if inPipMode {
            floatingController.handleScreenParametersChanged()
            return
        }
        guard mainWindow != nil else { return }
        guard let targetScreen = activeTargetScreen() else { return }

        if isFullscreenMode {
            guard !mainWindow.styleMask.contains(.fullScreen) else { return }
            let fs = resolveBorderlessFullscreenRect(
                screenX: Double(targetScreen.frame.origin.x),
                screenY: Double(targetScreen.frame.origin.y),
                screenW: Double(targetScreen.frame.width),
                screenH: Double(targetScreen.frame.height)
            )
            let targetRect = NSRect(x: fs.x, y: fs.y, width: fs.width, height: fs.height)
            if !mainWindow.frame.equalTo(targetRect) {
                mainWindow.setFrame(targetRect, display: true)
                hudController.layoutOverlaySubviews()
                reportCanvasViewportSize()
            }
            if mainWindow.isKeyWindow || NSApp.isActive {
                NSApp.presentationOptions = [.autoHideMenuBar, .autoHideDock]
            }
            return
        }

        let visible = targetScreen.visibleFrame
        let cur = mainWindow.frame
        let minDim = mainWindow.contentMinSize
        let clamped = clampWindowedFrameToVisibleScreen(
            currentX: Double(cur.origin.x),
            currentY: Double(cur.origin.y),
            currentW: Double(cur.width),
            currentH: Double(cur.height),
            visibleMinX: Double(visible.minX),
            visibleMinY: Double(visible.minY),
            visibleW: Double(visible.width),
            visibleH: Double(visible.height),
            minW: max(180.0, Double(minDim.width)),
            minH: max(240.0, Double(minDim.height)),
            shrinkIfCoversScreen: false
        )
        let nextRect = NSRect(x: clamped.x, y: clamped.y, width: clamped.width, height: clamped.height)
        if abs(cur.origin.x - nextRect.origin.x) >= 1.0
            || abs(cur.origin.y - nextRect.origin.y) >= 1.0
            || abs(cur.width - nextRect.width) >= 1.0
            || abs(cur.height - nextRect.height) >= 1.0 {
            suppressDynamicViewportSync = true
            mainWindow.setFrame(nextRect, display: true)
            suppressDynamicViewportSync = false
            hudController.layoutOverlaySubviews()
            reportCanvasViewportSize(allowDynamicSync: false)
        }
    }

    private func toggleBorderlessFullscreen(persistToBridge: Bool = true) {
        if mainWindow.styleMask.contains(.fullScreen) {
            mainWindow.toggleFullScreen(nil)
            return
        }
        setBorderlessFullscreen(!isFullscreenMode, persistToBridge: persistToBridge)
    }

    private func setBorderlessFullscreen(_ enabled: Bool, persistToBridge: Bool = false) {
        if mainWindow.styleMask.contains(.fullScreen) {
            if !enabled {
                mainWindow.toggleFullScreen(nil)
            }
            return
        }
        guard enabled != isFullscreenMode else { return }
        let targetScreen = activeTargetScreen()
        if enabled {
            captureNormalContentSize()
            windowedFrame = mainWindow.frame
            let screenFrame = targetScreen?.frame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
            let fs = resolveBorderlessFullscreenRect(
                screenX: Double(screenFrame.origin.x),
                screenY: Double(screenFrame.origin.y),
                screenW: Double(screenFrame.width),
                screenH: Double(screenFrame.height)
            )
            isFullscreenMode = true
            config.fullscreen = true
            mainWindow.styleMask = [.borderless]
            mainWindow.resizeIncrements = NSSize(width: 1, height: 1)
            mainWindow.setFrame(NSRect(x: fs.x, y: fs.y, width: fs.width, height: fs.height), display: true)
            if mainWindow.isKeyWindow || NSApp.isActive {
                NSApp.presentationOptions = [.autoHideMenuBar, .autoHideDock]
            }
        } else {
            isFullscreenMode = false
            config.fullscreen = false
            NSApp.presentationOptions = []
            mainWindow.level = .normal
            mainWindow.styleMask = windowedStyleMask
            mainWindow.collectionBehavior = [.fullScreenPrimary]
            mainWindow.title = resolvedWindowTitle()
            mainWindow.titleVisibility = .visible
            mainWindow.titlebarAppearsTransparent = false
            let visible = targetScreen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
            let full = targetScreen?.frame ?? visible
            let baseRect = windowedFrame ?? NSRect(
                x: visible.midX - min(1280, visible.width * 0.80) * 0.5,
                y: visible.midY - min(800, visible.height * 0.80) * 0.5,
                width: min(max(960, visible.width * 0.80), 1440),
                height: min(max(600, visible.height * 0.80), 920)
            )
            let clamped = clampWindowedFrameToVisibleScreen(
                currentX: Double(baseRect.origin.x),
                currentY: Double(baseRect.origin.y),
                currentW: Double(baseRect.width),
                currentH: Double(baseRect.height),
                visibleMinX: Double(visible.minX),
                visibleMinY: Double(visible.minY),
                visibleW: Double(visible.width),
                visibleH: Double(visible.height),
                fullScreenW: Double(full.width),
                fullScreenH: Double(full.height),
                shrinkIfCoversScreen: true
            )
            mainWindow.setFrame(NSRect(x: clamped.x, y: clamped.y, width: clamped.width, height: clamped.height), display: true)
            updateWindowAspectConstraint()
        }
        mainWindow.makeKeyAndOrderFront(nil)
        if !hudController.isPanelOpen {
            mainWindow.makeFirstResponder(canvasView)
        }
        NSApp.activate(ignoringOtherApps: true)
        hudController.updateConfig(config, rebuildPanelIfOpen: false)
        hudController.setFullscreenState(isFullscreenMode)
        hudController.layoutOverlaySubviews()
        reportCanvasViewportSize()
        if persistToBridge {
            controlClient?.sendSaveDisplay(config)
        }
    }

    private func ensureMainWindowVisibleForRecall(preferCursorScreen: Bool = false) {
        guard mainWindow != nil, !isFullscreenMode, !mainWindow.styleMask.contains(.fullScreen) else { return }
        let allowedScreens = activeDisplayScreens()
        guard !allowedScreens.isEmpty else { return }

        let frame = mainWindow.frame
        let cursorScreen = allowedScreens.first(where: { $0.frame.contains(NSEvent.mouseLocation) })
        let fallbackScreen = allowedScreens.first
        let primaryVisible = (cursorScreen ?? fallbackScreen)?.visibleFrame
        let titleBarHitBand = NSRect(
            x: frame.minX + min(24.0, frame.width * 0.2),
            y: frame.maxY - min(36.0, frame.height * 0.5),
            width: max(20.0, frame.width - min(48.0, frame.width * 0.4)),
            height: min(36.0, frame.height * 0.5)
        )
        let intersectsAnyAllowedScreen = allowedScreens.contains { scr in
            scr.visibleFrame.intersects(titleBarHitBand)
        }
        let targetScreenForMove: NSScreen? = preferCursorScreen ? (cursorScreen ?? fallbackScreen) : nil
        let curScreenAllowed = mainWindow.screen.map { allowedScreens.contains($0) } ?? false
        let movedFromOtherScreen = (preferCursorScreen && targetScreenForMove != nil && mainWindow.screen != targetScreenForMove)
            || (!curScreenAllowed)
        let targetVisible: NSRect
        if !intersectsAnyAllowedScreen || movedFromOtherScreen {
            targetVisible = (targetScreenForMove ?? fallbackScreen)?.visibleFrame ?? primaryVisible ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        } else if let curScr = mainWindow.screen, allowedScreens.contains(curScr) {
            targetVisible = curScr.visibleFrame
        } else {
            targetVisible = primaryVisible ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        }
        let minDim = mainWindow.contentMinSize
        let baseX = (movedFromOtherScreen || !intersectsAnyAllowedScreen) ? Double(targetVisible.midX - frame.width * 0.5) : Double(frame.origin.x)
        let baseY = (movedFromOtherScreen || !intersectsAnyAllowedScreen) ? Double(targetVisible.midY - frame.height * 0.5) : Double(frame.origin.y)
        let clamped = clampWindowedFrameToVisibleScreen(
            currentX: baseX,
            currentY: baseY,
            currentW: Double(frame.width),
            currentH: Double(frame.height),
            visibleMinX: Double(targetVisible.minX),
            visibleMinY: Double(targetVisible.minY),
            visibleW: Double(targetVisible.width),
            visibleH: Double(targetVisible.height),
            minW: max(180.0, Double(minDim.width)),
            minH: max(240.0, Double(minDim.height)),
            shrinkIfCoversScreen: false
        )
        let targetRect = NSRect(x: clamped.x, y: clamped.y, width: clamped.width, height: clamped.height)
        if !intersectsAnyAllowedScreen || movedFromOtherScreen || abs(frame.origin.x - targetRect.origin.x) >= 1.0 || abs(frame.origin.y - targetRect.origin.y) >= 1.0 {
            suppressDynamicViewportSync = true
            mainWindow.setFrame(targetRect, display: true)
            suppressDynamicViewportSync = false
            hudController.layoutOverlaySubviews()
        }
    }

    private func bringViewerWindowToFront() {
        if inPipMode {
            exitFloatingPipMode()
            return
        }
        if mainWindow.isMiniaturized {
            mainWindow.deminiaturize(nil)
        }
        ensureMainWindowVisibleForRecall(preferCursorScreen: true)
        updateWindowAspectConstraint()
        mainWindow.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        mainWindow.makeFirstResponder(canvasView)
    }

    @objc private func menuRecenterWindowOnMainScreen() {
        guard mainWindow != nil else { return }
        if inPipMode {
            exitFloatingPipMode()
        }
        if isFullscreenMode {
            setBorderlessFullscreen(false, persistToBridge: true)
        }
        let targetVisible = activeTargetScreen()?.visibleFrame ?? (NSScreen.main ?? NSScreen.screens.first)?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let cur = mainWindow.frame
        let minDim = mainWindow.contentMinSize
        let clamped = clampWindowedFrameToVisibleScreen(
            currentX: Double(targetVisible.midX - cur.width * 0.5),
            currentY: Double(targetVisible.midY - cur.height * 0.5),
            currentW: Double(cur.width),
            currentH: Double(cur.height),
            visibleMinX: Double(targetVisible.minX),
            visibleMinY: Double(targetVisible.minY),
            visibleW: Double(targetVisible.width),
            visibleH: Double(targetVisible.height),
            minW: max(180.0, Double(minDim.width)),
            minH: max(240.0, Double(minDim.height)),
            shrinkIfCoversScreen: false
        )
        suppressDynamicViewportSync = true
        mainWindow.setFrame(NSRect(x: clamped.x, y: clamped.y, width: clamped.width, height: clamped.height), display: true)
        suppressDynamicViewportSync = false
        updateWindowAspectConstraint()
        mainWindow.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    private func scheduleStreamAutoRecoverIfNeeded(delay: TimeInterval = 1.8) {
        guard hudShouldAutoRetryStreamRecovery(
            shuttingDown: shuttingDown,
            isSessionEnded: isSessionEndedState,
            isHostUpdating: isHostUpdatingState,
            hasReceivedFirstFrame: hasReceivedFirstFrame
        ) else {
            cancelStreamAutoRecover()
            return
        }
        cancelStreamAutoRecover()
        streamRecoverTimer = Timer.scheduledTimer(withTimeInterval: delay, repeats: false) { [weak self] _ in
            guard let self else { return }
            self.streamRecoverTimer = nil
            guard hudShouldAutoRetryStreamRecovery(
                shuttingDown: self.shuttingDown,
                isSessionEnded: self.isSessionEndedState,
                isHostUpdating: self.isHostUpdatingState,
                hasReceivedFirstFrame: self.hasReceivedFirstFrame
            ) else {
                return
            }
            self.hudController.setModalState(.reconnecting(message: "正在重新连接远程画面..."))
            if let ctrl = self.controlClient {
                ctrl.sendRetryReconnect()
            } else if !self.config.host.isEmpty && self.config.port > 0 {
                self.streamClient.reconnect(host: self.config.host, port: self.config.port)
            }
            self.scheduleStreamAutoRecoverIfNeeded(delay: 2.2)
        }
    }

    private func cancelStreamAutoRecover() {
        streamRecoverTimer?.invalidate()
        streamRecoverTimer = nil
    }

    private func captureNormalContentSize() {
        guard mainWindow != nil,
              !isFullscreenMode,
              !mainWindow.styleMask.contains(.fullScreen),
              !inPipMode,
              !mainWindow.isZoomed,
              !mainWindow.isMiniaturized else {
            return
        }
        let sz = mainWindow.contentRect(forFrameRect: mainWindow.frame).size
        if sz.width >= 180.0, sz.height >= 240.0 {
            lastNormalContentSize = sz
            lastNormalWindowFrame = mainWindow.frame
        }
    }

    private func saveWindowGeometry() {
        guard windowReadyForSave, !windowGeometrySaved, mainWindow != nil else { return }
        windowGeometrySaved = true
        let inNormal = !isFullscreenMode && !mainWindow.styleMask.contains(.fullScreen) && !inPipMode
        let zoomed = inNormal && mainWindow.isZoomed
        let size: NSSize?
        let normalFrame: NSRect?
        if inNormal && !mainWindow.isZoomed && !mainWindow.isMiniaturized {
            size = mainWindow.contentRect(forFrameRect: mainWindow.frame).size
            normalFrame = mainWindow.frame
        } else {
            size = lastNormalContentSize
            normalFrame = lastNormalWindowFrame ?? windowedFrame
        }
        if let nf = normalFrame, nf.origin.x.isFinite, nf.maxY.isFinite {
            UserDefaults.standard.set([
                "x": Double(nf.origin.x.rounded()),
                "topY": Double(nf.maxY.rounded()),
            ], forKey: Self.lastWindowPositionDefaultsKey)
        }
        guard let sz = size, sz.width >= 180.0, sz.height >= 240.0 else { return }
        let key = Self.windowSizeDefaultsKey(for: config.profileId, isHostAndroid: config.isHostAndroid)
        UserDefaults.standard.set([
            "w": Double(sz.width.rounded()),
            "h": Double(sz.height.rounded()),
            "zoomed": zoomed,
        ], forKey: key)
    }

    private func performShutdown(notifyBridge: Bool) {
        if shuttingDown { return }
        shuttingDown = true
        saveWindowGeometry()
        cancelStreamAutoRecover()
        NSApp.presentationOptions = []
        if let screenParamsObserver {
            NotificationCenter.default.removeObserver(screenParamsObserver)
            self.screenParamsObserver = nil
        }
        if let appResignObserver {
            NotificationCenter.default.removeObserver(appResignObserver)
            self.appResignObserver = nil
        }
        if let appBecomeObserver {
            NotificationCenter.default.removeObserver(appBecomeObserver)
            self.appBecomeObserver = nil
        }
        if let sessionResignObserver {
            NSWorkspace.shared.notificationCenter.removeObserver(sessionResignObserver)
            self.sessionResignObserver = nil
        }
        if let screenLockObserver {
            DistributedNotificationCenter.default().removeObserver(screenLockObserver)
            self.screenLockObserver = nil
        }
        pathMonitor?.cancel()
        pathMonitor = nil
        shortcutInterceptor.stop()
        floatingController.hide()
        mainWindow?.orderOut(nil)
        if notifyBridge {
            controlClient?.sendDisconnect()
        }
        streamClient.stop(sendGracefulLock: true)
        controlClient?.stop()
    }

    private func performShutdownAndTerminate(notifyBridge: Bool) {
        performShutdown(notifyBridge: notifyBridge)
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) {
            NSApp.terminate(nil)
        }
    }

    private func loadAppIconIfPresent() {
        let exeURL = URL(fileURLWithPath: CommandLine.arguments.first ?? "")
        let candidates = [
            exeURL.deletingLastPathComponent().deletingLastPathComponent().appendingPathComponent("Resources/viewericon.icns"),
            exeURL.deletingLastPathComponent().appendingPathComponent("viewericon.icns"),
            exeURL.deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent().appendingPathComponent("Support/viewericon.icns"),
            exeURL.deletingLastPathComponent().deletingLastPathComponent().appendingPathComponent("Resources/appicon.icns"),
            exeURL.deletingLastPathComponent().deletingLastPathComponent().appendingPathComponent("Resources/AppIcon.icns"),
            exeURL.deletingLastPathComponent().appendingPathComponent("appicon.icns"),
            exeURL.deletingLastPathComponent().appendingPathComponent("AppIcon.icns"),
        ]
        for url in candidates where FileManager.default.fileExists(atPath: url.path) {
            if let img = NSImage(contentsOf: url) {
                NSApp.applicationIconImage = img
                break
            }
        }
    }

    private func setupAppMenu() {
        let mainMenu = NSMenu()

        let appItem = NSMenuItem()
        mainMenu.addItem(appItem)
        let appMenu = NSMenu(title: "LDQ远程桌面")
        appMenu.addItem(NSMenuItem(title: "打开控制中心", action: #selector(menuTogglePanel), keyEquivalent: ""))
        appMenu.addItem(NSMenuItem.separator())
        appMenu.addItem(NSMenuItem(title: "隐藏 LDQ远程桌面", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h"))
        appMenu.addItem(NSMenuItem(title: "断开并退出", action: #selector(menuDisconnectQuit), keyEquivalent: "q"))
        appItem.submenu = appMenu

        let windowItem = NSMenuItem()
        mainMenu.addItem(windowItem)
        let windowMenu = NSMenu(title: "窗口")
        windowMenu.addItem(NSMenuItem(title: "居中并召回到主屏幕", action: #selector(menuRecenterWindowOnMainScreen), keyEquivalent: "0"))
        windowMenu.addItem(NSMenuItem(title: "最小化", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m"))
        windowMenu.addItem(NSMenuItem(title: "关闭并断开", action: #selector(menuDisconnectQuit), keyEquivalent: "w"))
        windowItem.submenu = windowMenu

        let viewItem = NSMenuItem()
        mainMenu.addItem(viewItem)
        let viewMenu = NSMenu(title: "显示")
        let fullMenuItem = NSMenuItem(title: "进入/退出全屏", action: #selector(menuToggleFullscreen), keyEquivalent: "f")
        fullMenuItem.keyEquivalentModifierMask = [.control, .command]
        viewMenu.addItem(fullMenuItem)
        viewItem.submenu = viewMenu

        NSApp.mainMenu = mainMenu
    }

    @objc private func menuToggleFullscreen() {
        if inPipMode {
            prePipFullscreen = false
            exitFloatingPipMode()
        }
        toggleBorderlessFullscreen(persistToBridge: true)
    }

    @objc private func menuTogglePanel() {
        if inPipMode {
            exitFloatingPipMode()
        }
        hudController.togglePanel()
    }

    @objc private func menuDisconnectQuit() {
        hudDidRequestDisconnect()
    }
}
