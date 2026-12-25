import AppKit
import CoreGraphics
import DisplayCore
import SwiftUI

/// Harmonized Stage-First Live Studio preserving 100% of AgentScreen's Stage/Wall/Sidebar,
/// Move Window Here (`WindowInventory`), Stream Settings, Pop-out Preview, and Keyboard Shortcuts
/// inside the adaptive Light/Dark Studio Monolith design & motion system.
public struct DashboardView: View {
    @ObservedObject public var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    @State private var dismissedMismatchBanner = false
    @State private var shutterOpacity: Double = 0

    public init(model: Dashboard) {
        self.model = model
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(alignment: .leading, spacing: 0) {
            StudioTopBar(
                model: model,
                onTriggerShutter: fireShutterFlash,
                run: run
            )
            Rectangle().fill(palette.borderHairline.color).frame(height: 1)
            mainContent(palette: palette)
        }
        .overlay(alignment: .bottom) {
            if let toast = model.toast {
                let stageStripClearance: CGFloat = (model.sessions?.isEmpty == false && model.layoutMode == .stage) ? 48 : 16
                StudioToastView(
                    text: toast.text,
                    systemImage: toast.systemImage,
                    isWarning: toast.isWarning
                )
                .id(toast.id)
                .padding(.bottom, stageStripClearance)
                .allowsHitTesting(false)
                .transition(MotionTokens.floatingTransition(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled))
            }
        }
        .frame(minWidth: StudioWindowSize.studioMin.width, minHeight: StudioWindowSize.studioMin.height)
        .background(palette.surfaceCanvas.color)
        .foregroundStyle(palette.inkPrimary.color)
        .tint(palette.accentFill.color)
        .background(
            WindowVisibilityObserver(enabled: !model.isFixtureMode && animationsEnabled) { visible in
                model.setDashboardVisible(visible)
            }
        )
        .studioAnimation(.smooth, value: model.sessions?.map(\.id))
        .studioAnimation(.smooth, value: model.layoutMode)
        .studioAnimation(.smooth, value: model.showSidebar)
        .studioAnimation(.gentle, value: model.toast?.id)
        .task {
            if !model.isFixtureMode && model.sessions == nil {
                await model.refresh(startIfNeeded: true, includeDoctor: true)
            }
        }
        .sheet(isPresented: $model.newDisplay) {
            CreateDisplaySheet(model: model)
                .environment(\.agentScreenLanguage, language)
                .environment(\.agentScreenAnimationsEnabled, animationsEnabled)
        }
        .sheet(isPresented: $model.permissionsSheetPresented) {
            PermissionsSheetView(model: model)
                .environment(\.agentScreenLanguage, language)
                .environment(\.agentScreenAnimationsEnabled, animationsEnabled)
        }
        .confirmationDialog(
            ui("Close this virtual display?", language: language),
            isPresented: Binding(
                get: { model.pendingCloseSession != nil },
                set: { if !$0 { model.pendingCloseSession = nil } }
            ),
            titleVisibility: .visible,
            presenting: model.pendingCloseSession
        ) { session in
            Button(ui("Close display", language: language), role: .destructive) {
                run { try await model.close(session) }
            }
        } message: { _ in
            Text(ui("macOS will move any remaining windows to another display.", language: language))
        }
        .alert(
            ui("Action could not finish", language: language),
            isPresented: Binding(
                get: { model.actionFailure != nil },
                set: { if !$0 { model.actionFailure = nil } }
            )
        ) {
            Button(ui("OK", language: language), role: .cancel) {}
        } message: {
            Text(model.actionFailure ?? "")
        }
    }

