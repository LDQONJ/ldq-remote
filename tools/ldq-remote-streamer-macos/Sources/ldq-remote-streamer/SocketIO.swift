import Darwin
import Foundation

enum SocketError: Error, CustomStringConvertible {
    case invalidAddress(String)
    case syscallFailed(String, Int32)

    var description: String {
        switch self {
        case .invalidAddress(let addr):
            return "invalid listen address: \(addr)"
        case .syscallFailed(let op, let err):
            let msg = String(cString: strerror(err))
            return "\(op) failed: \(msg) (errno=\(err))"
        }
    }
}

enum SocketIO {
    static func parseHostPort(_ addr: String) throws -> (host: String, port: UInt16) {
        let trimmed = addr.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.hasPrefix("[") {
            guard let closeIdx = trimmed.firstIndex(of: "]") else {
                throw SocketError.invalidAddress(addr)
            }
            let host = String(trimmed[trimmed.index(after: trimmed.startIndex)..<closeIdx])
            let rest = trimmed[trimmed.index(after: closeIdx)...]
            guard rest.hasPrefix(":"), let port = UInt16(rest.dropFirst()), port > 0 else {
                throw SocketError.invalidAddress(addr)
            }
            return (host, port)
        }
        guard let colonIdx = trimmed.lastIndex(of: ":") else {
            throw SocketError.invalidAddress(addr)
        }
        let host = String(trimmed[..<colonIdx])
        let portStr = String(trimmed[trimmed.index(after: colonIdx)...])
        guard let port = UInt16(portStr), port > 0 else {
            throw SocketError.invalidAddress(addr)
        }
        return (host.isEmpty ? "127.0.0.1" : host, port)
    }

    static func createTCPListener(address: String) throws -> Int32 {
        let (host, port) = try parseHostPort(address)
        if host.contains(":") {
            return try createIPv6Listener(host: host, port: port)
        }
        return try createIPv4Listener(host: host, port: port)
    }

    private static func createIPv4Listener(host: String, port: UInt16) throws -> Int32 {
        let fd = Darwin.socket(AF_INET, SOCK_STREAM, 0)
        if fd < 0 {
            throw SocketError.syscallFailed("socket(AF_INET)", errno)
        }
        var ok = false
        defer { if !ok { Darwin.close(fd) } }

        var one: Int32 = 1
        _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &one, socklen_t(MemoryLayout<Int32>.size))
        _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))

        var sin = sockaddr_in()
        sin.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        sin.sin_family = sa_family_t(AF_INET)
        sin.sin_port = port.bigEndian
        if host.isEmpty || host == "0.0.0.0" {
            sin.sin_addr.s_addr = INADDR_ANY.bigEndian
        } else if Darwin.inet_pton(AF_INET, host, &sin.sin_addr) != 1 {
            throw SocketError.invalidAddress("\(host):\(port)")
        }

        let bindRes = withUnsafePointer(to: &sin) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                Darwin.bind(fd, sa, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        if bindRes != 0 {
            throw SocketError.syscallFailed("bind(\(host):\(port))", errno)
        }
        if Darwin.listen(fd, 8) != 0 {
            throw SocketError.syscallFailed("listen(\(host):\(port))", errno)
        }
        ok = true
        return fd
    }

    private static func createIPv6Listener(host: String, port: UInt16) throws -> Int32 {
        let fd = Darwin.socket(AF_INET6, SOCK_STREAM, 0)
        if fd < 0 {
            throw SocketError.syscallFailed("socket(AF_INET6)", errno)
        }
        var ok = false
        defer { if !ok { Darwin.close(fd) } }

        var one: Int32 = 1
        _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &one, socklen_t(MemoryLayout<Int32>.size))
        _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))

        var sin6 = sockaddr_in6()
        sin6.sin6_len = UInt8(MemoryLayout<sockaddr_in6>.size)
        sin6.sin6_family = sa_family_t(AF_INET6)
        sin6.sin6_port = port.bigEndian
        if Darwin.inet_pton(AF_INET6, host, &sin6.sin6_addr) != 1 {
            throw SocketError.invalidAddress("[\(host)]:\(port)")
        }

        let bindRes = withUnsafePointer(to: &sin6) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                Darwin.bind(fd, sa, socklen_t(MemoryLayout<sockaddr_in6>.size))
            }
        }
        if bindRes != 0 {
            throw SocketError.syscallFailed("bind([\(host)]:\(port))", errno)
        }
        if Darwin.listen(fd, 8) != 0 {
            throw SocketError.syscallFailed("listen([\(host)]:\(port))", errno)
        }
        ok = true
        return fd
    }

    static func acceptClient(listenerFD: Int32, timeoutMs: Int32 = 250) -> Int32? {
        guard waitReadable(fd: listenerFD, timeoutMs: timeoutMs) else {
            return nil
        }
        var storage = sockaddr_storage()
        var len = socklen_t(MemoryLayout<sockaddr_storage>.size)
        let clientFD = withUnsafeMutablePointer(to: &storage) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                Darwin.accept(listenerFD, sa, &len)
            }
        }
        if clientFD < 0 {
            return nil
        }
        configureClientSocket(clientFD)
        return clientFD
    }

    static func configureClientSocket(_ fd: Int32) {
        var one: Int32 = 1
        _ = Darwin.setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &one, socklen_t(MemoryLayout<Int32>.size))
        _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
        var bufSize: Int32 = 262_144
        _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_SNDBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
        _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
    }

    static func waitReadable(fd: Int32, timeoutMs: Int32) -> Bool {
        var pfd = pollfd(fd: fd, events: Int16(POLLIN), revents: 0)
        while true {
            let n = Darwin.poll(&pfd, 1, timeoutMs)
            if n < 0 {
                if errno == EINTR { continue }
                return false
            }
            if n == 0 {
                return false
            }
            return (pfd.revents & Int16(POLLIN | POLLERR | POLLHUP | POLLNVAL)) != 0
        }
    }

    static func isClosedNonBlocking(fd: Int32) -> Bool {
        if fd < 0 { return true }
        var pfd = pollfd(fd: fd, events: Int16(POLLIN), revents: 0)
        let n = Darwin.poll(&pfd, 1, 0)
        if n < 0 {
            return errno != EINTR
        }
        if n == 0 {
            return false
        }
        if (pfd.revents & Int16(POLLERR | POLLHUP | POLLNVAL)) != 0 {
            return true
        }
        if (pfd.revents & Int16(POLLIN)) != 0 {
            var peek: UInt8 = 0
            let r = Darwin.recv(fd, &peek, 1, MSG_PEEK)
            if r <= 0 {
                return true
            }
        }
        return false
    }

    static func recvExact(fd: Int32, count: Int) -> Data? {
        if count == 0 { return Data() }
        var buf = [UInt8](repeating: 0, count: count)
        var off = 0
        while off < count {
            let r = buf.withUnsafeMutableBytes { raw in
                Darwin.recv(fd, raw.baseAddress!.advanced(by: off), count - off, 0)
            }
            if r > 0 {
                off += r
                continue
            }
            if r < 0 && errno == EINTR {
                continue
            }
            return nil
        }
        return Data(buf)
    }

    static func sendExact(fd: Int32, data: Data) -> Bool {
        if data.isEmpty { return true }
        return data.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return true }
            var off = 0
            let total = data.count
            while off < total {
                let n = Darwin.send(fd, base.advanced(by: off), total - off, 0)
                if n > 0 {
                    off += n
                    continue
                }
                if n < 0 && errno == EINTR {
                    continue
                }
                return false
            }
            return true
        }
    }
}
