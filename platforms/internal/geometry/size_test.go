package geometry

import "testing"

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
