import AppKit
import ApplicationServices
import Carbon
import CoreGraphics
import Foundation
import LdqStreamerCore

final class UnlockManager {
    private let lock = NSLock()
    private var dispatched = false

    func dispatchOnce(
        passwordData: Data,
        sessionMode: StreamSessionMode,
        loginUser: String?,
        input: InputInjector,
        initialDelayMs: UInt32 = 120
    ) {
        var bytes = [UInt8](passwordData)
        while let last = bytes.last, last == 0 {
            bytes.removeLast()
        }
        guard !bytes.isEmpty, bytes.count <= 512 else {
            Self.wipeBytes(&bytes)
            return
        }

        lock.lock()
        if dispatched {
            lock.unlock()
            Self.wipeBytes(&bytes)
            return
        }
        dispatched = true
        lock.unlock()

        let thread = Thread {
            defer { Self.wipeBytes(&bytes) }
            Self.attemptUnlock(
                passwordBytes: &bytes,
                sessionMode: sessionMode,
                loginUser: loginUser,
                input: input,
                initialDelayMs: initialDelayMs
            )
        }
        thread.name = "ldq-mac-auto-unlock"
        thread.start()
    }

    private static func wipeBytes(_ bytes: inout [UInt8]) {
        for idx in bytes.indices {
            bytes[idx] = 0
        }
        bytes.removeAll(keepingCapacity: false)
    }

    private static func attemptUnlock(
        passwordBytes: inout [UInt8],
        sessionMode: StreamSessionMode,
        loginUser: String?,
        input: InputInjector,
        initialDelayMs: UInt32
    ) {
        if initialDelayMs > 0 {
            usleep(useconds_t(initialDelayMs) * 1000)
        }

        let initialSnap = SessionState.current(mode: sessionMode)
        if !initialSnap.isLockedOrPreLogin {
            fputs("[auth] desktop already unlocked, skipping password entry\n", stdout)
            fflush(stdout)
            return
        }

        DisplayPowerGuard.wakeDisplay()
        usleep(180_000)
        input.nudgePrimaryPointerOnce()
        usleep(120_000)

        let afterWakeSnap = SessionState.current(mode: sessionMode)
        if !afterWakeSnap.isLockedOrPreLogin {
            fputs("[auth] desktop unlocked after display wake, skipping password entry\n", stdout)
            fflush(stdout)
            return
        }

        guard let password = String(bytes: passwordBytes, encoding: .utf8), !password.isEmpty else {
            return
        }

        let prevInputSource = switchToASCIILayoutOnMain(restore: nil)
        defer {
            if sessionMode == .aqua, let prevInputSource {
                _ = switchToASCIILayoutOnMain(restore: prevInputSource)
            }
        }

        // Release potentially held modifiers before typing.
        input.releaseStandardModifiers()
        usleep(20_000)

        // Ensure CapsLock is off so ANSI Shift logic matches physical uppercase/lowercase strictly.
        if CGEventSource.flagsState(.hidSystemState).contains(.maskAlphaShift) {
            input.pressKey(keyCode: 0x39, flags: [], holdUs: 20_000) // kVK_CapsLock
            usleep(40_000)
        }

        let cleanUser = (loginUser ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let targetUser = cleanUser.isEmpty ? (afterWakeSnap.userName ?? "") : cleanUser
        prepareLoginOrLockFocus(input: input, targetUser: targetUser, isPreLogin: !afterWakeSnap.isLoginDone)

        let recheckSnap = SessionState.current(mode: sessionMode)
        if !recheckSnap.isLockedOrPreLogin {
            fputs("[auth] desktop unlocked before typing, aborting password entry\n", stdout)
            fflush(stdout)
            return
        }

        // Select-all + Backspace clears any stray character inside the password field cleanly.
        input.pressKey(keyCode: 0x00, flags: .maskCommand, holdUs: 18_000) // Cmd+A
        usleep(35_000)
        input.pressKey(keyCode: 0x33, flags: [], holdUs: 18_000) // Backspace
        usleep(60_000)

        for ch in password {
            if let stroke = MacKeymap.asciiCharToMacKeyStroke(ch) {
                input.pressAnsiStroke(stroke, holdUs: 14_000)
                usleep(18_000)
            } else {
                input.injectUnicodeText(String(ch))
                usleep(22_000)
            }
        }

        usleep(120_000)
        input.pressKey(keyCode: 0x24, flags: [], holdUs: 25_000) // Return
        fputs("[auth] submitted macOS unlock credentials (mode=\(sessionMode.rawValue))\n", stdout)
        fflush(stdout)

        for step in 1...25 {
            usleep(100_000)
            let snap = SessionState.current(mode: sessionMode)
            if !snap.isLockedOrPreLogin {
                fputs("[auth] unlock confirmed on macOS desktop (\(step * 100)ms)\n", stdout)
                fflush(stdout)
                break
            }
        }
    }

    private static func switchToASCIILayoutOnMain(restore: TISInputSource?) -> TISInputSource? {
        var result: TISInputSource?
        let work = {
            if let restore {
                TISSelectInputSource(restore)
                return
            }
            if let cur = TISCopyCurrentKeyboardInputSource()?.takeRetainedValue() {
                result = cur
            }
            if let ascii = TISCopyCurrentASCIICapableKeyboardInputSource()?.takeRetainedValue() {
                TISSelectInputSource(ascii)
            }
        }
        if Thread.isMainThread {
            work()
        } else {
            DispatchQueue.main.sync(execute: work)
        }
        return result
    }

    private struct LoginUIProbeResult {
        var usernameField: AXUIElement?
        var passwordField: AXUIElement?
        var userTileButton: AXUIElement?
    }

    private static func prepareLoginOrLockFocus(input: InputInjector, targetUser: String, isPreLogin: Bool) {
        guard AXIsProcessTrusted() else {
            return
        }
        var probe = probeLoginUI(targetUser: targetUser)
        if probe.passwordField == nil && !targetUser.isEmpty, let tile = probe.userTileButton {
            if let center = elementCenter(tile) {
                input.clickPointPts(center)
            } else {
                AXUIElementPerformAction(tile, kAXPressAction as CFString)
            }
            usleep(450_000)
            probe = probeLoginUI(targetUser: targetUser)
        }

        if isPreLogin, let userField = probe.usernameField, probe.passwordField != nil, !targetUser.isEmpty {
            focusOrClick(userField, input: input)
            usleep(60_000)
            input.pressKey(keyCode: 0x00, flags: .maskCommand, holdUs: 18_000)
            usleep(30_000)
            input.pressKey(keyCode: 0x33, flags: [], holdUs: 18_000)
            usleep(40_000)
            for ch in targetUser {
                if let stroke = MacKeymap.asciiCharToMacKeyStroke(ch) {
                    input.pressAnsiStroke(stroke, holdUs: 12_000)
                    usleep(14_000)
                } else {
                    input.injectUnicodeText(String(ch))
                    usleep(18_000)
                }
            }
            usleep(50_000)
            input.pressKey(keyCode: 0x30, flags: [], holdUs: 15_000) // Tab to password
            usleep(80_000)
        }

        if let pwField = probe.passwordField {
            focusOrClick(pwField, input: input)
            usleep(60_000)
        }
    }

    private static func focusOrClick(_ element: AXUIElement, input: InputInjector) {
        AXUIElementSetAttributeValue(element, kAXFocusedAttribute as CFString, kCFBooleanTrue)
        if let center = elementCenter(element) {
            input.clickPointPts(center)
        }
    }

    private static func elementCenter(_ element: AXUIElement) -> CGPoint? {
        var posRef: CFTypeRef?
        var sizeRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, kAXPositionAttribute as CFString, &posRef) == .success,
              AXUIElementCopyAttributeValue(element, kAXSizeAttribute as CFString, &sizeRef) == .success,
              let posAX = posRef, let sizeAX = sizeRef
        else {
            return nil
        }
        var pt = CGPoint.zero
        var sz = CGSize.zero
        AXValueGetValue(posAX as! AXValue, .cgPoint, &pt)
        AXValueGetValue(sizeAX as! AXValue, .cgSize, &sz)
        guard sz.width > 1 && sz.height > 1 else {
            return nil
        }
        return CGPoint(x: pt.x + sz.width / 2.0, y: pt.y + sz.height / 2.0)
    }

