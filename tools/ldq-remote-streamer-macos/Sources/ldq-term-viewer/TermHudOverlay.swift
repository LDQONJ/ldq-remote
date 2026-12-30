import AppKit
import CoreText
import Foundation
import LdqStreamerCore

enum TermPanelPage {
    case home
    case display
    case notify
    case network
    case session
    case fontLatin
    case fontCjk
}

struct TermNetRoute {
    var kind = ""
    var label = ""
    var nodeName = ""
    var addr = ""
    var reachable = false
    var relayDisabled = false
    var rttMs = 0.0
    var lossPct = 0.0
    var current = false
}

struct TermNetRelayEntry {
    var id = ""
    var name = ""
    var addr = ""
}

struct TermNetState {
    var connected = false
    var transportMode = "P2P_FIRST"
    var autoSwitchRelay = true
    var hasTunnelToken = false
    var tunnelServer = ""
    var relayPoolIds: [String] = []
    var relayPool: [TermNetRelayEntry] = []
    var modeLabel = "未连接"
    var activeRoute = ""
    var activeAddr = ""
    var rttMs = -1.0
    var minRttMs = -1.0
    var jitterMs = 0.0
    var lossPct = 0.0
    var rxBytesPerSec: UInt64 = 0
    var txBytesPerSec: UInt64 = 0
    var totalRxBytes: UInt64 = 0
    var totalTxBytes: UInt64 = 0
    var startedAtMs: Int64 = 0
    var relayDisabled = false
    var notice = ""
    var error = ""
    var routes: [TermNetRoute] = []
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
    func hudDidRequestSwitchRoute(kind: String, addr: String)
    func hudDidRequestReconnectTunnel()
    func hudDidRequestApplyNetworkConfig(transportMode: String?, autoSwitchRelay: Bool?, relayPoolIds: [String]?, reconnectNow: Bool)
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
    private var panelIsLight = false
    private var deviceName = "远程终端"
    private var routeBadge = ""
    private var tunnelConnected = false
    private var tabCount = 0
    private var gridCols = 80
    private var gridRows = 24
    private var credLabel = ""
    private var isDarwinHost = false
    private var isLinuxHost = false
    private var localMode = false
    private var netState = TermNetState()
    private var netProtoExpanded = false
    private var netDraftDirty = false
    private var netDraftMode = "P2P_FIRST"
    private var netDraftPoolIds: [String] = []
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
        case navDisplay, navNotify, navNetwork, navSession
        case notifyEnabled, notifyAttention, notifyDesktop, notifyTabBadge, notifySound, notifyOnBell
        case netQuickSwitch(String), netReconnect, netRouteRow(String, String)
        case netToggleProto, netModeP2P, netModeRelay, netToggleAutoSwitch
        case netRelayChip(String), netApply, netCancel
        case fontDec, fontInc, fontSlider, lhDec, lhInc, lhReset, cwDec, cwInc, cwReset
        case navFontLatin, navFontCjk, searchClear
        case fontItemLatin(String), fontItemCjk(String)
        case cursorBar, cursorBlock, cursorUnderline, autoCopy, inlineSuggest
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

