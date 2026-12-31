import AppKit
import ApplicationServices
import Foundation
import LdqStreamerCore
import QuartzCore

/// Control panel navigation pages aligned 1:1 with Windows (`hud_overlay.cpp`) and Android (`ControlPanelPage`).
enum HudTab: Int, CaseIterable {
    case home = 0
    case display = 1
    case security = 2
    case network = 3
    case more = 4
    case input = 5
    case p2p = 6
    case audio = 7

    var title: String {
        switch self {
        case .home: return "主页"
        case .display: return "显示与画质"
        case .security: return "安全与隐私"
        case .network: return "网络与线路"
        case .p2p: return "P2P 设置"
        case .audio: return "声音设置"
        case .more: return "更多设置"
        case .input: return "键鼠与触控"
        }
    }
}

protocol ViewerHudActionDelegate: AnyObject {
    func hudDidUpdateConfig(_ newConfig: ViewerConfig, sendToRemote: Bool, saveToBridge: Bool)
    func hudDidSelectDisplay(_ displayId: String)
    func hudDidUpdatePhysicalDisplay(_ displayId: String, width: Int, height: Int, scalePercent: Int, followWindow: Bool)
    func hudDidApplyVideoEncoder(_ encoderPref: String)
    func hudDidRequestSwitchRoute(kind: String, addr: String)
    func hudDidRequestPortForwards(_ rules: [ViewerPortForwardRule])
    func hudDidRequestToggleFullscreen()
    func hudDidToggleMicrophone(_ enabled: Bool)
    func hudDidSetAudioVolume(_ volume: Int, persist: Bool)
    func hudDidSetMicrophoneCodec(_ codec: String)
    func hudDidToggleShowMicFloating(_ enabled: Bool)
    func hudDidToggleRedirectClipboard(_ enabled: Bool)
    func hudQueryMicLevel() -> Float
    func hudDidRequestToggleViewOnly()
    func hudDidRequestEnterFloatingPip()
    func hudDidRequestOpenFileTransfer()
    func hudDidRequestSpecialAction(_ action: UInt8)
    func hudDidToggleAndroidBottomNav(_ enabled: Bool)
    func hudDidToggleRequireAuth(_ enabled: Bool)
    func hudDidSwipeFromBottomNav(phase: Int, downX: Double, downY: Double, curX: Double, curY: Double)
    func hudDidRequestDarwinSpotlight()
    func hudDidRequestDarwinAppSwitch()
    func hudDidRequestSyncClipboard()
    func hudDidRequestRetryReconnect()
    func hudDidRequestReconnectSession()
    func hudDidRequestApplyNetworkConfig(_ update: ViewerNetworkConfigUpdate)
    func hudDidRequestDisconnect()
    func hudDidRequestRotateResolution()
    func hudDidTogglePanel(open: Bool)
    func hudDidResumeTempIntercept()
}

/// Overlay root view forwarding clicks on empty background straight down to the Metal canvas.
final class HudPassThroughView: NSView {
    weak var hudController: ViewerHudController?

    override func hitTest(_ point: NSPoint) -> NSView? {
        guard let hit = super.hitTest(point) else { return nil }
        if hit === self {
            return nil
        }
        return hit
    }

    func hitsInteractiveElement(at viewPoint: NSPoint) -> Bool {
        guard let subview = super.hitTest(viewPoint) else { return false }
        return subview !== self
    }
}

/// Crisp CoreGraphics-rendered transparent network HUD view matching Windows `renderNetHud` & Android `TransparentNetworkHud`.
/// Draws a sharp 1px cardinal/diagonal contour halo underneath pure un-stroked monospaced glyphs (zero blur) and is click-through.
private final class TransparentNetHudCanvasView: NSView {
    private static let hudFont = NSFont.monospacedSystemFont(ofSize: 13.0, weight: .regular)
    private static let lineHeight: CGFloat = 17.0
    private static let padX: CGFloat = 3.0
    private static let padY: CGFloat = 2.0

    var lines: [HudTextLine] = [] {
        didSet {
            guard lines != oldValue else { return }
            invalidateIntrinsicContentSize()
            needsDisplay = true
        }
    }

    override var isFlipped: Bool { true }
    override var isOpaque: Bool { false }

    override func hitTest(_ point: NSPoint) -> NSView? {
        _ = point
        return nil
    }

    override func viewDidChangeBackingProperties() {
        super.viewDidChangeBackingProperties()
        layer?.contentsScale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        needsDisplay = true
    }

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        layer?.contentsScale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        needsDisplay = true
    }

    override var intrinsicContentSize: NSSize {
        guard !lines.isEmpty else { return NSSize(width: 80, height: 24) }
        let attrs: [NSAttributedString.Key: Any] = [.font: Self.hudFont]
        var maxW: CGFloat = 76
        for line in lines where !line.text.isEmpty {
            let w = (line.text as NSString).size(withAttributes: attrs).width
            maxW = max(maxW, ceil(w))
        }
        return NSSize(
            width: maxW + Self.padX * 2 + 4,
            height: CGFloat(lines.count) * Self.lineHeight + Self.padY * 2
        )
    }

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        guard !lines.isEmpty else { return }

        let cardOffsets: [(CGFloat, CGFloat)] = [(-0.65, 0), (0.65, 0), (0, -0.65), (0, 0.65)]
        let diagOffsets: [(CGFloat, CGFloat)] = [(-0.65, -0.65), (0.65, -0.65), (-0.65, 0.65), (0.65, 0.65)]

        let diagAttrs: [NSAttributedString.Key: Any] = [
            .font: Self.hudFont,
            .foregroundColor: HudPalette.hudOutlineDiag,
        ]
        let cardAttrs: [NSAttributedString.Key: Any] = [
            .font: Self.hudFont,
            .foregroundColor: HudPalette.hudOutlineCard,
        ]

        for (idx, line) in lines.enumerated() where !line.text.isEmpty {
            let nsText = line.text as NSString
            let ly = floor(Self.padY + CGFloat(idx) * Self.lineHeight)
            let baseOrigin = NSPoint(x: Self.padX, y: ly)

            for (dx, dy) in diagOffsets {
                nsText.draw(at: NSPoint(x: baseOrigin.x + dx, y: baseOrigin.y + dy), withAttributes: diagAttrs)
            }
            for (dx, dy) in cardOffsets {
                nsText.draw(at: NSPoint(x: baseOrigin.x + dx, y: baseOrigin.y + dy), withAttributes: cardAttrs)
            }

            let fillColor: NSColor
            if line.isAlert {
                fillColor = HudPalette.overlayDanger
            } else if line.isWarning {
                fillColor = HudPalette.overlayWarning
            } else {
                fillColor = HudPalette.hudTextFill
            }
            nsText.draw(at: baseOrigin, withAttributes: [
                .font: Self.hudFont,
                .foregroundColor: fillColor,
            ])
        }
    }
}

/// Click-through floating IME preedit pill matching Windows `renderImePill` in `hud_overlay.cpp`.
private final class ImeCompositionPillView: NSView {
    private static let textFont = HudUiFactory.uiFont(size: 14.0, weight: .medium)
    private static let padLeft: CGFloat = 14.0
    private static let padRight: CGFloat = 12.0

    var text: String = "" {
        didSet {
            guard text != oldValue else { return }
            needsDisplay = true
        }
    }
    var cursorUtf16Offset: Int = 0 {
        didSet {
            guard cursorUtf16Offset != oldValue else { return }
            needsDisplay = true
        }
    }

    override var isFlipped: Bool { true }
    override var isOpaque: Bool { false }

    override func hitTest(_ point: NSPoint) -> NSView? {
        _ = point
        return nil
    }

    override func viewDidChangeBackingProperties() {
        super.viewDidChangeBackingProperties()
        layer?.contentsScale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        needsDisplay = true
    }

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        layer?.contentsScale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        needsDisplay = true
    }

    static func measureTextWidth(_ text: String) -> CGFloat {
        guard !text.isEmpty else { return 0 }
        let attrs: [NSAttributedString.Key: Any] = [.font: textFont]
        return (text as NSString).size(withAttributes: attrs).width
    }

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        guard !text.isEmpty else { return }
        let w = bounds.width
        let h = bounds.height
        guard w > 4, h > 4 else { return }

        let bgRect = NSRect(x: 0.5, y: 0.5, width: w - 1.0, height: h - 1.0)
        let bgPath = NSBezierPath(roundedRect: bgRect, xRadius: 8.0, yRadius: 8.0)
        NSColor(srgbRed: 24.0 / 255.0, green: 26.0 / 255.0, blue: 33.0 / 255.0, alpha: 0.94).setFill()
        bgPath.fill()
        NSColor(white: 1.0, alpha: 0.18).setStroke()
        bgPath.lineWidth = 1.0
        bgPath.stroke()

        let accentRect = NSRect(x: 7.0, y: (h - 14.0) * 0.5, width: 3.0, height: 14.0)
        let accentPath = NSBezierPath(roundedRect: accentRect, xRadius: 1.5, yRadius: 1.5)
        NSColor(srgbRed: 59.0 / 255.0, green: 130.0 / 255.0, blue: 246.0 / 255.0, alpha: 1.0).setFill()
        accentPath.fill()

        let textMaxW = max(1.0, w - Self.padLeft - Self.padRight)
        let textAttrs: [NSAttributedString.Key: Any] = [
            .font: Self.textFont,
            .foregroundColor: NSColor(srgbRed: 248.0 / 255.0, green: 250.0 / 255.0, blue: 252.0 / 255.0, alpha: 1.0),
        ]
        let nsText = text as NSString
        let textSize = nsText.size(withAttributes: textAttrs)
        let textY = floor((h - textSize.height) * 0.5)
        let clipRect = NSRect(x: Self.padLeft, y: 0, width: textMaxW, height: h)
        NSGraphicsContext.saveGraphicsState()
        NSBezierPath.clip(clipRect)
        nsText.draw(at: NSPoint(x: Self.padLeft, y: textY), withAttributes: textAttrs)
        NSGraphicsContext.restoreGraphicsState()

        let underlineY = h - 5.0
        let linePath = NSBezierPath()
        linePath.move(to: NSPoint(x: Self.padLeft, y: underlineY))
        linePath.line(to: NSPoint(x: w - Self.padRight, y: underlineY))
        linePath.lineWidth = 1.0
        NSColor(srgbRed: 96.0 / 255.0, green: 165.0 / 255.0, blue: 250.0 / 255.0, alpha: 0.45).setStroke()
        linePath.stroke()

        let safeOffset = min(max(cursorUtf16Offset, 0), nsText.length)
        let prefixWidth = safeOffset > 0
            ? nsText.substring(to: safeOffset).size(withAttributes: textAttrs).width
            : 0.0
        let caretX = min(max(Self.padLeft + prefixWidth, Self.padLeft), w - Self.padRight)
        let caretH: CGFloat = 16.0
        let caretTop = max(3.0, (h - caretH) * 0.5)
        let caretRect = NSRect(x: caretX, y: caretTop, width: 1.5, height: caretH)
        NSColor(srgbRed: 96.0 / 255.0, green: 165.0 / 255.0, blue: 250.0 / 255.0, alpha: 0.95).setFill()
        NSBezierPath(rect: caretRect).fill()
    }
}

/// Interactive Android bottom navigation bar aligned 1:1 with Android `AndroidBottomNavBar` and Windows `LDQViewerAndroidBottomNav`.
private final class AndroidBottomNavBarView: NSView {
    private static let icons: [HudIconId] = [.androidNavRecents, .androidNavHome, .androidNavBack]

    var isViewOnly: Bool = false {
        didSet {
            guard isViewOnly != oldValue else { return }
            if isViewOnly {
                hoveredIdx = -1
                pressedIdx = -1
            }
            needsDisplay = true
        }
    }

    var isLightTheme: Bool = false {
        didSet {
            guard isLightTheme != oldValue else { return }
            needsDisplay = true
        }
    }

    var onSendAction: ((UInt8) -> Void)?
    var onSwipeEvent: ((_ phase: Int, _ downX: Double, _ downY: Double, _ curX: Double, _ curY: Double) -> Void)?

    private var hoveredIdx: Int = -1
    private var pressedIdx: Int = -1
    private var isDragging: Bool = false
    private var cancelledClick: Bool = false
    private var handedOff: Bool = false
    private var downPoint: NSPoint = .zero
    private var trackingAreaRef: NSTrackingArea?

    override var isFlipped: Bool { true }
    override var isOpaque: Bool { true }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }
    override var mouseDownCanMoveWindow: Bool { false }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let old = trackingAreaRef {
            removeTrackingArea(old)
        }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseMoved, .mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        trackingAreaRef = area
    }

    override func viewDidChangeBackingProperties() {
        super.viewDidChangeBackingProperties()
        layer?.contentsScale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        needsDisplay = true
    }

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        layer?.contentsScale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        needsDisplay = true
    }

    override func resetCursorRects() {
        super.resetCursorRects()
        addCursorRect(bounds, cursor: isViewOnly ? .arrow : .pointingHand)
    }

    override func mouseMoved(with event: NSEvent) {
        guard !isDragging else { return }
        let pt = convert(event.locationInWindow, from: nil)
        let nextHover = (!isViewOnly && bounds.contains(pt))
            ? hudResolveAndroidBottomNavTabIndex(x: Double(pt.x), barWidth: Double(bounds.width))
            : -1
        if nextHover != hoveredIdx {
            hoveredIdx = nextHover
            needsDisplay = true
        }
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        guard !isDragging else { return }
        if hoveredIdx != -1 {
            hoveredIdx = -1
            needsDisplay = true
        }
    }

    override func mouseDown(with event: NSEvent) {
        guard !isViewOnly else { return }
        let pt = convert(event.locationInWindow, from: nil)
        isDragging = true
        cancelledClick = false
        handedOff = false
        downPoint = pt
        pressedIdx = hudResolveAndroidBottomNavTabIndex(x: Double(pt.x), barWidth: Double(bounds.width))
        hoveredIdx = pressedIdx
        needsDisplay = true
    }

    override func mouseDragged(with event: NSEvent) {
        guard isDragging, !isViewOnly else { return }
        let pt = convert(event.locationInWindow, from: nil)
        let barW = max(1.0, Double(bounds.width))
        let barH = max(1.0, Double(bounds.height))
        if !handedOff {
            if pt.y < 0 {
                pressedIdx = -1
                cancelledClick = true
                handedOff = true
                onSwipeEvent?(0, Double(downPoint.x), Double(downPoint.y), Double(downPoint.x), Double(downPoint.y))
                onSwipeEvent?(1, Double(downPoint.x), Double(downPoint.y), Double(pt.x), Double(pt.y))
                needsDisplay = true
            } else {
                let downIdx = hudResolveAndroidBottomNavTabIndex(x: Double(downPoint.x), barWidth: barW)
                let curIdx = hudResolveAndroidBottomNavTabIndex(x: Double(pt.x), barWidth: barW)
                if curIdx != downIdx || Double(pt.y) > barH || abs(pt.x - downPoint.x) > 8.0 {
                    if pressedIdx != -1 {
                        pressedIdx = -1
                        needsDisplay = true
                    }
                    cancelledClick = true
                }
            }
        } else {
            onSwipeEvent?(1, Double(downPoint.x), Double(downPoint.y), Double(pt.x), Double(pt.y))
        }
    }

    override func mouseUp(with event: NSEvent) {
        guard isDragging else { return }
        let pt = convert(event.locationInWindow, from: nil)
        let barW = max(1.0, Double(bounds.width))
        let barH = max(1.0, Double(bounds.height))
        let wasHandedOff = handedOff
        let wasCancelled = cancelledClick
        let startPt = downPoint
        isDragging = false
        handedOff = false
        cancelledClick = false
        pressedIdx = -1
        if wasHandedOff {
            onSwipeEvent?(2, Double(startPt.x), Double(startPt.y), Double(pt.x), Double(pt.y))
        } else if !wasCancelled && !isViewOnly {
            let downIdx = hudResolveAndroidBottomNavTabIndex(x: Double(startPt.x), barWidth: barW)
            let curIdx = hudResolveAndroidBottomNavTabIndex(x: Double(pt.x), barWidth: barW)
            let dist = hypot(Double(pt.x - startPt.x), Double(pt.y - startPt.y))
            if Double(pt.y) >= 0 && Double(pt.y) <= barH && curIdx == downIdx && dist <= 12.0 {
                onSendAction?(hudAndroidBottomNavActionForTab(downIdx))
            }
        }
        hoveredIdx = (!isViewOnly && bounds.contains(pt))
            ? hudResolveAndroidBottomNavTabIndex(x: Double(pt.x), barWidth: barW)
            : -1
        needsDisplay = true
    }

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        let w = bounds.width
        let h = bounds.height
        guard w > 2, h > 2 else { return }

        let bgColor = isLightTheme
            ? NSColor(srgbRed: 248.0 / 255.0, green: 249.0 / 255.0, blue: 251.0 / 255.0, alpha: 1.0)
            : NSColor(srgbRed: 22.0 / 255.0, green: 24.0 / 255.0, blue: 30.0 / 255.0, alpha: 1.0)
        bgColor.setFill()
        bounds.fill()

        let borderColor = isLightTheme
            ? NSColor(srgbRed: 226.0 / 255.0, green: 229.0 / 255.0, blue: 235.0 / 255.0, alpha: 1.0)
            : NSColor(white: 1.0, alpha: 0.12)
        borderColor.setFill()
        NSRect(x: 0, y: 0, width: w, height: 1.0).fill()

        guard let ctx = NSGraphicsContext.current?.cgContext else { return }
        let tabW = w / 3.0
        let padX: CGFloat = 8.0
        let padY: CGFloat = 4.0
        for i in 0..<3 {
            let x0 = tabW * CGFloat(i)
            let x1 = (i == 2) ? w : (tabW * CGFloat(i + 1))
            let isPressed = (!isViewOnly && pressedIdx == i)
            let isHovered = (!isViewOnly && !isPressed && hoveredIdx == i)
            if isPressed || isHovered {
                let pillW = max(2.0, (x1 - x0) - padX * 2.0)
                let pillH = max(2.0, h - padY * 2.0)
                let pillRect = NSRect(x: x0 + padX, y: padY, width: pillW, height: pillH)
                let hiColor = isLightTheme
                    ? NSColor(srgbRed: 15.0 / 255.0, green: 23.0 / 255.0, blue: 42.0 / 255.0, alpha: isPressed ? 0.12 : 0.06)
                    : NSColor(white: 1.0, alpha: isPressed ? 0.14 : 0.08)
                hiColor.setFill()
                NSBezierPath(roundedRect: pillRect, xRadius: 10.0, yRadius: 10.0).fill()
            }
            let iconSize: CGFloat = isPressed ? (18.0 * 0.88) : 18.0
            let iconRect = CGRect(
                x: (x0 + x1) * 0.5 - iconSize * 0.5,
                y: h * 0.5 - iconSize * 0.5,
                width: iconSize,
                height: iconSize
            )
            let color: CGColor
            if isLightTheme {
                if isViewOnly {
                    color = NSColor(srgbRed: 17.0 / 255.0, green: 24.0 / 255.0, blue: 39.0 / 255.0, alpha: 0.32).cgColor
                } else if isPressed {
                    color = NSColor(srgbRed: 9.0 / 255.0, green: 9.0 / 255.0, blue: 11.0 / 255.0, alpha: 1.0).cgColor
                } else {
                    color = NSColor(srgbRed: 17.0 / 255.0, green: 24.0 / 255.0, blue: 39.0 / 255.0, alpha: 0.86).cgColor
                }
            } else {
                if isViewOnly {
                    color = NSColor(srgbRed: 229.0 / 255.0, green: 231.0 / 255.0, blue: 235.0 / 255.0, alpha: 0.36).cgColor
                } else if isPressed {
                    color = NSColor.white.cgColor
                } else {
                    color = NSColor(srgbRed: 229.0 / 255.0, green: 231.0 / 255.0, blue: 235.0 / 255.0, alpha: 0.90).cgColor
                }
            }
            HudVectorIcons.draw(Self.icons[i], in: ctx, rect: iconRect, color: color, isFlipped: true)
        }
    }
}

private final class ControlDrawerPanel: NSPanel {
    override var canBecomeKey: Bool { false }
    override var canBecomeMain: Bool { false }
}

/// Control panel root container explicitly absorbing unhandled pointer/scroll events so clicks on non-control areas
/// inside the drawer never bubble into the outside dismiss backdrop.
private final class PanelRootView: NSView {
    var ignoreHitTest: Bool = false

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func hitTest(_ point: NSPoint) -> NSView? {
        if ignoreHitTest {
            return nil
        }
        return super.hitTest(point)
    }

    override func mouseDown(with event: NSEvent) { _ = event }
    override func mouseUp(with event: NSEvent) { _ = event }
    override func rightMouseDown(with event: NSEvent) { _ = event }
    override func otherMouseDown(with event: NSEvent) { _ = event }
    override func scrollWheel(with event: NSEvent) { _ = event }
}

/// Full-overlay dismiss backdrop active only when the control panel is open.
private final class PanelDismissBackdropView: NSView {
    var shouldDismissAtWindowPoint: ((NSPoint) -> Bool)?
    var onDismiss: (() -> Void)?

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    private func handleBackdropClick(_ event: NSEvent) {
        if let check = shouldDismissAtWindowPoint, !check(event.locationInWindow) {
            return
        }
        onDismiss?()
    }

    override func mouseDown(with event: NSEvent) {
        handleBackdropClick(event)
    }

    override func rightMouseDown(with event: NSEvent) {
        handleBackdropClick(event)
    }

    override func otherMouseDown(with event: NSEvent) {
        handleBackdropClick(event)
    }
}

/// Subpage back button (`‹ 返回`) with shared vector chevron glyph and hover highlight.
private final class HudBackButtonView: NSView {
    private let chevView: HudSvgIconView
    private let label: NSTextField
    private let palette: HudPalette
    private let onPress: () -> Void
    private var hovered = false
    private var pressed = false
    private var hoverArea: NSTrackingArea?

    init(palette: HudPalette, onPress: @escaping () -> Void) {
        self.palette = palette
        self.onPress = onPress
        self.chevView = HudSvgIconView(icon: .chevronLeft, tint: palette.textSecondary)
        self.label = HudUiFactory.makeLabel("返回", size: 13, weight: .medium, color: palette.textSecondary)
        super.init(frame: .zero)

        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        layer?.cornerRadius = 8
        layer?.borderWidth = 1

        addSubview(chevView)
        addSubview(label)
        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 28),
            chevView.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 8),
            chevView.centerYAnchor.constraint(equalTo: centerYAnchor),
            chevView.widthAnchor.constraint(equalToConstant: 10),
            chevView.heightAnchor.constraint(equalToConstant: 10),

            label.leadingAnchor.constraint(equalTo: chevView.trailingAnchor, constant: 4),
            label.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -10),
            label.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
        applyColors()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let hoverArea { removeTrackingArea(hoverArea) }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        hoverArea = area
    }

    override func mouseEntered(with event: NSEvent) {
        _ = event
        hovered = true
        applyColors()
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        hovered = false
        applyColors()
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func mouseDown(with event: NSEvent) {
        _ = event
        pressed = true
    }

    override func mouseUp(with event: NSEvent) {
        defer { pressed = false }
        guard pressed else { return }
        let pt = convert(event.locationInWindow, from: nil)
        if bounds.contains(pt) {
            onPress()
        }
    }

    private func applyColors() {
        let fg = hovered ? palette.textPrimary : palette.textSecondary
        layer?.backgroundColor = (hovered ? palette.surfaceElevated : NSColor.clear).cgColor
        layer?.borderColor = (hovered ? palette.hairlineBorder : NSColor.clear).cgColor
        chevView.tintColor = fg
        label.textColor = fg
    }
}

/// Native AppKit HUD controller aligned 1:1 with Windows & Android viewer UX.
final class ViewerHudController: NSObject {
    weak var delegate: ViewerHudActionDelegate?

    let overlayView: HudPassThroughView = HudPassThroughView(frame: .zero)

    private var config: ViewerConfig
    private var telemetry: ViewerTelemetry = ViewerTelemetry()
    private var displayList: DisplayListMessage = DisplayListMessage(activeDisplayId: "", displays: [])
    private var encoderList: HostEncoderListMessage?
    private var palette: HudPalette
    private var activeTab: HudTab = .home
    private(set) var isPanelOpen: Bool = false
    private var showStatsHud: Bool = true
    private var isFullscreen: Bool = false
    private var isViewOnly: Bool = false
    private var micState: MicrophoneState = .off
    private var interceptActive: Bool = false
    private var interceptTempBypassed: Bool = false
    private(set) var isAdaptingResolution: Bool = false
    private var adaptingTimeoutWork: DispatchWorkItem?
    private var localNetworkLabel: String = "Network"
    private var statusNotice: String = ""
    private var statusNoticeClearWork: DispatchWorkItem?
    private var modalState: HudBlockingModalState = .connecting(message: "正在建立安全连接")
    private var modalRetryFeedback: String = ""
    private var waitStartedTimestamp: TimeInterval? = Date().timeIntervalSince1970
    private var waitFloorSeconds: Int = 0
    private var lastToastTone: HudNoticeTone = .info
    private var capsuleYFraction: CGFloat = {
        if let saved = UserDefaults.standard.object(forKey: kHudCapsuleYFractionDefaultsKey) as? Double, saved.isFinite {
            return CGFloat(min(1.0, max(0.0, saved)))
        }
        return 0.50
    }()
    private var themeChoice: String = "follow" // follow | dark | light
    private var androidKeepUnlocked: Bool = false
    private var androidDimScreen: Bool = false
    private var androidBottomNav: Bool = false
    var videoFitRectProvider: (() -> AspectFitRect)?

    // Collapsible UI states inside subpages
    private var expandResPicker: Bool = false
    private var expandScalePicker: Bool = false
    private var expandLinuxScaleModePicker: Bool = false
    private var expandProtocolConfig: Bool = false
    private var expandPortForward: Bool = false

    // Pending draft for Network -> "协议与通道参数"
    private var networkDraftDirty: Bool = false
    private var draftTransportMode: String = "P2P_FIRST"
    private var draftRelayPoolIds: [String] = []

    // Persistent top-level floating elements
    private var netHudView: TransparentNetHudCanvasView!

    private var imeCompPillView: ImeCompositionPillView!
    private var imeCompLeadingConstraint: NSLayoutConstraint?
    private var imeCompTopConstraint: NSLayoutConstraint?
    private var imeCompWidthConstraint: NSLayoutConstraint?
    private var imeCompHeightConstraint: NSLayoutConstraint?
    private var imeCompAvoidRectAppKit: ViewerWindowRect = ViewerWindowRect(x: 0, y: 0, width: 2, height: 20)
    private var imeCompCanvasSize: NSSize = .zero

    private var controlCapsule: DraggableCapsuleView!
    private var capsuleOrbIcon: HudSvgIconView!
    private var capsuleDotView: NSView!
    private var capsuleLabel: NSTextField!
    private var capsuleTopConstraint: NSLayoutConstraint?
    private var capsuleWidthConstraint: NSLayoutConstraint?
    private var capsuleHeightConstraint: NSLayoutConstraint?
    private var imeSwitchCapsule: DraggableCapsuleView!
    private var imeSwitchIcon: HudSvgIconView!
    private var imeSwitchTopConstraint: NSLayoutConstraint?
    private var micFloatingCapsule: DraggableCapsuleView!
    private var micFloatingCanvas: MicFloatingOrbCanvasView!
    private var micFloatingTopConstraint: NSLayoutConstraint?
    private var micLevelTimer: Timer?
    private var micSmoothedLevel: Float = 0.0
    private var micLastDrawnLevel: Float = 0.0
    private var remoteImeShown: Bool = false
    private var bottomNavBarView: AndroidBottomNavBarView!
    private var bottomNavLeadingConstraint: NSLayoutConstraint?
    private var bottomNavTopConstraint: NSLayoutConstraint?
    private var bottomNavWidthConstraint: NSLayoutConstraint?
    private var bottomNavHeightConstraint: NSLayoutConstraint?
    private var orbModeConstraints: [NSLayoutConstraint] = []
    private var pillModeConstraints: [NSLayoutConstraint] = []
    private var lastRenderedCompactOrb: Bool?

    private var toastView: NSView!
    private var toastDotView: NSView!
    private var toastLabel: NSTextField!
    private var toastBottomConstraint: NSLayoutConstraint?
    private var toastHideWork: DispatchWorkItem?

    private var modalBackdropView: NSView!
    private var modalCardView: NSView!
    private var modalCardWidthConstraint: NSLayoutConstraint?
    private var modalBadgeView: NSView!
    private var modalBadgeDotView: NSView!
    private var modalBadgeLabel: NSTextField!
    private var modalTitleLabel: NSTextField!
    private var modalDetailLabel: NSTextField!
    private var modalTimerPillView: NSView!
    private var modalTimerDotView: NSView!
    private var modalTimerSpinnerView: HudSpinnerView!
    private var modalTimerLabel: NSTextField!
    private var modalTimerLabelToDotConstraint: NSLayoutConstraint?
    private var modalTimerLabelToSpinnerConstraint: NSLayoutConstraint?
    private var modalPrimaryBtn: CallbackButton!
    private var modalSecondaryBtn: CallbackButton!

    private var alertModalBackdropView: NSView?
    private var alertModalCardView: NSView?
    private var alertModalCancelHandler: (() -> Void)?

    // Anchored control panel + outside-click backdrop
    private let externalDrawerAnimPad: CGFloat = 22
    private var panelDismissBackdrop: PanelDismissBackdropView!
    private var externalDrawerPanel: ControlDrawerPanel?
    private var externalDrawerHostView: NSView?
    private var drawerView: PanelRootView!
    private var drawerHeaderView: NSView!
    private var drawerHeaderDivider: NSView!
    private var drawerBannerContainer: NSView!
    private var drawerBodyScroll: NSScrollView!
    private var drawerBodyHost: FlippedStackHostView!
    private var drawerBodyStack: NSStackView!
    private var drawerTopConstraint: NSLayoutConstraint?
    private var drawerWidthConstraint: NSLayoutConstraint?
    private var drawerHeightConstraint: NSLayoutConstraint?
    private var drawerInternalConstraints: [NSLayoutConstraint] = []
    private var drawerExternalConstraints: [NSLayoutConstraint] = []
    private var drawerScrollTopToHeaderCons: NSLayoutConstraint?
    private var drawerScrollTopToBannerCons: NSLayoutConstraint?
    private var isDockedOutside: Bool = false
    private var currentDockedPanelScreenRect: NSRect?
    private var heroRowScrollX: CGFloat = 0
    private var heroTileOrder: [String] = hudMergeHeroTileOrder(
        hudParseHeroTileOrder(UserDefaults.standard.string(forKey: kHudHeroTileOrderDefaultsKey))
    )
    private var appResignObserver: Any?
    private var escKeyMonitor: Any?
    private var panelAnimTimer: DispatchSourceTimer?
    private var panelAnimActive: Bool = false
    private var panelAnimClosing: Bool = false
    private var panelAnimStartTime: CFTimeInterval = 0
    private var panelAnimDuration: TimeInterval = 0.235

