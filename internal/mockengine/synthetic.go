package mockengine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"hash/fnv"
	"image"
	"image/jpeg"
	"image/png"
	"sync"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

type pngBufPool struct {
	pool sync.Pool
}

func (p *pngBufPool) Get() *png.EncoderBuffer {
	if v := p.pool.Get(); v != nil {
		return v.(*png.EncoderBuffer)
	}
	return nil
}

func (p *pngBufPool) Put(b *png.EncoderBuffer) {
	p.pool.Put(b)
}

var (
	sharedPNGBufPool pngBufPool
	mockRGBASnapPool sync.Pool // *image.RGBA reused across PNG/JPEG captures
)

func acquireMockRGBASnap(w, h int) *image.RGBA {
	need := w * h * 4
	var img *image.RGBA
	if v := mockRGBASnapPool.Get(); v != nil {
		img = v.(*image.RGBA)
		if cap(img.Pix) < need {
			img.Pix = make([]byte, need)
		} else {
			img.Pix = img.Pix[:need]
		}
	} else {
		img = &image.RGBA{Pix: make([]byte, need)}
	}
	img.Stride = w * 4
	img.Rect = image.Rect(0, 0, w, h)
	return img
}

func releaseMockRGBASnap(img *image.RGBA) {
	if img != nil {
		mockRGBASnapPool.Put(img)
	}
}

// Studio Graphite & Mint/Teal palette in RGBA byte order matching SyntheticFrameGenerator.swift.
var (
	colorBG         = [4]byte{0x0E, 0x16, 0x1C, 0xFF} // #0E161C studio stage
	colorGrid       = [4]byte{0x1A, 0x25, 0x2D, 0xFF} // #1A252D subtle 64px grid
	colorReticle    = [4]byte{0x94, 0xF0, 0xC2, 0xFF} // #94F0C2 studio mint
	colorBorder     = [4]byte{0x29, 0x38, 0x42, 0xFF}
	colorWinBody    = [4]byte{0x1A, 0x25, 0x2E, 0xFF}
	colorTitleBar   = [4]byte{0x25, 0x33, 0x3F, 0xFF}
	colorLiveGreen  = [4]byte{0x3C, 0xC8, 0x78, 0xFF}
	colorTrafficRed = [4]byte{0xFF, 0x5F, 0x5A, 0xFF}
	colorTrafficYlw = [4]byte{0xFE, 0xBD, 0x2E, 0xFF}
)

// SyntheticFrameGenerator renders a cached studio backdrop with 64px grid, Studio Mint
// corner reticles, center crosshair, simulated window cards, and an incremental dirty-rect
// animated progress bar + pulse dot.
type SyntheticFrameGenerator struct {
	mu           sync.Mutex
	width        int
	height       int
	stride       int
	title        string
	basePixels   []byte
	workPixels   []byte
	prevBarX     int
	prevBarWidth int
	lastWinSig   uint64
	frameIndex   uint64
	dirtyInited  bool
	lastDotMint  bool
	pngEncoder   png.Encoder
}

// NewSyntheticFrameGenerator initializes a generator with dimensions clamped >= 2.
func NewSyntheticFrameGenerator(width, height int, title string) *SyntheticFrameGenerator {
	if width < 2 {
		width = 2
	}
	if height < 2 {
		height = 2
	}
	stride := width * 4
	base := make([]byte, stride*height)
	paintStudioBackdrop(base, width, height, stride, nil)
	work := make([]byte, len(base))
	copy(work, base)
	return &SyntheticFrameGenerator{
		width:      width,
		height:     height,
		stride:     stride,
		title:      title,
		basePixels: base,
		workPixels: work,
		prevBarX:   -1,
		pngEncoder: png.Encoder{
			CompressionLevel: png.BestSpeed,
			BufferPool:       &sharedPNGBufPool,
		},
	}
}

// Size returns the pixel dimensions of this generator.
func (g *SyntheticFrameGenerator) Size() displaycore.PixelSize {
	return displaycore.PixelSize{Width: g.width, Height: g.height}
}

