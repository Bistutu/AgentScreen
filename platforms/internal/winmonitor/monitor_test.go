package winmonitor

import "testing"

func TestRecognizedAdapter(t *testing.T) {
	for _, tc := range []struct {
		id, name string
		want     bool
	}{
		{`Root\MttVDD`, "Indirect display adapter", true},
		{`Root\MttVDD\0002`, "Indirect display adapter", true},
		{"", "virtual display driver", true},
		{"", "Virtual Display Driver (HDR)", true},
		{"", "Virtual Display Driver by MTT", true},
		{`ROOT\MTTVDD_OTHER\0000`, "Unknown adapter", false},
		{`PCI\VEN_10DE`, "Display adapter", false},
		{`PCI\VEN_8086`, "Virtual Display DriverX", false},
	} {
		if got := recognizedAdapter(tc.id, tc.name); got != tc.want {
			t.Errorf("recognizedAdapter(%q, %q) = %t, want %t", tc.id, tc.name, got, tc.want)
		}
	}
}

func TestEffectiveWorkArea(t *testing.T) {
	bounds := Rect{Left: 1920, Top: 0, Right: 3840, Bottom: 1080}
	work := Rect{Left: 1920, Top: 0, Right: 3840, Bottom: 1040}
	if got := (Monitor{Bounds: bounds, WorkArea: work}).EffectiveWorkArea(); got != work {
		t.Fatalf("got %+v, want %+v", got, work)
	}
	if got := (Monitor{Bounds: bounds}).EffectiveWorkArea(); got != bounds {
		t.Fatalf("empty WorkArea should fall back to Bounds: got %+v, want %+v", got, bounds)
	}
}

func TestSelectVirtual(t *testing.T) {
	const device = `\\.\DISPLAY2`
	primary := Monitor{Device: `\\.\DISPLAY1`, Primary: true, Bounds: Rect{0, 0, 1920, 1080}}
	virtual := Monitor{Device: device, RecognizedVirtual: true, Bounds: Rect{-3840, 0, 0, 2160}}
	mirror := Monitor{Device: device, RecognizedVirtual: true, Bounds: primary.Bounds}
	partial := Monitor{Device: device, RecognizedVirtual: true, Bounds: Rect{1919, 100, 3200, 900}}
	empty := Monitor{Device: device, RecognizedVirtual: true, Bounds: Rect{1920, 0, 1920, 2160}}
	primaryVirtual := virtual
	primaryVirtual.Primary = true
	physicalSecondary := virtual
	physicalSecondary.RecognizedVirtual = false
	for _, tc := range []struct {
		name     string
		displays []Monitor
		pick     string
		want     bool
	}{
		{"extended with a shared edge", []Monitor{primary, virtual}, `\\.\display2`, true},
		{"mirrored", []Monitor{primary, mirror}, device, false},
		{"overlap at one pixel", []Monitor{primary, partial}, device, false},
		{"empty work space", []Monitor{primary, empty}, device, false},
		{"virtual is primary", []Monitor{primaryVirtual}, device, false},
		{"physical secondary", []Monitor{primary, physicalSecondary}, device, false},
		{"missing", []Monitor{primary}, device, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			monitor, err := selectVirtual(tc.displays, tc.pick)
			if (err == nil) != tc.want {
				t.Fatalf("selectVirtual returned %v, %v, want success = %t", monitor, err, tc.want)
			}
			if tc.want && (monitor.Device != device || monitor.Bounds.Width() != 3840 || monitor.Bounds.Height() != 2160) {
				t.Fatalf("returned wrong virtual display: %+v", monitor)
			}
		})
	}
}
