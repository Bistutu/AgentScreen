package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/cli"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/mcp"
	"github.com/Bistutu/AgentScreen/internal/service"
)

func TestDarwinMockCLIAndMCPSmoke(t *testing.T) {
	t.Setenv("AGENTSCREEN_ALLOW_REAL_DISPLAY", "0")
	t.Setenv("AGENTSCREEN_BACKEND", "mock")

	svc := service.NewDisplayServiceForBackend(displaycore.BackendMock, displaycore.SystemClock{}, displaycore.MaximumDisplays, nil)
	defer svc.Shutdown()

	srv := displaycore.NewHeadlessServer(8, svc.Respond, svc.Subscribe)
	serverConn, clientConn := net.Pipe()
	srv.ServeConn(serverConn)
	defer srv.Stop()

	pool := displaycore.NewConnectedClientPool(clientConn)
	defer pool.CloseAll()

	transport := func(req displaycore.DisplayRequest, startIfNeeded bool, _ displaycore.BackendKind) (displaycore.DisplayResponse, error) {
		return pool.Call(req, startIfNeeded)
	}

	// CLI smoke test: doctor, create, list, screenshot, close.
	docRes := cli.Execute([]string{"--json", "--backend", "mock", "doctor"}, transport)
	if docRes.ExitCode != 0 {
		t.Fatalf("cli doctor failed (%d): %s %s", docRes.ExitCode, docRes.Stdout, docRes.Stderr)
	}
	var docEnv displaycore.DisplayResponse
	if err := json.Unmarshal([]byte(docRes.Stdout), &docEnv); err != nil {
		t.Fatalf("decode doctor json: %v (%s)", err, docRes.Stdout)
	}
	if docEnv.Doctor == nil || docEnv.Doctor.ResolvedBackend() != displaycore.BackendMock {
		t.Fatalf("unexpected doctor: %+v", docEnv.Doctor)
	}

	createRes := cli.Execute([]string{"--json", "create", "--name", "Smoke", "--size", "1280x720", "--ttl", "120"}, transport)
	if createRes.ExitCode != 0 {
		t.Fatalf("cli create failed (%d): %s %s", createRes.ExitCode, createRes.Stdout, createRes.Stderr)
	}
	var createEnv displaycore.DisplayResponse
	if err := json.Unmarshal([]byte(createRes.Stdout), &createEnv); err != nil {
		t.Fatalf("decode create json: %v", err)
	}
	if createEnv.Session == nil || createEnv.Session.ID == "" {
		t.Fatalf("missing created session: %s", createRes.Stdout)
	}
	sessionID := createEnv.Session.ID

	tmpDir := t.TempDir()
	cliShot := filepath.Join(tmpDir, "cli-shot.png")
	shotRes := cli.Execute([]string{"--json", "screenshot", sessionID, "--output", cliShot}, transport)
	if shotRes.ExitCode != 0 {
		t.Fatalf("cli screenshot failed (%d): %s %s", shotRes.ExitCode, shotRes.Stdout, shotRes.Stderr)
	}
	if st, err := os.Stat(cliShot); err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty screenshot at %s: %v", cliShot, err)
	}

	closeRes := cli.Execute([]string{"--json", "close", sessionID}, transport)
	if closeRes.ExitCode != 0 {
		t.Fatalf("cli close failed (%d): %s %s", closeRes.ExitCode, closeRes.Stdout, closeRes.Stderr)
	}

	// MCP smoke test over WireCodec v2 client: initialize, tools/list, doctor, create, capture, close, run_and_capture.
	client := displaycore.NewLocalRPCClient(pool)
	evDir := filepath.Join(tmpDir, "evidence")
	mcpShot := filepath.Join(evDir, "mcp-shot.png")
	macroShot := filepath.Join(evDir, "macro-shot.png")

	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agentscreen_doctor","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"agentscreen_create_session","arguments":{"name":"MCP","width":1280,"height":720,"ttlSec":120}}}`,
	}
	var out bytes.Buffer
	h := mcp.NewDarwinHandler(client)
	h.Version = "0.2.0-test"
	if err := mcp.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, h); err != nil {
		t.Fatalf("mcp.Serve batch 1: %v", err)
	}

	byID := decodeMCPResponses(t, out.String())
	if byID[1]["result"].(map[string]any)["protocolVersion"] != "2026-07-28" {
		t.Fatalf("unexpected initialize result: %#v", byID[1])
	}
	tools := byID[2]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 10 {
		t.Fatalf("expected 10 MCP tools, got %d", len(tools))
	}
	if byID[4]["result"].(map[string]any)["isError"] == true {
		t.Fatalf("create failed: %#v", byID[4])
	}
	createStruct := byID[4]["result"].(map[string]any)["structuredContent"].(map[string]any)["data"].(map[string]any)
	mcpSessID, _ := createStruct["sessionId"].(string)
	if mcpSessID == "" {
		t.Fatalf("missing sessionId in create response: %#v", createStruct)
	}

	batch2 := []string{
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"agentscreen_capture","arguments":{"sessionId":"` + mcpSessID + `","output":"` + filepath.ToSlash(mcpShot) + `"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"agentscreen_run_and_capture","arguments":{"name":"Macro","width":1280,"height":720,"ttlSec":60,"settleMs":10,"output":"` + filepath.ToSlash(macroShot) + `","evidenceDir":"` + filepath.ToSlash(evDir) + `"}}}`,
	}
	out.Reset()
	if err := mcp.Serve(context.Background(), strings.NewReader(strings.Join(batch2, "\n")+"\n"), &out, h); err != nil {
		t.Fatalf("mcp.Serve batch 2: %v", err)
	}
	byID2 := decodeMCPResponses(t, out.String())
	if byID2[5]["result"].(map[string]any)["isError"] == true {
		t.Fatalf("capture failed: %#v", byID2[5])
	}
	capStruct := byID2[5]["result"].(map[string]any)["structuredContent"].(map[string]any)["data"].(map[string]any)
	if capStruct["nonUniformPixels"] != true || capStruct["sha256"] == "" {
		t.Fatalf("unexpected capture result: %#v", capStruct)
	}
	if byID2[7]["result"].(map[string]any)["isError"] == true {
		t.Fatalf("run_and_capture failed: %#v", byID2[7])
	}
	macroStruct := byID2[7]["result"].(map[string]any)["structuredContent"].(map[string]any)["data"].(map[string]any)
	manifestPath, _ := macroStruct["manifestPath"].(string)
	if manifestPath == "" {
		t.Fatalf("expected manifestPath from run_and_capture: %#v", macroStruct)
	}
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("manifest missing at %s: %v", manifestPath, err)
	}

	batch3 := []string{
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"agentscreen_close_session","arguments":{"sessionId":"` + mcpSessID + `"}}}`,
	}
	out.Reset()
	if err := mcp.Serve(context.Background(), strings.NewReader(strings.Join(batch3, "\n")+"\n"), &out, h); err != nil {
		t.Fatalf("mcp.Serve batch 3: %v", err)
	}
	byID3 := decodeMCPResponses(t, out.String())
	if byID3[6]["result"].(map[string]any)["isError"] == true {
		t.Fatalf("close failed: %#v", byID3[6])
	}
	listSessions, _, err := client.List(context.Background(), false)
	if err != nil {
		t.Fatalf("client.List: %v", err)
	}
	if len(listSessions) != 0 {
		t.Fatalf("expected 0 remaining sessions after close + run_and_capture, got %d", len(listSessions))
	}
}

func decodeMCPResponses(t *testing.T, raw string) map[int]map[string]any {
	t.Helper()
	res := make(map[int]map[string]any)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("decode mcp line %q: %v", line, err)
		}
		if id, ok := obj["id"].(float64); ok {
			res[int(id)] = obj
		}
	}
	return res
}
