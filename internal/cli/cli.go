package cli

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/geometry"
)

// ParsedCommand holds the decoded CLI request and global flags.
type ParsedCommand struct {
	Request         displaycore.DisplayRequest
	OutputPath      string
	JSON            bool
	BackendOverride displaycore.BackendKind
}

// CommandResult captures exit code and output streams for pure, testable CLI execution.
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// TransportFunc executes a DisplayRequest against the daemon or an in-memory stub.
type TransportFunc func(req displaycore.DisplayRequest, startIfNeeded bool, backend displaycore.BackendKind) (displaycore.DisplayResponse, error)

// Usage returns the formatted CLI help text matching AgentScreenCommand.swift.
func Usage() string {
	return fmt.Sprintf(`AgentScreen %s · Virtual displays for macOS

agentscreen create [--name <name>] [--size <WxH|720p|1080p|1440p|4k|portrait>] [--hidpi] [--ttl <seconds> | --persist]
agentscreen list
agentscreen renew <session> (--ttl <seconds> | --persist)
agentscreen screenshot <session> --output <file.png>
agentscreen move <session> --pid <pid> [--title <exact title> | --window <zero-based index>] [--fit]
agentscreen close (<session> | --all)
agentscreen doctor
agentscreen stop [--force]
agentscreen serve [--backend <macos|mock>]
agentscreen mcp <serve|install|status>

Global options:
  --json                 Emit structured JSON output
  --backend <macos|mock> Select display backend (or set AGENTSCREEN_BACKEND=mock)
  --version, -v          Show AgentScreen version
  --help, -h             Show this help

CLI displays expire after 30 minutes by default.
Serve starts a foreground control process for diagnostics without opening a window.`, buildinfo.Version)
}

// Run executes args against transport and writes stdout/stderr directly.
func Run(args []string, transport TransportFunc) int {
	res := Execute(args, transport)
	if res.Stdout != "" {
		_, _ = os.Stdout.WriteString(res.Stdout)
	}
	if res.Stderr != "" {
		_, _ = os.Stderr.WriteString(res.Stderr)
	}
	return res.ExitCode
}

// Execute parses and runs args purely, returning exit code, stdout, and stderr.
func Execute(args []string, transport TransportFunc) CommandResult {
	rem, wantJSON, _, gErr := ExtractGlobalFlags(args)
	if gErr != nil {
		return formatFailure(gErr, wantJSON)
	}
	if len(rem) == 0 || (len(rem) == 1 && (rem[0] == "--help" || rem[0] == "-h" || rem[0] == "help")) {
		return CommandResult{ExitCode: 0, Stdout: Usage() + "\n"}
	}
	if len(rem) == 1 && (rem[0] == "--version" || rem[0] == "-v" || rem[0] == "version") {
		if wantJSON {
			return CommandResult{ExitCode: 0, Stdout: fmt.Sprintf("{\"ok\":true,\"version\":%q}\n", buildinfo.Version)}
		}
		return CommandResult{ExitCode: 0, Stdout: buildinfo.Version + "\n"}
	}
	for i := 0; i < len(rem); i++ {
		a := rem[i]
		if flagTakesValue(a) {
			i++
			continue
		}
		if a == "--help" || a == "-h" {
			return CommandResult{ExitCode: 0, Stdout: Usage() + "\n"}
		}
	}

	cmd, err := Parse(args)
	if err != nil {
		return formatFailure(asDisplayFailure(err), wantJSON)
	}
	if transport == nil {
		return formatFailure(displaycore.NewFailure(displaycore.CodeTransport, "No AgentScreen transport configured."), wantJSON)
	}

	reply, err := transport(cmd.Request, cmd.Request.Operation != displaycore.OpStop, cmd.BackendOverride)
	if err != nil {
		return formatFailure(asDisplayFailure(err), wantJSON)
	}
	if reply.Error != nil {
		return formatFailure(reply.Error, wantJSON)
	}

	if cmd.OutputPath != "" && len(reply.PNG) > 0 {
		absPath, err := filepath.Abs(cmd.OutputPath)
		if err != nil {
			return formatFailure(displaycore.NewFailure(displaycore.CodeCaptureFailed, err.Error()), wantJSON)
		}
		clean := filepath.Clean(absPath)
		staged, err := displaycore.WriteTempScreenshot(clean, displaycore.ScreenshotData{
			Data:   reply.PNG,
			SHA256: reply.SHA256,
		})
		if err != nil {
			return formatFailure(asDisplayFailure(err), wantJSON)
		}
		if err := displaycore.CommitTempFile(staged); err != nil {
			return formatFailure(asDisplayFailure(err), wantJSON)
		}
		reply.PNG = nil
		reply.Path = clean
		if reply.SHA256 == "" {
			reply.SHA256 = staged.SHA256
		}
	}

	if cmd.JSON {
		raw, err := displaycore.MarshalJSONCompact(reply)
		if err != nil {
			return formatFailure(displaycore.NewFailure(displaycore.CodeTransport, err.Error()), wantJSON)
		}
		return CommandResult{ExitCode: 0, Stdout: string(raw) + "\n"}
	}
	return CommandResult{ExitCode: 0, Stdout: formatText(reply)}
}

