import AppKit
import CLdqTermCore
import Foundation

struct TermColorScheme {
    let id: String
    let name: String
    let isLight: Bool
    let bg: UInt32
    let fg: UInt32
    let cursor: UInt32
    let cursorAccent: UInt32
    let stripBg: UInt32
    let tabHoverBg: UInt32
    let textPrimary: UInt32
    let textMuted: UInt32
    let ansi: [UInt32]
    let raw: LdqTermColorScheme

    init(_ c: LdqTermColorScheme) {
        self.raw = c
        self.id = c.id.map { String(cString: $0) } ?? "campbell"
        self.name = c.name.map { String(cString: $0) } ?? "Campbell"
        self.isLight = c.is_light
        self.bg = c.bg
        self.fg = c.fg
        self.cursor = c.cursor
        self.cursorAccent = c.cursor_accent
        self.stripBg = c.strip_bg
        self.tabHoverBg = c.tab_hover_bg
        self.textPrimary = c.text_primary
        self.textMuted = c.text_muted
        var ansiCopy = c.ansi
        self.ansi = withUnsafeBytes(of: &ansiCopy) { ptr in
            Array(ptr.bindMemory(to: UInt32.self))
        }
    }

    static func all() -> [TermColorScheme] {
        let n = ldq_term_scheme_count()
        var out: [TermColorScheme] = []
        out.reserveCapacity(Int(max(0, n)))
        var i: Int32 = 0
        while i < n {
            var sc = LdqTermColorScheme()
            if ldq_term_scheme_at(i, &sc) {
                out.append(TermColorScheme(sc))
            }
            i += 1
        }
        return out
    }

    static func resolve(schemeId: String, themeOverride: String, appTheme: String) -> TermColorScheme {
        var sc = LdqTermColorScheme()
        schemeId.withCString { sidPtr in
            themeOverride.withCString { ovPtr in
                appTheme.withCString { appPtr in
                    ldq_term_scheme_resolve(sidPtr, ovPtr, appPtr, &sc)
                }
            }
        }
        return TermColorScheme(sc)
    }
}

struct TermPrefs: Codable {
    var themeOverride: String = "follow" // "follow" | "dark" | "light"
    var colorSchemeId: String = "auto"
    var cursorStyle: String = "bar"      // "bar" | "block" | "underline"
    var fontSize: Int = 14               // 10..26
    var lineHeight: Double = 1.2         // 0.90..2.20
    var termFontLatin: String = ""       // "" = auto (SF Mono / Menlo / Monaco)
    var termFontCjk: String = ""         // "" = auto (system fallback)
    var autoCopySelection: Bool = false
    var floatOnLeft: Bool = false
    var floatYFraction: Double = 0.38
    var winWidthDip: Int = 980
    var winHeightDip: Int = 620
    var winMaximized: Bool = false

    mutating func sanitize() {
        if !["follow", "dark", "light"].contains(themeOverride) {
            themeOverride = "follow"
        }
        if colorSchemeId != "auto" {
            var probe = LdqTermColorScheme()
            let found = colorSchemeId.withCString { ldq_term_scheme_find($0, &probe) }
            if !found { colorSchemeId = "auto" }
        }
        if !["bar", "block", "underline"].contains(cursorStyle) {
            cursorStyle = "bar"
        }
        fontSize = min(26, max(10, fontSize))
        if lineHeight.isFinite {
            let clamped = min(2.20, max(0.90, lineHeight))
            lineHeight = (clamped * 20.0).rounded() / 20.0
        } else {
            lineHeight = 1.2
        }
        if floatYFraction.isFinite {
            floatYFraction = min(1.0, max(0.0, floatYFraction))
        } else {
            floatYFraction = 0.38
        }
        winWidthDip = min(4096, max(560, winWidthDip))
        winHeightDip = min(2160, max(360, winHeightDip))
    }

    static func prefsURL() -> URL {
        let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Application Support", isDirectory: true)
        let dir = base.appendingPathComponent("ldq-remote", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir.appendingPathComponent("terminal_prefs.json", isDirectory: false)
    }

    static func load() -> TermPrefs {
        let url = prefsURL()
        guard let data = try? Data(contentsOf: url),
              var decoded = try? JSONDecoder().decode(TermPrefs.self, from: data) else {
            return TermPrefs()
        }
        decoded.sanitize()
        return decoded
    }

    func save() {
        var copy = self
        copy.sanitize()
        let url = Self.prefsURL()
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        guard let data = try? encoder.encode(copy) else { return }
        try? data.write(to: url, options: .atomic)
    }
}

func formatLineHeight(_ lh: Double) -> String {
    let hundredths = Int((lh * 100.0).rounded())
    let whole = hundredths / 100
    let frac = abs(hundredths % 100)
    if frac == 0 { return "\(whole).0" }
    if frac % 10 == 0 { return "\(whole).\(frac / 10)" }
    return String(format: "%d.%02d", whole, frac)
}

func nsColor(rgb: UInt32, alpha: CGFloat = 1.0) -> NSColor {
    let r = CGFloat((rgb >> 16) & 0xFF) / 255.0
    let g = CGFloat((rgb >> 8) & 0xFF) / 255.0
    let b = CGFloat(rgb & 0xFF) / 255.0
    return NSColor(srgbRed: r, green: g, blue: b, alpha: alpha)
}

/// Shadcn/Zinc monochrome HUD palette aligned 1:1 with Windows (`viewerHudPalette`) and macOS `HudTheme.swift`.
struct TermHudPalette {
    let isLight: Bool
    let appBg: NSColor
    let surfaceElevated: NSColor
    let surfaceSubtle: NSColor
    let hairlineBorder: NSColor
    let borderStrong: NSColor
    let textPrimary: NSColor
    let textSecondary: NSColor
    let textMuted: NSColor
    let accentPrimary: NSColor
    let accentPrimaryHover: NSColor
    let accentOnPrimary: NSColor
    let statusSuccess: NSColor
    let statusWarning: NSColor
    let statusDanger: NSColor
    let panelSurface: NSColor
    let panelBorder: NSColor
    let rowHoverBg: NSColor
    let segHoverBg: NSColor
    let chipHoverBg: NSColor
    let dangerBtnBg: NSColor
    let dangerBtnHoverBg: NSColor
    let dangerBorder: NSColor

