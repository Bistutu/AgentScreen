package service

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

// DisplayService implements all 10 DisplayCore RPC operations, manages a single
// aligned TTL expiration timer, and coordinates clean shutdown.
type DisplayService struct {
	Registry    *displaycore.DisplayRegistry
	BackendKind displaycore.BackendKind

	backend             displaycore.DisplayBackend
	capture             displaycore.FrameCaptureProvider
	windowManager       displaycore.WindowManaging
	permissions         displaycore.PermissionProviding
	clock               displaycore.Clock
	onShutdown          func()
	onInvalidateAll     func()
	onInvalidateDisplay func(uint32)

	opMu                 sync.RWMutex // RLock for OpCreate, Lock for OpStop (prevents Create/Stop TOCTOU)
	mu                   sync.Mutex
	stopping             bool
	ttlTimer             *time.Timer
	hasScheduledDeadline bool
	scheduledDeadline    time.Time
	timerGen             uint64

	subMu      sync.Mutex
	subs       map[uint64]*serviceSub
	nextSubID  uint64
	hubRunning bool
	hubCancel  func()
}

type serviceSub struct {
	ch      chan displaycore.DisplayEvent
	closed  bool
	lastRev uint64
}

// NewDisplayService constructs a DisplayService from RuntimeComponents.
func NewDisplayService(comp RuntimeComponents, capacity int, onShutdown func()) *DisplayService {
	clock := comp.Clock
	if clock == nil {
		clock = displaycore.SystemClock{}
	}
	return &DisplayService{
		Registry:            displaycore.NewDisplayRegistry(comp.Backend, clock, capacity),
		BackendKind:         comp.BackendKind,
		backend:             comp.Backend,
		capture:             comp.Capture,
		windowManager:       comp.WindowManager,
		permissions:         comp.Permissions,
		clock:               clock,
		onShutdown:          onShutdown,
		onInvalidateAll:     comp.OnInvalidateAll,
		onInvalidateDisplay: comp.OnInvalidateDisplay,
	}
}

// NewDisplayServiceForBackend is a convenience constructor resolving components via NewComponents.
func NewDisplayServiceForBackend(kind displaycore.BackendKind, clock displaycore.Clock, capacity int, onShutdown func()) *DisplayService {
	return NewDisplayService(NewComponents(kind, clock, nil), capacity, onShutdown)
}

// MakeDoctor returns the current health and permission snapshot.
func (s *DisplayService) MakeDoctor() displaycore.DisplayDoctor {
	count := s.Registry.Count()
	return s.makeDoctorWithCount(count)
}

func (s *DisplayService) makeDoctorWithCount(count int) displaycore.DisplayDoctor {
	sr := s.permissions.ScreenRecordingStatus()
	ax := s.permissions.AccessibilityStatus()
	return displaycore.DisplayDoctor{
		PID:                     int32(os.Getpid()),
		VirtualDisplayAvailable: s.backend.IsAvailable(),
		ScreenRecordingGranted:  sr.IsAuthorized(),
		AccessibilityGranted:    ax.IsAuthorized(),
		Backend:                 s.BackendKind,
		Version:                 buildinfo.Version,
		ScreenRecordingStatus:   sr,
		AccessibilityStatus:     ax,
		ActiveDisplayCount:      &count,
	}
}

func (s *DisplayService) makeDoctorWithRevision() (displaycore.DisplayDoctor, uint64) {
	count, rev := s.Registry.CountWithRevision()
	return s.makeDoctorWithCount(count), rev
}

// Subscribe streams registry events enriched with doctor snapshots.
// MakeDoctor() is computed once per display event and shared across all subscribers.
func (s *DisplayService) Subscribe() (<-chan displaycore.DisplayEvent, func()) {
	s.subMu.Lock()
	if s.subs == nil {
		s.subs = make(map[uint64]*serviceSub)
	}
	s.nextSubID++
	subID := s.nextSubID
	sessions, rev := s.Registry.ListWithRevision()
	doc := s.makeDoctorWithCount(len(sessions))
	sub := &serviceSub{
		ch:      make(chan displaycore.DisplayEvent, 64),
		lastRev: rev,
	}
	sub.ch <- displaycore.DisplayEvent{
		Revision: rev,
		Kind:     displaycore.EventSnapshot,
		Sessions: sessions,
		Doctor:   &doc,
	}
	s.subs[subID] = sub
	if !s.hubRunning {
		rawCh, rawCancel := s.Registry.Subscribe()
		s.hubRunning = true
		s.hubCancel = rawCancel
		go s.runEventHub(rawCh)
	}
	s.subMu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.subMu.Lock()
			if cur, ok := s.subs[subID]; ok {
				delete(s.subs, subID)
				if !cur.closed {
					cur.closed = true
					close(cur.ch)
				}
			}
			var stopHub func()
			if len(s.subs) == 0 && s.hubRunning {
				s.hubRunning = false
				stopHub = s.hubCancel
				s.hubCancel = nil
			}
			s.subMu.Unlock()
			if stopHub != nil {
				stopHub()
			}
		})
	}
	return sub.ch, cancel
}

