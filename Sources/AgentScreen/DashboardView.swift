import AppKit
import CoreGraphics
import DisplayCore
import SwiftUI

struct DashboardView: View {
    @ObservedObject var model: Dashboard
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var dismissedMismatchBanner = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            StudioTopBar(model: model, run: run)
            Rectangle().fill(Palette.line.opacity(0.70)).frame(height: 1)
            mainContent
        }
        .frame(minWidth: 680, minHeight: 440)
        .background(Palette.canvas)
        .foregroundStyle(Palette.text)
        .tint(Palette.mint)
        .background(
            WindowVisibilityObserver { visible in
                model.setDashboardVisible(visible)
            }
        )
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.16), value: model.sessions?.map(\.id))
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.16), value: model.layoutMode)
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.16), value: model.showSidebar)
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.18), value: model.toast?.id)
        .task {
            if model.sessions == nil {
                await model.refresh(startIfNeeded: true, includeDoctor: true)
            }
        }
        .sheet(isPresented: $model.newDisplay) {
            CreateDisplaySheet(model: model)
        }
        .confirmationDialog(
            ui("Close this virtual display?"),
            isPresented: Binding(
                get: { model.pendingCloseSession != nil },
                set: { if !$0 { model.pendingCloseSession = nil } }
            ),
            titleVisibility: .visible,
            presenting: model.pendingCloseSession
        ) { session in
            Button(ui("Close display"), role: .destructive) {
                run { try await model.close(session) }
            }
        } message: { _ in
            Text(ui("macOS will move any remaining windows to another display."))
        }
        .alert(
            ui("Action could not finish"),
            isPresented: Binding(
                get: { model.actionFailure != nil },
                set: { if !$0 { model.actionFailure = nil } }
            )
        ) {
            Button(ui("OK"), role: .cancel) { }
        } message: {
            Text(model.actionFailure ?? "")
        }
    }

    @ViewBuilder
    private var mainContent: some View {
        if let failure = model.failure, model.sessions == nil {
            VStack(spacing: 14) {
                Image(systemName: "exclamationmark.triangle")
                    .font(.system(size: 26, weight: .light))
                    .foregroundStyle(Palette.warning)
                    .accessibilityHidden(true)
                Text(ui("AgentScreen couldn’t connect"))
                    .font(.headline)
                Text(failure.message)
                    .font(.system(size: 13))
                    .foregroundStyle(Palette.dim)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 380)
                Button(ui("Try again")) {
                    Task { await model.refresh(startIfNeeded: true, includeDoctor: true) }
                }
                .buttonStyle(FilledButton())
            }
            .padding(24)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if let sessions = model.sessions {
            if sessions.isEmpty {
                StudioEmptyState(model: model, run: run)
            } else if sessions.count >= 2 && model.layoutMode == .wall {
                DisplayWallView(model: model, sessions: sessions, run: run)
            } else if let selected = model.selectedSession {
                HStack(spacing: 0) {
                    if sessions.count >= 2 && model.showSidebar {
                        DisplaySidebar(
                            model: model,
                            sessions: sessions,
                            selectedID: selected.id,
                            run: run
                        )
                        Rectangle().fill(Palette.line.opacity(0.70)).frame(width: 1)
                    }
                    LiveStageView(
                        model: model,
                        session: selected,
                        stream: model.streamHub.stream(for: selected),
                        dismissedMismatchBanner: $dismissedMismatchBanner,
                        run: run
                    )
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } else {
            ProgressView()
                .controlSize(.small)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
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

// MARK: - Top Bar

private struct StudioTopBar: View {
    @ObservedObject var model: Dashboard
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    private var sessionsCount: Int { model.sessions?.count ?? 0 }

    private var newDisplayHelpText: String {
        if sessionsCount >= DisplayRegistry.maximumDisplays {
            return uiFormat(
                "Maximum %@ virtual displays reached. Close a display first.",
                String(DisplayRegistry.maximumDisplays)
            )
        }
        return ui("New display")
    }

    var body: some View {
        HStack(spacing: 10) {
            leadingSection

            Spacer(minLength: 8)

            if sessionsCount >= 2 {
                layoutModeSwitcher
                Spacer(minLength: 8)
            }

            trailingSection
        }
        .padding(.horizontal, 14)
        .frame(height: 44)
        .background(Palette.panel)
    }

    @ViewBuilder
    private var leadingSection: some View {
        HStack(spacing: 8) {
            if let sessions = model.sessions, !sessions.isEmpty {
                if sessions.count >= 2 && model.layoutMode == .stage {
                    HoverToolbarButton(
                        systemImage: "sidebar.leading",
                        highlighted: model.showSidebar,
                        help: model.showSidebar ? ui("Hide sidebar") : ui("Show sidebar")
                    ) {
                        model.showSidebar.toggle()
                    }
                }

                if model.layoutMode == .stage, let selected = model.selectedSession {
                    if sessions.count >= 2 {
                        displaySwitcherMenu(sessions: sessions, selected: selected)
                    } else {
                        Circle()
                            .fill(selected.online ? Palette.mint : Palette.warning)
                            .frame(width: 7, height: 7)
                            .accessibilityHidden(true)
                        Text(selected.name)
                            .font(.system(size: 13, weight: .semibold))
                            .lineLimit(1)
                            .truncationMode(.tail)
                            .layoutPriority(1)
                    }

                    Text(selected.size.label)
                        .font(.system(size: 12, design: .monospaced))
                        .foregroundStyle(Palette.dim)
                        .lineLimit(1)

                    if !selected.online {
                        Text(ui("Offline"))
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(Palette.warning)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(Palette.warning.opacity(0.14), in: Capsule())
                            .fixedSize()
                    }
                } else {
                    AgentScreenMark(size: 22)
                    Text(uiFormat("%@ virtual displays", String(sessions.count)))
                        .font(.system(size: 13, weight: .semibold))
                        .lineLimit(1)
                }
            } else {
                AgentScreenMark(size: 24)
                Text("AgentScreen")
                    .font(.system(size: 14, weight: .semibold))
                    .lineLimit(1)
            }

            if let backgroundFailure = model.backgroundFailure {
                Button {
                    Task { await model.refresh(startIfNeeded: true, includeDoctor: true) }
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 10))
                        Text(ui("Reconnect"))
                            .font(.system(size: 11, weight: .medium))
                    }
                    .foregroundStyle(Palette.warning)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 4)
                    .background(Palette.warning.opacity(0.14), in: Capsule())
                    .overlay(Capsule().strokeBorder(Palette.warning.opacity(0.4), lineWidth: 1))
                }
                .buttonStyle(.plain)
                .fixedSize()
                .help(backgroundFailure.message)
            }
        }
    }

    private func displaySwitcherMenu(sessions: [DisplaySession], selected: DisplaySession) -> some View {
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
            HStack(spacing: 6) {
                Circle()
                    .fill(selected.online ? Palette.mint : Palette.warning)
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                Text(selected.name)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(Palette.text)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .layoutPriority(1)
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 9, weight: .semibold))
                    .foregroundStyle(Palette.dim)
            }
            .padding(.horizontal, 7)
            .frame(height: 26)
            .background(Palette.stage.opacity(0.75), in: RoundedRectangle(cornerRadius: 6))
            .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Palette.line.opacity(0.75), lineWidth: 1))
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .fixedSize(horizontal: false, vertical: true)
    }

    private var layoutModeSwitcher: some View {
        HStack(spacing: 2) {
            modeButton(mode: .stage, title: ui("Stage"), icon: "rectangle")
            modeButton(mode: .wall, title: ui("Wall"), icon: "square.grid.2x2")
        }
        .padding(2)
        .background(Palette.stage, in: Capsule())
        .overlay(Capsule().strokeBorder(Palette.line, lineWidth: 1))
        .fixedSize()
    }

    private func modeButton(mode: DisplayLayoutMode, title: String, icon: String) -> some View {
        let active = model.layoutMode == mode
        return Button {
            model.layoutMode = mode
        } label: {
            HStack(spacing: 5) {
                Image(systemName: icon)
                    .font(.system(size: 10, weight: .medium))
                Text(title)
                    .font(.system(size: 11, weight: .semibold))
            }
            .foregroundStyle(active ? Palette.text : Palette.dim)
            .padding(.horizontal, 10)
            .frame(height: 22)
            .background(active ? Palette.elevated : Color.clear, in: Capsule())
        }
        .buttonStyle(.plain)
    }

    private var trailingSection: some View {
        HStack(spacing: 6) {
            if model.layoutMode == .stage, let selected = model.selectedSession {
                screenshotMenu(for: selected)

                HoverToolbarButton(
                    systemImage: "macwindow.on.rectangle",
                    highlighted: model.showMoveWindowPopover,
                    disabled: !selected.online,
                    help: ui("Move window here…")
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
                    mintAccent: isPoppedOut,
                    disabled: !selected.online,
                    help: ui("Pop out window")
                ) {
                    model.showPreview(selected)
                }

                HoverToolbarButton(
                    systemImage: "slider.horizontal.3",
                    highlighted: model.showStreamSettingsPopover,
                    help: ui("Stream settings")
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

            Button {
                model.newDisplay = true
            } label: {
                Label(ui("New"), systemImage: "plus")
            }
            .buttonStyle(FilledButton(compact: true))
            .disabled(!model.canCreateDisplay)
            .help(newDisplayHelpText)
            .accessibilityLabel(ui("New display"))
        }
        .fixedSize()
    }

    private func screenshotMenu(for session: DisplaySession) -> some View {
        let disabled = !session.online || model.savingScreenshots.contains(session.id)
        return ScreenshotMenuButton(
            disabled: disabled,
            onSave: { run { try await model.screenshot(session) } },
            onCopy: { run { try await model.copyScreenshot(session) } }
        )
    }
}

private struct HoverToolbarButton: View {
    let systemImage: String
    var highlighted: Bool = false
    var mintAccent: Bool = false
    var disabled: Bool = false
    let help: String
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        Button(action: action) {
            Image(systemName: systemImage)
                .font(.system(size: 12, weight: .medium))
                .frame(width: 28, height: 26)
                .foregroundStyle(foregroundColor)
                .background(backgroundColor, in: RoundedRectangle(cornerRadius: 6))
                .overlay(
                    RoundedRectangle(cornerRadius: 6)
                        .strokeBorder(borderColor, lineWidth: 1)
                )
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .onHover { hovering in
            hovered = hovering
        }
        .help(help)
        .accessibilityLabel(help)
    }

    private var foregroundColor: Color {
        if disabled { return Palette.dim.opacity(0.45) }
        if mintAccent { return Palette.mint }
        return Palette.text
    }

    private var backgroundColor: Color {
        if disabled { return Color.clear }
        if mintAccent { return Palette.mint.opacity(hovered ? 0.22 : 0.14) }
        if highlighted || hovered { return Palette.elevated }
        return Color.clear
    }

    private var borderColor: Color {
        if disabled { return Palette.line.opacity(0.6) }
        if mintAccent { return Palette.mint.opacity(0.65) }
        if hovered || highlighted { return Palette.dim.opacity(0.55) }
        return Palette.line
    }
}

private struct ScreenshotMenuButton: View {
    let disabled: Bool
    let onSave: () -> Void
    let onCopy: () -> Void

    @State private var hovered = false

    var body: some View {
        Menu {
            Button(action: onSave) {
                Label(ui("Save screenshot…"), systemImage: "square.and.arrow.down")
            }
            Button(action: onCopy) {
                Label(ui("Copy screenshot"), systemImage: "doc.on.clipboard")
            }
        } label: {
            Image(systemName: "camera")
                .font(.system(size: 12, weight: .medium))
                .frame(width: 28, height: 26)
                .foregroundStyle(disabled ? Palette.dim.opacity(0.45) : Palette.text)
                .background(
                    (!disabled && hovered) ? Palette.elevated : Color.clear,
                    in: RoundedRectangle(cornerRadius: 6)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 6)
                        .strokeBorder(
                            disabled
                                ? Palette.line.opacity(0.6)
                                : (hovered ? Palette.dim.opacity(0.55) : Palette.line),
                            lineWidth: 1
                        )
                )
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .fixedSize()
        .disabled(disabled)
        .onHover { hovering in
            hovered = hovering
        }
        .help(ui("Screenshot"))
        .accessibilityLabel(ui("Screenshot"))
    }
}

// MARK: - Empty State

private struct StudioEmptyState: View {
    @ObservedObject var model: Dashboard
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    private static let quickPresets: [PixelSize] = [
        PixelSize(width: 1920, height: 1080),
        PixelSize(width: 1280, height: 720),
        PixelSize(width: 2560, height: 1440),
        PixelSize(width: 1080, height: 1920),
    ]

    var body: some View {
        GeometryReader { geo in
            ScrollView(.vertical) {
                VStack(spacing: 14) {
                    ZStack {
                        Circle()
                            .fill(Palette.mint.opacity(0.08))
                            .frame(width: 112, height: 112)
                            .blur(radius: 16)
                        RoundedRectangle(cornerRadius: 11)
                            .stroke(Palette.line, lineWidth: 1)
                            .frame(width: 96, height: 60)
                            .offset(x: -13, y: -9)
                        RoundedRectangle(cornerRadius: 11)
                            .fill(Palette.panel)
                            .overlay(
                                RoundedRectangle(cornerRadius: 11)
                                    .strokeBorder(Palette.mint.opacity(0.55), lineWidth: 1)
                            )
                            .frame(width: 96, height: 60)
                            .offset(x: 13, y: 9)
                        Image(systemName: "display")
                            .font(.system(size: 21, weight: .light))
                            .foregroundStyle(Palette.mint)
                            .offset(x: 13, y: 9)
                    }
                    .frame(width: 144, height: 86)
                    .accessibilityHidden(true)

                    VStack(spacing: 5) {
                        Text(ui("No virtual displays"))
                            .font(.system(size: 20, weight: .semibold))
                        Text(ui("Create a virtual display to see its live screen right here — without disturbing your main desktop."))
                            .font(.system(size: 13))
                            .foregroundStyle(Palette.dim)
                            .multilineTextAlignment(.center)
                            .frame(maxWidth: 440)
                    }

                    Button {
                        model.newDisplay = true
                    } label: {
                        Label(ui("New display"), systemImage: "plus")
                    }
                    .buttonStyle(FilledButton())
                    .disabled(!model.canCreateDisplay || model.creating)

                    VStack(spacing: 7) {
                        HStack(spacing: 6) {
                            Text(ui("Quick create"))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(Palette.dim)
                            if model.creating {
                                ProgressView()
                                    .controlSize(.mini)
                            }
                        }

                        HStack(spacing: 8) {
                            ForEach(Self.quickPresets, id: \.self) { size in
                                Button {
                                    Task { await model.quickCreate(size: size) }
                                } label: {
                                    HStack(spacing: 5) {
                                        Image(systemName: size.isPortrait ? "rectangle.portrait" : "rectangle")
                                            .font(.system(size: 10))
                                            .foregroundStyle(Palette.mint.opacity(0.85))
                                        Text(size.label)
                                            .font(.system(size: 12, weight: .medium, design: .monospaced))
                                    }
                                }
                                .buttonStyle(OutlineButton())
                                .disabled(model.creating || !model.canCreateDisplay)
                            }
                        }
                    }

                    VStack(spacing: 8) {
                        Text(ui("Displays created from the CLI or MCP appear here automatically."))
                            .font(.system(size: 12))
                            .foregroundStyle(Palette.dim.opacity(0.85))

                        permissionReadinessBar
                    }
                    .padding(.top, 4)
                }
                .padding(20)
                .frame(maxWidth: .infinity, minHeight: geo.size.height)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var permissionReadinessBar: some View {
        HStack(spacing: 10) {
            permissionPill(
                title: ui("Screen Recording"),
                granted: model.localScreenRecordingGranted,
                needsServiceRestart: model.hasDaemonRecordingMismatch,
                onGrant: {
                    SystemPermissions.requestScreenRecording()
                    model.refreshLocalPermissions()
                },
                onOpenSettings: {
                    SystemPermissions.openScreenRecordingSettings()
                }
            )

            permissionPill(
                title: ui("Accessibility"),
                granted: model.localAccessibilityGranted,
                needsServiceRestart: model.hasDaemonAccessibilityMismatch,
                onGrant: {
                    SystemPermissions.requestAccessibilityPrompt()
                    model.refreshLocalPermissions()
                },
                onOpenSettings: {
                    SystemPermissions.openAccessibilitySettings()
                }
            )
        }
    }

    private func permissionPill(
        title: String,
        granted: Bool,
        needsServiceRestart: Bool,
        onGrant: @escaping () -> Void,
        onOpenSettings: @escaping () -> Void
    ) -> some View {
        HStack(spacing: 6) {
            Circle()
                .fill(granted && !needsServiceRestart ? Palette.mint : Palette.warning)
                .frame(width: 6, height: 6)
                .accessibilityHidden(true)
            Text(title)
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(Palette.text)

            if granted && !needsServiceRestart {
                Text(ui("Ready"))
                    .font(.system(size: 11))
                    .foregroundStyle(Palette.dim)
            } else if needsServiceRestart {
                Button(ui("Restart service")) {
                    run { try await model.restartDaemonIfIdle() }
                }
                .buttonStyle(.plain)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(Palette.warning)
            } else {
                Button(ui("Grant")) {
                    onGrant()
                }
                .buttonStyle(.plain)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(Palette.mint)

                Button {
                    onOpenSettings()
                } label: {
                    Image(systemName: "arrow.up.right.square")
                        .font(.system(size: 10))
                        .foregroundStyle(Palette.dim)
                }
                .buttonStyle(.plain)
                .help(ui("Open System Settings"))
                .accessibilityLabel(ui("Open System Settings"))
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 5)
        .background(Palette.panel, in: Capsule())
        .overlay(Capsule().strokeBorder(Palette.line, lineWidth: 1))
    }
}

// MARK: - Sidebar (2–6 Displays in Stage Mode)

private struct DisplaySidebar: View {
    @ObservedObject var model: Dashboard
    let sessions: [DisplaySession]
    let selectedID: UUID
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    @State private var addButtonHovered = false

    var body: some View {
        VStack(spacing: 0) {
            ScrollView(.vertical) {
                VStack(spacing: 10) {
                    ForEach(Array(sessions.enumerated()), id: \.element.id) { index, session in
                        SidebarDisplayTile(
                            session: session,
                            index: index,
                            isSelected: session.id == selectedID,
                            isPoppedOut: model.popoutSessionIDs.contains(session.id),
                            isSavingScreenshot: model.savingScreenshots.contains(session.id),
                            screenRecordingGranted: model.localScreenRecordingGranted,
                            stream: model.streamHub.stream(for: session),
                            onSelect: {
                                model.selectedSessionID = session.id
                            },
                            onPopOut: {
                                model.selectedSessionID = session.id
                                model.showPreview(session)
                            },
                            onSaveScreenshot: {
                                run { try await model.screenshot(session) }
                            },
                            onCopyScreenshot: {
                                run { try await model.copyScreenshot(session) }
                            },
                            onMoveWindow: {
                                model.openMoveWindowPopover(for: session.id)
                            },
                            onExtendLease: {
                                run { try await model.renew(session, adding: 1800) }
                            },
                            onCopyID: {
                                model.copySessionID(session)
                            },
                            onClose: {
                                model.pendingCloseSession = session
                            }
                        )
                    }
                }
                .padding(10)
            }

            Rectangle().fill(Palette.line.opacity(0.70)).frame(height: 1)

            HStack(spacing: 6) {
                Text(uiFormat("%@ / %@ displays", String(sessions.count), String(DisplayRegistry.maximumDisplays)))
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(Palette.dim)
                Spacer()
                Button {
                    model.newDisplay = true
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 11, weight: .semibold))
                        .frame(width: 22, height: 22)
                        .foregroundStyle(model.canCreateDisplay ? Palette.text : Palette.dim.opacity(0.5))
                        .background(
                            (model.canCreateDisplay && addButtonHovered) ? Palette.line : Palette.elevated,
                            in: RoundedRectangle(cornerRadius: 5)
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: 5)
                                .strokeBorder(
                                    (model.canCreateDisplay && addButtonHovered) ? Palette.dim.opacity(0.55) : Palette.line,
                                    lineWidth: 1
                                )
                        )
                }
                .buttonStyle(.plain)
                .disabled(!model.canCreateDisplay)
                .onHover { hovering in
                    addButtonHovered = hovering
                }
                .help(ui("New display"))
                .accessibilityLabel(ui("New display"))
            }
            .padding(.horizontal, 12)
            .frame(height: 34)
            .background(Palette.panel)
        }
        .frame(width: 216)
        .background(Palette.panel.opacity(0.65))
    }
}

private struct SidebarDisplayTile: View {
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
        VStack(alignment: .leading, spacing: 7) {
            ZStack {
                RoundedRectangle(cornerRadius: 7)
                    .fill(Palette.stage)

                if session.online && screenRecordingGranted {
                    DisplayDiagram(size: session.size)
                        .scaleEffect(0.75)
                        .opacity(stream.hasFrame ? 0 : 0.7)
                    LiveDisplaySurfaceView(stream: stream, config: Self.thumbnailConfig)
                        .allowsHitTesting(false)
                        .accessibilityLabel(ui("Live virtual display"))
                } else {
                    DisplayDiagram(size: session.size)
                        .scaleEffect(0.75)
                        .opacity(session.online ? 0.8 : 0.45)
                }

                VStack {
                    HStack(spacing: 4) {
                        Circle()
                            .fill(statusDotColor)
                            .frame(width: 6, height: 6)
                            .accessibilityHidden(true)
                        if isPoppedOut {
                            Image(systemName: "pip.enter")
                                .font(.system(size: 9, weight: .semibold))
                                .foregroundStyle(Palette.mint)
                        }
                        Spacer()
                        if index < DisplayRegistry.maximumDisplays {
                            Text(verbatim: "⌘\(index + 1)")
                                .font(.system(size: 9, weight: .semibold, design: .monospaced))
                                .foregroundStyle(Palette.text.opacity(0.85))
                                .padding(.horizontal, 5)
                                .padding(.vertical, 2)
                                .background(Palette.canvas.opacity(0.74), in: RoundedRectangle(cornerRadius: 4))
                        }
                    }
                    .padding(6)
                    Spacer()
                }
            }
            .frame(height: 102)
            .clipShape(RoundedRectangle(cornerRadius: 7))
            .overlay(
                RoundedRectangle(cornerRadius: 7)
                    .strokeBorder(Palette.line.opacity(0.7), lineWidth: 1)
                    .allowsHitTesting(false)
            )

            VStack(alignment: .leading, spacing: 3) {
                Text(session.name)
                    .font(.system(size: 12, weight: .semibold))
                    .lineLimit(1)
                    .truncationMode(.tail)
                HStack(spacing: 6) {
                    Text(session.size.label)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(Palette.dim)
                    Spacer(minLength: 4)
                    if let expires = session.expiresAt {
                        CompactLeaseBadge(expiresAt: expires)
                    } else if !session.online {
                        Text(ui("Offline"))
                            .font(.system(size: 10, weight: .medium))
                            .foregroundStyle(Palette.warning)
                    }
                }
            }
        }
        .padding(8)
        .background(
            RoundedRectangle(cornerRadius: 10)
                .fill(isSelected ? Palette.elevated : (hovered ? Palette.elevated.opacity(0.65) : Palette.panel))
        )
        .overlay(
            RoundedRectangle(cornerRadius: 10)
                .strokeBorder(
                    isSelected ? Palette.mint : (hovered ? Palette.dim.opacity(0.55) : Palette.line),
                    lineWidth: isSelected ? 1.5 : 1
                )
                .allowsHitTesting(false)
        )
        .contentShape(RoundedRectangle(cornerRadius: 10))
        .onHover { hovering in
            hovered = hovering
        }
        .onTapGesture {
            onSelect()
        }
        .simultaneousGesture(
            TapGesture(count: 2).onEnded {
                onSelect()
                if session.online { onPopOut() }
            }
        )
        .contextMenu {
            Button(ui("Pop out window")) { onPopOut() }
                .disabled(!session.online)
            Divider()
            Button(ui("Save screenshot…")) { onSaveScreenshot() }
                .disabled(!session.online || isSavingScreenshot)
            Button(ui("Copy screenshot")) { onCopyScreenshot() }
                .disabled(!session.online || isSavingScreenshot)
            Button(ui("Move window here…")) { onMoveWindow() }
                .disabled(!session.online)
            if session.expiresAt != nil {
                Button(ui("Extend 30 min")) { onExtendLease() }
            }
            Divider()
            Button(ui("Copy session ID")) { onCopyID() }
            Divider()
            Button(ui("Close display"), role: .destructive) { onClose() }
        }
    }

    private var statusDotColor: Color {
        if !session.online { return Palette.warning }
        if stream.paused { return Palette.dim }
        return Palette.mint
    }
}

// MARK: - Live Stage & Bottom Status Strip

private struct LiveStageView: View {
    @ObservedObject var model: Dashboard
    let session: DisplaySession
    @ObservedObject var stream: DisplayStream
    @Binding var dismissedMismatchBanner: Bool
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    var body: some View {
        VStack(spacing: 0) {
            stageCanvas
            Rectangle().fill(Palette.line.opacity(0.70)).frame(height: 1)
            StageStatusStrip(
                model: model,
                session: session,
                stream: stream,
                run: run
            )
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var stageCanvas: some View {
        GeometryReader { geo in
            let availW = max(1, geo.size.width - 32)
            let availH = max(1, geo.size.height - 32)
            let aspect = CGFloat(session.size.aspectRatio)
            let fittedW = (availW / availH > aspect) ? availH * aspect : availW
            let fittedH = (availW / availH > aspect) ? availH : availW / aspect

            ZStack {
                Palette.canvas

                ZStack {
                    Palette.stage

                    if session.online {
                        LiveDisplaySurfaceView(stream: stream, config: model.stageSinkConfig)
                            .accessibilityLabel(ui("Live virtual display"))
                    } else {
                        DisplayDiagram(size: session.size)
                            .opacity(0.35)
                    }

                    stageStateOverlay
                }
                .frame(width: max(1, fittedW.rounded()), height: max(1, fittedH.rounded()))
                .clipShape(RoundedRectangle(cornerRadius: 10))
                .overlay(
                    RoundedRectangle(cornerRadius: 10)
                        .strokeBorder(Palette.line, lineWidth: 1)
                        .allowsHitTesting(false)
                )
                .shadow(color: Color.black.opacity(0.38), radius: 16, x: 0, y: 6)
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
                            mismatchBanner
                        }
                        .padding(14)
                        Spacer()
                    }
                }

                if let toast = model.toast {
                    VStack {
                        Spacer()
                        ToastPillView(toast: toast)
                            .padding(.bottom, 12)
                    }
                    .allowsHitTesting(false)
                    .transition(.opacity)
                }
            }
            .frame(width: geo.size.width, height: geo.size.height)
        }
    }

    @ViewBuilder
    private var stageStateOverlay: some View {
        if !session.online {
            offlineCard
        } else if let issue = stream.issue {
            if issue.code == .recordingPermission {
                permissionCard
            } else {
                errorCard(issue)
            }
        } else if stream.paused {
            pausedCard
        } else if stream.connecting && !stream.hasFrame {
            HStack(spacing: 8) {
                ProgressView()
                    .controlSize(.small)
                Text(ui("Connecting to display…"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Palette.dim)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9)
            .background(Palette.panel.opacity(0.92), in: Capsule())
            .overlay(Capsule().strokeBorder(Palette.line, lineWidth: 1))
        }
    }

    private var offlineCard: some View {
        VStack(spacing: 12) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Palette.warning)
                .accessibilityHidden(true)
            Text(ui("This display is offline"))
                .font(.system(size: 15, weight: .semibold))
            Text(ui("Recreate it with the same name and resolution, or close it."))
                .font(.system(size: 12))
                .foregroundStyle(Palette.dim)
                .multilineTextAlignment(.center)
            HStack(spacing: 8) {
                Button(ui("Recreate")) {
                    run { try await model.recreate(session) }
                }
                .buttonStyle(FilledButton())
                .disabled(model.creating)
                Button(ui("Close display")) {
                    model.pendingCloseSession = session
                }
                .buttonStyle(OutlineButton())
            }
        }
        .padding(22)
        .frame(maxWidth: 340)
        .background(RoundedRectangle(cornerRadius: 12).fill(Palette.panel.opacity(0.95)))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Palette.line, lineWidth: 1))
        .padding(20)
    }

    private var permissionCard: some View {
        VStack(spacing: 12) {
            Image(systemName: "lock.shield")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Palette.mint)
                .accessibilityHidden(true)
            Text(ui("Screen Recording permission required"))
                .font(.system(size: 15, weight: .semibold))
                .multilineTextAlignment(.center)
            Text(ui("Allow AgentScreen to display live virtual screens right here."))
                .font(.system(size: 12))
                .foregroundStyle(Palette.dim)
                .multilineTextAlignment(.center)
            HStack(spacing: 8) {
                Button(ui("Allow screen recording")) {
                    stream.requestPermission()
                    model.refreshLocalPermissions()
                }
                .buttonStyle(FilledButton())
                Button(ui("Open System Settings")) {
                    stream.openScreenRecordingSettings()
                }
                .buttonStyle(OutlineButton())
            }
            Button(ui("Check again")) {
                model.retryAllStreams()
            }
            .buttonStyle(OutlineButton())
            Text(ui("You may need to quit and reopen AgentScreen after enabling access."))
                .font(.system(size: 11))
                .foregroundStyle(Palette.dim.opacity(0.85))
                .multilineTextAlignment(.center)
        }
        .padding(22)
        .frame(maxWidth: 370)
        .background(RoundedRectangle(cornerRadius: 12).fill(Palette.panel.opacity(0.95)))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Palette.line, lineWidth: 1))
        .padding(20)
    }

    private func errorCard(_ issue: DisplayFailure) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 22, weight: .light))
                .foregroundStyle(Palette.warning)
                .accessibilityHidden(true)
            Text(issue.localizedDescription)
                .font(.system(size: 13))
                .foregroundStyle(Palette.dim)
                .multilineTextAlignment(.center)
            Button(ui("Try again")) {
                stream.retry()
            }
            .buttonStyle(OutlineButton())
        }
        .padding(20)
        .frame(maxWidth: 340)
        .background(RoundedRectangle(cornerRadius: 12).fill(Palette.panel.opacity(0.95)))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Palette.line, lineWidth: 1))
        .padding(20)
    }

    private var pausedCard: some View {
        VStack(spacing: 12) {
            Image(systemName: "pause.fill")
                .font(.system(size: 20, weight: .medium))
                .foregroundStyle(Palette.dim)
                .accessibilityHidden(true)
            Text(ui("Paused"))
                .font(.system(size: 14, weight: .semibold))
            Button(ui("Resume")) {
                model.setPaused(false, for: session)
            }
            .buttonStyle(FilledButton())
        }
        .padding(20)
        .background(RoundedRectangle(cornerRadius: 12).fill(Palette.panel.opacity(0.94)))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Palette.line, lineWidth: 1))
    }

    private var mismatchBanner: some View {
        HStack(spacing: 6) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 10))
                .foregroundStyle(Palette.warning)
            Text(ui("Screenshots need service restart"))
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(Palette.text)
            Button {
                dismissedMismatchBanner = true
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 9, weight: .bold))
                    .foregroundStyle(Palette.dim)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(ui("Dismiss"))
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(Palette.panel.opacity(0.92), in: Capsule())
        .overlay(Capsule().strokeBorder(Palette.warning.opacity(0.45), lineWidth: 1))
        .help(ui("The background service started before Screen Recording was granted. Close displays and restart the service if screenshots fail."))
    }

    @ViewBuilder
    private var stageContextMenu: some View {
        Button(ui("Pop out window")) {
            model.showPreview(session)
        }
        .disabled(!session.online)

        Button(stream.paused ? ui("Resume") : ui("Pause")) {
            model.togglePaused(for: session)
        }
        .disabled(!session.online)

        Divider()

        Button(ui("Save screenshot…")) {
            run { try await model.screenshot(session) }
        }
        .disabled(!session.online || model.savingScreenshots.contains(session.id))

        Button(ui("Copy screenshot")) {
            run { try await model.copyScreenshot(session) }
        }
        .disabled(!session.online || model.savingScreenshots.contains(session.id))

        Button(ui("Move window here…")) {
            model.openMoveWindowPopover(for: session.id)
        }
        .disabled(!session.online)

        if session.expiresAt != nil {
            Button(ui("Extend 30 min")) {
                run { try await model.renew(session, adding: 1800) }
            }
        }

        Divider()

        Button(ui("Copy session ID")) {
            model.copySessionID(session)
        }

        Divider()

        Button(ui("Close display"), role: .destructive) {
            model.pendingCloseSession = session
        }
    }
}

