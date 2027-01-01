package app

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxBridgeBodyBytes = 1 << 20 // 1 MiB
	maxSSEClients      = 32
	ssePingInterval    = 20 * time.Second
)

// BridgeOptions configures the loopback HTTP/SSE bridge server.
type BridgeOptions struct {
	Token     string
	StaticDir string
}

type bridgeContext struct {
	svc         *StudioService
	bridgeToken string
	staticDir   string
	shutdownCh  <-chan struct{}
	sseCount    atomic.Int32
}

// NewHTTPBridgeHandler builds the loopback HTTP JSON, preview JPEG, and SSE bridge handler.
func NewHTTPBridgeHandler(svc *StudioService) http.Handler {
	return NewHTTPBridgeHandlerWithOptions(svc, BridgeOptions{
		Token: strings.TrimSpace(os.Getenv("AGENTSCREEN_BRIDGE_TOKEN")),
	})
}

// NewHTTPBridgeHandlerWithOptions builds the HTTP bridge handler with explicit token and static dir options.
func NewHTTPBridgeHandlerWithOptions(svc *StudioService, opts BridgeOptions) http.Handler {
	return newHTTPBridgeHandlerInternal(svc, opts, nil)
}

func newHTTPBridgeHandlerInternal(svc *StudioService, opts BridgeOptions, shutdownCh <-chan struct{}) http.Handler {
	bc := &bridgeContext{
		svc:         svc,
		bridgeToken: strings.TrimSpace(opts.Token),
		staticDir:   strings.TrimSpace(opts.StaticDir),
		shutdownCh:  shutdownCh,
	}
	mux := http.NewServeMux()
	bc.registerRoutes(mux)
	return bc.wrapSecurityMiddleware(mux)
}

func (bc *bridgeContext) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/health", bc.handleHealth)
	mux.HandleFunc("/api/state", bc.handleGetState)
	mux.HandleFunc("/api/refresh", bc.handleRefresh)
	mux.HandleFunc("/api/reconnect", bc.handleReconnect)
	mux.HandleFunc("/api/displays", bc.handleDisplaysRoot)
	mux.HandleFunc("/api/displays/", bc.handleDisplaysSubpath)
	mux.HandleFunc("/api/stream/settings", bc.handleSetStreamSettings)
	mux.HandleFunc("/api/focus", bc.handleFocus)
	mux.HandleFunc("/api/settings/appearance", bc.handleSetAppearance)
	mux.HandleFunc("/api/settings/language", bc.handleSetLanguage)
	mux.HandleFunc("/api/permissions/request", bc.handleRequestPermission)
	mux.HandleFunc("/api/permissions/settings", bc.handleOpenSystemSettings)
	mux.HandleFunc("/api/service/restart", bc.handleRestartService)
	mux.HandleFunc("/api/clipboard", bc.handleClipboard)
	mux.HandleFunc("/api/view", bc.handleSetActiveView)
	mux.HandleFunc("/api/events", bc.handleSSEEvents)
	mux.HandleFunc("/api/preview/frame/", bc.handlePreviewFrame)
	if bc.staticDir != "" {
		mux.HandleFunc("/", bc.handleStatic)
	}
}

func (bc *bridgeContext) wrapSecurityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHostHeader(r.Host) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden non-loopback Host header"})
			return
		}
		if !applyBridgeOriginCheck(w, r) {
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// Require Bearer token (or ?token= for SSE/<img>) when configured, except /health and static UI assets.
		isAPI := strings.HasPrefix(r.URL.Path, "/api/")
		if bc.bridgeToken != "" && isAPI && !checkBridgeToken(r, bc.bridgeToken) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized bridge token"})
			return
		}
		if r.URL.Path != "/api/events" {
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Now().Add(15 * time.Second))
			_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
		}
		next.ServeHTTP(w, r)
	})
}

func (bc *bridgeContext) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	st := bc.svc.GetState()
	var backend BackendKind
	if st.Doctor != nil {
		backend = st.Doctor.Backend
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"connected": st.Connected,
		"backend":   backend,
		"version":   st.Version,
		"displays":  len(st.Sessions),
	})
}

