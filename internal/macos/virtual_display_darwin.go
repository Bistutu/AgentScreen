//go:build darwin

package macos

import (
	"context"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/safety"
	"github.com/Bistutu/AgentScreen/internal/service"
	"github.com/ebitengine/purego/objc"
)

const (
	virtualDisplayVendorID  = uint32(0x4153) // "AS"
	virtualDisplayProductID = uint32(0x0101)
	reconfigTimeout         = 4500 * time.Millisecond
)

func init() {
	service.RegisterDarwinFactory(func(clock displaycore.Clock) service.RuntimeComponents {
		if clock == nil {
			clock = displaycore.SystemClock{}
		}
		return service.RuntimeComponents{
			BackendKind:         displaycore.BackendMacOS,
			Backend:             NewBackend(0),
			Capture:             NewCaptureProvider(),
			WindowManager:       NewWindowManager(),
			Permissions:         NewPermissionProvider(),
			Clock:               clock,
			OnInvalidateAll:     InvalidateAllCaptureCaches,
			OnInvalidateDisplay: InvalidateCaptureDisplay,
		}
	})
}

// MacDisplayBackend creates and manages real macOS CGVirtualDisplay instances in pure Go.
type MacDisplayBackend struct {
	serialOffset uint32
	serialPool   *displaycore.SerialPool
	connectMu    chan struct{} // FIFO 1-slot semaphore supporting ctx cancellation
}

// NewBackend returns a new native macOS DisplayBackend using pure-Go CGVirtualDisplay calls.
func NewBackend(serialOffset uint32) displaycore.DisplayBackend {
	return &MacDisplayBackend{
		serialOffset: serialOffset,
		serialPool:   displaycore.NewSerialPool(displaycore.MaximumDisplays),
		connectMu:    make(chan struct{}, 1),
	}
}

// Kind implements displaycore.DisplayBackend.
func (*MacDisplayBackend) Kind() displaycore.BackendKind { return displaycore.BackendMacOS }

// IsAvailable implements displaycore.DisplayBackend.
func (*MacDisplayBackend) IsAvailable() bool { return IsVirtualDisplayAvailable() }

