import AppKit
import CLdqTermCore
import CoreText
import Foundation

protocol TermCanvasDelegate: AnyObject {
    func canvasDidSendBytes(_ data: Data)
    func canvasDidRequestGridResize(cols: Int, rows: Int)
    func canvasDidRequestCopy(_ text: String, singleLine: Bool)
    func canvasDidRequestPaste()
    func canvasDidDropFilePaths(_ paths: [String])
    func canvasDidRequestNewTab()
    func canvasDidRequestCloseActiveTab()
    func canvasDidChangeFontSize(delta: Int)
    func canvasDidResetFontSize()
    func canvasDidOpenURLString(_ urlString: String)
    func canvasDidClickCanvas()
    func canvasDidScrollWheel()
}

/// Native macOS CoreText + CoreGraphics terminal canvas with full `NSTextInputClient` IME,
/// Windows-Terminal-aligned cell height, unclipped italic glyphs, high-contrast selection,
/// borderless overlay scrollbar, and Windows-aligned key translation (`Ctrl+Backspace` -> `\x08`).
final class TermCanvasView: NSView, NSTextInputClient {
    static let padLeft: CGFloat = 8.0
    static let padTop: CGFloat = 8.0
    static let padRight: CGFloat = 8.0
    static let padBottom: CGFloat = 8.0

    weak var delegate: TermCanvasDelegate?

    private var buffer: TermBuffer?
    private var scheme: TermColorScheme = TermColorScheme.resolve(schemeId: "auto", themeOverride: "follow", appTheme: "dark")
    private var prefs = TermPrefs()
    private var cursorBlinkOn = true
    private var windowFocused = true

    private var latinFont: CTFont
    private var latinBoldFont: CTFont
    private var latinItalicFont: CTFont
    private var latinBoldItalicFont: CTFont
    private var cjkFont: CTFont?
    private var cjkBoldFont: CTFont?
    private var cjkItalicFont: CTFont?
    private var cjkBoldItalicFont: CTFont?

    private(set) var resolvedLatinFamily: String = "Menlo"
    private(set) var cellWidth: CGFloat = 8.4
    private(set) var cellHeight: CGFloat = 17.0
    private(set) var naturalCellWidthFactor: CGFloat = 0.60
    private var baselineOffset: CGFloat = 13.0 // distance from top of cell (flipped) to text baseline

    private var rowScratch: [LdqTermCell] = Array(repeating: LdqTermCell(), count: 160)
    private var trackingArea: NSTrackingArea?

    // Selection & scrollbar drag state
    private enum SelectMode { case char, word, line }
    private var selecting = false
    private var selectMode: SelectMode = .char
    private var selOriginStart = LdqTermPos(line: 0, col: 0)
    private var selOriginEnd = LdqTermPos(line: 0, col: 0)
    private var scrollbarDragging = false
    private var scrollbarGrabOffsetY: CGFloat = 0.0
    private var scrollbarAlpha: CGFloat = 0.0
    private var scrollbarFadeWork: DispatchWorkItem?
    private var scrollbarTrackRect: NSRect = .zero
    private var scrollbarThumbRect: NSRect = .zero
    private var lastMouseRow: Int = -1
    private var lastMouseCol: Int = -1
    private var rightMouseForwarded = false
    private var lastUrlHover = false
    private var hoverUrlRow: Int = -1
    private var hoverUrlStartCol: Int = 0
    private var hoverUrlEndCol: Int = 0

    // IME preedit state
    private var markedTextStorage = NSMutableAttributedString()
    private var markedSelectedRange = NSRange(location: 0, length: 0)
    private var didInsertTextDuringKeyDown = false

    override var isFlipped: Bool { true }
    override var acceptsFirstResponder: Bool { true }
    override var isOpaque: Bool { true }