    @ViewBuilder
    private func mainContent(palette: StudioPalette) -> some View {
        if let failure = model.failure, model.sessions == nil {
            VStack(spacing: StudioSpacing.md) {
                ZStack {
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .fill(palette.surfaceElevated.color)
                        .frame(width: 92, height: 60)
                        .overlay(
                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                .strokeBorder(palette.borderStrong.color, lineWidth: 1)
                        )
                        .shadow(color: palette.shadowColor.color.opacity(palette.isDark ? 0.35 : 0.08), radius: 10, x: 0, y: 4)
                    Image(systemName: "bolt.horizontal.circle")
                        .font(.system(size: 24, weight: .light))
                        .foregroundStyle(palette.statusWarning.color)
                }
                .accessibilityHidden(true)

                VStack(spacing: 6) {
                    Text(ui("AgentScreen couldn’t connect", language: language))
                        .font(StudioTypography.emptyHeadline)
                        .tracking(-0.3)
                        .foregroundStyle(palette.inkPrimary.color)
                    Text(failure.message)
                        .font(StudioTypography.body)
                        .foregroundStyle(palette.inkSecondary.color)
                        .multilineTextAlignment(.center)
                        .frame(maxWidth: 380)
                }

                Button(ui("Try again", language: language)) {
                    Task { await model.reconnect() }
                }
                .buttonStyle(StudioPrimaryButtonStyle())
            }
            .padding(24)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if let sessions = model.sessions {
            if sessions.isEmpty {
                StudioEmptyState(model: model, run: run)
            } else if sessions.count >= 2 && model.layoutMode == .wall {
                DisplayWallView(
                    model: model,
                    sessions: sessions,
                    onTriggerShutter: fireShutterFlash,
                    run: run
                )
            } else if let selected = model.selectedSession {
                HStack(spacing: 0) {
                    if sessions.count >= 2 && model.showSidebar {
                        DisplaySidebar(
                            model: model,
                            sessions: sessions,
                            selectedID: selected.id,
                            onTriggerShutter: fireShutterFlash,
                            run: run
                        )
                        Rectangle().fill(palette.borderHairline.color).frame(width: 1)
                    }
                    LiveStageView(
                        model: model,
                        session: selected,
                        stream: model.streamHub.stream(for: selected),
                        dismissedMismatchBanner: $dismissedMismatchBanner,
                        shutterOpacity: shutterOpacity,
                        onTriggerShutter: fireShutterFlash,
                        run: run
                    )
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } else {
            VStack(spacing: StudioSpacing.sm) {
                AgentScreenMark(size: 34)
                ProgressView().controlSize(.small)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private func fireShutterFlash() {
        guard MotionTokens.allowsSpatialMotion(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled) else {
            return
        }
        shutterOpacity = 0.45
        withAnimation(MotionTokens.shutterFlash) {
            shutterOpacity = 0
        }
    }

    private func run(_ action: @escaping @MainActor () async throws -> Void) {
        Task { @MainActor in
            do {
                try await action()
            } catch {
                model.actionFailure = error.localizedDescription
            }
        }
    }
}

// MARK: - Unified Studio Top Bar

private struct StudioTopBar: View {
    @ObservedObject var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let onTriggerShutter: () -> Void
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    @Namespace private var layoutNamespace

    private var sessionsCount: Int { model.sessions?.count ?? 0 }

    private var newDisplayHelpText: String {
        if sessionsCount >= DisplayRegistry.maximumDisplays {
            return uiFormat(
                "Maximum %@ virtual displays reached. Close a display first.",
                language: language,
                String(DisplayRegistry.maximumDisplays)
            )
        }
        return ui("New display", language: language)
    }

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        GeometryReader { geo in
            let showSwitcher = sessionsCount >= 2
            let leadingMaxWidth = showSwitcher
                ? max(120, (geo.size.width / 2) - 86 - 14 - 8)
                : max(120, geo.size.width - 28)

            HStack(spacing: 10) {
                leadingSection(palette: palette)
                    .frame(maxWidth: showSwitcher ? leadingMaxWidth : .infinity, alignment: .leading)
                    .clipped()

                Spacer(minLength: 8)

                trailingSection(palette: palette)
            }
            .padding(.horizontal, 14)
            .frame(width: geo.size.width, height: 46)
            .overlay(alignment: .center) {
                if showSwitcher {
                    layoutModeSwitcher(palette: palette)
                }
            }
        }
        .frame(height: 46)
        .background(palette.surfaceElevated.color)
    }

    @ViewBuilder
    private func leadingSection(palette: StudioPalette) -> some View {
        HStack(spacing: 8) {
            if let sessions = model.sessions, !sessions.isEmpty {
                if sessions.count >= 2 && model.layoutMode == .stage {
                    HoverToolbarButton(
                        systemImage: "sidebar.leading",
                        highlighted: model.showSidebar,
                        help: ui(model.showSidebar ? "Hide sidebar" : "Show sidebar", language: language)
                    ) {
                        withAnimation(MotionTokens.resolve(.smooth, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                            model.showSidebar.toggle()
                        }
                    }
                }

                if model.layoutMode == .stage, let selected = model.selectedSession {
                    if sessions.count >= 2 {
                        displaySwitcherMenu(sessions: sessions, selected: selected, palette: palette)
                            .layoutPriority(1)
                    } else {
                        HStack(spacing: 7) {
                            LiveSignalDot(tone: selected.online ? .live : .warning, pulsing: selected.online, size: 6)
                            Text(verbatim: selected.name)
                                .font(StudioTypography.bodySemibold)
                                .foregroundStyle(palette.inkPrimary.color)
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                        .layoutPriority(1)
                    }

                    ViewThatFits(in: .horizontal) {
                        HStack(spacing: 8) {
                            Text(verbatim: selected.size.label)
                                .studioMetricStyle()
                                .foregroundStyle(palette.inkSecondary.color)
                                .lineLimit(1)
                                .fixedSize()

                            if selected.isHiDPI {
                                StudioMonoChip(ui("HiDPI", language: language), tone: .accent)
                            }

                            if !selected.online {
                                StudioMonoChip(ui("Offline", language: language), tone: .warning)
                            }
                        }
                        HStack(spacing: 6) {
                            if !selected.online {
                                StudioMonoChip(ui("Offline", language: language), tone: .warning)
                            } else {
                                Text(verbatim: selected.size.label)
                                    .studioMetricStyle()
                                    .foregroundStyle(palette.inkSecondary.color)
                                    .lineLimit(1)
                                    .fixedSize()
                            }
                        }
                        EmptyView()
                    }
                } else {
                    AgentScreenMark(size: 22)
                    Text(uiFormat("%@ virtual displays", language: language, String(sessions.count)))
                        .font(StudioTypography.bodySemibold)
                        .foregroundStyle(palette.inkPrimary.color)
                        .lineLimit(1)
                        .monospacedDigit()
                        .layoutPriority(1)
                }
            } else {
                AgentScreenMark(size: 24)
                Text(verbatim: "AgentScreen")
                    .font(StudioTypography.sectionTitle)
                    .foregroundStyle(palette.inkPrimary.color)
                    .lineLimit(1)
            }

            if model.doctor?.resolvedBackend == .mock {
                Button {
                    model.permissionsSheetPresented = true
                } label: {
                    StudioMonoChip(ui("Simulated", language: language), tone: .accent)
                }
                .buttonStyle(StudioTactileButtonStyle(pressScale: 0.96))
            }

            if let backgroundFailure = model.backgroundFailure {
                Button {
                    Task { await model.reconnect() }
                } label: {
                    ViewThatFits(in: .horizontal) {
                        StudioStatusBadge(
                            label: ui("Reconnect", language: language),
                            tone: .warning,
                            iconName: "exclamationmark.triangle.fill"
                        )
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(palette.statusWarning.color)
                            .frame(width: 22, height: 22)
                            .background(palette.statusWarningSoft.color, in: Circle())
                    }
                }
                .buttonStyle(StudioTactileButtonStyle(pressScale: 0.96))
                .fixedSize()
                .help(backgroundFailure.message)
                .accessibilityLabel(ui("Reconnect", language: language))
            }
        }
    }

    @ViewBuilder
    private func displaySwitcherMenu(
        sessions: [DisplaySession],
        selected: DisplaySession,
        palette: StudioPalette
    ) -> some View {
        let pillLabel = HStack(spacing: 6) {
            LiveSignalDot(tone: selected.online ? .live : .warning, pulsing: false, size: 6)
            Text(verbatim: selected.name)
                .font(StudioTypography.bodySemibold)
                .foregroundStyle(palette.inkPrimary.color)
                .lineLimit(1)
                .truncationMode(.tail)
                .layoutPriority(1)
            Image(systemName: "chevron.up.chevron.down")
                .font(.system(size: 9, weight: .semibold))
                .foregroundStyle(palette.inkSecondary.color)
        }
        .padding(.horizontal, 8)
        .frame(height: 26)
        .background(palette.surfaceStage.color, in: RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                .strokeBorder(palette.borderHairline.color, lineWidth: 1)
                .allowsHitTesting(false)
        )

        if !animationsEnabled {
            pillLabel
        } else {
            Menu {
                ForEach(sessions) { item in
                    Button {
                        model.selectedSessionID = item.id
                    } label: {
                        HStack {
                            Text(verbatim: "\(item.name) (\(item.size.label))")
                            if item.id == selected.id {
                                Image(systemName: "checkmark")
                            }
                        }
                    }
                }
            } label: {
                pillLabel
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func layoutModeSwitcher(palette: StudioPalette) -> some View {
        HStack(spacing: 2) {
            modeButton(mode: .stage, title: ui("Stage", language: language), icon: "rectangle", palette: palette)
            modeButton(mode: .wall, title: ui("Wall", language: language), icon: "square.grid.2x2", palette: palette)
        }
        .padding(2.5)
        .background(palette.surfaceSubtle.color, in: Capsule(style: .continuous))
        .overlay(
            Capsule(style: .continuous)
                .strokeBorder(palette.borderHairline.color, lineWidth: 1)
                .allowsHitTesting(false)
        )
        .fixedSize()
        .accessibilityElement(children: .contain)
    }

    private func modeButton(
        mode: DisplayLayoutMode,
        title: String,
        icon: String,
        palette: StudioPalette
    ) -> some View {
        let active = model.layoutMode == mode
        return Button {
            withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                model.layoutMode = mode
            }
        } label: {
            HStack(spacing: 5) {
                Image(systemName: icon)
                    .font(.system(size: 10, weight: .medium))
                Text(verbatim: title)
                    .font(StudioTypography.caption)
            }
            .foregroundStyle(active ? palette.inkPrimary.color : palette.inkSecondary.color)
            .padding(.horizontal, 10)
            .frame(height: 22)
            .background {
                if active {
                    Capsule(style: .continuous)
                        .fill(palette.surfaceElevated.color)
                        .shadow(color: palette.shadowColor.color.opacity(0.10), radius: 2, x: 0, y: 1)
                        .matchedGeometryEffect(id: "layout-mode", in: layoutNamespace)
                }
            }
            .contentShape(Capsule(style: .continuous))
        }
        .buttonStyle(StudioTactileButtonStyle(pressScale: 0.97))
        .accessibilityAddTraits(active ? [.isButton, .isSelected] : .isButton)
    }

    private func trailingSection(palette: StudioPalette) -> some View {
        HStack(spacing: 6) {
            if model.layoutMode == .stage, let selected = model.selectedSession {
                ScreenshotMenuButton(
                    disabled: !selected.online || model.savingScreenshots.contains(selected.id),
                    onSave: {
                        onTriggerShutter()
                        run { try await model.screenshot(selected) }
                    },
                    onCopy: {
                        onTriggerShutter()
                        run { try await model.copyScreenshot(selected) }
                    }
                )

                HoverToolbarButton(
                    systemImage: "macwindow.on.rectangle",
                    highlighted: model.showMoveWindowPopover,
                    disabled: !selected.online,
                    help: ui("Move window here…", language: language)
                ) {
                    model.showMoveWindowPopover.toggle()
                }
                .popover(isPresented: $model.showMoveWindowPopover, arrowEdge: .bottom) {
                    MoveWindowPopover(model: model, session: selected, run: run)
                }

                let isPoppedOut = model.popoutSessionIDs.contains(selected.id)
                HoverToolbarButton(
                    systemImage: "pip.enter",
                    highlighted: isPoppedOut,
                    accentTint: isPoppedOut,
                    disabled: !selected.online,
                    help: ui("Pop out window", language: language)
                ) {
                    model.showPreview(selected)
                }

                HoverToolbarButton(
                    systemImage: "slider.horizontal.3",
                    highlighted: model.showStreamSettingsPopover,
                    help: ui("Stream settings", language: language)
                ) {
                    model.showStreamSettingsPopover.toggle()
                }
                .popover(isPresented: $model.showStreamSettingsPopover, arrowEdge: .bottom) {
                    StreamSettingsPopover(
                        model: model,
                        session: selected,
                        stream: model.streamHub.stream(for: selected),
                        isPresented: $model.showStreamSettingsPopover,
                        run: run
                    )
                }
            }

            HoverToolbarButton(
                systemImage: "gearshape",
                highlighted: model.permissionsSheetPresented,
                help: ui("Permissions & Settings", language: language)
            ) {
                model.permissionsSheetPresented = true
            }

            Button {
                model.newDisplay = true
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "plus")
                        .font(.system(size: 10.5, weight: .bold))
                    Text(ui("New", language: language))
                }
            }
            .buttonStyle(StudioPrimaryButtonStyle(compact: true))
            .disabled(!model.canCreateDisplay)
            .help(newDisplayHelpText)
            .accessibilityLabel(ui("New display", language: language))
        }
        .fixedSize()
    }
}

private struct HoverToolbarButton: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    let systemImage: String
    var highlighted: Bool = false
    var accentTint: Bool = false
    var disabled: Bool = false
    let help: String
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Button(action: action) {
            Image(systemName: systemImage)
                .font(.system(size: 12, weight: .medium))
                .frame(width: 28, height: 26)
                .foregroundStyle(foregroundColor(palette: palette))
                .background(backgroundColor(palette: palette), in: RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                        .strokeBorder(borderColor(palette: palette), lineWidth: 1)
                        .allowsHitTesting(false)
                )
                .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
        }
        .buttonStyle(StudioTactileButtonStyle(pressScale: 0.95))
        .disabled(disabled)
        .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
        .onHover { hovered = $0 }
        .help(help)
        .accessibilityLabel(help)
    }

    private func foregroundColor(palette: StudioPalette) -> Color {
        if disabled { return palette.inkTertiary.color.opacity(0.45) }
        if accentTint { return palette.accentInk.color }
        if highlighted || hovered { return palette.inkPrimary.color }
        return palette.inkSecondary.color
    }

    private func backgroundColor(palette: StudioPalette) -> Color {
        if disabled { return .clear }
        if accentTint { return palette.accentSoft.color.opacity(hovered ? 1.25 : 1.0) }
        if highlighted || hovered { return palette.surfaceSubtle.color }
        return .clear
    }

    private func borderColor(palette: StudioPalette) -> Color {
        if disabled { return .clear }
        if accentTint { return palette.accentBorder.color }
        if hovered || highlighted { return palette.borderHairline.color }
        return .clear
    }
}

private struct ScreenshotMenuButton: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let disabled: Bool
    let onSave: () -> Void
    let onCopy: () -> Void

    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let label = Image(systemName: "camera")
            .font(.system(size: 12, weight: .medium))
            .frame(width: 28, height: 26)
            .foregroundStyle(
                disabled
                    ? palette.inkTertiary.color.opacity(0.45)
                    : (hovered ? palette.inkPrimary.color : palette.inkSecondary.color)
            )
            .background(
                (!disabled && hovered) ? palette.surfaceSubtle.color : .clear,
                in: RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                    .strokeBorder(
                        (!disabled && hovered) ? palette.borderHairline.color : .clear,
                        lineWidth: 1
                    )
                    .allowsHitTesting(false)
            )
            .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
            .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)

        if !animationsEnabled {
            label
                .accessibilityLabel(ui("Screenshot", language: language))
        } else {
            Menu {
                Button(action: onSave) {
                    Label(ui("Save screenshot…", language: language), systemImage: "square.and.arrow.down")
                }
                Button(action: onCopy) {
                    Label(ui("Copy screenshot", language: language), systemImage: "doc.on.clipboard")
                }
            } label: {
                label
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .fixedSize()
            .disabled(disabled)
            .onHover { hovered = $0 }
            .help(ui("Screenshot", language: language))
            .accessibilityLabel(ui("Screenshot", language: language))
        }
    }
}

// MARK: - Studio Empty State

private struct StudioEmptyState: View {
    @ObservedObject var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let run: (@escaping @MainActor () async throws -> Void) -> Void

    private static let quickPresets: [(title: String, size: PixelSize)] = [
        ("1080p", PixelSize(width: 1920, height: 1080)),
        ("1440p", PixelSize(width: 2560, height: 1440)),
        ("720p", PixelSize(width: 1280, height: 720)),
        ("Portrait", PixelSize(width: 1080, height: 1920)),
    ]

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let content = VStack(spacing: StudioSpacing.lg) {
            // Layered Studio Monolith display illustration
            ZStack {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(palette.surfaceStage.color)
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .strokeBorder(palette.borderStrong.color, lineWidth: 1)
                    )
                    .frame(width: 100, height: 64)
                    .offset(x: -16, y: -11)

                ZStack {
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(palette.surfaceElevated.color)
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(palette.accentBorder.color, lineWidth: 1.25)
                        )
                        .shadow(
                            color: palette.accentFill.color.opacity(palette.isDark ? 0.22 : 0.12),
                            radius: 14,
                            x: 0,
                            y: 6
                        )

                    Image(systemName: "macwindow.on.rectangle")
                        .font(.system(size: 20, weight: .light))
                        .foregroundStyle(palette.accentInk.color)
                }
                .frame(width: 104, height: 66)
                .offset(x: 16, y: 11)
            }
            .frame(width: 152, height: 96)
            .accessibilityHidden(true)

            VStack(spacing: 6) {
                Text(ui("No virtual displays", language: language))
                    .font(StudioTypography.emptyHeadline)
                    .tracking(-0.3)
                    .foregroundStyle(palette.inkPrimary.color)
                Text(ui("Create a virtual display to see its live screen right here — without disturbing your main desktop.", language: language))
                    .font(StudioTypography.body)
                    .foregroundStyle(palette.inkSecondary.color)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 460)
            }

            // 1-Click Quick Start Preset Cards
            VStack(spacing: StudioSpacing.sm) {
                HStack(spacing: 6) {
                    Text(ui("Quick create", language: language).uppercased())
                        .font(StudioTypography.microLabel)
                        .tracking(0.8)
                        .foregroundStyle(palette.inkTertiary.color)
                    if model.creating {
                        ProgressView().controlSize(.mini)
                    }
                }

                HStack(spacing: StudioSpacing.sm) {
                    ForEach(Self.quickPresets, id: \.size) { preset in
                        EmptyQuickPresetCard(
                            title: preset.title == "Portrait" ? ui("Portrait", language: language) : preset.title,
                            size: preset.size,
                            isFeatured: preset.title == "1080p",
                            disabled: model.creating || !model.canCreateDisplay
                        ) {
                            Task { await model.quickCreate(size: preset.size) }
                        }
                    }

                    EmptyCustomPresetCard(
                        title: ui("Custom…", language: language),
                        disabled: model.creating || !model.canCreateDisplay
                    ) {
                        model.newDisplay = true
                    }
                }
            }

            VStack(spacing: StudioSpacing.xs) {
                Text(ui("Displays created from the CLI or MCP appear here automatically.", language: language))
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.inkTertiary.color)

                permissionReadinessBar(palette: palette)
            }
            .padding(.top, 2)
        }
        .padding(StudioSpacing.xl)

        if animationsEnabled {
            GeometryReader { geo in
                ScrollView(.vertical) {
                    content
                        .frame(maxWidth: .infinity, minHeight: geo.size.height)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            content
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private func permissionReadinessBar(palette: StudioPalette) -> some View {
        HStack(spacing: 10) {
            permissionPill(
                palette: palette,
                title: ui("Screen Recording", language: language),
                granted: model.localScreenRecordingGranted,
                needsServiceRestart: model.hasDaemonRecordingMismatch,
                onGrant: { model.requestScreenRecordingPermission() },
                onOpenSettings: { SystemPermissions.openScreenRecordingSettings() }
            )

            permissionPill(
                palette: palette,
                title: ui("Accessibility", language: language),
                granted: model.localAccessibilityGranted,
                needsServiceRestart: model.hasDaemonAccessibilityMismatch,
                onGrant: { model.requestAccessibilityPermission() },
                onOpenSettings: { SystemPermissions.openAccessibilitySettings() }
            )
        }
    }

    private func permissionPill(
        palette: StudioPalette,
        title: String,
        granted: Bool,
        needsServiceRestart: Bool,
        onGrant: @escaping () -> Void,
        onOpenSettings: @escaping () -> Void
    ) -> some View {
        HStack(spacing: 6) {
            LiveSignalDot(tone: (granted && !needsServiceRestart) ? .live : .warning, pulsing: false, size: 5.5)
            Text(verbatim: title)
                .font(StudioTypography.caption)
                .foregroundStyle(palette.inkPrimary.color)

            if granted && !needsServiceRestart {
                Text(ui("Ready", language: language))
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.inkSecondary.color)
            } else if needsServiceRestart {
                Button(ui("Restart service", language: language)) {
                    run { try await model.restartDaemonIfIdle() }
                }
                .buttonStyle(.plain)
                .font(StudioTypography.caption)
                .foregroundStyle(palette.statusWarning.color)
            } else {
                Button(ui("Grant", language: language), action: onGrant)
                    .buttonStyle(.plain)
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.accentInk.color)

                Button(action: onOpenSettings) {
                    Image(systemName: "arrow.up.right.square")
                        .font(.system(size: 10))
                        .foregroundStyle(palette.inkSecondary.color)
                }
                .buttonStyle(.plain)
                .help(ui("Open System Settings", language: language))
                .accessibilityLabel(ui("Open System Settings", language: language))
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 5)
        .background(palette.surfaceElevated.color, in: Capsule(style: .continuous))
        .overlay(Capsule(style: .continuous).strokeBorder(palette.borderHairline.color, lineWidth: 1))
    }
}

private struct EmptyQuickPresetCard: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let title: String
    let size: PixelSize
    let isFeatured: Bool
    let disabled: Bool
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Button(action: action) {
            VStack(spacing: StudioSpacing.xs) {
                DisplayStageGlyph(
                    size: size,
                    maxWidth: 48,
                    maxHeight: 32,
                    isHovered: hovered,
                    isActive: false,
                    isOffline: false
                )
                .frame(height: 38)

                VStack(spacing: 2) {
                    Text(verbatim: title)
                        .font(StudioTypography.bodySemibold)
                        .foregroundStyle(isFeatured && hovered ? palette.accentInk.color : palette.inkPrimary.color)
                        .lineLimit(1)
                    Text(verbatim: size.label)
                        .studioMicroMetricStyle()
                        .foregroundStyle(palette.inkSecondary.color)
                        .lineLimit(1)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 10)
            .frame(width: 112)
            .studioCardSurface(isHovered: hovered, isHighlighted: isFeatured && hovered, cornerRadius: StudioRadius.hud)
            .opacity(disabled ? 0.55 : 1)
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .onHover { isOver in
            withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                hovered = isOver
            }
        }
    }
}