// UpdateWindows re-renders the cached backdrop whenever the visible window layout changes.
func (g *SyntheticFrameGenerator) UpdateWindows(windows []displaycore.WindowInfo, displayOrigin displaycore.DisplayRect) {
	local := make([]displaycore.DisplayRect, 0, len(windows))
	h := fnv.New64a()
	for _, w := range windows {
		if w.Minimized {
			continue
		}
		rect := displaycore.DisplayRect{
			X:      w.Frame.X - displayOrigin.X,
			Y:      w.Frame.Y - displayOrigin.Y,
			Width:  w.Frame.Width,
			Height: w.Frame.Height,
		}
		local = append(local, rect)
		var buf [16]byte
		buf[0] = byte(rect.X)
		buf[1] = byte(rect.X >> 8)
		buf[2] = byte(rect.Y)
		buf[3] = byte(rect.Y >> 8)
		buf[4] = byte(rect.Width)
		buf[5] = byte(rect.Width >> 8)
		buf[6] = byte(rect.Height)
		buf[7] = byte(rect.Height >> 8)
		_, _ = h.Write(buf[:8])
		_, _ = h.Write([]byte(w.Title))
	}
	sig := h.Sum64()

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lastWinSig == sig {
		return
	}
	g.lastWinSig = sig
	paintStudioBackdrop(g.basePixels, g.width, g.height, g.stride, local)
	g.dirtyInited = false
}

// NextFrame advances the animation tick using incremental dirty-rect updates and returns a
// copied FrameRGBA snapshot with exact DirtyRects safe for concurrent consumers.
func (g *SyntheticFrameGenerator) NextFrame() displaycore.FrameRGBA {
	g.mu.Lock()
	defer g.mu.Unlock()
	rects, n, full := g.advanceLocked()
	pix := make([]byte, len(g.workPixels))
	copy(pix, g.workPixels)
	var dirty []displaycore.DisplayRect
	if !full && n > 0 {
		dirty = make([]displaycore.DisplayRect, n)
		copy(dirty, rects[:n])
	}
	return displaycore.FrameRGBA{
		Width:      g.width,
		Height:     g.height,
		Stride:     g.stride,
		Pix:        pix,
		Seq:        g.frameIndex,
		Timestamp:  time.Now(),
		DirtyRects: dirty,
	}
}

// NextFrameInto advances the animation tick and copies the resulting RGBA frame into dst
// (growing dst only if needed) for zero-allocation steady-state frame generation.
func (g *SyntheticFrameGenerator) NextFrameInto(dst []byte) displaycore.FrameRGBA {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.advanceLocked()
	need := len(g.workPixels)
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	copy(dst, g.workPixels)
	return displaycore.FrameRGBA{
		Width:     g.width,
		Height:    g.height,
		Stride:    g.stride,
		Pix:       dst,
		Seq:       g.frameIndex,
		Timestamp: time.Now(),
	}
}

// NextJPEG advances the animation tick and encodes a fast JPEG suitable for live previews.
func (g *SyntheticFrameGenerator) NextJPEG(quality int) ([]byte, uint64, error) {
	if quality <= 0 || quality > 100 {
		quality = 75
	}
	g.mu.Lock()
	g.advanceLocked()
	w, h := g.width, g.height
	img := acquireMockRGBASnap(w, h)
	copy(img.Pix, g.workPixels)
	seq := g.frameIndex
	g.mu.Unlock()

	var buf bytes.Buffer
	buf.Grow(w * h / 8)
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	releaseMockRGBASnap(img)
	if err != nil {
		return nil, seq, displaycore.NewFailure(displaycore.CodeCaptureFailed, err.Error())
	}
	return buf.Bytes(), seq, nil
}