    func updateState(prefs: TermPrefs, scheme: TermColorScheme, panelIsLight: Bool = false, deviceName: String,
                     routeBadge: String, tunnelConnected: Bool, tabCount: Int,
                     gridCols: Int, gridRows: Int, credLabel: String,
                     isDarwinHost: Bool, isLinuxHost: Bool = false, localMode: Bool = false,
                     netState: TermNetState = TermNetState(),
                     resolvedLatinFamily: String) {
        self.prefs = prefs
        self.scheme = scheme
        self.panelIsLight = panelIsLight
        self.deviceName = deviceName
        self.routeBadge = routeBadge
        self.tunnelConnected = tunnelConnected
        self.tabCount = tabCount
        self.gridCols = gridCols
        self.gridRows = gridRows
        self.credLabel = credLabel
        self.isDarwinHost = isDarwinHost
        self.isLinuxHost = isLinuxHost
        self.localMode = localMode
        self.netState = netState
        if !netDraftDirty {
            self.netDraftMode = netState.transportMode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST"
            self.netDraftPoolIds = netState.relayPoolIds
        }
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
        case .home: wantH = localMode ? 351.0 : 395.0
        case .display: wantH = 615.0
        case .notify: wantH = 470.0
        case .network: wantH = 540.0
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
        let pal = TermHudPalette.forTheme(isLight: panelIsLight)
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
        case .navNotify:
            setPanelPage(.notify)
        case .notifyEnabled:
            updatePrefs { $0.notifyEnabled.toggle() }
        case .notifyAttention:
            updatePrefs { $0.notifyAttention.toggle() }
        case .notifyDesktop:
            updatePrefs { $0.notifyDesktop.toggle() }
        case .notifyTabBadge:
            updatePrefs { $0.notifyTabBadge.toggle() }
        case .notifySound:
            updatePrefs { $0.notifySound.toggle() }
        case .notifyOnBell:
            updatePrefs { $0.notifyOnBell.toggle() }
        case .navNetwork:
            netDraftDirty = false
            netDraftMode = netState.transportMode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST"
            netDraftPoolIds = netState.relayPoolIds
            setPanelPage(.network)
        case .navSession:
            setPanelPage(.session)
        case .netQuickSwitch(let kind):
            delegate?.hudDidRequestSwitchRoute(kind: kind, addr: "")
        case .netReconnect:
            delegate?.hudDidRequestReconnectTunnel()
        case .netRouteRow(let kind, let addr):
            delegate?.hudDidRequestSwitchRoute(kind: kind, addr: addr)
        case .netToggleProto:
            netProtoExpanded.toggle()
            needsDisplay = true
        case .netModeP2P:
            netDraftMode = "P2P_FIRST"
            netDraftDirty = true
            needsDisplay = true
        case .netModeRelay:
            netDraftMode = "RELAY_ONLY"
            netDraftDirty = true
            needsDisplay = true
        case .netToggleAutoSwitch:
            let nextVal = !netState.autoSwitchRelay
            netState.autoSwitchRelay = nextVal
            delegate?.hudDidRequestApplyNetworkConfig(transportMode: nil, autoSwitchRelay: nextVal, relayPoolIds: nil, reconnectNow: false)
            needsDisplay = true
        case .netRelayChip(let id):
            if let idx = netDraftPoolIds.firstIndex(of: id) {
                netDraftPoolIds.remove(at: idx)
            } else {
                netDraftPoolIds.append(id)
            }
            netDraftDirty = true
            needsDisplay = true
        case .netCancel:
            netDraftDirty = false
            netDraftMode = netState.transportMode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST"
            netDraftPoolIds = netState.relayPoolIds
            needsDisplay = true
        case .netApply:
            delegate?.hudDidRequestApplyNetworkConfig(transportMode: netDraftMode, autoSwitchRelay: nil, relayPoolIds: netDraftPoolIds, reconnectNow: true)
            netDraftDirty = false
            needsDisplay = true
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
        case .inlineSuggest:
            updatePrefs { $0.inlineSuggestEnabled.toggle() }
        case .themeFollow:
            updatePrefs { $0.themeOverride = "follow"; $0.colorSchemeId = "auto" }
        case .themeDark:
            updatePrefs { prefs in
                let cur = TermColorScheme.all().first(where: { $0.id == prefs.colorSchemeId })
                prefs.themeOverride = "dark"
                if cur == nil || cur?.isLight == true { prefs.colorSchemeId = "auto" }
            }
        case .themeLight:
            updatePrefs { prefs in
                let cur = TermColorScheme.all().first(where: { $0.id == prefs.colorSchemeId })
                prefs.themeOverride = "light"
                if cur == nil || cur?.isLight == false { prefs.colorSchemeId = "auto" }
            }
        case .contrastOff:
            updatePrefs { $0.contrastBoost = "off" }
        case .contrastBalanced:
            updatePrefs { $0.contrastBoost = "balanced" }
        case .contrastHigh:
            updatePrefs { $0.contrastBoost = "high" }
        case let .schemeChip(sid):
            updatePrefs { prefs in
                prefs.colorSchemeId = sid
                if let sc = TermColorScheme.all().first(where: { $0.id == sid }) {
                    prefs.themeOverride = sc.isLight ? "light" : "dark"
                }
            }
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

    private func drawChevron(ctx: CGContext, cx: CGFloat, cy: CGFloat, color: NSColor, left: Bool = false, down: Bool = false) {
        ctx.saveGState()
        ctx.setStrokeColor(color.cgColor)
        ctx.setLineWidth(1.35)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)
        if down {
            ctx.move(to: CGPoint(x: cx - 4.0, y: cy - 2.0))
            ctx.addLine(to: CGPoint(x: cx, y: cy + 2.0))
            ctx.addLine(to: CGPoint(x: cx + 4.0, y: cy - 2.0))
        } else {
            let dir: CGFloat = left ? -1.0 : 1.0
            ctx.move(to: CGPoint(x: cx - 2.0 * dir, y: cy - 4.0))
            ctx.addLine(to: CGPoint(x: cx + 2.0 * dir, y: cy))
            ctx.addLine(to: CGPoint(x: cx - 2.0 * dir, y: cy + 4.0))
        }
        ctx.strokePath()
        ctx.restoreGState()
    }

