//go:build windows

package displaycore

import (
	"context"
	"net"
)

type LocalEndpoint struct {
	Directory string
}

func (e LocalEndpoint) SocketPath() string     { return e.Directory + `\control.sock` }
func (e LocalEndpoint) LockPath() string       { return e.Directory + `\server.lock` }
func (e LocalEndpoint) LaunchLockPath() string { return e.Directory + `\launch.lock` }

func NewLocalEndpoint(dir string) (LocalEndpoint, error) {
	return LocalEndpoint{}, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

type LocalClientPool struct{}

func NewLocalClientPool(endpoint LocalEndpoint, backendOverride BackendKind, maxPoolSize int) *LocalClientPool {
	return &LocalClientPool{}
}

func NewConnectedClientPool(conn net.Conn) *LocalClientPool {
	return &LocalClientPool{}
}

func (p *LocalClientPool) CloseAll() {}

func (p *LocalClientPool) Call(req DisplayRequest, startIfNeeded bool) (DisplayResponse, error) {
	return p.CallContext(context.Background(), req, startIfNeeded)
}

func (p *LocalClientPool) CallContext(ctx context.Context, req DisplayRequest, startIfNeeded bool) (DisplayResponse, error) {
	_ = ctx
	_ = req
	_ = startIfNeeded
	return DisplayResponse{}, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (p *LocalClientPool) OpenEventStream(ctx context.Context, startIfNeeded bool) (<-chan DisplayEvent, <-chan error) {
	ev := make(chan DisplayEvent)
	errs := make(chan error, 1)
	errs <- NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
	close(ev)
	close(errs)
	return ev, errs
}

type RequestHandler func(ctx context.Context, req DisplayRequest) DisplayResponse
type SubscribeHandler func() (<-chan DisplayEvent, func())

type LocalServer struct{}

func NewLocalServer(endpoint LocalEndpoint, maxConns int, handle RequestHandler, sub SubscribeHandler) (*LocalServer, error) {
	return nil, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func NewHeadlessServer(maxConns int, handle RequestHandler, sub SubscribeHandler) *LocalServer {
	return &LocalServer{}
}

func (s *LocalServer) Start()                  {}
func (s *LocalServer) ServeConn(conn net.Conn) { _ = conn.Close() }
func (s *LocalServer) Stop()                   {}

// LocalRPCClient wraps LocalClientPool to implement DisplayClient on Windows.
type LocalRPCClient struct {
	Pool *LocalClientPool
}

// NewLocalRPCClient constructs a DisplayClient backed by pool.
func NewLocalRPCClient(pool *LocalClientPool) *LocalRPCClient {
	return &LocalRPCClient{Pool: pool}
}

func (c *LocalRPCClient) Doctor(ctx context.Context) (DisplayDoctor, error) {
	_ = ctx
	return DisplayDoctor{}, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) List(ctx context.Context, startIfNeeded bool) ([]DisplaySession, uint64, error) {
	_ = ctx
	_ = startIfNeeded
	return nil, 0, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) Create(ctx context.Context, name *string, size PixelSize, ttl *int, hiDPI bool) (DisplaySession, error) {
	_ = ctx
	_ = name
	_ = size
	_ = ttl
	_ = hiDPI
	return DisplaySession{}, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) Close(ctx context.Context, id string) (DisplaySession, error) {
	_ = ctx
	_ = id
	return DisplaySession{}, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) CloseAll(ctx context.Context) ([]DisplaySession, error) {
	_ = ctx
	return nil, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) Renew(ctx context.Context, id string, ttl *int, persist bool) (DisplaySession, error) {
	_ = ctx
	_ = id
	_ = ttl
	_ = persist
	return DisplaySession{}, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) Screenshot(ctx context.Context, id string, outputPath *string) (DisplayResponse, error) {
	_ = ctx
	_ = id
	_ = outputPath
	return DisplayResponse{}, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) Move(ctx context.Context, id string, pid int32, window *int, title *string, fitIfNeeded bool) (DisplaySession, error) {
	_ = ctx
	_ = id
	_ = pid
	_ = window
	_ = title
	_ = fitIfNeeded
	return DisplaySession{}, NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) Stop(ctx context.Context, force bool) error {
	_ = ctx
	_ = force
	return NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
}

func (c *LocalRPCClient) Subscribe(ctx context.Context) (<-chan DisplayEvent, <-chan error) {
	_ = ctx
	ev := make(chan DisplayEvent)
	errs := make(chan error, 1)
	errs <- NewFailure(CodeUnavailable, "Local Unix domain socket transport is not supported on Windows.")
	close(ev)
	close(errs)
	return ev, errs
}