// CapturePNGWithMetadata encodes a full-resolution PNG using a pooled encoder buffer pool
// and snapshot buffer, computing SHA-256 directly over the encoded bytes.
func (g *SyntheticFrameGenerator) CapturePNGWithMetadata() (displaycore.ScreenshotData, error) {
	g.mu.Lock()
	g.advanceLocked()
	w, h := g.width, g.height
	img := acquireMockRGBASnap(w, h)
	copy(img.Pix, g.workPixels)
	g.mu.Unlock()

	var buf bytes.Buffer
	hint := w * h / 16
	if hint < 64*1024 {
		hint = 64 * 1024
	}
	buf.Grow(hint)
	err := g.pngEncoder.Encode(&buf, img)
	releaseMockRGBASnap(img)
	if err != nil {
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, err.Error())
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return displaycore.ScreenshotData{
		Data:             data,
		SHA256:           hex.EncodeToString(sum[:]),
		Width:            w,
		Height:           h,
		NonUniformPixels: true,
	}, nil
}

func (g *SyntheticFrameGenerator) advanceLocked() (rects [3]displaycore.DisplayRect, n int, full bool) {
	w, h, stride := g.width, g.height, g.stride
	if !g.dirtyInited {
		copy(g.workPixels, g.basePixels)
		g.dirtyInited = true
		g.prevBarX = -1
		g.lastDotMint = false
		full = true
	}

	barMargin := w / 16
	if barMargin < 24 {
		barMargin = 24
	}
	trackWidth := w - barMargin*2
	if trackWidth < 32 {
		trackWidth = 32
	}
	barWidth := trackWidth / 5
	if barWidth < 24 {
		barWidth = 24
	}
	barHeight := 6
	barY := h - 22
	if barY < 4 {
		barY = 4
	}
	span := trackWidth - barWidth
	if span < 1 {
		span = 1
	}
	step := int((g.frameIndex * 14) % uint64(span))
	newBarX := barMargin + step

	// 1. Restore previous dirty bar region from basePixels.
	if g.prevBarX >= 0 && g.prevBarWidth > 0 {
		rx := clampInt(g.prevBarX, 0, w-1)
		rw := g.prevBarWidth
		if rx+rw > w {
			rw = w - rx
		}
		yEnd := barY + barHeight
		if yEnd > h {
			yEnd = h
		}
		for row := barY; row < yEnd; row++ {
			off := row*stride + rx*4
			copy(g.workPixels[off:off+rw*4], g.basePixels[off:off+rw*4])
		}
		if !full && rw > 0 && yEnd > barY {
			rects[n] = displaycore.DisplayRect{X: rx, Y: barY, Width: rw, Height: yEnd - barY}
			n++
		}
	}

	// 2. Paint animated Studio Mint progress bar.
	fillRect(g.workPixels, stride, w, h, newBarX, barY, barWidth, barHeight, colorReticle)
	if !full {
		x0 := clampInt(newBarX, 0, w)
		y0 := clampInt(barY, 0, h)
		x1 := clampInt(newBarX+barWidth, 0, w)
		y1 := clampInt(barY+barHeight, 0, h)
		if x1 > x0 && y1 > y0 {
			rects[n] = displaycore.DisplayRect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
			n++
		}
	}

	// 3. Pulse live status dot (10x10 at top-left (20, 20)).
	dotMint := (g.frameIndex/15)%2 != 0
	dot := colorLiveGreen
	if dotMint {
		dot = colorReticle
	}
	fillRect(g.workPixels, stride, w, h, 20, 20, 10, 10, dot)
	if !full && dotMint != g.lastDotMint {
		x0 := clampInt(20, 0, w)
		y0 := clampInt(20, 0, h)
		x1 := clampInt(30, 0, w)
		y1 := clampInt(30, 0, h)
		if x1 > x0 && y1 > y0 {
			rects[n] = displaycore.DisplayRect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
			n++
		}
	}

	g.lastDotMint = dotMint
	g.prevBarX = newBarX
	g.prevBarWidth = barWidth
	g.frameIndex++
	return rects, n, full
}

