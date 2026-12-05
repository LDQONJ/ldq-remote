import AudioToolbox
import CoreMedia
import Foundation
import LdqStreamerCore

final class AudioStreamEncoder {
    static let targetSampleRate: UInt32 = 48_000
    static let targetChannels: UInt8 = 2
    static let targetBits: UInt8 = 16
    private static let aacFrameSamples = 1024
    private static let pcmBytesPerFrame = 4 // 16-bit stereo

    typealias AudioPacketCallback = (_ msgType: UInt8, _ payload: Data) -> Void
    private let sendCallback: AudioPacketCallback

    private let lock = NSLock()
    private var converter: AudioConverterRef?
    private var usingAAC = false
    private var audioSpecificConfig = Data([0x11, 0x90]) // 48kHz stereo AAC-LC fallback ASC
    private var startedInfoSent = false
    private var pcmAccumulator = Data()
    private var audioSeq: UInt32 = 0
    private var silentHangFrames = 0
    private var wasSilent = true
    private var pendingDiscontinuity = false
    private let startNs = DispatchTime.now().uptimeNanoseconds
    private var closed = false

    init(sendCallback: @escaping AudioPacketCallback) {
        self.sendCallback = sendCallback
        setupAACConverter()
    }

    deinit {
        close()
    }

    private func setupAACConverter() {
        var inDesc = AudioStreamBasicDescription(
            mSampleRate: Float64(Self.targetSampleRate),
            mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsSignedInteger | kAudioFormatFlagIsPacked,
            mBytesPerPacket: UInt32(Self.pcmBytesPerFrame),
            mFramesPerPacket: 1,
            mBytesPerFrame: UInt32(Self.pcmBytesPerFrame),
            mChannelsPerFrame: UInt32(Self.targetChannels),
            mBitsPerChannel: 16,
            mReserved: 0
        )

        var outDesc = AudioStreamBasicDescription(
            mSampleRate: Float64(Self.targetSampleRate),
            mFormatID: kAudioFormatMPEG4AAC,
            mFormatFlags: AudioFormatFlags(MPEG4ObjectID.AAC_LC.rawValue),
            mBytesPerPacket: 0,
            mFramesPerPacket: UInt32(Self.aacFrameSamples),
            mBytesPerFrame: 0,
            mChannelsPerFrame: UInt32(Self.targetChannels),
            mBitsPerChannel: 0,
            mReserved: 0
        )

        var conv: AudioConverterRef?
        let err = AudioConverterNew(&inDesc, &outDesc, &conv)
        guard err == noErr, let conv else {
            usingAAC = false
            return
        }

        var bitrate: UInt32 = 128_000
        _ = AudioConverterSetProperty(
            conv,
            kAudioConverterEncodeBitRate,
            UInt32(MemoryLayout<UInt32>.size),
            &bitrate
        )

        if let asc = extractAACSpecificConfig(from: conv) {
            audioSpecificConfig = asc
        }
        converter = conv
        usingAAC = true
    }

    private func extractAACSpecificConfig(from conv: AudioConverterRef) -> Data? {
        var size: UInt32 = 0
        var writable: DarwinBoolean = false
        guard AudioConverterGetPropertyInfo(conv, kAudioConverterCompressionMagicCookie, &size, &writable) == noErr,
              size > 0
        else {
            return nil
        }
        var cookie = Data(count: Int(size))
        let getErr = cookie.withUnsafeMutableBytes { raw in
            AudioConverterGetProperty(conv, kAudioConverterCompressionMagicCookie, &size, raw.baseAddress!)
        }
        guard getErr == noErr else { return nil }
        return parseAudioSpecificConfigFromESDS(cookie.prefix(Int(size)))
    }

    /// Parses AudioSpecificConfig (tag 0x05) inside an Apple CoreAudio esds magic cookie atom.
    private func parseAudioSpecificConfigFromESDS(_ data: Data) -> Data? {
        let bytes = [UInt8](data)
        // Quick scan for tag 0x05 followed by 0x80/length encoding inside esds descriptor tree.
        var i = 0
        while i + 3 < bytes.count {
            if bytes[i] == 0x05 {
                var j = i + 1
                var len = 0
                var lenBytes = 0
                while j < bytes.count && lenBytes < 4 {
                    let b = bytes[j]
                    j += 1
                    lenBytes += 1
                    len = (len << 7) | Int(b & 0x7F)
                    if (b & 0x80) == 0 {
                        break
                    }
                }
                if len >= 2 && len <= 16 && j + len <= bytes.count {
                    return Data(bytes[j..<(j + len)])
                }
            }
            i += 1
        }
        return nil
    }

    func sendAudioInfoIfNeeded() {
        lock.lock()
        if closed || startedInfoSent {
            lock.unlock()
            return
        }
        startedInfoSent = true
        let codec = usingAAC ? AudioCodec.aac : AudioCodec.pcmS16
        let cfg = usingAAC ? audioSpecificConfig : Data()
        lock.unlock()

        let info = StreamProtocol.encodeAudioInfo(
            codec: codec,
            sampleRate: Self.targetSampleRate,
            channels: Self.targetChannels,
            bitsPerSample: Self.targetBits,
            codecConfig: cfg
        )
        sendCallback(MsgType.audioInfo.rawValue, info)
    }

