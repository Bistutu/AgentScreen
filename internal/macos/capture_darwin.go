//go:build darwin

package macos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/safety"
	"github.com/ebitengine/purego/objc"
)

type pngBufPool struct {
	pool sync.Pool
}

func (p *pngBufPool) Get() *png.EncoderBuffer {
	if b, ok := p.pool.Get().(*png.EncoderBuffer); ok {
		return b
	}
	return nil
}

func (p *pngBufPool) Put(b *png.EncoderBuffer) {
	if b != nil {
		p.pool.Put(b)
	}
}

var macPNGBufferPool png.EncoderBufferPool = &pngBufPool{}

func releaseObjC(objs ...id) {
	hasAny := false
	for _, o := range objs {
		if o != 0 {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return
	}
	withAutoreleasePool(func() {
		for _, o := range objs {
			if o != 0 {
				release(o)
			}
		}
	})
}

// InvalidateCaptureDisplay drops any cached SCDisplay entry for displayID.
func InvalidateCaptureDisplay(displayID uint32) {
	globalSCDisplayCache.invalidate(displayID)
}

// InvalidateAllCaptureCaches drops all cached SCDisplay entries.
func InvalidateAllCaptureCaches() {
	globalSCDisplayCache.invalidateAll()
}

type scDisplayCache struct {
	mu         sync.Mutex
	registered bool
	generation uint64
	displays   map[uint32]id // retained SCDisplay objects
}

var globalSCDisplayCache = &scDisplayCache{
	displays: make(map[uint32]id),
}

func (c *scDisplayCache) ensureRegistered() {
	c.mu.Lock()
	if c.registered {
		c.mu.Unlock()
		return
	}
	c.registered = true
	c.mu.Unlock()
	subscribeDisplayReconfig(func(displayID uint32, _ uint32) {
		c.invalidate(displayID)
	})
}

func (c *scDisplayCache) currentGeneration() uint64 {
	c.mu.Lock()
	g := c.generation
	c.mu.Unlock()
	return g
}

// get returns a retained (+1) SCDisplay or 0.
func (c *scDisplayCache) get(displayID uint32) id {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.displays[displayID]
	if d != 0 {
		return retain(d)
	}
	return 0
}

func (c *scDisplayCache) populate(displays []id, expectedGen uint64) bool {
	next := make(map[uint32]id, len(displays))
	var dups []id
	for _, d := range displays {
		did := msgUint32(d, sel("displayID"))
		if did != 0 {
			if prev, exists := next[did]; exists && prev != 0 {
				dups = append(dups, prev)
			}
			next[did] = retain(d)
		}
	}
	c.mu.Lock()
	if c.generation != expectedGen {
		c.mu.Unlock()
		toRelease := make([]id, 0, len(next)+len(dups))
		toRelease = append(toRelease, dups...)
		for _, d := range next {
			toRelease = append(toRelease, d)
		}
		releaseObjC(toRelease...)
		return false
	}
	oldMap := c.displays
	c.displays = next
	c.mu.Unlock()

	if len(oldMap) > 0 || len(dups) > 0 {
		toRelease := make([]id, 0, len(oldMap)+len(dups))
		toRelease = append(toRelease, dups...)
		for _, old := range oldMap {
			toRelease = append(toRelease, old)
		}
		releaseObjC(toRelease...)
	}
	return true
}

func (c *scDisplayCache) invalidate(displayID uint32) {
	c.mu.Lock()
	c.generation++
	old := c.displays[displayID]
	if old != 0 {
		delete(c.displays, displayID)
	}
	c.mu.Unlock()
	if old != 0 {
		releaseObjC(old)
	}
}

func (c *scDisplayCache) invalidateAll() {
	c.mu.Lock()
	c.generation++
	oldMap := c.displays
	c.displays = make(map[uint32]id)
	c.mu.Unlock()
	if len(oldMap) > 0 {
		toRelease := make([]id, 0, len(oldMap))
		for _, old := range oldMap {
			toRelease = append(toRelease, old)
		}
		releaseObjC(toRelease...)
	}
}

// MacCaptureProvider implements displaycore.FrameCaptureProvider using pure-Go ScreenCaptureKit.
type MacCaptureProvider struct{}

// NewCaptureProvider creates a new native macOS FrameCaptureProvider.
func NewCaptureProvider() displaycore.FrameCaptureProvider {
	return &MacCaptureProvider{}
}

// Screenshot captures a full-resolution PNG of session.DisplayID.
func (p *MacCaptureProvider) Screenshot(ctx context.Context, session displaycore.DisplaySession) (displaycore.ScreenshotData, error) {
	if err := safety.AssertHardwareAllowed(); err != nil {
		return displaycore.ScreenshotData{}, err
	}
	loadFrameworks()
	if err := safety.AssertNotMainDisplay(session.DisplayID, cgMainDisplayID()); err != nil {
		return displaycore.ScreenshotData{}, err
	}
	return captureScreenshotPNG(ctx, session.DisplayID)
}

// CaptureTempFile captures a PNG and stages it atomically to a 0600 sibling temp file.
func (p *MacCaptureProvider) CaptureTempFile(ctx context.Context, session displaycore.DisplaySession, outputPath string) (displaycore.TempScreenshotFile, error) {
	if err := safety.AssertHardwareAllowed(); err != nil {
		return displaycore.TempScreenshotFile{}, err
	}
	loadFrameworks()
	if err := safety.AssertNotMainDisplay(session.DisplayID, cgMainDisplayID()); err != nil {
		return displaycore.TempScreenshotFile{}, err
	}
	if _, _, err := displaycore.ValidateOutputPath(outputPath); err != nil {
		return displaycore.TempScreenshotFile{}, err
	}
	shot, err := captureScreenshotPNG(ctx, session.DisplayID)
	if err != nil {
		return displaycore.TempScreenshotFile{}, err
	}
	return displaycore.WriteTempScreenshot(outputPath, shot)
}

// CommitTempFile atomically moves the temp PNG file into its target path.
func (*MacCaptureProvider) CommitTempFile(capture displaycore.TempScreenshotFile) error {
	return displaycore.CommitTempFile(capture)
}

// DiscardTempFile removes a staged temp screenshot file.
func (*MacCaptureProvider) DiscardTempFile(capture displaycore.TempScreenshotFile) {
	displaycore.DiscardTempFile(capture)
}

// NewStream returns a live ScreenCaptureKit SCStream implementing displaycore.PreviewFrameStream.
func (*MacCaptureProvider) NewStream(
	session displaycore.DisplaySession,
	profile displaycore.PreviewCaptureProfile,
	onFrame func(displaycore.FrameRGBA),
	onFailure func(*displaycore.DisplayFailure),
) (displaycore.PreviewFrameStream, error) {
	if err := safety.AssertHardwareAllowed(); err != nil {
		return nil, err
	}
	loadFrameworks()
	if err := safety.AssertNotMainDisplay(session.DisplayID, cgMainDisplayID()); err != nil {
		return nil, err
	}
	if !IsScreenCaptureKitAvailable() {
		return nil, displaycore.NewFailure(displaycore.CodeUnavailable, "ScreenCaptureKit is unavailable on this macOS version.")
	}
	return &macPreviewStream{
		displayID: session.DisplayID,
		profile:   profile,
		onFrame:   onFrame,
		onFailure: onFailure,
	}, nil
}

// scDisplayForID resolves and caches a retained (+1) SCDisplay for displayID with 6x150ms retry.
func scDisplayForID(ctx context.Context, displayID uint32) (id, error) {
	if !IsScreenCaptureKitAvailable() {
		return 0, displaycore.NewFailure(displaycore.CodeUnavailable, "ScreenCaptureKit is unavailable on this macOS version.")
	}
	globalSCDisplayCache.ensureRegistered()

	const maxAttempts = 6
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, displaycore.NewFailure(displaycore.CodeCancelled, "Screen capture was cancelled.")
		}
		if !cgPreflightScreenCaptureAccess() {
			InvalidateCaptureDisplay(displayID)
			return 0, displaycore.NewFailureWithOptions(
				displaycore.CodeRecordingPermission,
				"Allow AgentScreen in Screen & System Audio Recording and restart it.",
				"Open System Settings > Privacy & Security > Screen & System Audio Recording.",
				false,
			)
		}
		if cgDisplayIsActive(displayID) != 1 {
			InvalidateCaptureDisplay(displayID)
			return 0, displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
		}
		if cached := globalSCDisplayCache.get(displayID); cached != 0 {
			return cached, nil
		}

		gen := globalSCDisplayCache.currentGeneration()
		displays, err := fetchShareableDisplays(ctx)
		if err != nil {
			return 0, err
		}
		var found id
		for _, d := range displays {
			if msgUint32(d, sel("displayID")) == displayID {
				found = retain(d)
				break
			}
		}
		stored := globalSCDisplayCache.populate(displays, gen)
		releaseObjC(displays...)
		if found != 0 {
			if stored {
				return found, nil
			}
			if cgDisplayIsActive(displayID) != 1 {
				releaseObjC(found)
				InvalidateCaptureDisplay(displayID)
				return 0, displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
			}
			if attempt+1 < maxAttempts {
				if cached := globalSCDisplayCache.get(displayID); cached != 0 {
					releaseObjC(found)
					return cached, nil
				}
				releaseObjC(found)
				continue
			}
			return found, nil
		}

		InvalidateCaptureDisplay(displayID)
		if attempt+1 < maxAttempts {
			if cgDisplayIsActive(displayID) != 1 {
				return 0, displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
			}
			timer := time.NewTimer(150 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return 0, displaycore.NewFailure(displaycore.CodeCancelled, "Screen capture was cancelled.")
			case <-timer.C:
			}
		}
	}

	InvalidateCaptureDisplay(displayID)
	return 0, displaycore.NewFailure(displaycore.CodeOffline, "ScreenCaptureKit could not see this virtual display.")
}