private struct EmptyCustomPresetCard: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let title: String
    let disabled: Bool
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Button(action: action) {
            VStack(spacing: StudioSpacing.xs) {
                ZStack {
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .strokeBorder(
                            hovered ? palette.accentBorder.color : palette.borderStrong.color,
                            style: StrokeStyle(lineWidth: 1.2, dash: [4, 3])
                        )
                        .frame(width: 42, height: 30)
                    Image(systemName: "slider.horizontal.3")
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(hovered ? palette.accentInk.color : palette.inkSecondary.color)
                }
                .frame(height: 38)

                VStack(spacing: 2) {
                    Text(verbatim: title)
                        .font(StudioTypography.bodySemibold)
                        .foregroundStyle(hovered ? palette.accentInk.color : palette.inkPrimary.color)
                        .lineLimit(1)
                    Text(verbatim: "640–3840")
                        .studioMicroMetricStyle()
                        .foregroundStyle(palette.inkTertiary.color)
                        .lineLimit(1)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 10)
            .frame(width: 106)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.hud, style: .continuous)
                    .fill(hovered ? palette.surfaceElevated.color : palette.surfaceStage.color.opacity(0.65))
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.hud, style: .continuous)
                    .strokeBorder(hovered ? palette.borderStrong.color : palette.borderHairline.color, lineWidth: 1)
            )
            .opacity(disabled ? 0.55 : 1)
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .onHover { isOver in
            withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                hovered = isOver
            }
        }
    }
}

// MARK: - Sidebar (2–6 Displays in Stage Mode)

private struct DisplaySidebar: View {
    @ObservedObject var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let sessions: [DisplaySession]
    let selectedID: UUID
    let onTriggerShutter: () -> Void
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    @State private var addButtonHovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        let tiles = VStack(spacing: 10) {
            ForEach(Array(sessions.enumerated()), id: \.element.id) { index, session in
                SidebarDisplayTile(
                    session: session,
                    index: index,
                    isSelected: session.id == selectedID,
                    isPoppedOut: model.popoutSessionIDs.contains(session.id),
                    isSavingScreenshot: model.savingScreenshots.contains(session.id),
                    screenRecordingGranted: model.localScreenRecordingGranted,
                    stream: model.streamHub.stream(for: session),
                    onSelect: { model.selectedSessionID = session.id },
                    onPopOut: {
                        model.selectedSessionID = session.id
                        model.showPreview(session)
                    },
                    onSaveScreenshot: {
                        onTriggerShutter()
                        run { try await model.screenshot(session) }
                    },
                    onCopyScreenshot: {
                        onTriggerShutter()
                        run { try await model.copyScreenshot(session) }
                    },
                    onMoveWindow: { model.openMoveWindowPopover(for: session.id) },
                    onExtendLease: { run { try await model.renew(session, adding: 1800) } },
                    onCopyID: { model.copySessionID(session) },
                    onClose: { model.pendingCloseSession = session }
                )
            }
        }
        .padding(10)

