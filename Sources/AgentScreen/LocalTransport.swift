import Darwin
import DisplayCore
import Foundation

struct LocalEndpoint {
    let directory: String
    var socketPath: String { directory + "/control.sock" }
    var lockPath: String { directory + "/server.lock" }

    init() throws {
        let custom = ProcessInfo.processInfo.environment["AGENTSCREEN_RUNTIME_DIR"]
        if let custom, !custom.isEmpty {
            directory = custom
        } else {
            var temp = FileManager.default.temporaryDirectory.path
            while temp.count > 1 && temp.hasSuffix("/") { temp.removeLast() }
            directory = temp + "/agentscreen-\(geteuid())"
        }
        guard directory.hasPrefix("/"), !directory.contains("\0"),
              socketPath.utf8.count < MemoryLayout.size(ofValue: sockaddr_un().sun_path) else {
            throw DisplayFailure(.transport, "Use a short, absolute AgentScreen runtime directory.")
        }

        if mkdir(directory, 0o700) != 0 && errno != EEXIST { throw socketError("Create runtime directory") }
        var metadata = stat()
        guard lstat(directory, &metadata) == 0, metadata.st_uid == geteuid(),
              metadata.st_mode & mode_t(S_IFMT) == mode_t(S_IFDIR),
              metadata.st_mode & 0o077 == 0 else {
            throw DisplayFailure(.transport, "The AgentScreen runtime directory must be private and owned by your account.")
        }
    }

    func withAddress<T>(_ function: (UnsafePointer<sockaddr>, socklen_t) -> T) -> T {
        var address = sockaddr_un()
        address.sun_family = sa_family_t(AF_UNIX)
        address.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        let path = Array(socketPath.utf8)
        withUnsafeMutableBytes(of: &address.sun_path) { bytes in
            bytes.copyBytes(from: path)
            bytes[path.count] = 0
        }
        return withUnsafePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                function($0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
    }
}

private enum Wire {
    static let requestLimit = 4096
    static let responseLimit = 48 * 1024 * 1024

    static func configure(_ fd: Int32) {
        var enabled: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &enabled, socklen_t(MemoryLayout<Int32>.size))
        _ = fcntl(fd, F_SETFD, FD_CLOEXEC)
        _ = fcntl(fd, F_SETFL, 0)
        var timeout = timeval(tv_sec: 16, tv_usec: 0)
        for option in [SO_RCVTIMEO, SO_SNDTIMEO] {
            setsockopt(fd, SOL_SOCKET, option, &timeout, socklen_t(MemoryLayout<timeval>.size))
        }
    }

    static func isLocalAccount(_ fd: Int32) -> Bool {
        var uid: uid_t = 0
        var gid: gid_t = 0
        return getpeereid(fd, &uid, &gid) == 0 && uid == geteuid()
    }

    static func read(_ fd: Int32, limit: Int) throws -> Data {
        let prefix = try readExactly(fd, count: 4)
        let length = prefix.reduce(0) { ($0 << 8) | Int($1) }
        guard length > 0, length <= limit else {
            throw DisplayFailure(.transport, "The AgentScreen message exceeded its size limit.")
        }
        return try readExactly(fd, count: length)
    }

    private static func readExactly(_ fd: Int32, count: Int) throws -> Data {
        var data = Data(count: count)
        try data.withUnsafeMutableBytes { bytes in
            guard let start = bytes.baseAddress else { return }
            var offset = 0
            while offset < count {
                let received = recv(fd, start.advanced(by: offset), count - offset, 0)
                if received < 0 && errno == EINTR { continue }
                guard received > 0 else {
                    if received == 0 { throw DisplayFailure(.transport, "AgentScreen closed the connection.") }
                    throw socketError("Read AgentScreen reply")
                }
                offset += received
            }
        }
        return data
    }

    static func write(_ fd: Int32, data: Data, limit: Int) throws {
        guard !data.isEmpty, data.count <= limit else {
            throw DisplayFailure(.transport, "The AgentScreen message exceeded its size limit.")
        }
        var length = UInt32(data.count).bigEndian
        try withUnsafeBytes(of: &length) { try sendAll(fd, bytes: $0) }
        try data.withUnsafeBytes { try sendAll(fd, bytes: $0) }
    }

    private static func sendAll(_ fd: Int32, bytes: UnsafeRawBufferPointer) throws {
        guard let start = bytes.baseAddress else { return }
        var offset = 0
        while offset < bytes.count {
            let sent = send(fd, start.advanced(by: offset), bytes.count - offset, 0)
            if sent < 0 && errno == EINTR { continue }
            guard sent > 0 else { throw socketError("Write AgentScreen request") }
            offset += sent
        }
    }
}

enum LocalClient {
    static func call(_ request: DisplayRequest, startIfNeeded: Bool = true) throws -> DisplayResponse {
        let endpoint = try LocalEndpoint()
        let fd = try connectedSocket(endpoint, startIfNeeded: startIfNeeded)
        defer { Darwin.close(fd) }
        try Wire.write(fd, data: DisplayJSON.encode(request), limit: Wire.requestLimit)
        return try DisplayJSON.decode(DisplayResponse.self, from: Wire.read(fd, limit: Wire.responseLimit))
    }

