package winmonitor

import (
	"encoding/binary"
	"fmt"
	"strings"
)

type Rect struct {
	Left   int32 `json:"left"`
	Top    int32 `json:"top"`
	Right  int32 `json:"right"`
	Bottom int32 `json:"bottom"`
}

func (r Rect) Width() int32  { return r.Right - r.Left }
func (r Rect) Height() int32 { return r.Bottom - r.Top }

func (r Rect) valid() bool { return r.Width() > 0 && r.Height() > 0 }

func (r Rect) overlaps(other Rect) bool {
	return other.valid() && r.Left < other.Right && other.Left < r.Right &&
		r.Top < other.Bottom && other.Top < r.Bottom
}

type Monitor struct {
	Device            string `json:"device"`
	Adapter           string `json:"adapter"`
	Bounds            Rect   `json:"bounds"`
	WorkArea          Rect   `json:"workArea"`
	Primary           bool   `json:"primary"`
	RecognizedVirtual bool   `json:"recognizedVirtual"`
}

// EffectiveWorkArea returns WorkArea when valid, falling back to Bounds.
func (m Monitor) EffectiveWorkArea() Rect {
	if m.WorkArea.valid() {
		return m.WorkArea
	}
	return m.Bounds
}

func recognizedAdapter(id, description string) bool {
	upper := strings.ToUpper(strings.TrimSpace(id))
	if upper == "ROOT\\MTTVDD" || strings.HasPrefix(upper, "ROOT\\MTTVDD\\") {
		return true
	}
	desc := strings.ToLower(strings.TrimSpace(description))
	return desc == "virtual display driver" || strings.HasPrefix(desc, "virtual display driver ")
}

// assertVirtualMonitor defensively validates that monitor is a non-primary recognized virtual display.
func assertVirtualMonitor(m Monitor) error {
	if m.Primary || !m.RecognizedVirtual || !m.Bounds.valid() {
		return fmt.Errorf("refusing capture on non-virtual or primary monitor %q", m.Device)
	}
	return nil
}

// swizzleBGRAToRGBAInPlaceSWAR64 converts tightly packed 32bpp little-endian BGRA pixels
// to RGBA in-place with alpha forced to 0xff using 4x-unrolled SWAR64 (8 pixels/iter),
// returning whether any two pixels differ in RGB.
func swizzleBGRAToRGBAInPlaceSWAR64(raw []byte) bool {
	n := len(raw) - (len(raw) % 4)
	if n < 4 {
		return false
	}
	const (
		rgbMask64 = uint64(0x00ffffff00ffffff)
		alpha64   = uint64(0xff000000ff000000)
		rMask64   = uint64(0x00ff000000ff0000)
		bMask64   = uint64(0x000000ff000000ff)
		gMask64   = uint64(0x0000ff000000ff00)
	)
	ref := binary.LittleEndian.Uint32(raw[0:4]) & 0x00ffffff
	ref64 := uint64(ref) | (uint64(ref) << 32)
	var diff uint64
	i := 0
	for ; i+32 <= n; i += 32 {
		v0 := binary.LittleEndian.Uint64(raw[i : i+8])
		v1 := binary.LittleEndian.Uint64(raw[i+8 : i+16])
		v2 := binary.LittleEndian.Uint64(raw[i+16 : i+24])
		v3 := binary.LittleEndian.Uint64(raw[i+24 : i+32])
		diff |= ((v0 & rgbMask64) ^ ref64) | ((v1 & rgbMask64) ^ ref64) |
			((v2 & rgbMask64) ^ ref64) | ((v3 & rgbMask64) ^ ref64)
		binary.LittleEndian.PutUint64(raw[i:i+8], ((v0&rMask64)>>16)|((v0&bMask64)<<16)|(v0&gMask64)|alpha64)
		binary.LittleEndian.PutUint64(raw[i+8:i+16], ((v1&rMask64)>>16)|((v1&bMask64)<<16)|(v1&gMask64)|alpha64)
		binary.LittleEndian.PutUint64(raw[i+16:i+24], ((v2&rMask64)>>16)|((v2&bMask64)<<16)|(v2&gMask64)|alpha64)
		binary.LittleEndian.PutUint64(raw[i+24:i+32], ((v3&rMask64)>>16)|((v3&bMask64)<<16)|(v3&gMask64)|alpha64)
	}
	for ; i+8 <= n; i += 8 {
		v := binary.LittleEndian.Uint64(raw[i : i+8])
		diff |= (v & rgbMask64) ^ ref64
		binary.LittleEndian.PutUint64(raw[i:i+8], ((v&rMask64)>>16)|((v&bMask64)<<16)|(v&gMask64)|alpha64)
	}
	for ; i+4 <= n; i += 4 {
		v := binary.LittleEndian.Uint32(raw[i : i+4])
		diff |= uint64((v & 0x00ffffff) ^ ref)
		raw[i] = byte(v >> 16)
		raw[i+1] = byte(v >> 8)
		raw[i+2] = byte(v)
		raw[i+3] = 0xff
	}
	return diff != 0
}

func selectVirtual(displays []Monitor, device string) (Monitor, error) {
	for index, target := range displays {
		if !strings.EqualFold(device, target.Device) || !target.RecognizedVirtual ||
			target.Primary || !target.Bounds.valid() {
			continue
		}
		for otherIndex, other := range displays {
			if otherIndex != index && target.Bounds.overlaps(other.Bounds) {
				return Monitor{}, fmt.Errorf("use an extended virtual display with its own desktop area")
			}
		}
		return target, nil
	}
	return Monitor{}, fmt.Errorf("select a connected, non-primary Virtual Display Driver output from agentscreen list")
}