        VStack(spacing: 0) {
            if animationsEnabled {
                ScrollView(.vertical) { tiles }
            } else {
                VStack(spacing: 0) {
                    tiles
                    Spacer(minLength: 0)
                }
            }

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            HStack(spacing: 6) {
                Text(uiFormat("%@ / %@ displays", language: language, String(sessions.count), String(DisplayRegistry.maximumDisplays)))
                    .studioMicroMetricStyle()
                    .foregroundStyle(palette.inkSecondary.color)
                Spacer()
                Button {
                    model.newDisplay = true
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 11, weight: .semibold))
                        .frame(width: 24, height: 24)
                        .foregroundStyle(model.canCreateDisplay ? palette.inkPrimary.color : palette.inkTertiary.color.opacity(0.5))
                        .background(
                            (model.canCreateDisplay && addButtonHovered) ? palette.surfaceSubtle.color : .clear,
                            in: RoundedRectangle(cornerRadius: 6, style: .continuous)
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .strokeBorder(
                                    (model.canCreateDisplay && addButtonHovered) ? palette.borderHairline.color : .clear,
                                    lineWidth: 1
                                )
                                .allowsHitTesting(false)
                        )
                        .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(StudioTactileButtonStyle(pressScale: 0.95))
                .disabled(!model.canCreateDisplay)
                .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: addButtonHovered)
                .onHover { addButtonHovered = $0 }
                .help(ui("New display", language: language))
                .accessibilityLabel(ui("New display", language: language))
            }
            .padding(.horizontal, 12)
            .frame(height: 36)
            .background(palette.surfaceElevated.color)
        }
        .frame(width: 220)
        .background(palette.surfaceElevated.color.opacity(0.75))
    }
}

private struct SidebarDisplayTile: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let session: DisplaySession
    let index: Int
    let isSelected: Bool
    let isPoppedOut: Bool
    let isSavingScreenshot: Bool
    let screenRecordingGranted: Bool
    @ObservedObject var stream: DisplayStream
    let onSelect: () -> Void
    let onPopOut: () -> Void
    let onSaveScreenshot: () -> Void
    let onCopyScreenshot: () -> Void
    let onMoveWindow: () -> Void
    let onExtendLease: () -> Void
    let onCopyID: () -> Void
    let onClose: () -> Void

    @State private var hovered = false

    private static let thumbnailConfig = DisplayStreamSinkConfig(
        maxEdge: 360,
        fps: 2,
        showsCursor: false
    )

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(alignment: .leading, spacing: 7) {
            ZStack {
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .fill(palette.surfaceStage.color)

                if session.online && screenRecordingGranted {
                    if !stream.hasFrame {
                        DisplayStageGlyph(size: session.size, maxWidth: 84, maxHeight: 50, isHovered: hovered)
                            .opacity(0.7)
                    }
                    LiveDisplaySurfaceView(stream: stream, config: Self.thumbnailConfig)
                        .transaction { $0.animation = nil }
                        .allowsHitTesting(false)
                        .accessibilityLabel(ui("Live virtual display", language: language))
                } else {
                    DisplayStageGlyph(
                        size: session.size,
                        maxWidth: 84,
                        maxHeight: 50,
                        isOffline: !session.online
                    )
                    .opacity(session.online ? 0.85 : 0.55)
                }

                VStack {
                    HStack(spacing: 4) {
                        LiveSignalDot(tone: statusTone, pulsing: false, size: 5.5)
                        if isPoppedOut {
                            Image(systemName: "pip.enter")
                                .font(.system(size: 9, weight: .semibold))
                                .foregroundStyle(StudioPalette.dark.accentInk.color)
                        }
                        Spacer()
                        if index < DisplayRegistry.maximumDisplays {
                            Text(verbatim: "⌘\(index + 1)")
                                .font(.system(size: 9, weight: .semibold, design: .monospaced))
                                .foregroundStyle(palette.hudInkPrimary.color)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 2)
                                .background(palette.hudSurface.color, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                        }
                    }
                    .padding(6)
                    Spacer()
                }
            }
            .frame(height: 102)
            .clipShape(RoundedRectangle(cornerRadius: 7, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .strokeBorder(palette.borderHairline.color, lineWidth: 1)
                    .allowsHitTesting(false)
            )

            VStack(alignment: .leading, spacing: 3) {
                Text(verbatim: session.name)
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkPrimary.color)
                    .lineLimit(1)
                    .truncationMode(.tail)
                HStack(spacing: 6) {
                    Text(verbatim: session.size.label)
                        .studioMicroMetricStyle()
                        .foregroundStyle(palette.inkSecondary.color)
                    Spacer(minLength: 4)
                    if let expires = session.expiresAt {
                        CompactLeaseBadge(expiresAt: expires, referenceDate: session.createdAt)
                    } else if !session.online {
                        Text(ui("Offline", language: language))
                            .font(StudioTypography.microLabel)
                            .foregroundStyle(palette.statusWarning.color)
                    }
                }
            }
        }
        .padding(8)
        .studioCardSurface(isHovered: hovered, isHighlighted: isSelected, cornerRadius: StudioRadius.stage)
        .contentShape(RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous))
        .onHover { isOver in
            withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                hovered = isOver
            }
        }
        .onTapGesture { onSelect() }
        .simultaneousGesture(
            TapGesture(count: 2).onEnded {
                onSelect()
                if session.online { onPopOut() }
            }
        )
        .contextMenu {
            Button(ui("Pop out window", language: language)) { onPopOut() }
                .disabled(!session.online)
            Divider()
            Button(ui("Save screenshot…", language: language)) { onSaveScreenshot() }
                .disabled(!session.online || isSavingScreenshot)
            Button(ui("Copy screenshot", language: language)) { onCopyScreenshot() }
                .disabled(!session.online || isSavingScreenshot)
            Button(ui("Move window here…", language: language)) { onMoveWindow() }
                .disabled(!session.online)
            if session.expiresAt != nil {
                Button(ui("Extend 30 min", language: language)) { onExtendLease() }
            }
            Divider()
            Button(ui("Copy session ID", language: language)) { onCopyID() }
            Divider()
            Button(ui("Close display", language: language), role: .destructive) { onClose() }
        }
    }

    private var statusTone: StudioStatusTone {
        if !session.online || session.resolvedState == .expiring { return .warning }
        if stream.paused { return .neutral }
        return isSelected ? .accent : .live
    }
}

// MARK: - Live Stage & Bottom Status Strip

private struct LiveStageView: View {
    @ObservedObject var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let session: DisplaySession
    @ObservedObject var stream: DisplayStream
    @Binding var dismissedMismatchBanner: Bool
    let shutterOpacity: Double
    let onTriggerShutter: () -> Void
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(spacing: 0) {
            stageCanvas(palette: palette)
            Rectangle().fill(palette.borderHairline.color).frame(height: 1)
            StageStatusStrip(
                model: model,
                session: session,
                stream: stream,
                run: run
            )
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func stageCanvas(palette: StudioPalette) -> some View {
        GeometryReader { geo in
            let availW = max(1, geo.size.width - 32)
            let availH = max(1, geo.size.height - 32)
            let aspect = CGFloat(session.size.aspectRatio)
            let fittedW = (availW / availH > aspect) ? availH * aspect : availW
            let fittedH = (availW / availH > aspect) ? availH : availW / aspect

            ZStack {
                palette.surfaceCanvas.color

                ZStack {
                    palette.previewBackdrop.color

                    if session.online && stream.issue == nil {
                        LiveDisplaySurfaceView(stream: stream, config: model.stageSinkConfig)
                            .transaction { $0.animation = nil }
                            .accessibilityLabel(ui("Live virtual display", language: language))
                    } else if !session.online {
                        DisplayStageGlyph(size: session.size, maxWidth: 160, maxHeight: 96, isOffline: true)
                            .opacity(0.45)
                    }

                    if shutterOpacity > 0 {
                        Color.white
                            .opacity(shutterOpacity)
                            .allowsHitTesting(false)
                    }

                    stageStateOverlay(palette: palette)
                }
                .frame(width: max(1, fittedW.rounded()), height: max(1, fittedH.rounded()))
                .clipShape(RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous)
                        .strokeBorder(palette.borderStrong.color, lineWidth: 1)
                        .allowsHitTesting(false)
                )
                .shadow(
                    color: palette.shadowColor.color.opacity(palette.isDark ? 0.50 : 0.14),
                    radius: 18,
                    x: 0,
                    y: 6
                )
                .contextMenu {
                    stageContextMenu
                }

                if model.hasDaemonRecordingMismatch
                    && !dismissedMismatchBanner
                    && session.online
                    && stream.issue == nil {
                    VStack {
                        HStack {
                            Spacer()
                            mismatchBanner(palette: palette)
                        }
                        .padding(14)
                        Spacer()
                    }
                }
            }
            .frame(width: geo.size.width, height: geo.size.height)
        }
    }

