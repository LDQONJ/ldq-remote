import AppKit
import ApplicationServices
import CLdqMacVDD
import CoreGraphics
import Foundation
import LdqStreamerCore

/// Blocks local physical HID input when requested and/or constrains cursor movement inside
/// the active virtual display during privacy screen mode.
final class LocalInputAndCursorGuard {
    private let lock = NSLock()
    private var tap: CFMachPort?
    private var runLoopSource: CFRunLoopSource?
    private var tapThread: Thread?
    private var tapRunLoop: CFRunLoop?

    private var blockAllLocalInput = false
    private var confineRectPts: CGRect?
    private var onEmergencyPanic: (() -> Void)?

    func configure(
        blockLocalInput: Bool,
        confineToVirtualBoundsPts: CGRect?,
        onEmergencyPanic: @escaping () -> Void
    ) {
        let needTap = blockLocalInput || confineToVirtualBoundsPts != nil
        lock.lock()
        self.blockAllLocalInput = blockLocalInput
        self.confineRectPts = confineToVirtualBoundsPts
        self.onEmergencyPanic = onEmergencyPanic
        let hasTap = self.tap != nil
        lock.unlock()

        if needTap && !hasTap {
            startTap()
        } else if !needTap && hasTap {
            stopTap()
        }
    }

    func stop() {
        lock.lock()
        self.blockAllLocalInput = false
        self.confineRectPts = nil
        lock.unlock()
        stopTap()
    }

    private static let guardedEventMask: CGEventMask = {
        let types: [CGEventType] = [
            .keyDown, .keyUp, .flagsChanged, .mouseMoved,
            .leftMouseDown, .leftMouseUp, .leftMouseDragged,
            .rightMouseDown, .rightMouseUp, .rightMouseDragged,
            .otherMouseDown, .otherMouseUp, .otherMouseDragged,
            .scrollWheel,
        ]
        return types.reduce(0) { acc, type in
            acc | (CGEventMask(1) << type.rawValue)
        }
    }()

    private static let eventTapCallback: CGEventTapCallBack = { _, type, event, refcon in
        guard let refcon else {
            return Unmanaged.passUnretained(event)
        }
        let guardObj = Unmanaged<LocalInputAndCursorGuard>.fromOpaque(refcon).takeUnretainedValue()
        return guardObj.handleEvent(type: type, event: event)
    }

    private func startTap() {
        guard AXIsProcessTrusted() else {
            fputs("[input-guard] ⚠️ Accessibility未授权，跳过本机输入拦截/光标锁定\n", stderr)
            fflush(stderr)
            return
        }
        let sem = DispatchSemaphore(value: 0)
        let t = Thread { [weak self] in
            self?.runTapThread(readySemaphore: sem)
        }
        t.name = "ldq-local-input-guard"
        lock.lock()
        tapThread = t
        lock.unlock()
        t.start()
        _ = sem.wait(timeout: .now() + 1.0)
        lock.lock()
        let created = (tap != nil)
        lock.unlock()
        if !created {
            fputs("[input-guard] ⚠️ CGEventTap 创建失败，已回退仅软遮罩防护\n", stderr)
            fflush(stderr)
        }
    }

    private func runTapThread(readySemaphore: DispatchSemaphore) {
        let userPtr = Unmanaged.passUnretained(self).toOpaque()
        guard let port = CGEvent.tapCreate(
            tap: .cghidEventTap,
            place: .headInsertEventTap,
            options: .defaultTap,
            eventsOfInterest: Self.guardedEventMask,
            callback: Self.eventTapCallback,
            userInfo: userPtr
        ) else {
            readySemaphore.signal()
            return
        }

        let src = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, port, 0)
        let rl = CFRunLoopGetCurrent()
        CFRunLoopAddSource(rl, src, .commonModes)
        CGEvent.tapEnable(tap: port, enable: true)

        lock.lock()
        tap = port
        runLoopSource = src
        tapRunLoop = rl
        lock.unlock()
        readySemaphore.signal()

        CFRunLoopRun()
    }

    private func stopTap() {
        lock.lock()
        let port = tap
        let src = runLoopSource
        let rl = tapRunLoop
        tap = nil
        runLoopSource = nil
        tapRunLoop = nil
        tapThread = nil
        lock.unlock()

        if let port {
            CGEvent.tapEnable(tap: port, enable: false)
            CFMachPortInvalidate(port)
        }
        if let rl, let src {
            CFRunLoopRemoveSource(rl, src, .commonModes)
            CFRunLoopStop(rl)
        }
    }

    private func handleEvent(type: CGEventType, event: CGEvent) -> Unmanaged<CGEvent>? {
        if type == .tapDisabledByTimeout || type == .tapDisabledByUserInput {
            lock.lock()
            let port = tap
            lock.unlock()
            if let port {
                CGEvent.tapEnable(tap: port, enable: true)
            }
            return Unmanaged.passUnretained(event)
        }

        // Allow every event injected by our own InputInjector cleanly.
        if VirtualDisplayMath.isInjectedEventTag(event.getIntegerValueField(.eventSourceUserData)) {
            return Unmanaged.passUnretained(event)
        }

        // Local emergency escape chord: Ctrl + Option + Cmd + Escape lifts local block/curtain immediately.
        if type == .keyDown {
            let keyCode = event.getIntegerValueField(.keyboardEventKeycode)
            let flags = event.flags
            if keyCode == 53
                && flags.contains(.maskControl)
                && flags.contains(.maskAlternate)
                && flags.contains(.maskCommand) {
                lock.lock()
                blockAllLocalInput = false
                let cb = onEmergencyPanic
                lock.unlock()
                if let cb {
                    DispatchQueue.main.async(execute: cb)
                }
                return Unmanaged.passUnretained(event)
            }
        }

        lock.lock()
        let block = blockAllLocalInput
        let confine = confineRectPts
        lock.unlock()

        if block {
            return nil
        }

        if let confine, isMouseEventType(type) {
            let loc = event.location
            let clamped = VirtualDisplayMath.clampPointToDisplayBounds(
                pointX: Double(loc.x),
                pointY: Double(loc.y),
                originX: Double(confine.origin.x),
                originY: Double(confine.origin.y),
                widthPts: Double(confine.size.width),
                heightPts: Double(confine.size.height)
            )
            if clamped.clamped {
                event.location = CGPoint(x: clamped.x, y: clamped.y)
            }
        }
        return Unmanaged.passUnretained(event)
    }

    private func isMouseEventType(_ t: CGEventType) -> Bool {
        switch t {
        case .mouseMoved, .leftMouseDown, .leftMouseUp, .leftMouseDragged,
             .rightMouseDown, .rightMouseUp, .rightMouseDragged,
             .otherMouseDown, .otherMouseUp, .otherMouseDragged, .scrollWheel:
            return true
        default:
            return false
        }
    }
}

/// Draws the macOS privacy screensaver (custom image or built-in 16:9 black LDQ logo) in physical-monitor coordinates.
private final class PrivacyCurtainView: NSView {
    private var config: PrivacyScreensaverConfig
    private var customImage: NSImage?
    private var displayPixelSize: CGSize
    private var displayID: String

    init(frame frameRect: NSRect, config: PrivacyScreensaverConfig, customImage: NSImage?, displayPixelSize: CGSize, displayID: String) {
        self.config = config
        self.customImage = customImage
        self.displayPixelSize = displayPixelSize
        self.displayID = displayID
        super.init(frame: frameRect)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var isFlipped: Bool { true }
    override var isOpaque: Bool { true }

    func updateContent(config: PrivacyScreensaverConfig, customImage: NSImage?, displayPixelSize: CGSize, displayID: String) {
        self.config = config
        self.customImage = customImage
        self.displayPixelSize = displayPixelSize
        self.displayID = displayID
        self.needsDisplay = true
    }

    override func draw(_ dirtyRect: NSRect) {
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }
        ctx.setFillColor(NSColor.black.cgColor)
        ctx.fill(bounds)

        if !config.screensaverEnabled {
            return
        }

        let scaleX = bounds.width / max(1.0, displayPixelSize.width)
        let scaleY = bounds.height / max(1.0, displayPixelSize.height)
        let dstPixels = CGSize(width: max(1.0, displayPixelSize.width), height: max(1.0, displayPixelSize.height))

        if let img = customImage,
           let cgImg = img.cgImage(forProposedRect: nil, context: nil, hints: nil),
           cgImg.width > 0, cgImg.height > 0 {
            let src = CGSize(width: CGFloat(cgImg.width), height: CGFloat(cgImg.height))
            let dispCfg = config.config(forDisplayID: displayID)
            let pxRect = PrivacyScreensaverConfig.computeFitRect(
                destination: dstPixels,
                source: src,
                fitMode: dispCfg.fitMode,
                coverOffsetX: dispCfg.coverOffsetX,
                coverOffsetY: dispCfg.coverOffsetY
            )
            let drawRect = CGRect(
                x: pxRect.origin.x * scaleX,
                y: pxRect.origin.y * scaleY,
                width: pxRect.width * scaleX,
                height: pxRect.height * scaleY
            )
            ctx.saveGState()
            ctx.clip(to: bounds)
            // Flip locally so CGImage renders upright inside a flipped NSView.
            ctx.translateBy(x: 0, y: drawRect.origin.y * 2 + drawRect.height)
            ctx.scaleBy(x: 1, y: -1)
            ctx.interpolationQuality = .high
            ctx.draw(cgImg, in: drawRect)
            ctx.restoreGState()
            return
        }

        // Built-in black logo screensaver drawn at logical point size so it stays consistent
        // across landscape 2K and portrait high-DPI 4K monitors instead of scaling a 16:9 canvas.
        drawBuiltinLogoScreensaver(in: ctx)
    }

