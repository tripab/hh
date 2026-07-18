import Darwin
import Foundation

// Transport decision (PLAN §8 / §10): a small BSD-socket wrapper rather than
// NWConnection. The protocol is a synchronous one-line request/response per
// connection, which maps directly onto blocking socket calls; NWConnection's
// unix-socket support buys nothing here and adds async ceremony. Callers run
// requests off the main thread (the GUI model uses a background Task).

public enum HHClientError: Error, CustomStringConvertible, Sendable {
    case pathTooLong(String)
    case connectFailed(String, errno: Int32)
    case io(String)
    case daemon(String)
    case decode(String)

    public var description: String {
        switch self {
        case .pathTooLong(let p): return "socket path too long: \(p)"
        case .connectFailed(let p, let e):
            return "cannot connect to \(p) (\(String(cString: strerror(e)))) — daemon not running? `hh install`"
        case .io(let m): return "socket I/O: \(m)"
        case .daemon(let m): return "daemon error: \(m)"
        case .decode(let m): return "bad response: \(m)"
        }
    }
}

public struct HHClient: Sendable {
    public var socketPath: String

    public static var defaultSocketPath: String {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/hh/hh.sock").path
    }

    public init(socketPath: String = HHClient.defaultSocketPath) {
        self.socketPath = socketPath
    }

    /// One connection per request: connect, write one JSON line, read one
    /// JSON line, close (PLAN §6).
    public func requestRaw(_ req: HHRequest) throws -> Data {
        var line = try JSONEncoder().encode(req)
        line.append(0x0A)

        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw HHClientError.io("socket(): \(errno)") }
        defer { close(fd) }

        var tv = timeval(tv_sec: 10, tv_usec: 0)
        _ = setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        _ = setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))

        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let pathBytes = Array(socketPath.utf8)
        let capacity = MemoryLayout.size(ofValue: addr.sun_path) - 1
        guard pathBytes.count <= capacity else { throw HHClientError.pathTooLong(socketPath) }
        withUnsafeMutableBytes(of: &addr.sun_path) { dst in
            dst.copyBytes(from: pathBytes)
            dst[pathBytes.count] = 0
        }
        let connected = withUnsafePointer(to: &addr) { p in
            p.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                connect(fd, sa, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        guard connected == 0 else { throw HHClientError.connectFailed(socketPath, errno: errno) }

        try line.withUnsafeBytes { (buf: UnsafeRawBufferPointer) in
            var off = 0
            while off < buf.count {
                let n = write(fd, buf.baseAddress! + off, buf.count - off)
                guard n > 0 else { throw HHClientError.io("write: errno \(errno)") }
                off += n
            }
        }

        var resp = Data()
        var chunk = [UInt8](repeating: 0, count: 64 * 1024)
        while true {
            let n = read(fd, &chunk, chunk.count)
            if n < 0 { throw HHClientError.io("read: errno \(errno)") }
            if n == 0 { break }
            resp.append(contentsOf: chunk[0..<n])
            if chunk[0..<n].contains(0x0A) { break }
        }
        guard !resp.isEmpty else { throw HHClientError.io("empty response") }
        return resp
    }

    func decodeChecked<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        if let e = try? JSONDecoder().decode(HHErrorResponse.self, from: data), !e.error.isEmpty {
            throw HHClientError.daemon(e.error)
        }
        do {
            return try JSONDecoder().decode(type, from: data)
        } catch {
            throw HHClientError.decode("\(error)")
        }
    }

    public func top(windowS: Int, by: String = "cpu", k: Int = 10,
                    filter: String? = nil) throws -> HHTopResponse {
        let f = (filter?.isEmpty ?? true) ? nil : filter
        let raw = try requestRaw(HHRequest(cmd: "top", windowS: windowS, by: by, k: k, filter: f))
        return try decodeChecked(HHTopResponse.self, from: raw)
    }

    public func status() throws -> HHStatusResponse {
        try decodeChecked(HHStatusResponse.self, from: requestRaw(HHRequest(cmd: "status")))
    }

    public func config() throws -> HHConfigResponse {
        try decodeChecked(HHConfigResponse.self, from: requestRaw(HHRequest(cmd: "config")))
    }
}
