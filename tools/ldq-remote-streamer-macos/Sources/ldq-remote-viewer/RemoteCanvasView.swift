import AppKit
import Carbon
import Foundation
import LdqStreamerCore
import MetalKit
import UniformTypeIdentifiers

/// Interactive Metal remote display canvas implementing Retina cursor rendering,
/// mouse/wheel forwarding, hybrid hardware scancode + `NSTextInputClient` IME input, and drag-and-drop file upload.
final class RemoteCanvasView: MTKView, NSTextInputClient {
    weak var streamClient: DirectStreamClient?
    var hudHitTest: ((NSPoint) -> Bool)?
    var isPanelOpenProvider: (() -> Bool)?
    var isViewOnlyProvider: (() -> Bool)?
    var isInterceptActiveProvider: (() -> Bool)?
    var onFilesDropped: (([String]) -> Void)?
    var onLocalCursorActivity: (() -> Void)?
    var onCanvasClicked: (() -> Void)?
    var onImeCompositionChanged: ((_ text: String, _ cursorUtf16Offset: Int, _ avoidRectAppKit: ViewerWindowRect, _ viewSize: NSSize) -> Void)?

    // Cursor state
    private var trackingArea: NSTrackingArea?
    private var activeNSCursor: NSCursor = .arrow
    private var cursorCacheKey: UInt64 = 0
    private var cursorHidden: Bool = false
    private var pointerInsideCanvas: Bool = false
    private var pointerOverHud: Bool = false
    private var lastCursorState: CursorSpriteRenderState?
    private var lastRemoteScalePercent: Int = 0
    private var lastRemoteCursorRefHeightPx: Int = 0
    private var cachedLocalCursorScale: Double = 1.0
    private var cachedLocalArrowVisPt: Double = 18.5
    private var lastLocalCursorMetricMs: Int64 = 0
    private static let invisibleCursor: NSCursor = {
        let img = NSImage(size: NSSize(width: 2, height: 2))
        img.lockFocus()
        NSColor.clear.set()
        NSRect(origin: .zero, size: img.size).fill()
        img.unlockFocus()
        return NSCursor(image: img, hotSpot: NSPoint(x: 1, y: 1))
    }()

    // Drag-and-drop visual highlight
    private var isDragTargeted: Bool = false {
        didSet { needsDisplay = true }
    }

    // Keyboard & IME state
    private var scancodeDownByMacKeyCode: [UInt16: WinScancode] = [:]
    private var modifierDownState: [UInt16: Bool] = [:]
    private var markedTextStorage = NSMutableAttributedString()
    private var selectedRangeStorage = NSRange(location: 0, length: 0)
    private var markedRangeStorage = NSRange(location: NSNotFound, length: 0)
    private var remoteCaret: DirectStreamCaretPos = DirectStreamCaretPos(valid: false, x: 0, y: 0, height: 18)
    private var lastImeClickAnchor: (x: UInt16, y: UInt16)?
    private var imeDidConsumeCurrentEvent: Bool = false

    // Fractional smooth scroll accumulators for precision trackpads
    private var scrollAccumX: Double = 0
    private var scrollAccumY: Double = 0
    private var androidLeftDragFilter = AndroidLeftDragBoundsFilter()
    private var inputSourceObserver: NSObjectProtocol?
    private var lastChineseInputSourceID: String?
    private var lastEnglishInputSourceID: String?

    override init(frame frameRect: NSRect, device: MTLDevice?) {
        super.init(frame: frameRect, device: device ?? MTLCreateSystemDefaultDevice())
        commonInit()
    }

    required init(coder: NSCoder) {
        super.init(coder: coder)
        commonInit()
    }

    deinit {
        if let obs = inputSourceObserver {
            DistributedNotificationCenter.default().removeObserver(obs)
            inputSourceObserver = nil
        }
    }

    private func commonInit() {
        wantsLayer = true
        autoResizeDrawable = true
        layerContentsPlacement = .scaleAxesIndependently
        registerForDraggedTypes([.fileURL])
        let distName = NSNotification.Name(kTISNotifySelectedKeyboardInputSourceChanged as String)
        inputSourceObserver = DistributedNotificationCenter.default().addObserver(
            forName: distName,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.syncControllerImeState()
        }
    }

    override var acceptsFirstResponder: Bool { true }
    override var mouseDownCanMoveWindow: Bool { false }

    override func becomeFirstResponder() -> Bool {
        let ok = super.becomeFirstResponder()
        if ok {
            syncControllerImeState()
        }
        return ok
    }

    override func resignFirstResponder() -> Bool {
        let ok = super.resignFirstResponder()
        if ok {
            streamClient?.sendControllerImeState(.unknown)
        }
        return ok
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let existing = trackingArea {
            removeTrackingArea(existing)
        }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseEnteredAndExited, .mouseMoved, .cursorUpdate, .activeInKeyWindow, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        trackingArea = area
    }

    override func resetCursorRects() {
        let targetCursor: NSCursor = isInputBlocked() ? .arrow : (cursorHidden ? Self.invisibleCursor : activeNSCursor)
        addCursorRect(bounds, cursor: targetCursor)
    }

    override func cursorUpdate(with event: NSEvent) {
        let overHud = panelIsBlockingInput() || pointHitsHud(event)
        pointerOverHud = overHud
        if overHud {
            super.cursorUpdate(with: event)
            return
        }
        if isViewOnlyBlocked() {
            NSCursor.arrow.set()
            return
        }
        (cursorHidden ? Self.invisibleCursor : activeNSCursor).set()
    }

    override func viewDidChangeBackingProperties() {
        super.viewDidChangeBackingProperties()
        let scale = window?.backingScaleFactor ?? 2.0
        drawableSize = NSSize(
            width: max(1.0, bounds.width * scale),
            height: max(1.0, bounds.height * scale)
        )
        invalidateLocalCursorMetricsCache()
        if let st = lastCursorState {
            applyRemoteCursorState(
                st,
                remoteScalePercent: lastRemoteScalePercent,
                remoteCursorRefHeightPx: lastRemoteCursorRefHeightPx
            )
        }
        draw()
    }

