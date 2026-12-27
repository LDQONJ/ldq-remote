import AppKit
import CoreText
import Foundation
import LdqStreamerCore

enum TermPanelPage {
    case home
    case display
    case session
    case fontLatin
    case fontCjk
}

struct TermSystemFontItem {
    let family: String       // "" = auto
    let displayName: String
    let isMono: Bool
    let hasCjk: Bool
}

protocol TermHudOverlayDelegate: AnyObject {
    func hudDidUpdatePrefs(_ prefs: TermPrefs)
    func hudDidRequestExitBackground()
    func hudDidRequestNewTab()
    func hudDidRequestSyncSessions()
    func hudDidRequestSendCtrlC()
    func hudDidRequestCopy()
    func hudDidRequestPaste()
    func hudDidRequestSelectAll()
    func hudDidRequestManageCreds()
    func hudDidRequestForceLogonTab()
    func hudDidTogglePanel(open: Bool)
}

/// Overlay root view forwarding empty clicks straight to `TermCanvasView`,
/// while keeping the draggable 40px orb and floating control panel interactive.
final class TermHudOverlayView: NSView, NSTextFieldDelegate {
    weak var delegate: TermHudOverlayDelegate?

    private static let orbSize: CGFloat = 40.0
    private static let orbMargin: CGFloat = 10.0

    private var prefs = TermPrefs()
    private var scheme: TermColorScheme = TermColorScheme.resolve(schemeId: "auto", themeOverride: "follow", appTheme: "dark")
    private var deviceName = "远程终端"
    private var routeBadge = ""
    private var tunnelConnected = false
    private var tabCount = 0
    private var gridCols = 80
    private var gridRows = 24
    private var credLabel = ""
    private var isDarwinHost = false
    private var isLinuxHost = false
    private var resolvedLatinFamily = "Menlo"

    private(set) var panelOpen = false
    private var panelPage: TermPanelPage = .home
    private var panelScrollY: CGFloat = 0.0
    private var panelMaxScrollY: CGFloat = 0.0
    private var panelScrollDragging = false
    private var panelScrollGrabY: CGFloat = 0.0

    private var orbDragging = false
    private var orbDragMoved = false
    private var orbDragOffset = NSPoint.zero
    private var orbDragPos: NSPoint? = nil

    private var fontSearchQuery = ""
    private var searchField: NSTextField?

    private var fontsLoaded = false
    private var latinFonts: [TermSystemFontItem] = []
    private var cjkFonts: [TermSystemFontItem] = []

    private enum HitKind: Equatable {
        case none, orb, backdrop, surface, scrollbar, collapse, back
        case tileExit, tileNewTab, tileSync
        case chipCtrlC, chipCopy, chipPaste, chipSelectAll
        case navDisplay, navSession
        case fontDec, fontInc, fontSlider, lhDec, lhInc, lhReset, cwDec, cwInc, cwReset
        case navFontLatin, navFontCjk, searchClear
        case fontItemLatin(String), fontItemCjk(String)
        case cursorBar, cursorBlock, cursorUnderline, autoCopy
        case themeFollow, themeDark, themeLight
        case contrastOff, contrastBalanced, contrastHigh
        case schemeChip(String)
        case credManage, forceLogon, sessionSync
    }

    private struct HitItem {
        let rect: NSRect
        let kind: HitKind
    }

    private static let termTileOrderDefaultsKey = "ldq_term_hud_tile_order"
    private static let defaultTermTileOrder = ["exit", "new_tab", "sync"]
    private static func parseTermTileOrder(_ raw: String?) -> [String] {
        guard let raw, !raw.isEmpty else { return [] }
        var out: [String] = []
        var seen = Set<String>()
        for part in raw.split(separator: ",") {
            let key = part.trimmingCharacters(in: .whitespacesAndNewlines)
            if !key.isEmpty && seen.insert(key).inserted { out.append(key) }
        }
        return out
    }
    private static func mergeTermTileOrder(_ saved: [String]) -> [String] {
        let allowed = Set(defaultTermTileOrder)
        var out: [String] = []
        var seen = Set<String>()
        for key in saved where allowed.contains(key) && seen.insert(key).inserted { out.append(key) }
        for key in defaultTermTileOrder where seen.insert(key).inserted { out.append(key) }
        return out
    }
    private static func reorderTermTileOrder(_ order: [String], moving: String, target: String) -> [String] {
        guard moving != target,
              let movingIdx = order.firstIndex(of: moving),
              let targetIdx = order.firstIndex(of: target) else { return order }
        var next = order
        next.remove(at: movingIdx)
        next.insert(moving, at: targetIdx)
        return next
    }
    private static func computeTermTileSwapTargetIndex(
        currentIndex: Int,
        tileWidth: CGFloat,
        gap: CGFloat,
        dragOffsetX: CGFloat,
        count: Int
    ) -> Int {
        let step = tileWidth + gap
        guard count > 1, currentIndex >= 0, currentIndex < count, step > 0, dragOffsetX.isFinite else { return currentIndex }
        let delta = Int((dragOffsetX / step).rounded())
        return min(max(currentIndex + delta, 0), count - 1)
    }
    private static func tileKey(for kind: HitKind) -> String? {
        switch kind {
        case .tileExit: return "exit"
        case .tileNewTab: return "new_tab"
        case .tileSync: return "sync"
        default: return nil
        }
    }

    private var hits: [HitItem] = []
    private var hoveredKind: HitKind = .none
    private lazy var termTileOrder: [String] = Self.mergeTermTileOrder(
        Self.parseTermTileOrder(UserDefaults.standard.string(forKey: Self.termTileOrderDefaultsKey))
    )
    private var termTileStartOrder: [String] = []
    private var termTilePressedKey: String?
    private var termTileDragging = false
    private var termTileDownPt: NSPoint = .zero
    private var termTileLastX: CGFloat = 0
    private var termTileAnchorX: CGFloat = 0
    private var termTileOffsetX: CGFloat = 0
    private var termTileWidth: CGFloat = 88
    private var termTileHoldWorkItem: DispatchWorkItem?
    private var fontSliderRect: NSRect = .zero
    private var fontSliderDragging = false
    private var panelScrollTrackRect: NSRect = .zero
    private var panelScrollThumbRect: NSRect = .zero
    private var trackingArea: NSTrackingArea?

    override var isFlipped: Bool { true }

