package winmonitor

import (
	"fmt"
	"syscall"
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

var (
	user32          = syscall.NewLazyDLL("user32.dll")
	setDPI          = user32.NewProc("SetProcessDpiAwarenessContext")
	enumMonitors    = user32.NewProc("EnumDisplayMonitors")
	getMonitorInfo  = user32.NewProc("GetMonitorInfoW")
	enumDevices     = user32.NewProc("EnumDisplayDevicesW")
	enumWindows     = user32.NewProc("EnumWindows")
	getWindowPID    = user32.NewProc("GetWindowThreadProcessId")
	isWindowVisible = user32.NewProc("IsWindowVisible")
	isIconic        = user32.NewProc("IsIconic")
	getWindowRect   = user32.NewProc("GetWindowRect")
	setWindowPos    = user32.NewProc("SetWindowPos")
	getDC           = user32.NewProc("GetDC")
	releaseDC       = user32.NewProc("ReleaseDC")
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

	monitors := make([]Monitor, 0)
	cb := syscall.NewCallback(func(handle, dc, bounds, data uintptr) uintptr {
		info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
		ok, _, _ := getMonitorInfo.Call(handle, uintptr(unsafe.Pointer(&info)))
		if ok != 0 {
			name := syscall.UTF16ToString(info.Device[:])
			adapter := adapters[name]
			description := syscall.UTF16ToString(adapter.Description[:])
			monitors = append(monitors, Monitor{
				Device: name, Adapter: description, Bounds: info.Bounds, WorkArea: info.WorkArea,
				Primary:           info.Flags&1 != 0,
				RecognizedVirtual: recognizedAdapter(syscall.UTF16ToString(adapter.ID[:]), description),
			})
		}
		return 1
	})
	ok, _, err := enumMonitors.Call(0, 0, cb, 0)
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

func Move(monitor Monitor, pid uint32, index int) error {
	var windows []uintptr
	cb := syscall.NewCallback(func(window, data uintptr) uintptr {
		var owner uint32
		getWindowPID.Call(window, uintptr(unsafe.Pointer(&owner)))
		if owner != pid {
			return 1
		}
		visible, _, _ := isWindowVisible.Call(window)
		minimized, _, _ := isIconic.Call(window)
		if visible != 0 && minimized == 0 {
			windows = append(windows, window)
		}
		return 1
	})
	enumWindows.Call(cb, 0)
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
	width, height := original.Width(), original.Height()
	area := monitor.WorkArea
	if width <= 0 || height <= 0 || width > area.Width() || height > area.Height() {
		return fmt.Errorf("resize the window to fit the selected display")
	}
	x := area.Left + (area.Width()-width)/2
	y := area.Top + (area.Height()-height)/2
	current, monitorErr := Virtual(monitor.Device)
	if monitorErr != nil || current.Bounds != monitor.Bounds || current.WorkArea != area {
		return fmt.Errorf("virtual display changed before moving the window")
	}
	const flags = 0x1 | 0x4 | 0x10 // NOSIZE | NOZORDER | NOACTIVATE
	ok, _, err = setWindowPos.Call(window, 0, uintptr(x), uintptr(y), 0, 0, flags)
	if ok == 0 {
		return fmt.Errorf("move window: %w", err)
	}
	var moved Rect
	ok, _, _ = getWindowRect.Call(window, uintptr(unsafe.Pointer(&moved)))
	if ok == 0 || moved.Left < area.Left || moved.Right > area.Right || moved.Top < area.Top || moved.Bottom > area.Bottom {
		setWindowPos.Call(window, 0, uintptr(original.Left), uintptr(original.Top), 0, 0, flags)
		return fmt.Errorf("window did not move fully inside the virtual display")
	}
	return nil
}
