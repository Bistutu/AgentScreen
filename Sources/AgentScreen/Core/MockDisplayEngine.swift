import CoreVideo
import DisplayCore
import Foundation
import os

/// Configuration for fault injection, latency, and permission simulation in `MockDisplayEngine`.
public struct MockFaultConfig: Sendable, Equatable {
    public var virtualDisplayAvailable: Bool
    public var screenRecording: PermissionStatus
    public var accessibility: PermissionStatus
    public var connectDelayMilliseconds: Int
    public var operationFailures: [DisplayCore.Operation: DisplayFailure]

    public init(
        virtualDisplayAvailable: Bool = true,
        screenRecording: PermissionStatus = .simulated,
        accessibility: PermissionStatus = .simulated,
        connectDelayMilliseconds: Int = 0,
        operationFailures: [DisplayCore.Operation: DisplayFailure] = [:]
    ) {
        self.virtualDisplayAvailable = virtualDisplayAvailable
        self.screenRecording = screenRecording
        self.accessibility = accessibility
        self.connectDelayMilliseconds = connectDelayMilliseconds
        self.operationFailures = operationFailures
    }

    /// Parses optional environment overrides:
    /// - `AGENTSCREEN_MOCK_PERMISSIONS="recording:denied,accessibility:granted"`
    /// - `AGENTSCREEN_MOCK_FAULT="create:unavailable"` (comma-separated `<op>:<code>`)
    /// - `AGENTSCREEN_MOCK_CONNECT_MS="50"`
    /// - `AGENTSCREEN_MOCK_AVAILABLE="0"`
    public static func fromEnvironment(_ env: [String: String] = ProcessInfo.processInfo.environment) -> MockFaultConfig {
        var config = MockFaultConfig()
        if let avail = env["AGENTSCREEN_MOCK_AVAILABLE"]?.lowercased(), avail == "0" || avail == "false" {
            config.virtualDisplayAvailable = false
        }
        if let ms = env["AGENTSCREEN_MOCK_CONNECT_MS"].flatMap(Int.init), ms >= 0 {
            config.connectDelayMilliseconds = min(ms, 5000)
        }
        if let perms = env["AGENTSCREEN_MOCK_PERMISSIONS"] {
            for entry in perms.split(separator: ",") {
                let parts = entry.split(separator: ":", maxSplits: 1).map { $0.trimmingCharacters(in: .whitespaces).lowercased() }
                guard parts.count == 2 else { continue }
                let status: PermissionStatus? = switch parts[1] {
                case "granted", "1", "true": .granted
                case "denied", "0", "false": .denied
                case "needs_restart", "restart": .needsRestart
                case "simulated", "mock": .simulated
                default: nil
                }
                guard let status else { continue }
                switch parts[0] {
                case "recording", "screen_recording": config.screenRecording = status
                case "accessibility", "ax": config.accessibility = status
                default: break
                }
            }
        }
        if let faults = env["AGENTSCREEN_MOCK_FAULT"] {
            for entry in faults.split(separator: ",") {
                let parts = entry.split(separator: ":", maxSplits: 1).map { $0.trimmingCharacters(in: .whitespaces) }
                guard parts.count == 2,
                      let op = DisplayCore.Operation(rawValue: parts[0]),
                      let code = DisplayFailure.Code(rawValue: parts[1]) else { continue }
                config.operationFailures[op] = DisplayFailure(code, "Simulated fault for \(op.rawValue) (\(code.rawValue)).")
            }
        }
        return config
    }
}

/// First-class Simulated / Mock Display Engine.
///
/// Simulates virtual displays, non-overlapping multi-display layout, live animated `IOSurface` frames,
/// full-resolution PNG screenshots with SHA-256 metadata & atomic output-path writes, simulated window moving
/// (rendered onto the display!), permission states, and deterministic fault injection — with ZERO calls to `CGVirtualDisplay`.
public final class MockDisplayEngine: @unchecked Sendable, FrameCaptureProvider, WindowManaging, PermissionProviding {
    public static let baseDisplayID: UInt32 = 0x5F00_0001
    public static let simulatedPrimaryBounds = DisplayRect(x: 0, y: 0, width: 1440, height: 900)
    public static let menuBarInset = 25