func paintStudioBackdrop(pix []byte, width, height, stride int, windows []displaycore.DisplayRect) {
	// 1. Fill matte stage background via first-row copy.
	for x := 0; x < width; x++ {
		off := x * 4
		pix[off] = colorBG[0]
		pix[off+1] = colorBG[1]
		pix[off+2] = colorBG[2]
		pix[off+3] = colorBG[3]
	}
	row0 := pix[:width*4]
	for y := 1; y < height; y++ {
		copy(pix[y*stride:y*stride+width*4], row0)
	}

	// 2. Subtle 64px architectural grid.
	for y := 0; y < height; y += 64 {
		base := y * stride
		for x := 0; x < width; x++ {
			off := base + x*4
			pix[off] = colorGrid[0]
			pix[off+1] = colorGrid[1]
			pix[off+2] = colorGrid[2]
			pix[off+3] = colorGrid[3]
		}
	}
	for x := 0; x < width; x += 64 {
		for y := 0; y < height; y++ {
			off := y*stride + x*4
			pix[off] = colorGrid[0]
			pix[off+1] = colorGrid[1]
			pix[off+2] = colorGrid[2]
			pix[off+3] = colorGrid[3]
		}
	}

	// 3. Outer border + 28px Studio Mint corner reticles.
	fillRect(pix, stride, width, height, 0, 0, width, 2, colorBorder)
	fillRect(pix, stride, width, height, 0, height-2, width, 2, colorBorder)
	fillRect(pix, stride, width, height, 0, 0, 2, height, colorBorder)
	fillRect(pix, stride, width, height, width-2, 0, 2, height, colorBorder)

	const reticleLen = 28
	const inset = 12
	fillRect(pix, stride, width, height, inset, inset, reticleLen, 2, colorReticle)
	fillRect(pix, stride, width, height, inset, inset, 2, reticleLen, colorReticle)
	fillRect(pix, stride, width, height, width-inset-reticleLen, inset, reticleLen, 2, colorReticle)
	fillRect(pix, stride, width, height, width-inset-2, inset, 2, reticleLen, colorReticle)
	fillRect(pix, stride, width, height, inset, height-inset-2, reticleLen, 2, colorReticle)
	fillRect(pix, stride, width, height, inset, height-inset-reticleLen, 2, reticleLen, colorReticle)
	fillRect(pix, stride, width, height, width-inset-reticleLen, height-inset-2, reticleLen, 2, colorReticle)
	fillRect(pix, stride, width, height, width-inset-2, height-inset-reticleLen, 2, reticleLen, colorReticle)

	// 4. Center crosshair watermark.
	cx, cy := width/2, height/2
	fillRect(pix, stride, width, height, cx-64, cy-1, 128, 2, colorBorder)
	fillRect(pix, stride, width, height, cx-1, cy-64, 2, 128, colorBorder)
	fillRect(pix, stride, width, height, cx-5, cy-5, 10, 10, colorReticle)

	// 5. Simulated application window cards with 28px title bar & traffic lights.
	for _, win := range windows {
		fillRect(pix, stride, width, height, win.X, win.Y, win.Width, win.Height, colorWinBody)
		tbH := win.Height
		if tbH > 28 {
			tbH = 28
		}
		fillRect(pix, stride, width, height, win.X, win.Y, win.Width, tbH, colorTitleBar)
		fillRect(pix, stride, width, height, win.X, win.Y, win.Width, 2, colorReticle)
		fillRect(pix, stride, width, height, win.X+12, win.Y+10, 8, 8, colorTrafficRed)
		fillRect(pix, stride, width, height, win.X+26, win.Y+10, 8, 8, colorTrafficYlw)
		fillRect(pix, stride, width, height, win.X+40, win.Y+10, 8, 8, colorLiveGreen)
	}
}

func fillRect(pix []byte, stride, width, height, x, y, rw, rh int, c [4]byte) {
	x0 := clampInt(x, 0, width)
	y0 := clampInt(y, 0, height)
	x1 := clampInt(x+rw, 0, width)
	y1 := clampInt(y+rh, 0, height)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	for row := y0; row < y1; row++ {
		base := row * stride
		for col := x0; col < x1; col++ {
			off := base + col*4
			pix[off] = c[0]
			pix[off+1] = c[1]
			pix[off+2] = c[2]
			pix[off+3] = c[3]
		}
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
