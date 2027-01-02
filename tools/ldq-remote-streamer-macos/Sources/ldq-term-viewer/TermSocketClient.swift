import Darwin
import Foundation

enum TermUIMsg {
    static let maxFramePayload: UInt32 = 16 * 1024 * 1024

    // Server (Go ldq-remote) -> Client (macOS ldq-term-viewer)
    static let initInfo: UInt8     = 0x01
    static let routeStatus: UInt8  = 0x02
    static let sessions: UInt8     = 0x03
    static let tabOpened: UInt8    = 0x04
    static let tabData: UInt8      = 0x05
    static let tabTitle: UInt8     = 0x06
    static let tabExit: UInt8      = 0x07
    static let tabClosed: UInt8    = 0x08
    static let tabError: UInt8     = 0x09
    static let focus: UInt8        = 0x0A
    static let close: UInt8         = 0x0B
    static let credsResult: UInt8      = 0x0C
    static let networkStatus: UInt8    = 0x0D
    static let stagePasteResult: UInt8 = 0x0E

    // Client -> Server
    static let openTab: UInt8       = 0x11
    static let tabInput: UInt8      = 0x12
    static let tabResize: UInt8     = 0x13
    static let tabKill: UInt8       = 0x14
    static let tabDetach: UInt8     = 0x15
    static let tabRename: UInt8     = 0x16
    static let syncSessions: UInt8  = 0x17
    static let saveCreds: UInt8     = 0x18
    static let tabReorder: UInt8    = 0x19
    static let switchRoute: UInt8   = 0x1A
    static let reconnect: UInt8     = 0x1B
    static let applyNetCfg: UInt8   = 0x1C
    static let stagePaste: UInt8    = 0x1D
}

struct TermSocketFrame {
    let msgType: UInt8
    let payload: Data
}

/// Framed POSIX Unix domain socket client matching Windows `PipeClient`:
///   [1 byte msgType][4 bytes payloadLen (uint32 LE)][payload bytes]
/// Uses an internal FIFO queue with coalesced main-thread wakeup so bursty terminal output
/// can never saturate the AppKit event queue or drop frames.
final class TermSocketClient {
    var onFramesAvailable: (() -> Void)?
    var onDisconnected: ((String, Int32) -> Void)?

    private var fd: Int32 = -1
    private let fdLock = NSLock()
    private let writeLock = NSLock()
    private let queueLock = NSLock()
    private var pendingFrames: [TermSocketFrame] = []
    private var wakeupScheduled = false
    private var closing = false
    private var readThread: Thread?

    private(set) var lastFailReason: String = ""
    private(set) var lastErrno: Int32 = 0

    deinit {
        disconnect()
    }

    func connect(socketPath: String, timeoutMs: Int = 10000) -> Bool {
        disconnect()
        let deadline = Date().addingTimeInterval(Double(timeoutMs) / 1000.0)
        var connectedFd: Int32 = -1
        var lastErr: Int32 = 0

        while Date() < deadline {
            let sock = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
            if sock < 0 {
                lastErr = errno
                break
            }
            var noSigPipe: Int32 = 1
            _ = setsockopt(sock, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))

            var addr = sockaddr_un()
            addr.sun_family = sa_family_t(AF_UNIX)
            let utf8 = Array(socketPath.utf8)
            let maxLen = MemoryLayout.size(ofValue: addr.sun_path) - 1
            if utf8.count > maxLen {
                Darwin.close(sock)
                lastFailReason = "socket_path_too_long"
                lastErrno = ENAMETOOLONG
                return false
            }
            withUnsafeMutableBytes(of: &addr.sun_path) { raw in
                raw.initializeMemory(as: UInt8.self, repeating: 0)
                for (idx, byte) in utf8.enumerated() {
                    raw[idx] = byte
                }
            }
            addr.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)

