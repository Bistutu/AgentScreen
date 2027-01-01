package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/Bistutu/AgentScreen/internal/mockengine"
	"github.com/Bistutu/AgentScreen/internal/service"
	"github.com/Bistutu/AgentScreen/internal/stream"
	"github.com/egoist/mygo"
)

const (
	defaultDisplayTTLSeconds = 1800
	defaultWallFPS           = 12
	defaultWallMaxEdge       = 960
	defaultSidebarFPS        = 2
	defaultSidebarMaxEdge    = 360
	defaultStageAutoMaxEdge  = 1600
	minCallTimeout           = 20 * time.Second
)

// PlatformHooks decouples native OS capabilities (macOS window listing, clipboard,
// Finder reveal, System Settings, native Save dialog, and local TCC checks) from
// StudioService so tests and headless mode run safely with zero AppKit/hardware calls.
type PlatformHooks struct {
	ListMovableWindows        func(ctx context.Context, session displaycore.DisplaySession) ([]displaycore.MovableWindow, error)
	MoveWindowByID            func(ctx context.Context, windowID int, pid int32, destination displaycore.DisplayRect, fitIfNeeded bool) error
	CopyPNGToClipboard        func(png []byte) error
	CopyTextToClipboard       func(text string) error
	RevealInFinder            func(path string) error
	OpenSystemSettings        func(kind displaycore.PermissionKind) error
	SaveDialog                func(defaultFilename string) (path string, cancelled bool, err error)
	LocalPermissions          func() (screenRecording bool, accessibility bool, ok bool)
	RequestLocalPermission    func(kind displaycore.PermissionKind) error
	HasLocalPermissionControl bool
}

// ServiceOptions configures a StudioService instance.
type ServiceOptions struct {
	Version        string
	Backend        displaycore.BackendKind
	Direct         bool
	ForceDaemon    bool
	RuntimeDir     string
	ConfigDir      string
	SaveDir        string
	EmitMyGoEvents bool
	Headless       bool
	Clock          displaycore.Clock
	MockConfig     *mockengine.MockFaultConfig
	Client         displaycore.DisplayClient
	Components     *service.RuntimeComponents
	StreamHub      *stream.DisplayStreamHub
	Hooks          PlatformHooks
}

// ActiveViewState tracks the current UI layout and selection for stream sink routing.
type ActiveViewState struct {
	Mode              LayoutMode
	SelectedSessionID string
	SidebarOpen       bool
}

// StudioService is the MyGo-bound backend service managing virtual display sessions,
// live preview streaming, preferences, and desktop shell integration.
// All non-RPC helpers are package-level functions so `mygo generate` exposes only
// the StudioService RPC surface in frontend/src/mygo.ts.
type StudioService struct {
	mu sync.RWMutex

	version        string
	configDir      string
	saveDir        string
	runtimeDir     string
	backendKind    displaycore.BackendKind
	directMode     bool
	emitMyGoEvents bool
	headless       bool
	clock          displaycore.Clock
	mockCfg        *mockengine.MockFaultConfig

	client       displaycore.DisplayClient
	localPool    *displaycore.LocalClientPool
	localService *service.DisplayService
	components   service.RuntimeComponents
	hub          *stream.DisplayStreamHub
	hooks        PlatformHooks

	// Active runtime context for stream reconciliation and background subscriptions.
	runCtx    context.Context
	runCancel context.CancelFunc
	subCancel context.CancelFunc
	started   bool
	closed    bool

	// Reactive state snapshot source-of-truth.
	connected       bool
	sessions        []displaycore.DisplaySession
	doctor          *displaycore.DisplayDoctor
	localSRGranted  bool
	localAXGranted  bool
	streamSettings  StreamSettings
	pausedIDs       map[string]bool
	popoutIDs       map[string]bool
	popoutVisible   map[string]bool
	frameSeqs       map[string]uint64
	appearance      Appearance
	language        Language
	connectionError *ConnectionError
	revision        uint64

	// View routing state for dynamic sink throttling.
	windowVisible bool
	activeView    ActiveViewState
	reconcileMu   sync.Mutex

	// Listeners and desktop shell callbacks.
	stateSubsMu sync.RWMutex
	stateSubs   map[uint64]func([]byte)
	frameSubs   map[uint64]func([]byte)
	nextSubID   atomic.Uint64

	onThemeSync      func(Appearance)
	onTraySummary    func(TraySummary)
	onOpenPopout     func(sessionID string)
	onClosePopout    func(sessionID string)
	onPopoutFloating func(sessionID string, floating bool)
	onFocusStudio    func(sessionID string)
}

// NewStudioService constructs a StudioService with either an in-process DirectClient
// or a daemon-backed LocalClientPool.
func NewStudioService(opts ServiceOptions) (*StudioService, error) {
	ver := strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	if ver == "" {
		ver = buildinfo.Version
	}
	cfgDir := resolveConfigDir(opts.ConfigDir)
	prefs := loadStudioPreferences(cfgDir)
	streamSettings := defaultStreamSettings()
	if prefs.StreamSettings != nil {
		streamSettings = NormalizeStreamSettings(*prefs.StreamSettings)
	}
	clock := opts.Clock
	if clock == nil {
		clock = displaycore.SystemClock{}
	}

	resolvedBackend := service.ResolveBackendKind(opts.Backend)
	direct := opts.Direct
	if !direct && !opts.ForceDaemon && opts.Client == nil && (opts.Headless || resolvedBackend == displaycore.BackendMock) {
		direct = true
	}

	var comp service.RuntimeComponents
	if opts.Components != nil {
		comp = *opts.Components
	} else {
		comp = service.NewComponents(resolvedBackend, clock, opts.MockConfig)
	}
	if comp.BackendKind != "" {
		resolvedBackend = comp.BackendKind
	}

	hub := opts.StreamHub
	if hub == nil {
		hub = stream.NewDisplayStreamHub(comp.Capture)
	}

	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = os.Getenv("AGENTSCREEN_RUNTIME_DIR")
	}
	if runtimeDir == "" && !direct {
		if ep, err := displaycore.NewLocalEndpoint(""); err == nil {
			runtimeDir = ep.Directory
		}
	}

	saveDir := opts.SaveDir
	if saveDir == "" && opts.Headless {
		saveDir = filepath.Join(os.TempDir(), "agentscreen-screenshots")
	}

	svc := &StudioService{
		version:        ver,
		configDir:      cfgDir,
		saveDir:        saveDir,
		runtimeDir:     runtimeDir,
		backendKind:    resolvedBackend,
		directMode:     direct,
		emitMyGoEvents: opts.EmitMyGoEvents,
		headless:       opts.Headless,
		clock:          clock,
		mockCfg:        opts.MockConfig,
		components:     comp,
		hub:            hub,
		hooks:          opts.Hooks,
		sessions:       []displaycore.DisplaySession{},
		streamSettings: streamSettings,
		pausedIDs:      make(map[string]bool),
		popoutIDs:      make(map[string]bool),
		popoutVisible:  make(map[string]bool),
		frameSeqs:      make(map[string]uint64),
		appearance:     prefs.Appearance,
		language:       prefs.Language,
		windowVisible:  true,
		activeView: ActiveViewState{
			Mode:        LayoutStage,
			SidebarOpen: true,
		},
		stateSubs: make(map[uint64]func([]byte)),
		frameSubs: make(map[uint64]func([]byte)),
	}

	if opts.Client != nil {
		svc.client = opts.Client
	} else if direct {
		svc.localService = service.NewDisplayService(comp, displaycore.MaximumDisplays, nil)
		svc.client = service.NewDirectClient(svc.localService)
	} else {
		ep, err := displaycore.NewLocalEndpoint(runtimeDir)
		if err != nil {
			return nil, err
		}
		svc.runtimeDir = ep.Directory
		svc.localPool = displaycore.NewLocalClientPool(ep, resolvedBackend, 4)
		svc.client = displaycore.NewLocalRPCClient(svc.localPool)
	}

	svc.hub.SetOnFrameTick(svc.handleFrameTick)
	svc.refreshLocalPermissionsLocked()
	return svc, nil
}