func flagTakesValue(flag string) bool {
	switch flag {
	case "--name", "--size", "--ttl", "--pid", "--window", "--title", "--output", "-o":
		return true
	default:
		return false
	}
}

func canonicalFlag(flag string) string {
	if flag == "-o" {
		return "--output"
	}
	return flag
}

// ExtractGlobalFlags strips --json and --backend <macos|mock> (or --backend=...) from args
// in a single pass while leaving value tokens of known flags untouched.
func ExtractGlobalFlags(args []string) (remaining []string, wantJSON bool, backend displaycore.BackendKind, err *displaycore.DisplayFailure) {
	remaining = make([]string, 0, len(args))
	var pendingErr *displaycore.DisplayFailure
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case flagTakesValue(arg):
			remaining = append(remaining, arg)
			if i+1 < len(args) {
				remaining = append(remaining, args[i+1])
				i++
			}
		case arg == "--json":
			wantJSON = true
		case arg == "--backend":
			if i+1 >= len(args) {
				if pendingErr == nil {
					pendingErr = displaycore.NewFailure(displaycore.CodeInvalidInput, "Missing value for --backend (use macos or mock).")
				}
				continue
			}
			raw := args[i+1]
			i++
			parsed, ok := displaycore.ParseBackendKind(raw)
			if !ok {
				if pendingErr == nil {
					pendingErr = displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Unknown backend “%s”. Use macos or mock.", raw))
				}
				continue
			}
			backend = parsed
		case strings.HasPrefix(arg, "--backend="):
			raw := strings.TrimPrefix(arg, "--backend=")
			parsed, ok := displaycore.ParseBackendKind(raw)
			if !ok {
				if pendingErr == nil {
					pendingErr = displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Unknown backend “%s”. Use macos or mock.", raw))
				}
				continue
			}
			backend = parsed
		default:
			remaining = append(remaining, arg)
		}
	}
	if pendingErr != nil {
		return nil, wantJSON, "", pendingErr
	}
	return remaining, wantJSON, backend, nil
}

