import AppKit
import DisplayCore
import Foundation

@MainActor
public final class DisplayService {
    public let registry: DisplayRegistry
    public let backendKind: BackendKind

    private let backend: any DisplayBackend
    private let capture: any FrameCaptureProvider
    private let windowManager: any WindowManaging
    private let permissions: any PermissionProviding
    private let clock: any DisplayClock
    private let onShutdown: (@MainActor () -> Void)?

    private var expirationTask: Task<Void, Never>?
    private var stopping = false

    public init(
        components: RuntimeComponents,
        capacity: Int = DisplayRegistry.maximumDisplays,
        onShutdown: (@MainActor () -> Void)? = nil
    ) {
        self.backendKind = components.backendKind
        self.backend = components.backend
        self.capture = components.capture
        self.windowManager = components.windowManager
        self.permissions = components.permissions
        self.clock = components.clock
        self.onShutdown = onShutdown
        self.registry = DisplayRegistry(backend: components.backend, clock: components.clock, capacity: capacity)
    }

    public convenience init(
        backendKind: BackendKind? = nil,
        clock: any DisplayClock = SystemDisplayClock(),
        capacity: Int = DisplayRegistry.maximumDisplays,
        onShutdown: (@MainActor () -> Void)? = nil
    ) {
        let components = BackendFactory.makeComponents(kind: backendKind, clock: clock)
        self.init(components: components, capacity: capacity, onShutdown: onShutdown)
    }

    public func makeDoctor() -> DisplayDoctor {
        let sr = permissions.screenRecordingStatus()
        let ax = permissions.accessibilityStatus()
        return DisplayDoctor(
            pid: getpid(),
            virtualDisplayAvailable: backend.isAvailable,
            screenRecordingGranted: sr.isAuthorized,
            accessibilityGranted: ax.isAuthorized,
            backend: backendKind,
            version: AgentScreenCommand.version,
            screenRecordingStatus: sr,
            accessibilityStatus: ax,
            activeDisplayCount: registry.count
        )
    }

    public func subscribe() -> AsyncStream<DisplayEvent> {
        let rawStream = registry.subscribe()
        let doctorSnapshot = makeDoctor()
        return AsyncStream { continuation in
            let forwarder = Task { @MainActor [weak self] in
                var first = true
                for await event in rawStream {
                    if first {
                        first = false
                        continuation.yield(DisplayEvent(
                            revision: event.revision,
                            kind: event.kind,
                            sessions: event.sessions,
                            affectedID: event.affectedID,
                            doctor: doctorSnapshot
                        ))
                    } else {
                        let doc = self?.makeDoctor()
                        continuation.yield(DisplayEvent(
                            revision: event.revision,
                            kind: event.kind,
                            sessions: event.sessions,
                            affectedID: event.affectedID,
                            doctor: doc
                        ))
                    }
                }
                continuation.finish()
            }
            continuation.onTermination = { _ in
                forwarder.cancel()
            }
        }
    }

    public func respond(to request: DisplayRequest) async -> DisplayResponse {
        do {
            guard request.version == DisplayRequest.supportedProtocol else {
                throw DisplayFailure(
                    .invalidInput,
                    "This client and service use different protocol versions. Restart AgentScreen.",
                    recoverySuggestion: "Quit AgentScreen and reopen it so the app and CLI match."
                )
            }
            guard !stopping else {
                throw DisplayFailure(.busy, "The AgentScreen service is stopping.", retryable: true)
            }
            return try await handle(request)
        } catch let failure as DisplayFailure {
            return DisplayResponse(error: failure)
        } catch is CancellationError {
            return DisplayResponse(error: DisplayFailure(.cancelled, "The request was cancelled."))
        } catch {
            let code: DisplayFailure.Code = request.operation == .screenshot ? .captureFailed : .unavailable
            return DisplayResponse(error: DisplayFailure(code, error.localizedDescription))
        }
    }