func (bc *bridgeContext) handleGetState(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, http.StatusOK, bc.svc.GetState())
}

func (bc *bridgeContext) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var body struct {
		StartIfNeeded *bool `json:"startIfNeeded"`
		IncludeDoctor *bool `json:"includeDoctor"`
	}
	if !decodeOptionalJSON(w, r, http.MethodPost, &body) {
		return
	}
	start := true
	if body.StartIfNeeded != nil {
		start = *body.StartIfNeeded
	}
	doc := true
	if body.IncludeDoctor != nil {
		doc = *body.IncludeDoctor
	}
	st, err := bc.svc.Refresh(start, doc)
	writeStateOrErr(w, st, err)
}

func (bc *bridgeContext) handleReconnect(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	st, err := bc.svc.Reconnect()
	writeStateOrErr(w, st, err)
}

func (bc *bridgeContext) handleDisplaysRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, bc.svc.GetState().Sessions)
		return
	}
	var req CreateDisplayRequest
	if !decodeJSON(w, r, http.MethodPost, &req) {
		return
	}
	session, err := bc.svc.CreateDisplay(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, session)
}

func (bc *bridgeContext) handleDisplaysSubpath(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/displays/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "missing session id"})
		return
	}
	parts := strings.Split(rest, "/")
	sessionID, err := url.PathUnescape(parts[0])
	if err != nil || sessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session id"})
		return
	}

	if len(parts) == 1 {
		if !requireMethod(w, r, http.MethodDelete) {
			return
		}
		st, err := bc.svc.CloseDisplay(sessionID)
		writeStateOrErr(w, st, err)
		return
	}

	action := parts[1]
	switch {
	case len(parts) == 2 && action == "recreate":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		sess, err := bc.svc.RecreateDisplay(sessionID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, sess)

	case len(parts) == 2 && action == "renew":
		var body struct {
			AddSeconds int `json:"addSeconds"`
		}
		if !decodeJSON(w, r, http.MethodPost, &body) {
			return
		}
		sess, err := bc.svc.RenewDisplay(sessionID, body.AddSeconds)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, sess)

	case len(parts) == 2 && action == "pause":
		var body struct {
			Paused bool `json:"paused"`
		}
		if !decodeJSON(w, r, http.MethodPost, &body) {
			return
		}
		st, err := bc.svc.SetPaused(sessionID, body.Paused)
		writeStateOrErr(w, st, err)

	case len(parts) == 2 && action == "screenshot":
		var body struct {
			Copy bool `json:"copy"`
		}
		if !decodeOptionalJSON(w, r, http.MethodPost, &body) {
			return
		}
		var (
			res ScreenshotResult
			err error
		)
		if body.Copy {
			res, err = bc.svc.CopyScreenshot(sessionID)
		} else {
			res, err = bc.svc.SaveScreenshot(sessionID)
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)

	case len(parts) == 2 && action == "windows":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		wins, err := bc.svc.ListMovableWindows(sessionID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if wins == nil {
			wins = []MovableWindow{}
		}
		writeJSON(w, http.StatusOK, wins)

	case len(parts) == 2 && action == "move":
		var body struct {
			WindowID int   `json:"windowId"`
			PID      int32 `json:"pid"`
		}
		if !decodeJSON(w, r, http.MethodPost, &body) {
			return
		}
		st, err := bc.svc.MoveWindow(body.WindowID, body.PID, sessionID)
		writeStateOrErr(w, st, err)

	case len(parts) == 2 && action == "popout":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		st, err := bc.svc.OpenPopout(sessionID)
		writeStateOrErr(w, st, err)

	case len(parts) == 3 && action == "popout" && parts[2] == "floating":
		var body struct {
			Floating bool `json:"floating"`
		}
		if !decodeJSON(w, r, http.MethodPost, &body) {
			return
		}
		if err := bc.svc.SetPopoutFloating(sessionID, body.Floating); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown display endpoint"})
	}
}

