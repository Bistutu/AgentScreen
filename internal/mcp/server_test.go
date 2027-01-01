package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolSchemasAreFlatAndClientSafe(t *testing.T) {
	tools := DefaultTools()
	if len(tools) != 10 {
		t.Fatalf("got %d tools, want 10", len(tools))
	}
	forbidden := []string{"$defs", "$ref", "anyOf", "oneOf", "allOf"}
	for _, tool := range tools {
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, tok := range forbidden {
			if strings.Contains(text, `"`+tok+`"`) {
				t.Errorf("tool %s schema contains disallowed keyword %q: %s", tool.Name, tok, text)
			}
		}
		if tool.InputSchema["additionalProperties"] != false {
			t.Errorf("tool %s must set additionalProperties=false", tool.Name)
		}
	}
}

func TestServeNegotiation2026ComplianceAndHITLGuard(t *testing.T) {
	req := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2026-07-28"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":5,"method":"skills/list"}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"agentscreen_doctor","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"agentscreen_request_input_lease","arguments":{"seconds":30,"reason":"click dialog"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"resources/read","params":{"uri":"skill://agentscreen/SKILL.md"}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	err := Serve(context.Background(), strings.NewReader(req), &out, Handler{
		Version: "0.2.0-test",
		Doctor: func(context.Context) (any, error) {
			return map[string]any{"backend": "xvfb"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 8 {
		t.Fatalf("got %d responses, want 8: %s", len(lines), out.String())
	}
	byID := make(map[int]map[string]any, len(lines))
	for _, ln := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(ln), &msg); err != nil {
			t.Fatalf("invalid JSON response %q: %v", ln, err)
		}
		id := int(msg["id"].(float64))
		byID[id] = msg
	}

	// Probe 1: 2026-07-28 server/discover
	disc := byID[1]["result"].(map[string]any)
	if disc["protocolVersion"] != "2026-07-28" || disc["resultType"] != "ok" || disc["cacheScope"] != "private" || disc["ttlMs"] != float64(0) {
		t.Fatalf("unexpected server/discover result: %+v", disc)
	}
	// Probe 2: initialize negotiation
	if byID[2]["result"].(map[string]any)["protocolVersion"] != "2026-07-28" || byID[3]["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocol negotiation mismatch")
	}
	// Probe 3: tools/list cache metadata
	tl := byID[4]["result"].(map[string]any)
	if tl["resultType"] != "complete" || tl["cacheScope"] != "private" || tl["ttlMs"] != float64(0) {
		t.Fatalf("tools/list missing 2026-07-28 cache hints: %+v", tl)
	}
	// Probe 4: tools/call structuredContent + HITL guard (no duplicate prefix)
	docRes := byID[6]["result"].(map[string]any)
	if docRes["resultType"] != "complete" || docRes["structuredContent"] == nil || docRes["isError"] != false {
		t.Fatalf("tools/call missing structuredContent/resultType: %+v", docRes)
	}
	hitlRes := byID[7]["result"].(map[string]any)
	hitlEnv := hitlRes["structuredContent"].(map[string]any)
	hitlErr := hitlEnv["error"].(map[string]any)
	if hitlRes["isError"] != true || hitlErr["code"] != "input_lease_denied" {
		t.Fatalf("HITL guard failed to deny input lease: %+v", hitlRes)
	}
	if strings.Contains(hitlErr["message"].(string), "input_lease_denied:") {
		t.Fatalf("error message duplicated code prefix: %s", hitlErr["message"])
	}
	skillRaw, _ := json.Marshal(byID[8]["result"])
	if !strings.Contains(string(skillRaw), "name: agentscreen") {
		t.Fatalf("SKILL.md resource missing frontmatter: %s", skillRaw)
	}
}