    override func setFrameSize(_ newSize: NSSize) {
        super.setFrameSize(newSize)
        if panelOpen {
            syncSearchFieldVisibility()
            needsDisplay = true
        }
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

    override func hitTest(_ point: NSPoint) -> NSView? {
        // Convert from superview coordinates to local flipped coordinates
        let pt = convert(point, from: superview)
        if let sf = searchField, !sf.isHidden, sf.frame.contains(pt) {
            return sf.hitTest(pt) ?? sf
        }
        if panelOpen {
            // Absorb all clicks while panel is open so backdrop click dismisses cleanly
            return self
        }
        if orbRect().contains(pt) {
            return self
        }
        return nil
    }

    func updateState(prefs: TermPrefs, scheme: TermColorScheme, deviceName: String,
                     routeBadge: String, tunnelConnected: Bool, tabCount: Int,
                     gridCols: Int, gridRows: Int, credLabel: String,
                     isDarwinHost: Bool, isLinuxHost: Bool = false, resolvedLatinFamily: String) {
        self.prefs = prefs
        self.scheme = scheme
        self.deviceName = deviceName
        self.routeBadge = routeBadge
        self.tunnelConnected = tunnelConnected
        self.tabCount = tabCount
        self.gridCols = gridCols
        self.gridRows = gridRows
        self.credLabel = credLabel
        self.isDarwinHost = isDarwinHost
        self.isLinuxHost = isLinuxHost
        self.resolvedLatinFamily = resolvedLatinFamily
        syncSearchFieldVisibility()
        needsDisplay = true
    }

    private func cancelTermTileReorder(restoreOrder: Bool) {
        termTileHoldWorkItem?.cancel()
        termTileHoldWorkItem = nil
        if termTileDragging && restoreOrder && !termTileStartOrder.isEmpty {
            termTileOrder = termTileStartOrder
        }
        termTileDragging = false
        termTilePressedKey = nil
        termTileStartOrder = []
        termTileOffsetX = 0
    }

    func closePanel() {
        cancelTermTileReorder(restoreOrder: true)
        guard panelOpen else { return }
        panelOpen = false
        panelPage = .home
        panelScrollY = 0
        fontSearchQuery = ""
        syncSearchFieldVisibility()
        delegate?.hudDidTogglePanel(open: false)
        needsDisplay = true
    }

    func setPanelPage(_ page: TermPanelPage) {
        cancelTermTileReorder(restoreOrder: true)
        panelPage = page
        panelScrollY = 0
        if page != .fontLatin && page != .fontCjk {
            fontSearchQuery = ""
        }
        if page == .fontLatin || page == .fontCjk {
            ensureFontLists()
        }
        syncSearchFieldVisibility()
        needsDisplay = true
    }

    // MARK: - Font Enumeration (`CTFontCollection`)

    private func ensureFontLists() {
        guard !fontsLoaded else { return }
        fontsLoaded = true

        let families = NSFontManager.shared.availableFontFamilies.sorted { $0.localizedCaseInsensitiveCompare($1) == .orderedAscending }
        var lList: [TermSystemFontItem] = [
            TermSystemFontItem(family: "", displayName: "自动 (\(resolvedLatinFamily))", isMono: true, hasCjk: false)
        ]
        var cList: [TermSystemFontItem] = [
            TermSystemFontItem(family: "", displayName: "自动（默认）", isMono: false, hasCjk: true)
        ]

        for fam in families {
            if fam.hasPrefix(".") { continue }
            guard let font = NSFont(descriptor: NSFontDescriptor(fontAttributes: [.family: fam]), size: 13.0) else {
                continue
            }
            let ct = font as CTFont
            let traits = CTFontGetSymbolicTraits(ct)
            let isMono = traits.contains(.traitMonoSpace)

            var cjkSample: UniChar = 0x4E2D // '中'
            var cjkGlyph: CGGlyph = 0
            let hasCjk = CTFontGetGlyphsForCharacters(ct, &cjkSample, &cjkGlyph, 1) && cjkGlyph != 0

            let locName = CTFontCopyLocalizedName(ct, kCTFontFamilyNameKey, nil) as String?
            let disp = (locName?.isEmpty == false) ? locName! : (font.displayName ?? fam)
            let item = TermSystemFontItem(family: fam, displayName: disp, isMono: isMono, hasCjk: hasCjk)
            lList.append(item)
            if hasCjk {
                cList.append(item)
            }
        }
        // Sort monospace fonts ahead of proportional fonts for Latin picker (keeping "自动" first)
        let autoLatin = lList.removeFirst()
        lList.sort { a, b in
            if a.isMono != b.isMono { return a.isMono && !b.isMono }
            return a.displayName.localizedCaseInsensitiveCompare(b.displayName) == .orderedAscending
        }
        latinFonts = [autoLatin] + lList
        cjkFonts = cList
    }

    // MARK: - Search Input (`NSTextField` with full macOS Chinese IME support)

    private func calcPanelRect() -> NSRect {
        let panelW = min(352.0, max(276.0, bounds.width - 68.0))
        let wantH: CGFloat
        switch panelPage {
        case .home: wantH = 306.0
        case .display: wantH = 615.0
        case .session: wantH = 290.0
        case .fontLatin, .fontCjk: wantH = 440.0
        }
        let maxH = max(200.0, bounds.height - 20.0)
        let panelH = min(wantH, maxH)
        let orb = orbRect()
        var px = prefs.floatOnLeft ? (orb.maxX + 10.0) : (orb.minX - panelW - 10.0)
        px = max(10.0, min(max(10.0, bounds.width - panelW - 10.0), px))
        var py = orb.minY - 24.0
        py = max(10.0, min(max(10.0, bounds.height - panelH - 10.0), py))
        return NSRect(x: px, y: py, width: panelW, height: panelH)
    }

    private func calcSearchBoxRect(panel: NSRect) -> NSRect {
        let pad: CGFloat = 12.0
        let divY = panel.minY + 56.0
        return NSRect(x: panel.minX + pad, y: divY + 10.0, width: panel.width - pad * 2.0, height: 32.0)
    }

    private func syncSearchFieldVisibility() {
        let show = panelOpen && (panelPage == .fontLatin || panelPage == .fontCjk)
        if !show {
            if let sf = searchField {
                sf.isHidden = true
                if window?.firstResponder === sf.currentEditor() {
                    window?.makeFirstResponder(nil)
                }
            }
            return
        }
        let pal = TermHudPalette.forTheme(isLight: scheme.isLight)
        let panel = calcPanelRect()
        let box = calcSearchBoxRect(panel: panel)
        let rightReserve: CGFloat = fontSearchQuery.isEmpty ? 8.0 : 28.0
        let fieldFrame = NSRect(x: box.minX + 26.0, y: box.minY + 6.0,
                                width: max(40.0, box.width - 26.0 - rightReserve), height: 20.0)
        if searchField == nil {
            let tf = NSTextField(frame: fieldFrame)
            tf.isBordered = false
            tf.drawsBackground = false
            tf.focusRingType = .none
            tf.font = NSFont.systemFont(ofSize: 12.5)
            tf.placeholderString = "搜索字体名称..."
            tf.delegate = self
            addSubview(tf)
            searchField = tf
        }
        if let sf = searchField {
            sf.frame = fieldFrame
            sf.textColor = pal.textPrimary
            sf.placeholderAttributedString = NSAttributedString(
                string: "搜索字体名称...",
                attributes: [
                    .foregroundColor: pal.textMuted,
                    .font: NSFont.systemFont(ofSize: 12.5),
                ]
            )
            if sf.stringValue != fontSearchQuery {
                sf.stringValue = fontSearchQuery
            }
            sf.isHidden = false
        }
    }

    func controlTextDidChange(_ obj: Notification) {
        guard let tf = obj.object as? NSTextField, tf === searchField else { return }
        fontSearchQuery = tf.stringValue
        panelScrollY = 0
        syncSearchFieldVisibility()
        needsDisplay = true
    }

    func control(_ control: NSControl, textView: NSTextView, doCommandBy commandSelector: Selector) -> Bool {
        _ = textView
        guard control === searchField else { return false }
        if commandSelector == #selector(NSResponder.cancelOperation(_:)) {
            if !fontSearchQuery.isEmpty {
                fontSearchQuery = ""
                searchField?.stringValue = ""
                panelScrollY = 0
                syncSearchFieldVisibility()
                needsDisplay = true
            } else {
                closePanel()
            }
            return true
        }
        return false
    }

    // MARK: - Orb Geometry

    private func orbRect() -> NSRect {
        let s = Self.orbSize
        if let drag = orbDragPos {
            return NSRect(x: drag.x, y: drag.y, width: s, height: s)
        }
        let x = prefs.floatOnLeft ? Self.orbMargin : max(Self.orbMargin, bounds.width - s - Self.orbMargin)
        let minY = Self.orbMargin
        let maxY = max(minY, bounds.height - s - Self.orbMargin)
        let y = minY + (maxY - minY) * CGFloat(prefs.floatYFraction)
        return NSRect(x: x, y: y, width: s, height: s)
    }

    // MARK: - Mouse & Scroll Events

    override func mouseMoved(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        let hit = hitTestKind(at: pt)
        if hit != hoveredKind {
            hoveredKind = hit
            needsDisplay = true
        }
    }