func fetchShareableDisplays(ctx context.Context) ([]id, error) {
	type res struct {
		displays []id
		errMsg   string
	}
	done := make(chan res, 1)
	var blk objc.Block
	withAutoreleasePool(func() {
		blk = objc.NewBlock(func(_ objc.Block, content id, errObj id) {
			withAutoreleasePool(func() {
				if errObj != 0 {
					done <- res{errMsg: nsErrorText(errObj)}
					return
				}
				if content == 0 {
					done <- res{errMsg: "SCShareableContent returned nil content."}
					return
				}
				arr := send(content, "displays")
				n := sendInt(arr, "count")
				out := make([]id, 0, n)
				for i := int64(0); i < n; i++ {
					if d := send(arr, "objectAtIndex:", uintptr(i)); d != 0 {
						out = append(out, retain(d))
					}
				}
				done <- res{displays: out}
			})
		})
		send(nsClass("SCShareableContent"),
			"getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:",
			boolArg(false),
			boolArg(false),
			uintptr(blk),
		)
	})

	select {
	case r := <-done:
		withAutoreleasePool(func() { blk.Release() })
		if r.errMsg != "" {
			return nil, displaycore.NewFailure(displaycore.CodeCaptureFailed, r.errMsg)
		}
		return r.displays, nil
	case <-ctx.Done():
		go func() {
			r := <-done
			withAutoreleasePool(func() {
				for _, d := range r.displays {
					release(d)
				}
				blk.Release()
			})
		}()
		return nil, displaycore.NewFailure(displaycore.CodeCancelled, "Screen capture was cancelled.")
	}
}

