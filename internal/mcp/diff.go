package mcp

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"os"
	"sync"

	"github.com/Bistutu/AgentScreen/internal/protocol"
)

const (
	diffChunkSize = 64 * 1024
	pngIHDRMinLen = 24
)

var (
	pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	diffBufPool  = sync.Pool{
		New: func() any {
			b := make([]byte, diffChunkSize)
			return &b
		},
	}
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

// PreparedPNG caches raw file bytes and the decoded image for a baseline PNG so polling loops
// avoid re-reading and re-decoding the unchanged baseline frame on every poll.
type PreparedPNG struct {
	path   string
	size   int64
	raw    []byte
	img    image.Image
	width  int
	height int
}

// PreparePNG reads and decodes path once for repeated comparisons via ComparePrepared.
func PreparePNG(path string) (*PreparedPNG, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read before PNG: %w", err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode before PNG: %w", err)
	}
	b := img.Bounds()
	return &PreparedPNG{
		path:   path,
		size:   int64(len(raw)),
		raw:    raw,
		img:    img,
		width:  b.Dx(),
		height: b.Dy(),
	}, nil
}

// ComparePrepared compares a pre-decoded baseline PNG against afterPath, short-circuiting on
// raw-byte equality before decoding afterPath.
func ComparePrepared(before *PreparedPNG, afterPath string, minChangedPct float64) (DiffResult, error) {
	if before == nil || before.img == nil {
		return DiffResult{}, errors.New("prepared before PNG is nil")
	}
	f, err := os.Open(afterPath)
	if err != nil {
		return DiffResult{}, fmt.Errorf("open after PNG: %w", err)
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return DiffResult{}, fmt.Errorf("stat after PNG: %w", err)
	}

	var afterImg image.Image
	if st.Size() == before.size && int64(len(before.raw)) == before.size {
		bp := diffBufPool.Get().(*[]byte)
		buf := *bp
		defer diffBufPool.Put(bp)

		var off int64
		matched := true
		var mismatchChunk []byte
		for {
			n, rErr := f.Read(buf)
			if n > 0 {
				if off+int64(n) > before.size || !bytes.Equal(before.raw[off:off+int64(n)], buf[:n]) {
					matched = false
					mismatchChunk = buf[:n]
					break
				}
				off += int64(n)
			}
			if rErr == io.EOF {
				break
			}
			if rErr != nil {
				return DiffResult{}, fmt.Errorf("read after PNG: %w", rErr)
			}
		}
		if matched && off == before.size {
			return identicalDiffResult(before.path, afterPath, before.width, before.height, minChangedPct), nil
		}
		// Build the remaining PNG bytes in memory without re-opening or re-reading already-matched prefix bytes.
		capHint := before.size
		if off+int64(len(mismatchChunk)) > capHint {
			capHint = off + int64(len(mismatchChunk))
		}
		afterBuf := bytes.NewBuffer(make([]byte, 0, capHint))
		afterBuf.Write(before.raw[:off])
		afterBuf.Write(mismatchChunk)
		if _, err := afterBuf.ReadFrom(f); err != nil {
			return DiffResult{}, fmt.Errorf("read after PNG: %w", err)
		}
		afterImg, _, err = image.Decode(bytes.NewReader(afterBuf.Bytes()))
		if err != nil {
			return DiffResult{}, fmt.Errorf("decode after PNG: %w", err)
		}
	} else {
		afterImg, _, err = image.Decode(bufio.NewReaderSize(f, diffChunkSize))
		if err != nil {
			return DiffResult{}, fmt.Errorf("decode after PNG: %w", err)
		}
	}

	return compareImages(before.path, afterPath, before.img, afterImg, minChangedPct)
}

// ComparePNGs compares beforePath and afterPath, taking a byte-identical fast path using PNG IHDR
// dimensions before decoding either image, and otherwise computing exact pixel diffs and tight bounding box.
func ComparePNGs(beforePath, afterPath string, minChangedPct float64) (DiffResult, error) {
	fa, err := os.Open(beforePath)
	if err != nil {
		return DiffResult{}, fmt.Errorf("decode before PNG: %w", err)
	}
	defer fa.Close()
	statA, err := fa.Stat()
	if err != nil {
		return DiffResult{}, fmt.Errorf("decode before PNG: %w", err)
	}

	fb, err := os.Open(afterPath)
	if err != nil {
		return DiffResult{}, fmt.Errorf("decode after PNG: %w", err)
	}
	defer fb.Close()
	statB, err := fb.Stat()
	if err != nil {
		return DiffResult{}, fmt.Errorf("decode after PNG: %w", err)
	}

	if statA.Mode().IsRegular() && statB.Mode().IsRegular() && statA.Size() == statB.Size() && statA.Size() >= pngIHDRMinLen {
		if os.SameFile(statA, statB) {
			var hdr [pngIHDRMinLen]byte
			if _, err := io.ReadFull(fa, hdr[:]); err == nil {
				if w, h, ok := parsePNGIHDR(hdr[:]); ok {
					return identicalDiffResult(beforePath, afterPath, w, h, minChangedPct), nil
				}
			}
			_, _ = fa.Seek(0, io.SeekStart)
		} else {
			same, w, h, ok := filesEqualAndIHDR(fa, fb)
			if same && ok {
				return identicalDiffResult(beforePath, afterPath, w, h, minChangedPct), nil
			}
			_, _ = fa.Seek(0, io.SeekStart)
			_, _ = fb.Seek(0, io.SeekStart)
		}
	}

	a, _, err := image.Decode(bufio.NewReaderSize(fa, diffChunkSize))
	if err != nil {
		return DiffResult{}, fmt.Errorf("decode before PNG: %w", err)
	}
	b, _, err := image.Decode(bufio.NewReaderSize(fb, diffChunkSize))
	if err != nil {
		return DiffResult{}, fmt.Errorf("decode after PNG: %w", err)
	}
	return compareImages(beforePath, afterPath, a, b, minChangedPct)
}

func decodeImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(bufio.NewReaderSize(f, diffChunkSize))
	return img, err
}

func identicalDiffResult(beforePath, afterPath string, w, h int, minChangedPct float64) DiffResult {
	return DiffResult{
		Before:         beforePath,
		After:          afterPath,
		Width:          w,
		Height:         h,
		Changed:        false,
		ChangedPixels:  0,
		TotalPixels:    w * h,
		ChangedPercent: 0,
		MinChangedPct:  minChangedPct,
	}
}

func parsePNGIHDR(hdr []byte) (w, h int, ok bool) {
	if len(hdr) < pngIHDRMinLen {
		return 0, 0, false
	}
	if !bytes.Equal(hdr[:8], pngSignature) {
		return 0, 0, false
	}
	if binary.BigEndian.Uint32(hdr[8:12]) != 13 {
		return 0, 0, false
	}
	if hdr[12] != 'I' || hdr[13] != 'H' || hdr[14] != 'D' || hdr[15] != 'R' {
		return 0, 0, false
	}
	w32 := binary.BigEndian.Uint32(hdr[16:20])
	h32 := binary.BigEndian.Uint32(hdr[20:24])
	if w32 == 0 || h32 == 0 || w32 > 1<<30 || h32 > 1<<30 {
		return 0, 0, false
	}
	return int(w32), int(h32), true
}

func filesEqualAndIHDR(fa, fb *os.File) (same bool, w, h int, ok bool) {
	pA := diffBufPool.Get().(*[]byte)
	pB := diffBufPool.Get().(*[]byte)
	bufA, bufB := *pA, *pB
	defer diffBufPool.Put(pA)
	defer diffBufPool.Put(pB)

	first := true
	for {
		nA, errA := io.ReadFull(fa, bufA)
		nB, errB := io.ReadFull(fb, bufB)
		if nA != nB || !bytes.Equal(bufA[:nA], bufB[:nB]) {
			return false, 0, 0, false
		}
		if first && nA >= pngIHDRMinLen {
			w, h, ok = parsePNGIHDR(bufA[:pngIHDRMinLen])
			first = false
			if !ok {
				return false, 0, 0, false
			}
		}
		if errA == io.EOF || errA == io.ErrUnexpectedEOF {
			if errB == io.EOF || errB == io.ErrUnexpectedEOF {
				return true, w, h, ok
			}
			return false, 0, 0, false
		}
		if errA != nil || errB != nil {
			return false, 0, 0, false
		}
	}
}