    private func drawBuiltinLogoScreensaver(in ctx: CGContext) {
        let dstW = max(1.0, bounds.width)
        let dstH = max(1.0, bounds.height)
        let baseLogo: CGFloat = 120.0
        let maxLogo = min(dstW, dstH) * 0.34
        let logoSize = max(32.0, min(baseLogo, maxLogo))
        let ratio = logoSize / 120.0
        let gap: CGFloat = 24.0 * ratio
        let fontSize: CGFloat = 27.0 * ratio
        let font = NSFont.systemFont(ofSize: fontSize, weight: .regular)
        let attrs: [NSAttributedString.Key: Any] = [
            .font: font,
            .foregroundColor: NSColor.white,
        ]
        let text = "LDQ远程接管中" as NSString
        let textSize = text.size(withAttributes: attrs)
        let groupH = logoSize + gap + textSize.height
        let topY = max(0.0, (dstH - groupH) * 0.48)
        let logoX = (dstW - logoSize) / 2.0
        let logoY = topY

        ctx.saveGState()
        ctx.clip(to: bounds)
        ctx.setShouldAntialias(true)
        ctx.setAllowsAntialiasing(true)

        ctx.setFillColor(NSColor.black.cgColor)
        ctx.fill(bounds)

        // White squircle logo with no outer stroke.
        ctx.saveGState()
        ctx.translateBy(x: logoX, y: logoY)
        ctx.scaleBy(x: logoSize / 100.0, y: logoSize / 100.0)

        let squircle = CGMutablePath()
        squircle.move(to: CGPoint(x: 50, y: 0))
        squircle.addCurve(to: CGPoint(x: 0, y: 50), control1: CGPoint(x: 10, y: 0), control2: CGPoint(x: 0, y: 10))
        squircle.addCurve(to: CGPoint(x: 50, y: 100), control1: CGPoint(x: 0, y: 90), control2: CGPoint(x: 10, y: 100))
        squircle.addCurve(to: CGPoint(x: 100, y: 50), control1: CGPoint(x: 90, y: 100), control2: CGPoint(x: 100, y: 90))
        squircle.addCurve(to: CGPoint(x: 50, y: 0), control1: CGPoint(x: 100, y: 10), control2: CGPoint(x: 90, y: 0))
        squircle.closeSubpath()
        ctx.setFillColor(NSColor.white.cgColor)
        ctx.addPath(squircle)
        ctx.fillPath()

        ctx.translateBy(x: 50, y: 50)
        ctx.scaleBy(x: 1.3889, y: 1.3889)
        ctx.translateBy(x: -54, y: -54)
        let brandBlue = NSColor(srgbRed: 0, green: 120.0 / 255.0, blue: 1.0, alpha: 1.0).cgColor
        ctx.setFillColor(brandBlue)

        // Monitor frame with inner cutout (even-odd).
        let frame = CGMutablePath()
        frame.addRoundedRect(in: CGRect(x: 29.72, y: 31.56, width: 48.56, height: 37.54), cornerWidth: 5.85, cornerHeight: 5.85)
        frame.addRoundedRect(in: CGRect(x: 33.94, y: 35.78, width: 40.12, height: 29.10), cornerWidth: 1.90, cornerHeight: 1.90)
        ctx.addPath(frame)
        ctx.fillPath(using: .evenOdd)

        // Monitor stand base.
        let stand = CGMutablePath()
        stand.move(to: CGPoint(x: 48.56, y: 68.96))
        stand.addLine(to: CGPoint(x: 48.56, y: 69.84))
        stand.addCurve(to: CGPoint(x: 44.82, y: 72.90), control1: CGPoint(x: 48.56, y: 71.88), control2: CGPoint(x: 46.86, y: 72.90))
        stand.addLine(to: CGPoint(x: 43.87, y: 72.90))
        stand.addArc(center: CGPoint(x: 43.87, y: 74.67), radius: 1.77, startAngle: -.pi / 2, endAngle: .pi / 2, clockwise: true)
        stand.addLine(to: CGPoint(x: 64.13, y: 76.44))
        stand.addArc(center: CGPoint(x: 64.13, y: 74.67), radius: 1.77, startAngle: .pi / 2, endAngle: -.pi / 2, clockwise: true)
        stand.addLine(to: CGPoint(x: 63.18, y: 72.90))
        stand.addCurve(to: CGPoint(x: 59.44, y: 69.84), control1: CGPoint(x: 61.14, y: 72.90), control2: CGPoint(x: 59.44, y: 71.88))
        stand.addLine(to: CGPoint(x: 59.44, y: 68.96))
        stand.closeSubpath()
        ctx.addPath(stand)
        ctx.fillPath()

        // Inner "L" glyph.
        let letterL = CGMutablePath()
        letterL.move(to: CGPoint(x: 48.36, y: 43.32))
        letterL.addArc(center: CGPoint(x: 50.47, y: 43.32), radius: 2.11, startAngle: .pi, endAngle: 0, clockwise: false)
        letterL.addLine(to: CGPoint(x: 52.58, y: 54.82))
        letterL.addArc(center: CGPoint(x: 52.98, y: 54.82), radius: 0.40, startAngle: .pi, endAngle: .pi / 2, clockwise: true)
        letterL.addLine(to: CGPoint(x: 57.54, y: 55.22))
        letterL.addArc(center: CGPoint(x: 57.54, y: 57.33), radius: 2.11, startAngle: -.pi / 2, endAngle: .pi / 2, clockwise: false)
        letterL.addLine(to: CGPoint(x: 49.58, y: 59.44))
        letterL.addArc(center: CGPoint(x: 49.58, y: 58.22), radius: 1.22, startAngle: .pi / 2, endAngle: .pi, clockwise: false)
        letterL.closeSubpath()
        ctx.addPath(letterL)
        ctx.fillPath()

        ctx.restoreGState()

        // Caption below the logo: "LDQ远程接管中".
        let drawPt = CGPoint(x: (dstW - textSize.width) / 2.0, y: logoY + logoSize + gap)
        text.draw(at: drawPt, withAttributes: attrs)

        ctx.restoreGState()
    }
}

/// Manages privacy screensaver shielding windows over physical monitors during macOS Privacy Screen mode.
final class PrivacyCurtainController {
    private var curtainWindows: [NSWindow] = []
    private var curtainViews: [(view: PrivacyCurtainView, pixelSize: CGSize, displayID: String)] = []
    private var virtualDisplayID: CGDirectDisplayID = 0
    private var screenObserver: NSObjectProtocol?
    private var reloadTimer: Timer?
    private var lastSettingsStamp: String = ""
    private var currentConfig: PrivacyScreensaverConfig = .defaultBuiltin
    private var imageCache: [String: NSImage] = [:]

    func update(enabled: Bool, virtualDisplayID: CGDirectDisplayID) {
        let applyWork = { [weak self] in
            guard let self else { return }
            self.virtualDisplayID = virtualDisplayID
            if !enabled || virtualDisplayID == 0 {
                self.closeAllOnMain()
                return
            }
            self.ensureAccessoryAppInitializedOnMain()
            self.ensureObserverOnMain()
            self.reloadSettingsIfChangedOnMain(force: true)
            self.rebuildCurtainsOnMain()
            self.ensureReloadTimerOnMain()
        }
        if Thread.isMainThread {
            applyWork()
        } else {
            DispatchQueue.main.async(execute: applyWork)
        }
    }

    func close() {
        let closeWork = { [weak self] in
            self?.closeAllOnMain()
        }
        if Thread.isMainThread {
            closeWork()
        } else {
            DispatchQueue.main.sync(execute: closeWork)
        }
    }

    private func ensureAccessoryAppInitializedOnMain() {
        if NSApp != nil { return }
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        app.finishLaunching()
    }

    private func ensureObserverOnMain() {
        guard screenObserver == nil else { return }
        screenObserver = NotificationCenter.default.addObserver(
            forName: NSApplication.didChangeScreenParametersNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            guard let self, self.virtualDisplayID != 0 else { return }
            self.rebuildCurtainsOnMain()
        }
    }

    private func ensureReloadTimerOnMain() {
        guard reloadTimer == nil else { return }
        reloadTimer = Timer.scheduledTimer(withTimeInterval: 0.6, repeats: true) { [weak self] _ in
            guard let self, self.virtualDisplayID != 0 else { return }
            if self.reloadSettingsIfChangedOnMain(force: false) {
                for entry in self.curtainViews {
                    entry.view.updateContent(
                        config: self.currentConfig,
                        customImage: self.resolvedImageOnMain(forDisplayID: entry.displayID),
                        displayPixelSize: entry.pixelSize,
                        displayID: entry.displayID
                    )
                }
            }
        }
    }

    private func resolvedImageOnMain(forDisplayID displayID: String) -> NSImage? {
        let dispCfg = currentConfig.config(forDisplayID: displayID)
        guard dispCfg.selectedID != PrivacyScreensaverConfig.builtinLogoID,
              let path = dispCfg.customImagePath else {
            return nil
        }
        return imageCache[path]
    }

