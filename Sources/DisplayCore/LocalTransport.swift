import Darwin
import Foundation
import os

public struct LocalEndpoint: Sendable, Equatable {
    public let directory: String
    public var socketPath: String { directory + "/control.sock" }
    public var lockPath: String { directory + "/server.lock" }
    public var launchLockPath: String { directory + "/launch.lock" }

    public init(directory: String? = nil) throws {
        let resolved: String
        if let directory, !directory.isEmpty {
            resolved = directory
        } else if let custom = ProcessInfo.processInfo.environment["AGENTSCREEN_RUNTIME_DIR"], !custom.isEmpty {
            resolved = custom
        } else {
            var temp = FileManager.default.temporaryDirectory.path
            while temp.count > 1 && temp.hasSuffix("/") { temp.removeLast() }
            resolved = temp + "/agentscreen-\(geteuid())"
        }
        self.directory = resolved
        guard resolved.hasPrefix("/"), !resolved.contains("\0"),
              (resolved + "/control.sock").utf8.count < MemoryLayout.size(ofValue: sockaddr_un().sun_path) else {
            throw DisplayFailure(.transport, "Use a short, absolute AgentScreen runtime directory.")
        }

        if mkdir(resolved, 0o700) != 0 && errno != EEXIST {
            throw socketError("Create runtime directory")
        }
        var metadata = stat()
        guard lstat(resolved, &metadata) == 0,
              metadata.st_uid == geteuid(),
              metadata.st_mode & mode_t(S_IFMT) == mode_t(S_IFDIR),
              metadata.st_mode & 0o077 == 0 else {
            throw DisplayFailure(.transport, "The AgentScreen runtime directory must be private and owned by your account.")
        }
    }

