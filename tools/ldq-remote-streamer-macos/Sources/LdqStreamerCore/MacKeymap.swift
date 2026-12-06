import Foundation

public struct WinScancode: Hashable, Sendable {
    public let code: UInt16
    public let extended: Bool

    public init(code: UInt16, extended: Bool) {
        self.code = code
        self.extended = extended
    }
}

public struct MacAnsiKeyStroke: Equatable, Sendable {
    public let keyCode: UInt16
    public let needShift: Bool

    public init(keyCode: UInt16, needShift: Bool) {
        self.keyCode = keyCode
        self.needShift = needShift
    }
}

public enum MacTextInjectionOp: Equatable, Sendable {
    case controlKey(UInt16)
    case unicodeChunk(utf16: [UInt16], virtualKey: UInt16, needShift: Bool)
}

public enum MacKeymap {
    // Keep 1:1 parity with tools/ldq-remote-service/keymap_macos.go (Carbon HIToolbox ANSI kVK_*).
    public static let winToMacTable: [WinScancode: UInt16] = [
        // Letters
        WinScancode(code: 0x1E, extended: false): 0x00, // A
        WinScancode(code: 0x1F, extended: false): 0x01, // S
        WinScancode(code: 0x20, extended: false): 0x02, // D
        WinScancode(code: 0x21, extended: false): 0x03, // F
        WinScancode(code: 0x23, extended: false): 0x04, // H
        WinScancode(code: 0x22, extended: false): 0x05, // G
        WinScancode(code: 0x2C, extended: false): 0x06, // Z
        WinScancode(code: 0x2D, extended: false): 0x07, // X
        WinScancode(code: 0x2E, extended: false): 0x08, // C
        WinScancode(code: 0x2F, extended: false): 0x09, // V
        WinScancode(code: 0x30, extended: false): 0x0B, // B
        WinScancode(code: 0x10, extended: false): 0x0C, // Q
        WinScancode(code: 0x11, extended: false): 0x0D, // W
        WinScancode(code: 0x12, extended: false): 0x0E, // E
        WinScancode(code: 0x13, extended: false): 0x0F, // R
        WinScancode(code: 0x15, extended: false): 0x10, // Y
        WinScancode(code: 0x14, extended: false): 0x11, // T
        WinScancode(code: 0x18, extended: false): 0x1F, // O
        WinScancode(code: 0x16, extended: false): 0x20, // U
        WinScancode(code: 0x17, extended: false): 0x22, // I
        WinScancode(code: 0x19, extended: false): 0x23, // P
        WinScancode(code: 0x26, extended: false): 0x25, // L
        WinScancode(code: 0x24, extended: false): 0x26, // J
        WinScancode(code: 0x25, extended: false): 0x28, // K
        WinScancode(code: 0x31, extended: false): 0x2D, // N
        WinScancode(code: 0x32, extended: false): 0x2E, // M

        // Top-row digits and symbols
        WinScancode(code: 0x02, extended: false): 0x12, // 1
        WinScancode(code: 0x03, extended: false): 0x13, // 2
        WinScancode(code: 0x04, extended: false): 0x14, // 3
        WinScancode(code: 0x05, extended: false): 0x15, // 4
        WinScancode(code: 0x07, extended: false): 0x16, // 6
        WinScancode(code: 0x06, extended: false): 0x17, // 5
        WinScancode(code: 0x0D, extended: false): 0x18, // =
        WinScancode(code: 0x0A, extended: false): 0x19, // 9
        WinScancode(code: 0x08, extended: false): 0x1A, // 7
        WinScancode(code: 0x0C, extended: false): 0x1B, // -
        WinScancode(code: 0x09, extended: false): 0x1C, // 8
        WinScancode(code: 0x0B, extended: false): 0x1D, // 0

        // Punctuation and control keys
        WinScancode(code: 0x1B, extended: false): 0x1E, // ]
        WinScancode(code: 0x1A, extended: false): 0x21, // [
        WinScancode(code: 0x1C, extended: false): 0x24, // Return
        WinScancode(code: 0x28, extended: false): 0x27, // '
        WinScancode(code: 0x27, extended: false): 0x29, // ;
        WinScancode(code: 0x2B, extended: false): 0x2A, // \
        WinScancode(code: 0x33, extended: false): 0x2B, // ,
        WinScancode(code: 0x35, extended: false): 0x2C, // /
        WinScancode(code: 0x34, extended: false): 0x2F, // .
        WinScancode(code: 0x0F, extended: false): 0x30, // Tab
        WinScancode(code: 0x39, extended: false): 0x31, // Space
        WinScancode(code: 0x29, extended: false): 0x32, // `
        WinScancode(code: 0x0E, extended: false): 0x33, // Backspace (kVK_Delete)
        WinScancode(code: 0x01, extended: false): 0x35, // Escape

        // Non-swapped physical modifiers
        WinScancode(code: 0x2A, extended: false): 0x38, // Left Shift
        WinScancode(code: 0x3A, extended: false): 0x39, // CapsLock
        WinScancode(code: 0x38, extended: false): 0x3A, // Left Alt / Option
        WinScancode(code: 0x36, extended: false): 0x3C, // Right Shift
        WinScancode(code: 0x38, extended: true): 0x3D,  // Right Alt / Option
        WinScancode(code: 0x5B, extended: true): 0x37,  // Left Win / Command
        WinScancode(code: 0x5C, extended: true): 0x36,  // Right Win / Command
        WinScancode(code: 0x1D, extended: false): 0x3B, // Left Ctrl
        WinScancode(code: 0x1D, extended: true): 0x3E,  // Right Ctrl

        // Keypad
        WinScancode(code: 0x53, extended: false): 0x41, // Keypad .
        WinScancode(code: 0x37, extended: false): 0x43, // Keypad *
        WinScancode(code: 0x4E, extended: false): 0x45, // Keypad +
        WinScancode(code: 0x45, extended: false): 0x47, // NumLock / Keypad Clear
        WinScancode(code: 0x35, extended: true): 0x4B,  // Keypad /
        WinScancode(code: 0x1C, extended: true): 0x4C,  // Keypad Enter
        WinScancode(code: 0x4A, extended: false): 0x4E, // Keypad -
        WinScancode(code: 0x59, extended: false): 0x51, // Keypad =
        WinScancode(code: 0x52, extended: false): 0x52, // Keypad 0
        WinScancode(code: 0x4F, extended: false): 0x53, // Keypad 1
        WinScancode(code: 0x50, extended: false): 0x54, // Keypad 2
        WinScancode(code: 0x51, extended: false): 0x55, // Keypad 3
        WinScancode(code: 0x4B, extended: false): 0x56, // Keypad 4
        WinScancode(code: 0x4C, extended: false): 0x57, // Keypad 5
        WinScancode(code: 0x4D, extended: false): 0x58, // Keypad 6
        WinScancode(code: 0x47, extended: false): 0x59, // Keypad 7
        WinScancode(code: 0x48, extended: false): 0x5B, // Keypad 8
        WinScancode(code: 0x49, extended: false): 0x5C, // Keypad 9

        // ISO, JIS & Context Menu
        WinScancode(code: 0x56, extended: false): 0x0A, // ISO Section / OEM 102
        WinScancode(code: 0x5D, extended: true): 0x6E,  // Context Menu
        WinScancode(code: 0x7D, extended: false): 0x5D, // JIS Yen
        WinScancode(code: 0x73, extended: false): 0x5E, // JIS Underscore
        WinScancode(code: 0x7E, extended: false): 0x5F, // JIS Keypad Comma

        // Function keys
        WinScancode(code: 0x3F, extended: false): 0x60, // F5
        WinScancode(code: 0x40, extended: false): 0x61, // F6
        WinScancode(code: 0x41, extended: false): 0x62, // F7
        WinScancode(code: 0x3D, extended: false): 0x63, // F3
        WinScancode(code: 0x42, extended: false): 0x64, // F8
        WinScancode(code: 0x43, extended: false): 0x65, // F9
        WinScancode(code: 0x57, extended: false): 0x67, // F11
        WinScancode(code: 0x44, extended: false): 0x6D, // F10
        WinScancode(code: 0x58, extended: false): 0x6F, // F12
        WinScancode(code: 0x3E, extended: false): 0x76, // F4
        WinScancode(code: 0x3C, extended: false): 0x78, // F2
        WinScancode(code: 0x3B, extended: false): 0x7A, // F1
        WinScancode(code: 0x64, extended: false): 0x69, // F13
        WinScancode(code: 0x65, extended: false): 0x6B, // F14
        WinScancode(code: 0x66, extended: false): 0x71, // F15
        WinScancode(code: 0x67, extended: false): 0x6A, // F16
        WinScancode(code: 0x68, extended: false): 0x40, // F17
        WinScancode(code: 0x69, extended: false): 0x4F, // F18
        WinScancode(code: 0x6A, extended: false): 0x50, // F19
        WinScancode(code: 0x6B, extended: false): 0x5A, // F20

        // Navigation cluster
        WinScancode(code: 0x52, extended: true): 0x72, // Insert / Help
        WinScancode(code: 0x47, extended: true): 0x73, // Home
        WinScancode(code: 0x49, extended: true): 0x74, // PageUp
        WinScancode(code: 0x53, extended: true): 0x75, // Forward Delete
        WinScancode(code: 0x4F, extended: true): 0x77, // End
        WinScancode(code: 0x51, extended: true): 0x79, // PageDown
        WinScancode(code: 0x4B, extended: true): 0x7B, // LeftArrow
        WinScancode(code: 0x4D, extended: true): 0x7C, // RightArrow
        WinScancode(code: 0x50, extended: true): 0x7D, // DownArrow
        WinScancode(code: 0x48, extended: true): 0x7E, // UpArrow
    ]

