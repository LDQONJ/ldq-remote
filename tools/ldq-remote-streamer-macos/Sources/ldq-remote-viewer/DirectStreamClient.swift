import AppKit
import Darwin
import Foundation
import LdqStreamerCore

struct CursorSpriteRenderState {
    let visible: Bool
    let hasPosition: Bool
    let x: UInt16
    let y: UInt16
    let width: Int
    let height: Int
    let hotX: Int
    let hotY: Int
    let rgba: Data
    let shapeHash: UInt32
    let cacheKey: UInt64
}

/// Manages DirectStream TCP framing, decode/audio pipelines, cursor cache, clipboard sync, and input transmission.
final class DirectStreamClient {
    private let stateLock = NSLock()
    private var config: ViewerConfig
    private var activeHost: String
    private var activePort: Int
    private var generation: UInt64 = 0
    private var sockFD: Int32 = -1
    private var stopped: Bool = false
    private var generationHostUpdatingOrEnded: Bool = false

    // Outbound send queue
    private let sendCond = NSCondition()
    private var sendQueue: [Data] = []
    private var sendThread: Thread?
    private var recvThread: Thread?

    // Decode & playback pipelines
    private let decoder = VideoToolboxDecoder()
    private let decodeQueue = DispatchQueue(label: "com.ldq.remote.viewer.decode", qos: .userInteractive)
    private let audioPlayer = RemoteAudioPlayer()
    private weak var renderer: MetalVideoRenderer?

    // Video/network telemetry state
    private var currentStreamW: Int = 1920
    private var currentStreamH: Int = 1080
    private var currentCaptureW: Int = 1920
    private var currentCaptureH: Int = 1080
    private var currentVideoIsHevc: Bool = false
    private var hevcFailed: Bool = false
    private var hasReceivedVideoFrame: Bool = false
    private var lastVideoSeq: UInt32 = 0
    private var hasVideoSeq: Bool = false
    private var lastIdrRequestMs: Int64 = 0
    private var lastDecodeFailureMs: Int64 = 0

    // Decode FPS & bandwidth meter (1-second sliding report)
    private var statsWindowStartMs: Int64 = 0
    private var statsFramesDecoded: Int = 0
    private var statsBytesReceived: UInt64 = 0
    private var currentRttMs: Double = 0

    // Dynamic resolution debounce
    private var dynamicResizeWorkItem: DispatchWorkItem?
    private var pendingClientWidth: Int = 1920
    private var pendingClientHeight: Int = 1080
    private var lastDynamicTargetW: Int = 0
    private var lastDynamicTargetH: Int = 0

    // Cursor cache & state
    private var cursorCache = CursorSpriteLRUCache(capacity: 32)
    private var hadCursorUpdate: Bool = false
    private var hasCachedCursorShape: Bool = false
    private var latestCursorShapeSeq: Int = -1
    private var pendingMissingShapeHash: UInt32 = 0
    private var curRemoteX: Int = 0
    private var curRemoteY: Int = 0
    private var activeShapeWidth: Int = 0
    private var activeShapeHeight: Int = 0
    private var activeHotX: Int = 0
    private var activeHotY: Int = 0
    private var activeShapeRGBA = Data()
    private var activeShapeHash: UInt32 = 0

    // Mouse coalescing & held input tracking
    private let inputLock = NSLock()
    private var moveCoalescer = MouseMoveCoalescer()
    private var moveFlushWorkItem: DispatchWorkItem?
    private var pressedButtons = Set<UInt8>()
    private var heldScancodes = Set<WinScancode>()

    // Bidirectional clipboard sync state
    private let clipLock = NSLock()
    private var clipboardTimer: Timer?
    private var lastPasteboardChangeCount: Int = NSPasteboard.general.changeCount
    private var lastSyncedClipboardLf: String = ""
    private var suppressingLocalPasteboardUntilMs: Int64 = 0

    // Callbacks (dispatched on main queue)
    var onConnectionStateChanged: ((_ connected: Bool, _ statusText: String) -> Void)?
    var onVideoInfoChanged: ((DirectStreamVideoInfo) -> Void)?
    var onFirstFrameRendered: (() -> Void)?
    var onCursorStateChanged: ((CursorSpriteRenderState) -> Void)?
    var onCursorMetricsChanged: ((DirectStreamCursorMetrics) -> Void)?
    var onCaretPosChanged: ((DirectStreamCaretPos) -> Void)?
    var onTunnelMetrics: ((DirectStreamTunnelMetrics) -> Void)?
    var onDecodeStats: ((_ fps: Double, _ streamMbps: Double) -> Void)?
    var onHostUpdating: (() -> Void)?
    var onSessionEnded: ((_ reason: String, _ by: String) -> Void)?
    var onStreamTransportDropped: ((_ isConnectError: Bool) -> Void)?
    var onHevcFallbackToH264: (() -> Void)?
    var onResolutionAdaptingChanged: ((_ adapting: Bool) -> Void)?