func captureScreenshotPNG(ctx context.Context, displayID uint32) (displaycore.ScreenshotData, error) {
	scDisp, err := scDisplayForID(ctx, displayID)
	if err != nil {
		return displaycore.ScreenshotData{}, err
	}
	defer releaseObjC(scDisp)

	w, h := displayBackingPixels(displayID)
	if w <= 0 || h <= 0 {
		InvalidateCaptureDisplay(displayID)
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
	}

	type res struct {
		cgImg  uintptr
		errMsg string
	}
	done := make(chan res, 1)
	var blk objc.Block
	withAutoreleasePool(func() {
		filter := send(send(nsClass("SCContentFilter"), "alloc"), "initWithDisplay:excludingWindows:",
			uintptr(scDisp), uintptr(nsArray()))
		defer release(filter)

		cfg := send(send(nsClass("SCStreamConfiguration"), "alloc"), "init")
		defer release(cfg)
		msgSetInt(cfg, sel("setWidth:"), int64(w))
		msgSetInt(cfg, sel("setHeight:"), int64(h))
		msgSetBool(cfg, sel("setShowsCursor:"), false)
		msgSetUint32(cfg, sel("setPixelFormat:"), kCVPixelFormatType_32BGRA)
		if kCGColorSpaceSRGBVal != 0 {
			send(cfg, "setColorSpaceName:", kCGColorSpaceSRGBVal)
		}

		blk = objc.NewBlock(func(_ objc.Block, img uintptr, errObj id) {
			withAutoreleasePool(func() {
				if errObj != 0 {
					done <- res{errMsg: nsErrorText(errObj)}
					return
				}
				if img == 0 {
					done <- res{errMsg: "SCScreenshotManager returned a nil image."}
					return
				}
				done <- res{cgImg: cfRetain(img)}
			})
		})
		send(nsClass("SCScreenshotManager"),
			"captureImageWithFilter:configuration:completionHandler:",
			uintptr(filter),
			uintptr(cfg),
			uintptr(blk),
		)
	})

	var cgImg uintptr
	select {
	case r := <-done:
		withAutoreleasePool(func() { blk.Release() })
		if r.errMsg != "" {
			InvalidateCaptureDisplay(displayID)
			return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, r.errMsg)
		}
		cgImg = r.cgImg
	case <-ctx.Done():
		go func() {
			r := <-done
			withAutoreleasePool(func() {
				if r.cgImg != 0 {
					cgImageRelease(r.cgImg)
				}
				blk.Release()
			})
		}()
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCancelled, "Screenshot capture was cancelled.")
	}
	defer cgImageRelease(cgImg)

	rgba, imgW, imgH, nonUniform, err := extractRGBAFromCGImage(cgImg)
	if err != nil {
		return displaycore.ScreenshotData{}, err
	}
	img := &image.RGBA{
		Pix:    rgba,
		Stride: imgW * 4,
		Rect:   image.Rect(0, 0, imgW, imgH),
	}
	var buf bytes.Buffer
	hasher := sha256.New()
	mw := io.MultiWriter(&buf, hasher)
	enc := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: macPNGBufferPool}
	if err := enc.Encode(mw, img); err != nil {
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, fmt.Sprintf("Could not encode PNG: %v.", err))
	}
	data := buf.Bytes()
	if len(data) > displaycore.MaxInlinePNGBytes {
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Screenshot exceeds the 32 MiB inline limit; pass --output or outputPath to write directly to disk.")
	}
	return displaycore.ScreenshotData{
		Data:             data,
		SHA256:           hex.EncodeToString(hasher.Sum(nil)),
		Width:            imgW,
		Height:           imgH,
		NonUniformPixels: nonUniform,
	}, nil
}

