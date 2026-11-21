package winmonitor

import (
	"runtime"
	"testing"
	"unsafe"
)

func TestWin32StructureSizes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		got, want uintptr
	}{
		{"RECT", unsafe.Sizeof(Rect{}), 16},
		{"MONITORINFOEXW", unsafe.Sizeof(monitorInfo{}), 104},
		{"DISPLAY_DEVICEW", unsafe.Sizeof(displayDevice{}), 840},
		{"BITMAPINFOHEADER", unsafe.Sizeof(bitmapInfo{}), 40},
	} {
		if tc.got != tc.want {
			t.Errorf("%s size is %d bytes, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestBitBltCopiesKnownPixels(t *testing.T) {
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	source, input := memoryDC(t)
	destination, output := memoryDC(t)
	*input = [4]byte{104, 142, 38, 0}
	const sourceCopy = 0x00CC0020
	ok, _, err := bitBlt.Call(destination, 0, 0, 1, 1, source, 0, 0, sourceCopy)
	if ok == 0 {
		t.Fatalf("copy known bitmap pixel: %v", err)
	}
	if flushed, _, err := gdiFlush.Call(); flushed == 0 {
		t.Fatalf("flush the GDI copy: %v", err)
	}
	if *output != *input {
		t.Errorf("copied BGRA pixel is %v, want %v", *output, *input)
	}
}

func memoryDC(t *testing.T) (uintptr, *[4]byte) {
	t.Helper()
	dc, _, err := compatibleDC.Call(0)
	if dc == 0 {
		t.Fatalf("open a memory device context: %v", err)
	}
	t.Cleanup(func() { deleteDC.Call(dc) })
	header := bitmapInfo{Size: uint32(unsafe.Sizeof(bitmapInfo{})), Width: 1, Height: -1, Planes: 1, Bits: 32}
	var bits unsafe.Pointer
	bitmap, _, err := createDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		t.Fatalf("allocate a one-pixel bitmap: %v", err)
	}
	t.Cleanup(func() { deleteObject.Call(bitmap) })
	original, _, err := selectObject.Call(dc, bitmap)
	if original == 0 || original == ^uintptr(0) {
		t.Fatalf("select the bitmap: %v", err)
	}
	t.Cleanup(func() { selectObject.Call(dc, original) })
	return dc, (*[4]byte)(bits)
}
