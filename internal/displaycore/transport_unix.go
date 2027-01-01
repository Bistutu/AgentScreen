//go:build darwin || linux

package displaycore

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultSocketTimeout     = 16 * time.Second
	defaultEventWriteTimeout = 5 * time.Second
	defaultIdleTTL           = 10 * time.Second
	defaultMaxPoolSize       = 4
	defaultMaxConns          = 24
	defaultMaxSubs           = 16
	launchTimeout            = 5 * time.Second
)

// LocalEndpoint locates the private per-user runtime directory and Unix domain socket.
type LocalEndpoint struct {
	Directory string
}

// SocketPath returns <Directory>/control.sock.
func (e LocalEndpoint) SocketPath() string { return filepath.Join(e.Directory, "control.sock") }

// LockPath returns <Directory>/server.lock.
func (e LocalEndpoint) LockPath() string { return filepath.Join(e.Directory, "server.lock") }

// LaunchLockPath returns <Directory>/launch.lock.
func (e LocalEndpoint) LaunchLockPath() string { return filepath.Join(e.Directory, "launch.lock") }

// NewLocalEndpoint resolves and validates a private (0700, owned by current EUID) runtime directory.
func NewLocalEndpoint(dir string) (LocalEndpoint, error) {
	resolved := dir
	if resolved == "" {
		resolved = os.Getenv("AGENTSCREEN_RUNTIME_DIR")
	}
	if resolved == "" {
		tmp := strings.TrimRight(os.TempDir(), "/")
		if tmp == "" {
			tmp = "/tmp"
		}
		resolved = fmt.Sprintf("%s/agentscreen-%d", tmp, os.Geteuid())
	}
	if !strings.HasPrefix(resolved, "/") || strings.ContainsRune(resolved, '\x00') {
		return LocalEndpoint{}, NewFailure(CodeTransport, "Use a short, absolute AgentScreen runtime directory.")
	}
	// Clean trailing slashes before Lstat so symlinked directories are never dereferenced.
	resolved = filepath.Clean(resolved)
	ep := LocalEndpoint{Directory: resolved}
	if len(ep.SocketPath()) >= maxUnixSunPath {
		return LocalEndpoint{}, NewFailure(CodeTransport, "Use a short, absolute AgentScreen runtime directory.")
	}
	if err := os.Mkdir(resolved, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return LocalEndpoint{}, NewFailure(CodeTransport, fmt.Sprintf("Create runtime directory failed: %v", err))
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(resolved, &st); err != nil {
		return LocalEndpoint{}, NewFailure(CodeTransport, fmt.Sprintf("Inspect runtime directory failed: %v", err))
	}
	if int(st.Uid) != os.Geteuid() || (st.Mode&syscall.S_IFMT) != syscall.S_IFDIR || (st.Mode&0o077) != 0 {
		return LocalEndpoint{}, NewFailure(CodeTransport, "The AgentScreen runtime directory must be private and owned by your account.")
	}
	return ep, nil
}

type pooledConn struct {
	conn     net.Conn
	br       *bufio.Reader
	lastUsed time.Time
}

func (pc *pooledConn) close() {
	if pc.br != nil {
		putBufioReader(pc.br)
		pc.br = nil
	}
	if pc.conn != nil {
		_ = pc.conn.Close()
		pc.conn = nil
	}
}

// LocalClientPool maintains up to 4 warm keep-alive UDS connections with idle TTL eviction,
// idempotent stale-FD retry, and flock-coordinated daemon auto-launch.
type LocalClientPool struct {
	endpoint        LocalEndpoint
	backendOverride BackendKind
	maxPoolSize     int
	idleTTL         time.Duration
	connectedOnly   bool

	mu       sync.Mutex
	idle     []pooledConn
	closed   bool
	single   net.Conn
	singleBR *bufio.Reader
	callMu   sync.Mutex // serializes calls on a single pre-connected net.Conn
	exePath  string     // optional override for tests
}

// NewLocalClientPool creates a pooled UDS client for endpoint.
func NewLocalClientPool(endpoint LocalEndpoint, backendOverride BackendKind, maxPoolSize int) *LocalClientPool {
	if maxPoolSize <= 0 {
		maxPoolSize = defaultMaxPoolSize
	}
	return &LocalClientPool{
		endpoint:        endpoint,
		backendOverride: backendOverride,
		maxPoolSize:     maxPoolSize,
		idleTTL:         defaultIdleTTL,
	}
}

// NewConnectedClientPool creates a client bound to a pre-connected net.Conn (e.g., net.Pipe/socketpair).
func NewConnectedClientPool(conn net.Conn) *LocalClientPool {
	return &LocalClientPool{
		connectedOnly: true,
		maxPoolSize:   1,
		single:        conn,
		singleBR:      getBufioReader(conn),
	}
}

// CloseAll closes all idle (or single connected) sockets and prevents future reuse.
func (p *LocalClientPool) CloseAll() {
	p.mu.Lock()
	p.closed = true
	toClose := p.idle
	p.idle = nil
	single := p.single
	singleBR := p.singleBR
	p.single = nil
	p.singleBR = nil
	p.mu.Unlock()
	for i := range toClose {
		toClose[i].close()
	}
	if singleBR != nil {
		putBufioReader(singleBR)
	}
	if single != nil {
		_ = single.Close()
	}
}

// Call executes a single DisplayRequest over WireCodec v2 (transparently accepting legacy v1 replies).
func (p *LocalClientPool) Call(req DisplayRequest, startIfNeeded bool) (DisplayResponse, error) {
	return p.CallContext(context.Background(), req, startIfNeeded)
}

// CallContext executes a single DisplayRequest respecting ctx cancellation and deadlines.
func (p *LocalClientPool) CallContext(ctx context.Context, req DisplayRequest, startIfNeeded bool) (DisplayResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return DisplayResponse{}, contextFailure(ctx)
	}
	if p.connectedOnly {
		p.callMu.Lock()
		defer p.callMu.Unlock()
		p.mu.Lock()
		conn := p.single
		br := p.singleBR
		p.mu.Unlock()
		if conn == nil {
			return DisplayResponse{}, NewFailure(CodeTransport, "Connected socket is closed.")
		}
		pc := pooledConn{conn: conn, br: br}
		return exchangeV2(ctx, &pc, req, true)
	}

	// 1. Try reusing a warm keep-alive connection first.
	if warm, ok := p.borrow(); ok {
		keepAlive := req.Operation != OpStop
		res, err := exchangeV2(ctx, &warm, req, keepAlive)
		if err == nil {
			if keepAlive {
				p.release(warm)
			} else {
				warm.close()
			}
			return res, nil
		}
		warm.close()
		// Retry warm failures ONLY for idempotent read operations when ctx is still live.
		if ctx.Err() != nil || !isIdempotentRead(req.Operation) {
			return DisplayResponse{}, err
		}
	}

	// 2. Open fresh connection (auto-launching daemon if requested).
	conn, err := p.connectOrLaunch(ctx, startIfNeeded)
	if err != nil {
		return DisplayResponse{}, err
	}
	pc := pooledConn{conn: conn, br: getBufioReader(conn)}
	keepAlive := req.Operation != OpStop
	res, err := exchangeV2(ctx, &pc, req, keepAlive)
	if err != nil {
		pc.close()
		return DisplayResponse{}, err
	}
	if keepAlive {
		p.release(pc)
	} else {
		pc.close()
	}
	return res, nil
}

