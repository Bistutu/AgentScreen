package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strconv"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/winmonitor"
)

func TestWindowsCLIBasicFlagsAndValidation(t *testing.T) {
	if code := run([]string{"--help"}); code != 0 {
		t.Fatalf("--help exited %d, want 0", code)
	}
	if code := run([]string{"--version"}); code != 0 {
		t.Fatalf("--version exited %d, want 0", code)
	}
	if code := run([]string{"unknown"}); code != 2 {
		t.Fatalf("unknown command exited %d, want 2", code)
	}
	if code := run([]string{"mcp", "install", "--all", "--client", "cursor"}); code != 2 {
		t.Fatalf("conflicting --all --client exited %d, want 2", code)
	}
	if code := run([]string{"mcp", "install", "--client", "cursor", "extra"}); code != 2 {
		t.Fatalf("trailing positional arg exited %d, want 2", code)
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
	for _, args := range [][]string{
		{"screenshot", "--display", "missing"},
		{"screenshot", "--json", "--display", "missing"},
	} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		orig := os.Stdout
		os.Stdout = w
		code := run(args)
		_ = w.Close()
		os.Stdout = orig
		if code != 2 {
			t.Fatalf("%v: incomplete screenshot exited %d, want 2", args, code)
		}
		var payload struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.NewDecoder(r).Decode(&payload); err != nil {
			t.Fatalf("%v: decode error JSON: %v", args, err)
		}
		_ = r.Close()
		if payload.OK || payload.Error == "" {
			t.Fatalf("%v: unexpected error payload: %+v", args, payload)
		}
	}
}

func TestWindowsMCPMoveValidation(t *testing.T) {
	h := windowsMCPHandler()
	if _, err := h.Move(context.Background(), `\\.\DISPLAY2`, 0, ""); err == nil {
		t.Fatal("expected error for pid=0")
	}
	if strconv.IntSize == 64 {
		over := int64(math.MaxUint32) + 1
		if _, err := h.Move(context.Background(), `\\.\DISPLAY2`, int(over), ""); err == nil {
			t.Fatal("expected error for pid > MaxUint32")
		}
	}
	if _, err := h.Move(context.Background(), `\\.\DISPLAY2`, 1234, "My Window"); err == nil {
		t.Fatal("expected error for unsupported title filtering")
	}
}
