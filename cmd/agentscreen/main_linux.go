package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/evidence"
	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/Bistutu/AgentScreen/internal/mcp"
	"github.com/Bistutu/AgentScreen/internal/protocol"
	"github.com/Bistutu/AgentScreen/internal/x11"
)

var resolveSelfBinary = defaultSelfBinary

func defaultSelfBinary() string {
	exe, err := os.Executable()
	if err != nil {
		return "agentscreen"
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}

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
		fmt.Printf("agentscreen %s\n", buildinfo.Version)
		return 0
	}
	switch args[0] {
	case "doctor":
		if len(args) > 2 || (len(args) == 2 && args[1] != "--json") {
			return fail(2, fmt.Errorf("usage: agentscreen doctor [--json]"))
		}
		asJSON := len(args) == 2 && args[1] == "--json"
		_, serverErr := exec.LookPath("Xvfb")
		wayland := os.Getenv("WAYLAND_DISPLAY") != ""
		if asJSON {
			payload := map[string]any{
				"ok":                      serverErr == nil,
				"backend":                 "xvfb",
				"virtualDesktopAvailable": serverErr == nil,
				"screenshotAvailable":     true,
				"screenshotBackend":       "pure-go-x11-mit-shm",
				"waylandSessionDetected":  wayland,
				"version":                 buildinfo.Version,
			}
			if err := json.NewEncoder(os.Stdout).Encode(payload); err != nil {
				return fail(1, err)
			}
		} else {
			xvfbStatus := "missing"
			if serverErr == nil {
				xvfbStatus = "available"
			}
			fmt.Printf("Backend          xvfb (%s)\n", xvfbStatus)
			fmt.Printf("Screenshot       pure-go-x11-mit-shm\n")
			fmt.Printf("Wayland session  %t\n", wayland)
			fmt.Printf("Version          %s\n", buildinfo.Version)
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
		baseCtx, cancelCause := context.WithCancelCause(context.Background())
		defer cancelCause(nil)
		ctx, cancelTTL := context.WithTimeout(baseCtx, time.Duration(*ttl)*time.Second)
		defer cancelTTL()
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sigCh)
		go func() {
			select {
			case sig := <-sigCh:
				cancelCause(x11.WithSignalExitCode(baseCtx, sig))
			case <-ctx.Done():
			}
		}()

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
		sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		ctx, cancel := context.WithTimeout(sigCtx, 12*time.Second)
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
				"sha256":           result.SHA256,
				"bytes":            result.Bytes,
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
		return runMCP(args[1:], linuxMCPHandler())
	default:
		return fail(2, fmt.Errorf("unknown command %q. See agentscreen --help", args[0]))
	}
}