func isIdempotentRead(op Operation) bool {
	return op == OpDoctor || op == OpList
}

func contextFailure(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return NewFailureWithOptions(CodeTimeout, "The request timed out.", "", true)
	}
	return NewFailure(CodeCancelled, "The request was cancelled.")
}

// OpenEventStream opens a dedicated push-event subscription connection over the endpoint.
func (p *LocalClientPool) OpenEventStream(ctx context.Context, startIfNeeded bool) (<-chan DisplayEvent, <-chan error) {
	if ctx == nil {
		ctx = context.Background()
	}
	events := make(chan DisplayEvent, 32)
	errs := make(chan error, 1)
	if p.connectedOnly {
		errs <- NewFailure(CodeTransport, "Use EventStreamOverConn for pre-connected subscriptions.")
		close(events)
		close(errs)
		return events, errs
	}
	conn, err := p.connectOrLaunch(ctx, startIfNeeded)
	if err != nil {
		errs <- err
		close(events)
		close(errs)
		return events, errs
	}
	return EventStreamOverConn(ctx, conn)
}

// EventStreamOverConn sends OpSubscribe on conn and streams decoded DisplayEvents until EOF,
// EventStopping, error, or ctx cancellation. Always closes conn when exiting.
func EventStreamOverConn(ctx context.Context, conn net.Conn) (<-chan DisplayEvent, <-chan error) {
	if ctx == nil {
		ctx = context.Background()
	}
	events := make(chan DisplayEvent, 32)
	errs := make(chan error, 1)

	go func() {
		defer close(events)
		defer close(errs)
		br := getBufioReader(conn)
		defer putBufioReader(br)
		defer func() { _ = conn.Close() }()

		// Cancel blocking reads promptly when ctx is done.
		if ctx.Done() != nil {
			stopWatch := make(chan struct{})
			watchDone := make(chan struct{})
			go func() {
				defer close(watchDone)
				select {
				case <-ctx.Done():
					_ = conn.SetDeadline(time.Now())
				case <-stopWatch:
				}
			}()
			defer func() {
				close(stopWatch)
				<-watchDone
			}()
		}

		_ = conn.SetDeadline(time.Time{})
		bp, err := encodeRequestFrameBuf(NewRequest(OpSubscribe), true)
		if err != nil {
			if ctx.Err() == nil {
				errs <- err
			}
			return
		}
		err = WriteRawFrame(conn, *bp)
		putWireBuf(bp)
		if err != nil {
			if ctx.Err() == nil {
				errs <- err
			}
			return
		}

		var scratch [512]byte
		for {
			incoming, ok, err := readFrameInto(br, ResponseMetaLimit, 0, scratch[:])
			if err != nil {
				if ctx.Err() == nil {
					errs <- err
				}
				return
			}
			if !ok {
				return
			}
			if incoming.IsV2 {
				switch incoming.Kind {
				case MsgEvent:
					ev, decErr := DecodeEventPayload(incoming.Meta)
					if decErr != nil {
						errs <- decErr
						return
					}
					select {
					case events <- ev:
					case <-ctx.Done():
						return
					}
					if ev.Kind == EventStopping {
						return
					}
				case MsgResponse:
					res, decErr := DecodeResponsePayload(incoming.Meta, nil)
					if decErr != nil {
						errs <- decErr
						return
					}
					if res.Error != nil {
						errs <- res.Error
						return
					}
				}
			} else {
				var res DisplayResponse
				if decErr := json.Unmarshal(incoming.JSON, &res); decErr != nil {
					errs <- NewFailure(CodeTransport, fmt.Sprintf("Invalid legacy event frame: %v", decErr))
					return
				}
				if res.Event != nil {
					select {
					case events <- *res.Event:
					case <-ctx.Done():
						return
					}
					if res.Event.Kind == EventStopping {
						return
					}
				} else if res.Error != nil {
					errs <- res.Error
					return
				}
			}
		}
	}()

	return events, errs
}

