import AppKit
import DisplayCore
import SwiftUI
import UniformTypeIdentifiers

/// Main AgentScreen macOS SwiftUI application hosting the adaptive Stage-First Studio window,
/// restrained Menu Bar companion, persisted `System | Light | Dark` appearance, and all Display shortcuts.
public struct AgentScreenApp: App {
    @StateObject private var model = Dashboard()
    @AppStorage(StudioAppearance.storageKey) private var appearanceRaw = StudioAppearance.system.rawValue

    public init() {}

    private var appearance: StudioAppearance {
        StudioAppearance.resolved(rawValue: appearanceRaw)
    }

    public var body: some Scene {
        Window("AgentScreen", id: "displays") {
            DashboardView(model: model)
                .preferredColorScheme(appearance.colorScheme)
                .onChange(of: appearanceRaw) { _, newValue in
                    model.previews.applyAppearance(StudioAppearance.resolved(rawValue: newValue))
                }
        }
        .defaultSize(width: StudioWindowSize.studioDefault.width, height: StudioWindowSize.studioDefault.height)
        .windowResizability(.contentMinSize)
        .commands {
            CommandGroup(replacing: .newItem) {
                Button(ui("New display")) {
                    model.newDisplay = true
                }
                .keyboardShortcut("n", modifiers: .command)
                .disabled(!model.canCreateDisplay)
            }

            CommandGroup(replacing: .appSettings) {
                Button(ui("Permissions & Settings…")) {
                    model.permissionsSheetPresented = true
                }
                .keyboardShortcut(",", modifiers: .command)
            }

            CommandMenu(ui("Display")) {
                ForEach(0..<DisplayRegistry.maximumDisplays, id: \.self) { index in
                    let session = (model.sessions?.indices.contains(index) == true) ? model.sessions?[index] : nil
                    Button(session?.name ?? uiFormat("Display %@", String(index + 1))) {
                        model.selectDisplay(at: index)
                    }
                    .keyboardShortcut(KeyEquivalent(Character("\(index + 1)")), modifiers: .command)
                    .disabled(session == nil)
                }

                Divider()

                Button(model.showSidebar ? ui("Hide sidebar") : ui("Show sidebar")) {
                    model.showSidebar.toggle()
                }
                .keyboardShortcut("s", modifiers: [.option, .command])
                .disabled((model.sessions?.count ?? 0) < 2 || model.layoutMode != .stage)

                Button(model.layoutMode == .stage ? ui("Switch to Wall view") : ui("Switch to Stage view")) {
                    model.layoutMode = (model.layoutMode == .stage) ? .wall : .stage
                }
                .keyboardShortcut("g", modifiers: .command)
                .disabled((model.sessions?.count ?? 0) < 2)

                Button(ui("Pop out window")) {
                    if let selected = model.selectedSession {
                        model.showPreview(selected)
                    }
                }
                .keyboardShortcut("p", modifiers: [.shift, .command])
                .disabled(model.selectedSession?.online != true)

                Divider()

                Button(ui("Save screenshot…")) {
                    guard let selected = model.selectedSession else { return }
                    runCommand { try await model.screenshot(selected) }
                }
                .keyboardShortcut("s", modifiers: .command)
                .disabled(model.selectedSession?.online != true || model.isSavingScreenshot(model.selectedSession))

                Button(ui("Copy screenshot")) {
                    guard let selected = model.selectedSession else { return }
                    runCommand { try await model.copyScreenshot(selected) }
                }
                .keyboardShortcut("c", modifiers: [.shift, .command])
                .disabled(model.selectedSession?.online != true || model.isSavingScreenshot(model.selectedSession))

                Button(ui("Copy session ID")) {
                    if let selected = model.selectedSession {
                        model.copySessionID(selected)
                    }
                }
                .keyboardShortcut("c", modifiers: [.option, .command])
                .disabled(model.selectedSession == nil)

                Button(ui("Move window here…")) {
                    model.openMoveWindowPopover()
                }
                .keyboardShortcut("m", modifiers: [.shift, .command])
                .disabled(model.selectedSession?.online != true)

                Button(ui("Extend 30 min")) {
                    guard let selected = model.selectedSession else { return }
                    runCommand { try await model.renew(selected, adding: 1800) }
                }
                .keyboardShortcut("e", modifiers: .command)
                .disabled(model.selectedSession?.expiresAt == nil)

                Divider()

                Toggle(ui("Native resolution"), isOn: $model.stageNativeSize)
                    .keyboardShortcut("1", modifiers: [.option, .command])

                Button(model.isSelectedStreamPaused ? ui("Resume") : ui("Pause")) {
                    model.toggleSelectedStreamPaused()
                }
                .keyboardShortcut("p", modifiers: [.option, .command])
                .disabled(model.selectedSession?.online != true)

                Button(ui("Refresh")) {
                    Task { await model.refresh(startIfNeeded: true, includeDoctor: true) }
                }
                .keyboardShortcut("r", modifiers: .command)

                Divider()

                Button(ui("Close display")) {
                    model.pendingCloseSession = model.selectedSession
                }
                .keyboardShortcut(.delete, modifiers: .command)
                .disabled(model.selectedSession == nil || model.newDisplay)
            }
        }

        MenuBarExtra {
            MenuBarSceneContent(model: model, appearance: appearance)
                .preferredColorScheme(appearance.colorScheme)
        } label: {
            AgentScreenMenuBarGlyph(activeCount: (model.sessions ?? []).filter(\.online).count)
        }
        .menuBarExtraStyle(.window)
    }

