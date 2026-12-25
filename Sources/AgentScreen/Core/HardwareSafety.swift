import CoreGraphics
import DisplayCore
import Foundation
import os

/// Central hardware-safety interlock ensuring simulated, unit, and CI runs
/// can NEVER accidentally create a real macOS `CGVirtualDisplay` or mutate the primary physical display.
public enum HardwareSafety {
    private static let hardwareCallCounter = OSAllocatedUnfairLock<Int>(initialState: 0)

    /// Number of times `MacDisplayBackend` actually attempted to invoke `SFVirtualDisplay.connect`.
    /// Safety tests assert this remains `0` across all mock & unit test runs.
    public static var hardwareInvocationCount: Int {
        hardwareCallCounter.withLock { $0 }
    }

    public static func recordHardwareInvocation() {
        hardwareCallCounter.withLock { $0 += 1 }
    }

    public static func resetHardwareInvocationCountForTesting() {
        hardwareCallCounter.withLock { $0 = 0 }
    }

    public static var isRunningUnderTestHarness: Bool {
        let env = ProcessInfo.processInfo.environment
        if env["XCTestConfigurationFilePath"] != nil || env["SWIFT_TESTING_ACTIVE"] != nil {
            return true
        }
        let processName = ProcessInfo.processInfo.processName.lowercased()
        return processName.contains("xctest") || processName.contains("swiftpm-testing")
    }

    public static var isHardwareAllowed: Bool {
        let env = ProcessInfo.processInfo.environment
        if let allow = env["AGENTSCREEN_ALLOW_REAL_DISPLAY"]?.lowercased() {
            if allow == "0" || allow == "false" || allow == "no" {
                return false
            }
            if allow == "1" || allow == "true" || allow == "yes" {
                return true
            }
        }
        if env["AGENTSCREEN_BACKEND"]?.lowercased() == BackendKind.mock.rawValue {
            return false
        }
        if isRunningUnderTestHarness {
            return false
        }
        return true
    }

    public static func assertHardwareAllowed() throws {
        guard isHardwareAllowed else {
            throw DisplayFailure(
                .unavailable,
                "Hardware virtual display creation is blocked in simulated or test mode.",
                recoverySuggestion: "Use the mock backend (--backend mock) or explicitly authorize hardware execution.",
                retryable: false
            )
        }
    }

    /// Rejects operations attempting to target or tear down macOS's primary physical display.
    public static func assertNotMainDisplay(_ displayID: UInt32) throws {
        let mainID = CGMainDisplayID()
        guard displayID != kCGNullDirectDisplay, displayID != mainID else {
            throw DisplayFailure(
                .invalidInput,
                "Refusing to operate on the primary physical display.",
                recoverySuggestion: "Target only an active AgentScreen virtual display session.",
                retryable: false
            )
        }
    }
}
