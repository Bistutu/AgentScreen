import Darwin
import DisplayCore
import Foundation
import Testing
@testable import AgentScreenKit

@Suite("AgentScreen Simulated E2E — Full Stack over Kernel Socketpair (Zero Hardware)")
@MainActor
struct SimulatedE2ETests {
    @Test("Full E2E: create, list, screenshot + window move pixel diff, renew, deterministic TTL expiry, and push sync")
    func fullStackLifecycleWithPushSyncAndExpiry() async throws {
        HardwareSafety.resetHardwareInvocationCountForTesting()

        let clock = ManualDisplayClock(now: Date(timeIntervalSince1970: 1_766_659_200))
        let components = BackendFactory.makeComponents(kind: .mock, clock: clock)
        let engine = try #require(components.mockEngine)
        let service = DisplayService(components: components)
        let server = LocalServer(
            maxConcurrentConnections: 16,
            handle: { req in await service.respond(to: req) },
            subscribe: { service.subscribe() }
        )
        defer {
            server.stop()
            service.shutdown()
        }

        // Wire real kernel socketpair for RPC client + second socketpair for push events
        let rpcPair = try makeSocketPair()
        server.serveConnectedSocket(rpcPair.server)
        let pool = LocalClientPool(connectedFD: rpcPair.client)
        defer { pool.closeAll() }
        let client = LocalAgentScreenClient(pool: pool, backendOverride: .mock)

        let subPair = try makeSocketPair()
        server.serveConnectedSocket(subPair.server)
        let eventStream = LocalClientPool.eventStream(overConnectedFD: subPair.client)
        var eventIter = eventStream.makeAsyncIterator()

        let dashboard = Dashboard(
            client: client,
            captureProvider: engine,
            permissions: engine,
            backendKind: .mock
        )
        defer { dashboard.stopSubscription() }

        // Initial snapshot pushed over socketpair
        let snap = try #require(await eventIter.next())
        #expect(snap.kind == .snapshot)
        dashboard.applyEvent(snap)
        #expect(dashboard.connectionState.isConnected)
        #expect(dashboard.sessions == [])

        // Create preset & custom displays through LocalAgentScreenClient over kernel socketpair
        let s1 = try await client.create(name: "Browser Deck", size: DisplayPreset.hd720.size, ttl: 120, hiDPI: false)
        let evtCreate1 = try #require(await eventIter.next())
        #expect(evtCreate1.kind == .created)
        dashboard.applyEvent(evtCreate1)
        #expect(dashboard.sessions?.count == 1)

        let s2 = try await client.create(name: "Portrait QA", size: DisplayPreset.portrait.size, ttl: nil, hiDPI: true)
        let evtCreate2 = try #require(await eventIter.next())
        #expect(evtCreate2.kind == .created)
        dashboard.applyEvent(evtCreate2)
        #expect(dashboard.sessions?.count == 2)

        // Screenshot before window move -> move window with --fit -> screenshot after -> SHA-256 MUST differ
        let beforeShot = try await client.screenshot(id: s1.id, outputPath: nil)
        let beforeData = try #require(beforeShot.png)
        #expect(beforeShot.width == 1280 && beforeShot.height == 720)
        #expect(beforeShot.sha256 == SyntheticFrameGenerator.sha256Hex(of: beforeData))

        _ = try await client.move(id: s1.id, pid: 1001, window: nil, title: "Browser QA", fitIfNeeded: true)

        let afterShot = try await client.screenshot(id: s1.id, outputPath: nil)
        #expect(afterShot.sha256 != beforeShot.sha256)

        // Renew TTL and advance deterministic clock past expiry
        let renewed = try await client.renew(id: s1.id, ttl: 30)
        #expect(renewed.expiresAt == clock.now.addingTimeInterval(30))
        let evtRenew = try #require(await eventIter.next())
        #expect(evtRenew.kind == .updated)
        dashboard.applyEvent(evtRenew)

        clock.advance(by: 35)
        service.expireAfterWake()
        let evtExpired = try #require(await eventIter.next())
        #expect(evtExpired.kind == .expired)
        #expect(evtExpired.affectedID == s1.id)
        dashboard.applyEvent(evtExpired)
        #expect(dashboard.sessions?.map(\.id) == [s2.id])

        // Permission denied -> screenshot & move fail -> grant -> recover
        engine.setPermission(screenRecording: .denied, accessibility: .denied)
        do {
            _ = try await client.screenshot(id: s2.id, outputPath: nil)
            Issue.record("Expected recordingPermission failure")
        } catch let err as DisplayFailure {
            #expect(err.code == .recordingPermission)
        }
        do {
            _ = try await client.move(id: s2.id, pid: 1002, window: 0, title: nil, fitIfNeeded: true)
            Issue.record("Expected accessibilityPermission failure")
        } catch let err as DisplayFailure {
            #expect(err.code == .accessibilityPermission)
        }

        engine.setPermission(screenRecording: .simulated, accessibility: .simulated)
        let recovered = try await client.screenshot(id: s2.id, outputPath: nil)
        #expect(recovered.width == 1080 && recovered.height == 1920)
        #expect(HardwareSafety.hardwareInvocationCount == 0)
    }