    private func runCommand(_ action: @escaping @MainActor () async throws -> Void) {
        Task { @MainActor in
            do {
                try await action()
            } catch {
                model.showToast(
                    error.localizedDescription,
                    systemImage: "exclamationmark.triangle.fill",
                    isWarning: true
                )
            }
        }
    }
}

private struct MenuBarSceneContent: View {
    @Environment(\.openWindow) private var openWindow
    @Environment(\.agentScreenLanguage) private var language
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled

    @ObservedObject var model: Dashboard
    let appearance: StudioAppearance

    @State private var feedback: MenuBarFeedback?
    @State private var feedbackTask: Task<Void, Never>?

    private struct MenuBarFeedback: Equatable {
        let id = UUID()
        let tone: StudioStatusTone
        let message: String
        let revealURL: URL?
    }

    var body: some View {
        VStack(spacing: 0) {
            MenuBarPopoverView(
                model: model,
                onOpenStudio: {
                    openWindow(id: "displays")
                    model.focusMainWindow()
                },
                onFocusSession: { session in
                    openWindow(id: "displays")
                    model.focusSessionInStudio(session.id)
                },
                onPopOutSession: { session in
                    model.previews.applyAppearance(appearance)
                    model.showPreview(session)
                    NSApp.activate(ignoringOtherApps: true)
                },
                onScreenshot: { session in
                    saveScreenshotFromMenuBar(session)
                },
                onQuickCreate: { preset in
                    quickCreateFromMenuBar(preset)
                },
                onCloseSession: { session in
                    closeFromMenuBar(session)
                },
                onOpenPermissions: {
                    openWindow(id: "displays")
                    model.permissionsSheetPresented = true
                    model.focusMainWindow()
                },
                onQuit: {
                    NSApp.terminate(nil)
                }
            )

            if let feedback {
                MenuBarFeedbackStrip(
                    tone: feedback.tone,
                    message: feedback.message,
                    revealURL: feedback.revealURL,
                    onDismiss: dismissFeedback
                )
                .transition(MotionTokens.floatingTransition(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled))
            }
        }
        .studioAnimation(.gentle, value: feedback?.id)
        .task {
            model.startSubscription()
            if model.sessions == nil {
                await model.refresh(startIfNeeded: true, includeDoctor: true)
            }
        }
        .onDisappear {
            feedbackTask?.cancel()
        }
    }

