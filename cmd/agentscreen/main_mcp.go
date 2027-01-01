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

	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/mcp"
)

func runMCP(args []string, h mcp.Handler) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Println("Usage:\n  agentscreen mcp serve\n  agentscreen mcp install [--client <name>] [--all] [--dry-run] [--uninstall]\n  agentscreen mcp status")
		return 0
	}
	switch args[0] {
	case "serve":
		if len(args) > 1 {
			fmt.Fprintf(os.Stderr, "agentscreen mcp serve: unexpected argument %q\n", args[1])
			return 2
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		h.Version = buildinfo.Version
		if err := mcp.Serve(ctx, os.Stdin, os.Stdout, h); err != nil {
			fmt.Fprintf(os.Stderr, "agentscreen mcp serve: %v\n", err)
			return 1
		}
		return 0
	case "status":
		if len(args) > 1 {
			fmt.Fprintf(os.Stderr, "agentscreen mcp status: unexpected argument %q\n", args[1])
			return 2
		}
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
		clientFlag := flags.String("client", "", "Comma-separated client names (e.g. claude-code,codex,cursor,antigravity)")
		all := flags.Bool("all", false, "Configure all detected supported MCP clients")
		dryRun := flags.Bool("dry-run", false, "Preview changes without modifying config files")
		uninstall := flags.Bool("uninstall", false, "Remove AgentScreen entries from client configs")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		if flags.NArg() != 0 {
			fmt.Fprintf(os.Stderr, "agentscreen mcp install: unexpected argument %q\n", flags.Arg(0))
			return 2
		}
		if *all && strings.TrimSpace(*clientFlag) != "" {
			fmt.Fprintln(os.Stderr, "agentscreen mcp install: specify either --all or --client, not both")
			return 2
		}
		if !*all && strings.TrimSpace(*clientFlag) == "" {
			fmt.Fprintln(os.Stderr, "agentscreen mcp install: specify --client <name> or --all")
			return 2
		}
		var selected []string
		if !*all {
			for _, part := range strings.Split(*clientFlag, ",") {
				trimmed := strings.TrimSpace(part)
				if trimmed != "" {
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