    public func withAddress<T>(_ function: (UnsafePointer<sockaddr>, socklen_t) -> T) -> T {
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

public enum WireFraming {
    public static let requestMetaLimit = 16 * 1024
    public static let responseMetaLimit = 4 * 1024 * 1024
    public static let binaryAttachmentLimit = 48 * 1024 * 1024
    public static let legacyJSONResponseLimit = 48 * 1024 * 1024

    public enum IncomingFrame: Sendable {
        case v1JSON(Data)
        case v2(kind: WireCodec.MessageKind, flags: WireCodec.Flags, meta: Data, binary: Data?)
    }

    public static func configure(_ fd: Int32, timeoutSeconds: Int = 16) {
        var enabled: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &enabled, socklen_t(MemoryLayout<Int32>.size))
        _ = fcntl(fd, F_SETFD, FD_CLOEXEC)
        _ = fcntl(fd, F_SETFL, 0)
        var bufSize: Int32 = 256 * 1024
        setsockopt(fd, SOL_SOCKET, SO_SNDBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
        setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
        setTimeout(fd, seconds: timeoutSeconds)
    }

    public static func setTimeout(_ fd: Int32, seconds: Int) {
        var timeout = timeval(tv_sec: seconds, tv_usec: 0)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &timeout, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &timeout, socklen_t(MemoryLayout<timeval>.size))
    }

    public static func isLocalAccount(_ fd: Int32) -> Bool {
        var uid: uid_t = 0
        var gid: gid_t = 0
        return getpeereid(fd, &uid, &gid) == 0 && uid == geteuid()
    }

    /// Reads either a v2 binary frame or a legacy v1 4-byte length-prefixed JSON frame.
    /// Returns `nil` cleanly on orderly peer EOF at a frame boundary.
    public static func readFrameOrEOF(
        _ fd: Int32,
        metaLimit: Int,
        binaryLimit: Int
    ) throws -> IncomingFrame? {
        guard let prefix = try readPrefixOrEOF(fd, count: 4) else {
            return nil
        }
        return try readFrameAfterPrefix(fd, prefix: prefix, metaLimit: metaLimit, binaryLimit: binaryLimit)
    }

    public static func readFrame(
        _ fd: Int32,
        metaLimit: Int,
        binaryLimit: Int
    ) throws -> IncomingFrame {
        guard let frame = try readFrameOrEOF(fd, metaLimit: metaLimit, binaryLimit: binaryLimit) else {
            throw DisplayFailure(.transport, "AgentScreen closed the connection.", retryable: true)
        }
        return frame
    }

    private static func readFrameAfterPrefix(
        _ fd: Int32,
        prefix: (UInt8, UInt8, UInt8, UInt8),
        metaLimit: Int,
        binaryLimit: Int
    ) throws -> IncomingFrame {
        if prefix.0 == WireCodec.magic && prefix.1 == WireCodec.version {
            guard let kind = WireCodec.MessageKind(rawValue: prefix.2) else {
                throw DisplayFailure(.transport, "Unknown AgentScreen v2 message kind.")
            }
            let flags = WireCodec.Flags(rawValue: prefix.3)
            let lengths = try readExactly(fd, count: 8)
            let (metaLen, binLen): (Int, Int) = lengths.withUnsafeBytes { raw in
                let m = Int(UInt32(bigEndian: raw.loadUnaligned(fromByteOffset: 0, as: UInt32.self)))
                let b = Int(UInt32(bigEndian: raw.loadUnaligned(fromByteOffset: 4, as: UInt32.self)))
                return (m, b)
            }
            guard metaLen <= metaLimit, binLen <= binaryLimit else {
                throw DisplayFailure(.transport, "The AgentScreen message exceeded its size limit.")
            }
            let meta = metaLen > 0 ? try readExactly(fd, count: metaLen) : Data()
            let binary: Data? = binLen > 0 ? try readExactly(fd, count: binLen) : nil
            return .v2(kind: kind, flags: flags, meta: meta, binary: binary)
        }

        // Legacy v1 4-byte big-endian length prefix followed by UTF-8 JSON.
        let length = (Int(prefix.0) << 24) | (Int(prefix.1) << 16) | (Int(prefix.2) << 8) | Int(prefix.3)
        guard length > 0, length <= max(metaLimit, binaryLimit) else {
            throw DisplayFailure(.transport, "The AgentScreen message exceeded its size limit.")
        }
        return .v1JSON(try readExactly(fd, count: length))
    }

    /// Writes a v2 `WirePacket` in a single `writev` scatter-gather syscall (zero binary payload copy).
    public static func writePacket(_ fd: Int32, _ packet: WirePacket) throws {
        if let attachment = packet.binaryAttachment, !attachment.isEmpty {
            try sendTwoBuffers(fd, first: packet.headerAndMeta, second: attachment)
        } else {
            try sendBuffer(fd, data: packet.headerAndMeta)
        }
    }

    /// Writes a single pre-framed v2 buffer (`Data`).
    public static func writeRawFrame(_ fd: Int32, data: Data) throws {
        try sendBuffer(fd, data: data)
    }

    /// Writes a legacy v1 length-prefixed JSON payload in one `writev` syscall.
    public static func writeLegacyJSON(_ fd: Int32, data: Data, limit: Int) throws {
        guard !data.isEmpty, data.count <= limit else {
            throw DisplayFailure(.transport, "The AgentScreen message exceeded its size limit.")
        }
        var lenBE = UInt32(data.count).bigEndian
        let header = withUnsafeBytes(of: &lenBE) { Data($0) }
        try sendTwoBuffers(fd, first: header, second: data)
    }

    // MARK: - Low-Level Syscall Loops

    private static func readPrefixOrEOF(_ fd: Int32, count: Int) throws -> (UInt8, UInt8, UInt8, UInt8)? {
        var buf: (UInt8, UInt8, UInt8, UInt8) = (0, 0, 0, 0)
        let receivedAll = try withUnsafeMutableBytes(of: &buf) { raw -> Bool in
            guard let base = raw.baseAddress else { return false }
            var offset = 0
            while offset < count {
                let n = recv(fd, base.advanced(by: offset), count - offset, 0)
                if n < 0 && errno == EINTR { continue }
                if n == 0 {
                    if offset == 0 { return false }
                    throw DisplayFailure(.transport, "AgentScreen closed the connection.", retryable: true)
                }
                guard n > 0 else {
                    throw socketError("Read AgentScreen reply")
                }
                offset += n
            }
            return true
        }
        return receivedAll ? buf : nil
    }

    private static func readExactly(_ fd: Int32, count: Int) throws -> Data {
        var data = Data(count: count)
        try data.withUnsafeMutableBytes { raw in
            guard let base = raw.baseAddress else { return }
            var offset = 0
            while offset < count {
                let n = recv(fd, base.advanced(by: offset), count - offset, 0)
                if n < 0 && errno == EINTR { continue }
                guard n > 0 else {
                    if n == 0 {
                        throw DisplayFailure(.transport, "AgentScreen closed the connection.", retryable: true)
                    }
                    throw socketError("Read AgentScreen reply")
                }
                offset += n
            }
        }
        return data
    }

    private static func sendBuffer(_ fd: Int32, data: Data) throws {
        try data.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return }
            var offset = 0
            let total = raw.count
            while offset < total {
                let n = send(fd, base.advanced(by: offset), total - offset, 0)
                if n < 0 && errno == EINTR { continue }
                guard n > 0 else { throw socketError("Write AgentScreen frame") }
                offset += n
            }
        }
    }

    private static func sendTwoBuffers(_ fd: Int32, first: Data, second: Data) throws {
        try first.withUnsafeBytes { r1 in
            try second.withUnsafeBytes { r2 in
                guard let b1 = r1.baseAddress, let b2 = r2.baseAddress else { return }
                var off1 = 0
                var off2 = 0
                let len1 = r1.count
                let len2 = r2.count

                while off1 < len1 || off2 < len2 {
                    var iovs = (iovec(), iovec())
                    var iovCount: Int32 = 0
                    if off1 < len1 {
                        iovs.0 = iovec(iov_base: UnsafeMutableRawPointer(mutating: b1.advanced(by: off1)), iov_len: len1 - off1)
                        iovCount = 1
                        if off2 < len2 {
                            iovs.1 = iovec(iov_base: UnsafeMutableRawPointer(mutating: b2.advanced(by: off2)), iov_len: len2 - off2)
                            iovCount = 2
                        }
                    } else {
                        iovs.0 = iovec(iov_base: UnsafeMutableRawPointer(mutating: b2.advanced(by: off2)), iov_len: len2 - off2)
                        iovCount = 1
                    }

                    let sent = withUnsafePointer(to: &iovs) { ptr in
                        ptr.withMemoryRebound(to: iovec.self, capacity: 2) { vec in
                            writev(fd, vec, iovCount)
                        }
                    }
                    if sent < 0 && errno == EINTR { continue }
                    guard sent > 0 else { throw socketError("Write AgentScreen frame") }

                    var remaining = sent
                    if off1 < len1 {
                        let take1 = min(remaining, len1 - off1)
                        off1 += take1
                        remaining -= take1
                    }
                    if remaining > 0 {
                        off2 += remaining
                    }
                }
            }
        }
    }
}

