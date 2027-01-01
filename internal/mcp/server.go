package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/protocol"
)

const (
	// maxLineBytes enforces a 4 MiB NDJSON frame limit without closing the stdio transport.
	maxLineBytes = 4 * 1024 * 1024
	// workerPoolSize bounds concurrent tools/call execution while control-plane RPCs bypass it.
	workerPoolSize = 8
)

// SupportedProtocolVersions lists MCP revisions negotiated from newest to oldest.
var SupportedProtocolVersions = []string{
	"2026-07-28",
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

// RunAndCaptureArgs configures the single-turn agentscreen_run_and_capture macro tool.
type RunAndCaptureArgs struct {
	Name        string
	Width       int
	Height      int
	TTLSec      int
	Command     []string
	Output      string
	EvidenceDir string
	SettleMs    int
}

// AssertChangeArgs configures the agentscreen_assert_visual_change macro tool.
type AssertChangeArgs struct {
	Before            string
	After             string
	SessionID         string
	Output            string
	MinChangedPercent float64
	TimeoutMs         int
	PollMs            int
}

// Handler executes real platform operations behind the MCP tool surface.
type Handler struct {
	Version       string
	Doctor        func(ctx context.Context) (any, error)
	List          func(ctx context.Context) (any, error)
	Capture       func(ctx context.Context, sessionID, output string) (any, error)
	Create        func(ctx context.Context, name string, width, height, ttlSec int) (any, error)
	Renew         func(ctx context.Context, sessionID string, ttlSec int) (any, error)
	Move          func(ctx context.Context, sessionID string, pid int, title string) (any, error)
	Close         func(ctx context.Context, sessionID string, force bool) (any, error)
	InputReq      func(ctx context.Context, seconds int, reason string) (any, error)
	RunAndCapture func(ctx context.Context, args RunAndCaptureArgs) (any, error)
	AssertChange  func(ctx context.Context, args AssertChangeArgs) (any, error)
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

type toolCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

type sessionLockEntry struct {
	ch   chan struct{}
	refs int
}

type readResult struct {
	line     []byte
	tooLarge bool
	err      error
}

type server struct {
	handler   Handler
	outMu     sync.Mutex
	enc       *json.Encoder
	sem       chan struct{}
	sessM     sync.Mutex
	sessLocks map[string]*sessionLockEntry
	inflightM sync.Mutex
	inflight  map[string]context.CancelFunc
	wg        sync.WaitGroup
}

func (s *server) write(resp rpcResponse) error {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	return s.enc.Encode(resp)
}

func (s *server) track(idKey string, cancel context.CancelFunc) {
	if idKey == "" {
		return
	}
	s.inflightM.Lock()
	s.inflight[idKey] = cancel
	s.inflightM.Unlock()
}

func (s *server) untrack(idKey string) {
	if idKey == "" {
		return
	}
	s.inflightM.Lock()
	delete(s.inflight, idKey)
	s.inflightM.Unlock()
}

func (s *server) cancelRequest(idKey string) {
	s.inflightM.Lock()
	cancel, ok := s.inflight[idKey]
	s.inflightM.Unlock()
	if ok {
		cancel()
	}
}

// acquireSession serializes calls targeting the same sessionID with ctx cancellation and
// evicts idle map entries as soon as the last holder/waiter releases them.
func (s *server) acquireSession(ctx context.Context, sessionID string) (func(), error) {
	s.sessM.Lock()
	e, ok := s.sessLocks[sessionID]
	if !ok {
		e = &sessionLockEntry{ch: make(chan struct{}, 1)}
		e.ch <- struct{}{}
		s.sessLocks[sessionID] = e
	}
	e.refs++
	s.sessM.Unlock()

	select {
	case <-e.ch:
		var once sync.Once
		release := func() {
			once.Do(func() {
				e.ch <- struct{}{}
				s.sessM.Lock()
				e.refs--
				if e.refs == 0 {
					delete(s.sessLocks, sessionID)
				}
				s.sessM.Unlock()
			})
		}
		return release, nil
	case <-ctx.Done():
		s.sessM.Lock()
		e.refs--
		if e.refs == 0 {
			delete(s.sessLocks, sessionID)
		}
		s.sessM.Unlock()
		return nil, ctx.Err()
	}
}

func normalizeID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	return string(trimmed)
}

func isControlMethod(method string) bool {
	switch method {
	case "ping", "server/discover", "initialize", "tools/list",
		"resources/list", "skills/list", "skills/get", "prompts/list", "prompts/get":
		return true
	default:
		return false
	}
}

// Serve runs a stdio NDJSON MCP server strictly writing protocol messages to out.
// Control-plane methods bypass the bounded 8-worker tools/call pool to prevent head-of-line blocking,
// per-session locks are acquired before the global worker slot with ctx cancellation support,
// and notifications/cancelled aborts matching in-flight tool contexts immediately.
func Serve(ctx context.Context, in io.Reader, out io.Writer, h Handler) error {
	if h.Version == "" {
		h.Version = "0.2.0"
	}
	serveCtx, serveCancel := context.WithCancel(ctx)
	defer serveCancel()

	s := &server{
		handler:   h,
		enc:       json.NewEncoder(out),
		sem:       make(chan struct{}, workerPoolSize),
		sessLocks: make(map[string]*sessionLockEntry),
		inflight:  make(map[string]context.CancelFunc),
	}

	var writeErrOnce sync.Once
	var firstWriteErr error
	recordWriteErr := func(err error) {
		if err != nil {
			writeErrOnce.Do(func() {
				firstWriteErr = err
				serveCancel()
			})
		}
	}

	lineCh := make(chan readResult)
	go func() {
		defer close(lineCh)
		rd := bufio.NewReaderSize(in, 64*1024)
		var scratch []byte
		for {
			line, tooLarge, readErr := readBoundedLine(rd, &scratch, maxLineBytes)
			var res readResult
			res.tooLarge = tooLarge
			res.err = readErr
			if !tooLarge {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					res.line = append([]byte(nil), trimmed...)
				} else if readErr == nil {
					continue
				}
			}
			select {
			case lineCh <- res:
			case <-serveCtx.Done():
				return
			}
			if readErr != nil {
				return
			}
		}
	}()

loop:
	for {
		var rr readResult
		var ok bool
		select {
		case <-serveCtx.Done():
			break loop
		case rr, ok = <-lineCh:
			if !ok {
				break loop
			}
		}

		if rr.tooLarge {
			recordWriteErr(s.write(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32600, Message: "invalid request: line exceeds 4 MiB"},
			}))
			if rr.err == io.EOF {
				break
			}
			continue
		}
		if rr.err != nil && rr.err != io.EOF {
			serveCancel()
			s.wg.Wait()
			if firstWriteErr != nil {
				return firstWriteErr
			}
			return rr.err
		}
		if len(rr.line) > 0 {
			var req rpcRequest
			if err := json.Unmarshal(rr.line, &req); err != nil {
				recordWriteErr(s.write(rpcResponse{
					JSONRPC: "2.0",
					ID:      json.RawMessage("null"),
					Error:   &rpcError{Code: -32700, Message: "invalid JSON"},
				}))
			} else if req.Method == "notifications/cancelled" {
				var p struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				if json.Unmarshal(req.Params, &p) == nil {
					s.cancelRequest(normalizeID(p.RequestID))
				}
			} else if len(bytes.TrimSpace(req.ID)) == 0 {
				// Other notifications require no reply.
			} else if isControlMethod(req.Method) {
				resp := dispatchControl(req, s.handler)
				if err := s.write(resp); err != nil {
					recordWriteErr(err)
					break loop
				}
			} else if req.Method == "resources/read" {
				reqCopy := req
				idKey := normalizeID(reqCopy.ID)
				rctx, cancel := context.WithCancel(serveCtx)
				s.track(idKey, cancel)
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					defer s.untrack(idKey)
					defer cancel()
					recordWriteErr(s.write(handleResourceRead(rctx, reqCopy, s.handler)))
				}()
			} else if req.Method == "tools/call" {
				reqCopy := req
				idKey := normalizeID(reqCopy.ID)
				rctx, cancel := context.WithCancel(serveCtx)
				// Register synchronously before spawning so an immediate notifications/cancelled cannot race.
				s.track(idKey, cancel)
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					defer s.untrack(idKey)
					defer cancel()
					var params toolCallParams
					if err := json.Unmarshal(reqCopy.Params, &params); err != nil {
						recordWriteErr(s.write(rpcResponse{JSONRPC: "2.0", ID: reqCopy.ID, Error: &rpcError{Code: -32602, Message: "invalid tools/call params"}}))
						return
					}
					// Acquire per-session lock BEFORE consuming a global worker slot to prevent head-of-line starvation.
					if sid := strArg(params.Arguments, "sessionId"); sid != "" {
						release, err := s.acquireSession(rctx, sid)
						if err != nil {
							recordWriteErr(s.write(cancelledResponse(reqCopy.ID)))
							return
						}
						defer release()
					}
					select {
					case s.sem <- struct{}{}:
						defer func() { <-s.sem }()
					case <-rctx.Done():
						recordWriteErr(s.write(cancelledResponse(reqCopy.ID)))
						return
					}
					resp := s.execToolCall(rctx, reqCopy, params)
					recordWriteErr(s.write(resp))
				}()
			} else {
				recordWriteErr(s.write(rpcResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
				}))
			}
		}
		if rr.err == io.EOF {
			break
		}
	}
	s.wg.Wait()
	return firstWriteErr
}