func (bc *bridgeContext) handleSetStreamSettings(w http.ResponseWriter, r *http.Request) {
	var body StreamSettings
	if !decodeJSON(w, r, http.MethodPost, &body) {
		return
	}
	st, err := bc.svc.SetStreamSettings(body)
	writeStateOrErr(w, st, err)
}

func (bc *bridgeContext) handleFocus(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SessionID string `json:"sessionId"`
	}
	if !decodeOptionalJSON(w, r, http.MethodPost, &body) {
		return
	}
	if err := bc.svc.FocusStudio(body.SessionID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (bc *bridgeContext) handleSetAppearance(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Appearance Appearance `json:"appearance"`
	}
	if !decodeJSON(w, r, http.MethodPost, &body) {
		return
	}
	st, err := bc.svc.SetAppearance(body.Appearance)
	writeStateOrErr(w, st, err)
}

func (bc *bridgeContext) handleSetLanguage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Language Language `json:"language"`
	}
	if !decodeJSON(w, r, http.MethodPost, &body) {
		return
	}
	st, err := bc.svc.SetLanguage(body.Language)
	writeStateOrErr(w, st, err)
}

func (bc *bridgeContext) handleRequestPermission(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind string `json:"kind"`
	}
	if !decodeJSON(w, r, http.MethodPost, &body) {
		return
	}
	st, err := bc.svc.RequestPermission(PermissionKind(body.Kind))
	writeStateOrErr(w, st, err)
}

func (bc *bridgeContext) handleOpenSystemSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind string `json:"kind"`
	}
	if !decodeJSON(w, r, http.MethodPost, &body) {
		return
	}
	if err := bc.svc.OpenSystemSettings(PermissionKind(body.Kind)); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (bc *bridgeContext) handleRestartService(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	st, err := bc.svc.RestartService()
	writeStateOrErr(w, st, err)
}

func (bc *bridgeContext) handleClipboard(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !decodeJSON(w, r, http.MethodPost, &body) {
		return
	}
	if err := bc.svc.CopyText(body.Text); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (bc *bridgeContext) handleSetActiveView(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode              LayoutMode `json:"mode"`
		SelectedSessionID string     `json:"selectedSessionId"`
		SidebarOpen       bool       `json:"sidebarOpen"`
	}
	if !decodeJSON(w, r, http.MethodPost, &body) {
		return
	}
	if err := bc.svc.SetActiveView(body.Mode, body.SelectedSessionID, body.SidebarOpen); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (bc *bridgeContext) handlePreviewFrame(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	rawID := strings.TrimPrefix(r.URL.Path, "/api/preview/frame/")
	sessionID, err := url.PathUnescape(strings.Trim(rawID, "/"))
	if err != nil || sessionID == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	data, meta, ok := LatestPreviewFrame(bc.svc, sessionID)
	if !ok || len(data) == 0 {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	ct := meta.ContentType
	if ct == "" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Seq", strconv.FormatUint(meta.Seq, 10))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (bc *bridgeContext) handleSSEEvents(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	if bc.sseCount.Add(1) > maxSSEClients {
		bc.sseCount.Add(-1)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "too many SSE subscribers"})
		return
	}
	defer bc.sseCount.Add(-1)

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	stateCh := make(chan []byte, 8)
	frameCh := make(chan []byte, 16)
	unsubState := SubscribeRawState(bc.svc, func(frame []byte) {
		enqueueLatest(stateCh, frame)
	})
	defer unsubState()
	unsubFrame := SubscribeRawFrame(bc.svc, func(frame []byte) {
		enqueueLatest(frameCh, frame)
	})
	defer unsubFrame()

	if data, err := json.Marshal(bc.svc.GetState()); err == nil {
		if !writeSSEFrame(w, flusher, rc, encodeSSEEvent("stateUpdated", data)) {
			return
		}
	}

	ping := time.NewTicker(ssePingInterval)
	defer ping.Stop()
	pingBytes := []byte(": ping\n\n")

	for {
		select {
		case <-r.Context().Done():
			return
		case <-bc.shutdownCh:
			return
		case <-ping.C:
			if !writeSSEFrame(w, flusher, rc, pingBytes) {
				return
			}
		case frame := <-stateCh:
			if !writeSSEFrame(w, flusher, rc, frame) {
				return
			}
		case frame := <-frameCh:
			if !writeSSEFrame(w, flusher, rc, frame) {
				return
			}
		}
	}
}