// MARK: - Persistent Keep-Alive Local Client Pool (with socketpair hook)

public final class LocalClientPool: Sendable {
    private enum Mode: Sendable {
        case endpoint(LocalEndpoint, backendOverride: BackendKind?)
        case connectedFD
    }

    private struct PoolState {
        var idleFDs: [Int32] = []
        var closed = false
    }

    private let mode: Mode
    private let maxPoolSize: Int
    private let state: OSAllocatedUnfairLock<PoolState>
    private let singleFDLock: OSAllocatedUnfairLock<Int32?>?

    public init(endpoint: LocalEndpoint, backendOverride: BackendKind? = nil, maxPoolSize: Int = 4) {
        self.mode = .endpoint(endpoint, backendOverride: backendOverride)
        self.maxPoolSize = max(1, maxPoolSize)
        self.state = OSAllocatedUnfairLock(initialState: PoolState())
        self.singleFDLock = nil
    }

    /// Creates a client pool bound to a pre-connected kernel socket (e.g., `socketpair(AF_UNIX, SOCK_STREAM, 0)`).
    /// Enables real kernel-socket tests & benchmarks inside strict Seatbelt sandboxes.
    public init(connectedFD: Int32) {
        WireFraming.configure(connectedFD)
        self.mode = .connectedFD
        self.maxPoolSize = 1
        self.state = OSAllocatedUnfairLock(initialState: PoolState())
        self.singleFDLock = OSAllocatedUnfairLock(initialState: connectedFD)
    }

    deinit {
        closeAll()
    }

    public func closeAll() {
        let toClose: [Int32] = state.withLock { pool in
            pool.closed = true
            let fds = pool.idleFDs
            pool.idleFDs.removeAll()
            return fds
        }
        for fd in toClose {
            Darwin.close(fd)
        }
        if let singleFDLock {
            let fd = singleFDLock.withLock { current -> Int32? in
                defer { current = nil }
                return current
            }
            if let fd { Darwin.close(fd) }
        }
    }

