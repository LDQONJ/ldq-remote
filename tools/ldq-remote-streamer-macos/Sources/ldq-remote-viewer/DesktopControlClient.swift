import Darwin
import Foundation
import LdqStreamerCore

/// Bidirectional JSON-lines control channel between `ldq-remote-viewer` and `ldq-remote`.
final class DesktopControlClient {
    private let ctrlAddr: String
    private let ctrlToken: String

    private let stateLock = NSLock()
    private var sockFD: Int32 = -1
    private var stopped: Bool = false
    private var readerThread: Thread?

    private let sendLock = NSLock()

    var onMessage: ((ViewerControlInboundMessage) -> Void)?
    var onDisconnected: (() -> Void)?

    init(ctrlAddr: String, ctrlToken: String) {
        self.ctrlAddr = ctrlAddr.trimmingCharacters(in: .whitespacesAndNewlines)
        self.ctrlToken = ctrlToken
    }

    deinit {
        stop()
    }

    func start() {
        guard !ctrlAddr.isEmpty else { return }
        stateLock.lock()
        guard !stopped, readerThread == nil else {
            stateLock.unlock()
            return
        }
        let thread = Thread { [weak self] in
            self?.runLoop()
        }
        thread.name = "ldq.viewer.ctrl"
        readerThread = thread
        stateLock.unlock()
        thread.start()
    }

    func stop() {
        stateLock.lock()
        stopped = true
        let fd = sockFD
        sockFD = -1
        stateLock.unlock()
        if fd >= 0 {
            Darwin.shutdown(fd, SHUT_RDWR)
            Darwin.close(fd)
        }
    }

    // MARK: - Outbound Commands to ldq-remote

    func sendSwitchRoute(kind: String, addr: String) {
        sendJSONObject([
            "cmd": "switch_route",
            "kind": kind,
            "addr": addr,
        ])
    }

    func sendSaveDisplay(_ cfg: ViewerConfig) {
        var obj: [String: Any] = [
            "cmd": "save_display",
            "width": cfg.width,
            "height": cfg.height,
            "hostScreenWidth": cfg.hostScreenWidth,
            "hostScreenHeight": cfg.hostScreenHeight,
            "androidResolutionMode": cfg.isHostAndroid ? normalizeAndroidResolutionMode(cfg.androidResolutionMode) : "",
            "linuxScaleMode": cfg.isHostLinux ? normalizeLinuxScaleMode(cfg.linuxScaleMode) : "",
            "scalePercent": cfg.scalePercent,
            "fullscreen": cfg.fullscreen,
            "interceptSystemKeys": cfg.interceptSystemKeys,
            "streamFps": cfg.streamFps,
            "targetBitrateMbps": cfg.targetBitrateMbps,
            "preferHevc": cfg.preferHevc,
            "useVirtualDisplay": cfg.useVirtualDisplay,
            "privacyScreen": cfg.useVirtualDisplay ? cfg.privacyScreen : false,
            "redirectAudio": cfg.redirectAudio,
            "audioVolume": clampAudioVolume(cfg.audioVolume),
            "muteWhenUnfocused": cfg.muteWhenUnfocused,
            "redirectClipboard": cfg.redirectClipboard,
            "microphoneCodec": normalizeMicrophoneCodec(cfg.microphoneCodec),
            "showMicFloatingButton": cfg.showMicFloatingButton,
            "lockOnDisconnect": cfg.lockOnDisconnect,
            "blockHostInput": cfg.blockHostInput,
            "androidKeepUnlocked": cfg.isHostAndroid && cfg.androidKeepUnlocked,
            "androidDimScreen": cfg.isHostAndroid && cfg.androidDimScreen,
            "androidBottomNav": cfg.isHostAndroid && cfg.androidBottomNav,
        ]
        if !cfg.isHostAndroid {
            obj["selectedDisplayId"] = cfg.selectedDisplayId
            var ovDict: [String: Any] = [:]
            for (k, v) in cfg.displayOverrides {
                let norm = v.normalized()
                if !norm.isEmpty {
                    var entry: [String: Any] = [
                        "width": norm.width,
                        "height": norm.height,
                        "scalePercent": norm.scalePercent,
                    ]
                    if norm.followWindow {
                        entry["followWindow"] = true
                    }
                    ovDict[k] = entry
                }
            }
            obj["displayOverrides"] = ovDict
        }
        if cfg.supportsHostVideoEncoderSelection {
            obj["videoEncoder"] = normalizeViewerVideoEncoder(cfg.videoEncoder)
            if cfg.hostVideoEncoders.detected,
               let encData = try? JSONEncoder().encode(cfg.hostVideoEncoders),
               let encObj = try? JSONSerialization.jsonObject(with: encData) {
                obj["hostVideoEncoders"] = encObj
            }
        }
        sendJSONObject(obj)
    }

