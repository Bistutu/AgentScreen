import Foundation

public enum Operation: String, Codable, Sendable {
    case doctor, list, create, close, renew, screenshot, move, stop
}

public struct DisplayRequest: Codable, Sendable {
    public static let supportedProtocol = 1
    public var version = supportedProtocol
    public let operation: Operation
    public var id: UUID?
    public var name: String?
    public var size: PixelSize?
    public var ttl: Int?
    public var pid: Int32?
    public var window: Int?
    public var outputPath: String?

    public init(_ operation: Operation) { self.operation = operation }

    public func sessionID() throws -> UUID {
        guard let id else { throw DisplayFailure(.invalidInput, "Supply the session UUID from list or create.") }
        return id
    }
}

public struct DisplayDoctor: Codable, Sendable {
    public let pid: Int32
    public let virtualDisplayAvailable: Bool
    public let screenRecordingGranted: Bool
    public let accessibilityGranted: Bool

    public init(pid: Int32, virtualDisplayAvailable: Bool, screenRecordingGranted: Bool, accessibilityGranted: Bool) {
        self.pid = pid
        self.virtualDisplayAvailable = virtualDisplayAvailable
        self.screenRecordingGranted = screenRecordingGranted
        self.accessibilityGranted = accessibilityGranted
    }
}

public struct DisplayResponse: Codable, Sendable {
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

    public init(error: DisplayFailure? = nil, sessions: [DisplaySession]? = nil, session: DisplaySession? = nil,
                doctor: DisplayDoctor? = nil, png: Data? = nil, path: String? = nil,
                sha256: String? = nil, width: Int? = nil, height: Int? = nil) {
        self.error = error
        self.sessions = sessions
        self.session = session
        self.doctor = doctor
        self.png = png
        self.path = path
        self.sha256 = sha256
        self.width = width
        self.height = height
    }

    private enum CodingKeys: String, CodingKey {
        case ok, error, sessions, session, doctor, png, path, sha256, width, height
    }

    public init(from decoder: Decoder) throws {
        let box = try decoder.container(keyedBy: CodingKeys.self)
        error = try box.decodeIfPresent(DisplayFailure.self, forKey: .error)
        let declaredOK = try box.decode(Bool.self, forKey: .ok)
        guard declaredOK == (error == nil) else {
            throw DecodingError.dataCorruptedError(forKey: .ok, in: box, debugDescription: "Inconsistent reply status")
        }
        sessions = try box.decodeIfPresent([DisplaySession].self, forKey: .sessions)
        session = try box.decodeIfPresent(DisplaySession.self, forKey: .session)
        doctor = try box.decodeIfPresent(DisplayDoctor.self, forKey: .doctor)
        png = try box.decodeIfPresent(Data.self, forKey: .png)
        path = try box.decodeIfPresent(String.self, forKey: .path)
        sha256 = try box.decodeIfPresent(String.self, forKey: .sha256)
        width = try box.decodeIfPresent(Int.self, forKey: .width)
        height = try box.decodeIfPresent(Int.self, forKey: .height)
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
    }
}

public enum DisplayJSON {
    public static func encode(_ value: some Encodable) throws -> Data {
        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .iso8601
        encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
        return try encoder.encode(value)
    }

    public static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .iso8601
        return try decoder.decode(type, from: data)
    }
}
