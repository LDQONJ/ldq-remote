import AppKit
import Foundation
import LdqStreamerCore

/// Shadcn/Zinc monochrome color palette & video overlay constants synchronized with Windows (`hud_overlay.cpp`) and Android.
struct HudPalette {
    let isLight: Bool

    let appBackground: NSColor
    let surfaceElevated: NSColor
    let surfaceSubtle: NSColor
    let hairlineBorder: NSColor
    let borderStrong: NSColor

    let textPrimary: NSColor
    let textSecondary: NSColor
    let textMuted: NSColor

    let accentPrimary: NSColor
    let accentPrimaryHover: NSColor
    let accentOnPrimary: NSColor

    let statusSuccess: NSColor
    let statusWarning: NSColor
    let statusDanger: NSColor

    let panelSurface: NSColor
    let panelBorder: NSColor

    let rowHoverBg: NSColor
    let segHoverBg: NSColor
    let chipHoverBg: NSColor
    let routeHoverBg: NSColor
    let routeActiveBg: NSColor
    let routeActiveBorder: NSColor

    let warnCardBg: NSColor
    let warnCardBorder: NSColor
    let dangerCardBg: NSColor
    let dangerCardBorder: NSColor
    let dangerBtnBg: NSColor
    let dangerBtnHoverBg: NSColor
    let waitConnectingBadgeBg: NSColor
    let waitConnectingBadgeBd: NSColor
    let waitCancelHoverBg: NSColor
    let selectedTileHoverBg: NSColor
    let scrim: NSColor

    // Video-stream overlay constants (always high contrast regardless of panel light/dark mode)
    static let overlayTextPrimary = NSColor(srgbRed: 244 / 255, green: 244 / 255, blue: 245 / 255, alpha: 1.0)
    static let overlaySuccess = NSColor(srgbRed: 52 / 255, green: 199 / 255, blue: 89 / 255, alpha: 1.0)
    static let overlayWarning = NSColor(srgbRed: 245 / 255, green: 158 / 255, blue: 11 / 255, alpha: 1.0)
    static let overlayDanger = NSColor(srgbRed: 239 / 255, green: 68 / 255, blue: 68 / 255, alpha: 1.0)

    static let capsuleFill = NSColor(srgbRed: 19 / 255, green: 19 / 255, blue: 22 / 255, alpha: 0.80)
    static let capsuleFillHover = NSColor(srgbRed: 27 / 255, green: 27 / 255, blue: 32 / 255, alpha: 0.94)
    static let capsuleBorder = NSColor(srgbRed: 1, green: 1, blue: 1, alpha: 0.30)
    static let capsuleBorderHover = NSColor(srgbRed: 1, green: 1, blue: 1, alpha: 0.55)

    static let compactOrbFill = NSColor(srgbRed: 60 / 255, green: 60 / 255, blue: 68 / 255, alpha: 0.58)
    static let compactOrbFillHover = NSColor(srgbRed: 76 / 255, green: 76 / 255, blue: 86 / 255, alpha: 0.82)
    static let compactOrbBorder = NSColor(srgbRed: 1, green: 1, blue: 1, alpha: 0.26)
    static let compactOrbBorderHover = NSColor(srgbRed: 1, green: 1, blue: 1, alpha: 0.44)

    static let hudTextFill = NSColor(srgbRed: 250 / 255, green: 250 / 255, blue: 250 / 255, alpha: 0.94)
    static let hudOutlineCard = NSColor(srgbRed: 9 / 255, green: 9 / 255, blue: 11 / 255, alpha: 0.58)
    static let hudOutlineDiag = NSColor(srgbRed: 9 / 255, green: 9 / 255, blue: 11 / 255, alpha: 0.22)

    // Semantic aliases
    var panelBg: NSColor { panelSurface }
    var modalSurface: NSColor {
        isLight
            ? NSColor(srgbRed: 1, green: 1, blue: 1, alpha: 0.96)
            : NSColor(srgbRed: 19 / 255, green: 19 / 255, blue: 22 / 255, alpha: 0.96)
    }
    var toastSurface: NSColor {
        isLight
            ? NSColor(srgbRed: 1, green: 1, blue: 1, alpha: 0.92)
            : NSColor(srgbRed: 19 / 255, green: 19 / 255, blue: 22 / 255, alpha: 0.92)
    }
    var toastInfoDot: NSColor {
        isLight
            ? NSColor(srgbRed: 39 / 255, green: 39 / 255, blue: 42 / 255, alpha: 1.0)
            : NSColor(srgbRed: 228 / 255, green: 228 / 255, blue: 231 / 255, alpha: 1.0)
    }
    var cardBg: NSColor { surfaceSubtle }
    var border: NSColor { panelBorder }
    var borderSoft: NSColor { hairlineBorder }
    var accent: NSColor { accentPrimary }
    var accentSoft: NSColor { accentPrimary.withAlphaComponent(0.14) }
    var green: NSColor { statusSuccess }
    var greenSoft: NSColor { routeActiveBg }
    var amber: NSColor { statusWarning }
    var red: NSColor { statusDanger }
    var redSoft: NSColor { dangerCardBg }

    static let dark = HudPalette(
        isLight: false,
        appBackground: NSColor(srgbRed: 10 / 255, green: 10 / 255, blue: 12 / 255, alpha: 1.0),
        surfaceElevated: NSColor(srgbRed: 27 / 255, green: 27 / 255, blue: 32 / 255, alpha: 1.0),
        surfaceSubtle: NSColor(srgbRed: 23 / 255, green: 23 / 255, blue: 27 / 255, alpha: 1.0),
        hairlineBorder: NSColor(srgbRed: 39 / 255, green: 39 / 255, blue: 46 / 255, alpha: 1.0),
        borderStrong: NSColor(srgbRed: 58 / 255, green: 58 / 255, blue: 68 / 255, alpha: 1.0),
        textPrimary: NSColor(srgbRed: 244 / 255, green: 244 / 255, blue: 245 / 255, alpha: 1.0),
        textSecondary: NSColor(srgbRed: 161 / 255, green: 161 / 255, blue: 170 / 255, alpha: 1.0),
        textMuted: NSColor(srgbRed: 113 / 255, green: 113 / 255, blue: 122 / 255, alpha: 1.0),
        accentPrimary: NSColor(srgbRed: 250 / 255, green: 250 / 255, blue: 250 / 255, alpha: 1.0),
        accentPrimaryHover: NSColor(srgbRed: 1.0, green: 1.0, blue: 1.0, alpha: 1.0),
        accentOnPrimary: NSColor(srgbRed: 9 / 255, green: 9 / 255, blue: 11 / 255, alpha: 1.0),
        statusSuccess: NSColor(srgbRed: 52 / 255, green: 199 / 255, blue: 89 / 255, alpha: 1.0),
        statusWarning: NSColor(srgbRed: 245 / 255, green: 158 / 255, blue: 11 / 255, alpha: 1.0),
        statusDanger: NSColor(srgbRed: 239 / 255, green: 68 / 255, blue: 68 / 255, alpha: 1.0),
        panelSurface: NSColor(srgbRed: 17 / 255, green: 17 / 255, blue: 22 / 255, alpha: 0.96),
        panelBorder: NSColor(srgbRed: 58 / 255, green: 58 / 255, blue: 68 / 255, alpha: 0.72),
        rowHoverBg: NSColor(srgbRed: 39 / 255, green: 39 / 255, blue: 46 / 255, alpha: 0.35),
        segHoverBg: NSColor(srgbRed: 39 / 255, green: 39 / 255, blue: 46 / 255, alpha: 0.50),
        chipHoverBg: NSColor(srgbRed: 38 / 255, green: 38 / 255, blue: 46 / 255, alpha: 1.0),
        routeHoverBg: NSColor(srgbRed: 36 / 255, green: 36 / 255, blue: 44 / 255, alpha: 1.0),
        routeActiveBg: NSColor(srgbRed: 52 / 255, green: 199 / 255, blue: 89 / 255, alpha: 0.14),
        routeActiveBorder: NSColor(srgbRed: 52 / 255, green: 199 / 255, blue: 89 / 255, alpha: 0.58),
        warnCardBg: NSColor(srgbRed: 245 / 255, green: 158 / 255, blue: 11 / 255, alpha: 0.14),
        warnCardBorder: NSColor(srgbRed: 245 / 255, green: 158 / 255, blue: 11 / 255, alpha: 0.55),
        dangerCardBg: NSColor(srgbRed: 239 / 255, green: 68 / 255, blue: 68 / 255, alpha: 0.14),
        dangerCardBorder: NSColor(srgbRed: 239 / 255, green: 68 / 255, blue: 68 / 255, alpha: 0.55),
        dangerBtnBg: NSColor(srgbRed: 239 / 255, green: 68 / 255, blue: 68 / 255, alpha: 0.10),
        dangerBtnHoverBg: NSColor(srgbRed: 239 / 255, green: 68 / 255, blue: 68 / 255, alpha: 0.22),
        waitConnectingBadgeBg: NSColor(srgbRed: 250 / 255, green: 250 / 255, blue: 250 / 255, alpha: 0.10),
        waitConnectingBadgeBd: NSColor(srgbRed: 250 / 255, green: 250 / 255, blue: 250 / 255, alpha: 0.30),
        waitCancelHoverBg: NSColor(srgbRed: 1.0, green: 1.0, blue: 1.0, alpha: 0.08),
        selectedTileHoverBg: NSColor(srgbRed: 250 / 255, green: 250 / 255, blue: 250 / 255, alpha: 0.92),
        scrim: NSColor(srgbRed: 9 / 255, green: 9 / 255, blue: 11 / 255, alpha: 0.72)
    )