    public func call(_ request: DisplayRequest, startIfNeeded: Bool = true) throws -> DisplayResponse {
        switch mode {
        case .connectedFD:
            guard let singleFDLock else {
                throw DisplayFailure(.transport, "Connected socket is closed.")
            }
            return try singleFDLock.withLock { fdOpt in
                guard let fd = fdOpt else {
                    throw DisplayFailure(.transport, "Connected socket is closed.")
                }
                return try Self.exchangeV2(fd: fd, request: request, keepAlive: true)
            }

        case .endpoint(let endpoint, let backendOverride):
            // 1. Try reusing a warm keep-alive connection from the pool first.
            if let warmFD = borrowFD() {
                do {
                    let response = try Self.exchangeV2(fd: warmFD, request: request, keepAlive: true)
                    returnFD(warmFD)
                    return response
                } catch {
                    Darwin.close(warmFD)
                    // Transparent single retry on stale keep-alive socket (e.g. daemon restarted).
                }
            }

            // 2. Open fresh connection (auto-launching daemon if permitted).
            let fd = try Self.connectOrLaunch(
                endpoint: endpoint,
                startIfNeeded: startIfNeeded,
                backendOverride: backendOverride
            )
            do {
                let keepAlive = request.operation != .stop
                let response = try Self.exchangeV2(fd: fd, request: request, keepAlive: keepAlive)
                if keepAlive {
                    returnFD(fd)
                } else {
                    Darwin.close(fd)
                }
                return response
            } catch {
                Darwin.close(fd)
                throw error
            }
        }
    }

    /// Opens a dedicated push-event stream (`Operation.subscribe`) over a UDS connection.
    public func openEventStream(startIfNeeded: Bool = true) throws -> AsyncThrowingStream<DisplayEvent, Error> {
        switch mode {
        case .connectedFD:
            throw DisplayFailure(.transport, "Use eventStream(overConnectedFD:) for socketpair subscriptions.")
        case .endpoint(let endpoint, let backendOverride):
            let fd = try Self.connectOrLaunch(
                endpoint: endpoint,
                startIfNeeded: startIfNeeded,
                backendOverride: backendOverride
            )
            return Self.eventStream(overConnectedFD: fd)
        }
    }

    /// Opens a push-event stream over an already-connected socket FD (e.g. `socketpair`).
    public static func eventStream(overConnectedFD fd: Int32) -> AsyncThrowingStream<DisplayEvent, Error> {
        WireFraming.configure(fd, timeoutSeconds: 0) // Blocking read until event or shutdown
        let fdBox = OSAllocatedUnfairLock<Int32?>(initialState: fd)

        return AsyncThrowingStream { continuation in
            let readerQueue = DispatchQueue(label: "dev.agentscreen.ipc.subscriber", qos: .userInitiated)
            continuation.onTermination = { _ in
                let closeFD = fdBox.withLock { current -> Int32? in
                    defer { current = nil }
                    return current
                }
                if let closeFD {
                    Darwin.shutdown(closeFD, SHUT_RDWR)
                    Darwin.close(closeFD)
                }
            }

            readerQueue.async {
                do {
                    let frame = WireCodec.encodeRequestFrame(DisplayRequest(.subscribe), keepAlive: true)
                    try WireFraming.writeRawFrame(fd, data: frame)
                    while true {
                        guard let incoming = try WireFraming.readFrameOrEOF(
                            fd,
                            metaLimit: WireFraming.responseMetaLimit,
                            binaryLimit: 0
                        ) else {
                            continuation.finish()
                            break
                        }
                        switch incoming {
                        case .v2(let kind, _, let meta, _):
                            if kind == .event {
                                let event = try WireCodec.decodeEventPayload(meta)
                                continuation.yield(event)
                                if event.kind == .stopping {
                                    continuation.finish()
                                    return
                                }
                            } else if kind == .response {
                                let resp = try WireCodec.decodeResponsePayload(meta: meta, binary: nil)
                                if let err = resp.error {
                                    continuation.finish(throwing: err)
                                    return
                                }
                            }
                        case .v1JSON(let data):
                            let resp = try DisplayJSON.decode(DisplayResponse.self, from: data)
                            if let event = resp.event {
                                continuation.yield(event)
                            } else if let err = resp.error {
                                continuation.finish(throwing: err)
                                return
                            }
                        }
                    }
                } catch {
                    let stillOpen = fdBox.withLock { $0 != nil }
                    if stillOpen {
                        continuation.finish(throwing: error)
                    } else {
                        continuation.finish()
                    }
                }
                let closeFD = fdBox.withLock { current -> Int32? in
                    defer { current = nil }
                    return current
                }
                if let closeFD { Darwin.close(closeFD) }
            }
        }
    }

    private func borrowFD() -> Int32? {
        state.withLock { pool in
            guard !pool.closed, !pool.idleFDs.isEmpty else { return nil }
            return pool.idleFDs.removeLast()
        }
    }

    private func returnFD(_ fd: Int32) {
        let shouldClose = state.withLock { pool -> Bool in
            if pool.closed || pool.idleFDs.count >= maxPoolSize {
                return true
            }
            pool.idleFDs.append(fd)
            return false
        }
        if shouldClose {
            Darwin.close(fd)
        }
    }

