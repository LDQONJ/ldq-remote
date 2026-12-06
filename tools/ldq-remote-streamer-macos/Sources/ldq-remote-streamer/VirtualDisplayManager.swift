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

    private func startTap() {
        guard AXIsProcessTrusted() else {
            fputs("[input-guard] ⚠️ Accessibility未授权，跳过本机输入拦截/光标锁定\n", stderr)
            fflush(stderr)
            return
        }
        let sem = DispatchSemaphore(value: 0)
        var createdTap: CFMachPort?
        let t = Thread { [weak self] in
            guard let self else {
                sem.signal()
                return
            }
            let mask: CGEventMask =
                (1 << CGEventType.keyDown.rawValue)
                | (1 << CGEventType.keyUp.rawValue)
                | (1 << CGEventType.flagsChanged.rawValue)
                | (1 << CGEventType.mouseMoved.rawValue)
                | (1 << CGEventType.leftMouseDown.rawValue)
                | (1 << CGEventType.leftMouseUp.rawValue)
                | (1 << CGEventType.leftMouseDragged.rawValue)
                | (1 << CGEventType.rightMouseDown.rawValue)
                | (1 << CGEventType.rightMouseUp.rawValue)
                | (1 << CGEventType.rightMouseDragged.rawValue)
                | (1 << CGEventType.otherMouseDown.rawValue)
                | (1 << CGEventType.otherMouseUp.rawValue)
                | (1 << CGEventType.otherMouseDragged.rawValue)
                | (1 << CGEventType.scrollWheel.rawValue)

            let userPtr = Unmanaged.passUnretained(self).toOpaque()
            guard let port = CGEvent.tapCreate(
                tap: .cghidEventTap,
                place: .headInsertEventTap,
                options: .defaultTap,
                eventsOfInterest: mask,
                callback: { _, type, event, refcon -> Unmanaged<CGEvent>? in
                    guard let refcon else {
                        return Unmanaged.passUnretained(event)
                    }
                    let guardObj = Unmanaged<LocalInputAndCursorGuard>.fromOpaque(refcon).takeUnretainedValue()
                    return guardObj.handleEvent(type: type, event: event)
                },
                userInfo: userPtr
            ) else {
                sem.signal()
                return
            }

            let src = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, port, 0)
            let rl = CFRunLoopGetCurrent()
            CFRunLoopAddSource(rl, src, .commonModes)
            CGEvent.tapEnable(tap: port, enable: true)

            self.lock.lock()
            self.tap = port
            self.runLoopSource = src
            self.tapRunLoop = rl
            self.lock.unlock()
            createdTap = port
            sem.signal()

            CFRunLoopRun()
        }
        t.name = "ldq-local-input-guard"
        lock.lock()
        tapThread = t
        lock.unlock()
        t.start()
        _ = sem.wait(timeout: .now() + 1.0)
        if createdTap == nil {
            fputs("[input-guard] ⚠️ CGEventTap 创建失败，已回退仅软遮罩防护\n", stderr)
            fflush(stderr)
        }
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

/// Manages solid black shielding windows over physical monitors during macOS Privacy Screen mode.
final class PrivacyCurtainController {
    private var curtainWindows: [NSWindow] = []
    private var virtualDisplayID: CGDirectDisplayID = 0
    private var screenObserver: NSObjectProtocol?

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
            self.rebuildCurtainsOnMain()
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

    private func closeAllOnMain() {
        if let obs = screenObserver {
            NotificationCenter.default.removeObserver(obs)
            screenObserver = nil
        }
        for win in curtainWindows {
            win.orderOut(nil)
            win.close()
        }
        curtainWindows.removeAll()
        virtualDisplayID = 0
    }

    private func rebuildCurtainsOnMain() {
        for win in curtainWindows {
            win.orderOut(nil)
            win.close()
        }
        curtainWindows.removeAll()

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
            win.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary, .ignoresCycle]
            win.orderFrontRegardless()
            curtainWindows.append(win)
        }
    }
}

/// Manages CGVirtualDisplay lifecycle, topology origins, privacy curtain, and cleanup on macOS.
final class MacVirtualDisplayManager {
    private let lock = NSLock()
    private var bridge: LdqMacVirtualDisplayBridge?
    private var savedPhysicalOrigins: [LdqMacDisplayOriginEntry] = []
    private var savedPhysicalPrimaryID: CGDirectDisplayID = 0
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

    @discardableResult
    static func restoreBackupIfPresent() -> Bool {
        backupLock.lock()
        defer { backupLock.unlock() }
        let url = backupFileURL()
        guard let data = try? Data(contentsOf: url) else {
            return false
        }
        guard let record = try? DisplayTopologyBackupRecord.decodeJSON(data) else {
            try? FileManager.default.removeItem(at: url)
            return false
        }

        let live = onlinePhysicalDisplays()
        let targets = DisplayTopologyPolicy.matchRestoreTargets(saved: record.entries, live: live)
        var restored = false
        if !targets.isEmpty {
            let entries = targets.map {
                LdqMacDisplayOriginEntry(displayID: $0.displayID, x: $0.x, y: $0.y)
            }
            restored = LdqMacVirtualDisplayBridge.applyDisplayOrigins(entries)
            fputs("[vdd] recovered display topology from backup: targets=\(targets.count) applied=\(restored)\n", stdout)
            fflush(stdout)
        }
        try? FileManager.default.removeItem(at: url)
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
        removeTopologyObserver()
        curtain.close()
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

    /// Best-effort moves normal user windows onto the primary virtual display when privacy mode
    /// blanks out physical displays so existing open windows are accessible remotely.
    private func clampOpenWindowsToVirtualBounds(virtualBounds: CGRect) {
        guard !SessionState.current().isLockedOrPreLogin else { return }
        guard AXIsProcessTrusted() else { return }
        let myPID = getpid()
        for app in NSWorkspace.shared.runningApplications {
            if app.processIdentifier == myPID || app.activationPolicy != .regular {
                continue
            }
            let appEl = AXUIElementCreateApplication(app.processIdentifier)
            var val: CFTypeRef?
            guard AXUIElementCopyAttributeValue(appEl, kAXWindowsAttribute as CFString, &val) == .success,
                  let windows = val as? [AXUIElement]
            else {
                continue
            }
            for win in windows {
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
                if adj.needsMove {
                    var newPt = CGPoint(x: adj.x, y: adj.y)
                    if let pRef = AXValueCreate(.cgPoint, &newPt) {
                        AXUIElementSetAttributeValue(win, kAXPositionAttribute as CFString, pRef)
                    }
                }
                if adj.needsResize {
                    var newSz = CGSize(width: adj.width, height: adj.height)
                    if let sRef = AXValueCreate(.cgSize, &newSz) {
                        AXUIElementSetAttributeValue(win, kAXSizeAttribute as CFString, sRef)
                    }
                }
            }
        }
    }
}