    @discardableResult
    private func reloadSettingsIfChangedOnMain(force: Bool) -> Bool {
        let url = PrivacyScreensaverConfig.settingsFileURL()
        var stamp = "missing"
        if let attrs = try? FileManager.default.attributesOfItem(atPath: url.path) {
            let mtime = (attrs[.modificationDate] as? Date)?.timeIntervalSince1970 ?? 0
            let size = (attrs[.size] as? NSNumber)?.int64Value ?? 0
            stamp = "\(mtime):\(size)"
        }
        if !force && stamp == lastSettingsStamp {
            return false
        }
        lastSettingsStamp = stamp
        let next = PrivacyScreensaverConfig.loadCurrent()
        var wantedPaths = Set<String>()
        if let p = next.customImagePath {
            wantedPaths.insert(p)
        }
        for dc in next.displayConfigs.values {
            if dc.selectedID != PrivacyScreensaverConfig.builtinLogoID, let p = dc.customImagePath {
                wantedPaths.insert(p)
            }
        }
        imageCache = imageCache.filter { wantedPaths.contains($0.key) }
        for path in wantedPaths where imageCache[path] == nil {
            if let img = NSImage(contentsOfFile: path) {
                imageCache[path] = img
            }
        }
        currentConfig = next
        return true
    }

    private func closeAllOnMain() {
        reloadTimer?.invalidate()
        reloadTimer = nil
        if let obs = screenObserver {
            NotificationCenter.default.removeObserver(obs)
            screenObserver = nil
        }
        for win in curtainWindows {
            win.orderOut(nil)
            win.close()
        }
        curtainWindows.removeAll()
        curtainViews.removeAll()
        virtualDisplayID = 0
        lastSettingsStamp = ""
    }

    private func rebuildCurtainsOnMain() {
        for win in curtainWindows {
            win.orderOut(nil)
            win.close()
        }
        curtainWindows.removeAll()
        curtainViews.removeAll()

        guard virtualDisplayID != 0 else { return }
        guard CGMainDisplayID() == virtualDisplayID else {
            // Never keep physical monitors blacked out if virtual display lost primary status.
            closeAllOnMain()
            return
        }
        let level = NSWindow.Level(rawValue: Int(CGShieldingWindowLevel()) + 1)
        for screen in NSScreen.screens {
            guard let num = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber else {
                continue
            }
            let sid = CGDirectDisplayID(num.uint32Value)
            if sid == 0 || sid == virtualDisplayID || CGDisplayVendorNumber(sid) == DisplayTopologyPolicy.virtualVendorID {
                continue
            }
            let scale = max(1.0, screen.backingScaleFactor)
            let pixelSize = CGSize(
                width: max(1.0, round(screen.frame.size.width * scale)),
                height: max(1.0, round(screen.frame.size.height * scale))
            )
            let dispID = String(sid)
            let view = PrivacyCurtainView(
                frame: NSRect(origin: .zero, size: screen.frame.size),
                config: currentConfig,
                customImage: resolvedImageOnMain(forDisplayID: dispID),
                displayPixelSize: pixelSize,
                displayID: dispID
            )
            let win = NSWindow(
                contentRect: screen.frame,
                styleMask: [.borderless],
                backing: .buffered,
                defer: false
            )
            win.setFrame(screen.frame, display: false)
            win.backgroundColor = .black
            win.isOpaque = true
            win.hasShadow = false
            win.level = level
            win.ignoresMouseEvents = false
            win.isReleasedWhenClosed = false
            win.contentView = view
            win.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary, .ignoresCycle]
            win.orderFrontRegardless()
            curtainWindows.append(win)
            curtainViews.append((view: view, pixelSize: pixelSize, displayID: dispID))
        }
    }
}

/// Manages CGVirtualDisplay lifecycle, topology origins, privacy curtain, and cleanup on macOS.
final class MacVirtualDisplayManager {
    private let lock = NSLock()
    private var bridge: LdqMacVirtualDisplayBridge?
    private var savedPhysicalOrigins: [LdqMacDisplayOriginEntry] = []
    private var savedPhysicalPrimaryID: CGDirectDisplayID = 0
    private struct SavedPhysicalModeOverride {
        let displayID: CGDirectDisplayID
        let vendorNumber: UInt32
        let modelNumber: UInt32
        let serialNumber: UInt32
        let isBuiltin: Bool
        let logicalWidth: Int
        let logicalHeight: Int
        let pixelWidth: Int
        let pixelHeight: Int
        let refreshRate: Double
        let nativeDisplayWidth: Int
        let nativeDisplayHeight: Int
        let nativeScalePercent: Int
        let basePixelWidth: Int
        let basePixelHeight: Int
    }
    private var savedPhysicalModes: [String: SavedPhysicalModeOverride] = [:]
    private var activeSpec: VirtualDisplaySpec?
    private var activeExtendMode = false
    private var activeExtendPlacement: ExtendPlacement = .right
    private var activePrivacyMode = false
    private var activeHeadlessFallback = false
    private final class TopologyReconfigBox {
        weak var owner: MacVirtualDisplayManager?
        init(owner: MacVirtualDisplayManager) {
            self.owner = owner
        }
    }

    private var topologyObserverBox: UnsafeMutableRawPointer?
    private var lastPrimaryReassertNs: UInt64 = 0
    private var primaryReassertCount = 0
    private var clampedWindowCooldowns: [String: TimeInterval] = [:]
    private let lockSerialBase: UInt32 = 0x4C440000

    private let curtain = PrivacyCurtainController()
    let inputGuard = LocalInputAndCursorGuard()

    var currentDisplayID: CGDirectDisplayID {
        lock.lock()
        defer { lock.unlock() }
        return bridge?.displayID ?? 0
    }

    var isPrivacyActive: Bool {
        lock.lock()
        defer { lock.unlock() }
        return activePrivacyMode
    }

    static func backupFileURL() -> URL {
        let fm = FileManager.default
        if let appSupport = fm.urls(for: .applicationSupportDirectory, in: .userDomainMask).first {
            let dir = appSupport.appendingPathComponent("ldq-remote", isDirectory: true)
            return dir.appendingPathComponent("display_topology_backup.json", isDirectory: false)
        }
        return URL(fileURLWithPath: NSTemporaryDirectory(), isDirectory: true)
            .appendingPathComponent("ldq-remote-display-topology-backup.json", isDirectory: false)
    }

    private static let backupLock = NSLock()

    static func activePhysicalDisplayIDs(excluding excludedID: CGDirectDisplayID = 0) -> [CGDirectDisplayID] {
        var count: UInt32 = 0
        CGGetActiveDisplayList(0, nil, &count)
        guard count > 0 else { return [] }
        var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
        CGGetActiveDisplayList(count, &ids, &count)
        return ids.prefix(Int(count)).filter {
            $0 != 0 && $0 != excludedID && CGDisplayVendorNumber($0) != DisplayTopologyPolicy.virtualVendorID
        }
    }

    static func onlinePhysicalDisplays() -> [LivePhysicalDisplayInfo] {
        var count: UInt32 = 0
        CGGetOnlineDisplayList(0, nil, &count)
        guard count > 0 else { return [] }
        var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
        CGGetOnlineDisplayList(count, &ids, &count)
        return ids.prefix(Int(count)).compactMap { did in
            guard did != 0, CGDisplayVendorNumber(did) != DisplayTopologyPolicy.virtualVendorID else {
                return nil
            }
            return LivePhysicalDisplayInfo(
                displayID: did,
                vendorNumber: CGDisplayVendorNumber(did),
                modelNumber: CGDisplayModelNumber(did),
                serialNumber: CGDisplaySerialNumber(did),
                isBuiltin: CGDisplayIsBuiltin(did) != 0
            )
        }
    }

    private static func persistTopologyBackup(_ snapshots: [DisplayOriginSnapshot]) {
        guard !snapshots.isEmpty else { return }
        backupLock.lock()
        defer { backupLock.unlock() }
        let url = backupFileURL()
        do {
            try FileManager.default.createDirectory(
                at: url.deletingLastPathComponent(),
                withIntermediateDirectories: true
            )
            let record = DisplayTopologyBackupRecord(
                pid: getpid(),
                createdUnixMs: Int64(Date().timeIntervalSince1970 * 1000.0),
                entries: snapshots
            )
            let data = try record.encodePrettyJSON()
            try data.write(to: url, options: [.atomic])
        } catch {
            fputs("[vdd] ⚠️ failed writing display topology backup: \(error.localizedDescription)\n", stderr)
            fflush(stderr)
        }
    }

    private static func removeTopologyBackup() {
        backupLock.lock()
        defer { backupLock.unlock() }
        try? FileManager.default.removeItem(at: backupFileURL())
    }

    static func physicalModeBackupFileURL() -> URL {
        let fm = FileManager.default
        if let appSupport = fm.urls(for: .applicationSupportDirectory, in: .userDomainMask).first {
            let dir = appSupport.appendingPathComponent("ldq-remote", isDirectory: true)
            return dir.appendingPathComponent("physical_mode_backup.json", isDirectory: false)
        }
        return URL(fileURLWithPath: NSTemporaryDirectory(), isDirectory: true)
            .appendingPathComponent("ldq-remote-physical-mode-backup.json", isDirectory: false)
    }

    private static func persistPhysicalModeBackups(_ backups: [PhysicalDisplayModeBackup]) {
        backupLock.lock()
        defer { backupLock.unlock() }
        let url = physicalModeBackupFileURL()
        if backups.isEmpty {
            try? FileManager.default.removeItem(at: url)
            return
        }
        do {
            try FileManager.default.createDirectory(
                at: url.deletingLastPathComponent(),
                withIntermediateDirectories: true
            )
            let enc = JSONEncoder()
            enc.outputFormatting = [.prettyPrinted, .sortedKeys]
            let data = try enc.encode(backups)
            try data.write(to: url, options: [.atomic])
        } catch {
            fputs("[vdd] ⚠️ failed writing physical mode backup: \(error.localizedDescription)\n", stderr)
            fflush(stderr)
        }
    }

