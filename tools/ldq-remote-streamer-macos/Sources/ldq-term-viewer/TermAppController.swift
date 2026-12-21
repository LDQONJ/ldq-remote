import AppKit
import Foundation

private struct TermShellOption {
    let id: String
    let label: String
}

private final class TermTabState {
    let localId: UInt32
    var sessionId: String = ""
    var shell: String = ""
    var shellLabel: String = "PowerShell"
    var title: String = "新终端"
    var customTitle: Bool = false
    var elevated: Bool = true
    var status: TermTabStatus = .connecting
    var lastSeq: UInt64 = 0
    var reconnectAttempt: Int = 0
    var nextRetryAt: Date? = nil
    var lastError: String = ""
    var editing: Bool = false
    var buffer: TermBuffer

    init(localId: UInt32, cols: Int, rows: Int, scheme: TermColorScheme) {
        self.localId = localId
        self.buffer = TermBuffer(cols: cols, rows: rows, scheme: scheme)
    }
}

private final class TermBannerView: NSView {
    private let label = NSTextField(labelWithString: "")
    private let retryBtn = NSButton(title: "重试", target: nil, action: nil)
    var onRetry: (() -> Void)?
    private var showRetry = true
    private var spinnerAngle: CGFloat = 0
    private var palette: TermHudPalette = .dark

    override var isFlipped: Bool { true }

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        wantsLayer = true
        layer?.cornerRadius = 16
        layer?.borderWidth = 1

        label.font = NSFont.systemFont(ofSize: 12)
        label.lineBreakMode = .byTruncatingTail
        addSubview(label)

        retryBtn.isBordered = false
        retryBtn.font = NSFont.systemFont(ofSize: 12, weight: .semibold)
        retryBtn.wantsLayer = true
        retryBtn.layer?.cornerRadius = 12
        retryBtn.target = self
        retryBtn.action = #selector(handleRetry)
        addSubview(retryBtn)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    @objc private func handleRetry() {
        onRetry?()
    }

    func update(text: String, showRetry: Bool, isLight: Bool, spinnerAngle: CGFloat) {
        self.showRetry = showRetry
        self.spinnerAngle = spinnerAngle
        self.palette = TermHudPalette.forTheme(isLight: isLight)
        layer?.backgroundColor = palette.panelSurface.cgColor
        layer?.borderColor = palette.panelBorder.cgColor
        label.stringValue = text
        label.textColor = palette.textPrimary
        retryBtn.isHidden = !showRetry
        retryBtn.contentTintColor = palette.textPrimary
        retryBtn.layer?.backgroundColor = palette.surfaceElevated.cgColor
        needsLayout = true
        needsDisplay = true
    }

    override func layout() {
        super.layout()
        let rightPad: CGFloat = showRetry ? 60 : 16
        label.frame = NSRect(x: 34, y: 7, width: max(40, bounds.width - 34 - rightPad), height: 18)
        retryBtn.frame = NSRect(x: bounds.width - 54, y: 4, width: 46, height: 24)
    }

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }
        ctx.saveGState()
        let cx: CGFloat = 20
        let cy: CGFloat = bounds.midY
        if showRetry {
            ctx.setStrokeColor(palette.statusWarning.cgColor)
            ctx.setLineWidth(1.8)
            ctx.addArc(center: CGPoint(x: cx, y: cy), radius: 5.5,
                       startAngle: spinnerAngle, endAngle: spinnerAngle + .pi * 1.35, clockwise: false)
            ctx.strokePath()
        } else {
            ctx.setFillColor(palette.statusWarning.cgColor)
            ctx.fillEllipse(in: CGRect(x: cx - 4, y: cy - 4, width: 8, height: 8))
        }
        ctx.restoreGState()
    }
}

private final class TermToastView: NSView {
    private let label = NSTextField(labelWithString: "")

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        wantsLayer = true
        layer?.cornerRadius = 10
        layer?.borderWidth = 1
        label.alignment = .center
        label.font = NSFont.systemFont(ofSize: 12)
        label.lineBreakMode = .byTruncatingTail
        addSubview(label)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    func update(text: String, isLight: Bool) {
        let pal = TermHudPalette.forTheme(isLight: isLight)
        layer?.backgroundColor = pal.panelSurface.cgColor
        layer?.borderColor = pal.panelBorder.cgColor
        label.stringValue = text
        label.textColor = pal.textPrimary
        needsLayout = true
    }

    override func layout() {
        super.layout()
        label.frame = NSRect(x: 12, y: (bounds.height - 18) * 0.5, width: max(20, bounds.width - 24), height: 18)
    }
}

private final class TermWindow: NSWindow {
    var mouseEventInterceptor: ((NSEvent) -> Bool)?

    override func sendEvent(_ event: NSEvent) {
        if let interceptor = mouseEventInterceptor,
           (event.type == .leftMouseDown || event.type == .leftMouseDragged || event.type == .leftMouseUp || event.type == .rightMouseDown || event.type == .scrollWheel),
           interceptor(event) {
            return
        }
        super.sendEvent(event)
    }
}