func (p *LocalClientPool) borrow() (pooledConn, bool) {
	now := time.Now()
	idleTTL := p.idleTTL
	if idleTTL <= 0 {
		idleTTL = defaultIdleTTL
	}
	var stale []pooledConn
	p.mu.Lock()
	var found pooledConn
	var ok bool
	for !p.closed && len(p.idle) > 0 {
		last := len(p.idle) - 1
		pc := p.idle[last]
		p.idle[last] = pooledConn{}
		p.idle = p.idle[:last]
		if !pc.lastUsed.IsZero() && now.Sub(pc.lastUsed) > idleTTL {
			stale = append(stale, pc)
			continue
		}
		found = pc
		ok = true
		break
	}
	p.mu.Unlock()
	for i := range stale {
		stale[i].close()
	}
	return found, ok
}

func (p *LocalClientPool) release(pc pooledConn) {
	pc.lastUsed = time.Now()
	p.mu.Lock()
	if p.closed || len(p.idle) >= p.maxPoolSize {
		p.mu.Unlock()
		pc.close()
		return
	}
	p.idle = append(p.idle, pc)
	p.mu.Unlock()
}

func (p *LocalClientPool) connectOrLaunch(ctx context.Context, startIfNeeded bool) (net.Conn, error) {
	if ctx.Err() != nil {
		return nil, contextFailure(ctx)
	}
	if c, err := connectOnce(ctx, p.endpoint); err != nil {
		return nil, err
	} else if c != nil {
		return c, nil
	}
	if !startIfNeeded {
		return nil, NewFailureWithOptions(
			CodeTransport,
			"AgentScreen is not running.",
			"Start AgentScreen or run a command that starts the service automatically.",
			true,
		)
	}

	// Serialize cold-start daemon launches using launch.lock.
	lockFD, err := syscall.Open(p.endpoint.LaunchLockPath(), syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, NewFailure(CodeTransport, fmt.Sprintf("Open AgentScreen launch lock failed: %v", err))
	}
	for {
		if fErr := syscall.Flock(lockFD, syscall.LOCK_EX); fErr != nil {
			if errors.Is(fErr, syscall.EINTR) {
				continue
			}
			_ = syscall.Close(lockFD)
			return nil, NewFailure(CodeTransport, fmt.Sprintf("Lock AgentScreen launch lock failed: %v", fErr))
		}
		break
	}
	defer func() {
		_ = syscall.Flock(lockFD, syscall.LOCK_UN)
		_ = syscall.Close(lockFD)
	}()

	// Re-check in case another process already launched the daemon.
	if c, err := connectOnce(ctx, p.endpoint); err != nil {
		return nil, err
	} else if c != nil {
		return c, nil
	}

	binary := p.exePath
	if binary == "" {
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return nil, NewFailure(CodeTransport, "Could not locate the AgentScreen executable.")
		}
		binary = exe
	}
	args := []string{"serve"}
	if p.backendOverride != "" {
		args = append(args, "--backend", string(p.backendOverride))
	}
	cmd := exec.Command(binary, args...)
	env := append(os.Environ(), "AGENTSCREEN_RUNTIME_DIR="+p.endpoint.Directory)
	if p.backendOverride != "" {
		env = append(env, "AGENTSCREEN_BACKEND="+string(p.backendOverride))
	}
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if startErr := cmd.Start(); startErr != nil {
		return nil, NewFailure(CodeTransport, fmt.Sprintf("Could not start AgentScreen service: %v", startErr))
	}
	// Release child so it outlives the CLI invocation.
	go func() { _ = cmd.Wait() }()

	deadline := time.Now().Add(launchTimeout)
	wait := 5 * time.Millisecond
	for {
		if c, err := connectOnce(ctx, p.endpoint); err != nil {
			return nil, err
		} else if c != nil {
			return c, nil
		}
		if time.Now().After(deadline) {
			break
		}
		if ctx.Done() != nil {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				return nil, contextFailure(ctx)
			case <-timer.C:
			}
		} else {
			time.Sleep(wait)
		}
		wait = time.Duration(float64(wait) * 1.6)
		if wait > 50*time.Millisecond {
			wait = 50 * time.Millisecond
		}
	}

	return nil, NewFailureWithOptions(
		CodeTransport,
		"The AgentScreen service did not start. Run agentscreen serve to see its diagnostic.",
		"Run `agentscreen serve` in Terminal to inspect startup errors.",
		true,
	)
}

