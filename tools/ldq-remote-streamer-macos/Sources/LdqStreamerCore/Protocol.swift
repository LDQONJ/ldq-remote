import Foundation

public enum MsgType: UInt8, Sendable {
    case videoFrame = 0x01
    case videoInfo = 0x02
    case cursorState = 0x03
    case streamStats = 0x04
    case audioInfo = 0x05
    case audioFrame = 0x06
    case clipboardText = 0x07
    case caretPos = 0x08
    case hostUpdating = 0x09
    case extendControl = 0x0A
    case sessionEnded = 0x0B
    case cursorMetrics = 0x0C
    case hostAwaitingConsent = 0x0D
    case displayList = 0x0E
    case encoderList = 0x0F

    case hello = 0x10
    case setVideoConfig = 0x11
    case requestIDR = 0x12
    case keyEvent = 0x13
    case mouseMove = 0x14
    case mouseButton = 0x15
    case mouseScroll = 0x16
    case specialAction = 0x17
    case setBitrateCap = 0x18
    case tunnelMetrics = 0x19
    case unlockSession = 0x1A
    case textInput = 0x1B
    case touchInput = 0x1C
    case selectDisplay = 0x1E
    case auth = 0x1F
    case setVideoEncoder = 0x20
    case imeState = 0x21
    case imeToggle = 0x22
    case micControl = 0x23
    case micStatus = 0x24
    case micFrame = 0x25
}

public enum VideoFlags {
    public static let idr: UInt8 = 0x01
    public static let hevc: UInt8 = 0x02
}

public enum ConfigFlags {
    public static let hevc: UInt8 = 0x01
    public static let virtualDisplay: UInt8 = 0x02
    public static let privacyScreen: UInt8 = 0x04
    public static let cursorCache: UInt8 = 0x08
    public static let audioRedirect: UInt8 = 0x10
    public static let lockOnDisconnect: UInt8 = 0x20
    public static let extendDisplay: UInt8 = 0x40
    public static let blockHostInput: UInt8 = 0x80
}

public enum SpecialAction {
    public static let winTap: UInt8 = 1
    public static let ctrlAltDel: UInt8 = 2
    public static let disconnectLock: UInt8 = 3
    public static let extendDisconnect: UInt8 = 4
    public static let androidBack: UInt8 = 5
    public static let androidHome: UInt8 = 6
    public static let androidRecents: UInt8 = 7
    public static let androidLockScreen: UInt8 = 8
    public static let androidNotifications: UInt8 = 9
    public static let androidDimScreenOn: UInt8 = 10
    public static let androidDimScreenOff: UInt8 = 11
    public static let androidKeepUnlockedOn: UInt8 = 12
    public static let androidKeepUnlockedOff: UInt8 = 13
    public static let androidSwitchIme: UInt8 = 14
}

public enum TouchPhase {
    public static let down: UInt8 = 0
    public static let move: UInt8 = 1
    public static let up: UInt8 = 2
    public static let cancel: UInt8 = 3
}

public struct TouchContactEvent: Equatable, Sendable {
    public let id: UInt8
    public let phase: UInt8
    public let x: UInt16
    public let y: UInt16

    public init(id: UInt8, phase: UInt8, x: UInt16, y: UInt16) {
        self.id = id
        self.phase = phase
        self.x = x
        self.y = y
    }
}

public enum AudioCodec {
    public static let aac: UInt8 = 1
    public static let pcmS16: UInt8 = 2
}

public enum AudioFlags {
    public static let discontinuity: UInt8 = 0x01
}

public enum MicCodec: UInt8, Equatable, Sendable {
    case pcm = 0
    case opus = 1

    public static let opusBitrateBps: Int32 = 32_000
    public static let opusMaxFrameBytes: Int = 1276

    public var configName: String {
        switch self {
        case .pcm: return "pcm"
        case .opus: return "opus"
        }
    }

    public static func fromConfigName(_ raw: String?) -> MicCodec {
        normalizeMicrophoneCodec(raw) == "opus" ? .opus : .pcm
    }
}

public func normalizeMicrophoneCodec(_ raw: String?) -> String {
    let s = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    return s == "opus" ? "opus" : "pcm"
}

public func clampAudioVolume(_ percent: Int) -> Int {
    min(max(percent, 0), 100)
}

public func audioVolumePercentToGain(_ percent: Int) -> Float {
    let p = clampAudioVolume(percent)
    if p <= 0 { return 0.0 }
    if p >= 100 { return 1.0 }
    let x = Double(p) / 100.0
    return Float(x * sqrt(x))
}

public enum CursorFlags {
    public static let visible: UInt8 = 0x01
    public static let hasShape: UInt8 = 0x02
    public static let shapeRef: UInt8 = 0x04
    public static let cacheStore: UInt8 = 0x08
    public static let noPos: UInt8 = 0x10
}