func extractRGBAFromCGImage(cgImg uintptr) ([]byte, int, int, bool, error) {
	w := int(cgImageGetWidth(cgImg))
	h := int(cgImageGetHeight(cgImg))
	if w <= 0 || h <= 0 {
		return nil, 0, 0, false, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Captured image has invalid dimensions.")
	}
	stride := w * 4

	// Fast path: bypass CGBitmapContextDrawImage when the CGImage is already 32bpp 8bpc BGRA or RGBA.
	if cgImageGetBitsPerPixel(cgImg) == 32 && cgImageGetBitsPerComponent(cgImg) == 8 {
		info := cgImageGetBitmapInfo(cgImg)
		byteOrder := info & kCGBitmapByteOrderMask
		alphaInfo := info & kCGBitmapAlphaInfoMask
		isBGRA := byteOrder == kCGBitmapByteOrder32Little &&
			(alphaInfo == kCGImageAlphaPremultipliedFirst || alphaInfo == kCGImageAlphaNoneSkipFirst)
		isRGBA := (byteOrder == kCGBitmapByteOrder32Big || byteOrder == kCGBitmapByteOrderDefault) &&
			(alphaInfo == kCGImageAlphaPremultipliedLast || alphaInfo == kCGImageAlphaNoneSkipLast)
		if isBGRA || isRGBA {
			bpr := int(cgImageGetBytesPerRow(cgImg))
			if bpr >= stride {
				if provider := cgImageGetDataProvider(cgImg); provider != 0 {
					if dataRef := cgDataProviderCopyData(provider); dataRef != 0 {
						defer cfRelease(dataRef)
						needBytes := int64(bpr*(h-1) + stride)
						if ptr := cfDataGetBytePtr(dataRef); ptr != nil && cfDataGetLength(dataRef) >= needBytes {
							src := unsafe.Slice((*byte)(ptr), int(needBytes))
							forceOpaque := alphaInfo == kCGImageAlphaNoneSkipFirst || alphaInfo == kCGImageAlphaNoneSkipLast
							var (
								pix        []byte
								nonUniform bool
							)
							if isBGRA {
								pix, nonUniform = bgraToRGBAAndProbe(nil, src, w, h, bpr, forceOpaque)
							} else {
								pix, nonUniform = copyRGBAAndProbe(nil, src, w, h, bpr, forceOpaque)
							}
							return pix, w, h, nonUniform, nil
						}
					}
				}
			}
		}
	}

	pix := make([]byte, stride*h)
	var space uintptr
	if kCGColorSpaceSRGBVal != 0 {
		space = cgColorSpaceCreateWithName(kCGColorSpaceSRGBVal)
	}
	if space == 0 {
		space = cgColorSpaceCreateDeviceRGB()
	}
	if space == 0 {
		return nil, 0, 0, false, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Could not create color space for screenshot.")
	}
	defer cgColorSpaceRelease(space)

	bitmapInfo := kCGBitmapByteOrder32Big | kCGImageAlphaNoneSkipLast
	ctx := cgBitmapContextCreate(unsafe.Pointer(&pix[0]), uintptr(w), uintptr(h), 8, uintptr(stride), space, bitmapInfo)
	if ctx == 0 {
		return nil, 0, 0, false, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Could not create bitmap context for screenshot.")
	}
	defer cgContextRelease(ctx)

	cgContextDrawImage(ctx, cgRect{
		Origin: cgPoint{X: 0, Y: 0},
		Size:   cgSize{Width: float64(w), Height: float64(h)},
	}, cgImg)
	pix, nonUniform := copyRGBAAndProbe(pix, pix, w, h, stride, true)
	return pix, w, h, nonUniform, nil
}

// Single-registration Objective-C delegate/output class routing all SCStream callbacks by self pointer.
var (
	streamOutputOnce   sync.Once
	streamOutputClass  id
	streamRegistrySync sync.Map // id (AgentScreenStreamOutput self) -> *macPreviewStream
)

