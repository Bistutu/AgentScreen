import AppKit
import ApplicationServices
import CoreGraphics
import Darwin
import DisplayCore
import Foundation

struct MovableWindow: Identifiable, Equatable, Sendable {
    let id: String
    let pid: Int32
    let appName: String
    let bundleIdentifier: String?
    let title: String?
    let axIndex: Int?
    let bounds: DisplayRect

    func fits(in destination: DisplayRect) -> Bool {
        bounds.width <= destination.width && bounds.height <= destination.height
    }

    func isInside(_ displayBounds: DisplayRect) -> Bool {
        guard displayBounds.width > 0, displayBounds.height > 0 else { return false }
        let centerX = Double(bounds.x) + Double(bounds.width) / 2.0
        let centerY = Double(bounds.y) + Double(bounds.height) / 2.0
        let minX = Double(displayBounds.x)
        let maxX = Double(displayBounds.x + displayBounds.width)
        let minY = Double(displayBounds.y)
        let maxY = Double(displayBounds.y + displayBounds.height)
        return centerX >= minX && centerX < maxX && centerY >= minY && centerY < maxY
    }
}

enum SystemPermissions {
    @MainActor
    static func openScreenRecordingSettings() {
        guard let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture") else {
            return
        }
        NSWorkspace.shared.open(url)
    }

    @MainActor
    static func openAccessibilitySettings() {
        guard let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility") else {
            return
        }
        NSWorkspace.shared.open(url)
    }

    @MainActor
    static func requestScreenRecording() {
        _ = CGRequestScreenCaptureAccess()
    }

    @MainActor
    static func requestAccessibilityPrompt() {
        let options = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary
        _ = AXIsProcessTrustedWithOptions(options)
    }

    static var screenRecordingGranted: Bool {
        CGPreflightScreenCaptureAccess()
    }

    static var accessibilityGranted: Bool {
        AXIsProcessTrusted()
    }
}

enum WindowInventory {
    static func listMovableWindows(excludingPID: Int32 = getpid()) -> [MovableWindow] {
        var regularApps: [Int32: AppMeta] = [:]
        for app in NSWorkspace.shared.runningApplications {
            let pid = app.processIdentifier
            guard app.activationPolicy == .regular,
                  !app.isTerminated,
                  pid > 0,
                  pid != excludingPID else {
                continue
            }
            let rawName = app.localizedName?.trimmingCharacters(in: .whitespacesAndNewlines)
            let name = (rawName?.isEmpty == false ? rawName! : nil)
                ?? app.bundleIdentifier
                ?? "PID \(pid)"
            regularApps[pid] = AppMeta(name: name, bundleID: app.bundleIdentifier)
        }

        guard !regularApps.isEmpty,
              let rawList = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID)
                as? [[String: Any]] else {
            return []
        }

        var entriesByPID: [Int32: [CGWindowCandidate]] = [:]
        var ordinal = 0
        for info in rawList {
            guard let pid = (info[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value,
                  regularApps[pid] != nil,
                  let layer = (info[kCGWindowLayer as String] as? NSNumber)?.intValue,
                  layer == 0,
                  let boundsDict = info[kCGWindowBounds as String] as? NSDictionary,
                  let rect = CGRect(dictionaryRepresentation: boundsDict as CFDictionary),
                  rect.width > 40,
                  rect.height > 40 else {
                continue
            }
            let alpha = (info[kCGWindowAlpha as String] as? NSNumber)?.doubleValue ?? 1.0
            guard alpha > 0.01 else { continue }

            let windowNumber = (info[kCGWindowNumber as String] as? NSNumber)?.intValue
            let rawTitle = info[kCGWindowName as String] as? String
            let title = (rawTitle?.isEmpty == false) ? rawTitle : nil
            let candidate = CGWindowCandidate(
                ordinal: ordinal,
                windowNumber: windowNumber,
                title: title,
                rect: rect,
                bounds: DisplayRect(
                    x: Int(rect.minX.rounded()),
                    y: Int(rect.minY.rounded()),
                    width: Int(rect.width.rounded()),
                    height: Int(rect.height.rounded())
                )
            )
            ordinal += 1
            entriesByPID[pid, default: []].append(candidate)
        }

        let canInspectAX = AXIsProcessTrusted()
        let clock = ContinuousClock()
        let axDeadline = clock.now + .milliseconds(450)

        var result: [MovableWindow] = []
        for (pid, candidates) in entriesByPID {
            guard let app = regularApps[pid] else { continue }
            let axWindows: [AXWindowCandidate]
            if canInspectAX, clock.now < axDeadline {
                axWindows = queryAXWindows(for: pid)
            } else {
                axWindows = []
            }
            let matched = match(cgCandidates: candidates, with: axWindows)
            for (candidate, axMatch) in matched {
                let resolvedTitle = axMatch?.title ?? candidate.title
                let axIndex = axMatch?.index
                let stableKey = candidate.windowNumber ?? axIndex ?? candidate.ordinal
                let id = "\(pid)-\(stableKey)-\(resolvedTitle ?? "")"
                result.append(
                    MovableWindow(
                        id: id,
                        pid: pid,
                        appName: app.name,
                        bundleIdentifier: app.bundleID,
                        title: resolvedTitle,
                        axIndex: axIndex,
                        bounds: candidate.bounds
                    )
                )
            }
        }

        result.sort { lhs, rhs in
            let appOrder = lhs.appName.localizedCaseInsensitiveCompare(rhs.appName)
            if appOrder != .orderedSame {
                return appOrder == .orderedAscending
            }
            let leftTitle = lhs.title ?? ""
            let rightTitle = rhs.title ?? ""
            let titleOrder = leftTitle.localizedCaseInsensitiveCompare(rightTitle)
            if titleOrder != .orderedSame {
                return titleOrder == .orderedAscending
            }
            if lhs.pid != rhs.pid {
                return lhs.pid < rhs.pid
            }
            return lhs.id < rhs.id
        }

        return result
    }

    static func windows(on session: DisplaySession, from allWindows: [MovableWindow]) -> [MovableWindow] {
        guard let bounds = session.bounds else { return [] }
        return allWindows.filter { $0.isInside(bounds) }
    }

    private struct AppMeta {
        let name: String
        let bundleID: String?
    }

    private struct CGWindowCandidate {
        let ordinal: Int
        let windowNumber: Int?
        let title: String?
        let rect: CGRect
        let bounds: DisplayRect
    }

    private struct AXWindowCandidate {
        let index: Int
        let title: String?
        let rect: CGRect?
    }

    private static func queryAXWindows(for pid: Int32) -> [AXWindowCandidate] {
        let app = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(app, 0.15)
        var value: CFTypeRef?
        guard AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &value) == .success,
              let elements = value as? [AXUIElement],
              !elements.isEmpty else {
            return []
        }

        var result: [AXWindowCandidate] = []
        result.reserveCapacity(elements.count)
        for (index, element) in elements.enumerated() {
            var minimizedRef: CFTypeRef?
            if AXUIElementCopyAttributeValue(element, kAXMinimizedAttribute as CFString, &minimizedRef) == .success,
               (minimizedRef as? NSNumber)?.boolValue == true {
                continue
            }
            var titleRef: CFTypeRef?
            let rawTitle: String? = AXUIElementCopyAttributeValue(element, kAXTitleAttribute as CFString, &titleRef) == .success
                ? (titleRef as? String)
                : nil
            let title = (rawTitle?.isEmpty == false) ? rawTitle : nil
            let rect = axFrame(of: element)
            result.append(AXWindowCandidate(index: index, title: title, rect: rect))
        }
        return result
    }