// Connect creates a virtual display, waits for WindowServer activation, and positions it beside existing displays.
func (b *MacDisplayBackend) Connect(ctx context.Context, name string, size displaycore.PixelSize, hiDPI bool) (displaycore.DisplayConnection, error) {
	// Hard safety barrier: never touch real CGVirtualDisplay in simulated or test mode.
	if err := safety.AssertHardwareAllowed(); err != nil {
		return nil, err
	}
	if size.Width < 640 || size.Height < 640 || size.Width > 3840 || size.Height > 3840 {
		return nil, displaycore.NewFailure(displaycore.CodeInvalidInput, "Display resolution out of supported bounds.")
	}
	if !IsVirtualDisplayAvailable() {
		return nil, displaycore.NewFailure(displaycore.CodeUnavailable, "This macOS version does not expose the required virtual-display API.")
	}

	// Acquire FIFO serialization slot while honoring context cancellation.
	select {
	case b.connectMu <- struct{}{}:
		defer func() { <-b.connectMu }()
	case <-ctx.Done():
		return nil, displaycore.NewFailure(displaycore.CodeCancelled, "Display creation was cancelled.")
	}
	if err := ctx.Err(); err != nil {
		return nil, displaycore.NewFailure(displaycore.CodeCancelled, "Display creation was cancelled.")
	}

	pooledSerial, ok := b.serialPool.Acquire()
	if !ok {
		return nil, displaycore.NewFailure(
			displaycore.CodeCapacity,
			fmt.Sprintf("Close a display before creating another (limit: %d).", displaycore.MaximumDisplays),
		)
	}
	handedOff := false
	defer func() {
		if !handedOff {
			b.serialPool.Release(pooledSerial)
		}
	}()

	loadFrameworks()
	previous, err := activeDisplayBounds()
	if err != nil {
		return nil, err
	}

	// Subscribe to WindowServer display reconfiguration notifications before creating the display.
	reconfigCh := make(chan struct{}, 1)
	unsub := subscribeDisplayReconfig(func(uint32, uint32) {
		select {
		case reconfigCh <- struct{}{}:
		default:
		}
	})
	defer unsub()

	effectiveHiDPI := computeEffectiveHiDPI(size.Width, size.Height, hiDPI)
	connRef := &atomic.Pointer[MacDisplayConnection]{}

	safety.RecordHardwareInvocation()
	displayObj, descObj, termBlk, displayID, err := createCGVirtualDisplay(
		name,
		uint32(size.Width),
		uint32(size.Height),
		b.serialOffset+pooledSerial,
		effectiveHiDPI,
		func() {
			if c := connRef.Load(); c != nil {
				c.handleExternalTermination()
			}
		},
	)
	if err != nil {
		return nil, displaycore.NewFailure(displaycore.CodeUnavailable, err.Error())
	}

	ready := false
	defer func() {
		if !ready {
			InvalidateCaptureDisplay(displayID)
			releaseVirtualDisplay(displayObj, descObj, termBlk)
		}
	}()

	if err := safety.AssertNotMainDisplay(displayID, cgMainDisplayID()); err != nil {
		return nil, err
	}

	deadline := time.NewTimer(reconfigTimeout)
	defer deadline.Stop()
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()

	for !displayMatchesMode(displayID, size, effectiveHiDPI) {
		select {
		case <-ctx.Done():
			return nil, displaycore.NewFailure(displaycore.CodeCancelled, "Display creation was cancelled.")
		case <-deadline.C:
			if cgDisplayIsActive(displayID) != 1 {
				return nil, displaycore.NewFailure(
					displaycore.CodeUnavailable,
					fmt.Sprintf("macOS did not bring the %d×%d virtual display online.", size.Width, size.Height),
				)
			}
			w := cgDisplayPixelsWide(displayID)
			h := cgDisplayPixelsHigh(displayID)
			return nil, displaycore.NewFailure(
				displaycore.CodeUnavailable,
				fmt.Sprintf("WindowServer did not activate %d×%d (reported %d×%d).", size.Width, size.Height, w, h),
			)
		case <-reconfigCh:
		case <-poll.C:
		}
	}

	if len(previous) > 0 {
		rightmost := previous[0]
		for _, r := range previous[1:] {
			if r.maxX() > rightmost.maxX() {
				rightmost = r
			}
		}
		if err := placeDisplayBeside(displayID, rightmost); err != nil {
			return nil, err
		}
	}

	conn := &MacDisplayConnection{
		displayObj:  displayObj,
		descObj:     descObj,
		termBlock:   termBlk,
		displayID:   displayID,
		scaleFactor: 1,
		onDisconnect: func() {
			b.serialPool.Release(pooledSerial)
		},
	}
	if effectiveHiDPI {
		conn.scaleFactor = 2
	}
	conn.refreshGeometryCache()
	connRef.Store(conn)

	ready = true
	handedOff = true
	return conn, nil
}

