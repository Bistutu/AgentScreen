import AppKit
import CoreGraphics
import CoreMedia
import CoreVideo
import CryptoKit
import Darwin
import DisplayCore
import Foundation
import ImageIO
import ScreenCaptureKit
import UniformTypeIdentifiers

enum ScreenCapture {
    static let maxInlinePNGBytes = 32 * 1024 * 1024

    struct TempCapture: Sendable {
        let tempPath: String
        let targetPath: String
        let sha256: String
        let width: Int
        let height: Int
    }

    struct DataCapture: Sendable {
        let data: Data
        let sha256: String
        let width: Int
        let height: Int
    }

    static func hasScreenRecordingAccess() -> Bool {
        CGPreflightScreenCaptureAccess()
    }

    static func invalidateDisplay(_ id: CGDirectDisplayID) {
        DisplayCache.shared.invalidate(id)
    }

    static func source(for id: CGDirectDisplayID) async throws -> SCDisplay {
        DisplayCache.shared.ensureCallbackRegistered()
        let maxAttempts = 6
        for attempt in 0..<maxAttempts {
            try Task.checkCancellation()
            guard CGPreflightScreenCaptureAccess() else {
                DisplayCache.shared.invalidate(id)
                throw DisplayFailure(.recordingPermission, "Allow AgentScreen in Screen & System Audio Recording and restart it.")
            }
            guard CGDisplayIsActive(id) == 1 else {
                DisplayCache.shared.invalidate(id)
                throw DisplayFailure(.offline, "This virtual display went offline.")
            }
            if let cached = DisplayCache.shared.get(id) {
                return cached
            }
            let generation = DisplayCache.shared.currentGeneration()
            let sources = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: false)
            try Task.checkCancellation()
            let stored = DisplayCache.shared.populate(sources.displays, expectedGeneration: generation)
            if let source = sources.displays.first(where: { $0.displayID == id }) {
                if stored {
                    return source
                }
                guard CGDisplayIsActive(id) == 1 else {
                    DisplayCache.shared.invalidate(id)
                    throw DisplayFailure(.offline, "This virtual display went offline.")
                }
                if attempt + 1 < maxAttempts {
                    if let cached = DisplayCache.shared.get(id) {
                        return cached
                    }
                    continue
                }
                return source
            }
            DisplayCache.shared.invalidate(id)
            if attempt + 1 < maxAttempts {
                guard CGDisplayIsActive(id) == 1 else {
                    throw DisplayFailure(.offline, "This virtual display went offline.")
                }
                try await Task.sleep(for: .milliseconds(150))
            }
        }
        DisplayCache.shared.invalidate(id)
        throw DisplayFailure(.offline, "ScreenCaptureKit could not see this virtual display.")
    }

    static func captureTempFile(_ session: DisplaySession, outputPath: String) async throws -> TempCapture {
        let paths = try validateOutputPath(outputPath)
        let image = try await captureCGImage(session)
        let parentPrefix = paths.parentPath == "/" ? "" : paths.parentPath
        var template = Array((parentPrefix + "/.agentscreen-shot-XXXXXX").utf8CString)
        let fd = template.withUnsafeMutableBufferPointer { buffer -> Int32 in
            guard let base = buffer.baseAddress else { return -1 }
            return mkstemp(base)
        }
        guard fd >= 0 else {
            throw DisplayFailure(.captureFailed, "Could not create temporary screenshot file: \(String(cString: strerror(errno))).")
        }
        Darwin.close(fd)
        let tempPath = template.withUnsafeBufferPointer { buffer in
            String(cString: buffer.baseAddress!)
        }
        var succeeded = false
        defer { if !succeeded { _ = unlink(tempPath) } }

        let tempURL = URL(fileURLWithPath: tempPath)
        guard let destination = CGImageDestinationCreateWithURL(tempURL as CFURL, UTType.png.identifier as CFString, 1, nil) else {
            throw DisplayFailure(.captureFailed, "Could not initialize PNG encoding.")
        }
        CGImageDestinationAddImage(destination, image, nil)
        guard CGImageDestinationFinalize(destination) else {
            throw DisplayFailure(.captureFailed, "Could not finish encoding the screenshot.")
        }
        _ = chmod(tempPath, 0o600)
        let digest = try sha256File(tempURL)
        succeeded = true
        return TempCapture(
            tempPath: tempPath,
            targetPath: paths.targetPath,
            sha256: digest,
            width: image.width,
            height: image.height
        )
    }

    static func commitTempFile(_ capture: TempCapture) throws {
        guard rename(capture.tempPath, capture.targetPath) == 0 else {
            let code = errno
            _ = unlink(capture.tempPath)
            throw DisplayFailure(.captureFailed, "Could not save screenshot: \(String(cString: strerror(code))).")
        }
    }

    static func discardTempFile(_ capture: TempCapture) {
        _ = unlink(capture.tempPath)
    }

    static func screenshotData(_ session: DisplaySession) async throws -> DataCapture {
        let image = try await captureCGImage(session)
        let png = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(png, UTType.png.identifier as CFString, 1, nil) else {
            throw DisplayFailure(.captureFailed, "Could not initialize PNG encoding.")
        }
        CGImageDestinationAddImage(destination, image, nil)
        guard CGImageDestinationFinalize(destination) else {
            throw DisplayFailure(.captureFailed, "Could not finish encoding the screenshot.")
        }
        let data = png as Data
        guard data.count <= maxInlinePNGBytes else {
            throw DisplayFailure(.captureFailed, "Screenshot exceeds the 32 MiB inline limit; pass --output or outputPath to write directly to disk.")
        }
        return DataCapture(data: data, sha256: sha256Hex(SHA256.hash(data: data)), width: image.width, height: image.height)
    }

    private static func captureCGImage(_ session: DisplaySession) async throws -> CGImage {
        let source = try await source(for: session.displayID)
        let filter = SCContentFilter(display: source, excludingWindows: [])
        let settings = SCStreamConfiguration()
        settings.width = CGDisplayPixelsWide(session.displayID)
        settings.height = CGDisplayPixelsHigh(session.displayID)
        settings.showsCursor = false
        settings.pixelFormat = kCVPixelFormatType_32BGRA
        settings.colorSpaceName = CGColorSpace.sRGB
        guard settings.width > 0, settings.height > 0 else {
            DisplayCache.shared.invalidate(session.displayID)
            throw DisplayFailure(.offline, "This virtual display went offline.")
        }
        do {
            return try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: settings)
        } catch {
            DisplayCache.shared.invalidate(session.displayID)
            throw error
        }
    }

    private static func validateOutputPath(_ outputPath: String) throws -> (targetPath: String, parentPath: String) {
        guard !outputPath.isEmpty, outputPath.hasPrefix("/"), !outputPath.contains("\0") else {
            throw DisplayFailure(.invalidInput, "Supply an absolute screenshot output path.")
        }
        let url = URL(fileURLWithPath: outputPath).standardizedFileURL
        var targetIsDir: ObjCBool = false
        if FileManager.default.fileExists(atPath: url.path, isDirectory: &targetIsDir), targetIsDir.boolValue {
            throw DisplayFailure(.invalidInput, "The screenshot output path is a directory.")
        }
        let parent = url.deletingLastPathComponent()
        var parentIsDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: parent.path, isDirectory: &parentIsDir), parentIsDir.boolValue else {
            throw DisplayFailure(.invalidInput, "The screenshot output directory does not exist.")
        }
        return (url.path, parent.path)
    }

    private static func sha256File(_ url: URL) throws -> String {
        let handle = try FileHandle(forReadingFrom: url)
        defer { try? handle.close() }
        var hasher = SHA256()
        while let chunk = try handle.read(upToCount: 65_536), !chunk.isEmpty {
            hasher.update(data: chunk)
        }
        return sha256Hex(hasher.finalize())
    }

    private static func sha256Hex(_ digest: SHA256.Digest) -> String {
        let digits = Array("0123456789abcdef".utf8)
        var bytes: [UInt8] = []
        bytes.reserveCapacity(64)
        for byte in digest {
            bytes.append(digits[Int(byte >> 4)])
            bytes.append(digits[Int(byte & 0x0f)])
        }
        return String(decoding: bytes, as: UTF8.self)
    }
}

