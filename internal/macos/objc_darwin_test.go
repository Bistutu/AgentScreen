//go:build darwin

package macos

import (
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func TestCABIStructSizesAndOffsets(t *testing.T) {
	var pt cgPoint
	if got := unsafe.Sizeof(pt); got != 16 {
		t.Fatalf("sizeof(cgPoint) = %d, want 16", got)
	}
	if unsafe.Offsetof(pt.X) != 0 || unsafe.Offsetof(pt.Y) != 8 {
		t.Fatalf("cgPoint offsets = (%d,%d), want (0,8)", unsafe.Offsetof(pt.X), unsafe.Offsetof(pt.Y))
	}

	var sz cgSize
	if got := unsafe.Sizeof(sz); got != 16 {
		t.Fatalf("sizeof(cgSize) = %d, want 16", got)
	}
	if unsafe.Offsetof(sz.Width) != 0 || unsafe.Offsetof(sz.Height) != 8 {
		t.Fatalf("cgSize offsets = (%d,%d), want (0,8)", unsafe.Offsetof(sz.Width), unsafe.Offsetof(sz.Height))
	}

	var rc cgRect
	if got := unsafe.Sizeof(rc); got != 32 {
		t.Fatalf("sizeof(cgRect) = %d, want 32", got)
	}
	if unsafe.Offsetof(rc.Origin) != 0 || unsafe.Offsetof(rc.Size) != 16 {
		t.Fatalf("cgRect offsets = (%d,%d), want (0,16)", unsafe.Offsetof(rc.Origin), unsafe.Offsetof(rc.Size))
	}

	var tm cmTime
	if got := unsafe.Sizeof(tm); got != 24 {
		t.Fatalf("sizeof(cmTime) = %d, want 24", got)
	}
	if unsafe.Offsetof(tm.Value) != 0 || unsafe.Offsetof(tm.Timescale) != 8 ||
		unsafe.Offsetof(tm.Flags) != 12 || unsafe.Offsetof(tm.Epoch) != 16 {
		t.Fatalf("cmTime offsets = (%d,%d,%d,%d), want (0,8,12,16)",
			unsafe.Offsetof(tm.Value), unsafe.Offsetof(tm.Timescale),
			unsafe.Offsetof(tm.Flags), unsafe.Offsetof(tm.Epoch))
	}
}

func TestReadOnlyDarwinProbes(t *testing.T) {
	// Read-only probe: MUST NOT create any virtual display.
	avail := IsVirtualDisplayAvailable()
	t.Logf("IsVirtualDisplayAvailable() = %v", avail)

	sck := IsScreenCaptureKitAvailable()
	t.Logf("IsScreenCaptureKitAvailable() = %v", sck)

	mainID := MainDisplayID()
	t.Logf("MainDisplayID() = %d", mainID)

	withAutoreleasePool(func() {
		const sample = "AgentScreen 纯 Go Objective-C ✓"
		ns := nsString(sample)
		if ns == 0 {
			t.Fatal("nsString returned nil")
		}
		if got := goString(ns); got != sample {
			t.Fatalf("goString(nsString(%q)) = %q", sample, got)
		}

		cf := cfString(sample)
		if cf == 0 {
			t.Fatal("cfString returned 0")
		}
		defer cfRelease(cf)
		if got := goCFString(cf); got != sample {
			t.Fatalf("goCFString(cfString(%q)) = %q", sample, got)
		}

		// Verify CFTypeID validation prevents AXValue/non-CFString crashes.
		if cfStringGetTypeID() == 0 || cfArrayGetTypeID() == 0 {
			t.Fatal("CFStringGetTypeID / CFArrayGetTypeID not loaded")
		}
		pt := cgPoint{X: 10, Y: 20}
		axVal := axValueCreate(kAXValueTypeCGPoint, unsafe.Pointer(&pt))
		if axVal != 0 {
			defer cfRelease(axVal)
			if got := goCFString(axVal); got != "" {
				t.Fatalf("goCFString(AXValue) = %q, want empty", got)
			}
		}
		if got := goCFString(cfBooleanTrueVal); got != "" {
			t.Fatalf("goCFString(CFBoolean) = %q, want empty", got)
		}
		if axAttrWindows == 0 || axCandAttrsArray == 0 || axBatchedAttrsArray == 0 || cfKeyNSScreenNumber == 0 {
			t.Fatal("cached immutable AX/CF constants not initialized")
		}
		if cfGetTypeID(axCandAttrsArray) != cfArrayGetTypeID() || cfGetTypeID(axBatchedAttrsArray) != cfArrayGetTypeID() {
			t.Fatal("cached AX attr arrays have wrong CFTypeID")
		}
		key := cfString("nonStringKey")
		defer cfRelease(key)
		kArr := [1]uintptr{key}
		vArr := [1]uintptr{cfBooleanTrueVal}
		dict := cfDictionaryCreate(0, &kArr[0], &vArr[0], 1, cfTypeDictKeyCallBacksAddr, cfTypeDictValCallBacksAddr)
		if dict != 0 {
			defer cfRelease(dict)
			if s, ok := cfDictString(dict, key); ok || s != "" {
				t.Fatalf("cfDictString on boolean value returned (%q, %v), want (\"\", false)", s, ok)
			}
		}

		if bw, bh := displayBackingPixels(mainID); bw <= 0 || bh <= 0 {
			t.Fatalf("displayBackingPixels(%d) = (%d,%d), want positive", mainID, bw, bh)
		}
	})

	unsub := subscribeDisplayReconfig(func(uint32, uint32) {})
	unsub()

	// Verify CGDisplayBounds struct return ABI on current arch (read-only).
	bounds := cgDisplayBounds(mainID)
	t.Logf("MainDisplayBounds = %+v", bounds)
	if bounds.Size.Width <= 0 || bounds.Size.Height <= 0 {
		t.Fatalf("unexpected main display bounds: %+v", bounds)
	}

	// Verify SCStreamConfiguration.setMinimumFrameInterval: CMTime ABI in-memory (no capture started).
	if IsScreenCaptureKitAvailable() {
		withAutoreleasePool(func() {
			cfg := send(send(nsClass("SCStreamConfiguration"), "alloc"), "init")
			if cfg == 0 {
				t.Fatal("SCStreamConfiguration alloc/init returned nil")
			}
			defer release(cfg)
			want := cmTime{Value: 1, Timescale: 30, Flags: cmTimeFlagsValid, Epoch: 0}
			msgSetCMTime(cfg, sel("setMinimumFrameInterval:"), want)
			var msgGetCMTime func(obj id, sel objc.SEL) cmTime
			purego.RegisterFunc(&msgGetCMTime, msgStretAddr)
			got := msgGetCMTime(cfg, sel("minimumFrameInterval"))
			if got != want {
				t.Fatalf("CMTime round-trip mismatch: got %+v, want %+v", got, want)
			}
			t.Logf("SCStreamConfiguration.minimumFrameInterval CMTime round-trip = %+v", got)
		})
	}

	// Verify objc.NewBlock creation/invocation/release lifecycle.
	called := false
	blk := objc.NewBlock(func(_ objc.Block, a, b uintptr) {
		called = true
	})
	blk.Invoke(uintptr(0), uintptr(0))
	blk.Release()
	if !called {
		t.Fatal("objc.NewBlock callback was not invoked")
	}
}
