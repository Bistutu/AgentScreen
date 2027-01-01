package stream

import (
	"bytes"
	"context"
	"image/jpeg"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

type testCaptureProvider struct {
	mu      sync.Mutex
	stream  *testFrameStream
	starts  int
	updates int
	stops   int
}

func (p *testCaptureProvider) Screenshot(context.Context, displaycore.DisplaySession) (displaycore.ScreenshotData, error) {
	return displaycore.ScreenshotData{}, nil
}
func (p *testCaptureProvider) CaptureTempFile(context.Context, displaycore.DisplaySession, string) (displaycore.TempScreenshotFile, error) {
	return displaycore.TempScreenshotFile{}, nil
}
func (p *testCaptureProvider) CommitTempFile(displaycore.TempScreenshotFile) error { return nil }
func (p *testCaptureProvider) DiscardTempFile(displaycore.TempScreenshotFile)      {}

func (p *testCaptureProvider) NewStream(
	_ displaycore.DisplaySession,
	_ displaycore.PreviewCaptureProfile,
	onFrame func(displaycore.FrameRGBA),
	onFailure func(*displaycore.DisplayFailure),
) (displaycore.PreviewFrameStream, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := &testFrameStream{
		prov:      p,
		onFrame:   onFrame,
		onFailure: onFailure,
	}
	p.stream = st
	return st, nil
}

type testFrameStream struct {
	prov      *testCaptureProvider
	onFrame   func(displaycore.FrameRGBA)
	onFailure func(*displaycore.DisplayFailure)
}

func (s *testFrameStream) Start(context.Context) error {
	s.prov.mu.Lock()
	s.prov.starts++
	s.prov.mu.Unlock()
	return nil
}

func (s *testFrameStream) Update(context.Context, displaycore.PreviewCaptureProfile) error {
	s.prov.mu.Lock()
	s.prov.updates++
	s.prov.mu.Unlock()
	return nil
}

func (s *testFrameStream) Stop(context.Context) error {
	s.prov.mu.Lock()
	s.prov.stops++
	s.prov.mu.Unlock()
	return nil
}

func newTestSession(id string, w, h int) displaycore.DisplaySession {
	b := displaycore.DisplayRect{X: 0, Y: 0, Width: w, Height: h}
	return displaycore.DisplaySession{
		ID:        id,
		Name:      "ASPF Test",
		DisplayID: 0x5F00_1234,
		Size:      displaycore.PixelSize{Width: w, Height: h},
		Bounds:    &b,
		State:     displaycore.StateOnline,
		Backend:   displaycore.BackendMock,
	}
}

func fillSolidRGBA(w, h int, r, g, b, a byte) []byte {
	pix := make([]byte, w*h*4)
	for i := 0; i < len(pix); i += 4 {
		pix[i] = r
		pix[i+1] = g
		pix[i+2] = b
		pix[i+3] = a
	}
	return pix
}

func paintRectRGBA(pix []byte, w, x, y, rw, rh int, r, g, b, a byte) {
	stride := w * 4
	for row := y; row < y+rh; row++ {
		off := row*stride + x*4
		for col := 0; col < rw; col++ {
			pix[off+col*4] = r
			pix[off+col*4+1] = g
			pix[off+col*4+2] = b
			pix[off+col*4+3] = a
		}
	}
}

func applyASPFTiles(dst []byte, w int, tiles []ASPFTile) {
	stride := w * 4
	for _, tile := range tiles {
		rowBytes := int(tile.W) * 4
		for row := 0; row < int(tile.H); row++ {
			dstOff := (int(tile.Y)+row)*stride + int(tile.X)*4
			srcOff := row * rowBytes
			copy(dst[dstOff:dstOff+rowBytes], tile.RGBA[srcOff:srcOff+rowBytes])
		}
	}
}

func waitTick(t *testing.T, ch <-chan FrameMeta, wantSeq uint64) FrameMeta {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case m := <-ch:
			if m.Seq >= wantSeq {
				return m
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for frame tick seq %d", wantSeq)
		}
	}
}

