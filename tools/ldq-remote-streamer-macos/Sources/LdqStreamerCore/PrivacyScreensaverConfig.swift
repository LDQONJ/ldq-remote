import CoreGraphics
import Darwin
import Foundation

public enum PrivacyFitMode: String, Sendable {
    case contain
    case cover
    case center
    case stretch

    public static func parse(_ raw: String?) -> PrivacyFitMode {
        switch raw?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "cover": return .cover
        case "center": return .center
        case "stretch": return .stretch
        default: return .contain
        }
    }
}

public struct PrivacyDisplayConfig: Equatable, Sendable {
    public let selectedID: String
    public let customImagePath: String?
    public let fitMode: PrivacyFitMode
    public let coverOffsetX: Double
    public let coverOffsetY: Double

    public init(
        selectedID: String = PrivacyScreensaverConfig.builtinLogoID,
        customImagePath: String? = nil,
        fitMode: PrivacyFitMode = .contain,
        coverOffsetX: Double = 0.5,
        coverOffsetY: Double = 0.5
    ) {
        self.selectedID = selectedID
        self.customImagePath = customImagePath
        self.fitMode = fitMode
        self.coverOffsetX = PrivacyScreensaverConfig.clampOffset(coverOffsetX)
        self.coverOffsetY = PrivacyScreensaverConfig.clampOffset(coverOffsetY)
    }
}

public struct PrivacyScreensaverConfig: Equatable, Sendable {
    public static let builtinLogoID = "builtin-logo"
    public static let builtinCanvasSize = CGSize(width: 1920, height: 1080)

    public let screensaverEnabled: Bool
    public let fitMode: PrivacyFitMode
    public let selectedID: String
    public let customImagePath: String?
    public let displayConfigs: [String: PrivacyDisplayConfig]

    public init(
        screensaverEnabled: Bool = false,
        fitMode: PrivacyFitMode = .contain,
        selectedID: String = PrivacyScreensaverConfig.builtinLogoID,
        customImagePath: String? = nil,
        displayConfigs: [String: PrivacyDisplayConfig] = [:]
    ) {
        self.screensaverEnabled = screensaverEnabled
        self.fitMode = fitMode
        self.selectedID = selectedID
        self.customImagePath = customImagePath
        self.displayConfigs = displayConfigs
    }

    public static let defaultBuiltin = PrivacyScreensaverConfig()

    public static func clampOffset(_ value: Double) -> Double {
        guard value.isFinite else { return 0.5 }
        return min(1.0, max(0.0, value))
    }

    public func config(forDisplayID displayID: String) -> PrivacyDisplayConfig {
        let key = displayID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if !key.isEmpty, let found = displayConfigs[key] {
            return found
        }
        return PrivacyDisplayConfig(
            selectedID: selectedID,
            customImagePath: customImagePath,
            fitMode: fitMode,
            coverOffsetX: 0.5,
            coverOffsetY: 0.5
        )
    }

    private struct RawImageEntry: Decodable {
        let id: String
        let fileName: String
    }

    private struct RawDisplayOverride: Decodable {
        let selectedId: String?
        let fitMode: String?
        let coverOffsetX: Double?
        let coverOffsetY: Double?
    }

    private struct RawSettingsFile: Decodable {
        let mode: String?
        let fitMode: String?
        let selectedId: String?
        let customImages: [RawImageEntry]?
        let displayConfigs: [String: RawDisplayOverride]?
    }

    public static func isSafeFileName(_ name: String) -> Bool {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed != ".", trimmed != ".." else { return false }
        if trimmed.contains("/") || trimmed.contains("\\") || trimmed.contains(":") {
            return false
        }
        return URL(fileURLWithPath: trimmed).lastPathComponent == trimmed
    }

