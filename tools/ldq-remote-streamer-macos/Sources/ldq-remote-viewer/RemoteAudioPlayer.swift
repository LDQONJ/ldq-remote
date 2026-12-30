import AudioToolbox
import CoreAudio
import Foundation
import LdqStreamerCore

/// Low-latency AudioToolbox AAC-LC / PCM-S16 player with automatic jitter trimming, discontinuity flush,
/// and CoreAudio default output device hot-swap recovery.
final class RemoteAudioPlayer {
    private let queue = DispatchQueue(label: "com.ldq.remote.viewer.audio")
    private var enabled: Bool = true
    private var volumePercent: Int = 100
    private var currentInfo: DirectStreamAudioInfo?
    private var audioConverter: AudioConverterRef?
    private var audioQueue: AudioQueueRef?
    private var outputASBD = AudioStreamBasicDescription()
    private var pcmScratchBuffer: [UInt8] = Array(repeating: 0, count: 4096 * 4)

    private let maxBuffers = 8
    private let prebufferFrames = 2
    private var availableBuffers: [AudioQueueBufferRef] = []
    private var inflightCount: Int = 0
    private var currentBufferCapacity: UInt32 = 0
    private var queueStarted: Bool = false
    private var lastSeq: UInt32 = 0
    private var hasSeq: Bool = false
    private var defaultDeviceListenerBlock: AudioObjectPropertyListenerBlock?

    init() {
        installDefaultOutputDeviceListener()
    }

    deinit {
        removeDefaultOutputDeviceListener()
        stop()
    }

    func setEnabled(_ enabled: Bool) {
        queue.async { [weak self] in
            guard let self else { return }
            self.enabled = enabled
            if !enabled {
                self.teardownLocked()
            }
        }
    }

    func setVolume(_ percent: Int) {
        let clamped = clampAudioVolume(percent)
        queue.async { [weak self] in
            guard let self else { return }
            self.volumePercent = clamped
            if let aq = self.audioQueue {
                _ = AudioQueueSetParameter(aq, kAudioQueueParam_Volume, audioVolumePercentToGain(clamped))
            }
        }
    }

    func stop() {
        queue.sync {
            teardownLocked()
        }
    }

    func configure(_ info: DirectStreamAudioInfo) {
        queue.async { [weak self] in
            guard let self else { return }
            if self.currentInfo == info && self.audioQueue != nil {
                return
            }
            self.currentInfo = info
            self.teardownLocked()
            if self.enabled {
                self.setupLocked(info: info)
            }
        }
    }

    func enqueue(_ frame: DirectStreamAudioFrame) {
        queue.async { [weak self] in
            guard let self, self.enabled, let info = self.currentInfo else { return }
            if self.audioQueue == nil {
                self.setupLocked(info: info)
            }
            guard var aq = self.audioQueue else { return }

            let seqJump = self.hasSeq && (frame.seq != (self.lastSeq &+ 1))
            if frame.discontinuity || seqJump {
                AudioQueueFlush(aq)
            }
            self.hasSeq = true
            self.lastSeq = frame.seq

            // Prevent unbounded audio lag (> ~170 ms) if playback stalls momentarily.
            if self.availableBuffers.isEmpty || self.inflightCount >= self.maxBuffers {
                return
            }

            let pcmBytes: Data
            if info.codec == AudioCodec.pcmS16 {
                pcmBytes = frame.data
            } else if info.codec == AudioCodec.aac {
                guard let decoded = self.decodeAACFrameLocked(frame.data, info: info) else {
                    return
                }
                pcmBytes = decoded
            } else {
                return
            }
            guard !pcmBytes.isEmpty else { return }

            if pcmBytes.count > Int(self.currentBufferCapacity) {
                self.teardownLocked()
                self.setupLocked(info: info, minBytes: pcmBytes.count)
                guard let rebuilt = self.audioQueue else { return }
                aq = rebuilt
            }

            guard let buf = self.availableBuffers.popLast() else {
                return
            }
            let copyCount = min(pcmBytes.count, Int(buf.pointee.mAudioDataBytesCapacity))
            pcmBytes.withUnsafeBytes { raw in
                if let src = raw.baseAddress, copyCount > 0 {
                    memcpy(buf.pointee.mAudioData, src, copyCount)
                }
            }
            buf.pointee.mAudioDataByteSize = UInt32(copyCount)
            self.inflightCount += 1
            let status = AudioQueueEnqueueBuffer(aq, buf, 0, nil)
            if status != noErr {
                self.inflightCount = max(0, self.inflightCount - 1)
                self.availableBuffers.append(buf)
                self.teardownLocked()
                return
            }
            if !self.queueStarted && self.inflightCount >= min(self.prebufferFrames, self.maxBuffers) {
                if AudioQueueStart(aq, nil) == noErr {
                    self.queueStarted = true
                } else {
                    self.teardownLocked()
                }
            }
        }
    }

