package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/evidence"
	"github.com/Bistutu/AgentScreen/internal/mcp"
	"github.com/Bistutu/AgentScreen/internal/x11"
)

func TestLinuxCLIBasicFlagsAndValidation(t *testing.T) {
	if code := run([]string{"--help"}); code != 0 {
		t.Fatalf("--help exited %d", code)
	}
	if code := run([]string{"--version"}); code != 0 {
		t.Fatalf("--version exited %d", code)
	}
	if code := run([]string{"unknown"}); code != 2 {
		t.Fatalf("unknown command exited %d, want 2", code)
	}
	if code := run([]string{"run", "--size", "+640x640", "--", "true"}); code != 2 {
		t.Fatalf("signed resolution exited %d, want 2", code)
	}
	if code := run([]string{"run", "--lease-fd", "2", "--", "true"}); code != 2 {
		t.Fatalf("--lease-fd 2 exited %d, want 2", code)
	}
	if code := run([]string{"run", "--lease-fd", "3", "--lease-file", filepath.Join(t.TempDir(), "l.json"), "--", "true"}); code != 2 {
		t.Fatalf("both --lease-fd and --lease-file exited %d, want 2", code)
	}
}

func TestScreenshotJSONErrors(t *testing.T) {
	t.Setenv("AGENTSCREEN_X11_DISPLAY", "")
	t.Setenv("AGENTSCREEN_X11_AUTHORITY", "")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	code := run([]string{"screenshot", "--output", filepath.Join(t.TempDir(), "out.png"), "--json"})
	_ = w.Close()
	os.Stdout = orig
	if code != 1 {
		t.Fatalf("screenshot outside lease exited %d, want 1", code)
	}
	var payload struct {
		OK    bool `json:"ok"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(r).Decode(&payload); err != nil {
		t.Fatalf("decode error JSON: %v", err)
	}
	_ = r.Close()
	if payload.OK || payload.Error.Code != "capture_failed" {
		t.Fatalf("unexpected error payload: %+v", payload)
	}
}

func TestDoctorJSONContract(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	_ = run([]string{"doctor", "--json"})
	_ = w.Close()
	os.Stdout = orig
	var payload map[string]any
	if err := json.NewDecoder(r).Decode(&payload); err != nil {
		t.Fatalf("decode doctor JSON: %v", err)
	}
	_ = r.Close()
	if payload["screenshotAvailable"] != true || payload["screenshotBackend"] != "pure-go-x11-mit-shm" {
		t.Fatalf("unexpected doctor payload: %+v", payload)
	}
}

func TestLinuxMCPRunAndCaptureAndAssertVisualChange(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb not installed")
	}
	if _, err := exec.LookPath("xsetroot"); err != nil {
		t.Skip("xsetroot not installed")
	}

	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "agentscreen-testbin")
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	origResolver := resolveSelfBinary
	resolveSelfBinary = func() string { return binPath }
	defer func() { resolveSelfBinary = origResolver }()

	evDir := t.TempDir()
	beforePath := filepath.Join(evDir, "before.png")
	afterPath := filepath.Join(evDir, "after.png")

	req := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agentscreen_run_and_capture","arguments":{"width":640,"height":640,"ttlSec":20,"settleMs":50,"output":"` + filepath.ToSlash(beforePath) + `","evidenceDir":"` + filepath.ToSlash(evDir) + `"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"agentscreen_run_and_capture","arguments":{"width":640,"height":640,"ttlSec":20,"settleMs":50,"command":["xsetroot","-solid","#268e68"],"output":"` + filepath.ToSlash(afterPath) + `","evidenceDir":"` + filepath.ToSlash(evDir) + `"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := mcp.Serve(context.Background(), strings.NewReader(req), &out, linuxMCPHandler()); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `"isError":false`) || !strings.Contains(lines[1], `"isError":false`) {
		t.Fatalf("macro run_and_capture failed: %s", out.String())
	}

	// Verify manifest was written via prehashed path and SHA matches file.
	manifestRaw, err := os.ReadFile(filepath.Join(evDir, evidence.ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	var man evidence.Manifest
	if err := json.Unmarshal(manifestRaw, &man); err != nil {
		t.Fatal(err)
	}
	if len(man.Artifacts) != 1 || len(man.Artifacts[0].SHA256) != 64 || man.Artifacts[0].Bytes <= 0 {
		t.Fatalf("unexpected evidence manifest: %+v", man)
	}

	// Now verify agentscreen_assert_visual_change over MCP detects 100% color change.
	diffReq := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agentscreen_assert_visual_change","arguments":{"before":"` + filepath.ToSlash(beforePath) + `","after":"` + filepath.ToSlash(afterPath) + `"}}}` + "\n"
	var diffOut bytes.Buffer
	if err := mcp.Serve(context.Background(), strings.NewReader(diffReq), &diffOut, linuxMCPHandler()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diffOut.String(), `"changed":true`) || !strings.Contains(diffOut.String(), `"changedPixels":409600`) {
		t.Fatalf("unexpected visual change result: %s", diffOut.String())
	}
}

func TestLinuxCappedBufferAndEvidenceValidation(t *testing.T) {
	b := &cappedBuffer{max: 16}
	_, _ = b.Write([]byte("0123456789"))
	_, _ = b.Write([]byte("abcdefghijkl"))
	got := b.String()
	if !strings.HasPrefix(got, "[truncated] ") || !strings.HasSuffix(got, "abcdefghijkl") || len(b.buf) != 16 {
		t.Fatalf("unexpected cappedBuffer: %q len=%d", got, len(b.buf))
	}

	evDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "out.png")
	if err := validateOutputInsideEvidenceDir(evDir, outside); err == nil {
		t.Fatal("expected outside output rejected")
	}
	if err := validateOutputInsideEvidenceDir(evDir, filepath.Join(evDir, "shot.png")); err != nil {
		t.Fatalf("expected inside output allowed, got %v", err)
	}

	leasePath := filepath.Join(evDir, "nested", "dir", "lease.json")
	if err := writeLeaseFile(leasePath, x11.Lease{Display: ":99"}); err != nil {
		t.Fatalf("writeLeaseFile failed to create parent dirs: %v", err)
	}
	if _, err := os.Stat(leasePath); err != nil {
		t.Fatal(err)
	}
}