// readBoundedLine reads one newline-delimited frame using reusable scratch storage.
// Oversized lines drain cleanly until '\n' (or EOF) and report tooLarge=true without closing the stream.
func readBoundedLine(rd *bufio.Reader, scratch *[]byte, limit int) ([]byte, bool, error) {
	chunk, err := rd.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		if len(chunk) > limit {
			return nil, true, err
		}
		return chunk, false, err
	}
	buf := (*scratch)[:0]
	tooLarge := false
	if len(chunk) > limit {
		tooLarge = true
	} else {
		buf = append(buf, chunk...)
	}
	for err == bufio.ErrBufferFull {
		chunk, err = rd.ReadSlice('\n')
		if tooLarge || len(buf)+len(chunk) > limit {
			tooLarge = true
			continue
		}
		buf = append(buf, chunk...)
	}
	*scratch = buf
	if tooLarge {
		return nil, true, err
	}
	return buf, false, err
}

func negotiateVersion(requested string) string {
	for _, v := range SupportedProtocolVersions {
		if requested == v {
			return v
		}
	}
	return SupportedProtocolVersions[0]
}

func serverCapabilities() map[string]any {
	return map[string]any{
		"tools":     map[string]any{},
		"resources": map[string]any{},
		"prompts":   map[string]any{},
		"extensions": map[string]any{
			"io.modelcontextprotocol/skills": map[string]any{},
		},
	}
}

