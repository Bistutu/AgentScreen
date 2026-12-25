import AppKit
import CoreGraphics
import CoreMedia
import CoreVideo
import Dispatch
import DisplayCore
import Foundation
import QuartzCore
import ScreenCaptureKit
import SwiftUI

struct DisplayStreamSinkConfig: Equatable, Sendable {
    let maxEdge: Int?
    let fps: Int
    let showsCursor: Bool

    init(maxEdge: Int?, fps: Int, showsCursor: Bool = false) {
        self.maxEdge = maxEdge
        self.fps = max(1, fps)
        self.showsCursor = showsCursor
    }
}

@MainActor
final class DisplayStream: ObservableObject {
    private(set) var session: DisplaySession
    @Published private(set) var issue: DisplayFailure?
    @Published private(set) var connecting = false
    @Published private(set) var hasFrame = false
    @Published var paused = false {
        didSet {
            if paused != oldValue {
                configure()
                onPausedChanged?()
            }
        }
    }
    var onPausedChanged: (() -> Void)?

    private let frameQueue: DispatchQueue
    private var stream: SCStream?
    private var frames: PreviewFrames?
    private var appliedProfile: CaptureProfile?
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

    init(session: DisplaySession) {
        self.session = session
        self.frameQueue = DispatchQueue(
            label: "app.agentscreen.preview.frames.\(session.displayID)",
            qos: .userInteractive
        )
    }

    func updateSession(_ updated: DisplaySession) {
        let previous = session
        session = updated
        let displayChanged = previous.displayID != updated.displayID
        let sizeChanged = previous.size != updated.size
        let onlineChanged = previous.online != updated.online
        if displayChanged {
            ScreenCapture.invalidateDisplay(previous.displayID)
            ScreenCapture.invalidateDisplay(updated.displayID)
        }
        if displayChanged || sizeChanged || onlineChanged {
            configure(forceRestart: displayChanged)
        }
    }

    func registerSink(id: UUID, surface: PreviewSurface, visible: Bool, config: DisplayStreamSinkConfig) {
        pruneDeadSinks()
        sinks[id] = SinkEntry(surface: surface, visible: visible, config: config)
        if visible, !paused, session.online, let latestBuffer {
            surface.show(latestBuffer)
        } else if !visible {
            surface.clear()
        }
        configure()
    }

