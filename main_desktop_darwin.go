//go:build darwin

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Bistutu/AgentScreen/internal/app"
	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/cli"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/evidence"
	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/Bistutu/AgentScreen/internal/macos"
	"github.com/Bistutu/AgentScreen/internal/mcp"
	"github.com/Bistutu/AgentScreen/internal/protocol"
	"github.com/Bistutu/AgentScreen/internal/service"
	"github.com/egoist/mygo"
)

func platformDesktopHooks(backend displaycore.BackendKind, headless bool) app.PlatformHooks {
	if headless || backend != displaycore.BackendMacOS {
		return app.PlatformHooks{}
	}
	perms := macos.NewPermissionProvider()
	return app.PlatformHooks{
		ListMovableWindows: func(_ context.Context, session displaycore.DisplaySession) ([]displaycore.MovableWindow, error) {
			raw := macos.ListMovableWindows(int32(os.Getpid()))
			out := make([]displaycore.MovableWindow, 0, len(raw))
			for _, w := range raw {
				if session.Bounds != nil && w.IsInside(*session.Bounds) {
					w.IsOnThisDisplay = true
				}
				out = append(out, w)
			}
			return out, nil
		},
		CopyPNGToClipboard: macos.CopyPNGToClipboard,
		RevealInFinder:     macos.RevealInFinder,
		OpenSystemSettings: macos.OpenSystemSettings,
		SaveDialog: func(defaultFilename string) (string, bool, error) {
			path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
				Title:       "Save Screenshot",
				DefaultPath: defaultFilename,
				Filters: []mygo.FileFilter{
					{Name: "PNG Image", Extensions: []string{"png"}},
				},
				CreateDirectories: true,
			})
			if err != nil {
				return "", false, err
			}
			if strings.TrimSpace(path) == "" {
				return "", true, nil
			}
			return path, false, nil
		},
		LocalPermissions: func() (bool, bool, bool) {
			return perms.ScreenRecordingStatus().IsAuthorized(), perms.AccessibilityStatus().IsAuthorized(), true
		},
		RequestLocalPermission: func(kind displaycore.PermissionKind) error {
			switch kind {
			case displaycore.PermissionScreenRecording:
				perms.RequestScreenRecording()
			case displaycore.PermissionAccessibility:
				perms.RequestAccessibility()
			}
			return nil
		},
		HasLocalPermissionControl: true,
	}
}

func runCLIMode(args []string) int {
	rem, _, backendOverride, gErr := cli.ExtractGlobalFlags(args)
	if gErr != nil {
		return cli.Run(args, nil)
	}
	if len(rem) > 0 {
		switch rem[0] {
		case "serve":
			return runServeSubcommand(rem[1:], backendOverride)
		case "mcp":
			return runMCPSubcommand(rem[1:], backendOverride)
		}
	}
	return cli.Run(args, func(req displaycore.DisplayRequest, startIfNeeded bool, backend displaycore.BackendKind) (displaycore.DisplayResponse, error) {
		ep, err := displaycore.NewLocalEndpoint("")
		if err != nil {
			return displaycore.DisplayResponse{}, err
		}
		pool := displaycore.NewLocalClientPool(ep, backend, 4)
		defer pool.CloseAll()
		return pool.Call(req, startIfNeeded)
	})
}

