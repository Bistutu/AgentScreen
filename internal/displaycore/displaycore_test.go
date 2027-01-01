package displaycore

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type fakeConn struct {
	mu       sync.Mutex
	id       uint32
	bounds   *DisplayRect
	scale    int
	cached   bool
	onChange func(bool)
	closed   bool
	invCount int
}

func (f *fakeConn) DisplayID() uint32 { return f.id }
func (f *fakeConn) Bounds() *DisplayRect {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bounds == nil {
		return nil
	}
	b := *f.bounds
	return &b
}
func (f *fakeConn) VisibleBounds() *DisplayRect { return f.Bounds() }
func (f *fakeConn) ScaleFactor() int            { return f.scale }
func (f *fakeConn) CachesGeometry() bool        { return f.cached }
func (f *fakeConn) SetOnStateChange(fn func(bool)) {
	f.mu.Lock()
	f.onChange = fn
	f.mu.Unlock()
}
func (f *fakeConn) InvalidateGeometry() {
	f.mu.Lock()
	f.invCount++
	f.mu.Unlock()
}
func (f *fakeConn) Disconnect() {
	f.mu.Lock()
	f.closed = true
	f.bounds = nil
	f.mu.Unlock()
}

type fakeBackend struct {
	mu     sync.Mutex
	nextID uint32
	delay  time.Duration
	conns  []*fakeConn
}

func (b *fakeBackend) Kind() BackendKind { return BackendMock }
func (b *fakeBackend) IsAvailable() bool { return true }
func (b *fakeBackend) Connect(ctx context.Context, name string, size PixelSize, hiDPI bool) (DisplayConnection, error) {
	if b.delay > 0 {
		select {
		case <-time.After(b.delay):
		case <-ctx.Done():
			return nil, NewFailure(CodeCancelled, "cancelled")
		}
	}
	b.mu.Lock()
	b.nextID++
	scale := 1
	if hiDPI {
		scale = 2
	}
	rect := DisplayRect{X: 1440, Y: 0, Width: size.Width, Height: size.Height}
	c := &fakeConn{id: 0x5F000000 + b.nextID, bounds: &rect, scale: scale, cached: true}
	b.conns = append(b.conns, c)
	b.mu.Unlock()
	return c, nil
}

func TestSerialPoolLIFO(t *testing.T) {
	p := NewSerialPool(3)
	s1, ok := p.Acquire()
	if !ok || s1 != 1 {
		t.Fatalf("got (%d, %v), want (1, true)", s1, ok)
	}
	s2, _ := p.Acquire()
	s3, _ := p.Acquire()
	if s2 != 2 || s3 != 3 {
		t.Fatalf("got %d, %d; want 2, 3", s2, s3)
	}
	if _, ok := p.Acquire(); ok {
		t.Fatal("expected exhausted pool")
	}
	p.Release(2)
	p.Release(2) // idempotent
	p.Release(999)
	if p.AvailableCount() != 1 || p.InUseCount() != 2 {
		t.Fatalf("counts = avail:%d inUse:%d", p.AvailableCount(), p.InUseCount())
	}
	reused, ok := p.Acquire()
	if !ok || reused != 2 {
		t.Fatalf("expected LIFO reuse of 2, got (%d, %v)", reused, ok)
	}
}

