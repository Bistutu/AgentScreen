package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	closed    atomic.Bool

	// Reactive state snapshot source-of-truth.
	connected         bool
	sessions          []displaycore.DisplaySession
	optimisticCreated map[string]struct{}
	doctor            *displaycore.DisplayDoctor
	localSRGranted    bool
	localAXGranted    bool
	streamSettings    StreamSettings
	pausedIDs         map[string]bool
	popoutIDs         map[string]bool
	popoutVisible     map[string]bool
	frameSeqs         sync.Map // map[string]*atomic.Uint64 for lock-free hot-path updates
	appearance        Appearance
	language          Language
	connectionError   *ConnectionError
	studioRevision    uint64
	daemonRevision    uint64

	// View routing state for dynamic sink throttling.
	windowVisible bool
	activeView    ActiveViewState
	reconcileMu   sync.Mutex

	// Async non-blocking MyGo PreviewFrameEvent emitter.
	frameEmitOnce sync.Once
	frameEmitStop chan struct{}
	frameEmitCh   chan PreviewFrameTick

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
		version:           ver,
		configDir:         cfgDir,
		saveDir:           saveDir,
		runtimeDir:        runtimeDir,
		backendKind:       resolvedBackend,
		directMode:        direct,
		emitMyGoEvents:    opts.EmitMyGoEvents,
		headless:          opts.Headless,
		clock:             clock,
		mockCfg:           opts.MockConfig,
		components:        comp,
		hub:               hub,
		hooks:             opts.Hooks,
		sessions:          []displaycore.DisplaySession{},
		optimisticCreated: make(map[string]struct{}),
		streamSettings:    streamSettings,
		pausedIDs:         make(map[string]bool),
		popoutIDs:         make(map[string]bool),
		popoutVisible:     make(map[string]bool),
		appearance:        prefs.Appearance,
		language:          prefs.Language,
		windowVisible:     true,
		activeView: ActiveViewState{
			Mode:        LayoutStage,
			SidebarOpen: true,
		},
		frameEmitStop: make(chan struct{}),
		frameEmitCh:   make(chan PreviewFrameTick, 64),
		stateSubs:     make(map[uint64]func([]byte)),
		frameSubs:     make(map[uint64]func([]byte)),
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
	if svc.closed.Load() {
		svc.mu.Unlock()
		return errors.New("studio service is closed")
	}
	if svc.started {
		svc.mu.Unlock()
		return nil
	}
	svc.runCtx, svc.runCancel = context.WithCancel(ctx)
	svc.started = true
	runCtx := svc.runCtx
	emitMyGo := svc.emitMyGoEvents
	svc.mu.Unlock()

	if emitMyGo {
		go svc.runFrameEventEmitter()
	}
	_, err := svc.Refresh(true, true)
	svc.startEventSubscription(runCtx)
	return err
}