    private func drawPanel(ctx: CGContext) {
        let pal = TermHudPalette.forTheme(isLight: panelIsLight)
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
            case .notify: title = "通知提醒"
            case .network: title = "网络与线路"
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
        if panelPage == .network {
            var h: CGFloat = 12.0 + 34.0 + 12.0
            if !netState.notice.isEmpty { h += 38.0 }
            h += 22.0 + 3.0 * 62.0 + 2.0 * 8.0 + 12.0
            let rCnt = min(netState.routes.count, 8)
            if rCnt > 0 { h += 34.0 + CGFloat(rCnt) * 34.0 + 14.0 }
            h += 46.0 + 12.0
            if netProtoExpanded {
                h += 12.0 + 34.0 + 10.0
                if netDraftMode != "RELAY_ONLY" { h += 46.0 }
                if !netState.relayPool.isEmpty {
                    h += 36.0
                    let rowW = iw - 24.0
                    var cx: CGFloat = 0.0
                    var lines = 1
                    for rp in netState.relayPool {
                        let lbl = rp.name.isEmpty ? rp.addr : rp.name
                        let cw = min(rowW, max(58.0, CGFloat(lbl.count) * 11.0 + 28.0))
                        if cx > 0.0 && cx + cw > rowW { lines += 1; cx = 0.0 }
                        cx += cw + 6.0
                    }
                    h += CGFloat(lines) * 32.0 + 8.0
                }
                if netDraftDirty { h += 46.0 }
                h += 12.0
            }
            panelMaxScrollY = max(0.0, h - bodyH)
            scrollY = min(panelMaxScrollY, max(0.0, panelScrollY))
        } else if panelPage == .display || panelPage == .notify || isFontPage {
            let contentH: CGFloat
            if panelPage == .display {
                contentH = 720.0
            } else if panelPage == .notify {
                contentH = 420.0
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
                                       fill: NSColor.black.withAlphaComponent(self.panelIsLight ? 0.16 : 0.36), stroke: nil)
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

            let rNav = NSRect(x: ix0, y: cy, width: iw, height: localMode ? 137.0 : 181.0)
            drawRoundRect(ctx: ctx, rect: rNav, radius: 12.0, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            let netVal = routeBadge.isEmpty ? (tunnelConnected ? "已连接" : "未连接") : routeBadge
            let notifyVal: String
            if !prefs.notifyEnabled {
                notifyVal = "已关闭"
            } else if prefs.notifyAttention && prefs.notifyDesktop {
                notifyVal = "已开启"
            } else if prefs.notifyDesktop {
                notifyVal = "桌面通知"
            } else if prefs.notifyAttention {
                notifyVal = "Dock 提醒"
            } else if prefs.notifyTabBadge {
                notifyVal = "标签标记"
            } else if prefs.notifySound {
                notifyVal = "提示音"
            } else {
                notifyVal = "已开启"
            }
            let rows: [(CGFloat, CGFloat, HudIconId, String, String, HitKind)] = localMode
                ? [
                    (cy + 2.0, 44.0, .navDisplay, "显示与外观", "\(formatFontSizePt(prefs.fontSizePt)) · \(scheme.name)", .navDisplay),
                    (cy + 47.0, 44.0, .navNotify, "通知提醒", notifyVal, .navNotify),
                    (cy + 92.0, 43.0, .navSecurity, "账户与会话", credLabel, .navSession),
                ]
                : [
                    (cy + 2.0, 44.0, .navDisplay, "显示与外观", "\(formatFontSizePt(prefs.fontSizePt)) · \(scheme.name)", .navDisplay),
                    (cy + 47.0, 44.0, .navNotify, "通知提醒", notifyVal, .navNotify),
                    (cy + 92.0, 44.0, .navNetwork, "网络与线路", netVal, .navNetwork),
                    (cy + 137.0, 42.0, .navSecurity, "账户与会话", credLabel, .navSession),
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
                if idx + 1 < rows.count {
                    pal.hairlineBorder.setFill()
                    NSRect(x: ix0 + 12.0, y: row.0 + row.1, width: iw - 24.0, height: 1.0).fill()
                }
                pushClippedHit(rr, row.5)
            }

        case .notify:
            let drawToggleRow: (CGFloat, CGFloat, String, String, Bool, Bool, HitKind) -> Void = { ry, rh, title, sub, val, enabled, hk in
                let rr = NSRect(x: ix0 + 4.0, y: ry, width: iw - 8.0, height: rh)
                let hov = enabled && (self.hoveredKind == hk)
                if hov { self.drawRoundRect(ctx: ctx, rect: rr, radius: 8.0, fill: pal.rowHoverBg) }
                let alpha: CGFloat = enabled ? 1.0 : 0.45
                self.drawText(title, in: NSRect(x: ix0 + 12.0, y: ry + 5.0, width: iw - 72.0, height: 19.0),
                              size: 12.5, color: pal.textPrimary.withAlphaComponent(alpha))
                self.drawText(sub, in: NSRect(x: ix0 + 12.0, y: ry + 24.0, width: iw - 72.0, height: rh - 28.0),
                              size: 10.5, color: pal.textMuted.withAlphaComponent(alpha))
                let rSw = NSRect(x: ix0 + iw - 52.0, y: rr.midY - 11.0, width: 40.0, height: 22.0)
                self.drawRoundRect(ctx: ctx, rect: rSw, radius: 11.0,
                                   fill: (val ? pal.accentPrimary : pal.appBg).withAlphaComponent(alpha),
                                   stroke: (val ? pal.accentPrimary : pal.borderStrong).withAlphaComponent(alpha))
                let knobX = val ? (rSw.maxX - 18.0) : (rSw.minX + 4.0)
                ctx.saveGState()
                ctx.setFillColor((val ? pal.accentOnPrimary : pal.textSecondary).withAlphaComponent(alpha).cgColor)
                ctx.fillEllipse(in: CGRect(x: knobX, y: rSw.midY - 7.0, width: 14.0, height: 14.0))
                ctx.restoreGState()
                if enabled { pushClippedHit(rr, hk) }
            }

            let rN1 = NSRect(x: ix0, y: cy, width: iw, height: 54.0)
            drawRoundRect(ctx: ctx, rect: rN1, radius: 12.0, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            drawToggleRow(cy + 4.0, 46.0, "终端通知提醒", "接收终端程序的进度与完成提醒", prefs.notifyEnabled, true, .notifyEnabled)
            cy += 66.0

            let rN2 = NSRect(x: ix0, y: cy, width: iw, height: 294.0)
            drawRoundRect(ctx: ctx, rect: rN2, radius: 12.0, fill: pal.surfaceSubtle, stroke: pal.hairlineBorder)
            let en = prefs.notifyEnabled
            let secAlpha: CGFloat = en ? 1.0 : 0.45
            drawText("提醒方式", in: NSRect(x: ix0 + 12.0, y: cy + 8.0, width: iw - 24.0, height: 16.0),
                     size: 11.5, color: pal.textSecondary.withAlphaComponent(secAlpha))
            var ry = cy + 26.0
            drawToggleRow(ry, 44.0, "Dock 图标弹跳", "窗口未聚焦时弹跳 Dock 图标提醒", prefs.notifyAttention, en, .notifyAttention)
            ry += 45.0
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12.0, y: ry, width: iw - 24.0, height: 1.0).fill()
            ry += 2.0
            drawToggleRow(ry, 44.0, "系统桌面通知", "后台通知弹窗，点击直达对应标签", prefs.notifyDesktop, en, .notifyDesktop)
            ry += 45.0
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12.0, y: ry, width: iw - 24.0, height: 1.0).fill()
            ry += 2.0
            drawToggleRow(ry, 44.0, "标签页未读标记", "在非当前标签页显示未读提醒圆点", prefs.notifyTabBadge, en, .notifyTabBadge)
            ry += 45.0
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12.0, y: ry, width: iw - 24.0, height: 1.0).fill()
            ry += 2.0
            drawToggleRow(ry, 44.0, "通知提示音", "后台收到提醒时播放系统提示音", prefs.notifySound, en, .notifySound)
            ry += 46.0
            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12.0, y: ry, width: iw - 24.0, height: 1.0).fill()
            ry += 4.0
            drawText("触发来源", in: NSRect(x: ix0 + 12.0, y: ry, width: iw - 24.0, height: 16.0),
                     size: 11.5, color: pal.textSecondary.withAlphaComponent(secAlpha))
            ry += 18.0
            drawToggleRow(ry, 44.0, "响应 BEL 响铃", "兼容 \\a 响铃提醒（仅 Dock 与标签）", prefs.notifyOnBell, en, .notifyOnBell)
            cy += 304.0