func dispatchControl(req rpcRequest, h Handler) rpcResponse {
	switch req.Method {
	case "server/discover":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": SupportedProtocolVersions[0],
				"serverInfo": map[string]any{
					"name":    "agentscreen",
					"version": h.Version,
				},
				"capabilities": serverCapabilities(),
				"resultType":   "ok",
				"ttlMs":        0,
				"cacheScope":   "private",
			},
		}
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
				"capabilities": serverCapabilities(),
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resultType": "complete",
				"ttlMs":      0,
				"cacheScope": "private",
				"tools":      DefaultTools(),
			},
		}
	case "resources/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resultType": "complete",
				"ttlMs":      0,
				"cacheScope": "private",
				"resources":  Resources(),
			},
		}
	case "skills/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resultType": "complete",
				"ttlMs":      0,
				"cacheScope": "private",
				"skills": []map[string]any{{
					"uri":    "skill://agentscreen/SKILL.md",
					"name":   "agentscreen",
					"bytes":  len(embeddedSkill),
					"sha256": embeddedSkillSHA256,
				}},
			},
		}
	case "skills/get":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resultType": "complete",
				"ttlMs":      0,
				"cacheScope": "private",
				"uri":        "skill://agentscreen/SKILL.md",
				"name":       "agentscreen",
				"content":    embeddedSkill,
				"sha256":     embeddedSkillSHA256,
			},
		}
	case "prompts/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resultType": "complete",
				"ttlMs":      0,
				"cacheScope": "private",
				"prompts":    Prompts(),
			},
		}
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

