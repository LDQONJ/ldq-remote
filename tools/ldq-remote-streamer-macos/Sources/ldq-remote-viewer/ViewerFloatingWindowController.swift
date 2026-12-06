import AppKit
import CoreGraphics
import Foundation
import LdqStreamerCore
import Metal
import MetalKit

private final class FloatingPanel: NSPanel {
    override var canBecomeKey: Bool { false }
    override var canBecomeMain: Bool { false }
}

private final class FloatingRootView: NSView {
    weak var mtkView: MTKView?
    weak var overlayView: FloatingOverlayView?

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        wantsLayer = true
        layer?.cornerRadius = 10.0
        layer?.masksToBounds = true
        layer?.backgroundColor = NSColor(calibratedWhite: 0.05, alpha: 1.0).cgColor
    }

    required init?(coder: NSCoder) {
        nil
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool {
        true
    }

    override func layout() {
        super.layout()
        mtkView?.frame = bounds
        overlayView?.frame = bounds
    }
}

private enum FloatingHitTarget: Equatable {
    case none
    case canvas
    case close
    case mute
    case restore
    case resize(FloatingResizeEdge)
}

private enum FloatingCursorCache {
    static let diagonalNWSE: NSCursor = makeDiagonalCursor(nwToSe: true)
    static let diagonalNESW: NSCursor = makeDiagonalCursor(nwToSe: false)

    private static func makeDiagonalCursor(nwToSe: Bool) -> NSCursor {
        let size = NSSize(width: 18, height: 18)
        let image = NSImage(size: size, flipped: true) { rect in
            guard let ctx = NSGraphicsContext.current?.cgContext else { return false }
            ctx.saveGState()
            if !nwToSe {
                ctx.translateBy(x: rect.width, y: 0)
                ctx.scaleBy(x: -1, y: 1)
            }
            let shaft = CGMutablePath()
            shaft.move(to: CGPoint(x: 4.5, y: 4.5))
            shaft.addLine(to: CGPoint(x: 13.5, y: 13.5))
            // Top-left arrowhead
            shaft.move(to: CGPoint(x: 4.5, y: 8.5))
            shaft.addLine(to: CGPoint(x: 4.5, y: 4.5))
            shaft.addLine(to: CGPoint(x: 8.5, y: 4.5))
            // Bottom-right arrowhead
            shaft.move(to: CGPoint(x: 13.5, y: 9.5))
            shaft.addLine(to: CGPoint(x: 13.5, y: 13.5))
            shaft.addLine(to: CGPoint(x: 9.5, y: 13.5))

            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            ctx.setStrokeColor(NSColor.black.withAlphaComponent(0.90).cgColor)
            ctx.setLineWidth(3.2)
            ctx.addPath(shaft)
            ctx.strokePath()

            ctx.setStrokeColor(NSColor.white.cgColor)
            ctx.setLineWidth(1.5)
            ctx.addPath(shaft)
            ctx.strokePath()
            ctx.restoreGState()
            return true
        }
        return NSCursor(image: image, hotSpot: NSPoint(x: 9, y: 9))
    }
}

private final class FloatingOverlayView: NSView {
    var titleText: String = "LDQ远程" {
        didSet { needsDisplay = true }
    }
    var audioEnabled: Bool = true {
        didSet { needsDisplay = true }
    }
    var controlsAlpha: CGFloat = 0.0 {
        didSet { needsDisplay = true }
    }
    var activeDockEdge: FloatingDockEdge = .none {
        didSet { needsDisplay = true }
    }
    var previewDockEdge: FloatingDockEdge = .none {
        didSet { needsDisplay = true }
    }
    var peekBezelOffsetInView: CGFloat = 0.0 {
        didSet { needsDisplay = true }
    }
    var isDraggingOrResizing: Bool = false {
        didSet { needsDisplay = true }
    }
    var hoverTarget: FloatingHitTarget = .none {
        didSet {
            if hoverTarget != oldValue {
                needsDisplay = true
                applyCursor(for: hoverTarget)
            }
        }
    }
    var pressedTarget: FloatingHitTarget = .none {
        didSet {
            if pressedTarget != oldValue {
                needsDisplay = true
            }
        }
    }

    var onMouseEnteredOverlay: (() -> Void)?
    var onMouseExitedOverlay: (() -> Void)?
    var onMouseMovedOverlay: ((NSPoint) -> Void)?
    var onMouseDownOverlay: ((NSEvent, NSPoint) -> Void)?
    var onMouseDraggedOverlay: ((NSEvent, NSPoint) -> Void)?
    var onMouseUpOverlay: ((NSEvent, NSPoint) -> Void)?

    private var trackingAreaRef: NSTrackingArea?