// --- Package-level lifecycle & shell helpers (excluded from MyGo bindings) ---

// StartService begins daemon/registry event subscription and performs an initial state refresh.
func StartService(svc *StudioService, ctx context.Context) error {
	if svc == nil {
		return errors.New("studio service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	svc.mu.Lock()
	if svc.started {
		svc.mu.Unlock()
		return nil
	}
	svc.runCtx, svc.runCancel = context.WithCancel(ctx)
	svc.started = true
	svc.closed = false
	runCtx := svc.runCtx
	svc.mu.Unlock()

	_, err := svc.Refresh(true, true)
	svc.startEventSubscription(runCtx)
	return err
}

// CloseService stops preview streams, event subscriptions, local daemon connections, and timers.
func CloseService(svc *StudioService) error {
	if svc == nil {
		return nil
	}
	svc.mu.Lock()
	if svc.closed {
		svc.mu.Unlock()
		return nil
	}
	svc.closed = true
	runCancel := svc.runCancel
	subCancel := svc.subCancel
	svc.runCancel = nil
	svc.subCancel = nil
	hub := svc.hub
	localSvc := svc.localService
	pool := svc.localPool
	svc.mu.Unlock()

	if subCancel != nil {
		subCancel()
	}
	if runCancel != nil {
		runCancel()
	}
	if hub != nil {
		hub.StopAll(context.Background())
	}
	if localSvc != nil {
		localSvc.Shutdown()
	}
	if pool != nil {
		pool.CloseAll()
	}
	return nil
}

// GetSnapshot returns a deep copy of the current StudioState.
func GetSnapshot(svc *StudioService) StudioState {
	return svc.GetState()
}

// LatestPreviewFrame returns a copy of the latest JPEG preview frame and sequence metadata.
func LatestPreviewFrame(svc *StudioService, sessionID string) ([]byte, stream.FrameMeta, bool) {
	if svc == nil || svc.hub == nil {
		return nil, stream.FrameMeta{}, false
	}
	return svc.hub.LatestFrame(sessionID)
}

// StreamMetrics returns diagnostic capture metrics for sessionID.
func StreamMetrics(svc *StudioService, sessionID string) (stream.StreamMetrics, bool) {
	if svc == nil || svc.hub == nil {
		return stream.StreamMetrics{}, false
	}
	return svc.hub.Metrics(sessionID)
}

// ActiveView returns the current layout mode, selected session, and sidebar visibility.
func ActiveView(svc *StudioService) ActiveViewState {
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	return svc.activeView
}

// BuildTraySummary builds a lightweight scalar summary for the macOS menu bar tray.
func BuildTraySummary(svc *StudioService) TraySummary {
	svc.mu.RLock()
	defer svc.mu.RUnlock()

	backend := string(svc.backendKind)
	if svc.doctor != nil && svc.doctor.Backend != "" {
		backend = string(svc.doctor.ResolvedBackend())
	}
	items := make([]TraySessionItem, 0, len(svc.sessions))
	for _, s := range svc.sessions {
		sf := 1
		if s.ScaleFactor != nil {
			sf = *s.ScaleFactor
		}
		var exp *time.Time
		if s.ExpiresAt != nil {
			t := *s.ExpiresAt
			exp = &t
		}
		items = append(items, TraySessionItem{
			ID:          s.ID,
			Name:        s.Name,
			Width:       s.Size.Width,
			Height:      s.Size.Height,
			Online:      s.Online(),
			HiDPI:       s.IsHiDPI(),
			Paused:      svc.streamSettings.Paused || svc.pausedIDs[s.ID],
			PopoutOpen:  svc.popoutIDs[s.ID],
			ExpiresAt:   exp,
			ScaleFactor: sf,
		})
	}
	popouts := sortedTrueKeys(svc.popoutIDs)
	errMsg := ""
	if svc.connectionError != nil {
		errMsg = svc.connectionError.Message
	}
	return TraySummary{
		Connected:       svc.connected,
		Backend:         backend,
		ActiveCount:     len(svc.sessions),
		MaxDisplays:     displaycore.MaximumDisplays,
		SelectedID:      svc.activeView.SelectedSessionID,
		Paused:          svc.streamSettings.Paused,
		Sessions:        items,
		PopoutIDs:       popouts,
		Language:        svc.language,
		ConnectionError: errMsg,
	}
}

// SetWindowVisible updates main window visibility and reconciles active stream sinks.
// When hidden and no pop-out is visible for a session, capture stops and buffers clear immediately.
func SetWindowVisible(svc *StudioService, visible bool) {
	svc.mu.Lock()
	if svc.windowVisible == visible {
		svc.mu.Unlock()
		return
	}
	svc.windowVisible = visible
	svc.mu.Unlock()
	svc.reconcileAllSinks()
}

// SetPopoutVisible marks a pop-out window's visibility and reconciles stream sinks for that session.
func SetPopoutVisible(svc *StudioService, sessionID string, visible bool) {
	svc.mu.Lock()
	if visible {
		svc.popoutVisible[sessionID] = true
		svc.popoutIDs[sessionID] = true
	} else {
		delete(svc.popoutVisible, sessionID)
	}
	svc.mu.Unlock()
	svc.reconcileSessionSinks(sessionID)
}

// RemovePopout removes a pop-out window from state and stops its pop-out sink.
func RemovePopout(svc *StudioService, sessionID string) {
	svc.mu.Lock()
	_, had := svc.popoutIDs[sessionID]
	delete(svc.popoutIDs, sessionID)
	delete(svc.popoutVisible, sessionID)
	svc.mu.Unlock()
	svc.reconcileSessionSinks(sessionID)
	if had {
		svc.publishState()
	}
}

// SetPlatformHooks installs native OS hooks (called from main_desktop_darwin.go or tests).
func SetPlatformHooks(svc *StudioService, hooks PlatformHooks) {
	svc.mu.Lock()
	svc.hooks = hooks
	svc.refreshLocalPermissionsLocked()
	svc.mu.Unlock()
	svc.publishState()
}

// SetThemeSyncCallback registers a callback invoked whenever Appearance changes.
func SetThemeSyncCallback(svc *StudioService, fn func(Appearance)) {
	svc.mu.Lock()
	svc.onThemeSync = fn
	svc.mu.Unlock()
}

// SetTraySummaryCallback registers a callback invoked whenever TraySummary changes.
func SetTraySummaryCallback(svc *StudioService, fn func(TraySummary)) {
	svc.mu.Lock()
	svc.onTraySummary = fn
	svc.mu.Unlock()
}

// SetPopoutCallbacks registers callbacks for opening, closing, and toggling always-on-top on pop-out windows.
func SetPopoutCallbacks(svc *StudioService, onOpen func(string), onClose func(string), onFloating func(string, bool)) {
	svc.mu.Lock()
	svc.onOpenPopout = onOpen
	svc.onClosePopout = onClose
	svc.onPopoutFloating = onFloating
	svc.mu.Unlock()
}

// SetFocusStudioCallback registers a callback to bring the Studio main window forward.
func SetFocusStudioCallback(svc *StudioService, fn func(sessionID string)) {
	svc.mu.Lock()
	svc.onFocusStudio = fn
	svc.mu.Unlock()
}

// HandleSystemSleep pauses active capture streams cleanly during system suspend.
func HandleSystemSleep(svc *StudioService) {
	if svc == nil || svc.hub == nil {
		return
	}
	svc.hub.StopAll(context.Background())
}

// HandleSystemWake expires overdue sessions, refreshes state, and resumes visible sinks.
func HandleSystemWake(svc *StudioService) {
	if svc == nil {
		return
	}
	svc.mu.RLock()
	localSvc := svc.localService
	svc.mu.RUnlock()
	if localSvc != nil {
		localSvc.ExpireAfterWake()
	}
	_, _ = svc.Refresh(false, true)
	svc.reconcileAllSinks()
}

// RefreshPermissions re-evaluates local and backend permissions and notifies clients if changed.
func RefreshPermissions(svc *StudioService) {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	oldSR, oldAX := svc.localSRGranted, svc.localAXGranted
	svc.refreshLocalPermissionsLocked()
	changed := oldSR != svc.localSRGranted || oldAX != svc.localAXGranted
	svc.mu.Unlock()
	if changed {
		svc.publishState()
	}
}

// SubscribeRawState registers a listener receiving pre-encoded SSE `stateUpdated` frames.
func SubscribeRawState(svc *StudioService, fn func([]byte)) func() {
	id := svc.nextSubID.Add(1)
	svc.stateSubsMu.Lock()
	svc.stateSubs[id] = fn
	svc.stateSubsMu.Unlock()
	return func() {
		svc.stateSubsMu.Lock()
		delete(svc.stateSubs, id)
		svc.stateSubsMu.Unlock()
	}
}

// SubscribeRawFrame registers a listener receiving pre-encoded SSE `previewFrame` frames.
func SubscribeRawFrame(svc *StudioService, fn func([]byte)) func() {
	id := svc.nextSubID.Add(1)
	svc.stateSubsMu.Lock()
	svc.frameSubs[id] = fn
	svc.stateSubsMu.Unlock()
	return func() {
		svc.stateSubsMu.Lock()
		delete(svc.frameSubs, id)
		svc.stateSubsMu.Unlock()
	}
}

// --- StudioService MyGo-bound RPC methods (23 methods matching frontend/src/mygo.ts) ---

// GetState returns the current StudioState snapshot.
func (s *StudioService) GetState() StudioState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

// Refresh synchronizes session list and optional doctor health snapshot from the backend.
func (s *StudioService) Refresh(startIfNeeded bool, includeDoctor bool) (StudioState, error) {
	ctx, cancel := s.callContext()
	defer cancel()

	sessions, rev, err := s.client.List(ctx, startIfNeeded)
	if err != nil {
		s.mu.Lock()
		s.connected = false
		s.connectionError = toConnectionError(err)
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.publishStateSnapshot(snap)
		return snap, err
	}

	var doc *displaycore.DisplayDoctor
	if includeDoctor {
		if d, docErr := s.client.Doctor(ctx); docErr == nil {
			doc = &d
		}
	}

	var removedPopouts []string
	s.mu.Lock()
	s.connected = true
	s.connectionError = nil
	s.sessions = cloneCoreSessions(sessions)
	if rev > s.revision {
		s.revision = rev
	}
	if doc != nil {
		s.doctor = doc
	}
	s.refreshLocalPermissionsLocked()
	removedPopouts = s.pruneStaleSessionsLocked()
	s.ensureValidSelectionLocked()
	onClosePopout := s.onClosePopout
	snap := s.snapshotLocked()
	s.mu.Unlock()

	for _, id := range removedPopouts {
		s.hub.RemoveSession(context.Background(), id)
		if onClosePopout != nil {
			onClosePopout(id)
		}
	}
	s.reconcileAllSinks()
	s.publishStateSnapshot(snap)
	return snap, nil
}

// Reconnect restarts the event subscription and refreshes state from the backend.
func (s *StudioService) Reconnect() (StudioState, error) {
	s.mu.Lock()
	if s.localPool != nil {
		s.localPool.CloseAll()
		if ep, err := displaycore.NewLocalEndpoint(s.runtimeDir); err == nil {
			s.localPool = displaycore.NewLocalClientPool(ep, s.backendKind, 4)
			s.client = displaycore.NewLocalRPCClient(s.localPool)
		}
	}
	runCtx := s.runCtx
	if runCtx == nil {
		runCtx = context.Background()
	}
	s.mu.Unlock()

	snap, err := s.Refresh(true, true)
	s.startEventSubscription(runCtx)
	return snap, err
}

// CreateDisplay creates a new virtual display session and selects it in Stage view.
func (s *StudioService) CreateDisplay(req CreateDisplayRequest) (DisplaySession, error) {
	size := geometry.Size{Width: req.Width, Height: req.Height}
	if err := size.Validate(); err != nil {
		return DisplaySession{}, displaycore.NewFailure(displaycore.CodeInvalidInput, err.Error())
	}
	var namePtr *string
	if trimmed := strings.TrimSpace(req.Name); trimmed != "" {
		namePtr = &trimmed
	}
	var ttlPtr *int
	if req.TTLSeconds != nil && *req.TTLSeconds > 0 {
		v := *req.TTLSeconds
		if v > displaycore.MaximumTTL {
			v = displaycore.MaximumTTL
		}
		ttlPtr = &v
	} else if req.TTLSeconds == nil {
		def := defaultDisplayTTLSeconds
		ttlPtr = &def
	}

	ctx, cancel := s.callContext()
	defer cancel()

	created, err := s.client.Create(ctx, namePtr, size, ttlPtr, req.HiDPI)
	if err != nil {
		return DisplaySession{}, err
	}

	s.mu.Lock()
	s.connected = true
	s.connectionError = nil
	s.upsertSessionLocked(created)
	s.activeView.SelectedSessionID = created.ID
	s.revision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.reconcileAllSinks()
	s.publishStateSnapshot(snap)
	return toAppSession(created), nil
}

// CloseDisplay closes a virtual display session and tears down its streams and pop-out.
func (s *StudioService) CloseDisplay(sessionId string) (StudioState, error) {
	ctx, cancel := s.callContext()
	defer cancel()

	if _, err := s.client.Close(ctx, sessionId); err != nil {
		return s.GetState(), err
	}

	s.mu.Lock()
	s.removeSessionLocked(sessionId)
	delete(s.pausedIDs, sessionId)
	delete(s.popoutIDs, sessionId)
	delete(s.popoutVisible, sessionId)
	delete(s.frameSeqs, sessionId)
	s.ensureValidSelectionLocked()
	s.revision++
	onClosePopout := s.onClosePopout
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.hub.RemoveSession(context.Background(), sessionId)
	if onClosePopout != nil {
		onClosePopout(sessionId)
	}
	s.reconcileAllSinks()
	s.publishStateSnapshot(snap)
	return snap, nil
}

// RecreateDisplay replaces an existing (often offline) display with a fresh one matching its spec.
func (s *StudioService) RecreateDisplay(sessionId string) (DisplaySession, error) {
	s.mu.RLock()
	var prev *displaycore.DisplaySession
	for i := range s.sessions {
		if s.sessions[i].ID == sessionId {
			cp := s.sessions[i]
			prev = &cp
			break
		}
	}
	s.mu.RUnlock()

	if prev == nil {
		return DisplaySession{}, displaycore.NewFailure(displaycore.CodeNotFound, "Display session not found.")
	}

	req := CreateDisplayRequest{
		Name:   prev.Name,
		Width:  prev.Size.Width,
		Height: prev.Size.Height,
		HiDPI:  prev.IsHiDPI(),
	}
	if prev.ExpiresAt != nil {
		rem := int(time.Until(*prev.ExpiresAt).Seconds())
		if rem < 60 {
			rem = defaultDisplayTTLSeconds
		}
		if rem > displaycore.MaximumTTL {
			rem = displaycore.MaximumTTL
		}
		req.TTLSeconds = &rem
	} else {
		// Persist: explicit 0 sentinel skips default TTL.
		zero := 0
		req.TTLSeconds = &zero
	}

	_, closeErr := s.CloseDisplay(sessionId)
	if closeErr != nil {
		if df, ok := displaycore.AsFailure(closeErr); !ok || df.Code != displaycore.CodeNotFound {
			return DisplaySession{}, closeErr
		}
	}
	return s.CreateDisplay(req)
}

// RenewDisplay extends a virtual display's lease by addSeconds (clamped to MaximumTTL).
func (s *StudioService) RenewDisplay(sessionId string, addSeconds int) (DisplaySession, error) {
	if addSeconds <= 0 {
		addSeconds = defaultDisplayTTLSeconds
	}
	s.mu.RLock()
	var curExp *time.Time
	for i := range s.sessions {
		if s.sessions[i].ID == sessionId && s.sessions[i].ExpiresAt != nil {
			t := *s.sessions[i].ExpiresAt
			curExp = &t
			break
		}
	}
	now := s.clock.Now()
	s.mu.RUnlock()

	newTTL := geometry.ExtendedTTL(curExp, now, addSeconds)
	ctx, cancel := s.callContext()
	defer cancel()

	updated, err := s.client.Renew(ctx, sessionId, &newTTL, false)
	if err != nil {
		return DisplaySession{}, err
	}

	s.mu.Lock()
	s.upsertSessionLocked(updated)
	s.revision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.publishStateSnapshot(snap)
	return toAppSession(updated), nil
}

// SetStreamSettings updates global preview capture parameters and persists them atomically.
func (s *StudioService) SetStreamSettings(settings StreamSettings) (StudioState, error) {
	norm := NormalizeStreamSettings(settings)
	s.mu.Lock()
	s.streamSettings = norm
	prefs := studioPreferences{
		Appearance:     s.appearance,
		Language:       s.language,
		StreamSettings: &norm,
	}
	cfgDir := s.configDir
	s.revision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	_ = saveStudioPreferences(cfgDir, prefs)
	s.reconcileAllSinks()
	s.publishStateSnapshot(snap)
	return snap, nil
}

// SetPaused pauses or resumes preview capture for a single session.
func (s *StudioService) SetPaused(sessionId string, paused bool) (StudioState, error) {
	s.mu.Lock()
	if paused {
		s.pausedIDs[sessionId] = true
	} else {
		delete(s.pausedIDs, sessionId)
	}
	s.revision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.reconcileSessionSinks(sessionId)
	s.publishStateSnapshot(snap)
	return snap, nil
}

// SaveScreenshot captures a PNG screenshot and writes it to a user-chosen path (or saveDir in headless mode).
func (s *StudioService) SaveScreenshot(sessionId string) (ScreenshotResult, error) {
	session, err := s.findSession(sessionId)
	if err != nil {
		return ScreenshotResult{}, err
	}
	filename := fmt.Sprintf("%s-%s.png",
		geometry.SanitizedFilename(session.Name, "AgentScreen"),
		s.clock.Now().Format("20060102-150405"),
	)

	s.mu.RLock()
	saveDialog := s.hooks.SaveDialog
	reveal := s.hooks.RevealInFinder
	saveDir := s.saveDir
	headless := s.headless
	s.mu.RUnlock()

	var targetPath string
	if saveDialog != nil {
		chosen, cancelled, dlgErr := saveDialog(filename)
		if dlgErr != nil {
			return ScreenshotResult{}, dlgErr
		}
		if cancelled || strings.TrimSpace(chosen) == "" {
			return ScreenshotResult{Filename: filename, Cancelled: true}, nil
		}
		targetPath = chosen
	} else if saveDir != "" {
		if err := os.MkdirAll(saveDir, 0o700); err != nil {
			return ScreenshotResult{}, fmt.Errorf("create screenshot directory: %w", err)
		}
		targetPath = filepath.Join(saveDir, filename)
	} else if headless {
		dir := filepath.Join(os.TempDir(), "agentscreen-screenshots")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return ScreenshotResult{}, err
		}
		targetPath = filepath.Join(dir, filename)
	} else {
		return ScreenshotResult{}, displaycore.NewFailure(displaycore.CodeUnavailable, "Save dialog is unavailable.")
	}

	ctx, cancel := s.callContext()
	defer cancel()

	res, err := s.client.Screenshot(ctx, sessionId, nil)
	if err != nil {
		return ScreenshotResult{}, err
	}
	if len(res.PNG) == 0 {
		return ScreenshotResult{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Screenshot returned empty image data.")
	}
	staged, err := displaycore.WriteTempScreenshot(targetPath, displaycore.ScreenshotData{
		Data:   res.PNG,
		SHA256: res.SHA256,
	})
	if err != nil {
		return ScreenshotResult{}, err
	}
	if err := displaycore.CommitTempFile(staged); err != nil {
		return ScreenshotResult{}, err
	}
	if reveal != nil {
		_ = reveal(targetPath)
	}

	w, h := session.Size.Width, session.Size.Height
	if res.Width != nil {
		w = *res.Width
	}
	if res.Height != nil {
		h = *res.Height
	}
	sha := res.SHA256
	if sha == "" {
		sha = staged.SHA256
	}
	return ScreenshotResult{
		SavedPath: targetPath,
		Filename:  filepath.Base(targetPath),
		Width:     w,
		Height:    h,
		Bytes:     len(res.PNG),
		SHA256:    sha,
	}, nil
}

// CopyScreenshot captures a PNG screenshot and copies it to the system clipboard.
func (s *StudioService) CopyScreenshot(sessionId string) (ScreenshotResult, error) {
	session, err := s.findSession(sessionId)
	if err != nil {
		return ScreenshotResult{}, err
	}
	ctx, cancel := s.callContext()
	defer cancel()

	res, err := s.client.Screenshot(ctx, sessionId, nil)
	if err != nil {
		return ScreenshotResult{}, err
	}
	if len(res.PNG) == 0 {
		return ScreenshotResult{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Screenshot returned empty image data.")
	}

	s.mu.RLock()
	copyPNG := s.hooks.CopyPNGToClipboard
	headless := s.headless
	s.mu.RUnlock()

	if copyPNG != nil {
		if err := copyPNG(res.PNG); err != nil {
			return ScreenshotResult{}, err
		}
	} else if !headless {
		if err := mygo.Clipboard.WriteImage(res.PNG); err != nil {
			return ScreenshotResult{}, err
		}
	}

	w, h := session.Size.Width, session.Size.Height
	if res.Width != nil {
		w = *res.Width
	}
	if res.Height != nil {
		h = *res.Height
	}
	return ScreenshotResult{
		Width:  w,
		Height: h,
		Bytes:  len(res.PNG),
		SHA256: res.SHA256,
		Copied: true,
	}, nil
}

// ListMovableWindows returns candidate windows that can be moved onto sessionId.
func (s *StudioService) ListMovableWindows(sessionId string) ([]MovableWindow, error) {
	session, err := s.findSession(sessionId)
	if err != nil {
		return nil, err
	}
	ctx, cancel := s.callContext()
	defer cancel()

	s.mu.RLock()
	hookList := s.hooks.ListMovableWindows
	wm := s.components.WindowManager
	backend := s.backendKind
	s.mu.RUnlock()

	if hookList != nil {
		raw, err := hookList(ctx, session)
		if err != nil {
			return nil, err
		}
		out := make([]MovableWindow, 0, len(raw))
		for _, w := range raw {
			out = append(out, toAppMovableWindow(w))
		}
		return out, nil
	}

	// Fallback for mock backend / headless E2E: inspect pre-seeded mock PIDs.
	out := make([]MovableWindow, 0)
	if wm != nil && backend == displaycore.BackendMock {
		sampleApps := []struct {
			pid  int32
			name string
		}{
			{pid: 1001, name: "Terminal"},
			{pid: 1002, name: "Browser"},
		}
		var dest displaycore.DisplayRect
		if session.Bounds != nil {
			dest = *session.Bounds
		}
		for _, app := range sampleApps {
			wins, _ := wm.ListWindows(ctx, app.pid)
			for _, w := range wins {
				if w.Minimized {
					continue
				}
				onDisplay := session.Bounds != nil && dest.Intersects(w.Frame)
				out = append(out, toAppMovableWindow(displaycore.MovableWindow{
					ID:              w.ID,
					PID:             w.PID,
					AppName:         app.name,
					Title:           w.Title,
					Frame:           w.Frame,
					IsOnThisDisplay: onDisplay,
				}))
			}
		}
	}
	return out, nil
}

// MoveWindow moves an application window onto sessionId's visible bounds.
func (s *StudioService) MoveWindow(windowId int, pid int32, sessionId string) (StudioState, error) {
	session, err := s.findSession(sessionId)
	if err != nil {
		return s.GetState(), err
	}
	ctx, cancel := s.callContext()
	defer cancel()

	s.mu.RLock()
	moveByID := s.hooks.MoveWindowByID
	wm := s.components.WindowManager
	s.mu.RUnlock()

	var dest displaycore.DisplayRect
	if session.VisibleBounds != nil {
		dest = *session.VisibleBounds
	} else if session.Bounds != nil {
		dest = *session.Bounds
	}

	if moveByID != nil && session.Bounds != nil {
		if err := moveByID(ctx, windowId, pid, dest, true); err != nil {
			return s.GetState(), err
		}
	} else {
		var winIdx *int
		if wm != nil && windowId >= 0 {
			if wins, listErr := wm.ListWindows(ctx, pid); listErr == nil {
				for i, w := range wins {
					if w.ID == windowId {
						idx := i
						winIdx = &idx
						break
					}
				}
			}
		}
		if _, err := s.client.Move(ctx, sessionId, pid, winIdx, nil, true); err != nil {
			return s.GetState(), err
		}
	}

	s.mu.Lock()
	s.revision++
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.publishStateSnapshot(snap)
	return snap, nil
}

// OpenPopout opens (or focuses) a floating pop-out preview window for sessionId.
func (s *StudioService) OpenPopout(sessionId string) (StudioState, error) {
	if _, err := s.findSession(sessionId); err != nil {
		return s.GetState(), err
	}
	s.mu.Lock()
	s.popoutIDs[sessionId] = true
	s.popoutVisible[sessionId] = true
	onOpen := s.onOpenPopout
	s.revision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	if onOpen != nil {
		onOpen(sessionId)
	}
	s.reconcileSessionSinks(sessionId)
	s.publishStateSnapshot(snap)
	return snap, nil
}

// SetPopoutFloating toggles always-on-top pinning on sessionId's pop-out window.
func (s *StudioService) SetPopoutFloating(sessionId string, floating bool) error {
	s.mu.RLock()
	fn := s.onPopoutFloating
	s.mu.RUnlock()
	if fn != nil {
		fn(sessionId, floating)
	}
	return nil
}

// FocusStudio focuses the main Studio window and optionally selects sessionId.
func (s *StudioService) FocusStudio(sessionId string) error {
	if sessionId != "" {
		s.mu.Lock()
		s.activeView.SelectedSessionID = sessionId
		s.activeView.Mode = LayoutStage
		s.revision++
		snap := s.snapshotLocked()
		fn := s.onFocusStudio
		s.mu.Unlock()
		s.reconcileAllSinks()
		s.publishStateSnapshot(snap)
		if fn != nil {
			fn(sessionId)
		}
		return nil
	}
	s.mu.RLock()
	fn := s.onFocusStudio
	s.mu.RUnlock()
	if fn != nil {
		fn("")
	}
	return nil
}

// SetAppearance updates and persists the Studio theme preference.
func (s *StudioService) SetAppearance(appearance Appearance) (StudioState, error) {
	norm := NormalizeAppearance(appearance)
	s.mu.Lock()
	s.appearance = norm
	prefs := studioPreferences{
		Appearance:     norm,
		Language:       s.language,
		StreamSettings: streamSettingsPtr(s.streamSettings),
	}
	cfgDir := s.configDir
	onTheme := s.onThemeSync
	s.revision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	_ = saveStudioPreferences(cfgDir, prefs)
	if onTheme != nil {
		onTheme(norm)
	}
	s.publishStateSnapshot(snap)
	return snap, nil
}

// SetLanguage updates and persists the Studio language preference.
func (s *StudioService) SetLanguage(language Language) (StudioState, error) {
	norm := NormalizeLanguage(language)
	s.mu.Lock()
	s.language = norm
	prefs := studioPreferences{
		Appearance:     s.appearance,
		Language:       norm,
		StreamSettings: streamSettingsPtr(s.streamSettings),
	}
	cfgDir := s.configDir
	s.revision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	_ = saveStudioPreferences(cfgDir, prefs)
	s.publishStateSnapshot(snap)
	return snap, nil
}

// RequestPermission triggers the OS permission prompt for screen_recording or accessibility.
func (s *StudioService) RequestPermission(kind PermissionKind) (StudioState, error) {
	permKind, err := parsePermissionKind(string(kind))
	if err != nil {
		return s.GetState(), err
	}
	s.mu.RLock()
	reqHook := s.hooks.RequestLocalPermission
	perms := s.components.Permissions
	s.mu.RUnlock()

	if reqHook != nil {
		if err := reqHook(permKind); err != nil {
			return s.GetState(), err
		}
	} else if perms != nil {
		switch permKind {
		case displaycore.PermissionScreenRecording:
			perms.RequestScreenRecording()
		case displaycore.PermissionAccessibility:
			perms.RequestAccessibility()
		}
	}
	return s.Refresh(false, true)
}

// OpenSystemSettings opens the macOS Privacy & Security pane for kind.
func (s *StudioService) OpenSystemSettings(kind PermissionKind) error {
	permKind, err := parsePermissionKind(string(kind))
	if err != nil {
		return err
	}
	s.mu.RLock()
	openHook := s.hooks.OpenSystemSettings
	headless := s.headless
	s.mu.RUnlock()

	if openHook != nil {
		return openHook(permKind)
	}
	if headless {
		return nil
	}
	rawURL := service.SystemSettingsURL(permKind)
	if rawURL == "" {
		return displaycore.NewFailure(displaycore.CodeInvalidInput, "Unknown permission kind.")
	}
	return mygo.Shell.OpenExternal(rawURL)
}

// RestartService forcefully stops and reconnects the backing display service.
func (s *StudioService) RestartService() (StudioState, error) {
	ctx, cancel := s.callContext()
	defer cancel()

	s.mu.RLock()
	direct := s.directMode
	pool := s.localPool
	s.mu.RUnlock()

	if !direct {
		_ = s.client.Stop(ctx, true)
		if pool != nil {
			pool.CloseAll()
		}
		time.Sleep(80 * time.Millisecond)
		return s.Reconnect()
	}

	// Direct / mock mode: cleanly close all sessions and reset client state.
	_, _ = s.client.CloseAll(ctx)
	s.hub.StopAll(context.Background())
	s.mu.Lock()
	s.sessions = []displaycore.DisplaySession{}
	s.pausedIDs = make(map[string]bool)
	s.popoutIDs = make(map[string]bool)
	s.popoutVisible = make(map[string]bool)
	s.frameSeqs = make(map[string]uint64)
	s.activeView.SelectedSessionID = ""
	s.revision++
	onClosePopout := s.onClosePopout
	s.mu.Unlock()
	if onClosePopout != nil {
		onClosePopout("")
	}
	return s.Refresh(true, true)
}

// CopyText copies text to the system clipboard.
func (s *StudioService) CopyText(text string) error {
	s.mu.RLock()
	copyHook := s.hooks.CopyTextToClipboard
	headless := s.headless
	s.mu.RUnlock()

	if copyHook != nil {
		return copyHook(text)
	}
	if headless {
		return nil
	}
	mygo.Clipboard.WriteText(text)
	return nil
}

// SetActiveView updates Stage/Wall layout mode, selected session, and sidebar visibility,
// immediately reconciling DisplayStreamHub sink profiles and throttling FPS.
func (s *StudioService) SetActiveView(mode LayoutMode, selectedSessionId string, sidebarOpen bool) error {
	normMode := NormalizeLayoutMode(mode)
	s.mu.Lock()
	s.activeView = ActiveViewState{
		Mode:              normMode,
		SelectedSessionID: strings.TrimSpace(selectedSessionId),
		SidebarOpen:       sidebarOpen,
	}
	s.mu.Unlock()
	s.reconcileAllSinks()
	return nil
}

// --- Internal helpers ---

func (s *StudioService) callContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), minCallTimeout)
}

