import AppKit
import CoreGraphics
import DisplayCore
import Foundation
import ImageIO
import SwiftUI
import Testing
import UniformTypeIdentifiers
@testable import AgentScreenKit

@Suite("AgentScreen Visual Snapshot Harness — 44 @2x Light/Dark × EN/zh-Hans Full-Window Renders")
@MainActor
struct UISnapshotHarnessTests {
    private struct SnapshotMetrics {
        let width: Int
        let height: Int
        let meanLuminance: Double
        let prohibitedYellowPixels: Int
        let lowerBodyDistinctSamples: Int
        let pngBytes: Data
    }

    @Test("Renders all 11 Studio screens across Light/Dark × EN/zh-Hans at @2x with pixel-quality & contrast assertions")
    func renderAndValidateFullMatrix() throws {
        HardwareSafety.resetHardwareInvocationCountForTesting()

        let outputRoot: URL? = ProcessInfo.processInfo.environment["AGENTSCREEN_SNAPSHOT_DIR"]
            .flatMap { $0.isEmpty ? nil : URL(fileURLWithPath: $0, isDirectory: true) }
        if let outputRoot {
            try FileManager.default.createDirectory(at: outputRoot, withIntermediateDirectories: true)
        }

        let themes: [(ColorScheme, String)] = [(.light, "light"), (.dark, "dark")]
        let languages: [(AgentScreenLanguage, String)] = [(.en, "en"), (.zhHans, "zh-Hans")]

        var metricsByKey: [String: SnapshotMetrics] = [:]
        var totalRendered = 0

        for (scheme, themeName) in themes {
            for (lang, langName) in languages {
                // 1. Main Studio — Empty
                do {
                    let view = DashboardView(model: Dashboard.fixtureEmpty())
                        .frame(width: StudioWindowSize.studioDefault.width, height: StudioWindowSize.studioDefault.height)
                    let m = try renderAndCheck(
                        view, name: "Studio-Empty-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 1000, minH: 620, outputDir: outputRoot
                    )
                    metricsByKey["Studio-Empty-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 2. Main Studio — Stage Populated (3 displays, live synthetic stage)
                do {
                    let view = DashboardView(model: Dashboard.fixturePopulated(layoutMode: .stage))
                        .frame(width: StudioWindowSize.studioDefault.width, height: StudioWindowSize.studioDefault.height)
                    let m = try renderAndCheck(
                        view, name: "Studio-Stage-Populated-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 1000, minH: 620, outputDir: outputRoot
                    )
                    metricsByKey["Studio-Stage-Populated-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 3. Main Studio — Wall Multi-Display Grid
                do {
                    let view = DashboardView(model: Dashboard.fixturePopulated(layoutMode: .wall))
                        .frame(width: StudioWindowSize.studioDefault.width, height: StudioWindowSize.studioDefault.height)
                    let m = try renderAndCheck(
                        view, name: "Studio-Wall-Multi-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 1000, minH: 620, outputDir: outputRoot
                    )
                    metricsByKey["Studio-Wall-Multi-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 4. Main Studio — Permission Needed
                do {
                    let view = DashboardView(model: Dashboard.fixturePermissionNeeded())
                        .frame(width: StudioWindowSize.studioDefault.width, height: StudioWindowSize.studioDefault.height)
                    let m = try renderAndCheck(
                        view, name: "Studio-PermissionNeeded-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 1000, minH: 620, outputDir: outputRoot
                    )
                    metricsByKey["Studio-PermissionNeeded-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 5. Main Studio — Daemon Offline
                do {
                    let view = DashboardView(model: Dashboard.fixtureDaemonOffline())
                        .frame(width: StudioWindowSize.studioDefault.width, height: StudioWindowSize.studioDefault.height)
                    let m = try renderAndCheck(
                        view, name: "Studio-DaemonOffline-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 1000, minH: 620, outputDir: outputRoot
                    )
                    metricsByKey["Studio-DaemonOffline-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 6. Create Display Sheet — Preset (1080p)
                do {
                    let view = CreateDisplaySheet(
                        model: Dashboard.fixtureEmpty(),
                        initialMode: .preset(.fhd1080)
                    )
                    .frame(width: StudioWindowSize.createSheetWidth)
                    .fixedSize(horizontal: false, vertical: true)
                    let m = try renderAndCheck(
                        view, name: "CreateSheet-Preset-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 420, minH: 400, outputDir: outputRoot
                    )
                    metricsByKey["CreateSheet-Preset-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 7. Create Display Sheet — Custom W×H + 1h Lease + HiDPI
                do {
                    let view = CreateDisplaySheet(
                        model: Dashboard.fixtureEmpty(),
                        initialMode: .custom,
                        initialName: "Ultrawide QA",
                        initialCustomWidth: "2560",
                        initialCustomHeight: "1080",
                        initialLease: .hour1,
                        initialHiDPI: true
                    )
                    .frame(width: StudioWindowSize.createSheetWidth)
                    .fixedSize(horizontal: false, vertical: true)
                    let m = try renderAndCheck(
                        view, name: "CreateSheet-Custom-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 420, minH: 460, outputDir: outputRoot
                    )
                    metricsByKey["CreateSheet-Custom-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 8. Pop-out Preview Window — Active Live Frame + Pinned 60fps
                do {
                    let session = try #require(Dashboard.fixturePopulated().sessions?.first)
                    let controller = PreviewController.fixture(
                        session: session,
                        issue: nil,
                        paused: false,
                        floating: true,
                        fps: 60,
                        withSyntheticFrame: true
                    )
                    let view = PreviewView(controller: controller, stream: controller.stream)
                        .frame(width: StudioWindowSize.previewDefault.width, height: StudioWindowSize.previewDefault.height)
                    let m = try renderAndCheck(
                        view, name: "PopoutPreview-Live-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 800, minH: 500, outputDir: outputRoot
                    )
                    metricsByKey["PopoutPreview-Live-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 9. Pop-out Preview Window — Screen Recording Permission Needed
                do {
                    let session = try #require(Dashboard.fixturePermissionNeeded().sessions?.first)
                    let permIssue = DisplayFailure(
                        .recordingPermission,
                        "Allow AgentScreen in Screen & System Audio Recording and restart it."
                    )
                    let controller = PreviewController.fixture(
                        session: session,
                        issue: permIssue,
                        paused: false,
                        floating: false,
                        fps: 30,
                        withSyntheticFrame: false
                    )
                    let view = PreviewView(controller: controller, stream: controller.stream)
                        .frame(width: StudioWindowSize.previewDefault.width, height: StudioWindowSize.previewDefault.height)
                    let m = try renderAndCheck(
                        view, name: "PopoutPreview-PermissionNeeded-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 800, minH: 500, outputDir: outputRoot
                    )
                    metricsByKey["PopoutPreview-PermissionNeeded-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 10. Menu Bar Popover — Populated Studio
                do {
                    let view = MenuBarPopoverView(
                        model: Dashboard.fixturePopulated(),
                        onOpenStudio: {},
                        onFocusSession: { _ in },
                        onPopOutSession: { _ in },
                        onScreenshot: { _ in },
                        onQuickCreate: { _ in },
                        onCloseSession: { _ in },
                        onOpenPermissions: {},
                        onQuit: {}
                    )
                    .frame(width: StudioWindowSize.menuBarWidth)
                    .fixedSize(horizontal: false, vertical: true)
                    let m = try renderAndCheck(
                        view, name: "MenuBar-Popover-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 290, minH: 260, outputDir: outputRoot
                    )
                    metricsByKey["MenuBar-Popover-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }

                // 11. Permissions & Settings Sheet (Appearance + Service Diagnostics)
                do {
                    let view = PermissionsSheetView(model: Dashboard.fixturePermissionNeeded())
                        .frame(width: StudioWindowSize.permissionsWidth)
                        .fixedSize(horizontal: false, vertical: true)
                    let m = try renderAndCheck(
                        view, name: "Permissions-Sheet-\(themeName)-\(langName)",
                        scheme: scheme, lang: lang, minW: 400, minH: 360, outputDir: outputRoot
                    )
                    metricsByKey["Permissions-Sheet-\(themeName)-\(langName)"] = m
                    totalRendered += 1
                }
            }
        }

        #expect(totalRendered == 44)

        // Cross-check Light vs Dark luminance separation
        let lightEmpty = try #require(metricsByKey["Studio-Empty-light-en"])
        let darkEmpty = try #require(metricsByKey["Studio-Empty-dark-en"])
        #expect(
            lightEmpty.meanLuminance > darkEmpty.meanLuminance + 0.30,
            "Light/Dark luminance delta too small: light=\(lightEmpty.meanLuminance) dark=\(darkEmpty.meanLuminance)"
        )

        // Cross-check EN vs zh-Hans rendered visual differences on every screen
        let screenNames = [
            "Studio-Empty", "Studio-Stage-Populated", "Studio-Wall-Multi",
            "Studio-PermissionNeeded", "Studio-DaemonOffline",
            "CreateSheet-Preset", "CreateSheet-Custom",
            "PopoutPreview-Live", "PopoutPreview-PermissionNeeded",
            "MenuBar-Popover", "Permissions-Sheet",
        ]
        for screen in screenNames {
            for theme in ["light", "dark"] {
                let enM = try #require(metricsByKey["\(screen)-\(theme)-en"])
                let zhM = try #require(metricsByKey["\(screen)-\(theme)-zh-Hans"])
                #expect(enM.pngBytes != zhM.pngBytes, "Expected visible EN vs zh-Hans pixel diff for \(screen)-\(theme)")
            }
        }

        #expect(HardwareSafety.hardwareInvocationCount == 0)
    }

    // MARK: - Offscreen @2x Renderer & Pixel Analyzers

    private func renderAndCheck<V: View>(
        _ content: V,
        name: String,
        scheme: ColorScheme,
        lang: AgentScreenLanguage,
        minW: CGFloat,
        minH: CGFloat,
        outputDir: URL?
    ) throws -> SnapshotMetrics {
        let palette = StudioPalette.resolved(for: scheme)
        let wrapped = content
            .background(palette.surfaceCanvas.color)
            .environment(\.colorScheme, scheme)
            .environment(\.agentScreenLanguage, lang)
            .environment(\.locale, lang.locale)
            .environment(\.agentScreenAnimationsEnabled, false)

        let renderer = ImageRenderer(content: wrapped)
        renderer.scale = 2.0
        renderer.isOpaque = true

        guard let cgImage = renderer.cgImage else {
            throw DisplayFailure(.captureFailed, "ImageRenderer returned nil CGImage for \(name)")
        }

        let metrics = try analyze(cgImage: cgImage)
        #expect(metrics.width >= Int(minW * 2), "\(name) width \(metrics.width) < \(Int(minW * 2))")
        #expect(metrics.height >= Int(minH * 2), "\(name) height \(metrics.height) < \(Int(minH * 2))")
        #expect(
            metrics.prohibitedYellowPixels == 0,
            "\(name) rendered \(metrics.prohibitedYellowPixels) prohibited yellow placeholder pixels (unsupported AppKit bridge!)"
        )
        #expect(
            metrics.lowerBodyDistinctSamples >= 3,
            "\(name) lower body appears blank/collapsed (distinct samples: \(metrics.lowerBodyDistinctSamples))"
        )

        if let outputDir {
            let dest = outputDir.appendingPathComponent("\(name).png")
            try metrics.pngBytes.write(to: dest, options: .atomic)
        }
        return metrics
    }

    private func analyze(cgImage: CGImage) throws -> SnapshotMetrics {
        let width = cgImage.width
        let height = cgImage.height
        let bpr = width * 4
        var rgba = [UInt8](repeating: 0, count: bpr * height)
        let colorSpace = CGColorSpaceCreateDeviceRGB()
        guard let ctx = CGContext(
            data: &rgba,
            width: width,
            height: height,
            bitsPerComponent: 8,
            bytesPerRow: bpr,
            space: colorSpace,
            bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        ) else {
            throw DisplayFailure(.captureFailed, "Failed to create RGBA analysis context.")
        }
        ctx.draw(cgImage, in: CGRect(x: 0, y: 0, width: width, height: height))

        var lumaSum = 0.0
        var sampleCount = 0
        var yellowCount = 0
        var lowerBuckets = Set<UInt32>()
        let lowerStartY = height / 2

        let step = max(1, min(width, height) / 180)
        for y in stride(from: 0, to: height, by: step) {
            let rowBase = y * bpr
            for x in stride(from: 0, to: width, by: step) {
                let off = rowBase + x * 4
                let r = rgba[off]
                let g = rgba[off + 1]
                let b = rgba[off + 2]
                lumaSum += (0.2126 * Double(r) + 0.7152 * Double(g) + 0.0722 * Double(b)) / 255.0
                sampleCount += 1

                // Detect SwiftUI's bright prohibited yellow glyph (#FFFF00 / #FFD60A) while allowing amber (#FBBF24, b=36)
                if r > 245 && g > 205 && b < 25 {
                    yellowCount += 1
                }
                if y >= lowerStartY {
                    let bucket = (UInt32(r >> 4) << 8) | (UInt32(g >> 4) << 4) | UInt32(b >> 4)
                    lowerBuckets.insert(bucket)
                }
            }
        }

        let pngData = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(pngData, UTType.png.identifier as CFString, 1, nil) else {
            throw DisplayFailure(.captureFailed, "Failed to create PNG image destination.")
        }
        CGImageDestinationAddImage(dest, cgImage, nil)
        guard CGImageDestinationFinalize(dest) else {
            throw DisplayFailure(.captureFailed, "Failed to finalize PNG bytes.")
        }

        return SnapshotMetrics(
            width: width,
            height: height,
            meanLuminance: sampleCount > 0 ? lumaSum / Double(sampleCount) : 0,
            prohibitedYellowPixels: yellowCount,
            lowerBodyDistinctSamples: lowerBuckets.count,
            pngBytes: pngData as Data
        )
    }
}
