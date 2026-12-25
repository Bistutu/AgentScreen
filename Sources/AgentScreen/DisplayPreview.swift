import AppKit
import DisplayCore
import SwiftUI

/// Manages pop-out live preview `NSWindow`s backed by AgentScreen's shared `DisplayStreamHub`,
/// keeping appearance (`System | Light | Dark`), floating pin state, and display lifecycle in sync.
@MainActor
public final class PreviewWindows: ObservableObject {
    private let hub: DisplayStreamHub
    private var windows: [UUID: PreviewController] = [:]
    @Published public private(set) var openSessionIDs: Set<UUID> = []
    private var currentAppearance: StudioAppearance = .resolved(
        rawValue: UserDefaults.standard.string(forKey: StudioAppearance.storageKey) ?? ""
    )

    public init(hub: DisplayStreamHub) {
        self.hub = hub
    }

    public convenience init() {
        self.init(hub: DisplayStreamHub())
    }

    public var hasVisibleWindow: Bool {
        windows.values.contains { controller in
            guard let window = controller.window else { return false }
            return window.isVisible
                && !window.isMiniaturized
                && !NSApp.isHidden
                && window.occlusionState.contains(.visible)
        }
    }

    public func applyAppearance(_ appearance: StudioAppearance) {
        currentAppearance = appearance
        for controller in windows.values {
            controller.applyAppearance(appearance)
        }
    }

