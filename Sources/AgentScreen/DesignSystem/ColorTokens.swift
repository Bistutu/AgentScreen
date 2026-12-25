import AppKit
import SwiftUI

/// Explicit sRGB color specification enabling deterministic SwiftUI rendering
/// and automated WCAG 2.1 contrast ratio verification in unit tests.
public struct StudioRGBA: Equatable, Hashable, Sendable {
    public let red: Double
    public let green: Double
    public let blue: Double
    public let alpha: Double

    public init(red: Double, green: Double, blue: Double, alpha: Double = 1.0) {
        self.red = min(max(red, 0), 1)
        self.green = min(max(green, 0), 1)
        self.blue = min(max(blue, 0), 1)
        self.alpha = min(max(alpha, 0), 1)
    }

    public init(hex: UInt32, alpha: Double = 1.0) {
        let r = Double((hex >> 16) & 0xFF) / 255.0
        let g = Double((hex >> 8) & 0xFF) / 255.0
        let b = Double(hex & 0xFF) / 255.0
        self.init(red: r, green: g, blue: b, alpha: alpha)
    }

    public var color: Color {
        Color(.sRGB, red: red, green: green, blue: blue, opacity: alpha)
    }

    public var nsColor: NSColor {
        NSColor(srgbRed: red, green: green, blue: blue, alpha: alpha)
    }

    public var hexString: String {
        String(
            format: "#%02X%02X%02X",
            Int((red * 255.0).rounded()),
            Int((green * 255.0).rounded()),
            Int((blue * 255.0).rounded())
        )
    }

    /// Alpha-composites this color over an opaque background color in sRGB space.
    public func composited(over background: StudioRGBA) -> StudioRGBA {
        let a = alpha
        let inv = 1.0 - a
        return StudioRGBA(
            red: red * a + background.red * inv,
            green: green * a + background.green * inv,
            blue: blue * a + background.blue * inv,
            alpha: 1.0
        )
    }

    /// WCAG 2.1 relative luminance (0.0 black ... 1.0 white).
    public var relativeLuminance: Double {
        func linearize(_ channel: Double) -> Double {
            channel <= 0.03928 ? (channel / 12.92) : pow((channel + 0.055) / 1.055, 2.4)
        }
        return 0.2126 * linearize(red) + 0.7152 * linearize(green) + 0.0722 * linearize(blue)
    }

    /// WCAG 2.1 contrast ratio against `background` (1.0 ... 21.0).
    public func contrastRatio(against background: StudioRGBA) -> Double {
        let fg = alpha < 1.0 ? composited(over: background) : self
        let l1 = max(fg.relativeLuminance, background.relativeLuminance)
        let l2 = min(fg.relativeLuminance, background.relativeLuminance)
        return (l1 + 0.05) / (l2 + 0.05)
    }
}

/// Complete semantic color palette for AgentScreen's "Studio Monolith" visual language.
/// Resolving tokens directly via `ColorScheme` guarantees 100% consistent Light and Dark
/// rendering in both live AppKit windows and offscreen SwiftUI `ImageRenderer` snapshots.
public struct StudioPalette: Equatable, Sendable {
    // Surfaces
    public let surfaceCanvas: StudioRGBA
    public let surfaceElevated: StudioRGBA
    public let surfaceStage: StudioRGBA
    public let surfaceSubtle: StudioRGBA
    public let previewBackdrop: StudioRGBA

    // Floating dark HUD (legible over bright and dark captured frames in both modes)
    public let hudSurface: StudioRGBA
    public let hudInkPrimary: StudioRGBA
    public let hudInkSecondary: StudioRGBA
    public let hudBorder: StudioRGBA
    public let hudSegmentFill: StudioRGBA

    // Borders & depth highlights
    public let borderHairline: StudioRGBA
    public let borderStrong: StudioRGBA
    public let specularTop: StudioRGBA
    public let shadowColor: StudioRGBA

