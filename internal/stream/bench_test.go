package stream

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/mockengine"
)

const (
	benchWidth  = 1920
	benchHeight = 1080
)

var (
	benchFrameSink []byte
	benchMetaSink  FrameMeta
)

type benchCaptureProvider struct {
	stream *benchFrameStream
}

func (p *benchCaptureProvider) Screenshot(context.Context, displaycore.DisplaySession) (displaycore.ScreenshotData, error) {
	return displaycore.ScreenshotData{}, nil
}

func (p *benchCaptureProvider) CaptureTempFile(context.Context, displaycore.DisplaySession, string) (displaycore.TempScreenshotFile, error) {
	return displaycore.TempScreenshotFile{}, nil
}

func (p *benchCaptureProvider) CommitTempFile(displaycore.TempScreenshotFile) error {
	return nil
}

func (p *benchCaptureProvider) DiscardTempFile(displaycore.TempScreenshotFile) {}

func (p *benchCaptureProvider) NewStream(
	_ displaycore.DisplaySession,
	_ displaycore.PreviewCaptureProfile,
	onFrame func(displaycore.FrameRGBA),
	onFailure func(*displaycore.DisplayFailure),
) (displaycore.PreviewFrameStream, error) {
	st := &benchFrameStream{
		onFrame:   onFrame,
		onFailure: onFailure,
	}
	p.stream = st
	return st, nil
}

type benchFrameStream struct {
	onFrame   func(displaycore.FrameRGBA)
	onFailure func(*displaycore.DisplayFailure)
}

func (s *benchFrameStream) Start(context.Context) error { return nil }
func (s *benchFrameStream) Update(context.Context, displaycore.PreviewCaptureProfile) error {
	return nil
}
func (s *benchFrameStream) Stop(context.Context) error { return nil }

func newBenchHub(b *testing.B) (*DisplayStreamHub, *benchFrameStream, displaycore.DisplaySession, <-chan uint64) {
	b.Helper()
	prov := &benchCaptureProvider{}
	hub := NewDisplayStreamHub(prov)
	tickCh := make(chan uint64, 16)
	hub.SetOnFrameTick(func(meta FrameMeta) {
		select {
		case tickCh <- meta.Seq:
		default:
		}
	})
	bounds := displaycore.DisplayRect{X: 0, Y: 0, Width: benchWidth, Height: benchHeight}
	session := displaycore.DisplaySession{
		ID:        "00000000-0000-4000-8000-000000000001",
		Name:      "Bench 1080p",
		DisplayID: 0x5F00_0001,
		Size:      displaycore.PixelSize{Width: benchWidth, Height: benchHeight},
		Bounds:    &bounds,
		State:     displaycore.StateOnline,
		Backend:   displaycore.BackendMock,
	}
	if err := hub.SetSink(context.Background(), session, "stage", SinkConfig{
		Kind:    SinkStage,
		FPS:     60,
		Visible: true,
	}); err != nil {
		b.Fatalf("SetSink: %v", err)
	}
	b.Cleanup(func() {
		hub.StopAll(context.Background())
	})
	return hub, prov.stream, session, tickCh
}

func waitForSeq(b *testing.B, tickCh <-chan uint64, target uint64) {
	b.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case seq := <-tickCh:
			if seq >= target {
				return
			}
		case <-timer.C:
			b.Fatalf("timed out waiting for frame seq %d", target)
		}
	}
}

func makeSynthetic1080pBase() []byte {
	gen := mockengine.NewSyntheticFrameGenerator(benchWidth, benchHeight, "Bench")
	frame := gen.NextFrame()
	return frame.Pix
}

func makePartialDirtyFrames(count int) [][]byte {
	base := makeSynthetic1080pBase()
	stride := benchWidth * 4
	frames := make([][]byte, count)
	// Dirty rect: 192x108 (~1.0% of 1920x1080 pixels).
	const rectW, rectH = 192, 108
	for i := 0; i < count; i++ {
		pix := make([]byte, len(base))
		copy(pix, base)
		x0 := (i * 320) % (benchWidth - rectW)
		y0 := (i * 220) % (benchHeight - rectH)
		r := byte(0x40 + i*47)
		g := byte(0xD0 - i*31)
		bl := byte(0x90 + i*29)
		for y := y0; y < y0+rectH; y++ {
			row := y * stride
			for x := x0; x < x0+rectW; x++ {
				off := row + x*4
				pix[off] = r
				pix[off+1] = g
				pix[off+2] = bl
				pix[off+3] = 0xFF
			}
		}
		frames[i] = pix
	}
	return frames
}