    @discardableResult
    static func restorePhysicalModeBackupsIfPresent() -> Bool {
        backupLock.lock()
        let url = physicalModeBackupFileURL()
        let rawData = try? Data(contentsOf: url)
        try? FileManager.default.removeItem(at: url)
        backupLock.unlock()

        guard let data = rawData,
              let backups = try? JSONDecoder().decode([PhysicalDisplayModeBackup].self, from: data),
              !backups.isEmpty
        else {
            return false
        }
        let live = onlinePhysicalDisplays()
        var restoredAny = false
        for bk in backups {
            let targetID: CGDirectDisplayID
            if let exact = live.first(where: {
                $0.displayID == bk.displayID
                    && $0.vendorNumber == bk.vendorNumber
                    && $0.modelNumber == bk.modelNumber
                    && $0.serialNumber == bk.serialNumber
                    && $0.isBuiltin == bk.isBuiltin
            }) {
                targetID = exact.displayID
            } else if let hw = live.first(where: {
                $0.vendorNumber == bk.vendorNumber
                    && $0.modelNumber == bk.modelNumber
                    && $0.serialNumber == bk.serialNumber
                    && $0.isBuiltin == bk.isBuiltin
            }) {
                targetID = hw.displayID
            } else if live.contains(where: { $0.displayID == bk.displayID }) {
                targetID = bk.displayID
            } else {
                continue
            }
            let preferHi = bk.pixelWidth > bk.logicalWidth && bk.pixelHeight > bk.logicalHeight
            if LdqMacVirtualDisplayBridge.applyMode(
                onDisplay: targetID,
                logicalWidth: UInt(max(320, bk.logicalWidth)),
                logicalHeight: UInt(max(240, bk.logicalHeight)),
                pixelWidth: UInt(max(320, bk.pixelWidth)),
                pixelHeight: UInt(max(240, bk.pixelHeight)),
                preferHiDPI: preferHi,
                refreshRate: bk.refreshRate
            ) {
                restoredAny = true
                fputs("[vdd] recovered physical display mode from backup: displayID=\(targetID) \(bk.logicalWidth)x\(bk.logicalHeight) (px \(bk.pixelWidth)x\(bk.pixelHeight))\n", stdout)
            }
        }
        fflush(stdout)
        return restoredAny
    }

    @discardableResult
    static func restoreBackupIfPresent() -> Bool {
        var restored = false
        backupLock.lock()
        let url = backupFileURL()
        let data = try? Data(contentsOf: url)
        if data != nil {
            try? FileManager.default.removeItem(at: url)
        }
        backupLock.unlock()

        if let data, let record = try? DisplayTopologyBackupRecord.decodeJSON(data) {
            let live = onlinePhysicalDisplays()
            let targets = DisplayTopologyPolicy.matchRestoreTargets(saved: record.entries, live: live)
            if !targets.isEmpty {
                let entries = targets.map {
                    LdqMacDisplayOriginEntry(displayID: $0.displayID, x: $0.x, y: $0.y)
                }
                restored = LdqMacVirtualDisplayBridge.applyDisplayOrigins(entries)
                fputs("[vdd] recovered display topology from backup: targets=\(targets.count) applied=\(restored)\n", stdout)
                fflush(stdout)
            }
        }
        if restorePhysicalModeBackupsIfPresent() {
            restored = true
        }
        return restored
    }

    func activateOrReconfigure(
        requestedW: Int,
        requestedH: Int,
        fps: Int,
        scalePercent: Int,
        extendDisplay: Bool,
        extendPlacement: ExtendPlacement,
        privacyScreen: Bool,
        headlessFallback: Bool,
        blockHostInput: Bool
    ) -> (displayID: CGDirectDisplayID, spec: VirtualDisplaySpec, boundsPts: CGRect)? {
        guard LdqMacVirtualDisplayBridge.isRuntimeAvailable() else {
            fputs("[vdd] ❌ CGVirtualDisplay runtime unavailable on this macOS system\n", stderr)
            fflush(stderr)
            return nil
        }

        let spec = VirtualDisplayMath.resolveVirtualDisplaySpec(
            requestedW: requestedW,
            requestedH: requestedH,
            fps: fps,
            scalePercent: scalePercent,
            extendDisplay: extendDisplay
        )

        lock.lock()
        let existing = bridge
        let wasExtend = activeExtendMode
        lock.unlock()

        let newlyCreated = !(existing?.isActive ?? false)
        let activeBridge: LdqMacVirtualDisplayBridge
        if let existing, existing.isActive {
            activeBridge = existing
        } else {
            // Snapshot physical monitor origins (both in-memory and atomically on disk for SIGKILL recovery)
            // before touching display topology.
            let physIDs = Self.activePhysicalDisplayIDs()
            let primaryPhys = CGMainDisplayID()
            var origins: [LdqMacDisplayOriginEntry] = []
            var backupSnaps: [DisplayOriginSnapshot] = []
            for pid in physIDs {
                let b = CGDisplayBounds(pid)
                let ox = Int32(b.origin.x.rounded())
                let oy = Int32(b.origin.y.rounded())
                origins.append(LdqMacDisplayOriginEntry(
                    displayID: pid,
                    x: ox,
                    y: oy
                ))
                backupSnaps.append(DisplayOriginSnapshot(
                    displayID: pid,
                    vendorNumber: CGDisplayVendorNumber(pid),
                    modelNumber: CGDisplayModelNumber(pid),
                    serialNumber: CGDisplaySerialNumber(pid),
                    isBuiltin: CGDisplayIsBuiltin(pid) != 0,
                    x: ox,
                    y: oy,
                    isMain: pid == primaryPhys
                ))
            }
            Self.persistTopologyBackup(backupSnaps)

            let deterministicSerial: UInt32 = lockSerialBase + (extendDisplay ? 2 : 1)
            let title = extendDisplay ? "LDQ 无线副屏" : "LDQ 虚拟显示器"
            guard let created = LdqMacVirtualDisplayBridge(
                name: title,
                vendorID: 0x4C44,
                productID: extendDisplay ? 0x0002 : 0x0001,
                serialNum: deterministicSerial,
                maxPixelWidth: 7680,
                maxPixelHeight: 4320,
                terminationHandler: {
                    fputs("[vdd] ⚠️ CGVirtualDisplay terminated by WindowServer\n", stderr)
                    fflush(stderr)
                }
            ) else {
                fputs("[vdd] ❌ failed to create CGVirtualDisplay\n", stderr)
                fflush(stderr)
                return nil
            }

            lock.lock()
            savedPhysicalOrigins = origins
            savedPhysicalPrimaryID = primaryPhys
            bridge = created
            lock.unlock()
            activeBridge = created
        }

        var snapshot: LdqMacVDDModeSnapshot?
        let modeOK = activeBridge.applyLogicalWidth(
            UInt32(spec.logicalWidth),
            logicalHeight: UInt32(spec.logicalHeight),
            refreshRate: Double(spec.fps),
            hiDPI: spec.hiDPI,
            outSnapshot: &snapshot
        )
        let did = activeBridge.displayID
        guard modeOK, did != 0 else {
            fputs("[vdd] ❌ failed to configure virtual display mode \(spec.logicalWidth)x\(spec.logicalHeight) hiDPI=\(spec.hiDPI)\n", stderr)
            fflush(stderr)
            return nil
        }

        let physIDs = Self.activePhysicalDisplayIDs(excluding: did)
        var originEntries: [LdqMacDisplayOriginEntry] = []
        if extendDisplay, !physIDs.isEmpty {
            lock.lock()
            let savedPrimary = savedPhysicalPrimaryID
            lock.unlock()
            let anchorID = (savedPrimary != 0 && physIDs.contains(savedPrimary)) ? savedPrimary : physIDs[0]
            let anchorBounds = CGDisplayBounds(anchorID)
            let vPos = VirtualDisplayMath.computeExtendOrigin(
                anchorOriginX: 0,
                anchorOriginY: 0,
                anchorWidthPts: Int(anchorBounds.size.width.rounded()),
                anchorHeightPts: Int(anchorBounds.size.height.rounded()),
                virtualWidthPts: spec.logicalWidth,
                virtualHeightPts: spec.logicalHeight,
                placement: extendPlacement
            )
            originEntries.append(LdqMacDisplayOriginEntry(displayID: anchorID, x: 0, y: 0))
            var nextPhysX = Int32(max(1.0, anchorBounds.size.width.rounded()))
            for pid in physIDs where pid != anchorID {
                let pb = CGDisplayBounds(pid)
                originEntries.append(LdqMacDisplayOriginEntry(displayID: pid, x: nextPhysX, y: 0))
                nextPhysX &+= Int32(max(1.0, pb.size.width.rounded()))
            }
            originEntries.append(LdqMacDisplayOriginEntry(displayID: did, x: Int32(vPos.x), y: Int32(vPos.y)))
        } else if !physIDs.isEmpty {
            // Remote control virtual display: promote virtual display to Primary (0,0) and move
            // physical monitors to its right so Menu Bar, Dock, and new windows land cleanly inside.
            originEntries = Self.primaryVirtualOriginEntries(
                virtualDisplayID: did,
                logicalWidth: spec.logicalWidth,
                physicalIDs: physIDs
            )
        } else {
            originEntries.append(LdqMacDisplayOriginEntry(displayID: did, x: 0, y: 0))
        }
        if !originEntries.isEmpty {
            _ = LdqMacVirtualDisplayBridge.applyDisplayOrigins(originEntries)
            if !extendDisplay && !physIDs.isEmpty && !Self.isDisplayPrimaryOrigin(did) {
                Thread.sleep(forTimeInterval: 0.06)
                _ = LdqMacVirtualDisplayBridge.applyDisplayOrigins(originEntries)
            }
        }

        let finalBounds = CGDisplayBounds(did)
        let privacyGate = Self.canEngagePrivacyCurtain(
            requestedPrivacy: privacyScreen,
            extendDisplay: extendDisplay,
            virtualDisplayID: did,
            physicalIDs: physIDs
        )
        let effPrivacy = privacyGate.allowed
        if let denyReason = privacyGate.denyReason {
            fputs("[vdd] ⚠️ 隐私屏暂不遮黑物理屏 (\(denyReason))，请确认辅助功能权限已授予 LDQ远程 且虚拟屏为主显示器\n", stdout)
            fflush(stdout)
        }

        lock.lock()
        activeSpec = spec
        activeExtendMode = extendDisplay
        activeExtendPlacement = extendPlacement
        activePrivacyMode = effPrivacy
        activeHeadlessFallback = headlessFallback
        primaryReassertCount = 0
        lock.unlock()

        if !extendDisplay && !physIDs.isEmpty {
            ensureTopologyObserverRegistered()
        } else {
            removeTopologyObserver()
        }

        curtain.update(enabled: effPrivacy, virtualDisplayID: did)
        if !extendDisplay && !physIDs.isEmpty {
            clampOpenWindowsToVirtualBounds(virtualBounds: finalBounds)
            if effPrivacy || newlyCreated || wasExtend {
                CGWarpMouseCursorPosition(CGPoint(x: finalBounds.midX, y: finalBounds.midY))
            }
        } else if effPrivacy {
            clampOpenWindowsToVirtualBounds(virtualBounds: finalBounds)
            CGWarpMouseCursorPosition(CGPoint(x: finalBounds.midX, y: finalBounds.midY))
        }

        inputGuard.configure(
            blockLocalInput: blockHostInput && !extendDisplay,
            confineToVirtualBoundsPts: effPrivacy ? finalBounds : nil,
            onEmergencyPanic: { [weak self] in
                fputs("[vdd] ⚠️ Ctrl+Option+Cmd+Esc triggered: releasing local input block & privacy curtain\n", stdout)
                fflush(stdout)
                self?.curtain.update(enabled: false, virtualDisplayID: 0)
            }
        )

        fputs("[vdd] ✅ active id=\(did) stream=\(spec.streamWidth)x\(spec.streamHeight) logical=\(spec.logicalWidth)x\(spec.logicalHeight) hiDPI=\(spec.hiDPI) @\(spec.fps)Hz extend=\(extendDisplay) privacy=\(effPrivacy) headless=\(headlessFallback) main=\(CGMainDisplayID()) bounds=\(finalBounds)\n", stdout)
        fflush(stdout)
        return (did, spec, finalBounds)
    }

