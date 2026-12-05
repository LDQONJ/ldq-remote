import AppKit
import CoreGraphics
import CoreMedia
import CoreVideo
import Foundation

/// Synthetic canvas capturer used when LoginWindow TCC gates block ScreenCaptureKit
/// before a user session starts, keeping the tunnel alive for remote auto-unlock/login.
final class FallbackStatusCapturer: VideoCaptureSource {
    let geometry: DisplayGeometryInfo
    private let onVideoFrame: (_ pixelBuffer: CVPixelBuffer, _ pts: CMTime) -> Void
    private let lock = NSLock()
    private var stopped = false
    private var frameCount: Int64 = 0
    private var lastPTS: CMTime = .zero
    private var cachedBuffer: CVPixelBuffer?
    private var timerThread: Thread?
    private let titleText: String
    private let subtitleText: String

    init(
        titleText: String = "macOS 正在等待登录",
        subtitleText: String = "当前处于开机未登录界面（系统安全限制登录前录屏）。\n若控制端已开启「自动解锁 Mac」并填写密码，将自动完成登录并切入桌面。",
        onVideoFrame: @escaping (_ pixelBuffer: CVPixelBuffer, _ pts: CMTime) -> Void
    ) {
        self.titleText = titleText
        self.subtitleText = subtitleText
        self.onVideoFrame = onVideoFrame
        let w = 1280
        let h = 720
        let bounds = CGDisplayBounds(CGMainDisplayID())
        let resolvedBounds = bounds.isEmpty ? CGRect(x: 0, y: 0, width: CGFloat(w), height: CGFloat(h)) : bounds
        self.geometry = DisplayGeometryInfo(
            displayID: CGMainDisplayID(),
            boundsPts: resolvedBounds,
            pixelWidth: w,
            pixelHeight: h,
            streamWidth: w,
            streamHeight: h
        )
    }

    deinit {
        stop()
    }

    func start() throws {
        guard let pb = makeStatusPixelBuffer(width: geometry.streamWidth, height: geometry.streamHeight) else {
            throw NSError(domain: "LdqFallbackCapturer", code: -1, userInfo: [NSLocalizedDescriptionKey: "failed to create fallback CVPixelBuffer"])
        }
        lock.lock()
        cachedBuffer = pb
        stopped = false
        lock.unlock()

        let t = Thread { [weak self] in
            guard let self else { return }
            while true {
                self.lock.lock()
                let done = self.stopped
                let buf = self.cachedBuffer
                let nextPTS: CMTime
                if !done {
                    let bumped = self.lastPTS == .zero ? CMTime(value: 1, timescale: 30) : CMTimeAdd(self.lastPTS, CMTime(value: 1, timescale: 4))
                    self.lastPTS = bumped
                    self.frameCount += 1
                    nextPTS = bumped
                } else {
                    nextPTS = .zero
                }
                self.lock.unlock()

                if done {
                    break
                }
                if let buf {
                    self.onVideoFrame(buf, nextPTS)
                }
                usleep(250_000) // 4 fps lightweight status canvas
            }
        }
        t.name = "ldq-fallback-status-capture"
        lock.lock()
        timerThread = t
        lock.unlock()
        t.start()
    }

    func stop() {
        lock.lock()
        if stopped {
            lock.unlock()
            return
        }
        stopped = true
        cachedBuffer = nil
        timerThread = nil
        lock.unlock()
    }

