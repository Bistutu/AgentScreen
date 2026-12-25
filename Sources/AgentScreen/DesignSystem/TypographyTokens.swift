import SwiftUI

/// Restrained SF Pro + SF Mono typography scale for AgentScreen.
public enum StudioTypography: Sendable {
    public static let emptyHeadline = Font.system(size: 20, weight: .semibold, design: .default)
    public static let windowTitle = Font.system(size: 16, weight: .semibold, design: .default)
    public static let sectionTitle = Font.system(size: 14, weight: .semibold, design: .default)
    public static let cardTitle = Font.system(size: 15, weight: .semibold, design: .default)
    public static let body = Font.system(size: 13, weight: .regular, design: .default)
    public static let bodyMedium = Font.system(size: 13, weight: .medium, design: .default)
    public static let bodySemibold = Font.system(size: 13, weight: .semibold, design: .default)
    public static let caption = Font.system(size: 11.5, weight: .medium, design: .default)
    public static let captionRegular = Font.system(size: 11.5, weight: .regular, design: .default)
    public static let microLabel = Font.system(size: 10.5, weight: .semibold, design: .default)

    public static let monoMetric = Font.system(size: 12, weight: .medium, design: .monospaced)
    public static let monoBody = Font.system(size: 12.5, weight: .medium, design: .monospaced)
    public static let monoMicro = Font.system(size: 10.5, weight: .medium, design: .monospaced)
}

public extension Text {
    func studioMetricStyle() -> some View {
        self
            .font(StudioTypography.monoMetric)
            .monospacedDigit()
    }

    func studioMicroMetricStyle() -> some View {
        self
            .font(StudioTypography.monoMicro)
            .monospacedDigit()
    }
}