    func updateInputAndPrivacyGuards(blockHostInput: Bool, extendDisplay: Bool, privacyScreen: Bool) {
        lock.lock()
        let did = bridge?.displayID ?? 0
        let wasPrivacy = activePrivacyMode
        let physIDs = Self.activePhysicalDisplayIDs(excluding: did)
        let privacyGate = Self.canEngagePrivacyCurtain(
            requestedPrivacy: privacyScreen,
            extendDisplay: extendDisplay,
            virtualDisplayID: did,
            physicalIDs: physIDs
        )
        let effPrivacy = privacyGate.allowed
        activePrivacyMode = effPrivacy
        lock.unlock()

        if let denyReason = privacyGate.denyReason {
            fputs("[vdd] ⚠️ 隐私屏暂不遮黑物理屏 (\(denyReason))，请确认辅助功能权限已授予 LDQ远程 且虚拟屏为主显示器\n", stdout)
            fflush(stdout)
        }

        let bounds = did != 0 ? CGDisplayBounds(did) : .zero
        if wasPrivacy != effPrivacy {
            fputs("[vdd] privacy curtain \(effPrivacy ? "enabled" : "disabled") (virtualID=\(did) bounds=\(bounds))\n", stdout)
            fflush(stdout)
        }
        if !wasPrivacy && effPrivacy && did != 0 {
            clampOpenWindowsToVirtualBounds(virtualBounds: bounds)
            CGWarpMouseCursorPosition(CGPoint(x: bounds.midX, y: bounds.midY))
        }
        curtain.update(enabled: effPrivacy, virtualDisplayID: did)
        inputGuard.configure(
            blockLocalInput: blockHostInput && !extendDisplay,
            confineToVirtualBoundsPts: effPrivacy ? bounds : nil,
            onEmergencyPanic: { [weak self] in
                self?.curtain.update(enabled: false, virtualDisplayID: 0)
            }
        )
    }

    private static func isDisplayPrimaryOrigin(_ did: CGDirectDisplayID) -> Bool {
        guard did != 0, CGMainDisplayID() == did else { return false }
        let b = CGDisplayBounds(did)
        return abs(b.origin.x) <= 1.0 && abs(b.origin.y) <= 1.0
    }

    private static func primaryVirtualOriginEntries(
        virtualDisplayID did: CGDirectDisplayID,
        logicalWidth: Int,
        physicalIDs: [CGDirectDisplayID]
    ) -> [LdqMacDisplayOriginEntry] {
        var entries: [LdqMacDisplayOriginEntry] = [
            LdqMacDisplayOriginEntry(displayID: did, x: 0, y: 0),
        ]
        var nextX = Int32(logicalWidth)
        for pid in physicalIDs {
            let pb = CGDisplayBounds(pid)
            entries.append(LdqMacDisplayOriginEntry(displayID: pid, x: nextX, y: 0))
            nextX &+= Int32(max(1.0, pb.size.width.rounded()))
        }
        return entries
    }

    private static func canEngagePrivacyCurtain(
        requestedPrivacy: Bool,
        extendDisplay: Bool,
        virtualDisplayID did: CGDirectDisplayID,
        physicalIDs: [CGDirectDisplayID]
    ) -> (allowed: Bool, denyReason: String?) {
        guard requestedPrivacy && !extendDisplay && did != 0 && !physicalIDs.isEmpty else {
            return (false, nil)
        }
        guard isDisplayPrimaryOrigin(did) else {
            return (false, "virtual_display_not_primary(main=\(CGMainDisplayID()) bounds=\(CGDisplayBounds(did)))")
        }
        guard AXIsProcessTrusted() else {
            return (false, "accessibility_ungranted")
        }
        return (true, nil)
    }

