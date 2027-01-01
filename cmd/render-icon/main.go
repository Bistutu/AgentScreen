package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

const iconSide = 1024

type colorRGBA struct {
	r, g, b, a float64
}

type gradStop struct {
	pos   float64
	color colorRGBA
}

type rect struct {
	x, y, w, h float64
}

func (rc rect) minX() float64 { return rc.x }
func (rc rect) minY() float64 { return rc.y }
func (rc rect) maxX() float64 { return rc.x + rc.w }
func (rc rect) maxY() float64 { return rc.y + rc.h }
func (rc rect) midX() float64 { return rc.x + rc.w*0.5 }
func (rc rect) midY() float64 { return rc.y + rc.h*0.5 }
func (rc rect) inset(d float64) rect {
	return rect{x: rc.x + d, y: rc.y + d, w: rc.w - 2*d, h: rc.h - 2*d}
}

func rgba(r, g, b, a float64) colorRGBA {
	return colorRGBA{r: r, g: g, b: b, a: a}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func smoothCoverage(dist float64) float64 {
	// 1px analytical anti-aliasing around SDF boundary.
	return clamp01(0.5 - dist)
}

func sdRoundedBox(px, py float64, rc rect, radius float64) float64 {
	hw := rc.w * 0.5
	hh := rc.h * 0.5
	dx := math.Abs(px-rc.midX()) - (hw - radius)
	dy := math.Abs(py-rc.midY()) - (hh - radius)
	ox := math.Max(dx, 0)
	oy := math.Max(dy, 0)
	outside := math.Hypot(ox, oy)
	inside := math.Min(math.Max(dx, dy), 0)
	return outside + inside - radius
}

func sdCircle(px, py, cx, cy, r float64) float64 {
	return math.Hypot(px-cx, py-cy) - r
}

func sampleStops(t float64, stops []gradStop) colorRGBA {
	t = clamp01(t)
	if len(stops) == 0 {
		return colorRGBA{}
	}
	if t <= stops[0].pos {
		return stops[0].color
	}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i].pos {
			span := stops[i].pos - stops[i-1].pos
			if span <= 0 {
				return stops[i].color
			}
			u := (t - stops[i-1].pos) / span
			a, b := stops[i-1].color, stops[i].color
			return colorRGBA{
				r: a.r + (b.r-a.r)*u,
				g: a.g + (b.g-a.g)*u,
				b: a.b + (b.b-a.b)*u,
				a: a.a + (b.a-a.a)*u,
			}
		}
	}
	return stops[len(stops)-1].color
}

func linearGradient(px, py, x0, y0, x1, y1 float64, stops []gradStop) colorRGBA {
	vx, vy := x1-x0, y1-y0
	denom := vx*vx + vy*vy
	if denom == 0 {
		return sampleStops(0, stops)
	}
	t := ((px-x0)*vx + (py-y0)*vy) / denom
	return sampleStops(t, stops)
}

func radialGradient(px, py, x0, y0, r0, x1, y1, r1 float64, stops []gradStop) colorRGBA {
	// Fast exact path for concentric radial gradients.
	if x0 == x1 && y0 == y1 {
		d := math.Hypot(px-x0, py-y0)
		return sampleStops((d-r0)/(r1-r0), stops)
	}
	// General two-circle radial gradient matching CoreGraphics drawRadialGradient.
	dx := x1 - x0
	dy := y1 - y0
	dr := r1 - r0
	fx := px - x0
	fy := py - y0
	a := dx*dx + dy*dy - dr*dr
	b := -2.0 * (fx*dx + fy*dy + r0*dr)
	c := fx*fx + fy*fy - r0*r0
	var t float64
	if math.Abs(a) < 1e-9 {
		if math.Abs(b) < 1e-9 {
			return colorRGBA{}
		}
		t = -c / b
	} else {
		disc := b*b - 4*a*c
		if disc < 0 {
			return colorRGBA{}
		}
		sd := math.Sqrt(disc)
		t1 := (-b + sd) / (2 * a)
		t2 := (-b - sd) / (2 * a)
		if r0+t1*dr >= 0 && t1 >= t2 {
			t = t1
		} else if r0+t2*dr >= 0 {
			t = t2
		} else {
			return colorRGBA{}
		}
	}
	if t < 0 || t > 1 {
		return colorRGBA{}
	}
	return sampleStops(t, stops)
}

// premulPixel stores premultiplied linear-ish sRGB channel values in [0,1].
type premulPixel struct {
	r, g, b, a float64
}

