import XCTest
@testable import DisplayCore

private let hd = PixelSize(width: 1920, height: 1080)

@MainActor
final class DisplayCoreTests: XCTestCase {
    func testResolutionBoundsAndParsing() throws {
        for size in ["1280x720", "1920X1080", "1080x1920", "2560x1440", "3840x2160", "640x640"] {
            XCTAssertNoThrow(try PixelSize(parsing: size))
        }
        for size in ["", "1280", "640xx640", "640x", "64Ox640", "639x1920", "3841x640", "3840x3840", "1920x-1080"] {
            XCTAssertThrowsError(try PixelSize(parsing: size)) { error in
                XCTAssertEqual((error as? DisplayFailure)?.code, .invalidInput)
            }
        }
        XCTAssertEqual(try PixelSize(parsing: "1920x1080"), hd)
    }

    func testLeaseCreationRenewalExpirationAndClose() async throws {
        let backend = StubBackend()
        var now = Date(timeIntervalSince1970: 100)
        let registry = DisplayRegistry(backend: backend, now: { now })
        XCTAssertTrue(registry.isEmpty)
        XCTAssertNil(registry.nextExpiration)
        let temporary = try await registry.create(name: "  QA Screen  ", size: hd, ttl: 5)
        let permanent = try await registry.create(name: nil, size: hd, ttl: nil)
        XCTAssertEqual(temporary.name, "QA Screen")
        XCTAssertEqual(temporary.displayID, 1)
        XCTAssertTrue(temporary.online)
        XCTAssertEqual(temporary.visibleBounds?.height, 1048)
        XCTAssertNil(permanent.expiresAt)
        XCTAssertFalse(registry.isEmpty)
        XCTAssertEqual(registry.nextExpiration, now.addingTimeInterval(5))

        now.addTimeInterval(3)
        let renewed = try registry.renew(id: temporary.id, ttl: 4)
        XCTAssertEqual(renewed.expiresAt, now.addingTimeInterval(4))
        now.addTimeInterval(3.9)
        XCTAssertEqual(registry.list().map(\.id), [temporary.id, permanent.id])
        now.addTimeInterval(0.1)
        XCTAssertEqual(registry.list().map(\.id), [permanent.id])
        XCTAssertEqual(backend.connections[0].disconnectCalls, 1)
        XCTAssertNil(registry.nextExpiration)
        XCTAssertThrowsError(try registry.session(id: temporary.id)) {
            XCTAssertEqual(($0 as? DisplayFailure)?.code, .notFound)
        }
        try registry.close(id: permanent.id)
        XCTAssertTrue(registry.isEmpty)
        XCTAssertEqual(backend.connections[1].disconnectCalls, 1)
    }

    func testNameValidationCapacityAndReuse() async throws {
        let backend = StubBackend()
        let registry = DisplayRegistry(backend: backend)
        for name in [" ", "a\nb", String(repeating: "a", count: 41), String(repeating: "👩🏽‍💻", count: 39)] {
            await expect(.invalidInput) { _ = try await registry.create(name: name, size: hd, ttl: nil) }
        }
        for lifetime in [0, -5, DisplayRegistry.maximumTTL + 1] {
            await expect(.invalidInput) { _ = try await registry.create(name: nil, size: hd, ttl: lifetime) }
        }
        XCTAssertTrue(registry.isEmpty)
        let first = try await registry.create(name: nil, size: hd, ttl: nil)
        await expect(.nameInUse) { _ = try await registry.create(name: "AGENTSCREEN 1", size: hd, ttl: nil) }
        for number in 2...DisplayRegistry.maximumDisplays {
            let session = try await registry.create(name: nil, size: hd, ttl: DisplayRegistry.maximumTTL)
            XCTAssertEqual(session.name, "AgentScreen \(number)")
        }
        await expect(.capacity) { _ = try await registry.create(name: nil, size: hd, ttl: nil) }
        try registry.close(id: first.id)
        let reused = try await registry.create(name: nil, size: hd, ttl: 1)
        XCTAssertEqual(reused.name, first.name)
        XCTAssertNotEqual(reused.id, first.id)
        XCTAssertThrowsError(try registry.renew(id: reused.id, ttl: 0))
    }