    static let light = HudPalette(
        isLight: true,
        appBackground: NSColor(srgbRed: 244 / 255, green: 245 / 255, blue: 247 / 255, alpha: 1.0),
        surfaceElevated: NSColor(srgbRed: 241 / 255, green: 243 / 255, blue: 246 / 255, alpha: 1.0),
        surfaceSubtle: NSColor(srgbRed: 248 / 255, green: 249 / 255, blue: 251 / 255, alpha: 1.0),
        hairlineBorder: NSColor(srgbRed: 226 / 255, green: 229 / 255, blue: 235 / 255, alpha: 1.0),
        borderStrong: NSColor(srgbRed: 203 / 255, green: 208 / 255, blue: 216 / 255, alpha: 1.0),
        textPrimary: NSColor(srgbRed: 17 / 255, green: 24 / 255, blue: 39 / 255, alpha: 1.0),
        textSecondary: NSColor(srgbRed: 75 / 255, green: 85 / 255, blue: 99 / 255, alpha: 1.0),
        textMuted: NSColor(srgbRed: 107 / 255, green: 114 / 255, blue: 128 / 255, alpha: 1.0),
        accentPrimary: NSColor(srgbRed: 24 / 255, green: 24 / 255, blue: 27 / 255, alpha: 1.0),
        accentPrimaryHover: NSColor(srgbRed: 39 / 255, green: 39 / 255, blue: 42 / 255, alpha: 1.0),
        accentOnPrimary: NSColor(srgbRed: 1.0, green: 1.0, blue: 1.0, alpha: 1.0),
        statusSuccess: NSColor(srgbRed: 22 / 255, green: 163 / 255, blue: 74 / 255, alpha: 1.0),
        statusWarning: NSColor(srgbRed: 217 / 255, green: 119 / 255, blue: 6 / 255, alpha: 1.0),
        statusDanger: NSColor(srgbRed: 220 / 255, green: 38 / 255, blue: 38 / 255, alpha: 1.0),
        panelSurface: NSColor(srgbRed: 1.0, green: 1.0, blue: 1.0, alpha: 0.97),
        panelBorder: NSColor(srgbRed: 203 / 255, green: 208 / 255, blue: 216 / 255, alpha: 0.92),
        rowHoverBg: NSColor(srgbRed: 15 / 255, green: 23 / 255, blue: 42 / 255, alpha: 0.05),
        segHoverBg: NSColor(srgbRed: 15 / 255, green: 23 / 255, blue: 42 / 255, alpha: 0.07),
        chipHoverBg: NSColor(srgbRed: 229 / 255, green: 231 / 255, blue: 235 / 255, alpha: 1.0),
        routeHoverBg: NSColor(srgbRed: 235 / 255, green: 238 / 255, blue: 243 / 255, alpha: 1.0),
        routeActiveBg: NSColor(srgbRed: 22 / 255, green: 163 / 255, blue: 74 / 255, alpha: 0.10),
        routeActiveBorder: NSColor(srgbRed: 22 / 255, green: 163 / 255, blue: 74 / 255, alpha: 0.45),
        warnCardBg: NSColor(srgbRed: 217 / 255, green: 119 / 255, blue: 6 / 255, alpha: 0.10),
        warnCardBorder: NSColor(srgbRed: 217 / 255, green: 119 / 255, blue: 6 / 255, alpha: 0.42),
        dangerCardBg: NSColor(srgbRed: 220 / 255, green: 38 / 255, blue: 38 / 255, alpha: 0.08),
        dangerCardBorder: NSColor(srgbRed: 220 / 255, green: 38 / 255, blue: 38 / 255, alpha: 0.42),
        dangerBtnBg: NSColor(srgbRed: 220 / 255, green: 38 / 255, blue: 38 / 255, alpha: 0.08),
        dangerBtnHoverBg: NSColor(srgbRed: 220 / 255, green: 38 / 255, blue: 38 / 255, alpha: 0.16),
        waitConnectingBadgeBg: NSColor(srgbRed: 24 / 255, green: 24 / 255, blue: 27 / 255, alpha: 0.07),
        waitConnectingBadgeBd: NSColor(srgbRed: 24 / 255, green: 24 / 255, blue: 27 / 255, alpha: 0.22),
        waitCancelHoverBg: NSColor(srgbRed: 229 / 255, green: 231 / 255, blue: 235 / 255, alpha: 1.0),
        selectedTileHoverBg: NSColor(srgbRed: 39 / 255, green: 39 / 255, blue: 42 / 255, alpha: 0.92),
        scrim: NSColor(srgbRed: 15 / 255, green: 23 / 255, blue: 42 / 255, alpha: 0.56)
    )
}

enum HudUiFactory {
    private(set) static var preferredUiFontFamily: String = ""

    @discardableResult
    static func setPreferredUiFontFamily(_ raw: String?) -> Bool {
        let next = normalizeViewerFontFamily(raw)
        if next == preferredUiFontFamily {
            return false
        }
        preferredUiFontFamily = next
        return true
    }

    static func uiFont(size: CGFloat, weight: NSFont.Weight = .regular, monospaced: Bool = false) -> NSFont {
        if monospaced {
            return NSFont.monospacedDigitSystemFont(ofSize: size, weight: weight)
        }
        if !preferredUiFontFamily.isEmpty {
            let desc = NSFontDescriptor(fontAttributes: [
                .family: preferredUiFontFamily,
                .traits: [NSFontDescriptor.TraitKey.weight: weight.rawValue],
            ])
            if let f = NSFont(descriptor: desc, size: size) {
                return f
            }
            if let base = NSFont(descriptor: NSFontDescriptor(fontAttributes: [.family: preferredUiFontFamily]), size: size) {
                if weight.rawValue >= NSFont.Weight.semibold.rawValue {
                    return NSFontManager.shared.convert(base, toHaveTrait: .boldFontMask)
                }
                return base
            }
        }
        return NSFont.systemFont(ofSize: size, weight: weight)
    }

    static func makeLabel(
        _ text: String = "",
        size: CGFloat = 12,
        weight: NSFont.Weight = .regular,
        color: NSColor = .labelColor,
        monospaced: Bool = false
    ) -> NSTextField {
        let lbl = NSTextField(labelWithString: text)
        lbl.font = uiFont(size: size, weight: weight, monospaced: monospaced)
        lbl.textColor = color
        lbl.lineBreakMode = .byTruncatingTail
        lbl.maximumNumberOfLines = 1
        lbl.translatesAutoresizingMaskIntoConstraints = false
        return lbl
    }

    static func makeWrappingLabel(
        _ text: String = "",
        size: CGFloat = 11.5,
        weight: NSFont.Weight = .regular,
        color: NSColor = .secondaryLabelColor
    ) -> NSTextField {
        let lbl = NSTextField(wrappingLabelWithString: text)
        lbl.font = uiFont(size: size, weight: weight)
        lbl.textColor = color
        lbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        lbl.translatesAutoresizingMaskIntoConstraints = false
        return lbl
    }