    func updateSink(id: UUID, visible: Bool, config: DisplayStreamSinkConfig) {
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

    func unregisterSink(id: UUID) {
        if let removed = sinks.removeValue(forKey: id) {
            removed.surface?.clear()
        }
        pruneDeadSinks()
        configure()
    }

    func requestPermission() {
        if !CGPreflightScreenCaptureAccess() {
            SystemPermissions.requestScreenRecording()
        }
        retry()
    }

    func openScreenRecordingSettings() {
        SystemPermissions.openScreenRecordingSettings()
    }

    func retry() {
        ScreenCapture.invalidateDisplay(session.displayID)
        configure(forceRestart: true)
    }

    func stopImmediately() {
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
    var hasStream: Bool { stream != nil }
    private(set) var streamStarts = 0
    private var streamPhase = "idle"
    var appliedRate: Int? { appliedProfile?.fps }
    var coalescedFrames: Int { frames?.coalescedCount ?? 0 }
    private(set) var presentedCount = 0
    private var samplingTimes: [UInt64]?

    func beginCadenceSample() {
        samplingTimes = []
    }

    func endCadenceSample() -> [UInt64] {
        let times = samplingTimes ?? []
        samplingTimes = nil
        return times
    }

    var presentedSize: PixelSize? {
        latestBuffer.map { PixelSize(width: CVPixelBufferGetWidth($0), height: CVPixelBufferGetHeight($0)) }
    }

    var stateDescription: String {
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
        guard session.online, !paused, !visibleSinks.isEmpty else {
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
        let displayID = desired.displayID
        let width = CGDisplayPixelsWide(displayID)
        let height = CGDisplayPixelsHigh(displayID)
        guard CGDisplayIsActive(displayID) == 1, width > 0, height > 0 else {
            throw DisplayFailure(.offline, "This virtual display went offline.")
        }
        let profile = CaptureProfile(
            sourceWidth: width,
            sourceHeight: height,
            maxEdge: desired.maxEdge,
            fps: desired.fps,
            showsCursor: desired.showsCursor
        )
        if !forceRestart, let stream, let frames {
            guard appliedProfile != profile else { return }
            do {
                try await stream.updateConfiguration(profile.configuration())
                if self.frames === frames {
                    appliedProfile = profile
                    return
                }
            } catch {
                try Task.checkCancellation()
                // Some OS versions can reject a live update while the display reconfigures.
                // Keep the last frame while replacing the stream.
            }
        }
        await stop()
        try Task.checkCancellation()
        try await start(profile, displayID: displayID)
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
            try? await stream.stopCapture()
            self.stream = nil
        }
        #if DEBUG
        streamPhase = "idle"
        #endif
    }

    private func start(_ profile: CaptureProfile, displayID: CGDirectDisplayID) async throws {
        #if DEBUG
        streamPhase = "querying-display"
        #endif
        let source = try await ScreenCapture.source(for: displayID)
        try Task.checkCancellation()
        let filter = SCContentFilter(display: source, excludingWindows: [])
        let output = PreviewFrames()
        output.onFrame = { [weak self, weak output] pixels in
            guard let self, let output, self.frames === output else { return }
            self.deliver(pixels)
        }
        output.onFailure = { [weak self, weak output] failure in
            guard let self, let output, self.frames === output else { return }
            ScreenCapture.invalidateDisplay(self.session.displayID)
            self.discardFrames()
            self.appliedProfile = nil
            self.stream = nil
            self.clearAllBuffers()
            if self.hasFrame { self.hasFrame = false }
            if self.connecting { self.connecting = false }
            self.issue = failure
        }
        let stream = SCStream(filter: filter, configuration: profile.configuration(), delegate: output)
        try stream.addStreamOutput(output, type: .screen, sampleHandlerQueue: frameQueue)
        self.frames = output
        #if DEBUG
        streamPhase = "starting"
        #endif
        do {
            try await stream.startCapture()
        } catch {
            output.invalidate()
            output.onFrame = nil
            output.onFailure = nil
            if self.frames === output { self.frames = nil }
            ScreenCapture.invalidateDisplay(displayID)
            throw error
        }
        if Task.isCancelled {
            output.invalidate()
            output.onFrame = nil
            output.onFailure = nil
            if self.frames === output { self.frames = nil }
            try? await stream.stopCapture()
            throw CancellationError()
        }
        self.stream = stream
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
final class DisplayStreamHub {
    private var streams: [UUID: DisplayStream] = [:]
    var onPausedChanged: (() -> Void)? {
        didSet {
            for stream in streams.values {
                stream.onPausedChanged = onPausedChanged
            }
        }
    }

    func stream(for session: DisplaySession) -> DisplayStream {
        if let existing = streams[session.id] {
            existing.updateSession(session)
            return existing
        }
        let created = DisplayStream(session: session)
        created.onPausedChanged = onPausedChanged
        streams[session.id] = created
        return created
    }

    func existingStream(for id: UUID) -> DisplayStream? {
        streams[id]
    }

    func reconcile(with sessions: [DisplaySession]) {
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

    func retryAll() {
        for stream in streams.values where stream.issue != nil {
            stream.retry()
        }
    }

    func stopAll() {
        for stream in streams.values {
            stream.stopImmediately()
        }
        streams.removeAll()
    }

    #if DEBUG
    var hasAnyActiveStream: Bool {
        streams.values.contains { $0.hasStream }
    }

    var activeStreamCount: Int {
        streams.values.filter { $0.hasStream }.count
    }
    #endif
}

struct LiveDisplaySurfaceView: NSViewRepresentable {
    let stream: DisplayStream
    let config: DisplayStreamSinkConfig
    fileprivate var onAttach: ((PreviewSurface?) -> Void)?

    init(stream: DisplayStream, config: DisplayStreamSinkConfig) {
        self.stream = stream
        self.config = config
        self.onAttach = nil
    }

    fileprivate init(
        stream: DisplayStream,
        config: DisplayStreamSinkConfig,
        onAttach: @escaping (PreviewSurface?) -> Void
    ) {
        self.stream = stream
        self.config = config
        self.onAttach = onAttach
    }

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
class VisibilityTrackingView: NSView {
    private weak var observedWindow: NSWindow?
    private var globalObserversRegistered = false
    private var miniaturizing = false
    private var closing = false
    private var systemSleeping = false
    private(set) var isTornDown = false

    var isEffectivelyVisible: Bool {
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

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        registerGlobalObservers()
    }

    required init?(coder: NSCoder) { nil }

    deinit {
        NotificationCenter.default.removeObserver(self)
        NSWorkspace.shared.notificationCenter.removeObserver(self)
    }

    func visibilityDidChange(_ visible: Bool) { }

    func ensureObserving() {
        isTornDown = false
        registerGlobalObservers()
        if let window, observedWindow !== window {
            attachWindowObservers(to: window)
        }
    }

    func markMiniaturizing(_ value: Bool) {
        guard !isTornDown else { return }
        miniaturizing = value
        refreshVisibility()
    }

    func refreshVisibility() {
        guard !isTornDown else { return }
        if let window, observedWindow !== window {
            attachWindowObservers(to: window)
        }
        visibilityDidChange(isEffectivelyVisible)
    }

    func teardown() {
        guard !isTornDown else { return }
        isTornDown = true
        detachWindowObservers()
        unregisterGlobalObservers()
    }

    override func viewWillMove(toWindow newWindow: NSWindow?) {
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

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        guard !isTornDown else { return }
        if let window {
            miniaturizing = false
            closing = false
            attachWindowObservers(to: window)
        }
        refreshVisibility()
    }

    override func viewDidHide() {
        super.viewDidHide()
        refreshVisibility()
    }

    override func viewDidUnhide() {
        super.viewDidUnhide()
        refreshVisibility()
    }

    override func layout() {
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
final class PreviewSurface: VisibilityTrackingView {
    private let sinkID = UUID()
    private weak var boundStream: DisplayStream?
    private var config: DisplayStreamSinkConfig?
    private var shownBuffer: CVPixelBuffer?
    private var lastReportedVisible = false

    var hasFrame: Bool { shownBuffer != nil }

    init() {
        super.init(frame: .zero)
        wantsLayer = true
        layer?.contentsGravity = .resizeAspect
    }

    required init?(coder: NSCoder) { nil }

    override func hitTest(_ point: NSPoint) -> NSView? { nil }

    override func makeBackingLayer() -> CALayer {
        let layer = super.makeBackingLayer()
        layer.contentsGravity = .resizeAspect
        return layer
    }

    func bind(stream: DisplayStream, config: DisplayStreamSinkConfig) {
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

    func updateConfig(_ config: DisplayStreamSinkConfig) {
        guard !isTornDown else { return }
        let visible = isEffectivelyVisible
        guard self.config != config || lastReportedVisible != visible else { return }
        self.config = config
        lastReportedVisible = visible
        boundStream?.updateSink(id: sinkID, visible: visible, config: config)
    }

    override func teardown() {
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

    override func visibilityDidChange(_ visible: Bool) {
        guard visible != lastReportedVisible else { return }
        lastReportedVisible = visible
        guard let stream = boundStream, let config else {
            if !visible { clear() }
            return
        }
        stream.updateSink(id: sinkID, visible: visible, config: config)
    }

    func show(_ pixels: CVPixelBuffer) {
        guard let surface = CVPixelBufferGetIOSurface(pixels)?.takeUnretainedValue() else { return }
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer?.contentsGravity = .resizeAspect
        layer?.contents = surface as AnyObject
        CATransaction.commit()
        shownBuffer = pixels
    }

    func clear() {
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer?.contents = nil
        CATransaction.commit()
        shownBuffer = nil
    }
}

struct WindowVisibilityObserver: NSViewRepresentable {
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
final class WindowVisibilityProbeView: VisibilityTrackingView {
    var onVisibilityChange: (@MainActor (Bool) -> Void)?
    private var lastReportedVisible: Bool?

    override var isOpaque: Bool { false }

    override func hitTest(_ point: NSPoint) -> NSView? { nil }

    override func teardown() {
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

    override func visibilityDidChange(_ visible: Bool) {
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

@MainActor
final class PreviewWindows: ObservableObject {
    private let hub: DisplayStreamHub
    private var windows: [UUID: PreviewController] = [:]
    @Published private(set) var openSessionIDs: Set<UUID> = []

    init(hub: DisplayStreamHub) {
        self.hub = hub
    }

    convenience init() {
        self.init(hub: DisplayStreamHub())
    }

    var hasVisibleWindow: Bool {
        windows.values.contains { controller in
            guard let window = controller.window else { return false }
            return window.isVisible
                && !window.isMiniaturized
                && !NSApp.isHidden
                && window.occlusionState.contains(.visible)
        }
    }

    func open(
        _ session: DisplaySession,
        onScreenshotSave: (() -> Void)? = nil,
        onScreenshotCopy: (() -> Void)? = nil,
        onFocusMain: (() -> Void)? = nil
    ) {
        if let existing = windows[session.id] {
            existing.updateSession(session)
            existing.updateActions(
                onScreenshotSave: onScreenshotSave,
                onScreenshotCopy: onScreenshotCopy,
                onFocusMain: onFocusMain
            )
            if existing.window?.isMiniaturized == true {
                existing.window?.deminiaturize(nil)
            }
            existing.window?.makeKeyAndOrderFront(nil)
            return
        }
        let controller = PreviewController(
            session: session,
            hub: hub,
            onScreenshotSave: onScreenshotSave,
            onScreenshotCopy: onScreenshotCopy,
            onFocusMain: onFocusMain
        ) { [weak self] in
            guard let self else { return }
            self.windows.removeValue(forKey: session.id)
            self.openSessionIDs.remove(session.id)
        }
        windows[session.id] = controller
        openSessionIDs.insert(session.id)
        controller.open()
    }

    func isOpen(_ id: UUID) -> Bool {
        openSessionIDs.contains(id)
    }

    func close(_ id: UUID) {
        windows[id]?.window?.close()
    }

    func closeAll() {
        for controller in Array(windows.values) {
            controller.window?.close()
        }
    }

    func reconcile(with sessions: [DisplaySession]) {
        let onlineByID = Dictionary(uniqueKeysWithValues: sessions.filter(\.online).map { ($0.id, $0) })
        for (id, controller) in Array(windows) {
            if let updated = onlineByID[id] {
                controller.updateSession(updated)
            } else {
                controller.window?.close()
            }
        }
    }
}

@MainActor
final class PreviewController: NSObject, ObservableObject, NSWindowDelegate {
    @Published private(set) var session: DisplaySession
    let stream: DisplayStream
    private let ownedHub: DisplayStreamHub?
    private let onClose: () -> Void
    private(set) var onScreenshotSave: (() -> Void)?
    private(set) var onScreenshotCopy: (() -> Void)?
    private(set) var onFocusMain: (() -> Void)?
    private(set) var window: NSWindow?
    private weak var previewSurface: PreviewSurface?

    @Published var fps = 30 {
        didSet {
            if fps != oldValue {
                syncSinkConfig()
            }
        }
    }
    @Published var nativeSize = false {
        didSet {
            if nativeSize != oldValue {
                syncSinkConfig()
            }
        }
    }
    @Published var showsCursor = false {
        didSet {
            if showsCursor != oldValue {
                syncSinkConfig()
            }
        }
    }
    @Published var floating = false {
        didSet {
            window?.level = floating ? .floating : .normal
        }
    }

    var issue: DisplayFailure? { stream.issue }
    var connecting: Bool { stream.connecting }

    var sinkConfig: DisplayStreamSinkConfig {
        DisplayStreamSinkConfig(
            maxEdge: nativeSize ? nil : 1600,
            fps: fps,
            showsCursor: showsCursor
        )
    }

    init(
        session: DisplaySession,
        hub: DisplayStreamHub? = nil,
        onScreenshotSave: (() -> Void)? = nil,
        onScreenshotCopy: (() -> Void)? = nil,
        onFocusMain: (() -> Void)? = nil,
        onClose: @escaping () -> Void
    ) {
        self.session = session
        if let hub {
            self.ownedHub = nil
            self.stream = hub.stream(for: session)
        } else {
            let privateHub = DisplayStreamHub()
            self.ownedHub = privateHub
            self.stream = privateHub.stream(for: session)
        }
        self.onScreenshotSave = onScreenshotSave
        self.onScreenshotCopy = onScreenshotCopy
        self.onFocusMain = onFocusMain
        self.onClose = onClose
        super.init()
    }

    func updateSession(_ updated: DisplaySession) {
        session = updated
        stream.updateSession(updated)
        if window?.title != updated.name {
            window?.title = updated.name
        }
    }

    func updateActions(
        onScreenshotSave: (() -> Void)?,
        onScreenshotCopy: (() -> Void)?,
        onFocusMain: (() -> Void)?
    ) {
        self.onScreenshotSave = onScreenshotSave
        self.onScreenshotCopy = onScreenshotCopy
        self.onFocusMain = onFocusMain
    }

    func open(in screen: NSScreen? = nil, activate: Bool = true) {
        if let window {
            if window.isMiniaturized {
                window.deminiaturize(nil)
            }
            if activate { window.makeKeyAndOrderFront(nil) } else { window.orderFrontRegardless() }
            previewSurface?.refreshVisibility()
            return
        }
        let fitted = session.size.fittedWindowSize(minWidth: 380)
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: fitted.width, height: fitted.height),
            styleMask: [.titled, .closable, .miniaturizable, .resizable],
            backing: .buffered,
            defer: false
        )
        window.title = session.name
        window.minSize = NSSize(width: 380, height: 280)
        window.appearance = NSAppearance(named: .darkAqua)
        window.isReleasedWhenClosed = false
        window.level = floating ? .floating : .normal
        window.contentView = NSHostingView(rootView: PreviewView(controller: self, stream: stream))
        window.delegate = self
        if let screen {
            let area = screen.visibleFrame
            window.setFrameOrigin(NSPoint(x: area.midX - window.frame.width / 2, y: area.midY - window.frame.height / 2))
        } else {
            window.center()
        }
        self.window = window
        if activate { window.makeKeyAndOrderFront(nil) } else { window.orderFrontRegardless() }
        window.contentView?.layoutSubtreeIfNeeded()
        previewSurface?.refreshVisibility()
        DispatchQueue.main.async { [weak self] in
            MainActor.assumeIsolated {
                self?.previewSurface?.refreshVisibility()
            }
        }
    }

    func windowDidChangeOcclusionState(_ notification: Notification) {
        previewSurface?.refreshVisibility()
    }

    func windowWillMiniaturize(_ notification: Notification) {
        previewSurface?.markMiniaturizing(true)
    }

    func windowDidMiniaturize(_ notification: Notification) {
        previewSurface?.markMiniaturizing(false)
    }

    func windowDidDeminiaturize(_ notification: Notification) {
        previewSurface?.markMiniaturizing(false)
    }

    func windowWillClose(_ notification: Notification) {
        let hadSurface = previewSurface != nil
        previewSurface?.teardown()
        previewSurface = nil
        if !hadSurface {
            ownedHub?.stopAll()
        }
        window?.delegate = nil
        window?.contentView = nil
        window = nil
        onClose()
    }

    func requestPermission() {
        stream.requestPermission()
    }

    func openScreenRecordingSettings() {
        stream.openScreenRecordingSettings()
    }

    func retry() {
        stream.retry()
    }

    fileprivate func attachSurface(_ surface: PreviewSurface?) {
        previewSurface = surface
    }

    private func syncSinkConfig() {
        previewSurface?.updateConfig(sinkConfig)
    }

    #if DEBUG
    var hasStream: Bool { stream.hasStream }
    var streamStarts: Int { stream.streamStarts }
    var appliedRate: Int? { stream.appliedRate }
    var coalescedFrames: Int { stream.coalescedFrames }
    func beginCadenceSample() { stream.beginCadenceSample() }
    func endCadenceSample() -> [UInt64] { stream.endCadenceSample() }
    var stateDescription: String {
        "shown=\(window?.isVisible ?? false) occlusion=\(window?.occlusionState.rawValue ?? 0) " +
            stream.stateDescription
    }
    var presentedCount: Int { stream.presentedCount }
    var presentedSize: PixelSize? { stream.presentedSize }
    #endif
}

private struct CaptureProfile: Equatable {
    let width: Int
    let height: Int
    let fps: Int
    let showsCursor: Bool

    init(sourceWidth: Int, sourceHeight: Int, maxEdge: Int?, fps: Int, showsCursor: Bool) {
        let size = DisplayUXMath.captureDimensions(
            sourceWidth: sourceWidth,
            sourceHeight: sourceHeight,
            maxEdge: maxEdge
        )
        self.width = size.width
        self.height = size.height
        self.fps = max(1, fps)
        self.showsCursor = showsCursor
    }

    func configuration() -> SCStreamConfiguration {
        let settings = SCStreamConfiguration()
        settings.width = width
        settings.height = height
        settings.pixelFormat = kCVPixelFormatType_32BGRA
        settings.colorSpaceName = CGColorSpace.sRGB
        settings.minimumFrameInterval = CMTime(value: 1, timescale: Int32(fps))
        settings.queueDepth = 4
        settings.showsCursor = showsCursor
        return settings
    }
}

private struct PreviewView: View {
    @ObservedObject var controller: PreviewController
    @ObservedObject var stream: DisplayStream
    @State private var showSettings = false
    @State private var hoveringPin = false
    @State private var hoveringScreenshot = false
    @State private var hoveringSettings = false
    @State private var hoveringStudio = false

    var body: some View {
        VStack(spacing: 0) {
            topBar
            Rectangle().fill(Palette.line.opacity(0.70)).frame(height: 1)
            ZStack {
                Palette.canvas
                LiveDisplaySurfaceView(stream: stream, config: controller.sinkConfig) { surface in
                    controller.attachSurface(surface)
                }
                .accessibilityLabel(ui("Live virtual display"))
                if let issue = stream.issue {
                    issueOverlay(issue)
                } else if stream.paused {
                    pausedOverlay
                } else if stream.connecting && !stream.hasFrame {
                    ProgressView().controlSize(.small)
                }
            }
            .contextMenu {
                contextMenuContent
            }
        }
        .foregroundStyle(Palette.text)
        .tint(Palette.mint)
    }

    private var statusDotColor: Color {
        if !controller.session.online { return Palette.warning }
        if stream.paused { return Palette.dim }
        return Palette.mint
    }

    private var topBar: some View {
        HStack(spacing: 8) {
            HStack(spacing: 7) {
                Circle()
                    .fill(statusDotColor)
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                Text(controller.session.size.label)
                    .font(.system(size: 12, weight: .medium, design: .monospaced))
                    .foregroundStyle(Palette.dim)
                    .lineLimit(1)
                if stream.hasFrame && !stream.paused && stream.issue == nil {
                    Text(ui("Live"))
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(Palette.mint)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Palette.mint.opacity(0.14), in: Capsule())
                } else if stream.paused {
                    Text(ui("Paused"))
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(Palette.dim)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Palette.line.opacity(0.6), in: Capsule())
                }
            }

            Spacer(minLength: 8)

            HStack(spacing: 6) {
                Button {
                    controller.floating.toggle()
                } label: {
                    Image(systemName: controller.floating ? "pin.fill" : "pin")
                        .font(.system(size: 11, weight: .medium))
                        .frame(width: 26, height: 24)
                        .foregroundStyle(controller.floating ? Palette.canvas : Palette.text)
                        .background(
                            RoundedRectangle(cornerRadius: 6)
                                .fill(controller.floating ? Palette.mint : (hoveringPin ? Palette.elevated : Color.clear))
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: 6)
                                .strokeBorder(
                                    controller.floating
                                        ? Palette.mint
                                        : (hoveringPin ? Palette.dim.opacity(0.55) : Palette.line),
                                    lineWidth: 1
                                )
                        )
                }
                .buttonStyle(.plain)
                .onHover { hoveringPin = $0 }
                .help(ui("Keep on top"))
                .accessibilityLabel(ui("Keep on top"))

                screenshotControl

                Button {
                    showSettings.toggle()
                } label: {
                    HStack(spacing: 5) {
                        Image(systemName: "slider.horizontal.3")
                            .font(.system(size: 11, weight: .medium))
                        Text(verbatim: "\(controller.fps) FPS")
                            .font(.system(size: 11, weight: .medium, design: .monospaced))
                    }
                    .padding(.horizontal, 8)
                    .frame(height: 24)
                    .background(
                        showSettings
                            ? Palette.line.opacity(0.6)
                            : (hoveringSettings ? Palette.elevated : Color.clear),
                        in: RoundedRectangle(cornerRadius: 6)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 6)
                            .strokeBorder(
                                (showSettings || hoveringSettings) ? Palette.dim.opacity(0.55) : Palette.line,
                                lineWidth: 1
                            )
                    )
                }
                .buttonStyle(.plain)
                .onHover { hoveringSettings = $0 }
                .help(ui("Stream settings"))
                .accessibilityLabel(ui("Stream settings"))
                .popover(isPresented: $showSettings, arrowEdge: .bottom) {
                    streamSettingsPopover
                }

                if let onFocusMain = controller.onFocusMain {
                    Button {
                        onFocusMain()
                    } label: {
                        Image(systemName: "pip.exit")
                            .font(.system(size: 11, weight: .medium))
                            .frame(width: 26, height: 24)
                            .background(
                                hoveringStudio ? Palette.elevated : Color.clear,
                                in: RoundedRectangle(cornerRadius: 6)
                            )
                            .overlay(
                                RoundedRectangle(cornerRadius: 6)
                                    .strokeBorder(hoveringStudio ? Palette.dim.opacity(0.55) : Palette.line, lineWidth: 1)
                            )
                    }
                    .buttonStyle(.plain)
                    .onHover { hoveringStudio = $0 }
                    .help(ui("Show in Studio"))
                    .accessibilityLabel(ui("Show in Studio"))
                }
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 40)
        .background(Palette.panel)
    }

    @ViewBuilder
    private var screenshotControl: some View {
        let iconBackground = hoveringScreenshot && controller.session.online ? Palette.elevated : Color.clear
        let iconBorder = hoveringScreenshot && controller.session.online ? Palette.dim.opacity(0.55) : Palette.line
        if controller.onScreenshotSave != nil && controller.onScreenshotCopy != nil {
            Menu {
                if let save = controller.onScreenshotSave {
                    Button {
                        save()
                    } label: {
                        Label(ui("Save screenshot…"), systemImage: "square.and.arrow.down")
                    }
                }
                if let copy = controller.onScreenshotCopy {
                    Button {
                        copy()
                    } label: {
                        Label(ui("Copy screenshot"), systemImage: "doc.on.clipboard")
                    }
                }
            } label: {
                Image(systemName: "camera")
                    .font(.system(size: 11, weight: .medium))
                    .frame(width: 26, height: 24)
                    .background(iconBackground, in: RoundedRectangle(cornerRadius: 6))
                    .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(iconBorder, lineWidth: 1))
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .fixedSize()
            .onHover { hoveringScreenshot = $0 }
            .disabled(!controller.session.online)
            .help(ui("Screenshot"))
            .accessibilityLabel(ui("Screenshot"))
        } else if let save = controller.onScreenshotSave {
            Button {
                save()
            } label: {
                Image(systemName: "camera")
                    .font(.system(size: 11, weight: .medium))
                    .frame(width: 26, height: 24)
                    .background(iconBackground, in: RoundedRectangle(cornerRadius: 6))
                    .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(iconBorder, lineWidth: 1))
            }
            .buttonStyle(.plain)
            .onHover { hoveringScreenshot = $0 }
            .disabled(!controller.session.online)
            .help(ui("Save screenshot…"))
            .accessibilityLabel(ui("Save screenshot…"))
        } else if let copy = controller.onScreenshotCopy {
            Button {
                copy()
            } label: {
                Image(systemName: "camera")
                    .font(.system(size: 11, weight: .medium))
                    .frame(width: 26, height: 24)
                    .background(iconBackground, in: RoundedRectangle(cornerRadius: 6))
                    .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(iconBorder, lineWidth: 1))
            }
            .buttonStyle(.plain)
            .onHover { hoveringScreenshot = $0 }
            .disabled(!controller.session.online)
            .help(ui("Copy screenshot"))
            .accessibilityLabel(ui("Copy screenshot"))
        }
    }

    private var streamSettingsPopover: some View {
        VStack(alignment: .leading, spacing: 12) {
            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Frame rate"))
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Palette.dim)
                Picker(ui("Frame rate"), selection: $controller.fps) {
                    Text(verbatim: "15").tag(15)
                    Text(verbatim: "30").tag(30)
                    Text(verbatim: "60").tag(60)
                }
                .labelsHidden()
                .pickerStyle(.segmented)
                .frame(width: 170)
                .accessibilityLabel(ui("Preview frame rate"))
            }
            Toggle(ui("Native resolution"), isOn: $controller.nativeSize)
                .toggleStyle(.checkbox)
                .font(.system(size: 12))
            Toggle(ui("Show cursor"), isOn: $controller.showsCursor)
                .toggleStyle(.checkbox)
                .font(.system(size: 12))
            Divider()
            Button {
                stream.paused.toggle()
            } label: {
                Label(
                    stream.paused ? ui("Resume") : ui("Pause"),
                    systemImage: stream.paused ? "play.fill" : "pause.fill"
                )
                .frame(maxWidth: .infinity)
            }
            .buttonStyle(OutlineButton())
        }
        .padding(14)
        .frame(width: 210)
        .background(Palette.panel)
        .foregroundStyle(Palette.text)
        .tint(Palette.mint)
    }

    @ViewBuilder
    private var contextMenuContent: some View {
        Button {
            controller.floating.toggle()
        } label: {
            Label(ui("Keep on top"), systemImage: controller.floating ? "pin.fill" : "pin")
        }
        Button {
            stream.paused.toggle()
        } label: {
            Label(
                stream.paused ? ui("Resume") : ui("Pause"),
                systemImage: stream.paused ? "play.fill" : "pause.fill"
            )
        }
        Divider()
        if let save = controller.onScreenshotSave {
            Button(ui("Save screenshot…")) { save() }
                .disabled(!controller.session.online)
        }
        if let copy = controller.onScreenshotCopy {
            Button(ui("Copy screenshot")) { copy() }
                .disabled(!controller.session.online)
        }
        if let onFocusMain = controller.onFocusMain {
            Divider()
            Button(ui("Show in Studio")) { onFocusMain() }
        }
    }

    private func issueOverlay(_ issue: DisplayFailure) -> some View {
        VStack(spacing: 12) {
            Image(systemName: issue.code == .recordingPermission ? "lock.shield" : "exclamationmark.triangle")
                .font(.system(size: 22, weight: .light))
                .foregroundStyle(issue.code == .recordingPermission ? Palette.mint : Palette.warning)
                .accessibilityHidden(true)
            Text(issue.localizedDescription)
                .font(.system(size: 13))
                .multilineTextAlignment(.center)
                .foregroundStyle(Palette.dim)
            if issue.code == .recordingPermission {
                HStack(spacing: 8) {
                    Button(ui("Allow screen recording")) { controller.requestPermission() }
                        .buttonStyle(FilledButton())
                    Button(ui("Open System Settings")) { controller.openScreenRecordingSettings() }
                        .buttonStyle(OutlineButton())
                }
                Button(ui("Try again")) { controller.retry() }
                    .buttonStyle(OutlineButton())
                Text(ui("You may need to quit and reopen AgentScreen after enabling access."))
                    .font(.system(size: 11))
                    .multilineTextAlignment(.center)
                    .foregroundStyle(Palette.dim.opacity(0.85))
            } else {
                Button(ui("Try again")) { controller.retry() }
                    .buttonStyle(OutlineButton())
            }
        }
        .padding(20)
        .frame(maxWidth: 340)
        .background(RoundedRectangle(cornerRadius: 12).fill(Palette.panel.opacity(0.95)))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Palette.line, lineWidth: 1))
        .padding(20)
    }

    private var pausedOverlay: some View {
        VStack(spacing: 12) {
            Image(systemName: "pause.fill")
                .font(.system(size: 20, weight: .medium))
                .foregroundStyle(Palette.dim)
                .accessibilityHidden(true)
            Text(ui("Paused"))
                .font(.system(size: 14, weight: .semibold))
            Button(ui("Resume")) { stream.paused = false }
                .buttonStyle(FilledButton())
        }
        .padding(20)
        .background(RoundedRectangle(cornerRadius: 12).fill(Palette.panel.opacity(0.94)))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Palette.line, lineWidth: 1))
    }
}

private final class PreviewFrames: NSObject, SCStreamOutput, SCStreamDelegate, @unchecked Sendable {
    @MainActor var onFrame: ((CVPixelBuffer) -> Void)?
    @MainActor var onFailure: ((DisplayFailure) -> Void)?
    private let lock = NSLock()
    private var active = true
    private var newest: CVPixelBuffer?
    private let deliverySource: DispatchSourceUserDataOr
    #if DEBUG
    private var received = 0
    private var coalesced = 0
    var receivedCount: Int { lock.withLock { received } }
    var coalescedCount: Int { lock.withLock { coalesced } }
    #endif

