package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Bistutu/AgentScreen/internal/cli"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	_ "github.com/Bistutu/AgentScreen/internal/macos"
	"github.com/Bistutu/AgentScreen/internal/mcp"
	"github.com/Bistutu/AgentScreen/internal/service"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	rem, _, backendOverride, gErr := cli.ExtractGlobalFlags(args)
	if gErr != nil {
		return cli.Run(args, nil)
	}
	if len(rem) > 0 {
		switch rem[0] {
		case "serve":
			return runServe(rem[1:], backendOverride)
		case "mcp":
			return runDarwinMCP(rem[1:], backendOverride)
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

func runServe(args []string, backendOverride displaycore.BackendKind) int {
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

func runDarwinMCP(args []string, backendOverride displaycore.BackendKind) int {
	ep, err := displaycore.NewLocalEndpoint("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentscreen mcp: %v\n", err)
		return 1
	}
	pool := displaycore.NewLocalClientPool(ep, backendOverride, 4)
	defer pool.CloseAll()
	client := displaycore.NewLocalRPCClient(pool)
	return runMCP(args, mcp.NewDarwinHandler(client))
}