    static func makeDivider(palette: HudPalette) -> NSView {
        let v = NSView()
        v.wantsLayer = true
        v.layer?.backgroundColor = palette.hairlineBorder.withAlphaComponent(0.75).cgColor
        v.translatesAutoresizingMaskIntoConstraints = false
        v.heightAnchor.constraint(equalToConstant: 1).isActive = true
        return v
    }

    static func makeCardContainer(
        palette: HudPalette,
        elevated: Bool = false,
        cornerRadius: CGFloat = 12
    ) -> NSView {
        let v = NSView()
        v.wantsLayer = true
        v.translatesAutoresizingMaskIntoConstraints = false
        v.layer?.backgroundColor = (elevated ? palette.surfaceElevated : palette.surfaceSubtle).cgColor
        v.layer?.borderColor = palette.hairlineBorder.cgColor
        v.layer?.borderWidth = 1
        v.layer?.cornerRadius = cornerRadius
        return v
    }

    static func makeSplitRow(
        left: NSView,
        right: NSView,
        spacing: CGFloat = 8,
        insets: NSEdgeInsets = NSEdgeInsets()
    ) -> NSView {
        let row = NSView()
        row.translatesAutoresizingMaskIntoConstraints = false
        left.translatesAutoresizingMaskIntoConstraints = false
        right.translatesAutoresizingMaskIntoConstraints = false
        left.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        right.setContentHuggingPriority(.required, for: .horizontal)
        right.setContentCompressionResistancePriority(.required, for: .horizontal)

        row.addSubview(left)
        row.addSubview(right)

        let leftTopOpt = left.topAnchor.constraint(equalTo: row.topAnchor, constant: insets.top)
        leftTopOpt.priority = .defaultHigh
        let leftBotOpt = left.bottomAnchor.constraint(equalTo: row.bottomAnchor, constant: -insets.bottom)
        leftBotOpt.priority = .defaultHigh
        let rightTopOpt = right.topAnchor.constraint(equalTo: row.topAnchor, constant: insets.top)
        rightTopOpt.priority = .defaultHigh
        let rightBotOpt = right.bottomAnchor.constraint(equalTo: row.bottomAnchor, constant: -insets.bottom)
        rightBotOpt.priority = .defaultHigh

        NSLayoutConstraint.activate([
            left.leadingAnchor.constraint(equalTo: row.leadingAnchor, constant: insets.left),
            right.trailingAnchor.constraint(equalTo: row.trailingAnchor, constant: -insets.right),
            left.trailingAnchor.constraint(lessThanOrEqualTo: right.leadingAnchor, constant: -spacing),

            left.topAnchor.constraint(greaterThanOrEqualTo: row.topAnchor, constant: insets.top),
            left.bottomAnchor.constraint(lessThanOrEqualTo: row.bottomAnchor, constant: -insets.bottom),
            left.centerYAnchor.constraint(equalTo: row.centerYAnchor),
            leftTopOpt,
            leftBotOpt,

            right.topAnchor.constraint(greaterThanOrEqualTo: row.topAnchor, constant: insets.top),
            right.bottomAnchor.constraint(lessThanOrEqualTo: row.bottomAnchor, constant: -insets.bottom),
            right.centerYAnchor.constraint(equalTo: row.centerYAnchor),
            rightTopOpt,
            rightBotOpt,
        ])
        return row
    }

    static func makeToggleRow(
        title: String,
        subtitle: String? = nil,
        isOn: Bool,
        isEnabled: Bool = true,
        palette: HudPalette,
        onToggle: @escaping (Bool) -> Void
    ) -> HudToggleRowView {
        HudToggleRowView(
            title: title,
            subtitle: subtitle,
            isOn: isOn,
            isEnabled: isEnabled,
            palette: palette,
            onToggle: onToggle
        )
    }
}

/// Vector SVG icon view backed by `HudVectorIcons` (1:1 shared paths with Windows & Android).
final class HudSvgIconView: NSView {
    var iconId: HudIconId {
        didSet { needsDisplay = true }
    }
    var tintColor: NSColor {
        didSet { needsDisplay = true }
    }

    init(icon: HudIconId, tint: NSColor) {
        self.iconId = icon
        self.tintColor = tint
        super.init(frame: .zero)
        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    override var isOpaque: Bool { false }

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

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }
        HudVectorIcons.draw(iconId, in: ctx, rect: bounds, color: tintColor.cgColor, isFlipped: isFlipped)
    }
}

/// Custom monochrome pill toggle switch aligned with Windows (`Style::SWITCH_ROW`) and Android MinimalSwitch.
final class HudPillSwitch: NSView {
    private let thumbLayer = CALayer()
    private let palette: HudPalette
    var handlesClickInternally: Bool = true
    private var isOn: Bool
    private var isEnabled: Bool
    private let onChange: (Bool) -> Void
    private var pressed: Bool = false

    override var intrinsicContentSize: NSSize { NSSize(width: 40, height: 22) }

    init(isOn: Bool, isEnabled: Bool, palette: HudPalette, onChange: @escaping (Bool) -> Void) {
        self.isOn = isOn
        self.isEnabled = isEnabled
        self.palette = palette
        self.onChange = onChange
        super.init(frame: NSRect(x: 0, y: 0, width: 40, height: 22))
        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        setContentHuggingPriority(.required, for: .horizontal)
        setContentCompressionResistancePriority(.required, for: .horizontal)
        widthAnchor.constraint(equalToConstant: 40).isActive = true
        heightAnchor.constraint(equalToConstant: 22).isActive = true

        layer?.cornerRadius = 11
        layer?.borderWidth = 1
        thumbLayer.cornerRadius = 7
        layer?.addSublayer(thumbLayer)
        syncAppearance(animated: false)
    }

    func setOn(_ newValue: Bool, animated: Bool) {
        guard isOn != newValue else { return }
        isOn = newValue
        syncAppearance(animated: animated)
    }

    override func hitTest(_ point: NSPoint) -> NSView? {
        handlesClickInternally ? super.hitTest(point) : nil
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    override func layout() {
        super.layout()
        syncThumbFrame()
    }

    override func mouseDown(with event: NSEvent) {
        _ = event
        pressed = true
    }

    override func mouseUp(with event: NSEvent) {
        defer { pressed = false }
        guard pressed, isEnabled else { return }
        let pt = convert(event.locationInWindow, from: nil)
        guard bounds.contains(pt) else { return }
        isOn.toggle()
        syncAppearance(animated: true)
        onChange(isOn)
    }

    private func syncAppearance(animated: Bool) {
        let trackBg: NSColor
        let trackBorder: NSColor
        let thumbColor: NSColor
        if !isEnabled {
            trackBg = palette.surfaceElevated
            trackBorder = palette.hairlineBorder
            thumbColor = palette.textMuted
        } else if isOn {
            trackBg = palette.accentPrimary
            trackBorder = palette.accentPrimary
            thumbColor = palette.accentOnPrimary
        } else {
            trackBg = palette.appBackground
            trackBorder = palette.borderStrong
            thumbColor = palette.textSecondary
        }
        CATransaction.begin()
        if !animated { CATransaction.setDisableActions(true) }
        CATransaction.setAnimationDuration(0.14)
        layer?.backgroundColor = trackBg.cgColor
        layer?.borderColor = trackBorder.cgColor
        thumbLayer.backgroundColor = thumbColor.cgColor
        syncThumbFrame()
        CATransaction.commit()
    }

    private func syncThumbFrame() {
        let d: CGFloat = 14
        let y: CGFloat = (22 - d) * 0.5
        let x: CGFloat = isOn ? (40 - d - 4) : 4
        thumbLayer.frame = CGRect(x: x, y: y, width: d, height: d)
    }
}

/// Full-width interactive toggle row matching Windows `Style::SWITCH_ROW` with pinned trailing switch & row hover highlight.
final class HudToggleRowView: NSView {
    private let switchView: HudPillSwitch
    private let palette: HudPalette
    private let isEnabled: Bool
    private var isOn: Bool
    private let onToggle: (Bool) -> Void
    private var hovered: Bool = false
    private var pressed: Bool = false
    private var hoverArea: NSTrackingArea?