    // Live references refreshed in-place at 1Hz without rebuilding whole panel
    private weak var homeHeaderSubtitleLabel: NSTextField?
    private weak var homeHeaderDotView: NSView?
    private weak var liveBitrateValueLabel: NSTextField?
    private weak var liveAudioVolumeValueLabel: NSTextField?
    private var liveMetricValueLabels: [NSTextField] = []
    private var liveMetricDetailLabels: [NSTextField] = []
    private var liveRouteRowViews: [String: RouteMonitorRowView] = [:]
    private weak var liveProtocolNavRow: HudNavRowView?
    private weak var liveNetworkPendingBar: NSView?
    private weak var liveNetworkBlockerLabel: NSTextField?
    private weak var liveNetworkApplyBtn: CallbackButton?
    private weak var livePortForwardNavRow: HudNavRowView?
    private var livePortForwardStatusLabels: [String: NSTextField] = [:]

    // Port forward add/edit monochrome modal sheet (aligned with Windows modal UX)
    private var pfModalBackdropView: NSView?
    private var pfModalCancelHandler: (() -> Void)?

    private var elapsedTimer: Timer?
    private var startedTimestampSec: TimeInterval = Date().timeIntervalSince1970

    init(config: ViewerConfig) {
        self.config = config
        self.androidKeepUnlocked = config.isHostAndroid && config.androidKeepUnlocked
        self.androidDimScreen = config.isHostAndroid && config.androidDimScreen
        self.androidBottomNav = config.isHostAndroid && config.androidBottomNav
        let isLight = config.lightTheme || (config.themeMode?.lowercased() == "light")
        self.palette = isLight ? .light : .dark
        self.themeChoice = (config.themeMode?.isEmpty == false) ? (config.themeMode ?? "follow") : "follow"
        HudUiFactory.setPreferredUiFontFamily(config.uiFont)
        super.init()
        syncNetworkDraftFromConfig(force: true)

        overlayView.hudController = self
        overlayView.wantsLayer = true
        overlayView.autoresizingMask = [.width, .height]

        buildTransparentNetHud()
        buildAndroidBottomNavBar()
        buildImeCompositionPill()
        buildBlockingModal()
        buildControlCapsule()
        buildImeSwitchCapsule()
        buildMicFloatingCapsule()
        buildDrawer()
        buildToast()
        applyPalette()
        refreshTelemetryUI()
        refreshModalUI()
        startElapsedTimer()
        appResignObserver = NotificationCenter.default.addObserver(
            forName: NSApplication.didResignActiveNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            guard let self else { return }
            if self.isPanelOpen
                && self.isDockedOutside
                && self.pfModalBackdropView == nil
                && self.alertModalBackdropView == nil {
                self.setPanelOpen(false)
            }
        }
    }

    deinit {
        panelAnimTimer?.cancel()
        panelAnimTimer = nil
        micLevelTimer?.invalidate()
        micLevelTimer = nil
        elapsedTimer?.invalidate()
        adaptingTimeoutWork?.cancel()
        if let appResignObserver {
            NotificationCenter.default.removeObserver(appResignObserver)
        }
        if let escKeyMonitor {
            NSEvent.removeMonitor(escKeyMonitor)
        }
        detachExternalPanel()
    }

    // MARK: - Public Updates

    func currentPalette() -> HudPalette { palette }

    func updateConfig(_ newConfig: ViewerConfig, rebuildPanelIfOpen: Bool = true) {
        let changed = (self.config != newConfig)
        self.config = newConfig
        self.androidKeepUnlocked = newConfig.isHostAndroid && newConfig.androidKeepUnlocked
        self.androidDimScreen = newConfig.isHostAndroid && newConfig.androidDimScreen
        self.androidBottomNav = newConfig.isHostAndroid && newConfig.androidBottomNav
        syncNetworkDraftFromConfig(force: false)
        syncBottomNavBar()
        refreshTelemetryUI()
        if rebuildPanelIfOpen && isPanelOpen && changed {
            rebuildCurrentTabBody()
        }
    }

    func updateDisplayList(_ list: DisplayListMessage) {
        let changed = (self.displayList != list)
        self.displayList = list
        if isPanelOpen && changed && activeTab == .display {
            rebuildCurrentTabBody()
        }
    }

    func updateEncoderList(_ list: HostEncoderListMessage) {
        let changed = (self.encoderList != list)
        self.encoderList = list
        if isPanelOpen && changed && activeTab == .display {
            rebuildCurrentTabBody()
        }
    }

    func updateTheme(mode: String?, lightTheme: Bool?) {
        let modeNorm = (mode ?? "").lowercased()
        let nextChoice: String
        let nextPalette: HudPalette
        if modeNorm == "light" {
            nextChoice = "light"
            nextPalette = .light
        } else if modeNorm == "dark" {
            nextChoice = "dark"
            nextPalette = .dark
        } else if let lightTheme {
            nextChoice = "follow"
            nextPalette = lightTheme ? .light : .dark
        } else {
            return
        }
        guard nextChoice != themeChoice || nextPalette.isLight != palette.isLight else {
            return
        }
        themeChoice = nextChoice
        palette = nextPalette
        applyPalette()
        if isPanelOpen {
            rebuildDrawerChrome()
            rebuildCurrentTabBody()
        }
    }

    func updateUiFont(_ family: String?) {
        let normalized = normalizeViewerFontFamily(family)
        config.uiFont = normalized
        guard HudUiFactory.setPreferredUiFontFamily(normalized) else {
            return
        }
        capsuleLabel.font = HudUiFactory.uiFont(size: 13, weight: .medium)
        modalTitleLabel.font = HudUiFactory.uiFont(size: 15, weight: .semibold)
        modalDetailLabel.font = HudUiFactory.uiFont(size: 12, weight: .regular)
        syncCapsuleAppearance()
        if isPanelOpen {
            rebuildDrawerChrome()
            rebuildCurrentTabBody()
        }
    }

    func updateTelemetry(_ tm: ViewerTelemetry) {
        let prevTelemetry = telemetry
        let prevNotice = telemetry.notice

        var merged = tm
        merged.decodeFps = telemetry.decodeFps
        merged.streamBitrateMbps = telemetry.streamBitrateMbps
        merged.captureWidth = telemetry.captureWidth
        merged.captureHeight = telemetry.captureHeight
        merged.streamWidth = telemetry.streamWidth
        merged.streamHeight = telemetry.streamHeight
        merged.isHevc = telemetry.isHevc
        merged.hostLossPct = telemetry.hostLossPct
        merged.hostCwndKB = telemetry.hostCwndKB
        merged.hostCapKbps = telemetry.hostCapKbps
        merged.hostRetransTotal = telemetry.hostRetransTotal
        telemetry = merged

        if tm.startedAtMs > 0 {
            startedTimestampSec = TimeInterval(tm.startedAtMs) / 1000.0
        }
        if !tm.notice.isEmpty && tm.notice != prevNotice {
            if !hudShouldIgnoreTelemetryLaunchNotice(tm.notice) {
                let tone = hudClassifyStatusNoticeTone(
                    tm.notice,
                    isAdaptingResolution: isAdaptingResolution,
                    isTempSuspended: interceptTempBypassed
                )
                if tone != .info || !tm.connected {
                    setTransientStatusNotice(tm.notice, duration: 0)
                } else {
                    setTransientStatusNotice(tm.notice, duration: 3.5)
                }
            }
        }

        refreshTelemetryUI()

        if isPanelOpen {
            if activeTab == .home {
                updateLiveHomeChrome()
            } else if activeTab == .network {
                if hudNetworkPanelRequiresRebuild(prev: prevTelemetry, next: merged) {
                    rebuildCurrentTabBody()
                } else {
                    updateLiveNetworkMetrics()
                }
            }
        }
    }

    func updateDecodeStats(fps: Double, mbps: Double, streamW: Int, streamH: Int, captureW: Int, captureH: Int, isHevc: Bool) {
        let resChanged = (streamW > 0 && telemetry.streamWidth > 0 && streamW != telemetry.streamWidth)
            || (streamH > 0 && telemetry.streamHeight > 0 && streamH != telemetry.streamHeight)
        telemetry.decodeFps = fps
        telemetry.streamBitrateMbps = mbps
        if streamW > 0 { telemetry.streamWidth = streamW }
        if streamH > 0 { telemetry.streamHeight = streamH }
        if captureW > 0 { telemetry.captureWidth = captureW }
        if captureH > 0 { telemetry.captureHeight = captureH }
        telemetry.isHevc = isHevc

        if resChanged && isAdaptingResolution {
            setAdaptingResolution(false)
            return
        }

        refreshTelemetryUI()
        if isPanelOpen && activeTab == .home {
            updateLiveHomeChrome()
        } else if isPanelOpen && activeTab == .network {
            updateLiveNetworkMetrics()
        }
    }

    func updateTunnelMetrics(_ metrics: DirectStreamTunnelMetrics) {
        telemetry.hostLossPct = metrics.hostLossPercent
        telemetry.hostCwndKB = metrics.hostCwndKB
        telemetry.hostCapKbps = metrics.hostCapKbps
        telemetry.hostRetransTotal = metrics.hostRetransTotal
        if telemetry.rttMs < 0 && metrics.rttMs > 0 {
            telemetry.rttMs = Double(metrics.rttMs)
        }
        refreshTelemetryUI()
        if isPanelOpen && activeTab == .network {
            updateLiveNetworkMetrics()
        }
    }

    func setFullscreenState(_ full: Bool) {
        isFullscreen = full
        if isPanelOpen {
            if activeTab == .home {
                rebuildCurrentTabBody()
            } else {
                updateDrawerGeometry()
            }
        }
    }

    func setRemoteImeShown(_ shown: Bool) {
        guard remoteImeShown != shown else { return }
        remoteImeShown = shown
        syncImeSwitchAppearance()
        updateCapsuleGeometry()
    }

    func setImeComposition(
        text: String,
        cursorPos: Int,
        avoidRectAppKit: ViewerWindowRect,
        canvasSize: NSSize
    ) {
        guard imeCompPillView != nil else { return }
        imeCompPillView.text = text
        imeCompPillView.cursorUtf16Offset = cursorPos
        imeCompAvoidRectAppKit = avoidRectAppKit
        imeCompCanvasSize = canvasSize
        syncImeCompositionPill()
    }

    func setMicrophoneState(_ state: MicrophoneState) {
        guard micState != state else { return }
        let prev = micState
        micState = state
        if state != .streaming {
            micSmoothedLevel = 0.0
            micLastDrawnLevel = 0.0
        }
        if case .failed(let reason) = state, prev.enabled, !isPanelOpen {
            showToast(reason, duration: 3.8)
        }
        syncCapsuleAppearance()
        if isPanelOpen && activeTab == .home {
            rebuildDrawerChrome()
        } else if isPanelOpen && activeTab == .audio {
            rebuildCurrentTabBody()
        }
    }

    func setViewOnlyState(_ viewOnly: Bool) {
        guard isViewOnly != viewOnly else { return }
        isViewOnly = viewOnly
        syncImeSwitchAppearance()
        syncMicFloatingAppearance()
        syncBottomNavBar()
        if isPanelOpen && (activeTab == .home || activeTab == .audio) {
            rebuildCurrentTabBody()
        }
    }

    func setInterceptActive(_ active: Bool) {
        guard interceptActive != active else { return }
        interceptActive = active
        if isPanelOpen && activeTab == .input {
            rebuildCurrentTabBody()
        }
    }

    func setInterceptTempBypassed(_ bypassed: Bool) {
        let effective = config.interceptSystemKeys && bypassed
        guard effective != interceptTempBypassed else { return }
        interceptTempBypassed = effective
        if effective {
            let noticeMsg = "已按 Ctrl+Option 临时暂停快捷键拦截（点击画面、切回获焦或再按 Ctrl+Option 恢复）"
            showToast(noticeMsg)
            setTransientStatusNotice(noticeMsg, duration: 0)
        } else {
            if statusNotice.contains("临时暂停快捷键拦截") || statusNotice.contains("热键拦截已暂停") {
                clearTransientStatusNotice()
            }
            if config.interceptSystemKeys {
                let resumeMsg = "已恢复前台焦点快捷键拦截"
                showToast(resumeMsg)
                setTransientStatusNotice(resumeMsg, duration: 4.0)
            }
        }
        refreshTelemetryUI()
        if isPanelOpen {
            if activeTab == .input {
                rebuildCurrentTabBody()
            } else if activeTab == .home {
                updateLiveHomeChrome()
            } else {
                rebuildDrawerChrome()
            }
        }
    }

    func notifyInterceptToggled(enabled: Bool, accessibilityGranted: Bool) {
        let msg: String
        let duration: TimeInterval
        if !enabled {
            msg = "已关闭快捷键拦截（系统快捷键仅在本机生效）"
            duration = 4.0
        } else if !accessibilityGranted {
            msg = "已开启拦截，但需先授予“辅助功能”权限才可拦截系统快捷键"
            duration = 6.0
        } else {
            msg = "已开启前台焦点快捷键拦截"
            duration = 4.0
        }
        showToast(msg)
        setTransientStatusNotice(msg, duration: duration)
    }

    func setAdaptingResolution(_ adapting: Bool, notice: String? = nil) {
        adaptingTimeoutWork?.cancel()
        adaptingTimeoutWork = nil
        isAdaptingResolution = adapting
        if adapting {
            let msg = (notice?.isEmpty == false) ? notice! : "正在适配分辨率，画面将短暂刷新..."
            setTransientStatusNotice(msg, duration: 3.5)
            showToast(msg, duration: 3.5)
            let work = DispatchWorkItem { [weak self] in
                self?.setAdaptingResolution(false)
            }
            adaptingTimeoutWork = work
            DispatchQueue.main.asyncAfter(deadline: .now() + 3.5, execute: work)
        } else if statusNotice.contains("正在适配分辨率") {
            clearTransientStatusNotice()
        }
        refreshTelemetryUI()
        if isPanelOpen {
            rebuildDrawerChrome()
            updateDrawerGeometry()
        }
    }

    func setLocalNetworkLabel(_ label: String) {
        let clean = label.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty, clean != localNetworkLabel else { return }
        localNetworkLabel = clean
        refreshTelemetryUI()
        if isPanelOpen && activeTab == .network {
            updateLiveNetworkMetrics()
        }
    }