    private static func exchangeV2(fd: Int32, request: DisplayRequest, keepAlive: Bool) throws -> DisplayResponse {
        let wire = WireCodec.encodeRequestFrame(request, keepAlive: keepAlive)
        try WireFraming.writeRawFrame(fd, data: wire)
        let incoming = try WireFraming.readFrame(
            fd,
            metaLimit: WireFraming.responseMetaLimit,
            binaryLimit: WireFraming.binaryAttachmentLimit
        )
        switch incoming {
        case .v2(.response, _, let meta, let binary):
            return try WireCodec.decodeResponsePayload(meta: meta, binary: binary)
        case .v1JSON(let data):
            return try DisplayJSON.decode(DisplayResponse.self, from: data)
        default:
            throw DisplayFailure(.transport, "Unexpected frame kind received from AgentScreen service.")
        }
    }

    private static func connectOrLaunch(
        endpoint: LocalEndpoint,
        startIfNeeded: Bool,
        backendOverride: BackendKind?
    ) throws -> Int32 {
        if let fd = try connectOnce(endpoint) { return fd }
        guard startIfNeeded else {
            throw DisplayFailure(
                .transport,
                "AgentScreen is not running.",
                recoverySuggestion: "Start AgentScreen or run a command that starts the service automatically.",
                retryable: true
            )
        }

        // Coordinate cold-start spawning via launch.lock to prevent concurrent stampede.
        let lockFD = open(endpoint.launchLockPath, O_RDWR | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0o600)
        if lockFD >= 0 {
            _ = flock(lockFD, LOCK_EX)
        }
        defer {
            if lockFD >= 0 {
                _ = flock(lockFD, LOCK_UN)
                Darwin.close(lockFD)
            }
        }

        // Re-check after acquiring launch lock in case a peer just finished starting the service.
        if let fd = try connectOnce(endpoint) { return fd }

        let child = Process()
        guard let binary = Bundle.main.executableURL else {
            throw DisplayFailure(.transport, "Could not locate the AgentScreen executable.")
        }
        child.executableURL = binary
        var args = ["serve"]
        if let backendOverride {
            args.append(contentsOf: ["--backend", backendOverride.rawValue])
        }
        child.arguments = args
        var env = ProcessInfo.processInfo.environment
        env["AGENTSCREEN_RUNTIME_DIR"] = endpoint.directory
        if let backendOverride {
            env["AGENTSCREEN_BACKEND"] = backendOverride.rawValue
        }
        child.environment = env
        child.standardInput = FileHandle.nullDevice
        child.standardOutput = FileHandle.nullDevice
        child.standardError = FileHandle.nullDevice
        try child.run()

        let clock = ContinuousClock()
        let deadline = clock.now + .seconds(5)
        var waitSeconds = 0.005
        repeat {
            if let fd = try connectOnce(endpoint) { return fd }
            Thread.sleep(forTimeInterval: waitSeconds)
            waitSeconds = min(0.05, waitSeconds * 1.6)
        } while clock.now < deadline

        throw DisplayFailure(
            .transport,
            "The AgentScreen service did not start. Run agentscreen serve to see its diagnostic.",
            recoverySuggestion: "Run `agentscreen serve` in Terminal to inspect startup errors.",
            retryable: true
        )
    }

    private static func connectOnce(_ endpoint: LocalEndpoint) throws -> Int32? {
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw socketError("Open AgentScreen connection") }
        WireFraming.configure(fd)
        let result = endpoint.withAddress { Darwin.connect(fd, $0, $1) }
        guard result == 0 else {
            let failure = errno
            Darwin.close(fd)
            if failure == ENOENT || failure == ECONNREFUSED { return nil }
            throw socketError("Connect to AgentScreen", errno: failure)
        }
        guard WireFraming.isLocalAccount(fd) else {
            Darwin.close(fd)
            throw DisplayFailure(.transport, "The AgentScreen socket belongs to another user.")
        }
        return fd
    }
}

public enum LocalClient {
    private static let sharedPools = OSAllocatedUnfairLock<[String: LocalClientPool]>(initialState: [:])

    public static func pool(
        for endpoint: LocalEndpoint,
        backendOverride: BackendKind? = nil
    ) -> LocalClientPool {
        let key = "\(endpoint.directory)|\(backendOverride?.rawValue ?? "")"
        return sharedPools.withLock { pools in
            if let existing = pools[key] { return existing }
            let created = LocalClientPool(endpoint: endpoint, backendOverride: backendOverride)
            pools[key] = created
            return created
        }
    }