func (dst *premulPixel) over(src colorRGBA, mask float64) {
	a := src.a * clamp01(mask)
	if a <= 0 {
		return
	}
	inv := 1.0 - a
	dst.r = src.r*a + dst.r*inv
	dst.g = src.g*a + dst.g*inv
	dst.b = src.b*a + dst.b*inv
	dst.a = a + dst.a*inv
}

// shadowMask returns a smooth Gaussian-like shadow factor using erfc on the SDF distance.
func shadowMask(dist, blur float64) float64 {
	sigma := blur * 0.5
	if sigma <= 0 {
		return smoothCoverage(dist)
	}
	return 0.5 * math.Erfc(dist/(sigma*math.Sqrt2))
}

func renderIcon(side int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	scale := float64(side) / float64(iconSide)

	iconRect := rect{x: 100, y: 100, w: 824, h: 824}
	const iconRadius = 186.0
	rearRect := rect{x: 204, y: 438, w: 454, h: 306}
	const rearRadius = 42.0
	frontOuter := rect{x: 356, y: 278, w: 472, h: 320}
	const frontRadius = 44.0
	screenRect := frontOuter.inset(14)
	const screenRadius = 30.0
	frontStand := rect{x: 526, y: 232, w: 132, h: 15}
	const standRadius = 7.5
	rimRect := iconRect.inset(3)
	const rimRadius = 183.0

	bgStops := []gradStop{
		{0.00, rgba(0.145, 0.165, 0.212, 1.0)},
		{0.55, rgba(0.086, 0.096, 0.122, 1.0)},
		{1.00, rgba(0.055, 0.062, 0.082, 1.0)},
	}
	ambientStops := []gradStop{
		{0.00, rgba(0.24, 0.49, 0.96, 0.26)},
		{0.48, rgba(0.18, 0.42, 0.92, 0.08)},
		{1.00, rgba(0.18, 0.42, 0.92, 0.00)},
	}
	rearStops := []gradStop{
		{0.00, rgba(1, 1, 1, 0.13)},
		{1.00, rgba(1, 1, 1, 0.03)},
	}
	bezelStops := []gradStop{
		{0.00, rgba(0.970, 0.980, 0.996, 1.0)},
		{1.00, rgba(0.790, 0.830, 0.895, 1.0)},
	}
	screenStops := []gradStop{
		{0.00, rgba(0.320, 0.576, 1.000, 1.0)},
		{0.54, rgba(0.157, 0.396, 0.914, 1.0)},
		{1.00, rgba(0.094, 0.247, 0.698, 1.0)},
	}
	softboxStops := []gradStop{
		{0.00, rgba(1, 1, 1, 0.22)},
		{0.45, rgba(1, 1, 1, 0.06)},
		{1.00, rgba(1, 1, 1, 0.00)},
	}
	pipGlowStops := []gradStop{
		{0.00, rgba(0.204, 0.827, 0.600, 0.55)},
		{0.45, rgba(0.204, 0.827, 0.600, 0.12)},
		{1.00, rgba(0.204, 0.827, 0.600, 0.00)},
	}
	rimStops := []gradStop{
		{0.00, rgba(1, 1, 1, 0.24)},
		{0.45, rgba(1, 1, 1, 0.06)},
		{1.00, rgba(0, 0, 0, 0.25)},
	}

	pipCX := screenRect.maxX() - 38
	pipCY := screenRect.maxY() - 36
	pipSpecCX := pipCX - 5.5 + 3.25
	pipSpecCY := pipCY + 1.5 + 3.25

	for iy := 0; iy < side; iy++ {
		// Flip Y to match CoreGraphics bottom-left origin coordinates.
		py := float64(iconSide) - (float64(iy)+0.5)/scale
		for ix := 0; ix < side; ix++ {
			px := (float64(ix) + 0.5) / scale
			var out premulPixel

			// 1. Base squircle ambient shadow (offset 0, -18; blur 34).
			dIconShadow := sdRoundedBox(px, py+18, iconRect, iconRadius)
			out.over(rgba(0, 0, 0, 0.34), shadowMask(dIconShadow, 34))

			// Squircle interior mask.
			dIcon := sdRoundedBox(px, py, iconRect, iconRadius)
			iconMask := smoothCoverage(dIcon)
			if iconMask > 0 {
				var inner premulPixel

				// Satin anodized graphite-obsidian gradient.
				inner.over(linearGradient(px, py, iconRect.minX(), iconRect.maxY(), iconRect.maxX(), iconRect.minY(), bgStops), 1)

				// Subtle radial cobalt studio glow.
				inner.over(radialGradient(px, py, 615, 415, 0, 600, 430, 430, ambientStops), 1)

				// Precision architectural grid lines (stride 64 from 180..844, line width 2).
				gridCov := 0.0
				for step := 180.0; step <= 844.0; step += 64.0 {
					dv := math.Abs(px-step) - 1.0
					dh := math.Abs(py-step) - 1.0
					gridCov = math.Max(gridCov, math.Max(smoothCoverage(dv), smoothCoverage(dh)))
				}
				if gridCov > 0 {
					inner.over(rgba(1, 1, 1, 0.032), gridCov)
				}

				// 2. Rear display plane (frosted translucent slate glass).
				dRear := sdRoundedBox(px, py, rearRect, rearRadius)
				rearMask := smoothCoverage(dRear)
				if rearMask > 0 {
					inner.over(rgba(1, 1, 1, 0.075), rearMask)
					inner.over(linearGradient(px, py, rearRect.minX(), rearRect.maxY(), rearRect.maxX(), rearRect.minY(), rearStops), rearMask)
				}
				rearStrokeMask := smoothCoverage(math.Abs(dRear) - 4.5)
				if rearStrokeMask > 0 {
					inner.over(rgba(1, 1, 1, 0.28), rearStrokeMask)
				}

				// 3. Front display plane shadow (offset -10, -24; blur 48).
				dFrontShadow := sdRoundedBox(px+10, py+24, frontOuter, frontRadius)
				inner.over(rgba(0, 0, 0, 0.58), shadowMask(dFrontShadow, 48))

				// Front brushed aluminum bezel.
				dFront := sdRoundedBox(px, py, frontOuter, frontRadius)
				frontMask := smoothCoverage(dFront)
				if frontMask > 0 {
					inner.over(linearGradient(px, py, frontOuter.minX(), frontOuter.maxY(), frontOuter.maxX(), frontOuter.minY(), bezelStops), frontMask)
				}

				// Inner Optical Cobalt Screen.
				dScreen := sdRoundedBox(px, py, screenRect, screenRadius)
				screenMask := smoothCoverage(dScreen)
				if screenMask > 0 {
					var scr premulPixel
					scr.over(linearGradient(px, py, screenRect.minX(), screenRect.maxY(), screenRect.maxX(), screenRect.minY(), screenStops), 1)
					scr.over(radialGradient(px, py, screenRect.minX()+64, screenRect.maxY()-36, 0, screenRect.minX()+120, screenRect.maxY()-80, 310, softboxStops), 1)

					// Screen inner stroke (lineWidth 4 clipped inside screen).
					if sm := smoothCoverage(math.Abs(dScreen) - 2.0); sm > 0 {
						scr.over(rgba(0.04, 0.10, 0.30, 0.42), sm)
					}

					// Live hardware LED pip + ambient glow + specular highlight.
					scr.over(radialGradient(px, py, pipCX, pipCY, 0, pipCX, pipCY, 32, pipGlowStops), 1)
					if pm := smoothCoverage(sdCircle(px, py, pipCX, pipCY, 11.5)); pm > 0 {
						scr.over(rgba(0.22, 0.86, 0.63, 1.0), pm)
					}
					if spm := smoothCoverage(sdCircle(px, py, pipSpecCX, pipSpecCY, 3.25)); spm > 0 {
						scr.over(rgba(1, 1, 1, 0.55), spm)
					}

					if scr.a > 0 {
						inner.over(rgba(scr.r/scr.a, scr.g/scr.a, scr.b/scr.a, scr.a), screenMask)
					}
				}

				// Minimalist anodized stand bar beneath front display.
				dStandShadow := sdRoundedBox(px, py+4, frontStand, standRadius)
				inner.over(rgba(0, 0, 0, 0.45), shadowMask(dStandShadow, 10))
				dStand := sdRoundedBox(px, py, frontStand, standRadius)
				if stm := smoothCoverage(dStand); stm > 0 {
					inner.over(rgba(0.86, 0.90, 0.96, 0.76), stm)
				}

				// 4. Outer Squircle Specular Rim Light (lineWidth 6 on rimRect).
				dRim := sdRoundedBox(px, py, rimRect, rimRadius)
				if rm := smoothCoverage(math.Abs(dRim) - 3.0); rm > 0 {
					inner.over(linearGradient(px, py, iconRect.midX(), iconRect.maxY(), iconRect.midX(), iconRect.minY(), rimStops), rm)
				}

				if inner.a > 0 {
					out.over(rgba(inner.r/inner.a, inner.g/inner.a, inner.b/inner.a, inner.a), iconMask)
				}
			}

			off := img.PixOffset(ix, iy)
			if out.a <= 0 {
				img.Pix[off+0] = 0
				img.Pix[off+1] = 0
				img.Pix[off+2] = 0
				img.Pix[off+3] = 0
				continue
			}
			img.Pix[off+0] = uint8(math.Round(clamp01(out.r/out.a) * 255))
			img.Pix[off+1] = uint8(math.Round(clamp01(out.g/out.a) * 255))
			img.Pix[off+2] = uint8(math.Round(clamp01(out.b/out.a) * 255))
			img.Pix[off+3] = uint8(math.Round(clamp01(out.a) * 255))
		}
	}
	return img
}