    override init() {
        let source = DispatchSource.makeUserDataOrSource(queue: .main)
        self.deliverySource = source
        super.init()
        source.setEventHandler { [weak self] in
            MainActor.assumeIsolated {
                guard let self else { return }
                self.deliver()
            }
        }
        source.resume()
    }

    deinit {
        if !deliverySource.isCancelled {
            deliverySource.cancel()
        }
    }

    func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        guard type == .screen, let pixels = sampleBuffer.imageBuffer,
              let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false)
                as? [[SCStreamFrameInfo: Any]],
              let status = attachments.first?[.status] as? Int, status == SCFrameStatus.complete.rawValue else { return }
        lock.lock()
        guard active else { lock.unlock(); return }
        #if DEBUG
        received += 1
        if newest != nil { coalesced += 1 }
        #endif
        newest = pixels
        deliverySource.or(data: 1)
        lock.unlock()
    }

    func stream(_ stream: SCStream, didStopWithError error: Error) {
        let failure = DisplayFailure(.captureFailed, error.localizedDescription)
        DispatchQueue.main.async { [weak self] in
            MainActor.assumeIsolated {
                guard let self else { return }
                self.onFailure?(failure)
            }
        }
    }

    func invalidate() {
        lock.lock()
        let wasActive = active
        active = false
        newest = nil
        lock.unlock()
        if wasActive {
            deliverySource.cancel()
        }
    }

    @MainActor private func deliver() {
        lock.lock()
        guard active, let pixels = newest else {
            newest = nil
            lock.unlock()
            return
        }
        newest = nil
        lock.unlock()
        onFrame?(pixels)
    }
}
