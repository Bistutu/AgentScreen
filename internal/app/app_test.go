package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

func newTestStudioService(t *testing.T, opts ServiceOptions) *StudioService {
	t.Helper()
	t.Setenv("AGENTSCREEN_BACKEND", "mock")
	t.Setenv("AGENTSCREEN_ALLOW_REAL_DISPLAY", "0")
	if opts.ConfigDir == "" {
		opts.ConfigDir = t.TempDir()
	}
	if opts.SaveDir == "" {
		opts.SaveDir = t.TempDir()
	}
	opts.Backend = displaycore.BackendMock
	opts.Direct = true
	opts.Headless = true
	opts.EmitMyGoEvents = false

	svc, err := NewStudioService(opts)
	if err != nil {
		t.Fatalf("NewStudioService: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := StartService(svc, ctx); err != nil {
		cancel()
		t.Fatalf("StartService: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = CloseService(svc)
	})
	return svc
}

func waitForFrame(t *testing.T, svc *StudioService, sessionID string, timeout time.Duration) ([]byte, uint64) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, meta, ok := LatestPreviewFrame(svc, sessionID); ok && len(data) > 0 {
			return data, meta.Seq
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for preview frame for session %s", sessionID)
	return nil, 0
}

func TestPreferencesAtomicPersistence(t *testing.T) {
	cfgDir := t.TempDir()
	svc := newTestStudioService(t, ServiceOptions{ConfigDir: cfgDir})

	var themeSeen atomic.Value
	SetThemeSyncCallback(svc, func(a Appearance) { themeSeen.Store(a) })

	st, err := svc.SetAppearance(AppearanceDark)
	if err != nil {
		t.Fatalf("SetAppearance: %v", err)
	}
	if st.Appearance != AppearanceDark {
		t.Fatalf("got appearance %q, want dark", st.Appearance)
	}
	if got, _ := themeSeen.Load().(Appearance); got != AppearanceDark {
		t.Fatalf("theme callback got %q, want dark", got)
	}

	st, err = svc.SetLanguage(LanguageZhHans)
	if err != nil {
		t.Fatalf("SetLanguage: %v", err)
	}
	if st.Language != LanguageZhHans {
		t.Fatalf("got language %q, want zh-Hans", st.Language)
	}

	st, err = svc.SetStreamSettings(StreamSettings{FPS: 60, NativeSize: true, ShowsCursor: false, Paused: false})
	if err != nil {
		t.Fatalf("SetStreamSettings: %v", err)
	}
	if st.StreamSettings.FPS != 60 || !st.StreamSettings.NativeSize || st.StreamSettings.ShowsCursor {
		t.Fatalf("unexpected stream settings: %+v", st.StreamSettings)
	}

	// Verify studio.json exists with 0600 permissions and reloads cleanly in a new instance.
	info, err := os.Stat(filepath.Join(cfgDir, studioConfigFilename))
	if err != nil {
		t.Fatalf("stat studio.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("studio.json perm = %o, want 0600", info.Mode().Perm())
	}

	svc2 := newTestStudioService(t, ServiceOptions{ConfigDir: cfgDir})
	st2 := svc2.GetState()
	if st2.Appearance != AppearanceDark || st2.Language != LanguageZhHans || st2.StreamSettings.FPS != 60 {
		t.Fatalf("reloaded prefs mismatch: %+v", st2)
	}
}

func TestStudioServiceFullLifecycle(t *testing.T) {
	var copiedPNG []byte
	var copiedText string
	var revealedPath string
	var openedSettings string
	var popoutOpened string
	var popoutClosed []string
	var floatingSet atomic.Bool

	svc := newTestStudioService(t, ServiceOptions{
		Hooks: PlatformHooks{
			CopyPNGToClipboard: func(data []byte) error {
				copiedPNG = append([]byte(nil), data...)
				return nil
			},
			CopyTextToClipboard: func(text string) error {
				copiedText = text
				return nil
			},
			RevealInFinder: func(path string) error {
				revealedPath = path
				return nil
			},
			OpenSystemSettings: func(kind displaycore.PermissionKind) error {
				openedSettings = string(kind)
				return nil
			},
		},
	})
	SetPopoutCallbacks(svc,
		func(id string) { popoutOpened = id },
		func(id string) { popoutClosed = append(popoutClosed, id) },
		func(_ string, floating bool) { floatingSet.Store(floating) },
	)

	sess, err := svc.CreateDisplay(CreateDisplayRequest{
		Name:   "QA Main",
		Width:  1920,
		Height: 1080,
		HiDPI:  true,
	})
	if err != nil {
		t.Fatalf("CreateDisplay: %v", err)
	}
	if !sess.Online || !sess.HiDPI || sess.Size.Width != 1920 || sess.Size.Height != 1080 {
		t.Fatalf("unexpected created session: %+v", sess)
	}

	// Renew display lease.
	renewed, err := svc.RenewDisplay(sess.ID, 600)
	if err != nil {
		t.Fatalf("RenewDisplay: %v", err)
	}
	if renewed.ExpiresAt == nil {
		t.Fatalf("expected expiresAt after renew")
	}

	// Screenshot save + copy.
	saveRes, err := svc.SaveScreenshot(sess.ID)
	if err != nil {
		t.Fatalf("SaveScreenshot: %v", err)
	}
	if saveRes.SavedPath == "" || saveRes.Bytes <= 0 || saveRes.SHA256 == "" {
		t.Fatalf("unexpected save result: %+v", saveRes)
	}
	if revealedPath != saveRes.SavedPath {
		t.Fatalf("RevealInFinder got %q, want %q", revealedPath, saveRes.SavedPath)
	}
	rawSaved, err := os.ReadFile(saveRes.SavedPath)
	if err != nil {
		t.Fatalf("read saved screenshot: %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(rawSaved)); err != nil {
		t.Fatalf("saved file is not valid PNG: %v", err)
	}

	copyRes, err := svc.CopyScreenshot(sess.ID)
	if err != nil {
		t.Fatalf("CopyScreenshot: %v", err)
	}
	if !copyRes.Copied || len(copiedPNG) == 0 {
		t.Fatalf("expected clipboard PNG copy, got %+v (len=%d)", copyRes, len(copiedPNG))
	}

	// Movable windows + move (mock pre-seeded PID 1001).
	wins, err := svc.ListMovableWindows(sess.ID)
	if err != nil {
		t.Fatalf("ListMovableWindows: %v", err)
	}
	if len(wins) == 0 {
		t.Fatalf("expected mock movable windows")
	}
	if _, err := svc.MoveWindow(wins[0].ID, wins[0].PID, sess.ID); err != nil {
		t.Fatalf("MoveWindow: %v", err)
	}

	// Popout + floating + focus + copy text + settings + permission.
	st, err := svc.OpenPopout(sess.ID)
	if err != nil {
		t.Fatalf("OpenPopout: %v", err)
	}
	if popoutOpened != sess.ID || len(st.PopoutSessionIDs) != 1 {
		t.Fatalf("popout not opened: %q %+v", popoutOpened, st.PopoutSessionIDs)
	}
	if err := svc.SetPopoutFloating(sess.ID, true); err != nil || !floatingSet.Load() {
		t.Fatalf("SetPopoutFloating failed")
	}
	if err := svc.FocusStudio(sess.ID); err != nil {
		t.Fatalf("FocusStudio: %v", err)
	}
	if err := svc.CopyText("hello"); err != nil || copiedText != "hello" {
		t.Fatalf("CopyText failed: %q %v", copiedText, err)
	}
	if err := svc.OpenSystemSettings("screen_recording"); err != nil || openedSettings != "screen_recording" {
		t.Fatalf("OpenSystemSettings failed: %q %v", openedSettings, err)
	}
	if _, err := svc.RequestPermission("accessibility"); err != nil {
		t.Fatalf("RequestPermission: %v", err)
	}

	// Recreate display.
	recreated, err := svc.RecreateDisplay(sess.ID)
	if err != nil {
		t.Fatalf("RecreateDisplay: %v", err)
	}
	if recreated.ID == sess.ID {
		t.Fatalf("expected new session ID after recreate")
	}

	// Close display closes associated state & popout cleanly.
	_, err = svc.CloseDisplay(recreated.ID)
	if err != nil {
		t.Fatalf("CloseDisplay: %v", err)
	}
	if len(popoutClosed) < 2 || popoutClosed[0] != sess.ID || popoutClosed[1] != recreated.ID {
		t.Fatalf("expected popouts closed [%s, %s], got %v", sess.ID, recreated.ID, popoutClosed)
	}
	if len(svc.GetState().Sessions) != 0 {
		t.Fatalf("expected 0 sessions after close")
	}
}

func TestStreamHubDynamicSinksAndVisibility(t *testing.T) {
	svc := newTestStudioService(t, ServiceOptions{})
	s1, err := svc.CreateDisplay(CreateDisplayRequest{Name: "Stage", Width: 1280, Height: 720})
	if err != nil {
		t.Fatalf("CreateDisplay s1: %v", err)
	}
	s2, err := svc.CreateDisplay(CreateDisplayRequest{Name: "Side", Width: 1080, Height: 1920})
	if err != nil {
		t.Fatalf("CreateDisplay s2: %v", err)
	}

	// Select s1 in Stage view with sidebar open.
	if err := svc.SetActiveView(LayoutStage, s1.ID, true); err != nil {
		t.Fatalf("SetActiveView: %v", err)
	}
	jpegBytes, _ := waitForFrame(t, svc, s1.ID, 3*time.Second)
	if _, err := jpeg.Decode(bytes.NewReader(jpegBytes)); err != nil {
		t.Fatalf("preview frame is not valid JPEG: %v", err)
	}
	m1, ok := StreamMetrics(svc, s1.ID)
	if !ok || !m1.Active || m1.AppliedFPS != 30 {
		t.Fatalf("expected s1 stage active@30fps, got %+v", m1)
	}
	m2, ok := StreamMetrics(svc, s2.ID)
	if !ok || !m2.Active || m2.AppliedFPS != 2 {
		t.Fatalf("expected s2 sidebar active@2fps, got %+v", m2)
	}

	// Switch to Wall view: both should throttle to 12fps / max edge 960.
	if err := svc.SetActiveView(LayoutWall, s1.ID, true); err != nil {
		t.Fatalf("SetActiveView wall: %v", err)
	}
	m1, _ = StreamMetrics(svc, s1.ID)
	if m1.AppliedFPS != 12 || m1.AppliedWidth > 960 {
		t.Fatalf("expected wall 12fps <=960px, got %+v", m1)
	}

	// Hide main window -> immediately stops capture and clears buffers.
	SetWindowVisible(svc, false)
	m1, _ = StreamMetrics(svc, s1.ID)
	if m1.Active {
		t.Fatalf("expected s1 inactive when window hidden")
	}
	if _, _, hasFrame := LatestPreviewFrame(svc, s1.ID); hasFrame {
		t.Fatalf("expected s1 frame buffer cleared when hidden")
	}

	// Popout keeps s1 streaming while main window remains hidden.
	SetPopoutVisible(svc, s1.ID, true)
	waitForFrame(t, svc, s1.ID, 3*time.Second)
	m1, _ = StreamMetrics(svc, s1.ID)
	if !m1.Active || m1.AppliedFPS != 30 {
		t.Fatalf("expected s1 popout active while main window hidden, got %+v", m1)
	}

	// Pausing immediately stops capture and clears buffer.
	if _, err := svc.SetPaused(s1.ID, true); err != nil {
		t.Fatalf("SetPaused: %v", err)
	}
	m1, _ = StreamMetrics(svc, s1.ID)
	if m1.Active || !m1.Paused {
		t.Fatalf("expected s1 paused & inactive, got %+v", m1)
	}
	if _, _, hasFrame := LatestPreviewFrame(svc, s1.ID); hasFrame {
		t.Fatalf("expected s1 frame buffer cleared when paused")
	}
}

func TestHTTPBridgeSecurityRoutesSSEAndStatic(t *testing.T) {
	staticDir := t.TempDir()
	indexHTML := "<!doctype html><html><body>agentscreen-spa</body></html>"
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte(indexHTML), 0o600); err != nil {
		t.Fatalf("write index.html: %v", err)
	}

	svc := newTestStudioService(t, ServiceOptions{})
	handler := NewHTTPBridgeHandlerWithOptions(svc, BridgeOptions{
		Token:     "secret-tok",
		StaticDir: staticDir,
	})
	serveReq := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		if req.Host == "" {
			req.Host = "127.0.0.1:17866"
		}
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Non-loopback Host rejected.
	req := httptest.NewRequest(http.MethodGet, "http://evil.example.com/api/state", nil)
	req.Host = "evil.example.com"
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec := serveReq(req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback Host, got %d", rec.Code)
	}

	// Cross-origin rejected.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17866/api/state", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = serveReq(req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin, got %d", rec.Code)
	}

	// Missing Bearer token rejected on /api/state, allowed on /health and static /.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17866/api/state", nil)
	if rec = serveReq(req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17866/health", nil)
	if rec = serveReq(req); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /health, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17866/", nil)
	if rec = serveReq(req); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "agentscreen-spa") {
		t.Fatalf("expected 200 SPA index on /, got %d %q", rec.Code, rec.Body.String())
	}

	// Path traversal blocked.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17866/../../etc/passwd", nil)
	rec = serveReq(req)
	if strings.Contains(rec.Body.String(), "root:") {
		t.Fatalf("path traversal leaked content!")
	}

	// Create display via REST.
	body, _ := json.Marshal(CreateDisplayRequest{Name: "HTTP Display", Width: 1280, Height: 720, HiDPI: false})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17866/api/displays", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = serveReq(req)
	var created DisplaySession
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if rec.Code != http.StatusOK || created.ID == "" {
		t.Fatalf("POST /api/displays failed: status=%d session=%+v", rec.Code, created)
	}

	// Preview frame endpoint returns binary JPEG with Cache-Control: no-store using ?token=.
	waitForFrame(t, svc, created.ID, 3*time.Second)
	frameURL := fmt.Sprintf("http://127.0.0.1:17866/api/preview/frame/%s?seq=1&token=secret-tok", created.ID)
	req = httptest.NewRequest(http.MethodGet, frameURL, nil)
	rec = serveReq(req)
	ct := rec.Header().Get("Content-Type")
	cc := rec.Header().Get("Cache-Control")
	if rec.Code != http.StatusOK || ct != "image/jpeg" || cc != "no-store" || rec.Body.Len() == 0 {
		t.Fatalf("unexpected frame response: status=%d ct=%q cc=%q len=%d", rec.Code, ct, cc, rec.Body.Len())
	}

	// SSE endpoint emits initial stateUpdated event.
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelSSE()
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17866/api/events?token=secret-tok", nil).WithContext(sseCtx)
	sseRec := httptest.NewRecorder()
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancelSSE()
	}()
	handler.ServeHTTP(sseRec, req)
	if !strings.Contains(sseRec.Body.String(), "event: stateUpdated") {
		t.Fatalf("expected initial stateUpdated SSE event, got %q", sseRec.Body.String())
	}

	// Delete display via REST.
	req = httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:17866/api/displays/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = serveReq(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", rec.Code)
	}

	// ServeHTTPBridgeWithOptions refuses non-loopback listen addresses.
	if err := ServeHTTPBridgeWithOptions(context.Background(), "0.0.0.0:17899", svc, BridgeOptions{}); err == nil {
		t.Fatalf("expected error refusing non-loopback bind address")
	}
}