func (s *StudioService) findSession(id string) (displaycore.DisplaySession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sess := range s.sessions {
		if sess.ID == id {
			return sess, nil
		}
	}
	return displaycore.DisplaySession{}, displaycore.NewFailure(displaycore.CodeNotFound, "Display session not found.")
}

func (s *StudioService) upsertSessionLocked(session displaycore.DisplaySession) {
	for i := range s.sessions {
		if s.sessions[i].ID == session.ID {
			s.sessions[i] = session
			return
		}
	}
	s.sessions = append(s.sessions, session)
}

func (s *StudioService) removeSessionLocked(id string) {
	out := s.sessions[:0]
	for _, sess := range s.sessions {
		if sess.ID != id {
			out = append(out, sess)
		}
	}
	s.sessions = out
}

func (s *StudioService) pruneStaleSessionsLocked() []string {
	active := make(map[string]struct{}, len(s.sessions))
	for _, sess := range s.sessions {
		active[sess.ID] = struct{}{}
	}
	var removed []string
	for id := range s.popoutIDs {
		if _, ok := active[id]; !ok {
			delete(s.popoutIDs, id)
			delete(s.popoutVisible, id)
			removed = append(removed, id)
		}
	}
	for id := range s.pausedIDs {
		if _, ok := active[id]; !ok {
			delete(s.pausedIDs, id)
		}
	}
	for id := range s.frameSeqs {
		if _, ok := active[id]; !ok {
			delete(s.frameSeqs, id)
		}
	}
	return removed
}

