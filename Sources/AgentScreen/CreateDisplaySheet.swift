import DisplayCore
import SwiftUI

/// Harmonized Create Virtual Display sheet with a live morphing aspect-ratio stage,
/// 3×2 preset tiles (incl. 4K), expandable custom W×H drawer, Duration picker, and HiDPI toggle.
public struct CreateDisplaySheet: View {
    public enum SelectionMode: Equatable, Sendable {
        case preset(DisplayPreset)
        case custom
    }

    public enum LeaseOption: String, CaseIterable, Identifiable, Sendable {
        case none
        case minutes30
        case hour1
        case hours4

        public var id: String { rawValue }

        public var seconds: Int? {
            switch self {
            case .none: return nil
            case .minutes30: return 1800
            case .hour1: return 3600
            case .hours4: return 14400
            }
        }

        public var labelKey: String {
            switch self {
            case .none: return "No limit"
            case .minutes30: return "30m"
            case .hour1: return "1h"
            case .hours4: return "4h"
            }
        }
    }

    @ObservedObject public var model: Dashboard
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    public let onDismiss: (() -> Void)?

    @State private var name: String
    @State private var choice: SelectionMode
    @State private var customWidth: String
    @State private var customHeight: String
    @State private var lease: LeaseOption
    @State private var hiDPI: Bool
    @State private var failure: String?

    @Namespace private var leaseNamespace

    public init(
        model: Dashboard,
        initialMode: SelectionMode = .preset(.fhd1080),
        initialName: String = "",
        initialCustomWidth: String = "2560",
        initialCustomHeight: String = "1080",
        initialLease: LeaseOption = .none,
        initialHiDPI: Bool = false,
        onDismiss: (() -> Void)? = nil
    ) {
        self.model = model
        self.onDismiss = onDismiss
        _name = State(initialValue: initialName)
        _choice = State(initialValue: initialMode)
        _customWidth = State(initialValue: initialCustomWidth)
        _customHeight = State(initialValue: initialCustomHeight)
        _lease = State(initialValue: initialLease)
        _hiDPI = State(initialValue: initialHiDPI)
    }

    private var parsedCustomSize: PixelSize? {
        guard let w = Int(customWidth.trimmingCharacters(in: .whitespacesAndNewlines)),
              let h = Int(customHeight.trimmingCharacters(in: .whitespacesAndNewlines)),
              w > 0, h > 0 else {
            return nil
        }
        return PixelSize(width: w, height: h)
    }

    private var resolvedPreviewSize: PixelSize {
        switch choice {
        case .preset(let preset):
            return preset.size
        case .custom:
            return parsedCustomSize ?? PixelSize(width: 1920, height: 1080)
        }
    }

    private var validationErrorKey: String? {
        guard choice == .custom else { return nil }
        guard let size = parsedCustomSize else {
            return "Enter numeric width and height values."
        }
        let sideRange = PixelSize.minimumDimension...PixelSize.maximumDimension
        guard sideRange.contains(size.width), sideRange.contains(size.height) else {
            return "Each side must be between 640 and 3840 pixels."
        }
        guard size.width * size.height <= PixelSize.maximumPixels else {
            return "Total area cannot exceed 8.3 million pixels (3840 × 2160)."
        }
        return nil
    }

    private var canSubmit: Bool {
        validationErrorKey == nil && model.canCreateDisplay
    }

    private var megapixels: Double {
        Double(resolvedPreviewSize.width * resolvedPreviewSize.height) / 1_000_000.0
    }

    private var namePlaceholder: String {
        let taken = Set((model.sessions ?? []).map { $0.name.lowercased() })
        if let suggested = (1...DisplayRegistry.maximumDisplays)
            .map({ "AgentScreen \($0)" })
            .first(where: { !taken.contains($0.lowercased()) }) {
            return uiFormat("Optional (e.g. %@)", language: language, suggested)
        }
        return ui("Optional", language: language)
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let isValid = validationErrorKey == nil

        VStack(alignment: .leading, spacing: StudioSpacing.sm) {
            // Header
            HStack(alignment: .firstTextBaseline) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(ui("New display", language: language))
                        .font(StudioTypography.windowTitle)
                        .tracking(-0.2)
                        .foregroundStyle(palette.inkPrimary.color)
                    Text(ui("Opens live in AgentScreen immediately after creation.", language: language))
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(palette.inkSecondary.color)
                }
                Spacer()
                Text(verbatim: "\(model.sessions?.count ?? 0) / \(DisplayRegistry.maximumDisplays)")
                    .studioMicroMetricStyle()
                    .foregroundStyle(palette.inkSecondary.color)
            }

            // Live Morphing Aspect-Ratio Stage Visualizer
            ZStack {
                RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous)
                    .fill(palette.surfaceStage.color)