func (s *DisplayService) runEventHub(rawCh <-chan displaycore.DisplayEvent) {
	for ev := range rawCh {
		s.subMu.Lock()
		needed := false
		for _, sub := range s.subs {
			if !sub.closed && (ev.Kind == displaycore.EventStopping || ev.Revision > sub.lastRev) {
				needed = true
				break
			}
		}
		s.subMu.Unlock()
		if !needed {
			continue
		}
		doc := s.makeDoctorWithCount(len(ev.Sessions))
		ev.Doctor = &doc
		s.subMu.Lock()
		for _, sub := range s.subs {
			if sub.closed {
				continue
			}
			if ev.Kind != displaycore.EventStopping && ev.Revision <= sub.lastRev {
				continue
			}
			sub.lastRev = ev.Revision
			select {
			case sub.ch <- ev:
			default:
				select {
				case <-sub.ch:
				default:
				}
				select {
				case sub.ch <- ev:
				default:
				}
			}
		}
		s.subMu.Unlock()
	}
	s.subMu.Lock()
	for id, sub := range s.subs {
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
		delete(s.subs, id)
	}
	s.hubRunning = false
	s.hubCancel = nil
	s.subMu.Unlock()
}

// Respond executes a single DisplayRequest and never panics or returns an unhandled error.
func (s *DisplayService) Respond(ctx context.Context, req displaycore.DisplayRequest) displaycore.DisplayResponse {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.Version != displaycore.SupportedProtocol {
		return displaycore.DisplayResponse{
			Error: displaycore.NewFailureWithOptions(
				displaycore.CodeInvalidInput,
				"This client and service use different protocol versions. Restart AgentScreen.",
				"Quit AgentScreen and reopen it so the app and CLI match.",
				false,
			),
		}
	}
	if s.isStopping() {
		return displaycore.DisplayResponse{
			Error: displaycore.NewFailureWithOptions(
				displaycore.CodeBusy,
				"The AgentScreen service is stopping.",
				"",
				true,
			),
		}
	}

	res, err := s.handle(ctx, req)
	s.scheduleExpiration()
	if err != nil {
		if df, ok := displaycore.AsFailure(err); ok {
			return displaycore.DisplayResponse{Error: df}
		}
		if ctx.Err() != nil {
			return displaycore.DisplayResponse{Error: displaycore.NewFailure(displaycore.CodeCancelled, "The request was cancelled.")}
		}
		code := displaycore.CodeUnavailable
		if req.Operation == displaycore.OpScreenshot {
			code = displaycore.CodeCaptureFailed
		}
		return displaycore.DisplayResponse{Error: displaycore.NewFailure(code, err.Error())}
	}
	return res
}

func (s *DisplayService) isStopping() bool {
	s.mu.Lock()
	st := s.stopping
	s.mu.Unlock()
	return st
}

