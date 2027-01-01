package service

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/mockengine"
)

// RuntimeComponents bundles the concrete backend implementations used by DisplayService.
type RuntimeComponents struct {
	BackendKind         displaycore.BackendKind
	Backend             displaycore.DisplayBackend
	Capture             displaycore.FrameCaptureProvider
	WindowManager       displaycore.WindowManaging
	Permissions         displaycore.PermissionProviding
	Clock               displaycore.Clock
	MockEngine          *mockengine.MockDisplayEngine
	OnInvalidateAll     func()
	OnInvalidateDisplay func(displayID uint32)
}

// DarwinFactory constructs native macOS RuntimeComponents when registered by internal/macos.
type DarwinFactory func(clock displaycore.Clock) RuntimeComponents

var (
	darwinFactoryMu sync.RWMutex
	darwinFactoryFn DarwinFactory
)

// RegisterDarwinFactory installs the native macOS backend constructor without creating an import cycle.
func RegisterDarwinFactory(fn DarwinFactory) {
	darwinFactoryMu.Lock()
	darwinFactoryFn = fn
	darwinFactoryMu.Unlock()
}

// HasDarwinFactory reports whether a native macOS backend constructor has been registered.
func HasDarwinFactory() bool {
	darwinFactoryMu.RLock()
	ok := darwinFactoryFn != nil
	darwinFactoryMu.RUnlock()
	return ok
}

// ResolveBackendKind determines the backend from explicit override, AGENTSCREEN_BACKEND,
// or defaults to macos (on darwin) / mock (elsewhere).
func ResolveBackendKind(explicit displaycore.BackendKind) displaycore.BackendKind {
	if explicit != "" {
		return explicit
	}
	if raw := strings.TrimSpace(os.Getenv("AGENTSCREEN_BACKEND")); raw != "" {
		if parsed, ok := displaycore.ParseBackendKind(raw); ok {
			return parsed
		}
	}
	if runtime.GOOS == "darwin" {
		return displaycore.BackendMacOS
	}
	return displaycore.BackendMock
}

// NewComponents builds RuntimeComponents for the requested (or resolved) backend kind.
func NewComponents(explicit displaycore.BackendKind, clock displaycore.Clock, mockCfg *mockengine.MockFaultConfig) RuntimeComponents {
	if clock == nil {
		clock = displaycore.SystemClock{}
	}
	resolved := ResolveBackendKind(explicit)
	if resolved == displaycore.BackendMock {
		cfg := mockengine.MockFaultConfigFromEnv()
		if mockCfg != nil {
			cfg = *mockCfg
		}
		engine := mockengine.NewMockDisplayEngine(cfg)
		return RuntimeComponents{
			BackendKind:   displaycore.BackendMock,
			Backend:       engine.MakeBackend(),
			Capture:       engine,
			WindowManager: engine,
			Permissions:   engine,
			Clock:         clock,
			MockEngine:    engine,
		}
	}

	darwinFactoryMu.RLock()
	fn := darwinFactoryFn
	darwinFactoryMu.RUnlock()
	if fn != nil {
		comp := fn(clock)
		if comp.Clock == nil {
			comp.Clock = clock
		}
		if comp.BackendKind == "" {
			comp.BackendKind = displaycore.BackendMacOS
		}
		return comp
	}

	return RuntimeComponents{
		BackendKind:   displaycore.BackendMacOS,
		Backend:       unavailableBackend{},
		Capture:       unavailableCapture{},
		WindowManager: unavailableWindowManager{},
		Permissions:   unavailablePermissions{},
		Clock:         clock,
	}
}

// SystemSettingsURL returns the macOS System Settings deep link for kind.
func SystemSettingsURL(kind displaycore.PermissionKind) string {
	switch kind {
	case displaycore.PermissionScreenRecording:
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	case displaycore.PermissionAccessibility:
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	default:
		return ""
	}
}

// --- Fallback unavailable components when macOS factory isn't registered ---

type unavailableBackend struct{}

func (unavailableBackend) Kind() displaycore.BackendKind { return displaycore.BackendMacOS }
func (unavailableBackend) IsAvailable() bool             { return false }
func (unavailableBackend) Connect(context.Context, string, displaycore.PixelSize, bool) (displaycore.DisplayConnection, error) {
	return nil, displaycore.NewFailure(displaycore.CodeUnavailable, "Native macOS display backend is not registered in this build.")
}

type unavailableCapture struct{}

func (unavailableCapture) Screenshot(context.Context, displaycore.DisplaySession) (displaycore.ScreenshotData, error) {
	return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeUnavailable, "Native capture backend is unavailable.")
}
func (unavailableCapture) CaptureTempFile(context.Context, displaycore.DisplaySession, string) (displaycore.TempScreenshotFile, error) {
	return displaycore.TempScreenshotFile{}, displaycore.NewFailure(displaycore.CodeUnavailable, "Native capture backend is unavailable.")
}
func (unavailableCapture) CommitTempFile(displaycore.TempScreenshotFile) error {
	return displaycore.NewFailure(displaycore.CodeUnavailable, "Native capture backend is unavailable.")
}
func (unavailableCapture) DiscardTempFile(displaycore.TempScreenshotFile) {}
func (unavailableCapture) NewStream(displaycore.DisplaySession, displaycore.PreviewCaptureProfile, func(displaycore.FrameRGBA), func(*displaycore.DisplayFailure)) (displaycore.PreviewFrameStream, error) {
	return nil, displaycore.NewFailure(displaycore.CodeUnavailable, "Native capture backend is unavailable.")
}

type unavailableWindowManager struct{}

func (unavailableWindowManager) Move(context.Context, int32, *int, *string, displaycore.DisplayRect, bool) error {
	return displaycore.NewFailure(displaycore.CodeUnavailable, "Native window manager is unavailable.")
}
func (unavailableWindowManager) ListWindows(context.Context, int32) ([]displaycore.WindowInfo, error) {
	return nil, nil
}

type unavailablePermissions struct{}

func (unavailablePermissions) ScreenRecordingStatus() displaycore.PermissionStatus {
	return displaycore.PermissionDenied
}
func (unavailablePermissions) AccessibilityStatus() displaycore.PermissionStatus {
	return displaycore.PermissionDenied
}
func (unavailablePermissions) RequestScreenRecording() {}
func (unavailablePermissions) RequestAccessibility()   {}
