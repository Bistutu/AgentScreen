package macos

import (
	"math"
	"sort"
	"strings"
)

// Rect is a pure-Go integer rectangle mirroring displaycore.DisplayRect / geometry.DisplayRect
// so pure logic helpers can be unit-tested without circular imports or macOS APIs.
type Rect struct {
	X      int
	Y      int
	Width  int
	Height int
}

// effectiveHiDPI computes whether HiDPI backing mode is actually enabled
// for the requested logical dimensions (capped at 7680x4320 backing pixels).
func computeEffectiveHiDPI(width, height int, hiDPI bool) bool {
	return hiDPI && width*2 <= 7680 && height*2 <= 4320
}

// appKitVisibleToCG converts an AppKit NSScreen.visibleFrame (bottom-left origin)
// to a CoreGraphics top-left display-relative visible rectangle.
func appKitVisibleToCG(cgDisplayRect Rect, screenMinX, screenMaxY, visibleMinX, visibleMaxY, visibleW, visibleH float64) Rect {
	return Rect{
		X:      cgDisplayRect.X + int(math.Round(visibleMinX-screenMinX)),
		Y:      cgDisplayRect.Y + int(math.Round(screenMaxY-visibleMaxY)),
		Width:  int(visibleW),
		Height: int(visibleH),
	}
}

// cgWindowCandidate represents a layer-0 CoreGraphics window entry for matching.
type cgWindowCandidate struct {
	ordinal      int
	windowNumber int
	hasNumber    bool
	title        string
	minX         float64
	minY         float64
	width        float64
	height       float64
	bounds       Rect
}

// axWindowCandidate represents a non-minimized Accessibility window entry for matching.
type axWindowCandidate struct {
	index   int
	title   string
	hasRect bool
	minX    float64
	minY    float64
	width   float64
	height  float64
}

type windowMatchPair struct {
	cg cgWindowCandidate
	ax *axWindowCandidate
}

// matchCGAndAXWindows executes the exact 3-pass CG <-> AX matching algorithm from WindowInventory.swift:
// Pass 1: Frame geometry match within 6pt tolerance on all 4 edges (preferring matching title when frames overlap).
// Pass 2: Exact title fallback for remaining unmatched windows.
// Pass 3: Single-remaining-window fallback when exactly 1 CG and 1 AX window remain unmatched.
func matchCGAndAXWindows(cgCandidates []cgWindowCandidate, axCandidates []axWindowCandidate) []windowMatchPair {
	out := make([]windowMatchPair, len(cgCandidates))
	for i, cg := range cgCandidates {
		out[i].cg = cg
	}
	if len(axCandidates) == 0 || len(cgCandidates) == 0 {
		return out
	}

	usedAX := make(map[int]bool, len(axCandidates))
	matched := make([]bool, len(cgCandidates))

	// Pass 1: Geometry match within 6pt tolerance on minX, minY, width, height.
	for i, cg := range cgCandidates {
		var bestIdx = -1
		bestScore := math.MaxFloat64
		for j := range axCandidates {
			ax := &axCandidates[j]
			if usedAX[ax.index] || !ax.hasRect {
				continue
			}
			dx := math.Abs(cg.minX - ax.minX)
			dy := math.Abs(cg.minY - ax.minY)
			dw := math.Abs(cg.width - ax.width)
			dh := math.Abs(cg.height - ax.height)
			if dx > 6 || dy > 6 || dw > 6 || dh > 6 {
				continue
			}
			score := dx + dy + dw + dh
			if cg.title != "" && ax.title != "" && cg.title == ax.title {
				score -= 100
			}
			if score < bestScore {
				bestScore = score
				bestIdx = j
			}
		}
		if bestIdx >= 0 {
			ax := axCandidates[bestIdx]
			out[i].ax = &ax
			usedAX[ax.index] = true
			matched[i] = true
		}
	}

	// Pass 2: Exact title fallback for remaining unmatched windows.
	for i, cg := range cgCandidates {
		if matched[i] || cg.title == "" {
			continue
		}
		for j := range axCandidates {
			ax := &axCandidates[j]
			if !usedAX[ax.index] && ax.title == cg.title {
				copyAX := *ax
				out[i].ax = &copyAX
				usedAX[ax.index] = true
				matched[i] = true
				break
			}
		}
	}

	// Pass 3: Single-remaining-window fallback.
	unmatchedCG := -1
	unmatchedCGCount := 0
	for i := range cgCandidates {
		if !matched[i] {
			unmatchedCG = i
			unmatchedCGCount++
		}
	}
	unmatchedAX := -1
	unmatchedAXCount := 0
	for j := range axCandidates {
		if !usedAX[axCandidates[j].index] {
			unmatchedAX = j
			unmatchedAXCount++
		}
	}
	if unmatchedCGCount == 1 && unmatchedAXCount == 1 {
		copyAX := axCandidates[unmatchedAX]
		out[unmatchedCG].ax = &copyAX
	}

	return out
}

