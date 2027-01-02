import AppKit
import CLdqTermCore
import Darwin
import Foundation
import UserNotifications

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
    var replayEndSeq: UInt64 = 0
    var hasNotification: Bool = false
    var lastAttentionAt: TimeInterval = 0
    var lastSoundAt: TimeInterval = 0
    var lastDesktopNotifyAt: TimeInterval = 0
    var reconnectAttempt: Int = 0
    var nextRetryAt: Date? = nil
    var lastError: String = ""
    var editing: Bool = false
    var buffer: TermBuffer

    var notifIdentifier: String { "ldq-term-tab-\(localId)" }

    init(localId: UInt32, cols: Int, rows: Int, scheme: TermColorScheme, contrastBoost: String) {
        self.localId = localId
        self.buffer = TermBuffer(cols: cols, rows: rows, scheme: scheme)
        self.buffer.setContrastBoost(contrastBoost)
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
    UNUserNotificationCenterDelegate, TermTabBarDelegate, TermCanvasDelegate, TermHudOverlayDelegate {

    private static let attachBackoffSec: [TimeInterval] = [0.5, 1.0, 2.0, 4.0, 5.0]

    private var socketPath: String
    private let profileId: String
    private var localMode: Bool
    private let localElevated: Bool = (geteuid() == 0)
    private var pendingFocusSessionId: String
    private var localControlListenFd: Int32 = -1
    private var localControlSocketPath: String = ""
    private var localBridgeProcess: Process?
    private var localBridgeSocketPath: String = ""
    private var appTheme: String
    private var prefs: TermPrefs
    private var scheme: TermColorScheme

    private let socket = TermSocketClient()
    private var window: NSWindow?
    private var lastNormalFrame: NSRect?
    private let rootView = NSView()
    private let tabBar = TermTabBarView()
    private let canvas = TermCanvasView()
    private let hud = TermHudOverlayView()
    private let banner = TermBannerView()
    private let toastView = TermToastView()

    private var tabs: [TermTabState] = []
    private var activeLocalId: UInt32 = 0
    private var nextLocalId: UInt32 = 1
    private var nextStagePasteReqId: UInt32 = 0
    private var clipTempSeq: UInt32 = 0
    private var shells: [TermShellOption] = []
    private var hostOs: String = ""
    private var netState = TermNetState()

    private var isDarwinHost: Bool { hostOs == "darwin" }
    private var isLinuxHost: Bool { hostOs == "linux" }
    private var isUnixHost: Bool { isDarwinHost || isLinuxHost }
    private var hostOsLabel: String { isDarwinHost ? "macOS" : (isLinuxHost ? "Linux" : "Windows") }
    private var defaultElevated: Bool { localMode ? localElevated : !isDarwinHost }
    private var defaultShellLabel: String {
        shells.first?.label ?? (isDarwinHost ? "Zsh" : (isLinuxHost ? "Bash" : "PowerShell"))
    }
    private func formatDefaultTitle(label: String, elevated: Bool) -> String {
        if isUnixHost { return elevated ? "root:\(label)" : label }
        return elevated ? "管理员:\(label)" : label
    }

    private static func normalizeAutoTitle(_ raw: String) -> String {
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !s.isEmpty else { return "" }
        var prefix = ""
        var rest = s
        if rest.hasPrefix("管理员:") {
            prefix = "管理员:"
            rest = String(rest.dropFirst("管理员:".count)).trimmingCharacters(in: .whitespaces)
        } else if rest.hasPrefix("管理员：") {
            prefix = "管理员:"
            rest = String(rest.dropFirst("管理员：".count)).trimmingCharacters(in: .whitespaces)
        } else if rest.hasPrefix("Administrator:") {
            prefix = "Administrator:"
            rest = String(rest.dropFirst("Administrator:".count)).trimmingCharacters(in: .whitespaces)
        }
        var exePart = rest
        var suffix = ""
        if let dashRange = rest.range(of: " - ") {
            exePart = rest[..<dashRange.lowerBound].trimmingCharacters(in: .whitespaces)
            suffix = String(rest[dashRange.lowerBound...])
        }
        if exePart.count >= 2 && exePart.hasPrefix("\"") && exePart.hasSuffix("\"") {
            exePart = String(exePart.dropFirst().dropLast()).trimmingCharacters(in: .whitespaces)
        }
        let chars = Array(exePart)
        let isDrivePath = chars.count >= 7
            && ((chars[0] >= "A" && chars[0] <= "Z") || (chars[0] >= "a" && chars[0] <= "z"))
            && chars[1] == ":" && (chars[2] == "\\" || chars[2] == "/")
        let isUNCPath = exePart.count >= 7 && exePart.hasPrefix("\\\\")
        guard (isDrivePath || isUNCPath), exePart.lowercased().hasSuffix(".exe") else {
            return s
        }
        guard let sepIdx = exePart.lastIndex(where: { $0 == "\\" || $0 == "/" }) else {
            return s
        }
        let base = String(exePart[exePart.index(after: sepIdx)...])
        guard base.count > 4 else { return s }
        let shortName: String
        switch base.lowercased() {
        case "pwsh.exe", "pwsh-preview.exe":
            shortName = "PowerShell"
        case "powershell.exe":
            shortName = "Windows PowerShell"
        case "cmd.exe":
            shortName = "命令提示符"
        default:
            shortName = String(base.dropLast(4))
        }
        return prefix + shortName + suffix
    }

    private var deviceName: String = "远程终端"
    private var routeBadge: String = ""
    private var tunnelConnected = false
    private var pipeDisconnected = false
    private var localBridgeRetryAt: Date?
    private var localBridgeRetryAttempt = 0
    private var initSyncDone = false

    private var hasSavedCreds = false
    private var savedUsername = ""
    private var savedDomain = ""
    private var defaultUsername = ""

    private var cursorBlinkOn = true
    private var spinnerAngle: CGFloat = 0.0
    private var lastSyncedCols = 0
    private var lastSyncedRows = 0
    private var lastClaimAt: TimeInterval = 0
    private var resizeWorkItem: DispatchWorkItem?
    private var toastWorkItem: DispatchWorkItem?

    private var blinkTimer: Timer?
    private var animTimer: Timer?
    private var bgSyncTimer: Timer?
    private var reconnectTimer: Timer?
    private var attentionRequestId: Int = 0
    private var unCenterConfigured = false
    private var unAuthRequested = false
    private var isBundledApp: Bool { !(Bundle.main.bundleIdentifier ?? "").isEmpty }

    private static var localControlPath: String {
        "/tmp/ldq-tv-local-\(getuid()).sock"
    }

    private static func makeUnixAddr(path: String) -> sockaddr_un? {
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let bytes = Array(path.utf8)
        guard bytes.count < MemoryLayout.size(ofValue: addr.sun_path) else { return nil }
        withUnsafeMutableBytes(of: &addr.sun_path) { raw in
            bytes.withUnsafeBytes { src in
                if let dstBase = raw.baseAddress, let srcBase = src.baseAddress {
                    dstBase.copyMemory(from: srcBase, byteCount: bytes.count)
                }
            }
            raw[bytes.count] = 0
        }
        return addr
    }

    static func forwardFocusToExistingLocal(sessionId: String) -> Bool {
        let path = localControlPath
        guard var addr = makeUnixAddr(path: path) else { return false }
        let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        if fd < 0 { return false }
        defer { Darwin.close(fd) }
        let rc = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        if rc != 0 { return false }
        let payload = Array((sessionId + "\n").utf8)
        payload.withUnsafeBytes { raw in
            if let base = raw.baseAddress, raw.count > 0 {
                _ = Darwin.write(fd, base, raw.count)
            }
        }
        return true
    }

    private static func findLocalTermHostExe() -> String? {
        let exeURL = URL(fileURLWithPath: CommandLine.arguments[0]).resolvingSymlinksInPath()
        let candidates = [
            exeURL.deletingLastPathComponent().appendingPathComponent("ldq-term-host").path,
            // Nested bundle layout: LDQ远程.app/Contents/Helpers/LDQ远程终端.app/Contents/MacOS/ldq-term-viewer
            exeURL.deletingLastPathComponent()
                .deletingLastPathComponent()
                .deletingLastPathComponent()
                .deletingLastPathComponent()
                .appendingPathComponent("ldq-term-host").path,
            "/Library/Application Support/ldq-remote/bin/ldq-term-host",
            "/Applications/LDQ远程.app/Contents/Helpers/ldq-term-host",
        ]
        let fm = FileManager.default
        for p in candidates where fm.isExecutableFile(atPath: p) {
            return p
        }
        return nil
    }

    private func startLocalControlServer() {
        let path = Self.localControlPath
        guard var addr = Self.makeUnixAddr(path: path) else { return }
        _ = unlink(path)
        let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        if fd < 0 { return }
        let bindRC = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        if bindRC != 0 {
            Darwin.close(fd)
            return
        }
        _ = chmod(path, 0o600)
        if Darwin.listen(fd, 8) != 0 {
            Darwin.close(fd)
            _ = unlink(path)
            return
        }
        localControlListenFd = fd
        localControlSocketPath = path
        let thread = Thread { [weak self] in
            while true {
                let cfd = Darwin.accept(fd, nil, nil)
                if cfd < 0 {
                    if errno == EINTR { continue }
                    break
                }
                var buf = [UInt8](repeating: 0, count: 256)
                let n = Darwin.read(cfd, &buf, buf.count)
                Darwin.close(cfd)
                let text = n > 0
                    ? (String(bytes: buf[0..<n], encoding: .utf8) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                    : ""
                DispatchQueue.main.async { [weak self] in
                    self?.focusOrQueueSession(text)
                }
            }
        }
        thread.name = "ldq-tv-local-ctl"
        thread.start()
    }

    private func spawnLocalHostBridgeIfNeeded() -> Bool {
        if !socketPath.isEmpty { return true }
        guard let hostExe = Self.findLocalTermHostExe() else {
            showToast("未找到本机终端宿主程序 ldq-term-host")
            return false
        }
        let randHex = String(format: "%08x", UInt32.random(in: 0...UInt32.max))
        let bridgeSock = "/tmp/ldq-tu-l-\(getpid())-\(randHex).sock"
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: hostExe)
        var procArgs = ["serve-ui", "--socket", bridgeSock, "--theme", appTheme]
        if !pendingFocusSessionId.isEmpty {
            procArgs += ["--focus-session", pendingFocusSessionId]
        }
        proc.arguments = procArgs
        proc.standardInput = FileHandle.nullDevice
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        do {
            try proc.run()
        } catch {
            showToast("启动本机终端宿主失败：\(error.localizedDescription)")
            return false
        }
        localBridgeProcess = proc
        localBridgeSocketPath = bridgeSock
        socketPath = bridgeSock
        return true
    }

    private func applyPendingFocusSession() {
        guard !pendingFocusSessionId.isEmpty else { return }
        if let target = tabs.first(where: { $0.sessionId == pendingFocusSessionId }) {
            pendingFocusSessionId = ""
            selectTab(localId: target.localId)
        }
    }

    private func focusOrQueueSession(_ sid: String) {
        if let win = window {
            if win.isMiniaturized {
                win.deminiaturize(nil)
            }
            win.makeKeyAndOrderFront(nil)
        }
        NSApp.activate(ignoringOtherApps: true)
        guard !sid.isEmpty else { return }
        if let target = tabs.first(where: { $0.sessionId == sid }) {
            pendingFocusSessionId = ""
            selectTab(localId: target.localId)
            return
        }
        pendingFocusSessionId = sid
        if initSyncDone && !pipeDisconnected {
            requestSyncSessions(passive: true)
        }
    }

    init(socketPath: String,
         profileId: String,
         initialTheme: String,
         localMode: Bool = false,
         focusSessionId: String = "") {
        self.socketPath = socketPath
        self.localMode = localMode || socketPath.isEmpty
        self.profileId = profileId.isEmpty && self.localMode ? "__local__" : profileId
        self.pendingFocusSessionId = focusSessionId
        self.appTheme = (initialTheme == "light") ? "light" : "dark"
        self.prefs = TermPrefs.load()
        self.scheme = TermColorScheme.resolve(
            schemeId: self.prefs.colorSchemeId,
            themeOverride: self.prefs.themeOverride,
            appTheme: self.appTheme
        )
        super.init()
        if self.localMode {
            self.hostOs = "darwin"
            self.deviceName = "本机"
            self.routeBadge = "本机"
        }
    }

    // MARK: - App Lifecycle

    func applicationDidFinishLaunching(_ notification: Notification) {
        _ = notification
        TermCanvasView.registerBundledFontsIfNeeded()
        NSApp.setActivationPolicy(.regular)
        loadAppIcon()
        buildMainMenu()
        configureUserNotificationsIfBundled()
        buildWindow()

        socket.onFramesAvailable = { [weak self] in
            self?.drainSocketFrames()
        }
        socket.onDisconnected = { [weak self] reason, err in
            self?.handleSocketEOF(reason: reason, err: err)
        }

        if localMode {
            startLocalControlServer()
        }
        if localMode && socketPath.isEmpty {
            _ = spawnLocalHostBridgeIfNeeded()
        }

        if socketPath.isEmpty || !socket.connect(socketPath: socketPath, timeoutMs: 10000) {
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
                || (self.pipeDisconnected && self.localMode && self.localBridgeRetryAt != nil)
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
        cancelUserAttention()
        removeAllDeliveredNotifications()
        saveWindowGeometry()
        blinkTimer?.invalidate()
        animTimer?.invalidate()
        bgSyncTimer?.invalidate()
        reconnectTimer?.invalidate()
        if localControlListenFd >= 0 {
            Darwin.close(localControlListenFd)
            localControlListenFd = -1
        }
        if !localControlSocketPath.isEmpty {
            _ = unlink(localControlSocketPath)
            localControlSocketPath = ""
        }
        socket.disconnect()
        if !localBridgeSocketPath.isEmpty {
            _ = unlink(localBridgeSocketPath)
            localBridgeSocketPath = ""
        }
        localBridgeProcess = nil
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
        // Prevent AppKit from over-releasing the Swift-owned NSWindow on close (avoids SIGSEGV in applicationWillTerminate).
        win.isReleasedWhenClosed = false
        win.mouseEventInterceptor = { [weak self] event in
            self?.tabBar.handleWindowMouseEvent(event) ?? false
        }
        win.title = "LDQ远程终端"
        win.titleVisibility = .hidden
        win.titlebarAppearsTransparent = true
        win.titlebarSeparatorStyle = .none
        // Omit the empty unifiedCompact toolbar so AppKit keeps the native 32pt titlebar
        // and centers traffic-light buttons at y=16pt inside TermTabBarView.
        win.isMovableByWindowBackground = false
        win.minSize = NSSize(width: 560, height: 360)
        win.delegate = self
        if let savedX = prefs.winX, let savedTopY = prefs.winTopY, !NSScreen.screens.isEmpty {
            let curW = Double(win.frame.width)
            let curH = Double(win.frame.height)
            let proposedY = savedTopY - curH
            let cx = savedX + curW * 0.5
            let cy = proposedY + curH * 0.5
            var bestVF = NSScreen.screens[0].visibleFrame
            var bestArea = -1.0
            var bestDistSq = Double.greatestFiniteMagnitude
            for scr in NSScreen.screens {
                let vf = scr.visibleFrame
                let ix0 = max(savedX, Double(vf.minX))
                let iy0 = max(proposedY, Double(vf.minY))
                let ix1 = min(savedX + curW, Double(vf.maxX))
                let iy1 = min(proposedY + curH, Double(vf.maxY))
                let area = max(0.0, ix1 - ix0) * max(0.0, iy1 - iy0)
                let clampedX = min(max(cx, Double(vf.minX)), Double(vf.maxX))
                let clampedY = min(max(cy, Double(vf.minY)), Double(vf.maxY))
                let dx = cx - clampedX
                let dy = cy - clampedY
                let distSq = dx * dx + dy * dy
                if area > bestArea + 0.5 || (abs(area - bestArea) <= 0.5 && distSq < bestDistSq) {
                    bestArea = area
                    bestDistSq = distSq
                    bestVF = vf
                }
            }
            let safeW = min(max(560.0, curW), max(560.0, Double(bestVF.width)))
            let safeH = min(max(360.0, curH), max(360.0, Double(bestVF.height)))
            let maxX = max(Double(bestVF.minX), Double(bestVF.maxX) - safeW)
            let maxY = max(Double(bestVF.minY), Double(bestVF.maxY) - safeH)
            let clampedX = min(max(savedX, Double(bestVF.minX)), maxX).rounded()
            let clampedY = min(max(proposedY, Double(bestVF.minY)), maxY).rounded()
            win.setFrame(NSRect(x: clampedX, y: clampedY, width: safeW.rounded(), height: safeH.rounded()), display: false)
        } else {
            win.center()
        }
        lastNormalFrame = win.frame
        applyWindowAppearance(win)

        rootView.wantsLayer = true
        win.contentView = rootView

        tabBar.delegate = self
        canvas.delegate = self
        hud.delegate = self
        banner.onRetry = { [weak self] in
            guard let self else { return }
            if self.pipeDisconnected && self.localMode {
                self.localBridgeRetryAttempt = 0
                self.localBridgeRetryAt = nil
                self.reconnectLocalBridge()
                return
            }
            self.requestSyncSessions(passive: false)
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
        captureNormalFrame()
        layoutSubviews()
    }

    func windowDidMove(_ notification: Notification) {
        _ = notification
        captureNormalFrame()
    }

    private func captureNormalFrame() {
        guard let win = window,
              !win.isZoomed,
              !win.isMiniaturized,
              !win.styleMask.contains(.fullScreen) else { return }
        if win.frame.width >= 560, win.frame.height >= 360 {
            lastNormalFrame = win.frame
        }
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
        cancelUserAttention()
        if let tab = activeTab() {
            let had = tab.hasNotification
            tab.hasNotification = false
            removeDeliveredNotification(for: tab)
            if had {
                refreshTabBar()
            }
        }
    }

    func windowDidResignKey(_ notification: Notification) {
        _ = notification
        canvas.setWindowFocused(false)
    }

    func windowWillClose(_ notification: Notification) {
        _ = notification
        saveWindowGeometry()
        window?.delegate = nil
        window = nil
    }

    private func saveWindowGeometry() {
        guard let win = window else { return }
        let isNormal = !win.isZoomed && !win.isMiniaturized && !win.styleMask.contains(.fullScreen)
        prefs.winMaximized = !win.styleMask.contains(.fullScreen) && win.isZoomed
        let frameToSave = isNormal ? win.frame : lastNormalFrame
        if let f = frameToSave {
            prefs.winWidthDip = max(560, Int(f.width.rounded()))
            prefs.winHeightDip = max(360, Int(f.height.rounded()))
            if f.origin.x.isFinite && f.maxY.isFinite {
                prefs.winX = Double(f.origin.x.rounded())
                prefs.winTopY = Double(f.maxY.rounded())
            }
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
            let defaultTitle = localMode ? "LDQ 本机终端" : "LDQ 远程终端"
            let tabTitle = activeTab()?.title ?? ""
            let suffix = tabTitle.isEmpty ? defaultTitle : tabTitle
            win.title = deviceName.isEmpty ? suffix : "\(deviceName) - \(suffix)"
        }
        for t in tabs {
            if schemeChanged {
                t.buffer.applyScheme(scheme)
            }
            t.buffer.setContrastBoost(prefs.contrastBoost)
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
        let showBadge = prefs.notifyEnabled && prefs.notifyTabBadge
        let items = tabs.map { t in
            TermTabDisplayItem(localId: t.localId, title: t.title, status: t.status,
                               active: t.localId == activeLocalId, editing: t.editing,
                               hasNotification: showBadge && t.hasNotification)
        }
        tabBar.update(
            tabs: items,
            scheme: scheme,
            spinnerAngle: spinnerAngle,
            deviceName: deviceName,
            routeBadge: routeBadge,
            tunnelConnected: tunnelConnected
        )
    }

    private func refreshHud() {
        let st = activeTab()?.buffer.state()
        hud.updateState(
            prefs: prefs,
            scheme: scheme,
            panelIsLight: appTheme == "light",
            deviceName: deviceName,
            routeBadge: routeBadge,
            tunnelConnected: tunnelConnected,
            tabCount: tabs.count,
            gridCols: st?.cols ?? 80,
            gridRows: st?.rows ?? 24,
            credLabel: credSummaryLabel(),
            isDarwinHost: isDarwinHost,
            isLinuxHost: isLinuxHost,
            localMode: localMode,
            netState: netState,
            resolvedLatinFamily: canvas.resolvedLatinFamily
        )
    }

    private func refreshBanner() {
        if pipeDisconnected {
            banner.isHidden = false
            if localMode {
                let txt = (localBridgeRetryAt != nil)
                    ? "本机终端宿主通道已断开，正在自动恢复..."
                    : "本机终端宿主通道已断开，点击重试恢复"
                banner.update(text: txt, showRetry: true, isLight: appTheme == "light", spinnerAngle: spinnerAngle)
            } else {
                banner.update(text: "与 LDQ 远程主进程的终端通道已断开，请从主界面重新打开",
                              showRetry: false, isLight: appTheme == "light", spinnerAngle: spinnerAngle)
            }
            return
        }
        if !tunnelConnected && initSyncDone {
            banner.isHidden = false
            banner.update(text: "连接中断，后台任务仍在运行，正在重连...",
                          showRetry: true, isLight: appTheme == "light", spinnerAngle: spinnerAngle)
            return
        }
        if let t = activeTab(), t.status == .reconnecting {
            banner.isHidden = false
            banner.update(text: "连接中断，后台任务仍在运行，正在重连...",
                          showRetry: true, isLight: appTheme == "light", spinnerAngle: spinnerAngle)
            return
        }
        banner.isHidden = true
    }

    private func showToast(_ text: String) {
        toastWorkItem?.cancel()
        toastView.update(text: text, isLight: appTheme == "light")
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
                var sid = ""
                if !frame.payload.isEmpty,
                   let json = (try? JSONSerialization.jsonObject(with: frame.payload, options: [])) as? [String: Any] {
                    sid = (json["sessionId"] as? String) ?? ""
                }
                focusOrQueueSession(sid)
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
            case TermUIMsg.networkStatus:
                handleNetworkStatus(json)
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
            case TermUIMsg.stagePasteResult:
                handleStagePasteResult(json)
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
        if (v["localMode"] as? Bool) == true { localMode = true }
        if let fsid = v["focusSessionId"] as? String, !fsid.isEmpty {
            pendingFocusSessionId = fsid
        }
        deviceName = (v["deviceName"] as? String) ?? (localMode ? "本机" : "远程设备")
        if let os = v["hostOs"] as? String, !os.isEmpty { hostOs = os.lowercased() }
        if let th = v["theme"] as? String, !th.isEmpty { appTheme = (th == "light") ? "light" : "dark" }
        tunnelConnected = (v["connected"] as? Bool) ?? false
        routeBadge = formatRouteBadge(label: (v["routeLabel"] as? String) ?? "",
                                      rttMs: (v["rttMs"] as? Double) ?? 0)
        hasSavedCreds = (v["hasSavedCreds"] as? Bool) ?? false
        savedUsername = (v["savedUsername"] as? String) ?? ""
        savedDomain = (v["savedDomain"] as? String) ?? ""
        defaultUsername = (v["defaultUsername"] as? String) ?? ""
        refreshUI()
        requestSyncSessions(passive: initSyncDone)
    }

    private func handleRouteStatus(_ v: [String: Any]) {
        tunnelConnected = (v["connected"] as? Bool) ?? false
        routeBadge = formatRouteBadge(label: (v["routeLabel"] as? String) ?? "",
                                      rttMs: (v["rttMs"] as? Double) ?? 0)
        if let th = v["theme"] as? String, !th.isEmpty {
            let norm = (th == "light") ? "light" : "dark"
            if norm != appTheme {
                appTheme = norm
                refreshUI()
                return
            }
        }
        refreshTabBar()
        refreshHud()
        refreshBanner()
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
                    let isCustom = (s["customTitle"] as? Bool) ?? existing.customTitle
                    existing.customTitle = isCustom
                    existing.title = isCustom ? remoteTitle : Self.normalizeAutoTitle(remoteTitle)
                }
                continue
            }
            let tab = createTabState(sessionId: sid, shell: (s["shell"] as? String) ?? "")
            tab.shellLabel = (s["shellLabel"] as? String) ?? defaultShellLabel
            tab.elevated = (s["elevated"] as? Bool) ?? defaultElevated
            let isCustom = (s["customTitle"] as? Bool) ?? false
            tab.customTitle = isCustom
            if let remoteTitle = s["title"] as? String, !remoteTitle.isEmpty {
                tab.title = isCustom ? remoteTitle : Self.normalizeAutoTitle(remoteTitle)
            } else {
                tab.title = formatDefaultTitle(label: tab.shellLabel, elevated: tab.elevated)
            }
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
            if !tabs.isEmpty {
                if !pendingFocusSessionId.isEmpty,
                   let target = tabs.first(where: { $0.sessionId == pendingFocusSessionId }) {
                    pendingFocusSessionId = ""
                    selectTab(localId: target.localId)
                } else if let first = tabs.first {
                    selectTab(localId: first.localId)
                }
            } else {
                pendingFocusSessionId = ""
                openNewTab(shell: "", elevated: defaultElevated)
            }
        } else {
            applyPendingFocusSession()
            if !passive {
                showToast(added > 0 ? "已同步 \(added) 个后台终端会话（绿点标签点击接管）" : "当前没有其他后台运行中的终端会话")
            }
        }
        refreshUI()
    }

    private func createTabState(sessionId: String = "", shell: String = "") -> TermTabState {
        let lid = nextLocalId
        nextLocalId += 1
        let (cols, rows) = canvas.desiredGridSize()
        let tab = TermTabState(localId: lid, cols: cols, rows: rows, scheme: scheme, contrastBoost: prefs.contrastBoost)
        tab.sessionId = sessionId
        tab.shell = shell
        tab.buffer.onOutput = { [weak self] data in
            guard let self, self.activeLocalId == lid else { return }
            self.socket.sendTabInput(localId: lid, bytes: data)
        }
        tab.buffer.onTitle = { [weak self] title in
            guard let self, let cur = self.tabs.first(where: { $0.localId == lid }) else { return }
            if !cur.customTitle && !title.isEmpty {
                cur.title = Self.normalizeAutoTitle(title)
                self.refreshTabBar()
            }
        }
        tab.buffer.onClipboard = { mask, text in
            guard !text.isEmpty else { return }
            let wantClipboard = mask == 0 || (mask & (LDQ_TERM_SELECTION_CLIPBOARD | LDQ_TERM_SELECTION_SELECT)) != 0
            guard wantClipboard else { return }
            let write = {
                let pb = NSPasteboard.general
                pb.clearContents()
                pb.setString(text, forType: .string)
            }
            if Thread.isMainThread {
                write()
            } else {
                DispatchQueue.main.async(execute: write)
            }
        }
        tab.buffer.onNotification = { [weak self] kind, title, body in
            let dispatch: () -> Void = {
                self?.handleTabNotification(localId: lid, kind: kind, title: title, body: body)
            }
            if Thread.isMainThread {
                dispatch()
            } else {
                DispatchQueue.main.async(execute: dispatch)
            }
        }
        return tab
    }

    // MARK: - Notifications (Dock Bounce, Tab Badge, UNUserNotificationCenter, Sound)

    private func configureUserNotificationsIfBundled() {
        guard isBundledApp, !unCenterConfigured else { return }
        unCenterConfigured = true
        UNUserNotificationCenter.current().delegate = self
    }

    private func cancelUserAttention() {
        if attentionRequestId != 0 {
            NSApp.cancelUserAttentionRequest(attentionRequestId)
            attentionRequestId = 0
        }
    }

    private func removeDeliveredNotification(for tab: TermTabState) {
        guard isBundledApp else { return }
        UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: [tab.notifIdentifier])
    }

    private func removeAllDeliveredNotifications() {
        guard isBundledApp else { return }
        let ids = tabs.map(\.notifIdentifier)
        if !ids.isEmpty {
            UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: ids)
        }
    }

    private func postDesktopNotification(tab: TermTabState, title: String, body: String, playSound: Bool) {
        guard isBundledApp else { return }
        configureUserNotificationsIfBundled()
        let center = UNUserNotificationCenter.current()
        let notifId = tab.notifIdentifier
        let tabLocalId = Int(tab.localId)

        let enqueue = {
            let content = UNMutableNotificationContent()
            content.title = title
            content.body = body
            if playSound {
                content.sound = .default
            }
            content.userInfo = ["localId": tabLocalId]
            let req = UNNotificationRequest(identifier: notifId, content: content, trigger: nil)
            center.add(req, withCompletionHandler: nil)
        }

        if !unAuthRequested {
            unAuthRequested = true
            center.requestAuthorization(options: [.alert, .sound]) { granted, _ in
                if granted {
                    enqueue()
                }
            }
        } else {
            center.getNotificationSettings { settings in
                if settings.authorizationStatus == .authorized || settings.authorizationStatus == .provisional {
                    enqueue()
                }
            }
        }
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        _ = center
        _ = notification
        var opts: UNNotificationPresentationOptions = [.banner, .list]
        if prefs.notifySound {
            opts.insert(.sound)
        }
        completionHandler(opts)
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse,
        withCompletionHandler completionHandler: @escaping () -> Void
    ) {
        _ = center
        let targetId = (response.notification.request.content.userInfo["localId"] as? Int).map { UInt32($0) } ?? 0
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            NSApp.activate(ignoringOtherApps: true)
            self.window?.makeKeyAndOrderFront(nil)
            self.cancelUserAttention()
            if targetId != 0, self.tabs.contains(where: { $0.localId == targetId }) {
                self.selectTab(localId: targetId)
            }
        }
        completionHandler()
    }

    private func handleTabNotification(localId: UInt32, kind: TermNotificationKind, title: String, body: String) {
        guard prefs.notifyEnabled else { return }
        if kind == .bell && !prefs.notifyOnBell { return }
        guard let tab = tabs.first(where: { $0.localId == localId }) else { return }

        let isActiveTab = (localId == activeLocalId)
        let isWindowFocused = (window?.isKeyWindow ?? false) && NSApp.isActive
        let now = Date().timeIntervalSinceReferenceDate

        // 1. Inactive tab unread indicator
        if !isActiveTab && prefs.notifyTabBadge {
            if !tab.hasNotification {
                tab.hasNotification = true
                refreshTabBar()
            }
        }

        // 2. Dock icon bounce when window is not focused
        if !isWindowFocused && prefs.notifyAttention {
            if now - tab.lastAttentionAt >= 1.5 {
                tab.lastAttentionAt = now
                attentionRequestId = NSApp.requestUserAttention(.informationalRequest)
            }
        }

        // 3. System desktop notification for rich OSC 9/99/777 events
        var postedDesktopWithSound = false
        if kind != .bell && prefs.notifyDesktop && (!isWindowFocused || !isActiveTab) {
            if now - tab.lastDesktopNotifyAt >= 3.0 {
                tab.lastDesktopNotifyAt = now
                var tabLabel = tab.title.isEmpty ? (localMode ? "本机终端" : deviceName) : tab.title
                if !localMode && !deviceName.isEmpty && !tabLabel.contains(deviceName) {
                    tabLabel += " · \(deviceName)"
                }
                let summary: String
                let msgBody: String
                if !title.isEmpty && !body.isEmpty {
                    summary = title
                    msgBody = body
                } else if !body.isEmpty {
                    summary = tabLabel
                    msgBody = body
                } else if !title.isEmpty {
                    summary = tabLabel
                    msgBody = title
                } else {
                    summary = tabLabel
                    msgBody = "终端有新通知"
                }
                postDesktopNotification(tab: tab, title: summary, body: msgBody, playSound: prefs.notifySound)
                if prefs.notifySound && isBundledApp {
                    postedDesktopWithSound = true
                }
            }
        }

        // 4. Optional sound (avoid double-beep when UNNotification already plays sound)
        if prefs.notifySound && !postedDesktopWithSound && (!isWindowFocused || !isActiveTab) {
            if now - tab.lastSoundAt >= 1.2 {
                tab.lastSoundAt = now
                NSSound.beep()
            }
        }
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

    private func claimActiveTabSize(force: Bool = false) {
        guard let tab = activeTab(), tab.status == .connected else { return }
        let now = Date().timeIntervalSinceReferenceDate
        if !force && (now - lastClaimAt) < 0.4 { return }
        lastClaimAt = now
        let (cols, rows) = canvas.desiredGridSize()
        tab.buffer.resize(cols: cols, rows: rows)
        lastSyncedCols = cols
        lastSyncedRows = rows
        socket.sendTabResize(localId: tab.localId, cols: UInt16(cols), rows: UInt16(rows))
    }

    private func selectTab(localId: UInt32) {
        guard let tab = tabs.first(where: { $0.localId == localId }) else { return }
        let hadNotif = tab.hasNotification
        tab.hasNotification = false
        removeDeliveredNotification(for: tab)
        let changed = (activeLocalId != localId)
        activeLocalId = localId
        if tab.status == .detached && !tab.sessionId.isEmpty {
            attachTab(tab)
        } else if changed && tab.status == .connected {
            claimActiveTabSize(force: true)
        }
        if changed {
            refreshUI()
        } else if hadNotif {
            refreshTabBar()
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
        let currentSeq = (v["currentSeq"] as? NSNumber)?.uint64Value ?? 0
        let baseSeq = (v["replayBaseSeq"] as? NSNumber)?.uint64Value ?? 0
        var sessSeq: UInt64 = 0
        if baseSeq > tab.lastSeq {
            tab.lastSeq = baseSeq
        }
        if let sess = v["session"] as? [String: Any] {
            sessSeq = (sess["seq"] as? NSNumber)?.uint64Value ?? 0
            tab.sessionId = (sess["sessionId"] as? String) ?? tab.sessionId
            tab.shell = (sess["shell"] as? String) ?? tab.shell
            tab.shellLabel = (sess["shellLabel"] as? String) ?? tab.shellLabel
            tab.elevated = (sess["elevated"] as? Bool) ?? tab.elevated
            let isCustom = (sess["customTitle"] as? Bool) ?? tab.customTitle
            tab.customTitle = isCustom
            if let t = sess["title"] as? String, !t.isEmpty, !tab.editing {
                tab.title = isCustom ? t : Self.normalizeAutoTitle(t)
            }
        }
        tab.replayEndSeq = max(tab.replayEndSeq, max(currentSeq, max(sessSeq, baseSeq)))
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
        let isReplay = (tab.replayEndSeq > 0 && seq <= tab.replayEndSeq)
        tab.buffer.setNotificationsSuppressed(isReplay)
        tab.buffer.write(bytes)
        tab.buffer.setNotificationsSuppressed(false)
        return lid == activeLocalId
    }

    private func handleTabTitle(_ v: [String: Any]) {
        let lid = (v["localId"] as? NSNumber)?.uint32Value ?? 0
        let sid = (v["sessionId"] as? String) ?? ""
        guard let tab = tabs.first(where: { ($0.localId == lid && lid != 0) || (!sid.isEmpty && $0.sessionId == sid) }) else { return }
        let isCustom = (v["customTitle"] as? Bool) ?? tab.customTitle
        tab.customTitle = isCustom
        if let title = v["title"] as? String, !title.isEmpty, !tab.editing {
            tab.title = isCustom ? title : Self.normalizeAutoTitle(title)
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

    private func scheduleLocalBridgeReconnect() {
        guard localMode && pipeDisconnected else { return }
        let backoffs: [TimeInterval] = [0.35, 0.8, 1.5, 2.5, 4.0]
        if localBridgeRetryAttempt >= 10 {
            localBridgeRetryAt = nil
            refreshBanner()
            return
        }
        let idx = min(localBridgeRetryAttempt, backoffs.count - 1)
        localBridgeRetryAt = Date().addingTimeInterval(backoffs[idx])
        localBridgeRetryAttempt += 1
        refreshBanner()
    }

    private func reconnectLocalBridge() {
        guard localMode && pipeDisconnected else { return }
        if let proc = localBridgeProcess, proc.isRunning {
            proc.terminate()
        }
        localBridgeProcess = nil
        if !localBridgeSocketPath.isEmpty {
            _ = unlink(localBridgeSocketPath)
            localBridgeSocketPath = ""
        }
        socketPath = ""
        guard spawnLocalHostBridgeIfNeeded(), socket.connect(socketPath: socketPath, timeoutMs: 2500) else {
            TermLog.write("[pipe] local bridge recovery failed reason=\(socket.lastFailReason) err=\(socket.lastErrno)")
            scheduleLocalBridgeReconnect()
            return
        }
        pipeDisconnected = false
        tunnelConnected = true
        routeBadge = "本机"
        localBridgeRetryAt = nil
        localBridgeRetryAttempt = 0
        TermLog.write("[pipe] local bridge recovered socket=\(socketPath)")
        for tab in tabs where !tab.sessionId.isEmpty && tab.status != .exited && tab.status != .error {
            tab.reconnectAttempt = 0
            tab.nextRetryAt = nil
            attachTab(tab)
        }
        showToast("已恢复本机终端连接")
        refreshUI()
    }

    private func tickReconnect() {
        if pipeDisconnected {
            if localMode, let retryAt = localBridgeRetryAt, Date() >= retryAt {
                localBridgeRetryAt = nil
                reconnectLocalBridge()
            }
            return
        }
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
        if localMode {
            for tab in tabs {
                tab.nextRetryAt = nil
                if !tab.sessionId.isEmpty && (tab.status == .connecting || tab.status == .connected) {
                    tab.status = .reconnecting
                    tab.reconnectAttempt = 0
                }
            }
            localBridgeRetryAttempt = 0
            scheduleLocalBridgeReconnect()
            refreshUI()
            return
        }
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
        removeDeliveredNotification(for: tab)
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
        } else if isLinuxHost {
            list = [TermShellOption(id: "bash", label: "Bash"),
                    TermShellOption(id: "sh", label: "sh"),
                    TermShellOption(id: "zsh", label: "Zsh")]
        } else {
            list = [TermShellOption(id: "pwsh", label: "PowerShell 7"),
                    TermShellOption(id: "powershell", label: "Windows PowerShell"),
                    TermShellOption(id: "cmd", label: "命令提示符 (CMD)")]
        }
        if localMode {
            let rolePrefix = localElevated ? "root" : "本机"
            for sh in list {
                let item = NSMenuItem(title: "\(rolePrefix): \(sh.label)",
                                      action: localElevated ? #selector(menuNewAdminShell(_:)) : #selector(menuNewNormalShell(_:)),
                                      keyEquivalent: "")
                item.representedObject = sh.id
                item.target = self
                menu.addItem(item)
            }
        } else if isUnixHost {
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
            let credItem = NSMenuItem(title: "使用指定 \(hostOsLabel) 账号新建...", action: #selector(menuForceLogon), keyEquivalent: "")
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

    func canvasDidRequestCopy(_ text: String, singleLine: Bool = false) {
        let pb = NSPasteboard.general
        pb.clearContents()
        pb.setString(text, forType: .string)
        showToast(singleLine ? "已单行复制到剪贴板" : "已复制到剪贴板")
    }

    private func isImagePath(_ path: String) -> Bool {
        let ext = (path as NSString).pathExtension.lowercased()
        return ["png", "jpg", "jpeg", "webp", "gif", "bmp", "svg", "avif", "heic", "tif", "tiff", "ico"].contains(ext)
    }

    private func formatByteSize(_ bytes: UInt64) -> String {
        if bytes >= 1024 * 1024 {
            return String(format: "%.1f MB", Double(bytes) / (1024.0 * 1024.0))
        }
        if bytes >= 1024 {
            return String(format: "%.0f KB", Double(bytes) / 1024.0)
        }
        return "\(bytes) B"
    }

    private func handleStagePasteResult(_ v: [String: Any]) {
        let lid = UInt32((v["localId"] as? Int) ?? 0)
        if (v["ok"] as? Bool) == true {
            let pasteText = (v["pasteText"] as? String) ?? ""
            if let tab = tabs.first(where: { $0.localId == lid }), tab.status == .connected, !pasteText.isEmpty {
                tab.buffer.clearGhostSuggestion()
                tab.buffer.scrollToBottom()
                tab.buffer.sendPaste(pasteText)
                if !localMode {
                    let cnt = (v["count"] as? Int) ?? 1
                    showToast(cnt > 1 ? "已上传并粘贴 \(cnt) 个文件路径" : "已上传并粘贴路径")
                }
                canvas.needsDisplay = true
            }
        } else {
            showToast((v["error"] as? String) ?? "粘贴图片/文件失败")
        }
    }

    private func triggerStagePasteFiles(_ paths: [String], kind: String, deleteAfterSend: Bool) {
        guard let tab = activeTab(), tab.status == .connected else {
            if deleteAfterSend {
                for p in paths { try? FileManager.default.removeItem(atPath: p) }
            }
            showToast("当前终端尚未连接")
            return
        }
        let maxBytes: UInt64 = 20 * 1024 * 1024
        var valid: [String] = []
        var totalBytes: UInt64 = 0
        for p in paths {
            var isDir: ObjCBool = false
            guard FileManager.default.fileExists(atPath: p, isDirectory: &isDir) else { continue }
            if isDir.boolValue {
                if localMode { valid.append(p) }
                continue
            }
            let attrs = try? FileManager.default.attributesOfItem(atPath: p)
            let sz = (attrs?[.size] as? NSNumber)?.uint64Value ?? 0
            if !localMode && (sz == 0 || sz > maxBytes) {
                if deleteAfterSend { try? FileManager.default.removeItem(atPath: p) }
                showToast(sz == 0 ? "粘贴文件为空" : "单个文件超过 20 MB 上限")
                return
            }
            totalBytes += sz
            valid.append(p)
            if valid.count >= 16 { break }
        }
        guard !valid.isEmpty else {
            if deleteAfterSend {
                for p in paths { try? FileManager.default.removeItem(atPath: p) }
            }
            showToast("仅支持粘贴/拖入本地文件")
            return
        }
        nextStagePasteReqId &+= 1
        if !localMode {
            let label = (kind == "image") ? "图片" : "文件"
            if valid.count > 1 {
                showToast("正在上传 \(valid.count) 个\(label) (\(formatByteSize(totalBytes)))...")
            } else {
                showToast("正在上传\(label) (\(formatByteSize(totalBytes)))...")
            }
        }
        socket.sendJSON(TermUIMsg.stagePaste, object: [
            "reqId": Int(nextStagePasteReqId),
            "localId": Int(tab.localId),
            "paths": valid,
            "kind": kind,
            "deleteAfterSend": deleteAfterSend
        ])
    }

    func canvasDidRequestPaste() {
        guard let tab = activeTab(), tab.status == .connected else { return }
        let pb = NSPasteboard.general
        // Check Finder file URLs before plain text (Finder puts bare filename into .string alongside .fileURL).
        if let urls = pb.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL],
           !urls.isEmpty {
            let paths = urls.prefix(16).map { $0.path }.filter { !$0.isEmpty }
            if !paths.isEmpty {
                let allImg = paths.allSatisfy { isImagePath($0) }
                triggerStagePasteFiles(paths, kind: allImg ? "image" : "file", deleteAfterSend: false)
                return
            }
        }
        if let str = pb.string(forType: .string), !str.isEmpty {
            var pasteStr = str
            if !tab.buffer.state().bracketedPaste && Self.hasPasteLineBreak(pasteStr) {
                guard let resolved = confirmUnsafeMultilinePaste(pasteStr) else {
                    return
                }
                pasteStr = resolved
            }
            tab.buffer.clearGhostSuggestion()
            tab.buffer.scrollToBottom()
            tab.buffer.sendPaste(pasteStr)
            return
        }
        var pngData = pb.data(forType: .png)
        if pngData == nil, let tiff = pb.data(forType: .tiff), let rep = NSBitmapImageRep(data: tiff) {
            pngData = rep.representation(using: .png, properties: [:])
        }
        if let data = pngData, !data.isEmpty {
            clipTempSeq &+= 1
            let tmpPath = (NSTemporaryDirectory() as NSString).appendingPathComponent("ldq-term-clip-\(getpid())-\(clipTempSeq).png")
            do {
                try data.write(to: URL(fileURLWithPath: tmpPath), options: .atomic)
                chmod(tmpPath, 0o600)
                triggerStagePasteFiles([tmpPath], kind: "image", deleteAfterSend: true)
            } catch {
                showToast("读取剪贴板图片失败")
            }
        }
    }

    func canvasDidDropFilePaths(_ paths: [String]) {
        guard !paths.isEmpty else { return }
        let allImg = paths.allSatisfy { isImagePath($0) }
        triggerStagePasteFiles(paths, kind: allImg ? "image" : "file", deleteAfterSend: false)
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
        prefs.fontSizePt = clampSnapFontSizePt(prefs.fontSizePt + Double(delta) * 0.5)
        prefs.save()
        refreshUI()
    }

    func canvasDidResetFontSize() {
        prefs.fontSizePt = 14.0
        prefs.save()
        refreshUI()
    }

    func canvasDidOpenURLString(_ urlString: String) {
        let lower = urlString.lowercased()
        if lower.hasPrefix("file://") {
            var rest = String(urlString.dropFirst(7))
            if let cut = rest.firstIndex(where: { $0 == "#" || $0 == "?" }) {
                rest = String(rest[..<cut])
            }
            let decoded = rest.removingPercentEncoding ?? rest
            let posixPath: String
            if decoded.lowercased().hasPrefix("localhost/") {
                posixPath = String(decoded.dropFirst(9))
            } else {
                posixPath = decoded
            }
            guard posixPath.hasPrefix("/") else { return }
            guard FileManager.default.fileExists(atPath: posixPath) else {
                showToast(localMode ? "文件不存在: \(posixPath)" : "该文件不在本机: \(posixPath)")
                return
            }
            NSWorkspace.shared.open(URL(fileURLWithPath: posixPath))
            return
        }
        if lower.hasPrefix("http://") || lower.hasPrefix("https://") {
            let url = URL(string: urlString) ?? {
                var allowed = CharacterSet.urlQueryAllowed
                allowed.formUnion(.urlFragmentAllowed)
                allowed.insert(charactersIn: ":/?#[]@!$&'()*+,;=%")
                guard let encoded = urlString.addingPercentEncoding(withAllowedCharacters: allowed) else { return nil }
                return URL(string: encoded)
            }()
            if let url {
                NSWorkspace.shared.open(url)
            }
        }
    }

    func canvasDidClickCanvas() {
        tabBar.dismissRenameField(commit: true)
        claimActiveTabSize(force: false)
    }

    func canvasDidScrollWheel() {
        claimActiveTabSize(force: false)
    }

    // MARK: - HUD Delegate

    func hudDidUpdatePrefs(_ prefs: TermPrefs) {
        self.prefs = prefs
        self.prefs.save()
        if !prefs.notifyEnabled || !prefs.notifyAttention {
            cancelUserAttention()
        }
        if !prefs.notifyEnabled || !prefs.notifyDesktop {
            removeAllDeliveredNotifications()
        }
        refreshUI()
    }

    private func handleNetworkStatus(_ v: [String: Any]) {
        netState.connected = (v["connected"] as? Bool) ?? false
        netState.transportMode = (v["transportMode"] as? String) ?? "P2P_FIRST"
        netState.autoSwitchRelay = (v["autoSwitchRelay"] as? Bool) ?? true
        netState.hasTunnelToken = (v["hasTunnelToken"] as? Bool) ?? false
        netState.tunnelServer = (v["tunnelServer"] as? String) ?? ""
        netState.modeLabel = (v["modeLabel"] as? String) ?? "未连接"
        netState.activeRoute = (v["activeRoute"] as? String) ?? ""
        netState.activeAddr = (v["activeAddr"] as? String) ?? ""
        netState.rttMs = (v["rttMs"] as? Double) ?? -1.0
        netState.minRttMs = (v["minRttMs"] as? Double) ?? -1.0
        netState.jitterMs = (v["jitterMs"] as? Double) ?? 0.0
        netState.lossPct = (v["lossPct"] as? Double) ?? 0.0
        netState.rxBytesPerSec = UInt64(max(0.0, (v["rxBytesPerSec"] as? Double) ?? 0.0))
        netState.txBytesPerSec = UInt64(max(0.0, (v["txBytesPerSec"] as? Double) ?? 0.0))
        netState.totalRxBytes = UInt64(max(0.0, (v["totalRxBytes"] as? Double) ?? 0.0))
        netState.totalTxBytes = UInt64(max(0.0, (v["totalTxBytes"] as? Double) ?? 0.0))
        netState.startedAtMs = Int64((v["startedAtMs"] as? Double) ?? 0.0)
        netState.relayDisabled = (v["relayDisabled"] as? Bool) ?? false
        netState.notice = (v["notice"] as? String) ?? ""
        netState.error = (v["error"] as? String) ?? ""
        netState.relayPoolIds = (v["relayPoolIds"] as? [String]) ?? []
        if let arr = v["relayPool"] as? [[String: Any]] {
            netState.relayPool = arr.map {
                TermNetRelayEntry(
                    id: ($0["id"] as? String) ?? "",
                    name: ($0["name"] as? String) ?? "",
                    addr: ($0["addr"] as? String) ?? ""
                )
            }
        }
        if let arr = v["routes"] as? [[String: Any]] {
            netState.routes = arr.map {
                TermNetRoute(
                    kind: ($0["kind"] as? String) ?? "",
                    label: ($0["label"] as? String) ?? "",
                    nodeName: ($0["nodeName"] as? String) ?? "",
                    addr: ($0["addr"] as? String) ?? "",
                    reachable: ($0["reachable"] as? Bool) ?? false,
                    relayDisabled: ($0["relayDisabled"] as? Bool) ?? false,
                    rttMs: ($0["rttMs"] as? Double) ?? 0.0,
                    lossPct: ($0["lossPct"] as? Double) ?? 0.0,
                    current: ($0["current"] as? Bool) ?? false
                )
            }
        }
        refreshUI()
    }

    func hudDidRequestSwitchRoute(kind: String, addr: String) {
        socket.sendJSON(TermUIMsg.switchRoute, object: ["kind": kind, "addr": addr])
        showToast("正在切换通信线路...")
    }

    func hudDidRequestReconnectTunnel() {
        socket.sendJSON(TermUIMsg.reconnect, object: [:])
        showToast("正在重新连接...")
    }

    func hudDidRequestApplyNetworkConfig(transportMode: String?, autoSwitchRelay: Bool?, relayPoolIds: [String]?, reconnectNow: Bool) {
        var body: [String: Any] = ["reconnectNow": reconnectNow]
        if let transportMode { body["transportMode"] = transportMode }
        if let autoSwitchRelay { body["autoSwitchRelay"] = autoSwitchRelay }
        if let relayPoolIds { body["relayPoolIds"] = relayPoolIds }
        socket.sendJSON(TermUIMsg.applyNetCfg, object: body)
        if reconnectNow { showToast("已应用新通道参数，正在重连...") }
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

    private static func hasPasteLineBreak(_ s: String) -> Bool {
        s.contains("\n") || s.contains("\r")
    }

    private static func collapseMultilineToSingleLine(_ raw: String) -> String {
        var norm = raw.replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        while norm.hasSuffix("\n") {
            norm.removeLast()
        }
        let parts = norm.split(separator: "\n", omittingEmptySubsequences: false)
        var out = ""
        for (idx, rawSeg) in parts.enumerated() {
            var seg = String(rawSeg)
            let hasMore = idx + 1 < parts.count
            if !out.isEmpty {
                while seg.first == " " || seg.first == "\t" {
                    seg.removeFirst()
                }
            }
            if hasMore && seg.hasSuffix("\\") {
                seg.removeLast()
                while seg.last == " " || seg.last == "\t" {
                    seg.removeLast()
                }
            }
            if !seg.isEmpty {
                if !out.isEmpty && out.last != " " && out.last != "\t" {
                    out.append(" ")
                }
                out.append(seg)
            }
        }
        return out
    }

    private func confirmUnsafeMultilinePaste(_ text: String) -> String? {
        let norm = text.replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        let breaks = norm.filter { $0 == "\n" }.count
        let preview = text.count > 140 ? String(text.prefix(140)) + "..." : text
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = "多行粘贴确认"
        alert.informativeText = "剪贴板文本包含 \(breaks) 处换行，当前终端未开启括号粘贴模式，直接粘贴可能导致命令立即自动执行。\n\n预览：\n\(preview)"
        alert.addButton(withTitle: "合并为单行粘贴")
        alert.addButton(withTitle: "原样粘贴")
        alert.addButton(withTitle: "取消")
        let resp = alert.runModal()
        switch resp {
        case .alertFirstButtonReturn:
            let collapsed = Self.collapseMultilineToSingleLine(text)
            return collapsed.isEmpty ? nil : collapsed
        case .alertSecondButtonReturn:
            return text
        default:
            return nil
        }
    }

    func hudDidRequestCopy() {
        if let text = activeTab()?.buffer.copySelectedText(), !text.isEmpty {
            canvasDidRequestCopy(text, singleLine: false)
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
        let acctName = hostOsLabel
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
            let ec = NSButton(checkboxWithTitle: isUnixHost ? "以 root 权限启动" : "以管理员权限启动", target: nil, action: nil)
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
