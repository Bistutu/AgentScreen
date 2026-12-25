package main

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/Bistutu/AgentScreen/platforms/internal/winmonitor"
)

func TestWindowsCLIBasicFlagsAndValidation(t *testing.T) {
	if code := run([]string{"--help"}); code != 0 {
		t.Fatalf("--help exited %d, want 0", code)
	}
	if code := run([]string{"--version"}); code != 0 {
		t.Fatalf("--version exited %d, want 0", code)
	}
	if code := run([]string{"unknown"}); code != 1 {
		t.Fatalf("unknown command exited %d, want 1", code)
	}
}

func TestWindowsDoctorJSONAndFailure(t *testing.T) {
	origList := listMonitors
	defer func() { listMonitors = origList }()

	listMonitors = func() ([]winmonitor.Monitor, error) {
		return []winmonitor.Monitor{
			{Device: `\\.\DISPLAY1`, Primary: true, Bounds: winmonitor.Rect{Right: 1920, Bottom: 1080}},
			{Device: `\\.\DISPLAY2`, RecognizedVirtual: true, Bounds: winmonitor.Rect{Left: 1920, Right: 3840, Bottom: 1080}},
		}, nil
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origOut := os.Stdout
	os.Stdout = w
	code := run([]string{"doctor", "--json"})
	_ = w.Close()
	os.Stdout = origOut
	if code != 0 {
		t.Fatalf("doctor --json exited %d, want 0", code)
	}
	var payload map[string]any
	if err := json.NewDecoder(r).Decode(&payload); err != nil {
		t.Fatalf("decode doctor JSON: %v", err)
	}
	_ = r.Close()
	if payload["ok"] != true || payload["backend"] != "windows-byo-vdd" || payload["virtualDisplayCount"] != float64(1) {
		t.Fatalf("unexpected doctor payload: %+v", payload)
	}

	listMonitors = func() ([]winmonitor.Monitor, error) {
		return nil, errors.New("no interactive desktop")
	}
	if code := run([]string{"doctor", "--json"}); code != 1 {
		t.Fatalf("doctor failure exited %d, want 1", code)
	}
}

func TestWindowsScreenshotIncompleteRequestJSON(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	code := run([]string{"screenshot", "--display", "missing"})
	_ = w.Close()
	os.Stdout = orig
	if code != 1 {
		t.Fatalf("incomplete screenshot exited %d, want 1", code)
	}
	var payload struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(r).Decode(&payload); err != nil {
		t.Fatalf("decode error JSON: %v", err)
	}
	_ = r.Close()
	if payload.OK || payload.Error == "" {
		t.Fatalf("unexpected error payload: %+v", payload)
	}
}