private struct StageStatusStrip: View {
    @ObservedObject var model: Dashboard
    let session: DisplaySession
    @ObservedObject var stream: DisplayStream
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    @State private var showLocalStreamPopover = false
    @State private var pillHovered = false

    var body: some View {
        HStack(spacing: 10) {
            leftStatus
            Spacer(minLength: 8)
            rightActions
        }
        .padding(.horizontal, 12)
        .frame(height: 32)
        .background(Palette.panel)
    }

    private var leftStatus: some View {
        HStack(spacing: 8) {
            streamStatusPill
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
                            .foregroundStyle(Palette.dim.opacity(0.6))
                            .accessibilityHidden(true)
                        Text(placementText)
                            .font(.system(size: 11))
                            .foregroundStyle(Palette.dim)
                            .lineLimit(1)
                            .fixedSize(horizontal: true, vertical: false)
                    }
                    EmptyView()
                }
            }
        }
    }

    private var streamStatusPill: some View {
        Button {
            showLocalStreamPopover.toggle()
        } label: {
            HStack(spacing: 6) {
                Circle()
                    .fill(statusColor)
                    .frame(width: 6, height: 6)
                    .accessibilityHidden(true)
                Text(streamSummaryText)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Palette.text.opacity(0.92))
                    .monospacedDigit()
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(
                (pillHovered || showLocalStreamPopover) ? Palette.elevated : Palette.stage,
                in: Capsule()
            )
            .overlay(
                Capsule().strokeBorder(
                    (pillHovered || showLocalStreamPopover) ? Palette.dim.opacity(0.55) : Palette.line.opacity(0.8),
                    lineWidth: 1
                )
            )
        }
        .buttonStyle(.plain)
        .fixedSize(horizontal: true, vertical: false)
        .onHover { hovering in
            pillHovered = hovering
        }
        .help(ui("Stream settings"))
    }

    private var rightActions: some View {
        HStack(spacing: 8) {
            if let expires = session.expiresAt {
                TimelineView(.periodic(from: .now, by: 1)) { context in
                    let lease = DisplayUXMath.remainingLeaseLabel(expiresAt: expires, now: context.date)
                    HStack(spacing: 4) {
                        Image(systemName: "clock")
                            .font(.system(size: 10))
                        Text(lease.isExpiring ? ui("Expiring…") : lease.text)
                            .font(.system(size: 11, weight: .medium, design: .monospaced))
                    }
                    .foregroundStyle(lease.isWarning ? Palette.warning : Palette.dim)
                    .fixedSize(horizontal: true, vertical: false)
                    .accessibilityLabel(ui("Time remaining"))
                    .accessibilityValue(lease.isExpiring ? ui("Expiring…") : lease.text)
                }

                Button(ui("+30m")) {
                    run { try await model.renew(session, adding: 1800) }
                }
                .buttonStyle(.plain)
                .font(.system(size: 10, weight: .semibold, design: .monospaced))
                .foregroundStyle(Palette.mint)
                .padding(.horizontal, 7)
                .padding(.vertical, 2)
                .background(Palette.mint.opacity(0.12), in: Capsule())
                .overlay(Capsule().strokeBorder(Palette.mint.opacity(0.4), lineWidth: 1))
                .fixedSize(horizontal: true, vertical: false)
                .help(ui("Extend 30 min"))
            } else {
                Text(ui("No limit"))
                    .font(.system(size: 11))
                    .foregroundStyle(Palette.dim.opacity(0.8))
                    .fixedSize(horizontal: true, vertical: false)
            }

            SmallIconActionButton(
                systemImage: "doc.on.doc",
                help: ui("Copy session ID")
            ) {
                model.copySessionID(session)
            }

            SmallIconActionButton(
                systemImage: "trash",
                destructiveHover: true,
                help: ui("Close display")
            ) {
                model.pendingCloseSession = session
            }
        }
    }

    private var statusColor: Color {
        if !session.online || stream.issue != nil { return Palette.warning }
        if stream.paused { return Palette.dim }
        return Palette.mint
    }

    private var streamSummaryText: String {
        if !session.online { return ui("Offline") }
        if stream.paused { return ui("Paused") }
        if stream.issue != nil { return ui("Stream unavailable") }
        let mode = model.stageNativeSize ? ui("Native") : ui("Auto")
        return "\(ui("Live")) · \(model.stageFPS) FPS · \(mode)"
    }

    private var relativePlacementLabel: String? {
        guard let bounds = session.bounds else { return nil }
        let mainRect = CGDisplayBounds(CGMainDisplayID())
        guard mainRect.width > 0, mainRect.height > 0 else { return nil }
        let reference = DisplayRect(
            x: Int(mainRect.minX.rounded()),
            y: Int(mainRect.minY.rounded()),
            width: Int(mainRect.width.rounded()),
            height: Int(mainRect.height.rounded())
        )
        switch DisplayUXMath.relativePlacement(of: bounds, relativeTo: reference) {
        case .right: return ui("Right of main screen")
        case .left: return ui("Left of main screen")
        case .above: return ui("Above main screen")
        case .below: return ui("Below main screen")
        case .secondary: return ui("Secondary display")
        }
    }
}

