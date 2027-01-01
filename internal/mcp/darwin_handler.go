package mcp

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/evidence"
	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/Bistutu/AgentScreen/internal/protocol"
)

const maxDarwinCommandOutputBytes = 256 * 1024

// NewDarwinHandler returns the shared MCP Handler backed by a DisplayCore RPC client.
// Both the desktop app binary (main_desktop_darwin.go) and the CLI binary (cmd/agentscreen)
// share this implementation so MCP behavior stays identical across entrypoints.
func NewDarwinHandler(client displaycore.DisplayClient) Handler {
	return Handler{
		Doctor: func(ctx context.Context) (any, error) {
			doc, err := client.Doctor(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"pid":                     doc.PID,
				"backend":                 doc.ResolvedBackend(),
				"virtualDisplayAvailable": doc.VirtualDisplayAvailable,
				"screenRecordingGranted":  doc.ScreenRecordingGranted,
				"accessibilityGranted":    doc.AccessibilityGranted,
				"screenRecordingStatus":   doc.ScreenRecordingStatus,
				"accessibilityStatus":     doc.AccessibilityStatus,
				"activeDisplayCount":      doc.ActiveDisplayCount,
				"version":                 doc.Version,
			}, nil
		},
		List: func(ctx context.Context) (any, error) {
			sessions, rev, err := client.List(ctx, true)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"sessions": sessions,
				"revision": rev,
			}, nil
		},
		Create: func(ctx context.Context, name string, width, height, ttlSec int) (any, error) {
			var namePtr *string
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				namePtr = &trimmed
			}
			if width == 0 && height == 0 {
				sz := geometry.Preset1080p.Size()
				width, height = sz.Width, sz.Height
			}
			size := geometry.Size{Width: width, Height: height}
			if err := size.Validate(); err != nil {
				return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
			}
			if ttlSec <= 0 {
				ttlSec = 1800
			}
			session, err := client.Create(ctx, namePtr, size, &ttlSec, false)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"sessionId": session.ID,
				"session":   session,
			}, nil
		},
		Renew: func(ctx context.Context, sessionID string, ttlSec int) (any, error) {
			session, err := client.Renew(ctx, sessionID, &ttlSec, false)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"sessionId": session.ID,
				"session":   session,
			}, nil
		},
		Move: func(ctx context.Context, sessionID string, pid int, title string) (any, error) {
			var titlePtr *string
			if trimmed := strings.TrimSpace(title); trimmed != "" {
				titlePtr = &trimmed
			}
			session, err := client.Move(ctx, sessionID, int32(pid), nil, titlePtr, false)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"sessionId": session.ID,
				"session":   session,
			}, nil
		},
		Close: func(ctx context.Context, sessionID string, _ bool) (any, error) {
			session, err := client.Close(ctx, sessionID)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"sessionId": session.ID,
				"session":   session,
			}, nil
		},
		Capture: func(ctx context.Context, sessionID, output string) (any, error) {
			return captureDarwinSession(ctx, client, sessionID, output)
		},
		RunAndCapture: func(ctx context.Context, args RunAndCaptureArgs) (any, error) {
			return runAndCaptureDarwin(ctx, client, args)
		},
	}
}

