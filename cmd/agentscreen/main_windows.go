package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/mcp"
	"github.com/Bistutu/AgentScreen/internal/protocol"
	"github.com/Bistutu/AgentScreen/internal/winmonitor"
)

var listMonitors = winmonitor.List

func main() {
	winmonitor.EnableDesktopPixels()
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(`AgentScreen for Windows (experimental x64 driver-dependent preview)

agentscreen doctor [--json]
agentscreen list [--json]
agentscreen screenshot --display <device> --output <file.png> [--json]
agentscreen move --display <device> --pid <pid> [--window <index>] [--json]
agentscreen mcp <serve|install|status>
agentscreen --version

Connect a non-primary Virtual Display Driver output before capture or move.`)
		return 0
	}
	if args[0] == "--version" || args[0] == "version" {
		fmt.Printf("agentscreen %s\n", buildinfo.Version)
		return 0
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	wantJSON := flags.Bool("json", false, "Emit JSON metadata")
	switch args[0] {
	case "doctor":
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return 2
		}
		list, err := listMonitors()
		desktopOK := err == nil && len(list) > 0
		virtualCount := 0
		for _, m := range list {
			if m.RecognizedVirtual && !m.Primary {
				virtualCount++
			}
		}
		if *wantJSON {
			reply := map[string]any{
				"ok":                  desktopOK,
				"backend":             "windows-byo-vdd",
				"experimental":        true,
				"version":             buildinfo.Version,
				"desktopAvailable":    desktopOK,
				"displayCount":        len(list),
				"virtualDisplayCount": virtualCount,
				"sessions":            list,
			}
			if err != nil {
				reply["error"] = err.Error()
			}
			_ = json.NewEncoder(os.Stdout).Encode(reply)
		} else {
			status := "unavailable"
			if desktopOK {
				status = "available"
			}
			fmt.Printf("Desktop session  %s\n", status)
			fmt.Printf("Displays         %d total (%d non-primary virtual)\n", len(list), virtualCount)
			fmt.Printf("Version          %s\n", buildinfo.Version)
			if err != nil {
				fmt.Fprintf(os.Stderr, "agentscreen: %v\n", err)
			}
		}
		if !desktopOK {
			return 1
		}
		return 0
	case "list":
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return 2
		}
		list, err := listMonitors()
		if err != nil {
			return fail(*wantJSON, 1, err)
		}
		if *wantJSON {
			return success(map[string]any{"ok": true, "sessions": list})
		}
		for _, m := range list {
			role := "secondary"
			if m.Primary {
				role = "primary"
			} else if m.RecognizedVirtual {
				role = "virtual"
			}
			fmt.Printf("%s (%s) %dx%d\n", m.Device, role, m.Bounds.Right-m.Bounds.Left, m.Bounds.Bottom-m.Bounds.Top)
		}
		return 0
	case "move":
		device := flags.String("display", "", "Device returned by list")
		pid := flags.Uint("pid", 0, "GUI application PID")
		index := flags.Int("window", -1, "Zero-based window index")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *pid == 0 || uint64(*pid) > math.MaxUint32 || *index < -1 || *device == "" {
			return fail(*wantJSON, 2, fmt.Errorf("supply --display and --pid, with an optional --window index"))
		}
		monitor, err := winmonitor.Virtual(*device)
		if err != nil {
			return fail(*wantJSON, 1, err)
		}
		if err := winmonitor.Move(monitor, uint32(*pid), *index); err != nil {
			return fail(*wantJSON, 1, err)
		}
		if *wantJSON {
			return success(map[string]any{"ok": true, "session": monitor})
		}
		fmt.Println(monitor.Device)
		return 0
	case "screenshot":
		device := flags.String("display", "", "Device returned by list")
		output := flags.String("output", "", "Screenshot PNG")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *device == "" || *output == "" {
			return fail(*wantJSON, 2, fmt.Errorf("supply --display and --output"))
		}
		monitor, err := winmonitor.Virtual(*device)
		if err != nil {
			return fail(*wantJSON, 1, err)
		}
		path, err := filepath.Abs(*output)
		if err != nil {
			return fail(*wantJSON, 1, err)
		}
		if err := winmonitor.Screenshot(monitor, path); err != nil {
			return fail(*wantJSON, 1, err)
		}
		if *wantJSON {
			return success(map[string]any{"ok": true, "session": monitor, "path": path})
		}
		fmt.Println(path)
		return 0
	case "mcp":
		return runMCP(args[1:], windowsMCPHandler())
	default:
		return fail(false, 2, fmt.Errorf("unknown command %q. See agentscreen --help", args[0]))
	}
}

func windowsMCPHandler() mcp.Handler {
	return mcp.Handler{
		Doctor: func(_ context.Context) (any, error) {
			list, err := listMonitors()
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"backend":         "windows-byo-vdd",
				"experimental":    true,
				"displayCount":    len(list),
				"version":         buildinfo.Version,
				"knownLimitation": "ARM64 capture returns black frames under GDI BitBlt; x64 BYO Virtual Display Driver recommended",
			}, nil
		},
		List: func(_ context.Context) (any, error) {
			list, err := listMonitors()
			if err != nil {
				return nil, err
			}
			return map[string]any{"sessions": list}, nil
		},
		Move: func(_ context.Context, sessionID string, pid int, title string) (any, error) {
			if pid <= 0 || int64(pid) > math.MaxUint32 {
				return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: "pid must be between 1 and 4294967295"}
			}
			if strings.TrimSpace(title) != "" {
				return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: "title filtering is not supported on windows-byo-vdd"}
			}
			monitor, err := winmonitor.Virtual(sessionID)
			if err != nil {
				return nil, err
			}
			if err := winmonitor.Move(monitor, uint32(pid), -1); err != nil {
				return nil, err
			}
			return map[string]any{"session": monitor}, nil
		},
		Capture: func(_ context.Context, sessionID, output string) (any, error) {
			monitor, err := winmonitor.Virtual(sessionID)
			if err != nil {
				return nil, err
			}
			path, err := filepath.Abs(output)
			if err != nil {
				return nil, err
			}
			res, err := winmonitor.Capture(monitor, path)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"path":             res.Path,
				"sha256":           res.SHA256,
				"bytes":            res.Bytes,
				"width":            res.Width,
				"height":           res.Height,
				"backend":          "windows-byo-vdd",
				"nonUniformPixels": res.NonUniformPixels,
			}, nil
		},
	}
}

func success(reply map[string]any) int {
	if err := json.NewEncoder(os.Stdout).Encode(reply); err != nil {
		return fail(true, 1, err)
	}
	return 0
}

func fail(asJSON bool, code int, err error) int {
	if asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": false, "error": err.Error()})
	} else {
		fmt.Fprintf(os.Stderr, "agentscreen: %v\n", err)
	}
	return code
}