            drawText("支持 BEL、OSC 9、OSC 99、OSC 777 终端通知协议",
                     in: NSRect(x: ix0 + 4.0, y: cy, width: iw - 8.0, height: 16.0), size: 10.5, color: pal.textMuted)
            drawText("重连回放历史输出不会误触提醒",
                     in: NSRect(x: ix0 + 4.0, y: cy + 15.0, width: iw - 8.0, height: 16.0), size: 10.5, color: pal.textMuted)

        case .network:
            let fmtBytes: (UInt64) -> String = { b in
                if b >= 1_073_741_824 { return String(format: "%.2f GB", Double(b) / 1_073_741_824.0) }
                if b >= 1_048_576 { return String(format: "%.2f MB", Double(b) / 1_048_576.0) }
                if b >= 1024 { return String(format: "%.1f KB", Double(b) / 1024.0) }
                return "\(b) B"
            }
            let fmtRate: (UInt64) -> String = { bps in
                let bits = Double(bps) * 8.0
                if bits >= 1e6 { return String(format: "%.2f Mbps", bits / 1e6) }
                if bits >= 1e3 { return String(format: "%.1f Kbps", bits / 1e3) }
                return String(format: "%.0f bps", bits)
            }
            let fmtElapsed: (Int64) -> String = { startMs in
                guard startMs > 0 else { return "00:00" }
                let sec = max(0, (Int64(Date().timeIntervalSince1970 * 1000.0) - startMs) / 1000)
                if sec >= 3600 { return String(format: "%lld:%02lld:%02lld", sec / 3600, (sec % 3600) / 60, sec % 60) }
                return String(format: "%02lld:%02lld", sec / 60, sec % 60)
            }
            let isRelayActive = netState.activeRoute.lowercased().contains("relay") ||
                (netState.activeRoute.isEmpty && netState.transportMode == "RELAY_ONLY")
            let quickLbl = isRelayActive
                ? (netState.transportMode == "P2P_FIRST" ? "切回 P2P" : "切至 P2P")
                : "切至中继"
            let actGap: CGFloat = 8.0
            let halfW = (iw - actGap) * 0.5
            let rQuick = NSRect(x: ix0, y: cy, width: halfW, height: 32.0)
            let rRecon = NSRect(x: ix0 + halfW + actGap, y: cy, width: halfW, height: 32.0)
            let drawBtn: (NSRect, String, HitKind) -> Void = { r, lbl, hk in
                let hov = (self.hoveredKind == hk)
                self.drawRoundRect(ctx: ctx, rect: r, radius: 9.0,
                                   fill: hov ? pal.chipHoverBg : pal.surfaceElevated,
                                   stroke: hov ? pal.textSecondary : pal.hairlineBorder)
                self.drawText(lbl, in: r, size: 12.0, weight: .medium, color: pal.textPrimary, align: .center)
                pushClippedHit(r, hk)
            }
            drawBtn(rQuick, quickLbl, .netQuickSwitch(isRelayActive ? "p2p" : "relay-v4"))
            drawBtn(rRecon, "重新连接", .netReconnect)
            cy += 42.0

