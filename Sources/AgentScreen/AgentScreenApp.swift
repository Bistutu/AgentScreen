import AppKit
import Combine
import DisplayCore
import SwiftUI
import UniformTypeIdentifiers

private let localizationBundle: Bundle = {
    if let url = Bundle.main.url(forResource: "AgentScreen_AgentScreen", withExtension: "bundle"),
       let bundle = Bundle(url: url) { return bundle }
    return .module
}()

func ui(_ key: String.LocalizationValue) -> String {
    String(localized: key, bundle: localizationBundle)
}

func uiFormat(_ key: String, _ args: CVarArg...) -> String {
    let format = localizationBundle.localizedString(forKey: key, value: nil, table: nil)
    return String(format: format, arguments: args)
}

enum Palette {
    static let canvas = Color(red: 0.043, green: 0.066, blue: 0.086)
    static let panel = Color(red: 0.075, green: 0.109, blue: 0.137)
    static let stage = Color(red: 0.055, green: 0.086, blue: 0.11)
    static let elevated = Color(red: 0.10, green: 0.145, blue: 0.18)
    static let line = Color(red: 0.16, green: 0.22, blue: 0.26)
    static let text = Color(red: 0.92, green: 0.96, blue: 0.96)
    static let dim = Color(red: 0.62, green: 0.72, blue: 0.75)
    static let mint = Color(red: 0.58, green: 0.94, blue: 0.76)
    static let warning = Color(red: 1, green: 0.74, blue: 0.52)
    static let danger = Color(red: 0.96, green: 0.45, blue: 0.45)
}

struct AgentScreenMark: View {
    var size: CGFloat = 34

    var body: some View {
        let scale = size / 34.0
        ZStack {
            RoundedRectangle(cornerRadius: 9 * scale).fill(Palette.mint)
            RoundedRectangle(cornerRadius: 2.5 * scale)
                .stroke(Palette.canvas.opacity(0.50), lineWidth: max(1.0, 1.4 * scale))
                .frame(width: 17 * scale, height: 12 * scale)
                .offset(x: -3.5 * scale, y: -3 * scale)
            RoundedRectangle(cornerRadius: 2.5 * scale)
                .fill(Palette.canvas)
                .frame(width: 17 * scale, height: 12 * scale)
                .offset(x: 3.5 * scale, y: 3 * scale)
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

enum DisplayLayoutMode: String, CaseIterable, Equatable {
    case stage
    case wall
}

struct ToastMessage: Identifiable, Equatable {
    let id = UUID()
    let text: String
    let systemImage: String
    let isWarning: Bool
}

@MainActor
final class Dashboard: ObservableObject {
    @Published private(set) var sessions: [DisplaySession]?
    @Published private(set) var doctor: DisplayDoctor?
    @Published private(set) var localScreenRecordingGranted: Bool = SystemPermissions.screenRecordingGranted
    @Published private(set) var localAccessibilityGranted: Bool = SystemPermissions.accessibilityGranted
    @Published private(set) var failure: DisplayFailure?
    @Published private(set) var backgroundFailure: DisplayFailure?
    @Published private(set) var creating = false
    @Published private(set) var savingScreenshots: Set<UUID> = []
    @Published private(set) var movingWindow = false
    @Published private(set) var toast: ToastMessage?
    @Published var newDisplay = false
    @Published var selectedSessionID: UUID?
    @Published var layoutMode: DisplayLayoutMode = .stage
    @Published var showSidebar = true
    @Published var stageFPS = 30
    @Published var stageNativeSize = false
    @Published var stageShowsCursor = false
    @Published var pendingCloseSession: DisplaySession?
    @Published var showMoveWindowPopover = false
    @Published var showStreamSettingsPopover = false
    @Published var actionFailure: String?
    @Published private(set) var popoutSessionIDs: Set<UUID> = []

    let streamHub = DisplayStreamHub()
    let previews: PreviewWindows

    private var refreshTicket = 0
    private var activeRefreshTask: Task<Void, Never>?
    private var inFlightRefreshCount = 0
    private var pendingPreferredSelection: UUID?
    private var dashboardVisible = false
    private var pollingTask: Task<Void, Never>?
    private var toastTask: Task<Void, Never>?
    private var cancellables: Set<AnyCancellable> = []

    init() {
        self.previews = PreviewWindows(hub: streamHub)

        streamHub.onPausedChanged = { [weak self] in
            Task { @MainActor [weak self] in
                self?.objectWillChange.send()
            }
        }

        previews.$openSessionIDs
            .sink { [weak self] _ in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    let current = self.previews.openSessionIDs
                    if self.popoutSessionIDs != current {
                        self.popoutSessionIDs = current
                    }
                    self.updatePollingState()
                }
            }
            .store(in: &cancellables)

        NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)
            .sink { [weak self] _ in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    self.refreshLocalPermissions()
                    await self.refresh(startIfNeeded: false, includeDoctor: true)
                }
            }
            .store(in: &cancellables)
    }