public enum ProtocolLimits {
    public static let maxPacketBytes: Int = 16 * 1024 * 1024
    public static let maxClipboardUtf8Bytes: Int = 512 * 1024
    public static let maxTextInputUtf8Bytes: Int = 64 * 1024
}

@inline(__always)
public func readUInt16BE(_ data: Data, offset: Int) -> UInt16 {
    (UInt16(data[data.startIndex + offset]) << 8) | UInt16(data[data.startIndex + offset + 1])
}

@inline(__always)
public func readInt16BE(_ data: Data, offset: Int) -> Int16 {
    Int16(bitPattern: readUInt16BE(data, offset: offset))
}

@inline(__always)
public func readUInt32BE(_ data: Data, offset: Int) -> UInt32 {
    let i = data.startIndex + offset
    return (UInt32(data[i]) << 24)
        | (UInt32(data[i + 1]) << 16)
        | (UInt32(data[i + 2]) << 8)
        | UInt32(data[i + 3])
}

@inline(__always)
public func writeUInt16BE(_ v: UInt16, into dst: inout Data) {
    dst.append(UInt8((v >> 8) & 0xFF))
    dst.append(UInt8(v & 0xFF))
}

@inline(__always)
public func writeUInt32BE(_ v: UInt32, into dst: inout Data) {
    dst.append(UInt8((v >> 24) & 0xFF))
    dst.append(UInt8((v >> 16) & 0xFF))
    dst.append(UInt8((v >> 8) & 0xFF))
    dst.append(UInt8(v & 0xFF))
}

@inline(__always)
public func writeUInt64BE(_ v: UInt64, into dst: inout Data) {
    for shift in stride(from: 56, through: 0, by: -8) {
        dst.append(UInt8((v >> UInt64(shift)) & 0xFF))
    }
}

public enum StreamProtocol {
    public static func encodePacket(type: UInt8, payload: Data = Data()) -> Data {
        var out = Data(capacity: 5 + payload.count)
        writeUInt32BE(UInt32(1 + payload.count), into: &out)
        out.append(type)
        if !payload.isEmpty {
            out.append(payload)
        }
        return out
    }

    public static let videoInfoFlagHevc: UInt8 = 0x01
    public static let videoInfoFlagDiscreteResolution: UInt8 = 0x02

    public static func encodeVideoInfo(
        captureW: UInt16,
        captureH: UInt16,
        streamW: UInt16,
        streamH: UInt16,
        fps: UInt8,
        isHEVC: Bool,
        discreteResolution: Bool = false,
        cursorRefHeightPx: UInt16 = 0,
        hostScalePercent: UInt16 = 0
    ) -> Data {
        let includeCursorMeta = (cursorRefHeightPx > 0 || hostScalePercent > 0)
        var payload = Data(capacity: includeCursorMeta ? 14 : 10)
        writeUInt16BE(captureW, into: &payload)
        writeUInt16BE(captureH, into: &payload)
        writeUInt16BE(streamW, into: &payload)
        writeUInt16BE(streamH, into: &payload)
        payload.append(fps)
        var flags: UInt8 = isHEVC ? videoInfoFlagHevc : 0
        if discreteResolution {
            flags |= videoInfoFlagDiscreteResolution
        }
        payload.append(flags)
        if includeCursorMeta {
            writeUInt16BE(cursorRefHeightPx, into: &payload)
            writeUInt16BE(hostScalePercent, into: &payload)
        }
        return payload
    }

    public static func encodeCursorMetrics(
        refHeightPx: UInt16,
        hostScalePercent: UInt16
    ) -> Data {
        var payload = Data(capacity: 4)
        writeUInt16BE(refHeightPx, into: &payload)
        writeUInt16BE(hostScalePercent, into: &payload)
        return payload
    }

    public static func encodeVideoFrame(
        isIDR: Bool,
        isHEVC: Bool,
        ptsUs: UInt64,
        seq: UInt32,
        annexBData: Data
    ) -> Data {
        var payload = Data(capacity: 13 + annexBData.count)
        var flags: UInt8 = 0
        if isIDR { flags |= VideoFlags.idr }
        if isHEVC { flags |= VideoFlags.hevc }
        payload.append(flags)
        writeUInt64BE(ptsUs, into: &payload)
        writeUInt32BE(seq, into: &payload)
        payload.append(annexBData)
        return payload
    }