    public func open(
        _ session: DisplaySession,
        appearance: StudioAppearance? = nil,
        onScreenshotSave: (() -> Void)? = nil,
        onScreenshotCopy: (() -> Void)? = nil,
        onFocusMain: (() -> Void)? = nil
    ) {
        let resolvedAppearance = appearance ?? currentAppearance
        if let existing = windows[session.id] {
            existing.updateSession(session)
            existing.applyAppearance(resolvedAppearance)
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
            appearance: resolvedAppearance,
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

    public func isOpen(_ id: UUID) -> Bool {
        openSessionIDs.contains(id)
    }

    public func close(_ id: UUID) {
        windows[id]?.window?.close()
    }

    public func closeAll() {
        for controller in Array(windows.values) {
            controller.window?.close()
        }
    }

    public func reconcile(with sessions: [DisplaySession]) {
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
public final class PreviewController: NSObject, ObservableObject, NSWindowDelegate {
    @Published public private(set) var session: DisplaySession
    public let stream: DisplayStream
    private let ownedHub: DisplayStreamHub?
    private var appearance: StudioAppearance
    private let onClose: () -> Void
    private(set) var onScreenshotSave: (() -> Void)?
    private(set) var onScreenshotCopy: (() -> Void)?
    private(set) var onFocusMain: (() -> Void)?
    public private(set) var window: NSWindow?
    private weak var previewSurface: PreviewSurface?

    @Published public var fps = 30 {
        didSet {
            if fps != oldValue {
                syncSinkConfig()
            }
        }
    }
    @Published public var nativeSize = false {
        didSet {
            if nativeSize != oldValue {
                syncSinkConfig()
            }
        }
    }
    @Published public var showsCursor = false {
        didSet {
            if showsCursor != oldValue {
                syncSinkConfig()
            }
        }
    }
    @Published public var floating = false {
        didSet {
            window?.level = floating ? .floating : .normal
        }
    }

    public var issue: DisplayFailure? { stream.issue }
    public var connecting: Bool { stream.connecting }

    public var sinkConfig: DisplayStreamSinkConfig {
        DisplayStreamSinkConfig(
            maxEdge: nativeSize ? nil : 1600,
            fps: fps,
            showsCursor: showsCursor
        )
    }

    public init(
        session: DisplaySession,
        hub: DisplayStreamHub? = nil,
        appearance: StudioAppearance = .system,
        onScreenshotSave: (() -> Void)? = nil,
        onScreenshotCopy: (() -> Void)? = nil,
        onFocusMain: (() -> Void)? = nil,
        onClose: @escaping () -> Void = {}
    ) {
        self.session = session
        self.appearance = appearance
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

    public static func fixture(
        session: DisplaySession,
        issue: DisplayFailure? = nil,
        paused: Bool = false,
        floating: Bool = false,
        fps: Int = 60,
        withSyntheticFrame: Bool = true
    ) -> PreviewController {
        let hub = DisplayStreamHub(isMock: true, isFixtureMode: true)
        let fixtureStream = DisplayStream.fixture(
            session: session,
            issue: issue,
            paused: paused,
            withSyntheticFrame: withSyntheticFrame
        )
        hub.setFixtureStream(fixtureStream, for: session.id)
        let controller = PreviewController(
            session: session,
            hub: hub,
            onScreenshotSave: {},
            onScreenshotCopy: {},
            onFocusMain: {}
        )
        controller.fps = fps
        controller.floating = floating
        return controller
    }

    public func updateSession(_ updated: DisplaySession) {
        session = updated
        stream.updateSession(updated)
        if window?.title != updated.name {
            window?.title = updated.name
        }
    }

    public func applyAppearance(_ next: StudioAppearance) {
        appearance = next
        window?.appearance = next.nsAppearance
    }

    public func updateActions(
        onScreenshotSave: (() -> Void)?,
        onScreenshotCopy: (() -> Void)?,
        onFocusMain: (() -> Void)?
    ) {
        self.onScreenshotSave = onScreenshotSave
        self.onScreenshotCopy = onScreenshotCopy
        self.onFocusMain = onFocusMain
    }

    public func open(in screen: NSScreen? = nil, activate: Bool = true) {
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
        window.minSize = StudioWindowSize.previewMin
        window.appearance = appearance.nsAppearance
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

    public func windowDidChangeOcclusionState(_ notification: Notification) {
        previewSurface?.refreshVisibility()
    }

    public func windowWillMiniaturize(_ notification: Notification) {
        previewSurface?.markMiniaturizing(true)
    }

    public func windowDidMiniaturize(_ notification: Notification) {
        previewSurface?.markMiniaturizing(false)
    }

    public func windowDidDeminiaturize(_ notification: Notification) {
        previewSurface?.markMiniaturizing(false)
    }

    public func windowWillClose(_ notification: Notification) {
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

    public func requestPermission() {
        stream.requestPermission()
    }

    public func openScreenRecordingSettings() {
        stream.openScreenRecordingSettings()
    }

    public func retry() {
        stream.retry()
    }

    fileprivate func attachSurface(_ surface: PreviewSurface?) {
        previewSurface = surface
    }

    private func syncSinkConfig() {
        previewSurface?.updateConfig(sinkConfig)
    }

    #if DEBUG
    public var hasStream: Bool { stream.hasStream }
    public var streamStarts: Int { stream.streamStarts }
    public var appliedRate: Int? { stream.appliedRate }
    public var coalescedFrames: Int { stream.coalescedFrames }
    public func beginCadenceSample() { stream.beginCadenceSample() }
    public func endCadenceSample() -> [UInt64] { stream.endCadenceSample() }
    public var stateDescription: String {
        "shown=\(window?.isVisible ?? false) occlusion=\(window?.occlusionState.rawValue ?? 0) " +
            stream.stateDescription
    }
    public var presentedCount: Int { stream.presentedCount }
    public var presentedSize: PixelSize? { stream.presentedSize }
    #endif
}

/// Harmonized Pop-out Preview Window content preserving PR #4 controls (`Keep on top`,
/// Screenshot Save/Copy, Stream Settings, `Show in Studio`) with adaptive Studio Monolith styling,
/// shutter flash feedback, and clean offscreen snapshot support.
public struct PreviewView: View {
    @ObservedObject public var controller: PreviewController
    @ObservedObject public var stream: DisplayStream
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    @State private var showSettings = false
    @State private var hoveringPin = false
    @State private var hoveringScreenshot = false
    @State private var hoveringSettings = false
    @State private var hoveringStudio = false
    @State private var shutterOpacity: Double = 0
    @Namespace private var fpsNamespace

    public init(controller: PreviewController, stream: DisplayStream) {
        self.controller = controller
        self.stream = stream
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(spacing: 0) {
            topBar(palette: palette)
            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            ZStack {
                palette.previewBackdrop.color

                if stream.issue == nil {
                    LiveDisplaySurfaceView(stream: stream, config: controller.sinkConfig) { surface in
                        controller.attachSurface(surface)
                    }
                    .transaction { $0.animation = nil }
                    .accessibilityLabel(ui("Live virtual display", language: language))
                }

                if shutterOpacity > 0 {
                    Color.white
                        .opacity(shutterOpacity)
                        .allowsHitTesting(false)
                }

                if let issue = stream.issue {
                    issueOverlay(issue, palette: palette)
                } else if stream.paused {
                    pausedOverlay(palette: palette)
                } else if stream.connecting && !stream.hasFrame {
                    HStack(spacing: StudioSpacing.xs) {
                        ProgressView().controlSize(.small).colorScheme(.dark)
                        Text(ui("Connecting to display…", language: language))
                            .font(StudioTypography.caption)
                            .foregroundStyle(palette.hudInkPrimary.color)
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(Capsule(style: .continuous).fill(palette.hudSurface.color))
                    .overlay(
                        Capsule(style: .continuous)
                            .strokeBorder(palette.hudBorder.color, lineWidth: 1)
                            .allowsHitTesting(false)
                    )
                }
            }
            .contextMenu {
                contextMenuContent
            }
        }
        .foregroundStyle(palette.inkPrimary.color)
        .tint(palette.accentFill.color)
    }

    private var statusTone: StudioStatusTone {
        if !controller.session.online || stream.issue != nil { return .warning }
        if stream.paused { return .neutral }
        return .live
    }

    private func topBar(palette: StudioPalette) -> some View {
        HStack(spacing: 8) {
            HStack(spacing: 7) {
                LiveSignalDot(
                    tone: statusTone,
                    pulsing: stream.hasFrame && !stream.paused && stream.issue == nil,
                    size: 6
                )

                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 7) {
                        Text(verbatim: controller.session.size.label)
                            .studioMetricStyle()
                            .foregroundStyle(palette.inkSecondary.color)
                            .lineLimit(1)
                            .fixedSize()
                        previewStatusChip
                    }
                    HStack(spacing: 7) {
                        if stream.paused {
                            previewStatusChip
                        } else {
                            Text(verbatim: controller.session.size.label)
                                .studioMetricStyle()
                                .foregroundStyle(palette.inkSecondary.color)
                                .lineLimit(1)
                                .fixedSize()
                        }
                    }
                    EmptyView()
                }
            }

            Spacer(minLength: 8)

            HStack(spacing: 6) {
                // Keep on top pin
                Button {
                    withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                        controller.floating.toggle()
                    }
                } label: {
                    Image(systemName: controller.floating ? "pin.fill" : "pin")
                        .font(.system(size: 11, weight: .medium))
                        .frame(width: 26, height: 24)
                        .foregroundStyle(controller.floating ? palette.accentInk.color : palette.inkPrimary.color)
                        .background(
                            RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                                .fill(controller.floating ? palette.accentSoft.color : (hoveringPin ? palette.surfaceSubtle.color : .clear))
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                                .strokeBorder(
                                    controller.floating
                                        ? palette.accentBorder.color
                                        : (hoveringPin ? palette.borderHairline.color : .clear),
                                    lineWidth: 1
                                )
                                .allowsHitTesting(false)
                        )
                        .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
                }
                .buttonStyle(StudioTactileButtonStyle(pressScale: 0.96))
                .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hoveringPin)
                .onHover { hoveringPin = $0 }
                .help(ui("Keep on top", language: language))
                .accessibilityLabel(ui("Keep on top", language: language))

                screenshotControl(palette: palette)

                // Stream Settings trigger
                Button {
                    showSettings.toggle()
                } label: {
                    HStack(spacing: 5) {
                        Image(systemName: "slider.horizontal.3")
                            .font(.system(size: 11, weight: .medium))
                        Text(verbatim: "\(controller.fps) FPS")
                            .studioMicroMetricStyle()
                    }
                    .foregroundStyle(palette.inkPrimary.color)
                    .padding(.horizontal, 8)
                    .frame(height: 24)
                    .background(
                        (showSettings || hoveringSettings) ? palette.surfaceSubtle.color : .clear,
                        in: RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                            .strokeBorder(
                                (showSettings || hoveringSettings) ? palette.borderHairline.color : .clear,
                                lineWidth: 1
                            )
                            .allowsHitTesting(false)
                    )
                    .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
                }
                .buttonStyle(StudioTactileButtonStyle(pressScale: 0.97))
                .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hoveringSettings)
                .onHover { hoveringSettings = $0 }
                .help(ui("Stream settings", language: language))
                .accessibilityLabel(ui("Stream settings", language: language))
                .popover(isPresented: $showSettings, arrowEdge: .bottom) {
                    streamSettingsPopover(palette: palette)
                }

                if let onFocusMain = controller.onFocusMain {
                    Button {
                        onFocusMain()
                    } label: {
                        Image(systemName: "pip.exit")
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(palette.inkPrimary.color)
                            .frame(width: 26, height: 24)
                            .background(
                                hoveringStudio ? palette.surfaceSubtle.color : .clear,
                                in: RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                            )
                            .overlay(
                                RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                                    .strokeBorder(
                                        hoveringStudio ? palette.borderHairline.color : .clear,
                                        lineWidth: 1
                                    )
                                    .allowsHitTesting(false)
                            )
                            .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
                    }
                    .buttonStyle(StudioTactileButtonStyle(pressScale: 0.96))
                    .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hoveringStudio)
                    .onHover { hoveringStudio = $0 }
                    .help(ui("Show in Studio", language: language))
                    .accessibilityLabel(ui("Show in Studio", language: language))
                }
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 40)
        .background(palette.surfaceElevated.color)
    }

    @ViewBuilder
    private var previewStatusChip: some View {
        if stream.hasFrame && !stream.paused && stream.issue == nil {
            StudioMonoChip(ui("Live", language: language), tone: .live)
        } else if stream.paused {
            StudioMonoChip(ui("Paused", language: language), tone: .neutral)
        }
    }

    @ViewBuilder
    private func screenshotControl(palette: StudioPalette) -> some View {
        let iconBackground = (hoveringScreenshot && controller.session.online) ? palette.surfaceSubtle.color : Color.clear
        let iconBorder = (hoveringScreenshot && controller.session.online) ? palette.borderHairline.color : Color.clear
        let iconLabel = Image(systemName: "camera")
            .font(.system(size: 11, weight: .medium))
            .foregroundStyle(controller.session.online ? palette.inkPrimary.color : palette.inkTertiary.color)
            .frame(width: 26, height: 24)
            .background(iconBackground, in: RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                    .strokeBorder(iconBorder, lineWidth: 1)
                    .allowsHitTesting(false)
            )
            .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
            .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hoveringScreenshot)

        if !animationsEnabled {
            iconLabel
                .accessibilityLabel(ui("Screenshot", language: language))
        } else if controller.onScreenshotSave != nil && controller.onScreenshotCopy != nil {
            Menu {
                if let save = controller.onScreenshotSave {
                    Button {
                        fireShutterFlash()
                        save()
                    } label: {
                        Label(ui("Save screenshot…", language: language), systemImage: "square.and.arrow.down")
                    }
                }
                if let copy = controller.onScreenshotCopy {
                    Button {
                        fireShutterFlash()
                        copy()
                    } label: {
                        Label(ui("Copy screenshot", language: language), systemImage: "doc.on.clipboard")
                    }
                }
            } label: {
                iconLabel
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .fixedSize()
            .onHover { hoveringScreenshot = $0 }
            .disabled(!controller.session.online)
            .help(ui("Screenshot", language: language))
            .accessibilityLabel(ui("Screenshot", language: language))
        } else if let save = controller.onScreenshotSave {
            Button {
                fireShutterFlash()
                save()
            } label: {
                iconLabel
            }
            .buttonStyle(StudioTactileButtonStyle(pressScale: 0.96))
            .onHover { hoveringScreenshot = $0 }
            .disabled(!controller.session.online)
            .help(ui("Save screenshot…", language: language))
            .accessibilityLabel(ui("Save screenshot…", language: language))
        } else if let copy = controller.onScreenshotCopy {
            Button {
                fireShutterFlash()
                copy()
            } label: {
                iconLabel
            }
            .buttonStyle(StudioTactileButtonStyle(pressScale: 0.96))
            .onHover { hoveringScreenshot = $0 }
            .disabled(!controller.session.online)
            .help(ui("Copy screenshot", language: language))
            .accessibilityLabel(ui("Copy screenshot", language: language))
        }
    }

    private func streamSettingsPopover(palette: StudioPalette) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Frame rate", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkSecondary.color)

                HStack(spacing: 2) {
                    ForEach([15, 30, 60], id: \.self) { rate in
                        let selected = controller.fps == rate
                        Button {
                            withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                                controller.fps = rate
                            }
                        } label: {
                            Text(verbatim: "\(rate)")
                                .studioMicroMetricStyle()
                                .foregroundStyle(selected ? palette.inkPrimary.color : palette.inkSecondary.color)
                                .frame(maxWidth: .infinity)
                                .padding(.vertical, 5)
                                .background {
                                    if selected {
                                        RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                                            .fill(palette.surfaceElevated.color)
                                            .matchedGeometryEffect(id: "preview-fps", in: fpsNamespace)
                                    }
                                }
                                .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
                        }
                        .buttonStyle(StudioTactileButtonStyle(pressScale: 0.97))
                        .accessibilityAddTraits(selected ? [.isButton, .isSelected] : .isButton)
                    }
                }
                .padding(2.5)
                .background(RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous).fill(palette.surfaceSubtle.color))
                .accessibilityElement(children: .contain)
                .accessibilityLabel(ui("Preview frame rate", language: language))
            }

