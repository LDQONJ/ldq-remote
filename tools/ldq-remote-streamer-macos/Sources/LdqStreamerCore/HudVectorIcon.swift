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
    case navP2P = 21
    case navNotify = 22
    case navAudio = 23
    case micOn = 24
    case micOff = 25
    case chevronLeft = 100
    case chevronRight = 101
    case chevronDown = 102
    case floatingClose = 103
    case floatingRestore = 104
}

/// Cached 1024x1024 stroke vector path builder & CoreGraphics renderer matching Windows `drawHeroIcon` and Android icons.
public enum HudVectorIcons {
    private struct IconSpec {
        let strokePaths: [String]
        let fillPaths: [String]
        let strokeWidth: CGFloat
    }

    private struct CachedIcon {
        let strokePath: CGPath
        let fillPath: CGPath?
        let strokeWidth: CGFloat
    }

    private static let lock = NSLock()
    private static var iconCache: [Int: CachedIcon] = [:]

    public static func resolvedPath(for icon: HudIconId) -> (path: CGPath, opticalScale: CGFloat)? {
        guard let cached = resolveIcon(for: icon) else { return nil }
        return (cached.strokePath, 1.0)
    }

    private static func resolveIcon(for icon: HudIconId) -> CachedIcon? {
        lock.lock()
        if let hit = iconCache[icon.rawValue] {
            lock.unlock()
            return hit
        }
        lock.unlock()

        let spec = iconSpec(for: icon)
        guard !spec.strokePaths.isEmpty else { return nil }
        let mutableStroke = CGMutablePath()
        for d in spec.strokePaths {
            guard HudSvgPathParser.append(d: d, into: mutableStroke) else {
                return nil
            }
        }
        guard let frozenStroke = mutableStroke.copy() else { return nil }

        var frozenFill: CGPath? = nil
        if !spec.fillPaths.isEmpty {
            let mutableFill = CGMutablePath()
            for d in spec.fillPaths {
                guard HudSvgPathParser.append(d: d, into: mutableFill) else {
                    return nil
                }
            }
            frozenFill = mutableFill.copy()
        }

        let entry = CachedIcon(strokePath: frozenStroke, fillPath: frozenFill, strokeWidth: spec.strokeWidth)
        lock.lock()
        iconCache[icon.rawValue] = entry
        lock.unlock()
        return entry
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

        guard let entry = resolveIcon(for: icon) else { return }
        let s = size / 1024.0
        // Subtle optical floor keeps 15px nav-row strokes legible without thickening 20-24px icons.
        let minGridStroke = (1.18 / size) * 1024.0
        let drawStrokeW = max(entry.strokeWidth, minGridStroke)

        ctx.saveGState()
        if isFlipped {
            ctx.translateBy(x: cx, y: cy)
            ctx.scaleBy(x: s, y: s)
            ctx.translateBy(x: -512.0, y: -512.0)
        } else {
            ctx.translateBy(x: cx, y: cy)
            ctx.scaleBy(x: s, y: -s)
            ctx.translateBy(x: -512.0, y: -512.0)
        }
        ctx.addPath(entry.strokePath)
        ctx.setStrokeColor(color)
        ctx.setLineWidth(drawStrokeW)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)
        ctx.strokePath()
        if let fillPath = entry.fillPath {
            ctx.addPath(fillPath)
            ctx.setFillColor(color)
            ctx.fillPath(using: .winding)
        }
        ctx.restoreGState()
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
        let stroke = max(1.3, size * 0.14)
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
        let stroke = max(1.4, size * 0.08)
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

        let sw = max(1.3, size * 0.075)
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