    func testFailedCreationDoesNotReserveNameAndOfflineStateIsLive() async throws {
        let backend = StubBackend()
        backend.failure = DisplayFailure(.unavailable, "Native test failure")
        let registry = DisplayRegistry(backend: backend)
        await expect(.unavailable) { _ = try await registry.create(name: "Native", size: hd, ttl: nil) }
        XCTAssertTrue(registry.isEmpty)
        backend.failure = nil
        let session = try await registry.create(name: "Native", size: hd, ttl: nil)
        backend.connections[0].bounds = nil
        let offline = try registry.session(id: session.id)
        XCTAssertFalse(offline.online)
        XCTAssertNil(offline.visibleBounds)
        try registry.close(id: session.id)
    }

    func testInFlightReservationsAndCancellation() async throws {
        let backend = StubBackend()
        backend.suspended = true
        let registry = DisplayRegistry(backend: backend)
        let creation = Task { try await registry.create(name: "Pending", size: hd, ttl: nil) }
        while backend.resume == nil { await Task.yield() }
        XCTAssertFalse(registry.isEmpty)
        XCTAssertTrue(registry.list().isEmpty)
        await expect(.nameInUse) { _ = try await registry.create(name: "PENDING", size: hd, ttl: nil) }
        creation.cancel()
        backend.resume?.resume()
        do {
            _ = try await creation.value
            XCTFail("Cancelled request returned a session")
        } catch is CancellationError { }
        XCTAssertEqual(backend.connections[0].disconnectCalls, 1)
        XCTAssertTrue(registry.isEmpty)
    }

