package displaycore

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Bistutu/AgentScreen/internal/geometry"
)

const (
	MaximumDisplays   = 6
	MaximumTTL        = geometry.MaximumTTL
	SupportedProtocol = 1
	MaxInlinePNGBytes = 32 * 1024 * 1024
)

// Type aliases sharing canonical geometry types without conversion overhead.
type DisplayRect = geometry.DisplayRect
type PixelSize = geometry.Size

// BackendKind identifies the display runtime implementation.
type BackendKind string

const (
	BackendMacOS BackendKind = "macos"
	BackendMock  BackendKind = "mock"
)

// ParseBackendKind parses a backend name case-insensitively.
func ParseBackendKind(raw string) (BackendKind, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(BackendMacOS):
		return BackendMacOS, true
	case string(BackendMock):
		return BackendMock, true
	default:
		return "", false
	}
}

// DisplayState describes the lifecycle state of a virtual display session.
type DisplayState string

const (
	StateCreating DisplayState = "creating"
	StateOnline   DisplayState = "online"
	StateOffline  DisplayState = "offline"
	StateExpiring DisplayState = "expiring"
	StateClosing  DisplayState = "closing"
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

// IsAuthorized reports whether the permission allows operation.
func (s PermissionStatus) IsAuthorized() bool {
	return s == PermissionGranted || s == PermissionSimulated
}

// DisplaySession represents a single active virtual display session.
type DisplaySession struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	DisplayID     uint32       `json:"displayID"`
	Size          PixelSize    `json:"size"`
	Bounds        *DisplayRect `json:"bounds,omitempty"`
	VisibleBounds *DisplayRect `json:"visibleBounds,omitempty"`
	ExpiresAt     *time.Time   `json:"expiresAt,omitempty"`
	State         DisplayState `json:"state,omitempty"`
	ScaleFactor   *int         `json:"scaleFactor,omitempty"`
	CreatedAt     *time.Time   `json:"createdAt,omitempty"`
	Backend       BackendKind  `json:"backend,omitempty"`
}

// Online reports whether the display currently has valid bounds.
func (s DisplaySession) Online() bool {
	return s.Bounds != nil
}

// ResolvedState returns State when set, otherwise online/offline from Bounds.
func (s DisplaySession) ResolvedState() DisplayState {
	if s.State != "" {
		return s.State
	}
	if s.Online() {
		return StateOnline
	}
	return StateOffline
}

// IsHiDPI reports whether the session uses scale factor >= 2.
func (s DisplaySession) IsHiDPI() bool {
	return s.ScaleFactor != nil && *s.ScaleFactor >= 2
}

// WindowInfo describes an application window reported by a window manager.
type WindowInfo struct {
	ID        int         `json:"id"`
	PID       int32       `json:"pid"`
	Title     string      `json:"title"`
	Frame     DisplayRect `json:"frame"`
	Minimized bool        `json:"minimized"`
}

// MovableWindow describes a candidate window that can be moved onto a virtual display.
type MovableWindow struct {
	ID              int         `json:"id"`
	PID             int32       `json:"pid"`
	AppName         string      `json:"appName"`
	Title           string      `json:"title"`
	Frame           DisplayRect `json:"frame"`
	IsOnThisDisplay bool        `json:"isOnThisDisplay"`
}

// IsInside reports whether the window frame intersects or lies inside bounds.
func (w MovableWindow) IsInside(bounds DisplayRect) bool {
	return bounds.Intersects(w.Frame)
}

// FailureCode is the closed set of 14 DisplayCore wire failure codes.
type FailureCode string

