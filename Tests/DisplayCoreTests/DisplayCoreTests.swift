import Darwin
import Foundation
import Testing
@testable import DisplayCore

private let hd = PixelSize(width: 1920, height: 1080)

@Suite("DisplayCore — Baseline Contracts, High-Perf Codec, Registry & Transport")
@MainActor
struct DisplayCoreTests {
    // MARK: - Preserved Upstream AgentScreen DisplayCore Contracts (1–16)

    @Test("1. Resolution bounds and parsing (including presets & Unicode ×)")
    func resolutionBoundsAndParsing() throws {
        for size in ["1280x720", "1920X1080", "1080x1920", "2560x1440", "3840x2160", "640x640", "1920×1080"] {
            _ = try PixelSize(parsing: size)
        }
        for size in ["", "1280", "640xx640", "640x", "64Ox640", "639x1920", "3841x640", "3840x3840", "1920x-1080"] {
            do {
                _ = try PixelSize(parsing: size)
                Issue.record("Expected invalidInput for \(size)")
            } catch let error as DisplayFailure {
                #expect(error.code == .invalidInput)
            }
        }
        #expect(try PixelSize(parsing: "1920x1080") == hd)
        #expect(try PixelSize(parsing: "1920×1080") == hd)
    }

    @Test("2. Lease creation, renewal, expiration, and close")
    func leaseCreationRenewalExpirationAndClose() async throws {
        let backend = StubBackend()
        let clock = ManualDisplayClock(now: Date(timeIntervalSince1970: 100))
        let registry = DisplayRegistry(backend: backend, clock: clock)
        #expect(registry.isEmpty)
        #expect(registry.nextExpiration == nil)

        let temporary = try await registry.create(name: "  QA Screen  ", size: hd, ttl: 5)
        let permanent = try await registry.create(name: nil, size: hd, ttl: nil)
        #expect(temporary.name == "QA Screen")
        #expect(temporary.displayID == 1)
        #expect(temporary.online)
        #expect(temporary.visibleBounds?.height == 1048)
        #expect(permanent.expiresAt == nil)
        #expect(!registry.isEmpty)
        #expect(registry.nextExpiration == clock.now.addingTimeInterval(5))

        clock.advance(by: 3)
        let renewed = try registry.renew(id: temporary.id, ttl: 4)
        #expect(renewed.expiresAt == clock.now.addingTimeInterval(4))

        clock.advance(by: 3.9)
        #expect(registry.list().map(\.id) == [temporary.id, permanent.id])

        clock.advance(by: 0.1)
        #expect(registry.list().map(\.id) == [permanent.id])
        #expect(backend.connections[0].disconnectCalls == 1)
        #expect(registry.nextExpiration == nil)
        expectFailure(.notFound) { _ = try registry.session(id: temporary.id) }

        try registry.close(id: permanent.id)
        #expect(registry.isEmpty)
        #expect(backend.connections[1].disconnectCalls == 1)
    }

    @Test("3. Name validation, capacity, AgentScreen default naming, and reuse")
    func nameValidationCapacityAndReuse() async throws {
        let backend = StubBackend()
        let registry = DisplayRegistry(backend: backend)
        for name in [" ", "a\nb", String(repeating: "a", count: 41), String(repeating: "👩🏽‍💻", count: 39)] {
            await expectAsyncFailure(.invalidInput) { _ = try await registry.create(name: name, size: hd, ttl: nil) }
        }
        for lifetime in [0, -5, DisplayRegistry.maximumTTL + 1] {
            await expectAsyncFailure(.invalidInput) { _ = try await registry.create(name: nil, size: hd, ttl: lifetime) }
        }
        #expect(registry.isEmpty)

        let first = try await registry.create(name: nil, size: hd, ttl: nil)
        #expect(first.name == "AgentScreen 1")
        await expectAsyncFailure(.nameInUse) { _ = try await registry.create(name: "AGENTSCREEN 1", size: hd, ttl: nil) }

        for number in 2...DisplayRegistry.maximumDisplays {
            let session = try await registry.create(name: nil, size: hd, ttl: DisplayRegistry.maximumTTL)
            #expect(session.name == "AgentScreen \(number)")
        }
        await expectAsyncFailure(.capacity) { _ = try await registry.create(name: nil, size: hd, ttl: nil) }

        try registry.close(id: first.id)
        let reused = try await registry.create(name: nil, size: hd, ttl: 1)
        #expect(reused.name == first.name)
        #expect(reused.id != first.id)
        expectFailure(.invalidInput) { _ = try registry.renew(id: reused.id, ttl: 0) }
    }

    @Test("4. Failed creation does not reserve name and offline state is live")
    func failedCreationDoesNotReserveNameAndOfflineStateIsLive() async throws {
        let backend = StubBackend()
        backend.failure = DisplayFailure(.unavailable, "Native test failure")
        let registry = DisplayRegistry(backend: backend)
        await expectAsyncFailure(.unavailable) { _ = try await registry.create(name: "Native", size: hd, ttl: nil) }
        #expect(registry.isEmpty)

        backend.failure = nil
        let session = try await registry.create(name: "Native", size: hd, ttl: nil)
        backend.connections[0].bounds = nil
        let offline = try registry.session(id: session.id)
        #expect(!offline.online)
        #expect(offline.visibleBounds == nil)
        try registry.close(id: session.id)
    }