    override func setFrameSize(_ newSize: NSSize) {
        (layer as? CAMetalLayer)?.presentsWithTransaction = (window?.inLiveResize == true)
        super.setFrameSize(newSize)
        let scale = window?.backingScaleFactor ?? 2.0
        let targetW = max(1.0, newSize.width * scale)
        let targetH = max(1.0, newSize.height * scale)
        if abs(drawableSize.width - targetW) >= 0.5 || abs(drawableSize.height - targetH) >= 0.5 {
            drawableSize = NSSize(width: targetW, height: targetH)
        }
    }

    // MARK: - Remote Cursor & Caret Updates

    func refreshCursorAfterViewOnlyChange() {
        window?.invalidateCursorRects(for: self)
        if pointerInsideCanvas, !pointerOverHud, let win = window, win.isKeyWindow {
            if isInputBlocked() {
                NSCursor.arrow.set()
            } else {
                (cursorHidden ? Self.invisibleCursor : activeNSCursor).set()
            }
        }
    }

    func invalidateLocalCursorMetricsCache() {
        lastLocalCursorMetricMs = 0
    }

    func resetRemoteCursorState() {
        cursorCacheKey = 0
        cursorHidden = false
        activeNSCursor = .arrow
        lastCursorState = nil
        lastRemoteScalePercent = 0
        lastRemoteCursorRefHeightPx = 0
        remoteCaret = DirectStreamCaretPos(valid: false, x: 0, y: 0, height: 18)
        lastImeClickAnchor = nil
        invalidateLocalCursorMetricsCache()
        window?.invalidateCursorRects(for: self)
    }

    func updateRemoteCursorMetrics(remoteScalePercent: Int, remoteCursorRefHeightPx: Int) {
        let changed = (remoteScalePercent != lastRemoteScalePercent || remoteCursorRefHeightPx != lastRemoteCursorRefHeightPx)
        lastRemoteScalePercent = remoteScalePercent
        lastRemoteCursorRefHeightPx = remoteCursorRefHeightPx
        if changed, let st = lastCursorState {
            applyRemoteCursorState(
                st,
                remoteScalePercent: remoteScalePercent,
                remoteCursorRefHeightPx: remoteCursorRefHeightPx
            )
        }
    }

    func applyRemoteCursorState(
        _ state: CursorSpriteRenderState,
        remoteScalePercent: Int,
        remoteCursorRefHeightPx: Int = 0
    ) {
        lastCursorState = state
        lastRemoteScalePercent = remoteScalePercent
        lastRemoteCursorRefHeightPx = remoteCursorRefHeightPx
        if !state.visible {
            if !cursorHidden {
                cursorHidden = true
                window?.invalidateCursorRects(for: self)
                if pointerInsideCanvas, !pointerOverHud, !panelIsBlockingInput(), let win = window, win.isKeyWindow {
                    Self.invisibleCursor.set()
                }
            }
            return
        }
        if cursorHidden {
            cursorHidden = false
            window?.invalidateCursorRects(for: self)
            if pointerInsideCanvas, !pointerOverHud, !isInputBlocked(), let win = window, win.isKeyWindow {
                activeNSCursor.set()
            }
        }

        guard state.width > 0, state.height > 0, !state.rgba.isEmpty else {
            return
        }
        let backing = Double(window?.backingScaleFactor ?? 2.0)
        let localMetrics = resolvedLocalCursorMetrics()
        let localCursorScale = localMetrics.scale
        let localArrowVisPt = localMetrics.arrowVisPt
        let scaleBucket = UInt64((localCursorScale * 100.0).rounded())
        let refBucket = UInt64(max(0, remoteCursorRefHeightPx))
        let localRefBucket = UInt64((localArrowVisPt * 10.0).rounded())
        let key = state.cacheKey
            ^ UInt64(max(0, remoteScalePercent))
            ^ (UInt64(backing * 100) << 8)
            ^ (scaleBucket << 16)
            ^ (refBucket << 28)
            ^ (localRefBucket << 40)
        guard key != cursorCacheKey else { return }
        cursorCacheKey = key

        let visBounds = measureCursorVisibleBounds(
            rgba: state.rgba,
            width: state.width,
            height: state.height
        )
        let layout = computeNormalizedCursorLayout(
            srcWidth: state.width,
            srcHeight: state.height,
            hotX: state.hotX,
            hotY: state.hotY,
            localBackingScale: backing,
            remoteScalePercent: remoteScalePercent,
            visibleWidth: visBounds.width,
            visibleHeight: visBounds.height,
            localCursorScale: localCursorScale,
            remoteCursorRefHeightPx: remoteCursorRefHeightPx,
            localCursorRefHeightPt: localArrowVisPt
        )

        if let image = buildCursorNSImage(
            rgba: state.rgba,
            pixelWidth: state.width,
            pixelHeight: state.height,
            pointWidth: layout.width,
            pointHeight: layout.height
        ) {
            activeNSCursor = NSCursor(
                image: image,
                hotSpot: NSPoint(x: layout.hotX, y: layout.hotY)
            )
            window?.invalidateCursorRects(for: self)
            if pointerInsideCanvas, !pointerOverHud, !isInputBlocked(), let win = window, win.isKeyWindow {
                activeNSCursor.set()
            }
        }
    }

    func updateRemoteCaret(_ caret: DirectStreamCaretPos) {
        if remoteCaret != caret {
            remoteCaret = caret
            inputContext?.invalidateCharacterCoordinates()
            if hasMarkedText() {
                emitImeCompositionChanged()
            }
        }
    }

    func syncCapsLockStateFromSystem() {
        modifierDownState[0x39] = NSEvent.modifierFlags.contains(.capsLock)
        syncControllerImeState()
    }

