import AppKit
import CoreGraphics
import CoreVideo
import Darwin
import Dispatch
import DisplayCore
import Foundation
import QuartzCore
import SwiftUI
import os

// MARK: - Capture & Stream Protocols

public struct ScreenshotDataResult: Sendable {
    public let data: Data
    public let sha256: String
    public let width: Int
    public let height: Int

    public init(data: Data, sha256: String, width: Int, height: Int) {
        self.data = data
        self.sha256 = sha256
        self.width = width
        self.height = height
    }
}

public struct TempScreenshotFile: Sendable {
    public let tempPath: String
    public let targetPath: String
    public let sha256: String
    public let width: Int
    public let height: Int

    public init(tempPath: String, targetPath: String, sha256: String, width: Int, height: Int) {
        self.tempPath = tempPath
        self.targetPath = targetPath
        self.sha256 = sha256
        self.width = width
        self.height = height
    }
}

public struct PreviewCaptureProfile: Equatable, Sendable {
    public let width: Int
    public let height: Int
    public let fps: Int
    public let showsCursor: Bool

    public init(width: Int, height: Int, fps: Int, showsCursor: Bool = false) {
        self.width = max(2, width)
        self.height = max(2, height)
        self.fps = max(1, min(60, fps))
        self.showsCursor = showsCursor
    }

    public init(sourceWidth: Int, sourceHeight: Int, maxEdge: Int?, fps: Int, showsCursor: Bool = false) {
        let dim = DisplayUXMath.captureDimensions(
            sourceWidth: sourceWidth,
            sourceHeight: sourceHeight,
            maxEdge: maxEdge
        )
        self.width = max(2, dim.width)
        self.height = max(2, dim.height)
        self.fps = max(1, min(60, fps))
        self.showsCursor = showsCursor
    }

    public var size: PixelSize { PixelSize(width: width, height: height) }
}

public protocol PreviewFrameStream: AnyObject, Sendable {
    func start() async throws
    func update(profile: PreviewCaptureProfile) async throws
    func stop() async
}

public protocol FrameCaptureProvider: Sendable {
    func screenshot(for session: DisplaySession) async throws -> Data
    func screenshotWithMetadata(for session: DisplaySession) async throws -> ScreenshotDataResult
    func captureTempFile(for session: DisplaySession, outputPath: String) async throws -> TempScreenshotFile
    func commitTempFile(_ capture: TempScreenshotFile) throws
    func discardTempFile(_ capture: TempScreenshotFile)

    @MainActor
    func makeStream(
        for session: DisplaySession,
        profile: PreviewCaptureProfile,
        onFrame: @escaping @Sendable (SendablePixelBuffer) -> Void,
        onFailure: @escaping @Sendable (DisplayFailure) -> Void
    ) throws -> any PreviewFrameStream
}

public extension FrameCaptureProvider {
    func screenshotWithMetadata(for session: DisplaySession) async throws -> ScreenshotDataResult {
        let data = try await screenshot(for: session)
        return ScreenshotDataResult(
            data: data,
            sha256: SyntheticFrameGenerator.sha256Hex(of: data),
            width: session.size.width,
            height: session.size.height
        )
    }

    func captureTempFile(for session: DisplaySession, outputPath: String) async throws -> TempScreenshotFile {
        let paths = try ScreenCapture.validateOutputPath(outputPath)
        let shot = try await screenshotWithMetadata(for: session)
        let parentPrefix = paths.parentPath == "/" ? "" : paths.parentPath
        var template = Array((parentPrefix + "/.agentscreen-shot-XXXXXX").utf8CString)
        let fd = template.withUnsafeMutableBufferPointer { buffer -> Int32 in
            guard let base = buffer.baseAddress else { return -1 }
            return mkstemp(base)
        }
        guard fd >= 0 else {
            throw DisplayFailure(.captureFailed, "Could not create temporary screenshot file: \(String(cString: strerror(errno))).")
        }
        Darwin.close(fd)
        let tempPath = template.withUnsafeBufferPointer { buffer in
            String(cString: buffer.baseAddress!)
        }
        var succeeded = false
        defer { if !succeeded { _ = unlink(tempPath) } }

        try shot.data.write(to: URL(fileURLWithPath: tempPath), options: [])
        _ = chmod(tempPath, 0o600)
        succeeded = true
        return TempScreenshotFile(
            tempPath: tempPath,
            targetPath: paths.targetPath,
            sha256: shot.sha256,
            width: shot.width,
            height: shot.height
        )
    }

    func commitTempFile(_ capture: TempScreenshotFile) throws {
        guard rename(capture.tempPath, capture.targetPath) == 0 else {
            let code = errno
            _ = unlink(capture.tempPath)
            throw DisplayFailure(.captureFailed, "Could not save screenshot: \(String(cString: strerror(code))).")
        }
    }