func ensureStreamOutputClass() id {
	streamOutputOnce.Do(func() {
		var protos []*objc.Protocol
		if p := objc.GetProtocol("SCStreamOutput"); p != nil {
			protos = append(protos, p)
		}
		if p := objc.GetProtocol("SCStreamDelegate"); p != nil {
			protos = append(protos, p)
		}
		cls, err := objc.RegisterClass(
			"AgentScreenStreamOutput",
			objc.GetClass("NSObject"),
			protos,
			nil,
			[]objc.MethodDef{
				{
					Cmd: sel("stream:didOutputSampleBuffer:ofType:"),
					Fn: func(self id, _ objc.SEL, _ id, sampleBuffer uintptr, outputType int64) {
						v, ok := streamRegistrySync.Load(self)
						if !ok {
							return
						}
						withAutoreleasePool(func() {
							v.(*macPreviewStream).handleSampleBuffer(sampleBuffer, outputType)
						})
					},
				},
				{
					Cmd: sel("stream:didStopWithError:"),
					Fn: func(self id, _ objc.SEL, _ id, errObj id) {
						v, ok := streamRegistrySync.Load(self)
						if !ok {
							return
						}
						var msg string
						withAutoreleasePool(func() {
							msg = nsErrorText(errObj)
						})
						v.(*macPreviewStream).handleStoppedWithError(msg)
					},
				},
			},
		)
		if err != nil {
			panic(fmt.Sprintf("macos: failed to register AgentScreenStreamOutput: %v", err))
		}
		streamOutputClass = id(cls)
	})
	return streamOutputClass
}

type macPreviewStream struct {
	mu         sync.Mutex
	displayID  uint32
	profile    displaycore.PreviewCaptureProfile
	streamObj  id
	outputObj  id
	frameQueue uintptr
	active     bool
	seq        atomic.Uint64
	onFrame    func(displaycore.FrameRGBA)
	onFailure  func(*displaycore.DisplayFailure)

	pendingMu    sync.Mutex
	accepting    bool
	pendingPB    uintptr // retained CVPixelBufferRef coalesced before swizzle
	pendingDirty []displaycore.DisplayRect
	dirtyKnown   bool
	frameSignal  chan struct{}
	workerStop   chan struct{}
	workerDone   chan struct{}
}

func (s *macPreviewStream) startWorkerLocked() {
	s.pendingMu.Lock()
	s.accepting = true
	s.pendingPB = 0
	s.pendingDirty = nil
	s.dirtyKnown = false
	s.pendingMu.Unlock()

	s.frameSignal = make(chan struct{}, 1)
	s.workerStop = make(chan struct{})
	s.workerDone = make(chan struct{})
	stopCh := s.workerStop
	doneCh := s.workerDone
	sigCh := s.frameSignal
	onFrame := s.onFrame
	go s.runFrameWorker(sigCh, stopCh, doneCh, onFrame)
}

func (s *macPreviewStream) stopWorker(stopCh, doneCh chan struct{}) {
	s.pendingMu.Lock()
	s.accepting = false
	leftover := s.pendingPB
	s.pendingPB = 0
	s.pendingDirty = nil
	s.dirtyKnown = false
	s.pendingMu.Unlock()
	if leftover != 0 {
		cfRelease(leftover)
	}
	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}
}

func (s *macPreviewStream) runFrameWorker(sigCh, stopCh, doneCh chan struct{}, onFrame func(displaycore.FrameRGBA)) {
	defer close(doneCh)
	for {
		select {
		case <-stopCh:
			s.drainPendingPB()
			return
		case <-sigCh:
			for {
				s.pendingMu.Lock()
				pb := s.pendingPB
				dirty := s.pendingDirty
				known := s.dirtyKnown
				s.pendingPB = 0
				s.pendingDirty = nil
				s.dirtyKnown = false
				s.pendingMu.Unlock()
				if pb == 0 {
					break
				}
				var dirtyRects []displaycore.DisplayRect
				if known && len(dirty) > 0 {
					dirtyRects = dirty
				}
				s.swizzleAndEmit(pb, dirtyRects, onFrame)
				cfRelease(pb)
				select {
				case <-stopCh:
					s.drainPendingPB()
					return
				default:
				}
			}
		}
	}
}

func (s *macPreviewStream) drainPendingPB() {
	s.pendingMu.Lock()
	pb := s.pendingPB
	s.pendingPB = 0
	s.pendingDirty = nil
	s.dirtyKnown = false
	s.pendingMu.Unlock()
	if pb != 0 {
		cfRelease(pb)
	}
}

func (s *macPreviewStream) swizzleAndEmit(pb uintptr, dirtyRects []displaycore.DisplayRect, onFrame func(displaycore.FrameRGBA)) {
	if onFrame == nil {
		return
	}
	if cvPixelBufferLockBaseAddress(pb, kCVPixelBufferLock_ReadOnly) != kCVReturnSuccess {
		return
	}
	defer cvPixelBufferUnlockBaseAddress(pb, kCVPixelBufferLock_ReadOnly)

	base := cvPixelBufferGetBaseAddress(pb)
	if base == nil {
		return
	}
	w := int(cvPixelBufferGetWidth(pb))
	h := int(cvPixelBufferGetHeight(pb))
	bpr := int(cvPixelBufferGetBytesPerRow(pb))
	if w <= 0 || h <= 0 || bpr < w*4 {
		return
	}
	src := unsafe.Slice((*byte)(base), bpr*h)

	// Emit an immutable RGBA slice per frame (DisplayStreamHub drains frame.Pix asynchronously).
	rgba := bgraToRGBA(nil, src, w, h, bpr)
	seq := s.seq.Add(1)
	onFrame(displaycore.FrameRGBA{
		Width:      w,
		Height:     h,
		Stride:     w * 4,
		Pix:        rgba,
		Seq:        seq,
		Timestamp:  time.Now(),
		DirtyRects: dirtyRects,
	})
}

