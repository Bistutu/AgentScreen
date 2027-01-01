package mockengine

import (
	"testing"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

var (
	benchFrameSink displaycore.FrameRGBA
	benchShotSink  displaycore.ScreenshotData
)

func BenchmarkSyntheticNextFrame_1080p(b *testing.B) {
	gen := NewSyntheticFrameGenerator(1920, 1080, "Bench 1080p")
	b.ReportAllocs()
	b.SetBytes(1920 * 1080 * 4)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchFrameSink = gen.NextFrame()
	}
}

func BenchmarkSyntheticCapturePNG_1080p(b *testing.B) {
	gen := NewSyntheticFrameGenerator(1920, 1080, "Bench 1080p")
	b.ReportAllocs()
	b.SetBytes(1920 * 1080 * 4)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		shot, err := gen.CapturePNGWithMetadata()
		if err != nil {
			b.Fatalf("CapturePNGWithMetadata: %v", err)
		}
		benchShotSink = shot
	}
}