    private struct SimulatedDisplayRecord {
        let displayID: UInt32
        let name: String
        let size: PixelSize
        let scaleFactor: Int
        var bounds: DisplayRect?
        let generator: SyntheticFrameGenerator
    }

    private struct EngineState {
        var config: MockFaultConfig
        var nextDisplayID: UInt32 = MockDisplayEngine.baseDisplayID
        var displays: [UInt32: SimulatedDisplayRecord] = [:]
        var displayOrder: [UInt32] = []
        var disconnectedIDs: Set<UInt32> = []
        var remoteGenerators: [UInt32: SyntheticFrameGenerator] = [:]
        var windowsByPID: [Int32: [WindowInfo]] = [
            1001: [
                WindowInfo(id: 0, pid: 1001, title: "Browser QA", frame: DisplayRect(x: 120, y: 120, width: 1024, height: 680)),
                WindowInfo(id: 1, pid: 1001, title: "DevTools", frame: DisplayRect(x: 200, y: 180, width: 820, height: 540)),
            ],
            1002: [
                WindowInfo(id: 0, pid: 1002, title: "Studio Editor", frame: DisplayRect(x: 80, y: 80, width: 960, height: 640)),
            ],
        ]
        var createdDisplayIDs: [UInt32] = []
        var disconnectCount: Int = 0
    }

    private let lock: OSAllocatedUnfairLock<EngineState>
    private let connectionsLock = OSAllocatedUnfairLock<[UInt32: WeakConnectionBox]>(initialState: [:])

    private struct WeakConnectionBox {
        weak var value: MockDisplayConnection?
    }

    public init(config: MockFaultConfig = .fromEnvironment()) {
        self.lock = OSAllocatedUnfairLock(initialState: EngineState(config: config))
    }

    // MARK: - Inspection & Test Controls

    public var faultConfig: MockFaultConfig {
        get { lock.withLock { $0.config } }
        set { lock.withLock { $0.config = newValue } }
    }

    public var createdDisplayIDs: [UInt32] {
        lock.withLock { $0.createdDisplayIDs }
    }

    public var disconnectCount: Int {
        lock.withLock { $0.disconnectCount }
    }

    public func wasExplicitlyDisconnected(_ displayID: UInt32) -> Bool {
        lock.withLock { $0.disconnectedIDs.contains(displayID) }
    }

    public func registerMockWindows(_ windows: [WindowInfo], forPID pid: Int32) {
        lock.withLock { $0.windowsByPID[pid] = windows }
        refreshAllDisplayWindows()
    }

    public func setPermission(screenRecording: PermissionStatus? = nil, accessibility: PermissionStatus? = nil) {
        lock.withLock { state in
            if let sr = screenRecording { state.config.screenRecording = sr }
            if let ax = accessibility { state.config.accessibility = ax }
        }
    }

    public func injectFault(_ failure: DisplayFailure?, for operation: DisplayCore.Operation) {
        lock.withLock { state in
            state.config.operationFailures[operation] = failure
        }
    }

    @MainActor
    public func setOnline(_ online: Bool, displayID: UInt32) {
        let updatedBounds: DisplayRect? = lock.withLock { state in
            guard var record = state.displays[displayID] else { return nil }
            if online {
                if record.bounds == nil {
                    let rightmost = Self.rightmostEdge(in: state)
                    record.bounds = DisplayRect(x: rightmost, y: 0, width: record.size.width, height: record.size.height)
                }
            } else {
                record.bounds = nil
            }
            state.displays[displayID] = record
            return record.bounds
        }
        if let conn = connectionsLock.withLock({ $0[displayID]?.value }) {
            conn.applyBounds(updatedBounds)
        }
    }

    @MainActor
    public func makeBackend() -> MockDisplayBackend {
        MockDisplayBackend(engine: self)
    }

    // MARK: - Internal Backend Operations