    func processSampleBuffer(_ sampleBuffer: CMSampleBuffer) {
        sendAudioInfoIfNeeded()

        guard let pcm16 = convertCMSampleBufferToPCM16Stereo(sampleBuffer), !pcm16.isEmpty else {
            return
        }

        let hasSignal = pcm16ContainsNonZeroSignal(pcm16)

        lock.lock()
        if closed {
            lock.unlock()
            return
        }
        if hasSignal {
            if wasSilent && silentHangFrames == 0 {
                pendingDiscontinuity = true
            }
            wasSilent = false
            silentHangFrames = 30 // ~640ms hangover
            pcmAccumulator.append(pcm16)
        } else if silentHangFrames > 0 {
            pcmAccumulator.append(pcm16)
        } else {
            wasSilent = true
            pcmAccumulator.removeAll(keepingCapacity: true)
            lock.unlock()
            return
        }

        let chunkBytes = Self.aacFrameSamples * Self.pcmBytesPerFrame
        var framesToEmit: [(ptsUs: UInt64, seq: UInt32, disc: Bool, data: Data)] = []

        while !closed && pcmAccumulator.count >= chunkBytes {
            let chunk = Data(pcmAccumulator.prefix(chunkBytes))
            pcmAccumulator.removeFirst(chunkBytes)

            let keepSending = !wasSilent || silentHangFrames > 0
            if keepSending {
                let encodedData: Data? = usingAAC ? encodeAACChunk(chunk) : chunk
                if let encodedData, !encodedData.isEmpty {
                    let nowNs = DispatchTime.now().uptimeNanoseconds
                    let ptsUs = (nowNs >= startNs) ? ((nowNs - startNs) / 1000) : 0
                    audioSeq &+= 1
                    let disc = pendingDiscontinuity
                    pendingDiscontinuity = false
                    framesToEmit.append((ptsUs, audioSeq, disc, encodedData))
                }
            }
            if silentHangFrames > 0 {
                silentHangFrames -= 1
                if silentHangFrames == 0 && !hasSignal {
                    wasSilent = true
                }
            }
        }
        lock.unlock()

        for frame in framesToEmit {
            let payload = StreamProtocol.encodeAudioFrame(
                ptsUs: frame.ptsUs,
                seq: frame.seq,
                discontinuity: frame.disc,
                data: frame.data
            )
            sendCallback(MsgType.audioFrame.rawValue, payload)
        }
    }

    private func pcm16ContainsNonZeroSignal(_ pcm: Data) -> Bool {
        pcm.withUnsafeBytes { raw in
            let samples = raw.bindMemory(to: Int16.self)
            for s in samples {
                if s > 2 || s < -2 {
                    return true
                }
            }
            return false
        }
    }

    private func convertCMSampleBufferToPCM16Stereo(_ sampleBuffer: CMSampleBuffer) -> Data? {
        guard let fmt = CMSampleBufferGetFormatDescription(sampleBuffer),
              let asbdPtr = CMAudioFormatDescriptionGetStreamBasicDescription(fmt)
        else {
            return nil
        }
        let asbd = asbdPtr.pointee
        let frameCount = CMSampleBufferGetNumSamples(sampleBuffer)
        guard frameCount > 0 else { return nil }

        let isFloat = (asbd.mFormatFlags & kAudioFormatFlagIsFloat) != 0
        let isNonInterleaved = (asbd.mFormatFlags & kAudioFormatFlagIsNonInterleaved) != 0
        let channels = max(1, Int(asbd.mChannelsPerFrame))

        var bufferListSizeNeeded = 0
        CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
            sampleBuffer,
            bufferListSizeNeededOut: &bufferListSizeNeeded,
            bufferListOut: nil,
            bufferListSize: 0,
            blockBufferAllocator: nil,
            blockBufferMemoryAllocator: nil,
            flags: 0,
            blockBufferOut: nil
        )
        guard bufferListSizeNeeded > 0 else { return nil }

