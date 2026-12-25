import SwiftUI

/// Lightweight tactile press wrapper for custom chrome buttons, tiles, and popover rows.
public struct StudioTactileButtonStyle: ButtonStyle {
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    public let pressScale: CGFloat

    public init(pressScale: CGFloat = 0.97) {
        self.pressScale = pressScale
    }

    public func makeBody(configuration: Configuration) -> some View {
        let shouldScale = isEnabled
            && configuration.isPressed
            && MotionTokens.allowsSpatialMotion(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)

        configuration.label
            .scaleEffect(shouldScale ? pressScale : 1.0)
            .opacity(isEnabled && configuration.isPressed ? 0.94 : 1.0)
            .animation(
                MotionTokens.pressAnimation(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
    }
}

/// Primary solid Optical Cobalt action button with smooth hover, specular rim, and tactile press.
public struct StudioPrimaryButtonStyle: ButtonStyle {
    public let compact: Bool

    public init(compact: Bool = false) {
        self.compact = compact
    }

    public func makeBody(configuration: Configuration) -> some View {
        StudioPrimaryButtonBody(configuration: configuration, compact: compact)
    }
}

private struct StudioPrimaryButtonBody: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let configuration: ButtonStyle.Configuration
    let compact: Bool
    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let radius: CGFloat = compact ? StudioRadius.chip + 1 : StudioRadius.control
        let fill: Color = {
            if !isEnabled { return palette.accentFill.color.opacity(0.42) }
            if configuration.isPressed { return palette.accentFillPressed.color }
            if hovered { return palette.accentFill.color.opacity(0.92) }
            return palette.accentFill.color
        }()

        configuration.label
            .font(compact ? StudioTypography.caption : StudioTypography.bodySemibold)
            .foregroundStyle(palette.inkOnAccent.color.opacity(isEnabled ? 1.0 : 0.78))
            .padding(.horizontal, compact ? 10 : 14)
            .padding(.vertical, compact ? 5.5 : 8)
            .background(
                RoundedRectangle(cornerRadius: radius, style: .continuous)
                    .fill(fill)
            )
            .overlay(
                RoundedRectangle(cornerRadius: radius, style: .continuous)
                    .strokeBorder(
                        LinearGradient(
                            colors: [
                                Color.white.opacity(isEnabled ? (palette.isDark ? 0.22 : 0.28) : 0),
                                Color.clear,
                            ],
                            startPoint: .top,
                            endPoint: .bottom
                        ),
                        lineWidth: 1
                    )
                    .allowsHitTesting(false)
            )
            .contentShape(RoundedRectangle(cornerRadius: radius, style: .continuous))
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
            .animation(
                MotionTokens.pressAnimation(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
            .onHover { hovered = $0 }
    }
}

/// Secondary subtle-bordered button for actions & dialog cancels with smooth hover and tactile press.
public struct StudioSecondaryButtonStyle: ButtonStyle {
    public let compact: Bool

    public init(compact: Bool = false) {
        self.compact = compact
    }

    public func makeBody(configuration: Configuration) -> some View {
        StudioSecondaryButtonBody(configuration: configuration, compact: compact)
    }
}

private struct StudioSecondaryButtonBody: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let configuration: ButtonStyle.Configuration
    let compact: Bool
    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let radius: CGFloat = compact ? StudioRadius.chip + 1 : StudioRadius.control
        let fill: Color = {
            if !isEnabled { return palette.surfaceElevated.color.opacity(0.65) }
            if configuration.isPressed || hovered { return palette.surfaceSubtle.color }
            return palette.surfaceElevated.color
        }()

        configuration.label
            .font(compact ? StudioTypography.caption : StudioTypography.bodyMedium)
            .foregroundStyle(isEnabled ? palette.inkPrimary.color : palette.inkTertiary.color)
            .padding(.horizontal, compact ? 10 : 12)
            .padding(.vertical, compact ? 5.5 : 7.5)
            .background(
                RoundedRectangle(cornerRadius: radius, style: .continuous)
                    .fill(fill)
            )
            .overlay(
                RoundedRectangle(cornerRadius: radius, style: .continuous)
                    .strokeBorder(
                        palette.borderStrong.color.opacity(isEnabled ? (hovered ? 1.0 : 0.85) : 0.5),
                        lineWidth: 1
                    )
                    .allowsHitTesting(false)
            )
            .contentShape(RoundedRectangle(cornerRadius: radius, style: .continuous))
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
            .animation(
                MotionTokens.pressAnimation(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
            .onHover { hovered = $0 }
    }
}

/// Soft Cobalt-tinted button for high-frequency secondary actions.
public struct StudioTintedButtonStyle: ButtonStyle {
    public init() {}

    public func makeBody(configuration: Configuration) -> some View {
        StudioTintedButtonBody(configuration: configuration)
    }
}

private struct StudioTintedButtonBody: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let configuration: ButtonStyle.Configuration
    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let fill: Color = {
            if !isEnabled { return palette.surfaceSubtle.color.opacity(0.6) }
            if configuration.isPressed { return palette.accentSoft.color.opacity(1.5) }
            if hovered { return palette.accentSoft.color.opacity(1.25) }
            return palette.accentSoft.color
        }()

        configuration.label
            .font(StudioTypography.bodyMedium)
            .foregroundStyle(isEnabled ? palette.accentInk.color : palette.inkTertiary.color)
            .padding(.horizontal, 12)
            .padding(.vertical, 6.5)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(fill)
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(
                        isEnabled
                            ? palette.accentBorder.color.opacity(hovered ? 1.0 : 0.85)
                            : palette.borderHairline.color,
                        lineWidth: 1
                    )
                    .allowsHitTesting(false)
            )
            .contentShape(RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous))
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
            .animation(
                MotionTokens.pressAnimation(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
            .onHover { hovered = $0 }
    }
}

