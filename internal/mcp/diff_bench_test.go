package mcp

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/Bistutu/AgentScreen/internal/protocol"
)

const (
	diffBenchW = 1920
	diffBenchH = 1080
)

var (
	benchDiffSink    DiffResult
	benchPayloadSink []byte
)

func makeRGBAPNG1080p(flipPixel bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, diffBenchW, diffBenchH))
	for y := 0; y < diffBenchH; y++ {
		row := y * img.Stride
		for x := 0; x < diffBenchW; x++ {
			off := row + x*4
			img.Pix[off] = byte((0x0E + x/8) & 0xFF)
			img.Pix[off+1] = byte((0x16 + y/8) & 0xFF)
			img.Pix[off+2] = byte((0x1C + (x^y)/16) & 0xFF)
			img.Pix[off+3] = 0xFF
		}
	}
	if flipPixel {
		img.SetRGBA(1900, 1060, color.RGBA{R: 0x94, G: 0xF0, B: 0xC2, A: 0xFF})
	}
	return img
}

func makeNRGBAPNG1080p() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, diffBenchW, diffBenchH))
	for y := 0; y < diffBenchH; y++ {
		row := y * img.Stride
		for x := 0; x < diffBenchW; x++ {
			off := row + x*4
			img.Pix[off] = byte((0x0E + x/8) & 0xFF)
			img.Pix[off+1] = byte((0x16 + y/8) & 0xFF)
			img.Pix[off+2] = byte((0x1C + (x^y)/16) & 0xFF)
			img.Pix[off+3] = 0xFF
		}
	}
	// One non-opaque pixel forces image/png to decode into *image.NRGBA.
	img.SetNRGBA(1900, 1060, color.NRGBA{R: 0x94, G: 0xF0, B: 0xC2, A: 0xFE})
	return img
}

func writeBenchPNG(b *testing.B, path string, img image.Image) {
	b.Helper()
	f, err := os.Create(path)
	if err != nil {
		b.Fatalf("create %s: %v", path, err)
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(f, img); err != nil {
		_ = f.Close()
		b.Fatalf("encode %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		b.Fatalf("close %s: %v", path, err)
	}
}

func BenchmarkComparePNGs_1080p_Identical(b *testing.B) {
	dir := b.TempDir()
	before := filepath.Join(dir, "before.png")
	after := filepath.Join(dir, "after.png")
	img := makeRGBAPNG1080p(false)
	writeBenchPNG(b, before, img)
	writeBenchPNG(b, after, img)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ComparePNGs(before, after, 0)
		if err != nil {
			b.Fatalf("ComparePNGs: %v", err)
		}
		if res.Changed {
			b.Fatal("expected identical images")
		}
		benchDiffSink = res
	}
}

func BenchmarkComparePNGs_1080p_1pxDiff(b *testing.B) {
	dir := b.TempDir()
	before := filepath.Join(dir, "before.png")
	after := filepath.Join(dir, "after.png")
	writeBenchPNG(b, before, makeRGBAPNG1080p(false))
	writeBenchPNG(b, after, makeRGBAPNG1080p(true))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ComparePNGs(before, after, 0)
		if err != nil {
			b.Fatalf("ComparePNGs: %v", err)
		}
		if !res.Changed || res.ChangedPixels != 1 {
			b.Fatalf("expected 1 changed pixel, got %+v", res)
		}
		benchDiffSink = res
	}
}