const (
	CodeInvalidInput            FailureCode = "invalid_input"
	CodeNameInUse               FailureCode = "name_in_use"
	CodeBusy                    FailureCode = "busy"
	CodeCapacity                FailureCode = "capacity"
	CodeNotFound                FailureCode = "not_found"
	CodeOffline                 FailureCode = "offline"
	CodeUnavailable             FailureCode = "unavailable"
	CodeRecordingPermission     FailureCode = "recording_permission"
	CodeAccessibilityPermission FailureCode = "accessibility_permission"
	CodeWindowUnavailable       FailureCode = "window_unavailable"
	CodeCaptureFailed           FailureCode = "capture_failed"
	CodeTransport               FailureCode = "transport"
	CodeTimeout                 FailureCode = "timeout"
	CodeCancelled               FailureCode = "cancelled"
)

// DisplayFailure is the structured error carried across DisplayCore RPC and wire frames.
type DisplayFailure struct {
	Code               FailureCode `json:"code"`
	Message            string      `json:"message"`
	RecoverySuggestion string      `json:"recoverySuggestion,omitempty"`
	Retryable          *bool       `json:"retryable,omitempty"`
}

// NewFailure constructs a DisplayFailure with optional recovery suggestion and retryable flag.
func NewFailure(code FailureCode, message string) *DisplayFailure {
	return &DisplayFailure{Code: code, Message: message}
}

// NewFailureWithOptions constructs a DisplayFailure with recovery metadata.
func NewFailureWithOptions(code FailureCode, message, recovery string, retryable bool) *DisplayFailure {
	r := retryable
	return &DisplayFailure{
		Code:               code,
		Message:            message,
		RecoverySuggestion: recovery,
		Retryable:          &r,
	}
}

// Error implements the Go error interface.
func (f *DisplayFailure) Error() string {
	if f == nil {
		return ""
	}
	return f.Message
}

// IsRetryable reports whether Retryable is explicitly true.
func (f *DisplayFailure) IsRetryable() bool {
	return f != nil && f.Retryable != nil && *f.Retryable
}

// AsFailure extracts a *DisplayFailure if present in err's unwrap chain.
func AsFailure(err error) (*DisplayFailure, bool) {
	var f *DisplayFailure
	if errors.As(err, &f) && f != nil {
		return f, true
	}
	return nil, false
}

// Operation is the closed set of 10 DisplayCore RPC operations.
type Operation string

const (
	OpDoctor     Operation = "doctor"
	OpList       Operation = "list"
	OpCreate     Operation = "create"
	OpClose      Operation = "close"
	OpCloseAll   Operation = "close_all"
	OpRenew      Operation = "renew"
	OpScreenshot Operation = "screenshot"
	OpMove       Operation = "move"
	OpStop       Operation = "stop"
	OpSubscribe  Operation = "subscribe"
)

// DisplayRequest is the RPC request envelope for DisplayCore.
type DisplayRequest struct {
	Version     int        `json:"version"`
	Operation   Operation  `json:"operation"`
	ID          string     `json:"id,omitempty"`
	Name        *string    `json:"name,omitempty"`
	Size        *PixelSize `json:"size,omitempty"`
	TTL         *int       `json:"ttl,omitempty"`
	PID         *int32     `json:"pid,omitempty"`
	Window      *int       `json:"window,omitempty"`
	OutputPath  *string    `json:"outputPath,omitempty"`
	HiDPI       *bool      `json:"hiDPI,omitempty"`
	Persist     *bool      `json:"persist,omitempty"`
	FitIfNeeded *bool      `json:"fitIfNeeded,omitempty"`
	Force       *bool      `json:"force,omitempty"`
}

// NewRequest creates a DisplayRequest initialized with SupportedProtocol.
func NewRequest(op Operation) DisplayRequest {
	return DisplayRequest{
		Version:   SupportedProtocol,
		Operation: op,
	}
}

// SessionID returns the validated session UUID string or an invalid_input DisplayFailure.
func (r DisplayRequest) SessionID() (string, error) {
	if r.ID == "" {
		return "", NewFailure(CodeInvalidInput, "Supply the session UUID from list or create.")
	}
	if _, err := ParseUUID(r.ID); err != nil {
		return "", NewFailure(CodeInvalidInput, "Supply the session UUID from list or create.")
	}
	return r.ID, nil
}

