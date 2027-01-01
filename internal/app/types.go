package app

import (
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/egoist/mygo"
)

// Typed MyGo events emitted to the Vue frontend.
// Declared at package level so `mygo generate` includes them in frontend/src/mygo.ts.
var (
	StateUpdatedEvent = mygo.NewEvent[StudioState]("stateUpdated")
	PreviewFrameEvent = mygo.NewEvent[PreviewFrameTick]("previewFrame")
)

// Appearance controls the light/dark Studio theme override.
type Appearance string

const (
	AppearanceSystem Appearance = "system"
	AppearanceLight  Appearance = "light"
	AppearanceDark   Appearance = "dark"
)

// Language controls the Studio UI localization preference.
type Language string

const (
	LanguageSystem Language = "system"
	LanguageEN     Language = "en"
	LanguageZhHans Language = "zh-Hans"
)

// LayoutMode identifies the active main view in Studio.
type LayoutMode string

const (
	LayoutStage LayoutMode = "stage"
	LayoutWall  LayoutMode = "wall"
)

// PixelSize holds integer pixel dimensions.
type PixelSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// DisplayRect holds integer screen coordinates.
type DisplayRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// BackendKind identifies the display runtime implementation.
type BackendKind string

const (
	BackendMacOS BackendKind = "macos"
	BackendMock  BackendKind = "mock"
)

// DisplayState describes the lifecycle state of a virtual display session.
type DisplayState string

const (
	DisplayStateCreating DisplayState = "creating"
	DisplayStateOnline   DisplayState = "online"
	DisplayStateOffline  DisplayState = "offline"
	DisplayStateExpiring DisplayState = "expiring"
	DisplayStateClosing  DisplayState = "closing"
)

// PermissionKind identifies an OS permission required by AgentScreen.
type PermissionKind string

const (
	PermissionScreenRecording PermissionKind = "screen_recording"
	PermissionAccessibility   PermissionKind = "accessibility"
)

// PermissionStatus describes the authorization state of a permission.
type PermissionStatus string

const (
	PermissionGranted      PermissionStatus = "granted"
	PermissionDenied       PermissionStatus = "denied"
	PermissionNeedsRestart PermissionStatus = "needs_restart"
	PermissionSimulated    PermissionStatus = "simulated"
)

// DisplaySession is the frontend-facing virtual display model.
type DisplaySession struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	DisplayID     uint32       `json:"displayID"`
	Size          PixelSize    `json:"size"`
	Bounds        *DisplayRect `json:"bounds,omitempty"`
	VisibleBounds *DisplayRect `json:"visibleBounds,omitempty"`
	ExpiresAt     *string      `json:"expiresAt,omitempty"`
	State         DisplayState `json:"state,omitempty"`
	ScaleFactor   *int         `json:"scaleFactor,omitempty"`
	CreatedAt     *string      `json:"createdAt,omitempty"`
	Backend       BackendKind  `json:"backend,omitempty"`
	Online        bool         `json:"online"`
	HiDPI         bool         `json:"hiDPI"`
}

// DisplayDoctor is the frontend-facing health & permission snapshot.
type DisplayDoctor struct {
	PID                     int32            `json:"pid"`
	Backend                 BackendKind      `json:"backend"`
	VirtualDisplayAvailable bool             `json:"virtualDisplayAvailable"`
	ScreenRecording         PermissionStatus `json:"screenRecording"`
	Accessibility           PermissionStatus `json:"accessibility"`
	ScreenRecordingGranted  bool             `json:"screenRecordingGranted"`
	AccessibilityGranted    bool             `json:"accessibilityGranted"`
	DaemonVersion           string           `json:"daemonVersion,omitempty"`
	RuntimeDir              string           `json:"runtimeDir,omitempty"`
	ActiveCount             int              `json:"activeCount"`
}

// MovableWindow describes a candidate application window for moving to a virtual display.
type MovableWindow struct {
	ID        int         `json:"id"`
	PID       int32       `json:"pid"`
	AppName   string      `json:"appName"`
	Title     *string     `json:"title,omitempty"`
	Bounds    DisplayRect `json:"bounds"`
	OnDisplay bool        `json:"onDisplay"`
}

