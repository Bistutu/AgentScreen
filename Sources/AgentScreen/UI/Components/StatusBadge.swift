import SwiftUI

/// Semantic visual tones shared by badges, dots, and toasts.
public enum StudioStatusTone: Equatable, Sendable {
    case live
    case accent
    case warning
    case danger
    case neutral

    public func foreground(in palette: StudioPalette) -> Color {
        switch self {
        case .live: return palette.statusLive.color
        case .accent: return palette.accentInk.color
        case .warning: return palette.statusWarning.color
        case .danger: return palette.statusDanger.color
        case .neutral: return palette.inkSecondary.color
        }
    }

    public func softBackground(in palette: StudioPalette) -> Color {
        switch self {
        case .live: return palette.statusLiveSoft.color
        case .accent: return palette.accentSoft.color
        case .warning: return palette.statusWarningSoft.color
        case .danger: return palette.statusDangerSoft.color
        case .neutral: return palette.surfaceSubtle.color
        }
    }
}

/// Restrained 6pt signal indicator with optional breathing glow (honors reduced motion).
public struct LiveSignalDot: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    public let tone: StudioStatusTone
    public let pulsing: Bool
    public let size: CGFloat

    @State private var pulseActive = false

    public init(tone: StudioStatusTone, pulsing: Bool = false, size: CGFloat = 6) {
        self.tone = tone
        self.pulsing = pulsing
        self.size = size
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let color = tone.foreground(in: palette)
        let allowPulse = pulsing && MotionTokens.allowsPulse(
            reduceMotion: reduceMotion,
            animationsEnabled: animationsEnabled
        )

        ZStack {
            if allowPulse {
                Circle()
                    .fill(color.opacity(pulseActive ? 0.14 : 0.34))
                    .frame(width: size * 2.1, height: size * 2.1)
                    .scaleEffect(pulseActive ? 1.15 : 0.85)
            }
            Circle()
                .fill(color)
                .frame(width: size, height: size)
                .opacity(allowPulse && pulseActive ? 0.72 : 1.0)
        }
        .frame(width: size * 2.1, height: size * 2.1)
        .onAppear {
            guard allowPulse else { return }
            withAnimation(MotionTokens.livePulse) {
                pulseActive = true
            }
        }
        .onChange(of: allowPulse) { _, shouldPulse in
            if shouldPulse {
                withAnimation(MotionTokens.livePulse) { pulseActive = true }
            } else {
                pulseActive = false
            }
        }
        .accessibilityHidden(true)
    }
}

/// Compact pill status indicator for studio headers, cards, and permission rows.
public struct StudioStatusBadge: View {
    @Environment(\.colorScheme) private var colorScheme

    public let label: String
    public let tone: StudioStatusTone
    public let pulsing: Bool
    public let iconName: String?

    public init(
        label: String,
        tone: StudioStatusTone,
        pulsing: Bool = false,
        iconName: String? = nil
    ) {
        self.label = label
        self.tone = tone
        self.pulsing = pulsing
        self.iconName = iconName
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let fg = tone.foreground(in: palette)

        HStack(spacing: 4) {
            if let iconName {
                Image(systemName: iconName)
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(fg)
            } else {
                LiveSignalDot(tone: tone, pulsing: pulsing, size: 5.5)
            }
            Text(verbatim: label)
                .font(StudioTypography.caption)
                .foregroundStyle(fg)
                .lineLimit(1)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 3.5)
        .background(
            Capsule(style: .continuous)
                .fill(tone.softBackground(in: palette))
        )
    }
}

/// Crisp monospaced chip for aspect ratios (`16:9`), capacity (`2 / 6`), or `HiDPI`.
public struct StudioMonoChip: View {
    @Environment(\.colorScheme) private var colorScheme

    public let text: String
    public let tone: StudioStatusTone

    public init(_ text: String, tone: StudioStatusTone = .neutral) {
        self.text = text
        self.tone = tone
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        Text(verbatim: text)
            .studioMicroMetricStyle()
            .foregroundStyle(tone.foreground(in: palette))
            .padding(.horizontal, 7)
            .padding(.vertical, 3)
            .background(
                RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                    .fill(tone.softBackground(in: palette))
            )
            .lineLimit(1)
    }
}