    fileprivate func createSimulatedDisplay(name: String, size: PixelSize, hiDPI: Bool) async throws -> MockDisplayConnection {
        let (available, delayMs, injected) = lock.withLock { state in
            (state.config.virtualDisplayAvailable, state.config.connectDelayMilliseconds, state.config.operationFailures[.create])
        }
        if let injected { throw injected }
        guard available else {
            throw DisplayFailure(.unavailable, "Simulated virtual-display API is unavailable.")
        }
        if delayMs > 0 {
            try await Task.sleep(for: .milliseconds(delayMs))
        }
        try Task.checkCancellation()

        let created: (id: UInt32, bounds: DisplayRect, scale: Int) = lock.withLock { state in
            let id = state.nextDisplayID
            state.nextDisplayID &+= 1
            let x = Self.rightmostEdge(in: state)
            let bounds = DisplayRect(x: x, y: 0, width: size.width, height: size.height)
            let scale = hiDPI ? 2 : 1
            let generator = SyntheticFrameGenerator(width: size.width, height: size.height, title: name)
            let record = SimulatedDisplayRecord(
                displayID: id,
                name: name,
                size: size,
                scaleFactor: scale,
                bounds: bounds,
                generator: generator
            )
            state.displays[id] = record
            state.displayOrder.append(id)
            state.createdDisplayIDs.append(id)
            return (id, bounds, scale)
        }

        let conn = await MainActor.run {
            MockDisplayConnection(
                displayID: created.id,
                bounds: created.bounds,
                scaleFactor: created.scale,
                onDisconnect: { [weak self] id in
                    self?.disconnectSimulatedDisplay(id)
                }
            )
        }
        connectionsLock.withLock { $0[created.id] = WeakConnectionBox(value: conn) }
        return conn
    }

    fileprivate func disconnectSimulatedDisplay(_ displayID: UInt32) {
        lock.withLock { state in
            state.disconnectedIDs.insert(displayID)
            state.remoteGenerators.removeValue(forKey: displayID)
            guard state.displays.removeValue(forKey: displayID) != nil else { return }
            state.displayOrder.removeAll { $0 == displayID }
            state.disconnectCount += 1
        }
        connectionsLock.withLock { _ = $0.removeValue(forKey: displayID) }
    }

    private static func rightmostEdge(in state: EngineState) -> Int {
        var maxX = simulatedPrimaryBounds.maxX
        for id in state.displayOrder {
            if let b = state.displays[id]?.bounds {
                maxX = max(maxX, b.maxX)
            }
        }
        return maxX
    }

    private func refreshAllDisplayWindows() {
        let snapshot: [(SimulatedDisplayRecord, [WindowInfo])] = lock.withLock { state in
            let allWindows = state.windowsByPID.values.flatMap { $0 }
            return state.displays.values.compactMap { record in
                guard let bounds = record.bounds else { return nil }
                let inside = allWindows.filter { bounds.intersects($0.frame) }
                return (record, inside)
            }
        }
        for (record, windows) in snapshot {
            if let bounds = record.bounds {
                record.generator.updateWindows(windows, displayOrigin: bounds)
            }
        }
    }

    // MARK: - PermissionProviding

    public func screenRecordingStatus() -> PermissionStatus {
        lock.withLock { $0.config.screenRecording }
    }

    public func accessibilityStatus() -> PermissionStatus {
        lock.withLock { $0.config.accessibility }
    }

    public func requestScreenRecording() {
        setPermission(screenRecording: .simulated)
    }

    public func requestAccessibility() {
        setPermission(accessibility: .simulated)
    }

    // MARK: - FrameCaptureProvider