    func discardTempFile(_ capture: TempScreenshotFile) {
        _ = unlink(capture.tempPath)
    }
}

// MARK: - Multi-Sink DisplayStream & DisplayStreamHub

public struct DisplayStreamSinkConfig: Equatable, Sendable {
    public let maxEdge: Int?
    public let fps: Int
    public let showsCursor: Bool

    public init(maxEdge: Int?, fps: Int, showsCursor: Bool = false) {
        self.maxEdge = maxEdge
        self.fps = max(1, fps)
        self.showsCursor = showsCursor
    }
}

/// Thread-safe latest-frame coalescer backed by `DispatchSourceUserDataOr` so burst frames
/// never pile up on the main queue and zero per-frame closures are allocated.
private final class DisplayStreamFrameRelay: @unchecked Sendable {
    private struct RelayState {
        var active = true
        var newest: SendablePixelBuffer?
        #if DEBUG
        var received = 0
        var coalesced = 0
        #endif
    }

    @MainActor var onFrame: ((CVPixelBuffer) -> Void)?
    @MainActor var onFailure: ((DisplayFailure) -> Void)?

    private let lock = OSAllocatedUnfairLock<RelayState>(initialState: RelayState())
    private let deliverySource: DispatchSourceUserDataOr

    #if DEBUG
    var receivedCount: Int { lock.withLock { $0.received } }
    var coalescedCount: Int { lock.withLock { $0.coalesced } }
    #endif

    init() {
        self.deliverySource = DispatchSource.makeUserDataOrSource(queue: .main)
    }

    func activate() {
        let handler: @Sendable () -> Void = { [weak self] in
            MainActor.assumeIsolated {
                self?.deliver()
            }
        }
        deliverySource.setEventHandler(handler: handler)
        deliverySource.resume()
    }

    deinit {
        if !deliverySource.isCancelled {
            deliverySource.cancel()
        }
    }

    func receive(_ frame: SendablePixelBuffer) {
        let shouldSignal = lock.withLock { state -> Bool in
            guard state.active else { return false }
            #if DEBUG
            state.received += 1
            if state.newest != nil { state.coalesced += 1 }
            #endif
            state.newest = frame
            return true
        }
        if shouldSignal {
            deliverySource.or(data: 1)
        }
    }

    func reportFailure(_ failure: DisplayFailure) {
        let active = lock.withLock { $0.active }
        guard active else { return }
        DispatchQueue.main.async { [weak self] in
            MainActor.assumeIsolated {
                self?.onFailure?(failure)
            }
        }
    }

    func invalidate() {
        let shouldCancel = lock.withLock { state -> Bool in
            let wasActive = state.active
            state.active = false
            state.newest = nil
            return wasActive
        }
        if shouldCancel {
            deliverySource.cancel()
        }
    }

    @MainActor
    private func deliver() {
        let next: SendablePixelBuffer? = lock.withLock { state in
            guard state.active, let frame = state.newest else { return nil }
            state.newest = nil
            return frame
        }
        guard let next else { return }
        onFrame?(next.buffer)
    }
}

@MainActor
public final class DisplayStream: ObservableObject {
    public private(set) var session: DisplaySession
    public let isMock: Bool
    public let isFixtureMode: Bool

    @Published public private(set) var issue: DisplayFailure?
    @Published public private(set) var connecting = false
    @Published public private(set) var hasFrame = false
    @Published public private(set) var snapshotImage: CGImage?
    @Published public var paused = false {
        didSet {
            if paused != oldValue {
                configure()
                onPausedChanged?()
            }
        }
    }
    public var onPausedChanged: (() -> Void)?

    private let captureProvider: any FrameCaptureProvider
    private let permissions: any PermissionProviding
    private var stream: (any PreviewFrameStream)?
    private var frames: DisplayStreamFrameRelay?
    private var appliedProfile: PreviewCaptureProfile?
    private var job: Task<Void, Never>?
    private var latestBuffer: CVPixelBuffer?
    private var sinks: [UUID: SinkEntry] = [:]
    private var lastScheduledState: DesiredState?

    private struct SinkEntry {
        weak var surface: PreviewSurface?
        var visible: Bool
        var config: DisplayStreamSinkConfig
    }

    private struct DesiredState: Equatable {
        let active: Bool
        let displayID: CGDirectDisplayID
        let size: PixelSize
        let maxEdge: Int?
        let fps: Int
        let showsCursor: Bool
    }