    public static func encodeCursorState(
        visible: Bool,
        positionChanged: Bool,
        x: UInt16,
        y: UInt16,
        shapeW: UInt16 = 0,
        shapeH: UInt16 = 0,
        hotX: UInt16 = 0,
        hotY: UInt16 = 0,
        hasShape: Bool = false,
        shapeRef: Bool = false,
        cacheStore: Bool = false,
        shapeHash: UInt32 = 0,
        shapeSeq: UInt8 = 0,
        rgba: Data = Data()
    ) -> Data {
        var flags: UInt8 = 0
        if visible { flags |= CursorFlags.visible }
        if !positionChanged { flags |= CursorFlags.noPos }
        let includeCacheFields = shapeRef || (hasShape && cacheStore)
        if hasShape { flags |= CursorFlags.hasShape }
        if shapeRef { flags |= CursorFlags.shapeRef }
        if cacheStore { flags |= CursorFlags.cacheStore }

        var payload = Data(capacity: (includeCacheFields ? 18 : 13) + (hasShape ? rgba.count : 0))
        payload.append(flags)
        writeUInt16BE(x, into: &payload)
        writeUInt16BE(y, into: &payload)
        writeUInt16BE(shapeW, into: &payload)
        writeUInt16BE(shapeH, into: &payload)
        writeUInt16BE(hotX, into: &payload)
        writeUInt16BE(hotY, into: &payload)
        if includeCacheFields {
            writeUInt32BE(shapeHash, into: &payload)
            payload.append(shapeSeq)
        }
        if hasShape && !rgba.isEmpty {
            payload.append(rgba)
        }
        return payload
    }

    public static func encodeAudioInfo(
        codec: UInt8,
        sampleRate: UInt32,
        channels: UInt8,
        bitsPerSample: UInt8,
        codecConfig: Data
    ) -> Data {
        let cfg = codecConfig.prefix(255)
        var payload = Data(capacity: 8 + cfg.count)
        payload.append(codec)
        writeUInt32BE(sampleRate, into: &payload)
        payload.append(channels)
        payload.append(bitsPerSample)
        payload.append(UInt8(cfg.count))
        if !cfg.isEmpty {
            payload.append(cfg)
        }
        return payload
    }

    public static func encodeAudioFrame(
        ptsUs: UInt64,
        seq: UInt32,
        discontinuity: Bool,
        data: Data
    ) -> Data {
        var payload = Data(capacity: 13 + data.count)
        writeUInt64BE(ptsUs, into: &payload)
        writeUInt32BE(seq, into: &payload)
        payload.append(discontinuity ? AudioFlags.discontinuity : 0)
        payload.append(data)
        return payload
    }

    public static func encodeCaretPos(
        valid: Bool,
        x: UInt16,
        y: UInt16,
        height: UInt16
    ) -> Data {
        var payload = Data(capacity: 7)
        payload.append(valid ? 1 : 0)
        writeUInt16BE(valid ? x : 0, into: &payload)
        writeUInt16BE(valid ? y : 0, into: &payload)
        writeUInt16BE(valid ? height : 0, into: &payload)
        return payload
    }

    public static func parseTouchFrame(_ payload: Data) -> [TouchContactEvent]? {
        guard !payload.isEmpty else { return nil }
        let start = payload.startIndex
        let count = min(Int(payload[start]), 10)
        guard count > 0, payload.count >= 1 + count * 6 else { return nil }
        var out: [TouchContactEvent] = []
        out.reserveCapacity(count)
        for idx in 0..<count {
            let off = 1 + idx * 6
            let id = payload[start + off]
            let phase = payload[start + off + 1]
            let x = readUInt16BE(payload, offset: off + 2)
            let y = readUInt16BE(payload, offset: off + 4)
            out.append(TouchContactEvent(id: id, phase: phase, x: x, y: y))
        }
        return out
    }
}

public struct StreamSessionConfig: Equatable, Sendable {
    public var requestedWidth: Int = 0
    public var requestedHeight: Int = 0
    public var fps: Int = 60
    public var bitrateBps: Int = 12_000_000
    public var congestionCapBps: Int = 0
    public var streamScalePercent: Int = 0
    public var preferHEVC: Bool = true
    public var useVirtualDisplay: Bool = false
    public var extendDisplay: Bool = false
    public var extendPlacement: ExtendPlacement = .right
    public var privacyScreen: Bool = false
    public var enableCursorCache: Bool = false
    public var redirectAudio: Bool = false
    public var lockOnDisconnect: Bool = false
    public var blockHostInput: Bool = false
    public var hasDisplaySelect: Bool = false
    public var selectedDisplayId: String = ""
    public var displayOverrideWidth: Int = 0
    public var displayOverrideHeight: Int = 0
    public var displayOverrideScalePercent: Int = 0

    public init() {}

    public var isTargetingPhysicalDisplay: Bool {
        guard hasDisplaySelect && !extendDisplay else { return false }
        if !useVirtualDisplay { return true }
        if privacyScreen { return false }
        return !selectedDisplayId.isEmpty && selectedDisplayId != "vdd"
    }

