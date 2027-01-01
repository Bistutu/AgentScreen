package mockengine

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

const (
	BaseDisplayID uint32 = 0x5F00_0001
	MenuBarInset         = 25
)

// SimulatedPrimaryBounds is the simulated primary display geometry (1440x900).
var SimulatedPrimaryBounds = displaycore.DisplayRect{X: 0, Y: 0, Width: 1440, Height: 900}

// MockFaultConfig configures fault injection, latency, and permission simulation for MockDisplayEngine.
type MockFaultConfig struct {
	VirtualDisplayAvailable  bool
	ScreenRecording          displaycore.PermissionStatus
	Accessibility            displaycore.PermissionStatus
	ConnectDelayMilliseconds int
	OperationFailures        map[displaycore.Operation]*displaycore.DisplayFailure
}

// DefaultMockFaultConfig returns a healthy simulated configuration with simulated permissions.
func DefaultMockFaultConfig() MockFaultConfig {
	return MockFaultConfig{
		VirtualDisplayAvailable: true,
		ScreenRecording:         displaycore.PermissionSimulated,
		Accessibility:           displaycore.PermissionSimulated,
		OperationFailures:       make(map[displaycore.Operation]*displaycore.DisplayFailure),
	}
}

// MockFaultConfigFromEnv parses optional environment overrides:
//   - AGENTSCREEN_MOCK_AVAILABLE="0"
//   - AGENTSCREEN_MOCK_CONNECT_MS="50"
//   - AGENTSCREEN_MOCK_PERMISSIONS="recording:denied,accessibility:granted"
//   - AGENTSCREEN_MOCK_FAULT="create:unavailable"
func MockFaultConfigFromEnv() MockFaultConfig {
	cfg := DefaultMockFaultConfig()
	if avail := strings.ToLower(strings.TrimSpace(os.Getenv("AGENTSCREEN_MOCK_AVAILABLE"))); avail == "0" || avail == "false" {
		cfg.VirtualDisplayAvailable = false
	}
	if rawMS := strings.TrimSpace(os.Getenv("AGENTSCREEN_MOCK_CONNECT_MS")); rawMS != "" {
		if ms, err := strconv.Atoi(rawMS); err == nil && ms >= 0 {
			if ms > 5000 {
				ms = 5000
			}
			cfg.ConnectDelayMilliseconds = ms
		}
	}
	if perms := os.Getenv("AGENTSCREEN_MOCK_PERMISSIONS"); perms != "" {
		for _, entry := range strings.Split(perms, ",") {
			k, v, ok := strings.Cut(entry, ":")
			if !ok {
				continue
			}
			k = strings.ToLower(strings.TrimSpace(k))
			v = strings.ToLower(strings.TrimSpace(v))
			var status displaycore.PermissionStatus
			switch v {
			case "granted", "1", "true":
				status = displaycore.PermissionGranted
			case "denied", "0", "false":
				status = displaycore.PermissionDenied
			case "needs_restart", "restart":
				status = displaycore.PermissionNeedsRestart
			case "simulated", "mock":
				status = displaycore.PermissionSimulated
			default:
				continue
			}
			switch k {
			case "recording", "screen_recording":
				cfg.ScreenRecording = status
			case "accessibility", "ax":
				cfg.Accessibility = status
			}
		}
	}
	if faults := os.Getenv("AGENTSCREEN_MOCK_FAULT"); faults != "" {
		for _, entry := range strings.Split(faults, ",") {
			opRaw, codeRaw, ok := strings.Cut(entry, ":")
			if !ok {
				continue
			}
			op := displaycore.Operation(strings.TrimSpace(opRaw))
			code := displaycore.FailureCode(strings.TrimSpace(codeRaw))
			if op != "" && code != "" {
				cfg.OperationFailures[op] = displaycore.NewFailure(
					code,
					fmt.Sprintf("Simulated fault for %s (%s).", op, code),
				)
			}
		}
	}
	return cfg
}

type simulatedDisplayRecord struct {
	displayID   uint32
	name        string
	size        displaycore.PixelSize
	scaleFactor int
	bounds      *displaycore.DisplayRect
	generator   *SyntheticFrameGenerator
}