// downsampleHalf reduces an image by 2x using premultiplied alpha box filtering.
func downsampleHalf(src *image.NRGBA) *image.NRGBA {
	w := src.Bounds().Dx() / 2
	h := src.Bounds().Dy() / 2
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var rSum, gSum, bSum, aSum float64
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					off := src.PixOffset(x*2+dx, y*2+dy)
					a := float64(src.Pix[off+3]) / 255.0
					rSum += (float64(src.Pix[off+0]) / 255.0) * a
					gSum += (float64(src.Pix[off+1]) / 255.0) * a
					bSum += (float64(src.Pix[off+2]) / 255.0) * a
					aSum += a
				}
			}
			aAvg := aSum * 0.25
			doff := dst.PixOffset(x, y)
			if aAvg <= 0 {
				continue
			}
			dst.Pix[doff+0] = uint8(math.Round(clamp01((rSum*0.25)/aAvg) * 255))
			dst.Pix[doff+1] = uint8(math.Round(clamp01((gSum*0.25)/aAvg) * 255))
			dst.Pix[doff+2] = uint8(math.Round(clamp01((bSum*0.25)/aAvg) * 255))
			dst.Pix[doff+3] = uint8(math.Round(clamp01(aAvg) * 255))
		}
	}
	return dst
}

