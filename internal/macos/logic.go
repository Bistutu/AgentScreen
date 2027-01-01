package macos

import (
	"encoding/binary"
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
		Width:  int(math.Round(visibleW)),
		Height: int(math.Round(visibleH)),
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

// resolveMovableWindowID returns the Accessibility window index when matched,
// or -1 when unmatched so callers never confuse a CoreGraphics windowNumber with an AX index.
func resolveMovableWindowID(pair windowMatchPair) int {
	if pair.ax != nil {
		return pair.ax.index
	}
	return -1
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

const (
	swarGAMask64  = uint64(0xff00ff00ff00ff00)
	swarRMask64   = uint64(0x00ff000000ff0000)
	swarBMask64   = uint64(0x000000ff000000ff)
	swarAlpha64   = uint64(0xff000000ff000000)
	swarRGBMask64 = uint64(0x00ffffff00ffffff)
	swarGMask64   = uint64(0x0000ff000000ff00)
)

// bgraToRGBA converts a stride-padded BGRA byte slice (32bpp little-endian) into a tightly
// packed RGBA slice of length width*height*4 preserving alpha. Uses 4x-unrolled SWAR64
// (8 pixels / 32 bytes per iteration). If cap(dst) >= width*height*4, dst is reused.
func bgraToRGBA(dst, src []byte, width, height, bytesPerRow int) []byte {
	need := width * height * 4
	if width <= 0 || height <= 0 {
		return dst[:0]
	}
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	rowBytes := width * 4
	if bytesPerRow < rowBytes {
		return dst
	}
	for y := 0; y < height; y++ {
		sOff := y * bytesPerRow
		dOff := y * rowBytes
		if sOff+rowBytes > len(src) {
			break
		}
		srow := src[sOff : sOff+rowBytes]
		drow := dst[dOff : dOff+rowBytes]
		swizzleBGRARowSWAR64(drow, srow)
	}
	return dst
}

// swizzleBGRARowSWAR64 converts one tightly packed BGRA row to RGBA preserving alpha.
// Requires len(drow) >= len(srow) and len(srow)%4 == 0.
func swizzleBGRARowSWAR64(drow, srow []byte) {
	n := len(srow)
	i := 0
	for ; i+32 <= n; i += 32 {
		v0 := binary.LittleEndian.Uint64(srow[i : i+8])
		v1 := binary.LittleEndian.Uint64(srow[i+8 : i+16])
		v2 := binary.LittleEndian.Uint64(srow[i+16 : i+24])
		v3 := binary.LittleEndian.Uint64(srow[i+24 : i+32])
		binary.LittleEndian.PutUint64(drow[i:i+8], (v0&swarGAMask64)|((v0&swarRMask64)>>16)|((v0&swarBMask64)<<16))
		binary.LittleEndian.PutUint64(drow[i+8:i+16], (v1&swarGAMask64)|((v1&swarRMask64)>>16)|((v1&swarBMask64)<<16))
		binary.LittleEndian.PutUint64(drow[i+16:i+24], (v2&swarGAMask64)|((v2&swarRMask64)>>16)|((v2&swarBMask64)<<16))
		binary.LittleEndian.PutUint64(drow[i+24:i+32], (v3&swarGAMask64)|((v3&swarRMask64)>>16)|((v3&swarBMask64)<<16))
	}
	for ; i+8 <= n; i += 8 {
		v := binary.LittleEndian.Uint64(srow[i : i+8])
		binary.LittleEndian.PutUint64(drow[i:i+8], (v&swarGAMask64)|((v&swarRMask64)>>16)|((v&swarBMask64)<<16))
	}
	for ; i+4 <= n; i += 4 {
		v := binary.LittleEndian.Uint32(srow[i : i+4])
		drow[i] = byte(v >> 16)
		drow[i+1] = byte(v >> 8)
		drow[i+2] = byte(v)
		drow[i+3] = byte(v >> 24)
	}
}

// bgraToRGBAAndProbe converts stride-padded 32bpp BGRA into tightly packed RGBA in a single
// 4x-unrolled SWAR64 pass while simultaneously computing nonUniformPixels. When forceOpaque
// is true, output alpha is set to 0xff and uniformity checks ignore the source alpha byte.
func bgraToRGBAAndProbe(dst, src []byte, width, height, bytesPerRow int, forceOpaque bool) ([]byte, bool) {
	if width <= 0 || height <= 0 {
		return dst[:0], false
	}
	rowBytes := width * 4
	need := rowBytes * height
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	if bytesPerRow < rowBytes || len(src) < rowBytes {
		return dst, false
	}
	p0 := binary.LittleEndian.Uint32(src[0:4])
	if forceOpaque {
		p0 &= 0x00ffffff
	}
	p064 := uint64(p0) | (uint64(p0) << 32)
	var diff uint64

	for y := 0; y < height; y++ {
		sOff := y * bytesPerRow
		dOff := y * rowBytes
		if sOff+rowBytes > len(src) {
			break
		}
		srow := src[sOff : sOff+rowBytes]
		drow := dst[dOff : dOff+rowBytes]
		i := 0
		if forceOpaque {
			for ; i+32 <= rowBytes; i += 32 {
				v0 := binary.LittleEndian.Uint64(srow[i : i+8])
				v1 := binary.LittleEndian.Uint64(srow[i+8 : i+16])
				v2 := binary.LittleEndian.Uint64(srow[i+16 : i+24])
				v3 := binary.LittleEndian.Uint64(srow[i+24 : i+32])
				diff |= ((v0 & swarRGBMask64) ^ p064) | ((v1 & swarRGBMask64) ^ p064) |
					((v2 & swarRGBMask64) ^ p064) | ((v3 & swarRGBMask64) ^ p064)
				binary.LittleEndian.PutUint64(drow[i:i+8], (v0&swarGMask64)|((v0&swarRMask64)>>16)|((v0&swarBMask64)<<16)|swarAlpha64)
				binary.LittleEndian.PutUint64(drow[i+8:i+16], (v1&swarGMask64)|((v1&swarRMask64)>>16)|((v1&swarBMask64)<<16)|swarAlpha64)
				binary.LittleEndian.PutUint64(drow[i+16:i+24], (v2&swarGMask64)|((v2&swarRMask64)>>16)|((v2&swarBMask64)<<16)|swarAlpha64)
				binary.LittleEndian.PutUint64(drow[i+24:i+32], (v3&swarGMask64)|((v3&swarRMask64)>>16)|((v3&swarBMask64)<<16)|swarAlpha64)
			}
			for ; i+8 <= rowBytes; i += 8 {
				v := binary.LittleEndian.Uint64(srow[i : i+8])
				diff |= (v & swarRGBMask64) ^ p064
				binary.LittleEndian.PutUint64(drow[i:i+8], (v&swarGMask64)|((v&swarRMask64)>>16)|((v&swarBMask64)<<16)|swarAlpha64)
			}
			for ; i+4 <= rowBytes; i += 4 {
				v := binary.LittleEndian.Uint32(srow[i : i+4])
				diff |= uint64((v & 0x00ffffff) ^ p0)
				drow[i] = byte(v >> 16)
				drow[i+1] = byte(v >> 8)
				drow[i+2] = byte(v)
				drow[i+3] = 0xff
			}
		} else {
			for ; i+32 <= rowBytes; i += 32 {
				v0 := binary.LittleEndian.Uint64(srow[i : i+8])
				v1 := binary.LittleEndian.Uint64(srow[i+8 : i+16])
				v2 := binary.LittleEndian.Uint64(srow[i+16 : i+24])
				v3 := binary.LittleEndian.Uint64(srow[i+24 : i+32])
				diff |= (v0 ^ p064) | (v1 ^ p064) | (v2 ^ p064) | (v3 ^ p064)
				binary.LittleEndian.PutUint64(drow[i:i+8], (v0&swarGAMask64)|((v0&swarRMask64)>>16)|((v0&swarBMask64)<<16))
				binary.LittleEndian.PutUint64(drow[i+8:i+16], (v1&swarGAMask64)|((v1&swarRMask64)>>16)|((v1&swarBMask64)<<16))
				binary.LittleEndian.PutUint64(drow[i+16:i+24], (v2&swarGAMask64)|((v2&swarRMask64)>>16)|((v2&swarBMask64)<<16))
				binary.LittleEndian.PutUint64(drow[i+24:i+32], (v3&swarGAMask64)|((v3&swarRMask64)>>16)|((v3&swarBMask64)<<16))
			}
			for ; i+8 <= rowBytes; i += 8 {
				v := binary.LittleEndian.Uint64(srow[i : i+8])
				diff |= v ^ p064
				binary.LittleEndian.PutUint64(drow[i:i+8], (v&swarGAMask64)|((v&swarRMask64)>>16)|((v&swarBMask64)<<16))
			}
			for ; i+4 <= rowBytes; i += 4 {
				v := binary.LittleEndian.Uint32(srow[i : i+4])
				diff |= uint64(v ^ p0)
				drow[i] = byte(v >> 16)
				drow[i+1] = byte(v >> 8)
				drow[i+2] = byte(v)
				drow[i+3] = byte(v >> 24)
			}
		}
	}
	return dst, diff != 0
}

// copyRGBAAndProbe copies stride-padded 32bpp RGBA into tightly packed RGBA while computing
// nonUniformPixels in a single pass. When forceOpaque is true, output alpha is set to 0xff.
func copyRGBAAndProbe(dst, src []byte, width, height, bytesPerRow int, forceOpaque bool) ([]byte, bool) {
	if width <= 0 || height <= 0 {
		return dst[:0], false
	}
	rowBytes := width * 4
	need := rowBytes * height
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	if bytesPerRow < rowBytes || len(src) < rowBytes {
		return dst, false
	}
	p0 := binary.LittleEndian.Uint32(src[0:4])
	if forceOpaque {
		p0 &= 0x00ffffff
	}
	p064 := uint64(p0) | (uint64(p0) << 32)
	var diff uint64

	for y := 0; y < height; y++ {
		sOff := y * bytesPerRow
		dOff := y * rowBytes
		if sOff+rowBytes > len(src) {
			break
		}
		srow := src[sOff : sOff+rowBytes]
		drow := dst[dOff : dOff+rowBytes]
		if !forceOpaque {
			copy(drow, srow)
			if diff == 0 && nonUniformPixelsAgainst(drow, p0, p064) {
				diff = 1
			}
			continue
		}
		i := 0
		for ; i+32 <= rowBytes; i += 32 {
			v0 := binary.LittleEndian.Uint64(srow[i : i+8])
			v1 := binary.LittleEndian.Uint64(srow[i+8 : i+16])
			v2 := binary.LittleEndian.Uint64(srow[i+16 : i+24])
			v3 := binary.LittleEndian.Uint64(srow[i+24 : i+32])
			diff |= ((v0 & swarRGBMask64) ^ p064) | ((v1 & swarRGBMask64) ^ p064) |
				((v2 & swarRGBMask64) ^ p064) | ((v3 & swarRGBMask64) ^ p064)
			binary.LittleEndian.PutUint64(drow[i:i+8], v0|swarAlpha64)
			binary.LittleEndian.PutUint64(drow[i+8:i+16], v1|swarAlpha64)
			binary.LittleEndian.PutUint64(drow[i+16:i+24], v2|swarAlpha64)
			binary.LittleEndian.PutUint64(drow[i+24:i+32], v3|swarAlpha64)
		}
		for ; i+8 <= rowBytes; i += 8 {
			v := binary.LittleEndian.Uint64(srow[i : i+8])
			diff |= (v & swarRGBMask64) ^ p064
			binary.LittleEndian.PutUint64(drow[i:i+8], v|swarAlpha64)
		}
		for ; i+4 <= rowBytes; i += 4 {
			v := binary.LittleEndian.Uint32(srow[i : i+4])
			diff |= uint64((v & 0x00ffffff) ^ p0)
			binary.LittleEndian.PutUint32(drow[i:i+4], v|0xff000000)
		}
	}
	return dst, diff != 0
}

func nonUniformPixelsAgainst(rgba []byte, p0 uint32, p064 uint64) bool {
	n := len(rgba)
	i := 0
	for ; i+32 <= n; i += 32 {
		v0 := binary.LittleEndian.Uint64(rgba[i : i+8])
		v1 := binary.LittleEndian.Uint64(rgba[i+8 : i+16])
		v2 := binary.LittleEndian.Uint64(rgba[i+16 : i+24])
		v3 := binary.LittleEndian.Uint64(rgba[i+24 : i+32])
		if ((v0 ^ p064) | (v1 ^ p064) | (v2 ^ p064) | (v3 ^ p064)) != 0 {
			return true
		}
	}
	for ; i+8 <= n; i += 8 {
		if binary.LittleEndian.Uint64(rgba[i:i+8]) != p064 {
			return true
		}
	}
	for ; i+4 <= n; i += 4 {
		if binary.LittleEndian.Uint32(rgba[i:i+4]) != p0 {
			return true
		}
	}
	return false
}

// nonUniformPixels reports whether an RGBA buffer contains more than one distinct pixel color.
// Empty buffers return false. Uses 4x-unrolled SWAR64 comparisons with early exit.
func nonUniformPixels(rgba []byte) bool {
	if len(rgba) < 8 {
		return false
	}
	p0 := binary.LittleEndian.Uint32(rgba[0:4])
	p064 := uint64(p0) | (uint64(p0) << 32)
	return nonUniformPixelsAgainst(rgba[4:], p0, p064)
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
