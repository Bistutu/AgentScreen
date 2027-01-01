package x11

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/jezek/xgb/xproto"
)

func refScalarSwizzle(src []byte, dst *image.RGBA, w, h int, msb bool) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	stride := w * 4
	nonUniform := false
	var r0, g0, b0 byte
	hasRef := false
	for y := 0; y < h; y++ {
		srow := src[y*stride : (y+1)*stride]
		drow := dst.Pix[y*dst.Stride : y*dst.Stride+stride]
		for i := 0; i < stride; i += 4 {
			var r, g, b byte
			if msb {
				r, g, b = srow[i+1], srow[i+2], srow[i+3]
			} else {
				r, g, b = srow[i+2], srow[i+1], srow[i]
			}
			drow[i], drow[i+1], drow[i+2], drow[i+3] = r, g, b, 0xff
			if !nonUniform {
				if !hasRef {
					r0, g0, b0, hasRef = r, g, b, true
				} else if r != r0 || g != g0 || b != b0 {
					nonUniform = true
				}
			}
		}
	}
	return nonUniform
}

func TestSwizzleAndProbeUniform(t *testing.T) {
	// LSBFirst BGRA: 2x1 uniform black -> nonUniform == false
	dst := image.NewRGBA(image.Rect(0, 0, 2, 1))
	black := make([]byte, 8)
	if swizzleAndProbeUniform(black, dst, 2, 1, false) {
		t.Fatal("uniform black buffer reported non-uniform")
	}

	// LSBFirst BGRA -> RGBA: (#26, #8E, #68) and (#FF, #00, #11)
	lsb := []byte{
		0x68, 0x8E, 0x26, 0x00,
		0x11, 0x00, 0xFF, 0x00,
	}
	if !swizzleAndProbeUniform(lsb, dst, 2, 1, false) {
		t.Fatal("distinct pixels reported uniform")
	}
	if got := dst.Pix[:8]; !bytes.Equal(got, []byte{0x26, 0x8E, 0x68, 0xFF, 0xFF, 0x00, 0x11, 0xFF}) {
		t.Fatalf("LSB swizzle got %v", got)
	}

	// MSBFirst xRGB -> RGBA
	msb := []byte{
		0x00, 0x26, 0x8E, 0x68,
		0x00, 0x26, 0x8E, 0x68,
	}
	if swizzleAndProbeUniform(msb, dst, 2, 1, true) {
		t.Fatal("uniform MSB buffer reported non-uniform")
	}
	if got := dst.Pix[:4]; !bytes.Equal(got, []byte{0x26, 0x8E, 0x68, 0xFF}) {
		t.Fatalf("MSB swizzle got %v", got)
	}
}

func TestSwizzleParityEdgeCases(t *testing.T) {
	// Empty 0x0 must never panic.
	empty := image.NewRGBA(image.Rect(0, 0, 0, 0))
	if swizzleAndProbeUniform(nil, empty, 0, 0, false) {
		t.Fatal("0x0 reported non-uniform")
	}
	if swizzleAndProbeUniform(nil, empty, 0, 0, true) {
		t.Fatal("0x0 MSB reported non-uniform")
	}

	for _, dims := range [][2]int{{1, 1}, {3, 1}, {7, 5}, {101, 101}, {64, 33}} {
		w, h := dims[0], dims[1]
		for _, msb := range []bool{false, true} {
			src := make([]byte, w*h*4)
			for i := 0; i < len(src); i += 4 {
				src[i], src[i+1], src[i+2], src[i+3] = 0x68, 0x8E, 0x26, 0x42
			}
			got := image.NewRGBA(image.Rect(0, 0, w, h))
			want := image.NewRGBA(image.Rect(0, 0, w, h))
			gNU := swizzleAndProbeUniform(src, got, w, h, msb)
			wNU := refScalarSwizzle(src, want, w, h, msb)
			if gNU || wNU || !bytes.Equal(got.Pix, want.Pix) {
				t.Fatalf("uniform %dx%d msb=%v mismatch (got=%v want=%v)", w, h, msb, gNU, wNU)
			}

			// Flip single trailing pixel at the very end to catch lane bleed or tail skips.
			last := len(src) - 4
			src[last], src[last+1], src[last+2], src[last+3] = 0x11, 0x22, 0x33, 0x99
			if w*h > 1 {
				gNU = swizzleAndProbeUniform(src, got, w, h, msb)
				wNU = refScalarSwizzle(src, want, w, h, msb)
				if !gNU || !wNU {
					t.Fatalf("tail flip %dx%d msb=%v missed (got=%v want=%v)", w, h, msb, gNU, wNU)
				}
				if sha256.Sum256(got.Pix) != sha256.Sum256(want.Pix) {
					t.Fatalf("tail flip %dx%d msb=%v SHA mismatch", w, h, msb)
				}
			}

			// Non-uniform unique per-pixel pattern to catch cross-lane SWAR shifts.
			for i := 0; i < len(src); i += 4 {
				px := i / 4
				src[i] = byte(px*37 + 1)
				src[i+1] = byte(px*73 + 5)
				src[i+2] = byte(px*19 + 11)
				src[i+3] = byte(px * 7)
			}
			gNU = swizzleAndProbeUniform(src, got, w, h, msb)
			wNU = refScalarSwizzle(src, want, w, h, msb)
			if gNU != wNU || sha256.Sum256(got.Pix) != sha256.Sum256(want.Pix) {
				t.Fatalf("pattern %dx%d msb=%v parity mismatch (got=%v want=%v)", w, h, msb, gNU, wNU)
			}
		}
	}
}

