import Foundation

public extension PixelSize {
    var label: String { "\(width) × \(height)" }

    var aspectRatio: Double {
        height > 0 ? Double(width) / Double(height) : 16.0 / 9.0
    }

    var isPortrait: Bool { height > width }

    func fittedWindowSize(
        maxWidth: Double = 780,
        maxHeight: Double = 640,
        minWidth: Double = 360,
        minHeight: Double = 280,
        chromeHeight: Double = 40
    ) -> (width: Double, height: Double) {
        let availW = max(1, maxWidth)
        let availH = max(1, maxHeight - chromeHeight)
        let aspect = aspectRatio > 0 ? aspectRatio : 16.0 / 9.0
        let contentW: Double
        let contentH: Double
        if availW / availH > aspect {
            contentH = availH
            contentW = contentH * aspect
        } else {
            contentW = availW
            contentH = contentW / aspect
        }
        return (
            width: max(minWidth, contentW.rounded()),
            height: max(minHeight, (contentH + chromeHeight).rounded())
        )
    }
}

public enum RelativePlacement: String, Equatable, Sendable {
    case right, left, above, below, secondary
}

public enum DisplayUXMath {
    public static func captureDimensions(sourceWidth: Int, sourceHeight: Int, maxEdge: Int?) -> PixelSize {
        guard sourceWidth > 0, sourceHeight > 0 else {
            return PixelSize(width: 2, height: 2)
        }
        let longestEdge = max(sourceWidth, sourceHeight)
        guard let maxEdge, longestEdge > maxEdge else {
            return PixelSize(width: sourceWidth, height: sourceHeight)
        }
        let halfCap = max(1, maxEdge / 2)
        let width = max(2, (sourceWidth * halfCap / longestEdge) * 2)
        let height = max(2, (sourceHeight * halfCap / longestEdge) * 2)
        return PixelSize(width: width, height: height)
    }

    public static func extendedTTL(currentExpiresAt: Date?, now: Date = Date(), adding seconds: Int) -> Int {
        let maximum = DisplayRegistry.maximumTTL
        let rawRemaining = max(0, currentExpiresAt?.timeIntervalSince(now) ?? 0)
        if rawRemaining >= Double(maximum) {
            return maximum
        }
        let remaining = Int(ceil(rawRemaining))
        let addition = min(max(1, seconds), maximum)
        return min(maximum, max(1, remaining + addition))
    }

    public static func remainingLeaseLabel(
        expiresAt: Date,
        now: Date = Date()
    ) -> (text: String, isExpiring: Bool, isWarning: Bool) {
        let interval = expiresAt.timeIntervalSince(now)
        guard interval > 0 else {
            return ("", true, true)
        }
        let remaining = interval >= Double(Int.max) ? Int.max : Int(ceil(interval))
        if remaining <= 0 {
            return ("", true, true)
        }
        let isWarning = remaining < 300
        let hours = remaining / 3600
        let minutes = (remaining % 3600) / 60
        let seconds = remaining % 60
        let formatted: String
        if remaining >= 3600 {
            formatted = "\(hours):\(twoDigit(minutes)):\(twoDigit(seconds))"
        } else {
            formatted = "\(minutes):\(twoDigit(seconds))"
        }
        return (formatted, false, isWarning)
    }

    public static func sanitizedFilename(_ name: String, fallback: String = "AgentScreen") -> String {
        let forbidden = CharacterSet.controlCharacters.union(.newlines)
        var replaced = ""
        replaced.reserveCapacity(name.count)
        for character in name {
            if character == "/" || character == ":" || character == "\\" ||
                character.unicodeScalars.contains(where: { forbidden.contains($0) }) {
                replaced.append("-")
            } else {
                replaced.append(character)
            }
        }
        let collapsed = replaced
            .components(separatedBy: .whitespaces)
            .filter { !$0.isEmpty }
            .joined(separator: " ")
        let trimmed = collapsed.trimmingCharacters(in: CharacterSet.whitespaces.union(CharacterSet(charactersIn: ".")))
        return trimmed.isEmpty ? fallback : trimmed
    }

    public static func shouldLaunchGUI(arguments: [String]) -> Bool {
        var index = 0
        while index < arguments.count {
            let arg = arguments[index]
            if arg.hasPrefix("-psn_") {
                index += 1
            } else if (arg.hasPrefix("-Apple") || arg.hasPrefix("-NS")), index + 1 < arguments.count {
                index += 2
            } else {
                return false
            }
        }
        return true
    }

    public static func gridColumnCount(displayCount: Int, containerWidth: Double, containerHeight: Double) -> Int {
        switch displayCount {
        case ...1:
            return 1
        case 2...4:
            return containerWidth >= 600 ? 2 : 1
        default:
            if containerWidth >= 900 {
                return 3
            }
            return containerWidth >= 600 ? 2 : 1
        }
    }

    public static func relativePlacement(
        of display: DisplayRect,
        relativeTo reference: DisplayRect
    ) -> RelativePlacement {
        if display.x >= reference.x + reference.width - 2 {
            return .right
        }
        if display.x + display.width <= reference.x + 2 {
            return .left
        }
        if display.y + display.height <= reference.y + 2 {
            return .above
        }
        if display.y >= reference.y + reference.height - 2 {
            return .below
        }
        let dx = (Double(display.x) + Double(display.width) / 2.0) -
            (Double(reference.x) + Double(reference.width) / 2.0)
        let dy = (Double(display.y) + Double(display.height) / 2.0) -
            (Double(reference.y) + Double(reference.height) / 2.0)
        if dx == 0 && dy == 0 {
            return .secondary
        }
        if abs(dx) >= abs(dy) {
            return dx >= 0 ? .right : .left
        }
        return dy >= 0 ? .below : .above
    }

    public static func nextSelectedSessionID(
        current: UUID?,
        sessions: [DisplaySession],
        preferred: UUID? = nil
    ) -> UUID? {
        if let preferred, sessions.contains(where: { $0.id == preferred }) {
            return preferred
        }
        if let current, sessions.contains(where: { $0.id == current }) {
            return current
        }
        return sessions.first(where: \.online)?.id ?? sessions.first?.id
    }

    private static func twoDigit(_ value: Int) -> String {
        value < 10 ? "0\(value)" : "\(value)"
    }
}
