//go:build darwin

package macos

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/safety"
	"github.com/ebitengine/purego/objc"
)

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
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation != expectedGen {
		return false
	}
	for _, old := range c.displays {
		release(old)
	}
	c.displays = make(map[uint32]id, len(displays))
	for _, d := range displays {
		did := msgUint32(d, sel("displayID"))
		if did != 0 {
			c.displays[did] = retain(d)
		}
	}
	return true
}

func (c *scDisplayCache) invalidate(displayID uint32) {
	c.mu.Lock()
	c.generation++
	if old := c.displays[displayID]; old != 0 {
		delete(c.displays, displayID)
		c.mu.Unlock()
		release(old)
		return
	}
	c.mu.Unlock()
}

func (c *scDisplayCache) invalidateAll() {
	c.mu.Lock()
	c.generation++
	oldMap := c.displays
	c.displays = make(map[uint32]id)
	c.mu.Unlock()
	for _, old := range oldMap {
		release(old)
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
		for _, d := range displays {
			release(d)
		}
		if found != 0 {
			if stored {
				return found, nil
			}
			if cgDisplayIsActive(displayID) != 1 {
				release(found)
				InvalidateCaptureDisplay(displayID)
				return 0, displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
			}
			if attempt+1 < maxAttempts {
				if cached := globalSCDisplayCache.get(displayID); cached != 0 {
					release(found)
					return cached, nil
				}
				release(found)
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
		send(nsClass("SCShareableContent"),
			"getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:",
			boolArg(false),
			boolArg(false),
			uintptr(blk),
		)
	})

	select {
	case r := <-done:
		blk.Release()
		if r.errMsg != "" {
			return nil, displaycore.NewFailure(displaycore.CodeCaptureFailed, r.errMsg)
		}
		return r.displays, nil
	case <-ctx.Done():
		go func() {
			r := <-done
			for _, d := range r.displays {
				release(d)
			}
			blk.Release()
		}()
		return nil, displaycore.NewFailure(displaycore.CodeCancelled, "Screen capture was cancelled.")
	}
}

func captureScreenshotPNG(ctx context.Context, displayID uint32) (displaycore.ScreenshotData, error) {
	scDisp, err := scDisplayForID(ctx, displayID)
	if err != nil {
		return displaycore.ScreenshotData{}, err
	}
	defer release(scDisp)

	w := int(cgDisplayPixelsWide(displayID))
	h := int(cgDisplayPixelsHigh(displayID))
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
		blk.Release()
		if r.errMsg != "" {
			InvalidateCaptureDisplay(displayID)
			return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, r.errMsg)
		}
		cgImg = r.cgImg
	case <-ctx.Done():
		go func() {
			r := <-done
			if r.cgImg != 0 {
				cgImageRelease(r.cgImg)
			}
			blk.Release()
		}()
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCancelled, "Screenshot capture was cancelled.")
	}
	defer cgImageRelease(cgImg)

	rgba, imgW, imgH, err := extractRGBAFromCGImage(cgImg)
	if err != nil {
		return displaycore.ScreenshotData{}, err
	}
	img := &image.NRGBA{
		Pix:    rgba,
		Stride: imgW * 4,
		Rect:   image.Rect(0, 0, imgW, imgH),
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, fmt.Sprintf("Could not encode PNG: %v.", err))
	}
	data := buf.Bytes()
	if len(data) > displaycore.MaxInlinePNGBytes {
		return displaycore.ScreenshotData{}, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Screenshot exceeds the 32 MiB inline limit; pass --output or outputPath to write directly to disk.")
	}
	return displaycore.ScreenshotData{
		Data:   data,
		SHA256: displaycore.SHA256Hex(data),
		Width:  imgW,
		Height: imgH,
	}, nil
}