// MockDisplayEngine simulates virtual displays, non-overlapping multi-display layout,
// animated synthetic frames, PNG screenshots with SHA-256 metadata, simulated window moving,
// permissions, and deterministic fault injection — with zero hardware calls.
type MockDisplayEngine struct {
	mu               sync.Mutex
	config           MockFaultConfig
	nextDisplayID    uint32
	displays         map[uint32]*simulatedDisplayRecord
	displayOrder     []uint32
	disconnectedIDs  map[uint32]struct{}
	remoteGenerators map[uint32]*SyntheticFrameGenerator
	windowsByPID     map[int32][]displaycore.WindowInfo
	createdIDs       []uint32
	disconnectCount  int
	connections      map[uint32]*MockDisplayConnection
}

// NewMockDisplayEngine creates a MockDisplayEngine initialized with pre-seeded QA windows.
func NewMockDisplayEngine(cfg MockFaultConfig) *MockDisplayEngine {
	if cfg.OperationFailures == nil {
		cfg.OperationFailures = make(map[displaycore.Operation]*displaycore.DisplayFailure)
	}
	if cfg.ScreenRecording == "" {
		cfg.ScreenRecording = displaycore.PermissionSimulated
	}
	if cfg.Accessibility == "" {
		cfg.Accessibility = displaycore.PermissionSimulated
	}
	return &MockDisplayEngine{
		config:           cfg,
		nextDisplayID:    BaseDisplayID,
		displays:         make(map[uint32]*simulatedDisplayRecord),
		disconnectedIDs:  make(map[uint32]struct{}),
		remoteGenerators: make(map[uint32]*SyntheticFrameGenerator),
		connections:      make(map[uint32]*MockDisplayConnection),
		windowsByPID: map[int32][]displaycore.WindowInfo{
			1001: {
				{ID: 0, PID: 1001, Title: "Browser QA", Frame: displaycore.DisplayRect{X: 120, Y: 120, Width: 1024, Height: 680}},
				{ID: 1, PID: 1001, Title: "DevTools", Frame: displaycore.DisplayRect{X: 200, Y: 180, Width: 820, Height: 540}},
			},
			1002: {
				{ID: 0, PID: 1002, Title: "Studio Editor", Frame: displaycore.DisplayRect{X: 80, Y: 80, Width: 960, Height: 640}},
			},
		},
	}
}

// MakeBackend returns a DisplayBackend view backed by this engine.
func (e *MockDisplayEngine) MakeBackend() *MockDisplayBackend {
	return &MockDisplayBackend{Engine: e}
}

// FaultConfig returns a copy of the current fault configuration.
func (e *MockDisplayEngine) FaultConfig() MockFaultConfig {
	e.mu.Lock()
	defer e.mu.Unlock()
	cp := e.config
	cp.OperationFailures = make(map[displaycore.Operation]*displaycore.DisplayFailure, len(e.config.OperationFailures))
	for k, v := range e.config.OperationFailures {
		cp.OperationFailures[k] = v
	}
	return cp
}

// CreatedDisplayIDs returns a copy of all display IDs created by this engine.
func (e *MockDisplayEngine) CreatedDisplayIDs() []uint32 {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]uint32, len(e.createdIDs))
	copy(out, e.createdIDs)
	return out
}

// DisconnectCount returns how many displays were disconnected.
func (e *MockDisplayEngine) DisconnectCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.disconnectCount
}

// WasExplicitlyDisconnected reports whether displayID has been disconnected.
func (e *MockDisplayEngine) WasExplicitlyDisconnected(displayID uint32) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.disconnectedIDs[displayID]
	return ok
}

// RegisterMockWindows replaces the simulated windows for pid and refreshes rendered frames.
func (e *MockDisplayEngine) RegisterMockWindows(pid int32, windows []displaycore.WindowInfo) {
	e.mu.Lock()
	cp := make([]displaycore.WindowInfo, len(windows))
	copy(cp, windows)
	e.windowsByPID[pid] = cp
	e.mu.Unlock()
	e.refreshAllDisplayWindows()
}

