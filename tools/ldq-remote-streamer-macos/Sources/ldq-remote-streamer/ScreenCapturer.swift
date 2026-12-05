import CoreGraphics
import CoreMedia
import CoreVideo
import Foundation
import LdqStreamerCore
import ScreenCaptureKit

struct DisplayGeometryInfo: Sendable {
    let displayID: CGDirectDisplayID
    let boundsPts: CGRect
    let pixelWidth: Int
    let pixelHeight: Int
    let streamWidth: Int
    let streamHeight: Int
}

protocol VideoCaptureSource: AnyObject {
    var geometry: DisplayGeometryInfo { get }
    func start() throws
    func stop()
    func hasEmittedAnyFrame() -> Bool
    func replayCachedFrameIfAvailable() -> Bool
}

final class ScreenCapturer: NSObject, SCStreamOutput, SCStreamDelegate, VideoCaptureSource {
    private let videoQueue = DispatchQueue(label: "com.ldq.streamer.video", qos: .userInteractive)
    private let audioQueue = DispatchQueue(label: "com.ldq.streamer.audio", qos: .userInteractive)

    private var stream: SCStream?
    private let lock = NSLock()
    private var lastPixelBuffer: CVPixelBuffer?
    private var lastPTS: CMTime = .zero
    private var frameCount: Int64 = 0
    private var stopped = false

    let geometry: DisplayGeometryInfo
    private let onVideoFrame: (_ pixelBuffer: CVPixelBuffer, _ pts: CMTime) -> Void
    private let onAudioSample: ((_ sampleBuffer: CMSampleBuffer) -> Void)?

    static func queryDisplayGeometry(
        targetDisplayID: CGDirectDisplayID? = nil,
        requestedW: Int,
        requestedH: Int,
        exactStreamW: Int? = nil,
        exactStreamH: Int? = nil,
        expectedLogicalW: Int? = nil,
        expectedLogicalH: Int? = nil
    ) throws -> (SCDisplay, DisplayGeometryInfo) {
        let wantedID = targetDisplayID ?? 0
        let pollAttempts = wantedID != 0 ? 15 : 1
        var selectedDisplay: SCDisplay?
        var lastError: Error?

        for attempt in 0..<pollAttempts {
            let sem = DispatchSemaphore(value: 0)
            var result: Result<SCShareableContent, Error>?
            SCShareableContent.getExcludingDesktopWindows(false, onScreenWindowsOnly: true) { content, err in
                if let err {
                    result = .failure(err)
                } else if let content {
                    result = .success(content)
                } else {
                    result = .failure(NSError(domain: "LdqScreenCapturer", code: -1, userInfo: [NSLocalizedDescriptionKey: "empty SCShareableContent"]))
                }
                sem.signal()
            }
            if sem.wait(timeout: .now() + 5.0) == .timedOut {
                throw NSError(domain: "LdqScreenCapturer", code: -2, userInfo: [NSLocalizedDescriptionKey: "SCShareableContent timed out (check Screen Recording permission)"])
            }
            var candidate: SCDisplay?
            switch result! {
            case .failure(let err):
                throw err
            case .success(let content):
                if wantedID != 0 {
                    candidate = content.displays.first(where: { $0.displayID == wantedID })
                } else {
                    let mainID = CGMainDisplayID()
                    candidate = content.displays.first(where: { $0.displayID == mainID }) ?? content.displays.first
                }
            }
            var settled = candidate != nil
            if let exact = candidate, wantedID != 0 {
                let bounds = CGDisplayBounds(exact.displayID)
                let mirrored = CGDisplayIsInMirrorSet(exact.displayID) != 0
                let sizeOK: Bool
                if let elw = expectedLogicalW, let elh = expectedLogicalH, elw > 0, elh > 0 {
                    sizeOK = abs(Int(bounds.width.rounded()) - elw) <= 2
                        && abs(Int(bounds.height.rounded()) - elh) <= 2
                } else {
                    sizeOK = true
                }
                let frameSynced = abs(exact.frame.origin.x - bounds.origin.x) <= 2
                    && abs(exact.frame.origin.y - bounds.origin.y) <= 2
                    && abs(exact.frame.width - bounds.width) <= 2
                    && abs(exact.frame.height - bounds.height) <= 2
                settled = (!mirrored && sizeOK && frameSynced) || (attempt + 1 >= pollAttempts)
            }
            if settled, let exact = candidate {
                selectedDisplay = exact
                break
            }
            if attempt + 1 < pollAttempts {
                usleep(80_000)
            } else {
                lastError = NSError(
                    domain: "LdqScreenCapturer",
                    code: -3,
                    userInfo: [NSLocalizedDescriptionKey: wantedID != 0
                        ? "target display \(wantedID) not ready in ScreenCaptureKit"
                        : "no active display found (headless Mac without virtual/physical display?)"]
                )
            }
        }

        guard let scDisplay = selectedDisplay else {
            throw lastError ?? NSError(domain: "LdqScreenCapturer", code: -3, userInfo: [NSLocalizedDescriptionKey: "no active display found"])
        }

        let bounds = CGDisplayBounds(scDisplay.displayID)
        var pixW = scDisplay.width
        var pixH = scDisplay.height
        if let mode = CGDisplayCopyDisplayMode(scDisplay.displayID) {
            pixW = max(pixW, mode.pixelWidth)
            pixH = max(pixH, mode.pixelHeight)
        }
        let streamDims: (width: Int, height: Int)
        if let ew = exactStreamW, let eh = exactStreamH, ew > 0, eh > 0 {
            streamDims = (
                width: DisplayMath.evenClamped(ew, min: 320, max: 3840),
                height: DisplayMath.evenClamped(eh, min: 240, max: 3840)
            )
        } else {
            streamDims = DisplayMath.resolveStreamDimensions(
                displayPixelW: pixW,
                displayPixelH: pixH,
                requestedW: requestedW,
                requestedH: requestedH
            )
        }
        let geom = DisplayGeometryInfo(
            displayID: scDisplay.displayID,
            boundsPts: bounds,
            pixelWidth: pixW,
            pixelHeight: pixH,
            streamWidth: streamDims.width,
            streamHeight: streamDims.height
        )
        return (scDisplay, geom)
    }