            let rc = withUnsafePointer(to: &addr) { ptr in
                ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                    Darwin.connect(sock, sa, socklen_t(MemoryLayout<sockaddr_un>.size))
                }
            }
            if rc == 0 {
                connectedFd = sock
                break
            }
            lastErr = errno
            Darwin.close(sock)
            if lastErr == ENOENT || lastErr == ECONNREFUSED {
                Thread.sleep(forTimeInterval: 0.05)
                continue
            }
            break
        }

        guard connectedFd >= 0 else {
            lastFailReason = "connect_failed"
            lastErrno = lastErr
            return false
        }

        fdLock.lock()
        fd = connectedFd
        closing = false
        fdLock.unlock()

        let thread = Thread { [weak self] in
            self?.readLoop()
        }
        thread.name = "ldq-term-ipc-reader"
        thread.qualityOfService = .userInteractive
        readThread = thread
        thread.start()
        return true
    }

    func disconnect() {
        fdLock.lock()
        closing = true
        let cur = fd
        fd = -1
        fdLock.unlock()
        if cur >= 0 {
            _ = Darwin.shutdown(cur, SHUT_RDWR)
            Darwin.close(cur)
        }
    }

    func takePendingFrames() -> [TermSocketFrame] {
        queueLock.lock()
        let out = pendingFrames
        pendingFrames.removeAll(keepingCapacity: true)
        wakeupScheduled = false
        queueLock.unlock()
        return out
    }

    @discardableResult
    func sendFrame(_ msgType: UInt8, payload: Data = Data()) -> Bool {
        guard payload.count <= Int(TermUIMsg.maxFramePayload) else { return false }
        var hdr = Data(capacity: 5)
        hdr.append(msgType)
        var lenLE = UInt32(payload.count).littleEndian
        withUnsafeBytes(of: &lenLE) { hdr.append(contentsOf: $0) }

        writeLock.lock()
        defer { writeLock.unlock() }
        fdLock.lock()
        let cur = fd
        fdLock.unlock()
        guard cur >= 0 else { return false }
        guard writeAll(fd: cur, data: hdr) else { return false }
        if !payload.isEmpty {
            return writeAll(fd: cur, data: payload)
        }
        return true
    }

    @discardableResult
    func sendJSON(_ msgType: UInt8, object: [String: Any]) -> Bool {
        guard let data = try? JSONSerialization.data(withJSONObject: object, options: []) else {
            return false
        }
        return sendFrame(msgType, payload: data)
    }

    @discardableResult
    func sendTabInput(localId: UInt32, bytes: Data) -> Bool {
        guard !bytes.isEmpty else { return true }
        var pkt = Data(capacity: 4 + bytes.count)
        var idLE = localId.littleEndian
        withUnsafeBytes(of: &idLE) { pkt.append(contentsOf: $0) }
        pkt.append(bytes)
        return sendFrame(TermUIMsg.tabInput, payload: pkt)
    }

    @discardableResult
    func sendTabResize(localId: UInt32, cols: UInt16, rows: UInt16) -> Bool {
        var pkt = Data(capacity: 8)
        var idLE = localId.littleEndian
        var cLE = cols.littleEndian
        var rLE = rows.littleEndian
        withUnsafeBytes(of: &idLE) { pkt.append(contentsOf: $0) }
        withUnsafeBytes(of: &cLE) { pkt.append(contentsOf: $0) }
        withUnsafeBytes(of: &rLE) { pkt.append(contentsOf: $0) }
        return sendFrame(TermUIMsg.tabResize, payload: pkt)
    }

    @discardableResult
    func sendTabDetach(localId: UInt32) -> Bool {
        var pkt = Data(capacity: 4)
        var idLE = localId.littleEndian
        withUnsafeBytes(of: &idLE) { pkt.append(contentsOf: $0) }
        return sendFrame(TermUIMsg.tabDetach, payload: pkt)
    }

    private func writeAll(fd: Int32, data: Data) -> Bool {
        return data.withUnsafeBytes { raw in
            guard let base = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return true }
            var sent = 0
            while sent < raw.count {
                let n = Darwin.write(fd, base + sent, raw.count - sent)
                if n > 0 {
                    sent += n
                } else if n < 0 && errno == EINTR {
                    continue
                } else {
                    return false
                }
            }
            return true
        }
    }

    private func readExact(fd: Int32, count: Int) -> (Data?, Int32) {
        if count == 0 { return (Data(), 0) }
        var buf = Data(count: count)
        var got = 0
        let err: Int32 = buf.withUnsafeMutableBytes { raw in
            guard let base = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return EIO }
            while got < count {
                let n = Darwin.read(fd, base + got, count - got)
                if n > 0 {
                    got += n
                } else if n == 0 {
                    return EPIPE
                } else if errno == EINTR {
                    continue
                } else {
                    return errno
                }
            }
            return 0
        }
        return err == 0 ? (buf, 0) : (nil, err)
    }

    private func readLoop() {
        var reason = "eof"
        var errCode: Int32 = 0

        while true {
            fdLock.lock()
            let cur = fd
            let isClosing = closing
            fdLock.unlock()
            if cur < 0 || isClosing {
                reason = "closed"
                break
            }

            let (hdrOpt, hErr) = readExact(fd: cur, count: 5)
            guard let hdr = hdrOpt else {
                reason = "read_hdr"
                errCode = hErr
                break
            }

            let msgType = hdr[0]
            let payloadLen = UInt32(hdr[1])
                | (UInt32(hdr[2]) << 8)
                | (UInt32(hdr[3]) << 16)
                | (UInt32(hdr[4]) << 24)
            if payloadLen > TermUIMsg.maxFramePayload {
                reason = "invalid_len"
                errCode = EMSGSIZE
                break
            }

            let (payloadOpt, pErr) = readExact(fd: cur, count: Int(payloadLen))
            guard let payload = payloadOpt else {
                reason = "read_payload"
                errCode = pErr
                break
            }

            enqueueFrame(TermSocketFrame(msgType: msgType, payload: payload))
        }

        fdLock.lock()
        let wasClosing = closing
        fdLock.unlock()
        if !wasClosing {
            lastFailReason = reason
            lastErrno = errCode
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.onDisconnected?(reason, errCode)
            }
        }
    }

    private func enqueueFrame(_ frame: TermSocketFrame) {
        queueLock.lock()
        pendingFrames.append(frame)
        let shouldWake = !wakeupScheduled
        if shouldWake {
            wakeupScheduled = true
        }
        queueLock.unlock()
        if shouldWake {
            DispatchQueue.main.async { [weak self] in
                self?.onFramesAvailable?()
            }
        }
    }
}
