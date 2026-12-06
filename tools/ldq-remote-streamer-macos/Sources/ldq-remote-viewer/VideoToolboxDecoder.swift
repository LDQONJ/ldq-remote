import CoreMedia
import CoreVideo
import Foundation
import LdqStreamerCore
import VideoToolbox

private final class DecodeOutputBox {
    var pixelBuffer: CVPixelBuffer?
    var status: OSStatus = noErr
}

private let decodeOutputCallback: VTDecompressionOutputCallback = { _, sourceFrameRefCon, status, _, imageBuffer, _, _ in
    guard let sourceFrameRefCon else { return }
    let box = Unmanaged<DecodeOutputBox>.fromOpaque(sourceFrameRefCon).takeUnretainedValue()
    box.status = status
    if status == noErr, let imageBuffer {
        box.pixelBuffer = imageBuffer
    }
}

/// Hardware-accelerated H.264 / HEVC Annex-B VideoToolbox decoder emitting Metal-ready NV12 `CVPixelBuffer`s.
final class VideoToolboxDecoder {
    private let lock = NSLock()
    private var formatDescription: CMVideoFormatDescription?
    private var session: VTDecompressionSession?
    private var activeIsHevc: Bool = false

    private var h264Sps: Data?
    private var h264Pps: Data?
    private var hevcVps: Data?
    private var hevcSps: Data?
    private var hevcPps: Data?
    private var consecutiveFailures: Int = 0
    private var awaitingKeyframe: Bool = true

    var onDecodeFailure: ((Bool, OSStatus) -> Void)?

    deinit {
        reset()
    }

    func reset() {
        lock.lock()
        let oldSession = session
        session = nil
        formatDescription = nil
        h264Sps = nil
        h264Pps = nil
        hevcVps = nil
        hevcSps = nil
        hevcPps = nil
        consecutiveFailures = 0
        awaitingKeyframe = true
        lock.unlock()

        if let oldSession {
            VTDecompressionSessionWaitForAsynchronousFrames(oldSession)
            VTDecompressionSessionInvalidate(oldSession)
        }
    }

    func markAwaitingKeyframe() {
        lock.lock()
        awaitingKeyframe = true
        lock.unlock()
    }

    func prepareForStream(isHevc: Bool) {
        lock.lock()
        let codecChanged = (session != nil && activeIsHevc != isHevc)
        activeIsHevc = isHevc
        if codecChanged {
            awaitingKeyframe = true
        }
        lock.unlock()
        if codecChanged {
            reset()
            lock.lock()
            activeIsHevc = isHevc
            lock.unlock()
        }
    }

    /// Parses an Annex-B frame, updates VPS/SPS/PPS format descriptions as needed, and decodes any slice NALUs.
    func decodeFrame(_ frame: DirectStreamVideoFrame) -> CVPixelBuffer? {
        var obsoleteSessions: [VTDecompressionSession] = []
        defer {
            for oldSession in obsoleteSessions {
                invalidateSessionUnlocked(oldSession)
            }
        }

        lock.lock()
        let decoded = decodeFrameLocked(frame, obsoleteSessions: &obsoleteSessions)
        lock.unlock()
        return decoded
    }