    public static func windowsScancodeToMacKeyCode(code: UInt16, extended: Bool, swapCmdCtrl: Bool = false) -> UInt16? {
        if swapCmdCtrl {
            if code == 0x1D && !extended { return 0x37 } // LCtrl -> LCommand
            if code == 0x1D && extended { return 0x36 }  // RCtrl -> RCommand
            if code == 0x5B && extended { return 0x3B }  // LWin -> LCtrl
            if code == 0x5C && extended { return 0x3E }  // RWin -> RCtrl
        }
        return winToMacTable[WinScancode(code: code, extended: extended)]
    }

    private static let asciiToMacAnsiTable: [Character: MacAnsiKeyStroke] = [
        // Letters (lower)
        "a": MacAnsiKeyStroke(keyCode: 0x00, needShift: false),
        "b": MacAnsiKeyStroke(keyCode: 0x0B, needShift: false),
        "c": MacAnsiKeyStroke(keyCode: 0x08, needShift: false),
        "d": MacAnsiKeyStroke(keyCode: 0x02, needShift: false),
        "e": MacAnsiKeyStroke(keyCode: 0x0E, needShift: false),
        "f": MacAnsiKeyStroke(keyCode: 0x03, needShift: false),
        "g": MacAnsiKeyStroke(keyCode: 0x05, needShift: false),
        "h": MacAnsiKeyStroke(keyCode: 0x04, needShift: false),
        "i": MacAnsiKeyStroke(keyCode: 0x22, needShift: false),
        "j": MacAnsiKeyStroke(keyCode: 0x26, needShift: false),
        "k": MacAnsiKeyStroke(keyCode: 0x28, needShift: false),
        "l": MacAnsiKeyStroke(keyCode: 0x25, needShift: false),
        "m": MacAnsiKeyStroke(keyCode: 0x2E, needShift: false),
        "n": MacAnsiKeyStroke(keyCode: 0x2D, needShift: false),
        "o": MacAnsiKeyStroke(keyCode: 0x1F, needShift: false),
        "p": MacAnsiKeyStroke(keyCode: 0x23, needShift: false),
        "q": MacAnsiKeyStroke(keyCode: 0x0C, needShift: false),
        "r": MacAnsiKeyStroke(keyCode: 0x0F, needShift: false),
        "s": MacAnsiKeyStroke(keyCode: 0x01, needShift: false),
        "t": MacAnsiKeyStroke(keyCode: 0x11, needShift: false),
        "u": MacAnsiKeyStroke(keyCode: 0x20, needShift: false),
        "v": MacAnsiKeyStroke(keyCode: 0x09, needShift: false),
        "w": MacAnsiKeyStroke(keyCode: 0x0D, needShift: false),
        "x": MacAnsiKeyStroke(keyCode: 0x07, needShift: false),
        "y": MacAnsiKeyStroke(keyCode: 0x10, needShift: false),
        "z": MacAnsiKeyStroke(keyCode: 0x06, needShift: false),

        // Letters (upper)
        "A": MacAnsiKeyStroke(keyCode: 0x00, needShift: true),
        "B": MacAnsiKeyStroke(keyCode: 0x0B, needShift: true),
        "C": MacAnsiKeyStroke(keyCode: 0x08, needShift: true),
        "D": MacAnsiKeyStroke(keyCode: 0x02, needShift: true),
        "E": MacAnsiKeyStroke(keyCode: 0x0E, needShift: true),
        "F": MacAnsiKeyStroke(keyCode: 0x03, needShift: true),
        "G": MacAnsiKeyStroke(keyCode: 0x05, needShift: true),
        "H": MacAnsiKeyStroke(keyCode: 0x04, needShift: true),
        "I": MacAnsiKeyStroke(keyCode: 0x22, needShift: true),
        "J": MacAnsiKeyStroke(keyCode: 0x26, needShift: true),
        "K": MacAnsiKeyStroke(keyCode: 0x28, needShift: true),
        "L": MacAnsiKeyStroke(keyCode: 0x25, needShift: true),
        "M": MacAnsiKeyStroke(keyCode: 0x2E, needShift: true),
        "N": MacAnsiKeyStroke(keyCode: 0x2D, needShift: true),
        "O": MacAnsiKeyStroke(keyCode: 0x1F, needShift: true),
        "P": MacAnsiKeyStroke(keyCode: 0x23, needShift: true),
        "Q": MacAnsiKeyStroke(keyCode: 0x0C, needShift: true),
        "R": MacAnsiKeyStroke(keyCode: 0x0F, needShift: true),
        "S": MacAnsiKeyStroke(keyCode: 0x01, needShift: true),
        "T": MacAnsiKeyStroke(keyCode: 0x11, needShift: true),
        "U": MacAnsiKeyStroke(keyCode: 0x20, needShift: true),
        "V": MacAnsiKeyStroke(keyCode: 0x09, needShift: true),
        "W": MacAnsiKeyStroke(keyCode: 0x0D, needShift: true),
        "X": MacAnsiKeyStroke(keyCode: 0x07, needShift: true),
        "Y": MacAnsiKeyStroke(keyCode: 0x10, needShift: true),
        "Z": MacAnsiKeyStroke(keyCode: 0x06, needShift: true),

        // Digits & shifted number row symbols
        "1": MacAnsiKeyStroke(keyCode: 0x12, needShift: false),
        "!": MacAnsiKeyStroke(keyCode: 0x12, needShift: true),
        "2": MacAnsiKeyStroke(keyCode: 0x13, needShift: false),
        "@": MacAnsiKeyStroke(keyCode: 0x13, needShift: true),
        "3": MacAnsiKeyStroke(keyCode: 0x14, needShift: false),
        "#": MacAnsiKeyStroke(keyCode: 0x14, needShift: true),
        "4": MacAnsiKeyStroke(keyCode: 0x15, needShift: false),
        "$": MacAnsiKeyStroke(keyCode: 0x15, needShift: true),
        "5": MacAnsiKeyStroke(keyCode: 0x17, needShift: false),
        "%": MacAnsiKeyStroke(keyCode: 0x17, needShift: true),
        "6": MacAnsiKeyStroke(keyCode: 0x16, needShift: false),
        "^": MacAnsiKeyStroke(keyCode: 0x16, needShift: true),
        "7": MacAnsiKeyStroke(keyCode: 0x1A, needShift: false),
        "&": MacAnsiKeyStroke(keyCode: 0x1A, needShift: true),
        "8": MacAnsiKeyStroke(keyCode: 0x1C, needShift: false),
        "*": MacAnsiKeyStroke(keyCode: 0x1C, needShift: true),
        "9": MacAnsiKeyStroke(keyCode: 0x19, needShift: false),
        "(": MacAnsiKeyStroke(keyCode: 0x19, needShift: true),
        "0": MacAnsiKeyStroke(keyCode: 0x1D, needShift: false),
        ")": MacAnsiKeyStroke(keyCode: 0x1D, needShift: true),

        // Punctuation & whitespace
        " ": MacAnsiKeyStroke(keyCode: 0x31, needShift: false),
        "-": MacAnsiKeyStroke(keyCode: 0x1B, needShift: false),
        "_": MacAnsiKeyStroke(keyCode: 0x1B, needShift: true),
        "=": MacAnsiKeyStroke(keyCode: 0x18, needShift: false),
        "+": MacAnsiKeyStroke(keyCode: 0x18, needShift: true),
        "[": MacAnsiKeyStroke(keyCode: 0x21, needShift: false),
        "{": MacAnsiKeyStroke(keyCode: 0x21, needShift: true),
        "]": MacAnsiKeyStroke(keyCode: 0x1E, needShift: false),
        "}": MacAnsiKeyStroke(keyCode: 0x1E, needShift: true),
        "\\": MacAnsiKeyStroke(keyCode: 0x2A, needShift: false),
        "|": MacAnsiKeyStroke(keyCode: 0x2A, needShift: true),
        ";": MacAnsiKeyStroke(keyCode: 0x29, needShift: false),
        ":": MacAnsiKeyStroke(keyCode: 0x29, needShift: true),
        "'": MacAnsiKeyStroke(keyCode: 0x27, needShift: false),
        "\"": MacAnsiKeyStroke(keyCode: 0x27, needShift: true),
        ",": MacAnsiKeyStroke(keyCode: 0x2B, needShift: false),
        "<": MacAnsiKeyStroke(keyCode: 0x2B, needShift: true),
        ".": MacAnsiKeyStroke(keyCode: 0x2F, needShift: false),
        ">": MacAnsiKeyStroke(keyCode: 0x2F, needShift: true),
        "/": MacAnsiKeyStroke(keyCode: 0x2C, needShift: false),
        "?": MacAnsiKeyStroke(keyCode: 0x2C, needShift: true),
        "`": MacAnsiKeyStroke(keyCode: 0x32, needShift: false),
        "~": MacAnsiKeyStroke(keyCode: 0x32, needShift: true),
        "\t": MacAnsiKeyStroke(keyCode: 0x30, needShift: false),
        "\n": MacAnsiKeyStroke(keyCode: 0x24, needShift: false),
        "\r": MacAnsiKeyStroke(keyCode: 0x24, needShift: false),
    ]