            HStack {
                Text(ui("Native resolution", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkPrimary.color)
                Spacer()
                StudioSwitch(isOn: $controller.nativeSize)
            }

            HStack {
                Text(ui("Show cursor", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkPrimary.color)
                Spacer()
                StudioSwitch(isOn: $controller.showsCursor)
            }

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            Button {
                stream.paused.toggle()
            } label: {
                Label(
                    stream.paused ? ui("Resume", language: language) : ui("Pause", language: language),
                    systemImage: stream.paused ? "play.fill" : "pause.fill"
                )
                .frame(maxWidth: .infinity)
            }
            .buttonStyle(StudioSecondaryButtonStyle(compact: true))
        }
        .padding(14)
        .frame(width: 220)
        .background(palette.surfaceElevated.color)
    }

    @ViewBuilder
    private var contextMenuContent: some View {
        Button {
            controller.floating.toggle()
        } label: {
            Label(ui("Keep on top", language: language), systemImage: controller.floating ? "pin.fill" : "pin")
        }
        Button {
            stream.paused.toggle()
        } label: {
            Label(
                stream.paused ? ui("Resume", language: language) : ui("Pause", language: language),
                systemImage: stream.paused ? "play.fill" : "pause.fill"
            )
        }
        Divider()
        if let save = controller.onScreenshotSave {
            Button(ui("Save screenshot…", language: language)) {
                fireShutterFlash()
                save()
            }
            .disabled(!controller.session.online)
        }
        if let copy = controller.onScreenshotCopy {
            Button(ui("Copy screenshot", language: language)) {
                fireShutterFlash()
                copy()
            }
            .disabled(!controller.session.online)
        }
        if let onFocusMain = controller.onFocusMain {
            Divider()
            Button(ui("Show in Studio", language: language)) { onFocusMain() }
        }
    }

