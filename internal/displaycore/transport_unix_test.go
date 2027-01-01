//go:build darwin || linux

package displaycore

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
