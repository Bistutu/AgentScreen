//go:build darwin

// Package macos implements the pure-Go (CGO_ENABLED=0) macOS native backend
// for AgentScreen using github.com/ebitengine/purego and purego/objc.
// Zero cgo, zero Swift, and zero Objective-C source files are used.
package macos

import (
	"fmt"
	"runtime"
	"structs"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type id = objc.ID

// C ABI geometry & CoreMedia structs (64-bit macOS, arm64 and amd64).

type cgPoint struct {
	_ structs.HostLayout
	X float64
	Y float64
}

type cgSize struct {
	_      structs.HostLayout
	Width  float64
	Height float64
}

type cgRect struct {
	_      structs.HostLayout
	Origin cgPoint
	Size   cgSize
}

func (r cgRect) minX() float64 { return r.Origin.X }
func (r cgRect) minY() float64 { return r.Origin.Y }
func (r cgRect) maxX() float64 { return r.Origin.X + r.Size.Width }
func (r cgRect) maxY() float64 { return r.Origin.Y + r.Size.Height }

type cmTime struct {
	_         structs.HostLayout
	Value     int64
	Timescale int32
	Flags     uint32
	Epoch     int64
}

const (
	cmTimeFlagsValid = 1

	kCGNullDirectDisplay = uint32(0)
	kCGNullWindowID      = uint32(0)

	kCGConfigureForSession = uint32(1)
	kCGErrorSuccess        = int32(0)

	kCGWindowListOptionAll              = uint32(0)
	kCGWindowListOptionOnScreenOnly     = uint32(1 << 0)
	kCGWindowListExcludeDesktopElements = uint32(1 << 4)

	kCFStringEncodingUTF8 = uint32(0x08000100)
	kCFNumberSInt32Type   = int64(3)
	kCFNumberSInt64Type   = int64(4)
	kCFNumberFloat64Type  = int64(6)

	kAXErrorSuccess     = int32(0)
	kAXValueTypeCGPoint = uint32(1)
	kAXValueTypeCGSize  = uint32(2)

	kCVReturnSuccess                = int32(0)
	kCVPixelFormatType_32BGRA       = uint32(0x42475241) // 'BGRA'
	kCVPixelBufferLock_ReadOnly     = uint64(1)
	kCGBitmapAlphaInfoMask          = uint32(0x1F)
	kCGBitmapByteOrderMask          = uint32(0x7000)
	kCGBitmapByteOrderDefault       = uint32(0 << 12)
	kCGBitmapByteOrder32Little      = uint32(2 << 12)
	kCGBitmapByteOrder32Big         = uint32(4 << 12)
	kCGImageAlphaPremultipliedLast  = uint32(1)
	kCGImageAlphaPremultipliedFirst = uint32(2)
	kCGImageAlphaNoneSkipLast       = uint32(5)
	kCGImageAlphaNoneSkipFirst      = uint32(6)

	kSCStreamOutputTypeScreen = int64(0)
	kSCFrameStatusComplete    = int64(0)

	nsUTF8StringEncoding                 = uintptr(4)
	nsApplicationActivationPolicyRegular = int64(0)

	qosClassUserInitiated   = uint32(0x19)
	qosClassUserInteractive = uint32(0x21)
)

// Framework handles and dynamically loaded function pointers.
var (
	loadOnce sync.Once

	libSystem     uintptr
	libObjC       uintptr
	libCF         uintptr
	libFoundation uintptr
	libCG         uintptr
	libAX         uintptr
	libAppKit     uintptr
	libSCKit      uintptr // optional (macOS 12.3+)
	libCoreMedia  uintptr // optional
	libCoreVideo  uintptr // optional

	hasScreenCaptureKit bool
	hasCoreMedia        bool
	hasCoreVideo        bool

	msgSendAddr  uintptr
	msgStretAddr uintptr

	poolPushFn uintptr
	poolPopFn  uintptr

	// Typed objc_msgSend wrappers for float/struct arguments and returns.
	msgSetSize   func(obj id, sel objc.SEL, s cgSize)
	msgSetPoint  func(obj id, sel objc.SEL, p cgPoint)
	msgSetCMTime func(obj id, sel objc.SEL, t cmTime)
	msgInitMode  func(obj id, sel objc.SEL, width, height uint64, refreshRate float64) id
	msgGetRect   func(obj id, sel objc.SEL) cgRect
	msgUint32    func(obj id, sel objc.SEL) uint32
	msgBool      func(obj id, sel objc.SEL) bool
	msgSetUint32 func(obj id, sel objc.SEL, v uint32)
	msgSetBool   func(obj id, sel objc.SEL, v bool)
	msgSetInt    func(obj id, sel objc.SEL, v int64)

	// libSystem / libdispatch
	dispatchQueueAttrMakeWithQOS func(attr uintptr, qos uint32, relativePriority int32) uintptr
	dispatchQueueCreate          func(label string, attr uintptr) uintptr
	dispatchRelease              func(object uintptr)

	// CoreFoundation
	cfRelease                  func(cf uintptr)
	cfRetain                   func(cf uintptr) uintptr
	cfGetTypeID                func(cf uintptr) uintptr
	cfStringGetTypeID          func() uintptr
	cfArrayGetTypeID           func() uintptr
	cfStringCreateWithCString  func(alloc uintptr, cStr string, encoding uint32) uintptr
	cfStringGetLength          func(str uintptr) int64
	cfStringGetMaxSizeForEnc   func(length int64, encoding uint32) int64
	cfStringGetCString         func(str uintptr, buf *byte, bufSize int64, encoding uint32) bool
	cfArrayCreate              func(alloc uintptr, values *uintptr, numValues int64, callBacks uintptr) uintptr
	cfArrayGetCount            func(arr uintptr) int64
	cfArrayGetValueAtIndex     func(arr uintptr, idx int64) uintptr
	cfDictionaryCreate         func(alloc uintptr, keys *uintptr, values *uintptr, numValues int64, keyCB, valCB uintptr) uintptr
	cfDictionaryGetValue       func(dict uintptr, key uintptr) uintptr
	cfNumberGetValue           func(num uintptr, theType int64, valuePtr unsafe.Pointer) bool
	cfNumberGetTypeID          func() uintptr
	cfBooleanGetValue          func(b uintptr) bool
	cfBooleanGetTypeID         func() uintptr
	cfDataGetBytePtr           func(data uintptr) unsafe.Pointer
	cfDataGetLength            func(data uintptr) int64
	cfTypeArrayCallBacksAddr   uintptr
	cfTypeDictKeyCallBacksAddr uintptr
	cfTypeDictValCallBacksAddr uintptr
	cfBooleanTrueVal           uintptr

	// CoreGraphics
	cgMainDisplayID                   func() uint32
	cgDisplayIsActive                 func(display uint32) uint32
	cgDisplayPixelsWide               func(display uint32) uintptr
	cgDisplayPixelsHigh               func(display uint32) uintptr
	cgDisplayCopyDisplayMode          func(display uint32) uintptr
	cgDisplayModeGetPixelWidth        func(mode uintptr) uintptr
	cgDisplayModeGetPixelHeight       func(mode uintptr) uintptr
	cgDisplayModeRelease              func(mode uintptr)
	cgDisplayBounds                   func(display uint32) cgRect
	cgGetActiveDisplayList            func(maxDisplays uint32, activeDisplays *uint32, displayCount *uint32) int32
	cgBeginDisplayConfiguration       func(config *uintptr) int32
	cgConfigureDisplayOrigin          func(config uintptr, display uint32, x, y int32) int32
	cgCancelDisplayConfiguration      func(config uintptr) int32
	cgCompleteDisplayConfiguration    func(config uintptr, option uint32) int32
	cgDisplayRegisterReconfigCallback func(callback uintptr, userInfo uintptr) int32
	cgDisplayRemoveReconfigCallback   func(callback uintptr, userInfo uintptr) int32
	cgPreflightScreenCaptureAccess    func() bool
	cgRequestScreenCaptureAccess      func() bool
	cgWindowListCopyWindowInfo        func(option uint32, relativeToWindow uint32) uintptr
	cgRectMakeWithDictionaryRep       func(dict uintptr, rect *cgRect) bool
	cgColorSpaceCreateWithName        func(name uintptr) uintptr
	cgColorSpaceCreateDeviceRGB       func() uintptr
	cgColorSpaceRelease               func(space uintptr)
	cgImageGetWidth                   func(img uintptr) uintptr
	cgImageGetHeight                  func(img uintptr) uintptr
	cgImageGetBitsPerPixel            func(img uintptr) uintptr
	cgImageGetBitsPerComponent        func(img uintptr) uintptr
	cgImageGetBytesPerRow             func(img uintptr) uintptr
	cgImageGetBitmapInfo              func(img uintptr) uint32
	cgImageGetDataProvider            func(img uintptr) uintptr
	cgDataProviderCopyData            func(provider uintptr) uintptr
	cgImageRelease                    func(img uintptr)
	cgBitmapContextCreate             func(data unsafe.Pointer, width, height, bitsPerComponent, bytesPerRow uintptr, space uintptr, bitmapInfo uint32) uintptr
	cgContextDrawImage                func(ctx uintptr, rect cgRect, img uintptr)
	cgContextRelease                  func(ctx uintptr)
	kCGColorSpaceSRGBVal              uintptr
	kCGWindowOwnerPIDVal              uintptr
	kCGWindowLayerVal                 uintptr
	kCGWindowBoundsVal                uintptr
	kCGWindowAlphaVal                 uintptr
	kCGWindowNumberVal                uintptr
	kCGWindowNameVal                  uintptr
	kCGWindowIsOnscreenVal            uintptr

	// ApplicationServices / Accessibility
	axIsProcessTrusted                func() bool
	axIsProcessTrustedWithOptions     func(options uintptr) bool
	axUIElementCreateApplication      func(pid int32) uintptr
	axUIElementSetMessagingTimeout    func(element uintptr, timeoutInSeconds float32) int32
	axUIElementCopyAttributeValue     func(element uintptr, attr uintptr, value *uintptr) int32
	axUIElementCopyMultipleAttrValues func(element uintptr, attrs uintptr, options uint32, values *uintptr) int32
	axUIElementSetAttributeValue      func(element uintptr, attr uintptr, value uintptr) int32
	axValueGetTypeID                  func() uintptr
	axValueGetValue                   func(val uintptr, theType uint32, valuePtr unsafe.Pointer) bool
	axValueCreate                     func(theType uint32, valuePtr unsafe.Pointer) uintptr

	// CoreMedia / CoreVideo (optional)
	cmSampleBufferGetImageBuffer            func(sbuf uintptr) uintptr
	cmSampleBufferGetSampleAttachmentsArray func(sbuf uintptr, createIfNecessary bool) uintptr
	cvPixelBufferLockBaseAddress            func(pb uintptr, lockFlags uint64) int32
	cvPixelBufferUnlockBaseAddress          func(pb uintptr, lockFlags uint64) int32
	cvPixelBufferGetBaseAddress             func(pb uintptr) unsafe.Pointer
	cvPixelBufferGetWidth                   func(pb uintptr) uintptr
	cvPixelBufferGetHeight                  func(pb uintptr) uintptr
	cvPixelBufferGetBytesPerRow             func(pb uintptr) uintptr

	// Immutable cached CFString / CFArray constants (allocated once in loadFrameworks).
	axAttrWindows       uintptr
	axAttrMinimized     uintptr
	axAttrTitle         uintptr
	axAttrPosition      uintptr
	axAttrSize          uintptr
	axCandAttrsArray    uintptr // [AXMinimized, AXTitle, AXPosition, AXSize]
	axBatchedAttrsArray uintptr // [AXTitle, AXPosition, AXSize, AXMinimized]
	cfKeyNSScreenNumber uintptr

	// ScreenCaptureKit string key constants
	scStreamFrameInfoStatusVal     uintptr
	scStreamFrameInfoDirtyRectsVal uintptr
)

func mustDlopen(path string) uintptr {
	h, err := purego.Dlopen(path, purego.RTLD_GLOBAL|purego.RTLD_NOW)
	if err != nil {
		panic(fmt.Sprintf("macos: cannot load %s: %v", path, err))
	}
	return h
}

func mustDlsym(lib uintptr, name string) uintptr {
	p, err := purego.Dlsym(lib, name)
	if err != nil {
		panic(fmt.Sprintf("macos: missing symbol %s: %v", name, err))
	}
	return p
}

func dlsymPtrVal(lib uintptr, name string) uintptr {
	p, err := purego.Dlsym(lib, name)
	if err != nil || p == 0 {
		return 0
	}
	return **(**uintptr)(unsafe.Pointer(&p))
}

func loadFrameworks() {
	loadOnce.Do(func() {
		libSystem = mustDlopen("/usr/lib/libSystem.B.dylib")
		libObjC = mustDlopen("/usr/lib/libobjc.A.dylib")
		libCF = mustDlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
		libFoundation = mustDlopen("/System/Library/Frameworks/Foundation.framework/Foundation")
		libCG = mustDlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
		libAX = mustDlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices")
		libAppKit = mustDlopen("/System/Library/Frameworks/AppKit.framework/AppKit")

		if h, err := purego.Dlopen("/System/Library/Frameworks/CoreMedia.framework/CoreMedia", purego.RTLD_GLOBAL|purego.RTLD_NOW); err == nil {
			libCoreMedia = h
			hasCoreMedia = true
		}
		if h, err := purego.Dlopen("/System/Library/Frameworks/CoreVideo.framework/CoreVideo", purego.RTLD_GLOBAL|purego.RTLD_NOW); err == nil {
			libCoreVideo = h
			hasCoreVideo = true
		}
		if h, err := purego.Dlopen("/System/Library/Frameworks/ScreenCaptureKit.framework/ScreenCaptureKit", purego.RTLD_GLOBAL|purego.RTLD_NOW); err == nil {
			libSCKit = h
			hasScreenCaptureKit = true
		}

		msgSendAddr = mustDlsym(libObjC, "objc_msgSend")
		msgStretAddr = msgSendAddr
		if runtime.GOARCH == "amd64" {
			msgStretAddr = mustDlsym(libObjC, "objc_msgSend_stret")
		}
		poolPushFn = mustDlsym(libObjC, "objc_autoreleasePoolPush")
		poolPopFn = mustDlsym(libObjC, "objc_autoreleasePoolPop")

		purego.RegisterFunc(&msgSetSize, msgSendAddr)
		purego.RegisterFunc(&msgSetPoint, msgSendAddr)
		purego.RegisterFunc(&msgSetCMTime, msgSendAddr)
		purego.RegisterFunc(&msgInitMode, msgSendAddr)
		purego.RegisterFunc(&msgGetRect, msgStretAddr)
		purego.RegisterFunc(&msgUint32, msgSendAddr)
		purego.RegisterFunc(&msgBool, msgSendAddr)
		purego.RegisterFunc(&msgSetUint32, msgSendAddr)
		purego.RegisterFunc(&msgSetBool, msgSendAddr)
		purego.RegisterFunc(&msgSetInt, msgSendAddr)

		// libdispatch
		purego.RegisterLibFunc(&dispatchQueueAttrMakeWithQOS, libSystem, "dispatch_queue_attr_make_with_qos_class")
		purego.RegisterLibFunc(&dispatchQueueCreate, libSystem, "dispatch_queue_create")
		purego.RegisterLibFunc(&dispatchRelease, libSystem, "dispatch_release")

		// CoreFoundation
		purego.RegisterLibFunc(&cfRelease, libCF, "CFRelease")
		purego.RegisterLibFunc(&cfRetain, libCF, "CFRetain")
		purego.RegisterLibFunc(&cfGetTypeID, libCF, "CFGetTypeID")
		purego.RegisterLibFunc(&cfStringGetTypeID, libCF, "CFStringGetTypeID")
		purego.RegisterLibFunc(&cfArrayGetTypeID, libCF, "CFArrayGetTypeID")
		purego.RegisterLibFunc(&cfStringCreateWithCString, libCF, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&cfStringGetLength, libCF, "CFStringGetLength")
		purego.RegisterLibFunc(&cfStringGetMaxSizeForEnc, libCF, "CFStringGetMaximumSizeForEncoding")
		purego.RegisterLibFunc(&cfStringGetCString, libCF, "CFStringGetCString")
		purego.RegisterLibFunc(&cfArrayCreate, libCF, "CFArrayCreate")
		purego.RegisterLibFunc(&cfArrayGetCount, libCF, "CFArrayGetCount")
		purego.RegisterLibFunc(&cfArrayGetValueAtIndex, libCF, "CFArrayGetValueAtIndex")
		purego.RegisterLibFunc(&cfDictionaryCreate, libCF, "CFDictionaryCreate")
		purego.RegisterLibFunc(&cfDictionaryGetValue, libCF, "CFDictionaryGetValue")
		purego.RegisterLibFunc(&cfNumberGetValue, libCF, "CFNumberGetValue")
		purego.RegisterLibFunc(&cfNumberGetTypeID, libCF, "CFNumberGetTypeID")
		purego.RegisterLibFunc(&cfBooleanGetValue, libCF, "CFBooleanGetValue")
		purego.RegisterLibFunc(&cfBooleanGetTypeID, libCF, "CFBooleanGetTypeID")
		purego.RegisterLibFunc(&cfDataGetBytePtr, libCF, "CFDataGetBytePtr")
		purego.RegisterLibFunc(&cfDataGetLength, libCF, "CFDataGetLength")
		cfTypeArrayCallBacksAddr, _ = purego.Dlsym(libCF, "kCFTypeArrayCallBacks")
		cfTypeDictKeyCallBacksAddr, _ = purego.Dlsym(libCF, "kCFTypeDictionaryKeyCallBacks")
		cfTypeDictValCallBacksAddr, _ = purego.Dlsym(libCF, "kCFTypeDictionaryValueCallBacks")
		cfBooleanTrueVal = dlsymPtrVal(libCF, "kCFBooleanTrue")

		// CoreGraphics
		purego.RegisterLibFunc(&cgMainDisplayID, libCG, "CGMainDisplayID")
		purego.RegisterLibFunc(&cgDisplayIsActive, libCG, "CGDisplayIsActive")
		purego.RegisterLibFunc(&cgDisplayPixelsWide, libCG, "CGDisplayPixelsWide")
		purego.RegisterLibFunc(&cgDisplayPixelsHigh, libCG, "CGDisplayPixelsHigh")
		purego.RegisterLibFunc(&cgDisplayCopyDisplayMode, libCG, "CGDisplayCopyDisplayMode")
		purego.RegisterLibFunc(&cgDisplayModeGetPixelWidth, libCG, "CGDisplayModeGetPixelWidth")
		purego.RegisterLibFunc(&cgDisplayModeGetPixelHeight, libCG, "CGDisplayModeGetPixelHeight")
		purego.RegisterLibFunc(&cgDisplayModeRelease, libCG, "CGDisplayModeRelease")
		purego.RegisterLibFunc(&cgDisplayBounds, libCG, "CGDisplayBounds")
		purego.RegisterLibFunc(&cgGetActiveDisplayList, libCG, "CGGetActiveDisplayList")
		purego.RegisterLibFunc(&cgBeginDisplayConfiguration, libCG, "CGBeginDisplayConfiguration")
		purego.RegisterLibFunc(&cgConfigureDisplayOrigin, libCG, "CGConfigureDisplayOrigin")
		purego.RegisterLibFunc(&cgCancelDisplayConfiguration, libCG, "CGCancelDisplayConfiguration")
		purego.RegisterLibFunc(&cgCompleteDisplayConfiguration, libCG, "CGCompleteDisplayConfiguration")
		purego.RegisterLibFunc(&cgDisplayRegisterReconfigCallback, libCG, "CGDisplayRegisterReconfigurationCallback")
		purego.RegisterLibFunc(&cgDisplayRemoveReconfigCallback, libCG, "CGDisplayRemoveReconfigurationCallback")
		purego.RegisterLibFunc(&cgPreflightScreenCaptureAccess, libCG, "CGPreflightScreenCaptureAccess")
		purego.RegisterLibFunc(&cgRequestScreenCaptureAccess, libCG, "CGRequestScreenCaptureAccess")
		purego.RegisterLibFunc(&cgWindowListCopyWindowInfo, libCG, "CGWindowListCopyWindowInfo")
		purego.RegisterLibFunc(&cgRectMakeWithDictionaryRep, libCG, "CGRectMakeWithDictionaryRepresentation")
		purego.RegisterLibFunc(&cgColorSpaceCreateWithName, libCG, "CGColorSpaceCreateWithName")
		purego.RegisterLibFunc(&cgColorSpaceCreateDeviceRGB, libCG, "CGColorSpaceCreateDeviceRGB")
		purego.RegisterLibFunc(&cgColorSpaceRelease, libCG, "CGColorSpaceRelease")
		purego.RegisterLibFunc(&cgImageGetWidth, libCG, "CGImageGetWidth")
		purego.RegisterLibFunc(&cgImageGetHeight, libCG, "CGImageGetHeight")
		purego.RegisterLibFunc(&cgImageGetBitsPerPixel, libCG, "CGImageGetBitsPerPixel")
		purego.RegisterLibFunc(&cgImageGetBitsPerComponent, libCG, "CGImageGetBitsPerComponent")
		purego.RegisterLibFunc(&cgImageGetBytesPerRow, libCG, "CGImageGetBytesPerRow")
		purego.RegisterLibFunc(&cgImageGetBitmapInfo, libCG, "CGImageGetBitmapInfo")
		purego.RegisterLibFunc(&cgImageGetDataProvider, libCG, "CGImageGetDataProvider")
		purego.RegisterLibFunc(&cgDataProviderCopyData, libCG, "CGDataProviderCopyData")
		purego.RegisterLibFunc(&cgImageRelease, libCG, "CGImageRelease")
		purego.RegisterLibFunc(&cgBitmapContextCreate, libCG, "CGBitmapContextCreate")
		purego.RegisterLibFunc(&cgContextDrawImage, libCG, "CGContextDrawImage")
		purego.RegisterLibFunc(&cgContextRelease, libCG, "CGContextRelease")
		kCGColorSpaceSRGBVal = dlsymPtrVal(libCG, "kCGColorSpaceSRGB")
		kCGWindowOwnerPIDVal = dlsymPtrVal(libCG, "kCGWindowOwnerPID")
		kCGWindowLayerVal = dlsymPtrVal(libCG, "kCGWindowLayer")
		kCGWindowBoundsVal = dlsymPtrVal(libCG, "kCGWindowBounds")
		kCGWindowAlphaVal = dlsymPtrVal(libCG, "kCGWindowAlpha")
		kCGWindowNumberVal = dlsymPtrVal(libCG, "kCGWindowNumber")
		kCGWindowNameVal = dlsymPtrVal(libCG, "kCGWindowName")
		kCGWindowIsOnscreenVal = dlsymPtrVal(libCG, "kCGWindowIsOnscreen")

		// ApplicationServices / Accessibility
		purego.RegisterLibFunc(&axIsProcessTrusted, libAX, "AXIsProcessTrusted")
		purego.RegisterLibFunc(&axIsProcessTrustedWithOptions, libAX, "AXIsProcessTrustedWithOptions")
		purego.RegisterLibFunc(&axUIElementCreateApplication, libAX, "AXUIElementCreateApplication")
		purego.RegisterLibFunc(&axUIElementSetMessagingTimeout, libAX, "AXUIElementSetMessagingTimeout")
		purego.RegisterLibFunc(&axUIElementCopyAttributeValue, libAX, "AXUIElementCopyAttributeValue")
		purego.RegisterLibFunc(&axUIElementCopyMultipleAttrValues, libAX, "AXUIElementCopyMultipleAttributeValues")
		purego.RegisterLibFunc(&axUIElementSetAttributeValue, libAX, "AXUIElementSetAttributeValue")
		purego.RegisterLibFunc(&axValueGetTypeID, libAX, "AXValueGetTypeID")
		purego.RegisterLibFunc(&axValueGetValue, libAX, "AXValueGetValue")
		purego.RegisterLibFunc(&axValueCreate, libAX, "AXValueCreate")

		// Cache immutable AX / AppKit CFString and CFArray constants (never released).
		axAttrWindows = cfString("AXWindows")
		axAttrMinimized = cfString("AXMinimized")
		axAttrTitle = cfString("AXTitle")
		axAttrPosition = cfString("AXPosition")
		axAttrSize = cfString("AXSize")
		cfKeyNSScreenNumber = cfString("NSScreenNumber")
		candAttrs := [4]uintptr{axAttrMinimized, axAttrTitle, axAttrPosition, axAttrSize}
		axCandAttrsArray = cfArrayCreate(0, &candAttrs[0], 4, cfTypeArrayCallBacksAddr)
		batchedAttrs := [4]uintptr{axAttrTitle, axAttrPosition, axAttrSize, axAttrMinimized}
		axBatchedAttrsArray = cfArrayCreate(0, &batchedAttrs[0], 4, cfTypeArrayCallBacksAddr)

		if hasCoreMedia {
			purego.RegisterLibFunc(&cmSampleBufferGetImageBuffer, libCoreMedia, "CMSampleBufferGetImageBuffer")
			purego.RegisterLibFunc(&cmSampleBufferGetSampleAttachmentsArray, libCoreMedia, "CMSampleBufferGetSampleAttachmentsArray")
		}
		if hasCoreVideo {
			purego.RegisterLibFunc(&cvPixelBufferLockBaseAddress, libCoreVideo, "CVPixelBufferLockBaseAddress")
			purego.RegisterLibFunc(&cvPixelBufferUnlockBaseAddress, libCoreVideo, "CVPixelBufferUnlockBaseAddress")
			purego.RegisterLibFunc(&cvPixelBufferGetBaseAddress, libCoreVideo, "CVPixelBufferGetBaseAddress")
			purego.RegisterLibFunc(&cvPixelBufferGetWidth, libCoreVideo, "CVPixelBufferGetWidth")
			purego.RegisterLibFunc(&cvPixelBufferGetHeight, libCoreVideo, "CVPixelBufferGetHeight")
			purego.RegisterLibFunc(&cvPixelBufferGetBytesPerRow, libCoreVideo, "CVPixelBufferGetBytesPerRow")
		}
		if hasScreenCaptureKit {
			scStreamFrameInfoStatusVal = dlsymPtrVal(libSCKit, "SCStreamFrameInfoStatus")
			scStreamFrameInfoDirtyRectsVal = dlsymPtrVal(libSCKit, "SCStreamFrameInfoDirtyRects")
		}
	})
}

var (
	selMu    sync.RWMutex
	selCache = map[string]objc.SEL{}
)

func sel(name string) objc.SEL {
	selMu.RLock()
	s, ok := selCache[name]
	selMu.RUnlock()
	if ok {
		return s
	}
	s = objc.RegisterName(name)
	selMu.Lock()
	selCache[name] = s
	selMu.Unlock()
	return s
}

func nsClass(name string) id {
	return id(objc.GetClass(name))
}

func hasClass(name string) bool {
	return objc.GetClass(name) != 0
}

//go:uintptrescapes
func send(obj id, selector string, args ...uintptr) id {
	if obj == 0 {
		return 0
	}
	return sendSel(obj, sel(selector), args...)
}

//go:uintptrescapes
func sendSel(obj id, s objc.SEL, args ...uintptr) id {
	if obj == 0 {
		return 0
	}
	var a [12]uintptr
	a[0], a[1] = uintptr(obj), uintptr(s)
	n := copy(a[2:], args)
	r, _, _ := purego.SyscallN(msgSendAddr, a[:n+2]...)
	return id(r)
}

//go:uintptrescapes
func sendBool(obj id, selector string, args ...uintptr) bool {
	if obj == 0 {
		return false
	}
	return byte(send(obj, selector, args...)) != 0
}

//go:uintptrescapes
func sendInt(obj id, selector string, args ...uintptr) int64 {
	if obj == 0 {
		return 0
	}
	return int64(send(obj, selector, args...))
}

func respondsTo(obj id, selector string) bool {
	return obj != 0 && sendBool(obj, "respondsToSelector:", uintptr(sel(selector)))
}

func instancesRespondTo(cls id, selector string) bool {
	return cls != 0 && sendBool(cls, "instancesRespondToSelector:", uintptr(sel(selector)))
}

func retain(obj id) id {
	if obj == 0 {
		return 0
	}
	return send(obj, "retain")
}

func release(obj id) {
	if obj != 0 {
		send(obj, "release")
	}
}

func autorelease(obj id) id {
	if obj == 0 {
		return 0
	}
	return send(obj, "autorelease")
}

func boolArg(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// withAutoreleasePool runs fn on a pinned OS thread inside an ObjC autorelease pool.
func withAutoreleasePool(fn func()) {
	loadFrameworks()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool, _, _ := purego.SyscallN(poolPushFn)
	defer purego.SyscallN(poolPopFn, pool)
	fn()
}

// nsString returns an autoreleased NSString copying s.
func nsString(s string) id {
	cls := nsClass("NSString")
	if cls == 0 {
		return 0
	}
	if len(s) == 0 {
		return autorelease(send(send(cls, "alloc"), "init"))
	}
	ptr := unsafe.StringData(s)
	str := send(send(cls, "alloc"), "initWithBytes:length:encoding:",
		uintptr(unsafe.Pointer(ptr)), uintptr(len(s)), nsUTF8StringEncoding)
	runtime.KeepAlive(s)
	return autorelease(str)
}

// goString copies an NSString into a Go string.
func goString(str id) string {
	if str == 0 {
		return ""
	}
	p := send(str, "UTF8String")
	if p == 0 {
		return ""
	}
	n := sendInt(str, "lengthOfBytesUsingEncoding:", nsUTF8StringEncoding)
	if n <= 0 {
		return ""
	}
	return string(unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), int(n)))
}