    private static func iconSpec(for icon: HudIconId) -> IconSpec {
        switch icon {
        case .controlPanel: return svgControlPanel
        case .power: return svgPower
        case .fullscreen: return svgFullscreen
        case .audioOn: return svgAudioOn
        case .audioOff: return svgAudioOff
        case .refresh, .reconnect: return svgRefresh
        case .key: return svgKeyboard
        case .navDisplay: return svgNavDisplay
        case .navInput: return svgNavInput
        case .navSecurity: return svgNavSecurity
        case .navNotify: return svgNavNotify
        case .navNetwork: return svgNavNetwork
        case .navFiles: return svgNavFiles
        case .navP2P: return svgNavP2P
        case .navAudio: return svgNavAudio
        case .micOn: return svgMicOn
        case .micOff: return svgMicOff
        case .navMore: return svgNavMore
        case .pip: return svgPip
        case .rotateScreen: return svgRotateScreen
        case .viewOnly: return svgViewOnly
        case .androidNavRecents: return svgAndroidNavRecents
        case .androidNavHome: return svgAndroidNavHome
        case .androidNavBack: return svgAndroidNavBack
        case .chevronLeft, .chevronRight, .chevronDown, .floatingClose, .floatingRestore:
            return IconSpec(strokePaths: [], fillPaths: [], strokeWidth: 0)
        }
    }

