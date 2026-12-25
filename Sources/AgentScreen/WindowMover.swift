import AppKit
import ApplicationServices
import CoreGraphics
import DisplayCore
import Foundation
import os

/// Off-MainActor macOS Accessibility window manager combining:
/// - per-PID serialization (`PIDLockTable`) so concurrent moves to the same app never race
/// - `CGWindowList` fast-path idempotent skip & oversize early rejection
/// - batched `AXUIElementCopyMultipleAttributeValues` (4 attributes in 1 Mach IPC)
/// - optional resize-to-fit (`fitIfNeeded` / `--fit`)
/// - animated settle polling (5 x 30ms) + two-pass cross-DPI placement & rollback.
public final class MacWindowManager: WindowManaging, @unchecked Sendable {
    private static let workerQueue = DispatchQueue(
        label: "dev.agentscreen.window-mover",
        qos: .userInitiated,
        attributes: .concurrent
    )
    private static let pidLocks = PIDLockTable()

    private struct SendableAXElement: @unchecked Sendable {
        let raw: AXUIElement
    }

    private struct CachedApp: Sendable {
        let element: SendableAXElement
        let expiresAt: ContinuousClock.Instant
    }

    private let appCache = OSAllocatedUnfairLock<[Int32: CachedApp]>(initialState: [:])

    public init() {}