        let ablRaw = UnsafeMutableRawPointer.allocate(
            byteCount: bufferListSizeNeeded,
            alignment: MemoryLayout<AudioBufferList>.alignment
        )
        defer { ablRaw.deallocate() }
        let abl = ablRaw.bindMemory(to: AudioBufferList.self, capacity: 1)
        var blockBuffer: CMBlockBuffer?
        let status = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
            sampleBuffer,
            bufferListSizeNeededOut: nil,
            bufferListOut: abl,
            bufferListSize: bufferListSizeNeeded,
            blockBufferAllocator: nil,
            blockBufferMemoryAllocator: nil,
            flags: kCMSampleBufferFlag_AudioBufferList_Assure16ByteAlignment,
            blockBufferOut: &blockBuffer
        )
        guard status == noErr else { return nil }

        let buffers = UnsafeMutableAudioBufferListPointer(abl)
        guard !buffers.isEmpty else { return nil }

        var out = [Int16](repeating: 0, count: frameCount * 2)
        if isFloat && asbd.mBitsPerChannel == 32 {
            if isNonInterleaved && buffers.count >= 2,
               let lBase = buffers[0].mData?.assumingMemoryBound(to: Float.self),
               let rBase = buffers[1].mData?.assumingMemoryBound(to: Float.self) {
                let countL = Int(buffers[0].mDataByteSize) / 4
                let countR = Int(buffers[1].mDataByteSize) / 4
                let n = min(frameCount, countL, countR)
                for i in 0..<n {
                    out[i * 2] = clampFloatToInt16(lBase[i])
                    out[i * 2 + 1] = clampFloatToInt16(rBase[i])
                }
            } else if let base = buffers[0].mData?.assumingMemoryBound(to: Float.self) {
                let totalFloats = Int(buffers[0].mDataByteSize) / 4
                let n = min(frameCount, totalFloats / channels)
                for i in 0..<n {
                    let l = base[i * channels]
                    let r = channels >= 2 ? base[i * channels + 1] : l
                    out[i * 2] = clampFloatToInt16(l)
                    out[i * 2 + 1] = clampFloatToInt16(r)
                }
            }
        } else if !isFloat && asbd.mBitsPerChannel == 16, !isNonInterleaved,
                  let base = buffers[0].mData?.assumingMemoryBound(to: Int16.self) {
            let totalSamples = Int(buffers[0].mDataByteSize) / 2
            let n = min(frameCount, totalSamples / channels)
            for i in 0..<n {
                out[i * 2] = base[i * channels]
                out[i * 2 + 1] = channels >= 2 ? base[i * channels + 1] : base[i * channels]
            }
        } else {
            return nil
        }

        return out.withUnsafeBytes { Data($0) }
    }

    @inline(__always)
    private func clampFloatToInt16(_ v: Float) -> Int16 {
        let scaled = v * 32767.0
        if scaled >= 32767.0 { return Int16.max }
        if scaled <= -32768.0 { return Int16.min }
        return Int16(scaled)
    }

    private func encodeAACChunk(_ pcmChunk: Data) -> Data? {
        guard let conv = converter else { return nil }
        var outMaxBytes = 2048
        var outPacketSize: UInt32 = 0
        var szSize = UInt32(MemoryLayout<UInt32>.size)
        if AudioConverterGetProperty(conv, kAudioConverterPropertyMaximumOutputPacketSize, &szSize, &outPacketSize) == noErr,
           outPacketSize > 0 {
            outMaxBytes = max(outMaxBytes, Int(outPacketSize))
        }

        var outData = Data(count: outMaxBytes)
        var ioOutputPackets: UInt32 = 1
        var outPktDesc = AudioStreamPacketDescription()

        let convErr: OSStatus = pcmChunk.withUnsafeBytes { inRaw in
            var inputCtx = AACInputContext(
                data: inRaw.baseAddress!,
                byteSize: UInt32(pcmChunk.count),
                consumed: false
            )
            return outData.withUnsafeMutableBytes { outRaw in
                var outABL = AudioBufferList(
                    mNumberBuffers: 1,
                    mBuffers: AudioBuffer(
                        mNumberChannels: UInt32(Self.targetChannels),
                        mDataByteSize: UInt32(outMaxBytes),
                        mData: outRaw.baseAddress!
                    )
                )
                return AudioConverterFillComplexBuffer(
                    conv,
                    aacInputDataProc,
                    &inputCtx,
                    &ioOutputPackets,
                    &outABL,
                    &outPktDesc
                )
            }
        }

        guard convErr == noErr, ioOutputPackets == 1, outPktDesc.mDataByteSize > 0 else {
            return nil
        }
        let start = Int(outPktDesc.mStartOffset)
        let len = Int(outPktDesc.mDataByteSize)
        guard start >= 0 && start + len <= outData.count else { return nil }
        return outData.subdata(in: start..<(start + len))
    }

    func close() {
        lock.lock()
        if closed {
            lock.unlock()
            return
        }
        closed = true
        let conv = converter
        converter = nil
        lock.unlock()

        if let conv {
            AudioConverterDispose(conv)
        }
    }
}

private struct AACInputContext {
    let data: UnsafeRawPointer
    let byteSize: UInt32
    var consumed: Bool
}

private let aacInputDataProc: AudioConverterComplexInputDataProc = { _, ioNumberDataPackets, ioData, outDataPacketDescription, inUserData in
    guard let inUserData else {
        ioNumberDataPackets.pointee = 0
        return -50
    }
    let ctx = inUserData.assumingMemoryBound(to: AACInputContext.self)
    if ctx.pointee.consumed {
        ioNumberDataPackets.pointee = 0
        return noErr
    }
    ctx.pointee.consumed = true
    ioData.pointee.mNumberBuffers = 1
    ioData.pointee.mBuffers.mNumberChannels = 2
    ioData.pointee.mBuffers.mDataByteSize = ctx.pointee.byteSize
    ioData.pointee.mBuffers.mData = UnsafeMutableRawPointer(mutating: ctx.pointee.data)
    ioNumberDataPackets.pointee = ctx.pointee.byteSize / 4
    outDataPacketDescription?.pointee = nil
    return noErr
}