func (s *StudioService) ensureValidSelectionLocked() {
	refs := make([]geometry.SessionRef, len(s.sessions))
	for i, sess := range s.sessions {
		refs[i] = geometry.SessionRef{ID: sess.ID, Online: sess.Online()}
	}
	s.activeView.SelectedSessionID = geometry.NextSelectedSessionID(s.activeView.SelectedSessionID, refs, "")
}

func (s *StudioService) refreshLocalPermissionsLocked() {
	if s.hooks.LocalPermissions != nil {
		if sr, ax, ok := s.hooks.LocalPermissions(); ok {
			s.localSRGranted = sr
			s.localAXGranted = ax
			return
		}
	}
	if s.components.Permissions != nil {
		s.localSRGranted = s.components.Permissions.ScreenRecordingStatus().IsAuthorized()
		s.localAXGranted = s.components.Permissions.AccessibilityStatus().IsAuthorized()
		return
	}
	if s.doctor != nil {
		s.localSRGranted = s.doctor.ScreenRecordingGranted
		s.localAXGranted = s.doctor.AccessibilityGranted
	}
}

func (s *StudioService) snapshotLocked() StudioState {
	sessions := make([]DisplaySession, len(s.sessions))
	for i, sess := range s.sessions {
		sessions[i] = toAppSession(sess)
	}
	doc := toAppDoctor(s.doctor, s.runtimeDir, len(s.sessions))
	frameSeqs := make(map[string]uint64, len(s.frameSeqs))
	for k, v := range s.frameSeqs {
		frameSeqs[k] = v
	}
	var connErr *ConnectionError
	if s.connectionError != nil {
		ce := *s.connectionError
		connErr = &ce
	}

	hasDaemonSRMismatch := doc != nil && s.localSRGranted && !doc.ScreenRecordingGranted && doc.Backend == BackendMacOS
	hasDaemonAXMismatch := doc != nil && s.localAXGranted && !doc.AccessibilityGranted && doc.Backend == BackendMacOS

	return StudioState{
		Connected:                      s.connected,
		Sessions:                       sessions,
		Doctor:                         doc,
		LocalScreenRecordingGranted:    s.localSRGranted,
		LocalAccessibilityGranted:      s.localAXGranted,
		HasDaemonRecordingMismatch:     hasDaemonSRMismatch,
		HasDaemonAccessibilityMismatch: hasDaemonAXMismatch,
		StreamSettings:                 s.streamSettings,
		PausedSessionIDs:               sortedTrueKeys(s.pausedIDs),
		PopoutSessionIDs:               sortedTrueKeys(s.popoutIDs),
		FrameSeqs:                      frameSeqs,
		Appearance:                     s.appearance,
		Language:                       s.language,
		ConnectionError:                connErr,
		Version:                        s.version,
		Revision:                       s.revision,
	}
}