func (s *macPreviewStream) Start(ctx context.Context) error {
	if cgDisplayIsActive(s.displayID) != 1 {
		return displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
	}
	scDisp, err := scDisplayForID(ctx, s.displayID)
	if err != nil {
		return err
	}
	defer releaseObjC(scDisp)

	if err := ctx.Err(); err != nil {
		return displaycore.NewFailure(displaycore.CodeCancelled, "Preview stream start was cancelled.")
	}

	s.mu.Lock()
	profile := s.profile
	s.mu.Unlock()

	var (
		streamObj, outputObj id
		frameQueue           uintptr
		startErr             error
	)
	done := make(chan string, 1)
	var blk objc.Block
	withAutoreleasePool(func() {
		filter := send(send(nsClass("SCContentFilter"), "alloc"), "initWithDisplay:excludingWindows:",
			uintptr(scDisp), uintptr(nsArray()))
		defer release(filter)

		cfg := buildSCStreamConfiguration(profile)
		defer release(cfg)

		outCls := ensureStreamOutputClass()
		outputObj = send(send(outCls, "alloc"), "init")
		streamRegistrySync.Store(outputObj, s)

		streamObj = send(send(nsClass("SCStream"), "alloc"), "initWithFilter:configuration:delegate:",
			uintptr(filter), uintptr(cfg), uintptr(outputObj))
		if streamObj == 0 {
			streamRegistrySync.Delete(outputObj)
			release(outputObj)
			outputObj = 0
			startErr = displaycore.NewFailure(displaycore.CodeCaptureFailed, "Could not create SCStream.")
			return
		}

		q := makeSerialQueue(fmt.Sprintf("dev.agentscreen.preview.frames.%d", s.displayID), qosClassUserInteractive)
		var nsErr id
		ok := sendBool(streamObj, "addStreamOutput:type:sampleHandlerQueue:error:",
			uintptr(outputObj), uintptr(kSCStreamOutputTypeScreen), q, uintptr(unsafe.Pointer(&nsErr)))
		if !ok {
			msg := nsErrorText(nsErr)
			if msg == "" {
				msg = "Failed to add SCStream output."
			}
			streamRegistrySync.Delete(outputObj)
			release(streamObj)
			release(outputObj)
			releaseDispatchQueue(q)
			streamObj, outputObj = 0, 0
			startErr = displaycore.NewFailure(displaycore.CodeCaptureFailed, msg)
			return
		}

		frameQueue = q
		s.mu.Lock()
		s.streamObj = streamObj
		s.outputObj = outputObj
		s.frameQueue = q
		s.active = true
		s.startWorkerLocked()
		s.mu.Unlock()

		blk = objc.NewBlock(func(_ objc.Block, errObj id) {
			withAutoreleasePool(func() {
				if errObj != 0 {
					done <- nsErrorText(errObj)
					return
				}
				done <- ""
			})
		})
		send(streamObj, "startCaptureWithCompletionHandler:", uintptr(blk))
	})
	if startErr != nil {
		return startErr
	}

	select {
	case errMsg := <-done:
		withAutoreleasePool(func() { blk.Release() })
		if errMsg != "" {
			s.cleanupStream()
			InvalidateCaptureDisplay(s.displayID)
			return displaycore.NewFailure(displaycore.CodeCaptureFailed, errMsg)
		}
		if ctx.Err() != nil {
			_ = s.Stop(context.Background())
			return displaycore.NewFailure(displaycore.CodeCancelled, "Preview stream start was cancelled.")
		}
		return nil
	case <-ctx.Done():
		// Transfer ownership immediately so concurrent Stop() never races or double-releases.
		s.mu.Lock()
		ownedStream := s.streamObj
		ownedOutput := s.outputObj
		ownedQueue := s.frameQueue
		stopCh := s.workerStop
		doneCh := s.workerDone
		s.active = false
		s.streamObj = 0
		s.outputObj = 0
		s.frameQueue = 0
		s.workerStop = nil
		s.workerDone = nil
		s.frameSignal = nil
		s.mu.Unlock()

		go func() {
			errMsg := <-done
			withAutoreleasePool(func() { blk.Release() })
			s.stopWorker(stopCh, doneCh)
			if errMsg == "" && ownedStream != 0 {
				// startCapture succeeded after cancellation: invoke stopCapture before releasing.
				stopDone := make(chan struct{}, 1)
				var stopBlk objc.Block
				withAutoreleasePool(func() {
					stopBlk = objc.NewBlock(func(_ objc.Block, _ id) {
						stopDone <- struct{}{}
					})
					send(ownedStream, "stopCaptureWithCompletionHandler:", uintptr(stopBlk))
				})
				<-stopDone
				withAutoreleasePool(func() {
					stopBlk.Release()
				})
			}
			releaseStreamObjects(ownedStream, ownedOutput, ownedQueue)
		}()
		_ = streamObj
		_ = outputObj
		_ = frameQueue
		return displaycore.NewFailure(displaycore.CodeCancelled, "Preview stream start was cancelled.")
	}
}

