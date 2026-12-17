import Foundation

public struct CaretRect: Equatable, Sendable {
    public var x: Double
    public var y: Double
    public var width: Double
    public var height: Double

    public var minX: Double { x }
    public var minY: Double { y }
    public var maxX: Double { x + width }
    public var maxY: Double { y + height }

    public init(x: Double, y: Double, width: Double, height: Double) {
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }
}

public struct CaretFocusSample: Equatable, Sendable {
    public var valid: Bool
    public var x: UInt16
    public var y: UInt16
    public var height: UInt16
    public var source: String

    public static let invalid = CaretFocusSample(valid: false, x: 0, y: 0, height: 0, source: "")

    public init(valid: Bool, x: UInt16, y: UInt16, height: UInt16, source: String = "") {
        self.valid = valid
        self.x = x
        self.y = y
        self.height = height
        self.source = source
    }

    public func isMeaningfullyDifferent(from other: CaretFocusSample, tolerancePx: Int = 4) -> Bool {
        if valid != other.valid {
            return true
        }
        guard valid else {
            return false
        }
        return abs(Int(x) - Int(other.x)) > tolerancePx
            || abs(Int(y) - Int(other.y)) > tolerancePx
            || abs(Int(height) - Int(other.height)) > tolerancePx
    }
}

/// Suppresses brief valid->invalid probe glitches (e.g. Electron/IME commit transitions)
/// so remote viewports do not drop down and snap back up while typing.
public struct CaretValidityDebouncer: Sendable {
    public let invalidHoldSeconds: Double
    private var hasSent = false
    private var lastSent = CaretFocusSample.invalid
    private var invalidSinceSeconds: Double?

    public init(invalidHoldSeconds: Double = 0.45) {
        self.invalidHoldSeconds = invalidHoldSeconds
    }

    public mutating func filter(_ sample: CaretFocusSample, nowSeconds: Double) -> CaretFocusSample? {
        if sample.valid {
            invalidSinceSeconds = nil
            if !hasSent || sample.isMeaningfullyDifferent(from: lastSent, tolerancePx: 4) {
                hasSent = true
                lastSent = sample
                return sample
            }
            return nil
        }

        if !hasSent {
            hasSent = true
            lastSent = sample
            return sample
        }
        guard lastSent.valid else {
            return nil
        }
        guard let since = invalidSinceSeconds else {
            invalidSinceSeconds = nowSeconds
            return nil
        }
        let elapsed = nowSeconds - since
        // Tolerate tiny IEEE-754 subtraction underflow (e.g. 11.45 - 11.00 = 0.4499999999999993 < 0.45).
        if elapsed >= 0, elapsed + 1e-9 < invalidHoldSeconds {
            return nil
        }
        invalidSinceSeconds = nil
        lastSent = sample
        return sample
    }
}

public enum CaretMath {
    public static func collapsedCharEdgeRect(_ charRect: CaretRect, leadingEdge: Bool) -> CaretRect {
        CaretRect(
            x: leadingEdge ? charRect.minX : charRect.maxX,
            y: charRect.minY,
            width: 1.0,
            height: charRect.height
        )
    }

    public static func isPlausibleCaretRect(
        _ candidate: CaretRect,
        focusedBox: CaretRect?,
        displayBounds: CaretRect,
        streamW: Int,
        streamH: Int
    ) -> Bool {
        guard displayBounds.width >= 1.0, displayBounds.height >= 1.0, streamW > 0, streamH > 0 else {
            return false
        }
        guard candidate.x.isFinite, candidate.y.isFinite, candidate.width.isFinite, candidate.height.isFinite else {
            return false
        }
        guard candidate.height >= 4.0, candidate.height <= 240.0 else {
            return false
        }
        let maxReasonableWidth = Swift.max(64.0, candidate.height * 4.0)
        guard candidate.width >= 0.0, candidate.width <= maxReasonableWidth else {
            return false
        }
        let scaledH = (candidate.height * Double(streamH)) / displayBounds.height
        guard scaledH >= 3.0, scaledH <= Swift.max(280.0, Double(streamH) * 0.35) else {
            return false
        }
        guard candidate.maxX >= displayBounds.minX,
              candidate.minX <= displayBounds.maxX,
              candidate.maxY >= displayBounds.minY,
              candidate.minY <= displayBounds.maxY
        else {
            return false
        }
        if let box = focusedBox, box.width >= 2.0, box.height >= 4.0 {
            let tolX = 48.0
            let tolY = 24.0
            if candidate.maxX < box.minX - tolX
                || candidate.minX > box.maxX + tolX
                || candidate.maxY < box.minY - tolY
                || candidate.minY > box.maxY + tolY
            {
                return false
            }
        }
        return true
    }

