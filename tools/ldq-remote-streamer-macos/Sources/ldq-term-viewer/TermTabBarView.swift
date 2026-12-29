import AppKit
import Foundation

enum TermTabStatus {
    case connecting
    case connected
    case reconnecting
    case detached
    case exited
    case error
}

struct TermTabDisplayItem {
    let localId: UInt32
    let title: String
    let status: TermTabStatus
    let active: Bool
    let editing: Bool
    let hasNotification: Bool
}

protocol TermTabBarDelegate: AnyObject {
    func tabBarDidSelect(localId: UInt32)
    func tabBarDidClose(localId: UInt32)
    func tabBarDidBeginRename(localId: UInt32)
    func tabBarDidCommitRename(localId: UInt32, newTitle: String)
    func tabBarDidCancelRename()
    func tabBarDidClickNewTab()
    func tabBarDidClickShellMenu(anchorView: NSView, anchorRect: NSRect)
    func tabBarDidRequestWindowZoom()
    func tabBarDidReorder(from: Int, to: Int)
    func tabBarDidFinishReorder()
}

/// Custom Chrome/Windows-Terminal-inspired tab strip integrated with macOS traffic-light buttons.
final class TermTabBarView: NSView, NSTextFieldDelegate {
    static let barHeight: CGFloat = 32.0
    var leadingTrafficLightInset: CGFloat = 84.0

    weak var delegate: TermTabBarDelegate?

    private var tabs: [TermTabDisplayItem] = []
    private var scheme: TermColorScheme = TermColorScheme.resolve(schemeId: "auto", themeOverride: "follow", appTheme: "dark")
    private var spinnerAngle: CGFloat = 0.0
    private var deviceName: String = ""
    private var routeBadge: String = ""
    private var tunnelConnected: Bool = false
    private var hoveredTabIndex: Int = -1
    private var hoveredTabClose = false
    private var hoveredNew = false
    private var hoveredMenu = false
    private var trackingArea: NSTrackingArea?

    private var tabRects: [(localId: UInt32, rect: NSRect, closeRect: NSRect)] = []
    private var tabViewRect: NSRect = .zero
    private var scrollLeftRect: NSRect = .zero
    private var scrollRightRect: NSRect = .zero
    private var pillRect: NSRect = .zero
    private var tabOverflow = false
    private var tabScrollX: CGFloat = 0
    private var tabMaxScrollX: CGFloat = 0
    private var tabWidthCurrent: CGFloat = 120
    private var hoveredScrollLeft = false
    private var hoveredScrollRight = false
    private var newBtnRect: NSRect = .zero
    private var menuBtnRect: NSRect = .zero

    private final class FlippedContainerView: NSView {
        override var isFlipped: Bool { true }
    }

    private var renameContainer: FlippedContainerView?
    private var renameField: NSTextField?
    private var renamingLocalId: UInt32 = 0
    private var isStartingRename = false
    private var lastTabClickLocalId: UInt32 = 0
    private var lastTabClickTime: TimeInterval = 0
    private var lastTabClickPoint: NSPoint = .zero
    private var swallowTabMouseUp = false
    private var swallowTabDrag = false
    private var pressedCloseLocalId: UInt32 = 0
    private var dragCandidateLocalId: UInt32 = 0
    private var tabDragging = false
    private var tabReordered = false
    private var dragStartX: CGFloat = 0
    private var dragAnchorX: CGFloat = 0
    private var dragOffsetX: CGFloat = 0
    private var dragStepX: CGFloat = 120

    var isDraggingTab: Bool { tabDragging }

