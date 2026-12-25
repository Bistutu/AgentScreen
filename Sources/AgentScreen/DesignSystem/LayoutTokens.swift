import SwiftUI

/// Strict 4pt spatial spacing grid.
public enum StudioSpacing: Sendable {
    public static let xxs: CGFloat = 4
    public static let xs: CGFloat = 8
    public static let sm: CGFloat = 12
    public static let md: CGFloat = 16
    public static let lg: CGFloat = 20
    public static let xl: CGFloat = 24
    public static let xxl: CGFloat = 32
}

/// Concentric corner radius scale (outer 16pt − 6pt inset = 10pt stage inner radius).
public enum StudioRadius: Sendable {
    public static let card: CGFloat = 16
    public static let stageInset: CGFloat = 6
    public static let stage: CGFloat = 10
    public static let sheet: CGFloat = 16
    public static let hud: CGFloat = 12
    public static let control: CGFloat = 8
    public static let chip: CGFloat = 6
    public static let pill: CGFloat = 999
}

/// Canonical window & surface dimensions shared between live windows and UI snapshot harness.
public enum StudioWindowSize: Sendable {
    public static let studioDefault = CGSize(width: 1020, height: 640)
    public static let studioMin = CGSize(width: 680, height: 440)
    public static let createSheetWidth: CGFloat = 440
    public static let previewDefault = CGSize(width: 820, height: 520)
    public static let previewMin = CGSize(width: 380, height: 280)
    public static let menuBarWidth: CGFloat = 300
    public static let permissionsWidth: CGFloat = 420
}

/// Adaptive card elevation surface with subtle top specular highlight in Dark Mode
/// and whisper contact shadow in Light Mode.
public struct StudioCardSurfaceModifier: ViewModifier {
    @Environment(\.colorScheme) private var colorScheme
    public let isHovered: Bool
    public let isHighlighted: Bool
    public let cornerRadius: CGFloat

    public init(isHovered: Bool = false, isHighlighted: Bool = false, cornerRadius: CGFloat = StudioRadius.card) {
        self.isHovered = isHovered
        self.isHighlighted = isHighlighted
        self.cornerRadius = cornerRadius
    }

    public func body(content: Content) -> some View {
        let palette = StudioPalette.resolved(for: colorScheme)
        let border: Color = {
            if isHighlighted { return palette.accentBorder.color }
            if isHovered { return palette.borderStrong.color }
            return palette.borderHairline.color
        }()
        let shadowRadius: CGFloat = palette.isDark
            ? (isHovered ? 16 : 6)
            : (isHovered ? 14 : 6)
        let shadowY: CGFloat = isHovered ? 5 : 2
        let shadowOpacity: Double = palette.isDark
            ? (isHovered ? 0.42 : 0.22)
            : (isHovered ? 0.11 : 0.05)

        content
            .background(
                RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                    .fill(palette.surfaceElevated.color)
            )
            .overlay(
                RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                    .strokeBorder(
                        LinearGradient(
                            colors: [
                                palette.isDark ? palette.specularTop.color : .clear,
                                .clear,
                            ],
                            startPoint: .top,
                            endPoint: .center
                        ),
                        lineWidth: 1
                    )
                    .allowsHitTesting(false)
            )
            .overlay(
                RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                    .strokeBorder(border, lineWidth: isHighlighted ? 1.25 : 1)
                    .allowsHitTesting(false)
            )
            .shadow(
                color: palette.shadowColor.color.opacity(shadowOpacity / max(palette.shadowColor.alpha, 0.01)),
                radius: shadowRadius,
                x: 0,
                y: shadowY
            )
    }
}

public extension View {
    func studioCardSurface(
        isHovered: Bool = false,
        isHighlighted: Bool = false,
        cornerRadius: CGFloat = StudioRadius.card
    ) -> some View {
        modifier(
            StudioCardSurfaceModifier(
                isHovered: isHovered,
                isHighlighted: isHighlighted,
                cornerRadius: cornerRadius
            )
        )
    }
}