    public func screenshotWithMetadata(for session: DisplaySession) async throws -> ScreenshotDataResult {
        let resolved: (perm: PermissionStatus, fault: DisplayFailure?, generator: SyntheticFrameGenerator?) = lock.withLock { state in
            let perm = state.config.screenRecording
            let fault = state.config.operationFailures[.screenshot]
            guard session.online, !state.disconnectedIDs.contains(session.displayID) else {
                return (perm, fault, nil)
            }
            if let record = state.displays[session.displayID] {
                return (perm, fault, record.bounds != nil ? record.generator : nil)
            }
            // Cross-process mock session owned by a separate `agentscreen serve --backend mock` daemon.
            if session.backend == .mock {
                if let existing = state.remoteGenerators[session.displayID],
                   existing.size == session.size {
                    return (perm, fault, existing)
                }
                let created = SyntheticFrameGenerator(
                    width: session.size.width,
                    height: session.size.height,
                    title: session.name
                )
                state.remoteGenerators[session.displayID] = created
                return (perm, fault, created)
            }
            return (perm, fault, nil)
        }
        if let fault = resolved.fault { throw fault }
        guard resolved.perm.isAuthorized else {
            throw DisplayFailure(
                .recordingPermission,
                "Allow AgentScreen in Screen & System Audio Recording and restart it.",
                recoverySuggestion: "Grant Screen Recording access in System Settings > Privacy & Security."
            )
        }
        guard let generator = resolved.generator else {
            throw DisplayFailure(.offline, "This virtual display went offline.")
        }
        let encoded = try generator.capturePNGWithMetadata()
        return ScreenshotDataResult(
            data: encoded.data,
            sha256: encoded.sha256,
            width: encoded.width,
            height: encoded.height
        )
    }

    public func screenshot(for session: DisplaySession) async throws -> Data {
        try await screenshotWithMetadata(for: session).data
    }

    @MainActor
    public func makeStream(
        for session: DisplaySession,
        profile: PreviewCaptureProfile,
        onFrame: @escaping @Sendable (SendablePixelBuffer) -> Void,
        onFailure: @escaping @Sendable (DisplayFailure) -> Void
    ) throws -> any PreviewFrameStream {
        let check: (perm: PermissionStatus, available: Bool) = lock.withLock { state in
            let perm = state.config.screenRecording
            guard session.online, !state.disconnectedIDs.contains(session.displayID) else {
                return (perm, false)
            }
            if let record = state.displays[session.displayID] {
                return (perm, record.bounds != nil)
            }
            // Allow live synthetic preview for online remote mock sessions served by another process.
            return (perm, session.backend == .mock)
        }
        guard check.perm.isAuthorized else {
            throw DisplayFailure(
                .recordingPermission,
                "Allow AgentScreen in Screen & System Audio Recording and restart it.",
                recoverySuggestion: "Grant Screen Recording access in System Settings > Privacy & Security."
            )
        }
        guard check.available else {
            throw DisplayFailure(.offline, "This virtual display went offline.")
        }
        return MockPreviewFrameStream(
            engine: self,
            session: session,
            initialProfile: profile,
            onFrame: onFrame,
            onFailure: onFailure
        )
    }

    fileprivate func generatorForPreview(session: DisplaySession, width: Int, height: Int) -> SyntheticFrameGenerator? {
        lock.withLock { state in
            guard session.online, !state.disconnectedIDs.contains(session.displayID) else {
                return nil
            }
            if let record = state.displays[session.displayID] {
                guard record.bounds != nil else { return nil }
                if record.size.width == width && record.size.height == height {
                    return record.generator
                }
                return SyntheticFrameGenerator(width: width, height: height, title: record.name)
            }
            guard session.backend == .mock else { return nil }
            let targetSize = PixelSize(width: width, height: height)
            if let cached = state.remoteGenerators[session.displayID], cached.size == targetSize {
                return cached
            }
            let created = SyntheticFrameGenerator(width: width, height: height, title: session.name)
            state.remoteGenerators[session.displayID] = created
            return created
        }
    }

    // MARK: - WindowManaging

    public func listWindows(pid: Int32) async throws -> [WindowInfo] {
        guard pid > 0 else {
            throw DisplayFailure(.invalidInput, "Supply the PID of a running GUI application.")
        }
        return lock.withLock { state in
            if let existing = state.windowsByPID[pid] {
                return existing
            }
            return [WindowInfo(id: 0, pid: pid, title: "App \(pid)", frame: DisplayRect(x: 100, y: 100, width: 800, height: 600))]
        }
    }