func captureDarwinSession(ctx context.Context, client displaycore.DisplayClient, sessionID, output string) (map[string]any, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: "sessionId is required on macOS"}
	}
	absOutput, err := filepath.Abs(output)
	if err != nil {
		return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
	}
	if err := os.MkdirAll(filepath.Dir(absOutput), 0o755); err != nil {
		return nil, err
	}
	res, err := client.Screenshot(ctx, sessionID, &absOutput)
	if err != nil {
		return nil, err
	}
	path := res.Path
	if path == "" {
		if len(res.PNG) == 0 {
			return nil, protocol.APIError{Code: protocol.ErrCaptureFailed, Message: "empty screenshot response"}
		}
		staged, err := displaycore.WriteTempScreenshot(absOutput, displaycore.ScreenshotData{
			Data:   res.PNG,
			SHA256: res.SHA256,
		})
		if err != nil {
			return nil, err
		}
		if err := displaycore.CommitTempFile(staged); err != nil {
			return nil, err
		}
		path = absOutput
	}
	sha := res.SHA256
	var byteCount int64
	if st, stErr := os.Stat(path); stErr == nil {
		byteCount = st.Size()
	}
	if sha == "" || byteCount == 0 {
		sha, byteCount, err = ComputeFileSHA256(path)
		if err != nil {
			return nil, err
		}
	}
	width, height := 0, 0
	if res.Width != nil {
		width = *res.Width
	}
	if res.Height != nil {
		height = *res.Height
	}
	// Prefer Contract B NonUniformPixels from DisplayResponse; only decode PNG as a fallback.
	var nonUniform bool
	if res.NonUniformPixels != nil {
		nonUniform = *res.NonUniformPixels
	}
	if res.NonUniformPixels == nil || width == 0 || height == 0 {
		nu, iw, ih := inspectPNGFile(path)
		if res.NonUniformPixels == nil {
			nonUniform = nu
		}
		if width == 0 {
			width = iw
		}
		if height == 0 {
			height = ih
		}
	}
	// Read backend directly from the returned session snapshot instead of issuing a redundant Doctor RPC.
	backend := string(displaycore.BackendMacOS)
	if res.Session != nil && res.Session.Backend != "" {
		backend = string(res.Session.Backend)
	}
	return map[string]any{
		"sessionId":        sessionID,
		"path":             path,
		"sha256":           sha,
		"bytes":            byteCount,
		"width":            width,
		"height":           height,
		"backend":          backend,
		"nonUniformPixels": nonUniform,
	}, nil
}

func runAndCaptureDarwin(ctx context.Context, client displaycore.DisplayClient, args RunAndCaptureArgs) (any, error) {
	absOutput, err := filepath.Abs(args.Output)
	if err != nil {
		return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
	}
	size := geometry.Size{Width: args.Width, Height: args.Height}
	if err := size.Validate(); err != nil {
		return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
	}
	// Validate output containment inside evidenceDir BEFORE provisioning a virtual display.
	var absEvDir string
	if strings.TrimSpace(args.EvidenceDir) != "" {
		absEvDir, err = filepath.Abs(args.EvidenceDir)
		if err != nil {
			return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
		}
		if err := os.MkdirAll(absEvDir, 0o700); err != nil {
			return nil, err
		}
		if err := validateOutputInDir(absEvDir, absOutput); err != nil {
			return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
		}
	}

	var namePtr *string
	if trimmed := strings.TrimSpace(args.Name); trimmed != "" {
		namePtr = &trimmed
	}
	ttl := args.TTLSec
	if ttl <= 0 {
		ttl = 120
	}
	session, err := client.Create(ctx, namePtr, size, &ttl, false)
	if err != nil {
		return nil, err
	}
	// Guarantee at most one Close RPC even when the explicit close fails or times out.
	closeAttempted := false
	closed := false
	closeSessionOnce := func() {
		if closeAttempted {
			return
		}
		closeAttempted = true
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, closeErr := client.Close(closeCtx, session.ID)
		closed = closeErr == nil
	}
	defer closeSessionOnce()

	if len(args.Command) > 0 {
		cmdCtx, cancel := context.WithTimeout(ctx, time.Duration(ttl)*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, args.Command[0], args.Command[1:]...)
		configureProcessGroup(cmd)
		cmd.Env = append(os.Environ(), "AGENTSCREEN_SESSION_ID="+session.ID)
		outBuf := &tailBuffer{max: maxDarwinCommandOutputBytes}
		cmd.Stdout = outBuf
		cmd.Stderr = outBuf
		if runErr := cmd.Run(); runErr != nil {
			if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
				return nil, protocol.APIError{Code: protocol.ErrTimeout, Message: fmt.Sprintf("command timed out after %ds: %s", ttl, outBuf.String())}
			}
			if ctx.Err() != nil {
				return nil, protocol.APIError{Code: protocol.ErrCancelled, Message: "run_and_capture cancelled"}
			}
			return nil, protocol.APIError{Code: protocol.ErrCaptureFailed, Message: fmt.Sprintf("%v (%s)", runErr, outBuf.String())}
		}
	}

	if args.SettleMs > 0 {
		timer := time.NewTimer(time.Duration(args.SettleMs) * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, protocol.APIError{Code: protocol.ErrCancelled, Message: "run_and_capture cancelled"}
		}
	}

	capRes, err := captureDarwinSession(ctx, client, session.ID, absOutput)
	if err != nil {
		return nil, err
	}

	closeSessionOnce()

	if absEvDir != "" {
		backend, _ := capRes["backend"].(string)
		sha, _ := capRes["sha256"].(string)
		byteCount, _ := capRes["bytes"].(int64)
		width, _ := capRes["width"].(int)
		height, _ := capRes["height"].(int)
		nonUniform, _ := capRes["nonUniformPixels"].(bool)
		m := evidence.NewManifest(session.ID, "darwin", backend)
		if err := m.AddPrehashed(absEvDir, absOutput, "screenshot", backend, sha, byteCount, width, height, &nonUniform); err != nil {
			return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
		}
		remaining := 0
		if !closed {
			remaining = 1
		}
		m.Cleanup = evidence.CleanupReport{
			SessionsRemaining: remaining,
			TempDirsRemoved:   true,
			SHMSegmentsLeaked: 0,
		}
		manifestPath, err := m.WriteAtomically(absEvDir)
		if err != nil {
			return nil, err
		}
		capRes["manifestPath"] = manifestPath
	}

	return capRes, nil
}