    override var isFlipped: Bool { true }
    override var isOpaque: Bool { false }

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        wantsLayer = true
        layer?.backgroundColor = NSColor.clear.cgColor
    }

    required init?(coder: NSCoder) {
        nil
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool {
        true
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let existing = trackingAreaRef {
            removeTrackingArea(existing)
        }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseEnteredAndExited, .mouseMoved, .cursorUpdate, .activeAlways, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        trackingAreaRef = area
    }

    override func mouseEntered(with event: NSEvent) {
        onMouseEnteredOverlay?()
    }

    override func mouseExited(with event: NSEvent) {
        if !isDraggingOrResizing {
            hoverTarget = .none
        }
        onMouseExitedOverlay?()
    }

    override func mouseMoved(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        onMouseMovedOverlay?(pt)
        applyCursor(for: hoverTarget)
    }

    override func cursorUpdate(with event: NSEvent) {
        applyCursor(for: hoverTarget)
    }

    override func mouseDown(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        onMouseDownOverlay?(event, pt)
    }

    override func mouseDragged(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        onMouseDraggedOverlay?(event, pt)
    }

    override func mouseUp(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        onMouseUpOverlay?(event, pt)
    }

    func buttonMetrics() -> (size: CGFloat, pad: CGFloat, gap: CGFloat) {
        let btnSize = min(26.0, max(20.0, min(bounds.width * 0.12, bounds.height * 0.24)))
        let pad: CGFloat = bounds.width < 220 ? 8.0 : 10.0
        let gap: CGFloat = 8.0
        return (btnSize, pad, gap)
    }

    func closeButtonRect() -> NSRect {
        let m = buttonMetrics()
        return NSRect(x: m.pad, y: m.pad, width: m.size, height: m.size)
    }

    func restoreButtonRect() -> NSRect {
        let m = buttonMetrics()
        return NSRect(x: bounds.width - m.pad - m.size, y: m.pad, width: m.size, height: m.size)
    }

    func muteButtonRect() -> NSRect {
        let m = buttonMetrics()
        let restore = restoreButtonRect()
        return NSRect(x: restore.minX - m.gap - m.size, y: m.pad, width: m.size, height: m.size)
    }

    func hitTestLocalPoint(_ point: NSPoint) -> FloatingHitTarget {
        guard bounds.contains(point) else { return .none }
        if activeDockEdge != .none {
            return .canvas
        }

        if controlsAlpha > 0.05 {
            if closeButtonRect().insetBy(dx: -2, dy: -2).contains(point) {
                return .close
            }
            if restoreButtonRect().insetBy(dx: -2, dy: -2).contains(point) {
                return .restore
            }
            if muteButtonRect().insetBy(dx: -2, dy: -2).contains(point) {
                return .mute
            }
        }

        let border: CGFloat = 8.0
        let corner: CGFloat = 14.0
        var edge = FloatingResizeEdge()

        let nearLeft = point.x <= border
        let nearRight = point.x >= bounds.width - border
        let nearTop = point.y <= border
        let nearBottom = point.y >= bounds.height - border

        if nearLeft || nearRight || nearTop || nearBottom {
            if nearLeft { edge.insert(.left) }
            if nearRight { edge.insert(.right) }
            if nearTop { edge.insert(.top) }
            if nearBottom { edge.insert(.bottom) }

            // Expand corner capture zone smoothly when touching one border near an adjacent corner.
            if (nearTop || nearBottom) && point.x <= corner { edge.insert(.left) }
            if (nearTop || nearBottom) && point.x >= bounds.width - corner { edge.insert(.right) }
            if (nearLeft || nearRight) && point.y <= corner { edge.insert(.top) }
            if (nearLeft || nearRight) && point.y >= bounds.height - corner { edge.insert(.bottom) }

            if !edge.isEmpty {
                return .resize(edge)
            }
        }

        return .canvas
    }

    func applyCursor(for target: FloatingHitTarget) {
        switch target {
        case .close, .mute, .restore:
            NSCursor.pointingHand.set()
        case .resize(let edge):
            if (edge.contains(.top) && edge.contains(.left)) || (edge.contains(.bottom) && edge.contains(.right)) {
                FloatingCursorCache.diagonalNWSE.set()
            } else if (edge.contains(.top) && edge.contains(.right)) || (edge.contains(.bottom) && edge.contains(.left)) {
                FloatingCursorCache.diagonalNESW.set()
            } else if edge.contains(.left) || edge.contains(.right) {
                NSCursor.resizeLeftRight.set()
            } else if edge.contains(.top) || edge.contains(.bottom) {
                NSCursor.resizeUpDown.set()
            } else {
                NSCursor.arrow.set()
            }
        case .canvas:
            if activeDockEdge != .none {
                NSCursor.pointingHand.set()
            } else {
                NSCursor.arrow.set()
            }
        case .none:
            NSCursor.arrow.set()
        }
    }

    override func draw(_ dirtyRect: NSRect) {
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }
        ctx.saveGState()

        let effectiveDock = activeDockEdge != .none ? activeDockEdge : previewDockEdge
        if effectiveDock != .none {
            let veilAlpha: CGFloat = activeDockEdge != .none ? 0.42 : 0.26
            NSColor.black.withAlphaComponent(veilAlpha).setFill()
            bounds.fill()
            drawPeekPill(edge: effectiveDock, docked: activeDockEdge != .none, in: ctx)
        } else if controlsAlpha > 0.01 {
            NSColor.black.withAlphaComponent(0.36 * controlsAlpha).setFill()
            bounds.fill()
            drawControlsOverlay(alpha: controlsAlpha, in: ctx)
        }

        // Subtle outer border frame aligned with Windows/Android floating PiP card.
        let borderAlpha: CGFloat = (controlsAlpha > 0.05 || isDraggingOrResizing || effectiveDock != .none) ? 0.30 : 0.18
        let borderPath = NSBezierPath(
            roundedRect: bounds.insetBy(dx: 0.5, dy: 0.5),
            xRadius: 9.5,
            yRadius: 9.5
        )
        borderPath.lineWidth = 1.0
        NSColor.white.withAlphaComponent(borderAlpha).setStroke()
        borderPath.stroke()

        ctx.restoreGState()
    }

    private func drawControlsOverlay(alpha: CGFloat, in ctx: CGContext) {
        // Top-left Close / Disconnect button (red highlight on hover).
        let closeRect = closeButtonRect()
        let closeHot = hoverTarget == .close || pressedTarget == .close
        let closeBg = closeHot
            ? NSColor(calibratedRed: 0.88, green: 0.24, blue: 0.24, alpha: (pressedTarget == .close ? 0.98 : 0.90) * alpha)
            : NSColor.black.withAlphaComponent(0.50 * alpha)
        drawCircleButtonBase(
            rect: closeRect,
            fill: closeBg,
            strokeAlpha: (closeHot ? 0.36 : 0.20) * alpha,
            in: ctx
        )
        drawCloseIcon(in: closeRect, alpha: alpha, ctx: ctx)

        // Top-right Audio toggle button.
        let muteRect = muteButtonRect()
        let muteHot = hoverTarget == .mute || pressedTarget == .mute
        drawCircleButtonBase(
            rect: muteRect,
            fill: NSColor.black.withAlphaComponent((pressedTarget == .mute ? 0.82 : (muteHot ? 0.68 : 0.50)) * alpha),
            strokeAlpha: (muteHot ? 0.40 : 0.20) * alpha,
            in: ctx
        )
        let muteIconColor = audioEnabled
            ? NSColor.white.withAlphaComponent(0.95 * alpha).cgColor
            : NSColor(calibratedRed: 1.0, green: 0.62, blue: 0.62, alpha: 0.95 * alpha).cgColor
        HudVectorIcons.draw(
            audioEnabled ? .audioOn : .audioOff,
            in: ctx,
            rect: muteRect.insetBy(dx: muteRect.width * 0.22, dy: muteRect.height * 0.22),
            color: muteIconColor,
            isFlipped: true
        )

        // Top-right Restore to Fullscreen button.
        let restoreRect = restoreButtonRect()
        let restoreHot = hoverTarget == .restore || pressedTarget == .restore
        drawCircleButtonBase(
            rect: restoreRect,
            fill: NSColor.black.withAlphaComponent((pressedTarget == .restore ? 0.82 : (restoreHot ? 0.68 : 0.50)) * alpha),
            strokeAlpha: (restoreHot ? 0.40 : 0.20) * alpha,
            in: ctx
        )
        drawRestoreExpandIcon(in: restoreRect, alpha: alpha, ctx: ctx)

        // Bottom-left bold white host label with crisp drop shadow.
        let pad = buttonMetrics().pad
        let labelHeight: CGFloat = 18.0
        let labelWidth = max(40.0, bounds.width - pad * 2.0)
        let labelRect = NSRect(x: pad, y: bounds.height - pad - labelHeight, width: labelWidth, height: labelHeight)
        let trimmed = titleText.trimmingCharacters(in: .whitespacesAndNewlines)
        let displayTitle = trimmed.isEmpty ? "LDQ远程" : trimmed

        let paragraph = NSMutableParagraphStyle()
        paragraph.lineBreakMode = .byTruncatingTail
        let shadow = NSShadow()
        shadow.shadowColor = NSColor.black.withAlphaComponent(0.75 * alpha)
        shadow.shadowBlurRadius = 2.5
        shadow.shadowOffset = NSSize(width: 0, height: -1)

        let attrs: [NSAttributedString.Key: Any] = [
            .font: NSFont.systemFont(ofSize: 12.0, weight: .semibold),
            .foregroundColor: NSColor.white.withAlphaComponent(0.96 * alpha),
            .paragraphStyle: paragraph,
            .shadow: shadow,
        ]
        NSString(string: displayTitle).draw(
            with: labelRect,
            options: [.usesLineFragmentOrigin, .truncatesLastVisibleLine],
            attributes: attrs
        )
    }

    private func drawCircleButtonBase(rect: NSRect, fill: NSColor, strokeAlpha: CGFloat, in ctx: CGContext) {
        ctx.saveGState()
        ctx.setFillColor(fill.cgColor)
        ctx.fillEllipse(in: rect)
        ctx.setStrokeColor(NSColor.white.withAlphaComponent(strokeAlpha).cgColor)
        ctx.setLineWidth(1.0)
        ctx.strokeEllipse(in: rect.insetBy(dx: 0.5, dy: 0.5))
        ctx.restoreGState()
    }

    private func drawCloseIcon(in rect: NSRect, alpha: CGFloat, ctx: CGContext) {
        let inset = rect.width * 0.31
        let minX = rect.minX + inset
        let maxX = rect.maxX - inset
        let minY = rect.minY + inset
        let maxY = rect.maxY - inset

        ctx.saveGState()
        ctx.setStrokeColor(NSColor.white.withAlphaComponent(0.96 * alpha).cgColor)
        ctx.setLineWidth(1.65)
        ctx.setLineCap(.round)
        ctx.move(to: CGPoint(x: minX, y: minY))
        ctx.addLine(to: CGPoint(x: maxX, y: maxY))
        ctx.move(to: CGPoint(x: maxX, y: minY))
        ctx.addLine(to: CGPoint(x: minX, y: maxY))
        ctx.strokePath()
        ctx.restoreGState()
    }

    private func drawRestoreExpandIcon(in rect: NSRect, alpha: CGFloat, ctx: CGContext) {
        let inset = rect.width * 0.27
        let left = rect.minX + inset
        let right = rect.maxX - inset
        let top = rect.minY + inset
        let bottom = rect.maxY - inset
        let midX = rect.midX
        let midY = rect.midY
        let arm: CGFloat = (right - left) * 0.38

        ctx.saveGState()
        ctx.setStrokeColor(NSColor.white.withAlphaComponent(0.96 * alpha).cgColor)
        ctx.setLineWidth(1.6)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)

        // Top-right outward arrow
        ctx.move(to: CGPoint(x: midX + 1.0, y: midY - 1.0))
        ctx.addLine(to: CGPoint(x: right, y: top))
        ctx.move(to: CGPoint(x: right - arm, y: top))
        ctx.addLine(to: CGPoint(x: right, y: top))
        ctx.addLine(to: CGPoint(x: right, y: top + arm))

        // Bottom-left outward arrow
        ctx.move(to: CGPoint(x: midX - 1.0, y: midY + 1.0))
        ctx.addLine(to: CGPoint(x: left, y: bottom))
        ctx.move(to: CGPoint(x: left + arm, y: bottom))
        ctx.addLine(to: CGPoint(x: left, y: bottom))
        ctx.addLine(to: CGPoint(x: left, y: bottom - arm))

        ctx.strokePath()
        ctx.restoreGState()
    }

    private func drawPeekPill(edge: FloatingDockEdge, docked: Bool, in ctx: CGContext) {
        let alpha: CGFloat = docked ? 1.0 : 0.78
        let pillW: CGFloat = 20.0
        let pillH: CGFloat = min(56.0, max(28.0, bounds.height - 16.0))
        let pillY = (bounds.height - pillH) * 0.5
        let pillX: CGFloat

        switch edge {
        case .left:
            let onScreenAnchorX = min(bounds.width - 23.0, max(0.0, peekBezelOffsetInView) + 3.0)
            pillX = min(max(0.0, onScreenAnchorX), max(0.0, bounds.width - pillW - 3.0))
        case .right:
            let onScreenRightLimit = bounds.width - max(0.0, peekBezelOffsetInView)
            let anchorX = max(3.0, onScreenRightLimit - pillW - 3.0)
            pillX = min(max(3.0, anchorX), max(3.0, bounds.width - pillW))
        case .none:
            return
        }

        let pillRect = NSRect(x: pillX, y: pillY, width: pillW, height: pillH)
        let pillPath = NSBezierPath(roundedRect: pillRect, xRadius: pillW * 0.5, yRadius: pillW * 0.5)
        NSColor.black.withAlphaComponent(0.72 * alpha).setFill()
        pillPath.fill()

        let strokePath = NSBezierPath(
            roundedRect: pillRect.insetBy(dx: 0.5, dy: 0.5),
            xRadius: (pillW - 1.0) * 0.5,
            yRadius: (pillW - 1.0) * 0.5
        )
        strokePath.lineWidth = 1.0
        NSColor.white.withAlphaComponent(0.28 * alpha).setStroke()
        strokePath.stroke()

        // Inward chevron (> when docked left, < when docked right)
        let cx = pillRect.midX
        let cy = pillRect.midY
        let halfSpanY: CGFloat = 5.5
        let tipDx: CGFloat = edge == .left ? 2.8 : -2.8
        let baseDx: CGFloat = -tipDx

        ctx.saveGState()
        ctx.setStrokeColor(NSColor.white.withAlphaComponent(0.95 * alpha).cgColor)
        ctx.setLineWidth(1.9)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)
        ctx.move(to: CGPoint(x: cx + baseDx, y: cy - halfSpanY))
        ctx.addLine(to: CGPoint(x: cx + tipDx, y: cy))
        ctx.addLine(to: CGPoint(x: cx + baseDx, y: cy + halfSpanY))
        ctx.strokePath()
        ctx.restoreGState()
    }
}

