import Foundation

public enum ViewerKeyDownRouting: Equatable, Sendable {
    case hardwareScancode(WinScancode)
    case directTextInput(String)
    case macInputMethod
}

/// Bidirectional Carbon virtual keycode (`kVK_*`) <-> Windows hardware scancode conversion
/// and modifier state helpers for `ldq-remote-viewer`.
public enum ViewerKeymap {
    /// Carbon virtual keycodes for modifier keys and their wire scancode + mask bits.
    public struct ModifierKeyDescriptor: Equatable, Sendable {
        public let macKeyCode: UInt16
        public let flagBit: UInt64
        public let scancode: WinScancode

        public init(macKeyCode: UInt16, flagBit: UInt64, scancode: WinScancode) {
            self.macKeyCode = macKeyCode
            self.flagBit = flagBit
            self.scancode = scancode
        }
    }

    // Standard NSEvent.ModifierFlags / CGEventFlags raw bitmasks matching AppKit/CoreGraphics headers.
    public static let capsLockMask: UInt64 = 1 << 16
    public static let shiftMask: UInt64 = 1 << 17
    public static let controlMask: UInt64 = 1 << 18
    public static let optionMask: UInt64 = 1 << 19
    public static let commandMask: UInt64 = 1 << 20

    // Device-dependent left/right raw flags in NX_DEVICEL* / CGEventFlags (matches macOS IOKit).
    public static let devLeftCtrlMask: UInt64 = 0x0000_0001
    public static let devLeftShiftMask: UInt64 = 0x0000_0002
    public static let devRightShiftMask: UInt64 = 0x0000_0004
    public static let devLeftCmdMask: UInt64 = 0x0000_0008
    public static let devRightCmdMask: UInt64 = 0x0000_0010
    public static let devLeftOptMask: UInt64 = 0x0000_0020
    public static let devRightOptMask: UInt64 = 0x0000_0040
    public static let devRightCtrlMask: UInt64 = 0x0000_2000

    public static let modifierDescriptors: [ModifierKeyDescriptor] = [
        ModifierKeyDescriptor(macKeyCode: 0x38, flagBit: shiftMask, scancode: WinScancode(code: 0x2A, extended: false)),   // LShift
        ModifierKeyDescriptor(macKeyCode: 0x3C, flagBit: shiftMask, scancode: WinScancode(code: 0x36, extended: false)),   // RShift
        ModifierKeyDescriptor(macKeyCode: 0x3B, flagBit: controlMask, scancode: WinScancode(code: 0x1D, extended: false)), // LCtrl
        ModifierKeyDescriptor(macKeyCode: 0x3E, flagBit: controlMask, scancode: WinScancode(code: 0x1D, extended: true)),  // RCtrl
        ModifierKeyDescriptor(macKeyCode: 0x3A, flagBit: optionMask, scancode: WinScancode(code: 0x38, extended: false)),  // LOption -> LAlt
        ModifierKeyDescriptor(macKeyCode: 0x3D, flagBit: optionMask, scancode: WinScancode(code: 0x38, extended: true)),   // ROption -> RAlt
        ModifierKeyDescriptor(macKeyCode: 0x37, flagBit: commandMask, scancode: WinScancode(code: 0x5B, extended: true)),  // LCommand -> LWin
        ModifierKeyDescriptor(macKeyCode: 0x36, flagBit: commandMask, scancode: WinScancode(code: 0x5C, extended: true)),  // RCommand -> RWin
        ModifierKeyDescriptor(macKeyCode: 0x39, flagBit: capsLockMask, scancode: WinScancode(code: 0x3A, extended: false)), // CapsLock
    ]

    private static let modifierDeviceMaskByKeyCode: [UInt16: UInt64] = [
        0x38: devLeftShiftMask,
        0x3C: devRightShiftMask,
        0x3B: devLeftCtrlMask,
        0x3E: devRightCtrlMask,
        0x3A: devLeftOptMask,
        0x3D: devRightOptMask,
        0x37: devLeftCmdMask,
        0x36: devRightCmdMask,
    ]

    private static let modifierDevicePairMaskByKeyCode: [UInt16: UInt64] = [
        0x38: devLeftShiftMask | devRightShiftMask,
        0x3C: devLeftShiftMask | devRightShiftMask,
        0x3B: devLeftCtrlMask | devRightCtrlMask,
        0x3E: devLeftCtrlMask | devRightCtrlMask,
        0x3A: devLeftOptMask | devRightOptMask,
        0x3D: devLeftOptMask | devRightOptMask,
        0x37: devLeftCmdMask | devRightCmdMask,
        0x36: devLeftCmdMask | devRightCmdMask,
    ]