func validateOutputInDir(absEvDir, absOutput string) error {
	cleanEv, err := filepath.EvalSymlinks(absEvDir)
	if err != nil {
		return fmt.Errorf("resolve evidence directory: %w", err)
	}
	outParent := filepath.Dir(absOutput)
	var cleanOut string
	if resolvedParent, pErr := filepath.EvalSymlinks(outParent); pErr == nil {
		cleanOut = filepath.Join(resolvedParent, filepath.Base(absOutput))
	} else {
		cleanOut = filepath.Clean(absOutput)
	}
	rel, err := filepath.Rel(cleanEv, cleanOut)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("output %q must be inside evidenceDir %q", absOutput, absEvDir)
	}
	return nil
}

type tailBuffer struct {
	max       int
	buf       []byte
	truncated bool
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.max <= 0 || n == 0 {
		return n, nil
	}
	if n >= b.max {
		b.truncated = true
		b.buf = append(b.buf[:0], p[n-b.max:]...)
		return n, nil
	}
	if len(b.buf)+n > b.max {
		b.truncated = true
		drop := len(b.buf) + n - b.max
		copy(b.buf, b.buf[drop:])
		b.buf = b.buf[:len(b.buf)-drop]
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *tailBuffer) String() string {
	s := strings.TrimSpace(string(b.buf))
	if b.truncated {
		return "[truncated] " + s
	}
	return s
}

func inspectPNGFile(path string) (nonUniform bool, width int, height int) {
	f, err := os.Open(path)
	if err != nil {
		return false, 0, 0
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return false, 0, 0
	}
	b := img.Bounds()
	width, height = b.Dx(), b.Dy()
	if width == 0 || height == 0 {
		return false, 0, 0
	}
	r0, g0, b0, a0 := img.At(b.Min.X, b.Min.Y).RGBA()
	stepX := max(1, width/64)
	stepY := max(1, height/64)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r, g, bl, a := img.At(x, y).RGBA()
			if r != r0 || g != g0 || bl != b0 || a != a0 {
				return true, width, height
			}
		}
	}
	return false, width, height
}