    private static func match(
        cgCandidates: [CGWindowCandidate],
        with axCandidates: [AXWindowCandidate]
    ) -> [(CGWindowCandidate, AXWindowCandidate?)] {
        guard !axCandidates.isEmpty else {
            return cgCandidates.map { ($0, nil) }
        }

        var assignments: [Int: AXWindowCandidate] = [:]
        var usedAXIndices = Set<Int>()

        // Pass 1: match by CG/AX frame geometry (preferring matching title when frames overlap).
        for (cgIdx, cg) in cgCandidates.enumerated() {
            var bestAX: AXWindowCandidate?
            var bestScore = CGFloat.greatestFiniteMagnitude
            for ax in axCandidates where !usedAXIndices.contains(ax.index) {
                guard let axRect = ax.rect else { continue }
                let dx = abs(cg.rect.minX - axRect.minX)
                let dy = abs(cg.rect.minY - axRect.minY)
                let dw = abs(cg.rect.width - axRect.width)
                let dh = abs(cg.rect.height - axRect.height)
                guard dx <= 6, dy <= 6, dw <= 6, dh <= 6 else { continue }
                var score = dx + dy + dw + dh
                if let cgTitle = cg.title, let axTitle = ax.title, cgTitle == axTitle {
                    score -= 100
                }
                if score < bestScore {
                    bestScore = score
                    bestAX = ax
                }
            }
            if let bestAX {
                assignments[cgIdx] = bestAX
                usedAXIndices.insert(bestAX.index)
            }
        }

        // Pass 2: exact title fallback for remaining windows.
        for (cgIdx, cg) in cgCandidates.enumerated() where assignments[cgIdx] == nil {
            guard let cgTitle = cg.title else { continue }
            if let ax = axCandidates.first(where: { !usedAXIndices.contains($0.index) && $0.title == cgTitle }) {
                assignments[cgIdx] = ax
                usedAXIndices.insert(ax.index)
            }
        }

        // Pass 3: single-remaining-window fallback.
        let unmatchedCG = cgCandidates.indices.filter { assignments[$0] == nil }
        let unmatchedAX = axCandidates.filter { !usedAXIndices.contains($0.index) }
        if unmatchedCG.count == 1, unmatchedAX.count == 1 {
            assignments[unmatchedCG[0]] = unmatchedAX[0]
        }

        return cgCandidates.enumerated().map { (idx, candidate) in
            (candidate, assignments[idx])
        }
    }

    private static func axFrame(of window: AXUIElement) -> CGRect? {
        guard let posValue = axAttribute(kAXPositionAttribute, of: window),
              let sizeValue = axAttribute(kAXSizeAttribute, of: window) else {
            return nil
        }
        var origin = CGPoint.zero
        var size = CGSize.zero
        guard AXValueGetValue(posValue, .cgPoint, &origin),
              AXValueGetValue(sizeValue, .cgSize, &size),
              size.width > 0,
              size.height > 0 else {
            return nil
        }
        return CGRect(origin: origin, size: size)
    }

    private static func axAttribute(_ name: String, of window: AXUIElement) -> AXValue? {
        var value: CFTypeRef?
        guard AXUIElementCopyAttributeValue(window, name as CFString, &value) == .success,
              let value,
              CFGetTypeID(value) == AXValueGetTypeID() else {
            return nil
        }
        return unsafeDowncast(value as AnyObject, to: AXValue.self)
    }
}