    public static func call(
        _ request: DisplayRequest,
        startIfNeeded: Bool = true,
        backendOverride: BackendKind? = nil
    ) throws -> DisplayResponse {
        let endpoint = try LocalEndpoint()
        return try pool(for: endpoint, backendOverride: backendOverride)
            .call(request, startIfNeeded: startIfNeeded)
    }

    /// Legacy v1 one-shot JSON call helper (kept for compatibility verification & benchmarks).
    public static func callLegacyV1(fd: Int32, request: DisplayRequest) throws -> DisplayResponse {
        try WireFraming.writeLegacyJSON(fd, data: DisplayJSON.encode(request), limit: WireFraming.requestMetaLimit)
        let frame = try WireFraming.readFrame(
            fd,
            metaLimit: WireFraming.legacyJSONResponseLimit,
            binaryLimit: WireFraming.legacyJSONResponseLimit
        )
        switch frame {
        case .v1JSON(let data):
            return try DisplayJSON.decode(DisplayResponse.self, from: data)
        case .v2(.response, _, let meta, let binary):
            return try WireCodec.decodeResponsePayload(meta: meta, binary: binary)
        default:
            throw DisplayFailure(.transport, "Unexpected legacy reply frame.")
        }
    }
}

// MARK: - LocalServer (v1 + v2 Keep-Alive + Push Subscriptions + socketpair Hook)

public final class LocalServer: Sendable {
    public typealias RequestHandler = @MainActor @Sendable (DisplayRequest) async -> DisplayResponse
    public typealias SubscribeHandler = @MainActor @Sendable () -> AsyncStream<DisplayEvent>

    private struct LifecycleState {
        var listenFD: Int32?
        var lockFD: Int32?
        var source: DispatchSourceRead?
        var stopped = false
        var activeFDs: Set<Int32> = []
    }

    private let endpoint: LocalEndpoint?
    private let slots: DispatchSemaphore
    private let workers = DispatchQueue(label: "dev.agentscreen.rpc.workers", qos: .userInitiated, attributes: .concurrent)
    private let listenerQueue = DispatchQueue(label: "dev.agentscreen.rpc.listener", qos: .userInitiated)
    private let handler: RequestHandler
    private let subscribeHandler: SubscribeHandler?
    private let lifecycle: OSAllocatedUnfairLock<LifecycleState>

    public init(
        endpoint: LocalEndpoint,
        maxConcurrentConnections: Int = 24,
        handle: @escaping RequestHandler,
        subscribe: SubscribeHandler? = nil
    ) throws {
        self.endpoint = endpoint
        self.slots = DispatchSemaphore(value: max(4, maxConcurrentConnections))
        self.handler = handle
        self.subscribeHandler = subscribe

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
            WireFraming.configure(fd)
            guard endpoint.withAddress({ bind(fd, $0, $1) }) == 0,
                  chmod(endpoint.socketPath, 0o600) == 0,
                  listen(fd, 32) == 0 else {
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

        self.lifecycle = OSAllocatedUnfairLock(initialState: LifecycleState(listenFD: fd, lockFD: locked))
    }

    /// Creates a headless `LocalServer` with no bound filesystem socket, driven via `serveConnectedSocket(_:)`.
    /// Designed for Seatbelt-sandboxed `socketpair` tests and benchmarks.
    public init(
        maxConcurrentConnections: Int = 24,
        handle: @escaping RequestHandler,
        subscribe: SubscribeHandler? = nil
    ) {
        self.endpoint = nil
        self.slots = DispatchSemaphore(value: max(4, maxConcurrentConnections))
        self.handler = handle
        self.subscribeHandler = subscribe
        self.lifecycle = OSAllocatedUnfairLock(initialState: LifecycleState())
    }

    @MainActor
    public func start() {
        lifecycle.withLock { state in
            guard !state.stopped, state.source == nil, let fd = state.listenFD else { return }
            let source = DispatchSource.makeReadSource(fileDescriptor: fd, queue: listenerQueue)
            source.setEventHandler { [weak self] in
                self?.acceptReadyConnections()
            }
            source.setCancelHandler {
                Darwin.close(fd)
            }
            state.source = source
            state.listenFD = nil // Owned by source cancel handler now.
            source.resume()
        }
    }

    /// Serves a pre-connected kernel socket FD (e.g. one end of `socketpair(AF_UNIX, SOCK_STREAM, 0)`).
    public func serveConnectedSocket(_ fd: Int32) {
        guard slots.wait(timeout: .now() + .seconds(2)) == .success else {
            Darwin.close(fd)
            return
        }
        registerActiveFD(fd)
        workers.async { [weak self] in
            self?.serveLoop(fd)
        }
    }

    /// Gracefully stops accepting new connections, unlinks socket, closes active sockets, and releases lock.
    public func stop() {
        let cleanup = lifecycle.withLock { state -> (DispatchSourceRead?, Int32?, Int32?, [Int32]) in
            guard !state.stopped else { return (nil, nil, nil, []) }
            state.stopped = true
            let source = state.source
            let listenFD = state.listenFD
            let lockFD = state.lockFD
            let active = Array(state.activeFDs)
            state.source = nil
            state.listenFD = nil
            state.lockFD = nil
            return (source, listenFD, lockFD, active)
        }

        if let endpoint {
            _ = unlink(endpoint.socketPath)
        }
        if let source = cleanup.0 {
            source.cancel()
        } else if let listenFD = cleanup.1 {
            Darwin.close(listenFD)
        }
        for fd in cleanup.3 {
            Darwin.shutdown(fd, SHUT_RDWR)
        }
        if let lockFD = cleanup.2 {
            _ = flock(lockFD, LOCK_UN)
            Darwin.close(lockFD)
        }
    }

    deinit {
        stop()
    }

    private func registerActiveFD(_ fd: Int32) {
        lifecycle.withLock { _ = $0.activeFDs.insert(fd) }
    }

    private func unregisterAndClose(_ fd: Int32) {
        lifecycle.withLock { _ = $0.activeFDs.remove(fd) }
        Darwin.close(fd)
        slots.signal()
    }

    private func acceptReadyConnections() {
        guard let listenFD = lifecycle.withLock({ state -> Int32? in
            guard !state.stopped, let source = state.source else { return nil }
            return Int32(source.handle)
        }) else { return }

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
            registerActiveFD(fd)
            workers.async { [weak self] in
                self?.serveLoop(fd)
            }
        }
    }

