package geometry

import "testing"

func TestParse(t *testing.T) {
	for input, expected := range map[string]string{
		"640X640":   "640x640",
		"1280x720":  "1280x720",
		"1920x1080": "1920x1080",
		"2160x3840": "2160x3840",
		"3840x2160": "3840x2160",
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
		"640x640x1",
		"99999999999999999999x640",
	} {
		if _, err := Parse(input); err == nil {
			t.Errorf("Parse(%q) accepted invalid resolution", input)
		}
	}
}
