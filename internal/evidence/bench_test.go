package evidence

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	benchRelPathSink string
	benchDestSink    string
)

func writeBench1080pPNG(b *testing.B, path string) {
	b.Helper()
	const w, h = 1920, 1080
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := y * img.Stride
		for x := 0; x < w; x++ {
			off := row + x*4
			img.Pix[off] = byte((0x0E + x/4) & 0xFF)
			img.Pix[off+1] = byte((0x16 + y/4) & 0xFF)
			img.Pix[off+2] = byte((0x1C + (x^y)/8) & 0xFF)
			img.Pix[off+3] = 0xFF
		}
	}
	f, err := os.Create(path)
	if err != nil {
		b.Fatalf("create png: %v", err)
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(f, img); err != nil {
		_ = f.Close()
		b.Fatalf("encode png: %v", err)
	}
	if err := f.Close(); err != nil {
		b.Fatalf("close png: %v", err)
	}
}

func BenchmarkPutCAS_DedupHit_1080p(b *testing.B) {
	dir := b.TempDir()
	src := filepath.Join(dir, "frame.png")
	writeBench1080pPNG(b, src)

	_, _, sizeBytes, deduped, err := PutCAS(dir, src)
	if err != nil {
		b.Fatalf("warm PutCAS: %v", err)
	}
	if deduped {
		b.Fatal("expected initial PutCAS not to be deduped")
	}

	b.ReportAllocs()
	b.SetBytes(sizeBytes)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rel, _, _, hit, err := PutCAS(dir, src)
		if err != nil {
			b.Fatalf("PutCAS: %v", err)
		}
		if !hit {
			b.Fatal("expected dedup hit")
		}
		benchRelPathSink = rel
	}
}

func BenchmarkJournalAppendAndCompact_100(b *testing.B) {
	dir := b.TempDir()
	nonUniform := true
	digest := strings.Repeat("a", 64)
	art := Artifact{
		Kind:             "screenshot",
		Path:             "blobs/" + digest + ".png",
		SHA256:           digest,
		Bytes:            123456,
		Width:            1920,
		Height:           1080,
		Backend:          "mock",
		NonUniformPixels: &nonUniform,
		CapturedAt:       time.Unix(1_700_000_000, 0).UTC().Format(time.RFC3339Nano),
	}
	focus := FocusAudit{FrontmostUnchanged: true, Violations: 0}
	cleanup := CleanupReport{SessionsRemaining: 0, TempDirsRemoved: true, SHMSegmentsLeaked: 0}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		j, err := OpenJournal(dir, "bench-session", "darwin", "mock")
		if err != nil {
			b.Fatalf("OpenJournal: %v", err)
		}
		for n := 0; n < 100; n++ {
			if err := j.Append(art); err != nil {
				b.Fatalf("Append(%d): %v", n, err)
			}
		}
		dest, _, err := j.Compact(focus, cleanup)
		if err != nil {
			b.Fatalf("Compact: %v", err)
		}
		benchDestSink = dest
	}
}