func BenchmarkComparePNGs_1080p_MixedRGBA_NRGBA(b *testing.B) {
	dir := b.TempDir()
	before := filepath.Join(dir, "before_rgba.png")
	after := filepath.Join(dir, "after_nrgba.png")
	writeBenchPNG(b, before, makeRGBAPNG1080p(false))
	writeBenchPNG(b, after, makeNRGBAPNG1080p())

	// Verify decoded types genuinely hit the mixed RGBA/NRGBA fallback path.
	imgA, err := decodeImage(before)
	if err != nil {
		b.Fatalf("decode before: %v", err)
	}
	imgB, err := decodeImage(after)
	if err != nil {
		b.Fatalf("decode after: %v", err)
	}
	_, okA := imgA.(*image.RGBA)
	_, okB := imgB.(*image.NRGBA)
	if !okA || !okB {
		b.Fatalf("expected *image.RGBA vs *image.NRGBA, got %T vs %T", imgA, imgB)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ComparePNGs(before, after, 0)
		if err != nil {
			b.Fatalf("ComparePNGs: %v", err)
		}
		if !res.Changed {
			b.Fatal("expected changed result for mixed RGBA/NRGBA")
		}
		benchDiffSink = res
	}
}

func BenchmarkAssertVisualChange_Poll10x_1080p(b *testing.B) {
	dir := b.TempDir()
	before := filepath.Join(dir, "before.png")
	identical := filepath.Join(dir, "identical.png")
	changed := filepath.Join(dir, "changed.png")
	img := makeRGBAPNG1080p(false)
	writeBenchPNG(b, before, img)
	writeBenchPNG(b, identical, img)
	writeBenchPNG(b, changed, makeRGBAPNG1080p(true))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var last DiffResult
		for poll := 0; poll < 10; poll++ {
			after := identical
			if poll == 9 {
				after = changed
			}
			res, err := ComparePNGs(before, after, 0)
			if err != nil {
				b.Fatalf("ComparePNGs poll %d: %v", poll, err)
			}
			last = res
			if res.Changed {
				break
			}
		}
		if !last.Changed {
			b.Fatal("expected change on final poll")
		}
		benchDiffSink = last
	}
}

func BenchmarkAssertVisualChange_Prepared_Poll10x_1080p(b *testing.B) {
	dir := b.TempDir()
	before := filepath.Join(dir, "before.png")
	identical := filepath.Join(dir, "identical.png")
	changed := filepath.Join(dir, "changed.png")
	img := makeRGBAPNG1080p(false)
	writeBenchPNG(b, before, img)
	writeBenchPNG(b, identical, img)
	writeBenchPNG(b, changed, makeRGBAPNG1080p(true))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		prepared, err := PreparePNG(before)
		if err != nil {
			b.Fatalf("PreparePNG: %v", err)
		}
		var last DiffResult
		for poll := 0; poll < 10; poll++ {
			after := identical
			if poll == 9 {
				after = changed
			}
			res, err := ComparePrepared(prepared, after, 0)
			if err != nil {
				b.Fatalf("ComparePrepared poll %d: %v", poll, err)
			}
			last = res
			if res.Changed {
				break
			}
		}
		if !last.Changed {
			b.Fatal("expected change on final poll")
		}
		benchDiffSink = last
	}
}

func BenchmarkMCP_ToolCallEnvelopeMarshal(b *testing.B) {
	res := DiffResult{
		Before:         "/tmp/evidence/before.png",
		After:          "/tmp/evidence/after.png",
		Width:          diffBenchW,
		Height:         diffBenchH,
		Changed:        true,
		ChangedPixels:  20736,
		TotalPixels:    diffBenchW * diffBenchH,
		ChangedPercent: 1.0,
		MinChangedPct:  0.1,
		BoundingBox: &protocol.Rect{
			X:      640,
			Y:      420,
			Width:  192,
			Height: 108,
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		env := protocol.Success("agentscreen_assert_visual_change", res)
		payload, err := json.Marshal(env)
		if err != nil {
			b.Fatalf("json.Marshal(env): %v", err)
		}
		resp := rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("42"),
			Result: map[string]any{
				"resultType":        "complete",
				"isError":           false,
				"structuredContent": env,
				"content":           []map[string]any{{"type": "text", "text": string(payload)}},
			},
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			b.Fatalf("json.Marshal(resp): %v", err)
		}
		benchPayloadSink = raw
	}
}