func TestRegistryLifecycleAndValidation(t *testing.T) {
	clock := NewManualClock(time.Unix(1_700_000_000, 0).UTC())
	be := &fakeBackend{}
	reg := NewDisplayRegistry(be, clock, 6)

	evCh, cancel := reg.Subscribe()
	defer cancel()
	initEv := <-evCh
	if initEv.Kind != EventSnapshot || len(initEv.Sessions) != 0 {
		t.Fatalf("unexpected initial event: %+v", initEv)
	}

	ttl60 := 60
	s1, err := reg.Create(context.Background(), nil, PixelSize{Width: 1920, Height: 1080}, &ttl60, true)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Name != "AgentScreen 1" || !s1.IsHiDPI() || s1.ResolvedState() != StateExpiring {
		t.Fatalf("unexpected session: %+v", s1)
	}
	ev := <-evCh
	if ev.Kind != EventCreated || ev.AffectedID != s1.ID {
		t.Fatalf("expected created event, got %+v", ev)
	}

	// Case-insensitive duplicate name rejection.
	dupName := "agentscreen 1"
	if _, err := reg.Create(context.Background(), &dupName, PixelSize{Width: 1280, Height: 720}, nil, false); err == nil {
		t.Fatal("expected name_in_use")
	} else if df, _ := AsFailure(err); df.Code != CodeNameInUse {
		t.Fatalf("expected CodeNameInUse, got %v", df.Code)
	}

	// Invalid names (empty, control char, >40 runes).
	for _, bad := range []string{"   ", "bad\x00name", "12345678901234567890123456789012345678901"} {
		n := bad
		if _, err := reg.Create(context.Background(), &n, PixelSize{Width: 1280, Height: 720}, nil, false); err == nil {
			t.Errorf("expected invalid name %q to fail", bad)
		}
	}

	// Renew pushes expiration out (lazy generation pruning).
	ttl300 := 300
	s1r, err := reg.Renew(s1.ID, &ttl300)
	if err != nil {
		t.Fatal(err)
	}
	if s1r.ResolvedState() != StateOnline {
		t.Fatalf("expected online after renew, got %v", s1r.ResolvedState())
	}
	clock.Advance(120 * time.Second)
	if expired := reg.Expire(); len(expired) != 0 || reg.Count() != 1 {
		t.Fatalf("renewed session must not expire at 120s: %+v", expired)
	}
	clock.Advance(180 * time.Second)
	expired := reg.Expire()
	if len(expired) != 1 || expired[0].ID != s1.ID {
		t.Fatalf("expected session to expire at 300s, got %+v", expired)
	}

	// Capacity limit = 6.
	for i := 0; i < 6; i++ {
		if _, err := reg.Create(context.Background(), nil, PixelSize{Width: 1280, Height: 720}, nil, false); err != nil {
			t.Fatalf("create %d failed: %v", i, err)
		}
	}
	if _, err := reg.Create(context.Background(), nil, PixelSize{Width: 1280, Height: 720}, nil, false); err == nil {
		t.Fatal("expected capacity failure")
	} else if df, _ := AsFailure(err); df.Code != CodeCapacity {
		t.Fatalf("expected CodeCapacity, got %v", df.Code)
	}

	// Insertion order preservation on close.
	list := reg.List()
	if _, err := reg.Close(list[1].ID); err != nil {
		t.Fatal(err)
	}
	after := reg.List()
	if len(after) != 5 || after[0].ID != list[0].ID || after[1].ID != list[2].ID {
		t.Fatal("insertion order was not preserved")
	}

	closed := reg.CloseAll()
	if len(closed) != 5 || !reg.IsEmpty() {
		t.Fatalf("CloseAll left %d sessions", reg.Count())
	}
}

func TestRegistryPendingNameReservation(t *testing.T) {
	be := &fakeBackend{delay: 40 * time.Millisecond}
	reg := NewDisplayRegistry(be, SystemClock{}, 6)
	name := "Concurrent"
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = reg.Create(context.Background(), &name, PixelSize{Width: 1280, Height: 720}, nil, false)
		}(i)
	}
	wg.Wait()
	successes := 0
	nameInUse := 0
	for _, err := range errs {
		if err == nil {
			successes++
		} else if df, ok := AsFailure(err); ok && df.Code == CodeNameInUse {
			nameInUse++
		}
	}
	if successes != 1 || nameInUse != 1 {
		t.Fatalf("expected 1 success + 1 name_in_use, got errs=%v", errs)
	}
}

