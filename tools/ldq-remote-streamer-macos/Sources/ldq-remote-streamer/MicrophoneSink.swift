import AudioToolbox
import CoreAudio
import Darwin
import Foundation
import LdqStreamerCore
import os

/// Wire status codes matching Windows and Linux hosts (MSG_MIC_STATUS = 0x24).
enum HostMicStatus: UInt8 {
    case ready = 1
    case noCable = 2
    case busy = 3
    case deviceError = 4
    case defaultSpeaker = 5
}

enum HostMicConstants {
    static let sampleRate: Double = 16_000.0
    static let frameSamples = 320
    static let frameBytes = frameSamples * MemoryLayout<Int16>.size // 640
    static let timeoutMs: Int64 = 3_000
    static let heartbeatIntervalMs: Int64 = 500

    static let ldqMicDeviceUID = "com.ldq.remote.audio.mic"
    static let ldqFeedDeviceUID = "com.ldq.remote.audio.feed"
    static let blackHole2chUID = "BlackHole2ch_UID"
}

private func hostMonotonicMs() -> Int64 {
    Int64(DispatchTime.now().uptimeNanoseconds / 1_000_000)
}

/// Bounded 16 kHz mono Int16 PCM jitter buffer with 40 ms prefill, 80 ms overrun cap,
/// and 4 ms fade-out/fade-in on underruns so AUHAL audio callbacks never click or buzz.
final class MicPcmRingBuffer {
    static let capacitySamples = HostMicConstants.frameSamples * 5   // 100 ms (1600)
    static let maxBurstSamples = HostMicConstants.frameSamples * 4   // 80 ms (1280)
    static let trimTargetSamples = HostMicConstants.frameSamples * 3 // 60 ms (960)
    static let prefillSamples = HostMicConstants.frameSamples * 2    // 40 ms (640)
    static let fadeSamples = 64                                      // 4 ms @ 16 kHz

    private var lock = os_unfair_lock_s()
    private var buf = [Int16](repeating: 0, count: MicPcmRingBuffer.capacitySamples)
    private var readPos = 0
    private var writePos = 0
    private var count = 0
    private var primed = false
    private var inUnderrun = true
    private var lastSample: Int16 = 0

    func reset() {
        os_unfair_lock_lock(&lock)
        readPos = 0
        writePos = 0
        count = 0
        primed = false
        inUnderrun = true
        lastSample = 0
        os_unfair_lock_unlock(&lock)
    }

    func push(pcm16le: UnsafePointer<Int16>, sampleCount rawCount: Int) {
        guard rawCount > 0 else { return }
        os_unfair_lock_lock(&lock)
        defer { os_unfair_lock_unlock(&lock) }

        var src = pcm16le
        var n = rawCount
        if n > Self.trimTargetSamples {
            src = src.advanced(by: n - Self.trimTargetSamples)
            n = Self.trimTargetSamples
        }
        if count + n > Self.maxBurstSamples {
            let targetKeep = max(0, Self.trimTargetSamples - n)
            if count > targetKeep {
                let drop = count - targetKeep
                readPos = (readPos + drop) % Self.capacitySamples
                count -= drop
            }
        }
        let first = min(n, Self.capacitySamples - writePos)
        buf.withUnsafeMutableBufferPointer { dst in
            dst.baseAddress!.advanced(by: writePos).update(from: src, count: first)
            if n > first {
                dst.baseAddress!.update(from: src.advanced(by: first), count: n - first)
            }
        }
        writePos = (writePos + n) % Self.capacitySamples
        count += n
        if !primed && count >= Self.prefillSamples {
            primed = true
        }
    }