    @Test("5. In-flight reservations and cancellation")
    func inFlightReservationsAndCancellation() async throws {
        let backend = StubBackend()
        backend.suspended = true
        let registry = DisplayRegistry(backend: backend)
        let creation = Task { try await registry.create(name: "Pending", size: hd, ttl: nil) }
        while backend.resume == nil { await Task.yield() }
        #expect(!registry.isEmpty)
        #expect(registry.list().isEmpty)
        await expectAsyncFailure(.nameInUse) { _ = try await registry.create(name: "PENDING", size: hd, ttl: nil) }
        creation.cancel()
        backend.resume?.resume()
        do {
            _ = try await creation.value
            Issue.record("Cancelled request returned a session")
        } catch is CancellationError {}
        #expect(backend.connections[0].disconnectCalls == 1)
        #expect(registry.isEmpty)
    }

    @Test("6. Wire JSON round-trip, screenshot metadata, legacy compat, and malformed status")
    func wireRoundTripAndMalformedStatus() async throws {
        let registry = DisplayRegistry(backend: StubBackend())
        let session = try await registry.create(name: "屏幕", size: hd, ttl: nil)
        var request = DisplayRequest(.move)
        expectFailure(.invalidInput) { _ = try request.sessionID() }
        request.id = session.id
        request.pid = 100
        request.window = 2

        let decoded = try DisplayJSON.decode(DisplayRequest.self, from: DisplayJSON.encode(request))
        #expect(try decoded.sessionID() == session.id)
        #expect(decoded.version == 1)
        #expect(decoded.operation == .move)
        #expect(decoded.pid == 100)
        #expect(decoded.window == 2)

        let doctor = DisplayDoctor(
            pid: 21,
            virtualDisplayAvailable: true,
            screenRecordingGranted: true,
            accessibilityGranted: false
        )
        let packet = DisplayResponse(
            sessions: [session],
            session: session,
            doctor: doctor,
            png: Data([1, 2]),
            path: "/tmp/frame.png"
        )
        let reply = try DisplayJSON.decode(DisplayResponse.self, from: DisplayJSON.encode(packet))
        #expect(reply.ok)
        #expect(reply.sessions == [session])
        #expect(reply.session == session)
        #expect(reply.doctor?.pid == 21)
        #expect(reply.png == Data([1, 2]))
        #expect(reply.path == "/tmp/frame.png")

        let failed = DisplayResponse(error: DisplayFailure(.recordingPermission, "User permission"))
        let rejection = try DisplayJSON.decode(DisplayResponse.self, from: DisplayJSON.encode(failed))
        #expect(!rejection.ok)
        #expect(rejection.error?.errorDescription == "User permission")
        #expect(throws: Error.self) {
            try DisplayJSON.decode(DisplayResponse.self, from: Data(#"{"ok":false}"#.utf8))
        }

        var shotRequest = DisplayRequest(.screenshot)
        shotRequest.id = session.id
        shotRequest.outputPath = "/tmp/frame.png"
        let decodedShot = try DisplayJSON.decode(DisplayRequest.self, from: DisplayJSON.encode(shotRequest))
        #expect(decodedShot.outputPath == "/tmp/frame.png")

        let shotReply = DisplayResponse(
            session: session,
            path: "/tmp/frame.png",
            sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
            width: 1920,
            height: 1080
        )
        let decodedReply = try DisplayJSON.decode(DisplayResponse.self, from: DisplayJSON.encode(shotReply))
        #expect(decodedReply.path == "/tmp/frame.png")
        #expect(decodedReply.sha256 == shotReply.sha256)
        #expect(decodedReply.width == 1920)
        #expect(decodedReply.height == 1080)

        let legacyRequest = try DisplayJSON.decode(DisplayRequest.self, from: Data(#"{"operation":"list","version":1}"#.utf8))
        #expect(legacyRequest.outputPath == nil)
        let legacyReply = try DisplayJSON.decode(DisplayResponse.self, from: Data(#"{"ok":true}"#.utf8))
        #expect(legacyReply.sha256 == nil)
        #expect(legacyReply.width == nil)
        #expect(legacyReply.height == nil)
    }

    @Test("7. SerialPool LIFO exhaustion and idempotent release")
    func serialPoolLIFOExhaustionAndIdempotentRelease() {
        var pool = SerialPool(capacity: 3)
        #expect(pool.availableCount == 3)
        #expect(pool.inUseCount == 0)

        let s1 = pool.acquire()
        let s2 = pool.acquire()
        let s3 = pool.acquire()
        #expect(s1 == 1)
        #expect(s2 == 2)
        #expect(s3 == 3)
        #expect(pool.acquire() == nil)
        #expect(pool.availableCount == 0)
        #expect(pool.inUseCount == 3)

        pool.release(2)
        pool.release(1)
        #expect(pool.availableCount == 2)
        #expect(pool.inUseCount == 1)
        #expect(pool.acquire() == 1)
        #expect(pool.acquire() == 2)
        #expect(pool.acquire() == nil)

        pool.release(3)
        pool.release(3)
        pool.release(99)
        pool.release(0)
        #expect(pool.availableCount == 1)
        #expect(pool.inUseCount == 2)
        #expect(pool.acquire() == 3)
        #expect(pool.acquire() == nil)
    }

    @Test("8. PixelSize formatting, aspect ratio, portrait flag, and fitted window size")
    func pixelSizeFormattingAspectAndFittedWindowSize() {
        #expect(PixelSize(width: 1920, height: 1080).label == "1920 × 1080")
        #expect(PixelSize(width: 3840, height: 2160).label == "3840 × 2160")
        #expect(PixelSize(width: 1080, height: 1920).label == "1080 × 1920")
        #expect(!PixelSize(width: 1920, height: 1080).label.contains(","))

        #expect(abs(PixelSize(width: 1920, height: 1080).aspectRatio - 16.0 / 9.0) < 0.0001)
        #expect(abs(PixelSize(width: 1080, height: 1920).aspectRatio - 9.0 / 16.0) < 0.0001)
        #expect(abs(PixelSize(width: 1080, height: 1080).aspectRatio - 1.0) < 0.0001)
        #expect(abs(PixelSize(width: 1920, height: 0).aspectRatio - 16.0 / 9.0) < 0.0001)

        #expect(!PixelSize(width: 1920, height: 1080).isPortrait)
        #expect(!PixelSize(width: 1080, height: 1080).isPortrait)
        #expect(PixelSize(width: 1080, height: 1920).isPortrait)

        let landscape = PixelSize(width: 1920, height: 1080).fittedWindowSize()
        #expect(landscape.width == 780)
        #expect(landscape.height == 479)

        let portrait = PixelSize(width: 1080, height: 1920).fittedWindowSize()
        #expect(portrait.width == 360)
        #expect(portrait.height == 640)

        let square = PixelSize(width: 1080, height: 1080).fittedWindowSize()
        #expect(square.width == 600)
        #expect(square.height == 640)

        let ultrawide = PixelSize(width: 3840, height: 640).fittedWindowSize()
        #expect(ultrawide.width == 780)
        #expect(ultrawide.height == 280)

        let custom = PixelSize(width: 1080, height: 1920).fittedWindowSize(
            maxWidth: 780, maxHeight: 640, minWidth: 300, minHeight: 240, chromeHeight: 40
        )
        #expect(custom.width == 338)
        #expect(custom.height == 640)

        let degenerate = PixelSize(width: 0, height: 0).fittedWindowSize()
        #expect(degenerate.width == 780)
        #expect(degenerate.height == 479)
    }

    @Test("9. Capture dimensions scaling, evenness, and native passthrough")
    func captureDimensionsScalingEvennessAndNativePassthrough() {
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 1920, sourceHeight: 1080, maxEdge: 1600)
                == PixelSize(width: 1600, height: 900)
        )
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 1920, sourceHeight: 1080, maxEdge: 360)
                == PixelSize(width: 360, height: 202)
        )
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 1080, sourceHeight: 1920, maxEdge: 360)
                == PixelSize(width: 202, height: 360)
        )
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 2560, sourceHeight: 1440, maxEdge: 960)
                == PixelSize(width: 960, height: 540)
        )
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 3840, sourceHeight: 2160, maxEdge: 1600)
                == PixelSize(width: 1600, height: 900)
        )

        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 3840, sourceHeight: 2160, maxEdge: nil)
                == PixelSize(width: 3840, height: 2160)
        )
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 1280, sourceHeight: 720, maxEdge: 1600)
                == PixelSize(width: 1280, height: 720)
        )
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 1600, sourceHeight: 900, maxEdge: 1600)
                == PixelSize(width: 1600, height: 900)
        )

        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 0, sourceHeight: 1080, maxEdge: 1600)
                == PixelSize(width: 2, height: 2)
        )
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 1920, sourceHeight: -10, maxEdge: 1600)
                == PixelSize(width: 2, height: 2)
        )
        #expect(
            DisplayUXMath.captureDimensions(sourceWidth: 1920, sourceHeight: 1080, maxEdge: 0)
                == PixelSize(width: 2, height: 2)
        )

        let oddScaled = DisplayUXMath.captureDimensions(sourceWidth: 1441, sourceHeight: 901, maxEdge: 511)
        #expect(oddScaled.width % 2 == 0)
        #expect(oddScaled.height % 2 == 0)
        #expect(oddScaled.width >= 2)
        #expect(oddScaled.height >= 2)
    }

    @Test("10. Extended TTL additive behavior and clamping")
    func extendedTTLAdditiveBehaviorAndClamping() {
        let now = Date(timeIntervalSince1970: 1_000_000)
        #expect(DisplayUXMath.extendedTTL(currentExpiresAt: nil, now: now, adding: 1800) == 1800)
        #expect(DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(600), now: now, adding: 1800) == 2400)
        #expect(DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(600.1), now: now, adding: 1800) == 2401)
        #expect(DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(-120), now: now, adding: 1800) == 1800)
        #expect(DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(3600), now: now, adding: 1800) == 5400)
        #expect(
            DisplayUXMath.extendedTTL(currentExpiresAt: now.addingTimeInterval(86_000), now: now, adding: 1800)
                == DisplayRegistry.maximumTTL
        )
        #expect(
            DisplayUXMath.extendedTTL(currentExpiresAt: Date.distantFuture, now: now, adding: 1800)
                == DisplayRegistry.maximumTTL
        )
        #expect(
            DisplayUXMath.extendedTTL(currentExpiresAt: nil, now: now, adding: Int.max)
                == DisplayRegistry.maximumTTL
        )
        #expect(DisplayUXMath.extendedTTL(currentExpiresAt: nil, now: now, adding: 0) == 1)
        #expect(DisplayUXMath.extendedTTL(currentExpiresAt: nil, now: now, adding: -60) == 1)
    }

    @Test("11. Remaining lease label formatting, warning threshold, and expiration")
    func remainingLeaseLabelFormattingWarningAndExpiration() {
        let now = Date(timeIntervalSince1970: 1_000_000)

        let expiredNow = DisplayUXMath.remainingLeaseLabel(expiresAt: now, now: now)
        #expect(expiredNow.text == "")
        #expect(expiredNow.isExpiring)
        #expect(expiredNow.isWarning)

        let expiredPast = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(-15), now: now)
        #expect(expiredPast.text == "")
        #expect(expiredPast.isExpiring)
        #expect(expiredPast.isWarning)

        let subSecond = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(0.2), now: now)
        #expect(subSecond.text == "0:01")
        #expect(!subSecond.isExpiring)
        #expect(subSecond.isWarning)

        let seconds = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(45), now: now)
        #expect(seconds.text == "0:45")
        #expect(!seconds.isExpiring)
        #expect(seconds.isWarning)

        let underWarning = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(299), now: now)
        #expect(underWarning.text == "4:59")
        #expect(!underWarning.isExpiring)
        #expect(underWarning.isWarning)

        let atFiveMinutes = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(300), now: now)
        #expect(atFiveMinutes.text == "5:00")
        #expect(!atFiveMinutes.isExpiring)
        #expect(!atFiveMinutes.isWarning)

        let minutes = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(872), now: now)
        #expect(minutes.text == "14:32")
        #expect(!minutes.isExpiring)
        #expect(!minutes.isWarning)

        let almostHour = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(3599), now: now)
        #expect(almostHour.text == "59:59")
        #expect(!almostHour.isExpiring)
        #expect(!almostHour.isWarning)

        let oneHour = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(3600), now: now)
        #expect(oneHour.text == "1:00:00")
        #expect(!oneHour.isExpiring)
        #expect(!oneHour.isWarning)

        let overHour = DisplayUXMath.remainingLeaseLabel(expiresAt: now.addingTimeInterval(3665), now: now)
        #expect(overHour.text == "1:01:05")
        #expect(!overHour.isExpiring)
        #expect(!overHour.isWarning)
    }

    @Test("12. Sanitized filename defaults to AgentScreen")
    func sanitizedFilename() {
        #expect(DisplayUXMath.sanitizedFilename("Browser QA") == "Browser QA")
        #expect(DisplayUXMath.sanitizedFilename("QA/Stage:1\\Test") == "QA-Stage-1-Test")
        #expect(DisplayUXMath.sanitizedFilename("Line1\nLine2") == "Line1-Line2")
        #expect(DisplayUXMath.sanitizedFilename("Line1\r\nLine2") == "Line1-Line2")
        #expect(DisplayUXMath.sanitizedFilename("Bell\u{0007}Name") == "Bell-Name")
        #expect(DisplayUXMath.sanitizedFilename("  My   Virtual   Screen  ") == "My Virtual Screen")
        #expect(DisplayUXMath.sanitizedFilename(".hidden") == "hidden")
        #expect(DisplayUXMath.sanitizedFilename("..foo.bar..") == "foo.bar")
        #expect(DisplayUXMath.sanitizedFilename(" . foo   bar . ") == "foo bar")
        #expect(DisplayUXMath.sanitizedFilename("屏幕 1") == "屏幕 1")
        #expect(DisplayUXMath.sanitizedFilename("") == "AgentScreen")
        #expect(DisplayUXMath.sanitizedFilename("   ") == "AgentScreen")
        #expect(DisplayUXMath.sanitizedFilename("...") == "AgentScreen")
        #expect(DisplayUXMath.sanitizedFilename(" . . ", fallback: "Capture") == "Capture")
    }

    @Test("13. GUI vs CLI launch argument detection")
    func shouldLaunchGUI() {
        #expect(DisplayUXMath.shouldLaunchGUI(arguments: []))
        #expect(DisplayUXMath.shouldLaunchGUI(arguments: ["-psn_0_12345"]))
        #expect(DisplayUXMath.shouldLaunchGUI(arguments: ["-AppleLanguages", "(zh-Hans)"]))
        #expect(DisplayUXMath.shouldLaunchGUI(arguments: ["-NSDocumentRevisionsDebugMode", "YES"]))
        #expect(DisplayUXMath.shouldLaunchGUI(arguments: [
            "-psn_0_99", "-AppleLocale", "en_US", "-NSForceRightToLeftWritingDirection", "NO",
        ]))

        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["list"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["create", "--size", "1920x1080"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["serve"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["--help"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["--version"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["__verify_ui", "/tmp/out"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["-AppleLanguages"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["-NSDocumentRevisionsDebugMode"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["-psn_0_1", "list"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["-AppleLanguages", "(en)", "serve"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["-appleLanguages", "(en)"]))
        #expect(!DisplayUXMath.shouldLaunchGUI(arguments: ["-psn"]))
    }

    @Test("14. Wall grid column count breakpoints")
    func gridColumnCount() {
        #expect(DisplayUXMath.gridColumnCount(displayCount: 0, containerWidth: 1400, containerHeight: 900) == 1)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 1, containerWidth: 1400, containerHeight: 900) == 1)

        #expect(DisplayUXMath.gridColumnCount(displayCount: 2, containerWidth: 599, containerHeight: 600) == 1)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 2, containerWidth: 600, containerHeight: 600) == 2)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 2, containerWidth: 1200, containerHeight: 600) == 2)

        #expect(DisplayUXMath.gridColumnCount(displayCount: 3, containerWidth: 599, containerHeight: 600) == 1)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 4, containerWidth: 600, containerHeight: 600) == 2)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 4, containerWidth: 1200, containerHeight: 800) == 2)

        #expect(DisplayUXMath.gridColumnCount(displayCount: 5, containerWidth: 599, containerHeight: 600) == 1)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 5, containerWidth: 600, containerHeight: 600) == 2)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 5, containerWidth: 899, containerHeight: 600) == 2)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 5, containerWidth: 900, containerHeight: 600) == 3)
        #expect(DisplayUXMath.gridColumnCount(displayCount: 6, containerWidth: 1400, containerHeight: 800) == 3)
    }

    @Test("15. Relative display placement math")
    func relativePlacement() {
        let primary = DisplayRect(x: 0, y: 0, width: 1920, height: 1080)

        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 1920, y: 0, width: 1920, height: 1080), relativeTo: primary) == .right)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 1918, y: 0, width: 1920, height: 1080), relativeTo: primary) == .right)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: -1920, y: 0, width: 1920, height: 1080), relativeTo: primary) == .left)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: -1918, y: 0, width: 1920, height: 1080), relativeTo: primary) == .left)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 0, y: -1080, width: 1920, height: 1080), relativeTo: primary) == .above)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 0, y: -1078, width: 1920, height: 1080), relativeTo: primary) == .above)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 0, y: 1080, width: 1920, height: 1080), relativeTo: primary) == .below)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 0, y: 1078, width: 1920, height: 1080), relativeTo: primary) == .below)

        #expect(DisplayUXMath.relativePlacement(of: primary, relativeTo: primary) == .secondary)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 200, y: 20, width: 1920, height: 1080), relativeTo: primary) == .right)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: -200, y: 20, width: 1920, height: 1080), relativeTo: primary) == .left)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 20, y: 200, width: 1920, height: 1080), relativeTo: primary) == .below)
        #expect(DisplayUXMath.relativePlacement(of: DisplayRect(x: 20, y: -200, width: 1920, height: 1080), relativeTo: primary) == .above)
    }

    @Test("16. Next selected session ID priority rules")
    func nextSelectedSessionID() {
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

        #expect(DisplayUXMath.nextSelectedSessionID(current: firstOnline.id, sessions: [], preferred: secondOnline.id) == nil)
        #expect(DisplayUXMath.nextSelectedSessionID(current: firstOnline.id, sessions: sessions, preferred: secondOnline.id) == secondOnline.id)
        #expect(DisplayUXMath.nextSelectedSessionID(current: firstOnline.id, sessions: sessions, preferred: offline.id) == offline.id)
        #expect(DisplayUXMath.nextSelectedSessionID(current: secondOnline.id, sessions: sessions, preferred: UUID()) == secondOnline.id)
        #expect(DisplayUXMath.nextSelectedSessionID(current: UUID(), sessions: sessions, preferred: nil) == firstOnline.id)
        #expect(DisplayUXMath.nextSelectedSessionID(current: nil, sessions: [offline]) == offline.id)
    }

    // MARK: - New High-Performance DisplayCore Tests (17–22)

    @Test("17. DisplayPreset parsing, aliases, metadata, and DisplayRect geometry")
    func presetParsingAndMetadata() throws {
        let cases: [(String, DisplayPreset)] = [
            ("720p", .hd720), ("HD", .hd720),
            ("1080p", .fhd1080), ("fhd", .fhd1080),
            ("1440p", .qhd1440), ("QHD", .qhd1440),
            ("4k", .uhd4k), ("UHD", .uhd4k), ("2160p", .uhd4k),
            ("portrait", .portrait), ("1080p-portrait", .portrait),
            ("  1080P  ", .fhd1080),
        ]
        for (input, expected) in cases {
            #expect(DisplayPreset.parse(input) == expected)
            #expect(try PixelSize(parsing: input) == expected.size)
        }
        #expect(DisplayPreset.parse("8k") == nil)
        #expect(DisplayPreset.portrait.aspectLabel == "9:16")
        #expect(DisplayPreset.fhd1080.aspectLabel == "16:9")
        #expect(DisplayPreset.uhd4k.shortLabel == "4K")
        #expect(PixelSize(preset: .fhd1080).preset == .fhd1080)
        #expect(PixelSize(preset: .fhd1080).swapped == DisplayPreset.portrait.size)
        #expect(PixelSize(preset: .fhd1080).formatted == "1920 × 1080")
        #expect(PixelSize(preset: .fhd1080).compactString == "1920x1080")

        let a = DisplayRect(x: 0, y: 0, width: 1920, height: 1080)
        let b = DisplayRect(x: 100, y: 100, width: 800, height: 600)
        let c = DisplayRect(x: 1920, y: 0, width: 1920, height: 1080)
        #expect(a.intersects(b))
        #expect(a.contains(b))
        #expect(!a.intersects(c))
    }

    @Test("18. Fast integer ISO8601 date formatting, parsing, leap years, and timezones")
    func fastISO8601RoundTripAndTimezones() throws {
        let stamps: [(Double, String)] = [
            (0, "1970-01-01T00:00:00Z"),
            (1_709_164_800, "2024-02-29T00:00:00Z"), // Leap day
            (1_766_659_200, "2025-12-25T10:40:00Z"),
            (1_798_156_800, "2026-12-25T00:00:00Z"),
        ]
        for (unix, expected) in stamps {
            let date = Date(timeIntervalSince1970: unix)
            let formatted = DisplayJSON.formatISO8601(date)
            #expect(formatted == expected)
            let parsed = try #require(DisplayJSON.parseISO8601(formatted))
            #expect(abs(parsed.timeIntervalSince1970 - unix) < 0.001)
        }

        // Fractional seconds & timezone offsets
        let tzDate = try #require(DisplayJSON.parseISO8601("2026-12-25T08:00:00.500+08:00"))
        #expect(abs(tzDate.timeIntervalSince1970 - 1_798_156_800.5) < 0.001)

        for bad in ["", "not-a-date", "2026-13-01T00:00:00Z", "2026-12-25T25:00:00Z", "2026-12-25T00:00:00"] {
            #expect(DisplayJSON.parseISO8601(bad) == nil)
        }
    }

    @Test("19. DisplayRegistry O(1) cached snapshots, min-heap expiry, closeAll, and push events")
    func registryFastPathCachingMinHeapCloseAllAndEvents() async throws {
        let backend = StubBackend(cachesGeometry: true)
        let clock = ManualDisplayClock(now: Date(timeIntervalSince1970: 5_000))
        let registry = DisplayRegistry(backend: backend, clock: clock)

        let eventStream = registry.subscribe()
        var iterator = eventStream.makeAsyncIterator()

        let initial = try #require(await iterator.next())
        #expect(initial.kind == .snapshot)
        #expect(initial.sessions.isEmpty)
        #expect(initial.revision == 0)

        let s1 = try await registry.create(name: "One", size: hd, ttl: 120, hiDPI: true)
        let createdEvt = try #require(await iterator.next())
        #expect(createdEvt.kind == .created)
        #expect(createdEvt.affectedID == s1.id)
        #expect(createdEvt.revision == 1)
        #expect(s1.isHiDPI)
        #expect(s1.state == .online)

        // Cached O(1) read path returns exact session without re-querying bounds
        let s1Lookup = try registry.session(id: s1.id)
        #expect(s1Lookup == s1)
        #expect(registry.list() == [s1])

        // Renew to persistent clears expiration heap head
        let persisted = try registry.renew(id: s1.id, ttl: nil)
        let updatedEvt = try #require(await iterator.next())
        #expect(updatedEvt.kind == .updated)
        #expect(persisted.expiresAt == nil)
        #expect(registry.nextExpiration == nil)

        // Create second session with short TTL, verify min-heap expiration & event
        let s2 = try await registry.create(name: "Expiring", size: DisplayPreset.hd720.size, ttl: 30)
        _ = await iterator.next() // created
        #expect(s2.state == .expiring)
        #expect(registry.nextExpiration == clock.now.addingTimeInterval(30))

        clock.advance(by: 35)
        let expired = registry.expire()
        #expect(expired.map(\.id) == [s2.id])
        let expiredEvt = try #require(await iterator.next())
        #expect(expiredEvt.kind == .expired)
        #expect(expiredEvt.affectedID == s2.id)

        // Topology invalidation bumps revision & emits updated
        let revBefore = registry.revision
        registry.invalidateTopology()
        #expect(registry.revision == revBefore + 1)
        let topoEvt = try #require(await iterator.next())
        #expect(topoEvt.kind == .updated)

        // closeAll removes remaining sessions cleanly
        let closed = registry.closeAll()
        #expect(closed.map(\.id) == [s1.id])
        #expect(registry.isEmpty)
        let removedEvt = try #require(await iterator.next())
        #expect(removedEvt.kind == .removed)

        // notifyStopping finishes subscribers
        registry.notifyStopping()
        let stopEvt = try #require(await iterator.next())
        #expect(stopEvt.kind == .stopping)
        #expect(await iterator.next() == nil)
    }

    @Test("20. WireCodec v2 magic 0x41, TLV metadata, raw binary PNG attachment, and malformed frames")
    func wireCodecV2MagicTLVBinaryAttachmentAndMalformedFrames() throws {
        #expect(WireCodec.magic == 0x41)
        #expect(WireCodec.version == 0x02)

        // Parameterless request uses 16-byte stack fast-path
        let listFrame = WireCodec.encodeRequestFrame(DisplayRequest(.list), keepAlive: true)
        #expect(listFrame.count == 16)
        #expect(listFrame[0] == 0x41)
        #expect(listFrame[1] == 0x02)
        #expect(try WireCodec.decodeRequestFrame(listFrame) == DisplayRequest(.list))

        // Full request with every field populated (including outputPath, hiDPI, persist, fitIfNeeded, force)
        let id = UUID()
        var fullReq = DisplayRequest(.screenshot)
        fullReq.id = id
        fullReq.name = "屏幕 QA"
        fullReq.size = DisplayPreset.uhd4k.size
        fullReq.ttl = 3600
        fullReq.pid = 4242
        fullReq.window = 3
        fullReq.outputPath = "/tmp/agentscreen-shot.png"
        fullReq.hiDPI = true
        fullReq.persist = false
        fullReq.fitIfNeeded = true
        fullReq.force = true

        let decodedReq = try WireCodec.decodeRequestFrame(WireCodec.encodeRequestFrame(fullReq))
        #expect(decodedReq == fullReq)

        // Response with raw binary PNG payload (zero Base64 bloat) + sha256/width/height/path
        let rawPNG = Data((0..<4096).map { UInt8($0 & 0xFF) })
        let session = DisplaySession(
            id: id,
            name: "Studio 4K",
            displayID: 0x5F00_0001,
            size: DisplayPreset.uhd4k.size,
            bounds: DisplayRect(x: 1440, y: 0, width: 3840, height: 2160),
            visibleBounds: DisplayRect(x: 1440, y: 25, width: 3840, height: 2135),
            expiresAt: Date(timeIntervalSince1970: 1_766_660_000),
            state: .online,
            scaleFactor: 2,
            createdAt: Date(timeIntervalSince1970: 1_766_659_200),
            backend: .mock
        )
        let doctor = DisplayDoctor(
            pid: 9001,
            virtualDisplayAvailable: true,
            screenRecordingGranted: true,
            accessibilityGranted: false,
            backend: .mock,
            version: "0.2.0",
            screenRecordingStatus: .simulated,
            accessibilityStatus: .needsRestart,
            activeDisplayCount: 1
        )
        let response = DisplayResponse(
            sessions: [session],
            session: session,
            doctor: doctor,
            png: rawPNG,
            path: "/tmp/agentscreen-shot.png",
            sha256: "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
            width: 3840,
            height: 2160,
            revision: 77
        )

        let packet = WireCodec.encodeResponseParts(response, keepAlive: true)
        #expect(packet.binaryAttachment == rawPNG)
        #expect(packet.totalByteCount < rawPNG.count + 512) // Zero Base64 expansion!

        let combined = packet.combined()
        let decodedResp = try WireCodec.decodeResponseFrame(combined)
        #expect(decodedResp == response)

        let split = try WireCodec.splitFrame(combined, expectedKind: .response)
        #expect(try WireCodec.decodeResponsePayload(meta: split.meta, binary: split.binary) == response)

        // Event frame round-trip across all DisplayEvent.Kind variants
        for kind in [DisplayEvent.Kind.snapshot, .created, .updated, .removed, .expired, .stopping] {
            let evt = DisplayEvent(revision: 42, kind: kind, sessions: [session], affectedID: id, doctor: doctor)
            #expect(try WireCodec.decodeEventFrame(WireCodec.encodeEventFrame(evt)) == evt)
        }

        // Failure codes round-trip
        let allCodes: [DisplayFailure.Code] = [
            .invalidInput, .nameInUse, .busy, .capacity, .notFound, .offline, .unavailable,
            .recordingPermission, .accessibilityPermission, .windowUnavailable,
            .captureFailed, .transport, .timeout, .cancelled,
        ]
        for code in allCodes {
            let errResp = DisplayResponse(error: DisplayFailure(code, "msg-\(code.rawValue)", recoverySuggestion: "fix", retryable: true))
            let round = try WireCodec.decodeResponseFrame(WireCodec.encodeResponseFrame(errResp))
            #expect(round.error == errResp.error)
        }

        // Malformed / truncated / wrong-magic frames throw .transport
        for bad in [Data(), Data([0x41, 0x02, 0x01]), Data([0x53, 0x02, 0x01, 0, 0, 0, 0, 0, 0, 0, 0, 0])] {
            expectFailure(.transport) { _ = try WireCodec.decodeRequestFrame(bad) }
        }
    }

    @Test("21. LocalEndpoint enforces private 0700 directory and validates paths")
    func localEndpointDirectorySecurityAndPermissions() throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("as-ep-\(UUID().uuidString.prefix(8))").path
        defer { try? FileManager.default.removeItem(atPath: dir) }

        let endpoint = try LocalEndpoint(directory: dir)
        #expect(endpoint.socketPath == dir + "/control.sock")
        #expect(endpoint.lockPath == dir + "/server.lock")
        #expect(endpoint.launchLockPath == dir + "/launch.lock")

        var st = stat()
        #expect(lstat(dir, &st) == 0)
        #expect((st.st_mode & 0o077) == 0)

        expectFailure(.transport) { _ = try LocalEndpoint(directory: "relative/path") }
        expectFailure(.transport) { _ = try LocalEndpoint(directory: "/" + String(repeating: "a", count: 140)) }
    }

    @Test("22. LocalTransport kernel socketpair: v2 keep-alive, legacy v1 interop, push subscribe, and 12-client stress")
    func localTransportSocketpairV2KeepAliveLegacyV1PushSubscribeAndStress() async throws {
        let backend = StubBackend(cachesGeometry: true)
        let registry = DisplayRegistry(backend: backend)
        let samplePNG = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3, 4])

        let server = LocalServer(
            maxConcurrentConnections: 24,
            handle: { req in
                do {
                    switch req.operation {
                    case .list:
                        return DisplayResponse(sessions: registry.list(), revision: registry.revision)
                    case .create:
                        let session = try await registry.create(
                            name: req.name,
                            size: req.size ?? hd,
                            ttl: req.ttl,
                            hiDPI: req.hiDPI ?? false
                        )
                        return DisplayResponse(session: session, revision: registry.revision)
                    case .screenshot:
                        let session = try registry.session(id: req.sessionID())
                        return DisplayResponse(
                            session: session,
                            png: samplePNG,
                            sha256: "deadbeef",
                            width: session.size.width,
                            height: session.size.height,
                            revision: registry.revision
                        )
                    case .close:
                        let closed = try registry.close(id: req.sessionID())
                        return DisplayResponse(session: closed, revision: registry.revision)
                    default:
                        return DisplayResponse(revision: registry.revision)
                    }
                } catch let failure as DisplayFailure {
                    return DisplayResponse(error: failure)
                } catch {
                    return DisplayResponse(error: DisplayFailure(.unavailable, error.localizedDescription))
                }
            },
            subscribe: {
                registry.subscribe()
            }
        )
        defer { server.stop() }

        // 1. Push subscriber over real kernel socketpair
        let subPair = try makeSocketPair()
        server.serveConnectedSocket(subPair.server)
        let pushStream = LocalClientPool.eventStream(overConnectedFD: subPair.client)
        var pushIter = pushStream.makeAsyncIterator()
        let snapEvt = try #require(await pushIter.next())
        #expect(snapEvt.kind == .snapshot)

        // 2. Persistent v2 keep-alive client over kernel socketpair (multiple requests + binary PNG)
        let v2Pair = try makeSocketPair()
        server.serveConnectedSocket(v2Pair.server)
        let pool = LocalClientPool(connectedFD: v2Pair.client)
        defer { pool.closeAll() }

        var createReq = DisplayRequest(.create)
        createReq.name = "IPC Display"
        createReq.size = hd
        let createSnapshot = createReq
        let createdResp = try await runBlocking { try pool.call(createSnapshot) }
        let created = try #require(createdResp.session)
        #expect(created.name == "IPC Display")

        let pushedCreated = try #require(await pushIter.next())
        #expect(pushedCreated.kind == .created)
        #expect(pushedCreated.affectedID == created.id)

        var shotReq = DisplayRequest(.screenshot)
        shotReq.id = created.id
        let shotSnapshot = shotReq
        let shotResp = try await runBlocking { try pool.call(shotSnapshot) }
        #expect(shotResp.png == samplePNG)
        #expect(shotResp.sha256 == "deadbeef")

        // 3. Legacy v1 JSON client talking to the SAME server over kernel socketpair
        let v1Pair = try makeSocketPair()
        server.serveConnectedSocket(v1Pair.server)
        defer { Darwin.close(v1Pair.client) }
        let legacyReply = try await runBlocking { try LocalClient.callLegacyV1(fd: v1Pair.client, request: DisplayRequest(.list)) }
        #expect(legacyReply.ok)
        #expect(legacyReply.sessions?.count == 1)

        // 4. 12 concurrent socketpair clients hammering `.list` simultaneously
        try await withThrowingTaskGroup(of: Int.self) { group in
            for _ in 0..<12 {
                let pair = try makeSocketPair()
                server.serveConnectedSocket(pair.server)
                group.addTask {
                    let clientPool = LocalClientPool(connectedFD: pair.client)
                    defer { clientPool.closeAll() }
                    var count = 0
                    for _ in 0..<10 {
                        let res = try clientPool.call(DisplayRequest(.list))
                        if res.sessions?.count == 1 { count += 1 }
                    }
                    return count
                }
            }
            var total = 0
            for try await okCount in group {
                total += okCount
            }
            #expect(total == 120)
        }
    }

    // MARK: - Helpers

    private func expectFailure(_ code: DisplayFailure.Code, _ block: () throws -> Void) {
        do {
            try block()
            Issue.record("Expected failure \(code)")
        } catch let failure as DisplayFailure {
            #expect(failure.code == code)
        } catch {
            Issue.record("Unexpected error: \(error)")
        }
    }

    private func expectAsyncFailure(_ code: DisplayFailure.Code, _ block: () async throws -> Void) async {
        do {
            try await block()
            Issue.record("Expected failure \(code)")
        } catch let failure as DisplayFailure {
            #expect(failure.code == code)
        } catch {
            Issue.record("Unexpected error: \(error)")
        }
    }
}