func TestAtomicWritePNGAndSymlinkSafety(t *testing.T) {
	dir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	out := filepath.Join(dir, "shot.png")
	sha, written, err := atomicWritePNG(out, img)
	if err != nil {
		t.Fatalf("atomicWritePNG failed: %v", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if sha != hex.EncodeToString(sum[:]) || written != int64(len(raw)) {
		t.Fatalf("streaming hash/bytes mismatch: got (%s, %d), want (%s, %d)", sha, written, hex.EncodeToString(sum[:]), len(raw))
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("encoded PNG invalid: %v", err)
	}

	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "out.png")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if err := atomicWriteFile(link, raw); err != nil {
		t.Fatalf("atomicWriteFile over symlink: %v", err)
	}
	if got, err := os.ReadFile(victim); err != nil || string(got) != "keep" {
		t.Fatalf("symlink target was modified: %q, %v", got, err)
	}
	if err := validateOutputPath(dir); err == nil {
		t.Fatal("directory output path accepted")
	}
}

func TestStderrRingBoundedAndTailPreserved(t *testing.T) {
	r := newStderrRing(xvfbStderrCap)
	const lines = 100000
	var lastLine string
	for i := 0; i < lines; i++ {
		lastLine = fmt.Sprintf("xvfb-warning-line-%06d\n", i)
		if _, err := r.Write([]byte(lastLine)); err != nil {
			t.Fatal(err)
		}
	}
	if r.Len() > xvfbStderrCap || r.Len() != xvfbStderrCap {
		t.Fatalf("stderrRing len = %d, want %d", r.Len(), xvfbStderrCap)
	}
	s := r.String()
	if len(s) != xvfbStderrCap {
		t.Fatalf("stderrRing String() len = %d, want %d", len(s), xvfbStderrCap)
	}
	if !strings.HasSuffix(s, lastLine) {
		t.Fatalf("stderrRing lost tail: suffix=%q want=%q", s[len(s)-40:], lastLine)
	}

	// Write larger than capacity retains exact last capacity bytes.
	big := bytes.Repeat([]byte("A"), xvfbStderrCap)
	tail := bytes.Repeat([]byte("Z"), 64)
	_, _ = r.Write(append(big, tail...))
	if got := r.String(); len(got) != xvfbStderrCap || !strings.HasSuffix(got, string(tail)) {
		t.Fatal("stderrRing oversized write lost tail")
	}

	// Concurrent writes under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			msg := []byte(fmt.Sprintf("goroutine-%d-msg\n", id))
			for i := 0; i < 1000; i++ {
				_, _ = r.Write(msg)
			}
		}(g)
	}
	wg.Wait()
	if r.Len() > xvfbStderrCap {
		t.Fatalf("concurrent stderrRing exceeded cap: %d", r.Len())
	}
}

func TestEnvironmentUnsetsWayland(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("WAYLAND_SOCKET", "99")
	lease := Lease{Display: ":42", authority: "/tmp/auth"}
	for _, entry := range lease.environment() {
		if strings.HasPrefix(entry, "WAYLAND_DISPLAY=") || strings.HasPrefix(entry, "WAYLAND_SOCKET=") {
			t.Fatalf("Wayland env leaked into lease: %s", entry)
		}
	}
}