    public static func mapDisplayRectToCaretSample(
        _ rect: CaretRect,
        displayBounds: CaretRect,
        streamW: Int,
        streamH: Int,
        source: String
    ) -> CaretFocusSample? {
        guard displayBounds.width >= 1.0, displayBounds.height >= 1.0, streamW > 0, streamH > 0 else {
            return nil
        }
        guard rect.x.isFinite, rect.y.isFinite, rect.width.isFinite, rect.height.isFinite else {
            return nil
        }
        guard rect.width >= 0.0, rect.height >= 4.0, rect.height <= 240.0 else {
            return nil
        }
        guard rect.maxX >= displayBounds.minX,
              rect.minX <= displayBounds.maxX,
              rect.maxY >= displayBounds.minY,
              rect.minY <= displayBounds.maxY
        else {
            return nil
        }

        let centerX = (rect.minX + rect.maxX) * 0.5
        let clampedX = Swift.max(displayBounds.minX, Swift.min(displayBounds.maxX - 0.001, centerX))
        let clampedY = Swift.max(displayBounds.minY, Swift.min(displayBounds.maxY, rect.maxY))

        let relX = (clampedX - displayBounds.minX) / displayBounds.width
        let relY = (clampedY - displayBounds.minY) / displayBounds.height

        let sx = Swift.max(0, Swift.min(streamW - 1, Int((relX * Double(streamW)).rounded())))
        let sy = Swift.max(0, Swift.min(streamH, Int((relY * Double(streamH)).rounded())))
        let shRaw = Int(((rect.height * Double(streamH)) / displayBounds.height).rounded())
        let sh = Swift.max(1, Swift.min(65535, shRaw))

        return CaretFocusSample(
            valid: true,
            x: UInt16(sx),
            y: UInt16(sy),
            height: UInt16(sh),
            source: source
        )
    }

    public static func tryMapFocusedInputBox(
        _ box: CaretRect,
        isInputRoleOrEditable: Bool,
        displayBounds: CaretRect,
        streamW: Int,
        streamH: Int
    ) -> CaretFocusSample? {
        guard isInputRoleOrEditable else {
            return nil
        }
        guard box.width >= 24.0, box.height >= 10.0 else {
            return nil
        }
        guard displayBounds.width >= 1.0, displayBounds.height >= 1.0 else {
            return nil
        }
        guard box.maxX >= displayBounds.minX,
              box.minX <= displayBounds.maxX,
              box.maxY >= displayBounds.minY,
              box.minY <= displayBounds.maxY
        else {
            return nil
        }

        let maxCompactH = Swift.min(160.0, Swift.max(60.0, displayBounds.height / 5.0))
        if box.height <= maxCompactH {
            return mapDisplayRectToCaretSample(
                box,
                displayBounds: displayBounds,
                streamW: streamW,
                streamH: streamH,
                source: "ax-edit-compact"
            )
        }

        // Bottom-docked chat/IM composers (WeChat/QQ/Slack/Feishu lower composer strip).
        let minLowerTop = displayBounds.minY + (displayBounds.height * 2.0) / 5.0
        let maxComposerH = (displayBounds.height * 11.0) / 20.0
        if box.minY >= minLowerTop, box.height <= maxComposerH {
            let anchorBottom = Swift.max(
                box.minY + 48.0,
                Swift.min(box.maxY, box.minY + (box.height * 45.0) / 100.0)
            )
            let anchorTop = Swift.max(box.minY, anchorBottom - 24.0)
            let anchorRect = CaretRect(
                x: box.minX,
                y: anchorTop,
                width: box.width,
                height: Swift.max(4.0, anchorBottom - anchorTop)
            )
            return mapDisplayRectToCaretSample(
                anchorRect,
                displayBounds: displayBounds,
                streamW: streamW,
                streamH: streamH,
                source: "ax-composer"
            )
        }
        return nil
    }
}
