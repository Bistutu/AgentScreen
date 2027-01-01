package stream

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"sync"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

// SinkKind categorizes a preview consumer surface.
type SinkKind string

const (
	SinkStage   SinkKind = "stage"
	SinkPopout  SinkKind = "popout"
	SinkWall    SinkKind = "wall"
	SinkSidebar SinkKind = "sidebar"
)

// SinkConfig specifies a single consumer sink's desired stream profile and visibility.
type SinkConfig struct {
	Kind        SinkKind
	MaxEdge     *int
	FPS         int
	ShowsCursor bool
	Visible     bool
}

// FrameMeta describes a delivered preview frame.
type FrameMeta struct {
	SessionID   string    `json:"sessionID"`
	Seq         uint64    `json:"seq"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	Timestamp   time.Time `json:"timestamp"`
	ByteLen     int       `json:"byteLen"`
	ContentType string    `json:"contentType"`
}

// StreamMetrics exposes cadence and coalescing diagnostics for a session stream.
type StreamMetrics struct {
	SessionID       string    `json:"sessionID"`
	Active          bool      `json:"active"`
	Paused          bool      `json:"paused"`
	VisibleSinks    int       `json:"visibleSinks"`
	TotalSinks      int       `json:"totalSinks"`
	StreamStarts    int       `json:"streamStarts"`
	AppliedFPS      int       `json:"appliedFPS"`
	AppliedWidth    int       `json:"appliedWidth"`
	AppliedHeight   int       `json:"appliedHeight"`
	ReceivedFrames  uint64    `json:"receivedFrames"`
	CoalescedFrames uint64    `json:"coalescedFrames"`
	PresentedFrames uint64    `json:"presentedFrames"`
	LastError       string    `json:"lastError,omitempty"`
	LastTick        time.Time `json:"lastTick,omitempty"`
}

type sessionStream struct {
	hub     *DisplayStreamHub
	session displaycore.DisplaySession

	mu             sync.Mutex
	sinks          map[string]SinkConfig
	paused         bool
	stream         displaycore.PreviewFrameStream
	appliedProfile *displaycore.PreviewCaptureProfile
	streamStarts   int

	latestJPEG []byte
	latestMeta FrameMeta
	hasFrame   bool
	lastErr    string

	pending      *displaycore.FrameRGBA
	received     uint64
	coalesced    uint64
	presented    uint64
	notifyCh     chan struct{}
	workerStop   chan struct{}
	workerActive bool
	reconcileMu  sync.Mutex
}

// DisplayStreamHub aggregates preview sinks per virtual display session,
// computes the union capture profile (fps=max, showsCursor=any, maxEdge=nil if any nil else max),
// coalesces burst frames, supports live UpdateProfile without restarting streams, and stops
// capture / clears frame buffers immediately when zero visible sinks remain or paused/offline.
type DisplayStreamHub struct {
	capture displaycore.FrameCaptureProvider
	jpegQ   int

	mu          sync.Mutex
	sessions    map[string]*sessionStream
	onFrameTick func(FrameMeta)
}

// NewDisplayStreamHub creates a hub backed by capture.
func NewDisplayStreamHub(capture displaycore.FrameCaptureProvider) *DisplayStreamHub {
	return &DisplayStreamHub{
		capture:  capture,
		jpegQ:    75,
		sessions: make(map[string]*sessionStream),
	}
}

// SetOnFrameTick registers a callback fired whenever a new frame is encoded and published.
func (h *DisplayStreamHub) SetOnFrameTick(fn func(FrameMeta)) {
	h.mu.Lock()
	h.onFrameTick = fn
	h.mu.Unlock()
}

// SetJPEGQuality configures preview JPEG quality (1..100).
func (h *DisplayStreamHub) SetJPEGQuality(q int) {
	if q < 1 {
		q = 1
	}
	if q > 100 {
		q = 100
	}
	h.mu.Lock()
	h.jpegQ = q
	h.mu.Unlock()
}

func (h *DisplayStreamHub) getOrCreateLocked(session displaycore.DisplaySession) *sessionStream {
	if ss, ok := h.sessions[session.ID]; ok {
		ss.mu.Lock()
		ss.session = session
		ss.mu.Unlock()
		return ss
	}
	ss := &sessionStream{
		hub:     h,
		session: session,
		sinks:   make(map[string]SinkConfig),
	}
	h.sessions[session.ID] = ss
	return ss
}

// SetSink registers or updates a sink for session and reconciles the underlying stream.
func (h *DisplayStreamHub) SetSink(ctx context.Context, session displaycore.DisplaySession, sinkID string, cfg SinkConfig) error {
	if cfg.FPS < 1 {
		cfg.FPS = 1
	}
	h.mu.Lock()
	ss := h.getOrCreateLocked(session)
	h.mu.Unlock()

	ss.mu.Lock()
	ss.sinks[sinkID] = cfg
	ss.mu.Unlock()
	return ss.reconcile(ctx)
}

// RemoveSink removes sinkID from sessionID and stops capture immediately if no visible sinks remain.
func (h *DisplayStreamHub) RemoveSink(ctx context.Context, sessionID, sinkID string) error {
	h.mu.Lock()
	ss, ok := h.sessions[sessionID]
	h.mu.Unlock()
	if !ok {
		return nil
	}
	ss.mu.Lock()
	delete(ss.sinks, sinkID)
	ss.mu.Unlock()
	return ss.reconcile(ctx)
}

// SetPaused pauses or resumes capture for sessionID. Pausing stops capture and clears buffers immediately.
func (h *DisplayStreamHub) SetPaused(ctx context.Context, sessionID string, paused bool) error {
	h.mu.Lock()
	ss, ok := h.sessions[sessionID]
	h.mu.Unlock()
	if !ok {
		return nil
	}
	ss.mu.Lock()
	ss.paused = paused
	ss.mu.Unlock()
	return ss.reconcile(ctx)
}

// UpdateSession refreshes session metadata (e.g. online/offline transitions) and reconciles capture.
func (h *DisplayStreamHub) UpdateSession(ctx context.Context, session displaycore.DisplaySession) error {
	h.mu.Lock()
	ss, ok := h.sessions[session.ID]
	h.mu.Unlock()
	if !ok {
		return nil
	}
	ss.mu.Lock()
	ss.session = session
	ss.mu.Unlock()
	return ss.reconcile(ctx)
}

// RemoveSession stops capture, clears buffers, and drops tracking for sessionID.
func (h *DisplayStreamHub) RemoveSession(ctx context.Context, sessionID string) {
	h.mu.Lock()
	ss, ok := h.sessions[sessionID]
	if ok {
		delete(h.sessions, sessionID)
	}
	h.mu.Unlock()
	if ok {
		ss.stopAndClear(ctx)
	}
}

// StopAll stops all active streams and clears all cached frame buffers.
func (h *DisplayStreamHub) StopAll(ctx context.Context) {
	h.mu.Lock()
	all := make([]*sessionStream, 0, len(h.sessions))
	for _, ss := range h.sessions {
		all = append(all, ss)
	}
	h.sessions = make(map[string]*sessionStream)
	h.mu.Unlock()
	for _, ss := range all {
		ss.stopAndClear(ctx)
	}
}

// LatestFrame returns a copy of the newest encoded JPEG frame and its metadata for sessionID.
func (h *DisplayStreamHub) LatestFrame(sessionID string) ([]byte, FrameMeta, bool) {
	h.mu.Lock()
	ss, ok := h.sessions[sessionID]
	h.mu.Unlock()
	if !ok {
		return nil, FrameMeta{}, false
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !ss.hasFrame || len(ss.latestJPEG) == 0 {
		return nil, FrameMeta{}, false
	}
	cp := make([]byte, len(ss.latestJPEG))
	copy(cp, ss.latestJPEG)
	return cp, ss.latestMeta, true
}

// Metrics returns diagnostic metrics for sessionID.
func (h *DisplayStreamHub) Metrics(sessionID string) (StreamMetrics, bool) {
	h.mu.Lock()
	ss, ok := h.sessions[sessionID]
	h.mu.Unlock()
	if !ok {
		return StreamMetrics{}, false
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	vis := 0
	for _, cfg := range ss.sinks {
		if cfg.Visible {
			vis++
		}
	}
	m := StreamMetrics{
		SessionID:       sessionID,
		Active:          ss.stream != nil,
		Paused:          ss.paused,
		VisibleSinks:    vis,
		TotalSinks:      len(ss.sinks),
		StreamStarts:    ss.streamStarts,
		ReceivedFrames:  ss.received,
		CoalescedFrames: ss.coalesced,
		PresentedFrames: ss.presented,
		LastError:       ss.lastErr,
		LastTick:        ss.latestMeta.Timestamp,
	}
	if ss.appliedProfile != nil {
		m.AppliedFPS = ss.appliedProfile.FPS
		m.AppliedWidth = ss.appliedProfile.Width
		m.AppliedHeight = ss.appliedProfile.Height
	}
	return m, true
}

// AggregateProfile computes the merged PreviewCaptureProfile across all visible sinks.
// Returns (profile, true) when capture should be active, or (zero, false) when disabled.
func AggregateProfile(session displaycore.DisplaySession, paused bool, sinks map[string]SinkConfig) (displaycore.PreviewCaptureProfile, bool) {
	if !session.Online() || paused {
		return displaycore.PreviewCaptureProfile{}, false
	}
	var (
		hasVisible  bool
		maxFPS      int
		showsCursor bool
		hasNilEdge  bool
		maxEdge     int
	)
	for _, cfg := range sinks {
		if !cfg.Visible {
			continue
		}
		hasVisible = true
		if cfg.FPS > maxFPS {
			maxFPS = cfg.FPS
		}
		if cfg.ShowsCursor {
			showsCursor = true
		}
		if cfg.MaxEdge == nil {
			hasNilEdge = true
		} else if *cfg.MaxEdge > maxEdge {
			maxEdge = *cfg.MaxEdge
		}
	}
	if !hasVisible {
		return displaycore.PreviewCaptureProfile{}, false
	}
	if maxFPS < 1 {
		maxFPS = 30
	}
	var edgePtr *int
	if !hasNilEdge && maxEdge > 0 {
		e := maxEdge
		edgePtr = &e
	}
	return displaycore.PreviewCaptureProfileForEdge(
		session.Size.Width,
		session.Size.Height,
		edgePtr,
		maxFPS,
		showsCursor,
	), true
}

// --- sessionStream internals ---

func (ss *sessionStream) reconcile(ctx context.Context) error {
	ss.reconcileMu.Lock()
	defer ss.reconcileMu.Unlock()

	ss.mu.Lock()
	desired, active := AggregateProfile(ss.session, ss.paused, ss.sinks)
	curStream := ss.stream
	curProfile := ss.appliedProfile
	session := ss.session
	ss.mu.Unlock()

	if !active {
		ss.stopAndClearLocked(ctx)
		return nil
	}

	// Live update without restarting if stream already exists.
	if curStream != nil {
		if curProfile != nil && *curProfile == desired {
			return nil
		}
		if err := curStream.Update(ctx, desired); err == nil {
			ss.mu.Lock()
			if ss.stream == curStream {
				p := desired
				ss.appliedProfile = &p
			}
			ss.mu.Unlock()
			return nil
		}
		// Fall through to clean restart if Update failed.
		ss.stopAndClearLocked(ctx)
	}

	if ss.hub.capture == nil {
		return displaycore.NewFailure(displaycore.CodeUnavailable, "Capture provider unavailable.")
	}

	ss.startWorker()
	newStream, err := ss.hub.capture.NewStream(
		session,
		desired,
		func(frame displaycore.FrameRGBA) { ss.enqueueFrame(frame) },
		func(fail *displaycore.DisplayFailure) { ss.handleFailure(fail) },
	)
	if err != nil {
		ss.mu.Lock()
		ss.lastErr = err.Error()
		ss.mu.Unlock()
		ss.stopWorker()
		return err
	}
	if err := newStream.Start(ctx); err != nil {
		_ = newStream.Stop(ctx)
		ss.mu.Lock()
		ss.lastErr = err.Error()
		ss.mu.Unlock()
		ss.stopWorker()
		return err
	}

	ss.mu.Lock()
	ss.stream = newStream
	p := desired
	ss.appliedProfile = &p
	ss.streamStarts++
	ss.lastErr = ""
	ss.mu.Unlock()
	return nil
}

func (ss *sessionStream) stopAndClear(ctx context.Context) {
	ss.reconcileMu.Lock()
	defer ss.reconcileMu.Unlock()
	ss.stopAndClearLocked(ctx)
}

func (ss *sessionStream) stopAndClearLocked(ctx context.Context) {
	ss.mu.Lock()
	st := ss.stream
	ss.stream = nil
	ss.appliedProfile = nil
	ss.latestJPEG = nil
	ss.latestMeta = FrameMeta{}
	ss.hasFrame = false
	ss.pending = nil
	ss.mu.Unlock()

	ss.stopWorker()
	if st != nil {
		_ = st.Stop(ctx)
	}
}

func (ss *sessionStream) startWorker() {
	ss.mu.Lock()
	if ss.workerActive {
		ss.mu.Unlock()
		return
	}
	notify := make(chan struct{}, 1)
	stop := make(chan struct{})
	ss.notifyCh = notify
	ss.workerStop = stop
	ss.workerActive = true
	ss.mu.Unlock()

	go func() {
		for {
			select {
			case <-stop:
				return
			case <-notify:
				ss.drainPending()
			}
		}
	}()
}

func (ss *sessionStream) stopWorker() {
	ss.mu.Lock()
	if !ss.workerActive {
		ss.mu.Unlock()
		return
	}
	stop := ss.workerStop
	ss.workerActive = false
	ss.workerStop = nil
	ss.notifyCh = nil
	ss.pending = nil
	ss.mu.Unlock()
	close(stop)
}

func (ss *sessionStream) enqueueFrame(frame displaycore.FrameRGBA) {
	ss.mu.Lock()
	if !ss.workerActive {
		ss.mu.Unlock()
		return
	}
	ss.received++
	if ss.pending != nil {
		ss.coalesced++
	}
	f := frame
	ss.pending = &f
	notify := ss.notifyCh
	ss.mu.Unlock()
	select {
	case notify <- struct{}{}:
	default:
	}
}

func (ss *sessionStream) drainPending() {
	ss.mu.Lock()
	if !ss.workerActive || ss.pending == nil {
		ss.mu.Unlock()
		return
	}
	frame := *ss.pending
	ss.pending = nil
	sessionID := ss.session.ID
	ss.mu.Unlock()

	ss.hub.mu.Lock()
	q := ss.hub.jpegQ
	cb := ss.hub.onFrameTick
	ss.hub.mu.Unlock()

	encoded, err := encodeFrameJPEG(frame, q)
	if err != nil {
		ss.mu.Lock()
		ss.lastErr = err.Error()
		ss.mu.Unlock()
		return
	}
	meta := FrameMeta{
		SessionID:   sessionID,
		Seq:         frame.Seq,
		Width:       frame.Width,
		Height:      frame.Height,
		Timestamp:   frame.Timestamp,
		ByteLen:     len(encoded),
		ContentType: "image/jpeg",
	}

	ss.mu.Lock()
	if !ss.workerActive || ss.stream == nil {
		ss.mu.Unlock()
		return
	}
	ss.latestJPEG = encoded
	ss.latestMeta = meta
	ss.hasFrame = true
	ss.presented++
	ss.mu.Unlock()

	if cb != nil {
		cb(meta)
	}
}

func (ss *sessionStream) handleFailure(fail *displaycore.DisplayFailure) {
	ss.mu.Lock()
	ss.stream = nil
	ss.appliedProfile = nil
	ss.latestJPEG = nil
	ss.latestMeta = FrameMeta{}
	ss.hasFrame = false
	ss.pending = nil
	if fail != nil {
		ss.lastErr = fail.Message
	}
	ss.mu.Unlock()
	ss.stopWorker()
}

func encodeFrameJPEG(frame displaycore.FrameRGBA, quality int) ([]byte, error) {
	stride := frame.Stride
	if stride == 0 {
		stride = frame.Width * 4
	}
	img := &image.RGBA{
		Pix:    frame.Pix,
		Stride: stride,
		Rect:   image.Rect(0, 0, frame.Width, frame.Height),
	}
	var buf bytes.Buffer
	buf.Grow(frame.Width * frame.Height / 10)
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