    public init(
        session: DisplaySession,
        captureProvider: any FrameCaptureProvider = MacCaptureProvider(),
        permissions: any PermissionProviding = MacPermissionProvider(),
        isMock: Bool? = nil,
        isFixtureMode: Bool = false
    ) {
        self.session = session
        self.captureProvider = captureProvider
        self.permissions = permissions
        self.isMock = isMock ?? (session.backend == .mock)
        self.isFixtureMode = isFixtureMode
    }

    /// Deterministic fixture stream for previews & `@2x` `ImageRenderer` snapshots (zero hardware).
    public static func fixture(
        session: DisplaySession,
        issue: DisplayFailure? = nil,
        paused: Bool = false,
        withSyntheticFrame: Bool = true
    ) -> DisplayStream {
        let mock = MockDisplayEngine()
        let stream = DisplayStream(
            session: session,
            captureProvider: mock,
            permissions: mock,
            isMock: true,
            isFixtureMode: true
        )
        stream.issue = issue
        stream.paused = paused
        if withSyntheticFrame && issue == nil && session.online {
            let gen = SyntheticFrameGenerator(
                width: min(session.size.width, 1280),
                height: min(session.size.height, 720),
                title: session.name
            )
            if let cg = try? gen.makeCGImage().image {
                stream.snapshotImage = cg
                stream.hasFrame = true
            }
        }
        return stream
    }

    public func updateSession(_ updated: DisplaySession) {
        let previous = session
        session = updated
        guard !isFixtureMode else { return }
        let displayChanged = previous.displayID != updated.displayID
        let sizeChanged = previous.size != updated.size
        let onlineChanged = previous.online != updated.online
        if displayChanged && !isMock {
            ScreenCapture.invalidateDisplay(previous.displayID)
            ScreenCapture.invalidateDisplay(updated.displayID)
        }
        if displayChanged || sizeChanged || onlineChanged {
            configure(forceRestart: displayChanged)
        }
    }

    public func registerSink(id: UUID, surface: PreviewSurface, visible: Bool, config: DisplayStreamSinkConfig) {
        pruneDeadSinks()
        sinks[id] = SinkEntry(surface: surface, visible: visible, config: config)
        if visible, !paused, session.online, let latestBuffer {
            surface.show(latestBuffer)
        } else if !visible {
            surface.clear()
        }
        configure()
    }

    public func updateSink(id: UUID, visible: Bool, config: DisplayStreamSinkConfig) {
        pruneDeadSinks()
        guard var entry = sinks[id] else { return }
        let becameVisible = !entry.visible && visible
        let changed = entry.visible != visible || entry.config != config
        entry.visible = visible
        entry.config = config
        sinks[id] = entry
        if !visible {
            entry.surface?.clear()
        } else if becameVisible, !paused, session.online, let latestBuffer {
            entry.surface?.show(latestBuffer)
        }
        if changed {
            configure()
        }
    }

    public func unregisterSink(id: UUID) {
        if let removed = sinks.removeValue(forKey: id) {
            removed.surface?.clear()
        }
        pruneDeadSinks()
        configure()
    }

    public func requestPermission() {
        if !permissions.screenRecordingStatus().isAuthorized {
            permissions.requestScreenRecording()
        }
        retry()
    }

    public func openScreenRecordingSettings() {
        SystemPermissions.openScreenRecordingSettings()
    }

    public func retry() {
        if !isMock {
            ScreenCapture.invalidateDisplay(session.displayID)
        }
        configure(forceRestart: true)
    }

    public func stopImmediately() {
        lastScheduledState = nil
        let previous = job
        previous?.cancel()
        discardFrames()
        clearAllBuffers()
        job = Task {
            if hasFrame { hasFrame = false }
            if connecting { connecting = false }
            if issue != nil { issue = nil }
            await previous?.value
            await stop()
        }
    }

    #if DEBUG
    public var hasStream: Bool { stream != nil }
    public private(set) var streamStarts = 0
    private var streamPhase = "idle"
    public var appliedRate: Int? { appliedProfile?.fps }
    public var coalescedFrames: Int { frames?.coalescedCount ?? 0 }
    public private(set) var presentedCount = 0
    private var samplingTimes: [UInt64]?

    public func beginCadenceSample() {
        samplingTimes = []
    }

    public func endCadenceSample() -> [UInt64] {
        let times = samplingTimes ?? []
        samplingTimes = nil
        return times
    }

    public var presentedSize: PixelSize? {
        latestBuffer.map { PixelSize(width: CVPixelBufferGetWidth($0), height: CVPixelBufferGetHeight($0)) }
    }

    public var stateDescription: String {
        let visibleCount = sinks.values.filter { $0.visible && $0.surface != nil }.count
        return "sinks=\(sinks.count) visibleSinks=\(visibleCount) paused=\(paused) " +
            "active=\(hasStream) starting=\(connecting) hasFrame=\(hasFrame) " +
            "issue=\(issue?.message ?? "-") phase=\(streamPhase) " +
            "received=\(frames?.receivedCount ?? 0) presented=\(presentedCount)"
    }
    #endif