    public mutating func applySelectDisplayPayload(_ payload: Data) -> Bool {
        guard let msg = StreamProtocol.parseSelectDisplay(payload) else {
            return false
        }
        let cleanId = msg.displayId
        var w = msg.width
        var h = msg.height
        let validDims = w > 0 && h > 0 && ((w <= 7680 && h <= 4320) || (h > w && w <= 4320 && h <= 7680))
        if validDims {
            w &= ~1
            h &= ~1
        } else {
            w = 0
            h = 0
        }
        let sc = msg.scalePercent > 0 ? max(100, min(300, msg.scalePercent)) : 0
        let changed = !hasDisplaySelect
            || selectedDisplayId != cleanId
            || displayOverrideWidth != w
            || displayOverrideHeight != h
            || displayOverrideScalePercent != sc
        hasDisplaySelect = true
        selectedDisplayId = cleanId
        displayOverrideWidth = w
        displayOverrideHeight = h
        displayOverrideScalePercent = sc
        if cleanId == "vdd" {
            if w > 0 && h > 0 {
                let portrait = h > w && w <= 2400
                let maxW = portrait ? 2400 : 3840
                let maxH = portrait ? 3840 : 2400
                let cw = max(portrait ? 240 : 320, min(w, maxW)) & ~1
                var ch = max(portrait ? 320 : 240, min(h, maxH)) & ~1
                if portrait && Int64(cw) * Int64(ch) > Int64(3840) * Int64(2400) {
                    let capH = Int((Int64(3840) * Int64(2400)) / Int64(max(240, cw))) & ~1
                    ch = max(320, min(capH, maxH))
                }
                requestedWidth = cw
                requestedHeight = ch
            }
            streamScalePercent = sc
        }
        return changed
    }

    public var effectiveBitrateBps: Int {
        if congestionCapBps > 0 {
            return min(bitrateBps, congestionCapBps)
        }
        return bitrateBps
    }

    public mutating func applyVideoConfigPayload(_ payload: Data) -> (reinitVideo: Bool, bitrateChanged: Bool, audioChanged: Bool, inputBlockChanged: Bool) {
        guard payload.count >= 7 else { return (false, false, false, false) }
        let start = payload.startIndex
        let rawW = Int(readUInt16BE(payload, offset: 0))
        let rawH = Int(readUInt16BE(payload, offset: 2))
        let rawFPS = Int(payload[start + 4])
        let rawBitrateMbps = Int(payload[start + 5])
        let flags = payload[start + 6]

        let nextExtend = (flags & ConfigFlags.extendDisplay) != 0
        let nextVirtual = nextExtend || ((flags & ConfigFlags.virtualDisplay) != 0)
        let nextPrivacy = nextVirtual && !nextExtend && ((flags & ConfigFlags.privacyScreen) != 0)

        let reqPortrait = rawH > rawW && rawW <= 2400
        let maxW = nextExtend ? 3840 : (reqPortrait ? 2400 : 3840)
        let maxH = (nextVirtual || nextExtend || reqPortrait) ? 3840 : 2400
        let minW = reqPortrait ? 240 : 320
        let minH = reqPortrait ? 320 : 240
        let nextW = rawW > 0 ? max(minW, min(rawW, maxW)) & ~1 : 0
        let nextH = rawH > 0 ? max(minH, min(rawH, maxH)) & ~1 : 0
        let nextFPS = rawFPS > 0 ? max(15, min(rawFPS, 120)) : fps
        let nextBps = rawBitrateMbps > 0 ? max(1, min(rawBitrateMbps, 200)) * 1_000_000 : bitrateBps

        var nextScale = streamScalePercent
        if payload.count >= 9 {
            let rawScale = Int(readUInt16BE(payload, offset: 7))
            nextScale = rawScale == 0 ? 0 : max(100, min(300, rawScale))
        }

        var nextPlacement = extendPlacement
        if payload.count >= 10 {
            nextPlacement = ExtendPlacement.clamped(payload[start + 9])
        } else if !nextExtend {
            nextPlacement = .right
        }

        let nextHEVC = (flags & ConfigFlags.hevc) != 0
        let nextCursorCache = (flags & ConfigFlags.cursorCache) != 0
        let nextAudio = (flags & ConfigFlags.audioRedirect) != 0
        let nextLock = !nextExtend && (flags & ConfigFlags.lockOnDisconnect) != 0
        let nextBlock = !nextExtend && (flags & ConfigFlags.blockHostInput) != 0

        var displaySelectAdjusted = false
        if nextPrivacy || nextExtend {
            if hasDisplaySelect && !selectedDisplayId.isEmpty && selectedDisplayId != "vdd" {
                selectedDisplayId = "vdd"
                displaySelectAdjusted = true
            }
        } else if useVirtualDisplay && !nextVirtual && selectedDisplayId == "vdd" {
            selectedDisplayId = ""
            displayOverrideWidth = 0
            displayOverrideHeight = 0
            displayOverrideScalePercent = 0
            displaySelectAdjusted = true
        }

        let targetingPhysical = hasDisplaySelect && !nextExtend && (
            !nextVirtual || (!nextPrivacy && !selectedDisplayId.isEmpty && selectedDisplayId != "vdd")
        )
        let scaleAffectsVirtual = nextVirtual && !targetingPhysical && nextScale != streamScalePercent
        let reinit: Bool
        if targetingPhysical {
            reinit = nextFPS != fps
                || nextHEVC != preferHEVC
                || nextVirtual != useVirtualDisplay
                || nextExtend != extendDisplay
                || nextPrivacy != privacyScreen
                || displaySelectAdjusted
        } else {
            reinit = nextW != requestedWidth
                || nextH != requestedHeight
                || nextFPS != fps
                || nextHEVC != preferHEVC
                || nextVirtual != useVirtualDisplay
                || nextExtend != extendDisplay
                || (nextExtend && nextPlacement != extendPlacement)
                || nextPrivacy != privacyScreen
                || scaleAffectsVirtual
                || displaySelectAdjusted
        }
        let bitrateDirty = nextBps != bitrateBps
        let audioDirty = nextAudio != redirectAudio
        let inputBlockDirty = nextBlock != blockHostInput || nextPrivacy != privacyScreen

        requestedWidth = nextW
        requestedHeight = nextH
        fps = nextFPS
        bitrateBps = nextBps
        congestionCapBps = 0
        streamScalePercent = nextScale
        preferHEVC = nextHEVC
        useVirtualDisplay = nextVirtual
        extendDisplay = nextExtend
        extendPlacement = nextPlacement
        privacyScreen = nextPrivacy
        enableCursorCache = nextCursorCache
        redirectAudio = nextAudio
        lockOnDisconnect = nextLock
        blockHostInput = nextBlock

        return (reinit, bitrateDirty, audioDirty, inputBlockDirty)
    }