    public func move(
        pid: Int32,
        index: Int?,
        title: String?,
        destination: DisplayRect,
        fitIfNeeded: Bool
    ) async throws {
        guard pid > 0 else {
            throw DisplayFailure(.invalidInput, "Supply the PID of a running GUI application.")
        }
        let (perm, fault) = lock.withLock { state in
            (state.config.accessibility, state.config.operationFailures[.move])
        }
        if let fault { throw fault }
        guard perm.isAuthorized else {
            throw DisplayFailure(
                .accessibilityPermission,
                "Allow AgentScreen in Accessibility to move app windows.",
                recoverySuggestion: "Grant Accessibility access in System Settings > Privacy & Security."
            )
        }

        try lock.withLock { state in
            var windows = state.windowsByPID[pid] ?? [
                WindowInfo(id: 0, pid: pid, title: "App \(pid)", frame: DisplayRect(x: 100, y: 100, width: 800, height: 600))
            ]
            guard !windows.isEmpty else {
                throw DisplayFailure(.windowUnavailable, "The application has no accessible windows.")
            }

            let targetIdx: Int
            if let title {
                let matches = windows.indices.filter { windows[$0].title == title }
                guard matches.count == 1 else {
                    throw DisplayFailure(.windowUnavailable, "Expected one window with the exact title “\(title)”.")
                }
                targetIdx = matches[0]
            } else if let index {
                guard windows.indices.contains(index) else {
                    throw DisplayFailure(.windowUnavailable, "This app has \(windows.count) windows. Select a valid zero-based window index.")
                }
                targetIdx = index
            } else if windows.count == 1 {
                targetIdx = 0
            } else {
                throw DisplayFailure(.windowUnavailable, "This app has \(windows.count) windows. Select a zero-based window index or an exact title.")
            }

            let current = windows[targetIdx]
            var newW = current.frame.width
            var newH = current.frame.height
            if newW > destination.width || newH > destination.height {
                guard fitIfNeeded else {
                    throw DisplayFailure(.windowUnavailable, "Resize the app window to fit before moving it.")
                }
                newW = min(newW, destination.width)
                newH = min(newH, destination.height)
            }
            let centeredX = destination.x + (destination.width - newW) / 2
            let centeredY = destination.y + (destination.height - newH) / 2
            let moved = WindowInfo(
                id: current.id,
                pid: current.pid,
                title: current.title,
                frame: DisplayRect(x: centeredX, y: centeredY, width: newW, height: newH),
                minimized: false
            )
            windows[targetIdx] = moved
            state.windowsByPID[pid] = windows
        }

        refreshAllDisplayWindows()
    }
}

// MARK: - MockDisplayBackend & MockDisplayConnection

@MainActor
public final class MockDisplayBackend: DisplayBackend {
    public let engine: MockDisplayEngine
    public var kind: BackendKind { .mock }
    public var isAvailable: Bool { engine.faultConfig.virtualDisplayAvailable }

    public init(engine: MockDisplayEngine = MockDisplayEngine()) {
        self.engine = engine
    }

    public func connect(name: String, size: PixelSize, hiDPI: Bool) async throws -> any DisplayConnection {
        try await engine.createSimulatedDisplay(name: name, size: size, hiDPI: hiDPI)
    }
}

@MainActor
public final class MockDisplayConnection: DisplayConnection {
    public let displayID: UInt32
    public let scaleFactor: Int
    public var cachesGeometry: Bool { true }
    public var onStateChange: (@MainActor @Sendable (Bool) -> Void)?

    private var _bounds: DisplayRect?
    private var disconnected = false
    private let onDisconnect: (UInt32) -> Void

    init(displayID: UInt32, bounds: DisplayRect, scaleFactor: Int, onDisconnect: @escaping (UInt32) -> Void) {
        self.displayID = displayID
        self._bounds = bounds
        self.scaleFactor = scaleFactor
        self.onDisconnect = onDisconnect
    }

    public var bounds: DisplayRect? {
        disconnected ? nil : _bounds
    }

    public var visibleBounds: DisplayRect? {
        guard let b = bounds else { return nil }
        let inset = min(MockDisplayEngine.menuBarInset, max(0, b.height - 1))
        return DisplayRect(x: b.x, y: b.y + inset, width: b.width, height: b.height - inset)
    }

