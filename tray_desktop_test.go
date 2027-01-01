package main

import (
	"testing"

	"github.com/Bistutu/AgentScreen/internal/app"
)

func TestFormatTrayStatusAndToolTip(t *testing.T) {
	disconn := app.TraySummary{Connected: false, Language: app.LanguageEN}
	if got := formatTrayStatusHeader(disconn); got != "Connecting…" {
		t.Fatalf("got %q, want Connecting…", got)
	}

	empty := app.TraySummary{Connected: true, Backend: "mock", ActiveCount: 0, MaxDisplays: 6, Language: app.LanguageEN}
	if got := formatTrayStatusHeader(empty); got != "Mock · No active displays" {
		t.Fatalf("got %q", got)
	}
	if got := formatTrayToolTip(empty, "0.2.0"); got != "AgentScreen v0.2.0 · Mock · No active displays" {
		t.Fatalf("got tooltip %q", got)
	}

	activeZh := app.TraySummary{Connected: true, Backend: "macos", ActiveCount: 2, MaxDisplays: 6, Language: app.LanguageZhHans}
	if got := formatTrayStatusHeader(activeZh); got != "macOS · 2/6 块显示器" {
		t.Fatalf("got %q", got)
	}
}

func TestTraySignatureChangesOnVisibleFields(t *testing.T) {
	base := app.TraySummary{
		Connected:   true,
		Backend:     "mock",
		ActiveCount: 1,
		MaxDisplays: 6,
		Language:    app.LanguageEN,
		Sessions: []app.TraySessionItem{
			{ID: "s1", Name: "Display 1", Width: 1920, Height: 1080, Online: true, HiDPI: true},
		},
	}
	sig1 := traySignature(base)
	sig2 := traySignature(base)
	if sig1 != sig2 {
		t.Fatalf("signature not deterministic: %q vs %q", sig1, sig2)
	}

	// Tooltip-visible changes must update signature.
	countChanged := base
	countChanged.ActiveCount = 2
	if traySignature(countChanged) == sig1 {
		t.Fatal("expected signature to change when ActiveCount changes")
	}
	langChanged := base
	langChanged.Language = app.LanguageZhHans
	if traySignature(langChanged) == sig1 {
		t.Fatal("expected signature to change when Language changes")
	}
	errChanged := base
	errChanged.Connected = false
	errChanged.ConnectionError = "daemon offline"
	if traySignature(errChanged) == sig1 {
		t.Fatal("expected signature to change when ConnectionError changes")
	}

	// Menu-only fields (rebuilt freshly on click) should NOT force redundant tooltip updates.
	menuOnly := base
	menuOnly.Sessions = []app.TraySessionItem{
		{ID: "s1", Name: "Display 1", Width: 1920, Height: 1080, Online: true, HiDPI: true, Paused: true},
	}
	menuOnly.SelectedID = "s1"
	menuOnly.Paused = true
	if traySignature(menuOnly) != sig1 {
		t.Fatal("expected signature to ignore non-tooltip fields")
	}
}

func TestBuildTrayMenuStructureAndCapacity(t *testing.T) {
	rt := &desktopRuntime{}

	st := app.TraySummary{
		Connected:   true,
		Backend:     "mock",
		ActiveCount: 1,
		MaxDisplays: 6,
		Language:    app.LanguageEN,
		Sessions: []app.TraySessionItem{
			{ID: "abc-123", Name: "Studio One", Width: 1920, Height: 1080, Online: true, HiDPI: true},
		},
	}
	menu := rt.buildTrayMenu(st)
	if menu == nil {
		t.Fatal("expected non-nil menu")
	}

	rt.trayCh = make(chan app.TraySummary, 1)
	rt.enqueueTraySummary(st)
	changed := st
	changed.ActiveCount = 2
	rt.enqueueTraySummary(changed)
	got := <-rt.trayCh
	if got.ActiveCount != 2 {
		t.Fatalf("expected coalesced latest summary with ActiveCount=2, got %d", got.ActiveCount)
	}
}

func TestParsePreviewFrameSessionID(t *testing.T) {
	id, ok := parsePreviewFrameSessionID("/frame/ABC-123")
	if !ok || id != "ABC-123" {
		t.Fatalf("got (%q, %v), want (ABC-123, true)", id, ok)
	}
	id, ok = parsePreviewFrameSessionID("/frame/hello%20world")
	if !ok || id != "hello world" {
		t.Fatalf("got (%q, %v), want (hello world, true)", id, ok)
	}
	for _, bad := range []string{"/", "/frame/", "/frame/a/b", "/other/123"} {
		if got, ok := parsePreviewFrameSessionID(bad); ok {
			t.Fatalf("expected %q to be rejected, got %q", bad, got)
		}
	}
}