// SetPermission updates simulated permission statuses.
func (e *MockDisplayEngine) SetPermission(screenRecording, accessibility displaycore.PermissionStatus) {
	e.mu.Lock()
	if screenRecording != "" {
		e.config.ScreenRecording = screenRecording
	}
	if accessibility != "" {
		e.config.Accessibility = accessibility
	}
	e.mu.Unlock()
}

// InjectFault sets or clears a simulated fault for op.
func (e *MockDisplayEngine) InjectFault(op displaycore.Operation, failure *displaycore.DisplayFailure) {
	e.mu.Lock()
	if failure == nil {
		delete(e.config.OperationFailures, op)
	} else {
		e.config.OperationFailures[op] = failure
	}
	e.mu.Unlock()
}

// SetOnline toggles whether a simulated display is online and notifies its connection callback.
func (e *MockDisplayEngine) SetOnline(displayID uint32, online bool) {
	e.mu.Lock()
	rec, ok := e.displays[displayID]
	if !ok {
		e.mu.Unlock()
		return
	}
	if online {
		if rec.bounds == nil {
			x := e.rightmostEdgeLocked()
			b := displaycore.DisplayRect{X: x, Y: 0, Width: rec.size.Width, Height: rec.size.Height}
			rec.bounds = &b
		}
	} else {
		rec.bounds = nil
	}
	var boundsCopy *displaycore.DisplayRect
	if rec.bounds != nil {
		b := *rec.bounds
		boundsCopy = &b
	}
	conn := e.connections[displayID]
	e.mu.Unlock()
	if conn != nil {
		conn.applyBounds(boundsCopy)
	}
}

// --- PermissionProviding ---

func (e *MockDisplayEngine) ScreenRecordingStatus() displaycore.PermissionStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.config.ScreenRecording
}

func (e *MockDisplayEngine) AccessibilityStatus() displaycore.PermissionStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.config.Accessibility
}

func (e *MockDisplayEngine) RequestScreenRecording() {
	e.SetPermission(displaycore.PermissionSimulated, "")
}

func (e *MockDisplayEngine) RequestAccessibility() {
	e.SetPermission("", displaycore.PermissionSimulated)
}

// --- FrameCaptureProvider ---

func (e *MockDisplayEngine) Screenshot(ctx context.Context, session displaycore.DisplaySession) (displaycore.ScreenshotData, error) {
	if err := ctx.Err(); err != nil {
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCancelled, "The request was cancelled.")
	}
	e.mu.Lock()
	perm := e.config.ScreenRecording
	fault := e.config.OperationFailures[displaycore.OpScreenshot]
	_, disconnected := e.disconnectedIDs[session.DisplayID]
	var gen *SyntheticFrameGenerator
	if session.Online() && !disconnected {
		if rec, ok := e.displays[session.DisplayID]; ok {
			if rec.bounds != nil {
				gen = rec.generator
			}
		} else if session.Backend == displaycore.BackendMock {
			if existing, ok := e.remoteGenerators[session.DisplayID]; ok && existing.Size() == session.Size {
				gen = existing
			} else {
				gen = NewSyntheticFrameGenerator(session.Size.Width, session.Size.Height, session.Name)
				e.remoteGenerators[session.DisplayID] = gen
			}
		}
	}
	e.mu.Unlock()

	if fault != nil {
		return displaycore.ScreenshotData{}, fault
	}
	if !perm.IsAuthorized() {
		return displaycore.ScreenshotData{}, displaycore.NewFailureWithOptions(
			displaycore.CodeRecordingPermission,
			"Allow AgentScreen in Screen & System Audio Recording and restart it.",
			"Grant Screen Recording access in System Settings > Privacy & Security.",
			false,
		)
	}
	if gen == nil {
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
	}
	return gen.CapturePNGWithMetadata()
}

func (e *MockDisplayEngine) CaptureTempFile(ctx context.Context, session displaycore.DisplaySession, outputPath string) (displaycore.TempScreenshotFile, error) {
	if _, _, err := displaycore.ValidateOutputPath(outputPath); err != nil {
		return displaycore.TempScreenshotFile{}, err
	}
	shot, err := e.Screenshot(ctx, session)
	if err != nil {
		return displaycore.TempScreenshotFile{}, err
	}
	return displaycore.WriteTempScreenshot(outputPath, shot)
}

