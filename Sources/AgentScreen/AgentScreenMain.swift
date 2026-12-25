import AppKit
import DisplayCore
import SwiftUI

@main
struct AgentScreenMain {
    @MainActor static func main() {
        let arguments = Array(CommandLine.arguments.dropFirst())
        if DisplayUXMath.shouldLaunchGUI(arguments: arguments) {
            AgentScreenApp.main()
            return
        }
        #if DEBUG
        if arguments.count == 2, arguments[0] == "__verify_ui" {
            MacRegression.run(output: URL(fileURLWithPath: arguments[1]))
            return
        }
        #endif
        if arguments == ["serve"] {
            do { try serve() }
            catch { fputs("\(error.localizedDescription)\n", stderr); exit(1) }
            return
        }
        exit(AgentScreenCommand.run(arguments))
    }

    @MainActor private static func serve() throws {
        let app = NSApplication.shared
        app.setActivationPolicy(.prohibited)
        let service = DisplayService()
        let server = try LocalServer(endpoint: LocalEndpoint()) { request in
            await service.respond(to: request)
        }
        server.start()
        let center = NSWorkspace.shared.notificationCenter
        let wake = center.addObserver(forName: NSWorkspace.didWakeNotification, object: nil, queue: .main) { _ in
            Task { @MainActor in service.expireAfterWake() }
        }
        defer { center.removeObserver(wake) }
        withExtendedLifetime(server) { app.run() }
    }
}