    override var isFlipped: Bool { true }
    override var mouseDownCanMoveWindow: Bool { false }
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    /// Intercepts left-mouse and scroll-wheel events in the tab bar directly from `NSWindow.sendEvent`
    /// before `NSTitlebarView` can start a modal drag-tracking loop or swallow events.
    func handleWindowMouseEvent(_ event: NSEvent) -> Bool {
        if event.type == .rightMouseDown {
            let pt = convert(event.locationInWindow, from: nil)
            guard bounds.contains(pt), pt.x >= leadingTrafficLightInset else {
                return false
            }
            if let box = renameContainer, box.frame.contains(pt) {
                return false
            }
            // Swallow right-click over the titlebar tab strip so AppKit never shows a system toolbar menu.
            return true
        }
        if event.type == .scrollWheel {
            let pt = convert(event.locationInWindow, from: nil)
            guard bounds.contains(pt), pt.x >= leadingTrafficLightInset else {
                return false
            }
            computeLayout()
            guard tabMaxScrollX > 0.5 else { return false }
            let rawDelta: CGFloat
            if abs(event.scrollingDeltaX) > abs(event.scrollingDeltaY) {
                rawDelta = -event.scrollingDeltaX * (event.hasPreciseScrollingDeltas ? 1.0 : 28.0)
            } else {
                rawDelta = -event.scrollingDeltaY * (event.hasPreciseScrollingDeltas ? 1.0 : 28.0)
            }
            scrollTabStrip(by: rawDelta)
            return true
        }
        if event.type == .leftMouseDragged {
            if dragCandidateLocalId != 0 {
                let pt = convert(event.locationInWindow, from: nil)
                if !tabDragging && abs(pt.x - dragStartX) >= 6.0 && tabs.count > 1 {
                    tabDragging = true
                    tabReordered = false
                    lastTabClickLocalId = 0
                    lastTabClickTime = 0
                }
                if tabDragging, let idx = tabs.firstIndex(where: { $0.localId == dragCandidateLocalId }), dragStepX > 1.0 {
                    var delta = pt.x - dragAnchorX
                    if idx > 0 && delta < -dragStepX * 0.5 {
                        tabs.swapAt(idx, idx - 1)
                        dragAnchorX -= dragStepX
                        delta += dragStepX
                        tabReordered = true
                        delegate?.tabBarDidReorder(from: idx, to: idx - 1)
                    } else if idx + 1 < tabs.count && delta > dragStepX * 0.5 {
                        tabs.swapAt(idx, idx + 1)
                        dragAnchorX += dragStepX
                        delta -= dragStepX
                        tabReordered = true
                        delegate?.tabBarDidReorder(from: idx, to: idx + 1)
                    }
                    dragOffsetX = min(dragStepX, max(-dragStepX, delta))
                    needsDisplay = true
                }
                return true
            }
            if swallowTabDrag { return true }
        } else if event.type == .leftMouseUp {
            if pressedCloseLocalId != 0 {
                let targetId = pressedCloseLocalId
                pressedCloseLocalId = 0
                swallowTabMouseUp = false
                swallowTabDrag = false
                let pt = convert(event.locationInWindow, from: nil)
                computeLayout()
                if bounds.contains(pt), pt.x >= leadingTrafficLightInset,
                   let entry = tabRects.first(where: { $0.localId == targetId }),
                   entry.rect.contains(pt), tabViewRect.contains(pt), entry.closeRect.contains(pt) {
                    delegate?.tabBarDidClose(localId: targetId)
                }
                return true
            }
            if dragCandidateLocalId != 0 {
                let didReorder = tabDragging && tabReordered
                dragCandidateLocalId = 0
                tabDragging = false
                tabReordered = false
                dragOffsetX = 0
                swallowTabMouseUp = false
                swallowTabDrag = false
                if didReorder {
                    delegate?.tabBarDidFinishReorder()
                }
                needsDisplay = true
                return true
            }
            if swallowTabMouseUp {
                swallowTabMouseUp = false
                swallowTabDrag = false
                return true
            }
        } else if event.type != .leftMouseDown {
            return false
        }

        let pt = convert(event.locationInWindow, from: nil)
        guard bounds.contains(pt), pt.x >= leadingTrafficLightInset else {
            return false
        }
        computeLayout()

        // Forward clicks inside the active rename box directly to its field editor so
        // NSTitlebarView (which overlaps y=0..32) cannot steal focus or dismiss editing.
        if let box = renameContainer, box.frame.contains(pt), let tf = renameField {
            switch event.type {
            case .leftMouseDown:
                swallowTabMouseUp = false
                swallowTabDrag = false
                if let win = window, !win.isKeyWindow {
                    NSApp.activate(ignoringOtherApps: true)
                    win.makeKeyAndOrderFront(nil)
                }
                if window?.firstResponder !== tf.currentEditor() {
                    _ = window?.makeFirstResponder(tf)
                }
                tf.currentEditor()?.mouseDown(with: event)
            case .leftMouseDragged:
                tf.currentEditor()?.mouseDragged(with: event)
            case .leftMouseUp:
                tf.currentEditor()?.mouseUp(with: event)
            default:
                break
            }
            return true
        }

        guard event.type == .leftMouseDown else {
            return false
        }
        pressedCloseLocalId = 0
        swallowTabMouseUp = false
        swallowTabDrag = false
        if let win = window, !win.isKeyWindow {
            NSApp.activate(ignoringOtherApps: true)
            win.makeKeyAndOrderFront(nil)
        }
        return handleTabBarLeftMouseDown(event: event, pt: pt)
    }

    private func scrollTabStrip(by dx: CGFloat) {
        guard tabMaxScrollX > 0.5 else {
            tabScrollX = 0
            return
        }
        let next = min(tabMaxScrollX, max(0, tabScrollX + dx))
        if abs(next - tabScrollX) > 0.1 {
            tabScrollX = next
            needsDisplay = true
        }
    }