// DisplayDoctor reports service health and permission state.
type DisplayDoctor struct {
	PID                     int32            `json:"pid"`
	VirtualDisplayAvailable bool             `json:"virtualDisplayAvailable"`
	ScreenRecordingGranted  bool             `json:"screenRecordingGranted"`
	AccessibilityGranted    bool             `json:"accessibilityGranted"`
	Backend                 BackendKind      `json:"backend,omitempty"`
	Version                 string           `json:"version,omitempty"`
	ScreenRecordingStatus   PermissionStatus `json:"screenRecordingStatus,omitempty"`
	AccessibilityStatus     PermissionStatus `json:"accessibilityStatus,omitempty"`
	ActiveDisplayCount      *int             `json:"activeDisplayCount,omitempty"`
}

// ResolvedBackend returns Backend when set, defaulting to macos.
func (d DisplayDoctor) ResolvedBackend() BackendKind {
	if d.Backend != "" {
		return d.Backend
	}
	return BackendMacOS
}

// ResolvedScreenRecording returns ScreenRecordingStatus or derives it from ScreenRecordingGranted.
func (d DisplayDoctor) ResolvedScreenRecording() PermissionStatus {
	if d.ScreenRecordingStatus != "" {
		return d.ScreenRecordingStatus
	}
	if d.ScreenRecordingGranted {
		return PermissionGranted
	}
	return PermissionDenied
}

// ResolvedAccessibility returns AccessibilityStatus or derives it from AccessibilityGranted.
func (d DisplayDoctor) ResolvedAccessibility() PermissionStatus {
	if d.AccessibilityStatus != "" {
		return d.AccessibilityStatus
	}
	if d.AccessibilityGranted {
		return PermissionGranted
	}
	return PermissionDenied
}

// EventKind identifies the kind of push event emitted by DisplayRegistry/DisplayService.
type EventKind string

const (
	EventSnapshot EventKind = "snapshot"
	EventCreated  EventKind = "created"
	EventUpdated  EventKind = "updated"
	EventRemoved  EventKind = "removed"
	EventExpired  EventKind = "expired"
	EventStopping EventKind = "stopping"
)

// DisplayEvent carries state updates to subscribers.
type DisplayEvent struct {
	Revision   uint64           `json:"revision"`
	Kind       EventKind        `json:"kind"`
	Sessions   []DisplaySession `json:"sessions"`
	AffectedID string           `json:"affectedID,omitempty"`
	Doctor     *DisplayDoctor   `json:"doctor,omitempty"`
}

// DisplayResponse is the RPC response envelope for DisplayCore.
type DisplayResponse struct {
	Error            *DisplayFailure  `json:"error,omitempty"`
	Sessions         []DisplaySession `json:"sessions,omitempty"`
	Session          *DisplaySession  `json:"session,omitempty"`
	Doctor           *DisplayDoctor   `json:"doctor,omitempty"`
	PNG              []byte           `json:"png,omitempty"`
	Path             string           `json:"path,omitempty"`
	SHA256           string           `json:"sha256,omitempty"`
	Width            *int             `json:"width,omitempty"`
	Height           *int             `json:"height,omitempty"`
	NonUniformPixels *bool            `json:"nonUniformPixels,omitempty"`
	Revision         *uint64          `json:"revision,omitempty"`
	Event            *DisplayEvent    `json:"event,omitempty"`
}

// OK reports whether Error is nil.
func (r DisplayResponse) OK() bool {
	return r.Error == nil
}