    private func pruneDeadSinks() {
        sinks = sinks.filter { $0.value.surface != nil }
    }

    private func computeDesiredState() -> DesiredState {
        let visibleSinks = sinks.values.filter { $0.visible && $0.surface != nil }
        guard !isFixtureMode, session.online, !paused, !visibleSinks.isEmpty else {
            return DesiredState(
                active: false,
                displayID: session.displayID,
                size: session.size,
                maxEdge: nil,
                fps: 0,
                showsCursor: false
            )
        }
        let effectiveFPS = visibleSinks.map(\.config.fps).max() ?? 30
        let effectiveShowsCursor = visibleSinks.contains(where: { $0.config.showsCursor })
        let effectiveMaxEdge: Int? = visibleSinks.contains(where: { $0.config.maxEdge == nil })
            ? nil
            : visibleSinks.compactMap(\.config.maxEdge).max()
        return DesiredState(
            active: true,
            displayID: session.displayID,
            size: session.size,
            maxEdge: effectiveMaxEdge,
            fps: effectiveFPS,
            showsCursor: effectiveShowsCursor
        )
    }

    private func configure(forceRestart: Bool = false) {
        guard !isFixtureMode else { return }
        pruneDeadSinks()
        let desired = computeDesiredState()
        if !forceRestart, desired == lastScheduledState {
            if desired.active || (stream == nil && latestBuffer == nil && !hasFrame && !connecting) {
                return
            }
        }
        lastScheduledState = desired
        let previous = job
        previous?.cancel()

        if !desired.active {
            discardFrames()
            clearAllBuffers()
            job = Task {
                if hasFrame { hasFrame = false }
                if connecting { connecting = false }
                if !session.online, issue != nil { issue = nil }
                await previous?.value
                guard !Task.isCancelled else { return }
                await stop()
            }
            return
        }

        let needFrame = latestBuffer == nil
        job = Task {
            if !Task.isCancelled {
                if issue != nil { issue = nil }
                if needFrame && !hasFrame && !connecting { connecting = true }
            }
            await previous?.value
            guard !Task.isCancelled else { return }
            do {
                try await applyCaptureProfile(for: desired, forceRestart: forceRestart)
            } catch is CancellationError {
                return
            } catch {
                guard !Task.isCancelled else { return }
                await stop()
                guard !Task.isCancelled else { return }
                clearAllBuffers()
                if hasFrame { hasFrame = false }
                if connecting { connecting = false }
                issue = error as? DisplayFailure ?? DisplayFailure(.captureFailed, error.localizedDescription)
            }
        }
    }

    private func applyCaptureProfile(for desired: DesiredState, forceRestart: Bool) async throws {
        let sourceWidth: Int
        let sourceHeight: Int
        if isMock {
            guard session.online else {
                throw DisplayFailure(.offline, "This virtual display went offline.")
            }
            sourceWidth = desired.size.width
            sourceHeight = desired.size.height
        } else {
            let displayID = desired.displayID
            let width = CGDisplayPixelsWide(displayID)
            let height = CGDisplayPixelsHigh(displayID)
            guard CGDisplayIsActive(displayID) == 1, width > 0, height > 0 else {
                throw DisplayFailure(.offline, "This virtual display went offline.")
            }
            sourceWidth = width
            sourceHeight = height
        }

        let profile = PreviewCaptureProfile(
            sourceWidth: sourceWidth,
            sourceHeight: sourceHeight,
            maxEdge: desired.maxEdge,
            fps: desired.fps,
            showsCursor: desired.showsCursor
        )
        if !forceRestart, let stream, let frames {
            guard appliedProfile != profile else { return }
            do {
                try await stream.update(profile: profile)
                if self.frames === frames {
                    appliedProfile = profile
                    return
                }
            } catch {
                try Task.checkCancellation()
                // Fallback to recreating the stream if live reconfiguration is rejected.
            }
        }
        await stop()
        try Task.checkCancellation()
        try await start(profile)
    }

    private func clearAllBuffers() {
        latestBuffer = nil
        for entry in sinks.values {
            entry.surface?.clear()
        }
    }

    private func discardFrames() {
        frames?.invalidate()
        frames?.onFrame = nil
        frames?.onFailure = nil
        frames = nil
    }

    private func stop() async {
        discardFrames()
        appliedProfile = nil
        if let stream {
            #if DEBUG
            streamPhase = "stopping"
            #endif
            await stream.stop()
            self.stream = nil
        }
        #if DEBUG
        streamPhase = "idle"
        #endif
    }