    public static func asciiCharToMacKeyStroke(_ ch: Character) -> MacAnsiKeyStroke? {
        asciiToMacAnsiTable[ch]
    }

    /// Splits committed text into native control key strokes (`\r\n`/`\r`/`\n` -> Return,
    /// `\t` -> Tab, `\b` -> Delete) and intact grapheme UTF-16 chunks (`<= maxChunkUtf16Units`,
    /// never splitting UTF-16 surrogate pairs) for cross-app macOS text injection.
    public static func planTextInjectionOps(
        _ text: String,
        maxChunkUtf16Units: Int = 16
    ) -> [MacTextInjectionOp] {
        guard !text.isEmpty else { return [] }
        let chunkLimit = max(2, maxChunkUtf16Units)
        var ops: [MacTextInjectionOp] = []
        ops.reserveCapacity(text.count)

        for ch in text {
            switch ch {
            case "\r\n", "\r", "\n":
                ops.append(.controlKey(0x24)) // kVK_Return
            case "\t":
                ops.append(.controlKey(0x30)) // kVK_Tab
            case "\u{0008}":
                ops.append(.controlKey(0x33)) // kVK_Delete (Backspace)
            default:
                let scalars = ch.unicodeScalars
                let stroke = asciiCharToMacKeyStroke(ch)
                var pending: [UInt16] = []
                pending.reserveCapacity(min(chunkLimit, ch.utf16.count))
                var firstChunk = true
                for scalar in scalars {
                    let sUtf16 = Array(scalar.utf16)
                    if !pending.isEmpty && pending.count + sUtf16.count > chunkLimit {
                        ops.append(.unicodeChunk(
                            utf16: pending,
                            virtualKey: firstChunk ? (stroke?.keyCode ?? 0) : 0,
                            needShift: firstChunk ? (stroke?.needShift ?? false) : false
                        ))
                        pending.removeAll(keepingCapacity: true)
                        firstChunk = false
                    }
                    pending.append(contentsOf: sUtf16)
                }
                if !pending.isEmpty {
                    ops.append(.unicodeChunk(
                        utf16: pending,
                        virtualKey: firstChunk ? (stroke?.keyCode ?? 0) : 0,
                        needShift: firstChunk ? (stroke?.needShift ?? false) : false
                    ))
                }
            }
        }
        return ops
    }
}