func waitElided(t *testing.T, hub *DisplayStreamHub, id string, want uint64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m, ok := hub.Metrics(id); ok && m.ElidedFrames >= want {
			return
		}
		time.Sleep(1 * time.Millisecond)
	}
	m, _ := hub.Metrics(id)
	t.Fatalf("timed out waiting for elidedFrames >= %d, got %d", want, m.ElidedFrames)
}

func TestASPF_IdleFrameElisionAnd204Semantics(t *testing.T) {
	const w, h = 320, 180
	prov := &testCaptureProvider{}
	hub := NewDisplayStreamHub(prov)
	ticks := make(chan FrameMeta, 16)
	var tickCount atomic.Int64
	hub.SetOnFrameTick(func(m FrameMeta) {
		tickCount.Add(1)
		ticks <- m
	})
	defer hub.StopAll(context.Background())

	sess := newTestSession("idle-1", w, h)
	if err := hub.SetSink(context.Background(), sess, "stage", SinkConfig{Kind: SinkStage, FPS: 60, Visible: true}); err != nil {
		t.Fatal(err)
	}

	base := fillSolidRGBA(w, h, 0x10, 0x20, 0x30, 0xFF)
	prov.stream.onFrame(displaycore.FrameRGBA{Width: w, Height: h, Stride: w * 4, Pix: base, Seq: 1, Timestamp: time.Now()})
	m1 := waitTick(t, ticks, 1)
	if m1.Seq != 1 || m1.Encoding != EncodingKeyframe {
		t.Fatalf("unexpected first tick: %+v", m1)
	}

	// Push identical frame with unknown DirtyRects (nil) -> must be elided.
	copyBase := append([]byte(nil), base...)
	prov.stream.onFrame(displaycore.FrameRGBA{Width: w, Height: h, Stride: w * 4, Pix: copyBase, Seq: 2, Timestamp: time.Now()})
	waitElided(t, hub, sess.ID, 1)

	// Push identical frame with explicit empty DirtyRects -> must be elided.
	prov.stream.onFrame(displaycore.FrameRGBA{Width: w, Height: h, Stride: w * 4, Pix: copyBase, Seq: 3, Timestamp: time.Now(), DirtyRects: []displaycore.DisplayRect{}})
	waitElided(t, hub, sess.ID, 2)

	// Push identical frame with bogus DirtyRects -> still elided after row-wise bytes.Equal.
	prov.stream.onFrame(displaycore.FrameRGBA{
		Width: w, Height: h, Stride: w * 4, Pix: copyBase, Seq: 4, Timestamp: time.Now(),
		DirtyRects: []displaycore.DisplayRect{{X: 10, Y: 10, Width: 80, Height: 80}},
	})
	waitElided(t, hub, sess.ID, 3)

	if got := tickCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 tick after 3 idle frames, got %d", got)
	}
	metrics, _ := hub.Metrics(sess.ID)
	if metrics.PresentedFrames != 1 || metrics.ElidedFrames != 3 {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}

	// 204 semantics: baseSeq == currentSeq returns unchanged=true, data=nil.
	data, meta, enc, unchanged, found := hub.LatestPacket(sess.ID, 1, FrameFormatASPF)
	if !found || !unchanged || data != nil || enc != "" || meta.Seq != 1 {
		t.Fatalf("expected 204 unchanged response, got found=%v unchanged=%v len=%d enc=%q meta=%+v", found, unchanged, len(data), enc, meta)
	}
}