func (e *MockDisplayEngine) CommitTempFile(capture displaycore.TempScreenshotFile) error {
	return displaycore.CommitTempFile(capture)
}

func (e *MockDisplayEngine) DiscardTempFile(capture displaycore.TempScreenshotFile) {
	displaycore.DiscardTempFile(capture)
}

func (e *MockDisplayEngine) NewStream(
	session displaycore.DisplaySession,
	profile displaycore.PreviewCaptureProfile,
	onFrame func(displaycore.FrameRGBA),
	onFailure func(*displaycore.DisplayFailure),
) (displaycore.PreviewFrameStream, error) {
	e.mu.Lock()
	perm := e.config.ScreenRecording
	_, disconnected := e.disconnectedIDs[session.DisplayID]
	available := false
	if session.Online() && !disconnected {
		if rec, ok := e.displays[session.DisplayID]; ok {
			available = rec.bounds != nil
		} else if session.Backend == displaycore.BackendMock {
			available = true
		}
	}
	e.mu.Unlock()

	if !perm.IsAuthorized() {
		return nil, displaycore.NewFailureWithOptions(
			displaycore.CodeRecordingPermission,
			"Allow AgentScreen in Screen & System Audio Recording and restart it.",
			"Grant Screen Recording access in System Settings > Privacy & Security.",
			false,
		)
	}
	if !available {
		return nil, displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
	}
	return &mockPreviewStream{
		engine:    e,
		session:   session,
		profile:   profile,
		onFrame:   onFrame,
		onFailure: onFailure,
	}, nil
}

// GeneratorForSession returns the SyntheticFrameGenerator backing session (creating a remote one if needed).
func (e *MockDisplayEngine) GeneratorForSession(session displaycore.DisplaySession, width, height int) *SyntheticFrameGenerator {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !session.Online() {
		return nil
	}
	if _, disconnected := e.disconnectedIDs[session.DisplayID]; disconnected {
		return nil
	}
	if rec, ok := e.displays[session.DisplayID]; ok {
		if rec.bounds == nil {
			return nil
		}
		if rec.size.Width == width && rec.size.Height == height {
			return rec.generator
		}
		return NewSyntheticFrameGenerator(width, height, rec.name)
	}
	if session.Backend != displaycore.BackendMock {
		return nil
	}
	target := displaycore.PixelSize{Width: width, Height: height}
	if existing, ok := e.remoteGenerators[session.DisplayID]; ok && existing.Size() == target {
		return existing
	}
	created := NewSyntheticFrameGenerator(width, height, session.Name)
	e.remoteGenerators[session.DisplayID] = created
	return created
}

// --- WindowManaging ---

func (e *MockDisplayEngine) ListWindows(ctx context.Context, pid int32) ([]displaycore.WindowInfo, error) {
	_ = ctx
	if pid <= 0 {
		return nil, displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply the PID of a running GUI application.")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if existing, ok := e.windowsByPID[pid]; ok {
		cp := make([]displaycore.WindowInfo, len(existing))
		copy(cp, existing)
		return cp, nil
	}
	return []displaycore.WindowInfo{
		{ID: 0, PID: pid, Title: fmt.Sprintf("App %d", pid), Frame: displaycore.DisplayRect{X: 100, Y: 100, Width: 800, Height: 600}},
	}, nil
}