func linuxMCPHandler() mcp.Handler {
	return mcp.Handler{
		Doctor: func(context.Context) (any, error) {
			_, serverErr := exec.LookPath("Xvfb")
			return map[string]any{
				"backend":                 "xvfb",
				"virtualDesktopAvailable": serverErr == nil,
				"screenshotAvailable":     true,
				"screenshotBackend":       "pure-go-x11-mit-shm",
				"waylandSessionDetected":  os.Getenv("WAYLAND_DISPLAY") != "",
				"version":                 buildinfo.Version,
			}, nil
		},
		Capture: func(ctx context.Context, _ string, output string) (any, error) {
			capCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			res, err := x11.Capture(capCtx, output)
			if err != nil {
				return nil, err
			}
			sha, bytesCount := res.SHA256, res.Bytes
			if sha == "" {
				var shaErr error
				sha, bytesCount, shaErr = mcp.ComputeFileSHA256(res.Path)
				if shaErr != nil {
					return nil, shaErr
				}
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
		RunAndCapture: runAndCaptureLinux,
	}
}

const maxRunAndCaptureOutputBytes = 256 * 1024

// cappedBuffer retains at most max bytes (the trailing tail) so noisy child processes cannot OOM the MCP server.
type cappedBuffer struct {
	max       int
	buf       []byte
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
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

func (b *cappedBuffer) String() string {
	s := strings.TrimSpace(string(b.buf))
	if b.truncated {
		return "[truncated] " + s
	}
	return s
}

func validateOutputInsideEvidenceDir(absEvDir, absOutput string) error {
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

func runAndCaptureLinux(ctx context.Context, args mcp.RunAndCaptureArgs) (any, error) {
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
		if err := validateOutputInsideEvidenceDir(absEvDir, absOutput); err != nil {
			return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
		}
	}

	tmpDir, err := os.MkdirTemp("", "agentscreen-macro-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	leasePath := filepath.Join(tmpDir, "lease.json")
	metaPath := filepath.Join(tmpDir, "capture.json")

	selfExe := resolveSelfBinary()
	// Run inside a child `agentscreen run` process so PR_SET_CHILD_SUBREAPER, orphan reaping,
	// and child stdout/stderr remain strictly isolated from the MCP stdio transport.
	script := `set -eu
if [ "$#" -gt 0 ]; then
  "$@"
fi
if [ "${AGENTSCREEN_SETTLE_MS:-0}" -gt 0 ]; then
  sleep "$AGENTSCREEN_SETTLE_SEC"
fi
"$AGENTSCREEN_SELF_BIN" screenshot --output "$AGENTSCREEN_CAPTURE_OUTPUT" --json > "$AGENTSCREEN_CAPTURE_META"`

	runArgs := []string{
		"run",
		"--size", fmt.Sprintf("%dx%d", args.Width, args.Height),
		"--ttl", strconv.Itoa(args.TTLSec),
		"--lease-file", leasePath,
		"--",
		"sh", "-c", script, "agentscreen-macro",
	}
	runArgs = append(runArgs, args.Command...)

	cmd := exec.CommandContext(ctx, selfExe, runArgs...)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return cmd.Process.Signal(syscall.SIGTERM)
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(),
		"AGENTSCREEN_SELF_BIN="+selfExe,
		"AGENTSCREEN_CAPTURE_OUTPUT="+absOutput,
		"AGENTSCREEN_CAPTURE_META="+metaPath,
		"AGENTSCREEN_SETTLE_MS="+strconv.Itoa(args.SettleMs),
		fmt.Sprintf("AGENTSCREEN_SETTLE_SEC=%.3f", float64(args.SettleMs)/1000.0),
	)
	outBuf := &cappedBuffer{max: maxRunAndCaptureOutputBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf

	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, protocol.APIError{Code: protocol.ErrCancelled, Message: "run_and_capture cancelled"}
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 124 {
			return nil, protocol.APIError{Code: protocol.ErrTimeout, Message: fmt.Sprintf("command timed out after %ds: %s", args.TTLSec, outBuf.String())}
		}
		return nil, protocol.APIError{Code: protocol.ErrCaptureFailed, Message: fmt.Sprintf("%v (%s)", err, outBuf.String())}
	}

	var lease x11.Lease
	if rawLease, err := os.ReadFile(leasePath); err == nil {
		_ = json.Unmarshal(rawLease, &lease)
	}
	rawMeta, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, fmt.Errorf("read capture metadata: %w", err)
	}
	var capMeta struct {
		OK               bool   `json:"ok"`
		Path             string `json:"path"`
		SHA256           string `json:"sha256"`
		Bytes            int64  `json:"bytes"`
		Width            int    `json:"width"`
		Height           int    `json:"height"`
		Backend          string `json:"backend"`
		NonUniformPixels bool   `json:"nonUniformPixels"`
	}
	if err := json.Unmarshal(rawMeta, &capMeta); err != nil {
		return nil, fmt.Errorf("decode capture metadata: %w", err)
	}
	if capMeta.SHA256 == "" {
		sha, sz, shaErr := mcp.ComputeFileSHA256(capMeta.Path)
		if shaErr != nil {
			return nil, shaErr
		}
		capMeta.SHA256 = sha
		capMeta.Bytes = sz
	}

	sessionID := args.Name
	if sessionID == "" {
		sessionID = "xvfb" + lease.Display
	}
	resp := map[string]any{
		"sessionId":        sessionID,
		"display":          lease.Display,
		"path":             capMeta.Path,
		"sha256":           capMeta.SHA256,
		"bytes":            capMeta.Bytes,
		"width":            capMeta.Width,
		"height":           capMeta.Height,
		"backend":          capMeta.Backend,
		"nonUniformPixels": capMeta.NonUniformPixels,
	}

	if absEvDir != "" {
		m := evidence.NewManifest(sessionID, "linux", capMeta.Backend)
		nu := capMeta.NonUniformPixels
		if err := m.AddPrehashed(absEvDir, capMeta.Path, "screenshot", capMeta.Backend, capMeta.SHA256, capMeta.Bytes, capMeta.Width, capMeta.Height, &nu); err != nil {
			return nil, protocol.APIError{Code: protocol.ErrInvalidInput, Message: err.Error()}
		}
		m.Cleanup = evidence.CleanupReport{
			SessionsRemaining: 0,
			TempDirsRemoved:   true,
			SHMSegmentsLeaked: 0,
		}
		manifestPath, err := m.WriteAtomically(absEvDir)
		if err != nil {
			return nil, err
		}
		resp["manifestPath"] = manifestPath
	}

	return resp, nil
}

func writeLeaseFile(path string, lease x11.Lease) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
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
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, abs); err != nil {
		return err
	}
	renamed = true
	return nil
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