    override init(frame frameRect: NSRect) {
        let def = TermCanvasView.makeLatinFont(family: "", size: 14.0, traits: [])
        self.latinFont = def
        self.latinBoldFont = def
        self.latinItalicFont = def
        self.latinBoldItalicFont = def
        super.init(frame: frameRect)
        rebuildFonts()
        registerForDraggedTypes([.fileURL])
    }

    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
        let pb = sender.draggingPasteboard
        if let urls = pb.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL],
           !urls.isEmpty {
            return .copy
        }
        return []
    }

    override func prepareForDragOperation(_ sender: NSDraggingInfo) -> Bool {
        return true
    }

    override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
        let pb = sender.draggingPasteboard
        guard let urls = pb.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL],
              !urls.isEmpty else {
            return false
        }
        let paths = urls.prefix(16).map { $0.path }.filter { !$0.isEmpty }
        guard !paths.isEmpty else { return false }
        window?.makeKeyAndOrderFront(nil)
        window?.makeFirstResponder(self)
        delegate?.canvasDidDropFilePaths(paths)
        return true
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    func configure(buffer: TermBuffer?, scheme: TermColorScheme, prefs: TermPrefs,
                   cursorBlinkOn: Bool, windowFocused: Bool) {
        let bufferChanged = (buffer !== self.buffer)
        let fontChanged = (abs(prefs.fontSizePt - self.prefs.fontSizePt) > 0.001)
            || (abs(prefs.lineHeight - self.prefs.lineHeight) > 0.001)
            || (abs(prefs.cellWidth - self.prefs.cellWidth) > 0.001)
            || (prefs.termFontLatin != self.prefs.termFontLatin)
            || (prefs.termFontCjk != self.prefs.termFontCjk)
        if bufferChanged {
            discardComposition()
        }
        self.buffer = buffer
        self.scheme = scheme
        self.prefs = prefs
        self.cursorBlinkOn = cursorBlinkOn
        self.windowFocused = windowFocused
        if fontChanged {
            rebuildFonts()
            notifyGridSizeIfNeeded()
        }
        needsDisplay = true
    }

    func discardComposition() {
        if markedTextStorage.length > 0 {
            markedTextStorage = NSMutableAttributedString()
            markedSelectedRange = NSRange(location: 0, length: 0)
            inputContext?.discardMarkedText()
        }
    }

    func setCursorBlink(_ on: Bool) {
        if cursorBlinkOn != on {
            cursorBlinkOn = on
            needsDisplay = true
        }
    }

    func setWindowFocused(_ focused: Bool) {
        if windowFocused != focused {
            windowFocused = focused
            if !focused {
                updateHoverUrl(row: -1, startCol: 0, endCol: 0)
            }
            buffer?.setFocus(focused)
            needsDisplay = true
        }
    }

    func desiredGridSize() -> (cols: Int, rows: Int) {
        let w = max(100.0, bounds.width - Self.padLeft - Self.padRight)
        let h = max(40.0, bounds.height - Self.padTop - Self.padBottom)
        let cols = max(20, min(500, Int(floor(w / max(1.0, cellWidth)))))
        let rows = max(5, min(200, Int(floor(h / max(1.0, cellHeight)))))
        return (cols, rows)
    }

    override func setFrameSize(_ newSize: NSSize) {
        super.setFrameSize(newSize)
        notifyGridSizeIfNeeded()
        needsDisplay = true
    }

    private func notifyGridSizeIfNeeded() {
        guard bounds.width > 40 && bounds.height > 40 else { return }
        let (c, r) = desiredGridSize()
        delegate?.canvasDidRequestGridResize(cols: c, rows: r)
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let trackingArea { removeTrackingArea(trackingArea) }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseMoved, .mouseEnteredAndExited, .activeAlways, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        trackingArea = area
    }

    // MARK: - Font Management

    private static var bundledFontsRegistered = false

    static func registerBundledFontsIfNeeded() {
        guard !bundledFontsRegistered else { return }
        bundledFontsRegistered = true

        let fm = FileManager.default
        var candidateDirs: [URL] = []
        if let resURL = Bundle.main.resourceURL {
            candidateDirs.append(resURL.appendingPathComponent("fonts", isDirectory: true))
        }
        if let execURL = Bundle.main.executableURL {
            let execDir = execURL.deletingLastPathComponent()
            // Packaged nested bundle layout: LDQ远程.app/Contents/Helpers/LDQ远程终端.app/Contents/MacOS/ldq-term-viewer -> Contents/Resources/fonts
            candidateDirs.append(
                execDir.deletingLastPathComponent()
                    .deletingLastPathComponent()
                    .deletingLastPathComponent()
                    .deletingLastPathComponent()
                    .appendingPathComponent("Resources/fonts", isDirectory: true)
            )
            // Legacy flat layout: LDQ远程.app/Contents/Helpers/ldq-term-viewer -> Contents/Resources/fonts
            candidateDirs.append(
                execDir.deletingLastPathComponent()
                    .appendingPathComponent("Resources/fonts", isDirectory: true)
            )
            // SwiftPM build layout: <bin>/LdqRemoteStreamerMacOS_ldq-term-viewer.bundle/fonts
            candidateDirs.append(
                execDir.appendingPathComponent("LdqRemoteStreamerMacOS_ldq-term-viewer.bundle/fonts", isDirectory: true)
            )
        }

        let fontNames = [
            "JetBrainsMono-Regular.ttf",
            "JetBrainsMono-Bold.ttf",
            "JetBrainsMono-Italic.ttf",
            "JetBrainsMono-BoldItalic.ttf",
        ]
        for dir in candidateDirs {
            let urls = fontNames.map { dir.appendingPathComponent($0) }.filter { fm.fileExists(atPath: $0.path) }
            guard urls.count == fontNames.count else { continue }
            for url in urls {
                var cfErr: Unmanaged<CFError>?
                CTFontManagerRegisterFontsForURL(url as CFURL, .process, &cfErr)
            }
            break
        }
    }

    private static func makeLatinFont(family: String, size: CGFloat, traits: NSFontTraitMask) -> CTFont {
        registerBundledFontsIfNeeded()
        let candidates: [String] = family.isEmpty
            ? ["JetBrains Mono", "SF Mono", "Menlo", "Monaco", "Courier New"]
            : [family, "JetBrains Mono", "SF Mono", "Menlo", "Monaco"]
        var base: NSFont?
        for name in candidates {
            if let f = NSFont(name: name, size: size) {
                base = f
                break
            }
            let desc = NSFontDescriptor(fontAttributes: [.family: name])
            if let f = NSFont(descriptor: desc, size: size) {
                base = f
                break
            }
        }
        let chosen = base ?? NSFont.monospacedSystemFont(ofSize: size, weight: .regular)
        let converted = traits.isEmpty ? chosen : NSFontManager.shared.convert(chosen, toHaveTrait: traits)
        return converted as CTFont
    }

    private static func makeOptionalFont(family: String, size: CGFloat, traits: NSFontTraitMask) -> CTFont? {
        guard !family.isEmpty else { return nil }
        var base = NSFont(name: family, size: size)
        if base == nil {
            let desc = NSFontDescriptor(fontAttributes: [.family: family])
            base = NSFont(descriptor: desc, size: size)
        }
        guard let f = base else { return nil }
        let converted = traits.isEmpty ? f : NSFontManager.shared.convert(f, toHaveTrait: traits)
        return converted as CTFont
    }

    override func viewDidChangeBackingProperties() {
        super.viewDidChangeBackingProperties()
        rebuildFonts()
        notifyGridSizeIfNeeded()
        needsDisplay = true
    }

    private func rebuildFonts() {
        let scale = max(1.0, window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0)
        func snapPx(_ v: CGFloat) -> CGFloat { (v * scale).rounded() / scale }
        let sz = CGFloat(clampSnapFontSizePt(prefs.fontSizePt))
        latinFont = Self.makeLatinFont(family: prefs.termFontLatin, size: sz, traits: [])
        latinBoldFont = Self.makeLatinFont(family: prefs.termFontLatin, size: sz, traits: [.boldFontMask])
        latinItalicFont = Self.makeLatinFont(family: prefs.termFontLatin, size: sz, traits: [.italicFontMask])
        latinBoldItalicFont = Self.makeLatinFont(family: prefs.termFontLatin, size: sz, traits: [.boldFontMask, .italicFontMask])
        resolvedLatinFamily = (CTFontCopyFamilyName(latinFont) as String?) ?? "Menlo"

        cjkFont = Self.makeOptionalFont(family: prefs.termFontCjk, size: sz, traits: [])
        cjkBoldFont = Self.makeOptionalFont(family: prefs.termFontCjk, size: sz, traits: [.boldFontMask])
        cjkItalicFont = Self.makeOptionalFont(family: prefs.termFontCjk, size: sz, traits: [.italicFontMask])
        cjkBoldItalicFont = Self.makeOptionalFont(family: prefs.termFontCjk, size: sz, traits: [.boldFontMask, .italicFontMask])

        var glyph: CGGlyph = 0
        var uniChar: UniChar = 0x004D // 'M'
        var adv = CGSize(width: sz * 0.6, height: 0)
        if CTFontGetGlyphsForCharacters(latinFont, &uniChar, &glyph, 1) {
            CTFontGetAdvancesForGlyphs(latinFont, .horizontal, &glyph, &adv, 1)
        }
        if sz > 1.0 {
            naturalCellWidthFactor = min(0.90, max(0.46, adv.width / sz))
        }
        let rawCw = prefs.cellWidth > 0.0 ? (sz * CGFloat(prefs.cellWidth)) : adv.width
        cellWidth = max(4.0, snapPx(rawCw))
        // Match Windows Terminal (AtlasEngine): unset (0) uses font advanceHeight (ascent+descent+leading);
        // explicit multiplier multiplies font size, then snaps to physical pixels.
        let ascent = CTFontGetAscent(latinFont)
        let descent = CTFontGetDescent(latinFont)
        let leading = max(0.0, CTFontGetLeading(latinFont))
        let advanceHeight = ascent + descent + leading
        let rawCh = prefs.lineHeight > 0.0 ? (sz * CGFloat(prefs.lineHeight)) : advanceHeight
        cellHeight = max(sz * 0.9, snapPx(rawCh))
        baselineOffset = snapPx(ascent + (leading + cellHeight - advanceHeight) * 0.5)
    }

    private func pickFont(isCjk: Bool, bold: Bool, italic: Bool) -> CTFont {
        if isCjk, let base = cjkFont {
            if bold && italic { return cjkBoldItalicFont ?? base }
            if bold { return cjkBoldFont ?? base }
            if italic { return cjkItalicFont ?? base }
            return base
        }
        if bold && italic { return latinBoldItalicFont }
        if bold { return latinBoldFont }
        if italic { return latinItalicFont }
        return latinFont
    }

    private static func isWideOrCjk(_ cp: UInt32) -> Bool {
        if cp < 0x1100 { return false }
        return (cp >= 0x2E80 && cp <= 0x9FFF)
            || (cp >= 0xAC00 && cp <= 0xD7AF)
            || (cp >= 0xF900 && cp <= 0xFAFF)
            || (cp >= 0xFE10 && cp <= 0xFE6F)
            || (cp >= 0xFF00 && cp <= 0xFFEF)
            || (cp >= 0x20000 && cp <= 0x2FA1F)
    }

    // MARK: - Coordinate Helpers

    private func pointToCell(_ pt: NSPoint) -> (row: Int, col: Int, fracCol: Float) {
        let cols = max(1, buffer?.state().cols ?? 80)
        let rows = max(1, buffer?.state().rows ?? 24)
        let rx = (pt.x - Self.padLeft) / max(1.0, cellWidth)
        let ry = (pt.y - Self.padTop) / max(1.0, cellHeight)
        let row = max(0, min(rows - 1, Int(floor(ry))))
        let col = max(0, min(cols - 1, Int(floor(rx))))
        let frac = Float(max(0.0, min(Double(cols), Double(rx))))
        return (row, col, frac)
    }

    private func cellOrigin(row: Int, col: Int) -> CGPoint {
        CGPoint(x: Self.padLeft + CGFloat(col) * cellWidth,
                y: Self.padTop + CGFloat(row) * cellHeight)
    }

    // MARK: - Scrollbar

    func flashScrollbar() {
        scrollbarFadeWork?.cancel()
        scrollbarAlpha = 1.0
        needsDisplay = true
        let work = DispatchWorkItem { [weak self] in
            guard let self, !self.scrollbarDragging else { return }
            self.scrollbarAlpha = 0.0
            self.needsDisplay = true
        }
        scrollbarFadeWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.35, execute: work)
    }

    private func updateScrollbarRects(_ st: TermBufferState) -> Bool {
        if st.altScreen || st.scrollbackSize <= 0 {
            scrollbarTrackRect = .zero
            scrollbarThumbRect = .zero
            return false
        }
        let trackW: CGFloat = 10.0
        let trackH = max(20.0, bounds.height - 8.0)
        scrollbarTrackRect = NSRect(x: bounds.width - trackW - 2.0, y: 4.0, width: trackW, height: trackH)
        let total = CGFloat(max(1, st.scrollbackSize + st.rows))
        let visible = CGFloat(max(1, st.rows))
        let thumbH = min(trackH, max(28.0, trackH * (visible / total)))
        let maxTravel = max(1.0, trackH - thumbH)
        let frac = CGFloat(st.scrollbackSize - st.scrollOffset) / CGFloat(max(1, st.scrollbackSize))
        let thumbY = scrollbarTrackRect.minY + maxTravel * min(1.0, max(0.0, frac))
        scrollbarThumbRect = NSRect(x: scrollbarTrackRect.minX, y: thumbY, width: trackW, height: thumbH)
        return true
    }

    // MARK: - Rendering

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }

        nsColor(rgb: scheme.bg).setFill()
        bounds.fill()

        guard let buffer else { return }
        let st = buffer.state()
        let cols = st.cols
        let rows = st.rows
        guard cols > 0 && rows > 0 else { return }

        if rowScratch.count < cols {
            rowScratch = Array(repeating: LdqTermCell(), count: cols)
        }

        // High-contrast monochrome selection matching Windows & Android terminals
        let selBgRgb: UInt32 = scheme.isLight ? 0x18181B : 0xE4E4E7
        let selFgRgb: UInt32 = scheme.isLight ? 0xFFFFFF : 0x0C0C0C

        // Pass 1: Backgrounds (merged contiguous runs per row)
        for viewRow in 0..<rows {
            let got = buffer.readViewportRow(viewRow, into: &rowScratch, cols: cols)
            if got <= 0 { continue }
            let rowY = Self.padTop + CGFloat(viewRow) * cellHeight
            var runStart = 0
            var runRgb: UInt32 = scheme.bg
            var runActive = false

            for col in 0..<got {
                let cell = rowScratch[col]
                let isSelected = (cell.flags & 0x20) != 0
                // TerminalBuffer::getViewportCell already applies reverse video swaps and selection colors.
                let bgRgb = isSelected ? selBgRgb : cell.bg
                if bgRgb != scheme.bg {
                    if runActive && bgRgb == runRgb {
                        continue
                    }
                    if runActive {
                        let rx = Self.padLeft + CGFloat(runStart) * cellWidth
                        let rw = CGFloat(col - runStart) * cellWidth
                        ctx.setFillColor(nsColor(rgb: runRgb).cgColor)
                        ctx.fill(CGRect(x: rx, y: rowY, width: rw + 0.35, height: cellHeight + 0.35))
                    }
                    runStart = col
                    runRgb = bgRgb
                    runActive = true
                } else if runActive {
                    let rx = Self.padLeft + CGFloat(runStart) * cellWidth
                    let rw = CGFloat(col - runStart) * cellWidth
                    ctx.setFillColor(nsColor(rgb: runRgb).cgColor)
                    ctx.fill(CGRect(x: rx, y: rowY, width: rw + 0.35, height: cellHeight + 0.35))
                    runActive = false
                }
            }
            if runActive {
                let rx = Self.padLeft + CGFloat(runStart) * cellWidth
                let rw = CGFloat(got - runStart) * cellWidth
                ctx.setFillColor(nsColor(rgb: runRgb).cgColor)
                ctx.fill(CGRect(x: rx, y: rowY, width: rw + 0.35, height: cellHeight + 0.35))
            }
        }

        // Pass 2: Glyphs, Box Drawing, Underline & Strikethrough (NO per-cell clip so italics stay unclipped!)
        ctx.saveGState()
        ctx.textMatrix = .identity
        ctx.clip(to: bounds)

        for viewRow in 0..<rows {
            let got = buffer.readViewportRow(viewRow, into: &rowScratch, cols: cols)
            if got <= 0 { continue }
            let rowY = Self.padTop + CGFloat(viewRow) * cellHeight
            let baselineY = rowY + baselineOffset

            var col = 0
            while col < got {
                let cell = rowScratch[col]
                let firstCp = TermBuffer.firstCodepoint(of: cell)
                if cell.width == 0 || firstCp == LDQ_TERM_WIDE_TAIL_SENTINEL {
                    col += 1
                    continue
                }
                let span = max(1, Int(cell.width))
                let isSelected = (cell.flags & 0x20) != 0
                let isConceal = (cell.flags & 0x10) != 0
                let isBold = (cell.flags & 0x01) != 0
                let isItalic = (cell.flags & 0x02) != 0
                let isStrike = (cell.flags & 0x04) != 0
                // TerminalBuffer::getViewportCell already applies reverse video swaps and selection colors.
                let fgRgb = isSelected ? selFgRgb : cell.fg
                let fgColor = nsColor(rgb: fgRgb)
                let x = Self.padLeft + CGFloat(col) * cellWidth
                let w = CGFloat(span) * cellWidth

                if !isConceal && cell.char_count > 0 && firstCp != 0 && firstCp != 0x20 {
                    let drewCustom = (cell.char_count == 1 &&
                        drawBrailleGlyphIfApplicable(ctx: ctx, cp: firstCp, x: x, y: rowY, w: w, h: cellHeight, color: fgColor.cgColor)) ||
                        drawBoxDrawingIfApplicable(ctx: ctx, cp: firstCp, x: x, y: rowY, w: w, h: cellHeight, color: fgColor.cgColor)
                    if !drewCustom {
                        let text = TermBuffer.string(from: cell)
                        if !text.isEmpty {
                            let isCjk = Self.isWideOrCjk(firstCp)
                            let font = pickFont(isCjk: isCjk, bold: isBold, italic: isItalic)
                            let attr = NSAttributedString(
                                string: text,
                                attributes: [
                                    NSAttributedString.Key(kCTFontAttributeName as String): font,
                                    NSAttributedString.Key(kCTForegroundColorAttributeName as String): fgColor.cgColor,
                                    NSAttributedString.Key(kCTLigatureAttributeName as String): 0,
                                ]
                            )
                            let line = CTLineCreateWithAttributedString(attr)
                            // Center wide (CJK) glyphs inside their 2-cell slot to match Windows Terminal / Windows viewer.
                            var drawX = x
                            if span >= 2 {
                                let glyphW = CGFloat(CTLineGetTypographicBounds(line, nil, nil, nil))
                                if glyphW > 0.0 && glyphW < w {
                                    drawX = x + (w - glyphW) * 0.5
                                }
                            }
                            // Draw with local Y flip because TermCanvasView uses isFlipped = true.
                            ctx.saveGState()
                            ctx.translateBy(x: drawX, y: baselineY)
                            ctx.scaleBy(x: 1.0, y: -1.0)
                            ctx.textPosition = .zero
                            CTLineDraw(line, ctx)
                            ctx.restoreGState()
                        }
                    }
                }

                if cell.underline > 0 || (viewRow == hoverUrlRow && col >= hoverUrlStartCol && col < hoverUrlEndCol) {
                    ctx.setFillColor(fgColor.cgColor)
                    ctx.fill(CGRect(x: x, y: baselineY + 2.0, width: w, height: cell.underline >= 2 ? 2.0 : 1.0))
                }
                if isStrike {
                    ctx.setFillColor(fgColor.cgColor)
                    ctx.fill(CGRect(x: x, y: rowY + cellHeight * 0.5, width: w, height: 1.0))
                }

                col += span
            }
        }

        // Pass 2.5: Inline ghost command suggestion overlay (pure visual layer, never mutates TerminalBuffer)
        if prefs.inlineSuggestEnabled && markedTextStorage.length == 0
            && st.scrollOffset == 0 && !st.altScreen && st.mouseMode == 0 && st.cursorVisible,
           let ghost = buffer.ghostSuggestion(),
           ghost.row >= 0 && ghost.row < rows && ghost.col >= 0 && ghost.col < cols {
            let ghostColor = nsColor(rgb: scheme.fg).withAlphaComponent(scheme.isLight ? 0.44 : 0.42)
            var gr = ghost.row
            var gc = ghost.col
            var cachedRowIdx = -1
            var cachedRowCount = 0

            for sc in ghost.suffix.unicodeScalars {
                let cp = sc.value
                let span = max(1, TermBuffer.codepointDisplayWidth(cp))
                if gc + span > cols {
                    gr += 1
                    gc = 0
                }
                if gr >= rows { break }

                if gr != cachedRowIdx {
                    cachedRowCount = buffer.readViewportRow(gr, into: &rowScratch, cols: cols)
                    cachedRowIdx = gr
                }
                if gc < cachedRowCount {
                    let under = rowScratch[gc]
                    let ucp = TermBuffer.firstCodepoint(of: under)
                    let free1 = ((under.flags & 0x20) == 0) && (under.char_count == 0 || ucp == 0 || ucp == 0x20)
                    var free2 = true
                    if free1 && span == 2 && gc + 1 < cachedRowCount {
                        let under2 = rowScratch[gc + 1]
                        let ucp2 = TermBuffer.firstCodepoint(of: under2)
                        free2 = ((under2.flags & 0x20) == 0) && (under2.char_count == 0 || ucp2 == 0 || ucp2 == 0x20)
                    }
                    if !free1 || !free2 { break }
                }

                if cp != 0x20 {
                    let text = String(sc)
                    let isCjk = Self.isWideOrCjk(cp)
                    let font = pickFont(isCjk: isCjk, bold: false, italic: true)
                    let attr = NSAttributedString(
                        string: text,
                        attributes: [
                            NSAttributedString.Key(kCTFontAttributeName as String): font,
                            NSAttributedString.Key(kCTForegroundColorAttributeName as String): ghostColor.cgColor,
                            NSAttributedString.Key(kCTLigatureAttributeName as String): 0,
                        ]
                    )
                    let line = CTLineCreateWithAttributedString(attr)
                    let gx = Self.padLeft + CGFloat(gc) * cellWidth
                    let gw = CGFloat(span) * cellWidth
                    let gBaselineY = Self.padTop + CGFloat(gr) * cellHeight + baselineOffset
                    var drawX = gx
                    if span >= 2 {
                        let glyphW = CGFloat(CTLineGetTypographicBounds(line, nil, nil, nil))
                        if glyphW > 0.0 && glyphW < gw {
                            drawX = gx + (gw - glyphW) * 0.5
                        }
                    }
                    ctx.saveGState()
                    ctx.translateBy(x: drawX, y: gBaselineY)
                    ctx.scaleBy(x: 1.0, y: -1.0)
                    ctx.textPosition = .zero
                    CTLineDraw(line, ctx)
                    ctx.restoreGState()
                }
                gc += span
            }
        }

        // Pass 3: Cursor (live screen only when scrolled to bottom)
        if st.scrollOffset == 0 && st.cursorVisible && st.cursorRow >= 0 && st.cursorRow < rows
            && st.cursorCol >= 0 && st.cursorCol < cols {
            let curPos = cellOrigin(row: st.cursorRow, col: st.cursorCol)
            var curW = cellWidth
            let got = buffer.readViewportRow(st.cursorRow, into: &rowScratch, cols: cols)
            if st.cursorCol < got && rowScratch[st.cursorCol].width == 2 {
                curW = cellWidth * 2.0
            }
            let curColor = nsColor(rgb: scheme.cursor).cgColor
            if !windowFocused {
                ctx.setStrokeColor(curColor)
                ctx.setLineWidth(1.2)
                ctx.stroke(CGRect(x: curPos.x + 0.6, y: curPos.y + 0.6, width: curW - 1.2, height: cellHeight - 1.2))
            } else if cursorBlinkOn {
                switch prefs.cursorStyle {
                case "block":
                    ctx.setFillColor(curColor)
                    ctx.fill(CGRect(x: curPos.x, y: curPos.y, width: curW, height: cellHeight))
                    if st.cursorCol < got {
                        let cell = rowScratch[st.cursorCol]
                        let txt = TermBuffer.string(from: cell)
                        let cp = TermBuffer.firstCodepoint(of: cell)
                        if !txt.isEmpty && cp != 0 && cp != 0x20 && cp != LDQ_TERM_WIDE_TAIL_SENTINEL {
                            let font = pickFont(isCjk: Self.isWideOrCjk(cp),
                                                bold: (cell.flags & 0x01) != 0,
                                                italic: (cell.flags & 0x02) != 0)
                            let attr = NSAttributedString(
                                string: txt,
                                attributes: [
                                    NSAttributedString.Key(kCTFontAttributeName as String): font,
                                    NSAttributedString.Key(kCTForegroundColorAttributeName as String): nsColor(rgb: scheme.cursorAccent).cgColor,
                                ]
                            )
                            let line = CTLineCreateWithAttributedString(attr)
                            ctx.saveGState()
                            ctx.clip(to: CGRect(x: curPos.x, y: curPos.y, width: curW, height: cellHeight))
                            ctx.translateBy(x: curPos.x, y: curPos.y + baselineOffset)
                            ctx.scaleBy(x: 1.0, y: -1.0)
                            ctx.textPosition = .zero
                            CTLineDraw(line, ctx)
                            ctx.restoreGState()
                        }
                    }
                case "underline":
                    ctx.setFillColor(curColor)
                    ctx.fill(CGRect(x: curPos.x, y: curPos.y + cellHeight - 2.5, width: curW, height: 2.5))
                default: // "bar"
                    ctx.setFillColor(curColor)
                    ctx.fill(CGRect(x: curPos.x, y: curPos.y + 1.0, width: 2.2, height: cellHeight - 2.0))
                }
            }
        }

        // Pass 4: Inline IME composition preview with dashed underline
        if markedTextStorage.length > 0 && st.scrollOffset == 0 {
            let preStr = markedTextStorage.string
            let origin = cellOrigin(row: st.cursorRow, col: st.cursorCol)
            let font = pickFont(isCjk: true, bold: false, italic: false)
            let attr = NSAttributedString(
                string: preStr,
                attributes: [
                    NSAttributedString.Key(kCTFontAttributeName as String): font,
                    NSAttributedString.Key(kCTForegroundColorAttributeName as String): nsColor(rgb: scheme.fg).cgColor,
                ]
            )
            let line = CTLineCreateWithAttributedString(attr)
            let w = CGFloat(CTLineGetTypographicBounds(line, nil, nil, nil)) + 2.0
            let drawX = min(origin.x, max(Self.padLeft, bounds.width - w - 4.0))
            ctx.setFillColor(nsColor(rgb: scheme.bg).cgColor)
            ctx.fill(CGRect(x: drawX, y: origin.y, width: w, height: cellHeight))

            ctx.saveGState()
            ctx.translateBy(x: drawX, y: origin.y + baselineOffset)
            ctx.scaleBy(x: 1.0, y: -1.0)
            ctx.textPosition = .zero
            CTLineDraw(line, ctx)
            ctx.restoreGState()

            ctx.saveGState()
            ctx.setStrokeColor(nsColor(rgb: scheme.cursor).cgColor)
            ctx.setLineWidth(1.2)
            ctx.setLineDash(phase: 0, lengths: [3.0, 2.0])
            ctx.move(to: CGPoint(x: drawX, y: origin.y + cellHeight - 1.5))
            ctx.addLine(to: CGPoint(x: drawX + w, y: origin.y + cellHeight - 1.5))
            ctx.strokePath()
            ctx.restoreGState()
        }

        ctx.restoreGState()

        // Pass 5: Borderless overlay scrollbar (normal screen with scrollback only)
        if updateScrollbarRects(st), scrollbarAlpha > 0.01 || scrollbarDragging {
            let active = scrollbarDragging
            let thumbW: CGFloat = active ? 6.0 : 3.5
            let thumbX = bounds.width - thumbW - (active ? 3.0 : 4.0)
            let col = nsColor(rgb: scheme.textMuted, alpha: active ? 0.85 : 0.45 * scrollbarAlpha)
            let r = CGRect(x: thumbX, y: scrollbarThumbRect.minY, width: thumbW, height: scrollbarThumbRect.height)
            let path = CGPath(roundedRect: r, cornerWidth: thumbW * 0.5, cornerHeight: thumbW * 0.5, transform: nil)
            ctx.saveGState()
            ctx.setFillColor(col.cgColor)
            ctx.addPath(path)
            ctx.fillPath()
            ctx.restoreGState()
        }
    }

    private func drawBrailleGlyphIfApplicable(ctx: CGContext, cp: UInt32, x: CGFloat, y: CGFloat, w: CGFloat, h: CGFloat, color: CGColor) -> Bool {
        guard cp >= 0x2800 && cp <= 0x28FF else { return false }
        let bits = UInt8(cp - 0x2800)
        if bits == 0 { return true } // U+2800 blank Braille pattern
        guard w >= 2.0 && h >= 4.0 else { return false }

        // Standard Unicode 2x4 Braille dot mapping:
        // col 0: bits 0,1,2,6 (rows 0..3)   col 1: bits 3,4,5,7 (rows 0..3)
        let kBit: [[UInt8]] = [
            [0x01, 0x08],
            [0x02, 0x10],
            [0x04, 0x20],
            [0x40, 0x80],
        ]
        // Match Linux term_viewer drawBrailleGlyph: uniform anti-aliased round dots centered
        // in a 2x4 grid with subtle vertical top/bottom inset so adjacent 100%-filled rows
        // (e.g. btop per-core bars) stay distinct.
        let stepX = w * 0.5
        let padY = h * 0.075
        let stepY = (h - 2.0 * padY) * 0.25
        let r = max(0.8, min(stepX, stepY) * 0.38)

        ctx.saveGState()
        ctx.setShouldAntialias(true)
        ctx.setFillColor(color)
        for row in 0..<4 {
            let cy = y + padY + (CGFloat(row) + 0.5) * stepY
            for col in 0..<2 {
                if (bits & kBit[row][col]) != 0 {
                    let cx = x + (CGFloat(col) + 0.5) * stepX
                    ctx.addEllipse(in: CGRect(x: cx - r, y: cy - r, width: r * 2.0, height: r * 2.0))
                }
            }
        }
        ctx.fillPath()
        ctx.restoreGState()
        return true
    }

    private func drawBoxDrawingIfApplicable(ctx: CGContext, cp: UInt32, x: CGFloat, y: CGFloat, w: CGFloat, h: CGFloat, color: CGColor) -> Bool {
        // Block elements (U+2580..U+259F)
        if cp >= 0x2580 && cp <= 0x259F {
            ctx.saveGState()
            ctx.setFillColor(color)
            switch cp {
            case 0x2580: ctx.fill(CGRect(x: x, y: y, width: w, height: h * 0.5))
            case 0x2584: ctx.fill(CGRect(x: x, y: y + h * 0.5, width: w, height: h * 0.5))
            case 0x2588: ctx.fill(CGRect(x: x, y: y, width: w + 0.3, height: h + 0.3))
            case 0x258C: ctx.fill(CGRect(x: x, y: y, width: w * 0.5, height: h))
            case 0x2590: ctx.fill(CGRect(x: x + w * 0.5, y: y, width: w * 0.5, height: h))
            default:
                if cp >= 0x2581 && cp <= 0x2587 {
                    let frac = CGFloat(cp - 0x2580) / 8.0
                    let bh = h * frac
                    ctx.fill(CGRect(x: x, y: y + h - bh, width: w + 0.3, height: bh + 0.3))
                } else if cp >= 0x2589 && cp <= 0x258F {
                    let frac = CGFloat(0x2590 - cp) / 8.0
                    ctx.fill(CGRect(x: x, y: y, width: w * frac, height: h))
                } else {
                    ctx.restoreGState()
                    return false
                }
            }
            ctx.restoreGState()
            return true
        }
        // Core line box-drawing characters (U+2500..U+257F common subset)
        guard cp >= 0x2500 && cp <= 0x257F else { return false }
        let mx = x + w * 0.5
        let my = y + h * 0.5
        let sw: CGFloat = 1.15
        let half = sw * 0.5
        var drew = true
        ctx.saveGState()
        ctx.setFillColor(color)
        switch cp {
        case 0x2500, 0x2501, 0x254C, 0x254D, 0x2574, 0x2576:
            let th: CGFloat = (cp == 0x2501) ? 2.1 : sw
            ctx.fill(CGRect(x: x - 0.2, y: my - th * 0.5, width: w + 0.4, height: th))
        case 0x2502, 0x2503, 0x254E, 0x254F, 0x2575, 0x2577:
            let tw: CGFloat = (cp == 0x2503) ? 2.1 : sw
            ctx.fill(CGRect(x: mx - tw * 0.5, y: y - 0.2, width: tw, height: h + 0.4))
        case 0x250C, 0x256D:
            ctx.fill(CGRect(x: mx - half, y: my - half, width: w * 0.5 + half + 0.2, height: sw))
            ctx.fill(CGRect(x: mx - half, y: my - half, width: sw, height: h * 0.5 + half + 0.2))
        case 0x2510, 0x256E:
            ctx.fill(CGRect(x: x - 0.2, y: my - half, width: w * 0.5 + half + 0.2, height: sw))
            ctx.fill(CGRect(x: mx - half, y: my - half, width: sw, height: h * 0.5 + half + 0.2))
        case 0x2514, 0x2570:
            ctx.fill(CGRect(x: mx - half, y: my - half, width: w * 0.5 + half + 0.2, height: sw))
            ctx.fill(CGRect(x: mx - half, y: y - 0.2, width: sw, height: h * 0.5 + half + 0.2))
        case 0x2518, 0x256F:
            ctx.fill(CGRect(x: x - 0.2, y: my - half, width: w * 0.5 + half + 0.2, height: sw))
            ctx.fill(CGRect(x: mx - half, y: y - 0.2, width: sw, height: h * 0.5 + half + 0.2))
        case 0x251C:
            ctx.fill(CGRect(x: mx - half, y: y - 0.2, width: sw, height: h + 0.4))
            ctx.fill(CGRect(x: mx - half, y: my - half, width: w * 0.5 + half + 0.2, height: sw))
        case 0x2524:
            ctx.fill(CGRect(x: mx - half, y: y - 0.2, width: sw, height: h + 0.4))
            ctx.fill(CGRect(x: x - 0.2, y: my - half, width: w * 0.5 + half + 0.2, height: sw))
        case 0x252C:
            ctx.fill(CGRect(x: x - 0.2, y: my - half, width: w + 0.4, height: sw))
            ctx.fill(CGRect(x: mx - half, y: my - half, width: sw, height: h * 0.5 + half + 0.2))
        case 0x2534:
            ctx.fill(CGRect(x: x - 0.2, y: my - half, width: w + 0.4, height: sw))
            ctx.fill(CGRect(x: mx - half, y: y - 0.2, width: sw, height: h * 0.5 + half + 0.2))
        case 0x253C:
            ctx.fill(CGRect(x: x - 0.2, y: my - half, width: w + 0.4, height: sw))
            ctx.fill(CGRect(x: mx - half, y: y - 0.2, width: sw, height: h + 0.4))
        default:
            drew = false
        }
        ctx.restoreGState()
        return drew
    }

    // MARK: - Keyboard & IME (`NSTextInputClient`)

    private func vtermMods(from flags: NSEvent.ModifierFlags) -> Int32 {
        var mod: Int32 = 0
        if flags.contains(.shift) { mod |= LDQ_TERM_MOD_SHIFT }
        if flags.contains(.option) { mod |= LDQ_TERM_MOD_ALT }
        if flags.contains(.control) { mod |= LDQ_TERM_MOD_CTRL }
        return mod
    }

    override func keyDown(with event: NSEvent) {
        let flags = event.modifierFlags.intersection(.deviceIndependentFlagsMask)
        let hasCmd = flags.contains(.command)
        let hasCtrl = flags.contains(.control)
        let hasOpt = flags.contains(.option)
        let hasShift = flags.contains(.shift)

        // Local macOS shortcuts (ignored while IME composition is active)
        if markedTextStorage.length == 0 && hasCmd && !hasCtrl {
            let chars = event.charactersIgnoringModifiers?.lowercased() ?? ""
            if chars == "c" {
                let singleLine = hasShift && !hasOpt
                if let text = buffer?.copySelectedText(singleLine: singleLine), !text.isEmpty {
                    delegate?.canvasDidRequestCopy(text, singleLine: singleLine)
                    buffer?.clearSelection()
                    needsDisplay = true
                }
                return
            } else if chars == "v" {
                delegate?.canvasDidRequestPaste()
                return
            } else if chars == "a" {
                buffer?.selectAll()
                needsDisplay = true
                return
            } else if chars == "t" {
                delegate?.canvasDidRequestNewTab()
                return
            } else if chars == "w" {
                delegate?.canvasDidRequestCloseActiveTab()
                return
            } else if chars == "=" || chars == "+" {
                delegate?.canvasDidChangeFontSize(delta: 1)
                return
            } else if chars == "-" {
                delegate?.canvasDidChangeFontSize(delta: -1)
                return
            } else if chars == "0" {
                delegate?.canvasDidResetFontSize()
                return
            }
        }

        if markedTextStorage.length == 0 && hasOpt && hasShift && !hasCtrl && !hasCmd,
           let chars = event.charactersIgnoringModifiers?.lowercased(), chars == "c",
           buffer?.state().hasSelection == true {
            if let text = buffer?.copySelectedText(singleLine: true), !text.isEmpty {
                delegate?.canvasDidRequestCopy(text, singleLine: true)
                buffer?.clearSelection()
                needsDisplay = true
            }
            return
        }

        guard let buffer else { return }

        // While IME composition is active, forward directly to inputContext so candidates work naturally.
        if markedTextStorage.length > 0 {
            if event.keyCode == 53 { // Escape cancels composition via inputContext
                interpretKeyEvents([event])
                return
            }
            if hasCtrl {
                // Block Ctrl+C etc. during candidate popup (matching Microsoft IME / Android behavior)
                return
            }
            interpretKeyEvents([event])
            return
        }

        // Scroll to live bottom on keypress
        if buffer.state().scrollOffset > 0 && !hasShift && !hasCmd {
            buffer.scrollToBottom()
            needsDisplay = true
        }

        let st = buffer.state()
        let mod = vtermMods(from: flags)

        // Intercept Backspace directly to match Windows Terminal & pwsh (`Ctrl+Backspace` -> 0x08).
        if event.keyCode == 51 {
            if (hasShift || hasOpt) && st.win32InputMode {
                buffer.sendKey(LDQ_TERM_KEY_BACKSPACE, mod: mod)
            } else if hasCtrl && hasOpt {
                delegate?.canvasDidSendBytes(Data([0x1B, 0x08]))
            } else if hasCtrl {
                delegate?.canvasDidSendBytes(Data([0x08]))
            } else if hasOpt {
                delegate?.canvasDidSendBytes(Data([0x1B, 0x7F]))
            } else {
                delegate?.canvasDidSendBytes(Data([0x7F]))
            }
            return
        }

        if event.keyCode == 49 && !hasOpt && !hasCmd && ((hasCtrl && hasShift) || (hasShift && !hasCtrl && st.win32InputMode)) {
            buffer.clearGhostSuggestion()
            buffer.sendUnichar(Unicode.Scalar(0x20)!, mod: mod)
            return
        }

        // Special non-character keys routed through libvterm
        let specialKey: Int32?
        switch event.keyCode {
        case 36, 76: specialKey = LDQ_TERM_KEY_ENTER
        case 48:     specialKey = LDQ_TERM_KEY_TAB
        case 53:     specialKey = LDQ_TERM_KEY_ESCAPE
        case 126:    specialKey = LDQ_TERM_KEY_UP
        case 125:    specialKey = LDQ_TERM_KEY_DOWN
        case 123:    specialKey = LDQ_TERM_KEY_LEFT
        case 124:    specialKey = LDQ_TERM_KEY_RIGHT
        case 117:    specialKey = LDQ_TERM_KEY_DEL
        case 115:    specialKey = LDQ_TERM_KEY_HOME
        case 119:    specialKey = LDQ_TERM_KEY_END
        case 116:    specialKey = LDQ_TERM_KEY_PAGEUP
        case 121:    specialKey = LDQ_TERM_KEY_PAGEDOWN
        case 114:    specialKey = LDQ_TERM_KEY_INS
        case 122:    specialKey = LDQ_TERM_KEY_FUNC_0 + 1
        case 120:    specialKey = LDQ_TERM_KEY_FUNC_0 + 2
        case 99:     specialKey = LDQ_TERM_KEY_FUNC_0 + 3
        case 118:    specialKey = LDQ_TERM_KEY_FUNC_0 + 4
        case 96:     specialKey = LDQ_TERM_KEY_FUNC_0 + 5
        case 97:     specialKey = LDQ_TERM_KEY_FUNC_0 + 6
        case 98:     specialKey = LDQ_TERM_KEY_FUNC_0 + 7
        case 100:    specialKey = LDQ_TERM_KEY_FUNC_0 + 8
        case 101:    specialKey = LDQ_TERM_KEY_FUNC_0 + 9
        case 109:    specialKey = LDQ_TERM_KEY_FUNC_0 + 10
        case 103:    specialKey = LDQ_TERM_KEY_FUNC_0 + 11
        case 111:    specialKey = LDQ_TERM_KEY_FUNC_0 + 12
        default:     specialKey = nil
        }

        if let specialKey {
            if specialKey == LDQ_TERM_KEY_PAGEUP && hasShift && !buffer.state().altScreen {
                buffer.scrollBy(max(1, buffer.state().rows - 1))
                flashScrollbar()
                return
            }
            if specialKey == LDQ_TERM_KEY_PAGEDOWN && hasShift && !buffer.state().altScreen {
                buffer.scrollBy(-max(1, buffer.state().rows - 1))
                flashScrollbar()
                return
            }
            if prefs.inlineSuggestEnabled && specialKey == LDQ_TERM_KEY_RIGHT && !hasShift && !hasCmd
                && buffer.canAcceptGhostAtCursor() {
                let accepted = (hasCtrl || hasOpt) ? buffer.consumeGhostNextWord() : buffer.consumeGhostAll()
                if let accepted, !accepted.isEmpty, let data = accepted.data(using: .utf8) {
                    delegate?.canvasDidSendBytes(data)
                    needsDisplay = true
                    return
                }
            }
            if specialKey == LDQ_TERM_KEY_ENTER || specialKey == LDQ_TERM_KEY_ESCAPE || specialKey == LDQ_TERM_KEY_TAB {
                buffer.clearGhostSuggestion()
            }
            buffer.sendKey(specialKey, mod: mod)
            return
        }

        // Ctrl+Letter / Ctrl+symbol control bytes
        if hasCtrl {
            buffer.clearGhostSuggestion()
            if let ch = event.charactersIgnoringModifiers?.unicodeScalars.first {
                let v = ch.value
                if (v >= 0x41 && v <= 0x5A) || (v >= 0x61 && v <= 0x7A) {
                    if hasShift && !hasOpt && st.win32InputMode {
                        buffer.sendUnichar(ch, mod: mod)
                        return
                    }
                    let ctrlByte = UInt8(v & 0x1F)
                    delegate?.canvasDidSendBytes(hasOpt ? Data([0x1B, ctrlByte]) : Data([ctrlByte]))
                    return
                }
                if v == 0x20 || v == 0x40 { // Ctrl+Space / Ctrl+@
                    delegate?.canvasDidSendBytes(Data([0x00]))
                    return
                }
                if v == 0x5B { buffer.sendKey(LDQ_TERM_KEY_ESCAPE, mod: LDQ_TERM_MOD_NONE); return }
                if v == 0x5C { delegate?.canvasDidSendBytes(Data([0x1C])); return }
                if v == 0x5D { delegate?.canvasDidSendBytes(Data([0x1D])); return }
                if v == 0x5E { delegate?.canvasDidSendBytes(Data([0x1E])); return }
                if v == 0x5F { delegate?.canvasDidSendBytes(Data([0x1F])); return }
            }
        }

        // Option+ASCII sends ESC prefix for Meta key support when not composing IME
        if hasOpt && !hasCtrl && !hasCmd,
           let ch = event.charactersIgnoringModifiers?.unicodeScalars.first,
           ch.value >= 0x20 && ch.value <= 0x7E {
            if st.win32InputMode {
                buffer.sendUnichar(ch, mod: mod)
            } else {
                var bytes = Data([0x1B])
                bytes.append(UInt8(ch.value))
                delegate?.canvasDidSendBytes(bytes)
            }
            return
        }

        didInsertTextDuringKeyDown = false
        interpretKeyEvents([event])
        if !didInsertTextDuringKeyDown && markedTextStorage.length == 0,
           let chars = event.characters, !chars.isEmpty, !hasCmd {
            for sc in chars.unicodeScalars where sc.value >= 0x20 && sc.value != 0x7F {
                if prefs.inlineSuggestEnabled {
                    buffer.onLocalTypedChar(sc.value)
                }
                buffer.sendUnichar(sc, mod: LDQ_TERM_MOD_NONE)
            }
            needsDisplay = true
        }
    }

    override func doCommand(by selector: Selector) {
        _ = selector
    }

    func insertText(_ string: Any, replacementRange: NSRange) {
        _ = replacementRange
        didInsertTextDuringKeyDown = true
        markedTextStorage = NSMutableAttributedString()
        markedSelectedRange = NSRange(location: 0, length: 0)
        let text: String
        if let attr = string as? NSAttributedString {
            text = attr.string
        } else if let str = string as? String {
            text = str
        } else {
            needsDisplay = true
            return
        }
        guard !text.isEmpty, let buffer else {
            needsDisplay = true
            return
        }
        if buffer.state().scrollOffset > 0 {
            buffer.scrollToBottom()
        }
        if prefs.inlineSuggestEnabled {
            for sc in text.unicodeScalars where sc.value >= 0x20 && sc.value != 0x7F {
                buffer.onLocalTypedChar(sc.value)
            }
        }
        if let data = text.data(using: .utf8) {
            delegate?.canvasDidSendBytes(data)
        }
        needsDisplay = true
    }

    func setMarkedText(_ string: Any, selectedRange: NSRange, replacementRange: NSRange) {
        _ = replacementRange
        if let attr = string as? NSAttributedString {
            markedTextStorage = NSMutableAttributedString(attributedString: attr)
        } else if let str = string as? String {
            markedTextStorage = NSMutableAttributedString(string: str)
        } else {
            markedTextStorage = NSMutableAttributedString()
        }
        markedSelectedRange = selectedRange
        needsDisplay = true
    }

    func unmarkText() {
        markedTextStorage = NSMutableAttributedString()
        markedSelectedRange = NSRange(location: 0, length: 0)
        needsDisplay = true
    }

    func selectedRange() -> NSRange {
        NSRange(location: NSNotFound, length: 0)
    }

    func markedRange() -> NSRange {
        markedTextStorage.length > 0
            ? NSRange(location: 0, length: markedTextStorage.length)
            : NSRange(location: NSNotFound, length: 0)
    }

    func hasMarkedText() -> Bool {
        markedTextStorage.length > 0
    }

    func attributedSubstring(forProposedRange range: NSRange, actualRange: NSRangePointer?) -> NSAttributedString? {
        _ = range
        _ = actualRange
        return nil
    }

    func validAttributesForMarkedText() -> [NSAttributedString.Key] {
        [.underlineStyle, .foregroundColor, .backgroundColor]
    }

    func firstRect(forCharacterRange range: NSRange, actualRange: NSRangePointer?) -> NSRect {
        _ = range
        _ = actualRange
        guard let window, let buffer else { return .zero }
        let st = buffer.state()
        let o = cellOrigin(row: st.cursorRow, col: st.cursorCol)
        let localRect = NSRect(x: o.x, y: o.y, width: cellWidth, height: cellHeight)
        let winRect = convert(localRect, to: nil)
        return window.convertToScreen(winRect)
    }

    func characterIndex(for point: NSPoint) -> Int {
        _ = point
        return NSNotFound
    }

    // MARK: - Mouse & Scroll

    override func mouseDown(with event: NSEvent) {
        delegate?.canvasDidClickCanvas()
        window?.makeFirstResponder(self)
        guard let buffer else { return }
        let pt = convert(event.locationInWindow, from: nil)
        let st = buffer.state()

        // Scrollbar drag or track jump
        if updateScrollbarRects(st) && scrollbarTrackRect.insetBy(dx: -4, dy: 0).contains(pt) {
            if scrollbarThumbRect.contains(pt) {
                scrollbarDragging = true
                scrollbarGrabOffsetY = pt.y - scrollbarThumbRect.minY
            } else {
                let travel = max(1.0, scrollbarTrackRect.height - scrollbarThumbRect.height)
                let relY = max(0.0, min(travel, pt.y - scrollbarTrackRect.minY - scrollbarThumbRect.height * 0.5))
                let frac = relY / travel
                let nextOffset = Int(((1.0 - frac) * CGFloat(st.scrollbackSize)).rounded())
                buffer.scrollToOffset(nextOffset)
                scrollbarDragging = true
                scrollbarGrabOffsetY = scrollbarThumbRect.height * 0.5
            }
            flashScrollbar()
            return
        }

        let (row, col, fracCol) = pointToCell(pt)
        let flags = event.modifierFlags.intersection(.deviceIndependentFlagsMask)

        if flags.contains(.command) {
            let urlStr = buffer.urlAtViewport(viewRow: row, col: col)
            if !urlStr.isEmpty {
                delegate?.canvasDidOpenURLString(urlStr)
                return
            }
        }

        if st.mouseMode != LDQ_TERM_MOUSE_NONE && !flags.contains(.option) {
            buffer.sendMouseMove(row: row, col: col, mod: vtermMods(from: flags))
            buffer.sendMouseButton(button: 1, pressed: true, mod: vtermMods(from: flags))
            return
        }

        let absLine = buffer.viewportRowToAbs(row)
        if event.clickCount == 2 {
            if let range = buffer.wordRange(at: LdqTermPos(line: Int32(absLine), col: Int32(col))) {
                selOriginStart = range.start
                selOriginEnd = range.end
                buffer.setSelectionRange(anchor: range.start, active: range.end)
                selectMode = .word
                selecting = true
                needsDisplay = true
            }
            return
        }
        if event.clickCount >= 3 {
            if let range = buffer.logicalLineRange(absLine: absLine) {
                selOriginStart = range.start
                selOriginEnd = range.end
                buffer.setSelectionRange(anchor: range.start, active: range.end)
                selectMode = .line
                selecting = true
                needsDisplay = true
            }
            return
        }

        let snapped = buffer.snapSelectionBoundary(absLine: absLine, fracCol: fracCol)
        buffer.startSelection(anchor: LdqTermPos(line: Int32(absLine), col: Int32(snapped)))
        selectMode = .char
        selecting = true
        needsDisplay = true
    }

    private static func posLess(_ a: LdqTermPos, _ b: LdqTermPos) -> Bool {
        a.line != b.line ? a.line < b.line : a.col < b.col
    }

    override func mouseDragged(with event: NSEvent) {
        guard let buffer else { return }
        let pt = convert(event.locationInWindow, from: nil)
        let st = buffer.state()

        if scrollbarDragging {
            if updateScrollbarRects(st) {
                let travel = max(1.0, scrollbarTrackRect.height - scrollbarThumbRect.height)
                let relY = max(0.0, min(travel, pt.y - scrollbarTrackRect.minY - scrollbarGrabOffsetY))
                let frac = relY / travel
                let nextOffset = Int(((1.0 - frac) * CGFloat(st.scrollbackSize)).rounded())
                buffer.scrollToOffset(nextOffset)
                needsDisplay = true
            }
            return
        }

        let (row, col, fracCol) = pointToCell(pt)
        if st.mouseMode >= LDQ_TERM_MOUSE_DRAG && !event.modifierFlags.contains(.option) {
            if row != lastMouseRow || col != lastMouseCol {
                lastMouseRow = row
                lastMouseCol = col
                buffer.sendMouseMove(row: row, col: col, mod: vtermMods(from: event.modifierFlags))
            }
            return
        }

        guard selecting else { return }
        let absLine = buffer.viewportRowToAbs(row)
        switch selectMode {
        case .word:
            if let cur = buffer.wordRange(at: LdqTermPos(line: Int32(absLine), col: Int32(col))) {
                let a = Self.posLess(cur.start, selOriginStart) ? cur.start : selOriginStart
                let b = Self.posLess(selOriginEnd, cur.end) ? cur.end : selOriginEnd
                buffer.setSelectionRange(anchor: a, active: b)
            }
        case .line:
            if let cur = buffer.logicalLineRange(absLine: absLine) {
                let a = Self.posLess(cur.start, selOriginStart) ? cur.start : selOriginStart
                let b = Self.posLess(selOriginEnd, cur.end) ? cur.end : selOriginEnd
                buffer.setSelectionRange(anchor: a, active: b)
            }
        case .char:
            let snapped = buffer.snapSelectionBoundary(absLine: absLine, fracCol: fracCol)
            buffer.updateSelection(active: LdqTermPos(line: Int32(absLine), col: Int32(snapped)))
        }
        needsDisplay = true
    }

    override func mouseUp(with event: NSEvent) {
        guard let buffer else { return }
        if scrollbarDragging {
            scrollbarDragging = false
            flashScrollbar()
            return
        }
        let st = buffer.state()
        let pt = convert(event.locationInWindow, from: nil)
        let (row, col, _) = pointToCell(pt)
        if st.mouseMode != LDQ_TERM_MOUSE_NONE && !event.modifierFlags.contains(.option) {
            buffer.sendMouseMove(row: row, col: col, mod: vtermMods(from: event.modifierFlags))
            buffer.sendMouseButton(button: 1, pressed: false, mod: vtermMods(from: event.modifierFlags))
            return
        }
        if selecting {
            selecting = false
            selectMode = .char
            if prefs.autoCopySelection {
                let txt = buffer.copySelectedText()
                if !txt.isEmpty {
                    delegate?.canvasDidRequestCopy(txt, singleLine: false)
                }
            }
            needsDisplay = true
        }
    }

    override func rightMouseDown(with event: NSEvent) {
        guard let buffer else { return }
        let pt = convert(event.locationInWindow, from: nil)
        let st = buffer.state()
        let (row, col, _) = pointToCell(pt)
        rightMouseForwarded = false
        // Match Windows Terminal: no context menu; right-click copies active terminal selection
        // (even in mouse-tracking TUIs after Option+drag), otherwise forwards to mouse-tracking TUIs
        // unless Option is held, else pastes from clipboard.
        if st.hasSelection {
            let txt = buffer.copySelectedText()
            if !txt.isEmpty {
                delegate?.canvasDidRequestCopy(txt, singleLine: false)
            }
            buffer.clearSelection()
            needsDisplay = true
            return
        }
        if st.mouseMode != LDQ_TERM_MOUSE_NONE && !event.modifierFlags.contains(.option) {
            rightMouseForwarded = true
            buffer.sendMouseMove(row: row, col: col, mod: vtermMods(from: event.modifierFlags))
            buffer.sendMouseButton(button: 3, pressed: true, mod: vtermMods(from: event.modifierFlags))
            return
        }
        buffer.scrollToBottom()
        delegate?.canvasDidRequestPaste()
    }

    override func rightMouseUp(with event: NSEvent) {
        guard let buffer else { return }
        if rightMouseForwarded {
            rightMouseForwarded = false
            let pt = convert(event.locationInWindow, from: nil)
            let (row, col, _) = pointToCell(pt)
            buffer.sendMouseMove(row: row, col: col, mod: vtermMods(from: event.modifierFlags))
            buffer.sendMouseButton(button: 3, pressed: false, mod: vtermMods(from: event.modifierFlags))
        }
    }

    private func updateHoverUrl(row: Int, startCol: Int, endCol: Int) {
        let active = (row >= 0 && endCol > startCol)
        if active && !lastUrlHover {
            lastUrlHover = true
            NSCursor.pointingHand.set()
        } else if !active && lastUrlHover {
            lastUrlHover = false
            NSCursor.iBeam.set()
        }
        if hoverUrlRow != row || hoverUrlStartCol != startCol || hoverUrlEndCol != endCol {
            hoverUrlRow = row
            hoverUrlStartCol = startCol
            hoverUrlEndCol = endCol
            needsDisplay = true
        }
    }

    override func flagsChanged(with event: NSEvent) {
        super.flagsChanged(with: event)
        if !event.modifierFlags.contains(.command) {
            updateHoverUrl(row: -1, startCol: 0, endCol: 0)
        }
    }

    override func mouseMoved(with event: NSEvent) {
        guard let buffer else { return }
        let pt = convert(event.locationInWindow, from: nil)
        let st = buffer.state()
        if updateScrollbarRects(st) && scrollbarTrackRect.insetBy(dx: -8, dy: 0).contains(pt) {
            flashScrollbar()
            NSCursor.arrow.set()
            return
        }
        let (row, col, _) = pointToCell(pt)
        if event.modifierFlags.contains(.command),
           let span = buffer.urlSpanAtViewport(viewRow: row, col: col) {
            updateHoverUrl(row: row, startCol: span.startCol, endCol: span.endCol)
            return
        }
        updateHoverUrl(row: -1, startCol: 0, endCol: 0)
        if st.mouseMode >= LDQ_TERM_MOUSE_MOVE {
            if row != lastMouseRow || col != lastMouseCol {
                lastMouseRow = row
                lastMouseCol = col
                buffer.sendMouseMove(row: row, col: col, mod: vtermMods(from: event.modifierFlags))
            }
        }
    }

    override func scrollWheel(with event: NSEvent) {
        guard let buffer else { return }
        let st = buffer.state()
        let dy = event.hasPreciseScrollingDeltas ? event.scrollingDeltaY : (event.scrollingDeltaY * 3.0)
        guard abs(dy) > 0.01 else { return }
        delegate?.canvasDidScrollWheel()
        let lines = dy > 0 ? max(1, Int((abs(dy) / (event.hasPreciseScrollingDeltas ? 12.0 : 1.0)).rounded()))
                           : -max(1, Int((abs(dy) / (event.hasPreciseScrollingDeltas ? 12.0 : 1.0)).rounded()))
        if st.mouseMode != LDQ_TERM_MOUSE_NONE {
            let pt = convert(event.locationInWindow, from: nil)
            let (row, col, _) = pointToCell(pt)
            let btn: Int32 = lines > 0 ? 4 : 5
            buffer.sendMouseMove(row: row, col: col, mod: vtermMods(from: event.modifierFlags))
            buffer.sendMouseButton(button: btn, pressed: true, mod: vtermMods(from: event.modifierFlags))
            return
        }
        if st.altScreen && !st.framedMode {
            let key: Int32 = lines > 0 ? LDQ_TERM_KEY_UP : LDQ_TERM_KEY_DOWN
            let steps = min(5, max(1, abs(lines)))
            for _ in 0..<steps {
                buffer.sendKey(key, mod: LDQ_TERM_MOD_NONE)
            }
            return
        }
        buffer.scrollBy(lines)
        flashScrollbar()
    }
}
