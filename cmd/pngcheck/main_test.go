package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func writeSolidPNG(t *testing.T, path string, w, h int, c color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyPNG(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.png")
	green := color.RGBA{R: 0x26, G: 0x8E, B: 0x68, A: 0xFF}
	writeSolidPNG(t, good, 120, 90, green)

	if code := run([]string{good, "120x90"}); code != 0 {
		t.Fatalf("valid PNG returned exit %d, want 0", code)
	}
	if code := run([]string{good, "120x90", "#268e68"}); code != 0 {
		t.Fatalf("lowercase hex returned exit %d, want 0", code)
	}
	if code := run([]string{good, "121x90"}); code == 0 {
		t.Fatal("mismatched size accepted")
	}

	black := filepath.Join(dir, "black.png")
	writeSolidPNG(t, black, 120, 90, color.RGBA{A: 0xFF})
	if code := run([]string{black, "120x90", "#268E68"}); code == 0 {
		t.Fatal("black PNG accepted")
	}

	// Single interior cell corrupted must fail 5x5 grid check.
	partial := filepath.Join(dir, "partial.png")
	img := image.NewRGBA(image.Rect(0, 0, 120, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 120; x++ {
			img.SetRGBA(x, y, green)
		}
	}
	img.SetRGBA(120/6, 90/6, color.RGBA{R: 0, G: 0, B: 0, A: 0xFF})
	f, err := os.Create(partial)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if code := run([]string{partial, "120x90", "#268E68"}); code == 0 {
		t.Fatal("partially corrupted interior pixel accepted")
	}

	corrupt := filepath.Join(dir, "corrupt.png")
	if err := os.WriteFile(corrupt, []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{corrupt, "120x90"}); code == 0 {
		t.Fatal("corrupt PNG accepted")
	}
}