func TestASPF_DeltaReconstructionAndKeyframeFallback(t *testing.T) {
	const w, h = 320, 180
	prov := &testCaptureProvider{}
	hub := NewDisplayStreamHub(prov)
	ticks := make(chan FrameMeta, 16)
	hub.SetOnFrameTick(func(m FrameMeta) { ticks <- m })
	defer hub.StopAll(context.Background())

	sess := newTestSession("delta-1", w, h)
	if err := hub.SetSink(context.Background(), sess, "stage", SinkConfig{Kind: SinkStage, FPS: 60, Visible: true}); err != nil {
		t.Fatal(err)
	}

	f1 := fillSolidRGBA(w, h, 0x0E, 0x16, 0x1C, 0xFF)
	prov.stream.onFrame(displaycore.FrameRGBA{Width: w, Height: h, Stride: w * 4, Pix: f1, Seq: 1, Timestamp: time.Now()})
	waitTick(t, ticks, 1)

	// Keyframe for seq 1.
	kf, kfMeta, enc, unchanged, found := hub.LatestPacket(sess.ID, 0, FrameFormatASPF)
	if !found || unchanged || enc != EncodingKeyframe || kfMeta.ContentType != "application/octet-stream" {
		t.Fatalf("expected keyframe, got found=%v unchanged=%v enc=%q meta=%+v", found, unchanged, enc, kfMeta)
	}
	hdr, tiles, err := ParseASPF(kf)
	if err != nil {
		t.Fatalf("ParseASPF keyframe: %v", err)
	}
	if !hdr.IsKeyframe() || hdr.Width != w || hdr.Height != h || hdr.Seq32 != 1 || hdr.TileCount != 1 {
		t.Fatalf("unexpected keyframe header: %+v", hdr)
	}
	recon := make([]byte, len(f1))
	applyASPFTiles(recon, w, tiles)
	if !bytes.Equal(recon, f1) {
		t.Fatal("reconstructed keyframe mismatch")
	}

	// Frame 2: small partial dirty change (~3%) with DirtyRects == nil (full SIMD row-skip scan).
	f2 := append([]byte(nil), f1...)
	paintRectRGBA(f2, w, 40, 20, 48, 30, 0x94, 0xF0, 0xC2, 0xFF)
	prov.stream.onFrame(displaycore.FrameRGBA{Width: w, Height: h, Stride: w * 4, Pix: f2, Seq: 2, Timestamp: time.Now()})
	waitTick(t, ticks, 2)

	d2, d2Meta, enc, unchanged, found := hub.LatestPacket(sess.ID, 1, FrameFormatASPF)
	if !found || unchanged || enc != EncodingDelta || d2Meta.Seq != 2 {
		t.Fatalf("expected delta for 1->2, got found=%v unchanged=%v enc=%q meta=%+v", found, unchanged, enc, d2Meta)
	}
	if len(d2) >= len(f2) {
		t.Fatalf("expected delta smaller than full frame: delta=%d full=%d", len(d2), len(f2))
	}
	dh2, dt2, err := ParseASPF(d2)
	if err != nil {
		t.Fatalf("ParseASPF delta 2: %v", err)
	}
	if dh2.IsKeyframe() || dh2.Seq32 != 2 || len(dt2) == 0 {
		t.Fatalf("unexpected delta header: %+v tiles=%d", dh2, len(dt2))
	}
	applyASPFTiles(recon, w, dt2)
	if !bytes.Equal(recon, f2) {
		t.Fatal("delta reconstruction (full scan) does not match reference RGBA")
	}

	// Frame 3: partial dirty with overlapping explicit DirtyRects (must coalesce cleanly).
	f3 := append([]byte(nil), f2...)
	paintRectRGBA(f3, w, 120, 80, 32, 32, 0xFF, 0x5F, 0x5A, 0xFF)
	paintRectRGBA(f3, w, 136, 96, 32, 32, 0xFE, 0xBD, 0x2E, 0xFF)
	prov.stream.onFrame(displaycore.FrameRGBA{
		Width: w, Height: h, Stride: w * 4, Pix: f3, Seq: 3, Timestamp: time.Now(),
		DirtyRects: []displaycore.DisplayRect{
			{X: 120, Y: 80, Width: 32, Height: 32},
			{X: 136, Y: 96, Width: 32, Height: 32},
			{X: -10, Y: -10, Width: 20, Height: 20}, // clamped clean rect
		},
	})
	waitTick(t, ticks, 3)

	d3, _, enc, _, found := hub.LatestPacket(sess.ID, 2, FrameFormatASPF)
	if !found || enc != EncodingDelta {
		t.Fatalf("expected delta for 2->3, got found=%v enc=%q", found, enc)
	}
	_, dt3, err := ParseASPF(d3)
	if err != nil {
		t.Fatalf("ParseASPF delta 3: %v", err)
	}
	// Verify tiles are strictly non-overlapping.
	for i := 0; i < len(dt3); i++ {
		for j := i + 1; j < len(dt3); j++ {
			a, b := dt3[i], dt3[j]
			overlapX := int(a.X) < int(b.X)+int(b.W) && int(b.X) < int(a.X)+int(a.W)
			overlapY := int(a.Y) < int(b.Y)+int(b.H) && int(b.Y) < int(a.Y)+int(a.H)
			if overlapX && overlapY {
				t.Fatalf("overlapping delta tiles: %+v and %+v", a, b)
			}
		}
	}
	applyASPFTiles(recon, w, dt3)
	if !bytes.Equal(recon, f3) {
		t.Fatal("delta reconstruction (DirtyRects) does not match reference RGBA")
	}

	// Stale baseSeq (1 when current is 3) must fall back to keyframe.
	stale, _, enc, _, found := hub.LatestPacket(sess.ID, 1, FrameFormatASPF)
	if !found || enc != EncodingKeyframe {
		t.Fatalf("expected keyframe fallback for stale baseSeq=1, got found=%v enc=%q", found, enc)
	}
	sh, stTiles, err := ParseASPF(stale)
	if err != nil || !sh.IsKeyframe() || sh.Seq32 != 3 {
		t.Fatalf("unexpected stale fallback keyframe: hdr=%+v err=%v", sh, err)
	}
	staleRecon := make([]byte, len(f3))
	applyASPFTiles(staleRecon, w, stTiles)
	if !bytes.Equal(staleRecon, f3) {
		t.Fatal("stale fallback keyframe mismatch")
	}

	// Dirty area > 40% must fall back to keyframe (even when baseSeq matches prevSeq).
	f4 := fillSolidRGBA(w, h, 0xAA, 0x55, 0x22, 0xFF)
	prov.stream.onFrame(displaycore.FrameRGBA{Width: w, Height: h, Stride: w * 4, Pix: f4, Seq: 4, Timestamp: time.Now()})
	m4 := waitTick(t, ticks, 4)
	if m4.Encoding != EncodingKeyframe {
		t.Fatalf("expected full-motion tick encoding=keyframe, got %q", m4.Encoding)
	}
	big, _, enc, _, found := hub.LatestPacket(sess.ID, 3, FrameFormatASPF)
	if !found || enc != EncodingKeyframe {
		t.Fatalf("expected keyframe for >40%% dirty change, got found=%v enc=%q", found, enc)
	}
	bh, bTiles, err := ParseASPF(big)
	if err != nil || !bh.IsKeyframe() {
		t.Fatalf("unexpected >40%% fallback keyframe: hdr=%+v err=%v", bh, err)
	}
	bigRecon := make([]byte, len(f4))
	applyASPFTiles(bigRecon, w, bTiles)
	if !bytes.Equal(bigRecon, f4) {
		t.Fatal(">40% fallback keyframe mismatch")
	}
}