func connectOnce(ctx context.Context, endpoint LocalEndpoint) (net.Conn, error) {
	var d net.Dialer
	d.Timeout = 2 * time.Second
	conn, err := d.DialContext(ctx, "unix", endpoint.SocketPath())
	if err != nil {
		if ctx.Err() != nil {
			return nil, contextFailure(ctx)
		}
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return nil, nil
		}
		return nil, NewFailure(CodeTransport, fmt.Sprintf("Connect to AgentScreen failed: %v", err))
	}
	if !isLocalAccountConn(conn) {
		_ = conn.Close()
		return nil, NewFailure(CodeTransport, "The AgentScreen socket belongs to another user.")
	}
	return conn, nil
}

func exchangeV2(ctx context.Context, pc *pooledConn, req DisplayRequest, keepAlive bool) (DisplayResponse, error) {
	deadline := time.Now().Add(defaultSocketTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = pc.conn.SetDeadline(deadline)

	if ctx.Done() != nil {
		stopWatch := make(chan struct{})
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			select {
			case <-ctx.Done():
				_ = pc.conn.SetDeadline(time.Now())
			case <-stopWatch:
			}
		}()
		defer func() {
			close(stopWatch)
			<-watchDone
		}()
	}

	bp, err := encodeRequestFrameBuf(req, keepAlive)
	if err != nil {
		return DisplayResponse{}, err
	}
	err = WriteRawFrame(pc.conn, *bp)
	putWireBuf(bp)
	if err != nil {
		if ctx.Err() != nil {
			return DisplayResponse{}, contextFailure(ctx)
		}
		return DisplayResponse{}, err
	}

	var scratch [512]byte
	incoming, ok, err := readFrameInto(pc.br, ResponseMetaLimit, BinaryAttachmentLimit, scratch[:])
	if err != nil {
		if ctx.Err() != nil {
			return DisplayResponse{}, contextFailure(ctx)
		}
		return DisplayResponse{}, err
	}
	if !ok {
		if ctx.Err() != nil {
			return DisplayResponse{}, contextFailure(ctx)
		}
		return DisplayResponse{}, NewFailureWithOptions(CodeTransport, "AgentScreen closed the connection.", "", true)
	}
	if incoming.IsV2 {
		if incoming.Kind != MsgResponse {
			return DisplayResponse{}, NewFailure(CodeTransport, "Unexpected frame kind received from AgentScreen service.")
		}
		return DecodeResponsePayload(incoming.Meta, incoming.Binary)
	}
	var res DisplayResponse
	if err := json.Unmarshal(incoming.JSON, &res); err != nil {
		return DisplayResponse{}, NewFailure(CodeTransport, fmt.Sprintf("Invalid legacy reply frame: %v", err))
	}
	return res, nil
}

