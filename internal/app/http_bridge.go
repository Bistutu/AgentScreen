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
	jsonRequestTimeout = 30 * time.Second
	previewFormatASPF  = "aspf"
	previewFormatJPEG  = "jpeg"
)

// BridgeOptions configures the loopback HTTP/SSE bridge server.
type BridgeOptions struct {
	Token     string
	StaticDir string
}

type bridgeContext struct {
	svc         *StudioService
	bridgeToken string
	staticDir   string // pre-resolved canonical absolute path (empty if disabled)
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
	var resolvedStatic string
	if raw := strings.TrimSpace(opts.StaticDir); raw != "" {
		if abs, err := filepath.Abs(raw); err == nil {
			if eval, err := filepath.EvalSymlinks(abs); err == nil {
				resolvedStatic = eval
			} else {
				resolvedStatic = abs
			}
		}
	}
	bc := &bridgeContext{
		svc:         svc,
		bridgeToken: strings.TrimSpace(opts.Token),
		staticDir:   resolvedStatic,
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
			deadline := time.Now().Add(jsonRequestTimeout)
			_ = rc.SetReadDeadline(deadline)
			_ = rc.SetWriteDeadline(deadline)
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
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/api/displays/")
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
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed; use GET or HEAD"})
		return
	}
	rawID := strings.TrimPrefix(r.URL.EscapedPath(), "/api/preview/frame/")
	rawID = strings.Trim(rawID, "/")
	if rawID == "" || strings.Contains(rawID, "/") {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	sessionID, err := url.PathUnescape(rawID)
	if err != nil || strings.TrimSpace(sessionID) == "" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	format, baseSeq := ParsePreviewQuery(r.URL.Query())
	data, meta, encoding, unchanged, release, ok := LatestPreviewPacketPinned(bc.svc, sessionID, baseSeq, format)
	if release != nil {
		defer release()
	}
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Seq", strconv.FormatUint(meta.Seq, 10))
	if unchanged {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(data) == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	ct := meta.ContentType
	if encoding == "keyframe" || encoding == "delta" {
		ct = "application/octet-stream"
	} else if ct == "" {
		ct = "image/jpeg"
	}
	if encoding != "" {
		w.Header().Set("X-Frame-Encoding", encoding)
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

// ParsePreviewQuery parses optional fmt ("aspf" | "jpeg") and base (uint64) query parameters.
func ParsePreviewQuery(q url.Values) (format string, baseSeq uint64) {
	switch strings.ToLower(strings.TrimSpace(q.Get("fmt"))) {
	case previewFormatASPF:
		format = previewFormatASPF
	case previewFormatJPEG:
		format = previewFormatJPEG
	default:
		format = previewFormatJPEG
	}
	if rawBase := strings.TrimSpace(q.Get("base")); rawBase != "" {
		if parsed, err := strconv.ParseUint(rawBase, 10, 64); err == nil {
			baseSeq = parsed
		}
	}
	return format, baseSeq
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
	if bc.staticDir == "" {
		http.NotFound(w, r)
		return
	}
	cleaned := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" {
		rel = "index.html"
	}
	candidate := filepath.Join(bc.staticDir, filepath.FromSlash(rel))
	if !isWithinDir(bc.staticDir, candidate) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	info, statErr := os.Stat(candidate)
	if statErr != nil || info.IsDir() {
		// SPA fallback to index.html for client-side routes without file extensions.
		if path.Ext(rel) == "" {
			idx := filepath.Join(bc.staticDir, "index.html")
			resolvedIdx, err := filepath.EvalSymlinks(idx)
			if err != nil || !isWithinDir(bc.staticDir, resolvedIdx) {
				http.NotFound(w, r)
				return
			}
			http.ServeFile(w, r, resolvedIdx)
			return
		}
		http.NotFound(w, r)
		return
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil || !isWithinDir(bc.staticDir, resolved) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	http.ServeFile(w, r, resolved)
}

func isWithinDir(base, target string) bool {
	if target == base {
		return true
	}
	sep := string(os.PathSeparator)
	if !strings.HasSuffix(base, sep) {
		base += sep
	}
	return strings.HasPrefix(target, base)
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

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackHostHeader(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return false
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	}
	return isLoopbackHost(h)
}

func isAllowedLocalOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	return isLoopbackHost(host)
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
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "request body is required"})
			return false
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