    func syncControllerImeState() {
        guard let client = streamClient, client.currentConfigSnapshot().isHostAndroid else { return }
        let focused = (window?.isKeyWindow == true)
            && NSApp.isActive
            && !isInputBlocked()
            && (window?.firstResponder === self)
        if !focused {
            client.sendControllerImeState(.unknown)
            return
        }
        let state = Self.currentControllerHostImeState()
        if let curRef = TISCopyCurrentKeyboardInputSource()?.takeRetainedValue(),
           let idRef = TISGetInputSourceProperty(curRef, kTISPropertyInputSourceID) {
            let sid = Unmanaged<CFString>.fromOpaque(idRef).takeUnretainedValue() as String
            if state.mode == .chinese {
                lastChineseInputSourceID = sid
            } else if state.mode == .english {
                lastEnglishInputSourceID = sid
            }
        }
        client.sendControllerImeState(state)
    }

    func toggleControllerImeMode(requestedMode: HostImeInputMode) {
        guard let client = streamClient, client.currentConfigSnapshot().isHostAndroid else { return }
        let focused = (window?.isKeyWindow == true)
            && NSApp.isActive
            && !isInputBlocked()
            && (window?.firstResponder === self)
        guard focused else { return }

        let curState = Self.currentControllerHostImeState()
        let desired = resolveImeToggleTargetMode(requested: requestedMode, current: curState.mode)

        let filter: CFDictionary = [
            kTISPropertyInputSourceCategory as String: kTISCategoryKeyboardInputSource as Any,
            kTISPropertyInputSourceIsSelectCapable as String: kCFBooleanTrue as Any,
            kTISPropertyInputSourceIsEnabled as String: kCFBooleanTrue as Any,
        ] as CFDictionary

        var rawList: [TISInputSource] = []
        if let cfList = TISCreateInputSourceList(filter, false)?.takeRetainedValue() as? [TISInputSource] {
            rawList = cfList
        }

        var currentSourceID: String?
        if let curRef = TISCopyCurrentKeyboardInputSource()?.takeRetainedValue(),
           let idRef = TISGetInputSourceProperty(curRef, kTISPropertyInputSourceID) {
            currentSourceID = Unmanaged<CFString>.fromOpaque(idRef).takeUnretainedValue() as String
        }

        var candidates: [MacInputSourceCandidate] = []
        var sourceByID: [String: TISInputSource] = [:]
        for src in rawList {
            guard let idRef = TISGetInputSourceProperty(src, kTISPropertyInputSourceID) else { continue }
            let sid = Unmanaged<CFString>.fromOpaque(idRef).takeUnretainedValue() as String
            var mid: String?
            if let modeRef = TISGetInputSourceProperty(src, kTISPropertyInputModeID) {
                mid = Unmanaged<CFString>.fromOpaque(modeRef).takeUnretainedValue() as String
            }
            var isLayout = false
            if let typeRef = TISGetInputSourceProperty(src, kTISPropertyInputSourceType) {
                let typeStr = Unmanaged<CFString>.fromOpaque(typeRef).takeUnretainedValue() as String
                isLayout = (typeStr == (kTISTypeKeyboardLayout as String))
            }
            var langs: [String] = []
            if let langsRef = TISGetInputSourceProperty(src, kTISPropertyInputSourceLanguages),
               let arr = Unmanaged<CFArray>.fromOpaque(langsRef).takeUnretainedValue() as? [String] {
                langs = arr
            }
            let mode = classifyMacInputSourceImeMode(
                sourceID: sid,
                inputModeID: mid,
                isKeyboardLayout: isLayout,
                languages: langs
            )
            candidates.append(MacInputSourceCandidate(sourceID: sid, mode: mode))
            sourceByID[sid] = src
        }

        if let curID = currentSourceID {
            if curState.mode == .chinese {
                lastChineseInputSourceID = curID
            } else if curState.mode == .english {
                lastEnglishInputSourceID = curID
            }
        }

        if let picked = selectPreferredMacInputSourceCandidate(
            desiredMode: desired,
            currentSourceID: currentSourceID,
            lastChineseSourceID: lastChineseInputSourceID,
            lastEnglishSourceID: lastEnglishInputSourceID,
            candidates: candidates
        ), let targetSrc = sourceByID[picked.sourceID] {
            TISSelectInputSource(targetSrc)
        } else if desired == .english,
                  let ascii = TISCopyCurrentASCIICapableKeyboardInputSource()?.takeRetainedValue() {
            TISSelectInputSource(ascii)
        }
        syncControllerImeState()
    }

    func clearAllInputState() {
        releaseAndroidLeftDragIfActive()
        let capsState = modifierDownState[0x39]
        scancodeDownByMacKeyCode.removeAll()
        modifierDownState.removeAll()
        if let capsState {
            modifierDownState[0x39] = capsState
        }
        markedTextStorage = NSMutableAttributedString()
        markedRangeStorage = NSRange(location: NSNotFound, length: 0)
        selectedRangeStorage = NSRange(location: 0, length: 0)
        inputContext?.discardMarkedText()
        emitImeCompositionChanged()
        scrollAccumX = 0
        scrollAccumY = 0
        streamClient?.releaseAllHeldInputs()
    }

