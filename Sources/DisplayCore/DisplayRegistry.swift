import Foundation

@MainActor
public protocol DisplayConnection: AnyObject {
    var displayID: UInt32 { get }
    var bounds: DisplayRect? { get }
    var visibleBounds: DisplayRect? { get }
    func disconnect()
}

@MainActor
public protocol DisplayBackend {
    func connect(name: String, size: PixelSize) async throws -> any DisplayConnection
}

@MainActor
public final class DisplayRegistry {
    public nonisolated static let maximumDisplays = 6
    public nonisolated static let maximumTTL = 86400

    private struct Entry {
        let id: UUID
        let name: String
        let size: PixelSize
        let connection: any DisplayConnection
        var expiresAt: Date?

        @MainActor var session: DisplaySession {
            DisplaySession(
                id: id, name: name, displayID: connection.displayID, size: size,
                bounds: connection.bounds, visibleBounds: connection.visibleBounds,
                expiresAt: expiresAt
            )
        }
    }

    private let backend: any DisplayBackend
    private let now: () -> Date
    private var entries: [Entry] = []
    private var pendingNames: Set<String> = []

    public init(backend: any DisplayBackend, now: @escaping () -> Date = Date.init) {
        self.backend = backend
        self.now = now
    }

    public var isEmpty: Bool { entries.isEmpty && pendingNames.isEmpty }
    public var nextExpiration: Date? { entries.compactMap(\.expiresAt).min() }

    public func list() -> [DisplaySession] {
        expire()
        return entries.map(\.session)
    }

    public func create(name input: String?, size: PixelSize, ttl: Int?) async throws -> DisplaySession {
        try size.validate()
        try Self.validateTTL(ttl)
        expire()
        guard entries.count + pendingNames.count < Self.maximumDisplays else {
            throw DisplayFailure(.capacity, "Close a display before creating another (limit: \(Self.maximumDisplays)).")
        }

        let taken = Set(entries.map { $0.name.lowercased() }).union(pendingNames)
        let name = try input.map(Self.validatedName) ??
            (1...Self.maximumDisplays).lazy.map { "AgentScreen \($0)" }.first { !taken.contains($0.lowercased()) }!
        let key = name.lowercased()
        guard !taken.contains(key) else {
            throw DisplayFailure(.nameInUse, "A display named “\(name)” already exists.")
        }
        pendingNames.insert(key)
        defer { pendingNames.remove(key) }

        let connection = try await backend.connect(name: name, size: size)
        if Task.isCancelled {
            connection.disconnect()
            throw CancellationError()
        }
        let entry = Entry(id: UUID(), name: name, size: size, connection: connection, expiresAt: expiration(ttl))
        entries.append(entry)
        return entry.session
    }

    public func session(id: UUID) throws -> DisplaySession {
        entries[try index(of: id)].session
    }

    public func renew(id: UUID, ttl: Int) throws -> DisplaySession {
        try Self.validateTTL(ttl)
        let index = try index(of: id)
        entries[index].expiresAt = expiration(ttl)
        return entries[index].session
    }

    @discardableResult
    public func close(id: UUID) throws -> DisplaySession {
        let entry = entries.remove(at: try index(of: id))
        let session = entry.session
        entry.connection.disconnect()
        return session
    }

    public func expire() {
        let time = now()
        entries.removeAll { entry in
            guard let expiration = entry.expiresAt, expiration <= time else { return false }
            entry.connection.disconnect()
            return true
        }
    }

    private func index(of id: UUID) throws -> Int {
        expire()
        guard let index = entries.firstIndex(where: { $0.id == id }) else {
            throw DisplayFailure(.notFound, "This display session has ended.")
        }
        return index
    }

    private func expiration(_ ttl: Int?) -> Date? {
        ttl.map { now().addingTimeInterval(TimeInterval($0)) }
    }

    private static func validateTTL(_ ttl: Int?) throws {
        if let ttl, !(1...maximumTTL).contains(ttl) {
            throw DisplayFailure(.invalidInput, "A lease must last between 1 and \(maximumTTL) seconds.")
        }
    }

    private static func validatedName(_ input: String) throws -> String {
        let name = input.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty, name.count <= 40, name.utf8.count <= 160,
              name.unicodeScalars.allSatisfy({ !CharacterSet.controlCharacters.contains($0) }) else {
            throw DisplayFailure(.invalidInput, "Use a display name with 1–40 printable characters.")
        }
        return name
    }
}