func releaseStreamObjects(streamObj, outputObj id, q uintptr) {
	if outputObj != 0 {
		streamRegistrySync.Delete(outputObj)
	}
	withAutoreleasePool(func() {
		if outputObj != 0 {
			release(outputObj)
		}
		if streamObj != 0 {
			release(streamObj)
		}
		releaseDispatchQueue(q)
	})
}

func (s *macPreviewStream) Update(ctx context.Context, profile displaycore.PreviewCaptureProfile) error {
	s.mu.Lock()
	s.profile = profile
	streamObj := s.streamObj
	active := s.active
	if streamObj != 0 && active {
		retain(streamObj)
	}
	s.mu.Unlock()

	if streamObj == 0 || !active {
		return displaycore.NewFailure(displaycore.CodeOffline, "Preview stream is not active.")
	}

	done := make(chan string, 1)
	var blk objc.Block
	withAutoreleasePool(func() {
		cfg := buildSCStreamConfiguration(profile)
		defer release(cfg)
		blk = objc.NewBlock(func(_ objc.Block, errObj id) {
			withAutoreleasePool(func() {
				if errObj != 0 {
					done <- nsErrorText(errObj)
					return
				}
				done <- ""
			})
		})
		send(streamObj, "updateConfiguration:completionHandler:", uintptr(cfg), uintptr(blk))
	})

	select {
	case errMsg := <-done:
		withAutoreleasePool(func() {
			blk.Release()
			release(streamObj)
		})
		if errMsg != "" {
			return displaycore.NewFailure(displaycore.CodeCaptureFailed, errMsg)
		}
		return nil
	case <-ctx.Done():
		go func() {
			<-done
			withAutoreleasePool(func() {
				blk.Release()
				release(streamObj)
			})
		}()
		return displaycore.NewFailure(displaycore.CodeCancelled, "Preview stream update was cancelled.")
	}
}

func (s *macPreviewStream) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.active = false
	streamObj := s.streamObj
	outputObj := s.outputObj
	frameQueue := s.frameQueue
	stopCh := s.workerStop
	doneCh := s.workerDone
	s.streamObj = 0
	s.outputObj = 0
	s.frameQueue = 0
	s.workerStop = nil
	s.workerDone = nil
	s.frameSignal = nil
	s.mu.Unlock()

	s.stopWorker(stopCh, doneCh)
	if streamObj == 0 {
		releaseStreamObjects(0, outputObj, frameQueue)
		return nil
	}

	done := make(chan struct{}, 1)
	var blk objc.Block
	withAutoreleasePool(func() {
		blk = objc.NewBlock(func(_ objc.Block, _ id) {
			done <- struct{}{}
		})
		send(streamObj, "stopCaptureWithCompletionHandler:", uintptr(blk))
	})

	select {
	case <-done:
		withAutoreleasePool(func() { blk.Release() })
		releaseStreamObjects(streamObj, outputObj, frameQueue)
		return nil
	case <-ctx.Done():
		// Never release streamObj/outputObj/frameQueue while stopCapture is in flight.
		go func() {
			<-done
			withAutoreleasePool(func() { blk.Release() })
			releaseStreamObjects(streamObj, outputObj, frameQueue)
		}()
		return nil
	}
}

func (s *macPreviewStream) cleanupStream() {
	s.mu.Lock()
	s.active = false
	streamObj := s.streamObj
	outputObj := s.outputObj
	frameQueue := s.frameQueue
	stopCh := s.workerStop
	doneCh := s.workerDone
	s.streamObj = 0
	s.outputObj = 0
	s.frameQueue = 0
	s.workerStop = nil
	s.workerDone = nil
	s.frameSignal = nil
	s.mu.Unlock()

	s.stopWorker(stopCh, doneCh)
	releaseStreamObjects(streamObj, outputObj, frameQueue)
}

