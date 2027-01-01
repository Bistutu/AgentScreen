package geometry

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	for input, expected := range map[string]string{
		"640X640":        "640x640",
		"1280x720":       "1280x720",
		"1920x1080":      "1920x1080",
		"1920×1080":      "1920x1080",
		"2160x3840":      "2160x3840",
		"3840x2160":      "3840x2160",
		"720p":           "1280x720",
		"HD":             "1280x720",
		"1080p":          "1920x1080",
		"FHD":            "1920x1080",
		"1440p":          "2560x1440",
		"qhd":            "2560x1440",
		"4k":             "3840x2160",
		"2160p":          "3840x2160",
		"UHD":            "3840x2160",
		"portrait":       "1080x1920",
		"1080p-portrait": "1080x1920",
	} {
		size, err := Parse(input)
		if err != nil || size.String() != expected {
			t.Errorf("Parse(%q) = %v, %v, want %s", input, size, err, expected)
		}
	}
	for _, input := range []string{
		"",
		"640",
		"640x639",
		"639x640",
		"3841x640",
		"640x3841",
		"3840x2161",
		"3840x3840",
		"640x1a",
		"x640",
		"+640x640",
		"640x+640",
		"-640x640",
		"640x-640",
		" 640x640",
		"640x640 ",
		" 1080p",
		"1080p ",
		"640x640x1",
		"99999999999999999999x640",
		"8k",
	} {
		if _, err := Parse(input); err == nil {
			t.Errorf("Parse(%q) accepted invalid resolution", input)
		}
	}
}

func TestPresets(t *testing.T) {
	list := Presets()
	if len(list) != 5 {
		t.Fatalf("expected 5 presets, got %d", len(list))
	}
	for _, p := range list {
		if err := p.Size.Validate(); err != nil {
			t.Errorf("preset %s invalid: %v", p.Name, err)
		}
		got, err := Parse(p.Name)
		if err != nil || got != p.Size {
			t.Errorf("Parse(%q) = %v, %v; want %v", p.Name, got, err, p.Size)
		}
		if id, ok := ParsePreset(" " + p.Name + " "); !ok || id != p.ID {
			t.Errorf("ParsePreset(%q) = %q, %v; want %q, true", p.Name, id, ok, p.ID)
		}
		if id, ok := p.Size.Preset(); !ok || id != p.ID {
			t.Errorf("Size.Preset() = %q, %v; want %q", id, ok, p.ID)
		}
	}
	if _, ok := ParsePreset("8k"); ok {
		t.Error("expected 8k preset to be rejected")
	}
	if PresetPortrait.AspectLabel() != "9:16" || Preset1080p.AspectLabel() != "16:9" {
		t.Error("unexpected preset aspect labels")
	}
}

func TestDisplayRect(t *testing.T) {
	a := DisplayRect{X: 0, Y: 0, Width: 1440, Height: 900}
	b := DisplayRect{X: 1440, Y: 0, Width: 1920, Height: 1080}
	if a.Intersects(b) {
		t.Error("adjacent rects should not intersect")
	}
	c := DisplayRect{X: 100, Y: 100, Width: 800, Height: 600}
	if !a.Intersects(c) {
		t.Error("overlapping rects should intersect")
	}
	if !a.Contains(c, 0) {
		t.Error("a should contain c")
	}
	edge := DisplayRect{X: -1, Y: 0, Width: 1441, Height: 900}
	if a.Contains(edge, 0) || !a.Contains(edge, 1) {
		t.Error("tolerance handling mismatch")
	}
	inset := a.InsetBy(10, 20)
	if inset != (DisplayRect{X: 10, Y: 20, Width: 1420, Height: 860}) {
		t.Errorf("unexpected inset: %+v", inset)
	}
	clamped := a.InsetBy(1000, 1000)
	if clamped.Width != 0 || clamped.Height != 0 {
		t.Errorf("expected clamped 0 size, got %+v", clamped)
	}
}