    public mutating func applyBitrateCapPayload(_ payload: Data) -> (changed: Bool, paceDelayMs: Int) {
        guard payload.count >= 4 else { return (false, 0) }
        let rawCap = Int(readUInt32BE(payload, offset: 0))
        let cap = max(500_000, min(rawCap, 200_000_000))
        let paceMs = payload.count >= 6 ? max(0, min(Int(readUInt16BE(payload, offset: 4)), 80)) : 0
        let changed = congestionCapBps != cap
        congestionCapBps = cap
        return (changed, paceMs)
    }
}

public enum AuthHelper {
    public static func parseStdinAuthLine(_ line: String) -> String? {
        let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.hasPrefix("AUTH ") else {
            return nil
        }
        let token = String(trimmed.dropFirst(5)).trimmingCharacters(in: .whitespacesAndNewlines)
        return token.isEmpty ? nil : token
    }

    public static func constantTimeEquals(_ a: Data, _ b: Data) -> Bool {
        if a.count != b.count {
            return false
        }
        var diff: UInt8 = 0
        for (x, y) in zip(a, b) {
            diff |= (x ^ y)
        }
        return diff == 0
    }
}

public func boundedUTF8Data(_ text: String, maxBytes: Int = ProtocolLimits.maxClipboardUtf8Bytes) -> Data {
    guard !text.isEmpty, maxBytes > 0 else { return Data() }
    let raw = Data(text.utf8)
    if raw.count <= maxBytes {
        return raw
    }
    var end = maxBytes
    var cont = 0
    while end > 0 && (raw[end - 1] & 0xC0) == 0x80 {
        end -= 1
        cont += 1
        if cont >= 4 { break }
    }
    if end > 0 && cont < 4 {
        let lead = raw[end - 1]
        let expectedLen: Int
        if (lead & 0x80) == 0 {
            expectedLen = 1
        } else if (lead & 0xE0) == 0xC0 {
            expectedLen = 2
        } else if (lead & 0xF0) == 0xE0 {
            expectedLen = 3
        } else if (lead & 0xF8) == 0xF0 {
            expectedLen = 4
        } else {
            expectedLen = 1
        }
        if expectedLen > 1 + cont {
            end -= 1
        } else {
            end += cont
        }
    }
    return raw.prefix(max(0, end))
}

public struct DisplayModeOptionPayload: Codable, Equatable, Sendable {
    public let w: Int
    public let h: Int

    public init(w: Int, h: Int) {
        self.w = w
        self.h = h
    }
}

public struct HostDisplayDescriptorPayload: Codable, Equatable, Sendable {
    public let id: String
    public let name: String
    public let isVirtual: Bool
    public let isPrimary: Bool
    public let width: Int
    public let height: Int
    public let nativeWidth: Int
    public let nativeHeight: Int
    public let scalePercent: Int
    public let nativeScalePercent: Int
    public let refreshRate: Int
    public let modes: [DisplayModeOptionPayload]

    public init(
        id: String,
        name: String,
        isVirtual: Bool,
        isPrimary: Bool,
        width: Int,
        height: Int,
        nativeWidth: Int,
        nativeHeight: Int,
        scalePercent: Int,
        nativeScalePercent: Int,
        refreshRate: Int,
        modes: [DisplayModeOptionPayload]
    ) {
        self.id = id
        self.name = name
        self.isVirtual = isVirtual
        self.isPrimary = isPrimary
        self.width = width
        self.height = height
        self.nativeWidth = nativeWidth
        self.nativeHeight = nativeHeight
        self.scalePercent = scalePercent
        self.nativeScalePercent = nativeScalePercent
        self.refreshRate = refreshRate
        self.modes = modes
    }
}

