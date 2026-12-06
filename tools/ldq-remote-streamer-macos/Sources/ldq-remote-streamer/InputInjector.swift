import ApplicationServices
import CoreGraphics
import Foundation
import LdqStreamerCore

final class InputInjector {
    private let lock = NSLock()
    private var activeModifierFlags: CGEventFlags = []
    private var heldModifierKeyCodes = Set<UInt16>()
    private var lastClickTimeNs: UInt64 = 0
    private var lastClickButton: UInt8 = 0
    private var lastClickPoint: CGPoint = .zero
    private var clickState: Int64 = 1
    private var lastAccessibilityTrusted: Bool?
    private var lastAccessibilityCheckNs: UInt64 = 0
    private var activeTouchID: UInt8?
    private var lastTouchStreamX: UInt16 = 0
    private var lastTouchStreamY: UInt16 = 0
    private var lastPointerPointPts: CGPoint?

    private static let doubleClickMaxNs: UInt64 = 500_000_000
    private static let doubleClickMaxDistSq: Double = 25.0
    private static let accessibilityRecheckIntervalNs: UInt64 = 2_000_000_000

    func ensureAccessibilityWarningLogged() {
        let nowNs = DispatchTime.now().uptimeNanoseconds
        lock.lock()
        let prev = lastAccessibilityTrusted
        let due = prev == nil || (prev == false && nowNs >= lastAccessibilityCheckNs && (nowNs - lastAccessibilityCheckNs) >= Self.accessibilityRecheckIntervalNs)
        if due {
            lastAccessibilityCheckNs = nowNs
        }
        lock.unlock()
        guard due else { return }

        let trusted = AXIsProcessTrusted()
        lock.lock()
        let priorState = lastAccessibilityTrusted
        lastAccessibilityTrusted = trusted
        lock.unlock()

        if !trusted && priorState != false {
            fputs("[input] ⚠️ 未授予 macOS 辅助功能 (Accessibility) 权限：远程键鼠输入将被系统忽略，请在 系统设置 -> 隐私与安全性 -> 辅助功能 中勾选 LDQ远程\n", stderr)
            fflush(stderr)
        } else if trusted && priorState == false {
            fputs("[input] ✅ macOS 辅助功能 (Accessibility) 权限已启用，可正常注入远程键鼠输入\n", stdout)
            fflush(stdout)
        }
    }

    func releaseAllModifiers() {
        lock.lock()
        let heldMods = heldModifierKeyCodes
        let alphaWasOn = activeModifierFlags.contains(.maskAlphaShift)
        heldModifierKeyCodes.removeAll()
        activeModifierFlags = alphaWasOn ? [.maskAlphaShift] : []
        let releaseLeft = leftHeld
        let releaseRight = rightHeld
        let releaseOtherBtns = heldOtherButtons
        let pt = lastPointerPointPts ?? lastClickPoint
        leftHeld = false
        rightHeld = false
        heldOtherButtons.removeAll()
        activeTouchID = nil
        lock.unlock()

        if releaseLeft, let ev = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: pt, mouseButton: .left) {
            ev.flags = []
            postTagged(ev)
        }
        if releaseRight, let ev = CGEvent(mouseEventSource: nil, mouseType: .rightMouseUp, mouseCursorPosition: pt, mouseButton: .right) {
            ev.flags = []
            postTagged(ev)
        }
        for btn in releaseOtherBtns {
            if let num = otherMouseNumber(for: btn),
               let ev = CGEvent(mouseEventSource: nil, mouseType: .otherMouseUp, mouseCursorPosition: pt, mouseButton: .center) {
                ev.flags = []
                ev.setIntegerValueField(.mouseEventButtonNumber, value: num)
                postTagged(ev)
            }
        }