func (s *StudioService) publishState() {
	s.mu.RLock()
	snap := s.snapshotLocked()
	s.mu.RUnlock()
	s.publishStateSnapshot(snap)
}

func (s *StudioService) publishStateSnapshot(snap StudioState) {
	s.mu.RLock()
	emitMyGo := s.emitMyGoEvents
	onTray := s.onTraySummary
	s.mu.RUnlock()

	if onTray != nil {
		onTray(BuildTraySummary(s))
	}
	if emitMyGo {
		_ = StateUpdatedEvent.Broadcast(snap)
	}
	s.stateSubsMu.RLock()
	hasSubs := len(s.stateSubs) > 0
	s.stateSubsMu.RUnlock()
	if hasSubs {
		if data, err := json.Marshal(snap); err == nil {
			frame := encodeSSEEvent("stateUpdated", data)
			s.stateSubsMu.RLock()
			for _, fn := range s.stateSubs {
				fn(frame)
			}
			s.stateSubsMu.RUnlock()
		}
	}
}

func (s *StudioService) handleFrameTick(meta stream.FrameMeta) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.frameSeqs[meta.SessionID] = meta.Seq
	emitMyGo := s.emitMyGoEvents
	s.mu.Unlock()

	tick := PreviewFrameTick{
		SessionID:   meta.SessionID,
		Seq:         meta.Seq,
		Width:       meta.Width,
		Height:      meta.Height,
		TimestampMs: meta.Timestamp.UnixMilli(),
		ContentType: meta.ContentType,
	}
	if emitMyGo {
		_ = PreviewFrameEvent.Broadcast(tick)
	}
	s.stateSubsMu.RLock()
	hasSubs := len(s.frameSubs) > 0
	s.stateSubsMu.RUnlock()
	if hasSubs {
		if data, err := json.Marshal(tick); err == nil {
			frame := encodeSSEEvent("previewFrame", data)
			s.stateSubsMu.RLock()
			for _, fn := range s.frameSubs {
				fn(frame)
			}
			s.stateSubsMu.RUnlock()
		}
	}
}

