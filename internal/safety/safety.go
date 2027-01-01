package safety

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

var hardwareInvocations atomic.Uint64

// RecordHardwareInvocation increments the process-wide counter tracking attempted real
// hardware virtual-display invocations. Unit/mock tests assert this stays 0.
func RecordHardwareInvocation() {
	hardwareInvocations.Add(1)
}

// HardwareInvocationCount returns the total recorded real hardware invocations.
func HardwareInvocationCount() uint64 {
	return hardwareInvocations.Load()
}

// ResetHardwareInvocationCountForTest zeroes the hardware invocation counter for test isolation.
func ResetHardwareInvocationCountForTest() {
	hardwareInvocations.Store(0)
}

// IsHardwareAllowed reports whether real hardware virtual display operations are permitted.
// Priority: AGENTSCREEN_ALLOW_REAL_DISPLAY (0/false/no vs 1/true/yes) -> AGENTSCREEN_BACKEND=mock -> testing.Testing().
func IsHardwareAllowed() bool {
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv("AGENTSCREEN_ALLOW_REAL_DISPLAY"))); raw != "" {
		switch raw {
		case "0", "false", "no":
			return false
		case "1", "true", "yes":
			return true
		}
	}
	if strings.ToLower(strings.TrimSpace(os.Getenv("AGENTSCREEN_BACKEND"))) == string(displaycore.BackendMock) {
		return false
	}
	if testing.Testing() {
		return false
	}
	return true
}

// AssertHardwareAllowed returns an unavailable non-retryable DisplayFailure when hardware access is blocked.
func AssertHardwareAllowed() error {
	if IsHardwareAllowed() {
		return nil
	}
	return displaycore.NewFailureWithOptions(
		displaycore.CodeUnavailable,
		"Hardware virtual display creation is blocked in simulated or test mode.",
		"Use the mock backend (--backend mock) or explicitly authorize hardware execution.",
		false,
	)
}

// AssertNotMainDisplay rejects null (0) or primary physical display IDs to prevent destructive operations.
func AssertNotMainDisplay(displayID, mainDisplayID uint32) error {
	if displayID == 0 || displayID == mainDisplayID {
		return displaycore.NewFailureWithOptions(
			displaycore.CodeInvalidInput,
			"Refusing to operate on the primary physical display.",
			"Target only an active AgentScreen virtual display session.",
			false,
		)
	}
	return nil
}
