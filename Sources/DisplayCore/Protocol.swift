import Foundation

public enum Operation: String, Codable, Hashable, Sendable {
    case doctor
    case list
    case create
    case close
    case closeAll = "close_all"
    case renew
    case screenshot
    case move
    case stop
    case subscribe
}

public struct DisplayRequest: Codable, Equatable, Sendable {
    public static let supportedProtocol = 1

    public var version: Int = supportedProtocol
    public let operation: Operation
    public var id: UUID?
    public var name: String?
    public var size: PixelSize?
    public var ttl: Int?
    public var pid: Int32?
    public var window: Int?
    public var outputPath: String?
    public var hiDPI: Bool?
    public var persist: Bool?
    public var fitIfNeeded: Bool?
    public var force: Bool?

    public init(_ operation: Operation) {
        self.operation = operation
    }

    public func sessionID() throws -> UUID {
        guard let id else {
            throw DisplayFailure(.invalidInput, "Supply the session UUID from list or create.")
        }
        return id
    }
}

public struct DisplayDoctor: Codable, Equatable, Hashable, Sendable {
    public let pid: Int32
    public let virtualDisplayAvailable: Bool
    public let screenRecordingGranted: Bool
    public let accessibilityGranted: Bool
    public let backend: BackendKind?
    public let version: String?
    public let screenRecordingStatus: PermissionStatus?
    public let accessibilityStatus: PermissionStatus?
    public let activeDisplayCount: Int?

    public init(
        pid: Int32,
        virtualDisplayAvailable: Bool,
        screenRecordingGranted: Bool,
        accessibilityGranted: Bool,
        backend: BackendKind? = nil,
        version: String? = nil,
        screenRecordingStatus: PermissionStatus? = nil,
        accessibilityStatus: PermissionStatus? = nil,
        activeDisplayCount: Int? = nil
    ) {
        self.pid = pid
        self.virtualDisplayAvailable = virtualDisplayAvailable
        self.screenRecordingGranted = screenRecordingGranted
        self.accessibilityGranted = accessibilityGranted
        self.backend = backend
        self.version = version
        self.screenRecordingStatus = screenRecordingStatus
        self.accessibilityStatus = accessibilityStatus
        self.activeDisplayCount = activeDisplayCount
    }

    public var resolvedBackend: BackendKind { backend ?? .macos }

    public var resolvedScreenRecording: PermissionStatus {
        screenRecordingStatus ?? (screenRecordingGranted ? .granted : .denied)
    }

    public var resolvedAccessibility: PermissionStatus {
        accessibilityStatus ?? (accessibilityGranted ? .granted : .denied)
    }
}

public struct DisplayEvent: Codable, Equatable, Sendable {
    public enum Kind: String, Codable, Hashable, Sendable {
        case snapshot
        case created
        case updated
        case removed
        case expired
        case stopping
    }

    public let revision: UInt64
    public let kind: Kind
    public let sessions: [DisplaySession]
    public let affectedID: UUID?
    public let doctor: DisplayDoctor?

    public init(
        revision: UInt64,
        kind: Kind,
        sessions: [DisplaySession],
        affectedID: UUID? = nil,
        doctor: DisplayDoctor? = nil
    ) {
        self.revision = revision
        self.kind = kind
        self.sessions = sessions
        self.affectedID = affectedID
        self.doctor = doctor
    }
}

public struct DisplayResponse: Codable, Equatable, Sendable {
    public var ok: Bool { error == nil }
    public var error: DisplayFailure?
    public var sessions: [DisplaySession]?
    public var session: DisplaySession?
    public var doctor: DisplayDoctor?
    public var png: Data?
    public var path: String?
    public var sha256: String?
    public var width: Int?
    public var height: Int?
    public var revision: UInt64?
    public var event: DisplayEvent?

    public init(
        error: DisplayFailure? = nil,
        sessions: [DisplaySession]? = nil,
        session: DisplaySession? = nil,
        doctor: DisplayDoctor? = nil,
        png: Data? = nil,
        path: String? = nil,
        sha256: String? = nil,
        width: Int? = nil,
        height: Int? = nil,
        revision: UInt64? = nil,
        event: DisplayEvent? = nil
    ) {
        self.error = error
        self.sessions = sessions
        self.session = session
        self.doctor = doctor
        self.png = png
        self.path = path
        self.sha256 = sha256
        self.width = width
        self.height = height
        self.revision = revision
        self.event = event
    }