    private static let modifierAggMaskByKeyCode: [UInt16: UInt64] = [
        0x38: shiftMask,
        0x3C: shiftMask,
        0x3B: controlMask,
        0x3E: controlMask,
        0x3A: optionMask,
        0x3D: optionMask,
        0x37: commandMask,
        0x36: commandMask,
        0x39: capsLockMask,
    ]

    /// Reverse lookup table from Carbon virtual keyCode to Windows AT scancode.
    public static let macToWinTable: [UInt16: WinScancode] = {
        var rev: [UInt16: WinScancode] = [:]
        // Sort deterministically first so repeated mappings settle cleanly before overrides.
        let sortedEntries = MacKeymap.winToMacTable.sorted { a, b in
            if a.key.extended != b.key.extended {
                return !a.key.extended && b.key.extended
            }
            return a.key.code < b.key.code
        }
        for (win, mac) in sortedEntries where rev[mac] == nil {
            rev[mac] = win
        }
        // Explicit disambiguation & Mac-specific keys not ambiguous in winToMacTable.
        rev[0x24] = WinScancode(code: 0x1C, extended: false) // Return
        rev[0x4C] = WinScancode(code: 0x1C, extended: true)  // Keypad Enter
        rev[0x33] = WinScancode(code: 0x0E, extended: false) // Delete (Backspace)
        rev[0x75] = WinScancode(code: 0x53, extended: true)  // Forward Delete
        rev[0x37] = WinScancode(code: 0x5B, extended: true)  // LCommand -> LWin
        rev[0x36] = WinScancode(code: 0x5C, extended: true)  // RCommand -> RWin
        rev[0x38] = WinScancode(code: 0x2A, extended: false) // LShift
        rev[0x3C] = WinScancode(code: 0x36, extended: false) // RShift
        rev[0x3A] = WinScancode(code: 0x38, extended: false) // LOption -> LAlt
        rev[0x3D] = WinScancode(code: 0x38, extended: true)  // ROption -> RAlt
        rev[0x3B] = WinScancode(code: 0x1D, extended: false) // LCtrl
        rev[0x3E] = WinScancode(code: 0x1D, extended: true)  // RCtrl
        rev[0x39] = WinScancode(code: 0x3A, extended: false) // CapsLock
        rev[0x6E] = WinScancode(code: 0x5D, extended: true)  // Context Menu
        rev[0x51] = WinScancode(code: 0x59, extended: false) // Keypad '='
        rev[0x41] = WinScancode(code: 0x53, extended: false) // Keypad '.'
        rev[0x4B] = WinScancode(code: 0x35, extended: true)  // Keypad '/'
        rev[0x43] = WinScancode(code: 0x37, extended: false) // Keypad '*'
        rev[0x4E] = WinScancode(code: 0x4A, extended: false) // Keypad '-'
        rev[0x45] = WinScancode(code: 0x4E, extended: false) // Keypad '+'
        return rev
    }()

    /// Maps a local macOS Carbon virtual keyCode to a remote Windows AT scancode.
    /// When `swapCmdCtrl` is true (useful on macOS -> Windows hosts), physical Command acts as Ctrl
    /// and physical Control acts as Win.
    public static func macKeyCodeToWindowsScancode(
        keyCode: UInt16,
        swapCmdCtrl: Bool = false
    ) -> WinScancode? {
        if swapCmdCtrl {
            switch keyCode {
            case 0x37: return WinScancode(code: 0x1D, extended: false) // LCommand -> LCtrl
            case 0x36: return WinScancode(code: 0x1D, extended: true)  // RCommand -> RCtrl
            case 0x3B: return WinScancode(code: 0x5B, extended: true)  // LControl -> LWin
            case 0x3E: return WinScancode(code: 0x5C, extended: true)  // RControl -> RWin
            default: break
            }
        }
        return macToWinTable[keyCode]
    }

