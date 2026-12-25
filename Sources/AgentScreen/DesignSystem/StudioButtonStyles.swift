import SwiftUI

/// Primary solid Optical Cobalt action button.
public struct StudioPrimaryButtonStyle: ButtonStyle {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    public let compact: Bool

    public init(compact: Bool = false) {
        self.compact = compact
    }

    public func makeBody(configuration: Configuration) -> some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let fill = configuration.isPressed ? palette.accentFillPressed.color : palette.accentFill.color

        configuration.label
            .font(compact ? StudioTypography.caption : StudioTypography.bodySemibold)
            .foregroundStyle(palette.inkOnAccent.color)
            .padding(.horizontal, compact ? 10 : 14)
            .padding(.vertical, compact ? 5.5 : 8)
            .background(
                RoundedRectangle(cornerRadius: compact ? StudioRadius.chip + 1 : StudioRadius.control, style: .continuous)
                    .fill(fill.opacity(isEnabled ? 1.0 : 0.42))
            )
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(
                MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
    }
}

/// Secondary subtle-bordered button for actions & dialog cancels.
public struct StudioSecondaryButtonStyle: ButtonStyle {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    public let compact: Bool

    public init(compact: Bool = false) {
        self.compact = compact
    }

    public func makeBody(configuration: Configuration) -> some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        configuration.label
            .font(compact ? StudioTypography.caption : StudioTypography.bodyMedium)
            .foregroundStyle(isEnabled ? palette.inkPrimary.color : palette.inkTertiary.color)
            .padding(.horizontal, compact ? 10 : 12)
            .padding(.vertical, compact ? 5.5 : 7.5)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(configuration.isPressed ? palette.surfaceSubtle.color : palette.surfaceElevated.color)
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(palette.borderStrong.color.opacity(isEnabled ? 1 : 0.5), lineWidth: 1)
            )
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(
                MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
    }
}

/// Soft Cobalt-tinted button for high-frequency secondary actions.
public struct StudioTintedButtonStyle: ButtonStyle {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    public init() {}

    public func makeBody(configuration: Configuration) -> some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        configuration.label
            .font(StudioTypography.bodyMedium)
            .foregroundStyle(isEnabled ? palette.accentInk.color : palette.inkTertiary.color)
            .padding(.horizontal, 12)
            .padding(.vertical, 6.5)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(
                        isEnabled
                            ? palette.accentSoft.color.opacity(configuration.isPressed ? 1.5 : 1.0)
                            : palette.surfaceSubtle.color.opacity(0.6)
                    )
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(isEnabled ? palette.accentBorder.color : palette.borderHairline.color, lineWidth: 1)
            )
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(
                MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
    }
}

/// Quiet icon/ghost button for toolbars and quick actions.
public struct StudioIconButtonStyle: ButtonStyle {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    public let onDarkHUD: Bool

    public init(onDarkHUD: Bool = false) {
        self.onDarkHUD = onDarkHUD
    }

    public func makeBody(configuration: Configuration) -> some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let fg: Color = onDarkHUD
            ? palette.hudInkPrimary.color.opacity(isEnabled ? 1 : 0.4)
            : (isEnabled ? palette.inkSecondary.color : palette.inkTertiary.color.opacity(0.5))
        let bg: Color = onDarkHUD
            ? Color.white.opacity(configuration.isPressed ? 0.22 : 0.10)
            : (configuration.isPressed ? palette.surfaceSubtle.color : palette.surfaceElevated.color.opacity(0.88))

        configuration.label
            .font(.system(size: 12, weight: .medium))
            .foregroundStyle(fg)
            .frame(width: 28, height: 28)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                    .fill(bg)
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                    .strokeBorder(
                        onDarkHUD ? palette.hudBorder.color : palette.borderHairline.color,
                        lineWidth: 1
                    )
            )
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(
                MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
    }
}

/// Destructive button style for removing offline sessions or danger actions.
public struct StudioDangerButtonStyle: ButtonStyle {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    public init() {}

    public func makeBody(configuration: Configuration) -> some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        configuration.label
            .font(StudioTypography.bodyMedium)
            .foregroundStyle(isEnabled ? palette.statusDanger.color : palette.inkTertiary.color)
            .padding(.horizontal, 11)
            .padding(.vertical, 6.5)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(
                        palette.statusDangerSoft.color
                            .opacity(configuration.isPressed ? 1.5 : 1.0)
                    )
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(palette.statusDanger.color.opacity(0.28), lineWidth: 1)
            )
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(
                MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
    }
}

/// Pure SwiftUI bordered input field rendering identically in live macOS windows
/// and offscreen `ImageRenderer` snapshots without AppKit placeholder glitches.
public struct StudioTextField: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    public let placeholder: String
    @Binding public var text: String
    public let monospaced: Bool

    public init(placeholder: String, text: Binding<String>, monospaced: Bool = false) {
        self.placeholder = placeholder
        self._text = text
        self.monospaced = monospaced
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Group {
            if !animationsEnabled {
                Text(verbatim: text.isEmpty ? placeholder : text)
                    .font(monospaced ? StudioTypography.monoBody : StudioTypography.body)
                    .foregroundStyle(text.isEmpty ? palette.inkTertiary.color : palette.inkPrimary.color)
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                TextField(placeholder, text: $text)
                    .textFieldStyle(.plain)
                    .font(monospaced ? StudioTypography.monoBody : StudioTypography.body)
                    .foregroundStyle(palette.inkPrimary.color)
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 7)
        .background(
            RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                .fill(palette.surfaceCanvas.color)
        )
        .overlay(
            RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                .strokeBorder(palette.borderStrong.color, lineWidth: 1)
        )
    }
}

/// Pure SwiftUI compact toggle switch rendering cleanly in live windows & offscreen snapshots.
public struct StudioSwitch: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    @Binding public var isOn: Bool

    public init(isOn: Binding<Bool>) {
        self._isOn = isOn
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Button {
            withAnimation(MotionTokens.resolve(.snappy, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)) {
                isOn.toggle()
            }
        } label: {
            ZStack(alignment: isOn ? .trailing : .leading) {
                Capsule(style: .continuous)
                    .fill(isOn ? palette.accentFill.color : palette.surfaceSubtle.color)
                    .overlay(
                        Capsule(style: .continuous)
                            .strokeBorder(isOn ? palette.accentFill.color : palette.borderStrong.color, lineWidth: 1)
                    )
                    .frame(width: 34, height: 19)

                Circle()
                    .fill(Color.white)
                    .shadow(color: Color.black.opacity(0.22), radius: 1.5, x: 0, y: 1)
                    .frame(width: 15, height: 15)
                    .padding(2)
            }
        }
        .buttonStyle(.plain)
        .accessibilityValue(isOn ? "On" : "Off")
    }
}