func (e *MockDisplayEngine) Move(ctx context.Context, pid int32, index *int, title *string, destination displaycore.DisplayRect, fitIfNeeded bool) error {
	_ = ctx
	if pid <= 0 {
		return displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply the PID of a running GUI application.")
	}
	e.mu.Lock()
	perm := e.config.Accessibility
	fault := e.config.OperationFailures[displaycore.OpMove]
	if fault != nil {
		e.mu.Unlock()
		return fault
	}
	if !perm.IsAuthorized() {
		e.mu.Unlock()
		return displaycore.NewFailureWithOptions(
			displaycore.CodeAccessibilityPermission,
			"Allow AgentScreen in Accessibility to move app windows.",
			"Grant Accessibility access in System Settings > Privacy & Security.",
			false,
		)
	}
	windows, ok := e.windowsByPID[pid]
	if !ok {
		windows = []displaycore.WindowInfo{
			{ID: 0, PID: pid, Title: fmt.Sprintf("App %d", pid), Frame: displaycore.DisplayRect{X: 100, Y: 100, Width: 800, Height: 600}},
		}
	}
	if len(windows) == 0 {
		e.mu.Unlock()
		return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "The application has no accessible windows.")
	}

	var targetIdx int
	switch {
	case title != nil:
		match := -1
		matches := 0
		for i, w := range windows {
			if w.Title == *title {
				match = i
				matches++
			}
		}
		if matches != 1 {
			e.mu.Unlock()
			return displaycore.NewFailure(displaycore.CodeWindowUnavailable, fmt.Sprintf("Expected one window with the exact title “%s”.", *title))
		}
		targetIdx = match
	case index != nil:
		if *index < 0 || *index >= len(windows) {
			n := len(windows)
			e.mu.Unlock()
			return displaycore.NewFailure(displaycore.CodeWindowUnavailable, fmt.Sprintf("This app has %d windows. Select a valid zero-based window index.", n))
		}
		targetIdx = *index
	case len(windows) == 1:
		targetIdx = 0
	default:
		e.mu.Unlock()
		return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "This app has multiple windows. Select a zero-based window index or an exact title.")
	}

	cur := windows[targetIdx]
	newW, newH := cur.Frame.Width, cur.Frame.Height
	if newW > destination.Width || newH > destination.Height {
		if !fitIfNeeded {
			e.mu.Unlock()
			return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "Resize the app window to fit before moving it.")
		}
		if newW > destination.Width {
			newW = destination.Width
		}
		if newH > destination.Height {
			newH = destination.Height
		}
	}
	centeredX := destination.X + (destination.Width-newW)/2
	centeredY := destination.Y + (destination.Height-newH)/2
	windows[targetIdx] = displaycore.WindowInfo{
		ID:        cur.ID,
		PID:       cur.PID,
		Title:     cur.Title,
		Frame:     displaycore.DisplayRect{X: centeredX, Y: centeredY, Width: newW, Height: newH},
		Minimized: false,
	}
	e.windowsByPID[pid] = windows
	e.mu.Unlock()
	e.refreshAllDisplayWindows()
	return nil
}

// --- Internal helpers ---

func (e *MockDisplayEngine) createSimulatedDisplay(ctx context.Context, name string, size displaycore.PixelSize, hiDPI bool) (*MockDisplayConnection, error) {
	e.mu.Lock()
	avail := e.config.VirtualDisplayAvailable
	delayMs := e.config.ConnectDelayMilliseconds
	fault := e.config.OperationFailures[displaycore.OpCreate]
	e.mu.Unlock()

	if fault != nil {
		return nil, fault
	}
	if !avail {
		return nil, displaycore.NewFailure(displaycore.CodeUnavailable, "Simulated virtual-display API is unavailable.")
	}
	if delayMs > 0 {
		select {
		case <-time.After(time.Duration(delayMs) * time.Millisecond):
		case <-ctx.Done():
			return nil, displaycore.NewFailure(displaycore.CodeCancelled, "The request was cancelled.")
		}
	}
	if ctx.Err() != nil {
		return nil, displaycore.NewFailure(displaycore.CodeCancelled, "The request was cancelled.")
	}

	e.mu.Lock()
	id := e.nextDisplayID
	e.nextDisplayID++
	x := e.rightmostEdgeLocked()
	bounds := displaycore.DisplayRect{X: x, Y: 0, Width: size.Width, Height: size.Height}
	scale := 1
	if hiDPI {
		scale = 2
	}
	gen := NewSyntheticFrameGenerator(size.Width, size.Height, name)
	e.displays[id] = &simulatedDisplayRecord{
		displayID:   id,
		name:        name,
		size:        size,
		scaleFactor: scale,
		bounds:      &bounds,
		generator:   gen,
	}
	e.displayOrder = append(e.displayOrder, id)
	e.createdIDs = append(e.createdIDs, id)
	conn := &MockDisplayConnection{
		displayID:    id,
		scaleFactor:  scale,
		bounds:       &bounds,
		onDisconnect: e.disconnectSimulatedDisplay,
	}
	e.connections[id] = conn
	e.mu.Unlock()
	return conn, nil
}