private struct SmallIconActionButton: View {
    let systemImage: String
    var highlighted: Bool = false
    var destructiveHover: Bool = false
    var disabled: Bool = false
    let help: String
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        Button(action: action) {
            Image(systemName: systemImage)
                .font(.system(size: 11, weight: .medium))
                .frame(width: 24, height: 22)
                .foregroundStyle(foregroundColor)
                .background(
                    (!disabled && hovered) ? Palette.elevated : Color.clear,
                    in: RoundedRectangle(cornerRadius: 5)
                )
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .onHover { hovering in
            hovered = hovering
        }
        .help(help)
        .accessibilityLabel(help)
    }

    private var foregroundColor: Color {
        if disabled { return Palette.dim.opacity(0.45) }
        if hovered && destructiveHover { return Palette.danger }
        if highlighted { return Palette.mint }
        if hovered { return Palette.text }
        return Palette.dim
    }
}

// MARK: - Wall / Multiview Layout

private struct DisplayWallView: View {
    @ObservedObject var model: Dashboard
    let sessions: [DisplaySession]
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
                let gridColumns = Array(repeating: GridItem(.flexible(), spacing: spacing), count: columns)

                ScrollView {
                    LazyVGrid(columns: gridColumns, spacing: spacing) {
                        ForEach(sessions) { session in
                            WallDisplayTile(
                                session: session,
                                isSelected: session.id == model.selectedSession?.id,
                                isPoppedOut: model.popoutSessionIDs.contains(session.id),
                                isSavingScreenshot: model.savingScreenshots.contains(session.id),
                                screenRecordingGranted: model.localScreenRecordingGranted,
                                showsCursor: model.stageShowsCursor,
                                stream: model.streamHub.stream(for: session),
                                onSelect: {
                                    model.selectedSessionID = session.id
                                },
                                onFocusStage: {
                                    model.selectedSessionID = session.id
                                    model.layoutMode = .stage
                                },
                                onPopOut: {
                                    model.selectedSessionID = session.id
                                    model.showPreview(session)
                                },
                                onSaveScreenshot: {
                                    run { try await model.screenshot(session) }
                                },
                                onCopyScreenshot: {
                                    run { try await model.copyScreenshot(session) }
                                },
                                onMoveWindow: {
                                    model.openMoveWindowPopover(for: session.id)
                                },
                                onExtendLease: {
                                    run { try await model.renew(session, adding: 1800) }
                                },
                                onRecreate: {
                                    run { try await model.recreate(session) }
                                },
                                onRequestPermission: {
                                    SystemPermissions.requestScreenRecording()
                                    model.retryAllStreams()
                                },
                                onOpenScreenRecordingSettings: {
                                    SystemPermissions.openScreenRecordingSettings()
                                },
                                onResume: {
                                    model.setPaused(false, for: session)
                                },
                                onCopyID: {
                                    model.copySessionID(session)
                                },
                                onClose: {
                                    model.pendingCloseSession = session
                                }
                            )
                            .frame(height: tileHeight)
                        }
                    }
                    .padding(outerPadding)
                }
            }

            if let toast = model.toast {
                ToastPillView(toast: toast)
                    .padding(.bottom, 14)
                    .allowsHitTesting(false)
                    .transition(.opacity)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

private struct WallDisplayTile: View {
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
        VStack(spacing: 0) {
            ZStack {
                Palette.stage

                if session.online && screenRecordingGranted {
                    DisplayDiagram(size: session.size)
                        .opacity(stream.hasFrame ? 0 : 0.55)
                    LiveDisplaySurfaceView(stream: stream, config: wallConfig)
                        .allowsHitTesting(false)
                        .accessibilityLabel(ui("Live virtual display"))

                    if let issue = stream.issue {
                        wallOverlayPill(
                            icon: issue.code == .recordingPermission ? "lock.shield" : "exclamationmark.triangle",
                            text: issue.code == .recordingPermission
                                ? ui("Screen Recording required")
                                : ui("Stream unavailable"),
                            actionTitle: issue.code == .recordingPermission
                                ? ui("Allow screen recording")
                                : ui("Try again"),
                            action: {
                                if issue.code == .recordingPermission {
                                    onRequestPermission()
                                } else {
                                    stream.retry()
                                }
                            },
                            secondaryTitle: issue.code == .recordingPermission ? ui("Open System Settings") : nil,
                            secondaryAction: issue.code == .recordingPermission ? onOpenScreenRecordingSettings : nil
                        )
                    } else if stream.paused {
                        wallOverlayPill(
                            icon: "pause.fill",
                            text: ui("Paused"),
                            actionTitle: ui("Resume"),
                            action: onResume
                        )
                    }
                } else if !session.online {
                    DisplayDiagram(size: session.size)
                        .opacity(0.35)
                    wallOverlayPill(
                        icon: "exclamationmark.triangle",
                        text: ui("Offline"),
                        actionTitle: ui("Recreate"),
                        action: onRecreate
                    )
                } else {
                    DisplayDiagram(size: session.size)
                        .opacity(0.45)
                    wallOverlayPill(
                        icon: "lock.shield",
                        text: ui("Screen Recording required"),
                        actionTitle: ui("Allow screen recording"),
                        action: onRequestPermission,
                        secondaryTitle: ui("Open System Settings"),
                        secondaryAction: onOpenScreenRecordingSettings
                    )
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .clipped()

            Rectangle().fill(Palette.line.opacity(0.65)).frame(height: 1)

            HStack(spacing: 8) {
                Circle()
                    .fill(statusDotColor)
                    .frame(width: 6, height: 6)
                    .accessibilityHidden(true)
                Text(session.name)
                    .font(.system(size: 12, weight: .semibold))
                    .lineLimit(1)
                    .truncationMode(.tail)
                Text(session.size.label)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(Palette.dim)
                    .fixedSize()
                if let expires = session.expiresAt {
                    CompactLeaseBadge(expiresAt: expires)
                }

                Spacer(minLength: 6)

                HStack(spacing: 4) {
                    SmallIconActionButton(
                        systemImage: "rectangle",
                        help: ui("Focus in Stage"),
                        action: onFocusStage
                    )
                    SmallIconActionButton(
                        systemImage: "pip.enter",
                        highlighted: isPoppedOut,
                        disabled: !session.online,
                        help: ui("Pop out window"),
                        action: onPopOut
                    )
                    SmallIconActionButton(
                        systemImage: "camera",
                        disabled: !session.online || isSavingScreenshot,
                        help: ui("Save screenshot…"),
                        action: onSaveScreenshot
                    )
                    SmallIconActionButton(
                        systemImage: "trash",
                        destructiveHover: true,
                        help: ui("Close display"),
                        action: onClose
                    )
                }
            }
            .padding(.horizontal, 10)
            .frame(height: 36)
            .background(Palette.panel)
        }
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .overlay(
            RoundedRectangle(cornerRadius: 10)
                .strokeBorder(
                    isSelected ? Palette.mint : (hovered ? Palette.dim.opacity(0.55) : Palette.line),
                    lineWidth: isSelected ? 1.5 : 1
                )
                .allowsHitTesting(false)
        )
        .contentShape(RoundedRectangle(cornerRadius: 10))
        .onHover { hovering in
            hovered = hovering
        }
        .onTapGesture {
            onSelect()
        }
        .simultaneousGesture(
            TapGesture(count: 2).onEnded {
                onFocusStage()
            }
        )
        .contextMenu {
            Button(ui("Focus in Stage")) { onFocusStage() }
            Button(ui("Pop out window")) { onPopOut() }
                .disabled(!session.online)
            Divider()
            Button(ui("Save screenshot…")) { onSaveScreenshot() }
                .disabled(!session.online || isSavingScreenshot)
            Button(ui("Copy screenshot")) { onCopyScreenshot() }
                .disabled(!session.online || isSavingScreenshot)
            Button(ui("Move window here…")) { onMoveWindow() }
                .disabled(!session.online)
            if session.expiresAt != nil {
                Button(ui("Extend 30 min")) { onExtendLease() }
            }
            Divider()
            Button(ui("Copy session ID")) { onCopyID() }
            Divider()
            Button(ui("Close display"), role: .destructive) { onClose() }
        }
    }

    private var statusDotColor: Color {
        if !session.online { return Palette.warning }
        if stream.paused { return Palette.dim }
        return Palette.mint
    }

    private func wallOverlayPill(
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
                    .foregroundStyle(Palette.warning)
                Text(text)
                    .font(.system(size: 12, weight: .medium))
            }
            HStack(spacing: 6) {
                Button(actionTitle, action: action)
                    .buttonStyle(OutlineButton())
                if let secondaryTitle, let secondaryAction {
                    Button(secondaryTitle, action: secondaryAction)
                        .buttonStyle(OutlineButton())
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(RoundedRectangle(cornerRadius: 10).fill(Palette.panel.opacity(0.92)))
        .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(Palette.line, lineWidth: 1))
    }
}

// MARK: - Stream & Display Settings Popover

private struct StreamSettingsPopover: View {
    @ObservedObject var model: Dashboard
    let session: DisplaySession
    @ObservedObject var stream: DisplayStream
    @Binding var isPresented: Bool
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Frame rate"))
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Palette.dim)
                Picker(ui("Frame rate"), selection: $model.stageFPS) {
                    Text(verbatim: "15").tag(15)
                    Text(verbatim: "30").tag(30)
                    Text(verbatim: "60").tag(60)
                }
                .labelsHidden()
                .pickerStyle(.segmented)
                .accessibilityLabel(ui("Preview frame rate"))
            }

            VStack(alignment: .leading, spacing: 8) {
                Toggle(ui("Native resolution"), isOn: $model.stageNativeSize)
                    .toggleStyle(.checkbox)
                    .font(.system(size: 12))
                Toggle(ui("Show cursor"), isOn: $model.stageShowsCursor)
                    .toggleStyle(.checkbox)
                    .font(.system(size: 12))
            }

            Button {
                model.togglePaused(for: session)
            } label: {
                Label(
                    stream.paused ? ui("Resume") : ui("Pause"),
                    systemImage: stream.paused ? "play.fill" : "pause.fill"
                )
                .frame(maxWidth: .infinity)
            }
            .buttonStyle(OutlineButton())
            .disabled(!session.online)

            Divider()

            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Lease"))
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Palette.dim)
                if session.expiresAt != nil {
                    HStack(spacing: 8) {
                        Button {
                            isPresented = false
                            run { try await model.renew(session, adding: 1800) }
                        } label: {
                            Text(ui("+30m"))
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(OutlineButton())

                        Button {
                            isPresented = false
                            run { try await model.renew(session, adding: 3600) }
                        } label: {
                            Text(ui("+1h"))
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(OutlineButton())
                    }
                } else {
                    Text(ui("No limit"))
                        .font(.system(size: 12))
                        .foregroundStyle(Palette.dim)
                }
            }

            Divider()

            VStack(alignment: .leading, spacing: 2) {
                HoverPopoverActionRow(title: ui("Copy session ID"), systemImage: "doc.on.doc") {
                    isPresented = false
                    model.copySessionID(session)
                }
                HoverPopoverActionRow(title: ui("Copy screenshot command"), systemImage: "terminal") {
                    isPresented = false
                    model.copyCLISnippet(
                        "agentscreen screenshot \(session.id.uuidString) --output screenshot.png",
                        label: ui("screenshot command")
                    )
                }
                HoverPopoverActionRow(title: ui("Copy move command"), systemImage: "terminal") {
                    isPresented = false
                    model.copyCLISnippet(
                        "agentscreen move \(session.id.uuidString) --pid <PID>",
                        label: ui("move command")
                    )
                }
            }

            Divider()

            HoverPopoverActionRow(
                title: ui("Close display"),
                systemImage: "trash",
                destructive: true
            ) {
                isPresented = false
                model.pendingCloseSession = session
            }
        }
        .padding(14)
        .frame(width: 248)
        .background(Palette.panel)
        .foregroundStyle(Palette.text)
        .tint(Palette.mint)
    }
}