func TestASPF_LazyJPEGCache(t *testing.T) {
	const w, h = 160, 120
	prov := &testCaptureProvider{}
	hub := NewDisplayStreamHub(prov)
	ticks := make(chan FrameMeta, 8)
	hub.SetOnFrameTick(func(m FrameMeta) { ticks <- m })
	defer hub.StopAll(context.Background())

	sess := newTestSession("jpeg-1", w, h)
	if err := hub.SetSink(context.Background(), sess, "stage", SinkConfig{Kind: SinkStage, FPS: 60, Visible: true}); err != nil {
		t.Fatal(err)
	}

	f1 := fillSolidRGBA(w, h, 0x22, 0x66, 0xAA, 0xFF)
	prov.stream.onFrame(displaycore.FrameRGBA{Width: w, Height: h, Stride: w * 4, Pix: f1, Seq: 1, Timestamp: time.Now()})
	waitTick(t, ticks, 1)

	// Fetch ASPF first — JPEG must remain unencoded until requested.
	if _, _, enc, _, ok := hub.LatestPacket(sess.ID, 0, FrameFormatASPF); !ok || enc != EncodingKeyframe {
		t.Fatalf("expected ASPF keyframe, got ok=%v enc=%q", ok, enc)
	}
	hub.mu.Lock()
	ss := hub.sessions[sess.ID]
	hub.mu.Unlock()
	ss.mu.Lock()
	if ss.jpegPkt != nil {
		ss.mu.Unlock()
		t.Fatal("expected zero JPEG encodes during ASPF-only streaming")
	}
	ss.mu.Unlock()

	// Now request JPEG via LatestFrame — encoded lazily and cached zero-copy.
	j1, m1, ok := hub.LatestFrame(sess.ID)
	if !ok || len(j1) == 0 || m1.ContentType != "image/jpeg" {
		t.Fatalf("expected lazy JPEG, got ok=%v len=%d meta=%+v", ok, len(j1), m1)
	}
	if _, err := jpeg.Decode(bytes.NewReader(j1)); err != nil {
		t.Fatalf("invalid lazy JPEG: %v", err)
	}
	j2, m2, ok := hub.LatestFrame(sess.ID)
	if !ok || m2.Seq != m1.Seq || &j1[0] != &j2[0] {
		t.Fatal("expected zero-copy identical cached JPEG slice across repeated reads")
	}
}