    // Inks
    public let inkPrimary: StudioRGBA
    public let inkSecondary: StudioRGBA
    public let inkTertiary: StudioRGBA

    // Signature Optical Cobalt accent
    public let accentFill: StudioRGBA
    public let accentFillPressed: StudioRGBA
    public let inkOnAccent: StudioRGBA
    public let accentInk: StudioRGBA
    public let accentSoft: StudioRGBA
    public let accentBorder: StudioRGBA

    // Semantic statuses
    public let statusLive: StudioRGBA
    public let statusLiveSoft: StudioRGBA
    public let statusWarning: StudioRGBA
    public let statusWarningSoft: StudioRGBA
    public let statusDanger: StudioRGBA
    public let statusDangerSoft: StudioRGBA

    // Proportional display stage glyph tones
    public let stageScreenTop: StudioRGBA
    public let stageScreenBottom: StudioRGBA
    public let stageBezelStroke: StudioRGBA
    public let stageStandFill: StudioRGBA

    public let isDark: Bool

    public static let light = StudioPalette(
        surfaceCanvas: StudioRGBA(hex: 0xF5F5F7),
        surfaceElevated: StudioRGBA(hex: 0xFFFFFF),
        surfaceStage: StudioRGBA(hex: 0xECEEF2),
        surfaceSubtle: StudioRGBA(hex: 0xE5E8EE),
        previewBackdrop: StudioRGBA(hex: 0x0B0C0F),

        hudSurface: StudioRGBA(hex: 0x121418, alpha: 0.86),
        hudInkPrimary: StudioRGBA(hex: 0xF4F6FA),
        hudInkSecondary: StudioRGBA(hex: 0xA8B0BE),
        hudBorder: StudioRGBA(hex: 0xFFFFFF, alpha: 0.14),
        hudSegmentFill: StudioRGBA(hex: 0xFFFFFF, alpha: 0.16),

        borderHairline: StudioRGBA(hex: 0x000000, alpha: 0.08),
        borderStrong: StudioRGBA(hex: 0x000000, alpha: 0.17),
        specularTop: StudioRGBA(hex: 0xFFFFFF, alpha: 0.0),
        shadowColor: StudioRGBA(hex: 0x0A0E17, alpha: 0.08),

        inkPrimary: StudioRGBA(hex: 0x14161A),
        inkSecondary: StudioRGBA(hex: 0x525866),
        inkTertiary: StudioRGBA(hex: 0x6B7280),

        accentFill: StudioRGBA(hex: 0x2563EB),
        accentFillPressed: StudioRGBA(hex: 0x1D4ED8),
        inkOnAccent: StudioRGBA(hex: 0xFFFFFF),
        accentInk: StudioRGBA(hex: 0x1D54D4),
        accentSoft: StudioRGBA(hex: 0x2563EB, alpha: 0.10),
        accentBorder: StudioRGBA(hex: 0x2563EB, alpha: 0.28),

        statusLive: StudioRGBA(hex: 0x15803D),
        statusLiveSoft: StudioRGBA(hex: 0x15803D, alpha: 0.11),
        statusWarning: StudioRGBA(hex: 0xB45309),
        statusWarningSoft: StudioRGBA(hex: 0xD97706, alpha: 0.12),
        statusDanger: StudioRGBA(hex: 0xDC2626),
        statusDangerSoft: StudioRGBA(hex: 0xDC2626, alpha: 0.10),

        stageScreenTop: StudioRGBA(hex: 0xFFFFFF),
        stageScreenBottom: StudioRGBA(hex: 0xF2F5FA),
        stageBezelStroke: StudioRGBA(hex: 0x14161A, alpha: 0.18),
        stageStandFill: StudioRGBA(hex: 0x14161A, alpha: 0.22),

        isDark: false
    )