private let displayReconfigurationCallback: CGDisplayReconfigurationCallBack = { displayID, _, _ in
    DisplayCache.shared.invalidate(displayID)
}

private final class DisplayCache: @unchecked Sendable {
    static let shared = DisplayCache()
    private let lock = NSLock()
    private var displays: [CGDirectDisplayID: SCDisplay] = [:]
    private var generation: UInt64 = 0
    private var registered = false

    func ensureCallbackRegistered() {
        let shouldRegister: Bool = lock.withLock {
            if registered { return false }
            registered = true
            return true
        }
        if shouldRegister {
            _ = CGDisplayRegisterReconfigurationCallback(displayReconfigurationCallback, nil)
        }
    }

    func currentGeneration() -> UInt64 {
        lock.withLock { generation }
    }

    func get(_ id: CGDirectDisplayID) -> SCDisplay? {
        lock.withLock { displays[id] }
    }

    func populate(_ allDisplays: [SCDisplay], expectedGeneration: UInt64) -> Bool {
        lock.withLock {
            guard generation == expectedGeneration else { return false }
            var refreshed: [CGDirectDisplayID: SCDisplay] = [:]
            refreshed.reserveCapacity(allDisplays.count)
            for display in allDisplays {
                refreshed[display.displayID] = display
            }
            displays = refreshed
            return true
        }
    }

    func invalidate(_ id: CGDirectDisplayID) {
        lock.withLock {
            generation &+= 1
            _ = displays.removeValue(forKey: id)
        }
    }
}