    private func decodeFrameLocked(
        _ frame: DirectStreamVideoFrame,
        obsoleteSessions: inout [VTDecompressionSession]
    ) -> CVPixelBuffer? {
        if activeIsHevc != frame.isHevc {
            if let old = detachSessionLocked() {
                obsoleteSessions.append(old)
            }
            clearParameterSetsLocked()
            activeIsHevc = frame.isHevc
            awaitingKeyframe = true
        }

        let nalus = splitAnnexBNALUs(frame.annexBData)
        guard !nalus.isEmpty else { return nil }

        var paramChanged = false
        var hasKeyframeSlice = frame.isIdr
        var sliceNalus: [Data] = []
        sliceNalus.reserveCapacity(nalus.count)

        for nalu in nalus where !nalu.isEmpty {
            let header = nalu[nalu.startIndex]
            if frame.isHevc {
                let naluType = (header >> 1) & 0x3F
                switch naluType {
                case 32:
                    if hevcVps != nalu { hevcVps = nalu; paramChanged = true }
                case 33:
                    if hevcSps != nalu { hevcSps = nalu; paramChanged = true }
                case 34:
                    if hevcPps != nalu { hevcPps = nalu; paramChanged = true }
                case 35, 39, 40:
                    continue
                default:
                    if (16...21).contains(naluType) { hasKeyframeSlice = true }
                    sliceNalus.append(nalu)
                }
            } else {
                let naluType = header & 0x1F
                switch naluType {
                case 7:
                    if h264Sps != nalu { h264Sps = nalu; paramChanged = true }
                case 8:
                    if h264Pps != nalu { h264Pps = nalu; paramChanged = true }
                case 6, 9:
                    continue
                default:
                    if naluType == 5 { hasKeyframeSlice = true }
                    sliceNalus.append(nalu)
                }
            }
        }

        if paramChanged || formatDescription == nil || session == nil {
            if hasCompleteParameterSetsLocked(isHevc: frame.isHevc) {
                if !rebuildSessionLocked(isHevc: frame.isHevc, obsoleteSessions: &obsoleteSessions) {
                    handleFailureLocked(isHevc: frame.isHevc, status: kCMFormatDescriptionError_InvalidParameter)
                    return nil
                }
            }
        }

        guard let session, let formatDescription, !sliceNalus.isEmpty else {
            return nil
        }
        if awaitingKeyframe {
            guard hasKeyframeSlice else {
                return nil
            }
            awaitingKeyframe = false
        }

        var avccData = Data()
        let totalBytes = sliceNalus.reduce(0) { $0 + 4 + $1.count }
        avccData.reserveCapacity(totalBytes)
        for nalu in sliceNalus {
            var lenBE = UInt32(nalu.count).bigEndian
            withUnsafeBytes(of: &lenBE) { avccData.append(contentsOf: $0) }
            avccData.append(nalu)
        }

        var blockBuffer: CMBlockBuffer?
        let createBlockStatus: OSStatus = avccData.withUnsafeBytes { (rawBuf: UnsafeRawBufferPointer) -> OSStatus in
            guard let base = rawBuf.baseAddress else { return kCMBlockBufferStructureAllocationFailedErr }
            var blk: CMBlockBuffer?
            let st1 = CMBlockBufferCreateWithMemoryBlock(
                allocator: kCFAllocatorDefault,
                memoryBlock: nil,
                blockLength: avccData.count,
                blockAllocator: kCFAllocatorDefault,
                customBlockSource: nil,
                offsetToData: 0,
                dataLength: avccData.count,
                flags: 0,
                blockBufferOut: &blk
            )
            guard st1 == kCMBlockBufferNoErr, let created = blk else { return st1 }
            let st2 = CMBlockBufferReplaceDataBytes(
                with: base,
                blockBuffer: created,
                offsetIntoDestination: 0,
                dataLength: avccData.count
            )
            if st2 == kCMBlockBufferNoErr {
                blockBuffer = created
            }
            return st2
        }
        guard createBlockStatus == kCMBlockBufferNoErr, let blockBuffer else {
            return nil
        }

        var sampleBuffer: CMSampleBuffer?
        var timing = CMSampleTimingInfo(
            duration: CMTime.invalid,
            presentationTimeStamp: CMTime(value: Int64(frame.ptsUs), timescale: 1_000_000),
            decodeTimeStamp: CMTime.invalid
        )
        var sampleSize = avccData.count
        let sampleStatus = CMSampleBufferCreateReady(
            allocator: kCFAllocatorDefault,
            dataBuffer: blockBuffer,
            formatDescription: formatDescription,
            sampleCount: 1,
            sampleTimingEntryCount: 1,
            sampleTimingArray: &timing,
            sampleSizeEntryCount: 1,
            sampleSizeArray: &sampleSize,
            sampleBufferOut: &sampleBuffer
        )
        guard sampleStatus == noErr, let sampleBuffer else {
            return nil
        }

        let box = DecodeOutputBox()
        let refCon = Unmanaged.passUnretained(box).toOpaque()
        var infoFlags: VTDecodeInfoFlags = []
        let decodeStatus = VTDecompressionSessionDecodeFrame(
            session,
            sampleBuffer: sampleBuffer,
            flags: [],
            frameRefcon: refCon,
            infoFlagsOut: &infoFlags
        )

        if decodeStatus != noErr || box.status != noErr || box.pixelBuffer == nil {
            let err = decodeStatus != noErr ? decodeStatus : box.status
            handleFailureLocked(isHevc: frame.isHevc, status: err)
            return nil
        }

        consecutiveFailures = 0
        return box.pixelBuffer
    }