// Parse validates and parses CLI arguments into a ParsedCommand.
func Parse(args []string) (ParsedCommand, error) {
	rem, wantJSON, backend, gErr := ExtractGlobalFlags(args)
	if gErr != nil {
		return ParsedCommand{}, gErr
	}
	if len(rem) == 0 {
		return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Missing command. See agentscreen --help.")
	}

	opName := rem[0]
	cur := argCursor{values: rem[1:]}
	if opName == "close" && len(cur.values) > 0 && cur.values[0] == "--all" {
		cur.values = cur.values[1:]
		if len(cur.values) > 0 {
			return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Unexpected argument after close --all.")
		}
		return ParsedCommand{
			Request:         displaycore.NewRequest(displaycore.OpCloseAll),
			JSON:            wantJSON,
			BackendOverride: backend,
		}, nil
	}

	op := displaycore.Operation(opName)
	switch op {
	case displaycore.OpDoctor, displaycore.OpList, displaycore.OpCreate,
		displaycore.OpClose, displaycore.OpRenew, displaycore.OpScreenshot,
		displaycore.OpMove, displaycore.OpStop:
	default:
		return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Unknown command “%s”. See agentscreen --help.", opName))
	}

	req := displaycore.NewRequest(op)
	var outputPath string
	seen := make(map[string]struct{})

	switch op {
	case displaycore.OpClose, displaycore.OpRenew, displaycore.OpScreenshot, displaycore.OpMove:
		rawID, err := cur.value("session UUID")
		if err != nil {
			return ParsedCommand{}, err
		}
		if _, err := displaycore.ParseUUID(rawID); err != nil {
			return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Use the session UUID from agentscreen list.")
		}
		req.ID = strings.ToUpper(rawID)
	case displaycore.OpCreate:
		sz := geometry.Preset1080p.Size()
		req.Size = &sz
	}

	for len(cur.values) > 0 {
		flag := cur.pop()
		canon := canonicalFlag(flag)
		if _, dup := seen[canon]; dup {
			return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Repeated option %s.", flag))
		}
		seen[canon] = struct{}{}

		switch {
		case op == displaycore.OpCreate && flag == "--name":
			v, err := cur.value(flag)
			if err != nil {
				return ParsedCommand{}, err
			}
			req.Name = &v
		case op == displaycore.OpCreate && flag == "--size":
			v, err := cur.value(flag)
			if err != nil {
				return ParsedCommand{}, err
			}
			sz, err := geometry.Parse(v)
			if err != nil {
				return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, err.Error())
			}
			req.Size = &sz
		case op == displaycore.OpCreate && flag == "--hidpi":
			b := true
			req.HiDPI = &b
		case (op == displaycore.OpCreate || op == displaycore.OpRenew) && flag == "--ttl":
			n, err := cur.integer(flag, 1, displaycore.MaximumTTL)
			if err != nil {
				return ParsedCommand{}, err
			}
			req.TTL = &n
		case (op == displaycore.OpCreate || op == displaycore.OpRenew) && flag == "--persist":
			b := true
			req.Persist = &b
		case op == displaycore.OpMove && flag == "--pid":
			n, err := cur.integer(flag, 1, math.MaxInt32)
			if err != nil {
				return ParsedCommand{}, err
			}
			pid := int32(n)
			req.PID = &pid
		case op == displaycore.OpMove && flag == "--window":
			n, err := cur.integer(flag, 0, 4096)
			if err != nil {
				return ParsedCommand{}, err
			}
			req.Window = &n
		case op == displaycore.OpMove && flag == "--title":
			v, err := cur.value(flag)
			if err != nil {
				return ParsedCommand{}, err
			}
			req.Name = &v
		case op == displaycore.OpMove && flag == "--fit":
			b := true
			req.FitIfNeeded = &b
		case op == displaycore.OpScreenshot && (flag == "--output" || flag == "-o"):
			rawPath, err := cur.valueRejectingShortFlag(flag)
			if err != nil {
				return ParsedCommand{}, err
			}
			outputPath = rawPath
			absPath, err := filepath.Abs(rawPath)
			if err != nil {
				return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, err.Error())
			}
			clean := filepath.Clean(absPath)
			req.OutputPath = &clean
		case op == displaycore.OpStop && flag == "--force":
			b := true
			req.Force = &b
		default:
			return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Unexpected argument %s. See agentscreen --help.", flag))
		}
	}

	if op == displaycore.OpCreate {
		if _, hasPersist := seen["--persist"]; hasPersist {
			if req.TTL != nil {
				return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Choose --persist or --ttl.")
			}
		} else if req.TTL == nil {
			defTTL := 1800
			req.TTL = &defTTL
		}
	}
	if op == displaycore.OpScreenshot && outputPath == "" {
		return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply --output <file.png>.")
	}
	if op == displaycore.OpRenew {
		if _, hasPersist := seen["--persist"]; hasPersist {
			if req.TTL != nil {
				return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Choose --persist or --ttl.")
			}
		} else if req.TTL == nil {
			return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply --ttl <seconds> or --persist.")
		}
	}
	if op == displaycore.OpMove {
		if req.PID == nil {
			return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply --pid <pid>.")
		}
		if req.Name != nil && req.Window != nil {
			return ParsedCommand{}, displaycore.NewFailure(displaycore.CodeInvalidInput, "Choose --title or --window.")
		}
	}

	return ParsedCommand{
		Request:         req,
		OutputPath:      outputPath,
		JSON:            wantJSON,
		BackendOverride: backend,
	}, nil
}