    func sendSetPortForwards(_ rules: [ViewerPortForwardRule]) {
        guard let encoded = try? JSONEncoder().encode(rules),
              let arrObj = try? JSONSerialization.jsonObject(with: encoded) else {
            return
        }
        sendJSONObject([
            "cmd": "set_port_forwards",
            "portForwards": arrObj,
        ])
    }

    func sendOpenFileTransfer() {
        sendJSONObject(["cmd": "open_file_transfer"])
    }

    func sendUploadDroppedFiles(paths: [String]) {
        guard !paths.isEmpty else { return }
        sendJSONObject([
            "cmd": "upload_dropped_files",
            "paths": paths,
        ])
    }

    func sendDisconnect() {
        sendJSONObject(["cmd": "disconnect"])
    }

    func sendSetRequireAuth(_ enabled: Bool) {
        sendJSONObject([
            "cmd": "set_require_auth",
            "requireAuthBeforeConnect": enabled,
        ])
    }

    func sendRetryReconnect() {
        sendJSONObject(["cmd": "retry_reconnect"])
    }

    func sendReconnectSession() {
        sendJSONObject(["cmd": "reconnect_session"])
    }

    func sendApplyNetworkConfig(_ update: ViewerNetworkConfigUpdate) {
        sendJSONObject(update.toJSONObject())
    }

    // MARK: - Private Transport

    private func sendJSONObject(_ obj: [String: Any]) {
        guard JSONSerialization.isValidJSONObject(obj),
              var data = try? JSONSerialization.data(withJSONObject: obj) else {
            return
        }
        data.append(0x0A) // '\n'

        sendLock.lock()
        defer { sendLock.unlock() }
        stateLock.lock()
        let fd = sockFD
        stateLock.unlock()
        guard fd >= 0 else { return }

        _ = writeAllFD(fd, data: data)
    }

    private func runLoop() {
        guard let (host, port) = Self.parseHostPort(ctrlAddr) else {
            DispatchQueue.main.async { [weak self] in self?.onDisconnected?() }
            return
        }
        let fd = connectTCPSocket(host: host, port: port, timeoutMs: 5000)
        guard fd >= 0 else {
            DispatchQueue.main.async { [weak self] in self?.onDisconnected?() }
            return
        }

        stateLock.lock()
        if stopped {
            stateLock.unlock()
            Darwin.close(fd)
            return
        }
        sockFD = fd
        stateLock.unlock()

        sendJSONObject([
            "cmd": "hello",
            "token": ctrlToken,
            "pid": Int(getpid()),
        ])

        var lineBuf = Data()
        var recvChunk = [UInt8](repeating: 0, count: 16 * 1024)
        while true {
            stateLock.lock()
            let isStopped = stopped
            stateLock.unlock()
            if isStopped { break }

            let n = recvChunk.withUnsafeMutableBytes { buf in
                Darwin.recv(fd, buf.baseAddress, buf.count, 0)
            }
            if n <= 0 {
                if n < 0 && errno == EINTR { continue }
                break
            }
            lineBuf.append(recvChunk, count: n)

            while let nlIdx = lineBuf.firstIndex(of: 0x0A) {
                let lineData = lineBuf.subdata(in: lineBuf.startIndex..<nlIdx)
                lineBuf.removeSubrange(lineBuf.startIndex...nlIdx)
                if let rawLine = String(data: lineData, encoding: .utf8)?
                    .trimmingCharacters(in: .whitespacesAndNewlines),
                   !rawLine.isEmpty,
                   let msg = ViewerControlCodec.parseInboundJSONLine(rawLine) {
                    DispatchQueue.main.async { [weak self] in
                        self?.onMessage?(msg)
                    }
                }
            }
        }

        stateLock.lock()
        let wasStopped = stopped
        if sockFD == fd {
            sockFD = -1
        }
        stateLock.unlock()
        Darwin.close(fd)

        if !wasStopped {
            DispatchQueue.main.async { [weak self] in
                self?.onDisconnected?()
            }
        }
    }

    private static func parseHostPort(_ addr: String) -> (String, Int)? {
        if addr.hasPrefix("["), let closeBracket = addr.firstIndex(of: "]") {
            let host = String(addr[addr.index(after: addr.startIndex)..<closeBracket])
            let rest = addr[addr.index(after: closeBracket)...]
            guard rest.hasPrefix(":"), let port = Int(rest.dropFirst()), port > 0 else { return nil }
            return (host, port)
        }
        guard let colon = addr.lastIndex(of: ":") else { return nil }
        let host = String(addr[..<colon])
        guard !host.isEmpty, let port = Int(addr[addr.index(after: colon)...]), port > 0 else { return nil }
        return (host, port)
    }
}

// MARK: - Shared POSIX Socket Utilities

