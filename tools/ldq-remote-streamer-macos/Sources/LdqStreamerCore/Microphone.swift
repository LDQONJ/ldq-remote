import Foundation

public enum MicrophoneState: Equatable, Sendable {
    case off, permission, waiting, streaming, failed(String)

    public var enabled: Bool {
        switch self {
        case .permission, .waiting, .streaming: return true
        case .off, .failed: return false
        }
    }

    public var hint: String {
        switch self {
        case .off: return "本机麦克风传到远端，仅本次会话"
        case .permission: return "等待系统麦克风授权"
        case .waiting: return "正在确认远端设备，可关闭取消"
        case .streaming: return "传输中，远端应用请选择 CABLE Output"
        case .failed(let reason): return reason
        }
    }
}

// The capture queue owns this value. A delayed permission result or reply
// from an earlier request must not open the microphone.
public struct MicrophoneSession {
    public private(set) var state: MicrophoneState = .off
    public private(set) var request: UInt32 = 0
    private var deadline: Int64 = 0
    private var pcm = Data()

    public init() {}

    public mutating func begin() {
        request &+= 1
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
        return body
    }

    public func expired(now: Int64) -> Bool {
        (state == .waiting || state == .streaming) && now >= deadline
    }

    public mutating func acknowledge(_ packet: Data, now: Int64) {
        guard state == .waiting || state == .streaming, !expired(now: now),
              packet.count == 5, readUInt32BE(packet, offset: 0) == request else { return }
        switch packet.last {
        case 1:
            deadline = now + 3000
            state = .streaming
        case 2: state = .failed("远端需安装并启用 VB-CABLE")
        case 3: state = .failed("远端虚拟麦克风正被其他会话占用")
        case 5: state = .failed("请将远端默认播放设备改为实际扬声器")
        default: state = .failed("请检查远端虚拟音频设备")
        }
    }

    public mutating func append(_ bytes: Data, send: (Data) -> Void) {
        guard state == .streaming else { return }
        pcm.append(bytes)
        while pcm.count >= 640 {
            var frame = Data()
            writeUInt32BE(request, into: &frame)
            frame.append(pcm.prefix(640))
            pcm.removeFirst(640)
            send(frame)
        }
    }
}
