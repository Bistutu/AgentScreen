package mcp

import (
	"encoding/binary"
	"fmt"
	"image"
	_ "image/png"
	"os"

	"github.com/Bistutu/AgentScreen/platforms/internal/protocol"
)

// DiffResult summarizes an exact pixel-by-pixel RGB comparison between two PNGs (never perceptual dHash).
type DiffResult struct {
	Before         string         `json:"before"`
	After          string         `json:"after"`
	Width          int            `json:"width"`
	Height         int            `json:"height"`
	Changed        bool           `json:"changed"`
	ChangedPixels  int            `json:"changedPixels"`
	TotalPixels    int            `json:"totalPixels"`
	ChangedPercent float64        `json:"changedPercent"`
	MinChangedPct  float64        `json:"minChangedPercent"`
	BoundingBox    *protocol.Rect `json:"boundingBox,omitempty"`
}

// ComparePNGs decodes beforePath and afterPath and computes exact pixel diffs and tight bounding box.
func ComparePNGs(beforePath, afterPath string, minChangedPct float64) (DiffResult, error) {
	a, err := decodeImage(beforePath)
	if err != nil {
		return DiffResult{}, fmt.Errorf("decode before PNG: %w", err)
	}
	b, err := decodeImage(afterPath)
	if err != nil {
		return DiffResult{}, fmt.Errorf("decode after PNG: %w", err)
	}
	ab, bb := a.Bounds(), b.Bounds()
	if ab.Dx() != bb.Dx() || ab.Dy() != bb.Dy() {
		return DiffResult{}, fmt.Errorf("image dimensions differ: %dx%d vs %dx%d", ab.Dx(), ab.Dy(), bb.Dx(), bb.Dy())
	}
	w, h := ab.Dx(), ab.Dy()
	total := w * h
	if total == 0 {
		return DiffResult{Before: beforePath, After: afterPath, MinChangedPct: minChangedPct}, nil
	}

	changedPx, rect := diffExactPixels(a, b, w, h)
	pct := 100.0 * float64(changedPx) / float64(total)
	changed := changedPx > 0 && pct >= minChangedPct
	if minChangedPct == 0 {
		changed = changedPx > 0
	}
	var bbox *protocol.Rect
	if !rect.Empty() {
		bbox = &protocol.Rect{X: rect.Min.X, Y: rect.Min.Y, Width: rect.Dx(), Height: rect.Dy()}
	}
	return DiffResult{
		Before:         beforePath,
		After:          afterPath,
		Width:          w,
		Height:         h,
		Changed:        changed,
		ChangedPixels:  changedPx,
		TotalPixels:    total,
		ChangedPercent: pct,
		MinChangedPct:  minChangedPct,
		BoundingBox:    bbox,
	}, nil
}

func decodeImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return img, err
}

func diffExactPixels(a, b image.Image, w, h int) (int, image.Rectangle) {
	if ra, ok := a.(*image.RGBA); ok {
		if rb, ok := b.(*image.RGBA); ok {
			return diffTightBuffer(ra.Pix, ra.Stride, rb.Pix, rb.Stride, w, h)
		}
	}
	if na, ok := a.(*image.NRGBA); ok {
		if nb, ok := b.(*image.NRGBA); ok {
			return diffTightBuffer(na.Pix, na.Stride, nb.Pix, nb.Stride, w, h)
		}
	}
	minX, minY, maxX, maxY := w, h, -1, -1
	changed := 0
	ab, bb := a.Bounds(), b.Bounds()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r1, g1, b1, a1 := a.At(ab.Min.X+x, ab.Min.Y+y).RGBA()
			r2, g2, b2, a2 := b.At(bb.Min.X+x, bb.Min.Y+y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				changed++
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX {
		return 0, image.Rectangle{}
	}
	return changed, image.Rect(minX, minY, maxX+1, maxY+1)
}

func diffTightBuffer(pixA []byte, strideA int, pixB []byte, strideB int, w, h int) (int, image.Rectangle) {
	minX, minY, maxX, maxY := w, h, -1, -1
	changed := 0
	rowBytes := w * 4
	for y := 0; y < h; y++ {
		rowA := pixA[y*strideA : y*strideA+rowBytes]
		rowB := pixB[y*strideB : y*strideB+rowBytes]
		x := 0
		for ; x+1 < w; x += 2 {
			i := x * 4
			av := binary.LittleEndian.Uint64(rowA[i : i+8])
			bv := binary.LittleEndian.Uint64(rowB[i : i+8])
			if av == bv {
				continue
			}
			if uint32(av) != uint32(bv) {
				changed++
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
			if uint32(av>>32) != uint32(bv>>32) {
				changed++
				x2 := x + 1
				if x2 < minX {
					minX = x2
				}
				if x2 > maxX {
					maxX = x2
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
		if x < w {
			i := x * 4
			if binary.LittleEndian.Uint32(rowA[i:i+4]) != binary.LittleEndian.Uint32(rowB[i:i+4]) {
				changed++
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX {
		return 0, image.Rectangle{}
	}
	return changed, image.Rect(minX, minY, maxX+1, maxY+1)
}