    private func saveScreenshotFromMenuBar(_ session: DisplaySession) {
        Task { @MainActor in
            // Activate AgentScreen BEFORE NSSavePanel so macOS never buries the dialog.
            NSApp.activate(ignoringOtherApps: true)
            let picker = NSSavePanel()
            picker.allowedContentTypes = [.png]
            picker.nameFieldStringValue = "\(DisplayUXMath.sanitizedFilename(session.name)).png"
            guard await picker.begin() == .OK, let url = picker.url else { return }
            do {
                let png = try await model.screenshotData(for: session)
                try png.write(to: url, options: .atomic)
                showFeedback(
                    tone: .live,
                    message: uiFormat("Saved %@", language: language, url.lastPathComponent),
                    revealURL: url
                )
            } catch {
                presentActionErrorAlert(error)
            }
        }
    }

    private func quickCreateFromMenuBar(_ preset: DisplayPreset) {
        Task { @MainActor in
            do {
                let created = try await model.create(name: "", size: preset.size, ttl: nil, hiDPI: false)
                showFeedback(
                    tone: .live,
                    message: uiFormat("Created %@", language: language, created.name),
                    revealURL: nil
                )
            } catch {
                showFeedback(tone: .danger, message: error.localizedDescription, revealURL: nil)
            }
        }
    }

    private func closeFromMenuBar(_ session: DisplaySession) {
        Task { @MainActor in
            do {
                try await model.close(session)
                showFeedback(
                    tone: .neutral,
                    message: uiFormat("Closed %@", language: language, session.name),
                    revealURL: nil
                )
            } catch {
                showFeedback(tone: .danger, message: error.localizedDescription, revealURL: nil)
            }
        }
    }

    private func showFeedback(tone: StudioStatusTone, message: String, revealURL: URL?) {
        feedbackTask?.cancel()
        let next = MenuBarFeedback(tone: tone, message: message, revealURL: revealURL)
        feedback = next
        guard animationsEnabled else { return }
        feedbackTask = Task {
            try? await Task.sleep(for: MotionTokens.toastAutoDismissDelay)
            if !Task.isCancelled && feedback?.id == next.id {
                feedback = nil
            }
        }
    }

    private func dismissFeedback() {
        feedbackTask?.cancel()
        feedback = nil
    }

    private func presentActionErrorAlert(_ error: Error) {
        showFeedback(tone: .danger, message: error.localizedDescription, revealURL: nil)
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = ui("Action could not finish", language: language)
        alert.informativeText = error.localizedDescription
        alert.runModal()
    }
}

private struct MenuBarFeedbackStrip: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.agentScreenLanguage) private var language

    let tone: StudioStatusTone
    let message: String
    let revealURL: URL?
    let onDismiss: () -> Void

    var body: some View {
        let palette = StudioPalette.resolved(for: colorScheme)

        HStack(spacing: 6) {
            Circle()
                .fill(tone.foreground(in: palette))
                .frame(width: 6, height: 6)
                .accessibilityHidden(true)

            Text(verbatim: message)
                .font(StudioTypography.caption)
                .foregroundStyle(palette.inkPrimary.color)
                .lineLimit(2)

            Spacer(minLength: 4)

            if let revealURL {
                Button(ui("Reveal", language: language)) {
                    NSWorkspace.shared.activateFileViewerSelecting([revealURL])
                }
                .buttonStyle(.plain)
                .font(StudioTypography.caption)
                .foregroundStyle(palette.accentInk.color)
            }

            Button(action: onDismiss) {
                Image(systemName: "xmark")
                    .font(.system(size: 9.5, weight: .semibold))
                    .foregroundStyle(palette.inkSecondary.color)
                    .frame(width: 18, height: 18)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(ui("Dismiss", language: language))
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .frame(width: StudioWindowSize.menuBarWidth)
        .background(tone.softBackground(in: palette))
        .overlay(alignment: .top) {
            Rectangle().fill(palette.borderHairline.color).frame(height: 1)
        }
    }
}