func parseDirtyRects(attachmentDict uintptr, maxW, maxH int) ([]displaycore.DisplayRect, bool) {
	if attachmentDict == 0 || scStreamFrameInfoDirtyRectsVal == 0 || maxW <= 0 || maxH <= 0 {
		return nil, false
	}
	arr := cfDictionaryGetValue(attachmentDict, scStreamFrameInfoDirtyRectsVal)
	if arr == 0 || cfGetTypeID(arr) != cfArrayGetTypeID() {
		return nil, false
	}
	n := cfArrayGetCount(arr)
	if n <= 0 || n > 64 {
		return nil, false
	}
	out := make([]displaycore.DisplayRect, 0, n)
	for i := int64(0); i < n; i++ {
		dict := cfArrayGetValueAtIndex(arr, i)
		if dict == 0 {
			return nil, false
		}
		var r cgRect
		if !cgRectMakeWithDictionaryRep(dict, &r) {
			return nil, false
		}
		x0 := int(math.Floor(r.Origin.X))
		y0 := int(math.Floor(r.Origin.Y))
		x1 := int(math.Ceil(r.Origin.X + r.Size.Width))
		y1 := int(math.Ceil(r.Origin.Y + r.Size.Height))
		if x0 < 0 {
			x0 = 0
		}
		if y0 < 0 {
			y0 = 0
		}
		if x1 > maxW {
			x1 = maxW
		}
		if y1 > maxH {
			y1 = maxH
		}
		if x1 > x0 && y1 > y0 {
			out = append(out, displaycore.DisplayRect{
				X:      x0,
				Y:      y0,
				Width:  x1 - x0,
				Height: y1 - y0,
			})
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func (s *macPreviewStream) handleSampleBuffer(sampleBuffer uintptr, outputType int64) {
	if outputType != kSCStreamOutputTypeScreen || sampleBuffer == 0 {
		return
	}
	s.mu.Lock()
	active := s.active
	sigCh := s.frameSignal
	s.mu.Unlock()
	if !active || sigCh == nil {
		return
	}

	// Verify SCStreamFrameInfoStatus == SCFrameStatusComplete (0).
	attachments := cmSampleBufferGetSampleAttachmentsArray(sampleBuffer, false)
	if attachments == 0 || cfGetTypeID(attachments) != cfArrayGetTypeID() || cfArrayGetCount(attachments) == 0 {
		return
	}
	first := cfArrayGetValueAtIndex(attachments, 0)
	if first == 0 || scStreamFrameInfoStatusVal == 0 {
		return
	}
	status, ok := cfDictInt64(first, scStreamFrameInfoStatusVal)
	if !ok || status != kSCFrameStatusComplete {
		return
	}

	pb := cmSampleBufferGetImageBuffer(sampleBuffer)
	if pb == 0 {
		return
	}
	w := int(cvPixelBufferGetWidth(pb))
	h := int(cvPixelBufferGetHeight(pb))
	dirty, hasDirty := parseDirtyRects(first, w, h)

	// Coalesce CVPixelBufferRef BEFORE swizzling: superseded frames incur zero pixel work.
	s.pendingMu.Lock()
	if !s.accepting {
		s.pendingMu.Unlock()
		return
	}
	cfRetain(pb)
	oldPB := s.pendingPB
	s.pendingPB = pb
	if oldPB == 0 {
		s.pendingDirty = dirty
		s.dirtyKnown = hasDirty
	} else if s.dirtyKnown && hasDirty && len(s.pendingDirty)+len(dirty) <= 64 {
		s.pendingDirty = append(s.pendingDirty, dirty...)
	} else {
		// Superseded frame had unknown dirty rects or overflowed cap: force full-frame scan.
		s.pendingDirty = nil
		s.dirtyKnown = false
	}
	s.pendingMu.Unlock()

	if oldPB != 0 {
		cfRelease(oldPB)
	}
	select {
	case sigCh <- struct{}{}:
	default:
	}
}

func (s *macPreviewStream) handleStoppedWithError(errMsg string) {
	s.mu.Lock()
	if !s.active {
		s.mu.Unlock()
		return
	}
	s.active = false
	streamObj := s.streamObj
	outputObj := s.outputObj
	frameQueue := s.frameQueue
	stopCh := s.workerStop
	doneCh := s.workerDone
	s.streamObj = 0
	s.outputObj = 0
	s.frameQueue = 0
	s.workerStop = nil
	s.workerDone = nil
	s.frameSignal = nil
	onFailure := s.onFailure
	s.mu.Unlock()

	s.stopWorker(stopCh, doneCh)
	releaseStreamObjects(streamObj, outputObj, frameQueue)
	InvalidateCaptureDisplay(s.displayID)
	if onFailure != nil {
		onFailure(displaycore.NewFailureWithOptions(displaycore.CodeCaptureFailed, errMsg, "", true))
	}
}

func buildSCStreamConfiguration(profile displaycore.PreviewCaptureProfile) id {
	cfg := send(send(nsClass("SCStreamConfiguration"), "alloc"), "init")
	msgSetInt(cfg, sel("setWidth:"), int64(profile.Width))
	msgSetInt(cfg, sel("setHeight:"), int64(profile.Height))
	msgSetUint32(cfg, sel("setPixelFormat:"), kCVPixelFormatType_32BGRA)
	if kCGColorSpaceSRGBVal != 0 {
		send(cfg, "setColorSpaceName:", kCGColorSpaceSRGBVal)
	}
	fps := profile.FPS
	if fps < 1 {
		fps = 1
	}
	msgSetCMTime(cfg, sel("setMinimumFrameInterval:"), cmTime{
		Value:     1,
		Timescale: int32(fps),
		Flags:     cmTimeFlagsValid,
		Epoch:     0,
	})
	msgSetInt(cfg, sel("setQueueDepth:"), 4)
	msgSetBool(cfg, sel("setShowsCursor:"), profile.ShowsCursor)
	return cfg
}
