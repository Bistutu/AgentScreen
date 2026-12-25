import CoreGraphics
import DisplayCore
import Foundation
import Testing
@testable import AgentScreenKit

@Suite("AgentScreen Core — Hardware Safety, Mock Engine, CLI, StreamHub & Dashboard")
@MainActor
struct AgentScreenCoreTests {
    // MARK: - 1. Hardware Safety Interlock & Primary Display Protection

    @Test("HardwareSafety blocks CGVirtualDisplay in test harness and guards primary display")
    func hardwareSafetyInterlockAndMainDisplayGuard() async throws {
        HardwareSafety.resetHardwareInvocationCountForTesting()
        #expect(HardwareSafety.hardwareInvocationCount == 0)
        #expect(HardwareSafety.isRunningUnderTestHarness)
        #expect(!HardwareSafety.isHardwareAllowed)

        do {
            try HardwareSafety.assertHardwareAllowed()
            Issue.record("Expected HardwareSafety.assertHardwareAllowed to throw in test harness")
        } catch let failure as DisplayFailure {
            #expect(failure.code == .unavailable)
        }

        // Calling MacDisplayBackend().connect MUST be blocked BEFORE touching SFVirtualDisplay.
        let macBackend = MacDisplayBackend()
        do {
            _ = try await macBackend.connect(name: "Blocked", size: DisplayPreset.fhd1080.size, hiDPI: false)
            Issue.record("Expected MacDisplayBackend.connect to fail under test harness")
        } catch let failure as DisplayFailure {
            #expect(failure.code == .unavailable)
        }
        #expect(HardwareSafety.hardwareInvocationCount == 0)

        // Primary physical display & null display IDs are strictly rejected.
        for forbidden in [kCGNullDirectDisplay, CGMainDisplayID()] {
            do {
                try HardwareSafety.assertNotMainDisplay(forbidden)
                Issue.record("Expected main/null display \(forbidden) to be rejected")
            } catch let failure as DisplayFailure {
                #expect(failure.code == .invalidInput)
            }
        }
        try HardwareSafety.assertNotMainDisplay(MockDisplayEngine.baseDisplayID)
    }

    // MARK: - 2. MockDisplayEngine Lifecycle, Screenshots, Temp Commit & Online/Offline