    func setTransientStatusNotice(_ message: String, duration: TimeInterval = 5.0) {
        statusNoticeClearWork?.cancel()
        statusNotice = message
        refreshTelemetryUI()
        if isPanelOpen {
            rebuildDrawerChrome()
            updateDrawerGeometry()
        }
        guard !message.isEmpty, duration > 0 else { return }
        let work = DispatchWorkItem { [weak self] in
            self?.clearTransientStatusNotice()
        }
        statusNoticeClearWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + duration, execute: work)
    }

    func clearTransientStatusNotice() {
        statusNoticeClearWork?.cancel()
        statusNoticeClearWork = nil
        guard !statusNotice.isEmpty else { return }
        statusNotice = ""
        refreshTelemetryUI()
        if isPanelOpen {
            rebuildDrawerChrome()
            updateDrawerGeometry()
        }
    }

    func setModalState(_ state: HudBlockingModalState) {
        let now = Date().timeIntervalSince1970
        switch state {
        case .hidden:
            waitStartedTimestamp = nil
            waitFloorSeconds = 0
            modalRetryFeedback = ""
        case .sessionEnded:
            waitStartedTimestamp = nil
            waitFloorSeconds = 0
            modalRetryFeedback = ""
        case .connecting, .reconnecting:
            if waitStartedTimestamp == nil {
                waitStartedTimestamp = now
            }
            if state != modalState {
                modalRetryFeedback = ""
            }
        case let .hostUpdating(waitSec, _):
            if waitStartedTimestamp == nil {
                waitStartedTimestamp = now
            }
            waitFloorSeconds = max(waitFloorSeconds, max(0, waitSec))
            if state != modalState {
                modalRetryFeedback = ""
            }
        }
        modalState = state
        refreshModalUI()
        refreshTelemetryUI()
        syncImeSwitchAppearance()
        syncMicFloatingAppearance()
        syncImeCompositionPill()
    }

    func setModalRetryFeedback(_ message: String) {
        modalRetryFeedback = message
        refreshModalUI()
    }

    private func currentWaitSeconds() -> Int {
        guard let started = waitStartedTimestamp else { return max(0, waitFloorSeconds) }
        let elapsed = Int(max(0, Date().timeIntervalSince1970 - started))
        return max(waitFloorSeconds, elapsed)
    }

    func showToast(_ message: String, duration: TimeInterval = 2.6) {
        guard !message.isEmpty else { return }
        toastHideWork?.cancel()
        lastToastTone = hudClassifyStatusNoticeTone(
            message,
            isAdaptingResolution: isAdaptingResolution,
            isTempSuspended: interceptTempBypassed
        )
        applyToastPalette()
        toastLabel.stringValue = message
        syncToastBottomOffset()
        let wasHidden = toastView.isHidden || toastView.alphaValue < 0.05
        toastView.isHidden = false
        if wasHidden {
            toastView.alphaValue = 0.0
            NSAnimationContext.runAnimationGroup { ctx in
                ctx.duration = 0.14
                self.toastView.animator().alphaValue = 1.0
            }
        } else {
            toastView.alphaValue = 1.0
        }

        let work = DispatchWorkItem { [weak self] in
            NSAnimationContext.runAnimationGroup({ ctx in
                ctx.duration = 0.18
                self?.toastView.animator().alphaValue = 0.0
            }, completionHandler: {
                if self?.toastView.alphaValue ?? 0 < 0.05 {
                    self?.toastView.isHidden = true
                }
            })
        }
        toastHideWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + duration, execute: work)
    }

    private func syncToastBottomOffset() {
        let navReserve: CGFloat = shouldShowBottomNavBar ? CGFloat(hudAndroidBottomNavBarHeight) : 0
        toastBottomConstraint?.constant = -(28 + navReserve)
    }

    func togglePanel() {
        setPanelOpen(!isPanelOpen)
    }

    func setPanelOpen(_ open: Bool, animated: Bool = true) {
        let outside = isPanelDockedOutsideRight()
        let canAnimate = animated
            && (overlayView.window?.isVisible ?? false)
            && (outside || overlayView.bounds.width > 120)
            && overlayView.bounds.height > 120

        if open {
            stopPanelDockAnimation(resetTransform: false)
            isPanelOpen = true
            activeTab = .home
            heroRowScrollX = 0
            expandResPicker = false
            expandScalePicker = false
            expandLinuxScaleModePicker = false
            expandProtocolConfig = false
            syncNetworkDraftFromConfig(force: false)
            rebuildDrawerChrome()
            rebuildCurrentTabBody(preserveScroll: false)
            updateDrawerGeometry()
            overlayView.layoutSubtreeIfNeeded()
            externalDrawerHostView?.layoutSubtreeIfNeeded()

            drawerView.ignoreHitTest = false
            externalDrawerPanel?.ignoresMouseEvents = false
            panelDismissBackdrop.isHidden = false
            drawerView.isHidden = false
            controlCapsule.isHidden = true
            syncImeSwitchAppearance()
            syncMicFloatingAppearance()
            syncImeCompositionPill()
            installEscMonitor()
            refreshModalUI()
            delegate?.hudDidTogglePanel(open: true)

            if canAnimate {
                startPanelDockAnimation(closing: false)
            } else {
                stopPanelDockAnimation(resetTransform: true)
            }
            return
        }

        let wasDrawerVisible = !drawerView.isHidden && (isPanelOpen || panelAnimActive)
        stopPanelDockAnimation(resetTransform: false)
        isPanelOpen = false
        panelDismissBackdrop.isHidden = true
        closePortForwardRuleModal()
        if alertModalBackdropView == nil {
            removeEscMonitor()
        }
        refreshModalUI()
        delegate?.hudDidTogglePanel(open: false)

        if canAnimate && wasDrawerVisible {
            controlCapsule.isHidden = false
            syncImeSwitchAppearance()
            syncMicFloatingAppearance()
            syncImeCompositionPill()
            drawerView.ignoreHitTest = true
            externalDrawerPanel?.ignoresMouseEvents = true
            drawerView.isHidden = false
            startPanelDockAnimation(closing: true)
        } else {
            stopPanelDockAnimation(resetTransform: true)
            drawerView.ignoreHitTest = false
            externalDrawerPanel?.ignoresMouseEvents = false
            drawerView.isHidden = true
            detachExternalPanel()
            controlCapsule.isHidden = false
            syncImeSwitchAppearance()
            syncMicFloatingAppearance()
            syncImeCompositionPill()
        }
    }

    private func startPanelDockAnimation(closing: Bool) {
        stopPanelDockAnimation(resetTransform: false)
        panelAnimActive = true
        panelAnimClosing = closing
        panelAnimStartTime = CACurrentMediaTime()
        panelAnimDuration = closing ? 0.185 : 0.235
        applyPanelDockAnimationProgress(0.0)

        let timer = DispatchSource.makeTimerSource(queue: .main)
        timer.schedule(deadline: .now() + .milliseconds(8), repeating: .milliseconds(8), leeway: .milliseconds(2))
        timer.setEventHandler { [weak self] in
            self?.stepPanelDockAnimation()
        }
        panelAnimTimer = timer
        timer.resume()
    }

    private func stopPanelDockAnimation(resetTransform: Bool) {
        panelAnimTimer?.cancel()
        panelAnimTimer = nil
        panelAnimActive = false
        panelAnimClosing = false
        if resetTransform {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            drawerView.layer?.transform = CATransform3DIdentity
            drawerView.alphaValue = 1.0
            CATransaction.commit()
        }
    }

    private func stepPanelDockAnimation() {
        guard panelAnimActive else {
            stopPanelDockAnimation(resetTransform: false)
            return
        }
        let elapsed = max(0.0, CACurrentMediaTime() - panelAnimStartTime)
        let progress = panelAnimDuration > 0 ? min(1.0, elapsed / panelAnimDuration) : 1.0
        applyPanelDockAnimationProgress(progress)
        if progress >= 1.0 {
            let wasClosing = panelAnimClosing
            stopPanelDockAnimation(resetTransform: true)
            drawerView.ignoreHitTest = false
            externalDrawerPanel?.ignoresMouseEvents = false
            if wasClosing {
                drawerView.isHidden = true
                detachExternalPanel()
            }
        }
    }

    private func applyPanelDockAnimationProgress(_ progress: Double) {
        guard let layer = drawerView.layer else { return }
        let frame = hudEvaluatePanelDockAnimation(closing: panelAnimClosing, rawProgress: progress)
        let bounds = drawerView.bounds
        let w = bounds.width
        let h = bounds.height
        guard w > 1, h > 1 else { return }

        let capW = capsuleWidthConstraint?.constant ?? 40
        let capH = capsuleHeightConstraint?.constant ?? 40
        let capMarginV: CGFloat = 8
        let capMarginR: CGFloat = 8
        let anchorX: CGFloat
        let anchorFromTopY: CGFloat

        if isDockedOutside,
           let panelScreen = currentDockedPanelScreenRect,
           let win = overlayView.window {
            let overlayScreen = win.convertToScreen(overlayView.convert(overlayView.bounds, to: nil))
            let capMinXInOverlay = max(capMarginR, overlayScreen.width - capW - capMarginR)
            let capScreenMinX = overlayScreen.minX + capMinXInOverlay
            let capSpan = max(1, overlayScreen.height - capH - capMarginV * 2)
            let capTopFromTop = capMarginV + capSpan * min(max(capsuleYFraction, 0), 1)
            let capCenterScreenY = overlayScreen.maxY - (capTopFromTop + capH * 0.5)

            anchorX = CGFloat(hudComputePanelAnchorLocalX(
                panelMinX: Double(panelScreen.minX),
                panelW: Double(w),
                capsuleMinX: Double(capScreenMinX),
                capsuleW: Double(capW)
            ))
            anchorFromTopY = min(max(panelScreen.maxY - capCenterScreenY, 16), max(16, h - 16))
        } else {
            let drawerTop = drawerTopConstraint?.constant ?? 10
            let ch = max(h + 20, overlayView.bounds.height)
            let capSpan = max(1, ch - capH - capMarginV * 2)
            let capTop = capMarginV + capSpan * min(max(capsuleYFraction, 0), 1)
            let capCenterYFromTop = capTop + capH * 0.5
            anchorFromTopY = min(max(capCenterYFromTop - drawerTop, 16), max(16, h - 16))
            anchorX = max(16, w - 18)
        }

        let anchorY = h - anchorFromTopY
        let ap = layer.anchorPoint
        let dx = anchorX - ap.x * w
        let dy = anchorY - ap.y * h

        var xf = CATransform3DMakeTranslation(dx, dy, 0)
        xf = CATransform3DScale(xf, CGFloat(frame.scaleX), CGFloat(frame.scaleY), 1)
        xf = CATransform3DTranslate(xf, -dx, -dy, 0)

        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer.transform = xf
        drawerView.alphaValue = CGFloat(frame.alpha)
        CATransaction.commit()
    }

    func layoutOverlaySubviews() {
        updateCapsuleGeometry()
        syncBottomNavBar()
        syncImeCompositionPill()
        let modalW = CGFloat(hudComputeWaitModalWidth(containerWidth: Double(overlayView.bounds.width)))
        modalCardWidthConstraint?.constant = modalW
        if isPanelOpen || (panelAnimActive && panelAnimClosing) {
            updateDrawerGeometry()
        }
    }

    // MARK: - Build Floating Chrome

    private func buildTransparentNetHud() {
        let canvas = TransparentNetHudCanvasView()
        canvas.wantsLayer = true
        canvas.translatesAutoresizingMaskIntoConstraints = false
        overlayView.addSubview(canvas)

        NSLayoutConstraint.activate([
            canvas.topAnchor.constraint(equalTo: overlayView.topAnchor, constant: 8),
            canvas.leadingAnchor.constraint(equalTo: overlayView.leadingAnchor, constant: 10),
        ])

        netHudView = canvas
    }

    private func buildAndroidBottomNavBar() {
        let bar = AndroidBottomNavBarView()
        bar.wantsLayer = true
        bar.isHidden = true
        bar.translatesAutoresizingMaskIntoConstraints = false
        bar.onSendAction = { [weak self] action in
            self?.delegate?.hudDidRequestSpecialAction(action)
        }
        bar.onSwipeEvent = { [weak self] phase, downX, downY, curX, curY in
            self?.delegate?.hudDidSwipeFromBottomNav(
                phase: phase,
                downX: downX,
                downY: downY,
                curX: curX,
                curY: curY
            )
        }
        overlayView.addSubview(bar)

        let lead = bar.leadingAnchor.constraint(equalTo: overlayView.leadingAnchor, constant: 0)
        let top = bar.topAnchor.constraint(equalTo: overlayView.topAnchor, constant: 0)
        let w = bar.widthAnchor.constraint(equalToConstant: 360)
        let h = bar.heightAnchor.constraint(equalToConstant: CGFloat(hudAndroidBottomNavBarHeight))
        bottomNavLeadingConstraint = lead
        bottomNavTopConstraint = top
        bottomNavWidthConstraint = w
        bottomNavHeightConstraint = h
        NSLayoutConstraint.activate([lead, top, w, h])
        bottomNavBarView = bar
    }

    private var shouldShowBottomNavBar: Bool {
        let waitHidden: Bool
        if case .hidden = modalState {
            waitHidden = true
        } else {
            waitHidden = false
        }
        return config.isHostAndroid && androidBottomNav && waitHidden
    }

    private func syncBottomNavBar() {
        guard bottomNavBarView != nil else { return }
        bottomNavBarView.isViewOnly = isViewOnly
        bottomNavBarView.isLightTheme = palette.isLight
        let show = shouldShowBottomNavBar
        bottomNavBarView.isHidden = !show
        syncToastBottomOffset()
        guard show else { return }

        let cw = max(1.0, Double(overlayView.bounds.width))
        let ch = max(1.0, Double(overlayView.bounds.height))
        let navH = hudAndroidBottomNavBarHeight
        let fit: AspectFitRect
        if let provided = videoFitRectProvider?() {
            fit = provided
        } else {
            let availH = max(1.0, ch - (ch > navH + 1.0 ? navH : 0.0))
            fit = computeAspectFitRect(containerWidth: cw, containerHeight: availH, streamWidth: 1080, streamHeight: 1920)
        }
        guard fit.width > 0, fit.height > 0 else { return }
        let rc = hudComputeAndroidBottomNavRect(fitRectTopDown: fit, navHeight: navH)
        bottomNavLeadingConstraint?.constant = CGFloat(rc.x)
        bottomNavTopConstraint?.constant = CGFloat(rc.y)
        bottomNavWidthConstraint?.constant = CGFloat(rc.width)
        bottomNavHeightConstraint?.constant = CGFloat(rc.height)
    }

    private func buildImeCompositionPill() {
        let pill = ImeCompositionPillView()
        pill.wantsLayer = true
        pill.isHidden = true
        pill.translatesAutoresizingMaskIntoConstraints = false
        overlayView.addSubview(pill)

        let lead = pill.leadingAnchor.constraint(equalTo: overlayView.leadingAnchor, constant: 10)
        let top = pill.topAnchor.constraint(equalTo: overlayView.topAnchor, constant: 10)
        let w = pill.widthAnchor.constraint(equalToConstant: 80)
        let h = pill.heightAnchor.constraint(equalToConstant: 32)
        imeCompLeadingConstraint = lead
        imeCompTopConstraint = top
        imeCompWidthConstraint = w
        imeCompHeightConstraint = h

        NSLayoutConstraint.activate([lead, top, w, h])
        imeCompPillView = pill
    }

    private func syncImeCompositionPill() {
        guard imeCompPillView != nil else { return }
        let waitHidden: Bool
        if case .hidden = modalState {
            waitHidden = true
        } else {
            waitHidden = false
        }
        let show = !imeCompPillView.text.isEmpty && !isPanelOpen && waitHidden
        imeCompPillView.isHidden = !show
        guard show else { return }

        let cw = overlayView.bounds.width > 1 ? Double(overlayView.bounds.width) : Double(max(1, imeCompCanvasSize.width))
        let ch = overlayView.bounds.height > 1 ? Double(overlayView.bounds.height) : Double(max(1, imeCompCanvasSize.height))
        let textW = Double(ImeCompositionPillView.measureTextWidth(imeCompPillView.text))
        let rc = hudComputeImeCompositionPillRect(
            ImeCompositionPillFrameParams(
                textWidth: textW,
                containerWidth: cw,
                containerHeight: ch,
                avoidRectAppKit: imeCompAvoidRectAppKit
            )
        )
        imeCompLeadingConstraint?.constant = CGFloat(rc.x)
        imeCompTopConstraint?.constant = CGFloat(rc.y)
        imeCompWidthConstraint?.constant = CGFloat(rc.width)
        imeCompHeightConstraint?.constant = CGFloat(rc.height)
    }

    private func buildControlCapsule() {
        let cap = DraggableCapsuleView()
        cap.wantsLayer = true
        cap.layer?.cornerRadius = 21
        cap.layer?.borderWidth = 1
        cap.layer?.masksToBounds = false
        cap.layer?.shadowColor = NSColor.black.cgColor
        cap.layer?.shadowOpacity = 0.24
        cap.layer?.shadowRadius = 4
        cap.layer?.shadowOffset = .zero
        cap.translatesAutoresizingMaskIntoConstraints = false

        let orb = HudSvgIconView(icon: .controlPanel, tint: HudPalette.overlayTextPrimary)

        let dot = NSView()
        dot.wantsLayer = true
        dot.layer?.cornerRadius = 4
        dot.isHidden = true
        dot.translatesAutoresizingMaskIntoConstraints = false

        let lbl = HudUiFactory.makeLabel("控制", size: 13, weight: .medium, color: HudPalette.overlayTextPrimary)
        lbl.isHidden = true

        cap.addSubview(orb)
        cap.addSubview(dot)
        cap.addSubview(lbl)
        overlayView.addSubview(cap)

        let topCons = cap.topAnchor.constraint(equalTo: overlayView.topAnchor, constant: 180)
        let wCons = cap.widthAnchor.constraint(equalToConstant: 42)
        let hCons = cap.heightAnchor.constraint(equalToConstant: 42)
        capsuleTopConstraint = topCons
        capsuleWidthConstraint = wCons
        capsuleHeightConstraint = hCons

        NSLayoutConstraint.activate([
            topCons,
            cap.trailingAnchor.constraint(equalTo: overlayView.trailingAnchor, constant: -8),
            wCons,
            hCons,
            orb.centerXAnchor.constraint(equalTo: cap.centerXAnchor),
            orb.centerYAnchor.constraint(equalTo: cap.centerYAnchor),
            orb.widthAnchor.constraint(equalToConstant: 21),
            orb.heightAnchor.constraint(equalToConstant: 21),
        ])

        orbModeConstraints = []
        pillModeConstraints = []

        cap.onClick = { [weak self] in
            self?.setPanelOpen(true)
        }
        cap.onHoverChanged = { [weak self] _ in
            self?.syncCapsuleAppearance()
        }
        cap.onDraggedDeltaY = { [weak self] dy in
            self?.dragRightRailBy(deltaY: dy)
        }
        cap.onDragEnded = { [weak self] in
            self?.persistCapsuleYFraction()
        }

        controlCapsule = cap
        capsuleOrbIcon = orb
        capsuleDotView = dot
        capsuleLabel = lbl
    }

    private func buildImeSwitchCapsule() {
        let cap = DraggableCapsuleView()
        cap.wantsLayer = true
        cap.layer?.cornerRadius = 21
        cap.layer?.borderWidth = 1
        cap.layer?.masksToBounds = false
        cap.layer?.shadowColor = NSColor.black.cgColor
        cap.layer?.shadowOpacity = 0.24
        cap.layer?.shadowRadius = 4
        cap.layer?.shadowOffset = .zero
        cap.isHidden = true
        cap.toolTip = "切换系统输入法"
        cap.translatesAutoresizingMaskIntoConstraints = false

        let icon = HudSvgIconView(icon: .key, tint: HudPalette.overlayTextPrimary)
        cap.addSubview(icon)
        overlayView.addSubview(cap)

        let topCons = cap.topAnchor.constraint(equalTo: overlayView.topAnchor, constant: 230)
        imeSwitchTopConstraint = topCons

        NSLayoutConstraint.activate([
            topCons,
            cap.trailingAnchor.constraint(equalTo: overlayView.trailingAnchor, constant: -8),
            cap.widthAnchor.constraint(equalToConstant: 42),
            cap.heightAnchor.constraint(equalToConstant: 42),
            icon.centerXAnchor.constraint(equalTo: cap.centerXAnchor),
            icon.centerYAnchor.constraint(equalTo: cap.centerYAnchor),
            icon.widthAnchor.constraint(equalToConstant: 21),
            icon.heightAnchor.constraint(equalToConstant: 21),
        ])

        cap.onClick = { [weak self] in
            self?.delegate?.hudDidRequestSpecialAction(SpecialAction.androidSwitchIme)
        }
        cap.onHoverChanged = { [weak self] _ in
            self?.syncImeSwitchAppearance()
        }
        cap.onDraggedDeltaY = { [weak self] dy in
            self?.dragRightRailBy(deltaY: dy)
        }
        cap.onDragEnded = { [weak self] in
            self?.persistCapsuleYFraction()
        }

        imeSwitchCapsule = cap
        imeSwitchIcon = icon
    }

    private func buildMicFloatingCapsule() {
        let cap = DraggableCapsuleView()
        cap.wantsLayer = true
        cap.layer?.masksToBounds = false
        cap.layer?.shadowColor = NSColor.black.cgColor
        cap.layer?.shadowOpacity = 0.24
        cap.layer?.shadowRadius = 4
        cap.layer?.shadowOffset = .zero
        cap.isHidden = true
        cap.toolTip = "快速开关麦克风"
        cap.translatesAutoresizingMaskIntoConstraints = false

        let canvas = MicFloatingOrbCanvasView()
        canvas.translatesAutoresizingMaskIntoConstraints = false
        cap.addSubview(canvas)
        overlayView.addSubview(cap)

        let topCons = cap.topAnchor.constraint(equalTo: overlayView.topAnchor, constant: 230)
        micFloatingTopConstraint = topCons

        NSLayoutConstraint.activate([
            topCons,
            cap.trailingAnchor.constraint(equalTo: overlayView.trailingAnchor, constant: -8),
            cap.widthAnchor.constraint(equalToConstant: 42),
            cap.heightAnchor.constraint(equalToConstant: 42),
            canvas.topAnchor.constraint(equalTo: cap.topAnchor),
            canvas.bottomAnchor.constraint(equalTo: cap.bottomAnchor),
            canvas.leadingAnchor.constraint(equalTo: cap.leadingAnchor),
            canvas.trailingAnchor.constraint(equalTo: cap.trailingAnchor),
        ])

        cap.onClick = { [weak self] in
            guard let self else { return }
            self.delegate?.hudDidToggleMicrophone(!self.micState.enabled)
        }
        cap.onHoverChanged = { [weak self] _ in
            self?.syncMicFloatingAppearance()
        }
        cap.onDraggedDeltaY = { [weak self] dy in
            self?.dragRightRailBy(deltaY: dy)
        }
        cap.onDragEnded = { [weak self] in
            self?.persistCapsuleYFraction()
        }

        micFloatingCapsule = cap
        micFloatingCanvas = canvas
    }

    private func dragRightRailBy(deltaY dy: CGFloat) {
        guard overlayView.bounds.height > 80 else { return }
        let marginV: CGFloat = 8
        let capH = capsuleHeightConstraint?.constant ?? 42
        let span = max(1, overlayView.bounds.height - capH - marginV * 2)
        let currentTop = capsuleTopConstraint?.constant ?? marginV
        let nextTop = min(max(marginV, currentTop - dy), marginV + span)
        capsuleYFraction = (nextTop - marginV) / span
        updateCapsuleGeometry()
    }

    private func persistCapsuleYFraction() {
        UserDefaults.standard.set(Double(min(max(capsuleYFraction, 0), 1)), forKey: kHudCapsuleYFractionDefaultsKey)
    }

    private func buildToast() {
        let box = NSView()
        box.wantsLayer = true
        box.layer?.cornerRadius = 19
        box.layer?.borderWidth = 1
        box.layer?.shadowColor = NSColor.black.cgColor
        box.layer?.shadowOpacity = 0.28
        box.layer?.shadowRadius = 10
        box.layer?.shadowOffset = NSSize(width: 0, height: -2)
        box.isHidden = true
        box.translatesAutoresizingMaskIntoConstraints = false

        let dot = NSView()
        dot.wantsLayer = true
        dot.layer?.cornerRadius = 3.5
        dot.translatesAutoresizingMaskIntoConstraints = false

        let lbl = HudUiFactory.makeLabel("", size: 12, weight: .medium, color: palette.textPrimary)
        lbl.maximumNumberOfLines = 2
        lbl.lineBreakMode = .byTruncatingTail
        lbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        box.addSubview(dot)
        box.addSubview(lbl)
        overlayView.addSubview(box)

        let bottomCons = box.bottomAnchor.constraint(equalTo: overlayView.bottomAnchor, constant: -28)
        toastBottomConstraint = bottomCons

        NSLayoutConstraint.activate([
            bottomCons,
            box.centerXAnchor.constraint(equalTo: overlayView.centerXAnchor),
            box.leadingAnchor.constraint(greaterThanOrEqualTo: overlayView.leadingAnchor, constant: 16),
            box.trailingAnchor.constraint(lessThanOrEqualTo: overlayView.trailingAnchor, constant: -16),
            box.widthAnchor.constraint(lessThanOrEqualToConstant: 460),

            dot.widthAnchor.constraint(equalToConstant: 7),
            dot.heightAnchor.constraint(equalToConstant: 7),
            dot.leadingAnchor.constraint(equalTo: box.leadingAnchor, constant: 16),
            dot.centerYAnchor.constraint(equalTo: box.centerYAnchor),

            lbl.topAnchor.constraint(equalTo: box.topAnchor, constant: 9),
            lbl.bottomAnchor.constraint(equalTo: box.bottomAnchor, constant: -9),
            lbl.leadingAnchor.constraint(equalTo: dot.trailingAnchor, constant: 8),
            lbl.trailingAnchor.constraint(equalTo: box.trailingAnchor, constant: -16),
        ])

        toastView = box
        toastDotView = dot
        toastLabel = lbl
    }

    private func buildBlockingModal() {
        let backdrop = NSView()
        backdrop.wantsLayer = true
        backdrop.translatesAutoresizingMaskIntoConstraints = false

        let card = PanelRootView()
        card.wantsLayer = true
        card.layer?.cornerRadius = 16
        card.layer?.borderWidth = 1.0
        card.layer?.shadowColor = NSColor.black.cgColor
        card.layer?.shadowOpacity = 0.36
        card.layer?.shadowRadius = 18
        card.layer?.shadowOffset = NSSize(width: 0, height: -4)
        card.translatesAutoresizingMaskIntoConstraints = false

        // Badge pill
        let badge = NSView()
        badge.wantsLayer = true
        badge.layer?.cornerRadius = 12
        badge.layer?.borderWidth = 1
        badge.translatesAutoresizingMaskIntoConstraints = false

        let badgeDot = NSView()
        badgeDot.wantsLayer = true
        badgeDot.layer?.cornerRadius = 3.5
        badgeDot.translatesAutoresizingMaskIntoConstraints = false

        let badgeLbl = HudUiFactory.makeLabel("连接中", size: 11, weight: .semibold, color: palette.accentPrimary)
        badgeLbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        badge.addSubview(badgeDot)
        badge.addSubview(badgeLbl)
        NSLayoutConstraint.activate([
            badge.heightAnchor.constraint(equalToConstant: 24),
            badgeDot.widthAnchor.constraint(equalToConstant: 7),
            badgeDot.heightAnchor.constraint(equalToConstant: 7),
            badgeDot.leadingAnchor.constraint(equalTo: badge.leadingAnchor, constant: 10),
            badgeDot.centerYAnchor.constraint(equalTo: badge.centerYAnchor),
            badgeLbl.leadingAnchor.constraint(equalTo: badgeDot.trailingAnchor, constant: 5),
            badgeLbl.trailingAnchor.constraint(equalTo: badge.trailingAnchor, constant: -10),
            badgeLbl.centerYAnchor.constraint(equalTo: badge.centerYAnchor),
        ])

        let title = HudUiFactory.makeLabel("正在连接主机", size: 15, weight: .semibold, color: palette.textPrimary)
        title.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let detail = HudUiFactory.makeWrappingLabel("正在建立安全连接", size: 12, color: palette.textSecondary)
        detail.maximumNumberOfLines = 2
        detail.alignment = .left

        // Timer / Status pill
        let timerPill = NSView()
        timerPill.wantsLayer = true
        timerPill.layer?.cornerRadius = 8
        timerPill.layer?.borderWidth = 1
        timerPill.translatesAutoresizingMaskIntoConstraints = false

        let timerDot = NSView()
        timerDot.wantsLayer = true
        timerDot.layer?.cornerRadius = 3.5
        timerDot.translatesAutoresizingMaskIntoConstraints = false

        let timerSpinner = HudSpinnerView()
        timerSpinner.translatesAutoresizingMaskIntoConstraints = false

        let timerLbl = HudUiFactory.makeLabel("已等待 00:00", size: 12, weight: .medium, color: palette.textPrimary, monospaced: true)
        timerLbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        timerPill.addSubview(timerDot)
        timerPill.addSubview(timerSpinner)
        timerPill.addSubview(timerLbl)
        let lblToDot = timerLbl.leadingAnchor.constraint(equalTo: timerDot.trailingAnchor, constant: 7)
        let lblToSpin = timerLbl.leadingAnchor.constraint(equalTo: timerSpinner.trailingAnchor, constant: 8)
        lblToDot.isActive = false
        lblToSpin.isActive = true
        modalTimerLabelToDotConstraint = lblToDot
        modalTimerLabelToSpinnerConstraint = lblToSpin
        NSLayoutConstraint.activate([
            timerPill.heightAnchor.constraint(equalToConstant: 32),
            timerDot.widthAnchor.constraint(equalToConstant: 7),
            timerDot.heightAnchor.constraint(equalToConstant: 7),
            timerDot.leadingAnchor.constraint(equalTo: timerPill.leadingAnchor, constant: 10),
            timerDot.centerYAnchor.constraint(equalTo: timerPill.centerYAnchor),
            timerSpinner.widthAnchor.constraint(equalToConstant: 14),
            timerSpinner.heightAnchor.constraint(equalToConstant: 14),
            timerSpinner.leadingAnchor.constraint(equalTo: timerPill.leadingAnchor, constant: 10),
            timerSpinner.centerYAnchor.constraint(equalTo: timerPill.centerYAnchor),
            timerLbl.trailingAnchor.constraint(lessThanOrEqualTo: timerPill.trailingAnchor, constant: -10),
            timerLbl.centerYAnchor.constraint(equalTo: timerPill.centerYAnchor),
        ])

        let secondary = CallbackButton.make(
            title: "取消",
            palette: palette,
            variant: .neutralOutline,
            fontSize: 12,
            cornerRadius: 9,
            minHeight: 36
        ) { [weak self] in
            self?.delegate?.hudDidRequestDisconnect()
        }
        let primary = CallbackButton.make(
            title: "立即重试",
            palette: palette,
            variant: .primaryFill,
            fontSize: 12,
            cornerRadius: 9,
            minHeight: 36
        ) { [weak self] in
            self?.delegate?.hudDidRequestRetryReconnect()
        }
        secondary.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        primary.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let secMinW = secondary.widthAnchor.constraint(greaterThanOrEqualToConstant: 96)
        secMinW.priority = NSLayoutConstraint.Priority(480)
        secMinW.isActive = true
        let priMinW = primary.widthAnchor.constraint(greaterThanOrEqualToConstant: 96)
        priMinW.priority = NSLayoutConstraint.Priority(480)
        priMinW.isActive = true

        let btnSpacer = NSView()
        btnSpacer.translatesAutoresizingMaskIntoConstraints = false
        btnSpacer.setContentHuggingPriority(.defaultLow, for: .horizontal)

        let btnRow = NSStackView(views: [btnSpacer, secondary, primary])
        btnRow.orientation = .horizontal
        btnRow.alignment = .centerY
        btnRow.spacing = 8
        btnRow.translatesAutoresizingMaskIntoConstraints = false

        let stack = NSStackView(views: [badge, title, detail, timerPill, btnRow])
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 0
        stack.setCustomSpacing(10, after: badge)
        stack.setCustomSpacing(6, after: title)
        stack.setCustomSpacing(10, after: detail)
        stack.setCustomSpacing(14, after: timerPill)
        stack.translatesAutoresizingMaskIntoConstraints = false

        card.addSubview(stack)
        backdrop.addSubview(card)
        overlayView.addSubview(backdrop)

        let widthCons = card.widthAnchor.constraint(equalToConstant: 380)
        // Must stay strictly below NSLayoutConstraint.Priority.windowSizeStayPut (500) so modal layout never inflates NSWindow min width.
        widthCons.priority = NSLayoutConstraint.Priority(490)
        modalCardWidthConstraint = widthCons

        NSLayoutConstraint.activate([
            backdrop.topAnchor.constraint(equalTo: overlayView.topAnchor),
            backdrop.bottomAnchor.constraint(equalTo: overlayView.bottomAnchor),
            backdrop.leadingAnchor.constraint(equalTo: overlayView.leadingAnchor),
            backdrop.trailingAnchor.constraint(equalTo: overlayView.trailingAnchor),

            card.centerXAnchor.constraint(equalTo: backdrop.centerXAnchor),
            card.centerYAnchor.constraint(equalTo: backdrop.centerYAnchor),
            card.leadingAnchor.constraint(greaterThanOrEqualTo: backdrop.leadingAnchor, constant: 16),
            card.trailingAnchor.constraint(lessThanOrEqualTo: backdrop.trailingAnchor, constant: -16),
            widthCons,

            stack.topAnchor.constraint(equalTo: card.topAnchor, constant: 18),
            stack.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -20),
            stack.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 20),
            stack.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -20),

            title.widthAnchor.constraint(lessThanOrEqualTo: stack.widthAnchor),
            detail.widthAnchor.constraint(equalTo: stack.widthAnchor),
            timerPill.widthAnchor.constraint(equalTo: stack.widthAnchor),
            btnRow.widthAnchor.constraint(equalTo: stack.widthAnchor),
        ])

        modalBackdropView = backdrop
        modalCardView = card
        modalBadgeView = badge
        modalBadgeDotView = badgeDot
        modalBadgeLabel = badgeLbl
        modalTitleLabel = title
        modalDetailLabel = detail
        modalTimerPillView = timerPill
        modalTimerDotView = timerDot
        modalTimerSpinnerView = timerSpinner
        modalTimerLabel = timerLbl
        modalPrimaryBtn = primary
        modalSecondaryBtn = secondary
    }

    private func buildDrawer() {
        let dismissBackdrop = PanelDismissBackdropView()
        dismissBackdrop.isHidden = true
        dismissBackdrop.translatesAutoresizingMaskIntoConstraints = false
        dismissBackdrop.shouldDismissAtWindowPoint = { [weak self] winPt in
            guard let self else { return false }
            let localPt = self.drawerView.convert(winPt, from: nil)
            let b = self.drawerView.bounds
            return hudShouldDismissPanelBackdropClick(
                isDrawerHidden: self.drawerView.isHidden,
                isDockedOutside: self.isDockedOutside,
                sameWindow: self.drawerView.window === self.panelDismissBackdrop.window,
                drawerBounds: ViewerWindowRect(
                    x: Double(b.minX),
                    y: Double(b.minY),
                    width: Double(b.width),
                    height: Double(b.height)
                ),
                localX: Double(localPt.x),
                localY: Double(localPt.y)
            )
        }
        dismissBackdrop.onDismiss = { [weak self] in
            self?.setPanelOpen(false)
        }
        overlayView.addSubview(dismissBackdrop)
        NSLayoutConstraint.activate([
            dismissBackdrop.topAnchor.constraint(equalTo: overlayView.topAnchor),
            dismissBackdrop.bottomAnchor.constraint(equalTo: overlayView.bottomAnchor),
            dismissBackdrop.leadingAnchor.constraint(equalTo: overlayView.leadingAnchor),
            dismissBackdrop.trailingAnchor.constraint(equalTo: overlayView.trailingAnchor),
        ])
        panelDismissBackdrop = dismissBackdrop

        let drawer = PanelRootView()
        drawer.wantsLayer = true
        drawer.layer?.cornerRadius = 18
        drawer.layer?.borderWidth = 1
        drawer.layer?.shadowColor = NSColor.black.cgColor
        drawer.layer?.shadowOpacity = 0.35
        drawer.layer?.shadowRadius = 16
        drawer.layer?.shadowOffset = NSSize(width: 0, height: -4)
        drawer.isHidden = true
        drawer.translatesAutoresizingMaskIntoConstraints = false

        let hdr = NSView()
        hdr.wantsLayer = true
        hdr.translatesAutoresizingMaskIntoConstraints = false

        let hdrDiv = HudUiFactory.makeDivider(palette: palette)

        let bannerBox = NSView()
        bannerBox.isHidden = true
        bannerBox.translatesAutoresizingMaskIntoConstraints = false

        let scroll = NSScrollView()
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.drawsBackground = false
        scroll.translatesAutoresizingMaskIntoConstraints = false

        let docHost = FlippedStackHostView()
        docHost.translatesAutoresizingMaskIntoConstraints = false
        let bodyStack = NSStackView()
        bodyStack.orientation = .vertical
        bodyStack.alignment = .leading
        bodyStack.spacing = 12
        bodyStack.translatesAutoresizingMaskIntoConstraints = false
        docHost.addSubview(bodyStack)
        scroll.documentView = docHost

        drawer.addSubview(hdr)
        drawer.addSubview(hdrDiv)
        drawer.addSubview(bannerBox)
        drawer.addSubview(scroll)
        overlayView.addSubview(drawer)

        let topCons = drawer.topAnchor.constraint(equalTo: overlayView.topAnchor, constant: 10)
        let trailingCons = drawer.trailingAnchor.constraint(equalTo: overlayView.trailingAnchor, constant: -10)
        let wCons = drawer.widthAnchor.constraint(equalToConstant: CGFloat(kHudDefaultControlPanelWidth))
        wCons.priority = NSLayoutConstraint.Priority(490)
        let hCons = drawer.heightAnchor.constraint(equalToConstant: 480)
        hCons.priority = NSLayoutConstraint.Priority(490)
        drawerTopConstraint = topCons
        drawerWidthConstraint = wCons
        drawerHeightConstraint = hCons
        drawerInternalConstraints = [topCons, trailingCons]

        let scrollToDiv = scroll.topAnchor.constraint(equalTo: hdrDiv.bottomAnchor, constant: 10)
        let scrollToBanner = scroll.topAnchor.constraint(equalTo: bannerBox.bottomAnchor, constant: 8)
        scrollToDiv.isActive = true
        scrollToBanner.isActive = false
        drawerScrollTopToHeaderCons = scrollToDiv
        drawerScrollTopToBannerCons = scrollToBanner

        NSLayoutConstraint.activate([
            topCons,
            trailingCons,
            wCons,
            hCons,

            hdr.topAnchor.constraint(equalTo: drawer.topAnchor),
            hdr.leadingAnchor.constraint(equalTo: drawer.leadingAnchor),
            hdr.trailingAnchor.constraint(equalTo: drawer.trailingAnchor),
            hdr.heightAnchor.constraint(equalToConstant: 56),

            hdrDiv.topAnchor.constraint(equalTo: hdr.bottomAnchor),
            hdrDiv.leadingAnchor.constraint(equalTo: drawer.leadingAnchor),
            hdrDiv.trailingAnchor.constraint(equalTo: drawer.trailingAnchor),

            bannerBox.topAnchor.constraint(equalTo: hdrDiv.bottomAnchor, constant: 8),
            bannerBox.leadingAnchor.constraint(equalTo: drawer.leadingAnchor, constant: 12),
            bannerBox.trailingAnchor.constraint(equalTo: drawer.trailingAnchor, constant: -12),

            scroll.bottomAnchor.constraint(equalTo: drawer.bottomAnchor, constant: -10),
            scroll.leadingAnchor.constraint(equalTo: drawer.leadingAnchor, constant: 12),
            scroll.trailingAnchor.constraint(equalTo: drawer.trailingAnchor, constant: -12),

            docHost.widthAnchor.constraint(equalTo: scroll.contentView.widthAnchor),
            bodyStack.topAnchor.constraint(equalTo: docHost.topAnchor, constant: 2),
            bodyStack.bottomAnchor.constraint(equalTo: docHost.bottomAnchor, constant: -6),
            bodyStack.leadingAnchor.constraint(equalTo: docHost.leadingAnchor),
            bodyStack.trailingAnchor.constraint(equalTo: docHost.trailingAnchor),
        ])

        drawerView = drawer
        drawerHeaderView = hdr
        drawerHeaderDivider = hdrDiv
        drawerBannerContainer = bannerBox
        drawerBodyScroll = scroll
        drawerBodyHost = docHost
        drawerBodyStack = bodyStack
    }

    private func applyToastPalette() {
        toastView.layer?.backgroundColor = palette.toastSurface.cgColor
        toastLabel.textColor = palette.textPrimary
        let dotColor: NSColor
        let borderColor: NSColor
        switch lastToastTone {
        case .warning:
            dotColor = palette.statusWarning
            borderColor = palette.statusWarning.withAlphaComponent(0.48)
        case .danger:
            dotColor = palette.statusDanger
            borderColor = palette.statusDanger.withAlphaComponent(0.48)
        case .info:
            dotColor = palette.toastInfoDot
            borderColor = palette.borderStrong.withAlphaComponent(0.70)
        }
        toastDotView.layer?.backgroundColor = dotColor.cgColor
        toastView.layer?.borderColor = borderColor.cgColor
    }

    private func applyPalette() {
        syncCapsuleAppearance()
        applyToastPalette()

        modalBackdropView.layer?.backgroundColor = NSColor.clear.cgColor
        modalCardView.layer?.backgroundColor = palette.modalSurface.cgColor
        modalCardView.layer?.borderColor = palette.panelBorder.cgColor
        modalTitleLabel.textColor = palette.textPrimary
        modalDetailLabel.textColor = palette.textSecondary
        modalTimerPillView.layer?.backgroundColor = palette.surfaceElevated.cgColor
        modalTimerPillView.layer?.borderColor = palette.hairlineBorder.cgColor
        modalTimerLabel.textColor = palette.textPrimary
        refreshModalUI()

        if let alertBackdrop = alertModalBackdropView, let alertCard = alertModalCardView {
            alertBackdrop.layer?.backgroundColor = palette.scrim.cgColor
            alertCard.layer?.backgroundColor = palette.panelSurface.cgColor
            alertCard.layer?.borderColor = palette.panelBorder.cgColor
        }

        drawerView.layer?.backgroundColor = palette.panelSurface.cgColor
        drawerView.layer?.borderColor = palette.panelBorder.cgColor
        drawerHeaderDivider.layer?.backgroundColor = palette.hairlineBorder.cgColor
        bottomNavBarView?.isLightTheme = palette.isLight
    }

    // MARK: - Capsule & Header Synchronization

    private var isMicFloatingSupersededOnCapsule: Bool {
        hudIsStreamSession(config) && config.supportsStreamMicrophone && config.showMicFloatingButton && !isViewOnly
    }

    private var isCompactControlOrb: Bool {
        true
    }

    private func syncCapsuleAppearance() {
        guard controlCapsule != nil else { return }
        let hovered = controlCapsule.isHovered

        capsuleOrbIcon.isHidden = false
        capsuleDotView.isHidden = true
        capsuleLabel.isHidden = true
        capsuleWidthConstraint?.constant = 42
        capsuleHeightConstraint?.constant = 42
        controlCapsule.layer?.cornerRadius = 21
        controlCapsule.layer?.backgroundColor = (hovered ? HudPalette.compactOrbFillHover : HudPalette.compactOrbFill).cgColor

        let isEnded: Bool
        if case .sessionEnded = modalState {
            isEnded = true
        } else {
            isEnded = false
        }
        let isWarn: Bool = !isEnded && (!telemetry.connected || modalState != .hidden || interceptTempBypassed || isAdaptingResolution)
        if isEnded {
            controlCapsule.layer?.borderColor = HudPalette.overlayDanger.withAlphaComponent(hovered ? 0.92 : 0.75).cgColor
            capsuleOrbIcon.tintColor = HudPalette.overlayDanger
        } else if isWarn {
            controlCapsule.layer?.borderColor = HudPalette.overlayWarning.withAlphaComponent(hovered ? 0.90 : 0.72).cgColor
            capsuleOrbIcon.tintColor = HudPalette.overlayWarning
        } else {
            controlCapsule.layer?.borderColor = (hovered ? HudPalette.compactOrbBorderHover : HudPalette.compactOrbBorder).cgColor
            capsuleOrbIcon.tintColor = HudPalette.overlayTextPrimary
        }

        if lastRenderedCompactOrb != true {
            lastRenderedCompactOrb = true
            updateCapsuleGeometry()
        }
        syncImeSwitchAppearance()
        syncMicFloatingAppearance()
    }

    private var shouldShowImeSwitchCapsule: Bool {
        let waitHidden: Bool
        if case .hidden = modalState {
            waitHidden = true
        } else {
            waitHidden = false
        }
        return config.isHostAndroid
            && remoteImeShown
            && telemetry.connected
            && !isViewOnly
            && !isPanelOpen
            && waitHidden
    }

    private func syncImeSwitchAppearance() {
        guard imeSwitchCapsule != nil else { return }
        let show = shouldShowImeSwitchCapsule
        imeSwitchCapsule.isHidden = !show
        syncBottomNavBar()
        guard show else { return }
        let hovered = imeSwitchCapsule.isHovered
        imeSwitchCapsule.layer?.backgroundColor = (hovered ? HudPalette.compactOrbFillHover : HudPalette.compactOrbFill).cgColor
        imeSwitchCapsule.layer?.borderColor = (hovered ? HudPalette.compactOrbBorderHover : HudPalette.compactOrbBorder).cgColor
        imeSwitchIcon?.tintColor = HudPalette.overlayTextPrimary
    }

    private var shouldShowMicFloatingCapsule: Bool {
        let waitHidden: Bool
        if case .hidden = modalState {
            waitHidden = true
        } else {
            waitHidden = false
        }
        return hudIsStreamSession(config)
            && config.supportsStreamMicrophone
            && config.showMicFloatingButton
            && telemetry.connected
            && !isViewOnly
            && !isPanelOpen
            && waitHidden
    }

    private func syncMicLevelTimer() {
        let needTimer = shouldShowMicFloatingCapsule && micState == .streaming
        if needTimer {
            if micLevelTimer == nil {
                let timer = Timer(timeInterval: 0.05, repeats: true) { [weak self] _ in
                    self?.tickMicLevelAnimation()
                }
                RunLoop.main.add(timer, forMode: .common)
                micLevelTimer = timer
            }
        } else {
            micLevelTimer?.invalidate()
            micLevelTimer = nil
            if micState != .streaming {
                micSmoothedLevel = 0.0
                micLastDrawnLevel = 0.0
            }
        }
    }

    private func tickMicLevelAnimation() {
        guard shouldShowMicFloatingCapsule, micState == .streaming else {
            syncMicLevelTimer()
            return
        }
        let raw = delegate?.hudQueryMicLevel() ?? 0.0
        let target = min(1.0, max(0.0, raw))
        let alpha: Float = (target > micSmoothedLevel) ? 0.65 : 0.25
        micSmoothedLevel += (target - micSmoothedLevel) * alpha
        if micSmoothedLevel < 0.015 && target < 0.015 {
            micSmoothedLevel = 0.0
        }
        if abs(micSmoothedLevel - micLastDrawnLevel) >= 0.008 || (micSmoothedLevel == 0.0 && micLastDrawnLevel > 0.0) {
            micLastDrawnLevel = micSmoothedLevel
            micFloatingCanvas?.level = CGFloat(micSmoothedLevel)
        }
    }

    private func syncMicFloatingAppearance() {
        guard micFloatingCapsule != nil, micFloatingCanvas != nil else { return }
        let show = shouldShowMicFloatingCapsule
        micFloatingCapsule.isHidden = !show
        syncMicLevelTimer()
        guard show else { return }
        micFloatingCanvas.isHovered = micFloatingCapsule.isHovered
        micFloatingCanvas.micState = micState
        micFloatingCanvas.level = (micState == .streaming) ? CGFloat(micSmoothedLevel) : 0.0
        micFloatingCanvas.needsDisplay = true
    }

    private func updateCapsuleGeometry() {
        let h = overlayView.bounds.height
        guard h > 80 else { return }
        let marginV: CGFloat = 8
        let capH = capsuleHeightConstraint?.constant ?? 42
        let span = max(1, h - capH - marginV * 2)
        let capTop = marginV + span * min(max(capsuleYFraction, 0), 1)
        capsuleTopConstraint?.constant = capTop
        let secondaryTop = CGFloat(
            hudComputeRightImeSwitchButtonTopOffset(
                containerHeight: Double(h),
                capsuleTop: Double(capTop),
                capsuleHeight: Double(capH),
                buttonSize: 42.0
            )
        )
        imeSwitchTopConstraint?.constant = secondaryTop
        micFloatingTopConstraint?.constant = secondaryTop
    }

    private func activeScreenVisibleFrame() -> NSRect? {
        let allScreens = NSScreen.screens
        let activeIndices = resolveActiveFloatingScreenIndices(displayNames: allScreens.map(\.localizedName))
        let allowedScreens = activeIndices.compactMap { idx -> NSScreen? in
            (idx >= 0 && idx < allScreens.count) ? allScreens[idx] : nil
        }
        let pool = allowedScreens.isEmpty ? allScreens : allowedScreens
        if let winScreen = overlayView.window?.screen, pool.contains(winScreen) {
            return winScreen.visibleFrame
        }
        if let keyScreen = NSScreen.main, pool.contains(keyScreen) {
            return keyScreen.visibleFrame
        }
        return pool.first?.visibleFrame
    }

    private func isPanelDockedOutsideRight() -> Bool {
        guard overlayView.window != nil else { return false }
        return hudShouldDockControlPanelOutsideRight(
            isAndroidHost: config.isHostAndroid,
            isFullscreen: isFullscreen,
            isFloating: false,
            containerWidth: Double(overlayView.bounds.width)
        )
    }

    private func currentDrawerTargetWidth() -> CGFloat {
        let cw = Double(overlayView.bounds.width)
        let outside = isPanelDockedOutsideRight()
        let workW = Double(activeScreenVisibleFrame()?.width ?? 0)
        return CGFloat(hudComputeControlPanelWidth(
            dockOutsideRight: outside,
            containerWidth: cw,
            availableWorkWidth: workW
        ))
    }

    private func ensureExternalDrawerPanel() -> (ControlDrawerPanel, NSView) {
        if let panel = externalDrawerPanel, let host = externalDrawerHostView {
            return (panel, host)
        }
        let panel = ControlDrawerPanel(
            contentRect: NSRect(x: 0, y: 0, width: 464, height: 524),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = false
        panel.collectionBehavior = [.moveToActiveSpace, .transient]
        panel.acceptsMouseMovedEvents = true
        panel.hidesOnDeactivate = false

        let host = NSView(frame: NSRect(x: 0, y: 0, width: 464, height: 524))
        host.wantsLayer = true
        host.layer?.masksToBounds = false
        host.autoresizingMask = [.width, .height]
        panel.contentView = host

        externalDrawerPanel = panel
        externalDrawerHostView = host
        return (panel, host)
    }

    private func detachExternalPanel() {
        if let panel = externalDrawerPanel {
            panel.parent?.removeChildWindow(panel)
            panel.orderOut(nil)
        }
        currentDockedPanelScreenRect = nil
    }

    private func attachDrawerToExternalPanel() {
        let (_, host) = ensureExternalDrawerPanel()
        if drawerView.superview !== host {
            NSLayoutConstraint.deactivate(drawerInternalConstraints)
            NSLayoutConstraint.deactivate(drawerExternalConstraints)
            drawerView.removeFromSuperview()
            host.addSubview(drawerView)
            let cx = drawerView.centerXAnchor.constraint(equalTo: host.centerXAnchor)
            let cy = drawerView.centerYAnchor.constraint(equalTo: host.centerYAnchor)
            drawerExternalConstraints = [cx, cy]
            NSLayoutConstraint.activate(drawerExternalConstraints)
            drawerWidthConstraint?.isActive = true
            drawerHeightConstraint?.isActive = true
        }
        isDockedOutside = true
    }

    private func attachDrawerToOverlay() {
        detachExternalPanel()
        if drawerView.superview !== overlayView {
            NSLayoutConstraint.deactivate(drawerExternalConstraints)
            NSLayoutConstraint.deactivate(drawerInternalConstraints)
            drawerView.removeFromSuperview()
            if panelDismissBackdrop != nil && panelDismissBackdrop.superview === overlayView {
                overlayView.addSubview(drawerView, positioned: .above, relativeTo: panelDismissBackdrop)
            } else {
                overlayView.addSubview(drawerView)
            }
            NSLayoutConstraint.activate(drawerInternalConstraints)
            drawerWidthConstraint?.isActive = true
            drawerHeightConstraint?.isActive = true
        }
        isDockedOutside = false
    }

    private func updateDrawerGeometry() {
        guard isPanelOpen || (panelAnimActive && panelAnimClosing) else { return }
        let cw = overlayView.bounds.width
        let ch = overlayView.bounds.height
        let outside = isPanelDockedOutsideRight()
        guard ch > 120, (outside || cw > 120) else { return }

        let targetW = currentDrawerTargetWidth()
        drawerWidthConstraint?.constant = targetW

        if outside {
            attachDrawerToExternalPanel()
        } else {
            attachDrawerToOverlay()
        }

        drawerView.layoutSubtreeIfNeeded()
        drawerBodyHost.layoutSubtreeIfNeeded()

        let visibleFrame = activeScreenVisibleFrame() ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let bodyFitH = drawerBodyStack.fittingSize.height + 10
        let bannerH: CGFloat = drawerBannerContainer.isHidden ? 0 : (drawerBannerContainer.fittingSize.height + 12)
        let maxPanelH = outside
            ? max(260, visibleFrame.height - 20)
            : max(220, ch - 20)
        let desiredH = min(max(240, 56 + 1 + bannerH + bodyFitH + 18), maxPanelH)
        drawerHeightConstraint?.constant = desiredH

        if outside, let parentWin = overlayView.window {
            let winFrame = parentWin.frame
            let overlayScreen = parentWin.convertToScreen(overlayView.convert(overlayView.bounds, to: nil))
            let capH = Double(capsuleHeightConstraint?.constant ?? 42)
            let rect = hudComputeRightDockedPanelFrame(
                anchorMaxX: Double(winFrame.maxX),
                clientMinY: Double(overlayScreen.minY),
                clientMaxY: Double(overlayScreen.maxY),
                visibleMinX: Double(visibleFrame.minX),
                visibleMinY: Double(visibleFrame.minY),
                visibleW: Double(visibleFrame.width),
                visibleH: Double(visibleFrame.height),
                panelW: Double(targetW),
                panelH: Double(desiredH),
                capsuleH: capH,
                yFraction: Double(capsuleYFraction)
            )
            let panelRect = NSRect(x: rect.x, y: rect.y, width: rect.width, height: rect.height)
            currentDockedPanelScreenRect = panelRect

            let (panel, _) = ensureExternalDrawerPanel()
            let paddedRect = panelRect.insetBy(dx: -externalDrawerAnimPad, dy: -externalDrawerAnimPad)
            panel.setFrame(paddedRect, display: true)
            if panel.parent !== parentWin {
                panel.parent?.removeChildWindow(panel)
                parentWin.addChildWindow(panel, ordered: .above)
            }
            if !panel.isVisible {
                panel.orderFront(nil)
            }
            externalDrawerHostView?.layoutSubtreeIfNeeded()
        } else {
            let capH = Double(capsuleHeightConstraint?.constant ?? 42)
            let topOffset = hudComputeAnchoredPanelTopOffset(
                containerHeight: Double(ch),
                panelHeight: Double(desiredH),
                capsuleHeight: capH,
                yFraction: Double(capsuleYFraction)
            )
            drawerTopConstraint?.constant = CGFloat(topOffset)
        }
    }

    private func rebuildDrawerChrome() {
        for sub in drawerHeaderView.subviews {
            sub.removeFromSuperview()
        }
        for sub in drawerBannerContainer.subviews {
            sub.removeFromSuperview()
        }
        homeHeaderSubtitleLabel = nil
        homeHeaderDotView = nil

        let closeBtn = CallbackButton.make(title: "收起", palette: palette, variant: .text, fontSize: 12.5, cornerRadius: 8, minHeight: 28) { [weak self] in
            self?.setPanelOpen(false)
        }
        drawerHeaderView.addSubview(closeBtn)

        if activeTab == .home {
            let dot = NSView()
            dot.wantsLayer = true
            dot.layer?.cornerRadius = 4
            dot.layer?.backgroundColor = (telemetry.connected ? palette.statusSuccess : palette.statusWarning).cgColor
            dot.translatesAutoresizingMaskIntoConstraints = false

            let hostTitle = config.profileName.isEmpty ? (config.host.isEmpty ? "控制面板" : config.host) : config.profileName
            let titleLbl = HudUiFactory.makeLabel(hostTitle, size: 14, weight: .semibold, color: palette.textPrimary)

            let codecText = hudResolveCodecLabel(cfg: config, telemetry: telemetry)
            let codecBadge = makeCodecBadge(codecText)

            var headerViews: [NSView] = [dot, titleLbl, codecBadge]
            if micState == .streaming {
                headerViews.append(makeCodecBadge("麦克风开启", textColor: palette.statusWarning))
            }
            let titleRow = NSStackView(views: headerViews)
            titleRow.orientation = .horizontal
            titleRow.alignment = .centerY
            titleRow.spacing = 6
            titleRow.translatesAutoresizingMaskIntoConstraints = false

            let subLbl = HudUiFactory.makeLabel("", size: 11.5, weight: .regular, color: palette.textSecondary)

            let leftCol = NSStackView(views: [titleRow, subLbl])
            leftCol.orientation = .vertical
            leftCol.alignment = .leading
            leftCol.spacing = 2
            leftCol.translatesAutoresizingMaskIntoConstraints = false

            drawerHeaderView.addSubview(leftCol)
            NSLayoutConstraint.activate([
                dot.widthAnchor.constraint(equalToConstant: 8),
                dot.heightAnchor.constraint(equalToConstant: 8),

                leftCol.leadingAnchor.constraint(equalTo: drawerHeaderView.leadingAnchor, constant: 14),
                leftCol.centerYAnchor.constraint(equalTo: drawerHeaderView.centerYAnchor),
                leftCol.trailingAnchor.constraint(lessThanOrEqualTo: closeBtn.leadingAnchor, constant: -8),

                closeBtn.trailingAnchor.constraint(equalTo: drawerHeaderView.trailingAnchor, constant: -10),
                closeBtn.centerYAnchor.constraint(equalTo: drawerHeaderView.centerYAnchor),
            ])
            homeHeaderDotView = dot
            homeHeaderSubtitleLabel = subLbl
            updateLiveHomeChrome()
        } else {
            let backBtn = HudBackButtonView(palette: palette) { [weak self] in
                self?.navigateTo(.home)
            }
            let titleLbl = HudUiFactory.makeLabel(activeTab.title, size: 14, weight: .semibold, color: palette.textPrimary)
            titleLbl.alignment = .center

            drawerHeaderView.addSubview(backBtn)
            drawerHeaderView.addSubview(titleLbl)

            NSLayoutConstraint.activate([
                backBtn.leadingAnchor.constraint(equalTo: drawerHeaderView.leadingAnchor, constant: 8),
                backBtn.centerYAnchor.constraint(equalTo: drawerHeaderView.centerYAnchor),

                titleLbl.centerXAnchor.constraint(equalTo: drawerHeaderView.centerXAnchor),
                titleLbl.centerYAnchor.constraint(equalTo: drawerHeaderView.centerYAnchor),
                titleLbl.leadingAnchor.constraint(greaterThanOrEqualTo: backBtn.trailingAnchor, constant: 6),
                titleLbl.trailingAnchor.constraint(lessThanOrEqualTo: closeBtn.leadingAnchor, constant: -6),

                closeBtn.trailingAnchor.constraint(equalTo: drawerHeaderView.trailingAnchor, constant: -10),
                closeBtn.centerYAnchor.constraint(equalTo: drawerHeaderView.centerYAnchor),
            ])
        }

        let showBanner = hudShouldShowSubpageStatusBanner(
            activePage: activeTab.rawValue,
            statusNotice: statusNotice,
            isAdaptingResolution: isAdaptingResolution,
            isTempSuspended: interceptTempBypassed
        )
        if showBanner, !statusNotice.isEmpty {
            let tone = hudClassifyStatusNoticeTone(
                statusNotice,
                isAdaptingResolution: isAdaptingResolution,
                isTempSuspended: interceptTempBypassed
            )
            let bannerCard = makeStatusBanner(text: statusNotice, tone: tone)
            drawerBannerContainer.addSubview(bannerCard)
            NSLayoutConstraint.activate([
                bannerCard.topAnchor.constraint(equalTo: drawerBannerContainer.topAnchor),
                bannerCard.bottomAnchor.constraint(equalTo: drawerBannerContainer.bottomAnchor),
                bannerCard.leadingAnchor.constraint(equalTo: drawerBannerContainer.leadingAnchor),
                bannerCard.trailingAnchor.constraint(equalTo: drawerBannerContainer.trailingAnchor),
            ])
            drawerBannerContainer.isHidden = false
            drawerScrollTopToHeaderCons?.isActive = false
            drawerScrollTopToBannerCons?.isActive = true
        } else {
            drawerBannerContainer.isHidden = true
            drawerScrollTopToBannerCons?.isActive = false
            drawerScrollTopToHeaderCons?.isActive = true
        }
    }

    private func makeCodecBadge(_ text: String, textColor: NSColor? = nil) -> NSView {
        let box = NSView()
        box.wantsLayer = true
        box.layer?.backgroundColor = palette.surfaceElevated.cgColor
        box.layer?.borderColor = palette.hairlineBorder.cgColor
        box.layer?.borderWidth = 0.5
        box.layer?.cornerRadius = 6
        box.translatesAutoresizingMaskIntoConstraints = false

        let lbl = HudUiFactory.makeLabel(text, size: 10.5, weight: .medium, color: textColor ?? palette.textSecondary)
        box.addSubview(lbl)
        NSLayoutConstraint.activate([
            lbl.topAnchor.constraint(equalTo: box.topAnchor, constant: 2),
            lbl.bottomAnchor.constraint(equalTo: box.bottomAnchor, constant: -2),
            lbl.leadingAnchor.constraint(equalTo: box.leadingAnchor, constant: 6),
            lbl.trailingAnchor.constraint(equalTo: box.trailingAnchor, constant: -6),
        ])
        return box
    }

    private func makeStatusBanner(text: String, tone: HudNoticeTone) -> NSView {
        let bg: NSColor
        let border: NSColor
        let dotColor: NSColor
        let textColor: NSColor
        switch tone {
        case .warning:
            bg = palette.warnCardBg
            border = palette.warnCardBorder
            dotColor = palette.statusWarning
            textColor = palette.statusWarning
        case .danger:
            bg = palette.dangerCardBg
            border = palette.dangerCardBorder
            dotColor = palette.statusDanger
            textColor = palette.statusDanger
        case .info:
            bg = palette.surfaceElevated
            border = palette.borderStrong
            dotColor = palette.accentPrimary
            textColor = palette.textPrimary
        }

        let card = NSView()
        card.wantsLayer = true
        card.layer?.backgroundColor = bg.cgColor
        card.layer?.borderColor = border.cgColor
        card.layer?.borderWidth = 1
        card.layer?.cornerRadius = 10
        card.translatesAutoresizingMaskIntoConstraints = false

        let dot = NSView()
        dot.wantsLayer = true
        dot.layer?.cornerRadius = 3
        dot.layer?.backgroundColor = dotColor.cgColor
        dot.translatesAutoresizingMaskIntoConstraints = false

        let lbl = HudUiFactory.makeWrappingLabel(text, size: 11.5, weight: .medium, color: textColor)

        card.addSubview(dot)
        card.addSubview(lbl)
        NSLayoutConstraint.activate([
            dot.widthAnchor.constraint(equalToConstant: 6),
            dot.heightAnchor.constraint(equalToConstant: 6),
            dot.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 11),
            dot.centerYAnchor.constraint(equalTo: card.centerYAnchor),

            lbl.topAnchor.constraint(equalTo: card.topAnchor, constant: 8),
            lbl.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -8),
            lbl.leadingAnchor.constraint(equalTo: dot.trailingAnchor, constant: 7),
            lbl.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -11),
        ])
        return card
    }

    // MARK: - 1Hz Refresh & Transparent Network HUD Rendering

    private func refreshTelemetryUI() {
        let elapsedSec = Int(max(0, Date().timeIntervalSince1970 - startedTimestampSec))
        let showNet = showStatsHud && telemetry.connected && modalState == .hidden
        netHudView.isHidden = !showNet
        if showNet {
            let lines = hudBuildNetworkLines(
                cfg: config,
                telemetry: telemetry,
                actualW: currentActualWidth,
                actualH: currentActualHeight,
                elapsedSeconds: elapsedSec,
                networkLabel: localNetworkLabel,
                isTempSuspended: interceptTempBypassed,
                isAdaptingResolution: isAdaptingResolution,
                statusNotice: statusNotice
            )
            netHudView.lines = lines
        }

        syncCapsuleAppearance()
    }

    private func updateLiveHomeChrome() {
        homeHeaderDotView?.layer?.backgroundColor = (telemetry.connected ? palette.statusSuccess : palette.statusWarning).cgColor
        guard let sub = homeHeaderSubtitleLabel else { return }

        let subText: String
        let subColor: NSColor
        if !statusNotice.isEmpty {
            subText = statusNotice
            let tone = hudClassifyStatusNoticeTone(
                statusNotice,
                isAdaptingResolution: isAdaptingResolution,
                isTempSuspended: interceptTempBypassed
            )
            switch tone {
            case .warning: subColor = palette.statusWarning
            case .danger: subColor = palette.statusDanger
            case .info: subColor = palette.textSecondary
            }
        } else {
            let modeTxt = telemetry.modeLabel.isEmpty
                ? hudResolveTransportModeLabel(cfg: config, telemetry: telemetry)
                : telemetry.modeLabel
            var line = "\(modeTxt) · \(currentActualWidth)×\(currentActualHeight)"
            if interceptTempBypassed {
                line += " · 拦截暂停"
                subColor = palette.statusWarning
            } else if isAdaptingResolution {
                subColor = palette.statusWarning
            } else {
                subColor = palette.textSecondary
            }
            subText = line
        }
        sub.stringValue = subText
        sub.textColor = subColor
    }

    private func refreshModalUI() {
        guard modalBackdropView != nil else { return }
        if case .hidden = modalState {
            modalBackdropView.isHidden = true
            modalTimerSpinnerView?.setAnimating(false)
            return
        }
        if isPanelOpen || alertModalBackdropView != nil {
            modalBackdropView.isHidden = true
            modalTimerSpinnerView?.setAnimating(false)
            return
        }

        modalBackdropView.isHidden = false
        let pres = hudBuildWaitModalPresentation(
            state: modalState,
            profileName: config.profileName,
            waitSeconds: currentWaitSeconds(),
            retryFeedback: modalRetryFeedback,
            isAdaptingResolution: isAdaptingResolution,
            isTempSuspended: interceptTempBypassed
        )

        let accentColor: NSColor
        let badgeBg: NSColor
        let badgeBorder: NSColor
        switch pres.tone {
        case .connecting:
            accentColor = palette.accentPrimary
            badgeBg = palette.waitConnectingBadgeBg
            badgeBorder = palette.waitConnectingBadgeBd
        case .warning:
            accentColor = palette.statusWarning
            badgeBg = palette.warnCardBg
            badgeBorder = palette.warnCardBorder
        case .danger:
            accentColor = palette.statusDanger
            badgeBg = palette.dangerCardBg
            badgeBorder = palette.dangerCardBorder
        }

        modalBadgeView.layer?.backgroundColor = badgeBg.cgColor
        modalBadgeView.layer?.borderColor = badgeBorder.cgColor
        modalBadgeDotView.layer?.backgroundColor = accentColor.cgColor
        modalBadgeLabel.stringValue = pres.badgeText
        modalBadgeLabel.textColor = accentColor

        modalTitleLabel.stringValue = pres.titleText
        modalTitleLabel.textColor = palette.textPrimary
        modalDetailLabel.stringValue = pres.subtitleText
        modalDetailLabel.textColor = palette.textSecondary

        let isEnded: Bool
        if case .sessionEnded = modalState {
            isEnded = true
        } else {
            isEnded = false
        }
        modalTimerPillView.layer?.backgroundColor = palette.surfaceElevated.cgColor
        modalTimerPillView.layer?.borderColor = palette.hairlineBorder.cgColor
        modalTimerDotView.layer?.backgroundColor = accentColor.cgColor
        modalTimerDotView.isHidden = !isEnded
        modalTimerSpinnerView.isHidden = isEnded
        modalTimerSpinnerView.tintColor = accentColor
        modalTimerSpinnerView.setAnimating(!isEnded)
        modalTimerLabelToDotConstraint?.isActive = isEnded
        modalTimerLabelToSpinnerConstraint?.isActive = !isEnded
        modalTimerLabel.stringValue = pres.statusPillText
        modalTimerLabel.textColor = palette.textPrimary

        modalSecondaryBtn.isHidden = false
        modalSecondaryBtn.updateAppearance(
            title: pres.secondaryButtonTitle,
            variant: pres.secondaryButtonIsDanger ? .danger : .neutralOutline,
            palette: palette
        )
        let showPrimary = !pres.primaryButtonTitle.isEmpty
        modalPrimaryBtn.isHidden = !showPrimary
        if showPrimary {
            modalPrimaryBtn.updateAppearance(
                title: pres.primaryButtonTitle,
                variant: .primaryFill,
                palette: palette
            )
        }
    }

    private func startElapsedTimer() {
        elapsedTimer?.invalidate()
        elapsedTimer = Timer.scheduledTimer(withTimeInterval: 1.0, repeats: true) { [weak self] _ in
            guard let self else { return }
            self.refreshTelemetryUI()
            if self.modalState != .hidden && !self.isPanelOpen {
                self.refreshModalUI()
            }
            if self.isPanelOpen && self.activeTab == .network {
                self.updateLiveNetworkMetrics()
            }
        }
    }

    // MARK: - Derived Viewport / Helpers

    private var currentActualWidth: Int {
        telemetry.streamWidth > 0 ? telemetry.streamWidth : (config.width > 0 ? config.width : 1920)
    }

    private var currentActualHeight: Int {
        telemetry.streamHeight > 0 ? telemetry.streamHeight : (config.height > 0 ? config.height : 1080)
    }

    private var isPortraitMode: Bool {
        if currentActualWidth > 0 && currentActualHeight > 0 {
            return currentActualHeight > currentActualWidth
        }
        return config.width > 0 && config.height > config.width
    }

    // MARK: - Page Content Builders (Home + 5 Subpages)

    private func currentDrawerCardInnerWidth(cardPadX: CGFloat) -> CGFloat {
        let drawerW = currentDrawerTargetWidth()
        return max(240, drawerW - 24 - cardPadX * 2)
    }

    private func rebuildCurrentTabBody(preserveScroll: Bool = true) {
        let savedOriginY = drawerBodyScroll.contentView.bounds.origin.y
        liveBitrateValueLabel = nil
        liveAudioVolumeValueLabel = nil
        liveMetricValueLabels.removeAll()
        liveMetricDetailLabels.removeAll()
        liveRouteRowViews.removeAll()
        liveProtocolNavRow = nil
        liveNetworkPendingBar = nil
        liveNetworkBlockerLabel = nil
        liveNetworkApplyBtn = nil
        livePortForwardNavRow = nil
        livePortForwardStatusLabels.removeAll()

        for view in drawerBodyStack.arrangedSubviews {
            drawerBodyStack.removeArrangedSubview(view)
            view.removeFromSuperview()
        }

        switch activeTab {
        case .home: buildHomePage()
        case .display: buildDisplayPage()
        case .security: buildSecurityPage()
        case .network: buildNetworkPage()
        case .p2p: buildP2PPage()
        case .audio: buildAudioPage()
        case .more: buildMorePage()
        case .input: buildInputPage()
        }

        updateDrawerGeometry()
        drawerBodyScroll.layoutSubtreeIfNeeded()
        let clipView = drawerBodyScroll.contentView
        let docH = drawerBodyHost.bounds.height
        let clipH = clipView.bounds.height
        let maxY = max(0, docH - clipH)
        let targetY = preserveScroll ? min(max(0, savedOriginY), maxY) : 0
        clipView.setBoundsOrigin(NSPoint(x: 0, y: targetY))
        drawerBodyScroll.reflectScrolledClipView(clipView)
    }

    private func addSectionTitle(_ title: String) {
        let lbl = HudUiFactory.makeLabel(title, size: 12.5, weight: .semibold, color: palette.textSecondary)
        drawerBodyStack.addArrangedSubview(lbl)
    }

    private func addCard(
        elevated: Bool = false,
        cornerRadius: CGFloat = 12,
        paddingH: CGFloat = 12,
        paddingV: CGFloat = 4,
        spacing: CGFloat = 0,
        buildContent: (NSStackView) -> Void
    ) {
        let card = HudUiFactory.makeCardContainer(palette: palette, elevated: elevated, cornerRadius: cornerRadius)
        let stack = NSStackView()
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = spacing
        stack.translatesAutoresizingMaskIntoConstraints = false

        buildContent(stack)
        card.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.topAnchor.constraint(equalTo: card.topAnchor, constant: paddingV),
            stack.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -paddingV),
            stack.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: paddingH),
            stack.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -paddingH),
        ])
        drawerBodyStack.addArrangedSubview(card)
        card.widthAnchor.constraint(equalTo: drawerBodyStack.widthAnchor).isActive = true
    }

    private func addDividedRows(_ rows: [NSView], into stack: NSStackView) {
        for (idx, row) in rows.enumerated() {
            if idx > 0 {
                let div = HudUiFactory.makeDivider(palette: palette)
                stack.addArrangedSubview(div)
                div.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            }
            stack.addArrangedSubview(row)
            row.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        }
    }

    private func navigateTo(_ page: HudTab) {
        activeTab = page
        heroRowScrollX = 0
        expandResPicker = false
        expandScalePicker = false
        expandLinuxScaleModePicker = false
        expandProtocolConfig = false
        rebuildDrawerChrome()
        rebuildCurrentTabBody(preserveScroll: false)
    }

    // MARK: - PAGE 0: HOME

    private func buildHomePage() {
        let isStream = hudIsStreamSession(config)
        heroTileOrder = hudMergeHeroTileOrder(heroTileOrder)

        var baseTiles: [String: HudHeroTileButton] = [
            "disconnect": HudHeroTileButton(tileKey: "disconnect", title: "退出远控", icon: .power, palette: palette, danger: true) { [weak self] in
                self?.delegate?.hudDidRequestDisconnect()
            },
            "fullscreen": HudHeroTileButton(
                tileKey: "fullscreen",
                title: isFullscreen ? "退出全屏" : "全屏模式",
                icon: .fullscreen,
                palette: palette,
                selected: isFullscreen
            ) { [weak self] in
                self?.delegate?.hudDidRequestToggleFullscreen()
            },
            "viewOnly": HudHeroTileButton(
                tileKey: "viewOnly",
                title: "仅观看",
                icon: .viewOnly,
                palette: palette,
                selected: isViewOnly
            ) { [weak self] in
                self?.delegate?.hudDidRequestToggleViewOnly()
            },
            "floating": HudHeroTileButton(tileKey: "floating", title: "悬浮小窗", icon: .pip, palette: palette) { [weak self] in
                self?.setPanelOpen(false)
                self?.delegate?.hudDidRequestEnterFloatingPip()
            },
            "rotate": HudHeroTileButton(tileKey: "rotate", title: "旋转屏幕", icon: .rotateScreen, palette: palette, selected: isPortraitMode) { [weak self] in
                self?.delegate?.hudDidRequestRotateResolution()
            },
        ]
        if isStream {
            baseTiles["audio"] = HudHeroTileButton(
                tileKey: "audio",
                title: config.redirectAudio ? "声音开启" : "已静音",
                icon: config.redirectAudio ? .audioOn : .audioOff,
                palette: palette,
                selected: config.redirectAudio
            ) { [weak self] in
                guard let self else { return }
                self.config.redirectAudio.toggle()
                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                self.rebuildCurrentTabBody()
            }
        } else {
            baseTiles["reconnect"] = HudHeroTileButton(tileKey: "reconnect", title: "重新连接", icon: .reconnect, palette: palette) { [weak self] in
                self?.delegate?.hudDidRequestRetryReconnect()
            }
        }

        let tiles: [HudHeroTileButton] = heroTileOrder.compactMap { baseTiles[$0] }

        let tileSpacing: CGFloat = 6
        let tileW = CGFloat(hudComputePanelQuickTileWidth(
            availableWidth: Double(currentDrawerCardInnerWidth(cardPadX: 0)),
            tileCount: tiles.count,
            spacing: Double(tileSpacing)
        ))
        let heroRow = HudHeroTileRowView(
            tiles: tiles,
            tileWidth: tileW,
            spacing: tileSpacing,
            tileHeight: 62,
            palette: palette,
            initialScrollX: heroRowScrollX,
            onTileSwap: { [weak self] movingKey, targetKey in
                guard let self else { return }
                self.heroTileOrder = hudReorderHeroFullOrderByVisibleSwap(
                    fullOrder: self.heroTileOrder,
                    movingKey: movingKey,
                    targetKey: targetKey
                )
            },
            onReorderFinished: { [weak self] changed in
                guard let self, changed else { return }
                UserDefaults.standard.set(hudFormatHeroTileOrder(self.heroTileOrder), forKey: kHudHeroTileOrderDefaultsKey)
            }
        ) { [weak self] nextX in
            self?.heroRowScrollX = nextX
        }
        drawerBodyStack.addArrangedSubview(heroRow)
        heroRow.widthAnchor.constraint(equalTo: drawerBodyStack.widthAnchor).isActive = true

        // Quick System / Clipboard Action Chips Card
        addCard(paddingH: 10, paddingV: 10, spacing: 6) { stack in
            if config.isHostAndroid {
                let topRow = NSStackView()
                topRow.orientation = .horizontal
                topRow.distribution = .fillEqually
                topRow.spacing = 6
                topRow.translatesAutoresizingMaskIntoConstraints = false

                let backBtn = CallbackButton.pill("返回", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                    self?.delegate?.hudDidRequestSpecialAction(SpecialAction.androidBack)
                }
                let homeBtn = CallbackButton.pill("主页", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                    self?.delegate?.hudDidRequestSpecialAction(SpecialAction.androidHome)
                }
                let recentsBtn = CallbackButton.pill("多任务", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                    self?.delegate?.hudDidRequestSpecialAction(SpecialAction.androidRecents)
                }
                [backBtn, homeBtn, recentsBtn].forEach {
                    $0.isEnabled = !isViewOnly
                    topRow.addArrangedSubview($0)
                }
                stack.addArrangedSubview(topRow)
                topRow.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

                let botRow = NSStackView()
                botRow.orientation = .horizontal
                botRow.distribution = .fillEqually
                botRow.spacing = 6
                botRow.translatesAutoresizingMaskIntoConstraints = false

                let lockBtn = CallbackButton.pill("锁屏", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                    self?.delegate?.hudDidRequestSpecialAction(SpecialAction.androidLockScreen)
                }
                lockBtn.isEnabled = !isViewOnly
                let clipBtn = CallbackButton.pill("同步剪贴板", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                    self?.delegate?.hudDidRequestSyncClipboard()
                    self?.showToast("已同步本地剪贴板到远程设备")
                    self?.setTransientStatusNotice("已同步本地剪贴板到远程设备", duration: 4.0)
                }
                [lockBtn, clipBtn].forEach { botRow.addArrangedSubview($0) }
                stack.addArrangedSubview(botRow)
                botRow.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            } else {
                let row = NSStackView()
                row.orientation = .horizontal
                row.spacing = 6
                row.translatesAutoresizingMaskIntoConstraints = false

                if config.isHostDarwin {
                    let cmdBtn = CallbackButton.pill("Cmd 键", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                        self?.delegate?.hudDidRequestSpecialAction(SpecialAction.winTap)
                    }
                    let tabBtn = CallbackButton.pill("Cmd+Tab", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                        self?.delegate?.hudDidRequestDarwinAppSwitch()
                    }
                    let spotBtn = CallbackButton.pill("聚焦搜索", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                        self?.delegate?.hudDidRequestDarwinSpotlight()
                    }
                    [cmdBtn, tabBtn, spotBtn].forEach { $0.isEnabled = !isViewOnly }
                    let clipBtn = CallbackButton.pill("同步剪贴板", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                        self?.delegate?.hudDidRequestSyncClipboard()
                        self?.showToast("已同步本地剪贴板到远程主机")
                        self?.setTransientStatusNotice("已同步本地剪贴板到远程主机", duration: 4.0)
                    }
                    row.distribution = .fillProportionally
                    [cmdBtn, tabBtn, spotBtn, clipBtn].forEach {
                        $0.setContentHuggingPriority(.defaultLow, for: .horizontal)
                        row.addArrangedSubview($0)
                    }
                } else {
                    let winBtn = CallbackButton.pill(config.isHostLinux ? "Super 键" : "Win 键", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                        self?.delegate?.hudDidRequestSpecialAction(SpecialAction.winTap)
                    }
                    let cadBtn = CallbackButton.pill("Ctrl+Alt+Del", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                        self?.delegate?.hudDidRequestSpecialAction(SpecialAction.ctrlAltDel)
                    }
                    [winBtn, cadBtn].forEach { $0.isEnabled = !isViewOnly }
                    let clipBtn = CallbackButton.pill("同步剪贴板", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 32) { [weak self] in
                        self?.delegate?.hudDidRequestSyncClipboard()
                        self?.showToast("已同步本地剪贴板到远程主机")
                        self?.setTransientStatusNotice("已同步本地剪贴板到远程主机", duration: 4.0)
                    }
                    row.distribution = .fill
                    [winBtn, cadBtn, clipBtn].forEach { row.addArrangedSubview($0) }
                    cadBtn.widthAnchor.constraint(equalTo: winBtn.widthAnchor, multiplier: 1.25 / 0.90).isActive = true
                    clipBtn.widthAnchor.constraint(equalTo: winBtn.widthAnchor, multiplier: 1.05 / 0.90).isActive = true
                }
                stack.addArrangedSubview(row)
                row.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            }
        }

        if config.isHostAndroid {
            addCard(paddingH: 12, paddingV: 4) { stack in
                let keepRow = HudUiFactory.makeToggleRow(
                    title: "保持被控端解锁",
                    subtitle: "防止被控端自动熄屏锁定",
                    isOn: androidKeepUnlocked,
                    palette: palette
                ) { [weak self] on in
                    guard let self else { return }
                    self.androidKeepUnlocked = on
                    self.config.androidKeepUnlocked = on
                    self.delegate?.hudDidRequestSpecialAction(
                        on ? SpecialAction.androidKeepUnlockedOn : SpecialAction.androidKeepUnlockedOff
                    )
                }
                let dimRow = HudUiFactory.makeToggleRow(
                    title: "降低被控端亮度",
                    subtitle: "将被控端的屏幕显示亮度调到最低",
                    isOn: androidDimScreen,
                    palette: palette
                ) { [weak self] on in
                    guard let self else { return }
                    self.androidDimScreen = on
                    self.config.androidDimScreen = on
                    self.delegate?.hudDidRequestSpecialAction(
                        on ? SpecialAction.androidDimScreenOn : SpecialAction.androidDimScreenOff
                    )
                }
                let bottomNavRow = HudUiFactory.makeToggleRow(
                    title: "底部导航按钮",
                    subtitle: "在画面底部显示安卓导航按钮",
                    isOn: androidBottomNav,
                    palette: palette
                ) { [weak self] on in
                    guard let self else { return }
                    self.androidBottomNav = on
                    self.config.androidBottomNav = on
                    self.delegate?.hudDidToggleAndroidBottomNav(on)
                    self.syncBottomNavBar()
                }
                addDividedRows([keepRow, dimRow, bottomNavRow], into: stack)
            }
        }

        // Category Navigation Rows Card using shared Windows/Android vector icons
        addCard(paddingH: 10, paddingV: 2) { stack in
            var rows: [NSView] = [
                HudNavRowView(title: "显示与画质", icon: .navDisplay, palette: palette) { [weak self] in
                    self?.navigateTo(.display)
                },
                HudNavRowView(title: "键鼠与触控", icon: .navInput, palette: palette) { [weak self] in
                    self?.navigateTo(.input)
                },
                HudNavRowView(title: "安全与隐私", icon: .navSecurity, palette: palette) { [weak self] in
                    self?.navigateTo(.security)
                },
                HudNavRowView(title: "网络与线路", icon: .navNetwork, palette: palette) { [weak self] in
                    self?.navigateTo(.network)
                },
            ]
            if config.transportMode != "DIRECT_TCP" {
                rows.append(
                    HudNavRowView(title: "文件传输", icon: .navFiles, palette: palette) { [weak self] in
                        self?.setPanelOpen(false)
                        self?.delegate?.hudDidRequestOpenFileTransfer()
                    }
                )
            }
            rows.append(
                HudNavRowView(title: "P2P 设置", icon: .navP2P, palette: palette) { [weak self] in
                    self?.navigateTo(.p2p)
                }
            )
            rows.append(
                HudNavRowView(title: "声音设置", icon: .navAudio, palette: palette) { [weak self] in
                    self?.navigateTo(.audio)
                }
            )
            rows.append(
                HudNavRowView(title: "更多设置", icon: .navMore, palette: palette) { [weak self] in
                    self?.navigateTo(.more)
                }
            )
            addDividedRows(rows, into: stack)
        }
    }

    // MARK: - PAGE 1: 显示与画质

    private func buildDisplayPage() {
        let isStream = hudIsStreamSession(config)

        if isStream && !config.isHostAndroid {
            addCard(paddingH: 12, paddingV: 4) { stack in
                let vddRow = HudUiFactory.makeToggleRow(
                    title: "虚拟屏模式",
                    subtitle: config.isHostLinux
                        ? "通过 Mutter RecordVirtual / XRandR 匹配本机分辨率"
                        : "创建虚拟屏以 1:1 匹配本机分辨率",
                    isOn: config.useVirtualDisplay,
                    palette: palette
                ) { [weak self] on in
                    guard let self else { return }
                    self.config.useVirtualDisplay = on
                    if on {
                        self.config.selectedDisplayId = "vdd"
                    } else {
                        self.config.privacyScreen = false
                        if self.config.selectedDisplayId == "vdd" {
                            self.config.selectedDisplayId = ""
                        }
                    }
                    self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                    self.rebuildCurrentTabBody()
                }
                addDividedRows([vddRow], into: stack)
            }
        }

        let activeHostDisplay: HostDisplayDescriptorPayload?
        if isStream && !config.isHostAndroid && !displayList.displays.isEmpty {
            let wantId = !displayList.activeDisplayId.isEmpty ? displayList.activeDisplayId : config.selectedDisplayId
            activeHostDisplay = displayList.displays.first(where: { $0.id == wantId }) ?? displayList.displays.first
        } else {
            activeHostDisplay = nil
        }
        let editingPhysicalDisplay = isStream
            && !config.isHostAndroid
            && !(config.useVirtualDisplay && config.privacyScreen)
            && (activeHostDisplay?.isVirtual == false)

        if isStream && !config.isHostAndroid && !displayList.displays.isEmpty {
            addSectionTitle("显示器")
            addCard(paddingH: 12, paddingV: 10, spacing: 8) { stack in
                let buttons = displayList.displays.map { disp in
                    var title = disp.name
                    if disp.isPrimary { title += " (主)" }
                    if disp.width > 0 && disp.height > 0 {
                        title += " · \(disp.width)×\(disp.height)"
                    }
                    let selected = (disp.id == activeHostDisplay?.id)
                    return CallbackButton.pill(
                        title,
                        palette: palette,
                        selected: selected,
                        fontSize: 11.5,
                        minHeight: 30
                    ) { [weak self] in
                        guard let self, !selected else { return }
                        self.config.selectedDisplayId = disp.id
                        self.displayList = DisplayListMessage(activeDisplayId: disp.id, displays: self.displayList.displays)
                        self.expandResPicker = false
                        self.expandScalePicker = false
                        self.expandLinuxScaleModePicker = false
                        self.setAdaptingResolution(true)
                        self.delegate?.hudDidSelectDisplay(disp.id)
                        self.rebuildCurrentTabBody()
                    }
                }
                let grid = makeWrapChipGrid(buttons: buttons, maxWidth: currentDrawerCardInnerWidth(cardPadX: 12))
                stack.addArrangedSubview(grid)
                grid.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
                if displayList.displays.count > 1 {
                    let note = HudUiFactory.makeWrappingLabel(
                        "不同显示器的分辨率及缩放设置相互独立",
                        size: 11,
                        color: palette.textMuted
                    )
                    stack.addArrangedSubview(note)
                    note.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
                }
            }
        }

        if config.isHostAndroid {
            let effSW = telemetry.captureWidth > 0 ? telemetry.captureWidth : (config.hostScreenWidth > 0 ? config.hostScreenWidth : telemetry.streamWidth)
            let effSH = telemetry.captureHeight > 0 ? telemetry.captureHeight : (config.hostScreenHeight > 0 ? config.hostScreenHeight : telemetry.streamHeight)
            let hasKnown = effSW > 0 && effSH > 0
            let effMode = resolveEffectiveAndroidOptionMode(config.androidResolutionMode, screenWidth: effSW, screenHeight: effSH)
            let resVal: String
            if effMode == "auto" {
                resVal = (telemetry.streamWidth > 0 && telemetry.streamHeight > 0)
                    ? "\(telemetry.streamWidth)×\(telemetry.streamHeight) (自动)"
                    : "自动 (自适应窗口)"
            } else if effMode == "native" {
                if hasKnown {
                    let nat = computeAndroidTierDimensions(screenWidth: effSW, screenHeight: effSH, mode: "native")
                    resVal = "\(nat.width)×\(nat.height) (原生)"
                } else {
                    resVal = "手机原生分辨率"
                }
            } else {
                if hasKnown {
                    let d = computeAndroidTierDimensions(screenWidth: effSW, screenHeight: effSH, mode: effMode)
                    resVal = "\(d.width)×\(d.height)"
                } else {
                    resVal = "短边×\(effMode)"
                }
            }

            addCard(paddingH: 10, paddingV: 2) { stack in
                var items: [NSView] = []
                items.append(
                    HudNavRowView(
                        title: "分辨率",
                        value: resVal,
                        expandedChevron: expandResPicker,
                        palette: palette,
                        height: 46
                    ) { [weak self] in
                        self?.expandResPicker.toggle()
                        self?.rebuildCurrentTabBody()
                    }
                )

                if expandResPicker {
                    let opts = buildAndroidResolutionOptions(screenWidth: effSW, screenHeight: effSH)
                    let chipButtons = opts.map { opt in
                        let chipTitle: String
                        if opt.mode == "auto" {
                            chipTitle = "自动"
                        } else if opt.mode == "native" {
                            chipTitle = (hasKnown && opt.width > 0 && opt.height > 0) ? "\(opt.width)×\(opt.height) 原生" : "手机原生分辨率"
                        } else {
                            chipTitle = (hasKnown && opt.width > 0 && opt.height > 0) ? "\(opt.width)×\(opt.height)" : "短边×\(opt.mode)"
                        }
                        return CallbackButton.pill(
                            chipTitle,
                            palette: palette,
                            selected: effMode == opt.mode,
                            fontSize: 11.5,
                            minHeight: 30
                        ) { [weak self] in
                            guard let self else { return }
                            self.config.androidResolutionMode = opt.mode
                            self.config.width = opt.width
                            self.config.height = opt.height
                            self.config.dynamicResolution = (opt.mode == "auto")
                            self.expandResPicker = false
                            self.setAdaptingResolution(true)
                            self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                            self.rebuildCurrentTabBody()
                        }
                    }
                    items.append(makeWrapChipGrid(buttons: chipButtons, maxWidth: currentDrawerCardInnerWidth(cardPadX: 10)))
                }

                let noteWrap = NSView()
                noteWrap.translatesAutoresizingMaskIntoConstraints = false
                let noteLbl = HudUiFactory.makeWrappingLabel(
                    "按 Android 被控屏比例等比计算，横竖屏切换自动适配",
                    size: 11.5,
                    color: palette.textSecondary
                )
                noteWrap.addSubview(noteLbl)
                NSLayoutConstraint.activate([
                    noteLbl.topAnchor.constraint(equalTo: noteWrap.topAnchor, constant: 8),
                    noteLbl.bottomAnchor.constraint(equalTo: noteWrap.bottomAnchor, constant: -8),
                    noteLbl.leadingAnchor.constraint(equalTo: noteWrap.leadingAnchor, constant: 4),
                    noteLbl.trailingAnchor.constraint(equalTo: noteWrap.trailingAnchor, constant: -4),
                ])
                items.append(noteWrap)
                addDividedRows(items, into: stack)
            }
        } else if editingPhysicalDisplay, let physDisp = activeHostDisplay {
            addCard(paddingH: 10, paddingV: 2) { stack in
                var items: [NSView] = []
                let ov = config.overrideForDisplay(physDisp.id)
                let natW = physDisp.nativeWidth > 0 ? physDisp.nativeWidth : physDisp.width
                let natH = physDisp.nativeHeight > 0 ? physDisp.nativeHeight : physDisp.height
                let natScale = physDisp.nativeScalePercent > 0 ? physDisp.nativeScalePercent : physDisp.scalePercent
                let resVal: String
                if ov.followWindow {
                    resVal = (currentActualWidth > 0 && currentActualHeight > 0)
                        ? "跟随窗口 (\(currentActualWidth)×\(currentActualHeight))"
                        : "跟随窗口"
                } else if ov.width <= 0 || ov.height <= 0 {
                    resVal = (natW > 0 && natH > 0) ? "默认 (\(natW)×\(natH))" : "默认 (物理屏原生)"
                } else {
                    resVal = "\(ov.width)×\(ov.height)"
                }
                items.append(
                    HudNavRowView(
                        title: "分辨率",
                        value: resVal,
                        expandedChevron: expandResPicker,
                        palette: palette,
                        height: 46
                    ) { [weak self] in
                        self?.expandResPicker.toggle()
                        self?.rebuildCurrentTabBody()
                    }
                )

                if expandResPicker {
                    var chipButtons: [CallbackButton] = []
                    chipButtons.append(
                        CallbackButton.pill(
                            "跟随窗口",
                            palette: palette,
                            selected: ov.followWindow,
                            fontSize: 11.5,
                            minHeight: 30
                        ) { [weak self] in
                            guard let self else { return }
                            let cur = self.config.overrideForDisplay(physDisp.id)
                            self.config.setDisplayOverride(physDisp.id, width: 0, height: 0, scalePercent: cur.scalePercent, followWindow: true)
                            self.expandResPicker = false
                            self.setAdaptingResolution(true)
                            self.delegate?.hudDidUpdatePhysicalDisplay(physDisp.id, width: 0, height: 0, scalePercent: cur.scalePercent, followWindow: true)
                            self.rebuildCurrentTabBody()
                        }
                    )
                    let defLabel = (natW > 0 && natH > 0) ? "默认 (\(natW)×\(natH))" : "默认"
                    chipButtons.append(
                        CallbackButton.pill(
                            defLabel,
                            palette: palette,
                            selected: !ov.followWindow && (ov.width <= 0 || ov.height <= 0),
                            fontSize: 11.5,
                            minHeight: 30
                        ) { [weak self] in
                            guard let self else { return }
                            let cur = self.config.overrideForDisplay(physDisp.id)
                            self.config.setDisplayOverride(physDisp.id, width: 0, height: 0, scalePercent: cur.scalePercent, followWindow: false)
                            self.expandResPicker = false
                            self.setAdaptingResolution(true)
                            self.delegate?.hudDidUpdatePhysicalDisplay(physDisp.id, width: 0, height: 0, scalePercent: cur.scalePercent, followWindow: false)
                            self.rebuildCurrentTabBody()
                        }
                    )
                    let modes: [DisplayModeOptionPayload] = !physDisp.modes.isEmpty ? physDisp.modes : [
                        DisplayModeOptionPayload(w: 3840, h: 2160),
                        DisplayModeOptionPayload(w: 2560, h: 1440),
                        DisplayModeOptionPayload(w: 1920, h: 1200),
                        DisplayModeOptionPayload(w: 1920, h: 1080),
                        DisplayModeOptionPayload(w: 1280, h: 720),
                    ]
                    for m in modes {
                        chipButtons.append(
                            CallbackButton.pill(
                                "\(m.w)×\(m.h)",
                                palette: palette,
                                selected: !ov.followWindow && ov.width == m.w && ov.height == m.h,
                                fontSize: 11.5,
                                minHeight: 30
                            ) { [weak self] in
                                guard let self else { return }
                                let cur = self.config.overrideForDisplay(physDisp.id)
                                self.config.setDisplayOverride(physDisp.id, width: m.w, height: m.h, scalePercent: cur.scalePercent, followWindow: false)
                                self.expandResPicker = false
                                self.setAdaptingResolution(true)
                                self.delegate?.hudDidUpdatePhysicalDisplay(physDisp.id, width: m.w, height: m.h, scalePercent: cur.scalePercent, followWindow: false)
                                self.rebuildCurrentTabBody()
                            }
                        )
                    }
                    items.append(makeWrapChipGrid(buttons: chipButtons, maxWidth: currentDrawerCardInnerWidth(cardPadX: 10)))
                }

                let scaleVal = (ov.scalePercent <= 0) ? "默认 (\(natScale)%)" : "\(ov.scalePercent)%"
                items.append(
                    HudNavRowView(
                        title: "显示缩放",
                        value: scaleVal,
                        expandedChevron: expandScalePicker,
                        palette: palette,
                        height: 46
                    ) { [weak self] in
                        self?.expandScalePicker.toggle()
                        self?.rebuildCurrentTabBody()
                    }
                )

                if expandScalePicker {
                    let scales = [0, 100, 125, 150, 175, 200, 225, 250]
                    let chipButtons = scales.map { sc in
                        CallbackButton.pill(
                            sc == 0 ? "默认 (\(natScale)%)" : "\(sc)%",
                            palette: palette,
                            selected: ov.scalePercent == sc,
                            fontSize: 11.5,
                            minHeight: 30
                        ) { [weak self] in
                            guard let self else { return }
                            let cur = self.config.overrideForDisplay(physDisp.id)
                            self.config.setDisplayOverride(physDisp.id, width: cur.width, height: cur.height, scalePercent: sc, followWindow: cur.followWindow)
                            self.expandScalePicker = false
                            self.delegate?.hudDidUpdatePhysicalDisplay(physDisp.id, width: cur.width, height: cur.height, scalePercent: sc, followWindow: cur.followWindow)
                            self.rebuildCurrentTabBody()
                        }
                    }
                    items.append(makeWrapChipGrid(buttons: chipButtons, maxWidth: currentDrawerCardInnerWidth(cardPadX: 10)))
                }

                addDividedRows(items, into: stack)
            }
        } else {
            addCard(paddingH: 10, paddingV: 2) { stack in
                var items: [NSView] = []

                let resVal = (config.width == 0 && config.height == 0)
                    ? "跟随窗口 (\(currentActualWidth)×\(currentActualHeight))"
                    : "\(config.width)×\(config.height)"
                items.append(
                    HudNavRowView(
                        title: "分辨率",
                        value: resVal,
                        expandedChevron: expandResPicker,
                        palette: palette,
                        height: 46
                    ) { [weak self] in
                        self?.expandResPicker.toggle()
                        self?.rebuildCurrentTabBody()
                    }
                )

                if expandResPicker {
                    let portrait = isPortraitMode
                    let presets: [(String, Int, Int)] = [
                        ("跟随窗口", 0, 0),
                        portrait ? ("4K 2160×3840", 2160, 3840) : ("4K 3840×2160", 3840, 2160),
                        portrait ? ("2K 1440×2560", 1440, 2560) : ("2K 2560×1440", 2560, 1440),
                        portrait ? ("1200×1920", 1200, 1920) : ("1920×1200", 1920, 1200),
                        portrait ? ("1080×1920", 1080, 1920) : ("1080p", 1920, 1080),
                        portrait ? ("720×1280", 720, 1280) : ("720p", 1280, 720),
                    ]
                    let chipButtons = presets.map { item in
                        CallbackButton.pill(
                            item.0,
                            palette: palette,
                            selected: config.width == item.1 && config.height == item.2,
                            fontSize: 11.5,
                            minHeight: 30
                        ) { [weak self] in
                            guard let self else { return }
                            self.config.width = item.1
                            self.config.height = item.2
                            self.config.dynamicResolution = (item.1 == 0 && item.2 == 0)
                            if item.1 > 0 && item.2 > 0 {
                                self.setAdaptingResolution(true)
                            }
                            self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                            self.rebuildCurrentTabBody()
                        }
                    }
                    items.append(makeWrapChipGrid(buttons: chipButtons, maxWidth: currentDrawerCardInnerWidth(cardPadX: 10)))
                }

                let scaleVal = (config.scalePercent <= 0) ? "默认 (100%)" : "\(config.scalePercent)%"
                items.append(
                    HudNavRowView(
                        title: "显示缩放",
                        value: scaleVal,
                        expandedChevron: expandScalePicker,
                        palette: palette,
                        height: 46
                    ) { [weak self] in
                        self?.expandScalePicker.toggle()
                        self?.rebuildCurrentTabBody()
                    }
                )

                if expandScalePicker {
                    let scales = [0, 100, 125, 150, 175, 200, 225, 250]
                    let chipButtons = scales.map { sc in
                        CallbackButton.pill(
                            sc == 0 ? "默认" : "\(sc)%",
                            palette: palette,
                            selected: config.scalePercent == sc,
                            fontSize: 11.5,
                            minHeight: 30
                        ) { [weak self] in
                            guard let self else { return }
                            self.config.scalePercent = sc
                            self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                            self.rebuildCurrentTabBody()
                        }
                    }
                    items.append(makeWrapChipGrid(buttons: chipButtons, maxWidth: currentDrawerCardInnerWidth(cardPadX: 10)))
                }

                if config.isHostLinux && config.useVirtualDisplay {
                    let normLinuxMode = normalizeLinuxScaleMode(config.linuxScaleMode)
                    let modeVal = normLinuxMode == "fractional" ? "分数缩放" : "等比放大"
                    items.append(
                        HudNavRowView(
                            title: "缩放模式",
                            value: modeVal,
                            expandedChevron: expandLinuxScaleModePicker,
                            palette: palette,
                            height: 46
                        ) { [weak self] in
                            self?.expandLinuxScaleModePicker.toggle()
                            self?.rebuildCurrentTabBody()
                        }
                    )

                    if expandLinuxScaleModePicker {
                        let modeContainer = NSStackView()
                        modeContainer.orientation = .vertical
                        modeContainer.alignment = .leading
                        modeContainer.spacing = 6
                        modeContainer.translatesAutoresizingMaskIntoConstraints = false
                        let modeOptions: [(String, String)] = [
                            ("proportional", "等比放大"),
                            ("fractional", "分数缩放"),
                        ]
                        let modeButtons = modeOptions.map { opt in
                            CallbackButton.pill(
                                opt.1,
                                palette: palette,
                                selected: normLinuxMode == opt.0,
                                fontSize: 11.5,
                                minHeight: 30
                            ) { [weak self] in
                                guard let self else { return }
                                self.config.linuxScaleMode = opt.0
                                self.expandLinuxScaleModePicker = false
                                self.setAdaptingResolution(true)
                                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                                self.rebuildCurrentTabBody()
                            }
                        }
                        let grid = makeWrapChipGrid(buttons: modeButtons, maxWidth: currentDrawerCardInnerWidth(cardPadX: 10))
                        modeContainer.addArrangedSubview(grid)
                        grid.widthAnchor.constraint(equalTo: modeContainer.widthAnchor).isActive = true
                        let hint = HudUiFactory.makeWrappingLabel(
                            normLinuxMode == "fractional"
                                ? "保持完整目标分辨率并启用桌面高分屏缩放：适合 200% 原生高分或需要完整物理像素（非整数倍 GPU 占用较高）"
                                : "等比降低虚拟屏渲染分辨率并放大显示：兼容所有应用、GPU 占用更低、文字不模糊",
                            size: 11,
                            color: palette.textSecondary
                        )
                        modeContainer.addArrangedSubview(hint)
                        hint.widthAnchor.constraint(equalTo: modeContainer.widthAnchor).isActive = true
                        items.append(modeContainer)
                    }
                }

                addDividedRows(items, into: stack)
            }
        }

        if isStream {
            addSectionTitle("帧率与码率")

            addCard(paddingH: 12, paddingV: 12, spacing: 10) { stack in
                let fpsBar = HudSegmentedBar(
                    options: [30, 60, 90, 120].map { fps in
                        HudSegmentedBar.Option(title: "\(fps) fps", selected: config.streamFps == fps) { [weak self] in
                            guard let self else { return }
                            self.config.streamFps = fps
                            self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                            self.rebuildCurrentTabBody()
                        }
                    },
                    palette: palette
                )
                stack.addArrangedSubview(fpsBar)
                fpsBar.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

                let brLeft = HudUiFactory.makeLabel("目标码率", size: 12.5, weight: .regular, color: palette.textPrimary)
                let brText = config.targetBitrateMbps <= 0 ? "自动" : "\(config.targetBitrateMbps) Mbps"
                let brRight = HudUiFactory.makeLabel(brText, size: 12, weight: .medium, color: palette.textSecondary, monospaced: true)
                liveBitrateValueLabel = brRight
                let brHeader = HudUiFactory.makeSplitRow(left: brLeft, right: brRight)
                stack.addArrangedSubview(brHeader)
                brHeader.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

                let brPresets: [(String, Int)] = [("自动", 0), ("2M", 2), ("5M", 5), ("15M", 15), ("30M", 30), ("60M", 60), ("120M", 120), ("200M", 200)]
                let brChips = brPresets.map { item in
                    CallbackButton.pill(
                        item.0,
                        palette: palette,
                        selected: config.targetBitrateMbps == item.1,
                        fontSize: 11.5,
                        minHeight: 30
                    ) { [weak self] in
                        guard let self else { return }
                        self.config.targetBitrateMbps = item.1
                        self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                        self.rebuildCurrentTabBody()
                    }
                }
                let brWrap = makeWrapChipGrid(buttons: brChips, maxWidth: currentDrawerCardInnerWidth(cardPadX: 12))
                stack.addArrangedSubview(brWrap)
                brWrap.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

                let slider = HudMonochromeSlider(
                    value: hudBitrateMbpsToSliderFraction(config.targetBitrateMbps),
                    minValue: 0.0,
                    maxValue: 1.0,
                    palette: palette
                ) { [weak self] newVal, ended in
                    guard let self else { return }
                    let mbps = hudSliderFractionToBitrateMbps(newVal)
                    self.config.targetBitrateMbps = mbps
                    self.liveBitrateValueLabel?.stringValue = "\(mbps) Mbps"
                    if ended {
                        self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                        self.rebuildCurrentTabBody()
                    }
                }
                stack.addArrangedSubview(slider)
                slider.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            }

            addSectionTitle("串流编码设置")

            addCard(paddingH: 12, paddingV: 12, spacing: 10) { stack in
                let codecLbl = HudUiFactory.makeLabel("编码格式", size: 12.5, weight: .regular, color: palette.textSecondary)
                stack.addArrangedSubview(codecLbl)

                let codecBar = HudSegmentedBar(
                    options: [
                        HudSegmentedBar.Option(title: "HEVC 优先", selected: config.preferHevc) { [weak self] in
                            guard let self else { return }
                            self.config.preferHevc = true
                            self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                            self.rebuildCurrentTabBody()
                        },
                        HudSegmentedBar.Option(title: "H.264", selected: !config.preferHevc) { [weak self] in
                            guard let self else { return }
                            self.config.preferHevc = false
                            self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                            self.rebuildCurrentTabBody()
                        },
                    ],
                    palette: palette
                )
                stack.addArrangedSubview(codecBar)
                codecBar.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

                if config.supportsHostVideoEncoderSelection {
                    let effectiveCaps: HostVideoEncoderCapabilities = {
                        if let list = encoderList, list.detected {
                            return HostVideoEncoderCapabilities(
                                supported: true,
                                detected: true,
                                cpuAvailable: list.cpuAvailable,
                                hardwareEncoders: list.hardwareEncoders
                            )
                        }
                        return config.hostVideoEncoders
                    }()
                    let (encOpts, effEnc) = buildVideoEncoderOptions(caps: effectiveCaps, selectedEncoder: config.videoEncoder)

                    let encDiv = HudUiFactory.makeDivider(palette: palette)
                    stack.addArrangedSubview(encDiv)
                    encDiv.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

                    let encLbl = HudUiFactory.makeLabel("编码设备", size: 12.5, weight: .regular, color: palette.textSecondary)
                    stack.addArrangedSubview(encLbl)

                    let encButtons = encOpts.map { opt in
                        CallbackButton.pill(
                            opt.label,
                            palette: palette,
                            selected: opt.enabled && (effEnc == opt.id),
                            enabled: opt.enabled,
                            fontSize: 11.5,
                            minHeight: 30
                        ) { [weak self] in
                            guard let self else { return }
                            guard opt.enabled else { return }
                            self.config.videoEncoder = opt.id
                            self.delegate?.hudDidApplyVideoEncoder(self.config.videoEncoder)
                            self.rebuildCurrentTabBody()
                        }
                    }
                    let encWrap = makeWrapChipGrid(buttons: encButtons, maxWidth: currentDrawerCardInnerWidth(cardPadX: 12))
                    stack.addArrangedSubview(encWrap)
                    encWrap.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

                    let encSubText = resolveVideoEncoderSubtitle(
                        caps: effectiveCaps,
                        selectedEncoder: effEnc,
                        activeEncoderName: encoderList?.activeEncoderName ?? "",
                        activeCodec: encoderList?.activeCodec ?? ""
                    )
                    let encSubLbl = HudUiFactory.makeWrappingLabel(encSubText, size: 11, color: palette.textMuted)
                    stack.addArrangedSubview(encSubLbl)
                    encSubLbl.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
                }
            }
        }
    }

    // MARK: - PAGE 2: 安全与隐私

    private func buildSecurityPage() {
        addSectionTitle("隐私与锁屏")
        let isStream = hudIsStreamSession(config)
        let isMacHost = config.isHostDarwin

        addCard(paddingH: 12, paddingV: 4) { stack in
            let authRow = HudUiFactory.makeToggleRow(
                title: "连接前验证",
                subtitle: "新建连接（远控、终端、双向文件传输、独立端口映射）前验证 Touch ID 或锁屏密码",
                isOn: config.requireAuthBeforeConnect,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.delegate?.hudDidToggleRequireAuth(on)
                // Revert visual toggle until Go backend verifies and pushes authoritative stream_config.
                self.rebuildCurrentTabBody(preserveScroll: true)
            }

            if config.isHostAndroid {
                let lbl = HudUiFactory.makeWrappingLabel(
                    "Android 被控端的远程控制权限与指点模式由手机端在「本机被控服务」页面统一控制",
                    size: 12,
                    color: palette.textMuted
                )
                addDividedRows([authRow, lbl], into: stack)
                return
            }
            if !isStream {
                let lbl = HudUiFactory.makeWrappingLabel(
                    "当前为传统 RDP 模式，隐私屏与自动锁屏仅串流模式可用",
                    size: 12,
                    color: palette.textMuted
                )
                addDividedRows([authRow, lbl], into: stack)
                return
            }

            let privSub = config.useVirtualDisplay
                ? (isMacHost ? "连接时黑色遮罩覆盖 Mac 物理屏幕并锁住光标，断开自动恢复"
                             : (config.isHostLinux ? "Linux 隐私屏将在后续版本支持"
                                                   : "连接时熄灭电脑物理显示器，断开自动恢复"))
                : "需先开启「虚拟屏模式」后可用"
            let privRow = HudUiFactory.makeToggleRow(
                title: "隐私屏模式",
                subtitle: privSub,
                isOn: config.useVirtualDisplay && config.privacyScreen,
                isEnabled: config.useVirtualDisplay,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.privacyScreen = on
                if on {
                    self.config.selectedDisplayId = "vdd"
                }
                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
            }

            let lockRow = HudUiFactory.makeToggleRow(
                title: "断开连接后自动锁屏",
                subtitle: isMacHost ? "退出远控后恢复屏幕并锁定 Mac"
                                    : (config.isHostLinux ? "退出远控后锁定 Linux 会话"
                                                          : "退出远控后恢复屏幕并锁定 Windows"),
                isOn: config.lockOnDisconnect,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.lockOnDisconnect = on
                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
            }

            addDividedRows([authRow, privRow, lockRow], into: stack)
        }
    }

    // MARK: - PAGE 3: 网络与线路

    private func buildNetworkPage() {
        let quick = hudResolveQuickTransportSwitch(cfg: config, telemetry: telemetry)

        let actRow = NSStackView()
        actRow.orientation = .horizontal
        actRow.distribution = .fillEqually
        actRow.spacing = 8
        actRow.translatesAutoresizingMaskIntoConstraints = false

        let swBtn = CallbackButton.pill(quick.label, palette: palette, isActionChip: true, fontSize: 12, cornerRadius: 9, minHeight: 32) { [weak self] in
            guard let self else { return }
            self.handleRouteSelection(kind: quick.targetKind, addr: quick.targetAddr, relayDisabled: quick.relayDisabled, label: quick.label)
        }
        let reBtn = CallbackButton.pill("重新连接", palette: palette, isActionChip: true, fontSize: 12, cornerRadius: 9, minHeight: 32) { [weak self] in
            self?.showToast("正在重新建立连接...")
            self?.delegate?.hudDidRequestReconnectSession()
        }
        actRow.addArrangedSubview(swBtn)
        actRow.addArrangedSubview(reBtn)
        drawerBodyStack.addArrangedSubview(actRow)
        actRow.widthAnchor.constraint(equalTo: drawerBodyStack.widthAnchor).isActive = true

        addSectionTitle("实时连接状态")

        let titles = ["网络延迟", "抖动丢包", "实时下载", "实时上行", "远控参数", "连接信息"]
        for rowIdx in 0..<3 {
            let hStack = NSStackView()
            hStack.orientation = .horizontal
            hStack.distribution = .fillEqually
            hStack.spacing = 8
            hStack.translatesAutoresizingMaskIntoConstraints = false

            for colIdx in 0..<2 {
                let idx = rowIdx * 2 + colIdx
                let tile = HudUiFactory.makeCardContainer(palette: palette, elevated: true, cornerRadius: 10)
                let lbl = HudUiFactory.makeLabel(titles[idx], size: 11, weight: .regular, color: palette.textMuted)
                let val = HudUiFactory.makeLabel("--", size: 14, weight: .semibold, color: palette.textPrimary, monospaced: true)
                let det = HudUiFactory.makeLabel("--", size: 11, weight: .regular, color: palette.textSecondary)

                tile.addSubview(lbl)
                tile.addSubview(val)
                tile.addSubview(det)
                NSLayoutConstraint.activate([
                    tile.heightAnchor.constraint(equalToConstant: 62),
                    lbl.topAnchor.constraint(equalTo: tile.topAnchor, constant: 6),
                    lbl.leadingAnchor.constraint(equalTo: tile.leadingAnchor, constant: 10),
                    lbl.trailingAnchor.constraint(equalTo: tile.trailingAnchor, constant: -10),

                    val.topAnchor.constraint(equalTo: tile.topAnchor, constant: 22),
                    val.leadingAnchor.constraint(equalTo: tile.leadingAnchor, constant: 10),
                    val.trailingAnchor.constraint(equalTo: tile.trailingAnchor, constant: -10),

                    det.topAnchor.constraint(equalTo: tile.topAnchor, constant: 42),
                    det.leadingAnchor.constraint(equalTo: tile.leadingAnchor, constant: 10),
                    det.trailingAnchor.constraint(equalTo: tile.trailingAnchor, constant: -10),
                ])

                liveMetricValueLabels.append(val)
                liveMetricDetailLabels.append(det)
                hStack.addArrangedSubview(tile)
            }
            drawerBodyStack.addArrangedSubview(hStack)
            hStack.widthAnchor.constraint(equalTo: drawerBodyStack.widthAnchor).isActive = true
        }
        updateLiveNetworkMetrics()

        let displayRoutes = hudFilterMonitorRoutesForDisplay(telemetry.routes)
        if !displayRoutes.isEmpty {
            addCard(elevated: true, cornerRadius: 10, paddingH: 10, paddingV: 10, spacing: 6) { stack in
                let reachCount = displayRoutes.filter(\.reachable).count
                let hdrRow = HudUiFactory.makeSplitRow(
                    left: HudUiFactory.makeLabel("线路质量监测", size: 11.5, weight: .medium, color: palette.textMuted),
                    right: HudUiFactory.makeLabel("\(reachCount) 条可达", size: 11.5, weight: .medium, color: palette.textSecondary)
                )
                stack.addArrangedSubview(hdrRow)
                hdrRow.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

                let sorted = displayRoutes.prefix(8)
                for rt in sorted {
                    let rowView = makeRouteMonitorRow(rt)
                    liveRouteRowViews[hudRouteStructuralKey(rt)] = rowView
                    stack.addArrangedSubview(rowView)
                    rowView.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
                }
            }
        }

        // Collapsible "协议与通道参数" card (directly above "TCP 端口映射", aligned with Android & Windows)
        addCard(elevated: true, cornerRadius: 10, paddingH: 10, paddingV: 6, spacing: 8) { stack in
            let navRow = HudNavRowView(
                title: "协议与通道参数",
                value: formatProtocolConfigNavSummary(),
                expandedChevron: expandProtocolConfig,
                palette: palette,
                height: 38
            ) { [weak self] in
                self?.expandProtocolConfig.toggle()
                self?.rebuildCurrentTabBody()
            }
            liveProtocolNavRow = navRow
            stack.addArrangedSubview(navRow)
            navRow.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

            if expandProtocolConfig {
                let div = HudUiFactory.makeDivider(palette: palette)
                stack.addArrangedSubview(div)
                div.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
                buildProtocolConfigExpandedContent(into: stack)
            }
        }

        addCard(elevated: true, cornerRadius: 10, paddingH: 10, paddingV: 6, spacing: 8) { stack in
            let navRow = HudNavRowView(
                title: "TCP 端口映射",
                value: formatPortForwardNavSummary(),
                expandedChevron: expandPortForward,
                palette: palette,
                height: 38
            ) { [weak self] in
                self?.expandPortForward.toggle()
                self?.rebuildCurrentTabBody()
            }
            livePortForwardNavRow = navRow
            stack.addArrangedSubview(navRow)
            navRow.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

            if expandPortForward {
                let div = HudUiFactory.makeDivider(palette: palette)
                stack.addArrangedSubview(div)
                div.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
                buildPortForwardExpandedContent(into: stack)
            }
        }
    }

    private func syncNetworkDraftFromConfig(force: Bool) {
        guard force || !networkDraftDirty else { return }
        let curMode = config.transportMode.trimmingCharacters(in: .whitespacesAndNewlines)
        draftTransportMode = (curMode.isEmpty || curMode == "DIRECT_TCP") ? "P2P_FIRST" : curMode
        draftRelayPoolIds = config.relayPoolIds
    }

    private func hasPendingNetworkChanges() -> Bool {
        guard networkDraftDirty else { return false }
        let curMode = config.transportMode.trimmingCharacters(in: .whitespacesAndNewlines)
        let normCurMode = (curMode.isEmpty || curMode == "DIRECT_TCP") ? "P2P_FIRST" : curMode
        if draftTransportMode != normCurMode { return true }
        if draftRelayPoolIds != config.relayPoolIds { return true }
        return false
    }

    private func currentNetworkBlockerMessage() -> String? {
        let legacyRelayOk = config.relayPool.isEmpty && !config.tunnelServer.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        return hudValidateNetworkChannelDraft(
            transportMode: draftTransportMode,
            selectedRelayCount: draftRelayPoolIds.count,
            hasLegacyFallbackRelay: legacyRelayOk,
            hasTunnelToken: config.hasTunnelToken
        )
    }

    private func formatProtocolConfigNavSummary() -> String {
        "\(hudFormatProtocolShortLabel(config.sessionProtocol)) · \(hudFormatTransportShortLabel(draftTransportMode))"
    }

    private func updateNetworkPendingBarUI() {
        liveProtocolNavRow?.setValueText(formatProtocolConfigNavSummary())
        let pending = hasPendingNetworkChanges()
        let blocker = currentNetworkBlockerMessage()
        liveNetworkPendingBar?.isHidden = !pending
        if let blocker, !blocker.isEmpty {
            liveNetworkBlockerLabel?.stringValue = blocker
            liveNetworkBlockerLabel?.isHidden = false
            liveNetworkApplyBtn?.isEnabled = false
            liveNetworkApplyBtn?.alphaValue = 0.45
        } else {
            liveNetworkBlockerLabel?.stringValue = ""
            liveNetworkBlockerLabel?.isHidden = true
            liveNetworkApplyBtn?.isEnabled = true
            liveNetworkApplyBtn?.alphaValue = 1.0
        }
    }

    private func buildProtocolConfigExpandedContent(into stack: NSStackView) {
        // 1. Session protocol header + host-matched native stream capability label
        let protoRightText: String
        if config.isHostAndroid {
            protoRightText = "串流模式（Android）"
        } else if config.isHostLinux {
            protoRightText = "串流模式（Linux 原生）"
        } else if config.isHostDarwin {
            protoRightText = "串流模式（macOS 原生）"
        } else {
            protoRightText = "串流模式（Windows 原生）"
        }
        let protoSplit = HudUiFactory.makeSplitRow(
            left: HudUiFactory.makeLabel("会话协议", size: 11.5, weight: .medium, color: palette.textMuted),
            right: HudUiFactory.makeLabel(protoRightText, size: 11.5, weight: .medium, color: palette.textSecondary)
        )
        stack.addArrangedSubview(protoSplit)
        protoSplit.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

        let protoHint = HudUiFactory.makeWrappingLabel(
            "macOS 查看端当前仅支持低延迟视频串流模式",
            size: 11,
            weight: .regular,
            color: palette.textMuted
        )
        stack.addArrangedSubview(protoHint)
        protoHint.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

        // 2. Transport mode selector ("UDP P2P" / "服务器中继")
        let transHdr = HudUiFactory.makeLabel("传输通道", size: 11.5, weight: .medium, color: palette.textMuted)
        stack.addArrangedSubview(transHdr)
        transHdr.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

        let modeBar = HudSegmentedBar(
            options: [
                HudSegmentedBar.Option(title: "UDP P2P", selected: draftTransportMode != "RELAY_ONLY") { [weak self] in
                    guard let self else { return }
                    self.draftTransportMode = "P2P_FIRST"
                    self.networkDraftDirty = true
                    self.rebuildCurrentTabBody()
                },
                HudSegmentedBar.Option(title: "服务器中继", selected: draftTransportMode == "RELAY_ONLY") { [weak self] in
                    guard let self else { return }
                    self.draftTransportMode = "RELAY_ONLY"
                    self.networkDraftDirty = true
                    self.rebuildCurrentTabBody()
                },
            ],
            palette: palette
        )
        stack.addArrangedSubview(modeBar)
        modeBar.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

        // 3. P2P-only smart switches (immediate apply, reconnectNow = false)
        if draftTransportMode != "RELAY_ONLY" {
            let p2pDiv = HudUiFactory.makeDivider(palette: palette)
            stack.addArrangedSubview(p2pDiv)
            p2pDiv.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

            let autoSwRow = HudUiFactory.makeToggleRow(
                title: "卡顿时自动切中继",
                subtitle: "UDP 直连连续丢包卡顿时平滑切入中继通道，恢复后可切回",
                isOn: config.autoSwitchRelay,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.autoSwitchRelay = on
                self.delegate?.hudDidRequestApplyNetworkConfig(
                    ViewerNetworkConfigUpdate(reconnectNow: false, autoSwitchRelay: on)
                )
            }
            stack.addArrangedSubview(autoSwRow)
            autoSwRow.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        }

        // 4. 中转节点 multi-select chip selector (matches Android RelayPoolChipSelector)
        let poolDiv = HudUiFactory.makeDivider(palette: palette)
        stack.addArrangedSubview(poolDiv)
        poolDiv.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

        let poolHdr = HudUiFactory.makeSplitRow(
            left: HudUiFactory.makeLabel("中转节点", size: 11.5, weight: .medium, color: palette.textMuted),
            right: HudUiFactory.makeLabel(
                config.relayPool.isEmpty ? "未配置" : "已选 \(draftRelayPoolIds.count)/\(config.relayPool.count)",
                size: 11,
                weight: .medium,
                color: palette.textSecondary,
                monospaced: true
            )
        )
        stack.addArrangedSubview(poolHdr)
        poolHdr.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

        if config.relayPool.isEmpty {
            let empLbl = HudUiFactory.makeWrappingLabel(
                "暂未配置中转节点，可在桌面端「设置」中添加",
                size: 11,
                weight: .regular,
                color: palette.textMuted
            )
            stack.addArrangedSubview(empLbl)
            empLbl.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        } else {
            let maxRowW = max(220, currentDrawerTargetWidth() - 48)
            var currentRow: NSStackView?
            var currentRowW: CGFloat = 0
            let chipFont = HudUiFactory.uiFont(size: 11.5, weight: .medium)

            func flushCurrentRow() {
                guard let row = currentRow else { return }
                row.addArrangedSubview(NSView())
                stack.addArrangedSubview(row)
                row.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
                currentRow = nil
                currentRowW = 0
            }

            for entry in config.relayPool {
                let isSelected = draftRelayPoolIds.contains(entry.id)
                let baseName = entry.name.isEmpty ? entry.addr : entry.name
                let title = "\(isSelected ? "✓" : "+") \(baseName)"
                let estW = ceil((title as NSString).size(withAttributes: [.font: chipFont]).width) + 24

                if currentRow == nil || (currentRowW > 0 && currentRowW + 6 + estW > maxRowW) {
                    flushCurrentRow()
                    let row = NSStackView()
                    row.orientation = .horizontal
                    row.alignment = .centerY
                    row.spacing = 6
                    row.translatesAutoresizingMaskIntoConstraints = false
                    currentRow = row
                }

                let entryId = entry.id
                let chip = CallbackButton.pill(
                    title,
                    palette: palette,
                    selected: isSelected,
                    fontSize: 11.5,
                    cornerRadius: 8,
                    minHeight: 28
                ) { [weak self] in
                    guard let self else { return }
                    if let idx = self.draftRelayPoolIds.firstIndex(of: entryId) {
                        self.draftRelayPoolIds.remove(at: idx)
                    } else {
                        self.draftRelayPoolIds.append(entryId)
                    }
                    self.networkDraftDirty = true
                    self.rebuildCurrentTabBody()
                }
                currentRow?.addArrangedSubview(chip)
                currentRowW += (currentRowW > 0 ? 6 : 0) + estW
            }
            flushCurrentRow()

            if draftRelayPoolIds.isEmpty {
                let emptySelHint: String
                let hintColor: NSColor
                if draftTransportMode == "RELAY_ONLY" {
                    emptySelHint = "当前为「中继模式」，请至少选择一个中转节点"
                    hintColor = palette.statusWarning
                } else if config.hasTunnelToken {
                    emptySelHint = "未选中转节点：将作为「仅局域网」直连应用"
                    hintColor = palette.textMuted
                } else {
                    emptySelHint = "未配对主机需至少选择一个中转节点"
                    hintColor = palette.statusWarning
                }
                let hintLbl = HudUiFactory.makeWrappingLabel(emptySelHint, size: 11, weight: .regular, color: hintColor)
                stack.addArrangedSubview(hintLbl)
                hintLbl.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            }
        }

        // 5. Pending footer bar ("还原" + "应用并重连" + blocker warning)
        let pendingBar = NSStackView()
        pendingBar.orientation = .vertical
        pendingBar.alignment = .leading
        pendingBar.spacing = 8
        pendingBar.translatesAutoresizingMaskIntoConstraints = false
        liveNetworkPendingBar = pendingBar

        let pDiv = HudUiFactory.makeDivider(palette: palette)
        pendingBar.addArrangedSubview(pDiv)
        pDiv.widthAnchor.constraint(equalTo: pendingBar.widthAnchor).isActive = true

        let blockerLbl = HudUiFactory.makeWrappingLabel("", size: 11, weight: .medium, color: palette.statusWarning)
        blockerLbl.isHidden = true
        liveNetworkBlockerLabel = blockerLbl
        pendingBar.addArrangedSubview(blockerLbl)
        blockerLbl.widthAnchor.constraint(equalTo: pendingBar.widthAnchor).isActive = true

        let btnRow = NSStackView()
        btnRow.orientation = .horizontal
        btnRow.spacing = 8
        btnRow.translatesAutoresizingMaskIntoConstraints = false

        let rstBtn = CallbackButton.pill("还原", palette: palette, isActionChip: true, fontSize: 12, cornerRadius: 9, minHeight: 34) { [weak self] in
            guard let self else { return }
            self.networkDraftDirty = false
            self.syncNetworkDraftFromConfig(force: true)
            self.rebuildCurrentTabBody()
        }
        let appBtn = CallbackButton.pill("应用并重连", palette: palette, accentFill: true, fontSize: 12, cornerRadius: 9, minHeight: 34) { [weak self] in
            guard let self else { return }
            if let blk = self.currentNetworkBlockerMessage(), !blk.isEmpty {
                self.showToast(blk)
                return
            }
            let upd = ViewerNetworkConfigUpdate(
                reconnectNow: true,
                sessionProtocol: self.config.sessionProtocol.isEmpty ? "DIRECT_STREAM" : self.config.sessionProtocol,
                transportMode: self.draftTransportMode,
                autoSwitchRelay: self.config.autoSwitchRelay,
                aggressivePunch: self.config.aggressivePunch,
                idlePrewarmMode: self.config.idlePrewarmMode,
                punchStrength: self.config.punchStrength,
                relayPoolIds: self.draftRelayPoolIds
            )
            self.networkDraftDirty = false
            self.delegate?.hudDidRequestApplyNetworkConfig(upd)
        }
        liveNetworkApplyBtn = appBtn

        btnRow.addArrangedSubview(rstBtn)
        btnRow.addArrangedSubview(appBtn)
        pendingBar.addArrangedSubview(btnRow)
        btnRow.widthAnchor.constraint(equalTo: pendingBar.widthAnchor).isActive = true
        appBtn.widthAnchor.constraint(equalTo: rstBtn.widthAnchor, multiplier: 1.55).isActive = true

        stack.addArrangedSubview(pendingBar)
        pendingBar.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        updateNetworkPendingBarUI()
    }

    private func formatPortForwardNavSummary() -> String {
        let rules = telemetry.portForwards
        let statuses = telemetry.portForwardStatuses
        let enabledCount = rules.filter(\.enabled).count
        let activeCount = statuses.filter(\.active).count
        if expandPortForward {
            return "已配置 \(rules.count) 条 · 收起"
        }
        if rules.isEmpty {
            return "未配置 · 点击展开"
        }
        return "运行 \(activeCount)/\(enabledCount) 条 · 点击展开"
    }

    private func formatRouteDisplayMetrics(_ rt: ViewerRouteItem) -> (rightText: String, dotColor: NSColor) {
        let metText: String
        if rt.reachable {
            metText = (rt.lossPct >= 0.1)
                ? String(format: "%.0fms · %.1f%%", rt.rttMs, rt.lossPct)
                : String(format: "%.0fms", rt.rttMs)
        } else {
            metText = "不可达"
        }
        let rightText = rt.current ? "\(metText)  当前" : metText

        let dotColor: NSColor
        if rt.current {
            dotColor = palette.statusSuccess
        } else if rt.reachable {
            dotColor = palette.textMuted
        } else {
            dotColor = palette.statusDanger
        }
        return (rightText, dotColor)
    }

    private func makeRouteMonitorRow(_ rt: ViewerRouteItem) -> RouteMonitorRowView {
        let labelPart = rt.label.isEmpty ? rt.kind : rt.label
        let nodePart = hudFormatRouteNodeDisplay(rt)
        let title = nodePart.isEmpty ? labelPart : "\(labelPart) · \(nodePart)"
        let display = formatRouteDisplayMetrics(rt)

        let clickable = !rt.current && rt.reachable
        return RouteMonitorRowView(
            title: title,
            rightText: display.rightText,
            dotColor: display.dotColor,
            isActive: rt.current,
            isReachable: rt.reachable,
            clickable: clickable,
            palette: palette
        ) { [weak self] in
            self?.handleRouteSelection(
                kind: rt.kind,
                addr: rt.addr,
                relayDisabled: rt.relayDisabled == true,
                label: labelPart
            )
        }
    }

    private func handleRouteSelection(kind: String, addr: String, relayDisabled: Bool, label: String) {
        if relayDisabled || hudIsTargetRouteRelayDisabled(telemetry: telemetry, kind: kind, addr: addr) {
            setTransientStatusNotice("当前节点仅提供P2P打洞直连远控，暂不提供中继服务")
            showToast("当前节点暂不提供中继服务")
            return
        }
        setTransientStatusNotice("正在切换传输线路")
        delegate?.hudDidRequestSwitchRoute(kind: kind, addr: addr)
        showToast("正在切换到：\(label)")
    }

    private func formatPortForwardRuleStatus(_ rule: ViewerPortForwardRule, status st: ViewerPortForwardStatus?) -> (text: String, color: NSColor) {
        if !rule.enabled {
            return ("已停用", palette.textMuted)
        }
        if let err = st?.error, !err.isEmpty {
            return (err, palette.statusDanger)
        }
        if st?.active == true {
            let tx = hudFormatBytesTotal(st?.bytesTx ?? 0)
            let rx = hudFormatBytesTotal(st?.bytesRx ?? 0)
            return ("运行中 · \(st?.activeConns ?? 0)连接 · ↑\(tx) ↓\(rx)", palette.statusSuccess)
        }
        return ("正在同步映射...", palette.statusWarning)
    }

    private func buildPortForwardExpandedContent(into stack: NSStackView) {
        if config.transportMode == "DIRECT_TCP" {
            let note = HudUiFactory.makeWrappingLabel(
                "直连 TCP 模式未使用加密隧道，暂不支持双向端口映射。",
                size: 11.5,
                color: palette.textMuted
            )
            stack.addArrangedSubview(note)
            note.widthAnchor.constraint(lessThanOrEqualTo: stack.widthAnchor).isActive = true
            return
        }

        let tipLbl = HudUiFactory.makeWrappingLabel("仅绑定 127.0.0.1，修改实时热生效", size: 11, color: palette.textMuted)
        let addBtn = CallbackButton.pill("+ 新增规则", palette: palette, isActionChip: true, fontSize: 11.5, minHeight: 26) { [weak self] in
            self?.openPortForwardRuleModal(editing: nil)
        }
        let headerRow = HudUiFactory.makeSplitRow(left: tipLbl, right: addBtn)
        stack.addArrangedSubview(headerRow)
        headerRow.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

        if telemetry.reverseForwardUnsupported {
            let warn = HudUiFactory.makeWrappingLabel(
                "提示：被控端版本较旧，暂不支持反向端口映射（正向仍可用）。",
                size: 11,
                color: palette.statusWarning
            )
            stack.addArrangedSubview(warn)
            warn.widthAnchor.constraint(lessThanOrEqualTo: stack.widthAnchor).isActive = true
        }

        let statuses = Dictionary(uniqueKeysWithValues: telemetry.portForwardStatuses.map { ($0.ruleId, $0) })
        if telemetry.portForwards.isEmpty {
            let empty = HudUiFactory.makeWrappingLabel(
                "暂无映射规则，点击右上角「+ 新增规则」添加正向或反向端口映射。",
                size: 11.5,
                color: palette.textMuted
            )
            stack.addArrangedSubview(empty)
            empty.widthAnchor.constraint(lessThanOrEqualTo: stack.widthAnchor).isActive = true
        } else {
            for (idx, rule) in telemetry.portForwards.enumerated() {
                let st = statuses[rule.id]
                let isRev = (rule.direction == "reverse")
                let titlePrefix = isRev ? "[反向] " : "[正向] "
                let ruleName = (rule.name?.isEmpty == false) ? rule.name! : "规则 \(idx + 1)"
                let rHost = (rule.remoteHost?.isEmpty == false) ? rule.remoteHost! : "127.0.0.1"
                let lHost = (rule.localHost?.isEmpty == false) ? rule.localHost! : "127.0.0.1"
                let mappingDesc = isRev
                    ? "被控端 127.0.0.1:\(rule.remotePort) -> 控制端 \(lHost):\(rule.localPort)"
                    : "控制端 127.0.0.1:\(rule.localPort) -> 被控端 \(rHost):\(rule.remotePort)"
                let stFmt = formatPortForwardRuleStatus(rule, status: st)

                let ruleCard = HudUiFactory.makeCardContainer(palette: palette, elevated: false, cornerRadius: 8)
                let inner = NSStackView()
                inner.orientation = .vertical
                inner.alignment = .leading
                inner.spacing = 4
                inner.translatesAutoresizingMaskIntoConstraints = false

                var swRowRef: HudToggleRowView?
                let swRow = HudUiFactory.makeToggleRow(
                    title: titlePrefix + ruleName,
                    subtitle: mappingDesc,
                    isOn: rule.enabled,
                    palette: palette
                ) { [weak self] on in
                    guard let self else { return }
                    var updated = self.telemetry.portForwards
                    guard let pos = updated.firstIndex(where: { $0.id == rule.id }) else { return }
                    updated[pos].enabled = on
                    let normalized = hudNormalizePortForwardRules(updated)
                    if let err = hudValidatePortForwardRules(normalized) {
                        swRowRef?.setOn(!on, animated: true)
                        self.showAlertModal(title: "无法启用端口映射", message: err)
                        return
                    }
                    self.telemetry.portForwards = normalized
                    self.delegate?.hudDidRequestPortForwards(normalized)
                    self.rebuildCurrentTabBody()
                }
                swRowRef = swRow
                inner.addArrangedSubview(swRow)
                swRow.widthAnchor.constraint(equalTo: inner.widthAnchor).isActive = true

                let stLbl = HudUiFactory.makeLabel(stFmt.text, size: 11, color: stFmt.color)
                livePortForwardStatusLabels[rule.id] = stLbl

                let editBtn = CallbackButton.pill("编辑", palette: palette, isActionChip: true, fontSize: 11, minHeight: 24) { [weak self] in
                    self?.openPortForwardRuleModal(editing: rule)
                }
                let delBtn = CallbackButton.pill("删除", palette: palette, isActionChip: true, fontSize: 11, minHeight: 24) { [weak self] in
                    guard let self else { return }
                    let updated = hudNormalizePortForwardRules(self.telemetry.portForwards.filter { $0.id != rule.id })
                    self.telemetry.portForwards = updated
                    self.delegate?.hudDidRequestPortForwards(updated)
                    self.rebuildCurrentTabBody()
                }
                let actionBtns = NSStackView(views: [editBtn, delBtn])
                actionBtns.orientation = .horizontal
                actionBtns.alignment = .centerY
                actionBtns.spacing = 6
                actionBtns.translatesAutoresizingMaskIntoConstraints = false

                let footer = HudUiFactory.makeSplitRow(left: stLbl, right: actionBtns)
                inner.addArrangedSubview(footer)
                footer.widthAnchor.constraint(equalTo: inner.widthAnchor).isActive = true

                ruleCard.addSubview(inner)
                NSLayoutConstraint.activate([
                    inner.topAnchor.constraint(equalTo: ruleCard.topAnchor, constant: 6),
                    inner.bottomAnchor.constraint(equalTo: ruleCard.bottomAnchor, constant: -6),
                    inner.leadingAnchor.constraint(equalTo: ruleCard.leadingAnchor, constant: 8),
                    inner.trailingAnchor.constraint(equalTo: ruleCard.trailingAnchor, constant: -8),
                ])
                stack.addArrangedSubview(ruleCard)
                ruleCard.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            }
        }
    }

    private func closeAlertModal() {
        alertModalBackdropView?.removeFromSuperview()
        alertModalBackdropView = nil
        alertModalCardView = nil
        alertModalCancelHandler = nil
        if !isPanelOpen {
            removeEscMonitor()
        }
        refreshModalUI()
    }

    func showAlertModal(
        title: String,
        message: String,
        badgeText: String = "提示",
        isDanger: Bool = false,
        buttonTitle: String = "确定",
        onConfirm: (() -> Void)? = nil
    ) {
        closeAlertModal()

        let backdrop = NSView()
        backdrop.wantsLayer = true
        backdrop.layer?.backgroundColor = palette.scrim.cgColor
        backdrop.translatesAutoresizingMaskIntoConstraints = false

        let card = PanelRootView()
        card.wantsLayer = true
        card.layer?.backgroundColor = palette.panelSurface.cgColor
        card.layer?.borderColor = palette.panelBorder.cgColor
        card.layer?.borderWidth = 1.2
        card.layer?.cornerRadius = 16
        card.layer?.shadowColor = NSColor.black.cgColor
        card.layer?.shadowOpacity = 0.40
        card.layer?.shadowRadius = 18
        card.layer?.shadowOffset = NSSize(width: 0, height: -4)
        card.translatesAutoresizingMaskIntoConstraints = false

        let toneColor = isDanger ? palette.statusDanger : palette.statusWarning
        let badgeBg = isDanger ? palette.dangerCardBg : palette.warnCardBg
        let badgeBorder = isDanger ? palette.dangerCardBorder : palette.warnCardBorder

        let badge = NSView()
        badge.wantsLayer = true
        badge.layer?.backgroundColor = badgeBg.cgColor
        badge.layer?.borderColor = badgeBorder.cgColor
        badge.layer?.borderWidth = 1
        badge.layer?.cornerRadius = 12
        badge.translatesAutoresizingMaskIntoConstraints = false

        let dot = NSView()
        dot.wantsLayer = true
        dot.layer?.cornerRadius = 3.5
        dot.layer?.backgroundColor = toneColor.cgColor
        dot.translatesAutoresizingMaskIntoConstraints = false

        let badgeLbl = HudUiFactory.makeLabel(badgeText, size: 11, weight: .semibold, color: toneColor)
        badge.addSubview(dot)
        badge.addSubview(badgeLbl)
        NSLayoutConstraint.activate([
            badge.heightAnchor.constraint(equalToConstant: 24),
            dot.widthAnchor.constraint(equalToConstant: 7),
            dot.heightAnchor.constraint(equalToConstant: 7),
            dot.leadingAnchor.constraint(equalTo: badge.leadingAnchor, constant: 10),
            dot.centerYAnchor.constraint(equalTo: badge.centerYAnchor),
            badgeLbl.leadingAnchor.constraint(equalTo: dot.trailingAnchor, constant: 5),
            badgeLbl.trailingAnchor.constraint(equalTo: badge.trailingAnchor, constant: -10),
            badgeLbl.centerYAnchor.constraint(equalTo: badge.centerYAnchor),
        ])

        let titleLbl = HudUiFactory.makeLabel(title, size: 15, weight: .semibold, color: palette.textPrimary)
        titleLbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let msgLbl = HudUiFactory.makeWrappingLabel(message, size: 12, color: palette.textSecondary)
        msgLbl.alignment = .left

        let okBtn = CallbackButton.make(
            title: buttonTitle,
            palette: palette,
            variant: .primaryFill,
            fontSize: 12,
            cornerRadius: 9,
            minHeight: 34
        ) { [weak self] in
            self?.closeAlertModal()
            onConfirm?()
        }
        okBtn.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let okMinW = okBtn.widthAnchor.constraint(greaterThanOrEqualToConstant: 96)
        okMinW.priority = NSLayoutConstraint.Priority(480)
        okMinW.isActive = true

        let btnSpacer = NSView()
        btnSpacer.translatesAutoresizingMaskIntoConstraints = false
        btnSpacer.setContentHuggingPriority(.defaultLow, for: .horizontal)

        let btnRow = NSStackView(views: [btnSpacer, okBtn])
        btnRow.orientation = .horizontal
        btnRow.alignment = .centerY
        btnRow.translatesAutoresizingMaskIntoConstraints = false

        let stack = NSStackView(views: [badge, titleLbl, msgLbl, btnRow])
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 0
        stack.setCustomSpacing(10, after: badge)
        stack.setCustomSpacing(6, after: titleLbl)
        stack.setCustomSpacing(14, after: msgLbl)
        stack.translatesAutoresizingMaskIntoConstraints = false

        card.addSubview(stack)
        backdrop.addSubview(card)
        overlayView.addSubview(backdrop, positioned: .below, relativeTo: toastView)

        let prefWidth = card.widthAnchor.constraint(equalToConstant: 360)
        prefWidth.priority = NSLayoutConstraint.Priority(490)

        NSLayoutConstraint.activate([
            backdrop.topAnchor.constraint(equalTo: overlayView.topAnchor),
            backdrop.bottomAnchor.constraint(equalTo: overlayView.bottomAnchor),
            backdrop.leadingAnchor.constraint(equalTo: overlayView.leadingAnchor),
            backdrop.trailingAnchor.constraint(equalTo: overlayView.trailingAnchor),

            card.centerXAnchor.constraint(equalTo: backdrop.centerXAnchor),
            card.centerYAnchor.constraint(equalTo: backdrop.centerYAnchor),
            card.leadingAnchor.constraint(greaterThanOrEqualTo: backdrop.leadingAnchor, constant: 16),
            card.trailingAnchor.constraint(lessThanOrEqualTo: backdrop.trailingAnchor, constant: -16),
            prefWidth,

            stack.topAnchor.constraint(equalTo: card.topAnchor, constant: 18),
            stack.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -20),
            stack.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 20),
            stack.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -20),

            titleLbl.widthAnchor.constraint(lessThanOrEqualTo: stack.widthAnchor),
            msgLbl.widthAnchor.constraint(equalTo: stack.widthAnchor),
            btnRow.widthAnchor.constraint(equalTo: stack.widthAnchor),
        ])

        alertModalBackdropView = backdrop
        alertModalCardView = card
        alertModalCancelHandler = { [weak self] in
            self?.closeAlertModal()
            onConfirm?()
        }
        installEscMonitor()
        refreshModalUI()
    }

    private func closePortForwardRuleModal() {
        pfModalBackdropView?.removeFromSuperview()
        pfModalBackdropView = nil
        pfModalCancelHandler = nil
    }

    private func openPortForwardRuleModal(editing: ViewerPortForwardRule?) {
        closePortForwardRuleModal()

        let isEdit = (editing != nil)
        var isReverse = (editing?.direction == "reverse")
        if !isEdit && telemetry.reverseForwardUnsupported {
            isReverse = false
        }

        let backdrop = NSView()
        backdrop.wantsLayer = true
        backdrop.layer?.backgroundColor = palette.scrim.cgColor
        backdrop.translatesAutoresizingMaskIntoConstraints = false

        let card = PanelRootView()
        card.wantsLayer = true
        card.layer?.backgroundColor = palette.panelSurface.cgColor
        card.layer?.borderColor = palette.panelBorder.cgColor
        card.layer?.borderWidth = 1
        card.layer?.cornerRadius = 14
        card.layer?.shadowColor = NSColor.black.cgColor
        card.layer?.shadowOpacity = 0.40
        card.layer?.shadowRadius = 18
        card.layer?.shadowOffset = NSSize(width: 0, height: -4)
        card.translatesAutoresizingMaskIntoConstraints = false

        let titleLbl = HudUiFactory.makeLabel(
            isEdit ? "编辑 TCP 端口映射规则" : "新增 TCP 端口映射规则",
            size: 15,
            weight: .semibold,
            color: palette.textPrimary
        )
        let subLbl = HudUiFactory.makeLabel(
            "仅绑定 127.0.0.1 回环地址 · 保存后实时热生效",
            size: 11.5,
            weight: .regular,
            color: palette.textMuted
        )
        let closeXBtn = CallbackButton.make(
            title: "取消",
            palette: palette,
            variant: .text,
            fontSize: 12,
            cornerRadius: 7,
            minHeight: 26
        ) { [weak self] in
            self?.closePortForwardRuleModal()
        }
        let headerRow = HudUiFactory.makeSplitRow(left: titleLbl, right: closeXBtn)
        let headerDiv = HudUiFactory.makeDivider(palette: palette)

        let formCard = HudUiFactory.makeCardContainer(palette: palette, elevated: false, cornerRadius: 11)
        let formStack = NSStackView()
        formStack.orientation = .vertical
        formStack.alignment = .leading
        formStack.spacing = 10
        formStack.translatesAutoresizingMaskIntoConstraints = false

        let dirTitleLbl = HudUiFactory.makeLabel("映射方向", size: 11.5, weight: .medium, color: palette.textSecondary)
        let reverseAllowed = isEdit || !telemetry.reverseForwardUnsupported

        let defaultHost: String
        if let editing {
            let h = isReverse ? (editing.localHost ?? "") : (editing.remoteHost ?? "")
            defaultHost = h.isEmpty ? "127.0.0.1" : h
        } else {
            defaultHost = "127.0.0.1"
        }

        let nameTitleLbl = HudUiFactory.makeLabel("规则名称（可选）", size: 11.5, weight: .medium, color: palette.textSecondary)
        let nameField = HudMonochromeTextField(
            text: editing?.name ?? "",
            placeholder: "例如 Web / SSH（可选）",
            palette: palette
        )

        let localPortTitleLbl = HudUiFactory.makeLabel("", size: 11.5, weight: .medium, color: palette.textSecondary)
        let remotePortTitleLbl = HudUiFactory.makeLabel("", size: 11.5, weight: .medium, color: palette.textSecondary)
        let arrowLbl = HudUiFactory.makeLabel("→", size: 14, weight: .semibold, color: palette.textMuted)
        arrowLbl.alignment = .center

        let lpText = (editing?.localPort ?? 0) > 0 ? "\(editing!.localPort)" : ""
        let rpText = (editing?.remotePort ?? 0) > 0 ? "\(editing!.remotePort)" : ""
        let localPortField = HudMonochromeTextField(
            text: lpText,
            placeholder: "如 18080",
            palette: palette,
            monospaced: true
        )
        let remotePortField = HudMonochromeTextField(
            text: rpText,
            placeholder: "如 8080",
            palette: palette,
            monospaced: true
        )

        let hostTitleLbl = HudUiFactory.makeLabel("", size: 11.5, weight: .medium, color: palette.textSecondary)
        let hostField = HudMonochromeTextField(
            text: defaultHost,
            placeholder: "127.0.0.1",
            palette: palette,
            monospaced: true
        )

        let previewBox = HudUiFactory.makeCardContainer(palette: palette, elevated: true, cornerRadius: 8)
        let previewLbl = HudUiFactory.makeWrappingLabel("", size: 11, weight: .regular, color: palette.textSecondary)
        previewBox.addSubview(previewLbl)
        NSLayoutConstraint.activate([
            previewLbl.topAnchor.constraint(equalTo: previewBox.topAnchor, constant: 8),
            previewLbl.bottomAnchor.constraint(equalTo: previewBox.bottomAnchor, constant: -8),
            previewLbl.leadingAnchor.constraint(equalTo: previewBox.leadingAnchor, constant: 10),
            previewLbl.trailingAnchor.constraint(equalTo: previewBox.trailingAnchor, constant: -10),
        ])

        let errBox = NSView()
        errBox.wantsLayer = true
        errBox.layer?.backgroundColor = palette.dangerCardBg.cgColor
        errBox.layer?.borderColor = palette.dangerCardBorder.cgColor
        errBox.layer?.borderWidth = 1
        errBox.layer?.cornerRadius = 8
        errBox.isHidden = true
        errBox.translatesAutoresizingMaskIntoConstraints = false
        let errLbl = HudUiFactory.makeWrappingLabel("", size: 11.5, weight: .medium, color: palette.statusDanger)
        errBox.addSubview(errLbl)
        NSLayoutConstraint.activate([
            errLbl.topAnchor.constraint(equalTo: errBox.topAnchor, constant: 7),
            errLbl.bottomAnchor.constraint(equalTo: errBox.bottomAnchor, constant: -7),
            errLbl.leadingAnchor.constraint(equalTo: errBox.leadingAnchor, constant: 10),
            errLbl.trailingAnchor.constraint(equalTo: errBox.trailingAnchor, constant: -10),
        ])

        let showInlineError: (String?) -> Void = { [weak errLbl, weak errBox] msg in
            guard let errLbl, let errBox else { return }
            if let msg, !msg.isEmpty {
                errLbl.stringValue = msg
                errBox.isHidden = false
            } else {
                errLbl.stringValue = ""
                errBox.isHidden = true
            }
        }

        let refreshDynamicCopy = { [weak localPortField, weak remotePortField, weak hostField, weak localPortTitleLbl, weak remotePortTitleLbl, weak arrowLbl, weak hostTitleLbl, weak previewLbl] in
            let lpStr = localPortField?.stringValue.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let rpStr = remotePortField?.stringValue.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let hostStr = hostField?.stringValue.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let lpDisp = lpStr.isEmpty ? "控制端端口" : lpStr
            let rpDisp = rpStr.isEmpty ? "被控端端口" : rpStr
            let hDisp = hostStr.isEmpty ? "127.0.0.1" : hostStr

            if isReverse {
                localPortTitleLbl?.stringValue = "控制端端口（目标）"
                remotePortTitleLbl?.stringValue = "被控端端口（监听）"
                arrowLbl?.stringValue = "←"
                hostTitleLbl?.stringValue = "控制端目标地址（通常 127.0.0.1）"
                previewLbl?.stringValue = "被控端监听 127.0.0.1:\(rpDisp)  →  转发至 本机 \(hDisp):\(lpDisp)"
            } else {
                localPortTitleLbl?.stringValue = "控制端端口（监听）"
                remotePortTitleLbl?.stringValue = "被控端端口（目标）"
                arrowLbl?.stringValue = "→"
                hostTitleLbl?.stringValue = "被控端目标地址（通常 127.0.0.1）"
                previewLbl?.stringValue = "控制端监听 127.0.0.1:\(lpDisp)  →  转发至 被控端 \(hDisp):\(rpDisp)"
            }
        }

        weak var dirBarRef: HudSegmentedBar?
        let dirBar = HudSegmentedBar(
            options: [
                HudSegmentedBar.Option(title: "正向（本地 → 远端）", selected: !isReverse) {
                    isReverse = false
                    dirBarRef?.setSelectedIndex(0)
                    showInlineError(nil)
                    refreshDynamicCopy()
                },
                HudSegmentedBar.Option(title: "反向（远端 → 本地）", selected: isReverse, enabled: reverseAllowed) {
                    isReverse = true
                    dirBarRef?.setSelectedIndex(1)
                    showInlineError(nil)
                    refreshDynamicCopy()
                },
            ],
            palette: palette
        )
        dirBarRef = dirBar

        let submitRule = { [weak self, weak nameField, weak localPortField, weak remotePortField, weak hostField] in
            guard let self else { return }
            if isReverse && self.telemetry.reverseForwardUnsupported && !isEdit {
                showInlineError("当前被控端版本暂不支持反向端口映射")
                return
            }
            let lpStr = localPortField?.stringValue.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let rpStr = remotePortField?.stringValue.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            guard let lp = Int(lpStr), let rp = Int(rpStr), (1...65535).contains(lp), (1...65535).contains(rp) else {
                showInlineError("请填写 1 ~ 65535 之间的有效端口号")
                return
            }
            let nameStr = nameField?.stringValue.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let hostRaw = hostField?.stringValue.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let targetHost = hostRaw.isEmpty ? "127.0.0.1" : hostRaw
            let ruleId = (editing?.id.isEmpty == false) ? editing!.id : "pf-\(UUID().uuidString.prefix(8).lowercased())"
            let newRule = ViewerPortForwardRule(
                id: ruleId,
                name: nameStr.isEmpty ? nil : nameStr,
                direction: isReverse ? "reverse" : "forward",
                enabled: editing?.enabled ?? true,
                localPort: lp,
                remotePort: rp,
                remoteHost: isReverse ? "127.0.0.1" : targetHost,
                localHost: isReverse ? targetHost : "127.0.0.1"
            )
            var candidate = self.telemetry.portForwards
            if isEdit, let idx = candidate.firstIndex(where: { $0.id == ruleId }) {
                candidate[idx] = newRule
            } else {
                candidate.append(newRule)
            }
            let normalized = hudNormalizePortForwardRules(candidate)
            if let errMsg = hudValidatePortForwardRules(normalized) {
                showInlineError(errMsg)
                return
            }
            self.telemetry.portForwards = normalized
            self.delegate?.hudDidRequestPortForwards(normalized)
            self.closePortForwardRuleModal()
            self.rebuildCurrentTabBody()
            self.showToast(isEdit ? "已保存端口映射规则" : "已新增端口映射规则 :\(lp) ↔ :\(rp)")
        }

        [nameField, localPortField, remotePortField, hostField].forEach { field in
            field.onTextChanged = { _ in
                showInlineError(nil)
                refreshDynamicCopy()
            }
            field.onSubmit = submitRule
            field.onCancel = { [weak self] in
                self?.closePortForwardRuleModal()
            }
        }
        nameField.textField.nextKeyView = localPortField.textField
        localPortField.textField.nextKeyView = remotePortField.textField
        remotePortField.textField.nextKeyView = hostField.textField
        hostField.textField.nextKeyView = nameField.textField

        // 2-column Port Grid with centered direction arrow aligned vertically to inputs
        let portGrid = NSView()
        portGrid.translatesAutoresizingMaskIntoConstraints = false
        portGrid.addSubview(localPortTitleLbl)
        portGrid.addSubview(remotePortTitleLbl)
        portGrid.addSubview(localPortField)
        portGrid.addSubview(arrowLbl)
        portGrid.addSubview(remotePortField)
        NSLayoutConstraint.activate([
            localPortTitleLbl.topAnchor.constraint(equalTo: portGrid.topAnchor),
            localPortTitleLbl.leadingAnchor.constraint(equalTo: localPortField.leadingAnchor),
            localPortTitleLbl.trailingAnchor.constraint(lessThanOrEqualTo: localPortField.trailingAnchor),

            remotePortTitleLbl.topAnchor.constraint(equalTo: portGrid.topAnchor),
            remotePortTitleLbl.leadingAnchor.constraint(equalTo: remotePortField.leadingAnchor),
            remotePortTitleLbl.trailingAnchor.constraint(lessThanOrEqualTo: remotePortField.trailingAnchor),

            localPortField.topAnchor.constraint(equalTo: localPortTitleLbl.bottomAnchor, constant: 5),
            localPortField.leadingAnchor.constraint(equalTo: portGrid.leadingAnchor),
            localPortField.bottomAnchor.constraint(equalTo: portGrid.bottomAnchor),

            arrowLbl.leadingAnchor.constraint(equalTo: localPortField.trailingAnchor, constant: 6),
            arrowLbl.trailingAnchor.constraint(equalTo: remotePortField.leadingAnchor, constant: -6),
            arrowLbl.widthAnchor.constraint(equalToConstant: 18),
            arrowLbl.centerYAnchor.constraint(equalTo: localPortField.centerYAnchor),

            remotePortField.topAnchor.constraint(equalTo: localPortField.topAnchor),
            remotePortField.trailingAnchor.constraint(equalTo: portGrid.trailingAnchor),
            remotePortField.widthAnchor.constraint(equalTo: localPortField.widthAnchor),
            remotePortField.bottomAnchor.constraint(equalTo: portGrid.bottomAnchor),
        ])

        formStack.addArrangedSubview(dirTitleLbl)
        formStack.addArrangedSubview(dirBar)
        dirBar.widthAnchor.constraint(equalTo: formStack.widthAnchor).isActive = true

        if telemetry.reverseForwardUnsupported {
            let warnLbl = HudUiFactory.makeWrappingLabel(
                "提示：被控端版本较旧，仅支持正向映射（控制端 → 被控端）",
                size: 11,
                color: palette.statusWarning
            )
            formStack.addArrangedSubview(warnLbl)
            warnLbl.widthAnchor.constraint(lessThanOrEqualTo: formStack.widthAnchor).isActive = true
        }

        formStack.addArrangedSubview(nameTitleLbl)
        formStack.addArrangedSubview(nameField)
        nameField.widthAnchor.constraint(equalTo: formStack.widthAnchor).isActive = true

        formStack.addArrangedSubview(portGrid)
        portGrid.widthAnchor.constraint(equalTo: formStack.widthAnchor).isActive = true

        formStack.addArrangedSubview(hostTitleLbl)
        formStack.addArrangedSubview(hostField)
        hostField.widthAnchor.constraint(equalTo: formStack.widthAnchor).isActive = true

        formStack.addArrangedSubview(previewBox)
        previewBox.widthAnchor.constraint(equalTo: formStack.widthAnchor).isActive = true

        formCard.addSubview(formStack)
        NSLayoutConstraint.activate([
            formStack.topAnchor.constraint(equalTo: formCard.topAnchor, constant: 12),
            formStack.bottomAnchor.constraint(equalTo: formCard.bottomAnchor, constant: -12),
            formStack.leadingAnchor.constraint(equalTo: formCard.leadingAnchor, constant: 12),
            formStack.trailingAnchor.constraint(equalTo: formCard.trailingAnchor, constant: -12),
        ])

        let cancelBtn = CallbackButton.pill("取消", palette: palette, isActionChip: true, fontSize: 12, minHeight: 34) { [weak self] in
            self?.closePortForwardRuleModal()
        }
        let saveBtn = CallbackButton.pill("保存规则", palette: palette, accentFill: true, fontSize: 12, minHeight: 34) {
            submitRule()
        }
        cancelBtn.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        saveBtn.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let cancelMinW = cancelBtn.widthAnchor.constraint(greaterThanOrEqualToConstant: 78)
        cancelMinW.priority = NSLayoutConstraint.Priority(480)
        cancelMinW.isActive = true
        let saveMinW = saveBtn.widthAnchor.constraint(greaterThanOrEqualToConstant: 96)
        saveMinW.priority = NSLayoutConstraint.Priority(480)
        saveMinW.isActive = true

        let btnSpacer = NSView()
        btnSpacer.translatesAutoresizingMaskIntoConstraints = false
        btnSpacer.setContentHuggingPriority(.defaultLow, for: .horizontal)

        let btnRow = NSStackView(views: [btnSpacer, cancelBtn, saveBtn])
        btnRow.orientation = .horizontal
        btnRow.distribution = .fill
        btnRow.alignment = .centerY
        btnRow.spacing = 8
        btnRow.translatesAutoresizingMaskIntoConstraints = false

        let outerStack = NSStackView()
        outerStack.orientation = .vertical
        outerStack.alignment = .leading
        outerStack.spacing = 10
        outerStack.translatesAutoresizingMaskIntoConstraints = false
        outerStack.addArrangedSubview(headerRow)
        outerStack.addArrangedSubview(subLbl)
        outerStack.addArrangedSubview(headerDiv)
        outerStack.addArrangedSubview(formCard)
        outerStack.addArrangedSubview(errBox)
        outerStack.addArrangedSubview(btnRow)

        [headerRow, headerDiv, formCard, errBox, btnRow].forEach {
            $0.widthAnchor.constraint(equalTo: outerStack.widthAnchor).isActive = true
        }

        card.addSubview(outerStack)
        backdrop.addSubview(card)
        overlayView.addSubview(backdrop, positioned: .below, relativeTo: toastView)

        let prefWidth = card.widthAnchor.constraint(equalToConstant: 400)
        prefWidth.priority = NSLayoutConstraint.Priority(490)

        NSLayoutConstraint.activate([
            backdrop.topAnchor.constraint(equalTo: overlayView.topAnchor),
            backdrop.bottomAnchor.constraint(equalTo: overlayView.bottomAnchor),
            backdrop.leadingAnchor.constraint(equalTo: overlayView.leadingAnchor),
            backdrop.trailingAnchor.constraint(equalTo: overlayView.trailingAnchor),

            card.centerXAnchor.constraint(equalTo: backdrop.centerXAnchor),
            card.centerYAnchor.constraint(equalTo: backdrop.centerYAnchor),
            card.leadingAnchor.constraint(greaterThanOrEqualTo: backdrop.leadingAnchor, constant: 14),
            card.trailingAnchor.constraint(lessThanOrEqualTo: backdrop.trailingAnchor, constant: -14),
            prefWidth,

            outerStack.topAnchor.constraint(equalTo: card.topAnchor, constant: 14),
            outerStack.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -14),
            outerStack.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 16),
            outerStack.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -16),
        ])

        pfModalBackdropView = backdrop
        pfModalCancelHandler = { [weak self] in
            self?.closePortForwardRuleModal()
        }
        refreshDynamicCopy()
        overlayView.layoutSubtreeIfNeeded()
        localPortField.focusInput()
    }

    private func updateLiveNetworkMetrics() {
        for rt in telemetry.routes where rt.relayDisabled != true {
            if let rowView = liveRouteRowViews[hudRouteStructuralKey(rt)] {
                let display = formatRouteDisplayMetrics(rt)
                rowView.updateMetrics(rightText: display.rightText, dotColor: display.dotColor)
            }
        }
        livePortForwardNavRow?.setValueText(formatPortForwardNavSummary())
        if !livePortForwardStatusLabels.isEmpty {
            let statuses = Dictionary(uniqueKeysWithValues: telemetry.portForwardStatuses.map { ($0.ruleId, $0) })
            for rule in telemetry.portForwards {
                if let lbl = livePortForwardStatusLabels[rule.id] {
                    let stFmt = formatPortForwardRuleStatus(rule, status: statuses[rule.id])
                    lbl.stringValue = stFmt.text
                    lbl.textColor = stFmt.color
                }
            }
        }
        guard liveMetricValueLabels.count == 6, liveMetricDetailLabels.count == 6 else { return }
        let isStream = hudIsStreamSession(config)

        let rttText = telemetry.rttMs >= 0 ? String(format: "%.1f ms", telemetry.rttMs) : "--"
        let minRttText = telemetry.minRttMs >= 0 ? String(format: "最小 %.1f ms", telemetry.minRttMs) : "最小 --"
        let jitLossVal = telemetry.rttMs >= 0
            ? String(format: "%.2f%% · ±%.1f ms", max(0, telemetry.lossPct), max(0, telemetry.jitterMs))
            : String(format: "%.2f%% · --", max(0, telemetry.lossPct))
        let retransDet = "重传 \(hudResolveEffectiveRetransTotal(telemetry: telemetry))"

        let effRx = hudResolveEffectiveRxBytesPerSec(cfg: config, telemetry: telemetry)
        let rxRate = hudFormatBitrateSpaced(effRx)
        let txRate = hudFormatBitrateSpaced(telemetry.txBytesPerSec)
        let rxTot = "累计 \(hudFormatBytesTotal(telemetry.totalRxBytes))"
        let txTot = "累计 \(hudFormatBytesTotal(telemetry.totalTxBytes))"

        let codecLbl = hudResolveCodecLabel(cfg: config, telemetry: telemetry)
        let fpsVal: String
        if isStream {
            let f = telemetry.decodeFps > 0.5 ? telemetry.decodeFps : Double(config.streamFps)
            fpsVal = String(format: "%.0f fps", max(0, f))
        } else {
            fpsVal = "RDP 桌面"
        }
        let resDetail = "\(currentActualWidth)×\(currentActualHeight) · \(codecLbl)"

        let elapsed = hudFormatElapsedHms(Int(max(0, Date().timeIntervalSince1970 - startedTimestampSec)))
        let durNet = "\(elapsed) · \(localNetworkLabel)"
        let activeClean = hudFormatRouteAddrForDisplay(telemetry.activeAddr)
        let hostClean = hudFormatRouteAddrForDisplay(config.host)
        let peerDet = !activeClean.isEmpty ? activeClean : (telemetry.modeLabel.isEmpty ? hostClean : telemetry.modeLabel)

        let values = [rttText, jitLossVal, rxRate, txRate, fpsVal, durNet]
        let details = [minRttText, retransDet, rxTot, txTot, resDetail, peerDet]
        let alertFlags = [
            telemetry.rttMs > HudAlertThresholds.rttAlertMs,
            telemetry.lossPct > HudAlertThresholds.lossAlertPercent,
            false, false, false, false,
        ]

        for i in 0..<6 {
            liveMetricValueLabels[i].stringValue = values[i]
            liveMetricValueLabels[i].textColor = alertFlags[i] ? palette.statusDanger : palette.textPrimary
            liveMetricDetailLabels[i].stringValue = details[i]
        }
    }

    // MARK: - PAGE 6: P2P 设置

    private func buildP2PPage() {
        let rawPrewarm = config.idlePrewarmMode.isEmpty ? "lan" : config.idlePrewarmMode
        let curPrewarm = (rawPrewarm == "light") ? "lan" : rawPrewarm
        let rawStrength = config.punchStrength.isEmpty
            ? (config.aggressivePunch ? "auto" : "gentle")
            : config.punchStrength
        let curStrength = (rawStrength == "standard") ? "gentle" : rawStrength
        let isP2PMode = (config.transportMode.isEmpty || config.transportMode == "P2P_FIRST")

        addCard(paddingH: 12, paddingV: 10) { stack in
            if !isP2PMode {
                let notice = HudUiFactory.makeWrappingLabel(
                    "当前传输模式非「UDP P2P」，以下 P2P 策略仅在「P2P 直连」模式下生效。",
                    size: 11.5,
                    color: palette.statusWarning
                )
                stack.addArrangedSubview(notice)
                notice.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            }

            let preTitle = HudUiFactory.makeLabel("预热策略", size: 13, weight: .medium, color: palette.textPrimary)
            stack.addArrangedSubview(preTitle)
            preTitle.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

            let preOptions: [(String, String, String)] = [
                ("off", "关闭", "未远控时不建立后台长连接或预打洞，用到时再建立连接或打洞"),
                ("lan", "仅局域网", "在局域网或虚拟局域网内自动建立后台长连接，不在公网建立新连接或预打洞"),
                ("full", "完整", "自动建立后台长连接或预打洞"),
            ]
            let preBar = HudSegmentedBar(
                options: preOptions.map { val, title, _ in
                    HudSegmentedBar.Option(title: title, selected: curPrewarm == val) { [weak self] in
                        guard let self else { return }
                        self.config.idlePrewarmMode = val
                        self.delegate?.hudDidRequestApplyNetworkConfig(
                            ViewerNetworkConfigUpdate(reconnectNow: false, idlePrewarmMode: val)
                        )
                        self.rebuildCurrentTabBody()
                    }
                },
                palette: palette
            )
            stack.addArrangedSubview(preBar)
            preBar.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

            for (val, title, desc) in preOptions {
                let selected = (curPrewarm == val)
                let hint = HudUiFactory.makeWrappingLabel(
                    "\(title)：\(desc)",
                    size: 11,
                    weight: selected ? .medium : .regular,
                    color: selected ? palette.textPrimary : palette.textMuted
                )
                stack.addArrangedSubview(hint)
                hint.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            }

            let div = HudUiFactory.makeDivider(palette: palette)
            stack.addArrangedSubview(div)
            div.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

            let strTitle = HudUiFactory.makeLabel("打洞能力", size: 13, weight: .medium, color: palette.textPrimary)
            stack.addArrangedSubview(strTitle)
            strTitle.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

            let strOptions: [(String, String, String)] = [
                ("auto", "自动", "公网 IPv6 优先，蜂窝流量禁用强力打洞，否则自动强力打洞"),
                ("gentle", "温和", "低速率小范围发包打洞，不自动升级强力打洞"),
                ("aggressive", "强力", "先尝试温和打洞，失败后自动升级为强力打洞"),
            ]
            let strBar = HudSegmentedBar(
                options: strOptions.map { val, title, _ in
                    HudSegmentedBar.Option(title: title, selected: curStrength == val) { [weak self] in
                        guard let self else { return }
                        let agg = (val != "gentle")
                        self.config.punchStrength = val
                        self.config.aggressivePunch = agg
                        self.delegate?.hudDidRequestApplyNetworkConfig(
                            ViewerNetworkConfigUpdate(reconnectNow: false, aggressivePunch: agg, punchStrength: val)
                        )
                        self.rebuildCurrentTabBody()
                    }
                },
                palette: palette
            )
            stack.addArrangedSubview(strBar)
            strBar.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true

            for (val, title, desc) in strOptions {
                let selected = (curStrength == val)
                let hint = HudUiFactory.makeWrappingLabel(
                    "\(title)：\(desc)",
                    size: 11,
                    weight: selected ? .medium : .regular,
                    color: selected ? palette.textPrimary : palette.textMuted
                )
                stack.addArrangedSubview(hint)
                hint.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
            }
        }
    }

    // MARK: - PAGE 7: 声音设置

    private func buildAudioPage() {
        let isStream = hudIsStreamSession(config)
        let curVolume = clampAudioVolume(config.audioVolume)
        let sliderEnabled = isStream && config.redirectAudio

        addCard(paddingH: 12, paddingV: 4) { stack in
            let audioRow = HudUiFactory.makeToggleRow(
                title: "音频重定向",
                subtitle: isStream ? "开启时被控端静音，音频转发到本机播放" : "传统 RDP 模式暂不支持会话内切换",
                isOn: config.redirectAudio,
                isEnabled: isStream,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.redirectAudio = on
                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
                self.rebuildCurrentTabBody()
            }

            let volWrap = NSView()
            volWrap.translatesAutoresizingMaskIntoConstraints = false
            let volStack = NSStackView()
            volStack.orientation = .vertical
            volStack.alignment = .leading
            volStack.spacing = 6
            volStack.translatesAutoresizingMaskIntoConstraints = false

            let volTitleLbl = HudUiFactory.makeLabel(
                "播放音量",
                size: 12.5,
                weight: .regular,
                color: sliderEnabled ? palette.textPrimary : palette.textMuted
            )
            let volValLbl = HudUiFactory.makeLabel(
                "\(curVolume)%",
                size: 11.5,
                weight: .medium,
                color: sliderEnabled ? palette.textSecondary : palette.textMuted,
                monospaced: true
            )
            liveAudioVolumeValueLabel = volValLbl
            let volHeader = HudUiFactory.makeSplitRow(left: volTitleLbl, right: volValLbl)
            let volSlider = HudMonochromeSlider(
                value: Double(curVolume) / 100.0,
                minValue: 0.0,
                maxValue: 1.0,
                isEnabled: sliderEnabled,
                palette: palette
            ) { [weak self] v, ended in
                guard let self else { return }
                let pct = clampAudioVolume(Int((v * 100.0).rounded()))
                self.config.audioVolume = pct
                self.liveAudioVolumeValueLabel?.stringValue = "\(pct)%"
                self.delegate?.hudDidSetAudioVolume(pct, persist: ended)
            }
            volStack.addArrangedSubview(volHeader)
            volStack.addArrangedSubview(volSlider)
            volHeader.widthAnchor.constraint(equalTo: volStack.widthAnchor).isActive = true
            volSlider.widthAnchor.constraint(equalTo: volStack.widthAnchor).isActive = true

            volWrap.addSubview(volStack)
            NSLayoutConstraint.activate([
                volStack.topAnchor.constraint(equalTo: volWrap.topAnchor, constant: 8),
                volStack.bottomAnchor.constraint(equalTo: volWrap.bottomAnchor, constant: -8),
                volStack.leadingAnchor.constraint(equalTo: volWrap.leadingAnchor, constant: 4),
                volStack.trailingAnchor.constraint(equalTo: volWrap.trailingAnchor, constant: -4),
            ])

            let muteUnfocusedRow = HudUiFactory.makeToggleRow(
                title: "失焦时静音",
                subtitle: config.redirectAudio ? "切到其他窗口时自动静音此远控窗口" : "开启音频重定向后生效；切出窗口时自动静音",
                isOn: config.muteWhenUnfocused,
                isEnabled: isStream,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.muteWhenUnfocused = on
                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: false, saveToBridge: true)
            }

            addDividedRows([audioRow, volWrap, muteUnfocusedRow], into: stack)
        }

        if isStream && config.supportsStreamMicrophone {
            let activeCodec = normalizeMicrophoneCodec(config.microphoneCodec)
            addCard(paddingH: 12, paddingV: 4) { stack in
                let micRow = HudUiFactory.makeToggleRow(
                    title: "麦克风重定向",
                    subtitle: isViewOnly ? "请先退出仅观看" : micState.hint(isLinuxHost: config.isHostLinux, isMacHost: config.isHostDarwin),
                    isOn: micState.enabled,
                    isEnabled: !isViewOnly,
                    palette: palette
                ) { [weak self] on in
                    self?.delegate?.hudDidToggleMicrophone(on)
                }

                let showMicFloatingRow = HudUiFactory.makeToggleRow(
                    title: "显示麦克风悬浮按钮",
                    subtitle: "在界面右侧显示快捷开关与实时环形音量指示",
                    isOn: config.showMicFloatingButton,
                    isEnabled: true,
                    palette: palette
                ) { [weak self] on in
                    guard let self else { return }
                    self.config.showMicFloatingButton = on
                    self.delegate?.hudDidToggleShowMicFloating(on)
                    self.syncCapsuleAppearance()
                }

                let codecWrap = NSView()
                codecWrap.translatesAutoresizingMaskIntoConstraints = false
                let codecStack = NSStackView()
                codecStack.orientation = .vertical
                codecStack.alignment = .leading
                codecStack.spacing = 6
                codecStack.translatesAutoresizingMaskIntoConstraints = false

                let codecTitle = HudUiFactory.makeLabel("麦克风编码", size: 12.5, weight: .regular, color: palette.textPrimary)
                let codecBar = HudSegmentedBar(
                    options: [
                        HudSegmentedBar.Option(title: "PCM", selected: activeCodec == "pcm") { [weak self] in
                            guard let self else { return }
                            self.config.microphoneCodec = "pcm"
                            self.delegate?.hudDidSetMicrophoneCodec("pcm")
                            self.rebuildCurrentTabBody()
                        },
                        HudSegmentedBar.Option(title: "Opus", selected: activeCodec == "opus") { [weak self] in
                            guard let self else { return }
                            self.config.microphoneCodec = "opus"
                            self.delegate?.hudDidSetMicrophoneCodec("opus")
                            self.rebuildCurrentTabBody()
                        },
                    ],
                    palette: palette
                )
                let codecHint = HudUiFactory.makeWrappingLabel(
                    activeCodec == "opus"
                        ? "Opus 压缩：弱网更稳、延迟略高"
                        : "PCM 原声：无损最低延迟",
                    size: 11,
                    color: palette.textMuted
                )

                codecStack.addArrangedSubview(codecTitle)
                codecStack.addArrangedSubview(codecBar)
                codecStack.addArrangedSubview(codecHint)
                codecBar.widthAnchor.constraint(equalTo: codecStack.widthAnchor).isActive = true
                codecHint.widthAnchor.constraint(equalTo: codecStack.widthAnchor).isActive = true

                codecWrap.addSubview(codecStack)
                NSLayoutConstraint.activate([
                    codecStack.topAnchor.constraint(equalTo: codecWrap.topAnchor, constant: 8),
                    codecStack.bottomAnchor.constraint(equalTo: codecWrap.bottomAnchor, constant: -8),
                    codecStack.leadingAnchor.constraint(equalTo: codecWrap.leadingAnchor, constant: 4),
                    codecStack.trailingAnchor.constraint(equalTo: codecWrap.trailingAnchor, constant: -4),
                ])

                addDividedRows([micRow, showMicFloatingRow, codecWrap], into: stack)
            }
        }
    }

    // MARK: - PAGE 4: 更多设置

    private func buildMorePage() {
        let isStream = hudIsStreamSession(config)

        addCard(paddingH: 12, paddingV: 4) { stack in
            let statsRow = HudUiFactory.makeToggleRow(
                title: "左上角状态监控",
                subtitle: "显示时长、帧率、带宽与网络延迟",
                isOn: showStatsHud,
                palette: palette
            ) { [weak self] on in
                self?.showStatsHud = on
                self?.refreshTelemetryUI()
            }

            let clipRow = HudUiFactory.makeToggleRow(
                title: "剪贴板同步",
                subtitle: isStream ? "允许本机与被控端双向同步剪贴板" : "传统 RDP 模式暂不支持实时切换（请在连接前设置）",
                isOn: isStream && config.redirectClipboard,
                isEnabled: isStream,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.redirectClipboard = on
                self.delegate?.hudDidToggleRedirectClipboard(on)
            }

            let blockRow = HudUiFactory.makeToggleRow(
                title: "阻止被控端输入",
                subtitle: isStream ? "开启后远控时不响应被控端物理键鼠输入" : "传统 RDP 模式暂不支持此功能",
                isOn: isStream && config.blockHostInput,
                isEnabled: isStream,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.blockHostInput = on
                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: true, saveToBridge: true)
            }

            addDividedRows([statsRow, clipRow, blockRow], into: stack)
        }
    }

    // MARK: - PAGE 5: 键鼠与触控

    private func buildInputPage() {
        addSectionTitle("外设与快捷键")
        let axGranted = AXIsProcessTrusted()

        addCard(paddingH: 12, paddingV: 6) { stack in
            let intSub: String
            if config.interceptSystemKeys {
                if interceptTempBypassed {
                    intSub = "已按 Ctrl+Option 暂停 · 点击画面或再按 Ctrl+Option 恢复"
                } else if interceptActive {
                    intSub = "生效中 · 获焦拦截全部非锁定快捷键，Ctrl+Option 暂停"
                } else {
                    intSub = "获焦自动拦截全部快捷键，失焦自动放行"
                }
            } else if config.isHostDarwin {
                intSub = "仅发送普通按键，Cmd / 全局快捷键留在本机"
            } else if config.isHostLinux {
                intSub = "仅发送普通按键，Super / Alt+Tab / 全局快捷键留在本机"
            } else if config.isHostAndroid {
                intSub = "仅发送普通按键，系统快捷键留在本机"
            } else {
                intSub = "仅发送普通按键，Win / Alt+Tab / 全局快捷键留在本机"
            }

            let interceptRow = HudUiFactory.makeToggleRow(
                title: "全键盘按键拦截",
                subtitle: intSub,
                isOn: config.interceptSystemKeys,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.interceptSystemKeys = on
                if !on { self.interceptTempBypassed = false }
                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: false, saveToBridge: true)
                self.rebuildCurrentTabBody()
            }

            var items: [NSView] = [interceptRow]
            if interceptTempBypassed {
                let wrap = NSView()
                wrap.translatesAutoresizingMaskIntoConstraints = false
                let resumeBtn = CallbackButton.pill("恢复全键盘拦截", palette: palette, accentFill: true, fontSize: 12, minHeight: 32) { [weak self] in
                    self?.delegate?.hudDidResumeTempIntercept()
                }
                wrap.addSubview(resumeBtn)
                NSLayoutConstraint.activate([
                    resumeBtn.topAnchor.constraint(equalTo: wrap.topAnchor, constant: 8),
                    resumeBtn.bottomAnchor.constraint(equalTo: wrap.bottomAnchor, constant: -4),
                    resumeBtn.leadingAnchor.constraint(equalTo: wrap.leadingAnchor),
                    resumeBtn.trailingAnchor.constraint(equalTo: wrap.trailingAnchor),
                ])
                items.append(wrap)
            }

            if !axGranted {
                let wrap = NSView()
                wrap.translatesAutoresizingMaskIntoConstraints = false
                let axBtn = CallbackButton.pill("前往系统设置开启“辅助功能”权限（拦截必须）", palette: palette, accentFill: true, fontSize: 11.5, minHeight: 32) {
                    if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility") {
                        NSWorkspace.shared.open(url)
                    }
                }
                wrap.addSubview(axBtn)
                NSLayoutConstraint.activate([
                    axBtn.topAnchor.constraint(equalTo: wrap.topAnchor, constant: 8),
                    axBtn.bottomAnchor.constraint(equalTo: wrap.bottomAnchor, constant: -4),
                    axBtn.leadingAnchor.constraint(equalTo: wrap.leadingAnchor),
                    axBtn.trailingAnchor.constraint(equalTo: wrap.trailingAnchor),
                ])
                items.append(wrap)
            } else {
                let axWrap = NSView()
                axWrap.translatesAutoresizingMaskIntoConstraints = false
                let axOk = HudUiFactory.makeLabel("✓ 已获得 macOS 辅助功能拦截权限", size: 11, weight: .medium, color: palette.statusSuccess)
                axWrap.addSubview(axOk)
                NSLayoutConstraint.activate([
                    axOk.topAnchor.constraint(equalTo: axWrap.topAnchor, constant: 8),
                    axOk.bottomAnchor.constraint(equalTo: axWrap.bottomAnchor, constant: -6),
                    axOk.leadingAnchor.constraint(equalTo: axWrap.leadingAnchor, constant: 4),
                    axOk.trailingAnchor.constraint(lessThanOrEqualTo: axWrap.trailingAnchor, constant: -4),
                ])
                items.append(axWrap)
            }

            addDividedRows(items, into: stack)
        }

        addSectionTitle("Mac 键位映射")
        addCard(paddingH: 12, paddingV: 4) { stack in
            let swapRow = HudUiFactory.makeToggleRow(
                title: "将 Mac Command (⌘) 映射为远程 Ctrl",
                subtitle: config.isHostDarwin
                    ? "当前远端为 macOS，默认建议关闭以 1:1 使用 ⌘C/⌘V"
                    : (config.isHostAndroid
                        ? "控制 Android 设备时开启可用 ⌘C/⌘V/⌘A 发送对应快捷键"
                        : (config.isHostLinux
                            ? "控制 Linux 主机时开启可用习惯的 ⌘C/⌘V 代替 Ctrl+C/V"
                            : "控制 Windows 主机时开启可用习惯的 ⌘C/⌘V 代替 Ctrl+C/V")),
                isOn: config.swapCmdCtrl,
                palette: palette
            ) { [weak self] on in
                guard let self else { return }
                self.config.swapCmdCtrl = on
                self.delegate?.hudDidUpdateConfig(self.config, sendToRemote: false, saveToBridge: false)
            }

            addDividedRows([swapRow], into: stack)
        }
    }

    // MARK: - Helpers (Flow Wrapping, Esc Key Monitor)

    private func makeWrapChipGrid(buttons: [CallbackButton], maxWidth: CGFloat) -> NSView {
        let container = NSStackView()
        container.orientation = .vertical
        container.alignment = .leading
        container.spacing = 6
        container.translatesAutoresizingMaskIntoConstraints = false

        var currentRow = NSStackView()
        currentRow.orientation = .horizontal
        currentRow.spacing = 6
        var currentRowWidth: CGFloat = 0

        for btn in buttons {
            let w = max(44, btn.fittingSize.width)
            if currentRowWidth > 0 && currentRowWidth + 6 + w > maxWidth {
                container.addArrangedSubview(currentRow)
                currentRow = NSStackView()
                currentRow.orientation = .horizontal
                currentRow.spacing = 6
                currentRowWidth = 0
            }
            currentRow.addArrangedSubview(btn)
            currentRowWidth += (currentRowWidth > 0 ? 6 : 0) + w
        }
        if !currentRow.arrangedSubviews.isEmpty {
            container.addArrangedSubview(currentRow)
        }

        let wrapper = NSView()
        wrapper.translatesAutoresizingMaskIntoConstraints = false
        wrapper.addSubview(container)
        NSLayoutConstraint.activate([
            container.topAnchor.constraint(equalTo: wrapper.topAnchor, constant: 6),
            container.bottomAnchor.constraint(equalTo: wrapper.bottomAnchor, constant: -10),
            container.leadingAnchor.constraint(equalTo: wrapper.leadingAnchor),
            container.trailingAnchor.constraint(equalTo: wrapper.trailingAnchor),
        ])
        return wrapper
    }

    private func installEscMonitor() {
        removeEscMonitor()
        escKeyMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
            guard let self else {
                return event
            }
            if let closeAlert = self.alertModalCancelHandler,
               (event.keyCode == 53 || event.keyCode == 36 || event.keyCode == 76) {
                closeAlert()
                return nil
            }
            guard self.isPanelOpen, event.keyCode == 53 else {
                return event
            }
            if let cancelModal = self.pfModalCancelHandler {
                cancelModal()
                return nil
            }
            if self.activeTab != .home {
                self.navigateTo(.home)
            } else {
                self.setPanelOpen(false)
            }
            return nil
        }
    }

    private func removeEscMonitor() {
        if let escKeyMonitor {
            NSEvent.removeMonitor(escKeyMonitor)
            self.escKeyMonitor = nil
        }
    }
}