    override func mouseDown(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        let orb = orbRect()
        if !panelOpen && orb.contains(pt) {
            orbDragging = true
            orbDragMoved = false
            orbDragOffset = NSPoint(x: pt.x - orb.minX, y: pt.y - orb.minY)
            return
        }
        let kind = hitTestKind(at: pt)
        switch kind {
        case .orb:
            if panelOpen {
                closePanel()
            } else {
                orbDragging = true
                orbDragMoved = false
                orbDragOffset = NSPoint(x: pt.x - orb.minX, y: pt.y - orb.minY)
            }
        case .backdrop:
            closePanel()
        case .surface:
            // Absorb empty clicks inside the panel so they never dismiss it!
            return
        case .scrollbar:
            if panelScrollThumbRect.contains(pt) {
                panelScrollDragging = true
                panelScrollGrabY = pt.y - panelScrollThumbRect.minY
            } else if panelMaxScrollY > 0.5 {
                let travel = max(1.0, panelScrollTrackRect.height - panelScrollThumbRect.height)
                let relY = max(0.0, min(travel, pt.y - panelScrollTrackRect.minY - panelScrollThumbRect.height * 0.5))
                panelScrollY = (relY / travel) * panelMaxScrollY
                panelScrollDragging = true
                panelScrollGrabY = panelScrollThumbRect.height * 0.5
                needsDisplay = true
            }
        case .fontSlider:
            fontSliderDragging = true
            applyFontSlider(atX: pt.x)
        case .collapse:
            closePanel()
        case .back:
            if panelPage == .fontLatin || panelPage == .fontCjk {
                setPanelPage(.display)
            } else {
                setPanelPage(.home)
            }
        case .tileExit, .tileNewTab, .tileSync:
            if let key = Self.tileKey(for: kind),
               let item = hits.first(where: { $0.kind == kind }) {
                cancelTermTileReorder(restoreOrder: false)
                termTilePressedKey = key
                termTileStartOrder = termTileOrder
                termTileDownPt = pt
                termTileLastX = pt.x
                termTileAnchorX = pt.x
                termTileOffsetX = 0
                termTileWidth = max(1, item.rect.width)
                let work = DispatchWorkItem { [weak self] in
                    guard let self, self.termTilePressedKey == key, !self.termTileDragging else { return }
                    self.termTileDragging = true
                    self.termTileAnchorX = self.termTileLastX
                    self.termTileOffsetX = 0
                    self.hoveredKind = .none
                    self.needsDisplay = true
                }
                termTileHoldWorkItem = work
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.30, execute: work)
            }
        case .chipCtrlC:
            closePanel()
            delegate?.hudDidRequestSendCtrlC()
        case .chipCopy:
            closePanel()
            delegate?.hudDidRequestCopy()
        case .chipPaste:
            closePanel()
            delegate?.hudDidRequestPaste()
        case .chipSelectAll:
            closePanel()
            delegate?.hudDidRequestSelectAll()
        case .navDisplay:
            setPanelPage(.display)
        case .navSession:
            setPanelPage(.session)
        case .fontDec:
            updatePrefs { $0.fontSizePt = clampSnapFontSizePt($0.fontSizePt - 0.5) }
        case .fontInc:
            updatePrefs { $0.fontSizePt = clampSnapFontSizePt($0.fontSizePt + 0.5) }
        case .lhDec:
            updatePrefs { p in
                let base = p.lineHeight > 0.0 ? p.lineHeight : 1.30
                let snapped = (base * 20.0).rounded() / 20.0
                p.lineHeight = clampSnapLineHeight(max(0.90, snapped - 0.05))
            }
        case .lhInc:
            updatePrefs { p in
                let base = p.lineHeight > 0.0 ? p.lineHeight : 1.30
                let snapped = (base * 20.0).rounded() / 20.0
                p.lineHeight = clampSnapLineHeight(min(2.20, snapped + 0.05))
            }
        case .lhReset:
            if prefs.lineHeight > 0.0 {
                updatePrefs { $0.lineHeight = 0.0 }
            }
        case .cwDec:
            updatePrefs { p in
                let base = p.cellWidth > 0.0 ? p.cellWidth : 0.60
                let snapped = (base * 50.0).rounded() / 50.0
                p.cellWidth = clampSnapCellWidth(max(0.46, snapped - 0.02))
            }
        case .cwInc:
            updatePrefs { p in
                let base = p.cellWidth > 0.0 ? p.cellWidth : 0.60
                let snapped = (base * 50.0).rounded() / 50.0
                p.cellWidth = clampSnapCellWidth(min(0.90, snapped + 0.02))
            }
        case .cwReset:
            if prefs.cellWidth > 0.0 {
                updatePrefs { $0.cellWidth = 0.0 }
            }
        case .navFontLatin:
            setPanelPage(.fontLatin)
        case .navFontCjk:
            setPanelPage(.fontCjk)
        case .searchClear:
            fontSearchQuery = ""
            searchField?.stringValue = ""
            panelScrollY = 0
            syncSearchFieldVisibility()
            needsDisplay = true
        case let .fontItemLatin(fam):
            updatePrefs { $0.termFontLatin = fam }
        case let .fontItemCjk(fam):
            updatePrefs { $0.termFontCjk = fam }
        case .cursorBar:
            updatePrefs { $0.cursorStyle = "bar" }
        case .cursorBlock:
            updatePrefs { $0.cursorStyle = "block" }
        case .cursorUnderline:
            updatePrefs { $0.cursorStyle = "underline" }
        case .autoCopy:
            updatePrefs { $0.autoCopySelection.toggle() }
        case .themeFollow:
            updatePrefs { $0.themeOverride = "follow"; $0.colorSchemeId = "auto" }
        case .themeDark:
            updatePrefs { $0.themeOverride = "dark"; $0.colorSchemeId = "auto" }
        case .themeLight:
            updatePrefs { $0.themeOverride = "light"; $0.colorSchemeId = "auto" }
        case .contrastOff:
            updatePrefs { $0.contrastBoost = "off" }
        case .contrastBalanced:
            updatePrefs { $0.contrastBoost = "balanced" }
        case .contrastHigh:
            updatePrefs { $0.contrastBoost = "high" }
        case let .schemeChip(sid):
            updatePrefs { $0.colorSchemeId = sid }
        case .credManage:
            closePanel()
            delegate?.hudDidRequestManageCreds()
        case .forceLogon:
            closePanel()
            delegate?.hudDidRequestForceLogonTab()
        case .sessionSync:
            closePanel()
            delegate?.hudDidRequestSyncSessions()
        case .none:
            break
        }
    }

    override func mouseDragged(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        if termTilePressedKey != nil {
            termTileLastX = pt.x
            if !termTileDragging {
                if hypot(pt.x - termTileDownPt.x, pt.y - termTileDownPt.y) >= 5.0 {
                    termTileHoldWorkItem?.cancel()
                    termTileHoldWorkItem = nil
                }
            } else if let key = termTilePressedKey, let curIdx = termTileOrder.firstIndex(of: key) {
                var delta = pt.x - termTileAnchorX
                let targetIdx = Self.computeTermTileSwapTargetIndex(
                    currentIndex: curIdx,
                    tileWidth: termTileWidth,
                    gap: 8.0,
                    dragOffsetX: delta,
                    count: termTileOrder.count
                )
                if targetIdx != curIdx {
                    let targetKey = termTileOrder[targetIdx]
                    termTileOrder = Self.reorderTermTileOrder(termTileOrder, moving: key, target: targetKey)
                    termTileAnchorX += CGFloat(targetIdx - curIdx) * (termTileWidth + 8.0)
                    delta = pt.x - termTileAnchorX
                }
                termTileOffsetX = delta
                needsDisplay = true
            }
            return
        }
        if orbDragging {
            let nx = max(Self.orbMargin, min(bounds.width - Self.orbSize - Self.orbMargin, pt.x - orbDragOffset.x))
            let ny = max(Self.orbMargin, min(bounds.height - Self.orbSize - Self.orbMargin, pt.y - orbDragOffset.y))
            orbDragPos = NSPoint(x: nx, y: ny)
            orbDragMoved = true
            needsDisplay = true
            return
        }
        if fontSliderDragging {
            applyFontSlider(atX: pt.x)
            return
        }
        if panelScrollDragging && panelMaxScrollY > 0.5 {
            let travel = max(1.0, panelScrollTrackRect.height - panelScrollThumbRect.height)
            let relY = max(0.0, min(travel, pt.y - panelScrollTrackRect.minY - panelScrollGrabY))
            panelScrollY = (relY / travel) * panelMaxScrollY
            needsDisplay = true
        }
    }

    override func mouseUp(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        if let key = termTilePressedKey {
            termTileHoldWorkItem?.cancel()
            termTileHoldWorkItem = nil
            let wasDragging = termTileDragging
            let changed = wasDragging && termTileOrder != termTileStartOrder
            termTileDragging = false
            termTilePressedKey = nil
            termTileStartOrder = []
            termTileOffsetX = 0
            if wasDragging {
                if changed {
                    UserDefaults.standard.set(termTileOrder.joined(separator: ","), forKey: Self.termTileOrderDefaultsKey)
                }
                needsDisplay = true
            } else {
                let releaseKind = hitTestKind(at: pt)
                if Self.tileKey(for: releaseKind) == key {
                    switch releaseKind {
                    case .tileExit:
                        closePanel()
                        delegate?.hudDidRequestExitBackground()
                    case .tileNewTab:
                        closePanel()
                        delegate?.hudDidRequestNewTab()
                    case .tileSync:
                        closePanel()
                        delegate?.hudDidRequestSyncSessions()
                    default:
                        break
                    }
                }
            }
            return
        }
        if fontSliderDragging {
            fontSliderDragging = false
            return
        }
        if panelScrollDragging {
            panelScrollDragging = false
            needsDisplay = true
            return
        }
        if orbDragging {
            orbDragging = false
            if orbDragMoved, let drag = orbDragPos {
                let onLeft = (drag.x + Self.orbSize * 0.5) < (bounds.width * 0.5)
                let minY = Self.orbMargin
                let maxY = max(minY, bounds.height - Self.orbSize - Self.orbMargin)
                let frac = Double(max(0.0, min(1.0, (drag.y - minY) / max(1.0, maxY - minY))))
                orbDragPos = nil
                updatePrefs {
                    $0.floatOnLeft = onLeft
                    $0.floatYFraction = frac
                }
            } else {
                orbDragPos = nil
                panelOpen.toggle()
                panelPage = .home
                panelScrollY = 0
                syncSearchFieldVisibility()
                delegate?.hudDidTogglePanel(open: panelOpen)
                needsDisplay = true
            }
        }
    }

    override func scrollWheel(with event: NSEvent) {
        guard panelOpen, panelMaxScrollY > 0.5 else { return }
        let delta = event.hasPreciseScrollingDeltas ? -event.scrollingDeltaY : (-event.scrollingDeltaY * 18.0)
        panelScrollY = max(0.0, min(panelMaxScrollY, panelScrollY + delta))
        needsDisplay = true
    }

    private func applyFontSlider(atX x: CGFloat) {
        guard fontSliderRect.width > 16 else { return }
        let thumbR: CGFloat = 7.0
        let frac = max(0.0, min(1.0, (x - (fontSliderRect.minX + thumbR)) / (fontSliderRect.width - thumbR * 2.0)))
        let sz = clampSnapFontSizePt(5.0 + Double(frac) * 19.0)
        if abs(sz - prefs.fontSizePt) > 0.001 {
            updatePrefs { $0.fontSizePt = sz }
        }
    }

    private func updatePrefs(_ mutate: (inout TermPrefs) -> Void) {
        var next = prefs
        mutate(&next)
        next.sanitize()
        prefs = next
        delegate?.hudDidUpdatePrefs(next)
        needsDisplay = true
    }

    private func hitTestKind(at pt: NSPoint) -> HitKind {
        for item in hits.reversed() {
            if item.rect.contains(pt) {
                return item.kind
            }
        }
        return .none
    }

    // MARK: - Drawing

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }
        hits.removeAll(keepingCapacity: true)
        panelMaxScrollY = 0
        panelScrollTrackRect = .zero
        panelScrollThumbRect = .zero

        if panelOpen {
            hits.append(HitItem(rect: bounds, kind: .backdrop))
            drawPanel(ctx: ctx)
        }
        drawOrb(ctx: ctx)
    }

    private func drawOrb(ctx: CGContext) {
        let r = orbRect()
        let hovered = (hoveredKind == .orb) || panelOpen
        ctx.saveGState()
        ctx.setFillColor(nsColor(rgb: hovered ? 0x4C4C56 : 0x3A3A42, alpha: hovered ? 0.86 : 0.62).cgColor)
        ctx.fillEllipse(in: r)
        ctx.setStrokeColor(nsColor(rgb: tunnelConnected ? 0xFFFFFF : 0xF59E0B,
                                   alpha: tunnelConnected ? (hovered ? 0.45 : 0.28) : 0.72).cgColor)
        ctx.setLineWidth(1.0)
        ctx.strokeEllipse(in: r.insetBy(dx: 0.5, dy: 0.5))
        HudVectorIcons.draw(.controlPanel, in: ctx, rect: r.insetBy(dx: 10, dy: 10),
                            color: nsColor(rgb: tunnelConnected ? 0xF4F4F5 : 0xF59E0B).cgColor,
                            isFlipped: true)
        ctx.restoreGState()
        hits.append(HitItem(rect: r, kind: .orb))
    }

    private func drawRoundRect(ctx: CGContext, rect: NSRect, radius: CGFloat, fill: NSColor? = nil, stroke: NSColor? = nil, lineWidth: CGFloat = 1.0) {
        if let fill {
            let p = NSBezierPath(roundedRect: rect, xRadius: radius, yRadius: radius)
            fill.setFill()
            p.fill()
        }
        if let stroke {
            let inset = lineWidth * 0.5
            let p = NSBezierPath(roundedRect: rect.insetBy(dx: inset, dy: inset), xRadius: max(0, radius - inset), yRadius: max(0, radius - inset))
            p.lineWidth = lineWidth
            stroke.setStroke()
            p.stroke()
        }
    }

    private func drawText(_ text: String, in rect: NSRect, size: CGFloat, weight: NSFont.Weight = .regular,
                          color: NSColor, align: NSTextAlignment = .left, fontOverride: NSFont? = nil) {
        let pStyle = NSMutableParagraphStyle()
        pStyle.alignment = align
        pStyle.lineBreakMode = .byTruncatingTail
        let font = fontOverride ?? NSFont.systemFont(ofSize: size, weight: weight)
        let attrs: [NSAttributedString.Key: Any] = [
            .font: font,
            .foregroundColor: color,
            .paragraphStyle: pStyle,
        ]
        let ns = text as NSString
        let sz = ns.size(withAttributes: attrs)
        let y = rect.minY + (rect.height - sz.height) * 0.5
        ns.draw(in: NSRect(x: rect.minX, y: y, width: rect.width, height: sz.height + 1.0), withAttributes: attrs)
    }

    private func drawChevron(ctx: CGContext, cx: CGFloat, cy: CGFloat, color: NSColor, left: Bool = false) {
        ctx.saveGState()
        ctx.setStrokeColor(color.cgColor)
        ctx.setLineWidth(1.35)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)
        let dir: CGFloat = left ? -1.0 : 1.0
        ctx.move(to: CGPoint(x: cx - 2.0 * dir, y: cy - 4.0))
        ctx.addLine(to: CGPoint(x: cx + 2.0 * dir, y: cy))
        ctx.addLine(to: CGPoint(x: cx - 2.0 * dir, y: cy + 4.0))
        ctx.strokePath()
        ctx.restoreGState()
    }

    private func drawPanel(ctx: CGContext) {
        let pal = TermHudPalette.forTheme(isLight: scheme.isLight)
        let pad: CGFloat = 12.0
        let panel = calcPanelRect()

        drawRoundRect(ctx: ctx, rect: panel, radius: 18.0, fill: pal.panelSurface, stroke: pal.panelBorder, lineWidth: 1.0)
        hits.append(HitItem(rect: panel, kind: .surface))

        // Header (56px)
        let hy = panel.minY + 12.0
        let rCollapse = NSRect(x: panel.maxX - pad - 48.0, y: hy + 2.0, width: 48.0, height: 28.0)
        if hoveredKind == .collapse {
            drawRoundRect(ctx: ctx, rect: rCollapse, radius: 8.0, fill: pal.surfaceElevated, stroke: pal.hairlineBorder)
        }
        drawText("收起", in: rCollapse, size: 12.5,
                 color: hoveredKind == .collapse ? pal.textPrimary : pal.textSecondary, align: .center)
        hits.append(HitItem(rect: rCollapse, kind: .collapse))

        if panelPage == .home {
            ctx.saveGState()
            ctx.setFillColor((tunnelConnected ? pal.statusSuccess : pal.statusWarning).cgColor)
            ctx.fillEllipse(in: CGRect(x: panel.minX + pad, y: panel.minY + 17.0, width: 8, height: 8))
            ctx.restoreGState()

            let host = deviceName.isEmpty ? "远程终端" : deviceName
            let badge = routeBadge.isEmpty ? (tunnelConnected ? "TERM" : "断开") : routeBadge
            let badgeW = min(130.0, max(44.0, (badge as NSString).size(withAttributes: [.font: NSFont.systemFont(ofSize: 10.5)]).width + 14.0))
            let tx = panel.minX + pad + 16.0
            let maxTitleW = max(32.0, rCollapse.minX - 14.0 - badgeW - tx)
            let measured = (host as NSString).size(withAttributes: [.font: NSFont.systemFont(ofSize: 13.5, weight: .semibold)]).width + 4.0
            let titleW = min(maxTitleW, measured)
            drawText(host, in: NSRect(x: tx, y: panel.minY + 10.0, width: titleW, height: 22.0),
                     size: 13.5, weight: .semibold, color: pal.textPrimary)

            let rBadge = NSRect(x: tx + titleW + 6.0, y: panel.minY + 12.0, width: badgeW, height: 18.0)
            drawRoundRect(ctx: ctx, rect: rBadge, radius: 5.0, fill: pal.surfaceElevated, stroke: pal.hairlineBorder)
            drawText(badge, in: rBadge, size: 10.5, color: pal.textSecondary, align: .center)

            drawText("\(tabCount) 个标签页 · \(gridCols)×\(gridRows)",
                     in: NSRect(x: tx, y: panel.minY + 32.0, width: rCollapse.minX - tx - 4.0, height: 17.0),
                     size: 11.0, color: pal.textSecondary)
        } else {
            let rBack = NSRect(x: panel.minX + pad - 4.0, y: hy + 2.0, width: 64.0, height: 28.0)
            let bHov = (hoveredKind == .back)
            if bHov {
                drawRoundRect(ctx: ctx, rect: rBack, radius: 8.0, fill: pal.surfaceElevated, stroke: pal.hairlineBorder)
            }
            let bFg = bHov ? pal.textPrimary : pal.textSecondary
            drawChevron(ctx: ctx, cx: rBack.minX + 12.0, cy: rBack.midY, color: bFg, left: true)
            drawText("返回", in: NSRect(x: rBack.minX + 20.0, y: rBack.minY, width: 42.0, height: rBack.height),
                     size: 12.5, color: bFg)
            hits.append(HitItem(rect: rBack, kind: .back))

            let title: String
            switch panelPage {
            case .display: title = "显示与外观"
            case .session: title = "账户与会话"
            case .fontLatin: title = "选择英文字体"
            case .fontCjk: title = "选择中文字体"
            case .home: title = ""
            }
            drawText(title, in: NSRect(x: rBack.maxX + 4.0, y: hy + 2.0, width: rCollapse.minX - rBack.maxX - 8.0, height: 28.0),
                     size: 12.5, weight: .semibold, color: pal.textPrimary, align: .center)
        }

        let divY = panel.minY + 56.0
        pal.hairlineBorder.setFill()
        NSRect(x: panel.minX + 1.0, y: divY, width: panel.width - 2.0, height: 1.0).fill()

        let isFontPage = (panelPage == .fontLatin || panelPage == .fontCjk)
        let ix0 = panel.minX + pad
        let iw = panel.width - pad * 2.0
        var bodyTop = divY + 1.0
        let bodyBottom = panel.maxY - (isFontPage ? 10.0 : 1.0)

        var filteredFonts: [TermSystemFontItem] = []
        if isFontPage {
            ensureFontLists()
            let rSearch = calcSearchBoxRect(panel: panel)
            drawRoundRect(ctx: ctx, rect: rSearch, radius: 8.0, fill: pal.appBg,
                          stroke: pal.hairlineBorder, lineWidth: 1.0)
            // Magnifier glyph
            ctx.saveGState()
            ctx.setStrokeColor(pal.textMuted.cgColor)
            ctx.setLineWidth(1.3)
            let scx = rSearch.minX + 14.5
            let scy = rSearch.midY - 0.5
            ctx.strokeEllipse(in: CGRect(x: scx - 4.2, y: scy - 4.2, width: 8.4, height: 8.4))
            ctx.move(to: CGPoint(x: scx + 3.0, y: scy + 3.0))
            ctx.addLine(to: CGPoint(x: scx + 6.0, y: scy + 6.0))
            ctx.strokePath()
            ctx.restoreGState()

            if !fontSearchQuery.isEmpty {
                let rClear = NSRect(x: rSearch.maxX - 26.0, y: rSearch.minY + 4.0, width: 22.0, height: 24.0)
                if hoveredKind == .searchClear {
                    drawRoundRect(ctx: ctx, rect: rClear, radius: 6.0, fill: pal.surfaceElevated)
                }
                ctx.saveGState()
                ctx.setStrokeColor((hoveredKind == .searchClear ? pal.textPrimary : pal.textMuted).cgColor)
                ctx.setLineWidth(1.3)
                ctx.move(to: CGPoint(x: rClear.midX - 3.6, y: rClear.midY - 3.6))
                ctx.addLine(to: CGPoint(x: rClear.midX + 3.6, y: rClear.midY + 3.6))
                ctx.move(to: CGPoint(x: rClear.midX + 3.6, y: rClear.midY - 3.6))
                ctx.addLine(to: CGPoint(x: rClear.midX - 3.6, y: rClear.midY + 3.6))
                ctx.strokePath()
                ctx.restoreGState()
                hits.append(HitItem(rect: rClear, kind: .searchClear))
            }

            bodyTop = rSearch.maxY + 8.0
            let isLatin = (panelPage == .fontLatin)
            let src = isLatin ? latinFonts : cjkFonts
            let needle = fontSearchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            filteredFonts = src.filter { item in
                if needle.isEmpty { return true }
                if item.displayName.lowercased().contains(needle) || item.family.lowercased().contains(needle) {
                    return true
                }
                return isLatin && item.isMono && !item.family.isEmpty && needle == "等宽"
            }
        }

        let bodyH = max(1.0, bodyBottom - bodyTop)
        var scrollY: CGFloat = 0.0
        if panelPage == .display || isFontPage {
            let contentH: CGFloat
            if panelPage == .display {
                contentH = 678.0
            } else if filteredFonts.isEmpty {
                contentH = 68.0
            } else {
                contentH = CGFloat(filteredFonts.count) * 36.0 + 12.0
            }
            panelMaxScrollY = max(0.0, contentH - bodyH)
            scrollY = min(panelMaxScrollY, max(0.0, panelScrollY))
        }

        let pushClippedHit: (NSRect, HitKind) -> Void = { [weak self] r, kind in
            guard let self else { return }
            let clipped = r.intersection(NSRect(x: panel.minX, y: bodyTop, width: panel.width, height: bodyH))
            if !clipped.isNull && clipped.width > 1 && clipped.height > 1 {
                self.hits.append(HitItem(rect: clipped, kind: kind))
            }
        }

        ctx.saveGState()
        ctx.clip(to: CGRect(x: panel.minX + 1.0, y: bodyTop, width: panel.width - 2.0, height: bodyH))

        var cy = (isFontPage ? bodyTop : (divY + 12.0)) - scrollY

        switch panelPage {
        case .home:
            let gap: CGFloat = 8.0
            let order = Self.mergeTermTileOrder(termTileOrder)
            let tw = (iw - gap * CGFloat(max(1, order.count) - 1)) / CGFloat(max(1, order.count))
            let defByKey: [String: (String, HitKind, Bool, HudIconId?)] = [
                "exit": ("后台退出", .tileExit, true, .power),
                "new_tab": ("新建标签", .tileNewTab, false, nil),
                "sync": ("同步会话", .tileSync, false, .refresh),
            ]
            let drawOneTile: (Int, String, Bool) -> Void = { idx, key, isDragging in
                guard let def = defByKey[key] else { return }
                let offsetX = isDragging ? self.termTileOffsetX : 0.0
                let rt = NSRect(x: ix0 + CGFloat(idx) * (tw + gap) + offsetX, y: cy, width: tw, height: 60.0)
                let hov = (!isDragging && self.hoveredKind == def.1)
                let dragBlue = NSColor(srgbRed: 59.0 / 255.0, green: 130.0 / 255.0, blue: 246.0 / 255.0, alpha: 1.0)
                if isDragging {
                    self.drawRoundRect(ctx: ctx, rect: rt.offsetBy(dx: 0, dy: 2.5), radius: 11.0,
                                       fill: NSColor.black.withAlphaComponent(self.scheme.isLight ? 0.16 : 0.36), stroke: nil)
                }
                if def.2 {
                    self.drawRoundRect(ctx: ctx, rect: rt, radius: 11.0,
                                       fill: hov ? pal.dangerBtnHoverBg : pal.dangerBtnBg,
                                       stroke: isDragging ? dragBlue : pal.dangerBorder,
                                       lineWidth: isDragging ? 1.8 : 1.0)
                } else {
                    self.drawRoundRect(ctx: ctx, rect: rt, radius: 11.0,
                                       fill: (hov || isDragging) ? pal.surfaceElevated : pal.surfaceSubtle,
                                       stroke: isDragging ? dragBlue : (hov ? pal.borderStrong : pal.hairlineBorder),
                                       lineWidth: isDragging ? 1.8 : 1.0)
                }
                let fg = def.2 ? pal.statusDanger : ((hov || isDragging) ? pal.textPrimary : pal.textSecondary)
                let icRect = CGRect(x: rt.midX - 10.0, y: rt.minY + 12.0, width: 20.0, height: 20.0)
                if let icon = def.3 {
                    HudVectorIcons.draw(icon, in: ctx, rect: icRect, color: fg.cgColor, isFlipped: true)
                } else {
                    ctx.saveGState()
                    ctx.setStrokeColor(fg.cgColor)
                    ctx.setLineWidth(1.9)
                    ctx.move(to: CGPoint(x: rt.midX - 7.5, y: rt.minY + 22.0))
                    ctx.addLine(to: CGPoint(x: rt.midX + 7.5, y: rt.minY + 22.0))
                    ctx.move(to: CGPoint(x: rt.midX, y: rt.minY + 14.5))
                    ctx.addLine(to: CGPoint(x: rt.midX, y: rt.minY + 29.5))
                    ctx.strokePath()
                    ctx.restoreGState()
                }
                self.drawText(def.0, in: NSRect(x: rt.minX + 4.0, y: rt.minY + 36.0, width: rt.width - 8.0, height: 18.0),
                              size: 11.0, color: fg, align: .center)
                if !isDragging {
                    pushClippedHit(rt, def.1)
                }
            }
            var draggingEntry: (Int, String)?
            for (idx, key) in order.enumerated() {
                if self.termTileDragging && self.termTilePressedKey == key {
                    draggingEntry = (idx, key)
                    continue
                }
                drawOneTile(idx, key, false)
            }
            if let entry = draggingEntry {
                drawOneTile(entry.0, entry.1, true)
            }
            cy += 72.0

            let rChipCard = NSRect(x: ix0, y: cy, width: iw, height: 50.0)
            drawRoundRect(ctx: ctx, rect: rChipCard, radius: 12.0, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            let chips: [(String, HitKind)] = [("Ctrl+C", .chipCtrlC), ("复制", .chipCopy), ("粘贴", .chipPaste), ("全选", .chipSelectAll)]
            let cw = (iw - 20.0 - 18.0) / 4.0
            for (i, ch) in chips.enumerated() {
                let rc = NSRect(x: ix0 + 10.0 + CGFloat(i) * (cw + 6.0), y: cy + 10.0, width: cw, height: 30.0)
                let hov = (hoveredKind == ch.1)
                drawRoundRect(ctx: ctx, rect: rc, radius: 8.0,
                              fill: hov ? pal.chipHoverBg : pal.surfaceElevated,
                              stroke: hov ? pal.textSecondary : pal.hairlineBorder)
                drawText(ch.0, in: rc, size: 11.5, color: pal.textPrimary, align: .center)
                pushClippedHit(rc, ch.1)
            }
            cy += 62.0

            let rNav = NSRect(x: ix0, y: cy, width: iw, height: 92.0)
            drawRoundRect(ctx: ctx, rect: rNav, radius: 12.0, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            let rows: [(CGFloat, CGFloat, HudIconId, String, String, HitKind)] = [
                (cy + 2.0, 44.0, .navDisplay, "显示与外观", "\(formatFontSizePt(prefs.fontSizePt)) · \(scheme.name)", .navDisplay),
                (cy + 47.0, 43.0, .navSecurity, "账户与会话", credLabel, .navSession),
            ]
            for (idx, row) in rows.enumerated() {
                let rr = NSRect(x: ix0 + 4.0, y: row.0, width: iw - 8.0, height: row.1)
                let hov = (hoveredKind == row.5)
                if hov { drawRoundRect(ctx: ctx, rect: rr, radius: 8.0, fill: pal.rowHoverBg) }
                HudVectorIcons.draw(row.2, in: ctx, rect: CGRect(x: ix0 + 13.5, y: row.0 + row.1 * 0.5 - 7.5, width: 15, height: 15),
                                    color: (hov ? pal.textPrimary : pal.textSecondary).cgColor, isFlipped: true)
                drawText(row.3, in: NSRect(x: ix0 + 36.0, y: row.0, width: 126.0, height: row.1), size: 12.5, color: pal.textPrimary)
                drawChevron(ctx: ctx, cx: ix0 + iw - 16.0, cy: row.0 + row.1 * 0.5, color: pal.textMuted)
                if !row.4.isEmpty {
                    drawText(row.4, in: NSRect(x: ix0 + 150.0, y: row.0, width: iw - 178.0, height: row.1),
                             size: 11.5, color: hov ? pal.textPrimary : pal.textSecondary, align: .right)
                }
                if idx == 0 {
                    pal.hairlineBorder.setFill()
                    NSRect(x: ix0 + 12.0, y: cy + 46.0, width: iw - 24.0, height: 1.0).fill()
                }
                pushClippedHit(rr, row.5)
            }

        case .display:
            let rC1 = NSRect(x: ix0, y: cy, width: iw, height: 312.0)
            drawRoundRect(ctx: ctx, rect: rC1, radius: 12.0, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            drawText("字体与光标", in: NSRect(x: ix0 + 12, y: cy + 8, width: iw - 24, height: 18), size: 11.5, color: pal.textSecondary)

            drawText("终端字号", in: NSRect(x: ix0 + 12, y: cy + 28, width: 84, height: 26), size: 12.5, color: pal.textPrimary)
            let rDec = NSRect(x: ix0 + iw - 124, y: cy + 29, width: 30, height: 24)
            let rVal = NSRect(x: ix0 + iw - 92, y: cy + 29, width: 48, height: 24)
            let rInc = NSRect(x: ix0 + iw - 42, y: cy + 29, width: 30, height: 24)
            drawRoundRect(ctx: ctx, rect: rDec, radius: 8, fill: hoveredKind == .fontDec ? pal.chipHoverBg : pal.surfaceElevated,
                          stroke: hoveredKind == .fontDec ? pal.textSecondary : pal.hairlineBorder)
            drawRoundRect(ctx: ctx, rect: rInc, radius: 8, fill: hoveredKind == .fontInc ? pal.chipHoverBg : pal.surfaceElevated,
                          stroke: hoveredKind == .fontInc ? pal.textSecondary : pal.hairlineBorder)
            drawText("A-", in: rDec, size: 11.0, color: pal.textPrimary, align: .center)
            drawText(formatFontSizePt(prefs.fontSizePt), in: rVal, size: 11.5, color: pal.textPrimary, align: .center,
                     fontOverride: NSFont.monospacedDigitSystemFont(ofSize: 11.5, weight: .regular))
            drawText("A+", in: rInc, size: 11.0, color: pal.textPrimary, align: .center)
            pushClippedHit(rDec, .fontDec)
            pushClippedHit(rInc, .fontInc)

            fontSliderRect = NSRect(x: ix0 + 12, y: cy + 56, width: iw - 24, height: 18)
            let thumbR: CGFloat = 7.0
            let trackL = fontSliderRect.minX + thumbR
            let trackR = fontSliderRect.maxX - thumbR
            let sFrac = CGFloat((prefs.fontSizePt - 5.0) / 19.0)
            let trackY = cy + 65.0
            let thumbX = trackL + (trackR - trackL) * sFrac
            drawRoundRect(ctx: ctx, rect: NSRect(x: trackL, y: trackY - 2, width: trackR - trackL, height: 4),
                          radius: 2, fill: pal.appBg, stroke: pal.hairlineBorder)
            if thumbX > trackL + 1 {
                drawRoundRect(ctx: ctx, rect: NSRect(x: trackL, y: trackY - 2, width: thumbX - trackL, height: 4),
                              radius: 2, fill: pal.accentPrimary)
            }
            ctx.saveGState()
            ctx.setFillColor((hoveredKind == .fontSlider ? pal.accentPrimaryHover : pal.accentPrimary).cgColor)
            ctx.fillEllipse(in: CGRect(x: thumbX - thumbR, y: trackY - thumbR, width: thumbR * 2, height: thumbR * 2))
            ctx.restoreGState()
            pushClippedHit(fontSliderRect, .fontSlider)

            // Line height row (0 = auto, step 0.05, click center value to reset)
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12, y: cy + 77, width: iw - 24, height: 1).fill()
            drawText("行高", in: NSRect(x: ix0 + 12, y: cy + 79, width: 84, height: 34), size: 12.5, color: pal.textPrimary)
            let rLhDec = NSRect(x: ix0 + iw - 124, y: cy + 84, width: 30, height: 24)
            let rLhVal = NSRect(x: ix0 + iw - 92, y: cy + 84, width: 48, height: 24)
            let rLhInc = NSRect(x: ix0 + iw - 42, y: cy + 84, width: 30, height: 24)
            drawRoundRect(ctx: ctx, rect: rLhDec, radius: 8, fill: hoveredKind == .lhDec ? pal.chipHoverBg : pal.surfaceElevated,
                          stroke: hoveredKind == .lhDec ? pal.textSecondary : pal.hairlineBorder)
            if hoveredKind == .lhReset && prefs.lineHeight > 0.0 {
                drawRoundRect(ctx: ctx, rect: rLhVal, radius: 6, fill: pal.rowHoverBg)
            }
            drawRoundRect(ctx: ctx, rect: rLhInc, radius: 8, fill: hoveredKind == .lhInc ? pal.chipHoverBg : pal.surfaceElevated,
                          stroke: hoveredKind == .lhInc ? pal.textSecondary : pal.hairlineBorder)
            drawText("−", in: rLhDec, size: 13.0, color: pal.textPrimary, align: .center)
            drawText(formatLineHeight(prefs.lineHeight), in: rLhVal, size: 11.5,
                     color: (hoveredKind == .lhReset && prefs.lineHeight > 0.0) ? pal.accentPrimary : pal.textPrimary,
                     align: .center,
                     fontOverride: prefs.lineHeight > 0.0 ? NSFont.monospacedDigitSystemFont(ofSize: 11.5, weight: .regular) : nil)
            drawText("+", in: rLhInc, size: 13.0, color: pal.textPrimary, align: .center)
            pushClippedHit(rLhDec, .lhDec)
            pushClippedHit(rLhVal, .lhReset)
            pushClippedHit(rLhInc, .lhInc)

            // Cell width row (0 = auto, step 0.02, click center value to reset)
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12, y: cy + 112, width: iw - 24, height: 1).fill()
            drawText("单元格宽度", in: NSRect(x: ix0 + 12, y: cy + 114, width: 96, height: 34), size: 12.5, color: pal.textPrimary)
            let rCwDec = NSRect(x: ix0 + iw - 124, y: cy + 119, width: 30, height: 24)
            let rCwVal = NSRect(x: ix0 + iw - 92, y: cy + 119, width: 48, height: 24)
            let rCwInc = NSRect(x: ix0 + iw - 42, y: cy + 119, width: 30, height: 24)
            drawRoundRect(ctx: ctx, rect: rCwDec, radius: 8, fill: hoveredKind == .cwDec ? pal.chipHoverBg : pal.surfaceElevated,
                          stroke: hoveredKind == .cwDec ? pal.textSecondary : pal.hairlineBorder)
            if hoveredKind == .cwReset && prefs.cellWidth > 0.0 {
                drawRoundRect(ctx: ctx, rect: rCwVal, radius: 6, fill: pal.rowHoverBg)
            }
            drawRoundRect(ctx: ctx, rect: rCwInc, radius: 8, fill: hoveredKind == .cwInc ? pal.chipHoverBg : pal.surfaceElevated,
                          stroke: hoveredKind == .cwInc ? pal.textSecondary : pal.hairlineBorder)
            drawText("−", in: rCwDec, size: 13.0, color: pal.textPrimary, align: .center)
            drawText(formatCellWidth(prefs.cellWidth), in: rCwVal, size: 11.5,
                     color: (hoveredKind == .cwReset && prefs.cellWidth > 0.0) ? pal.accentPrimary : pal.textPrimary,
                     align: .center,
                     fontOverride: prefs.cellWidth > 0.0 ? NSFont.monospacedDigitSystemFont(ofSize: 11.5, weight: .regular) : nil)
            drawText("+", in: rCwInc, size: 13.0, color: pal.textPrimary, align: .center)
            pushClippedHit(rCwDec, .cwDec)
            pushClippedHit(rCwVal, .cwReset)
            pushClippedHit(rCwInc, .cwInc)

            let drawFontNav: (CGFloat, String, String, HitKind) -> Void = { ry, lbl, val, hk in
                let rr = NSRect(x: ix0 + 4, y: ry, width: iw - 8, height: 34)
                let hov = (self.hoveredKind == hk)
                if hov { self.drawRoundRect(ctx: ctx, rect: rr, radius: 8, fill: pal.rowHoverBg) }
                self.drawText(lbl, in: NSRect(x: ix0 + 12, y: ry, width: 84, height: 34), size: 12.5, color: pal.textPrimary)
                self.drawChevron(ctx: ctx, cx: ix0 + iw - 16, cy: ry + 17, color: pal.textMuted)
                self.drawText(val, in: NSRect(x: ix0 + 92, y: ry, width: iw - 120, height: 34),
                              size: 11.5, color: hov ? pal.textPrimary : pal.textSecondary, align: .right)
                pushClippedHit(rr, hk)
            }
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12, y: cy + 147, width: iw - 24, height: 1).fill()
            drawFontNav(cy + 149, "英文字体", prefs.termFontLatin.isEmpty ? "自动 (\(resolvedLatinFamily))" : prefs.termFontLatin, .navFontLatin)
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12, y: cy + 183, width: iw - 24, height: 1).fill()
            drawFontNav(cy + 184, "中文字体", prefs.termFontCjk.isEmpty ? "自动（默认）" : prefs.termFontCjk, .navFontCjk)
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12, y: cy + 218, width: iw - 24, height: 1).fill()

            drawText("光标样式", in: NSRect(x: ix0 + 12, y: cy + 223, width: iw - 24, height: 18), size: 11.5, color: pal.textSecondary)
            let rCS = NSRect(x: ix0 + 12, y: cy + 243, width: iw - 24, height: 30)
            drawRoundRect(ctx: ctx, rect: rCS, radius: 9, fill: pal.appBg, stroke: pal.hairlineBorder)
            let csDefs: [(String, String, HitKind)] = [("bar", "竖线", .cursorBar), ("block", "方块", .cursorBlock), ("underline", "下划线", .cursorUnderline)]
            let sw = (rCS.width - 8) / 3.0
            for (i, cs) in csDefs.enumerated() {
                let act = (prefs.cursorStyle == cs.0)
                let hov = (hoveredKind == cs.2)
                let rb = NSRect(x: rCS.minX + 2 + CGFloat(i) * (sw + 2), y: rCS.minY + 2, width: sw, height: rCS.height - 4)
                if act { drawRoundRect(ctx: ctx, rect: rb, radius: 7, fill: pal.accentPrimary) }
                else if hov { drawRoundRect(ctx: ctx, rect: rb, radius: 7, fill: pal.segHoverBg) }
                drawText(cs.1, in: rb, size: 11.5, weight: act ? .semibold : .regular,
                         color: act ? pal.accentOnPrimary : (hov ? pal.textPrimary : pal.textSecondary), align: .center)
                pushClippedHit(rb, cs.2)
            }

            let rAuto = NSRect(x: ix0 + 4, y: cy + 278, width: iw - 8, height: 30)
            if hoveredKind == .autoCopy { drawRoundRect(ctx: ctx, rect: rAuto, radius: 8, fill: pal.rowHoverBg) }
            drawText("选中文本时复制", in: NSRect(x: ix0 + 12, y: rAuto.minY, width: iw - 60, height: rAuto.height), size: 12.5, color: pal.textPrimary)
            let rSw = NSRect(x: ix0 + iw - 52, y: rAuto.midY - 11, width: 40, height: 22)
            drawRoundRect(ctx: ctx, rect: rSw, radius: 11,
                          fill: prefs.autoCopySelection ? pal.accentPrimary : pal.appBg,
                          stroke: prefs.autoCopySelection ? pal.accentPrimary : pal.borderStrong)
            let knobX = prefs.autoCopySelection ? (rSw.maxX - 18) : (rSw.minX + 4)
            ctx.saveGState()
            ctx.setFillColor((prefs.autoCopySelection ? pal.accentOnPrimary : pal.textSecondary).cgColor)
            ctx.fillEllipse(in: CGRect(x: knobX, y: rSw.midY - 7, width: 14, height: 14))
            ctx.restoreGState()
            pushClippedHit(rAuto, .autoCopy)
            cy += 324.0

            // Card 2: Appearance, 12 presets & contrast boost
            let rC2 = NSRect(x: ix0, y: cy, width: iw, height: 330.0)
            drawRoundRect(ctx: ctx, rect: rC2, radius: 12, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            drawText("终端外观与配色", in: NSRect(x: ix0 + 12, y: cy + 8, width: iw - 24, height: 18), size: 11.5, color: pal.textSecondary)

            let rTO = NSRect(x: ix0 + 12, y: cy + 30, width: iw - 24, height: 30)
            drawRoundRect(ctx: ctx, rect: rTO, radius: 9, fill: pal.appBg, stroke: pal.hairlineBorder)
            let toDefs: [(String, String, HitKind)] = [("follow", "跟随应用", .themeFollow), ("dark", "深色", .themeDark), ("light", "浅色", .themeLight)]
            for (i, to) in toDefs.enumerated() {
                let act = (prefs.themeOverride == to.0)
                let hov = (hoveredKind == to.2)
                let rb = NSRect(x: rTO.minX + 2 + CGFloat(i) * (sw + 2), y: rTO.minY + 2, width: sw, height: rTO.height - 4)
                if act { drawRoundRect(ctx: ctx, rect: rb, radius: 7, fill: pal.accentPrimary) }
                else if hov { drawRoundRect(ctx: ctx, rect: rb, radius: 7, fill: pal.segHoverBg) }
                drawText(to.1, in: rb, size: 11.5, weight: act ? .semibold : .regular,
                         color: act ? pal.accentOnPrimary : (hov ? pal.textPrimary : pal.textSecondary), align: .center)
                pushClippedHit(rb, to.2)
            }

            let gy = cy + 68.0
            let chipW = (iw - 24.0 - 6.0) * 0.5
            let all = TermColorScheme.all()
            for (i, sc) in all.enumerated() {
                let col = i % 2
                let row = i / 2
                let sx = ix0 + 12.0 + CGFloat(col) * (chipW + 6.0)
                let sy = gy + CGFloat(row) * 28.0
                let sel = (sc.id == scheme.id)
                let rc = NSRect(x: sx, y: sy, width: chipW, height: 24.0)
                drawRoundRect(ctx: ctx, rect: rc, radius: 8,
                              fill: sel ? pal.accentPrimary : pal.appBg,
                              stroke: sel ? pal.accentPrimary : pal.hairlineBorder)
                let mini = NSRect(x: sx + 6, y: sy + 6, width: 22, height: 12)
                drawRoundRect(ctx: ctx, rect: mini, radius: 4, fill: nsColor(rgb: sc.bg),
                              stroke: (sel ? pal.accentOnPrimary : nsColor(rgb: 0x808080)).withAlphaComponent(sel ? 0.35 : 0.45),
                              lineWidth: 0.8)
                let dots: [UInt32] = [sc.fg, sc.ansi.count > 4 ? sc.ansi[4] : sc.fg, sc.ansi.count > 2 ? sc.ansi[2] : sc.fg]
                for (d, rgb) in dots.enumerated() {
                    ctx.saveGState()
                    ctx.setFillColor(nsColor(rgb: rgb).cgColor)
                    ctx.fillEllipse(in: CGRect(x: mini.minX + 3.0 + CGFloat(d) * 6.0, y: sy + 9.9, width: 4.2, height: 4.2))
                    ctx.restoreGState()
                }
                drawText(sc.name, in: NSRect(x: sx + 33, y: sy, width: chipW - 38, height: 24),
                         size: 10.5, color: sel ? pal.accentOnPrimary : pal.textSecondary)
                pushClippedHit(rc, .schemeChip(sc.id))
            }

            let cby = cy + 240.0
            ctx.saveGState()
            ctx.setFillColor(pal.hairlineBorder.cgColor)
            ctx.fill(CGRect(x: ix0 + 12.0, y: cby, width: iw - 24.0, height: 1.0))
            ctx.restoreGState()
            drawText("对比度增强", in: NSRect(x: ix0 + 12, y: cby + 8, width: iw - 24, height: 18), size: 11.5, color: pal.textSecondary)
            let rCB = NSRect(x: ix0 + 12, y: cby + 30, width: iw - 24, height: 30)
            drawRoundRect(ctx: ctx, rect: rCB, radius: 9, fill: pal.appBg, stroke: pal.hairlineBorder)
            let cbDefs: [(String, String, HitKind)] = [("off", "关闭", .contrastOff), ("balanced", "适中", .contrastBalanced), ("high", "强", .contrastHigh)]
            for (i, cb) in cbDefs.enumerated() {
                let act = (prefs.contrastBoost == cb.0)
                let hov = (hoveredKind == cb.2)
                let rb = NSRect(x: rCB.minX + 2 + CGFloat(i) * (sw + 2), y: rCB.minY + 2, width: sw, height: rCB.height - 4)
                if act { drawRoundRect(ctx: ctx, rect: rb, radius: 7, fill: pal.accentPrimary) }
                else if hov { drawRoundRect(ctx: ctx, rect: rb, radius: 7, fill: pal.segHoverBg) }
                drawText(cb.1, in: rb, size: 11.5, weight: act ? .semibold : .regular,
                         color: act ? pal.accentOnPrimary : (hov ? pal.textPrimary : pal.textSecondary), align: .center)
                pushClippedHit(rb, cb.2)
            }
            drawText("适中 3.0:1，强 4.5:1",
                     in: NSRect(x: ix0 + 12, y: cby + 65, width: iw - 24, height: 19), size: 10.5, color: pal.textMuted)

        case .session:
            let rS1 = NSRect(x: ix0, y: cy, width: iw, height: 102.0)
            drawRoundRect(ctx: ctx, rect: rS1, radius: 12, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            let hostOsLabel = isDarwinHost ? "macOS" : (isLinuxHost ? "Linux" : "Windows")
            drawText("\(hostOsLabel) 登录凭证与账号",
                     in: NSRect(x: ix0 + 12, y: cy + 8, width: iw - 24, height: 18), size: 11.5, color: pal.textSecondary)
            let drawSessRow: (CGFloat, CGFloat, String, String, HitKind) -> Void = { ry, rh, lbl, val, hk in
                let rr = NSRect(x: ix0 + 4, y: ry, width: iw - 8, height: rh)
                let hov = (self.hoveredKind == hk)
                if hov { self.drawRoundRect(ctx: ctx, rect: rr, radius: 8, fill: pal.rowHoverBg) }
                self.drawText(lbl, in: NSRect(x: ix0 + 12, y: ry, width: iw - 104, height: rh), size: 12.5, color: pal.textPrimary)
                self.drawChevron(ctx: ctx, cx: ix0 + iw - 16, cy: ry + rh * 0.5, color: pal.textMuted)
                self.drawText(val, in: NSRect(x: ix0 + 140, y: ry, width: iw - 168, height: rh),
                              size: 11.5, color: hov ? pal.textPrimary : pal.textSecondary, align: .right)
                pushClippedHit(rr, hk)
            }
            drawSessRow(cy + 28, 34, "管理加密登录凭证", credLabel.isEmpty ? "未配置" : credLabel, .credManage)
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12, y: cy + 63, width: iw - 24, height: 1).fill()
            drawSessRow(cy + 65, 34, "使用指定 \(hostOsLabel) 账号新建", "新建标签", .forceLogon)
            cy += 114.0

            let rS2 = NSRect(x: ix0, y: cy, width: iw, height: 96.0)
            drawRoundRect(ctx: ctx, rect: rS2, radius: 12, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            drawText("终端会话管理", in: NSRect(x: ix0 + 12, y: cy + 8, width: iw - 24, height: 18), size: 11.5, color: pal.textSecondary)
            drawSessRow(cy + 28, 32, "同步并恢复后台终端会话", "立即检查", .sessionSync)
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12, y: cy + 61, width: iw - 24, height: 1).fill()
            drawText("关闭窗口时后台进程继续运行；点击标签 × 才会结束。",
                     in: NSRect(x: ix0 + 12, y: cy + 65, width: iw - 24, height: 27), size: 10.5, color: pal.textMuted)

        case .fontLatin, .fontCjk:
            let isLatin = (panelPage == .fontLatin)
            let selected = isLatin ? prefs.termFontLatin : prefs.termFontCjk
            let rowH: CGFloat = 36.0
            if filteredFonts.isEmpty {
                let rEmpty = NSRect(x: ix0, y: cy, width: iw, height: 68.0)
                drawRoundRect(ctx: ctx, rect: rEmpty, radius: 12, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
                drawText("未找到匹配的字体", in: rEmpty, size: 12.0, color: pal.textMuted, align: .center)
            } else {
                let listH = max(rowH, CGFloat(filteredFonts.count) * rowH + 8.0)
                let rList = NSRect(x: ix0, y: cy, width: iw, height: listH)
                drawRoundRect(ctx: ctx, rect: rList, radius: 12, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
                var ry = cy + 4.0
                for (i, fi) in filteredFonts.enumerated() {
                    if ry + rowH >= bodyTop - 4 && ry <= bodyBottom + 4 {
                        let sel = (fi.family == selected)
                        let rr = NSRect(x: ix0 + 4, y: ry + 2, width: iw - 8, height: rowH - 4)
                        if sel {
                            drawRoundRect(ctx: ctx, rect: rr, radius: 8, fill: pal.accentPrimary)
                        }
                        let fg = sel ? pal.accentOnPrimary : pal.textPrimary
                        let trailPad: CGFloat = sel ? 34.0 : (isLatin && fi.isMono && !fi.family.isEmpty ? 48.0 : 14.0)
                        let previewFont: NSFont? = fi.family.isEmpty ? nil : (NSFont(name: fi.family, size: 12.5)
                            ?? NSFont(descriptor: NSFontDescriptor(fontAttributes: [.family: fi.family]), size: 12.5))
                        drawText(fi.displayName, in: NSRect(x: ix0 + 14, y: ry + 2, width: max(40, iw - 14 - trailPad), height: rowH - 4),
                                 size: 12.5, color: fg, fontOverride: previewFont)
                        if sel {
                            drawText("✓", in: NSRect(x: ix0 + iw - 30, y: ry, width: 18, height: rowH),
                                     size: 12.5, weight: .semibold, color: pal.accentOnPrimary, align: .center)
                        } else if isLatin && fi.isMono && !fi.family.isEmpty {
                            drawText("等宽", in: NSRect(x: ix0 + iw - 46, y: ry, width: 34, height: rowH),
                                     size: 10.5, color: pal.textMuted, align: .right)
                        }
                        if i + 1 < filteredFonts.count && !sel && filteredFonts[i + 1].family != selected {
                            pal.hairlineBorder.withAlphaComponent(0.7).setFill()
                            NSRect(x: ix0 + 12, y: ry + rowH, width: iw - 24, height: 1).fill()
                        }
                        pushClippedHit(rr, isLatin ? .fontItemLatin(fi.family) : .fontItemCjk(fi.family))
                    }
                    ry += rowH
                }
            }
        }

        ctx.restoreGState()

        // Interactive draggable panel scrollbar
        if panelMaxScrollY > 0.5 {
            panelScrollTrackRect = NSRect(x: panel.maxX - 12.0, y: bodyTop + 2.0, width: 11.0, height: max(1.0, bodyH - 4.0))
            let totalH = bodyH + panelMaxScrollY
            let thumbH = min(panelScrollTrackRect.height, max(28.0, panelScrollTrackRect.height * (bodyH / totalH)))
            let maxTravel = max(1.0, panelScrollTrackRect.height - thumbH)
            let thumbY = panelScrollTrackRect.minY + maxTravel * (scrollY / panelMaxScrollY)
            panelScrollThumbRect = NSRect(x: panelScrollTrackRect.minX, y: thumbY, width: 11.0, height: thumbH)

            let sbActive = panelScrollDragging || (hoveredKind == .scrollbar)
            if sbActive {
                drawRoundRect(ctx: ctx, rect: NSRect(x: panel.maxX - 7.5, y: panelScrollTrackRect.minY,
                                                     width: 5.0, height: panelScrollTrackRect.height),
                              radius: 2.5, fill: pal.hairlineBorder.withAlphaComponent(0.35))
            }
            let thumbW: CGFloat = sbActive ? 5.0 : 3.0
            let thumbR = panel.maxX - (sbActive ? 2.5 : 3.5)
            let thumbCol = panelScrollDragging ? pal.accentPrimary : (sbActive ? pal.textSecondary : pal.borderStrong)
            drawRoundRect(ctx: ctx, rect: NSRect(x: thumbR - thumbW, y: thumbY, width: thumbW, height: thumbH),
                          radius: thumbW * 0.5, fill: thumbCol.withAlphaComponent(sbActive ? 1.0 : 0.85))
            hits.append(HitItem(rect: panelScrollTrackRect, kind: .scrollbar))
        }
    }
}
