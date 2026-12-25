import DisplayCore
import Foundation

/// Production IPC client backed by persistent keep-alive `LocalClientPool` + push `subscribe` stream.
public final class LocalAgentScreenClient: AgentScreenClientProtocol, @unchecked Sendable {
    private let pool: LocalClientPool
    public let backendOverride: BackendKind?

    public init(endpoint: LocalEndpoint? = nil, backendOverride: BackendKind? = nil) throws {
        let resolved = try endpoint ?? LocalEndpoint()
        self.backendOverride = backendOverride
        self.pool = LocalClient.pool(for: resolved, backendOverride: backendOverride)
    }

    public init(pool: LocalClientPool, backendOverride: BackendKind? = nil) {
        self.pool = pool
        self.backendOverride = backendOverride
    }

    public func doctor() async throws -> DisplayDoctor {
        let res = try await call(DisplayRequest(.doctor))
        guard let doctor = res.doctor else {
            throw DisplayFailure(.transport, "Missing doctor status in AgentScreen reply.")
        }
        return doctor
    }

    public func list(startIfNeeded: Bool = true) async throws -> (sessions: [DisplaySession], revision: UInt64) {
        let res = try await call(DisplayRequest(.list), startIfNeeded: startIfNeeded)
        return (res.sessions ?? [], res.revision ?? 0)
    }

    public func create(name: String?, size: PixelSize, ttl: Int?, hiDPI: Bool = false) async throws -> DisplaySession {
        var req = DisplayRequest(.create)
        req.name = name
        req.size = size
        req.ttl = ttl
        req.persist = (ttl == nil)
        req.hiDPI = hiDPI
        let res = try await call(req)
        guard let session = res.session else {
            throw DisplayFailure(.transport, "Missing display session in AgentScreen reply.")
        }
        return session
    }

    public func close(id: UUID) async throws -> DisplaySession {
        var req = DisplayRequest(.close)
        req.id = id
        let res = try await call(req)
        guard let session = res.session else {
            throw DisplayFailure(.transport, "Missing closed session in AgentScreen reply.")
        }
        return session
    }

    public func closeAll() async throws -> [DisplaySession] {
        let res = try await call(DisplayRequest(.closeAll))
        return res.sessions ?? []
    }

    public func renew(id: UUID, ttl: Int?) async throws -> DisplaySession {
        var req = DisplayRequest(.renew)
        req.id = id
        req.ttl = ttl
        req.persist = (ttl == nil)
        let res = try await call(req)
        guard let session = res.session else {
            throw DisplayFailure(.transport, "Missing renewed session in AgentScreen reply.")
        }
        return session
    }

    public func screenshot(id: UUID, outputPath: String? = nil) async throws -> DisplayResponse {
        var req = DisplayRequest(.screenshot)
        req.id = id
        req.outputPath = outputPath
        return try await call(req)
    }

    public func move(
        id: UUID,
        pid: Int32,
        window: Int?,
        title: String?,
        fitIfNeeded: Bool = false
    ) async throws -> DisplaySession {
        var req = DisplayRequest(.move)
        req.id = id
        req.pid = pid
        req.window = window
        req.name = title
        req.fitIfNeeded = fitIfNeeded
        let res = try await call(req)
        guard let session = res.session else {
            throw DisplayFailure(.transport, "Missing session in move reply.")
        }
        return session
    }

    public func stop(force: Bool = false) async throws {
        var req = DisplayRequest(.stop)
        req.force = force
        _ = try await call(req, startIfNeeded: false)
    }

    public func subscribe() -> AsyncThrowingStream<DisplayEvent, Error> {
        let pool = self.pool
        return AsyncThrowingStream { continuation in
            let forwarder = Task.detached(priority: .userInitiated) {
                do {
                    try Task.checkCancellation()
                    let underlying = try pool.openEventStream(startIfNeeded: true)
                    try Task.checkCancellation()
                    for try await event in underlying {
                        if Task.isCancelled { break }
                        continuation.yield(event)
                        if event.kind == .stopping { break }
                    }
                    continuation.finish()
                } catch is CancellationError {
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
            }
            continuation.onTermination = { _ in
                forwarder.cancel()
            }
        }
    }

    private func call(_ request: DisplayRequest, startIfNeeded: Bool = true) async throws -> DisplayResponse {
        try await Task.detached(priority: .userInitiated) { [pool] in
            let response = try pool.call(request, startIfNeeded: startIfNeeded)
            if let error = response.error { throw error }
            return response
        }.value
    }
}

/// In-process `AgentScreenClientProtocol` backed directly by `DisplayService` + `MockDisplayEngine`.
/// Zero sockets, zero hardware displays — ideal for unit tests, ViewModel tests, and offscreen UI snapshots.
public final class InMemoryAgentScreenClient: AgentScreenClientProtocol, @unchecked Sendable {
    public let service: DisplayService
    public let mockEngine: MockDisplayEngine?