private final class RouteMonitorRowView: NSView {
    private let palette: HudPalette
    private let isActive: Bool
    private let clickable: Bool
    private let onClick: () -> Void
    private let dotView: NSView
    private let metLbl: NSTextField
    private var hovered: Bool = false
    private var pressed: Bool = false
    private var hoverArea: NSTrackingArea?

    init(
        title: String,
        rightText: String,
        dotColor: NSColor,
        isActive: Bool,
        isReachable: Bool,
        clickable: Bool,
        palette: HudPalette,
        onClick: @escaping () -> Void
    ) {
        self.palette = palette
        self.isActive = isActive
        self.clickable = clickable
        self.onClick = onClick

        let dot = NSView()
        dot.wantsLayer = true
        dot.layer?.cornerRadius = 3
        dot.layer?.backgroundColor = dotColor.cgColor
        dot.translatesAutoresizingMaskIntoConstraints = false
        self.dotView = dot

        let leftColor: NSColor = isActive ? palette.textPrimary : (isReachable ? palette.textSecondary : palette.textMuted)
        let rightColor: NSColor = isActive ? palette.statusSuccess : palette.textMuted
        let titleLbl = HudUiFactory.makeLabel(title, size: 11.5, weight: .medium, color: leftColor)
        titleLbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let met = HudUiFactory.makeLabel(rightText, size: 11, weight: .medium, color: rightColor)
        met.alignment = .right
        met.setContentHuggingPriority(.required, for: .horizontal)
        met.setContentCompressionResistancePriority(.required, for: .horizontal)
        self.metLbl = met

        super.init(frame: .zero)

        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        layer?.cornerRadius = 8
        layer?.borderWidth = 1

        addSubview(dot)
        addSubview(titleLbl)
        addSubview(met)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 30),
            dot.widthAnchor.constraint(equalToConstant: 6),
            dot.heightAnchor.constraint(equalToConstant: 6),
            dot.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 9),
            dot.centerYAnchor.constraint(equalTo: centerYAnchor),

            titleLbl.leadingAnchor.constraint(equalTo: dot.trailingAnchor, constant: 6),
            titleLbl.centerYAnchor.constraint(equalTo: centerYAnchor),

            met.leadingAnchor.constraint(greaterThanOrEqualTo: titleLbl.trailingAnchor, constant: 6),
            met.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -9),
            met.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
        applyColors()
    }

    func updateMetrics(rightText: String, dotColor: NSColor) {
        metLbl.stringValue = rightText
        dotView.layer?.backgroundColor = dotColor.cgColor
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let hoverArea { removeTrackingArea(hoverArea) }
        guard clickable else { return }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        hoverArea = area
    }

    override func mouseEntered(with event: NSEvent) {
        _ = event
        hovered = true
        applyColors()
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        hovered = false
        applyColors()
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func mouseDown(with event: NSEvent) {
        _ = event
        pressed = true
    }

    override func mouseUp(with event: NSEvent) {
        defer { pressed = false }
        guard pressed, clickable else { return }
        let pt = convert(event.locationInWindow, from: nil)
        if bounds.contains(pt) {
            onClick()
        }
    }

    private func applyColors() {
        if isActive {
            layer?.backgroundColor = palette.routeActiveBg.cgColor
            layer?.borderColor = palette.routeActiveBorder.cgColor
        } else if clickable && hovered {
            layer?.backgroundColor = palette.routeHoverBg.cgColor
            layer?.borderColor = palette.borderStrong.cgColor
        } else {
            layer?.backgroundColor = palette.surfaceSubtle.cgColor
            layer?.borderColor = palette.hairlineBorder.cgColor
        }
    }
}