private struct HoverPopoverActionRow: View {
    let title: String
    let systemImage: String
    var destructive: Bool = false
    let action: () -> Void

    @State private var hovered = false

    var body: some View {
        Button(action: action) {
            HStack(spacing: 7) {
                Image(systemName: systemImage)
                    .font(.system(size: 11))
                    .foregroundStyle(destructive ? Palette.danger : Palette.dim)
                    .frame(width: 14)
                Text(title)
                    .font(.system(size: 12, weight: destructive ? .medium : .regular))
                    .foregroundStyle(destructive ? Palette.danger : Palette.text)
                Spacer()
            }
            .padding(.horizontal, 6)
            .padding(.vertical, 5)
            .background(
                hovered ? (destructive ? Palette.danger.opacity(0.14) : Palette.elevated) : Color.clear,
                in: RoundedRectangle(cornerRadius: 6)
            )
            .contentShape(RoundedRectangle(cornerRadius: 6))
        }
        .buttonStyle(.plain)
        .onHover { hovering in
            hovered = hovering
        }
    }
}

// MARK: - Move Window Popover

private struct MoveWindowPopover: View {
    @ObservedObject var model: Dashboard
    let session: DisplaySession
    let run: (@escaping @MainActor () async throws -> Void) -> Void

    @State private var allWindows: [MovableWindow] = []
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
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(ui("Move window here"))
                    .font(.system(size: 13, weight: .semibold))
                Spacer()
                SmallIconActionButton(
                    systemImage: "arrow.clockwise",
                    disabled: loading,
                    help: ui("Refresh")
                ) {
                    Task { await reloadWindows() }
                }
            }

            if !model.localAccessibilityGranted || model.doctor?.accessibilityGranted == false {
                accessibilityBanner
            }

            if loading {
                HStack {
                    Spacer()
                    ProgressView().controlSize(.small)
                    Spacer()
                }
                .frame(height: 120)
            } else if allWindows.isEmpty {
                Text(ui("No open app windows found."))
                    .font(.system(size: 12))
                    .foregroundStyle(Palette.dim)
                    .frame(maxWidth: .infinity, minHeight: 80)
            } else {
                ScrollView(.vertical) {
                    VStack(alignment: .leading, spacing: 10) {
                        if !windowsOnDisplay.isEmpty {
                            VStack(alignment: .leading, spacing: 4) {
                                Text(ui("On this display"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(Palette.dim)
                                ForEach(windowsOnDisplay) { win in
                                    windowRow(win, alreadyHere: true)
                                }
                            }
                        }

                        if !otherWindows.isEmpty {
                            VStack(alignment: .leading, spacing: 4) {
                                Text(ui("Other windows"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(Palette.dim)
                                ForEach(otherWindows) { win in
                                    windowRow(win, alreadyHere: false)
                                }
                            }
                        }
                    }
                }
                .frame(maxHeight: 260)
            }

            Divider()

            VStack(alignment: .leading, spacing: 6) {
                Text(ui("You can also drag windows past the edge of your main screen."))
                    .font(.system(size: 10))
                    .foregroundStyle(Palette.dim.opacity(0.85))
                    .fixedSize(horizontal: false, vertical: true)

                HStack(spacing: 8) {
                    Text(verbatim: "agentscreen move \(session.id.uuidString.prefix(8))… --pid <PID>")
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundStyle(Palette.dim)
                        .lineLimit(1)
                    Spacer()
                    SmallIconActionButton(
                        systemImage: "doc.on.doc",
                        help: ui("Copy move command")
                    ) {
                        model.copyCLISnippet(
                            "agentscreen move \(session.id.uuidString) --pid <PID>",
                            label: ui("move command")
                        )
                    }
                }
            }
        }
        .padding(14)
        .frame(width: 340)
        .background(Palette.panel)
        .foregroundStyle(Palette.text)
        .tint(Palette.mint)
        .task {
            await reloadWindows()
        }
    }

    private var accessibilityBanner: some View {
        VStack(alignment: .leading, spacing: 8) {
            if model.hasDaemonAccessibilityMismatch {
                HStack(alignment: .top, spacing: 7) {
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 12))
                        .foregroundStyle(Palette.warning)
                        .padding(.top, 1)
                    Text(ui("The background service needs a restart to use Accessibility permission."))
                        .font(.system(size: 11))
                        .foregroundStyle(Palette.dim)
                        .fixedSize(horizontal: false, vertical: true)
                }
                if (model.sessions ?? []).isEmpty {
                    HStack(spacing: 6) {
                        Button(ui("Restart service")) {
                            run {
                                try await model.restartDaemonIfIdle()
                                await reloadWindows()
                            }
                        }
                        .buttonStyle(FilledButton(compact: true))

                        Button(ui("Check again")) {
                            Task { await reloadWindows() }
                        }
                        .buttonStyle(OutlineButton())
                    }
                } else {
                    Text(ui("Close active displays, then restart the service."))
                        .font(.system(size: 10))
                        .foregroundStyle(Palette.dim.opacity(0.85))
                        .fixedSize(horizontal: false, vertical: true)

                    Button(ui("Check again")) {
                        Task { await reloadWindows() }
                    }
                    .buttonStyle(OutlineButton())
                }
            } else {
                HStack(alignment: .top, spacing: 7) {
                    Image(systemName: "lock.shield")
                        .font(.system(size: 12))
                        .foregroundStyle(Palette.warning)
                        .padding(.top, 1)
                    Text(ui("Accessibility permission is required to move app windows."))
                        .font(.system(size: 11))
                        .foregroundStyle(Palette.dim)
                        .fixedSize(horizontal: false, vertical: true)
                }
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        Button(ui("Grant Accessibility")) {
                            SystemPermissions.requestAccessibilityPrompt()
                            Task { await reloadWindows() }
                        }
                        .buttonStyle(FilledButton(compact: true))

                        Button(ui("Check again")) {
                            Task { await reloadWindows() }
                        }
                        .buttonStyle(OutlineButton())
                    }

                    Button(ui("Open System Settings")) {
                        SystemPermissions.openAccessibilitySettings()
                    }
                    .buttonStyle(OutlineButton())
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 8).fill(Palette.stage))
        .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Palette.warning.opacity(0.45), lineWidth: 1))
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
        allWindows = fetched
        loading = false
    }
}

