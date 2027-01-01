package stream

import (
	"context"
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
	Encoding    string    `json:"encoding,omitempty"`
}

// PacketResult carries a preview frame packet and metadata.
type PacketResult struct {
	Data      []byte
	Meta      FrameMeta
	Encoding  string
	Unchanged bool
	Found     bool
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
	ElidedFrames    uint64    `json:"elidedFrames"`
	LastError       string    `json:"lastError,omitempty"`
	LastTick        time.Time `json:"lastTick,omitempty"`
}

type deltaEntry struct {
	prevSeq uint64
	seq     uint64
	meta    FrameMeta
	pkt     *packetBuf
}

type sessionStream struct {
	hub     *DisplayStreamHub
	session displaycore.DisplaySession

	// Lock ordering: reconcileMu -> refMu -> mu.
	// hub.mu is never acquired while holding refMu or mu.
	reconcileMu sync.Mutex

	refMu     sync.RWMutex
	refRGBA   []byte
	refWidth  int
	refHeight int
	refSeq    uint64
	refMeta   FrameMeta
	scanner   tileDiffScanner

	mu             sync.Mutex
	sinks          map[string]SinkConfig
	paused         bool
	stream         displaycore.PreviewFrameStream
	appliedProfile *displaycore.PreviewCaptureProfile
	streamStarts   int

	keyframe    *packetBuf
	keyframeSeq uint64
	jpegPkt     *packetBuf
	jpegSeq     uint64
	deltas      [deltaRingSize]deltaEntry
	deltaNext   int

	publishedSeq uint64
	latestMeta   FrameMeta
	hasFrame     bool
	lastErr      string

	pending      *displaycore.FrameRGBA
	received     uint64
	coalesced    uint64
	presented    uint64
	elided       uint64
	notifyCh     chan struct{}
	workerStop   chan struct{}
	workerActive bool
	workerWG     sync.WaitGroup
}

// DisplayStreamHub aggregates preview sinks per virtual display session,
// computes the union capture profile (fps=max, showsCursor=any, maxEdge=nil if any nil else max),
// elides unchanged frames, emits zero-copy ASPF v1 dirty-tile deltas/keyframes with lazy JPEG
// caching, coalesces burst frames, supports live UpdateProfile without restarting streams, and
// stops capture / clears frame buffers immediately when zero visible sinks remain or paused/offline.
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

// SetOnFrameTick registers a callback fired whenever a changed frame is published.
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

