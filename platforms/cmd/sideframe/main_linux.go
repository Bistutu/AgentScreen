package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"sideframe.dev/platforms/internal/geometry"
	"sideframe.dev/platforms/internal/x11"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Println("Sideframe for Linux\n\nsideframe doctor\nsideframe run [--size 1920x1080] [--ttl 1800] [--json] -- <program> [args]\nsideframe screenshot --output <file.png>")
		return 0
	}
	switch args[0] {
	case "doctor":
		if len(args) > 2 || (len(args) == 2 && args[1] != "--json") {
			return fail(2, fmt.Errorf("usage: sideframe doctor [--json]"))
		}
		_, serverErr := exec.LookPath("Xvfb")
		_, captureErr := exec.LookPath("import")
		json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": serverErr == nil, "backend": "xvfb",
			"virtualDesktopAvailable": serverErr == nil, "screenshotAvailable": captureErr == nil})
		if serverErr != nil {
			return 1
		}
		return 0
	case "run":
		flags := flag.NewFlagSet("run", flag.ContinueOnError)
		sizeArg := flags.String("size", "1920x1080", "X11 framebuffer resolution")
		ttl := flags.Int("ttl", 1800, "Seconds before the workspace expires")
		report := flags.Bool("json", false, "Write lease metadata on stderr")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		size, err := geometry.Parse(*sizeArg)
		if err != nil {
			return fail(2, err)
		}
		if *ttl < 1 || *ttl > 86400 || flags.NArg() == 0 {
			return fail(2, fmt.Errorf("supply a program and a lease of 1–86400 seconds"))
		}
		ctx, cancelSignal := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancelSignal()
		ctx, cancelTTL := context.WithTimeout(ctx, time.Duration(*ttl)*time.Second)
		defer cancelTTL()
		code, err := x11.Run(ctx, size, flags.Args(), func(lease x11.Lease) {
			if *report {
				json.NewEncoder(os.Stderr).Encode(lease)
			}
		})
		return fail(code, err)
	case "screenshot":
		flags := flag.NewFlagSet("screenshot", flag.ContinueOnError)
		output := flags.String("output", "", "Screenshot PNG")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		if *output == "" || flags.NArg() != 0 {
			return fail(2, fmt.Errorf("usage: sideframe screenshot --output <file.png>"))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := x11.Screenshot(ctx, *output); err != nil {
			return fail(1, err)
		}
		fmt.Println(*output)
		return 0
	default:
		return fail(2, fmt.Errorf("unknown command %q. See sideframe --help", args[0]))
	}
}

func fail(code int, err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "sideframe: %v\n", err)
	}
	return code
}
