package mockengine

import (
	"bytes"
	"context"
	"image/png"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

func TestMockEngineLifecycleAndWindowRendering(t *testing.T) {
	t.Setenv("AGENTSCREEN_MOCK_PERMISSIONS", "recording:simulated,accessibility:simulated")
	cfg := MockFaultConfigFromEnv()
	engine := NewMockDisplayEngine(cfg)
	backend := engine.MakeBackend()
	reg := displaycore.NewDisplayRegistry(backend, displaycore.SystemClock{}, 6)

	s1, err := reg.Create(context.Background(), displaycore.StringPtr("QA 1"), displaycore.PixelSize{Width: 1280, Height: 720}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := reg.Create(context.Background(), displaycore.StringPtr("QA 2"), displaycore.PixelSize{Width: 1920, Height: 1080}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if s1.DisplayID != BaseDisplayID || s2.DisplayID != BaseDisplayID+1 {
		t.Fatalf("unexpected display IDs: %x, %x", s1.DisplayID, s2.DisplayID)
	}
	if s1.Bounds.X != 1440 || s2.Bounds.X != 1440+1280 {
		t.Fatalf("unexpected non-overlapping placement: %+v, %+v", s1.Bounds, s2.Bounds)
	}
	if s1.VisibleBounds.Y != MenuBarInset || s1.VisibleBounds.Height != 720-MenuBarInset {
		t.Fatalf("unexpected visibleBounds: %+v", s1.VisibleBounds)
	}

	// Capture before moving window.
	before, err := engine.Screenshot(context.Background(), s1)
	if err != nil {
		t.Fatal(err)
	}
	if !before.NonUniformPixels {
		t.Fatal("expected NonUniformPixels=true from mockengine CapturePNGWithMetadata")
	}
	img, err := png.Decode(bytes.NewReader(before.Data))
	if err != nil || img.Bounds().Dx() != 1280 || img.Bounds().Dy() != 720 {
		t.Fatalf("invalid PNG screenshot: err=%v bounds=%v", err, img.Bounds())
	}

	// Move pre-seeded PID 1001 "Browser QA" onto display 1; pixels must change visibly.
	if err := engine.Move(context.Background(), 1001, nil, displaycore.StringPtr("Browser QA"), *s1.VisibleBounds, false); err != nil {
		t.Fatal(err)
	}
	after, err := engine.Screenshot(context.Background(), s1)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before.Data, after.Data) {
		t.Fatal("expected screenshot to change visibly after moving window onto display")
	}

	// Pre-seeded PID 1002 & dynamic unknown PID.
	wins1002, err := engine.ListWindows(context.Background(), 1002)
	if err != nil || len(wins1002) != 1 || wins1002[0].Title != "Studio Editor" {
		t.Fatalf("unexpected PID 1002 windows: %+v err=%v", wins1002, err)
	}
	if err := engine.Move(context.Background(), 9999, nil, nil, *s2.VisibleBounds, false); err != nil {
		t.Fatalf("expected dynamic window synthesis for unknown PID: %v", err)
	}

	// Closing disconnects cleanly.
	if _, err := reg.Close(s1.ID); err != nil {
		t.Fatal(err)
	}
	if !engine.WasExplicitlyDisconnected(s1.DisplayID) || engine.DisconnectCount() != 1 {
		t.Fatal("expected disconnect to be recorded")
	}
}

func TestMockFaultInjectionAndPermissions(t *testing.T) {
	t.Setenv("AGENTSCREEN_MOCK_PERMISSIONS", "recording:denied,accessibility:needs_restart")
	t.Setenv("AGENTSCREEN_MOCK_FAULT", "create:unavailable")
	cfg := MockFaultConfigFromEnv()
	if cfg.ScreenRecording != displaycore.PermissionDenied || cfg.Accessibility != displaycore.PermissionNeedsRestart {
		t.Fatalf("unexpected parsed permissions: %+v", cfg)
	}
	if cfg.OperationFailures[displaycore.OpCreate] == nil {
		t.Fatal("expected injected create fault")
	}
	engine := NewMockDisplayEngine(cfg)
	if _, err := engine.MakeBackend().Connect(context.Background(), "x", displaycore.PixelSize{Width: 1280, Height: 720}, false); err == nil {
		t.Fatal("expected injected create fault")
	}
}

func TestSyntheticDirtyRectsAndNextFrameInto(t *testing.T) {
	gen := NewSyntheticFrameGenerator(320, 180, "Dirty")
	f1 := gen.NextFrame()
	if f1.DirtyRects != nil {
		t.Fatalf("expected nil DirtyRects on initial full frame, got %+v", f1.DirtyRects)
	}
	f2 := gen.NextFrame()
	if len(f2.DirtyRects) == 0 {
		t.Fatal("expected non-empty DirtyRects on subsequent animation tick")
	}
	dst := make([]byte, 320*180*4)
	f3 := gen.NextFrameInto(dst)
	if len(f3.Pix) != len(dst) || &f3.Pix[0] != &dst[0] {
		t.Fatal("expected NextFrameInto to reuse caller dst slice")
	}
	if bytes.Equal(f2.Pix, f3.Pix) {
		t.Fatal("expected animation frame to advance pixels")
	}
}

func BenchmarkSyntheticNextFrame(b *testing.B) {
	gen := NewSyntheticFrameGenerator(1280, 720, "Bench")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = gen.NextFrame()
	}
}

func BenchmarkSyntheticNextJPEG(b *testing.B) {
	gen := NewSyntheticFrameGenerator(640, 360, "Bench")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := gen.NextJPEG(70); err != nil {
			b.Fatal(err)
		}
	}
}
