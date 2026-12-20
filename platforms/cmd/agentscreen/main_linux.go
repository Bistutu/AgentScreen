package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Bistutu/AgentScreen/platforms/internal/geometry"
	"github.com/Bistutu/AgentScreen/platforms/internal/mcp"
	"github.com/Bistutu/AgentScreen/platforms/internal/x11"
)

var version = "0.1.0-dev"

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Println("AgentScreen for Linux\n\n" +
			"agentscreen doctor [--json]\n" +
			"agentscreen run [--size 1920x1080] [--ttl 1800] [--lease-file <path> | --lease-fd <n> | --json] -- <program> [args]\n" +
			"agentscreen screenshot --output <file.png> [--json]\n" +
			"agentscreen mcp <serve|install|status>\n" +
			"agentscreen --version")
		return 0
	}
	if args[0] == "--version" || args[0] == "version" {
		fmt.Printf("agentscreen %s\n", version)
		return 0
	}
	switch args[0] {
	case "doctor":
		if len(args) > 2 || (len(args) == 2 && args[1] != "--json") {
			return fail(2, fmt.Errorf("usage: agentscreen doctor [--json]"))
		}
		_, serverErr := exec.LookPath("Xvfb")
		wayland := os.Getenv("WAYLAND_DISPLAY") != ""
		payload := map[string]any{
			"ok":                      serverErr == nil,
			"backend":                 "xvfb",
			"virtualDesktopAvailable": serverErr == nil,
			"screenshotAvailable":     true,
			"screenshotBackend":       "pure-go-x11-mit-shm",
			"waylandSessionDetected":  wayland,
			"version":                 version,
		}
		if err := json.NewEncoder(os.Stdout).Encode(payload); err != nil {
			return fail(1, err)
		}
		if serverErr != nil {
			return 1
		}
		return 0
	case "run":
		flags := flag.NewFlagSet("run", flag.ContinueOnError)
		sizeArg := flags.String("size", "1920x1080", "X11 framebuffer resolution")
		ttl := flags.Int("ttl", 1800, "Seconds before the workspace expires")
		report := flags.Bool("json", false, "Write lease metadata on stderr")
		leaseFile := flags.String("lease-file", "", "Write lease metadata JSON atomically to this file (0600)")
		leaseFD := flags.Int("lease-fd", -1, "Write lease metadata JSON to this open file descriptor")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		if *leaseFD >= 0 && *leaseFile != "" {
			return fail(2, fmt.Errorf("specify at most one of --lease-file or --lease-fd"))
		}
		if *leaseFD == 0 || *leaseFD == 1 || *leaseFD == 2 {
			return fail(2, fmt.Errorf("--lease-fd must be >= 3 to avoid corrupting stdin/stdout/stderr"))
		}
		size, err := geometry.Parse(*sizeArg)
		if err != nil {
			return fail(2, err)
		}
		if *ttl < 1 || *ttl > 86400 || flags.NArg() == 0 {
			return fail(2, fmt.Errorf("supply a program and a lease of 1–86400 seconds"))
		}
		ctx, cancelCause := context.WithCancelCause(context.Background())
		defer cancelCause(nil)
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sigCh)
		go func() {
			select {
			case sig := <-sigCh:
				cancelCause(x11.WithSignalExitCode(ctx, sig))
			case <-ctx.Done():
			}
		}()
		ctx, cancelTTL := context.WithTimeout(ctx, time.Duration(*ttl)*time.Second)
		defer cancelTTL()

		code, err := x11.Run(ctx, size, flags.Args(), func(lease x11.Lease) {
			if *leaseFile != "" {
				if writeErr := writeLeaseFile(*leaseFile, lease); writeErr != nil {
					fmt.Fprintf(os.Stderr, "agentscreen: write lease file: %v\n", writeErr)
				}
			}
			if *leaseFD >= 3 {
				if writeErr := writeLeaseFD(*leaseFD, lease); writeErr != nil {
					fmt.Fprintf(os.Stderr, "agentscreen: write lease fd: %v\n", writeErr)
				}
			}
			if *report {
				_ = json.NewEncoder(os.Stderr).Encode(lease)
			}
		})
		return fail(code, err)
	case "screenshot":
		flags := flag.NewFlagSet("screenshot", flag.ContinueOnError)
		output := flags.String("output", "", "Screenshot PNG")
		asJSON := flags.Bool("json", false, "Emit JSON metadata on stdout")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		if *output == "" || flags.NArg() != 0 {
			err := fmt.Errorf("usage: agentscreen screenshot --output <file.png> [--json]")
			if *asJSON {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
					"ok": false, "error": map[string]string{"code": "invalid_input", "message": err.Error()},
				})
				return 2
			}
			return fail(2, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		result, err := x11.Capture(ctx, *output)
		if err != nil {
			if *asJSON {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
					"ok": false, "error": map[string]string{"code": "capture_failed", "message": err.Error()},
				})
				return 1
			}
			return fail(1, err)
		}
		if *asJSON {
			if encErr := json.NewEncoder(os.Stdout).Encode(map[string]any{
				"ok":               true,
				"path":             result.Path,
				"width":            result.Width,
				"height":           result.Height,
				"backend":          result.Backend,
				"nonUniformPixels": result.NonUniformPixels,
			}); encErr != nil {
				return fail(1, encErr)
			}
			return 0
		}
		fmt.Println(result.Path)
		return 0
	case "mcp":
		return runMCP(args[1:], mcp.Handler{
			Doctor: func(context.Context) (any, error) {
				_, serverErr := exec.LookPath("Xvfb")
				return map[string]any{
					"backend":                 "xvfb",
					"virtualDesktopAvailable": serverErr == nil,
					"screenshotAvailable":     true,
					"screenshotBackend":       "pure-go-x11-mit-shm",
					"waylandSessionDetected":  os.Getenv("WAYLAND_DISPLAY") != "",
					"version":                 version,
				}, nil
			},
			Capture: func(ctx context.Context, _ string, output string) (any, error) {
				capCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
				defer cancel()
				res, err := x11.Capture(capCtx, output)
				if err != nil {
					return nil, err
				}
				sha, bytesCount, shaErr := mcp.ComputeFileSHA256(res.Path)
				if shaErr != nil {
					return nil, shaErr
				}
				return map[string]any{
					"path":             res.Path,
					"sha256":           sha,
					"bytes":            bytesCount,
					"width":            res.Width,
					"height":           res.Height,
					"backend":          res.Backend,
					"nonUniformPixels": res.NonUniformPixels,
				}, nil
			},
		})
	default:
		return fail(2, fmt.Errorf("unknown command %q. See agentscreen --help", args[0]))
	}
}

func writeLeaseFile(path string, lease x11.Lease) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	data, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".agentscreen-lease-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, abs)
}

func writeLeaseFD(fd int, lease x11.Lease) error {
	file := os.NewFile(uintptr(fd), "lease-fd")
	if file == nil {
		return fmt.Errorf("invalid file descriptor %d", fd)
	}
	defer file.Close()
	return json.NewEncoder(file).Encode(lease)
}

func fail(code int, err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentscreen: %v\n", err)
	}
	return code
}