func makeFullMotionFrames(count int) [][]byte {
	stride := benchWidth * 4
	frames := make([][]byte, count)
	for i := 0; i < count; i++ {
		pix := make([]byte, stride*benchHeight)
		phase := i * 64
		for y := 0; y < benchHeight; y++ {
			row := y * stride
			g := byte((y + phase) & 0xFF)
			for x := 0; x < benchWidth; x++ {
				off := row + x*4
				pix[off] = byte((x + phase) & 0xFF)
				pix[off+1] = g
				pix[off+2] = byte((x ^ y + phase) & 0xFF)
				pix[off+3] = 0xFF
			}
		}
		frames[i] = pix
	}
	return frames
}

func waitForElided(b *testing.B, hub *DisplayStreamHub, sessionID string, target uint64) {
	b.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if m, ok := hub.Metrics(sessionID); ok && m.ElidedFrames >= target {
			return
		}
		if time.Now().After(deadline) {
			b.Fatalf("timed out waiting for elided frames %d", target)
		}
		runtime.Gosched()
	}
}

func BenchmarkPreviewPipeline_1080p_Idle(b *testing.B) {
	hub, st, session, tickCh := newBenchHub(b)
	pix := makeSynthetic1080pBase()
	ts := time.Unix(1_700_000_000, 0).UTC()

	// Warm up one keyframe before timing idle elision.
	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       pix,
		Seq:       1,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 1)

	var baseElided uint64
	if m, ok := hub.Metrics(session.ID); ok {
		baseElided = m.ElidedFrames
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(pix)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(i + 2)
		st.onFrame(displaycore.FrameRGBA{
			Width:     benchWidth,
			Height:    benchHeight,
			Stride:    benchWidth * 4,
			Pix:       pix,
			Seq:       seq,
			Timestamp: ts,
		})
		waitForElided(b, hub, session.ID, baseElided+uint64(i+1))
		data, meta, _, unchanged, release, ok := hub.LatestPacketPinned(session.ID, 1, FrameFormatASPF)
		if !ok || !unchanged {
			b.Fatalf("expected unchanged 204 fast path, ok=%v unchanged=%v", ok, unchanged)
		}
		if release != nil {
			release()
		}
		benchFrameSink = data
		benchMetaSink = meta
	}
	b.StopTimer()
	select {
	case unexpected := <-tickCh:
		b.Fatalf("idle frame must be elided without tick, got seq %d", unexpected)
	default:
	}
}

func BenchmarkPreviewPipeline_1080p_PartialDirty(b *testing.B) {
	hub, st, session, tickCh := newBenchHub(b)
	frames := makePartialDirtyFrames(4)
	ts := time.Unix(1_700_000_000, 0).UTC()

	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       frames[0],
		Seq:       1,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 1)

	b.ReportAllocs()
	b.SetBytes(int64(len(frames[0])))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(i + 2)
		pix := frames[(i+1)%len(frames)]
		st.onFrame(displaycore.FrameRGBA{
			Width:     benchWidth,
			Height:    benchHeight,
			Stride:    benchWidth * 4,
			Pix:       pix,
			Seq:       seq,
			Timestamp: ts,
		})
		waitForSeq(b, tickCh, seq)
		data, meta, ok := hub.LatestFrame(session.ID)
		if !ok {
			b.Fatal("expected latest frame")
		}
		benchFrameSink = data
		benchMetaSink = meta
	}
}

func BenchmarkPreviewPipeline_1080p_FullMotion(b *testing.B) {
	hub, st, session, tickCh := newBenchHub(b)
	frames := makeFullMotionFrames(4)
	ts := time.Unix(1_700_000_000, 0).UTC()

	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       frames[0],
		Seq:       1,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 1)

	b.ReportAllocs()
	b.SetBytes(int64(len(frames[0])))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(i + 2)
		pix := frames[(i+1)%len(frames)]
		st.onFrame(displaycore.FrameRGBA{
			Width:     benchWidth,
			Height:    benchHeight,
			Stride:    benchWidth * 4,
			Pix:       pix,
			Seq:       seq,
			Timestamp: ts,
		})
		waitForSeq(b, tickCh, seq)
		data, meta, ok := hub.LatestFrame(session.ID)
		if !ok {
			b.Fatal("expected latest frame")
		}
		benchFrameSink = data
		benchMetaSink = meta
	}
}

func BenchmarkLatestFrameRead_1080p(b *testing.B) {
	hub, st, session, tickCh := newBenchHub(b)
	pix := makeSynthetic1080pBase()
	ts := time.Unix(1_700_000_000, 0).UTC()

	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       pix,
		Seq:       1,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 1)

	initial, _, ok := hub.LatestFrame(session.ID)
	if !ok {
		b.Fatal("expected published frame")
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(initial)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		data, meta, ok := hub.LatestFrame(session.ID)
		if !ok {
			b.Fatal("expected latest frame")
		}
		benchFrameSink = data
		benchMetaSink = meta
	}
}