    // MARK: - Private

    private func clearParameterSetsLocked() {
        h264Sps = nil
        h264Pps = nil
        hevcVps = nil
        hevcSps = nil
        hevcPps = nil
    }

    private func hasCompleteParameterSetsLocked(isHevc: Bool) -> Bool {
        if isHevc {
            return hevcVps != nil && hevcSps != nil && hevcPps != nil
        }
        return h264Sps != nil && h264Pps != nil
    }

    private func detachSessionLocked() -> VTDecompressionSession? {
        let old = session
        session = nil
        formatDescription = nil
        return old
    }

    private func invalidateSessionUnlocked(_ old: VTDecompressionSession?) {
        guard let old else { return }
        VTDecompressionSessionWaitForAsynchronousFrames(old)
        VTDecompressionSessionInvalidate(old)
    }

    private func rebuildSessionLocked(
        isHevc: Bool,
        obsoleteSessions: inout [VTDecompressionSession]
    ) -> Bool {
        var newDesc: CMVideoFormatDescription?
        let descStatus: OSStatus
        if isHevc {
            guard let vps = hevcVps, let sps = hevcSps, let pps = hevcPps else { return false }
            descStatus = vps.withUnsafeBytes { vpsBuf in
                sps.withUnsafeBytes { spsBuf in
                    pps.withUnsafeBytes { ppsBuf in
                        guard let vBase = vpsBuf.baseAddress?.assumingMemoryBound(to: UInt8.self),
                              let sBase = spsBuf.baseAddress?.assumingMemoryBound(to: UInt8.self),
                              let pBase = ppsBuf.baseAddress?.assumingMemoryBound(to: UInt8.self)
                        else { return kCMFormatDescriptionError_InvalidParameter }
                        let ptrs: [UnsafePointer<UInt8>] = [vBase, sBase, pBase]
                        let sizes: [Int] = [vps.count, sps.count, pps.count]
                        return ptrs.withUnsafeBufferPointer { ptrArr in
                            sizes.withUnsafeBufferPointer { sizeArr in
                                CMVideoFormatDescriptionCreateFromHEVCParameterSets(
                                    allocator: kCFAllocatorDefault,
                                    parameterSetCount: 3,
                                    parameterSetPointers: ptrArr.baseAddress!,
                                    parameterSetSizes: sizeArr.baseAddress!,
                                    nalUnitHeaderLength: 4,
                                    extensions: nil,
                                    formatDescriptionOut: &newDesc
                                )
                            }
                        }
                    }
                }
            }
        } else {
            guard let sps = h264Sps, let pps = h264Pps else { return false }
            descStatus = sps.withUnsafeBytes { spsBuf in
                pps.withUnsafeBytes { ppsBuf in
                    guard let sBase = spsBuf.baseAddress?.assumingMemoryBound(to: UInt8.self),
                          let pBase = ppsBuf.baseAddress?.assumingMemoryBound(to: UInt8.self)
                    else { return kCMFormatDescriptionError_InvalidParameter }
                    let ptrs: [UnsafePointer<UInt8>] = [sBase, pBase]
                    let sizes: [Int] = [sps.count, pps.count]
                    return ptrs.withUnsafeBufferPointer { ptrArr in
                        sizes.withUnsafeBufferPointer { sizeArr in
                            CMVideoFormatDescriptionCreateFromH264ParameterSets(
                                allocator: kCFAllocatorDefault,
                                parameterSetCount: 2,
                                parameterSetPointers: ptrArr.baseAddress!,
                                parameterSetSizes: sizeArr.baseAddress!,
                                nalUnitHeaderLength: 4,
                                formatDescriptionOut: &newDesc
                            )
                        }
                    }
                }
            }
        }

        guard descStatus == noErr, let validDesc = newDesc else {
            return false
        }

        if let currentDesc = formatDescription, CMFormatDescriptionEqual(currentDesc, otherFormatDescription: validDesc), session != nil {
            return true
        }

        if let old = detachSessionLocked() {
            obsoleteSessions.append(old)
        }

        let decoderSpec: [CFString: Any] = [
            kVTVideoDecoderSpecification_EnableHardwareAcceleratedVideoDecoder: true,
        ]
        let destAttrs: [CFString: Any] = [
            kCVPixelBufferPixelFormatTypeKey: Int(kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange),
            kCVPixelBufferMetalCompatibilityKey: true,
            kCVPixelBufferIOSurfacePropertiesKey: [:] as NSDictionary,
        ]

        var callbackRecord = VTDecompressionOutputCallbackRecord(
            decompressionOutputCallback: decodeOutputCallback,
            decompressionOutputRefCon: nil
        )
        var createdSession: VTDecompressionSession?
        let sessStatus = VTDecompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            formatDescription: validDesc,
            decoderSpecification: decoderSpec as CFDictionary,
            imageBufferAttributes: destAttrs as CFDictionary,
            outputCallback: &callbackRecord,
            decompressionSessionOut: &createdSession
        )
        guard sessStatus == noErr, let createdSession else {
            return false
        }