func TestUXMath(t *testing.T) {
	w, h := FittedWindowSize(Size{Width: 1920, Height: 1080}, 780, 640, 360, 280, 40)
	if w != 780 || h != 479 {
		t.Errorf("FittedWindowSize(1080p) = (%v, %v), want (780, 479)", w, h)
	}
	pw, ph := FittedWindowSize(Size{Width: 1080, Height: 1920}, 780, 640, 360, 280, 40)
	if pw != 360 || ph != 640 {
		t.Errorf("FittedWindowSize(portrait) = (%v, %v), want (360, 640)", pw, ph)
	}

	edge := 960
	cw, ch := CaptureDimensions(1920, 1080, &edge)
	if cw != 960 || ch != 540 || cw%2 != 0 || ch%2 != 0 {
		t.Errorf("CaptureDimensions(1920,1080,960) = (%d,%d), want (960,540)", cw, ch)
	}
	cw2, ch2 := CaptureDimensions(1920, 1080, nil)
	if cw2 != 1920 || ch2 != 1080 {
		t.Errorf("CaptureDimensions nil cap = (%d,%d)", cw2, ch2)
	}
	cw3, ch3 := CaptureDimensions(0, 1080, &edge)
	if cw3 != 2 || ch3 != 2 {
		t.Errorf("CaptureDimensions zero = (%d,%d), want (2,2)", cw3, ch3)
	}
	small := 1
	cw4, ch4 := CaptureDimensions(100, 100, &small)
	if cw4 != 2 || ch4 != 2 {
		t.Errorf("CaptureDimensions tiny cap = (%d,%d), want (2,2)", cw4, ch4)
	}

	now := time.Unix(1_700_000_000, 0)
	exp := now.Add(600 * time.Second)
	if got := ExtendedTTL(&exp, now, 1800); got != 2400 {
		t.Errorf("ExtendedTTL = %d, want 2400", got)
	}
	far := now.Add(90_000 * time.Second)
	if got := ExtendedTTL(&far, now, 60); got != MaximumTTL {
		t.Errorf("ExtendedTTL clamp = %d, want %d", got, MaximumTTL)
	}

	txt, expiring, warn := RemainingLeaseLabel(now.Add(125*time.Second), now)
	if txt != "2:05" || expiring || !warn {
		t.Errorf("RemainingLeaseLabel(125s) = (%q, %v, %v)", txt, expiring, warn)
	}
	txt2, expiring2, warn2 := RemainingLeaseLabel(now.Add(3723*time.Second), now)
	if txt2 != "1:02:03" || expiring2 || warn2 {
		t.Errorf("RemainingLeaseLabel(3723s) = (%q, %v, %v)", txt2, expiring2, warn2)
	}
	txt3, expiring3, warn3 := RemainingLeaseLabel(now, now)
	if txt3 != "" || !expiring3 || !warn3 {
		t.Errorf("RemainingLeaseLabel(0s) = (%q, %v, %v)", txt3, expiring3, warn3)
	}

	if got := SanitizedFilename("  a/b:c\\d\x00e  ", "fb"); got != "a-b-c-d-e" {
		t.Errorf("SanitizedFilename = %q", got)
	}
	if got := SanitizedFilename(" ... ", "Default"); got != "Default" {
		t.Errorf("SanitizedFilename fallback = %q", got)
	}

	if !ShouldLaunchGUI(nil) {
		t.Error("empty args should launch GUI")
	}
	if !ShouldLaunchGUI([]string{"-psn_0_12345", "-AppleLanguages", "(en)", "-NSDocumentRevisionsDebugMode", "YES"}) {
		t.Error("LaunchServices args should launch GUI")
	}
	if ShouldLaunchGUI([]string{"list"}) || ShouldLaunchGUI([]string{"--version"}) {
		t.Error("CLI args must not launch GUI")
	}

	if GridColumnCount(1, 1200, 800) != 1 || GridColumnCount(2, 500, 800) != 1 ||
		GridColumnCount(3, 700, 800) != 2 || GridColumnCount(5, 1000, 800) != 3 {
		t.Error("unexpected GridColumnCount")
	}

	ref := DisplayRect{X: 0, Y: 0, Width: 1440, Height: 900}
	if RelativePlacementOf(DisplayRect{X: 1440, Y: 0, Width: 1920, Height: 1080}, ref) != PlacementRight {
		t.Error("expected right placement")
	}
	if RelativePlacementOf(DisplayRect{X: -1920, Y: 0, Width: 1920, Height: 1080}, ref) != PlacementLeft {
		t.Error("expected left placement")
	}
	if RelativePlacementOf(DisplayRect{X: 0, Y: -1080, Width: 1920, Height: 1080}, ref) != PlacementAbove {
		t.Error("expected above placement")
	}
	if RelativePlacementOf(DisplayRect{X: 0, Y: 900, Width: 1920, Height: 1080}, ref) != PlacementBelow {
		t.Error("expected below placement")
	}
	if RelativePlacementOf(ref, ref) != PlacementSecondary {
		t.Error("expected secondary placement")
	}

	refs := []SessionRef{
		{ID: "a", Online: false},
		{ID: "b", Online: true},
		{ID: "c", Online: true},
	}
	if got := NextSelectedSessionID("a", refs, "c"); got != "c" {
		t.Errorf("preferred failed: %q", got)
	}
	if got := NextSelectedSessionID("a", refs, "missing"); got != "a" {
		t.Errorf("current failed: %q", got)
	}
	if got := NextSelectedSessionID("gone", refs, ""); got != "b" {
		t.Errorf("online fallback failed: %q", got)
	}
	if got := NextSelectedSessionID("", nil, ""); got != "" {
		t.Errorf("empty failed: %q", got)
	}
}

func BenchmarkParse(b *testing.B) {
	inputs := []string{"1080p", "1920x1080", "4k", "1920×1080", "portrait"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Parse(inputs[i%len(inputs)]); err != nil {
			b.Fatal(err)
		}
	}
}