func TestReconcileSession_SingleBatch(t *testing.T) {
	prov := &testCaptureProvider{}
	hub := NewDisplayStreamHub(prov)
	defer hub.StopAll(context.Background())

	sess := newTestSession("batch-1", 1280, 720)
	e640, e1280 := 640, 1280
	sinks := map[string]SinkConfig{
		"wall":    {Kind: SinkWall, MaxEdge: &e640, FPS: 10, Visible: true},
		"sidebar": {Kind: SinkSidebar, MaxEdge: &e1280, FPS: 20, ShowsCursor: true, Visible: true},
		"stage":   {Kind: SinkStage, MaxEdge: nil, FPS: 30, Visible: true},
		"hidden":  {Kind: SinkPopout, MaxEdge: nil, FPS: 60, Visible: false},
	}
	if err := hub.ReconcileSession(context.Background(), sess, false, sinks); err != nil {
		t.Fatal(err)
	}
	// Mutate caller's map afterwards to verify cloning.
	delete(sinks, "stage")

	prov.mu.Lock()
	starts, updates := prov.starts, prov.updates
	prov.mu.Unlock()
	if starts != 1 || updates != 0 {
		t.Fatalf("expected exactly 1 stream start and 0 updates for batched reconcile, got starts=%d updates=%d", starts, updates)
	}
	m, ok := hub.Metrics(sess.ID)
	if !ok || m.AppliedFPS != 30 || m.AppliedWidth != 1280 || m.VisibleSinks != 3 || m.TotalSinks != 4 {
		t.Fatalf("unexpected metrics after batch reconcile: %+v ok=%v", m, ok)
	}

	// Pausing via ReconcileSession stops immediately in 1 call.
	if err := hub.ReconcileSession(context.Background(), sess, true, sinks); err != nil {
		t.Fatal(err)
	}
	m2, _ := hub.Metrics(sess.ID)
	if m2.Active {
		t.Fatal("expected inactive stream when paused via ReconcileSession")
	}
}