    @ViewBuilder
    private func stageStateOverlay(palette: StudioPalette) -> some View {
        if !session.online {
            offlineCard(palette: palette)
        } else if let issue = stream.issue {
            if issue.code == .recordingPermission {
                permissionCard(palette: palette)
            } else {
                errorCard(issue, palette: palette)
            }
        } else if stream.paused {
            pausedCard(palette: palette)
        } else if stream.connecting && !stream.hasFrame {
            HStack(spacing: 8) {
                ProgressView().controlSize(.small).colorScheme(.dark)
                Text(ui("Connecting to display…", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.hudInkPrimary.color)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9)
            .background(palette.hudSurface.color, in: Capsule(style: .continuous))
            .overlay(Capsule(style: .continuous).strokeBorder(palette.hudBorder.color, lineWidth: 1))
        }
    }

    private func offlineCard(palette: StudioPalette) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(StudioPalette.dark.statusWarning.color)
                .accessibilityHidden(true)
            Text(ui("This display is offline", language: language))
                .font(StudioTypography.cardTitle)
                .foregroundStyle(palette.hudInkPrimary.color)
            Text(ui("Recreate it with the same name and resolution, or close it.", language: language))
                .font(StudioTypography.captionRegular)
                .foregroundStyle(palette.hudInkSecondary.color)
                .multilineTextAlignment(.center)
            HStack(spacing: 8) {
                Button(ui("Recreate", language: language)) {
                    run { try await model.recreate(session) }
                }
                .buttonStyle(StudioPrimaryButtonStyle(compact: true))
                .disabled(model.creating)
                Button(ui("Close display", language: language)) {
                    model.pendingCloseSession = session
                }
                .buttonStyle(StageHUDSecondaryButtonStyle())
            }
        }
        .padding(22)
        .frame(maxWidth: 340)
        .background(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).fill(palette.hudSurface.color))
        .overlay(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).strokeBorder(palette.hudBorder.color, lineWidth: 1))
        .padding(20)
    }

    private func permissionCard(palette: StudioPalette) -> some View {
        VStack(spacing: 12) {
            ZStack {
                Circle()
                    .fill(StudioPalette.dark.statusWarningSoft.color)
                    .frame(width: 44, height: 44)
                Image(systemName: "record.circle")
                    .font(.system(size: 18, weight: .medium))
                    .foregroundStyle(StudioPalette.dark.statusWarning.color)
            }
            .accessibilityHidden(true)

            Text(ui("Screen Recording permission required", language: language))
                .font(StudioTypography.cardTitle)
                .foregroundStyle(palette.hudInkPrimary.color)
                .multilineTextAlignment(.center)
            Text(ui("Allow AgentScreen to display live virtual screens right here.", language: language))
                .font(StudioTypography.captionRegular)
                .foregroundStyle(palette.hudInkSecondary.color)
                .multilineTextAlignment(.center)
            HStack(spacing: 8) {
                Button(ui("Allow screen recording", language: language)) {
                    stream.requestPermission()
                    model.refreshLocalPermissions()
                }
                .buttonStyle(StudioPrimaryButtonStyle(compact: true))
                Button(ui("Open System Settings", language: language)) {
                    stream.openScreenRecordingSettings()
                }
                .buttonStyle(StageHUDSecondaryButtonStyle())
            }
            Button(ui("Check again", language: language)) {
                model.retryAllStreams()
            }
            .buttonStyle(StageHUDSecondaryButtonStyle())
            Text(ui("You may need to quit and reopen AgentScreen after enabling access.", language: language))
                .font(StudioTypography.captionRegular)
                .foregroundStyle(palette.hudInkSecondary.color.opacity(0.8))
                .multilineTextAlignment(.center)
        }
        .padding(22)
        .frame(maxWidth: 380)
        .background(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).fill(palette.hudSurface.color))
        .overlay(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).strokeBorder(palette.hudBorder.color, lineWidth: 1))
        .padding(20)
    }

    private func errorCard(_ issue: DisplayFailure, palette: StudioPalette) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 22, weight: .light))
                .foregroundStyle(StudioPalette.dark.statusWarning.color)
                .accessibilityHidden(true)
            Text(issue.localizedDescription)
                .font(StudioTypography.body)
                .foregroundStyle(palette.hudInkSecondary.color)
                .multilineTextAlignment(.center)
            Button(ui("Try again", language: language)) {
                stream.retry()
            }
            .buttonStyle(StageHUDSecondaryButtonStyle())
        }
        .padding(20)
        .frame(maxWidth: 340)
        .background(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).fill(palette.hudSurface.color))
        .overlay(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).strokeBorder(palette.hudBorder.color, lineWidth: 1))
        .padding(20)
    }

    private func pausedCard(palette: StudioPalette) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "pause.fill")
                .font(.system(size: 20, weight: .medium))
                .foregroundStyle(palette.hudInkSecondary.color)
                .accessibilityHidden(true)
            Text(ui("Paused", language: language))
                .font(StudioTypography.sectionTitle)
                .foregroundStyle(palette.hudInkPrimary.color)
            Button(ui("Resume", language: language)) {
                model.setPaused(false, for: session)
            }
            .buttonStyle(StudioPrimaryButtonStyle(compact: true))
        }
        .padding(20)
        .background(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).fill(palette.hudSurface.color))
        .overlay(RoundedRectangle(cornerRadius: StudioRadius.card, style: .continuous).strokeBorder(palette.hudBorder.color, lineWidth: 1))
    }

    private func mismatchBanner(palette: StudioPalette) -> some View {
        HStack(spacing: 6) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 10))
                .foregroundStyle(StudioPalette.dark.statusWarning.color)
            Text(ui("Screenshots need service restart", language: language))
                .font(StudioTypography.caption)
                .foregroundStyle(palette.hudInkPrimary.color)
            Button {
                dismissedMismatchBanner = true
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 9, weight: .bold))
                    .foregroundStyle(palette.hudInkSecondary.color)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(ui("Dismiss", language: language))
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(palette.hudSurface.color, in: Capsule(style: .continuous))
        .overlay(Capsule(style: .continuous).strokeBorder(StudioPalette.dark.statusWarning.color.opacity(0.45), lineWidth: 1))
        .help(ui("The background service started before Screen Recording was granted. Close displays and restart the service if screenshots fail.", language: language))
    }

    @ViewBuilder
    private var stageContextMenu: some View {
        Button(ui("Pop out window", language: language)) { model.showPreview(session) }
            .disabled(!session.online)

        Button(ui(stream.paused ? "Resume" : "Pause", language: language)) {
            model.togglePaused(for: session)
        }
        .disabled(!session.online)

        Divider()

        Button(ui("Save screenshot…", language: language)) {
            onTriggerShutter()
            run { try await model.screenshot(session) }
        }
        .disabled(!session.online || model.savingScreenshots.contains(session.id))

        Button(ui("Copy screenshot", language: language)) {
            onTriggerShutter()
            run { try await model.copyScreenshot(session) }
        }
        .disabled(!session.online || model.savingScreenshots.contains(session.id))

        Button(ui("Move window here…", language: language)) {
            model.openMoveWindowPopover(for: session.id)
        }
        .disabled(!session.online)

        if session.expiresAt != nil {
            Button(ui("Extend 30 min", language: language)) {
                run { try await model.renew(session, adding: 1800) }
            }
        }

        Divider()

        Button(ui("Copy session ID", language: language)) {
            model.copySessionID(session)
        }

        Divider()

        Button(ui("Close display", language: language), role: .destructive) {
            model.pendingCloseSession = session
        }
    }
}

private struct StageStatusStrip: View {
    @ObservedObject var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let session: DisplaySession
    @ObservedObject var stream: DisplayStream
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    @State private var showLocalStreamPopover = false
    @State private var pillHovered = false
    @State private var copiedID = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        HStack(spacing: 10) {
            leftStatus(palette: palette)
            Spacer(minLength: 8)
            rightActions(palette: palette)
        }
        .padding(.horizontal, 12)
        .frame(height: 34)
        .background(palette.surfaceElevated.color)
    }

    private func leftStatus(palette: StudioPalette) -> some View {
        HStack(spacing: 8) {
            streamStatusPill(palette: palette)
                .popover(isPresented: $showLocalStreamPopover, arrowEdge: .top) {
                    StreamSettingsPopover(
                        model: model,
                        session: session,
                        stream: stream,
                        isPresented: $showLocalStreamPopover,
                        run: run
                    )
                }

            if let placementText = relativePlacementLabel {
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 8) {
                        Text(verbatim: "·")
                            .foregroundStyle(palette.inkTertiary.color)
                            .accessibilityHidden(true)
                        Text(verbatim: placementText)
                            .font(StudioTypography.captionRegular)
                            .foregroundStyle(palette.inkSecondary.color)
                            .lineLimit(1)
                            .fixedSize(horizontal: true, vertical: false)
                    }
                    EmptyView()
                }
            }
        }
    }

    private func streamStatusPill(palette: StudioPalette) -> some View {
        Button {
            showLocalStreamPopover.toggle()
        } label: {
            HStack(spacing: 6) {
                LiveSignalDot(
                    tone: statusTone,
                    pulsing: session.online && !stream.paused && stream.issue == nil,
                    size: 5.5
                )
                Text(verbatim: streamSummaryText)
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkPrimary.color)
                    .monospacedDigit()
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(
                (pillHovered || showLocalStreamPopover) ? palette.surfaceSubtle.color : palette.surfaceStage.color,
                in: Capsule(style: .continuous)
            )
            .overlay(
                Capsule(style: .continuous)
                    .strokeBorder(
                        (pillHovered || showLocalStreamPopover) ? palette.borderStrong.color : palette.borderHairline.color,
                        lineWidth: 1
                    )
                    .allowsHitTesting(false)
            )
            .contentShape(Capsule(style: .continuous))
        }
        .buttonStyle(StudioTactileButtonStyle(pressScale: 0.97))
        .fixedSize(horizontal: true, vertical: false)
        .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: pillHovered)
        .onHover { pillHovered = $0 }
        .help(ui("Stream settings", language: language))
    }

    private func rightActions(palette: StudioPalette) -> some View {
        HStack(spacing: 8) {
            if let expires = session.expiresAt {
                leaseCountdown(expiresAt: expires, palette: palette)

                Button {
                    run { try await model.renew(session, adding: 1800) }
                } label: {
                    Text(ui("+30m", language: language))
                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(palette.accentInk.color)
                        .padding(.horizontal, 8)
                        .frame(height: 22)
                        .background(palette.accentSoft.color, in: Capsule(style: .continuous))
                        .overlay(
                            Capsule(style: .continuous)
                                .strokeBorder(palette.accentBorder.color, lineWidth: 1)
                                .allowsHitTesting(false)
                        )
                        .contentShape(Capsule(style: .continuous))
                }
                .buttonStyle(StudioTactileButtonStyle(pressScale: 0.96))
                .fixedSize(horizontal: true, vertical: false)
                .help(ui("Extend 30 min", language: language))
            } else {
                Text(ui("No limit", language: language))
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.inkTertiary.color)
                    .fixedSize(horizontal: true, vertical: false)
            }

            SmallIconActionButton(
                systemImage: copiedID ? "checkmark" : "doc.on.doc",
                highlighted: copiedID,
                help: ui("Copy session ID", language: language)
            ) {
                model.copySessionID(session)
                copiedID = true
                if animationsEnabled {
                    Task {
                        try? await Task.sleep(for: .milliseconds(1400))
                        copiedID = false
                    }
                }
            }
            .scaleEffect(
                copiedID && MotionTokens.allowsSpatialMotion(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)
                    ? 1.06
                    : 1.0
            )
            .studioAnimation(.bouncyMicro, value: copiedID)

            SmallIconActionButton(
                systemImage: "trash",
                destructiveHover: true,
                help: ui("Close display", language: language)
            ) {
                model.pendingCloseSession = session
            }
        }
    }

    @ViewBuilder
    private func leaseCountdown(expiresAt: Date, palette: StudioPalette) -> some View {
        if !animationsEnabled {
            let ref = session.createdAt ?? Date()
            let lease = DisplayUXMath.remainingLeaseLabel(expiresAt: expiresAt, now: ref)
            leaseLabelView(lease: lease, palette: palette)
        } else {
            TimelineView(.periodic(from: .now, by: 1)) { context in
                let lease = DisplayUXMath.remainingLeaseLabel(expiresAt: expiresAt, now: context.date)
                leaseLabelView(lease: lease, palette: palette)
            }
        }
    }

    private func leaseLabelView(
        lease: (text: String, isExpiring: Bool, isWarning: Bool),
        palette: StudioPalette
    ) -> some View {
        HStack(spacing: 4) {
            Image(systemName: "clock")
                .font(.system(size: 10))
            Text(verbatim: lease.isExpiring ? ui("Expiring…", language: language) : lease.text)
                .studioMetricStyle()
        }
        .foregroundStyle(lease.isWarning ? palette.statusWarning.color : palette.inkSecondary.color)
        .fixedSize(horizontal: true, vertical: false)
        .accessibilityLabel(ui("Time remaining", language: language))
        .accessibilityValue(lease.isExpiring ? ui("Expiring…", language: language) : lease.text)
    }

    private var statusTone: StudioStatusTone {
        if !session.online || stream.issue != nil { return .warning }
        if stream.paused { return .neutral }
        return .live
    }

    private var streamSummaryText: String {
        if !session.online { return ui("Offline", language: language) }
        if stream.paused { return ui("Paused", language: language) }
        if stream.issue != nil { return ui("Stream unavailable", language: language) }
        let mode = ui(model.stageNativeSize ? "Native" : "Auto", language: language)
        return "\(ui("Live", language: language)) · \(model.stageFPS) FPS · \(mode)"
    }

    private var relativePlacementLabel: String? {
        guard let bounds = session.bounds else { return nil }
        let reference: DisplayRect
        if model.isFixtureMode {
            reference = DisplayRect(x: 0, y: 0, width: 1440, height: 900)
        } else {
            let mainRect = CGDisplayBounds(CGMainDisplayID())
            guard mainRect.width > 0, mainRect.height > 0 else { return nil }
            reference = DisplayRect(
                x: Int(mainRect.minX.rounded()),
                y: Int(mainRect.minY.rounded()),
                width: Int(mainRect.width.rounded()),
                height: Int(mainRect.height.rounded())
            )
        }
        switch DisplayUXMath.relativePlacement(of: bounds, relativeTo: reference) {
        case .right: return ui("Right of main screen", language: language)
        case .left: return ui("Left of main screen", language: language)
        case .above: return ui("Above main screen", language: language)
        case .below: return ui("Below main screen", language: language)
        case .secondary: return ui("Secondary display", language: language)
        }
    }
}