// ReconcileSession atomically replaces session metadata, pause state, and sink map,
// executing a single underlying stream reconcile.
func (h *DisplayStreamHub) ReconcileSession(ctx context.Context, session displaycore.DisplaySession, paused bool, sinks map[string]SinkConfig) error {
	h.mu.Lock()
	ss, exists := h.sessions[session.ID]
	if !exists {
		if len(sinks) == 0 && paused {
			h.mu.Unlock()
			return nil
		}
		ss = &sessionStream{
			hub:     h,
			session: session,
			sinks:   make(map[string]SinkConfig, len(sinks)),
		}
		h.sessions[session.ID] = ss
	}
	h.mu.Unlock()

	cloned := make(map[string]SinkConfig, len(sinks))
	for id, cfg := range sinks {
		if cfg.FPS < 1 {
			cfg.FPS = 1
		}
		cloned[id] = cfg
	}

	ss.mu.Lock()
	ss.session = session
	ss.paused = paused
	ss.sinks = cloned
	ss.mu.Unlock()
	return ss.reconcile(ctx)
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

// LatestPacket returns the newest preview packet for sessionID with zero copy.
// When baseSeq matches the current published sequence, unchanged=true and data=nil (204 semantics).
// format="aspf" returns a cached delta packet when baseSeq matches the 4-slot delta ring,
// otherwise an ASPF v1 keyframe (zero JPEG encoding). format="" or "jpeg" returns a lazily
// encoded JPEG cached per sequence.
// Returned slices remain immutable forever and require no release callback.
func (h *DisplayStreamHub) LatestPacket(sessionID string, baseSeq uint64, format string) (data []byte, meta FrameMeta, encoding string, unchanged bool, found bool) {
	return h.latestPacket(sessionID, baseSeq, format, false)
}

// LatestPacketPinned behaves like LatestPacket but pins the returned pooled buffer until
// release is invoked, allowing steady-state zero-allocation packet serving under concurrent reads.
func (h *DisplayStreamHub) LatestPacketPinned(sessionID string, baseSeq uint64, format string) (data []byte, meta FrameMeta, encoding string, unchanged bool, release func(), found bool) {
	return h.latestPacketPinned(sessionID, baseSeq, format)
}

// LatestFrame returns an immutable zero-copy view of the newest lazily encoded JPEG frame
// and its metadata for sessionID.
func (h *DisplayStreamHub) LatestFrame(sessionID string) ([]byte, FrameMeta, bool) {
	data, meta, _, _, found := h.latestPacket(sessionID, 0, FrameFormatJPEG, false)
	if !found || len(data) == 0 {
		return nil, FrameMeta{}, false
	}
	return data, meta, true
}

func (h *DisplayStreamHub) latestPacket(sessionID string, baseSeq uint64, format string, pinned bool) (data []byte, meta FrameMeta, encoding string, unchanged bool, found bool) {
	data, meta, encoding, unchanged, release, found := h.latestPacketInternal(sessionID, baseSeq, format, pinned)
	_ = release
	return data, meta, encoding, unchanged, found
}

func (h *DisplayStreamHub) latestPacketPinned(sessionID string, baseSeq uint64, format string) (data []byte, meta FrameMeta, encoding string, unchanged bool, release func(), found bool) {
	return h.latestPacketInternal(sessionID, baseSeq, format, true)
}

func (h *DisplayStreamHub) latestPacketInternal(sessionID string, baseSeq uint64, format string, pinned bool) (data []byte, meta FrameMeta, encoding string, unchanged bool, release func(), found bool) {
	h.mu.Lock()
	ss, ok := h.sessions[sessionID]
	q := h.jpegQ
	h.mu.Unlock()
	if !ok {
		return nil, FrameMeta{}, "", false, nil, false
	}

	useASPF := format == FrameFormatASPF

	// Fast path: check unchanged / cached delta / cached keyframe / cached JPEG under ss.mu only.
	ss.mu.Lock()
	if !ss.hasFrame {
		ss.mu.Unlock()
		return nil, FrameMeta{}, "", false, nil, false
	}
	curMeta := ss.latestMeta
	curSeq := curMeta.Seq
	if baseSeq != 0 && baseSeq == curSeq {
		ss.mu.Unlock()
		return nil, curMeta, "", true, nil, true
	}

	if useASPF {
		if baseSeq != 0 {
			for i := range ss.deltas {
				d := ss.deltas[i]
				if d.pkt != nil && d.seq == curSeq && d.prevSeq == baseSeq {
					pb := d.pkt
					dm := d.meta
					var rel func()
					if pinned {
						pb.retain()
						rel = pb.release
					} else {
						pb.markUnpinned()
					}
					ss.mu.Unlock()
					return pb.bytes(), dm, EncodingDelta, false, rel, true
				}
			}
		}
		if ss.keyframe != nil && ss.keyframeSeq == curSeq {
			pb := ss.keyframe
			km := curMeta
			km.ByteLen = len(pb.bytes())
			km.ContentType = "application/octet-stream"
			km.Encoding = EncodingKeyframe
			var rel func()
			if pinned {
				pb.retain()
				rel = pb.release
			} else {
				pb.markUnpinned()
			}
			ss.mu.Unlock()
			return pb.bytes(), km, EncodingKeyframe, false, rel, true
		}
		ss.mu.Unlock()
		return ss.buildAndCacheKeyframe(pinned)
	}

	// JPEG format ("" or "jpeg"): lazy on-demand encoding cached per seq.
	if ss.jpegPkt != nil && ss.jpegSeq == curSeq {
		pb := ss.jpegPkt
		jm := curMeta
		jm.ByteLen = len(pb.bytes())
		jm.ContentType = "image/jpeg"
		jm.Encoding = EncodingJPEG
		var rel func()
		if pinned {
			pb.retain()
			rel = pb.release
		} else {
			pb.markUnpinned()
		}
		ss.mu.Unlock()
		return pb.bytes(), jm, EncodingJPEG, false, rel, true
	}
	ss.mu.Unlock()
	return ss.buildAndCacheJPEG(q, pinned)
}

func (ss *sessionStream) buildAndCacheKeyframe(pinned bool) ([]byte, FrameMeta, string, bool, func(), bool) {
	ss.refMu.RLock()
	w, h, seq := ss.refWidth, ss.refHeight, ss.refSeq
	if seq == 0 || w <= 0 || h <= 0 || len(ss.refRGBA) < w*h*4 {
		ss.refMu.RUnlock()
		return nil, FrameMeta{}, "", false, nil, false
	}
	meta := ss.refMeta
	pb := encodeASPFKeyframe(ss.refRGBA, w, h, seq)

	var toRelease *packetBuf
	var rel func()

	ss.mu.Lock()
	if !ss.hasFrame || ss.latestMeta.Seq != seq {
		// Frame advanced or cleared while building; return our valid snapshot for seq?
		// Wait: if session was cleared, report not found so pause/offline never leaks stale frames.
		if !ss.hasFrame {
			ss.mu.Unlock()
			ss.refMu.RUnlock()
			pb.release()
			return nil, FrameMeta{}, "", false, nil, false
		}
		if pinned {
			rel = pb.release
		} else {
			pb.markUnpinned()
		}
		ss.mu.Unlock()
		ss.refMu.RUnlock()
		meta.ByteLen = len(pb.bytes())
		meta.ContentType = "application/octet-stream"
		meta.Encoding = EncodingKeyframe
		return pb.bytes(), meta, EncodingKeyframe, false, rel, true
	}
	if ss.keyframe != nil && ss.keyframeSeq == seq {
		// Another reader raced and cached first; discard ours and return cached one.
		use := ss.keyframe
		if pinned {
			use.retain()
			rel = use.release
		} else {
			use.markUnpinned()
		}
		ss.mu.Unlock()
		ss.refMu.RUnlock()
		pb.release()
		meta.ByteLen = len(use.bytes())
		meta.ContentType = "application/octet-stream"
		meta.Encoding = EncodingKeyframe
		return use.bytes(), meta, EncodingKeyframe, false, rel, true
	}
	toRelease = ss.keyframe
	ss.keyframe = pb
	ss.keyframeSeq = seq
	if pinned {
		pb.retain()
		rel = pb.release
	} else {
		pb.markUnpinned()
	}
	ss.mu.Unlock()
	ss.refMu.RUnlock()

	toRelease.release()
	meta.ByteLen = len(pb.bytes())
	meta.ContentType = "application/octet-stream"
	meta.Encoding = EncodingKeyframe
	return pb.bytes(), meta, EncodingKeyframe, false, rel, true
}

func (ss *sessionStream) buildAndCacheJPEG(quality int, pinned bool) ([]byte, FrameMeta, string, bool, func(), bool) {
	// Copy refRGBA under RLock so slow JPEG encoding runs completely lock-free.
	ss.refMu.RLock()
	w, h, seq := ss.refWidth, ss.refHeight, ss.refSeq
	if seq == 0 || w <= 0 || h <= 0 || len(ss.refRGBA) < w*h*4 {
		ss.refMu.RUnlock()
		return nil, FrameMeta{}, "", false, nil, false
	}
	meta := ss.refMeta
	img := acquireRGBASnap(w, h)
	copy(img.Pix, ss.refRGBA[:w*h*4])
	ss.refMu.RUnlock()

	pb := acquirePacketBuf(&jpegPacketPool, w*h/10)
	err := jpeg.Encode(&pb.buf, img, &jpeg.Options{Quality: quality})
	releaseRGBASnap(img)
	if err != nil {
		pb.release()
		ss.mu.Lock()
		ss.lastErr = err.Error()
		ss.mu.Unlock()
		return nil, FrameMeta{}, "", false, nil, false
	}
	pb.data = pb.buf.Bytes()

	var toRelease *packetBuf
	var rel func()
	meta.ByteLen = len(pb.bytes())
	meta.ContentType = "image/jpeg"
	meta.Encoding = EncodingJPEG

	ss.mu.Lock()
	if !ss.hasFrame {
		ss.mu.Unlock()
		pb.release()
		return nil, FrameMeta{}, "", false, nil, false
	}
	if ss.latestMeta.Seq != seq {
		if pinned {
			rel = pb.release
		} else {
			pb.markUnpinned()
		}
		ss.mu.Unlock()
		return pb.bytes(), meta, EncodingJPEG, false, rel, true
	}
	if ss.jpegPkt != nil && ss.jpegSeq == seq {
		use := ss.jpegPkt
		if pinned {
			use.retain()
			rel = use.release
		} else {
			use.markUnpinned()
		}
		ss.mu.Unlock()
		pb.release()
		meta.ByteLen = len(use.bytes())
		return use.bytes(), meta, EncodingJPEG, false, rel, true
	}
	toRelease = ss.jpegPkt
	ss.jpegPkt = pb
	ss.jpegSeq = seq
	if pinned {
		pb.retain()
		rel = pb.release
	} else {
		pb.markUnpinned()
	}
	ss.mu.Unlock()

	toRelease.release()
	return pb.bytes(), meta, EncodingJPEG, false, rel, true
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
		ElidedFrames:    ss.elided,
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
	ss.pending = nil
	ss.mu.Unlock()

	if st != nil {
		_ = st.Stop(ctx)
	}
	ss.stopWorker()

	ss.clearBuffers()
}

func (ss *sessionStream) clearBuffers() {
	var toRelease [deltaRingSize + 2]*packetBuf
	n := 0

	ss.refMu.Lock()
	ss.refWidth = 0
	ss.refHeight = 0
	ss.refSeq = 0
	ss.refMeta = FrameMeta{}

	ss.mu.Lock()
	if ss.keyframe != nil {
		toRelease[n] = ss.keyframe
		n++
		ss.keyframe = nil
		ss.keyframeSeq = 0
	}
	if ss.jpegPkt != nil {
		toRelease[n] = ss.jpegPkt
		n++
		ss.jpegPkt = nil
		ss.jpegSeq = 0
	}
	for i := range ss.deltas {
		if ss.deltas[i].pkt != nil {
			toRelease[n] = ss.deltas[i].pkt
			n++
			ss.deltas[i] = deltaEntry{}
		}
	}
	ss.deltaNext = 0
	ss.latestMeta = FrameMeta{}
	ss.hasFrame = false
	ss.pending = nil
	ss.mu.Unlock()
	ss.refMu.Unlock()

	for i := 0; i < n; i++ {
		toRelease[i].release()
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
	ss.workerWG.Add(1)
	ss.mu.Unlock()

	go func() {
		defer ss.workerWG.Done()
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
	ss.workerWG.Wait()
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

	if frame.Width <= 0 || frame.Height <= 0 || len(frame.Pix) == 0 {
		return
	}
	stride := frame.Stride
	if stride == 0 {
		stride = frame.Width * 4
	}
	minLen := (frame.Height-1)*stride + frame.Width*4
	if frame.Height > 0 && len(frame.Pix) < minLen {
		return
	}

	need := frame.Width * frame.Height * 4
	resized := ss.refWidth != frame.Width || ss.refHeight != frame.Height || ss.refSeq == 0

	var (
		dirtyTiles []displaycore.DisplayRect
		fullMotion bool
		deltaPB    *packetBuf
		encoding   string
		byteLen    int
	)

	if !resized {
		var changed bool
		dirtyTiles, fullMotion, changed = ss.scanner.diff(frame.Pix, stride, ss.refRGBA, frame.Width, frame.Height, frame.DirtyRects)
		if !changed {
			ss.mu.Lock()
			ss.elided++
			ss.mu.Unlock()
			return
		}
	} else {
		fullMotion = true
	}

	ss.mu.Lock()
	if !ss.workerActive || ss.stream == nil {
		ss.mu.Unlock()
		return
	}
	prevSeq := ss.publishedSeq
	nextSeq := prevSeq + 1
	ss.mu.Unlock()

	// Build delta packet BEFORE updating refRGBA (only when dirty area <= 40%).
	if !resized && !fullMotion && len(dirtyTiles) > 0 {
		deltaPB = encodeASPFDelta(frame.Pix, stride, frame.Width, frame.Height, nextSeq, dirtyTiles)
		encoding = EncodingDelta
		byteLen = len(deltaPB.bytes())
	} else {
		encoding = EncodingKeyframe
		byteLen = ASPFHeaderSize + ASPFTileHeader + need
	}

	meta := FrameMeta{
		SessionID:   sessionID,
		Seq:         nextSeq,
		Width:       frame.Width,
		Height:      frame.Height,
		Timestamp:   frame.Timestamp,
		ByteLen:     byteLen,
		ContentType: "application/octet-stream",
		Encoding:    encoding,
	}

	// Update refRGBA under refMu.Lock(), then publish delta & metadata under mu.Lock().
	var toRelease [3]*packetBuf
	relCount := 0

	ss.refMu.Lock()
	if cap(ss.refRGBA) < need {
		ss.refRGBA = make([]byte, need)
	} else {
		ss.refRGBA = ss.refRGBA[:need]
	}
	if !resized && !fullMotion && len(dirtyTiles) > 0 {
		copyRectsIntoRef(ss.refRGBA, frame.Width, frame.Pix, stride, dirtyTiles)
	} else {
		copyFullIntoRef(ss.refRGBA, frame.Width, frame.Height, frame.Pix, stride)
	}
	ss.refWidth = frame.Width
	ss.refHeight = frame.Height
	ss.refSeq = nextSeq
	ss.refMeta = meta

	ss.mu.Lock()
	if !ss.workerActive || ss.stream == nil {
		ss.mu.Unlock()
		ss.refMu.Unlock()
		if deltaPB != nil {
			deltaPB.release()
		}
		return
	}
	ss.publishedSeq = nextSeq
	ss.latestMeta = meta
	ss.hasFrame = true
	ss.presented++

	if deltaPB != nil {
		slot := ss.deltaNext
		if ss.deltas[slot].pkt != nil {
			toRelease[relCount] = ss.deltas[slot].pkt
			relCount++
		}
		ss.deltas[slot] = deltaEntry{
			prevSeq: prevSeq,
			seq:     nextSeq,
			meta:    meta,
			pkt:     deltaPB,
		}
		ss.deltaNext = (slot + 1) % deltaRingSize
	}
	ss.mu.Unlock()
	ss.refMu.Unlock()

	for i := 0; i < relCount; i++ {
		toRelease[i].release()
	}

	ss.hub.mu.Lock()
	cb := ss.hub.onFrameTick
	ss.hub.mu.Unlock()
	if cb != nil {
		cb(meta)
	}
}

func (ss *sessionStream) handleFailure(fail *displaycore.DisplayFailure) {
	ss.mu.Lock()
	ss.stream = nil
	ss.appliedProfile = nil
	ss.pending = nil
	if fail != nil {
		ss.lastErr = fail.Message
	}
	ss.mu.Unlock()

	ss.stopWorker()
	ss.clearBuffers()
}