/// Quiet icon/ghost button for toolbars and quick actions.
public struct StudioIconButtonStyle: ButtonStyle {
    public let onDarkHUD: Bool

    public init(onDarkHUD: Bool = false) {
        self.onDarkHUD = onDarkHUD
    }

    public func makeBody(configuration: Configuration) -> some View {
        StudioIconButtonBody(configuration: configuration, onDarkHUD: onDarkHUD)
    }
}

private struct StudioIconButtonBody: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let configuration: ButtonStyle.Configuration
    let onDarkHUD: Bool
    @State private var hovered = false

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let fg: Color = onDarkHUD
            ? palette.hudInkPrimary.color.opacity(isEnabled ? 1 : 0.4)
            : (isEnabled ? (hovered ? palette.inkPrimary.color : palette.inkSecondary.color) : palette.inkTertiary.color.opacity(0.5))
        let bg: Color = onDarkHUD
            ? Color.white.opacity(configuration.isPressed ? 0.22 : (hovered ? 0.16 : 0.10))
            : (configuration.isPressed ? palette.surfaceSubtle.color : (hovered ? palette.surfaceSubtle.color.opacity(0.85) : Color.clear))
        let border: Color = onDarkHUD
            ? palette.hudBorder.color
            : ((hovered || configuration.isPressed) ? palette.borderHairline.color : Color.clear)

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
                    .strokeBorder(border, lineWidth: 1)
                    .allowsHitTesting(false)
            )
            .contentShape(RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous))
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
            .animation(
                MotionTokens.pressAnimation(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
            .onHover { hovered = $0 }
    }
}

/// Destructive button style for removing offline sessions or danger actions.
public struct StudioDangerButtonStyle: ButtonStyle {
    public init() {}

    public func makeBody(configuration: Configuration) -> some View {
        StudioDangerButtonBody(configuration: configuration)
    }
}