    private enum CodingKeys: String, CodingKey {
        case ok, error, sessions, session, doctor, png, path, sha256, width, height, revision, event
    }

    public init(from decoder: Decoder) throws {
        let box = try decoder.container(keyedBy: CodingKeys.self)
        error = try box.decodeIfPresent(DisplayFailure.self, forKey: .error)
        let declaredOK = try box.decode(Bool.self, forKey: .ok)
        guard declaredOK == (error == nil) else {
            throw DecodingError.dataCorruptedError(
                forKey: .ok, in: box, debugDescription: "Inconsistent reply status"
            )
        }
        sessions = try box.decodeIfPresent([DisplaySession].self, forKey: .sessions)
        session = try box.decodeIfPresent(DisplaySession.self, forKey: .session)
        doctor = try box.decodeIfPresent(DisplayDoctor.self, forKey: .doctor)
        png = try box.decodeIfPresent(Data.self, forKey: .png)
        path = try box.decodeIfPresent(String.self, forKey: .path)
        sha256 = try box.decodeIfPresent(String.self, forKey: .sha256)
        width = try box.decodeIfPresent(Int.self, forKey: .width)
        height = try box.decodeIfPresent(Int.self, forKey: .height)
        revision = try box.decodeIfPresent(UInt64.self, forKey: .revision)
        event = try box.decodeIfPresent(DisplayEvent.self, forKey: .event)
    }

    public func encode(to encoder: Encoder) throws {
        var box = encoder.container(keyedBy: CodingKeys.self)
        try box.encode(ok, forKey: .ok)
        try box.encodeIfPresent(error, forKey: .error)
        try box.encodeIfPresent(sessions, forKey: .sessions)
        try box.encodeIfPresent(session, forKey: .session)
        try box.encodeIfPresent(doctor, forKey: .doctor)
        try box.encodeIfPresent(png, forKey: .png)
        try box.encodeIfPresent(path, forKey: .path)
        try box.encodeIfPresent(sha256, forKey: .sha256)
        try box.encodeIfPresent(width, forKey: .width)
        try box.encodeIfPresent(height, forKey: .height)
        try box.encodeIfPresent(revision, forKey: .revision)
        try box.encodeIfPresent(event, forKey: .event)
    }
}

public enum DisplayJSON {
    /// Fast RFC3339/ISO8601 UTC date formatting without allocating `ISO8601DateFormatter`.
    public static func formatISO8601(_ date: Date) -> String {
        let unixSeconds = Int64(floor(date.timeIntervalSince1970))
        let days = unixSeconds >= 0 ? (unixSeconds / 86_400) : ((unixSeconds - 86_399) / 86_400)
        var secOfDay = unixSeconds - days * 86_400
        if secOfDay < 0 { secOfDay += 86_400 }

        // Howard Hinnant civil-from-days algorithm (exact UTC proleptic Gregorian).
        let z = days + 719_468
        let era = (z >= 0 ? z : z - 146_096) / 146_097
        let doe = z - era * 146_097
        let yoe = (doe - doe / 1460 + doe / 36524 - doe / 146_096) / 365
        let y = yoe + era * 400
        let doy = doe - (365 * yoe + yoe / 4 - yoe / 100)
        let mp = (5 * doy + 2) / 153
        let day = doy - (153 * mp + 2) / 5 + 1
        let month = mp + (mp < 10 ? 3 : -9)
        let year = y + (month <= 2 ? 1 : 0)

        let hour = secOfDay / 3600
        let minute = (secOfDay % 3600) / 60
        let second = secOfDay % 60

        var buffer = [UInt8](repeating: 0, count: 20)
        @inline(__always) func write2(_ offset: Int, _ val: Int64) {
            buffer[offset] = UInt8(0x30 + (val / 10) % 10)
            buffer[offset + 1] = UInt8(0x30 + val % 10)
        }
        @inline(__always) func write4(_ offset: Int, _ val: Int64) {
            buffer[offset] = UInt8(0x30 + (val / 1000) % 10)
            buffer[offset + 1] = UInt8(0x30 + (val / 100) % 10)
            buffer[offset + 2] = UInt8(0x30 + (val / 10) % 10)
            buffer[offset + 3] = UInt8(0x30 + val % 10)
        }
        write4(0, year)
        buffer[4] = 0x2D // '-'
        write2(5, month)
        buffer[7] = 0x2D // '-'
        write2(8, day)
        buffer[10] = 0x54 // 'T'
        write2(11, hour)
        buffer[13] = 0x3A // ':'
        write2(14, minute)
        buffer[16] = 0x3A // ':'
        write2(17, second)
        buffer[19] = 0x5A // 'Z'
        return String(decoding: buffer, as: UTF8.self)
    }