private struct SmallIconActionButton: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    let systemImage: String
    var highlighted: Bool = false
    var destructiveHover: Bool = false
    var disabled: Bool = false
    let help: String
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Button(action: action) {
            Image(systemName: systemImage)
                .font(.system(size: 11, weight: .medium))
                .frame(width: 24, height: 22)
                .foregroundStyle(foregroundColor(palette: palette))
                .background(
                    (!disabled && hovered) ? palette.surfaceSubtle.color : .clear,
                    in: RoundedRectangle(cornerRadius: 5, style: .continuous)
                )
                .contentShape(RoundedRectangle(cornerRadius: 5, style: .continuous))
        }
        .buttonStyle(StudioTactileButtonStyle(pressScale: 0.95))
        .disabled(disabled)
        .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
        .onHover { hovered = $0 }
        .help(help)
        .accessibilityLabel(help)
    }

    private func foregroundColor(palette: StudioPalette) -> Color {
        if disabled { return palette.inkTertiary.color.opacity(0.45) }
        if hovered && destructiveHover { return palette.statusDanger.color }
        if highlighted { return palette.accentInk.color }
        if hovered { return palette.inkPrimary.color }
        return palette.inkSecondary.color
    }
}

// MARK: - Wall / Multiview Layout (Eager Grid for Deterministic Snapshots)

private struct DisplayWallView: View {
    @ObservedObject var model: Dashboard
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    let sessions: [DisplaySession]
    let onTriggerShutter: () -> Void
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    var body: some View {
        ZStack(alignment: .bottom) {
            GeometryReader { geo in
                let columns = DisplayUXMath.gridColumnCount(
                    displayCount: sessions.count,
                    containerWidth: Double(geo.size.width),
                    containerHeight: Double(geo.size.height)
                )
                let rows = max(1, Int(ceil(Double(sessions.count) / Double(columns))))
                let outerPadding: CGFloat = 16
                let spacing: CGFloat = 12
                let availableHeight = max(
                    210,
                    geo.size.height - outerPadding * 2 - CGFloat(rows - 1) * spacing
                )
                let tileHeight = max(210, (availableHeight / CGFloat(rows)).rounded(.down))
                let chunked: [[DisplaySession]] = stride(from: 0, to: sessions.count, by: columns).map { start in
                    Array(sessions[start..<min(start + columns, sessions.count)])
                }

                let eagerGrid = VStack(spacing: spacing) {
                    ForEach(Array(chunked.enumerated()), id: \.offset) { _, row in
                        HStack(spacing: spacing) {
                            ForEach(row) { session in
                                WallDisplayTile(
                                    session: session,
                                    isSelected: session.id == model.selectedSession?.id,
                                    isPoppedOut: model.popoutSessionIDs.contains(session.id),
                                    isSavingScreenshot: model.savingScreenshots.contains(session.id),
                                    screenRecordingGranted: model.localScreenRecordingGranted,
                                    showsCursor: model.stageShowsCursor,
                                    stream: model.streamHub.stream(for: session),
                                    onSelect: { model.selectedSessionID = session.id },
                                    onFocusStage: {
                                        model.selectedSessionID = session.id
                                        model.layoutMode = .stage
                                    },
                                    onPopOut: {
                                        model.selectedSessionID = session.id
                                        model.showPreview(session)
                                    },
                                    onSaveScreenshot: {
                                        onTriggerShutter()
                                        run { try await model.screenshot(session) }
                                    },
                                    onCopyScreenshot: {
                                        onTriggerShutter()
                                        run { try await model.copyScreenshot(session) }
                                    },
                                    onMoveWindow: { model.openMoveWindowPopover(for: session.id) },
                                    onExtendLease: { run { try await model.renew(session, adding: 1800) } },
                                    onRecreate: { run { try await model.recreate(session) } },
                                    onRequestPermission: {
                                        model.requestScreenRecordingPermission()
                                        model.retryAllStreams()
                                    },
                                    onOpenScreenRecordingSettings: {
                                        SystemPermissions.openScreenRecordingSettings()
                                    },
                                    onResume: { model.setPaused(false, for: session) },
                                    onCopyID: { model.copySessionID(session) },
                                    onClose: { model.pendingCloseSession = session }
                                )
                                .frame(maxWidth: .infinity)
                                .frame(height: tileHeight)
                            }
                            if row.count < columns {
                                ForEach(0..<(columns - row.count), id: \.self) { _ in
                                    Color.clear.frame(maxWidth: .infinity)
                                }
                            }
                        }
                    }
                }
                .padding(outerPadding)

                if animationsEnabled {
                    ScrollView { eagerGrid }
                } else {
                    VStack(spacing: 0) {
                        eagerGrid
                        Spacer(minLength: 0)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

private struct WallDisplayTile: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let session: DisplaySession
    let isSelected: Bool
    let isPoppedOut: Bool
    let isSavingScreenshot: Bool
    let screenRecordingGranted: Bool
    let showsCursor: Bool
    @ObservedObject var stream: DisplayStream
    let onSelect: () -> Void
    let onFocusStage: () -> Void
    let onPopOut: () -> Void
    let onSaveScreenshot: () -> Void
    let onCopyScreenshot: () -> Void
    let onMoveWindow: () -> Void
    let onExtendLease: () -> Void
    let onRecreate: () -> Void
    let onRequestPermission: () -> Void
    let onOpenScreenRecordingSettings: () -> Void
    let onResume: () -> Void
    let onCopyID: () -> Void
    let onClose: () -> Void

    @State private var hovered = false

    private var wallConfig: DisplayStreamSinkConfig {
        DisplayStreamSinkConfig(maxEdge: 960, fps: 12, showsCursor: showsCursor)
    }

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(spacing: 0) {
            ZStack {
                palette.previewBackdrop.color

                if session.online && screenRecordingGranted {
                    if !stream.hasFrame {
                        DisplayStageGlyph(size: session.size, maxWidth: 120, maxHeight: 68)
                            .opacity(0.6)
                    }
                    if stream.issue == nil {
                        LiveDisplaySurfaceView(stream: stream, config: wallConfig)
                            .transaction { $0.animation = nil }
                            .allowsHitTesting(false)
                            .accessibilityLabel(ui("Live virtual display", language: language))
                    }

                    if let issue = stream.issue {
                        wallOverlayPill(
                            palette: palette,
                            icon: issue.code == .recordingPermission ? "record.circle" : "exclamationmark.triangle",
                            text: ui(
                                issue.code == .recordingPermission
                                    ? "Screen Recording required"
                                    : "Stream unavailable",
                                language: language
                            ),
                            actionTitle: ui(
                                issue.code == .recordingPermission
                                    ? "Allow screen recording"
                                    : "Try again",
                                language: language
                            ),
                            action: {
                                if issue.code == .recordingPermission {
                                    onRequestPermission()
                                } else {
                                    stream.retry()
                                }
                            },
                            secondaryTitle: issue.code == .recordingPermission ? ui("Open System Settings", language: language) : nil,
                            secondaryAction: issue.code == .recordingPermission ? onOpenScreenRecordingSettings : nil
                        )
                    } else if stream.paused {
                        wallOverlayPill(
                            palette: palette,
                            icon: "pause.fill",
                            text: ui("Paused", language: language),
                            actionTitle: ui("Resume", language: language),
                            action: onResume
                        )
                    }
                } else if !session.online {
                    DisplayStageGlyph(size: session.size, maxWidth: 120, maxHeight: 68, isOffline: true)
                        .opacity(0.45)
                    wallOverlayPill(
                        palette: palette,
                        icon: "exclamationmark.triangle",
                        text: ui("Offline", language: language),
                        actionTitle: ui("Recreate", language: language),
                        action: onRecreate
                    )
                } else {
                    DisplayStageGlyph(size: session.size, maxWidth: 120, maxHeight: 68)
                        .opacity(0.5)
                    wallOverlayPill(
                        palette: palette,
                        icon: "record.circle",
                        text: ui("Screen Recording required", language: language),
                        actionTitle: ui("Allow screen recording", language: language),
                        action: onRequestPermission,
                        secondaryTitle: ui("Open System Settings", language: language),
                        secondaryAction: onOpenScreenRecordingSettings
                    )
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .clipped()

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            HStack(spacing: 8) {
                LiveSignalDot(tone: statusTone, pulsing: false, size: 5.5)
                Text(verbatim: session.name)
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkPrimary.color)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .layoutPriority(1)
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 6) {
                        Text(verbatim: session.size.label)
                            .studioMicroMetricStyle()
                            .foregroundStyle(palette.inkSecondary.color)
                            .fixedSize()
                        if let expires = session.expiresAt {
                            CompactLeaseBadge(expiresAt: expires, referenceDate: session.createdAt)
                        }
                    }
                    Text(verbatim: session.size.label)
                        .studioMicroMetricStyle()
                        .foregroundStyle(palette.inkSecondary.color)
                        .fixedSize()
                    EmptyView()
                }

                Spacer(minLength: 6)

                HStack(spacing: 4) {
                    SmallIconActionButton(
                        systemImage: "rectangle",
                        help: ui("Focus in Stage", language: language),
                        action: onFocusStage
                    )
                    SmallIconActionButton(
                        systemImage: "pip.enter",
                        highlighted: isPoppedOut,
                        disabled: !session.online,
                        help: ui("Pop out window", language: language),
                        action: onPopOut
                    )
                    SmallIconActionButton(
                        systemImage: "camera",
                        disabled: !session.online || isSavingScreenshot,
                        help: ui("Save screenshot…", language: language),
                        action: onSaveScreenshot
                    )
                    SmallIconActionButton(
                        systemImage: "trash",
                        destructiveHover: true,
                        help: ui("Close display", language: language),
                        action: onClose
                    )
                }
            }
            .padding(.horizontal, 10)
            .frame(height: 36)
            .background(palette.surfaceElevated.color)
        }
        .clipShape(RoundedRectangle(cornerRadius: StudioRadius.hud, style: .continuous))
        .studioCardSurface(isHovered: hovered, isHighlighted: isSelected, cornerRadius: StudioRadius.hud)
        .contentShape(RoundedRectangle(cornerRadius: StudioRadius.hud, style: .continuous))
        .onHover { isOver in
            withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                hovered = isOver
            }
        }
        .onTapGesture { onSelect() }
        .simultaneousGesture(TapGesture(count: 2).onEnded { onFocusStage() })
        .contextMenu {
            Button(ui("Focus in Stage", language: language)) { onFocusStage() }
            Button(ui("Pop out window", language: language)) { onPopOut() }
                .disabled(!session.online)
            Divider()
            Button(ui("Save screenshot…", language: language)) { onSaveScreenshot() }
                .disabled(!session.online || isSavingScreenshot)
            Button(ui("Copy screenshot", language: language)) { onCopyScreenshot() }
                .disabled(!session.online || isSavingScreenshot)
            Button(ui("Move window here…", language: language)) { onMoveWindow() }
                .disabled(!session.online)
            if session.expiresAt != nil {
                Button(ui("Extend 30 min", language: language)) { onExtendLease() }
            }
            Divider()
            Button(ui("Copy session ID", language: language)) { onCopyID() }
            Divider()
            Button(ui("Close display", language: language), role: .destructive) { onClose() }
        }
    }

    private var statusTone: StudioStatusTone {
        if !session.online || session.resolvedState == .expiring { return .warning }
        if stream.paused { return .neutral }
        return isSelected ? .accent : .live
    }

    private func wallOverlayPill(
        palette: StudioPalette,
        icon: String,
        text: String,
        actionTitle: String,
        action: @escaping () -> Void,
        secondaryTitle: String? = nil,
        secondaryAction: (() -> Void)? = nil
    ) -> some View {
        VStack(spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: icon)
                    .font(.system(size: 12))
                    .foregroundStyle(StudioPalette.dark.statusWarning.color)
                Text(verbatim: text)
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.hudInkPrimary.color)
            }
            HStack(spacing: 6) {
                Button(actionTitle, action: action)
                    .buttonStyle(StageHUDSecondaryButtonStyle())
                if let secondaryTitle, let secondaryAction {
                    Button(secondaryTitle, action: secondaryAction)
                        .buttonStyle(StageHUDSecondaryButtonStyle())
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous).fill(palette.hudSurface.color))
        .overlay(RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous).strokeBorder(palette.hudBorder.color, lineWidth: 1))
    }
}

