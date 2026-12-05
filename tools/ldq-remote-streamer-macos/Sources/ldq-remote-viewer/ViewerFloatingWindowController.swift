import AppKit
import Foundation
import LdqStreamerCore
import MetalKit

/// Borderless always-on-top Picture-in-Picture mini-window (`悬浮小窗`) with edge docking.
final class ViewerFloatingWindowController: NSObject {
    private var window: NSPanel?
    private var mtkView: MTKView?
    private(set) var renderer: MetalVideoRenderer?

    private var headerBar: NSView?
    private var titleLabel: NSTextField?
    private var metaLabel: NSTextField?
    private var dockPillView: NSView?
    private var dockPillLabel: NSTextField?

    private var isLargeSize: Bool = false
    private var dockEdge: FloatingDockEdge = .none
    private var undockedPeekOrigin: NSPoint?
    private var hoverTrackingArea: NSTrackingArea?
    private var headerHovered: Bool = false
    private var hideHeaderWorkItem: DispatchWorkItem?
    private var streamAspectRatio: Double = 16.0 / 9.0
    private var palette: HudPalette = .dark

    var onRestoreMainWindow: (() -> Void)?
    var onDisconnectRequested: (() -> Void)?

    var isVisible: Bool {
        window?.isVisible ?? false
    }

    func show(
        streamWidth: Int,
        streamHeight: Int,
        title: String,
        meta: String,
        palette: HudPalette
    ) {
        self.palette = palette
        if streamWidth > 0 && streamHeight > 0 {
            streamAspectRatio = Double(streamWidth) / Double(streamHeight)
        }
        ensureWindowCreated()
        updateThemeAndText(title: title, meta: meta, palette: palette)
        applySizeAndPlacement(resetToBottomRight: true)
        window?.makeKeyAndOrderFront(nil)
    }

    func hide() {
        hideHeaderWorkItem?.cancel()
        dockEdge = .none
        undockedPeekOrigin = nil
        window?.orderOut(nil)
    }

    func updateVideoAspect(width: Int, height: Int) {
        guard width > 0 && height > 0 else { return }
        streamAspectRatio = Double(width) / Double(height)
        renderer?.updateStreamSize(width: width, height: height)
        if isVisible {
            applySizeAndPlacement(resetToBottomRight: false)
        }
    }

    func updateTelemetry(title: String, meta: String, palette: HudPalette) {
        self.palette = palette
        guard isVisible else { return }
        updateThemeAndText(title: title, meta: meta, palette: palette)
    }

    // MARK: - Private Construction & Interactions

