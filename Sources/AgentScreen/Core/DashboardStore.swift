import AppKit
import Combine
import DisplayCore
import Foundation
import UniformTypeIdentifiers
import os

public enum DaemonConnectionState: Equatable, Sendable {
    case connecting
    case connected(DisplayDoctor)
    case reconnecting(attempt: Int)
    case offline(DisplayFailure)

    public var isConnected: Bool {
        if case .connected = self { return true }
        return false
    }

    public var isOffline: Bool {
        if case .offline = self { return true }
        return false
    }

    public var failure: DisplayFailure? {
        if case .offline(let err) = self { return err }
        return nil
    }
}

public enum DisplayLayoutMode: String, CaseIterable, Equatable, Sendable {
    case stage
    case wall
}

public struct ToastMessage: Identifiable, Equatable, Sendable {
    public let id = UUID()
    public let text: String
    public let systemImage: String
    public let isWarning: Bool

    public init(text: String, systemImage: String = "checkmark.circle.fill", isWarning: Bool = false) {
        self.text = text
        self.systemImage = systemImage
        self.isWarning = isWarning
    }
}

/// Primary `@MainActor` application store driving AgentScreen's Stage/Wall Studio,
/// pop-out preview windows, permissions readiness, and zero-polling push `subscribe` sync.
@MainActor
public final class Dashboard: ObservableObject {
    @Published public private(set) var connectionState: DaemonConnectionState = .connecting
    @Published public private(set) var sessions: [DisplaySession]?
    @Published public private(set) var doctor: DisplayDoctor?
    @Published public private(set) var localScreenRecordingGranted: Bool
    @Published public private(set) var localAccessibilityGranted: Bool
    @Published public private(set) var failure: DisplayFailure?
    @Published public private(set) var backgroundFailure: DisplayFailure?
    @Published public private(set) var creating = false
    @Published public private(set) var savingScreenshots: Set<UUID> = []
    @Published public private(set) var movingWindow = false
    @Published public private(set) var toast: ToastMessage?
    @Published public private(set) var lastRevision: UInt64 = 0
    @Published public var newDisplay = false
    @Published public var permissionsSheetPresented = false
    @Published public var selectedSessionID: UUID?
    @Published public var layoutMode: DisplayLayoutMode = .stage
    @Published public var showSidebar = true
    @Published public var stageFPS = 30
    @Published public var stageNativeSize = false
    @Published public var stageShowsCursor = false
    @Published public var pendingCloseSession: DisplaySession?
    @Published public var showMoveWindowPopover = false
    @Published public var showStreamSettingsPopover = false
    @Published public var actionFailure: String?
    @Published public private(set) var popoutSessionIDs: Set<UUID> = []

    public let backendKind: BackendKind
    public let isFixtureMode: Bool
    public let streamHub: DisplayStreamHub
    let previews: PreviewWindows

    private let client: any AgentScreenClientProtocol
    private let permissions: any PermissionProviding

    private struct TaskHandles {
        var activeRefreshTask: Task<Void, Never>?
        var subscriptionTask: Task<Void, Never>?
        var toastTask: Task<Void, Never>?
    }

    private let tasks = OSAllocatedUnfairLock<TaskHandles>(initialState: TaskHandles())
    private var refreshTicket = 0
    private var pendingPreferredSelection: UUID?
    private var dashboardVisible = false
    private var subscriptionStarted = false
    private var cancellables: Set<AnyCancellable> = []