final class ViewerFloatingWindowController: NSObject {
    private let panel: FloatingPanel
    private let rootView: FloatingRootView
    private let mtkView: MTKView
    private let overlayView: FloatingOverlayView
    private(set) var renderer: MetalVideoRenderer?

    var onRestoreMainWindow: (() -> Void)?
    var onDisconnectRequested: (() -> Void)?
    var onToggleAudioRequested: (() -> Void)?

    private var streamAspect: Double = 16.0 / 9.0
    private var isLargeSize: Bool = false
    private var lastVisibleFrame: NSRect = .zero

    private var activeDockEdge: FloatingDockEdge = .none
    private var previewDockEdge: FloatingDockEdge = .none

    // Controls scrim fade & auto-hide timers
    private var targetControlsAlpha: CGFloat = 0.0
    private var controlsFadeTimer: Timer?
    private var controlsAutoHideTimer: Timer?

    // Position spring / cubic-ease animation timer
    private var positionAnimTimer: Timer?
    private var animStartOrigin: NSPoint = .zero
    private var animTargetOrigin: NSPoint = .zero
    private var animStartTime: TimeInterval = 0
    private var animDuration: TimeInterval = 0.22
    private var animUseSpring: Bool = false
    private var animCompletion: (() -> Void)?

    // Drag & resize interaction state
    private enum InteractionMode {
        case idle
        case dragging
        case resizing(FloatingResizeEdge)
        case pressingButton(FloatingHitTarget)
    }

