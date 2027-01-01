package x11

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/gen2brain/shm"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/randr"
	mshm "github.com/jezek/xgb/shm"
	"github.com/jezek/xgb/xproto"
)

// CaptureResult describes a saved X11 screenshot without transferring pixel buffers over JSON.
type CaptureResult struct {
	Path             string `json:"path"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	Backend          string `json:"backend"`
	NonUniformPixels bool   `json:"nonUniformPixels"`
	SHA256           string `json:"sha256,omitempty"`
	Bytes            int64  `json:"bytes,omitempty"`
}

type x11PixelLayout uint8

const (
	x11LayoutBGRX x11PixelLayout = iota // LSB-first: B,G,R,X -> RedMask 0x00ff0000, Green 0x0000ff00, Blue 0x000000ff
	x11LayoutRGBX                       // LSB-first: R,G,B,X -> RedMask 0x000000ff, Green 0x0000ff00, Blue 0x00ff0000
	x11LayoutXRGB                       // MSB-first: X,R,G,B -> RedMask 0x00ff0000, Green 0x0000ff00, Blue 0x000000ff
)

type x11PixelFormat struct {
	layout      x11PixelLayout
	msb         bool
	scanlinePad int
}

func inspectX11PixelFormat(setup *xproto.SetupInfo, scr *xproto.ScreenInfo) (x11PixelFormat, error) {
	if setup == nil || scr == nil {
		return x11PixelFormat{}, fmt.Errorf("missing X11 setup metadata")
	}
	var (
		foundFormat bool
		bpp         byte
		pad         byte
	)
	for _, pf := range setup.PixmapFormats {
		if pf.Depth == scr.RootDepth {
			foundFormat = true
			bpp = pf.BitsPerPixel
			pad = pf.ScanlinePad
			break
		}
	}
	if !foundFormat {
		return x11PixelFormat{}, fmt.Errorf("X11 setup missing pixmap format for root depth %d", scr.RootDepth)
	}
	if bpp != 32 {
		return x11PixelFormat{}, fmt.Errorf("unsupported X11 root pixmap format: depth=%d bitsPerPixel=%d (only 32bpp supported)", scr.RootDepth, bpp)
	}
	if pad != 8 && pad != 16 && pad != 32 {
		return x11PixelFormat{}, fmt.Errorf("unsupported X11 scanline pad: %d (expected 8, 16, or 32)", pad)
	}

	var (
		foundVisual bool
		rMask       uint32
		gMask       uint32
		bMask       uint32
	)
	for _, d := range scr.AllowedDepths {
		if d.Depth != scr.RootDepth {
			continue
		}
		for _, v := range d.Visuals {
			if v.VisualId == scr.RootVisual {
				foundVisual = true
				rMask, gMask, bMask = v.RedMask, v.GreenMask, v.BlueMask
				break
			}
		}
		if foundVisual {
			break
		}
	}
	if !foundVisual {
		return x11PixelFormat{}, fmt.Errorf("X11 setup missing visual info for root visual %#x", scr.RootVisual)
	}

	msb := setup.ImageByteOrder == xproto.ImageOrderMSBFirst
	if msb {
		if rMask == 0x00ff0000 && gMask == 0x0000ff00 && bMask == 0x000000ff {
			return x11PixelFormat{layout: x11LayoutXRGB, msb: true, scanlinePad: int(pad)}, nil
		}
		return x11PixelFormat{}, fmt.Errorf("unsupported MSB-first X11 visual masks: R=%#x G=%#x B=%#x", rMask, gMask, bMask)
	}
	switch {
	case rMask == 0x00ff0000 && gMask == 0x0000ff00 && bMask == 0x000000ff:
		return x11PixelFormat{layout: x11LayoutBGRX, msb: false, scanlinePad: int(pad)}, nil
	case rMask == 0x000000ff && gMask == 0x0000ff00 && bMask == 0x00ff0000:
		return x11PixelFormat{layout: x11LayoutRGBX, msb: false, scanlinePad: int(pad)}, nil
	default:
		return x11PixelFormat{}, fmt.Errorf("unsupported LSB-first X11 visual masks: R=%#x G=%#x B=%#x", rMask, gMask, bMask)
	}
}

type x11PNGBufPool struct {
	pool sync.Pool
}

func (p *x11PNGBufPool) Get() *png.EncoderBuffer {
	if b, ok := p.pool.Get().(*png.EncoderBuffer); ok {
		return b
	}
	return nil
}

func (p *x11PNGBufPool) Put(b *png.EncoderBuffer) {
	if b != nil {
		p.pool.Put(b)
	}
}

var (
	umaskOnce        sync.Once
	cachedUmask      os.FileMode           = 0o022
	x11PNGBufferPool png.EncoderBufferPool = &x11PNGBufPool{}
)

// Screenshot captures the leased X11 root window using pure-Go MIT-SHM (0600 perms, immediate IPC_RMID)
// with automatic xproto.GetImage fallback, eliminating any external ImageMagick dependency.
func Screenshot(ctx context.Context, path string) error {
	_, err := Capture(ctx, path)
	return err
}

// Capture captures the leased X11 root window to path and returns metadata including non-uniformity check,
// streaming SHA-256 digest, and byte count without re-reading the file from disk.
func Capture(ctx context.Context, path string) (CaptureResult, error) {
	display, authority := os.Getenv("AGENTSCREEN_X11_DISPLAY"), os.Getenv("AGENTSCREEN_X11_AUTHORITY")
	if display == "" || authority == "" || display != os.Getenv("DISPLAY") || authority != os.Getenv("XAUTHORITY") {
		return CaptureResult{}, fmt.Errorf("run screenshot inside an AgentScreen X11 lease")
	}
	return captureDisplay(ctx, display, path)
}

func captureDisplay(ctx context.Context, display, path string) (CaptureResult, error) {
	if err := ctx.Err(); err != nil {
		return CaptureResult{}, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return CaptureResult{}, err
	}
	if err := validateOutputPath(absPath); err != nil {
		return CaptureResult{}, err
	}
	conn, err := xgb.NewConnDisplay(display)
	if err != nil {
		return CaptureResult{}, fmt.Errorf("connect to X11 display %s: %w", display, err)
	}
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-stopWatch:
		}
	}()
	defer func() {
		close(stopWatch)
		conn.Close()
	}()

	setup := xproto.Setup(conn)
	scr := setup.DefaultScreen(conn)
	w, h := int(scr.WidthInPixels), int(scr.HeightInPixels)
	if rw, rh, err := queryRandRSize(conn, scr.Root); err == nil && rw > 0 && rh > 0 {
		w, h = rw, rh
	}
	if w <= 0 || h <= 0 {
		return CaptureResult{}, fmt.Errorf("invalid X11 screen dimensions %dx%d", w, h)
	}
	if uint64(w)*uint64(h)*4 > uint64(math.MaxInt32) {
		return CaptureResult{}, fmt.Errorf("X11 screen dimensions %dx%d exceed framebuffer limit", w, h)
	}
	if err := ctx.Err(); err != nil {
		return CaptureResult{}, err
	}

	pf, err := inspectX11PixelFormat(setup, scr)
	if err != nil {
		return CaptureResult{}, err
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	backend, nonUniform, err := captureRootIntoRGBA(conn, scr.Root, w, h, img, pf)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return CaptureResult{}, ctxErr
		}
		return CaptureResult{}, err
	}

	sha, written, err := atomicWritePNG(absPath, img)
	if err != nil {
		return CaptureResult{}, err
	}
	return CaptureResult{
		Path:             absPath,
		Width:            w,
		Height:           h,
		Backend:          backend,
		NonUniformPixels: nonUniform,
		SHA256:           sha,
		Bytes:            written,
	}, nil
}

func validateOutputPath(absPath string) error {
	parent := filepath.Dir(absPath)
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("output directory is not accessible: %w", err)
	}
	if !parentInfo.IsDir() {
		return fmt.Errorf("output parent path is not a directory: %s", parent)
	}
	if info, err := os.Lstat(absPath); err == nil && info.IsDir() {
		return fmt.Errorf("output path is a directory: %s", absPath)
	}
	return nil
}

func queryRandRSize(conn *xgb.Conn, root xproto.Window) (int, int, error) {
	ext, err := xproto.QueryExtension(conn, uint16(len("RANDR")), "RANDR").Reply()
	if err != nil || !ext.Present {
		return 0, 0, fmt.Errorf("RANDR unavailable")
	}
	if err := randr.Init(conn); err != nil {
		return 0, 0, err
	}
	res, err := randr.GetScreenResourcesCurrent(conn, root).Reply()
	if err != nil {
		return 0, 0, err
	}
	for _, crtc := range res.Crtcs {
		info, err := randr.GetCrtcInfo(conn, crtc, res.ConfigTimestamp).Reply()
		if err == nil && info.Width > 0 && info.Height > 0 {
			return int(info.Width), int(info.Height), nil
		}
	}
	return 0, 0, fmt.Errorf("no active RANDR CRTC")
}

// captureRootIntoRGBA swizzles directly from the MIT-SHM mapping into dst, eliminating the redundant full-frame copy.
func captureRootIntoRGBA(conn *xgb.Conn, root xproto.Window, w, h int, dst *image.RGBA, pf x11PixelFormat) (string, bool, error) {
	if ext, err := xproto.QueryExtension(conn, uint16(len("MIT-SHM")), "MIT-SHM").Reply(); err == nil && ext.Present {
		if nonUniform, err := captureWithMITSHMInto(conn, root, w, h, dst, pf); err == nil {
			return "mit-shm", nonUniform, nil
		}
	}
	reply, err := xproto.GetImage(conn, xproto.ImageFormatZPixmap, xproto.Drawable(root), 0, 0, uint16(w), uint16(h), 0xffffffff).Reply()
	if err != nil {
		return "", false, fmt.Errorf("capture X11 root window via GetImage: %w", err)
	}
	byteSize := w * h * 4
	if len(reply.Data) < byteSize {
		return "", false, fmt.Errorf("unexpected X11 image buffer size: got %d, want at least %d", len(reply.Data), byteSize)
	}
	return "getimage", swizzleFormatAndProbeUniform(reply.Data[:byteSize], dst, w, h, pf), nil
}

// captureWithMITSHMInto copies root pixels via a private 0600 SysV shared-memory segment and swizzles
// straight into dst before detaching. IPC_RMID runs immediately after AttachChecked so SIGKILL cannot leak it.
func captureWithMITSHMInto(conn *xgb.Conn, root xproto.Window, w, h int, dst *image.RGBA, pf x11PixelFormat) (bool, error) {
	if err := mshm.Init(conn); err != nil {
		return false, err
	}
	seg, err := mshm.NewSegId(conn)
	if err != nil {
		return false, err
	}
	byteSize := w * h * 4
	shmID, err := shm.Get(shm.IPC_PRIVATE, byteSize, shm.IPC_CREAT|0o600)
	if err != nil {
		return false, fmt.Errorf("shmget: %w", err)
	}
	attached := false
	defer func() {
		if !attached {
			_ = shm.Rm(shmID)
		}
	}()
	data, err := shm.At(shmID, 0, 0)
	if err != nil {
		return false, fmt.Errorf("shmat: %w", err)
	}
	if err := mshm.AttachChecked(conn, seg, uint32(shmID), false).Check(); err != nil {
		_ = shm.Dt(data)
		return false, fmt.Errorf("MIT-SHM attach: %w", err)
	}
	attached = true
	if err := shm.Rm(shmID); err != nil {
		_ = mshm.DetachChecked(conn, seg).Check()
		_ = shm.Dt(data)
		return false, fmt.Errorf("shmctl IPC_RMID: %w", err)
	}
	defer func() {
		_ = mshm.DetachChecked(conn, seg).Check()
		_ = shm.Dt(data)
	}()
	if _, err := mshm.GetImage(conn, xproto.Drawable(root), 0, 0, uint16(w), uint16(h), 0xffffffff, xproto.ImageFormatZPixmap, seg, 0).Reply(); err != nil {
		return false, fmt.Errorf("MIT-SHM GetImage: %w", err)
	}
	if len(data) < byteSize {
		return false, fmt.Errorf("unexpected MIT-SHM buffer size: got %d, want at least %d", len(data), byteSize)
	}
	return swizzleFormatAndProbeUniform(data[:byteSize], dst, w, h, pf), nil
}

// swizzleFormatAndProbeUniform converts 32-bpp ZPixmap rows matching pf into RGBA (alpha=0xff)
// and reports whether any two pixels differ in RGB.
func swizzleFormatAndProbeUniform(src []byte, dst *image.RGBA, w, h int, pf x11PixelFormat) bool {
	if pf.layout == x11LayoutRGBX {
		return copyRGBXAndProbeUniform(src, dst, w, h)
	}
	return swizzleAndProbeUniform(src, dst, w, h, pf.msb)
}

func copyRGBXAndProbeUniform(src []byte, dst *image.RGBA, w, h int) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	stride := w * 4
	if len(src) < stride*h || len(dst.Pix) < dst.Stride*(h-1)+stride {
		return false
	}
	ref := binary.LittleEndian.Uint32(src[0:4]) & 0x00ffffff
	ref64 := uint64(ref) | (uint64(ref) << 32)
	const (
		rgbMask64 = uint64(0x00ffffff00ffffff)
		alpha64   = uint64(0xff000000ff000000)
	)
	var diff uint64
	for y := 0; y < h; y++ {
		srow := src[y*stride : (y+1)*stride]
		drow := dst.Pix[y*dst.Stride : y*dst.Stride+stride]
		i := 0
		for ; i+8 <= stride; i += 8 {
			v := binary.LittleEndian.Uint64(srow[i : i+8])
			diff |= (v & rgbMask64) ^ ref64
			binary.LittleEndian.PutUint64(drow[i:i+8], v|alpha64)
		}
		for ; i+4 <= stride; i += 4 {
			v := binary.LittleEndian.Uint32(srow[i : i+4])
			diff |= uint64((v & 0x00ffffff) ^ ref)
			binary.LittleEndian.PutUint32(drow[i:i+4], v|0xff000000)
		}
	}
	return diff != 0
}

// swizzleAndProbeUniform converts 32-bpp ZPixmap rows into RGBA (alpha=0xff) without unsafe pointer casts
// (race/checkptr safe on all architectures) and reports whether any two pixels differ in RGB.
func swizzleAndProbeUniform(src []byte, dst *image.RGBA, w, h int, msb bool) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	stride := w * 4
	if len(src) < stride*h || len(dst.Pix) < dst.Stride*(h-1)+stride {
		return false
	}
	if msb {
		r0, g0, b0 := src[1], src[2], src[3]
		var diff byte
		for y := 0; y < h; y++ {
			srow := src[y*stride : (y+1)*stride]
			drow := dst.Pix[y*dst.Stride : y*dst.Stride+stride]
			for i := 0; i < stride; i += 4 {
				r, g, b := srow[i+1], srow[i+2], srow[i+3]
				drow[i], drow[i+1], drow[i+2], drow[i+3] = r, g, b, 0xff
				diff |= (r ^ r0) | (g ^ g0) | (b ^ b0)
			}
		}
		return diff != 0
	}

	// Lane-safe little-endian SWAR64: processes 2 pixels per iteration with zero cross-lane shift bleed.
	ref := binary.LittleEndian.Uint32(src[0:4]) & 0x00ffffff
	ref64 := uint64(ref) | (uint64(ref) << 32)
	const (
		rgbMask64 = uint64(0x00ffffff00ffffff)
		alpha64   = uint64(0xff000000ff000000)
		rMask64   = uint64(0x00ff000000ff0000)
		bMask64   = uint64(0x000000ff000000ff)
		gMask64   = uint64(0x0000ff000000ff00)
	)
	var diff uint64
	for y := 0; y < h; y++ {
		srow := src[y*stride : (y+1)*stride]
		drow := dst.Pix[y*dst.Stride : y*dst.Stride+stride]
		diff |= swizzleRowLSBSWAR64(srow, drow, ref, ref64, rgbMask64, alpha64, rMask64, bMask64, gMask64)
	}
	return diff != 0
}

func swizzleRowLSBSWAR64(srow, drow []byte, ref uint32, ref64, rgbMask64, alpha64, rMask64, bMask64, gMask64 uint64) uint64 {
	var diff uint64
	n := len(srow)
	i := 0
	for ; i+8 <= n; i += 8 {
		v := binary.LittleEndian.Uint64(srow[i : i+8])
		diff |= (v & rgbMask64) ^ ref64
		out := ((v & rMask64) >> 16) | ((v & bMask64) << 16) | (v & gMask64) | alpha64
		binary.LittleEndian.PutUint64(drow[i:i+8], out)
	}
	for ; i+4 <= n; i += 4 {
		v := binary.LittleEndian.Uint32(srow[i : i+4])
		diff |= uint64((v & 0x00ffffff) ^ ref)
		drow[i] = byte(v >> 16)
		drow[i+1] = byte(v >> 8)
		drow[i+2] = byte(v)
		drow[i+3] = 0xff
	}
	return diff
}

// swizzleRectIntoFormat writes a dirty rect into dst while tracking whether any pixel differs
// from refRGB (stored in packed RGBA little-endian RGB24 format: R | G<<8 | B<<16).
// Returns (diffFromRef, rectHasMultipleColors).
func swizzleRectIntoFormat(src []byte, dst *image.RGBA, rect image.Rectangle, pf x11PixelFormat, refRGB uint32) (bool, bool) {
	rw, rh := rect.Dx(), rect.Dy()
	if rw <= 0 || rh <= 0 {
		return false, false
	}
	srcStride := rw * 4
	if len(src) < srcStride*rh {
		return false, false
	}
	if pf.layout == x11LayoutRGBX {
		ref64 := uint64(refRGB) | (uint64(refRGB) << 32)
		localRef := binary.LittleEndian.Uint32(src[0:4]) & 0x00ffffff
		localRef64 := uint64(localRef) | (uint64(localRef) << 32)
		const (
			rgbMask64 = uint64(0x00ffffff00ffffff)
			alpha64   = uint64(0xff000000ff000000)
		)
		var diffRef, diffLocal uint64
		for y := 0; y < rh; y++ {
			srow := src[y*srcStride : (y+1)*srcStride]
			o := dst.PixOffset(rect.Min.X, rect.Min.Y+y)
			drow := dst.Pix[o : o+srcStride]
			i := 0
			for ; i+8 <= srcStride; i += 8 {
				v := binary.LittleEndian.Uint64(srow[i : i+8])
				masked := v & rgbMask64
				diffRef |= masked ^ ref64
				diffLocal |= masked ^ localRef64
				binary.LittleEndian.PutUint64(drow[i:i+8], v|alpha64)
			}
			for ; i+4 <= srcStride; i += 4 {
				v := binary.LittleEndian.Uint32(srow[i : i+4])
				masked := v & 0x00ffffff
				diffRef |= uint64(masked ^ refRGB)
				diffLocal |= uint64(masked ^ localRef)
				binary.LittleEndian.PutUint32(drow[i:i+4], v|0xff000000)
			}
		}
		return diffRef != 0, diffLocal != 0
	}
	if pf.msb {
		r0, g0, b0 := byte(refRGB), byte(refRGB>>8), byte(refRGB>>16)
		lr, lg, lb := src[1], src[2], src[3]
		var diffRef, diffLocal byte
		for y := 0; y < rh; y++ {
			srow := src[y*srcStride : (y+1)*srcStride]
			o := dst.PixOffset(rect.Min.X, rect.Min.Y+y)
			drow := dst.Pix[o : o+srcStride]
			for i := 0; i < srcStride; i += 4 {
				r, g, b := srow[i+1], srow[i+2], srow[i+3]
				drow[i], drow[i+1], drow[i+2], drow[i+3] = r, g, b, 0xff
				diffRef |= (r ^ r0) | (g ^ g0) | (b ^ b0)
				diffLocal |= (r ^ lr) | (g ^ lg) | (b ^ lb)
			}
		}
		return diffRef != 0, diffLocal != 0
	}
	// LSB BGRX: convert refRGB (0x00BBGGRR) to source BGRX order (0x00RRGGBB).
	srcRef := ((refRGB & 0x00ff0000) >> 16) | ((refRGB & 0x000000ff) << 16) | (refRGB & 0x0000ff00)
	srcRef64 := uint64(srcRef) | (uint64(srcRef) << 32)
	localRef := binary.LittleEndian.Uint32(src[0:4]) & 0x00ffffff
	localRef64 := uint64(localRef) | (uint64(localRef) << 32)
	const (
		rgbMask64 = uint64(0x00ffffff00ffffff)
		alpha64   = uint64(0xff000000ff000000)
		rMask64   = uint64(0x00ff000000ff0000)
		bMask64   = uint64(0x000000ff000000ff)
		gMask64   = uint64(0x0000ff000000ff00)
	)
	var diffRef, diffLocal uint64
	for y := 0; y < rh; y++ {
		srow := src[y*srcStride : (y+1)*srcStride]
		o := dst.PixOffset(rect.Min.X, rect.Min.Y+y)
		drow := dst.Pix[o : o+srcStride]
		i := 0
		for ; i+8 <= srcStride; i += 8 {
			v := binary.LittleEndian.Uint64(srow[i : i+8])
			masked := v & rgbMask64
			diffRef |= masked ^ srcRef64
			diffLocal |= masked ^ localRef64
			out := ((v & rMask64) >> 16) | ((v & bMask64) << 16) | (v & gMask64) | alpha64
			binary.LittleEndian.PutUint64(drow[i:i+8], out)
		}
		for ; i+4 <= srcStride; i += 4 {
			v := binary.LittleEndian.Uint32(srow[i : i+4])
			masked := v & 0x00ffffff
			diffRef |= uint64(masked ^ srcRef)
			diffLocal |= uint64(masked ^ localRef)
			drow[i] = byte(v >> 16)
			drow[i+1] = byte(v >> 8)
			drow[i+2] = byte(v)
			drow[i+3] = 0xff
		}
	}
	return diffRef != 0, diffLocal != 0
}

func swizzleRectInto(src []byte, dst *image.RGBA, rect image.Rectangle, msb bool) {
	pf := x11PixelFormat{layout: x11LayoutBGRX, msb: msb, scanlinePad: 32}
	if msb {
		pf.layout = x11LayoutXRGB
	}
	_, _ = swizzleRectIntoFormat(src, dst, rect, pf, 0)
}

func probeUniformRGBA(img *image.RGBA) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return false
	}
	stride := w * 4
	ref := binary.LittleEndian.Uint32(img.Pix[0:4]) & 0x00ffffff
	ref64 := uint64(ref) | (uint64(ref) << 32)
	const rgbMask64 = uint64(0x00ffffff00ffffff)
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+stride]
		i := 0
		for ; i+8 <= stride; i += 8 {
			if (binary.LittleEndian.Uint64(row[i:i+8]) & rgbMask64) != ref64 {
				return true
			}
		}
		for ; i+4 <= stride; i += 4 {
			if (binary.LittleEndian.Uint32(row[i:i+4]) & 0x00ffffff) != ref {
				return true
			}
		}
	}
	return false
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// atomicWritePNG encodes img as PNG (BestSpeed) directly to a temp file while streaming SHA-256 and byte count,
// then atomically replaces absPath (preserving symlink targets without mutating them).
func atomicWritePNG(absPath string, img *image.RGBA) (string, int64, error) {
	temp, err := os.CreateTemp(filepath.Dir(absPath), ".agentscreen-png-*")
	if err != nil {
		return "", 0, err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)

	hasher := sha256.New()
	cw := &countingWriter{w: io.MultiWriter(temp, hasher)}
	bw := bufio.NewWriterSize(cw, 64*1024)
	encoder := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: x11PNGBufferPool}
	if err := encoder.Encode(bw, img); err != nil {
		_ = temp.Close()
		return "", 0, fmt.Errorf("encode screenshot PNG: %w", err)
	}
	if err := bw.Flush(); err != nil {
		_ = temp.Close()
		return "", 0, err
	}
	if err := temp.Close(); err != nil {
		return "", 0, err
	}
	// Match standard file creation mode (0644 &^ umask) without mutating process-wide umask.
	_ = os.Chmod(tempName, 0o644&^cachedProcessUmask())
	if err := os.Rename(tempName, absPath); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hasher.Sum(nil)), cw.n, nil
}

func atomicWriteFile(absPath string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(absPath), ".agentscreen-png-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)

	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tempName, 0o644&^cachedProcessUmask())
	return os.Rename(tempName, absPath)
}

func cachedProcessUmask() os.FileMode {
	umaskOnce.Do(func() {
		cachedUmask = readProcessUmask()
	})
	return cachedUmask
}

func readProcessUmask() os.FileMode {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0o022
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "Umask:"); ok {
			parsed, err := strconv.ParseUint(strings.TrimSpace(value), 8, 32)
			if err == nil {
				return os.FileMode(parsed & 0o777)
			}
		}
	}
	return 0o022
}
