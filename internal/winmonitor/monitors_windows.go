package winmonitor

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type monitorInfo struct {
	Size     uint32
	Bounds   Rect
	WorkArea Rect
	Flags    uint32
	Device   [32]uint16
}

type displayDevice struct {
	Size         uint32
	Name         [32]uint16
	Description  [128]uint16
	Flags        uint32
	ID           [128]uint16
	RegistryPath [128]uint16
}

const (
	dwmwaExtendedFrameBounds = 9
	dwmwaCloaked             = 14
	monitorDefaultToNull     = 0
)

var (
	user32                = syscall.NewLazyDLL("user32.dll")
	setDPI                = user32.NewProc("SetProcessDpiAwarenessContext")
	enumMonitors          = user32.NewProc("EnumDisplayMonitors")
	getMonitorInfo        = user32.NewProc("GetMonitorInfoW")
	monitorFromRect       = user32.NewProc("MonitorFromRect")
	enumDevices           = user32.NewProc("EnumDisplayDevicesW")
	enumWindows           = user32.NewProc("EnumWindows")
	getWindowPID          = user32.NewProc("GetWindowThreadProcessId")
	isWindowVisible       = user32.NewProc("IsWindowVisible")
	isIconic              = user32.NewProc("IsIconic")
	getWindowRect         = user32.NewProc("GetWindowRect")
	setWindowPos          = user32.NewProc("SetWindowPos")
	getDC                 = user32.NewProc("GetDC")
	releaseDC             = user32.NewProc("ReleaseDC")
	dwmapi                = syscall.NewLazyDLL("dwmapi.dll")
	dwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")

	enumMonitorsMu       sync.Mutex
	enumMonitorsOnce     sync.Once
	enumMonitorsCallback uintptr
	enumMonitorsAdapters map[string]displayDevice
	enumMonitorsResult   []Monitor

	enumWindowsMu       sync.Mutex
	enumWindowsOnce     sync.Once
	enumWindowsCallback uintptr
	enumWindowsPID      uint32
	enumWindowsResult   []uintptr
)

func EnableDesktopPixels() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is (HANDLE)-4.
	if setDPI.Find() == nil {
		_, _, _ = setDPI.Call(^uintptr(3))
	}
}

func List() ([]Monitor, error) {
	adapters := make(map[string]displayDevice)
	for index := uintptr(0); ; index++ {
		device := displayDevice{Size: uint32(unsafe.Sizeof(displayDevice{}))}
		ok, _, _ := enumDevices.Call(0, index, uintptr(unsafe.Pointer(&device)), 0)
		if ok == 0 {
			break
		}
		adapters[syscall.UTF16ToString(device.Name[:])] = device
	}

	enumMonitorsOnce.Do(func() {
		enumMonitorsCallback = syscall.NewCallback(func(handle, dc, bounds, data uintptr) uintptr {
			info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
			ok, _, _ := getMonitorInfo.Call(handle, uintptr(unsafe.Pointer(&info)))
			if ok != 0 {
				name := syscall.UTF16ToString(info.Device[:])
				adapter := enumMonitorsAdapters[name]
				description := syscall.UTF16ToString(adapter.Description[:])
				enumMonitorsResult = append(enumMonitorsResult, Monitor{
					Device: name, Adapter: description, Bounds: info.Bounds, WorkArea: info.WorkArea,
					Primary:           info.Flags&1 != 0,
					RecognizedVirtual: recognizedAdapter(syscall.UTF16ToString(adapter.ID[:]), description),
				})
			}
			return 1
		})
	})

	enumMonitorsMu.Lock()
	enumMonitorsAdapters = adapters
	enumMonitorsResult = make([]Monitor, 0)
	ok, _, err := enumMonitors.Call(0, 0, enumMonitorsCallback, 0)
	monitors := enumMonitorsResult
	enumMonitorsAdapters = nil
	enumMonitorsResult = nil
	enumMonitorsMu.Unlock()

	if ok == 0 {
		return nil, fmt.Errorf("enumerate active displays: %w", err)
	}
	return monitors, nil
}

func Virtual(device string) (Monitor, error) {
	displays, err := List()
	if err != nil {
		return Monitor{}, err
	}
	return selectVirtual(displays, device)
}

// verifyMonitorUnchanged confirms the target HMONITOR still matches expected bounds
// without repeating full EnumDisplayDevicesW + EnumDisplayMonitors enumeration.
func verifyMonitorUnchanged(monitor Monitor, checkWorkArea bool) error {
	if monitorFromRect.Find() != nil {
		current, err := Virtual(monitor.Device)
		if err != nil || current.Bounds != monitor.Bounds || (checkWorkArea && current.EffectiveWorkArea() != monitor.EffectiveWorkArea()) {
			return fmt.Errorf("virtual display changed")
		}
		return nil
	}
	bounds := monitor.Bounds
	hm, _, _ := monitorFromRect.Call(uintptr(unsafe.Pointer(&bounds)), monitorDefaultToNull)
	if hm == 0 {
		return fmt.Errorf("virtual display is no longer active")
	}
	info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, _ := getMonitorInfo.Call(hm, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return fmt.Errorf("virtual display metadata unavailable")
	}
	liveArea := info.WorkArea
	if !liveArea.valid() {
		liveArea = info.Bounds
	}
	if !strings.EqualFold(syscall.UTF16ToString(info.Device[:]), monitor.Device) ||
		info.Flags&1 != 0 ||
		info.Bounds != monitor.Bounds ||
		(checkWorkArea && liveArea != monitor.EffectiveWorkArea()) {
		return fmt.Errorf("virtual display changed")
	}
	return nil
}

