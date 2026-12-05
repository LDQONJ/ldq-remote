import CoreMedia
import CoreVideo
import Foundation
import LdqStreamerCore
import VideoToolbox

final class VideoEncoder {
    private var session: VTCompressionSession?
    private let width: Int
    private let height: Int
    private let fps: Int
    let isHEVC: Bool
    private var currentBitrateBps: Int
    private let lock = NSLock()
    private var seqCounter: UInt32 = 0
    private var closed = false

    typealias FrameCallback = (_ isIDR: Bool, _ isHEVC: Bool, _ ptsUs: UInt64, _ seq: UInt32, _ annexB: Data) -> Void
    private let onEncodedFrame: FrameCallback
    private let seqAllocator: (() -> UInt32)?

    init(
        width: Int,
        height: Int,
        fps: Int,
        bitrateBps: Int,
        preferHEVC: Bool,
        seqAllocator: (() -> UInt32)? = nil,
        onEncodedFrame: @escaping FrameCallback
    ) throws {
        self.width = max(320, width & ~1)
        self.height = max(240, height & ~1)
        self.fps = max(15, min(fps, 120))
        self.currentBitrateBps = max(500_000, bitrateBps)
        self.isHEVC = preferHEVC
        self.seqAllocator = seqAllocator
        self.onEncodedFrame = onEncodedFrame

        try createSession()
    }

    deinit {
        close()
    }

