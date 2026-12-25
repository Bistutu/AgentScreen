import Foundation

@MainActor
public final class DisplayRegistry {
    public nonisolated static let maximumDisplays = 6
    public nonisolated static let maximumTTL = 86_400

    private struct Entry {
        let id: UUID
        let name: String
        let lowercasedName: String
        let size: PixelSize
        let connection: any DisplayConnection
        let createdAt: Date
        let backendKind: BackendKind
        var expiresAt: Date?
        var expirationGeneration: UInt64

        @MainActor func makeSession(now: Date) -> DisplaySession {
            let bounds = connection.bounds
            let visible = connection.visibleBounds
            let state: DisplayState
            if bounds == nil {
                state = .offline
            } else if let expiresAt, expiresAt.timeIntervalSince(now) <= 60 {
                state = .expiring
            } else {
                state = .online
            }
            return DisplaySession(
                id: id,
                name: name,
                displayID: connection.displayID,
                size: size,
                bounds: bounds,
                visibleBounds: visible,
                expiresAt: expiresAt,
                state: state,
                scaleFactor: connection.scaleFactor,
                createdAt: createdAt,
                backend: backendKind
            )
        }
    }

    private struct ExpirationNode {
        let deadline: Date
        let id: UUID
        let generation: UInt64
    }

    private struct ExpirationMinHeap {
        private var nodes: [ExpirationNode] = []

        var isEmpty: Bool { nodes.isEmpty }
        var peek: ExpirationNode? { nodes.first }

        mutating func push(_ node: ExpirationNode) {
            nodes.append(node)
            siftUp(from: nodes.count - 1)
        }

        @discardableResult
        mutating func pop() -> ExpirationNode? {
            guard !nodes.isEmpty else { return nil }
            if nodes.count == 1 { return nodes.removeLast() }
            let root = nodes[0]
            nodes[0] = nodes.removeLast()
            siftDown(from: 0)
            return root
        }

        mutating func removeAll() {
            nodes.removeAll(keepingCapacity: false)
        }

        private mutating func siftUp(from index: Int) {
            var child = index
            while child > 0 {
                let parent = (child - 1) / 2
                guard nodes[child].deadline < nodes[parent].deadline else { break }
                nodes.swapAt(child, parent)
                child = parent
            }
        }

        private mutating func siftDown(from index: Int) {
            var parent = index
            let count = nodes.count
            while true {
                let left = parent * 2 + 1
                let right = left + 1
                var smallest = parent
                if left < count && nodes[left].deadline < nodes[smallest].deadline {
                    smallest = left
                }
                if right < count && nodes[right].deadline < nodes[smallest].deadline {
                    smallest = right
                }
                guard smallest != parent else { break }
                nodes.swapAt(parent, smallest)
                parent = smallest
            }
        }
    }

    private let backend: any DisplayBackend
    private let nowProvider: @MainActor () -> Date
    public let capacity: Int

    private var entries: [Entry] = []
    private var idToIndex: [UUID: Int] = [:]
    private var nameToID: [String: UUID] = [:]
    private var pendingNames: Set<String> = []
    private var expirationHeap = ExpirationMinHeap()
    private var earliestDeadlineTimestamp: TimeInterval = .infinity
    private var generationCounter: UInt64 = 0

    /// Cached immutable snapshot for O(1) steady-state `list()` reads when all connections cache geometry.
    private var cachedSnapshot: [DisplaySession] = []
    private var snapshotDirty = true
    private var uncachedConnectionCount = 0

    public private(set) var revision: UInt64 = 0
    private var subscribers: [UUID: AsyncStream<DisplayEvent>.Continuation] = [:]

    public init(
        backend: any DisplayBackend,
        clock: any DisplayClock = SystemDisplayClock(),
        capacity: Int = DisplayRegistry.maximumDisplays
    ) {
        self.backend = backend
        self.nowProvider = { clock.now }
        self.capacity = max(1, capacity)
    }

    public init(
        backend: any DisplayBackend,
        now: @escaping @MainActor () -> Date,
        capacity: Int = DisplayRegistry.maximumDisplays
    ) {
        self.backend = backend
        self.nowProvider = now
        self.capacity = max(1, capacity)
    }

    public var isEmpty: Bool { entries.isEmpty && pendingNames.isEmpty }
    public var count: Int { entries.count }

    /// O(1) lookup of the earliest active expiration date.
    public var nextExpiration: Date? {
        earliestDeadlineTimestamp.isFinite ? Date(timeIntervalSince1970: earliestDeadlineTimestamp) : nil
    }

    public func subscribe() -> AsyncStream<DisplayEvent> {
        let token = UUID()
        let initialSessions = list()
        let currentRevision = revision
        return AsyncStream { continuation in
            subscribers[token] = continuation
            continuation.yield(DisplayEvent(
                revision: currentRevision,
                kind: .snapshot,
                sessions: initialSessions
            ))
            continuation.onTermination = { [weak self] _ in
                Task { @MainActor [weak self] in
                    self?.subscribers.removeValue(forKey: token)
                }
            }
        }
    }