func connectTCPSocket(host: String, port: Int, timeoutMs: Int) -> Int32 {
    guard !host.isEmpty, port > 0, port <= 65535 else { return -1 }

    var hints = addrinfo()
    hints.ai_family = AF_UNSPEC
    hints.ai_socktype = SOCK_STREAM
    hints.ai_protocol = IPPROTO_TCP

    var res: UnsafeMutablePointer<addrinfo>?
    let rc = getaddrinfo(host, String(port), &hints, &res)
    guard rc == 0, let firstAddr = res else { return -1 }
    defer { freeaddrinfo(res) }

    var cur: UnsafeMutablePointer<addrinfo>? = firstAddr
    while let ai = cur {
        let fd = Darwin.socket(ai.pointee.ai_family, ai.pointee.ai_socktype, ai.pointee.ai_protocol)
        if fd < 0 {
            cur = ai.pointee.ai_next
            continue
        }

        var yes: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &yes, socklen_t(MemoryLayout<Int32>.size))
        setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &yes, socklen_t(MemoryLayout<Int32>.size))
        var rcvBuf: Int32 = 2 * 1024 * 1024
        setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &rcvBuf, socklen_t(MemoryLayout<Int32>.size))

        let origFlags = fcntl(fd, F_GETFL, 0)
        _ = fcntl(fd, F_SETFL, origFlags | O_NONBLOCK)

        let connRes = Darwin.connect(fd, ai.pointee.ai_addr, ai.pointee.ai_addrlen)
        var connected = (connRes == 0)
        if connRes != 0 && errno == EINPROGRESS {
            var pfd = pollfd(fd: fd, events: Int16(POLLOUT), revents: 0)
            let pr = Darwin.poll(&pfd, 1, Int32(max(100, timeoutMs)))
            if pr > 0 && (pfd.revents & Int16(POLLOUT)) != 0 {
                var soErr: Int32 = 0
                var len = socklen_t(MemoryLayout<Int32>.size)
                if getsockopt(fd, SOL_SOCKET, SO_ERROR, &soErr, &len) == 0 && soErr == 0 {
                    connected = true
                }
            }
        }

        if connected {
            _ = fcntl(fd, F_SETFL, origFlags & ~O_NONBLOCK)
            return fd
        }

        Darwin.close(fd)
        cur = ai.pointee.ai_next
    }
    return -1
}

func writeAllFD(_ fd: Int32, data: Data) -> Bool {
    guard !data.isEmpty else { return true }
    return data.withUnsafeBytes { raw in
        guard let base = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return false }
        var sent = 0
        while sent < data.count {
            let n = Darwin.send(fd, base + sent, data.count - sent, 0)
            if n < 0 {
                if errno == EINTR { continue }
                if errno == EAGAIN || errno == EWOULDBLOCK {
                    var pfd = pollfd(fd: fd, events: Int16(POLLOUT), revents: 0)
                    _ = Darwin.poll(&pfd, 1, 200)
                    continue
                }
                return false
            }
            if n == 0 { return false }
            sent += n
        }
        return true
    }
}

enum SocketReadResult {
    case data(Data)
    case timeout
    case closed
}

func readExactFD(
    _ fd: Int32,
    length: Int,
    timeoutMs: Int32,
    shouldStop: () -> Bool
) -> SocketReadResult {
    guard length > 0 else { return .data(Data()) }
    var buf = [UInt8](repeating: 0, count: length)
    var readTotal = 0
    enum LoopOutcome { case ok, timeout, closed }
    let outcome = buf.withUnsafeMutableBytes { raw -> LoopOutcome in
        guard let base = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return .closed }
        while readTotal < length {
            if shouldStop() { return .closed }
            var pfd = pollfd(fd: fd, events: Int16(POLLIN), revents: 0)
            let waitMs = readTotal == 0 ? timeoutMs : max(timeoutMs, 2000)
            let pr = Darwin.poll(&pfd, 1, waitMs)
            if pr < 0 {
                if errno == EINTR { continue }
                return .closed
            }
            if pr == 0 {
                if readTotal == 0 {
                    return .timeout
                }
                continue
            }
            if (pfd.revents & Int16(POLLNVAL)) != 0 {
                return .closed
            }
            let n = Darwin.recv(fd, base + readTotal, length - readTotal, 0)
            if n < 0 {
                if errno == EINTR || errno == EAGAIN || errno == EWOULDBLOCK { continue }
                return .closed
            }
            if n == 0 { return .closed }
            readTotal += n
        }
        return .ok
    }
    switch outcome {
    case .ok: return .data(Data(buf))
    case .timeout: return .timeout
    case .closed: return .closed
    }
}

func readExactFD(_ fd: Int32, length: Int) -> Data? {
    guard length > 0 else { return Data() }
    var buf = [UInt8](repeating: 0, count: length)
    var readTotal = 0
    let ok = buf.withUnsafeMutableBytes { raw -> Bool in
        guard let base = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return false }
        while readTotal < length {
            let n = Darwin.recv(fd, base + readTotal, length - readTotal, 0)
            if n < 0 {
                if errno == EINTR { continue }
                return false
            }
            if n == 0 { return false }
            readTotal += n
        }
        return true
    }
    return ok ? Data(buf) : nil
}