    private func ensureWindowCreated() {
        if window != nil { return }

        let panel = FloatingDragPanel(
            contentRect: NSRect(x: 100, y: 100, width: 380, height: 220),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        panel.level = .floating
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.hidesOnDeactivate = false

        let root = FloatingContainerView()
        root.wantsLayer = true
        root.layer?.cornerRadius = 12
        root.layer?.masksToBounds = true
        root.layer?.backgroundColor = NSColor.black.cgColor
        root.layer?.borderWidth = 1.2
        root.layer?.borderColor = palette.border.cgColor
        root.onDragMoved = { [weak self, weak panel] delta in
            guard let self, let panel else { return }
            if self.dockEdge != .none {
                self.dockEdge = .none
                self.undockedPeekOrigin = nil
                self.dockPillView?.isHidden = true
            }
            var f = panel.frame
            f.origin.x += delta.x
            f.origin.y += delta.y
            panel.setFrameOrigin(f.origin)
        }
        root.onDragEnded = { [weak self] in
            self?.snapAfterDrag()
        }
        root.onHoverChanged = { [weak self] inside in
            self?.handleHoverChanged(inside: inside)
        }
        root.onDoubleClick = { [weak self] in
            self?.onRestoreMainWindow?()
        }

        let mv = PassivePiPMTKView(frame: root.bounds, device: MTLCreateSystemDefaultDevice())
        mv.autoresizingMask = [.width, .height]
        root.addSubview(mv)
        mtkView = mv
        renderer = MetalVideoRenderer(mtkView: mv)

        // Header overlay bar (shown on hover)
        let header = NSView()
        header.wantsLayer = true
        header.layer?.backgroundColor = NSColor.black.withAlphaComponent(0.72).cgColor
        header.translatesAutoresizingMaskIntoConstraints = false

        let titleLbl = HudUiFactory.makeLabel("LDQ远程", size: 11.5, weight: .semibold, color: .white)
        let metaLbl = HudUiFactory.makeLabel("", size: 10.5, weight: .regular, color: NSColor(white: 0.82, alpha: 1))

        let textStack = NSStackView(views: [titleLbl, metaLbl])
        textStack.orientation = .horizontal
        textStack.spacing = 6
        textStack.translatesAutoresizingMaskIntoConstraints = false

        let toggleSizeBtn = CallbackButton.pill("大小", palette: .dark, fontSize: 10.5, cornerRadius: 5) { [weak self] in
            self?.toggleSizePreset()
        }
        let restoreBtn = CallbackButton.pill("还原", palette: .dark, accentFill: true, fontSize: 10.5, cornerRadius: 5) { [weak self] in
            self?.onRestoreMainWindow?()
        }
        let closeBtn = CallbackButton.pill("断开", palette: .dark, destructive: true, fontSize: 10.5, cornerRadius: 5) { [weak self] in
            self?.onDisconnectRequested?()
        }

        let btnStack = NSStackView(views: [toggleSizeBtn, restoreBtn, closeBtn])
        btnStack.orientation = .horizontal
        btnStack.spacing = 4
        btnStack.translatesAutoresizingMaskIntoConstraints = false

        header.addSubview(textStack)
        header.addSubview(btnStack)
        root.addSubview(header)

        // Edge dock peek pill shown when window slides partially off-screen
        let peekPill = NSView()
        peekPill.wantsLayer = true
        peekPill.layer?.backgroundColor = palette.surfaceElevated.withAlphaComponent(0.94).cgColor
        peekPill.layer?.borderColor = palette.borderStrong.cgColor
        peekPill.layer?.borderWidth = 1
        peekPill.layer?.cornerRadius = 8
        peekPill.isHidden = true
        peekPill.translatesAutoresizingMaskIntoConstraints = false
        let peekLbl = HudUiFactory.makeLabel("悬浮", size: 11, weight: .semibold, color: palette.textPrimary)
        peekLbl.alignment = .center
        peekPill.addSubview(peekLbl)
        root.addSubview(peekPill)

        NSLayoutConstraint.activate([
            header.topAnchor.constraint(equalTo: root.topAnchor),
            header.leadingAnchor.constraint(equalTo: root.leadingAnchor),
            header.trailingAnchor.constraint(equalTo: root.trailingAnchor),
            header.heightAnchor.constraint(equalToConstant: 34),

            textStack.leadingAnchor.constraint(equalTo: header.leadingAnchor, constant: 10),
            textStack.centerYAnchor.constraint(equalTo: header.centerYAnchor),
            textStack.trailingAnchor.constraint(lessThanOrEqualTo: btnStack.leadingAnchor, constant: -8),

            btnStack.trailingAnchor.constraint(equalTo: header.trailingAnchor, constant: -8),
            btnStack.centerYAnchor.constraint(equalTo: header.centerYAnchor),

            peekPill.centerYAnchor.constraint(equalTo: root.centerYAnchor),
            peekPill.widthAnchor.constraint(equalToConstant: 28),
            peekPill.heightAnchor.constraint(equalToConstant: 72),

            peekLbl.centerXAnchor.constraint(equalTo: peekPill.centerXAnchor),
            peekLbl.centerYAnchor.constraint(equalTo: peekPill.centerYAnchor),
        ])

        titleLabel = titleLbl
        metaLabel = metaLbl
        headerBar = header
        dockPillView = peekPill
        dockPillLabel = peekLbl

        panel.contentView = root
        self.window = panel
    }

    private func updateThemeAndText(title: String, meta: String, palette: HudPalette) {
        titleLabel?.stringValue = title.isEmpty ? "LDQ远程" : title
        metaLabel?.stringValue = meta
        window?.contentView?.layer?.borderColor = palette.border.cgColor
    }

    private func toggleSizePreset() {
        isLargeSize.toggle()
        applySizeAndPlacement(resetToBottomRight: false)
    }

    private func applySizeAndPlacement(resetToBottomRight: Bool) {
        guard let panel = window else { return }
        let screen = panel.screen ?? NSScreen.main
        let work = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let dims = computeFloatingWindowSize(
            workWidth: Double(work.width),
            workHeight: Double(work.height),
            streamAspectRatio: streamAspectRatio,
            large: isLargeSize
        )

        let targetOrigin: NSPoint
        if resetToBottomRight {
            targetOrigin = NSPoint(
                x: work.maxX - CGFloat(dims.width) - 24,
                y: work.minY + 24
            )
            dockEdge = .none
            dockPillView?.isHidden = true
        } else {
            let cur = panel.frame
            let x = min(max(cur.minX, work.minX + 12), max(work.minX + 12, work.maxX - CGFloat(dims.width) - 12))
            let y = min(max(cur.minY, work.minY + 12), max(work.minY + 12, work.maxY - CGFloat(dims.height) - 12))
            targetOrigin = NSPoint(x: x, y: y)
        }

        let targetRect = NSRect(origin: targetOrigin, size: NSSize(width: dims.width, height: dims.height))
        panel.setFrame(targetRect, display: true, animate: true)
    }

    private func snapAfterDrag() {
        guard let panel = window else { return }
        let screen = panel.screen ?? NSScreen.main
        let work = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let f = panel.frame
        let decision = decideFloatingReleaseTarget(
            currentX: Double(f.minX),
            currentY: Double(f.minY),
            winW: Double(f.width),
            winH: Double(f.height),
            workMinX: Double(work.minX),
            workMinY: Double(work.minY),
            workW: Double(work.width),
            workH: Double(work.height)
        )
        dockEdge = decision.dockEdge
        let targetOrigin = NSPoint(x: decision.targetX, y: decision.targetY)
        panel.animator().setFrameOrigin(targetOrigin)

        if let peekPill = dockPillView {
            peekPill.isHidden = (dockEdge == .none)
            if dockEdge == .left {
                peekPill.frame = NSRect(x: f.width - 28, y: (f.height - 72) * 0.5, width: 28, height: 72)
                dockPillLabel?.stringValue = "›"
            } else if dockEdge == .right {
                peekPill.frame = NSRect(x: 0, y: (f.height - 72) * 0.5, width: 28, height: 72)
                dockPillLabel?.stringValue = "‹"
            }
        }
    }

    private func handleHoverChanged(inside: Bool) {
        headerHovered = inside
        hideHeaderWorkItem?.cancel()

        if inside {
            NSAnimationContext.runAnimationGroup { ctx in
                ctx.duration = 0.15
                headerBar?.animator().alphaValue = 1.0
            }
            if dockEdge != .none, let panel = window {
                let screen = panel.screen ?? NSScreen.main
                let work = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
                let f = panel.frame
                let revealedX: CGFloat = (dockEdge == .left)
                    ? (work.minX + 10)
                    : (work.maxX - f.width - 10)
                panel.animator().setFrameOrigin(NSPoint(x: revealedX, y: f.minY))
                dockPillView?.isHidden = true
            }
        } else {
            let workItem = DispatchWorkItem { [weak self] in
                guard let self, !self.headerHovered else { return }
                NSAnimationContext.runAnimationGroup { ctx in
                    ctx.duration = 0.2
                    self.headerBar?.animator().alphaValue = 0.0
                }
                if self.dockEdge != .none, let panel = self.window {
                    let screen = panel.screen ?? NSScreen.main
                    let work = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
                    let f = panel.frame
                    let peekX: CGFloat = (self.dockEdge == .left)
                        ? (work.minX - (f.width - 30))
                        : (work.maxX - 30)
                    panel.animator().setFrameOrigin(NSPoint(x: peekX, y: f.minY))
                    self.dockPillView?.isHidden = false
                }
            }
            hideHeaderWorkItem = workItem
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.45, execute: workItem)
        }
    }
}

