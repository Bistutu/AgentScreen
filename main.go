package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Bistutu/AgentScreen/internal/app"
	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/Bistutu/AgentScreen/internal/service"
	"github.com/egoist/mygo"
)

//go:embed all:frontend/dist
var embeddedFrontend embed.FS

func main() {
	// Fast-path 1: Pure reflection binding generation (`CGO_ENABLED=0 go tool mygo generate`).
	if os.Getenv("MYGO_GENERATE") != "" {
		mygo.Bind(&app.StudioService{})
		if err := mygo.App.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}

	args := os.Args[1:]
	displayVer := strings.TrimPrefix(buildinfo.Version, "v")

	// Fast-path 2: --version / -v (when passed alone).
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-v") {
		fmt.Printf("AgentScreen %s (%s)\n", displayVer, buildinfo.Commit)
		return
	}

	// Fast-path 3: --headless-bridge <addr> (zero AppKit GUI, in-process service + loopback HTTP/SSE).
	if handled, code := maybeRunHeadlessBridge(args, displayVer); handled {
		if code != 0 {
			os.Exit(code)
		}
		return
	}

	// Fast-path 4: CLI / daemon / MCP subcommands.
	if !geometry.ShouldLaunchGUI(args) {
		os.Exit(runCLIMode(args))
	}

	// Path 5: Default MyGo desktop Studio GUI launch.
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	resolvedBackend := service.ResolveBackendKind("")
	hooks := platformDesktopHooks(resolvedBackend, false)
	svc, err := app.NewStudioService(app.ServiceOptions{
		Version:        displayVer,
		Backend:        resolvedBackend,
		EmitMyGoEvents: true,
		Headless:       false,
		Hooks:          hooks,
	})
	if err != nil {
		log.Fatalf("init studio service: %v", err)
	}
	runDesktopApp(svc, displayVer)
}

func maybeRunHeadlessBridge(args []string, displayVer string) (bool, int) {
	if !hasFlag(args, "--headless-bridge") {
		return false, 0
	}
	fs := flag.NewFlagSet("headless-bridge", flag.ContinueOnError)
	addr := fs.String("headless-bridge", "", "Loopback listen address (e.g. 127.0.0.1:17866)")
	backendFlag := fs.String("backend", "", "Display backend override (macos or mock)")
	staticDir := fs.String("static-dir", strings.TrimSpace(os.Getenv("AGENTSCREEN_STATIC_DIR")), "Optional directory serving built frontend/dist at /")
	token := fs.String("token", strings.TrimSpace(os.Getenv("AGENTSCREEN_BRIDGE_TOKEN")), "Optional Bearer token required for /api/* routes")
	saveDir := fs.String("save-dir", "", "Optional directory for SaveScreenshot output in headless mode")
	if err := fs.Parse(args); err != nil {
		return true, 2
	}
	if strings.TrimSpace(*addr) == "" {
		fmt.Fprintln(os.Stderr, "agentscreen: --headless-bridge requires a loopback address (e.g. 127.0.0.1:17866)")
		return true, 2
	}
	var explicit displaycore.BackendKind
	if raw := strings.TrimSpace(*backendFlag); raw != "" {
		parsed, ok := displaycore.ParseBackendKind(raw)
		if !ok {
			fmt.Fprintf(os.Stderr, "agentscreen: unknown backend %q (use macos or mock)\n", raw)
			return true, 2
		}
		explicit = parsed
	}
	resolved := service.ResolveBackendKind(explicit)
	svc, err := app.NewStudioService(app.ServiceOptions{
		Version:        displayVer,
		Backend:        resolved,
		Direct:         true,
		EmitMyGoEvents: false,
		Headless:       true,
		SaveDir:        strings.TrimSpace(*saveDir),
		Hooks:          platformDesktopHooks(resolved, true),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentscreen: init headless service: %v\n", err)
		return true, 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := app.StartService(svc, ctx); err != nil {
		fmt.Fprintf(os.Stderr, "agentscreen: start headless service: %v\n", err)
		_ = app.CloseService(svc)
		return true, 1
	}
	defer func() {
		_ = app.CloseService(svc)
	}()

	if err := app.ServeHTTPBridgeWithOptions(ctx, *addr, svc, app.BridgeOptions{
		Token:     strings.TrimSpace(*token),
		StaticDir: strings.TrimSpace(*staticDir),
	}); err != nil {
		fmt.Fprintf(os.Stderr, "agentscreen: serve headless bridge: %v\n", err)
		return true, 1
	}
	return true, 0
}

func hasFlag(args []string, name string) bool {
	prefix := name + "="
	for _, a := range args {
		if a == name || strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}