    init(
        title: String,
        subtitle: String? = nil,
        isOn: Bool,
        isEnabled: Bool = true,
        palette: HudPalette,
        onToggle: @escaping (Bool) -> Void
    ) {
        self.palette = palette
        self.isEnabled = isEnabled
        self.isOn = isOn
        self.onToggle = onToggle
        self.switchView = HudPillSwitch(isOn: isOn, isEnabled: isEnabled, palette: palette) { _ in }
        super.init(frame: .zero)

        switchView.handlesClickInternally = false
        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        layer?.cornerRadius = 8

        let textStack = NSStackView()
        textStack.orientation = .vertical
        textStack.alignment = .leading
        textStack.spacing = 2
        textStack.translatesAutoresizingMaskIntoConstraints = false
        textStack.setContentHuggingPriority(.defaultLow, for: .horizontal)
        textStack.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)

        let titleLbl = HudUiFactory.makeLabel(
            title,
            size: 13,
            weight: .regular,
            color: isEnabled ? palette.textPrimary : palette.textMuted
        )
        titleLbl.setContentHuggingPriority(.defaultLow, for: .horizontal)
        titleLbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        textStack.addArrangedSubview(titleLbl)

        if let subtitle, !subtitle.isEmpty {
            let subLbl = HudUiFactory.makeWrappingLabel(subtitle, size: 11, color: palette.textMuted)
            subLbl.setContentHuggingPriority(.defaultLow, for: .horizontal)
            subLbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
            textStack.addArrangedSubview(subLbl)
            subLbl.widthAnchor.constraint(equalTo: textStack.widthAnchor).isActive = true
        }

        addSubview(textStack)
        addSubview(switchView)

        let topOpt = textStack.topAnchor.constraint(equalTo: topAnchor, constant: 7)
        topOpt.priority = .defaultHigh
        let botOpt = textStack.bottomAnchor.constraint(equalTo: bottomAnchor, constant: -7)
        botOpt.priority = .defaultHigh

        NSLayoutConstraint.activate([
            heightAnchor.constraint(greaterThanOrEqualToConstant: 46),

            switchView.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -4),
            switchView.centerYAnchor.constraint(equalTo: centerYAnchor),

            textStack.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 4),
            textStack.trailingAnchor.constraint(equalTo: switchView.leadingAnchor, constant: -12),
            textStack.centerYAnchor.constraint(equalTo: centerYAnchor),
            textStack.topAnchor.constraint(greaterThanOrEqualTo: topAnchor, constant: 7),
            textStack.bottomAnchor.constraint(lessThanOrEqualTo: bottomAnchor, constant: -7),
            topOpt,
            botOpt,
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    func setOn(_ newValue: Bool, animated: Bool) {
        isOn = newValue
        switchView.setOn(newValue, animated: animated)
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let hoverArea { removeTrackingArea(hoverArea) }
        guard isEnabled else { return }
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
        guard isEnabled else { return }
        hovered = true
        layer?.backgroundColor = palette.rowHoverBg.cgColor
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        hovered = false
        layer?.backgroundColor = NSColor.clear.cgColor
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func mouseDown(with event: NSEvent) {
        _ = event
        guard isEnabled else { return }
        pressed = true
    }

    override func mouseUp(with event: NSEvent) {
        defer { pressed = false }
        guard pressed, isEnabled else { return }
        let pt = convert(event.locationInWindow, from: nil)
        if bounds.contains(pt) {
            isOn.toggle()
            switchView.setOn(isOn, animated: true)
            onToggle(isOn)
        }
    }
}

/// Interactive hoverable pill/action chip matching Windows `CHIP`, `ACTION_CHIP`, `DANGER_BTN`, and `TEXT_BTN` styles.
final class CallbackButton: NSButton {
    enum Variant {
        case chip(selected: Bool)
        case actionChip
        case primaryFill
        case danger
        case neutralOutline
        case text
    }

    var onPress: (() -> Void)?
    private var variant: Variant = .actionChip
    private var buttonPalette: HudPalette = .dark
    private var buttonTitleText: String = ""
    private var buttonFontSize: CGFloat = 12
    private var hovered: Bool = false
    private var hoverArea: NSTrackingArea?

    static func pill(
        _ title: String,
        palette: HudPalette,
        selected: Bool = false,
        enabled: Bool = true,
        destructive: Bool = false,
        accentFill: Bool = false,
        isActionChip: Bool = false,
        fontSize: CGFloat = 11.5,
        cornerRadius: CGFloat = 8,
        minHeight: CGFloat = 28,
        onPress: @escaping () -> Void
    ) -> CallbackButton {
        let variant: Variant
        if destructive {
            variant = .danger
        } else if accentFill {
            variant = .primaryFill
        } else if isActionChip {
            variant = .actionChip
        } else {
            variant = .chip(selected: selected)
        }
        let btn = make(title: title, palette: palette, variant: variant, fontSize: fontSize, cornerRadius: cornerRadius, minHeight: minHeight, onPress: onPress)
        btn.isEnabled = enabled
        return btn
    }

    static func make(
        title: String,
        palette: HudPalette,
        variant: Variant,
        fontSize: CGFloat = 12,
        cornerRadius: CGFloat = 8,
        minHeight: CGFloat = 30,
        onPress: @escaping () -> Void
    ) -> CallbackButton {
        let btn = CallbackButton(frame: .zero)
        btn.onPress = onPress
        btn.variant = variant
        btn.buttonPalette = palette
        btn.buttonTitleText = title
        btn.buttonFontSize = fontSize
        btn.target = btn
        btn.action = #selector(handleClick)
        btn.isBordered = false
        btn.wantsLayer = true
        btn.translatesAutoresizingMaskIntoConstraints = false
        btn.layer?.cornerRadius = cornerRadius
        btn.layer?.borderWidth = 1
        btn.heightAnchor.constraint(greaterThanOrEqualToConstant: minHeight).isActive = true
        btn.applyStyle()
        return btn
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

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
        applyStyle()
    }

    func updateAppearance(
        title: String? = nil,
        variant: Variant? = nil,
        palette: HudPalette? = nil
    ) {
        if let title {
            buttonTitleText = title
        }
        if let variant {
            self.variant = variant
        }
        if let palette {
            buttonPalette = palette
        }
        applyStyle()
    }

    override var isEnabled: Bool {
        didSet { applyStyle() }
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        hovered = false
        applyStyle()
    }

    private func applyStyle() {
        let p = buttonPalette
        let fg: NSColor
        let bg: NSColor
        let border: NSColor
        let weight: NSFont.Weight

        switch variant {
        case let .chip(selected):
            if !isEnabled {
                fg = p.textMuted
                bg = p.surfaceSubtle
                border = p.hairlineBorder
                weight = .medium
            } else if selected {
                fg = p.accentOnPrimary
                bg = hovered ? p.selectedTileHoverBg : p.accentPrimary
                border = p.accentPrimary
                weight = .semibold
            } else {
                fg = hovered ? p.textPrimary : p.textSecondary
                bg = hovered ? p.surfaceElevated : p.appBackground
                border = hovered ? p.borderStrong : p.hairlineBorder
                weight = .medium
            }
        case .actionChip:
            if isEnabled {
                fg = p.textPrimary
                bg = hovered ? p.chipHoverBg : p.surfaceElevated
                border = hovered ? p.textSecondary : p.hairlineBorder
            } else {
                fg = p.textMuted
                bg = p.surfaceSubtle
                border = p.hairlineBorder
            }
            weight = .medium
        case .primaryFill:
            fg = p.accentOnPrimary
            bg = hovered ? p.accentPrimaryHover : p.accentPrimary
            border = p.accentPrimary
            weight = .semibold
        case .danger:
            fg = p.statusDanger
            bg = hovered ? p.dangerBtnHoverBg : p.dangerBtnBg
            border = p.dangerCardBorder
            weight = .semibold
        case .neutralOutline:
            fg = p.textPrimary
            bg = hovered ? p.waitCancelHoverBg : p.surfaceElevated
            border = p.panelBorder
            weight = .semibold
        case .text:
            fg = hovered ? p.textPrimary : p.textSecondary
            bg = hovered ? p.surfaceElevated : .clear
            border = hovered ? p.hairlineBorder : .clear
            weight = .medium
        }

        layer?.backgroundColor = bg.cgColor
        layer?.borderColor = border.cgColor
        attributedTitle = NSAttributedString(
            string: " \(buttonTitleText) ",
            attributes: [
                .foregroundColor: fg,
                .font: HudUiFactory.uiFont(size: buttonFontSize, weight: weight),
            ]
        )
    }