private final class FloatingDragPanel: NSPanel {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
}

private final class PassivePiPMTKView: MTKView {
    override func hitTest(_ point: NSPoint) -> NSView? {
        _ = point
        return nil
    }
}

private final class FloatingContainerView: NSView {
    var onDragMoved: ((NSPoint) -> Void)?
    var onDragEnded: (() -> Void)?
    var onHoverChanged: ((Bool) -> Void)?
    var onDoubleClick: (() -> Void)?

    private var lastScreenPoint: NSPoint?
    private var dragging: Bool = false
    private var hoverArea: NSTrackingArea?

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
        onHoverChanged?(true)
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        if !dragging {
            onHoverChanged?(false)
        }
    }

    override func mouseDown(with event: NSEvent) {
        if event.clickCount >= 2 {
            onDoubleClick?()
            return
        }
        guard let win = window else { return }
        let winPt = event.locationInWindow
        let screenPt = win.convertPoint(toScreen: winPt)
        lastScreenPoint = screenPt
        dragging = true
    }

    override func mouseDragged(with event: NSEvent) {
        guard dragging, let win = window, let prev = lastScreenPoint else { return }
        let cur = win.convertPoint(toScreen: event.locationInWindow)
        let delta = NSPoint(x: cur.x - prev.x, y: cur.y - prev.y)
        lastScreenPoint = cur
        onDragMoved?(delta)
    }

    override func mouseUp(with event: NSEvent) {
        _ = event
        guard dragging else { return }
        dragging = false
        lastScreenPoint = nil
        onDragEnded?()
    }
}
