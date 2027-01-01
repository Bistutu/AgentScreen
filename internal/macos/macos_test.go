package macos

import (
	"math"
	"testing"
)

func TestComputeEffectiveHiDPI(t *testing.T) {
	cases := []struct {
		name   string
		w, h   int
		hiDPI  bool
		expect bool
	}{
		{"disabled", 1920, 1080, false, false},
		{"1080p_enabled", 1920, 1080, true, true},
		{"1440p_enabled", 2560, 1440, true, true},
		{"4k_exact_limit", 3840, 2160, true, true},
		{"width_exceeds_7680", 3841, 2160, true, false},
		{"height_exceeds_4320", 1920, 2161, true, false},
		{"portrait_1080x1920", 1080, 1920, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := computeEffectiveHiDPI(tc.w, tc.h, tc.hiDPI); got != tc.expect {
				t.Fatalf("computeEffectiveHiDPI(%d,%d,%v) = %v, want %v", tc.w, tc.h, tc.hiDPI, got, tc.expect)
			}
		})
	}
}

func TestAppKitVisibleToCG(t *testing.T) {
	t.Run("primary_display_menubar_and_dock", func(t *testing.T) {
		cg := Rect{X: 0, Y: 0, Width: 1440, Height: 900}
		// Menu bar 25px at top, Dock 60px at bottom (AppKit origin bottom-left).
		got := appKitVisibleToCG(cg, 0, 900, 0, 875, 1440, 815)
		want := Rect{X: 0, Y: 25, Width: 1440, Height: 815}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("secondary_display_right_of_primary", func(t *testing.T) {
		cg := Rect{X: 1440, Y: 0, Width: 1920, Height: 1080}
		// Secondary display has 25px menu bar and 50px left dock inset.
		got := appKitVisibleToCG(cg, 1440, 1080, 1490, 1055, 1870, 1055)
		want := Rect{X: 1490, Y: 25, Width: 1870, Height: 1055}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("rounds_fractional_dimensions", func(t *testing.T) {
		cg := Rect{X: 0, Y: 0, Width: 1440, Height: 900}
		got := appKitVisibleToCG(cg, 0, 900, 0.6, 874.4, 1439.6, 815.7)
		want := Rect{X: 1, Y: 26, Width: 1440, Height: 816}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
}

func TestResolveMovableWindowID(t *testing.T) {
	ax := axWindowCandidate{index: 2, title: "Editor"}
	matched := windowMatchPair{
		cg: cgWindowCandidate{ordinal: 7, windowNumber: 9001, hasNumber: true},
		ax: &ax,
	}
	if got := resolveMovableWindowID(matched); got != 2 {
		t.Fatalf("matched resolveMovableWindowID = %d, want 2", got)
	}
	unmatched := windowMatchPair{
		cg: cgWindowCandidate{ordinal: 0, windowNumber: 42, hasNumber: true},
		ax: nil,
	}
	if got := resolveMovableWindowID(unmatched); got != -1 {
		t.Fatalf("unmatched resolveMovableWindowID = %d, want -1 (must not leak CG windowNumber)", got)
	}
}

func TestSWAR64BGRAToRGBAAndProbeParity(t *testing.T) {
	for _, dims := range [][2]int{{0, 0}, {1, 1}, {3, 1}, {7, 5}, {9, 3}, {33, 19}} {
		w, h := dims[0], dims[1]
		if w == 0 || h == 0 {
			out, nu := bgraToRGBAAndProbe(nil, nil, w, h, 0, false)
			if len(out) != 0 || nu {
				t.Fatalf("0x0 bgraToRGBAAndProbe = (%d,%v)", len(out), nu)
			}
			continue
		}
		bpr := w*4 + 12 // padded stride
		src := make([]byte, bpr*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				o := y*bpr + x*4
				src[o], src[o+1], src[o+2], src[o+3] = 10, 20, 30, 128
			}
		}
		out, nu := bgraToRGBAAndProbe(nil, src, w, h, bpr, false)
		if nu {
			t.Fatalf("%dx%d uniform reported non-uniform", w, h)
		}
		for i := 0; i < w*h*4; i += 4 {
			if out[i] != 30 || out[i+1] != 20 || out[i+2] != 10 || out[i+3] != 128 {
				t.Fatalf("%dx%d pixel %d = %v", w, h, i/4, out[i:i+4])
			}
		}

		// Flip alpha only on last pixel: forceOpaque=false detects it, forceOpaque=true ignores it and writes 0xff.
		last := (h-1)*bpr + (w-1)*4
		if w*h > 1 {
			src[last+3] = 200
			if _, nu := bgraToRGBAAndProbe(nil, src, w, h, bpr, false); !nu {
				t.Fatalf("%dx%d alpha-only tail diff missed (forceOpaque=false)", w, h)
			}
			opaqueOut, nu := bgraToRGBAAndProbe(nil, src, w, h, bpr, true)
			if nu {
				t.Fatalf("%dx%d alpha-only diff should be ignored (forceOpaque=true)", w, h)
			}
			if opaqueOut[w*h*4-1] != 0xff {
				t.Fatalf("%dx%d forceOpaque alpha = %d, want 255", w, h, opaqueOut[w*h*4-1])
			}

			// Flip RGB on last pixel.
			src[last+2] = 99
			out2, nu := bgraToRGBAAndProbe(nil, src, w, h, bpr, true)
			if !nu || !nonUniformPixels(out2) {
				t.Fatalf("%dx%d RGB tail diff missed", w, h)
			}
			if out2[w*h*4-4] != 99 || out2[w*h*4-1] != 0xff {
				t.Fatalf("%dx%d RGB tail pixel wrong: %v", w, h, out2[w*h*4-4:])
			}
		}

		// copyRGBAAndProbe in-place forceOpaque parity.
		inPlace := make([]byte, w*h*4)
		for i := 0; i < len(inPlace); i += 4 {
			inPlace[i], inPlace[i+1], inPlace[i+2], inPlace[i+3] = 11, 22, 33, 0
		}
		if w*h > 1 {
			inPlace[len(inPlace)-4] = 44
		}
		gotIP, nuIP := copyRGBAAndProbe(inPlace, inPlace, w, h, w*4, true)
		if gotIP[3] != 0xff || (w*h > 1 && !nuIP) || (w*h == 1 && nuIP) {
			t.Fatalf("%dx%d in-place copyRGBAAndProbe failed: alpha=%d nu=%v", w, h, gotIP[3], nuIP)
		}
	}
}

func TestMatchCGAndAXWindowsThreePass(t *testing.T) {
	t.Run("pass1_geometry_and_title_tiebreak", func(t *testing.T) {
		cgs := []cgWindowCandidate{
			{ordinal: 0, windowNumber: 10, hasNumber: true, title: "Alpha", minX: 100, minY: 100, width: 800, height: 600},
			{ordinal: 1, windowNumber: 11, hasNumber: true, title: "Beta", minX: 100, minY: 100, width: 800, height: 600},
		}
		axs := []axWindowCandidate{
			{index: 0, title: "Beta", hasRect: true, minX: 101, minY: 100, width: 800, height: 600},
			{index: 1, title: "Alpha", hasRect: true, minX: 100, minY: 101, width: 800, height: 600},
		}
		pairs := matchCGAndAXWindows(cgs, axs)
		if pairs[0].ax == nil || pairs[0].ax.index != 1 {
			t.Fatalf("expected Alpha to match ax index 1, got %+v", pairs[0].ax)
		}
		if pairs[1].ax == nil || pairs[1].ax.index != 0 {
			t.Fatalf("expected Beta to match ax index 0, got %+v", pairs[1].ax)
		}
	})

	t.Run("pass2_exact_title_fallback", func(t *testing.T) {
		cgs := []cgWindowCandidate{
			{ordinal: 0, title: "Docs", minX: 0, minY: 0, width: 600, height: 500},
			{ordinal: 1, title: "Editor", minX: 50, minY: 50, width: 900, height: 700},
		}
		axs := []axWindowCandidate{
			{index: 0, title: "Editor", hasRect: false},
			{index: 1, title: "Docs", hasRect: true, minX: 200, minY: 200, width: 600, height: 500}, // > 6pt away
		}
		pairs := matchCGAndAXWindows(cgs, axs)
		if pairs[0].ax == nil || pairs[0].ax.index != 1 {
			t.Fatalf("expected Docs to match ax index 1 via title fallback, got %+v", pairs[0].ax)
		}
		if pairs[1].ax == nil || pairs[1].ax.index != 0 {
			t.Fatalf("expected Editor to match ax index 0 via title fallback, got %+v", pairs[1].ax)
		}
	})

	t.Run("pass3_single_remaining_fallback", func(t *testing.T) {
		cgs := []cgWindowCandidate{
			{ordinal: 0, title: "", minX: 10, minY: 20, width: 500, height: 400},
		}
		axs := []axWindowCandidate{
			{index: 2, title: "Resolved Via AX", hasRect: true, minX: 500, minY: 500, width: 300, height: 300},
		}
		pairs := matchCGAndAXWindows(cgs, axs)
		if pairs[0].ax == nil || pairs[0].ax.index != 2 || pairs[0].ax.title != "Resolved Via AX" {
			t.Fatalf("expected single remaining fallback match, got %+v", pairs[0].ax)
		}
	})

	t.Run("no_false_pass3_when_multiple_unmatched", func(t *testing.T) {
		cgs := []cgWindowCandidate{
			{ordinal: 0, minX: 0, minY: 0, width: 500, height: 400},
			{ordinal: 1, minX: 100, minY: 100, width: 500, height: 400},
		}
		axs := []axWindowCandidate{
			{index: 0, title: "A", hasRect: true, minX: 900, minY: 900, width: 100, height: 100},
			{index: 1, title: "B", hasRect: true, minX: 800, minY: 800, width: 100, height: 100},
		}
		pairs := matchCGAndAXWindows(cgs, axs)
		if pairs[0].ax != nil || pairs[1].ax != nil {
			t.Fatalf("expected no match when 2 CG and 2 AX remain unmatched, got %+v %+v", pairs[0].ax, pairs[1].ax)
		}
	})
}

func TestBGRAToRGBAAndUniformity(t *testing.T) {
	// 2x2 image with stride 12 (8 pixel bytes + 4 padding bytes per row).
	src := []byte{
		// Row 0: pixel(0,0) = blue (B=255,G=0,R=0,A=255), pixel(1,0) = red (B=0,G=0,R=255,A=255) + 4 pad
		255, 0, 0, 255, 0, 0, 255, 255, 0xDE, 0xAD, 0xBE, 0xEF,
		// Row 1: pixel(0,1) = green, pixel(1,1) = translucent gray + 4 pad
		0, 255, 0, 255, 10, 20, 30, 128, 0xDE, 0xAD, 0xBE, 0xEF,
	}
	rgba := bgraToRGBA(nil, src, 2, 2, 12)
	want := []byte{
		0, 0, 255, 255, 255, 0, 0, 255,
		0, 255, 0, 255, 30, 20, 10, 128,
	}
	if len(rgba) != len(want) {
		t.Fatalf("len=%d want %d", len(rgba), len(want))
	}
	for i := range want {
		if rgba[i] != want[i] {
			t.Fatalf("byte[%d]=%d want %d", i, rgba[i], want[i])
		}
	}
	if !nonUniformPixels(rgba) {
		t.Fatal("expected non-uniform pixels")
	}

	// Buffer reuse.
	reused := bgraToRGBA(rgba[:0], src, 2, 2, 12)
	if &reused[0] != &rgba[0] {
		t.Fatal("expected destination slice reuse")
	}

	// Uniform pixels.
	uniform := []byte{14, 22, 28, 255, 14, 22, 28, 255, 14, 22, 28, 255}
	if nonUniformPixels(uniform) {
		t.Fatal("expected uniform buffer to return false")
	}
	if nonUniformPixels(nil) {
		t.Fatal("expected nil buffer to return false")
	}
}

func TestSortWindowIndicesAndCentering(t *testing.T) {
	entries := []windowSortEntry{
		{appName: "safari", title: "Z", pid: 20, id: "2"},
		{appName: "Alpha", title: "b", pid: 10, id: "1"},
		{appName: "alpha", title: "A", pid: 10, id: "3"},
	}
	order := sortWindowIndices(entries)
	want := []int{2, 1, 0}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order=%v want %v", order, want)
		}
	}

	dest := Rect{X: 1440, Y: 25, Width: 1920, Height: 1055}
	cx, cy := centeredOrigin(dest, 800, 600)
	if math.Abs(cx-2000) > 1e-6 || math.Abs(cy-252.5) > 1e-6 {
		t.Fatalf("centeredOrigin = (%v,%v), want (2000,252.5)", cx, cy)
	}
	if !rectContainsWithTolerance(dest, 1438.5, 25, 1920, 1055, 2) {
		t.Fatal("expected rect within 2pt tolerance to pass")
	}
	if rectContainsWithTolerance(dest, 1437, 25, 1920, 1055, 2) {
		t.Fatal("expected rect outside 2pt tolerance to fail")
	}
}
