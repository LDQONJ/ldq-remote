import AVFoundation
import Foundation
import LdqStreamerCore

/// Owns microphone permission, capture and timeout for one viewer.
final class ViewerMicrophone: NSObject, AVCaptureAudioDataOutputSampleBufferDelegate {
    var onState: ((MicrophoneState) -> Void)?
    private let queue = DispatchQueue(label: "com.ldq.remote.viewer.microphone")
    private var session = MicrophoneSession()
    private var isLinuxHost = false
    private var isMacHost = false
    private var opusEncoder: OpusMicEncoder?
    private var capture: AVCaptureSession?
    private var output: AVCaptureAudioDataOutput?
    private var send: ((MsgType, Data) -> Void)?
    private let levelLock = NSLock()
    private var rawLevel: Float = 0

    func currentLevel() -> Float {
        levelLock.lock()
        let v = rawLevel
        levelLock.unlock()
        return v
    }

    private func setRawLevel(_ v: Float) {
        levelLock.lock()
        rawLevel = v
        levelLock.unlock()
    }

    func start(codec: MicCodec = .pcm, isLinuxHost: Bool = false, isMacHost: Bool = false, send: @escaping (MsgType, Data) -> Void) {
        queue.async { [weak self] in
            guard let self, !self.session.state.enabled else { return }
            self.isLinuxHost = isLinuxHost
            self.isMacHost = isMacHost
            self.send = send
            self.session.begin(codec: codec)
            self.publish()
            let id = self.session.request
            AVCaptureDevice.requestAccess(for: .audio) { [weak self] allowed in
                guard let self else { return }
                self.queue.async {
                    guard self.session.request == id, self.session.state == .permission else { return }
                    guard allowed else {
                        self.finish(.failed("请在系统设置中允许麦克风访问"))
                        return
                    }
                    if let request = self.session.authorize(id, now: monotonicMs()) {
                        self.send?(.micControl, request)
                        self.publish()
                        self.watch(id)
                    }
                }
            }
        }
    }

    func stop() {
        queue.async { [weak self] in self?.finish(.off) }
    }

    func restartIfActive(codec: MicCodec, isLinuxHost: Bool = false, isMacHost: Bool = false, sendFactory: @escaping () -> ((MsgType, Data) -> Void)?) {
        queue.async { [weak self] in
            guard let self, self.session.state.enabled, self.session.codec != codec else { return }
            self.finish(.off)
            guard let send = sendFactory() else { return }
            self.isLinuxHost = isLinuxHost
            self.isMacHost = isMacHost
            self.send = send
            self.session.begin(codec: codec)
            self.publish()
            let id = self.session.request
            AVCaptureDevice.requestAccess(for: .audio) { [weak self] allowed in
                guard let self else { return }
                self.queue.async {
                    guard self.session.request == id, self.session.state == .permission else { return }
                    guard allowed else {
                        self.finish(.failed("请在系统设置中允许麦克风访问"))
                        return
                    }
                    if let request = self.session.authorize(id, now: monotonicMs()) {
                        self.send?(.micControl, request)
                        self.publish()
                        self.watch(id)
                    }
                }
            }
        }
    }

    private func watch(_ id: UInt32) {
        queue.asyncAfter(deadline: .now() + .milliseconds(250)) { [weak self] in
            guard let self, self.session.request == id, self.session.state.enabled else { return }
            if self.session.expired(now: monotonicMs()) {
                self.finish(.failed("远端未响应，请检查网络和两端版本"))
            } else {
                self.watch(id)
            }
        }
    }

    func receiveStatus(_ packet: Data) {
        queue.async { [weak self] in
            guard let self else { return }
            let previous = self.session.state
            self.session.acknowledge(packet, now: monotonicMs(), isLinuxHost: self.isLinuxHost, isMacHost: self.isMacHost)
            guard previous != self.session.state else { return }
            guard self.session.state == .streaming else {
                self.finish(self.session.state)
                return
            }
            if self.session.codec == .opus {
                guard let enc = OpusMicEncoder() else {
                    self.finish(.failed("麦克风 Opus 编码器初始化失败"))
                    return
                }
                self.opusEncoder = enc
            } else {
                self.opusEncoder = nil
            }
            guard self.startCapture() else {
                self.finish(.failed("请检查本机默认麦克风和录音权限"))
                return
            }
            self.publish()
        }
    }