    func applyBounds(_ newBounds: DisplayRect?) {
        guard !disconnected else { return }
        _bounds = newBounds
        onStateChange?(newBounds != nil)
    }

    public func disconnect() {
        guard !disconnected else { return }
        disconnected = true
        _bounds = nil
        onDisconnect(displayID)
    }
}

// MARK: - Live Mock Preview Frame Stream

private final class MockPreviewFrameStream: PreviewFrameStream, @unchecked Sendable {
    private struct StreamState {
        var profile: PreviewCaptureProfile
        var generator: SyntheticFrameGenerator?
        var timer: DispatchSourceTimer?
        var running = false
    }

    private let engine: MockDisplayEngine
    private let session: DisplaySession
    private let onFrame: @Sendable (SendablePixelBuffer) -> Void
    private let onFailure: @Sendable (DisplayFailure) -> Void
    private let queue = DispatchQueue(label: "dev.agentscreen.mock.preview", qos: .userInteractive)
    private let lock: OSAllocatedUnfairLock<StreamState>

    init(
        engine: MockDisplayEngine,
        session: DisplaySession,
        initialProfile: PreviewCaptureProfile,
        onFrame: @escaping @Sendable (SendablePixelBuffer) -> Void,
        onFailure: @escaping @Sendable (DisplayFailure) -> Void
    ) {
        self.engine = engine
        self.session = session
        self.onFrame = onFrame
        self.onFailure = onFailure
        self.lock = OSAllocatedUnfairLock(initialState: StreamState(profile: initialProfile))
    }

    func start() async throws {
        let profile = lock.withLock { $0.profile }
        guard let generator = engine.generatorForPreview(
            session: session,
            width: profile.width,
            height: profile.height
        ) else {
            throw DisplayFailure(.offline, "Simulated virtual display is offline.")
        }

        lock.withLock { state in
            state.generator = generator
            state.running = true
            Self.scheduleTimerLocked(&state, queue: queue) { [weak self] in
                self?.emitFrame()
            }
        }
        // Emit an immediate first frame so preview lights up with <5ms latency.
        queue.async { [weak self] in self?.emitFrame() }
    }

    func update(profile: PreviewCaptureProfile) async throws {
        let generator = engine.generatorForPreview(
            session: session,
            width: profile.width,
            height: profile.height
        )
        guard let generator else {
            throw DisplayFailure(.offline, "Simulated virtual display is offline.")
        }
        lock.withLock { state in
            state.profile = profile
            state.generator = generator
            if state.running {
                Self.scheduleTimerLocked(&state, queue: queue) { [weak self] in
                    self?.emitFrame()
                }
            }
        }
    }

    func stop() async {
        let timer: DispatchSourceTimer? = lock.withLock { state in
            state.running = false
            let t = state.timer
            state.timer = nil
            return t
        }
        timer?.cancel()
    }

    private func emitFrame() {
        let generator: SyntheticFrameGenerator? = lock.withLock { state in
            guard state.running else { return nil }
            return state.generator
        }
        guard let generator else { return }
        do {
            let (buffer, _) = try generator.nextFrame()
            onFrame(buffer)
        } catch {
            let failure = (error as? DisplayFailure) ?? DisplayFailure(.captureFailed, error.localizedDescription)
            onFailure(failure)
        }
    }

    private static func scheduleTimerLocked(
        _ state: inout StreamState,
        queue: DispatchQueue,
        handler: @escaping @Sendable () -> Void
    ) {
        state.timer?.cancel()
        let fps = max(1, min(120, state.profile.fps))
        let intervalNs = UInt64(1_000_000_000 / fps)
        let timer = DispatchSource.makeTimerSource(queue: queue)
        timer.schedule(deadline: .now() + .nanoseconds(Int(intervalNs)), repeating: .nanoseconds(Int(intervalNs)), leeway: .milliseconds(2))
        timer.setEventHandler(handler: handler)
        state.timer = timer
        timer.resume()
    }
}