private final class DraggableCapsuleView: NSView {
    var onClick: (() -> Void)?
    var onDraggedDeltaY: ((CGFloat) -> Void)?
    var onDragEnded: (() -> Void)?
    var onHoverChanged: ((Bool) -> Void)?

    private(set) var isHovered: Bool = false
    private var hoverArea: NSTrackingArea?
    private var prevPointScreen: NSPoint?
    private var movedDistance: CGFloat = 0

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let hoverArea { removeTrackingArea(hoverArea) }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        hoverArea = area
    }

    override func mouseEntered(with event: NSEvent) {
        _ = event
        isHovered = true
        onHoverChanged?(true)
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        isHovered = false
        onHoverChanged?(false)
    }

    override func mouseDown(with event: NSEvent) {
        guard let win = window else { return }
        prevPointScreen = win.convertPoint(toScreen: event.locationInWindow)
        movedDistance = 0
    }

    override func mouseDragged(with event: NSEvent) {
        guard let win = window, let prev = prevPointScreen else { return }
        let cur = win.convertPoint(toScreen: event.locationInWindow)
        let dy = cur.y - prev.y
        movedDistance += hypot(cur.x - prev.x, cur.y - prev.y)
        prevPointScreen = cur
        if movedDistance > 4 {
            onDraggedDeltaY?(dy)
        }
    }

    override func mouseUp(with event: NSEvent) {
        _ = event
        if movedDistance <= 4 {
            onClick?()
        } else {
            onDragEnded?()
        }
        prevPointScreen = nil
    }
}

