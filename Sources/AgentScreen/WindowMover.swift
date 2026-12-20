import AppKit
import ApplicationServices
import DisplayCore

enum WindowMover {
    static func move(pid: Int32, index: Int?, title: String?, destination: DisplayRect) throws {
        guard pid > 0, NSRunningApplication(processIdentifier: pid) != nil else {
            throw DisplayFailure(.invalidInput, "Supply the PID of a running GUI application.")
        }
        guard AXIsProcessTrusted() else {
            throw DisplayFailure(.accessibilityPermission, "Allow AgentScreen in Accessibility to move app windows.")
        }

        let app = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(app, 1)
        var windows: CFTypeRef?
        guard AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &windows) == .success,
              let candidates = windows as? [AXUIElement], !candidates.isEmpty else {
            throw DisplayFailure(.windowUnavailable, "The application has no accessible windows.")
        }
        let window: AXUIElement
        if let title {
            let matches = candidates.filter { candidate in
                var value: CFTypeRef?
                return AXUIElementCopyAttributeValue(candidate, kAXTitleAttribute as CFString, &value) == .success
                    && (value as? String) == title
            }
            guard matches.count == 1 else {
                throw DisplayFailure(.windowUnavailable, "Expected one window with the exact title “\(title)”.")
            }
            window = matches[0]
        } else if let index, candidates.indices.contains(index) {
            window = candidates[index]
        } else if index == nil && candidates.count == 1 {
            window = candidates[0]
        } else {
            throw DisplayFailure(.windowUnavailable, "This app has \(candidates.count) windows. Select a zero-based window index or an exact title.")
        }

        let size = try windowSize(window)
        guard size.width <= CGFloat(destination.width) && size.height <= CGFloat(destination.height) else {
            throw DisplayFailure(.windowUnavailable, "Resize the app window to fit before moving it.")
        }

        var previous = try windowPosition(window)
        var point = CGPoint(
            x: CGFloat(destination.x) + (CGFloat(destination.width) - size.width) / 2,
            y: CGFloat(destination.y) + (CGFloat(destination.height) - size.height) / 2
        )
        guard let position = AXValueCreate(.cgPoint, &point),
              AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, position) == .success else {
            throw DisplayFailure(.windowUnavailable, "The app refused to move the selected window.")
        }
        let area = CGRect(x: destination.x, y: destination.y, width: destination.width, height: destination.height)
        guard let actual = try? windowPosition(window),
              area.insetBy(dx: -2, dy: -2).contains(CGRect(origin: actual, size: size)) else {
            if let original = AXValueCreate(.cgPoint, &previous) {
                AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, original)
            }
            throw DisplayFailure(.windowUnavailable, "The app could not position the window inside the virtual display.")
        }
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
}
