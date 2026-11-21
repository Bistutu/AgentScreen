import Foundation

public struct PixelSize: Codable, Equatable, Hashable, Sendable {
    public let width: Int
    public let height: Int

    public init(width: Int, height: Int) {
        self.width = width
        self.height = height
    }

    public init(parsing text: String) throws {
        let values = text.lowercased().split(separator: "x", omittingEmptySubsequences: false)
        guard values.count == 2, let width = Int(values[0]), let height = Int(values[1]) else {
            throw DisplayFailure(.invalidInput, "Use a resolution like 1920x1080.")
        }
        self.init(width: width, height: height)
        try validate()
    }

    public func validate() throws {
        guard (640...3840).contains(width), (640...3840).contains(height),
              width * height <= 3840 * 2160 else {
            throw DisplayFailure(.invalidInput, "Use 640–3840 pixels per side and at most 8.3 million pixels.")
        }
    }
}

public struct DisplayRect: Codable, Equatable, Sendable {
    public let x: Int
    public let y: Int
    public let width: Int
    public let height: Int

    public init(x: Int, y: Int, width: Int, height: Int) {
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }
}

public struct DisplaySession: Codable, Equatable, Sendable, Identifiable {
    public let id: UUID
    public let name: String
    public let displayID: UInt32
    public let size: PixelSize
    public let bounds: DisplayRect?
    public let visibleBounds: DisplayRect?
    public let expiresAt: Date?
    public var online: Bool { bounds != nil }
}

public struct DisplayFailure: Error, LocalizedError, Codable, Equatable, Sendable {
    public enum Code: String, Codable, Sendable {
        case invalidInput = "invalid_input"
        case nameInUse = "name_in_use"
        case busy
        case capacity
        case notFound = "not_found"
        case offline
        case unavailable
        case recordingPermission = "recording_permission"
        case accessibilityPermission = "accessibility_permission"
        case windowUnavailable = "window_unavailable"
        case captureFailed = "capture_failed"
        case transport
    }

    public let code: Code
    public let message: String

    public init(_ code: Code, _ message: String) {
        self.code = code
        self.message = message
    }

    public var errorDescription: String? { message }
}