// CallLegacyV1 executes a single legacy v1 length-prefixed JSON request on conn (used by compat tests).
func CallLegacyV1(conn net.Conn, req DisplayRequest) (DisplayResponse, error) {
	_ = conn.SetDeadline(time.Now().Add(defaultSocketTimeout))
	raw, err := MarshalJSONCompact(req)
	if err != nil {
		return DisplayResponse{}, err
	}
	if err := WriteLegacyJSON(conn, raw, RequestMetaLimit); err != nil {
		return DisplayResponse{}, err
	}
	incoming, err := ReadFrame(conn, LegacyJSONResponseLimit, LegacyJSONResponseLimit)
	if err != nil {
		return DisplayResponse{}, err
	}
	if incoming.IsV2 {
		if incoming.Kind != MsgResponse {
			return DisplayResponse{}, NewFailure(CodeTransport, "Unexpected legacy reply frame.")
		}
		return DecodeResponsePayload(incoming.Meta, incoming.Binary)
	}
	var res DisplayResponse
	if err := json.Unmarshal(incoming.JSON, &res); err != nil {
		return DisplayResponse{}, NewFailure(CodeTransport, fmt.Sprintf("Invalid legacy reply JSON: %v", err))
	}
	return res, nil
}

// --- LocalServer ---

// RequestHandler handles a single DisplayRequest.
type RequestHandler func(ctx context.Context, req DisplayRequest) DisplayResponse

// SubscribeHandler returns a live DisplayEvent channel and a cancel function.
type SubscribeHandler func() (<-chan DisplayEvent, func())

// LocalServer listens on a private Unix domain socket (or headless connections via ServeConn)
// supporting WireCodec v2 keep-alive, legacy v1 JSON requests, and push subscriptions.
type LocalServer struct {
	endpoint         *LocalEndpoint
	handler          RequestHandler
	subscribeHandler SubscribeHandler
	slots            chan struct{}
	subSlots         chan struct{}
	baseCtx          context.Context
	baseCancel       context.CancelFunc

	mu       sync.Mutex
	listener net.Listener
	lockFD   int
	stopped  bool
	conns    map[net.Conn]struct{}
	wg       sync.WaitGroup
}

