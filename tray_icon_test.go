package main

import (
	"bytes"
	"image/png"
	"testing"
)

func TestMakeTemplateTrayIcon(t *testing.T) {
	raw := makeTemplateTrayIcon()
	if len(raw) == 0 {
		t.Fatal("expected non-empty PNG bytes")
	}

	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	b := img.Bounds()
	if b.Dx() != 36 || b.Dy() != 36 {
		t.Fatalf("got icon size %dx%d, want 36x36", b.Dx(), b.Dy())
	}

	// Verify pure monochrome black RGB for macOS NSStatusItem template tinting,
	// non-trivial coverage, and anti-aliased edge pixels.
	opaque := 0
	antialiased := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a == 0 {
				continue
			}
			if r != 0 || g != 0 || bl != 0 {
				t.Fatalf("pixel (%d,%d) not pure black template color: rgba=(%d,%d,%d,%d)", x, y, r, g, bl, a)
			}
			if a == 0xffff {
				opaque++
			} else {
				antialiased++
			}
		}
	}
	if opaque < 60 {
		t.Fatalf("expected substantial filled bezel coverage, got only %d opaque pixels", opaque)
	}
	if antialiased < 40 {
		t.Fatalf("expected smooth supersampled edges, got only %d partial-alpha pixels", antialiased)
	}

	// Extreme outer corners must stay transparent.
	for _, pt := range [][2]int{{0, 0}, {35, 0}, {0, 35}, {35, 35}} {
		_, _, _, a := img.At(pt[0], pt[1]).RGBA()
		if a != 0 {
			t.Fatalf("corner (%d,%d) should be transparent, got alpha=%d", pt[0], pt[1], a)
		}
	}
}
