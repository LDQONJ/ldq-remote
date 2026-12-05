import Foundation

public enum ExtendPlacement: UInt8, Sendable {
    case right = 0
    case left = 1
    case top = 2
    case bottom = 3

    public static func clamped(_ raw: UInt8) -> ExtendPlacement {
        ExtendPlacement(rawValue: raw) ?? .right
    }
}

public struct VirtualDisplaySpec: Equatable, Sendable {
    public let streamWidth: Int
    public let streamHeight: Int
    public let logicalWidth: Int
    public let logicalHeight: Int
    public let hiDPI: Bool
    public let fps: Int

    public init(
        streamWidth: Int,
        streamHeight: Int,
        logicalWidth: Int,
        logicalHeight: Int,
        hiDPI: Bool,
        fps: Int
    ) {
        self.streamWidth = streamWidth
        self.streamHeight = streamHeight
        self.logicalWidth = logicalWidth
        self.logicalHeight = logicalHeight
        self.hiDPI = hiDPI
        self.fps = fps
    }
}

public enum VirtualDisplayMath {
    public static let defaultHeadlessWidth = 1920
    public static let defaultHeadlessHeight = 1080
    public static let injectedEventUserDataTag: Int64 = 0x4C445152 // 'LDQR'
    public static let injectedUnicodeEventUserDataTag: Int64 = 0x4C445155 // 'LDQU'

    public static func isInjectedEventTag(_ tag: Int64) -> Bool {
        tag == injectedEventUserDataTag || tag == injectedUnicodeEventUserDataTag
    }

    /// Normalizes client-requested virtual display dimensions consistently with Windows VDD rules
    /// (supports portrait clients up to 2400x3840 and square/extend layouts up to 3840x2400 area).
    public static func normalizeTargetDimensions(
        requestedW: Int,
        requestedH: Int,
        extendDisplay: Bool,
        fallbackW: Int = defaultHeadlessWidth,
        fallbackH: Int = defaultHeadlessHeight
    ) -> (width: Int, height: Int) {
        let fbW = fallbackW > 0 ? (fallbackW & ~1) : defaultHeadlessWidth
        let fbH = fallbackH > 0 ? (fallbackH & ~1) : defaultHeadlessHeight
        let rawW = requestedW > 0 ? (requestedW & ~1) : fbW
        let rawH = requestedH > 0 ? (requestedH & ~1) : fbH

        if extendDisplay {
            let ew = DisplayMath.evenClamped(rawW, min: 480, max: 3840)
            var eh = DisplayMath.evenClamped(rawH, min: 480, max: 3840)
            if Int64(ew) * Int64(eh) > Int64(3840) * Int64(2400) {
                let cappedH = Int((Int64(3840) * Int64(2400)) / Int64(max(480, ew)))
                eh = DisplayMath.evenClamped(cappedH, min: 480, max: 3840)
            }
            return (ew, eh)
        }

        let portrait = rawH > rawW && rawW <= 2400
        let minW = portrait ? 480 : 640
        let maxW = portrait ? 2400 : 3840
        let minH = portrait ? 640 : 480
        let maxH = portrait ? 3840 : 2400
        let nw = DisplayMath.evenClamped(rawW, min: minW, max: maxW)
        var nh = DisplayMath.evenClamped(rawH, min: minH, max: maxH)
        if portrait && Int64(nw) * Int64(nh) > Int64(3840) * Int64(2400) {
            let cappedH = Int((Int64(3840) * Int64(2400)) / Int64(max(minW, nw)))
            nh = DisplayMath.evenClamped(cappedH, min: minH, max: maxH)
        }
        return (nw, nh)
    }

    /// Maps stream target dimensions and client UI scale percentage (0=auto, 100..300) into
    /// CoreGraphics virtual display logical dimensions and HiDPI flag.
    public static func resolveVirtualDisplaySpec(
        requestedW: Int,
        requestedH: Int,
        fps: Int,
        scalePercent: Int,
        extendDisplay: Bool
    ) -> VirtualDisplaySpec {
        let dims = normalizeTargetDimensions(
            requestedW: requestedW,
            requestedH: requestedH,
            extendDisplay: extendDisplay
        )
        let w = dims.width
        let h = dims.height
        let clampedFPS = max(15, min(120, fps > 0 ? fps : 60))

        // Keep scalePercent == 0 aligned with client UI ("默认 (100%)") and Windows VDD behavior;
        // explicit HiDPI scaling (125..300%) is applied whenever requested by the client.
        let effectiveScale = scalePercent > 0 ? max(100, min(300, scalePercent)) : 100

        if effectiveScale <= 110 {
            return VirtualDisplaySpec(
                streamWidth: w,
                streamHeight: h,
                logicalWidth: w,
                logicalHeight: h,
                hiDPI: false,
                fps: clampedFPS
            )
        }

        let scaleFactor = Double(effectiveScale) / 100.0
        var logW = DisplayMath.evenClamped(Int((Double(w) / scaleFactor).rounded()), min: 320, max: 3840)
        var logH = DisplayMath.evenClamped(Int((Double(h) / scaleFactor).rounded()), min: 240, max: 3840)
        // Guard HiDPI backing bounds (2 * logical <= 7680x4320).
        while logW * 2 > 7680 || logH * 2 > 4320 {
            logW = DisplayMath.evenClamped(Int((Double(logW) * 0.9).rounded()), min: 320, max: 3840)
            logH = DisplayMath.evenClamped(Int((Double(logH) * 0.9).rounded()), min: 240, max: 3840)
        }
        return VirtualDisplaySpec(
            streamWidth: w,
            streamHeight: h,
            logicalWidth: logW,
            logicalHeight: logH,
            hiDPI: true,
            fps: clampedFPS
        )
    }