    private func ensureActiveTabVisible() {
        computeLayout()
        guard tabMaxScrollX > 0.5,
              let idx = tabs.firstIndex(where: { $0.active }) else {
            tabScrollX = 0
            return
        }
        let step = tabWidthCurrent
        let relLeft = CGFloat(idx) * step
        let relRight = relLeft + tabWidthCurrent
        if relLeft < tabScrollX {
            tabScrollX = max(0, min(tabMaxScrollX, relLeft))
        } else if relRight > tabScrollX + tabViewRect.width {
            tabScrollX = max(0, min(tabMaxScrollX, relRight - tabViewRect.width))
        }
    }

    private func handleTabBarLeftMouseDown(event: NSEvent, pt: NSPoint) -> Bool {
        if let box = renameContainer, !box.frame.contains(pt) {
            dismissRenameField(commit: true)
        }

        if tabOverflow {
            if scrollLeftRect.contains(pt) {
                swallowTabMouseUp = true
                swallowTabDrag = true
                scrollTabStrip(by: -max(tabWidthCurrent, tabViewRect.width * 0.6))
                return true
            }
            if scrollRightRect.contains(pt) {
                swallowTabMouseUp = true
                swallowTabDrag = true
                scrollTabStrip(by: max(tabWidthCurrent, tabViewRect.width * 0.6))
                return true
            }
        }

        for entry in tabRects where entry.rect.contains(pt) && tabViewRect.contains(pt) {
            if entry.closeRect.contains(pt) {
                lastTabClickLocalId = 0
                lastTabClickTime = 0
                pressedCloseLocalId = entry.localId
                swallowTabMouseUp = true
                swallowTabDrag = true
                return true
            }
            let now = event.timestamp
            let dist = hypot(pt.x - lastTabClickPoint.x, pt.y - lastTabClickPoint.y)
            let isDouble = lastTabClickLocalId == entry.localId
                && ((event.clickCount >= 2)
                    || ((now - lastTabClickTime) <= NSEvent.doubleClickInterval && dist <= 8.0))
            swallowTabMouseUp = true
            swallowTabDrag = true
            if isDouble {
                lastTabClickLocalId = 0
                lastTabClickTime = 0
                dragCandidateLocalId = 0
                tabDragging = false
                tabReordered = false
                dragOffsetX = 0
                triggerInlineRename(localId: entry.localId)
            } else {
                lastTabClickLocalId = entry.localId
                lastTabClickTime = now
                lastTabClickPoint = pt
                if renameField == nil && tabs.count > 1 {
                    dragCandidateLocalId = entry.localId
                    tabDragging = false
                    tabReordered = false
                    dragStartX = pt.x
                    dragAnchorX = pt.x
                    dragOffsetX = 0
                    dragStepX = max(1.0, entry.rect.width)
                }
                delegate?.tabBarDidSelect(localId: entry.localId)
            }
            return true
        }

        lastTabClickLocalId = 0
        lastTabClickTime = 0
        if newBtnRect.contains(pt) {
            swallowTabMouseUp = true
            swallowTabDrag = true
            delegate?.tabBarDidClickNewTab()
            return true
        }
        if menuBtnRect.contains(pt) {
            // popUp runs a modal loop that consumes its own mouseUp, so do not arm swallow flags.
            delegate?.tabBarDidClickShellMenu(anchorView: self, anchorRect: menuBtnRect)
            return true
        }

        if event.clickCount >= 2 {
            swallowTabMouseUp = true
            swallowTabDrag = true
            delegate?.tabBarDidRequestWindowZoom()
            return true
        }
        window?.performDrag(with: event)
        return true
    }

    func update(
        tabs: [TermTabDisplayItem],
        scheme: TermColorScheme,
        spinnerAngle: CGFloat,
        deviceName: String,
        routeBadge: String,
        tunnelConnected: Bool
    ) {
        let prevActiveId = self.tabs.first(where: { $0.active })?.localId ?? 0
        let prevCount = self.tabs.count
        self.tabs = tabs
        self.scheme = scheme
        self.spinnerAngle = spinnerAngle
        self.deviceName = deviceName
        self.routeBadge = routeBadge
        self.tunnelConnected = tunnelConnected
        let nextActiveId = tabs.first(where: { $0.active })?.localId ?? 0
        if nextActiveId != prevActiveId || tabs.count > prevCount {
            ensureActiveTabVisible()
        } else {
            computeLayout()
        }
        let stillEditing = tabs.first(where: { $0.editing })
        if stillEditing == nil && renameField != nil {
            dismissRenameField(commit: false)
        }
        needsDisplay = true
    }

