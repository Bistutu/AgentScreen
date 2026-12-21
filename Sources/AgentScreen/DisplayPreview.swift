import AppKit
import CoreMedia
import CoreVideo
import Dispatch
import DisplayCore
import Foundation
import QuartzCore
import ScreenCaptureKit
import SwiftUI

@MainActor
final class PreviewWindows {
    private var windows: [UUID: PreviewController] = [:]

    func open(_ session: DisplaySession) {
        if let existing = windows[session.id] {
            existing.window?.makeKeyAndOrderFront(nil)
            return
        }
        let controller = PreviewController(session: session) { [weak self] in
            self?.windows.removeValue(forKey: session.id)
        }
        windows[session.id] = controller
        controller.open()
    }

    func reconcile(with sessions: [DisplaySession]) {
        let online = sessions.filter(\.online)
        for (id, controller) in Array(windows) {
            if !online.contains(where: { $0.id == id }) { controller.window?.close() }
        }
    }
}

@MainActor
final class PreviewController: NSObject, ObservableObject, NSWindowDelegate {
    let session: DisplaySession
    private let onClose: () -> Void
    private(set) var window: NSWindow?
    private let frameQueue = DispatchQueue(label: "app.agentscreen.preview.frames", qos: .userInteractive)
    private var stream: SCStream?
    private var frames: PreviewFrames?
    private var appliedProfile: CaptureProfile?
    private var job: Task<Void, Never>?
    private var appObservers: [Any] = []
    private var visible = false
    @Published private(set) var issue: DisplayFailure?
    @Published private(set) var connecting = false
    @Published var fps = 30 {
        didSet { if fps != oldValue { configure() } }
    }
    @Published var nativeSize = false {
        didSet { if nativeSize != oldValue { configure() } }
    }

    fileprivate weak var surface: PreviewSurface? {
        didSet { frames?.surface = surface }
    }

    init(session: DisplaySession, onClose: @escaping () -> Void) {
        self.session = session
        self.onClose = onClose
    }