    private func serveLoop(_ fd: Int32) {
        WireFraming.configure(fd, timeoutSeconds: 30)
        guard WireFraming.isLocalAccount(fd) else {
            unregisterAndClose(fd)
            return
        }

        // Handle one-shot v1 JSON, persistent keep-alive v2 requests, or streaming `.subscribe`.
        while !lifecycle.withLock({ $0.stopped }) {
            let incoming: WireFraming.IncomingFrame
            do {
                guard let frame = try WireFraming.readFrameOrEOF(
                    fd,
                    metaLimit: WireFraming.requestMetaLimit,
                    binaryLimit: 0
                ) else {
                    break
                }
                incoming = frame
            } catch {
                break
            }

            switch incoming {
            case .v1JSON(let data):
                let request: DisplayRequest
                do {
                    request = try DisplayJSON.decode(DisplayRequest.self, from: data)
                } catch {
                    let errResp = DisplayResponse(error: DisplayFailure(.invalidInput, "Invalid AgentScreen request."))
                    if let payload = try? DisplayJSON.encode(errResp) {
                        try? WireFraming.writeLegacyJSON(fd, data: payload, limit: WireFraming.legacyJSONResponseLimit)
                    }
                    break
                }
                let response = syncExecute(request)
                if let payload = try? DisplayJSON.encode(response) {
                    if payload.count <= WireFraming.legacyJSONResponseLimit {
                        try? WireFraming.writeLegacyJSON(fd, data: payload, limit: WireFraming.legacyJSONResponseLimit)
                    } else {
                        let tooLarge = DisplayResponse(
                            error: DisplayFailure(.transport, "The AgentScreen reply exceeded its size limit.")
                        )
                        if let fallback = try? DisplayJSON.encode(tooLarge) {
                            try? WireFraming.writeLegacyJSON(fd, data: fallback, limit: WireFraming.legacyJSONResponseLimit)
                        }
                    }
                }
                // Legacy v1 protocol is always one-shot.
                unregisterAndClose(fd)
                return

            case .v2(let kind, let flags, let meta, _):
                guard kind == .request else {
                    let packet = WireCodec.encodeResponseParts(
                        DisplayResponse(error: DisplayFailure(.invalidInput, "Expected request frame.")),
                        keepAlive: false
                    )
                    try? WireFraming.writePacket(fd, packet)
                    unregisterAndClose(fd)
                    return
                }
                let request: DisplayRequest
                do {
                    request = try WireCodec.decodeRequestPayload(meta)
                } catch {
                    let packet = WireCodec.encodeResponseParts(
                        DisplayResponse(error: DisplayFailure(.invalidInput, "Invalid AgentScreen request.")),
                        keepAlive: false
                    )
                    try? WireFraming.writePacket(fd, packet)
                    unregisterAndClose(fd)
                    return
                }

                if request.operation == .subscribe {
                    serveSubscription(fd)
                    unregisterAndClose(fd)
                    return
                }

                let response = syncExecute(request)
                let keepAlive = flags.contains(.keepAlive) && request.operation != .stop
                let packet = WireCodec.encodeResponseParts(response, keepAlive: keepAlive)
                let metaBytes = max(0, packet.headerAndMeta.count - WireCodec.headerSize)
                let binBytes = packet.binaryAttachment?.count ?? 0
                do {
                    if metaBytes <= WireFraming.responseMetaLimit && binBytes <= WireFraming.binaryAttachmentLimit {
                        try WireFraming.writePacket(fd, packet)
                    } else {
                        let tooLarge = WireCodec.encodeResponseParts(
                            DisplayResponse(error: DisplayFailure(.transport, "The AgentScreen reply exceeded its size limit.")),
                            keepAlive: keepAlive
                        )
                        try WireFraming.writePacket(fd, tooLarge)
                    }
                } catch {
                    break
                }
                if !keepAlive {
                    unregisterAndClose(fd)
                    return
                }
            }
        }

        unregisterAndClose(fd)
    }