    private func hasStatusDot(_ status: TermTabStatus) -> Bool {
        status == .reconnecting || status == .detached || status == .exited || status == .error
    }

    private func formattedPillText() -> String {
        var pillText = deviceName.isEmpty ? "远程设备" : deviceName
        if !routeBadge.isEmpty && routeBadge != deviceName {
            pillText += "  " + routeBadge
        } else if !tunnelConnected {
            pillText += "  已断开"
        }
        return pillText
    }

    func triggerInlineRename(localId: UInt32) {
        if renamingLocalId == localId, renameField != nil { return }
        guard let item = tabs.first(where: { $0.localId == localId }) else { return }
        if renameField != nil {
            dismissRenameField(commit: true)
        }
        delegate?.tabBarDidBeginRename(localId: localId)
        beginInlineRename(localId: localId, currentTitle: item.title)
    }

    func beginInlineRename(localId: UInt32, currentTitle: String) {
        if renameField != nil {
            dismissRenameField(commit: false)
        }
        computeLayout()
        guard let entry = tabRects.first(where: { $0.localId == localId }) else { return }

        // Borderless NSTextFieldCell top-aligns its text and field editor inside a tall frame,
        // so host a single-line-height NSTextField centered inside a rounded container view.
        let status = tabs.first(where: { $0.localId == localId })?.status ?? .connected
        let rightTextEdge = entry.closeRect.minX - 4.0 - (hasStatusDot(status) ? 14.0 : 0.0)
        let boxLeft = entry.rect.minX + 30.0
        let boxH: CGFloat = 22.0
        let boxW = max(40.0, rightTextEdge - boxLeft)
        let boxFrame = NSRect(x: boxLeft, y: 7.0, width: boxW, height: boxH)
        let box = FlippedContainerView(frame: boxFrame)
        let bgColor = nsColor(rgb: scheme.stripBg)
        box.wantsLayer = true
        box.layer?.backgroundColor = bgColor.cgColor
        box.layer?.cornerRadius = 5.0
        box.layer?.borderWidth = 1.0
        box.layer?.borderColor = nsColor(rgb: scheme.textMuted).withAlphaComponent(0.75).cgColor

        let editFont = NSFont.systemFont(ofSize: 12.0, weight: .regular)
        let refHeight = ceil(("管理员Ag" as NSString).size(withAttributes: [.font: editFont]).height)
        let tfH = min(boxH - 2.0, max(16.0, refHeight))
        let tfFrame = NSRect(x: 4.0, y: (boxH - tfH) * 0.5, width: max(20.0, boxW - 8.0), height: tfH)
        let tf = NSTextField(frame: tfFrame)
        tf.stringValue = currentTitle
        tf.font = editFont
        tf.isEditable = true
        tf.isSelectable = true
        tf.isEnabled = true
        tf.isBezeled = false
        tf.isBordered = false
        tf.usesSingleLineMode = true
        tf.cell?.isScrollable = true
        tf.cell?.wraps = false
        tf.drawsBackground = true
        tf.backgroundColor = bgColor
        tf.textColor = nsColor(rgb: scheme.textPrimary)
        tf.focusRingType = .none
        tf.delegate = self

        box.addSubview(tf)
        isStartingRename = true
        addSubview(box)
        renameContainer = box
        renameField = tf
        renamingLocalId = localId
        _ = window?.makeFirstResponder(tf)
        isStartingRename = false
        // Defer selectAll to the next runloop turn so it does not race with field editor attachment.
        DispatchQueue.main.async { [weak self, weak tf] in
            guard let self, let tf, self.renameField === tf else { return }
            if self.window?.firstResponder !== tf.currentEditor() {
                _ = self.window?.makeFirstResponder(tf)
            }
            if let editor = tf.currentEditor() {
                editor.selectAll(nil)
            }
        }
    }

    func dismissRenameField(commit: Bool) {
        guard let tf = renameField else { return }
        let lid = renamingLocalId
        let text = tf.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        let box = renameContainer
        renameContainer = nil
        renameField = nil
        renamingLocalId = 0
        tf.delegate = nil
        tf.removeFromSuperview()
        box?.removeFromSuperview()
        if commit {
            delegate?.tabBarDidCommitRename(localId: lid, newTitle: text)
        } else {
            delegate?.tabBarDidCancelRename()
        }
    }

    func controlTextDidEndEditing(_ obj: Notification) {
        guard renameField != nil else { return }
        let movement = (obj.userInfo?["NSTextMovement"] as? Int) ?? 0
        if isStartingRename {
            return
        }
        if movement == NSCancelTextMovement {
            dismissRenameField(commit: false)
        } else {
            dismissRenameField(commit: true)
        }
    }

