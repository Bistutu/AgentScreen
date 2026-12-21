import DisplayCore
import SwiftUI

struct DashboardView: View {
    @ObservedObject var model: Dashboard
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var actionFailure: String?
    @State private var pendingClose: DisplaySession?
    @State private var savingScreenshot = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            toolbar
            Rectangle().fill(Palette.line.opacity(0.70)).frame(height: 1)
            if let failure = model.failure {
                VStack(spacing: 14) {
                    Text(ui("AgentScreen couldn’t connect")).font(.headline)
                    Text(failure.message).foregroundStyle(Palette.dim)
                    Button(ui("Try again")) { Task { await model.refresh() } }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let sessions = model.sessions {
                if sessions.isEmpty {
                    emptyState
                } else {
                    ScrollView {
                        LazyVGrid(columns: [GridItem(.adaptive(minimum: 280), spacing: 14)], spacing: 14) {
                            ForEach(sessions) { session in card(for: session) }
                        }
                        .padding(24)
                    }
                    .defaultScrollAnchor(.top)
                }
            } else {
                ProgressView().controlSize(.small).frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .frame(minWidth: 525, minHeight: 420)
        .background(Palette.canvas)
        .foregroundStyle(Palette.text)
        .tint(Palette.mint)
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.18), value: model.sessions?.map(\.id))
        .task {
            await model.refresh()
            while !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(2)) } catch { break }
                if NSApp.isActive { await model.refresh(startIfNeeded: false) }
            }
        }
        .sheet(isPresented: $model.newDisplay) { CreateDisplaySheet(model: model) }
        .confirmationDialog(
            ui("Close this virtual display?"), isPresented: Binding(
                get: { pendingClose != nil }, set: { if !$0 { pendingClose = nil } }
            ), titleVisibility: .visible, presenting: pendingClose
        ) { session in
            Button(ui("Close display"), role: .destructive) {
                run { try await model.close(session) }
            }
        } message: { _ in
            Text(ui("macOS will move any remaining windows to another display."))
        }
        .alert(ui("Action could not finish"), isPresented: Binding(
            get: { actionFailure != nil }, set: { if !$0 { actionFailure = nil } }
        )) {
            Button(ui("OK"), role: .cancel) { }
        } message: { Text(actionFailure ?? "") }
    }

    private var toolbar: some View {
        HStack(spacing: 11) {
            AgentScreenMark()
            VStack(alignment: .leading, spacing: 3) {
                Text("AgentScreen").font(.system(size: 17, weight: .semibold))
                Text(ui("Virtual displays")).font(.system(size: 12)).foregroundStyle(Palette.dim)
            }
            Spacer()
            Button {
                model.newDisplay = true
            } label: {
                Label(ui("New display"), systemImage: "plus")
            }
            .buttonStyle(FilledButton())
            .disabled((model.sessions?.count ?? 0) >= DisplayRegistry.maximumDisplays)
        }
        .padding(.horizontal, 24)
        .frame(height: 70)
    }

    private var emptyState: some View {
        VStack(spacing: 13) {
            ZStack {
                RoundedRectangle(cornerRadius: 13).stroke(Palette.line, lineWidth: 1)
                    .frame(width: 112, height: 72).offset(x: -16, y: -11)
                RoundedRectangle(cornerRadius: 13).fill(Palette.panel)
                    .strokeBorder(Palette.mint.opacity(0.53), lineWidth: 1)
                    .frame(width: 112, height: 72).offset(x: 16, y: 11)
                Image(systemName: "display").font(.system(size: 24, weight: .light))
                    .foregroundStyle(Palette.mint).offset(x: 16, y: 11)
            }
            .frame(width: 164, height: 106)
            .accessibilityHidden(true)
            Text(ui("No virtual displays"))
                .font(.system(size: 21, weight: .semibold))
            Text(ui("Create a display to give your apps a separate workspace."))
                .font(.system(size: 13)).foregroundStyle(Palette.dim)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func card(for session: DisplaySession) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            ZStack(alignment: .topLeading) {
                RoundedRectangle(cornerRadius: 11).fill(Palette.stage)
                DisplayDiagram(size: session.size).frame(maxWidth: .infinity, maxHeight: .infinity)
                HStack(spacing: 6) {
                    Circle().fill(session.online ? Palette.mint : Palette.warning).frame(width: 6, height: 6)
                        .accessibilityHidden(true)
                    Text(session.online ? ui("Online") : ui("Offline")).font(.system(size: 11, weight: .medium))
                }
                .foregroundStyle(Palette.dim)
                .padding(12)
            }
            .frame(height: 124)
            HStack(alignment: .top) {
                VStack(alignment: .leading, spacing: 6) {
                    Text(session.name).font(.system(size: 16, weight: .semibold)).lineLimit(1)
                    HStack(spacing: 8) {
                        Text("\(session.size.width) × \(session.size.height)").monospacedDigit()
                        if let expires = session.expiresAt {
                            Text("·").accessibilityHidden(true)
                            Text(expires, style: .timer).monospacedDigit()
                                .accessibilityLabel(ui("Time remaining"))
                                .accessibilityValue(expires.formatted(date: .omitted, time: .shortened))
                        }
                    }
                    .font(.system(size: 12)).foregroundStyle(Palette.dim)
                }
                Spacer()
                Menu {
                    Button(ui("Save screenshot…")) {
                        savingScreenshot = true
                        run {
                            defer { savingScreenshot = false }
                            try await model.screenshot(session)
                        }
                    }
                    .disabled(!session.online || savingScreenshot)
                    Button(ui("Copy session ID")) {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(session.id.uuidString, forType: .string)
                    }
                    Divider()
                    Button(ui("Close display"), role: .destructive) { pendingClose = session }
                } label: {
                    Image(systemName: "ellipsis").font(.system(size: 14, weight: .medium))
                        .frame(width: 31, height: 29)
                }
                .menuStyle(.borderlessButton)
                .menuIndicator(.hidden)
                .fixedSize()
                .accessibilityLabel(ui("Display actions"))
            }
            .padding(.top, 13)
            Button {
                model.showPreview(session)
            } label: {
                Label(ui("Preview"), systemImage: "play.rectangle")
            }
            .buttonStyle(OutlineButton())
            .disabled(!session.online)
            .padding(.top, 14)
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: 15).fill(Palette.panel))
        .overlay(RoundedRectangle(cornerRadius: 15).strokeBorder(Palette.line, lineWidth: 1).allowsHitTesting(false))
    }

    private func run(_ action: @escaping @MainActor () async throws -> Void) {
        Task {
            do { try await action() }
            catch { actionFailure = error.localizedDescription }
        }
    }
}