func TestASPF_ConcurrentReadersAndWriterRace(t *testing.T) {
	const w, h = 256, 144
	prov := &testCaptureProvider{}
	hub := NewDisplayStreamHub(prov)
	defer hub.StopAll(context.Background())

	sess := newTestSession("race-1", w, h)
	if err := hub.SetSink(context.Background(), sess, "stage", SinkConfig{Kind: SinkStage, FPS: 60, Visible: true}); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Concurrent ASPF pinned readers.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var baseSeq uint64
			for {
				select {
				case <-stop:
					return
				default:
				}
				data, meta, enc, unchanged, rel, found := hub.LatestPacketPinned(sess.ID, baseSeq, FrameFormatASPF)
				if !found || unchanged {
					continue
				}
				if _, _, err := ParseASPF(data); err != nil {
					t.Errorf("corrupt %s packet during concurrent read: %v", enc, err)
				}
				baseSeq = meta.Seq
				if rel != nil {
					rel()
				}
			}
		}()
	}

	// Concurrent unpinned ASPF + JPEG readers.
	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func(useJPEG bool) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if useJPEG {
					data, _, ok := hub.LatestFrame(sess.ID)
					if ok && len(data) > 0 && (data[0] != 0xFF || data[1] != 0xD8) {
						t.Errorf("corrupt JPEG header")
					}
				} else {
					data, _, _, unchanged, found := hub.LatestPacket(sess.ID, 0, FrameFormatASPF)
					if found && !unchanged {
						if _, _, err := ParseASPF(data); err != nil {
							t.Errorf("corrupt unpinned ASPF packet: %v", err)
						}
					}
				}
			}
		}(r == 0)
	}

	// Push 60 frames mixing small deltas, idle duplicates, and full-motion changes.
	base := fillSolidRGBA(w, h, 0x11, 0x22, 0x33, 0xFF)
	for i := 1; i <= 60; i++ {
		var pix []byte
		if i%5 == 0 {
			pix = append([]byte(nil), base...)
		} else if i%15 == 0 {
			pix = fillSolidRGBA(w, h, byte(i*7), byte(i*13), byte(i*19), 0xFF)
			base = pix
		} else {
			pix = append([]byte(nil), base...)
			paintRectRGBA(pix, w, (i*11)%(w-32), (i*7)%(h-32), 24, 24, byte(i*9), 0xEE, 0x77, 0xFF)
			base = pix
		}
		prov.stream.onFrame(displaycore.FrameRGBA{
			Width: w, Height: h, Stride: w * 4, Pix: pix, Seq: uint64(i), Timestamp: time.Now(),
		})
		time.Sleep(500 * time.Microsecond)
	}

	close(stop)
	wg.Wait()
}

func TestParseASPF_Validation(t *testing.T) {
	if _, _, err := ParseASPF([]byte("short")); err == nil {
		t.Fatal("expected error for truncated header")
	}
	badMagic := make([]byte, ASPFHeaderSize)
	copy(badMagic, "XXXX")
	if _, _, err := ParseASPF(badMagic); err == nil {
		t.Fatal("expected error for bad magic")
	}
	badVer := make([]byte, ASPFHeaderSize)
	copy(badVer, "ASPF")
	badVer[4] = 99
	if _, _, err := ParseASPF(badVer); err == nil {
		t.Fatal("expected error for unsupported version")
	}
	oob := make([]byte, ASPFHeaderSize+ASPFTileHeader)
	copy(oob, "ASPF")
	oob[4] = ASPFVersion
	oob[6] = 1  // 1 tile
	oob[8] = 10 // frame width 10
	oob[10] = 10
	oob[16] = 5  // x=5
	oob[20] = 10 // w=10 -> x+w=15 > 10
	if _, _, err := ParseASPF(oob); err == nil {
		t.Fatal("expected error for out-of-bounds tile")
	}
}
