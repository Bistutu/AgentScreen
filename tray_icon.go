package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

const (
	trayIconSize = 36
	trayIconSS   = 8
)

// makeTemplateTrayIcon renders a crisp 36x36 (18x18pt @2x Retina) monochrome dual-display
// template PNG using 8x8 supersampled SDFs so macOS NSStatusItem tints it cleanly in
// both Light and Dark menu bars.
func makeTemplateTrayIcon() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, trayIconSize, trayIconSize))
	invSS := 1.0 / float64(trayIconSS)
	invTotal := 1.0 / float64(trayIconSS*trayIconSS)

	for py := 0; py < trayIconSize; py++ {
		for px := 0; px < trayIconSize; px++ {
			cov := 0.0
			for sy := 0; sy < trayIconSS; sy++ {
				y := float64(py) + (float64(sy)+0.5)*invSS
				for sx := 0; sx < trayIconSS; sx++ {
					x := float64(px) + (float64(sx)+0.5)*invSS
					if evalDualDisplayIconSDF(x, y) <= 0 {
						cov++
					}
				}
			}
			a := uint8(math.Round(255.0 * cov * invTotal))
			if a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{R: 0, G: 0, B: 0, A: a})
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// evalDualDisplayIconSDF returns the signed distance to a balanced dual-display glyph:
// a foreground hollow rounded display bezel with a minimal stand/base, paired with an
// offset secondary virtual display frame peeking cleanly behind it at upper-right.
func evalDualDisplayIconSDF(x, y float64) float64 {
	// Secondary (virtual) display bezel peeking at top-right.
	backOuter := sdRoundedBox(x, y, 22.0, 14.0, 10.5, 8.0, 2.8)
	backInner := sdRoundedBox(x, y, 22.0, 14.0, 8.0, 5.5, 1.3)
	backFrame := math.Max(backOuter, -backInner)

	// Cutout halo around the primary display so the overlap reads crisp at 18pt.
	frontCutout := sdRoundedBox(x, y, 14.5, 19.5, 12.6, 9.8, 3.6)
	backClipped := math.Max(backFrame, -frontCutout)

	// Primary display bezel.
	frontOuter := sdRoundedBox(x, y, 14.5, 19.5, 10.8, 8.0, 2.8)
	frontInner := sdRoundedBox(x, y, 14.5, 19.5, 8.2, 5.4, 1.2)
	frontFrame := math.Max(frontOuter, -frontInner)

	// Minimal centered stem & base under the primary display.
	stem := sdRoundedBox(x, y, 14.5, 29.0, 1.6, 1.7, 0.4)
	base := sdRoundedBox(x, y, 14.5, 31.0, 5.2, 1.05, 0.9)

	// Subtle center dot inside the secondary display indicating active virtual screen.
	dot := math.Hypot(x-26.2, y-11.2) - 1.45

	d := math.Min(backClipped, frontFrame)
	d = math.Min(d, stem)
	d = math.Min(d, base)
	d = math.Min(d, dot)
	return d
}

// sdRoundedBox evaluates the exact signed distance to an axis-aligned rounded rectangle.
func sdRoundedBox(x, y, cx, cy, hw, hh, r float64) float64 {
	qx := math.Abs(x-cx) - (hw - r)
	qy := math.Abs(y-cy) - (hh - r)
	ox := math.Max(qx, 0)
	oy := math.Max(qy, 0)
	outside := math.Hypot(ox, oy)
	inside := math.Min(math.Max(qx, qy), 0)
	return outside + inside - r
}