    private static func connectedSocket(_ endpoint: LocalEndpoint, startIfNeeded: Bool) throws -> Int32 {
        if let fd = try connectOnce(endpoint) { return fd }
        guard startIfNeeded else { throw DisplayFailure(.transport, "AgentScreen is not running.") }

        let child = Process()
        guard let binary = Bundle.main.executableURL else {
            throw DisplayFailure(.transport, "Could not locate the AgentScreen executable.")
        }
        child.executableURL = binary
        child.arguments = ["serve"]
        child.standardInput = FileHandle.nullDevice
        child.standardOutput = FileHandle.nullDevice
        child.standardError = FileHandle.nullDevice
        try child.run()

        let clock = ContinuousClock()
        let deadline = clock.now + .seconds(5)
        repeat {
            if let fd = try connectOnce(endpoint) { return fd }
            Thread.sleep(forTimeInterval: 0.05)
        } while clock.now < deadline
        throw DisplayFailure(.transport, "The AgentScreen service did not start. Run agentscreen serve to see its diagnostic.")
    }

    private static func connectOnce(_ endpoint: LocalEndpoint) throws -> Int32? {
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw socketError("Open AgentScreen connection") }
        Wire.configure(fd)
        let result = endpoint.withAddress { Darwin.connect(fd, $0, $1) }
        guard result == 0 else {
            let failure = errno
            Darwin.close(fd)
            if failure == ENOENT || failure == ECONNREFUSED { return nil }
            throw socketError("Connect to AgentScreen", errno: failure)
        }
        guard Wire.isLocalAccount(fd) else {
            Darwin.close(fd)
            throw DisplayFailure(.transport, "The AgentScreen socket belongs to another user.")
        }
        return fd
    }
}

final class LocalServer: @unchecked Sendable {
    typealias Handler = @MainActor @Sendable (DisplayRequest) async -> DisplayResponse

    private let listenFD: Int32
    private let lockFD: Int32
    private let endpoint: LocalEndpoint
    private let slots = DispatchSemaphore(value: 12)
    private let handlers = DispatchQueue(label: "app.agentscreen.rpc.workers", qos: .userInitiated, attributes: .concurrent)
    private var source: DispatchSourceRead? // Written once on the main actor, before accepting work.
    private let handler: Handler

    init(endpoint: LocalEndpoint, handle: @escaping Handler) throws {
        self.endpoint = endpoint
        self.handler = handle

        let locked = open(endpoint.lockPath, O_RDWR | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard locked >= 0 else { throw socketError("Open the AgentScreen service lock") }
        guard flock(locked, LOCK_EX | LOCK_NB) == 0 else {
            Darwin.close(locked)
            throw DisplayFailure(.busy, "An AgentScreen service is already running.")
        }
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else {
            Darwin.close(locked)
            throw socketError("Open the AgentScreen socket")
        }
        do {
            _ = unlink(endpoint.socketPath)
            Wire.configure(fd)
            guard endpoint.withAddress({ bind(fd, $0, $1) }) == 0,
                  chmod(endpoint.socketPath, 0o600) == 0, listen(fd, 16) == 0 else {
                throw socketError("Listen on the AgentScreen socket")
            }
            guard fcntl(fd, F_SETFL, O_NONBLOCK) != -1 else {
                throw socketError("Configure the AgentScreen socket")
            }
        } catch {
            _ = unlink(endpoint.socketPath)
            Darwin.close(fd)
            Darwin.close(locked)
            throw error
        }
        lockFD = locked
        listenFD = fd
    }

    @MainActor func start() {
        let source = DispatchSource.makeReadSource(
            fileDescriptor: listenFD, queue: DispatchQueue(label: "app.agentscreen.rpc.listener")
        )
        source.setEventHandler { [weak self] in self?.acceptReadyConnections() }
        let fd = listenFD
        source.setCancelHandler { Darwin.close(fd) }
        self.source = source
        source.resume()
    }

    deinit {
        _ = unlink(endpoint.socketPath)
        if let source { source.cancel() } else { Darwin.close(listenFD) }
        Darwin.close(lockFD)
    }

    private func acceptReadyConnections() {
        while true {
            let fd = accept(listenFD, nil, nil)
            if fd < 0 {
                if errno == EINTR { continue }
                return
            }
            guard slots.wait(timeout: .now()) == .success else {
                Darwin.close(fd)
                continue
            }
            handlers.async { self.serve(fd) }
        }
    }

    private func serve(_ fd: Int32) {
        Wire.configure(fd)
        guard Wire.isLocalAccount(fd) else { finish(fd); return }
        do {
            let bytes = try Wire.read(fd, limit: Wire.requestLimit)
            let request = try DisplayJSON.decode(DisplayRequest.self, from: bytes)
            Task { @MainActor in
                let result = await handler(request)
                handlers.async { self.respond(fd, result) }
            }
        } catch {
            respond(fd, DisplayResponse(error: DisplayFailure(.invalidInput, "Invalid AgentScreen request.")))
        }
    }

    private func respond(_ fd: Int32, _ response: DisplayResponse) {
        defer { finish(fd) }
        guard let data = try? DisplayJSON.encode(response) else { return }
        if data.count <= Wire.responseLimit {
            try? Wire.write(fd, data: data, limit: Wire.responseLimit)
        } else {
            let tooLarge = DisplayResponse(
                error: DisplayFailure(.transport, "The AgentScreen reply exceeded its size limit.")
            )
            if let fallback = try? DisplayJSON.encode(tooLarge) {
                try? Wire.write(fd, data: fallback, limit: Wire.responseLimit)
            }
        }
    }

    private func finish(_ fd: Int32) {
        Darwin.close(fd)
        slots.signal()
    }
}

private func socketError(_ operation: String, errno code: Int32 = errno) -> DisplayFailure {
    DisplayFailure(.transport, "\(operation): \(String(cString: strerror(code))).")
}
