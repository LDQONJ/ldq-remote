import AppKit
import ApplicationServices
import Foundation
import LdqStreamerCore

/// Captures system-reserved macOS shortcuts (`Cmd+Tab`, `Cmd+Space`, `Cmd+H`, `Cmd+Q`, etc.)
/// via `CGEventTap` while the viewer canvas holds active keyboard focus, with `Ctrl+Option` tap escape hatch.
final class ShortcutInterceptor {
    private let stateLock = NSLock()
    private var eventTap: CFMachPort?
    private var runLoopSource: CFRunLoopSource?
    private var selfPtr: Unmanaged<ShortcutInterceptor>?

    private var featureEnabled: Bool = false
    private var windowFocused: Bool = false
    private var panelOpen: Bool = false
    private var tempBypassed: Bool = false

    private var escapeState = ViewerShortcutEscapeState()
    private var interceptedDownKeyCodes = Set<UInt16>()
    private var locallyConsumedKeyCodes = Set<UInt16>()

    var onRawKeyIntercepted: ((_ keyCode: UInt16, _ isDown: Bool, _ isRepeat: Bool) -> Void)?
    var onFlagsIntercepted: ((_ keyCode: UInt16, _ flagsRaw: UInt64) -> Void)?
    var onTempBypassChanged: ((_ bypassed: Bool) -> Void)?
    var onAccessibilityMissing: (() -> Void)?
    var onToggleFullscreenRequested: (() -> Void)?
    var onOpenHudRequested: (() -> Void)?
    var onTapCreateFailed: (() -> Void)?

    deinit {
        stop()
    }

    var isAccessibilityTrusted: Bool {
        AXIsProcessTrusted()
    }