    private static func probeLoginUI(targetUser: String) -> LoginUIProbeResult {
        var res = LoginUIProbeResult()
        let bundleIDs = ["com.apple.loginwindow", "com.apple.SecurityAgent"]
        let lowerUser = targetUser.lowercased()

        for bid in bundleIDs {
            for app in NSRunningApplication.runningApplications(withBundleIdentifier: bid) {
                let rootEl = AXUIElementCreateApplication(app.processIdentifier)
                var winRef: CFTypeRef?
                guard AXUIElementCopyAttributeValue(rootEl, kAXWindowsAttribute as CFString, &winRef) == .success,
                      let windows = winRef as? [AXUIElement]
                else {
                    continue
                }
                var visited = 0
                for win in windows {
                    walkAXTree(win, depth: 0, visited: &visited, lowerTargetUser: lowerUser, result: &res)
                }
                if res.passwordField != nil {
                    return res
                }
            }
        }
        return res
    }

    private static func walkAXTree(
        _ element: AXUIElement,
        depth: Int,
        visited: inout Int,
        lowerTargetUser: String,
        result: inout LoginUIProbeResult
    ) {
        if depth > 12 || visited >= 300 {
            return
        }
        visited += 1

        var roleRef: CFTypeRef?
        var subroleRef: CFTypeRef?
        _ = AXUIElementCopyAttributeValue(element, kAXRoleAttribute as CFString, &roleRef)
        _ = AXUIElementCopyAttributeValue(element, kAXSubroleAttribute as CFString, &subroleRef)
        let role = (roleRef as? String) ?? ""
        let subrole = (subroleRef as? String) ?? ""

        if subrole == (kAXSecureTextFieldSubrole as String) || subrole == "AXSecureTextField" {
            if result.passwordField == nil {
                result.passwordField = element
            }
        } else if role == (kAXTextFieldRole as String) {
            if result.usernameField == nil {
                result.usernameField = element
            }
        } else if role == (kAXButtonRole as String), !lowerTargetUser.isEmpty, result.userTileButton == nil {
            var titleRef: CFTypeRef?
            var descRef: CFTypeRef?
            _ = AXUIElementCopyAttributeValue(element, kAXTitleAttribute as CFString, &titleRef)
            _ = AXUIElementCopyAttributeValue(element, kAXDescriptionAttribute as CFString, &descRef)
            let title = ((titleRef as? String) ?? "").lowercased()
            let desc = ((descRef as? String) ?? "").lowercased()
            if title == lowerTargetUser || desc == lowerTargetUser || title.contains(lowerTargetUser) {
                result.userTileButton = element
            }
        }

        var childrenRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, kAXChildrenAttribute as CFString, &childrenRef) == .success,
              let children = childrenRef as? [AXUIElement]
        else {
            return
        }
        for child in children {
            walkAXTree(child, depth: depth + 1, visited: &visited, lowerTargetUser: lowerTargetUser, result: &result)
            if result.passwordField != nil && result.usernameField != nil {
                return
            }
        }
    }
}
