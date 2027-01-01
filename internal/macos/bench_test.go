package macos

import "testing"

var (
	benchRGBASink []byte
	benchBoolSink bool
)

func makeBenchBGRA1080p(width, height, bytesPerRow int) []byte {
	buf := make([]byte, bytesPerRow*height)
	for y := 0; y < height; y++ {
		row := y * bytesPerRow
		for x := 0; x < width; x++ {
			off := row + x*4
			buf[off] = byte((x + y) & 0xFF)
			buf[off+1] = byte((x * 3) & 0xFF)
			buf[off+2] = byte((y * 5) & 0xFF)
			buf[off+3] = 0xFF
		}
	}
	return buf
}

func BenchmarkBGRAtoRGBA_1080p(b *testing.B) {
	const w, h = 1920, 1080
	const stride = w * 4
	src := makeBenchBGRA1080p(w, h, stride)

	b.Run("ReusableDst", func(b *testing.B) {
		dst := make([]byte, w*h*4)
		b.ReportAllocs()
		b.SetBytes(int64(len(src)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			dst = bgraToRGBA(dst, src, w, h, stride)
			benchRGBASink = dst
		}
	})

	b.Run("NilDst", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(src)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchRGBASink = bgraToRGBA(nil, src, w, h, stride)
		}
	})
}

func BenchmarkNonUniformPixels_1080p(b *testing.B) {
	const w, h = 1920, 1080
	const n = w * h * 4

	b.Run("Uniform", func(b *testing.B) {
		buf := make([]byte, n)
		for i := 0; i < n; i += 4 {
			buf[i] = 0x0E
			buf[i+1] = 0x16
			buf[i+2] = 0x1C
			buf[i+3] = 0xFF
		}
		b.ReportAllocs()
		b.SetBytes(int64(n))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchBoolSink = nonUniformPixels(buf)
		}
	})

	b.Run("NonUniform_Center", func(b *testing.B) {
		buf := make([]byte, n)
		for i := 0; i < n; i += 4 {
			buf[i] = 0x0E
			buf[i+1] = 0x16
			buf[i+2] = 0x1C
			buf[i+3] = 0xFF
		}
		mid := ((h/2)*w + w/2) * 4
		buf[mid] = 0x94
		buf[mid+1] = 0xF0
		buf[mid+2] = 0xC2
		b.ReportAllocs()
		b.SetBytes(int64(n))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchBoolSink = nonUniformPixels(buf)
		}
	})
}