    @objc private func handleClick() {
        guard isEnabled else { return }
        onPress?()
    }
}

/// Hero quick-action tile matching Windows `Style::HERO_TILE` & Android `PanelQuickTile` with shared SVG vector icons.
final class HudHeroTileButton: NSView {
    let tileKey: String
    weak var reorderHost: HudHeroTileRowView?
    private let iconView: HudSvgIconView
    private let titleLabel: NSTextField
    private let palette: HudPalette
    private let selected: Bool
    private let danger: Bool
    private let onPress: () -> Void
    private var hovered: Bool = false
    private var pressed: Bool = false
    private var didDragScroll: Bool = false
    private var isDraggingReorder: Bool = false
    private var dragStartWinPt: NSPoint = .zero
    private var hoverArea: NSTrackingArea?

    init(
        tileKey: String = "",
        title: String,
        icon: HudIconId,
        palette: HudPalette,
        selected: Bool = false,
        danger: Bool = false,
        height: CGFloat = 62,
        onPress: @escaping () -> Void
    ) {
        self.tileKey = tileKey
        self.palette = palette
        self.selected = selected
        self.danger = danger
        self.onPress = onPress
        self.iconView = HudSvgIconView(icon: icon, tint: palette.textSecondary)
        self.titleLabel = HudUiFactory.makeLabel(title, size: 11, weight: .medium, color: palette.textSecondary)
        super.init(frame: .zero)

        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        layer?.cornerRadius = 11
        layer?.borderWidth = 1

        titleLabel.alignment = .center

        let stack = NSStackView(views: [iconView, titleLabel])
        stack.orientation = .vertical
        stack.alignment = .centerX
        stack.spacing = 4
        stack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(stack)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: height),
            iconView.widthAnchor.constraint(equalToConstant: 20),
            iconView.heightAnchor.constraint(equalToConstant: 20),
            stack.centerXAnchor.constraint(equalTo: centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: centerYAnchor),
            stack.leadingAnchor.constraint(greaterThanOrEqualTo: leadingAnchor, constant: 3),
            stack.trailingAnchor.constraint(lessThanOrEqualTo: trailingAnchor, constant: -3),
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

    func setDraggingReorder(_ dragging: Bool) {
        isDraggingReorder = dragging
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer?.zPosition = dragging ? 10 : 0
        layer?.borderWidth = dragging ? 1.8 : 1
        layer?.shadowColor = NSColor.black.cgColor
        layer?.shadowOpacity = dragging ? (palette.isLight ? 0.16 : 0.35) : 0
        layer?.shadowRadius = dragging ? 8 : 0
        layer?.shadowOffset = dragging ? CGSize(width: 0, height: -2) : .zero
        if !dragging {
            layer?.transform = CATransform3DIdentity
        }
        CATransaction.commit()
        applyColors()
    }

    override func mouseDown(with event: NSEvent) {
        pressed = true
        didDragScroll = false
        dragStartWinPt = event.locationInWindow
        if let scroller = enclosingScrollView as? HudHorizontalTileScrollView {
            scroller.beginTileDragScroll(windowPoint: dragStartWinPt)
        }
        reorderHost?.beginPendingTileReorder(tile: self, windowPoint: dragStartWinPt)
    }

    override func mouseDragged(with event: NSEvent) {
        guard pressed else { return }
        let curPt = event.locationInWindow
        if isDraggingReorder {
            reorderHost?.updateTileReorder(windowPoint: curPt)
            return
        }
        if abs(curPt.x - dragStartWinPt.x) >= 5 || abs(curPt.y - dragStartWinPt.y) >= 5 {
            reorderHost?.cancelPendingTileReorder()
        }
        guard let scroller = enclosingScrollView as? HudHorizontalTileScrollView else { return }
        guard scroller.maxScrollX > 0.5 else { return }
        if !didDragScroll && abs(curPt.x - dragStartWinPt.x) >= 5 {
            didDragScroll = true
        }
        if didDragScroll {
            scroller.continueTileDragScroll(windowPoint: curPt)
        }
    }

    override func mouseUp(with event: NSEvent) {
        let wasReordering = isDraggingReorder
        defer {
            pressed = false
            didDragScroll = false
        }
        if wasReordering {
            reorderHost?.finishTileReorder()
            return
        }
        reorderHost?.cancelPendingTileReorder()
        guard pressed, !didDragScroll else { return }
        let pt = convert(event.locationInWindow, from: nil)
        if bounds.contains(pt) {
            onPress()
        }
    }

    private func applyColors() {
        let bg: NSColor
        let border: NSColor
        let fg: NSColor
        let dragBlue = NSColor(srgbRed: 59.0 / 255.0, green: 130.0 / 255.0, blue: 246.0 / 255.0, alpha: 1.0)
        if danger {
            bg = hovered ? palette.dangerBtnHoverBg : palette.dangerBtnBg
            border = isDraggingReorder ? dragBlue : palette.dangerCardBorder
            fg = palette.statusDanger
        } else if selected {
            bg = hovered ? palette.selectedTileHoverBg : palette.accentPrimary
            border = isDraggingReorder ? dragBlue : palette.accentPrimary
            fg = palette.accentOnPrimary
        } else if isDraggingReorder {
            bg = palette.surfaceElevated
            border = dragBlue
            fg = palette.textPrimary
        } else if hovered {
            bg = palette.surfaceElevated
            border = palette.borderStrong
            fg = palette.textPrimary
        } else {
            bg = palette.surfaceSubtle
            border = palette.hairlineBorder
            fg = palette.textSecondary
        }
        layer?.backgroundColor = bg.cgColor
        layer?.borderColor = border.cgColor
        iconView.tintColor = fg
        titleLabel.textColor = fg
    }
}

/// Horizontally scrollable container for home hero quick-action tiles supporting mouse wheel and drag scrolling.
final class HudHorizontalTileScrollView: NSScrollView {
    var onScrollChanged: ((CGFloat, CGFloat) -> Void)?
    private var dragStartX: CGFloat = 0
    private var dragStartOriginX: CGFloat = 0

    var maxScrollX: CGFloat {
        let docW = documentView?.bounds.width ?? 0
        let clipW = contentView.bounds.width
        return max(0, docW - clipW)
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    func beginTileDragScroll(windowPoint: NSPoint) {
        dragStartX = windowPoint.x
        dragStartOriginX = contentView.bounds.origin.x
    }

    func continueTileDragScroll(windowPoint: NSPoint) {
        let maxX = maxScrollX
        guard maxX > 0.5 else { return }
        let dx = windowPoint.x - dragStartX
        let nextX = min(max(0, dragStartOriginX - dx), maxX)
        contentView.setBoundsOrigin(NSPoint(x: nextX, y: 0))
        reflectScrolledClipView(contentView)
        onScrollChanged?(nextX, maxX)
    }

    func scrollToX(_ x: CGFloat) {
        let maxX = maxScrollX
        let nextX = min(max(0, x), maxX)
        contentView.setBoundsOrigin(NSPoint(x: nextX, y: 0))
        reflectScrolledClipView(contentView)
        onScrollChanged?(nextX, maxX)
    }

    override func scrollWheel(with event: NSEvent) {
        let maxX = maxScrollX
        guard maxX > 0.5 else {
            nextResponder?.scrollWheel(with: event)
            return
        }
        let deltaPx = CGFloat(hudResolveHorizontalTileScrollDelta(
            scrollingDeltaX: Double(event.scrollingDeltaX),
            scrollingDeltaY: Double(event.scrollingDeltaY),
            hasPreciseScrollingDeltas: event.hasPreciseScrollingDeltas
        ))
        guard deltaPx != 0 else { return }
        let curX = contentView.bounds.origin.x
        let nextX = min(max(0, curX + deltaPx), maxX)
        if abs(nextX - curX) > 0.2 {
            contentView.setBoundsOrigin(NSPoint(x: nextX, y: 0))
            reflectScrolledClipView(contentView)
            onScrollChanged?(nextX, maxX)
        }
    }
}

/// Wrapper pairing `HudHorizontalTileScrollView` with a subtle 2pt horizontal scroll indicator when overflowing.
final class HudHeroTileRowView: NSView {
    let scrollView = HudHorizontalTileScrollView()
    private let docHost = FlippedStackHostView()
    private let rowStack: NSStackView
    private let indicatorTrack = NSView()
    private let indicatorThumb = NSView()
    private let tileWidth: CGFloat
    private let spacing: CGFloat
    private let onTileSwap: ((String, String) -> Void)?
    private let onReorderFinished: ((Bool) -> Void)?
    private var tileOrder: [String]
    private var thumbLeadingCons: NSLayoutConstraint?
    private var thumbWidthCons: NSLayoutConstraint?
    private var lastScrollX: CGFloat = 0
    private var pendingTile: HudHeroTileButton?
    private var dragTile: HudHeroTileButton?
    private var dragAnchorWinX: CGFloat = 0
    private var dragLastWinX: CGFloat = 0
    private var dragStartOrder: [String] = []
    private var holdWorkItem: DispatchWorkItem?
    private var autoScrollTimer: Timer?

