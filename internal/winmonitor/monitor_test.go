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

func TestAssertVirtualMonitor(t *testing.T) {
	valid := Monitor{Device: `\\.\DISPLAY2`, RecognizedVirtual: true, Primary: false, Bounds: Rect{-1920, 0, 0, 1080}}
	if err := assertVirtualMonitor(valid); err != nil {
		t.Fatalf("valid virtual monitor rejected: %v", err)
	}
	primary := valid
	primary.Primary = true
	if err := assertVirtualMonitor(primary); err == nil {
		t.Fatal("primary monitor accepted")
	}
	physical := valid
	physical.RecognizedVirtual = false
	if err := assertVirtualMonitor(physical); err == nil {
		t.Fatal("non-virtual monitor accepted")
	}
	empty := valid
	empty.Bounds = Rect{0, 0, 0, 0}
	if err := assertVirtualMonitor(empty); err == nil {
		t.Fatal("invalid bounds accepted")
	}
}

func TestSwizzleBGRAToRGBAInPlaceSWAR64(t *testing.T) {
	for _, nPx := range []int{0, 1, 2, 3, 7, 8, 9, 15, 16, 17, 65} {
		raw := make([]byte, nPx*4)
		for i := 0; i < nPx; i++ {
			o := i * 4
			raw[o], raw[o+1], raw[o+2], raw[o+3] = 0x68, 0x8E, 0x26, 0x00
		}
		if swizzleBGRAToRGBAInPlaceSWAR64(raw) {
			t.Fatalf("nPx=%d uniform reported non-uniform", nPx)
		}
		for i := 0; i < nPx; i++ {
			o := i * 4
			if raw[o] != 0x26 || raw[o+1] != 0x8E || raw[o+2] != 0x68 || raw[o+3] != 0xff {
				t.Fatalf("nPx=%d px %d = %v", nPx, i, raw[o:o+4])
			}
		}

		if nPx > 1 {
			raw = make([]byte, nPx*4)
			for i := 0; i < nPx; i++ {
				o := i * 4
				raw[o], raw[o+1], raw[o+2], raw[o+3] = 0x68, 0x8E, 0x26, 0x10
			}
			last := (nPx - 1) * 4
			raw[last], raw[last+1], raw[last+2], raw[last+3] = 0x11, 0x22, 0x33, 0x99
			if !swizzleBGRAToRGBAInPlaceSWAR64(raw) {
				t.Fatalf("nPx=%d tail flip missed", nPx)
			}
			if raw[last] != 0x33 || raw[last+1] != 0x22 || raw[last+2] != 0x11 || raw[last+3] != 0xff {
				t.Fatalf("nPx=%d tail pixel = %v", nPx, raw[last:last+4])
			}
		}
	}
}