    /// Pops `frames` mono samples converted to Float32, duplicating into `channels` interleaved output slots.
    func popFloat32Interleaved(into dst: UnsafeMutablePointer<Float32>, frames: Int, channels: Int) {
        guard frames > 0, channels > 0 else { return }
        os_unfair_lock_lock(&lock)
        defer { os_unfair_lock_unlock(&lock) }

        let totalFloats = frames * channels
        if !primed {
            dst.initialize(repeating: 0, count: totalFloats)
            return
        }

        let avail = min(count, frames)
        let invScale: Float32 = 1.0 / 32768.0

        if avail > 0 {
            let fadeCount = inUnderrun ? min(avail, Self.fadeSamples) : 0
            for i in 0..<avail {
                let raw = buf[readPos]
                readPos = (readPos + 1) % Self.capacitySamples
                var s = Float32(raw) * invScale
                if i < fadeCount {
                    s *= Float32(i + 1) / Float32(fadeCount)
                }
                let base = i * channels
                for c in 0..<channels {
                    dst[base + c] = s
                }
                if i == avail - 1 {
                    lastSample = raw
                }
            }
            count -= avail
            if inUnderrun {
                inUnderrun = false
            }
        }

        if avail < frames {
            let rem = frames - avail
            let fadeCount = (!inUnderrun && lastSample != 0) ? min(rem, Self.fadeSamples) : 0
            let startVal = Float32(lastSample) * invScale
            for i in 0..<rem {
                let s: Float32
                if i < fadeCount {
                    s = startVal * (1.0 - Float32(i + 1) / Float32(fadeCount))
                } else {
                    s = 0.0
                }
                let base = (avail + i) * channels
                for c in 0..<channels {
                    dst[base + c] = s
                }
            }
            lastSample = 0
            inUnderrun = true
            primed = false
        }
    }

    func queuedSamples() -> Int {
        os_unfair_lock_lock(&lock)
        let c = count
        os_unfair_lock_unlock(&lock)
        return c
    }
}

/// CoreAudio AUHAL output player bound to a specific virtual microphone feed device.
final class MacVirtualMicPlayer {
    private let ring: MicPcmRingBuffer
    private var audioUnit: AudioComponentInstance?
    private var renderChannels: Int = 1
    private var started = false
    private(set) var targetBackendName: String = "none"

    init(ring: MicPcmRingBuffer) {
        self.ring = ring
    }

    deinit {
        close()
    }

    var isHealthy: Bool {
        started && audioUnit != nil
    }

    func open() -> HostMicStatus {
        close()

        guard let target = Self.resolveTargetDevice() else {
            return .noCable
        }
        if target.isDefaultSpeakerConflict {
            return .defaultSpeaker
        }

        var desc = AudioComponentDescription(
            componentType: kAudioUnitType_Output,
            componentSubType: kAudioUnitSubType_HALOutput,
            componentManufacturer: kAudioUnitManufacturer_Apple,
            componentFlags: 0,
            componentFlagsMask: 0
        )
        guard let comp = AudioComponentFindNext(nil, &desc) else {
            return .deviceError
        }
        var unitOpt: AudioComponentInstance?
        guard AudioComponentInstanceNew(comp, &unitOpt) == noErr, let unit = unitOpt else {
            return .deviceError
        }
        self.audioUnit = unit

        var enableOut: UInt32 = 1
        var disableIn: UInt32 = 0
        guard AudioUnitSetProperty(
            unit,
            kAudioOutputUnitProperty_EnableIO,
            kAudioUnitScope_Output,
            0,
            &enableOut,
            UInt32(MemoryLayout<UInt32>.size)
        ) == noErr else {
            close()
            return .deviceError
        }
        _ = AudioUnitSetProperty(
            unit,
            kAudioOutputUnitProperty_EnableIO,
            kAudioUnitScope_Input,
            1,
            &disableIn,
            UInt32(MemoryLayout<UInt32>.size)
        )

        var devID = target.deviceID
        guard AudioUnitSetProperty(
            unit,
            kAudioOutputUnitProperty_CurrentDevice,
            kAudioUnitScope_Global,
            0,
            &devID,
            UInt32(MemoryLayout<AudioDeviceID>.size)
        ) == noErr else {
            close()
            return .deviceError
        }

        // Match device channel count (1 for LDQRemoteAudio.driver, 2 for BlackHole 2ch)
        // while keeping client sample rate at 16 kHz Float32 so AUHAL's native resampler converts cleanly.
        let ch = max(1, min(2, target.outputChannels))
        self.renderChannels = ch

        var clientASBD = AudioStreamBasicDescription(
            mSampleRate: HostMicConstants.sampleRate,
            mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagsNativeEndian | kAudioFormatFlagIsPacked,
            mBytesPerPacket: UInt32(ch * MemoryLayout<Float32>.size),
            mFramesPerPacket: 1,
            mBytesPerFrame: UInt32(ch * MemoryLayout<Float32>.size),
            mChannelsPerFrame: UInt32(ch),
            mBitsPerChannel: 32,
            mReserved: 0
        )
        guard AudioUnitSetProperty(
            unit,
            kAudioUnitProperty_StreamFormat,
            kAudioUnitScope_Input,
            0,
            &clientASBD,
            UInt32(MemoryLayout<AudioStreamBasicDescription>.size)
        ) == noErr else {
            close()
            return .deviceError
        }

        var cbStruct = AURenderCallbackStruct(
            inputProc: Self.renderCallback,
            inputProcRefCon: Unmanaged.passUnretained(self).toOpaque()
        )
        guard AudioUnitSetProperty(
            unit,
            kAudioUnitProperty_SetRenderCallback,
            kAudioUnitScope_Input,
            0,
            &cbStruct,
            UInt32(MemoryLayout<AURenderCallbackStruct>.size)
        ) == noErr else {
            close()
            return .deviceError
        }

        guard AudioUnitInitialize(unit) == noErr else {
            close()
            return .deviceError
        }
        guard AudioOutputUnitStart(unit) == noErr else {
            close()
            return .deviceError
        }

        started = true
        targetBackendName = target.backendName
        fputs("[mic-mac] virtual microphone stream started: backend=\(target.backendName) devID=\(devID) ch=\(ch)\n", stdout)
        fflush(stdout)
        return .ready
    }