    @MainActor
    public init(service: DisplayService, mockEngine: MockDisplayEngine? = nil) {
        self.service = service
        self.mockEngine = mockEngine
    }

    @MainActor
    public static func mock(
        config: MockFaultConfig = MockFaultConfig(),
        clock: any DisplayClock = SystemDisplayClock()
    ) -> InMemoryAgentScreenClient {
        let components = BackendFactory.makeComponents(kind: .mock, clock: clock, mockConfig: config)
        let service = DisplayService(components: components)
        return InMemoryAgentScreenClient(service: service, mockEngine: components.mockEngine)
    }

    public func doctor() async throws -> DisplayDoctor {
        let res = try await dispatch(DisplayRequest(.doctor))
        guard let doctor = res.doctor else { throw DisplayFailure(.unavailable, "No doctor status.") }
        return doctor
    }

    public func list(startIfNeeded: Bool = true) async throws -> (sessions: [DisplaySession], revision: UInt64) {
        _ = startIfNeeded
        let res = try await dispatch(DisplayRequest(.list))
        return (res.sessions ?? [], res.revision ?? 0)
    }

    public func create(name: String?, size: PixelSize, ttl: Int?, hiDPI: Bool = false) async throws -> DisplaySession {
        var req = DisplayRequest(.create)
        req.name = name
        req.size = size
        req.ttl = ttl
        req.persist = (ttl == nil)
        req.hiDPI = hiDPI
        let res = try await dispatch(req)
        guard let session = res.session else { throw DisplayFailure(.unavailable, "No session returned.") }
        return session
    }

    public func close(id: UUID) async throws -> DisplaySession {
        var req = DisplayRequest(.close)
        req.id = id
        let res = try await dispatch(req)
        guard let session = res.session else { throw DisplayFailure(.unavailable, "No session returned.") }
        return session
    }

    public func closeAll() async throws -> [DisplaySession] {
        let res = try await dispatch(DisplayRequest(.closeAll))
        return res.sessions ?? []
    }

    public func renew(id: UUID, ttl: Int?) async throws -> DisplaySession {
        var req = DisplayRequest(.renew)
        req.id = id
        req.ttl = ttl
        req.persist = (ttl == nil)
        let res = try await dispatch(req)
        guard let session = res.session else { throw DisplayFailure(.unavailable, "No session returned.") }
        return session
    }

    public func screenshot(id: UUID, outputPath: String? = nil) async throws -> DisplayResponse {
        var req = DisplayRequest(.screenshot)
        req.id = id
        req.outputPath = outputPath
        return try await dispatch(req)
    }

    public func move(
        id: UUID,
        pid: Int32,
        window: Int?,
        title: String?,
        fitIfNeeded: Bool = false
    ) async throws -> DisplaySession {
        var req = DisplayRequest(.move)
        req.id = id
        req.pid = pid
        req.window = window
        req.name = title
        req.fitIfNeeded = fitIfNeeded
        let res = try await dispatch(req)
        guard let session = res.session else { throw DisplayFailure(.unavailable, "No session returned.") }
        return session
    }

    public func stop(force: Bool = false) async throws {
        var req = DisplayRequest(.stop)
        req.force = force
        _ = try await dispatch(req)
    }

    public func subscribe() -> AsyncThrowingStream<DisplayEvent, Error> {
        AsyncThrowingStream { continuation in
            let task = Task { @MainActor [service] in
                let stream = service.subscribe()
                for await event in stream {
                    continuation.yield(event)
                    if event.kind == .stopping { break }
                }
                continuation.finish()
            }
            continuation.onTermination = { _ in
                task.cancel()
            }
        }
    }

    private func dispatch(_ request: DisplayRequest) async throws -> DisplayResponse {
        let response = await service.respond(to: request)
        if let err = response.error { throw err }
        return response
    }
}