            if !netState.notice.isEmpty {
                let rBanner = NSRect(x: ix0, y: cy, width: iw, height: 30.0)
                drawRoundRect(ctx: ctx, rect: rBanner, radius: 8.0,
                              fill: pal.statusWarning.withAlphaComponent(0.14),
                              stroke: pal.statusWarning.withAlphaComponent(0.45))
                drawText(netState.notice, in: rBanner.insetBy(dx: 8, dy: 0), size: 11.0, color: pal.statusWarning)
                cy += 38.0
            }

            drawText("实时连接状态", in: NSRect(x: ix0 + 2, y: cy, width: iw, height: 18), size: 11.5, weight: .medium, color: pal.textSecondary)
            cy += 22.0
            let rttStr = netState.rttMs >= 0 ? String(format: "%.1f ms", netState.rttMs) : "--"
            let minRttStr = netState.minRttMs >= 0 ? String(format: "最小 %.1f ms", netState.minRttMs) : "最小 --"
            let jlStr = netState.rttMs >= 0
                ? String(format: "%.2f%% · ±%.1f ms", netState.lossPct, netState.jitterMs)
                : String(format: "%.2f%% · --", netState.lossPct)
            let fmtRouteAddr: (String) -> String = { raw in
                let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
                if s.isEmpty { return "" }
                if s.hasPrefix("["), let closeIdx = s.firstIndex(of: "]"), closeIdx > s.index(after: s.startIndex) {
                    return String(s[s.index(after: s.startIndex)..<closeIdx])
                }
                if let first = s.firstIndex(of: ":"), let last = s.lastIndex(of: ":"), first == last,
                   first > s.startIndex, s.index(after: first) < s.endIndex {
                    let port = s[s.index(after: first)...]
                    if port.allSatisfy({ $0 >= "0" && $0 <= "9" }) {
                        return String(s[..<first])
                    }
                }
                return s
            }
            let fmtRouteNode: (TermNetRoute) -> String = { rt in
                let clean = rt.nodeName.trimmingCharacters(in: .whitespacesAndNewlines)
                return clean.isEmpty ? fmtRouteAddr(rt.addr) : clean
            }
            let modeDisp = netState.modeLabel.isEmpty ? (tunnelConnected ? "已连接" : "未连接") : netState.modeLabel
            let activeClean = fmtRouteAddr(netState.activeAddr)
            let peerDet = activeClean.isEmpty ? modeDisp : activeClean
            let tiles: [(String, String, String, NSColor)] = [
                ("网络延迟", rttStr, minRttStr, netState.rttMs > 150 ? pal.statusDanger : pal.textPrimary),
                ("抖动丢包", jlStr, isRelayActive ? "中继通道" : "直连通道", netState.lossPct > 3 ? pal.statusDanger : pal.textPrimary),
                ("实时下载", fmtRate(netState.rxBytesPerSec), "累计 \(fmtBytes(netState.totalRxBytes))", pal.textPrimary),
                ("实时上行", fmtRate(netState.txBytesPerSec), "累计 \(fmtBytes(netState.totalTxBytes))", pal.textPrimary),
                ("终端参数", "\(gridCols)×\(gridRows)", "\(tabCount) 个标签", pal.textPrimary),
                ("连接信息", "\(fmtElapsed(netState.startedAtMs)) · \(modeDisp)", peerDet, pal.textPrimary),
            ]
            let tGap: CGFloat = 8.0
            let tW = (iw - tGap) * 0.5
            let tH: CGFloat = 62.0
            let monoValFont = NSFont.monospacedDigitSystemFont(ofSize: 14.0, weight: .semibold)
            for (i, t) in tiles.enumerated() {
                let r = i / 2, c = i % 2
                let tx = ix0 + CGFloat(c) * (tW + tGap)
                let ty = cy + CGFloat(r) * (tH + tGap)
                let rt = NSRect(x: tx, y: ty, width: tW, height: tH)
                drawRoundRect(ctx: ctx, rect: rt, radius: 10.0, fill: pal.surfaceElevated, stroke: pal.hairlineBorder)
                drawText(t.0, in: NSRect(x: tx + 10, y: ty + 6, width: tW - 20, height: 15), size: 11.0, color: pal.textMuted)
                let valAttrs: [NSAttributedString.Key: Any] = [.font: monoValFont, .foregroundColor: t.3]
                let nsVal = t.1 as NSString
                let vSz = nsVal.size(withAttributes: valAttrs)
                nsVal.draw(in: NSRect(x: tx + 10, y: ty + 22 + (20 - vSz.height) * 0.5, width: tW - 20, height: vSz.height + 1), withAttributes: valAttrs)
                drawText(t.2, in: NSRect(x: tx + 10, y: ty + 42, width: tW - 20, height: 15), size: 11.0, color: pal.textSecondary)
            }
            cy += 3.0 * tH + 2.0 * tGap + 12.0