func isWindowCloaked(window uintptr) bool {
	if dwmGetWindowAttribute.Find() != nil {
		return false
	}
	var cloaked uint32
	hr, _, _ := dwmGetWindowAttribute.Call(window, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	return hr == 0 && cloaked != 0
}

func visibleFrameBounds(window uintptr, fallback Rect) Rect {
	if dwmGetWindowAttribute.Find() != nil {
		return fallback
	}
	var frame Rect
	hr, _, _ := dwmGetWindowAttribute.Call(window, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&frame)), unsafe.Sizeof(frame))
	if hr == 0 && frame.valid() {
		return frame
	}
	return fallback
}

func Move(monitor Monitor, pid uint32, index int) error {
	enumWindowsOnce.Do(func() {
		enumWindowsCallback = syscall.NewCallback(func(window, data uintptr) uintptr {
			var owner uint32
			getWindowPID.Call(window, uintptr(unsafe.Pointer(&owner)))
			if owner != enumWindowsPID {
				return 1
			}
			visible, _, _ := isWindowVisible.Call(window)
			minimized, _, _ := isIconic.Call(window)
			if visible != 0 && minimized == 0 && !isWindowCloaked(window) {
				enumWindowsResult = append(enumWindowsResult, window)
			}
			return 1
		})
	})

	enumWindowsMu.Lock()
	enumWindowsPID = pid
	enumWindowsResult = nil
	enumOK, _, enumErr := enumWindows.Call(enumWindowsCallback, 0)
	windows := enumWindowsResult
	enumWindowsResult = nil
	enumWindowsMu.Unlock()

	if enumOK == 0 {
		return fmt.Errorf("enumerate desktop windows: %w", enumErr)
	}

	if index == -1 && len(windows) == 1 {
		index = 0
	}
	if index < 0 || index >= len(windows) {
		return fmt.Errorf("PID %d has %d visible windows; supply a zero-based window index", pid, len(windows))
	}

	window := windows[index]
	var original Rect
	ok, _, err := getWindowRect.Call(window, uintptr(unsafe.Pointer(&original)))
	if ok == 0 {
		return fmt.Errorf("read window bounds: %w", err)
	}
	// Align using DWM extended frame bounds so invisible Windows 10/11 resize borders don't reject or skew centering.
	visible := visibleFrameBounds(window, original)
	width, height := visible.Width(), visible.Height()
	area := monitor.EffectiveWorkArea()
	if width <= 0 || height <= 0 || width > area.Width() || height > area.Height() {
		return fmt.Errorf("resize the window to fit the selected display")
	}
	padLeft := visible.Left - original.Left
	padTop := visible.Top - original.Top
	x := area.Left + (area.Width()-width)/2 - padLeft
	y := area.Top + (area.Height()-height)/2 - padTop
	if err := verifyMonitorUnchanged(monitor, true); err != nil {
		return fmt.Errorf("virtual display changed before moving the window")
	}
	const flags = 0x1 | 0x4 | 0x10 // NOSIZE | NOZORDER | NOACTIVATE
	// Canonical sign-extension for negative virtual-desktop coordinates on 64-bit Windows.
	ok, _, err = setWindowPos.Call(window, 0, uintptr(x), uintptr(y), 0, 0, flags)
	if ok == 0 {
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			return fmt.Errorf("move window: access denied (target process may be elevated)")
		}
		return fmt.Errorf("move window: %w", err)
	}
	// Cross-DPI settle/retry (3x25ms) to allow Per-Monitor V2 DPI frame adjustments to finish.
	landed := false
	for attempt := 0; attempt < 3; attempt++ {
		var movedOuter Rect
		ok, _, _ = getWindowRect.Call(window, uintptr(unsafe.Pointer(&movedOuter)))
		moved := visibleFrameBounds(window, movedOuter)
		if ok != 0 && moved.Left >= area.Left && moved.Right <= area.Right && moved.Top >= area.Top && moved.Bottom <= area.Bottom {
			landed = true
			break
		}
		if attempt < 2 {
			time.Sleep(25 * time.Millisecond)
			_, _, _ = setWindowPos.Call(window, 0, uintptr(x), uintptr(y), 0, 0, flags)
		}
	}
	if !landed {
		_, _, _ = setWindowPos.Call(window, 0, uintptr(original.Left), uintptr(original.Top), 0, 0, flags)
		return fmt.Errorf("window did not move fully inside the virtual display")
	}
	return nil
}
