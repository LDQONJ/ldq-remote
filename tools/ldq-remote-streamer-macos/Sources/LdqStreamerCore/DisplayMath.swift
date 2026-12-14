import Foundation

public enum DisplayMath {
    public static func evenClamped(_ v: Int, min minVal: Int, max maxVal: Int) -> Int {
        let clamped = Swift.max(minVal, Swift.min(v, maxVal))
        let even = clamped & ~1
        return Swift.max(minVal, even)
    }

    /// Computes even stream encoding dimensions that fit the requested client cap while preserving host display aspect ratio.
    public static func resolveStreamDimensions(
        displayPixelW: Int,
        displayPixelH: Int,
        requestedW: Int,
        requestedH: Int
    ) -> (width: Int, height: Int) {
        let srcW = Swift.max(320, displayPixelW)
        let srcH = Swift.max(240, displayPixelH)
        let aspect = Double(srcW) / Double(srcH)
        let srcPortrait = srcH > srcW
        let defaultMaxW = srcPortrait ? 2400 : 3840
        let defaultMaxH = srcPortrait ? 3840 : 2400
        let outMinW = srcPortrait ? 240 : 320
        let outMinH = srcPortrait ? 320 : 240

        let boundW: Int
        let boundH: Int
        if requestedW > 0 && requestedH > 0 {
            boundW = Swift.min(srcW, Swift.max(outMinW, requestedW))
            boundH = Swift.min(srcH, Swift.max(outMinH, requestedH))
        } else if requestedW > 0 {
            boundW = Swift.min(srcW, Swift.max(outMinW, requestedW))
            boundH = Swift.min(srcH, defaultMaxH)
        } else if requestedH > 0 {
            boundW = Swift.min(srcW, defaultMaxW)
            boundH = Swift.min(srcH, Swift.max(outMinH, requestedH))
        } else {
            boundW = Swift.min(srcW, defaultMaxW)
            boundH = Swift.min(srcH, defaultMaxH)
        }

        let usePortraitCap = (boundH > boundW && boundW <= 2400) || (srcPortrait && requestedW <= 0 && requestedH <= 0)
        let finalMaxW = usePortraitCap ? 2400 : 3840
        let finalMaxH = usePortraitCap ? 3840 : 2400
        let effBoundW = Swift.min(boundW, finalMaxW)
        let effBoundH = Swift.min(boundH, finalMaxH)

        // Aspect-fit within (effBoundW, effBoundH) under symmetric <= 3840x2400 bounds.
        var outW = effBoundW
        var outH = Int((Double(outW) / aspect).rounded())
        if outH > effBoundH {
            outH = effBoundH
            outW = Int((Double(outH) * aspect).rounded())
        }

        return (
            width: evenClamped(outW, min: outMinW, max: finalMaxW),
            height: evenClamped(outH, min: outMinH, max: finalMaxH)
        )
    }

    /// Maps stream pixel coordinates (0..<streamW, 0..<streamH) to macOS display logical points.
    public static func mapStreamPointToDisplayPoint(
        x: UInt16,
        y: UInt16,
        streamW: Int,
        streamH: Int,
        displayOriginX: Double,
        displayOriginY: Double,
        displayWidthPts: Double,
        displayHeightPts: Double
    ) -> (x: Double, y: Double) {
        let sw = Double(Swift.max(1, streamW))
        let sh = Double(Swift.max(1, streamH))
        let rx = Swift.max(0.0, Swift.min(1.0, Double(x) / sw))
        let ry = Swift.max(0.0, Swift.min(1.0, Double(y) / sh))
        let px = displayOriginX + rx * Swift.max(1.0, displayWidthPts)
        let py = displayOriginY + ry * Swift.max(1.0, displayHeightPts)
        return (
            Swift.max(displayOriginX, Swift.min(displayOriginX + displayWidthPts - 1.0, px)),
            Swift.max(displayOriginY, Swift.min(displayOriginY + displayHeightPts - 1.0, py))
        )
    }

    /// Inverse mapping: maps macOS global display logical point back to stream pixel coordinates for cursor telemetry.
    public static func mapDisplayPointToStreamCoord(
        pointX: Double,
        pointY: Double,
        displayOriginX: Double,
        displayOriginY: Double,
        displayWidthPts: Double,
        displayHeightPts: Double,
        streamW: Int,
        streamH: Int
    ) -> (x: UInt16, y: UInt16, inside: Bool) {
        let maxX = displayOriginX + displayWidthPts
        let maxY = displayOriginY + displayHeightPts
        let inside = pointX >= displayOriginX && pointX < maxX && pointY >= displayOriginY && pointY < maxY
        let clampedX = Swift.max(displayOriginX, Swift.min(maxX - 0.001, pointX))
        let clampedY = Swift.max(displayOriginY, Swift.min(maxY - 0.001, pointY))
        let rx = (clampedX - displayOriginX) / Swift.max(1.0, displayWidthPts)
        let ry = (clampedY - displayOriginY) / Swift.max(1.0, displayHeightPts)
        let sx = Int((rx * Double(Swift.max(1, streamW - 1))).rounded())
        let sy = Int((ry * Double(Swift.max(1, streamH - 1))).rounded())
        return (
            UInt16(Swift.max(0, Swift.min(streamW - 1, sx))),
            UInt16(Swift.max(0, Swift.min(streamH - 1, sy))),
            inside
        )
    }

    /// Computes physical capture-space cursor bitmap dimensions and hotspot matching the host display backing scale.
    public static func resolveCursorPixelMetrics(
        pointWidth: Double,
        pointHeight: Double,
        hotSpotX: Double,
        hotSpotY: Double,
        displayPixelW: Int,
        displayBoundsWidthPts: Double,
        maxDimension: Int = 255
    ) -> (width: Int, height: Int, hotX: Int, hotY: Int) {
        let ptW = Swift.max(1.0, pointWidth)
        let ptH = Swift.max(1.0, pointHeight)
        let backingScale = Swift.max(1.0, Swift.min(4.0, Double(displayPixelW) / Swift.max(1.0, displayBoundsWidthPts)))
        let rawW = ptW * backingScale
        let rawH = ptH * backingScale
        let fitScale = Swift.min(1.0, Double(Swift.max(1, maxDimension)) / Swift.max(rawW, rawH))
        let w = Swift.max(1, Int((rawW * fitScale).rounded()))
        let h = Swift.max(1, Int((rawH * fitScale).rounded()))
        let hx = Swift.max(0, Swift.min(w - 1, Int((hotSpotX / ptW * Double(w)).rounded())))
        let hy = Swift.max(0, Swift.min(h - 1, Int((hotSpotY / ptH * Double(h)).rounded())))
        return (w, h, hx, hy)
    }
}