func TestWireCodecV2RoundTripAndLegacyV1(t *testing.T) {
	id := NewUUID()
	name := "QA Display 中文"
	outPath := "/tmp/out.png"
	req := NewRequest(OpCreate)
	req.ID = id
	req.Name = &name
	req.Size = SizePtr(PixelSize{Width: 1920, Height: 1080})
	req.TTL = IntPtr(1800)
	req.PID = Int32Ptr(1234)
	req.Window = IntPtr(2)
	req.HiDPI = BoolPtr(true)
	req.Persist = BoolPtr(false)
	req.FitIfNeeded = BoolPtr(true)
	req.Force = BoolPtr(false)
	req.OutputPath = &outPath

	frame := EncodeRequestFrame(req, true)
	if frame[0] != WireMagic || frame[1] != WireVersion || frame[2] != byte(MsgRequest) {
		t.Fatalf("unexpected header: %x", frame[:WireHeaderSize])
	}
	gotReq, err := DecodeRequestFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	if gotReq.ID != id || *gotReq.Name != name || *gotReq.Size != *req.Size || *gotReq.TTL != 1800 ||
		*gotReq.PID != 1234 || *gotReq.Window != 2 || !*gotReq.HiDPI || *gotReq.OutputPath != outPath {
		t.Fatalf("decoded request mismatch: %+v", gotReq)
	}

	now := time.Unix(1_700_000_123, 0).UTC()
	exp := now.Add(30 * time.Minute)
	b := DisplayRect{X: 1440, Y: 0, Width: 1920, Height: 1080}
	vb := DisplayRect{X: 1440, Y: 25, Width: 1920, Height: 1055}
	sf := 2
	session := DisplaySession{
		ID:            id,
		Name:          name,
		DisplayID:     0x5F000001,
		Size:          PixelSize{Width: 1920, Height: 1080},
		Bounds:        &b,
		VisibleBounds: &vb,
		ExpiresAt:     &exp,
		State:         StateOnline,
		ScaleFactor:   &sf,
		CreatedAt:     &now,
		Backend:       BackendMock,
	}
	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 1, 2, 3, 4}
	res := DisplayResponse{
		Session:  &session,
		Sessions: []DisplaySession{session},
		PNG:      pngBytes,
		Path:     outPath,
		SHA256:   SHA256Hex(pngBytes),
		Width:    IntPtr(1920),
		Height:   IntPtr(1080),
		Revision: Uint64Ptr(42),
		Doctor: &DisplayDoctor{
			PID:                     99,
			VirtualDisplayAvailable: true,
			ScreenRecordingGranted:  true,
			AccessibilityGranted:    false,
			Backend:                 BackendMock,
			Version:                 "0.2.0",
			ScreenRecordingStatus:   PermissionSimulated,
			AccessibilityStatus:     PermissionDenied,
			ActiveDisplayCount:      IntPtr(1),
		},
		Event: &DisplayEvent{
			Revision:   42,
			Kind:       EventCreated,
			Sessions:   []DisplaySession{session},
			AffectedID: id,
		},
	}
	rFrame := EncodeResponseFrame(res, true)
	gotRes, err := DecodeResponseFrame(rFrame)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotRes.PNG, pngBytes) || gotRes.SHA256 != res.SHA256 || *gotRes.Revision != 42 {
		t.Fatalf("response mismatch: %+v", gotRes)
	}
	if gotRes.Session == nil || gotRes.Session.ID != id || gotRes.Session.Name != name {
		t.Fatalf("response session mismatch: %+v", gotRes.Session)
	}
	if math.Abs(gotRes.Session.ExpiresAt.Sub(exp).Seconds()) > 0.001 {
		t.Fatalf("date drift after Cocoa epoch round-trip: got %v want %v", gotRes.Session.ExpiresAt, exp)
	}

	// Verify all 14 failure codes round-trip.
	allCodes := []FailureCode{
		CodeInvalidInput, CodeNameInUse, CodeBusy, CodeCapacity, CodeNotFound, CodeOffline,
		CodeUnavailable, CodeRecordingPermission, CodeAccessibilityPermission, CodeWindowUnavailable,
		CodeCaptureFailed, CodeTransport, CodeTimeout, CodeCancelled,
	}
	for _, code := range allCodes {
		f := NewFailureWithOptions(code, "msg", "rec", true)
		fFrame := EncodeResponseFrame(DisplayResponse{Error: f}, false)
		dec, err := DecodeResponseFrame(fFrame)
		if err != nil || dec.Error == nil || dec.Error.Code != code || !dec.Error.IsRetryable() || dec.Error.RecoverySuggestion != "rec" {
			t.Fatalf("failure code %s round-trip failed: %+v err=%v", code, dec.Error, err)
		}
	}

	// Verify legacy v1 JSON frame auto-detection.
	var buf bytes.Buffer
	legacyJSON, err := MarshalJSONCompact(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteLegacyJSON(&buf, legacyJSON, RequestMetaLimit); err != nil {
		t.Fatal(err)
	}
	incoming, err := ReadFrame(&buf, RequestMetaLimit, 0)
	if err != nil || incoming.IsV2 {
		t.Fatalf("expected legacy v1 frame, got %+v err=%v", incoming, err)
	}
	var decReq DisplayRequest
	if err := json.Unmarshal(incoming.JSON, &decReq); err != nil || decReq.Operation != OpCreate {
		t.Fatalf("legacy v1 JSON decode failed: %+v err=%v", decReq, err)
	}
}