/// Main controller for the native macOS remote terminal window (`ldq-term-viewer`).
final class TermAppController: NSObject, NSApplicationDelegate, NSWindowDelegate,
    TermTabBarDelegate, TermCanvasDelegate, TermHudOverlayDelegate {

    private static let attachBackoffSec: [TimeInterval] = [0.5, 1.0, 2.0, 4.0, 5.0]

    private let socketPath: String
    private let profileId: String
    private var appTheme: String
    private var prefs: TermPrefs
    private var scheme: TermColorScheme

    private let socket = TermSocketClient()
    private var window: NSWindow?
    private let rootView = NSView()
    private let tabBar = TermTabBarView()
    private let canvas = TermCanvasView()
    private let hud = TermHudOverlayView()
    private let banner = TermBannerView()
    private let toastView = TermToastView()

    private var tabs: [TermTabState] = []
    private var activeLocalId: UInt32 = 0
    private var nextLocalId: UInt32 = 1
    private var shells: [TermShellOption] = []
    private var hostOs: String = ""

    private var isDarwinHost: Bool { hostOs == "darwin" }
    private var defaultElevated: Bool { !isDarwinHost }
    private var defaultShellLabel: String {
        shells.first?.label ?? (isDarwinHost ? "Zsh" : "PowerShell")
    }
    private func formatDefaultTitle(label: String, elevated: Bool) -> String {
        if isDarwinHost { return elevated ? "root:\(label)" : label }
        return elevated ? "管理员:\(label)" : label
    }

    private var deviceName: String = "远程终端"
    private var routeBadge: String = ""
    private var tunnelConnected = false
    private var pipeDisconnected = false
    private var initSyncDone = false

    private var hasSavedCreds = false
    private var savedUsername = ""
    private var savedDomain = ""
    private var defaultUsername = ""

    private var cursorBlinkOn = true
    private var spinnerAngle: CGFloat = 0.0
    private var lastSyncedCols = 0
    private var lastSyncedRows = 0
    private var resizeWorkItem: DispatchWorkItem?
    private var toastWorkItem: DispatchWorkItem?

    private var blinkTimer: Timer?
    private var animTimer: Timer?
    private var bgSyncTimer: Timer?
    private var reconnectTimer: Timer?

    init(socketPath: String, profileId: String, initialTheme: String) {
        self.socketPath = socketPath
        self.profileId = profileId
        self.appTheme = (initialTheme == "light") ? "light" : "dark"
        self.prefs = TermPrefs.load()
        self.scheme = TermColorScheme.resolve(
            schemeId: self.prefs.colorSchemeId,
            themeOverride: self.prefs.themeOverride,
            appTheme: self.appTheme
        )
        super.init()
    }

    // MARK: - App Lifecycle

    func applicationDidFinishLaunching(_ notification: Notification) {
        _ = notification
        NSApp.setActivationPolicy(.regular)
        loadAppIcon()
        buildMainMenu()
        buildWindow()

        socket.onFramesAvailable = { [weak self] in
            self?.drainSocketFrames()
        }
        socket.onDisconnected = { [weak self] reason, err in
            self?.handleSocketEOF(reason: reason, err: err)
        }

        if !socket.connect(socketPath: socketPath, timeoutMs: 10000) {
            TermLog.write("[pipe] connect failed reason=\(socket.lastFailReason) err=\(socket.lastErrno)")
            handleSocketEOF(reason: socket.lastFailReason, err: socket.lastErrno)
        } else {
            TermLog.write("[pipe] connected socket=\(socketPath)")
        }

        blinkTimer = Timer.scheduledTimer(withTimeInterval: 0.53, repeats: true) { [weak self] _ in
            guard let self else { return }
            self.cursorBlinkOn.toggle()
            self.canvas.setCursorBlink(self.cursorBlinkOn)
        }
        animTimer = Timer.scheduledTimer(withTimeInterval: 0.06, repeats: true) { [weak self] _ in
            guard let self else { return }
            let needsSpin = (!self.pipeDisconnected && !self.tunnelConnected)
                || self.tabs.contains(where: { $0.status == .connecting || $0.status == .reconnecting })
            if needsSpin {
                self.spinnerAngle += 0.28
                self.refreshTabBar()
                self.refreshBanner()
            }
        }
        bgSyncTimer = Timer.scheduledTimer(withTimeInterval: 4.0, repeats: true) { [weak self] _ in
            guard let self, !self.pipeDisconnected else { return }
            self.requestSyncSessions(passive: true)
        }
        reconnectTimer = Timer.scheduledTimer(withTimeInterval: 0.25, repeats: true) { [weak self] _ in
            self?.tickReconnect()
        }

        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        window?.makeFirstResponder(canvas)
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        _ = sender
        return true
    }

    func applicationWillTerminate(_ notification: Notification) {
        _ = notification
        saveWindowGeometry()
        blinkTimer?.invalidate()
        animTimer?.invalidate()
        bgSyncTimer?.invalidate()
        reconnectTimer?.invalidate()
        socket.disconnect()
    }

    private func loadAppIcon() {
        let exeURL = URL(fileURLWithPath: CommandLine.arguments[0]).resolvingSymlinksInPath()
        let candidates = [
            Bundle.main.url(forResource: "termviewericon", withExtension: "icns"),
            exeURL.deletingLastPathComponent().deletingLastPathComponent().appendingPathComponent("Resources/termviewericon.icns"),
            exeURL.deletingLastPathComponent().appendingPathComponent("termviewericon.icns"),
        ].compactMap { $0 }
        for url in candidates where FileManager.default.fileExists(atPath: url.path) {
            if let img = NSImage(contentsOf: url) {
                NSApp.applicationIconImage = img
                return
            }
        }
    }

    private func buildMainMenu() {
        let mainMenu = NSMenu()
        let appItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "关闭终端窗口", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "q")
        appItem.submenu = appMenu
        mainMenu.addItem(appItem)
        NSApp.mainMenu = mainMenu
    }

    private func buildWindow() {
        let rect = NSRect(x: 0, y: 0, width: prefs.winWidthDip, height: prefs.winHeightDip)
        let style: NSWindow.StyleMask = [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
        let win = TermWindow(contentRect: rect, styleMask: style, backing: .buffered, defer: false)
        win.mouseEventInterceptor = { [weak self] event in
            self?.tabBar.handleWindowMouseEvent(event) ?? false
        }
        win.title = "LDQ远程终端"
        win.titleVisibility = .hidden
        win.titlebarAppearsTransparent = true
        win.titlebarSeparatorStyle = .none
        let toolbar = NSToolbar(identifier: "ldq.term.titlebar")
        toolbar.displayMode = .iconOnly
        toolbar.allowsUserCustomization = false
        toolbar.autosavesConfiguration = false
        if #unavailable(macOS 15.0) {
            toolbar.showsBaselineSeparator = false
        }
        // Attach an empty unifiedCompact toolbar so AppKit expands the titlebar to ~40pt
        // and vertically centers the native traffic-light buttons inside TermTabBarView.
        win.toolbar = toolbar
        win.toolbarStyle = .unifiedCompact
        win.isMovableByWindowBackground = false
        win.minSize = NSSize(width: 560, height: 360)
        win.delegate = self
        win.center()
        applyWindowAppearance(win)

        rootView.wantsLayer = true
        win.contentView = rootView

        tabBar.delegate = self
        canvas.delegate = self
        hud.delegate = self
        banner.onRetry = { [weak self] in
            self?.requestSyncSessions(passive: false)
        }
        banner.isHidden = true
        toastView.isHidden = true

        rootView.addSubview(canvas)
        rootView.addSubview(tabBar)
        rootView.addSubview(banner)
        rootView.addSubview(toastView)
        rootView.addSubview(hud)

        window = win
        win.contentView?.superview?.layoutSubtreeIfNeeded()
        layoutSubviews()
        if prefs.winMaximized {
            win.zoom(nil)
        }
        refreshUI()
    }

    private func applyWindowAppearance(_ win: NSWindow) {
        win.appearance = NSAppearance(named: scheme.isLight ? .aqua : .darkAqua)
        win.backgroundColor = nsColor(rgb: scheme.bg)
    }

    private func layoutSubviews() {
        updateTrafficLightInset()
        let b = rootView.bounds
        let tabH = TermTabBarView.barHeight
        tabBar.frame = NSRect(x: 0, y: b.height - tabH, width: b.width, height: tabH)
        let contentH = max(40.0, b.height - tabH)
        canvas.frame = NSRect(x: 0, y: 0, width: b.width, height: contentH)
        hud.frame = NSRect(x: 0, y: 0, width: b.width, height: contentH)

        let bannerW = min(b.width - 32.0, 440.0)
        banner.frame = NSRect(x: (b.width - bannerW) * 0.5, y: contentH - 42.0, width: bannerW, height: 32.0)
        let toastW = min(b.width - 40.0, 320.0)
        toastView.frame = NSRect(x: (b.width - toastW) * 0.5, y: 16.0, width: toastW, height: 32.0)
    }

    private func updateTrafficLightInset() {
        guard let win = window else { return }
        let target: CGFloat
        if win.styleMask.contains(.fullScreen) {
            target = 12.0
        } else if let zoom = win.standardWindowButton(.zoomButton) {
            let rectInWin = zoom.convert(zoom.bounds, to: nil)
            target = max(76.0, ceil(rectInWin.maxX) + 12.0)
        } else {
            return
        }
        if abs(tabBar.leadingTrafficLightInset - target) > 0.5 {
            tabBar.leadingTrafficLightInset = target
            tabBar.needsDisplay = true
        }
    }

    func windowDidResize(_ notification: Notification) {
        _ = notification
        layoutSubviews()
    }

    func windowDidEnterFullScreen(_ notification: Notification) {
        _ = notification
        layoutSubviews()
    }

    func windowDidExitFullScreen(_ notification: Notification) {
        _ = notification
        layoutSubviews()
    }

    func windowDidBecomeKey(_ notification: Notification) {
        _ = notification
        updateTrafficLightInset()
        canvas.setWindowFocused(true)
    }

    func windowDidResignKey(_ notification: Notification) {
        _ = notification
        canvas.setWindowFocused(false)
    }

    func windowWillClose(_ notification: Notification) {
        _ = notification
        saveWindowGeometry()
    }

    private func saveWindowGeometry() {
        guard let win = window else { return }
        prefs.winMaximized = win.isZoomed
        if !win.isZoomed {
            prefs.winWidthDip = max(560, Int(win.frame.width.rounded()))
            prefs.winHeightDip = max(360, Int(win.frame.height.rounded()))
        }
        prefs.save()
    }

    // MARK: - Refresh Helpers

    private func activeTab() -> TermTabState? {
        tabs.first(where: { $0.localId == activeLocalId })
    }

    private func credSummaryLabel() -> String {
        if hasSavedCreds && !savedUsername.isEmpty {
            return savedDomain.isEmpty ? savedUsername : "\(savedDomain)\\\(savedUsername)"
        }
        return ""
    }

    private func refreshUI() {
        let nextScheme = TermColorScheme.resolve(
            schemeId: prefs.colorSchemeId,
            themeOverride: prefs.themeOverride,
            appTheme: appTheme
        )
        let schemeChanged = (nextScheme.id != scheme.id)
        scheme = nextScheme
        if let win = window {
            applyWindowAppearance(win)
            let titlePrefix = activeTab()?.title ?? "LDQ远程终端"
            win.title = deviceName.isEmpty ? titlePrefix : "\(titlePrefix) - \(deviceName)"
        }
        if schemeChanged {
            for t in tabs {
                t.buffer.applyScheme(scheme)
            }
        }
        canvas.configure(
            buffer: activeTab()?.buffer,
            scheme: scheme,
            prefs: prefs,
            cursorBlinkOn: cursorBlinkOn,
            windowFocused: window?.isKeyWindow ?? true
        )
        refreshTabBar()
        refreshHud()
        refreshBanner()
    }

    private func refreshTabBar() {
        let items = tabs.map { t in
            TermTabDisplayItem(localId: t.localId, title: t.title, status: t.status,
                               active: t.localId == activeLocalId, editing: t.editing)
        }
        tabBar.update(tabs: items, scheme: scheme, spinnerAngle: spinnerAngle)
    }

    private func refreshHud() {
        let st = activeTab()?.buffer.state()
        hud.updateState(
            prefs: prefs,
            scheme: scheme,
            deviceName: deviceName,
            routeBadge: routeBadge,
            tunnelConnected: tunnelConnected,
            tabCount: tabs.count,
            gridCols: st?.cols ?? 80,
            gridRows: st?.rows ?? 24,
            credLabel: credSummaryLabel(),
            isDarwinHost: isDarwinHost,
            resolvedLatinFamily: canvas.resolvedLatinFamily
        )
    }

    private func refreshBanner() {
        if pipeDisconnected {
            banner.isHidden = false
            banner.update(text: "与 LDQ 远程主进程的终端通道已断开，请从主界面重新打开",
                          showRetry: false, isLight: scheme.isLight, spinnerAngle: spinnerAngle)
            return
        }
        if !tunnelConnected && initSyncDone {
            banner.isHidden = false
            banner.update(text: "连接中断，后台任务仍在运行，正在重连...",
                          showRetry: true, isLight: scheme.isLight, spinnerAngle: spinnerAngle)
            return
        }
        if let t = activeTab(), t.status == .reconnecting {
            banner.isHidden = false
            banner.update(text: "连接中断，后台任务仍在运行，正在重连...",
                          showRetry: true, isLight: scheme.isLight, spinnerAngle: spinnerAngle)
            return
        }
        banner.isHidden = true
    }

    private func showToast(_ text: String) {
        toastWorkItem?.cancel()
        toastView.update(text: text, isLight: scheme.isLight)
        toastView.isHidden = false
        let work = DispatchWorkItem { [weak self] in
            self?.toastView.isHidden = true
        }
        toastWorkItem = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 2.6, execute: work)
    }

    // MARK: - Socket Framing & Handlers

    private func drainSocketFrames() {
        let frames = socket.takePendingFrames()
        var needsCanvasRedraw = false
        for frame in frames {
            if frame.msgType == TermUIMsg.tabData {
                if handleTabData(frame.payload) {
                    needsCanvasRedraw = true
                }
                continue
            }
            if frame.msgType == TermUIMsg.focus {
                window?.makeKeyAndOrderFront(nil)
                NSApp.activate(ignoringOtherApps: true)
                continue
            }
            if frame.msgType == TermUIMsg.close {
                window?.close()
                return
            }
            guard let json = (try? JSONSerialization.jsonObject(with: frame.payload, options: [])) as? [String: Any] else {
                continue
            }
            switch frame.msgType {
            case TermUIMsg.initInfo:
                handleInit(json)
            case TermUIMsg.routeStatus:
                handleRouteStatus(json)
            case TermUIMsg.sessions:
                handleSessions(json)
            case TermUIMsg.tabOpened:
                handleTabOpened(json)
            case TermUIMsg.tabTitle:
                handleTabTitle(json)
            case TermUIMsg.tabExit:
                handleTabExit(json)
            case TermUIMsg.tabClosed:
                handleTabClosed(json)
            case TermUIMsg.tabError:
                handleTabError(json)
            case TermUIMsg.credsResult:
                handleCredsResult(json)
            default:
                break
            }
        }
        if needsCanvasRedraw {
            canvas.needsDisplay = true
        }
    }

    private func formatRouteBadge(label: String, rttMs: Double) -> String {
        let clean = label.trimmingCharacters(in: .whitespacesAndNewlines)
        if clean.isEmpty { return "" }
        if rttMs > 0 {
            return "\(clean) · \(Int(rttMs.rounded()))ms"
        }
        return clean
    }

    private func handleInit(_ v: [String: Any]) {
        deviceName = (v["deviceName"] as? String) ?? "远程设备"
        if let os = v["hostOs"] as? String, !os.isEmpty { hostOs = os.lowercased() }
        if let th = v["theme"] as? String, !th.isEmpty { appTheme = th }
        tunnelConnected = (v["connected"] as? Bool) ?? false
        routeBadge = formatRouteBadge(label: (v["routeLabel"] as? String) ?? "",
                                      rttMs: (v["rttMs"] as? Double) ?? 0)
        hasSavedCreds = (v["hasSavedCreds"] as? Bool) ?? false
        savedUsername = (v["savedUsername"] as? String) ?? ""
        savedDomain = (v["savedDomain"] as? String) ?? ""
        defaultUsername = (v["defaultUsername"] as? String) ?? ""
        refreshUI()
        requestSyncSessions(passive: false)
    }

    private func handleRouteStatus(_ v: [String: Any]) {
        tunnelConnected = (v["connected"] as? Bool) ?? false
        routeBadge = formatRouteBadge(label: (v["routeLabel"] as? String) ?? "",
                                      rttMs: (v["rttMs"] as? Double) ?? 0)
        if let th = v["theme"] as? String, th != appTheme {
            appTheme = th
            refreshUI()
        } else {
            refreshHud()
            refreshBanner()
        }
    }

    private func requestSyncSessions(passive: Bool) {
        guard !pipeDisconnected else { return }
        socket.sendJSON(TermUIMsg.syncSessions, object: ["passive": passive])
    }

    private func handleSessions(_ v: [String: Any]) {
        let ok = (v["ok"] as? Bool) ?? false
        let passive = (v["passive"] as? Bool) ?? false
        if let os = v["hostOs"] as? String, !os.isEmpty { hostOs = os.lowercased() }
        if !ok {
            if !passive, let err = v["error"] as? String, !err.isEmpty {
                showToast(err)
            }
            if !initSyncDone && !passive {
                initSyncDone = true
                openNewTab(shell: "", elevated: defaultElevated)
            }
            refreshBanner()
            return
        }
        tunnelConnected = (v["connected"] as? Bool) ?? tunnelConnected
        routeBadge = formatRouteBadge(label: (v["routeLabel"] as? String) ?? "",
                                      rttMs: (v["rttMs"] as? Double) ?? 0)

        if let shArr = v["shells"] as? [[String: Any]], !shArr.isEmpty {
            shells = shArr.compactMap { obj in
                guard let id = obj["id"] as? String, !id.isEmpty else { return nil }
                let label = (obj["label"] as? String) ?? id
                return TermShellOption(id: id, label: label)
            }
        }

        let remoteSessions = (v["sessions"] as? [[String: Any]]) ?? []
        var added = 0
        for s in remoteSessions {
            guard let sid = s["sessionId"] as? String, !sid.isEmpty else { continue }
            let state = (s["state"] as? String) ?? "running"
            if state != "running" { continue }
            if let existing = tabs.first(where: { $0.sessionId == sid }) {
                if let remoteTitle = s["title"] as? String, !remoteTitle.isEmpty, !existing.editing {
                    existing.title = remoteTitle
                    existing.customTitle = (s["customTitle"] as? Bool) ?? existing.customTitle
                }
                continue
            }
            let tab = createTabState(sessionId: sid, shell: (s["shell"] as? String) ?? "")
            tab.shellLabel = (s["shellLabel"] as? String) ?? defaultShellLabel
            tab.elevated = (s["elevated"] as? Bool) ?? defaultElevated
            tab.title = (s["title"] as? String) ?? formatDefaultTitle(label: tab.shellLabel, elevated: tab.elevated)
            tab.customTitle = (s["customTitle"] as? Bool) ?? false
            tab.status = .detached
            tabs.append(tab)
            added += 1
        }

        let remoteOrder = remoteSessions.compactMap { s -> String? in
            let state = (s["state"] as? String) ?? "running"
            guard state == "running", let sid = s["sessionId"] as? String, !sid.isEmpty else { return nil }
            return sid
        }
        if !tabBar.isDraggingTab && remoteOrder.count >= 2 {
            var rank: [String: Int] = [:]
            for (i, sid) in remoteOrder.enumerated() { rank[sid] = i }
            let defaultRank = remoteOrder.count
            tabs = tabs.enumerated().sorted { lhs, rhs in
                let rl = lhs.element.sessionId.isEmpty ? defaultRank + 1 : (rank[lhs.element.sessionId] ?? defaultRank)
                let rr = rhs.element.sessionId.isEmpty ? defaultRank + 1 : (rank[rhs.element.sessionId] ?? defaultRank)
                if rl != rr { return rl < rr }
                return lhs.offset < rhs.offset
            }.map { $0.element }
        }

        if !initSyncDone {
            initSyncDone = true
            if let first = tabs.first {
                selectTab(localId: first.localId)
            } else {
                openNewTab(shell: "", elevated: defaultElevated)
            }
        } else if !passive {
            showToast(added > 0 ? "已同步 \(added) 个后台终端会话（绿点标签点击接管）" : "当前没有其他后台运行中的终端会话")
        }
        refreshUI()
    }

    private func createTabState(sessionId: String = "", shell: String = "") -> TermTabState {
        let lid = nextLocalId
        nextLocalId += 1
        let (cols, rows) = canvas.desiredGridSize()
        let tab = TermTabState(localId: lid, cols: cols, rows: rows, scheme: scheme)
        tab.sessionId = sessionId
        tab.shell = shell
        tab.buffer.onOutput = { [weak self] data in
            guard let self, self.activeLocalId == lid else { return }
            self.socket.sendTabInput(localId: lid, bytes: data)
        }
        tab.buffer.onTitle = { [weak self] title in
            guard let self, let cur = self.tabs.first(where: { $0.localId == lid }) else { return }
            if !cur.customTitle && !title.isEmpty {
                cur.title = title
                self.refreshTabBar()
            }
        }
        return tab
    }

    private func openNewTab(shell: String, elevated: Bool, username: String = "", password: String = "",
                            domain: String = "", forceLogon: Bool = false) {
        let tab = createTabState(shell: shell)
        tab.elevated = elevated
        tab.title = formatDefaultTitle(label: defaultShellLabel, elevated: elevated)
        tab.status = .connecting
        tabs.append(tab)
        activeLocalId = tab.localId
        refreshUI()

        let (cols, rows) = canvas.desiredGridSize()
        var req: [String: Any] = [
            "localId": tab.localId,
            "action": "create",
            "shell": shell,
            "cols": cols,
            "rows": rows,
            "elevated": elevated,
            "useSavedCreds": username.isEmpty && password.isEmpty,
            "forceLogon": forceLogon,
        ]
        if !username.isEmpty { req["username"] = username }
        if !password.isEmpty { req["password"] = password }
        if !domain.isEmpty { req["domain"] = domain }
        socket.sendJSON(TermUIMsg.openTab, object: req)
    }

    private func attachTab(_ tab: TermTabState) {
        tab.status = tab.reconnectAttempt > 0 ? .reconnecting : .connecting
        let (cols, rows) = canvas.desiredGridSize()
        socket.sendJSON(TermUIMsg.openTab, object: [
            "localId": tab.localId,
            "action": "attach",
            "sessionId": tab.sessionId,
            "cols": cols,
            "rows": rows,
            "lastSeq": tab.lastSeq,
            "useSavedCreds": true,
        ])
        refreshTabBar()
        refreshBanner()
    }

    private func selectTab(localId: UInt32) {
        guard let tab = tabs.first(where: { $0.localId == localId }) else { return }
        let changed = (activeLocalId != localId)
        activeLocalId = localId
        if tab.status == .detached && !tab.sessionId.isEmpty {
            attachTab(tab)
        }
        if changed {
            refreshUI()
        }
        if !tab.editing && window?.firstResponder !== canvas {
            window?.makeFirstResponder(canvas)
        }
    }

    private func handleTabOpened(_ v: [String: Any]) {
        guard let lid = (v["localId"] as? NSNumber)?.uint32Value,
              let tab = tabs.first(where: { $0.localId == lid }) else { return }
        tab.status = .connected
        tab.reconnectAttempt = 0
        tab.nextRetryAt = nil
        tab.lastError = ""
        if let seq = (v["replayBaseSeq"] as? NSNumber)?.uint64Value {
            tab.lastSeq = max(tab.lastSeq, seq)
        }
        if let sess = v["session"] as? [String: Any] {
            tab.sessionId = (sess["sessionId"] as? String) ?? tab.sessionId
            tab.shell = (sess["shell"] as? String) ?? tab.shell
            tab.shellLabel = (sess["shellLabel"] as? String) ?? tab.shellLabel
            tab.elevated = (sess["elevated"] as? Bool) ?? tab.elevated
            if let t = sess["title"] as? String, !t.isEmpty, !tab.editing {
                tab.title = t
            }
            tab.customTitle = (sess["customTitle"] as? Bool) ?? tab.customTitle
        }
        tunnelConnected = (v["connected"] as? Bool) ?? true
        routeBadge = formatRouteBadge(label: (v["routeLabel"] as? String) ?? "",
                                      rttMs: (v["rttMs"] as? Double) ?? 0)
        if let os = v["hostOs"] as? String, !os.isEmpty { hostOs = os.lowercased() }
        if let shArr = v["availableShells"] as? [[String: Any]], !shArr.isEmpty {
            shells = shArr.compactMap { obj in
                guard let id = obj["id"] as? String, !id.isEmpty else { return nil }
                return TermShellOption(id: id, label: (obj["label"] as? String) ?? id)
            }
        }
        let (cols, rows) = canvas.desiredGridSize()
        tab.buffer.resize(cols: cols, rows: rows)
        socket.sendTabResize(localId: lid, cols: UInt16(cols), rows: UInt16(rows))
        refreshUI()
    }

    private func handleTabData(_ payload: Data) -> Bool {
        guard payload.count > 12 else { return false }
        let lid = payload.withUnsafeBytes { $0.loadUnaligned(fromByteOffset: 0, as: UInt32.self).littleEndian }
        let seq = payload.withUnsafeBytes { $0.loadUnaligned(fromByteOffset: 4, as: UInt64.self).littleEndian }
        guard let tab = tabs.first(where: { $0.localId == lid }) else { return false }
        if seq > tab.lastSeq { tab.lastSeq = seq }
        let bytes = payload.subdata(in: 12..<payload.count)
        tab.buffer.write(bytes)
        return lid == activeLocalId
    }

    private func handleTabTitle(_ v: [String: Any]) {
        let lid = (v["localId"] as? NSNumber)?.uint32Value ?? 0
        let sid = (v["sessionId"] as? String) ?? ""
        guard let tab = tabs.first(where: { ($0.localId == lid && lid != 0) || (!sid.isEmpty && $0.sessionId == sid) }) else { return }
        if let title = v["title"] as? String, !title.isEmpty, !tab.editing {
            tab.title = title
        }
        if let custom = v["customTitle"] as? Bool {
            tab.customTitle = custom
        }
        refreshTabBar()
        refreshUI()
    }

    private func handleTabExit(_ v: [String: Any]) {
        guard let lid = (v["localId"] as? NSNumber)?.uint32Value,
              let tab = tabs.first(where: { $0.localId == lid }) else { return }
        let code = (v["exitCode"] as? NSNumber)?.intValue ?? 0
        tab.status = .exited
        tab.nextRetryAt = nil
        tab.buffer.appendLocalText("\r\n[进程已退出，退出码 \(code)]\r\n")
        refreshTabBar()
        refreshBanner()
        canvas.needsDisplay = true
    }

    private func handleTabClosed(_ v: [String: Any]) {
        guard let lid = (v["localId"] as? NSNumber)?.uint32Value,
              let tab = tabs.first(where: { $0.localId == lid }) else { return }
        let err = (v["error"] as? String) ?? ""
        TermLog.write("[tab] closed localId=\(lid) err=\(err)")
        scheduleReconnect(tab: tab, error: err)
    }

    private func handleTabError(_ v: [String: Any]) {
        guard let lid = (v["localId"] as? NSNumber)?.uint32Value,
              let tab = tabs.first(where: { $0.localId == lid }) else { return }
        let err = (v["error"] as? String) ?? "打开终端失败"
        let code = (v["errorCode"] as? String) ?? ""
        let needsLogon = (v["needsLogon"] as? Bool) ?? false
        TermLog.write("[tab] error localId=\(lid) code=\(code) err=\(err)")
        if needsLogon || code == "auth_required" || code == "auth_failed" {
            tab.status = .error
            tab.lastError = err
            if let defUser = v["defaultUser"] as? String, !defUser.isEmpty {
                defaultUsername = defUser
            }
            showToast(err)
            presentCredentialsDialog(forNewTabShell: tab.shell, errorHint: err)
            refreshTabBar()
            return
        }
        if !tab.sessionId.isEmpty {
            scheduleReconnect(tab: tab, error: err)
        } else {
            tab.status = .error
            tab.lastError = err
            tab.buffer.appendLocalText("\r\n[\(err)]\r\n")
            showToast(err)
            refreshTabBar()
            canvas.needsDisplay = true
        }
    }

    private func handleCredsResult(_ v: [String: Any]) {
        if (v["ok"] as? Bool) == true {
            hasSavedCreds = (v["hasSavedCreds"] as? Bool) ?? false
            savedUsername = (v["savedUsername"] as? String) ?? ""
            savedDomain = (v["savedDomain"] as? String) ?? ""
            showToast(hasSavedCreds ? "已加密保存终端登录凭证" : "已清除保存的终端凭证")
            refreshHud()
        } else {
            showToast((v["error"] as? String) ?? "保存凭证失败")
        }
    }

    private func scheduleReconnect(tab: TermTabState, error: String) {
        if pipeDisconnected { return }
        if tab.sessionId.isEmpty {
            tab.status = .error
            tab.lastError = error
            refreshTabBar()
            return
        }
        tab.status = .reconnecting
        tab.lastError = error
        let idx = min(tab.reconnectAttempt, Self.attachBackoffSec.count - 1)
        tab.nextRetryAt = Date().addingTimeInterval(Self.attachBackoffSec[idx])
        tab.reconnectAttempt += 1
        refreshTabBar()
        refreshBanner()
    }

    private func tickReconnect() {
        guard !pipeDisconnected else { return }
        let now = Date()
        for tab in tabs where tab.status == .reconnecting && !tab.sessionId.isEmpty {
            if let retryAt = tab.nextRetryAt, now >= retryAt {
                tab.nextRetryAt = nil
                attachTab(tab)
            }
        }
    }

    private func handleSocketEOF(reason: String, err: Int32) {
        TermLog.write("[pipe] EOF reason=\(reason) err=\(err)")
        pipeDisconnected = true
        tunnelConnected = false
        routeBadge = ""
        reconnectTimer?.invalidate()
        bgSyncTimer?.invalidate()
        animTimer?.invalidate()
        for tab in tabs {
            tab.nextRetryAt = nil
            if tab.status == .connecting || tab.status == .reconnecting || tab.status == .connected {
                tab.status = .detached
            }
        }
        refreshUI()
    }

    // MARK: - Tab Bar Delegate

    func tabBarDidSelect(localId: UInt32) {
        selectTab(localId: localId)
    }

    func tabBarDidClose(localId: UInt32) {
        guard let idx = tabs.firstIndex(where: { $0.localId == localId }) else { return }
        let tab = tabs.remove(at: idx)
        socket.sendJSON(TermUIMsg.tabKill, object: [
            "localId": tab.localId,
            "sessionId": tab.sessionId,
        ])
        if activeLocalId == localId {
            activeLocalId = tabs.last?.localId ?? 0
        }
        if tabs.isEmpty {
            window?.close()
            return
        }
        refreshUI()
    }

    func tabBarDidBeginRename(localId: UInt32) {
        guard let tab = tabs.first(where: { $0.localId == localId }) else { return }
        canvas.discardComposition()
        tab.editing = true
        refreshTabBar()
    }

    func tabBarDidCommitRename(localId: UInt32, newTitle: String) {
        guard let tab = tabs.first(where: { $0.localId == localId }) else { return }
        tab.editing = false
        if !newTitle.isEmpty && newTitle != tab.title {
            tab.title = newTitle
            tab.customTitle = true
            if !tab.sessionId.isEmpty {
                socket.sendJSON(TermUIMsg.tabRename, object: [
                    "localId": tab.localId,
                    "sessionId": tab.sessionId,
                    "title": newTitle,
                ])
            }
        }
        refreshUI()
        window?.makeFirstResponder(canvas)
    }

    func tabBarDidCancelRename() {
        for t in tabs { t.editing = false }
        refreshTabBar()
        window?.makeFirstResponder(canvas)
    }

    func tabBarDidClickNewTab() {
        openNewTab(shell: "", elevated: defaultElevated)
    }

    func tabBarDidClickShellMenu(anchorView: NSView, anchorRect: NSRect) {
        let menu = NSMenu()
        let list: [TermShellOption]
        if !shells.isEmpty {
            list = shells
        } else if isDarwinHost {
            list = [TermShellOption(id: "zsh", label: "Zsh"),
                    TermShellOption(id: "bash", label: "Bash"),
                    TermShellOption(id: "sh", label: "sh")]
        } else {
            list = [TermShellOption(id: "pwsh", label: "PowerShell 7"),
                    TermShellOption(id: "powershell", label: "Windows PowerShell"),
                    TermShellOption(id: "cmd", label: "命令提示符 (CMD)")]
        }
        if isDarwinHost {
            for sh in list {
                let item = NSMenuItem(title: "普通用户: \(sh.label)", action: #selector(menuNewNormalShell(_:)), keyEquivalent: "")
                item.representedObject = sh.id
                item.target = self
                menu.addItem(item)
            }
            menu.addItem(.separator())
            for sh in list {
                let item = NSMenuItem(title: "root: \(sh.label)", action: #selector(menuNewAdminShell(_:)), keyEquivalent: "")
                item.representedObject = sh.id
                item.target = self
                menu.addItem(item)
            }
            menu.addItem(.separator())
            let credItem = NSMenuItem(title: "使用指定 macOS 账号新建...", action: #selector(menuForceLogon), keyEquivalent: "")
            credItem.target = self
            menu.addItem(credItem)
        } else {
            for sh in list {
                let item = NSMenuItem(title: "管理员: \(sh.label)", action: #selector(menuNewAdminShell(_:)), keyEquivalent: "")
                item.representedObject = sh.id
                item.target = self
                menu.addItem(item)
            }
            menu.addItem(.separator())
            for sh in list {
                let item = NSMenuItem(title: "普通用户: \(sh.label)", action: #selector(menuNewNormalShell(_:)), keyEquivalent: "")
                item.representedObject = sh.id
                item.target = self
                menu.addItem(item)
            }
            menu.addItem(.separator())
            let credItem = NSMenuItem(title: "使用指定 Windows 账号新建...", action: #selector(menuForceLogon), keyEquivalent: "")
            credItem.target = self
            menu.addItem(credItem)
        }

        menu.popUp(positioning: nil, at: NSPoint(x: anchorRect.minX, y: anchorRect.maxY + 2), in: anchorView)
    }

    func tabBarDidRequestWindowZoom() {
        window?.zoom(nil)
    }

    func tabBarDidReorder(from: Int, to: Int) {
        guard from != to, from >= 0, from < tabs.count, to >= 0, to < tabs.count else { return }
        tabs.swapAt(from, to)
        refreshTabBar()
    }

    func tabBarDidFinishReorder() {
        let ids = tabs.compactMap { $0.sessionId.isEmpty ? nil : $0.sessionId }
        guard ids.count >= 2 else { return }
        socket.sendJSON(TermUIMsg.tabReorder, object: ["sessionIds": ids])
    }

    @objc private func menuNewAdminShell(_ sender: NSMenuItem) {
        openNewTab(shell: (sender.representedObject as? String) ?? "", elevated: true)
    }

    @objc private func menuNewNormalShell(_ sender: NSMenuItem) {
        openNewTab(shell: (sender.representedObject as? String) ?? "", elevated: false)
    }

    @objc private func menuForceLogon() {
        presentCredentialsDialog(forNewTabShell: "", errorHint: "")
    }

    // MARK: - Canvas Delegate

    func canvasDidSendBytes(_ data: Data) {
        guard let lid = activeTab()?.localId else { return }
        socket.sendTabInput(localId: lid, bytes: data)
    }

    func canvasDidRequestGridResize(cols: Int, rows: Int) {
        guard cols != lastSyncedCols || rows != lastSyncedRows else { return }
        resizeWorkItem?.cancel()
        let work = DispatchWorkItem { [weak self] in
            guard let self else { return }
            self.lastSyncedCols = cols
            self.lastSyncedRows = rows
            for tab in self.tabs {
                tab.buffer.resize(cols: cols, rows: rows)
                if tab.status == .connected {
                    self.socket.sendTabResize(localId: tab.localId, cols: UInt16(cols), rows: UInt16(rows))
                }
            }
            self.refreshHud()
            self.canvas.needsDisplay = true
        }
        resizeWorkItem = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.04, execute: work)
    }

    func canvasDidRequestCopy(_ text: String) {
        let pb = NSPasteboard.general
        pb.clearContents()
        pb.setString(text, forType: .string)
        showToast("已复制到剪贴板")
    }

    func canvasDidRequestPaste() {
        guard let str = NSPasteboard.general.string(forType: .string), !str.isEmpty else { return }
        activeTab()?.buffer.sendPaste(str)
    }

    func canvasDidRequestNewTab() {
        openNewTab(shell: "", elevated: defaultElevated)
    }

    func canvasDidRequestCloseActiveTab() {
        if activeLocalId != 0 {
            tabBarDidClose(localId: activeLocalId)
        }
    }

    func canvasDidChangeFontSize(delta: Int) {
        prefs.fontSize = min(26, max(10, prefs.fontSize + delta))
        prefs.save()
        refreshUI()
    }

    func canvasDidResetFontSize() {
        prefs.fontSize = 14
        prefs.save()
        refreshUI()
    }

    func canvasDidOpenURL(_ url: URL) {
        NSWorkspace.shared.open(url)
    }

    func canvasDidClickCanvas() {
        tabBar.dismissRenameField(commit: true)
    }

    // MARK: - HUD Delegate

    func hudDidUpdatePrefs(_ prefs: TermPrefs) {
        self.prefs = prefs
        self.prefs.save()
        refreshUI()
    }

    func hudDidRequestExitBackground() {
        window?.close()
    }

    func hudDidRequestNewTab() {
        openNewTab(shell: "", elevated: defaultElevated)
    }

    func hudDidRequestSyncSessions() {
        requestSyncSessions(passive: false)
    }

    func hudDidRequestSendCtrlC() {
        canvasDidSendBytes(Data([0x03]))
        window?.makeFirstResponder(canvas)
    }

    func hudDidRequestCopy() {
        if let text = activeTab()?.buffer.copySelectedText(), !text.isEmpty {
            canvasDidRequestCopy(text)
        }
    }

    func hudDidRequestPaste() {
        canvasDidRequestPaste()
        window?.makeFirstResponder(canvas)
    }

    func hudDidRequestSelectAll() {
        activeTab()?.buffer.selectAll()
        canvas.needsDisplay = true
    }

    func hudDidRequestManageCreds() {
        presentCredentialsDialog(forNewTabShell: nil, errorHint: "")
    }

    func hudDidRequestForceLogonTab() {
        presentCredentialsDialog(forNewTabShell: "", errorHint: "")
    }

    func hudDidTogglePanel(open: Bool) {
        if !open {
            window?.makeFirstResponder(canvas)
        }
    }

    // MARK: - Credentials Sheet

    private func presentCredentialsDialog(forNewTabShell shell: String?, errorHint: String) {
        guard let window else { return }
        let alert = NSAlert()
        let acctName = isDarwinHost ? "macOS" : "Windows"
        alert.messageText = (shell == nil) ? "管理 \(acctName) 登录凭证" : "使用指定 \(acctName) 账号新建终端"
        alert.informativeText = errorHint.isEmpty
            ? "凭证会使用 AES-256-GCM 加密保存在本机，仅用于当前设备的远程终端登录。"
            : errorHint

        let stack = NSView(frame: NSRect(x: 0, y: 0, width: 320, height: shell == nil ? 104 : 132))
        let userField = NSTextField(frame: NSRect(x: 72, y: shell == nil ? 76 : 104, width: 244, height: 24))
        userField.placeholderString = "用户名"
        userField.stringValue = savedUsername.isEmpty ? defaultUsername : savedUsername
        let userLbl = NSTextField(labelWithString: "用户名:")
        userLbl.frame = NSRect(x: 0, y: shell == nil ? 79 : 107, width: 68, height: 18)

        let passField = NSSecureTextField(frame: NSRect(x: 72, y: shell == nil ? 44 : 72, width: 244, height: 24))
        passField.placeholderString = "密码"
        let passLbl = NSTextField(labelWithString: "密码:")
        passLbl.frame = NSRect(x: 0, y: shell == nil ? 47 : 75, width: 68, height: 18)

        let domField = NSTextField(frame: NSRect(x: 72, y: shell == nil ? 12 : 40, width: 244, height: 24))
        domField.placeholderString = "域（可选）"
        domField.stringValue = savedDomain
        let domLbl = NSTextField(labelWithString: "域:")
        domLbl.frame = NSRect(x: 0, y: shell == nil ? 15 : 43, width: 68, height: 18)

        stack.addSubview(userLbl)
        stack.addSubview(userField)
        stack.addSubview(passLbl)
        stack.addSubview(passField)
        stack.addSubview(domLbl)
        stack.addSubview(domField)

        var elevCheck: NSButton?
        var saveCheck: NSButton?
        if shell != nil {
            let ec = NSButton(checkboxWithTitle: isDarwinHost ? "以 root 权限启动" : "以管理员权限启动", target: nil, action: nil)
            ec.state = defaultElevated ? .on : .off
            ec.frame = NSRect(x: 72, y: 14, width: 140, height: 20)
            stack.addSubview(ec)
            elevCheck = ec

            let sc = NSButton(checkboxWithTitle: "加密记住凭证", target: nil, action: nil)
            sc.state = .on
            sc.frame = NSRect(x: 212, y: 14, width: 108, height: 20)
            stack.addSubview(sc)
            saveCheck = sc
        }

        alert.accessoryView = stack
        alert.addButton(withTitle: shell == nil ? "保存" : "新建标签")
        alert.addButton(withTitle: "取消")
        if shell == nil && hasSavedCreds {
            alert.addButton(withTitle: "清除已保存凭证")
        }

        alert.beginSheetModal(for: window) { [weak self] resp in
            guard let self else { return }
            if resp == .alertThirdButtonReturn {
                self.socket.sendJSON(TermUIMsg.saveCreds, object: ["clear": true])
                return
            }
            guard resp == .alertFirstButtonReturn else { return }
            let u = userField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            let p = passField.stringValue
            let d = domField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            if shell == nil {
                if u.isEmpty || p.isEmpty {
                    self.showToast("用户名和密码不能为空")
                    return
                }
                self.socket.sendJSON(TermUIMsg.saveCreds, object: [
                    "username": u,
                    "password": p,
                    "domain": d,
                    "clear": false,
                ])
            } else {
                if saveCheck?.state == .on && !u.isEmpty && !p.isEmpty {
                    self.socket.sendJSON(TermUIMsg.saveCreds, object: [
                        "username": u,
                        "password": p,
                        "domain": d,
                        "clear": false,
                    ])
                }
                self.openNewTab(shell: shell ?? "", elevated: elevCheck?.state == .on,
                                username: u, password: p, domain: d, forceLogon: true)
            }
        }
    }
}