    init(
        tiles: [HudHeroTileButton],
        tileWidth: CGFloat,
        spacing: CGFloat = 6,
        tileHeight: CGFloat = 62,
        palette: HudPalette,
        initialScrollX: CGFloat = 0,
        onTileSwap: ((String, String) -> Void)? = nil,
        onReorderFinished: ((Bool) -> Void)? = nil,
        onScrollXChanged: ((CGFloat) -> Void)? = nil
    ) {
        self.tileWidth = tileWidth
        self.spacing = spacing
        self.onTileSwap = onTileSwap
        self.onReorderFinished = onReorderFinished
        self.tileOrder = tiles.map { $0.tileKey }
        self.lastScrollX = initialScrollX
        let row = NSStackView(views: tiles)
        self.rowStack = row
        super.init(frame: .zero)
        translatesAutoresizingMaskIntoConstraints = false

        scrollView.hasHorizontalScroller = false
        scrollView.hasVerticalScroller = false
        scrollView.drawsBackground = false
        scrollView.translatesAutoresizingMaskIntoConstraints = false

        docHost.translatesAutoresizingMaskIntoConstraints = false
        row.orientation = .horizontal
        row.alignment = .centerY
        row.spacing = spacing
        row.translatesAutoresizingMaskIntoConstraints = false
        for tile in tiles {
            tile.reorderHost = self
            tile.widthAnchor.constraint(equalToConstant: tileWidth).isActive = true
        }
        docHost.addSubview(row)
        scrollView.documentView = docHost

        indicatorTrack.wantsLayer = true
        indicatorTrack.layer?.cornerRadius = 1
        indicatorTrack.layer?.backgroundColor = palette.hairlineBorder.cgColor
        indicatorTrack.translatesAutoresizingMaskIntoConstraints = false
        indicatorTrack.isHidden = true

        indicatorThumb.wantsLayer = true
        indicatorThumb.layer?.cornerRadius = 1
        indicatorThumb.layer?.backgroundColor = palette.textMuted.cgColor
        indicatorThumb.translatesAutoresizingMaskIntoConstraints = false
        indicatorTrack.addSubview(indicatorThumb)

        addSubview(scrollView)
        addSubview(indicatorTrack)

        let thumbLead = indicatorThumb.leadingAnchor.constraint(equalTo: indicatorTrack.leadingAnchor)
        let thumbW = indicatorThumb.widthAnchor.constraint(equalToConstant: 16)
        thumbLeadingCons = thumbLead
        thumbWidthCons = thumbW

        let minDocW = docHost.widthAnchor.constraint(greaterThanOrEqualTo: scrollView.contentView.widthAnchor)
        minDocW.priority = .defaultHigh

        NSLayoutConstraint.activate([
            scrollView.topAnchor.constraint(equalTo: topAnchor),
            scrollView.leadingAnchor.constraint(equalTo: leadingAnchor),
            scrollView.trailingAnchor.constraint(equalTo: trailingAnchor),
            scrollView.heightAnchor.constraint(equalToConstant: tileHeight),

            indicatorTrack.topAnchor.constraint(equalTo: scrollView.bottomAnchor, constant: 4),
            indicatorTrack.centerXAnchor.constraint(equalTo: centerXAnchor),
            indicatorTrack.widthAnchor.constraint(equalToConstant: 44),
            indicatorTrack.heightAnchor.constraint(equalToConstant: 2),
            indicatorTrack.bottomAnchor.constraint(equalTo: bottomAnchor),

            indicatorThumb.topAnchor.constraint(equalTo: indicatorTrack.topAnchor),
            indicatorThumb.bottomAnchor.constraint(equalTo: indicatorTrack.bottomAnchor),
            thumbLead,
            thumbW,

            minDocW,
            docHost.heightAnchor.constraint(equalTo: scrollView.contentView.heightAnchor),
            row.topAnchor.constraint(equalTo: docHost.topAnchor),
            row.bottomAnchor.constraint(equalTo: docHost.bottomAnchor),
            row.leadingAnchor.constraint(equalTo: docHost.leadingAnchor),
            row.trailingAnchor.constraint(lessThanOrEqualTo: docHost.trailingAnchor),
        ])

        scrollView.onScrollChanged = { [weak self] curX, maxX in
            self?.lastScrollX = curX
            self?.updateIndicator(curX: curX, maxX: maxX)
            onScrollXChanged?(curX)
        }
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    deinit {
        holdWorkItem?.cancel()
        autoScrollTimer?.invalidate()
    }

    func beginPendingTileReorder(tile: HudHeroTileButton, windowPoint: NSPoint) {
        cancelPendingTileReorder()
        guard tilesCount() > 1, !tile.tileKey.isEmpty else { return }
        pendingTile = tile
        dragLastWinX = windowPoint.x
        let work = DispatchWorkItem { [weak self, weak tile] in
            guard let self, let tile, self.pendingTile === tile else { return }
            self.pendingTile = nil
            self.dragTile = tile
            self.dragAnchorWinX = self.dragLastWinX
            self.dragStartOrder = self.tileOrder
            tile.setDraggingReorder(true)
            self.startAutoScrollTimer()
        }
        holdWorkItem = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.30, execute: work)
    }

    func cancelPendingTileReorder() {
        holdWorkItem?.cancel()
        holdWorkItem = nil
        pendingTile = nil
    }

    func updateTileReorder(windowPoint: NSPoint) {
        guard let tile = dragTile else { return }
        dragLastWinX = windowPoint.x
        let dx = dragLastWinX - dragAnchorWinX
        if let curIdx = tileOrder.firstIndex(of: tile.tileKey) {
            let targetIdx = hudComputeHeroTileSwapTargetIndex(
                currentIndex: curIdx,
                tileWidth: Double(tileWidth),
                spacing: Double(spacing),
                dragOffsetX: Double(dx),
                itemCount: tileOrder.count
            )
            if targetIdx != curIdx {
                let targetKey = tileOrder[targetIdx]
                tileOrder = hudReorderHeroFullOrderByVisibleSwap(
                    fullOrder: tileOrder,
                    movingKey: tile.tileKey,
                    targetKey: targetKey
                )
                rowStack.removeArrangedSubview(tile)
                rowStack.insertArrangedSubview(tile, at: targetIdx)
                rowStack.layoutSubtreeIfNeeded()
                dragAnchorWinX += CGFloat(targetIdx - curIdx) * (tileWidth + spacing)
                onTileSwap?(tile.tileKey, targetKey)
            }
        }
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        tile.layer?.transform = CATransform3DMakeTranslation(dragLastWinX - dragAnchorWinX, 0, 0)
        CATransaction.commit()
    }

    func finishTileReorder() {
        cancelPendingTileReorder()
        autoScrollTimer?.invalidate()
        autoScrollTimer = nil
        guard let tile = dragTile else { return }
        dragTile = nil
        tile.setDraggingReorder(false)
        let changed = tileOrder != dragStartOrder
        dragStartOrder = []
        onReorderFinished?(changed)
    }

    private func tilesCount() -> Int {
        rowStack.arrangedSubviews.count
    }