func createCGVirtualDisplay(
	name string,
	width, height, serial uint32,
	effectiveHiDPI bool,
	onTerminate func(),
) (displayObj id, descObj id, termBlock objc.Block, displayID uint32, err error) {
	withAutoreleasePool(func() {
		descCls := nsClass("CGVirtualDisplayDescriptor")
		dispCls := nsClass("CGVirtualDisplay")
		modeCls := nsClass("CGVirtualDisplayMode")
		settingsCls := nsClass("CGVirtualDisplaySettings")
		if descCls == 0 || dispCls == 0 || modeCls == 0 || settingsCls == 0 {
			err = fmt.Errorf("This macOS version does not expose the required virtual-display API.")
			return
		}

		desc := send(descCls, "new")
		if desc == 0 {
			err = fmt.Errorf("Failed to allocate CGVirtualDisplayDescriptor.")
			return
		}

		if respondsTo(desc, "setName:") {
			send(desc, "setName:", uintptr(nsString(name)))
		}
		if respondsTo(desc, "setVendorID:") {
			msgSetUint32(desc, sel("setVendorID:"), virtualDisplayVendorID)
		}
		if respondsTo(desc, "setProductID:") {
			msgSetUint32(desc, sel("setProductID:"), virtualDisplayProductID)
		}
		if respondsTo(desc, "setSerialNum:") {
			msgSetUint32(desc, sel("setSerialNum:"), serial)
		}
		if respondsTo(desc, "setSerialNumber:") {
			msgSetUint32(desc, sel("setSerialNumber:"), serial)
		}

		scale := uint64(1)
		ppi := 110.0
		if effectiveHiDPI {
			scale = 2
			ppi = 220.0
		}
		backingW := uint64(width) * scale
		backingH := uint64(height) * scale

		if respondsTo(desc, "setMaxPixelsWide:") {
			msgSetUint32(desc, sel("setMaxPixelsWide:"), uint32(backingW))
		}
		if respondsTo(desc, "setMaxPixelsHigh:") {
			msgSetUint32(desc, sel("setMaxPixelsHigh:"), uint32(backingH))
		}

		q := virtualDisplayQueue()
		if respondsTo(desc, "setQueue:") {
			send(desc, "setQueue:", q)
		} else if respondsTo(desc, "setDispatchQueue:") {
			send(desc, "setDispatchQueue:", q)
		}

		if respondsTo(desc, "setSizeInMillimeters:") {
			msgSetSize(desc, sel("setSizeInMillimeters:"), cgSize{
				Width:  float64(backingW) * 25.4 / ppi,
				Height: float64(backingH) * 25.4 / ppi,
			})
		}
		// Standard sRGB/Rec.709 CIE 1931 chromaticity coordinates.
		if respondsTo(desc, "setWhitePoint:") {
			msgSetPoint(desc, sel("setWhitePoint:"), cgPoint{X: 0.3127, Y: 0.3290})
		}
		if respondsTo(desc, "setRedPrimary:") {
			msgSetPoint(desc, sel("setRedPrimary:"), cgPoint{X: 0.64, Y: 0.33})
		}
		if respondsTo(desc, "setGreenPrimary:") {
			msgSetPoint(desc, sel("setGreenPrimary:"), cgPoint{X: 0.30, Y: 0.60})
		}
		if respondsTo(desc, "setBluePrimary:") {
			msgSetPoint(desc, sel("setBluePrimary:"), cgPoint{X: 0.15, Y: 0.06})
		}

		var blk objc.Block
		if onTerminate != nil && respondsTo(desc, "setTerminationHandler:") {
			blk = objc.NewBlock(func(_ objc.Block, _ id, _ id) {
				go onTerminate()
			})
			send(desc, "setTerminationHandler:", uintptr(blk))
		}

		disp := msgInitWithDescriptor(dispCls, desc)
		logicalMode := msgInitMode(send(modeCls, "alloc"), sel("initWithWidth:height:refreshRate:"), uint64(width), uint64(height), 60.0)
		defer release(logicalMode)

		if disp != 0 && logicalMode != 0 {
			idVal := msgUint32(disp, sel("displayID"))
			if idVal != kCGNullDirectDisplay {
				settings := send(settingsCls, "new")
				defer release(settings)
				if respondsTo(settings, "setHiDPI:") {
					if effectiveHiDPI {
						msgSetUint32(settings, sel("setHiDPI:"), 1)
					} else {
						msgSetUint32(settings, sel("setHiDPI:"), 0)
					}
				}
				modes := nsArray(logicalMode)
				if effectiveHiDPI {
					nativeMode := msgInitMode(send(modeCls, "alloc"), sel("initWithWidth:height:refreshRate:"), backingW, backingH, 60.0)
					if nativeMode != 0 {
						send(modes, "addObject:", uintptr(nativeMode))
						release(nativeMode)
					}
				}
				if respondsTo(settings, "setModes:") {
					send(settings, "setModes:", uintptr(modes))
				}
				if msgBoolArg := sendBool(disp, "applySettings:", uintptr(settings)); msgBoolArg {
					displayObj = disp
					descObj = desc
					termBlock = blk
					displayID = idVal
					return
				}
			}
		}

		if respondsTo(desc, "setTerminationHandler:") {
			send(desc, "setTerminationHandler:", 0)
		}
		release(disp)
		release(desc)
		if blk != 0 {
			blk.Release()
		}
		err = fmt.Errorf("WindowServer rejected the virtual display or its mode.")
	})
	return
}