func (s *server) execToolCall(ctx context.Context, req rpcRequest, params toolCallParams) rpcResponse {
	if ctx.Err() != nil {
		return cancelledResponse(req.ID)
	}

	var res any
	var err error
	h := s.handler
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
			var width, height, ttlSec int
			if width, err = intArgStrict(params.Arguments, "width", 1920); err == nil {
				if height, err = intArgStrict(params.Arguments, "height", 1080); err == nil {
					ttlSec, err = intArgStrict(params.Arguments, "ttlSec", 1800)
				}
			}
			if err == nil {
				res, err = h.Create(ctx, strArg(params.Arguments, "name"), width, height, ttlSec)
			}
		}
	case "agentscreen_renew_session":
		if h.Renew == nil {
			err = unsupported(params.Name)
		} else {
			var ttlSec int
			if ttlSec, err = intArgStrict(params.Arguments, "ttlSec", 1800); err == nil {
				res, err = h.Renew(ctx, strArg(params.Arguments, "sessionId"), ttlSec)
			}
		}
	case "agentscreen_move_windows":
		if h.Move == nil {
			err = unsupported(params.Name)
		} else {
			var pid int
			if pid, err = intArgStrict(params.Arguments, "pid", 0); err == nil {
				res, err = h.Move(ctx, strArg(params.Arguments, "sessionId"), pid, strArg(params.Arguments, "title"))
			}
		}
	case "agentscreen_run_and_capture":
		var width, height, ttlSec, settleMs int
		if width, err = intArgStrict(params.Arguments, "width", 1920); err == nil {
			if height, err = intArgStrict(params.Arguments, "height", 1080); err == nil {
				if ttlSec, err = intArgStrict(params.Arguments, "ttlSec", 120); err == nil {
					settleMs, err = intArgStrict(params.Arguments, "settleMs", 200)
				}
			}
		}
		if err == nil {
			args := RunAndCaptureArgs{
				Name:        strArg(params.Arguments, "name"),
				Width:       width,
				Height:      height,
				TTLSec:      ttlSec,
				Command:     strSliceArg(params.Arguments, "command"),
				Output:      strArg(params.Arguments, "output"),
				EvidenceDir: strArg(params.Arguments, "evidenceDir"),
				SettleMs:    settleMs,
			}
			if args.Output == "" {
				err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "output path is required"}
			} else if args.Width < 640 || args.Width > 3840 || args.Height < 640 || args.Height > 3840 || args.Width*args.Height > 3840*2160 {
				err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "width and height must be 640..3840 and at most 8.3M pixels"}
			} else if args.TTLSec < 1 || args.TTLSec > 86400 {
				err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "ttlSec must be 1..86400"}
			} else if args.SettleMs < 0 || args.SettleMs > 10000 {
				err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "settleMs must be 0..10000"}
			} else if h.RunAndCapture == nil {
				err = unsupported(params.Name)
			} else {
				res, err = h.RunAndCapture(ctx, args)
			}
		}
	case "agentscreen_assert_visual_change":
		var minChanged float64
		var timeoutMs, pollMs int
		if minChanged, err = floatArgStrict(params.Arguments, "minChangedPercent", 0); err == nil {
			if timeoutMs, err = intArgStrict(params.Arguments, "timeoutMs", 0); err == nil {
				pollMs, err = intArgStrict(params.Arguments, "pollMs", 100)
			}
		}
		if err == nil {
			args := AssertChangeArgs{
				Before:            strArg(params.Arguments, "before"),
				After:             strArg(params.Arguments, "after"),
				SessionID:         strArg(params.Arguments, "sessionId"),
				Output:            strArg(params.Arguments, "output"),
				MinChangedPercent: minChanged,
				TimeoutMs:         timeoutMs,
				PollMs:            pollMs,
			}
			if args.Before == "" {
				err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "before path is required"}
			} else if args.MinChangedPercent < 0 || args.MinChangedPercent > 100 {
				err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "minChangedPercent must be 0..100"}
			} else if args.TimeoutMs < 0 || args.TimeoutMs > 30000 {
				err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "timeoutMs must be 0..30000"}
			} else {
				if args.PollMs < 50 {
					args.PollMs = 50
				} else if args.PollMs > 5000 {
					args.PollMs = 5000
				}
				res, err = runAssertVisualChange(ctx, h, args)
			}
		}
	case "agentscreen_close_session":
		if h.Close == nil {
			err = unsupported(params.Name)
		} else {
			force, _ := params.Arguments["force"].(bool)
			res, err = h.Close(ctx, strArg(params.Arguments, "sessionId"), force)
		}
	case "agentscreen_request_input_lease":
		var secs int
		if secs, err = intArgStrict(params.Arguments, "seconds", 0); err == nil {
			reason := strArg(params.Arguments, "reason")
			if secs < 10 || secs > 600 || strings.TrimSpace(reason) == "" {
				err = protocol.APIError{Code: protocol.ErrInvalidInput, Message: "seconds must be 10..600 and reason must be non-empty"}
			} else if h.InputReq == nil {
				// Never silently escalate to real host input without explicit approval UI.
				err = protocol.APIError{Code: protocol.ErrInputLeaseDenied, Message: "interactive input lease approval is not available on this host"}
			} else {
				res, err = h.InputReq(ctx, secs, reason)
			}
		}
	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "unknown tool: " + params.Name}}
	}

	if err != nil {
		code, msg := errorDetails(err)
		if ctx.Err() != nil && code == protocol.ErrInternal {
			code = protocol.ErrCancelled
			msg = "request cancelled"
		}
		env := protocol.Failure(params.Name, code, msg)
		payload, _ := json.Marshal(env)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resultType":        "complete",
				"isError":           true,
				"structuredContent": json.RawMessage(payload),
				"content":           []map[string]any{{"type": "text", "text": string(payload)}},
			},
		}
	}
	env := protocol.Success(params.Name, res)
	payload, marshalErr := json.Marshal(env)
	if marshalErr != nil {
		failEnv := protocol.Failure(params.Name, protocol.ErrInternal, marshalErr.Error())
		failPayload, _ := json.Marshal(failEnv)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resultType":        "complete",
				"isError":           true,
				"structuredContent": json.RawMessage(failPayload),
				"content":           []map[string]any{{"type": "text", "text": string(failPayload)}},
			},
		}
	}
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"resultType":        "complete",
			"isError":           false,
			"structuredContent": json.RawMessage(payload),
			"content":           []map[string]any{{"type": "text", "text": string(payload)}},
		},
	}
}

