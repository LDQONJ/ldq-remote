import CLdqOpus
import Foundation

/// Computes normalized [0.0, 1.0] speech loudness from a 16-bit mono PCM16LE frame
/// using a -50 dBFS .. -6 dBFS logarithmic curve shared across all client platforms.
public func computeMicLevelFromPcm16(_ pcm16le: Data) -> Float {
    let sampleCount = pcm16le.count / 2
    guard sampleCount > 0 else { return 0 }
    var sumSq: Double = 0
    pcm16le.withUnsafeBytes { raw in
        guard let base = raw.baseAddress else { return }
        for i in 0..<sampleCount {
            let lo = UInt16(base.load(fromByteOffset: i * 2, as: UInt8.self))
            let hi = UInt16(base.load(fromByteOffset: i * 2 + 1, as: UInt8.self))
            let s = Int16(bitPattern: lo | (hi << 8))
            let norm = Double(s) / 32768.0
            sumSq += norm * norm
        }
    }
    let rms = sqrt(sumSq / Double(sampleCount))
    if rms <= 1e-6 { return 0 }
    let db = 20.0 * log10(rms)
    return Float(min(1.0, max(0.0, (db + 50.0) / 44.0)))
}

public enum MicrophoneState: Equatable, Sendable {
    case off, permission, waiting, streaming, failed(String)

    public var enabled: Bool {
        switch self {
        case .permission, .waiting, .streaming: return true
        case .off, .failed: return false
        }
    }

    public var hint: String {
        hint(isLinuxHost: false, isMacHost: false)
    }

    public func hint(isLinuxHost: Bool, isMacHost: Bool = false) -> String {
        switch self {
        case .off: return "本机麦克风传到远端，仅本次会话"
        case .permission: return "等待系统麦克风授权"
        case .waiting: return "正在确认远端设备，可关闭取消"
        case .streaming:
            return (isLinuxHost || isMacHost)
                ? "传输中，远端应用请选择 LDQ Remote Microphone"
                : "传输中，远端应用请选择 CABLE Output"
        case .failed(let reason): return reason
        }
    }
}

public final class OpusMicEncoder {
    private var encoder: OpaquePointer?

    public init?(bitrateBps: Int32 = MicCodec.opusBitrateBps) {
        var err: Int32 = 0
        guard let enc = opus_encoder_create(16_000, 1, OPUS_APPLICATION_VOIP, &err), err == OPUS_OK else {
            return nil
        }
        guard ldq_opus_encoder_configure_voip(enc, bitrateBps, 5) == OPUS_OK else {
            opus_encoder_destroy(enc)
            return nil
        }
        self.encoder = enc
    }

    deinit {
        if let encoder {
            opus_encoder_destroy(encoder)
            self.encoder = nil
        }
    }

    public func encode(pcm16le640: Data) -> Data? {
        guard let encoder, pcm16le640.count == 640 else { return nil }
        var samples = [Int16](repeating: 0, count: 320)
        pcm16le640.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return }
            for i in 0..<320 {
                let lo = UInt16(base.load(fromByteOffset: i * 2, as: UInt8.self))
                let hi = UInt16(base.load(fromByteOffset: i * 2 + 1, as: UInt8.self))
                samples[i] = Int16(bitPattern: lo | (hi << 8))
            }
        }
        var out = Data(count: MicCodec.opusMaxFrameBytes)
        let n: Int32 = out.withUnsafeMutableBytes { outRaw in
            guard let dst = outRaw.bindMemory(to: UInt8.self).baseAddress else { return -1 }
            return samples.withUnsafeBufferPointer { src in
                guard let srcPtr = src.baseAddress else { return -1 }
                return opus_encode(encoder, srcPtr, 320, dst, Int32(MicCodec.opusMaxFrameBytes))
            }
        }
        guard n > 0 else { return nil }
        return out.prefix(Int(n))
    }
}

public final class OpusMicDecoder {
    private var decoder: OpaquePointer?

    public init?() {
        var err: Int32 = 0
        guard let dec = opus_decoder_create(16_000, 1, &err), err == OPUS_OK else {
            return nil
        }
        self.decoder = dec
    }

