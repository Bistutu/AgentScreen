import AppKit
import CoreGraphics
import DisplayCore
import VirtualDisplayBridge

@MainActor
final class MacDisplayBackend: DisplayBackend {
    private var attaching = false

    func connect(name: String, size: PixelSize) async throws -> any DisplayConnection {
        // WindowServer handles one topology change at a time.
        while attaching { try await Task.sleep(for: .milliseconds(40)) }
        attaching = true
        defer { attaching = false }

        let previous = try activeDisplayBounds()
        let display: SFVirtualDisplay
        do {
            display = try SFVirtualDisplay.connect(
                name: name, width: UInt32(size.width), height: UInt32(size.height),
                serial: UInt32.random(in: 1...UInt32(Int32.max))
            )
        } catch {
            throw DisplayFailure(.unavailable, error.localizedDescription)
        }
        let id = display.displayID
        for _ in 0..<75 {
            if matchesMode(id, size: size) { break }
            try await Task.sleep(for: .milliseconds(60))
        }
        guard matchesMode(id, size: size) else {
            guard CGDisplayIsActive(id) == 1 else {
                throw DisplayFailure(.unavailable, "macOS did not bring the \(size.width)×\(size.height) virtual display online.")
            }
            let mode = "\(CGDisplayPixelsWide(id))×\(CGDisplayPixelsHigh(id))"
            throw DisplayFailure(.unavailable, "WindowServer did not activate \(size.width)×\(size.height) (reported \(mode)).")
        }
        if let rightmost = previous.max(by: { $0.maxX < $1.maxX }) {
            try place(display.displayID, beside: rightmost)
        }
        return MacDisplayConnection(display)
    }

    private func matchesMode(_ id: CGDirectDisplayID, size: PixelSize) -> Bool {
        CGDisplayIsActive(id) == 1 && CGDisplayPixelsWide(id) == size.width && CGDisplayPixelsHigh(id) == size.height
    }

    private func activeDisplayBounds() throws -> [CGRect] {
        var ids = [CGDirectDisplayID](repeating: 0, count: 64)
        var count: UInt32 = 0
        guard CGGetActiveDisplayList(UInt32(ids.count), &ids, &count) == .success else {
            throw DisplayFailure(.unavailable, "WindowServer could not enumerate active displays.")
        }
        return ids.prefix(Int(count)).map(CGDisplayBounds)
    }

    private func place(_ id: CGDirectDisplayID, beside neighbor: CGRect) throws {
        var configuration: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&configuration) == .success, let configuration else {
            throw DisplayFailure(.unavailable, "Could not start the virtual display arrangement.")
        }
        let assignment = CGConfigureDisplayOrigin(configuration, id, Int32(neighbor.maxX), Int32(neighbor.minY))
        guard assignment == .success else {
            CGCancelDisplayConfiguration(configuration)
            throw DisplayFailure(.unavailable, "Could not place the virtual display (\(assignment.rawValue)).")
        }
        let committed = CGCompleteDisplayConfiguration(configuration, .forSession)
        guard committed == .success else {
            throw DisplayFailure(.unavailable, "Could not apply the virtual display arrangement (\(committed.rawValue)).")
        }
    }
}

@MainActor
private final class MacDisplayConnection: DisplayConnection {
    private var display: SFVirtualDisplay?
    let displayID: CGDirectDisplayID

    init(_ display: SFVirtualDisplay) {
        self.display = display
        self.displayID = display.displayID
    }

    var bounds: DisplayRect? {
        guard display != nil, CGDisplayIsActive(displayID) == 1 else { return nil }
        return DisplayRect(CGDisplayBounds(displayID))
    }

    var visibleBounds: DisplayRect? {
        guard let bounds else { return nil }
        let screenNumber = NSDeviceDescriptionKey("NSScreenNumber")
        guard let screen = NSScreen.screens.first(where: {
            ($0.deviceDescription[screenNumber] as? NSNumber)?.uint32Value == displayID
        }) else { return nil }
        let usable = screen.visibleFrame
        return DisplayRect(
            x: bounds.x + Int((usable.minX - screen.frame.minX).rounded()),
            y: bounds.y + Int((screen.frame.maxY - usable.maxY).rounded()),
            width: Int(usable.width), height: Int(usable.height)
        )
    }

    func disconnect() {
        display?.disconnect()
        display = nil
    }
}

private extension DisplayRect {
    init(_ rect: CGRect) {
        self.init(x: Int(rect.minX), y: Int(rect.minY), width: Int(rect.width), height: Int(rect.height))
    }
}
