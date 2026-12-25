#if DEBUG
import AppKit
import DisplayCore
import SwiftUI

@MainActor
enum MacRegression {
    static func run(output: URL) {
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        Task {
            do {
                try await verify(output: output)
                exit(0)
            } catch {
                fputs("Native GUI verification: \(error.localizedDescription)\n", stderr)
                exit(1)
            }
        }
        app.run()
    }

    private static func verify(output: URL) async throws {
        try HardwareSafety.assertHardwareAllowed()
        try FileManager.default.createDirectory(at: output, withIntermediateDirectories: true)
        fputs("Native QA: starting the UI stage\n", stderr)
        let focusedBefore = NSWorkspace.shared.frontmostApplication?.processIdentifier
        let stage = try await MacDisplayBackend(serialOffset: 100).connect(
            name: "AgentScreen UI stage",
            size: PixelSize(width: 1440, height: 900)
        )
        defer { stage.disconnect() }
        fputs("Native QA: stage display connected\n", stderr)
        let stageScreen = try await screen(stage.displayID)
        fputs("Native QA: native screen visible\n", stderr)
        let model = Dashboard()
        await model.refresh()
        try check(model.sessions?.isEmpty == true, "Dashboard did not load the empty state")

        fputs("Native QA: dashboard service connected (pid=\(getpid()))\n", stderr)
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1020, height: 640),
                              styleMask: [.titled, .closable, .miniaturizable, .resizable],
                              backing: .buffered, defer: false)
        fputs("Native QA: dashboard window allocated\n", stderr)
        window.title = "AgentScreen"
        window.appearance = NSAppearance(named: .darkAqua)
        window.isReleasedWhenClosed = false
        window.contentView = NSHostingView(rootView: DashboardView(model: model).preferredColorScheme(.dark))
        fputs("Native QA: dashboard attached\n", stderr)
        position(window, on: stageScreen)
        window.orderFrontRegardless()
        defer {
            model.streamHub.stopAll()
            window.contentView = nil
            window.close()
        }
        try await Task.sleep(for: .milliseconds(400))
        fputs("Native QA: capturing empty dashboard\n", stderr)
        try snapshot(window, at: output.appendingPathComponent("dashboard-empty.png"))

        fputs("Native QA: creating test displays\n", stderr)
        let testSize = try PixelSize(parsing: ProcessInfo.processInfo.environment["AGENTSCREEN_QA_PREVIEW_SIZE"] ?? "1920x1080")
        var testError: Error?
        var testedMove = false
        var testedMinimize = false
        var defaultStageAutoStarted = false
        var stageSwitchVerified = false
        var dashboardHideStoppedCapture = false
        var samples: [[String: Any]] = []
        var captureSize: PixelSize?
        var streamStarts = 0
        do {
            let session = try await model.create(name: "Browser QA", size: testSize)
            try check(model.selectedSessionID == session.id, "Creating a display did not select it automatically")
            try check(model.sessions?.count == 1, "Dashboard did not show the created display")

            let testScreen = try await screen(session.displayID)
            let fixture = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 700, height: 340),
                                   styleMask: [.titled], backing: .buffered, defer: false)
            fixture.title = "AgentScreen preview fixture"
            fixture.isReleasedWhenClosed = false
            let animation = FixtureView(frame: .zero)
            fixture.contentView = animation
            position(fixture, on: testScreen)
            fixture.orderFrontRegardless()
            defer { fixture.close() }
            let pulse = Timer.scheduledTimer(withTimeInterval: 1 / 60, repeats: true) { _ in
                Task { @MainActor [weak animation] in
                    animation?.advance()
                }
            }
            defer { pulse.invalidate() }

            fputs("Native QA: verifying default-live embedded stage\n", stderr)
            do {
                try await until("Default-live embedded stage did not auto-start") {
                    model.stageHasStream && model.stagePresentedSize != nil
                }
            } catch {
                throw failure("\(error.localizedDescription). \(stageStateDescription(model))")
            }
            defaultStageAutoStarted = true

            let portrait = try await model.create(name: "Portrait", size: PixelSize(width: 1080, height: 1920))
            try check(model.sessions?.count == 2, "Dashboard did not show both displays")
            try check(model.selectedSessionID == portrait.id, "Creating a second display did not select it automatically")
            fputs("Native QA: verifying stage switch to portrait display\n", stderr)
            do {
                try await until("Embedded stage did not present a portrait frame") {
                    model.stageHasStream && model.stagePresentedSize.map { $0.height > $0.width } == true
                }
            } catch {
                throw failure("\(error.localizedDescription). \(stageStateDescription(model))")
            }

            fputs("Native QA: verifying stage switch back to Browser QA\n", stderr)
            let expectedStageSize = DisplayUXMath.captureDimensions(
                sourceWidth: testSize.width,
                sourceHeight: testSize.height,
                maxEdge: model.stageSinkConfig.maxEdge
            )
            model.selectedSessionID = session.id
            do {
                try await until("Embedded stage did not switch back to Browser QA") {
                    guard model.stageHasStream, let presented = model.stagePresentedSize else { return false }
                    let orientationMatches = testSize.isPortrait
                        ? presented.height > presented.width
                        : presented.width >= presented.height
                    return orientationMatches && presented == expectedStageSize
                }
            } catch {
                throw failure("\(error.localizedDescription). \(stageStateDescription(model))")
            }
            stageSwitchVerified = true

            try await Task.sleep(for: .milliseconds(250))
            fputs("Native QA: capturing populated dashboard\n", stderr)
            try snapshot(window, at: output.appendingPathComponent("dashboard.png"))

            if let portraitBounds = (model.sessions?.first(where: { $0.id == portrait.id }) ?? portrait).bounds {
                let status = try await Dashboard.call(DisplayRequest(.doctor)).doctor
                if status?.accessibilityGranted == true {
                    var request = DisplayRequest(.move)
                    request.pid = getpid()
                    request.name = fixture.title
                    request.id = portrait.id
                    _ = try await Dashboard.call(request)
                    try await until("Window did not move to the portrait display") {
                        fixture.frame.minX >= Double(portraitBounds.x)
                            && fixture.frame.maxX <= Double(portraitBounds.x + portraitBounds.width)
                    }
                    request.id = session.id
                    _ = try await Dashboard.call(request)
                    testedMove = true
                }
            }

            fputs("Native QA: verifying dashboard hide pauses all embedded streams\n", stderr)
            window.miniaturize(nil)
            try await Task.sleep(for: .milliseconds(450))
            let dashboardMiniaturized = window.isMiniaturized
            if !dashboardMiniaturized { window.orderOut(nil) }
            do {
                try await until("Dashboard continued capturing after the window was hidden") {
                    !model.hasAnyEmbeddedStream
                }
            } catch {
                throw failure("\(error.localizedDescription). activeStreams=\(model.activeStreamCount) \(stageStateDescription(model))")
            }
            if dashboardMiniaturized || window.isMiniaturized {
                window.deminiaturize(nil)
            } else {
                window.orderFrontRegardless()
            }
            do {
                try await until("Dashboard stage did not resume") {
                    model.stageHasStream && model.stagePresentedSize != nil
                }
            } catch {
                throw failure("\(error.localizedDescription). \(stageStateDescription(model))")
            }
            dashboardHideStoppedCapture = true

            fputs("Native QA: hiding dashboard before standalone preview benchmark\n", stderr)
            window.orderOut(nil)
            do {
                try await until("Dashboard streams did not stop before preview benchmark") {
                    !model.hasAnyEmbeddedStream
                }
            } catch {
                throw failure("\(error.localizedDescription). activeStreams=\(model.activeStreamCount) \(stageStateDescription(model))")
            }

            fputs("Native QA: starting preview\n", stderr)
            let controller = PreviewController(session: session) {}
            controller.fps = 15
            controller.nativeSize = ProcessInfo.processInfo.environment["AGENTSCREEN_QA_NATIVE_PREVIEW"] == "1"
            controller.open(in: stageScreen, activate: false)
            defer { controller.window?.close() }
            fputs("Native QA: measuring preview\n", stderr)
            for rate in [15, 30, 60] {
                let started = controller.hasStream
                controller.fps = rate
                if started {
                    try check(controller.presentedSize != nil, "Changing the preview frame rate cleared the last frame")
                }
                do {
                    try await until("Preview failed to produce frames at \(rate) FPS") {
                        controller.hasStream && controller.appliedRate == rate && controller.presentedSize != nil
                    }
                } catch {
                    throw failure("\(error.localizedDescription). \(controller.stateDescription)")
                }
                try check(controller.streamStarts == 1, "Changing the preview frame rate relaunched capture")
                let coalescedBefore = controller.coalescedFrames
                let cpuBefore = cpuUsage().seconds
                let began = DispatchTime.now().uptimeNanoseconds
                controller.beginCadenceSample()
                try await Task.sleep(for: .seconds(3))
                let times = controller.endCadenceSample()
                let seconds = Double(DispatchTime.now().uptimeNanoseconds - began) / 1e9
                let usage = cpuUsage()
                try check(times.count >= 2 && Double(times.count) <= Double(rate) * seconds + 5,
                          "Unexpected number of preview frames at \(rate) FPS: \(times.count)")
                let gaps = zip(times, times.dropFirst()).map { first, second in Double(second - first) / 1e6 }.sorted()
                samples.append([
                    "setFps": rate,
                    "seconds": seconds,
                    "layerUpdates": times.count,
                    "layerUpdatesPerSecond": Double(times.count) / seconds,
                    "p95GapMs": gaps[Int(Double(gaps.count - 1) * 0.95)],
                    "coalescedFrames": controller.coalescedFrames - coalescedBefore,
                    "previewProcessCPUPercentOfSingleCore": 100 * (usage.seconds - cpuBefore) / seconds,
                    "previewProcessLifetimePeakRSSBytes": usage.peakRSSBytes,
                ])
            }
            captureSize = controller.presentedSize
            controller.nativeSize = true
            try check(controller.presentedSize != nil, "Changing the preview resolution cleared the last frame")
            try await until("Native-resolution preview did not produce a \(testSize.width)×\(testSize.height) frame") {
                controller.presentedSize == testSize
            }
            try check(controller.streamStarts == 1, "Changing the preview resolution relaunched capture")
            if let preview = controller.window {
                try snapshot(preview, at: output.appendingPathComponent("live-preview.png"))
                preview.miniaturize(nil)
                try await Task.sleep(for: .milliseconds(450))
                testedMinimize = preview.isMiniaturized
                if !testedMinimize { preview.orderOut(nil) }
                try await until("Preview continued capturing after the window was hidden") { !controller.hasStream }
                if testedMinimize || preview.isMiniaturized {
                    preview.deminiaturize(nil)
                } else {
                    preview.orderFrontRegardless()
                }
                try await until("Preview did not resume") { controller.hasStream && controller.presentedSize != nil }
                try check(controller.streamStarts == 2, "Showing the preview again did not start a fresh capture stream")
                preview.close()
            } else { throw failure("No native preview window") }
            try await until("Preview continued capturing after close") { !controller.hasStream }
            streamStarts = controller.streamStarts
        } catch {
            testError = error
        }
        model.streamHub.stopAll()
        if testError != nil {
            await model.refresh(startIfNeeded: false)
        }
        for active in model.sessions ?? [] {
            try? await model.close(active)
        }
        if let testError { throw testError }
        try check(model.sessions?.isEmpty == true, "Dashboard still lists removed displays")
        try check(NSWorkspace.shared.frontmostApplication?.processIdentifier != getpid(), "Regression took focus")
        let report: [String: Any] = [
            "passed": true, "previewSamples": samples, "captureStoppedOnHideAndClose": true,
            "nativeMinimizeExercised": testedMinimize, "windowMoveExercised": testedMove,
            "defaultStageAutoStarted": defaultStageAutoStarted,
            "stageSwitchVerified": stageSwitchVerified,
            "dashboardHideStoppedCapture": dashboardHideStoppedCapture,
            "sourceWidth": testSize.width, "sourceHeight": testSize.height,
            "previewWidth": captureSize?.width ?? 0, "previewHeight": captureSize?.height ?? 0,
            "liveConfigurationKeptStream": true, "streamStartsIncludingResume": streamStarts,
            "frontmostBeforeWasTest": focusedBefore == getpid(), "frontmostAfterWasTest": false,
        ]
        try JSONSerialization.data(withJSONObject: report, options: [.prettyPrinted, .sortedKeys])
            .write(to: output.appendingPathComponent("native-ui.json"), options: .atomic)
    }

    private static func stageStateDescription(_ model: Dashboard) -> String {
        guard let selected = model.selectedSession else {
            return "selected=nil sessions=\(model.sessions?.count ?? -1) activeStreams=\(model.activeStreamCount)"
        }
        let streamInfo = model.streamHub.existingStream(for: selected.id)?.stateDescription ?? "no stream"
        return "selected=\(selected.name)(\(selected.size.label)) activeStreams=\(model.activeStreamCount) \(streamInfo)"
    }

    private static func screen(_ id: CGDirectDisplayID) async throws -> NSScreen {
        var result: NSScreen?
        try await until("AppKit did not discover the virtual screen") {
            result = NSScreen.screens.first {
                ($0.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber)?.uint32Value == id
            }
            return result != nil
        }
        guard let result else { throw failure("Virtual screen disconnected") }
        return result
    }

    private static func position(_ window: NSWindow, on screen: NSScreen) {
        let area = screen.visibleFrame
        window.setFrameOrigin(NSPoint(x: area.midX - window.frame.width / 2, y: area.midY - window.frame.height / 2))
    }

    private static func snapshot(_ window: NSWindow, at url: URL) throws {
        guard let view = window.contentView?.superview else { throw failure("Window has no content view") }
        view.layoutSubtreeIfNeeded()
        guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
            throw failure("Could not allocate the native window snapshot")
        }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        guard let png = bitmap.representation(using: .png, properties: [:]) else {
            throw failure("Could not encode the native window snapshot")
        }
        try png.write(to: url, options: .atomic)
    }

    private static func until(_ message: String, _ condition: () -> Bool) async throws {
        for _ in 0..<85 {
            if condition() { return }
            try await Task.sleep(for: .milliseconds(60))
        }
        throw failure(message)
    }

    private static func check(_ condition: Bool, _ message: String) throws {
        if !condition { throw failure(message) }
    }

    private static func cpuUsage() -> (seconds: Double, peakRSSBytes: Int) {
        var usage = rusage()
        getrusage(RUSAGE_SELF, &usage)
        let seconds = Double(usage.ru_utime.tv_sec) + Double(usage.ru_stime.tv_sec)
        let microseconds = Double(usage.ru_utime.tv_usec) + Double(usage.ru_stime.tv_usec)
        return (seconds + microseconds / 1e6, usage.ru_maxrss)
    }

    private static func failure(_ message: String) -> DisplayFailure { DisplayFailure(.unavailable, message) }
}

private final class FixtureView: NSView {
    private var step = 0
    var progress = 0.0

    func advance() {
        step = (step + 2) % 100
        progress = Double(step) / 100.0
        needsDisplay = true
    }

    override func draw(_ dirtyRect: NSRect) {
        NSColor(srgbRed: 0.055, green: 0.11, blue: 0.15, alpha: 1).setFill()
        bounds.fill()
        let text = NSAttributedString(string: "Browser QA", attributes: [
            .font: NSFont.systemFont(ofSize: 44, weight: .semibold),
            .foregroundColor: NSColor.white,
        ])
        text.draw(at: CGPoint(x: 60, y: bounds.midY + 5))
        NSColor(srgbRed: 0.58, green: 0.94, blue: 0.76, alpha: 1).setFill()
        NSBezierPath(roundedRect: NSRect(x: 60, y: bounds.midY - 42, width: max(10, (bounds.width - 120) * progress),
                                       height: 7), xRadius: 3.5, yRadius: 3.5).fill()
    }
}
#endif
