package mcp

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func writePNGFile(t *testing.T, path string, img image.Image) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestComparePNGsByteIdenticalAndCorruptIdentical(t *testing.T) {
	dir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 37, 29))
	for y := 0; y < 29; y++ {
		for x := 0; x < 37; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 5), uint8(y * 7), 120, 255})
		}
	}
	p1 := filepath.Join(dir, "a.png")
	p2 := filepath.Join(dir, "b.png")
	writePNGFile(t, p1, img)
	raw, err := os.ReadFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Same file fast path.
	same, err := ComparePNGs(p1, p1, 0)
	if err != nil {
		t.Fatalf("same-file ComparePNGs failed: %v", err)
	}
	if same.Changed || same.ChangedPixels != 0 || same.Width != 37 || same.Height != 29 || same.TotalPixels != 37*29 {
		t.Fatalf("unexpected same-file result: %+v", same)
	}

	// Separate byte-identical files fast path.
	dup, err := ComparePNGs(p1, p2, 0.5)
	if err != nil {
		t.Fatalf("byte-identical ComparePNGs failed: %v", err)
	}
	if dup.Changed || dup.ChangedPixels != 0 || dup.Width != 37 || dup.Height != 29 || dup.MinChangedPct != 0.5 {
		t.Fatalf("unexpected byte-identical result: %+v", dup)
	}

	// Corrupt byte-identical non-PNG must NOT short-circuit to Changed=false.
	bad := filepath.Join(dir, "bad.png")
	if err := os.WriteFile(bad, []byte("not-a-valid-png-file-longer-than-24-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ComparePNGs(bad, bad, 0); err == nil {
		t.Fatal("expected decode error for corrupt identical file")
	}
}

func TestDiffMixedRGBANRGBAAndNRGBAZeroAlphaParity(t *testing.T) {
	// Odd width exercises trailing single-pixel branch in all fast comparators.
	const w, h = 7, 5

	// 1. Two NRGBA images differing only in RGB where A==0 must compare equal (matching color.NRGBA.RGBA()).
	n1 := image.NewNRGBA(image.Rect(0, 0, w, h))
	n2 := image.NewNRGBA(image.Rect(0, 0, w, h))
	n1.SetNRGBA(6, 4, color.NRGBA{R: 10, G: 20, B: 30, A: 0})
	n2.SetNRGBA(6, 4, color.NRGBA{R: 200, G: 100, B: 50, A: 0})
	changed, rect := diffExactPixels(n1, n2, w, h)
	if changed != 0 || !rect.Empty() {
		t.Fatalf("NRGBA A==0 mismatch: changed=%d rect=%v", changed, rect)
	}

	// 2. Flip one visible pixel at odd trailing column.
	n2.SetNRGBA(6, 2, color.NRGBA{R: 120, G: 60, B: 30, A: 128})
	changed, rect = diffExactPixels(n1, n2, w, h)
	if changed != 1 || rect != image.Rect(6, 2, 7, 3) {
		t.Fatalf("NRGBA diff mismatch: changed=%d rect=%v", changed, rect)
	}

	// 3. Mixed RGBA vs NRGBA (both orders) verified pixel-by-pixel against stdlib At().RGBA().
	rImg := image.NewRGBA(image.Rect(0, 0, w, h))
	nImg := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Opaque identical pixel (fast path).
	rImg.SetRGBA(0, 0, color.RGBA{R: 50, G: 100, B: 150, A: 255})
	nImg.SetNRGBA(0, 0, color.NRGBA{R: 50, G: 100, B: 150, A: 255})
	// Non-zero RGB with A==0 in RGBA differs from NRGBA A==0!
	rImg.SetRGBA(1, 0, color.RGBA{R: 10, G: 20, B: 30, A: 0})
	nImg.SetNRGBA(1, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 0})
	// Matching premultiplied semi-transparent pixel: NRGBA(255,0,0,128) -> RGBA(128,0,0,128)? Check exact via stdlib.
	nSemi := color.NRGBA{R: 255, G: 0, B: 0, A: 255}
	nImg.SetNRGBA(2, 1, nSemi)
	rImg.SetRGBA(2, 1, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	// Differing semi-transparent pixel at odd trailing column.
	nImg.SetNRGBA(6, 4, color.NRGBA{R: 200, G: 100, B: 50, A: 100})
	rImg.SetRGBA(6, 4, color.RGBA{R: 200, G: 100, B: 50, A: 100})

	wantChanged := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r1, g1, b1, a1 := rImg.At(x, y).RGBA()
			r2, g2, b2, a2 := nImg.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				wantChanged++
			}
		}
	}
	gotAB, rectAB := diffExactPixels(rImg, nImg, w, h)
	gotBA, rectBA := diffExactPixels(nImg, rImg, w, h)
	if gotAB != wantChanged || gotBA != wantChanged || rectAB != rectBA {
		t.Fatalf("mixed RGBA/NRGBA mismatch: gotAB=%d(%v) gotBA=%d(%v) want=%d", gotAB, rectAB, gotBA, rectBA, wantChanged)
	}
}

func TestPreparedPNGPollingAndRunAssertVisualChange(t *testing.T) {
	dir := t.TempDir()
	baseImg := image.NewRGBA(image.Rect(0, 0, 32, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 32; x++ {
			baseImg.SetRGBA(x, y, color.RGBA{10, 20, 30, 255})
		}
	}
	changedImg := image.NewRGBA(image.Rect(0, 0, 32, 24))
	copy(changedImg.Pix, baseImg.Pix)
	changedImg.SetRGBA(15, 11, color.RGBA{255, 255, 255, 255})

	beforePath := filepath.Join(dir, "before.png")
	samePath := filepath.Join(dir, "same.png")
	diffPath := filepath.Join(dir, "diff.png")
	writePNGFile(t, beforePath, baseImg)
	raw, _ := os.ReadFile(beforePath)
	_ = os.WriteFile(samePath, raw, 0o600)
	writePNGFile(t, diffPath, changedImg)

	prep, err := PreparePNG(beforePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ComparePrepared(nil, samePath, 0); err == nil {
		t.Fatal("expected error for nil PreparedPNG")
	}
	rSame, err := ComparePrepared(prep, samePath, 0)
	if err != nil || rSame.Changed || rSame.Width != 32 || rSame.Height != 24 {
		t.Fatalf("expected unchanged prepared compare, got %+v err=%v", rSame, err)
	}
	rDiff, err := ComparePrepared(prep, diffPath, 0)
	if err != nil || !rDiff.Changed || rDiff.ChangedPixels != 1 {
		t.Fatalf("expected 1px diff on prepared compare, got %+v err=%v", rDiff, err)
	}

	// Verify runAssertVisualChange polls until change appears.
	var calls atomic.Int32
	h := Handler{
		Capture: func(_ context.Context, _, outPath string) (any, error) {
			n := calls.Add(1)
			src := samePath
			if n >= 2 {
				src = diffPath
			}
			b, err := os.ReadFile(src)
			if err != nil {
				return nil, err
			}
			return map[string]any{"path": outPath}, os.WriteFile(outPath, b, 0o600)
		},
	}
	resAny, err := runAssertVisualChange(context.Background(), h, AssertChangeArgs{
		Before:    beforePath,
		TimeoutMs: 2000,
		PollMs:    50,
	})
	if err != nil {
		t.Fatal(err)
	}
	res := resAny.(DiffResult)
	if !res.Changed || res.ChangedPixels != 1 || calls.Load() < 2 {
		t.Fatalf("unexpected poll result: %+v calls=%d", res, calls.Load())
	}
}