    private func start(_ profile: PreviewCaptureProfile) async throws {
        #if DEBUG
        streamPhase = "querying-display"
        #endif
        let relay = DisplayStreamFrameRelay()
        relay.activate()
        relay.onFrame = { [weak self, weak relay] pixels in
            guard let self, let relay, self.frames === relay else { return }
            self.deliver(pixels)
        }
        relay.onFailure = { [weak self, weak relay] failure in
            guard let self, let relay, self.frames === relay else { return }
            if !self.isMock {
                ScreenCapture.invalidateDisplay(self.session.displayID)
            }
            self.discardFrames()
            self.appliedProfile = nil
            self.stream = nil
            self.clearAllBuffers()
            if self.hasFrame { self.hasFrame = false }
            if self.connecting { self.connecting = false }
            self.issue = failure
        }

        let newStream = try captureProvider.makeStream(
            for: session,
            profile: profile,
            onFrame: { frame in
                relay.receive(frame)
            },
            onFailure: { failure in
                relay.reportFailure(failure)
            }
        )
        self.frames = relay
        #if DEBUG
        streamPhase = "starting"
        #endif
        do {
            try await newStream.start()
        } catch {
            relay.invalidate()
            relay.onFrame = nil
            relay.onFailure = nil
            if self.frames === relay { self.frames = nil }
            if !isMock {
                ScreenCapture.invalidateDisplay(session.displayID)
            }
            throw error
        }
        if Task.isCancelled {
            relay.invalidate()
            relay.onFrame = nil
            relay.onFailure = nil
            if self.frames === relay { self.frames = nil }
            await newStream.stop()
            throw CancellationError()
        }
        self.stream = newStream
        appliedProfile = profile
        #if DEBUG
        streamPhase = "running"
        streamStarts += 1
        #endif
    }

    private func deliver(_ pixels: CVPixelBuffer) {
        latestBuffer = pixels
        for entry in sinks.values where entry.visible {
            entry.surface?.show(pixels)
        }
        if !hasFrame { hasFrame = true }
        if connecting { connecting = false }
        #if DEBUG
        presentedCount += 1
        samplingTimes?.append(DispatchTime.now().uptimeNanoseconds)
        #endif
    }
}

@MainActor
public final class DisplayStreamHub {
    private let captureProvider: any FrameCaptureProvider
    private let permissions: any PermissionProviding
    private let isMock: Bool
    private let isFixtureMode: Bool
    private var streams: [UUID: DisplayStream] = [:]

    public var onPausedChanged: (() -> Void)? {
        didSet {
            for stream in streams.values {
                stream.onPausedChanged = onPausedChanged
            }
        }
    }

    public init(
        captureProvider: any FrameCaptureProvider = MacCaptureProvider(),
        permissions: any PermissionProviding = MacPermissionProvider(),
        isMock: Bool = false,
        isFixtureMode: Bool = false
    ) {
        self.captureProvider = captureProvider
        self.permissions = permissions
        self.isMock = isMock
        self.isFixtureMode = isFixtureMode
    }

    public func stream(for session: DisplaySession) -> DisplayStream {
        if let existing = streams[session.id] {
            existing.updateSession(session)
            return existing
        }
        let created: DisplayStream
        if isFixtureMode {
            created = DisplayStream.fixture(session: session)
        } else {
            created = DisplayStream(
                session: session,
                captureProvider: captureProvider,
                permissions: permissions,
                isMock: isMock || session.backend == .mock,
                isFixtureMode: false
            )
        }
        created.onPausedChanged = onPausedChanged
        streams[session.id] = created
        return created
    }

    public func setFixtureStream(_ stream: DisplayStream, for sessionID: UUID) {
        stream.onPausedChanged = onPausedChanged
        streams[sessionID] = stream
    }

    public func existingStream(for id: UUID) -> DisplayStream? {
        streams[id]
    }

    public func reconcile(with sessions: [DisplaySession]) {
        let byID = Dictionary(uniqueKeysWithValues: sessions.map { ($0.id, $0) })
        for (id, stream) in Array(streams) {
            if let updated = byID[id] {
                stream.updateSession(updated)
            } else {
                stream.stopImmediately()
                streams.removeValue(forKey: id)
            }
        }
    }

    public func retryAll() {
        for stream in streams.values where stream.issue != nil {
            stream.retry()
        }
    }

    public func stopAll() {
        for stream in streams.values {
            stream.stopImmediately()
        }
        streams.removeAll()
    }

    #if DEBUG
    public var hasAnyActiveStream: Bool {
        streams.values.contains { $0.hasStream }
    }

    public var activeStreamCount: Int {
        streams.values.filter { $0.hasStream }.count
    }
    #endif
}

// MARK: - Live Surface & Visibility Tracking Views