// StreamSettings configures live preview capture parameters.
type StreamSettings struct {
	FPS         int  `json:"fps"`
	NativeSize  bool `json:"nativeSize"`
	ShowsCursor bool `json:"showsCursor"`
	Paused      bool `json:"paused"`
}

// PreviewFrameTick notifies subscribers that a new encoded preview frame is ready.
type PreviewFrameTick struct {
	SessionID   string `json:"sessionId"`
	Seq         uint64 `json:"seq"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	TimestampMs int64  `json:"timestampMs"`
	ContentType string `json:"contentType,omitempty"`
}

// ConnectionError captures structured connection or RPC errors for the UI.
type ConnectionError struct {
	Code      string `json:"code,omitempty"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable,omitempty"`
}

// CreateDisplayRequest carries parameters from the UI create modal or quick-create tray actions.
type CreateDisplayRequest struct {
	Name       string `json:"name"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	TTLSeconds *int   `json:"ttlSeconds,omitempty"`
	Persist    bool   `json:"persist,omitempty"`
	HiDPI      bool   `json:"hiDPI"`
}

// ScreenshotResult summarizes a saved or copied PNG capture.
type ScreenshotResult struct {
	SavedPath string `json:"savedPath,omitempty"`
	Filename  string `json:"filename,omitempty"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256,omitempty"`
	Copied    bool   `json:"copied,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
}

// StudioState is the complete reactive snapshot synchronized to Vue and SSE clients.
type StudioState struct {
	Connected                      bool              `json:"connected"`
	Sessions                       []DisplaySession  `json:"sessions"`
	Doctor                         *DisplayDoctor    `json:"doctor"`
	LocalScreenRecordingGranted    bool              `json:"localScreenRecordingGranted"`
	LocalAccessibilityGranted      bool              `json:"localAccessibilityGranted"`
	HasDaemonRecordingMismatch     bool              `json:"hasDaemonRecordingMismatch"`
	HasDaemonAccessibilityMismatch bool              `json:"hasDaemonAccessibilityMismatch"`
	StreamSettings                 StreamSettings    `json:"streamSettings"`
	PausedSessionIDs               []string          `json:"pausedSessionIds"`
	PopoutSessionIDs               []string          `json:"popoutSessionIds"`
	FrameSeqs                      map[string]uint64 `json:"frameSeqs"`
	Appearance                     Appearance        `json:"appearance"`
	Language                       Language          `json:"language"`
	SelectedSessionID              string            `json:"selectedSessionId"`
	LayoutMode                     LayoutMode        `json:"layoutMode"`
	SidebarOpen                    bool              `json:"sidebarOpen"`
	ConnectionError                *ConnectionError  `json:"connectionError"`
	Version                        string            `json:"version,omitempty"`
	Revision                       uint64            `json:"revision"`
}

// TraySummary is the compact scalar snapshot consumed by the macOS menu bar tray.
type TraySummary struct {
	Connected       bool
	Backend         string
	ActiveCount     int
	MaxDisplays     int
	SelectedID      string
	Paused          bool
	Sessions        []TraySessionItem
	PopoutIDs       []string
	Language        Language
	ConnectionError string
}

// TraySessionItem describes a single active virtual display row in the tray menu.
type TraySessionItem struct {
	ID          string
	Name        string
	Width       int
	Height      int
	Online      bool
	HiDPI       bool
	Paused      bool
	PopoutOpen  bool
	ExpiresAt   *time.Time
	ScaleFactor int
}

// convertDisplayRect maps geometry.DisplayRect to app.DisplayRect.
func convertDisplayRect(r *geometry.DisplayRect) *DisplayRect {
	if r == nil {
		return nil
	}
	cp := DisplayRect{
		X:      r.X,
		Y:      r.Y,
		Width:  r.Width,
		Height: r.Height,
	}
	return &cp
}

func formatTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339Nano)
	return &s
}

// toAppSession converts a displaycore.DisplaySession into the frontend JSON model.
func toAppSession(s displaycore.DisplaySession) DisplaySession {
	var sf *int
	if s.ScaleFactor != nil {
		v := *s.ScaleFactor
		sf = &v
	}
	backend := BackendKind(s.Backend)
	if backend == "" {
		backend = BackendMacOS
	}
	return DisplaySession{
		ID:            s.ID,
		Name:          s.Name,
		DisplayID:     s.DisplayID,
		Size:          PixelSize{Width: s.Size.Width, Height: s.Size.Height},
		Bounds:        convertDisplayRect(s.Bounds),
		VisibleBounds: convertDisplayRect(s.VisibleBounds),
		ExpiresAt:     formatTimePtr(s.ExpiresAt),
		State:         DisplayState(s.ResolvedState()),
		ScaleFactor:   sf,
		CreatedAt:     formatTimePtr(s.CreatedAt),
		Backend:       backend,
		Online:        s.Online(),
		HiDPI:         s.IsHiDPI(),
	}
}

// toAppDoctor converts a displaycore.DisplayDoctor into the frontend JSON model.
func toAppDoctor(d *displaycore.DisplayDoctor, runtimeDir string, activeCount int) *DisplayDoctor {
	if d == nil {
		return nil
	}
	count := activeCount
	if d.ActiveDisplayCount != nil {
		count = *d.ActiveDisplayCount
	}
	return &DisplayDoctor{
		PID:                     d.PID,
		Backend:                 BackendKind(d.ResolvedBackend()),
		VirtualDisplayAvailable: d.VirtualDisplayAvailable,
		ScreenRecording:         PermissionStatus(d.ResolvedScreenRecording()),
		Accessibility:           PermissionStatus(d.ResolvedAccessibility()),
		ScreenRecordingGranted:  d.ScreenRecordingGranted,
		AccessibilityGranted:    d.AccessibilityGranted,
		DaemonVersion:           d.Version,
		RuntimeDir:              runtimeDir,
		ActiveCount:             count,
	}
}

// toAppMovableWindow converts a displaycore.MovableWindow into the frontend JSON model.
func toAppMovableWindow(w displaycore.MovableWindow) MovableWindow {
	var title *string
	if w.Title != "" {
		t := w.Title
		title = &t
	}
	return MovableWindow{
		ID:      w.ID,
		PID:     w.PID,
		AppName: w.AppName,
		Title:   title,
		Bounds: DisplayRect{
			X:      w.Frame.X,
			Y:      w.Frame.Y,
			Width:  w.Frame.Width,
			Height: w.Frame.Height,
		},
		OnDisplay: w.IsOnThisDisplay,
	}
}

func cloneStudioState(st StudioState) StudioState {
	out := st
	if st.Sessions != nil {
		out.Sessions = make([]DisplaySession, len(st.Sessions))
		for i, s := range st.Sessions {
			cp := s
			if s.Bounds != nil {
				b := *s.Bounds
				cp.Bounds = &b
			}
			if s.VisibleBounds != nil {
				vb := *s.VisibleBounds
				cp.VisibleBounds = &vb
			}
			if s.ExpiresAt != nil {
				e := *s.ExpiresAt
				cp.ExpiresAt = &e
			}
			if s.ScaleFactor != nil {
				sf := *s.ScaleFactor
				cp.ScaleFactor = &sf
			}
			if s.CreatedAt != nil {
				c := *s.CreatedAt
				cp.CreatedAt = &c
			}
			out.Sessions[i] = cp
		}
	} else {
		out.Sessions = []DisplaySession{}
	}
	if st.Doctor != nil {
		d := *st.Doctor
		out.Doctor = &d
	}
	if st.PausedSessionIDs != nil {
		out.PausedSessionIDs = append([]string(nil), st.PausedSessionIDs...)
	} else {
		out.PausedSessionIDs = []string{}
	}
	if st.PopoutSessionIDs != nil {
		out.PopoutSessionIDs = append([]string(nil), st.PopoutSessionIDs...)
	} else {
		out.PopoutSessionIDs = []string{}
	}
	out.FrameSeqs = make(map[string]uint64, len(st.FrameSeqs))
	for k, v := range st.FrameSeqs {
		out.FrameSeqs[k] = v
	}
	if st.ConnectionError != nil {
		ce := *st.ConnectionError
		out.ConnectionError = &ce
	}
	return out
}
