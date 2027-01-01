//go:build darwin

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Bistutu/AgentScreen/internal/app"
	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/cli"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/macos"
	"github.com/Bistutu/AgentScreen/internal/mcp"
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
	return dispatchMCP(args, mcp.NewDarwinHandler(client))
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