            let routes = Array(netState.routes.prefix(8))
            if !routes.isEmpty {
                let reachCnt = routes.filter(\.reachable).count
                let rcH = 34.0 + CGFloat(routes.count) * 34.0 + 4.0
                let rCard = NSRect(x: ix0, y: cy, width: iw, height: rcH)
                drawRoundRect(ctx: ctx, rect: rCard, radius: 10.0, fill: pal.surfaceElevated, stroke: pal.hairlineBorder)
                drawText("线路质量监测", in: NSRect(x: ix0 + 10, y: cy + 8, width: iw - 90, height: 18), size: 11.5, weight: .medium, color: pal.textMuted)
                drawText("\(reachCnt) 条可达", in: NSRect(x: ix0 + iw - 90, y: cy + 8, width: 80, height: 18), size: 11.5, weight: .medium, color: pal.textSecondary, align: .right)
                var ry = cy + 30.0
                let metFont = NSFont.monospacedDigitSystemFont(ofSize: 11.0, weight: .medium)
                for rt in routes {
                    let rr = NSRect(x: ix0 + 10, y: ry, width: iw - 20, height: 28)
                    let hk = HitKind.netRouteRow(rt.kind, rt.addr)
                    let hov = rt.reachable && !rt.current && (hoveredKind == hk)
                    if rt.current {
                        drawRoundRect(ctx: ctx, rect: rr, radius: 8.0, fill: pal.routeActiveBg, stroke: pal.routeActiveBorder)
                    } else {
                        drawRoundRect(ctx: ctx, rect: rr, radius: 8.0,
                                      fill: hov ? pal.routeHoverBg : pal.surfaceSubtle,
                                      stroke: hov ? pal.borderStrong : pal.hairlineBorder)
                    }
                    let dotCol = rt.current ? pal.statusSuccess : (rt.reachable ? pal.textMuted : pal.statusDanger)
                    ctx.saveGState()
                    ctx.setFillColor(dotCol.cgColor)
                    ctx.fillEllipse(in: CGRect(x: rr.minX + 9, y: rr.midY - 3, width: 6, height: 6))
                    ctx.restoreGState()
                    var title = rt.label.isEmpty ? rt.kind : rt.label
                    let displayNode = fmtRouteNode(rt)
                    if !displayNode.isEmpty { title += " · \(displayNode)" }
                    var met = "不可达"
                    if rt.reachable {
                        met = rt.lossPct >= 0.1 ? String(format: "%.0fms · %.1f%%", rt.rttMs, rt.lossPct) : String(format: "%.0fms", rt.rttMs)
                        if rt.current { met += "  当前" }
                    }
                    let mAttrs: [NSAttributedString.Key: Any] = [
                        .font: metFont,
                        .foregroundColor: rt.current ? pal.statusSuccess : (hov ? pal.textPrimary : pal.textMuted),
                    ]
                    let mW = max(36.0, ceil((met as NSString).size(withAttributes: mAttrs).width) + 4.0)
                    let mLeft = max(rr.minX + 24.0, rr.maxX - 9.0 - mW)
                    drawText(title, in: NSRect(x: rr.minX + 21, y: rr.minY, width: mLeft - (rr.minX + 27), height: rr.height),
                             size: 11.5, weight: .medium, color: rt.current ? pal.textPrimary : (hov ? pal.textPrimary : (rt.reachable ? pal.textSecondary : pal.textMuted)))
                    let mSz = (met as NSString).size(withAttributes: mAttrs)
                    (met as NSString).draw(in: NSRect(x: mLeft, y: rr.midY - mSz.height * 0.5, width: mW, height: mSz.height + 1), withAttributes: mAttrs)
                    if rt.reachable && !rt.current {
                        pushClippedHit(rr, hk)
                    }
                    ry += 34.0
                }
                cy += rcH + 12.0
            }

            let isRelayDraft = (netDraftMode == "RELAY_ONLY")
            let blockerMsg: String? = (netDraftDirty && netDraftPoolIds.isEmpty && netState.tunnelServer.isEmpty)
                ? (isRelayDraft ? "当前为「中继模式」，请至少选择一个中转节点" : (netState.hasTunnelToken ? nil : "未配对主机请至少选择一个中转节点"))
                : nil
            let chipFont = NSFont.systemFont(ofSize: 11.5, weight: .medium)
            let measureChipW: (String) -> CGFloat = { txt in
                min(iw - 20.0, ceil((txt as NSString).size(withAttributes: [.font: chipFont]).width) + 24.0)
            }
            var pCardH: CGFloat = 50.0
            if netProtoExpanded {
                pCardH += 10.0 + 34.0 + 12.0
                if !isRelayDraft { pCardH += 50.0 }
                if !netState.relayPool.isEmpty {
                    pCardH += 34.0
                    let rowW = iw - 20.0
                    var cx: CGFloat = 0.0
                    var lines = 1
                    for rp in netState.relayPool {
                        let baseName = rp.name.isEmpty ? rp.addr : rp.name
                        let sel = netDraftPoolIds.contains(rp.id)
                        let cw = measureChipW("\(sel ? "✓" : "+") \(baseName)")
                        if cx > 0.0 && cx + 6.0 + cw > rowW { lines += 1; cx = 0.0 }
                        cx += (cx > 0.0 ? 6.0 : 0.0) + cw
                    }
                    pCardH += CGFloat(lines) * 34.0 + 4.0
                }
                if netDraftDirty {
                    pCardH += 12.0 + (blockerMsg != nil ? 22.0 : 0.0) + 40.0
                }
                pCardH += 8.0
            }
            let rProtoCard = NSRect(x: ix0, y: cy, width: iw, height: pCardH)
            drawRoundRect(ctx: ctx, rect: rProtoCard, radius: 10.0, fill: pal.surfaceElevated, stroke: pal.hairlineBorder)
            let rProtoHdr = NSRect(x: ix0 + 4, y: cy + 6, width: iw - 8, height: 38)
            if hoveredKind == .netToggleProto { drawRoundRect(ctx: ctx, rect: rProtoHdr, radius: 8.0, fill: pal.rowHoverBg) }
            drawText("协议与通道参数", in: NSRect(x: ix0 + 10, y: cy + 6, width: 130, height: 38), size: 12.5, weight: .medium, color: pal.textPrimary)
            drawText(isRelayDraft ? "终端模式 · 中继" : "终端模式 · P2P",
                     in: NSRect(x: ix0 + 130, y: cy + 6, width: iw - 156, height: 38), size: 11.5, color: pal.textSecondary, align: .right)
            drawChevron(ctx: ctx, cx: ix0 + iw - 16, cy: cy + 25, color: pal.textMuted, down: netProtoExpanded)
            pushClippedHit(rProtoHdr, .netToggleProto)