    public init(
        client: any AgentScreenClientProtocol,
        captureProvider: any FrameCaptureProvider,
        permissions: any PermissionProviding,
        backendKind: BackendKind = .macos,
        isFixtureMode: Bool = false
    ) {
        self.client = client
        self.permissions = permissions
        self.backendKind = backendKind
        self.isFixtureMode = isFixtureMode
        self.localScreenRecordingGranted = permissions.screenRecordingStatus().isAuthorized
        self.localAccessibilityGranted = permissions.accessibilityStatus().isAuthorized
        self.streamHub = DisplayStreamHub(
            captureProvider: captureProvider,
            permissions: permissions,
            isMock: backendKind == .mock,
            isFixtureMode: isFixtureMode
        )
        self.previews = PreviewWindows(hub: streamHub)

        guard !isFixtureMode else { return }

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
                    self.updateSubscriptionState()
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

    public convenience init(backendKind: BackendKind? = nil) {
        let resolved = BackendFactory.resolveBackendKind(explicit: backendKind)
        let components = BackendFactory.makeComponents(kind: resolved)
        if let local = try? LocalAgentScreenClient(backendOverride: resolved) {
            self.init(
                client: local,
                captureProvider: components.capture,
                permissions: components.permissions,
                backendKind: resolved
            )
        } else {
            let fallback = InMemoryAgentScreenClient(
                service: DisplayService(components: components),
                mockEngine: components.mockEngine
            )
            self.init(
                client: fallback,
                captureProvider: components.capture,
                permissions: components.permissions,
                backendKind: resolved
            )
        }
    }

    deinit {
        let handles = tasks.withLock { current -> TaskHandles in
            defer { current = TaskHandles() }
            return current
        }
        handles.subscriptionTask?.cancel()
        handles.toastTask?.cancel()
        handles.activeRefreshTask?.cancel()
    }

    // MARK: - Computed Properties

    public var selectedSession: DisplaySession? {
        sessions?.first(where: { $0.id == selectedSessionID }) ?? sessions?.first
    }

    public var isAtCapacity: Bool {
        (sessions?.count ?? 0) >= DisplayRegistry.maximumDisplays
    }

    public var canCreateDisplay: Bool {
        !creating
            && !isAtCapacity
            && (sessions != nil || failure == nil)
            && !connectionState.isOffline
    }

    public var stageSinkConfig: DisplayStreamSinkConfig {
        DisplayStreamSinkConfig(
            maxEdge: stageNativeSize ? nil : 1600,
            fps: stageFPS,
            showsCursor: stageShowsCursor
        )
    }

    public var hasDaemonRecordingMismatch: Bool {
        localScreenRecordingGranted && doctor?.screenRecordingGranted == false
    }

    public var hasDaemonAccessibilityMismatch: Bool {
        localAccessibilityGranted && doctor?.accessibilityGranted == false
    }

    public var isSelectedStreamPaused: Bool {
        selectedSession.flatMap { streamHub.existingStream(for: $0.id)?.paused } ?? false
    }

    public func isSavingScreenshot(_ session: DisplaySession?) -> Bool {
        guard let id = session?.id else { return false }
        return savingScreenshots.contains(id)
    }

    // MARK: - Lifecycle & Zero-Polling Push Sync

    public func setDashboardVisible(_ visible: Bool) {
        guard !isFixtureMode else { return }
        let wasVisible = dashboardVisible
        dashboardVisible = visible
        updateSubscriptionState()
        if visible && !wasVisible {
            refreshLocalPermissions()
            let needStart = (sessions == nil)
            Task { [weak self] in
                await self?.refresh(startIfNeeded: needStart, includeDoctor: true)
            }
        }
    }

    public func startSubscription() {
        guard !isFixtureMode, !subscriptionStarted else { return }
        subscriptionStarted = true
        beginSubscriptionLoop()
    }

    public func stopSubscription() {
        subscriptionStarted = false
        let sub = tasks.withLock { state -> Task<Void, Never>? in
            defer { state.subscriptionTask = nil }
            return state.subscriptionTask
        }
        sub?.cancel()
    }

    public func reconnect() async {
        stopSubscription()
        connectionState = .connecting
        await refresh(startIfNeeded: true, includeDoctor: true)
        if dashboardVisible || !previews.openSessionIDs.isEmpty {
            startSubscription()
        }
    }

    public func refreshLocalPermissions() {
        let recording = permissions.screenRecordingStatus().isAuthorized
        if localScreenRecordingGranted != recording {
            localScreenRecordingGranted = recording
        }
        let accessibility = permissions.accessibilityStatus().isAuthorized
        if localAccessibilityGranted != accessibility {
            localAccessibilityGranted = accessibility
        }
    }

    public func requestScreenRecordingPermission() {
        permissions.requestScreenRecording()
        refreshLocalPermissions()
        Task { [weak self] in
            await self?.refresh(startIfNeeded: false, includeDoctor: true)
        }
    }

    public func requestAccessibilityPermission() {
        permissions.requestAccessibility()
        refreshLocalPermissions()
        Task { [weak self] in
            await self?.refresh(startIfNeeded: false, includeDoctor: true)
        }
    }

    /// Monotonic revision fast-path diff: skips array mutation and SwiftUI invalidation when unchanged.
    @discardableResult
    public func applyEvent(_ event: DisplayEvent) -> Bool {
        applySnapshot(
            sessions: event.sessions,
            revision: event.revision,
            doctor: event.doctor,
            preferredSelection: pendingPreferredSelection
        )
    }

    @discardableResult
    private func applySnapshot(
        sessions updated: [DisplaySession],
        revision: UInt64,
        doctor newDoctor: DisplayDoctor?,
        preferredSelection: UUID?
    ) -> Bool {
        // O(1) no-op short-circuit before mutating any @Published property.
        if revision > 0,
           revision == lastRevision,
           preferredSelection == nil,
           let currentSessions = sessions,
           currentSessions.count == updated.count,
           failure == nil,
           backgroundFailure == nil {
            if let newDoctor {
                if doctor == newDoctor && connectionState.isConnected {
                    return false
                }
            } else {
                return false
            }
        }

        if let newDoctor {
            if doctor != newDoctor {
                doctor = newDoctor
            }
            let nextState = DaemonConnectionState.connected(newDoctor)
            if connectionState != nextState {
                connectionState = nextState
            }
        } else if let existingDoctor = doctor, !connectionState.isConnected {
            connectionState = .connected(existingDoctor)
        }

        if failure != nil { failure = nil }
        if backgroundFailure != nil { backgroundFailure = nil }

        let preferred = preferredSelection
        if preferred != nil {
            pendingPreferredSelection = nil
        }

        if revision > 0 && revision == lastRevision && sessions != nil && preferred == nil {
            return false
        }
        if revision > 0 {
            lastRevision = revision
        }

        let sessionsChanged = (sessions != updated)
        if sessionsChanged {
            sessions = updated
        }

        let nextSelected = DisplayUXMath.nextSelectedSessionID(
            current: selectedSessionID,
            sessions: updated,
            preferred: preferred
        )
        if selectedSessionID != nextSelected {
            selectedSessionID = nextSelected
        }
        if updated.count < 2 && layoutMode == .wall {
            layoutMode = .stage
        }

        if sessionsChanged {
            streamHub.reconcile(with: updated)
            previews.reconcile(with: updated)
            let openIDs = previews.openSessionIDs
            if popoutSessionIDs != openIDs {
                popoutSessionIDs = openIDs
            }
        }
        return sessionsChanged
    }

    public func refresh(
        startIfNeeded: Bool = true,
        preferredSelection: UUID? = nil,
        includeDoctor: Bool = false
    ) async {
        guard !isFixtureMode else { return }
        if let preferredSelection {
            pendingPreferredSelection = preferredSelection
        }
        refreshTicket += 1
        let ticket = refreshTicket

        let task = Task { @MainActor [weak self] in
            guard let self else { return }
            defer {
                if self.refreshTicket == ticket {
                    self.tasks.withLock { $0.activeRefreshTask = nil }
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
                let listed = try await self.client.list(startIfNeeded: startIfNeeded)
                guard ticket == self.refreshTicket, !Task.isCancelled else { return }

                var fetchedDoctor: DisplayDoctor? = nil
                if shouldFetchDoctor {
                    if let doc = try? await self.client.doctor(),
                       ticket == self.refreshTicket, !Task.isCancelled {
                        fetchedDoctor = doc
                    }
                    guard ticket == self.refreshTicket, !Task.isCancelled else { return }
                }

                _ = self.applySnapshot(
                    sessions: listed.sessions,
                    revision: listed.revision,
                    doctor: fetchedDoctor,
                    preferredSelection: self.pendingPreferredSelection
                )
            } catch {
                guard ticket == self.refreshTicket, !Task.isCancelled else { return }
                let displayError = (error as? DisplayFailure) ?? DisplayFailure(.transport, error.localizedDescription, retryable: true)
                self.connectionState = .offline(displayError)
                if self.sessions == nil {
                    self.failure = displayError
                } else {
                    self.backgroundFailure = displayError
                }
            }
        }
        tasks.withLock { $0.activeRefreshTask = task }
        await task.value

        while ticket != refreshTicket,
              let newer = tasks.withLock({ $0.activeRefreshTask }),
              !Task.isCancelled {
            let currentTicket = refreshTicket
            await newer.value
            if currentTicket == refreshTicket {
                break
            }
        }
    }

    private func updateSubscriptionState() {
        let shouldKeepAlive = dashboardVisible || !previews.openSessionIDs.isEmpty
        if shouldKeepAlive {
            startSubscription()
        } else {
            stopSubscription()
        }
    }

    private func beginSubscriptionLoop() {
        let existing = tasks.withLock { $0.subscriptionTask }
        existing?.cancel()

        let subTask = Task { @MainActor [weak self] in
            var attempt = 0
            while !Task.isCancelled {
                guard let self else { return }
                if attempt == 0 && !self.connectionState.isConnected {
                    self.connectionState = .connecting
                } else if attempt > 0 {
                    self.connectionState = .reconnecting(attempt: attempt)
                }

                do {
                    let stream = self.client.subscribe()
                    for try await event in stream {
                        if Task.isCancelled { return }
                        attempt = 0
                        self.applyEvent(event)
                        if event.kind == .stopping {
                            break
                        }
                    }
                    attempt += 1
                } catch is CancellationError {
                    return
                } catch {
                    attempt += 1
                    let displayError = (error as? DisplayFailure) ?? DisplayFailure(.transport, error.localizedDescription, retryable: true)
                    if attempt >= 3 {
                        self.connectionState = .offline(displayError)
                        if self.sessions == nil {
                            self.failure = displayError
                        } else {
                            self.backgroundFailure = displayError
                        }
                    } else {
                        self.connectionState = .reconnecting(attempt: attempt)
                    }
                }

                // Exponential backoff: 100ms, 200ms, 400ms, 800ms, capped at 2s.
                let delayMs = min(2000, 100 * (1 << min(attempt - 1, 5)))
                do {
                    try await Task.sleep(for: .milliseconds(delayMs))
                } catch {
                    return
                }
            }
        }
        tasks.withLock { $0.subscriptionTask = subTask }
    }

    // MARK: - Display Actions

    @discardableResult
    public func create(
        name: String,
        size: PixelSize,
        ttl: Int? = nil,
        hiDPI: Bool = false
    ) async throws -> DisplaySession {
        creating = true
        defer { creating = false }

        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        let created = try await client.create(
            name: trimmed.isEmpty ? nil : trimmed,
            size: size,
            ttl: ttl,
            hiDPI: hiDPI
        )
        selectedSessionID = created.id
        layoutMode = .stage
        await refresh(preferredSelection: created.id)
        showToast(uiFormat("Created %@", created.name), systemImage: "checkmark.circle.fill")
        return created
    }

    public func quickCreate(size: PixelSize) async {
        guard !creating, canCreateDisplay else { return }
        do {
            _ = try await create(name: "", size: size, ttl: nil)
        } catch {
            actionFailure = error.localizedDescription
        }
    }

    public func close(_ session: DisplaySession) async throws {
        do {
            _ = try await client.close(id: session.id)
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

    public func closeAll() async throws {
        _ = try await client.closeAll()
        pendingCloseSession = nil
        await refresh(startIfNeeded: false)
    }

    public func recreate(_ session: DisplaySession) async throws {
        creating = true
        defer { creating = false }

        do {
            _ = try await client.close(id: session.id)
        } catch let error as DisplayFailure where error.code == .notFound {
            // Session already removed; proceed to recreate it.
        }

        do {
            let created = try await client.create(
                name: session.name,
                size: session.size,
                ttl: nil,
                hiDPI: session.isHiDPI
            )
            selectedSessionID = created.id
            layoutMode = .stage
            await refresh(preferredSelection: created.id)
            showToast(uiFormat("Recreated %@", created.name), systemImage: "arrow.clockwise.circle.fill")
        } catch {
            await refresh(startIfNeeded: false)
            throw error
        }
    }

    public func renew(_ session: DisplaySession, adding seconds: Int) async throws {
        let newTTL = DisplayUXMath.extendedTTL(currentExpiresAt: session.expiresAt, adding: seconds)
        _ = try await client.renew(id: session.id, ttl: newTTL)
        await refresh(startIfNeeded: false, preferredSelection: session.id)
        let deltaLabel = seconds >= 3600
            ? uiFormat("+%@h", String(seconds / 3600))
            : uiFormat("+%@m", String(max(1, seconds / 60)))
        showToast(uiFormat("Extended lease %@", deltaLabel), systemImage: "clock.badge.checkmark")
    }

    public func renew(_ session: DisplaySession, ttl: Int?) async throws {
        _ = try await client.renew(id: session.id, ttl: ttl)
        await refresh(startIfNeeded: false, preferredSelection: session.id)
    }

    public func showPreview(_ session: DisplaySession) {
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
        updateSubscriptionState()
    }

    public func focusSessionInStudio(_ id: UUID) {
        selectedSessionID = id
        layoutMode = .stage
        focusMainWindow()
    }

    public func focusMainWindow() {
        if let mainWindow = NSApp.windows.first(where: { $0.title == "AgentScreen" }) {
            if mainWindow.isMiniaturized {
                mainWindow.deminiaturize(nil)
            }
            mainWindow.makeKeyAndOrderFront(nil)
        }
        NSApp.activate(ignoringOtherApps: true)
    }

    public func openMoveWindowPopover(for sessionID: UUID? = nil) {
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

    public func screenshot(_ session: DisplaySession) async throws {
        guard !savingScreenshots.contains(session.id) else { return }
        savingScreenshots.insert(session.id)
        defer { savingScreenshots.remove(session.id) }

        // Activate AgentScreen before presenting NSSavePanel so macOS never buries the dialog.
        NSApp.activate(ignoringOtherApps: true)
        let picker = NSSavePanel()
        picker.allowedContentTypes = [.png]
        picker.nameFieldStringValue = "\(DisplayUXMath.sanitizedFilename(session.name)).png"
        guard await picker.begin() == .OK, let url = picker.url else { return }

        let result = try await client.screenshot(id: session.id, outputPath: url.path)
        if let png = result.png {
            try png.write(to: url, options: .atomic)
        } else if result.path == nil {
            throw DisplayFailure(.captureFailed, "The screenshot did not produce a file.")
        }
        showToast(uiFormat("Saved %@", url.lastPathComponent), systemImage: "checkmark.circle.fill")
    }

    public func screenshotData(for session: DisplaySession) async throws -> Data {
        try await client.screenshot(id: session.id)
    }

    public func copyScreenshot(_ session: DisplaySession) async throws {
        guard !savingScreenshots.contains(session.id) else { return }
        savingScreenshots.insert(session.id)
        defer { savingScreenshots.remove(session.id) }

        let png = try await client.screenshot(id: session.id)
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

    public func moveWindow(_ window: MovableWindow, to session: DisplaySession, fitIfNeeded: Bool = false) async throws {
        guard !movingWindow else { return }
        movingWindow = true
        defer { movingWindow = false }

        let title: String? = (window.axIndex == nil && window.title?.isEmpty == false) ? window.title : nil
        _ = try await client.move(
            id: session.id,
            pid: window.pid,
            window: window.axIndex,
            title: title,
            fitIfNeeded: fitIfNeeded
        )
        showToast(uiFormat("Moved %@ to %@", window.appName, session.name), systemImage: "macwindow.on.rectangle")
    }

    public func restartDaemonIfIdle() async throws {
        guard (sessions ?? []).isEmpty else {
            throw DisplayFailure(.busy, ui("Close active displays before restarting the background service."))
        }
        try? await client.stop(force: false)
        try await Task.sleep(for: .milliseconds(350))
        await reconnect()
        showToast(ui("Background service restarted"), systemImage: "arrow.clockwise.circle.fill")
    }

    public func retryAllStreams() {
        refreshLocalPermissions()
        streamHub.retryAll()
        Task { [weak self] in
            await self?.refresh(startIfNeeded: false, includeDoctor: true)
        }
    }

    public func selectDisplay(at index: Int) {
        guard let sessions, sessions.indices.contains(index) else { return }
        selectedSessionID = sessions[index].id
        layoutMode = .stage
    }

    public func setPaused(_ paused: Bool, for session: DisplaySession) {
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

    public func togglePaused(for session: DisplaySession) {
        guard session.online else { return }
        let stream = streamHub.stream(for: session)
        setPaused(!stream.paused, for: session)
    }

    public func toggleSelectedStreamPaused() {
        guard let selected = selectedSession, selected.online else { return }
        togglePaused(for: selected)
    }

    public func showToast(_ text: String, systemImage: String = "checkmark.circle.fill", isWarning: Bool = false) {
        let prev = tasks.withLock { $0.toastTask }
        prev?.cancel()
        let message = ToastMessage(text: text, systemImage: systemImage, isWarning: isWarning)
        toast = message
        guard !isFixtureMode else { return }
        let nextTask = Task { [weak self] in
            do {
                try await Task.sleep(for: .milliseconds(2600))
            } catch {
                return
            }
            guard !Task.isCancelled, let self, self.toast?.id == message.id else { return }
            self.toast = nil
        }
        tasks.withLock { $0.toastTask = nextTask }
    }

    public func copySessionID(_ session: DisplaySession) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(session.id.uuidString, forType: .string)
        showToast(ui("Session ID copied"), systemImage: "doc.on.doc")
    }

    public func copyCLISnippet(_ text: String, label: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
        showToast(uiFormat("Copied %@", label), systemImage: "terminal")
    }

    #if DEBUG
    public var stageHasStream: Bool {
        selectedSession.flatMap { streamHub.existingStream(for: $0.id)?.hasStream } ?? false
    }

    public var stagePresentedSize: PixelSize? {
        selectedSession.flatMap { streamHub.existingStream(for: $0.id)?.presentedSize }
    }

    public var hasAnyEmbeddedStream: Bool {
        streamHub.hasAnyActiveStream
    }

    public var activeStreamCount: Int {
        streamHub.activeStreamCount
    }
    #endif

    public static func call(
        _ request: DisplayRequest,
        startIfNeeded: Bool = true,
        backendOverride: BackendKind? = nil
    ) async throws -> DisplayResponse {
        try await Task.detached(priority: .userInitiated) {
            let response = try LocalClient.call(request, startIfNeeded: startIfNeeded, backendOverride: backendOverride)
            if let failure = response.error { throw failure }
            return response
        }.value
    }

    // MARK: - Pure Deterministic Fixtures (Zero Hardware, Pure SwiftUI Snapshot Ready)

    public static func fixture(
        connectionState: DaemonConnectionState? = nil,
        sessions: [DisplaySession]? = [],
        doctor: DisplayDoctor? = DisplayDoctor(
            pid: 4242,
            virtualDisplayAvailable: true,
            screenRecordingGranted: true,
            accessibilityGranted: true,
            backend: .mock,
            version: AgentScreenCommand.version,
            screenRecordingStatus: .simulated,
            accessibilityStatus: .simulated,
            activeDisplayCount: 0
        ),
        layoutMode: DisplayLayoutMode = .stage,
        creating: Bool = false,
        streamIssue: DisplayFailure? = nil
    ) -> Dashboard {
        let client = InMemoryAgentScreenClient.mock()
        let engine = client.mockEngine ?? MockDisplayEngine()
        let dashboard = Dashboard(
            client: client,
            captureProvider: engine,
            permissions: engine,
            backendKind: .mock,
            isFixtureMode: true
        )
        dashboard.doctor = doctor
        if let connectionState {
            dashboard.connectionState = connectionState
            if case .offline(let err) = connectionState, sessions == nil {
                dashboard.failure = err
            }
        } else if let doctor {
            dashboard.connectionState = .connected(doctor)
        } else {
            dashboard.connectionState = .connecting
        }
        dashboard.localScreenRecordingGranted = doctor?.screenRecordingGranted ?? true
        dashboard.localAccessibilityGranted = doctor?.accessibilityGranted ?? true
        dashboard.sessions = sessions
        dashboard.selectedSessionID = sessions?.first?.id
        dashboard.layoutMode = layoutMode
        dashboard.creating = creating
        dashboard.lastRevision = 1

        if let sessions {
            for s in sessions {
                let fixtureStream = DisplayStream.fixture(
                    session: s,
                    issue: streamIssue,
                    paused: false,
                    withSyntheticFrame: streamIssue == nil
                )
                dashboard.streamHub.setFixtureStream(fixtureStream, for: s.id)
            }
        }
        return dashboard
    }

    public static func fixtureEmpty() -> Dashboard {
        fixture(sessions: [])
    }

    public static func fixturePopulated(layoutMode: DisplayLayoutMode = .stage) -> Dashboard {
        let baseDate = Date(timeIntervalSince1970: 1_766_659_200)
        let s1 = DisplaySession(
            id: UUID(uuidString: "11111111-1111-1111-1111-111111111111")!,
            name: "Browser QA",
            displayID: MockDisplayEngine.baseDisplayID,
            size: DisplayPreset.fhd1080.size,
            bounds: DisplayRect(x: 1440, y: 0, width: 1920, height: 1080),
            visibleBounds: DisplayRect(x: 1440, y: 25, width: 1920, height: 1055),
            expiresAt: baseDate.addingTimeInterval(1500),
            state: .online,
            scaleFactor: 1,
            createdAt: baseDate,
            backend: .mock
        )
        let s2 = DisplaySession(
            id: UUID(uuidString: "22222222-2222-2222-2222-222222222222")!,
            name: "Design Reference",
            displayID: MockDisplayEngine.baseDisplayID + 1,
            size: DisplayPreset.qhd1440.size,
            bounds: DisplayRect(x: 3360, y: 0, width: 2560, height: 1440),
            visibleBounds: DisplayRect(x: 3360, y: 25, width: 2560, height: 1415),
            expiresAt: nil,
            state: .online,
            scaleFactor: 2,
            createdAt: baseDate,
            backend: .mock
        )
        let s3 = DisplaySession(
            id: UUID(uuidString: "33333333-3333-3333-3333-333333333333")!,
            name: "Mobile Portrait",
            displayID: MockDisplayEngine.baseDisplayID + 2,
            size: DisplayPreset.portrait.size,
            bounds: DisplayRect(x: 5920, y: 0, width: 1080, height: 1920),
            visibleBounds: DisplayRect(x: 5920, y: 25, width: 1080, height: 1895),
            expiresAt: baseDate.addingTimeInterval(45),
            state: .expiring,
            scaleFactor: 1,
            createdAt: baseDate,
            backend: .mock
        )
        let doc = DisplayDoctor(
            pid: 4242,
            virtualDisplayAvailable: true,
            screenRecordingGranted: true,
            accessibilityGranted: true,
            backend: .mock,
            version: AgentScreenCommand.version,
            screenRecordingStatus: .granted,
            accessibilityStatus: .granted,
            activeDisplayCount: 3
        )
        return fixture(
            connectionState: .connected(doc),
            sessions: [s1, s2, s3],
            doctor: doc,
            layoutMode: layoutMode
        )
    }

    public static func fixturePermissionNeeded() -> Dashboard {
        let doc = DisplayDoctor(
            pid: 4242,
            virtualDisplayAvailable: true,
            screenRecordingGranted: false,
            accessibilityGranted: false,
            backend: .macos,
            version: AgentScreenCommand.version,
            screenRecordingStatus: .denied,
            accessibilityStatus: .denied,
            activeDisplayCount: 1
        )
        let s1 = DisplaySession(
            id: UUID(uuidString: "11111111-1111-1111-1111-111111111111")!,
            name: "AgentScreen 1",
            displayID: MockDisplayEngine.baseDisplayID,
            size: DisplayPreset.fhd1080.size,
            bounds: DisplayRect(x: 1440, y: 0, width: 1920, height: 1080),
            visibleBounds: DisplayRect(x: 1440, y: 25, width: 1920, height: 1055),
            expiresAt: nil,
            state: .online,
            scaleFactor: 1,
            backend: .macos
        )
        let permFailure = DisplayFailure(
            .recordingPermission,
            "Allow AgentScreen in Screen & System Audio Recording and restart it."
        )
        return fixture(
            connectionState: .connected(doc),
            sessions: [s1],
            doctor: doc,
            streamIssue: permFailure
        )
    }

    public static func fixtureDaemonOffline() -> Dashboard {
        let err = DisplayFailure(
            .transport,
            "The AgentScreen local service is not responding.",
            recoverySuggestion: "Reconnect to restart the background service automatically.",
            retryable: true
        )
        return fixture(connectionState: .offline(err), sessions: nil, doctor: nil)
    }
}