    deinit {
        pollingTask?.cancel()
        toastTask?.cancel()
        activeRefreshTask?.cancel()
    }

    var selectedSession: DisplaySession? {
        sessions?.first(where: { $0.id == selectedSessionID }) ?? sessions?.first
    }

    var canCreateDisplay: Bool {
        (sessions?.count ?? 0) < DisplayRegistry.maximumDisplays && (sessions != nil || failure == nil)
    }

    var stageSinkConfig: DisplayStreamSinkConfig {
        DisplayStreamSinkConfig(
            maxEdge: stageNativeSize ? nil : 1600,
            fps: stageFPS,
            showsCursor: stageShowsCursor
        )
    }

    var hasDaemonRecordingMismatch: Bool {
        localScreenRecordingGranted && doctor?.screenRecordingGranted == false
    }

    var hasDaemonAccessibilityMismatch: Bool {
        localAccessibilityGranted && doctor?.accessibilityGranted == false
    }

    var isSelectedStreamPaused: Bool {
        selectedSession.flatMap { streamHub.existingStream(for: $0.id)?.paused } ?? false
    }

    func isSavingScreenshot(_ session: DisplaySession?) -> Bool {
        guard let id = session?.id else { return false }
        return savingScreenshots.contains(id)
    }

    func setDashboardVisible(_ visible: Bool) {
        let wasVisible = dashboardVisible
        dashboardVisible = visible
        updatePollingState()
        if visible && !wasVisible {
            refreshLocalPermissions()
            let needStart = (sessions == nil)
            Task { [weak self] in
                await self?.refresh(startIfNeeded: needStart, includeDoctor: true)
            }
        }
    }

    func refreshLocalPermissions() {
        let recording = SystemPermissions.screenRecordingGranted
        if localScreenRecordingGranted != recording {
            localScreenRecordingGranted = recording
        }
        let accessibility = SystemPermissions.accessibilityGranted
        if localAccessibilityGranted != accessibility {
            localAccessibilityGranted = accessibility
        }
    }

    func refresh(
        startIfNeeded: Bool = true,
        preferredSelection: UUID? = nil,
        includeDoctor: Bool = false
    ) async {
        if let preferredSelection {
            pendingPreferredSelection = preferredSelection
        }
        refreshTicket += 1
        let ticket = refreshTicket
        inFlightRefreshCount += 1

        let task = Task { @MainActor [weak self] in
            guard let self else { return }
            defer {
                self.inFlightRefreshCount = max(0, self.inFlightRefreshCount - 1)
                if self.refreshTicket == ticket {
                    self.activeRefreshTask = nil
                }
            }

            let previousRecording = self.localScreenRecordingGranted
            let previousAccessibility = self.localAccessibilityGranted
            self.refreshLocalPermissions()
            let permissionsChanged =
                previousRecording != self.localScreenRecordingGranted ||
                previousAccessibility != self.localAccessibilityGranted
            let shouldFetchDoctor = includeDoctor || self.doctor == nil || permissionsChanged

            do {
                let response = try await Self.call(DisplayRequest(.list), startIfNeeded: startIfNeeded)
                guard ticket == self.refreshTicket, !Task.isCancelled else { return }
                let updated = response.sessions ?? []

                if shouldFetchDoctor {
                    if let doctorReply = try? await Self.call(DisplayRequest(.doctor), startIfNeeded: false),
                       ticket == self.refreshTicket, !Task.isCancelled {
                        self.doctor = doctorReply.doctor
                    }
                    guard ticket == self.refreshTicket, !Task.isCancelled else { return }
                }

                let preferred = self.pendingPreferredSelection
                self.pendingPreferredSelection = nil
                self.sessions = updated
                self.selectedSessionID = DisplayUXMath.nextSelectedSessionID(
                    current: self.selectedSessionID,
                    sessions: updated,
                    preferred: preferred
                )
                if updated.count < 2 && self.layoutMode == .wall {
                    self.layoutMode = .stage
                }
                self.streamHub.reconcile(with: updated)
                self.previews.reconcile(with: updated)
                self.popoutSessionIDs = self.previews.openSessionIDs
                self.failure = nil
                self.backgroundFailure = nil
            } catch {
                guard ticket == self.refreshTicket, !Task.isCancelled else { return }
                let displayError = (error as? DisplayFailure) ?? DisplayFailure(.transport, error.localizedDescription)
                if self.sessions == nil {
                    self.failure = displayError
                } else {
                    self.backgroundFailure = displayError
                }
            }
        }
        activeRefreshTask = task
        await task.value

        while ticket != refreshTicket, let newer = activeRefreshTask, !Task.isCancelled {
            let currentTicket = refreshTicket
            await newer.value
            if currentTicket == refreshTicket {
                break
            }
        }
    }