    deinit {
        if let decoder {
            opus_decoder_destroy(decoder)
            self.decoder = nil
        }
    }

    public func decode(_ packet: Data) -> Data? {
        guard let decoder, !packet.isEmpty else { return nil }
        var samples = [Int16](repeating: 0, count: 320)
        let n: Int32 = packet.withUnsafeBytes { raw in
            guard let src = raw.bindMemory(to: UInt8.self).baseAddress else { return -1 }
            return samples.withUnsafeMutableBufferPointer { dst in
                guard let dstPtr = dst.baseAddress else { return -1 }
                return opus_decode(decoder, src, Int32(packet.count), dstPtr, 320, 0)
            }
        }
        guard n == 320 else { return nil }
        var out = Data(capacity: 640)
        for s in samples {
            let u = UInt16(bitPattern: s)
            out.append(UInt8(u & 0xFF))
            out.append(UInt8((u >> 8) & 0xFF))
        }
        return out
    }
}

// The capture queue owns this value. A delayed permission result or reply
// from an earlier request must not open the microphone.
public struct MicrophoneSession {
    public private(set) var state: MicrophoneState = .off
    public private(set) var request: UInt32 = 0
    public private(set) var codec: MicCodec = .pcm
    private var deadline: Int64 = 0
    private var pcm = Data()

    public init() {}

    public mutating func begin(codec: MicCodec = .pcm) {
        request &+= 1
        self.codec = codec
        state = .permission
        pcm.removeAll()
    }

    public mutating func authorize(_ id: UInt32, now: Int64) -> Data? {
        guard id == request, state == .permission else { return nil }
        state = .waiting
        deadline = now + 3000
        return control(true)
    }

    public mutating func end(_ reason: MicrophoneState = .off) -> Data? {
        let shouldSend = state == .waiting || state == .streaming
        state = reason
        pcm.removeAll()
        return shouldSend ? control(false) : nil
    }

    private func control(_ enabled: Bool) -> Data {
        var body = Data()
        writeUInt32BE(request, into: &body)
        body.append(enabled ? 1 : 0)
        if enabled && codec == .opus {
            body.append(codec.rawValue)
        }
        return body
    }

    public func expired(now: Int64) -> Bool {
        (state == .waiting || state == .streaming) && now >= deadline
    }

    public mutating func acknowledge(_ packet: Data, now: Int64, isLinuxHost: Bool = false, isMacHost: Bool = false) {
        guard state == .waiting || state == .streaming, !expired(now: now),
              packet.count == 5, readUInt32BE(packet, offset: 0) == request else { return }
        switch packet.last {
        case 1:
            deadline = now + 3000
            state = .streaming
        case 2:
            state = .failed(
                isLinuxHost
                    ? "远端音频服务不可用（需 PipeWire 或 PulseAudio）"
                    : isMacHost
                        ? "远端需安装虚拟麦克风驱动（可在远端设置中一键安装）"
                        : "远端需安装并启用 VB-CABLE"
            )
        case 3: state = .failed("远端虚拟麦克风正被其他会话占用")
        case 5: state = .failed("请将远端默认播放设备改为实际扬声器")
        default: state = .failed("请检查远端虚拟音频设备")
        }
    }

    public mutating func append(
        _ bytes: Data,
        onRawFrame: ((Data) -> Void)? = nil,
        encode: ((Data) -> Data?)? = nil,
        send: (Data) -> Void
    ) {
        guard state == .streaming else { return }
        pcm.append(bytes)
        while pcm.count >= 640 {
            let rawFrame = Data(pcm.prefix(640))
            pcm.removeFirst(640)
            onRawFrame?(rawFrame)
            let payload: Data
            if let encode {
                guard let encoded = encode(rawFrame), !encoded.isEmpty else { continue }
                payload = encoded
            } else {
                payload = rawFrame
            }
            var frame = Data(capacity: 4 + payload.count)
            writeUInt32BE(request, into: &frame)
            frame.append(payload)
            send(frame)
        }
    }
}