    /// Fast RFC3339/ISO8601 UTC date parser avoiding `ISO8601DateFormatter` overhead.
    public static func parseISO8601(_ string: String) -> Date? {
        let bytes = Array(string.utf8)
        guard bytes.count >= 20,
              bytes[4] == 0x2D, bytes[7] == 0x2D,
              (bytes[10] == 0x54 || bytes[10] == 0x74),
              bytes[13] == 0x3A, bytes[16] == 0x3A else {
            return nil
        }
        @inline(__always) func digits(_ start: Int, _ len: Int) -> Int64? {
            var val: Int64 = 0
            for i in start..<(start + len) {
                let b = bytes[i]
                guard b >= 0x30 && b <= 0x39 else { return nil }
                val = val * 10 + Int64(b - 0x30)
            }
            return val
        }
        guard let year = digits(0, 4),
              let month = digits(5, 2), (1...12).contains(month),
              let day = digits(8, 2), (1...31).contains(day),
              let hour = digits(11, 2), (0...23).contains(hour),
              let minute = digits(14, 2), (0...59).contains(minute),
              let second = digits(17, 2), (0...60).contains(second) else {
            return nil
        }
        var idx = 19
        var fractional = 0.0
        if idx < bytes.count && bytes[idx] == 0x2E { // '.'
            idx += 1
            var scale = 0.1
            while idx < bytes.count, bytes[idx] >= 0x30, bytes[idx] <= 0x39 {
                fractional += Double(bytes[idx] - 0x30) * scale
                scale *= 0.1
                idx += 1
            }
        }
        var tzOffset: Int64 = 0
        if idx < bytes.count && (bytes[idx] == 0x5A || bytes[idx] == 0x7A) {
            idx += 1
        } else if idx + 6 <= bytes.count && (bytes[idx] == 0x2B || bytes[idx] == 0x2D) && bytes[idx + 3] == 0x3A {
            let sign: Int64 = bytes[idx] == 0x2B ? 1 : -1
            guard let tzH = digits(idx + 1, 2), let tzM = digits(idx + 4, 2) else { return nil }
            tzOffset = sign * (tzH * 3600 + tzM * 60)
            idx += 6
        } else {
            return nil
        }
        guard idx == bytes.count else { return nil }

        // Howard Hinnant days-from-civil algorithm.
        let y = year - (month <= 2 ? 1 : 0)
        let era = (y >= 0 ? y : y - 399) / 400
        let yoe = y - era * 400
        let doy = (153 * (month + (month > 2 ? -3 : 9)) + 2) / 5 + day - 1
        let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy
        let days = era * 146_097 + doe - 719_468
        let totalSeconds = days * 86_400 + hour * 3600 + minute * 60 + second - tzOffset
        return Date(timeIntervalSince1970: Double(totalSeconds) + fractional)
    }

    public static func encode(_ value: some Encodable) throws -> Data {
        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .custom { date, enc in
            var container = enc.singleValueContainer()
            try container.encode(formatISO8601(date))
        }
        encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
        return try encoder.encode(value)
    }

    public static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .custom { dec in
            let container = try dec.singleValueContainer()
            let str = try container.decode(String.self)
            guard let date = parseISO8601(str) else {
                throw DecodingError.dataCorruptedError(
                    in: container, debugDescription: "Invalid ISO8601 date: \(str)"
                )
            }
            return date
        }
        return try decoder.decode(type, from: data)
    }
}