func runServeSubcommand(args []string, backendOverride displaycore.BackendKind) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	backendFlag := flags.String("backend", string(backendOverride), "Display backend (macos or mock)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "agentscreen serve: unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	var explicit displaycore.BackendKind
	if strings.TrimSpace(*backendFlag) != "" {
		parsed, ok := displaycore.ParseBackendKind(*backendFlag)
		if !ok {
			fmt.Fprintf(os.Stderr, "agentscreen serve: unknown backend %q (use macos or mock)\n", *backendFlag)
			return 2
		}
		explicit = parsed
	}

	ep, err := displaycore.NewLocalEndpoint("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentscreen serve: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	svc := service.NewDisplayServiceForBackend(explicit, displaycore.SystemClock{}, displaycore.MaximumDisplays, stop)
	srv, err := displaycore.NewLocalServer(ep, 24, svc.Respond, svc.Subscribe)
	if err != nil {
		svc.Shutdown()
		fmt.Fprintf(os.Stderr, "agentscreen serve: %v\n", err)
		return 1
	}
	srv.Start()
	defer func() {
		srv.Stop()
		svc.Shutdown()
	}()

	<-ctx.Done()
	return 0
}

func runMCPSubcommand(args []string, backendOverride displaycore.BackendKind) int {
	ep, err := displaycore.NewLocalEndpoint("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentscreen mcp: %v\n", err)
		return 1
	}
	pool := displaycore.NewLocalClientPool(ep, backendOverride, 4)
	defer pool.CloseAll()
	client := displaycore.NewLocalRPCClient(pool)
	return dispatchMCP(args, darwinDesktopMCPHandler(client))
}

func dispatchMCP(args []string, h mcp.Handler) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Println("Usage:\n  agentscreen mcp serve\n  agentscreen mcp install [--client <name>] [--all] [--dry-run] [--uninstall]\n  agentscreen mcp status")
		return 0
	}
	switch args[0] {
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		h.Version = buildinfo.Version
		if err := mcp.Serve(ctx, os.Stdin, os.Stdout, h); err != nil {
			fmt.Fprintf(os.Stderr, "agentscreen mcp serve: %v\n", err)
			return 1
		}
		return 0
	case "status":
		clients := mcp.SupportedClients()
		names := make([]string, 0, len(clients))
		for _, c := range clients {
			names = append(names, c.Name)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok":               true,
			"protocolVersions": mcp.SupportedProtocolVersions,
			"toolCount":        len(mcp.DefaultTools()),
			"supportedClients": names,
			"embeddedSkillURI": "skill://agentscreen/SKILL.md",
		})
		return 0
	case "install":
		flags := flag.NewFlagSet("mcp install", flag.ContinueOnError)
		clientFlag := flags.String("client", "", "Comma-separated client names")
		all := flags.Bool("all", false, "Configure all detected supported MCP clients")
		dryRun := flags.Bool("dry-run", false, "Preview changes without modifying config files")
		uninstall := flags.Bool("uninstall", false, "Remove AgentScreen entries from client configs")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		if !*all && strings.TrimSpace(*clientFlag) == "" {
			fmt.Fprintln(os.Stderr, "agentscreen mcp install: specify --client <name> or --all")
			return 2
		}
		var selected []string
		if !*all {
			for _, part := range strings.Split(*clientFlag, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					selected = append(selected, trimmed)
				}
			}
		}
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "agentscreen mcp install: %v\n", err)
			return 1
		}
		exe, err := os.Executable()
		if err != nil {
			exe = "agentscreen"
		} else if resolved, symErr := filepath.EvalSymlinks(exe); symErr == nil {
			exe = resolved
		}
		results, err := mcp.Install(home, exe, selected, *dryRun, *uninstall)
		if err != nil {
			fmt.Fprintf(os.Stderr, "agentscreen mcp install: %v\n", err)
			return 1
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": true, "results": results})
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown mcp subcommand %q\n", args[0])
		return 2
	}
}