    init(config: ViewerConfig, renderer: MetalVideoRenderer?) {
        self.config = config
        self.activeHost = config.host
        self.activePort = config.port
        self.renderer = renderer

        let initDims = resolveStreamDimensions(
            cfgW: config.width,
            cfgH: config.height,
            fallbackW: 1920,
            fallbackH: 1080
        )
        self.currentStreamW = initDims.width
        self.currentStreamH = initDims.height
        self.audioPlayer.setEnabled(config.redirectAudio)

        decoder.onDecodeFailure = { [weak self] isHevc, _ in
            self?.handleDecodeFailure(isHevc: isHevc)
        }
    }

    deinit {
        stop()
    }

    func setRenderer(_ renderer: MetalVideoRenderer?) {
        stateLock.lock()
        self.renderer = renderer
        stateLock.unlock()
    }

    func updateClientViewportSize(width: Int, height: Int, allowDynamicSync: Bool) {
        let w = max(640, width)
        let h = max(480, height)
        stateLock.lock()
        pendingClientWidth = w
        pendingClientHeight = h
        let dyn = allowDynamicSync && config.dynamicResolution && config.width == 0 && config.height == 0
        stateLock.unlock()

        guard dyn else { return }
        scheduleDynamicResizeSend()
    }

    func updateRTT(_ rttMs: Double) {
        stateLock.lock()
        currentRttMs = rttMs
        stateLock.unlock()
    }

    func currentConfigSnapshot() -> ViewerConfig {
        stateLock.lock()
        defer { stateLock.unlock() }
        return config
    }

    func currentStreamDimensions() -> (width: Int, height: Int) {
        stateLock.lock()
        defer { stateLock.unlock() }
        return (currentStreamW, currentStreamH)
    }

    func start() {
        stateLock.lock()
        guard !stopped, sendThread == nil else {
            stateLock.unlock()
            return
        }
        let sThread = Thread { [weak self] in self?.sendThreadLoop() }
        sThread.name = "ldq.viewer.stream.send"
        sendThread = sThread
        stateLock.unlock()

        sThread.start()
        DispatchQueue.main.async { [weak self] in
            self?.startClipboardTimer()
        }

        if !activeHost.isEmpty && activePort > 0 {
            reconnect(host: activeHost, port: activePort)
        }
    }

    func reconnect(host: String, port: Int) {
        guard !host.isEmpty, port > 0 else { return }

        stateLock.lock()
        guard !stopped else {
            stateLock.unlock()
            return
        }
        activeHost = host
        activePort = port
        generation &+= 1
        let gen = generation
        let oldFD = sockFD
        sockFD = -1
        generationHostUpdatingOrEnded = false
        hasReceivedVideoFrame = false
        hasVideoSeq = false
        cursorCache.reset()
        hadCursorUpdate = false
        hasCachedCursorShape = false
        latestCursorShapeSeq = -1
        pendingMissingShapeHash = 0
        curRemoteX = 0
        curRemoteY = 0
        activeShapeWidth = 0
        activeShapeHeight = 0
        activeHotX = 0
        activeHotY = 0
        activeShapeRGBA = Data()
        activeShapeHash = 0
        stateLock.unlock()

        if oldFD >= 0 {
            Darwin.shutdown(oldFD, SHUT_RDWR)
            Darwin.close(oldFD)
        }
        releaseAllHeldInputs()

        sendCond.lock()
        sendQueue.removeAll(keepingCapacity: false)
        sendCond.unlock()

        DispatchQueue.main.async { [weak self] in
            self?.onConnectionStateChanged?(false, "正在连接远程画面...")
        }

        let rThread = Thread { [weak self] in
            self?.connectAndReceiveLoop(host: host, port: port, generation: gen)
        }
        rThread.name = "ldq.viewer.stream.recv.\(gen)"
        stateLock.lock()
        recvThread = rThread
        stateLock.unlock()
        rThread.start()
    }

