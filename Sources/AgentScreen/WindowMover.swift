import AppKit
import ApplicationServices
import CoreGraphics
import DisplayCore
import Foundation

enum WindowMover {
    private static let workerQueue = DispatchQueue(
        label: "dev.agentscreen.window-mover",
        qos: .userInitiated,
        attributes: .concurrent
    )
    private static let pidLocks = PIDLockTable()

    static func moveAsync(pid: Int32, index: Int?, title: String?, destination: DisplayRect) async throws {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            workerQueue.async {
                do {
                    try pidLocks.withLock(for: pid) {
                        try move(pid: pid, index: index, title: title, destination: destination)
                    }
                    continuation.resume()
                } catch {
                    continuation.resume(throwing: error)
                }
            }
        }
    }

    static func move(pid: Int32, index: Int?, title: String?, destination: DisplayRect) throws {
        guard pid > 0, NSRunningApplication(processIdentifier: pid) != nil else {
            throw DisplayFailure(.invalidInput, "Supply the PID of a running GUI application.")
        }
        guard AXIsProcessTrusted() else {
            throw DisplayFailure(.accessibilityPermission, "Allow AgentScreen in Accessibility to move app windows.")
        }

        let area = CGRect(x: destination.x, y: destination.y, width: destination.width, height: destination.height)
        if let cgWindows = cgLayerZeroWindows(for: pid) {
            if cgWindows.isEmpty {
                throw DisplayFailure(.windowUnavailable, "The application has no accessible windows.")
            }
            // Idempotent fast path: single visible layer-0 window already inside destination.
            if index == nil && title == nil && cgWindows.count == 1
                && cgWindows[0].onscreen && area.insetBy(dx: -2, dy: -2).contains(cgWindows[0].bounds) {
                return
            }
            // Fast oversize rejection when Screen Recording allows kCGWindowName inspection.
            if let title, cgWindows.allSatisfy({ $0.name != nil }) {
                let named = cgWindows.filter { $0.name == title }
                if named.count == 1 && (named[0].bounds.width > area.width || named[0].bounds.height > area.height) {
                    throw DisplayFailure(.windowUnavailable, "Resize the app window to fit before moving it.")
                }
            }
        }

        let app = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(app, 0.5)
        var windows: CFTypeRef?
        guard AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &windows) == .success,
              let candidates = windows as? [AXUIElement], !candidates.isEmpty else {
            throw DisplayFailure(.windowUnavailable, "The application has no accessible windows.")
        }
        let window: AXUIElement
        if let title {
            let clock = ContinuousClock()
            let deadline = clock.now + .seconds(2)
            var matched: AXUIElement?
            for candidate in candidates {
                if clock.now >= deadline {
                    throw DisplayFailure(.windowUnavailable, "Timed out scanning the application's windows.")
                }
                var value: CFTypeRef?
                if AXUIElementCopyAttributeValue(candidate, kAXTitleAttribute as CFString, &value) == .success,
                   (value as? String) == title {
                    if matched != nil {
                        throw DisplayFailure(.windowUnavailable, "Expected one window with the exact title “\(title)”.")
                    }
                    matched = candidate
                }
            }
            guard let matched else {
                throw DisplayFailure(.windowUnavailable, "Expected one window with the exact title “\(title)”.")
            }
            window = matched
        } else if let index, candidates.indices.contains(index) {
            window = candidates[index]
        } else if index == nil && candidates.count == 1 {
            window = candidates[0]
        } else {
            throw DisplayFailure(.windowUnavailable, "This app has \(candidates.count) windows. Select a zero-based window index or an exact title.")
        }

        AXUIElementSetMessagingTimeout(app, 1)
        let size = try windowSize(window)
        guard size.width <= CGFloat(destination.width) && size.height <= CGFloat(destination.height) else {
            throw DisplayFailure(.windowUnavailable, "Resize the app window to fit before moving it.")
        }

        var previous = try windowPosition(window)
        let tolerance = area.insetBy(dx: -2, dy: -2)
        if tolerance.contains(CGRect(origin: previous, size: size)) {
            return
        }
        var point = CGPoint(
            x: CGFloat(destination.x) + (CGFloat(destination.width) - size.width) / 2,
            y: CGFloat(destination.y) + (CGFloat(destination.height) - size.height) / 2
        )
        guard let position = AXValueCreate(.cgPoint, &point),
              AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, position) == .success else {
            throw DisplayFailure(.windowUnavailable, "The app refused to move the selected window.")
        }

        // Briefly poll so animated moves (e.g. Chromium/Electron) do not trigger false rollbacks.
        var landed = false
        for attempt in 0..<5 {
            if let actual = try? windowPosition(window), tolerance.contains(CGRect(origin: actual, size: size)) {
                landed = true
                break
            }
            if attempt < 4 { Thread.sleep(forTimeInterval: 0.03) }
        }
        guard landed else {
            if let original = AXValueCreate(.cgPoint, &previous) {
                AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, original)
            }
            throw DisplayFailure(.windowUnavailable, "The app could not position the window inside the virtual display.")
        }
    }

    private struct CGWindowEntry {
        let bounds: CGRect
        let onscreen: Bool
        let name: String?
    }

    private static func cgLayerZeroWindows(for pid: Int32) -> [CGWindowEntry]? {
        guard let rawList = CGWindowListCopyWindowInfo([.optionAll, .excludeDesktopElements], kCGNullWindowID)
                as? [[String: Any]] else {
            return nil
        }
        var result: [CGWindowEntry] = []
        for info in rawList {
            guard let owner = (info[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value, owner == pid,
                  let layer = (info[kCGWindowLayer as String] as? NSNumber)?.intValue, layer == 0,
                  let boundsDict = info[kCGWindowBounds as String] as? NSDictionary,
                  let bounds = CGRect(dictionaryRepresentation: boundsDict as CFDictionary),
                  bounds.width > 2, bounds.height > 2 else {
                continue
            }
            let onscreen = (info[kCGWindowIsOnscreen as String] as? NSNumber)?.boolValue ?? false
            let name = info[kCGWindowName as String] as? String
            result.append(CGWindowEntry(bounds: bounds, onscreen: onscreen, name: name))
        }
        return result
    }

    private static func windowPosition(_ window: AXUIElement) throws -> CGPoint {
        let value = try attribute(kAXPositionAttribute, of: window)
        var result = CGPoint.zero
        guard AXValueGetValue(value, .cgPoint, &result) else {
            throw DisplayFailure(.windowUnavailable, "The window did not report its position.")
        }
        return result
    }

    private static func windowSize(_ window: AXUIElement) throws -> CGSize {
        let value = try attribute(kAXSizeAttribute, of: window)
        var result = CGSize.zero
        guard AXValueGetValue(value, .cgSize, &result), result.width > 0, result.height > 0 else {
            throw DisplayFailure(.windowUnavailable, "The window did not report its dimensions.")
        }
        return result
    }

    private static func attribute(_ name: String, of window: AXUIElement) throws -> AXValue {
        var value: CFTypeRef?
        guard AXUIElementCopyAttributeValue(window, name as CFString, &value) == .success,
              let value, CFGetTypeID(value) == AXValueGetTypeID() else {
            throw DisplayFailure(.windowUnavailable, "The selected window is minimized or does not expose its frame.")
        }
        return unsafeDowncast(value as AnyObject, to: AXValue.self)
    }

    private final class PIDLockTable: @unchecked Sendable {
        private let guardLock = NSLock()
        private var entries: [Int32: (lock: NSLock, count: Int)] = [:]

        func withLock<T>(for pid: Int32, _ body: () throws -> T) rethrows -> T {
            let pidLock: NSLock = guardLock.withLock {
                var entry = entries[pid] ?? (lock: NSLock(), count: 0)
                entry.count += 1
                entries[pid] = entry
                return entry.lock
            }
            pidLock.lock()
            defer {
                pidLock.unlock()
                guardLock.withLock {
                    guard var entry = entries[pid] else { return }
                    entry.count -= 1
                    if entry.count == 0 {
                        entries.removeValue(forKey: pid)
                    } else {
                        entries[pid] = entry
                    }
                }
            }
            return try body()
        }
    }
}
