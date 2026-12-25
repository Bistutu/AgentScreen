import DisplayCore
import SwiftUI

/// Frictionless Permissions, Appearance (`System | Light | Dark`), and Service Diagnostics sheet (`⌘,`).
public struct PermissionsSheetView: View {
    @ObservedObject public var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    @AppStorage(StudioAppearance.storageKey) private var appearanceRaw = StudioAppearance.system.rawValue
    @Namespace private var appearanceNamespace

    public let onDismiss: (() -> Void)?
    @State private var refreshing = false
    @State private var restarting = false
    @State private var localError: String?

    public init(model: Dashboard, onDismiss: (() -> Void)? = nil) {
        self.model = model
        self.onDismiss = onDismiss
    }

    private var selectedAppearance: StudioAppearance {
        StudioAppearance.resolved(rawValue: appearanceRaw)
    }

    private var recordingStatus: PermissionStatus {
        if model.hasDaemonRecordingMismatch { return .needsRestart }
        if let docStatus = model.doctor?.resolvedScreenRecording, docStatus == .simulated {
            return .simulated
        }
        return model.localScreenRecordingGranted ? .granted : .denied
    }

    private var accessibilityStatus: PermissionStatus {
        if model.hasDaemonAccessibilityMismatch { return .needsRestart }
        if let docStatus = model.doctor?.resolvedAccessibility, docStatus == .simulated {
            return .simulated
        }
        return model.localAccessibilityGranted ? .granted : .denied
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        VStack(alignment: .leading, spacing: 10) {
            // Header
            HStack(spacing: StudioSpacing.sm) {
                AgentScreenMark(size: 28)
                VStack(alignment: .leading, spacing: 2) {
                    Text(ui("Permissions & Settings", language: language))
                        .font(StudioTypography.windowTitle)
                        .tracking(-0.2)
                        .foregroundStyle(palette.inkPrimary.color)
                    Text(ui("AgentScreen requests only the macOS permissions needed for the features you use.", language: language))
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(palette.inkSecondary.color)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }

            // Permission Rows
            VStack(spacing: 8) {
                permissionRow(
                    palette: palette,
                    icon: "record.circle",
                    title: ui("Screen Recording", language: language),
                    optionalBadge: nil,
                    description: ui("Required for Live Studio, pop-out previews, and PNG screenshots.", language: language),
                    status: recordingStatus,
                    isRequired: true,
                    onRequest: {
                        model.requestScreenRecordingPermission()
                    },
                    onOpenSettings: {
                        SystemPermissions.openScreenRecordingSettings()
                    }
                )

                permissionRow(
                    palette: palette,
                    icon: "accessibility",
                    title: ui("Accessibility", language: language),
                    optionalBadge: ui("Optional", language: language),
                    description: ui("Used only when moving other apps’ windows.", language: language),
                    status: accessibilityStatus,
                    isRequired: false,
                    onRequest: {
                        model.requestAccessibilityPermission()
                    },
                    onOpenSettings: {
                        SystemPermissions.openAccessibilitySettings()
                    }
                )
            }

            // Appearance Row (System | Light | Dark)
            appearanceRow(palette: palette)

            // Service Status Footer Card
            if let doctor = model.doctor {
                VStack(alignment: .leading, spacing: StudioSpacing.xs) {
                    Text(ui("Service Status", language: language).uppercased())
                        .font(StudioTypography.microLabel)
                        .tracking(0.7)
                        .foregroundStyle(palette.inkTertiary.color)

                    HStack(spacing: StudioSpacing.xs) {
                        LiveSignalDot(
                            tone: doctor.virtualDisplayAvailable ? .live : .warning,
                            pulsing: false,
                            size: 6
                        )

                        Text(
                            ui(
                                doctor.resolvedBackend == .mock
                                    ? "Simulated Mock Backend"
                                    : "macOS Virtual Display",
                                language: language
                            )
                        )
                        .font(StudioTypography.caption)
                        .foregroundStyle(palette.inkPrimary.color)

                        Spacer()

                        StudioMonoChip(
                            uiFormat("PID %@", language: language, String(doctor.pid)),
                            tone: .neutral
                        )
                    }

                    Text(
                        ui(
                            doctor.virtualDisplayAvailable
                                ? "Virtual Display API available"
                                : "Virtual Display API unavailable",
                            language: language
                        )
                    )
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.inkSecondary.color)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(
                    RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous)
                        .fill(palette.surfaceStage.color)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous)
                        .strokeBorder(palette.borderHairline.color, lineWidth: 1)
                )
            }

            if let localError {
                Text(localError)
                    .font(StudioTypography.captionRegular)
                    .foregroundStyle(palette.statusWarning.color)
                    .fixedSize(horizontal: false, vertical: true)
            }

            // Footer Buttons
            HStack(spacing: StudioSpacing.xs) {
                Button {
                    refreshing = true
                    localError = nil
                    Task {
                        model.refreshLocalPermissions()
                        await model.refresh(startIfNeeded: false, includeDoctor: true)
                        refreshing = false
                    }
                } label: {
                    HStack(spacing: 5) {
                        if refreshing {
                            ProgressView().controlSize(.mini)
                        } else {
                            Image(systemName: "arrow.clockwise")
                                .font(.system(size: 11, weight: .semibold))
                        }
                        Text(ui("Refresh", language: language))
                    }
                }
                .buttonStyle(StudioSecondaryButtonStyle(compact: true))
                .disabled(refreshing || restarting)

                Spacer()

                Button(ui("Done", language: language)) {
                    if let onDismiss {
                        onDismiss()
                    } else {
                        dismiss()
                    }
                }
                .buttonStyle(StudioPrimaryButtonStyle(compact: true))
                .keyboardShortcut(.defaultAction)
            }
            .padding(.top, 2)
        }
        .padding(16)
        .frame(width: StudioWindowSize.permissionsWidth)
        .background(palette.surfaceElevated.color)
    }

    private func appearanceRow(palette: StudioPalette) -> some View {
        HStack(spacing: StudioSpacing.sm) {
            HStack(spacing: StudioSpacing.xs) {
                Image(systemName: "circle.lefthalf.filled")
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(palette.inkSecondary.color)
                    .frame(width: 20)
                Text(ui("Appearance", language: language))
                    .font(StudioTypography.bodySemibold)
                    .foregroundStyle(palette.inkPrimary.color)
            }

            Spacer(minLength: StudioSpacing.xs)

            HStack(spacing: 2) {
                ForEach(StudioAppearance.allCases) { option in
                    let isSelected = selectedAppearance == option
                    Button {
                        withAnimation(
                            MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)
                        ) {
                            appearanceRaw = option.rawValue
                        }
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: option.iconName)
                                .font(.system(size: 10, weight: .semibold))
                            Text(ui(option.labelKey, language: language))
                                .font(StudioTypography.caption)
                                .lineLimit(1)
                        }
                        .foregroundStyle(isSelected ? palette.inkPrimary.color : palette.inkSecondary.color)
                        .padding(.horizontal, 9)
                        .padding(.vertical, 5)
                        .background {
                            if isSelected {
                                RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                                    .fill(palette.surfaceElevated.color)
                                    .overlay(
                                        RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                                            .strokeBorder(palette.borderHairline.color, lineWidth: 0.75)
                                    )
                                    .shadow(color: palette.shadowColor.color.opacity(0.10), radius: 2, x: 0, y: 1)
                                    .matchedGeometryEffect(id: "appearance-thumb", in: appearanceNamespace)
                            }
                        }
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(2.5)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(palette.surfaceSubtle.color)
            )
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity)
        .background(
            RoundedRectangle(cornerRadius: StudioRadius.hud, style: .continuous)
                .fill(palette.surfaceCanvas.color)
        )
        .overlay(
            RoundedRectangle(cornerRadius: StudioRadius.hud, style: .continuous)
                .strokeBorder(palette.borderHairline.color, lineWidth: 1)
        )
    }

    private func permissionRow(
        palette: StudioPalette,
        icon: String,
        title: String,
        optionalBadge: String?,
        description: String,
        status: PermissionStatus,
        isRequired: Bool,
        onRequest: @escaping () -> Void,
        onOpenSettings: @escaping () -> Void
    ) -> some View {
        let badge = statusBadge(for: status, isRequired: isRequired)

        return VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .center, spacing: StudioSpacing.xs) {
                Image(systemName: icon)
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(badge.tone.foreground(in: palette))
                    .frame(width: 20)

                Text(verbatim: title)
                    .font(StudioTypography.bodySemibold)
                    .foregroundStyle(palette.inkPrimary.color)

                if let optionalBadge {
                    StudioMonoChip(optionalBadge, tone: .neutral)
                }

                Spacer()

                StudioStatusBadge(
                    label: badge.label,
                    tone: badge.tone,
                    pulsing: false,
                    iconName: status.isAuthorized ? "checkmark.circle.fill" : nil
                )
            }

            Text(verbatim: description)
                .font(StudioTypography.captionRegular)
                .foregroundStyle(palette.inkSecondary.color)
                .fixedSize(horizontal: false, vertical: true)

            if status == .needsRestart {
                HStack(spacing: StudioSpacing.xs) {
                    Button(ui("Restart service", language: language)) {
                        restarting = true
                        localError = nil
                        Task {
                            defer { restarting = false }
                            do {
                                try await model.restartDaemonIfIdle()
                            } catch {
                                localError = error.localizedDescription
                            }
                        }
                    }
                    .buttonStyle(StudioPrimaryButtonStyle(compact: true))
                    .disabled(restarting)
                }
                .padding(.top, 2)
            } else if !status.isAuthorized {
                HStack(spacing: StudioSpacing.xs) {
                    if isRequired {
                        Button(ui("Grant", language: language), action: onRequest)
                            .buttonStyle(StudioPrimaryButtonStyle(compact: true))
                    }
                    Button(ui("Open System Settings", language: language), action: onOpenSettings)
                        .buttonStyle(StudioSecondaryButtonStyle(compact: true))
                }
                .padding(.top, 2)
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: StudioRadius.hud, style: .continuous)
                .fill(palette.surfaceCanvas.color)
        )
        .overlay(
            RoundedRectangle(cornerRadius: StudioRadius.hud, style: .continuous)
                .strokeBorder(palette.borderHairline.color, lineWidth: 1)
        )
    }

    private func statusBadge(for status: PermissionStatus, isRequired: Bool) -> (label: String, tone: StudioStatusTone) {
        switch status {
        case .granted:
            return (ui("Granted", language: language), .live)
        case .simulated:
            return (ui("Simulated", language: language), .accent)
        case .needsRestart:
            return (ui("Restart Needed", language: language), .warning)
        case .denied:
            if isRequired {
                return (ui("Required", language: language), .warning)
            }
            return (ui("Not Granted", language: language), .neutral)
        }
    }
}