func msgInitWithDescriptor(dispCls, desc id) id {
	return send(send(dispCls, "alloc"), "initWithDescriptor:", uintptr(desc))
}

func releaseVirtualDisplay(displayObj, descObj id, termBlock objc.Block) {
	withAutoreleasePool(func() {
		if descObj != 0 && respondsTo(descObj, "setTerminationHandler:") {
			send(descObj, "setTerminationHandler:", 0)
		}
		release(displayObj)
		release(descObj)
		if termBlock != 0 {
			termBlock.Release()
		}
	})
}

func displayMatchesMode(displayID uint32, size displaycore.PixelSize, hiDPI bool) bool {
	if cgDisplayIsActive(displayID) != 1 {
		return false
	}
	w := int(cgDisplayPixelsWide(displayID))
	h := int(cgDisplayPixelsHigh(displayID))
	if w == size.Width && h == size.Height {
		return true
	}
	if hiDPI && w == size.Width*2 && h == size.Height*2 {
		return true
	}
	return false
}

func activeDisplayBounds() ([]cgRect, error) {
	var ids [64]uint32
	var count uint32
	if status := cgGetActiveDisplayList(uint32(len(ids)), &ids[0], &count); status != kCGErrorSuccess {
		return nil, displaycore.NewFailure(displaycore.CodeUnavailable, "WindowServer could not enumerate active displays.")
	}
	out := make([]cgRect, count)
	for i := uint32(0); i < count; i++ {
		out[i] = cgDisplayBounds(ids[i])
	}
	return out, nil
}

func placeDisplayBeside(displayID uint32, neighbor cgRect) error {
	var cfg uintptr
	if status := cgBeginDisplayConfiguration(&cfg); status != kCGErrorSuccess || cfg == 0 {
		return displaycore.NewFailure(displaycore.CodeUnavailable, "Could not start the virtual display arrangement.")
	}
	if status := cgConfigureDisplayOrigin(cfg, displayID, int32(math.Round(neighbor.maxX())), int32(math.Round(neighbor.minY()))); status != kCGErrorSuccess {
		_ = cgCancelDisplayConfiguration(cfg)
		return displaycore.NewFailure(displaycore.CodeUnavailable, fmt.Sprintf("Could not place the virtual display (%d).", status))
	}
	if status := cgCompleteDisplayConfiguration(cfg, kCGConfigureForSession); status != kCGErrorSuccess {
		return displaycore.NewFailure(displaycore.CodeUnavailable, fmt.Sprintf("Could not apply the virtual display arrangement (%d).", status))
	}
	return nil
}

// MacDisplayConnection implements displaycore.DisplayConnection for a live CGVirtualDisplay.
type MacDisplayConnection struct {
	mu           sync.Mutex
	displayObj   id
	descObj      id
	termBlock    objc.Block
	displayID    uint32
	scaleFactor  int
	disconnected bool
	onDisconnect func()
	onState      func(bool)

	cachedBounds  *displaycore.DisplayRect
	cachedVisible *displaycore.DisplayRect
}

func (c *MacDisplayConnection) DisplayID() uint32    { return c.displayID }
func (c *MacDisplayConnection) ScaleFactor() int     { return c.scaleFactor }
func (c *MacDisplayConnection) CachesGeometry() bool { return true }

func (c *MacDisplayConnection) SetOnStateChange(fn func(online bool)) {
	c.mu.Lock()
	c.onState = fn
	c.mu.Unlock()
}

func (c *MacDisplayConnection) Bounds() *displaycore.DisplayRect {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cachedBounds == nil {
		return nil
	}
	r := *c.cachedBounds
	return &r
}

