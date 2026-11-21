package winmonitor

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	gdi          = syscall.NewLazyDLL("gdi32.dll")
	displayDC    = gdi.NewProc("CreateDCW")
	deviceCaps   = gdi.NewProc("GetDeviceCaps")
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

func Screenshot(monitor Monitor, output string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	width, height := monitor.Bounds.Width(), monitor.Bounds.Height()
	if width < 1 || height < 1 || int64(width)*int64(height) > 3840*2160 {
		return fmt.Errorf("use a virtual display with at most 8.3 million pixels")
	}
	device, err := syscall.UTF16PtrFromString(monitor.Device)
	if err != nil {
		return err
	}
	dc, _, err := displayDC.Call(uintptr(unsafe.Pointer(device)), uintptr(unsafe.Pointer(device)), 0, 0)
	if dc == 0 {
		return fmt.Errorf("open the virtual display pixel source: %w", err)
	}
	defer deleteDC.Call(dc)
	const horizontalPixels, verticalPixels = 8, 10
	sourceWidth, _, _ := deviceCaps.Call(dc, horizontalPixels)
	sourceHeight, _, _ := deviceCaps.Call(dc, verticalPixels)
	if sourceWidth != uintptr(width) || sourceHeight != uintptr(height) {
		return fmt.Errorf("the virtual display pixel source reported %dx%d; expected %dx%d", sourceWidth, sourceHeight, width, height)
	}
	buffer, _, err := compatibleDC.Call(dc)
	if buffer == 0 {
		return fmt.Errorf("allocate screenshot context: %w", err)
	}
	defer deleteDC.Call(buffer)
	header := bitmapInfo{Size: uint32(unsafe.Sizeof(bitmapInfo{})), Width: width, Height: -height, Planes: 1, Bits: 32}
	var bits unsafe.Pointer
	bitmap, _, err := createDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return fmt.Errorf("allocate screenshot pixels: %w", err)
	}
	defer deleteObject.Call(bitmap)
	original, _, err := selectObject.Call(buffer, bitmap)
	if original == 0 || original == ^uintptr(0) {
		return fmt.Errorf("select screenshot bitmap: %w", err)
	}
	defer selectObject.Call(buffer, original)
	const sourceCopy, captureLayered = 0x00CC0020, 0x40000000
	ok, _, err := bitBlt.Call(buffer, 0, 0, uintptr(width), uintptr(height), dc, 0, 0, sourceCopy|captureLayered)
	if ok == 0 {
		return fmt.Errorf("capture the virtual display: %w", err)
	}
	gdiFlush.Call()
	current, monitorErr := Virtual(monitor.Device)
	if monitorErr != nil || current.Bounds != monitor.Bounds {
		return fmt.Errorf("virtual display changed during capture")
	}

	copy := image.NewNRGBA(image.Rect(0, 0, int(width), int(height)))
	raw := unsafe.Slice((*byte)(bits), len(copy.Pix))
	for offset := 0; offset < len(raw); offset += 4 {
		copy.Pix[offset] = raw[offset+2]
		copy.Pix[offset+1] = raw[offset+1]
		copy.Pix[offset+2] = raw[offset]
		copy.Pix[offset+3] = 255
	}
	temp, err := os.CreateTemp(filepath.Dir(output), ".sideframe-*.png")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	writeErr := png.Encode(temp, copy)
	closeErr := temp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp.Name(), output)
}
