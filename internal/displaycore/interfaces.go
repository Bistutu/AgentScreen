package displaycore

import (
	"context"
	"sync"
	"time"
)

// Clock supplies the current time for lease expiration and timestamps.
type Clock interface {
	Now() time.Time
}

// SystemClock reads wall-clock time from time.Now().
type SystemClock struct{}

// Now returns the current wall-clock time.
func (SystemClock) Now() time.Time { return time.Now() }

// ManualClock is a thread-safe deterministic clock for tests.
type ManualClock struct {
	mu  sync.RWMutex
	now time.Time
}

// NewManualClock returns a ManualClock initialized to initial (or Unix 1_700_000_000 if zero).
func NewManualClock(initial time.Time) *ManualClock {
	if initial.IsZero() {
		initial = time.Unix(1_700_000_000, 0).UTC()
	}
	return &ManualClock{now: initial}
}

// Now returns the current manual timestamp.
func (c *ManualClock) Now() time.Time {
	c.mu.RLock()
	t := c.now
	c.mu.RUnlock()
	return t
}

// Advance moves the clock forward by d.
func (c *ManualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// Set sets the clock to t.
func (c *ManualClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

// DisplayConnection represents a single live virtual display connection owned by a backend.
type DisplayConnection interface {
	DisplayID() uint32
	Bounds() *DisplayRect
	VisibleBounds() *DisplayRect
	ScaleFactor() int
	// CachesGeometry indicates whether Bounds/VisibleBounds are cached internally and refreshed
	// via InvalidateGeometry / SetOnStateChange, allowing O(1) snapshot reuse in DisplayRegistry.
	CachesGeometry() bool
	SetOnStateChange(fn func(online bool))
	InvalidateGeometry()
	Disconnect()
}

// DisplayBackend creates and manages virtual display connections.
type DisplayBackend interface {
	Kind() BackendKind
	IsAvailable() bool
	Connect(ctx context.Context, name string, size PixelSize, hiDPI bool) (DisplayConnection, error)
}

// PreviewFrameStream represents an active live frame stream for a display session.
type PreviewFrameStream interface {
	Start(ctx context.Context) error
	Update(ctx context.Context, profile PreviewCaptureProfile) error
	Stop(ctx context.Context) error
}

// FrameCaptureProvider captures still screenshots and opens live preview streams.
type FrameCaptureProvider interface {
	Screenshot(ctx context.Context, session DisplaySession) (ScreenshotData, error)
	CaptureTempFile(ctx context.Context, session DisplaySession, outputPath string) (TempScreenshotFile, error)
	CommitTempFile(capture TempScreenshotFile) error
	DiscardTempFile(capture TempScreenshotFile)
	NewStream(
		session DisplaySession,
		profile PreviewCaptureProfile,
		onFrame func(FrameRGBA),
		onFailure func(*DisplayFailure),
	) (PreviewFrameStream, error)
}

// WindowManaging enumerates and moves application windows onto virtual displays.
type WindowManaging interface {
	Move(ctx context.Context, pid int32, index *int, title *string, destination DisplayRect, fitIfNeeded bool) error
	ListWindows(ctx context.Context, pid int32) ([]WindowInfo, error)
}

// PermissionProviding inspects and requests OS capture/accessibility permissions.
type PermissionProviding interface {
	ScreenRecordingStatus() PermissionStatus
	AccessibilityStatus() PermissionStatus
	RequestScreenRecording()
	RequestAccessibility()
}

// DisplayClient defines the high-level RPC client interface for AgentScreen.
type DisplayClient interface {
	Doctor(ctx context.Context) (DisplayDoctor, error)
	List(ctx context.Context, startIfNeeded bool) ([]DisplaySession, uint64, error)
	Create(ctx context.Context, name *string, size PixelSize, ttl *int, hiDPI bool) (DisplaySession, error)
	Close(ctx context.Context, id string) (DisplaySession, error)
	CloseAll(ctx context.Context) ([]DisplaySession, error)
	Renew(ctx context.Context, id string, ttl *int, persist bool) (DisplaySession, error)
	Screenshot(ctx context.Context, id string, outputPath *string) (DisplayResponse, error)
	Move(ctx context.Context, id string, pid int32, window *int, title *string, fitIfNeeded bool) (DisplaySession, error)
	Stop(ctx context.Context, force bool) error
	Subscribe(ctx context.Context) (<-chan DisplayEvent, <-chan error)
}
