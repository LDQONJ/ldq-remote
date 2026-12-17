import ApplicationServices
import Carbon
import CoreGraphics
import Foundation
import LdqStreamerCore

private func axCopyAttribute(_ element: AXUIElement, _ attr: String) -> CFTypeRef? {
    var val: CFTypeRef?
    let err = AXUIElementCopyAttributeValue(element, attr as CFString, &val)
    guard err == .success else { return nil }
    return val
}

private func axCopyElement(_ element: AXUIElement, _ attr: String) -> AXUIElement? {
    guard let ref = axCopyAttribute(element, attr),
          CFGetTypeID(ref) == AXUIElementGetTypeID()
    else {
        return nil
    }
    return unsafeBitCast(ref, to: AXUIElement.self)
}

private func axCopyString(_ element: AXUIElement, _ attr: String) -> String? {
    guard let ref = axCopyAttribute(element, attr),
          CFGetTypeID(ref) == CFStringGetTypeID()
    else {
        return nil
    }
    return ref as? String
}

private func axCopyBool(_ element: AXUIElement, _ attr: String) -> Bool? {
    guard let ref = axCopyAttribute(element, attr),
          CFGetTypeID(ref) == CFBooleanGetTypeID()
    else {
        return nil
    }
    return CFBooleanGetValue(unsafeBitCast(ref, to: CFBoolean.self))
}

private func axCopyInt(_ element: AXUIElement, _ attr: String) -> Int? {
    guard let ref = axCopyAttribute(element, attr),
          CFGetTypeID(ref) == CFNumberGetTypeID()
    else {
        return nil
    }
    var val = 0
    if CFNumberGetValue(unsafeBitCast(ref, to: CFNumber.self), .sInt64Type, &val) {
        return val
    }
    return nil
}

private func axCopyCGPoint(_ element: AXUIElement, _ attr: String) -> CGPoint? {
    guard let ref = axCopyAttribute(element, attr),
          CFGetTypeID(ref) == AXValueGetTypeID()
    else {
        return nil
    }
    let axVal = unsafeBitCast(ref, to: AXValue.self)
    guard AXValueGetType(axVal) == .cgPoint else { return nil }
    var pt = CGPoint.zero
    guard AXValueGetValue(axVal, .cgPoint, &pt) else { return nil }
    return pt
}

private func axCopyCGSize(_ element: AXUIElement, _ attr: String) -> CGSize? {
    guard let ref = axCopyAttribute(element, attr),
          CFGetTypeID(ref) == AXValueGetTypeID()
    else {
        return nil
    }
    let axVal = unsafeBitCast(ref, to: AXValue.self)
    guard AXValueGetType(axVal) == .cgSize else { return nil }
    var sz = CGSize.zero
    guard AXValueGetValue(axVal, .cgSize, &sz) else { return nil }
    return sz
}

private func axCopyCFRange(_ element: AXUIElement, _ attr: String) -> CFRange? {
    guard let ref = axCopyAttribute(element, attr),
          CFGetTypeID(ref) == AXValueGetTypeID()
    else {
        return nil
    }
    let axVal = unsafeBitCast(ref, to: AXValue.self)
    guard AXValueGetType(axVal) == .cfRange else { return nil }
    var rng = CFRange(location: 0, length: 0)
    guard AXValueGetValue(axVal, .cfRange, &rng) else { return nil }
    return rng
}

private func axBoundsForRange(_ element: AXUIElement, location: Int, length: Int) -> CaretRect? {
    guard location >= 0, length >= 0 else { return nil }
    var rng = CFRange(location: location, length: length)
    guard let rngVal = AXValueCreate(.cfRange, &rng) else { return nil }
    var outRef: CFTypeRef?
    let err = AXUIElementCopyParameterizedAttributeValue(
        element,
        kAXBoundsForRangeParameterizedAttribute as CFString,
        rngVal,
        &outRef
    )
    guard err == .success, let outRef, CFGetTypeID(outRef) == AXValueGetTypeID() else {
        return nil
    }
    let axVal = unsafeBitCast(outRef, to: AXValue.self)
    guard AXValueGetType(axVal) == .cgRect else { return nil }
    var rc = CGRect.zero
    guard AXValueGetValue(axVal, .cgRect, &rc) else { return nil }
    return CaretRect(x: Double(rc.origin.x), y: Double(rc.origin.y), width: Double(rc.size.width), height: Double(rc.size.height))
}

private func toCaretRect(_ rect: CGRect) -> CaretRect {
    CaretRect(
        x: Double(rect.origin.x),
        y: Double(rect.origin.y),
        width: Double(rect.size.width),
        height: Double(rect.size.height)
    )
}