    private func handle(_ request: DisplayRequest) async throws -> DisplayResponse {
        defer { scheduleExpiration() }
        switch request.operation {
        case .doctor:
            return DisplayResponse(doctor: makeDoctor(), revision: registry.revision)

        case .list:
            let sessions = registry.list()
            return DisplayResponse(sessions: sessions, revision: registry.revision)

        case .create:
            guard let size = request.size else {
                throw DisplayFailure(.invalidInput, "Supply a display resolution.")
            }
            let session = try await registry.create(
                name: request.name,
                size: size,
                ttl: request.persist == true ? nil : request.ttl,
                hiDPI: request.hiDPI ?? false
            )
            if backendKind == .macos {
                ScreenCapture.invalidateAll()
            }
            return DisplayResponse(session: session, revision: registry.revision)

        case .close:
            let closed = try registry.close(id: request.sessionID())
            if backendKind == .macos {
                ScreenCapture.invalidateDisplay(closed.displayID)
            }
            return DisplayResponse(session: closed, revision: registry.revision)

        case .closeAll:
            let closed = registry.closeAll()
            if backendKind == .macos {
                ScreenCapture.invalidateAll()
            }
            return DisplayResponse(sessions: closed, revision: registry.revision)

        case .renew:
            let id = try request.sessionID()
            let newTTL: Int?
            if request.persist == true {
                newTTL = nil
            } else if let ttl = request.ttl {
                newTTL = ttl
            } else {
                throw DisplayFailure(.invalidInput, "Supply --ttl <seconds> or --persist.")
            }
            let updated = try registry.renew(id: id, ttl: newTTL)
            return DisplayResponse(session: updated, revision: registry.revision)

        case .screenshot:
            let session = try onlineSession(from: request)
            if let outputPath = request.outputPath {
                let captured = try await capture.captureTempFile(for: session, outputPath: outputPath)
                let current: DisplaySession
                do {
                    current = try onlineSession(from: request)
                } catch {
                    capture.discardTempFile(captured)
                    throw error
                }
                guard current.displayID == session.displayID else {
                    capture.discardTempFile(captured)
                    throw DisplayFailure(.offline, "The virtual display changed during capture.")
                }
                try capture.commitTempFile(captured)
                return DisplayResponse(
                    session: session,
                    path: captured.targetPath,
                    sha256: captured.sha256,
                    width: captured.width,
                    height: captured.height,
                    revision: registry.revision
                )
            }
            let shot = try await capture.screenshotWithMetadata(for: session)
            let current = try onlineSession(from: request)
            guard current.displayID == session.displayID else {
                throw DisplayFailure(.offline, "The virtual display changed during capture.")
            }
            return DisplayResponse(
                session: session,
                png: shot.data,
                sha256: shot.sha256,
                width: shot.width,
                height: shot.height,
                revision: registry.revision
            )

        case .move:
            let session = try onlineSession(from: request)
            guard let pid = request.pid, let destination = session.visibleBounds ?? session.bounds else {
                throw DisplayFailure(.invalidInput, "Supply the application PID.")
            }
            // Executes off-MainActor so unresponsive AX targets never stall the daemon.
            try await windowManager.move(
                pid: pid,
                index: request.window,
                title: request.name,
                destination: destination,
                fitIfNeeded: request.fitIfNeeded ?? false
            )
            return DisplayResponse(session: session, revision: registry.revision)

        case .stop:
            _ = registry.expire()
            if request.force == true {
                _ = registry.closeAll()
                if backendKind == .macos {
                    ScreenCapture.invalidateAll()
                }
            }
            guard registry.isEmpty else {
                throw DisplayFailure(
                    .busy,
                    "Close your displays before stopping AgentScreen.",
                    recoverySuggestion: "Close active displays or pass --force."
                )
            }
            stopping = true
            expirationTask?.cancel()
            expirationTask = nil
            registry.notifyStopping()
            if let onShutdown {
                Task { @MainActor in
                    // Yield briefly so LocalServer flushes the stop reply before closing down.
                    try? await Task.sleep(for: .milliseconds(30))
                    onShutdown()
                }
            }
            return DisplayResponse(revision: registry.revision)

        case .subscribe:
            let sessions = registry.list()
            let doc = makeDoctor()
            return DisplayResponse(
                sessions: sessions,
                doctor: doc,
                revision: registry.revision,
                event: DisplayEvent(revision: registry.revision, kind: .snapshot, sessions: sessions, doctor: doc)
            )
        }
    }

    private func onlineSession(from request: DisplayRequest) throws -> DisplaySession {
        let session = try registry.session(id: request.sessionID())
        guard session.online else {
            throw DisplayFailure(
                .offline,
                "The virtual display is offline. Close it and create a new one.",
                recoverySuggestion: "Close this display and recreate it."
            )
        }
        return session
    }

    public func expireAfterWake() {
        _ = registry.expire()
        scheduleExpiration()
    }

    public func handleScreenParametersChanged() {
        if backendKind == .macos {
            ScreenCapture.invalidateAll()
        }
        registry.invalidateTopology()
    }

    /// Deterministically releases all active displays and cancels background timers (called on SIGTERM/SIGINT).
    public func shutdown() {
        guard !stopping else { return }
        stopping = true
        expirationTask?.cancel()
        expirationTask = nil
        _ = registry.closeAll()
        if backendKind == .macos {
            ScreenCapture.invalidateAll()
        }
        registry.notifyStopping()
    }

    private func scheduleExpiration() {
        expirationTask?.cancel()
        expirationTask = nil
        guard !stopping, let deadline = registry.nextExpiration else { return }
        let remaining = deadline.timeIntervalSince(clock.now)
        if remaining <= 0 {
            _ = registry.expire()
            scheduleExpiration()
            return
        }
        let nanoseconds = UInt64(min(remaining, Double(DisplayRegistry.maximumTTL)) * 1_000_000_000)
        expirationTask = Task { @MainActor [weak self] in
            do {
                try await Task.sleep(nanoseconds: max(1_000_000, nanoseconds))
            } catch {
                return
            }
            self?.expireAfterWake()
        }
    }
}
