import DisplayCore
import SwiftUI

/// Proportional architectural monitor wireframe that smoothly morphs its geometry
/// as display resolution or orientation changes.
public struct DisplayStageGlyph: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    public let size: PixelSize
    public let maxWidth: CGFloat
    public let maxHeight: CGFloat
    public let isHovered: Bool
    public let isActive: Bool
    public let isOffline: Bool
    public let showCenterTelemetry: Bool

    public init(
        size: PixelSize,
        maxWidth: CGFloat = 136,
        maxHeight: CGFloat = 76,
        isHovered: Bool = false,
        isActive: Bool = false,
        isOffline: Bool = false,
        showCenterTelemetry: Bool = false
    ) {
        self.size = size
        self.maxWidth = maxWidth
        self.maxHeight = maxHeight
        self.isHovered = isHovered
        self.isActive = isActive
        self.isOffline = isOffline
        self.showCenterTelemetry = showCenterTelemetry
    }

    public static func aspectRatioLabel(for size: PixelSize) -> String {
        guard size.width > 0, size.height > 0 else { return "—" }
        let ratio = Double(size.width) / Double(size.height)
        let known: [(Double, String)] = [
            (16.0 / 9.0, "16:9"),
            (9.0 / 16.0, "9:16"),
            (16.0 / 10.0, "16:10"),
            (10.0 / 16.0, "10:16"),
            (21.0 / 9.0, "21:9"),
            (32.0 / 9.0, "32:9"),
            (4.0 / 3.0, "4:3"),
            (3.0 / 4.0, "3:4"),
            (3.0 / 2.0, "3:2"),
            (2.0 / 3.0, "2:3"),
            (1.0, "1:1"),
        ]
        for (target, label) in known where abs(ratio - target) < 0.025 {
            return label
        }
        let divisor = gcd(size.width, size.height)
        let w = size.width / divisor
        let h = size.height / divisor
        if w <= 32 && h <= 32 {
            return "\(w):\(h)"
        }
        return String(format: "%.2f:1", ratio)
    }

    private static func gcd(_ a: Int, _ b: Int) -> Int {
        var x = abs(a)
        var y = abs(b)
        while y != 0 {
            let r = x % y
            x = y
            y = r
        }
        return max(1, x)
    }

    private var fittedFrame: CGSize {
        let w = max(Double(size.width), 1)
        let h = max(Double(size.height), 1)
        let ratio = w / h
        let minW: CGFloat = showCenterTelemetry ? 64 : 18
        let minH: CGFloat = showCenterTelemetry ? 40 : 20
        let widthByHeight = maxHeight * ratio
        if widthByHeight <= maxWidth {
            return CGSize(width: max(minW, widthByHeight), height: max(minH, maxHeight))
        } else {
            return CGSize(width: max(minW, maxWidth), height: max(minH, maxWidth / ratio))
        }
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let frame = fittedFrame
        let screenCorner: CGFloat = 8
        let highlighted = isActive || isHovered

        VStack(spacing: 5) {
            ZStack {
                RoundedRectangle(cornerRadius: screenCorner, style: .continuous)
                    .fill(
                        LinearGradient(
                            colors: isActive
                                ? [
                                    palette.accentFill.color.opacity(palette.isDark ? 0.28 : 0.16),
                                    palette.accentFill.color.opacity(palette.isDark ? 0.12 : 0.06),
                                ]
                                : [
                                    palette.stageScreenTop.color,
                                    palette.stageScreenBottom.color,
                                ],
                            startPoint: .topLeading,
                            endPoint: .bottomTrailing
                        )
                    )

                if !isOffline {
                    RoundedRectangle(cornerRadius: screenCorner - 1.5, style: .continuous)
                        .fill(
                            LinearGradient(
                                colors: [
                                    Color.white.opacity(palette.isDark ? (highlighted ? 0.09 : 0.04) : (highlighted ? 0.70 : 0.45)),
                                    .clear,
                                ],
                                startPoint: .topLeading,
                                endPoint: .center
                            )
                        )
                        .padding(1.5)
                }

                if showCenterTelemetry {
                    VStack(spacing: 2) {
                        Text(verbatim: size.label)
                            .font(.system(size: frame.width < 92 ? 10 : 12, weight: .semibold, design: .monospaced))
                            .monospacedDigit()
                            .foregroundStyle(palette.inkPrimary.color)
                            .contentTransition(
                                MotionTokens.allowsSpatialMotion(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled)
                                    ? .numericText()
                                    : .identity
                            )
                            .lineLimit(1)
                            .minimumScaleFactor(0.75)

                        Text(verbatim: Self.aspectRatioLabel(for: size))
                            .font(StudioTypography.monoMicro)
                            .monospacedDigit()
                            .foregroundStyle(palette.accentInk.color)
                    }
                    .padding(.horizontal, 6)
                } else if isOffline {
                    Image(systemName: "bolt.slash")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(palette.statusWarning.color.opacity(0.85))
                } else if isActive {
                    Image(systemName: "play.fill")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(palette.accentInk.color)
                } else if frame.width >= 34 && frame.height >= 28 {
                    RoundedRectangle(cornerRadius: 3, style: .continuous)
                        .strokeBorder(
                            palette.stageBezelStroke.color.opacity(highlighted ? 0.75 : 0.4),
                            style: StrokeStyle(lineWidth: 0.75, dash: [3, 3])
                        )
                        .padding(7)
                }
            }
            .frame(width: frame.width, height: frame.height)
            .overlay(
                RoundedRectangle(cornerRadius: screenCorner, style: .continuous)
                    .strokeBorder(
                        isOffline
                            ? palette.statusWarning.color.opacity(0.45)
                            : (isActive
                                ? palette.accentFill.color.opacity(0.72)
                                : (isHovered ? palette.accentBorder.color : palette.stageBezelStroke.color)),
                        lineWidth: isActive ? 1.5 : 1.0
                    )
            )
            .shadow(
                color: isActive
                    ? palette.accentFill.color.opacity(palette.isDark ? 0.25 : 0.14)
                    : palette.shadowColor.color.opacity(palette.isDark ? 0.24 : 0.08),
                radius: highlighted ? 10 : 4,
                x: 0,
                y: highlighted ? 3 : 1
            )

            Capsule(style: .continuous)
                .fill(
                    isActive
                        ? palette.accentInk.color.opacity(0.55)
                        : palette.stageStandFill.color.opacity(isHovered ? 0.9 : 0.65)
                )
                .frame(width: max(22, min(42, frame.width * 0.30)), height: 2.5)
        }
        .studioAnimation(.smooth, value: size)
        .studioAnimation(.snappy, value: isHovered)
        .studioAnimation(.snappy, value: isActive)
        .accessibilityHidden(true)
    }
}
