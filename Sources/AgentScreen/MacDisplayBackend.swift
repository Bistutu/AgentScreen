import AppKit
import CoreGraphics
import DisplayCore
import VirtualDisplayBridge
import os

/// FIFO async gate replacing busy-wait sleep loops for WindowServer display topology changes.
@MainActor
private final class AsyncSerialGate {
    private var busy = false
    private var waiters: [CheckedContinuation<Void, Error>] = []

    func acquire() async throws {
        if !busy {
            busy = true
            return
        }
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { cont in
                waiters.append(cont)
            }
        } onCancel: {
            // Cancellation is checked immediately upon resumption in `connect`.
        }
    }

    func release() {
        if !waiters.isEmpty {
            let next = waiters.removeFirst()
            next.resume()
        } else {
            busy = false
        }
    }
}

/// Bridges `CGDisplayRegisterReconfigurationCallback` into async waiters so display activation
/// resolves immediately upon WindowServer notification rather than blind 60ms polling.
private final class DisplayReconfigurationSignal: @unchecked Sendable {
    private struct SignalState {
        var waiters: [UUID: CheckedContinuation<Void, Never>] = [:]
        var registered = false
    }

    private let lock = OSAllocatedUnfairLock<SignalState>(initialState: SignalState())

    func start() {
        let shouldRegister = lock.withLock { state -> Bool in
            guard !state.registered else { return false }
            state.registered = true
            return true
        }
        if shouldRegister {
            let unmanaged = Unmanaged.passUnretained(self).toOpaque()
            CGDisplayRegisterReconfigurationCallback(Self.callback, unmanaged)
        }
    }

    func stop() {
        let (wasRegistered, pending) = lock.withLock { state -> (Bool, [CheckedContinuation<Void, Never>]) in
            let reg = state.registered
            state.registered = false
            let all = Array(state.waiters.values)
            state.waiters.removeAll()
            return (reg, all)
        }
        for cont in pending { cont.resume() }
        if wasRegistered {
            let unmanaged = Unmanaged.passUnretained(self).toOpaque()
            CGDisplayRemoveReconfigurationCallback(Self.callback, unmanaged)
        }
    }

    func waitForChange(timeout: Duration) async {
        let token = UUID()
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            lock.withLock { $0.waiters[token] = cont }
            Task.detached { [weak self] in
                try? await Task.sleep(for: timeout)
                self?.resume(token: token)
            }
        }
    }

    private func resume(token: UUID) {
        let cont = lock.withLock { $0.waiters.removeValue(forKey: token) }
        cont?.resume()
    }

    private func signalAll() {
        let pending = lock.withLock { state -> [CheckedContinuation<Void, Never>] in
            let all = Array(state.waiters.values)
            state.waiters.removeAll()
            return all
        }
        for cont in pending {
            cont.resume()
        }
    }

    private static let callback: CGDisplayReconfigurationCallBack = { _, _, userInfo in
        guard let userInfo else { return }
        let signal = Unmanaged<DisplayReconfigurationSignal>.fromOpaque(userInfo).takeUnretainedValue()
        signal.signalAll()
    }
}

@MainActor
private final class WeakMacConnectionBox: Sendable {
    weak var connection: MacDisplayConnection?
    init() {}
}

@MainActor
public final class MacDisplayBackend: DisplayBackend {
    public var kind: BackendKind { .macos }
    public var isAvailable: Bool { SFVirtualDisplay.isAvailable() }

    private let gate = AsyncSerialGate()
    private let serialOffset: UInt32
    private var serialPool = SerialPool(capacity: DisplayRegistry.maximumDisplays)

    public init(serialOffset: UInt32 = 0) {
        self.serialOffset = serialOffset
    }

    public func connect(name: String, size: PixelSize, hiDPI: Bool = false) async throws -> any DisplayConnection {
        // Hard safety barrier: never touch real CGVirtualDisplay in simulated/test mode.
        try HardwareSafety.assertHardwareAllowed()

        try await gate.acquire()
        defer { gate.release() }
        try Task.checkCancellation()

        guard let pooledSerial = serialPool.acquire() else {
            throw DisplayFailure(.capacity, "Close a display before creating another (limit: \(DisplayRegistry.maximumDisplays)).")
        }
        var handedOff = false
        defer {
            if !handedOff { serialPool.release(pooledSerial) }
        }

        let previous = try activeDisplayBounds()
        let signal = DisplayReconfigurationSignal()
        signal.start()
        defer { signal.stop() }

        let connectionBox = WeakMacConnectionBox()
        let display: SFVirtualDisplay
        do {
            HardwareSafety.recordHardwareInvocation()
            display = try SFVirtualDisplay.connect(
                name: name,
                width: UInt32(size.width),
                height: UInt32(size.height),
                serial: serialOffset + pooledSerial,
                hiDPI: hiDPI,
                terminationHandler: { terminatedID in
                    Task { @MainActor in
                        _ = terminatedID
                        connectionBox.connection?.handleExternalTermination()
                    }
                }
            )
        } catch {
            throw DisplayFailure(.unavailable, error.localizedDescription)
        }

        let id = display.displayID
        var ready = false
        defer {
            if !ready {
                ScreenCapture.invalidateDisplay(id)
                display.disconnect()
            }
        }

        try HardwareSafety.assertNotMainDisplay(id)

        let deadline = ContinuousClock.now + .seconds(4.5)
        while !matchesMode(id, size: size, hiDPI: hiDPI) && ContinuousClock.now < deadline {
            if Task.isCancelled {
                throw CancellationError()
            }
            await signal.waitForChange(timeout: .milliseconds(25))
        }

        guard matchesMode(id, size: size, hiDPI: hiDPI) else {
            guard CGDisplayIsActive(id) == 1 else {
                throw DisplayFailure(.unavailable, "macOS did not bring the \(size.width)×\(size.height) virtual display online.")
            }
            let mode = "\(CGDisplayPixelsWide(id))×\(CGDisplayPixelsHigh(id))"
            throw DisplayFailure(.unavailable, "WindowServer did not activate \(size.width)×\(size.height) (reported \(mode)).")
        }

        if let rightmost = previous.max(by: { $0.maxX < $1.maxX }) {
            try place(id, beside: rightmost)
        }

        ready = true
        handedOff = true
        let conn = MacDisplayConnection(display: display) { [weak self] in
            self?.serialPool.release(pooledSerial)
        }
        connectionBox.connection = conn
        return conn
    }

