import Foundation
import os

public protocol DisplayClock: Sendable {
    var now: Date { get }
}

public struct SystemDisplayClock: DisplayClock {
    public init() {}
    public var now: Date { Date() }
}

public final class ManualDisplayClock: DisplayClock {
    private let state: OSAllocatedUnfairLock<Date>

    public init(now: Date = Date(timeIntervalSince1970: 1_700_000_000)) {
        self.state = OSAllocatedUnfairLock(initialState: now)
    }

    public var now: Date {
        state.withLock { $0 }
    }

    public func advance(by seconds: TimeInterval) {
        state.withLock { $0.addTimeInterval(seconds) }
    }

    public func set(_ date: Date) {
        state.withLock { $0 = date }
    }
}

@MainActor
public protocol DisplayConnection: AnyObject {
    var displayID: UInt32 { get }
    var bounds: DisplayRect? { get }
    var visibleBounds: DisplayRect? { get }
    var scaleFactor: Int { get }
    /// When `true`, `bounds` / `visibleBounds` are cached internally and refreshed via
    /// `invalidateGeometry()` / `onStateChange`, enabling O(1) snapshot reuse in `DisplayRegistry`.
    var cachesGeometry: Bool { get }
    var onStateChange: (@MainActor @Sendable (Bool) -> Void)? { get set }
    func invalidateGeometry()
    func disconnect()
}

public extension DisplayConnection {
    var scaleFactor: Int { 1 }
    var cachesGeometry: Bool { false }
    var onStateChange: (@MainActor @Sendable (Bool) -> Void)? {
        get { nil }
        set {}
    }
    func invalidateGeometry() {}
}

@MainActor
public protocol DisplayBackend: AnyObject {
    var kind: BackendKind { get }
    var isAvailable: Bool { get }
    func connect(name: String, size: PixelSize, hiDPI: Bool) async throws -> any DisplayConnection
    func connect(name: String, size: PixelSize) async throws -> any DisplayConnection
}

public extension DisplayBackend {
    var kind: BackendKind { .macos }
    var isAvailable: Bool { true }

    func connect(name: String, size: PixelSize, hiDPI: Bool) async throws -> any DisplayConnection {
        try await connect(name: name, size: size)
    }

    func connect(name: String, size: PixelSize) async throws -> any DisplayConnection {
        try await connect(name: name, size: size, hiDPI: false)
    }
}

public protocol WindowManaging: Sendable {
    func move(pid: Int32, index: Int?, title: String?, destination: DisplayRect, fitIfNeeded: Bool) async throws
    func listWindows(pid: Int32) async throws -> [WindowInfo]
}

public extension WindowManaging {
    func listWindows(pid: Int32) async throws -> [WindowInfo] { [] }
}

public protocol PermissionProviding: Sendable {
    func screenRecordingStatus() -> PermissionStatus
    func accessibilityStatus() -> PermissionStatus
    func requestScreenRecording()
    func requestAccessibility()
}

public protocol AgentScreenClientProtocol: Sendable {
    func doctor() async throws -> DisplayDoctor
    func list(startIfNeeded: Bool) async throws -> (sessions: [DisplaySession], revision: UInt64)
    func create(name: String?, size: PixelSize, ttl: Int?, hiDPI: Bool) async throws -> DisplaySession
    func close(id: UUID) async throws -> DisplaySession
    func closeAll() async throws -> [DisplaySession]
    func renew(id: UUID, ttl: Int?) async throws -> DisplaySession
    func screenshot(id: UUID, outputPath: String?) async throws -> DisplayResponse
    func move(id: UUID, pid: Int32, window: Int?, title: String?, fitIfNeeded: Bool) async throws -> DisplaySession
    func stop(force: Bool) async throws
    func subscribe() -> AsyncThrowingStream<DisplayEvent, Error>
}

public extension AgentScreenClientProtocol {
    func list() async throws -> (sessions: [DisplaySession], revision: UInt64) {
        try await list(startIfNeeded: true)
    }

    func screenshot(id: UUID) async throws -> Data {
        let reply = try await screenshot(id: id, outputPath: nil)
        guard let png = reply.png, !png.isEmpty else {
            throw DisplayFailure(.captureFailed, "AgentScreen returned an empty screenshot.")
        }
        return png
    }
}
