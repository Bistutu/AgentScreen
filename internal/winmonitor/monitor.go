package winmonitor

import (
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