                DisplayStageGlyph(
                    size: resolvedPreviewSize,
                    maxWidth: 184,
                    maxHeight: 80,
                    isHovered: true,
                    isActive: false,
                    isOffline: !isValid,
                    showCenterTelemetry: true
                )

                VStack {
                    HStack {
                        StudioMonoChip(
                            uiFormat("%.1f MP", language: language, megapixels),
                            tone: isValid ? .neutral : .danger
                        )
                        Spacer()
                        Button(action: swapOrientation) {
                            Image(systemName: "rectangle.portrait.rotate")
                                .font(.system(size: 11.5, weight: .medium))
                        }
                        .buttonStyle(StudioIconButtonStyle())
                        .help(ui("Swap width and height", language: language))
                        .accessibilityLabel(ui("Swap width and height", language: language))
                    }
                    Spacer()
                }
                .padding(10)
            }
            .frame(height: 112)
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous)
                    .strokeBorder(
                        isValid ? palette.borderHairline.color : palette.statusDanger.color.opacity(0.45),
                        lineWidth: 1
                    )
            )

            // 3 × 2 Eager Preset Grid (zero lazy-layout deferral in offscreen snapshots)
            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Resolution", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkSecondary.color)

                VStack(spacing: 8) {
                    HStack(spacing: 8) {
                        presetTile(palette: palette, preset: .fhd1080, title: "1080p")
                        presetTile(palette: palette, preset: .qhd1440, title: "1440p")
                        presetTile(palette: palette, preset: .uhd4k, title: "4K")
                    }
                    HStack(spacing: 8) {
                        presetTile(palette: palette, preset: .hd720, title: "720p")
                        presetTile(palette: palette, preset: .portrait, title: ui("Portrait", language: language))
                        customTile(palette: palette)
                    }
                }
            }

            // Expandable Custom Dimension Drawer
            if choice == .custom {
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: StudioSpacing.xs) {
                        dimensionInput(
                            palette: palette,
                            label: ui("Width", language: language),
                            text: $customWidth
                        )

                        Text(verbatim: "×")
                            .font(StudioTypography.monoBody)
                            .foregroundStyle(palette.inkTertiary.color)
                            .padding(.top, 14)

                        dimensionInput(
                            palette: palette,
                            label: ui("Height", language: language),
                            text: $customHeight
                        )
                    }

                    Text(ui(validationErrorKey ?? "640–3840 px per side, up to 8.3M pixels", language: language))
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(isValid ? palette.inkSecondary.color : palette.statusDanger.color)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(StudioSpacing.sm)
                .background(
                    RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous)
                        .fill(palette.surfaceCanvas.color)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: StudioRadius.stage, style: .continuous)
                        .strokeBorder(
                            isValid ? palette.borderHairline.color : palette.statusDanger.color.opacity(0.45),
                            lineWidth: 1
                        )
                )
                .transition(MotionTokens.floatingTransition(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled))
            }

            // Display Name
            VStack(alignment: .leading, spacing: 5) {
                Text(ui("Name", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkSecondary.color)

                StudioTextField(placeholder: namePlaceholder, text: $name)
            }

            // Duration Segmented Selector
            VStack(alignment: .leading, spacing: 5) {
                Text(ui("Duration", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkSecondary.color)

                HStack(spacing: 3) {
                    ForEach(LeaseOption.allCases) { option in
                        let selected = lease == option
                        Button {
                            withAnimation(
                                MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)
                            ) {
                                lease = option
                            }
                        } label: {
                            Text(ui(option.labelKey, language: language))
                                .font(StudioTypography.caption)
                                .foregroundStyle(selected ? palette.inkPrimary.color : palette.inkSecondary.color)
                                .frame(maxWidth: .infinity)
                                .padding(.vertical, 6)
                                .background {
                                    if selected {
                                        RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                                            .fill(palette.surfaceElevated.color)
                                            .overlay(
                                                RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                                                    .strokeBorder(palette.borderHairline.color, lineWidth: 0.75)
                                            )
                                            .shadow(color: palette.shadowColor.color.opacity(0.10), radius: 3, x: 0, y: 1)
                                            .matchedGeometryEffect(id: "lease-thumb", in: leaseNamespace)
                                    }
                                }
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(3)
                .background(
                    RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                        .fill(palette.surfaceSubtle.color)
                )
            }

            // HiDPI Retina Scaling Row
            HStack {
                Text(ui("HiDPI Retina scaling (2×)", language: language))
                    .font(StudioTypography.caption)
                    .foregroundStyle(palette.inkSecondary.color)
                Spacer()
                StudioSwitch(isOn: $hiDPI)
                    .accessibilityLabel(ui("HiDPI Retina scaling (2×)", language: language))
            }

            if let failure {
                HStack(spacing: StudioSpacing.xs) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(palette.statusDanger.color)
                    Text(failure)
                        .font(StudioTypography.captionRegular)
                        .foregroundStyle(palette.statusDanger.color)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(
                    RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                        .fill(palette.statusDangerSoft.color)
                )
            }

            // Footer Actions
            HStack(spacing: StudioSpacing.xs) {
                Spacer()
                if model.creating {
                    ProgressView().controlSize(.small)
                }
                Button(ui("Cancel", language: language), role: .cancel) {
                    closeSheet()
                }
                .buttonStyle(StudioSecondaryButtonStyle())
                .keyboardShortcut(.cancelAction)

                Button(ui("Create", language: language)) {
                    submit()
                }
                .buttonStyle(StudioPrimaryButtonStyle())
                .disabled(!canSubmit)
                .keyboardShortcut(.defaultAction)
            }
            .padding(.top, 2)
        }
        .padding(18)
        .frame(width: StudioWindowSize.createSheetWidth)
        .background(palette.surfaceElevated.color)
        .disabled(model.creating)
        .interactiveDismissDisabled(model.creating)
        .studioAnimation(.smooth, value: choice)
    }

    private func presetTile(palette: StudioPalette, preset: DisplayPreset, title: String) -> some View {
        let selected = choice == .preset(preset)
        return Button {
            withAnimation(
                MotionTokens.resolve(.smooth, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)
            ) {
                choice = .preset(preset)
                failure = nil
            }
        } label: {
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: title)
                    .font(StudioTypography.bodySemibold)
                    .foregroundStyle(selected ? palette.accentInk.color : palette.inkPrimary.color)
                    .lineLimit(1)
                Text(verbatim: preset.size.label)
                    .studioMicroMetricStyle()
                    .foregroundStyle(selected ? palette.accentInk.color.opacity(0.85) : palette.inkSecondary.color)
                    .lineLimit(1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(selected ? palette.accentSoft.color : palette.surfaceCanvas.color)
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(
                        selected ? palette.accentBorder.color : palette.borderHairline.color,
                        lineWidth: selected ? 1.25 : 1
                    )
            )
        }
        .buttonStyle(.plain)
    }

    private func customTile(palette: StudioPalette) -> some View {
        let selected = choice == .custom
        return Button {
            withAnimation(
                MotionTokens.resolve(.smooth, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)
            ) {
                if choice != .custom {
                    let current = resolvedPreviewSize
                    customWidth = String(current.width)
                    customHeight = String(current.height)
                    choice = .custom
                }
                failure = nil
            }
        } label: {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 4) {
                    Image(systemName: "slider.horizontal.3")
                        .font(.system(size: 10.5, weight: .semibold))
                    Text(ui("Custom…", language: language))
                        .font(StudioTypography.bodySemibold)
                        .lineLimit(1)
                }
                .foregroundStyle(selected ? palette.accentInk.color : palette.inkPrimary.color)

                Text(verbatim: "640–3840")
                    .studioMicroMetricStyle()
                    .foregroundStyle(selected ? palette.accentInk.color.opacity(0.85) : palette.inkTertiary.color)
                    .lineLimit(1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(selected ? palette.accentSoft.color : palette.surfaceCanvas.color)
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(
                        selected ? palette.accentBorder.color : palette.borderHairline.color,
                        lineWidth: selected ? 1.25 : 1
                    )
            )
        }
        .buttonStyle(.plain)
    }

    private func dimensionInput(palette: StudioPalette, label: String, text: Binding<String>) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(verbatim: label)
                .font(StudioTypography.microLabel)
                .foregroundStyle(palette.inkSecondary.color)
            StudioTextField(placeholder: "1920", text: text, monospaced: true)
        }
        .frame(maxWidth: .infinity)
    }

    private func swapOrientation() {
        let swapped = resolvedPreviewSize.swapped
        withAnimation(MotionTokens.resolve(.smooth, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
            if let preset = swapped.preset {
                choice = .preset(preset)
            } else {
                customWidth = String(swapped.width)
                customHeight = String(swapped.height)
                choice = .custom
            }
            failure = nil
        }
    }

    private func submit() {
        failure = nil
        let target = resolvedPreviewSize
        Task { @MainActor in
            do {
                try target.validate()
                _ = try await model.create(
                    name: name,
                    size: target,
                    ttl: lease.seconds,
                    hiDPI: hiDPI
                )
                closeSheet()
            } catch {
                failure = error.localizedDescription
            }
        }
    }

    private func closeSheet() {
        if let onDismiss {
            onDismiss()
        } else {
            dismiss()
        }
    }
}
