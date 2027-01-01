package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/buildinfo"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

func TestParseAndGlobalFlags(t *testing.T) {
	id := displaycore.NewUUID()

	cmd, err := Parse([]string{"--json", "--backend=mock", "create", "--name", "QA", "--size", "1440p", "--hidpi", "--ttl", "900"})
	if err != nil {
		t.Fatal(err)
	}
	if !cmd.JSON || cmd.BackendOverride != displaycore.BackendMock || cmd.Request.Operation != displaycore.OpCreate ||
		*cmd.Request.Name != "QA" || cmd.Request.Size.Width != 2560 || !*cmd.Request.HiDPI || *cmd.Request.TTL != 900 {
		t.Fatalf("unexpected parsed create: %+v", cmd)
	}

	// Default create TTL = 1800, default size = 1080p.
	cmdDef, err := Parse([]string{"create"})
	if err != nil || cmdDef.Request.Size.Width != 1920 || *cmdDef.Request.TTL != 1800 {
		t.Fatalf("unexpected default create: %+v err=%v", cmdDef, err)
	}

	// Mutual exclusion.
	if _, err := Parse([]string{"create", "--ttl", "60", "--persist"}); err == nil {
		t.Fatal("expected error for --ttl with --persist")
	}
	if _, err := Parse([]string{"move", id, "--pid", "123", "--title", "A", "--window", "0"}); err == nil {
		t.Fatal("expected error for --title with --window")
	}

	// close --all
	cmdAll, err := Parse([]string{"close", "--all"})
	if err != nil || cmdAll.Request.Operation != displaycore.OpCloseAll {
		t.Fatalf("unexpected close --all: %+v err=%v", cmdAll, err)
	}

	// Invalid backend
	if _, _, _, gErr := ExtractGlobalFlags([]string{"--backend", "bogus", "list"}); gErr == nil {
		t.Fatal("expected invalid backend error")
	}
	// Invalid backend before --json must still emit JSON error envelope.
	badBE := Execute([]string{"create", "--backend", "invalid", "--json"}, nil)
	if badBE.ExitCode != 2 || !strings.Contains(badBE.Stdout, `"ok":false`) || !strings.Contains(badBE.Stdout, `"invalid_input"`) {
		t.Fatalf("expected JSON invalid_input for invalid --backend before --json: %+v", badBE)
	}
}

func TestExecuteModes(t *testing.T) {
	vRes := Execute([]string{"--version"}, nil)
	if vRes.ExitCode != 0 || strings.TrimSpace(vRes.Stdout) != buildinfo.Version {
		t.Fatalf("unexpected --version result: %+v", vRes)
	}
	vJSON := Execute([]string{"--json", "--version"}, nil)
	if vJSON.ExitCode != 0 || !strings.Contains(vJSON.Stdout, `"ok":true`) {
		t.Fatalf("unexpected --json --version result: %+v", vJSON)
	}

	hRes := Execute([]string{"--help"}, nil)
	if hRes.ExitCode != 0 || !strings.Contains(hRes.Stdout, "agentscreen create") {
		t.Fatalf("unexpected --help result: %+v", hRes)
	}

	badRes := Execute([]string{"--json", "nope"}, nil)
	if badRes.ExitCode != 2 || !strings.Contains(badRes.Stdout, `"invalid_input"`) {
		t.Fatalf("unexpected invalid command result: %+v", badRes)
	}

	// Screenshot atomic inline write fallback.
	id := displaycore.NewUUID()
	outPath := filepath.Join(t.TempDir(), "snap.png")
	pngStub := []byte{0x89, 0x50, 0x4E, 0x47}
	res := Execute([]string{"--json", "screenshot", id, "--output", outPath}, func(req displaycore.DisplayRequest, startIfNeeded bool, backend displaycore.BackendKind) (displaycore.DisplayResponse, error) {
		if req.Operation != displaycore.OpScreenshot || !startIfNeeded {
			t.Fatalf("unexpected request: %+v start=%v", req, startIfNeeded)
		}
		return displaycore.DisplayResponse{PNG: pngStub}, nil
	})
	if res.ExitCode != 0 {
		t.Fatalf("screenshot execute failed: %+v", res)
	}
	var decoded displaycore.DisplayResponse
	if err := json.Unmarshal([]byte(res.Stdout), &decoded); err != nil || decoded.Path != outPath || len(decoded.PNG) != 0 {
		t.Fatalf("unexpected JSON output: %s err=%v", res.Stdout, err)
	}
	gotBytes, err := os.ReadFile(outPath)
	if err != nil || string(gotBytes) != string(pngStub) {
		t.Fatalf("written PNG mismatch: %v %x", err, gotBytes)
	}

	// Verify stop passes startIfNeeded=false.
	stopRes := Execute([]string{"stop", "--force"}, func(req displaycore.DisplayRequest, startIfNeeded bool, backend displaycore.BackendKind) (displaycore.DisplayResponse, error) {
		if startIfNeeded || req.Force == nil || !*req.Force {
			t.Fatalf("unexpected stop call: %+v start=%v", req, startIfNeeded)
		}
		return displaycore.DisplayResponse{}, nil
	})
	if stopRes.ExitCode != 0 || !strings.Contains(stopRes.Stdout, "stopping") {
		t.Fatalf("unexpected stop result: %+v", stopRes)
	}
}

func TestCLIFlagEdgeCases(t *testing.T) {
	id := displaycore.NewUUID()

	// --name --json must not strip --json as a global flag.
	res := Execute([]string{"create", "--name", "--json"}, nil)
	if res.ExitCode != 2 || res.Stdout != "" || !strings.Contains(res.Stderr, "Missing value for --name") {
		t.Fatalf("expected non-JSON exit 2 for --name --json, got %+v", res)
	}

	// --title -h must not trigger --help.
	moveCmd, err := Parse([]string{"move", id, "--pid", "123", "--title", "-h"})
	if err != nil || moveCmd.Request.Name == nil || *moveCmd.Request.Name != "-h" {
		t.Fatalf("expected title -h parsed cleanly, got %+v err=%v", moveCmd, err)
	}
	var called bool
	moveExec := Execute([]string{"move", id, "--pid", "123", "--title", "-h"}, func(req displaycore.DisplayRequest, _ bool, _ displaycore.BackendKind) (displaycore.DisplayResponse, error) {
		called = true
		if req.Name == nil || *req.Name != "-h" {
			t.Fatalf("expected -h title passed to transport, got %+v", req.Name)
		}
		return displaycore.DisplayResponse{Session: &displaycore.DisplaySession{ID: id, Name: "Win"}}, nil
	})
	if moveExec.ExitCode != 0 || !called {
		t.Fatalf("expected move --title -h to execute, got %+v called=%v", moveExec, called)
	}

	// Canonical duplicate --output / -o detection.
	if _, err := Parse([]string{"screenshot", id, "--output", "/tmp/a.png", "-o", "/tmp/b.png"}); err == nil {
		t.Fatal("expected duplicate error for --output and -o")
	}

	// Reject single-dash flags as missing values for --output / -o.
	if _, err := Parse([]string{"screenshot", id, "--output", "-o"}); err == nil {
		t.Fatal("expected missing value error for --output -o")
	}

	// Usage documents mcp subcommands.
	if !strings.Contains(Usage(), "agentscreen mcp <serve|install|status>") {
		t.Fatalf("expected Usage() to document mcp subcommands:\n%s", Usage())
	}
}