func TestPingBypassesSlowCreateAndRealCancellation(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var cancelledAt atomic.Int64
	var startCancelTest atomic.Int64

	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), inR, outW, Handler{
			Version: "0.2.0-test",
			Create: func(ctx context.Context, name string, w, h, ttl int) (any, error) {
				if name == "slow-ping-blocker" {
					time.Sleep(500 * time.Millisecond)
					return map[string]any{"sessionId": "s1"}, nil
				}
				select {
				case <-time.After(5 * time.Second):
					return map[string]any{"sessionId": "late"}, nil
				case <-ctx.Done():
					cancelledAt.Store(time.Now().UnixNano())
					return nil, ctx.Err()
				}
			},
		})
		_ = outW.Close()
	}()

	var mu sync.Mutex
	replies := make(map[int]time.Duration)
	sent := make(map[int]time.Time)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		dec := json.NewDecoder(outR)
		for {
			var msg struct {
				ID int `json:"id"`
			}
			if err := dec.Decode(&msg); err != nil {
				return
			}
			mu.Lock()
			if t0, ok := sent[msg.ID]; ok {
				replies[msg.ID] = time.Since(t0)
			}
			mu.Unlock()
		}
	}()

	send := func(id int, line string) {
		if id > 0 {
			mu.Lock()
			sent[id] = time.Now()
			mu.Unlock()
		}
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write failed: %v", err)
		}
	}

	// 1. Slow 500ms create must NOT block ping.
	send(1, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agentscreen_create_session","arguments":{"name":"slow-ping-blocker"}}}`)
	time.Sleep(15 * time.Millisecond)
	send(2, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	deadline := time.Now().Add(200 * time.Millisecond)
	for {
		mu.Lock()
		pingDur, ok := replies[2]
		mu.Unlock()
		if ok {
			if pingDur >= 100*time.Millisecond {
				t.Fatalf("ping blocked behind slow create: %v", pingDur)
			}
			t.Logf("ping completed behind 500ms create in %v", pingDur)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ping timed out behind slow create")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// 2. Real notifications/cancelled must abort id=3 promptly.
	startCancelTest.Store(time.Now().UnixNano())
	send(3, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agentscreen_create_session","arguments":{"name":"cancel-me"}}}`)
	time.Sleep(25 * time.Millisecond)
	send(0, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}`)

	_ = inW.Close()
	<-readDone
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if cancelledAt.Load() == 0 {
		t.Fatal("notifications/cancelled did not cancel in-flight create context")
	}
	cancelElapsed := time.Duration(cancelledAt.Load() - startCancelTest.Load())
	if cancelElapsed >= 500*time.Millisecond {
		t.Fatalf("cancellation took too long: %v", cancelElapsed)
	}
	t.Logf("real notifications/cancelled aborted in-flight call in %v", cancelElapsed)
}

func TestOversizedLineReturns32600AndKeepsServing(t *testing.T) {
	oversized := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("x", 5*1024*1024) + `"}}` + "\n"
	followUp := `{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n"

	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(oversized+followUp), &out, Handler{}); err != nil {
		t.Fatalf("Serve aborted on oversized line: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d responses, want 2: %q", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `-32600`) {
		t.Fatalf("expected -32600 for oversized line, got %s", lines[0])
	}
	if !strings.Contains(lines[1], `"id":2`) || strings.Contains(lines[1], `"error"`) {
		t.Fatalf("follow-up ping failed after oversized line: %s", lines[1])
	}
}

func TestAssertVisualChangeExactRGBAndMacroRun(t *testing.T) {
	dir := t.TempDir()
	writeTestPNG := func(name string, flipPixel bool) string {
		img := image.NewRGBA(image.Rect(0, 0, 100, 100))
		for y := 0; y < 100; y++ {
			for x := 0; x < 100; x++ {
				img.SetRGBA(x, y, color.RGBA{20, 40, 60, 255})
			}
		}
		if flipPixel {
			// Single 1-pixel change at bottom-right (dHash would miss this).
			img.SetRGBA(98, 97, color.RGBA{255, 0, 0, 255})
		}
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
		return p
	}
	before := writeTestPNG("before.png", false)
	after := writeTestPNG("after.png", true)

	diff, err := ComparePNGs(before, after, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !diff.Changed || diff.ChangedPixels != 1 || diff.BoundingBox == nil || diff.BoundingBox.X != 98 || diff.BoundingBox.Y != 97 {
		t.Fatalf("exact diff failed: %+v", diff)
	}

	req := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agentscreen_assert_visual_change","arguments":{"before":"` + filepath.ToSlash(before) + `","after":"` + filepath.ToSlash(after) + `"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"agentscreen_run_and_capture","arguments":{"output":"` + filepath.ToSlash(filepath.Join(dir, "out.png")) + `","command":["sh","-c","true"],"settleMs":0}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	var macroCalled atomic.Bool
	if err := Serve(context.Background(), strings.NewReader(req), &out, Handler{
		RunAndCapture: func(_ context.Context, args RunAndCaptureArgs) (any, error) {
			macroCalled.Store(true)
			return map[string]any{"path": args.Output}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if !macroCalled.Load() {
		t.Fatal("agentscreen_run_and_capture handler not invoked")
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d responses, want 2: %s", len(lines), out.String())
	}
	foundDiff := false
	for _, ln := range lines {
		if strings.Contains(ln, `"id":1`) && strings.Contains(ln, `"changedPixels":1`) {
			foundDiff = true
		}
	}
	if !foundDiff {
		t.Fatalf("unexpected macro tool output: %s", out.String())
	}
}