/// Lightweight CoreAnimation 14pt circular loading spinner matching Android SessionStatusModalCard.
private final class HudSpinnerView: NSView {
    private let trackLayer = CAShapeLayer()
    private let arcLayer = CAShapeLayer()
    private var isAnimating: Bool = false

    var tintColor: NSColor = HudPalette.overlayTextPrimary {
        didSet { updateColors() }
    }

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        wantsLayer = true
        setupLayers()
    }

    required init?(coder: NSCoder) {
        super.init(coder: coder)
        wantsLayer = true
        setupLayers()
    }

    private func setupLayers() {
        trackLayer.fillColor = nil
        trackLayer.lineWidth = 2.0
        arcLayer.fillColor = nil
        arcLayer.lineWidth = 2.0
        arcLayer.lineCap = .round
        arcLayer.strokeStart = 0.0
        arcLayer.strokeEnd = 0.70
        layer?.addSublayer(trackLayer)
        layer?.addSublayer(arcLayer)
        updateColors()
    }

    private func updateColors() {
        trackLayer.strokeColor = tintColor.withAlphaComponent(0.22).cgColor
        arcLayer.strokeColor = tintColor.cgColor
    }

    override func layout() {
        super.layout()
        let rect = bounds.insetBy(dx: 1.2, dy: 1.2)
        let path = CGPath(ellipseIn: rect, transform: nil)
        trackLayer.frame = bounds
        trackLayer.path = path
        arcLayer.frame = bounds
        arcLayer.path = path
    }

    func setAnimating(_ animating: Bool) {
        guard isAnimating != animating else { return }
        isAnimating = animating
        if animating {
            let anim = CABasicAnimation(keyPath: "transform.rotation.z")
            anim.fromValue = 0
            anim.toValue = -CGFloat.pi * 2.0
            anim.duration = 1.05
            anim.repeatCount = .infinity
            arcLayer.add(anim, forKey: "ldq_spin")
        } else {
            arcLayer.removeAnimation(forKey: "ldq_spin")
        }
    }
}

