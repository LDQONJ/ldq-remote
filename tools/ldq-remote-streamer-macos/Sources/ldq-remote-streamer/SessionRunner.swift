import CoreGraphics
import CoreMedia
import Darwin
import Foundation
import LdqStreamerCore

private final class MonotonicVideoSeqCounter: @unchecked Sendable {
    private let lock = NSLock()
    private var value: UInt32 = 0

    func next() -> UInt32 {
        lock.lock()
        value &+= 1
        if value == 0 {
            value = 1
        }
        let v = value
        lock.unlock()
        return v
    }
}

private final class ActiveSessionContext {
    let lock = NSLock()
    let sendLock = NSLock()
    let videoSeqCounter = MonotonicVideoSeqCounter()
    var cfg: StreamSessionConfig
    var stopSession = false
    var configDirty = false
    var forceIDR = true
    var bitrateDirty = false
    var inputBlockDirty = false
    var paceDelayMs = 0
    var explicitDisconnectLock = false
    var explicitExtendDisconnect = false

    var capturer: VideoCaptureSource?
    var encoder: VideoEncoder?
    var audioEncoder: AudioStreamEncoder?
    var activeGeometry: DisplayGeometryInfo?
    var startedLockedOrPreLogin = false
    var startedWithFallbackCanvas = false
    var lastCursorRefHeightPx: UInt16 = 0
    var lastHostScalePercent: UInt16 = 0
    var lastDisplayListPayload: Data?
    let vddManager = MacVirtualDisplayManager()

    init(cfg: StreamSessionConfig) {
        self.cfg = cfg
    }

    func shouldStop(globalShutdown: () -> Bool) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return stopSession || globalShutdown()
    }

    func requestStop(lockOnDisconnectExplicit: Bool = false, extendDisconnectExplicit: Bool = false) {
        lock.lock()
        if lockOnDisconnectExplicit {
            explicitDisconnectLock = true
        }
        if extendDisconnectExplicit {
            explicitExtendDisconnect = true
        }
        stopSession = true
        lock.unlock()
    }

    func teardownMedia() {
        lock.lock()
        let cap = capturer
        let enc = encoder
        let aEnc = audioEncoder
        capturer = nil
        encoder = nil
        audioEncoder = nil
        activeGeometry = nil
        lock.unlock()

        cap?.stop()
        enc?.close()
        aEnc?.close()
    }

    func teardownAll() {
        teardownMedia()
        vddManager.deactivate()
    }
}

final class StreamServerRuntime {
    private let listenAddr: String
    private let requiredAuthToken: String?
    private let sessionMode: StreamSessionMode
    private let loginUser: String?
    private let shutdownFlag: () -> Bool

