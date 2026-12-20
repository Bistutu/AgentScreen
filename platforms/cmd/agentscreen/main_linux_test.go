package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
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
