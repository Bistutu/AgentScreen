import AppKit
import CoreGraphics
import CoreMedia
import CoreVideo
import CryptoKit
import Darwin
import DisplayCore
import Foundation
import ImageIO
@preconcurrency import ScreenCaptureKit
import UniformTypeIdentifiers
import os

public enum ScreenCapture {
    public static let maxInlinePNGBytes = 32 * 1024 * 1024

    public typealias TempCapture = TempScreenshotFile
    public typealias DataCapture = ScreenshotDataResult

    public static func hasScreenRecordingAccess() -> Bool {
        CGPreflightScreenCaptureAccess()
    }

    public static func invalidateDisplay(_ id: CGDirectDisplayID) {
        DisplayCache.shared.invalidate(id)
    }

    public static func invalidateAll() {
        DisplayCache.shared.invalidateAll()
    }

    public static func source(for id: CGDirectDisplayID) async throws -> SCDisplay {
        DisplayCache.shared.ensureCallbackRegistered()
        let maxAttempts = 6
        for attempt in 0..<maxAttempts {
            try Task.checkCancellation()
            guard CGPreflightScreenCaptureAccess() else {
                DisplayCache.shared.invalidate(id)
                throw DisplayFailure(
                    .recordingPermission,
                    "Allow AgentScreen in Screen & System Audio Recording and restart it.",
                    recoverySuggestion: "Open System Settings > Privacy & Security > Screen & System Audio Recording."
                )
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

    public static func captureTempFile(_ session: DisplaySession, outputPath: String) async throws -> TempCapture {
        try HardwareSafety.assertNotMainDisplay(session.displayID)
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
        let options: [CFString: Any] = [
            kCGImagePropertyPNGDictionary: [
                kCGImagePropertyPNGCompressionFilter: IMAGEIO_PNG_FILTER_SUB
            ]
        ]
        CGImageDestinationAddImage(destination, image, options as CFDictionary)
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

    public static func commitTempFile(_ capture: TempCapture) throws {
        guard rename(capture.tempPath, capture.targetPath) == 0 else {
            let code = errno
            _ = unlink(capture.tempPath)
            throw DisplayFailure(.captureFailed, "Could not save screenshot: \(String(cString: strerror(code))).")
        }
    }

    public static func discardTempFile(_ capture: TempCapture) {
        _ = unlink(capture.tempPath)
    }

    public static func screenshotData(_ session: DisplaySession) async throws -> DataCapture {
        try HardwareSafety.assertNotMainDisplay(session.displayID)
        let image = try await captureCGImage(session)
        let data = try SyntheticFrameGenerator.encodePNG(from: image)
        guard data.count <= maxInlinePNGBytes else {
            throw DisplayFailure(.captureFailed, "Screenshot exceeds the 32 MiB inline limit; pass --output or outputPath to write directly to disk.")
        }
        return DataCapture(
            data: data,
            sha256: SyntheticFrameGenerator.sha256Hex(of: data),
            width: image.width,
            height: image.height
        )
    }

    static func validateOutputPath(_ outputPath: String) throws -> (targetPath: String, parentPath: String) {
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

    private static func sha256File(_ url: URL) throws -> String {
        let handle = try FileHandle(forReadingFrom: url)
        defer { try? handle.close() }
        var hasher = SHA256()
        while let chunk = try handle.read(upToCount: 65_536), !chunk.isEmpty {
            hasher.update(data: chunk)
        }
        return SyntheticFrameGenerator.sha256Hex(hasher.finalize())
    }
}

/// Real macOS `ScreenCaptureKit` capture provider implementing `FrameCaptureProvider`.
public final class MacCaptureProvider: FrameCaptureProvider, @unchecked Sendable {
    public init() {}

    public func screenshot(for session: DisplaySession) async throws -> Data {
        try await ScreenCapture.screenshotData(session).data
    }

    public func screenshotWithMetadata(for session: DisplaySession) async throws -> ScreenshotDataResult {
        try await ScreenCapture.screenshotData(session)
    }

    public func captureTempFile(for session: DisplaySession, outputPath: String) async throws -> TempScreenshotFile {
        try await ScreenCapture.captureTempFile(session, outputPath: outputPath)
    }

    public func commitTempFile(_ capture: TempScreenshotFile) throws {
        try ScreenCapture.commitTempFile(capture)
    }

    public func discardTempFile(_ capture: TempScreenshotFile) {
        ScreenCapture.discardTempFile(capture)
    }

    @MainActor
    public func makeStream(
        for session: DisplaySession,
        profile: PreviewCaptureProfile,
        onFrame: @escaping @Sendable (SendablePixelBuffer) -> Void,
        onFailure: @escaping @Sendable (DisplayFailure) -> Void
    ) throws -> any PreviewFrameStream {
        try HardwareSafety.assertNotMainDisplay(session.displayID)
        return MacPreviewFrameStream(
            displayID: session.displayID,
            profile: profile,
            onFrame: onFrame,
            onFailure: onFailure
        )
    }
}

private final class MacPreviewFrameStream: NSObject, PreviewFrameStream, SCStreamOutput, SCStreamDelegate, @unchecked Sendable {
    private struct StreamState: @unchecked Sendable {
        var profile: PreviewCaptureProfile
        var stream: SCStream?
        var active = false
    }

    private let displayID: CGDirectDisplayID
    private let onFrame: @Sendable (SendablePixelBuffer) -> Void
    private let onFailure: @Sendable (DisplayFailure) -> Void
    private let frameQueue: DispatchQueue
    private let lock: OSAllocatedUnfairLock<StreamState>

    init(
        displayID: CGDirectDisplayID,
        profile: PreviewCaptureProfile,
        onFrame: @escaping @Sendable (SendablePixelBuffer) -> Void,
        onFailure: @escaping @Sendable (DisplayFailure) -> Void
    ) {
        self.displayID = displayID
        self.onFrame = onFrame
        self.onFailure = onFailure
        self.frameQueue = DispatchQueue(label: "dev.agentscreen.preview.frames.\(displayID)", qos: .userInteractive)
        self.lock = OSAllocatedUnfairLock(initialState: StreamState(profile: profile))
        super.init()
    }

    func start() async throws {
        guard CGDisplayIsActive(displayID) == 1 else {
            throw DisplayFailure(.offline, "This virtual display went offline.")
        }
        let source = try await ScreenCapture.source(for: displayID)
        try Task.checkCancellation()

        let profile = lock.withLock { $0.profile }
        let filter = SCContentFilter(display: source, excludingWindows: [])
        let stream = SCStream(filter: filter, configuration: Self.scConfiguration(for: profile), delegate: self)
        try stream.addStreamOutput(self, type: .screen, sampleHandlerQueue: frameQueue)
        lock.withLock { $0.active = true }
        do {
            try await stream.startCapture()
        } catch {
            lock.withLock { $0.active = false }
            ScreenCapture.invalidateDisplay(displayID)
            throw error
        }

        if Task.isCancelled {
            lock.withLock { $0.active = false }
            try? await stream.stopCapture()
            throw CancellationError()
        }
        lock.withLock { state in
            state.stream = stream
        }
    }

    func update(profile: PreviewCaptureProfile) async throws {
        let stream = lock.withLock { state -> SCStream? in
            state.profile = profile
            return state.stream
        }
        guard let stream else {
            throw DisplayFailure(.offline, "Preview stream is not active.")
        }
        try await stream.updateConfiguration(Self.scConfiguration(for: profile))
    }

    func stop() async {
        let stream = lock.withLock { state -> SCStream? in
            state.active = false
            let current = state.stream
            state.stream = nil
            return current
        }
        if let stream {
            try? await stream.stopCapture()
        }
    }

    func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        guard type == .screen,
              let pixels = sampleBuffer.imageBuffer,
              let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false)
                as? [[SCStreamFrameInfo: Any]],
              let status = attachments.first?[.status] as? Int,
              status == SCFrameStatus.complete.rawValue else {
            return
        }
        guard lock.withLock({ $0.active }) else { return }
        onFrame(SendablePixelBuffer(pixels))
    }

    func stream(_ stream: SCStream, didStopWithError error: Error) {
        let shouldReport = lock.withLock { state -> Bool in
            guard state.active else { return false }
            state.active = false
            state.stream = nil
            return true
        }
        if shouldReport {
            ScreenCapture.invalidateDisplay(displayID)
            onFailure(DisplayFailure(.captureFailed, error.localizedDescription, retryable: true))
        }
    }

    private static func scConfiguration(for profile: PreviewCaptureProfile) -> SCStreamConfiguration {
        let settings = SCStreamConfiguration()
        settings.width = profile.width
        settings.height = profile.height
        settings.pixelFormat = kCVPixelFormatType_32BGRA
        settings.colorSpaceName = CGColorSpace.sRGB
        settings.minimumFrameInterval = CMTime(value: 1, timescale: Int32(profile.fps))
        settings.queueDepth = 4
        settings.showsCursor = profile.showsCursor
        return settings
    }
}

private let displayReconfigurationCallback: CGDisplayReconfigurationCallBack = { displayID, _, _ in
    DisplayCache.shared.invalidate(displayID)
}

private final class DisplayCache: @unchecked Sendable {
    private struct CacheState: @unchecked Sendable {
        var displays: [CGDirectDisplayID: SCDisplay] = [:]
        var generation: UInt64 = 0
        var registered = false
    }

    static let shared = DisplayCache()
    private let lock = OSAllocatedUnfairLock<CacheState>(initialState: CacheState())

    func ensureCallbackRegistered() {
        let shouldRegister: Bool = lock.withLock { state in
            if state.registered { return false }
            state.registered = true
            return true
        }
        if shouldRegister {
            _ = CGDisplayRegisterReconfigurationCallback(displayReconfigurationCallback, nil)
        }
    }

    func currentGeneration() -> UInt64 {
        lock.withLock { $0.generation }
    }

    func get(_ id: CGDirectDisplayID) -> SCDisplay? {
        lock.withLock { $0.displays[id] }
    }

    func populate(_ allDisplays: [SCDisplay], expectedGeneration: UInt64) -> Bool {
        var refreshed: [CGDirectDisplayID: SCDisplay] = [:]
        refreshed.reserveCapacity(allDisplays.count)
        for display in allDisplays {
            refreshed[display.displayID] = display
        }
        let frozen = refreshed
        return lock.withLock { state in
            guard state.generation == expectedGeneration else { return false }
            state.displays = frozen
            return true
        }
    }

    func invalidate(_ id: CGDirectDisplayID) {
        lock.withLock { state in
            state.generation &+= 1
            _ = state.displays.removeValue(forKey: id)
        }
    }

    func invalidateAll() {
        lock.withLock { state in
            state.generation &+= 1
            state.displays.removeAll(keepingCapacity: true)
        }
    }
}