            if netProtoExpanded {
                var py2 = cy + 48.0
                pal.hairlineBorder.setFill()
                NSRect(x: ix0 + 10, y: py2, width: iw - 20, height: 1).fill()
                py2 += 10.0
                let rSeg = NSRect(x: ix0 + 10, y: py2, width: iw - 20, height: 32)
                drawRoundRect(ctx: ctx, rect: rSeg, radius: 9.0, fill: pal.appBg, stroke: pal.hairlineBorder)
                let sw = (rSeg.width - 9.0) * 0.5
                let rP2P = NSRect(x: rSeg.minX + 3, y: rSeg.minY + 3, width: sw, height: rSeg.height - 6)
                let rRel = NSRect(x: rP2P.maxX + 3, y: rSeg.minY + 3, width: sw, height: rSeg.height - 6)
                if !isRelayDraft { drawRoundRect(ctx: ctx, rect: rP2P, radius: 7.0, fill: pal.accentPrimary) }
                if isRelayDraft { drawRoundRect(ctx: ctx, rect: rRel, radius: 7.0, fill: pal.accentPrimary) }
                drawText("UDP P2P", in: rP2P, size: 11.5, weight: !isRelayDraft ? .semibold : .medium,
                         color: !isRelayDraft ? pal.accentOnPrimary : pal.textSecondary, align: .center)
                drawText("服务器中继", in: rRel, size: 11.5, weight: isRelayDraft ? .semibold : .medium,
                         color: isRelayDraft ? pal.accentOnPrimary : pal.textSecondary, align: .center)
                pushClippedHit(rP2P, .netModeP2P)
                pushClippedHit(rRel, .netModeRelay)
                py2 += 42.0

                if !isRelayDraft {
                    pal.hairlineBorder.setFill()
                    NSRect(x: ix0 + 10, y: py2, width: iw - 20, height: 1).fill()
                    py2 += 6.0
                    let rSwRow = NSRect(x: ix0 + 10, y: py2, width: iw - 20, height: 40)
                    if hoveredKind == .netToggleAutoSwitch { drawRoundRect(ctx: ctx, rect: rSwRow, radius: 8.0, fill: pal.rowHoverBg) }
                    drawText("卡顿时自动切中继", in: NSRect(x: rSwRow.minX + 2, y: rSwRow.minY + 2, width: rSwRow.width - 52, height: 19), size: 12.0, weight: .medium, color: pal.textPrimary)
                    drawText("关闭后锁定 P2P 直连", in: NSRect(x: rSwRow.minX + 2, y: rSwRow.minY + 21, width: rSwRow.width - 52, height: 16), size: 10.5, color: pal.textMuted)
                    let rPill = NSRect(x: rSwRow.maxX - 42, y: rSwRow.midY - 11, width: 40, height: 22)
                    drawRoundRect(ctx: ctx, rect: rPill, radius: 11.0,
                                  fill: netState.autoSwitchRelay ? pal.accentPrimary : pal.appBg,
                                  stroke: netState.autoSwitchRelay ? pal.accentPrimary : pal.borderStrong)
                    let kx = netState.autoSwitchRelay ? (rPill.maxX - 11.0) : (rPill.minX + 11.0)
                    ctx.saveGState()
                    ctx.setFillColor((netState.autoSwitchRelay ? pal.accentOnPrimary : pal.textSecondary).cgColor)
                    ctx.fillEllipse(in: CGRect(x: kx - 7, y: rPill.midY - 7, width: 14, height: 14))
                    ctx.restoreGState()
                    pushClippedHit(rSwRow, .netToggleAutoSwitch)
                    py2 += 44.0
                }

                if !netState.relayPool.isEmpty {
                    pal.hairlineBorder.setFill()
                    NSRect(x: ix0 + 10, y: py2, width: iw - 20, height: 1).fill()
                    py2 += 8.0
                    drawText("中转节点", in: NSRect(x: ix0 + 10, y: py2, width: iw - 100, height: 17), size: 11.5, weight: .medium, color: pal.textMuted)
                    drawText("已选 \(netDraftPoolIds.count)/\(netState.relayPool.count)",
                             in: NSRect(x: ix0 + iw - 96, y: py2, width: 86, height: 17), size: 11.0, weight: .medium, color: pal.textSecondary, align: .right)
                    py2 += 24.0
                    let rowW = iw - 20.0
                    var cx = ix0 + 10.0
                    for rp in netState.relayPool {
                        let baseName = rp.name.isEmpty ? rp.addr : rp.name
                        let sel = netDraftPoolIds.contains(rp.id)
                        let chipTxt = "\(sel ? "✓" : "+") \(baseName)"
                        let cw = measureChipW(chipTxt)
                        let hk = HitKind.netRelayChip(rp.id)
                        let hov = (hoveredKind == hk)
                        if cx > ix0 + 10.0 && cx + cw > ix0 + 10.0 + rowW { py2 += 34.0; cx = ix0 + 10.0 }
                        let rc = NSRect(x: cx, y: py2, width: cw, height: 28)
                        drawRoundRect(ctx: ctx, rect: rc, radius: 8.0,
                                      fill: sel ? (hov ? pal.selectedTileHoverBg : pal.accentPrimary) : (hov ? pal.surfaceElevated : pal.appBg),
                                      stroke: sel ? pal.accentPrimary : (hov ? pal.borderStrong : pal.hairlineBorder))
                        drawText(chipTxt, in: rc, size: 11.5, weight: sel ? .semibold : .medium,
                                 color: sel ? pal.accentOnPrimary : (hov ? pal.textPrimary : pal.textSecondary), align: .center)
                        pushClippedHit(rc, hk)
                        cx += cw + 6.0
                    }
                    py2 += 34.0
                }

                if netDraftDirty {
                    pal.hairlineBorder.setFill()
                    NSRect(x: ix0 + 10, y: py2 + 4, width: iw - 20, height: 1).fill()
                    py2 += 12.0
                    if let blockerMsg {
                        drawText(blockerMsg, in: NSRect(x: ix0 + 10, y: py2, width: iw - 20, height: 18), size: 11.0, weight: .medium, color: pal.statusWarning)
                        py2 += 22.0
                    }
                    let blocked = (blockerMsg != nil)
                    let bgap: CGFloat = 8.0
                    let wReset = (iw - 20.0 - bgap) / 2.55
                    let rCancel = NSRect(x: ix0 + 10, y: py2, width: wReset, height: 34)
                    let rApply = NSRect(x: rCancel.maxX + bgap, y: py2, width: iw - 20.0 - bgap - wReset, height: 34)
                    let cHov = (hoveredKind == .netCancel)
                    let aHov = !blocked && (hoveredKind == .netApply)
                    drawRoundRect(ctx: ctx, rect: rCancel, radius: 9.0,
                                  fill: cHov ? pal.chipHoverBg : pal.surfaceElevated,
                                  stroke: cHov ? pal.textSecondary : pal.hairlineBorder)
                    drawText("还原", in: rCancel, size: 12.0, weight: .medium, color: pal.textPrimary, align: .center)
                    pushClippedHit(rCancel, .netCancel)
                    drawRoundRect(ctx: ctx, rect: rApply, radius: 9.0,
                                  fill: blocked ? pal.surfaceSubtle : (aHov ? pal.accentPrimaryHover : pal.accentPrimary),
                                  stroke: blocked ? pal.hairlineBorder : pal.accentPrimary)
                    drawText("应用并重连", in: rApply, size: 12.0, weight: .semibold,
                             color: blocked ? pal.textMuted : pal.accentOnPrimary, align: .center)
                    if !blocked { pushClippedHit(rApply, .netApply) }
                }
            }

