package mcp

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Bistutu/AgentScreen/platforms/internal/protocol"
)

// SupportedProtocolVersions lists MCP revisions negotiated from newest to oldest.
var SupportedProtocolVersions = []string{
	"2026-07-28",
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

// Handler executes real platform operations behind the MCP tool surface.
type Handler struct {
	Version  string
	Doctor   func(ctx context.Context) (any, error)
	List     func(ctx context.Context) (any, error)
	Capture  func(ctx context.Context, sessionID, output string) (any, error)
	Create   func(ctx context.Context, name string, width, height, ttlSec int) (any, error)
	Renew    func(ctx context.Context, sessionID string, ttlSec int) (any, error)
	Move     func(ctx context.Context, sessionID string, pid int, title string) (any, error)
	Close    func(ctx context.Context, sessionID string, force bool) (any, error)
	InputReq func(ctx context.Context, seconds int, reason string) (any, error)
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve runs a stdio NDJSON MCP server strictly writing protocol messages to out.
func Serve(ctx context.Context, in io.Reader, out io.Writer, h Handler) error {
	if h.Version == "" {
		h.Version = "0.1.0-dev"
	}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "invalid JSON"},
			})
			continue
		}
		// Notifications have no id and require no reply.
		if len(req.ID) == 0 {
			continue
		}
		resp := dispatch(ctx, req, h)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func negotiateVersion(requested string) string {
	for _, v := range SupportedProtocolVersions {
		if requested == v {
			return v
		}
	}
	return SupportedProtocolVersions[0]
}

func dispatch(ctx context.Context, req rpcRequest, h Handler) rpcResponse {
	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": negotiateVersion(params.ProtocolVersion),
				"serverInfo": map[string]any{
					"name":    "agentscreen",
					"version": h.Version,
				},
				"capabilities": map[string]any{
					"tools":     map[string]any{},
					"resources": map[string]any{},
					"prompts":   map[string]any{},
				},
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": DefaultTools()}}
	case "tools/call":
		return handleToolCall(ctx, req, h)
	case "resources/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resources": Resources()}}
	case "resources/read":
		return handleResourceRead(ctx, req, h)
	case "skills/list":
		sum := sha256.Sum256([]byte(embeddedSkill))
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"skills": []map[string]any{{
				"uri":    "skill://agentscreen/SKILL.md",
				"name":   "agentscreen",
				"bytes":  len(embeddedSkill),
				"sha256": hex.EncodeToString(sum[:]),
			}},
		}}
	case "skills/get":
		sum := sha256.Sum256([]byte(embeddedSkill))
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"uri":     "skill://agentscreen/SKILL.md",
			"name":    "agentscreen",
			"content": embeddedSkill,
			"sha256":  hex.EncodeToString(sum[:]),
		}}
	case "prompts/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"prompts": Prompts()}}
	case "prompts/get":
		return handlePromptGet(req)
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func handleToolCall(ctx context.Context, req rpcRequest, h Handler) rpcResponse {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid tools/call params"}}
	}
	var res any
	var err error
	switch params.Name {
	case "agentscreen_doctor":
		res, err = callOrUnsupported(h.Doctor, ctx, params.Name)
	case "agentscreen_list_sessions":
		res, err = callOrUnsupported(h.List, ctx, params.Name)
	case "agentscreen_capture":
		output := strArg(params.Arguments, "output")
		if output == "" {
			err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "output path is required"}
		} else if h.Capture == nil {
			err = unsupported(params.Name)
		} else {
			res, err = h.Capture(ctx, strArg(params.Arguments, "sessionId"), output)
		}
	case "agentscreen_create_session":
		if h.Create == nil {
			err = unsupported(params.Name)
		} else {
			res, err = h.Create(ctx, strArg(params.Arguments, "name"), intArg(params.Arguments, "width", 1920), intArg(params.Arguments, "height", 1080), intArg(params.Arguments, "ttlSec", 1800))
		}
	case "agentscreen_renew_session":
		if h.Renew == nil {
			err = unsupported(params.Name)
		} else {
			res, err = h.Renew(ctx, strArg(params.Arguments, "sessionId"), intArg(params.Arguments, "ttlSec", 1800))
		}
	case "agentscreen_move_windows":
		if h.Move == nil {
			err = unsupported(params.Name)
		} else {
			res, err = h.Move(ctx, strArg(params.Arguments, "sessionId"), intArg(params.Arguments, "pid", 0), strArg(params.Arguments, "title"))
		}
	case "agentscreen_close_session":
		if h.Close == nil {
			err = unsupported(params.Name)
		} else {
			force, _ := params.Arguments["force"].(bool)
			res, err = h.Close(ctx, strArg(params.Arguments, "sessionId"), force)
		}
	case "agentscreen_request_input_lease":
		secs := intArg(params.Arguments, "seconds", 0)
		reason := strArg(params.Arguments, "reason")
		if secs < 10 || secs > 600 || strings.TrimSpace(reason) == "" {
			err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "seconds must be 10..600 and reason must be non-empty"}
		} else if h.InputReq == nil {
			// Never silently escalate to real host input without explicit approval UI.
			err = protocol.APIError{Code: protocol.ErrInputLeaseDenied, Message: "interactive input lease approval is not available on this host"}
		} else {
			res, err = h.InputReq(ctx, secs, reason)
		}
	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "unknown tool: " + params.Name}}
	}
	if err != nil {
		msg := err.Error()
		if api, ok := err.(protocol.APIError); ok && api.Message != "" {
			msg = api.Message
		}
		payload, _ := json.Marshal(protocol.Failure(params.Name, errorCodeOf(err), msg))
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": string(payload)}},
			},
		}
	}
	payload, _ := json.Marshal(protocol.Success(params.Name, res))
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"isError": false,
			"content": []map[string]any{{"type": "text", "text": string(payload)}},
		},
	}
}

