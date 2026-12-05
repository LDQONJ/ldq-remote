import CoreGraphics
import Foundation
import IOKit
import IOKit.pwr_mgt

enum StreamSessionMode: String, Sendable {
    case aqua
    case loginWindow = "loginwindow"
}

struct MacSessionSnapshot: Sendable {
    let isLoginDone: Bool
    let isScreenLocked: Bool
    let onConsole: Bool
    let userName: String?
    let userID: UInt32?

    var isLockedOrPreLogin: Bool {
        !isLoginDone || isScreenLocked
    }
}

enum SessionState {
    static func current(mode: StreamSessionMode = .aqua) -> MacSessionSnapshot {
        guard let dict = CGSessionCopyCurrentDictionary() as? [String: Any] else {
            let preLogin = (mode == .loginWindow)
            return MacSessionSnapshot(
                isLoginDone: !preLogin,
                isScreenLocked: preLogin,
                onConsole: true,
                userName: nil,
                userID: nil
            )
        }

        let loginDoneRaw = parseBoolValue(dict[kCGSessionLoginDoneKey as String]) ?? (mode != .loginWindow)
        let loginDone = (mode == .loginWindow) ? false : loginDoneRaw
        let locked = parseBoolValue(dict["CGSSessionScreenIsLocked"]) ?? false
        let onConsole = parseBoolValue(dict[kCGSessionOnConsoleKey as String]) ?? true
        let userName = dict[kCGSessionUserNameKey as String] as? String
        let userID = (dict[kCGSessionUserIDKey as String] as? NSNumber)?.uint32Value

        return MacSessionSnapshot(
            isLoginDone: loginDone,
            isScreenLocked: locked,
            onConsole: onConsole,
            userName: userName,
            userID: userID
        )
    }

    private static func parseBoolValue(_ raw: Any?) -> Bool? {
        if let b = raw as? Bool {
            return b
        }
        if let n = raw as? NSNumber {
            return n.intValue != 0
        }
        return nil
    }
}

final class DisplayPowerGuard {
    private let lock = NSLock()
    private var preventSleepAssertionID: IOPMAssertionID = 0
    private var hasPreventSleepAssertion = false

    deinit {
        endKeepAwake()
    }

    static func wakeDisplay() {
        var activityID: IOPMAssertionID = 0
        _ = IOPMAssertionDeclareUserActivity(
            "LDQ Remote Desktop Session" as CFString,
            kIOPMUserActiveLocal,
            &activityID
        )
    }

    func beginKeepAwake() {
        Self.wakeDisplay()
        lock.lock()
        defer { lock.unlock() }
        if hasPreventSleepAssertion {
            return
        }
        var aid: IOPMAssertionID = 0
        let status = IOPMAssertionCreateWithName(
            kIOPMAssertionTypePreventUserIdleDisplaySleep as CFString,
            IOPMAssertionLevel(kIOPMAssertionLevelOn),
            "LDQ Remote Desktop Active Stream" as CFString,
            &aid
        )
        if status == kIOReturnSuccess {
            preventSleepAssertionID = aid
            hasPreventSleepAssertion = true
        }
    }

    func endKeepAwake() {
        lock.lock()
        let active = hasPreventSleepAssertion
        let aid = preventSleepAssertionID
        hasPreventSleepAssertion = false
        preventSleepAssertionID = 0
        lock.unlock()

        if active {
            IOPMAssertionRelease(aid)
        }
    }
}