// NewLocalServer binds endpoint's Unix domain socket and acquires server.lock exclusively.
func NewLocalServer(endpoint LocalEndpoint, maxConns int, handle RequestHandler, sub SubscribeHandler) (*LocalServer, error) {
	if maxConns < 4 {
		maxConns = defaultMaxConns
	}
	lockFD, err := syscall.Open(endpoint.LockPath(), syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, NewFailure(CodeTransport, fmt.Sprintf("Open the AgentScreen service lock failed: %v", err))
	}
	if err := syscall.Flock(lockFD, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(lockFD)
		return nil, NewFailure(CodeBusy, "An AgentScreen service is already running.")
	}
	_ = os.Remove(endpoint.SocketPath())
	ln, err := net.Listen("unix", endpoint.SocketPath())
	if err != nil {
		_ = syscall.Flock(lockFD, syscall.LOCK_UN)
		_ = syscall.Close(lockFD)
		return nil, NewFailure(CodeTransport, fmt.Sprintf("Listen on the AgentScreen socket failed: %v", err))
	}
	if err := os.Chmod(endpoint.SocketPath(), 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(endpoint.SocketPath())
		_ = syscall.Flock(lockFD, syscall.LOCK_UN)
		_ = syscall.Close(lockFD)
		return nil, NewFailure(CodeTransport, fmt.Sprintf("Secure the AgentScreen socket failed: %v", err))
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	ep := endpoint
	return &LocalServer{
		endpoint:         &ep,
		handler:          handle,
		subscribeHandler: sub,
		slots:            make(chan struct{}, maxConns),
		subSlots:         make(chan struct{}, defaultMaxSubs),
		baseCtx:          baseCtx,
		baseCancel:       baseCancel,
		listener:         ln,
		lockFD:           lockFD,
		conns:            make(map[net.Conn]struct{}),
	}, nil
}

// NewHeadlessServer creates a LocalServer without a bound socket, driven via ServeConn.
func NewHeadlessServer(maxConns int, handle RequestHandler, sub SubscribeHandler) *LocalServer {
	if maxConns < 4 {
		maxConns = defaultMaxConns
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &LocalServer{
		handler:          handle,
		subscribeHandler: sub,
		slots:            make(chan struct{}, maxConns),
		subSlots:         make(chan struct{}, defaultMaxSubs),
		baseCtx:          baseCtx,
		baseCancel:       baseCancel,
		lockFD:           -1,
		conns:            make(map[net.Conn]struct{}),
	}
}

// Start begins accepting incoming Unix socket connections in a background goroutine.
func (s *LocalServer) Start() {
	s.mu.Lock()
	ln := s.listener
	if s.stopped || ln == nil {
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		var backoff time.Duration
		for {
			conn, err := ln.Accept()
			if err != nil {
				if s.isStopped() || errors.Is(err, net.ErrClosed) {
					return
				}
				if backoff == 0 {
					backoff = 5 * time.Millisecond
				} else {
					backoff *= 2
					if backoff > 100*time.Millisecond {
						backoff = 100 * time.Millisecond
					}
				}
				timer := time.NewTimer(backoff)
				select {
				case <-s.baseCtx.Done():
					if !timer.Stop() {
						<-timer.C
					}
					return
				case <-timer.C:
				}
				continue
			}
			backoff = 0
			if !isLocalAccountConn(conn) {
				_ = conn.Close()
				continue
			}
			s.ServeConn(conn)
		}
	}()
}

// ServeConn serves a pre-connected net.Conn using the server's bounded concurrency pool.
func (s *LocalServer) ServeConn(conn net.Conn) {
	select {
	case s.slots <- struct{}{}:
	default:
		timer := time.NewTimer(2 * time.Second)
		select {
		case s.slots <- struct{}{}:
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
			_ = conn.Close()
			return
		}
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		<-s.slots
		_ = conn.Close()
		return
	}
	s.conns[conn] = struct{}{}
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		slotHeld := true
		releaseSlot := func() {
			if slotHeld {
				slotHeld = false
				<-s.slots
			}
		}
		defer func() {
			s.mu.Lock()
			delete(s.conns, conn)
			s.mu.Unlock()
			_ = conn.Close()
			releaseSlot()
		}()
		s.serveLoop(conn, releaseSlot)
	}()
}

// Stop closes the listener, unlinks the socket, closes active connections, waits for workers
// to exit, and then releases server.lock.
func (s *LocalServer) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	ln := s.listener
	s.listener = nil
	lockFD := s.lockFD
	s.lockFD = -1
	active := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		active = append(active, c)
	}
	s.mu.Unlock()

	if s.baseCancel != nil {
		s.baseCancel()
	}
	if s.endpoint != nil {
		_ = os.Remove(s.endpoint.SocketPath())
	}
	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range active {
		_ = c.Close()
	}
	s.wg.Wait()
	if lockFD >= 0 {
		_ = syscall.Flock(lockFD, syscall.LOCK_UN)
		_ = syscall.Close(lockFD)
	}
}

func (s *LocalServer) isStopped() bool {
	s.mu.Lock()
	st := s.stopped
	s.mu.Unlock()
	return st
}