        for kc in heldMods {
            if let ev = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(kc), keyDown: false) {
                ev.flags = []
                postTagged(ev)
            }
        }
    }

    func injectMouseMove(geometry: DisplayGeometryInfo, x: UInt16, y: UInt16) {
        ensureAccessibilityWarningLogged()
        let pt = mapPoint(geometry: geometry, x: x, y: y)
        lock.lock()
        lastPointerPointPts = pt
        let flags = activeModifierFlags
        lock.unlock()

        // macOS requires .leftMouseDragged / .rightMouseDragged / .otherMouseDragged for smooth window dragging!
        let pressedButtons = currentlyPressedMouseButtonType()
        let moveType: CGEventType
        let btn: CGMouseButton
        switch pressedButtons {
        case .left:
            moveType = .leftMouseDragged
            btn = .left
        case .right:
            moveType = .rightMouseDragged
            btn = .right
        case .other:
            moveType = .otherMouseDragged
            btn = .center
        case .none:
            moveType = .mouseMoved
            btn = .left
        }

        guard let ev = CGEvent(mouseEventSource: nil, mouseType: moveType, mouseCursorPosition: pt, mouseButton: btn) else {
            return
        }
        ev.flags = flags
        if pressedButtons == .other {
            ev.setIntegerValueField(.mouseEventButtonNumber, value: lastOtherButtonNum)
        }
        postTagged(ev)
    }

    private enum HeldMouseKind {
        case none, left, right, other
    }
    private var leftHeld = false
    private var rightHeld = false
    private var heldOtherButtons = Set<UInt8>()
    private var lastOtherButtonNum: Int64 = 2

    private var otherHeld: Bool { !heldOtherButtons.isEmpty }

    private func otherMouseNumber(for button: UInt8) -> Int64? {
        switch button {
        case 3: return 2
        case 4: return 3
        case 5: return 4
        default: return nil
        }
    }

    private func currentlyPressedMouseButtonType() -> HeldMouseKind {
        lock.lock()
        defer { lock.unlock() }
        if leftHeld { return .left }
        if rightHeld { return .right }
        if otherHeld { return .other }
        return .none
    }

    func injectMouseButton(
        geometry: DisplayGeometryInfo,
        button: UInt8,
        isDown: Bool,
        x: UInt16,
        y: UInt16
    ) {
        ensureAccessibilityWarningLogged()
        let pt = mapPoint(geometry: geometry, x: x, y: y)
        let nowNs = DispatchTime.now().uptimeNanoseconds

        lock.lock()
        switch button {
        case 1: leftHeld = isDown
        case 2: rightHeld = isDown
        case 3, 4, 5:
            if isDown {
                heldOtherButtons.insert(button)
                if let num = otherMouseNumber(for: button) {
                    lastOtherButtonNum = num
                }
            } else {
                heldOtherButtons.remove(button)
                if let remaining = heldOtherButtons.first, let num = otherMouseNumber(for: remaining) {
                    lastOtherButtonNum = num
                }
            }
        default: break
        }

        if isDown {
            let dx = pt.x - lastClickPoint.x
            let dy = pt.y - lastClickPoint.y
            let distSq = dx * dx + dy * dy
            if button == lastClickButton,
               nowNs >= lastClickTimeNs,
               (nowNs - lastClickTimeNs) <= Self.doubleClickMaxNs,
               distSq <= Self.doubleClickMaxDistSq {
                clickState = min(3, clickState + 1)
            } else {
                clickState = 1
            }
            lastClickTimeNs = nowNs
            lastClickButton = button
            lastClickPoint = pt
        }
        lastPointerPointPts = pt
        let curClickState = clickState
        let flags = activeModifierFlags
        lock.unlock()

        let eventType: CGEventType
        let cgBtn: CGMouseButton
        var otherNum: Int64?

        switch button {
        case 1:
            eventType = isDown ? .leftMouseDown : .leftMouseUp
            cgBtn = .left
        case 2:
            eventType = isDown ? .rightMouseDown : .rightMouseUp
            cgBtn = .right
        case 3:
            eventType = isDown ? .otherMouseDown : .otherMouseUp
            cgBtn = .center
            otherNum = 2
        case 4:
            eventType = isDown ? .otherMouseDown : .otherMouseUp
            cgBtn = .center
            otherNum = 3
        case 5:
            eventType = isDown ? .otherMouseDown : .otherMouseUp
            cgBtn = .center
            otherNum = 4
        default:
            return
        }

        guard let ev = CGEvent(mouseEventSource: nil, mouseType: eventType, mouseCursorPosition: pt, mouseButton: cgBtn) else {
            return
        }
        ev.flags = flags
        ev.setIntegerValueField(.mouseEventClickState, value: curClickState)
        if let otherNum {
            ev.setIntegerValueField(.mouseEventButtonNumber, value: otherNum)
        }
        postTagged(ev)
    }

    func injectTouchFrame(geometry: DisplayGeometryInfo, contacts: [TouchContactEvent]) {
        guard !contacts.isEmpty else { return }
        ensureAccessibilityWarningLogged()

        enum TouchAction {
            case moveAndPress(UInt16, UInt16)
            case move(UInt16, UInt16)
            case release(UInt16, UInt16)
            case none
        }

        var action: TouchAction = .none
        lock.lock()
        if let cancelled = contacts.first(where: { $0.phase == TouchPhase.cancel }) {
            let hadActive = activeTouchID != nil || leftHeld
            let rx = cancelled.x > 0 || cancelled.y > 0 ? cancelled.x : lastTouchStreamX
            let ry = cancelled.x > 0 || cancelled.y > 0 ? cancelled.y : lastTouchStreamY
            activeTouchID = nil
            if hadActive {
                action = .release(rx, ry)
            }
        } else if let activeID = activeTouchID {
            if let cur = contacts.first(where: { $0.id == activeID }) {
                lastTouchStreamX = cur.x
                lastTouchStreamY = cur.y
                switch cur.phase {
                case TouchPhase.down:
                    action = leftHeld ? .move(cur.x, cur.y) : .moveAndPress(cur.x, cur.y)
                case TouchPhase.move:
                    action = .move(cur.x, cur.y)
                case TouchPhase.up, TouchPhase.cancel:
                    activeTouchID = nil
                    action = .release(cur.x, cur.y)
                default:
                    break
                }
            }
        } else if let start = contacts.first(where: { $0.phase == TouchPhase.down })
                    ?? contacts.first(where: { $0.phase == TouchPhase.move }) {
            activeTouchID = start.id
            lastTouchStreamX = start.x
            lastTouchStreamY = start.y
            action = .moveAndPress(start.x, start.y)
        }
        lock.unlock()

        switch action {
        case .moveAndPress(let x, let y):
            injectMouseMove(geometry: geometry, x: x, y: y)
            injectMouseButton(geometry: geometry, button: 1, isDown: true, x: x, y: y)
        case .move(let x, let y):
            injectMouseMove(geometry: geometry, x: x, y: y)
        case .release(let x, let y):
            injectMouseButton(geometry: geometry, button: 1, isDown: false, x: x, y: y)
        case .none:
            break
        }
    }

    func injectMouseScroll(geometry: DisplayGeometryInfo, dx: Int16, dy: Int16) {
        ensureAccessibilityWarningLogged()
        if dx == 0 && dy == 0 { return }

        lock.lock()
        let remembered = lastPointerPointPts
        let flags = activeModifierFlags
        lock.unlock()

        let currentLoc = CGEvent(source: nil)?.location
        let targetPt: CGPoint
        if let cur = currentLoc, geometry.boundsPts.contains(cur) {
            targetPt = cur
        } else if let rem = remembered, geometry.boundsPts.contains(rem) {
            targetPt = rem
        } else {
            targetPt = CGPoint(x: geometry.boundsPts.midX, y: geometry.boundsPts.midY)
        }
        if currentLoc == nil || !geometry.boundsPts.contains(currentLoc!) {
            if let moveEv = CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: targetPt, mouseButton: .left) {
                moveEv.flags = flags
                postTagged(moveEv)
            }
        }

        // DirectStream matches Windows WHEEL_DELTA (+120 = up / right).
        // Quartz wheel1 positive = scroll up; wheel2 negative = scroll right.
        let vPixels = scaleWheelDeltaToPixels(Int(dy))
        let hPixels = scaleWheelDeltaToPixels(-Int(dx))
        guard let ev = CGEvent(
            scrollWheelEvent2Source: nil,
            units: .pixel,
            wheelCount: 2,
            wheel1: Int32(vPixels),
            wheel2: Int32(hPixels),
            wheel3: 0
        ) else {
            return
        }
        ev.location = targetPt
        ev.flags = flags
        postTagged(ev)
    }

    private func scaleWheelDeltaToPixels(_ raw: Int) -> Int {
        if raw == 0 { return 0 }
        let scaled = (Double(raw) * 36.0 / 120.0).rounded()
        if scaled == 0 {
            return raw > 0 ? 1 : -1
        }
        return Int(max(-480, min(480, scaled)))
    }

    func injectKeyScancode(scancode: UInt16, isDown: Bool, extended: Bool, swapCmdCtrl: Bool = false) {
        ensureAccessibilityWarningLogged()
        guard let macKey = MacKeymap.windowsScancodeToMacKeyCode(
            code: scancode,
            extended: extended,
            swapCmdCtrl: swapCmdCtrl
        ) else {
            return
        }

        lock.lock()
        if let modFlag = modifierFlagForMacKey(macKey) {
            if macKey == 0x39 {
                if isDown {
                    activeModifierFlags.formSymmetricDifference(.maskAlphaShift)
                }
            } else {
                if isDown {
                    heldModifierKeyCodes.insert(macKey)
                } else {
                    heldModifierKeyCodes.remove(macKey)
                }
                rebuildModifierFlagsLocked(keepingAlphaShiftFrom: modFlag)
            }
        }
        let flags = activeModifierFlags
        lock.unlock()

        guard let ev = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(macKey), keyDown: isDown) else {
            return
        }
        ev.flags = flags
        postTagged(ev)
    }

    func injectUnicodeText(_ text: String) {
        ensureAccessibilityWarningLogged()
        let ops = MacKeymap.planTextInjectionOps(text)
        guard !ops.isEmpty else { return }

        lock.lock()
        let flags = activeModifierFlags
        lock.unlock()

        for op in ops {
            switch op {
            case .controlKey(let keyCode):
                pressKey(keyCode: CGKeyCode(keyCode), flags: flags, holdUs: 0)
            case .unicodeChunk(var utf16, let virtualKey, let needShift):
                var downFlags = flags
                downFlags.remove(.maskShift)
                if needShift {
                    downFlags.insert(.maskShift)
                }
                if let down = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(virtualKey), keyDown: true) {
                    down.flags = downFlags
                    down.keyboardSetUnicodeString(stringLength: utf16.count, unicodeString: &utf16)
                    postTaggedUnicode(down)
                }
                var upFlags = flags
                upFlags.remove(.maskShift)
                if let up = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(virtualKey), keyDown: false) {
                    up.flags = upFlags
                    postTaggedUnicode(up)
                }
            }
        }
    }

    func injectSpecialAction(_ action: UInt8) {
        ensureAccessibilityWarningLogged()
        if action == SpecialAction.winTap {
            // Tap Command briefly so Command-based triggers behave cleanly without unintended Spotlight hijack.
            if let d = CGEvent(keyboardEventSource: nil, virtualKey: 0x37, keyDown: true) {
                d.flags = .maskCommand
                postTagged(d)
            }
            if let u = CGEvent(keyboardEventSource: nil, virtualKey: 0x37, keyDown: false) {
                u.flags = []
                postTagged(u)
            }
        }
    }

    func releaseStandardModifiers() {
        lock.lock()
        heldModifierKeyCodes.removeAll()
        activeModifierFlags = activeModifierFlags.contains(.maskAlphaShift) ? [.maskAlphaShift] : []
        lock.unlock()

        let modKeys: [CGKeyCode] = [
            0x38, 0x3C, // LShift / RShift
            0x3B, 0x3E, // LCtrl / RCtrl
            0x3A, 0x3D, // LOpt / ROpt
            0x37, 0x36, // LCmd / RCmd
        ]
        for kc in modKeys {
            if let ev = CGEvent(keyboardEventSource: nil, virtualKey: kc, keyDown: false) {
                ev.flags = []
                postTagged(ev)
            }
        }
    }

    func pressKey(keyCode: CGKeyCode, flags: CGEventFlags = [], holdUs: useconds_t = 15_000) {
        if let down = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: true) {
            down.flags = flags
            postTagged(down)
        }
        if holdUs > 0 {
            usleep(holdUs)
        }
        if let up = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: false) {
            up.flags = flags
            postTagged(up)
        }
    }

    func pressAnsiStroke(_ stroke: MacAnsiKeyStroke, holdUs: useconds_t = 14_000) {
        if stroke.needShift, let sd = CGEvent(keyboardEventSource: nil, virtualKey: 0x38, keyDown: true) {
            sd.flags = .maskShift
            postTagged(sd)
            usleep(8_000)
        }
        pressKey(keyCode: CGKeyCode(stroke.keyCode), flags: stroke.needShift ? .maskShift : [], holdUs: holdUs)
        if stroke.needShift, let su = CGEvent(keyboardEventSource: nil, virtualKey: 0x38, keyDown: false) {
            usleep(8_000)
            su.flags = []
            postTagged(su)
        }
    }

    func clickPointPts(_ point: CGPoint) {
        if let mv = CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: point, mouseButton: .left) {
            postTagged(mv)
            usleep(20_000)
        }
        if let dn = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: point, mouseButton: .left) {
            postTagged(dn)
        }
        usleep(25_000)
        if let up = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: point, mouseButton: .left) {
            postTagged(up)
        }
    }

    func nudgePrimaryPointerOnce() {
        let bounds = CGDisplayBounds(CGMainDisplayID())
        let pt = bounds.isEmpty
            ? CGPoint(x: 200, y: 200)
            : CGPoint(x: bounds.midX + 1, y: bounds.midY)
        if let ev = CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: pt, mouseButton: .left) {
            postTagged(ev)
        }
    }

    func lockMacScreen() {
        ensureAccessibilityWarningLogged()
        // Ctrl+Cmd+Q locks macOS screen natively on Ventura / Sonoma / Sequoia.
        if let down = CGEvent(keyboardEventSource: nil, virtualKey: 0x0C, keyDown: true) {
            down.flags = [.maskCommand, .maskControl]
            postTagged(down)
        }
        if let up = CGEvent(keyboardEventSource: nil, virtualKey: 0x0C, keyDown: false) {
            up.flags = [.maskCommand, .maskControl]
            postTagged(up)
        }
    }

    func postTagged(_ ev: CGEvent) {
        ev.setIntegerValueField(.eventSourceUserData, value: VirtualDisplayMath.injectedEventUserDataTag)
        ev.post(tap: .cghidEventTap)
    }

    private func postTaggedUnicode(_ ev: CGEvent) {
        ev.setIntegerValueField(.eventSourceUserData, value: VirtualDisplayMath.injectedUnicodeEventUserDataTag)
        ev.post(tap: .cghidEventTap)
    }

    private func rebuildModifierFlagsLocked(keepingAlphaShiftFrom _: CGEventFlags) {
        var rebuilt: CGEventFlags = activeModifierFlags.contains(.maskAlphaShift) ? [.maskAlphaShift] : []
        for kc in heldModifierKeyCodes {
            if let f = modifierFlagForMacKey(kc) {
                rebuilt.insert(f)
            }
        }
        activeModifierFlags = rebuilt
    }

    private func modifierFlagForMacKey(_ macKey: UInt16) -> CGEventFlags? {
        switch macKey {
        case 0x38, 0x3C: return .maskShift
        case 0x3B, 0x3E: return .maskControl
        case 0x3A, 0x3D: return .maskAlternate
        case 0x37, 0x36: return .maskCommand
        case 0x39: return .maskAlphaShift
        default: return nil
        }
    }

    private func mapPoint(geometry: DisplayGeometryInfo, x: UInt16, y: UInt16) -> CGPoint {
        let mapped = DisplayMath.mapStreamPointToDisplayPoint(
            x: x,
            y: y,
            streamW: geometry.streamWidth,
            streamH: geometry.streamHeight,
            displayOriginX: Double(geometry.boundsPts.origin.x),
            displayOriginY: Double(geometry.boundsPts.origin.y),
            displayWidthPts: Double(geometry.boundsPts.size.width),
            displayHeightPts: Double(geometry.boundsPts.size.height)
        )
        return CGPoint(x: mapped.x, y: mapped.y)
    }
}