// MARK: - Stream Settings Popover

private struct StreamSettingsPopover: View {
    @ObservedObject var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let session: DisplaySession
    @ObservedObject var stream: DisplayStream
    @Binding var isPresented: Bool
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    @Namespace private var fpsNamespace

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(alignment: .leading, spacing: 12) {
            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Frame rate", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkSecondary.color)

                HStack(spacing: 2) {
                    ForEach([15, 30, 60], id: \.self) { rate in
                        let selected = model.stageFPS == rate
                        Button {
                            withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                                model.stageFPS = rate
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
                                            .matchedGeometryEffect(id: "stage-fps", in: fpsNamespace)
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

            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    Text(ui("Native resolution", language: language))
                        .font(StudioTypography.caption)
                        .foregroundStyle(palette.inkPrimary.color)
                    Spacer()
                    StudioSwitch(isOn: $model.stageNativeSize)
                }
                HStack {
                    Text(ui("Show cursor", language: language))
                        .font(StudioTypography.caption)
                        .foregroundStyle(palette.inkPrimary.color)
                    Spacer()
                    StudioSwitch(isOn: $model.stageShowsCursor)
                }
            }

            Button {
                model.togglePaused(for: session)
            } label: {
                Label(
                    ui(stream.paused ? "Resume" : "Pause", language: language),
                    systemImage: stream.paused ? "play.fill" : "pause.fill"
                )
                .frame(maxWidth: .infinity)
            }
            .buttonStyle(StudioSecondaryButtonStyle(compact: true))
            .disabled(!session.online)

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Lease", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkSecondary.color)
                if session.expiresAt != nil {
                    HStack(spacing: 8) {
                        Button {
                            isPresented = false
                            run { try await model.renew(session, adding: 1800) }
                        } label: {
                            Text(ui("+30m", language: language))
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(StudioSecondaryButtonStyle(compact: true))

                        Button {
                            isPresented = false
                            run { try await model.renew(session, adding: 3600) }
                        } label: {
                            Text(ui("+1h", language: language))
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(StudioSecondaryButtonStyle(compact: true))
                    }
                } else {
                    Text(ui("No limit", language: language))
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(palette.inkTertiary.color)
                }
            }

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            VStack(alignment: .leading, spacing: 2) {
                HoverPopoverActionRow(title: ui("Copy session ID", language: language), systemImage: "doc.on.doc") {
                    isPresented = false
                    model.copySessionID(session)
                }
                HoverPopoverActionRow(title: ui("Copy screenshot command", language: language), systemImage: "terminal") {
                    isPresented = false
                    model.copyCLISnippet(
                        "agentscreen screenshot \(session.id.uuidString) --output screenshot.png",
                        label: ui("screenshot command", language: language)
                    )
                }
                HoverPopoverActionRow(title: ui("Copy move command", language: language), systemImage: "terminal") {
                    isPresented = false
                    model.copyCLISnippet(
                        "agentscreen move \(session.id.uuidString) --pid <PID>",
                        label: ui("move command", language: language)
                    )
                }
            }

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            HoverPopoverActionRow(
                title: ui("Close display", language: language),
                systemImage: "trash",
                destructive: true
            ) {
                isPresented = false
                model.pendingCloseSession = session
            }
        }
        .padding(14)
        .frame(width: 252)
        .background(palette.surfaceElevated.color)
    }
}

private struct HoverPopoverActionRow: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    let title: String
    let systemImage: String
    var destructive: Bool = false
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Button(action: action) {
            HStack(spacing: 7) {
                Image(systemName: systemImage)
                    .font(.system(size: 11))
                    .foregroundStyle(destructive ? palette.statusDanger.color : palette.inkSecondary.color)
                    .frame(width: 14)
                Text(verbatim: title)
                    .font(StudioTypography.caption)
                    .foregroundStyle(destructive ? palette.statusDanger.color : palette.inkPrimary.color)
                Spacer()
            }
            .padding(.horizontal, 6)
            .padding(.vertical, 5)
            .background(
                hovered
                    ? (destructive ? palette.statusDangerSoft.color : palette.surfaceSubtle.color)
                    : .clear,
                in: RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
            )
            .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
        }
        .buttonStyle(StudioTactileButtonStyle(pressScale: 0.98))
        .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
        .onHover { hovered = $0 }
    }
}

// MARK: - Move Window Popover (Preserving 100% of WindowInventory Workflow)

private struct MoveWindowPopover: View {
    @ObservedObject var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language

    let session: DisplaySession
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    @State private var allWindows: [MovableWindow] = []
    @State private var appIcons: [pid_t: NSImage] = [:]
    @State private var loading = true

    private var destination: DisplayRect? {
        session.visibleBounds ?? session.bounds
    }

    private var windowsOnDisplay: [MovableWindow] {
        WindowInventory.windows(on: session, from: allWindows)
    }

