package main

import (
	"encoding/json"
	"os"
	"testing"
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