func (bc *bridgeContext) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	cleaned := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" {
		rel = "index.html"
	}
	absBase, err := filepath.Abs(bc.staticDir)
	if err != nil {
		http.Error(w, "invalid static dir", http.StatusInternalServerError)
		return
	}
	candidate := filepath.Join(absBase, filepath.FromSlash(rel))
	if !strings.HasPrefix(candidate, absBase+string(os.PathSeparator)) && candidate != absBase {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	info, statErr := os.Stat(candidate)
	if statErr != nil || info.IsDir() {
		// SPA fallback to index.html for client-side routes without file extensions.
		if path.Ext(rel) == "" {
			http.ServeFile(w, r, filepath.Join(absBase, "index.html"))
			return
		}
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, candidate)
}

// ServeHTTPBridge serves StudioService over loopback HTTP/SSE until ctx is cancelled.
func ServeHTTPBridge(ctx context.Context, addr string, svc *StudioService) error {
	return ServeHTTPBridgeWithOptions(ctx, addr, svc, BridgeOptions{
		Token:     strings.TrimSpace(os.Getenv("AGENTSCREEN_BRIDGE_TOKEN")),
		StaticDir: strings.TrimSpace(os.Getenv("AGENTSCREEN_STATIC_DIR")),
	})
}

// ServeHTTPBridgeWithOptions serves StudioService over loopback HTTP/SSE with explicit options.
func ServeHTTPBridgeWithOptions(ctx context.Context, addr string, svc *StudioService, opts BridgeOptions) error {
	if !isLoopbackAddr(addr) {
		return fmt.Errorf("headless bridge must bind to loopback (127.0.0.1, ::1, or localhost), refusing %q", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen headless bridge %s: %w", addr, err)
	}

	shutdownCh := make(chan struct{})
	srv := &http.Server{
		Handler:           newHTTPBridgeHandlerInternal(svc, opts, shutdownCh),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()
	fmt.Printf("agentscreen headless bridge listening on http://%s\n", ln.Addr().String())

	select {
	case <-ctx.Done():
		close(shutdownCh)
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		close(shutdownCh)
		return err
	}
}

// --- Security & encoding helpers ---

func enqueueLatest(ch chan []byte, frame []byte) {
	select {
	case ch <- frame:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- frame:
	default:
	}
}

func writeSSEFrame(w http.ResponseWriter, flusher http.Flusher, rc *http.ResponseController, payload []byte) bool {
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := w.Write(payload)
	if err == nil {
		flusher.Flush()
	}
	_ = rc.SetWriteDeadline(time.Time{})
	return err == nil
}

func applyBridgeOriginCheck(w http.ResponseWriter, r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))

	if origin != "" {
		if !isAllowedLocalOrigin(origin) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden cross-origin request"})
			return false
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		return true
	}
	if fetchSite == "cross-site" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden cross-site request"})
		return false
	}
	return true
}

func isLoopbackHostHeader(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return false
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	}
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isAllowedLocalOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func checkBridgeToken(r *http.Request, expected string) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	var candidate string
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		candidate = strings.TrimSpace(auth[7:])
	} else if r.URL.Path == "/api/events" || strings.HasPrefix(r.URL.Path, "/api/preview/frame/") {
		candidate = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if len(candidate) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(expected)) == 1
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": fmt.Sprintf("method not allowed; use %s", method)})
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, method string, dst any) bool {
	if !requireMethod(w, r, method) {
		return false
	}
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if ct == "" || !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json"})
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBridgeBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body exceeds 1 MiB limit"})
			return false
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return false
	}
	return true
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, method string, dst any) bool {
	if !requireMethod(w, r, method) {
		return false
	}
	if r.Body == nil || r.ContentLength == 0 {
		return true
	}
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json"})
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBridgeBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body exceeds 1 MiB limit"})
			return false
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeStateOrErr(w http.ResponseWriter, st StudioState, err error) {
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}