    func stop(sendGracefulLock: Bool = true) {
        stateLock.lock()
        if stopped {
            stateLock.unlock()
            return
        }
        let shouldLockRemote = sendGracefulLock && config.lockOnDisconnect
        stopped = true
        generation &+= 1
        let fd = sockFD
        stateLock.unlock()

        releaseAllHeldInputs()
        if shouldLockRemote && fd >= 0 {
            let pkt = StreamProtocol.encodePacket(
                type: MsgType.specialAction.rawValue,
                payload: ViewerWireCodec.encodeSpecialAction(SpecialAction.disconnectLock)
            )
            _ = writeAllFD(fd, data: pkt)
        }

        stateLock.lock()
        if sockFD == fd { sockFD = -1 }
        stateLock.unlock()
        if fd >= 0 {
            Darwin.shutdown(fd, SHUT_RDWR)
            Darwin.close(fd)
        }

        sendCond.lock()
        sendQueue.removeAll(keepingCapacity: false)
        sendCond.broadcast()
        sendCond.unlock()

        DispatchQueue.main.async { [weak self] in
            self?.clipboardTimer?.invalidate()
            self?.clipboardTimer = nil
        }
        audioPlayer.stop()
        decoder.reset()
    }

    // MARK: - Runtime Config & Actions

    func applyConfig(_ newConfig: ViewerConfig) {
        stateLock.lock()
        let oldDynamic = config.dynamicResolution
        config = newConfig
        let effectiveW: Int
        let effectiveH: Int
        if newConfig.width > 0 && newConfig.height > 0 {
            let res = resolveStreamDimensions(cfgW: newConfig.width, cfgH: newConfig.height, fallbackW: 1920, fallbackH: 1080)
            effectiveW = res.width
            effectiveH = res.height
            lastDynamicTargetW = 0
            lastDynamicTargetH = 0
        } else {
            let res = resolveStreamDimensions(cfgW: 0, cfgH: 0, fallbackW: pendingClientWidth, fallbackH: pendingClientHeight)
            effectiveW = res.width
            effectiveH = res.height
            if newConfig.dynamicResolution && !oldDynamic {
                lastDynamicTargetW = effectiveW
                lastDynamicTargetH = effectiveH
            }
        }
        let payload = buildVideoConfigPayloadLocked(width: effectiveW, height: effectiveH)
        let audioOn = newConfig.redirectAudio
        stateLock.unlock()

        audioPlayer.setEnabled(audioOn)
        enqueuePacket(type: MsgType.setVideoConfig.rawValue, payload: payload)
    }

    func requestIDR() {
        let now = monotonicMs()
        stateLock.lock()
        if now - lastIdrRequestMs < 900 {
            stateLock.unlock()
            return
        }
        lastIdrRequestMs = now
        stateLock.unlock()
        enqueuePacket(type: MsgType.requestIDR.rawValue)
    }

    // MARK: - Input Transmission

    func sendMouseMove(normX: UInt16, normY: UInt16) {
        let now = monotonicMs()
        stateLock.lock()
        let rtt = currentRttMs
        stateLock.unlock()

        inputLock.lock()
        let immediate = moveCoalescer.submit(x: normX, y: normY, nowMs: now, rttMs: rtt)
        inputLock.unlock()

        if let immediate {
            enqueuePacket(
                type: MsgType.mouseMove.rawValue,
                payload: ViewerWireCodec.encodeMouseMove(x: immediate.x, y: immediate.y)
            )
        } else {
            scheduleMouseMoveFlush(delayMs: MouseMoveCoalescer.selectIntervalMs(rttMs: rtt))
        }
    }

    func sendMouseButton(button: UInt8, isDown: Bool, normX: UInt16, normY: UInt16) {
        let now = monotonicMs()
        inputLock.lock()
        let pendingMove = moveCoalescer.takePendingImmediately(nowMs: now)
        if isDown {
            pressedButtons.insert(button)
        } else {
            pressedButtons.remove(button)
        }
        inputLock.unlock()

        if let pendingMove {
            enqueuePacket(
                type: MsgType.mouseMove.rawValue,
                payload: ViewerWireCodec.encodeMouseMove(x: pendingMove.x, y: pendingMove.y)
            )
        }
        enqueuePacket(
            type: MsgType.mouseButton.rawValue,
            payload: ViewerWireCodec.encodeMouseButton(button: button, isDown: isDown, x: normX, y: normY)
        )
    }

    func sendMouseScroll(dx: Int16, dy: Int16) {
        guard dx != 0 || dy != 0 else { return }
        enqueuePacket(
            type: MsgType.mouseScroll.rawValue,
            payload: ViewerWireCodec.encodeMouseScroll(dx: dx, dy: dy)
        )
    }