    func close() {
        if let unit = audioUnit {
            if started {
                AudioOutputUnitStop(unit)
                started = false
            }
            AudioUnitUninitialize(unit)
            AudioComponentInstanceDispose(unit)
            audioUnit = nil
        }
        targetBackendName = "none"
    }

    private static let renderCallback: AURenderCallback = {
        inRefCon, _, _, _, inNumberFrames, ioData in
        let player = Unmanaged<MacVirtualMicPlayer>.fromOpaque(inRefCon).takeUnretainedValue()
        guard let ioData else { return noErr }
        let abl = UnsafeMutableAudioBufferListPointer(ioData)
        guard !abl.isEmpty, let mData = abl[0].mData else { return noErr }
        let frames = Int(inNumberFrames)
        let channels = player.renderChannels
        let dst = mData.assumingMemoryBound(to: Float32.self)
        player.ring.popFloat32Interleaved(into: dst, frames: frames, channels: channels)
        abl[0].mDataByteSize = UInt32(frames * channels * MemoryLayout<Float32>.size)
        return noErr
    }

    // MARK: - CoreAudio Device Discovery

    struct ResolvedTarget {
        let deviceID: AudioDeviceID
        let outputChannels: Int
        let backendName: String
        let isDefaultSpeakerConflict: Bool
    }

    static func resolveTargetDevice() -> ResolvedTarget? {
        // 1. Prefer bundled LDQRemoteAudio.driver (hidden output feed + visible input mic).
        if let feedID = deviceID(forUID: HostMicConstants.ldqFeedDeviceUID),
           let micID = deviceID(forUID: HostMicConstants.ldqMicDeviceUID),
           channelCount(micID, scope: kAudioObjectPropertyScopeInput) > 0 {
            let outCh = channelCount(feedID, scope: kAudioObjectPropertyScopeOutput)
            if outCh > 0 {
                return ResolvedTarget(
                    deviceID: feedID,
                    outputChannels: outCh,
                    backendName: "ldq-hal",
                    isDefaultSpeakerConflict: false
                )
            }
        }

        // 2. Fallback: existing BlackHole 2ch installation.
        var bhID = deviceID(forUID: HostMicConstants.blackHole2chUID)
        if bhID == nil {
            for id in allAudioDeviceIDs() {
                if let name = deviceName(id),
                   name.localizedCaseInsensitiveContains("BlackHole 2ch"),
                   channelCount(id, scope: kAudioObjectPropertyScopeInput) > 0,
                   channelCount(id, scope: kAudioObjectPropertyScopeOutput) > 0 {
                    bhID = id
                    break
                }
            }
        }
        if let bh = bhID {
            let inCh = channelCount(bh, scope: kAudioObjectPropertyScopeInput)
            let outCh = channelCount(bh, scope: kAudioObjectPropertyScopeOutput)
            if inCh > 0 && outCh > 0 {
                let conflict = isDefaultOutputDevice(bh)
                return ResolvedTarget(
                    deviceID: bh,
                    outputChannels: outCh,
                    backendName: "blackhole-2ch",
                    isDefaultSpeakerConflict: conflict
                )
            }
        }

        return nil
    }