    func open(in screen: NSScreen? = nil, activate: Bool = true) {
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 760, height: 490),
            styleMask: [.titled, .closable, .miniaturizable, .resizable],
            backing: .buffered, defer: false
        )
        window.title = session.name
        window.minSize = NSSize(width: 420, height: 305)
        window.appearance = NSAppearance(named: .darkAqua)
        window.isReleasedWhenClosed = false
        window.contentView = NSHostingView(rootView: PreviewView(controller: self))
        window.delegate = self
        if let screen {
            let area = screen.visibleFrame
            window.setFrameOrigin(NSPoint(x: area.midX - window.frame.width / 2, y: area.midY - window.frame.height / 2))
        } else {
            window.center()
        }
        self.window = window
        for event in [NSApplication.didHideNotification, NSApplication.didUnhideNotification] {
            appObservers.append(NotificationCenter.default.addObserver(forName: event, object: nil, queue: .main) {
                [weak self] _ in
                Task { @MainActor in self?.updateVisibility() }
            })
        }
        if activate { window.makeKeyAndOrderFront(nil) } else { window.orderFrontRegardless() }
        updateVisibility()
    }

    func windowDidChangeOcclusionState(_ notification: Notification) { updateVisibility() }
    func windowWillMiniaturize(_ notification: Notification) {
        if visible { visible = false; configure() }
    }
    func windowDidMiniaturize(_ notification: Notification) { updateVisibility() }
    func windowDidDeminiaturize(_ notification: Notification) { updateVisibility() }

    func windowWillClose(_ notification: Notification) {
        visible = false
        configure()
        for token in appObservers { NotificationCenter.default.removeObserver(token) }
        appObservers.removeAll()
        window?.contentView = nil
        window = nil
        onClose()
    }

    func requestPermission() {
        _ = CGRequestScreenCaptureAccess()
        configure()
    }

    func retry() { configure() }

    #if DEBUG
    var hasStream: Bool { stream != nil }
    private(set) var streamStarts = 0
    private var streamPhase = "idle"
    var appliedRate: Int? { appliedProfile?.fps }
    var coalescedFrames: Int { frames?.coalescedCount ?? 0 }
    func beginCadenceSample() { surface?.samplingTimes = [] }
    func endCadenceSample() -> [UInt64] {
        let times = surface?.samplingTimes ?? []
        surface?.samplingTimes = nil
        return times
    }
    var stateDescription: String {
        "shown=\(window?.isVisible ?? false) occlusion=\(window?.occlusionState.rawValue ?? 0) " +
        "captureWanted=\(visible) active=\(hasStream) starting=\(connecting) issue=\(issue?.message ?? "-") " +
        "phase=\(streamPhase) received=\(frames?.receivedCount ?? 0) presented=\(presentedCount)"
    }
    var presentedCount: Int { surface?.presentedCount ?? 0 }
    var presentedSize: PixelSize? { surface?.presentedSize }
    #endif

    private func updateVisibility() {
        let nowVisible = window.map {
            $0.isVisible && !$0.isMiniaturized && !NSApp.isHidden && $0.occlusionState.contains(.visible)
        } ?? false
        guard nowVisible != visible else { return }
        visible = nowVisible
        configure()
    }

    private func configure() {
        let previous = job
        previous?.cancel()
        let shouldStart = visible
        if !shouldStart {
            discardFrames()
            surface?.clear()
        }
        issue = nil
        connecting = shouldStart && presentedFrameMissing
        job = Task {
            await previous?.value
            guard !Task.isCancelled else { return }
            guard shouldStart else {
                await stop()
                return
            }
            do {
                try await applyCaptureProfile()
            } catch is CancellationError {
                return
            } catch {
                guard !Task.isCancelled else { return }
                await stop()
                guard !Task.isCancelled else { return }
                surface?.clear()
                issue = error as? DisplayFailure ?? DisplayFailure(.captureFailed, error.localizedDescription)
            }
            if !Task.isCancelled { connecting = false }
        }
    }

    private var presentedFrameMissing: Bool { surface?.hasFrame != true }

    private func applyCaptureProfile() async throws {
        let width = CGDisplayPixelsWide(session.displayID)
        let height = CGDisplayPixelsHigh(session.displayID)
        guard CGDisplayIsActive(session.displayID) == 1, width > 0, height > 0 else {
            throw DisplayFailure(.offline, "The display went offline.")
        }
        let profile = CaptureProfile(width: width, height: height, fps: fps, nativeSize: nativeSize)
        if let stream, let frames {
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
        try await start(profile)
    }

    private func discardFrames() {
        frames?.invalidate()
        frames?.surface = nil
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

    private func start(_ profile: CaptureProfile) async throws {
        #if DEBUG
        streamPhase = "querying-display"
        #endif
        let source = try await ScreenCapture.source(for: session.displayID)
        try Task.checkCancellation()
        let filter = SCContentFilter(display: source, excludingWindows: [])
        let output = PreviewFrames()
        output.surface = surface
        output.onFailure = { [weak self, weak output] failure in
            guard let self, let output, self.frames === output else { return }
            ScreenCapture.invalidateDisplay(self.session.displayID)
            self.discardFrames()
            self.appliedProfile = nil
            self.stream = nil
            self.surface?.clear()
            self.issue = failure
            self.connecting = false
        }
        let stream = SCStream(filter: filter, configuration: profile.configuration(), delegate: output)
        try stream.addStreamOutput(output, type: .screen, sampleHandlerQueue: frameQueue)
        #if DEBUG
        streamPhase = "starting"
        #endif
        do {
            try await stream.startCapture()
        } catch {
            output.invalidate()
            output.surface = nil
            output.onFailure = nil
            ScreenCapture.invalidateDisplay(session.displayID)
            throw error
        }
        if Task.isCancelled {
            output.invalidate()
            output.surface = nil
            output.onFailure = nil
            try? await stream.stopCapture()
            throw CancellationError()
        }
        self.frames = output
        self.stream = stream
        appliedProfile = profile
        #if DEBUG
        streamPhase = "running"
        streamStarts += 1
        #endif
    }
}

private struct CaptureProfile: Equatable {
    let width: Int
    let height: Int
    let fps: Int

    init(width: Int, height: Int, fps: Int, nativeSize: Bool) {
        let longestEdge = max(width, height)
        if nativeSize || longestEdge <= 1600 {
            self.width = width
            self.height = height
        } else {
            // Keep both scaled axes even and cap the preview at 1600 pixels.
            self.width = max(2, width * 800 / longestEdge * 2)
            self.height = max(2, height * 800 / longestEdge * 2)
        }
        self.fps = fps
    }

    func configuration() -> SCStreamConfiguration {
        let settings = SCStreamConfiguration()
        settings.width = width
        settings.height = height
        settings.pixelFormat = kCVPixelFormatType_32BGRA
        settings.colorSpaceName = CGColorSpace.sRGB
        settings.minimumFrameInterval = CMTime(value: 1, timescale: Int32(fps))
        settings.queueDepth = 2
        settings.showsCursor = false
        return settings
    }
}

private struct PreviewView: View {
    @ObservedObject var controller: PreviewController

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 14) {
                Text("\(controller.session.size.width) × \(controller.session.size.height)")
                    .font(.system(size: 12, weight: .medium, design: .monospaced))
                    .foregroundStyle(Palette.dim)
                Spacer()
                Toggle(ui("Native resolution"), isOn: $controller.nativeSize).toggleStyle(.checkbox)
                Picker("FPS", selection: $controller.fps) {
                    Text("15 FPS").tag(15)
                    Text("30 FPS").tag(30)
                    Text("60 FPS").tag(60)
                }
                .labelsHidden()
                .pickerStyle(.segmented)
                .frame(width: 190)
                .accessibilityLabel(ui("Preview frame rate"))
            }
            .padding(.horizontal, 16).padding(.vertical, 10)
            .background(Palette.panel)
            ZStack {
                Palette.canvas
                SurfaceView(controller: controller)
                    .accessibilityLabel(ui("Live virtual display"))
                if let issue = controller.issue {
                    VStack(spacing: 14) {
                        Text(issue.localizedDescription)
                            .multilineTextAlignment(.center).foregroundStyle(Palette.dim)
                        if issue.code == .recordingPermission {
                            Button(ui("Allow screen recording")) { controller.requestPermission() }
                                .buttonStyle(FilledButton())
                        }
                        Button(ui("Try again")) { controller.retry() }.buttonStyle(OutlineButton())
                    }.padding(24)
                } else if controller.connecting {
                    ProgressView().controlSize(.small)
                }
            }
        }
        .foregroundStyle(Palette.text)
        .tint(Palette.mint)
    }
}