    func sendKey(scancode: WinScancode, isDown: Bool) {
        inputLock.lock()
        if isDown {
            heldScancodes.insert(scancode)
        } else {
            heldScancodes.remove(scancode)
        }
        inputLock.unlock()

        enqueuePacket(
            type: MsgType.keyEvent.rawValue,
            payload: ViewerWireCodec.encodeKeyEvent(
                scancode: scancode.code,
                isDown: isDown,
                extended: scancode.extended
            )
        )
    }

    func sendTextInput(_ text: String) {
        guard !text.isEmpty else { return }
        let payload = ViewerWireCodec.encodeTextInput(text)
        guard !payload.isEmpty else { return }
        enqueuePacket(type: MsgType.textInput.rawValue, payload: payload)
    }

    func sendSpecialAction(_ action: UInt8) {
        enqueuePacket(
            type: MsgType.specialAction.rawValue,
            payload: ViewerWireCodec.encodeSpecialAction(action)
        )
    }

    func releaseAllHeldInputs() {
        inputLock.lock()
        let keys = Array(heldScancodes)
        heldScancodes.removeAll()
        let buttons = Array(pressedButtons)
        pressedButtons.removeAll()
        inputLock.unlock()

        for sc in keys {
            enqueuePacket(
                type: MsgType.keyEvent.rawValue,
                payload: ViewerWireCodec.encodeKeyEvent(scancode: sc.code, isDown: false, extended: sc.extended)
            )
        }
        for btn in buttons {
            enqueuePacket(
                type: MsgType.mouseButton.rawValue,
                payload: ViewerWireCodec.encodeMouseButton(button: btn, isDown: false, x: 0, y: 0)
            )
        }
    }

    func syncLocalClipboardNow(force: Bool = false) {
        stateLock.lock()
        let allowClip = config.redirectClipboard
        let isHostWin = !config.isHostDarwin
        stateLock.unlock()
        guard allowClip else { return }

        let pb = NSPasteboard.general
        let cc = pb.changeCount
        let now = monotonicMs()

        clipLock.lock()
        if !force && now < suppressingLocalPasteboardUntilMs {
            lastPasteboardChangeCount = cc
            clipLock.unlock()
            return
        }
        if !force && cc == lastPasteboardChangeCount {
            clipLock.unlock()
            return
        }
        lastPasteboardChangeCount = cc
        clipLock.unlock()

        guard let text = pb.string(forType: .string), !text.isEmpty else { return }
        let lf = normalizeClipboardLf(text)
        guard !lf.isEmpty else { return }

        clipLock.lock()
        if !force && lf == lastSyncedClipboardLf {
            clipLock.unlock()
            return
        }
        lastSyncedClipboardLf = lf
        clipLock.unlock()

        let wireText = isHostWin ? normalizeClipboardCrLf(lf) : lf
        let payload = ViewerWireCodec.encodeClipboardPayload(wireText)
        guard !payload.isEmpty else { return }
        enqueuePacket(type: MsgType.clipboardText.rawValue, payload: payload)
    }

    // MARK: - Private Send / Recv Engine

    private func enqueuePacket(type: UInt8, payload: Data = Data()) {
        let packet = StreamProtocol.encodePacket(type: type, payload: payload)
        sendCond.lock()
        if sendQueue.count >= 1024 {
            // Drop oldest non-control mouse moves if severely backed up.
            sendQueue.removeFirst(sendQueue.count - 768)
        }
        sendQueue.append(packet)
        sendCond.signal()
        sendCond.unlock()
    }

    private func sendThreadLoop() {
        while true {
            sendCond.lock()
            while sendQueue.isEmpty {
                stateLock.lock()
                let isStopped = stopped
                stateLock.unlock()
                if isStopped {
                    sendCond.unlock()
                    return
                }
                sendCond.wait()
            }
            let packet = sendQueue.removeFirst()
            sendCond.unlock()

            stateLock.lock()
            let fd = sockFD
            let isStopped = stopped
            stateLock.unlock()
            if isStopped { return }
            guard fd >= 0 else { continue }

            _ = writeAllFD(fd, data: packet)
        }
    }

    private func connectAndReceiveLoop(host: String, port: Int, generation gen: UInt64) {
        let fd = connectTCPSocket(host: host, port: port, timeoutMs: 8000)
        guard fd >= 0 else {
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.stateLock.lock()
                let sameGen = (self.generation == gen && !self.stopped)
                self.stateLock.unlock()
                if sameGen {
                    self.onConnectionStateChanged?(false, "等待媒体通道重连...")
                    self.onStreamTransportDropped?(true)
                }
            }
            return
        }