    private func syncExecute(_ request: DisplayRequest) -> DisplayResponse {
        let sem = DispatchSemaphore(value: 0)
        let box = OSAllocatedUnfairLock<DisplayResponse?>(initialState: nil)
        let fn = handler
        Task { @MainActor in
            let res = await fn(request)
            box.withLock { $0 = res }
            sem.signal()
        }
        sem.wait()
        return box.withLock { $0 } ?? DisplayResponse(error: DisplayFailure(.unavailable, "No response produced."))
    }

    private func serveSubscription(_ fd: Int32) {
        guard let subscribeHandler else {
            let packet = WireCodec.encodeResponseParts(
                DisplayResponse(error: DisplayFailure(.unavailable, "Subscriptions are not supported by this server.")),
                keepAlive: false
            )
            try? WireFraming.writePacket(fd, packet)
            return
        }

        let taskDone = DispatchSemaphore(value: 0)
        let task = Task { @MainActor in
            defer { taskDone.signal() }
            let stream = subscribeHandler()
            for await event in stream {
                if Task.isCancelled { break }
                let frame = WireCodec.encodeEventFrame(event)
                let ok = await withCheckedContinuation { (cont: CheckedContinuation<Bool, Never>) in
                    workers.async {
                        do {
                            try WireFraming.writeRawFrame(fd, data: frame)
                            cont.resume(returning: true)
                        } catch {
                            cont.resume(returning: false)
                        }
                    }
                }
                if !ok || event.kind == .stopping || Task.isCancelled {
                    break
                }
            }
        }

        // Watch fd for peer disconnect (EOF/RST) or server stop so idle subscribers
        // release their worker thread and concurrency slot immediately.
        let watcherQueue = DispatchQueue(label: "dev.agentscreen.rpc.subwatch", qos: .utility)
        let readSource = DispatchSource.makeReadSource(fileDescriptor: fd, queue: watcherQueue)
        let watcherDone = DispatchSemaphore(value: 0)
        readSource.setEventHandler { [weak self] in
            var probe: UInt8 = 0
            let n = recv(fd, &probe, 1, MSG_PEEK | MSG_DONTWAIT)
            let stopped = self?.lifecycle.withLock { $0.stopped } ?? true
            if stopped || n == 0 || (n < 0 && errno != EAGAIN && errno != EWOULDBLOCK && errno != EINTR) {
                task.cancel()
                readSource.cancel()
            } else if n > 0 {
                // Drain unexpected client bytes so the level-triggered read source does not spin.
                var discard = [UInt8](repeating: 0, count: 64)
                _ = recv(fd, &discard, discard.count, MSG_DONTWAIT)
            }
        }
        readSource.setCancelHandler {
            watcherDone.signal()
        }
        readSource.resume()

        // If server already stopped before watcher armed, cancel immediately.
        if lifecycle.withLock({ $0.stopped }) {
            task.cancel()
            readSource.cancel()
        }

        taskDone.wait()
        readSource.cancel()
        watcherDone.wait()
    }
}

private func socketError(_ operation: String, errno code: Int32 = errno) -> DisplayFailure {
    DisplayFailure(.transport, "\(operation): \(String(cString: strerror(code))).", retryable: true)
}