public struct LiveDisplaySurfaceView: View {
    @ObservedObject public var stream: DisplayStream
    public let config: DisplayStreamSinkConfig
    private var onAttach: ((PreviewSurface?) -> Void)?

    public init(stream: DisplayStream, config: DisplayStreamSinkConfig) {
        self.stream = stream
        self.config = config
        self.onAttach = nil
    }

    init(
        stream: DisplayStream,
        config: DisplayStreamSinkConfig,
        onAttach: @escaping (PreviewSurface?) -> Void
    ) {
        self.stream = stream
        self.config = config
        self.onAttach = onAttach
    }

    public var body: some View {
        if let snapshot = stream.snapshotImage {
            Image(decorative: snapshot, scale: 1.0)
                .resizable()
                .aspectRatio(contentMode: .fit)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if stream.isFixtureMode {
            Color.clear
        } else {
            LiveDisplaySurfaceRepresentable(stream: stream, config: config, onAttach: onAttach)
        }
    }
}

private struct LiveDisplaySurfaceRepresentable: NSViewRepresentable {
    let stream: DisplayStream
    let config: DisplayStreamSinkConfig
    let onAttach: ((PreviewSurface?) -> Void)?

    func makeNSView(context: Context) -> PreviewSurface {
        let surface = PreviewSurface()
        surface.bind(stream: stream, config: config)
        onAttach?(surface)
        return surface
    }

    func updateNSView(_ nsView: PreviewSurface, context: Context) {
        nsView.bind(stream: stream, config: config)
        onAttach?(nsView)
    }

    static func dismantleNSView(_ nsView: PreviewSurface, coordinator: ()) {
        nsView.teardown()
    }
}

@MainActor
public class VisibilityTrackingView: NSView {
    private weak var observedWindow: NSWindow?
    private var globalObserversRegistered = false
    private var miniaturizing = false
    private var closing = false
    private var systemSleeping = false
    public private(set) var isTornDown = false

    public var isEffectivelyVisible: Bool {
        guard !isTornDown, let window else { return false }
        return !closing
            && !miniaturizing
            && !systemSleeping
            && !isHiddenOrHasHiddenAncestor
            && window.isVisible
            && !window.isMiniaturized
            && !NSApp.isHidden
            && window.occlusionState.contains(.visible)
    }

    public override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        registerGlobalObservers()
    }

    public required init?(coder: NSCoder) { nil }

    deinit {
        NotificationCenter.default.removeObserver(self)
        NSWorkspace.shared.notificationCenter.removeObserver(self)
    }

    public func visibilityDidChange(_ visible: Bool) {}

    public func ensureObserving() {
        isTornDown = false
        registerGlobalObservers()
        if let window, observedWindow !== window {
            attachWindowObservers(to: window)
        }
    }

    public func markMiniaturizing(_ value: Bool) {
        guard !isTornDown else { return }
        miniaturizing = value
        refreshVisibility()
    }

    public func refreshVisibility() {
        guard !isTornDown else { return }
        if let window, observedWindow !== window {
            attachWindowObservers(to: window)
        }
        visibilityDidChange(isEffectivelyVisible)
    }

    public func teardown() {
        guard !isTornDown else { return }
        isTornDown = true
        detachWindowObservers()
        unregisterGlobalObservers()
    }

    public override func viewWillMove(toWindow newWindow: NSWindow?) {
        super.viewWillMove(toWindow: newWindow)
        if observedWindow !== newWindow {
            detachWindowObservers()
        }
        if newWindow == nil {
            miniaturizing = false
            closing = false
            visibilityDidChange(false)
        }
    }

