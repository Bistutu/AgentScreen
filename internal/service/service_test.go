package service

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

func TestDisplayServiceFullLifecycle(t *testing.T) {
	clock := displaycore.NewManualClock(time.Unix(1_700_000_000, 0).UTC())
	var shutdownCalled atomic.Bool
	svc := NewDisplayServiceForBackend(displaycore.BackendMock, clock, 6, func() {
		shutdownCalled.Store(true)
	})
	defer svc.Shutdown()
	client := NewDirectClient(svc)

	// Protocol version mismatch rejected.
	badReq := displaycore.NewRequest(displaycore.OpList)
	badReq.Version = 99
	if res := svc.Respond(context.Background(), badReq); res.Error == nil || res.Error.Code != displaycore.CodeInvalidInput {
		t.Fatalf("expected protocol mismatch failure, got %+v", res)
	}

	doc, err := client.Doctor(context.Background())
	if err != nil || doc.ResolvedBackend() != displaycore.BackendMock || !doc.VirtualDisplayAvailable {
		t.Fatalf("unexpected doctor: %+v err=%v", doc, err)
	}

	ttl := 600
	s, err := client.Create(context.Background(), displaycore.StringPtr("Svc Test"), displaycore.PixelSize{Width: 1280, Height: 720}, &ttl, false)
	if err != nil {
		t.Fatal(err)
	}

	// Stop without --force fails busy when active display exists.
	if err := client.Stop(context.Background(), false); err == nil {
		t.Fatal("expected busy error on stop with active display")
	} else if df, _ := displaycore.AsFailure(err); df.Code != displaycore.CodeBusy {
		t.Fatalf("expected CodeBusy, got %v", df.Code)
	}

	// Renew to persistent.
	s, err = client.Renew(context.Background(), s.ID, nil, true)
	if err != nil || s.ExpiresAt != nil {
		t.Fatalf("expected persistent session after renew, got %+v err=%v", s, err)
	}

	// Screenshot to disk (atomic temp file commit).
	dir := t.TempDir()
	outPath := filepath.Join(dir, "shot.png")
	shotRes, err := client.Screenshot(context.Background(), s.ID, &outPath)
	if err != nil || shotRes.Path != outPath || shotRes.SHA256 == "" || len(shotRes.PNG) != 0 {
		t.Fatalf("unexpected file screenshot: %+v err=%v", shotRes, err)
	}
	info, err := os.Stat(outPath)
	if err != nil || info.Size() == 0 {
		t.Fatalf("output PNG missing or empty: err=%v", err)
	}

	// Move window.
	if _, err := client.Move(context.Background(), s.ID, 1001, nil, displaycore.StringPtr("Browser QA"), false); err != nil {
		t.Fatal(err)
	}

	// Stop with --force closes all displays and triggers shutdown after 30ms flush delay.
	if err := client.Stop(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for !shutdownCalled.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !shutdownCalled.Load() {
		t.Fatal("expected onShutdown callback after stop --force")
	}
}

func TestServiceOpStopCreateRaceAndShutdownAlwaysCloses(t *testing.T) {
	svc := NewDisplayServiceForBackend(displaycore.BackendMock, displaycore.SystemClock{}, 6, nil)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := displaycore.NewRequest(displaycore.OpCreate)
			req.Size = displaycore.SizePtr(displaycore.PixelSize{Width: 1280, Height: 720})
			_ = svc.Respond(context.Background(), req)
		}()
	}
	stopReq := displaycore.NewRequest(displaycore.OpStop)
	stopReq.Force = displaycore.BoolPtr(true)
	res := svc.Respond(context.Background(), stopReq)
	wg.Wait()
	if res.Error != nil {
		t.Fatalf("stop --force failed: %+v", res.Error)
	}
	// After OpStop succeeds, no new session may slip in.
	if svc.Registry.Count() != 0 {
		t.Fatalf("expected 0 sessions after OpStop --force, got %d", svc.Registry.Count())
	}

	// Ensure Shutdown() always calls CloseAll() even if stopping == true already.
	if _, err := svc.Registry.Create(context.Background(), nil, displaycore.PixelSize{Width: 1280, Height: 720}, nil, false); err != nil {
		t.Fatal(err)
	}
	svc.Shutdown()
	if svc.Registry.Count() != 0 {
		t.Fatalf("expected Shutdown() to close remaining sessions even when already stopping")
	}
}