    @Test("MockDisplayEngine multi-display layout, PNG+SHA256 screenshots, atomic commit, and online toggles")
    func mockDisplayEngineLifecycleScreenshotsAndOnlineOffline() async throws {
        let engine = MockDisplayEngine()
        let backend = engine.makeBackend()
        let registry = DisplayRegistry(backend: backend)

        let s1 = try await registry.create(name: "Deck A", size: DisplayPreset.hd720.size, ttl: 600, hiDPI: false)
        let s2 = try await registry.create(name: "Deck B", size: DisplayPreset.fhd1080.size, ttl: nil, hiDPI: true)
        #expect(s1.backend == .mock)
        #expect(!s1.isHiDPI)
        #expect(s2.isHiDPI)

        let b1 = try #require(s1.bounds)
        let b2 = try #require(s2.bounds)
        #expect(b1.x == MockDisplayEngine.simulatedPrimaryBounds.maxX)
        #expect(b2.x == b1.maxX)
        #expect(!b1.intersects(b2))

        let shot = try await engine.screenshotWithMetadata(for: s1)
        #expect(shot.width == 1280)
        #expect(shot.height == 720)
        #expect(shot.sha256.count == 64)
        #expect(shot.sha256 == SyntheticFrameGenerator.sha256Hex(of: shot.data))
        #expect(Array(shot.data.prefix(8)) == [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])

        // Atomic temp-file capture + commit + discard
        let tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("as-shot-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }

        let targetPath = tempDir.appendingPathComponent("committed.png").path
        let tempCap = try await engine.captureTempFile(for: s1, outputPath: targetPath)
        #expect(FileManager.default.fileExists(atPath: tempCap.tempPath))
        #expect(!FileManager.default.fileExists(atPath: targetPath))
        try engine.commitTempFile(tempCap)
        #expect(FileManager.default.fileExists(atPath: targetPath))
        #expect(!FileManager.default.fileExists(atPath: tempCap.tempPath))

        let discardedPath = tempDir.appendingPathComponent("discarded.png").path
        let tempDiscard = try await engine.captureTempFile(for: s1, outputPath: discardedPath)
        engine.discardTempFile(tempDiscard)
        #expect(!FileManager.default.fileExists(atPath: tempDiscard.tempPath))
        #expect(!FileManager.default.fileExists(atPath: discardedPath))

        // Online/offline live transitions
        engine.setOnline(false, displayID: s1.displayID)
        let offline = try registry.session(id: s1.id)
        #expect(!offline.online)
        do {
            _ = try await engine.screenshot(for: offline)
            Issue.record("Expected offline screenshot to throw .offline")
        } catch let err as DisplayFailure {
            #expect(err.code == .offline)
        }

        engine.setOnline(true, displayID: s1.displayID)
        let backOnline = try registry.session(id: s1.id)
        #expect(backOnline.online)
        _ = try await engine.screenshot(for: backOnline)

        try registry.close(id: s1.id)
        try registry.close(id: s2.id)
        #expect(engine.disconnectCount == 2)
        #expect(engine.wasExplicitlyDisconnected(s1.displayID))
        #expect(HardwareSafety.hardwareInvocationCount == 0)
    }

    // MARK: - 3. Cross-Process Remote Mock vs Explicit Disconnect / Non-Mock Guard

    @Test("MockDisplayEngine supports online remote mock sessions while rejecting offline, non-mock, and disconnected IDs")
    func mockDisplayEngineCrossProcessRemoteMockAndDisconnectGuard() async throws {
        let engine = MockDisplayEngine()

        // Cross-process mock session owned by another daemon process succeeds.
        let remoteOnline = DisplaySession(
            id: UUID(),
            name: "Remote Mock",
            displayID: 0x5F00_9999,
            size: DisplayPreset.hd720.size,
            bounds: DisplayRect(x: 1440, y: 0, width: 1280, height: 720),
            visibleBounds: DisplayRect(x: 1440, y: 25, width: 1280, height: 695),
            expiresAt: nil,
            state: .online,
            scaleFactor: 1,
            backend: .mock
        )
        let remoteShot = try await engine.screenshotWithMetadata(for: remoteOnline)
        #expect(remoteShot.width == 1280 && remoteShot.height == 720)
        let remoteStream = try engine.makeStream(
            for: remoteOnline,
            profile: PreviewCaptureProfile(width: 640, height: 360, fps: 15),
            onFrame: { _ in },
            onFailure: { _ in }
        )
        await remoteStream.stop()

        // Offline remote session MUST throw .offline.
        let remoteOffline = DisplaySession(
            id: UUID(),
            name: "Offline Remote",
            displayID: 0x5F00_9998,
            size: DisplayPreset.hd720.size,
            bounds: nil,
            visibleBounds: nil,
            expiresAt: nil,
            state: .offline,
            backend: .mock
        )
        do {
            _ = try await engine.screenshot(for: remoteOffline)
            Issue.record("Expected offline remote session to fail")
        } catch let err as DisplayFailure {
            #expect(err.code == .offline)
        }

        // Non-mock (macOS) session MUST throw .offline inside MockDisplayEngine.
        let nonMock = DisplaySession(
            id: UUID(),
            name: "Real Display",
            displayID: 0x5F00_9997,
            size: DisplayPreset.hd720.size,
            bounds: DisplayRect(x: 1440, y: 0, width: 1280, height: 720),
            visibleBounds: DisplayRect(x: 1440, y: 25, width: 1280, height: 695),
            expiresAt: nil,
            state: .online,
            backend: .macos
        )
        do {
            _ = try await engine.screenshot(for: nonMock)
            Issue.record("Expected non-mock session to fail")
        } catch let err as DisplayFailure {
            #expect(err.code == .offline)
        }

        // Explicitly disconnected display ID MUST NOT fall back to remote synthetic generator.
        let registry = DisplayRegistry(backend: engine.makeBackend())
        let created = try await registry.create(name: "Closed Local", size: DisplayPreset.hd720.size, ttl: nil)
        try registry.close(id: created.id)
        #expect(engine.wasExplicitlyDisconnected(created.displayID))
        do {
            _ = try await engine.screenshot(for: created)
            Issue.record("Expected closed local display to fail with .offline")
        } catch let err as DisplayFailure {
            #expect(err.code == .offline)
        }
    }

    // MARK: - 4. SyntheticFrameGenerator Pool Reuse & Dirty-Rect Efficiency

    @Test("SyntheticFrameGenerator reuses pixel buffer pool, writes <2% dirty pixels, and reflects windows")
    func syntheticFrameGeneratorPoolReuseDirtyRectAndWindows() throws {
        let gen = SyntheticFrameGenerator(width: 1920, height: 1080, title: "Perf Stage")
        let (f1, s1) = try gen.nextFrame()
        #expect(f1.width == 1920 && f1.height == 1080)
        #expect(s1.reusedPoolBuffer)
        #expect(s1.dirtyPixelsWritten >= s1.totalPixels) // Initial full backdrop blit

        let (_, s2) = try gen.nextFrame()
        #expect(s2.reusedPoolBuffer)
        let dirtyRatio = Double(s2.dirtyPixelsWritten) / Double(s2.totalPixels)
        #expect(dirtyRatio < 0.02, "Expected <2% dirty pixels on incremental frame, got \(dirtyRatio)")

        let before = try gen.capturePNGWithMetadata()
        gen.updateWindows(
            [WindowInfo(id: 0, pid: 1001, title: "Browser QA", frame: DisplayRect(x: 1640, y: 120, width: 800, height: 600))],
            displayOrigin: DisplayRect(x: 1440, y: 0, width: 1920, height: 1080)
        )
        let after = try gen.capturePNGWithMetadata()
        #expect(before.sha256 != after.sha256)
        #expect(after.width == 1920 && after.height == 1080)
    }

    // MARK: - 5. MockWindowManager Targeting, Oversize Rejection & --fit

    @Test("MockWindowManager handles --title, --window, oversize rejection, --fit, and accessibility permissions")
    func mockWindowManagerTargetingAndFit() async throws {
        let engine = MockDisplayEngine()
        let registry = DisplayRegistry(backend: engine.makeBackend())
        let small = try await registry.create(name: "Small", size: PixelSize(width: 640, height: 640), ttl: nil)
        let dest = try #require(small.visibleBounds)

        // PID 1001 has 2 default windows ("Browser QA" 1024x680, "DevTools" 820x540).
        // Ambiguous without --title or --window fails.
        do {
            try await engine.move(pid: 1001, index: nil, title: nil, destination: dest, fitIfNeeded: false)
            Issue.record("Expected ambiguous multi-window move to fail")
        } catch let err as DisplayFailure {
            #expect(err.code == .windowUnavailable)
        }

        // Oversize 1024x680 on 640x615 destination without --fit fails.
        do {
            try await engine.move(pid: 1001, index: nil, title: "Browser QA", destination: dest, fitIfNeeded: false)
            Issue.record("Expected oversize window without --fit to fail")
        } catch let err as DisplayFailure {
            #expect(err.code == .windowUnavailable)
        }

        // With --fit succeeds and changes screenshot pixels!
        let before = try await engine.screenshotWithMetadata(for: small)
        try await engine.move(pid: 1001, index: nil, title: "Browser QA", destination: dest, fitIfNeeded: true)
        let after = try await engine.screenshotWithMetadata(for: small)
        #expect(before.sha256 != after.sha256)

        // Accessibility denied blocks move.
        engine.setPermission(accessibility: .denied)
        do {
            try await engine.move(pid: 1001, index: 1, title: nil, destination: dest, fitIfNeeded: true)
            Issue.record("Expected accessibilityPermission failure")
        } catch let err as DisplayFailure {
            #expect(err.code == .accessibilityPermission)
        }
    }

    // MARK: - 6. MockFaultConfig Environment Parsing & BackendFactory

    @Test("MockFaultConfig parses env overrides and BackendFactory resolves backend kinds")
    func mockFaultConfigEnvironmentParsingAndBackendFactory() {
        let env = [
            "AGENTSCREEN_MOCK_AVAILABLE": "0",
            "AGENTSCREEN_MOCK_CONNECT_MS": "25",
            "AGENTSCREEN_MOCK_PERMISSIONS": "recording:denied,accessibility:needs_restart",
            "AGENTSCREEN_MOCK_FAULT": "create:unavailable,screenshot:capture_failed",
        ]
        let cfg = MockFaultConfig.fromEnvironment(env)
        #expect(!cfg.virtualDisplayAvailable)
        #expect(cfg.connectDelayMilliseconds == 25)
        #expect(cfg.screenRecording == .denied)
        #expect(cfg.accessibility == .needsRestart)
        #expect(cfg.operationFailures[.create]?.code == .unavailable)
        #expect(cfg.operationFailures[.screenshot]?.code == .captureFailed)

        #expect(BackendFactory.resolveBackendKind(explicit: .mock, environment: ["AGENTSCREEN_BACKEND": "macos"]) == .mock)
        #expect(BackendFactory.resolveBackendKind(explicit: nil, environment: ["AGENTSCREEN_BACKEND": "mock"]) == .mock)
        #expect(BackendFactory.resolveBackendKind(explicit: nil, environment: [:]) == .macos)
        #expect(BackendFactory.systemSettingsURL(for: .screenRecording) != nil)
        #expect(BackendFactory.systemSettingsURL(for: .accessibility) != nil)
    }

    // MARK: - 7. AgentScreenCommand Full CLI Matrix

    @Test("AgentScreenCommand parses presets, flags in any order, exit codes 0/1/2, JSON & text output")
    func agentScreenCommandParsingAndExecutionMatrix() throws {
        // Version & Help
        let verText = AgentScreenCommand.execute(["--version"])
        #expect(verText.exitCode == 0)
        #expect(verText.stdout.trimmingCharacters(in: .whitespacesAndNewlines) == AgentScreenCommand.version)

        let verJSON = AgentScreenCommand.execute(["--json", "--version"])
        #expect(verJSON.exitCode == 0)
        #expect(verJSON.stdout.contains(#""ok":true"#))
        #expect(verJSON.stdout.contains(AgentScreenCommand.version))

        let helpRes = AgentScreenCommand.execute(["--help"])
        #expect(helpRes.exitCode == 0)
        #expect(helpRes.stdout.contains("agentscreen create"))
        #expect(helpRes.stdout.contains("--backend"))

        // Global flag order independence
        let p1 = try AgentScreenCommand.parse(["--json", "--backend=mock", "create", "--size", "4k", "--hidpi", "--persist"])
        let p2 = try AgentScreenCommand.parse(["create", "--size", "2160p", "--hidpi", "--persist", "--backend", "mock", "--json"])
        #expect(p1.json && p2.json)
        #expect(p1.backendOverride == .mock && p2.backendOverride == .mock)
        #expect(p1.request.size == DisplayPreset.uhd4k.size)
        #expect(p2.request.size == DisplayPreset.uhd4k.size)
        #expect(p1.request.hiDPI == true && p1.request.persist == true && p1.request.ttl == nil)

        // Default create TTL is 1800s, default size is 1080p
        let defaultCreate = try AgentScreenCommand.parse(["create"])
        #expect(defaultCreate.request.size == DisplayPreset.fhd1080.size)
        #expect(defaultCreate.request.ttl == 1800)

        // Close --all, renew, move, screenshot -o, stop --force
        let closeAll = try AgentScreenCommand.parse(["close", "--all"])
        #expect(closeAll.request.operation == .closeAll)

        let sid = UUID()
        let shotCmd = try AgentScreenCommand.parse(["screenshot", sid.uuidString, "-o", "/tmp/a.png"])
        #expect(shotCmd.request.id == sid)
        #expect(shotCmd.request.outputPath == "/tmp/a.png")

        let moveCmd = try AgentScreenCommand.parse(["move", sid.uuidString, "--pid", "1001", "--title", "Browser QA", "--fit"])
        #expect(moveCmd.request.pid == 1001)
        #expect(moveCmd.request.name == "Browser QA")
        #expect(moveCmd.request.fitIfNeeded == true)

        let stopCmd = try AgentScreenCommand.parse(["stop", "--force"])
        #expect(stopCmd.request.force == true)

        // Exit code 2 for invalid CLI input
        for badArgs in [
            ["unknown-cmd"],
            ["create", "--ttl", "60", "--persist"],
            ["create", "--size", "99999x10"],
            ["screenshot", sid.uuidString],
            ["move", sid.uuidString, "--pid", "1001", "--title", "A", "--window", "0"],
            ["renew", sid.uuidString],
            ["--backend", "bogus", "list"],
        ] {
            let r = AgentScreenCommand.execute(badArgs)
            #expect(r.exitCode == 2, "Expected exit code 2 for \(badArgs)")
        }

        // Exit code 1 for runtime/service error
        let runtimeErr = AgentScreenCommand.execute(["--json", "list"]) { _, _, _ in
            DisplayResponse(error: DisplayFailure(.unavailable, "Backend down"))
        }
        #expect(runtimeErr.exitCode == 1)
        #expect(runtimeErr.stdout.contains(#""code":"unavailable""#))

        // Text formatting for doctor, list, stop
        let docText = AgentScreenCommand.execute(["doctor"]) { _, _, _ in
            DisplayResponse(doctor: DisplayDoctor(
                pid: 77,
                virtualDisplayAvailable: true,
                screenRecordingGranted: true,
                accessibilityGranted: true,
                backend: .mock,
                version: "0.2.0"
            ))
        }
        #expect(docText.exitCode == 0)
        #expect(docText.stdout.contains("Backend          mock"))
        #expect(docText.stdout.contains("Service PID      77"))
    }

    // MARK: - 8. DisplayStream & DisplayStreamHub Multi-Sink Lifecycle

    @Test("DisplayStreamHub fans out to multiple sinks, updates profile live without restart, pauses, and recovers from permission denial")
    func displayStreamAndHubMultiSinkLifecycle() async throws {
        let engine = MockDisplayEngine()
        let registry = DisplayRegistry(backend: engine.makeBackend())
        let session = try await registry.create(name: "Stream Stage", size: DisplayPreset.hd720.size, ttl: nil)

        let hub = DisplayStreamHub(captureProvider: engine, permissions: engine, isMock: true)
        let stream = hub.stream(for: session)
        #expect(hub.stream(for: session) === stream)

        let sinkA = PreviewSurface()
        let sinkB = PreviewSurface()
        let idA = UUID()
        let idB = UUID()

        stream.registerSink(id: idA, surface: sinkA, visible: true, config: DisplayStreamSinkConfig(maxEdge: 640, fps: 15))
        stream.registerSink(id: idB, surface: sinkB, visible: true, config: DisplayStreamSinkConfig(maxEdge: 960, fps: 30))

        // Wait up to 1s for first live synthetic frame to arrive on both sinks
        for _ in 0..<50 where !stream.hasFrame {
            try await Task.sleep(for: .milliseconds(20))
        }
        #expect(stream.hasFrame)
        #expect(sinkA.hasFrame)
        #expect(sinkB.hasFrame)
        #expect(stream.appliedRate == 30)
        let startsBeforeUpdate = stream.streamStarts
        #expect(startsBeforeUpdate >= 1)

        // Updating sink config reconfigures live WITHOUT restarting the stream
        stream.updateSink(id: idB, visible: true, config: DisplayStreamSinkConfig(maxEdge: 960, fps: 60))
        for _ in 0..<30 where stream.appliedRate != 60 {
            try await Task.sleep(for: .milliseconds(10))
        }
        #expect(stream.appliedRate == 60)
        #expect(stream.streamStarts == startsBeforeUpdate)

        // Pausing stops stream and clears surfaces
        stream.paused = true
        for _ in 0..<30 where stream.hasStream {
            try await Task.sleep(for: .milliseconds(10))
        }
        #expect(!stream.hasStream)
        #expect(!stream.hasFrame)

        // Permission denied triggers .recordingPermission issue, then grant + retry recovers
        engine.setPermission(screenRecording: .denied)
        stream.paused = false
        for _ in 0..<40 where stream.issue == nil {
            try await Task.sleep(for: .milliseconds(15))
        }
        #expect(stream.issue?.code == .recordingPermission)

        engine.setPermission(screenRecording: .simulated)
        stream.retry()
        for _ in 0..<50 where !stream.hasFrame {
            try await Task.sleep(for: .milliseconds(20))
        }
        #expect(stream.hasFrame)
        #expect(stream.issue == nil)

        stream.unregisterSink(id: idA)
        stream.unregisterSink(id: idB)
        hub.reconcile(with: [])
        hub.stopAll()
        #expect(!hub.hasAnyActiveStream)
    }

    // MARK: - 9. DisplayService OutputPath Commit, Errors & Shutdown

    @Test("DisplayService handles protocol validation, atomic screenshot outputPath, stop busy guard, and shutdown")
    func displayServiceOutputPathCommitDiscardAndErrors() async throws {
        let components = BackendFactory.makeComponents(kind: .mock)
        let service = DisplayService(components: components)
        defer { service.shutdown() }

        // Protocol mismatch
        var badProto = DisplayRequest(.list)
        badProto.version = 99
        let badResp = await service.respond(to: badProto)
        #expect(badResp.error?.code == .invalidInput)

        // Create display
        var createReq = DisplayRequest(.create)
        createReq.name = "Service QA"
        createReq.size = DisplayPreset.hd720.size
        createReq.ttl = 600
        let created = try #require(await service.respond(to: createReq).session)

        // Atomic outputPath screenshot
        let tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("as-svc-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }
        let outPath = tempDir.appendingPathComponent("frame.png").path

        var shotReq = DisplayRequest(.screenshot)
        shotReq.id = created.id
        shotReq.outputPath = outPath
        let shotResp = await service.respond(to: shotReq)
        #expect(shotResp.ok)
        #expect(shotResp.path == outPath)
        #expect(shotResp.width == 1280)
        #expect(shotResp.height == 720)
        #expect(shotResp.sha256?.count == 64)
        #expect(FileManager.default.fileExists(atPath: outPath))

        // Stop without --force fails with .busy while display is active
        let busyStop = await service.respond(to: DisplayRequest(.stop))
        #expect(busyStop.error?.code == .busy)

        // Stop with --force closes active displays cleanly
        var forceStop = DisplayRequest(.stop)
        forceStop.force = true
        let forceResp = await service.respond(to: forceStop)
        #expect(forceResp.ok)
        #expect(service.registry.isEmpty)
    }

    // MARK: - 10. Dashboard Store State Transitions, Revision Diff & Fixtures

    @Test("Dashboard store handles revision short-circuit, create/recreate/renew/closeAll, layout fallback, and deterministic fixtures")
    func dashboardStoreStateTransitionsRevisionDiffAndActions() async throws {
        let client = InMemoryAgentScreenClient.mock()
        let engine = try #require(client.mockEngine)
        let dashboard = Dashboard(
            client: client,
            captureProvider: engine,
            permissions: engine,
            backendKind: .mock
        )
        defer { dashboard.stopSubscription() }

        await dashboard.refresh(startIfNeeded: true, includeDoctor: true)
        #expect(dashboard.connectionState.isConnected)
        #expect(dashboard.sessions == [])
        #expect(dashboard.canCreateDisplay)

        // Create two displays and switch to Wall mode
        let s1 = try await dashboard.create(name: "Stage One", size: DisplayPreset.hd720.size, ttl: 600)
        let s2 = try await dashboard.create(name: "Stage Two", size: DisplayPreset.fhd1080.size, ttl: nil, hiDPI: true)
        #expect(dashboard.sessions?.count == 2)
        #expect(dashboard.selectedSessionID == s2.id)

        dashboard.layoutMode = .wall
        #expect(dashboard.layoutMode == .wall)

        // Monotonic revision fast-path short-circuit returns false when unchanged
        let sameEvent = DisplayEvent(
            revision: dashboard.lastRevision,
            kind: .snapshot,
            sessions: dashboard.sessions ?? [],
            doctor: dashboard.doctor
        )
        #expect(!dashboard.applyEvent(sameEvent))

        // Renew adding 1800s and renew to persistent
        try await dashboard.renew(s1, adding: 1800)
        let renewedS1 = try #require(dashboard.sessions?.first(where: { $0.id == s1.id }))
        #expect(renewedS1.expiresAt != nil)
        try await dashboard.renew(renewedS1, ttl: nil)
        let persistedS1 = try #require(dashboard.sessions?.first(where: { $0.id == s1.id }))
        #expect(persistedS1.expiresAt == nil)

        // Recreate preserves name, size, and HiDPI flag under a fresh UUID
        try await dashboard.recreate(s2)
        let recreated = try #require(dashboard.sessions?.first(where: { $0.name == "Stage Two" }))
        #expect(recreated.id != s2.id)
        #expect(recreated.isHiDPI)

        // Screenshot data & MoveWindow via Dashboard
        let png = try await dashboard.screenshotData(for: recreated)
        #expect(Array(png.prefix(8)) == [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])

        let movable = MovableWindow(
            id: "1001:0",
            pid: 1001,
            appName: "Browser",
            bundleIdentifier: "dev.agentscreen.test",
            title: "Browser QA",
            axIndex: 0,
            bounds: DisplayRect(x: 120, y: 120, width: 1024, height: 680)
        )
        try await dashboard.moveWindow(movable, to: recreated, fitIfNeeded: true)

        // Closing down to <2 displays auto-collapses Wall -> Stage
        try await dashboard.close(recreated)
        #expect(dashboard.sessions?.count == 1)
        #expect(dashboard.layoutMode == .stage)

        try await dashboard.closeAll()
        #expect(dashboard.sessions?.isEmpty == true)

        // Deterministic fixtures (zero hardware, snapshot-ready)
        let emptyFix = Dashboard.fixtureEmpty()
        #expect(emptyFix.isFixtureMode && emptyFix.sessions == [] && emptyFix.canCreateDisplay)

        let popFix = Dashboard.fixturePopulated(layoutMode: .wall)
        #expect(popFix.sessions?.count == 3 && popFix.layoutMode == .wall)
        #expect(popFix.streamHub.existingStream(for: popFix.sessions![0].id)?.snapshotImage != nil)

        let permFix = Dashboard.fixturePermissionNeeded()
        #expect(permFix.doctor?.screenRecordingGranted == false)

        let offFix = Dashboard.fixtureDaemonOffline()
        #expect(offFix.connectionState.isOffline && !offFix.canCreateDisplay)
        #expect(HardwareSafety.hardwareInvocationCount == 0)
    }
}