func (s *StudioService) reconcileAllSinks() {
	s.mu.RLock()
	ids := make([]string, len(s.sessions))
	for i, sess := range s.sessions {
		ids[i] = sess.ID
	}
	s.mu.RUnlock()
	for _, id := range ids {
		s.reconcileSessionSinks(id)
	}
}

func (s *StudioService) reconcileSessionSinks(sessionID string) {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()

	s.mu.RLock()
	var (
		session displaycore.DisplaySession
		found   bool
	)
	for _, sess := range s.sessions {
		if sess.ID == sessionID {
			session = sess
			found = true
			break
		}
	}
	hub := s.hub
	winVisible := s.windowVisible
	view := s.activeView
	settings := s.streamSettings
	paused := settings.Paused || s.pausedIDs[sessionID]
	popoutVis := s.popoutVisible[sessionID]
	closed := s.closed
	s.mu.RUnlock()

	if hub == nil {
		return
	}
	ctx := context.Background()
	if closed || !found {
		hub.RemoveSession(ctx, sessionID)
		return
	}

	_ = hub.UpdateSession(ctx, session)
	_ = hub.SetPaused(ctx, sessionID, paused)

	var stageMaxEdge *int
	if !settings.NativeSize {
		e := defaultStageAutoMaxEdge
		stageMaxEdge = &e
	}
	wallMaxEdge := defaultWallMaxEdge
	sidebarMaxEdge := defaultSidebarMaxEdge

	stageVisible := winVisible && view.Mode == LayoutStage && (view.SelectedSessionID == "" || view.SelectedSessionID == sessionID)
	wallVisible := winVisible && view.Mode == LayoutWall
	sidebarVisible := winVisible && view.SidebarOpen && view.Mode == LayoutStage && view.SelectedSessionID != "" && view.SelectedSessionID != sessionID

	sinkConfigs := []struct {
		id  string
		cfg stream.SinkConfig
	}{
		{
			id: string(stream.SinkStage),
			cfg: stream.SinkConfig{
				Kind:        stream.SinkStage,
				MaxEdge:     stageMaxEdge,
				FPS:         settings.FPS,
				ShowsCursor: settings.ShowsCursor,
				Visible:     stageVisible,
			},
		},
		{
			id: string(stream.SinkWall),
			cfg: stream.SinkConfig{
				Kind:        stream.SinkWall,
				MaxEdge:     &wallMaxEdge,
				FPS:         defaultWallFPS,
				ShowsCursor: settings.ShowsCursor,
				Visible:     wallVisible,
			},
		},
		{
			id: string(stream.SinkSidebar),
			cfg: stream.SinkConfig{
				Kind:        stream.SinkSidebar,
				MaxEdge:     &sidebarMaxEdge,
				FPS:         defaultSidebarFPS,
				ShowsCursor: false,
				Visible:     sidebarVisible,
			},
		},
		{
			id: string(stream.SinkPopout),
			cfg: stream.SinkConfig{
				Kind:        stream.SinkPopout,
				MaxEdge:     stageMaxEdge,
				FPS:         settings.FPS,
				ShowsCursor: settings.ShowsCursor,
				Visible:     popoutVis,
			},
		},
	}
	// Apply newly visible sinks before hidden sinks so profile switches live-update
	// instead of needlessly tearing down and restarting capture streams.
	for _, sc := range sinkConfigs {
		if sc.cfg.Visible {
			_ = hub.SetSink(ctx, session, sc.id, sc.cfg)
		}
	}
	for _, sc := range sinkConfigs {
		if !sc.cfg.Visible {
			_ = hub.SetSink(ctx, session, sc.id, sc.cfg)
		}
	}
}

