import AppKit
import ApplicationServices
import DisplayCore
import VirtualDisplayBridge

@MainActor
final class DisplayService {
    private static let virtualDisplayAvailable = SFVirtualDisplay.isAvailable()
    private let registry = DisplayRegistry(backend: MacDisplayBackend())
    private var timer: Timer?
    private var scheduledDeadline: Date?
    private var stopping = false

    func respond(to request: DisplayRequest) async -> DisplayResponse {
        do {
            guard request.version == DisplayRequest.supportedProtocol else {
                throw DisplayFailure(.invalidInput, "This client and service use different protocol versions. Restart AgentScreen.")
            }
            guard !stopping else { throw DisplayFailure(.busy, "The AgentScreen service is stopping.") }
            return try await handle(request)
        } catch let failure as DisplayFailure {
            return DisplayResponse(error: failure)
        } catch {
            let code: DisplayFailure.Code = request.operation == .screenshot ? .captureFailed : .unavailable
            return DisplayResponse(error: DisplayFailure(code, error.localizedDescription))
        }
    }

    private func handle(_ request: DisplayRequest) async throws -> DisplayResponse {
        defer { scheduleExpiration() }
        switch request.operation {
        case .doctor:
            return DisplayResponse(doctor: DisplayDoctor(
                pid: getpid(), virtualDisplayAvailable: Self.virtualDisplayAvailable,
                screenRecordingGranted: CGPreflightScreenCaptureAccess(), accessibilityGranted: AXIsProcessTrusted()
            ))
        case .list:
            return DisplayResponse(sessions: registry.list())
        case .create:
            guard let size = request.size else { throw DisplayFailure(.invalidInput, "Supply a display resolution.") }
            return DisplayResponse(session: try await registry.create(name: request.name, size: size, ttl: request.ttl))
        case .close:
            return DisplayResponse(session: try registry.close(id: request.sessionID()))
        case .renew:
            guard let ttl = request.ttl else { throw DisplayFailure(.invalidInput, "Supply the length of the new lease.") }
            return DisplayResponse(session: try registry.renew(id: request.sessionID(), ttl: ttl))
        case .screenshot:
            let session = try onlineSession(from: request)
            if let outputPath = request.outputPath {
                let capture = try await ScreenCapture.captureTempFile(session, outputPath: outputPath)
                let current: DisplaySession
                do {
                    current = try onlineSession(from: request)
                } catch {
                    ScreenCapture.discardTempFile(capture)
                    throw error
                }
                guard current.displayID == session.displayID else {
                    ScreenCapture.discardTempFile(capture)
                    throw DisplayFailure(.offline, "The virtual display changed during capture.")
                }
                try ScreenCapture.commitTempFile(capture)
                return DisplayResponse(
                    session: session, path: capture.targetPath,
                    sha256: capture.sha256, width: capture.width, height: capture.height
                )
            }
            let shot = try await ScreenCapture.screenshotData(session)
            let current = try onlineSession(from: request)
            guard current.displayID == session.displayID else {
                throw DisplayFailure(.offline, "The virtual display changed during capture.")
            }
            return DisplayResponse(
                session: session, png: shot.data,
                sha256: shot.sha256, width: shot.width, height: shot.height
            )
        case .move:
            let session = try onlineSession(from: request)
            guard let pid = request.pid, let destination = session.visibleBounds ?? session.bounds else {
                throw DisplayFailure(.invalidInput, "Supply the application PID.")
            }
            try await WindowMover.moveAsync(pid: pid, index: request.window, title: request.name, destination: destination)
            return DisplayResponse(session: session)
        case .stop:
            registry.expire()
            guard registry.isEmpty else { throw DisplayFailure(.busy, "Close your displays before stopping AgentScreen.") }
            stopping = true
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.3) { NSApp.terminate(nil) }
            return DisplayResponse()
        }
    }

    private func onlineSession(from request: DisplayRequest) throws -> DisplaySession {
        let session = try registry.session(id: request.sessionID())
        guard session.online else { throw DisplayFailure(.offline, "The virtual display is offline. Close it and create a new one.") }
        return session
    }

    func expireAfterWake() {
        scheduledDeadline = nil
        registry.expire()
        scheduleExpiration()
    }

    private func scheduleExpiration() {
        let deadline = registry.nextExpiration
        guard deadline != scheduledDeadline else { return }
        timer?.invalidate()
        timer = nil
        scheduledDeadline = deadline
        guard let deadline else { return }
        let timer = Timer(fire: deadline, interval: 0, repeats: false) { [weak self] _ in
            Task { @MainActor in self?.expireAfterWake() }
        }
        timer.tolerance = 0.2
        RunLoop.main.add(timer, forMode: .common)
        self.timer = timer
    }
}