        case .display:
            let rC1 = NSRect(x: ix0, y: cy, width: iw, height: 354.0)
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

            pal.hairlineBorder.setFill()
            NSRect(x: ix0 + 12, y: cy + 309, width: iw - 24, height: 1).fill()
            let rSug = NSRect(x: ix0 + 4, y: cy + 311, width: iw - 8, height: 39)
            if hoveredKind == .inlineSuggest { drawRoundRect(ctx: ctx, rect: rSug, radius: 8, fill: pal.rowHoverBg) }
            drawText("命令历史预测", in: NSRect(x: ix0 + 12, y: rSug.minY + 3, width: iw - 60, height: 18), size: 12.5, color: pal.textPrimary)
            drawText("→ 补全，⌥/Ctrl+→ 逐词补全", in: NSRect(x: ix0 + 12, y: rSug.minY + 21, width: iw - 60, height: 15), size: 10.5, color: pal.textMuted)
            let rSugSw = NSRect(x: ix0 + iw - 52, y: rSug.midY - 11, width: 40, height: 22)
            drawRoundRect(ctx: ctx, rect: rSugSw, radius: 11,
                          fill: prefs.inlineSuggestEnabled ? pal.accentPrimary : pal.appBg,
                          stroke: prefs.inlineSuggestEnabled ? pal.accentPrimary : pal.borderStrong)
            let sugKnobX = prefs.inlineSuggestEnabled ? (rSugSw.maxX - 18) : (rSugSw.minX + 4)
            ctx.saveGState()
            ctx.setFillColor((prefs.inlineSuggestEnabled ? pal.accentOnPrimary : pal.textSecondary).cgColor)
            ctx.fillEllipse(in: CGRect(x: sugKnobX, y: rSugSw.midY - 7, width: 14, height: 14))
            ctx.restoreGState()
            pushClippedHit(rSug, .inlineSuggest)
            cy += 366.0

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