final class CaretTracker {
    private var enabledManualAxPids: Set<pid_t> = []
    private var warnedNotTrusted = false

    func probe(geometry: DisplayGeometryInfo, sessionMode: StreamSessionMode) -> CaretFocusSample {
        guard AXIsProcessTrusted() else {
            if !warnedNotTrusted {
                warnedNotTrusted = true
                fputs("[caret] ⚠️ Accessibility 未授权，暂无法探测输入框光标位置\n", stderr)
                fflush(stderr)
            }
            return .invalid
        }
        guard !SessionState.current(mode: sessionMode).isLockedOrPreLogin else {
            return .invalid
        }

        let displayRect = toCaretRect(geometry.boundsPts)
        let streamW = geometry.streamWidth
        let streamH = geometry.streamHeight
        guard displayRect.width >= 1.0, displayRect.height >= 1.0, streamW > 0, streamH > 0 else {
            return .invalid
        }

        let systemWide = AXUIElementCreateSystemWide()
        let focusedApp = axCopyElement(systemWide, kAXFocusedApplicationAttribute as String)
        var focused = axCopyElement(systemWide, kAXFocusedUIElementAttribute as String)
        if focused == nil, let app = focusedApp {
            enableManualAccessibilityIfNeeded(for: app)
            focused = axCopyElement(app, kAXFocusedUIElementAttribute as String)
        }
        guard let focusedEl = focused else {
            return .invalid
        }

        let role = axCopyString(focusedEl, kAXRoleAttribute as String) ?? ""
        let subrole = axCopyString(focusedEl, kAXSubroleAttribute as String) ?? ""
        let selRange = axCopyCFRange(focusedEl, kAXSelectedTextRangeAttribute as String)

        if selRange == nil,
           let app = focusedApp,
           (role == "AXWebArea" || role == "AXGroup" || role == "AXWindow" || role == "AXScrollArea"),
           enableManualAccessibilityIfNeeded(for: app)
        {
            if let refreshed = axCopyElement(app, kAXFocusedUIElementAttribute as String)
                ?? axCopyElement(systemWide, kAXFocusedUIElementAttribute as String)
            {
                return probeElement(
                    refreshed,
                    role: axCopyString(refreshed, kAXRoleAttribute as String) ?? "",
                    subrole: axCopyString(refreshed, kAXSubroleAttribute as String) ?? "",
                    selRange: axCopyCFRange(refreshed, kAXSelectedTextRangeAttribute as String),
                    displayRect: displayRect,
                    streamW: streamW,
                    streamH: streamH
                )
            }
        }

        return probeElement(
            focusedEl,
            role: role,
            subrole: subrole,
            selRange: selRange,
            displayRect: displayRect,
            streamW: streamW,
            streamH: streamH
        )
    }

    @discardableResult
    private func enableManualAccessibilityIfNeeded(for app: AXUIElement) -> Bool {
        var pid: pid_t = 0
        guard AXUIElementGetPid(app, &pid) == .success, pid > 0 else {
            return false
        }
        if enabledManualAxPids.contains(pid) {
            return false
        }
        if enabledManualAxPids.count >= 64 {
            enabledManualAxPids.removeAll(keepingCapacity: true)
        }
        enabledManualAxPids.insert(pid)
        let err = AXUIElementSetAttributeValue(app, "AXManualAccessibility" as CFString, kCFBooleanTrue)
        return err == .success
    }