func (e *MockDisplayEngine) disconnectSimulatedDisplay(displayID uint32) {
	e.mu.Lock()
	e.disconnectedIDs[displayID] = struct{}{}
	delete(e.remoteGenerators, displayID)
	delete(e.connections, displayID)
	if _, ok := e.displays[displayID]; ok {
		delete(e.displays, displayID)
		for i, id := range e.displayOrder {
			if id == displayID {
				e.displayOrder = append(e.displayOrder[:i], e.displayOrder[i+1:]...)
				break
			}
		}
		e.disconnectCount++
	}
	e.mu.Unlock()
}

func (e *MockDisplayEngine) rightmostEdgeLocked() int {
	maxX := SimulatedPrimaryBounds.MaxX()
	for _, id := range e.displayOrder {
		if rec, ok := e.displays[id]; ok && rec.bounds != nil {
			if rec.bounds.MaxX() > maxX {
				maxX = rec.bounds.MaxX()
			}
		}
	}
	return maxX
}

func (e *MockDisplayEngine) refreshAllDisplayWindows() {
	type update struct {
		gen     *SyntheticFrameGenerator
		origin  displaycore.DisplayRect
		windows []displaycore.WindowInfo
	}
	e.mu.Lock()
	var all []displaycore.WindowInfo
	for _, list := range e.windowsByPID {
		all = append(all, list...)
	}
	updates := make([]update, 0, len(e.displays))
	for _, rec := range e.displays {
		if rec.bounds == nil {
			continue
		}
		b := *rec.bounds
		var inside []displaycore.WindowInfo
		for _, w := range all {
			if b.Intersects(w.Frame) {
				inside = append(inside, w)
			}
		}
		updates = append(updates, update{gen: rec.generator, origin: b, windows: inside})
	}
	e.mu.Unlock()

	for _, u := range updates {
		u.gen.UpdateWindows(u.windows, u.origin)
	}
}

// --- MockDisplayBackend ---

// MockDisplayBackend implements displaycore.DisplayBackend using MockDisplayEngine.
type MockDisplayBackend struct {
	Engine *MockDisplayEngine
}

func (b *MockDisplayBackend) Kind() displaycore.BackendKind { return displaycore.BackendMock }
func (b *MockDisplayBackend) IsAvailable() bool {
	return b.Engine.FaultConfig().VirtualDisplayAvailable
}
func (b *MockDisplayBackend) Connect(ctx context.Context, name string, size displaycore.PixelSize, hiDPI bool) (displaycore.DisplayConnection, error) {
	return b.Engine.createSimulatedDisplay(ctx, name, size, hiDPI)
}

// --- MockDisplayConnection ---

// MockDisplayConnection implements displaycore.DisplayConnection for simulated displays.
type MockDisplayConnection struct {
	mu           sync.Mutex
	displayID    uint32
	scaleFactor  int
	bounds       *displaycore.DisplayRect
	disconnected bool
	onState      func(bool)
	onDisconnect func(uint32)
}

func (c *MockDisplayConnection) DisplayID() uint32    { return c.displayID }
func (c *MockDisplayConnection) ScaleFactor() int     { return c.scaleFactor }
func (c *MockDisplayConnection) CachesGeometry() bool { return true }
func (c *MockDisplayConnection) InvalidateGeometry()  {}

func (c *MockDisplayConnection) Bounds() *displaycore.DisplayRect {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disconnected || c.bounds == nil {
		return nil
	}
	b := *c.bounds
	return &b
}