// nsErrorText extracts localizedDescription from an NSError pointer.
func nsErrorText(err id) string {
	if err == 0 {
		return ""
	}
	desc := send(err, "localizedDescription")
	if s := goString(desc); s != "" {
		return s
	}
	return "unknown Objective-C error"
}

// nsData returns an autoreleased NSData containing a copy of b.
func nsData(b []byte) id {
	cls := nsClass("NSData")
	if cls == 0 {
		return 0
	}
	var p unsafe.Pointer
	if len(b) > 0 {
		p = unsafe.Pointer(&b[0])
	}
	d := send(cls, "dataWithBytes:length:", uintptr(p), uintptr(len(b)))
	runtime.KeepAlive(b)
	return d
}

// nsArray returns an autoreleased NSMutableArray holding objs.
func nsArray(objs ...id) id {
	arr := send(nsClass("NSMutableArray"), "arrayWithCapacity:", uintptr(len(objs)))
	for _, o := range objs {
		if o != 0 {
			send(arr, "addObject:", uintptr(o))
		}
	}
	return arr
}

// cfString creates a +1 CFStringRef; caller must call cfRelease.
func cfString(s string) uintptr {
	return cfStringCreateWithCString(0, s, kCFStringEncodingUTF8)
}

// goCFString reads a CFStringRef as a Go string without releasing it.
// Safely returns "" for non-CFString values (e.g. AXValue(kAXValueAXErrorType)).
func goCFString(cf uintptr) string {
	if cf == 0 || cfGetTypeID(cf) != cfStringGetTypeID() {
		return ""
	}
	n := cfStringGetLength(cf)
	if n <= 0 {
		return ""
	}
	maxSize := cfStringGetMaxSizeForEnc(n, kCFStringEncodingUTF8) + 1
	var stackBuf [256]byte
	var buf []byte
	if maxSize <= int64(len(stackBuf)) {
		buf = stackBuf[:maxSize]
	} else {
		buf = make([]byte, maxSize)
	}
	if !cfStringGetCString(cf, &buf[0], maxSize, kCFStringEncodingUTF8) {
		return ""
	}
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

func cfDictInt32(dict uintptr, key uintptr) (int32, bool) {
	if dict == 0 || key == 0 {
		return 0, false
	}
	val := cfDictionaryGetValue(dict, key)
	if val == 0 || cfGetTypeID(val) != cfNumberGetTypeID() {
		return 0, false
	}
	var out int32
	if !cfNumberGetValue(val, kCFNumberSInt32Type, unsafe.Pointer(&out)) {
		return 0, false
	}
	return out, true
}

func cfDictInt64(dict uintptr, key uintptr) (int64, bool) {
	if dict == 0 || key == 0 {
		return 0, false
	}
	val := cfDictionaryGetValue(dict, key)
	if val == 0 || cfGetTypeID(val) != cfNumberGetTypeID() {
		return 0, false
	}
	var out int64
	if !cfNumberGetValue(val, kCFNumberSInt64Type, unsafe.Pointer(&out)) {
		return 0, false
	}
	return out, true
}

func cfDictFloat64(dict uintptr, key uintptr) (float64, bool) {
	if dict == 0 || key == 0 {
		return 0, false
	}
	val := cfDictionaryGetValue(dict, key)
	if val == 0 || cfGetTypeID(val) != cfNumberGetTypeID() {
		return 0, false
	}
	var out float64
	if !cfNumberGetValue(val, kCFNumberFloat64Type, unsafe.Pointer(&out)) {
		return 0, false
	}
	return out, true
}

func cfDictBool(dict uintptr, key uintptr) (bool, bool) {
	if dict == 0 || key == 0 {
		return false, false
	}
	val := cfDictionaryGetValue(dict, key)
	if val == 0 {
		return false, false
	}
	tid := cfGetTypeID(val)
	if tid == cfBooleanGetTypeID() {
		return cfBooleanGetValue(val), true
	}
	if tid == cfNumberGetTypeID() {
		var out int32
		if cfNumberGetValue(val, kCFNumberSInt32Type, unsafe.Pointer(&out)) {
			return out != 0, true
		}
	}
	return false, false
}

func cfDictString(dict uintptr, key uintptr) (string, bool) {
	if dict == 0 || key == 0 {
		return "", false
	}
	val := cfDictionaryGetValue(dict, key)
	if val == 0 || cfGetTypeID(val) != cfStringGetTypeID() {
		return "", false
	}
	return goCFString(val), true
}

// displayBackingPixels returns the true backing pixel dimensions of displayID using
// CGDisplayCopyDisplayMode (so HiDPI 2x displays report 2x pixel dimensions), falling
// back to CGDisplayPixelsWide/High when mode metadata is unavailable.
func displayBackingPixels(displayID uint32) (int, int) {
	loadFrameworks()
	if mode := cgDisplayCopyDisplayMode(displayID); mode != 0 {
		w := int(cgDisplayModeGetPixelWidth(mode))
		h := int(cgDisplayModeGetPixelHeight(mode))
		cgDisplayModeRelease(mode)
		if w > 0 && h > 0 {
			return w, h
		}
	}
	return int(cgDisplayPixelsWide(displayID)), int(cgDisplayPixelsHigh(displayID))
}

// releaseDispatchQueue releases a libdispatch queue created by dispatch_queue_create.
func releaseDispatchQueue(q uintptr) {
	if q != 0 && dispatchRelease != nil {
		dispatchRelease(q)
	}
}

// makeSerialQueue creates a serial dispatch queue with the given QoS class.
func makeSerialQueue(label string, qos uint32) uintptr {
	loadFrameworks()
	// DISPATCH_QUEUE_SERIAL == NULL (0).
	attr := dispatchQueueAttrMakeWithQOS(0, qos, 0)
	return dispatchQueueCreate(label, attr)
}

// Single-registration CGDisplayRegisterReconfigurationCallback fan-out.
// purego.NewCallback is a scarce, never-freed resource, so we register exactly once.
var (
	reconfigOnce      sync.Once
	reconfigCallback  uintptr
	reconfigNextID    atomic.Uint64
	reconfigListeners sync.Map // uint64 -> func(displayID uint32, flags uint32)
)

func ensureReconfigCallbackRegistered() {
	loadFrameworks()
	reconfigOnce.Do(func() {
		reconfigCallback = purego.NewCallback(func(displayID uint32, flags uint32, _ uintptr) {
			reconfigListeners.Range(func(_, v any) bool {
				fn := v.(func(uint32, uint32))
				fn(displayID, flags)
				return true
			})
		})
		_ = cgDisplayRegisterReconfigCallback(reconfigCallback, 0)
	})
}

func subscribeDisplayReconfig(fn func(displayID uint32, flags uint32)) func() {
	ensureReconfigCallbackRegistered()
	token := reconfigNextID.Add(1)
	reconfigListeners.Store(token, fn)
	return func() {
		reconfigListeners.Delete(token)
	}
}

// virtualDisplayQueue returns the singleton serial queue for CGVirtualDisplay.
var (
	vdQueueOnce sync.Once
	vdQueue     uintptr
)

func virtualDisplayQueue() uintptr {
	vdQueueOnce.Do(func() {
		vdQueue = makeSerialQueue("dev.agentscreen.virtual-displays", qosClassUserInitiated)
	})
	return vdQueue
}

// IsVirtualDisplayAvailable performs a read-only runtime probe for the private
// CGVirtualDisplay APIs without creating any virtual display.
func IsVirtualDisplayAvailable() bool {
	var ok bool
	withAutoreleasePool(func() {
		display := nsClass("CGVirtualDisplay")
		mode := nsClass("CGVirtualDisplayMode")
		descriptor := nsClass("CGVirtualDisplayDescriptor")
		settings := nsClass("CGVirtualDisplaySettings")
		ok = display != 0 && mode != 0 && descriptor != 0 && settings != 0 &&
			instancesRespondTo(descriptor, "setName:") &&
			instancesRespondTo(descriptor, "setVendorID:") &&
			instancesRespondTo(descriptor, "setProductID:") &&
			(instancesRespondTo(descriptor, "setSerialNum:") ||
				instancesRespondTo(descriptor, "setSerialNumber:")) &&
			instancesRespondTo(descriptor, "setMaxPixelsWide:") &&
			instancesRespondTo(descriptor, "setMaxPixelsHigh:") &&
			(instancesRespondTo(descriptor, "setQueue:") ||
				instancesRespondTo(descriptor, "setDispatchQueue:")) &&
			instancesRespondTo(settings, "setHiDPI:") &&
			instancesRespondTo(settings, "setModes:") &&
			instancesRespondTo(display, "initWithDescriptor:") &&
			instancesRespondTo(display, "applySettings:") &&
			instancesRespondTo(display, "displayID") &&
			instancesRespondTo(mode, "initWithWidth:height:refreshRate:")
	})
	return ok
}

// IsScreenCaptureKitAvailable reports whether ScreenCaptureKit loaded on this macOS version.
func IsScreenCaptureKitAvailable() bool {
	loadFrameworks()
	return hasScreenCaptureKit && hasCoreMedia && hasCoreVideo && hasClass("SCShareableContent") && hasClass("SCScreenshotManager")
}

// MainDisplayID returns CoreGraphics's primary display ID.
func MainDisplayID() uint32 {
	loadFrameworks()
	return cgMainDisplayID()
}
