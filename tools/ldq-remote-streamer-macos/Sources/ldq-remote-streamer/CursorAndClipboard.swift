import AppKit
import CoreGraphics
import Foundation
import LdqStreamerCore

final class ClipboardSync {
    private let lock = NSLock()
    private var lastChangeCount: Int = NSPasteboard.general.changeCount
    private var lastSentText: String = ""
    private var suppressUntilNs: UInt64 = 0

    func applyRemoteClipboardText(_ text: String) {
        let clean = text.hasPrefix("\u{FEFF}") ? String(text.dropFirst()) : text
        guard !clean.isEmpty else { return }

        lock.lock()
        lastSentText = clean
        suppressUntilNs = DispatchTime.now().uptimeNanoseconds + 600_000_000
        lock.unlock()

        let applyBlock = { [weak self] in
            let pb = NSPasteboard.general
            pb.clearContents()
            pb.setString(clean, forType: .string)
            self?.lock.lock()
            self?.lastChangeCount = pb.changeCount
            self?.lock.unlock()
        }
        if Thread.isMainThread {
            applyBlock()
        } else {
            DispatchQueue.main.sync(execute: applyBlock)
        }
    }

    func pollLocalChange() -> Data? {
        let pb = NSPasteboard.general
        let curCount = pb.changeCount

        lock.lock()
        let prevCount = lastChangeCount
        let suppress = DispatchTime.now().uptimeNanoseconds < suppressUntilNs
        lock.unlock()

        if curCount == prevCount {
            return nil
        }

        let str = pb.string(forType: .string) ?? ""
        lock.lock()
        lastChangeCount = curCount
        if suppress || str.isEmpty || str == lastSentText {
            lock.unlock()
            return nil
        }
        lastSentText = str
        lock.unlock()

        let utf8 = boundedUTF8Data(str, maxBytes: ProtocolLimits.maxClipboardUtf8Bytes)
        return utf8.isEmpty ? nil : utf8
    }
}

final class CursorTracker {
    private var lastX: Int = -1
    private var lastY: Int = -1
    private var lastShapeHash: UInt32 = 0
    private var sentCacheHashes: Set<UInt32> = []
    private var shapeSeq: UInt8 = 0
    private var lastShapeCheckNs: UInt64 = 0

    func poll(geometry: DisplayGeometryInfo, enableCache: Bool) -> Data? {
        if !enableCache {
            sentCacheHashes.removeAll(keepingCapacity: false)
        }
        guard let loc = CGEvent(source: nil)?.location else {
            return nil
        }
        let mapped = DisplayMath.mapDisplayPointToStreamCoord(
            pointX: Double(loc.x),
            pointY: Double(loc.y),
            displayOriginX: Double(geometry.boundsPts.origin.x),
            displayOriginY: Double(geometry.boundsPts.origin.y),
            displayWidthPts: Double(geometry.boundsPts.size.width),
            displayHeightPts: Double(geometry.boundsPts.size.height),
            streamW: geometry.streamWidth,
            streamH: geometry.streamHeight
        )
        let posChanged = Int(mapped.x) != lastX || Int(mapped.y) != lastY

        let nowNs = DispatchTime.now().uptimeNanoseconds
        var shapeData: (w: UInt16, h: UInt16, hotX: UInt16, hotY: UInt16, hash: UInt32, rgba: Data)?
        if lastShapeHash == 0 || (nowNs >= lastShapeCheckNs && (nowNs - lastShapeCheckNs) >= 80_000_000) {
            lastShapeCheckNs = nowNs
            shapeData = captureCurrentCursorShape(geometry: geometry)
        }

        let shapeChanged = shapeData != nil && shapeData!.hash != lastShapeHash
        if !posChanged && !shapeChanged {
            return nil
        }

        lastX = Int(mapped.x)
        lastY = Int(mapped.y)

        if let s = shapeData, shapeChanged {
            lastShapeHash = s.hash
            shapeSeq &+= 1
            if enableCache && sentCacheHashes.contains(s.hash) {
                return StreamProtocol.encodeCursorState(
                    visible: mapped.inside,
                    positionChanged: posChanged,
                    x: mapped.x,
                    y: mapped.y,
                    shapeW: s.w,
                    shapeH: s.h,
                    hotX: s.hotX,
                    hotY: s.hotY,
                    hasShape: false,
                    shapeRef: true,
                    cacheStore: false,
                    shapeHash: s.hash,
                    shapeSeq: shapeSeq
                )
            }
            if enableCache {
                sentCacheHashes.insert(s.hash)
            }
            return StreamProtocol.encodeCursorState(
                visible: mapped.inside,
                positionChanged: posChanged,
                x: mapped.x,
                y: mapped.y,
                shapeW: s.w,
                shapeH: s.h,
                hotX: s.hotX,
                hotY: s.hotY,
                hasShape: true,
                shapeRef: false,
                cacheStore: enableCache,
                shapeHash: s.hash,
                shapeSeq: shapeSeq,
                rgba: s.rgba
            )
        }

        return StreamProtocol.encodeCursorState(
            visible: mapped.inside,
            positionChanged: posChanged,
            x: mapped.x,
            y: mapped.y
        )
    }