private struct StudioDangerButtonBody: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    let configuration: ButtonStyle.Configuration
    @State private var hovered = false

    var body: some View {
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
                            .opacity(configuration.isPressed ? 1.5 : (hovered ? 1.25 : 1.0))
                    )
            )
            .overlay(
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(
                        palette.statusDanger.color.opacity(hovered ? 0.42 : 0.28),
                        lineWidth: 1
                    )
                    .allowsHitTesting(false)
            )
            .contentShape(RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous))
            .scaleEffect(
                MotionTokens.pressScale(
                    isPressed: configuration.isPressed && isEnabled,
                    reduceMotion: reduceMotion,
                    animationsEnabled: animationsEnabled
                )
            )
            .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
            .animation(
                MotionTokens.pressAnimation(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
                value: configuration.isPressed
            )
            .onHover { hovered = $0 }
    }
}

/// Pure SwiftUI bordered input field rendering identically in live macOS windows
/// and offscreen `ImageRenderer` snapshots without AppKit placeholder or overlay click glitches.
public struct StudioTextField: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    public let placeholder: String
    @Binding public var text: String
    public let monospaced: Bool
    @FocusState private var isFocused: Bool
    @State private var hovered = false

    public init(placeholder: String, text: Binding<String>, monospaced: Bool = false) {
        self.placeholder = placeholder
        self._text = text
        self.monospaced = monospaced
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let borderColor: Color = isFocused
            ? palette.accentFill.color
            : (hovered ? palette.borderStrong.color : palette.borderStrong.color.opacity(0.82))

        Group {
            if !animationsEnabled {
                Text(verbatim: text.isEmpty ? placeholder : text)
                    .font(monospaced ? StudioTypography.monoBody : StudioTypography.body)
                    .foregroundStyle(text.isEmpty ? palette.inkTertiary.color : palette.inkPrimary.color)
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                TextField(placeholder, text: $text)
                    .textFieldStyle(.plain)
                    .focusEffectDisabled()
                    .focused($isFocused)
                    .font(monospaced ? StudioTypography.monoBody : StudioTypography.body)
                    .foregroundStyle(palette.inkPrimary.color)
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 7)
        .background {
            // Keep fill and border in `.background` (never `.overlay`) to avoid macOS 14
            // FB12873287 click-deadzones on empty `.plain` TextFields.
            ZStack {
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .fill(palette.surfaceCanvas.color)
                RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous)
                    .strokeBorder(borderColor, lineWidth: isFocused ? 1.25 : 1)
            }
        }
        .contentShape(RoundedRectangle(cornerRadius: StudioRadius.control, style: .continuous))
        .onTapGesture {
            guard isEnabled, animationsEnabled else { return }
            isFocused = true
        }
        .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
        .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: isFocused)
        .onHover { hovered = $0 }
    }
}

/// Pure SwiftUI compact toggle switch rendering cleanly in live windows & offscreen snapshots
/// while exposing authentic native toggle semantics to macOS VoiceOver.
public struct StudioSwitch: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    @Binding public var isOn: Bool
    @State private var hovered = false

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
                            .strokeBorder(
                                isOn
                                    ? palette.accentFill.color
                                    : (hovered ? palette.borderStrong.color : palette.borderHairline.color),
                                lineWidth: 1
                            )
                            .allowsHitTesting(false)
                    )
                    .frame(width: 34, height: 19)

                Circle()
                    .fill(Color.white)
                    .shadow(color: Color.black.opacity(0.22), radius: 1.5, x: 0, y: 1)
                    .frame(width: 15, height: 15)
                    .padding(2)
            }
            .contentShape(Capsule(style: .continuous))
        }
        .buttonStyle(StudioTactileButtonStyle(pressScale: 0.96))
        .animation(MotionTokens.hoverAnimation(animationsEnabled: animationsEnabled), value: hovered)
        .onHover { hovered = $0 }
        .accessibilityRepresentation {
            Toggle(isOn: $isOn) {
                EmptyView()
            }
            .toggleStyle(.switch)
        }
    }
}