    private var interactionMode: InteractionMode = .idle
    private var dragStartMouseScreen: NSPoint = .zero
    private var dragStartPanelOrigin: NSPoint = .zero
    private var dragStartedDockEdge: FloatingDockEdge = .none
    private var dragMoved: Bool = false
    private var bezelPushedEdge: FloatingDockEdge = .none
    private var resizeInitialRect: FloatingRect = FloatingRect(x: 0, y: 0, width: 320, height: 180)
    private var velocitySamples: [(time: TimeInterval, x: Double)] = []

    private let peekWidth: Double = 26.0
    private let screenMargin: Double = 12.0

    var isVisible: Bool {
        panel.isVisible
    }

    override init() {
        let initialRect = NSRect(x: 120, y: 120, width: 360, height: 202)
        panel = FloatingPanel(
            contentRect: initialRect,
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        panel.level = NSWindow.Level(rawValue: Int(CGWindowLevelForKey(.dockWindow)) + 1)
        panel.collectionBehavior = [
            .canJoinAllSpaces,
            .fullScreenAuxiliary,
            .stationary,
            .ignoresCycle,
            .canJoinAllApplications,
        ]
        panel.animationBehavior = .none
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.isMovable = false
        panel.acceptsMouseMovedEvents = true
        panel.hidesOnDeactivate = false

        rootView = FloatingRootView(frame: NSRect(origin: .zero, size: initialRect.size))
        mtkView = MTKView(frame: rootView.bounds, device: MTLCreateSystemDefaultDevice())
        mtkView.autoresizingMask = [.width, .height]
        mtkView.autoResizeDrawable = true

        overlayView = FloatingOverlayView(frame: rootView.bounds)
        overlayView.autoresizingMask = [.width, .height]

        rootView.mtkView = mtkView
        rootView.overlayView = overlayView
        rootView.addSubview(mtkView)
        rootView.addSubview(overlayView)
        panel.contentView = rootView

        renderer = MetalVideoRenderer(mtkView: mtkView)
        super.init()
        wireOverlayCallbacks()
    }

    deinit {
        stopAllTimers()
    }

    private func wireOverlayCallbacks() {
        overlayView.onMouseEnteredOverlay = { [weak self] in
            guard let self, self.activeDockEdge == .none else { return }
            self.setControlsVisible(true, restartAutoHide: true)
        }
        overlayView.onMouseExitedOverlay = { [weak self] in
            guard let self else { return }
            if case .idle = self.interactionMode, self.activeDockEdge == .none {
                self.setControlsVisible(false, restartAutoHide: false)
            }
        }
        overlayView.onMouseMovedOverlay = { [weak self] pt in
            self?.handleMouseMoved(localPoint: pt)
        }
        overlayView.onMouseDownOverlay = { [weak self] event, pt in
            self?.handleMouseDown(event: event, localPoint: pt)
        }
        overlayView.onMouseDraggedOverlay = { [weak self] event, pt in
            self?.handleMouseDragged(event: event, localPoint: pt)
        }
        overlayView.onMouseUpOverlay = { [weak self] event, pt in
            self?.handleMouseUp(event: event, localPoint: pt)
        }
    }

    func show(
        streamWidth: Int,
        streamHeight: Int,
        title: String,
        meta: String,
        palette: HudPalette,
        preferredScreen: NSScreen? = nil
    ) {
        _ = meta
        _ = palette
        stopPositionAnimation()
        streamAspect = Double(max(1, streamWidth)) / Double(max(1, streamHeight))
        renderer?.updateStreamSize(width: max(1, streamWidth), height: max(1, streamHeight))
        updateTitle(title)

        activeDockEdge = .none
        previewDockEdge = .none
        overlayView.activeDockEdge = .none
        overlayView.previewDockEdge = .none
        overlayView.isDraggingOrResizing = false

        let entries = currentScreenEntries()
        let fallbackWork = entries.first?.frame ?? FloatingScreenFrame(
            frameX: 0, frameY: 0, frameW: 1440, frameH: 900,
            workX: 0, workY: 0, workW: 1440, workH: 900
        )

        let targetFrame: FloatingScreenFrame
        if !lastVisibleFrame.isEmpty,
           let idx = resolveFloatingTargetScreen(
               windowX: Double(lastVisibleFrame.origin.x),
               windowY: Double(lastVisibleFrame.origin.y),
               winW: Double(lastVisibleFrame.width),
               winH: Double(lastVisibleFrame.height),
               screens: entries.map(\.frame)
           ) {
            targetFrame = entries[idx].frame
        } else if let preferredScreen,
                  let matched = entries.first(where: { $0.screen == preferredScreen }) {
            targetFrame = matched.frame
        } else {
            targetFrame = fallbackWork
        }

        let targetSize = computeFloatingWindowSize(
            workWidth: targetFrame.workW,
            workHeight: targetFrame.workH,
            streamAspectRatio: streamAspect,
            large: isLargeSize
        )

        let rawX: Double
        let rawY: Double
        if !lastVisibleFrame.isEmpty {
            rawX = Double(lastVisibleFrame.origin.x)
            rawY = Double(lastVisibleFrame.origin.y)
        } else {
            // Default placement near bottom-right of work area above Dock.
            rawX = targetFrame.workMaxX - targetSize.width - 16.0
            rawY = targetFrame.workY + 16.0
        }

        let minX = targetFrame.workX + screenMargin
        let maxX = max(minX, targetFrame.workMaxX - targetSize.width - screenMargin)
        let minY = targetFrame.workY + screenMargin
        let maxY = max(minY, targetFrame.workMaxY - targetSize.height - screenMargin)
        let clampedRect = NSRect(
            x: min(max(rawX, minX), maxX),
            y: min(max(rawY, minY), maxY),
            width: targetSize.width,
            height: targetSize.height
        )

        lastVisibleFrame = clampedRect
        panel.setFrame(clampedRect, display: true)
        panel.invalidateShadow()
        panel.orderFrontRegardless()
        setControlsVisible(true, restartAutoHide: true)
    }

    func hide() {
        stopAllTimers()
        interactionMode = .idle
        activeDockEdge = .none
        previewDockEdge = .none
        overlayView.activeDockEdge = .none
        overlayView.previewDockEdge = .none
        overlayView.hoverTarget = .none
        overlayView.pressedTarget = .none
        overlayView.isDraggingOrResizing = false
        panel.orderOut(nil)
    }

    func updateVideoAspect(width: Int, height: Int) {
        let newAspect = Double(max(1, width)) / Double(max(1, height))
        streamAspect = newAspect
        renderer?.updateStreamSize(width: max(1, width), height: max(1, height))
        guard panel.isVisible else { return }

        guard let target = resolveTargetEntry(for: panel.frame) else { return }
        let frame = target.frame
        let currentW = max(200.0, Double(panel.frame.width))
        let aspect = min(max(newAspect, 0.35), 3.2)
        var newH = (currentW / aspect).rounded()
        var newW = currentW
        let maxH = frame.workH * (isLargeSize ? 0.78 : 0.58)
        if newH > maxH {
            newH = maxH.rounded()
            newW = (newH * aspect).rounded()
        }
        newH = max(80.0, newH)

        let targetX: Double
        if activeDockEdge != .none {
            targetX = computeFloatingDockedX(
                edge: activeDockEdge,
                winW: newW,
                workMinX: frame.workX,
                workW: frame.workW,
                peekWidth: peekWidth
            )
        } else {
            let minX = frame.workX + screenMargin
            let maxX = max(minX, frame.workMaxX - newW - screenMargin)
            targetX = min(max(Double(panel.frame.origin.x), minX), maxX)
        }

        let minY = frame.workY + screenMargin
        let maxY = max(minY, frame.workMaxY - newH - screenMargin)
        let targetY = min(max(Double(panel.frame.origin.y), minY), maxY)
        let updated = NSRect(x: targetX, y: targetY, width: newW, height: newH)

        panel.setFrame(updated, display: true)
        panel.invalidateShadow()
        if activeDockEdge == .none {
            lastVisibleFrame = updated
        }
    }

    func updateTelemetry(title: String, meta: String, palette: HudPalette) {
        _ = meta
        _ = palette
        updateTitle(title)
    }

    func updateAudioEnabled(_ enabled: Bool) {
        overlayView.audioEnabled = enabled
    }

    func handleScreenParametersChanged() {
        guard panel.isVisible else { return }
        stopPositionAnimation()
        let entries = currentScreenEntries()
        guard !entries.isEmpty else { return }
        let frames = entries.map(\.frame)

        let currentRect = panel.frame
        guard let idx = resolveFloatingTargetScreen(
            windowX: Double(currentRect.origin.x),
            windowY: Double(currentRect.origin.y),
            winW: Double(currentRect.width),
            winH: Double(currentRect.height),
            screens: frames
        ) else { return }

        let target = frames[idx]
        let allowance = computeFloatingDockAllowance(for: idx, in: frames)
        let winW = Double(currentRect.width)
        let winH = Double(currentRect.height)

        let minY = target.workY + screenMargin
        let maxY = max(minY, target.workMaxY - winH - screenMargin)
        let clampedY = min(max(Double(currentRect.origin.y), minY), maxY)

        if activeDockEdge == .left && allowance.allowLeft {
            let x = computeFloatingDockedX(
                edge: .left, winW: winW, workMinX: target.workX, workW: target.workW, peekWidth: peekWidth
            )
            panel.setFrameOrigin(NSPoint(x: x, y: clampedY))
            updatePeekOffsetInOverlay(forX: x, winW: winW, targetFrame: target, edge: .left)
            return
        }
        if activeDockEdge == .right && allowance.allowRight {
            let x = computeFloatingDockedX(
                edge: .right, winW: winW, workMinX: target.workX, workW: target.workW, peekWidth: peekWidth
            )
            panel.setFrameOrigin(NSPoint(x: x, y: clampedY))
            updatePeekOffsetInOverlay(forX: x, winW: winW, targetFrame: target, edge: .right)
            return
        }

        // Clamp completely back on-screen if external screen detached or seam changed.
        activeDockEdge = .none
        previewDockEdge = .none
        overlayView.activeDockEdge = .none
        overlayView.previewDockEdge = .none
        let minX = target.workX + screenMargin
        let maxX = max(minX, target.workMaxX - winW - screenMargin)
        let clampedX = min(max(Double(currentRect.origin.x), minX), maxX)
        let clampedFrame = NSRect(x: clampedX, y: clampedY, width: winW, height: winH)
        lastVisibleFrame = clampedFrame
        panel.setFrame(clampedFrame, display: true)
        panel.invalidateShadow()
    }

    private func updateTitle(_ title: String) {
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        overlayView.titleText = trimmed.isEmpty ? "LDQ远程" : trimmed
    }

    // MARK: - Screen & Geometry Helpers

    private func currentScreenEntries() -> [(screen: NSScreen, frame: FloatingScreenFrame)] {
        let allScreens = NSScreen.screens
        let activeIndices = resolveActiveFloatingScreenIndices(
            displayNames: allScreens.map(\.localizedName)
        )
        return activeIndices.map { idx in
            let screen = allScreens[idx]
            let f = screen.frame
            let v = screen.visibleFrame
            let mapped = FloatingScreenFrame(
                frameX: Double(f.origin.x),
                frameY: Double(f.origin.y),
                frameW: Double(f.width),
                frameH: Double(f.height),
                workX: Double(v.origin.x),
                workY: Double(v.origin.y),
                workW: Double(v.width),
                workH: Double(v.height)
            )
            return (screen: screen, frame: mapped)
        }
    }

    private func resolveTargetEntry(
        for rect: NSRect,
        mouseScreen: NSPoint? = nil
    ) -> (index: Int, frame: FloatingScreenFrame, all: [FloatingScreenFrame])? {
        let entries = currentScreenEntries()
        let frames = entries.map(\.frame)
        let idx: Int?
        if let mouseScreen {
            idx = resolveFloatingTargetScreenForDrag(
                mouseX: Double(mouseScreen.x),
                mouseY: Double(mouseScreen.y),
                windowX: Double(rect.origin.x),
                windowY: Double(rect.origin.y),
                winW: Double(rect.width),
                winH: Double(rect.height),
                screens: frames
            )
        } else {
            idx = resolveFloatingTargetScreen(
                windowX: Double(rect.origin.x),
                windowY: Double(rect.origin.y),
                winW: Double(rect.width),
                winH: Double(rect.height),
                screens: frames
            )
        }
        guard let idx else {
            return nil
        }
        return (index: idx, frame: frames[idx], all: frames)
    }

    private func updatePeekOffsetInOverlay(
        forX x: Double,
        winW: Double,
        targetFrame: FloatingScreenFrame,
        edge: FloatingDockEdge
    ) {
        switch edge {
        case .left:
            overlayView.peekBezelOffsetInView = CGFloat(max(0.0, targetFrame.workX - x))
        case .right:
            overlayView.peekBezelOffsetInView = CGFloat(max(0.0, (x + winW) - targetFrame.workMaxX))
        case .none:
            overlayView.peekBezelOffsetInView = 0.0
        }
    }

    // MARK: - Mouse Events

    private func handleMouseMoved(localPoint: NSPoint) {
        guard case .idle = interactionMode else { return }
        let target = overlayView.hitTestLocalPoint(localPoint)
        overlayView.hoverTarget = target
        if activeDockEdge == .none {
            setControlsVisible(true, restartAutoHide: true)
        }
    }

    private func handleMouseDown(event: NSEvent, localPoint: NSPoint) {
        stopPositionAnimation()
        let hit = overlayView.hitTestLocalPoint(localPoint)
        let mouseScreen = NSEvent.mouseLocation
        dragStartMouseScreen = mouseScreen
        dragStartPanelOrigin = panel.frame.origin
        dragStartedDockEdge = activeDockEdge
        dragMoved = false
        bezelPushedEdge = .none
        velocitySamples = [(event.timestamp, Double(mouseScreen.x))]

        switch hit {
        case .close, .mute, .restore:
            interactionMode = .pressingButton(hit)
            overlayView.pressedTarget = hit
            overlayView.hoverTarget = hit
            overlayView.isDraggingOrResizing = true
            setControlsVisible(true, restartAutoHide: false)

        case .resize(let edge):
            interactionMode = .resizing(edge)
            overlayView.hoverTarget = hit
            overlayView.isDraggingOrResizing = true
            let pf = panel.frame
            resizeInitialRect = FloatingRect(
                x: Double(pf.origin.x),
                y: Double(pf.origin.y),
                width: Double(pf.width),
                height: Double(pf.height)
            )
            setControlsVisible(true, restartAutoHide: false)

        case .canvas, .none:
            interactionMode = .dragging
            overlayView.isDraggingOrResizing = true
            if activeDockEdge == .none {
                restartAutoHideTimer()
            }
        }
    }

    private func handleMouseDragged(event: NSEvent, localPoint: NSPoint) {
        let mouseScreen = NSEvent.mouseLocation
        let dx = Double(mouseScreen.x - dragStartMouseScreen.x)
        let dy = Double(mouseScreen.y - dragStartMouseScreen.y)

        switch interactionMode {
        case .pressingButton(let btn):
            let currentHit = overlayView.hitTestLocalPoint(localPoint)
            overlayView.pressedTarget = (currentHit == btn) ? btn : .none

        case .resizing(let edge):
            guard let target = resolveTargetEntry(for: panel.frame) else { return }
            let adjusted = adjustFloatingFrameForAspectResize(
                initial: resizeInitialRect,
                edge: edge,
                dx: dx,
                dy: dy,
                streamAspectRatio: streamAspect,
                workMinX: target.frame.workX,
                workMinY: target.frame.workY,
                workW: target.frame.workW,
                workH: target.frame.workH,
                margin: 8.0
            )
            let newRect = NSRect(x: adjusted.x, y: adjusted.y, width: adjusted.width, height: adjusted.height)
            lastVisibleFrame = newRect
            panel.setFrame(newRect, display: true)
            panel.invalidateShadow()

        case .dragging:
            if !dragMoved && hypot(dx, dy) < 4.0 {
                return
            }
            dragMoved = true
            recordVelocitySample(time: event.timestamp, x: Double(mouseScreen.x))

            let winW = Double(panel.frame.width)
            let winH = Double(panel.frame.height)
            let rawX = Double(dragStartPanelOrigin.x) + dx
            let rawY = Double(dragStartPanelOrigin.y) + dy
            let probeRect = NSRect(x: rawX, y: rawY, width: winW, height: winH)

            guard let target = resolveTargetEntry(for: probeRect, mouseScreen: mouseScreen) else { return }
            let allowance = computeFloatingDockAllowance(
                for: target.index,
                in: target.all,
                windowX: rawX,
                windowY: rawY,
                winW: winW,
                winH: winH
            )

            // Detect bezel push even if display edge blocks further cursor travel.
            if allowance.allowLeft && Double(mouseScreen.x) <= target.frame.frameX + 6.0 && dx <= -18.0 {
                bezelPushedEdge = .left
            } else if allowance.allowRight && Double(mouseScreen.x) >= target.frame.frameMaxX - 6.0 && dx >= 18.0 {
                bezelPushedEdge = .right
            } else {
                bezelPushedEdge = .none
            }

            let clamped = clampFloatingDragPosition(
                x: rawX,
                y: rawY,
                winW: winW,
                winH: winH,
                workMinX: target.frame.workX,
                workMinY: target.frame.workY,
                workW: target.frame.workW,
                workH: target.frame.workH,
                peekWidth: peekWidth,
                allowLeftDock: allowance.allowLeft,
                allowRightDock: allowance.allowRight,
                allowTopOverflow: allowance.allowTop,
                allowBottomOverflow: allowance.allowBottom
            )

            panel.setFrameOrigin(NSPoint(x: clamped.x, y: clamped.y))

            if dragStartedDockEdge == .none {
                let preview = computeFloatingDragPreviewDockEdge(
                    currentX: clamped.x,
                    winW: winW,
                    workMinX: target.frame.workX,
                    workW: target.frame.workW,
                    allowLeftDock: allowance.allowLeft,
                    allowRightDock: allowance.allowRight,
                    bezelPushedEdge: bezelPushedEdge
                )
                previewDockEdge = preview
                overlayView.previewDockEdge = preview
                updatePeekOffsetInOverlay(forX: clamped.x, winW: winW, targetFrame: target.frame, edge: preview)
            } else {
                let velX = computeCurrentVelocityX()
                let decision = decideFloatingReleaseTarget(
                    currentX: clamped.x,
                    currentY: clamped.y,
                    winW: winW,
                    winH: winH,
                    workMinX: target.frame.workX,
                    workMinY: target.frame.workY,
                    workW: target.frame.workW,
                    workH: target.frame.workH,
                    wasDocked: dragStartedDockEdge,
                    velocityX: velX,
                    bezelPushedEdge: bezelPushedEdge,
                    peekWidth: peekWidth,
                    margin: screenMargin,
                    allowLeftDock: allowance.allowLeft,
                    allowRightDock: allowance.allowRight
                )
                if decision.dockEdge == .none {
                    // User pulled far enough inward to break dock lock during drag.
                    activeDockEdge = .none
                    previewDockEdge = .none
                    overlayView.activeDockEdge = .none
                    overlayView.previewDockEdge = .none
                    dragStartedDockEdge = .none
                } else {
                    updatePeekOffsetInOverlay(forX: clamped.x, winW: winW, targetFrame: target.frame, edge: dragStartedDockEdge)
                }
            }

        case .idle:
            break
        }
    }

    private func handleMouseUp(event: NSEvent, localPoint: NSPoint) {
        let mode = interactionMode
        interactionMode = .idle
        overlayView.isDraggingOrResizing = false
        overlayView.pressedTarget = .none
        previewDockEdge = .none
        overlayView.previewDockEdge = .none

        switch mode {
        case .pressingButton(let btn):
            let releaseHit = overlayView.hitTestLocalPoint(localPoint)
            if releaseHit == btn {
                switch btn {
                case .close:
                    onDisconnectRequested?()
                case .mute:
                    onToggleAudioRequested?()
                    setControlsVisible(true, restartAutoHide: true)
                case .restore:
                    onRestoreMainWindow?()
                default:
                    break
                }
            } else {
                setControlsVisible(true, restartAutoHide: true)
            }

        case .resizing:
            lastVisibleFrame = panel.frame
            setControlsVisible(true, restartAutoHide: true)
            overlayView.hoverTarget = overlayView.hitTestLocalPoint(localPoint)

        case .dragging:
            if !dragMoved {
                if activeDockEdge != .none {
                    popOutFromDock()
                } else if event.clickCount == 2 {
                    toggleFloatingWindowSize()
                } else {
                    let nextVisible = targetControlsAlpha < 0.5
                    setControlsVisible(nextVisible, restartAutoHide: nextVisible)
                }
            } else {
                finishDragWithSettleOrDock(timestamp: event.timestamp)
            }

        case .idle:
            break
        }
    }

    private func finishDragWithSettleOrDock(timestamp: TimeInterval) {
        recordVelocitySample(time: timestamp, x: Double(NSEvent.mouseLocation.x))
        let velocityX = computeCurrentVelocityX()
        let rect = panel.frame
        let winW = Double(rect.width)
        let winH = Double(rect.height)

        guard let target = resolveTargetEntry(for: rect) else { return }
        let allowance = computeFloatingDockAllowance(
            for: target.index,
            in: target.all,
            windowX: Double(rect.origin.x),
            windowY: Double(rect.origin.y),
            winW: winW,
            winH: winH
        )

        let decision = decideFloatingReleaseTarget(
            currentX: Double(rect.origin.x),
            currentY: Double(rect.origin.y),
            winW: winW,
            winH: winH,
            workMinX: target.frame.workX,
            workMinY: target.frame.workY,
            workW: target.frame.workW,
            workH: target.frame.workH,
            wasDocked: dragStartedDockEdge,
            velocityX: velocityX,
            bezelPushedEdge: bezelPushedEdge,
            peekWidth: peekWidth,
            margin: screenMargin,
            allowLeftDock: allowance.allowLeft,
            allowRightDock: allowance.allowRight
        )

        activeDockEdge = decision.dockEdge
        overlayView.activeDockEdge = decision.dockEdge
        updatePeekOffsetInOverlay(
            forX: decision.targetX,
            winW: winW,
            targetFrame: target.frame,
            edge: decision.dockEdge
        )

        let spring = (dragStartedDockEdge != .none && decision.dockEdge == .none)
        animatePanelOrigin(
            to: NSPoint(x: decision.targetX, y: decision.targetY),
            duration: spring ? 0.25 : 0.20,
            useSpring: spring
        ) { [weak self] in
            guard let self else { return }
            if self.activeDockEdge == .none {
                self.lastVisibleFrame = self.panel.frame
                self.setControlsVisible(true, restartAutoHide: true)
            } else {
                self.setControlsVisible(false, restartAutoHide: false)
            }
            self.panel.invalidateShadow()
        }
    }

    private func popOutFromDock() {
        guard activeDockEdge != .none else { return }
        let rect = panel.frame
        let winW = Double(rect.width)
        let winH = Double(rect.height)
        guard let target = resolveTargetEntry(for: rect) else { return }
        let frame = target.frame

        let minX = frame.workX + screenMargin
        let maxX = max(minX, frame.workMaxX - winW - screenMargin)
        let targetX = (activeDockEdge == .left) ? minX : maxX
        let minY = frame.workY + screenMargin
        let maxY = max(minY, frame.workMaxY - winH - screenMargin)
        let targetY = min(max(Double(rect.origin.y), minY), maxY)

        activeDockEdge = .none
        previewDockEdge = .none
        overlayView.activeDockEdge = .none
        overlayView.previewDockEdge = .none

        animatePanelOrigin(
            to: NSPoint(x: targetX, y: targetY),
            duration: 0.25,
            useSpring: true
        ) { [weak self] in
            guard let self else { return }
            self.lastVisibleFrame = self.panel.frame
            self.panel.invalidateShadow()
            self.setControlsVisible(true, restartAutoHide: true)
        }
    }

    private func toggleFloatingWindowSize() {
        guard activeDockEdge == .none else { return }
        stopPositionAnimation()
        isLargeSize.toggle()
        let rect = panel.frame
        guard let target = resolveTargetEntry(for: rect) else { return }
        let frame = target.frame

        let newSize = computeFloatingWindowSize(
            workWidth: frame.workW,
            workHeight: frame.workH,
            streamAspectRatio: streamAspect,
            large: isLargeSize
        )

        let centerX = Double(rect.midX)
        let centerY = Double(rect.midY)
        let minX = frame.workX + screenMargin
        let maxX = max(minX, frame.workMaxX - newSize.width - screenMargin)
        let minY = frame.workY + screenMargin
        let maxY = max(minY, frame.workMaxY - newSize.height - screenMargin)
        let newX = min(max(centerX - newSize.width * 0.5, minX), maxX)
        let newY = min(max(centerY - newSize.height * 0.5, minY), maxY)
        let newRect = NSRect(x: newX, y: newY, width: newSize.width, height: newSize.height)

        lastVisibleFrame = newRect
        panel.setFrame(newRect, display: true)
        panel.invalidateShadow()
        setControlsVisible(true, restartAutoHide: true)
    }

    // MARK: - Velocity & Timers

    private func recordVelocitySample(time: TimeInterval, x: Double) {
        velocitySamples.append((time, x))
        let cutoff = time - 0.14
        while velocitySamples.count > 2, let first = velocitySamples.first, first.time < cutoff {
            velocitySamples.removeFirst()
        }
    }

    private func computeCurrentVelocityX() -> Double {
        guard velocitySamples.count >= 2,
              let first = velocitySamples.first,
              let last = velocitySamples.last else {
            return 0.0
        }
        let dt = last.time - first.time
        guard dt >= 0.01 else { return 0.0 }
        return (last.x - first.x) / dt
    }

    private func setControlsVisible(_ visible: Bool, restartAutoHide: Bool) {
        targetControlsAlpha = visible ? 1.0 : 0.0
        if restartAutoHide && visible {
            restartAutoHideTimer()
        } else if !visible {
            controlsAutoHideTimer?.invalidate()
            controlsAutoHideTimer = nil
        }
        startControlsFadeTimer()
    }

    private func restartAutoHideTimer() {
        controlsAutoHideTimer?.invalidate()
        let timer = Timer(timeInterval: 3.0, repeats: false) { [weak self] _ in
            guard let self else { return }
            if case .idle = self.interactionMode, self.activeDockEdge == .none {
                self.setControlsVisible(false, restartAutoHide: false)
            }
        }
        RunLoop.main.add(timer, forMode: .common)
        controlsAutoHideTimer = timer
    }

    private func startControlsFadeTimer() {
        guard controlsFadeTimer == nil else { return }
        let timer = Timer(timeInterval: 1.0 / 60.0, repeats: true) { [weak self] timer in
            guard let self else {
                timer.invalidate()
                return
            }
            let current = self.overlayView.controlsAlpha
            let target = self.targetControlsAlpha
            let diff = target - current
            if abs(diff) <= 0.02 {
                self.overlayView.controlsAlpha = target
                timer.invalidate()
                self.controlsFadeTimer = nil
            } else {
                let step: CGFloat = diff > 0 ? 0.14 : -0.10
                self.overlayView.controlsAlpha = min(max(current + step, 0.0), 1.0)
            }
        }
        RunLoop.main.add(timer, forMode: .common)
        controlsFadeTimer = timer
    }

    private func animatePanelOrigin(
        to target: NSPoint,
        duration: TimeInterval,
        useSpring: Bool,
        completion: (() -> Void)?
    ) {
        stopPositionAnimation()
        let start = panel.frame.origin
        if hypot(Double(target.x - start.x), Double(target.y - start.y)) < 1.0 {
            panel.setFrameOrigin(target)
            completion?()
            return
        }
        animStartOrigin = start
        animTargetOrigin = target
        animStartTime = ProcessInfo.processInfo.systemUptime
        animDuration = max(0.08, duration)
        animUseSpring = useSpring
        animCompletion = completion

        let timer = Timer(timeInterval: 1.0 / 60.0, repeats: true) { [weak self] _ in
            self?.stepPositionAnimation()
        }
        RunLoop.main.add(timer, forMode: .common)
        positionAnimTimer = timer
    }

    private func stepPositionAnimation() {
        let now = ProcessInfo.processInfo.systemUptime
        let t = min(1.0, max(0.0, (now - animStartTime) / animDuration))
        let eased: Double
        if animUseSpring {
            let s = 0.85
            let u = t - 1.0
            eased = u * u * ((s + 1.0) * u + s) + 1.0
        } else {
            let inv = 1.0 - t
            eased = 1.0 - inv * inv * inv
        }

        let x = Double(animStartOrigin.x) + (Double(animTargetOrigin.x) - Double(animStartOrigin.x)) * eased
        let y = Double(animStartOrigin.y) + (Double(animTargetOrigin.y) - Double(animStartOrigin.y)) * eased
        panel.setFrameOrigin(NSPoint(x: x, y: y))

        if t >= 1.0 {
            let done = animCompletion
            stopPositionAnimation()
            panel.setFrameOrigin(animTargetOrigin)
            done?()
        }
    }

    private func stopPositionAnimation() {
        positionAnimTimer?.invalidate()
        positionAnimTimer = nil
        animCompletion = nil
    }

    private func stopAllTimers() {
        stopPositionAnimation()
        controlsFadeTimer?.invalidate()
        controlsFadeTimer = nil
        controlsAutoHideTimer?.invalidate()
        controlsAutoHideTimer = nil
    }
}