    func measureReferenceCursorMetrics(geometry: DisplayGeometryInfo) -> (refHeightPx: UInt16, scalePercent: UInt16) {
        let backingScale = max(1.0, min(4.0, Double(geometry.pixelWidth) / max(1.0, Double(geometry.boundsPts.size.width))))
        let scalePercent = UInt16(min(500, max(100, Int((backingScale * 100.0).rounded()))))
        var refPx: UInt16 = 0
        let work = {
            let img = NSCursor.arrow.image
            let size = img.size
            guard size.width > 0, size.height > 0 else { return }
            let metrics = DisplayMath.resolveCursorPixelMetrics(
                pointWidth: Double(size.width),
                pointHeight: Double(size.height),
                hotSpotX: Double(NSCursor.arrow.hotSpot.x),
                hotSpotY: Double(NSCursor.arrow.hotSpot.y),
                displayPixelW: geometry.pixelWidth,
                displayBoundsWidthPts: Double(geometry.boundsPts.size.width)
            )
            if let raw = Self.rasterizeCursorImage(img, width: metrics.width, height: metrics.height) {
                let bounds = measureCursorVisibleBounds(
                    rgba: Data(raw),
                    width: metrics.width,
                    height: metrics.height
                )
                refPx = UInt16(min(255, max(1, bounds.height)))
            }
        }
        if Thread.isMainThread {
            work()
        } else {
            DispatchQueue.main.sync(execute: work)
        }
        if refPx == 0 {
            refPx = UInt16(min(255, max(8, Int((18.5 * backingScale).rounded()))))
        }
        return (refPx, scalePercent)
    }

    private static func rasterizeCursorImage(_ img: NSImage, width w: Int, height h: Int) -> [UInt8]? {
        let size = img.size
        guard w > 0, h > 0, size.width > 0, size.height > 0 else { return nil }
        var rect = CGRect(origin: .zero, size: size)
        var cgImgOpt = img.cgImage(forProposedRect: &rect, context: nil, hints: nil)
        if let existing = cgImgOpt, existing.width < w || existing.height < h {
            var hiRect = CGRect(x: 0, y: 0, width: w, height: h)
            if let hiCG = img.cgImage(forProposedRect: &hiRect, context: nil, hints: nil) {
                cgImgOpt = hiCG
            }
        }
        guard let cgImg = cgImgOpt else {
            return nil
        }
        var raw = [UInt8](repeating: 0, count: w * h * 4)
        let cs = CGColorSpaceCreateDeviceRGB()
        let bitmapInfo = CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        guard let ctx = CGContext(
            data: &raw,
            width: w,
            height: h,
            bitsPerComponent: 8,
            bytesPerRow: w * 4,
            space: cs,
            bitmapInfo: bitmapInfo
        ) else {
            return nil
        }
        ctx.interpolationQuality = .high
        ctx.clear(CGRect(x: 0, y: 0, width: w, height: h))
        ctx.draw(cgImg, in: CGRect(x: 0, y: 0, width: w, height: h))

        // Un-premultiply RGBA for consistent rendering across Windows/Android clients.
        for idx in stride(from: 0, to: raw.count, by: 4) {
            let a = raw[idx + 3]
            if a > 0 && a < 255 {
                let scale = 255.0 / Double(a)
                raw[idx] = UInt8(min(255, Int((Double(raw[idx]) * scale).rounded())))
                raw[idx + 1] = UInt8(min(255, Int((Double(raw[idx + 1]) * scale).rounded())))
                raw[idx + 2] = UInt8(min(255, Int((Double(raw[idx + 2]) * scale).rounded())))
            }
        }
        return raw
    }

    private func captureCurrentCursorShape(geometry: DisplayGeometryInfo) -> (w: UInt16, h: UInt16, hotX: UInt16, hotY: UInt16, hash: UInt32, rgba: Data)? {
        var result: (w: UInt16, h: UInt16, hotX: UInt16, hotY: UInt16, hash: UInt32, rgba: Data)?
        let work = {
            let cur = NSCursor.currentSystem ?? NSCursor.current
            let img = cur.image
            let size = img.size
            let metrics = DisplayMath.resolveCursorPixelMetrics(
                pointWidth: Double(size.width),
                pointHeight: Double(size.height),
                hotSpotX: Double(cur.hotSpot.x),
                hotSpotY: Double(cur.hotSpot.y),
                displayPixelW: geometry.pixelWidth,
                displayBoundsWidthPts: Double(geometry.boundsPts.size.width)
            )
            let w = metrics.width
            let h = metrics.height
            guard let raw = Self.rasterizeCursorImage(img, width: w, height: h) else {
                return
            }

            let hotX = UInt16(metrics.hotX)
            let hotY = UInt16(metrics.hotY)

            // FNV-1a 32-bit hash including dimensions & hotspot.
            var hash: UInt32 = 2166136261
            let meta: [UInt8] = [
                UInt8((w >> 8) & 0xFF), UInt8(w & 0xFF),
                UInt8((h >> 8) & 0xFF), UInt8(h & 0xFF),
                UInt8((Int(hotX) >> 8) & 0xFF), UInt8(Int(hotX) & 0xFF),
                UInt8((Int(hotY) >> 8) & 0xFF), UInt8(Int(hotY) & 0xFF),
            ]
            for b in meta {
                hash ^= UInt32(b)
                hash = hash &* 16777619
            }
            for b in raw {
                hash ^= UInt32(b)
                hash = hash &* 16777619
            }
            if hash == 0 { hash = 1 }

            result = (UInt16(w), UInt16(h), hotX, hotY, hash, Data(raw))
        }
        if Thread.isMainThread {
            work()
        } else {
            DispatchQueue.main.sync(execute: work)
        }
        return result
    }
}
