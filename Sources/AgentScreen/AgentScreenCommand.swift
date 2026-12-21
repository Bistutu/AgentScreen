import Darwin
import DisplayCore
import Foundation

struct AgentScreenCommand {
    static let version = "0.1.0"

    static func run(_ original: [String]) -> Int32 {
        let json = original.contains("--json")
        let arguments = original.filter { $0 != "--json" }
        if arguments.isEmpty || arguments == ["--help"] || arguments == ["help"] {
            print(usage)
            return 0
        }
        if arguments == ["--version"] {
            print(version)
            return 0
        }
        do {
            var command = try parse(arguments)
            if let path = command.output {
                command.request.outputPath = URL(fileURLWithPath: path).standardizedFileURL.path
            }
            var reply = try LocalClient.call(command.request, startIfNeeded: command.request.operation != .stop)
            if let error = reply.error { throw error }
            if let path = command.output, let png = reply.png {
                let url = URL(fileURLWithPath: path).standardizedFileURL
                try png.write(to: url, options: .atomic)
                reply.png = nil
                reply.path = url.path
            }
            if json {
                try printJSON(reply)
            } else {
                printText(reply)
            }
            return 0
        } catch {
            let failure = (error as? DisplayFailure) ?? DisplayFailure(.transport, error.localizedDescription)
            if json { try? printJSON(DisplayResponse(error: failure)) }
            else { fputs("agentscreen: \(failure.message)\n", stderr) }
            return failure.code == .invalidInput ? 2 : 1
        }
    }

    private static func parse(_ arguments: [String]) throws -> (request: DisplayRequest, output: String?) {
        var cursor = Arguments(values: Array(arguments.dropFirst())[...])
        guard let operation = Operation(rawValue: arguments[0]) else {
            throw DisplayFailure(.invalidInput, "Unknown command. See agentscreen --help.")
        }
        var request = DisplayRequest(operation)
        var output: String?
        var seen = Set<String>()
        switch operation {
        case .close, .renew, .screenshot, .move:
            guard let id = UUID(uuidString: try cursor.value("session UUID")) else {
                throw DisplayFailure(.invalidInput, "Use the session UUID from agentscreen list.")
            }
            request.id = id
        case .create:
            request.size = PixelSize(width: 1920, height: 1080)
        default:
            break
        }
        while let flag = cursor.values.popFirst() {
            guard seen.insert(flag).inserted else {
                throw DisplayFailure(.invalidInput, "Repeated option \(flag).")
            }
            switch (operation, flag) {
            case (.create, "--name"):
                request.name = try cursor.value(flag)
            case (.create, "--size"):
                request.size = try PixelSize(parsing: cursor.value(flag))
            case (.create, "--ttl"), (.renew, "--ttl"):
                request.ttl = try cursor.integer(flag, range: 1...DisplayRegistry.maximumTTL)
            case (.create, "--persist"):
                break
            case (.move, "--pid"):
                request.pid = Int32(try cursor.integer(flag, range: 1...Int(Int32.max)))
            case (.move, "--window"):
                request.window = try cursor.integer(flag, range: 0...4096)
            case (.move, "--title"):
                request.name = try cursor.value(flag)
            case (.screenshot, "--output"):
                output = try cursor.value(flag)
            default:
                throw DisplayFailure(.invalidInput, "Unexpected argument \(flag). See agentscreen --help.")
            }
        }
        if operation == .create {
            if seen.contains("--persist") {
                guard request.ttl == nil else { throw DisplayFailure(.invalidInput, "Choose --persist or --ttl.") }
            } else {
                request.ttl = request.ttl ?? 1800
            }
        }
        if operation == .screenshot && output == nil { throw DisplayFailure(.invalidInput, "Supply --output <file.png>.") }
        if operation == .renew && request.ttl == nil { throw DisplayFailure(.invalidInput, "Supply --ttl <seconds>.") }
        if operation == .move {
            guard request.pid != nil else { throw DisplayFailure(.invalidInput, "Supply --pid <pid>.") }
            if request.name != nil && request.window != nil {
                throw DisplayFailure(.invalidInput, "Choose --title or --window.")
            }
        }
        return (request, output)
    }

    private static func printJSON(_ response: DisplayResponse) throws {
        FileHandle.standardOutput.write(try DisplayJSON.encode(response))
        FileHandle.standardOutput.write(Data([10]))
    }

    private static func printText(_ response: DisplayResponse) {
        if let sessions = response.sessions {
            if sessions.isEmpty { print("No virtual displays.") }
            for session in sessions { print(sessionLine(session)) }
        } else if let path = response.path {
            print(path)
        } else if let session = response.session {
            print(sessionLine(session))
        } else if let doctor = response.doctor {
            print("Virtual display  \(doctor.virtualDisplayAvailable ? "available" : "unavailable")")
            print("Screen recording \(doctor.screenRecordingGranted ? "granted" : "requires permission")")
            print("Accessibility    \(doctor.accessibilityGranted ? "granted" : "requires permission")")
            print("Service PID      \(doctor.pid)")
        } else {
            print("AgentScreen is stopping.")
        }
    }

    private static func sessionLine(_ session: DisplaySession) -> String {
        "\(session.id.uuidString)\t\(session.name)\t\(session.size.width)×\(session.size.height)\t\(session.online ? "online" : "offline")"
    }

    private static let usage = """
    AgentScreen \(version) · Virtual displays for macOS

    agentscreen create [--name <name>] [--size 1920x1080] [--ttl <seconds> | --persist]
    agentscreen list
    agentscreen renew <session> --ttl <seconds>
    agentscreen screenshot <session> --output <file.png>
    agentscreen move <session> --pid <pid> [--title <exact title> | --window <zero-based index>]
    agentscreen close <session>
    agentscreen doctor
    agentscreen stop
    agentscreen serve

    Use --json with any display command. CLI displays expire after 30 minutes by default.
    Serve starts a foreground control process for diagnostics without opening a window.
    """

    private struct Arguments {
        var values: ArraySlice<String>

        mutating func value(_ flag: String) throws -> String {
            guard let next = values.popFirst(), !next.isEmpty, !next.hasPrefix("--") else {
                throw DisplayFailure(.invalidInput, "Missing value for \(flag).")
            }
            return next
        }

        mutating func integer(_ flag: String, range: ClosedRange<Int>) throws -> Int {
            let next = try value(flag)
            guard let number = Int(next), range.contains(number) else {
                throw DisplayFailure(.invalidInput, "\(flag) expects an integer from \(range.lowerBound) to \(range.upperBound).")
            }
            return number
        }
    }
}