    @Test("Full CLI E2E over kernel socketpair: create, screenshot --output PNG verification, close --all, stop guard & --force")
    func cliEndToEndOverKernelSocketpair() async throws {
        HardwareSafety.resetHardwareInvocationCountForTesting()

        let components = BackendFactory.makeComponents(kind: .mock)
        let service = DisplayService(components: components)
        let server = LocalServer(
            maxConcurrentConnections: 16,
            handle: { req in await service.respond(to: req) },
            subscribe: { service.subscribe() }
        )
        defer {
            server.stop()
            service.shutdown()
        }

        let pair = try makeSocketPair()
        server.serveConnectedSocket(pair.server)
        let pool = LocalClientPool(connectedFD: pair.client)
        defer { pool.closeAll() }

        let runCLI: @Sendable ([String]) async -> CommandResult = { args in
            await Task.detached(priority: .userInitiated) {
                AgentScreenCommand.execute(args) { request, startIfNeeded, _ in
                    try pool.call(request, startIfNeeded: startIfNeeded)
                }
            }.value
        }

        // Create via CLI with JSON output
        let createRes = await runCLI(["--json", "--backend", "mock", "create", "--name", "CLI E2E", "--size", "720p", "--ttl", "300"])
        #expect(createRes.exitCode == 0)
        let createResp = try DisplayJSON.decode(DisplayResponse.self, from: Data(createRes.stdout.utf8))
        let session = try #require(createResp.session)
        #expect(session.name == "CLI E2E")
        #expect(session.size == DisplayPreset.hd720.size)

        // Screenshot --output writes atomic PNG file with matching SHA-256 & dimensions
        let tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("as-cli-e2e-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }
        let outFile = tempDir.appendingPathComponent("cli-shot.png").path

        let shotRes = await runCLI(["--json", "screenshot", session.id.uuidString, "--output", outFile])
        #expect(shotRes.exitCode == 0)
        let shotResp = try DisplayJSON.decode(DisplayResponse.self, from: Data(shotRes.stdout.utf8))
        #expect(shotResp.path == outFile)
        #expect(shotResp.width == 1280)
        #expect(shotResp.height == 720)

        let diskBytes = try Data(contentsOf: URL(fileURLWithPath: outFile))
        #expect(Array(diskBytes.prefix(8)) == [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])
        #expect(shotResp.sha256 == SyntheticFrameGenerator.sha256Hex(of: diskBytes))

        // Stop without --force returns exit 1 (.busy) while display exists (uses dedicated socketpair like a separate CLI process, since .stop closes its socket)
        let stopBusyPair = try makeSocketPair()
        server.serveConnectedSocket(stopBusyPair.server)
        let stopBusyPool = LocalClientPool(connectedFD: stopBusyPair.client)
        let stopBusy = await Task.detached(priority: .userInitiated) {
            defer { stopBusyPool.closeAll() }
            return AgentScreenCommand.execute(["--json", "stop"]) { request, startIfNeeded, _ in
                try stopBusyPool.call(request, startIfNeeded: startIfNeeded)
            }
        }.value
        #expect(stopBusy.exitCode == 1)
        #expect(stopBusy.stdout.contains(#""code":"busy""#))

        // Close --all clears displays over the persistent keep-alive socketpair, then stop --force succeeds
        let closeAll = await runCLI(["--json", "close", "--all"])
        #expect(closeAll.exitCode == 0)
        let listAfter = await runCLI(["--json", "list"])
        let listResp = try DisplayJSON.decode(DisplayResponse.self, from: Data(listAfter.stdout.utf8))
        #expect(listResp.sessions?.isEmpty == true)

        let stopOK = await runCLI(["--json", "stop", "--force"])
        #expect(stopOK.exitCode == 0)
        #expect(HardwareSafety.hardwareInvocationCount == 0)
    }
}

private func makeSocketPair() throws -> (client: Int32, server: Int32) {
    var fds: [Int32] = [-1, -1]
    guard socketpair(AF_UNIX, SOCK_STREAM, 0, &fds) == 0 else {
        throw DisplayFailure(.transport, "socketpair failed: \(String(cString: strerror(errno)))")
    }
    return (fds[0], fds[1])
}
