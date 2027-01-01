package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/Bistutu/AgentScreen/internal/stream"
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
	_, jpegSeq := waitForFrame(t, svc, created.ID, 3*time.Second)
	frameURL := fmt.Sprintf("http://127.0.0.1:17866/api/preview/frame/%s?seq=1&token=secret-tok", created.ID)
	req = httptest.NewRequest(http.MethodGet, frameURL, nil)
	rec = serveReq(req)
	ct := rec.Header().Get("Content-Type")
	cc := rec.Header().Get("Cache-Control")
	if rec.Code != http.StatusOK || ct != "image/jpeg" || cc != "no-store" || rec.Body.Len() == 0 {
		t.Fatalf("unexpected frame response: status=%d ct=%q cc=%q len=%d", rec.Code, ct, cc, rec.Body.Len())
	}

	// ASPF v1 binary preview returns application/octet-stream + X-Frame-Encoding + 204 when unchanged.
	aspfURL := fmt.Sprintf("http://127.0.0.1:17866/api/preview/frame/%s?fmt=aspf&base=0&token=secret-tok", created.ID)
	req = httptest.NewRequest(http.MethodGet, aspfURL, nil)
	rec = serveReq(req)
	aspfSeq := rec.Header().Get("X-Frame-Seq")
	aspfEnc := rec.Header().Get("X-Frame-Encoding")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/octet-stream" ||
		aspfSeq == "" || (aspfEnc != "keyframe" && aspfEnc != "delta") ||
		rec.Body.Len() < 16 || string(rec.Body.Bytes()[:4]) != "ASPF" {
		t.Fatalf("unexpected ASPF response: status=%d ct=%q seq=%q enc=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), aspfSeq, aspfEnc, rec.Body.Len())
	}
	// Matching base returns 204 No Content with X-Frame-Seq (retry if 30fps mock advanced between requests).
	matched204 := false
	for attempt := 0; attempt < 5; attempt++ {
		unchangedURL := fmt.Sprintf("http://127.0.0.1:17866/api/preview/frame/%s?fmt=aspf&base=%s&token=secret-tok", created.ID, aspfSeq)
		req = httptest.NewRequest(http.MethodGet, unchangedURL, nil)
		rec = serveReq(req)
		if rec.Code == http.StatusNoContent {
			if rec.Body.Len() != 0 || rec.Header().Get("X-Frame-Seq") != aspfSeq {
				t.Fatalf("expected empty 204 with X-Frame-Seq=%s (jpegSeq=%d), got seq=%q len=%d", aspfSeq, jpegSeq, rec.Header().Get("X-Frame-Seq"), rec.Body.Len())
			}
			matched204 = true
			break
		}
		if rec.Code == http.StatusOK && rec.Header().Get("X-Frame-Seq") != aspfSeq {
			aspfSeq = rec.Header().Get("X-Frame-Seq")
			continue
		}
		t.Fatalf("expected 204 No Content for matching base=%s (jpegSeq=%d), got status=%d seq=%q len=%d", aspfSeq, jpegSeq, rec.Code, rec.Header().Get("X-Frame-Seq"), rec.Body.Len())
	}
	if !matched204 {
		t.Fatalf("never observed 204 No Content for matching base within 5 attempts (last seq=%s)", aspfSeq)
	}
	// HEAD request returns headers with empty body.
	req = httptest.NewRequest(http.MethodHead, aspfURL, nil)
	rec = serveReq(req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("unexpected HEAD ASPF response: status=%d ct=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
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

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

type flakySubClient struct {
	displaycore.DisplayClient
	subCalls atomic.Int32
	listRev  atomic.Uint64
	lastSave atomic.Value
}

func (c *flakySubClient) List(_ context.Context, _ bool) ([]displaycore.DisplaySession, uint64, error) {
	return []displaycore.DisplaySession{}, c.listRev.Load(), nil
}

func (c *flakySubClient) Doctor(_ context.Context) (displaycore.DisplayDoctor, error) {
	return displaycore.DisplayDoctor{Backend: displaycore.BackendMock}, nil
}

func (c *flakySubClient) Subscribe(ctx context.Context) (<-chan displaycore.DisplayEvent, <-chan error) {
	n := c.subCalls.Add(1)
	evCh := make(chan displaycore.DisplayEvent, 1)
	errCh := make(chan error, 1)
	go func() {
		defer close(evCh)
		defer close(errCh)
		if n == 1 {
			errCh <- errors.New("simulated EOF")
			return
		}
		evCh <- displaycore.DisplayEvent{
			Kind:     displaycore.EventSnapshot,
			Revision: 501,
			Sessions: []displaycore.DisplaySession{},
		}
		<-ctx.Done()
	}()
	return evCh, errCh
}

func (c *flakySubClient) Screenshot(_ context.Context, _ string, outputPath *string) (displaycore.DisplayResponse, error) {
	if outputPath != nil {
		c.lastSave.Store(*outputPath)
	}
	return displaycore.DisplayResponse{}, errors.New("stop")
}

func TestContractCPersistTTLAndViewState(t *testing.T) {
	clk := &fakeClock{now: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	svc := newTestStudioService(t, ServiceOptions{Clock: clk})

	// Explicit zero or negative TTL must fail with CodeInvalidInput.
	for _, bad := range []int{0, -10} {
		v := bad
		if _, err := svc.CreateDisplay(CreateDisplayRequest{Width: 1280, Height: 720, TTLSeconds: &v}); err == nil {
			t.Fatalf("expected error for ttlSeconds=%d", bad)
		} else if df, ok := displaycore.AsFailure(err); !ok || df.Code != displaycore.CodeInvalidInput {
			t.Fatalf("expected CodeInvalidInput for ttlSeconds=%d, got %v", bad, err)
		}
	}

	// Persist: true creates an unlimited session (expiresAt == nil).
	persisted, err := svc.CreateDisplay(CreateDisplayRequest{Name: "Persist", Width: 1280, Height: 720, Persist: true})
	if err != nil {
		t.Fatalf("CreateDisplay persist: %v", err)
	}
	if persisted.ExpiresAt != nil {
		t.Fatalf("expected nil ExpiresAt for Persist:true, got %v", *persisted.ExpiresAt)
	}

	// RecreateDisplay preserves Persist: true.
	recreated, err := svc.RecreateDisplay(persisted.ID)
	if err != nil {
		t.Fatalf("RecreateDisplay persist: %v", err)
	}
	if recreated.ExpiresAt != nil {
		t.Fatalf("expected nil ExpiresAt after RecreateDisplay of persistent session, got %v", *recreated.ExpiresAt)
	}

	// FocusStudio preserves SidebarOpen and reflects in StudioState.
	if err := svc.SetActiveView(LayoutWall, recreated.ID, false); err != nil {
		t.Fatalf("SetActiveView: %v", err)
	}
	var focused string
	SetFocusStudioCallback(svc, func(sid string) { focused = sid })
	if err := svc.FocusStudio(recreated.ID); err != nil {
		t.Fatalf("FocusStudio: %v", err)
	}
	st := svc.GetState()
	if focused != recreated.ID || st.SelectedSessionID != recreated.ID || st.LayoutMode != LayoutStage || st.SidebarOpen {
		t.Fatalf("unexpected view state after FocusStudio: focused=%q state={sel:%q mode:%q sidebar:%v}", focused, st.SelectedSessionID, st.LayoutMode, st.SidebarOpen)
	}

	// Unknown ID validation in SetPaused & SetPopoutVisible.
	if _, err := svc.SetPaused("no-such-session", true); err == nil {
		t.Fatal("expected error calling SetPaused on unknown session")
	}
	SetPopoutVisible(svc, "no-such-session", true)
	if len(svc.GetState().PopoutSessionIDs) != 0 {
		t.Fatal("expected SetPopoutVisible to ignore unknown session")
	}

	// MoveWindow rejects non-positive PID.
	if _, err := svc.MoveWindow(0, 0, recreated.ID); err == nil {
		t.Fatal("expected error for MoveWindow with pid<=0")
	}

	// StartService rejects restarting a closed service.
	if err := CloseService(svc); err != nil {
		t.Fatalf("CloseService: %v", err)
	}
	if err := StartService(svc, context.Background()); err == nil {
		t.Fatal("expected StartService to reject closed service")
	}
}

func TestConfigSaveErrorSurfaced(t *testing.T) {
	// Point configDir at an existing regular file so MkdirAll fails deterministically.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	svc := newTestStudioService(t, ServiceOptions{ConfigDir: blocker})
	if _, err := svc.SetAppearance(AppearanceDark); err == nil {
		t.Fatal("expected SetAppearance to surface config save error")
	}
	if _, err := svc.SetLanguage(LanguageZhHans); err == nil {
		t.Fatal("expected SetLanguage to surface config save error")
	}
	if _, err := svc.SetStreamSettings(StreamSettings{FPS: 60}); err == nil {
		t.Fatal("expected SetStreamSettings to surface config save error")
	}
	// Failed save must not mutate in-memory state.
	st := svc.GetState()
	if st.Appearance != AppearanceSystem || st.Language != LanguageSystem || st.StreamSettings.FPS != 30 {
		t.Fatalf("in-memory state mutated despite save error: %+v", st)
	}
}

func TestEventSubscriptionReconnectAndMonotonicRevision(t *testing.T) {
	fc := &flakySubClient{}
	fc.listRev.Store(500)
	svc := newTestStudioService(t, ServiceOptions{Client: fc})

	// Wait for reconnect after first simulated EOF.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fc.subCalls.Load() >= 2 && svc.GetState().Connected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if fc.subCalls.Load() < 2 {
		t.Fatalf("expected event subscription reconnect, subCalls=%d", fc.subCalls.Load())
	}
	if !svc.GetState().Connected {
		t.Fatal("expected service connected after reconnect")
	}
	rev1 := svc.GetState().Revision
	fc.listRev.Store(2) // Lower daemon revision must not regress studioRevision.
	st2, err := svc.Refresh(false, false)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if st2.Revision <= rev1 {
		t.Fatalf("expected monotonic studioRevision > %d, got %d", rev1, st2.Revision)
	}
}

func TestHTTPBridgeEdgeCasesAndSymlinkSafety(t *testing.T) {
	staticDir := t.TempDir()
	outsideDir := t.TempDir()
	secretFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("ok-index"), 0o600); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := os.Symlink(secretFile, filepath.Join(staticDir, "leak.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	svc := newTestStudioService(t, ServiceOptions{})
	h := NewHTTPBridgeHandlerWithOptions(svc, BridgeOptions{StaticDir: staticDir})

	// Empty POST body must return 400 on mutation endpoints requiring JSON.
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17866/api/displays", nil)
	req.Host = "127.0.0.1:17866"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty JSON POST body, got %d", rec.Code)
	}

	// 127.0.0.2 loopback Origin must be allowed.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17866/health", nil)
	req.Host = "127.0.0.1:17866"
	req.Header.Set("Origin", "http://127.0.0.2:5173")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "http://127.0.0.2:5173" {
		t.Fatalf("expected 127.0.0.2 origin allowed, got %d %q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// Symlink escaping static dir must be blocked.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17866/leak.txt", nil)
	req.Host = "127.0.0.1:17866"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "TOP-SECRET") {
		t.Fatalf("expected symlink escape blocked with 403, got %d %q", rec.Code, rec.Body.String())
	}

	// ParsePreviewQuery checks.
	fmtName, base := ParsePreviewQuery(map[string][]string{"fmt": {"ASPF"}, "base": {"42"}})
	if fmtName != "aspf" || base != 42 {
		t.Fatalf("ParsePreviewQuery got (%q, %d), want (aspf, 42)", fmtName, base)
	}
	fmtName, base = ParsePreviewQuery(map[string][]string{"fmt": {"unknown"}, "base": {"bad"}})
	if fmtName != "jpeg" || base != 0 {
		t.Fatalf("ParsePreviewQuery fallback got (%q, %d), want (jpeg, 0)", fmtName, base)
	}
}

func TestEncodePreviewFrameSSEAndPrimarySelection(t *testing.T) {
	tick := PreviewFrameTick{
		SessionID:   "abc\"123\n",
		Seq:         77,
		Width:       1920,
		Height:      1080,
		TimestampMs: 1700000000123,
		ContentType: "application/octet-stream",
	}
	frame := encodePreviewFrameSSE(tick)
	if !strings.HasPrefix(string(frame), "event: previewFrame\ndata: ") || !strings.HasSuffix(string(frame), "\n\n") {
		t.Fatalf("unexpected SSE framing: %q", string(frame))
	}
	payload := strings.TrimSuffix(strings.TrimPrefix(string(frame), "event: previewFrame\ndata: "), "\n\n")
	var decoded PreviewFrameTick
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatalf("encodePreviewFrameSSE produced invalid JSON %q: %v", payload, err)
	}
	if decoded != tick {
		t.Fatalf("SSE round-trip mismatch: got %+v, want %+v", decoded, tick)
	}

	// When SelectedSessionID == "", only the resolved primary session captures at Stage FPS.
	svc := newTestStudioService(t, ServiceOptions{})
	s1, err := svc.CreateDisplay(CreateDisplayRequest{Name: "One", Width: 1280, Height: 720})
	if err != nil {
		t.Fatalf("CreateDisplay s1: %v", err)
	}
	s2, err := svc.CreateDisplay(CreateDisplayRequest{Name: "Two", Width: 1280, Height: 720})
	if err != nil {
		t.Fatalf("CreateDisplay s2: %v", err)
	}
	if err := svc.SetActiveView(LayoutStage, "", true); err != nil {
		t.Fatalf("SetActiveView: %v", err)
	}
	m1, ok1 := StreamMetrics(svc, s1.ID)
	m2, ok2 := StreamMetrics(svc, s2.ID)
	if !ok1 || !ok2 || !((m1.AppliedFPS == 30 && m2.AppliedFPS == 2) || (m1.AppliedFPS == 2 && m2.AppliedFPS == 30)) {
		t.Fatalf("expected exactly one primary display at 30fps and secondary at 2fps, got ok=(%v,%v) m1=%d m2=%d", ok1, ok2, m1.AppliedFPS, m2.AppliedFPS)
	}

	// Concurrent frame tick + snapshot reads under -race.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := uint64(1); j <= 200; j++ {
				svc.handleFrameTick(stream.FrameMeta{
					SessionID:   s1.ID,
					Seq:         j,
					Width:       1280,
					Height:      720,
					Timestamp:   time.Now(),
					ContentType: "application/octet-stream",
				})
				if j%25 == 0 {
					_ = svc.GetState()
				}
			}
		}(i)
	}
	wg.Wait()
	if got := svc.GetState().FrameSeqs[s1.ID]; got != 200 {
		t.Fatalf("expected final frameSeq=200, got %d", got)
	}
}

func TestSaveScreenshotPassesTargetPath(t *testing.T) {
	fc := &flakySubClient{}
	svc := newTestStudioService(t, ServiceOptions{
		Client: fc,
		Clock:  &fakeClock{now: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)},
	})
	// Seed a session in memory so SaveScreenshot proceeds to client.Screenshot.
	svc.mu.Lock()
	svc.sessions = []displaycore.DisplaySession{{
		ID:   "s-disk",
		Name: "DiskShot",
		Size: geometry.Size{Width: 1280, Height: 720},
	}}
	svc.mu.Unlock()
	_, _ = svc.SaveScreenshot("s-disk")
	got, _ := fc.lastSave.Load().(string)
	if got == "" || !strings.HasSuffix(got, ".png") {
		t.Fatalf("expected SaveScreenshot to pass non-empty .png targetPath to client, got %q", got)
	}
}
