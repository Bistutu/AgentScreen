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

    func testPixelSizeFormattingAspectAndFittedWindowSize() {
        XCTAssertEqual(PixelSize(width: 1920, height: 1080).label, "1920 × 1080")
        XCTAssertEqual(PixelSize(width: 3840, height: 2160).label, "3840 × 2160")
        XCTAssertEqual(PixelSize(width: 1080, height: 1920).label, "1080 × 1920")
        XCTAssertFalse(PixelSize(width: 1920, height: 1080).label.contains(","))

        XCTAssertEqual(PixelSize(width: 1920, height: 1080).aspectRatio, 16.0 / 9.0, accuracy: 0.0001)
        XCTAssertEqual(PixelSize(width: 1080, height: 1920).aspectRatio, 9.0 / 16.0, accuracy: 0.0001)
        XCTAssertEqual(PixelSize(width: 1080, height: 1080).aspectRatio, 1.0, accuracy: 0.0001)
        XCTAssertEqual(PixelSize(width: 1920, height: 0).aspectRatio, 16.0 / 9.0, accuracy: 0.0001)

        XCTAssertFalse(PixelSize(width: 1920, height: 1080).isPortrait)
        XCTAssertFalse(PixelSize(width: 1080, height: 1080).isPortrait)
        XCTAssertTrue(PixelSize(width: 1080, height: 1920).isPortrait)

        let landscape = PixelSize(width: 1920, height: 1080).fittedWindowSize()
        XCTAssertEqual(landscape.width, 780)
        XCTAssertEqual(landscape.height, 479)

        let portrait = PixelSize(width: 1080, height: 1920).fittedWindowSize()
        XCTAssertEqual(portrait.width, 360)
        XCTAssertEqual(portrait.height, 640)

        let square = PixelSize(width: 1080, height: 1080).fittedWindowSize()
        XCTAssertEqual(square.width, 600)
        XCTAssertEqual(square.height, 640)

        let ultrawide = PixelSize(width: 3840, height: 640).fittedWindowSize()
        XCTAssertEqual(ultrawide.width, 780)
        XCTAssertEqual(ultrawide.height, 280)

        let custom = PixelSize(width: 1080, height: 1920).fittedWindowSize(
            maxWidth: 780, maxHeight: 640, minWidth: 300, minHeight: 240, chromeHeight: 40
        )
        XCTAssertEqual(custom.width, 338)
        XCTAssertEqual(custom.height, 640)

        let degenerate = PixelSize(width: 0, height: 0).fittedWindowSize()
        XCTAssertEqual(degenerate.width, 780)
        XCTAssertEqual(degenerate.height, 479)
    }

    func testCaptureDimensionsScalingEvennessAndNativePassthrough() {
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 1920, sourceHeight: 1080, maxEdge: 1600),
            PixelSize(width: 1600, height: 900)
        )
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 1920, sourceHeight: 1080, maxEdge: 360),
            PixelSize(width: 360, height: 202)
        )
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 1080, sourceHeight: 1920, maxEdge: 360),
            PixelSize(width: 202, height: 360)
        )
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 2560, sourceHeight: 1440, maxEdge: 960),
            PixelSize(width: 960, height: 540)
        )
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 3840, sourceHeight: 2160, maxEdge: 1600),
            PixelSize(width: 1600, height: 900)
        )

        // Native passthrough when maxEdge is nil or source fits within maxEdge.
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 3840, sourceHeight: 2160, maxEdge: nil),
            PixelSize(width: 3840, height: 2160)
        )
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 1280, sourceHeight: 720, maxEdge: 1600),
            PixelSize(width: 1280, height: 720)
        )
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 1600, sourceHeight: 900, maxEdge: 1600),
            PixelSize(width: 1600, height: 900)
        )

        // Invalid dimensions and tiny caps produce safe, even dimensions >= 2.
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 0, sourceHeight: 1080, maxEdge: 1600),
            PixelSize(width: 2, height: 2)
        )
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 1920, sourceHeight: -10, maxEdge: 1600),
            PixelSize(width: 2, height: 2)
        )
        XCTAssertEqual(
            DisplayUXMath.captureDimensions(sourceWidth: 1920, sourceHeight: 1080, maxEdge: 0),
            PixelSize(width: 2, height: 2)
        )

        let oddScaled = DisplayUXMath.captureDimensions(sourceWidth: 1441, sourceHeight: 901, maxEdge: 511)
        XCTAssertEqual(oddScaled.width % 2, 0)
        XCTAssertEqual(oddScaled.height % 2, 0)
        XCTAssertGreaterThanOrEqual(oddScaled.width, 2)
        XCTAssertGreaterThanOrEqual(oddScaled.height, 2)
    }

    func testExtendedTTLAdditiveBehaviorAndClamping() {
        let now = Date(timeIntervalSince1970: 1_000_000)
        XCTAssertEqual(DisplayUXMath.extendedTTL(currentExpiresAt: nil, now: now, adding: 1800), 1800)
        XCTAssertEqual(
            DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(600), now: now, adding: 1800),
            2400
        )
        XCTAssertEqual(
            DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(600.1), now: now, adding: 1800),
            2401
        )
        XCTAssertEqual(
            DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(-120), now: now, adding: 1800),
            1800
        )
        XCTAssertEqual(
            DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(3600), now: now, adding: 1800),
            5400
        )
        XCTAssertEqual(
            DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(86_000), now: now, adding: 1800),
            DisplayRegistry.maximumTTL
        )
        XCTAssertEqual(
            DisplayUXMath.extendedTTL(currentExpiresAt: Date.distantFuture, now: now, adding: 1800),
            DisplayRegistry.maximumTTL
        )
        XCTAssertEqual(
            DisplayUXMath.extendedTTL(currentExpiresAt: nil, now: now, adding: Int.max),
            DisplayRegistry.maximumTTL
        )
        XCTAssertEqual(DisplayUXMath.extendedTTL(currentExpiresAt: nil, now: now, adding: 0), 1)
        XCTAssertEqual(DisplayUXMath.extendedTTL(currentExpiresAt: nil, now: now, adding: -60), 1)
    }

    func testRemainingLeaseLabelFormattingWarningAndExpiration() {
        let now = Date(timeIntervalSince1970: 1_000_000)

        let expiredNow = DisplayUXMath.remainingLeaseLabel(expiresAt: now, now: now)
        XCTAssertEqual(expiredNow.text, "")
        XCTAssertTrue(expiredNow.isExpiring)
        XCTAssertTrue(expiredNow.isWarning)

        let expiredPast = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(-15), now: now)
        XCTAssertEqual(expiredPast.text, "")
        XCTAssertTrue(expiredPast.isExpiring)
        XCTAssertTrue(expiredPast.isWarning)

        let subSecond = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(0.2), now: now)
        XCTAssertEqual(subSecond.text, "0:01")
        XCTAssertFalse(subSecond.isExpiring)
        XCTAssertTrue(subSecond.isWarning)

        let seconds = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(45), now: now)
        XCTAssertEqual(seconds.text, "0:45")
        XCTAssertFalse(seconds.isExpiring)
        XCTAssertTrue(seconds.isWarning)

        let underWarning = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(299), now: now)
        XCTAssertEqual(underWarning.text, "4:59")
        XCTAssertFalse(underWarning.isExpiring)
        XCTAssertTrue(underWarning.isWarning)

        let atFiveMinutes = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(300), now: now)
        XCTAssertEqual(atFiveMinutes.text, "5:00")
        XCTAssertFalse(atFiveMinutes.isExpiring)
        XCTAssertFalse(atFiveMinutes.isWarning)

        let minutes = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(872), now: now)
        XCTAssertEqual(minutes.text, "14:32")
        XCTAssertFalse(minutes.isExpiring)
        XCTAssertFalse(minutes.isWarning)

        let almostHour = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(3599), now: now)
        XCTAssertEqual(almostHour.text, "59:59")
        XCTAssertFalse(almostHour.isExpiring)
        XCTAssertFalse(almostHour.isWarning)

        let oneHour = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(3600), now: now)
        XCTAssertEqual(oneHour.text, "1:00:00")
        XCTAssertFalse(oneHour.isExpiring)
        XCTAssertFalse(oneHour.isWarning)

        let overHour = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(3665), now: now)
        XCTAssertEqual(overHour.text, "1:01:05")
        XCTAssertFalse(overHour.isExpiring)
        XCTAssertFalse(overHour.isWarning)
    }

    func testSanitizedFilename() {
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("Browser QA"), "Browser QA")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("QA/Stage:1\\Test"), "QA-Stage-1-Test")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("Line1\nLine2"), "Line1-Line2")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("Line1\r\nLine2"), "Line1-Line2")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("Bell\u{0007}Name"), "Bell-Name")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("  My   Virtual   Screen  "), "My Virtual Screen")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename(".hidden"), "hidden")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("..foo.bar.."), "foo.bar")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename(" . foo   bar . "), "foo bar")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("屏幕 1"), "屏幕 1")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename(""), "AgentScreen")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("   "), "AgentScreen")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename("..."), "AgentScreen")
        XCTAssertEqual(DisplayUXMath.sanitizedFilename(" . . ", fallback: "Capture"), "Capture")
    }

    func testShouldLaunchGUI() {
        XCTAssertTrue(DisplayUXMath.shouldLaunchGUI(arguments: []))
        XCTAssertTrue(DisplayUXMath.shouldLaunchGUI(arguments: ["-psn_0_12345"]))
        XCTAssertTrue(DisplayUXMath.shouldLaunchGUI(arguments: ["-AppleLanguages", "(zh-Hans)"]))
        XCTAssertTrue(DisplayUXMath.shouldLaunchGUI(arguments: ["-NSDocumentRevisionsDebugMode", "YES"]))
        XCTAssertTrue(DisplayUXMath.shouldLaunchGUI(arguments: [
            "-psn_0_99", "-AppleLocale", "en_US", "-NSForceRightToLeftWritingDirection", "NO",
        ]))

        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["list"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["create", "--size", "1920x1080"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["serve"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["--help"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["--version"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["__verify_ui", "/tmp/out"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["-AppleLanguages"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["-NSDocumentRevisionsDebugMode"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["-psn_0_1", "list"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["-AppleLanguages", "(en)", "serve"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["-appleLanguages", "(en)"]))
        XCTAssertFalse(DisplayUXMath.shouldLaunchGUI(arguments: ["-psn"]))
    }

    func testGridColumnCount() {
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 0, containerWidth: 1400, containerHeight: 900), 1)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 1, containerWidth: 1400, containerHeight: 900), 1)

        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 2, containerWidth: 599, containerHeight: 600), 1)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 2, containerWidth: 600, containerHeight: 600), 2)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 2, containerWidth: 1200, containerHeight: 600), 2)

        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 3, containerWidth: 599, containerHeight: 600), 1)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 4, containerWidth: 600, containerHeight: 600), 2)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 4, containerWidth: 1200, containerHeight: 800), 2)

        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 5, containerWidth: 599, containerHeight: 600), 1)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 5, containerWidth: 600, containerHeight: 600), 2)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 5, containerWidth: 899, containerHeight: 600), 2)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 5, containerWidth: 900, containerHeight: 600), 3)
        XCTAssertEqual(DisplayUXMath.gridColumnCount(displayCount: 6, containerWidth: 1400, containerHeight: 800), 3)
    }

    func testRelativePlacement() {
        let primary = DisplayRect(x: 0, y: 0, width: 1920, height: 1080)

        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 1920, y: 0, width: 1920, height: 1080), relativeTo: primary),
            .right
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 1918, y: 0, width: 1920, height: 1080), relativeTo: primary),
            .right
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: -1920, y: 0, width: 1920, height: 1080), relativeTo: primary),
            .left
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: -1918, y: 0, width: 1920, height: 1080), relativeTo: primary),
            .left
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 0, y: -1080, width: 1920, height: 1080), relativeTo: primary),
            .above
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 0, y: -1078, width: 1920, height: 1080), relativeTo: primary),
            .above
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 0, y: 1080, width: 1920, height: 1080), relativeTo: primary),
            .below
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 0, y: 1078, width: 1920, height: 1080), relativeTo: primary),
            .below
        )

        // Overlapping / mirrored fallback via centers.
        XCTAssertEqual(DisplayUXMath.relativePlacement(of: primary, relativeTo: primary), .secondary)
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 200, y: 20, width: 1920, height: 1080), relativeTo: primary),
            .right
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: -200, y: 20, width: 1920, height: 1080), relativeTo: primary),
            .left
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 20, y: 200, width: 1920, height: 1080), relativeTo: primary),
            .below
        )
        XCTAssertEqual(
            DisplayUXMath.relativePlacement(of: DisplayRect(x: 20, y: -200, width: 1920, height: 1080), relativeTo: primary),
            .above
        )
    }

    func testNextSelectedSessionID() {
        let offline = DisplaySession(
            id: UUID(), name: "Offline", displayID: 1, size: hd,
            bounds: nil, visibleBounds: nil, expiresAt: nil
        )
        let firstOnline = DisplaySession(
            id: UUID(), name: "First Online", displayID: 2, size: hd,
            bounds: DisplayRect(x: 0, y: 0, width: 1920, height: 1080),
            visibleBounds: DisplayRect(x: 0, y: 25, width: 1920, height: 1055),
            expiresAt: nil
        )
        let secondOnline = DisplaySession(
            id: UUID(), name: "Second Online", displayID: 3, size: hd,
            bounds: DisplayRect(x: 1920, y: 0, width: 1920, height: 1080),
            visibleBounds: DisplayRect(x: 1920, y: 25, width: 1920, height: 1055),
            expiresAt: nil
        )
        let sessions = [offline, firstOnline, secondOnline]

        XCTAssertNil(DisplayUXMath.nextSelectedSessionID(current: firstOnline.id, sessions: [], preferred: secondOnline.id))
        XCTAssertEqual(
            DisplayUXMath.nextSelectedSessionID(current: firstOnline.id, sessions: sessions, preferred: secondOnline.id),
            secondOnline.id
        )
        XCTAssertEqual(
            DisplayUXMath.nextSelectedSessionID(current: firstOnline.id, sessions: sessions, preferred: offline.id),
            offline.id
        )
        XCTAssertEqual(
            DisplayUXMath.nextSelectedSessionID(current: secondOnline.id, sessions: sessions, preferred: UUID()),
            secondOnline.id
        )
        XCTAssertEqual(
            DisplayUXMath.nextSelectedSessionID(current: UUID(), sessions: sessions, preferred: nil),
            firstOnline.id
        )
        XCTAssertEqual(
            DisplayUXMath.nextSelectedSessionID(current: nil, sessions: [offline]),
            offline.id
        )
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