    private func startAutoScrollTimer() {
        autoScrollTimer?.invalidate()
        autoScrollTimer = Timer.scheduledTimer(withTimeInterval: 0.016, repeats: true) { [weak self] _ in
            guard let self, self.dragTile != nil else { return }
            let maxX = self.scrollView.maxScrollX
            guard maxX > 0.5 else { return }
            let vpRectInWin = self.scrollView.convert(self.scrollView.bounds, to: nil)
            let delta = CGFloat(hudComputeHeroTileAutoScrollDelta(
                pointerX: Double(self.dragLastWinX),
                viewportLeft: Double(vpRectInWin.minX),
                viewportRight: Double(vpRectInWin.maxX)
            ))
            guard abs(delta) > 0.1 else { return }
            let curX = self.scrollView.contentView.bounds.origin.x
            let nextX = min(max(0, curX + delta), maxX)
            let consumed = nextX - curX
            guard abs(consumed) > 0.1 else { return }
            self.scrollView.scrollToX(nextX)
            self.dragAnchorWinX -= consumed
            self.updateTileReorder(windowPoint: NSPoint(x: self.dragLastWinX, y: 0))
        }
    }

    override func layout() {
        super.layout()
        let maxX = scrollView.maxScrollX
        if maxX > 0.5 {
            let clamped = min(max(0, lastScrollX), maxX)
            if abs(scrollView.contentView.bounds.origin.x - clamped) > 0.5 {
                scrollView.contentView.setBoundsOrigin(NSPoint(x: clamped, y: 0))
                scrollView.reflectScrolledClipView(scrollView.contentView)
            }
            updateIndicator(curX: scrollView.contentView.bounds.origin.x, maxX: maxX)
        } else {
            indicatorTrack.isHidden = true
        }
    }

    private func updateIndicator(curX: CGFloat, maxX: CGFloat) {
        guard maxX > 0.5 else {
            indicatorTrack.isHidden = true
            return
        }
        indicatorTrack.isHidden = false
        let vpW = max(1, scrollView.contentView.bounds.width)
        let totalW = vpW + maxX
        let trackW: CGFloat = 44
        let thumbW = max(14, trackW * (vpW / totalW))
        let frac = min(max(curX / maxX, 0), 1)
        thumbWidthCons?.constant = thumbW
        thumbLeadingCons?.constant = (trackW - thumbW) * frac
    }
}

/// Recessed monochrome segmented pill control matching Windows `addSegGroup`.
final class HudSegmentedBar: NSView {
    struct Option {
        let title: String
        let selected: Bool
        let enabled: Bool
        let onSelect: () -> Void

        init(title: String, selected: Bool, enabled: Bool = true, onSelect: @escaping () -> Void) {
            self.title = title
            self.selected = selected
            self.enabled = enabled
            self.onSelect = onSelect
        }
    }

    private var buttons: [HudSegItemButton] = []

    init(options: [Option], palette: HudPalette) {
        super.init(frame: .zero)
        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        layer?.backgroundColor = palette.appBackground.cgColor
        layer?.borderColor = palette.hairlineBorder.cgColor
        layer?.borderWidth = 1
        layer?.cornerRadius = 9

        let row = NSStackView()
        row.orientation = .horizontal
        row.distribution = .fillEqually
        row.spacing = 3
        row.translatesAutoresizingMaskIntoConstraints = false

        for opt in options {
            let seg = HudSegItemButton(
                title: opt.title,
                selected: opt.selected,
                enabled: opt.enabled,
                palette: palette,
                onPress: opt.onSelect
            )
            buttons.append(seg)
            row.addArrangedSubview(seg)
        }
        addSubview(row)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 34),
            row.topAnchor.constraint(equalTo: topAnchor, constant: 3),
            row.bottomAnchor.constraint(equalTo: bottomAnchor, constant: -3),
            row.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 3),
            row.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -3),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    func setSelectedIndex(_ index: Int) {
        for (i, btn) in buttons.enumerated() {
            btn.setSelected(i == index)
        }
    }
}

private final class HudSegItemButton: NSView {
    private let titleLabel: NSTextField
    private let palette: HudPalette
    private var selected: Bool
    private let isEnabled: Bool
    private let onPress: () -> Void
    private var hovered: Bool = false
    private var pressed: Bool = false
    private var hoverArea: NSTrackingArea?

    init(title: String, selected: Bool, enabled: Bool = true, palette: HudPalette, onPress: @escaping () -> Void) {
        self.palette = palette
        self.selected = selected
        self.isEnabled = enabled
        self.onPress = onPress
        self.titleLabel = HudUiFactory.makeLabel(title, size: 12, weight: selected ? .semibold : .medium, color: palette.textSecondary)
        super.init(frame: .zero)
        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        layer?.cornerRadius = 7
        titleLabel.alignment = .center
        addSubview(titleLabel)
        NSLayoutConstraint.activate([
            titleLabel.centerYAnchor.constraint(equalTo: centerYAnchor),
            titleLabel.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 4),
            titleLabel.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -4),
        ])
        applyColors()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    func setSelected(_ newSelected: Bool) {
        selected = newSelected
        titleLabel.font = HudUiFactory.uiFont(size: 12, weight: newSelected ? .semibold : .medium)
        applyColors()
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let hoverArea { removeTrackingArea(hoverArea) }
        guard isEnabled else { return }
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
        guard isEnabled else { return }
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
        guard isEnabled else { return }
        pressed = true
    }

    override func mouseUp(with event: NSEvent) {
        defer { pressed = false }
        guard pressed, isEnabled else { return }
        let pt = convert(event.locationInWindow, from: nil)
        if bounds.contains(pt) {
            onPress()
        }
    }

    private func applyColors() {
        if selected {
            layer?.backgroundColor = palette.accentPrimary.cgColor
            titleLabel.textColor = palette.accentOnPrimary
        } else if !isEnabled {
            layer?.backgroundColor = NSColor.clear.cgColor
            titleLabel.textColor = palette.textMuted
        } else if hovered {
            layer?.backgroundColor = palette.segHoverBg.cgColor
            titleLabel.textColor = palette.textPrimary
        } else {
            layer?.backgroundColor = NSColor.clear.cgColor
            titleLabel.textColor = palette.textSecondary
        }
    }
}

/// Interactive navigation / expandable row matching Windows `Style::NAV_ROW` and Android `PanelNavRow`.
final class HudNavRowView: NSView {
    private let iconView: HudSvgIconView?
    private let titleLabel: NSTextField
    private let valueLabel: NSTextField?
    private let chevronView: HudSvgIconView
    private let palette: HudPalette
    private let onPress: () -> Void
    private var hovered: Bool = false
    private var pressed: Bool = false
    private var hoverArea: NSTrackingArea?

    init(
        title: String,
        value: String? = nil,
        icon: HudIconId? = nil,
        expandedChevron: Bool? = nil,
        palette: HudPalette,
        height: CGFloat = 44,
        onPress: @escaping () -> Void
    ) {
        self.palette = palette
        self.onPress = onPress
        self.iconView = icon.map { HudSvgIconView(icon: $0, tint: palette.textSecondary) }
        self.titleLabel = HudUiFactory.makeLabel(title, size: 13, weight: .regular, color: palette.textPrimary)
        self.valueLabel = value.map {
            let lbl = HudUiFactory.makeLabel($0, size: 11.5, weight: .regular, color: palette.textSecondary)
            lbl.alignment = .right
            lbl.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
            return lbl
        }
        self.chevronView = HudSvgIconView(
            icon: (expandedChevron == true) ? .chevronDown : .chevronRight,
            tint: palette.textMuted
        )
        super.init(frame: .zero)

        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        layer?.cornerRadius = 8

        let leftStack = NSStackView()
        leftStack.orientation = .horizontal
        leftStack.alignment = .centerY
        leftStack.spacing = 8
        leftStack.translatesAutoresizingMaskIntoConstraints = false

        if let iconView {
            iconView.widthAnchor.constraint(equalToConstant: 15).isActive = true
            iconView.heightAnchor.constraint(equalToConstant: 15).isActive = true
            leftStack.addArrangedSubview(iconView)
        }
        titleLabel.setContentHuggingPriority(.required, for: .horizontal)
        leftStack.addArrangedSubview(titleLabel)

        addSubview(leftStack)
        addSubview(chevronView)

        var constraints: [NSLayoutConstraint] = [
            heightAnchor.constraint(equalToConstant: height),
            leftStack.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 4),
            leftStack.centerYAnchor.constraint(equalTo: centerYAnchor),
            chevronView.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -4),
            chevronView.centerYAnchor.constraint(equalTo: centerYAnchor),
            chevronView.widthAnchor.constraint(equalToConstant: 10),
            chevronView.heightAnchor.constraint(equalToConstant: 10),
        ]
        if let valueLabel {
            addSubview(valueLabel)
            constraints.append(contentsOf: [
                valueLabel.leadingAnchor.constraint(greaterThanOrEqualTo: leftStack.trailingAnchor, constant: 8),
                valueLabel.trailingAnchor.constraint(equalTo: chevronView.leadingAnchor, constant: -6),
                valueLabel.centerYAnchor.constraint(equalTo: centerYAnchor),
            ])
        } else {
            constraints.append(leftStack.trailingAnchor.constraint(lessThanOrEqualTo: chevronView.leadingAnchor, constant: -6))
        }
        NSLayoutConstraint.activate(constraints)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    func setValueText(_ text: String) {
        valueLabel?.stringValue = text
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
        layer?.backgroundColor = palette.rowHoverBg.cgColor
        iconView?.tintColor = palette.textPrimary
        valueLabel?.textColor = palette.textPrimary
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        hovered = false
        layer?.backgroundColor = NSColor.clear.cgColor
        iconView?.tintColor = palette.textSecondary
        valueLabel?.textColor = palette.textSecondary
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
}

