import AppKit
import SwiftUI

/// Non-blocking floating obsidian toast pill anchored over the live studio stage.
public struct StudioToastView: View {
    @Environment(\.colorScheme) private var colorScheme

    public let text: String
    public let systemImage: String
    public let isWarning: Bool
    public let actionTitle: String?
    public let onAction: (() -> Void)?

    public init(
        text: String,
        systemImage: String,
        isWarning: Bool = false,
        actionTitle: String? = nil,
        onAction: (() -> Void)? = nil
    ) {
        self.text = text
        self.systemImage = systemImage
        self.isWarning = isWarning
        self.actionTitle = actionTitle
        self.onAction = onAction
    }

    public var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        HStack(spacing: StudioSpacing.xs) {
            Image(systemName: systemImage)
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(
                    isWarning
                        ? StudioPalette.dark.statusWarning.color
                        : StudioPalette.dark.statusLive.color
                )
                .accessibilityHidden(true)

            Text(verbatim: text)
                .font(StudioTypography.caption)
                .foregroundStyle(palette.hudInkPrimary.color)
                .lineLimit(1)

            if let actionTitle, let onAction {
                Button(actionTitle, action: onAction)
                    .buttonStyle(.plain)
                    .font(StudioTypography.caption)
                    .foregroundStyle(StudioPalette.dark.accentInk.color)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 3)
                    .background(
                        RoundedRectangle(cornerRadius: StudioRadius.chip, style: .continuous)
                            .fill(Color.white.opacity(0.10))
                    )
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
        .background(
            Capsule(style: .continuous)
                .fill(palette.hudSurface.color)
        )
        .overlay(
            Capsule(style: .continuous)
                .strokeBorder(palette.hudBorder.color, lineWidth: 1)
        )
        .shadow(color: Color.black.opacity(0.28), radius: 14, x: 0, y: 6)
    }
}