func TestRunFastFailsMissingProgramAndSignalExitCodes(t *testing.T) {
	code, err := Run(context.Background(), geometry.Size{Width: 1280, Height: 720}, []string{"/nonexistent/agentscreen-test-bin"}, nil)
	if code == 0 || err == nil {
		t.Fatalf("expected failure for missing binary, got code=%d err=%v", code, err)
	}
	if got := deadlineCode(WithSignalExitCode(context.Background(), os.Interrupt)); got != 130 {
		t.Fatalf("SIGINT exit code = %d, want 130", got)
	}
	if got := deadlineCode(WithSignalExitCode(context.Background(), syscall.SIGTERM)); got != 143 {
		t.Fatalf("SIGTERM exit code = %d, want 143", got)
	}
	if got := deadlineCode(context.DeadlineExceeded); got != 124 {
		t.Fatalf("TTL exit code = %d, want 124", got)
	}
}

func TestLiveMITSHMAndStreamingHash(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb not installed")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "frame.png")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var captured CaptureResult
	var capErr error
	code, err := Run(ctx, geometry.Size{Width: 641, Height: 481}, []string{"sh", "-c", "sleep 0.05"}, func(lease Lease) {
		t.Setenv("DISPLAY", lease.Display)
		t.Setenv("XAUTHORITY", lease.authority)
		captured, capErr = captureDisplay(ctx, lease.Display, out)
	})
	if code != 0 || err != nil || capErr != nil {
		t.Fatalf("live capture failed: code=%d err=%v capErr=%v", code, err, capErr)
	}
	if captured.Width != 641 || captured.Height != 481 || captured.Backend != "mit-shm" {
		t.Fatalf("unexpected capture result: %+v", captured)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if captured.SHA256 != hex.EncodeToString(sum[:]) || captured.Bytes != int64(len(raw)) {
		t.Fatalf("CaptureResult digest/bytes mismatch: got (%s,%d) want (%s,%d)",
			captured.SHA256, captured.Bytes, hex.EncodeToString(sum[:]), len(raw))
	}
}

func makeTestSetup(order byte, bpp, pad byte, rMask, gMask, bMask uint32) (*xproto.SetupInfo, *xproto.ScreenInfo) {
	setup := &xproto.SetupInfo{
		ImageByteOrder: order,
		PixmapFormats: []xproto.Format{
			{Depth: 24, BitsPerPixel: bpp, ScanlinePad: pad},
		},
	}
	scr := &xproto.ScreenInfo{
		RootDepth:  24,
		RootVisual: 0x21,
		AllowedDepths: []xproto.DepthInfo{
			{
				Depth: 24,
				Visuals: []xproto.VisualInfo{
					{VisualId: 0x21, RedMask: rMask, GreenMask: gMask, BlueMask: bMask},
				},
			},
		},
	}
	return setup, scr
}

func TestInspectX11PixelFormat(t *testing.T) {
	// Valid LSB BGRX.
	setup, scr := makeTestSetup(xproto.ImageOrderLSBFirst, 32, 32, 0x00ff0000, 0x0000ff00, 0x000000ff)
	pf, err := inspectX11PixelFormat(setup, scr)
	if err != nil || pf.layout != x11LayoutBGRX || pf.msb {
		t.Fatalf("BGRX got (%+v, %v)", pf, err)
	}

	// Valid LSB RGBX.
	setup, scr = makeTestSetup(xproto.ImageOrderLSBFirst, 32, 32, 0x000000ff, 0x0000ff00, 0x00ff0000)
	pf, err = inspectX11PixelFormat(setup, scr)
	if err != nil || pf.layout != x11LayoutRGBX || pf.msb {
		t.Fatalf("RGBX got (%+v, %v)", pf, err)
	}

	// Valid MSB XRGB.
	setup, scr = makeTestSetup(xproto.ImageOrderMSBFirst, 32, 32, 0x00ff0000, 0x0000ff00, 0x000000ff)
	pf, err = inspectX11PixelFormat(setup, scr)
	if err != nil || pf.layout != x11LayoutXRGB || !pf.msb {
		t.Fatalf("XRGB got (%+v, %v)", pf, err)
	}

	// Reject non-32bpp.
	setup, scr = makeTestSetup(xproto.ImageOrderLSBFirst, 24, 32, 0x00ff0000, 0x0000ff00, 0x000000ff)
	if _, err := inspectX11PixelFormat(setup, scr); err == nil {
		t.Fatal("expected error for 24bpp format")
	}

	// Reject unsupported scanline pad.
	setup, scr = makeTestSetup(xproto.ImageOrderLSBFirst, 32, 64, 0x00ff0000, 0x0000ff00, 0x000000ff)
	if _, err := inspectX11PixelFormat(setup, scr); err == nil {
		t.Fatal("expected error for 64-bit scanline pad")
	}

	// Reject 10-bit visual masks.
	setup, scr = makeTestSetup(xproto.ImageOrderLSBFirst, 32, 32, 0x3ff00000, 0x000ffc00, 0x000003ff)
	if _, err := inspectX11PixelFormat(setup, scr); err == nil {
		t.Fatal("expected error for 10-bit visual masks")
	}
}

func TestCoalesceRects(t *testing.T) {
	bounds := image.Rect(0, 0, 1920, 1080)

	// Overlapping and adjacent rects merge into 1; far rect stays separate.
	in := []image.Rectangle{
		image.Rect(10, 10, 50, 50),
		image.Rect(52, 12, 90, 60),        // within 4px gap
		image.Rect(1800, 900, 1999, 1200), // clamped to bounds
		image.Rect(-5, -5, 0, 0),          // empty after clamp
	}
	got := coalesceRects(in, bounds, 16)
	if len(got) != 2 {
		t.Fatalf("coalesceRects len = %d, want 2: %v", len(got), got)
	}
	if got[0] != image.Rect(10, 10, 90, 60) || got[1] != image.Rect(1800, 900, 1920, 1080) {
		t.Fatalf("coalesceRects got %v", got)
	}

	// Pathological > maxRects collapses to single bounding box.
	var many []image.Rectangle
	for row := 0; row < 5; row++ {
		for col := 0; col < 5; col++ {
			x := col * 380
			y := row * 210
			many = append(many, image.Rect(x, y, x+50, y+50))
		}
	}
	collapsed := coalesceRects(many, bounds, 16)
	want := image.Rect(0, 0, 4*380+50, 4*210+50)
	if len(collapsed) != 1 || collapsed[0] != want {
		t.Fatalf("expected collapse to 1 bbox %v, got %d: %v", want, len(collapsed), collapsed)
	}
}

func TestSwizzleRGBXAndIncrementalUniformity(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, 4, 2))
	src := []byte{
		0x11, 0x22, 0x33, 0x00, 0x11, 0x22, 0x33, 0x00,
		0x11, 0x22, 0x33, 0x00, 0x11, 0x22, 0x33, 0x00,
		0x11, 0x22, 0x33, 0x00, 0x11, 0x22, 0x33, 0x00,
		0x11, 0x22, 0x33, 0x00, 0x11, 0x22, 0x33, 0x00,
	}
	if copyRGBXAndProbeUniform(src, dst, 4, 2) {
		t.Fatal("uniform RGBX reported non-uniform")
	}
	if got := dst.Pix[:4]; !bytes.Equal(got, []byte{0x11, 0x22, 0x33, 0xff}) {
		t.Fatalf("RGBX copy got %v", got)
	}
	pfBGRX := x11PixelFormat{layout: x11LayoutBGRX}
	refRGB := uint32(0x11) | (uint32(0x22) << 8) | (uint32(0x33) << 16)
	// Same color in BGRX order -> diffRef=false, localNU=false.
	sameBGRX := []byte{0x33, 0x22, 0x11, 0x00, 0x33, 0x22, 0x11, 0x00}
	diffRef, localNU := swizzleRectIntoFormat(sameBGRX, dst, image.Rect(1, 0, 3, 1), pfBGRX, refRGB)
	if diffRef || localNU {
		t.Fatalf("same-color rect got diffRef=%v localNU=%v", diffRef, localNU)
	}
	// Uniform different color -> diffRef=true, localNU=false.
	altBGRX := []byte{0xAA, 0xBB, 0xCC, 0x00, 0xAA, 0xBB, 0xCC, 0x00}
	diffRef, localNU = swizzleRectIntoFormat(altBGRX, dst, image.Rect(1, 0, 3, 1), pfBGRX, refRGB)
	if !diffRef || localNU {
		t.Fatalf("alt uniform rect got diffRef=%v localNU=%v", diffRef, localNU)
	}
	// Multi-color rect -> diffRef=true, localNU=true.
	mixedBGRX := []byte{0xAA, 0xBB, 0xCC, 0x00, 0x33, 0x22, 0x11, 0x00}
	diffRef, localNU = swizzleRectIntoFormat(mixedBGRX, dst, image.Rect(1, 0, 3, 1), pfBGRX, refRGB)
	if !diffRef || !localNU {
		t.Fatalf("mixed rect got diffRef=%v localNU=%v", diffRef, localNU)
	}
}