type wireDisplayResponse struct {
	OK               bool              `json:"ok"`
	Error            *DisplayFailure   `json:"error,omitempty"`
	Sessions         *[]DisplaySession `json:"sessions,omitempty"`
	Session          *DisplaySession   `json:"session,omitempty"`
	Doctor           *DisplayDoctor    `json:"doctor,omitempty"`
	PNG              []byte            `json:"png,omitempty"`
	Path             string            `json:"path,omitempty"`
	SHA256           string            `json:"sha256,omitempty"`
	Width            *int              `json:"width,omitempty"`
	Height           *int              `json:"height,omitempty"`
	NonUniformPixels *bool             `json:"nonUniformPixels,omitempty"`
	Revision         *uint64           `json:"revision,omitempty"`
	Event            *DisplayEvent     `json:"event,omitempty"`
}

// MarshalJSON encodes DisplayResponse including the derived "ok" field matching Swift DisplayResponse.
func (r DisplayResponse) MarshalJSON() ([]byte, error) {
	wire := wireDisplayResponse{
		OK:               r.Error == nil,
		Error:            r.Error,
		Session:          r.Session,
		Doctor:           r.Doctor,
		PNG:              r.PNG,
		Path:             r.Path,
		SHA256:           r.SHA256,
		Width:            r.Width,
		Height:           r.Height,
		NonUniformPixels: r.NonUniformPixels,
		Revision:         r.Revision,
		Event:            r.Event,
	}
	if r.Sessions != nil {
		s := r.Sessions
		wire.Sessions = &s
	}
	return json.Marshal(wire)
}