    func hasEmittedAnyFrame() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return frameCount > 0
    }

    func replayCachedFrameIfAvailable() -> Bool {
        lock.lock()
        guard !stopped, let pb = cachedBuffer else {
            lock.unlock()
            return false
        }
        let bumped = lastPTS == .zero ? CMTime(value: 1, timescale: 30) : CMTimeAdd(lastPTS, CMTime(value: 1, timescale: 1000))
        lastPTS = bumped
        lock.unlock()
        onVideoFrame(pb, bumped)
        return true
    }

    private func makeStatusPixelBuffer(width: Int, height: Int) -> CVPixelBuffer? {
        let attrs: [CFString: Any] = [
            kCVPixelBufferCGImageCompatibilityKey: kCFBooleanTrue!,
            kCVPixelBufferCGBitmapContextCompatibilityKey: kCFBooleanTrue!,
            kCVPixelBufferIOSurfacePropertiesKey: [:] as CFDictionary,
        ]
        var pb: CVPixelBuffer?
        let status = CVPixelBufferCreate(
            kCFAllocatorDefault,
            width,
            height,
            kCVPixelFormatType_32BGRA,
            attrs as CFDictionary,
            &pb
        )
        guard status == kCVReturnSuccess, let pixelBuffer = pb else {
            return nil
        }

        CVPixelBufferLockBaseAddress(pixelBuffer, [])
        defer { CVPixelBufferUnlockBaseAddress(pixelBuffer, []) }

        guard let baseAddr = CVPixelBufferGetBaseAddress(pixelBuffer) else {
            return nil
        }
        let bytesPerRow = CVPixelBufferGetBytesPerRow(pixelBuffer)
        let colorSpace = CGColorSpaceCreateDeviceRGB()
        guard let ctx = CGContext(
            data: baseAddr,
            width: width,
            height: height,
            bitsPerComponent: 8,
            bytesPerRow: bytesPerRow,
            space: colorSpace,
            bitmapInfo: CGBitmapInfo.byteOrder32Little.rawValue | CGImageAlphaInfo.premultipliedFirst.rawValue
        ) else {
            return nil
        }

        // Background gradient backdrop
        ctx.setFillColor(red: 0.08, green: 0.10, blue: 0.14, alpha: 1.0)
        ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))

        // Center card
        let cardW: CGFloat = 740
        let cardH: CGFloat = 230
        let cardRect = CGRect(
            x: (CGFloat(width) - cardW) / 2.0,
            y: (CGFloat(height) - cardH) / 2.0,
            width: cardW,
            height: cardH
        )
        let cardPath = CGPath(roundedRect: cardRect, cornerWidth: 16, cornerHeight: 16, transform: nil)
        ctx.addPath(cardPath)
        ctx.setFillColor(red: 0.13, green: 0.16, blue: 0.22, alpha: 1.0)
        ctx.fillPath()

        ctx.addPath(cardPath)
        ctx.setStrokeColor(red: 0.28, green: 0.35, blue: 0.46, alpha: 0.8)
        ctx.setLineWidth(1.5)
        ctx.strokePath()

        // Draw crisp AppKit strings via flipped graphics context
        NSGraphicsContext.saveGraphicsState()
        let nsCtx = NSGraphicsContext(cgContext: ctx, flipped: false)
        NSGraphicsContext.current = nsCtx

        let titlePara = NSMutableParagraphStyle()
        titlePara.alignment = .center
        let titleAttrs: [NSAttributedString.Key: Any] = [
            .font: NSFont.systemFont(ofSize: 28, weight: .semibold),
            .foregroundColor: NSColor.white,
            .paragraphStyle: titlePara,
        ]
        (titleText as NSString).draw(
            in: CGRect(x: cardRect.minX + 36, y: cardRect.maxY - 82, width: cardRect.width - 72, height: 42),
            withAttributes: titleAttrs
        )

        let subPara = NSMutableParagraphStyle()
        subPara.alignment = .center
        subPara.lineSpacing = 6
        let subAttrs: [NSAttributedString.Key: Any] = [
            .font: NSFont.systemFont(ofSize: 16, weight: .regular),
            .foregroundColor: NSColor(calibratedWhite: 0.80, alpha: 1.0),
            .paragraphStyle: subPara,
        ]
        (subtitleText as NSString).draw(
            in: CGRect(x: cardRect.minX + 36, y: cardRect.minY + 34, width: cardRect.width - 72, height: 96),
            withAttributes: subAttrs
        )
        NSGraphicsContext.restoreGraphicsState()

        return pixelBuffer
    }
}