        stateLock.lock()
        if stopped || generation != gen {
            stateLock.unlock()
            Darwin.close(fd)
            return
        }
        sockFD = fd
        let cfgSnapshot = config
        let dynDims = resolveStreamDimensions(
            cfgW: cfgSnapshot.width,
            cfgH: cfgSnapshot.height,
            fallbackW: pendingClientWidth,
            fallbackH: pendingClientHeight
        )
        currentStreamW = dynDims.width
        currentStreamH = dynDims.height
        if cfgSnapshot.width == 0 && cfgSnapshot.height == 0 {
            lastDynamicTargetW = dynDims.width
            lastDynamicTargetH = dynDims.height
        }
        let helloPayload = buildVideoConfigPayloadLocked(width: dynDims.width, height: dynDims.height)
        statsWindowStartMs = monotonicMs()
        statsFramesDecoded = 0
        statsBytesReceived = 0
        stateLock.unlock()

        decoder.reset()
        if !cfgSnapshot.authToken.isEmpty {
            enqueuePacket(type: MsgType.auth.rawValue, payload: Data(cfgSnapshot.authToken.utf8))
        }
        enqueuePacket(type: MsgType.hello.rawValue, payload: helloPayload)
        if cfgSnapshot.autoUnlockWindows && !cfgSnapshot.unlockPassword.isEmpty {
            let pw = ViewerWireCodec.encodeUnlockPayload(cfgSnapshot.unlockPassword)
            if !pw.isEmpty {
                enqueuePacket(type: MsgType.unlockSession.rawValue, payload: pw)
            }
        }

        DispatchQueue.main.async { [weak self] in
            self?.syncLocalClipboardNow(force: true)
            self?.onConnectionStateChanged?(true, "已建立媒体流，等待首帧...")
        }

        while true {
            stateLock.lock()
            let stillActive = (!stopped && generation == gen)
            stateLock.unlock()
            if !stillActive { break }

            guard let header = readExactFD(fd, length: 4) else { break }
            let totalLen = Int(readUInt32BE(header, offset: 0))
            if totalLen < 1 || totalLen > ProtocolLimits.maxPacketBytes {
                break
            }
            guard let frameBytes = readExactFD(fd, length: totalLen) else { break }
            let msgType = frameBytes[frameBytes.startIndex]
            let body = frameBytes.subdata(in: (frameBytes.startIndex + 1)..<frameBytes.endIndex)
            recordBytesReceived(totalLen + 4)

            handleInboundMessage(type: msgType, body: body, generation: gen)
        }

        stateLock.lock()
        let sameGen = (generation == gen && !stopped)
        let suppressDropCallback = generationHostUpdatingOrEnded
        if sockFD == fd {
            sockFD = -1
        }
        stateLock.unlock()
        Darwin.close(fd)