// bgraToRGBA converts a stride-padded BGRA byte slice (32bpp little-endian) into a tightly
// packed RGBA slice of length width*height*4. If dst has the exact required capacity it is reused.
func bgraToRGBA(dst, src []byte, width, height, bytesPerRow int) []byte {
	need := width * height * 4
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	if width <= 0 || height <= 0 {
		return dst
	}
	rowBytes := width * 4
	for y := 0; y < height; y++ {
		sOff := y * bytesPerRow
		dOff := y * rowBytes
		if sOff+rowBytes > len(src) {
			break
		}
		for x := 0; x < rowBytes; x += 4 {
			dst[dOff+x+0] = src[sOff+x+2] // R <- B..R
			dst[dOff+x+1] = src[sOff+x+1] // G
			dst[dOff+x+2] = src[sOff+x+0] // B <- B
			dst[dOff+x+3] = src[sOff+x+3] // A
		}
	}
	return dst
}

// nonUniformPixels reports whether an RGBA buffer contains more than one distinct pixel color.
// Empty buffers return false.
func nonUniformPixels(rgba []byte) bool {
	if len(rgba) < 8 {
		return false
	}
	r0, g0, b0, a0 := rgba[0], rgba[1], rgba[2], rgba[3]
	for i := 4; i+3 < len(rgba); i += 4 {
		if rgba[i] != r0 || rgba[i+1] != g0 || rgba[i+2] != b0 || rgba[i+3] != a0 {
			return true
		}
	}
	return false
}

// sortMovableWindowsKey matches Swift's case-insensitive appName, title, pid, id sort order.
type windowSortEntry struct {
	appName string
	title   string
	pid     int32
	id      string
}

func sortWindowIndices(entries []windowSortEntry) []int {
	idx := make([]int, len(entries))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(i, j int) bool {
		a, b := entries[idx[i]], entries[idx[j]]
		al, bl := strings.ToLower(a.appName), strings.ToLower(b.appName)
		if al != bl {
			return al < bl
		}
		tl, tr := strings.ToLower(a.title), strings.ToLower(b.title)
		if tl != tr {
			return tl < tr
		}
		if a.pid != b.pid {
			return a.pid < b.pid
		}
		return a.id < b.id
	})
	return idx
}

// rectContainsWithTolerance reports whether inner lies within outer expanded by tol on all sides.
func rectContainsWithTolerance(outer Rect, innerX, innerY, innerW, innerH, tol float64) bool {
	minX := float64(outer.X) - tol
	minY := float64(outer.Y) - tol
	maxX := float64(outer.X+outer.Width) + tol
	maxY := float64(outer.Y+outer.Height) + tol
	return innerX >= minX && innerY >= minY && innerX+innerW <= maxX && innerY+innerH <= maxY
}

// centeredOrigin computes the centered top-left origin for placing a window of (w, h) inside dest.
func centeredOrigin(dest Rect, w, h float64) (float64, float64) {
	return float64(dest.X) + (float64(dest.Width)-w)/2.0,
		float64(dest.Y) + (float64(dest.Height)-h)/2.0
}