// CloseService stops preview streams, event subscriptions, local daemon connections, and timers.
func CloseService(svc *StudioService) error {
	if svc == nil {
		return nil
	}
	if !svc.closed.CompareAndSwap(false, true) {
		return nil
	}
	svc.mu.Lock()
	runCancel := svc.runCancel
	subCancel := svc.subCancel
	svc.runCancel = nil
	svc.subCancel = nil
	hub := svc.hub
	localSvc := svc.localService
	pool := svc.localPool
	svc.mu.Unlock()

	svc.frameEmitOnce.Do(func() { close(svc.frameEmitStop) })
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

// LatestPreviewPacketPinned returns the latest preview packet matching format ("aspf" | "jpeg")
// and baseSeq. When unchanged is true, callers should emit 204 No Content with X-Frame-Seq.
// If release is non-nil, callers must invoke it after finishing reads of data.
func LatestPreviewPacketPinned(svc *StudioService, sessionID string, baseSeq uint64, format string) (data []byte, meta stream.FrameMeta, encoding string, unchanged bool, release func(), found bool) {
	if svc == nil || svc.hub == nil {
		return nil, stream.FrameMeta{}, "", false, nil, false
	}
	return svc.hub.LatestPacketPinned(sessionID, baseSeq, format)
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
	return buildTraySummaryFromState(svc.GetState())
}

func buildTraySummaryFromState(st StudioState) TraySummary {
	backend := ""
	if st.Doctor != nil && st.Doctor.Backend != "" {
		backend = string(st.Doctor.Backend)
	}
	pausedMap := make(map[string]bool, len(st.PausedSessionIDs))
	for _, id := range st.PausedSessionIDs {
		pausedMap[id] = true
	}
	popoutMap := make(map[string]bool, len(st.PopoutSessionIDs))
	for _, id := range st.PopoutSessionIDs {
		popoutMap[id] = true
	}
	items := make([]TraySessionItem, 0, len(st.Sessions))
	for _, s := range st.Sessions {
		sf := 1
		if s.ScaleFactor != nil {
			sf = *s.ScaleFactor
		}
		var exp *time.Time
		if s.ExpiresAt != nil {
			if parsed, err := time.Parse(time.RFC3339Nano, *s.ExpiresAt); err == nil {
				exp = &parsed
			}
		}
		items = append(items, TraySessionItem{
			ID:          s.ID,
			Name:        s.Name,
			Width:       s.Size.Width,
			Height:      s.Size.Height,
			Online:      s.Online,
			HiDPI:       s.HiDPI,
			Paused:      st.StreamSettings.Paused || pausedMap[s.ID],
			PopoutOpen:  popoutMap[s.ID],
			ExpiresAt:   exp,
			ScaleFactor: sf,
		})
	}
	errMsg := ""
	if st.ConnectionError != nil {
		errMsg = st.ConnectionError.Message
	}
	return TraySummary{
		Connected:       st.Connected,
		Backend:         backend,
		ActiveCount:     len(st.Sessions),
		MaxDisplays:     displaycore.MaximumDisplays,
		SelectedID:      st.SelectedSessionID,
		Paused:          st.StreamSettings.Paused,
		Sessions:        items,
		PopoutIDs:       append([]string(nil), st.PopoutSessionIDs...),
		Language:        st.Language,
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
	if sessionID == "" {
		return
	}
	svc.mu.Lock()
	found := false
	for i := range svc.sessions {
		if svc.sessions[i].ID == sessionID {
			found = true
			break
		}
	}
	if !found && visible {
		svc.mu.Unlock()
		return
	}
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

func (s *StudioService) getClient() displaycore.DisplayClient {
	s.mu.RLock()
	c := s.client
	s.mu.RUnlock()
	return c
}

func (s *StudioService) setFrameSeq(sessionID string, seq uint64) {
	if existing, ok := s.frameSeqs.Load(sessionID); ok {
		ctr := existing.(*atomic.Uint64)
		for {
			cur := ctr.Load()
			if seq <= cur || ctr.CompareAndSwap(cur, seq) {
				return
			}
		}
	}
	ctr := &atomic.Uint64{}
	ctr.Store(seq)
	if actual, loaded := s.frameSeqs.LoadOrStore(sessionID, ctr); loaded {
		ac := actual.(*atomic.Uint64)
		for {
			cur := ac.Load()
			if seq <= cur || ac.CompareAndSwap(cur, seq) {
				return
			}
		}
	}
}

func (s *StudioService) deleteFrameSeq(sessionID string) {
	s.frameSeqs.Delete(sessionID)
}

func (s *StudioService) clearFrameSeqs() {
	s.frameSeqs.Range(func(k, _ any) bool {
		s.frameSeqs.Delete(k)
		return true
	})
}

func (s *StudioService) runFrameEventEmitter() {
	for {
		select {
		case <-s.frameEmitStop:
			return
		case tick := <-s.frameEmitCh:
			if s.closed.Load() {
				return
			}
			_ = PreviewFrameEvent.Broadcast(tick)
		}
	}
}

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

	client := s.getClient()
	sessions, rev, err := client.List(ctx, startIfNeeded)
	if err != nil {
		s.mu.Lock()
		s.connected = false
		s.connectionError = toConnectionError(err)
		s.studioRevision++
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.publishStateSnapshot(snap)
		return snap, err
	}

	var doc *displaycore.DisplayDoctor
	if includeDoctor {
		if d, docErr := client.Doctor(ctx); docErr == nil {
			doc = &d
		}
	}

	var removedPopouts []string
	s.mu.Lock()
	s.connected = true
	s.connectionError = nil
	s.sessions = cloneCoreSessions(sessions)
	clear(s.optimisticCreated)
	s.daemonRevision = rev
	s.studioRevision++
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
	if req.TTLSeconds != nil && *req.TTLSeconds <= 0 {
		return DisplaySession{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "TTL seconds must be positive.")
	}
	var namePtr *string
	if trimmed := strings.TrimSpace(req.Name); trimmed != "" {
		namePtr = &trimmed
	}
	var ttlPtr *int
	if req.Persist {
		ttlPtr = nil
	} else if req.TTLSeconds != nil {
		v := *req.TTLSeconds
		if v > displaycore.MaximumTTL {
			v = displaycore.MaximumTTL
		}
		ttlPtr = &v
	} else {
		def := defaultDisplayTTLSeconds
		ttlPtr = &def
	}

	ctx, cancel := s.callContext()
	defer cancel()

	created, err := s.getClient().Create(ctx, namePtr, size, ttlPtr, req.HiDPI)
	if err != nil {
		return DisplaySession{}, err
	}

	s.mu.Lock()
	s.connected = true
	s.connectionError = nil
	s.upsertSessionLocked(created)
	s.optimisticCreated[created.ID] = struct{}{}
	s.activeView.SelectedSessionID = created.ID
	s.studioRevision++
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

	if _, err := s.getClient().Close(ctx, sessionId); err != nil {
		return s.GetState(), err
	}

	s.mu.Lock()
	s.removeSessionLocked(sessionId)
	delete(s.optimisticCreated, sessionId)
	delete(s.pausedIDs, sessionId)
	delete(s.popoutIDs, sessionId)
	delete(s.popoutVisible, sessionId)
	s.deleteFrameSeq(sessionId)
	s.ensureValidSelectionLocked()
	s.studioRevision++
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
	now := s.clock.Now()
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
		rem := int(prev.ExpiresAt.Sub(now).Seconds())
		if rem < 60 {
			rem = defaultDisplayTTLSeconds
		}
		if rem > displaycore.MaximumTTL {
			rem = displaycore.MaximumTTL
		}
		req.TTLSeconds = &rem
	} else {
		req.Persist = true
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

	updated, err := s.getClient().Renew(ctx, sessionId, &newTTL, false)
	if err != nil {
		return DisplaySession{}, err
	}

	s.mu.Lock()
	s.upsertSessionLocked(updated)
	s.studioRevision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.publishStateSnapshot(snap)
	return toAppSession(updated), nil
}

// SetStreamSettings updates global preview capture parameters and persists them atomically.
func (s *StudioService) SetStreamSettings(settings StreamSettings) (StudioState, error) {
	norm := NormalizeStreamSettings(settings)
	s.mu.RLock()
	prefs := studioPreferences{
		Appearance:     s.appearance,
		Language:       s.language,
		StreamSettings: &norm,
	}
	cfgDir := s.configDir
	s.mu.RUnlock()

	if err := saveStudioPreferences(cfgDir, prefs); err != nil {
		return s.GetState(), err
	}

	s.mu.Lock()
	s.streamSettings = norm
	s.studioRevision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.reconcileAllSinks()
	s.publishStateSnapshot(snap)
	return snap, nil
}

// SetPaused pauses or resumes preview capture for a single session.
func (s *StudioService) SetPaused(sessionId string, paused bool) (StudioState, error) {
	s.mu.Lock()
	found := false
	for i := range s.sessions {
		if s.sessions[i].ID == sessionId {
			found = true
			break
		}
	}
	if !found {
		s.mu.Unlock()
		return s.GetState(), displaycore.NewFailure(displaycore.CodeNotFound, "Display session not found.")
	}
	if paused {
		s.pausedIDs[sessionId] = true
	} else {
		delete(s.pausedIDs, sessionId)
	}
	s.studioRevision++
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

	res, err := s.getClient().Screenshot(ctx, sessionId, &targetPath)
	if err != nil {
		return ScreenshotResult{}, err
	}

	var (
		finalPath string
		byteCount int
		sha       string
	)
	if res.Path != "" {
		finalPath = res.Path
		st, stErr := os.Stat(finalPath)
		if stErr != nil {
			return ScreenshotResult{}, stErr
		}
		byteCount = int(st.Size())
		sha = res.SHA256
		if sha == "" {
			if digest, hErr := fileSHA256(finalPath); hErr == nil {
				sha = digest
			}
		}
	} else {
		if len(res.PNG) == 0 {
			return ScreenshotResult{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Screenshot returned empty image data.")
		}
		staged, wErr := displaycore.WriteTempScreenshot(targetPath, displaycore.ScreenshotData{
			Data:   res.PNG,
			SHA256: res.SHA256,
		})
		if wErr != nil {
			return ScreenshotResult{}, wErr
		}
		if cErr := displaycore.CommitTempFile(staged); cErr != nil {
			return ScreenshotResult{}, cErr
		}
		finalPath = targetPath
		byteCount = len(res.PNG)
		sha = res.SHA256
		if sha == "" {
			sha = staged.SHA256
		}
	}
	if reveal != nil {
		_ = reveal(finalPath)
	}

	w, h := session.Size.Width, session.Size.Height
	if res.Width != nil {
		w = *res.Width
	}
	if res.Height != nil {
		h = *res.Height
	}
	return ScreenshotResult{
		SavedPath: finalPath,
		Filename:  filepath.Base(finalPath),
		Width:     w,
		Height:    h,
		Bytes:     byteCount,
		SHA256:    sha,
	}, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CopyScreenshot captures a PNG screenshot and copies it to the system clipboard.
func (s *StudioService) CopyScreenshot(sessionId string) (ScreenshotResult, error) {
	session, err := s.findSession(sessionId)
	if err != nil {
		return ScreenshotResult{}, err
	}
	ctx, cancel := s.callContext()
	defer cancel()

	res, err := s.getClient().Screenshot(ctx, sessionId, nil)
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
	if pid <= 0 {
		return s.GetState(), displaycore.NewFailure(displaycore.CodeInvalidInput, "Window PID must be positive.")
	}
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
			wins, listErr := wm.ListWindows(ctx, pid)
			if listErr != nil {
				return s.GetState(), listErr
			}
			for i, w := range wins {
				if w.ID == windowId {
					idx := i
					winIdx = &idx
					break
				}
			}
			if winIdx == nil {
				return s.GetState(), displaycore.NewFailure(displaycore.CodeNotFound, "Target window not found.")
			}
		}
		if _, err := s.getClient().Move(ctx, sessionId, pid, winIdx, nil, true); err != nil {
			return s.GetState(), err
		}
	}

	s.mu.Lock()
	s.studioRevision++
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
	s.studioRevision++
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
// Preserves the current SidebarOpen preference and avoids redundant reconciles.
func (s *StudioService) FocusStudio(sessionId string) error {
	sid := strings.TrimSpace(sessionId)
	if sid != "" {
		s.mu.Lock()
		changed := s.activeView.SelectedSessionID != sid || s.activeView.Mode != LayoutStage
		var snap StudioState
		if changed {
			s.activeView.SelectedSessionID = sid
			s.activeView.Mode = LayoutStage
			s.studioRevision++
			snap = s.snapshotLocked()
		}
		fn := s.onFocusStudio
		s.mu.Unlock()
		if changed {
			s.reconcileAllSinks()
			s.publishStateSnapshot(snap)
		}
		if fn != nil {
			fn(sid)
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
	s.mu.RLock()
	prefs := studioPreferences{
		Appearance:     norm,
		Language:       s.language,
		StreamSettings: streamSettingsPtr(s.streamSettings),
	}
	cfgDir := s.configDir
	s.mu.RUnlock()

	if err := saveStudioPreferences(cfgDir, prefs); err != nil {
		return s.GetState(), err
	}

	s.mu.Lock()
	s.appearance = norm
	onTheme := s.onThemeSync
	s.studioRevision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

	if onTheme != nil {
		onTheme(norm)
	}
	s.publishStateSnapshot(snap)
	return snap, nil
}

// SetLanguage updates and persists the Studio language preference.
func (s *StudioService) SetLanguage(language Language) (StudioState, error) {
	norm := NormalizeLanguage(language)
	s.mu.RLock()
	prefs := studioPreferences{
		Appearance:     s.appearance,
		Language:       norm,
		StreamSettings: streamSettingsPtr(s.streamSettings),
	}
	cfgDir := s.configDir
	s.mu.RUnlock()

	if err := saveStudioPreferences(cfgDir, prefs); err != nil {
		return s.GetState(), err
	}

	s.mu.Lock()
	s.language = norm
	s.studioRevision++
	snap := s.snapshotLocked()
	s.mu.Unlock()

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
	runtimeDir := s.runtimeDir
	s.mu.RUnlock()
	client := s.getClient()

	if !direct {
		_ = client.Stop(ctx, true)
		if pool != nil {
			pool.CloseAll()
		}
		waitForDaemonExit(ctx, runtimeDir, 2*time.Second)
		return s.Reconnect()
	}

	// Direct / mock mode: cleanly close all sessions and reset client state.
	_, _ = client.CloseAll(ctx)
	s.hub.StopAll(context.Background())
	s.mu.Lock()
	s.sessions = []displaycore.DisplaySession{}
	clear(s.optimisticCreated)
	s.pausedIDs = make(map[string]bool)
	s.popoutIDs = make(map[string]bool)
	s.popoutVisible = make(map[string]bool)
	s.clearFrameSeqs()
	s.activeView.SelectedSessionID = ""
	s.studioRevision++
	onClosePopout := s.onClosePopout
	s.mu.Unlock()
	if onClosePopout != nil {
		onClosePopout("")
	}
	return s.Refresh(true, true)
}

func waitForDaemonExit(ctx context.Context, runtimeDir string, maxWait time.Duration) {
	ep, err := displaycore.NewLocalEndpoint(runtimeDir)
	if err != nil {
		return
	}
	sockPath := ep.SocketPath()
	deadline := time.Now().Add(maxWait)
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sockPath); errors.Is(err, os.ErrNotExist) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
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
	s.frameSeqs.Range(func(k, _ any) bool {
		id := k.(string)
		if _, ok := active[id]; !ok {
			s.frameSeqs.Delete(id)
		}
		return true
	})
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
	frameSeqs := make(map[string]uint64, len(s.sessions))
	s.frameSeqs.Range(func(k, v any) bool {
		frameSeqs[k.(string)] = v.(*atomic.Uint64).Load()
		return true
	})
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
		SelectedSessionID:              s.activeView.SelectedSessionID,
		LayoutMode:                     NormalizeLayoutMode(s.activeView.Mode),
		SidebarOpen:                    s.activeView.SidebarOpen,
		ConnectionError:                connErr,
		Version:                        s.version,
		Revision:                       s.studioRevision,
	}
}

func (s *StudioService) publishState() {
	s.mu.Lock()
	s.studioRevision++
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.publishStateSnapshot(snap)
}

func (s *StudioService) publishStateSnapshot(snap StudioState) {
	s.mu.RLock()
	emitMyGo := s.emitMyGoEvents
	onTray := s.onTraySummary
	s.mu.RUnlock()

	if onTray != nil {
		onTray(buildTraySummaryFromState(snap))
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
	if s.closed.Load() {
		return
	}
	s.setFrameSeq(meta.SessionID, meta.Seq)

	tick := PreviewFrameTick{
		SessionID:   meta.SessionID,
		Seq:         meta.Seq,
		Width:       meta.Width,
		Height:      meta.Height,
		TimestampMs: meta.Timestamp.UnixMilli(),
		ContentType: meta.ContentType,
	}
	if s.emitMyGoEvents {
		select {
		case s.frameEmitCh <- tick:
		default:
			select {
			case <-s.frameEmitCh:
			default:
			}
			select {
			case s.frameEmitCh <- tick:
			default:
			}
		}
	}
	s.stateSubsMu.RLock()
	hasSubs := len(s.frameSubs) > 0
	s.stateSubsMu.RUnlock()
	if hasSubs {
		frame := encodePreviewFrameSSE(tick)
		s.stateSubsMu.RLock()
		for _, fn := range s.frameSubs {
			fn(frame)
		}
		s.stateSubsMu.RUnlock()
	}
}

type sinkReconcileSnapshot struct {
	hub           *stream.DisplayStreamHub
	closed        bool
	winVisible    bool
	view          ActiveViewState
	settings      StreamSettings
	primaryID     string
	sessions      []displaycore.DisplaySession
	pausedIDs     map[string]bool
	popoutVisible map[string]bool
}

func (s *StudioService) reconcileAllSinks() {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()

	s.mu.RLock()
	snap := sinkReconcileSnapshot{
		hub:           s.hub,
		closed:        s.closed.Load(),
		winVisible:    s.windowVisible,
		view:          s.activeView,
		settings:      s.streamSettings,
		primaryID:     s.resolvedPrimarySessionIDLocked(),
		sessions:      cloneCoreSessions(s.sessions),
		pausedIDs:     cloneBoolMap(s.pausedIDs),
		popoutVisible: cloneBoolMap(s.popoutVisible),
	}
	s.mu.RUnlock()

	if snap.hub == nil {
		return
	}
	for _, sess := range snap.sessions {
		applySinkReconcile(snap, sess, true)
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
	snap := sinkReconcileSnapshot{
		hub:           s.hub,
		closed:        s.closed.Load(),
		winVisible:    s.windowVisible,
		view:          s.activeView,
		settings:      s.streamSettings,
		primaryID:     s.resolvedPrimarySessionIDLocked(),
		pausedIDs:     cloneBoolMap(s.pausedIDs),
		popoutVisible: cloneBoolMap(s.popoutVisible),
	}
	s.mu.RUnlock()

	if snap.hub == nil {
		return
	}
	if !found {
		session.ID = sessionID
	}
	applySinkReconcile(snap, session, found)
}

func (s *StudioService) resolvedPrimarySessionIDLocked() string {
	if s.activeView.SelectedSessionID != "" {
		return s.activeView.SelectedSessionID
	}
	if len(s.sessions) == 0 {
		return ""
	}
	primary := s.sessions[0].ID
	for _, sess := range s.sessions {
		if sess.Online() {
			return sess.ID
		}
	}
	return primary
}

func cloneBoolMap(src map[string]bool) map[string]bool {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]bool, len(src))
	for k, v := range src {
		if v {
			out[k] = true
		}
	}
	return out
}

func applySinkReconcile(snap sinkReconcileSnapshot, session displaycore.DisplaySession, found bool) {
	ctx := context.Background()
	if snap.closed || !found {
		snap.hub.RemoveSession(ctx, session.ID)
		return
	}

	paused := snap.settings.Paused || snap.pausedIDs[session.ID]
	popoutVis := snap.popoutVisible[session.ID]

	var stageMaxEdge *int
	if !snap.settings.NativeSize {
		e := defaultStageAutoMaxEdge
		stageMaxEdge = &e
	}
	wallMaxEdge := defaultWallMaxEdge
	sidebarMaxEdge := defaultSidebarMaxEdge

	stageVisible := snap.winVisible && snap.view.Mode == LayoutStage && snap.primaryID == session.ID
	wallVisible := snap.winVisible && snap.view.Mode == LayoutWall
	sidebarVisible := snap.winVisible && snap.view.SidebarOpen && snap.view.Mode == LayoutStage && snap.primaryID != "" && snap.primaryID != session.ID

	sinks := map[string]stream.SinkConfig{
		string(stream.SinkStage): {
			Kind:        stream.SinkStage,
			MaxEdge:     stageMaxEdge,
			FPS:         snap.settings.FPS,
			ShowsCursor: snap.settings.ShowsCursor,
			Visible:     stageVisible,
		},
		string(stream.SinkWall): {
			Kind:        stream.SinkWall,
			MaxEdge:     &wallMaxEdge,
			FPS:         defaultWallFPS,
			ShowsCursor: snap.settings.ShowsCursor,
			Visible:     wallVisible,
		},
		string(stream.SinkSidebar): {
			Kind:        stream.SinkSidebar,
			MaxEdge:     &sidebarMaxEdge,
			FPS:         defaultSidebarFPS,
			ShowsCursor: false,
			Visible:     sidebarVisible,
		},
		string(stream.SinkPopout): {
			Kind:        stream.SinkPopout,
			MaxEdge:     stageMaxEdge,
			FPS:         snap.settings.FPS,
			ShowsCursor: snap.settings.ShowsCursor,
			Visible:     popoutVis,
		},
	}
	_ = snap.hub.ReconcileSession(ctx, session, paused, sinks)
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
	s.mu.Unlock()

	go func() {
		const (
			minBackoff = 100 * time.Millisecond
			maxBackoff = 2 * time.Second
		)
		backoff := minBackoff

		for {
			if subCtx.Err() != nil || s.closed.Load() {
				return
			}
			client := s.getClient()
			evCh, errCh := client.Subscribe(subCtx)
			var lastErr error
			streamEnded := false

			for !streamEnded {
				select {
				case <-subCtx.Done():
					return
				case ev, ok := <-evCh:
					if !ok {
						streamEnded = true
						break
					}
					if ev.Kind != displaycore.EventStopping {
						backoff = minBackoff
					}
					s.applyDisplayEvent(ev)
				case err, ok := <-errCh:
					if !ok {
						errCh = nil
						continue
					}
					if err != nil && !errors.Is(err, context.Canceled) {
						lastErr = err
					}
				}
			}

			// Drain errCh cleanly after evCh closes so we capture the real EOF/transport cause.
			if errCh != nil {
				select {
				case err, ok := <-errCh:
					if ok && err != nil && !errors.Is(err, context.Canceled) {
						lastErr = err
					}
				default:
				}
			}

			if subCtx.Err() != nil || s.closed.Load() {
				return
			}

			s.mu.Lock()
			s.connected = false
			if lastErr != nil {
				s.connectionError = toConnectionError(lastErr)
			}
			s.studioRevision++
			snap := s.snapshotLocked()
			s.mu.Unlock()
			s.publishStateSnapshot(snap)

			timer := time.NewTimer(backoff)
			select {
			case <-subCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}()
}

func (s *StudioService) applyDisplayEvent(ev displaycore.DisplayEvent) {
	var removedPopouts []string
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		return
	}
	if ev.Kind == displaycore.EventStopping {
		s.connected = false
		s.daemonRevision = 0
	} else {
		if ev.Kind != displaycore.EventSnapshot && ev.Revision > 0 && ev.Revision < s.daemonRevision {
			s.mu.Unlock()
			return
		}
		s.connected = true
		s.connectionError = nil
		if ev.Kind == displaycore.EventSnapshot || ev.Revision >= s.daemonRevision {
			s.daemonRevision = ev.Revision
		}
	}
	if ev.Kind == displaycore.EventRemoved || ev.Kind == displaycore.EventExpired {
		delete(s.optimisticCreated, ev.AffectedID)
	}
	if ev.Sessions != nil {
		next := cloneCoreSessions(ev.Sessions)
		if len(s.optimisticCreated) > 0 {
			seen := make(map[string]struct{}, len(next))
			for _, sess := range next {
				seen[sess.ID] = struct{}{}
				delete(s.optimisticCreated, sess.ID)
			}
			for _, prev := range s.sessions {
				if _, pending := s.optimisticCreated[prev.ID]; pending {
					if _, inNext := seen[prev.ID]; !inNext {
						next = append(next, prev)
					}
				}
			}
		}
		s.sessions = next
	}
	if ev.Doctor != nil {
		doc := *ev.Doctor
		s.doctor = &doc
	}
	s.studioRevision++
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

func encodePreviewFrameSSE(tick PreviewFrameTick) []byte {
	buf := make([]byte, 0, 192)
	buf = append(buf, "event: previewFrame\ndata: {\"sessionId\":"...)
	buf = appendJSONString(buf, tick.SessionID)
	buf = append(buf, ",\"seq\":"...)
	buf = strconv.AppendUint(buf, tick.Seq, 10)
	buf = append(buf, ",\"width\":"...)
	buf = strconv.AppendInt(buf, int64(tick.Width), 10)
	buf = append(buf, ",\"height\":"...)
	buf = strconv.AppendInt(buf, int64(tick.Height), 10)
	buf = append(buf, ",\"timestampMs\":"...)
	buf = strconv.AppendInt(buf, tick.TimestampMs, 10)
	if tick.ContentType != "" {
		buf = append(buf, ",\"contentType\":"...)
		buf = appendJSONString(buf, tick.ContentType)
	}
	buf = append(buf, "}\n\n"...)
	return buf
}

func appendJSONString(dst []byte, s string) []byte {
	const hexDigits = "0123456789abcdef"
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x20 && c != '"' && c != '\\' {
			continue
		}
		dst = append(dst, s[start:i]...)
		switch c {
		case '"', '\\':
			dst = append(dst, '\\', c)
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		case '\t':
			dst = append(dst, '\\', 't')
		default:
			dst = append(dst, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
		}
		start = i + 1
	}
	dst = append(dst, s[start:]...)
	return append(dst, '"')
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