func runAssertVisualChange(ctx context.Context, h Handler, args AssertChangeArgs) (any, error) {
	if h.AssertChange != nil {
		return h.AssertChange(ctx, args)
	}
	if args.After != "" {
		return ComparePNGs(args.Before, args.After, args.MinChangedPercent)
	}
	if h.Capture == nil {
		return nil, unsupported("agentscreen_assert_visual_change")
	}
	before, err := PreparePNG(args.Before)
	if err != nil {
		return nil, err
	}
	afterPath := args.Output
	cleanup := false
	if afterPath == "" {
		tmp, err := os.CreateTemp("", "agentscreen-assert-*.png")
		if err != nil {
			return nil, err
		}
		afterPath = tmp.Name()
		_ = tmp.Close()
		cleanup = true
	}
	defer func() {
		if cleanup {
			_ = os.Remove(afterPath)
		}
	}()

	deadline := time.Now().Add(time.Duration(args.TimeoutMs) * time.Millisecond)
	var last DiffResult
	for {
		if _, err := h.Capture(ctx, args.SessionID, afterPath); err != nil {
			return nil, err
		}
		diff, err := ComparePrepared(before, afterPath, args.MinChangedPercent)
		if err != nil {
			return nil, err
		}
		last = diff
		if diff.Changed || args.TimeoutMs == 0 || time.Now().After(deadline) {
			return last, nil
		}
		timer := time.NewTimer(time.Duration(args.PollMs) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, protocol.APIError{Code: protocol.ErrCancelled, Message: "visual change wait cancelled"}
		case <-timer.C:
		}
	}
}