func (c *MacDisplayConnection) VisibleBounds() *displaycore.DisplayRect {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cachedVisible == nil {
		return nil
	}
	r := *c.cachedVisible
	return &r
}

func (c *MacDisplayConnection) InvalidateGeometry() {
	c.mu.Lock()
	wasOnline := c.cachedBounds != nil
	c.mu.Unlock()

	c.refreshGeometryCache()

	c.mu.Lock()
	isNowOnline := c.cachedBounds != nil
	cb := c.onState
	c.mu.Unlock()
	if wasOnline != isNowOnline && cb != nil {
		cb(isNowOnline)
	}
}

func (c *MacDisplayConnection) handleExternalTermination() {
	c.mu.Lock()
	if c.disconnected {
		c.mu.Unlock()
		return
	}
	c.disconnected = true
	disp, desc, blk := c.displayObj, c.descObj, c.termBlock
	c.displayObj, c.descObj, c.termBlock = 0, 0, 0
	c.cachedBounds = nil
	c.cachedVisible = nil
	onDisc := c.onDisconnect
	cb := c.onState
	c.mu.Unlock()

	InvalidateCaptureDisplay(c.displayID)
	releaseVirtualDisplay(disp, desc, blk)
	if onDisc != nil {
		onDisc()
	}
	if cb != nil {
		cb(false)
	}
}

func (c *MacDisplayConnection) Disconnect() {
	c.mu.Lock()
	if c.disconnected {
		c.mu.Unlock()
		return
	}
	c.disconnected = true
	disp, desc, blk := c.displayObj, c.descObj, c.termBlock
	c.displayObj, c.descObj, c.termBlock = 0, 0, 0
	c.cachedBounds = nil
	c.cachedVisible = nil
	onDisc := c.onDisconnect
	c.mu.Unlock()

	InvalidateCaptureDisplay(c.displayID)
	releaseVirtualDisplay(disp, desc, blk)
	if onDisc != nil {
		onDisc()
	}
}

func (c *MacDisplayConnection) refreshGeometryCache() {
	c.mu.Lock()
	disconnected := c.disconnected
	c.mu.Unlock()
	if disconnected || cgDisplayIsActive(c.displayID) != 1 {
		c.mu.Lock()
		c.cachedBounds = nil
		c.cachedVisible = nil
		c.mu.Unlock()
		return
	}

	cgB := cgDisplayBounds(c.displayID)
	rect := Rect{
		X:      int(math.Round(cgB.Origin.X)),
		Y:      int(math.Round(cgB.Origin.Y)),
		Width:  int(math.Round(cgB.Size.Width)),
		Height: int(math.Round(cgB.Size.Height)),
	}
	visible := rect

	withAutoreleasePool(func() {
		screens := send(nsClass("NSScreen"), "screens")
		if screens == 0 {
			return
		}
		key := cfKeyNSScreenNumber
		count := sendInt(screens, "count")
		for i := int64(0); i < count; i++ {
			scr := send(screens, "objectAtIndex:", uintptr(i))
			desc := send(scr, "deviceDescription")
			num := send(desc, "objectForKey:", key)
			if num == 0 {
				continue
			}
			if msgUint32(num, sel("unsignedIntValue")) == c.displayID {
				frame := msgGetRect(scr, sel("frame"))
				visFrame := msgGetRect(scr, sel("visibleFrame"))
				visible = appKitVisibleToCG(
					rect,
					frame.minX(),
					frame.maxY(),
					visFrame.minX(),
					visFrame.maxY(),
					visFrame.Size.Width,
					visFrame.Size.Height,
				)
				break
			}
		}
	})

	boundsCopy := displaycore.DisplayRect{X: rect.X, Y: rect.Y, Width: rect.Width, Height: rect.Height}
	visCopy := displaycore.DisplayRect{X: visible.X, Y: visible.Y, Width: visible.Width, Height: visible.Height}
	c.mu.Lock()
	if !c.disconnected {
		c.cachedBounds = &boundsCopy
		c.cachedVisible = &visCopy
	}
	c.mu.Unlock()
}