        if sameGen && !suppressDropCallback {
            DispatchQueue.main.async { [weak self] in
                self?.onConnectionStateChanged?(false, "媒体流已断开，等待控制通道重连...")
                self?.onStreamTransportDropped?(false)
            }
        }
    }

    private func handleInboundMessage(type msgType: UInt8, body: Data, generation gen: UInt64) {
        switch msgType {
        case MsgType.videoInfo.rawValue:
            if let info = ViewerWireCodec.parseVideoInfo(body) {
                stateLock.lock()
                currentCaptureW = info.captureWidth
                currentCaptureH = info.captureHeight
                currentStreamW = info.streamWidth
                currentStreamH = info.streamHeight
                currentVideoIsHevc = info.isHevc
                hasVideoSeq = false
                latestCursorShapeSeq = -1
                pendingMissingShapeHash = 0
                stateLock.unlock()

                decoder.prepareForStream(isHevc: info.isHevc)
                renderer?.updateStreamSize(width: info.streamWidth, height: info.streamHeight)
                DispatchQueue.main.async { [weak self] in
                    self?.onVideoInfoChanged?(info)
                }
            }

        case MsgType.videoFrame.rawValue:
            guard let frame = ViewerWireCodec.parseVideoFrame(body) else { return }
            stateLock.lock()
            let seqGap = hasVideoSeq && frame.seq > lastVideoSeq + 1
            lastVideoSeq = frame.seq
            hasVideoSeq = true
            stateLock.unlock()

            if seqGap && !frame.isIdr {
                requestIDR()
            }

            decodeQueue.async { [weak self] in
                guard let self else { return }
                self.stateLock.lock()
                let alive = (!self.stopped && self.generation == gen)
                self.stateLock.unlock()
                guard alive else { return }

                guard let pixelBuffer = self.decoder.decodeFrame(frame) else { return }
                self.stateLock.lock()
                let firstFrame = !self.hasReceivedVideoFrame
                self.hasReceivedVideoFrame = true
                self.statsFramesDecoded += 1
                self.stateLock.unlock()

                self.renderer?.present(pixelBuffer: pixelBuffer)
                if firstFrame {
                    DispatchQueue.main.async { [weak self] in
                        self?.onFirstFrameRendered?()
                    }
                }
            }

        case MsgType.cursorState.rawValue:
            handleCursorStatePacket(body)

        case MsgType.audioInfo.rawValue:
            if let info = ViewerWireCodec.parseAudioInfo(body) {
                audioPlayer.configure(info)
            }

        case MsgType.audioFrame.rawValue:
            stateLock.lock()
            let audioOn = config.redirectAudio
            stateLock.unlock()
            if audioOn, let frame = ViewerWireCodec.parseAudioFrame(body) {
                audioPlayer.enqueue(frame)
            }

        case MsgType.clipboardText.rawValue:
            handleRemoteClipboard(body)

        case MsgType.caretPos.rawValue:
            if let caret = ViewerWireCodec.parseCaretPos(body) {
                DispatchQueue.main.async { [weak self] in
                    self?.onCaretPosChanged?(caret)
                }
            }

        case MsgType.tunnelMetrics.rawValue:
            if let metrics = ViewerWireCodec.parseTunnelMetrics(body) {
                DispatchQueue.main.async { [weak self] in
                    self?.onTunnelMetrics?(metrics)
                }
            }

        case MsgType.hostUpdating.rawValue:
            stateLock.lock()
            if generation == gen { generationHostUpdatingOrEnded = true }
            stateLock.unlock()
            DispatchQueue.main.async { [weak self] in
                self?.onHostUpdating?()
            }

        case MsgType.sessionEnded.rawValue:
            stateLock.lock()
            if generation == gen { generationHostUpdatingOrEnded = true }
            stateLock.unlock()
            let info = ViewerWireCodec.parseSessionEnded(body)
            DispatchQueue.main.async { [weak self] in
                self?.onSessionEnded?(info.reason, info.by)
            }

        case MsgType.cursorMetrics.rawValue:
            if let cm = ViewerWireCodec.parseCursorMetrics(body) {
                DispatchQueue.main.async { [weak self] in
                    self?.onCursorMetricsChanged?(cm)
                }
            }

        default:
            break
        }
    }

    private func handleCursorStatePacket(_ body: Data) {
        guard let pkt = ViewerWireCodec.parseCursorState(body) else { return }
        stateLock.lock()
        let ignoreIdle = shouldIgnoreIdleOriginCursor(
            pkt,
            hadCursorUpdate: hadCursorUpdate,
            hasCachedShape: hasCachedCursorShape,
            curX: curRemoteX,
            curY: curRemoteY
        )
        if ignoreIdle {
            stateLock.unlock()
            return
        }
        hadCursorUpdate = true
        if pkt.hasPosition {
            curRemoteX = Int(pkt.x)
            curRemoteY = Int(pkt.y)
        }
        if pkt.hasShape || pkt.shapeRef {
            let isCachedProtocol = pkt.shapeRef || pkt.cacheStore
            if !isCachedProtocol {
                if pkt.hasShape {
                    applyCursorShapeLocked(
                        width: pkt.shapeWidth,
                        height: pkt.shapeHeight,
                        hotX: pkt.hotX,
                        hotY: pkt.hotY,
                        rgba: pkt.rgba,
                        wireHash: pkt.shapeHash
                    )
                    pendingMissingShapeHash = 0
                }
            } else {
                if pkt.hasShape && pkt.cacheStore && pkt.shapeHash != 0 {
                    cursorCache.store(CachedCursorSprite(
                        shapeHash: pkt.shapeHash,
                        shapeSeq: pkt.shapeSeq,
                        width: pkt.shapeWidth,
                        height: pkt.shapeHeight,
                        hotX: pkt.hotX,
                        hotY: pkt.hotY,
                        rgba: pkt.rgba
                    ))
                }
                let seqNewer = latestCursorShapeSeq < 0 ||
                    cursorSeqDiffU8(pkt.shapeSeq, UInt8(truncatingIfNeeded: latestCursorShapeSeq)) > 0
                if seqNewer {
                    latestCursorShapeSeq = Int(pkt.shapeSeq)
                    if pkt.hasShape {
                        applyCursorShapeLocked(
                            width: pkt.shapeWidth,
                            height: pkt.shapeHeight,
                            hotX: pkt.hotX,
                            hotY: pkt.hotY,
                            rgba: pkt.rgba,
                            wireHash: pkt.shapeHash
                        )
                        pendingMissingShapeHash = 0
                    } else if pkt.shapeRef && pkt.shapeHash != 0 {
                        if let hit = cursorCache.lookup(hash: pkt.shapeHash, seq: pkt.shapeSeq) {
                            applyCursorShapeLocked(
                                width: hit.width,
                                height: hit.height,
                                hotX: hit.hotX,
                                hotY: hit.hotY,
                                rgba: hit.rgba,
                                wireHash: hit.shapeHash
                            )
                            pendingMissingShapeHash = 0
                        } else {
                            pendingMissingShapeHash = pkt.shapeHash
                        }
                    }
                } else if pkt.hasShape && pendingMissingShapeHash != 0 && pkt.shapeHash == pendingMissingShapeHash {
                    applyCursorShapeLocked(
                        width: pkt.shapeWidth,
                        height: pkt.shapeHeight,
                        hotX: pkt.hotX,
                        hotY: pkt.hotY,
                        rgba: pkt.rgba,
                        wireHash: pkt.shapeHash
                    )
                    pendingMissingShapeHash = 0
                }
            }
        }

        let cacheKey = computeCursorCacheKeyFNV1a(
            shapeHash: activeShapeHash,
            width: UInt16(clamping: activeShapeWidth),
            height: UInt16(clamping: activeShapeHeight),
            hotX: UInt16(clamping: activeHotX),
            hotY: UInt16(clamping: activeHotY),
            rgba: activeShapeRGBA
        )
        let state = CursorSpriteRenderState(
            visible: pkt.visible,
            hasPosition: pkt.hasPosition,
            x: UInt16(clamping: curRemoteX),
            y: UInt16(clamping: curRemoteY),
            width: activeShapeWidth,
            height: activeShapeHeight,
            hotX: activeHotX,
            hotY: activeHotY,
            rgba: activeShapeRGBA,
            shapeHash: activeShapeHash,
            cacheKey: cacheKey
        )
        stateLock.unlock()

        DispatchQueue.main.async { [weak self] in
            self?.onCursorStateChanged?(state)
        }
    }

    private func applyCursorShapeLocked(
        width: UInt16,
        height: UInt16,
        hotX: UInt16,
        hotY: UInt16,
        rgba: Data,
        wireHash: UInt32
    ) {
        activeShapeWidth = Int(width)
        activeShapeHeight = Int(height)
        activeHotX = Int(hotX)
        activeHotY = Int(hotY)
        activeShapeRGBA = rgba
        activeShapeHash = wireHash != 0
            ? wireHash
            : UInt32(truncatingIfNeeded: computeCursorCacheKeyFNV1a(
                shapeHash: 0,
                width: width,
                height: height,
                hotX: hotX,
                hotY: hotY,
                rgba: rgba
            ))
        hasCachedCursorShape = true
    }

    private func handleRemoteClipboard(_ body: Data) {
        stateLock.lock()
        let allowClip = config.redirectClipboard
        stateLock.unlock()
        guard allowClip, !body.isEmpty,
              let text = String(data: body, encoding: .utf8), !text.isEmpty else {
            return
        }
        let lf = normalizeClipboardLf(text)
        guard !lf.isEmpty else { return }

        clipLock.lock()
        if lf == lastSyncedClipboardLf {
            clipLock.unlock()
            return
        }
        lastSyncedClipboardLf = lf
        suppressingLocalPasteboardUntilMs = monotonicMs() + 450
        clipLock.unlock()

        DispatchQueue.main.async { [weak self] in
            let pb = NSPasteboard.general
            pb.clearContents()
            pb.setString(lf, forType: .string)
            self?.clipLock.lock()
            self?.lastPasteboardChangeCount = pb.changeCount
            self?.clipLock.unlock()
        }
    }

    private func handleDecodeFailure(isHevc: Bool) {
        let now = monotonicMs()
        stateLock.lock()
        if now - lastDecodeFailureMs < 1500 {
            stateLock.unlock()
            return
        }
        lastDecodeFailureMs = now
        if isHevc && config.preferHevc && !hevcFailed {
            hevcFailed = true
            config.preferHevc = false
            let w = currentStreamW
            let h = currentStreamH
            let payload = buildVideoConfigPayloadLocked(width: w, height: h)
            stateLock.unlock()
            decoder.reset()
            enqueuePacket(type: MsgType.setVideoConfig.rawValue, payload: payload)
            enqueuePacket(type: MsgType.requestIDR.rawValue)
            DispatchQueue.main.async { [weak self] in
                self?.onHevcFallbackToH264?()
            }
            return
        }
        stateLock.unlock()
        requestIDR()
    }

    private func buildVideoConfigPayloadLocked(width: Int, height: Int) -> Data {
        let effHevc = config.preferHevc && !hevcFailed
        return ViewerWireCodec.encodeVideoConfig(
            width: width,
            height: height,
            fps: config.streamFps,
            bitrateMbps: config.targetBitrateMbps,
            preferHevc: effHevc,
            useVirtualDisplay: config.useVirtualDisplay,
            privacyScreen: config.privacyScreen,
            enableCursorCache: config.enableCursorCache,
            redirectAudio: config.redirectAudio,
            lockOnDisconnect: config.lockOnDisconnect,
            streamScalePercent: config.scalePercent,
            blockHostInput: config.blockHostInput
        )
    }

    private func scheduleDynamicResizeSend() {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.dynamicResizeWorkItem?.cancel()
            let work = DispatchWorkItem { [weak self] in
                guard let self else { return }
                self.stateLock.lock()
                guard !self.stopped,
                      self.config.dynamicResolution,
                      self.config.width == 0,
                      self.config.height == 0 else {
                    self.stateLock.unlock()
                    return
                }
                let dims = resolveStreamDimensions(
                    cfgW: 0,
                    cfgH: 0,
                    fallbackW: self.pendingClientWidth,
                    fallbackH: self.pendingClientHeight
                )
                if dims.width == self.lastDynamicTargetW && dims.height == self.lastDynamicTargetH {
                    self.stateLock.unlock()
                    return
                }
                self.lastDynamicTargetW = dims.width
                self.lastDynamicTargetH = dims.height
                let payload = self.buildVideoConfigPayloadLocked(width: dims.width, height: dims.height)
                self.stateLock.unlock()
                self.enqueuePacket(type: MsgType.setVideoConfig.rawValue, payload: payload)
            }
            self.dynamicResizeWorkItem = work
            DispatchQueue.main.asyncAfter(
                deadline: .now() + .milliseconds(ViewerProtocolLimits.defaultDynamicResizeDebounceMs),
                execute: work
            )
        }
    }

    private func scheduleMouseMoveFlush(delayMs: Int64) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.moveFlushWorkItem?.cancel()
            let work = DispatchWorkItem { [weak self] in
                guard let self else { return }
                self.stateLock.lock()
                let rtt = self.currentRttMs
                self.stateLock.unlock()

                let now = monotonicMs()
                self.inputLock.lock()
                let pt = self.moveCoalescer.flushIfDue(nowMs: now, rttMs: rtt)
                self.inputLock.unlock()
                if let pt {
                    self.enqueuePacket(
                        type: MsgType.mouseMove.rawValue,
                        payload: ViewerWireCodec.encodeMouseMove(x: pt.x, y: pt.y)
                    )
                }
            }
            self.moveFlushWorkItem = work
            DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(Int(delayMs)), execute: work)
        }
    }

    private func startClipboardTimer() {
        clipboardTimer?.invalidate()
        clipboardTimer = Timer.scheduledTimer(withTimeInterval: 0.25, repeats: true) { [weak self] _ in
            self?.syncLocalClipboardNow(force: false)
        }
    }

    private func recordBytesReceived(_ deltaBytes: Int) {
        let now = monotonicMs()
        stateLock.lock()
        statsBytesReceived &+= UInt64(max(0, deltaBytes))
        if statsWindowStartMs == 0 {
            statsWindowStartMs = now
        }
        let elapsed = now - statsWindowStartMs
        if elapsed >= 1000 {
            let secs = Double(elapsed) / 1000.0
            let fps = Double(statsFramesDecoded) / secs
            let mbps = (Double(statsBytesReceived) * 8.0) / (secs * 1_000_000.0)
            statsWindowStartMs = now
            statsFramesDecoded = 0
            statsBytesReceived = 0
            stateLock.unlock()
            DispatchQueue.main.async { [weak self] in
                self?.onDecodeStats?(fps, mbps)
            }
            return
        }
        stateLock.unlock()
    }
}

@inline(__always)
func monotonicMs() -> Int64 {
    Int64(DispatchTime.now().uptimeNanoseconds / 1_000_000)
}