    /// Computes global Quartz display origin for placing an extended virtual display beside the anchor screen.
    public static func computeExtendOrigin(
        anchorOriginX: Int,
        anchorOriginY: Int,
        anchorWidthPts: Int,
        anchorHeightPts: Int,
        virtualWidthPts: Int,
        virtualHeightPts: Int,
        placement: ExtendPlacement
    ) -> (x: Int, y: Int) {
        let aw = max(1, anchorWidthPts)
        let ah = max(1, anchorHeightPts)
        let vw = max(1, virtualWidthPts)
        let vh = max(1, virtualHeightPts)
        switch placement {
        case .right:
            let centeredY = anchorOriginY + (ah - vh) / 2
            return (anchorOriginX + aw, centeredY)
        case .left:
            let centeredY = anchorOriginY + (ah - vh) / 2
            return (anchorOriginX - vw, centeredY)
        case .top:
            let centeredX = anchorOriginX + (aw - vw) / 2
            return (centeredX, anchorOriginY - vh)
        case .bottom:
            let centeredX = anchorOriginX + (aw - vw) / 2
            return (centeredX, anchorOriginY + ah)
        }
    }

    /// Clamps a global Quartz point strictly inside a display's logical bounds (used to keep cursor
    /// inside the streamed virtual display during privacy screen mode).
    public static func clampPointToDisplayBounds(
        pointX: Double,
        pointY: Double,
        originX: Double,
        originY: Double,
        widthPts: Double,
        heightPts: Double
    ) -> (x: Double, y: Double, clamped: Bool) {
        let minX = originX
        let minY = originY
        let maxX = originX + max(1.0, widthPts) - 1.0
        let maxY = originY + max(1.0, heightPts) - 1.0
        let nx = max(minX, min(maxX, pointX))
        let ny = max(minY, min(maxY, pointY))
        return (nx, ny, nx != pointX || ny != pointY)
    }

    public struct WindowBoundsAdjustment: Equatable, Sendable {
        public let x: Double
        public let y: Double
        public let width: Double
        public let height: Double
        public let needsMove: Bool
        public let needsResize: Bool

        public init(x: Double, y: Double, width: Double, height: Double, needsMove: Bool, needsResize: Bool) {
            self.x = x
            self.y = y
            self.width = width
            self.height = height
            self.needsMove = needsMove
            self.needsResize = needsResize
        }
    }

    /// Computes a clamped origin and size so a window sits cleanly inside the virtual display bounds
    /// instead of remaining stranded or straddling across secondary physical displays.
    public static func clampWindowRectToBounds(
        winX: Double,
        winY: Double,
        winW: Double,
        winH: Double,
        boundsMinX: Double,
        boundsMinY: Double,
        boundsW: Double,
        boundsH: Double,
        topMenuInset: Double = 28.0,
        margin: Double = 8.0
    ) -> WindowBoundsAdjustment? {
        if winW < 80.0 || winH < 60.0 || boundsW < 320.0 || boundsH < 240.0 {
            return nil
        }
        let bMaxX = boundsMinX + boundsW
        let bMaxY = boundsMinY + boundsH
        let wMaxX = winX + winW
        let wMaxY = winY + winH

        if winX >= boundsMinX - 4.0 && wMaxX <= bMaxX + 4.0
            && winY >= boundsMinY - 4.0 && wMaxY <= bMaxY + 4.0 {
            return nil
        }

        let maxAvailW = Swift.max(320.0, boundsW - margin * 2.0)
        let maxAvailH = Swift.max(240.0, boundsH - topMenuInset - margin)
        let targetW = Swift.min(winW, maxAvailW)
        let targetH = Swift.min(winH, maxAvailH)

        let mostlyOutside = wMaxX <= boundsMinX + 48.0
            || winX >= bMaxX - 48.0
            || wMaxY <= boundsMinY + 48.0
            || winY >= bMaxY - 48.0

        let newX: Double
        let newY: Double
        if mostlyOutside {
            newX = boundsMinX + Swift.max(margin, (boundsW - targetW) * 0.5)
            newY = boundsMinY + Swift.max(topMenuInset, (boundsH - targetH) * 0.5)
        } else {
            let minValidX = boundsMinX + margin
            let maxValidX = Swift.max(minValidX, bMaxX - targetW - margin)
            let minValidY = boundsMinY + topMenuInset
            let maxValidY = Swift.max(minValidY, bMaxY - targetH - margin)
            newX = Swift.max(minValidX, Swift.min(maxValidX, winX))
            newY = Swift.max(minValidY, Swift.min(maxValidY, winY))
        }

        let moved = abs(newX - winX) >= 1.0 || abs(newY - winY) >= 1.0
        let resized = abs(targetW - winW) >= 1.0 || abs(targetH - winH) >= 1.0
        if !moved && !resized {
            return nil
        }
        return WindowBoundsAdjustment(
            x: newX,
            y: newY,
            width: targetW,
            height: targetH,
            needsMove: moved,
            needsResize: resized
        )
    }
}