private struct MoveWindowRow: View {
    let window: MovableWindow
    let alreadyHere: Bool
    let fits: Bool
    let canMove: Bool
    let onTap: () -> Void

    @State private var hovered = false

    var body: some View {
        let appIcon = NSRunningApplication(processIdentifier: window.pid)?.icon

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
                        .foregroundStyle(Palette.dim)
                        .frame(width: 20, height: 20)
                }

                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(window.appName)
                            .font(.system(size: 12, weight: .medium))
                            .lineLimit(1)
                        if let title = window.title, !title.isEmpty {
                            Text(title)
                                .font(.system(size: 11))
                                .foregroundStyle(Palette.dim)
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                    }

                    HStack(spacing: 6) {
                        Text(verbatim: "\(window.bounds.width) × \(window.bounds.height)")
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(Palette.dim)
                        if !alreadyHere && !fits {
                            Text(ui("Too large for this display"))
                                .font(.system(size: 10, weight: .medium))
                                .foregroundStyle(Palette.warning)
                        }
                    }
                }

                Spacer(minLength: 4)

                if alreadyHere {
                    Image(systemName: "checkmark")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(Palette.mint)
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 6)
            .background(
                RoundedRectangle(cornerRadius: 7)
                    .fill(
                        alreadyHere
                            ? Palette.stage.opacity(0.6)
                            : ((canMove && hovered) ? Palette.elevated : Palette.elevated.opacity(0.65))
                    )
            )
            .overlay(
                RoundedRectangle(cornerRadius: 7)
                    .strokeBorder(
                        (canMove && hovered) ? Palette.mint.opacity(0.6) : Palette.line.opacity(0.75),
                        lineWidth: 1
                    )
            )
            .opacity(alreadyHere || fits ? 1.0 : 0.65)
            .contentShape(RoundedRectangle(cornerRadius: 7))
        }
        .buttonStyle(.plain)
        .disabled(!canMove)
        .onHover { hovering in
            hovered = hovering
        }
    }
}

