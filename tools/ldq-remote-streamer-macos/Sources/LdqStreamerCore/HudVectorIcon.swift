import CoreGraphics
import Foundation

/// Vector icon identifiers aligned 1:1 with Windows (`svg_icons_data.hpp`) and Android (`MinimalGlyph`).
public enum HudIconId: Int, CaseIterable, Sendable {
    case controlPanel = 8
    case power = 1
    case fullscreen = 2
    case audioOn = 3
    case audioOff = 4
    case refresh = 5
    case reconnect = 6
    case key = 7
    case navDisplay = 9
    case navInput = 10
    case navSecurity = 11
    case navNetwork = 12
    case navFiles = 13
    case navMore = 14
    case pip = 15
    case rotateScreen = 16
    case viewOnly = 17
    case androidNavRecents = 18
    case androidNavHome = 19
    case androidNavBack = 20
    case chevronLeft = 100
    case chevronRight = 101
    case chevronDown = 102
    case floatingClose = 103
    case floatingRestore = 104
}

/// Cached 1024x1024 vector path builder & CoreGraphics renderer matching Windows `drawHeroIcon` and Android icons.
public enum HudVectorIcons {
    private static let lock = NSLock()
    private static var pathCache: [Int: (path: CGPath, opticalScale: CGFloat)] = [:]

    public static func resolvedPath(for icon: HudIconId) -> (path: CGPath, opticalScale: CGFloat)? {
        lock.lock()
        if let hit = pathCache[icon.rawValue] {
            lock.unlock()
            return hit
        }
        lock.unlock()

        let spec = iconSpec(for: icon)
        guard !spec.paths.isEmpty else { return nil }
        let mutable = CGMutablePath()
        for d in spec.paths {
            guard HudSvgPathParser.append(d: d, into: mutable) else {
                return nil
            }
        }
        guard let frozen = mutable.copy() else { return nil }

        lock.lock()
        pathCache[icon.rawValue] = (frozen, spec.opticalScale)
        lock.unlock()
        return (frozen, spec.opticalScale)
    }

    /// Draws an icon centered in `rect` with SVG top-down 1024x1024 coordinates mapped correctly for CoreGraphics.
    public static func draw(
        _ icon: HudIconId,
        in ctx: CGContext,
        rect: CGRect,
        color: CGColor,
        isFlipped: Bool
    ) {
        let size = min(rect.width, rect.height)
        guard size > 2 else { return }
        let cx = rect.midX
        let cy = rect.midY

        switch icon {
        case .chevronLeft, .chevronRight, .chevronDown:
            drawChevron(icon, in: ctx, cx: cx, cy: cy, size: size, color: color, isFlipped: isFlipped)
            return
        case .floatingClose:
            drawFloatingClose(in: ctx, cx: cx, cy: cy, size: size, color: color)
            return
        case .floatingRestore:
            drawFloatingRestore(in: ctx, cx: cx, cy: cy, size: size, color: color, isFlipped: isFlipped)
            return
        default:
            break
        }

        guard let (path, optScale) = resolvedPath(for: icon) else { return }
        let s = (size / 1024.0) * optScale
        let pivotX: CGFloat = 512.0
        let pivotY: CGFloat = (icon == .androidNavRecents) ? 554.67 : 512.0

        ctx.saveGState()
        if isFlipped {
            ctx.translateBy(x: cx, y: cy)
            ctx.scaleBy(x: s, y: s)
            ctx.translateBy(x: -pivotX, y: -pivotY)
        } else {
            ctx.translateBy(x: cx, y: cy)
            ctx.scaleBy(x: s, y: -s)
            ctx.translateBy(x: -pivotX, y: -pivotY)
        }
        ctx.addPath(path)
        ctx.setFillColor(color)
        ctx.fillPath(using: .winding)
        ctx.restoreGState()

        if icon == .audioOff {
            let baseScale = size / 1024.0
            let strokeW = max(1.4, (64.0 / 1024.0) * size)
            func px(_ u: CGFloat) -> CGFloat { cx + (u - 512.0) * baseScale }
            func py(_ v: CGFloat) -> CGFloat {
                isFlipped ? (cy + (v - 512.0) * baseScale) : (cy - (v - 512.0) * baseScale)
            }
            ctx.saveGState()
            ctx.setStrokeColor(color)
            ctx.setLineWidth(strokeW)
            ctx.setLineCap(.round)
            ctx.move(to: CGPoint(x: px(672), y: py(396)))
            ctx.addLine(to: CGPoint(x: px(892), y: py(628)))
            ctx.move(to: CGPoint(x: px(892), y: py(396)))
            ctx.addLine(to: CGPoint(x: px(672), y: py(628)))
            ctx.strokePath()
            ctx.restoreGState()
        }
    }

    private static func drawChevron(
        _ icon: HudIconId,
        in ctx: CGContext,
        cx: CGFloat,
        cy: CGFloat,
        size: CGFloat,
        color: CGColor,
        isFlipped: Bool
    ) {
        let stroke = max(1.3, size * 0.16)
        let half = size * 0.36
        let yDir: CGFloat = isFlipped ? 1.0 : -1.0

        ctx.saveGState()
        ctx.setStrokeColor(color)
        ctx.setLineWidth(stroke)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)