func handleResourceRead(ctx context.Context, req rpcRequest, h Handler) rpcResponse {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid resources/read params"}}
	}
	switch params.URI {
	case "skill://agentscreen/SKILL.md":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"contents": []map[string]any{{
				"uri":      params.URI,
				"mimeType": "text/markdown",
				"text":     embeddedSkill,
			}},
		}}
	case "agentscreen://sessions":
		res, err := callOrUnsupported(h.List, ctx, "agentscreen_list_sessions")
		if err != nil {
			res = map[string]any{"sessions": []any{}, "note": err.Error()}
		}
		raw, _ := json.Marshal(res)
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"contents": []map[string]any{{
				"uri":      params.URI,
				"mimeType": "application/json",
				"text":     string(raw),
			}},
		}}
	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32002, Message: "resource not found: " + params.URI}}
	}
}

func handlePromptGet(req rpcRequest) rpcResponse {
	var params struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid prompts/get params"}}
	}
	switch params.Name {
	case "agentscreen_qa_extension":
		extDir := params.Arguments["extension_dir"]
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"description": "Focus-safe browser extension QA workflow",
			"messages": []map[string]any{{
				"role": "user",
				"content": map[string]any{
					"type": "text",
					"text": fmt.Sprintf("Run `agentscreen_doctor`, provision an isolated virtual display, load unpacked extension %q using a fresh temp profile (prefer Chrome for Testing/Chromium on Chrome 137+), capture disk-first evidence via `agentscreen_capture`, verify `nonUniformPixels: true`, and close the display.", extDir),
				},
			}},
		}}
	case "agentscreen_qa_native_app":
		cmd := params.Arguments["app_command"]
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"description": "Native desktop / Electron QA workflow",
			"messages": []map[string]any{{
				"role": "user",
				"content": map[string]any{
					"type": "text",
					"text": fmt.Sprintf("Run `agentscreen_doctor`, open an isolated virtual display, launch %q on it without stealing host focus, capture disk-first screenshots with `agentscreen_capture`, and release the session cleanly.", cmd),
				},
			}},
		}}
	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "unknown prompt: " + params.Name}}
	}
}

func callOrUnsupported(fn func(context.Context) (any, error), ctx context.Context, name string) (any, error) {
	if fn == nil {
		return nil, unsupported(name)
	}
	return fn(ctx)
}

func unsupported(name string) error {
	return protocol.APIError{
		Code:    protocol.ErrUnsupportedPlatform,
		Message: fmt.Sprintf("%s is not implemented on this backend yet", name),
	}
}

func errorCodeOf(err error) protocol.ErrorCode {
	if api, ok := err.(protocol.APIError); ok {
		return api.Code
	}
	return protocol.ErrInternal
}

func strArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

func intArg(args map[string]any, key string, fallback int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return fallback
	}
}

// ComputeFileSHA256 hashes a local screenshot for disk-first MCP replies.
func ComputeFileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), info.Size(), nil
}
