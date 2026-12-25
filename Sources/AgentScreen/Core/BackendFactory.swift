import AppKit
import ApplicationServices
import CoreGraphics
import DisplayCore
import Foundation

public struct MacPermissionProvider: PermissionProviding {
    public init() {}

    public func screenRecordingStatus() -> PermissionStatus {
        CGPreflightScreenCaptureAccess() ? .granted : .denied
    }

    public func accessibilityStatus() -> PermissionStatus {
        AXIsProcessTrusted() ? .granted : .denied
    }

    public func requestScreenRecording() {
        _ = CGRequestScreenCaptureAccess()
    }

    public func requestAccessibility() {
        let key = "AXTrustedCheckOptionPrompt" as CFString
        let options = [key: kCFBooleanTrue as Any] as CFDictionary
        _ = AXIsProcessTrustedWithOptions(options)
    }
}

public struct RuntimeComponents {
    public let backendKind: BackendKind
    public let backend: any DisplayBackend
    public let capture: any FrameCaptureProvider
    public let windowManager: any WindowManaging
    public let permissions: any PermissionProviding
    public let clock: any DisplayClock
    public let mockEngine: MockDisplayEngine?

    public init(
        backendKind: BackendKind,
        backend: any DisplayBackend,
        capture: any FrameCaptureProvider,
        windowManager: any WindowManaging,
        permissions: any PermissionProviding,
        clock: any DisplayClock = SystemDisplayClock(),
        mockEngine: MockDisplayEngine? = nil
    ) {
        self.backendKind = backendKind
        self.backend = backend
        self.capture = capture
        self.windowManager = windowManager
        self.permissions = permissions
        self.clock = clock
        self.mockEngine = mockEngine
    }
}

public enum BackendFactory {
    public static func resolveBackendKind(
        explicit: BackendKind? = nil,
        environment: [String: String] = ProcessInfo.processInfo.environment
    ) -> BackendKind {
        if let explicit { return explicit }
        if let raw = environment["AGENTSCREEN_BACKEND"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
           let parsed = BackendKind(rawValue: raw) {
            return parsed
        }
        return .macos
    }

    @MainActor
    public static func makeComponents(
        kind: BackendKind? = nil,
        clock: any DisplayClock = SystemDisplayClock(),
        mockConfig: MockFaultConfig? = nil
    ) -> RuntimeComponents {
        let resolved = resolveBackendKind(explicit: kind)
        switch resolved {
        case .mock:
            let engine = MockDisplayEngine(config: mockConfig ?? .fromEnvironment())
            return RuntimeComponents(
                backendKind: .mock,
                backend: engine.makeBackend(),
                capture: engine,
                windowManager: engine,
                permissions: engine,
                clock: clock,
                mockEngine: engine
            )
        case .macos:
            return RuntimeComponents(
                backendKind: .macos,
                backend: MacDisplayBackend(),
                capture: MacCaptureProvider(),
                windowManager: MacWindowManager(),
                permissions: MacPermissionProvider(),
                clock: clock,
                mockEngine: nil
            )
        }
    }

    public static func systemSettingsURL(for kind: PermissionKind) -> URL? {
        switch kind {
        case .screenRecording:
            URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture")
        case .accessibility:
            URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility")
        }
    }
}
