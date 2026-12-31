import Foundation

// MARK: - Big-Endian Signed / 64-bit Wire Helpers

@inline(__always)
public func readUInt64BE(_ data: Data, offset: Int) -> UInt64 {
    let i = data.startIndex + offset
    var value: UInt64 = 0
    for shift in 0..<8 {
        value = (value << 8) | UInt64(data[i + shift])
    }
    return value
}

@inline(__always)
public func writeInt16BE(_ v: Int16, into dst: inout Data) {
    writeUInt16BE(UInt16(bitPattern: v), into: &dst)
}

@inline(__always)
public func readSigned16BE(_ data: Data, offset: Int) -> Int16 {
    Int16(bitPattern: readUInt16BE(data, offset: offset))
}

public enum ViewerProtocolLimits {
    public static let maxUnlockPasswordBytes = 512
    public static let defaultDynamicResizeDebounceMs = 240
}

// MARK: - Control Bridge & Init JSON Payloads (matches tools/ldq-remote/viewer_ipc.go)

public struct ViewerPortForwardRule: Codable, Equatable, Sendable {
    public var id: String
    public var name: String?
    public var direction: String // "forward" | "reverse"
    public var enabled: Bool
    public var localPort: Int
    public var remotePort: Int
    public var remoteHost: String?
    public var localHost: String?

    public init(
        id: String = UUID().uuidString.lowercased(),
        name: String? = nil,
        direction: String = "forward",
        enabled: Bool = true,
        localPort: Int = 0,
        remotePort: Int = 0,
        remoteHost: String? = nil,
        localHost: String? = nil
    ) {
        self.id = id
        self.name = name
        self.direction = direction
        self.enabled = enabled
        self.localPort = localPort
        self.remotePort = remotePort
        self.remoteHost = remoteHost
        self.localHost = localHost
    }
}

public struct ViewerPortForwardStatus: Codable, Equatable, Sendable {
    public var ruleId: String
    public var direction: String
    public var enabled: Bool
    public var active: Bool
    public var localPort: Int
    public var remotePort: Int
    public var activeConns: Int
    public var bytesTx: UInt64
    public var bytesRx: UInt64
    public var error: String?

    public init(
        ruleId: String = "",
        direction: String = "forward",
        enabled: Bool = false,
        active: Bool = false,
        localPort: Int = 0,
        remotePort: Int = 0,
        activeConns: Int = 0,
        bytesTx: UInt64 = 0,
        bytesRx: UInt64 = 0,
        error: String? = nil
    ) {
        self.ruleId = ruleId
        self.direction = direction
        self.enabled = enabled
        self.active = active
        self.localPort = localPort
        self.remotePort = remotePort
        self.activeConns = activeConns
        self.bytesTx = bytesTx
        self.bytesRx = bytesRx
        self.error = error
    }
}

public struct ViewerRouteItem: Codable, Equatable, Sendable {
    public var kind: String
    public var label: String
    public var nodeName: String?
    public var addr: String
    public var reachable: Bool
    public var relayDisabled: Bool?
    public var rttMs: Double
    public var lossPct: Double
    public var current: Bool

    public init(
        kind: String = "",
        label: String = "",
        nodeName: String? = nil,
        addr: String = "",
        reachable: Bool = false,
        relayDisabled: Bool? = nil,
        rttMs: Double = 0,
        lossPct: Double = 0,
        current: Bool = false
    ) {
        self.kind = kind
        self.label = label
        self.nodeName = nodeName
        self.addr = addr
        self.reachable = reachable
        self.relayDisabled = relayDisabled
        self.rttMs = rttMs
        self.lossPct = lossPct
        self.current = current
    }
}

public struct ViewerRelayPoolEntry: Codable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var addr: String
    public var p2pOnly: Bool?

    public init(id: String = "", name: String = "", addr: String = "", p2pOnly: Bool? = nil) {
        self.id = id
        self.name = name
        self.addr = addr
        self.p2pOnly = p2pOnly
    }
}

public struct ViewerNetworkConfigUpdate: Equatable, Sendable {
    public var reconnectNow: Bool
    public var sessionProtocol: String?
    public var transportMode: String?
    public var autoSwitchRelay: Bool?
    public var aggressivePunch: Bool?
    public var idlePrewarmMode: String?
    public var punchStrength: String?
    public var relayPoolIds: [String]?
    public var tunnelRoom: String?

    public init(
        reconnectNow: Bool = false,
        sessionProtocol: String? = nil,
        transportMode: String? = nil,
        autoSwitchRelay: Bool? = nil,
        aggressivePunch: Bool? = nil,
        idlePrewarmMode: String? = nil,
        punchStrength: String? = nil,
        relayPoolIds: [String]? = nil,
        tunnelRoom: String? = nil
    ) {
        self.reconnectNow = reconnectNow
        self.sessionProtocol = sessionProtocol
        self.transportMode = transportMode
        self.autoSwitchRelay = autoSwitchRelay
        self.aggressivePunch = aggressivePunch
        self.idlePrewarmMode = idlePrewarmMode
        self.punchStrength = punchStrength
        self.relayPoolIds = relayPoolIds
        self.tunnelRoom = tunnelRoom
    }

    public func toJSONObject() -> [String: Any] {
        var obj: [String: Any] = ["cmd": "apply_network_config", "reconnectNow": reconnectNow]
        if let sessionProtocol { obj["sessionProtocol"] = sessionProtocol }
        if let transportMode { obj["transportMode"] = transportMode }
        if let autoSwitchRelay { obj["autoSwitchRelay"] = autoSwitchRelay }
        if let aggressivePunch { obj["aggressivePunch"] = aggressivePunch }
        if let idlePrewarmMode, !idlePrewarmMode.isEmpty { obj["idlePrewarmMode"] = idlePrewarmMode }
        if let punchStrength, !punchStrength.isEmpty { obj["punchStrength"] = punchStrength }
        if let relayPoolIds { obj["relayPoolIds"] = relayPoolIds }
        if let tunnelRoom { obj["tunnelRoom"] = tunnelRoom }
        return obj
    }
}

public enum AndroidResolutionWireMode {
    public static let none = 0
    public static let auto = 1
    public static let tier1280 = 2
    public static let tier1920 = 3
    public static let tier2560 = 4
    public static let native = 5
}

public enum LinuxScaleWireMode {
    public static let none = 0x00
    public static let proportional = 0x10
    public static let fractional = 0x11
}

public struct AndroidResolutionOption: Equatable, Sendable {
    public let mode: String
    public let width: Int
    public let height: Int

    public init(mode: String, width: Int, height: Int) {
        self.mode = mode
        self.width = width
        self.height = height
    }
}

public func normalizeViewerFontFamily(_ raw: String?) -> String {
    let blocked: Set<Character> = ["\"", "'", ";", "{", "}", "\\", "/", "<", ">"]
    let scalars = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars.filter { sc in
        sc.value >= 0x20 && sc.value != 0x7f && !blocked.contains(Character(sc))
    }
    let clean = String(String.UnicodeScalarView(scalars)).trimmingCharacters(in: .whitespacesAndNewlines)
    if clean.count > 128 {
        return String(clean.prefix(128)).trimmingCharacters(in: .whitespacesAndNewlines)
    }
    return clean
}

public func normalizeAndroidResolutionMode(_ raw: String?) -> String {
    let s = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    switch s {
    case "1280", "720", "720p":
        return "1280"
    case "1920", "1080", "1080p":
        return "1920"
    case "2560", "2k", "1440p":
        return "2560"
    case "native":
        return "native"
    default:
        return "auto"
    }
}

public func wireCodeForAndroidResolutionMode(_ raw: String?) -> Int {
    switch normalizeAndroidResolutionMode(raw) {
    case "1280":
        return AndroidResolutionWireMode.tier1280
    case "1920":
        return AndroidResolutionWireMode.tier1920
    case "2560":
        return AndroidResolutionWireMode.tier2560
    case "native":
        return AndroidResolutionWireMode.native
    default:
        return AndroidResolutionWireMode.auto
    }
}

public func normalizeLinuxScaleMode(_ raw: String?) -> String {
    let s = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    return s == "fractional" ? "fractional" : "proportional"
}

public func wireCodeForLinuxScaleMode(_ raw: String?) -> Int {
    normalizeLinuxScaleMode(raw) == "fractional"
        ? LinuxScaleWireMode.fractional
        : LinuxScaleWireMode.proportional
}

public struct HostVideoEncoderCapabilities: Codable, Equatable, Sendable {
    public var supported: Bool = false
    public var detected: Bool = false
    public var cpuAvailable: Bool = true
    public var hardwareEncoders: [HostEncoderInfo] = []

    public init(
        supported: Bool = false,
        detected: Bool = false,
        cpuAvailable: Bool = true,
        hardwareEncoders: [HostEncoderInfo] = []
    ) {
        self.supported = supported
        self.detected = detected
        self.cpuAvailable = cpuAvailable
        self.hardwareEncoders = hardwareEncoders
    }

    private enum CodingKeys: String, CodingKey {
        case supported, detected, cpuAvailable, hardwareEncoders
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        supported = (try? c.decodeIfPresent(Bool.self, forKey: .supported)) ?? false
        detected = (try? c.decodeIfPresent(Bool.self, forKey: .detected)) ?? false
        cpuAvailable = (try? c.decodeIfPresent(Bool.self, forKey: .cpuAvailable)) ?? true
        let rawList = (try? c.decodeIfPresent([HostEncoderInfo].self, forKey: .hardwareEncoders)) ?? []
        var seen = Set<String>()
        var deduped: [HostEncoderInfo] = []
        for hw in rawList where hw.id.hasPrefix("gpu:") {
            if seen.insert(hw.id).inserted {
                deduped.append(hw)
            }
        }
        hardwareEncoders = deduped
    }
}

public struct VideoEncoderOptionItem: Equatable, Sendable {
    public var id: String
    public var label: String
    public var enabled: Bool

    public init(id: String, label: String, enabled: Bool = true) {
        self.id = id
        self.label = label
        self.enabled = enabled
    }
}

public func normalizeViewerVideoEncoder(_ raw: String?) -> String {
    normalizeStreamEncoderPreference(raw)
}

public func buildVideoEncoderOptions(
    caps: HostVideoEncoderCapabilities?,
    selectedEncoder: String?
) -> (options: [VideoEncoderOptionItem], effective: String) {
    let hwList = caps?.hardwareEncoders ?? []
    let detected = caps?.detected ?? false
    var effective = normalizeViewerVideoEncoder(selectedEncoder)
    if detected && hwList.isEmpty {
        effective = "cpu"
    } else if detected && hwList.count == 1 && effective == hwList[0].id {
        effective = ""
    }
    var options: [VideoEncoderOptionItem] = []
    if detected && hwList.isEmpty {
        options.append(VideoEncoderOptionItem(id: "", label: "显卡优先（无可用显卡）", enabled: false))
        options.append(VideoEncoderOptionItem(id: "cpu", label: "CPU 软件编码", enabled: true))
    } else if detected && hwList.count == 1 {
        let hw = hwList[0]
        let gpuLabel = !hw.adapterName.isEmpty ? hw.adapterName : (!hw.encoderName.isEmpty ? hw.encoderName : (!hw.vendor.isEmpty ? hw.vendor : hw.id))
        options.append(VideoEncoderOptionItem(id: "", label: "显卡优先 (\(gpuLabel))", enabled: true))
        options.append(VideoEncoderOptionItem(id: "cpu", label: "CPU 软件编码", enabled: true))
    } else if detected && hwList.count >= 2 {
        options.append(VideoEncoderOptionItem(id: "", label: "显卡编码优先 (自动)", enabled: true))
        for hw in hwList {
            let gpuLabel = !hw.adapterName.isEmpty ? hw.adapterName : (!hw.encoderName.isEmpty ? hw.encoderName : (!hw.vendor.isEmpty ? hw.vendor : hw.id))
            options.append(VideoEncoderOptionItem(id: hw.id, label: gpuLabel, enabled: true))
        }
        options.append(VideoEncoderOptionItem(id: "cpu", label: "CPU 软件编码", enabled: true))
    } else {
        options.append(VideoEncoderOptionItem(id: "", label: "显卡编码优先", enabled: true))
        options.append(VideoEncoderOptionItem(id: "cpu", label: "CPU 软件编码", enabled: true))
    }
    if !effective.isEmpty && !options.contains(where: { $0.id == effective }) {
        options.append(VideoEncoderOptionItem(id: effective, label: "\(effective)（当前设置）", enabled: true))
    }
    return (options, effective)
}

public func resolveVideoEncoderSubtitle(
    caps: HostVideoEncoderCapabilities?,
    selectedEncoder: String?,
    activeEncoderName: String = "",
    activeCodec: String = ""
) -> String {
    let hwList = caps?.hardwareEncoders ?? []
    let detected = caps?.detected ?? false
    if detected && hwList.isEmpty {
        return "未检测到可用硬件编码器，当前使用 CPU 软件编码"
    }
    let cleanActive = activeEncoderName.trimmingCharacters(in: .whitespacesAndNewlines)
    if !cleanActive.isEmpty {
        let codecSuffix = activeCodec.isEmpty ? "" : " (\(activeCodec))"
        return "当前生效: \(cleanActive)\(codecSuffix)"
    }
    let norm = normalizeViewerVideoEncoder(selectedEncoder)
    if norm == "cpu" {
        return "强制使用 CPU 软件编码"
    }
    if norm.hasPrefix("gpu:") {
        let matched = hwList.first(where: { $0.id == norm })
        let gpuName = (matched?.adapterName.isEmpty == false ? matched?.adapterName : matched?.encoderName) ?? String(norm.dropFirst(4)).uppercased()
        return "指定 \(gpuName) 硬件编码，跨卡自动高速直传"
    }
    return "优先使用屏幕所在显卡硬件编码，不可用时自动回退 CPU"
}

public func computeAndroidTierDimensions(
    screenWidth: Int,
    screenHeight: Int,
    mode: String?
) -> (width: Int, height: Int) {
    let norm = normalizeAndroidResolutionMode(mode)
    if norm == "auto" { return (0, 0) }
    if screenWidth <= 0 || screenHeight <= 0 {
        switch norm {
        case "1280": return (1280, 720)
        case "1920": return (1920, 1080)
        case "2560": return (2560, 1440)
        case "native": return (3840, 2160)
        default: return (0, 0)
        }
    }
    func align16(_ v: Int) -> Int {
        let safe = max(240, v)
        return max(256, ((safe + 8) / 16) * 16)
    }
    func alignEven(_ v: Int) -> Int {
        return max(256, max(256, v) & ~1)
    }
    let rawW = max(240, screenWidth)
    let rawH = max(240, screenHeight)
    if norm == "native" {
        return (alignEven(rawW), alignEven(rawH))
    }
    let portrait = rawH >= rawW
    let physShort = min(rawW, rawH)
    let physLong = max(rawW, rawH)
    let tierLong = (norm == "1280") ? 1280 : ((norm == "2560") ? 2560 : 1920)
    let effLong = max(min(480, physLong), min(physLong, tierLong))
    if effLong >= physLong {
        return (alignEven(rawW), alignEven(rawH))
    }
    func roundToEven(_ v: Double) -> Int {
        return max(256, Int((v / 2.0).rounded()) * 2)
    }
    let scaledLong = roundToEven(Double(effLong))
    let scaledShort = roundToEven(Double(physShort) * Double(scaledLong) / Double(physLong))
    return portrait ? (scaledShort, scaledLong) : (scaledLong, scaledShort)
}

public func resolveEffectiveAndroidOptionMode(
    _ raw: String?,
    screenWidth: Int,
    screenHeight: Int
) -> String {
    let norm = normalizeAndroidResolutionMode(raw)
    guard norm == "1280" || norm == "1920" || norm == "2560",
          screenWidth > 0, screenHeight > 0 else {
        return norm
    }
    let physLong = max(screenWidth, screenHeight)
    let tierLong = (norm == "1280") ? 1280 : ((norm == "2560") ? 2560 : 1920)
    return physLong <= tierLong ? "native" : norm
}

public func buildAndroidResolutionOptions(
    screenWidth: Int,
    screenHeight: Int
) -> [AndroidResolutionOption] {
    let hasKnown = screenWidth > 0 && screenHeight > 0
    let physLong = hasKnown ? max(screenWidth, screenHeight) : 0
    var opts: [AndroidResolutionOption] = [
        AndroidResolutionOption(mode: "auto", width: 0, height: 0)
    ]
    for (modeKey, tierLong) in [("1280", 1280), ("1920", 1920), ("2560", 2560)] {
        if hasKnown && physLong <= tierLong { continue }
        let dims = computeAndroidTierDimensions(screenWidth: screenWidth, screenHeight: screenHeight, mode: modeKey)
        opts.append(AndroidResolutionOption(mode: modeKey, width: dims.width, height: dims.height))
    }
    let nat = computeAndroidTierDimensions(screenWidth: screenWidth, screenHeight: screenHeight, mode: "native")
    opts.append(AndroidResolutionOption(
        mode: "native",
        width: hasKnown ? nat.width : 0,
        height: hasKnown ? nat.height : 0
    ))
    return opts
}

public struct ViewerDisplayOverrideConfig: Codable, Equatable, Sendable {
    public var width: Int
    public var height: Int
    public var scalePercent: Int
    public var followWindow: Bool

    public init(width: Int = 0, height: Int = 0, scalePercent: Int = 0, followWindow: Bool = false) {
        self.width = width
        self.height = height
        self.scalePercent = scalePercent
        self.followWindow = followWindow
    }

    private enum CodingKeys: String, CodingKey {
        case width, height, scalePercent, followWindow
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        width = (try? c.decodeIfPresent(Int.self, forKey: .width)) ?? 0
        height = (try? c.decodeIfPresent(Int.self, forKey: .height)) ?? 0
        scalePercent = (try? c.decodeIfPresent(Int.self, forKey: .scalePercent)) ?? 0
        followWindow = (try? c.decodeIfPresent(Bool.self, forKey: .followWindow)) ?? false
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(width, forKey: .width)
        try c.encode(height, forKey: .height)
        try c.encode(scalePercent, forKey: .scalePercent)
        if followWindow {
            try c.encode(true, forKey: .followWindow)
        }
    }

    public var isEmpty: Bool {
        !followWindow && (width <= 0 || height <= 0) && scalePercent <= 0
    }

    public func normalized() -> ViewerDisplayOverrideConfig {
        let nw: Int
        let nh: Int
        if followWindow {
            nw = 0
            nh = 0
        } else if width >= 320 && width <= 7680 && height >= 240 && height <= 4320 {
            nw = width & ~1
            nh = height & ~1
        } else {
            nw = 0
            nh = 0
        }
        let ns = scalePercent <= 0 ? 0 : min(max(scalePercent, 100), 300)
        return ViewerDisplayOverrideConfig(width: nw, height: nh, scalePercent: ns, followWindow: followWindow)
    }
}

public struct ViewerConfig: Codable, Equatable, Sendable {
    public var ctrlAddr: String = ""
    public var ctrlToken: String = ""
    public var profileId: String = ""
    public var profileName: String = ""
    public var hostOs: String?
    public var sessionProtocol: String = "stream"
    public var host: String = ""
    public var port: Int = 0
    public var username: String = ""
    public var domain: String = ""
    public var password: String = ""
    public var unlockPassword: String = ""
    public var authToken: String = ""
    public var transportMode: String = ""
    public var width: Int = 0
    public var height: Int = 0
    public var hostScreenWidth: Int = 0
    public var hostScreenHeight: Int = 0
    public var androidResolutionMode: String?
    public var linuxScaleMode: String?
    public var scalePercent: Int = 0
    public var fullscreen: Bool = false
    public var redirectAudio: Bool = true
    public var audioVolume: Int = 100
    public var muteWhenUnfocused: Bool = false
    public var microphoneCodec: String = "pcm"
    public var showMicFloatingButton: Bool = false
    public var redirectClipboard: Bool = true
    public var dynamicResolution: Bool = true
    public var interceptSystemKeys: Bool = true
    public var streamFps: Int = 60
    public var targetBitrateMbps: Int = 0
    public var preferHevc: Bool = true
    public var videoEncoder: String = ""
    public var hostVideoEncoders: HostVideoEncoderCapabilities = HostVideoEncoderCapabilities()
    public var useVirtualDisplay: Bool = true
    public var privacyScreen: Bool = false
    public var autoUnlockWindows: Bool = true
    public var lockOnDisconnect: Bool = false
    public var requireAuthBeforeConnect: Bool = false
    public var blockHostInput: Bool = false
    public var androidKeepUnlocked: Bool = false
    public var androidDimScreen: Bool = false
    public var androidBottomNav: Bool = false
    public var themeMode: String?
    public var lightTheme: Bool = false
    public var uiFont: String?
    public var portForwards: [ViewerPortForwardRule]?
    public var autoSwitchRelay: Bool = true
    public var aggressivePunch: Bool = true
    public var idlePrewarmMode: String = "lan"
    public var punchStrength: String = "auto"
    public var tunnelServer: String = ""
    public var tunnelPort: Int = 0
    public var tunnelRoom: String = ""
    public var hasTunnelToken: Bool = false
    public var hasPassword: Bool = false
    public var relayPoolIds: [String] = []
    public var relayPool: [ViewerRelayPoolEntry] = []
    public var selectedDisplayId: String = ""
    public var displayOverrides: [String: ViewerDisplayOverrideConfig] = [:]

    // Local macOS viewer UX preferences (not stored by Go control server unless set in-session).
    public var enableCursorCache: Bool = true
    public var swapCmdCtrl: Bool = false

    public init() {}