func (c *MockDisplayConnection) VisibleBounds() *displaycore.DisplayRect {
	b := c.Bounds()
	if b == nil {
		return nil
	}
	inset := MenuBarInset
	if b.Height-1 < inset {
		inset = b.Height - 1
	}
	if inset < 0 {
		inset = 0
	}
	v := displaycore.DisplayRect{X: b.X, Y: b.Y + inset, Width: b.Width, Height: b.Height - inset}
	return &v
}

func (c *MockDisplayConnection) SetOnStateChange(fn func(bool)) {
	c.mu.Lock()
	c.onState = fn
	c.mu.Unlock()
}

func (c *MockDisplayConnection) applyBounds(newBounds *displaycore.DisplayRect) {
	c.mu.Lock()
	if c.disconnected {
		c.mu.Unlock()
		return
	}
	c.bounds = newBounds
	cb := c.onState
	online := newBounds != nil
	c.mu.Unlock()
	if cb != nil {
		cb(online)
	}
}

func (c *MockDisplayConnection) Disconnect() {
	c.mu.Lock()
	if c.disconnected {
		c.mu.Unlock()
		return
	}
	c.disconnected = true
	c.bounds = nil
	cb := c.onDisconnect
	id := c.displayID
	c.mu.Unlock()
	if cb != nil {
		cb(id)
	}
}

// --- mockPreviewStream ---

type mockPreviewStream struct {
	engine    *MockDisplayEngine
	session   displaycore.DisplaySession
	onFrame   func(displaycore.FrameRGBA)
	onFailure func(*displaycore.DisplayFailure)

	mu        sync.Mutex
	profile   displaycore.PreviewCaptureProfile
	generator *SyntheticFrameGenerator
	stopCh    chan struct{}
	updateCh  chan int
	running   bool
	wg        sync.WaitGroup
}

func (s *mockPreviewStream) Start(ctx context.Context) error {
	_ = ctx
	s.mu.Lock()
	gen := s.engine.GeneratorForSession(s.session, s.profile.Width, s.profile.Height)
	if gen == nil {
		s.mu.Unlock()
		return displaycore.NewFailure(displaycore.CodeOffline, "Simulated virtual display is offline.")
	}
	if s.running {
		s.mu.Unlock()
		return nil
	}
	s.generator = gen
	s.stopCh = make(chan struct{})
	s.updateCh = make(chan int, 1)
	s.running = true
	fps := s.profile.FPS
	stopCh := s.stopCh
	updateCh := s.updateCh
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		// Emit immediate first frame for low-latency preview startup.
		s.emitFrame()
		ticker := time.NewTicker(intervalForFPS(fps))
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case newFPS := <-updateCh:
				ticker.Reset(intervalForFPS(newFPS))
			case <-ticker.C:
				s.emitFrame()
			}
		}
	}()
	return nil
}

func (s *mockPreviewStream) Update(ctx context.Context, profile displaycore.PreviewCaptureProfile) error {
	_ = ctx
	gen := s.engine.GeneratorForSession(s.session, profile.Width, profile.Height)
	if gen == nil {
		return displaycore.NewFailure(displaycore.CodeOffline, "Simulated virtual display is offline.")
	}
	s.mu.Lock()
	s.profile = profile
	s.generator = gen
	updateCh := s.updateCh
	running := s.running
	s.mu.Unlock()
	if running && updateCh != nil {
		select {
		case updateCh <- profile.FPS:
		default:
			select {
			case <-updateCh:
			default:
			}
			select {
			case updateCh <- profile.FPS:
			default:
			}
		}
	}
	return nil
}

func (s *mockPreviewStream) Stop(ctx context.Context) error {
	_ = ctx
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = false
	close(s.stopCh)
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

func (s *mockPreviewStream) emitFrame() {
	s.mu.Lock()
	if !s.running || s.generator == nil {
		s.mu.Unlock()
		return
	}
	gen := s.generator
	s.mu.Unlock()
	frame := gen.NextFrame()
	if s.onFrame != nil {
		s.onFrame(frame)
	}
}

func intervalForFPS(fps int) time.Duration {
	if fps < 1 {
		fps = 1
	}
	if fps > 120 {
		fps = 120
	}
	return time.Second / time.Duration(fps)
}