    private func issueOverlay(_ issue: DisplayFailure, palette: StudioPalette) -> some View {
        let isPermission = issue.code == .recordingPermission
        return VStack(spacing: 12) {
            ZStack {
                Circle()
                    .fill(
                        isPermission
                            ? StudioPalette.dark.statusWarningSoft.color
                            : StudioPalette.dark.statusDangerSoft.color
                    )
                    .frame(width: 44, height: 44)
                Image(systemName: isPermission ? "record.circle" : "exclamationmark.triangle")
                    .font(.system(size: 18, weight: .medium))
                    .foregroundStyle(
                        isPermission
                            ? StudioPalette.dark.statusWarning.color
                            : StudioPalette.dark.statusDanger.color
                    )
            }
            .accessibilityHidden(true)

            Text(isPermission ? ui("Screen Recording permission required", language: language) : issue.localizedDescription)
                .font(StudioTypography.cardTitle)
                .foregroundStyle(palette.hudInkPrimary.color)
                .multilineTextAlignment(.center)

            if isPermission {
                Text(ui("Allow AgentScreen to display live virtual screens right here.", language: language))
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.hudInkSecondary.color)
                    .multilineTextAlignment(.center)

                HStack(spacing: 8) {
                    Button(ui("Allow screen recording", language: language)) { controller.requestPermission() }
                        .buttonStyle(StudioPrimaryButtonStyle(compact: true))
                    Button(ui("Open System Settings", language: language)) { controller.openScreenRecordingSettings() }
                        .buttonStyle(HUDGlassButtonStyle())
                }
                Button(ui("Try again", language: language)) { controller.retry() }
                    .buttonStyle(HUDGlassButtonStyle())
                Text(ui("You may need to quit and reopen AgentScreen after enabling access.", language: language))
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.hudInkSecondary.color.opacity(0.8))
                    .multilineTextAlignment(.center)
            } else {
                Button(ui("Try again", language: language)) { controller.retry() }
                    .buttonStyle(HUDGlassButtonStyle())
            }
        }
        .padding(22)
        .frame(maxWidth: 360)
        .background(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).fill(palette.hudSurface.color))
        .overlay(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).strokeBorder(palette.hudBorder.color, lineWidth: 1))
        .shadow(color: Color.black.opacity(0.42), radius: 22, x: 0, y: 10)
        .padding(20)
    }

    private func pausedOverlay(palette: StudioPalette) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "pause.fill")
                .font(.system(size: 20, weight: .medium))
                .foregroundStyle(palette.hudInkSecondary.color)
                .accessibilityHidden(true)
            Text(ui("Paused", language: language))
                .font(StudioTypography.sectionTitle)
                .foregroundStyle(palette.hudInkPrimary.color)
            Button(ui("Resume", language: language)) { stream.paused = false }
                .buttonStyle(StudioPrimaryButtonStyle(compact: true))
        }
        .padding(20)
        .background(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).fill(palette.hudSurface.color))
        .overlay(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).strokeBorder(palette.hudBorder.color, lineWidth: 1))
    }

    private func fireShutterFlash() {
        guard MotionTokens.allowsSpatialMotion(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled) else {
            return
        }
        shutterOpacity = 0.50
        withAnimation(MotionTokens.shutterFlash) {
            shutterOpacity = 0
        }
    }
}

private struct HUDGlassButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(StudioTypography.caption)
            .foregroundStyle(StudioPalette.dark.hudInkPrimary.color)
            .padding(.horizontal, 10)
            .padding(.vertical, 5.5)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(Color.white.opacity(configuration.isPressed ? 0.22 : 0.12))
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(StudioPalette.dark.hudBorder.color, lineWidth: 1)
            )
    }
}
