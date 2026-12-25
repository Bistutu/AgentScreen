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

// Capture captures monitor to output using a single DIB buffer (in-place BGRA->RGBA),
// buffered BestSpeed PNG encoding, and single-pass streaming SHA-256 hashing.
func Capture(monitor Monitor, output string) (CaptureResult, error) {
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
	dc, _, err := getDC.Call(0)
	if dc == 0 {
		return CaptureResult{}, fmt.Errorf("open the desktop pixel source: %w", err)
	}
	defer releaseDC.Call(0, dc)
	buffer, _, err := compatibleDC.Call(dc)
	if buffer == 0 {
		return CaptureResult{}, fmt.Errorf("allocate screenshot context: %w", err)
	}
	defer deleteDC.Call(buffer)
	header := bitmapInfo{Size: uint32(unsafe.Sizeof(bitmapInfo{})), Width: width, Height: -height, Planes: 1, Bits: 32}
	var bits unsafe.Pointer
	bitmap, _, err := createDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return CaptureResult{}, fmt.Errorf("allocate screenshot pixels: %w", err)
	}
	defer deleteObject.Call(bitmap)
	original, _, err := selectObject.Call(buffer, bitmap)
	if original == 0 || original == ^uintptr(0) {
		return CaptureResult{}, fmt.Errorf("select screenshot bitmap: %w", err)
	}
	defer selectObject.Call(buffer, original)
	// SRCCOPY | CAPTUREBLT captures DWM-composited layered windows (Chromium, Electron, WinUI).
	const sourceCopyCaptureBlt = 0x00CC0020 | 0x40000000
	ok, _, err := bitBlt.Call(buffer, 0, 0, uintptr(width), uintptr(height), dc,
		uintptr(uint32(monitor.Bounds.Left)), uintptr(uint32(monitor.Bounds.Top)), sourceCopyCaptureBlt)
	if ok == 0 {
		return CaptureResult{}, fmt.Errorf("capture the virtual display: %w", err)
	}
	gdiFlush.Call()
	if err := verifyMonitorUnchanged(monitor, false); err != nil {
		return CaptureResult{}, fmt.Errorf("virtual display changed during capture")
	}

	byteSize := int(width) * int(height) * 4
	raw := unsafe.Slice((*byte)(bits), byteSize)
	nonUniform := false
	var r0, g0, b0 byte
	if byteSize >= 4 {
		r0, g0, b0 = raw[2], raw[1], raw[0]
	}
	for offset := 0; offset < byteSize; offset += 4 {
		b, g, r := raw[offset], raw[offset+1], raw[offset+2]
		if !nonUniform && (r != r0 || g != g0 || b != b0) {
			nonUniform = true
		}
		raw[offset] = r
		raw[offset+1] = g
		raw[offset+2] = b
		raw[offset+3] = 255
	}
	img := &image.NRGBA{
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
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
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