func (s *LocalServer) serveLoop(conn net.Conn, releaseRPCSlot func()) {
	br := getBufioReader(conn)
	defer putBufioReader(br)
	var scratch [512]byte

	for {
		_ = conn.SetDeadline(time.Now().Add(defaultSocketTimeout))
		incoming, ok, err := readFrameInto(br, RequestMetaLimit, 0, scratch[:])
		if err != nil || !ok {
			return
		}

		if incoming.IsV2 {
			if incoming.Kind != MsgRequest {
				res := DisplayResponse{Error: NewFailure(CodeTransport, "Expected a request frame.")}
				s.writeResponseV2(conn, res, false)
				return
			}
			req, decErr := DecodeRequestPayload(incoming.Meta)
			if decErr != nil {
				df, ok := AsFailure(decErr)
				if !ok {
					df = NewFailure(CodeInvalidInput, decErr.Error())
				}
				res := DisplayResponse{Error: df}
				s.writeResponseV2(conn, res, false)
				return
			}
			if req.Operation == OpSubscribe {
				releaseRPCSlot()
				s.enterSubscription(conn, true)
				return
			}
			// Refresh deadline after reading the keep-alive request before running handler & writing reply.
			_ = conn.SetDeadline(time.Now().Add(defaultSocketTimeout))
			keepAlive := (incoming.Flags&FlagKeepAlive) != 0 && req.Operation != OpStop
			res := s.handler(s.baseCtx, req)
			if err := s.writeResponseV2(conn, res, keepAlive); err != nil {
				return
			}
			if !keepAlive {
				return
			}
		} else {
			// Legacy v1 JSON request.
			var req DisplayRequest
			if decErr := json.Unmarshal(incoming.JSON, &req); decErr != nil {
				res := DisplayResponse{Error: NewFailure(CodeInvalidInput, decErr.Error())}
				if raw, err := MarshalJSONCompact(res); err == nil {
					_ = WriteLegacyJSON(conn, raw, LegacyJSONResponseLimit)
				}
				return
			}
			if req.Operation == OpSubscribe {
				releaseRPCSlot()
				s.enterSubscription(conn, false)
				return
			}
			_ = conn.SetDeadline(time.Now().Add(defaultSocketTimeout))
			res := s.handler(s.baseCtx, req)
			raw, err := MarshalJSONCompact(res)
			if err != nil {
				return
			}
			_ = WriteLegacyJSON(conn, raw, LegacyJSONResponseLimit)
			return
		}
	}
}

func (s *LocalServer) writeResponseV2(conn net.Conn, res DisplayResponse, keepAlive bool) error {
	bp, pkt := encodeResponsePartsBuf(res, keepAlive)
	err := WritePacket(conn, pkt)
	putWireBuf(bp)
	return err
}

func (s *LocalServer) enterSubscription(conn net.Conn, isV2 bool) {
	select {
	case s.subSlots <- struct{}{}:
		defer func() { <-s.subSlots }()
	default:
		res := DisplayResponse{Error: NewFailureWithOptions(CodeBusy, "Too many active event subscriptions.", "", true)}
		if isV2 {
			_ = s.writeResponseV2(conn, res, false)
		} else if raw, err := MarshalJSONCompact(res); err == nil {
			_ = WriteLegacyJSON(conn, raw, LegacyJSONResponseLimit)
		}
		return
	}
	s.serveSubscription(conn, isV2)
}

func (s *LocalServer) serveSubscription(conn net.Conn, isV2 bool) {
	if s.subscribeHandler == nil {
		res := DisplayResponse{Error: NewFailure(CodeUnavailable, "Subscriptions are not enabled.")}
		if isV2 {
			_ = s.writeResponseV2(conn, res, false)
		} else if raw, err := MarshalJSONCompact(res); err == nil {
			_ = WriteLegacyJSON(conn, raw, LegacyJSONResponseLimit)
		}
		return
	}
	_ = conn.SetDeadline(time.Time{})

	// Detect peer disconnect/EOF promptly.
	peerClosed := make(chan struct{})
	go func() {
		defer close(peerClosed)
		var b [1]byte
		for {
			_, err := conn.Read(b[:])
			if err != nil {
				return
			}
		}
	}()

	ch, cancel := s.subscribeHandler()
	defer cancel()

	for {
		select {
		case <-peerClosed:
			return
		case <-s.baseCtx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(defaultEventWriteTimeout))
			if isV2 {
				bp := encodeEventFrameBuf(ev)
				err := WriteRawFrame(conn, *bp)
				putWireBuf(bp)
				if err != nil {
					return
				}
			} else {
				res := DisplayResponse{Event: &ev}
				raw, err := MarshalJSONCompact(res)
				if err != nil {
					return
				}
				if err := WriteLegacyJSON(conn, raw, LegacyJSONResponseLimit); err != nil {
					return
				}
			}
			if ev.Kind == EventStopping {
				return
			}
		}
	}
}

// LocalRPCClient wraps LocalClientPool to implement DisplayClient.
type LocalRPCClient struct {
	Pool *LocalClientPool
}

// NewLocalRPCClient constructs a DisplayClient backed by pool.
func NewLocalRPCClient(pool *LocalClientPool) *LocalRPCClient {
	return &LocalRPCClient{Pool: pool}
}

func (c *LocalRPCClient) Doctor(ctx context.Context) (DisplayDoctor, error) {
	res, err := c.Pool.CallContext(ctx, NewRequest(OpDoctor), true)
	if err != nil {
		return DisplayDoctor{}, err
	}
	if res.Error != nil {
		return DisplayDoctor{}, res.Error
	}
	if res.Doctor == nil {
		return DisplayDoctor{}, NewFailure(CodeTransport, "Missing doctor payload.")
	}
	return *res.Doctor, nil
}

