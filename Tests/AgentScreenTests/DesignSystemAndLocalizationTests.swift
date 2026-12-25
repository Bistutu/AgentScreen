import DisplayCore
import Foundation
import SwiftUI
import Testing
@testable import AgentScreenKit

@Suite("AgentScreen DesignSystem, Motion & Bilingual Localization")
@MainActor
struct DesignSystemAndLocalizationTests {
    // MARK: - 1. WCAG 2.1 AA Contrast Math (Light & Dark)

    @Test("StudioPalette meets WCAG 2.1 AA contrast ratios in both Light and Dark modes")
    func wcagContrastComplianceLightAndDark() {
        for (name, palette) in [("Light", StudioPalette.light), ("Dark", StudioPalette.dark)] {
            // Primary & secondary ink on canvas & elevated surfaces (>= 4.5:1 AA normal text)
            #expect(
                palette.inkPrimary.contrastRatio(against: palette.surfaceCanvas) >= 4.5,
                "\(name) inkPrimary/surfaceCanvas"
            )
            #expect(
                palette.inkPrimary.contrastRatio(against: palette.surfaceElevated) >= 4.5,
                "\(name) inkPrimary/surfaceElevated"
            )
            #expect(
                palette.inkSecondary.contrastRatio(against: palette.surfaceCanvas) >= 4.5,
                "\(name) inkSecondary/surfaceCanvas"
            )
            #expect(
                palette.inkSecondary.contrastRatio(against: palette.surfaceElevated) >= 4.5,
                "\(name) inkSecondary/surfaceElevated"
            )

            // Tertiary ink >= 3.0:1 AA large/UI metadata
            #expect(
                palette.inkTertiary.contrastRatio(against: palette.surfaceElevated) >= 3.0,
                "\(name) inkTertiary/surfaceElevated"
            )

            // Signature Optical Cobalt CTA button text & accent ink (>= 4.5:1)
            #expect(
                palette.inkOnAccent.contrastRatio(against: palette.accentFill) >= 4.5,
                "\(name) inkOnAccent/accentFill"
            )
            #expect(
                palette.accentInk.contrastRatio(against: palette.surfaceElevated) >= 4.5,
                "\(name) accentInk/surfaceElevated"
            )

            // Floating HUD surface legibility (>= 4.5:1 over preview backdrop)
            let hudComposite = palette.hudSurface.composited(over: palette.previewBackdrop)
            #expect(
                palette.hudInkPrimary.contrastRatio(against: hudComposite) >= 4.5,
                "\(name) hudInkPrimary/hudSurface"
            )
            #expect(
                palette.hudInkSecondary.contrastRatio(against: hudComposite) >= 4.5,
                "\(name) hudInkSecondary/hudSurface"
            )

            // Semantic statuses on elevated cards (>= 4.5:1)
            #expect(
                palette.statusLive.contrastRatio(against: palette.surfaceElevated) >= 4.5,
                "\(name) statusLive/surfaceElevated"
            )
            #expect(
                palette.statusWarning.contrastRatio(against: palette.surfaceElevated) >= 4.5,
                "\(name) statusWarning/surfaceElevated"
            )
            #expect(
                palette.statusDanger.contrastRatio(against: palette.surfaceElevated) >= 4.5,
                "\(name) statusDanger/surfaceElevated"
            )
        }

        // StudioRGBA helpers
        #expect(StudioRGBA(hex: 0x2563EB).hexString == "#2563EB")
        #expect(StudioPalette.resolved(for: .light) == .light)
        #expect(StudioPalette.resolved(for: .dark) == .dark)
        #expect(StudioPalette.light.surfaceCanvas.relativeLuminance > StudioPalette.dark.surfaceCanvas.relativeLuminance + 0.5)
    }

    // MARK: - 2. Appearance Storage & Spatial Layout Grid

    @Test("StudioAppearance persistence key, ColorScheme/NSAppearance mapping, and 4pt concentric layout scale")
    func appearanceAndLayoutTokens() {
        #expect(StudioAppearance.storageKey == "agentscreen.appearance")
        #expect(StudioAppearance.resolved(rawValue: "light") == .light)
        #expect(StudioAppearance.resolved(rawValue: "dark") == .dark)
        #expect(StudioAppearance.resolved(rawValue: "system") == .system)
        #expect(StudioAppearance.resolved(rawValue: "unknown") == .system)

        #expect(StudioAppearance.system.colorScheme == nil)
        #expect(StudioAppearance.light.colorScheme == .light)
        #expect(StudioAppearance.dark.colorScheme == .dark)
        #expect(StudioAppearance.system.nsAppearance == nil)
        #expect(StudioAppearance.light.nsAppearance != nil)
        #expect(StudioAppearance.dark.nsAppearance != nil)

        // Strict 4pt spatial spacing grid
        let spacings: [CGFloat] = [
            StudioSpacing.xxs, StudioSpacing.xs, StudioSpacing.sm,
            StudioSpacing.md, StudioSpacing.lg, StudioSpacing.xl, StudioSpacing.xxl,
        ]
        for s in spacings {
            #expect(s.truncatingRemainder(dividingBy: 4) == 0)
        }
        // Concentric corner radius equation: outer card (16) - stage inset (6) == inner stage (10)
        #expect(StudioRadius.card - StudioRadius.stageInset == StudioRadius.stage)
    }

    // MARK: - 3. Motion System & Strict Reduced-Motion Fallbacks

    @Test("MotionTokens strictly honors accessibilityReduceMotion and agentScreenAnimationsEnabled")
    func motionTokensReducedMotionCompliance() {
        // When animationsEnabled == false (snapshot harness), EVERY motion resolves to nil
        for kind in MotionKind.allCases {
            #expect(MotionTokens.resolve(kind, reduceMotion: false, animationsEnabled: false) == nil)
            #expect(MotionTokens.resolve(kind, reduceMotion: true, animationsEnabled: false) == nil)
        }
        #expect(!MotionTokens.allowsSpatialMotion(reduceMotion: false, animationsEnabled: false))
        #expect(!MotionTokens.allowsPulse(reduceMotion: false, animationsEnabled: false))
        #expect(MotionTokens.pressScale(isPressed: true, reduceMotion: false, animationsEnabled: false) == 1.0)

        // When reduceMotion == true: looping pulses, bouncy micro, and shutter flashes disable completely
        #expect(MotionTokens.resolve(.livePulse, reduceMotion: true, animationsEnabled: true) == nil)
        #expect(MotionTokens.resolve(.bouncyMicro, reduceMotion: true, animationsEnabled: true) == nil)
        #expect(MotionTokens.resolve(.shutterFlash, reduceMotion: true, animationsEnabled: true) == nil)
        #expect(MotionTokens.resolve(.snappy, reduceMotion: true, animationsEnabled: true) != nil)
        #expect(MotionTokens.resolve(.smooth, reduceMotion: true, animationsEnabled: true) != nil)
        #expect(MotionTokens.resolve(.gentle, reduceMotion: true, animationsEnabled: true) != nil)
        #expect(!MotionTokens.allowsSpatialMotion(reduceMotion: true, animationsEnabled: true))
        #expect(!MotionTokens.allowsPulse(reduceMotion: true, animationsEnabled: true))
        #expect(MotionTokens.pressScale(isPressed: true, reduceMotion: true, animationsEnabled: true) == 1.0)

        // Normal full motion
        for kind in MotionKind.allCases {
            #expect(MotionTokens.resolve(kind, reduceMotion: false, animationsEnabled: true) != nil)
        }
        #expect(MotionTokens.allowsSpatialMotion(reduceMotion: false, animationsEnabled: true))
        #expect(MotionTokens.allowsPulse(reduceMotion: false, animationsEnabled: true))
        #expect(MotionTokens.pressScale(isPressed: true, reduceMotion: false, animationsEnabled: true) < 1.0)
        #expect(MotionTokens.pressScale(isPressed: false, reduceMotion: false, animationsEnabled: true) == 1.0)
    }

    // MARK: - 4. Localization Parity (en ↔ zh-Hans) & Runtime Switching

    @Test("en.lproj and zh-Hans.lproj have 100% key parity, matching format specifiers, zero Sideframe strings, and live runtime switching")
    func localizationParityAndRuntimeSwitching() throws {
        let enTable = AgentScreenResources.stringsTable(for: .en)
        let zhTable = AgentScreenResources.stringsTable(for: .zhHans)

        #expect(enTable.count >= 100, "Expected >= 100 EN strings, got \(enTable.count)")
        #expect(zhTable.count >= 100, "Expected >= 100 zh-Hans strings, got \(zhTable.count)")

        let enKeys = Set(enTable.keys)
        let zhKeys = Set(zhTable.keys)
        let missingInZh = enKeys.subtracting(zhKeys).sorted()
        let extraInZh = zhKeys.subtracting(enKeys).sorted()
        #expect(missingInZh.isEmpty, "Missing in zh-Hans.lproj: \(missingInZh)")
        #expect(extraInZh.isEmpty, "Extra in zh-Hans.lproj: \(extraInZh)")

        let specRegex = try NSRegularExpression(pattern: "%(?:\\d+\\$)?[@duf]")
        func specifiers(in text: String) -> [String] {
            let range = NSRange(text.startIndex..<text.endIndex, in: text)
            return specRegex.matches(in: text, range: range).compactMap { match in
                Range(match.range, in: text).map { String(text[$0]) }
            }.sorted()
        }

        for key in enKeys.sorted() {
            let enVal = try #require(enTable[key])
            let zhVal = try #require(zhTable[key])
            #expect(!enVal.isEmpty, "Empty EN value for key '\(key)'")
            #expect(!zhVal.isEmpty, "Empty zh-Hans value for key '\(key)'")
            #expect(!enVal.localizedCaseInsensitiveContains("sideframe"), "Stray Sideframe branding in EN key '\(key)'")
            #expect(!zhVal.localizedCaseInsensitiveContains("sideframe"), "Stray Sideframe branding in zh-Hans key '\(key)'")
            #expect(
                specifiers(in: enVal) == specifiers(in: zhVal),
                "Format specifier mismatch for key '\(key)': EN=\(enVal) vs ZH=\(zhVal)"
            )
        }

        // Runtime bilingual switching produces genuinely localized text
        let enTitle = ui("Permissions & Settings", language: .en)
        let zhTitle = ui("Permissions & Settings", language: .zhHans)
        #expect(enTitle == "Permissions & Settings")
        #expect(zhTitle != enTitle)
        #expect(zhTitle.unicodeScalars.contains { (0x4E00...0x9FFF).contains($0.value) })

        let enActive = uiFormat("%@ active", language: .en, "3")
        let zhActive = uiFormat("%@ active", language: .zhHans, "3")
        #expect(enActive.contains("3"))
        #expect(zhActive.contains("3"))
        #expect(enActive != zhActive)
    }
}
