package main

import (
	"fmt"
	"image/color"
	"image/png"
	"os"
	"strconv"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) < 2 || len(args) > 3 {
		fmt.Fprintln(os.Stderr, "usage: pngcheck <file.png> <WxH> [#RRGGBB]")
		return 2
	}
	path := args[0]
	wantW, wantH, err := parseSize(args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngcheck: %v\n", err)
		return 2
	}
	wantHex := "#268E68"
	if len(args) == 3 {
		wantHex = args[2]
	}
	wantColor, err := parseHexRGB(wantHex)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pngcheck: %v\n", err)
		return 2
	}
	if err := verifyPNG(path, wantW, wantH, wantColor); err != nil {
		fmt.Fprintf(os.Stderr, "pngcheck: %v\n", err)
		return 1
	}
	fmt.Printf("ok %s %dx%d %s\n", path, wantW, wantH, strings.ToUpper(wantHex))
	return 0
}

func verifyPNG(path string, wantW, wantH int, want color.NRGBA) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	img, err := png.Decode(f)
	if err != nil {
		return fmt.Errorf("decode PNG %s: %w", path, err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w != wantW || h != wantH {
		return fmt.Errorf("dimensions got %dx%d, want %dx%d", w, h, wantW, wantH)
	}
	// Verify a 5x5 interior grid so corrupt, black, or partially-drawn frames fail reliably.
	for gy := 1; gy <= 5; gy++ {
		y := b.Min.Y + (h*gy)/6
		for gx := 1; gx <= 5; gx++ {
			x := b.Min.X + (w*gx)/6
			got := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if got.R != want.R || got.G != want.G || got.B != want.B {
				return fmt.Errorf("pixel (%d,%d) got #%02X%02X%02X, want #%02X%02X%02X",
					x-b.Min.X, y-b.Min.Y, got.R, got.G, got.B, want.R, want.G, want.B)
			}
		}
	}
	return nil
}

func parseSize(raw string) (int, int, error) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(raw)), "x")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid size %q (want WxH)", raw)
	}
	w, err1 := strconv.Atoi(parts[0])
	h, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("invalid size %q (want positive WxH)", raw)
	}
	return w, h, nil
}

func parseHexRGB(raw string) (color.NRGBA, error) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) != 6 {
		return color.NRGBA{}, fmt.Errorf("invalid hex color %q (want #RRGGBB)", raw)
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.NRGBA{}, fmt.Errorf("invalid hex color %q: %w", raw, err)
	}
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}, nil
}