private struct SurfaceView: NSViewRepresentable {
    let controller: PreviewController

    func makeNSView(context: Context) -> PreviewSurface {
        let surface = PreviewSurface()
        controller.surface = surface
        return surface
    }

    func updateNSView(_ view: PreviewSurface, context: Context) { }
}

private final class PreviewSurface: NSView {
    private var shownBuffer: CVPixelBuffer?
    var hasFrame: Bool { shownBuffer != nil }
    #if DEBUG
    private(set) var presentedCount = 0
    var samplingTimes: [UInt64]?
    var presentedSize: PixelSize? {
        shownBuffer.map { PixelSize(width: CVPixelBufferGetWidth($0), height: CVPixelBufferGetHeight($0)) }
    }
    #endif

    init() {
        super.init(frame: .zero)
        wantsLayer = true
        layer?.contentsGravity = .resizeAspect
    }

    required init?(coder: NSCoder) { nil }

    func show(_ pixels: CVPixelBuffer) {
        guard let surface = CVPixelBufferGetIOSurface(pixels)?.takeUnretainedValue() else { return }
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer?.contents = surface as AnyObject
        CATransaction.commit()
        shownBuffer = pixels
        #if DEBUG
        presentedCount += 1
        samplingTimes?.append(DispatchTime.now().uptimeNanoseconds)
        #endif
    }

    func clear() {
        layer?.contents = nil
        shownBuffer = nil
    }
}

private final class PreviewFrames: NSObject, SCStreamOutput, SCStreamDelegate, @unchecked Sendable {
    @MainActor weak var surface: PreviewSurface?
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
        surface?.show(pixels)
    }
}
