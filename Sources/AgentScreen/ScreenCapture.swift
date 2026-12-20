import AppKit
import CoreMedia
import DisplayCore
import ImageIO
import ScreenCaptureKit
import UniformTypeIdentifiers

enum ScreenCapture {
    static func source(for id: CGDirectDisplayID) async throws -> SCDisplay {
        guard CGPreflightScreenCaptureAccess() else {
            throw DisplayFailure(.recordingPermission, "Allow AgentScreen in Screen & System Audio Recording and restart it.")
        }
        let sources = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: false)
        guard let source = sources.displays.first(where: { $0.displayID == id }) else {
            throw DisplayFailure(.offline, "ScreenCaptureKit could not see this virtual display.")
        }
        return source
    }

    static func screenshot(_ session: DisplaySession) async throws -> Data {
        let source = try await source(for: session.displayID)
        let filter = SCContentFilter(display: source, excludingWindows: [])
        let settings = SCStreamConfiguration()
        settings.width = CGDisplayPixelsWide(session.displayID)
        settings.height = CGDisplayPixelsHigh(session.displayID)
        settings.showsCursor = false
        guard settings.width > 0, settings.height > 0 else {
            throw DisplayFailure(.offline, "This virtual display went offline.")
        }

        let image = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: settings)
        let png = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(png, UTType.png.identifier as CFString, 1, nil) else {
            throw DisplayFailure(.captureFailed, "Could not initialize PNG encoding.")
        }
        CGImageDestinationAddImage(destination, image, nil)
        guard CGImageDestinationFinalize(destination) else {
            throw DisplayFailure(.captureFailed, "Could not finish encoding the screenshot.")
        }
        return png as Data
    }
}