    static let dark = TermHudPalette(
        isLight: false,
        appBg: nsColor(rgb: 0x0A0A0C),
        surfaceElevated: nsColor(rgb: 0x1B1B20),
        surfaceSubtle: nsColor(rgb: 0x17171B),
        hairlineBorder: nsColor(rgb: 0x27272E),
        borderStrong: nsColor(rgb: 0x3A3A44),
        textPrimary: nsColor(rgb: 0xF4F4F5),
        textSecondary: nsColor(rgb: 0xA1A1AA),
        textMuted: nsColor(rgb: 0x71717A),
        accentPrimary: nsColor(rgb: 0xFAFAFA),
        accentPrimaryHover: nsColor(rgb: 0xFFFFFF),
        accentOnPrimary: nsColor(rgb: 0x09090B),
        statusSuccess: nsColor(rgb: 0x34C759),
        statusWarning: nsColor(rgb: 0xF59E0B),
        statusDanger: nsColor(rgb: 0xEF4444),
        panelSurface: nsColor(rgb: 0x111116, alpha: 0.96),
        panelBorder: nsColor(rgb: 0x3A3A44, alpha: 0.72),
        rowHoverBg: nsColor(rgb: 0x27272E, alpha: 0.35),
        segHoverBg: nsColor(rgb: 0x27272E, alpha: 0.50),
        chipHoverBg: nsColor(rgb: 0x26262E),
        dangerBtnBg: nsColor(rgb: 0xEF4444, alpha: 0.10),
        dangerBtnHoverBg: nsColor(rgb: 0xEF4444, alpha: 0.22),
        dangerBorder: nsColor(rgb: 0xEF4444, alpha: 0.55)
    )

    static let light = TermHudPalette(
        isLight: true,
        appBg: nsColor(rgb: 0xF4F5F7),
        surfaceElevated: nsColor(rgb: 0xF1F3F6),
        surfaceSubtle: nsColor(rgb: 0xF8F9FB),
        hairlineBorder: nsColor(rgb: 0xE2E5EB),
        borderStrong: nsColor(rgb: 0xCBD0D8),
        textPrimary: nsColor(rgb: 0x111827),
        textSecondary: nsColor(rgb: 0x4B5563),
        textMuted: nsColor(rgb: 0x6B7280),
        accentPrimary: nsColor(rgb: 0x18181B),
        accentPrimaryHover: nsColor(rgb: 0x27272A),
        accentOnPrimary: nsColor(rgb: 0xFFFFFF),
        statusSuccess: nsColor(rgb: 0x16A34A),
        statusWarning: nsColor(rgb: 0xD97706),
        statusDanger: nsColor(rgb: 0xDC2626),
        panelSurface: nsColor(rgb: 0xFFFFFF, alpha: 0.97),
        panelBorder: nsColor(rgb: 0xCBD0D8, alpha: 0.92),
        rowHoverBg: nsColor(rgb: 0x0F172A, alpha: 0.05),
        segHoverBg: nsColor(rgb: 0x0F172A, alpha: 0.07),
        chipHoverBg: nsColor(rgb: 0xE5E7EB),
        dangerBtnBg: nsColor(rgb: 0xDC2626, alpha: 0.08),
        dangerBtnHoverBg: nsColor(rgb: 0xDC2626, alpha: 0.16),
        dangerBorder: nsColor(rgb: 0xDC2626, alpha: 0.42)
    )

    static func forTheme(isLight: Bool) -> TermHudPalette {
        isLight ? .light : .dark
    }
}

enum TermLog {
    private static let lock = NSLock()
    private static let logURL: URL = {
        let base = FileManager.default.urls(for: .libraryDirectory, in: .userDomainMask).first
            ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library", isDirectory: true)
        let dir = base.appendingPathComponent("Logs/ldq-remote", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir.appendingPathComponent("ldq-term-viewer.log", isDirectory: false)
    }()

    static func write(_ msg: String) {
        lock.lock()
        defer { lock.unlock() }
        let df = DateFormatter()
        df.dateFormat = "HH:mm:ss.SSS"
        let line = "[\(df.string(from: Date()))] \(msg)\n"
        guard let data = line.data(using: .utf8) else { return }
        if FileManager.default.fileExists(atPath: logURL.path),
           let fh = try? FileHandle(forWritingTo: logURL) {
            _ = try? fh.seekToEnd()
            try? fh.write(contentsOf: data)
            try? fh.close()
        } else {
            try? data.write(to: logURL, options: .atomic)
        }
    }
}