func compareImages(beforePath, afterPath string, a, b image.Image, minChangedPct float64) (DiffResult, error) {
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

func diffExactPixels(a, b image.Image, w, h int) (int, image.Rectangle) {
	ab, bb := a.Bounds(), b.Bounds()
	switch imgA := a.(type) {
	case *image.RGBA:
		switch imgB := b.(type) {
		case *image.RGBA:
			offA := imgA.PixOffset(ab.Min.X, ab.Min.Y)
			offB := imgB.PixOffset(bb.Min.X, bb.Min.Y)
			return diffTightBuffer(imgA.Pix[offA:], imgA.Stride, imgB.Pix[offB:], imgB.Stride, w, h)
		case *image.NRGBA:
			offA := imgA.PixOffset(ab.Min.X, ab.Min.Y)
			offB := imgB.PixOffset(bb.Min.X, bb.Min.Y)
			return diffRGBANRGBABuffer(imgA.Pix[offA:], imgA.Stride, imgB.Pix[offB:], imgB.Stride, w, h)
		}
	case *image.NRGBA:
		switch imgB := b.(type) {
		case *image.NRGBA:
			offA := imgA.PixOffset(ab.Min.X, ab.Min.Y)
			offB := imgB.PixOffset(bb.Min.X, bb.Min.Y)
			return diffNRGBABuffer(imgA.Pix[offA:], imgA.Stride, imgB.Pix[offB:], imgB.Stride, w, h)
		case *image.RGBA:
			offA := imgA.PixOffset(ab.Min.X, ab.Min.Y)
			offB := imgB.PixOffset(bb.Min.X, bb.Min.Y)
			return diffRGBANRGBABuffer(imgB.Pix[offB:], imgB.Stride, imgA.Pix[offA:], imgA.Stride, w, h)
		}
	}

	minX, minY, maxX, maxY := w, h, -1, -1
	changed := 0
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
	rowBytes := w * 4
	if strideA == rowBytes && strideB == rowBytes && bytes.Equal(pixA[:h*rowBytes], pixB[:h*rowBytes]) {
		return 0, image.Rectangle{}
	}
	minX, minY, maxX, maxY := w, h, -1, -1
	changed := 0
	for y := 0; y < h; y++ {
		rowA := pixA[y*strideA : y*strideA+rowBytes]
		rowB := pixB[y*strideB : y*strideB+rowBytes]
		if bytes.Equal(rowA, rowB) {
			continue
		}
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

// diffNRGBABuffer compares two NRGBA pixel buffers matching image/color NRGBA.RGBA() semantics,
// where any two pixels with A==0 are equivalent regardless of hidden RGB bytes.
func diffNRGBABuffer(pixA []byte, strideA int, pixB []byte, strideB int, w, h int) (int, image.Rectangle) {
	rowBytes := w * 4
	if strideA == rowBytes && strideB == rowBytes && bytes.Equal(pixA[:h*rowBytes], pixB[:h*rowBytes]) {
		return 0, image.Rectangle{}
	}
	minX, minY, maxX, maxY := w, h, -1, -1
	changed := 0
	for y := 0; y < h; y++ {
		rowA := pixA[y*strideA : y*strideA+rowBytes]
		rowB := pixB[y*strideB : y*strideB+rowBytes]
		if bytes.Equal(rowA, rowB) {
			continue
		}
		x := 0
		for ; x+1 < w; x += 2 {
			i := x * 4
			av := binary.LittleEndian.Uint64(rowA[i : i+8])
			bv := binary.LittleEndian.Uint64(rowB[i : i+8])
			if av == bv {
				continue
			}
			a0, b0 := uint32(av), uint32(bv)
			if a0 != b0 && ((a0|b0)>>24 != 0) {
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
			a1, b1 := uint32(av>>32), uint32(bv>>32)
			if a1 != b1 && ((a1|b1)>>24 != 0) {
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
			a0 := binary.LittleEndian.Uint32(rowA[i : i+4])
			b0 := binary.LittleEndian.Uint32(rowB[i : i+4])
			if a0 != b0 && ((a0|b0)>>24 != 0) {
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

// diffRGBANRGBABuffer compares a premultiplied *image.RGBA buffer against a non-premultiplied
// *image.NRGBA buffer without interface boxing, matching color.RGBA.RGBA() vs color.NRGBA.RGBA() exactly.
func diffRGBANRGBABuffer(rPix []byte, rStride int, nPix []byte, nStride int, w, h int) (int, image.Rectangle) {
	const bothOpaqueMask = 0xFF000000FF000000
	rowBytes := w * 4
	minX, minY, maxX, maxY := w, h, -1, -1
	changed := 0
	for y := 0; y < h; y++ {
		rRow := rPix[y*rStride : y*rStride+rowBytes]
		nRow := nPix[y*nStride : y*nStride+rowBytes]
		x := 0
		for ; x+1 < w; x += 2 {
			i := x * 4
			rv := binary.LittleEndian.Uint64(rRow[i : i+8])
			nv := binary.LittleEndian.Uint64(nRow[i : i+8])
			if rv == nv && (rv&bothOpaqueMask) == bothOpaqueMask {
				continue
			}
			if !rgbaEqualsNRGBA(uint32(rv), uint32(nv)) {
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
			if !rgbaEqualsNRGBA(uint32(rv>>32), uint32(nv>>32)) {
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
			r0 := binary.LittleEndian.Uint32(rRow[i : i+4])
			n0 := binary.LittleEndian.Uint32(nRow[i : i+4])
			if !rgbaEqualsNRGBA(r0, n0) {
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

func rgbaEqualsNRGBA(rPx, nPx uint32) bool {
	ra := rPx >> 24
	na := nPx >> 24
	if ra != na {
		return false
	}
	if ra == 0xff {
		return rPx == nPx
	}
	if ra == 0 {
		// NRGBA.RGBA() always returns (0,0,0,0) when A==0; RGBA.RGBA() retains raw RGB bytes.
		return rPx == 0
	}
	r1 := (rPx & 0xff) * 0x101
	g1 := ((rPx >> 8) & 0xff) * 0x101
	b1 := ((rPx >> 16) & 0xff) * 0x101
	nr := nPx & 0xff
	ng := (nPx >> 8) & 0xff
	nb := (nPx >> 16) & 0xff
	r2 := ((nr | (nr << 8)) * na) / 0xff
	g2 := ((ng | (ng << 8)) * na) / 0xff
	b2 := ((nb | (nb << 8)) * na) / 0xff
	return r1 == r2 && g1 == g2 && b1 == b2
}