    private func matchesMode(_ id: CGDirectDisplayID, size: PixelSize, hiDPI: Bool) -> Bool {
        guard CGDisplayIsActive(id) == 1 else { return false }
        let w = CGDisplayPixelsWide(id)
        let h = CGDisplayPixelsHigh(id)
        if w == size.width && h == size.height { return true }
        if hiDPI && w == size.width * 2 && h == size.height * 2 { return true }
        return false
    }

    private func activeDisplayBounds() throws -> [CGRect] {
        var ids = [CGDirectDisplayID](repeating: 0, count: 64)
        var count: UInt32 = 0
        guard CGGetActiveDisplayList(UInt32(ids.count), &ids, &count) == .success else {
            throw DisplayFailure(.unavailable, "WindowServer could not enumerate active displays.")
        }
        return ids.prefix(Int(count)).map(CGDisplayBounds)
    }

    private func place(_ id: CGDirectDisplayID, beside neighbor: CGRect) throws {
        var configuration: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&configuration) == .success, let configuration else {
            throw DisplayFailure(.unavailable, "Could not start the virtual display arrangement.")
        }
        let assignment = CGConfigureDisplayOrigin(configuration, id, Int32(neighbor.maxX), Int32(neighbor.minY))
        guard assignment == .success else {
            CGCancelDisplayConfiguration(configuration)
            throw DisplayFailure(.unavailable, "Could not place the virtual display (\(assignment.rawValue)).")
        }
        let committed = CGCompleteDisplayConfiguration(configuration, .forSession)
        guard committed == .success else {
            throw DisplayFailure(.unavailable, "Could not apply the virtual display arrangement (\(committed.rawValue)).")
        }
    }
}

@MainActor
private final class MacDisplayConnection: DisplayConnection {
    private var display: SFVirtualDisplay?
    private let onDisconnect: @MainActor () -> Void
    private var disconnected = false

    let displayID: CGDirectDisplayID
    let scaleFactor: Int
    var cachesGeometry: Bool { true }
    var onStateChange: (@MainActor @Sendable (Bool) -> Void)?

    private var cachedBounds: DisplayRect?
    private var cachedVisibleBounds: DisplayRect?

    init(display: SFVirtualDisplay, onDisconnect: @escaping @MainActor () -> Void) {
        self.display = display
        self.displayID = display.displayID
        self.scaleFactor = display.isHiDPI ? 2 : 1
        self.onDisconnect = onDisconnect
        refreshGeometryCache()
    }

    var bounds: DisplayRect? { cachedBounds }
    var visibleBounds: DisplayRect? { cachedVisibleBounds }

    func invalidateGeometry() {
        let wasOnline = cachedBounds != nil
        refreshGeometryCache()
        let isNowOnline = cachedBounds != nil
        if wasOnline != isNowOnline {
            onStateChange?(isNowOnline)
        }
    }

    func handleExternalTermination() {
        guard !disconnected else { return }
        disconnected = true
        ScreenCapture.invalidateDisplay(displayID)
        display?.disconnect()
        display = nil
        cachedBounds = nil
        cachedVisibleBounds = nil
        onDisconnect()
        onStateChange?(false)
    }

    func disconnect() {
        guard !disconnected else { return }
        disconnected = true
        ScreenCapture.invalidateDisplay(displayID)
        display?.disconnect()
        display = nil
        cachedBounds = nil
        cachedVisibleBounds = nil
        onDisconnect()
    }

    private func refreshGeometryCache() {
        guard let display, display.isConnected, CGDisplayIsActive(displayID) == 1 else {
            cachedBounds = nil
            cachedVisibleBounds = nil
            return
        }
        let cgBounds = CGDisplayBounds(displayID)
        let rect = DisplayRect(
            x: Int(cgBounds.minX),
            y: Int(cgBounds.minY),
            width: Int(cgBounds.width),
            height: Int(cgBounds.height)
        )
        cachedBounds = rect
        let screenNumber = NSDeviceDescriptionKey("NSScreenNumber")
        if let screen = NSScreen.screens.first(where: {
            ($0.deviceDescription[screenNumber] as? NSNumber)?.uint32Value == displayID
        }) {
            let usable = screen.visibleFrame
            cachedVisibleBounds = DisplayRect(
                x: rect.x + Int((usable.minX - screen.frame.minX).rounded()),
                y: rect.y + Int((screen.frame.maxY - usable.maxY).rounded()),
                width: Int(usable.width),
                height: Int(usable.height)
            )
        } else {
            cachedVisibleBounds = rect
        }
    }
}