    private func probeElement(
        _ element: AXUIElement,
        role: String,
        subrole: String,
        selRange: CFRange?,
        displayRect: CaretRect,
        streamW: Int,
        streamH: Int
    ) -> CaretFocusSample {
        var focusedBox: CaretRect?
        if let pos = axCopyCGPoint(element, kAXPositionAttribute as String),
           let sz = axCopyCGSize(element, kAXSizeAttribute as String),
           sz.width > 0, sz.height > 0
        {
            focusedBox = CaretRect(x: Double(pos.x), y: Double(pos.y), width: Double(sz.width), height: Double(sz.height))
        }

        if let sel = selRange, sel.location >= 0 {
            let caretLoc = sel.location + max(0, sel.length)
            if let zeroRect = axBoundsForRange(element, location: caretLoc, length: 0),
               CaretMath.isPlausibleCaretRect(
                   zeroRect,
                   focusedBox: focusedBox,
                   displayBounds: displayRect,
                   streamW: streamW,
                   streamH: streamH
               ),
               let sample = CaretMath.mapDisplayRectToCaretSample(
                   zeroRect,
                   displayBounds: displayRect,
                   streamW: streamW,
                   streamH: streamH,
                   source: "ax-caret"
               )
            {
                return sample
            }

            let numChars = axCopyInt(element, kAXNumberOfCharactersAttribute as String)
            if (numChars == nil || caretLoc < numChars!),
               let nextCharRect = axBoundsForRange(element, location: caretLoc, length: 1)
            {
                let edge = CaretMath.collapsedCharEdgeRect(nextCharRect, leadingEdge: true)
                if CaretMath.isPlausibleCaretRect(
                    edge,
                    focusedBox: focusedBox,
                    displayBounds: displayRect,
                    streamW: streamW,
                    streamH: streamH
                ),
                let sample = CaretMath.mapDisplayRectToCaretSample(
                    edge,
                    displayBounds: displayRect,
                    streamW: streamW,
                    streamH: streamH,
                    source: "ax-char-lead"
                ) {
                    return sample
                }
            }

            if caretLoc > 0,
               let prevCharRect = axBoundsForRange(element, location: caretLoc - 1, length: 1)
            {
                let edge = CaretMath.collapsedCharEdgeRect(prevCharRect, leadingEdge: false)
                if CaretMath.isPlausibleCaretRect(
                    edge,
                    focusedBox: focusedBox,
                    displayBounds: displayRect,
                    streamW: streamW,
                    streamH: streamH
                ),
                let sample = CaretMath.mapDisplayRectToCaretSample(
                    edge,
                    displayBounds: displayRect,
                    streamW: streamW,
                    streamH: streamH,
                    source: "ax-char-trail"
                ) {
                    return sample
                }
            }
        }

        if let box = focusedBox {
            let editable = axCopyBool(element, "AXEditable") == true
            let hasInsertionLine = axCopyInt(element, kAXInsertionPointLineNumberAttribute as String) != nil
            let isInputRoleOrEditable =
                role == (kAXTextFieldRole as String)
                || role == (kAXTextAreaRole as String)
                || role == "AXSearchField"
                || role == (kAXComboBoxRole as String)
                || subrole == (kAXSecureTextFieldSubrole as String)
                || subrole == (kAXSearchFieldSubrole as String)
                || editable
                || selRange != nil
                || hasInsertionLine
            if let fallback = CaretMath.tryMapFocusedInputBox(
                box,
                isInputRoleOrEditable: isInputRoleOrEditable,
                displayBounds: displayRect,
                streamW: streamW,
                streamH: streamH
            ) {
                return fallback
            }
        }

        return .invalid
    }
}