    static func deviceID(forUID uid: String) -> AudioDeviceID? {
        var dev = AudioDeviceID(kAudioObjectUnknown)
        var size = UInt32(MemoryLayout<AudioDeviceID>.size)
        var cfUID: CFString = uid as CFString
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioHardwarePropertyTranslateUIDToDevice,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        let status = withUnsafePointer(to: &cfUID) { ptr in
            AudioObjectGetPropertyData(
                AudioObjectID(kAudioObjectSystemObject),
                &addr,
                UInt32(MemoryLayout<CFString>.size),
                ptr,
                &size,
                &dev
            )
        }
        guard status == noErr, dev != 0, dev != AudioDeviceID(kAudioObjectUnknown) else {
            return nil
        }
        return dev
    }

    private static func allAudioDeviceIDs() -> [AudioDeviceID] {
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioHardwarePropertyDevices,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        var size: UInt32 = 0
        guard AudioObjectGetPropertyDataSize(AudioObjectID(kAudioObjectSystemObject), &addr, 0, nil, &size) == noErr,
              size > 0 else {
            return []
        }
        let count = Int(size) / MemoryLayout<AudioDeviceID>.size
        var ids = [AudioDeviceID](repeating: 0, count: count)
        guard AudioObjectGetPropertyData(AudioObjectID(kAudioObjectSystemObject), &addr, 0, nil, &size, &ids) == noErr else {
            return []
        }
        return ids
    }

    private static func deviceName(_ dev: AudioDeviceID) -> String? {
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioObjectPropertyName,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        var size = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
        var nameRef: Unmanaged<CFString>?
        guard AudioObjectGetPropertyData(dev, &addr, 0, nil, &size, &nameRef) == noErr,
              let retained = nameRef?.takeRetainedValue() else {
            return nil
        }
        return retained as String
    }

    private static func channelCount(_ dev: AudioDeviceID, scope: AudioObjectPropertyScope) -> Int {
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioDevicePropertyStreamConfiguration,
            mScope: scope,
            mElement: kAudioObjectPropertyElementMain
        )
        var size: UInt32 = 0
        guard AudioObjectGetPropertyDataSize(dev, &addr, 0, nil, &size) == noErr, size > 0 else {
            return 0
        }
        let raw = UnsafeMutableRawPointer.allocate(byteCount: Int(size), alignment: MemoryLayout<AudioBufferList>.alignment)
        defer { raw.deallocate() }
        guard AudioObjectGetPropertyData(dev, &addr, 0, nil, &size, raw) == noErr else {
            return 0
        }
        let abl = UnsafeMutableAudioBufferListPointer(raw.assumingMemoryBound(to: AudioBufferList.self))
        return abl.reduce(0) { $0 + Int($1.mNumberChannels) }
    }

    private static func isDefaultOutputDevice(_ dev: AudioDeviceID) -> Bool {
        let selectors: [AudioObjectPropertySelector] = [
            kAudioHardwarePropertyDefaultOutputDevice,
            kAudioHardwarePropertyDefaultSystemOutputDevice,
        ]
        for sel in selectors {
            var addr = AudioObjectPropertyAddress(
                mSelector: sel,
                mScope: kAudioObjectPropertyScopeGlobal,
                mElement: kAudioObjectPropertyElementMain
            )
            var cur: AudioDeviceID = 0
            var size = UInt32(MemoryLayout<AudioDeviceID>.size)
            if AudioObjectGetPropertyData(AudioObjectID(kAudioObjectSystemObject), &addr, 0, nil, &size, &cur) == noErr,
               cur == dev {
                return true
            }
        }
        return false
    }
}

/// Host-side microphone sink driven on the session receive thread.
final class HostMicrophoneSink {
    typealias StatusReply = (_ request: UInt32, _ status: UInt8) -> Void

    private let ring = MicPcmRingBuffer()
    private var player: MacVirtualMicPlayer?
    private var opusDecoder: OpusMicDecoder?
    private var leaseFD: Int32 = -1
    private var requestID: UInt32 = 0
    private var codec: MicCodec = .pcm
    private var deadlineMs: Int64 = 0
    private var lastReplyMs: Int64 = 0
    private let allowAudioSession: Bool

    init(allowAudioSession: Bool = true) {
        self.allowAudioSession = allowAudioSession
    }

    deinit {
        close()
    }

    var isActive: Bool {
        player != nil
    }

