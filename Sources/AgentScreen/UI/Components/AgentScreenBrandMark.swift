import SwiftUI

/// Scalable vector brand mark matching AgentScreen's "Studio Monolith" app icon.
public struct AgentScreenMark: View {
    public var size: CGFloat

    public init(size: CGFloat = 28) {
        self.size = size
    }

    public var body: some View {
        let corner = size * 0.24
        ZStack {
            RoundedRectangle(cornerRadius: corner, style: .continuous)
                .fill(
                    LinearGradient(
                        colors: [
                            Color(.sRGB, red: 0.16, green: 0.18, blue: 0.23, opacity: 1),
                            Color(.sRGB, red: 0.07, green: 0.08, blue: 0.11, opacity: 1),
                        ],
                        startPoint: .topLeading,
                        endPoint: .bottomTrailing
                    )
                )
                .overlay(
                    RoundedRectangle(cornerRadius: corner, style: .continuous)
                        .strokeBorder(Color.white.opacity(0.16), lineWidth: max(0.75, size * 0.03))
                )

            RoundedRectangle(cornerRadius: size * 0.08, style: .continuous)
                .fill(Color.white.opacity(0.10))
                .overlay(
                    RoundedRectangle(cornerRadius: size * 0.08, style: .continuous)
                        .strokeBorder(Color.white.opacity(0.32), lineWidth: max(0.8, size * 0.035))
                )
                .frame(width: size * 0.46, height: size * 0.31)
                .offset(x: -size * 0.11, y: -size * 0.10)

            ZStack(alignment: .topTrailing) {
                RoundedRectangle(cornerRadius: size * 0.09, style: .continuous)
                    .fill(
                        LinearGradient(
                            colors: [
                                Color(.sRGB, red: 0.35, green: 0.60, blue: 1.0, opacity: 1),
                                Color(.sRGB, red: 0.14, green: 0.36, blue: 0.86, opacity: 1),
                            ],
                            startPoint: .topLeading,
                            endPoint: .bottomTrailing
                        )
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: size * 0.09, style: .continuous)
                            .strokeBorder(Color.white.opacity(0.82), lineWidth: max(1.0, size * 0.045))
                    )

                Circle()
                    .fill(Color(.sRGB, red: 0.20, green: 0.83, blue: 0.60, opacity: 1))
                    .frame(width: max(2.5, size * 0.11), height: max(2.5, size * 0.11))
                    .padding(size * 0.055)
            }
            .frame(width: size * 0.48, height: size * 0.33)
            .shadow(color: .black.opacity(0.45), radius: size * 0.08, x: 0, y: size * 0.04)
            .offset(x: size * 0.10, y: size * 0.10)
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

/// Restrained monochrome menu bar glyph with tabular active display count.
public struct AgentScreenMenuBarGlyph: View {
    public let activeCount: Int

    public init(activeCount: Int) {
        self.activeCount = activeCount
    }

    public var body: some View {
        HStack(spacing: 4) {
            ZStack {
                RoundedRectangle(cornerRadius: 2.2, style: .continuous)
                    .strokeBorder(style: StrokeStyle(lineWidth: 1.25))
                    .frame(width: 11, height: 8)
                    .offset(x: -2.2, y: -2)
                    .opacity(0.55)
                RoundedRectangle(cornerRadius: 2.2, style: .continuous)
                    .fill(.primary)
                    .frame(width: 11, height: 8)
                    .offset(x: 2.2, y: 2)
            }
            .frame(width: 18, height: 15)

            if activeCount > 0 {
                Text(verbatim: "\(activeCount)")
                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    .monospacedDigit()
            }
        }
        .accessibilityLabel(activeCount > 0 ? "AgentScreen (\(activeCount))" : "AgentScreen")
    }
}