    public func listWindows(pid: Int32) async throws -> [WindowInfo] {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<[WindowInfo], Error>) in
            Self.workerQueue.async { [self] in
                do {
                    let result = try Self.pidLocks.withLock(for: pid) {
                        let app = try validatedAXApp(pid: pid)
                        let candidates = try axWindows(for: app)
                        return candidates.enumerated().map { idx, win in
                            let attrs = batchedAttributes(of: win)
                            let frame = DisplayRect(
                                x: Int(attrs.position?.x ?? 0),
                                y: Int(attrs.position?.y ?? 0),
                                width: Int(attrs.size?.width ?? 0),
                                height: Int(attrs.size?.height ?? 0)
                            )
                            return WindowInfo(
                                id: idx,
                                pid: pid,
                                title: attrs.title ?? "",
                                frame: frame,
                                minimized: attrs.minimized
                            )
                        }
                    }
                    continuation.resume(returning: result)
                } catch {
                    continuation.resume(throwing: error)
                }
            }
        }
    }

    public func move(
        pid: Int32,
        index: Int?,
        title: String?,
        destination: DisplayRect,
        fitIfNeeded: Bool = false
    ) async throws {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            Self.workerQueue.async { [self] in
                do {
                    try Self.pidLocks.withLock(for: pid) {
                        try moveSync(
                            pid: pid,
                            index: index,
                            title: title,
                            destination: destination,
                            fitIfNeeded: fitIfNeeded
                        )
                    }
                    continuation.resume()
                } catch {
                    continuation.resume(throwing: error)
                }
            }
        }
    }

    private func moveSync(
        pid: Int32,
        index: Int?,
        title: String?,
        destination: DisplayRect,
        fitIfNeeded: Bool
    ) throws {
        guard pid > 0, NSRunningApplication(processIdentifier: pid) != nil else {
            throw DisplayFailure(.invalidInput, "Supply the PID of a running GUI application.")
        }
        guard AXIsProcessTrusted() else {
            throw DisplayFailure(
                .accessibilityPermission,
                "Allow AgentScreen in Accessibility to move app windows.",
                recoverySuggestion: "Open System Settings > Privacy & Security > Accessibility."
            )
        }

        let area = CGRect(x: destination.x, y: destination.y, width: destination.width, height: destination.height)
        if let cgWindows = Self.cgLayerZeroWindows(for: pid) {
            if cgWindows.isEmpty {
                throw DisplayFailure(.windowUnavailable, "The application has no accessible windows.")
            }
            // Idempotent fast path: single visible layer-0 window already inside destination.
            if index == nil && title == nil && cgWindows.count == 1
                && cgWindows[0].onscreen && area.insetBy(dx: -2, dy: -2).contains(cgWindows[0].bounds) {
                return
            }
            // Fast oversize rejection when Screen Recording allows kCGWindowName inspection.
            if !fitIfNeeded, let title, cgWindows.allSatisfy({ $0.name != nil }) {
                let named = cgWindows.filter { $0.name == title }
                if named.count == 1 && (named[0].bounds.width > area.width || named[0].bounds.height > area.height) {
                    throw DisplayFailure(
                        .windowUnavailable,
                        "Resize the app window to fit before moving it.",
                        recoverySuggestion: "Pass --fit to automatically resize the window to fit the virtual display."
                    )
                }
            }
        }

        let app = try validatedAXApp(pid: pid)
        let candidates = try axWindows(for: app)

        let selected: (element: AXUIElement, attrs: BatchedAXAttributes)
        if let title {
            let clock = ContinuousClock()
            let deadline = clock.now + .seconds(2)
            var matched: (AXUIElement, BatchedAXAttributes)?
            for candidate in candidates {
                if clock.now >= deadline {
                    throw DisplayFailure(.windowUnavailable, "Timed out scanning the application's windows.")
                }
                let attrs = batchedAttributes(of: candidate)
                if attrs.title == title {
                    if matched != nil {
                        throw DisplayFailure(.windowUnavailable, "Expected one window with the exact title “\(title)”.")
                    }
                    matched = (candidate, attrs)
                }
            }
            guard let matched else {
                throw DisplayFailure(.windowUnavailable, "Expected one window with the exact title “\(title)”.")
            }
            selected = matched
        } else if let index, candidates.indices.contains(index) {
            let candidate = candidates[index]
            selected = (candidate, batchedAttributes(of: candidate))
        } else if index == nil && candidates.count == 1 {
            let candidate = candidates[0]
            selected = (candidate, batchedAttributes(of: candidate))
        } else {
            throw DisplayFailure(
                .windowUnavailable,
                "This app has \(candidates.count) windows. Select a zero-based window index or an exact title."
            )
        }

        AXUIElementSetMessagingTimeout(app, 1)
        let window = selected.element
        guard let previousPos = selected.attrs.position,
              let previousSize = selected.attrs.size,
              previousSize.width > 0, previousSize.height > 0 else {
            throw DisplayFailure(.windowUnavailable, "The selected window is minimized or does not expose its frame.")
        }

        var targetSize = previousSize
        let needsResize = targetSize.width > CGFloat(destination.width) || targetSize.height > CGFloat(destination.height)
        if needsResize {
            guard fitIfNeeded else {
                throw DisplayFailure(
                    .windowUnavailable,
                    "Resize the app window to fit before moving it.",
                    recoverySuggestion: "Pass --fit to automatically resize the window to fit the virtual display."
                )
            }
            targetSize = CGSize(
                width: min(targetSize.width, CGFloat(destination.width)),
                height: min(targetSize.height, CGFloat(destination.height))
            )
            var sz = targetSize
            if let axSize = AXValueCreate(.cgSize, &sz) {
                _ = AXUIElementSetAttributeValue(window, kAXSizeAttribute as CFString, axSize)
            }
        }

        let tolerance = area.insetBy(dx: -2, dy: -2)
        if !needsResize && tolerance.contains(CGRect(origin: previousPos, size: previousSize)) {
            return
        }

        let centered = CGPoint(
            x: CGFloat(destination.x) + (CGFloat(destination.width) - targetSize.width) / 2,
            y: CGFloat(destination.y) + (CGFloat(destination.height) - targetSize.height) / 2
        )
        var point = centered
        guard let position = AXValueCreate(.cgPoint, &point),
              AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, position) == .success else {
            throw DisplayFailure(.windowUnavailable, "The app refused to move the selected window.")
        }

        // Briefly poll so animated moves (e.g. Chromium/Electron) settle without false rollbacks,
        // with a second cross-DPI pass halfway through if needed.
        var landed = false
        for attempt in 0..<5 {
            let verified = batchedAttributes(of: window)
            if let actual = verified.position,
               let actualSize = verified.size,
               tolerance.contains(CGRect(origin: actual, size: actualSize)) {
                landed = true
                break
            }
            if attempt == 2 {
                var retryPoint = centered
                if let retryPos = AXValueCreate(.cgPoint, &retryPoint) {
                    _ = AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, retryPos)
                }
                if needsResize {
                    var retrySize = targetSize
                    if let retrySizeVal = AXValueCreate(.cgSize, &retrySize) {
                        _ = AXUIElementSetAttributeValue(window, kAXSizeAttribute as CFString, retrySizeVal)
                    }
                }
            }
            if attempt < 4 { Thread.sleep(forTimeInterval: 0.03) }
        }
        guard landed else {
            var restorePos = previousPos
            if let originalPos = AXValueCreate(.cgPoint, &restorePos) {
                _ = AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, originalPos)
            }
            if needsResize {
                var restoreSize = previousSize
                if let originalSize = AXValueCreate(.cgSize, &restoreSize) {
                    _ = AXUIElementSetAttributeValue(window, kAXSizeAttribute as CFString, originalSize)
                }
            }
            throw DisplayFailure(.windowUnavailable, "The app could not position the window inside the virtual display.")
        }
    }

    private func validatedAXApp(pid: Int32) throws -> AXUIElement {
        guard pid > 0, NSRunningApplication(processIdentifier: pid) != nil else {
            throw DisplayFailure(.invalidInput, "Supply the PID of a running GUI application.")
        }
        guard AXIsProcessTrusted() else {
            throw DisplayFailure(
                .accessibilityPermission,
                "Allow AgentScreen in Accessibility to move app windows.",
                recoverySuggestion: "Open System Settings > Privacy & Security > Accessibility."
            )
        }

        let now = ContinuousClock.now
        if let cached = appCache.withLock({ map -> SendableAXElement? in
            guard let entry = map[pid], entry.expiresAt > now else { return nil }
            return entry.element
        }) {
            return cached.raw
        }

        let app = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(app, 0.5)
        let boxed = SendableAXElement(raw: app)
        appCache.withLock { map in
            if map.count > 32 { map.removeAll(keepingCapacity: true) }
            map[pid] = CachedApp(element: boxed, expiresAt: now + .milliseconds(250))
        }
        return app
    }

    private func axWindows(for app: AXUIElement) throws -> [AXUIElement] {
        var windows: CFTypeRef?
        guard AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &windows) == .success,
              let candidates = windows as? [AXUIElement], !candidates.isEmpty else {
            throw DisplayFailure(.windowUnavailable, "The application has no accessible windows.")
        }
        return candidates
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

    private struct BatchedAXAttributes {
        var title: String?
        var position: CGPoint?
        var size: CGSize?
        var minimized: Bool = false
    }

    private func batchedAttributes(of window: AXUIElement) -> BatchedAXAttributes {
        let names = [
            kAXTitleAttribute as CFString,
            kAXPositionAttribute as CFString,
            kAXSizeAttribute as CFString,
            kAXMinimizedAttribute as CFString,
        ] as CFArray

        var valuesRef: CFArray?
        var out = BatchedAXAttributes()
        let status = AXUIElementCopyMultipleAttributeValues(
            window,
            names,
            AXCopyMultipleAttributeOptions(rawValue: 0),
            &valuesRef
        )
        guard status == .success, let arr = valuesRef as? [AnyObject], arr.count == 4 else {
            return out
        }

        if let titleStr = arr[0] as? String {
            out.title = titleStr
        }
        if CFGetTypeID(arr[1]) == AXValueGetTypeID() {
            let axVal = unsafeDowncast(arr[1], to: AXValue.self)
            var pt = CGPoint.zero
            if AXValueGetValue(axVal, .cgPoint, &pt) {
                out.position = pt
            }
        }
        if CFGetTypeID(arr[2]) == AXValueGetTypeID() {
            let axVal = unsafeDowncast(arr[2], to: AXValue.self)
            var sz = CGSize.zero
            if AXValueGetValue(axVal, .cgSize, &sz) {
                out.size = sz
            }
        }
        if let minimizedNum = arr[3] as? NSNumber {
            out.minimized = minimizedNum.boolValue
        }
        return out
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

/// Backward-compatible static entry points delegating to `MacWindowManager`.
public enum WindowMover {
    private static let shared = MacWindowManager()

    public static func moveAsync(
        pid: Int32,
        index: Int?,
        title: String?,
        destination: DisplayRect,
        fitIfNeeded: Bool = false
    ) async throws {
        try await shared.move(
            pid: pid,
            index: index,
            title: title,
            destination: destination,
            fitIfNeeded: fitIfNeeded
        )
    }
}