func BenchmarkPreviewPipeline_1080p_PartialDirty_ASPF(b *testing.B) {
	hub, st, session, tickCh := newBenchHub(b)
	frames := makePartialDirtyFrames(4)
	ts := time.Unix(1_700_000_000, 0).UTC()

	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       frames[0],
		Seq:       1,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 1)

	baseSeq := uint64(1)
	b.ReportAllocs()
	b.SetBytes(int64(len(frames[0])))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(i + 2)
		pix := frames[(i+1)%len(frames)]
		st.onFrame(displaycore.FrameRGBA{
			Width:     benchWidth,
			Height:    benchHeight,
			Stride:    benchWidth * 4,
			Pix:       pix,
			Seq:       seq,
			Timestamp: ts,
		})
		waitForSeq(b, tickCh, seq)
		data, meta, _, unchanged, release, ok := hub.LatestPacketPinned(session.ID, baseSeq, FrameFormatASPF)
		if !ok || unchanged {
			b.Fatalf("expected ASPF packet, ok=%v unchanged=%v", ok, unchanged)
		}
		benchFrameSink = data
		benchMetaSink = meta
		baseSeq = meta.Seq
		if release != nil {
			release()
		}
	}
}

func BenchmarkPreviewPipeline_1080p_FullMotion_ASPF(b *testing.B) {
	hub, st, session, tickCh := newBenchHub(b)
	frames := makeFullMotionFrames(4)
	ts := time.Unix(1_700_000_000, 0).UTC()

	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       frames[0],
		Seq:       1,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 1)

	baseSeq := uint64(1)
	b.ReportAllocs()
	b.SetBytes(int64(len(frames[0])))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(i + 2)
		pix := frames[(i+1)%len(frames)]
		st.onFrame(displaycore.FrameRGBA{
			Width:     benchWidth,
			Height:    benchHeight,
			Stride:    benchWidth * 4,
			Pix:       pix,
			Seq:       seq,
			Timestamp: ts,
		})
		waitForSeq(b, tickCh, seq)
		data, meta, _, unchanged, release, ok := hub.LatestPacketPinned(session.ID, baseSeq, FrameFormatASPF)
		if !ok || unchanged {
			b.Fatalf("expected ASPF packet, ok=%v unchanged=%v", ok, unchanged)
		}
		benchFrameSink = data
		benchMetaSink = meta
		baseSeq = meta.Seq
		if release != nil {
			release()
		}
	}
}

func BenchmarkLatestPacketRead_1080p_ASPF(b *testing.B) {
	hub, st, session, tickCh := newBenchHub(b)
	frames := makePartialDirtyFrames(2)
	ts := time.Unix(1_700_000_000, 0).UTC()

	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       frames[0],
		Seq:       1,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 1)
	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       frames[1],
		Seq:       2,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 2)

	initial, _, _, unchanged, release, ok := hub.LatestPacketPinned(session.ID, 1, FrameFormatASPF)
	if !ok || unchanged {
		b.Fatalf("expected delta packet, ok=%v unchanged=%v", ok, unchanged)
	}
	byteLen := int64(len(initial))
	if release != nil {
		release()
	}

	b.ReportAllocs()
	b.SetBytes(byteLen)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		data, meta, _, _, rel, ok := hub.LatestPacketPinned(session.ID, 1, FrameFormatASPF)
		if !ok {
			b.Fatal("expected ASPF packet")
		}
		benchFrameSink = data
		benchMetaSink = meta
		if rel != nil {
			rel()
		}
	}
}

func BenchmarkLatestPacketRead_1080p_Unchanged204(b *testing.B) {
	hub, st, session, tickCh := newBenchHub(b)
	pix := makeSynthetic1080pBase()
	ts := time.Unix(1_700_000_000, 0).UTC()

	st.onFrame(displaycore.FrameRGBA{
		Width:     benchWidth,
		Height:    benchHeight,
		Stride:    benchWidth * 4,
		Pix:       pix,
		Seq:       1,
		Timestamp: ts,
	})
	waitForSeq(b, tickCh, 1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		data, meta, _, unchanged, rel, ok := hub.LatestPacketPinned(session.ID, 1, FrameFormatASPF)
		if !ok || !unchanged {
			b.Fatalf("expected unchanged 204, ok=%v unchanged=%v", ok, unchanged)
		}
		benchFrameSink = data
		benchMetaSink = meta
		if rel != nil {
			rel()
		}
	}
}
