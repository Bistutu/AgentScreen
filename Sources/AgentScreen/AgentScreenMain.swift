import AppKit
import Darwin
import DisplayCore
import SwiftUI

public enum AgentScreenMain {
    @MainActor
    public static func main() {
        let arguments = Array(CommandLine.arguments.dropFirst())
        let global = AgentScreenCommand.extractGlobalFlags(arguments)

        if global.error == nil && DisplayUXMath.shouldLaunchGUI(arguments: global.remaining) {
            if let backend = global.backend {
                setenv("AGENTSCREEN_BACKEND", backend.rawValue, 1)
            }
            AgentScreenApp.main()
            return
        }

        #if DEBUG
        if arguments.count == 2, arguments[0] == "__verify_ui" {
            MacRegression.run(output: URL(fileURLWithPath: arguments[1]))
            return
        }
        #endif

        if global.remaining == ["serve"] && global.error == nil {
            do {
                try serve(backendOverride: global.backend)
            } catch {
                fputs("\(error.localizedDescription)\n", stderr)
                exit(1)
            }
            return
        }

        exit(AgentScreenCommand.run(arguments))
    }

    @MainActor
    public static func serve(backendOverride: BackendKind? = nil) throws {
        let app = NSApplication.shared
        app.setActivationPolicy(.prohibited)

        var serverRef: LocalServer?
        let service = DisplayService(backendKind: backendOverride) {
            serverRef?.stop()
            app.terminate(nil)
        }

        let endpoint = try LocalEndpoint()
        let server = try LocalServer(
            endpoint: endpoint,
            handle: { request in
                await service.respond(to: request)
            },
            subscribe: {
                service.subscribe()
            }
        )
        serverRef = server
        server.start()

        // Graceful shutdown on SIGTERM & SIGINT so virtual displays & sockets always clean up.
        signal(SIGTERM, SIG_IGN)
        signal(SIGINT, SIG_IGN)
        let termSource = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
        let intSource = DispatchSource.makeSignalSource(signal: SIGINT, queue: .main)
        let gracefulExit: @Sendable () -> Void = {
            Task { @MainActor in
                service.shutdown()
                server.stop()
                app.terminate(nil)
            }
        }
        termSource.setEventHandler(handler: gracefulExit)
        intSource.setEventHandler(handler: gracefulExit)
        termSource.resume()
        intSource.resume()

        let wsCenter = NSWorkspace.shared.notificationCenter
        let wake = wsCenter.addObserver(forName: NSWorkspace.didWakeNotification, object: nil, queue: .main) { _ in
            Task { @MainActor in service.expireAfterWake() }
        }
        let appCenter = NotificationCenter.default
        let screenChange = appCenter.addObserver(
            forName: NSApplication.didChangeScreenParametersNotification,
            object: nil,
            queue: .main
        ) { _ in
            Task { @MainActor in service.handleScreenParametersChanged() }
        }
        defer {
            wsCenter.removeObserver(wake)
            appCenter.removeObserver(screenChange)
            termSource.cancel()
            intSource.cancel()
            service.shutdown()
            server.stop()
        }

        withExtendedLifetime((server, termSource, intSource)) {
            app.run()
        }
    }
}
