import Foundation

public enum BackendKind: String, Codable, Hashable, Sendable {
    case macos
    case mock
}

public enum DisplayState: String, Codable, Hashable, Sendable {
    case creating
    case online
    case offline
    case expiring
    case closing
}

public enum PermissionKind: String, Codable, Hashable, Sendable {
    case screenRecording = "screen_recording"
    case accessibility
}

public enum PermissionStatus: String, Codable, Hashable, Sendable {
    case granted
    case denied
    case needsRestart = "needs_restart"
    case simulated

    public var isAuthorized: Bool {
        self == .granted || self == .simulated
    }
}

public enum DisplayPreset: String, CaseIterable, Codable, Hashable, Sendable, Identifiable {
    case hd720 = "720p"
    case fhd1080 = "1080p"
    case qhd1440 = "1440p"
    case uhd4k = "4k"
    case portrait = "portrait"

    public var id: String { rawValue }

    public var size: PixelSize {
        switch self {
        case .hd720: PixelSize(width: 1280, height: 720)
        case .fhd1080: PixelSize(width: 1920, height: 1080)
        case .qhd1440: PixelSize(width: 2560, height: 1440)
        case .uhd4k: PixelSize(width: 3840, height: 2160)
        case .portrait: PixelSize(width: 1080, height: 1920)
        }
    }

    public var aspectLabel: String {
        switch self {
        case .portrait: "9:16"
        default: "16:9"
        }
    }

    public var shortLabel: String {
        switch self {
        case .hd720: "720p"
        case .fhd1080: "1080p"
        case .qhd1440: "1440p"
        case .uhd4k: "4K"
        case .portrait: "Portrait"
        }
    }

    public static func parse(_ raw: String) -> DisplayPreset? {
        raw.utf8.withContiguousStorageIfAvailable { buf in
            parseUTF8(buf)
        } ?? parseUTF8Slow(raw)
    }

    @inline(__always)
    fileprivate static func parseUTF8(_ buf: UnsafeBufferPointer<UInt8>) -> DisplayPreset? {
        var start = 0
        var end = buf.count
        while start < end && isASCIIWhitespace(buf[start]) { start += 1 }
        while end > start && isASCIIWhitespace(buf[end - 1]) { end -= 1 }
        let len = end - start
        guard len >= 2 && len <= 14 else { return nil }
        @inline(__always) func lower(_ i: Int) -> UInt8 {
            let b = buf[start + i]
            return (b >= 0x41 && b <= 0x5A) ? (b | 0x20) : b
        }
        switch len {
        case 2:
            if lower(0) == 0x68 && lower(1) == 0x64 { return .hd720 } // "hd"
            if lower(0) == 0x34 && lower(1) == 0x6B { return .uhd4k } // "4k"
        case 3:
            if lower(0) == 0x66 && lower(1) == 0x68 && lower(2) == 0x64 { return .fhd1080 } // "fhd"
            if lower(0) == 0x71 && lower(1) == 0x68 && lower(2) == 0x64 { return .qhd1440 } // "qhd"
            if lower(0) == 0x75 && lower(1) == 0x68 && lower(2) == 0x64 { return .uhd4k }   // "uhd"
        case 4:
            if lower(0) == 0x37 && lower(1) == 0x32 && lower(2) == 0x30 && lower(3) == 0x70 { return .hd720 } // "720p"
        case 5:
            if lower(4) == 0x70 {
                if lower(0) == 0x31 && lower(1) == 0x30 && lower(2) == 0x38 && lower(3) == 0x30 { return .fhd1080 } // "1080p"
                if lower(0) == 0x31 && lower(1) == 0x34 && lower(2) == 0x34 && lower(3) == 0x30 { return .qhd1440 } // "1440p"
                if lower(0) == 0x32 && lower(1) == 0x31 && lower(2) == 0x36 && lower(3) == 0x30 { return .uhd4k }   // "2160p"
            }
        case 8:
            if lower(0) == 0x70 && lower(1) == 0x6F && lower(2) == 0x72 && lower(3) == 0x74 &&
               lower(4) == 0x72 && lower(5) == 0x61 && lower(6) == 0x69 && lower(7) == 0x74 {
                return .portrait // "portrait"
            }
        case 14:
            // "1080p-portrait"
            if lower(0) == 0x31 && lower(1) == 0x30 && lower(2) == 0x38 && lower(3) == 0x30 &&
               lower(4) == 0x70 && lower(5) == 0x2D && lower(6) == 0x70 && lower(7) == 0x6F &&
               lower(8) == 0x72 && lower(9) == 0x74 && lower(10) == 0x72 && lower(11) == 0x61 &&
               lower(12) == 0x69 && lower(13) == 0x74 {
                return .portrait
            }
        default:
            break
        }
        return nil
    }

    private static func parseUTF8Slow(_ raw: String) -> DisplayPreset? {
        let bytes = Array(raw.utf8)
        return bytes.withUnsafeBufferPointer { parseUTF8($0) }
    }

    @inline(__always)
    fileprivate static func isASCIIWhitespace(_ b: UInt8) -> Bool {
        b == 0x20 || b == 0x09 || b == 0x0A || b == 0x0D
    }
}

public struct PixelSize: Codable, Equatable, Hashable, Sendable {
    public static let minimumDimension = 640
    public static let maximumDimension = 3840
    public static let maximumPixels = 3840 * 2160

    public let width: Int
    public let height: Int

    public init(width: Int, height: Int) {
        self.width = width
        self.height = height
    }

    public init(preset: DisplayPreset) {
        self = preset.size
    }

