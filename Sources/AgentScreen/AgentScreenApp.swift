import AppKit
import DisplayCore
import SwiftUI

private let localizationBundle: Bundle = {
    if let url = Bundle.main.url(forResource: "AgentScreen_AgentScreen", withExtension: "bundle"),
       let bundle = Bundle(url: url) { return bundle }
    return .module
}()

func ui(_ key: String.LocalizationValue) -> String {
    String(localized: key, bundle: localizationBundle)
}

enum Palette {
    static let canvas = Color(red: 0.043, green: 0.066, blue: 0.086)
    static let panel = Color(red: 0.075, green: 0.109, blue: 0.137)
    static let stage = Color(red: 0.055, green: 0.086, blue: 0.11)
    static let line = Color(red: 0.16, green: 0.22, blue: 0.26)
    static let text = Color(red: 0.92, green: 0.96, blue: 0.96)
    static let dim = Color(red: 0.62, green: 0.72, blue: 0.75)
    static let mint = Color(red: 0.58, green: 0.94, blue: 0.76)
    static let warning = Color(red: 1, green: 0.74, blue: 0.52)
}

struct AgentScreenMark: View {
    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 9).fill(Palette.mint)
            RoundedRectangle(cornerRadius: 2.5)
                .stroke(Palette.canvas.opacity(0.50), lineWidth: 1.4)
                .frame(width: 17, height: 12).offset(x: -3.5, y: -3)
            RoundedRectangle(cornerRadius: 2.5)
                .fill(Palette.canvas)
                .frame(width: 17, height: 12).offset(x: 3.5, y: 3)
        }
        .frame(width: 34, height: 34)
        .accessibilityHidden(true)
    }
}

@MainActor
final class Dashboard: ObservableObject {
    @Published private(set) var sessions: [DisplaySession]?
    @Published private(set) var failure: DisplayFailure?
    @Published private(set) var creating = false
    @Published var newDisplay = false
    private var refreshTicket = 0
    private let previews = PreviewWindows()

    func refresh(startIfNeeded: Bool = true) async {
        refreshTicket += 1
        let ticket = refreshTicket
        do {
            let response = try await Self.call(DisplayRequest(.list), startIfNeeded: startIfNeeded)
            guard ticket == refreshTicket, !Task.isCancelled else { return }
            sessions = response.sessions ?? []
            previews.reconcile(with: sessions ?? [])
            failure = nil
        } catch {
            guard ticket == refreshTicket, !Task.isCancelled else { return }
            failure = (error as? DisplayFailure) ?? DisplayFailure(.transport, error.localizedDescription)
        }
    }

    func create(name: String, size: PixelSize) async throws {
        creating = true
        defer { creating = false }
        var request = DisplayRequest(.create)
        request.name = name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? nil : name
        request.size = size
        _ = try await Self.call(request)
        await refresh()
    }

    func close(_ session: DisplaySession) async throws {
        var request = DisplayRequest(.close)
        request.id = session.id
        _ = try await Self.call(request)
        await refresh()
    }

    func showPreview(_ session: DisplaySession) { previews.open(session) }

    func screenshot(_ session: DisplaySession) async throws {
        let picker = NSSavePanel()
        picker.allowedContentTypes = [.png]
        picker.nameFieldStringValue = "\(session.name).png"
        guard await picker.begin() == .OK, let url = picker.url else { return }
        var request = DisplayRequest(.screenshot)
        request.id = session.id
        request.outputPath = url.path
        let result = try await Self.call(request)
        if let png = result.png {
            try png.write(to: url, options: .atomic)
        } else if result.path == nil {
            throw DisplayFailure(.captureFailed, "The screenshot did not produce a file.")
        }
    }

    static func call(_ request: DisplayRequest, startIfNeeded: Bool = true) async throws -> DisplayResponse {
        try await Task.detached(priority: .userInitiated) {
            let response = try LocalClient.call(request, startIfNeeded: startIfNeeded)
            if let failure = response.error { throw failure }
            return response
        }.value
    }
}

struct AgentScreenApp: App {
    @StateObject private var model = Dashboard()

    var body: some Scene {
        Window("AgentScreen", id: "displays") {
            DashboardView(model: model)
                .preferredColorScheme(.dark)
        }
        .defaultSize(width: 840, height: 485)
        .windowResizability(.contentMinSize)
        .commands {
            CommandGroup(replacing: .newItem) {
                Button(ui("New display")) { model.newDisplay = true }
                    .keyboardShortcut("n")
            }
        }
    }
}
