package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolSchemasAreFlatAndClientSafe(t *testing.T) {
	forbidden := []string{"$defs", "$ref", "anyOf", "oneOf", "allOf"}
	for _, tool := range DefaultTools() {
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

func TestServeNegotiationResourcesAndHITLGuard(t *testing.T) {
	req := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"skills/list"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"agentscreen_doctor","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"agentscreen_request_input_lease","arguments":{"seconds":30,"reason":"click dialog"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"resources/read","params":{"uri":"skill://agentscreen/SKILL.md"}}`,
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
	if len(lines) != 7 {
		t.Fatalf("got %d responses, want 7: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `"2026-07-28"`) || !strings.Contains(lines[1], `"2025-06-18"`) {
		t.Fatalf("protocol negotiation mismatch: %s | %s", lines[0], lines[1])
	}
	if !strings.Contains(lines[5], `\"input_lease_denied\"`) || !strings.Contains(lines[5], `"isError":true`) {
		t.Fatalf("HITL guard failed to deny input lease: %s", lines[5])
	}
	if strings.Contains(lines[5], `input_lease_denied: `) {
		t.Fatalf("error message duplicated code prefix: %s", lines[5])
	}
	if !strings.Contains(lines[6], `name: agentscreen`) {
		t.Fatalf("SKILL.md resource missing frontmatter: %s", lines[6])
	}
}

func TestInstallPreservesExistingEntriesAndUninstalls(t *testing.T) {
	home := t.TempDir()
	cursorPath := filepath.Join(home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cursorPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursorPath, []byte(`{"mcpServers":{"other":{"command":"echo"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Install(home, "/usr/local/bin/agentscreen", []string{"cursor", "codex"}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Action != "installed" || res[1].Action != "installed" {
		t.Fatalf("unexpected install result: %+v", res)
	}
	raw, _ := os.ReadFile(cursorPath)
	if !strings.Contains(string(raw), `"other"`) || !strings.Contains(string(raw), `"agentscreen"`) {
		t.Fatalf("cursor config lost existing server: %s", raw)
	}
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if _, err := Install(home, "/usr/local/bin/agentscreen", []string{"cursor", "codex"}, false, true); err != nil {
		t.Fatal(err)
	}
	tomlAfter, _ := os.ReadFile(codexPath)
	if strings.Contains(string(tomlAfter), "agentscreen") {
		t.Fatalf("codex uninstall left section behind: %s", tomlAfter)
	}
	if _, err := os.Stat(cursorPath); err != nil {
		t.Fatal(err)
	}
}