    @discardableResult
    func create(name: String, size: PixelSize, ttl: Int? = nil) async throws -> DisplaySession {
        creating = true
        defer { creating = false }

        var request = DisplayRequest(.create)
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        request.name = trimmed.isEmpty ? nil : trimmed
        request.size = size
        request.ttl = ttl

        let response = try await Self.call(request)
        guard let created = response.session else {
            throw DisplayFailure(.unavailable, "AgentScreen did not return the new display.")
        }
        selectedSessionID = created.id
        layoutMode = .stage
        await refresh(preferredSelection: created.id)
        showToast(uiFormat("Created %@", created.name), systemImage: "checkmark.circle.fill")
        return created
    }

    func quickCreate(size: PixelSize) async {
        guard !creating, canCreateDisplay else { return }
        do {
            _ = try await create(name: "", size: size, ttl: nil)
        } catch {
            actionFailure = error.localizedDescription
        }
    }

    func close(_ session: DisplaySession) async throws {
        var request = DisplayRequest(.close)
        request.id = session.id
        do {
            _ = try await Self.call(request)
        } catch let error as DisplayFailure where error.code == .notFound {
            if pendingCloseSession?.id == session.id { pendingCloseSession = nil }
            await refresh(startIfNeeded: false)
            return
        }
        if pendingCloseSession?.id == session.id {
            pendingCloseSession = nil
        }
        await refresh(startIfNeeded: false)
        showToast(uiFormat("Closed %@", session.name), systemImage: "xmark.circle.fill")
    }

    func recreate(_ session: DisplaySession) async throws {
        creating = true
        defer { creating = false }

        var closeRequest = DisplayRequest(.close)
        closeRequest.id = session.id
        do {
            _ = try await Self.call(closeRequest)
        } catch let error as DisplayFailure where error.code == .notFound {
            // Session already removed; proceed to recreate it.
        }

        do {
            var createRequest = DisplayRequest(.create)
            createRequest.name = session.name
            createRequest.size = session.size
            let response = try await Self.call(createRequest)
            guard let created = response.session else {
                throw DisplayFailure(.unavailable, "AgentScreen did not return the new display.")
            }
            selectedSessionID = created.id
            layoutMode = .stage
            await refresh(preferredSelection: created.id)
            showToast(uiFormat("Recreated %@", created.name), systemImage: "arrow.clockwise.circle.fill")
        } catch {
            await refresh(startIfNeeded: false)
            throw error
        }
    }

    func renew(_ session: DisplaySession, adding seconds: Int) async throws {
        let newTTL = DisplayUXMath.extendedTTL(currentExpiresAt: session.expiresAt, adding: seconds)
        var request = DisplayRequest(.renew)
        request.id = session.id
        request.ttl = newTTL
        _ = try await Self.call(request)
        await refresh(startIfNeeded: false, preferredSelection: session.id)
        let deltaLabel = seconds >= 3600
            ? uiFormat("+%@h", String(seconds / 3600))
            : uiFormat("+%@m", String(max(1, seconds / 60)))
        showToast(uiFormat("Extended lease %@", deltaLabel), systemImage: "clock.badge.checkmark")
    }

