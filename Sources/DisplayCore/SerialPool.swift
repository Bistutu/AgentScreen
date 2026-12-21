import Foundation

public struct SerialPool: Sendable {
    public let capacity: Int
    private var available: [UInt32]
    private var inUse: Set<UInt32> = []

    public init(capacity: Int = DisplayRegistry.maximumDisplays) {
        precondition(capacity > 0 && capacity <= Int(Int32.max))
        self.capacity = capacity
        // Pop from the back so acquisition is LIFO (1, 2, ..., capacity on first pass,
        // reusing the most-recently-released serial first to avoid WindowServer churn).
        self.available = Array((1...UInt32(capacity)).reversed())
    }

    public mutating func acquire() -> UInt32? {
        guard let serial = available.popLast() else { return nil }
        inUse.insert(serial)
        return serial
    }

    public mutating func release(_ serial: UInt32) {
        guard inUse.remove(serial) != nil else { return }
        available.append(serial)
    }

    public var availableCount: Int { available.count }
    public var inUseCount: Int { inUse.count }
}