        switch icon {
        case .chevronDown:
            ctx.move(to: CGPoint(x: cx - half * 1.15, y: cy - half * 0.45 * yDir))
            ctx.addLine(to: CGPoint(x: cx, y: cy + half * 0.55 * yDir))
            ctx.addLine(to: CGPoint(x: cx + half * 1.15, y: cy - half * 0.45 * yDir))
        case .chevronLeft:
            ctx.move(to: CGPoint(x: cx + half * 0.45, y: cy - half * 1.15))
            ctx.addLine(to: CGPoint(x: cx - half * 0.55, y: cy))
            ctx.addLine(to: CGPoint(x: cx + half * 0.45, y: cy + half * 1.15))
        default:
            ctx.move(to: CGPoint(x: cx - half * 0.45, y: cy - half * 1.15))
            ctx.addLine(to: CGPoint(x: cx + half * 0.55, y: cy))
            ctx.addLine(to: CGPoint(x: cx - half * 0.45, y: cy + half * 1.15))
        }
        ctx.strokePath()
        ctx.restoreGState()
    }

    private static func drawFloatingClose(
        in ctx: CGContext,
        cx: CGFloat,
        cy: CGFloat,
        size: CGFloat,
        color: CGColor
    ) {
        let arm = size * 0.30
        let stroke = max(1.8, size * 0.095)
        ctx.saveGState()
        ctx.setStrokeColor(color)
        ctx.setLineWidth(stroke)
        ctx.setLineCap(.round)
        ctx.move(to: CGPoint(x: cx - arm, y: cy - arm))
        ctx.addLine(to: CGPoint(x: cx + arm, y: cy + arm))
        ctx.move(to: CGPoint(x: cx + arm, y: cy - arm))
        ctx.addLine(to: CGPoint(x: cx - arm, y: cy + arm))
        ctx.strokePath()
        ctx.restoreGState()
    }

    /// Matches Windows `hud_overlay.cpp` & Android `FloatingSessionOverlay::createFullscreenDrawable()`.
    private static func drawFloatingRestore(
        in ctx: CGContext,
        cx: CGFloat,
        cy: CGFloat,
        size: CGFloat,
        color: CGColor,
        isFlipped: Bool
    ) {
        let x0 = cx - size * 0.5
        func yAt(_ frac: CGFloat) -> CGFloat {
            isFlipped ? (cy - size * 0.5 + size * frac) : (cy + size * 0.5 - size * frac)
        }
        func rectAt(_ l: CGFloat, _ t: CGFloat, _ r: CGFloat, _ b: CGFloat) -> CGRect {
            CGRect(
                x: x0 + size * l,
                y: isFlipped ? yAt(t) : yAt(b),
                width: size * (r - l),
                height: size * (b - t)
            )
        }

        let sw = max(1.6, size * 0.09)
        ctx.saveGState()
        ctx.setStrokeColor(color)
        ctx.setFillColor(color)
        ctx.setLineWidth(sw)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)

        let outer = rectAt(0.14, 0.20, 0.86, 0.74)
        let outerPath = CGPath(roundedRect: outer, cornerWidth: size * 0.08, cornerHeight: size * 0.08, transform: nil)
        ctx.addPath(outerPath)
        ctx.strokePath()

        let pip = rectAt(0.50, 0.46, 0.90, 0.84)
        let pipPath = CGPath(roundedRect: pip, cornerWidth: size * 0.07, cornerHeight: size * 0.07, transform: nil)
        ctx.addPath(pipPath)
        ctx.fillPath()

        ctx.move(to: CGPoint(x: x0 + size * 0.27, y: yAt(0.33)))
        ctx.addLine(to: CGPoint(x: x0 + size * 0.45, y: yAt(0.50)))
        ctx.move(to: CGPoint(x: x0 + size * 0.27, y: yAt(0.33)))
        ctx.addLine(to: CGPoint(x: x0 + size * 0.40, y: yAt(0.33)))
        ctx.move(to: CGPoint(x: x0 + size * 0.27, y: yAt(0.33)))
        ctx.addLine(to: CGPoint(x: x0 + size * 0.27, y: yAt(0.46)))
        ctx.strokePath()
        ctx.restoreGState()
    }

    private static func iconSpec(for icon: HudIconId) -> (paths: [String], opticalScale: CGFloat) {
        switch icon {
        case .controlPanel:
            return (svgControlPanel, 1.08)
        case .power:
            return (svgPower, 0.94)
        case .fullscreen:
            return (svgFullscreen, 1.40)
        case .audioOn:
            return (svgAudioOn, 1.00)
        case .audioOff:
            return (svgAudioSpeakerOnly, 1.00)
        case .refresh, .reconnect:
            return (svgRefresh, 1.00)
        case .key:
            return (svgKeyboard, 1.00)
        case .navDisplay:
            return (svgNavDisplay, 0.92)
        case .navInput:
            return (svgNavInput, 1.00)
        case .navSecurity:
            return (svgNavSecurity, 0.94)
        case .navNetwork:
            return (svgNavNetwork, 0.96)
        case .navFiles:
            return (svgNavFiles, 0.96)
        case .navMore:
            return (svgNavMore, 1.02)
        case .pip:
            return (svgPip, 1.00)
        case .rotateScreen:
            return (svgRotateScreen, 0.96)
        case .viewOnly:
            return (svgViewOnly, 1.00)
        case .androidNavRecents:
            return (svgAndroidNavRecents, 1.40)
        case .androidNavHome:
            return (svgAndroidNavHome, 0.70)
        case .androidNavBack:
            return (svgAndroidNavBack, 0.72)
        case .chevronLeft, .chevronRight, .chevronDown, .floatingClose, .floatingRestore:
            return ([], 1.0)
        }
    }

    // Exported verbatim from tools/ldq-remote-viewer/svg_icons_data.hpp (1024x1024 grid)
    private static let svgControlPanel = [
        "M 801.792 141.0048 H 224.256 c -45.7728 0 -82.944 37.4784 -82.944 83.6608 v 453.632 c 0 46.08 37.1712 83.6608 82.944 83.6608 h 577.536 c 45.7728 0 82.944 -37.4784 82.944 -83.6608 v -453.632 c 0 -46.08 -37.1712 -83.6608 -82.944 -83.6608 z m 34.2016 537.1904 c 0 19.0464 -15.36 34.5088 -34.2016 34.5088 H 224.256 c -18.8416 0 -34.2016 -15.4624 -34.2016 -34.5088 V 224.6656 c 0 -19.0464 15.36 -34.5088 34.2016 -34.5088 h 577.536 c 18.8416 0 34.2016 15.4624 34.2016 34.5088 v 453.5296 z M 713.9328 834.048 H 313.856 c -13.5168 0 -24.3712 11.0592 -24.3712 24.576 s 10.9568 24.576 24.3712 24.576 h 400.1792 c 13.5168 0 24.3712 -11.0592 24.3712 -24.576 s -10.9568 -24.576 -24.4736 -24.576 z",
        "M 735.0272 301.568 h -52.224 v -12.9024 c 0 -11.8784 -9.5232 -21.504 -21.4016 -21.504 h -84.5824 c -11.8784 0 -21.4016 9.6256 -21.4016 21.504 v 12.9024 H 292.352 c -13.5168 0 -24.3712 11.0592 -24.3712 24.576 s 10.9568 24.576 24.3712 24.576 h 263.0656 v 12.9024 c 0 11.8784 9.5232 21.504 21.4016 21.504 h 84.5824 c 11.8784 0 21.4016 -9.6256 21.4016 -21.504 v -12.9024 h 52.224 c 13.5168 0 24.3712 -11.0592 24.3712 -24.576 s -10.9568 -24.576 -24.3712 -24.576 z m 0 223.9488 H 468.0704 v -12.9024 c 0 -11.8784 -9.5232 -21.504 -21.4016 -21.504 h -84.5824 c -11.8784 0 -21.4016 9.6256 -21.4016 21.504 v 12.9024 h -48.4352 c -13.5168 0 -24.3712 11.0592 -24.3712 24.576 s 10.9568 24.576 24.3712 24.576 h 48.4352 v 12.9024 c 0 11.8784 9.5232 21.504 21.4016 21.504 h 84.5824 c 11.8784 0 21.4016 -9.6256 21.4016 -21.504 v -12.9024 h 266.9568 c 13.5168 0 24.3712 -11.0592 24.3712 -24.576 s -10.9568 -24.576 -24.3712 -24.576 z",
    ]
    private static let svgPower = [
        "M 512 448 c 38.4 0 64 -25.6 64 -64 V 128 c 0 -38.4 -32 -64 -64 -64 -38.4 0 -64 32 -64 64 v 256 c 0 38.4 25.6 64 64 64 z",
        "M 806.4 166.4 c -6.4 0 -6.4 0 0 0 -32 -25.6 -70.4 -19.2 -96 6.4 -19.2 25.6 -19.2 64 6.4 83.2 C 787.2 326.4 832 416 832 512 c 0 179.2 -140.8 320 -320 320 s -320 -140.8 -320 -320 c 0 -96 44.8 -185.6 115.2 -243.2 25.6 -25.6 25.6 -64 6.4 -89.6 -25.6 -25.6 -64 -32 -89.6 -12.8 C 128 249.6 64 377.6 64 512 c 0 249.6 198.4 448 448 448 s 448 -198.4 448 -448 c 0 -140.8 -64 -262.4 -153.6 -345.6 z",
    ]
    private static let svgFullscreen = [
        "M 640 512 a 32 32 0 0 1 -32 -32 v -64 h -64 a 32 32 0 1 1 0 -64 h 96 a 32 32 0 0 1 32 32 v 96 a 32 32 0 0 1 -32 32 z m -160 160 h -96 a 32 32 0 0 1 -32 -32 v -96 a 32 32 0 1 1 64 0 v 64 h 64 a 32 32 0 0 1 0 64 z m 288 128 H 256 a 32 32 0 0 1 -32 -32 V 256 a 32 32 0 0 1 32 -32 h 512 a 32 32 0 0 1 32 32 v 512 a 32 32 0 0 1 -32 32 z M 288 736 h 448 V 288 H 288 v 448 z",
    ]
    private static let svgAudioOn = [
        "M 257.493333 322.4 l 215.573334 -133.056 c 24.981333 -15.413333 57.877333 -7.914667 73.493333 16.746667 5.301333 8.373333 8.106667 18.048 8.106667 27.914666 v 555.989334 C 554.666667 819.093333 530.784 842.666667 501.333333 842.666667 c -9.994667 0 -19.786667 -2.773333 -28.266666 -8 L 257.493333 701.6 H 160 c -41.237333 0 -74.666667 -33.013333 -74.666667 -73.738667 V 396.138667 c 0 -40.725333 33.429333 -73.738667 74.666667 -73.738667 h 97.493333 z m 26.133334 58.4 a 32.298667 32.298667 0 0 1 -16.96 4.8 H 160 c -5.888 0 -10.666667 4.714667 -10.666667 10.538667 v 231.733333 c 0 5.813333 4.778667 10.538667 10.666667 10.538667 h 106.666667 c 5.994667 0 11.872 1.664 16.96 4.8 L 490.666667 770.986667 V 253.013333 L 283.626667 380.8 z M 800.906667 829.653333 a 32.288 32.288 0 0 1 -45.248 -0.757333 31.317333 31.317333 0 0 1 0.768 -44.693333 c 157.653333 -150.464 157.653333 -393.962667 0 -544.426667 a 31.317333 31.317333 0 0 1 -0.768 -44.682667 32.288 32.288 0 0 1 45.248 -0.757333 c 183.68 175.306667 183.68 460.010667 0 635.317333 z m -106.901334 -126.186666 a 32.288 32.288 0 0 1 -45.248 -1.216 31.328 31.328 0 0 1 1.237334 -44.672 c 86.229333 -80.608 86.229333 -210.56 0 -291.178667 a 31.328 31.328 0 0 1 -1.237334 -44.672 32.288 32.288 0 0 1 45.248 -1.216 c 112.885333 105.546667 112.885333 277.418667 0 382.965333 z",
    ]
    private static let svgAudioSpeakerOnly = [
        "M 257.493333 322.4 l 215.573334 -133.056 c 24.981333 -15.413333 57.877333 -7.914667 73.493333 16.746667 5.301333 8.373333 8.106667 18.048 8.106667 27.914666 v 555.989334 C 554.666667 819.093333 530.784 842.666667 501.333333 842.666667 c -9.994667 0 -19.786667 -2.773333 -28.266666 -8 L 257.493333 701.6 H 160 c -41.237333 0 -74.666667 -33.013333 -74.666667 -73.738667 V 396.138667 c 0 -40.725333 33.429333 -73.738667 74.666667 -73.738667 h 97.493333 z m 26.133334 58.4 a 32.298667 32.298667 0 0 1 -16.96 4.8 H 160 c -5.888 0 -10.666667 4.714667 -10.666667 10.538667 v 231.733333 c 0 5.813333 4.778667 10.538667 10.666667 10.538667 h 106.666667 c 5.994667 0 11.872 1.664 16.96 4.8 L 490.666667 770.986667 V 253.013333 L 283.626667 380.8 z",
    ]
    private static let svgRefresh = [
        "M 512 85.333333 c 102.869333 0 199.509333 36.693333 275.029333 100.437334 l 93.866667 -94.037334 a 21.333333 21.333333 0 0 1 36.437333 15.061334 V 384 a 21.333333 21.333333 0 0 1 -21.333333 21.333333 h -276.693333 a 21.333333 21.333333 0 0 1 -15.104 -36.394666 l 122.325333 -122.496 a 341.333333 341.333333 0 1 0 118.314667 341.632 42.666667 42.666667 0 1 1 83.2 18.901333 A 426.794667 426.794667 0 0 1 512 938.666667 C 276.352 938.666667 85.333333 747.648 85.333333 512 S 276.352 85.333333 512 85.333333 z",
    ]
    private static let svgKeyboard = [
        "M 928 192 H 96 c -17.6 0 -32 14.4 -32 32 v 576 c 0 17.6 14.4 32 32 32 h 832 c 17.6 0 32 -14.4 32 -32 V 224 c 0 -17.6 -14.4 -32 -32 -32 z m -32 576 H 128 V 256 h 768 v 512 z M 320 384 H 192 v -64 h 128 v 64 z m 448 192 V 448 h 64 v 192 H 640 v -64 h 128 z m -192 64 H 192 v -64 h 384 v 64 z M 448 384 h -64 v -64 h 64 v 64 z m 128 0 h -64 v -64 h 64 v 64 z m 128 0 h -64 v -64 h 64 v 64 z m 128 0 h -64 v -64 h 64 v 64 z M 256 512 h -64 v -64 h 64 v 64 z m 64 -64 h 64 v 64 h -64 v -64 z m 128 0 h 64 v 64 h -64 v -64 z m 128 0 h 64 v 64 h -64 v -64 z",
    ]
    private static let svgNavDisplay = [
        "M957.2 96.6H66.8C30 96.6 0 126.6 0 163.4v534.3c0 36.8 30 66.8 66.8 66.8h311.7v118.4H178.1c-12.2 0-22.3 10-22.3 22.3s10 22.3 22.3 22.3h667.8c12.2 0 22.3-10 22.3-22.3s-10-22.3-22.3-22.3H645.6V764.4h311.7c36.8 0 66.8-30 66.8-66.8V163.4c-0.1-36.8-30.1-66.8-66.9-66.8zM44.5 163.4c0-12.3 10-22.3 22.3-22.3h890.4c12.3 0 22.3 10 22.3 22.3v423h-935v-423zM601 882.9H423V764.4h178v118.5z m378.5-185.2c0 12.3-10 22.3-22.3 22.3H66.8c-12.3 0-22.3-10-22.3-22.3v-66.8h935v66.8z",
        "M489.7 675.4a22.3 22.3 0 1 0 44.6 0 22.3 22.3 0 1 0 -44.6 0Z",
    ]
    private static let svgNavInput = [
        "M908.8 442.24a102.4 102.4 0 0 0-99.2 78.72H640L628.48 512a179.84 179.84 0 0 1-16-12.8 320 320 0 0 1-23.68-26.24l-8.32-10.24a378.24 378.24 0 0 0-64-64 174.72 174.72 0 0 0-109.44-34.56h-7.04v-24.32a23.68 23.68 0 0 0-23.68-23.68H270.72a23.68 23.68 0 0 0-23.68 23.68v100.48a23.68 23.68 0 0 0 23.68 23.68h106.24a23.68 23.68 0 0 0 23.68-23.68v-26.88h8.32a128 128 0 0 1 80.64 24.96 340.48 340.48 0 0 1 54.4 56.96l8.32 10.24 14.08 15.36h-358.4v-41.6a23.68 23.68 0 0 0-33.92-21.12l-128 64a23.68 23.68 0 0 0 0 42.24l128 64a23.68 23.68 0 0 0 33.92-21.12v-39.04h468.48l-6.4 7.04c-5.12 5.76-10.24 11.52-15.36 17.92l-8.32 10.88c-6.4 8.32-12.8 16.64-20.48 24.32a165.76 165.76 0 0 1-28.16 23.68 128 128 0 0 1-70.4 22.4h-52.48a77.44 77.44 0 1 0 0 47.36h52.48a175.36 175.36 0 0 0 96-30.72 212.48 212.48 0 0 0 36.48-30.72c8.32-8.96 16-17.92 23.04-27.52l8.32-10.24a231.68 231.68 0 0 1 12.8-17.92 128 128 0 0 1 18.56-17.28 119.04 119.04 0 0 1 60.16-19.2h23.68a102.4 102.4 0 1 0 99.2-128z",
    ]
    private static let svgNavSecurity = [
        "M921.6 76.8L518.4 0h-12.8L102.4 76.8c-19.2 0-32 19.2-32 38.4v473.6c0 76.8 25.6 147.2 70.4 204.8 38.4 51.2 83.2 96 147.2 134.4 102.4 64 204.8 96 211.2 96h19.2c6.4 0 108.8-32 211.2-96 64-38.4 108.8-83.2 147.2-134.4 44.8-64 70.4-134.4 70.4-204.8V115.2c6.4-19.2-6.4-32-25.6-38.4z m-44.8 512c0 108.8-64 198.4-179.2 275.2-51.2 32-108.8 57.6-179.2 83.2H512c-243.2-83.2-364.8-204.8-364.8-358.4V153.6c0-6.4 0-6.4 6.4-6.4l358.4-64h6.4l352 64c6.4 0 6.4 6.4 6.4 6.4v435.2z",
        "M704 371.2L441.6 576 320 486.4c-19.2-12.8-38.4-12.8-51.2 6.4-12.8 12.8-12.8 38.4 6.4 51.2l140.8 108.8c6.4 6.4 12.8 6.4 19.2 6.4 12.8 0 19.2 0 25.6-6.4l288-224c19.2-12.8 19.2-38.4 6.4-51.2-6.4-19.2-32-19.2-51.2-6.4z",
    ]
    private static let svgNavNetwork = [
        "M909.989 343.281c-21.76-51.446-52.904-97.643-92.568-137.307-39.663-39.664-85.86-70.808-137.306-92.568-53.28-22.536-109.858-33.962-168.164-33.962S397.067 90.87 343.787 113.406c-51.446 21.76-97.643 52.904-137.307 92.568-39.664 39.664-70.808 85.86-92.568 137.307-22.536 53.28-33.962 109.858-33.962 168.164s11.426 114.884 33.962 168.164c21.76 51.445 52.904 97.643 92.568 137.306 39.664 39.664 85.86 70.809 137.307 92.568 53.28 22.535 109.858 33.962 168.164 33.962s114.884-11.427 168.164-33.962c51.445-21.76 97.643-52.904 137.306-92.568 39.664-39.663 70.809-85.86 92.568-137.306 22.535-53.28 33.962-109.858 33.962-168.164s-11.427-114.884-33.962-168.164zM543.951 376.03c17.57-0.243 35.095-0.683 52.536-1.368a1990.762 1990.762 0 0 0 91.131-5.678c10.157 34.378 16.643 71.314 19.389 110.46H543.951V376.03z m0-64.069V163.41c17.617 12.176 39.372 29.845 61.074 54.197 23.42 26.28 43.109 56.138 58.784 89.019-41.937 3.147-82.117 4.783-119.858 5.335z m-64-144.763v144.705a2038.572 2038.572 0 0 1-103.41-4.309 1929.6 1929.6 0 0 1-11.183-0.786c15.195-31.915 34.175-60.991 56.676-86.711 20.284-23.185 40.722-40.49 57.917-52.899zM370.842 371.354a2124.301 2124.301 0 0 0 109.109 4.606v103.484H322.25c2.742-39.079 9.208-75.96 19.335-110.285 9.453 0.776 19.21 1.512 29.257 2.195z m-112.731 108.09H145.342c3.916-45.757 16.208-89.778 36.139-130.276 20.257 3.578 52.836 8.759 95.407 13.641-9.902 36.699-16.182 75.682-18.777 116.635z m-0.859 64c1.975 39.144 9.712 78.242 23.101 116.799-44.093 4.976-77.797 10.319-98.621 13.992-20.08-40.64-32.458-84.841-36.39-130.792h111.91z m64.098 0h158.601v104.048c-36.37 0.602-72.818 2.13-109.109 4.601-8.41 0.573-16.612 1.182-24.609 1.821-14.322-36.523-22.659-73.543-24.883-110.47z m158.601 168.103v131.712c-16.974-15.877-36.574-35.962-56.038-59.735-18.064-22.064-33.892-44.698-47.379-67.668a2038.38 2038.38 0 0 1 103.417-4.309z m64 136.665V711.487c34.387 0.503 70.782 1.903 108.68 4.527-13.467 22.915-29.263 45.496-47.286 67.509-21.547 26.32-43.262 48.119-61.394 64.689z m52.536-199.426a2063.187 2063.187 0 0 0-52.536-1.384V543.444h163.958c-2.227 36.975-10.582 74.045-24.939 110.615a1994.972 1994.972 0 0 0-86.483-5.273z m175.521-105.342H878.56c-3.928 45.898-16.283 90.051-36.322 130.652a1822.84 1822.84 0 0 0-93.476-13.439c13.478-38.691 21.264-77.929 23.246-117.213z m-0.859-64c-2.605-41.111-8.924-80.238-18.891-117.061a1821.491 1821.491 0 0 0 90.233-13.075c19.89 40.46 32.158 84.432 36.07 130.136H771.149z m1.017-228.215a373.188 373.188 0 0 1 34.046 39.155 1772.853 1772.853 0 0 1-75.117 9.98c-19.529-46.785-45.825-88.91-78.291-125.338a423.863 423.863 0 0 0-5.386-5.927c46.185 18.263 88.573 45.955 124.748 82.13zM384.81 165.923a420.788 420.788 0 0 0-8.355 9.102c-32.552 36.525-58.904 78.775-78.449 125.71-32.357-3.484-59.48-7.244-80.226-10.469a373.386 373.386 0 0 1 33.956-39.037c38.338-38.338 83.654-67.152 133.074-85.306zM251.736 771.659a373.444 373.444 0 0 1-33.584-38.548c22.526-3.498 52.529-7.614 88.626-11.328 18.229 35.542 41.31 70.356 68.867 103.808a678.068 678.068 0 0 0 35.727 39.995c-59.757-16.875-114.524-48.814-159.636-93.927z m368.249 91.745a677.032 677.032 0 0 0 33.629-37.814c27.469-33.344 50.487-68.043 68.689-103.466a1780.315 1780.315 0 0 1 83.528 10.88 373.34 373.34 0 0 1-33.665 38.654c-43.23 43.232-95.324 74.373-152.181 91.746z",
    ]
    private static let svgNavFiles = [
        "M842.666667 896h-661.333334C128 896 85.333333 853.333333 85.333333 800v-576C85.333333 170.666667 128 128 181.333333 128h162.133334c25.6 0 51.2 10.666667 70.4 29.866667l91.733333 98.133333c14.933333 14.933333 34.133333 23.466667 55.466667 23.466667h281.6c53.333333 0 96 42.666667 96 96v424.533333c0 53.333333-42.666667 96-96 96zM181.333333 192C164.266667 192 149.333333 204.8 149.333333 224v578.133333c0 17.066667 14.933333 29.866667 32 29.866667h661.333334c17.066667 0 32-14.933333 32-32V375.466667c0-17.066667-14.933333-32-32-32H561.066667c-38.4 0-74.666667-17.066667-102.4-44.8l-91.733334-98.133334c-6.4-6.4-14.933333-8.533333-23.466666-8.533333H181.333333z",
        "M450.133333 740.266667c-8.533333 0-14.933333-2.133333-21.333333-8.533334l-76.8-68.266666c-12.8-10.666667-14.933333-32-2.133333-44.8 6.4-6.4 14.933333-10.666667 23.466666-10.666667h277.333334c17.066667 0 32 14.933333 32 32s-14.933333 32-32 32h-192l12.8 10.666667c12.8 10.666667 14.933333 32 2.133333 44.8-4.266667 8.533333-12.8 12.8-23.466667 12.8z",
        "M650.666667 571.733333h-277.333334c-17.066667 0-32-14.933333-32-32s14.933333-32 32-32h192l-12.8-10.666666c-12.8-12.8-14.933333-32-2.133333-44.8s32-14.933333 44.8-2.133334l76.8 68.266667c12.8 10.666667 14.933333 32 2.133333 44.8-6.4 4.266667-14.933333 8.533333-23.466666 8.533333z",
    ]
    private static let svgNavMore = [
        "M527.317333 951.722667L170.666667 745.813333V333.952l356.650666-205.909333 356.650667 205.909333v411.861333z m-291.797333-243.2l291.797333 168.448 291.797334-168.448v-337.066667l-291.797334-168.490667L235.52 371.456z",
        "M527.402667 677.504a137.642667 137.642667 0 1 1 119.125333-68.821333 137.984 137.984 0 0 1-119.125333 68.821333z m0-210.346667a72.533333 72.533333 0 1 0 62.976 36.352 73.002667 73.002667 0 0 0-62.976-36.352z",
    ]
    private static let svgPip = [
        "M 53.333333 512 c 0 -79.530667 -0.042667 -142.421333 6.528 -191.573333 6.741333 -50.005333 20.906667 -90.453333 52.864 -122.368 31.914667 -31.957333 72.362667 -46.122667 122.410667 -52.864 C 284.16 138.666667 347.136 138.666667 426.666667 138.666667 h 170.666666 c 79.530667 0 142.421333 -0.042667 191.573334 6.528 50.005333 6.741333 90.453333 20.906667 122.368 52.864 30.506667 30.464 44.8 68.693333 51.882666 115.712 6.954667 45.994667 7.466667 104.149333 7.509334 176.853333 a 32 32 0 0 1 -64 0.085333 c -0.042667 -74.069333 -0.725333 -127.061333 -6.826667 -167.424 -5.930667 -39.424 -16.554667 -62.72 -33.792 -80 -18.048 -18.048 -42.794667 -28.885333 -85.717333 -34.645333 -43.861333 -5.888 -101.632 -5.973333 -182.997334 -5.973333 h -170.666666 c -81.365333 0 -139.136 0.085333 -183.04 5.973333 -42.88 5.76 -67.626667 16.597333 -85.674667 34.645333 -18.048 18.048 -28.885333 42.794667 -34.645333 85.717334 -5.930667 43.861333 -5.973333 101.632 -5.973334 182.997333 0 81.365333 0.085333 139.136 5.973334 183.04 5.76 42.88 16.597333 67.626667 34.645333 85.674667 18.048 18.048 42.794667 28.885333 85.717333 34.645333 43.861333 5.930667 101.632 5.973333 182.997334 5.973333 h 64 a 32 32 0 0 1 0 64 H 426.666667 c -79.530667 0 -142.421333 0.042667 -191.573334 -6.528 -50.005333 -6.741333 -90.453333 -20.906667 -122.368 -52.864 -31.957333 -31.914667 -46.122667 -72.362667 -52.864 -122.410666 C 53.333333 654.506667 53.333333 591.530667 53.333333 512 z",
        "M 233.386667 318.72 a 32 32 0 0 1 45.226666 0 l 158.592 158.592 c 0 -3.114667 0.170667 -6.229333 0.128 -9.386667 a 853.333333 853.333333 0 0 0 -2.346666 -55.082666 l -0.213334 -3.626667 -0.085333 -0.938667 -0.085333 -0.213333 a 32 32 0 0 1 63.829333 -5.461333 l -31.872 2.730666 31.872 -2.688 v 0.426667 l 0.128 1.109333 0.256 4.010667 c 0.256 3.456 0.64 8.405333 0.981333 14.336 0.682667 11.904 1.365333 28.074667 1.493334 44.928 0.128 16.64 -0.298667 34.901333 -2.133334 50.688 a 145.066667 145.066667 0 0 1 -4.437333 23.381333 57.6 57.6 0 0 1 -13.653333 24.832 c -8.106667 8.106667 -18.389333 11.776 -24.874667 13.653334 -7.381333 2.176 -15.573333 3.584 -23.381333 4.48 -15.786667 1.834667 -34.005333 2.261333 -50.688 2.133333 -16.853333 -0.128 -33.024 -0.853333 -44.928 -1.493333 -5.973333 -0.341333 -10.88 -0.725333 -14.336 -0.981334 l -4.010667 -0.298666 -1.109333 -0.042667 -0.298667 -0.042667 h -0.128 l 2.688 -31.914666 -2.688 31.914666 a 32 32 0 0 1 5.376 -63.786666 h 0.256 l 0.938667 0.085333 3.626666 0.256 a 938.069333 938.069333 0 0 0 55.125334 2.346667 l 9.344 -0.128 L 233.386667 363.946667 a 32 32 0 0 1 0 -45.226667 z M 906.666667 725.333333 c 0 -31.061333 -0.042667 -51.157333 -2.048 -65.962666 -1.877333 -13.866667 -4.906667 -18.218667 -7.338667 -20.650667 -2.432 -2.432 -6.784 -5.461333 -20.650667 -7.338667 -14.805333 -2.005333 -34.901333 -2.048 -65.962666 -2.048 h -85.333334 c -31.061333 0 -51.157333 0.042667 -65.962666 2.048 -13.866667 1.877333 -18.218667 4.906667 -20.650667 7.338667 -2.432 2.432 -5.461333 6.784 -7.338667 20.650667 -2.005333 14.805333 -2.048 34.901333 -2.048 65.962666 0 31.061333 0.042667 51.157333 2.048 65.962667 1.877333 13.866667 4.906667 18.218667 7.338667 20.650667 2.432 2.432 6.784 5.461333 20.650667 7.338666 14.805333 2.005333 34.901333 2.048 65.962666 2.048 h 85.333334 c 31.061333 0 51.157333 -0.042667 65.962666 -2.048 13.866667 -1.877333 18.218667 -4.906667 20.650667 -7.338666 2.432 -2.432 5.461333 -6.784 7.338667 -20.650667 2.005333 -14.805333 2.048 -34.901333 2.048 -65.962667 z m 64 0 c 0 29.269333 0.085333 54.442667 -2.602667 74.496 -2.858667 20.992 -9.216 41.088 -25.514667 57.386667 s -36.394667 22.656 -57.386666 25.514667 c -20.053333 2.688 -45.226667 2.602667 -74.496 2.602666 h -85.333334 c -29.269333 0 -54.442667 0.085333 -74.496 -2.602666 -20.992 -2.858667 -41.088 -9.216 -57.386666 -25.514667 s -22.656 -36.394667 -25.514667 -57.386667 c -2.688 -20.053333 -2.602667 -45.226667 -2.602667 -74.496 0 -29.269333 -0.085333 -54.442667 2.645334 -74.496 2.816 -20.992 9.173333 -41.088 25.472 -57.386666 s 36.394667 -22.656 57.386666 -25.514667 c 20.053333 -2.688 45.226667 -2.602667 74.496 -2.602667 h 85.333334 c 29.269333 0 54.442667 -0.085333 74.496 2.645334 20.992 2.816 41.088 9.173333 57.386666 25.472 s 22.656 36.394667 25.514667 57.386666 c 2.688 20.053333 2.602667 45.226667 2.602667 74.496 z",
    ]
    private static let svgRotateScreen = [
        "M384 0a128 128 0 0 1 128 128v383.957333L896 512a128 128 0 0 1 128 128v256a128 128 0 0 1-128 128H298.666667a128 128 0 0 1-128-128v-42.666667H128a128 128 0 0 1-128-128V128a128 128 0 0 1 128-128h256z m128 597.248V725.333333a128.512 128.512 0 0 1-13.44 57.173334 128.085333 128.085333 0 0 1-55.466667 56.405333l-1.237333 0.597333a114.944 114.944 0 0 1-5.888 2.816l-0.768 0.341334a125.269333 125.269333 0 0 1-43.434667 10.453333l-1.152 0.042667A130.133333 130.133333 0 0 1 384 853.333333H256v42.666667a42.666667 42.666667 0 0 0 37.674667 42.368L298.666667 938.666667h597.333333a42.666667 42.666667 0 0 0 42.368-37.674667L938.666667 896v-256a42.666667 42.666667 0 0 0-37.674667-42.368L896 597.333333l-384-0.085333zM426.666667 128a42.666667 42.666667 0 0 0-37.674667-42.368L384 85.333333H128a42.666667 42.666667 0 0 0-42.368 37.674667L85.333333 128v597.333333a42.666667 42.666667 0 0 0 37.674667 42.368L128 768h42.666667v-0.042667L384 768a42.666667 42.666667 0 0 0 42.368-37.674667L426.666667 725.333333V128z",
        "M810.709333 64.128a128 128 0 0 1 127.786667 120.490667l0.213333 7.509333v88.746667l12.458667-12.373334a42.666667 42.666667 0 0 1 56.32-3.541333l4.010667 3.541333a42.666667 42.666667 0 0 1 3.541333 56.32l-3.541333 4.010667-84.906667 84.906667c-2.56 2.645333-5.461333 4.992-8.618667 6.869333l-0.512 0.298667a36.437333 36.437333 0 0 1-3.754666 1.962666l-1.408 0.554667a34.773333 34.773333 0 0 1-3.2 1.194667l-1.493334 0.426666a34.645333 34.645333 0 0 1-7.850666 1.450667 47.573333 47.573333 0 0 1-3.712 0.170667h-0.853334c-0.981333 0-2.048-0.085333-3.072-0.170667l3.925334 0.170667a43.008 43.008 0 0 1-18.090667-3.968l-1.962667-1.024a29.866667 29.866667 0 0 1-2.56-1.450667l-1.621333-1.109333a24.149333 24.149333 0 0 1-1.962667-1.408l-1.493333-1.28-2.56-2.261334-85.205333-85.333333a42.666667 42.666667 0 0 1 56.32-63.872l4.053333 3.541333 12.416 12.416v-88.746666a42.666667 42.666667 0 0 0-37.674667-42.410667L810.666667 149.461333H597.333333a42.666667 42.666667 0 0 1-4.992-85.034666L597.333333 64.128h213.376z",
    ]
    private static let svgViewOnly = [
        "M 956 624.752 C 847.632 771.248 689.056 863.872 512 863.872 334.96 863.872 176.384 771.248 68 624.752 20.144 560.08 20.144 463.952 68 399.264 176.384 252.768 334.96 160.144 512 160.144 689.056 160.144 847.632 252.768 956 399.264 1003.856 463.952 1003.856 560.08 956 624.752 Z M 907.872 452.384 C 807.344 307.328 662.656 224.144 510.912 224.144 359.168 224.144 214.48 307.328 113.952 452.384 90 486.944 90 537.104 113.952 571.664 214.48 716.72 359.168 799.92 510.912 799.92 662.656 799.92 807.344 716.72 907.872 571.648 931.824 537.104 931.824 486.944 907.872 452.384 Z M 512.32 735.824 C 388.608 735.824 288.32 635.536 288.32 511.824 288.32 388.112 388.608 287.824 512.32 287.824 636.032 287.824 736.32 388.112 736.32 511.824 736.32 635.536 636.032 735.824 512.32 735.824 Z M 512.32 351.824 C 423.952 351.824 352.32 423.456 352.32 511.824 352.32 600.192 423.952 671.824 512.32 671.824 600.688 671.824 672.32 600.192 672.32 511.824 672.32 423.456 600.688 351.824 512.32 351.824 Z",
    ]
    private static let svgAndroidNavRecents = [
        "M298.666667 725.333333a42.666667 42.666667 0 0 1 4.992 85.034667L298.666667 810.666667a42.666667 42.666667 0 0 1-4.992-85.034667L298.666667 725.333333z m437.333333 10.666667a32 32 0 1 1 0 64h-320a32 32 0 1 1 0-64h320zM298.666667 512a42.666667 42.666667 0 0 1 4.992 85.034667L298.666667 597.333333a42.666667 42.666667 0 0 1-4.992-85.034666L298.666667 512z m437.333333 10.666667a32 32 0 1 1 0 64h-320a32 32 0 1 1 0-64h320zM298.666667 298.666667a42.666667 42.666667 0 0 1 4.992 85.034666L298.666667 384a42.666667 42.666667 0 0 1-4.992-85.034667L298.666667 298.666667z m437.333333 10.666666a32 32 0 1 1 0 64h-320a32 32 0 0 1 0-64h320z",
    ]
    private static let svgAndroidNavHome = [
        "M819.2 93.9c61.1 0 110.9 49.7 110.9 110.9v614.4c0 61.1-49.7 110.9-110.9 110.9H204.8c-61.1 0-110.9-49.7-110.9-110.9V204.8c0-61.1 49.7-110.9 110.9-110.9h614.4m0-93.9H204.8C92.2 0 0 92.2 0 204.8v614.4C0 931.8 92.2 1024 204.8 1024h614.4c112.6 0 204.8-92.2 204.8-204.8V204.8C1024 92.2 931.8 0 819.2 0z",
    ]
    private static let svgAndroidNavBack = [
        "M736.201471 1023.998731a63.428706 63.428706 0 0 1-45.034381-18.394324L242.726141 557.163458a63.428706 63.428706 0 0 1 0-90.068762L691.16709 18.653748a63.428706 63.428706 0 1 1 90.068762 90.068762L377.194997 512.129077l404.040855 404.040855a63.428706 63.428706 0 0 1 0 89.434475 63.428706 63.428706 0 0 1-45.034381 18.394324z",
    ]
}

