import AppKit
import DisplayCore
import SwiftUI

/// Restrained Menu Bar companion popover providing 1-click display status,
/// Focus-in-Studio / Pop-out / Screenshot actions, and instant preset creation.
public struct MenuBarPopoverView: View {
    @ObservedObject public var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language

    public let onOpenStudio: () -> Void
    public let onFocusSession: (DisplaySession) -> Void
    public let onPopOutSession: (DisplaySession) -> Void
    public let onScreenshot: (DisplaySession) -> Void
    public let onQuickCreate: (DisplayPreset) -> Void
    public let onCloseSession: (DisplaySession) -> Void
    public let onOpenPermissions: () -> Void
    public let onQuit: () -> Void

    public init(
        model: Dashboard,
        onOpenStudio: @escaping () -> Void,
        onFocusSession: @escaping (DisplaySession) -> Void,
        onPopOutSession: @escaping (DisplaySession) -> Void,
        onScreenshot: @escaping (DisplaySession) -> Void,
        onQuickCreate: @escaping (DisplayPreset) -> Void,
        onCloseSession: @escaping (DisplaySession) -> Void,
        onOpenPermissions: @escaping () -> Void,
        onQuit: @escaping () -> Void
    ) {
        self.model = model
        self.onOpenStudio = onOpenStudio
        self.onFocusSession = onFocusSession
        self.onPopOutSession = onPopOutSession
        self.onScreenshot = onScreenshot
        self.onQuickCreate = onQuickCreate
        self.onCloseSession = onCloseSession
        self.onOpenPermissions = onOpenPermissions
        self.onQuit = onQuit
    }

    private var sessions: [DisplaySession] {
        model.sessions ?? []
    }

    private var onlineCount: Int {
        sessions.filter(\.online).count
    }

    private var needsRecordingAttention: Bool {
        !model.localScreenRecordingGranted || model.hasDaemonRecordingMismatch
    }

    private var canCreateNow: Bool {
        model.canCreateDisplay && !model.connectionState.isOffline
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(alignment: .leading, spacing: 0) {
            // Header
            HStack(spacing: StudioSpacing.xs) {
                AgentScreenMark(size: 22)
                Text(verbatim: "AgentScreen")
                    .font(StudioTypography.sectionTitle)
                    .foregroundStyle(palette.inkPrimary.color)

                if onlineCount > 0 {
                    StudioMonoChip(
                        uiFormat("%@ active", language: language, String(onlineCount)),
                        tone: .live
                    )
                }

                Spacer()

                Button(action: onOpenStudio) {
                    Image(systemName: "arrow.up.forward.app")
                        .font(.system(size: 12, weight: .medium))
                }
                .buttonStyle(StudioIconButtonStyle())
                .help(ui("Open AgentScreen", language: language))
                .accessibilityLabel(ui("Open AgentScreen", language: language))
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 12)

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            // Conditional Permission Warning
            if needsRecordingAttention {
                Button(action: onOpenPermissions) {
                    HStack(spacing: StudioSpacing.xs) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(palette.statusWarning.color)
                        Text(ui("Screen Recording permission required", language: language))
                            .font(StudioTypography.caption)
                            .foregroundStyle(palette.inkPrimary.color)
                            .lineLimit(1)
                        Spacer()
                        Image(systemName: "chevron.right")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(palette.inkTertiary.color)
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(palette.statusWarningSoft.color)
                }
                .buttonStyle(.plain)

                Rectangle().fill(palette.borderHairline.color).frame(height: 1)
            }

            // Active Displays List
            if sessions.isEmpty {
                HStack(spacing: StudioSpacing.xs) {
                    Image(systemName: "display")
                        .font(.system(size: 13, weight: .regular))
                        .foregroundStyle(palette.inkTertiary.color)
                    Text(ui("No active virtual displays", language: language))
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(palette.inkSecondary.color)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 14)
                .padding(.vertical, 16)
            } else {
                VStack(spacing: 4) {
                    ForEach(sessions) { session in
                        MenuBarDisplayRow(
                            session: session,
                            isPoppedOut: model.popoutSessionIDs.contains(session.id),
                            isSelected: model.selectedSession?.id == session.id,
                            onFocus: { onFocusSession(session) },
                            onPopOut: { onPopOutSession(session) },
                            onScreenshot: { onScreenshot(session) },
                            onClose: { onCloseSession(session) }
                        )
                    }
                }
                .padding(.horizontal, 8)
                .padding(.vertical, 8)
            }

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            // Quick Create Strip
            VStack(alignment: .leading, spacing: StudioSpacing.xs) {
                HStack {
                    Text(ui("Quick create", language: language).uppercased())
                        .font(StudioTypography.microLabel)
                        .tracking(0.7)
                        .foregroundStyle(palette.inkTertiary.color)
                    Spacer()
                    Text(verbatim: "\(sessions.count) / \(DisplayRegistry.maximumDisplays)")
                        .studioMicroMetricStyle()
                        .foregroundStyle(model.isAtCapacity ? palette.statusWarning.color : palette.inkTertiary.color)
                }

                HStack(spacing: 6) {
                    quickCreatePill(palette: palette, preset: .fhd1080, label: "+ 1080p")
                    quickCreatePill(palette: palette, preset: .qhd1440, label: "+ 1440p")
                    quickCreatePill(
                        palette: palette,
                        preset: .portrait,
                        label: "+ " + ui("Portrait", language: language)
                    )
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)

            Rectangle().fill(palette.borderHairline.color).frame(height: 1)

            // Footer Bar
            HStack {
                Button(ui("Open AgentScreen", language: language), action: onOpenStudio)
                    .buttonStyle(.plain)
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkPrimary.color)

                Spacer()

                Button(ui("Quit", language: language), action: onQuit)
                    .buttonStyle(.plain)
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkSecondary.color)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .background(palette.surfaceStage.color.opacity(0.6))
        }
        .frame(width: StudioWindowSize.menuBarWidth)
        .background(palette.surfaceElevated.color)
    }