func TestDirectClientSubscribeClosesCleanly(t *testing.T) {
	svc := NewDisplayServiceForBackend(displaycore.BackendMock, displaycore.SystemClock{}, 6, nil)
	client := NewDirectClient(svc)
	// Deliberately never cancel ctx; Shutdown() must close evCh and errCh cleanly.
	evCh, errCh := client.Subscribe(context.Background())
	<-evCh // snapshot
	svc.Shutdown()

	evClosed, errClosed := false, false
	deadline := time.After(time.Second)
	for !evClosed || !errClosed {
		select {
		case _, ok := <-evCh:
			if !ok {
				evClosed = true
			}
		case _, ok := <-errCh:
			if !ok {
				errClosed = true
			}
		case <-deadline:
			t.Fatalf("DirectClient.Subscribe leaked channels: evClosed=%v errClosed=%v", evClosed, errClosed)
		}
	}
}

func TestServiceScreenshotReturnsCurrentSessionAndNonUniform(t *testing.T) {
	svc := NewDisplayServiceForBackend(displaycore.BackendMock, displaycore.SystemClock{}, 6, nil)
	defer svc.Shutdown()
	client := NewDirectClient(svc)
	s, err := client.Create(context.Background(), displaycore.StringPtr("Shot"), displaycore.PixelSize{Width: 1280, Height: 720}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	// Inline path.
	res, err := client.Screenshot(context.Background(), s.ID, nil)
	if err != nil || res.Session == nil || res.NonUniformPixels == nil || !*res.NonUniformPixels {
		t.Fatalf("unexpected inline screenshot response: %+v err=%v", res, err)
	}
	// File path.
	outPath := filepath.Join(t.TempDir(), "s.png")
	fileRes, err := client.Screenshot(context.Background(), s.ID, &outPath)
	if err != nil || fileRes.Session == nil || fileRes.NonUniformPixels == nil || !*fileRes.NonUniformPixels {
		t.Fatalf("unexpected file screenshot response: %+v err=%v", fileRes, err)
	}
}

type countingPermissions struct {
	calls atomic.Int32
}

func (p *countingPermissions) ScreenRecordingStatus() displaycore.PermissionStatus {
	p.calls.Add(1)
	return displaycore.PermissionSimulated
}
func (p *countingPermissions) AccessibilityStatus() displaycore.PermissionStatus {
	return displaycore.PermissionSimulated
}
func (p *countingPermissions) RequestScreenRecording() {}
func (p *countingPermissions) RequestAccessibility()   {}

func TestServiceCachedDeadlineAndSingleMakeDoctorPerEvent(t *testing.T) {
	comp := NewComponents(displaycore.BackendMock, displaycore.NewManualClock(time.Unix(1_700_000_000, 0).UTC()), nil)
	perms := &countingPermissions{}
	comp.Permissions = perms
	svc := NewDisplayService(comp, 6, nil)
	defer svc.Shutdown()

	ch1, c1 := svc.Subscribe()
	defer c1()
	ch2, c2 := svc.Subscribe()
	defer c2()
	ch3, c3 := svc.Subscribe()
	defer c3()
	<-ch1
	<-ch2
	<-ch3

	before := perms.calls.Load()
	ttl := 1800
	createReq := displaycore.NewRequest(displaycore.OpCreate)
	createReq.Size = displaycore.SizePtr(displaycore.PixelSize{Width: 1280, Height: 720})
	createReq.TTL = &ttl
	if res := svc.Respond(context.Background(), createReq); res.Error != nil {
		t.Fatal(res.Error)
	}
	<-ch1
	<-ch2
	<-ch3
	if delta := perms.calls.Load() - before; delta != 1 {
		t.Fatalf("expected MakeDoctor() once per event across 3 subscribers, got %d calls", delta)
	}

	// Read-only OpList must reuse the cached timer pointer without teardown/reallocation.
	svc.mu.Lock()
	timerBefore := svc.ttlTimer
	svc.mu.Unlock()
	if timerBefore == nil {
		t.Fatal("expected active ttlTimer after lease create")
	}
	for i := 0; i < 5; i++ {
		if res := svc.Respond(context.Background(), displaycore.NewRequest(displaycore.OpList)); res.Error != nil {
			t.Fatal(res.Error)
		}
	}
	svc.mu.Lock()
	timerAfter := svc.ttlTimer
	svc.mu.Unlock()
	if timerAfter != timerBefore {
		t.Fatal("expected OpList not to tear down/reallocate ttlTimer")
	}
}