    func control(_ control: NSControl, textView: NSTextView, doCommandBy commandSelector: Selector) -> Bool {
        _ = control
        _ = textView
        if commandSelector == #selector(NSResponder.cancelOperation(_:)) {
            dismissRenameField(commit: false)
            return true
        }
        if commandSelector == #selector(NSResponder.insertNewline(_:)) {
            dismissRenameField(commit: true)
            return true
        }
        return false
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

    private func computeLayout() {
        tabRects.removeAll(keepingCapacity: true)
        let startX = leadingTrafficLightInset
        let pillRight = bounds.width - 10.0
        let pillText = formattedPillText()
        let pillFont = NSFont.systemFont(ofSize: 11.5, weight: .regular)
        let measuredPillTextW = (pillText as NSString).size(withAttributes: [.font: pillFont]).width
        let pillW = min(260.0, max(48.0, ceil(measuredPillTextW) + 31.0))
        let pillAnchorLeft = startX + 180.0
        let minPillLeft = max(pillAnchorLeft, pillRight - min(pillW, max(48.0, pillRight - pillAnchorLeft)))
        let pillLeft = max(minPillLeft, pillRight - pillW)
        if pillRight > pillLeft + 48.0 {
            pillRect = NSRect(x: pillLeft, y: 4.0, width: pillRight - pillLeft, height: 24.0)
        } else {
            pillRect = .zero
        }

        let stripEnd = pillRect.isEmpty
            ? max(startX + 120.0, pillRight - 62.0)
            : max(startX + 120.0, pillRect.minX - 68.0)
        let availW = stripEnd - startX
        let minTabW: CGFloat = 112.0
        let maxTabW: CGFloat = 198.0
        let arrowW: CGFloat = 24.0
        let count = tabs.count
        let totalAtMin = CGFloat(count) * minTabW
        tabOverflow = count > 0 && totalAtMin > availW + 0.5

        let viewLeft: CGFloat
        let viewRight: CGFloat
        let tabW: CGFloat
        if tabOverflow {
            scrollLeftRect = NSRect(x: startX, y: 6.0, width: arrowW, height: 24.0)
            scrollRightRect = NSRect(x: stripEnd - arrowW, y: 6.0, width: arrowW, height: 24.0)
            viewLeft = startX + arrowW + 2.0
            viewRight = max(viewLeft + 40.0, stripEnd - arrowW - 2.0)
            tabW = minTabW
            let viewW = viewRight - viewLeft
            tabMaxScrollX = max(0, totalAtMin - viewW)
            tabScrollX = min(tabMaxScrollX, max(0, tabScrollX))
        } else {
            scrollLeftRect = .zero
            scrollRightRect = .zero
            viewLeft = startX
            viewRight = stripEnd
            tabW = count > 0 ? min(maxTabW, max(minTabW, availW / CGFloat(count))) : 0
            tabMaxScrollX = 0
            tabScrollX = 0
        }
        tabWidthCurrent = tabW
        tabViewRect = NSRect(x: viewLeft, y: 0, width: max(0, viewRight - viewLeft), height: bounds.height)

        var x = viewLeft - tabScrollX
        for item in tabs {
            let r = NSRect(x: x, y: 4.0, width: tabW, height: bounds.height - 4.0)
            let cr = NSRect(x: r.maxX - 26.0, y: 8.0, width: 20.0, height: 20.0)
            tabRects.append((item.localId, r, cr))
            x += tabW
        }
        let groupX = tabOverflow ? (stripEnd + 6.0) : (viewLeft + CGFloat(count) * tabW + 6.0)
        newBtnRect = NSRect(x: groupX, y: 6.0, width: 28.0, height: 24.0)
        menuBtnRect = NSRect(x: groupX + 29.0, y: 6.0, width: 24.0, height: 24.0)
    }

    override func mouseMoved(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        computeLayout()
        var nextIdx = -1
        var nextClose = false
        if tabViewRect.contains(pt) {
            for (idx, entry) in tabRects.enumerated() where entry.rect.contains(pt) {
                nextIdx = idx
                nextClose = entry.closeRect.contains(pt)
                break
            }
        }
        let nextScrollL = tabOverflow && scrollLeftRect.contains(pt)
        let nextScrollR = tabOverflow && scrollRightRect.contains(pt)
        let nextNew = newBtnRect.contains(pt)
        let nextMenu = menuBtnRect.contains(pt)
        if nextIdx != hoveredTabIndex || nextClose != hoveredTabClose || nextScrollL != hoveredScrollLeft || nextScrollR != hoveredScrollRight || nextNew != hoveredNew || nextMenu != hoveredMenu {
            hoveredTabIndex = nextIdx
            hoveredTabClose = nextClose
            hoveredScrollLeft = nextScrollL
            hoveredScrollRight = nextScrollR
            hoveredNew = nextNew
            hoveredMenu = nextMenu
            needsDisplay = true
        }
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        hoveredTabIndex = -1
        hoveredTabClose = false
        hoveredScrollLeft = false
        hoveredScrollRight = false
        hoveredNew = false
        hoveredMenu = false
        needsDisplay = true
    }

    override func mouseDown(with event: NSEvent) {
        let pt = convert(event.locationInWindow, from: nil)
        computeLayout()
        _ = handleTabBarLeftMouseDown(event: event, pt: pt)
    }

    override func draw(_ dirtyRect: NSRect) {
        _ = dirtyRect
        _ = spinnerAngle
        computeLayout()
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }

        let sepRgb: UInt32 = scheme.isLight ? 0x000000 : 0xFFFFFF
        nsColor(rgb: scheme.stripBg).setFill()
        bounds.fill()

        // Route status pill on right (aligned with Windows term-viewer metrics)
        if !pillRect.isEmpty {
            let pillPath = NSBezierPath(roundedRect: pillRect, xRadius: 12.0, yRadius: 12.0)
            nsColor(rgb: sepRgb, alpha: 0.08).setFill()
            pillPath.fill()

            let dotRgb: UInt32 = tunnelConnected ? 0x22C55E : 0xF59E0B
            ctx.saveGState()
            ctx.setFillColor(nsColor(rgb: dotRgb).cgColor)
            ctx.fillEllipse(in: CGRect(x: pillRect.minX + 12.0 - 3.5, y: 16.0 - 3.5, width: 7.0, height: 7.0))
            ctx.restoreGState()

            let pillFont = NSFont.systemFont(ofSize: 11.5, weight: .regular)
            let pillPStyle = NSMutableParagraphStyle()
            pillPStyle.lineBreakMode = .byTruncatingTail
            let pillAttrs: [NSAttributedString.Key: Any] = [
                .font: pillFont,
                .foregroundColor: nsColor(rgb: scheme.textMuted),
                .paragraphStyle: pillPStyle,
            ]
            let pillStr = formattedPillText() as NSString
            let pillSz = pillStr.size(withAttributes: pillAttrs)
            let textW = max(0.0, pillRect.maxX - 8.0 - (pillRect.minX + 21.0))
            let pillTextRect = NSRect(x: pillRect.minX + 21.0,
                                      y: pillRect.midY - pillSz.height * 0.5,
                                      width: textW,
                                      height: pillSz.height + 1.0)
            pillStr.draw(in: pillTextRect, withAttributes: pillAttrs)
        }

        let textFont = NSFont.systemFont(ofSize: 12.0, weight: .regular)
        let activeFont = NSFont.systemFont(ofSize: 12.0, weight: .semibold)

        let drawOneTab: (Int, TermTabDisplayItem, CGFloat, Bool) -> Void = { idx, item, offsetX, isDragged in
            let entry = self.tabRects[idx]
            let r = entry.rect.offsetBy(dx: offsetX, dy: 0)
            let cr = entry.closeRect.offsetBy(dx: offsetX, dy: 0)
            let isHover = (idx == self.hoveredTabIndex) || isDragged

            if isDragged {
                let fillPath = NSBezierPath(roundedRect: NSRect(x: r.minX, y: r.minY, width: r.width, height: r.height + 8.0),
                                            xRadius: 7.0, yRadius: 7.0)
                nsColor(rgb: item.active ? self.scheme.bg : self.scheme.tabHoverBg).setFill()
                fillPath.fill()
                let strokePath = NSBezierPath(roundedRect: NSRect(x: r.minX, y: r.minY, width: r.width, height: r.height + 4.0),
                                              xRadius: 7.0, yRadius: 7.0)
                nsColor(rgb: self.scheme.textMuted, alpha: 0.45).setStroke()
                strokePath.lineWidth = 1.0
                strokePath.stroke()
            } else if item.active {
                let path = NSBezierPath(roundedRect: NSRect(x: r.minX, y: r.minY, width: r.width, height: r.height + 8.0),
                                        xRadius: 7.0, yRadius: 7.0)
                nsColor(rgb: self.scheme.bg).setFill()
                path.fill()
            } else if isHover {
                let path = NSBezierPath(roundedRect: NSRect(x: r.minX, y: r.minY, width: r.width, height: r.height + 8.0),
                                        xRadius: 7.0, yRadius: 7.0)
                nsColor(rgb: self.scheme.tabHoverBg).setFill()
                path.fill()
            } else if idx > 0 {
                let prev = self.tabs[idx - 1]
                let prevDragged = self.tabDragging && prev.localId == self.dragCandidateLocalId
                if !prev.active && (idx - 1) != self.hoveredTabIndex && !prevDragged {
                    nsColor(rgb: sepRgb, alpha: 0.12).setFill()
                    NSRect(x: r.minX, y: 10.0, width: 1.0, height: 16.0).fill()
                }
            }

            let fgRgb: UInt32 = item.active ? self.scheme.textPrimary : self.scheme.textMuted
            // Small terminal glyph icon ('>_'), aligned with Windows term-viewer
            let iconRect = NSRect(x: r.minX + 10.0, y: 12.0, width: 14.0, height: 12.0)
            let iconPath = NSBezierPath(roundedRect: iconRect, xRadius: 2.5, yRadius: 2.5)
            nsColor(rgb: fgRgb, alpha: 0.85).setStroke()
            iconPath.lineWidth = 1.2
            iconPath.stroke()
            ctx.saveGState()
            ctx.setStrokeColor(nsColor(rgb: fgRgb, alpha: 0.85).cgColor)
            ctx.setLineWidth(1.2)
            ctx.setLineCap(.butt)
            ctx.move(to: CGPoint(x: iconRect.minX + 3.5, y: iconRect.minY + 3.5))
            ctx.addLine(to: CGPoint(x: iconRect.minX + 6.5, y: iconRect.minY + 6.0))
            ctx.addLine(to: CGPoint(x: iconRect.minX + 3.5, y: iconRect.minY + 8.5))
            ctx.strokePath()
            ctx.restoreGState()

            let closeBtnLeft = cr.minX
            var rightTextEdge = closeBtnLeft - 4.0
            if self.hasStatusDot(item.status) {
                let dotRgb: UInt32
                let dotAlpha: CGFloat
                switch item.status {
                case .reconnecting:
                    dotRgb = 0xF59E0B
                    dotAlpha = 1.0
                case .detached:
                    dotRgb = 0x22C55E
                    dotAlpha = 0.82
                case .error:
                    dotRgb = 0xEF4444
                    dotAlpha = 1.0
                default:
                    dotRgb = 0x71717A
                    dotAlpha = 1.0
                }
                ctx.saveGState()
                ctx.setFillColor(nsColor(rgb: dotRgb, alpha: dotAlpha).cgColor)
                ctx.fillEllipse(in: CGRect(x: closeBtnLeft - 7.0 - 3.0, y: 18.0 - 3.0, width: 6.0, height: 6.0))
                ctx.restoreGState()
                rightTextEdge -= 14.0
            } else if !item.active && item.hasNotification {
                ctx.saveGState()
                ctx.setFillColor(nsColor(rgb: 0xF59E0B, alpha: 0.96).cgColor)
                ctx.fillEllipse(in: CGRect(x: closeBtnLeft - 7.0 - 3.2, y: 18.0 - 3.2, width: 6.4, height: 6.4))
                ctx.restoreGState()
                rightTextEdge -= 14.0
            }

            if !item.editing {
                let pStyle = NSMutableParagraphStyle()
                pStyle.lineBreakMode = .byTruncatingTail
                let attrs: [NSAttributedString.Key: Any] = [
                    .font: item.active ? activeFont : textFont,
                    .foregroundColor: nsColor(rgb: fgRgb),
                    .paragraphStyle: pStyle,
                ]
                let str = item.title as NSString
                let sz = str.size(withAttributes: attrs)
                let textRect = NSRect(x: r.minX + 30.0,
                                      y: 18.0 - sz.height * 0.5,
                                      width: max(0.0, rightTextEdge - (r.minX + 30.0)),
                                      height: sz.height + 1.0)
                str.draw(in: textRect, withAttributes: attrs)
            }

            // Close X button
            let closeHover = (!isDragged && isHover && self.hoveredTabClose)
            if closeHover {
                let bg = NSBezierPath(roundedRect: cr, xRadius: 4.0, yRadius: 4.0)
                nsColor(rgb: sepRgb, alpha: 0.16).setFill()
                bg.fill()
            }
            ctx.saveGState()
            ctx.setStrokeColor(nsColor(rgb: fgRgb, alpha: closeHover ? 1.0 : 0.72).cgColor)
            ctx.setLineWidth(1.2)
            ctx.setLineCap(.butt)
            ctx.move(to: CGPoint(x: cr.minX + 6.0, y: cr.minY + 6.0))
            ctx.addLine(to: CGPoint(x: cr.maxX - 6.0, y: cr.maxY - 6.0))
            ctx.move(to: CGPoint(x: cr.maxX - 6.0, y: cr.minY + 6.0))
            ctx.addLine(to: CGPoint(x: cr.minX + 6.0, y: cr.maxY - 6.0))
            ctx.strokePath()
            ctx.restoreGState()
        }

        ctx.saveGState()
        ctx.clip(to: tabViewRect)
        var draggedPair: (Int, TermTabDisplayItem)?
        for (idx, item) in tabs.enumerated() {
            if tabDragging && item.localId == dragCandidateLocalId {
                draggedPair = (idx, item)
                continue
            }
            let r = tabRects[idx].rect
            if r.maxX < tabViewRect.minX - 2.0 || r.minX > tabViewRect.maxX + 2.0 { continue }
            drawOneTab(idx, item, 0.0, false)
        }
        if let (idx, item) = draggedPair {
            drawOneTab(idx, item, dragOffsetX, true)
        }
        ctx.restoreGState()

        // Overflow triangle arrows (Windows Terminal style)
        if tabOverflow {
            let canL = tabScrollX > 0.5
            let canR = tabScrollX < tabMaxScrollX - 0.5
            if canL && hoveredScrollLeft {
                NSBezierPath(roundedRect: scrollLeftRect, xRadius: 6, yRadius: 6).fill(with: nsColor(rgb: scheme.tabHoverBg))
            }
            if canR && hoveredScrollRight {
                NSBezierPath(roundedRect: scrollRightRect, xRadius: 6, yRadius: 6).fill(with: nsColor(rgb: scheme.tabHoverBg))
            }
            let drawTri: (NSRect, Bool, Bool) -> Void = { rect, leftDir, enabled in
                ctx.saveGState()
                ctx.setFillColor(nsColor(rgb: self.scheme.textPrimary).withAlphaComponent(enabled ? 0.86 : 0.28).cgColor)
                let cx = rect.midX
                let cy = rect.midY
                if leftDir {
                    ctx.move(to: CGPoint(x: cx + 3.0, y: cy - 4.5))
                    ctx.addLine(to: CGPoint(x: cx - 3.0, y: cy))
                    ctx.addLine(to: CGPoint(x: cx + 3.0, y: cy + 4.5))
                } else {
                    ctx.move(to: CGPoint(x: cx - 3.0, y: cy - 4.5))
                    ctx.addLine(to: CGPoint(x: cx + 3.0, y: cy))
                    ctx.addLine(to: CGPoint(x: cx - 3.0, y: cy + 4.5))
                }
                ctx.closePath()
                ctx.fillPath()
                ctx.restoreGState()
            }
            drawTri(scrollLeftRect, true, canL)
            drawTri(scrollRightRect, false, canR)
        }

        // New tab '+' / '|' / 'v' group (aligned with Windows term-viewer)
        if hoveredNew {
            NSBezierPath(roundedRect: newBtnRect, xRadius: 6, yRadius: 6).fill(with: nsColor(rgb: scheme.tabHoverBg))
        }
        ctx.saveGState()
        ctx.setStrokeColor(nsColor(rgb: hoveredNew ? scheme.textPrimary : scheme.textMuted).cgColor)
        ctx.setLineWidth(1.4)
        ctx.setLineCap(.butt)
        ctx.move(to: CGPoint(x: newBtnRect.minX + 9.0, y: 18.0))
        ctx.addLine(to: CGPoint(x: newBtnRect.maxX - 9.0, y: 18.0))
        ctx.move(to: CGPoint(x: newBtnRect.minX + 14.0, y: 13.0))
        ctx.addLine(to: CGPoint(x: newBtnRect.minX + 14.0, y: 23.0))
        ctx.strokePath()
        ctx.restoreGState()

        nsColor(rgb: sepRgb, alpha: 0.14).setFill()
        NSRect(x: newBtnRect.maxX, y: 12.0, width: 1.0, height: 12.0).fill()

        if hoveredMenu {
            NSBezierPath(roundedRect: menuBtnRect, xRadius: 6, yRadius: 6).fill(with: nsColor(rgb: scheme.tabHoverBg))
        }
        ctx.saveGState()
        ctx.setStrokeColor(nsColor(rgb: hoveredMenu ? scheme.textPrimary : scheme.textMuted).cgColor)
        ctx.setLineWidth(1.4)
        ctx.setLineCap(.butt)
        ctx.setLineJoin(.miter)
        ctx.move(to: CGPoint(x: menuBtnRect.minX + 8.0, y: 16.0))
        ctx.addLine(to: CGPoint(x: menuBtnRect.minX + 12.0, y: 20.0))
        ctx.addLine(to: CGPoint(x: menuBtnRect.minX + 16.0, y: 16.0))
        ctx.strokePath()
        ctx.restoreGState()
    }
}

private extension NSBezierPath {
    func fill(with color: NSColor) {
        color.setFill()
        fill()
    }
}
