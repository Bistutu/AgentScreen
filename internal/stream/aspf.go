package stream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"math/bits"
	"sync"
	"sync/atomic"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

const (
	// FrameFormatASPF selects the ASPF v1 binary dirty-tile preview protocol.
	FrameFormatASPF = "aspf"
	// FrameFormatJPEG selects lazy-encoded JPEG preview frames.
	FrameFormatJPEG = "jpeg"

	// ASPF v1 wire constants (16-byte little-endian header + tight RGBA tiles).
	ASPFMagic0       = 'A' // 0x41
	ASPFMagic1       = 'S' // 0x53
	ASPFMagic2       = 'P' // 0x50
	ASPFMagic3       = 'F' // 0x46
	ASPFVersion      = 1
	ASPFHeaderSize   = 16
	ASPFTileHeader   = 8
	ASPFFlagKeyframe = 1 << 0

	// Content encodings reported by LatestPacket / LatestPacketPinned.
	EncodingKeyframe = "keyframe"
	EncodingDelta    = "delta"
	EncodingJPEG     = "jpeg"

	aspfTileSize        = 64
	deltaRingSize       = 4
	maxDeltaAreaPercent = 40
	maxPooledDeltaBytes = 4 * 1024 * 1024
	maxASPFDimension    = 0xFFFF
	maxASPFTiles        = 0xFFFF
)

// ASPFHeader is the decoded 16-byte little-endian ASPF v1 header.
type ASPFHeader struct {
	Version   uint8
	Flags     uint8
	TileCount uint16
	Width     uint16
	Height    uint16
	Seq32     uint32
}

// IsKeyframe reports whether the header marks a full keyframe packet.
func (h ASPFHeader) IsKeyframe() bool {
	return h.Flags&ASPFFlagKeyframe != 0
}

// ASPFTile references a tight RGBA tile within an ASPF v1 packet.
type ASPFTile struct {
	X    uint16
	Y    uint16
	W    uint16
	H    uint16
	RGBA []byte
}

// packetBuf is a refcounted immutable byte buffer backed by a sync.Pool.
// When returned to an unpinned caller (LatestFrame / LatestPacket), noPool is
// flipped atomically to true so the slice remains immutable forever and is
// reclaimed by the GC instead of being recycled into the pool.
type packetBuf struct {
	data   []byte       // active immutable slice (ASPF direct slice or JPEG buf.Bytes())
	buf    bytes.Buffer // backing writer for JPEG encoding
	pool   *sync.Pool
	refs   atomic.Int32
	noPool atomic.Bool
}

func acquirePacketBuf(pool *sync.Pool, hint int) *packetBuf {
	var pb *packetBuf
	if v := pool.Get(); v != nil {
		pb = v.(*packetBuf)
	} else {
		pb = &packetBuf{pool: pool}
	}
	pb.buf.Reset()
	if hint > 0 && pb.pool == &jpegPacketPool && pb.buf.Cap() < hint {
		pb.buf.Grow(hint)
	}
	pb.refs.Store(1)
	pb.noPool.Store(false)
	return pb
}

func (p *packetBuf) bytes() []byte {
	if p == nil {
		return nil
	}
	return p.data
}

func (p *packetBuf) retain() {
	p.refs.Add(1)
}

func (p *packetBuf) markUnpinned() {
	if p != nil {
		p.noPool.Store(true)
	}
}

func (p *packetBuf) release() {
	if p == nil {
		return
	}
	if p.refs.Add(-1) == 0 && p.pool != nil && !p.noPool.Load() {
		if p.pool == &deltaPacketPool && cap(p.data) > maxPooledDeltaBytes {
			return
		}
		p.buf.Reset()
		if p.data != nil {
			p.data = p.data[:0]
		}
		p.pool.Put(p)
	}
}

var (
	deltaPacketPool    sync.Pool // *packetBuf for ASPF delta packets
	keyframePacketPool sync.Pool // *packetBuf for ASPF keyframes
	jpegPacketPool     sync.Pool // *packetBuf for lazy JPEG frames
	rgbaSnapPool       sync.Pool // *image.RGBA snapshot buffers for lock-free JPEG encode
)