public struct DisplayListMessage: Codable, Equatable, Sendable {
    public let activeDisplayId: String
    public let displays: [HostDisplayDescriptorPayload]

    public init(activeDisplayId: String, displays: [HostDisplayDescriptorPayload]) {
        self.activeDisplayId = activeDisplayId
        self.displays = displays
    }
}

public struct SelectDisplayMessage: Codable, Equatable, Sendable {
    public let displayId: String
    public let width: Int
    public let height: Int
    public let scalePercent: Int
    public let followWindow: Bool?

    public var isFollowWindow: Bool {
        followWindow == true
    }

    public init(
        displayId: String,
        width: Int = 0,
        height: Int = 0,
        scalePercent: Int = 0,
        followWindow: Bool = false
    ) {
        self.displayId = displayId
        self.width = width
        self.height = height
        self.scalePercent = scalePercent
        self.followWindow = followWindow ? true : nil
    }
}

public func normalizeStreamEncoderPreference(_ raw: String?) -> String {
    let s = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    switch s {
    case "", "auto", "hw", "hardware", "gpu":
        return ""
    case "cpu", "sw", "software":
        return "cpu"
    case "nvidia", "nvenc", "gpu:nvidia":
        return "gpu:nvidia"
    case "intel", "qsv", "quicksync", "gpu:intel":
        return "gpu:intel"
    case "amd", "amf", "radeon", "gpu:amd":
        return "gpu:amd"
    case "qualcomm", "adreno", "qcom", "gpu:qualcomm":
        return "gpu:qualcomm"
    case "vaapi", "gpu:vaapi":
        return "gpu:vaapi"
    default:
        if s.hasPrefix("gpu:") {
            let suffix = String(s.dropFirst(4)).trimmingCharacters(in: .whitespacesAndNewlines)
            if !suffix.isEmpty, suffix.count <= 32,
               suffix.unicodeScalars.allSatisfy({
                   ($0.value >= 97 && $0.value <= 122) || ($0.value >= 48 && $0.value <= 57) || $0.value == 95 || $0.value == 45
               }) {
                return "gpu:\(suffix)"
            }
        }
        return ""
    }
}

public struct HostEncoderInfo: Codable, Equatable, Sendable {
    public var id: String
    public var vendor: String
    public var adapterName: String
    public var encoderName: String
    public var supportsHevc: Bool
    public var supportsH264: Bool

    public init(
        id: String = "",
        vendor: String = "",
        adapterName: String = "",
        encoderName: String = "",
        supportsHevc: Bool = true,
        supportsH264: Bool = true
    ) {
        self.id = id
        self.vendor = vendor
        self.adapterName = adapterName
        self.encoderName = encoderName
        self.supportsHevc = supportsHevc
        self.supportsH264 = supportsH264
    }