type icnsEntry struct {
	size int
	kind string
}

var icnsEntries = []icnsEntry{
	{16, "icp4"},
	{32, "icp5"},
	{64, "icp6"},
	{128, "ic07"},
	{256, "ic08"},
	{512, "ic09"},
	{1024, "ic10"},
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildICNS(master *image.NRGBA) ([]byte, error) {
	mipmaps := make(map[int]*image.NRGBA, len(icnsEntries))
	mipmaps[1024] = master
	cur := master
	for sz := 512; sz >= 16; sz /= 2 {
		cur = downsampleHalf(cur)
		mipmaps[sz] = cur
	}

	var body bytes.Buffer
	for _, entry := range icnsEntries {
		pngBytes, err := encodePNG(mipmaps[entry.size])
		if err != nil {
			return nil, fmt.Errorf("encode %dx%d PNG: %w", entry.size, entry.size, err)
		}
		body.WriteString(entry.kind)
		if err := binary.Write(&body, binary.BigEndian, uint32(len(pngBytes)+8)); err != nil {
			return nil, err
		}
		body.Write(pngBytes)
	}

	var out bytes.Buffer
	out.WriteString("icns")
	if err := binary.Write(&out, binary.BigEndian, uint32(body.Len()+8)); err != nil {
		return nil, err
	}
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func writeFileAtomically(path string, data []byte) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".icon-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, abs)
}

func main() {
	pngOut := flag.String("png", "assets/icon.png", "Output path for 1024x1024 PNG icon")
	icnsOut := flag.String("icns", "assets/AgentScreen.icns", "Output path for multi-resolution macOS .icns icon")
	flag.Parse()

	master := renderIcon(iconSide)
	pngBytes, err := encodePNG(master)
	if err != nil {
		fmt.Fprintf(os.Stderr, "render-icon: %v\n", err)
		os.Exit(1)
	}
	icnsBytes, err := buildICNS(master)
	if err != nil {
		fmt.Fprintf(os.Stderr, "render-icon: %v\n", err)
		os.Exit(1)
	}
	if err := writeFileAtomically(*pngOut, pngBytes); err != nil {
		fmt.Fprintf(os.Stderr, "render-icon: write png: %v\n", err)
		os.Exit(1)
	}
	if err := writeFileAtomically(*icnsOut, icnsBytes); err != nil {
		fmt.Fprintf(os.Stderr, "render-icon: write icns: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s (%d bytes) and %s (%d bytes)\n", *pngOut, len(pngBytes), *icnsOut, len(icnsBytes))
}