// MARK: - Shared Badges & Reusable Styles

private struct CompactLeaseBadge: View {
    let expiresAt: Date

    var body: some View {
        TimelineView(.periodic(from: .now, by: 1)) { context in
            let lease = DisplayUXMath.remainingLeaseLabel(expiresAt: expiresAt, now: context.date)
            Text(lease.isExpiring ? ui("Expiring…") : lease.text)
                .font(.system(size: 10, weight: .medium, design: .monospaced))
                .foregroundStyle(lease.isWarning ? Palette.warning : Palette.dim)
                .accessibilityLabel(ui("Time remaining"))
                .accessibilityValue(lease.isExpiring ? ui("Expiring…") : lease.text)
        }
    }
}

private struct ToastPillView: View {
    let toast: ToastMessage

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: toast.systemImage)
                .font(.system(size: 11))
                .foregroundStyle(toast.isWarning ? Palette.warning : Palette.mint)
            Text(toast.text)
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(Palette.text)
                .lineLimit(1)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 5)
        .background(Palette.elevated.opacity(0.96), in: Capsule())
        .overlay(
            Capsule()
                .strokeBorder(
                    (toast.isWarning ? Palette.warning : Palette.mint).opacity(0.5),
                    lineWidth: 1
                )
        )
        .shadow(color: Color.black.opacity(0.32), radius: 8, x: 0, y: 3)
    }
}