    var activeBackendName: String {
        player?.targetBackendName ?? "none"
    }

    func close() {
        player?.close()
        player = nil
        opusDecoder = nil
        ring.reset()
        releaseLease()
        codec = .pcm
    }

    func expire(nowMs: Int64 = hostMonotonicMs()) {
        if isActive && nowMs >= deadlineMs {
            close()
        }
    }

    func receive(type: UInt8, body: Data, nowMs: Int64 = hostMonotonicMs(), reply: StatusReply) {
        guard body.count >= 4 else { return }
        let req = readUInt32BE(body, offset: 0)
        expire(nowMs: nowMs)

        if type == MsgType.micControl.rawValue {
            guard (body.count == 5 || body.count == 6), body[body.startIndex + 4] <= 1 else { return }
            let enabled = body[body.startIndex + 4] == 1
            if !enabled {
                if req == requestID {
                    close()
                }
                return
            }

            let codecByte: UInt8 = (body.count == 6) ? body[body.startIndex + 5] : MicCodec.pcm.rawValue
            guard let requestedCodec = MicCodec(rawValue: codecByte) else {
                reply(req, HostMicStatus.deviceError.rawValue)
                return
            }

            if isActive && req == requestID { return }
            close()
            requestID = req
            codec = requestedCodec

            let result = openSink()
            if result != .ready {
                close()
            }
            let replyNow = hostMonotonicMs()
            lastReplyMs = replyNow
            deadlineMs = replyNow + HostMicConstants.timeoutMs
            reply(req, result.rawValue)
            return
        }

        guard type == MsgType.micFrame.rawValue, isActive, req == requestID else { return }

        guard let activePlayer = player, activePlayer.isHealthy else {
            close()
            reply(req, HostMicStatus.deviceError.rawValue)
            return
        }

        let payload = body.subdata(in: (body.startIndex + 4)..<body.endIndex)
        let pcmData: Data
        if codec == .opus {
            guard let dec = opusDecoder,
                  !payload.isEmpty,
                  payload.count <= MicCodec.opusMaxFrameBytes,
                  let decoded = dec.decode(payload),
                  decoded.count == HostMicConstants.frameBytes else {
                return
            }
            pcmData = decoded
        } else {
            guard payload.count == HostMicConstants.frameBytes else { return }
            pcmData = payload
        }

        // Convert little-endian bytes safely into aligned Int16 array and push into jitter buffer.
        var samples = [Int16](repeating: 0, count: HostMicConstants.frameSamples)
        pcmData.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return }
            for i in 0..<HostMicConstants.frameSamples {
                let lo = UInt16(base.load(fromByteOffset: i * 2, as: UInt8.self))
                let hi = UInt16(base.load(fromByteOffset: i * 2 + 1, as: UInt8.self))
                samples[i] = Int16(bitPattern: lo | (hi << 8))
            }
        }
        samples.withUnsafeBufferPointer { buf in
            if let base = buf.baseAddress {
                ring.push(pcm16le: base, sampleCount: HostMicConstants.frameSamples)
            }
        }

        deadlineMs = nowMs + HostMicConstants.timeoutMs
        if nowMs - lastReplyMs >= HostMicConstants.heartbeatIntervalMs {
            lastReplyMs = nowMs
            reply(req, HostMicStatus.ready.rawValue)
        }
    }

    private func openSink() -> HostMicStatus {
        guard allowAudioSession else {
            return .deviceError
        }
        guard acquireLease() else {
            return .busy
        }
        if codec == .opus {
            guard let dec = OpusMicDecoder() else {
                return .deviceError
            }
            opusDecoder = dec
        }
        ring.reset()
        let p = MacVirtualMicPlayer(ring: ring)
        let st = p.open()
        if st != .ready {
            p.close()
            return st
        }
        player = p
        return .ready
    }

    private func acquireLease() -> Bool {
        if leaseFD >= 0 { return true }
        let path = "/tmp/ldq-remote-mic-\(getuid()).lock"
        // O_EXLOCK | O_NONBLOCK atomically acquires a BSD flock without conflicting with Swift's `struct flock`.
        let fd = Darwin.open(path, O_CREAT | O_RDWR | O_CLOEXEC | O_EXLOCK | O_NONBLOCK, S_IRUSR | S_IWUSR)
        if fd < 0 { return false }
        leaseFD = fd
        return true
    }

    private func releaseLease() {
        if leaseFD >= 0 {
            Darwin.close(leaseFD)
            leaseFD = -1
        }
    }
}