/// Flipped CoreGraphics circular orb for the floating microphone toggle with a
/// bottom-start clockwise green level meter integrated into its circular border.
private final class MicFloatingOrbCanvasView: NSView {
    var isHovered: Bool = false {
        didSet { if oldValue != isHovered { needsDisplay = true } }
    }
    var micState: MicrophoneState = .off {
        didSet { if oldValue != micState { needsDisplay = true } }
    }
    var level: CGFloat = 0.0 {
        didSet { if abs(oldValue - level) >= 0.001 { needsDisplay = true } }
    }

    override var isFlipped: Bool { true }
    override var isOpaque: Bool { false }

    override func hitTest(_ point: NSPoint) -> NSView? {
        _ = point
        return nil
    }

    override func draw(_ dirtyRect: NSRect) {
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }
        let sz = min(bounds.width, bounds.height)
        guard sz > 4 else { return }

        let cx = bounds.midX
        let cy = bounds.midY
        let ringStroke: CGFloat = 2.4
        let rFill = max(1, sz * 0.5 - 0.5)
        let rRing = max(1, sz * 0.5 - ringStroke * 0.5)

        let streaming = (micState == .streaming)
        let waiting = (micState == .waiting || micState == .permission)

        // Base dark semi-transparent circular orb
        let bgColor = isHovered ? HudPalette.compactOrbFillHover : HudPalette.compactOrbFill
        ctx.saveGState()
        ctx.setFillColor(bgColor.cgColor)
        ctx.addEllipse(in: CGRect(x: cx - rFill, y: cy - rFill, width: rFill * 2, height: rFill * 2))
        ctx.fillPath()

