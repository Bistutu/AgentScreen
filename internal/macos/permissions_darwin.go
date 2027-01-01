//go:build darwin

package macos

import (
	"errors"
	"os/exec"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/Bistutu/AgentScreen/internal/service"
)

// MacPermissionProvider implements displaycore.PermissionProviding via pure-Go CoreGraphics & AX APIs.
type MacPermissionProvider struct{}

// NewPermissionProvider returns a native macOS PermissionProviding implementation.
func NewPermissionProvider() displaycore.PermissionProviding {
	return &MacPermissionProvider{}
}

// ScreenRecordingStatus implements displaycore.PermissionProviding.
func (*MacPermissionProvider) ScreenRecordingStatus() displaycore.PermissionStatus {
	loadFrameworks()
	if cgPreflightScreenCaptureAccess() {
		return displaycore.PermissionGranted
	}
	return displaycore.PermissionDenied
}

// AccessibilityStatus implements displaycore.PermissionProviding.
func (*MacPermissionProvider) AccessibilityStatus() displaycore.PermissionStatus {
	loadFrameworks()
	if axIsProcessTrusted() {
		return displaycore.PermissionGranted
	}
	return displaycore.PermissionDenied
}

// RequestScreenRecording prompts macOS for Screen & System Audio Recording access.
func (*MacPermissionProvider) RequestScreenRecording() {
	loadFrameworks()
	_ = cgRequestScreenCaptureAccess()
}

// RequestAccessibility prompts macOS for Accessibility access.
func (*MacPermissionProvider) RequestAccessibility() {
	loadFrameworks()
	if cfBooleanTrueVal == 0 {
		_ = axIsProcessTrusted()
		return
	}
	key := cfString("AXTrustedCheckOptionPrompt")
	defer cfRelease(key)
	keys := [1]uintptr{key}
	vals := [1]uintptr{cfBooleanTrueVal}
	opts := cfDictionaryCreate(0, &keys[0], &vals[0], 1, cfTypeDictKeyCallBacksAddr, cfTypeDictValCallBacksAddr)
	if opts == 0 {
		_ = axIsProcessTrusted()
		return
	}
	defer cfRelease(opts)
	_ = axIsProcessTrustedWithOptions(opts)
}

// OpenSystemSettings opens the macOS System Settings pane for the requested permission kind.
func OpenSystemSettings(kind displaycore.PermissionKind) error {
	rawURL := service.SystemSettingsURL(kind)
	if rawURL == "" {
		return errors.New("unsupported permission kind")
	}
	var opened bool
	withAutoreleasePool(func() {
		url := send(nsClass("NSURL"), "URLWithString:", uintptr(nsString(rawURL)))
		if url == 0 {
			return
		}
		ws := send(nsClass("NSWorkspace"), "sharedWorkspace")
		opened = sendBool(ws, "openURL:", uintptr(url))
	})
	if !opened {
		return errors.New("failed to open macOS System Settings")
	}
	return nil
}

// CopyPNGToClipboard writes PNG bytes (and TIFF representation if decodable) to NSPasteboard.generalPasteboard.
func CopyPNGToClipboard(pngBytes []byte) error {
	if len(pngBytes) == 0 {
		return errors.New("empty PNG data")
	}
	var ok bool
	withAutoreleasePool(func() {
		item := send(send(nsClass("NSPasteboardItem"), "alloc"), "init")
		if item == 0 {
			return
		}
		defer release(item)

		data := nsData(pngBytes)
		pngType := nsString("public.png")
		sendBool(item, "setData:forType:", uintptr(data), uintptr(pngType))

		if img := send(send(nsClass("NSImage"), "alloc"), "initWithData:", uintptr(data)); img != 0 {
			if tiff := send(img, "TIFFRepresentation"); tiff != 0 {
				sendBool(item, "setData:forType:", uintptr(tiff), uintptr(nsString("public.tiff")))
			}
			release(img)
		}

		pb := send(nsClass("NSPasteboard"), "generalPasteboard")
		if pb == 0 {
			return
		}
		send(pb, "clearContents")
		ok = sendBool(pb, "writeObjects:", uintptr(nsArray(item)))
	})
	if !ok {
		return errors.New("failed to copy PNG to clipboard")
	}
	return nil
}

// RevealInFinder reveals path in macOS Finder using /usr/bin/open -R.
func RevealInFinder(path string) error {
	if path == "" {
		return errors.New("empty path")
	}
	return exec.Command("/usr/bin/open", "-R", path).Run()
}