func TestDisplayResponseJSONConsistency(t *testing.T) {
	raw := []byte(`{"ok":true,"error":{"code":"busy","message":"oops"}}`)
	var res DisplayResponse
	if err := json.Unmarshal(raw, &res); err == nil {
		t.Fatal("expected inconsistent ok/error to fail unmarshal")
	}
	good, err := json.Marshal(DisplayResponse{Path: "/tmp/a.png"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(good, []byte(`"ok":true`)) || bytes.Contains(good, []byte(`"sessions"`)) {
		t.Fatalf("expected ok:true and omitted nil sessions in %s", good)
	}
	emptyList, err := json.Marshal(DisplayResponse{Sessions: []DisplaySession{}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(emptyList, []byte(`"sessions":[]`)) {
		t.Fatalf("expected explicit empty sessions array in %s", emptyList)
	}
}

func TestLocalTransportPipeAndSubscription(t *testing.T) {
	be := &fakeBackend{}
	reg := NewDisplayRegistry(be, SystemClock{}, 6)
	srv := NewHeadlessServer(8, func(ctx context.Context, req DisplayRequest) DisplayResponse {
		switch req.Operation {
		case OpList:
			rev := reg.Revision()
			return DisplayResponse{Sessions: reg.List(), Revision: &rev}
		case OpCreate:
			s, err := reg.Create(ctx, req.Name, *req.Size, req.TTL, false)
			if err != nil {
				df, _ := AsFailure(err)
				return DisplayResponse{Error: df}
			}
			rev := reg.Revision()
			return DisplayResponse{Session: &s, Revision: &rev}
		default:
			return DisplayResponse{Error: NewFailure(CodeInvalidInput, "unsupported")}
		}
	}, reg.Subscribe)
	defer srv.Stop()

	cConn, sConn := net.Pipe()
	srv.ServeConn(sConn)
	pool := NewConnectedClientPool(cConn)
	defer pool.CloseAll()

	rpc := NewLocalRPCClient(pool)
	sessions, _, err := rpc.List(context.Background(), false)
	if err != nil || len(sessions) != 0 {
		t.Fatalf("List = %v, %v", sessions, err)
	}

	// Open subscription on a separate pipe.
	subC, subS := net.Pipe()
	srv.ServeConn(subS)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evCh, errCh := EventStreamOverConn(ctx, subC)

	initEv := <-evCh
	if initEv.Kind != EventSnapshot {
		t.Fatalf("expected snapshot, got %+v", initEv)
	}

	created, err := rpc.Create(context.Background(), StringPtr("Piped"), PixelSize{Width: 1280, Height: 720}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	ev := <-evCh
	if ev.Kind != EventCreated || ev.AffectedID != created.ID {
		t.Fatalf("expected created event, got %+v", ev)
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("unexpected sub error on cancel: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("subscription did not shut down cleanly")
	}
}

func TestLocalEndpointAndUnixSocket(t *testing.T) {
	dir := filepath.Join(os.TempDir(), "as-test-"+NewUUID()[:8])
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ep, err := NewLocalEndpoint(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewLocalServer(ep, 8, func(ctx context.Context, req DisplayRequest) DisplayResponse {
		rev := uint64(7)
		return DisplayResponse{Sessions: []DisplaySession{}, Revision: &rev}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Stop()

	// Second server on same endpoint must fail busy due to flock.
	if _, err := NewLocalServer(ep, 8, nil, nil); err == nil {
		t.Fatal("expected busy error for second server lock")
	}

	pool := NewLocalClientPool(ep, BackendMock, 4)
	defer pool.CloseAll()
	for i := 0; i < 3; i++ {
		res, err := pool.Call(NewRequest(OpList), false)
		if err != nil {
			if strings.Contains(err.Error(), "operation not permitted") {
				t.Skipf("sandbox blocks Unix socket connect: %v", err)
			}
			t.Fatalf("call %d failed: %+v err=%v", i, res, err)
		}
		if res.Revision == nil || *res.Revision != 7 {
			t.Fatalf("call %d unexpected revision: %+v", i, res)
		}
	}
}

func TestUnixSocketpairAndPeerCred(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("Socketpair failed: %v", err)
	}
	f0 := os.NewFile(uintptr(fds[0]), "sp0")
	f1 := os.NewFile(uintptr(fds[1]), "sp1")
	c0, err := net.FileConn(f0)
	_ = f0.Close()
	if err != nil {
		_ = f1.Close()
		t.Fatal(err)
	}
	c1, err := net.FileConn(f1)
	_ = f1.Close()
	if err != nil {
		_ = c0.Close()
		t.Fatal(err)
	}

	if !isLocalAccountConn(c0) || !isLocalAccountConn(c1) {
		_ = c0.Close()
		_ = c1.Close()
		t.Fatal("expected same-account peer verification to succeed on Unix socketpair")
	}

	srv := NewHeadlessServer(4, func(ctx context.Context, req DisplayRequest) DisplayResponse {
		rev := uint64(9)
		return DisplayResponse{Sessions: []DisplaySession{}, Revision: &rev}
	}, nil)
	defer srv.Stop()
	srv.ServeConn(c1)

	// Verify stop/socketpair RPC still works.
	pool := NewConnectedClientPool(c0)
	defer pool.CloseAll()
	res, err := pool.Call(NewRequest(OpList), false)
	if err != nil || res.Revision == nil || *res.Revision != 9 {
		t.Fatalf("socketpair RPC failed: %+v err=%v", res, err)
	}
}

func TestSerialPoolBitmaskAndFallback(t *testing.T) {
	// Boundary capacity = 64 (uint64 bitmask path).
	p64 := NewSerialPool(64)
	seen := make(map[uint32]bool, 64)
	for i := 0; i < 64; i++ {
		s, ok := p64.Acquire()
		if !ok || s < 1 || s > 64 || seen[s] {
			t.Fatalf("bad serial %d ok=%v at i=%d", s, ok, i)
		}
		seen[s] = true
	}
	if _, ok := p64.Acquire(); ok {
		t.Fatal("expected exhausted 64-pool")
	}
	if p64.InUseCount() != 64 || p64.AvailableCount() != 0 {
		t.Fatalf("unexpected counts: inUse=%d avail=%d", p64.InUseCount(), p64.AvailableCount())
	}
	p64.Release(0)
	p64.Release(65)
	p64.Release(64)
	p64.Release(64) // idempotent
	if p64.InUseCount() != 63 || p64.AvailableCount() != 1 {
		t.Fatalf("unexpected counts after release: inUse=%d avail=%d", p64.InUseCount(), p64.AvailableCount())
	}
	if s, ok := p64.Acquire(); !ok || s != 64 {
		t.Fatalf("expected LIFO reuse of 64, got %d ok=%v", s, ok)
	}

	// Fallback capacity > 64 (map path).
	p70 := NewSerialPool(70)
	for i := 0; i < 70; i++ {
		if _, ok := p70.Acquire(); !ok {
			t.Fatalf("acquire %d failed", i)
		}
	}
	if p70.InUseCount() != 70 {
		t.Fatalf("expected 70 in use, got %d", p70.InUseCount())
	}
	p70.Release(70)
	if p70.InUseCount() != 69 || p70.AvailableCount() != 1 {
		t.Fatalf("unexpected 70-pool counts after release")
	}
}

type reentrantConn struct {
	fakeConn
	onInvalidate func()
}

func (c *reentrantConn) InvalidateGeometry() {
	c.fakeConn.InvalidateGeometry()
	if c.onInvalidate != nil {
		c.onInvalidate()
	}
}

type reentrantBackend struct {
	mu    sync.Mutex
	conns []*reentrantConn
}

func (b *reentrantBackend) Kind() BackendKind { return BackendMock }
func (b *reentrantBackend) IsAvailable() bool { return true }
func (b *reentrantBackend) Connect(_ context.Context, _ string, size PixelSize, _ bool) (DisplayConnection, error) {
	rect := DisplayRect{X: 0, Y: 0, Width: size.Width, Height: size.Height}
	c := &reentrantConn{
		fakeConn: fakeConn{id: 0x5F001001, bounds: &rect, scale: 1, cached: true},
	}
	b.mu.Lock()
	b.conns = append(b.conns, c)
	b.mu.Unlock()
	return c, nil
}

func TestRegistryDeadlockFreeTopologyAndStateChange(t *testing.T) {
	be := &reentrantBackend{}
	reg := NewDisplayRegistry(be, SystemClock{}, 6)
	if _, err := reg.Create(context.Background(), nil, PixelSize{Width: 1280, Height: 720}, nil, false); err != nil {
		t.Fatal(err)
	}
	be.mu.Lock()
	conn := be.conns[0]
	be.mu.Unlock()

	var reentered atomic.Int32
	conn.onInvalidate = func() {
		// Re-entering DisplayRegistry from InvalidateGeometry must not self-deadlock.
		_ = reg.Revision()
		_ = reg.List()
		reentered.Add(1)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		reg.InvalidateTopology()
		conn.mu.Lock()
		cb := conn.onChange
		conn.mu.Unlock()
		if cb != nil {
			cb(true)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock in InvalidateTopology or handleConnectionStateChange")
	}
	if reentered.Load() != 2 {
		t.Fatalf("expected 2 reentrant invalidations, got %d", reentered.Load())
	}
}

func TestRegistryExpiringTransitionInvalidatesCache(t *testing.T) {
	clock := NewManualClock(time.Unix(1_700_000_000, 0).UTC())
	be := &fakeBackend{}
	reg := NewDisplayRegistry(be, clock, 6)

	ttl := 90
	s, err := reg.Create(context.Background(), nil, PixelSize{Width: 1280, Height: 720}, &ttl, false)
	if err != nil {
		t.Fatal(err)
	}
	// Prime cached snapshot while >60s remaining.
	list := reg.List()
	if len(list) != 1 || list[0].ID != s.ID || list[0].ResolvedState() != StateOnline {
		t.Fatalf("expected online before 60s window, got %+v", list)
	}

	// Advance into the 60s expiring window (59s remaining).
	clock.Advance(31 * time.Second)
	list2 := reg.List()
	if len(list2) != 1 || list2[0].ResolvedState() != StateExpiring {
		t.Fatalf("expected cached snapshot to transition to StateExpiring, got %+v", list2)
	}
}

func TestRegistryListAndSubscribeDisconnectExpiredSynchronously(t *testing.T) {
	clock := NewManualClock(time.Unix(1_700_000_000, 0).UTC())
	be := &fakeBackend{}
	reg := NewDisplayRegistry(be, clock, 6)

	ttl := 10
	if _, err := reg.Create(context.Background(), nil, PixelSize{Width: 1280, Height: 720}, &ttl, false); err != nil {
		t.Fatal(err)
	}
	clock.Advance(15 * time.Second)
	list := reg.List()
	if len(list) != 0 {
		t.Fatalf("expected expired session removed, got %+v", list)
	}
	be.mu.Lock()
	closed := be.conns[0].closed
	be.mu.Unlock()
	if !closed {
		t.Fatal("expected List() to disconnect expired connection synchronously")
	}

	// Also verify Subscribe() disconnects synchronously.
	if _, err := reg.Create(context.Background(), nil, PixelSize{Width: 1280, Height: 720}, &ttl, false); err != nil {
		t.Fatal(err)
	}
	clock.Advance(15 * time.Second)
	_, cancel := reg.Subscribe()
	defer cancel()
	be.mu.Lock()
	closed2 := be.conns[1].closed
	be.mu.Unlock()
	if !closed2 {
		t.Fatal("expected Subscribe() to disconnect expired connection synchronously")
	}
}

func TestRegistryCreatedAtAndNotifyStoppingAndCreateCloseRace(t *testing.T) {
	// Precision: year 2270 would overflow time.UnixNano()!
	farFuture := time.Date(2270, 5, 1, 12, 30, 45, 987654321, time.UTC)
	clock := NewManualClock(farFuture)
	be := &fakeBackend{}
	reg := NewDisplayRegistry(be, clock, 6)

	evCh, cancel := reg.Subscribe()
	defer cancel()
	<-evCh // initial snapshot

	s, err := reg.Create(context.Background(), nil, PixelSize{Width: 1280, Height: 720}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	wantCreated := time.Unix(farFuture.Unix(), 0).UTC()
	if s.CreatedAt == nil || !s.CreatedAt.Equal(wantCreated) {
		t.Fatalf("createdAt = %v, want %v", s.CreatedAt, wantCreated)
	}

	// Fill subscriber buffer (64) and ensure NotifyStopping evicts oldest and delivers EventStopping.
	for i := 0; i < 80; i++ {
		reg.InvalidateTopology()
	}
	reg.NotifyStopping()
	var last EventKind
	for ev := range evCh {
		last = ev.Kind
	}
	if last != EventStopping {
		t.Fatalf("expected final event EventStopping even on full buffer, got %q", last)
	}

	// Concurrent Create + Close stress under -race.
	reg2 := NewDisplayRegistry(&fakeBackend{}, SystemClock{}, 6)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if sess, err := reg2.Create(context.Background(), nil, PixelSize{Width: 1280, Height: 720}, nil, false); err == nil {
					_, _ = reg2.Close(sess.ID)
				}
			}
		}()
	}
	wg.Wait()
}

func TestRegistrySharedImmutableEventSlice(t *testing.T) {
	reg := NewDisplayRegistry(&fakeBackend{}, SystemClock{}, 6)
	ch1, c1 := reg.Subscribe()
	defer c1()
	ch2, c2 := reg.Subscribe()
	defer c2()
	<-ch1
	<-ch2
	created, err := reg.Create(context.Background(), StringPtr("Shared"), PixelSize{Width: 1280, Height: 720}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	ev1 := <-ch1
	ev2 := <-ch2
	if ev1.AffectedID != created.ID || ev2.AffectedID != created.ID {
		t.Fatalf("mismatch events: %+v vs %+v", ev1, ev2)
	}
	if len(ev1.Sessions) != 1 || len(ev2.Sessions) != 1 || &ev1.Sessions[0] != &ev2.Sessions[0] {
		t.Fatal("expected subscribers to share the immutable event Sessions backing slice")
	}
}

func TestWireCodecContractBAndInvalidUUIDAndDates(t *testing.T) {
	// Contract B: NonUniformPixels round-trip true, false, and absent (backwards compat).
	for _, tc := range []*bool{nil, BoolPtr(false), BoolPtr(true)} {
		res := DisplayResponse{
			Width:            IntPtr(1920),
			Height:           IntPtr(1080),
			NonUniformPixels: tc,
		}
		frame := EncodeResponseFrame(res, true)
		dec, err := DecodeResponseFrame(frame)
		if err != nil {
			t.Fatalf("DecodeResponseFrame(%v): %v", tc, err)
		}
		if (dec.NonUniformPixels == nil) != (tc == nil) {
			t.Fatalf("presence mismatch: got %v want %v", dec.NonUniformPixels, tc)
		}
		if tc != nil && *dec.NonUniformPixels != *tc {
			t.Fatalf("value mismatch: got %v want %v", *dec.NonUniformPixels, *tc)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		if tc == nil && bytes.Contains(raw, []byte("nonUniformPixels")) {
			t.Fatalf("expected omitted nonUniformPixels in %s", raw)
		}
		var jDec DisplayResponse
		if err := json.Unmarshal(raw, &jDec); err != nil {
			t.Fatal(err)
		}
		if (jDec.NonUniformPixels == nil) != (tc == nil) || (tc != nil && *jDec.NonUniformPixels != *tc) {
			t.Fatalf("JSON round-trip mismatch: got %v want %v", jDec.NonUniformPixels, tc)
		}
	}

	// Contract A helper + WriteTempScreenshot copies NonUniformPixels.
	f := FrameRGBA{Width: 2, Height: 2, Stride: 8, DirtyRects: []DisplayRect{{X: 0, Y: 0, Width: 1, Height: 1}}}
	if len(f.DirtyRects) != 1 {
		t.Fatal("DirtyRects not stored")
	}
	target := filepath.Join(t.TempDir(), "shot.png")
	staged, err := WriteTempScreenshot(target, ScreenshotData{
		Data:             []byte{0x89, 0x50, 0x4E, 0x47},
		Width:            10,
		Height:           10,
		NonUniformPixels: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer DiscardTempFile(staged)
	if !staged.NonUniformPixels {
		t.Fatal("expected WriteTempScreenshot to copy NonUniformPixels")
	}
	if info, err := os.Stat(staged.TempPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 temp file mode, got info=%v err=%v", info, err)
	}

	// Invalid UUID must return error, never coerced to zero UUID.
	badReq := NewRequest(OpClose)
	badReq.ID = "not-a-uuid"
	if _, err := EncodeRequestFrameChecked(badReq, true); err == nil {
		t.Fatal("expected error encoding invalid UUID")
	}
	if got := EncodeRequestFrame(badReq, true); got != nil {
		t.Fatalf("expected nil frame for invalid UUID, got %x", got)
	}

	// writeDate precision beyond UnixNano() range (year 2270).
	far := time.Date(2270, 5, 1, 12, 30, 45, 500_000_000, time.UTC)
	var ww wireWriter
	ww.writeDate(far)
	wr := wireReader{data: ww.buf}
	gotDate, err := wr.readDate()
	if err != nil || math.Abs(gotDate.Sub(far).Seconds()) > 0.001 {
		t.Fatalf("far date round-trip mismatch: got %v want %v err=%v", gotDate, far, err)
	}

	// readDate rejects NaN, +Inf, -Inf, and huge finite floats.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e20} {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], math.Float64bits(bad))
		r := wireReader{data: b[:]}
		if _, err := r.readDate(); err == nil {
			t.Fatalf("expected readDate to reject %v", bad)
		}
	}
}

type timeoutReader struct{}

func (timeoutReader) Read([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }

func TestReadFrameOrEOFPreservesTimeoutError(t *testing.T) {
	_, err := ReadFrameOrEOF(timeoutReader{}, RequestMetaLimit, 0)
	df, ok := AsFailure(err)
	if !ok || df.Code != CodeTimeout {
		t.Fatalf("expected CodeTimeout for deadline error, got %+v err=%v", df, err)
	}
}

func TestLocalServerSubSlotsIsolationAndEndpointSymlink(t *testing.T) {
	// Symlink with trailing slash must be rejected by NewLocalEndpoint.
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := NewLocalEndpoint(linkDir + "/"); err == nil {
		t.Fatal("expected trailing-slash symlink runtime dir to be rejected")
	}

	// Verify subscription slots are isolated from RPC slots.
	reg := NewDisplayRegistry(&fakeBackend{}, SystemClock{}, 6)
	srv := NewHeadlessServer(4, func(ctx context.Context, req DisplayRequest) DisplayResponse {
		rev := reg.Revision()
		return DisplayResponse{Sessions: reg.List(), Revision: &rev}
	}, reg.Subscribe)
	defer srv.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := 0; i < 4; i++ {
		sc, ss := net.Pipe()
		srv.ServeConn(ss)
		evCh, _ := EventStreamOverConn(ctx, sc)
		<-evCh // initial snapshot received; RPC slot has been released!
	}

	// All 4 RPC slots must still be available despite 4 active subscriptions.
	cConn, sConn := net.Pipe()
	srv.ServeConn(sConn)
	pool := NewConnectedClientPool(cConn)
	defer pool.CloseAll()
	if _, err := pool.CallContext(ctx, NewRequest(OpList), false); err != nil {
		t.Fatalf("RPC starved by subscriptions: %v", err)
	}
}

func TestLocalClientPoolConnectedContextCancel(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer func() { _ = sConn.Close() }()
	pool := NewConnectedClientPool(cConn)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := pool.CallContext(ctx, NewRequest(OpList), false)
	df, ok := AsFailure(err)
	if !ok || df.Code != CodeTimeout {
		t.Fatalf("expected CodeTimeout on stalled call, got %+v err=%v", df, err)
	}
}

func BenchmarkWireCodecRequest(b *testing.B) {
	req := NewRequest(OpList)
	for i := 0; i < b.N; i++ {
		f := EncodeRequestFrame(req, true)
		if _, err := DecodeRequestFrame(f); err != nil {
			b.Fatal(err)
		}
	}
}
