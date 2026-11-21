package geometry

import "testing"

func TestParse(t *testing.T) {
	for input, expected := range map[string]string{"640X640": "640x640", "1920x1080": "1920x1080", "2160x3840": "2160x3840"} {
		size, err := Parse(input)
		if err != nil || size.String() != expected {
			t.Errorf("Parse(%s) = %v, %v", input, size, err)
		}
	}
	for _, input := range []string{"", "640", "640x639", "3841x640", "3840x3840", "640x1a", "x640"} {
		if _, err := Parse(input); err == nil {
			t.Errorf("Parse(%q) accepted invalid resolution", input)
		}
	}
}