    private func startCapture() -> Bool {
        guard let device = AVCaptureDevice.default(for: .audio),
              let input = try? AVCaptureDeviceInput(device: device) else { return false }
        let capture = AVCaptureSession()
        let output = AVCaptureAudioDataOutput()
        output.audioSettings = [
            AVFormatIDKey: kAudioFormatLinearPCM,
            AVSampleRateKey: 16000,
            AVLinearPCMBitDepthKey: 16,
            AVLinearPCMIsFloatKey: false,
            AVLinearPCMIsBigEndianKey: false,
            AVLinearPCMIsNonInterleaved: false,
        ]
        guard capture.canAddInput(input) else { return false }
        capture.addInput(input)
        guard capture.canAddOutput(output) else { return false }
        capture.addOutput(output)
        output.setSampleBufferDelegate(self, queue: queue)
        self.capture = capture
        self.output = output
        capture.startRunning()
        return capture.isRunning
    }

    private func publish() {
        let state = session.state
        DispatchQueue.main.async { [weak self] in self?.onState?(state) }
    }

    private func finish(_ state: MicrophoneState) {
        setRawLevel(0)
        if let packet = session.end(state) { send?(.micControl, packet) }
        send = nil
        opusEncoder = nil
        output?.setSampleBufferDelegate(nil, queue: nil)
        output = nil
        capture?.stopRunning()
        capture = nil
        publish()
    }

    func captureOutput(_ output: AVCaptureOutput, didOutput sampleBuffer: CMSampleBuffer,
                       from connection: AVCaptureConnection) {
        guard output === self.output, let send, let block = CMSampleBufferGetDataBuffer(sampleBuffer) else { return }
        let length = CMBlockBufferGetDataLength(block)
        guard length > 0, let desc = CMSampleBufferGetFormatDescription(sampleBuffer),
              let format = CMAudioFormatDescriptionGetStreamBasicDescription(desc)?.pointee,
              format.mSampleRate == 16000, format.mChannelsPerFrame >= 1, format.mBitsPerChannel == 16 else {
            finish(.failed("麦克风采样格式不可用"))
            return
        }
        var bytes = Data(count: length)
        let result = bytes.withUnsafeMutableBytes { buf in
            CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: length, destination: buf.baseAddress!)
        }
        guard result == noErr else { return }
        let channels = Int(format.mChannelsPerFrame)
        let mono: Data
        if channels == 1 {
            mono = bytes
        } else {
            // Arithmetic average avoids Core Audio's +3 dB (sqrt(2)) downmix boost on L==R virtual mics.
            let sampleCount = length / (2 * channels)
            var out = Data(count: sampleCount * 2)
            bytes.withUnsafeBytes { srcRaw in
                out.withUnsafeMutableBytes { dstRaw in
                    let src = srcRaw.bindMemory(to: Int16.self)
                    let dst = dstRaw.bindMemory(to: Int16.self)
                    for i in 0..<sampleCount {
                        var acc: Int32 = 0
                        let base = i * channels
                        for c in 0..<channels {
                            acc += Int32(Int16(littleEndian: src[base + c]))
                        }
                        dst[i] = Int16(acc / Int32(channels)).littleEndian
                    }
                }
            }
            mono = out
        }
        if session.codec == .opus {
            let enc = self.opusEncoder
            session.append(
                mono,
                onRawFrame: { [weak self] raw in self?.setRawLevel(computeMicLevelFromPcm16(raw)) },
                encode: { enc?.encode(pcm16le640: $0) }
            ) { send(.micFrame, $0) }
        } else {
            session.append(
                mono,
                onRawFrame: { [weak self] raw in self?.setRawLevel(computeMicLevelFromPcm16(raw)) }
            ) { send(.micFrame, $0) }
        }
    }
}