    private var otherWindows: [MovableWindow] {
        let onIDs = Set(windowsOnDisplay.map(\.id))
        return allWindows.filter { !onIDs.contains($0.id) }
    }

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(ui("Move window here", language: language))
                    .font(StudioTypography.bodySemibold)
                    .foregroundStyle(palette.inkPrimary.color)
                Spacer()
                SmallIconActionButton(
                    systemImage: "arrow.clockwise",
                    disabled: loading,
                    help: ui("Refresh", language: language)
                ) {
                    Task { await reloadWindows() }
                }
            }

            if !model.localAccessibilityGranted || model.doctor?.accessibilityGranted == false {
                accessibilityBanner(palette: palette)
            }

            if loading {
                HStack {
                    Spacer()
                    ProgressView().controlSize(.small)
                    Spacer()
                }
                .frame(height: 120)
            } else if allWindows.isEmpty {
                Text(ui("No open app windows found.", language: language))
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.inkSecondary.color)
                    .frame(maxWidth: .infinity, minHeight: 80)
            } else {
                ScrollView(.vertical) {
                    VStack(alignment: .leading, spacing: 10) {
                        if !windowsOnDisplay.isEmpty {
                            VStack(alignment: .leading, spacing: 4) {
                                Text(ui("On this display", language: language))
                                    .font(StudioTypography.caption)
                                    .foregroundStyle(palette.inkSecondary.color)
                                ForEach(windowsOnDisplay) { win in
                                    windowRow(win, alreadyHere: true)
                                }
                            }
                        }

                        if !otherWindows.isEmpty {
                            VStack(alignment: .leading, spacing: 4) {
                                Text(ui("Other windows", language: language))
                                    .font(StudioTypography.caption)
                                    .foregroundStyle(palette.inkSecondary.color)
                                ForEach(otherWindows) { win in
                                    windowRow(win, alreadyHere: false)
                                }
                            }
                        }
                    }
                }
                .frame(maxHeight: 260)
            }

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            VStack(alignment: .leading, spacing: 6) {
                Text(ui("You can also drag windows past the edge of your main screen.", language: language))
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.inkTertiary.color)
                    .fixedSize(horizontal: false, vertical: true)

                HStack(spacing: 8) {
                    Text(verbatim: "agentscreen move \(session.id.uuidString.prefix(8))… --pid <PID>")
                        .studioMicroMetricStyle()
                        .foregroundStyle(palette.inkSecondary.color)
                        .lineLimit(1)
                    Spacer()
                    SmallIconActionButton(
                        systemImage: "doc.on.doc",
                        help: ui("Copy move command", language: language)
                    ) {
                        model.copyCLISnippet(
                            "agentscreen move \(session.id.uuidString) --pid <PID>",
                            label: ui("move command", language: language)
                        )
                    }
                }
            }
        }
        .padding(14)
        .frame(width: 344)
        .background(palette.surfaceElevated.color)
        .task {
            await reloadWindows()
        }
    }

    private func accessibilityBanner(palette: StudioPalette) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if model.hasDaemonAccessibilityMismatch {
                HStack(alignment: .top, spacing: 7) {
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 12))
                        .foregroundStyle(palette.statusWarning.color)
                        .padding(.top, 1)
                    Text(ui("The background service needs a restart to use Accessibility permission.", language: language))
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(palette.inkSecondary.color)
                        .fixedSize(horizontal: false, vertical: true)
                }
                if (model.sessions ?? []).isEmpty {
                    HStack(spacing: 6) {
                        Button(ui("Restart service", language: language)) {
                            run {
                                try await model.restartDaemonIfIdle()
                                await reloadWindows()
                            }
                        }
                        .buttonStyle(StudioPrimaryButtonStyle(compact: true))

                        Button(ui("Check again", language: language)) {
                            Task { await reloadWindows() }
                        }
                        .buttonStyle(StudioSecondaryButtonStyle(compact: true))
                    }
                } else {
                    Text(ui("Close active displays, then restart the service.", language: language))
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(palette.inkTertiary.color)
                        .fixedSize(horizontal: false, vertical: true)

                    Button(ui("Check again", language: language)) {
                        Task { await reloadWindows() }
                    }
                    .buttonStyle(StudioSecondaryButtonStyle(compact: true))
                }
            } else {
                HStack(alignment: .top, spacing: 7) {
                    Image(systemName: "accessibility")
                        .font(.system(size: 12))
                        .foregroundStyle(palette.statusWarning.color)
                        .padding(.top, 1)
                    Text(ui("Accessibility permission is required to move app windows.", language: language))
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(palette.inkSecondary.color)
                        .fixedSize(horizontal: false, vertical: true)
                }
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        Button(ui("Grant Accessibility", language: language)) {
                            model.requestAccessibilityPermission()
                            Task { await reloadWindows() }
                        }
                        .buttonStyle(StudioPrimaryButtonStyle(compact: true))

                        Button(ui("Check again", language: language)) {
                            Task { await reloadWindows() }
                        }
                        .buttonStyle(StudioSecondaryButtonStyle(compact: true))
                    }

                    Button(ui("Open System Settings", language: language)) {
                        SystemPermissions.openAccessibilitySettings()
                    }
                    .buttonStyle(StudioSecondaryButtonStyle(compact: true))
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous).fill(palette.surfaceStage.color))
        .overlay(
            RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                .strokeBorder(palette.statusWarning.color.opacity(0.45), lineWidth: 1)
                .allowsHitTesting(false)
        )
    }

    private func windowRow(_ win: MovableWindow, alreadyHere: Bool) -> some View {
        let fits = destination.map { win.fits(in: $0) } ?? true
        let canMove = !alreadyHere
            && fits
            && !model.movingWindow
            && model.localAccessibilityGranted
            && model.doctor?.accessibilityGranted != false

        return MoveWindowRow(
            window: win,
            appIcon: appIcons[win.pid],
            alreadyHere: alreadyHere,
            fits: fits,
            canMove: canMove
        ) {
            guard canMove else { return }
            run {
                try await model.moveWindow(win, to: session)
                await reloadWindows()
            }
        }
    }

    @MainActor
    private func reloadWindows() async {
        loading = true
        model.refreshLocalPermissions()
        if !model.localAccessibilityGranted || model.doctor?.accessibilityGranted != true {
            await model.refresh(startIfNeeded: false, includeDoctor: true)
        }
        let fetched = await Task.detached(priority: .userInitiated) {
            WindowInventory.listMovableWindows()
        }.value
        var resolvedIcons: [pid_t: NSImage] = [:]
        for pid in Set(fetched.map(\.pid)) {
            if let icon = NSRunningApplication(processIdentifier: pid)?.icon {
                resolvedIcons[pid] = icon
            }
        }
        appIcons = resolvedIcons
        allWindows = fetched
        loading = false
    }
}

private struct MoveWindowRow: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let window: MovableWindow
    let appIcon: NSImage?
    let alreadyHere: Bool
    let fits: Bool
    let canMove: Bool
    let onTap: () -> Void

    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Button(action: onTap) {
            HStack(spacing: 8) {
                if let appIcon {
                    Image(nsImage: appIcon)
                        .resizable()
                        .interpolation(.high)
                        .frame(width: 20, height: 20)
                } else {
                    Image(systemName: "macwindow")
                        .font(.system(size: 14))
                        .foregroundStyle(palette.inkSecondary.color)
                        .frame(width: 20, height: 20)
                }

                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(verbatim: window.appName)
                            .font(StudioTypography.caption)
                            .foregroundStyle(palette.inkPrimary.color)
                            .lineLimit(1)
                        if let title = window.title, !title.isEmpty {
                            Text(verbatim: title)
                                .font(StudioTypography.captionRegular)
                                .foregroundStyle(palette.inkSecondary.color)
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                    }

                    HStack(spacing: 6) {
                        Text(verbatim: "\(window.bounds.width) × \(window.bounds.height)")
                            .studioMicroMetricStyle()
                            .foregroundStyle(palette.inkSecondary.color)
                        if !alreadyHere && !fits {
                            Text(ui("Too large for this display", language: language))
                                .font(StudioTypography.microLabel)
                                .foregroundStyle(palette.statusWarning.color)
                        }
                    }
                }

                Spacer(minLength: 4)

                if alreadyHere {
                    Image(systemName: "checkmark")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(palette.statusLive.color)
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 6)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.chip + 1, style: .continuous)
                    .fill(
                        alreadyHere
                            ? palette.surfaceStage.color.opacity(0.7)
                            : ((canMove && hovered) ? palette.surfaceSubtle.color : palette.surfaceCanvas.color)
                    )
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.chip + 1, style: .continuous)
                    .strokeBorder(
                        (canMove && hovered) ? palette.accentBorder.color : palette.borderHairline.color,
                        lineWidth: 1
                    )
                    .allowsHitTesting(false)
            )
            .opacity(alreadyHere || fits ? 1.0 : 0.65)
            .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip + 1, style: .continuous))
        }
        .buttonStyle(StudioTactileButtonStyle(pressScale: 0.985))
        .disabled(!canMove)
        .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
        .onHover { hovered = $0 }
    }
}

// MARK: - Shared Helpers

private struct CompactLeaseBadge: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let expiresAt: Date
    let referenceDate: Date?

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        if !animationsEnabled {
            let lease = DisplayUXMath.remainingLeaseLabel(expiresAt: expiresAt, now: referenceDate ?? Date())
            badgeText(lease: lease, palette: palette)
        } else {
            TimelineView(.periodic(from: .now, by: 1)) { context in
                let lease = DisplayUXMath.remainingLeaseLabel(expiresAt: expiresAt, now: context.date)
                badgeText(lease: lease, palette: palette)
            }
        }
    }

    private func badgeText(
        lease: (text: String, isExpiring: Bool, isWarning: Bool),
        palette: StudioPalette
    ) -> some View {
        Text(verbatim: lease.isExpiring ? ui("Expiring…", language: language) : lease.text)
            .studioMicroMetricStyle()
            .foregroundStyle(lease.isWarning ? palette.statusWarning.color : palette.inkSecondary.color)
            .accessibilityLabel(ui("Time remaining", language: language))
            .accessibilityValue(lease.isExpiring ? ui("Expiring…", language: language) : lease.text)
    }
}

private struct StageHUDSecondaryButtonStyle: ButtonStyle {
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
