package winmonitor

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// CaptureResult describes a saved Windows virtual-display screenshot without transferring pixel buffers over JSON.
type CaptureResult struct {
	Path             string `json:"path"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	SHA256           string `json:"sha256,omitempty"`
	Bytes            int64  `json:"bytes,omitempty"`
	NonUniformPixels bool   `json:"nonUniformPixels"`
}

var (
	gdi          = syscall.NewLazyDLL("gdi32.dll")
	compatibleDC = gdi.NewProc("CreateCompatibleDC")
	createDIB    = gdi.NewProc("CreateDIBSection")
	selectObject = gdi.NewProc("SelectObject")
	deleteDC     = gdi.NewProc("DeleteDC")
	deleteObject = gdi.NewProc("DeleteObject")
	bitBlt       = gdi.NewProc("BitBlt")
	gdiFlush     = gdi.NewProc("GdiFlush")
)

type bitmapInfo struct {
	Size         uint32
	Width        int32
	Height       int32
	Planes       uint16
	Bits         uint16
	Compression  uint32
	ImageSize    uint32
	PixelsPerMX  int32
	PixelsPerMY  int32
	ColorsUsed   uint32
	ColorsNeeded uint32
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

// Screenshot captures monitor to output while keeping the legacy error-only signature.
func Screenshot(monitor Monitor, output string) error {
	_, err := Capture(monitor, output)
	return err
}

type winPNGBufPool struct {
	pool sync.Pool
}

func (p *winPNGBufPool) Get() *png.EncoderBuffer {
	if b, ok := p.pool.Get().(*png.EncoderBuffer); ok {
		return b
	}
	return nil
}

func (p *winPNGBufPool) Put(b *png.EncoderBuffer) {
	if b != nil {
		p.pool.Put(b)
	}
}

var winPNGBufferPool png.EncoderBufferPool = &winPNGBufPool{}

type dibSurface struct {
	mu       sync.Mutex
	dc       uintptr
	bitmap   uintptr
	origObj  uintptr
	bits     unsafe.Pointer
	width    int32
	height   int32
	byteSize int
}

var globalDIBSurface dibSurface

func (s *dibSurface) ensureLocked(screenDC uintptr, width, height int32) error {
	if s.dc != 0 && s.bitmap != 0 && s.bits != nil && s.width == width && s.height == height {
		return nil
	}
	s.releaseLocked()
	buffer, _, err := compatibleDC.Call(screenDC)
	if buffer == 0 {
		return fmt.Errorf("allocate screenshot context: %w", err)
	}
	header := bitmapInfo{Size: uint32(unsafe.Sizeof(bitmapInfo{})), Width: width, Height: -height, Planes: 1, Bits: 32}
	var bits unsafe.Pointer
	bitmap, _, err := createDIB.Call(screenDC, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		_, _, _ = deleteDC.Call(buffer)
		return fmt.Errorf("allocate screenshot pixels: %w", err)
	}
	original, _, err := selectObject.Call(buffer, bitmap)
	if original == 0 || original == ^uintptr(0) {
		_, _, _ = deleteObject.Call(bitmap)
		_, _, _ = deleteDC.Call(buffer)
		return fmt.Errorf("select screenshot bitmap: %w", err)
	}
	s.dc = buffer
	s.bitmap = bitmap
	s.origObj = original
	s.bits = bits
	s.width = width
	s.height = height
	s.byteSize = int(width) * int(height) * 4
	return nil
}

func (s *dibSurface) releaseLocked() {
	if s.dc != 0 && s.origObj != 0 {
		_, _, _ = selectObject.Call(s.dc, s.origObj)
		s.origObj = 0
	}
	if s.bitmap != 0 {
		_, _, _ = deleteObject.Call(s.bitmap)
		s.bitmap = 0
	}
	if s.dc != 0 {
		_, _, _ = deleteDC.Call(s.dc)
		s.dc = 0
	}
	s.bits = nil
	s.width = 0
	s.height = 0
	s.byteSize = 0
}

// Capture captures monitor to output reusing a persistent CompatibleDC + DIBSection,
// in-place SWAR64 BGRA->RGBA conversion, pooled BestSpeed PNG encoding, and streaming SHA-256.
func Capture(monitor Monitor, output string) (CaptureResult, error) {
	if err := assertVirtualMonitor(monitor); err != nil {
		return CaptureResult{}, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	absPath, err := filepath.Abs(output)
	if err != nil {
		return CaptureResult{}, err
	}
	if err := validateOutputPath(absPath); err != nil {
		return CaptureResult{}, err
	}
	width, height := monitor.Bounds.Width(), monitor.Bounds.Height()
	if width < 1 || height < 1 || int64(width)*int64(height) > 3840*2160 {
		return CaptureResult{}, fmt.Errorf("use a virtual display with at most 8.3 million pixels")
	}

	globalDIBSurface.mu.Lock()
	defer globalDIBSurface.mu.Unlock()

	dc, _, err := getDC.Call(0)
	if dc == 0 {
		return CaptureResult{}, fmt.Errorf("open the desktop pixel source: %w", err)
	}
	if err := globalDIBSurface.ensureLocked(dc, width, height); err != nil {
		_, _, _ = releaseDC.Call(0, dc)
		return CaptureResult{}, err
	}
	// SRCCOPY | CAPTUREBLT captures DWM-composited layered windows (Chromium, Electron, WinUI).
	// Canonical sign-extension for negative virtual-desktop coordinates on 64-bit Windows.
	const sourceCopyCaptureBlt = 0x00CC0020 | 0x40000000
	ok, _, err := bitBlt.Call(globalDIBSurface.dc, 0, 0, uintptr(width), uintptr(height), dc,
		uintptr(monitor.Bounds.Left), uintptr(monitor.Bounds.Top), sourceCopyCaptureBlt)
	_, _, _ = releaseDC.Call(0, dc)
	if ok == 0 {
		return CaptureResult{}, fmt.Errorf("capture the virtual display: %w", err)
	}
	gdiFlush.Call()
	if err := verifyMonitorUnchanged(monitor, false); err != nil {
		return CaptureResult{}, fmt.Errorf("virtual display changed during capture")
	}

	raw := unsafe.Slice((*byte)(globalDIBSurface.bits), globalDIBSurface.byteSize)
	nonUniform := swizzleBGRAToRGBAInPlaceSWAR64(raw)
	img := &image.RGBA{
		Pix:    raw,
		Stride: int(width) * 4,
		Rect:   image.Rect(0, 0, int(width), int(height)),
	}

	temp, err := os.CreateTemp(filepath.Dir(absPath), ".agentscreen-*.png")
	if err != nil {
		return CaptureResult{}, err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)

	hasher := sha256.New()
	counter := &countingWriter{w: io.MultiWriter(temp, hasher)}
	bufWriter := bufio.NewWriterSize(counter, 64*1024)
	encoder := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: winPNGBufferPool}
	writeErr := encoder.Encode(bufWriter, img)
	flushErr := bufWriter.Flush()
	closeErr := temp.Close()
	if writeErr != nil {
		return CaptureResult{}, writeErr
	}
	if flushErr != nil {
		return CaptureResult{}, flushErr
	}
	if closeErr != nil {
		return CaptureResult{}, closeErr
	}
	if err := os.Rename(tempName, absPath); err != nil {
		return CaptureResult{}, err
	}
	return CaptureResult{
		Path:             absPath,
		Width:            int(width),
		Height:           int(height),
		SHA256:           hex.EncodeToString(hasher.Sum(nil)),
		Bytes:            counter.n,
		NonUniformPixels: nonUniform,
	}, nil
}