private func readCurrentMacImeStateOnMain() -> HostImeState {
    let capsLock = CGEventSource.flagsState(.combinedSessionState).contains(.maskAlphaShift)
    guard let sourceRef = TISCopyCurrentKeyboardInputSource()?.takeRetainedValue() else {
        return HostImeState(mode: .unknown, capsLock: capsLock, conversionOpen: false, label: "")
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
    let mode = classifyMacInputSourceImeMode(
        sourceID: sourceID,
        inputModeID: inputModeID,
        isKeyboardLayout: isKeyboardLayout,
        languages: languages
    )
    return HostImeState(
        mode: mode,
        capsLock: capsLock,
        conversionOpen: mode == .chinese,
        label: inputModeID ?? sourceID ?? ""
    )
}

private final class MacImeInputSourceTracker {
    private let lock = NSLock()
    private var lastChineseSourceID: String?
    private var lastEnglishSourceID: String?

    func toggleOnMain(requestedMode: HostImeInputMode) -> HostImeState {
        let curState = readCurrentMacImeStateOnMain()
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

        lock.lock()
        if let curID = currentSourceID {
            if curState.mode == .chinese {
                lastChineseSourceID = curID
            } else if curState.mode == .english {
                lastEnglishSourceID = curID
            }
        }
        let savedZh = lastChineseSourceID
        let savedEn = lastEnglishSourceID
        lock.unlock()

        if let picked = selectPreferredMacInputSourceCandidate(
            desiredMode: desired,
            currentSourceID: currentSourceID,
            lastChineseSourceID: savedZh,
            lastEnglishSourceID: savedEn,
            candidates: candidates
        ), let targetSrc = sourceByID[picked.sourceID] {
            TISSelectInputSource(targetSrc)
        } else if desired == .english,
                  let ascii = TISCopyCurrentASCIICapableKeyboardInputSource()?.takeRetainedValue() {
            TISSelectInputSource(ascii)
        }
        return readCurrentMacImeStateOnMain()
    }
}

final class CaretProbeSession {
    private let cond = NSCondition()
    private var stopRequested = false
    private var wakeRequested = false
    private var thread: Thread?

    private let imeLock = NSLock()
    private var imeRefreshInFlight = false
    private var latestImeSample: HostImeState?
    private var imeDistObserver: NSObjectProtocol?
    private let imeSwitcher = MacImeInputSourceTracker()

    func start(
        sessionMode: StreamSessionMode,
        geometryProvider: @escaping () -> (geometry: DisplayGeometryInfo?, isFallbackCanvas: Bool),
        onSampleChanged: @escaping (CaretFocusSample) -> Void,
        onImeStateChanged: @escaping (HostImeState) -> Void = { _ in }
    ) {
        stop()

        cond.lock()
        stopRequested = false
        wakeRequested = false
        cond.unlock()

        imeLock.lock()
        imeRefreshInFlight = false
        latestImeSample = nil
        imeLock.unlock()

        let distName = NSNotification.Name(kTISNotifySelectedKeyboardInputSourceChanged as String)
        let obs = DistributedNotificationCenter.default().addObserver(
            forName: distName,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            guard let self else { return }
            let state = readCurrentMacImeStateOnMain()
            self.imeLock.lock()
            self.latestImeSample = state
            self.imeLock.unlock()
            self.notifyInputActivity()
        }
        imeLock.lock()
        imeDistObserver = obs
        imeLock.unlock()

        let scheduleImeRefresh: () -> Void = { [weak self] in
            guard let self else { return }
            self.imeLock.lock()
            if self.imeRefreshInFlight {
                self.imeLock.unlock()
                return
            }
            self.imeRefreshInFlight = true
            self.imeLock.unlock()
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                let state = readCurrentMacImeStateOnMain()
                self.imeLock.lock()
                self.latestImeSample = state
                self.imeRefreshInFlight = false
                self.imeLock.unlock()
            }
        }
        scheduleImeRefresh()

        let tracker = CaretTracker()
        let worker = Thread { [weak self] in
            guard let self else { return }
            var debouncer = CaretValidityDebouncer(invalidHoldSeconds: 0.45)
            var lastSentIme: HostImeState?
            while true {
                self.cond.lock()
                if self.stopRequested {
                    self.cond.unlock()
                    break
                }
                let woken = self.wakeRequested
                if woken {
                    self.wakeRequested = false
                }
                self.cond.unlock()

                if woken {
                    usleep(20_000)
                }

                self.cond.lock()
                let stoppedNow = self.stopRequested
                self.cond.unlock()
                if stoppedNow {
                    break
                }

                let snap = geometryProvider()
                let sample: CaretFocusSample
                if let geom = snap.geometry, !snap.isFallbackCanvas {
                    sample = tracker.probe(geometry: geom, sessionMode: sessionMode)
                } else {
                    sample = .invalid
                }

                if let emit = debouncer.filter(sample, nowSeconds: ProcessInfo.processInfo.systemUptime) {
                    onSampleChanged(emit)
                }

                scheduleImeRefresh()
                self.imeLock.lock()
                let curIme = self.latestImeSample
                self.imeLock.unlock()
                if let curIme, curIme != lastSentIme {
                    lastSentIme = curIme
                    onImeStateChanged(curIme)
                }

                self.cond.lock()
                if !self.stopRequested && !self.wakeRequested {
                    _ = self.cond.wait(until: Date(timeIntervalSinceNow: 0.160))
                }
                self.cond.unlock()
            }
        }
        worker.name = "ldq-streamer-caret"
        thread = worker
        worker.start()
    }

    func notifyInputActivity() {
        cond.lock()
        wakeRequested = true
        cond.signal()
        cond.unlock()
    }

    func requestImeToggle(requestedMode: HostImeInputMode) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            let nextState = self.imeSwitcher.toggleOnMain(requestedMode: requestedMode)
            self.imeLock.lock()
            self.latestImeSample = nextState
            self.imeLock.unlock()
            self.notifyInputActivity()
        }
    }

    func stop() {
        imeLock.lock()
        let obs = imeDistObserver
        imeDistObserver = nil
        imeLock.unlock()
        if let obs {
            DistributedNotificationCenter.default().removeObserver(obs)
        }

        let runningThread = thread
        thread = nil

        cond.lock()
        stopRequested = true
        cond.broadcast()
        cond.unlock()

        if let runningThread, runningThread != Thread.current {
            let deadline = Date(timeIntervalSinceNow: 0.5)
            while !runningThread.isFinished && Date() < deadline {
                usleep(5_000)
            }
        }
    }
}