        VTSessionSetProperty(createdSession, key: kVTDecompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        formatDescription = validDesc
        session = createdSession
        return true
    }

    private func handleFailureLocked(isHevc: Bool, status: OSStatus) {
        consecutiveFailures += 1
        awaitingKeyframe = true
        if consecutiveFailures >= 3 {
            consecutiveFailures = 0
            let cb = onDecodeFailure
            DispatchQueue.global(qos: .userInteractive).async {
                cb?(isHevc, status)
            }
        }
    }

    /// Extracts individual Annex-B NAL units supporting both 3-byte (`00 00 01`) and 4-byte (`00 00 00 01`) start codes.
    private func splitAnnexBNALUs(_ data: Data) -> [Data] {
        guard data.count >= 4 else { return [] }
        return data.withUnsafeBytes { rawBuf -> [Data] in
            guard let bytes = rawBuf.bindMemory(to: UInt8.self).baseAddress else { return [] }
            let count = rawBuf.count
            var result: [Data] = []

            func findStartCode(from start: Int) -> (pos: Int, len: Int)? {
                var i = start
                while i + 2 < count {
                    if bytes[i] == 0x00 && bytes[i + 1] == 0x00 {
                        if bytes[i + 2] == 0x01 {
                            return (i, 3)
                        }
                        if i + 3 < count && bytes[i + 2] == 0x00 && bytes[i + 3] == 0x01 {
                            return (i, 4)
                        }
                    }
                    i += 1
                }
                return nil
            }

            guard var cur = findStartCode(from: 0) else {
                return []
            }
            while true {
                let naluStart = cur.pos + cur.len
                let next = findStartCode(from: naluStart)
                var naluEnd = next?.pos ?? count
                while naluEnd > naluStart && bytes[naluEnd - 1] == 0x00 {
                    naluEnd -= 1
                }
                if naluEnd > naluStart {
                    result.append(Data(bytes: bytes + naluStart, count: naluEnd - naluStart))
                }
                guard let next else { break }
                cur = next
            }
            return result
        }
    }
}