struct DisplayDiagram: View {
    let size: PixelSize

    var body: some View {
        let ratio = Double(size.width) / Double(size.height)
        let width = min(110.0, 62.0 * ratio)
        let height = width / ratio
        VStack(spacing: 5) {
            RoundedRectangle(cornerRadius: 6).fill(
                LinearGradient(colors: [Palette.line.opacity(0.8), Palette.panel],
                               startPoint: .topLeading, endPoint: .bottomTrailing)
            )
            .strokeBorder(Palette.dim.opacity(0.28), lineWidth: 1)
            .frame(width: width, height: height)
            Capsule().fill(Palette.dim.opacity(0.28)).frame(width: 23, height: 2)
        }
        .accessibilityHidden(true)
    }
}

struct FilledButton: ButtonStyle {
    @Environment(\.isEnabled) private var enabled
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 13, weight: .semibold))
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .background(Palette.mint.opacity(enabled ? (configuration.isPressed ? 0.72 : 1) : 0.42),
                        in: RoundedRectangle(cornerRadius: 8))
            .foregroundStyle(Palette.canvas)
    }
}

struct OutlineButton: ButtonStyle {
    @Environment(\.isEnabled) private var enabled
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 12, weight: .medium))
            .padding(.horizontal, 9)
            .padding(.vertical, 6)
            .background(configuration.isPressed ? Palette.line : .clear, in: RoundedRectangle(cornerRadius: 6))
            .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Palette.line, lineWidth: 1))
            .foregroundStyle(enabled ? Palette.text : Palette.dim)
    }
}