private func makeSocketPair() throws -> (client: Int32, server: Int32) {
    var fds: [Int32] = [-1, -1]
    guard socketpair(AF_UNIX, SOCK_STREAM, 0, &fds) == 0 else {
        throw DisplayFailure(.transport, "socketpair failed: \(String(cString: strerror(errno)))")
    }
    return (fds[0], fds[1])
}

private func runBlocking<T: Sendable>(_ work: @escaping @Sendable () throws -> T) async throws -> T {
    try await Task.detached(priority: .userInitiated) {
        try work()
    }.value
}

@MainActor
private final class StubBackend: DisplayBackend {
    var connections: [StubConnection] = []
    var failure: DisplayFailure?
    var suspended = false
    var resume: CheckedContinuation<Void, Never>?
    let cachesGeometry: Bool

    init(cachesGeometry: Bool = false) {
        self.cachesGeometry = cachesGeometry
    }

    func connect(name: String, size: PixelSize, hiDPI: Bool) async throws -> any DisplayConnection {
        if let failure { throw failure }
        if suspended { await withCheckedContinuation { resume = $0 } }
        let connection = StubConnection(
            displayID: UInt32(connections.count + 1),
            size: size,
            scaleFactor: hiDPI ? 2 : 1,
            cachesGeometry: cachesGeometry
        )
        connections.append(connection)
        return connection
    }

    func connect(name: String, size: PixelSize) async throws -> any DisplayConnection {
        try await connect(name: name, size: size, hiDPI: false)
    }
}

@MainActor
private final class StubConnection: DisplayConnection {
    let displayID: UInt32
    let scaleFactor: Int
    let cachesGeometry: Bool
    var onStateChange: (@MainActor @Sendable (Bool) -> Void)?
    var bounds: DisplayRect?
    var disconnectCalls = 0

    var visibleBounds: DisplayRect? {
        bounds.map { DisplayRect(x: $0.x, y: $0.y + 32, width: $0.width, height: $0.height - 32) }
    }

    init(displayID: UInt32, size: PixelSize, scaleFactor: Int = 1, cachesGeometry: Bool = false) {
        self.displayID = displayID
        self.scaleFactor = scaleFactor
        self.cachesGeometry = cachesGeometry
        self.bounds = DisplayRect(x: 100, y: 0, width: size.width, height: size.height)
    }

    func disconnect() {
        disconnectCalls += 1
        bounds = nil
    }
}