    public var isHostDarwin: Bool {
        (hostOs ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "darwin"
    }

    public var isHostLinux: Bool {
        (hostOs ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "linux"
    }

    public var isHostAndroid: Bool {
        (hostOs ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "android"
    }

    public var isHostWindows: Bool {
        !isHostDarwin && !isHostLinux && !isHostAndroid
    }

    public var supportsHostVideoEncoderSelection: Bool {
        isHostWindows || isHostLinux
    }

    public var supportsStreamMicrophone: Bool {
        isHostWindows || isHostLinux || isHostDarwin
    }

    public var isStreamOnlyHost: Bool {
        isHostDarwin || isHostAndroid
    }

    public mutating func applyInitDefaultsIfNeeded() {
        if streamFps < 15 || streamFps > 120 { streamFps = 60 }
        if targetBitrateMbps < 0 { targetBitrateMbps = 0 }
        if targetBitrateMbps > 200 { targetBitrateMbps = 200 }
        if scalePercent != 0 {
            scalePercent = min(max(scalePercent, 100), 300)
        }
        if !useVirtualDisplay {
            privacyScreen = false
        }
        audioVolume = clampAudioVolume(audioVolume)
        microphoneCodec = normalizeMicrophoneCodec(microphoneCodec)
        videoEncoder = normalizeViewerVideoEncoder(videoEncoder)
        if isHostAndroid {
            androidResolutionMode = normalizeAndroidResolutionMode(androidResolutionMode)
            linuxScaleMode = nil
            selectedDisplayId = ""
            displayOverrides = [:]
        } else {
            androidKeepUnlocked = false
            androidDimScreen = false
            androidBottomNav = false
            linuxScaleMode = isHostLinux ? normalizeLinuxScaleMode(linuxScaleMode) : nil
            selectedDisplayId = String(selectedDisplayId.trimmingCharacters(in: .whitespacesAndNewlines).prefix(256))
            var cleaned: [String: ViewerDisplayOverrideConfig] = [:]
            for (rawK, rawV) in displayOverrides {
                let k = rawK.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !k.isEmpty, k.count <= 256 else { continue }
                let norm = rawV.normalized()
                if !norm.isEmpty {
                    cleaned[k] = norm
                }
            }
            displayOverrides = cleaned
        }
    }

    public func overrideForDisplay(_ displayId: String) -> ViewerDisplayOverrideConfig {
        displayOverrides[displayId]?.normalized() ?? ViewerDisplayOverrideConfig()
    }

    public mutating func setDisplayOverride(
        _ displayId: String,
        width w: Int,
        height h: Int,
        scalePercent sc: Int,
        followWindow: Bool = false
    ) {
        let cleanId = displayId.trimmingCharacters(in: .whitespacesAndNewlines)
        if cleanId.isEmpty || cleanId == "vdd" {
            if followWindow {
                self.width = 0
                self.height = 0
                self.dynamicResolution = true
            } else if w >= 0 && h >= 0 {
                self.width = w
                self.height = h
            }
            self.scalePercent = sc
            return
        }
        let norm = ViewerDisplayOverrideConfig(
            width: followWindow ? 0 : w,
            height: followWindow ? 0 : h,
            scalePercent: sc,
            followWindow: followWindow
        ).normalized()
        if norm.isEmpty {
            displayOverrides.removeValue(forKey: cleanId)
        } else {
            displayOverrides[cleanId] = norm
        }
    }

    private enum CodingKeys: String, CodingKey {
        case ctrlAddr, ctrlToken, profileId, profileName, hostOs, sessionProtocol
        case host, port, username, domain, password, unlockPassword, authToken
        case transportMode, width, height, hostScreenWidth, hostScreenHeight, androidResolutionMode, linuxScaleMode
        case scalePercent, fullscreen
        case redirectAudio, audioVolume, muteWhenUnfocused, microphoneCodec, showMicFloatingButton, redirectClipboard, dynamicResolution, interceptSystemKeys
        case streamFps, targetBitrateMbps, preferHevc, videoEncoder, hostVideoEncoders, useVirtualDisplay, privacyScreen
        case autoUnlockWindows, lockOnDisconnect, requireAuthBeforeConnect, blockHostInput, androidKeepUnlocked, androidDimScreen, androidBottomNav, themeMode, lightTheme, uiFont
        case portForwards, autoSwitchRelay, aggressivePunch, idlePrewarmMode, punchStrength, tunnelServer, tunnelPort
        case tunnelRoom, hasTunnelToken, hasPassword, relayPoolIds, relayPool
        case selectedDisplayId, displayOverrides
        case enableCursorCache, swapCmdCtrl
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        ctrlAddr = (try? c.decodeIfPresent(String.self, forKey: .ctrlAddr)) ?? ""
        ctrlToken = (try? c.decodeIfPresent(String.self, forKey: .ctrlToken)) ?? ""
        profileId = (try? c.decodeIfPresent(String.self, forKey: .profileId)) ?? ""
        profileName = (try? c.decodeIfPresent(String.self, forKey: .profileName)) ?? ""
        hostOs = try? c.decodeIfPresent(String.self, forKey: .hostOs)
        sessionProtocol = (try? c.decodeIfPresent(String.self, forKey: .sessionProtocol)) ?? "stream"
        host = (try? c.decodeIfPresent(String.self, forKey: .host)) ?? ""
        port = (try? c.decodeIfPresent(Int.self, forKey: .port)) ?? 0
        username = (try? c.decodeIfPresent(String.self, forKey: .username)) ?? ""
        domain = (try? c.decodeIfPresent(String.self, forKey: .domain)) ?? ""
        password = (try? c.decodeIfPresent(String.self, forKey: .password)) ?? ""
        unlockPassword = (try? c.decodeIfPresent(String.self, forKey: .unlockPassword)) ?? ""
        authToken = (try? c.decodeIfPresent(String.self, forKey: .authToken)) ?? ""
        transportMode = (try? c.decodeIfPresent(String.self, forKey: .transportMode)) ?? ""
        width = (try? c.decodeIfPresent(Int.self, forKey: .width)) ?? 0
        height = (try? c.decodeIfPresent(Int.self, forKey: .height)) ?? 0
        hostScreenWidth = (try? c.decodeIfPresent(Int.self, forKey: .hostScreenWidth)) ?? 0
        hostScreenHeight = (try? c.decodeIfPresent(Int.self, forKey: .hostScreenHeight)) ?? 0
        androidResolutionMode = try? c.decodeIfPresent(String.self, forKey: .androidResolutionMode)
        linuxScaleMode = try? c.decodeIfPresent(String.self, forKey: .linuxScaleMode)
        scalePercent = (try? c.decodeIfPresent(Int.self, forKey: .scalePercent)) ?? 0
        fullscreen = (try? c.decodeIfPresent(Bool.self, forKey: .fullscreen)) ?? false
        redirectAudio = (try? c.decodeIfPresent(Bool.self, forKey: .redirectAudio)) ?? true
        audioVolume = clampAudioVolume((try? c.decodeIfPresent(Int.self, forKey: .audioVolume)) ?? 100)
        muteWhenUnfocused = (try? c.decodeIfPresent(Bool.self, forKey: .muteWhenUnfocused)) ?? false
        microphoneCodec = normalizeMicrophoneCodec(try? c.decodeIfPresent(String.self, forKey: .microphoneCodec))
        showMicFloatingButton = (try? c.decodeIfPresent(Bool.self, forKey: .showMicFloatingButton)) ?? false
        redirectClipboard = (try? c.decodeIfPresent(Bool.self, forKey: .redirectClipboard)) ?? true
        dynamicResolution = (try? c.decodeIfPresent(Bool.self, forKey: .dynamicResolution)) ?? true
        interceptSystemKeys = (try? c.decodeIfPresent(Bool.self, forKey: .interceptSystemKeys)) ?? true
        streamFps = (try? c.decodeIfPresent(Int.self, forKey: .streamFps)) ?? 60
        targetBitrateMbps = (try? c.decodeIfPresent(Int.self, forKey: .targetBitrateMbps)) ?? 0
        preferHevc = (try? c.decodeIfPresent(Bool.self, forKey: .preferHevc)) ?? true
        videoEncoder = normalizeViewerVideoEncoder(try? c.decodeIfPresent(String.self, forKey: .videoEncoder))
        hostVideoEncoders = (try? c.decodeIfPresent(HostVideoEncoderCapabilities.self, forKey: .hostVideoEncoders)) ?? HostVideoEncoderCapabilities()
        useVirtualDisplay = (try? c.decodeIfPresent(Bool.self, forKey: .useVirtualDisplay)) ?? true
        privacyScreen = (try? c.decodeIfPresent(Bool.self, forKey: .privacyScreen)) ?? false
        autoUnlockWindows = (try? c.decodeIfPresent(Bool.self, forKey: .autoUnlockWindows)) ?? true
        lockOnDisconnect = (try? c.decodeIfPresent(Bool.self, forKey: .lockOnDisconnect)) ?? false
        requireAuthBeforeConnect = (try? c.decodeIfPresent(Bool.self, forKey: .requireAuthBeforeConnect)) ?? false
        blockHostInput = (try? c.decodeIfPresent(Bool.self, forKey: .blockHostInput)) ?? false
        androidKeepUnlocked = (try? c.decodeIfPresent(Bool.self, forKey: .androidKeepUnlocked)) ?? false
        androidDimScreen = (try? c.decodeIfPresent(Bool.self, forKey: .androidDimScreen)) ?? false
        androidBottomNav = (try? c.decodeIfPresent(Bool.self, forKey: .androidBottomNav)) ?? false
        themeMode = try? c.decodeIfPresent(String.self, forKey: .themeMode)
        lightTheme = (try? c.decodeIfPresent(Bool.self, forKey: .lightTheme)) ?? false
        uiFont = (try? c.decodeIfPresent(String.self, forKey: .uiFont)).map { normalizeViewerFontFamily($0) }
        portForwards = try? c.decodeIfPresent([ViewerPortForwardRule].self, forKey: .portForwards)
        autoSwitchRelay = (try? c.decodeIfPresent(Bool.self, forKey: .autoSwitchRelay)) ?? true
        aggressivePunch = (try? c.decodeIfPresent(Bool.self, forKey: .aggressivePunch)) ?? true
        idlePrewarmMode = (try? c.decodeIfPresent(String.self, forKey: .idlePrewarmMode)) ?? "lan"
        if idlePrewarmMode.isEmpty || idlePrewarmMode == "light" { idlePrewarmMode = "lan" }
        let decodedStrength = try? c.decodeIfPresent(String.self, forKey: .punchStrength)
        if let ds = decodedStrength, !ds.isEmpty {
            punchStrength = (ds == "standard") ? "gentle" : ds
        } else {
            punchStrength = aggressivePunch ? "auto" : "gentle"
        }
        tunnelServer = (try? c.decodeIfPresent(String.self, forKey: .tunnelServer)) ?? ""
        tunnelPort = (try? c.decodeIfPresent(Int.self, forKey: .tunnelPort)) ?? 0
        tunnelRoom = (try? c.decodeIfPresent(String.self, forKey: .tunnelRoom)) ?? ""
        hasTunnelToken = (try? c.decodeIfPresent(Bool.self, forKey: .hasTunnelToken)) ?? false
        hasPassword = (try? c.decodeIfPresent(Bool.self, forKey: .hasPassword)) ?? !password.isEmpty
        relayPoolIds = (try? c.decodeIfPresent([String].self, forKey: .relayPoolIds)) ?? []
        relayPool = (try? c.decodeIfPresent([ViewerRelayPoolEntry].self, forKey: .relayPool)) ?? []
        selectedDisplayId = (try? c.decodeIfPresent(String.self, forKey: .selectedDisplayId)) ?? ""
        displayOverrides = (try? c.decodeIfPresent([String: ViewerDisplayOverrideConfig].self, forKey: .displayOverrides)) ?? [:]
        enableCursorCache = (try? c.decodeIfPresent(Bool.self, forKey: .enableCursorCache)) ?? true
        swapCmdCtrl = (try? c.decodeIfPresent(Bool.self, forKey: .swapCmdCtrl)) ?? false
        applyInitDefaultsIfNeeded()
    }
}

public struct ViewerTelemetry: Equatable, Sendable {
    public var connected: Bool = false
    public var modeLabel: String = "连接中"
    public var activeRoute: String = ""
    public var activeAddr: String = ""
    public var peerFingerprintShort: String = ""
    public var rttMs: Double = -1
    public var minRttMs: Double = -1
    public var jitterMs: Double = -1
    public var lossPct: Double = 0
    public var retransTotal: Int64 = -1
    public var rxBytesPerSec: UInt64 = 0
    public var txBytesPerSec: UInt64 = 0
    public var totalRxBytes: UInt64 = 0
    public var totalTxBytes: UInt64 = 0
    public var startedAtMs: Int64 = 0
    public var notice: String = ""
    public var relayDisabled: Bool = false
    public var reverseForwardUnsupported: Bool = false
    public var routes: [ViewerRouteItem] = []
    public var portForwards: [ViewerPortForwardRule] = []
    public var portForwardStatuses: [ViewerPortForwardStatus] = []
    public var sessionProtocol: String?
    public var transportMode: String?
    public var autoSwitchRelay: Bool?
    public var aggressivePunch: Bool?
    public var idlePrewarmMode: String?
    public var punchStrength: String?
    public var tunnelServer: String?
    public var tunnelPort: Int?
    public var tunnelRoom: String?
    public var hasTunnelToken: Bool?
    public var hasPassword: Bool?
    public var relayPoolIds: [String]?
    public var relayPool: [ViewerRelayPoolEntry]?
    public var uiFont: String?

    // Local decode/stream metrics
    public var hostLossPct: Double = -1
    public var hostCwndKB: Int = 0
    public var hostCapKbps: UInt32 = 0
    public var hostRetransTotal: Int64 = -1
    public var decodeFps: Double = 0
    public var streamBitrateMbps: Double = 0
    public var captureWidth: Int = 0
    public var captureHeight: Int = 0
    public var streamWidth: Int = 0
    public var streamHeight: Int = 0
    public var isHevc: Bool = false

    public init() {}
}

public struct ViewerStreamConfigPayload: Codable, Equatable, Sendable {
    public var width: Int?
    public var height: Int?
    public var hostScreenWidth: Int?
    public var hostScreenHeight: Int?
    public var androidResolutionMode: String?
    public var linuxScaleMode: String?
    public var scalePercent: Int?
    public var streamFps: Int?
    public var targetBitrateMbps: Int?
    public var preferHevc: Bool?
    public var videoEncoder: String?
    public var useVirtualDisplay: Bool?
    public var privacyScreen: Bool?
    public var redirectAudio: Bool?
    public var audioVolume: Int?
    public var muteWhenUnfocused: Bool?
    public var microphoneCodec: String?
    public var showMicFloatingButton: Bool?
    public var redirectClipboard: Bool?
    public var lockOnDisconnect: Bool?
    public var requireAuthBeforeConnect: Bool?
    public var blockHostInput: Bool?
    public var androidKeepUnlocked: Bool?
    public var androidDimScreen: Bool?
    public var androidBottomNav: Bool?
    public var selectedDisplayId: String?
    public var displayOverrides: [String: ViewerDisplayOverrideConfig]?
}

public enum ViewerControlInboundMessage: Equatable, Sendable {
    case stats(telemetry: ViewerTelemetry, themeMode: String?, lightTheme: Bool?)
    case reconnect(host: String, port: Int)
    case hostUpdating(waitSec: Int, message: String)
    case sessionEnded(reason: String, by: String, message: String)
    case setIntercept(enabled: Bool)
    case setTheme(mode: String?, lightTheme: Bool?)
    case setFont(uiFont: String?)
    case streamConfig(ViewerStreamConfigPayload)
    case noticeAlert(cmd: String, message: String)
    case focus
    case close
    case unknown(String)
}

private struct RawControlEnvelope: Decodable {
    var cmd: String
    // stats fields
    var connected: Bool?
    var modeLabel: String?
    var activeRoute: String?
    var activeAddr: String?
    var rttMs: Double?
    var minRttMs: Double?
    var jitterMs: Double?
    var lossPct: Double?
    var rxBytesPerSec: UInt64?
    var txBytesPerSec: UInt64?
    var totalRxBytes: UInt64?
    var totalTxBytes: UInt64?
    var startedAtMs: Int64?
    var retransTotal: Int64?
    var peerFingerprintShort: String?
    var notice: String?
    var relayDisabled: Bool?
    var routes: [ViewerRouteItem]?
    var portForwards: [ViewerPortForwardRule]?
    var portForwardStatuses: [ViewerPortForwardStatus]?
    var reverseForwardUnsupported: Bool?
    var themeMode: String?
    var lightTheme: Bool?
    var uiFont: String?
    var sessionProtocol: String?
    var transportMode: String?
    var autoSwitchRelay: Bool?
    var aggressivePunch: Bool?
    var idlePrewarmMode: String?
    var punchStrength: String?
    var tunnelServer: String?
    var tunnelPort: Int?
    var tunnelRoom: String?
    var hasTunnelToken: Bool?
    var hasPassword: Bool?
    var relayPoolIds: [String]?
    var relayPool: [ViewerRelayPoolEntry]?
    // reconnect
    var host: String?
    var port: Int?
    // host_updating / notices / session_ended
    var waitSec: Int?
    var message: String?
    var reason: String?
    var by: String?
    // set_intercept
    var enabled: Bool?
    // stream_config
    var width: Int?
    var height: Int?
    var hostScreenWidth: Int?
    var hostScreenHeight: Int?
    var androidResolutionMode: String?
    var linuxScaleMode: String?
    var scalePercent: Int?
    var streamFps: Int?
    var targetBitrateMbps: Int?
    var preferHevc: Bool?
    var videoEncoder: String?
    var useVirtualDisplay: Bool?
    var privacyScreen: Bool?
    var redirectAudio: Bool?
    var audioVolume: Int?
    var muteWhenUnfocused: Bool?
    var microphoneCodec: String?
    var showMicFloatingButton: Bool?
    var redirectClipboard: Bool?
    var lockOnDisconnect: Bool?
    var requireAuthBeforeConnect: Bool?
    var blockHostInput: Bool?
    var androidKeepUnlocked: Bool?
    var androidDimScreen: Bool?
    var androidBottomNav: Bool?
    var selectedDisplayId: String?
    var displayOverrides: [String: ViewerDisplayOverrideConfig]?
}

public enum ViewerControlCodec {
    public static func parseInboundJSONLine(_ line: String) -> ViewerControlInboundMessage? {
        guard let data = line.data(using: .utf8), !data.isEmpty else { return nil }
        guard let raw = try? JSONDecoder().decode(RawControlEnvelope.self, from: data) else {
            return nil
        }
        switch raw.cmd {
        case "stats":
            var tm = ViewerTelemetry()
            tm.connected = raw.connected ?? false
            tm.modeLabel = raw.modeLabel ?? ""
            tm.activeRoute = raw.activeRoute ?? ""
            tm.activeAddr = raw.activeAddr ?? ""
            tm.rttMs = raw.rttMs ?? -1
            tm.minRttMs = raw.minRttMs ?? -1
            tm.jitterMs = raw.jitterMs ?? -1
            tm.lossPct = raw.lossPct ?? 0
            tm.retransTotal = raw.retransTotal ?? -1
            tm.rxBytesPerSec = raw.rxBytesPerSec ?? 0
            tm.txBytesPerSec = raw.txBytesPerSec ?? 0
            tm.totalRxBytes = raw.totalRxBytes ?? 0
            tm.totalTxBytes = raw.totalTxBytes ?? 0
            tm.startedAtMs = raw.startedAtMs ?? 0
            tm.peerFingerprintShort = raw.peerFingerprintShort ?? ""
            tm.notice = raw.notice ?? ""
            tm.relayDisabled = raw.relayDisabled ?? false
            tm.reverseForwardUnsupported = raw.reverseForwardUnsupported ?? false
            tm.routes = raw.routes ?? []
            tm.portForwards = raw.portForwards ?? []
            tm.portForwardStatuses = raw.portForwardStatuses ?? []
            tm.sessionProtocol = raw.sessionProtocol
            tm.transportMode = raw.transportMode
            tm.autoSwitchRelay = raw.autoSwitchRelay
            tm.aggressivePunch = raw.aggressivePunch
            tm.idlePrewarmMode = raw.idlePrewarmMode
            tm.punchStrength = raw.punchStrength
            tm.tunnelServer = raw.tunnelServer
            tm.tunnelPort = raw.tunnelPort
            tm.tunnelRoom = raw.tunnelRoom
            tm.hasTunnelToken = raw.hasTunnelToken
            tm.hasPassword = raw.hasPassword
            tm.relayPoolIds = raw.relayPoolIds
            tm.relayPool = raw.relayPool
            tm.uiFont = raw.uiFont.map { normalizeViewerFontFamily($0) }
            return .stats(telemetry: tm, themeMode: raw.themeMode, lightTheme: raw.lightTheme)

        case "reconnect":
            return .reconnect(host: raw.host ?? "", port: raw.port ?? 0)

        case "host_updating":
            return .hostUpdating(waitSec: raw.waitSec ?? 25, message: raw.message ?? "主机正在更新，请稍候...")

        case "session_ended":
            return .sessionEnded(
                reason: raw.reason ?? "kicked",
                by: raw.by ?? "",
                message: raw.message ?? ""
            )

        case "set_intercept":
            return .setIntercept(enabled: raw.enabled ?? false)

        case "set_theme":
            return .setTheme(mode: raw.themeMode, lightTheme: raw.lightTheme)

        case "set_font":
            return .setFont(uiFont: raw.uiFont.map { normalizeViewerFontFamily($0) })

        case "stream_config":
            return .streamConfig(ViewerStreamConfigPayload(
                width: raw.width,
                height: raw.height,
                hostScreenWidth: raw.hostScreenWidth,
                hostScreenHeight: raw.hostScreenHeight,
                androidResolutionMode: raw.androidResolutionMode,
                linuxScaleMode: raw.linuxScaleMode,
                scalePercent: raw.scalePercent,
                streamFps: raw.streamFps,
                targetBitrateMbps: raw.targetBitrateMbps,
                preferHevc: raw.preferHevc,
                videoEncoder: raw.videoEncoder.map { normalizeViewerVideoEncoder($0) },
                useVirtualDisplay: raw.useVirtualDisplay,
                privacyScreen: raw.privacyScreen,
                redirectAudio: raw.redirectAudio,
                audioVolume: raw.audioVolume.map { clampAudioVolume($0) },
                muteWhenUnfocused: raw.muteWhenUnfocused,
                microphoneCodec: raw.microphoneCodec.map { normalizeMicrophoneCodec($0) },
                showMicFloatingButton: raw.showMicFloatingButton,
                redirectClipboard: raw.redirectClipboard,
                lockOnDisconnect: raw.lockOnDisconnect,
                requireAuthBeforeConnect: raw.requireAuthBeforeConnect,
                blockHostInput: raw.blockHostInput,
                androidKeepUnlocked: raw.androidKeepUnlocked,
                androidDimScreen: raw.androidDimScreen,
                androidBottomNav: raw.androidBottomNav,
                selectedDisplayId: raw.selectedDisplayId,
                displayOverrides: raw.displayOverrides
            ))

        case "route_switch_failed", "port_forwards_failed", "file_transfer_notice":
            return .noticeAlert(cmd: raw.cmd, message: raw.message ?? "")

        case "focus":
            return .focus

        case "close":
            return .close

        default:
            return .unknown(raw.cmd)
        }
    }
}

// MARK: - Binary Wire Decoders & Encoders (matches stream_protocol.hpp)

public struct DirectStreamVideoInfo: Equatable, Sendable {
    public let captureWidth: Int
    public let captureHeight: Int
    public let streamWidth: Int
    public let streamHeight: Int
    public let fps: Int
    public let isHevc: Bool
    public let discreteResolution: Bool
    public let cursorRefHeightPx: Int
    public let hostScalePercent: Int

    public init(
        captureWidth: Int,
        captureHeight: Int,
        streamWidth: Int,
        streamHeight: Int,
        fps: Int,
        isHevc: Bool,
        discreteResolution: Bool = false,
        cursorRefHeightPx: Int = 0,
        hostScalePercent: Int = 0
    ) {
        self.captureWidth = captureWidth
        self.captureHeight = captureHeight
        self.streamWidth = streamWidth
        self.streamHeight = streamHeight
        self.fps = fps
        self.isHevc = isHevc
        self.discreteResolution = discreteResolution
        self.cursorRefHeightPx = cursorRefHeightPx
        self.hostScalePercent = hostScalePercent
    }
}

public struct DirectStreamCursorMetrics: Equatable, Sendable {
    public let cursorRefHeightPx: Int
    public let hostScalePercent: Int

    public init(cursorRefHeightPx: Int, hostScalePercent: Int) {
        self.cursorRefHeightPx = cursorRefHeightPx
        self.hostScalePercent = hostScalePercent
    }
}

public struct DirectStreamVideoFrame: Equatable, Sendable {
    public let isIdr: Bool
    public let isHevc: Bool
    public let ptsUs: UInt64
    public let seq: UInt32
    public let annexBData: Data
}

public struct DirectStreamCursorPacket: Equatable, Sendable {
    public let visible: Bool
    public let hasPosition: Bool
    public let hasShape: Bool
    public let shapeRef: Bool
    public let cacheStore: Bool
    public let x: UInt16
    public let y: UInt16
    public let shapeWidth: UInt16
    public let shapeHeight: UInt16
    public let hotX: UInt16
    public let hotY: UInt16
    public let shapeHash: UInt32
    public let shapeSeq: UInt8
    public let rgba: Data
}

public struct DirectStreamAudioInfo: Equatable, Sendable {
    public let codec: UInt8
    public let sampleRate: UInt32
    public let channels: Int
    public let bitsPerSample: Int
    public let codecConfig: Data
}

public struct DirectStreamAudioFrame: Equatable, Sendable {
    public let ptsUs: UInt64
    public let seq: UInt32
    public let discontinuity: Bool
    public let data: Data
}

public struct DirectStreamTunnelMetrics: Equatable, Sendable {
    public let hostLossPercent: Double
    public let hostCwndKB: Int
    public let rttMs: Int
    public let hostCapKbps: UInt32
    public let effLossPercent: Double
    public let hostRetransTotal: Int64
}

public enum DirectStreamCaretFlags {
    public static let valid: UInt8 = 0x01
    public static let imeShown: UInt8 = 0x02
}

public struct DirectStreamCaretPos: Equatable, Sendable {
    public let valid: Bool
    public let imeShown: Bool
    public let x: UInt16
    public let y: UInt16
    public let height: UInt16

    public init(valid: Bool = false, imeShown: Bool = false, x: UInt16 = 0, y: UInt16 = 0, height: UInt16 = 18) {
        self.valid = valid
        self.imeShown = imeShown
        self.x = x
        self.y = y
        self.height = height
    }
}

public struct ViewerSessionEndedInfo: Equatable, Sendable {
    public let reason: String
    public let by: String
}

public struct ViewerHostAwaitingConsentInfo: Equatable, Sendable {
    public let hostName: String
    public let timeoutSec: Int

    public init(hostName: String = "", timeoutSec: Int = 45) {
        self.hostName = hostName
        self.timeoutSec = timeoutSec
    }
}

public enum ViewerWireCodec {
    public static func encodeVideoConfig(
        width: Int,
        height: Int,
        fps: Int,
        bitrateMbps: Int,
        preferHevc: Bool,
        useVirtualDisplay: Bool,
        privacyScreen: Bool,
        enableCursorCache: Bool,
        redirectAudio: Bool,
        lockOnDisconnect: Bool,
        streamScalePercent: Int,
        blockHostInput: Bool = false,
        androidResolutionMode: Int = AndroidResolutionWireMode.none,
        linuxScaleMode: Int = LinuxScaleWireMode.none
    ) -> Data {
        let isAndroidWire = (androidResolutionMode != AndroidResolutionWireMode.none)
        let isLinuxScaleWire = (!isAndroidWire && linuxScaleMode != LinuxScaleWireMode.none)
        let clamped: (width: Int, height: Int)
        if isAndroidWire {
            let cw = width == 0 ? 0 : min(max(width & ~1, 256), 3840)
            let ch = height == 0 ? 0 : min(max(height & ~1, 256), 3840)
            clamped = (cw, ch)
        } else {
            clamped = clampSymmetricStreamEnvelope(width: width, height: height)
        }
        let cfps = UInt8(min(max(fps, 15), 120))
        let cbps = UInt8(hudEffectiveBitrateMbps(bitrateMbps))
        let cscale: UInt16 = streamScalePercent <= 0 ? 0 : UInt16(min(max(streamScalePercent, 100), 300))
        let effPriv = useVirtualDisplay && privacyScreen

        var flags: UInt8 = 0
        if preferHevc { flags |= ConfigFlags.hevc }
        if useVirtualDisplay { flags |= ConfigFlags.virtualDisplay }
        if effPriv { flags |= ConfigFlags.privacyScreen }
        if enableCursorCache { flags |= ConfigFlags.cursorCache }
        if redirectAudio { flags |= ConfigFlags.audioRedirect }
        if lockOnDisconnect { flags |= ConfigFlags.lockOnDisconnect }
        if blockHostInput { flags |= ConfigFlags.blockHostInput }

        var out = Data(capacity: (isAndroidWire || isLinuxScaleWire) ? 10 : 9)
        writeUInt16BE(UInt16(clamped.width), into: &out)
        writeUInt16BE(UInt16(clamped.height), into: &out)
        out.append(cfps)
        out.append(cbps)
        out.append(flags)
        writeUInt16BE(cscale, into: &out)
        if isAndroidWire {
            out.append(UInt8(min(max(androidResolutionMode, 0), 255)))
        } else if isLinuxScaleWire {
            out.append(UInt8(min(max(linuxScaleMode, 0), 255)))
        }
        return out
    }

    public static func parseVideoInfo(_ data: Data) -> DirectStreamVideoInfo? {
        guard data.count >= 10 else { return nil }
        let base = data.startIndex
        let refHeightPx = data.count >= 14 ? Int(readUInt16BE(data, offset: 10)) : 0
        let hostScale = data.count >= 14 ? Int(readUInt16BE(data, offset: 12)) : 0
        return DirectStreamVideoInfo(
            captureWidth: max(1, Int(readUInt16BE(data, offset: 0))),
            captureHeight: max(1, Int(readUInt16BE(data, offset: 2))),
            streamWidth: max(1, Int(readUInt16BE(data, offset: 4))),
            streamHeight: max(1, Int(readUInt16BE(data, offset: 6))),
            fps: Int(data[base + 8]),
            isHevc: (data[base + 9] & StreamProtocol.videoInfoFlagHevc) != 0,
            discreteResolution: (data[base + 9] & StreamProtocol.videoInfoFlagDiscreteResolution) != 0,
            cursorRefHeightPx: refHeightPx,
            hostScalePercent: hostScale
        )
    }

    public static func parseCursorMetrics(_ data: Data) -> DirectStreamCursorMetrics? {
        guard data.count >= 4 else { return nil }
        return DirectStreamCursorMetrics(
            cursorRefHeightPx: Int(readUInt16BE(data, offset: 0)),
            hostScalePercent: Int(readUInt16BE(data, offset: 2))
        )
    }

    public static func parseVideoFrame(_ data: Data) -> DirectStreamVideoFrame? {
        guard data.count > 13 else { return nil }
        let base = data.startIndex
        let flags = data[base]
        return DirectStreamVideoFrame(
            isIdr: (flags & VideoFlags.idr) != 0,
            isHevc: (flags & VideoFlags.hevc) != 0,
            ptsUs: readUInt64BE(data, offset: 1),
            seq: readUInt32BE(data, offset: 9),
            annexBData: data.subdata(in: (base + 13)..<data.endIndex)
        )
    }

    public static func parseCursorState(_ data: Data) -> DirectStreamCursorPacket? {
        guard data.count >= 13 else { return nil }
        let base = data.startIndex
        let flags = data[base]
        let visible = (flags & CursorFlags.visible) != 0
        let hasPosition = (flags & CursorFlags.noPos) == 0
        let hasShape = (flags & CursorFlags.hasShape) != 0
        let shapeRef = (flags & CursorFlags.shapeRef) != 0
        let cacheStore = (flags & CursorFlags.cacheStore) != 0
        let x = readUInt16BE(data, offset: 1)
        let y = readUInt16BE(data, offset: 3)
        let shapeW = readUInt16BE(data, offset: 5)
        let shapeH = readUInt16BE(data, offset: 7)
        let hotX = readUInt16BE(data, offset: 9)
        let hotY = readUInt16BE(data, offset: 11)

        var off = 13
        var shapeHash: UInt32 = 0
        var shapeSeq: UInt8 = 0
        if shapeRef || cacheStore {
            guard data.count >= 18 else { return nil }
            shapeHash = readUInt32BE(data, offset: 13)
            shapeSeq = data[base + 17]
            off = 18
        }
        var rgba = Data()
        if hasShape {
            let expected = Int(shapeW) * Int(shapeH) * 4
            guard expected > 0, data.count >= off + expected else { return nil }
            rgba = data.subdata(in: (base + off)..<(base + off + expected))
        }
        return DirectStreamCursorPacket(
            visible: visible,
            hasPosition: hasPosition,
            hasShape: hasShape,
            shapeRef: shapeRef,
            cacheStore: cacheStore,
            x: x,
            y: y,
            shapeWidth: shapeW,
            shapeHeight: shapeH,
            hotX: hotX,
            hotY: hotY,
            shapeHash: shapeHash,
            shapeSeq: shapeSeq,
            rgba: rgba
        )
    }

    public static func parseAudioInfo(_ data: Data) -> DirectStreamAudioInfo? {
        guard data.count >= 8 else { return nil }
        let base = data.startIndex
        let codec = data[base]
        var sr = readUInt32BE(data, offset: 1)
        if sr < 8000 || sr > 192_000 { sr = 48_000 }
        let channels = (data[base + 5] == 1) ? 1 : 2
        let bits = data[base + 6] != 0 ? Int(data[base + 6]) : 16
        let cfgLen = Int(data[base + 7])
        guard data.count >= 8 + cfgLen else { return nil }
        let cfg = cfgLen > 0 ? data.subdata(in: (base + 8)..<(base + 8 + cfgLen)) : Data()
        return DirectStreamAudioInfo(
            codec: codec,
            sampleRate: sr,
            channels: channels,
            bitsPerSample: bits,
            codecConfig: cfg
        )
    }

    public static func parseAudioFrame(_ data: Data) -> DirectStreamAudioFrame? {
        guard data.count > 13 else { return nil }
        let base = data.startIndex
        return DirectStreamAudioFrame(
            ptsUs: readUInt64BE(data, offset: 0),
            seq: readUInt32BE(data, offset: 8),
            discontinuity: (data[base + 12] & AudioFlags.discontinuity) != 0,
            data: data.subdata(in: (base + 13)..<data.endIndex)
        )
    }

    public static func parseTunnelMetrics(_ data: Data) -> DirectStreamTunnelMetrics? {
        guard data.count >= 10 else { return nil }
        let effLoss = data.count >= 12 ? Double(readUInt16BE(data, offset: 10)) / 100.0 : -1.0
        let retrans = data.count >= 16 ? Int64(readUInt32BE(data, offset: 12)) : -1
        return DirectStreamTunnelMetrics(
            hostLossPercent: Double(readUInt16BE(data, offset: 0)) / 100.0,
            hostCwndKB: Int(readUInt16BE(data, offset: 2)),
            rttMs: Int(readUInt16BE(data, offset: 4)),
            hostCapKbps: readUInt32BE(data, offset: 6),
            effLossPercent: effLoss,
            hostRetransTotal: retrans
        )
    }

    public static func parseCaretPos(_ data: Data) -> DirectStreamCaretPos? {
        guard data.count >= 7 else { return nil }
        let base = data.startIndex
        let flags = data[base]
        return DirectStreamCaretPos(
            valid: (flags & DirectStreamCaretFlags.valid) != 0,
            imeShown: (flags & DirectStreamCaretFlags.imeShown) != 0,
            x: readUInt16BE(data, offset: 1),
            y: readUInt16BE(data, offset: 3),
            height: readUInt16BE(data, offset: 5)
        )
    }

    private struct RawHostAwaitingConsent: Decodable {
        var host: String?
        var timeoutSec: Int?
    }

    public static func parseHostAwaitingConsent(_ data: Data) -> ViewerHostAwaitingConsentInfo {
        guard let decoded = try? JSONDecoder().decode(RawHostAwaitingConsent.self, from: data) else {
            return ViewerHostAwaitingConsentInfo()
        }
        let cleanHost = (decoded.host ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let sec = min(max(decoded.timeoutSec ?? 45, 10), 120)
        return ViewerHostAwaitingConsentInfo(hostName: cleanHost, timeoutSec: sec)
    }

    public static func normalizeSessionEndedReason(_ reason: String) -> String {
        switch reason.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "taken_over":
            return "taken_over"
        case "consent_rejected":
            return "consent_rejected"
        case "consent_timeout":
            return "consent_timeout"
        case "host_locked":
            return "host_locked"
        case "control_denied":
            return "control_denied"
        case "peer_unpaired":
            return "peer_unpaired"
        default:
            return "kicked"
        }
    }

    private struct RawSessionEnded: Decodable {
        var reason: String?
        var by: String?
    }

    public static func parseSessionEnded(_ data: Data) -> ViewerSessionEndedInfo {
        if let decoded = try? JSONDecoder().decode(RawSessionEnded.self, from: data) {
            let normReason = normalizeSessionEndedReason(decoded.reason ?? "")
            return ViewerSessionEndedInfo(reason: normReason, by: decoded.by ?? "")
        }
        return ViewerSessionEndedInfo(reason: "kicked", by: "")
    }

    public static func formatSessionEndedMessage(reason: String, by: String) -> String {
        switch normalizeSessionEndedReason(reason) {
        case "taken_over":
            return by.isEmpty ? "当前远控已被其他设备接管" : "当前远控已被 \(by) 接管"
        case "consent_rejected":
            return by.isEmpty ? "对方拒绝了屏幕共享授权" : "\(by) 拒绝了屏幕共享授权"
        case "consent_timeout":
            return by.isEmpty ? "等待对方确认屏幕共享超时" : "等待 \(by) 确认屏幕共享超时"
        case "host_locked":
            return by.isEmpty ? "被控端已锁屏，无法启用屏幕共享" : "\(by) 已锁屏，无法启用屏幕共享"
        case "control_denied":
            return by.isEmpty ? "对方未允许你控制此设备" : "\(by) 未允许你控制此设备"
        case "peer_unpaired":
            return by.isEmpty ? "对方已解除与本机的配对，连接已断开" : "\(by) 已解除与本机的配对，连接已断开"
        default:
            return by.isEmpty ? "当前远控已被远程断开" : "当前远控已被 \(by) 远程断开"
        }
    }

    public static let keyFlagDown: UInt8 = 0x01
    public static let keyFlagExtended: UInt8 = 0x02
    public static let keyFlagHasNumLock: UInt8 = 0x04
    public static let keyFlagNumLockOn: UInt8 = 0x08

    public static func encodeKeyEvent(
        scancode: UInt16,
        isDown: Bool,
        extended: Bool,
        hasNumLock: Bool = false,
        numLockOn: Bool = false
    ) -> Data {
        var out = Data(capacity: 3)
        writeUInt16BE(scancode, into: &out)
        var flags: UInt8 = 0
        if isDown { flags |= keyFlagDown }
        if extended { flags |= keyFlagExtended }
        if hasNumLock {
            flags |= keyFlagHasNumLock
            if numLockOn { flags |= keyFlagNumLockOn }
        }
        out.append(flags)
        return out
    }

    public static func encodeMouseMove(x: UInt16, y: UInt16) -> Data {
        var out = Data(capacity: 4)
        writeUInt16BE(x, into: &out)
        writeUInt16BE(y, into: &out)
        return out
    }

    public static func encodeMouseButton(button: UInt8, isDown: Bool, x: UInt16, y: UInt16) -> Data {
        var out = Data(capacity: 6)
        out.append(button)
        out.append(isDown ? 1 : 0)
        writeUInt16BE(x, into: &out)
        writeUInt16BE(y, into: &out)
        return out
    }

    public static func encodeMouseScroll(dx: Int16, dy: Int16) -> Data {
        var out = Data(capacity: 4)
        writeInt16BE(dx, into: &out)
        writeInt16BE(dy, into: &out)
        return out
    }

    public static func encodeSpecialAction(_ action: UInt8) -> Data {
        Data([action])
    }

    public static func encodeUnlockPayload(_ password: String) -> Data {
        boundedUTF8Data(password, maxBytes: ViewerProtocolLimits.maxUnlockPasswordBytes)
    }

    public static func encodeClipboardPayload(_ utf8: String) -> Data {
        boundedUTF8Data(utf8, maxBytes: ProtocolLimits.maxClipboardUtf8Bytes)
    }

    public static func encodeTextInput(_ utf8: String) -> Data {
        boundedUTF8Data(utf8, maxBytes: ProtocolLimits.maxTextInputUtf8Bytes)
    }
}

// MARK: - Clipboard Normalization & Coordinate Mapping

public func normalizeClipboardLf(_ text: String) -> String {
    text.replacingOccurrences(of: "\r\n", with: "\n")
        .replacingOccurrences(of: "\r", with: "\n")
}

public func normalizeClipboardCrLf(_ text: String) -> String {
    normalizeClipboardLf(text).replacingOccurrences(of: "\n", with: "\r\n")
}

public func sanitizeInboundClipboardText(_ body: Data) -> String {
    guard !body.isEmpty else { return "" }
    var text = String(data: body, encoding: .utf8) ?? String(decoding: body, as: UTF8.self)
    if text.hasPrefix("\u{FEFF}") {
        text.removeFirst()
    }
    text = text.replacingOccurrences(of: "\0", with: "")
    return normalizeClipboardLf(text)
}

public func boundedClipboardLf(
    _ lfText: String,
    maxUtf8Bytes: Int = ProtocolLimits.maxClipboardUtf8Bytes
) -> String {
    let data = boundedUTF8Data(lfText, maxBytes: maxUtf8Bytes)
    guard !data.isEmpty else { return "" }
    return String(data: data, encoding: .utf8) ?? String(decoding: data, as: UTF8.self)
}

public enum ViewerVideoFrameDecision: Equatable, Sendable {
    case decode
    case dropAndRequestIdr
}

public struct ViewerVideoSequenceGate: Sendable {
    public private(set) var hasLastFedSeq: Bool = false
    public private(set) var lastFedSeq: UInt32 = 0
    public private(set) var awaitingIdr: Bool = true

    public init() {}

    public mutating func reset(awaitingIdr: Bool = true) {
        hasLastFedSeq = false
        lastFedSeq = 0
        self.awaitingIdr = awaitingIdr
    }

    public mutating func evaluate(seq: UInt32, isIdr: Bool) -> ViewerVideoFrameDecision {
        if isIdr {
            awaitingIdr = false
            hasLastFedSeq = true
            lastFedSeq = seq
            return .decode
        }
        if awaitingIdr {
            return .dropAndRequestIdr
        }
        if hasLastFedSeq && seq != (lastFedSeq &+ 1) {
            awaitingIdr = true
            return .dropAndRequestIdr
        }
        hasLastFedSeq = true
        lastFedSeq = seq
        return .decode
    }
}

/// Tracks clean `Ctrl+Option` chord press-and-release so releasing either modifier first
/// reliably toggles temporary shortcut bypass unless polluted by another key or Shift/Cmd.
public struct ViewerShortcutEscapeState: Sendable {
    private var ctrlOptArmed: Bool = false
    private var chordPolluted: Bool = false

    public init() {}

    public mutating func reset() {
        ctrlOptArmed = false
        chordPolluted = false
    }

    public mutating func onNonModifierKeyDown() {
        ctrlOptArmed = false
        chordPolluted = true
    }

    public mutating func onFlagsChanged(flagsRaw: UInt64, canToggle: Bool) -> Bool {
        let ctrl = (flagsRaw & ViewerKeymap.controlMask) != 0
        let opt = (flagsRaw & ViewerKeymap.optionMask) != 0
        let cmd = (flagsRaw & ViewerKeymap.commandMask) != 0
        let shift = (flagsRaw & ViewerKeymap.shiftMask) != 0

        if cmd || shift {
            ctrlOptArmed = false
            chordPolluted = true
            return false
        }
        if ctrl && opt {
            if !chordPolluted && canToggle {
                ctrlOptArmed = true
            }
            return false
        }
        if ctrlOptArmed {
            ctrlOptArmed = false
            if !ctrl && !opt {
                chordPolluted = false
            }
            return canToggle
        }
        if !ctrl && !opt {
            chordPolluted = false
        }
        return false
    }
}

public func clampSymmetricStreamEnvelope(width rw: Int, height rh: Int) -> (width: Int, height: Int) {
    let portrait = (rh > rw && rw <= 2400)
    let minW = portrait ? 360 : 640
    let maxW = portrait ? 2400 : 3840
    let minH = portrait ? 640 : 480
    let maxH = portrait ? 3840 : 2400
    let cw = min(max(rw & ~1, minW), maxW)
    var ch = min(max(rh & ~1, minH), maxH)
    if portrait && Int64(cw) * Int64(ch) > 3840 * 2400 {
        let capH = Int((Int64(3840) * Int64(2400)) / Int64(cw)) & ~1
        ch = min(max(capH, minH), maxH)
    }
    return (cw, ch)
}

public func resolveStreamDimensions(
    cfgW: Int,
    cfgH: Int,
    fallbackW: Int,
    fallbackH: Int
) -> (width: Int, height: Int) {
    var rw = (cfgW > 0 && cfgH > 0) ? cfgW : fallbackW
    var rh = (cfgW > 0 && cfgH > 0) ? cfgH : fallbackH
    if rw <= 0 || rh <= 0 {
        rw = 1920
        rh = 1080
    }
    let portrait = (rh > rw && rw <= 2400)
    let maxSideW = portrait ? 2400 : 3840
    let maxSideH = portrait ? 3840 : 2400
    if rw > maxSideW || rh > maxSideH {
        let s = min(Double(maxSideW) / Double(rw), Double(maxSideH) / Double(rh))
        rw = Int((Double(rw) * s).rounded())
        rh = Int((Double(rh) * s).rounded())
    }
    return clampSymmetricStreamEnvelope(width: rw, height: rh)
}

public func computeRotatedStreamDimensions(
    currentWidth: Int,
    currentHeight: Int,
    wantPortrait: Bool
) -> (width: Int, height: Int) {
    let safeW = currentWidth > 0 ? currentWidth : 1920
    let safeH = currentHeight > 0 ? currentHeight : 1080
    let shortSide = max(320, min(safeW, safeH) & ~1)
    let longSide = max(shortSide, max(safeW, safeH) & ~1)
    if wantPortrait {
        return (shortSide, longSide)
    }
    return (longSide, shortSide)
}

public func fitClientSizeToAspectInBounds(
    desiredWidth: Int,
    desiredHeight: Int,
    aspectWidth: Int,
    aspectHeight: Int,
    maxWidth: Int,
    maxHeight: Int,
    minWidth: Int = 320,
    minHeight: Int = 240
) -> (width: Int, height: Int) {
    let capW = max(minWidth, maxWidth)
    let capH = max(minHeight, maxHeight)
    guard aspectWidth > 0 && aspectHeight > 0 else {
        return (
            min(max(desiredWidth, minWidth), capW),
            min(max(desiredHeight, minHeight), capH)
        )
    }
    let ratio = Double(aspectWidth) / Double(aspectHeight)
    let effMinW = max(minWidth, Int(ceil(Double(minHeight) * ratio)))
    let effMaxW = max(effMinW, min(capW, Int(floor(Double(capH) * ratio))))

    var cw = desiredWidth
    if cw <= 0 && desiredHeight > 0 {
        cw = Int((Double(desiredHeight) * ratio).rounded())
    }
    if cw <= 0 {
        cw = aspectWidth
    }
    cw = min(max(cw, effMinW), effMaxW)
    var ch = max(1, Int((Double(cw) * Double(aspectHeight) / Double(aspectWidth)).rounded()))
    if ch > capH {
        ch = capH
        cw = max(1, Int((Double(ch) * Double(aspectWidth) / Double(aspectHeight)).rounded()))
    }
    return (cw, ch)
}

public func resolveWindowFallbackDimensions(
    fullscreen: Bool,
    monitorW: Int,
    monitorH: Int,
    clientW: Int,
    clientH: Int
) -> (width: Int, height: Int) {
    if fullscreen && monitorW > 0 && monitorH > 0 {
        return (max(640, monitorW), max(480, monitorH))
    }
    if !fullscreen && clientW > 0 && clientH > 0 {
        return (max(640, clientW), max(480, clientH))
    }
    if monitorW > 0 && monitorH > 0 {
        return (max(640, monitorW), max(480, monitorH))
    }
    return (1920, 1080)
}

public struct AspectFitRect: Equatable, Sendable {
    public let x: Double
    public let y: Double
    public let width: Double
    public let height: Double

    public init(x: Double, y: Double, width: Double, height: Double) {
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }
}

public func computeAspectFitRect(
    containerWidth cw: Double,
    containerHeight ch: Double,
    streamWidth sw: Int,
    streamHeight sh: Int
) -> AspectFitRect {
    let safeW = max(1.0, cw)
    let safeH = max(1.0, ch)
    let srcW = max(1.0, Double(sw))
    let srcH = max(1.0, Double(sh))
    let scale = min(safeW / srcW, safeH / srcH)
    let dstW = max(1.0, (srcW * scale).rounded())
    let dstH = max(1.0, (srcH * scale).rounded())
    let dstX = ((safeW - dstW) * 0.5).rounded()
    let dstY = ((safeH - dstH) * 0.5).rounded()
    return AspectFitRect(x: dstX, y: dstY, width: dstW, height: dstH)
}

/// Maps top-left container coordinates (`clientX`, `clientY`) inside a precomputed `AspectFitRect`
/// into `0...(sw-1)` x `0...(sh-1)` stream pixel coordinates matching Windows/macOS DirectStream wire protocol.
public func mapClientPointToStreamCoords(
    clientX: Double,
    clientY: Double,
    fit: AspectFitRect,
    streamWidth sw: Int,
    streamHeight sh: Int
) -> (x: UInt16, y: UInt16) {
    let safeSW = max(1, sw)
    let safeSH = max(1, sh)
    let denomX = max(1.0, fit.width - 1.0)
    let denomY = max(1.0, fit.height - 1.0)
    let u = min(max((clientX - fit.x) / denomX, 0.0), 1.0)
    let v = min(max((clientY - fit.y) / denomY, 0.0), 1.0)
    let sx = min(safeSW - 1, max(0, Int((u * Double(safeSW - 1)).rounded())))
    let sy = min(safeSH - 1, max(0, Int((v * Double(safeSH - 1)).rounded())))
    return (UInt16(sx), UInt16(sy))
}

/// Maps top-left container coordinates (`clientX`, `clientY`) inside `clientW x clientH`
/// into `0...(sw-1)` x `0...(sh-1)` stream pixel coordinates matching Windows/macOS DirectStream wire protocol.
public func mapClientToStreamCoords(
    clientX: Double,
    clientY: Double,
    clientWidth cw: Double,
    clientHeight ch: Double,
    streamWidth sw: Int,
    streamHeight sh: Int
) -> (x: UInt16, y: UInt16) {
    let safeSW = max(1, sw)
    let safeSH = max(1, sh)
    let fit = computeAspectFitRect(containerWidth: cw, containerHeight: ch, streamWidth: safeSW, streamHeight: safeSH)
    return mapClientPointToStreamCoords(
        clientX: clientX,
        clientY: clientY,
        fit: fit,
        streamWidth: safeSW,
        streamHeight: safeSH
    )
}

public func isClientPointInsideFitRect(
    clientX: Double,
    clientY: Double,
    fit: AspectFitRect
) -> Bool {
    guard fit.width > 0, fit.height > 0 else { return false }
    return clientX >= fit.x && clientX < fit.x + fit.width
        && clientY >= fit.y && clientY < fit.y + fit.height
}

public func clipClientExitToFitRect(
    x0: Double,
    y0: Double,
    x1: Double,
    y1: Double,
    fit: AspectFitRect
) -> (x: Double, y: Double) {
    let minX = fit.x
    let minY = fit.y
    let maxX = fit.x + max(0.0, fit.width - 1.0)
    let maxY = fit.y + max(0.0, fit.height - 1.0)
    let exitUpperX = fit.x + max(1.0, fit.width)
    let exitUpperY = fit.y + max(1.0, fit.height)
    var bestT = 1.0
    let dx = x1 - x0
    let dy = y1 - y0
    if x1 < minX {
        let t = (dx < 0.0) ? min(max((minX - x0) / dx, 0.0), 1.0) : 0.0
        if t < bestT { bestT = t }
    } else if x1 >= exitUpperX {
        let t = (dx > 0.0) ? min(max((maxX - x0) / dx, 0.0), 1.0) : 0.0
        if t < bestT { bestT = t }
    }
    if y1 < minY {
        let t = (dy < 0.0) ? min(max((minY - y0) / dy, 0.0), 1.0) : 0.0
        if t < bestT { bestT = t }
    } else if y1 >= exitUpperY {
        let t = (dy > 0.0) ? min(max((maxY - y0) / dy, 0.0), 1.0) : 0.0
        if t < bestT { bestT = t }
    }
    let outX = min(max(x0 + dx * bestT, minX), maxX)
    let outY = min(max(y0 + dy * bestT, minY), maxY)
    return (outX, outY)
}

public struct AndroidLeftDragResult: Equatable, Sendable {
    public enum Action: Equatable, Sendable {
        case none
        case dropAfterExit
        case emitBoundaryUp
        case suppressMove
        case overrideUp
    }

    public let action: Action
    public let streamX: UInt16
    public let streamY: UInt16

    public init(action: Action = .none, streamX: UInt16 = 0, streamY: UInt16 = 0) {
        self.action = action
        self.streamX = streamX
        self.streamY = streamY
    }
}

/// Prevents clamped edge stalls and release-tail micro-recoil during mouse-drag swipes on an Android host viewport.
/// When a left-drag started inside the aspect-fit Android display crosses past any video border,
/// clips the exit segment to the border, immediately emits LeftButtonUp, and drops subsequent
/// out-of-bounds clamped moves and the late external LeftButtonUp.
/// For in-bounds fast swipes, absorbs tiny mouse/trackpad lift jitter or reverse recoil right before LeftButtonUp
/// so Android fling velocity does not invert or collapse on release.
public struct AndroidLeftDragBoundsFilter: Sendable {
    private struct DragSample: Sendable {
        let x: Double
        let y: Double
        let tsMs: Double
    }

    public private(set) var isActive: Bool = false
    public private(set) var hasExited: Bool = false
    private var prevClientX: Double = 0
    private var prevClientY: Double = 0
    public private(set) var lastStreamX: UInt16 = 0
    public private(set) var lastStreamY: UInt16 = 0
    private var downStreamX: Double = 0
    private var downStreamY: Double = 0
    private var maxTravelFromDown: Double = 0
    private var samples: [DragSample] = []
    private var lastFastDirX: Double = 0
    private var lastFastDirY: Double = 0
    private var hasFastDir: Bool = false
    private var lastFastMs: Double = 0

    public init() {}

    public mutating func reset() {
        isActive = false
        hasExited = false
        prevClientX = 0
        prevClientY = 0
        lastStreamX = 0
        lastStreamY = 0
        downStreamX = 0
        downStreamY = 0
        maxTravelFromDown = 0
        samples.removeAll(keepingCapacity: true)
        lastFastDirX = 0
        lastFastDirY = 0
        hasFastDir = false
        lastFastMs = 0
    }

    public mutating func onLeftButtonDown(
        clientX: Double,
        clientY: Double,
        fit: AspectFitRect,
        mappedX: UInt16,
        mappedY: UInt16,
        timestampMs: Double = 0
    ) {
        hasExited = false
        lastStreamX = mappedX
        lastStreamY = mappedY
        downStreamX = Double(mappedX)
        downStreamY = Double(mappedY)
        maxTravelFromDown = 0
        samples.removeAll(keepingCapacity: true)
        hasFastDir = false
        lastFastDirX = 0
        lastFastDirY = 0
        lastFastMs = 0
        if isClientPointInsideFitRect(clientX: clientX, clientY: clientY, fit: fit) {
            isActive = true
            prevClientX = clientX
            prevClientY = clientY
            if timestampMs > 0 {
                samples.append(DragSample(x: downStreamX, y: downStreamY, tsMs: timestampMs))
            }
        } else {
            isActive = false
        }
    }

    public mutating func onMouseMove(
        leftButtonDown: Bool,
        clientX: Double,
        clientY: Double,
        fit: AspectFitRect,
        streamWidth: Int,
        streamHeight: Int,
        timestampMs: Double = 0
    ) -> AndroidLeftDragResult {
        if !leftButtonDown {
            if hasExited {
                reset()
            }
            isActive = false
            return AndroidLeftDragResult()
        }
        if hasExited {
            return AndroidLeftDragResult(action: .dropAfterExit, streamX: lastStreamX, streamY: lastStreamY)
        }
        if !isActive {
            return AndroidLeftDragResult()
        }
        if isClientPointInsideFitRect(clientX: clientX, clientY: clientY, fit: fit) {
            let mapped = mapClientPointToStreamCoords(
                clientX: clientX,
                clientY: clientY,
                fit: fit,
                streamWidth: streamWidth,
                streamHeight: streamHeight
            )
            let sx = Double(mapped.x)
            let sy = Double(mapped.y)
            maxTravelFromDown = max(maxTravelFromDown, hypot(sx - downStreamX, sy - downStreamY))

            if timestampMs > 0 {
                if let anchor = latestVelocityAnchor(at: timestampMs) {
                    let span = timestampMs - anchor.tsMs
                    let spanDx = sx - anchor.x
                    let spanDy = sy - anchor.y
                    let spanDist = hypot(spanDx, spanDy)
                    if span > 0, spanDist >= 12.0, (spanDist / span) >= 0.45 {
                        lastFastDirX = spanDx / spanDist
                        lastFastDirY = spanDy / spanDist
                        hasFastDir = true
                        lastFastMs = timestampMs
                    }
                }
                if shouldAbsorbTailJitter(streamX: sx, streamY: sy, timestampMs: timestampMs) {
                    return AndroidLeftDragResult(action: .suppressMove, streamX: lastStreamX, streamY: lastStreamY)
                }
                appendSample(x: sx, y: sy, tsMs: timestampMs)
            }

            prevClientX = clientX
            prevClientY = clientY
            lastStreamX = mapped.x
            lastStreamY = mapped.y
            return AndroidLeftDragResult()
        }

        let exited = clipClientExitToFitRect(
            x0: prevClientX,
            y0: prevClientY,
            x1: clientX,
            y1: clientY,
            fit: fit
        )
        let mapped = mapClientPointToStreamCoords(
            clientX: exited.x,
            clientY: exited.y,
            fit: fit,
            streamWidth: streamWidth,
            streamHeight: streamHeight
        )
        isActive = false
        hasExited = true
        lastStreamX = mapped.x
        lastStreamY = mapped.y
        return AndroidLeftDragResult(action: .emitBoundaryUp, streamX: mapped.x, streamY: mapped.y)
    }

    public mutating func onLeftButtonUp(
        releaseX: UInt16? = nil,
        releaseY: UInt16? = nil,
        timestampMs: Double = 0
    ) -> AndroidLeftDragResult {
        if hasExited {
            let res = AndroidLeftDragResult(action: .dropAfterExit, streamX: lastStreamX, streamY: lastStreamY)
            reset()
            return res
        }
        var res = AndroidLeftDragResult()
        if isActive, timestampMs > 0, let rx = releaseX, let ry = releaseY,
           shouldAbsorbTailJitter(streamX: Double(rx), streamY: Double(ry), timestampMs: timestampMs)
        {
            res = AndroidLeftDragResult(action: .overrideUp, streamX: lastStreamX, streamY: lastStreamY)
        }
        reset()
        return res
    }

    private func latestVelocityAnchor(at nowMs: Double) -> DragSample? {
        var best: DragSample?
        for s in samples.reversed() {
            let span = nowMs - s.tsMs
            if span >= 12.0 && span <= 80.0 {
                best = s
                if span >= 16.0 {
                    break
                }
            }
        }
        return best
    }

    private mutating func appendSample(x: Double, y: Double, tsMs: Double) {
        while let first = samples.first, (tsMs - first.tsMs) > 120.0 {
            samples.removeFirst()
        }
        if samples.count >= 12 {
            samples.removeFirst()
        }
        samples.append(DragSample(x: x, y: y, tsMs: tsMs))
    }

    private func shouldAbsorbTailJitter(streamX: Double, streamY: Double, timestampMs: Double) -> Bool {
        guard maxTravelFromDown >= 40.0, hasFastDir else { return false }
        let sinceFast = timestampMs - lastFastMs
        guard sinceFast >= 0, sinceFast <= 55.0 else { return false }
        let dx = streamX - Double(lastStreamX)
        let dy = streamY - Double(lastStreamY)
        let stepDist = hypot(dx, dy)
        let dot = dx * lastFastDirX + dy * lastFastDirY
        if dot < 0, stepDist <= 18.0 {
            return true
        }
        if stepDist < 5.0, sinceFast <= 45.0 {
            return true
        }
        return false
    }
}

/// Maps `0...(sw-1)` x `0...(sh-1)` remote caret/cursor pixel coordinates back into top-left container coordinates.
public func mapStreamToClientPoint(
    streamX: UInt16,
    streamY: UInt16,
    containerWidth cw: Double,
    containerHeight ch: Double,
    streamWidth sw: Int,
    streamHeight sh: Int
) -> (x: Double, y: Double, scaleY: Double) {
    let safeSW = max(1, sw)
    let safeSH = max(1, sh)
    let fit = computeAspectFitRect(containerWidth: cw, containerHeight: ch, streamWidth: safeSW, streamHeight: safeSH)
    let denomX = Double(max(1, safeSW - 1))
    let denomY = Double(max(1, safeSH - 1))
    let rx = min(max(Double(streamX) / denomX, 0.0), 1.0)
    let ry = min(max(Double(streamY) / denomY, 0.0), 1.0)
    let scaleY = fit.height / Double(safeSH)
    return (fit.x + rx * max(1.0, fit.width - 1.0), fit.y + ry * max(1.0, fit.height - 1.0), scaleY)
}

public struct RemoteImeRectParams: Equatable, Sendable {
    public var isHostAndroid: Bool
    public var caretValid: Bool
    public var caretX: UInt16
    public var caretY: UInt16
    public var caretHeight: UInt16
    public var hasClickAnchor: Bool
    public var clickAnchorX: UInt16
    public var clickAnchorY: UInt16
    public var containerWidth: Double
    public var containerHeight: Double
    public var streamWidth: Int
    public var streamHeight: Int

    public init(
        isHostAndroid: Bool,
        caretValid: Bool,
        caretX: UInt16,
        caretY: UInt16,
        caretHeight: UInt16,
        hasClickAnchor: Bool,
        clickAnchorX: UInt16,
        clickAnchorY: UInt16,
        containerWidth: Double,
        containerHeight: Double,
        streamWidth: Int,
        streamHeight: Int
    ) {
        self.isHostAndroid = isHostAndroid
        self.caretValid = caretValid
        self.caretX = caretX
        self.caretY = caretY
        self.caretHeight = caretHeight
        self.hasClickAnchor = hasClickAnchor
        self.clickAnchorX = clickAnchorX
        self.clickAnchorY = clickAnchorY
        self.containerWidth = containerWidth
        self.containerHeight = containerHeight
        self.streamWidth = streamWidth
        self.streamHeight = streamHeight
    }
}

/// Computes the AppKit view-coordinate exclusion rect (bottom-left origin, Y growing upward)
/// returned by `NSTextInputClient.firstRect(forCharacterRange:)`.
/// Desktop hosts report caret Y as the bottom edge, whereas Android hosts report top-edge Y
/// (from `AndroidHostImeService` / Accessibility bounds) and benefit from input-box padding plus click fallback.
public func computeRemoteImeFirstRect(_ params: RemoteImeRectParams) -> ViewerWindowRect {
    let cw = max(1.0, params.containerWidth)
    let ch = max(1.0, params.containerHeight)
    if params.caretValid {
        let pt = mapStreamToClientPoint(
            streamX: params.caretX,
            streamY: params.caretY,
            containerWidth: cw,
            containerHeight: ch,
            streamWidth: params.streamWidth,
            streamHeight: params.streamHeight
        )
        let rawH = max(16.0, Double(params.caretHeight) * pt.scaleY)
        if params.isHostAndroid {
            let caretH = min(rawH, max(44.0, ch * 0.14))
            let padY = 8.0
            let bottomY = pt.y + caretH + padY
            let avoidH = caretH + padY * 2.0
            let appKitBottomY = max(0.0, min(max(0.0, ch - avoidH), ch - bottomY))
            return ViewerWindowRect(x: pt.x, y: appKitBottomY, width: 2.0, height: avoidH)
        } else {
            let appKitY = ch - pt.y
            return ViewerWindowRect(
                x: pt.x,
                y: max(8.0, min(max(8.0, ch - rawH), appKitY)),
                width: 2.0,
                height: rawH
            )
        }
    }

    if params.isHostAndroid, params.hasClickAnchor {
        let pt = mapStreamToClientPoint(
            streamX: params.clickAnchorX,
            streamY: params.clickAnchorY,
            containerWidth: cw,
            containerHeight: ch,
            streamWidth: params.streamWidth,
            streamHeight: params.streamHeight
        )
        let boxH = 36.0 + 16.0
        let bottomY = pt.y + boxH * 0.5
        let appKitBottomY = max(0.0, min(max(0.0, ch - boxH), ch - bottomY))
        return ViewerWindowRect(x: pt.x, y: appKitBottomY, width: 2.0, height: boxH)
    }

    return ViewerWindowRect(
        x: cw * 0.5,
        y: max(20.0, ch * 0.25),
        width: 2.0,
        height: 20.0
    )
}

public struct ImeCompositionPillFrameParams: Equatable, Sendable {
    public var textWidth: Double
    public var containerWidth: Double
    public var containerHeight: Double
    public var avoidRectAppKit: ViewerWindowRect

    public init(
        textWidth: Double,
        containerWidth: Double,
        containerHeight: Double,
        avoidRectAppKit: ViewerWindowRect
    ) {
        self.textWidth = textWidth
        self.containerWidth = containerWidth
        self.containerHeight = containerHeight
        self.avoidRectAppKit = avoidRectAppKit
    }
}

/// Computes the HUD top-down frame (`x, y` from top-left of container) for the local macOS IME preedit pill,
/// matching Windows `renderImePill` / `computeAndroidImePopupLayout` while avoiding both the input field and macOS candidate bar.
public func hudComputeImeCompositionPillRect(_ params: ImeCompositionPillFrameParams) -> ViewerWindowRect {
    let cw = max(1.0, params.containerWidth)
    let ch = max(1.0, params.containerHeight)
    let margin = 10.0
    let pillH = 32.0
    let gap = 6.0
    let candReserveH = 42.0
    let maxPillW = max(120.0, cw - margin * 2.0)
    let pillW = min(max(ceil(params.textWidth) + 14.0 + 12.0 + 4.0, 52.0), maxPillW)

    let x: Double
    if cw <= 340.0 + margin * 2.0 {
        x = margin
    } else {
        x = min(max(params.avoidRectAppKit.x, margin), max(margin, cw - pillW - margin))
    }

    let rectTopY = ch - (params.avoidRectAppKit.y + params.avoidRectAppKit.height)
    let rectBottomY = ch - params.avoidRectAppKit.y
    let spaceBelowInView = params.avoidRectAppKit.y
    let maxTopY = max(margin, ch - margin - pillH)

    let topY: Double
    if spaceBelowInView >= 46.0 {
        let aboveInputY = rectTopY - gap - pillH
        if aboveInputY >= margin {
            topY = aboveInputY
        } else {
            topY = min(max(rectBottomY + candReserveH + gap, margin), maxTopY)
        }
    } else {
        topY = min(max(rectTopY - candReserveH - gap - pillH, margin), maxTopY)
    }
    return ViewerWindowRect(x: x, y: topY, width: pillW, height: pillH)
}

public func shouldIgnoreIdleOriginCursor(
    _ pkt: DirectStreamCursorPacket,
    hadCursorUpdate: Bool,
    hasCachedShape: Bool,
    curX: Int,
    curY: Int
) -> Bool {
    !hadCursorUpdate
        && !hasCachedShape
        && !pkt.hasShape
        && !pkt.shapeRef
        && pkt.visible
        && pkt.x == 0
        && pkt.y == 0
        && curX == 0
        && curY == 0
}

@inline(__always)
public func seqDiffU8(_ a: UInt8, _ b: UInt8) -> Int {
    Int(Int8(bitPattern: a &- b))
}

// MARK: - RTT-Adaptive Mouse Move Coalescing

public struct MouseMoveCoalescer: Sendable {
    public private(set) var lastSendMs: Int64 = 0
    public private(set) var hasPending: Bool = false
    public private(set) var pendingX: UInt16 = 0
    public private(set) var pendingY: UInt16 = 0

    public init() {}

    public static func selectIntervalMs(rttMs: Double) -> Int64 {
        if rttMs <= 0 || rttMs < 25 { return 4 }
        if rttMs < 60 { return 8 }
        if rttMs < 120 { return 14 }
        return 25
    }

    public mutating func submit(x: UInt16, y: UInt16, nowMs: Int64, rttMs: Double) -> (x: UInt16, y: UInt16)? {
        let interval = Self.selectIntervalMs(rttMs: rttMs)
        if lastSendMs == 0 || (nowMs - lastSendMs) >= interval {
            lastSendMs = nowMs
            hasPending = false
            pendingX = x
            pendingY = y
            return (x, y)
        }
        hasPending = true
        pendingX = x
        pendingY = y
        return nil
    }

    public mutating func flushIfDue(nowMs: Int64, rttMs: Double) -> (x: UInt16, y: UInt16)? {
        guard hasPending else { return nil }
        let interval = Self.selectIntervalMs(rttMs: rttMs)
        guard (nowMs - lastSendMs) >= interval else { return nil }
        lastSendMs = nowMs
        hasPending = false
        return (pendingX, pendingY)
    }

    public mutating func takePendingImmediately(nowMs: Int64) -> (x: UInt16, y: UInt16)? {
        guard hasPending else { return nil }
        hasPending = false
        lastSendMs = nowMs
        return (pendingX, pendingY)
    }
}

// MARK: - Cursor Sprite LRU Cache & DPI Normalization (matches remote_cursor.hpp)

public func computeCursorCacheKeyFNV1a(
    shapeHash: UInt32,
    width: UInt16,
    height: UInt16,
    hotX: UInt16,
    hotY: UInt16,
    rgba: Data
) -> UInt64 {
    var h: UInt64 = 14695981039346656037
    func mix(_ bytes: [UInt8]) {
        for b in bytes {
            h ^= UInt64(b)
            h &*= 1099511628211
        }
    }
    mix([
        UInt8((shapeHash >> 24) & 0xFF),
        UInt8((shapeHash >> 16) & 0xFF),
        UInt8((shapeHash >> 8) & 0xFF),
        UInt8(shapeHash & 0xFF),
        UInt8((width >> 8) & 0xFF),
        UInt8(width & 0xFF),
        UInt8((height >> 8) & 0xFF),
        UInt8(height & 0xFF),
        UInt8((hotX >> 8) & 0xFF),
        UInt8(hotX & 0xFF),
        UInt8((hotY >> 8) & 0xFF),
        UInt8(hotY & 0xFF),
    ])
    if shapeHash == 0, !rgba.isEmpty {
        // Sample sparsely when hash wasn't provided so identically sized/hotshifted cursors still differentiate.
        let step = max(1, rgba.count / 256)
        var idx = rgba.startIndex
        while idx < rgba.endIndex {
            h ^= UInt64(rgba[idx])
            h &*= 1099511628211
            idx += step
        }
    }
    return h
}

public struct NormalizedCursorLayout: Equatable, Sendable {
    public let width: Int
    public let height: Int
    public let hotX: Int
    public let hotY: Int
}

public struct CursorVisibleBounds: Equatable, Sendable {
    public let width: Int
    public let height: Int
    public init(width: Int, height: Int) {
        self.width = width
        self.height = height
    }
}

public func measureCursorVisibleBounds(
    rgba: Data,
    width: Int,
    height: Int,
    alphaThreshold: UInt8 = 32
) -> CursorVisibleBounds {
    let w = max(1, width)
    let h = max(1, height)
    guard width > 0, height > 0, rgba.count >= w * h * 4 else {
        return CursorVisibleBounds(width: w, height: h)
    }
    var minX = w
    var maxX = -1
    var minY = h
    var maxY = -1
    var fbMinX = w
    var fbMaxX = -1
    var fbMinY = h
    var fbMaxY = -1
    rgba.withUnsafeBytes { raw in
        guard let p = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return }
        for y in 0..<h {
            let rowOff = y * w * 4
            for x in 0..<w {
                let a = p[rowOff + x * 4 + 3]
                if a >= alphaThreshold {
                    if x < minX { minX = x }
                    if x > maxX { maxX = x }
                    if y < minY { minY = y }
                    if y > maxY { maxY = y }
                } else if a > 0 {
                    if x < fbMinX { fbMinX = x }
                    if x > fbMaxX { fbMaxX = x }
                    if y < fbMinY { fbMinY = y }
                    if y > fbMaxY { fbMaxY = y }
                }
            }
        }
    }
    if maxX >= minX, maxY >= minY {
        return CursorVisibleBounds(width: maxX - minX + 1, height: maxY - minY + 1)
    }
    if fbMaxX >= fbMinX, fbMaxY >= fbMinY {
        return CursorVisibleBounds(width: fbMaxX - fbMinX + 1, height: fbMaxY - fbMinY + 1)
    }
    return CursorVisibleBounds(width: w, height: h)
}

/// Computes logical point size & hotspot for a cursor sprite so remote HiDPI/low-DPI cursors
/// match the local display scale smoothly without microscopic or giant arrows.
public func computeNormalizedCursorLayout(
    srcWidth: Int,
    srcHeight: Int,
    hotX: Int,
    hotY: Int,
    localBackingScale: Double,
    remoteScalePercent: Int,
    visibleWidth: Int = 0,
    visibleHeight: Int = 0,
    localCursorScale: Double = 1.0,
    remoteCursorRefHeightPx: Int = 0,
    localCursorRefHeightPt: Double = 0.0
) -> NormalizedCursorLayout {
    let clampedW = max(1, srcWidth)
    let clampedH = max(1, srcHeight)
    let hasExplicitVis = visibleWidth > 0 && visibleHeight > 0
    let effVisW = hasExplicitVis ? min(visibleWidth, clampedW) : clampedW
    let effVisH = hasExplicitVis ? min(visibleHeight, clampedH) : clampedH
    let remoteScale = remoteScalePercent > 0 ? Double(min(max(remoteScalePercent, 100), 300)) / 100.0 : 1.0
    let userScale = min(max(localCursorScale, 1.0), 4.0)
    let localScale = max(1.0, localBackingScale)
    _ = localScale

    var scaledW: Double
    var scaledH: Double
    if remoteCursorRefHeightPx > 0 {
        // Anchor all sprites to the client's actual native arrow height (points on macOS),
        // preserving exact visual size across any remote DPI, remote pointer setting, or OS.
        let targetArrowPt = localCursorRefHeightPt > 0 ? localCursorRefHeightPt : (18.5 * userScale)
        let factor = min(max(targetArrowPt / Double(remoteCursorRefHeightPx), 0.2), 6.0)
        scaledW = Double(clampedW) * factor
        scaledH = Double(clampedH) * factor
        let maxCanvasPt = 128.0 * userScale
        let maxEdgePt = max(scaledW, scaledH)
        if maxEdgePt > maxCanvasPt {
            let canvasCap = maxCanvasPt / maxEdgePt
            scaledW *= canvasCap
            scaledH *= canvasCap
        }
    } else {
        // On macOS, point size is independent of backingScale, while NSCursor can take multi-rep pixels;
        // normalize remote physical pixel sprite to target logical points relative to remote scale.
        var factor = userScale / remoteScale
        // If stream scale wasn't specified (>0), infer 1.5x (48px) vs 2x+ (>=64px) HiDPI host cursors.
        if remoteScalePercent <= 0 {
            let maxSrc = max(clampedW, clampedH)
            if maxSrc >= 64 {
                factor = 0.5 * userScale
            } else if maxSrc >= 48 {
                factor = (1.0 / 1.5) * userScale
            } else {
                factor = userScale
            }
        }
        scaledW = Double(clampedW) * factor
        scaledH = Double(clampedH) * factor
        if hasExplicitVis {
            let maxVisPt = 26.0 * userScale
            let scaledVisMax = Double(max(effVisW, effVisH)) * factor
            if scaledVisMax > maxVisPt {
                let cap = maxVisPt / scaledVisMax
                scaledW *= cap
                scaledH *= cap
            }
            let maxCanvasPt = 64.0 * userScale
            let maxEdgePt = max(scaledW, scaledH)
            if maxEdgePt > maxCanvasPt {
                let canvasCap = maxCanvasPt / maxEdgePt
                scaledW *= canvasCap
                scaledH *= canvasCap
            }
        } else {
            let maxCanvasPt = 36.0 * userScale
            let maxEdgePt = max(scaledW, scaledH)
            if maxEdgePt > maxCanvasPt {
                let cap = maxCanvasPt / maxEdgePt
                scaledW *= cap
                scaledH *= cap
            }
        }
    }
    let outW = max(8, Int(scaledW.rounded()))
    let outH = max(8, Int(scaledH.rounded()))
    let scaleX = Double(outW) / Double(clampedW)
    let scaleY = Double(outH) / Double(clampedH)
    let outHotX = min(max(0, Int((Double(hotX) * scaleX).rounded())), max(0, outW - 1))
    let outHotY = min(max(0, Int((Double(hotY) * scaleY).rounded())), max(0, outH - 1))
    return NormalizedCursorLayout(width: outW, height: outH, hotX: outHotX, hotY: outHotY)
}

public struct CachedCursorSprite: Equatable, Sendable {
    public let shapeHash: UInt32
    public let shapeSeq: UInt8
    public let width: UInt16
    public let height: UInt16
    public let hotX: UInt16
    public let hotY: UInt16
    public let rgba: Data
    public var lastUseTick: UInt64

    public init(
        shapeHash: UInt32,
        shapeSeq: UInt8,
        width: UInt16,
        height: UInt16,
        hotX: UInt16,
        hotY: UInt16,
        rgba: Data,
        lastUseTick: UInt64 = 0
    ) {
        self.shapeHash = shapeHash
        self.shapeSeq = shapeSeq
        self.width = width
        self.height = height
        self.hotX = hotX
        self.hotY = hotY
        self.rgba = rgba
        self.lastUseTick = lastUseTick
    }
}

public func cursorSeqDiffU8(_ a: UInt8, _ b: UInt8) -> Int {
    let diff = Int(a &- b)
    return diff >= 128 ? diff - 256 : diff
}

public struct CursorSpriteLRUCache: Sendable {
    private var capacity: Int
    private var tick: UInt64 = 0
    private var entries: [CachedCursorSprite] = []

    public init(capacity: Int = 32) {
        self.capacity = max(4, capacity)
    }

    public var count: Int { entries.count }

    public mutating func reset() {
        entries.removeAll(keepingCapacity: true)
    }

    public mutating func lookup(hash: UInt32, seq: UInt8 = 0) -> CachedCursorSprite? {
        _ = seq
        guard hash != 0 else { return nil }
        tick &+= 1
        if let idx = entries.firstIndex(where: { $0.shapeHash == hash }) {
            entries[idx].lastUseTick = tick
            return entries[idx]
        }
        return nil
    }

    public mutating func store(_ sprite: CachedCursorSprite) {
        guard sprite.shapeHash != 0, !sprite.rgba.isEmpty else { return }
        tick &+= 1
        var updated = sprite
        updated.lastUseTick = tick
        // Key strictly by shapeHash: the streamer increments shapeSeq on every transition (including cache hits).
        if let idx = entries.firstIndex(where: { $0.shapeHash == sprite.shapeHash }) {
            entries[idx] = updated
            return
        }
        if entries.count >= capacity,
           let victimIdx = entries.indices.min(by: { entries[$0].lastUseTick < entries[$1].lastUseTick }) {
            entries.remove(at: victimIdx)
        }
        entries.append(updated)
    }
}

// MARK: - Floating PiP Window & HUD Formatting Helpers

public enum FloatingDockEdge: String, Sendable {
    case none
    case left
    case right
}

public struct FloatingDockDecision: Equatable, Sendable {
    public let targetX: Double
    public let targetY: Double
    public let dockEdge: FloatingDockEdge

    public init(targetX: Double, targetY: Double, dockEdge: FloatingDockEdge) {
        self.targetX = targetX
        self.targetY = targetY
        self.dockEdge = dockEdge
    }
}

public struct FloatingScreenFrame: Equatable, Sendable {
    public let frameX: Double
    public let frameY: Double
    public let frameW: Double
    public let frameH: Double
    public let workX: Double
    public let workY: Double
    public let workW: Double
    public let workH: Double

    public init(
        frameX: Double,
        frameY: Double,
        frameW: Double,
        frameH: Double,
        workX: Double,
        workY: Double,
        workW: Double,
        workH: Double
    ) {
        self.frameX = frameX
        self.frameY = frameY
        self.frameW = frameW
        self.frameH = frameH
        self.workX = workX
        self.workY = workY
        self.workW = workW
        self.workH = workH
    }

    public var frameMaxX: Double { frameX + frameW }
    public var frameMaxY: Double { frameY + frameH }
    public var workMaxX: Double { workX + workW }
    public var workMaxY: Double { workY + workH }
}

public struct FloatingDockAllowance: Equatable, Sendable {
    public let allowLeft: Bool
    public let allowRight: Bool
    public let allowTop: Bool
    public let allowBottom: Bool

    public init(
        allowLeft: Bool,
        allowRight: Bool,
        allowTop: Bool = false,
        allowBottom: Bool = false
    ) {
        self.allowLeft = allowLeft
        self.allowRight = allowRight
        self.allowTop = allowTop
        self.allowBottom = allowBottom
    }
}

public func computeFloatingWindowSize(
    workWidth: Double,
    workHeight: Double,
    streamAspectRatio: Double,
    large: Bool = false
) -> (width: Double, height: Double) {
    let safeW = max(320.0, workWidth)
    let safeH = max(240.0, workHeight)
    let landscape = safeW >= safeH
    let minW = large ? 280.0 : 200.0
    let maxW = landscape
        ? min(large ? 860.0 : 560.0, safeW * (large ? 0.72 : 0.50))
        : safeW * (large ? 0.92 : 0.74)
    let ratio = landscape ? (large ? 0.54 : 0.34) : (large ? 0.86 : 0.58)
    var w = min(max(safeW * ratio, min(minW, maxW)), max(140.0, maxW))
    let aspect = min(max(streamAspectRatio, 0.35), 3.2)
    var h = w / aspect
    let maxH = safeH * (large ? 0.78 : 0.52)
    if h > maxH {
        h = maxH
        w = h * aspect
    }
    let minH = 80.0
    if h < minH {
        h = minH
        w = min(maxW, h * aspect)
    }
    return (w.rounded(), h.rounded())
}

public func computeFloatingDockedX(
    edge: FloatingDockEdge,
    winW: Double,
    workMinX: Double,
    workW: Double,
    peekWidth: Double = 26.0
) -> Double {
    let safePeek = min(max(peekWidth, 16.0), max(16.0, winW * 0.5))
    switch edge {
    case .left:
        return workMinX - (winW - safePeek)
    case .right:
        return (workMinX + workW) - safePeek
    case .none:
        return workMinX
    }
}

/// Checks whether the outer screen edges of `targetIndex` touch an adjacent monitor.
/// Dock-to-edge hiding is suppressed along shared monitor seams so the window transitions cleanly across displays instead of disappearing mid-desktop.
public func computeFloatingDockAllowance(
    for targetIndex: Int,
    in screens: [FloatingScreenFrame],
    windowX: Double? = nil,
    windowY: Double? = nil,
    winW: Double? = nil,
    winH: Double? = nil
) -> FloatingDockAllowance {
    guard screens.indices.contains(targetIndex) else {
        return FloatingDockAllowance(allowLeft: true, allowRight: true, allowTop: false, allowBottom: false)
    }
    let target = screens[targetIndex]
    var allowLeft = true
    var allowRight = true
    var allowTop = false
    var allowBottom = false
    let seamTolerance = 4.0

    let refCenterX: Double? = if let windowX, let winW { windowX + winW * 0.5 } else { nil }
    let refCenterY: Double? = if let windowY, let winH { windowY + winH * 0.5 } else { nil }

    for (idx, other) in screens.enumerated() where idx != targetIndex {
        let overlapY = min(target.frameMaxY, other.frameMaxY) - max(target.frameY, other.frameY)
        let verticalAligned = refCenterY.map { $0 >= other.frameY && $0 <= other.frameMaxY } ?? true
        if overlapY > 8.0 && verticalAligned {
            if abs(other.frameMaxX - target.frameX) <= seamTolerance {
                allowLeft = false
            }
            if abs(other.frameX - target.frameMaxX) <= seamTolerance {
                allowRight = false
            }
        }
        let overlapX = min(target.frameMaxX, other.frameMaxX) - max(target.frameX, other.frameX)
        let horizontalAligned = refCenterX.map { $0 >= other.frameX && $0 <= other.frameMaxX } ?? true
        if overlapX > 8.0 && horizontalAligned {
            if abs(other.frameY - target.frameMaxY) <= seamTolerance {
                allowTop = true
            }
            if abs(other.frameMaxY - target.frameY) <= seamTolerance {
                allowBottom = true
            }
        }
    }

    return FloatingDockAllowance(
        allowLeft: allowLeft,
        allowRight: allowRight,
        allowTop: allowTop,
        allowBottom: allowBottom
    )
}

/// Resolves the display during an active drag using cursor containment first so fast downward flings on staggered monitors cannot jump onto lower adjacent screens.
public func resolveFloatingTargetScreenForDrag(
    mouseX: Double,
    mouseY: Double,
    windowX: Double,
    windowY: Double,
    winW: Double,
    winH: Double,
    screens: [FloatingScreenFrame]
) -> Int? {
    guard !screens.isEmpty else { return nil }
    let containing = screens.enumerated().filter { _, s in
        mouseX >= s.frameX && mouseX <= s.frameMaxX && mouseY >= s.frameY && mouseY <= s.frameMaxY
    }
    if containing.count == 1 {
        return containing[0].offset
    }
    if containing.count > 1 {
        let winMaxX = windowX + winW
        let winMaxY = windowY + winH
        return containing.max { a, b in
            let ixA = max(0.0, min(winMaxX, a.element.frameMaxX) - max(windowX, a.element.frameX))
            let iyA = max(0.0, min(winMaxY, a.element.frameMaxY) - max(windowY, a.element.frameY))
            let ixB = max(0.0, min(winMaxX, b.element.frameMaxX) - max(windowX, b.element.frameX))
            let iyB = max(0.0, min(winMaxY, b.element.frameMaxY) - max(windowY, b.element.frameY))
            return (ixA * iyA) < (ixB * iyB)
        }?.offset
    }
    return resolveFloatingTargetScreen(
        windowX: windowX,
        windowY: windowY,
        winW: winW,
        winH: winH,
        screens: screens
    )
}

/// Resolves the screen owning a floating window using intersection area first (safe even when docked mostly offscreen), then nearest frame distance.
public func resolveFloatingTargetScreen(
    windowX: Double,
    windowY: Double,
    winW: Double,
    winH: Double,
    screens: [FloatingScreenFrame]
) -> Int? {
    guard !screens.isEmpty else { return nil }
    let winMaxX = windowX + winW
    let winMaxY = windowY + winH
    var bestOverlapIdx: Int?
    var bestOverlapArea = 0.0

    for (idx, screen) in screens.enumerated() {
        let ix = max(0.0, min(winMaxX, screen.frameMaxX) - max(windowX, screen.frameX))
        let iy = max(0.0, min(winMaxY, screen.frameMaxY) - max(windowY, screen.frameY))
        let area = ix * iy
        if area > bestOverlapArea {
            bestOverlapArea = area
            bestOverlapIdx = idx
        }
    }
    if let bestOverlapIdx {
        return bestOverlapIdx
    }

    let cx = windowX + winW * 0.5
    let cy = windowY + winH * 0.5
    var bestDistIdx = 0
    var bestDistSq = Double.greatestFiniteMagnitude
    for (idx, screen) in screens.enumerated() {
        let clampedX = min(max(cx, screen.frameX), screen.frameMaxX)
        let clampedY = min(max(cy, screen.frameY), screen.frameMaxY)
        let dx = cx - clampedX
        let dy = cy - clampedY
        let distSq = dx * dx + dy * dy
        if distSq < bestDistSq {
            bestDistSq = distSq
            bestDistIdx = idx
        }
    }
    return bestDistIdx
}

/// Restricts the floating PiP display pool to `"LDQ 虚拟显示器"` whenever single-screen virtual display
/// mode is active, preventing the window from sliding onto unstreamed physical monitors.
public func resolveActiveFloatingScreenIndices(displayNames: [String]) -> [Int] {
    let virtualIndices = displayNames.enumerated().compactMap { idx, name in
        name == "LDQ 虚拟显示器" ? idx : nil
    }
    if !virtualIndices.isEmpty {
        return virtualIndices
    }
    return Array(displayNames.indices)
}

/// Clamps live floating window drag origin (AppKit bottom-left coordinates) so outer screen edges always leave at least `peekWidth` on-screen horizontally and keep the window inside the work area vertically.
public func computeFloatingDockedWindowSize(
    workWidth: Double,
    workHeight: Double,
    curWidth: Double,
    curHeight: Double,
    peekWidth: Double = 28.0
) -> (width: Double, height: Double) {
    let safeW = max(1.0, curWidth)
    let safeH = max(1.0, curHeight)
    let ref = computeFloatingWindowSize(
        workWidth: workWidth,
        workHeight: workHeight,
        streamAspectRatio: 16.0 / 9.0,
        large: false
    )
    if safeH <= ref.height {
        return (width: safeW, height: safeH)
    }
    let scale = ref.height / safeH
    let minW = max(80.0, peekWidth * 2.0)
    return (width: max(minW, (safeW * scale).rounded()), height: ref.height)
}

public func computeFloatingDockTabRect(
    edge: FloatingDockEdge,
    anchorCenterY: Double,
    workMinX: Double,
    workMinY: Double,
    workW: Double,
    workH: Double,
    peekWidth: Double = 28.0,
    peekHeight: Double = 84.0,
    margin: Double = 12.0
) -> FloatingRect {
    let safeMargin = max(0.0, margin)
    let safePeekH = min(max(32.0, peekHeight), max(32.0, workH - safeMargin * 2.0))
    let minY = workMinY + safeMargin
    let maxY = max(minY, workMinY + workH - safePeekH - safeMargin)
    let targetY = min(max(anchorCenterY - safePeekH * 0.5, minY), maxY)
    let targetX = (edge == .right) ? (workMinX + workW - peekWidth) : workMinX
    return FloatingRect(x: targetX, y: targetY, width: peekWidth, height: safePeekH)
}

public func clampFloatingDragPosition(
    x: Double,
    y: Double,
    winW: Double,
    winH: Double,
    workMinX: Double,
    workMinY: Double,
    workW: Double,
    workH: Double,
    peekWidth: Double = 28.0,
    allowLeftDock: Bool = true,
    allowRightDock: Bool = true,
    allowTopOverflow: Bool = false,
    allowBottomOverflow: Bool = false
) -> (x: Double, y: Double) {
    let safePeek = min(max(peekWidth, 16.0), max(16.0, winW * 0.5))
    let minX = allowLeftDock ? (workMinX - (winW - safePeek)) : workMinX
    let maxX = allowRightDock ? (workMinX + workW - safePeek) : max(minX, workMinX + workW - winW)
    let minY = allowBottomOverflow ? (workMinY - winH + safePeek) : workMinY
    let maxY = max(minY, allowTopOverflow ? (workMinY + workH - safePeek) : (workMinY + workH - winH))
    return (
        x: min(max(x, minX), max(minX, maxX)),
        y: min(max(y, minY), maxY)
    )
}

/// Computes whether an in-progress drag has reached the outer edge dock threshold for preview pill feedback.
public func computeFloatingDragPreviewDockEdge(
    currentX: Double,
    winW: Double,
    workMinX: Double,
    workW: Double,
    allowLeftDock: Bool = true,
    allowRightDock: Bool = true,
    bezelPushedEdge: FloatingDockEdge = .none
) -> FloatingDockEdge {
    let overhangThreshold = max(36.0, winW * 0.20)
    let leftOverhang = workMinX - currentX
    let rightOverhang = (currentX + winW) - (workMinX + workW)
    if allowLeftDock && (leftOverhang >= overhangThreshold || bezelPushedEdge == .left) {
        return .left
    }
    if allowRightDock && (rightOverhang >= overhangThreshold || bezelPushedEdge == .right) {
        return .right
    }
    return .none
}

/// AppKit bottom-left screen coordinate docking & release helper aligned with Windows/Android floating PiP rules.
public func decideFloatingReleaseTarget(
    currentX: Double,
    currentY: Double,
    winW: Double,
    winH: Double,
    workMinX: Double,
    workMinY: Double,
    workW: Double,
    workH: Double,
    wasDocked: FloatingDockEdge = .none,
    velocityX: Double = 0.0,
    bezelPushedEdge: FloatingDockEdge = .none,
    peekWidth: Double = 26.0,
    margin: Double = 12.0,
    allowLeftDock: Bool = true,
    allowRightDock: Bool = true
) -> FloatingDockDecision {
    let safePeek = min(max(peekWidth, 16.0), max(16.0, winW * 0.5))
    let minY = workMinY + margin
    let maxY = max(minY, workMinY + workH - winH - margin)
    let clampedY = min(max(currentY, minY), maxY)
    let workMaxX = workMinX + workW
    let minX = workMinX + margin
    let maxX = max(minX, workMaxX - winW - margin)

    if wasDocked == .left && allowLeftDock {
        let dockedX = computeFloatingDockedX(
            edge: .left,
            winW: winW,
            workMinX: workMinX,
            workW: workW,
            peekWidth: safePeek
        )
        let pulledInward = currentX - dockedX
        let popThreshold = min(winW * 0.22, 56.0)
        if pulledInward < popThreshold && velocityX < 450.0 {
            return FloatingDockDecision(targetX: dockedX, targetY: clampedY, dockEdge: .left)
        }
        return FloatingDockDecision(
            targetX: min(max(minX, currentX), maxX),
            targetY: clampedY,
            dockEdge: .none
        )
    }

    if wasDocked == .right && allowRightDock {
        let dockedX = computeFloatingDockedX(
            edge: .right,
            winW: winW,
            workMinX: workMinX,
            workW: workW,
            peekWidth: safePeek
        )
        let pulledInward = dockedX - currentX
        let popThreshold = min(winW * 0.22, 56.0)
        if pulledInward < popThreshold && velocityX > -450.0 {
            return FloatingDockDecision(targetX: dockedX, targetY: clampedY, dockEdge: .right)
        }
        return FloatingDockDecision(
            targetX: min(max(minX, currentX), maxX),
            targetY: clampedY,
            dockEdge: .none
        )
    }

    let dockOverhang = max(36.0, winW * 0.20)
    let leftOverhang = workMinX - currentX
    let rightOverhang = (currentX + winW) - workMaxX

    if allowLeftDock && (leftOverhang >= dockOverhang || bezelPushedEdge == .left || (velocityX <= -620.0 && currentX <= workMinX + 40.0)) {
        return FloatingDockDecision(
            targetX: computeFloatingDockedX(
                edge: .left,
                winW: winW,
                workMinX: workMinX,
                workW: workW,
                peekWidth: safePeek
            ),
            targetY: clampedY,
            dockEdge: .left
        )
    }

    if allowRightDock && (rightOverhang >= dockOverhang || bezelPushedEdge == .right || (velocityX >= 620.0 && (currentX + winW) >= workMaxX - 40.0)) {
        return FloatingDockDecision(
            targetX: computeFloatingDockedX(
                edge: .right,
                winW: winW,
                workMinX: workMinX,
                workW: workW,
                peekWidth: safePeek
            ),
            targetY: clampedY,
            dockEdge: .right
        )
    }

    let innerSnapZone = 24.0
    var snappedX = min(max(currentX, minX), maxX)
    if currentX <= minX + innerSnapZone {
        snappedX = minX
    } else if currentX >= maxX - innerSnapZone {
        snappedX = maxX
    }
    return FloatingDockDecision(
        targetX: snappedX,
        targetY: clampedY,
        dockEdge: .none
    )
}

public struct FloatingResizeEdge: OptionSet, Hashable, Sendable {
    public let rawValue: Int
    public init(rawValue: Int) { self.rawValue = rawValue }

    public static let left = FloatingResizeEdge(rawValue: 1 << 0)
    public static let right = FloatingResizeEdge(rawValue: 1 << 1)
    public static let top = FloatingResizeEdge(rawValue: 1 << 2)
    public static let bottom = FloatingResizeEdge(rawValue: 1 << 3)

    public static let topLeft: FloatingResizeEdge = [.top, .left]
    public static let topRight: FloatingResizeEdge = [.top, .right]
    public static let bottomLeft: FloatingResizeEdge = [.bottom, .left]
    public static let bottomRight: FloatingResizeEdge = [.bottom, .right]
}

public struct FloatingRect: Equatable, Sendable {
    public let x: Double
    public let y: Double
    public let width: Double
    public let height: Double

    public init(x: Double, y: Double, width: Double, height: Double) {
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }

    public var maxX: Double { x + width }
    public var maxY: Double { y + height }
}

/// Computes an aspect-locked border resize frame in AppKit bottom-left screen coordinates, clamped inside `[workMinX, workMinX + workW] × [workMinY, workMinY + workH]`.
public func adjustFloatingFrameForAspectResize(
    initial: FloatingRect,
    edge: FloatingResizeEdge,
    dx: Double,
    dy: Double,
    streamAspectRatio: Double,
    workMinX: Double,
    workMinY: Double,
    workW: Double,
    workH: Double,
    margin: Double = 8.0
) -> FloatingRect {
    let aspect = min(max(streamAspectRatio, 0.35), 3.2)
    let boundMinX = workMinX + margin
    let boundMaxX = max(boundMinX + 120.0, workMinX + workW - margin)
    let boundMinY = workMinY + margin
    let boundMaxY = max(boundMinY + 80.0, workMinY + workH - margin)
    let boundW = max(120.0, boundMaxX - boundMinX)
    let boundH = max(80.0, boundMaxY - boundMinY)

    let minW = min(max(180.0, 80.0 * aspect), boundW)
    let minH = min(max(80.0, minW / aspect), boundH)
    var maxW = min(boundW, workW * 0.88)
    var maxH = min(boundH, workH * 0.88)
    if maxW / aspect > maxH {
        maxW = maxH * aspect
    } else {
        maxH = maxW / aspect
    }
    maxW = max(minW, maxW)
    maxH = max(minH, maxH)

    let hasLeft = edge.contains(.left)
    let hasRight = edge.contains(.right)
    let hasTop = edge.contains(.top)
    let hasBottom = edge.contains(.bottom)
    let hasHorizontal = hasLeft || hasRight
    let hasVertical = hasTop || hasBottom

    guard hasHorizontal || hasVertical else {
        return initial
    }

    // Determine available span on moving edges while keeping the anchored side fixed inside bounds.
    var availMaxW = maxW
    if hasLeft {
        availMaxW = min(availMaxW, max(minW, initial.maxX - boundMinX))
    } else if hasRight {
        availMaxW = min(availMaxW, max(minW, boundMaxX - initial.x))
    }

    var availMaxH = maxH
    if hasBottom {
        availMaxH = min(availMaxH, max(minH, initial.maxY - boundMinY))
    } else if hasTop {
        availMaxH = min(availMaxH, max(minH, boundMaxY - initial.y))
    }

    if availMaxW / aspect > availMaxH {
        availMaxW = availMaxH * aspect
    } else {
        availMaxH = availMaxW / aspect
    }
    availMaxW = max(minW, availMaxW)
    availMaxH = max(minH, availMaxH)

    let rawW: Double = if hasLeft {
        initial.width - dx
    } else if hasRight {
        initial.width + dx
    } else {
        initial.width
    }

    let rawH: Double = if hasBottom {
        initial.height - dy
    } else if hasTop {
        initial.height + dy
    } else {
        initial.height
    }

    var newW: Double
    var newH: Double
    if hasHorizontal && hasVertical {
        let weightX = abs(dx) / max(1.0, initial.width)
        let weightY = abs(dy) / max(1.0, initial.height)
        if weightX >= weightY {
            newW = min(max(rawW, minW), availMaxW)
            newH = newW / aspect
            if newH < minH {
                newH = minH
                newW = min(availMaxW, newH * aspect)
            } else if newH > availMaxH {
                newH = availMaxH
                newW = min(availMaxW, newH * aspect)
            }
        } else {
            newH = min(max(rawH, minH), availMaxH)
            newW = newH * aspect
            if newW < minW {
                newW = minW
                newH = min(availMaxH, newW / aspect)
            } else if newW > availMaxW {
                newW = availMaxW
                newH = min(availMaxH, newW / aspect)
            }
        }
    } else if hasHorizontal {
        newW = min(max(rawW, minW), availMaxW)
        newH = newW / aspect
        if newH < minH {
            newH = minH
            newW = min(availMaxW, newH * aspect)
        } else if newH > availMaxH {
            newH = availMaxH
            newW = min(availMaxW, newH * aspect)
        }
    } else {
        newH = min(max(rawH, minH), availMaxH)
        newW = newH * aspect
        if newW < minW {
            newW = minW
            newH = min(availMaxH, newW / aspect)
        } else if newW > availMaxW {
            newW = availMaxW
            newH = min(availMaxH, newW / aspect)
        }
    }

    newW = newW.rounded()
    newH = max(minH, (newW / aspect).rounded())

    var newX: Double
    if hasLeft {
        newX = initial.maxX - newW
    } else if hasRight {
        newX = initial.x
    } else {
        newX = initial.x + (initial.width - newW) * 0.5
    }
    newX = min(max(newX, boundMinX), max(boundMinX, boundMaxX - newW))

    var newY: Double
    if hasBottom {
        newY = initial.maxY - newH
    } else if hasTop {
        newY = initial.y
    } else {
        newY = initial.y + (initial.height - newH) * 0.5
    }
    newY = min(max(newY, boundMinY), max(boundMinY, boundMaxY - newH))

    return FloatingRect(x: newX, y: newY, width: newW, height: newH)
}

public struct ViewerWindowRect: Equatable, Sendable {
    public let x: Double
    public let y: Double
    public let width: Double
    public let height: Double

    public init(x: Double, y: Double, width: Double, height: Double) {
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }
}

/// Computes the exact borderless fullscreen frame covering the target macOS screen.
public func resolveBorderlessFullscreenRect(
    screenX: Double,
    screenY: Double,
    screenW: Double,
    screenH: Double
) -> ViewerWindowRect {
    ViewerWindowRect(
        x: screenX,
        y: screenY,
        width: max(320.0, screenW),
        height: max(240.0, screenH)
    )
}

/// Keeps a titled macOS viewer window inside the active screen's visibleFrame so its titlebar and
/// window controls remain accessible even after virtual display resolution changes or fullscreen exit.
public func clampWindowedFrameToVisibleScreen(
    currentX: Double,
    currentY: Double,
    currentW: Double,
    currentH: Double,
    visibleMinX: Double,
    visibleMinY: Double,
    visibleW: Double,
    visibleH: Double,
    fullScreenW: Double = 0.0,
    fullScreenH: Double = 0.0,
    minW: Double = 180.0,
    minH: Double = 240.0,
    shrinkIfCoversScreen: Bool = false
) -> ViewerWindowRect {
    let safeVisibleW = max(320.0, visibleW)
    let safeVisibleH = max(240.0, visibleH)
    let effMinW = min(minW, safeVisibleW)
    let effMinH = min(minH, safeVisibleH)

    let coversFullScreen = fullScreenW > 0.0 && fullScreenH > 0.0
        && currentW >= fullScreenW - 2.0 && currentH >= fullScreenH - 2.0
    let coversVisibleScreen = currentW >= safeVisibleW - 2.0 && currentH >= safeVisibleH - 2.0

    var targetW: Double
    var targetH: Double
    var targetX = currentX
    var targetY = currentY

    if shrinkIfCoversScreen && (coversFullScreen || coversVisibleScreen) {
        targetW = min(max(effMinW, min(1440.0, max(960.0, safeVisibleW * 0.82))), safeVisibleW)
        targetH = min(max(effMinH, min(920.0, max(600.0, safeVisibleH * 0.82))), safeVisibleH)
        targetX = visibleMinX + (safeVisibleW - targetW) * 0.5
        targetY = visibleMinY + (safeVisibleH - targetH) * 0.5
    } else {
        targetW = min(max(currentW, effMinW), safeVisibleW)
        targetH = min(max(currentH, effMinH), safeVisibleH)
    }

    let maxX = max(visibleMinX, visibleMinX + safeVisibleW - targetW)
    let maxY = max(visibleMinY, visibleMinY + safeVisibleH - targetH)
    targetX = min(max(targetX, visibleMinX), maxX)
    targetY = min(max(targetY, visibleMinY), maxY)

    return ViewerWindowRect(
        x: targetX.rounded(),
        y: targetY.rounded(),
        width: targetW.rounded(),
        height: targetH.rounded()
    )
}

/// Resolves the target locked aspect ratio `(width, height)` for fixed-resolution windowed mode,
/// returning `nil` when dynamic window resolution is active (`configWidth <= 0 || configHeight <= 0`).
public func resolveLockedWindowAspectSize(
    configWidth: Int,
    configHeight: Int,
    streamWidth: Int,
    streamHeight: Int,
    hasVideoInfo: Bool,
    isAdaptingResolution: Bool,
    lockToStreamAspectWhenDynamic: Bool = false,
    physicalDisplayFollowWindow: Bool = false,
    physicalDisplayLocked: Bool = false
) -> (width: Int, height: Int)? {
    if physicalDisplayFollowWindow {
        return nil
    }
    let hasFixedConfig = configWidth > 0 && configHeight > 0
    if !hasFixedConfig && !lockToStreamAspectWhenDynamic && !physicalDisplayLocked {
        return nil
    }
    if hasVideoInfo && !isAdaptingResolution && streamWidth > 0 && streamHeight > 0 {
        return (streamWidth, streamHeight)
    }
    if hasFixedConfig {
        return (configWidth, configHeight)
    }
    return nil
}

/// Computes min and max content sizes for a windowed macOS viewer respecting screen bounds and aspect ratio.
/// Allows portrait targets (e.g. Android phones) to scale down smoothly without hitting a 320pt width floor
/// that creates side letterboxing or locks height near the screen bottom.
public func resolveWindowContentMinMaxSizes(
    aspectW: Int,
    aspectH: Int,
    visibleW: Double,
    visibleH: Double,
    chromeW: Double,
    chromeH: Double,
    minPortraitContentW: Double = 180.0,
    minLandscapeContentW: Double = 320.0,
    minContentH: Double = 240.0
) -> (minW: Double, minH: Double, maxW: Double, maxH: Double) {
    let safeChromeW = max(0.0, chromeW)
    let safeChromeH = max(0.0, chromeH)
    let baseMinW = (aspectW > 0 && aspectH > 0 && aspectW < aspectH) ? minPortraitContentW : minLandscapeContentW
    let safeVisibleW = max(baseMinW + safeChromeW, visibleW)
    let safeVisibleH = max(minContentH + safeChromeH, visibleH)
    let maxContentW = max(baseMinW, safeVisibleW - safeChromeW)
    let maxContentH = max(minContentH, safeVisibleH - safeChromeH)

    guard aspectW > 0 && aspectH > 0 else {
        return (min(baseMinW, maxContentW), min(minContentH, maxContentH), maxContentW, maxContentH)
    }

    let ratio = Double(aspectW) / Double(aspectH)
    let effMinW = min(maxContentW, max(baseMinW, ceil(minContentH * ratio)))
    let effMinH = min(maxContentH, max(minContentH, ceil(effMinW / ratio)))
    var effMaxW = max(effMinW, min(maxContentW, floor(maxContentH * ratio)))
    var effMaxH = max(effMinH, (effMaxW / ratio).rounded())
    if effMaxH > maxContentH {
        effMaxH = maxContentH
        effMaxW = max(effMinW, (effMaxH * ratio).rounded())
    }
    return (effMinW, effMinH, effMaxW, effMaxH)
}

/// Tracks live-resize drag-start geometry and locked corner axis so `windowWillResize` never
/// oscillates back and forth between width-driven and height-driven snapping during diagonal drags.
public struct WindowLiveResizeAxisState: Equatable {
    public var startContentW: Double
    public var startContentH: Double
    public var widthDrives: Bool?

    public init(startContentW: Double = 0.0, startContentH: Double = 0.0, widthDrives: Bool? = nil) {
        self.startContentW = startContentW
        self.startContentH = startContentH
        self.widthDrives = widthDrives
    }
}

/// Constrains a live-dragged `NSWindow` frame size (`windowWillResize`) to both the locked content aspect
/// ratio and the active screen's visible frame bounds, locking corner width/height dominance relative to
/// drag-start dimensions once movement reaches 4pt so diagonal drags never jitter.
public func clampWindowResizeFrameSizeLocked(
    proposedFrameW: Double,
    proposedFrameH: Double,
    currentFrameW: Double,
    currentFrameH: Double,
    chromeW: Double,
    chromeH: Double,
    aspectW: Int?,
    aspectH: Int?,
    visibleW: Double,
    visibleH: Double,
    axisState: inout WindowLiveResizeAxisState,
    minPortraitContentW: Double = 180.0,
    minLandscapeContentW: Double = 320.0,
    minContentH: Double = 240.0
) -> (width: Double, height: Double) {
    let safeChromeW = max(0.0, chromeW)
    let safeChromeH = max(0.0, chromeH)
    let aw = aspectW ?? 0
    let ah = aspectH ?? 0
    let bounds = resolveWindowContentMinMaxSizes(
        aspectW: aw,
        aspectH: ah,
        visibleW: visibleW,
        visibleH: visibleH,
        chromeW: safeChromeW,
        chromeH: safeChromeH,
        minPortraitContentW: minPortraitContentW,
        minLandscapeContentW: minLandscapeContentW,
        minContentH: minContentH
    )

    let propCW = max(1.0, proposedFrameW - safeChromeW)
    let propCH = max(1.0, proposedFrameH - safeChromeH)
    guard aw > 0 && ah > 0 else {
        let cw = min(max(propCW, bounds.minW), bounds.maxW)
        let ch = min(max(propCH, bounds.minH), bounds.maxH)
        return ((cw + safeChromeW).rounded(), (ch + safeChromeH).rounded())
    }

    let curCW = max(1.0, currentFrameW - safeChromeW)
    let curCH = max(1.0, currentFrameH - safeChromeH)
    if axisState.startContentW <= 0.0 || axisState.startContentH <= 0.0 {
        axisState.startContentW = curCW
        axisState.startContentH = curCH
    }

    let ratio = Double(aw) / Double(ah)
    let widthDrives: Bool
    if let locked = axisState.widthDrives {
        widthDrives = locked
    } else {
        let dW = abs(propCW - axisState.startContentW)
        let dH = abs(propCH - axisState.startContentH)
        let relDW = dW / max(1.0, axisState.startContentW)
        let relDH = dH / max(1.0, axisState.startContentH)
        let chosen = relDW >= relDH
        if dW >= 4.0 || dH >= 4.0 {
            axisState.widthDrives = chosen
        }
        widthDrives = chosen
    }

    var nextCW: Double
    var nextCH: Double
    if widthDrives {
        nextCW = min(max(propCW, bounds.minW), bounds.maxW)
        nextCH = (nextCW / ratio).rounded()
        if nextCH > bounds.maxH {
            nextCH = bounds.maxH
            nextCW = (nextCH * ratio).rounded()
        } else if nextCH < bounds.minH {
            nextCH = bounds.minH
            nextCW = (nextCH * ratio).rounded()
        }
    } else {
        nextCH = min(max(propCH, bounds.minH), bounds.maxH)
        nextCW = (nextCH * ratio).rounded()
        if nextCW > bounds.maxW {
            nextCW = bounds.maxW
            nextCH = (nextCW / ratio).rounded()
        } else if nextCW < bounds.minW {
            nextCW = bounds.minW
            nextCH = (nextCW / ratio).rounded()
        }
    }
    nextCW = min(max(nextCW.rounded(), bounds.minW), bounds.maxW)
    nextCH = min(max(nextCH.rounded(), bounds.minH), bounds.maxH)
    return ((nextCW + safeChromeW).rounded(), (nextCH + safeChromeH).rounded())
}

/// Constrains a live-dragged `NSWindow` frame size (`windowWillResize`) to both the locked content aspect
/// ratio and the current screen's visible frame bounds so the window never jumps, shrinks asymmetrically
/// into black bars, or grows past the visible screen edges.
public func clampWindowResizeFrameSizeForAspect(
    proposedFrameW: Double,
    proposedFrameH: Double,
    currentFrameW: Double,
    currentFrameH: Double,
    chromeW: Double,
    chromeH: Double,
    aspectW: Int?,
    aspectH: Int?,
    visibleW: Double,
    visibleH: Double,
    minPortraitContentW: Double = 180.0,
    minLandscapeContentW: Double = 320.0,
    minContentH: Double = 240.0
) -> (width: Double, height: Double) {
    var transient = WindowLiveResizeAxisState(
        startContentW: max(1.0, currentFrameW - max(0.0, chromeW)),
        startContentH: max(1.0, currentFrameH - max(0.0, chromeH))
    )
    return clampWindowResizeFrameSizeLocked(
        proposedFrameW: proposedFrameW,
        proposedFrameH: proposedFrameH,
        currentFrameW: currentFrameW,
        currentFrameH: currentFrameH,
        chromeW: chromeW,
        chromeH: chromeH,
        aspectW: aspectW,
        aspectH: aspectH,
        visibleW: visibleW,
        visibleH: visibleH,
        axisState: &transient,
        minPortraitContentW: minPortraitContentW,
        minLandscapeContentW: minLandscapeContentW,
        minContentH: minContentH
    )
}

/// Constrains a proposed main viewer window rect to active (non-privacy-masked) visible displays.
/// When `strictSingleScreenBounds` is true (e.g. during live resize or when LDQ virtual display masks
/// secondary physical monitors), the entire window frame is clamped inside the chosen screen's `visibleFrame`.
public func constrainWindowFrameToActiveVisibleScreens(
    proposedX: Double,
    proposedY: Double,
    proposedW: Double,
    proposedH: Double,
    activeVisibleScreens: [ViewerWindowRect],
    strictBounds: Bool
) -> ViewerWindowRect {
    guard !activeVisibleScreens.isEmpty else {
        return ViewerWindowRect(x: proposedX, y: proposedY, width: proposedW, height: proposedH)
    }

    let cx = proposedX + proposedW * 0.5
    let cy = proposedY + proposedH * 0.5
    var bestScreen = activeVisibleScreens[0]
    var bestArea = -1.0
    var bestDistSq = Double.greatestFiniteMagnitude

    for scr in activeVisibleScreens {
        let ix0 = max(proposedX, scr.x)
        let iy0 = max(proposedY, scr.y)
        let ix1 = min(proposedX + proposedW, scr.x + scr.width)
        let iy1 = min(proposedY + proposedH, scr.y + scr.height)
        let area = max(0.0, ix1 - ix0) * max(0.0, iy1 - iy0)

        let clampedX = min(max(cx, scr.x), scr.x + scr.width)
        let clampedY = min(max(cy, scr.y), scr.y + scr.height)
        let dx = cx - clampedX
        let dy = cy - clampedY
        let distSq = dx * dx + dy * dy

        if area > bestArea + 0.5 || (abs(area - bestArea) <= 0.5 && distSq < bestDistSq) {
            bestArea = area
            bestDistSq = distSq
            bestScreen = scr
        }
    }

    // Check titlebar accessibility even when multi-monitor non-strict dragging is active.
    let titleBandH = min(36.0, max(12.0, proposedH * 0.4))
    let titleMinY = proposedY + proposedH - titleBandH
    let titleMaxY = proposedY + proposedH
    let titleVisible = activeVisibleScreens.contains { scr in
        let ox = min(proposedX + proposedW, scr.x + scr.width) - max(proposedX, scr.x)
        let oy = min(titleMaxY, scr.y + scr.height) - max(titleMinY, scr.y)
        return ox >= min(48.0, proposedW * 0.4) && oy >= 12.0
    }

    guard strictBounds || !titleVisible else {
        return ViewerWindowRect(x: proposedX, y: proposedY, width: proposedW, height: proposedH)
    }

    let safeW = min(max(1.0, proposedW), max(180.0, bestScreen.width))
    let safeH = min(max(1.0, proposedH), max(240.0, bestScreen.height))
    let maxX = max(bestScreen.x, bestScreen.x + bestScreen.width - safeW)
    let maxY = max(bestScreen.y, bestScreen.y + bestScreen.height - safeH)
    let clampedX = min(max(proposedX, bestScreen.x), maxX).rounded()
    let clampedY = min(max(proposedY, bestScreen.y), maxY).rounded()
    return ViewerWindowRect(x: clampedX, y: clampedY, width: safeW.rounded(), height: safeH.rounded())
}

/// Snaps a windowed macOS viewer frame immediately to match the locked content aspect ratio
/// while preserving approximate content area and keeping the entire window (including titlebar)
/// inside `visibleFrame`. Returns `nil` if the content aspect already matches within tolerance
/// and fits inside `visibleFrame`.
public func snapWindowedFrameToFixedAspect(
    currentX: Double,
    currentY: Double,
    currentW: Double,
    currentH: Double,
    chromeW: Double,
    chromeH: Double,
    aspectW: Int,
    aspectH: Int,
    visibleMinX: Double,
    visibleMinY: Double,
    visibleW: Double,
    visibleH: Double,
    minContentW: Double = 320.0,
    minContentH: Double = 240.0,
    aspectToleranceRatio: Double = 0.012
) -> ViewerWindowRect? {
    guard aspectW > 0 && aspectH > 0 else { return nil }

    let safeChromeW = max(0.0, chromeW)
    let safeChromeH = max(0.0, chromeH)
    let curContentW = max(1.0, currentW - safeChromeW)
    let curContentH = max(1.0, currentH - safeChromeH)

    let effectiveMinW = (aspectW < aspectH) ? min(minContentW, 180.0) : minContentW
    let safeVisibleW = max(effectiveMinW + safeChromeW, visibleW)
    let safeVisibleH = max(minContentH + safeChromeH, visibleH)
    let maxContentW = max(effectiveMinW, safeVisibleW - safeChromeW)
    let maxContentH = max(minContentH, safeVisibleH - safeChromeH)

    let ratio = Double(aspectW) / Double(aspectH)
    let curRatio = curContentW / curContentH
    let alreadyFits = currentW <= safeVisibleW + 0.5
        && currentH <= safeVisibleH + 0.5
        && currentX >= visibleMinX - 0.5
        && currentX + currentW <= visibleMinX + safeVisibleW + 0.5
        && currentY >= visibleMinY - 0.5
        && currentY + currentH <= visibleMinY + safeVisibleH + 0.5

    if alreadyFits && abs(curRatio - ratio) <= ratio * max(0.0, aspectToleranceRatio) {
        return nil
    }

    let effMinW = min(maxContentW, max(effectiveMinW, ceil(minContentH * ratio)))
    let effMaxW = max(effMinW, min(maxContentW, floor(maxContentH * ratio)))
    let desiredContentW = sqrt(curContentW * curContentH * ratio)

    var nextContentW = min(max(desiredContentW.rounded(), effMinW), effMaxW)
    var nextContentH = max(1.0, (nextContentW / ratio).rounded())
    if nextContentH > maxContentH {
        nextContentH = maxContentH
        nextContentW = max(1.0, (nextContentH * ratio).rounded())
    }

    let nextWinW = (nextContentW + safeChromeW).rounded()
    let nextWinH = (nextContentH + safeChromeH).rounded()
    if alreadyFits && abs(nextWinW - currentW) < 1.5 && abs(nextWinH - currentH) < 1.5 {
        return nil
    }

    let centerX = currentX + currentW * 0.5
    let centerY = currentY + currentH * 0.5
    let maxX = max(visibleMinX, visibleMinX + safeVisibleW - nextWinW)
    let maxY = max(visibleMinY, visibleMinY + safeVisibleH - nextWinH)
    let nextX = min(max(centerX - nextWinW * 0.5, visibleMinX), maxX).rounded()
    let nextY = min(max(centerY - nextWinH * 0.5, visibleMinY), maxY).rounded()

    return ViewerWindowRect(x: nextX, y: nextY, width: nextWinW, height: nextWinH)
}

/// Computes initial windowed content dimensions matching the target's aspect ratio (so Android
/// portrait phones start directly in portrait instead of opening in landscape then resizing).
public func resolveInitialWindowedContentSize(
    configWidth: Int,
    configHeight: Int,
    hostScreenWidth: Int,
    hostScreenHeight: Int,
    isHostAndroid: Bool,
    visibleW: Double,
    visibleH: Double,
    minContentW: Double = 320.0,
    minContentH: Double = 240.0
) -> (width: Double, height: Double) {
    let safeVisW = max(minContentW, visibleW)
    let safeVisH = max(minContentH, visibleH)
    let maxW = max(minContentW, safeVisW - 32.0)
    let maxH = max(minContentH, safeVisH - 44.0)

    func fitAspect(_ desiredW: Double, _ desiredH: Double, _ aw: Int, _ ah: Int) -> (Double, Double) {
        let ratio = Double(aw) / Double(ah)
        let effMinW = max(minContentW, ceil(minContentH * ratio))
        let effMaxW = max(effMinW, min(maxW, floor(maxH * ratio)))
        var cw = desiredW > 0 ? desiredW : (desiredH * ratio).rounded()
        cw = min(max(cw, effMinW), effMaxW)
        var ch = max(1.0, (cw * Double(ah) / Double(aw)).rounded())
        if ch > maxH {
            ch = maxH
            cw = max(1.0, (ch * ratio).rounded())
        }
        return (cw, ch)
    }

    if configWidth > 0 && configHeight > 0 {
        return fitAspect(Double(configWidth), Double(configHeight), configWidth, configHeight)
    }
    let aspectW: Int
    let aspectH: Int
    if hostScreenWidth > 0 && hostScreenHeight > 0 {
        aspectW = hostScreenWidth
        aspectH = hostScreenHeight
    } else if isHostAndroid {
        aspectW = 1080
        aspectH = 2400
    } else {
        aspectW = 0
        aspectH = 0
    }
    if aspectW > 0 && aspectH > 0 {
        if aspectH > aspectW {
            let desiredH = min(max((safeVisH * 0.80).rounded(), min(520.0, maxH)), maxH)
            return fitAspect(0.0, desiredH, aspectW, aspectH)
        } else {
            let desiredW = min(max(min(maxW, 1440.0), min(960.0, maxW)), maxW)
            return fitAspect(desiredW, 0.0, aspectW, aspectH)
        }
    }
    let fallbackW = min(max(960.0, safeVisW * 0.80), min(1440.0, maxW))
    let fallbackH = min(max(600.0, safeVisH * 0.80), min(920.0, maxH))
    return (fallbackW.rounded(), fallbackH.rounded())
}

public enum HudAlertThresholds {
    public static let rttAlertMs: Double = 100.0
    public static let lossAlertPercent: Double = 10.0
}

public enum HudNoticeTone: Int, Equatable, Sendable {
    case info = 0
    case warning = 1
    case danger = 2
}

public enum HudBlockingModalState: Equatable, Sendable {
    case hidden
    case connecting(message: String)
    case reconnecting(message: String)
    case hostUpdating(waitSec: Int, message: String)
    case sessionEnded(reason: String, by: String, message: String)
}

public enum HudWaitModalTone: Equatable, Sendable {
    case connecting
    case warning
    case danger
}

public struct HudWaitModalPresentation: Equatable, Sendable {
    public let tone: HudWaitModalTone
    public let badgeText: String
    public let titleText: String
    public let subtitleText: String
    public let statusPillText: String
    public let secondaryButtonTitle: String
    public let secondaryButtonIsDanger: Bool
    public let primaryButtonTitle: String
    public let capsuleText: String
}

public struct HudTextLine: Equatable, Sendable {
    public let text: String
    public let isAlert: Bool
    public let isWarning: Bool

    public init(_ text: String, isAlert: Bool = false, isWarning: Bool = false) {
        self.text = text
        self.isAlert = isAlert
        self.isWarning = isWarning
    }
}

public struct QuickTransportSwitch: Equatable, Sendable {
    public var available: Bool = false
    public var relayDisabled: Bool = false
    public var targetKind: String = ""
    public var targetAddr: String = ""
    public var label: String = ""

    public init(
        available: Bool = false,
        relayDisabled: Bool = false,
        targetKind: String = "",
        targetAddr: String = "",
        label: String = ""
    ) {
        self.available = available
        self.relayDisabled = relayDisabled
        self.targetKind = targetKind
        self.targetAddr = targetAddr
        self.label = label
    }
}

public let hudMaxStreamBitrateMbps = 200

public func hudEffectiveBitrateMbps(_ configuredMbps: Int) -> Int {
    configuredMbps <= 0 ? 15 : min(max(configuredMbps, 1), hudMaxStreamBitrateMbps)
}

public func hudBitrateMbpsToSliderFraction(_ mbps: Int) -> Double {
    let clamped = min(max(mbps, 1), hudMaxStreamBitrateMbps)
    let span = Double(hudMaxStreamBitrateMbps - 1)
    return min(max(sqrt(Double(clamped - 1) / span), 0.0), 1.0)
}

public func hudSliderFractionToBitrateMbps(_ fraction: Double) -> Int {
    let f = min(max(fraction, 0.0), 1.0)
    let span = Double(hudMaxStreamBitrateMbps - 1)
    return min(max(Int((1.0 + span * f * f).rounded()), 1), hudMaxStreamBitrateMbps)
}

public func hudIsStreamSession(_ config: ViewerConfig) -> Bool {
    config.sessionProtocol.trimmingCharacters(in: .whitespacesAndNewlines).uppercased() != "RDP"
}

public func hudFormatElapsedHms(_ elapsedSeconds: Int) -> String {
    let s = max(0, elapsedSeconds)
    let hrs = s / 3600
    let mins = (s % 3600) / 60
    let secs = s % 60
    return String(format: "%02d:%02d:%02d", hrs, mins, secs)
}

public func hudFormatBitrateSpaced(_ bytesPerSec: UInt64) -> String {
    let bps = Double(bytesPerSec) * 8.0
    if bps >= 1_000_000.0 {
        return String(format: "%.1f Mbps", bps / 1_000_000.0)
    }
    if bps >= 1_000.0 {
        return String(format: "%.1f Kbps", bps / 1_000.0)
    }
    return "\(bytesPerSec) B/s"
}

public func hudFormatBytesTotal(_ bytes: UInt64) -> String {
    let b = Double(bytes)
    if b >= 1024.0 * 1024.0 * 1024.0 {
        return String(format: "%.2f GB", b / (1024.0 * 1024.0 * 1024.0))
    }
    if b >= 1024.0 * 1024.0 {
        return String(format: "%.1f MB", b / (1024.0 * 1024.0))
    }
    if b >= 1024.0 {
        return String(format: "%.1f KB", b / 1024.0)
    }
    return "\(bytes) B"
}

public func hudFormatRouteAddrForDisplay(_ raw: String) -> String {
    let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !s.isEmpty else { return "" }
    if s.hasPrefix("["), let closeIdx = s.firstIndex(of: "]"), closeIdx > s.index(after: s.startIndex) {
        return String(s[s.index(after: s.startIndex)..<closeIdx])
    }
    if let firstColon = s.firstIndex(of: ":"),
       let lastColon = s.lastIndex(of: ":"),
       firstColon == lastColon,
       firstColon > s.startIndex,
       s.index(after: firstColon) < s.endIndex {
        let portPart = s[s.index(after: firstColon)...]
        if !portPart.isEmpty && portPart.allSatisfy({ $0.isNumber }) {
            return String(s[..<firstColon])
        }
    }
    return s
}

public func hudFormatRouteNodeDisplay(_ route: ViewerRouteItem) -> String {
    let cleanName = (route.nodeName ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    if !cleanName.isEmpty {
        return cleanName
    }
    return hudFormatRouteAddrForDisplay(route.addr)
}

private func hudRouteDisplaySortRank(_ kind: String) -> Int {
    let lower = kind.lowercased()
    if lower.hasPrefix("relay") { return 4 }
    let isV6 = lower.hasSuffix("v6")
    let isLan = lower.hasPrefix("lan-") || lower.hasPrefix("direct-")
    if !isV6 && isLan { return 0 }
    if !isV6 { return 1 }
    if isLan { return 2 }
    return 3
}

private func hudRouteOutranksForDisplay(_ cand: ViewerRouteItem, _ best: ViewerRouteItem) -> Bool {
    if cand.current != best.current {
        return cand.current
    }
    if cand.reachable != best.reachable {
        return cand.reachable
    }
    if cand.reachable {
        let candHasRtt = cand.rttMs > 0
        let bestHasRtt = best.rttMs > 0
        if candHasRtt != bestHasRtt {
            return candHasRtt
        }
        if candHasRtt && cand.rttMs != best.rttMs {
            return cand.rttMs < best.rttMs
        }
        if cand.lossPct != best.lossPct {
            return cand.lossPct < best.lossPct
        }
    }
    return false
}

public func hudSortRoutesForDisplay(_ routes: [ViewerRouteItem]) -> [ViewerRouteItem] {
    var deduped: [ViewerRouteItem] = []
    deduped.reserveCapacity(routes.count)
    var indexByKey: [String: Int] = [:]
    for rt in routes {
        let lowerKind = rt.kind.lowercased()
        if lowerKind.hasPrefix("relay") {
            deduped.append(rt)
            continue
        }
        let hostDisp = hudFormatRouteNodeDisplay(rt).lowercased()
        if hostDisp.isEmpty {
            deduped.append(rt)
            continue
        }
        let key = "\(lowerKind)|\(hostDisp)"
        if let idx = indexByKey[key] {
            if hudRouteOutranksForDisplay(rt, deduped[idx]) {
                deduped[idx] = rt
            }
            continue
        }
        indexByKey[key] = deduped.count
        deduped.append(rt)
    }
    return deduped.enumerated().sorted { a, b in
        let ra = hudRouteDisplaySortRank(a.element.kind)
        let rb = hudRouteDisplaySortRank(b.element.kind)
        if ra != rb { return ra < rb }
        return a.offset < b.offset
    }.map(\.element)
}

public func hudFilterMonitorRoutesForDisplay(_ routes: [ViewerRouteItem]) -> [ViewerRouteItem] {
    hudSortRoutesForDisplay(routes.filter { $0.relayDisabled != true })
}

public func hudIsRelayRouteActive(cfg: ViewerConfig, telemetry: ViewerTelemetry) -> Bool {
    if telemetry.activeRoute.lowercased().hasPrefix("relay") { return true }
    let ml = telemetry.modeLabel.lowercased()
    if telemetry.modeLabel.contains("中继") || ml.contains("relay") { return true }
    return telemetry.activeRoute.isEmpty && telemetry.modeLabel.isEmpty && cfg.transportMode == "RELAY_ONLY"
}

private func hudHasStandaloneLanToken(_ label: String) -> Bool {
    let bytes = Array(label.lowercased().utf8)
    let isAsciiAlphaNum: (UInt8) -> Bool = { b in
        (b >= 48 && b <= 57) || (b >= 97 && b <= 122)
    }
    var i = 0
    while i + 2 < bytes.count {
        if bytes[i] == 108 && bytes[i + 1] == 97 && bytes[i + 2] == 110 { // "lan"
            let leftOk = (i == 0) || !isAsciiAlphaNum(bytes[i - 1])
            let rightOk = (i + 3 >= bytes.count) || !isAsciiAlphaNum(bytes[i + 3])
            if leftOk && rightOk { return true }
            i += 3
        } else {
            i += 1
        }
    }
    return false
}

public func hudResolveTransportModeLabel(cfg: ViewerConfig, telemetry: ViewerTelemetry) -> String {
    if hudIsRelayRouteActive(cfg: cfg, telemetry: telemetry) {
        let isAuto: Bool
        if !telemetry.modeLabel.isEmpty {
            isAuto = telemetry.modeLabel.contains("自动") || telemetry.modeLabel.lowercased().contains("auto")
        } else {
            isAuto = cfg.transportMode == "P2P_FIRST"
        }
        return isAuto ? "Relay (Auto)" : "Relay"
    }
    let ml = telemetry.modeLabel.lowercased()
    if cfg.transportMode == "DIRECT_TCP" && (telemetry.activeRoute.isEmpty || ml.contains("tcp") || ml.contains("rdp")) {
        return "RDP 直连"
    }
    let routeLower = telemetry.activeRoute.lowercased()
    if routeLower.hasPrefix("overlay") {
        return "vLAN"
    }
    if routeLower.hasPrefix("lan") {
        return "LAN"
    }
    if routeLower.hasPrefix("p2p") {
        return "P2P"
    }
    if ml.contains("vlan") {
        return "vLAN"
    }
    if hudHasStandaloneLanToken(telemetry.modeLabel) {
        return "LAN"
    }
    return "P2P"
}

public func hudIsTargetRouteRelayDisabled(telemetry: ViewerTelemetry, kind: String, addr: String) -> Bool {
    guard kind.lowercased().hasPrefix("relay") else { return false }
    if !addr.isEmpty {
        var matched = false
        for r in telemetry.routes where r.kind.lowercased().hasPrefix("relay") && r.addr == addr {
            matched = true
            if r.relayDisabled != true { return false }
        }
        if matched { return true }
    }
    if telemetry.relayDisabled { return true }
    var hasRelay = false
    for r in telemetry.routes where r.kind.lowercased().hasPrefix("relay") {
        hasRelay = true
        if r.relayDisabled != true { return false }
    }
    return hasRelay
}

public func hudFormatProtocolShortLabel(_ sessionProtocol: String) -> String {
    let norm = sessionProtocol.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
    if norm == "RDP" { return "RDP" }
    return "串流模式"
}

public func hudFormatTransportShortLabel(_ transportMode: String) -> String {
    switch transportMode.trimmingCharacters(in: .whitespacesAndNewlines).uppercased() {
    case "RELAY_ONLY": return "服务器中继"
    case "DIRECT_TCP": return "RDP 直连"
    default: return "UDP P2P"
    }
}

public func hudValidateNetworkChannelDraft(
    transportMode: String,
    selectedRelayCount: Int,
    hasLegacyFallbackRelay: Bool,
    hasTunnelToken: Bool
) -> String? {
    let mode = transportMode.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
    if mode == "DIRECT_TCP" {
        return "串流模式不支持无隧道 IP 直连，请选择 UDP P2P 或服务器中继"
    }
    if selectedRelayCount == 0 && !hasLegacyFallbackRelay {
        if mode == "RELAY_ONLY" {
            return "当前为「中继模式」，请至少选择一个中转节点"
        }
        if !hasTunnelToken {
            return "未配对主机请至少选择一个中转节点"
        }
    }
    return nil
}

public func hudResolveQuickTransportSwitch(cfg: ViewerConfig, telemetry: ViewerTelemetry) -> QuickTransportSwitch {
    let relayActive = hudIsRelayRouteActive(cfg: cfg, telemetry: telemetry)
    var bestCandidate: ViewerRouteItem?
    var firstDisabledRelay: ViewerRouteItem?
    for r in telemetry.routes where !r.current {
        let isRelayCand = r.kind.lowercased().hasPrefix("relay")
        if !relayActive && isRelayCand && r.relayDisabled == true {
            if firstDisabledRelay == nil { firstDisabledRelay = r }
            continue
        }
        guard r.reachable else { continue }
        if relayActive ? !isRelayCand : isRelayCand {
            if let cur = bestCandidate {
                if r.rttMs < cur.rttMs { bestCandidate = r }
            } else {
                bestCandidate = r
            }
        }
    }
    let fallbackLabel: String
    if relayActive && (cfg.transportMode == "P2P_FIRST" || cfg.transportMode.isEmpty) {
        fallbackLabel = "切回 P2P"
    } else if relayActive {
        fallbackLabel = "切至 P2P"
    } else {
        fallbackLabel = "切至中继"
    }
    guard let best = bestCandidate else {
        let hasDisabledRelay = telemetry.relayDisabled || telemetry.routes.contains {
            $0.kind.lowercased().hasPrefix("relay") && $0.relayDisabled == true
        }
        if !relayActive && (hasDisabledRelay || firstDisabledRelay != nil) {
            return QuickTransportSwitch(
                available: true,
                relayDisabled: true,
                targetKind: firstDisabledRelay?.kind ?? "relay-v4",
                targetAddr: firstDisabledRelay?.addr ?? "",
                label: "切至中继"
            )
        }
        return QuickTransportSwitch(
            available: true,
            relayDisabled: false,
            targetKind: relayActive ? "p2p-v4" : "relay-v4",
            targetAddr: "",
            label: fallbackLabel
        )
    }
    return QuickTransportSwitch(
        available: true,
        relayDisabled: false,
        targetKind: best.kind,
        targetAddr: best.addr,
        label: fallbackLabel
    )
}

public func hudResolveEffectiveRxBytesPerSec(cfg: ViewerConfig, telemetry: ViewerTelemetry) -> UInt64 {
    if telemetry.rxBytesPerSec > 0 { return telemetry.rxBytesPerSec }
    if hudIsStreamSession(cfg) && telemetry.streamBitrateMbps > 0.0 {
        return UInt64(telemetry.streamBitrateMbps * 125_000.0)
    }
    return 0
}

public func hudResolveEffectiveRetransTotal(telemetry: ViewerTelemetry) -> Int64 {
    if telemetry.hostRetransTotal >= 0 { return telemetry.hostRetransTotal }
    if telemetry.retransTotal >= 0 { return telemetry.retransTotal }
    return 0
}

public func hudFormatWaitElapsed(_ waitSeconds: Int) -> String {
    let sec = max(0, waitSeconds)
    return String(format: "已等待 %02d:%02d", sec / 60, sec % 60)
}

public func hudComputeWaitModalWidth(containerWidth: Double) -> Double {
    guard containerWidth > 0 else { return 380.0 }
    let maxAllowed = max(280.0, containerWidth - 32.0)
    return min(380.0, maxAllowed)
}

public func hudShouldIgnoreTelemetryLaunchNotice(_ notice: String) -> Bool {
    let clean = notice.trimmingCharacters(in: .whitespacesAndNewlines)
    return clean == "已启动视频串流远控" || clean == "已启动 RDP 远控"
}

public func hudBuildWaitModalPresentation(
    state: HudBlockingModalState,
    profileName: String,
    waitSeconds: Int,
    retryFeedback: String = "",
    isAdaptingResolution: Bool = false,
    isTempSuspended: Bool = false
) -> HudWaitModalPresentation {
    let cleanProfile = profileName.trimmingCharacters(in: .whitespacesAndNewlines)
    let cleanFeedback = retryFeedback.trimmingCharacters(in: .whitespacesAndNewlines)

    func resolveSubtitle(_ stateMessage: String, fallback: String) -> String {
        if !cleanFeedback.isEmpty {
            return cleanFeedback
        }
        let trimmed = stateMessage.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? fallback : trimmed
    }

    switch state {
    case .hidden:
        let capText: String
        if isAdaptingResolution {
            capText = "正在适配分辨率..."
        } else {
            capText = isTempSuspended ? "控制 · 已暂停" : "控制"
        }
        return HudWaitModalPresentation(
            tone: .connecting,
            badgeText: "",
            titleText: "",
            subtitleText: "",
            statusPillText: "",
            secondaryButtonTitle: "取消",
            secondaryButtonIsDanger: false,
            primaryButtonTitle: "立即重试",
            capsuleText: capText
        )
    case let .connecting(msg):
        return HudWaitModalPresentation(
            tone: .connecting,
            badgeText: "连接中",
            titleText: cleanProfile.isEmpty ? "正在连接主机" : "正在连接 \(cleanProfile)",
            subtitleText: resolveSubtitle(msg, fallback: "正在建立安全连接"),
            statusPillText: hudFormatWaitElapsed(waitSeconds),
            secondaryButtonTitle: "取消",
            secondaryButtonIsDanger: false,
            primaryButtonTitle: "立即重试",
            capsuleText: "正在连接..."
        )
    case let .reconnecting(msg):
        return HudWaitModalPresentation(
            tone: .warning,
            badgeText: "自动重连中",
            titleText: "连接中断，正在重连",
            subtitleText: resolveSubtitle(msg, fallback: "网络波动，正在尝试恢复"),
            statusPillText: hudFormatWaitElapsed(waitSeconds),
            secondaryButtonTitle: "退出",
            secondaryButtonIsDanger: true,
            primaryButtonTitle: "立即重试",
            capsuleText: "正在自动重连..."
        )
    case let .hostUpdating(_, msg):
        return HudWaitModalPresentation(
            tone: .warning,
            badgeText: "更新维护中",
            titleText: "被控端更新中",
            subtitleText: resolveSubtitle(msg, fallback: "更新完成后将自动重连"),
            statusPillText: hudFormatWaitElapsed(waitSeconds),
            secondaryButtonTitle: "退出",
            secondaryButtonIsDanger: true,
            primaryButtonTitle: "立即重试",
            capsuleText: "被控端更新中..."
        )
    case let .sessionEnded(reason, by, msg):
        let normReason = ViewerWireCodec.normalizeSessionEndedReason(reason)
        let badgeText: String
        let titleText: String
        let capsuleText: String
        switch normReason {
        case "taken_over":
            badgeText = "已被接管"
            titleText = "当前远控已被接管"
            capsuleText = "连接已被接管"
        case "consent_rejected":
            badgeText = "未获授权"
            titleText = "未开启屏幕共享"
            capsuleText = "未获共享授权"
        case "consent_timeout":
            badgeText = "请求超时"
            titleText = "等待确认超时"
            capsuleText = "等待确认超时"
        case "host_locked":
            badgeText = "设备锁屏"
            titleText = "被控端已锁屏"
            capsuleText = "被控端已锁屏"
        case "control_denied":
            badgeText = "未允许控制"
            titleText = "对方未允许控制"
            capsuleText = "对方未允许控制"
        case "peer_unpaired":
            badgeText = "配对已解除"
            titleText = "对方已解除配对"
            capsuleText = "对方已解除配对"
        default:
            badgeText = "已被断开"
            titleText = "远控连接已断开"
            capsuleText = "连接已被断开"
        }
        let fallbackSub = ViewerWireCodec.formatSessionEndedMessage(reason: normReason, by: by)
        let statusPillText: String
        if normReason == "control_denied" {
            statusPillText = "请在对方设备开启「允许控制本机」后重试"
        } else if normReason == "peer_unpaired" {
            statusPillText = "如需继续控制请重新添加并配对设备"
        } else {
            statusPillText = "自动重连已暂停，可手动重新接管"
        }
        let primaryBtnTitle = (normReason == "control_denied" || normReason == "peer_unpaired") ? "" : "重新接管"
        return HudWaitModalPresentation(
            tone: .danger,
            badgeText: badgeText,
            titleText: titleText,
            subtitleText: resolveSubtitle(msg, fallback: fallbackSub),
            statusPillText: statusPillText,
            secondaryButtonTitle: "退出会话",
            secondaryButtonIsDanger: true,
            primaryButtonTitle: primaryBtnTitle,
            capsuleText: capsuleText
        )
    }
}

public func hudClassifyStatusNoticeTone(
    _ statusNotice: String,
    isAdaptingResolution: Bool,
    isTempSuspended: Bool
) -> HudNoticeTone {
    if isAdaptingResolution || isTempSuspended {
        return .warning
    }
    if statusNotice.isEmpty {
        return .info
    }
    if statusNotice.contains("暂不提供中继服务") ||
        statusNotice.contains("仅提供P2P") ||
        statusNotice.contains("暂停") ||
        statusNotice.contains("正在适配分辨率") ||
        statusNotice.contains("需先授予") ||
        statusNotice.contains("未授予") {
        return .warning
    }
    if statusNotice.contains("失败") ||
        statusNotice.contains("错误") ||
        statusNotice.contains("不可达") ||
        statusNotice.contains("不可用") {
        return .danger
    }
    return .info
}

public func hudShouldShowSubpageStatusBanner(
    activePage: Int,
    statusNotice: String,
    isAdaptingResolution: Bool,
    isTempSuspended: Bool
) -> Bool {
    guard activePage != 0, !statusNotice.isEmpty else { return false }
    let tone = hudClassifyStatusNoticeTone(
        statusNotice,
        isAdaptingResolution: isAdaptingResolution,
        isTempSuspended: isTempSuspended
    )
    return activePage == 3 || tone != .info || isAdaptingResolution || isTempSuspended
}

public func hudResolveCodecLabel(cfg: ViewerConfig, telemetry: ViewerTelemetry) -> String {
    guard hudIsStreamSession(cfg) else { return "RDP" }
    if telemetry.streamWidth > 0 || telemetry.decodeFps > 0.5 {
        return telemetry.isHevc ? "HEVC" : "H.264"
    }
    return cfg.preferHevc ? "HEVC" : "H.264"
}

public func hudBuildNetworkLines(
    cfg: ViewerConfig,
    telemetry: ViewerTelemetry,
    actualW: Int,
    actualH: Int,
    elapsedSeconds: Int,
    networkLabel: String,
    isTempSuspended: Bool = false,
    isAdaptingResolution: Bool = false,
    statusNotice: String = ""
) -> [HudTextLine] {
    var lines: [HudTextLine] = []
    let isStream = hudIsStreamSession(cfg)

    lines.append(HudTextLine(hudFormatElapsedHms(elapsedSeconds)))
    lines.append(HudTextLine(hudResolveTransportModeLabel(cfg: cfg, telemetry: telemetry)))

    let codec = hudResolveCodecLabel(cfg: cfg, telemetry: telemetry)
    lines.append(HudTextLine(isStream ? "串流 \(codec)" : "RDP 桌面"))

    if isStream {
        let fpsVal = telemetry.decodeFps > 0.5 ? telemetry.decodeFps : Double(cfg.streamFps)
        let fpsInt = max(0, Int(fpsVal.rounded()))
        lines.append(HudTextLine("\(fpsInt) fps"))
    }

    let rxBps = hudResolveEffectiveRxBytesPerSec(cfg: cfg, telemetry: telemetry)
    lines.append(HudTextLine(hudFormatBitrateSpaced(rxBps)))

    if telemetry.rttMs >= 0.0 {
        let rttInt = Int(telemetry.rttMs.rounded())
        lines.append(HudTextLine("\(rttInt) ms", isAlert: telemetry.rttMs > HudAlertThresholds.rttAlertMs))
        if telemetry.jitterMs >= 0.0 {
            lines.append(HudTextLine(String(format: "%.1f ms jit.", telemetry.jitterMs)))
        }
    } else {
        lines.append(HudTextLine("-- ms"))
    }

    let lossSafe = max(0.0, telemetry.lossPct)
    lines.append(HudTextLine(
        String(format: "%.1f%% loss", lossSafe),
        isAlert: telemetry.lossPct > HudAlertThresholds.lossAlertPercent
    ))

    let effW = actualW > 0 ? actualW : (telemetry.streamWidth > 0 ? telemetry.streamWidth : max(0, cfg.width))
    let effH = actualH > 0 ? actualH : (telemetry.streamHeight > 0 ? telemetry.streamHeight : max(0, cfg.height))
    lines.append(HudTextLine("\(max(0, effW))x\(max(0, effH))"))

    let net = networkLabel.trimmingCharacters(in: .whitespacesAndNewlines)
    lines.append(HudTextLine(net.isEmpty ? "Network" : net))
    _ = isTempSuspended
    _ = isAdaptingResolution
    _ = statusNotice

    return lines
}

public let kHudDefaultControlPanelWidth: Double = 380.0
public let kHudHeroTileMinWidth: Double = 74.0
public let kHudHeroTileOrderDefaultsKey: String = "ldq_hud_hero_tile_order"
public let kHudCapsuleYFractionDefaultsKey: String = "ldq_hud_capsule_y_fraction"
public let kHudDefaultHeroTileOrder: [String] = [
    "disconnect",
    "fullscreen",
    "audio",
    "reconnect",
    "viewOnly",
    "floating",
    "rotate",
]

public func hudParseHeroTileOrder(_ raw: String?) -> [String] {
    guard let raw, !raw.isEmpty else { return [] }
    var out: [String] = []
    var seen = Set<String>()
    for part in raw.split(separator: ",") {
        let key = part.trimmingCharacters(in: .whitespacesAndNewlines)
        if !key.isEmpty && seen.insert(key).inserted {
            out.append(key)
        }
    }
    return out
}

public func hudFormatHeroTileOrder(_ order: [String]) -> String {
    var out: [String] = []
    var seen = Set<String>()
    for raw in order {
        let key = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if !key.isEmpty && seen.insert(key).inserted {
            out.append(key)
        }
    }
    return out.joined(separator: ",")
}

public func hudMergeHeroTileOrder(
    _ saved: [String],
    defaults: [String] = kHudDefaultHeroTileOrder
) -> [String] {
    let allowed = Set(defaults)
    var out: [String] = []
    var seen = Set<String>()
    for key in saved where allowed.contains(key) && seen.insert(key).inserted {
        out.append(key)
    }
    for key in defaults where seen.insert(key).inserted {
        out.append(key)
    }
    return out
}

public func hudReorderHeroFullOrderByVisibleSwap(
    fullOrder: [String],
    movingKey: String,
    targetKey: String
) -> [String] {
    guard !movingKey.isEmpty, !targetKey.isEmpty, movingKey != targetKey,
          let movingIdx = fullOrder.firstIndex(of: movingKey),
          let targetIdx = fullOrder.firstIndex(of: targetKey) else {
        return fullOrder
    }
    var next = fullOrder
    next.remove(at: movingIdx)
    next.insert(movingKey, at: targetIdx)
    return next
}

public func hudComputeHeroTileSwapTargetIndex(
    currentIndex: Int,
    tileWidth: Double,
    spacing: Double,
    dragOffsetX: Double,
    itemCount: Int
) -> Int {
    let step = tileWidth + spacing
    guard itemCount > 1, currentIndex >= 0, currentIndex < itemCount, step > 0, dragOffsetX.isFinite else {
        return currentIndex
    }
    let deltaSteps = Int((dragOffsetX / step).rounded())
    return min(max(currentIndex + deltaSteps, 0), itemCount - 1)
}

public func hudComputeHeroTileAutoScrollDelta(
    pointerX: Double,
    viewportLeft: Double,
    viewportRight: Double,
    edge: Double = 36.0,
    maxStep: Double = 10.0
) -> Double {
    guard pointerX.isFinite, viewportRight > viewportLeft, edge > 0, maxStep > 0 else { return 0 }
    if pointerX < viewportLeft + edge {
        let ratio = min(max((viewportLeft + edge - pointerX) / edge, 0), 1)
        return -max(2.0, (ratio * maxStep).rounded())
    }
    if pointerX > viewportRight - edge {
        let ratio = min(max((pointerX - (viewportRight - edge)) / edge, 0), 1)
        return max(2.0, (ratio * maxStep).rounded())
    }
    return 0
}

/// Converts horizontal or vertical scroll wheel deltas over the home hero tile strip into horizontal scroll points.
/// Vertical wheel input must also scroll horizontally even when `hasPreciseScrollingDeltas` is true, because
/// remote wheel events injected via `CGEvent(..., units: .pixel, ...)` always report precise deltas.
public func hudResolveHorizontalTileScrollDelta(
    scrollingDeltaX: Double,
    scrollingDeltaY: Double,
    hasPreciseScrollingDeltas: Bool
) -> Double {
    let hasH = abs(scrollingDeltaX) > 0.01
    let hasV = abs(scrollingDeltaY) > 0.01
    let scale = hasPreciseScrollingDeltas ? 1.0 : 24.0
    if hasH && (!hasV || abs(scrollingDeltaX) >= abs(scrollingDeltaY)) {
        return -scrollingDeltaX * scale
    }
    if hasV {
        return -scrollingDeltaY * scale
    }
    return 0.0
}

public func hudComputePanelQuickTileWidth(
    availableWidth: Double,
    tileCount: Int,
    spacing: Double = 6.0,
    minTileWidth: Double = kHudHeroTileMinWidth
) -> Double {
    guard tileCount > 0, availableWidth > 0 else { return minTileWidth }
    let totalGaps = spacing * Double(max(0, tileCount - 1))
    let evenW = (availableWidth - totalGaps) / Double(tileCount)
    return max(evenW, minTileWidth)
}

public func hudShouldDockControlPanelOutsideRight(
    isAndroidHost: Bool,
    isFullscreen: Bool,
    isFloating: Bool,
    containerWidth: Double,
    desiredPanelWidth: Double = kHudDefaultControlPanelWidth
) -> Bool {
    if isFullscreen || isFloating {
        return false
    }
    if isAndroidHost {
        return true
    }
    return containerWidth > 0 && containerWidth < desiredPanelWidth + 48.0
}

/// Determines whether clicking the main-window backdrop should dismiss the open control panel.
/// When the panel is docked outside in its own NSPanel (`isDockedOutside` or different NSWindow),
/// any click inside the main viewer window is outside the panel and must dismiss it immediately
/// instead of converting coordinates across unrelated window coordinate spaces.
public func hudShouldDismissPanelBackdropClick(
    isDrawerHidden: Bool,
    isDockedOutside: Bool,
    sameWindow: Bool,
    drawerBounds: ViewerWindowRect,
    localX: Double,
    localY: Double
) -> Bool {
    guard !isDrawerHidden else { return false }
    if isDockedOutside || !sameWindow {
        return true
    }
    let insideDrawer = localX >= drawerBounds.x
        && localX < drawerBounds.x + drawerBounds.width
        && localY >= drawerBounds.y
        && localY < drawerBounds.y + drawerBounds.height
    return !insideDrawer
}

public func hudComputeControlPanelWidth(
    dockOutsideRight: Bool,
    containerWidth: Double,
    availableWorkWidth: Double = 0.0,
    desiredPanelWidth: Double = kHudDefaultControlPanelWidth
) -> Double {
    if dockOutsideRight {
        if availableWorkWidth > 0 {
            let maxWorkW = max(280.0, availableWorkWidth - 20.0)
            return min(desiredPanelWidth, maxWorkW)
        }
        return desiredPanelWidth
    }
    let safeContainerW = containerWidth > 0 ? containerWidth : 1280.0
    let minW = min(310.0, max(280.0, safeContainerW - 20.0))
    let maxW = max(310.0, safeContainerW - 20.0)
    return min(max(desiredPanelWidth, minW), maxW)
}

/// Computes the screen-space frame (AppKit bottom-left origin) for a control panel docked outside the right edge
/// of the viewer window, clamping within `visibleFrame` while preserving full panel width whenever space allows.
public func hudComputeRightDockedPanelFrame(
    anchorMaxX: Double,
    clientMinY: Double,
    clientMaxY: Double,
    visibleMinX: Double,
    visibleMinY: Double,
    visibleW: Double,
    visibleH: Double,
    panelW: Double,
    panelH: Double,
    capsuleH: Double,
    yFraction: Double,
    gap: Double = 8.0,
    screenMargin: Double = 10.0,
    capsuleMarginV: Double = 8.0
) -> ViewerWindowRect {
    let desiredX = anchorMaxX + gap
    let minX = visibleMinX + screenMargin
    let maxX = max(minX, visibleMinX + visibleW - panelW - screenMargin)
    let x = min(max(desiredX, minX), maxX)

    let maxPanelH = max(260.0, visibleH - screenMargin * 2.0)
    let effH = min(panelH, maxPanelH)

    let clientH = max(0.0, clientMaxY - clientMinY)
    let clampedFrac = min(max(yFraction, 0.0), 1.0)
    let capSpan = max(0.0, clientH - capsuleH - capsuleMarginV * 2.0)
    let capTopFromClientTop = capsuleMarginV + capSpan * clampedFrac
    let capTopScreenY = clientMaxY - capTopFromClientTop
    let anchorScreenY = capTopScreenY - max(1.0, capsuleH) * clampedFrac
    let desiredTopScreenY = anchorScreenY + effH * clampedFrac
    let desiredOriginY = desiredTopScreenY - effH

    let minY = visibleMinY + screenMargin
    let maxY = max(minY, visibleMinY + visibleH - effH - screenMargin)
    let y = min(max(desiredOriginY, minY), maxY)
    return ViewerWindowRect(x: x, y: y, width: panelW, height: effH)
}

public func hudComputePanelAnchorLocalX(
    panelMinX: Double,
    panelW: Double,
    capsuleMinX: Double,
    capsuleW: Double,
    pad: Double = 16.0
) -> Double {
    let capCenterX = capsuleMinX + capsuleW * 0.5
    return min(max(capCenterX - panelMinX, pad), max(pad, panelW - pad))
}

public func hudComputeAnchoredPanelTopOffset(
    containerHeight: Double,
    panelHeight: Double,
    capsuleHeight: Double,
    yFraction: Double,
    margin: Double = 10.0,
    capsuleMarginV: Double = 8.0
) -> Double {
    let clampedFrac = min(max(yFraction, 0.0), 1.0)
    let maxPanelH = max(180.0, containerHeight - margin * 2.0)
    let effPanelH = min(panelHeight, maxPanelH)
    let minTop = margin
    let maxTop = max(minTop, containerHeight - effPanelH - margin)

    let capMinTop = capsuleMarginV
    let capMaxTop = max(capMinTop, containerHeight - capsuleHeight - capsuleMarginV)
    let capTop = capMinTop + (capMaxTop - capMinTop) * clampedFrac
    let anchorOnCapsuleY = capTop + max(1.0, capsuleHeight) * clampedFrac
    let desiredTop = anchorOnCapsuleY - effPanelH * clampedFrac
    return min(max(desiredTop, minTop), maxTop)
}

public func hudComputeRightImeSwitchButtonTopOffset(
    containerHeight: Double,
    capsuleTop: Double,
    capsuleHeight: Double,
    buttonSize: Double = 40.0,
    gap: Double = 8.0,
    marginV: Double = 8.0
) -> Double {
    let minTop = marginV
    let maxTop = max(minTop, containerHeight - buttonSize - marginV)
    let belowTop = capsuleTop + capsuleHeight + gap
    if belowTop <= maxTop {
        return max(minTop, belowTop)
    }
    let aboveTop = capsuleTop - gap - buttonSize
    return min(max(aboveTop, minTop), maxTop)
}

public let hudAndroidBottomNavBarHeight: Double = 40.0

public func hudResolveAndroidBottomNavTabIndex(x: Double, barWidth: Double) -> Int {
    let safeW = max(1.0, barWidth)
    let frac = min(max(x / safeW, 0.0), 0.9999)
    if frac < (1.0 / 3.0) { return 0 }
    if frac < (2.0 / 3.0) { return 1 }
    return 2
}

public func hudAndroidBottomNavActionForTab(_ tabIndex: Int) -> UInt8 {
    switch tabIndex {
    case 0: return SpecialAction.androidRecents
    case 1: return SpecialAction.androidHome
    default: return SpecialAction.androidBack
    }
}

public func hudComputeAndroidBottomNavRect(
    fitRectTopDown: AspectFitRect,
    navHeight: Double = hudAndroidBottomNavBarHeight
) -> ViewerWindowRect {
    ViewerWindowRect(
        x: fitRectTopDown.x,
        y: fitRectTopDown.y + fitRectTopDown.height,
        width: max(1.0, fitRectTopDown.width),
        height: max(1.0, navHeight)
    )
}

public func hudComputeAndroidBottomNavCanvasSwipePoint(
    isStart: Bool,
    downX: Double,
    downY: Double,
    currentX: Double,
    currentY: Double,
    canvasWidth: Double,
    canvasHeight: Double
) -> (x: Double, y: Double) {
    let maxX = max(0.0, canvasWidth - 1.0)
    let maxY = max(0.0, canvasHeight - 1.0)
    if isStart {
        return (min(max(downX, 0.0), maxX), maxY)
    }
    let upwardTravel = max(0.0, downY - currentY)
    return (
        min(max(currentX, 0.0), maxX),
        min(max(maxY - upwardTravel, 0.0), maxY)
    )
}

public struct HudPanelDockAnimFrame: Equatable, Sendable {
    public var scaleX: Double
    public var scaleY: Double
    public var alpha: Double

    public init(scaleX: Double, scaleY: Double, alpha: Double) {
        self.scaleX = scaleX
        self.scaleY = scaleY
        self.alpha = alpha
    }
}

/// Evaluates anchored spring-open / cubic-close transform matching Windows `hud_format.hpp` and Android `RemoteSessionActivity`.
public func hudEvaluatePanelDockAnimation(closing: Bool, rawProgress: Double) -> HudPanelDockAnimFrame {
    let t = min(max(rawProgress, 0.0), 1.0)
    if !closing {
        if t >= 1.0 {
            return HudPanelDockAnimFrame(scaleX: 1.0, scaleY: 1.0, alpha: 1.0)
        }
        let u = t - 1.0
        let c1 = 0.85
        let c3 = c1 + 1.0
        let spring = 1.0 + c3 * u * u * u + c1 * u * u
        let sx = min(max(0.16 + (1.0 - 0.16) * spring, 0.12), 1.05)
        let sy = min(max(0.10 + (1.0 - 0.10) * spring, 0.08), 1.05)
        let alpha = min(max(0.18 + t * 2.6, 0.0), 1.0)
        return HudPanelDockAnimFrame(scaleX: sx, scaleY: sy, alpha: alpha)
    }
    if t >= 1.0 {
        return HudPanelDockAnimFrame(scaleX: 0.16, scaleY: 0.10, alpha: 0.0)
    }
    let ease = 1.0 - pow(1.0 - t, 2.15)
    let sx = min(max(1.0 - (1.0 - 0.16) * ease, 0.12), 1.0)
    let sy = min(max(1.0 - (1.0 - 0.10) * ease, 0.08), 1.0)
    let alpha = min(max(1.0 - pow(t, 1.65), 0.0), 1.0)
    return HudPanelDockAnimFrame(scaleX: sx, scaleY: sy, alpha: alpha)
}

// MARK: - CLI & Stdin Bootstrap Parser

public struct ViewerLaunchOptions: Equatable, Sendable {
    public var config: ViewerConfig
    public var showHelp: Bool = false
    public var showVersion: Bool = false

    public init(config: ViewerConfig = ViewerConfig(), showHelp: Bool = false, showVersion: Bool = false) {
        self.config = config
        self.showHelp = showHelp
        self.showVersion = showVersion
    }
}

public enum ViewerCliParser {
    public static func parse(arguments: [String], stdinData: Data? = nil) throws -> ViewerLaunchOptions {
        var opts = ViewerLaunchOptions()
        let useStdinInit = arguments.dropFirst().contains("--stdin-init")

        if useStdinInit, let stdinData, !stdinData.isEmpty {
            // Decode single JSON payload first so explicit CLI flags can still override individual fields.
            if let text = String(data: stdinData, encoding: .utf8)?
                .trimmingCharacters(in: .whitespacesAndNewlines),
               let jsonBytes = text.data(using: .utf8),
               !jsonBytes.isEmpty {
                let decoded = try JSONDecoder().decode(ViewerConfig.self, from: jsonBytes)
                opts.config = decoded
            }
        }

        var i = 1
        while i < arguments.count {
            let arg = arguments[i]
            switch arg {
            case "--help", "-h":
                opts.showHelp = true
            case "--version", "-v":
                opts.showVersion = true
            case "--stdin-init":
                break
            case "--host":
                i += 1; if i < arguments.count { opts.config.host = arguments[i] }
            case "--port":
                i += 1; if i < arguments.count { opts.config.port = Int(arguments[i]) ?? 0 }
            case "--auth-token":
                i += 1; if i < arguments.count { opts.config.authToken = arguments[i] }
            case "--unlock-password":
                i += 1; if i < arguments.count { opts.config.unlockPassword = arguments[i] }
            case "--profile-name":
                i += 1; if i < arguments.count { opts.config.profileName = arguments[i] }
            case "--ctrl-addr":
                i += 1; if i < arguments.count { opts.config.ctrlAddr = arguments[i] }
            case "--ctrl-token":
                i += 1; if i < arguments.count { opts.config.ctrlToken = arguments[i] }
            case "--width":
                i += 1; if i < arguments.count { opts.config.width = Int(arguments[i]) ?? 0 }
            case "--height":
                i += 1; if i < arguments.count { opts.config.height = Int(arguments[i]) ?? 0 }
            case "--scale":
                i += 1; if i < arguments.count { opts.config.scalePercent = Int(arguments[i]) ?? 0 }
            case "--fps":
                i += 1; if i < arguments.count { opts.config.streamFps = Int(arguments[i]) ?? 60 }
            case "--bitrate":
                i += 1; if i < arguments.count { opts.config.targetBitrateMbps = Int(arguments[i]) ?? 15 }
            case "--fullscreen":
                opts.config.fullscreen = true
            case "--windowed":
                opts.config.fullscreen = false
            case "--no-hevc":
                opts.config.preferHevc = false
            case "--hevc":
                opts.config.preferHevc = true
            case "--virtual-display":
                opts.config.useVirtualDisplay = true
            case "--physical-display":
                opts.config.useVirtualDisplay = false
            case "--privacy":
                opts.config.privacyScreen = true
            case "--no-audio":
                opts.config.redirectAudio = false
            case "--no-clipboard":
                opts.config.redirectClipboard = false
            case "--no-intercept":
                opts.config.interceptSystemKeys = false
            case "--swap-cmd-ctrl":
                opts.config.swapCmdCtrl = true
            case "--no-swap-cmd-ctrl":
                opts.config.swapCmdCtrl = false
            case "--light-theme":
                opts.config.lightTheme = true
                opts.config.themeMode = "light"
            default:
                break
            }
            i += 1
        }
        opts.config.applyInitDefaultsIfNeeded()
        return opts
    }
}

public func hudIsReservedPortForwardHostPort(_ port: Int) -> Bool {
    port == 3389 || port == 34880 || port == 34881 || port == 34890
}

public func hudNormalizePortForwardRules(_ rules: [ViewerPortForwardRule]) -> [ViewerPortForwardRule] {
    rules.enumerated().map { idx, rule in
        var r = rule
        if r.id.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            r.id = "pf-\(idx + 1)"
        }
        if r.direction != "reverse" {
            r.direction = "forward"
        }
        let trimName = r.name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        r.name = trimName.isEmpty ? nil : trimName
        let rh = r.remoteHost?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        r.remoteHost = rh.isEmpty ? "127.0.0.1" : rh
        let lh = r.localHost?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        r.localHost = lh.isEmpty ? "127.0.0.1" : lh
        return r
    }
}

public func hudValidatePortForwardRules(_ rules: [ViewerPortForwardRule]) -> String? {
    var usedLocalFwd = Set<Int>()
    var usedRemoteRev = Set<Int>()
    for r in rules {
        if r.localPort < 1 || r.localPort > 65535 || r.remotePort < 1 || r.remotePort > 65535 {
            return "端口号必须在 1 到 65535 之间"
        }
        let isRev = (r.direction == "reverse")
        if r.enabled {
            if isRev {
                if hudIsReservedPortForwardHostPort(r.remotePort) {
                    return "被控端端口与内置远控服务端口（3389/34880/34881/34890）冲突"
                }
                if !usedRemoteRev.insert(r.remotePort).inserted {
                    return "启用中的反向映射被控端端口不能重复"
                }
            } else {
                if !usedLocalFwd.insert(r.localPort).inserted {
                    return "启用中的正向映射本地端口不能重复"
                }
            }
        }
    }
    return nil
}

public func hudRouteStructuralKey(_ route: ViewerRouteItem) -> String {
    "\(route.kind)|\(route.label)|\(route.nodeName ?? "")|\(route.addr)|\(route.reachable)|\(route.relayDisabled == true)|\(route.current)"
}

public func hudNetworkPanelRequiresRebuild(prev: ViewerTelemetry, next: ViewerTelemetry) -> Bool {
    if prev.portForwards != next.portForwards { return true }
    if prev.reverseForwardUnsupported != next.reverseForwardUnsupported { return true }
    if prev.relayDisabled != next.relayDisabled { return true }
    if prev.sessionProtocol != next.sessionProtocol { return true }
    if prev.transportMode != next.transportMode { return true }
    if prev.autoSwitchRelay != next.autoSwitchRelay { return true }
    if prev.aggressivePunch != next.aggressivePunch { return true }
    if prev.idlePrewarmMode != next.idlePrewarmMode { return true }
    if prev.punchStrength != next.punchStrength { return true }
    if prev.tunnelRoom != next.tunnelRoom { return true }
    if prev.hasTunnelToken != next.hasTunnelToken { return true }
    if prev.relayPoolIds != next.relayPoolIds { return true }
    if prev.relayPool != next.relayPool { return true }
    if prev.routes.count != next.routes.count { return true }
    for (a, b) in zip(prev.routes, next.routes) {
        if hudRouteStructuralKey(a) != hudRouteStructuralKey(b) {
            return true
        }
    }
    return false
}

public func hudShouldAutoRetryStreamRecovery(
    shuttingDown: Bool,
    isSessionEnded: Bool,
    isHostUpdating: Bool,
    hasReceivedFirstFrame: Bool
) -> Bool {
    !shuttingDown && !isSessionEnded && !isHostUpdating && !hasReceivedFirstFrame
}