    init(
        listenAddr: String,
        requiredAuthToken: String?,
        sessionMode: StreamSessionMode = .aqua,
        loginUser: String? = nil,
        shutdownFlag: @escaping () -> Bool
    ) {
        self.listenAddr = listenAddr
        self.requiredAuthToken = requiredAuthToken
        self.sessionMode = sessionMode
        let cleanUser = (loginUser ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        self.loginUser = cleanUser.isEmpty ? nil : cleanUser
        self.shutdownFlag = shutdownFlag
    }

    func run() throws {
        let listenerFD = try SocketIO.createTCPListener(address: listenAddr)
        defer { Darwin.close(listenerFD) }

        // Recover stale crash backups only after this single-instance listener owns the port,
        // preventing accidental invocations from resetting an active session's virtual display.
        _ = MacVirtualDisplayManager.restoreBackupIfPresent()
        _ = HostAudioMuteGuard.restoreBackupIfPresent()

        fputs("[main] listening on \(listenAddr)\n", stdout)
        fflush(stdout)

        while !shutdownFlag() {
            guard let clientFD = SocketIO.acceptClient(listenerFD: listenerFD, timeoutMs: 250) else {
                continue
            }
            handleClient(clientFD: clientFD)
        }
    }

    private func verifyClientAuth(fd: Int32) -> Bool {
        guard let token = requiredAuthToken, !token.isEmpty else {
            return true
        }
        let deadlineNs = DispatchTime.now().uptimeNanoseconds + 1_500_000_000
        while !shutdownFlag() {
            let nowNs = DispatchTime.now().uptimeNanoseconds
            if nowNs >= deadlineNs {
                return false
            }
            let remMs = Int32(min(250, max(1, (deadlineNs - nowNs) / 1_000_000)))
            if !SocketIO.waitReadable(fd: fd, timeoutMs: remMs) {
                continue
            }
            guard let hdr = SocketIO.recvExact(fd: fd, count: 5) else {
                return false
            }
            let msgLen = Int(readUInt32BE(hdr, offset: 0))
            let msgType = hdr[4]
            guard msgType == MsgType.auth.rawValue, msgLen >= 33, msgLen <= 256 else {
                return false
            }
            guard let payload = SocketIO.recvExact(fd: fd, count: msgLen - 1) else {
                return false
            }
            return AuthHelper.constantTimeEquals(payload, Data(token.utf8))
        }
        return false
    }

    private func handleClient(clientFD: Int32) {
        defer { Darwin.close(clientFD) }
        if !verifyClientAuth(fd: clientFD) {
            fputs("[auth] rejected unauthenticated local client\n", stderr)
            fflush(stderr)
            return
        }
        fputs("[main] client connected\n", stdout)
        fflush(stdout)

        var initialCfg = StreamSessionConfig()
        var pendingUnlockPw: Data?

        // Drain initial MSG_HELLO / MSG_SET_VIDEO_CONFIG / MSG_UNLOCK_SESSION (wait up to 800ms for first packet, 30ms thereafter).
        for idx in 0..<8 {
            if !SocketIO.waitReadable(fd: clientFD, timeoutMs: idx == 0 ? 800 : 30) {
                break
            }
            guard let hdr = SocketIO.recvExact(fd: clientFD, count: 5) else {
                return
            }
            let msgLen = Int(readUInt32BE(hdr, offset: 0))
            guard msgLen >= 1 && msgLen <= 4096 else { break }
            let bodyLen = msgLen - 1
            guard let body = SocketIO.recvExact(fd: clientFD, count: bodyLen) else {
                return
            }
            let msgType = hdr[4]
            if msgType == MsgType.hello.rawValue || msgType == MsgType.setVideoConfig.rawValue {
                _ = initialCfg.applyVideoConfigPayload(body)
            } else if msgType == MsgType.selectDisplay.rawValue, !body.isEmpty {
                _ = initialCfg.applySelectDisplayPayload(body)
            } else if msgType == MsgType.unlockSession.rawValue, !body.isEmpty {
                pendingUnlockPw = body
            } else if msgType == MsgType.specialAction.rawValue, let act = body.first, act == SpecialAction.disconnectLock {
                InputInjector().lockMacScreen()
                return
            } else if msgType == MsgType.specialAction.rawValue, let act = body.first, act == SpecialAction.extendDisconnect {
                return
            }
        }

        if SocketIO.isClosedNonBlocking(fd: clientFD) || shutdownFlag() {
            return
        }

        let input = InputInjector()
        input.ensureAccessibilityWarningLogged()
        let powerGuard = DisplayPowerGuard()
        powerGuard.beginKeepAwake()
        defer { powerGuard.endKeepAwake() }
        let audioMuteGuard = HostAudioMuteGuard()
        defer { audioMuteGuard.restoreAll() }
        let unlockManager = UnlockManager()
        let clipboard = ClipboardSync()
        let cursor = CursorTracker()
        let caretProbe = CaretProbeSession()
        defer { caretProbe.stop() }
        let state = ActiveSessionContext(cfg: initialCfg)

        let sendPacket: (_ type: UInt8, _ payload: Data) -> Bool = { type, payload in
            let framed = StreamProtocol.encodePacket(type: type, payload: payload)
            state.sendLock.lock()
            defer { state.sendLock.unlock() }
            return SocketIO.sendExact(fd: clientFD, data: framed)
        }

        let sendDisplayListIfChanged: (_ curCfg: StreamSessionConfig, _ activeDid: CGDirectDisplayID, _ force: Bool) -> Bool = { curCfg, activeDid, force in
            if curCfg.extendDisplay {
                return true
            }
            let hidePhys = curCfg.useVirtualDisplay && curCfg.privacyScreen && state.vddManager.currentDisplayID != 0
            let displays = state.vddManager.enumerateDisplays(hidePhysicalForPrivacy: hidePhys)
            let activeId = MacVirtualDisplayManager.stableDisplayID(for: activeDid)
            let payload = StreamProtocol.encodeDisplayList(
                DisplayListMessage(activeDisplayId: activeId, displays: displays)
            )
            state.lock.lock()
            let same = (!force && state.lastDisplayListPayload == payload)
            if !same {
                state.lastDisplayListPayload = payload
            }
            state.lock.unlock()
            if same {
                return true
            }
            return sendPacket(MsgType.displayList.rawValue, payload)
        }

        func startMedia(_ curCfg: StreamSessionConfig) -> Bool {
            state.teardownMedia()
            let sessSnap = SessionState.current(mode: self.sessionMode)
            let lockedOrPreLogin = sessSnap.isLockedOrPreLogin
            let wantAudioMute = curCfg.redirectAudio && self.sessionMode != .loginWindow && !lockedOrPreLogin
            if !wantAudioMute {
                audioMuteGuard.setMutedForRemote(false)
            }
            DisplayPowerGuard.wakeDisplay()

            do {
                let currentVirtualID = state.vddManager.currentDisplayID
                let physDisplays = MacVirtualDisplayManager.activePhysicalDisplayIDs(excluding: currentVirtualID)
                let headlessFallback = physDisplays.isEmpty && !curCfg.useVirtualDisplay && !curCfg.extendDisplay
                let deferVirtualForLock = lockedOrPreLogin && !physDisplays.isEmpty
                if self.sessionMode != .loginWindow && !lockedOrPreLogin && !CGPreflightScreenCaptureAccess() {
                    fputs("[session] failed to start macOS capture/encode: 未授予屏幕录制 TCC 权限，请在 系统设置 -> 隐私与安全性 -> 录屏与系统录音 中开启 LDQ远程\n", stderr)
                    fflush(stderr)
                    return false
                }
                let wantVirtual = !deferVirtualForLock && (curCfg.useVirtualDisplay || curCfg.extendDisplay || headlessFallback)

                var targetDisplayID: CGDirectDisplayID?
                var exactStreamW: Int?
                var exactStreamH: Int?
                var expectedLogicalW: Int?
                var expectedLogicalH: Int?
                var targetIsVirtual = false

                if wantVirtual {
                    // Stage virtual display topology & window migration first; engage black privacy
                    // curtains / local input locks only after SCStream startCapture succeeds.
                    if let activated = state.vddManager.activateOrReconfigure(
                        requestedW: curCfg.requestedWidth,
                        requestedH: curCfg.requestedHeight,
                        fps: curCfg.fps,
                        scalePercent: curCfg.streamScalePercent,
                        extendDisplay: curCfg.extendDisplay,
                        extendPlacement: curCfg.extendPlacement,
                        privacyScreen: false,
                        headlessFallback: headlessFallback,
                        blockHostInput: false
                    ) {
                        targetDisplayID = activated.displayID
                        exactStreamW = activated.spec.streamWidth
                        exactStreamH = activated.spec.streamHeight
                        expectedLogicalW = activated.spec.logicalWidth
                        expectedLogicalH = activated.spec.logicalHeight
                        targetIsVirtual = true
                    } else if curCfg.extendDisplay || physDisplays.isEmpty {
                        fputs("[session] failed to activate macOS virtual display\n", stderr)
                        fflush(stderr)
                        return false
                    } else {
                        state.vddManager.deactivateVirtualDisplayOnly()
                    }
                } else {
                    state.vddManager.deactivateVirtualDisplayOnly()
                    state.vddManager.inputGuard.configure(
                        blockLocalInput: !lockedOrPreLogin && curCfg.blockHostInput,
                        confineToVirtualBoundsPts: nil,
                        onEmergencyPanic: {}
                    )
                }

                // Multi-display selection override (when not in extend display or privacy screen mode).
                let forceVirtualOnly = curCfg.extendDisplay || (curCfg.useVirtualDisplay && curCfg.privacyScreen)
                if curCfg.hasDisplaySelect && !forceVirtualOnly {
                    let wantedStableId = curCfg.selectedDisplayId
                    var resolvedPhysicalId: String?
                    var resolvedPhysicalDid: CGDirectDisplayID?
                    if !wantedStableId.isEmpty && wantedStableId != "vdd" {
                        if let foundDid = state.vddManager.resolveDisplayID(forStableId: wantedStableId),
                           CGDisplayVendorNumber(foundDid) != DisplayTopologyPolicy.virtualVendorID {
                            resolvedPhysicalId = wantedStableId
                            resolvedPhysicalDid = foundDid
                        }
                    } else if !targetIsVirtual {
                        let mainID = CGMainDisplayID()
                        if mainID != 0 && CGDisplayVendorNumber(mainID) != DisplayTopologyPolicy.virtualVendorID {
                            resolvedPhysicalId = MacVirtualDisplayManager.stableDisplayID(for: mainID)
                            resolvedPhysicalDid = mainID
                        } else if let firstPhys = physDisplays.first {
                            resolvedPhysicalId = MacVirtualDisplayManager.stableDisplayID(for: firstPhys)
                            resolvedPhysicalDid = firstPhys
                        }
                    }

                    if let physId = resolvedPhysicalId, let physDid = resolvedPhysicalDid {
                        targetIsVirtual = false
                        targetDisplayID = physDid
                        exactStreamW = nil
                        exactStreamH = nil
                        expectedLogicalW = nil
                        expectedLogicalH = nil
                        if !lockedOrPreLogin {
                            if let applied = state.vddManager.applyPhysicalDisplayOverride(
                                displayId: physId,
                                requestedWidth: curCfg.displayOverrideWidth,
                                requestedHeight: curCfg.displayOverrideHeight,
                                scalePercent: curCfg.displayOverrideScalePercent,
                                fps: curCfg.fps
                            ) {
                                targetDisplayID = applied.displayID
                            }
                        }
                    }
                }

                let startFallbackCanvas: (_ reason: String) -> Bool = { reason in
                    audioMuteGuard.setMutedForRemote(false)
                    fputs("[session] ⚠️ \(reason); starting login wait canvas stream so auto-unlock stays reachable\n", stderr)
                    fflush(stderr)
                    do {
                        let title = self.sessionMode == .loginWindow
                            ? "macOS 处于开机未登录界面"
                            : "macOS 锁屏等待中"
                        var vidEncRef: VideoEncoder?
                        let fallbackCap = FallbackStatusCapturer(titleText: title) { pb, pts in
                            state.lock.lock()
                            let needIDR = state.forceIDR
                            if state.forceIDR { state.forceIDR = false }
                            state.lock.unlock()
                            vidEncRef?.encode(pixelBuffer: pb, pts: pts, forceKeyFrame: needIDR)
                        }
                        let geom = fallbackCap.geometry
                        let vidEnc = try VideoEncoder(
                            width: geom.streamWidth,
                            height: geom.streamHeight,
                            fps: 15,
                            bitrateBps: min(4_000_000, curCfg.effectiveBitrateBps),
                            preferHEVC: curCfg.preferHEVC,
                            seqAllocator: { state.videoSeqCounter.next() },
                            onEncodedFrame: { isIDR, isHEVC, ptsUs, seq, annexB in
                                let payload = StreamProtocol.encodeVideoFrame(
                                    isIDR: isIDR,
                                    isHEVC: isHEVC,
                                    ptsUs: ptsUs,
                                    seq: seq,
                                    annexBData: annexB
                                )
                                if !sendPacket(MsgType.videoFrame.rawValue, payload) {
                                    state.requestStop()
                                }
                            }
                        )
                        vidEncRef = vidEnc
                        let curMetrics = cursor.measureReferenceCursorMetrics(geometry: geom)
                        let videoInfo = StreamProtocol.encodeVideoInfo(
                            captureW: UInt16(geom.pixelWidth),
                            captureH: UInt16(geom.pixelHeight),
                            streamW: UInt16(geom.streamWidth),
                            streamH: UInt16(geom.streamHeight),
                            fps: 15,
                            isHEVC: curCfg.preferHEVC,
                            cursorRefHeightPx: curMetrics.refHeightPx,
                            hostScalePercent: curMetrics.scalePercent
                        )
                        guard sendPacket(MsgType.videoInfo.rawValue, videoInfo) else {
                            vidEnc.close()
                            return false
                        }
                        try fallbackCap.start()

                        state.lock.lock()
                        state.activeGeometry = geom
                        state.lastCursorRefHeightPx = curMetrics.refHeightPx
                        state.lastHostScalePercent = curMetrics.scalePercent
                        state.encoder = vidEnc
                        state.audioEncoder = nil
                        state.capturer = fallbackCap
                        state.startedLockedOrPreLogin = lockedOrPreLogin
                        state.startedWithFallbackCanvas = true
                        state.lock.unlock()
                        return true
                    } catch {
                        fputs("[session] failed to start fallback canvas: \(error.localizedDescription)\n", stderr)
                        fflush(stderr)
                        return false
                    }
                }

                do {
                    let queryReqW = (curCfg.hasDisplaySelect && !targetIsVirtual) ? 0 : curCfg.requestedWidth
                    let queryReqH = (curCfg.hasDisplaySelect && !targetIsVirtual) ? 0 : curCfg.requestedHeight
                    let (scDisplay, geom) = try ScreenCapturer.queryDisplayGeometry(
                        targetDisplayID: targetDisplayID,
                        requestedW: queryReqW,
                        requestedH: queryReqH,
                        exactStreamW: exactStreamW,
                        exactStreamH: exactStreamH,
                        expectedLogicalW: expectedLogicalW,
                        expectedLogicalH: expectedLogicalH
                    )

                    let vidEnc = try VideoEncoder(
                        width: geom.streamWidth,
                        height: geom.streamHeight,
                        fps: curCfg.fps,
                        bitrateBps: curCfg.effectiveBitrateBps,
                        preferHEVC: curCfg.preferHEVC,
                        seqAllocator: { state.videoSeqCounter.next() },
                        onEncodedFrame: { isIDR, isHEVC, ptsUs, seq, annexB in
                            let payload = StreamProtocol.encodeVideoFrame(
                                isIDR: isIDR,
                                isHEVC: isHEVC,
                                ptsUs: ptsUs,
                                seq: seq,
                                annexBData: annexB
                            )
                            if !sendPacket(MsgType.videoFrame.rawValue, payload) {
                                state.requestStop()
                            }
                        }
                    )

                    var aEnc: AudioStreamEncoder?
                    if curCfg.redirectAudio && self.sessionMode != .loginWindow {
                        let enc = AudioStreamEncoder { msgType, payload in
                            _ = sendPacket(msgType, payload)
                        }
                        enc.sendAudioInfoIfNeeded()
                        aEnc = enc
                    }

                    let cap = try ScreenCapturer(
                        display: scDisplay,
                        geometry: geom,
                        fps: curCfg.fps,
                        captureAudio: curCfg.redirectAudio && self.sessionMode != .loginWindow,
                        onVideoFrame: { pb, pts in
                            state.lock.lock()
                            let needIDR = state.forceIDR
                            if state.forceIDR { state.forceIDR = false }
                            let delayMs = state.paceDelayMs
                            state.lock.unlock()

                            if delayMs > 0 {
                                usleep(useconds_t(min(80, delayMs) * 1000))
                            }
                            vidEnc.encode(pixelBuffer: pb, pts: pts, forceKeyFrame: needIDR)
                        },
                        onAudioSample: (curCfg.redirectAudio && self.sessionMode != .loginWindow) ? { sb in
                            aEnc?.processSampleBuffer(sb)
                        } : nil
                    )

                    let curMetrics = cursor.measureReferenceCursorMetrics(geometry: geom)
                    let videoInfo = StreamProtocol.encodeVideoInfo(
                        captureW: UInt16(min(65535, geom.pixelWidth)),
                        captureH: UInt16(min(65535, geom.pixelHeight)),
                        streamW: UInt16(min(65535, geom.streamWidth)),
                        streamH: UInt16(min(65535, geom.streamHeight)),
                        fps: UInt8(min(120, curCfg.fps)),
                        isHEVC: curCfg.preferHEVC,
                        cursorRefHeightPx: curMetrics.refHeightPx,
                        hostScalePercent: curMetrics.scalePercent
                    )
                    guard sendPacket(MsgType.videoInfo.rawValue, videoInfo) else {
                        vidEnc.close()
                        aEnc?.close()
                        return false
                    }
                    _ = sendDisplayListIfChanged(curCfg, geom.displayID, true)
                    try cap.start()
                    if wantVirtual {
                        state.vddManager.updateInputAndPrivacyGuards(
                            blockHostInput: curCfg.blockHostInput,
                            extendDisplay: curCfg.extendDisplay,
                            privacyScreen: curCfg.privacyScreen
                        )
                    }
                    audioMuteGuard.setMutedForRemote(wantAudioMute)

                    state.lock.lock()
                    state.activeGeometry = geom
                    state.lastCursorRefHeightPx = curMetrics.refHeightPx
                    state.lastHostScalePercent = curMetrics.scalePercent
                    state.encoder = vidEnc
                    state.audioEncoder = aEnc
                    state.capturer = cap
                    state.startedLockedOrPreLogin = lockedOrPreLogin
                    state.startedWithFallbackCanvas = false
                    state.lock.unlock()

                    fputs("[session] ScreenCaptureKit started: display=\(geom.pixelWidth)x\(geom.pixelHeight) stream=\(geom.streamWidth)x\(geom.streamHeight) @\(curCfg.fps)fps hevc=\(curCfg.preferHEVC) audio=\(curCfg.redirectAudio && self.sessionMode != .loginWindow) lockedOrPreLogin=\(lockedOrPreLogin)\n", stdout)
                    fflush(stdout)
                    return true
                } catch {
                    if self.sessionMode == .loginWindow || lockedOrPreLogin {
                        return startFallbackCanvas(error.localizedDescription)
                    }
                    throw error
                }
            } catch {
                state.vddManager.deactivate()
                fputs("[session] failed to start macOS capture/encode: \(error.localizedDescription)\n", stderr)
                fflush(stderr)
                return false
            }
        }

        guard startMedia(initialCfg) else {
            audioMuteGuard.restoreAll()
            state.teardownAll()
            return
        }

        pthread_set_qos_class_self_np(QOS_CLASS_USER_INTERACTIVE, 0)

        caretProbe.start(
            sessionMode: self.sessionMode,
            geometryProvider: {
                state.lock.lock()
                let g = state.activeGeometry
                let fb = state.startedWithFallbackCanvas
                state.lock.unlock()
                return (g, fb)
            },
            onSampleChanged: { sample in
                let payload = StreamProtocol.encodeCaretPos(
                    valid: sample.valid,
                    x: sample.x,
                    y: sample.y,
                    height: sample.height
                )
                _ = sendPacket(MsgType.caretPos.rawValue, payload)
            },
            onImeStateChanged: { imeState in
                let payload = StreamProtocol.encodeImeState(imeState)
                _ = sendPacket(MsgType.imeState.rawValue, payload)
            }
        )

        if let unlockPw = pendingUnlockPw {
            pendingUnlockPw = nil
            unlockManager.dispatchOnce(
                passwordData: unlockPw,
                sessionMode: sessionMode,
                loginUser: loginUser,
                input: input,
                initialDelayMs: 120
            )
        }

        let recvThread = Thread { [weak self] in
            pthread_set_qos_class_self_np(QOS_CLASS_USER_INTERACTIVE, 0)
            guard let self else { return }
            let micSink = HostMicrophoneSink(allowAudioSession: self.sessionMode != .loginWindow)
            defer { micSink.close() }
            let sendMicStatus: HostMicrophoneSink.StatusReply = { req, status in
                var pkt = Data(capacity: 5)
                writeUInt32BE(req, into: &pkt)
                pkt.append(status)
                if !sendPacket(MsgType.micStatus.rawValue, pkt) {
                    state.requestStop()
                }
            }
            while !state.shouldStop(globalShutdown: self.shutdownFlag) {
                if !SocketIO.waitReadable(fd: clientFD, timeoutMs: 100) {
                    micSink.expire()
                    continue
                }
                guard let hdr = SocketIO.recvExact(fd: clientFD, count: 5) else {
                    state.requestStop()
                    break
                }
                let msgLen = Int(readUInt32BE(hdr, offset: 0))
                let msgType = hdr[4]
                if msgLen <= 0 || msgLen > ProtocolLimits.maxPacketBytes {
                    state.requestStop()
                    break
                }
                guard let body = SocketIO.recvExact(fd: clientFD, count: msgLen - 1) else {
                    state.requestStop()
                    break
                }

                state.lock.lock()
                let geom = state.activeGeometry
                let curCap = state.capturer
                state.lock.unlock()

                switch msgType {
                case MsgType.hello.rawValue, MsgType.setVideoConfig.rawValue:
                    state.lock.lock()
                    let delta = state.cfg.applyVideoConfigPayload(body)
                    if delta.reinitVideo || delta.audioChanged {
                        state.configDirty = true
                        state.forceIDR = true
                    } else {
                        if delta.bitrateChanged {
                            state.bitrateDirty = true
                        }
                        if delta.inputBlockChanged {
                            state.inputBlockDirty = true
                        }
                    }
                    state.lock.unlock()

                case MsgType.selectDisplay.rawValue:
                    state.lock.lock()
                    if state.cfg.applySelectDisplayPayload(body) {
                        state.configDirty = true
                        state.forceIDR = true
                    }
                    state.lock.unlock()

                case MsgType.requestIDR.rawValue:
                    state.lock.lock()
                    state.forceIDR = true
                    state.lock.unlock()
                    _ = curCap?.replayCachedFrameIfAvailable()

                case MsgType.setBitrateCap.rawValue:
                    state.lock.lock()
                    let capRes = state.cfg.applyBitrateCapPayload(body)
                    if capRes.changed {
                        state.bitrateDirty = true
                    }
                    state.paceDelayMs = capRes.paceDelayMs
                    state.lock.unlock()

                case MsgType.keyEvent.rawValue:
                    if body.count >= 3 {
                        let sc = readUInt16BE(body, offset: 0)
                        let kf = body[body.startIndex + 2]
                        input.injectKeyScancode(scancode: sc, isDown: (kf & 0x01) != 0, extended: (kf & 0x02) != 0)
                        caretProbe.notifyInputActivity()
                    }

                case MsgType.mouseMove.rawValue:
                    if body.count >= 4, let geom {
                        input.injectMouseMove(
                            geometry: geom,
                            x: readUInt16BE(body, offset: 0),
                            y: readUInt16BE(body, offset: 2)
                        )
                    }

                case MsgType.mouseButton.rawValue:
                    if body.count >= 6, let geom {
                        let i = body.startIndex
                        input.injectMouseButton(
                            geometry: geom,
                            button: body[i],
                            isDown: body[i + 1] != 0,
                            x: readUInt16BE(body, offset: 2),
                            y: readUInt16BE(body, offset: 4)
                        )
                        caretProbe.notifyInputActivity()
                    }

                case MsgType.mouseScroll.rawValue:
                    if body.count >= 4, let geom {
                        input.injectMouseScroll(
                            geometry: geom,
                            dx: readInt16BE(body, offset: 0),
                            dy: readInt16BE(body, offset: 2)
                        )
                    }

                case MsgType.specialAction.rawValue:
                    if let act = body.first {
                        if act == SpecialAction.disconnectLock {
                            state.requestStop(lockOnDisconnectExplicit: true)
                        } else if act == SpecialAction.extendDisconnect {
                            state.requestStop(extendDisconnectExplicit: true)
                        } else {
                            input.injectSpecialAction(act)
                            caretProbe.notifyInputActivity()
                        }
                    }

                case MsgType.clipboardText.rawValue:
                    if !body.isEmpty, let txt = String(data: body, encoding: .utf8) {
                        clipboard.applyRemoteClipboardText(txt)
                    }

                case MsgType.textInput.rawValue:
                    if !body.isEmpty, body.count <= ProtocolLimits.maxTextInputUtf8Bytes,
                       let txt = String(data: body, encoding: .utf8) {
                        input.injectUnicodeText(txt)
                        caretProbe.notifyInputActivity()
                    }

                case MsgType.unlockSession.rawValue:
                    if !body.isEmpty {
                        unlockManager.dispatchOnce(
                            passwordData: body,
                            sessionMode: self.sessionMode,
                            loginUser: self.loginUser,
                            input: input,
                            initialDelayMs: 60
                        )
                    }

                case MsgType.touchInput.rawValue:
                    if let geom, let contacts = StreamProtocol.parseTouchFrame(body) {
                        input.injectTouchFrame(geometry: geom, contacts: contacts)
                        caretProbe.notifyInputActivity()
                    }

                case MsgType.imeToggle.rawValue:
                    let reqMode = StreamProtocol.parseImeToggle(body) ?? .unknown
                    caretProbe.requestImeToggle(requestedMode: reqMode)

                case MsgType.micControl.rawValue, MsgType.micFrame.rawValue:
                    micSink.receive(type: msgType, body: body, reply: sendMicStatus)

                default:
                    break
                }
            }
        }
        recvThread.name = "ldq-streamer-recv"
        recvThread.start()

        var lastClipCheckNs: UInt64 = 0
        var lastIdleRetryNs: UInt64 = DispatchTime.now().uptimeNanoseconds
        var lastLockCheckNs: UInt64 = 0
        var lastCursorMetricsCheckNs: UInt64 = 0
        var lastDisplayListCheckNs: UInt64 = DispatchTime.now().uptimeNanoseconds
        var lastWindowClampCheckNs: UInt64 = 0

        while true {
            state.lock.lock()
            let done = state.stopSession || shutdownFlag()
            let needReinit = state.configDirty
            let needBitrate = state.bitrateDirty
            let needInputBlock = state.inputBlockDirty
            let needIDR = state.forceIDR
            let curCfg = state.cfg
            let curGeom = state.activeGeometry
            let curEnc = state.encoder
            let curCap = state.capturer
            let startedLocked = state.startedLockedOrPreLogin
            let usingFallback = state.startedWithFallbackCanvas
            if needReinit {
                state.configDirty = false
                state.bitrateDirty = false
                state.inputBlockDirty = false
            } else {
                if needBitrate { state.bitrateDirty = false }
                if needInputBlock { state.inputBlockDirty = false }
            }
            state.lock.unlock()

            if done || SocketIO.isClosedNonBlocking(fd: clientFD) {
                break
            }

            if needReinit {
                if !startMedia(curCfg) {
                    break
                }
                continue
            }
            if needBitrate {
                curEnc?.setBitrate(curCfg.effectiveBitrateBps)
            }
            if needInputBlock {
                state.vddManager.updateInputAndPrivacyGuards(
                    blockHostInput: curCfg.blockHostInput,
                    extendDisplay: curCfg.extendDisplay,
                    privacyScreen: curCfg.privacyScreen
                )
            }

            let nowNs = DispatchTime.now().uptimeNanoseconds
            if nowNs >= lastLockCheckNs, (nowNs - lastLockCheckNs) >= 250_000_000 {
                lastLockCheckNs = nowNs
                if curCfg.redirectAudio && self.sessionMode != .loginWindow && !startedLocked && !usingFallback {
                    audioMuteGuard.syncActiveEndpoints()
                }
                if startedLocked {
                    let curSessSnap = SessionState.current(mode: self.sessionMode)
                    if !curSessSnap.isLockedOrPreLogin {
                        let wantsVirtualOrFallbackUpgrade = usingFallback || curCfg.useVirtualDisplay || curCfg.extendDisplay || curCfg.privacyScreen
                        if wantsVirtualOrFallbackUpgrade {
                            fputs("[session] 🔓 macOS unlocked; reconfiguring capture and virtual display topology\n", stdout)
                            fflush(stdout)
                            state.lock.lock()
                            state.configDirty = true
                            state.forceIDR = true
                            state.startedLockedOrPreLogin = false
                            state.lock.unlock()
                            continue
                        } else {
                            state.lock.lock()
                            state.startedLockedOrPreLogin = false
                            state.lock.unlock()
                        }
                    }
                }
            }
            if needIDR, nowNs >= lastIdleRetryNs, (nowNs - lastIdleRetryNs) >= 120_000_000 {
                lastIdleRetryNs = nowNs
                if let cap = curCap, cap.hasEmittedAnyFrame() {
                    _ = cap.replayCachedFrameIfAvailable()
                }
            }

            if let curGeom, let cursorPkt = cursor.poll(geometry: curGeom, enableCache: curCfg.enableCursorCache) {
                if !sendPacket(MsgType.cursorState.rawValue, cursorPkt) {
                    break
                }
            }

            if let curGeom, nowNs >= lastCursorMetricsCheckNs, (nowNs - lastCursorMetricsCheckNs) >= 1_000_000_000 {
                lastCursorMetricsCheckNs = nowNs
                let latestMetrics = cursor.measureReferenceCursorMetrics(geometry: curGeom)
                state.lock.lock()
                let changed = (latestMetrics.refHeightPx != state.lastCursorRefHeightPx ||
                               latestMetrics.scalePercent != state.lastHostScalePercent)
                if changed {
                    state.lastCursorRefHeightPx = latestMetrics.refHeightPx
                    state.lastHostScalePercent = latestMetrics.scalePercent
                }
                state.lock.unlock()
                if changed {
                    let pkt = StreamProtocol.encodeCursorMetrics(
                        refHeightPx: latestMetrics.refHeightPx,
                        hostScalePercent: latestMetrics.scalePercent
                    )
                    if !sendPacket(MsgType.cursorMetrics.rawValue, pkt) {
                        break
                    }
                }
            }

            if let curGeom, !curCfg.extendDisplay, nowNs >= lastDisplayListCheckNs, (nowNs - lastDisplayListCheckNs) >= 1_500_000_000 {
                lastDisplayListCheckNs = nowNs
                if !sendDisplayListIfChanged(curCfg, curGeom.displayID, false) {
                    break
                }
            }

            if curCfg.useVirtualDisplay, curCfg.privacyScreen, !curCfg.extendDisplay, !startedLocked, !usingFallback,
               nowNs >= lastWindowClampCheckNs, (nowNs - lastWindowClampCheckNs) >= 1_200_000_000 {
                lastWindowClampCheckNs = nowNs
                state.vddManager.clampOpenWindowsIfPrivacy()
            }

            if nowNs >= lastClipCheckNs, (nowNs - lastClipCheckNs) >= 250_000_000 {
                lastClipCheckNs = nowNs
                if let clipData = clipboard.pollLocalChange() {
                    if !sendPacket(MsgType.clipboardText.rawValue, clipData) {
                        break
                    }
                }
            }

            usleep(12_000)
        }

        state.lock.lock()
        state.stopSession = true
        let shouldLock = !state.cfg.extendDisplay && !state.explicitExtendDisconnect
            && (state.cfg.lockOnDisconnect || state.explicitDisconnectLock)
        state.lock.unlock()

        caretProbe.stop()
        audioMuteGuard.restoreAll()
        state.teardownAll()
        input.releaseAllModifiers()

        if shouldLock {
            input.lockMacScreen()
        }
        fputs("[main] client disconnected\n", stdout)
        fflush(stdout)
    }
}