        // Base circular border track
        let bdColor: NSColor
        if streaming {
            bdColor = NSColor(white: 1.0, alpha: isHovered ? 0.34 : 0.20)
        } else {
            bdColor = isHovered ? HudPalette.compactOrbBorderHover : HudPalette.compactOrbBorder
        }
        ctx.setStrokeColor(bdColor.cgColor)
        ctx.setLineWidth(1.0)
        ctx.addEllipse(in: CGRect(x: cx - rRing, y: cy - rRing, width: rRing * 2, height: rRing * 2))
        ctx.strokePath()

        // Green clockwise ring level meter starting at 6 o'clock (bottom)
        let clampedLevel = streaming ? min(1.0, max(0.0, level)) : 0.0
        if streaming && clampedLevel > 0.004 {
            ctx.setStrokeColor(HudPalette.overlaySuccess.cgColor)
            ctx.setLineWidth(ringStroke)
            ctx.setLineCap(.round)
            if clampedLevel >= 0.995 {
                ctx.addEllipse(in: CGRect(x: cx - rRing, y: cy - rRing, width: rRing * 2, height: rRing * 2))
            } else {
                // In a flipped (Y-down) CGContext, increasing angle (clockwise: false) sweeps visually clockwise:
                // pi/2 (6 o'clock) -> pi (9 o'clock) -> 3*pi/2 (12 o'clock) -> 2*pi (3 o'clock).
                let startAngle = CGFloat.pi * 0.5
                let endAngle = startAngle + clampedLevel * 2.0 * CGFloat.pi
                ctx.addArc(
                    center: CGPoint(x: cx, y: cy),
                    radius: rRing,
                    startAngle: startAngle,
                    endAngle: endAngle,
                    clockwise: false
                )
            }
            ctx.strokePath()
        }
        ctx.restoreGState()

        // Centered microphone icon
        let iconId: HudIconId = (streaming || waiting) ? .micOn : .micOff
        let iconColor: NSColor
        if streaming {
            iconColor = HudPalette.overlaySuccess
        } else if waiting {
            iconColor = HudPalette.overlayWarning
        } else {
            iconColor = HudPalette.overlayTextPrimary
        }
        let iconSize: CGFloat = 21.0
        let iconRect = CGRect(x: cx - iconSize * 0.5, y: cy - iconSize * 0.5, width: iconSize, height: iconSize)
        HudVectorIcons.draw(iconId, in: ctx, rect: iconRect, color: iconColor.cgColor, isFlipped: true)
    }
}