    // Synced verbatim with tools/ldq-remote-viewer/svg_icons_data.hpp (1024x1024 grid)
    private static let svgControlPanel = IconSpec(
        strokePaths: [
        "M 200.5 119.5 H 823.5 A 93.9 93.9 0 0 1 917.3 213.3 V 640 A 93.9 93.9 0 0 1 823.5 733.9 H 200.5 A 93.9 93.9 0 0 1 106.7 640 V 213.3 A 93.9 93.9 0 0 1 200.5 119.5 Z",
        "M 320 887.5 H 704",
        "M 247.5 320 H 520.5",
        "M 558.9 251.7 H 627.2 A 38.4 38.4 0 0 1 665.6 290.1 V 349.9 A 38.4 38.4 0 0 1 627.2 388.3 H 558.9 A 38.4 38.4 0 0 1 520.5 349.9 V 290.1 A 38.4 38.4 0 0 1 558.9 251.7 Z",
        "M 665.6 320 H 776.5",
        "M 247.5 533.3 H 358.4",
        "M 396.8 465.1 H 465.1 A 38.4 38.4 0 0 1 503.5 503.5 V 563.2 A 38.4 38.4 0 0 1 465.1 601.6 H 396.8 A 38.4 38.4 0 0 1 358.4 563.2 V 503.5 A 38.4 38.4 0 0 1 396.8 465.1 Z",
        "M 503.5 533.3 H 776.5",
    ],
        fillPaths: [],
        strokeWidth: 70.83
    )
    private static let svgPower = IconSpec(
        strokePaths: [
        "M 512 128 V 477.9",
        "M 725.3 290.1 A 332.8 332.8 0 1 1 298.7 290.1",
    ],
        fillPaths: [],
        strokeWidth: 74.67
    )
    private static let svgFullscreen = IconSpec(
        strokePaths: [
        "M 221.9 136.5 H 802.1 A 85.3 85.3 0 0 1 887.5 221.9 V 802.1 A 85.3 85.3 0 0 1 802.1 887.5 H 221.9 A 85.3 85.3 0 0 1 136.5 802.1 V 221.9 A 85.3 85.3 0 0 1 221.9 136.5 Z",
        "M 537.6 332.8 H 691.2 V 486.4",
        "M 486.4 691.2 H 332.8 V 537.6",
    ],
        fillPaths: [],
        strokeWidth: 74.67
    )
    private static let svgAudioOn = IconSpec(
        strokePaths: [
        "M 128 384 H 281.6 L 503.5 204.8 V 819.2 L 281.6 640 H 128 Z",
        "M 635.7 384 A 174.9 174.9 0 0 1 635.7 640",
        "M 733.9 256 A 332.8 332.8 0 0 1 733.9 768",
    ],
        fillPaths: [],
        strokeWidth: 72.53
    )
    private static let svgAudioOff = IconSpec(
        strokePaths: [
        "M 128 384 H 281.6 L 503.5 204.8 V 819.2 L 281.6 640 H 128 Z",
        "M 657.1 392.5 L 887.5 631.5",
        "M 887.5 392.5 L 657.1 631.5",
    ],
        fillPaths: [],
        strokeWidth: 72.53
    )
    private static let svgMicOn = IconSpec(
        strokePaths: [
        "M 369.7 262.1 A 142.3 142.3 0 0 1 654.3 262.1 V 454.3 A 142.3 142.3 0 0 1 369.7 454.3 Z",
        "M 242.8 473.6 A 269.2 269.2 0 0 0 781.2 473.6",
        "M 512 742.8 V 896.6",
        "M 414.8 896.6 H 609.2",
    ],
        fillPaths: [],
        strokeWidth: 69.97
    )
    private static let svgMicOff = IconSpec(
        strokePaths: [
        "M 369.7 262.1 A 142.3 142.3 0 0 1 654.3 262.1 V 454.3 A 142.3 142.3 0 0 1 369.7 454.3 Z",
        "M 242.8 473.6 A 269.2 269.2 0 0 0 781.2 473.6",
        "M 512 742.8 V 896.6",
        "M 414.8 896.6 H 609.2",
        "M 188 188 L 836 836",
    ],
        fillPaths: [],
        strokeWidth: 69.97
    )
    private static let svgRefresh = IconSpec(
        strokePaths: [
        "M 836.3 588.8 A 332.8 332.8 0 1 1 759.5 298.7",
        "M 759.5 123.7 V 298.7 H 584.5",
    ],
        fillPaths: [],
        strokeWidth: 74.67
    )
    private static let svgKeyboard = IconSpec(
        strokePaths: [
        "M 187.7 221.9 H 836.3 A 85.3 85.3 0 0 1 921.6 307.2 V 716.8 A 85.3 85.3 0 0 1 836.3 802.1 H 187.7 A 85.3 85.3 0 0 1 102.4 716.8 V 307.2 A 85.3 85.3 0 0 1 187.7 221.9 Z",
        "M 256 401.1 H 260.3",
        "M 409.6 401.1 H 413.9",
        "M 563.2 401.1 H 567.5",
        "M 716.8 401.1 H 721.1",
        "M 256 537.6 H 260.3",
        "M 409.6 537.6 H 413.9",
        "M 563.2 537.6 H 567.5",
        "M 768 401.1 V 665.6 H 691.2",
        "M 256 665.6 H 571.7",
    ],
        fillPaths: [],
        strokeWidth: 69.12
    )
    private static let svgNavDisplay = IconSpec(
        strokePaths: [
        "M 196.3 145.1 H 827.7 A 85.3 85.3 0 0 1 913.1 230.4 V 631.5 A 85.3 85.3 0 0 1 827.7 716.8 H 196.3 A 85.3 85.3 0 0 1 110.9 631.5 V 230.4 A 85.3 85.3 0 0 1 196.3 145.1 Z",
        "M 110.9 554.7 H 913.1",
        "M 409.6 716.8 V 870.4",
        "M 614.4 716.8 V 870.4",
        "M 290.1 870.4 H 733.9",
    ],
        fillPaths: [
        "M 477.9 635.7 A 34.1 34.1 0 1 0 546.1 635.7 A 34.1 34.1 0 1 0 477.9 635.7 Z",
    ],
        strokeWidth: 71.68
    )
    private static let svgNavInput = IconSpec(
        strokePaths: [
        "M 170.7 512 H 793.6",
        "M 273.1 409.6 L 136.5 512 L 273.1 614.4",
        "M 332.8 512 C 392.5 512 426.7 315.7 529.1 315.7 H 588.8",
        "M 605.9 251.7 H 691.2 A 17.1 17.1 0 0 1 708.3 268.8 V 354.1 A 17.1 17.1 0 0 1 691.2 371.2 H 605.9 A 17.1 17.1 0 0 1 588.8 354.1 V 268.8 A 17.1 17.1 0 0 1 605.9 251.7 Z",
        "M 452.3 512 C 512 512 546.1 708.3 640 708.3 H 682.7",
        "M 682.7 708.3 A 59.7 59.7 0 1 0 802.1 708.3 A 59.7 59.7 0 1 0 682.7 708.3 Z",
        "M 797.9 512 A 64 64 0 1 0 925.9 512 A 64 64 0 1 0 797.9 512 Z",
    ],
        fillPaths: [],
        strokeWidth: 69.12
    )
    private static let svgNavSecurity = IconSpec(
        strokePaths: [
        "M 512 110.9 L 853.3 230.4 V 486.4 C 853.3 686.9 712.5 844.8 512 913.1 C 311.5 844.8 170.7 686.9 170.7 486.4 V 230.4 Z",
        "M 366.9 516.3 L 469.3 618.7 L 665.6 418.1",
    ],
        fillPaths: [],
        strokeWidth: 73.39
    )
    private static let svgNavNotify = IconSpec(
        strokePaths: [
        "M 512 110.9 V 187.7",
        "M 264.5 435.2 A 247.5 247.5 0 0 1 759.5 435.2 V 546.1 C 759.5 627.2 793.6 691.2 844.8 733.9 C 874.7 759.5 857.6 802.1 819.2 802.1 H 204.8 C 166.4 802.1 149.3 759.5 179.2 733.9 C 230.4 691.2 264.5 627.2 264.5 546.1 Z",
        "M 409.6 802.1 A 102.4 102.4 0 0 0 614.4 802.1",
    ],
        fillPaths: [],
        strokeWidth: 71.68
    )
    private static let svgNavNetwork = IconSpec(
        strokePaths: [
        "M 136.5 512 A 375.5 375.5 0 1 0 887.5 512 A 375.5 375.5 0 1 0 136.5 512 Z",
        "M 136.5 512 H 887.5",
        "M 512 136.5 V 887.5",
        "M 512 136.5 C 622.9 238.9 682.7 371.2 682.7 512 C 682.7 652.8 622.9 785.1 512 887.5",
        "M 512 136.5 C 401.1 238.9 341.3 371.2 341.3 512 C 341.3 652.8 401.1 785.1 512 887.5",
        "M 196.3 332.8 C 298.7 371.2 405.3 388.3 512 388.3 C 618.7 388.3 725.3 371.2 827.7 332.8",
        "M 196.3 691.2 C 298.7 652.8 405.3 635.7 512 635.7 C 618.7 635.7 725.3 652.8 827.7 691.2",
    ],
        fillPaths: [],
        strokeWidth: 66.56
    )
    private static let svgNavFiles = IconSpec(
        strokePaths: [
        "M 119.5 256 A 85.3 85.3 0 0 1 204.8 170.7 H 375.5 C 405.3 170.7 430.9 183.5 448 204.8 L 516.3 281.6 H 819.2 A 85.3 85.3 0 0 1 904.5 366.9 V 776.5 A 85.3 85.3 0 0 1 819.2 861.9 H 204.8 A 85.3 85.3 0 0 1 119.5 776.5 Z",
        "M 358.4 486.4 H 665.6 L 588.8 409.6",
        "M 665.6 674.1 H 358.4 L 435.2 750.9",
    ],
        fillPaths: [],
        strokeWidth: 70.40
    )
    private static let svgNavP2P = IconSpec(
        strokePaths: [
        "M 631.5 221.9 A 85.3 85.3 0 1 0 802.1 221.9 A 85.3 85.3 0 1 0 631.5 221.9 Z",
        "M 563.2 490.7 A 153.6 153.6 0 0 1 870.4 490.7",
        "M 221.9 563.2 A 85.3 85.3 0 1 0 392.5 563.2 A 85.3 85.3 0 1 0 221.9 563.2 Z",
        "M 153.6 832 A 153.6 153.6 0 0 1 460.8 832",
        "M 153.6 392.5 V 281.6 A 128 128 0 0 1 281.6 153.6 H 409.6",
        "M 870.4 631.5 V 742.4 A 128 128 0 0 1 742.4 870.4 H 614.4",
    ],
        fillPaths: [],
        strokeWidth: 69.97
    )
    private static let svgNavAudio = IconSpec(
        strokePaths: [
        "M 129.3 390.2 H 283.8 L 486.8 231.2 V 792.8 L 283.8 633.8 H 129.3 Z",
        "M 637.5 360.0 A 226.3 226.3 0 0 1 637.5 664.0",
        "M 776.9 225.7 A 414.9 414.9 0 0 1 776.9 798.3",
    ],
        fillPaths: [],
        strokeWidth: 71.68
    )
    private static let svgNavMore = IconSpec(
        strokePaths: [
        "M 512 119.5 L 849.1 315.7 V 708.3 L 512 904.5 L 174.9 708.3 V 315.7 Z",
        "M 384 512 A 128 128 0 1 0 640 512 A 128 128 0 1 0 384 512 Z",
    ],
        fillPaths: [],
        strokeWidth: 73.39
    )
    private static let svgPip = IconSpec(
        strokePaths: [
        "M 452.3 827.7 H 221.9 A 93.9 93.9 0 0 1 128 733.9 V 290.1 A 93.9 93.9 0 0 1 221.9 196.3 H 802.1 A 93.9 93.9 0 0 1 896 290.1 V 486.4",
        "M 601.6 580.3 H 840.5 A 64 64 0 0 1 904.5 644.3 V 772.3 A 64 64 0 0 1 840.5 836.3 H 601.6 A 64 64 0 0 1 537.6 772.3 V 644.3 A 64 64 0 0 1 601.6 580.3 Z",
        "M 290.1 358.4 L 477.9 537.6",
        "M 332.8 537.6 H 477.9 V 392.5",
    ],
        fillPaths: [],
        strokeWidth: 71.68
    )
    private static let svgRotateScreen = IconSpec(
        strokePaths: [
        "M 196.3 145.1 H 375.5 A 76.8 76.8 0 0 1 452.3 221.9 V 682.7 A 76.8 76.8 0 0 1 375.5 759.5 H 196.3 A 76.8 76.8 0 0 1 119.5 682.7 V 221.9 A 76.8 76.8 0 0 1 196.3 145.1 Z",
        "M 452.3 546.1 H 802.1 A 76.8 76.8 0 0 1 878.9 622.9 V 819.2 A 76.8 76.8 0 0 1 802.1 896 H 332.8 A 76.8 76.8 0 0 1 256 819.2 V 759.5",
        "M 588.8 162.1 H 716.8 A 110.9 110.9 0 0 1 827.7 273.1 V 401.1",
        "M 742.4 324.3 L 827.7 409.6 L 913.1 324.3",
    ],
        fillPaths: [],
        strokeWidth: 69.97
    )
    private static let svgViewOnly = IconSpec(
        strokePaths: [
        "M 98.1 512 C 204.8 311.5 345.6 221.9 512 221.9 C 678.4 221.9 819.2 311.5 925.9 512 C 819.2 712.5 678.4 802.1 512 802.1 C 345.6 802.1 204.8 712.5 98.1 512 Z",
        "M 375.5 512 A 136.5 136.5 0 1 0 648.5 512 A 136.5 136.5 0 1 0 375.5 512 Z",
    ],
        fillPaths: [],
        strokeWidth: 73.39
    )
    private static let svgAndroidNavRecents = IconSpec(
        strokePaths: [
        "M 409.6 298.7 H 793.6",
        "M 409.6 512 H 793.6",
        "M 409.6 725.3 H 793.6",
    ],
        fillPaths: [
        "M 200.5 298.7 A 46.9 46.9 0 1 0 294.4 298.7 A 46.9 46.9 0 1 0 200.5 298.7 Z",
        "M 200.5 512 A 46.9 46.9 0 1 0 294.4 512 A 46.9 46.9 0 1 0 200.5 512 Z",
        "M 200.5 725.3 A 46.9 46.9 0 1 0 294.4 725.3 A 46.9 46.9 0 1 0 200.5 725.3 Z",
    ],
        strokeWidth: 74.67
    )
    private static let svgAndroidNavHome = IconSpec(
        strokePaths: [
        "M 332.8 204.8 H 691.2 A 128 128 0 0 1 819.2 332.8 V 691.2 A 128 128 0 0 1 691.2 819.2 H 332.8 A 128 128 0 0 1 204.8 691.2 V 332.8 A 128 128 0 0 1 332.8 204.8 Z",
    ],
        fillPaths: [],
        strokeWidth: 74.67
    )
    private static let svgAndroidNavBack = IconSpec(
        strokePaths: [
        "M 648.5 204.8 L 341.3 512 L 648.5 819.2",
    ],
        fillPaths: [],
        strokeWidth: 75.95
    )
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