func cancelledResponse(id json.RawMessage) rpcResponse {
	env := protocol.Failure("tools/call", protocol.ErrCancelled, "request cancelled")
	payload, _ := json.Marshal(env)
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"resultType":        "complete",
			"isError":           true,
			"structuredContent": json.RawMessage(payload),
			"content":           []map[string]any{{"type": "text", "text": string(payload)}},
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
			"resultType": "complete",
			"ttlMs":      0,
			"cacheScope": "private",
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
			"resultType": "complete",
			"ttlMs":      0,
			"cacheScope": "private",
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
					"text": fmt.Sprintf("Run `agentscreen_doctor`, provision an isolated virtual display (or use `agentscreen_run_and_capture`), load unpacked extension %q using a fresh temp profile (prefer Chrome for Testing/Chromium on Chrome 137+), assert visual changes via `agentscreen_assert_visual_change`, verify `nonUniformPixels: true`, and close the display.", extDir),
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
					"text": fmt.Sprintf("Run `agentscreen_doctor`, then invoke `agentscreen_run_and_capture` for %q on an isolated virtual display without stealing host focus and inspect the disk-first screenshot + manifest.", cmd),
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
	code, _ := errorDetails(err)
	return code
}

func errorDetails(err error) (protocol.ErrorCode, string) {
	var api protocol.APIError
	if errors.As(err, &api) {
		code := api.Code
		if code == "" {
			code = protocol.ErrInternal
		}
		msg := api.Message
		if msg == "" {
			msg = err.Error()
		}
		return code, msg
	}
	var df *displaycore.DisplayFailure
	if errors.As(err, &df) && df != nil {
		msg := df.Message
		if msg == "" {
			msg = err.Error()
		}
		return displayFailureCodeToProtocol(df.Code), msg
	}
	return protocol.ErrInternal, err.Error()
}

func displayFailureCodeToProtocol(code displaycore.FailureCode) protocol.ErrorCode {
	switch code {
	case displaycore.CodeInvalidInput:
		return protocol.ErrInvalidInput
	case displaycore.CodeNameInUse:
		return protocol.ErrNameInUse
	case displaycore.CodeBusy:
		return protocol.ErrBusy
	case displaycore.CodeCapacity:
		return protocol.ErrCapacity
	case displaycore.CodeNotFound:
		return protocol.ErrNotFound
	case displaycore.CodeOffline:
		return protocol.ErrOffline
	case displaycore.CodeUnavailable:
		return protocol.ErrUnavailable
	case displaycore.CodeRecordingPermission:
		return protocol.ErrRecordingPermission
	case displaycore.CodeAccessibilityPermission:
		return protocol.ErrAccessibilityPermission
	case displaycore.CodeWindowUnavailable:
		return protocol.ErrWindowUnavailable
	case displaycore.CodeCaptureFailed:
		return protocol.ErrCaptureFailed
	case displaycore.CodeTransport:
		return protocol.ErrTransport
	case displaycore.CodeTimeout:
		return protocol.ErrTimeout
	case displaycore.CodeCancelled:
		return protocol.ErrCancelled
	default:
		return protocol.ErrInternal
	}
}

func strArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

func strSliceArg(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func intArgStrict(args map[string]any, key string, fallback int) (int, error) {
	if args == nil {
		return fallback, nil
	}
	raw, exists := args[key]
	if !exists {
		return fallback, nil
	}
	switch v := raw.(type) {
	case float64:
		const maxSafeInt = 1 << 53
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < -maxSafeInt || v > maxSafeInt {
			return 0, protocol.APIError{Code: protocol.ErrInvalidInput, Message: fmt.Sprintf("%s must be an integer", key)}
		}
		return int(v), nil
	case int:
		return v, nil
	case int64:
		return int(v), nil
	case json.Number:
		i, err := v.Int64()
		if err != nil {
			return 0, protocol.APIError{Code: protocol.ErrInvalidInput, Message: fmt.Sprintf("%s must be an integer", key)}
		}
		return int(i), nil
	default:
		return 0, protocol.APIError{Code: protocol.ErrInvalidInput, Message: fmt.Sprintf("%s must be an integer", key)}
	}
}

func floatArgStrict(args map[string]any, key string, fallback float64) (float64, error) {
	if args == nil {
		return fallback, nil
	}
	raw, exists := args[key]
	if !exists {
		return fallback, nil
	}
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, protocol.APIError{Code: protocol.ErrInvalidInput, Message: fmt.Sprintf("%s must be a finite number", key)}
		}
		return v, nil
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case json.Number:
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, protocol.APIError{Code: protocol.ErrInvalidInput, Message: fmt.Sprintf("%s must be a finite number", key)}
		}
		return f, nil
	default:
		return 0, protocol.APIError{Code: protocol.ErrInvalidInput, Message: fmt.Sprintf("%s must be a number", key)}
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