func extractRGBAFromCGImage(cgImg uintptr) ([]byte, int, int, error) {
	w := int(cgImageGetWidth(cgImg))
	h := int(cgImageGetHeight(cgImg))
	if w <= 0 || h <= 0 {
		return nil, 0, 0, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Captured image has invalid dimensions.")
	}
	stride := w * 4
	pix := make([]byte, stride*h)
	var space uintptr
	if kCGColorSpaceSRGBVal != 0 {
		space = cgColorSpaceCreateWithName(kCGColorSpaceSRGBVal)
	}
	if space == 0 {
		space = cgColorSpaceCreateDeviceRGB()
	}
	if space == 0 {
		return nil, 0, 0, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Could not create color space for screenshot.")
	}
	defer cgColorSpaceRelease(space)

	bitmapInfo := kCGBitmapByteOrder32Big | kCGImageAlphaPremultipliedLast
	ctx := cgBitmapContextCreate(unsafe.Pointer(&pix[0]), uintptr(w), uintptr(h), 8, uintptr(stride), space, bitmapInfo)
	if ctx == 0 {
		return nil, 0, 0, displaycore.NewFailure(displaycore.CodeCaptureFailed, "Could not create bitmap context for screenshot.")
	}
	defer cgContextRelease(ctx)

	cgContextDrawImage(ctx, cgRect{
		Origin: cgPoint{X: 0, Y: 0},
		Size:   cgSize{Width: float64(w), Height: float64(h)},
	}, cgImg)
	return pix, w, h, nil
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
						v.(*macPreviewStream).handleSampleBuffer(sampleBuffer, outputType)
					},
				},
				{
					Cmd: sel("stream:didStopWithError:"),
					Fn: func(self id, _ objc.SEL, _ id, errObj id) {
						v, ok := streamRegistrySync.Load(self)
						if !ok {
							return
						}
						msg := nsErrorText(errObj)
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
}

func (s *macPreviewStream) Start(ctx context.Context) error {
	if cgDisplayIsActive(s.displayID) != 1 {
		return displaycore.NewFailure(displaycore.CodeOffline, "This virtual display went offline.")
	}
	scDisp, err := scDisplayForID(ctx, s.displayID)
	if err != nil {
		return err
	}
	defer release(scDisp)

	if err := ctx.Err(); err != nil {
		return displaycore.NewFailure(displaycore.CodeCancelled, "Preview stream start was cancelled.")
	}

	s.mu.Lock()
	profile := s.profile
	s.mu.Unlock()

	var streamObj, outputObj id
	var startErr error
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
			streamObj, outputObj = 0, 0
			startErr = displaycore.NewFailure(displaycore.CodeCaptureFailed, msg)
			return
		}

		s.mu.Lock()
		s.streamObj = streamObj
		s.outputObj = outputObj
		s.frameQueue = q
		s.active = true
		s.mu.Unlock()

		blk = objc.NewBlock(func(_ objc.Block, errObj id) {
			if errObj != 0 {
				done <- nsErrorText(errObj)
				return
			}
			done <- ""
		})
		send(streamObj, "startCaptureWithCompletionHandler:", uintptr(blk))
	})
	if startErr != nil {
		return startErr
	}

	select {
	case errMsg := <-done:
		blk.Release()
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
		go func() {
			<-done
			blk.Release()
			s.cleanupStream()
		}()
		return displaycore.NewFailure(displaycore.CodeCancelled, "Preview stream start was cancelled.")
	}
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
	defer release(streamObj)

	done := make(chan string, 1)
	var blk objc.Block
	withAutoreleasePool(func() {
		cfg := buildSCStreamConfiguration(profile)
		defer release(cfg)
		blk = objc.NewBlock(func(_ objc.Block, errObj id) {
			if errObj != 0 {
				done <- nsErrorText(errObj)
				return
			}
			done <- ""
		})
		send(streamObj, "updateConfiguration:completionHandler:", uintptr(cfg), uintptr(blk))
	})

	select {
	case errMsg := <-done:
		blk.Release()
		if errMsg != "" {
			return displaycore.NewFailure(displaycore.CodeCaptureFailed, errMsg)
		}
		return nil
	case <-ctx.Done():
		go func() {
			<-done
			blk.Release()
		}()
		return displaycore.NewFailure(displaycore.CodeCancelled, "Preview stream update was cancelled.")
	}
}

func (s *macPreviewStream) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.active = false
	streamObj := s.streamObj
	outputObj := s.outputObj
	s.streamObj = 0
	s.outputObj = 0
	s.mu.Unlock()

	if outputObj != 0 {
		streamRegistrySync.Delete(outputObj)
		defer release(outputObj)
	}
	if streamObj == 0 {
		return nil
	}
	defer release(streamObj)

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
		blk.Release()
		return nil
	case <-ctx.Done():
		go func() {
			<-done
			blk.Release()
		}()
		return nil
	}
}

func (s *macPreviewStream) cleanupStream() {
	s.mu.Lock()
	s.active = false
	streamObj := s.streamObj
	outputObj := s.outputObj
	s.streamObj = 0
	s.outputObj = 0
	s.mu.Unlock()

	if outputObj != 0 {
		streamRegistrySync.Delete(outputObj)
		release(outputObj)
	}
	if streamObj != 0 {
		release(streamObj)
	}
}

func (s *macPreviewStream) handleSampleBuffer(sampleBuffer uintptr, outputType int64) {
	if outputType != kSCStreamOutputTypeScreen || sampleBuffer == 0 {
		return
	}
	s.mu.Lock()
	active := s.active
	onFrame := s.onFrame
	s.mu.Unlock()
	if !active || onFrame == nil {
		return
	}

	// Verify SCStreamFrameInfoStatus == SCFrameStatusComplete (0).
	attachments := cmSampleBufferGetSampleAttachmentsArray(sampleBuffer, false)
	if attachments == 0 || cfArrayGetCount(attachments) == 0 {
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

	// Copy into a dedicated RGBA slice so downstream consumers can retain it safely across frames.
	rgba := bgraToRGBA(nil, src, w, h, bpr)
	seq := s.seq.Add(1)
	onFrame(displaycore.FrameRGBA{
		Width:     w,
		Height:    h,
		Stride:    w * 4,
		Pix:       rgba,
		Seq:       seq,
		Timestamp: time.Now(),
	})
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
	s.streamObj = 0
	s.outputObj = 0
	onFailure := s.onFailure
	s.mu.Unlock()

	if outputObj != 0 {
		streamRegistrySync.Delete(outputObj)
		release(outputObj)
	}
	if streamObj != 0 {
		release(streamObj)
	}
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