    public static let dark = StudioPalette(
        surfaceCanvas: StudioRGBA(hex: 0x111215),
        surfaceElevated: StudioRGBA(hex: 0x191B1F),
        surfaceStage: StudioRGBA(hex: 0x131519),
        surfaceSubtle: StudioRGBA(hex: 0x23262D),
        previewBackdrop: StudioRGBA(hex: 0x0A0B0E),

        hudSurface: StudioRGBA(hex: 0x121418, alpha: 0.86),
        hudInkPrimary: StudioRGBA(hex: 0xF4F6FA),
        hudInkSecondary: StudioRGBA(hex: 0xA8B0BE),
        hudBorder: StudioRGBA(hex: 0xFFFFFF, alpha: 0.14),
        hudSegmentFill: StudioRGBA(hex: 0xFFFFFF, alpha: 0.16),

        borderHairline: StudioRGBA(hex: 0xFFFFFF, alpha: 0.08),
        borderStrong: StudioRGBA(hex: 0xFFFFFF, alpha: 0.18),
        specularTop: StudioRGBA(hex: 0xFFFFFF, alpha: 0.07),
        shadowColor: StudioRGBA(hex: 0x000000, alpha: 0.42),

        inkPrimary: StudioRGBA(hex: 0xF2F4F7),
        inkSecondary: StudioRGBA(hex: 0x9BA1AE),
        inkTertiary: StudioRGBA(hex: 0x7A8291),

        accentFill: StudioRGBA(hex: 0x2E6EEB),
        accentFillPressed: StudioRGBA(hex: 0x255CC9),
        inkOnAccent: StudioRGBA(hex: 0xFFFFFF),
        accentInk: StudioRGBA(hex: 0x6CA0FF),
        accentSoft: StudioRGBA(hex: 0x6CA0FF, alpha: 0.15),
        accentBorder: StudioRGBA(hex: 0x6CA0FF, alpha: 0.34),

        statusLive: StudioRGBA(hex: 0x34D399),
        statusLiveSoft: StudioRGBA(hex: 0x34D399, alpha: 0.14),
        statusWarning: StudioRGBA(hex: 0xFBBF24),
        statusWarningSoft: StudioRGBA(hex: 0xFBBF24, alpha: 0.14),
        statusDanger: StudioRGBA(hex: 0xF87171),
        statusDangerSoft: StudioRGBA(hex: 0xF87171, alpha: 0.14),

        stageScreenTop: StudioRGBA(hex: 0x222630),
        stageScreenBottom: StudioRGBA(hex: 0x181B22),
        stageBezelStroke: StudioRGBA(hex: 0xFFFFFF, alpha: 0.16),
        stageStandFill: StudioRGBA(hex: 0xFFFFFF, alpha: 0.22),

        isDark: true
    )

    public static func resolved(for colorScheme: ColorScheme) -> StudioPalette {
        colorScheme == .dark ? .dark : .light
    }
}

/// Persisted user appearance preference applied across Main Studio, Menu Bar, and Pop-out windows.
public enum StudioAppearance: String, CaseIterable, Identifiable, Sendable {
    case system
    case light
    case dark

    public static let storageKey = "agentscreen.appearance"

    public var id: String { rawValue }

    public static func resolved(rawValue: String) -> StudioAppearance {
        StudioAppearance(rawValue: rawValue) ?? .system
    }

    public var colorScheme: ColorScheme? {
        switch self {
        case .system: return nil
        case .light: return .light
        case .dark: return .dark
        }
    }

    @MainActor
    public var nsAppearance: NSAppearance? {
        switch self {
        case .system: return nil
        case .light: return NSAppearance(named: .aqua)
        case .dark: return NSAppearance(named: .darkAqua)
        }
    }

    public var labelKey: String {
        switch self {
        case .system: return "System"
        case .light: return "Light"
        case .dark: return "Dark"
        }
    }

    public var iconName: String {
        switch self {
        case .system: return "circle.lefthalf.filled"
        case .light: return "sun.max"
        case .dark: return "moon"
        }
    }
}
