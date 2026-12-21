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
    static let barHeight: CGFloat = 40.0
    var leadingTrafficLightInset: CGFloat = 84.0

    weak var delegate: TermTabBarDelegate?

    private var tabs: [TermTabDisplayItem] = []
    private var scheme: TermColorScheme = TermColorScheme.resolve(schemeId: "auto", themeOverride: "follow", appTheme: "dark")
    private var spinnerAngle: CGFloat = 0.0
    private var hoveredTabIndex: Int = -1
    private var hoveredTabClose = false
    private var hoveredNew = false
    private var hoveredMenu = false
    private var trackingArea: NSTrackingArea?

    private var tabRects: [(localId: UInt32, rect: NSRect, closeRect: NSRect)] = []
    private var tabViewRect: NSRect = .zero
    private var scrollLeftRect: NSRect = .zero
    private var scrollRightRect: NSRect = .zero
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
            // Swallow right-click over the unifiedCompact toolbar area so AppKit never shows "Customize Toolbar...".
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
        // NSTitlebarView (which overlaps y=0..40) cannot steal focus or dismiss editing.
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
        let step = tabWidthCurrent + 2.0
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
                swallowTabMouseUp = true
                swallowTabDrag = true
                delegate?.tabBarDidClose(localId: entry.localId)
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
                    dragStepX = max(1.0, entry.rect.width + 2.0)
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

    func update(tabs: [TermTabDisplayItem], scheme: TermColorScheme, spinnerAngle: CGFloat) {
        let prevActiveId = self.tabs.first(where: { $0.active })?.localId ?? 0
        let prevCount = self.tabs.count
        self.tabs = tabs
        self.scheme = scheme
        self.spinnerAngle = spinnerAngle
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
        let boxH = max(20.0, entry.rect.height - 10.0)
        let boxW = max(32.0, entry.closeRect.minX - entry.rect.minX - 24.0)
        let boxFrame = NSRect(x: entry.rect.minX + 20.0,
                              y: entry.rect.minY + (entry.rect.height - boxH) * 0.5,
                              width: boxW,
                              height: boxH)
        let box = FlippedContainerView(frame: boxFrame)
        let bgColor = nsColor(rgb: scheme.stripBg)
        box.wantsLayer = true
        box.layer?.backgroundColor = bgColor.cgColor
        box.layer?.cornerRadius = 5.0
        box.layer?.borderWidth = 1.0
        box.layer?.borderColor = nsColor(rgb: scheme.textMuted).withAlphaComponent(0.75).cgColor

        let editFont = NSFont.systemFont(ofSize: 12.2, weight: .medium)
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
        let rightLimit = bounds.width - 14.0
        let btnSpace: CGFloat = 62.0
        let stripEnd = max(startX + 120.0, rightLimit - btnSpace)
        let availW = stripEnd - startX
        let minTabW: CGFloat = 112.0
        let maxTabW: CGFloat = 220.0
        let arrowW: CGFloat = 24.0
        let count = tabs.count
        let totalAtMin = CGFloat(count) * minTabW + CGFloat(max(0, count - 1)) * 2.0
        tabOverflow = count > 0 && totalAtMin > availW + 0.5

        let viewLeft: CGFloat
        let viewRight: CGFloat
        let tabW: CGFloat
        if tabOverflow {
            scrollLeftRect = NSRect(x: startX, y: 8.0, width: arrowW, height: 26.0)
            scrollRightRect = NSRect(x: stripEnd - arrowW, y: 8.0, width: arrowW, height: 26.0)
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
            let r = NSRect(x: x, y: 6.0, width: tabW, height: bounds.height - 6.0)
            let cr = NSRect(x: r.maxX - 24.0, y: r.minY + (r.height - 18.0) * 0.5, width: 18.0, height: 18.0)
            tabRects.append((item.localId, r, cr))
            x += tabW + 2.0
        }
        let groupX = tabOverflow ? (stripEnd + 6.0) : (viewLeft + CGFloat(count) * (tabW + 2.0) + 2.0)
        newBtnRect = NSRect(x: groupX, y: 8.0, width: 26.0, height: 24.0)
        menuBtnRect = NSRect(x: newBtnRect.maxX + 2.0, y: 8.0, width: 22.0, height: 24.0)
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
        computeLayout()
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }

        let pal = TermHudPalette.forTheme(isLight: scheme.isLight)
        nsColor(rgb: scheme.stripBg).setFill()
        bounds.fill()

        // Bottom hairline under inactive region
        pal.hairlineBorder.withAlphaComponent(0.65).setFill()
        NSRect(x: 0, y: bounds.height - 1, width: bounds.width, height: 1).fill()

        let textFont = NSFont.systemFont(ofSize: 12.2, weight: .regular)
        let activeFont = NSFont.systemFont(ofSize: 12.2, weight: .medium)

        let drawOneTab: (Int, TermTabDisplayItem, CGFloat, Bool) -> Void = { idx, item, offsetX, isDragged in
            let entry = self.tabRects[idx]
            let r = entry.rect.offsetBy(dx: offsetX, dy: 0)
            let cr = entry.closeRect.offsetBy(dx: offsetX, dy: 0)
            let isHover = (idx == self.hoveredTabIndex) || isDragged

            if isDragged {
                let path = NSBezierPath(roundedRect: r.insetBy(dx: 0, dy: 1), xRadius: 7, yRadius: 7)
                nsColor(rgb: item.active ? self.scheme.bg : self.scheme.tabHoverBg).setFill()
                path.fill()
                nsColor(rgb: self.scheme.textMuted).withAlphaComponent(0.45).setStroke()
                path.lineWidth = 1.0
                path.stroke()
            } else if item.active {
                let path = NSBezierPath()
                let rad: CGFloat = 8.0
                path.move(to: NSPoint(x: r.minX, y: r.maxY))
                path.line(to: NSPoint(x: r.minX, y: r.minY + rad))
                path.appendArc(withCenter: NSPoint(x: r.minX + rad, y: r.minY + rad), radius: rad, startAngle: 180, endAngle: 270, clockwise: false)
                path.line(to: NSPoint(x: r.maxX - rad, y: r.minY))
                path.appendArc(withCenter: NSPoint(x: r.maxX - rad, y: r.minY + rad), radius: rad, startAngle: 270, endAngle: 0, clockwise: false)
                path.line(to: NSPoint(x: r.maxX, y: r.maxY))
                path.close()
                nsColor(rgb: self.scheme.bg).setFill()
                path.fill()
            } else if isHover {
                let path = NSBezierPath(roundedRect: r.insetBy(dx: 0, dy: 2), xRadius: 7, yRadius: 7)
                nsColor(rgb: self.scheme.tabHoverBg).setFill()
                path.fill()
            }

            // Status indicator dot or spinner
            let dotCx = r.minX + 13.0
            let dotCy = r.midY
            switch item.status {
            case .connecting, .reconnecting:
                ctx.saveGState()
                ctx.setStrokeColor(pal.statusWarning.cgColor)
                ctx.setLineWidth(1.6)
                ctx.addArc(center: CGPoint(x: dotCx, y: dotCy), radius: 4.5,
                           startAngle: self.spinnerAngle, endAngle: self.spinnerAngle + .pi * 1.35, clockwise: false)
                ctx.strokePath()
                ctx.restoreGState()
            case .connected:
                ctx.saveGState()
                ctx.setFillColor(pal.statusSuccess.cgColor)
                ctx.fillEllipse(in: CGRect(x: dotCx - 3.2, y: dotCy - 3.2, width: 6.4, height: 6.4))
                ctx.restoreGState()
            case .detached:
                ctx.saveGState()
                ctx.setFillColor(pal.statusSuccess.withAlphaComponent(0.65).cgColor)
                ctx.fillEllipse(in: CGRect(x: dotCx - 3.2, y: dotCy - 3.2, width: 6.4, height: 6.4))
                ctx.restoreGState()
            case .exited:
                ctx.saveGState()
                ctx.setFillColor(pal.textMuted.cgColor)
                ctx.fillEllipse(in: CGRect(x: dotCx - 3.0, y: dotCy - 3.0, width: 6.0, height: 6.0))
                ctx.restoreGState()
            case .error:
                ctx.saveGState()
                ctx.setFillColor(pal.statusDanger.cgColor)
                ctx.fillEllipse(in: CGRect(x: dotCx - 3.2, y: dotCy - 3.2, width: 6.4, height: 6.4))
                ctx.restoreGState()
            }

            if !item.editing {
                let pStyle = NSMutableParagraphStyle()
                pStyle.lineBreakMode = .byTruncatingTail
                let attrs: [NSAttributedString.Key: Any] = [
                    .font: item.active ? activeFont : textFont,
                    .foregroundColor: nsColor(rgb: item.active ? self.scheme.textPrimary : self.scheme.textMuted),
                    .paragraphStyle: pStyle,
                ]
                let str = item.title as NSString
                let sz = str.size(withAttributes: attrs)
                let textRect = NSRect(x: r.minX + 24.0, y: r.midY - sz.height * 0.5,
                                      width: max(20.0, cr.minX - (r.minX + 28.0)), height: sz.height + 1.0)
                str.draw(in: textRect, withAttributes: attrs)
            }

            // Close X button
            let closeHover = (!isDragged && isHover && self.hoveredTabClose)
            if closeHover {
                let bg = NSBezierPath(roundedRect: cr, xRadius: 4, yRadius: 4)
                pal.rowHoverBg.setFill()
                bg.fill()
            }
            ctx.saveGState()
            ctx.setStrokeColor(nsColor(rgb: closeHover || item.active ? self.scheme.textPrimary : self.scheme.textMuted).cgColor)
            ctx.setLineWidth(1.25)
            ctx.setLineCap(.round)
            let ccx = cr.midX
            let ccy = cr.midY
            ctx.move(to: CGPoint(x: ccx - 3.5, y: ccy - 3.5))
            ctx.addLine(to: CGPoint(x: ccx + 3.5, y: ccy + 3.5))
            ctx.move(to: CGPoint(x: ccx + 3.5, y: ccy - 3.5))
            ctx.addLine(to: CGPoint(x: ccx - 3.5, y: ccy + 3.5))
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

        // New tab '+' button
        if hoveredNew {
            NSBezierPath(roundedRect: newBtnRect, xRadius: 6, yRadius: 6).fill(with: nsColor(rgb: scheme.tabHoverBg))
        }
        ctx.saveGState()
        ctx.setStrokeColor(nsColor(rgb: hoveredNew ? scheme.textPrimary : scheme.textMuted).cgColor)
        ctx.setLineWidth(1.35)
        ctx.setLineCap(.round)
        ctx.move(to: CGPoint(x: newBtnRect.midX - 5.0, y: newBtnRect.midY))
        ctx.addLine(to: CGPoint(x: newBtnRect.midX + 5.0, y: newBtnRect.midY))
        ctx.move(to: CGPoint(x: newBtnRect.midX, y: newBtnRect.midY - 5.0))
        ctx.addLine(to: CGPoint(x: newBtnRect.midX, y: newBtnRect.midY + 5.0))
        ctx.strokePath()
        ctx.restoreGState()

        // Shell dropdown chevron button
        if hoveredMenu {
            NSBezierPath(roundedRect: menuBtnRect, xRadius: 6, yRadius: 6).fill(with: nsColor(rgb: scheme.tabHoverBg))
        }
        ctx.saveGState()
        ctx.setStrokeColor(nsColor(rgb: hoveredMenu ? scheme.textPrimary : scheme.textMuted).cgColor)
        ctx.setLineWidth(1.3)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)
        ctx.move(to: CGPoint(x: menuBtnRect.midX - 4.0, y: menuBtnRect.midY - 1.5))
        ctx.addLine(to: CGPoint(x: menuBtnRect.midX, y: menuBtnRect.midY + 2.5))
        ctx.addLine(to: CGPoint(x: menuBtnRect.midX + 4.0, y: menuBtnRect.midY - 1.5))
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