    private static let displayReconfigCallback: CGDisplayReconfigurationCallBack = { _, flags, userInfo in
        guard !flags.contains(.beginConfigurationFlag), let userInfo else { return }
        let box = Unmanaged<TopologyReconfigBox>.fromOpaque(userInfo).takeUnretainedValue()
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.12) { [weak owner = box.owner] in
            owner?.reassertPrimaryTopologyIfDrifted()
        }
    }

    private func ensureTopologyObserverRegistered() {
        let reg = { [weak self] in
            guard let self, self.topologyObserverBox == nil else { return }
            let ptr = Unmanaged.passRetained(TopologyReconfigBox(owner: self)).toOpaque()
            if CGDisplayRegisterReconfigurationCallback(Self.displayReconfigCallback, ptr) == .success {
                self.topologyObserverBox = ptr
            } else {
                Unmanaged<TopologyReconfigBox>.fromOpaque(ptr).release()
            }
        }
        if Thread.isMainThread {
            reg()
        } else {
            DispatchQueue.main.async(execute: reg)
        }
    }

    private func removeTopologyObserver() {
        let unreg = { [weak self] in
            guard let self, let ptr = self.topologyObserverBox else { return }
            self.topologyObserverBox = nil
            CGDisplayRemoveReconfigurationCallback(Self.displayReconfigCallback, ptr)
            Unmanaged<TopologyReconfigBox>.fromOpaque(ptr).release()
        }
        if Thread.isMainThread {
            unreg()
        } else {
            DispatchQueue.main.sync(execute: unreg)
        }
    }

    deinit {
        if let ptr = topologyObserverBox {
            topologyObserverBox = nil
            CGDisplayRemoveReconfigurationCallback(Self.displayReconfigCallback, ptr)
            Unmanaged<TopologyReconfigBox>.fromOpaque(ptr).release()
        }
    }

    private func reassertPrimaryTopologyIfDrifted() {
        lock.lock()
        guard let b = bridge, b.isActive, !activeExtendMode, let spec = activeSpec else {
            lock.unlock()
            return
        }
        let did = b.displayID
        let physIDs = Self.activePhysicalDisplayIDs(excluding: did)
        guard did != 0, !physIDs.isEmpty else {
            lock.unlock()
            return
        }
        if Self.isDisplayPrimaryOrigin(did) {
            let wantCurtain = activePrivacyMode
            lock.unlock()
            if wantCurtain {
                curtain.update(enabled: true, virtualDisplayID: did)
            }
            return
        }
        let nowNs = DispatchTime.now().uptimeNanoseconds
        if nowNs &- lastPrimaryReassertNs < 500_000_000 || primaryReassertCount >= 5 {
            lock.unlock()
            return
        }
        lastPrimaryReassertNs = nowNs
        primaryReassertCount += 1
        let privacyDesired = activePrivacyMode
        lock.unlock()

        let entries = Self.primaryVirtualOriginEntries(
            virtualDisplayID: did,
            logicalWidth: spec.logicalWidth,
            physicalIDs: physIDs
        )
        let applied = LdqMacVirtualDisplayBridge.applyDisplayOrigins(entries)
        fputs("[vdd] ⚠️ detected virtual display shifted from primary (0,0); re-applied primary arrangement (applied=\(applied) main=\(CGMainDisplayID()))\n", stdout)
        fflush(stdout)

        let bounds = CGDisplayBounds(did)
        clampOpenWindowsToVirtualBounds(virtualBounds: bounds)
        if privacyDesired && Self.canEngagePrivacyCurtain(
            requestedPrivacy: true,
            extendDisplay: false,
            virtualDisplayID: did,
            physicalIDs: physIDs
        ).allowed {
            curtain.update(enabled: true, virtualDisplayID: did)
        }
    }

    func deactivate() {
        restoreAllPhysicalModeOverrides()
        deactivateVirtualDisplayOnly()
    }

    func deactivateVirtualDisplayOnly() {
        removeTopologyObserver()
        curtain.close()
        lock.lock()
        clampedWindowCooldowns.removeAll()
        lock.unlock()
        inputGuard.stop()

        lock.lock()
        let b = bridge
        let origins = savedPhysicalOrigins
        let wasPrivacy = activePrivacyMode
        bridge = nil
        savedPhysicalOrigins = []
        savedPhysicalPrimaryID = 0
        activeSpec = nil
        activeExtendMode = false
        activePrivacyMode = false
        activeHeadlessFallback = false
        lock.unlock()

        if let b {
            b.invalidate()
            if !origins.isEmpty {
                _ = LdqMacVirtualDisplayBridge.applyDisplayOrigins(origins)
            }
            Self.removeTopologyBackup()
            if wasPrivacy {
                let mainB = CGDisplayBounds(CGMainDisplayID())
                CGWarpMouseCursorPosition(CGPoint(x: mainB.midX, y: mainB.midY))
            }
            fputs("[vdd] deactivated macOS virtual display cleanly\n", stdout)
            fflush(stdout)
        } else {
            Self.removeTopologyBackup()
        }
    }

    /// Periodically pulls stray windows back onto the virtual display while privacy mode is active.
    func clampOpenWindowsIfPrivacy() {
        lock.lock()
        let isPrivacy = activePrivacyMode
        let did = bridge?.displayID ?? 0
        lock.unlock()
        guard isPrivacy, did != 0, CGMainDisplayID() == did else { return }
        let bounds = CGDisplayBounds(did)
        clampOpenWindowsToVirtualBounds(virtualBounds: bounds)
    }

    /// Best-effort moves normal user windows onto the primary virtual display when privacy mode
    /// shields physical displays so existing or newly opened windows remain accessible remotely.
    private func clampOpenWindowsToVirtualBounds(virtualBounds: CGRect) {
        guard !SessionState.current().isLockedOrPreLogin else { return }
        guard AXIsProcessTrusted() else { return }
        let now = ProcessInfo.processInfo.systemUptime
        lock.lock()
        clampedWindowCooldowns = clampedWindowCooldowns.filter { now - $0.value < 60.0 }
        lock.unlock()
        let myPID = getpid()
        let bKey = "\(Int(virtualBounds.minX)),\(Int(virtualBounds.minY)),\(Int(virtualBounds.width)),\(Int(virtualBounds.height))"
        for app in NSWorkspace.shared.runningApplications {
            if app.processIdentifier == myPID || app.isTerminated {
                continue
            }
            if app.activationPolicy != .regular && app.activationPolicy != .accessory {
                continue
            }
            let appEl = AXUIElementCreateApplication(app.processIdentifier)
            // Guard against hung apps blocking the session loop.
            AXUIElementSetMessagingTimeout(appEl, 0.08)
            var val: CFTypeRef?
            guard AXUIElementCopyAttributeValue(appEl, kAXWindowsAttribute as CFString, &val) == .success,
                  let windows = val as? [AXUIElement]
            else {
                continue
            }
            for win in windows {
                AXUIElementSetMessagingTimeout(win, 0.08)
                var roleVal: CFTypeRef?
                if AXUIElementCopyAttributeValue(win, kAXRoleAttribute as CFString, &roleVal) == .success,
                   let role = roleVal as? String,
                   role != (kAXWindowRole as String) {
                    continue
                }
                var minVal: CFTypeRef?
                if AXUIElementCopyAttributeValue(win, kAXMinimizedAttribute as CFString, &minVal) == .success,
                   let isMin = minVal as? Bool,
                   isMin {
                    continue
                }
                var fsVal: CFTypeRef?
                if AXUIElementCopyAttributeValue(win, "AXFullScreen" as CFString, &fsVal) == .success,
                   let isFS = fsVal as? Bool,
                   isFS {
                    continue
                }
                // For background/menu-bar accessory apps, only pull standard titled windows so
                // floating status popovers / IME panels are left undisturbed.
                if app.activationPolicy == .accessory {
                    var subroleVal: CFTypeRef?
                    guard AXUIElementCopyAttributeValue(win, kAXSubroleAttribute as CFString, &subroleVal) == .success,
                          let subrole = subroleVal as? String,
                          subrole == (kAXStandardWindowSubrole as String)
                    else {
                        continue
                    }
                }
                var posVal: CFTypeRef?
                var sizeVal: CFTypeRef?
                guard AXUIElementCopyAttributeValue(win, kAXPositionAttribute as CFString, &posVal) == .success,
                      AXUIElementCopyAttributeValue(win, kAXSizeAttribute as CFString, &sizeVal) == .success,
                      let posAX = posVal, let sizeAX = sizeVal
                else {
                    continue
                }
                var pt = CGPoint.zero
                var sz = CGSize.zero
                AXValueGetValue(posAX as! AXValue, .cgPoint, &pt)
                AXValueGetValue(sizeAX as! AXValue, .cgSize, &sz)
                guard let adj = VirtualDisplayMath.clampWindowRectToBounds(
                    winX: Double(pt.x),
                    winY: Double(pt.y),
                    winW: Double(sz.width),
                    winH: Double(sz.height),
                    boundsMinX: Double(virtualBounds.minX),
                    boundsMinY: Double(virtualBounds.minY),
                    boundsW: Double(virtualBounds.width),
                    boundsH: Double(virtualBounds.height)
                ) else {
                    continue
                }
                let cooldownKey = "\(app.processIdentifier)|\(Int(pt.x)),\(Int(pt.y)),\(Int(sz.width)),\(Int(sz.height))|\(bKey)"
                lock.lock()
                if let lastAt = clampedWindowCooldowns[cooldownKey], now - lastAt < 15.0 {
                    lock.unlock()
                    continue
                }
                lock.unlock()
                // Shrink first when relocating from a larger physical monitor onto a smaller virtual
                // display, then move, and re-apply size if macOS clamped it while still on the old screen.
                if adj.needsResize {
                    var newSz = CGSize(width: adj.width, height: adj.height)
                    if let sRef = AXValueCreate(.cgSize, &newSz) {
                        AXUIElementSetAttributeValue(win, kAXSizeAttribute as CFString, sRef)
                    }
                }
                if adj.needsMove {
                    var newPt = CGPoint(x: adj.x, y: adj.y)
                    if let pRef = AXValueCreate(.cgPoint, &newPt) {
                        AXUIElementSetAttributeValue(win, kAXPositionAttribute as CFString, pRef)
                    }
                }
                if adj.needsResize && adj.needsMove {
                    var newSz = CGSize(width: adj.width, height: adj.height)
                    if let sRef = AXValueCreate(.cgSize, &newSz) {
                        AXUIElementSetAttributeValue(win, kAXSizeAttribute as CFString, sRef)
                    }
                }
                var afterPt = pt
                var afterSz = sz
                var postPosVal: CFTypeRef?
                var postSizeVal: CFTypeRef?
                if AXUIElementCopyAttributeValue(win, kAXPositionAttribute as CFString, &postPosVal) == .success,
                   let pAX = postPosVal {
                    AXValueGetValue(pAX as! AXValue, .cgPoint, &afterPt)
                }
                if AXUIElementCopyAttributeValue(win, kAXSizeAttribute as CFString, &postSizeVal) == .success,
                   let sAX = postSizeVal {
                    AXValueGetValue(sAX as! AXValue, .cgSize, &afterSz)
                }
                let changed = abs(afterPt.x - pt.x) >= 1.0 || abs(afterPt.y - pt.y) >= 1.0
                    || abs(afterSz.width - sz.width) >= 1.0 || abs(afterSz.height - sz.height) >= 1.0
                lock.lock()
                clampedWindowCooldowns[cooldownKey] = now
                lock.unlock()
                if changed {
                    fputs("[vdd] clamped off-screen window pid=\(app.processIdentifier) (\(Int(pt.x)),\(Int(pt.y)) \(Int(sz.width))x\(Int(sz.height))) -> (\(Int(afterPt.x)),\(Int(afterPt.y)) \(Int(afterSz.width))x\(Int(afterSz.height)))\n", stdout)
                    fflush(stdout)
                }
            }
        }
    }

    // MARK: - Multi-display enumeration & physical display mode override/restore

    static func stableDisplayID(for did: CGDirectDisplayID) -> String {
        if did == 0 { return "" }
        if CGDisplayVendorNumber(did) == DisplayTopologyPolicy.virtualVendorID {
            return "vdd"
        }
        if let uuidStr = LdqMacVirtualDisplayBridge.uuidString(for: did)?
            .trimmingCharacters(in: .whitespacesAndNewlines),
           !uuidStr.isEmpty {
            return "mac:\(uuidStr)"
        }
        let v = CGDisplayVendorNumber(did)
        let m = CGDisplayModelNumber(did)
        let s = CGDisplaySerialNumber(did)
        let bi = CGDisplayIsBuiltin(did) != 0 ? 1 : 0
        return "mac:\(v)-\(m)-\(s)-\(bi)"
    }

    private static func localizedScreenNamesByID() -> [CGDirectDisplayID: String] {
        let collect: () -> [CGDirectDisplayID: String] = {
            var map: [CGDirectDisplayID: String] = [:]
            for screen in NSScreen.screens {
                if let num = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber {
                    let did = CGDirectDisplayID(num.uint32Value)
                    let nm = screen.localizedName.trimmingCharacters(in: .whitespacesAndNewlines)
                    if did != 0 && !nm.isEmpty {
                        map[did] = nm
                    }
                }
            }
            return map
        }
        if Thread.isMainThread {
            return collect()
        }
        return DispatchQueue.main.sync(execute: collect)
    }

    private static func allActiveDisplayIDs() -> [CGDirectDisplayID] {
        var count: UInt32 = 0
        CGGetActiveDisplayList(0, nil, &count)
        guard count > 0 else { return [] }
        var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
        CGGetActiveDisplayList(count, &ids, &count)
        return ids.prefix(Int(count)).filter { $0 != 0 }
    }

    private static func inferBasePixelDimensions(modes: [LdqMacDisplayModeEntry], fallback: LdqMacDisplayModeEntry) -> (w: Int, h: Int) {
        // Native panel resolution is best approximated by the largest 1x desktop mode,
        // or falling back to the largest pixel dimensions across modes when only HiDPI modes exist.
        var best1xArea: Int64 = 0
        var best1xW = 0
        var best1xH = 0
        var bestHiArea: Int64 = 0
        var bestHiW = 0
        var bestHiH = 0
        for m in modes {
            let lw = Int(m.logicalWidth)
            let lh = Int(m.logicalHeight)
            let pw = Int(m.pixelWidth)
            let ph = Int(m.pixelHeight)
            if !m.isHiDPI {
                let area = Int64(lw) * Int64(lh)
                if area > best1xArea {
                    best1xArea = area
                    best1xW = lw
                    best1xH = lh
                }
            } else {
                let area = Int64(pw) * Int64(ph)
                if area > bestHiArea {
                    bestHiArea = area
                    bestHiW = pw
                    bestHiH = ph
                }
            }
        }
        if best1xArea > 0 {
            return (best1xW, best1xH)
        }
        if bestHiArea > 0 {
            return (bestHiW, bestHiH)
        }
        return (max(320, Int(fallback.pixelWidth)), max(240, Int(fallback.pixelHeight)))
    }

    private static func nearestScalePercent(baseW: Int, logicalW: Int, isHiDPI: Bool) -> Int {
        guard isHiDPI, baseW > 0, logicalW > 0 else { return 100 }
        let raw = (Double(baseW) / Double(logicalW)) * 100.0
        let presets = [100, 125, 150, 175, 200, 225, 250, 300]
        var best = 100
        var bestDiff = 1e9
        for p in presets {
            let d = abs(Double(p) - raw)
            if d < bestDiff {
                bestDiff = d
                best = p
            }
        }
        return best
    }

    private static func buildSupportedModeOptions(
        modes: [LdqMacDisplayModeEntry],
        currentW: Int,
        currentH: Int,
        nativeW: Int,
        nativeH: Int
    ) -> [DisplayModeOptionPayload] {
        var uniq = Set<String>()
        var all: [(w: Int, h: Int)] = []
        func add(_ w: Int, _ h: Int) {
            guard (w >= 640 && h >= 480 && w <= 7680 && h <= 4320) ||
                  (h > w && w >= 480 && h >= 640 && w <= 4320 && h <= 7680) else {
                return
            }
            let key = "\(w)x\(h)"
            if uniq.insert(key).inserted {
                all.append((w, h))
            }
        }
        add(nativeW, nativeH)
        add(currentW, currentH)
        for m in modes {
            // Expose logical desktop dimensions (and native 1x resolutions) so users see standard macOS resolutions.
            add(Int(m.logicalWidth), Int(m.logicalHeight))
            if !m.isHiDPI {
                add(Int(m.pixelWidth), Int(m.pixelHeight))
            }
        }
        all.sort { a, b in
            let aa = Int64(a.w) * Int64(a.h)
            let ba = Int64(b.w) * Int64(b.h)
            if aa != ba { return aa > ba }
            return a.w > b.w
        }
        let maxModes = 16
        if all.count <= maxModes {
            return all.map { DisplayModeOptionPayload(w: $0.w, h: $0.h) }
        }
        let natAspect = nativeH > 0 ? (Double(nativeW) / Double(nativeH)) : (16.0 / 9.0)
        var picked: [(w: Int, h: Int)] = []
        var pickedKeys = Set<String>()
        func pick(_ w: Int, _ h: Int) {
            guard picked.count < maxModes else { return }
            let k = "\(w)x\(h)"
            if pickedKeys.insert(k).inserted {
                picked.append((w, h))
            }
        }
        if nativeW > 0 && nativeH > 0 { pick(nativeW, nativeH) }
        if currentW > 0 && currentH > 0 { pick(currentW, currentH) }
        for item in all where picked.count < maxModes {
            let asp = Double(item.w) / Double(max(1, item.h))
            if abs(asp - natAspect) <= 0.12 {
                pick(item.w, item.h)
            }
        }
        for item in all where picked.count < maxModes {
            pick(item.w, item.h)
        }
        picked.sort { a, b in
            let aa = Int64(a.w) * Int64(a.h)
            let ba = Int64(b.w) * Int64(b.h)
            if aa != ba { return aa > ba }
            return a.w > b.w
        }
        return picked.map { DisplayModeOptionPayload(w: $0.w, h: $0.h) }
    }

    func resolveDisplayID(forStableId id: String) -> CGDirectDisplayID? {
        guard !id.isEmpty else { return nil }
        if id == "vdd" {
            let cur = currentDisplayID
            return cur != 0 ? cur : nil
        }
        for did in Self.allActiveDisplayIDs() {
            if Self.stableDisplayID(for: did) == id {
                return did
            }
        }
        return nil
    }

    func enumerateDisplays(hidePhysicalForPrivacy: Bool) -> [HostDisplayDescriptorPayload] {
        let activeIDs = Self.allActiveDisplayIDs()
        guard !activeIDs.isEmpty else { return [] }
        let mainID = CGMainDisplayID()
        let names = Self.localizedScreenNamesByID()

        lock.lock()
        let savedSnapshot = savedPhysicalModes
        lock.unlock()

        struct TempItem {
            let payload: HostDisplayDescriptorPayload
            let posX: Double
            let posY: Double
        }

        var items: [TempItem] = []
        var physIdx = 0
        for did in activeIDs {
            let isVirt = CGDisplayVendorNumber(did) == DisplayTopologyPolicy.virtualVendorID
            if hidePhysicalForPrivacy && !isVirt {
                continue
            }
            let stableId = Self.stableDisplayID(for: did)
            let bounds = CGDisplayBounds(did)
            let curMode = LdqMacVirtualDisplayBridge.currentMode(for: did)
            let logW = curMode.map { Int($0.logicalWidth) } ?? max(320, Int(bounds.size.width.rounded()))
            let logH = curMode.map { Int($0.logicalHeight) } ?? max(240, Int(bounds.size.height.rounded()))
            let pixW = curMode.map { Int($0.pixelWidth) } ?? logW
            let pixH = curMode.map { Int($0.pixelHeight) } ?? logH
            let rr = max(1, Int((curMode?.refreshRate ?? 60.0).rounded()))
            let isPrimary = (did == mainID) || (abs(bounds.origin.x) <= 1.0 && abs(bounds.origin.y) <= 1.0)

            let name: String
            if isVirt {
                name = "虚拟显示器"
            } else {
                physIdx += 1
                if let loc = names[did], !loc.isEmpty {
                    name = loc
                } else if CGDisplayIsBuiltin(did) != 0 {
                    name = "内建显示器"
                } else {
                    name = "显示器 \(physIdx)"
                }
            }

            let modes = isVirt ? [] : LdqMacVirtualDisplayBridge.usableModes(for: did)
            let baseDims: (w: Int, h: Int)
            if let cm = curMode, !isVirt {
                baseDims = Self.inferBasePixelDimensions(modes: modes, fallback: cm)
            } else {
                baseDims = (pixW, pixH)
            }

            let curScale: Int
            if isVirt {
                lock.lock()
                let sp = activeSpec
                lock.unlock()
                if let sp, sp.hiDPI && sp.logicalWidth > 0 {
                    curScale = Self.nearestScalePercent(baseW: sp.streamWidth, logicalW: sp.logicalWidth, isHiDPI: true)
                } else {
                    curScale = 100
                }
            } else {
                let isHi = curMode?.isHiDPI ?? (pixW > logW && pixH > logH)
                curScale = Self.nearestScalePercent(baseW: baseDims.w, logicalW: logW, isHiDPI: isHi)
            }

            let dispW = isVirt ? pixW : (curMode?.isHiDPI == true ? logW : pixW)
            let dispH = isVirt ? pixH : (curMode?.isHiDPI == true ? logH : pixH)
            let ov = savedSnapshot[stableId]
            let natW = (!isVirt ? (ov?.nativeDisplayWidth ?? dispW) : dispW)
            let natH = (!isVirt ? (ov?.nativeDisplayHeight ?? dispH) : dispH)
            let natScale = (!isVirt ? (ov?.nativeScalePercent ?? curScale) : curScale)

            let modeOpts = isVirt
                ? []
                : Self.buildSupportedModeOptions(
                    modes: modes,
                    currentW: dispW,
                    currentH: dispH,
                    nativeW: natW,
                    nativeH: natH
                )

            let payload = HostDisplayDescriptorPayload(
                id: stableId,
                name: name,
                isVirtual: isVirt,
                isPrimary: isPrimary,
                width: dispW,
                height: dispH,
                nativeWidth: natW,
                nativeHeight: natH,
                scalePercent: curScale,
                nativeScalePercent: natScale,
                refreshRate: rr,
                modes: modeOpts
            )
            items.append(TempItem(payload: payload, posX: Double(bounds.origin.x), posY: Double(bounds.origin.y)))
        }

        items.sort { a, b in
            if a.payload.isVirtual != b.payload.isVirtual {
                return a.payload.isVirtual && !b.payload.isVirtual
            }
            if a.payload.isPrimary != b.payload.isPrimary {
                return a.payload.isPrimary && !b.payload.isPrimary
            }
            if a.posX != b.posX { return a.posX < b.posX }
            return a.posY < b.posY
        }

        var nameCounts: [String: Int] = [:]
        for it in items where !it.payload.isVirtual {
            nameCounts[it.payload.name, default: 0] += 1
        }
        var nameSeen: [String: Int] = [:]
        return items.map { it in
            let p = it.payload
            if !p.isVirtual, (nameCounts[p.name] ?? 0) > 1 {
                let idx = (nameSeen[p.name] ?? 0) + 1
                nameSeen[p.name] = idx
                return HostDisplayDescriptorPayload(
                    id: p.id,
                    name: "\(p.name) (\(idx))",
                    isVirtual: p.isVirtual,
                    isPrimary: p.isPrimary,
                    width: p.width,
                    height: p.height,
                    nativeWidth: p.nativeWidth,
                    nativeHeight: p.nativeHeight,
                    scalePercent: p.scalePercent,
                    nativeScalePercent: p.nativeScalePercent,
                    refreshRate: p.refreshRate,
                    modes: p.modes
                )
            }
            return p
        }
    }

    private func persistCurrentPhysicalModeBackupsLocked() {
        let list = savedPhysicalModes.values.map { ov in
            PhysicalDisplayModeBackup(
                displayID: ov.displayID,
                vendorNumber: ov.vendorNumber,
                modelNumber: ov.modelNumber,
                serialNumber: ov.serialNumber,
                isBuiltin: ov.isBuiltin,
                logicalWidth: ov.logicalWidth,
                logicalHeight: ov.logicalHeight,
                pixelWidth: ov.pixelWidth,
                pixelHeight: ov.pixelHeight,
                refreshRate: ov.refreshRate
            )
        }
        Self.persistPhysicalModeBackups(list)
    }

    @discardableResult
    func applyPhysicalDisplayOverride(
        displayId: String,
        requestedWidth: Int,
        requestedHeight: Int,
        scalePercent: Int,
        fps: Int
    ) -> (displayID: CGDirectDisplayID, changed: Bool)? {
        guard !displayId.isEmpty, displayId != "vdd",
              let did = resolveDisplayID(forStableId: displayId),
              CGDisplayVendorNumber(did) != DisplayTopologyPolicy.virtualVendorID
        else {
            return nil
        }

        let wantW = (requestedWidth > 0 && requestedHeight > 0) ? requestedWidth : 0
        let wantH = (requestedWidth > 0 && requestedHeight > 0) ? requestedHeight : 0
        let wantScale = scalePercent > 0 ? max(100, min(300, scalePercent)) : 0

        // Both default => restore original mode if overridden.
        if wantW == 0 && wantScale == 0 {
            lock.lock()
            let existing = savedPhysicalModes.removeValue(forKey: displayId)
            persistCurrentPhysicalModeBackupsLocked()
            lock.unlock()
            if let ov = existing {
                let preferHi = ov.pixelWidth > ov.logicalWidth && ov.pixelHeight > ov.logicalHeight
                _ = LdqMacVirtualDisplayBridge.applyMode(
                    onDisplay: did,
                    logicalWidth: UInt(max(320, ov.logicalWidth)),
                    logicalHeight: UInt(max(240, ov.logicalHeight)),
                    pixelWidth: UInt(max(320, ov.pixelWidth)),
                    pixelHeight: UInt(max(240, ov.pixelHeight)),
                    preferHiDPI: preferHi,
                    refreshRate: ov.refreshRate
                )
                fputs("[vdd] restored physical display \(displayId) to native \(ov.logicalWidth)x\(ov.logicalHeight) (px \(ov.pixelWidth)x\(ov.pixelHeight))\n", stdout)
                fflush(stdout)
                return (did, true)
            }
            return (did, false)
        }

        guard let curMode = LdqMacVirtualDisplayBridge.currentMode(for: did) else {
            return (did, false)
        }
        let allModes = LdqMacVirtualDisplayBridge.usableModes(for: did)
        let baseDims = Self.inferBasePixelDimensions(modes: allModes, fallback: curMode)

        // Snapshot native mode before first modification.
        lock.lock()
        let saved: SavedPhysicalModeOverride
        if let existing = savedPhysicalModes[displayId] {
            saved = existing
        } else {
            let curDispW = curMode.isHiDPI ? Int(curMode.logicalWidth) : Int(curMode.pixelWidth)
            let curDispH = curMode.isHiDPI ? Int(curMode.logicalHeight) : Int(curMode.pixelHeight)
            let curScale = Self.nearestScalePercent(baseW: baseDims.w, logicalW: Int(curMode.logicalWidth), isHiDPI: curMode.isHiDPI)
            let snap = SavedPhysicalModeOverride(
                displayID: did,
                vendorNumber: CGDisplayVendorNumber(did),
                modelNumber: CGDisplayModelNumber(did),
                serialNumber: CGDisplaySerialNumber(did),
                isBuiltin: CGDisplayIsBuiltin(did) != 0,
                logicalWidth: Int(curMode.logicalWidth),
                logicalHeight: Int(curMode.logicalHeight),
                pixelWidth: Int(curMode.pixelWidth),
                pixelHeight: Int(curMode.pixelHeight),
                refreshRate: curMode.refreshRate,
                nativeDisplayWidth: curDispW,
                nativeDisplayHeight: curDispH,
                nativeScalePercent: curScale,
                basePixelWidth: baseDims.w,
                basePixelHeight: baseDims.h
            )
            savedPhysicalModes[displayId] = snap
            persistCurrentPhysicalModeBackupsLocked()
            saved = snap
        }
        lock.unlock()

        let targetLogW: Int
        let targetLogH: Int
        let targetPixW: Int
        let targetPixH: Int
        let preferHiDPI: Bool

        if wantW > 0 && wantH > 0 {
            if wantScale == 0 {
                // Keep original HiDPI preference when matching the selected resolution.
                let origHi = saved.pixelWidth > saved.logicalWidth && saved.pixelHeight > saved.logicalHeight
                targetLogW = wantW
                targetLogH = wantH
                preferHiDPI = origHi
                targetPixW = origHi ? wantW * 2 : wantW
                targetPixH = origHi ? wantH * 2 : wantH
            } else if wantScale <= 110 {
                targetLogW = wantW
                targetLogH = wantH
                preferHiDPI = false
                targetPixW = wantW
                targetPixH = wantH
            } else {
                let sf = Double(wantScale) / 100.0
                targetLogW = max(320, Int((Double(wantW) / sf).rounded()))
                targetLogH = max(240, Int((Double(wantH) / sf).rounded()))
                preferHiDPI = true
                targetPixW = targetLogW * 2
                targetPixH = targetLogH * 2
            }
        } else {
            // Only scalePercent overridden on physical display; derive logical target from native base pixels.
            if wantScale <= 110 {
                targetLogW = saved.basePixelWidth
                targetLogH = saved.basePixelHeight
                preferHiDPI = false
                targetPixW = saved.basePixelWidth
                targetPixH = saved.basePixelHeight
            } else {
                let sf = Double(wantScale) / 100.0
                targetLogW = max(320, Int((Double(saved.basePixelWidth) / sf).rounded()))
                targetLogH = max(240, Int((Double(saved.basePixelHeight) / sf).rounded()))
                preferHiDPI = true
                targetPixW = targetLogW * 2
                targetPixH = targetLogH * 2
            }
        }

        let applied = LdqMacVirtualDisplayBridge.applyMode(
            onDisplay: did,
            logicalWidth: UInt(max(320, targetLogW)),
            logicalHeight: UInt(max(240, targetLogH)),
            pixelWidth: UInt(max(320, targetPixW)),
            pixelHeight: UInt(max(240, targetPixH)),
            preferHiDPI: preferHiDPI,
            refreshRate: Double(max(30, fps))
        )
        fputs("[vdd] applied physical display \(displayId) mode (req=\(wantW)x\(wantH) scale=\(wantScale)% -> log=\(targetLogW)x\(targetLogH) hiDPI=\(preferHiDPI) applied=\(applied))\n", stdout)
        fflush(stdout)
        return (did, applied)
    }

    func restoreAllPhysicalModeOverrides() {
        lock.lock()
        let toRestore = savedPhysicalModes
        savedPhysicalModes.removeAll()
        persistCurrentPhysicalModeBackupsLocked()
        lock.unlock()

        guard !toRestore.isEmpty else { return }
        for (dispId, ov) in toRestore {
            let liveID = resolveDisplayID(forStableId: dispId) ?? ov.displayID
            let preferHi = ov.pixelWidth > ov.logicalWidth && ov.pixelHeight > ov.logicalHeight
            let ok = LdqMacVirtualDisplayBridge.applyMode(
                onDisplay: liveID,
                logicalWidth: UInt(max(320, ov.logicalWidth)),
                logicalHeight: UInt(max(240, ov.logicalHeight)),
                pixelWidth: UInt(max(320, ov.pixelWidth)),
                pixelHeight: UInt(max(240, ov.pixelHeight)),
                preferHiDPI: preferHi,
                refreshRate: ov.refreshRate
            )
            fputs("[vdd] restored physical display \(dispId) mode \(ov.logicalWidth)x\(ov.logicalHeight) (ok=\(ok))\n", stdout)
        }
        fflush(stdout)
    }
}