struct DisplayDiagram: View {
    let size: PixelSize

    var body: some View {
        let ratio = Double(size.width) / Double(size.height)
        let width = min(110.0, 62.0 * ratio)
        let height = width / ratio
        VStack(spacing: 5) {
            RoundedRectangle(cornerRadius: 6).fill(
                LinearGradient(colors: [Palette.line.opacity(0.8), Palette.panel],
                               startPoint: .topLeading, endPoint: .bottomTrailing)
            )
            .strokeBorder(Palette.dim.opacity(0.28), lineWidth: 1)
            .frame(width: width, height: height)
            Capsule().fill(Palette.dim.opacity(0.28)).frame(width: 23, height: 2)
        }
        .accessibilityHidden(true)
    }
}

struct FilledButton: ButtonStyle {
    var compact: Bool = false
    @Environment(\.isEnabled) private var enabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: compact ? 12 : 13, weight: .semibold))
            .padding(.horizontal, compact ? 10 : 12)
            .padding(.vertical, compact ? 5 : 8)
            .background(
                Palette.mint.opacity(enabled ? (configuration.isPressed ? 0.72 : 1) : 0.42),
                in: RoundedRectangle(cornerRadius: compact ? 6 : 8)
            )
            .foregroundStyle(Palette.canvas)
    }
}

struct OutlineButton: ButtonStyle {
    @Environment(\.isEnabled) private var enabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 12, weight: .medium))
            .padding(.horizontal, 9)
            .padding(.vertical, 6)
            .background(configuration.isPressed ? Palette.line : .clear, in: RoundedRectangle(cornerRadius: 6))
            .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Palette.line, lineWidth: 1))
            .foregroundStyle(enabled ? Palette.text : Palette.dim)
    }
}