func acquireRGBASnap(w, h int) *image.RGBA {
	need := w * h * 4
	var img *image.RGBA
	if v := rgbaSnapPool.Get(); v != nil {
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

func releaseRGBASnap(img *image.RGBA) {
	if img != nil {
		rgbaSnapPool.Put(img)
	}
}

func writeASPFHeader(dst []byte, keyframe bool, tileCount, width, height int, seq uint64) {
	dst[0] = ASPFMagic0
	dst[1] = ASPFMagic1
	dst[2] = ASPFMagic2
	dst[3] = ASPFMagic3
	dst[4] = ASPFVersion
	if keyframe {
		dst[5] = ASPFFlagKeyframe
	} else {
		dst[5] = 0
	}
	binary.LittleEndian.PutUint16(dst[6:8], uint16(tileCount))
	binary.LittleEndian.PutUint16(dst[8:10], uint16(width))
	binary.LittleEndian.PutUint16(dst[10:12], uint16(height))
	binary.LittleEndian.PutUint32(dst[12:16], uint32(seq))
}

func writeASPFTileHeader(dst []byte, r displaycore.DisplayRect) {
	binary.LittleEndian.PutUint16(dst[0:2], uint16(r.X))
	binary.LittleEndian.PutUint16(dst[2:4], uint16(r.Y))
	binary.LittleEndian.PutUint16(dst[4:6], uint16(r.Width))
	binary.LittleEndian.PutUint16(dst[6:8], uint16(r.Height))
}

// ParseASPF parses and bounds-checks an ASPF v1 binary packet without copying tile pixels.
func ParseASPF(pkt []byte) (ASPFHeader, []ASPFTile, error) {
	if len(pkt) < ASPFHeaderSize {
		return ASPFHeader{}, nil, errors.New("aspf: packet shorter than header")
	}
	if pkt[0] != ASPFMagic0 || pkt[1] != ASPFMagic1 || pkt[2] != ASPFMagic2 || pkt[3] != ASPFMagic3 {
		return ASPFHeader{}, nil, errors.New("aspf: invalid magic")
	}
	if pkt[4] != ASPFVersion {
		return ASPFHeader{}, nil, errors.New("aspf: unsupported version")
	}
	hdr := ASPFHeader{
		Version:   pkt[4],
		Flags:     pkt[5],
		TileCount: binary.LittleEndian.Uint16(pkt[6:8]),
		Width:     binary.LittleEndian.Uint16(pkt[8:10]),
		Height:    binary.LittleEndian.Uint16(pkt[10:12]),
		Seq32:     binary.LittleEndian.Uint32(pkt[12:16]),
	}
	tiles := make([]ASPFTile, 0, hdr.TileCount)
	off := ASPFHeaderSize
	fw, fh := int(hdr.Width), int(hdr.Height)
	for i := 0; i < int(hdr.TileCount); i++ {
		if off+ASPFTileHeader > len(pkt) {
			return ASPFHeader{}, nil, errors.New("aspf: truncated tile header")
		}
		x := binary.LittleEndian.Uint16(pkt[off : off+2])
		y := binary.LittleEndian.Uint16(pkt[off+2 : off+4])
		w := binary.LittleEndian.Uint16(pkt[off+4 : off+6])
		h := binary.LittleEndian.Uint16(pkt[off+6 : off+8])
		off += ASPFTileHeader
		if int(x)+int(w) > fw || int(y)+int(h) > fh {
			return ASPFHeader{}, nil, errors.New("aspf: tile out of frame bounds")
		}
		n := int(w) * int(h) * 4
		if off+n > len(pkt) {
			return ASPFHeader{}, nil, errors.New("aspf: truncated tile payload")
		}
		tiles = append(tiles, ASPFTile{
			X:    x,
			Y:    y,
			W:    w,
			H:    h,
			RGBA: pkt[off : off+n],
		})
		off += n
	}
	if off != len(pkt) {
		return ASPFHeader{}, nil, errors.New("aspf: trailing bytes in packet")
	}
	return hdr, tiles, nil
}

// encodeASPFKeyframe writes a tight single-tile ASPF v1 keyframe from tight RGBA pixels.
func encodeASPFKeyframe(rgba []byte, width, height int, seq uint64) *packetBuf {
	payloadLen := width * height * 4
	total := ASPFHeaderSize + ASPFTileHeader + payloadLen
	pb := acquirePacketBuf(&keyframePacketPool, 0)
	if cap(pb.data) < total {
		pb.data = make([]byte, total)
	} else {
		pb.data = pb.data[:total]
	}
	writeASPFHeader(pb.data, true, 1, width, height, seq)
	writeASPFTileHeader(pb.data[ASPFHeaderSize:], displaycore.DisplayRect{X: 0, Y: 0, Width: width, Height: height})
	copy(pb.data[ASPFHeaderSize+ASPFTileHeader:], rgba[:payloadLen])
	return pb
}

// encodeASPFDelta writes a multi-tile ASPF v1 delta packet for the non-overlapping dirty rects.
func encodeASPFDelta(pix []byte, stride, width, height int, seq uint64, tiles []displaycore.DisplayRect) *packetBuf {
	total := ASPFHeaderSize
	for _, r := range tiles {
		total += ASPFTileHeader + r.Width*r.Height*4
	}
	pb := acquirePacketBuf(&deltaPacketPool, 0)
	if cap(pb.data) < total {
		pb.data = make([]byte, total)
	} else {
		pb.data = pb.data[:total]
	}
	writeASPFHeader(pb.data, false, len(tiles), width, height, seq)
	off := ASPFHeaderSize
	for _, r := range tiles {
		writeASPFTileHeader(pb.data[off:], r)
		off += ASPFTileHeader
		rowBytes := r.Width * 4
		for y := r.Y; y < r.Y+r.Height; y++ {
			srcOff := y*stride + r.X*4
			copy(pb.data[off:off+rowBytes], pix[srcOff:srcOff+rowBytes])
			off += rowBytes
		}
	}
	return pb
}

func clampRect(r displaycore.DisplayRect, width, height int) (displaycore.DisplayRect, bool) {
	x0 := r.X
	y0 := r.Y
	x1 := r.X + r.Width
	y1 := r.Y + r.Height
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > width {
		x1 = width
	}
	if y1 > height {
		y1 = height
	}
	if x0 >= x1 || y0 >= y1 {
		return displaycore.DisplayRect{}, false
	}
	return displaycore.DisplayRect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}, true
}

// tileDiffScanner performs zero-alloc 64x64 dirty-tile detection using SIMD bytes.Equal.
type tileDiffScanner struct {
	bits       []uint64
	inlineBits [64]uint64 // covers up to 4096 tiles (e.g. 4K 3840x2160 = 2040 tiles) on heap-free struct field
	dirty      []displaycore.DisplayRect
}

func (s *tileDiffScanner) resetBits(numTiles int) []uint64 {
	words := (numTiles + 63) / 64
	var b []uint64
	if words <= len(s.inlineBits) {
		b = s.inlineBits[:words]
	} else {
		if cap(s.bits) < words {
			s.bits = make([]uint64, words)
		}
		b = s.bits[:words]
	}
	clear(b)
	return b
}

// diff computes non-overlapping dirty 64x64 tiles between incoming frame pixels and refRGBA.
// Returns:
//   - tiles: slice of dirty rects (owned by scanner, valid until next call)
//   - fullMotion: true if dirty area > 40% (or dimensions invalid for delta)
//   - changed: true if at least one pixel changed (when !changed, fullMotion is false and len(tiles)==0)
func (s *tileDiffScanner) diff(
	pix []byte,
	stride int,
	refRGBA []byte,
	width, height int,
	hintRects []displaycore.DisplayRect,
) (tiles []displaycore.DisplayRect, fullMotion bool, changed bool) {
	s.dirty = s.dirty[:0]
	if width <= 0 || height <= 0 || width > maxASPFDimension || height > maxASPFDimension {
		return nil, true, true
	}
	refStride := width * 4
	totalArea := width * height
	maxDeltaArea := (totalArea * maxDeltaAreaPercent) / 100

	// Hint slice present and empty: caller explicitly reports zero dirty pixels.
	if hintRects != nil && len(hintRects) == 0 {
		return nil, false, false
	}

	cols := (width + aspfTileSize - 1) / aspfTileSize
	rows := (height + aspfTileSize - 1) / aspfTileSize
	numTiles := cols * rows
	if numTiles > maxASPFTiles {
		return nil, true, true
	}

	tileBits := s.resetBits(numTiles)

	if len(hintRects) > 0 {
		// Inspect ONLY tiles intersecting clamped hint rects.
		anyCandidate := false
		for _, hr := range hintRects {
			cr, ok := clampRect(hr, width, height)
			if !ok {
				continue
			}
			tx0 := cr.X / aspfTileSize
			ty0 := cr.Y / aspfTileSize
			tx1 := (cr.X + cr.Width - 1) / aspfTileSize
			ty1 := (cr.Y + cr.Height - 1) / aspfTileSize
			for ty := ty0; ty <= ty1; ty++ {
				rowIdx := ty * cols
				for tx := tx0; tx <= tx1; tx++ {
					idx := rowIdx + tx
					tileBits[idx>>6] |= 1 << (idx & 63)
					anyCandidate = true
				}
			}
		}
		if !anyCandidate {
			return nil, false, false
		}
		dirtyArea := 0
		for wIdx, word := range tileBits {
			for word != 0 {
				tz := bits.TrailingZeros64(word)
				word &= word - 1
				idx := wIdx*64 + tz
				ty := idx / cols
				tx := idx % cols
				r := tileBounds(tx, ty, width, height)
				if !tileDiffers(pix, stride, refRGBA, refStride, r) {
					continue
				}
				changed = true
				dirtyArea += r.Width * r.Height
				if dirtyArea > maxDeltaArea {
					return nil, true, true
				}
				s.dirty = append(s.dirty, r)
			}
		}
		return s.dirty, false, changed
	}

	// Unknown dirty rects: fast whole-frame SIMD bytes.Equal when tightly packed.
	if stride == refStride && bytes.Equal(pix[:height*refStride], refRGBA[:height*refStride]) {
		return nil, false, false
	}

	// Row-skip scan: skip completely clean rows in one SIMD bytes.Equal call,
	// and mark only dirty 64-px column segments on modified rows.
	dirtyArea := 0
	for y := 0; y < height; y++ {
		srcRow := pix[y*stride : y*stride+refStride]
		refRow := refRGBA[y*refStride : y*refStride+refStride]
		if bytes.Equal(srcRow, refRow) {
			continue
		}
		changed = true
		ty := y / aspfTileSize
		rowIdx := ty * cols
		for tx := 0; tx < cols; tx++ {
			idx := rowIdx + tx
			mask := uint64(1) << (idx & 63)
			if tileBits[idx>>6]&mask != 0 {
				continue
			}
			x0 := tx * aspfTileSize
			x1 := x0 + aspfTileSize
			if x1 > width {
				x1 = width
			}
			b0 := x0 * 4
			b1 := x1 * 4
			if !bytes.Equal(srcRow[b0:b1], refRow[b0:b1]) {
				tileBits[idx>>6] |= mask
				th := aspfTileSize
				if y0 := ty * aspfTileSize; y0+th > height {
					th = height - y0
				}
				dirtyArea += (x1 - x0) * th
				if dirtyArea > maxDeltaArea {
					return nil, true, true
				}
				s.dirty = append(s.dirty, displaycore.DisplayRect{
					X:      x0,
					Y:      ty * aspfTileSize,
					Width:  x1 - x0,
					Height: th,
				})
			}
		}
	}
	return s.dirty, false, changed
}

func tileBounds(tx, ty, width, height int) displaycore.DisplayRect {
	x := tx * aspfTileSize
	y := ty * aspfTileSize
	w := aspfTileSize
	if x+w > width {
		w = width - x
	}
	h := aspfTileSize
	if y+h > height {
		h = height - y
	}
	return displaycore.DisplayRect{X: x, Y: y, Width: w, Height: h}
}

func tileDiffers(pix []byte, stride int, refRGBA []byte, refStride int, r displaycore.DisplayRect) bool {
	rowBytes := r.Width * 4
	xOff := r.X * 4
	for y := r.Y; y < r.Y+r.Height; y++ {
		sOff := y*stride + xOff
		rOff := y*refStride + xOff
		if !bytes.Equal(pix[sOff:sOff+rowBytes], refRGBA[rOff:rOff+rowBytes]) {
			return true
		}
	}
	return false
}

// copyRectsIntoRef copies only the specified non-overlapping rects from pix into tight refRGBA.
func copyRectsIntoRef(refRGBA []byte, width int, pix []byte, stride int, rects []displaycore.DisplayRect) {
	refStride := width * 4
	for _, r := range rects {
		rowBytes := r.Width * 4
		xOff := r.X * 4
		for y := r.Y; y < r.Y+r.Height; y++ {
			dstOff := y*refStride + xOff
			srcOff := y*stride + xOff
			copy(refRGBA[dstOff:dstOff+rowBytes], pix[srcOff:srcOff+rowBytes])
		}
	}
}

// copyFullIntoRef copies the entire frame into tight refRGBA.
func copyFullIntoRef(refRGBA []byte, width, height int, pix []byte, stride int) {
	refStride := width * 4
	if stride == refStride {
		copy(refRGBA[:height*refStride], pix[:height*refStride])
		return
	}
	for y := 0; y < height; y++ {
		copy(refRGBA[y*refStride:y*refStride+refStride], pix[y*stride:y*stride+refStride])
	}
}