    public override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        guard !isTornDown else { return }
        if let window {
            miniaturizing = false
            closing = false
            attachWindowObservers(to: window)
        }
        refreshVisibility()
    }

    public override func viewDidHide() {
        super.viewDidHide()
        refreshVisibility()
    }

    public override func viewDidUnhide() {
        super.viewDidUnhide()
        refreshVisibility()
    }

    public override func layout() {
        super.layout()
        refreshVisibility()
    }

    private func registerGlobalObservers() {
        guard !globalObserversRegistered else { return }
        globalObserversRegistered = true
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(handleVisibilityChange(_:)), name: NSApplication.didHideNotification, object: nil)
        center.addObserver(self, selector: #selector(handleVisibilityChange(_:)), name: NSApplication.didUnhideNotification, object: nil)

        let workspace = NSWorkspace.shared.notificationCenter
        workspace.addObserver(self, selector: #selector(handleWorkspaceWillSleep(_:)), name: NSWorkspace.willSleepNotification, object: nil)
        workspace.addObserver(self, selector: #selector(handleWorkspaceWillSleep(_:)), name: NSWorkspace.screensDidSleepNotification, object: nil)
        workspace.addObserver(self, selector: #selector(handleWorkspaceDidWake(_:)), name: NSWorkspace.didWakeNotification, object: nil)
        workspace.addObserver(self, selector: #selector(handleWorkspaceDidWake(_:)), name: NSWorkspace.screensDidWakeNotification, object: nil)
    }

    private func unregisterGlobalObservers() {
        guard globalObserversRegistered else { return }
        globalObserversRegistered = false
        let center = NotificationCenter.default
        center.removeObserver(self, name: NSApplication.didHideNotification, object: nil)
        center.removeObserver(self, name: NSApplication.didUnhideNotification, object: nil)
        NSWorkspace.shared.notificationCenter.removeObserver(self)
    }

    private func attachWindowObservers(to window: NSWindow) {
        detachWindowObservers()
        observedWindow = window
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(handleVisibilityChange(_:)), name: NSWindow.didChangeOcclusionStateNotification, object: window)
        center.addObserver(self, selector: #selector(handleWindowWillMiniaturize(_:)), name: NSWindow.willMiniaturizeNotification, object: window)
        center.addObserver(self, selector: #selector(handleWindowDidMiniaturize(_:)), name: NSWindow.didMiniaturizeNotification, object: window)
        center.addObserver(self, selector: #selector(handleWindowDidDeminiaturize(_:)), name: NSWindow.didDeminiaturizeNotification, object: window)
        center.addObserver(self, selector: #selector(handleWindowWillClose(_:)), name: NSWindow.willCloseNotification, object: window)
        center.addObserver(self, selector: #selector(handleWindowBecameActive(_:)), name: NSWindow.didBecomeKeyNotification, object: window)
        center.addObserver(self, selector: #selector(handleWindowBecameActive(_:)), name: NSWindow.didBecomeMainNotification, object: window)
    }

    private func detachWindowObservers() {
        guard let window = observedWindow else { return }
        observedWindow = nil
        let center = NotificationCenter.default
        center.removeObserver(self, name: NSWindow.didChangeOcclusionStateNotification, object: window)
        center.removeObserver(self, name: NSWindow.willMiniaturizeNotification, object: window)
        center.removeObserver(self, name: NSWindow.didMiniaturizeNotification, object: window)
        center.removeObserver(self, name: NSWindow.didDeminiaturizeNotification, object: window)
        center.removeObserver(self, name: NSWindow.willCloseNotification, object: window)
        center.removeObserver(self, name: NSWindow.didBecomeKeyNotification, object: window)
        center.removeObserver(self, name: NSWindow.didBecomeMainNotification, object: window)
    }

    @objc private func handleVisibilityChange(_ notification: Notification) {
        refreshVisibility()
    }

    @objc private func handleWindowBecameActive(_ notification: Notification) {
        if window?.isMiniaturized == false {
            miniaturizing = false
        }
        refreshVisibility()
    }

    @objc private func handleWindowWillMiniaturize(_ notification: Notification) {
        miniaturizing = true
        refreshVisibility()
    }

    @objc private func handleWindowDidMiniaturize(_ notification: Notification) {
        miniaturizing = false
        refreshVisibility()
    }

    @objc private func handleWindowDidDeminiaturize(_ notification: Notification) {
        miniaturizing = false
        refreshVisibility()
    }

    @objc private func handleWindowWillClose(_ notification: Notification) {
        closing = true
        refreshVisibility()
        DispatchQueue.main.async { [weak self] in
            MainActor.assumeIsolated {
                guard let self, !self.isTornDown else { return }
                self.closing = false
                self.refreshVisibility()
            }
        }
    }

    @objc nonisolated private func handleWorkspaceWillSleep(_ notification: Notification) {
        Task { @MainActor [weak self] in
            guard let self, !self.isTornDown else { return }
            self.systemSleeping = true
            self.refreshVisibility()
        }
    }

    @objc nonisolated private func handleWorkspaceDidWake(_ notification: Notification) {
        Task { @MainActor [weak self] in
            guard let self, !self.isTornDown else { return }
            self.systemSleeping = false
            self.refreshVisibility()
        }
    }
}

@MainActor
public final class PreviewSurface: VisibilityTrackingView {
    private let sinkID = UUID()
    private weak var boundStream: DisplayStream?
    private var config: DisplayStreamSinkConfig?
    private var shownBuffer: CVPixelBuffer?
    private var lastReportedVisible = false

    public var hasFrame: Bool { shownBuffer != nil }

    public init() {
        super.init(frame: .zero)
        wantsLayer = true
        layer?.contentsGravity = .resizeAspect
    }

    public required init?(coder: NSCoder) { nil }

    public override func hitTest(_ point: NSPoint) -> NSView? { nil }

    public override func makeBackingLayer() -> CALayer {
        let layer = super.makeBackingLayer()
        layer.contentsGravity = .resizeAspect
        return layer
    }

    public func bind(stream: DisplayStream, config: DisplayStreamSinkConfig) {
        ensureObserving()
        let visible = isEffectivelyVisible
        if boundStream !== stream {
            if let old = boundStream {
                old.unregisterSink(id: sinkID)
            }
            clear()
            boundStream = stream
            self.config = config
            lastReportedVisible = visible
            stream.registerSink(id: sinkID, surface: self, visible: visible, config: config)
        } else if self.config != config || lastReportedVisible != visible {
            self.config = config
            lastReportedVisible = visible
            stream.updateSink(id: sinkID, visible: visible, config: config)
        }
    }

    public func updateConfig(_ config: DisplayStreamSinkConfig) {
        guard !isTornDown else { return }
        let visible = isEffectivelyVisible
        guard self.config != config || lastReportedVisible != visible else { return }
        self.config = config
        lastReportedVisible = visible
        boundStream?.updateSink(id: sinkID, visible: visible, config: config)
    }

    public override func teardown() {
        guard !isTornDown else { return }
        super.teardown()
        if let stream = boundStream {
            boundStream = nil
            stream.unregisterSink(id: sinkID)
        }
        config = nil
        lastReportedVisible = false
        clear()
    }

    public override func visibilityDidChange(_ visible: Bool) {
        guard visible != lastReportedVisible else { return }
        lastReportedVisible = visible
        guard let stream = boundStream, let config else {
            if !visible { clear() }
            return
        }
        stream.updateSink(id: sinkID, visible: visible, config: config)
    }

    public func show(_ pixels: CVPixelBuffer) {
        let contents: AnyObject
        if let surface = CVPixelBufferGetIOSurface(pixels)?.takeUnretainedValue() {
            contents = surface as AnyObject
        } else if let cg = try? SyntheticFrameGenerator.cgImage(from: pixels).image {
            contents = cg
        } else {
            return
        }
        let sameBuffer = (shownBuffer === pixels)
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer?.contentsGravity = .resizeAspect
        layer?.contents = contents
        if sameBuffer {
            layer?.setNeedsDisplay()
        }
        CATransaction.commit()
        shownBuffer = pixels
    }

    public func clear() {
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer?.contents = nil
        CATransaction.commit()
        shownBuffer = nil
    }
}

public struct WindowVisibilityObserver: View {
    public let enabled: Bool
    public let onVisibilityChange: @MainActor (Bool) -> Void

    public init(enabled: Bool = true, onVisibilityChange: @escaping @MainActor (Bool) -> Void) {
        self.enabled = enabled
        self.onVisibilityChange = onVisibilityChange
    }

    public var body: some View {
        if enabled {
            WindowVisibilityObserverRepresentable(onVisibilityChange: onVisibilityChange)
        } else {
            Color.clear
        }
    }
}

private struct WindowVisibilityObserverRepresentable: NSViewRepresentable {
    let onVisibilityChange: @MainActor (Bool) -> Void

    func makeNSView(context: Context) -> WindowVisibilityProbeView {
        let view = WindowVisibilityProbeView()
        view.onVisibilityChange = onVisibilityChange
        return view
    }

    func updateNSView(_ nsView: WindowVisibilityProbeView, context: Context) {
        nsView.onVisibilityChange = onVisibilityChange
        nsView.refreshVisibility()
    }

    static func dismantleNSView(_ nsView: WindowVisibilityProbeView, coordinator: ()) {
        nsView.teardown()
    }
}

@MainActor
public final class WindowVisibilityProbeView: VisibilityTrackingView {
    public var onVisibilityChange: (@MainActor (Bool) -> Void)?
    private var lastReportedVisible: Bool?

    public override var isOpaque: Bool { false }

    public override func hitTest(_ point: NSPoint) -> NSView? { nil }

    public override func teardown() {
        guard !isTornDown else { return }
        let wasVisible = lastReportedVisible == true
        let callback = onVisibilityChange
        onVisibilityChange = nil
        super.teardown()
        if wasVisible {
            lastReportedVisible = false
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    callback?(false)
                }
            }
        }
    }

    public override func visibilityDidChange(_ visible: Bool) {
        guard lastReportedVisible != visible else { return }
        lastReportedVisible = visible
        let callback = onVisibilityChange
        DispatchQueue.main.async { [weak self] in
            MainActor.assumeIsolated {
                guard let self else {
                    callback?(visible)
                    return
                }
                guard self.lastReportedVisible == visible else { return }
                (self.onVisibilityChange ?? callback)?(visible)
            }
        }
    }
}