    public func list() -> [DisplaySession] {
        expireIfNeeded()
        if !snapshotDirty && uncachedConnectionCount == 0 {
            return cachedSnapshot
        }
        return rebuildSnapshot()
    }

    public func create(
        name input: String?,
        size: PixelSize,
        ttl: Int?,
        hiDPI: Bool = false
    ) async throws -> DisplaySession {
        try size.validate()
        try Self.validateTTL(ttl)
        expireIfNeeded()
        guard entries.count + pendingNames.count < capacity else {
            throw DisplayFailure(
                .capacity,
                "Close a display before creating another (limit: \(capacity)).",
                recoverySuggestion: "Close an unused display first."
            )
        }

        let name: String
        if let input {
            name = try Self.validatedName(input)
        } else {
            name = nextDefaultName()
        }
        let key = name.lowercased()
        guard nameToID[key] == nil, !pendingNames.contains(key) else {
            throw DisplayFailure(.nameInUse, "A display named “\(name)” already exists.")
        }

        pendingNames.insert(key)
        defer { pendingNames.remove(key) }

        let connection = try await backend.connect(name: name, size: size, hiDPI: hiDPI)
        if Task.isCancelled {
            connection.disconnect()
            throw CancellationError()
        }

        let id = UUID()
        let rawNow = nowProvider()
        let createdAt = Date(timeIntervalSince1970: floor(rawNow.timeIntervalSince1970))
        let expiresAt = expiration(ttl, from: rawNow)
        generationCounter &+= 1
        let gen = generationCounter

        let entry = Entry(
            id: id,
            name: name,
            lowercasedName: key,
            size: size,
            connection: connection,
            createdAt: createdAt,
            backendKind: backend.kind,
            expiresAt: expiresAt,
            expirationGeneration: gen
        )

        let index = entries.count
        entries.append(entry)
        idToIndex[id] = index
        nameToID[key] = id
        if !connection.cachesGeometry {
            uncachedConnectionCount += 1
        }
        if let expiresAt {
            expirationHeap.push(ExpirationNode(deadline: expiresAt, id: id, generation: gen))
            refreshEarliestDeadline()
        }

        connection.onStateChange = { [weak self] _ in
            self?.handleConnectionStateChange(id: id)
        }

        let session = entry.makeSession(now: createdAt)
        markDirtyAndEmit(kind: .created, affectedID: id)
        return session
    }

    public func session(id: UUID) throws -> DisplaySession {
        expireIfNeeded()
        if !snapshotDirty && uncachedConnectionCount == 0 {
            let count = cachedSnapshot.count
            if count <= 12 {
                for i in 0..<count {
                    if cachedSnapshot[i].id == id {
                        return cachedSnapshot[i]
                    }
                }
                throw DisplayFailure(.notFound, "This display session has ended.")
            }
            guard let index = idToIndex[id], index < count else {
                throw DisplayFailure(.notFound, "This display session has ended.")
            }
            return cachedSnapshot[index]
        }
        guard let index = idToIndex[id] else {
            throw DisplayFailure(.notFound, "This display session has ended.")
        }
        return entries[index].makeSession(now: nowProvider())
    }

    public func renew(id: UUID, ttl: Int?) throws -> DisplaySession {
        try Self.validateTTL(ttl)
        expireIfNeeded()
        guard let index = idToIndex[id] else {
            throw DisplayFailure(.notFound, "This display session has ended.")
        }
        let now = nowProvider()
        let newExpiry = expiration(ttl, from: now)
        generationCounter &+= 1
        let gen = generationCounter
        entries[index].expiresAt = newExpiry
        entries[index].expirationGeneration = gen
        if let newExpiry {
            expirationHeap.push(ExpirationNode(deadline: newExpiry, id: id, generation: gen))
        }
        refreshEarliestDeadline()
        let session = entries[index].makeSession(now: now)
        markDirtyAndEmit(kind: .updated, affectedID: id)
        return session
    }

    @discardableResult
    public func close(id: UUID) throws -> DisplaySession {
        expireIfNeeded()
        guard let index = idToIndex[id] else {
            throw DisplayFailure(.notFound, "This display session has ended.")
        }
        let removed = removeEntry(at: index)
        refreshEarliestDeadline()
        let session = removed.makeSession(now: nowProvider())
        removed.connection.onStateChange = nil
        removed.connection.disconnect()
        markDirtyAndEmit(kind: .removed, affectedID: id)
        return session
    }