/// Minimal SVG path parser converting `M/L/H/V/C/S/A/Z` commands into a `CGMutablePath`.
public enum HudSvgPathParser {
    public static func append(d: String, into path: CGMutablePath) -> Bool {
        let bytes = Array(d.utf8)
        let n = bytes.count
        var i = 0

        func skipSep() {
            while i < n {
                let c = bytes[i]
                if c == 32 || c == 9 || c == 10 || c == 13 || c == 44 { // space, tab, nl, cr, comma
                    i += 1
                } else {
                    break
                }
            }
        }

        func readNumber() -> CGFloat? {
            skipSep()
            guard i < n else { return nil }
            let start = i
            if bytes[i] == 45 || bytes[i] == 43 { // - or +
                i += 1
            }
            var hasDigit = false
            while i < n && bytes[i] >= 48 && bytes[i] <= 57 {
                hasDigit = true
                i += 1
            }
            if i < n && bytes[i] == 46 { // .
                i += 1
                while i < n && bytes[i] >= 48 && bytes[i] <= 57 {
                    hasDigit = true
                    i += 1
                }
            }
            guard hasDigit else {
                i = start
                return nil
            }
            if i < n && (bytes[i] == 101 || bytes[i] == 69) { // e / E
                let expPos = i
                i += 1
                if i < n && (bytes[i] == 45 || bytes[i] == 43) { i += 1 }
                var expDigits = false
                while i < n && bytes[i] >= 48 && bytes[i] <= 57 {
                    expDigits = true
                    i += 1
                }
                if !expDigits { i = expPos }
            }
            guard let s = String(bytes: bytes[start..<i], encoding: .utf8),
                  let val = Double(s) else { return nil }
            return CGFloat(val)
        }

        func readFlag() -> Bool? {
            skipSep()
            guard i < n else { return nil }
            let c = bytes[i]
            if c == 48 { i += 1; return false }
            if c == 49 { i += 1; return true }
            return nil
        }

        var cmd: UInt8 = 0
        var prevCmd: UInt8 = 0
        var cx: CGFloat = 0, cy: CGFloat = 0
        var sx: CGFloat = 0, sy: CGFloat = 0
        var prevCp2x: CGFloat = 0, prevCp2y: CGFloat = 0
        var hasSubpath = false

        while i < n {
            skipSep()
            guard i < n else { break }
            let ch = bytes[i]
            if (ch >= 65 && ch <= 90) || (ch >= 97 && ch <= 122) {
                cmd = ch
                i += 1
            } else {
                if cmd == 77 { cmd = 76 }       // 'M' -> 'L'
                else if cmd == 109 { cmd = 108 } // 'm' -> 'l'
                guard cmd != 0 else { return false }
            }

            if cmd == 90 || cmd == 122 { // Z / z
                if hasSubpath {
                    path.closeSubpath()
                }
                cx = sx
                cy = sy
                prevCp2x = cx
                prevCp2y = cy
                prevCmd = cmd
                continue
            }

            switch cmd {
            case 77, 109: // M / m
                guard var x = readNumber(), var y = readNumber() else { return false }
                if cmd == 109 { x += cx; y += cy }
                cx = x; cy = y; sx = x; sy = y
                path.move(to: CGPoint(x: x, y: y))
                hasSubpath = true
            case 76, 108: // L / l
                guard hasSubpath, var x = readNumber(), var y = readNumber() else { return false }
                if cmd == 108 { x += cx; y += cy }
                cx = x; cy = y
                path.addLine(to: CGPoint(x: x, y: y))
            case 72, 104: // H / h
                guard hasSubpath, let v = readNumber() else { return false }
                cx = (cmd == 104) ? (cx + v) : v
                path.addLine(to: CGPoint(x: cx, y: cy))
            case 86, 118: // V / v
                guard hasSubpath, let v = readNumber() else { return false }
                cy = (cmd == 118) ? (cy + v) : v
                path.addLine(to: CGPoint(x: cx, y: cy))
            case 67, 99: // C / c
                guard hasSubpath,
                      var x1 = readNumber(), var y1 = readNumber(),
                      var x2 = readNumber(), var y2 = readNumber(),
                      var x = readNumber(), var y = readNumber() else { return false }
                if cmd == 99 {
                    x1 += cx; y1 += cy; x2 += cx; y2 += cy; x += cx; y += cy
                }
                path.addCurve(to: CGPoint(x: x, y: y), control1: CGPoint(x: x1, y: y1), control2: CGPoint(x: x2, y: y2))
                prevCp2x = x2; prevCp2y = y2
                cx = x; cy = y
            case 83, 115: // S / s
                guard hasSubpath,
                      var x2 = readNumber(), var y2 = readNumber(),
                      var x = readNumber(), var y = readNumber() else { return false }
                var x1 = cx, y1 = cy
                if prevCmd == 67 || prevCmd == 99 || prevCmd == 83 || prevCmd == 115 {
                    x1 = 2 * cx - prevCp2x
                    y1 = 2 * cy - prevCp2y
                }
                if cmd == 115 {
                    x2 += cx; y2 += cy; x += cx; y += cy
                }
                path.addCurve(to: CGPoint(x: x, y: y), control1: CGPoint(x: x1, y: y1), control2: CGPoint(x: x2, y: y2))
                prevCp2x = x2; prevCp2y = y2
                cx = x; cy = y
            case 65, 97: // A / a
                guard hasSubpath,
                      let rx = readNumber(), let ry = readNumber(),
                      let rot = readNumber(),
                      let largeArc = readFlag(), let sweep = readFlag(),
                      var x = readNumber(), var y = readNumber() else { return false }
                if cmd == 97 { x += cx; y += cy }
                appendSvgArc(into: path, x0: cx, y0: cy, rxIn: rx, ryIn: ry, rotDeg: rot, largeArc: largeArc, sweep: sweep, x: x, y: y)
                cx = x; cy = y
            default:
                return false
            }
            prevCmd = cmd
        }
        return true
    }