    public init(parsing text: String) throws {
        var str = text
        let result: PixelSize? = str.withUTF8 { buf in
            Self.parseUTF8(buf)
        }
        guard let result else {
            throw DisplayFailure(.invalidInput, "Use a resolution like 1920x1080 or a preset (720p, 1080p, 1440p, 4k, portrait).")
        }
        self = result
        try validate()
    }

    @inline(__always)
    private static func parseUTF8(_ buf: UnsafeBufferPointer<UInt8>) -> PixelSize? {
        var i = 0
        var end = buf.count
        while i < end && DisplayPreset.isASCIIWhitespace(buf[i]) { i += 1 }
        while end > i && DisplayPreset.isASCIIWhitespace(buf[end - 1]) { end -= 1 }
        guard i < end else { return nil }

        let first = buf[i]
        if first >= 0x30 && first <= 0x39 {
            var w = 0
            var h = 0
            var wDigits = 0
            var hDigits = 0
            var sep = false
            var cursor = i
            while cursor < end {
                let b = buf[cursor]
                if b >= 0x30 && b <= 0x39 {
                    let digit = Int(b - 0x30)
                    if !sep {
                        if wDigits >= 5 { return nil }
                        w = w * 10 + digit
                        wDigits += 1
                    } else {
                        if hDigits >= 5 { return nil }
                        h = h * 10 + digit
                        hDigits += 1
                    }
                    cursor += 1
                } else if !sep && (b == 0x78 || b == 0x58) { // 'x' or 'X'
                    sep = true
                    cursor += 1
                } else if !sep && b == 0xC3 && cursor + 1 < end && buf[cursor + 1] == 0x97 { // '×'
                    sep = true
                    cursor += 2
                } else if !sep && (b == 0x70 || b == 0x50 || b == 0x6B || b == 0x4B) {
                    // Numeric preset ("720p", "1080p", "1080p-portrait", "1440p", "2160p", "4k")
                    return DisplayPreset.parseUTF8(buf)?.size
                } else {
                    return nil
                }
            }
            guard sep, wDigits > 0, hDigits > 0 else { return nil }
            return PixelSize(width: w, height: h)
        }

        return DisplayPreset.parseUTF8(buf)?.size
    }

    public func validate() throws {
        guard (Self.minimumDimension...Self.maximumDimension).contains(width),
              (Self.minimumDimension...Self.maximumDimension).contains(height),
              width * height <= Self.maximumPixels else {
            throw DisplayFailure(.invalidInput, "Use 640–3840 pixels per side and at most 8.3 million pixels.")
        }
    }

    public var formatted: String { "\(width) × \(height)" }
    public var compactString: String { "\(width)x\(height)" }

    public var preset: DisplayPreset? {
        DisplayPreset.allCases.first { $0.size == self }
    }

    public var swapped: PixelSize {
        PixelSize(width: height, height: width)
    }
}

public struct DisplayRect: Codable, Equatable, Hashable, Sendable {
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

    public var maxX: Int { x + width }
    public var maxY: Int { y + height }

    public func intersects(_ other: DisplayRect) -> Bool {
        x < other.maxX && other.x < maxX && y < other.maxY && other.y < maxY
    }

    public func contains(_ other: DisplayRect, tolerance: Int = 0) -> Bool {
        other.x >= x - tolerance &&
        other.y >= y - tolerance &&
        other.maxX <= maxX + tolerance &&
        other.maxY <= maxY + tolerance
    }
}

public struct DisplaySession: Codable, Equatable, Hashable, Sendable, Identifiable {
    public let id: UUID
    public let name: String
    public let displayID: UInt32
    public let size: PixelSize
    public let bounds: DisplayRect?
    public let visibleBounds: DisplayRect?
    public let expiresAt: Date?
    public let state: DisplayState?
    public let scaleFactor: Int?
    public let createdAt: Date?
    public let backend: BackendKind?

    public var online: Bool { bounds != nil }

    public var resolvedState: DisplayState {
        if let state { return state }
        return online ? .online : .offline
    }

    public var isHiDPI: Bool { (scaleFactor ?? 1) >= 2 }

    public init(
        id: UUID,
        name: String,
        displayID: UInt32,
        size: PixelSize,
        bounds: DisplayRect?,
        visibleBounds: DisplayRect?,
        expiresAt: Date?,
        state: DisplayState? = nil,
        scaleFactor: Int? = nil,
        createdAt: Date? = nil,
        backend: BackendKind? = nil
    ) {
        self.id = id
        self.name = name
        self.displayID = displayID
        self.size = size
        self.bounds = bounds
        self.visibleBounds = visibleBounds
        self.expiresAt = expiresAt
        self.state = state
        self.scaleFactor = scaleFactor
        self.createdAt = createdAt
        self.backend = backend
    }
}

public struct WindowInfo: Codable, Equatable, Hashable, Sendable, Identifiable {
    public let id: Int
    public let pid: Int32
    public let title: String
    public let frame: DisplayRect
    public let minimized: Bool

    public init(id: Int, pid: Int32, title: String, frame: DisplayRect, minimized: Bool = false) {
        self.id = id
        self.pid = pid
        self.title = title
        self.frame = frame
        self.minimized = minimized
    }
}

public struct DisplayFailure: Error, LocalizedError, Codable, Equatable, Hashable, Sendable {
    public enum Code: String, Codable, Hashable, Sendable {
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
        case timeout
        case cancelled
    }

    public let code: Code
    public let message: String
    public let recoverySuggestion: String?
    public let retryable: Bool?

    public init(
        _ code: Code,
        _ message: String,
        recoverySuggestion: String? = nil,
        retryable: Bool? = nil
    ) {
        self.code = code
        self.message = message
        self.recoverySuggestion = recoverySuggestion
        self.retryable = retryable
    }

    public var errorDescription: String? { message }
}