    @discardableResult
    public func closeAll() -> [DisplaySession] {
        expireIfNeeded()
        guard !entries.isEmpty else { return [] }
        let now = nowProvider()
        let closed = entries.map { $0.makeSession(now: now) }
        for entry in entries {
            entry.connection.onStateChange = nil
            entry.connection.disconnect()
        }
        entries.removeAll(keepingCapacity: false)
        idToIndex.removeAll(keepingCapacity: false)
        nameToID.removeAll(keepingCapacity: false)
        expirationHeap.removeAll()
        earliestDeadlineTimestamp = .infinity
        uncachedConnectionCount = 0
        markDirtyAndEmit(kind: .removed, affectedID: nil)
        return closed
    }

    @discardableResult
    public func expire() -> [DisplaySession] {
        guard !expirationHeap.isEmpty else { return [] }
        let now = nowProvider()
        var expiredSessions: [DisplaySession] = []

        while let head = expirationHeap.peek {
            guard let index = idToIndex[head.id],
                  entries[index].expirationGeneration == head.generation else {
                // Stale heap entry (renewed or already closed).
                expirationHeap.pop()
                continue
            }
            guard head.deadline <= now else { break }
            expirationHeap.pop()
            let removed = removeEntry(at: index)
            expiredSessions.append(removed.makeSession(now: now))
            removed.connection.onStateChange = nil
            removed.connection.disconnect()
        }

        refreshEarliestDeadline()
        if !expiredSessions.isEmpty {
            markDirtyAndEmit(kind: .expired, affectedID: expiredSessions.count == 1 ? expiredSessions[0].id : nil)
        }
        return expiredSessions
    }

    /// Invalidates cached bounds across all active connections (e.g., on display reconfiguration).
    public func invalidateTopology() {
        guard !entries.isEmpty else { return }
        for entry in entries {
            entry.connection.invalidateGeometry()
        }
        markDirtyAndEmit(kind: .updated, affectedID: nil)
    }

    public func notifyStopping() {
        revision &+= 1
        let event = DisplayEvent(revision: revision, kind: .stopping, sessions: list())
        for continuation in subscribers.values {
            continuation.yield(event)
            continuation.finish()
        }
        subscribers.removeAll()
    }

    // MARK: - Private Helpers

    @inline(__always)
    private func expireIfNeeded() {
        guard earliestDeadlineTimestamp.isFinite else { return }
        if nowProvider().timeIntervalSince1970 >= earliestDeadlineTimestamp {
            _ = expire()
        }
    }

    private func refreshEarliestDeadline() {
        pruneStaleHeapHeads()
        earliestDeadlineTimestamp = expirationHeap.peek?.deadline.timeIntervalSince1970 ?? .infinity
    }

    private func pruneStaleHeapHeads() {
        while let head = expirationHeap.peek {
            if let index = idToIndex[head.id],
               entries[index].expirationGeneration == head.generation,
               entries[index].expiresAt != nil {
                break
            }
            expirationHeap.pop()
        }
    }

    private func removeEntry(at index: Int) -> Entry {
        let removed = entries[index]
        idToIndex.removeValue(forKey: removed.id)
        nameToID.removeValue(forKey: removed.lowercasedName)
        if !removed.connection.cachesGeometry {
            uncachedConnectionCount = max(0, uncachedConnectionCount - 1)
        }
        // Preserve insertion order for UI stability; shift indices only after removed slot.
        entries.remove(at: index)
        if index < entries.count {
            for i in index..<entries.count {
                idToIndex[entries[i].id] = i
            }
        }
        return removed
    }

    private func nextDefaultName() -> String {
        var number = 1
        while true {
            let candidate = "AgentScreen \(number)"
            let key = candidate.lowercased()
            if nameToID[key] == nil && !pendingNames.contains(key) {
                return candidate
            }
            number += 1
        }
    }

    private func handleConnectionStateChange(id: UUID) {
        guard let index = idToIndex[id] else { return }
        entries[index].connection.invalidateGeometry()
        markDirtyAndEmit(kind: .updated, affectedID: id)
    }

    private func rebuildSnapshot() -> [DisplaySession] {
        let now = nowProvider()
        var list: [DisplaySession] = []
        list.reserveCapacity(entries.count)
        for entry in entries {
            list.append(entry.makeSession(now: now))
        }
        cachedSnapshot = list
        snapshotDirty = false
        return list
    }

    private func markDirtyAndEmit(kind: DisplayEvent.Kind, affectedID: UUID?) {
        snapshotDirty = true
        revision &+= 1
        if !subscribers.isEmpty {
            let snapshot = rebuildSnapshot()
            let event = DisplayEvent(
                revision: revision,
                kind: kind,
                sessions: snapshot,
                affectedID: affectedID
            )
            for continuation in subscribers.values {
                continuation.yield(event)
            }
        }
    }

    private func expiration(_ ttl: Int?, from reference: Date) -> Date? {
        ttl.map { reference.addingTimeInterval(TimeInterval($0)) }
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