    private func createSession() throws {
        let codecType: CMVideoCodecType = isHEVC ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264
        let encoderSpec: [CFString: Any] = [
            kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: kCFBooleanTrue!,
        ]

        var compSession: VTCompressionSession?
        let status = VTCompressionSessionCreate(
            allocator: nil,
            width: Int32(width),
            height: Int32(height),
            codecType: codecType,
            encoderSpecification: encoderSpec as CFDictionary,
            imageBufferAttributes: nil,
            compressedDataAllocator: nil,
            outputCallback: vtCompressionOutputCallback,
            refcon: Unmanaged.passUnretained(self).toOpaque(),
            compressionSessionOut: &compSession
        )
        guard status == noErr, let s = compSession else {
            throw NSError(
                domain: "LdqVideoEncoder",
                code: Int(status),
                userInfo: [NSLocalizedDescriptionKey: "VTCompressionSessionCreate failed (status=\(status), hevc=\(isHEVC))"]
            )
        }

        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_ExpectedFrameRate, value: NSNumber(value: fps))
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_MaxKeyFrameInterval, value: NSNumber(value: fps * 2))
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, value: NSNumber(value: 2.0))
        VTSessionSetProperty(
            s,
            key: kVTCompressionPropertyKey_ProfileLevel,
            value: isHEVC ? kVTProfileLevel_HEVC_Main_AutoLevel : kVTProfileLevel_H264_High_AutoLevel
        )
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_AverageBitRate, value: NSNumber(value: currentBitrateBps))
        let bytesPerSec = max(125_000, (currentBitrateBps / 8) * 3 / 2)
        VTSessionSetProperty(
            s,
            key: kVTCompressionPropertyKey_DataRateLimits,
            value: [NSNumber(value: bytesPerSec), NSNumber(value: 1)] as CFArray
        )

        VTCompressionSessionPrepareToEncodeFrames(s)
        self.session = s
    }

    func setBitrate(_ bitrateBps: Int) {
        let clamped = max(500_000, min(bitrateBps, 100_000_000))
        lock.lock()
        defer { lock.unlock() }
        guard !closed, let s = session, currentBitrateBps != clamped else { return }
        currentBitrateBps = clamped
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_AverageBitRate, value: NSNumber(value: clamped))
        let bytesPerSec = max(125_000, (clamped / 8) * 3 / 2)
        VTSessionSetProperty(
            s,
            key: kVTCompressionPropertyKey_DataRateLimits,
            value: [NSNumber(value: bytesPerSec), NSNumber(value: 1)] as CFArray
        )
    }

    func encode(pixelBuffer: CVPixelBuffer, pts: CMTime, forceKeyFrame: Bool) {
        lock.lock()
        let isClosed = closed
        let s = session
        lock.unlock()
        guard !isClosed, let s else { return }

        var frameProps: [CFString: Any]?
        if forceKeyFrame {
            frameProps = [kVTEncodeFrameOptionKey_ForceKeyFrame: kCFBooleanTrue!]
        }
        let duration = CMTime(value: 1, timescale: Int32(fps))
        VTCompressionSessionEncodeFrame(
            s,
            imageBuffer: pixelBuffer,
            presentationTimeStamp: pts,
            duration: duration,
            frameProperties: frameProps as CFDictionary?,
            sourceFrameRefcon: nil,
            infoFlagsOut: nil
        )
    }

    func close() {
        lock.lock()
        if closed {
            lock.unlock()
            return
        }
        closed = true
        let s = session
        session = nil
        lock.unlock()

        if let s {
            VTCompressionSessionCompleteFrames(s, untilPresentationTimeStamp: .invalid)
            VTCompressionSessionInvalidate(s)
        }
    }

    fileprivate func handleEncodedSampleBuffer(status: OSStatus, sampleBuffer: CMSampleBuffer?) {
        guard status == noErr, let sampleBuffer else { return }
        lock.lock()
        let isClosed = closed
        lock.unlock()
        if isClosed { return }

        let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[CFString: Any]]
        let notSync = (attachments?.first?[kCMSampleAttachmentKey_NotSync] as? Bool) ?? false
        let isIDR = !notSync

        var nalLengthFieldBytes = 4
        var parameterSets: [Data] = []
        if let fmtDesc = CMSampleBufferGetFormatDescription(sampleBuffer) {
            if isHEVC {
                var psCount = 0
                var nalLen: Int32 = 4
                let qErr = CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(
                    fmtDesc,
                    parameterSetIndex: 0,
                    parameterSetPointerOut: nil,
                    parameterSetSizeOut: nil,
                    parameterSetCountOut: &psCount,
                    nalUnitHeaderLengthOut: &nalLen
                )
                if qErr == noErr {
                    nalLengthFieldBytes = Int(nalLen)
                    for idx in 0..<psCount {
                        var ptr: UnsafePointer<UInt8>?
                        var size = 0
                        if CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(
                            fmtDesc,
                            parameterSetIndex: idx,
                            parameterSetPointerOut: &ptr,
                            parameterSetSizeOut: &size,
                            parameterSetCountOut: nil,
                            nalUnitHeaderLengthOut: nil
                        ) == noErr, let ptr, size > 0 {
                            parameterSets.append(Data(bytes: ptr, count: size))
                        }
                    }
                }
            } else {
                var psCount = 0
                var nalLen: Int32 = 4
                let qErr = CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
                    fmtDesc,
                    parameterSetIndex: 0,
                    parameterSetPointerOut: nil,
                    parameterSetSizeOut: nil,
                    parameterSetCountOut: &psCount,
                    nalUnitHeaderLengthOut: &nalLen
                )
                if qErr == noErr {
                    nalLengthFieldBytes = Int(nalLen)
                    for idx in 0..<psCount {
                        var ptr: UnsafePointer<UInt8>?
                        var size = 0
                        if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
                            fmtDesc,
                            parameterSetIndex: idx,
                            parameterSetPointerOut: &ptr,
                            parameterSetSizeOut: &size,
                            parameterSetCountOut: nil,
                            nalUnitHeaderLengthOut: nil
                        ) == noErr, let ptr, size > 0 {
                            parameterSets.append(Data(bytes: ptr, count: size))
                        }
                    }
                }
            }
        }

        guard let blockBuf = CMSampleBufferGetDataBuffer(sampleBuffer) else { return }
        let rawData = copyCMBlockBufferData(blockBuf)
        guard !rawData.isEmpty else { return }

        let annexB = AnnexBConverter.convertLengthPrefixedNALUs(
            rawData,
            nalLengthFieldBytes: nalLengthFieldBytes,
            parameterSets: parameterSets,
            isIDR: isIDR,
            isHEVC: isHEVC
        )
        guard !annexB.isEmpty else { return }

        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)
        let ptsSec = CMTimeGetSeconds(pts)
        let ptsUs: UInt64 = ptsSec.isFinite && ptsSec >= 0 ? UInt64(ptsSec * 1_000_000.0) : 0

        let seq: UInt32
        lock.lock()
        if let seqAllocator {
            seq = seqAllocator()
        } else {
            seqCounter &+= 1
            if seqCounter == 0 {
                seqCounter = 1
            }
            seq = seqCounter
        }
        lock.unlock()

        onEncodedFrame(isIDR, isHEVC, ptsUs, seq, annexB)
    }

    private func copyCMBlockBufferData(_ blockBuf: CMBlockBuffer) -> Data {
        let totalLen = CMBlockBufferGetDataLength(blockBuf)
        guard totalLen > 0 else { return Data() }
        if CMBlockBufferIsRangeContiguous(blockBuf, atOffset: 0, length: totalLen) {
            var ptr: UnsafeMutablePointer<CChar>?
            var lenAtOffset = 0
            if CMBlockBufferGetDataPointer(
                blockBuf,
                atOffset: 0,
                lengthAtOffsetOut: &lenAtOffset,
                totalLengthOut: nil,
                dataPointerOut: &ptr
            ) == kCMBlockBufferNoErr, let ptr, lenAtOffset >= totalLen {
                return Data(bytes: ptr, count: totalLen)
            }
        }
        var out = Data(count: totalLen)
        let copyErr = out.withUnsafeMutableBytes { raw in
            CMBlockBufferCopyDataBytes(blockBuf, atOffset: 0, dataLength: totalLen, destination: raw.baseAddress!)
        }
        return copyErr == kCMBlockBufferNoErr ? out : Data()
    }
}

private let vtCompressionOutputCallback: VTCompressionOutputCallback = { refcon, _, status, _, sampleBuffer in
    guard let refcon else { return }
    let encoder = Unmanaged<VideoEncoder>.fromOpaque(refcon).takeUnretainedValue()
    encoder.handleEncodedSampleBuffer(status: status, sampleBuffer: sampleBuffer)
}