    func testWireRoundTripAndMalformedStatus() async throws {
        let registry = DisplayRegistry(backend: StubBackend())
        let session = try await registry.create(name: "屏幕", size: hd, ttl: nil)
        var request = DisplayRequest(.move)
        XCTAssertThrowsError(try request.sessionID())
        request.id = session.id
        request.pid = 100
        request.window = 2
        let decoded = try DisplayJSON.decode(DisplayRequest.self, from: DisplayJSON.encode(request))
        XCTAssertEqual(try decoded.sessionID(), session.id)
        XCTAssertEqual(decoded.version, 1)
        XCTAssertEqual(decoded.operation, .move)
        XCTAssertEqual(decoded.pid, 100)
        XCTAssertEqual(decoded.window, 2)
        let doctor = DisplayDoctor(pid: 21, virtualDisplayAvailable: true, screenRecordingGranted: true,
                                   accessibilityGranted: false)
        let packet = DisplayResponse(sessions: [session], session: session, doctor: doctor, png: Data([1, 2]), path: "/tmp/frame.png")
        let reply = try DisplayJSON.decode(DisplayResponse.self, from: DisplayJSON.encode(packet))
        XCTAssertTrue(reply.ok)
        XCTAssertEqual(reply.sessions, [session])
        XCTAssertEqual(reply.session, session)
        XCTAssertEqual(reply.doctor?.pid, 21)
        XCTAssertEqual(reply.png, Data([1, 2]))
        XCTAssertEqual(reply.path, "/tmp/frame.png")
        let failed = DisplayResponse(error: DisplayFailure(.recordingPermission, "User permission"))
        let rejection = try DisplayJSON.decode(DisplayResponse.self, from: DisplayJSON.encode(failed))
        XCTAssertFalse(rejection.ok)
        XCTAssertEqual(rejection.error?.errorDescription, "User permission")
        XCTAssertThrowsError(try DisplayJSON.decode(DisplayResponse.self, from: Data(#"{"ok":false}"#.utf8)))

        var shotRequest = DisplayRequest(.screenshot)
        shotRequest.id = session.id
        shotRequest.outputPath = "/tmp/frame.png"
        let decodedShot = try DisplayJSON.decode(DisplayRequest.self, from: DisplayJSON.encode(shotRequest))
        XCTAssertEqual(decodedShot.outputPath, "/tmp/frame.png")

        let shotReply = DisplayResponse(
            session: session, path: "/tmp/frame.png",
            sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
            width: 1920, height: 1080
        )
        let decodedReply = try DisplayJSON.decode(DisplayResponse.self, from: DisplayJSON.encode(shotReply))
        XCTAssertEqual(decodedReply.path, "/tmp/frame.png")
        XCTAssertEqual(decodedReply.sha256, shotReply.sha256)
        XCTAssertEqual(decodedReply.width, 1920)
        XCTAssertEqual(decodedReply.height, 1080)

        let legacyRequest = try DisplayJSON.decode(DisplayRequest.self, from: Data(#"{"operation":"list","version":1}"#.utf8))
        XCTAssertNil(legacyRequest.outputPath)
        let legacyReply = try DisplayJSON.decode(DisplayResponse.self, from: Data(#"{"ok":true}"#.utf8))
        XCTAssertNil(legacyReply.sha256)
        XCTAssertNil(legacyReply.width)
        XCTAssertNil(legacyReply.height)
    }

    func testSerialPoolLIFOExhaustionAndIdempotentRelease() {
        var pool = SerialPool(capacity: 3)
        XCTAssertEqual(pool.availableCount, 3)
        XCTAssertEqual(pool.inUseCount, 0)

        let s1 = pool.acquire()
        let s2 = pool.acquire()
        let s3 = pool.acquire()
        XCTAssertEqual(s1, 1)
        XCTAssertEqual(s2, 2)
        XCTAssertEqual(s3, 3)
        XCTAssertNil(pool.acquire())
        XCTAssertEqual(pool.availableCount, 0)
        XCTAssertEqual(pool.inUseCount, 3)

        // LIFO reuse: most-recently-released serial is handed back first.
        pool.release(2)
        pool.release(1)
        XCTAssertEqual(pool.availableCount, 2)
        XCTAssertEqual(pool.inUseCount, 1)
        XCTAssertEqual(pool.acquire(), 1)
        XCTAssertEqual(pool.acquire(), 2)
        XCTAssertNil(pool.acquire())

        // Duplicate and unknown releases are safe no-ops.
        pool.release(3)
        pool.release(3)
        pool.release(99)
        pool.release(0)
        XCTAssertEqual(pool.availableCount, 1)
        XCTAssertEqual(pool.inUseCount, 2)
        XCTAssertEqual(pool.acquire(), 3)
        XCTAssertNil(pool.acquire())
    }

    private func expect(_ code: DisplayFailure.Code, _ block: () async throws -> Void) async {
        do {
            try await block()
            XCTFail("Expected \(code)")
        } catch {
            XCTAssertEqual((error as? DisplayFailure)?.code, code, error.localizedDescription)
        }
    }
}

@MainActor
private final class StubBackend: DisplayBackend {
    var connections: [StubConnection] = []
    var failure: DisplayFailure?
    var suspended = false
    var resume: CheckedContinuation<Void, Never>?

    func connect(name: String, size: PixelSize) async throws -> any DisplayConnection {
        if let failure { throw failure }
        if suspended { await withCheckedContinuation { resume = $0 } }
        let connection = StubConnection(displayID: UInt32(connections.count + 1), size: size)
        connections.append(connection)
        return connection
    }
}

@MainActor
private final class StubConnection: DisplayConnection {
    let displayID: UInt32
    var bounds: DisplayRect?
    var disconnectCalls = 0

    var visibleBounds: DisplayRect? {
        bounds.map { DisplayRect(x: $0.x, y: $0.y + 32, width: $0.width, height: $0.height - 32) }
    }

    init(displayID: UInt32, size: PixelSize) {
        self.displayID = displayID
        bounds = DisplayRect(x: 100, y: 0, width: size.width, height: size.height)
    }

    func disconnect() { disconnectCalls += 1; bounds = nil }
}