    var isTapActive: Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return eventTap != nil && AXIsProcessTrusted()
    }

    var isTempBypassed: Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return tempBypassed
    }

    func updateState(enabled: Bool, focused: Bool, panelOpen: Bool) {
        var heldToRelease = Set<UInt16>()
        stateLock.lock()
        let prevEnabled = featureEnabled
        featureEnabled = enabled
        windowFocused = focused
        self.panelOpen = panelOpen
        if !focused || panelOpen || !enabled {
            escapeState.reset()
            heldToRelease = interceptedDownKeyCodes
            interceptedDownKeyCodes.removeAll()
            locallyConsumedKeyCodes.removeAll()
        }
        let needTap = enabled && focused && !panelOpen
        let hasTap = (eventTap != nil)
        stateLock.unlock()
        drainAndNotifyReleasedKeys(heldToRelease)

        if enabled && !prevEnabled && !AXIsProcessTrusted() {
            let opts = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary
            _ = AXIsProcessTrustedWithOptions(opts)
            if !AXIsProcessTrusted() {
                DispatchQueue.main.async { [weak self] in
                    self?.onAccessibilityMissing?()
                }
            }
        }

        if needTap && !hasTap {
            startTapIfTrusted()
        } else if !needTap && hasTap {
            stop()
        }
    }

    func setTempBypassed(_ bypassed: Bool) {
        var heldToRelease = Set<UInt16>()
        stateLock.lock()
        if tempBypassed == bypassed {
            escapeState.reset()
            stateLock.unlock()
            return
        }
        tempBypassed = bypassed
        escapeState.reset()
        if bypassed {
            heldToRelease = interceptedDownKeyCodes
            interceptedDownKeyCodes.removeAll()
            locallyConsumedKeyCodes.removeAll()
        }
        stateLock.unlock()
        drainAndNotifyReleasedKeys(heldToRelease)
        DispatchQueue.main.async { [weak self] in
            self?.onTempBypassChanged?(bypassed)
        }
    }

    func stop() {
        var heldToRelease = Set<UInt16>()
        stateLock.lock()
        let tap = eventTap
        let src = runLoopSource
        let retained = selfPtr
        eventTap = nil
        runLoopSource = nil
        selfPtr = nil
        escapeState.reset()
        heldToRelease = interceptedDownKeyCodes
        interceptedDownKeyCodes.removeAll()
        locallyConsumedKeyCodes.removeAll()
        stateLock.unlock()

        if let src {
            CFRunLoopRemoveSource(CFRunLoopGetMain(), src, .commonModes)
        }
        if let tap {
            CGEvent.tapEnable(tap: tap, enable: false)
            CFMachPortInvalidate(tap)
        }
        retained?.release()
        drainAndNotifyReleasedKeys(heldToRelease)
    }

    private func drainAndNotifyReleasedKeys(_ keys: Set<UInt16>) {
        guard !keys.isEmpty else { return }
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            for kc in keys {
                self.onRawKeyIntercepted?(kc, false, false)
            }
        }
    }

    private static func isFunctionKeyCode(_ keyCode: UInt16) -> Bool {
        switch keyCode {
        case 0x7A, 0x78, 0x63, 0x76, 0x60, 0x61, 0x62, 0x64, 0x65, 0x6D, 0x67, 0x6F,
             0x69, 0x6B, 0x71, 0x6A, 0x40, 0x4F, 0x50, 0x5A:
            return true
        default:
            return false
        }
    }

    // MARK: - Private Event Tap

    private func startTapIfTrusted() {
        guard AXIsProcessTrusted() else { return }
        stateLock.lock()
        guard eventTap == nil else {
            stateLock.unlock()
            return
        }
        let mask: CGEventMask =
            (1 << CGEventType.keyDown.rawValue)
            | (1 << CGEventType.keyUp.rawValue)
            | (1 << CGEventType.flagsChanged.rawValue)

        let retained = Unmanaged.passRetained(self)
        let refcon = retained.toOpaque()
        guard let tap = CGEvent.tapCreate(
            tap: .cgSessionEventTap,
            place: .headInsertEventTap,
            options: .defaultTap,
            eventsOfInterest: mask,
            callback: { proxy, type, event, userInfo in
                guard let userInfo else { return Unmanaged.passUnretained(event) }
                let interceptor = Unmanaged<ShortcutInterceptor>.fromOpaque(userInfo).takeUnretainedValue()
                return interceptor.handleCGEvent(proxy: proxy, type: type, event: event)
            },
            userInfo: refcon
        ) else {
            stateLock.unlock()
            retained.release()
            DispatchQueue.main.async { [weak self] in
                self?.onTapCreateFailed?()
            }
            return
        }

        let src = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0)
        eventTap = tap
        runLoopSource = src
        selfPtr = retained
        stateLock.unlock()

        if let src {
            CFRunLoopAddSource(CFRunLoopGetMain(), src, .commonModes)
        }
        CGEvent.tapEnable(tap: tap, enable: true)
    }

    private func handleCGEvent(
        proxy: CGEventTapProxy,
        type: CGEventType,
        event: CGEvent
    ) -> Unmanaged<CGEvent>? {
        _ = proxy
        if type == .tapDisabledByTimeout || type == .tapDisabledByUserInput {
            stateLock.lock()
            let tap = eventTap
            stateLock.unlock()
            if let tap {
                CGEvent.tapEnable(tap: tap, enable: true)
            }
            return Unmanaged.passUnretained(event)
        }

        stateLock.lock()
        let active = featureEnabled && windowFocused && !panelOpen && !tempBypassed
        let justPaused = tempBypassed
        stateLock.unlock()

        let keyCode = UInt16(event.getIntegerValueField(.keyboardEventKeycode))
        let flagsRaw = event.flags.rawValue

        // Ctrl+Option release-without-keychord acts as an instant emergency pause/resume escape hatch.
        if type == .flagsChanged {
            stateLock.lock()
            let canToggle = featureEnabled && windowFocused && !panelOpen
            let toggled = escapeState.onFlagsChanged(flagsRaw: flagsRaw, canToggle: canToggle)
            var heldToRelease = Set<UInt16>()
            var newState = false
            if toggled {
                tempBypassed.toggle()
                newState = tempBypassed
                if newState {
                    heldToRelease = interceptedDownKeyCodes
                    interceptedDownKeyCodes.removeAll()
                    locallyConsumedKeyCodes.removeAll()
                }
            }
            stateLock.unlock()
            if toggled {
                drainAndNotifyReleasedKeys(heldToRelease)
                DispatchQueue.main.async { [weak self] in
                    self?.onTempBypassChanged?(newState)
                }
                return Unmanaged.passUnretained(event)
            }
        } else if type == .keyDown {
            stateLock.lock()
            escapeState.onNonModifierKeyDown()
            stateLock.unlock()
        }

        guard active && !justPaused else {
            return Unmanaged.passUnretained(event)
        }

        if type == .flagsChanged {
            if ViewerKeymap.modifierKeyIsDown(keyCode: keyCode, modifierFlagsRawValue: flagsRaw) != nil {
                DispatchQueue.main.async { [weak self] in
                    self?.onFlagsIntercepted?(keyCode, flagsRaw)
                }
            }
            // Allow system modifier flags through so normal mouse/trackpad drags keep working,
            // EXCEPT Command alone still doesn't break anything when forwarded cleanly.
            return Unmanaged.passUnretained(event)
        }

        guard type == .keyDown || type == .keyUp else {
            return Unmanaged.passUnretained(event)
        }

        let isDown = (type == .keyDown)
        let hasCmd = (flagsRaw & ViewerKeymap.commandMask) != 0
        let hasCtrl = (flagsRaw & ViewerKeymap.controlMask) != 0
        let hasOpt = (flagsRaw & ViewerKeymap.optionMask) != 0
        let hasShift = (flagsRaw & ViewerKeymap.shiftMask) != 0

        // Emergency local hotkeys always remain available even under full keyboard interception:
        //   Ctrl+Option+Return / KP Enter -> toggle fullscreen
        //   Ctrl+Option+Home            -> open HUD panel
        if isDown && hasCtrl && hasOpt && !hasCmd && !hasShift {
            if keyCode == 0x24 || keyCode == 0x4C {
                stateLock.lock()
                let firstPress = locallyConsumedKeyCodes.insert(keyCode).inserted
                stateLock.unlock()
                if firstPress {
                    DispatchQueue.main.async { [weak self] in
                        self?.onToggleFullscreenRequested?()
                    }
                }
                return nil
            }
            if keyCode == 0x73 {
                stateLock.lock()
                let firstPress = locallyConsumedKeyCodes.insert(keyCode).inserted
                stateLock.unlock()
                if firstPress {
                    DispatchQueue.main.async { [weak self] in
                        self?.onOpenHudRequested?()
                    }
                }
                return nil
            }
        }
        if !isDown {
            stateLock.lock()
            let wasLocal = locallyConsumedKeyCodes.remove(keyCode) != nil
            stateLock.unlock()
            if wasLocal {
                return nil
            }
        }

        let isFnRow = Self.isFunctionKeyCode(keyCode)
        let isSystemShortcut = hasCmd || hasCtrl || hasOpt || isFnRow

        stateLock.lock()
        let wasInterceptedDown = !isDown && interceptedDownKeyCodes.remove(keyCode) != nil
        if isDown && isSystemShortcut {
            interceptedDownKeyCodes.insert(keyCode)
        }
        stateLock.unlock()

        guard isSystemShortcut || wasInterceptedDown else {
            return Unmanaged.passUnretained(event)
        }

        let isRepeat = event.getIntegerValueField(.keyboardEventAutorepeat) != 0
        DispatchQueue.main.async { [weak self] in
            self?.onRawKeyIntercepted?(keyCode, isDown, isRepeat)
        }
        return nil
    }
}