func darwinDesktopMCPHandler(client displaycore.DisplayClient) mcp.Handler {
	return mcp.Handler{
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
			return map[string]any{"sessions": sessions, "revision": rev}, nil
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
			return map[string]any{"sessionId": session.ID, "session": session}, nil
		},
		Renew: func(ctx context.Context, sessionID string, ttlSec int) (any, error) {
			session, err := client.Renew(ctx, sessionID, &ttlSec, false)
			if err != nil {
				return nil, err
			}
			return map[string]any{"sessionId": session.ID, "session": session}, nil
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
			return map[string]any{"sessionId": session.ID, "session": session}, nil
		},
		Close: func(ctx context.Context, sessionID string, _ bool) (any, error) {
			session, err := client.Close(ctx, sessionID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"sessionId": session.ID, "session": session}, nil
		},
		Capture: func(ctx context.Context, sessionID, output string) (any, error) {
			return captureDesktopMCPSession(ctx, client, sessionID, output)
		},
		RunAndCapture: func(ctx context.Context, args mcp.RunAndCaptureArgs) (any, error) {
			return runAndCaptureDesktopMCP(ctx, client, args)
		},
	}
}

func captureDesktopMCPSession(ctx context.Context, client displaycore.DisplayClient, sessionID, output string) (map[string]any, error) {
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
		staged, err := displaycore.WriteTempScreenshot(absOutput, displaycore.ScreenshotData{Data: res.PNG, SHA256: res.SHA256})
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
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			return nil, rErr
		}
		sum := sha256.Sum256(raw)
		sha = hex.EncodeToString(sum[:])
		byteCount = int64(len(raw))
	}
	width, height := 0, 0
	if res.Width != nil {
		width = *res.Width
	}
	if res.Height != nil {
		height = *res.Height
	}
	nonUniform, iw, ih := inspectDesktopPNG(path)
	if width == 0 {
		width = iw
	}
	if height == 0 {
		height = ih
	}
	backend := "macos"
	if doc, dErr := client.Doctor(ctx); dErr == nil {
		backend = string(doc.ResolvedBackend())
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

func runAndCaptureDesktopMCP(ctx context.Context, client displaycore.DisplayClient, args mcp.RunAndCaptureArgs) (any, error) {
	absOutput, err := filepath.Abs(args.Output)
	if err != nil {
		return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
	}
	var absEvDir string
	if strings.TrimSpace(args.EvidenceDir) != "" {
		absEvDir, err = filepath.Abs(args.EvidenceDir)
		if err != nil {
			return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
		}
		if err := os.MkdirAll(absEvDir, 0o700); err != nil {
			return nil, err
		}
	}
	size := geometry.Size{Width: args.Width, Height: args.Height}
	if err := size.Validate(); err != nil {
		return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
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
	closed := false
	defer func() {
		if !closed {
			cCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = client.Close(cCtx, session.ID)
		}
	}()
	if len(args.Command) > 0 {
		cmdCtx, cancel := context.WithTimeout(ctx, time.Duration(ttl)*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, args.Command[0], args.Command[1:]...)
		cmd.Env = append(os.Environ(), "AGENTSCREEN_SESSION_ID="+session.ID)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
				return nil, protocol.APIError{Code: protocol.ErrTimeout, Message: fmt.Sprintf("command timed out after %ds: %s", ttl, strings.TrimSpace(string(out)))}
			}
			if ctx.Err() != nil {
				return nil, protocol.APIError{Code: protocol.ErrCancelled, Message: "run_and_capture cancelled"}
			}
			return nil, protocol.APIError{Code: protocol.ErrCaptureFailed, Message: fmt.Sprintf("%v (%s)", runErr, strings.TrimSpace(string(out)))}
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
	capRes, err := captureDesktopMCPSession(ctx, client, session.ID, absOutput)
	if err != nil {
		return nil, err
	}
	cCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, closeErr := client.Close(cCtx, session.ID)
	cancel()
	closed = closeErr == nil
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

func inspectDesktopPNG(path string) (bool, int, int) {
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
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return false, 0, 0
	}
	r0, g0, b0, a0 := img.At(b.Min.X, b.Min.Y).RGBA()
	stepX := max(1, w/64)
	stepY := max(1, h/64)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r, g, bl, a := img.At(x, y).RGBA()
			if r != r0 || g != g0 || bl != b0 || a != a0 {
				return true, w, h
			}
		}
	}
	return false, w, h
}
