//go:build !darwin

// Package macos provides unavailable stubs on non-darwin targets so cross-compilation succeeds.
package macos

import (
	"context"
	"errors"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

var errUnsupported = errors.New("macos native backend is only supported on darwin")

// IsVirtualDisplayAvailable returns false on non-darwin targets.
func IsVirtualDisplayAvailable() bool { return false }

// IsScreenCaptureKitAvailable returns false on non-darwin targets.
func IsScreenCaptureKitAvailable() bool { return false }

// MainDisplayID returns 0 on non-darwin targets.
func MainDisplayID() uint32 { return 0 }

// InvalidateCaptureDisplay is a no-op on non-darwin targets.
func InvalidateCaptureDisplay(uint32) {}

// InvalidateAllCaptureCaches is a no-op on non-darwin targets.
func InvalidateAllCaptureCaches() {}

// NewBackend returns an unavailable DisplayBackend stub.
func NewBackend(uint32) displaycore.DisplayBackend { return stubBackend{} }

// NewCaptureProvider returns an unavailable FrameCaptureProvider stub.
func NewCaptureProvider() displaycore.FrameCaptureProvider { return stubCapture{} }

// NewWindowManager returns an unavailable WindowManaging stub.
func NewWindowManager() displaycore.WindowManaging { return stubWindowManager{} }

// NewPermissionProvider returns a denied PermissionProviding stub.
func NewPermissionProvider() displaycore.PermissionProviding { return stubPermissions{} }

// ListMovableWindows returns nil on non-darwin targets.
func ListMovableWindows(int32) []displaycore.MovableWindow { return nil }

// WindowsOnSession returns nil on non-darwin targets.
func WindowsOnSession(displaycore.DisplaySession, []displaycore.MovableWindow) []displaycore.MovableWindow {
	return nil
}

// OpenSystemSettings returns an unsupported error on non-darwin targets.
func OpenSystemSettings(displaycore.PermissionKind) error { return errUnsupported }

// CopyPNGToClipboard returns an unsupported error on non-darwin targets.
func CopyPNGToClipboard([]byte) error { return errUnsupported }

// RevealInFinder returns an unsupported error on non-darwin targets.
func RevealInFinder(string) error { return errUnsupported }

type stubBackend struct{}

func (stubBackend) Kind() displaycore.BackendKind { return displaycore.BackendMacOS }
func (stubBackend) IsAvailable() bool             { return false }
func (stubBackend) Connect(context.Context, string, displaycore.PixelSize, bool) (displaycore.DisplayConnection, error) {
	return nil, displaycore.NewFailure(displaycore.CodeUnavailable, errUnsupported.Error())
}

type stubCapture struct{}

func (stubCapture) Screenshot(context.Context, displaycore.DisplaySession) (displaycore.ScreenshotData, error) {
	return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeUnavailable, errUnsupported.Error())
}
func (stubCapture) CaptureTempFile(context.Context, displaycore.DisplaySession, string) (displaycore.TempScreenshotFile, error) {
	return displaycore.TempScreenshotFile{}, displaycore.NewFailure(displaycore.CodeUnavailable, errUnsupported.Error())
}
func (stubCapture) CommitTempFile(displaycore.TempScreenshotFile) error {
	return displaycore.NewFailure(displaycore.CodeUnavailable, errUnsupported.Error())
}
func (stubCapture) DiscardTempFile(displaycore.TempScreenshotFile) {}
func (stubCapture) NewStream(displaycore.DisplaySession, displaycore.PreviewCaptureProfile, func(displaycore.FrameRGBA), func(*displaycore.DisplayFailure)) (displaycore.PreviewFrameStream, error) {
	return nil, displaycore.NewFailure(displaycore.CodeUnavailable, errUnsupported.Error())
}

type stubWindowManager struct{}

func (stubWindowManager) Move(context.Context, int32, *int, *string, displaycore.DisplayRect, bool) error {
	return displaycore.NewFailure(displaycore.CodeUnavailable, errUnsupported.Error())
}
func (stubWindowManager) ListWindows(context.Context, int32) ([]displaycore.WindowInfo, error) {
	return nil, displaycore.NewFailure(displaycore.CodeUnavailable, errUnsupported.Error())
}

type stubPermissions struct{}

func (stubPermissions) ScreenRecordingStatus() displaycore.PermissionStatus {
	return displaycore.PermissionDenied
}
func (stubPermissions) AccessibilityStatus() displaycore.PermissionStatus {
	return displaycore.PermissionDenied
}
func (stubPermissions) RequestScreenRecording() {}
func (stubPermissions) RequestAccessibility()   {}