func (s *DisplayService) handle(ctx context.Context, req displaycore.DisplayRequest) (displaycore.DisplayResponse, error) {
	switch req.Operation {
	case displaycore.OpDoctor:
		doc, rev := s.makeDoctorWithRevision()
		return displaycore.DisplayResponse{Doctor: &doc, Revision: &rev}, nil

	case displaycore.OpList:
		sessions, rev := s.Registry.ListWithRevision()
		return displaycore.DisplayResponse{Sessions: sessions, Revision: &rev}, nil

	case displaycore.OpCreate:
		if req.Size == nil {
			return displaycore.DisplayResponse{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply a display resolution.")
		}
		var ttl *int
		if req.Persist == nil || !*req.Persist {
			ttl = req.TTL
		}
		hiDPI := req.HiDPI != nil && *req.HiDPI
		s.opMu.RLock()
		if s.isStopping() {
			s.opMu.RUnlock()
			return displaycore.DisplayResponse{}, displaycore.NewFailureWithOptions(
				displaycore.CodeBusy,
				"The AgentScreen service is stopping.",
				"",
				true,
			)
		}
		session, err := s.Registry.Create(ctx, req.Name, *req.Size, ttl, hiDPI)
		s.opMu.RUnlock()
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		if s.BackendKind == displaycore.BackendMacOS && s.onInvalidateAll != nil {
			s.onInvalidateAll()
		}
		rev := s.Registry.Revision()
		return displaycore.DisplayResponse{Session: &session, Revision: &rev}, nil

	case displaycore.OpClose:
		id, err := req.SessionID()
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		closed, err := s.Registry.Close(id)
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		if s.BackendKind == displaycore.BackendMacOS && s.onInvalidateDisplay != nil {
			s.onInvalidateDisplay(closed.DisplayID)
		}
		rev := s.Registry.Revision()
		return displaycore.DisplayResponse{Session: &closed, Revision: &rev}, nil

	case displaycore.OpCloseAll:
		closed := s.Registry.CloseAll()
		if closed == nil {
			closed = []displaycore.DisplaySession{}
		}
		if s.BackendKind == displaycore.BackendMacOS && s.onInvalidateAll != nil {
			s.onInvalidateAll()
		}
		rev := s.Registry.Revision()
		return displaycore.DisplayResponse{Sessions: closed, Revision: &rev}, nil

	case displaycore.OpRenew:
		id, err := req.SessionID()
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		var newTTL *int
		if req.Persist != nil && *req.Persist {
			newTTL = nil
		} else if req.TTL != nil {
			newTTL = req.TTL
		} else {
			return displaycore.DisplayResponse{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply --ttl <seconds> or --persist.")
		}
		updated, err := s.Registry.Renew(id, newTTL)
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		rev := s.Registry.Revision()
		return displaycore.DisplayResponse{Session: &updated, Revision: &rev}, nil

	case displaycore.OpScreenshot:
		session, err := s.onlineSession(req)
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		if req.OutputPath != nil {
			captured, err := s.capture.CaptureTempFile(ctx, session, *req.OutputPath)
			if err != nil {
				return displaycore.DisplayResponse{}, err
			}
			current, err := s.onlineSession(req)
			if err != nil {
				s.capture.DiscardTempFile(captured)
				return displaycore.DisplayResponse{}, err
			}
			if current.DisplayID != session.DisplayID {
				s.capture.DiscardTempFile(captured)
				return displaycore.DisplayResponse{}, displaycore.NewFailure(displaycore.CodeOffline, "The virtual display changed during capture.")
			}
			if err := s.capture.CommitTempFile(captured); err != nil {
				return displaycore.DisplayResponse{}, err
			}
			w, h := captured.Width, captured.Height
			nonUniform := captured.NonUniformPixels
			rev := s.Registry.Revision()
			return displaycore.DisplayResponse{
				Session:          &current,
				Path:             captured.TargetPath,
				SHA256:           captured.SHA256,
				Width:            &w,
				Height:           &h,
				NonUniformPixels: &nonUniform,
				Revision:         &rev,
			}, nil
		}
		shot, err := s.capture.Screenshot(ctx, session)
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		current, err := s.onlineSession(req)
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		if current.DisplayID != session.DisplayID {
			return displaycore.DisplayResponse{}, displaycore.NewFailure(displaycore.CodeOffline, "The virtual display changed during capture.")
		}
		w, h := shot.Width, shot.Height
		nonUniform := shot.NonUniformPixels
		rev := s.Registry.Revision()
		return displaycore.DisplayResponse{
			Session:          &current,
			PNG:              shot.Data,
			SHA256:           shot.SHA256,
			Width:            &w,
			Height:           &h,
			NonUniformPixels: &nonUniform,
			Revision:         &rev,
		}, nil

	case displaycore.OpMove:
		session, err := s.onlineSession(req)
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		var dest *displaycore.DisplayRect
		if session.VisibleBounds != nil {
			dest = session.VisibleBounds
		} else {
			dest = session.Bounds
		}
		if req.PID == nil || dest == nil {
			return displaycore.DisplayResponse{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply the application PID.")
		}
		fit := req.FitIfNeeded != nil && *req.FitIfNeeded
		if err := s.windowManager.Move(ctx, *req.PID, req.Window, req.Name, *dest, fit); err != nil {
			return displaycore.DisplayResponse{}, err
		}
		rev := s.Registry.Revision()
		return displaycore.DisplayResponse{Session: &session, Revision: &rev}, nil

	case displaycore.OpStop:
		s.opMu.Lock()
		_ = s.Registry.Expire()
		if req.Force != nil && *req.Force {
			_ = s.Registry.CloseAll()
			if s.BackendKind == displaycore.BackendMacOS && s.onInvalidateAll != nil {
				s.onInvalidateAll()
			}
		}
		if !s.Registry.IsEmpty() {
			s.opMu.Unlock()
			return displaycore.DisplayResponse{}, displaycore.NewFailureWithOptions(
				displaycore.CodeBusy,
				"Close your displays before stopping AgentScreen.",
				"Close active displays or pass --force.",
				false,
			)
		}
		s.mu.Lock()
		s.stopping = true
		s.stopTimerLocked()
		onShutdown := s.onShutdown
		s.mu.Unlock()
		s.opMu.Unlock()
		s.Registry.NotifyStopping()
		if onShutdown != nil {
			// Yield 30ms so LocalServer flushes the stop reply before shutting down.
			go func() {
				time.Sleep(30 * time.Millisecond)
				onShutdown()
			}()
		}
		rev := s.Registry.Revision()
		return displaycore.DisplayResponse{Revision: &rev}, nil

	case displaycore.OpSubscribe:
		sessions, rev := s.Registry.ListWithRevision()
		doc := s.makeDoctorWithCount(len(sessions))
		ev := displaycore.DisplayEvent{
			Revision: rev,
			Kind:     displaycore.EventSnapshot,
			Sessions: sessions,
			Doctor:   &doc,
		}
		return displaycore.DisplayResponse{
			Sessions: sessions,
			Doctor:   &doc,
			Revision: &rev,
			Event:    &ev,
		}, nil

	default:
		return displaycore.DisplayResponse{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Unknown operation.")
	}
}

func (s *DisplayService) onlineSession(req displaycore.DisplayRequest) (displaycore.DisplaySession, error) {
	id, err := req.SessionID()
	if err != nil {
		return displaycore.DisplaySession{}, err
	}
	session, err := s.Registry.Session(id)
	if err != nil {
		return displaycore.DisplaySession{}, err
	}
	if !session.Online() {
		return displaycore.DisplaySession{}, displaycore.NewFailureWithOptions(
			displaycore.CodeOffline,
			"The virtual display is offline. Close it and create a new one.",
			"Close this display and recreate it.",
			false,
		)
	}
	return session, nil
}

// ExpireAfterWake immediately expires overdue sessions and reschedules the single TTL timer.
func (s *DisplayService) ExpireAfterWake() {
	_ = s.Registry.Expire()
	s.scheduleExpiration()
}

// HandleScreenParametersChanged invalidates capture caches and refreshes display geometry.
func (s *DisplayService) HandleScreenParametersChanged() {
	if s.BackendKind == displaycore.BackendMacOS && s.onInvalidateAll != nil {
		s.onInvalidateAll()
	}
	s.Registry.InvalidateTopology()
}

// Shutdown deterministically stops timers, closes all displays, and notifies subscribers.
func (s *DisplayService) Shutdown() {
	s.mu.Lock()
	s.stopping = true
	s.stopTimerLocked()
	s.mu.Unlock()
	_ = s.Registry.CloseAll()
	if s.BackendKind == displaycore.BackendMacOS && s.onInvalidateAll != nil {
		s.onInvalidateAll()
	}
	s.Registry.NotifyStopping()
}

func (s *DisplayService) scheduleExpiration() {
	deadline := s.Registry.NextExpiration()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		s.stopTimerLocked()
		return
	}
	if deadline == nil {
		if s.ttlTimer != nil || s.hasScheduledDeadline {
			s.stopTimerLocked()
		}
		return
	}
	if s.hasScheduledDeadline && s.scheduledDeadline.Equal(*deadline) && s.ttlTimer != nil {
		return
	}
	s.stopTimerLocked()
	remaining := deadline.Sub(s.clock.Now())
	if remaining <= 0 {
		go s.ExpireAfterWake()
		return
	}
	maxDur := time.Duration(displaycore.MaximumTTL) * time.Second
	if remaining > maxDur {
		remaining = maxDur
	}
	if remaining < time.Millisecond {
		remaining = time.Millisecond
	}
	s.hasScheduledDeadline = true
	s.scheduledDeadline = *deadline
	s.timerGen++
	gen := s.timerGen
	s.ttlTimer = time.AfterFunc(remaining, func() {
		s.mu.Lock()
		valid := !s.stopping && s.timerGen == gen
		if valid {
			s.hasScheduledDeadline = false
			s.scheduledDeadline = time.Time{}
			s.ttlTimer = nil
		}
		s.mu.Unlock()
		if valid {
			s.ExpireAfterWake()
		}
	})
}

func (s *DisplayService) stopTimerLocked() {
	if s.ttlTimer != nil {
		s.ttlTimer.Stop()
		s.ttlTimer = nil
	}
	s.hasScheduledDeadline = false
	s.scheduledDeadline = time.Time{}
	s.timerGen++
}

// --- DirectClient (in-process DisplayClient) ---

// DirectClient implements displaycore.DisplayClient directly against an in-process DisplayService.
type DirectClient struct {
	Service *DisplayService
}

// NewDirectClient returns an in-process DisplayClient backed by svc.
func NewDirectClient(svc *DisplayService) *DirectClient {
	return &DirectClient{Service: svc}
}

func (c *DirectClient) Doctor(ctx context.Context) (displaycore.DisplayDoctor, error) {
	res := c.Service.Respond(ctx, displaycore.NewRequest(displaycore.OpDoctor))
	if res.Error != nil {
		return displaycore.DisplayDoctor{}, res.Error
	}
	return *res.Doctor, nil
}

func (c *DirectClient) List(ctx context.Context, _ bool) ([]displaycore.DisplaySession, uint64, error) {
	res := c.Service.Respond(ctx, displaycore.NewRequest(displaycore.OpList))
	if res.Error != nil {
		return nil, 0, res.Error
	}
	var rev uint64
	if res.Revision != nil {
		rev = *res.Revision
	}
	return res.Sessions, rev, nil
}

func (c *DirectClient) Create(ctx context.Context, name *string, size displaycore.PixelSize, ttl *int, hiDPI bool) (displaycore.DisplaySession, error) {
	req := displaycore.NewRequest(displaycore.OpCreate)
	req.Name = name
	req.Size = &size
	req.TTL = ttl
	if hiDPI {
		req.HiDPI = &hiDPI
	}
	res := c.Service.Respond(ctx, req)
	if res.Error != nil {
		return displaycore.DisplaySession{}, res.Error
	}
	return *res.Session, nil
}

func (c *DirectClient) Close(ctx context.Context, id string) (displaycore.DisplaySession, error) {
	req := displaycore.NewRequest(displaycore.OpClose)
	req.ID = id
	res := c.Service.Respond(ctx, req)
	if res.Error != nil {
		return displaycore.DisplaySession{}, res.Error
	}
	return *res.Session, nil
}

func (c *DirectClient) CloseAll(ctx context.Context) ([]displaycore.DisplaySession, error) {
	res := c.Service.Respond(ctx, displaycore.NewRequest(displaycore.OpCloseAll))
	if res.Error != nil {
		return nil, res.Error
	}
	return res.Sessions, nil
}

func (c *DirectClient) Renew(ctx context.Context, id string, ttl *int, persist bool) (displaycore.DisplaySession, error) {
	req := displaycore.NewRequest(displaycore.OpRenew)
	req.ID = id
	if persist {
		req.Persist = &persist
	} else {
		req.TTL = ttl
	}
	res := c.Service.Respond(ctx, req)
	if res.Error != nil {
		return displaycore.DisplaySession{}, res.Error
	}
	return *res.Session, nil
}

func (c *DirectClient) Screenshot(ctx context.Context, id string, outputPath *string) (displaycore.DisplayResponse, error) {
	req := displaycore.NewRequest(displaycore.OpScreenshot)
	req.ID = id
	req.OutputPath = outputPath
	res := c.Service.Respond(ctx, req)
	if res.Error != nil {
		return displaycore.DisplayResponse{}, res.Error
	}
	return res, nil
}

func (c *DirectClient) Move(ctx context.Context, id string, pid int32, window *int, title *string, fitIfNeeded bool) (displaycore.DisplaySession, error) {
	req := displaycore.NewRequest(displaycore.OpMove)
	req.ID = id
	req.PID = &pid
	req.Window = window
	req.Name = title
	if fitIfNeeded {
		req.FitIfNeeded = &fitIfNeeded
	}
	res := c.Service.Respond(ctx, req)
	if res.Error != nil {
		return displaycore.DisplaySession{}, res.Error
	}
	return *res.Session, nil
}

func (c *DirectClient) Stop(ctx context.Context, force bool) error {
	req := displaycore.NewRequest(displaycore.OpStop)
	if force {
		req.Force = &force
	}
	res := c.Service.Respond(ctx, req)
	if res.Error != nil {
		return res.Error
	}
	return nil
}

func (c *DirectClient) Subscribe(ctx context.Context) (<-chan displaycore.DisplayEvent, <-chan error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rawCh, cancel := c.Service.Subscribe()
	out := make(chan displaycore.DisplayEvent, 64)
	errs := make(chan error)
	go func() {
		defer close(out)
		defer close(errs)
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-rawCh:
				if !ok {
					return
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, errs
}
