package safety

import (
	"testing"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

func TestIsHardwareAllowedUnderTest(t *testing.T) {
	t.Setenv("AGENTSCREEN_ALLOW_REAL_DISPLAY", "")
	t.Setenv("AGENTSCREEN_BACKEND", "")
	if IsHardwareAllowed() {
		t.Fatal("testing.Testing() must automatically block hardware access")
	}
	err := AssertHardwareAllowed()
	df, ok := displaycore.AsFailure(err)
	if !ok || df.Code != displaycore.CodeUnavailable || df.IsRetryable() {
		t.Fatalf("expected non-retryable unavailable DisplayFailure, got %#v", err)
	}

	t.Setenv("AGENTSCREEN_ALLOW_REAL_DISPLAY", "0")
	if IsHardwareAllowed() {
		t.Fatal("AGENTSCREEN_ALLOW_REAL_DISPLAY=0 must block hardware")
	}

	t.Setenv("AGENTSCREEN_ALLOW_REAL_DISPLAY", "1")
	if !IsHardwareAllowed() {
		t.Fatal("explicit AGENTSCREEN_ALLOW_REAL_DISPLAY=1 should override default block")
	}

	t.Setenv("AGENTSCREEN_ALLOW_REAL_DISPLAY", "")
	t.Setenv("AGENTSCREEN_BACKEND", "mock")
	if IsHardwareAllowed() {
		t.Fatal("AGENTSCREEN_BACKEND=mock must block hardware")
	}
}

func TestAssertNotMainDisplay(t *testing.T) {
	if err := AssertNotMainDisplay(0, 1); err == nil {
		t.Fatal("displayID 0 must be rejected")
	} else if df, ok := displaycore.AsFailure(err); !ok || df.Code != displaycore.CodeInvalidInput || df.IsRetryable() {
		t.Fatalf("unexpected error for displayID 0: %#v", err)
	}
	if err := AssertNotMainDisplay(1, 1); err == nil {
		t.Fatal("mainDisplayID must be rejected")
	}
	if err := AssertNotMainDisplay(0x5F000001, 1); err != nil {
		t.Fatalf("virtual displayID should be accepted, got %v", err)
	}
}

func TestInvocationCounter(t *testing.T) {
	ResetHardwareInvocationCountForTest()
	if HardwareInvocationCount() != 0 {
		t.Fatalf("expected 0 after reset, got %d", HardwareInvocationCount())
	}
	RecordHardwareInvocation()
	RecordHardwareInvocation()
	if HardwareInvocationCount() != 2 {
		t.Fatalf("expected 2, got %d", HardwareInvocationCount())
	}
	ResetHardwareInvocationCountForTest()
}