func (c *LocalRPCClient) List(ctx context.Context, startIfNeeded bool) ([]DisplaySession, uint64, error) {
	res, err := c.Pool.CallContext(ctx, NewRequest(OpList), startIfNeeded)
	if err != nil {
		return nil, 0, err
	}
	if res.Error != nil {
		return nil, 0, res.Error
	}
	var rev uint64
	if res.Revision != nil {
		rev = *res.Revision
	}
	return res.Sessions, rev, nil
}

func (c *LocalRPCClient) Create(ctx context.Context, name *string, size PixelSize, ttl *int, hiDPI bool) (DisplaySession, error) {
	req := NewRequest(OpCreate)
	req.Name = name
	req.Size = &size
	req.TTL = ttl
	if hiDPI {
		req.HiDPI = &hiDPI
	}
	res, err := c.Pool.CallContext(ctx, req, true)
	if err != nil {
		return DisplaySession{}, err
	}
	if res.Error != nil {
		return DisplaySession{}, res.Error
	}
	if res.Session == nil {
		return DisplaySession{}, NewFailure(CodeTransport, "Missing session payload.")
	}
	return *res.Session, nil
}

func (c *LocalRPCClient) Close(ctx context.Context, id string) (DisplaySession, error) {
	req := NewRequest(OpClose)
	req.ID = id
	res, err := c.Pool.CallContext(ctx, req, true)
	if err != nil {
		return DisplaySession{}, err
	}
	if res.Error != nil {
		return DisplaySession{}, res.Error
	}
	if res.Session == nil {
		return DisplaySession{}, NewFailure(CodeTransport, "Missing session payload.")
	}
	return *res.Session, nil
}

func (c *LocalRPCClient) CloseAll(ctx context.Context) ([]DisplaySession, error) {
	res, err := c.Pool.CallContext(ctx, NewRequest(OpCloseAll), true)
	if err != nil {
		return nil, err
	}
	if res.Error != nil {
		return nil, res.Error
	}
	return res.Sessions, nil
}

func (c *LocalRPCClient) Renew(ctx context.Context, id string, ttl *int, persist bool) (DisplaySession, error) {
	req := NewRequest(OpRenew)
	req.ID = id
	if persist {
		req.Persist = &persist
	} else {
		req.TTL = ttl
	}
	res, err := c.Pool.CallContext(ctx, req, true)
	if err != nil {
		return DisplaySession{}, err
	}
	if res.Error != nil {
		return DisplaySession{}, res.Error
	}
	if res.Session == nil {
		return DisplaySession{}, NewFailure(CodeTransport, "Missing session payload.")
	}
	return *res.Session, nil
}

func (c *LocalRPCClient) Screenshot(ctx context.Context, id string, outputPath *string) (DisplayResponse, error) {
	req := NewRequest(OpScreenshot)
	req.ID = id
	req.OutputPath = outputPath
	res, err := c.Pool.CallContext(ctx, req, true)
	if err != nil {
		return DisplayResponse{}, err
	}
	if res.Error != nil {
		return DisplayResponse{}, res.Error
	}
	return res, nil
}

func (c *LocalRPCClient) Move(ctx context.Context, id string, pid int32, window *int, title *string, fitIfNeeded bool) (DisplaySession, error) {
	req := NewRequest(OpMove)
	req.ID = id
	req.PID = &pid
	req.Window = window
	req.Name = title
	if fitIfNeeded {
		req.FitIfNeeded = &fitIfNeeded
	}
	res, err := c.Pool.CallContext(ctx, req, true)
	if err != nil {
		return DisplaySession{}, err
	}
	if res.Error != nil {
		return DisplaySession{}, res.Error
	}
	if res.Session == nil {
		return DisplaySession{}, NewFailure(CodeTransport, "Missing session payload.")
	}
	return *res.Session, nil
}

func (c *LocalRPCClient) Stop(ctx context.Context, force bool) error {
	req := NewRequest(OpStop)
	if force {
		req.Force = &force
	}
	res, err := c.Pool.CallContext(ctx, req, false)
	if err != nil {
		return err
	}
	if res.Error != nil {
		return res.Error
	}
	return nil
}

func (c *LocalRPCClient) Subscribe(ctx context.Context) (<-chan DisplayEvent, <-chan error) {
	return c.Pool.OpenEventStream(ctx, true)
}

var _ = io.EOF
