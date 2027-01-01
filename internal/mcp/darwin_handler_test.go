package mcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/geometry"
)

type stubDisplayClient struct {
	doctorCalls atomic.Int32
	createCalls atomic.Int32
	closeCalls  atomic.Int32
	closeErr    error
	shotResp    displaycore.DisplayResponse
	session     displaycore.DisplaySession
}

func (c *stubDisplayClient) Doctor(context.Context) (displaycore.DisplayDoctor, error) {
	c.doctorCalls.Add(1)
	return displaycore.DisplayDoctor{}, errors.New("doctor should not be called")
}

func (c *stubDisplayClient) List(context.Context, bool) ([]displaycore.DisplaySession, uint64, error) {
	return nil, 0, nil
}

func (c *stubDisplayClient) Create(context.Context, *string, geometry.Size, *int, bool) (displaycore.DisplaySession, error) {
	c.createCalls.Add(1)
	return c.session, nil
}

func (c *stubDisplayClient) Close(context.Context, string) (displaycore.DisplaySession, error) {
	c.closeCalls.Add(1)
	return c.session, c.closeErr
}

func (c *stubDisplayClient) CloseAll(context.Context) ([]displaycore.DisplaySession, error) {
	return nil, nil
}

func (c *stubDisplayClient) Renew(context.Context, string, *int, bool) (displaycore.DisplaySession, error) {
	return c.session, nil
}

func (c *stubDisplayClient) Screenshot(_ context.Context, _ string, out *string) (displaycore.DisplayResponse, error) {
	resp := c.shotResp
	if resp.Path == "" && out != nil {
		if err := os.WriteFile(*out, []byte("stub-png-bytes"), 0o600); err != nil {
			return displaycore.DisplayResponse{}, err
		}
		resp.Path = *out
	}
	return resp, nil
}

func (c *stubDisplayClient) Move(context.Context, string, int32, *int, *string, bool) (displaycore.DisplaySession, error) {
	return c.session, nil
}

func (c *stubDisplayClient) Stop(context.Context, bool) error { return nil }

func (c *stubDisplayClient) Subscribe(context.Context) (<-chan displaycore.DisplayEvent, <-chan error) {
	return nil, nil
}

func TestDarwinHandlerContractBAndSingleCloseAndEvDirPrecheck(t *testing.T) {
	dir := t.TempDir()
	evDir := filepath.Join(dir, "ev")
	outside := filepath.Join(dir, "outside.png")
	nu := true
	w, h := 1280, 720
	sess := displaycore.DisplaySession{ID: "s-1", Backend: displaycore.BackendMock}

	stub := &stubDisplayClient{
		session:  sess,
		closeErr: errors.New("daemon temporarily busy"),
		shotResp: displaycore.DisplayResponse{
			Session:          &sess,
			Width:            &w,
			Height:           &h,
			NonUniformPixels: &nu,
		},
	}
	handler := NewDarwinHandler(stub)

	// 1. Output outside evidenceDir MUST fail before calling Create.
	if _, err := handler.RunAndCapture(context.Background(), RunAndCaptureArgs{
		Width:       1280,
		Height:      720,
		TTLSec:      60,
		Output:      outside,
		EvidenceDir: evDir,
	}); err == nil {
		t.Fatal("expected error for output outside evidenceDir")
	}
	if stub.createCalls.Load() != 0 {
		t.Fatalf("Create called %d times despite invalid evidenceDir containment", stub.createCalls.Load())
	}

	// 2. Capture uses res.NonUniformPixels + res.Session.Backend with zero Doctor RPCs,
	//    and RunAndCapture calls Close at most once even when Close returns an error.
	inside := filepath.Join(evDir, "shot.png")
	resAny, err := handler.RunAndCapture(context.Background(), RunAndCaptureArgs{
		Width:       1280,
		Height:      720,
		TTLSec:      60,
		Output:      inside,
		EvidenceDir: evDir,
		SettleMs:    0,
	})
	if err != nil {
		t.Fatalf("RunAndCapture failed: %v", err)
	}
	res := resAny.(map[string]any)
	if res["backend"] != "mock" || res["nonUniformPixels"] != true || res["width"] != 1280 || res["height"] != 720 {
		t.Fatalf("unexpected capture metadata: %+v", res)
	}
	if stub.doctorCalls.Load() != 0 {
		t.Fatalf("expected 0 Doctor RPCs, got %d", stub.doctorCalls.Load())
	}
	if stub.closeCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 Close RPC on close error, got %d", stub.closeCalls.Load())
	}
}
