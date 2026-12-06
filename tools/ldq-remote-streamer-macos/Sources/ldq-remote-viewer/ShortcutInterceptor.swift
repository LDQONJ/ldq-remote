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

    // Ctrl+Option chord release-only escape hatch tracking
    private var ctrlOptChordArmed: Bool = false
    private var interceptedDownKeyCodes = Set<UInt16>()

    var onRawKeyIntercepted: ((_ keyCode: UInt16, _ isDown: Bool, _ isRepeat: Bool) -> Void)?
    var onFlagsIntercepted: ((_ keyCode: UInt16, _ flagsRaw: UInt64) -> Void)?
    var onTempBypassChanged: ((_ bypassed: Bool) -> Void)?
    var onAccessibilityMissing: (() -> Void)?

    deinit {
        stop()
    }

    var isAccessibilityTrusted: Bool {
        AXIsProcessTrusted()
    }

    var isTempBypassed: Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return tempBypassed
    }

    func updateState(enabled: Bool, focused: Bool, panelOpen: Bool) {
        stateLock.lock()
        let prevEnabled = featureEnabled
        featureEnabled = enabled
        windowFocused = focused
        self.panelOpen = panelOpen
        if !focused || panelOpen || !enabled {
            ctrlOptChordArmed = false
        }
        let needTap = enabled && focused && !panelOpen
        let hasTap = (eventTap != nil)
        stateLock.unlock()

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
        stateLock.lock()
        if tempBypassed == bypassed {
            ctrlOptChordArmed = false
            stateLock.unlock()
            return
        }
        tempBypassed = bypassed
        ctrlOptChordArmed = false
        stateLock.unlock()
        DispatchQueue.main.async { [weak self] in
            self?.onTempBypassChanged?(bypassed)
        }
    }

    func stop() {
        stateLock.lock()
        let tap = eventTap
        let src = runLoopSource
        let retained = selfPtr
        eventTap = nil
        runLoopSource = nil
        selfPtr = nil
        stateLock.unlock()

        if let src {
            CFRunLoopRemoveSource(CFRunLoopGetMain(), src, .commonModes)
        }
        if let tap {
            CGEvent.tapEnable(tap: tap, enable: false)
            CFMachPortInvalidate(tap)
        }
        retained?.release()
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
            let ctrlOptHeld = (flagsRaw & ViewerKeymap.controlMask) != 0
                && (flagsRaw & ViewerKeymap.optionMask) != 0
                && (flagsRaw & ViewerKeymap.commandMask) == 0
                && (flagsRaw & ViewerKeymap.shiftMask) == 0
            stateLock.lock()
            let wasArmed = ctrlOptChordArmed
            if ctrlOptHeld {
                ctrlOptChordArmed = true
            } else if wasArmed && ((flagsRaw & (ViewerKeymap.controlMask | ViewerKeymap.optionMask)) == 0) {
                ctrlOptChordArmed = false
                if featureEnabled && windowFocused && !panelOpen {
                    tempBypassed.toggle()
                    let newState = tempBypassed
                    stateLock.unlock()
                    DispatchQueue.main.async { [weak self] in
                        self?.onTempBypassChanged?(newState)
                    }
                    return Unmanaged.passUnretained(event)
                }
            } else if !ctrlOptHeld {
                ctrlOptChordArmed = false
            }
            stateLock.unlock()
        } else if type == .keyDown {
            stateLock.lock()
            ctrlOptChordArmed = false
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
        let isSystemShortcut = hasCmd || (hasCtrl && (keyCode == 0x31 || (0x7B...0x7E).contains(keyCode)))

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
