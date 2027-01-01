package stream

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/mockengine"
)

func TestAggregateProfile(t *testing.T) {
	b := displaycore.DisplayRect{X: 0, Y: 0, Width: 1920, Height: 1080}
	s := displaycore.DisplaySession{ID: "S1", Size: displaycore.PixelSize{Width: 1920, Height: 1080}, Bounds: &b}
	e640, e1280 := 640, 1280

	if _, ok := AggregateProfile(s, false, map[string]SinkConfig{
		"a": {Kind: SinkSidebar, MaxEdge: &e640, FPS: 10, Visible: false},
	}); ok {
		t.Fatal("invisible sinks must not activate capture")
	}
	if _, ok := AggregateProfile(s, true, map[string]SinkConfig{
		"a": {Kind: SinkStage, MaxEdge: &e640, FPS: 30, Visible: true},
	}); ok {
		t.Fatal("paused stream must not activate capture")
	}

	p, ok := AggregateProfile(s, false, map[string]SinkConfig{
		"wall":    {Kind: SinkWall, MaxEdge: &e640, FPS: 10, ShowsCursor: false, Visible: true},
		"sidebar": {Kind: SinkSidebar, MaxEdge: &e1280, FPS: 24, ShowsCursor: true, Visible: true},
	})
	if !ok || p.FPS != 24 || !p.ShowsCursor || p.Width != 1280 || p.Height != 720 {
		t.Fatalf("unexpected aggregated profile: %+v ok=%v", p, ok)
	}

	pFull, ok := AggregateProfile(s, false, map[string]SinkConfig{
		"wall":   {Kind: SinkWall, MaxEdge: &e640, FPS: 10, Visible: true},
		"popout": {Kind: SinkPopout, MaxEdge: nil, FPS: 30, Visible: true},
	})
	if !ok || pFull.Width != 1920 || pFull.Height != 1080 || pFull.FPS != 30 {
		t.Fatalf("nil maxEdge must dominate: %+v ok=%v", pFull, ok)
	}
}

func TestDisplayStreamHubLifecycle(t *testing.T) {
	engine := mockengine.NewMockDisplayEngine(mockengine.DefaultMockFaultConfig())
	reg := displaycore.NewDisplayRegistry(engine.MakeBackend(), displaycore.SystemClock{}, 6)
	session, err := reg.Create(context.Background(), displaycore.StringPtr("Live"), displaycore.PixelSize{Width: 1280, Height: 720}, nil, false)
	if err != nil {
		t.Fatal(err)
	}

	hub := NewDisplayStreamHub(engine)
	var ticks atomic.Int64
	hub.SetOnFrameTick(func(meta FrameMeta) {
		ticks.Add(1)
	})
	defer hub.StopAll(context.Background())

	e640 := 640
	if err := hub.SetSink(context.Background(), session, "wall", SinkConfig{
		Kind: SinkWall, MaxEdge: &e640, FPS: 15, Visible: true,
	}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if data, meta, ok := hub.LatestFrame(session.ID); ok && len(data) > 0 && meta.ContentType == "image/jpeg" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	data, meta, ok := hub.LatestFrame(session.ID)
	if !ok || len(data) == 0 || meta.Width != 640 || meta.Height != 360 {
		t.Fatalf("expected live JPEG frame 640x360, got ok=%v len=%d meta=%+v", ok, len(data), meta)
	}

	// Live UpdateProfile without restarting stream.
	if err := hub.SetSink(context.Background(), session, "stage", SinkConfig{
		Kind: SinkStage, MaxEdge: nil, FPS: 30, ShowsCursor: true, Visible: true,
	}); err != nil {
		t.Fatal(err)
	}
	m, _ := hub.Metrics(session.ID)
	if m.StreamStarts != 1 || m.AppliedFPS != 30 || m.AppliedWidth != 1280 {
		t.Fatalf("expected live profile update without restart, metrics=%+v", m)
	}

	// Pause stops capture and clears buffer immediately.
	if err := hub.SetPaused(context.Background(), session.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := hub.LatestFrame(session.ID); ok {
		t.Fatal("expected cleared buffer on pause")
	}
	m2, _ := hub.Metrics(session.ID)
	if m2.Active {
		t.Fatal("expected inactive stream on pause")
	}
	if ticks.Load() == 0 {
		t.Fatal("expected frame tick callback to fire")
	}
}