    public static func parse(jsonData: Data, imagesDir: URL) -> PrivacyScreensaverConfig {
        guard let raw = try? JSONDecoder().decode(RawSettingsFile.self, from: jsonData) else {
            return .defaultBuiltin
        }
        let mode = (raw.mode ?? "off").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let screensaverOn = (mode == "screensaver")
        let fit = PrivacyFitMode.parse(raw.fitMode)
        var validPaths: [String: String] = [:]
        if screensaverOn, let list = raw.customImages {
            for item in list {
                let id = item.id.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !id.isEmpty, id != builtinLogoID, isSafeFileName(item.fileName) else { continue }
                let candidate = imagesDir.appendingPathComponent(item.fileName).path
                if FileManager.default.fileExists(atPath: candidate) {
                    validPaths[id] = candidate
                }
            }
        }

        let rawGlobalSel = (raw.selectedId ?? builtinLogoID).trimmingCharacters(in: .whitespacesAndNewlines)
        let globalSel: String
        let globalPath: String?
        if screensaverOn, !rawGlobalSel.isEmpty, rawGlobalSel != builtinLogoID, let p = validPaths[rawGlobalSel] {
            globalSel = rawGlobalSel
            globalPath = p
        } else {
            globalSel = builtinLogoID
            globalPath = nil
        }

        var parsedDispConfigs: [String: PrivacyDisplayConfig] = [:]
        if let rawMap = raw.displayConfigs {
            for (k, v) in rawMap {
                let normKey = k.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
                guard !normKey.isEmpty else { continue }
                let dispFit = v.fitMode.map { PrivacyFitMode.parse($0) } ?? fit
                let rawDispSel = (v.selectedId ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                let dispSel: String
                let dispPath: String?
                if !screensaverOn {
                    dispSel = builtinLogoID
                    dispPath = nil
                } else if rawDispSel.isEmpty {
                    dispSel = globalSel
                    dispPath = globalPath
                } else if rawDispSel != builtinLogoID, let p = validPaths[rawDispSel] {
                    dispSel = rawDispSel
                    dispPath = p
                } else {
                    dispSel = builtinLogoID
                    dispPath = nil
                }
                parsedDispConfigs[normKey] = PrivacyDisplayConfig(
                    selectedID: dispSel,
                    customImagePath: dispPath,
                    fitMode: dispFit,
                    coverOffsetX: v.coverOffsetX ?? 0.5,
                    coverOffsetY: v.coverOffsetY ?? 0.5
                )
            }
        }
        return PrivacyScreensaverConfig(
            screensaverEnabled: screensaverOn,
            fitMode: fit,
            selectedID: globalSel,
            customImagePath: globalPath,
            displayConfigs: parsedDispConfigs
        )
    }

    public static func computeFitRect(
        destination: CGSize,
        source: CGSize,
        fitMode: PrivacyFitMode,
        coverOffsetX: Double = 0.5,
        coverOffsetY: Double = 0.5
    ) -> CGRect {
        let dw = max(1.0, destination.width)
        let dh = max(1.0, destination.height)
        let sw = max(1.0, source.width)
        let sh = max(1.0, source.height)

        switch fitMode {
        case .stretch:
            return CGRect(x: 0, y: 0, width: dw, height: dh)
        case .center:
            return CGRect(x: (dw - sw) / 2.0, y: (dh - sh) / 2.0, width: sw, height: sh)
        case .cover:
            let s = max(dw / sw, dh / sh)
            let w = sw * s
            let h = sh * s
            let ox = CGFloat(clampOffset(coverOffsetX))
            let oy = CGFloat(clampOffset(coverOffsetY))
            let ovX = max(0.0, w - dw)
            let ovY = max(0.0, h - dh)
            return CGRect(x: -ovX * ox, y: -ovY * oy, width: w, height: h)
        case .contain:
            let s = min(dw / sw, dh / sh)
            let w = sw * s
            let h = sh * s
            return CGRect(x: (dw - w) / 2.0, y: (dh - h) / 2.0, width: w, height: h)
        }
    }

    public static func defaultBaseDir() -> URL {
        let envHome = ProcessInfo.processInfo.environment["HOME"] ?? ""
        if !envHome.isEmpty && envHome != "/var/root" {
            return URL(fileURLWithPath: envHome)
                .appendingPathComponent("Library/Application Support/ldq-remote", isDirectory: true)
        }
        var st = stat()
        if stat("/dev/console", &st) == 0 && st.st_uid != 0,
           let pw = getpwuid(st.st_uid), let dirPtr = pw.pointee.pw_dir {
            let consoleHome = String(cString: dirPtr)
            if !consoleHome.isEmpty {
                return URL(fileURLWithPath: consoleHome)
                    .appendingPathComponent("Library/Application Support/ldq-remote", isDirectory: true)
            }
        }
        return URL(fileURLWithPath: NSHomeDirectory())
            .appendingPathComponent("Library/Application Support/ldq-remote", isDirectory: true)
    }

    public static func settingsFileURL(baseDir: URL = defaultBaseDir()) -> URL {
        baseDir.appendingPathComponent("privacy_settings.json", isDirectory: false)
    }

    public static func imagesDirURL(baseDir: URL = defaultBaseDir()) -> URL {
        baseDir.appendingPathComponent("privacy_images", isDirectory: true)
    }

    public static func loadCurrent(baseDir: URL = defaultBaseDir()) -> PrivacyScreensaverConfig {
        let url = settingsFileURL(baseDir: baseDir)
        guard let data = try? Data(contentsOf: url) else {
            return .defaultBuiltin
        }
        return parse(jsonData: data, imagesDir: imagesDirURL(baseDir: baseDir))
    }
}
