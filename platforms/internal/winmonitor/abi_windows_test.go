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

func TestWin32StructureOffsets(t *testing.T) {
	var r Rect
	var mi monitorInfo
	var dd displayDevice
	var bi bitmapInfo
	for _, tc := range []struct {
		name      string
		got, want uintptr
	}{
		{"RECT.Left", unsafe.Offsetof(r.Left), 0},
		{"RECT.Top", unsafe.Offsetof(r.Top), 4},
		{"RECT.Right", unsafe.Offsetof(r.Right), 8},
		{"RECT.Bottom", unsafe.Offsetof(r.Bottom), 12},
		{"MONITORINFOEXW.cbSize", unsafe.Offsetof(mi.Size), 0},
		{"MONITORINFOEXW.rcMonitor", unsafe.Offsetof(mi.Bounds), 4},
		{"MONITORINFOEXW.rcWork", unsafe.Offsetof(mi.WorkArea), 20},
		{"MONITORINFOEXW.dwFlags", unsafe.Offsetof(mi.Flags), 36},
		{"MONITORINFOEXW.szDevice", unsafe.Offsetof(mi.Device), 40},
		{"DISPLAY_DEVICEW.cb", unsafe.Offsetof(dd.Size), 0},
		{"DISPLAY_DEVICEW.DeviceName", unsafe.Offsetof(dd.Name), 4},
		{"DISPLAY_DEVICEW.DeviceString", unsafe.Offsetof(dd.Description), 68},
		{"DISPLAY_DEVICEW.StateFlags", unsafe.Offsetof(dd.Flags), 324},
		{"DISPLAY_DEVICEW.DeviceID", unsafe.Offsetof(dd.ID), 328},
		{"DISPLAY_DEVICEW.DeviceKey", unsafe.Offsetof(dd.RegistryPath), 584},
		{"BITMAPINFOHEADER.biSize", unsafe.Offsetof(bi.Size), 0},
		{"BITMAPINFOHEADER.biWidth", unsafe.Offsetof(bi.Width), 4},
		{"BITMAPINFOHEADER.biHeight", unsafe.Offsetof(bi.Height), 8},
		{"BITMAPINFOHEADER.biPlanes", unsafe.Offsetof(bi.Planes), 12},
		{"BITMAPINFOHEADER.biBitCount", unsafe.Offsetof(bi.Bits), 14},
		{"BITMAPINFOHEADER.biCompression", unsafe.Offsetof(bi.Compression), 16},
		{"BITMAPINFOHEADER.biSizeImage", unsafe.Offsetof(bi.ImageSize), 20},
		{"BITMAPINFOHEADER.biXPelsPerMeter", unsafe.Offsetof(bi.PixelsPerMX), 24},
		{"BITMAPINFOHEADER.biYPelsPerMeter", unsafe.Offsetof(bi.PixelsPerMY), 28},
		{"BITMAPINFOHEADER.biClrUsed", unsafe.Offsetof(bi.ColorsUsed), 32},
		{"BITMAPINFOHEADER.biClrImportant", unsafe.Offsetof(bi.ColorsNeeded), 36},
	} {
		if tc.got != tc.want {
			t.Errorf("%s offset is %d bytes, want %d", tc.name, tc.got, tc.want)
		}
	}
}