func (s *StudioService) startEventSubscription(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	subCtx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	if s.subCancel != nil {
		s.subCancel()
	}
	s.subCancel = cancel
	client := s.client
	s.mu.Unlock()

	evCh, errCh := client.Subscribe(subCtx)
	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				s.applyDisplayEvent(ev)
			case err, ok := <-errCh:
				if !ok {
					errCh = nil
					continue
				}
				if err != nil && !errors.Is(err, context.Canceled) {
					s.mu.Lock()
					s.connected = false
					s.connectionError = toConnectionError(err)
					snap := s.snapshotLocked()
					s.mu.Unlock()
					s.publishStateSnapshot(snap)
				}
			}
		}
	}()
}

func (s *StudioService) applyDisplayEvent(ev displaycore.DisplayEvent) {
	var removedPopouts []string
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if ev.Kind == displaycore.EventStopping {
		s.connected = false
	} else {
		s.connected = true
		s.connectionError = nil
	}
	if ev.Sessions != nil {
		s.sessions = cloneCoreSessions(ev.Sessions)
	}
	if ev.Doctor != nil {
		doc := *ev.Doctor
		s.doctor = &doc
	}
	if ev.Revision >= s.revision {
		s.revision = ev.Revision
	}
	removedPopouts = s.pruneStaleSessionsLocked()
	s.ensureValidSelectionLocked()
	onClosePopout := s.onClosePopout
	snap := s.snapshotLocked()
	s.mu.Unlock()

	for _, id := range removedPopouts {
		s.hub.RemoveSession(context.Background(), id)
		if onClosePopout != nil {
			onClosePopout(id)
		}
	}
	s.reconcileAllSinks()
	s.publishStateSnapshot(snap)
}