    // MARK: - Private Setup & Decode

    private func installDefaultOutputDeviceListener() {
        var addr = Self.defaultOutputDeviceAddress()
        let block: AudioObjectPropertyListenerBlock = { [weak self] _, _ in
            self?.handleRouteOrErrorRebuildLocked()
        }
        let st = AudioObjectAddPropertyListenerBlock(
            AudioObjectID(kAudioObjectSystemObject),
            &addr,
            queue,
            block
        )
        if st == noErr {
            defaultDeviceListenerBlock = block
        }
    }

    private func removeDefaultOutputDeviceListener() {
        guard let block = defaultDeviceListenerBlock else { return }
        defaultDeviceListenerBlock = nil
        var addr = Self.defaultOutputDeviceAddress()
        _ = AudioObjectRemovePropertyListenerBlock(
            AudioObjectID(kAudioObjectSystemObject),
            &addr,
            queue,
            block
        )
    }

    private static func defaultOutputDeviceAddress() -> AudioObjectPropertyAddress {
        AudioObjectPropertyAddress(
            mSelector: kAudioHardwarePropertyDefaultOutputDevice,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
    }

    private func handleRouteOrErrorRebuildLocked() {
        teardownLocked()
        if enabled, let info = currentInfo {
            setupLocked(info: info)
        }
    }

    private func teardownLocked() {
        if let aq = audioQueue {
            AudioQueueStop(aq, true)
            AudioQueueDispose(aq, true)
            audioQueue = nil
        }
        if let conv = audioConverter {
            AudioConverterDispose(conv)
            audioConverter = nil
        }
        availableBuffers.removeAll(keepingCapacity: false)
        inflightCount = 0
        currentBufferCapacity = 0
        queueStarted = false
        hasSeq = false
    }

    private func setupLocked(info: DirectStreamAudioInfo, minBytes: Int = 0) {
        let channels = UInt32(max(1, min(2, info.channels)))
        let sampleRate = Float64(info.sampleRate)
        let bits: UInt32 = 16
        let bytesPerFrame = channels * (bits / 8)

        outputASBD = AudioStreamBasicDescription(
            mSampleRate: sampleRate,
            mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kLinearPCMFormatFlagIsSignedInteger | kLinearPCMFormatFlagIsPacked,
            mBytesPerPacket: bytesPerFrame,
            mFramesPerPacket: 1,
            mBytesPerFrame: bytesPerFrame,
            mChannelsPerFrame: channels,
            mBitsPerChannel: bits,
            mReserved: 0
        )

        if info.codec == AudioCodec.aac {
            var inASBD = AudioStreamBasicDescription(
                mSampleRate: sampleRate,
                mFormatID: kAudioFormatMPEG4AAC,
                mFormatFlags: 0,
                mBytesPerPacket: 0,
                mFramesPerPacket: 1024,
                mBytesPerFrame: 0,
                mChannelsPerFrame: channels,
                mBitsPerChannel: 0,
                mReserved: 0
            )
            var conv: AudioConverterRef?
            let st = AudioConverterNew(&inASBD, &outputASBD, &conv)
            guard st == noErr, let conv else {
                return
            }
            let cookie = buildESDSMagicCookie(audioSpecificConfig: info.codecConfig.isEmpty ? Data([0x11, 0x90]) : info.codecConfig)
            if !cookie.isEmpty {
                cookie.withUnsafeBytes { ptr in
                    if let base = ptr.baseAddress {
                        _ = AudioConverterSetProperty(
                            conv,
                            kAudioConverterDecompressionMagicCookie,
                            UInt32(cookie.count),
                            base
                        )
                    }
                }
            }
            audioConverter = conv
        }

        let selfPtr = Unmanaged.passUnretained(self).toOpaque()
        var aq: AudioQueueRef?
        let aqStatus = AudioQueueNewOutput(
            &outputASBD,
            { userData, _, buffer in
                guard let userData else { return }
                let player = Unmanaged<RemoteAudioPlayer>.fromOpaque(userData).takeUnretainedValue()
                player.recycleBuffer(buffer)
            },
            selfPtr,
            nil,
            nil,
            0,
            &aq
        )
        guard aqStatus == noErr, let aq else {
            return
        }

        let bufferCapacity = UInt32(max(4096, Int(bytesPerFrame) * 2048, minBytes))
        currentBufferCapacity = bufferCapacity
        for _ in 0..<maxBuffers {
            var buf: AudioQueueBufferRef?
            if AudioQueueAllocateBuffer(aq, bufferCapacity, &buf) == noErr, let buf {
                availableBuffers.append(buf)
            }
        }
        audioQueue = aq
        _ = AudioQueueSetParameter(aq, kAudioQueueParam_Volume, audioVolumePercentToGain(volumePercent))
        queueStarted = false
    }

    private func recycleBuffer(_ buffer: AudioQueueBufferRef) {
        queue.async { [weak self] in
            guard let self, self.audioQueue != nil else { return }
            self.inflightCount = max(0, self.inflightCount - 1)
            if !self.availableBuffers.contains(where: { $0 == buffer }) {
                self.availableBuffers.append(buffer)
            }
        }
    }

    private final class AACInputFeed {
        let data: NSData
        var pktDesc: AudioStreamPacketDescription
        var consumed = false

        init(data: Data) {
            self.data = data as NSData
            self.pktDesc = AudioStreamPacketDescription(
                mStartOffset: 0,
                mVariableFramesInPacket: 0,
                mDataByteSize: UInt32(data.count)
            )
        }
    }

    private func decodeAACFrameLocked(_ packet: Data, info: DirectStreamAudioInfo) -> Data? {
        guard let conv = audioConverter, !packet.isEmpty else { return nil }
        let bytesPerFrame = max(2, Int(outputASBD.mBytesPerFrame))
        let neededBytes = 1024 * bytesPerFrame
        if pcmScratchBuffer.count < neededBytes {
            pcmScratchBuffer = Array(repeating: 0, count: neededBytes)
        }

        let feed = AACInputFeed(data: packet)
        let feedPtr = Unmanaged.passUnretained(feed).toOpaque()
        var ioPackets: UInt32 = 1024
        var status: OSStatus = noErr

        pcmScratchBuffer.withUnsafeMutableBytes { outRaw in
            guard let outBase = outRaw.baseAddress else {
                status = kAudio_ParamError
                return
            }
            var outList = AudioBufferList(
                mNumberBuffers: 1,
                mBuffers: AudioBuffer(
                    mNumberChannels: outputASBD.mChannelsPerFrame,
                    mDataByteSize: UInt32(neededBytes),
                    mData: outBase
                )
            )

            status = AudioConverterFillComplexBuffer(
                conv,
                { _, ioNumberDataPackets, ioData, outDataPacketDescription, inUserData in
                    guard let inUserData else { return kAudio_ParamError }
                    let ctx = Unmanaged<AACInputFeed>.fromOpaque(inUserData).takeUnretainedValue()
                    if ctx.consumed {
                        ioNumberDataPackets.pointee = 0
                        return -1
                    }
                    ctx.consumed = true
                    ioNumberDataPackets.pointee = 1
                    ioData.pointee.mNumberBuffers = 1
                    ioData.pointee.mBuffers.mNumberChannels = 0
                    ioData.pointee.mBuffers.mDataByteSize = UInt32(ctx.data.length)
                    ioData.pointee.mBuffers.mData = UnsafeMutableRawPointer(mutating: ctx.data.bytes)
                    if let outDataPacketDescription {
                        outDataPacketDescription.pointee = withUnsafeMutablePointer(to: &ctx.pktDesc) { $0 }
                    }
                    return noErr
                },
                feedPtr,
                &ioPackets,
                &outList,
                nil
            )
        }

        // -1 is our own sentinel on second pull after consuming the single AU packet.
        guard (status == noErr || status == -1), ioPackets > 0 else {
            return nil
        }
        let outByteCount = Int(ioPackets) * bytesPerFrame
        return Data(pcmScratchBuffer.prefix(outByteCount))
    }

    /// Wraps a raw MPEG-4 AudioSpecificConfig (e.g. `0x11 0x90`) into an ISO 14496-1 ESDS magic cookie
    /// expected by Apple's `AudioConverter` AAC-LC decoder.
    private func buildESDSMagicCookie(audioSpecificConfig asc: Data) -> Data {
        guard !asc.isEmpty, asc.count <= 64 else { return Data() }
        // Tag 0x05 (DecoderSpecificInfo) + length + asc
        var dsi = Data([0x05, UInt8(asc.count)])
        dsi.append(asc)

        // Tag 0x04 (DecoderConfigDescriptor): objType=0x40 (AAC), streamType=0x15 (Audio), bufSize(3), maxBitrate(4), avgBitrate(4)
        var decCfg = Data([0x04, UInt8(13 + dsi.count), 0x40, 0x15, 0x00, 0x06, 0x00])
        decCfg.append(contentsOf: [0x00, 0x03, 0xE8, 0x00]) // 256kbps max
        decCfg.append(contentsOf: [0x00, 0x01, 0xF4, 0x00]) // 128kbps avg
        decCfg.append(dsi)

        // Tag 0x06 (SLConfigDescriptor)
        let slCfg = Data([0x06, 0x01, 0x02])

        // Tag 0x03 (ES_Descriptor): ES_ID(2)=0, flags=0
        var esds = Data([0x03, UInt8(3 + decCfg.count + slCfg.count), 0x00, 0x00, 0x00])
        esds.append(decCfg)
        esds.append(slCfg)
        return esds
    }
}