    init(
        display: SCDisplay,
        geometry: DisplayGeometryInfo,
        fps: Int,
        captureAudio: Bool,
        onVideoFrame: @escaping (_ pixelBuffer: CVPixelBuffer, _ pts: CMTime) -> Void,
        onAudioSample: ((_ sampleBuffer: CMSampleBuffer) -> Void)?
    ) throws {
        self.geometry = geometry
        self.onVideoFrame = onVideoFrame
        self.onAudioSample = onAudioSample
        super.init()

        let filter = SCContentFilter(display: display, excludingWindows: [])
        let cfg = SCStreamConfiguration()
        cfg.width = geometry.streamWidth
        cfg.height = geometry.streamHeight
        cfg.minimumFrameInterval = CMTime(value: 1, timescale: Int32(max(15, min(fps, 120))))
        cfg.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
        cfg.queueDepth = 3
        cfg.showsCursor = false
        if #available(macOS 13.0, *) {
            cfg.capturesAudio = captureAudio
            if captureAudio {
                cfg.sampleRate = 48_000
                cfg.channelCount = 2
                cfg.excludesCurrentProcessAudio = true
            }
        }

        let scStream = SCStream(filter: filter, configuration: cfg, delegate: self)
        try scStream.addStreamOutput(self, type: .screen, sampleHandlerQueue: videoQueue)
        if #available(macOS 13.0, *), captureAudio {
            try scStream.addStreamOutput(self, type: .audio, sampleHandlerQueue: audioQueue)
        }
        self.stream = scStream
    }

    func start() throws {
        guard let stream else { return }
        let sem = DispatchSemaphore(value: 0)
        var startErr: Error?
        stream.startCapture { err in
            startErr = err
            sem.signal()
        }
        if sem.wait(timeout: .now() + 5.0) == .timedOut {
            throw NSError(domain: "LdqScreenCapturer", code: -4, userInfo: [NSLocalizedDescriptionKey: "SCStream startCapture timed out"])
        }
        if let startErr {
            throw startErr
        }
    }

    func hasEmittedAnyFrame() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return frameCount > 0
    }

    func replayCachedFrameIfAvailable() -> Bool {
        lock.lock()
        guard !stopped, let pb = lastPixelBuffer else {
            lock.unlock()
            return false
        }
        let bumpedPts = lastPTS == .zero ? CMTime(value: 1, timescale: 60) : CMTimeAdd(lastPTS, CMTime(value: 1, timescale: 1000))
        lastPTS = bumpedPts
        lock.unlock()
        onVideoFrame(pb, bumpedPts)
        return true
    }

    func stop() {
        lock.lock()
        if stopped {
            lock.unlock()
            return
        }
        stopped = true
        lastPixelBuffer = nil
        let sc = stream
        stream = nil
        lock.unlock()

        if let sc {
            let sem = DispatchSemaphore(value: 0)
            sc.stopCapture { _ in sem.signal() }
            _ = sem.wait(timeout: .now() + 1.5)
        }
    }

    func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        if #available(macOS 13.0, *), type == .audio {
            onAudioSample?(sampleBuffer)
            return
        }
        guard type == .screen else { return }
        guard CMSampleBufferIsValid(sampleBuffer) else { return }

        if let attachmentsArray = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[SCStreamFrameInfo: Any]],
           let first = attachmentsArray.first,
           let statusNum = first[.status] as? Int,
           let status = SCFrameStatus(rawValue: statusNum),
           status != .complete {
            return
        }

        guard let pb = CMSampleBufferGetImageBuffer(sampleBuffer) else { return }
        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)

        lock.lock()
        let isStopped = stopped
        if !isStopped {
            lastPixelBuffer = pb
            lastPTS = pts
            frameCount += 1
        }
        lock.unlock()

        if !isStopped {
            onVideoFrame(pb, pts)
        }
    }

    func stream(_ stream: SCStream, didStopWithError error: Error) {
        fputs("[capture] SCStream stopped with error: \(error.localizedDescription)\n", stderr)
        fflush(stderr)
    }
}