    func showPreview(_ session: DisplaySession) {
        let sessionID = session.id
        previews.open(
            session,
            onScreenshotSave: { [weak self] in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    let target = self.sessions?.first(where: { $0.id == sessionID }) ?? session
                    do {
                        try await self.screenshot(target)
                    } catch {
                        self.actionFailure = error.localizedDescription
                    }
                }
            },
            onScreenshotCopy: { [weak self] in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    let target = self.sessions?.first(where: { $0.id == sessionID }) ?? session
                    do {
                        try await self.copyScreenshot(target)
                    } catch {
                        self.actionFailure = error.localizedDescription
                    }
                }
            },
            onFocusMain: { [weak self] in
                Task { @MainActor [weak self] in
                    self?.focusSessionInStudio(sessionID)
                }
            }
        )
        popoutSessionIDs = previews.openSessionIDs
        updatePollingState()
    }

    func focusSessionInStudio(_ id: UUID) {
        selectedSessionID = id
        layoutMode = .stage
        focusMainWindow()
    }

    func focusMainWindow() {
        if let mainWindow = NSApp.windows.first(where: { $0.title == "AgentScreen" }) {
            if mainWindow.isMiniaturized {
                mainWindow.deminiaturize(nil)
            }
            mainWindow.makeKeyAndOrderFront(nil)
        }
        NSApp.activate(ignoringOtherApps: true)
    }

    func openMoveWindowPopover(for sessionID: UUID? = nil) {
        if let sessionID {
            selectedSessionID = sessionID
        }
        guard selectedSession?.online == true else { return }
        if layoutMode != .stage {
            layoutMode = .stage
            Task { @MainActor [weak self] in
                await Task.yield()
                guard let self, self.selectedSession?.online == true else { return }
                self.showMoveWindowPopover = true
            }
        } else {
            showMoveWindowPopover = true
        }
    }

    func screenshot(_ session: DisplaySession) async throws {
        guard !savingScreenshots.contains(session.id) else { return }
        savingScreenshots.insert(session.id)
        defer { savingScreenshots.remove(session.id) }

        let picker = NSSavePanel()
        picker.allowedContentTypes = [.png]
        picker.nameFieldStringValue = "\(DisplayUXMath.sanitizedFilename(session.name)).png"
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
        showToast(uiFormat("Saved %@", url.lastPathComponent), systemImage: "checkmark.circle.fill")
    }

    func copyScreenshot(_ session: DisplaySession) async throws {
        guard !savingScreenshots.contains(session.id) else { return }
        savingScreenshots.insert(session.id)
        defer { savingScreenshots.remove(session.id) }

        var request = DisplayRequest(.screenshot)
        request.id = session.id
        let result = try await Self.call(request)
        guard let png = result.png, !png.isEmpty else {
            throw DisplayFailure(.captureFailed, "The screenshot did not return image data.")
        }

        let item = NSPasteboardItem()
        item.setData(png, forType: .png)
        if let image = NSImage(data: png), let tiff = image.tiffRepresentation {
            item.setData(tiff, forType: .tiff)
        }
        let pasteboard = NSPasteboard.general
        pasteboard.clearContents()
        pasteboard.writeObjects([item])
        showToast(ui("Screenshot copied"), systemImage: "doc.on.clipboard")
    }

    func moveWindow(_ window: MovableWindow, to session: DisplaySession) async throws {
        guard !movingWindow else { return }
        movingWindow = true
        defer { movingWindow = false }

        var request = DisplayRequest(.move)
        request.id = session.id
        request.pid = window.pid
        if let axIndex = window.axIndex {
            request.window = axIndex
        } else if let title = window.title, !title.isEmpty {
            request.name = title
        }
        _ = try await Self.call(request)
        showToast(uiFormat("Moved %@ to %@", window.appName, session.name), systemImage: "macwindow.on.rectangle")
    }

    func restartDaemonIfIdle() async throws {
        guard (sessions ?? []).isEmpty else {
            throw DisplayFailure(.busy, ui("Close active displays before restarting the background service."))
        }
        _ = try? await Self.call(DisplayRequest(.stop), startIfNeeded: false)
        try await Task.sleep(for: .milliseconds(450))
        await refresh(startIfNeeded: true, includeDoctor: true)
        showToast(ui("Background service restarted"), systemImage: "arrow.clockwise.circle.fill")
    }

    func retryAllStreams() {
        refreshLocalPermissions()
        streamHub.retryAll()
        Task { [weak self] in
            await self?.refresh(startIfNeeded: false, includeDoctor: true)
        }
    }

    func selectDisplay(at index: Int) {
        guard let sessions, sessions.indices.contains(index) else { return }
        selectedSessionID = sessions[index].id
        layoutMode = .stage
    }

    func setPaused(_ paused: Bool, for session: DisplaySession) {
        guard session.online else { return }
        let stream = streamHub.stream(for: session)
        guard stream.paused != paused else { return }
        objectWillChange.send()
        stream.paused = paused
        showToast(
            paused ? ui("Live view paused") : ui("Live view resumed"),
            systemImage: paused ? "pause.fill" : "play.fill"
        )
    }

    func togglePaused(for session: DisplaySession) {
        guard session.online else { return }
        let stream = streamHub.stream(for: session)
        setPaused(!stream.paused, for: session)
    }

    func toggleSelectedStreamPaused() {
        guard let selected = selectedSession, selected.online else { return }
        togglePaused(for: selected)
    }

    func showToast(_ text: String, systemImage: String = "checkmark.circle.fill", isWarning: Bool = false) {
        toastTask?.cancel()
        let message = ToastMessage(text: text, systemImage: systemImage, isWarning: isWarning)
        toast = message
        toastTask = Task { [weak self] in
            do {
                try await Task.sleep(for: .milliseconds(2600))
            } catch {
                return
            }
            guard !Task.isCancelled, let self, self.toast?.id == message.id else { return }
            self.toast = nil
        }
    }

    func copySessionID(_ session: DisplaySession) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(session.id.uuidString, forType: .string)
        showToast(ui("Session ID copied"), systemImage: "doc.on.doc")
    }

    func copyCLISnippet(_ text: String, label: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
        showToast(uiFormat("Copied %@", label), systemImage: "terminal")
    }

    #if DEBUG
    var stageHasStream: Bool {
        selectedSession.flatMap { streamHub.existingStream(for: $0.id)?.hasStream } ?? false
    }

    var stagePresentedSize: PixelSize? {
        selectedSession.flatMap { streamHub.existingStream(for: $0.id)?.presentedSize }
    }

    var hasAnyEmbeddedStream: Bool {
        streamHub.hasAnyActiveStream
    }

    var activeStreamCount: Int {
        streamHub.activeStreamCount
    }
    #endif

    private func updatePollingState() {
        let shouldKeepAlive = dashboardVisible || !previews.openSessionIDs.isEmpty
        if shouldKeepAlive {
            guard pollingTask == nil else { return }
            pollingTask = Task { [weak self] in
                while !Task.isCancelled {
                    do {
                        try await Task.sleep(for: .seconds(2))
                    } catch {
                        break
                    }
                    guard !Task.isCancelled, let self else { break }
                    if (self.dashboardVisible || self.previews.hasVisibleWindow)
                        && self.inFlightRefreshCount == 0
                        && !self.creating {
                        await self.refresh(startIfNeeded: false)
                    } else if !self.dashboardVisible && self.previews.openSessionIDs.isEmpty {
                        break
                    }
                }
                if let self, !Task.isCancelled {
                    self.pollingTask = nil
                }
            }
        } else {
            pollingTask?.cancel()
            pollingTask = nil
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
        .defaultSize(width: 1020, height: 640)
        .windowResizability(.contentMinSize)
        .commands {
            CommandGroup(replacing: .newItem) {
                Button(ui("New display")) {
                    model.newDisplay = true
                }
                .keyboardShortcut("n", modifiers: .command)
                .disabled(!model.canCreateDisplay)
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