func formatFailure(f *displaycore.DisplayFailure, wantJSON bool) CommandResult {
	code := 1
	if f.Code == displaycore.CodeInvalidInput {
		code = 2
	}
	if wantJSON {
		raw, err := displaycore.MarshalJSONCompact(displaycore.DisplayResponse{Error: f})
		if err != nil {
			return CommandResult{ExitCode: code, Stdout: "{\"ok\":false}\n"}
		}
		return CommandResult{ExitCode: code, Stdout: string(raw) + "\n"}
	}
	return CommandResult{ExitCode: code, Stderr: fmt.Sprintf("agentscreen: %s\n", f.Message)}
}

func formatText(res displaycore.DisplayResponse) string {
	var lines []string
	switch {
	case res.Sessions != nil:
		if len(res.Sessions) == 0 {
			lines = append(lines, "No virtual displays.")
		} else {
			for _, s := range res.Sessions {
				lines = append(lines, sessionLine(s))
			}
		}
	case res.Path != "":
		lines = append(lines, res.Path)
	case res.Session != nil:
		lines = append(lines, sessionLine(*res.Session))
	case res.Doctor != nil:
		d := *res.Doctor
		avail := "unavailable"
		if d.VirtualDisplayAvailable {
			avail = "available"
		}
		sr := "requires permission"
		if d.ScreenRecordingGranted {
			sr = "granted"
		}
		ax := "requires permission"
		if d.AccessibilityGranted {
			ax = "granted"
		}
		lines = append(lines,
			fmt.Sprintf("Backend          %s", d.ResolvedBackend()),
			fmt.Sprintf("Virtual display  %s", avail),
			fmt.Sprintf("Screen recording %s", sr),
			fmt.Sprintf("Accessibility    %s", ax),
			fmt.Sprintf("Service PID      %d", d.PID),
		)
		if d.Version != "" {
			lines = append(lines, fmt.Sprintf("Version          %s", d.Version))
		}
	default:
		lines = append(lines, "AgentScreen is stopping.")
	}
	return strings.Join(lines, "\n") + "\n"
}

func sessionLine(s displaycore.DisplaySession) string {
	status := "offline"
	if s.Online() {
		status = "online"
	}
	hidpi := ""
	if s.IsHiDPI() {
		hidpi = "\tHiDPI"
	}
	return fmt.Sprintf("%s\t%s\t%d×%d\t%s%s", s.ID, s.Name, s.Size.Width, s.Size.Height, status, hidpi)
}

func asDisplayFailure(err error) *displaycore.DisplayFailure {
	if df, ok := displaycore.AsFailure(err); ok {
		return df
	}
	return displaycore.NewFailure(displaycore.CodeTransport, err.Error())
}

type argCursor struct {
	values []string
}

func (c *argCursor) pop() string {
	v := c.values[0]
	c.values = c.values[1:]
	return v
}

func (c *argCursor) value(flag string) (string, error) {
	if len(c.values) == 0 {
		return "", displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Missing value for %s.", flag))
	}
	next := c.pop()
	if next == "" || strings.HasPrefix(next, "--") {
		return "", displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Missing value for %s.", flag))
	}
	return next, nil
}

func (c *argCursor) valueRejectingShortFlag(flag string) (string, error) {
	if len(c.values) == 0 {
		return "", displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Missing value for %s.", flag))
	}
	next := c.pop()
	if next == "" || strings.HasPrefix(next, "--") || (len(next) > 1 && strings.HasPrefix(next, "-")) {
		return "", displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("Missing value for %s.", flag))
	}
	return next, nil
}

func (c *argCursor) integer(flag string, minVal, maxVal int) (int, error) {
	raw, err := c.value(flag)
	if err != nil {
		return 0, err
	}
	n, convErr := strconv.Atoi(raw)
	if convErr != nil || n < minVal || n > maxVal {
		return 0, displaycore.NewFailure(displaycore.CodeInvalidInput, fmt.Sprintf("%s expects an integer from %d to %d.", flag, minVal, maxVal))
	}
	return n, nil
}