    /// W3C SVG 1.1 F.6.5-F.6.6 endpoint-parameterized arc -> cubic Bezier segments.
    private static func appendSvgArc(
        into path: CGMutablePath,
        x0: CGFloat, y0: CGFloat,
        rxIn: CGFloat, ryIn: CGFloat,
        rotDeg: CGFloat,
        largeArc: Bool, sweep: Bool,
        x: CGFloat, y: CGFloat
    ) {
        if abs(x0 - x) < 1e-6 && abs(y0 - y) < 1e-6 { return }
        var rx = abs(rxIn), ry = abs(ryIn)
        if rx < 1e-6 || ry < 1e-6 {
            path.addLine(to: CGPoint(x: x, y: y))
            return
        }

        let phi = rotDeg * (.pi / 180.0)
        let cosPhi = cos(phi)
        let sinPhi = sin(phi)

        let dx2 = (x0 - x) * 0.5
        let dy2 = (y0 - y) * 0.5
        let x1p = cosPhi * dx2 + sinPhi * dy2
        let y1p = -sinPhi * dx2 + cosPhi * dy2

        let rxSq = rx * rx, rySq = ry * ry
        let x1pSq = x1p * x1p, y1pSq = y1p * y1p
        let lambda = x1pSq / rxSq + y1pSq / rySq
        if lambda > 1.0 {
            let s = sqrt(lambda)
            rx *= s
            ry *= s
        }

        let rx2 = rx * rx, ry2 = ry * ry
        let num = max(0, rx2 * ry2 - rx2 * y1pSq - ry2 * x1pSq)
        let den = rx2 * y1pSq + ry2 * x1pSq
        let sign: CGFloat = (largeArc == sweep) ? -1.0 : 1.0
        let coef = sign * sqrt(num / max(1e-12, den))
        let cxp = coef * (rx * y1p / ry)
        let cyp = coef * -(ry * x1p / rx)

        let cx = cosPhi * cxp - sinPhi * cyp + (x0 + x) * 0.5
        let cy = sinPhi * cxp + cosPhi * cyp + (y0 + y) * 0.5

        func vecAngle(_ ux: CGFloat, _ uy: CGFloat, _ vx: CGFloat, _ vy: CGFloat) -> CGFloat {
            let dot = ux * vx + uy * vy
            let len = sqrt((ux * ux + uy * uy) * (vx * vx + vy * vy))
            let ratio = max(-1.0, min(1.0, dot / max(1e-12, len)))
            let ang = acos(ratio)
            return ((ux * vy - uy * vx) < 0) ? -ang : ang
        }

        let ux = (x1p - cxp) / rx
        let uy = (y1p - cyp) / ry
        let vx = (-x1p - cxp) / rx
        let vy = (-y1p - cyp) / ry

        let theta1 = vecAngle(1, 0, ux, uy)
        var dTheta = vecAngle(ux, uy, vx, vy)
        if !sweep && dTheta > 0 { dTheta -= 2.0 * .pi }
        if sweep && dTheta < 0 { dTheta += 2.0 * .pi }

        let segCount = max(1, Int(ceil(abs(dTheta) / (.pi * 0.5))))
        let delta = dTheta / CGFloat(segCount)
        let alpha = (4.0 / 3.0) * tan(delta * 0.25)

        func mapPt(_ px: CGFloat, _ py: CGFloat) -> CGPoint {
            let sx = rx * px
            let sy = ry * py
            return CGPoint(
                x: cx + cosPhi * sx - sinPhi * sy,
                y: cy + sinPhi * sx + cosPhi * sy
            )
        }

        for k in 0..<segCount {
            let t1 = theta1 + CGFloat(k) * delta
            let t2 = t1 + delta
            let cos1 = cos(t1), sin1 = sin(t1)
            let cos2 = cos(t2), sin2 = sin(t2)

            let cp1 = mapPt(cos1 - alpha * sin1, sin1 + alpha * cos1)
            let cp2 = mapPt(cos2 + alpha * sin2, sin2 - alpha * cos2)
            let endPt = (k == segCount - 1) ? CGPoint(x: x, y: y) : mapPt(cos2, sin2)
            path.addCurve(to: endPt, control1: cp1, control2: cp2)
        }
    }
}