func encodeSSEEvent(eventName string, data []byte) []byte {
	frame := make([]byte, 0, len(eventName)+len(data)+18)
	frame = append(frame, "event: "...)
	frame = append(frame, eventName...)
	frame = append(frame, "\ndata: "...)
	frame = append(frame, data...)
	frame = append(frame, '\n', '\n')
	return frame
}

func cloneCoreSessions(src []displaycore.DisplaySession) []displaycore.DisplaySession {
	if len(src) == 0 {
		return []displaycore.DisplaySession{}
	}
	out := make([]displaycore.DisplaySession, len(src))
	copy(out, src)
	return out
}

func sortedTrueKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func streamSettingsPtr(s StreamSettings) *StreamSettings {
	cp := s
	return &cp
}

func parsePermissionKind(raw string) (displaycore.PermissionKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(displaycore.PermissionScreenRecording):
		return displaycore.PermissionScreenRecording, nil
	case string(displaycore.PermissionAccessibility):
		return displaycore.PermissionAccessibility, nil
	default:
		return "", displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Unknown permission kind %q.", raw))
	}
}

func toConnectionError(err error) *ConnectionError {
	if err == nil {
		return nil
	}
	if df, ok := displaycore.AsFailure(err); ok {
		return &ConnectionError{
			Code:      string(df.Code),
			Message:   df.Message,
			Retryable: df.IsRetryable(),
		}
	}
	return &ConnectionError{
		Code:      string(displaycore.CodeTransport),
		Message:   err.Error(),
		Retryable: true,
	}
}