    /// Determines whether an `NSEvent.flagsChanged` transition for `keyCode` represents key-down or key-up
    /// using device-specific left/right flags when available and falling back to aggregate modifier bits.
    public static func modifierKeyIsDown(keyCode: UInt16, modifierFlagsRawValue flags: UInt64) -> Bool? {
        if keyCode == 0x39 {
            return (flags & capsLockMask) != 0
        }
        guard let agg = modifierAggMaskByKeyCode[keyCode] else {
            return nil
        }
        if let devMask = modifierDeviceMaskByKeyCode[keyCode],
           let pairMask = modifierDevicePairMaskByKeyCode[keyCode],
           (flags & pairMask) != 0 {
            return (flags & devMask) != 0
        }
        return (flags & agg) != 0
    }

    /// Classifies an incoming macOS `keyDown` event for `RemoteCanvasView` into hardware scancode,
    /// direct UTF-8 text pass-through (`MSG_TEXT_INPUT`), or local macOS IME handling.
    public static func classifyKeyDown(
        keyCode: UInt16,
        characters: String,
        hasHotkeyModifier: Bool,
        hasShiftModifier: Bool,
        hasCapsLockModifier: Bool,
        isNonTextControlKey: Bool,
        hasMarkedText: Bool,
        isPlainAsciiSource: Bool,
        keyboardLayoutID: String?,
        isTaggedSyntheticUnicode: Bool,
        swapCmdCtrl: Bool = false
    ) -> ViewerKeyDownRouting {
        let scOpt = macKeyCodeToWindowsScancode(keyCode: keyCode, swapCmdCtrl: swapCmdCtrl)

        if hasHotkeyModifier {
            if let sc = scOpt {
                return .hardwareScancode(sc)
            }
            return .macInputMethod
        }

        if hasMarkedText {
            return .macInputMethod
        }

        if isNonTextControlKey {
            if let sc = scOpt {
                return .hardwareScancode(sc)
            }
            return .macInputMethod
        }

        if isTaggedSyntheticUnicode, !hasMarkedText, !characters.isEmpty {
            return .directTextInput(characters)
        }

        if !hasMarkedText, isPlainAsciiSource, !characters.isEmpty,
           isSyntheticUnicodeMismatch(
               keyCode: keyCode,
               characters: characters,
               hasShiftModifier: hasShiftModifier,
               hasCapsLockModifier: hasCapsLockModifier,
               keyboardLayoutID: keyboardLayoutID,
               mappedScancode: scOpt
           ) {
            return .directTextInput(characters)
        }

        if !hasMarkedText, isPlainAsciiSource, let sc = scOpt {
            return .hardwareScancode(sc)
        }

        return .macInputMethod
    }

    public static func isNumpadDigitOrDecimalScancode(_ scancode: WinScancode) -> Bool {
        guard !scancode.extended else { return false }
        switch scancode.code {
        case 0x47...0x49, 0x4B...0x4D, 0x4F...0x53:
            return true
        default:
            return false
        }
    }

    private static func isNumpadKeyCode(_ keyCode: UInt16) -> Bool {
        switch keyCode {
        case 0x41, 0x43, 0x45, 0x47, 0x4B, 0x4C, 0x4E, 0x51, 0x52...0x59, 0x5B, 0x5C:
            return true
        default:
            return false
        }
    }

    private static func isSyntheticUnicodeMismatch(
        keyCode: UInt16,
        characters: String,
        hasShiftModifier: Bool,
        hasCapsLockModifier: Bool,
        keyboardLayoutID: String?,
        mappedScancode: WinScancode?
    ) -> Bool {
        if mappedScancode == nil {
            return true
        }
        if characters.count > 1 {
            return true
        }
        guard let ch = characters.first else {
            return false
        }
        if isNumpadKeyCode(keyCode), ch.isASCII {
            return false
        }
        // Apple maps hardware function keys (e.g. F4 = U+F707, Clear, etc.) into the Unicode PUA 0xF700..0xF8FF.
        if ch.unicodeScalars.allSatisfy({ $0.value < 0x20 || $0.value == 0x7F || (0xF700...0xF8FF).contains($0.value) }) {
            return false
        }
        if keyboardLayoutID == "com.apple.keylayout.ABC" || keyboardLayoutID == "com.apple.keylayout.US" {
            guard let expectedStroke = MacKeymap.asciiCharToMacKeyStroke(ch) else {
                return true
            }
            let isAsciiLetter = (ch >= "a" && ch <= "z") || (ch >= "A" && ch <= "Z")
            let effectiveShift = isAsciiLetter ? (hasShiftModifier != hasCapsLockModifier) : hasShiftModifier
            if expectedStroke.keyCode != keyCode || expectedStroke.needShift != effectiveShift {
                return true
            }
        }
        return false
    }
}