    private enum CodingKeys: String, CodingKey {
        case id, vendor, adapterName, encoderName, supportsHevc, supportsH264
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let rawVendor = ((try? c.decodeIfPresent(String.self, forKey: .vendor)) ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let rawId = (try? c.decodeIfPresent(String.self, forKey: .id)) ?? ""
        var normId = normalizeStreamEncoderPreference(rawId.isEmpty && !rawVendor.isEmpty ? "gpu:\(rawVendor)" : rawId)
        if normId.isEmpty && !rawVendor.isEmpty {
            normId = normalizeStreamEncoderPreference("gpu:\(rawVendor)")
        }
        self.id = normId
        self.vendor = rawVendor.isEmpty && normId.hasPrefix("gpu:") ? String(normId.dropFirst(4)) : rawVendor
        self.adapterName = ((try? c.decodeIfPresent(String.self, forKey: .adapterName)) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        self.encoderName = ((try? c.decodeIfPresent(String.self, forKey: .encoderName)) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        self.supportsHevc = (try? c.decodeIfPresent(Bool.self, forKey: .supportsHevc)) ?? true
        self.supportsH264 = (try? c.decodeIfPresent(Bool.self, forKey: .supportsH264)) ?? true
    }
}

public struct HostEncoderListMessage: Equatable, Sendable {
    public var preferredEncoder: String
    public var activeEncoder: String
    public var activeEncoderName: String
    public var activeCodec: String
    public var activeIsHardware: Bool
    public var cpuAvailable: Bool
    public var detected: Bool
    public var hardwareEncoders: [HostEncoderInfo]

    public init(
        preferredEncoder: String = "",
        activeEncoder: String = "",
        activeEncoderName: String = "",
        activeCodec: String = "",
        activeIsHardware: Bool = false,
        cpuAvailable: Bool = true,
        detected: Bool = false,
        hardwareEncoders: [HostEncoderInfo] = []
    ) {
        self.preferredEncoder = preferredEncoder
        self.activeEncoder = activeEncoder
        self.activeEncoderName = activeEncoderName
        self.activeCodec = activeCodec
        self.activeIsHardware = activeIsHardware
        self.cpuAvailable = cpuAvailable
        self.detected = detected
        self.hardwareEncoders = hardwareEncoders
    }
}

public extension StreamProtocol {
    static func encodeDisplayList(_ msg: DisplayListMessage) -> Data {
        let enc = JSONEncoder()
        enc.outputFormatting = [.sortedKeys]
        return (try? enc.encode(msg)) ?? Data("{\"activeDisplayId\":\"\",\"displays\":[]}".utf8)
    }

    static func parseDisplayList(_ payload: Data) -> DisplayListMessage? {
        guard !payload.isEmpty, payload.count <= 262_144 else { return nil }
        return try? JSONDecoder().decode(DisplayListMessage.self, from: payload)
    }

    static func encodeSelectDisplay(_ msg: SelectDisplayMessage) -> Data {
        let enc = JSONEncoder()
        enc.outputFormatting = [.sortedKeys]
        return (try? enc.encode(msg)) ?? Data("{\"displayId\":\"\",\"height\":0,\"scalePercent\":0,\"width\":0}".utf8)
    }

    static func parseSelectDisplay(_ payload: Data) -> SelectDisplayMessage? {
        guard !payload.isEmpty, payload.count <= 8192 else { return nil }
        return try? JSONDecoder().decode(SelectDisplayMessage.self, from: payload)
    }

    static func encodeSetVideoEncoder(encoderPref: String) -> Data {
        let normEnc = normalizeStreamEncoderPreference(encoderPref)
        let obj: [String: String] = ["encoder": normEnc]
        if let encoded = try? JSONSerialization.data(withJSONObject: obj, options: [.sortedKeys]) {
            return encoded
        }
        return Data("{\"encoder\":\"\"}".utf8)
    }

    static func parseEncoderList(_ payload: Data) -> HostEncoderListMessage? {
        guard !payload.isEmpty, payload.count <= 131_072,
              let root = try? JSONSerialization.jsonObject(with: payload) as? [String: Any] else {
            return nil
        }
        let prefEnc = normalizeStreamEncoderPreference(root["preferredEncoder"] as? String)
        let actEnc = normalizeStreamEncoderPreference(root["activeEncoder"] as? String)
        let actName = ((root["activeEncoderName"] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let actCodec = ((root["activeCodec"] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let actHw = (root["activeIsHardware"] as? Bool) ?? false
        let cpuAvail = (root["cpuAvailable"] as? Bool) ?? true
        let detected = (root["hardwareEncoders"] != nil || root["cpuAvailable"] != nil)
        let rawHw = (root["hardwareEncoders"] as? [[String: Any]]) ?? []
        var seen = Set<String>()
        var hwList: [HostEncoderInfo] = []
        for entry in rawHw {
            let vendorRaw = ((entry["vendor"] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            let rawId = (entry["id"] as? String) ?? ""
            let id = normalizeStreamEncoderPreference(rawId.isEmpty && !vendorRaw.isEmpty ? "gpu:\(vendorRaw)" : rawId)
            guard id.hasPrefix("gpu:"), seen.insert(id).inserted else { continue }
            let effVendor = vendorRaw.isEmpty ? String(id.dropFirst(4)) : vendorRaw
            hwList.append(HostEncoderInfo(
                id: id,
                vendor: effVendor,
                adapterName: ((entry["adapterName"] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines),
                encoderName: ((entry["encoderName"] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines),
                supportsHevc: (entry["supportsHevc"] as? Bool) ?? true,
                supportsH264: (entry["supportsH264"] as? Bool) ?? true
            ))
        }
        return HostEncoderListMessage(
            preferredEncoder: prefEnc,
            activeEncoder: actEnc,
            activeEncoderName: actName,
            activeCodec: actCodec,
            activeIsHardware: actHw,
            cpuAvailable: cpuAvail,
            detected: detected,
            hardwareEncoders: hwList
        )
    }

    static func encodeImeState(_ state: HostImeState) -> Data {
        var out = Data()
        let labelData = Data(state.label.utf8.prefix(256))
        out.reserveCapacity(2 + labelData.count)
        out.append(state.mode.rawValue)
        var flags: UInt8 = 0
        if state.capsLock {
            flags |= HostImeFlags.capsLock
        }
        if state.conversionOpen {
            flags |= HostImeFlags.conversionOpen
        }
        out.append(flags)
        if !labelData.isEmpty {
            out.append(labelData)
        }
        return out
    }

    static func parseImeState(_ payload: Data) -> HostImeState? {
        guard !payload.isEmpty else { return nil }
        let mode = HostImeInputMode(rawValue: payload[0]) ?? .unknown
        let flags = payload.count >= 2 ? payload[1] : 0
        let label: String
        if payload.count > 2 {
            label = String(data: payload.subdata(in: 2..<min(payload.count, 258)), encoding: .utf8) ?? ""
        } else {
            label = ""
        }
        return HostImeState(
            mode: mode,
            capsLock: (flags & HostImeFlags.capsLock) != 0,
            conversionOpen: (flags & HostImeFlags.conversionOpen) != 0,
            label: label
        )
    }

    static func encodeImeToggle(_ targetMode: HostImeInputMode) -> Data {
        Data([targetMode.rawValue])
    }

    static func parseImeToggle(_ payload: Data) -> HostImeInputMode? {
        guard let b = payload.first else { return nil }
        return HostImeInputMode(rawValue: b) ?? .unknown
    }
}

public enum HostImeInputMode: UInt8, Equatable, Sendable {
    case unknown = 0
    case english = 1
    case chinese = 2
}

public enum HostImeFlags {
    public static let capsLock: UInt8 = 0x01
    public static let conversionOpen: UInt8 = 0x02
}

public struct HostImeState: Equatable, Sendable {
    public let mode: HostImeInputMode
    public let capsLock: Bool
    public let conversionOpen: Bool
    public let label: String

    public init(
        mode: HostImeInputMode = .unknown,
        capsLock: Bool = false,
        conversionOpen: Bool = false,
        label: String = ""
    ) {
        self.mode = mode
        self.capsLock = capsLock
        self.conversionOpen = conversionOpen
        self.label = label
    }

    public static let unknown = HostImeState()
}

public func classifyMacInputSourceImeMode(
    sourceID: String?,
    inputModeID: String?,
    isKeyboardLayout: Bool,
    languages: [String]
) -> HostImeInputMode {
    let sid = (sourceID ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    let mid = (inputModeID ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    let lowerId = (mid.isEmpty ? sid : mid).lowercased()
    let lowerSid = sid.lowercased()
    let lowerLangs = languages.map { $0.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }

    if lowerId.hasSuffix(".roman") || lowerId.hasSuffix(".ascii") || lowerId.contains("keylayout.abc") || lowerId.contains("keylayout.us") {
        return .english
    }
    if isKeyboardLayout || lowerSid.hasPrefix("com.apple.keylayout.") {
        if lowerLangs.contains(where: { $0 == "zh" || $0.hasPrefix("zh-") || $0.hasPrefix("zh_") }) {
            return .chinese
        }
        return .english
    }
    if lowerLangs.contains(where: { $0 == "zh" || $0.hasPrefix("zh-") || $0.hasPrefix("zh_") }) {
        return .chinese
    }
    let knownChineseHints = [
        "com.apple.inputmethod.scim",
        "com.apple.inputmethod.tcim",
        "com.sogou.inputmethod",
        "com.tencent.inputmethod",
        "im.rime.inputmethod",
        "com.baidu.inputmethod",
        "com.iflytek.inputmethod",
    ]
    if knownChineseHints.contains(where: { lowerId.contains($0) || lowerSid.contains($0) }) {
        return .chinese
    }
    if lowerLangs.contains(where: { $0 == "en" || $0.hasPrefix("en-") || $0.hasPrefix("en_") }) {
        return .english
    }
    return .unknown
}

public func resolveImeToggleTargetMode(
    requested: HostImeInputMode,
    current: HostImeInputMode
) -> HostImeInputMode {
    if requested == .english || requested == .chinese {
        return requested
    }
    return current == .chinese ? .english : .chinese
}

public struct MacInputSourceCandidate: Equatable, Sendable {
    public let sourceID: String
    public let mode: HostImeInputMode

    public init(sourceID: String, mode: HostImeInputMode) {
        self.sourceID = sourceID
        self.mode = mode
    }
}

public func selectPreferredMacInputSourceCandidate(
    desiredMode: HostImeInputMode,
    currentSourceID: String?,
    lastChineseSourceID: String?,
    lastEnglishSourceID: String?,
    candidates: [MacInputSourceCandidate]
) -> MacInputSourceCandidate? {
    guard desiredMode == .chinese || desiredMode == .english else { return nil }
    let matching = candidates.filter { $0.mode == desiredMode }
    guard !matching.isEmpty else { return nil }

    if desiredMode == .chinese {
        if let saved = lastChineseSourceID?.trimmingCharacters(in: .whitespacesAndNewlines),
           !saved.isEmpty,
           let hit = matching.first(where: { $0.sourceID == saved }) {
            return hit
        }
        return matching.first(where: { $0.sourceID != currentSourceID }) ?? matching.first
    }

    if let saved = lastEnglishSourceID?.trimmingCharacters(in: .whitespacesAndNewlines),
       !saved.isEmpty,
       let hit = matching.first(where: { $0.sourceID == saved }) {
        return hit
    }
    if let abc = matching.first(where: { $0.sourceID == "com.apple.keylayout.ABC" }) {
        return abc
    }
    if let us = matching.first(where: { $0.sourceID == "com.apple.keylayout.US" }) {
        return us
    }
    return matching.first(where: { $0.sourceID != currentSourceID }) ?? matching.first
}
