import AppKit
import ApplicationServices
import DisplayCore
import VirtualDisplayBridge

@MainActor
final class DisplayService {
    private let registry = DisplayRegistry(backend: MacDisplayBackend())
    private var timer: Timer?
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
                pid: getpid(), virtualDisplayAvailable: SFVirtualDisplay.isAvailable(),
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
            let png = try await ScreenCapture.screenshot(session)
            let current = try onlineSession(from: request)
            guard current.displayID == session.displayID else {
                throw DisplayFailure(.offline, "The virtual display changed during capture.")
            }
            return DisplayResponse(session: session, png: png)
        case .move:
            let session = try onlineSession(from: request)
            guard let pid = request.pid, let destination = session.visibleBounds ?? session.bounds else {
                throw DisplayFailure(.invalidInput, "Supply the application PID.")
            }
            try WindowMover.move(pid: pid, index: request.window, title: request.name, destination: destination)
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
        registry.expire()
        scheduleExpiration()
    }

    private func scheduleExpiration() {
        timer?.invalidate()
        guard let deadline = registry.nextExpiration else { return }
        let timer = Timer(fire: deadline, interval: 0, repeats: false) { [weak self] _ in
            Task { @MainActor in self?.expireAfterWake() }
        }
        timer.tolerance = 0.2
        RunLoop.main.add(timer, forMode: .common)
        self.timer = timer
    }
}