/// Custom monochrome track/thumb slider matching Windows `Style::SLIDER`.
final class HudMonochromeSlider: NSView {
    private var currentValue: Double
    private let minValue: Double
    private let maxValue: Double
    private let isEnabled: Bool
    private let palette: HudPalette
    private let onChange: (Double, Bool) -> Void
    private var dragging: Bool = false

    override var intrinsicContentSize: NSSize { NSSize(width: NSView.noIntrinsicMetric, height: 24) }

    init(
        value: Double,
        minValue: Double,
        maxValue: Double,
        isEnabled: Bool = true,
        palette: HudPalette,
        onChange: @escaping (Double, Bool) -> Void
    ) {
        self.minValue = minValue
        self.maxValue = maxValue
        self.currentValue = min(max(value, minValue), maxValue)
        self.isEnabled = isEnabled
        self.palette = palette
        self.onChange = onChange
        super.init(frame: .zero)
        translatesAutoresizingMaskIntoConstraints = false
        heightAnchor.constraint(equalToConstant: 24).isActive = true
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        let thumbD: CGFloat = 14
        let thumbR = thumbD * 0.5
        let trackH: CGFloat = 4
        let midY = bounds.midY
        let trackL = thumbR
        let trackR = max(trackL + 1, bounds.width - thumbR)
        let span = trackR - trackL
        let denom = max(0.001, maxValue - minValue)
        let frac = CGFloat(min(max((currentValue - minValue) / denom, 0.0), 1.0))
        let thumbX = trackL + span * frac

        let bgRect = NSRect(x: trackL, y: midY - trackH * 0.5, width: span, height: trackH)
        let bgPath = NSBezierPath(roundedRect: bgRect, xRadius: trackH * 0.5, yRadius: trackH * 0.5)
        palette.appBackground.setFill()
        bgPath.fill()
        palette.hairlineBorder.setStroke()
        bgPath.lineWidth = 1
        bgPath.stroke()

        let activeColor = isEnabled ? palette.accentPrimary : palette.textMuted.withAlphaComponent(0.45)
        if thumbX > trackL + 1 {
            let fgRect = NSRect(x: trackL, y: midY - trackH * 0.5, width: thumbX - trackL, height: trackH)
            let fgPath = NSBezierPath(roundedRect: fgRect, xRadius: trackH * 0.5, yRadius: trackH * 0.5)
            activeColor.setFill()
            fgPath.fill()
        }

        let thumbRect = NSRect(x: thumbX - thumbR, y: midY - thumbR, width: thumbD, height: thumbD)
        let thumbPath = NSBezierPath(ovalIn: thumbRect)
        let thumbColor = isEnabled
            ? (dragging ? palette.accentPrimaryHover : palette.accentPrimary)
            : palette.textMuted.withAlphaComponent(0.55)
        thumbColor.setFill()
        thumbPath.fill()
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func mouseDown(with event: NSEvent) {
        guard isEnabled else { return }
        dragging = true
        updateValue(for: event, ended: false)
    }

    override func mouseDragged(with event: NSEvent) {
        guard isEnabled, dragging else { return }
        updateValue(for: event, ended: false)
    }

    override func mouseUp(with event: NSEvent) {
        guard isEnabled, dragging else { return }
        dragging = false
        updateValue(for: event, ended: true)
    }

    private func updateValue(for event: NSEvent, ended: Bool) {
        let pt = convert(event.locationInWindow, from: nil)
        let thumbR: CGFloat = 7
        let trackL = thumbR
        let trackR = max(trackL + 1, bounds.width - thumbR)
        let frac = Double(min(max((pt.x - trackL) / (trackR - trackL), 0.0), 1.0))
        currentValue = minValue + (maxValue - minValue) * frac
        needsDisplay = true
        onChange(currentValue, ended)
    }
}

/// Monochrome rounded Zinc text input container wrapping a borderless AppKit `NSTextField`.
final class HudMonochromeTextField: NSView, NSTextFieldDelegate {
    let textField = NSTextField(string: "")
    private let palette: HudPalette
    private var focused: Bool = false
    private var hovered: Bool = false
    private var hoverArea: NSTrackingArea?
    private let inputFont: NSFont

    var onTextChanged: ((String) -> Void)?
    var onSubmit: (() -> Void)?
    var onCancel: (() -> Void)?

    var stringValue: String {
        get { textField.stringValue }
        set { textField.stringValue = newValue }
    }

    init(
        text: String = "",
        placeholder: String = "",
        palette: HudPalette,
        monospaced: Bool = false,
        height: CGFloat = 34
    ) {
        self.palette = palette
        self.inputFont = HudUiFactory.uiFont(size: 12.5, weight: .regular, monospaced: monospaced)
        super.init(frame: .zero)

        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        layer?.cornerRadius = 8
        layer?.borderWidth = 1
        layer?.backgroundColor = palette.appBackground.cgColor
        appearance = NSAppearance(named: palette.isLight ? .aqua : .darkAqua)

        textField.stringValue = text
        textField.isBordered = false
        textField.isBezeled = false
        textField.drawsBackground = false
        textField.focusRingType = .none
        textField.font = inputFont
        textField.textColor = palette.textPrimary
        textField.cell?.usesSingleLineMode = true
        textField.cell?.isScrollable = true
        textField.appearance = appearance
        textField.delegate = self
        textField.translatesAutoresizingMaskIntoConstraints = false
        setPlaceholder(placeholder)

        addSubview(textField)
        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: height),
            textField.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 10),
            textField.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -10),
            textField.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
        syncBorder()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    func setPlaceholder(_ text: String) {
        textField.placeholderAttributedString = NSAttributedString(
            string: text,
            attributes: [
                .foregroundColor: palette.textMuted,
                .font: inputFont,
            ]
        )
    }

    func focusInput() {
        window?.makeFirstResponder(textField)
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
        syncBorder()
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        hovered = false
        syncBorder()
    }

    override func mouseDown(with event: NSEvent) {
        _ = event
        focusInput()
    }

    func controlTextDidBeginEditing(_ obj: Notification) {
        _ = obj
        focused = true
        syncBorder()
    }

    func controlTextDidEndEditing(_ obj: Notification) {
        _ = obj
        focused = false
        syncBorder()
    }

    func controlTextDidChange(_ obj: Notification) {
        _ = obj
        onTextChanged?(textField.stringValue)
    }

    func control(_ control: NSControl, textView: NSTextView, doCommandBy commandSelector: Selector) -> Bool {
        _ = control
        _ = textView
        if commandSelector == #selector(NSResponder.insertNewline(_:)) {
            onSubmit?()
            return true
        }
        if commandSelector == #selector(NSResponder.cancelOperation(_:)) {
            onCancel?()
            return true
        }
        return false
    }

    private func syncBorder() {
        if focused {
            layer?.borderColor = palette.accentPrimary.cgColor
        } else if hovered {
            layer?.borderColor = palette.borderStrong.cgColor
        } else {
            layer?.borderColor = palette.hairlineBorder.cgColor
        }
    }
}

/// Scroll view clip content flipped top-to-bottom so vertically stacked HUD sections anchor at top naturally.
final class FlippedStackHostView: NSView {
    override var isFlipped: Bool { true }
}
