import Darwin
import DisplayCore
import Foundation

public struct ParsedCommand: Equatable, Sendable {
    public let request: DisplayRequest
    public let outputPath: String?
    public let json: Bool
    public let backendOverride: BackendKind?

    public init(request: DisplayRequest, outputPath: String? = nil, json: Bool = false, backendOverride: BackendKind? = nil) {
        self.request = request
        self.outputPath = outputPath
        self.json = json
        self.backendOverride = backendOverride
    }
}

public struct CommandResult: Equatable, Sendable {
    public let exitCode: Int32
    public let stdout: String
    public let stderr: String

    public init(exitCode: Int32, stdout: String = "", stderr: String = "") {
        self.exitCode = exitCode
        self.stdout = stdout
        self.stderr = stderr
    }
}

public enum AgentScreenCommand {
    public static var version: String {
        if let bundleVersion = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String,
           !bundleVersion.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return bundleVersion
        }
        return "0.2.0"
    }

    public static func run(_ original: [String]) -> Int32 {
        let result = execute(original)
        if !result.stdout.isEmpty {
            FileHandle.standardOutput.write(Data(result.stdout.utf8))
        }
        if !result.stderr.isEmpty {
            FileHandle.standardError.write(Data(result.stderr.utf8))
        }
        return result.exitCode
    }

    /// Fully testable pure execution entrypoint (supports injected `transport` closure or live `LocalClient`).
    public static func execute(
        _ original: [String],
        transport: ((DisplayRequest, Bool, BackendKind?) throws -> DisplayResponse)? = nil
    ) -> CommandResult {
        let stripped = extractGlobalFlags(original)
        if let globalError = stripped.error {
            return formatFailure(globalError, json: stripped.json)
        }
        let arguments = stripped.remaining
        if arguments.isEmpty || arguments == ["--help"] || arguments == ["-h"] || arguments == ["help"] {
            return CommandResult(exitCode: 0, stdout: usage + "\n")
        }
        if arguments == ["--version"] || arguments == ["-v"] || arguments == ["version"] {
            if stripped.json {
                let text = #"{"ok":true,"version":"\#(version)"}"# + "\n"
                return CommandResult(exitCode: 0, stdout: text)
            }
            return CommandResult(exitCode: 0, stdout: version + "\n")
        }
        if arguments.contains("--help") || arguments.contains("-h") {
            return CommandResult(exitCode: 0, stdout: usage + "\n")
        }

        do {
            let command = try parse(original)
            let invoke = transport ?? { request, startIfNeeded, backend in
                try LocalClient.call(request, startIfNeeded: startIfNeeded, backendOverride: backend)
            }
            var reply = try invoke(command.request, command.request.operation != .stop, command.backendOverride)
            if let error = reply.error { throw error }
            if let path = command.outputPath, let png = reply.png {
                let url = URL(fileURLWithPath: path).standardizedFileURL
                try png.write(to: url, options: .atomic)
                reply.png = nil
                reply.path = url.path
            }
            if command.json {
                let encoded = try DisplayJSON.encode(reply)
                return CommandResult(exitCode: 0, stdout: String(decoding: encoded, as: UTF8.self) + "\n")
            } else {
                return CommandResult(exitCode: 0, stdout: formatText(reply))
            }
        } catch {
            let failure = (error as? DisplayFailure) ?? DisplayFailure(.transport, error.localizedDescription)
            return formatFailure(failure, json: stripped.json)
        }
    }

    public static func parse(_ original: [String]) throws -> ParsedCommand {
        let global = extractGlobalFlags(original)
        if let err = global.error { throw err }
        let arguments = global.remaining
        guard !arguments.isEmpty else {
            throw DisplayFailure(.invalidInput, "Missing command. See agentscreen --help.")
        }

        let opName = arguments[0]
        var cursor = Arguments(values: Array(arguments.dropFirst())[...])
        if opName == "close" && cursor.values.first == "--all" {
            _ = cursor.values.popFirst()
            guard cursor.values.isEmpty else {
                throw DisplayFailure(.invalidInput, "Unexpected argument after close --all.")
            }
            return ParsedCommand(
                request: DisplayRequest(.closeAll),
                outputPath: nil,
                json: global.json,
                backendOverride: global.backend
            )
        }

        guard let operation = DisplayCore.Operation(rawValue: opName),
              operation != .subscribe, operation != .closeAll else {
            throw DisplayFailure(.invalidInput, "Unknown command “\(opName)”. See agentscreen --help.")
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
            request.size = DisplayPreset.fhd1080.size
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
            case (.create, "--hidpi"):
                request.hiDPI = true
            case (.create, "--ttl"), (.renew, "--ttl"):
                request.ttl = try cursor.integer(flag, range: 1...DisplayRegistry.maximumTTL)
            case (.create, "--persist"), (.renew, "--persist"):
                request.persist = true
            case (.move, "--pid"):
                request.pid = Int32(try cursor.integer(flag, range: 1...Int(Int32.max)))
            case (.move, "--window"):
                request.window = try cursor.integer(flag, range: 0...4096)
            case (.move, "--title"):
                request.name = try cursor.value(flag)
            case (.move, "--fit"):
                request.fitIfNeeded = true
            case (.screenshot, "--output"), (.screenshot, "-o"):
                let rawPath = try cursor.value(flag)
                output = rawPath
                request.outputPath = URL(fileURLWithPath: rawPath).standardizedFileURL.path
            case (.stop, "--force"):
                request.force = true
            default:
                throw DisplayFailure(.invalidInput, "Unexpected argument \(flag). See agentscreen --help.")
            }
        }

        if operation == .create {
            if seen.contains("--persist") {
                guard request.ttl == nil else {
                    throw DisplayFailure(.invalidInput, "Choose --persist or --ttl.")
                }
            } else {
                request.ttl = request.ttl ?? 1800
            }
        }
        if operation == .screenshot && output == nil {
            throw DisplayFailure(.invalidInput, "Supply --output <file.png>.")
        }
        if operation == .renew {
            if seen.contains("--persist") {
                guard request.ttl == nil else {
                    throw DisplayFailure(.invalidInput, "Choose --persist or --ttl.")
                }
            } else if request.ttl == nil {
                throw DisplayFailure(.invalidInput, "Supply --ttl <seconds> or --persist.")
            }
        }
        if operation == .move {
            guard request.pid != nil else {
                throw DisplayFailure(.invalidInput, "Supply --pid <pid>.")
            }
            if request.name != nil && request.window != nil {
                throw DisplayFailure(.invalidInput, "Choose --title or --window.")
            }
        }

        return ParsedCommand(
            request: request,
            outputPath: output,
            json: global.json,
            backendOverride: global.backend
        )
    }

    public static func extractGlobalFlags(_ args: [String]) -> (remaining: [String], json: Bool, backend: BackendKind?, error: DisplayFailure?) {
        let json = args.contains("--json")
        var remaining: [String] = []
        var backend: BackendKind?
        var i = 0
        while i < args.count {
            let arg = args[i]
            if arg == "--json" {
                i += 1
            } else if arg == "--backend" {
                guard i + 1 < args.count else {
                    return ([], json, nil, DisplayFailure(.invalidInput, "Missing value for --backend (use macos or mock)."))
                }
                let raw = args[i + 1].lowercased()
                guard let parsed = BackendKind(rawValue: raw) else {
                    return ([], json, nil, DisplayFailure(.invalidInput, "Unknown backend “\(args[i + 1])”. Use macos or mock."))
                }
                backend = parsed
                i += 2
            } else if arg.hasPrefix("--backend=") {
                let raw = String(arg.dropFirst("--backend=".count)).lowercased()
                guard let parsed = BackendKind(rawValue: raw) else {
                    return ([], json, nil, DisplayFailure(.invalidInput, "Unknown backend “\(raw)”. Use macos or mock."))
                }
                backend = parsed
                i += 1
            } else {
                remaining.append(arg)
                i += 1
            }
        }
        return (remaining, json, backend, nil)
    }

    private static func formatFailure(_ failure: DisplayFailure, json: Bool) -> CommandResult {
        let code: Int32 = failure.code == .invalidInput ? 2 : 1
        if json {
            let encoded = (try? DisplayJSON.encode(DisplayResponse(error: failure))) ?? Data(#"{"ok":false}"#.utf8)
            return CommandResult(exitCode: code, stdout: String(decoding: encoded, as: UTF8.self) + "\n")
        } else {
            return CommandResult(exitCode: code, stderr: "agentscreen: \(failure.message)\n")
        }
    }

    private static func formatText(_ response: DisplayResponse) -> String {
        var lines: [String] = []
        if let sessions = response.sessions {
            if sessions.isEmpty {
                lines.append("No virtual displays.")
            } else {
                for session in sessions { lines.append(sessionLine(session)) }
            }
        } else if let path = response.path {
            lines.append(path)
        } else if let session = response.session {
            lines.append(sessionLine(session))
        } else if let doctor = response.doctor {
            lines.append("Backend          \(doctor.resolvedBackend.rawValue)")
            lines.append("Virtual display  \(doctor.virtualDisplayAvailable ? "available" : "unavailable")")
            lines.append("Screen recording \(doctor.screenRecordingGranted ? "granted" : "requires permission")")
            lines.append("Accessibility    \(doctor.accessibilityGranted ? "granted" : "requires permission")")
            lines.append("Service PID      \(doctor.pid)")
            if let ver = doctor.version {
                lines.append("Version          \(ver)")
            }
        } else {
            lines.append("AgentScreen is stopping.")
        }
        return lines.joined(separator: "\n") + "\n"
    }

    private static func sessionLine(_ session: DisplaySession) -> String {
        let hidpi = session.isHiDPI ? "\tHiDPI" : ""
        return "\(session.id.uuidString)\t\(session.name)\t\(session.size.width)×\(session.size.height)\t\(session.online ? "online" : "offline")\(hidpi)"
    }

    public static var usage: String {
        """
        AgentScreen \(version) · Virtual displays for macOS

        agentscreen create [--name <name>] [--size <WxH|720p|1080p|1440p|4k|portrait>] [--hidpi] [--ttl <seconds> | --persist]
        agentscreen list
        agentscreen renew <session> (--ttl <seconds> | --persist)
        agentscreen screenshot <session> --output <file.png>
        agentscreen move <session> --pid <pid> [--title <exact title> | --window <zero-based index>] [--fit]
        agentscreen close (<session> | --all)
        agentscreen doctor
        agentscreen stop [--force]
        agentscreen serve [--backend <macos|mock>]

        Global options:
          --json                 Emit structured JSON output
          --backend <macos|mock> Select display backend (or set AGENTSCREEN_BACKEND=mock)
          --version, -v          Show AgentScreen version
          --help, -h             Show this help

        CLI displays expire after 30 minutes by default.
        Serve starts a foreground control process for diagnostics without opening a window.
        """
    }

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