    private func quickCreatePill(palette: StudioPalette, preset: DisplayPreset, label: String) -> some View {
        Button {
            onQuickCreate(preset)
        } label: {
            Text(verbatim: label)
                .font(StudioTypography.caption)
                .foregroundStyle(canCreateNow ? palette.inkPrimary.color : palette.inkTertiary.color)
                .frame(maxWidth: .infinity)
                .padding(.vertical, 6)
                .background(
                    RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                        .fill(palette.surfaceSubtle.color.opacity(canCreateNow ? 1 : 0.5))
                )
                .overlay(
                    RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                        .strokeBorder(palette.borderHairline.color, lineWidth: 1)
                )
        }
        .buttonStyle(.plain)
        .disabled(!canCreateNow)
    }
}

private struct MenuBarDisplayRow: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let session: DisplaySession
    let isPoppedOut: Bool
    let isSelected: Bool
    let onFocus: () -> Void
    let onPopOut: () -> Void
    let onScreenshot: () -> Void
    let onClose: () -> Void

    @State private var hovered = false

    private var isExpiringSoon: Bool {
        guard let expires = session.expiresAt else { return false }
        let clock = (!animationsEnabled ? session.createdAt : nil) ?? Date()
        let remaining = expires.timeIntervalSince(clock)
        return remaining > 0 && remaining <= 300
    }

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let dotTone: StudioStatusTone = {
            if !session.online || session.resolvedState == .offline || session.resolvedState == .expiring || isExpiringSoon {
                return .warning
            }
            return (isPoppedOut || isSelected) ? .accent : .live
        }()

        HStack(spacing: StudioSpacing.xs) {
            LiveSignalDot(tone: dotTone, pulsing: false, size: 5.5)

            Button(action: onFocus) {
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(verbatim: session.name)
                        .font(StudioTypography.bodyMedium)
                        .foregroundStyle(palette.inkPrimary.color)
                        .lineLimit(1)
                    Text(verbatim: session.size.label)
                        .studioMicroMetricStyle()
                        .foregroundStyle(palette.inkSecondary.color)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if session.online {
                Button(action: onPopOut) {
                    Image(systemName: isPoppedOut ? "macwindow" : "pip.enter")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(isPoppedOut ? palette.accentInk.color : palette.inkSecondary.color)
                        .frame(width: 24, height: 24)
                }
                .buttonStyle(.plain)
                .help(ui("Pop out window", language: language))
                .accessibilityLabel(ui("Pop out window", language: language))

                Button(action: onScreenshot) {
                    Image(systemName: "camera")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(palette.inkSecondary.color)
                        .frame(width: 24, height: 24)
                }
                .buttonStyle(.plain)
                .help(ui("Save screenshot…", language: language))
                .accessibilityLabel(ui("Save screenshot…", language: language))
            }

            Button(action: onClose) {
                Image(systemName: "xmark")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(hovered ? palette.statusDanger.color : palette.inkTertiary.color)
                    .frame(width: 22, height: 22)
            }
            .buttonStyle(.plain)
            .help(ui("Close display", language: language))
            .accessibilityLabel(ui("Close display", language: language))
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 7)
        .background(
            RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                .fill(hovered ? palette.surfaceSubtle.color : .clear)
        )
        .onHover { hovered = $0 }
    }
}