    func handleInterceptedCGKey(keyCode: UInt16, isDown: Bool, isRepeat: Bool) {
        _ = isRepeat
        guard !isInputBlocked(), let client = streamClient else { return }
        let swap = client.currentConfigSnapshot().swapCmdCtrl
        guard let sc = ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: keyCode, swapCmdCtrl: swap) else {
            return
        }
        if isDown {
            scancodeDownByMacKeyCode[keyCode] = sc
        } else {
            scancodeDownByMacKeyCode.removeValue(forKey: keyCode)
        }
        client.sendKey(scancode: sc, isDown: isDown)
    }

    func handleInterceptedCGFlags(keyCode: UInt16, flagsRaw: UInt64) {
        syncModifierKeyChange(keyCode: keyCode, flagsRaw: flagsRaw)
    }

    // MARK: - Mouse & Scroll Events

    override func mouseEntered(with event: NSEvent) {
        pointerInsideCanvas = true
        pointerOverHud = isInputBlocked() || pointHitsHud(event)
        invalidateLocalCursorMetricsCache()
        if let st = lastCursorState {
            applyRemoteCursorState(
                st,
                remoteScalePercent: lastRemoteScalePercent,
                remoteCursorRefHeightPx: lastRemoteCursorRefHeightPx
            )
        }
        window?.invalidateCursorRects(for: self)
        if !pointerOverHud, let win = window, win.isKeyWindow {
            (cursorHidden ? Self.invisibleCursor : activeNSCursor).set()
        } else if isViewOnlyBlocked(), !panelIsBlockingInput(), !pointHitsHud(event), let win = window, win.isKeyWindow {
            NSCursor.arrow.set()
        }
        if !isInputBlocked() {
            forwardMouseMove(event, leftButtonDown: (NSEvent.pressedMouseButtons & 1) != 0)
        } else {
            releaseAndroidLeftDragIfActive()
        }
    }

    override func mouseExited(with event: NSEvent) {
        _ = event
        pointerInsideCanvas = false
        pointerOverHud = false
    }

    override func mouseMoved(with event: NSEvent) {
        onLocalCursorActivity?()
        let wasInside = pointerInsideCanvas
        let wasOverHud = pointerOverHud
        pointerInsideCanvas = true
        if isInputBlocked() || pointHitsHud(event) {
            pointerOverHud = true
            if isInputBlocked() {
                releaseAndroidLeftDragIfActive()
            }
            return
        }
        pointerOverHud = false
        if (!wasInside || wasOverHud), let win = window, win.isKeyWindow {
            (cursorHidden ? Self.invisibleCursor : activeNSCursor).set()
        }
        forwardMouseMove(event, leftButtonDown: (NSEvent.pressedMouseButtons & 1) != 0)
    }

    override func mouseDragged(with event: NSEvent) {
        pointerInsideCanvas = true
        pointerOverHud = isInputBlocked()
        guard !pointerOverHud else {
            releaseAndroidLeftDragIfActive()
            return
        }
        if cursorHidden, let win = window, win.isKeyWindow {
            Self.invisibleCursor.set()
        }
        forwardMouseMove(event, leftButtonDown: true)
    }

    override func rightMouseDragged(with event: NSEvent) {
        pointerInsideCanvas = true
        pointerOverHud = isInputBlocked()
        guard !pointerOverHud else {
            releaseAndroidLeftDragIfActive()
            return
        }
        if cursorHidden, let win = window, win.isKeyWindow {
            Self.invisibleCursor.set()
        }
        forwardMouseMove(event, leftButtonDown: (NSEvent.pressedMouseButtons & 1) != 0)
    }

    override func otherMouseDragged(with event: NSEvent) {
        pointerInsideCanvas = true
        pointerOverHud = isInputBlocked()
        guard !pointerOverHud else {
            releaseAndroidLeftDragIfActive()
            return
        }
        if cursorHidden, let win = window, win.isKeyWindow {
            Self.invisibleCursor.set()
        }
        forwardMouseMove(event, leftButtonDown: (NSEvent.pressedMouseButtons & 1) != 0)
    }

    override func mouseDown(with event: NSEvent) {
        window?.makeFirstResponder(self)
        guard !isInputBlocked(), !pointHitsHud(event) else {
            releaseAndroidLeftDragIfActive()
            return
        }
        onCanvasClicked?()
        forwardMouseButton(button: 1, isDown: true, event: event)
    }

    override func mouseUp(with event: NSEvent) {
        guard !isInputBlocked() else {
            releaseAndroidLeftDragIfActive()
            return
        }
        forwardMouseButton(button: 1, isDown: false, event: event)
    }

    override func rightMouseDown(with event: NSEvent) {
        window?.makeFirstResponder(self)
        guard !isInputBlocked(), !pointHitsHud(event) else { return }
        onCanvasClicked?()
        forwardMouseButton(button: 2, isDown: true, event: event)
    }

    override func rightMouseUp(with event: NSEvent) {
        guard !isInputBlocked() else { return }
        forwardMouseButton(button: 2, isDown: false, event: event)
    }

    override func otherMouseDown(with event: NSEvent) {
        window?.makeFirstResponder(self)
        guard !isInputBlocked(), !pointHitsHud(event) else { return }
        onCanvasClicked?()
        if let btn = mapOtherMouseButton(event.buttonNumber) {
            forwardMouseButton(button: btn, isDown: true, event: event)
        }
    }

    override func otherMouseUp(with event: NSEvent) {
        guard !isInputBlocked() else { return }
        if let btn = mapOtherMouseButton(event.buttonNumber) {
            forwardMouseButton(button: btn, isDown: false, event: event)
        }
    }

    override func scrollWheel(with event: NSEvent) {
        guard !isInputBlocked(), !pointHitsHud(event) else { return }
        if event.phase == .ended || event.phase == .cancelled {
            scrollAccumX = 0
            scrollAccumY = 0
        }
        // DirectStream scroll uses +dy = up, +dx = right; NSEvent reports +scrollingDeltaX = left!
        if event.hasPreciseScrollingDeltas {
            scrollAccumY += event.scrollingDeltaY * 4.0
            scrollAccumX += (-event.scrollingDeltaX) * 4.0
            let dy = Int16(clamping: Int(scrollAccumY.rounded(.towardZero)))
            let dx = Int16(clamping: Int(scrollAccumX.rounded(.towardZero)))
            scrollAccumY -= Double(dy)
            scrollAccumX -= Double(dx)
            streamClient?.sendMouseScroll(dx: dx, dy: dy)
        } else {
            let rawY = min(1200.0, max(-1200.0, event.scrollingDeltaY * 120.0))
            let rawX = min(1200.0, max(-1200.0, (-event.scrollingDeltaX) * 120.0))
            let dy = Int16(clamping: Int(rawY.rounded()))
            let dx = Int16(clamping: Int(rawX.rounded()))
            streamClient?.sendMouseScroll(dx: dx, dy: dy)
        }
    }

    // MARK: - Keyboard & Hybrid IME Input

    override func performKeyEquivalent(with event: NSEvent) -> Bool {
        guard !isInputBlocked(),
              let client = streamClient,
              window?.firstResponder === self else {
            return super.performKeyEquivalent(with: event)
        }
        // Only intercept Command/Control key equivalents when intercept mode is enabled & unpaused;
        // otherwise keep native macOS Cmd+Q/Cmd+W/Ctrl+Cmd+F local window shortcuts intact.
        let interceptActive = isInterceptActiveProvider?() ?? client.currentConfigSnapshot().interceptSystemKeys
        guard interceptActive else {
            return super.performKeyEquivalent(with: event)
        }
        let swap = client.currentConfigSnapshot().swapCmdCtrl
        if let sc = ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: event.keyCode, swapCmdCtrl: swap) {
            scancodeDownByMacKeyCode[event.keyCode] = sc
            client.sendKey(scancode: sc, isDown: true)
            return true
        }
        return super.performKeyEquivalent(with: event)
    }

    override func flagsChanged(with event: NSEvent) {
        guard !isInputBlocked() else {
            super.flagsChanged(with: event)
            return
        }
        syncModifierKeyChange(keyCode: event.keyCode, flagsRaw: UInt64(event.modifierFlags.rawValue))
        syncControllerImeState()
    }

    override func keyDown(with event: NSEvent) {
        guard !isInputBlocked(), let client = streamClient else {
            return
        }
        syncControllerImeState()
        let mods = event.modifierFlags
        let swap = client.currentConfigSnapshot().swapCmdCtrl
        let inputInfo = Self.currentKeyboardInputSourceInfo()
        let userDataTag = event.cgEvent?.getIntegerValueField(.eventSourceUserData) ?? 0
        let routing = ViewerKeymap.classifyKeyDown(
            keyCode: event.keyCode,
            characters: event.characters ?? "",
            hasHotkeyModifier: mods.contains(.command) || mods.contains(.control) || mods.contains(.option),
            hasShiftModifier: mods.contains(.shift),
            hasCapsLockModifier: mods.contains(.capsLock),
            isNonTextControlKey: isNonTextControlKey(event.keyCode),
            hasMarkedText: hasMarkedText(),
            isPlainAsciiSource: inputInfo.isPlainAscii,
            keyboardLayoutID: inputInfo.layoutID,
            isTaggedSyntheticUnicode: userDataTag == VirtualDisplayMath.injectedUnicodeEventUserDataTag,
            swapCmdCtrl: swap
        )

        switch routing {
        case .hardwareScancode(let sc):
            scancodeDownByMacKeyCode[event.keyCode] = sc
            client.sendKey(scancode: sc, isDown: true)
        case .directTextInput(let text):
            client.sendTextInput(text)
        case .macInputMethod:
            // Let macOS Input Method (Pinyin/Wubi/Japanese/Korean) drive NSTextInputClient.
            let hadMarkedBefore = hasMarkedText()
            imeDidConsumeCurrentEvent = false
            interpretKeyEvents([event])
            if !imeDidConsumeCurrentEvent,
               !hadMarkedBefore,
               let sc = ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: event.keyCode, swapCmdCtrl: swap) {
                scancodeDownByMacKeyCode[event.keyCode] = sc
                client.sendKey(scancode: sc, isDown: true)
            }
        }
    }

    override func keyUp(with event: NSEvent) {
        guard !isInputBlocked(), let client = streamClient else {
            scancodeDownByMacKeyCode.removeValue(forKey: event.keyCode)
            return
        }
        if event.cgEvent?.getIntegerValueField(.eventSourceUserData) == VirtualDisplayMath.injectedUnicodeEventUserDataTag {
            return
        }
        if let sc = scancodeDownByMacKeyCode.removeValue(forKey: event.keyCode) {
            client.sendKey(scancode: sc, isDown: false)
        }
        syncControllerImeState()
    }

    // MARK: - NSTextInputClient

    func insertText(_ string: Any, replacementRange: NSRange) {
        _ = replacementRange
        imeDidConsumeCurrentEvent = true
        markedTextStorage = NSMutableAttributedString()
        markedRangeStorage = NSRange(location: NSNotFound, length: 0)
        selectedRangeStorage = NSRange(location: 0, length: 0)
        emitImeCompositionChanged()

        let text: String
        if let attr = string as? NSAttributedString {
            text = attr.string
        } else if let str = string as? String {
            text = str
        } else {
            return
        }
        guard !text.isEmpty, !isInputBlocked() else { return }
        streamClient?.sendTextInput(text)
    }

    override func doCommand(by selector: Selector) {
        _ = selector
        // Leaving imeDidConsumeCurrentEvent = false lets keyDown dispatch hardware scancodes (Enter/Backspace/Arrows).
    }

    func setMarkedText(_ string: Any, selectedRange: NSRange, replacementRange: NSRange) {
        _ = replacementRange
        imeDidConsumeCurrentEvent = true
        if let attr = string as? NSAttributedString {
            markedTextStorage = NSMutableAttributedString(attributedString: attr)
        } else if let str = string as? String {
            markedTextStorage = NSMutableAttributedString(string: str)
        } else {
            markedTextStorage = NSMutableAttributedString()
        }
        if markedTextStorage.length > 0 {
            markedRangeStorage = NSRange(location: 0, length: markedTextStorage.length)
            selectedRangeStorage = selectedRange
        } else {
            markedRangeStorage = NSRange(location: NSNotFound, length: 0)
            selectedRangeStorage = NSRange(location: 0, length: 0)
        }
        emitImeCompositionChanged()
    }

    func unmarkText() {
        imeDidConsumeCurrentEvent = true
        markedTextStorage = NSMutableAttributedString()
        markedRangeStorage = NSRange(location: NSNotFound, length: 0)
        selectedRangeStorage = NSRange(location: 0, length: 0)
        emitImeCompositionChanged()
    }

    func selectedRange() -> NSRange { selectedRangeStorage }
    func markedRange() -> NSRange { markedRangeStorage }
    func hasMarkedText() -> Bool { markedRangeStorage.location != NSNotFound && markedTextStorage.length > 0 }

    func attributedSubstring(forProposedRange range: NSRange, actualRange: NSRangePointer?) -> NSAttributedString? {
        _ = range
        _ = actualRange
        return nil
    }

    func validAttributesForMarkedText() -> [NSAttributedString.Key] { [] }

    private func currentImeAvoidRectInView() -> ViewerWindowRect {
        let dims = streamClient?.currentStreamDimensions() ?? (width: 1920, height: 1080)
        let isAndroidHost = streamClient?.currentConfigSnapshot().isHostAndroid == true
        return computeRemoteImeFirstRect(
            RemoteImeRectParams(
                isHostAndroid: isAndroidHost,
                caretValid: remoteCaret.valid,
                caretX: remoteCaret.x,
                caretY: remoteCaret.y,
                caretHeight: remoteCaret.height,
                hasClickAnchor: lastImeClickAnchor != nil,
                clickAnchorX: lastImeClickAnchor?.x ?? 0,
                clickAnchorY: lastImeClickAnchor?.y ?? 0,
                containerWidth: Double(bounds.width),
                containerHeight: Double(bounds.height),
                streamWidth: dims.width,
                streamHeight: dims.height
            )
        )
    }

    private func emitImeCompositionChanged() {
        let text = hasMarkedText() ? markedTextStorage.string : ""
        let cursorOffset = text.isEmpty ? 0 : min(max(selectedRangeStorage.location, 0), (text as NSString).length)
        onImeCompositionChanged?(text, cursorOffset, currentImeAvoidRectInView(), bounds.size)
    }

    func firstRect(forCharacterRange range: NSRange, actualRange: NSRangePointer?) -> NSRect {
        _ = range
        _ = actualRange
        guard let window else { return .zero }
        let rect = currentImeAvoidRectInView()
        let viewRect = NSRect(x: rect.x, y: rect.y, width: rect.width, height: rect.height)
        let winRect = convert(viewRect, to: nil)
        return window.convertToScreen(winRect)
    }

    func characterIndex(for point: NSPoint) -> Int {
        _ = point
        return 0
    }

    // MARK: - Drag and Drop Upload

    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
        let urls = extractFileURLs(from: sender.draggingPasteboard)
        isDragTargeted = !urls.isEmpty
        return urls.isEmpty ? [] : .copy
    }

    override func draggingExited(_ sender: NSDraggingInfo?) {
        _ = sender
        isDragTargeted = false
    }

    override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
        isDragTargeted = false
        let paths = extractFileURLs(from: sender.draggingPasteboard).map(\.path)
        guard !paths.isEmpty else { return false }
        onFilesDropped?(paths)
        return true
    }

    // MARK: - Private Helpers

    private func extractFileURLs(from pasteboard: NSPasteboard) -> [URL] {
        guard let objs = pasteboard.readObjects(
            forClasses: [NSURL.self],
            options: [.urlReadingFileURLsOnly: true]
        ) as? [URL] else {
            return []
        }
        return objs.filter { $0.isFileURL }
    }

    private func panelIsBlockingInput() -> Bool {
        isPanelOpenProvider?() ?? false
    }

    private func isViewOnlyBlocked() -> Bool {
        isViewOnlyProvider?() ?? false
    }

    private func isInputBlocked() -> Bool {
        panelIsBlockingInput() || isViewOnlyBlocked()
    }

    private func pointHitsHud(_ event: NSEvent) -> Bool {
        guard let hudHitTest else { return false }
        let pt = convert(event.locationInWindow, from: nil)
        return hudHitTest(pt)
    }

    var bottomReservePoints: CGFloat = 0

    func currentVideoFitRectTopDown() -> AspectFitRect {
        let dims = streamClient?.currentStreamDimensions() ?? (width: 1920, height: 1080)
        let cw = max(1.0, Double(bounds.width))
        let ch = max(1.0, Double(bounds.height))
        let reserve = max(0.0, Double(bottomReservePoints))
        let availH = max(1.0, ch - (ch > reserve + 1.0 ? reserve : 0.0))
        return computeAspectFitRect(
            containerWidth: cw,
            containerHeight: availH,
            streamWidth: dims.width,
            streamHeight: dims.height
        )
    }

    private func clientEventGeometry(_ event: NSEvent) -> (
        clientX: Double,
        clientY: Double,
        fit: AspectFitRect,
        streamWidth: Int,
        streamHeight: Int
    ) {
        let pt = convert(event.locationInWindow, from: nil)
        let dims = streamClient?.currentStreamDimensions() ?? (width: 1920, height: 1080)
        let fit = currentVideoFitRectTopDown()
        return (
            clientX: Double(pt.x),
            clientY: Double(bounds.height - pt.y),
            fit: fit,
            streamWidth: dims.width,
            streamHeight: dims.height
        )
    }

    private func releaseAndroidLeftDragIfActive() {
        let isAndroidHost = streamClient?.currentConfigSnapshot().isHostAndroid == true
        if isAndroidHost, androidLeftDragFilter.isActive {
            let sx = androidLeftDragFilter.lastStreamX
            let sy = androidLeftDragFilter.lastStreamY
            androidLeftDragFilter.reset()
            streamClient?.sendMouseButton(button: 1, isDown: false, normX: sx, normY: sy)
        } else {
            androidLeftDragFilter.reset()
        }
    }

    private func forwardMouseMove(_ event: NSEvent, leftButtonDown: Bool) {
        let geom = clientEventGeometry(event)
        if streamClient?.currentConfigSnapshot().isHostAndroid == true {
            let dragRes = androidLeftDragFilter.onMouseMove(
                leftButtonDown: leftButtonDown,
                clientX: geom.clientX,
                clientY: geom.clientY,
                fit: geom.fit,
                streamWidth: geom.streamWidth,
                streamHeight: geom.streamHeight,
                timestampMs: event.timestamp * 1000.0
            )
            switch dragRes.action {
            case .emitBoundaryUp:
                streamClient?.sendMouseButton(
                    button: 1,
                    isDown: false,
                    normX: dragRes.streamX,
                    normY: dragRes.streamY
                )
                return
            case .dropAfterExit, .suppressMove:
                return
            case .none, .overrideUp:
                break
            }
        }
        let coords = mapClientPointToStreamCoords(
            clientX: geom.clientX,
            clientY: geom.clientY,
            fit: geom.fit,
            streamWidth: geom.streamWidth,
            streamHeight: geom.streamHeight
        )
        streamClient?.sendMouseMove(normX: coords.x, normY: coords.y)
    }

    private func forwardMouseButton(button: UInt8, isDown: Bool, event: NSEvent) {
        let geom = clientEventGeometry(event)
        var coords = mapClientPointToStreamCoords(
            clientX: geom.clientX,
            clientY: geom.clientY,
            fit: geom.fit,
            streamWidth: geom.streamWidth,
            streamHeight: geom.streamHeight
        )
        if streamClient?.currentConfigSnapshot().isHostAndroid == true, button == 1 {
            let tsMs = event.timestamp * 1000.0
            if isDown {
                if isClientPointInsideFitRect(clientX: geom.clientX, clientY: geom.clientY, fit: geom.fit) {
                    lastImeClickAnchor = coords
                }
                androidLeftDragFilter.onLeftButtonDown(
                    clientX: geom.clientX,
                    clientY: geom.clientY,
                    fit: geom.fit,
                    mappedX: coords.x,
                    mappedY: coords.y,
                    timestampMs: tsMs
                )
            } else {
                let upRes = androidLeftDragFilter.onLeftButtonUp(
                    releaseX: coords.x,
                    releaseY: coords.y,
                    timestampMs: tsMs
                )
                switch upRes.action {
                case .dropAfterExit:
                    return
                case .overrideUp:
                    coords = (upRes.streamX, upRes.streamY)
                case .none, .emitBoundaryUp, .suppressMove:
                    break
                }
            }
        }
        streamClient?.sendMouseButton(button: button, isDown: isDown, normX: coords.x, normY: coords.y)
    }

    private func mapOtherMouseButton(_ buttonNumber: Int) -> UInt8? {
        switch buttonNumber {
        case 2: return 3 // Middle button
        case 3: return 4 // Side back (X1)
        case 4: return 5 // Side forward (X2)
        default: return nil
        }
    }

    private func syncModifierKeyChange(keyCode: UInt16, flagsRaw: UInt64) {
        guard !isInputBlocked() else { return }
        guard let client = streamClient,
              let newDown = ViewerKeymap.modifierKeyIsDown(keyCode: keyCode, modifierFlagsRawValue: flagsRaw) else {
            return
        }
        let swap = client.currentConfigSnapshot().swapCmdCtrl
        guard let sc = ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: keyCode, swapCmdCtrl: swap) else {
            return
        }
        if keyCode == 0x39 {
            // CapsLock on macOS flagsChanged triggers state transitions; tap remote CapsLock down+up on transition.
            if modifierDownState[keyCode] != newDown {
                modifierDownState[keyCode] = newDown
                client.sendKey(scancode: sc, isDown: true)
                client.sendKey(scancode: sc, isDown: false)
            }
            return
        }
        let prevCmdDown = (modifierDownState[0x37] ?? false) || (modifierDownState[0x36] ?? false)
        if modifierDownState[keyCode] != newDown {
            modifierDownState[keyCode] = newDown
            client.sendKey(scancode: sc, isDown: newDown)
        }
        let nowCmdDown = (modifierDownState[0x37] ?? false) || (modifierDownState[0x36] ?? false)
        // macOS Cocoa suppresses keyUp events for keys pressed while Command is held; flush any pending non-modifier keys when Command lifts.
        if prevCmdDown && !nowCmdDown {
            let heldKeys = Array(scancodeDownByMacKeyCode)
            for (k, heldSc) in heldKeys {
                scancodeDownByMacKeyCode.removeValue(forKey: k)
                client.sendKey(scancode: heldSc, isDown: false)
            }
        }
    }

    private func isNonTextControlKey(_ keyCode: UInt16) -> Bool {
        switch keyCode {
        case 0x24, 0x30, 0x33, 0x35, 0x4C, 0x72...0x7E: // Return, Tab, Delete, Esc, KP Enter, Nav/Arrows
            return true
        case 0x60, 0x61, 0x62, 0x63, 0x64, 0x65, 0x67, 0x6D, 0x6F, // F1..F12
             0x7A, 0x78, 0x76,
             0x69, 0x6B, 0x71, 0x6A, 0x40, 0x4F, 0x50, 0x5A: // F13..F20
            return true
        default:
            return false
        }
    }

    private func resolvedLocalCursorMetrics() -> (scale: Double, arrowVisPt: Double) {
        let now = Int64(DispatchTime.now().uptimeNanoseconds / 1_000_000)
        if lastLocalCursorMetricMs == 0 || now - lastLocalCursorMetricMs >= 1500 {
            let scale = Self.queryAccessibilityCursorScale()
            cachedLocalCursorScale = scale
            cachedLocalArrowVisPt = Self.measureLocalArrowVisibleHeightPt(accScale: scale)
            lastLocalCursorMetricMs = now
        }
        return (cachedLocalCursorScale, cachedLocalArrowVisPt)
    }

    private static func currentKeyboardInputSourceInfo() -> (isPlainAscii: Bool, layoutID: String?) {
        guard let sourceRef = TISCopyCurrentKeyboardInputSource()?.takeRetainedValue() else {
            return (true, nil)
        }
        var layoutID: String?
        if let idRef = TISGetInputSourceProperty(sourceRef, kTISPropertyInputSourceID) {
            layoutID = Unmanaged<CFString>.fromOpaque(idRef).takeUnretainedValue() as String
        }
        if let typeRef = TISGetInputSourceProperty(sourceRef, kTISPropertyInputSourceType) {
            let typeStr = Unmanaged<CFString>.fromOpaque(typeRef).takeUnretainedValue() as String
            if typeStr == (kTISTypeKeyboardLayout as String) {
                return (true, layoutID)
            }
        }
        return (false, layoutID)
    }

    private static func currentControllerHostImeState() -> HostImeState {
        let capsLock = NSEvent.modifierFlags.contains(.capsLock)
        guard let sourceRef = TISCopyCurrentKeyboardInputSource()?.takeRetainedValue() else {
            return HostImeState(mode: capsLock ? .english : .unknown, capsLock: capsLock, conversionOpen: false, label: "")
        }
        var sourceID: String?
        if let idRef = TISGetInputSourceProperty(sourceRef, kTISPropertyInputSourceID) {
            sourceID = Unmanaged<CFString>.fromOpaque(idRef).takeUnretainedValue() as String
        }
        var inputModeID: String?
        if let modeRef = TISGetInputSourceProperty(sourceRef, kTISPropertyInputModeID) {
            inputModeID = Unmanaged<CFString>.fromOpaque(modeRef).takeUnretainedValue() as String
        }
        var isKeyboardLayout = false
        if let typeRef = TISGetInputSourceProperty(sourceRef, kTISPropertyInputSourceType) {
            let typeStr = Unmanaged<CFString>.fromOpaque(typeRef).takeUnretainedValue() as String
            isKeyboardLayout = (typeStr == (kTISTypeKeyboardLayout as String))
        }
        var languages: [String] = []
        if let langsRef = TISGetInputSourceProperty(sourceRef, kTISPropertyInputSourceLanguages) {
            if let arr = Unmanaged<CFArray>.fromOpaque(langsRef).takeUnretainedValue() as? [String] {
                languages = arr
            }
        }
        let classified = classifyMacInputSourceImeMode(
            sourceID: sourceID,
            inputModeID: inputModeID,
            isKeyboardLayout: isKeyboardLayout,
            languages: languages
        )
        let effectiveMode: HostImeInputMode = capsLock ? .english : classified
        return HostImeState(
            mode: effectiveMode,
            capsLock: capsLock,
            conversionOpen: effectiveMode == .chinese,
            label: inputModeID ?? sourceID ?? ""
        )
    }

    private static func queryAccessibilityCursorScale() -> Double {
        if let raw = UserDefaults(suiteName: "com.apple.universalaccess")?.double(forKey: "mouseDriverCursorSize"),
           raw >= 1.0 && raw <= 4.0 {
            return raw
        }
        if let domain = UserDefaults.standard.persistentDomain(forName: "com.apple.universalaccess"),
           let num = domain["mouseDriverCursorSize"] as? NSNumber {
            let raw = num.doubleValue
            if raw >= 1.0 && raw <= 4.0 {
                return raw
            }
        }
        return 1.0
    }

    private static func measureLocalArrowVisibleHeightPt(accScale: Double? = nil) -> Double {
        let accScale = accScale ?? queryAccessibilityCursorScale()
        let img = NSCursor.arrow.image
        let imgH = Double(img.size.height)
        if imgH > 0 {
            var rect = CGRect(origin: .zero, size: img.size)
            if let cg = img.cgImage(forProposedRect: &rect, context: nil, hints: nil),
               cg.width > 0, cg.height > 0 {
                let w = cg.width
                let h = cg.height
                var rgba = [UInt8](repeating: 0, count: w * h * 4)
                let cs = CGColorSpaceCreateDeviceRGB()
                let bitmapInfo = CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
                if let ctx = CGContext(
                    data: &rgba,
                    width: w,
                    height: h,
                    bitsPerComponent: 8,
                    bytesPerRow: w * 4,
                    space: cs,
                    bitmapInfo: bitmapInfo
                ) {
                    ctx.clear(CGRect(x: 0, y: 0, width: w, height: h))
                    ctx.draw(cg, in: CGRect(x: 0, y: 0, width: w, height: h))
                    let bounds = measureCursorVisibleBounds(rgba: Data(rgba), width: w, height: h)
                    let measuredPt = Double(bounds.height) * (imgH / Double(h))
                    if measuredPt > 4.0 {
                        // Guard against double-scaling when AppKit already scales NSCursor.arrow.image.
                        if accScale > 1.05 && measuredPt <= 22.0 {
                            return measuredPt * accScale
                        }
                        return measuredPt
                    }
                }
            }
        }
        return 18.5 * accScale
    }

    private func buildCursorNSImage(
        rgba: Data,
        pixelWidth: Int,
        pixelHeight: Int,
        pointWidth: Int,
        pointHeight: Int
    ) -> NSImage? {
        let expected = pixelWidth * pixelHeight * 4
        guard rgba.count >= expected else { return nil }
        guard let rep = NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: pixelWidth,
            pixelsHigh: pixelHeight,
            bitsPerSample: 8,
            samplesPerPixel: 4,
            hasAlpha: true,
            isPlanar: false,
            colorSpaceName: .deviceRGB,
            bytesPerRow: pixelWidth * 4,
            bitsPerPixel: 32
        ), let dst = rep.bitmapData else {
            return nil
        }

        // Convert straight RGBA8 pixels to premultiplied RGBA8 expected by AppKit NSBitmapImageRep.
        rgba.withUnsafeBytes { raw in
            guard let src = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return }
            for i in stride(from: 0, to: expected, by: 4) {
                let a = Int(src[i + 3])
                if a == 255 {
                    dst[i + 0] = src[i + 0]
                    dst[i + 1] = src[i + 1]
                    dst[i + 2] = src[i + 2]
                    dst[i + 3] = 255
                } else if a == 0 {
                    dst[i + 0] = 0
                    dst[i + 1] = 0
                    dst[i + 2] = 0
                    dst[i + 3] = 0
                } else {
                    dst[i + 0] = UInt8((Int(src[i + 0]) * a + 127) / 255)
                    dst[i + 1] = UInt8((Int(src[i + 1]) * a + 127) / 255)
                    dst[i + 2] = UInt8((Int(src[i + 2]) * a + 127) / 255)
                    dst[i + 3] = UInt8(a)
                }
            }
        }

        let image = NSImage(size: NSSize(width: pointWidth, height: pointHeight))
        image.addRepresentation(rep)
        return image
    }
}