/// Self-test invoked via `ldq-remote-streamer --mic-self-test`.
func runMicrophoneSinkSelfTest() -> Int32 {
    fputs("[mic-self-test] running macOS ring buffer + Opus + driver checks...\n", stdout)
    fflush(stdout)

    // 1. Ring buffer prefill, fade-in, fade-out, overrun cap
    do {
        let ring = MicPcmRingBuffer()
        let frame = [Int16](repeating: 16_384, count: HostMicConstants.frameSamples) // 0.5 float
        var out = [Float32](repeating: 1.0, count: HostMicConstants.frameSamples)

        frame.withUnsafeBufferPointer { ring.push(pcm16le: $0.baseAddress!, sampleCount: HostMicConstants.frameSamples) }
        out.withUnsafeMutableBufferPointer { ring.popFloat32Interleaved(into: $0.baseAddress!, frames: HostMicConstants.frameSamples, channels: 1) }
        if out.contains(where: { $0 != 0.0 }) {
            fputs("[mic-self-test] FAIL: expected silence before 2-frame prefill\n", stderr)
            return 1
        }

        frame.withUnsafeBufferPointer { ring.push(pcm16le: $0.baseAddress!, sampleCount: HostMicConstants.frameSamples) }
        out.withUnsafeMutableBufferPointer { ring.popFloat32Interleaved(into: $0.baseAddress!, frames: HostMicConstants.frameSamples, channels: 1) }
        if !(out[0] > 0.0 && out[0] < 0.05 && abs(out[MicPcmRingBuffer.fadeSamples] - 0.5) < 0.001) {
            fputs("[mic-self-test] FAIL: unexpected fade-in curve (\(out[0]) .. \(out[MicPcmRingBuffer.fadeSamples]))\n", stderr)
            return 1
        }

        // Drain 2nd frame then verify underrun fade-out
        out.withUnsafeMutableBufferPointer { ring.popFloat32Interleaved(into: $0.baseAddress!, frames: HostMicConstants.frameSamples, channels: 1) }
        out.withUnsafeMutableBufferPointer { ring.popFloat32Interleaved(into: $0.baseAddress!, frames: HostMicConstants.frameSamples, channels: 1) }
        if !(out[0] > 0.45 && out[MicPcmRingBuffer.fadeSamples - 1] == 0.0 && out[HostMicConstants.frameSamples - 1] == 0.0) {
            fputs("[mic-self-test] FAIL: unexpected fade-out curve (\(out[0]) .. \(out[MicPcmRingBuffer.fadeSamples - 1]))\n", stderr)
            return 1
        }

        ring.reset()
        for _ in 0..<10 {
            frame.withUnsafeBufferPointer { ring.push(pcm16le: $0.baseAddress!, sampleCount: HostMicConstants.frameSamples) }
        }
        if ring.queuedSamples() > MicPcmRingBuffer.maxBurstSamples {
            fputs("[mic-self-test] FAIL: overrun cap violated (\(ring.queuedSamples()))\n", stderr)
            return 1
        }
    }

    // 2. Live driver test if virtual mic driver is installed
    guard let resolved = MacVirtualMicPlayer.resolveTargetDevice() else {
        fputs("[mic-self-test] PASS (offline checks passed; no virtual audio driver installed on this Mac)\n", stdout)
        fflush(stdout)
        return 0
    }
    fputs("[mic-self-test] detected target backend=\(resolved.backendName) devID=\(resolved.deviceID) outCh=\(resolved.outputChannels)\n", stdout)
    fflush(stdout)

    let sink1 = HostMicrophoneSink(allowAudioSession: true)
    defer { sink1.close() }
    var replies: [(UInt32, UInt8)] = []

    // Unsupported codec -> DEVICE_ERROR
    sink1.receive(type: MsgType.micControl.rawValue, body: Data([0, 0, 0, 1, 1, 9])) { req, st in
        replies.append((req, st))
    }
    guard replies.count == 1 && replies[0].1 == HostMicStatus.deviceError.rawValue && !sink1.isActive else {
        fputs("[mic-self-test] FAIL: unsupported codec should fail with DEVICE_ERROR\n", stderr)
        return 2
    }
    replies.removeAll()

    // Open PCM
    sink1.receive(type: MsgType.micControl.rawValue, body: Data([0, 0, 0, 2, 1])) { req, st in
        replies.append((req, st))
    }
    guard replies.count == 1 && replies[0].1 == HostMicStatus.ready.rawValue && sink1.isActive else {
        fputs("[mic-self-test] FAIL: PCM open returned \(replies.first?.1 ?? 0)\n", stderr)
        return 3
    }

    // Second concurrent sink -> BUSY
    let sink2 = HostMicrophoneSink(allowAudioSession: true)
    var replies2: [(UInt32, UInt8)] = []
    sink2.receive(type: MsgType.micControl.rawValue, body: Data([0, 0, 0, 2, 1])) { req, st in
        replies2.append((req, st))
    }
    guard replies2.count == 1 && replies2[0].1 == HostMicStatus.busy.rawValue && !sink2.isActive else {
        fputs("[mic-self-test] FAIL: concurrent sink expected BUSY\n", stderr)
        return 4
    }

    // Feed 30 PCM frames (600 ms) of 440 Hz tone
    replies.removeAll()
    var simNow = hostMonotonicMs()
    var phase = 0.0
    for _ in 0..<30 {
        var pkt = Data(capacity: 4 + HostMicConstants.frameBytes)
        writeUInt32BE(2, into: &pkt)
        for _ in 0..<HostMicConstants.frameSamples {
            let s = Int16(sin(phase) * 16_000.0)
            phase += 2.0 * Double.pi * 440.0 / HostMicConstants.sampleRate
            let u = UInt16(bitPattern: s)
            pkt.append(UInt8(u & 0xFF))
            pkt.append(UInt8((u >> 8) & 0xFF))
        }
        simNow += 20
        sink1.receive(type: MsgType.micFrame.rawValue, body: pkt, nowMs: simNow) { req, st in
            replies.append((req, st))
        }
        usleep(20_000)
    }
    guard replies.contains(where: { $0.1 == HostMicStatus.ready.rawValue }) else {
        fputs("[mic-self-test] FAIL: missing 500 ms READY heartbeat\n", stderr)
        return 5
    }

    // Timeout expiry
    sink1.expire(nowMs: simNow + HostMicConstants.timeoutMs + 1)
    guard !sink1.isActive else {
        fputs("[mic-self-test] FAIL: sink did not expire on timeout\n", stderr)
        return 6
    }

    // Open Opus and push real encoded packets
    replies.removeAll()
    sink1.receive(type: MsgType.micControl.rawValue, body: Data([0, 0, 0, 3, 1, MicCodec.opus.rawValue])) { req, st in
        replies.append((req, st))
    }
    guard replies.count == 1 && replies[0].1 == HostMicStatus.ready.rawValue && sink1.isActive else {
        fputs("[mic-self-test] FAIL: Opus open failed\n", stderr)
        return 7
    }
    guard let enc = OpusMicEncoder() else {
        fputs("[mic-self-test] FAIL: OpusMicEncoder init failed\n", stderr)
        return 8
    }
    for _ in 0..<15 {
        var pcm = Data(capacity: HostMicConstants.frameBytes)
        for _ in 0..<HostMicConstants.frameSamples {
            let s = Int16(sin(phase) * 16_000.0)
            phase += 2.0 * Double.pi * 880.0 / HostMicConstants.sampleRate
            let u = UInt16(bitPattern: s)
            pcm.append(UInt8(u & 0xFF))
            pcm.append(UInt8((u >> 8) & 0xFF))
        }
        guard let encoded = enc.encode(pcm16le640: pcm) else {
            fputs("[mic-self-test] FAIL: opus encode failed\n", stderr)
            return 9
        }
        var pkt = Data(capacity: 4 + encoded.count)
        writeUInt32BE(3, into: &pkt)
        pkt.append(encoded)
        sink1.receive(type: MsgType.micFrame.rawValue, body: pkt) { _, _ in }
        usleep(20_000)
    }

    // Stop cleanly
    sink1.receive(type: MsgType.micControl.rawValue, body: Data([0, 0, 0, 3, 0])) { _, _ in }
    guard !sink1.isActive else {
        fputs("[mic-self-test] FAIL: stop did not close sink\n", stderr)
        return 10
    }

    fputs("[mic-self-test] PASS (live backend=\(resolved.backendName))\n", stdout)
    fflush(stdout)
    return 0
}
