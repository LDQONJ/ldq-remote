import AVFoundation
import Foundation
import LdqStreamerCore

/// Owns microphone permission, capture and timeout for one viewer.
final class ViewerMicrophone: NSObject, AVCaptureAudioDataOutputSampleBufferDelegate {
    var onState: ((MicrophoneState) -> Void)?
    private let queue = DispatchQueue(label: "com.ldq.remote.viewer.microphone")
    private var session = MicrophoneSession()
    private var capture: AVCaptureSession?
    private var output: AVCaptureAudioDataOutput?
    private var send: ((MsgType, Data) -> Void)?

    func start(send: @escaping (MsgType, Data) -> Void) {
        queue.async { [weak self] in
            guard let self, !self.session.state.enabled else { return }
            self.send = send
            self.session.begin()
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
            self.session.acknowledge(packet, now: monotonicMs())
            guard previous != self.session.state else { return }
            guard self.session.state == .streaming else {
                self.finish(self.session.state)
                return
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
            AVNumberOfChannelsKey: 1,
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
        if let packet = session.end(state) { send?(.micControl, packet) }
        send = nil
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
              format.mSampleRate == 16000, format.mChannelsPerFrame == 1, format.mBitsPerChannel == 16 else {
            finish(.failed("麦克风采样格式不可用"))
            return
        }
        var bytes = Data(count: length)
        let result = bytes.withUnsafeMutableBytes { buf in
            CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: length, destination: buf.baseAddress!)
        }
        if result == noErr { session.append(bytes) { send(.micFrame, $0) } }
    }
}