// UnmarshalJSON decodes DisplayResponse and verifies that "ok" agrees with presence of "error".
func (r *DisplayResponse) UnmarshalJSON(data []byte) error {
	var raw struct {
		OK               *bool            `json:"ok"`
		Error            *DisplayFailure  `json:"error,omitempty"`
		Sessions         []DisplaySession `json:"sessions,omitempty"`
		Session          *DisplaySession  `json:"session,omitempty"`
		Doctor           *DisplayDoctor   `json:"doctor,omitempty"`
		PNG              []byte           `json:"png,omitempty"`
		Path             string           `json:"path,omitempty"`
		SHA256           string           `json:"sha256,omitempty"`
		Width            *int             `json:"width,omitempty"`
		Height           *int             `json:"height,omitempty"`
		NonUniformPixels *bool            `json:"nonUniformPixels,omitempty"`
		Revision         *uint64          `json:"revision,omitempty"`
		Event            *DisplayEvent    `json:"event,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.OK == nil {
		return errors.New("missing ok field in DisplayResponse")
	}
	if *raw.OK != (raw.Error == nil) {
		return errors.New("inconsistent reply status in DisplayResponse")
	}
	*r = DisplayResponse{
		Error:            raw.Error,
		Sessions:         raw.Sessions,
		Session:          raw.Session,
		Doctor:           raw.Doctor,
		PNG:              raw.PNG,
		Path:             raw.Path,
		SHA256:           raw.SHA256,
		Width:            raw.Width,
		Height:           raw.Height,
		NonUniformPixels: raw.NonUniformPixels,
		Revision:         raw.Revision,
		Event:            raw.Event,
	}
	return nil
}

// PreviewCaptureProfile specifies target dimensions, FPS, and cursor inclusion for live preview capture.
type PreviewCaptureProfile struct {
	Width       int  `json:"width"`
	Height      int  `json:"height"`
	FPS         int  `json:"fps"`
	ShowsCursor bool `json:"showsCursor"`
}

// NewPreviewCaptureProfile clamps dimensions >= 2 and FPS to [1, 60].
func NewPreviewCaptureProfile(width, height, fps int, showsCursor bool) PreviewCaptureProfile {
	if width < 2 {
		width = 2
	}
	if height < 2 {
		height = 2
	}
	if fps < 1 {
		fps = 1
	}
	if fps > 60 {
		fps = 60
	}
	return PreviewCaptureProfile{
		Width:       width,
		Height:      height,
		FPS:         fps,
		ShowsCursor: showsCursor,
	}
}

// PreviewCaptureProfileForEdge computes even-pixel dimensions capped by maxEdge.
func PreviewCaptureProfileForEdge(srcW, srcH int, maxEdge *int, fps int, showsCursor bool) PreviewCaptureProfile {
	w, h := geometry.CaptureDimensions(srcW, srcH, maxEdge)
	return NewPreviewCaptureProfile(w, h, fps, showsCursor)
}

// Size returns the profile's PixelSize.
func (p PreviewCaptureProfile) Size() PixelSize {
	return PixelSize{Width: p.Width, Height: p.Height}
}

// FrameRGBA holds a single decoded RGBA frame buffer.
// DirtyRects is optional; nil means the dirty region is unknown.
type FrameRGBA struct {
	Width      int
	Height     int
	Stride     int
	Pix        []byte
	Seq        uint64
	Timestamp  time.Time
	DirtyRects []DisplayRect
}

// ScreenshotData holds encoded PNG screenshot bytes and integrity metadata.
type ScreenshotData struct {
	Data             []byte
	SHA256           string
	Width            int
	Height           int
	NonUniformPixels bool
}

// TempScreenshotFile describes a staged 0600 screenshot file ready for atomic commit or discard.
type TempScreenshotFile struct {
	TempPath         string
	TargetPath       string
	SHA256           string
	Width            int
	Height           int
	NonUniformPixels bool
}

// SHA256Hex computes the lowercase hexadecimal SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ValidateOutputPath validates an absolute non-directory screenshot output path whose parent exists.
func ValidateOutputPath(outputPath string) (targetPath, parentPath string, err error) {
	if outputPath == "" || !filepath.IsAbs(outputPath) || strings.ContainsRune(outputPath, '\x00') {
		return "", "", NewFailure(CodeInvalidInput, "Supply an absolute screenshot output path.")
	}
	clean := filepath.Clean(outputPath)
	if info, statErr := os.Stat(clean); statErr == nil && info.IsDir() {
		return "", "", NewFailure(CodeInvalidInput, "The screenshot output path is a directory.")
	}
	parent := filepath.Dir(clean)
	pInfo, statErr := os.Stat(parent)
	if statErr != nil || !pInfo.IsDir() {
		return "", "", NewFailure(CodeInvalidInput, "The screenshot output directory does not exist.")
	}
	return clean, parent, nil
}

// WriteTempScreenshot writes shot.Data to a 0600 temporary sibling file in outputPath's parent directory.
func WriteTempScreenshot(outputPath string, shot ScreenshotData) (TempScreenshotFile, error) {
	target, parent, err := ValidateOutputPath(outputPath)
	if err != nil {
		return TempScreenshotFile{}, err
	}
	f, err := os.CreateTemp(parent, ".agentscreen-shot-*")
	if err != nil {
		return TempScreenshotFile{}, NewFailure(CodeCaptureFailed, fmt.Sprintf("Could not create temporary screenshot file: %v.", err))
	}
	tempPath := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(tempPath)
		}
	}()
	if _, err := f.Write(shot.Data); err != nil {
		return TempScreenshotFile{}, NewFailure(CodeCaptureFailed, fmt.Sprintf("Could not write temporary screenshot file: %v.", err))
	}
	if err := f.Close(); err != nil {
		return TempScreenshotFile{}, NewFailure(CodeCaptureFailed, fmt.Sprintf("Could not finalize temporary screenshot file: %v.", err))
	}
	digest := shot.SHA256
	if digest == "" {
		digest = SHA256Hex(shot.Data)
	}
	ok = true
	return TempScreenshotFile{
		TempPath:         tempPath,
		TargetPath:       target,
		SHA256:           digest,
		Width:            shot.Width,
		Height:           shot.Height,
		NonUniformPixels: shot.NonUniformPixels,
	}, nil
}

// CommitTempFile atomically renames the staged screenshot into place.
func CommitTempFile(capture TempScreenshotFile) error {
	if err := os.Rename(capture.TempPath, capture.TargetPath); err != nil {
		_ = os.Remove(capture.TempPath)
		return NewFailure(CodeCaptureFailed, fmt.Sprintf("Could not save screenshot: %v.", err))
	}
	return nil
}

// DiscardTempFile removes a staged temporary screenshot file.
func DiscardTempFile(capture TempScreenshotFile) {
	if capture.TempPath != "" {
		_ = os.Remove(capture.TempPath)
	}
}

// MarshalJSONCompact encodes v as compact UTF-8 JSON without trailing newline (no HTML escaping).
func MarshalJSONCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

// FormatISO8601 formats t in RFC3339 UTC second precision ("2006-01-02T15:04:05Z").
func FormatISO8601(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// ParseISO8601 parses an RFC3339/RFC3339Nano timestamp string.
func ParseISO8601(s string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// NewUUID generates a random RFC 4122 version 4 UUID string in uppercase canonical form.
func NewUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return FormatUUID(b)
}

// FormatUUID formats 16 raw UUID bytes as uppercase 8-4-4-4-12.
func FormatUUID(b [16]byte) string {
	const hexDigits = "0123456789ABCDEF"
	var out [36]byte
	writeHex := func(dst int, src int, n int) {
		for i := 0; i < n; i++ {
			v := b[src+i]
			out[dst+i*2] = hexDigits[v>>4]
			out[dst+i*2+1] = hexDigits[v&0x0f]
		}
	}
	writeHex(0, 0, 4)
	out[8] = '-'
	writeHex(9, 4, 2)
	out[13] = '-'
	writeHex(14, 6, 2)
	out[18] = '-'
	writeHex(19, 8, 2)
	out[23] = '-'
	writeHex(24, 10, 6)
	return string(out[:])
}

// ParseUUID parses a canonical 36-character UUID string (case-insensitive) into 16 bytes.
func ParseUUID(s string) ([16]byte, error) {
	var b [16]byte
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return b, errors.New("invalid UUID format")
	}
	// Copy stripped hex pairs.
	var hexBuf [32]byte
	copy(hexBuf[0:8], s[0:8])
	copy(hexBuf[8:12], s[9:13])
	copy(hexBuf[12:16], s[14:18])
	copy(hexBuf[16:20], s[19:23])
	copy(hexBuf[20:32], s[24:36])
	if _, err := hex.Decode(b[:], hexBuf[:]); err != nil {
		return [16]byte{}, errors.New("invalid UUID hex")
	}
	return b, nil
}

// validateDisplayName trims whitespace and enforces 1..40 runes, <=160 UTF-8 bytes, no control chars.
func validateDisplayName(input string) (string, error) {
	name := strings.TrimSpace(input)
	if name == "" {
		return "", NewFailure(CodeInvalidInput, "Use a display name with 1–40 printable characters.")
	}
	runeCount := utf8.RuneCountInString(name)
	if runeCount < 1 || runeCount > 40 || len(name) > 160 {
		return "", NewFailure(CodeInvalidInput, "Use a display name with 1–40 printable characters.")
	}
	for _, r := range name {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return "", NewFailure(CodeInvalidInput, "Use a display name with 1–40 printable characters.")
		}
	}
	return name, nil
}

// BoolPtr returns a pointer to b.
func BoolPtr(b bool) *bool { return &b }

// IntPtr returns a pointer to v.
func IntPtr(v int) *int { return &v }

// Int32Ptr returns a pointer to v.
func Int32Ptr(v int32) *int32 { return &v }

// Uint64Ptr returns a pointer to v.
func Uint64Ptr(v uint64) *uint64 { return &v }

// StringPtr returns a pointer to s.
func StringPtr(s string) *string { return &s }

// SizePtr returns a pointer to s.
func SizePtr(s PixelSize) *PixelSize { return &s }

// TimePtr returns a pointer to t.
func TimePtr(t time.Time) *time.Time { return &t }
