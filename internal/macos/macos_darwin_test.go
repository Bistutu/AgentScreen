//go:build darwin

package macos

import (
	"context"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/safety"
	"github.com/Bistutu/AgentScreen/internal/service"
)

func TestDarwinFactoryRegistered(t *testing.T) {
	if !service.HasDarwinFactory() {
		t.Fatal("expected internal/macos init() to register darwin factory with internal/service")
	}
}

func TestHardwareSafetyBlocksConnectAndCapture(t *testing.T) {
	safety.ResetHardwareInvocationCountForTest()

	backend := NewBackend(0)
	if backend.Kind() != displaycore.BackendMacOS {
		t.Fatalf("backend.Kind() = %q, want %q", backend.Kind(), displaycore.BackendMacOS)
	}

	// Connect MUST refuse under test harness / mock safety rules with zero hardware calls.
	conn, err := backend.Connect(context.Background(), "SafetyTest", displaycore.PixelSize{Width: 1280, Height: 720}, false)
	if conn != nil {
		conn.Disconnect()
		t.Fatal("expected nil connection when hardware safety blocks Connect")
	}
	f, ok := displaycore.AsFailure(err)
	if !ok || f.Code != displaycore.CodeUnavailable {
		t.Fatalf("expected DisplayFailure(%q), got %v", displaycore.CodeUnavailable, err)
	}
	if got := safety.HardwareInvocationCount(); got != 0 {
		t.Fatalf("HardwareInvocationCount() = %d, want 0", got)
	}

	// Capture provider MUST refuse Screenshot, CaptureTempFile, and NewStream cleanly.
	capProv := NewCaptureProvider()
	mainID := MainDisplayID()
	fakeSession := displaycore.DisplaySession{
		ID:        displaycore.NewUUID(),
		Name:      "Blocked",
		DisplayID: mainID,
		Size:      displaycore.PixelSize{Width: 1280, Height: 720},
	}
	if _, err := capProv.Screenshot(context.Background(), fakeSession); err == nil {
		t.Fatal("expected Screenshot to be blocked by HardwareSafety")
	} else if f, ok := displaycore.AsFailure(err); !ok || f.Code != displaycore.CodeUnavailable {
		t.Fatalf("expected unavailable failure for Screenshot, got %v", err)
	}
	if _, err := capProv.CaptureTempFile(context.Background(), fakeSession, "/tmp/should-not-exist.png"); err == nil {
		t.Fatal("expected CaptureTempFile to be blocked by HardwareSafety")
	}
	profile := displaycore.NewPreviewCaptureProfile(640, 360, 15, false)
	if _, err := capProv.NewStream(fakeSession, profile, nil, nil); err == nil {
		t.Fatal("expected NewStream to be blocked by HardwareSafety")
	}
	if got := safety.HardwareInvocationCount(); got != 0 {
		t.Fatalf("HardwareInvocationCount() after capture checks = %d, want 0", got)
	}
}

func TestPermissionProviderAndStreamClassLoad(t *testing.T) {
	perms := NewPermissionProvider()
	sr := perms.ScreenRecordingStatus()
	ax := perms.AccessibilityStatus()
	t.Logf("Permissions: screen_recording=%s accessibility=%s", sr, ax)
	if sr != displaycore.PermissionGranted && sr != displaycore.PermissionDenied {
		t.Fatalf("unexpected screen recording status: %q", sr)
	}
	if ax != displaycore.PermissionGranted && ax != displaycore.PermissionDenied {
		t.Fatalf("unexpected accessibility status: %q", ax)
	}

	// Read-only: verify single-registration ObjC delegate class can be registered safely once.
	if IsScreenCaptureKitAvailable() {
		cls1 := ensureStreamOutputClass()
		cls2 := ensureStreamOutputClass()
		if cls1 == 0 || cls1 != cls2 {
			t.Fatalf("expected stable AgentScreenStreamOutput class pointer, got %v / %v", cls1, cls2)
		}
	}
}

func TestWindowsOnSessionFiltering(t *testing.T) {
	b := displaycore.DisplayRect{X: 1920, Y: 0, Width: 1280, Height: 720}
	sess := displaycore.DisplaySession{ID: "s1", Bounds: &b}
	all := []displaycore.MovableWindow{
		{ID: 1, PID: 10, AppName: "On", Frame: displaycore.DisplayRect{X: 2000, Y: 100, Width: 600, Height: 400}},
		{ID: 2, PID: 11, AppName: "Off", Frame: displaycore.DisplayRect{X: 100, Y: 100, Width: 600, Height: 400}},
	}
	got := WindowsOnSession(sess, all)
	if len(got) != 1 || got[0].ID != 1 || !got[0].IsOnThisDisplay {
		t.Fatalf("unexpected WindowsOnSession result: %+v", got)
	}
}
