package winmonitor

import (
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
