package geometry

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	MinSide    = 640
	MaxSide    = 3840
	MaxPixels  = 3840 * 2160
	MaximumTTL = 86_400
)

// DisplayPreset identifies a built-in virtual display resolution preset.
type DisplayPreset string

const (
	Preset720p     DisplayPreset = "720p"
	Preset1080p    DisplayPreset = "1080p"
	Preset1440p    DisplayPreset = "1440p"
	Preset4K       DisplayPreset = "4k"
	PresetPortrait DisplayPreset = "portrait"
)

// Size holds pixel width and height dimensions.
type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Preset describes a built-in resolution preset and its accepted aliases.
type Preset struct {
	ID          DisplayPreset
	Name        string
	Aliases     []string
	Size        Size
	Description string
	AspectLabel string
	ShortLabel  string
}

var presets = []Preset{
	{ID: Preset720p, Name: "720p", Aliases: []string{"hd"}, Size: Size{Width: 1280, Height: 720}, Description: "HD 16:9", AspectLabel: "16:9", ShortLabel: "720p"},
	{ID: Preset1080p, Name: "1080p", Aliases: []string{"fhd"}, Size: Size{Width: 1920, Height: 1080}, Description: "Full HD 16:9", AspectLabel: "16:9", ShortLabel: "1080p"},
	{ID: Preset1440p, Name: "1440p", Aliases: []string{"qhd"}, Size: Size{Width: 2560, Height: 1440}, Description: "QHD 16:9", AspectLabel: "16:9", ShortLabel: "1440p"},
	{ID: Preset4K, Name: "4k", Aliases: []string{"uhd", "2160p"}, Size: Size{Width: 3840, Height: 2160}, Description: "4K UHD 16:9", AspectLabel: "16:9", ShortLabel: "4K"},
	{ID: PresetPortrait, Name: "portrait", Aliases: []string{"1080p-portrait"}, Size: Size{Width: 1080, Height: 1920}, Description: "Portrait 9:16", AspectLabel: "9:16", ShortLabel: "Portrait"},
}

var presetLookup = func() map[string]Preset {
	m := make(map[string]Preset, 16)
	for _, p := range presets {
		m[p.Name] = p
		for _, alias := range p.Aliases {
			m[alias] = p
		}
	}
	return m
}()

// Presets returns a copy of built-in resolution presets matching macOS DisplayCore.
func Presets() []Preset {
	out := make([]Preset, len(presets))
	for i, p := range presets {
		aliases := make([]string, len(p.Aliases))
		copy(aliases, p.Aliases)
		p.Aliases = aliases
		out[i] = p
	}
	return out
}

// ParsePreset parses a preset name or alias (case-insensitive, surrounding ASCII whitespace trimmed).
func ParsePreset(raw string) (DisplayPreset, bool) {
	lower := strings.ToLower(strings.Trim(raw, " \t\n\r"))
	p, ok := presetLookup[lower]
	if !ok {
		return "", false
	}
	return p.ID, true
}

// Size returns the pixel dimensions for a built-in preset.
func (p DisplayPreset) Size() Size {
	if pr, ok := presetLookup[string(p)]; ok {
		return pr.Size
	}
	return Size{}
}

// AspectLabel returns "9:16" for portrait and "16:9" for landscape presets.
func (p DisplayPreset) AspectLabel() string {
	if p == PresetPortrait {
		return "9:16"
	}
	return "16:9"
}

// ShortLabel returns the display label for the preset.
func (p DisplayPreset) ShortLabel() string {
	if pr, ok := presetLookup[string(p)]; ok {
		return pr.ShortLabel
	}
	return string(p)
}

// Parse accepts named presets (720p/hd, 1080p/fhd, 1440p/qhd, 4k/uhd/2160p, portrait/1080p-portrait)
// or explicit dimensions using 'x', 'X', or Unicode '×' (e.g. 1920x1080).
// Leading and trailing whitespace is rejected strictly.
func Parse(input string) (Size, error) {
	lower := strings.ToLower(input)
	if preset, ok := presetLookup[lower]; ok {
		return preset.Size, nil
	}
	normalized := strings.ReplaceAll(lower, "×", "x")
	widthText, heightText, found := strings.Cut(normalized, "x")
	if !found || !allDigits(widthText) || !allDigits(heightText) {
		return Size{}, fmt.Errorf("use a preset (720p, 1080p, 1440p, 4k, portrait) or resolution such as 1920x1080")
	}
	width, widthErr := strconv.Atoi(widthText)
	height, heightErr := strconv.Atoi(heightText)
	if widthErr != nil || heightErr != nil {
		return Size{}, fmt.Errorf("use a preset (720p, 1080p, 1440p, 4k, portrait) or resolution such as 1920x1080")
	}
	size := Size{Width: width, Height: height}
	if err := size.Validate(); err != nil {
		return Size{}, err
	}
	return size, nil
}

// Validate checks that side lengths and total pixel count are within bounds.
func (size Size) Validate() error {
	if size.Width < MinSide || size.Height < MinSide ||
		size.Width > MaxSide || size.Height > MaxSide ||
		int64(size.Width)*int64(size.Height) > MaxPixels {
		return fmt.Errorf("use 640–3840 pixels per side and at most 8.3 million pixels")
	}
	return nil
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

// String returns compact WxH notation.
func (size Size) String() string {
	return fmt.Sprintf("%dx%d", size.Width, size.Height)
}

// Label returns human-readable "W × H" notation.
func (size Size) Label() string {
	return fmt.Sprintf("%d × %d", size.Width, size.Height)
}

// AspectRatio returns width/height, defaulting to 16/9 when height <= 0.
func (size Size) AspectRatio() float64 {
	if size.Height > 0 {
		return float64(size.Width) / float64(size.Height)
	}
	return 16.0 / 9.0
}

// IsPortrait reports whether height exceeds width.
func (size Size) IsPortrait() bool {
	return size.Height > size.Width
}

// Swapped returns a Size with width and height exchanged.
func (size Size) Swapped() Size {
	return Size{Width: size.Height, Height: size.Width}
}

// Preset returns the matching built-in DisplayPreset, if any.
func (size Size) Preset() (DisplayPreset, bool) {
	for _, p := range presets {
		if p.Size == size {
			return p.ID, true
		}
	}
	return "", false
}

// DisplayRect represents a rectangular display or window frame in integer coordinates.
type DisplayRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// MaxX returns X + Width.
func (r DisplayRect) MaxX() int { return r.X + r.Width }

// MaxY returns Y + Height.
func (r DisplayRect) MaxY() int { return r.Y + r.Height }

// Intersects reports whether r and other share a non-empty area.
func (r DisplayRect) Intersects(other DisplayRect) bool {
	return r.X < other.MaxX() && other.X < r.MaxX() &&
		r.Y < other.MaxY() && other.Y < r.MaxY()
}

// Contains reports whether other fits inside r within the given pixel tolerance.
func (r DisplayRect) Contains(other DisplayRect, tolerance int) bool {
	return other.X >= r.X-tolerance &&
		other.Y >= r.Y-tolerance &&
		other.MaxX() <= r.MaxX()+tolerance &&
		other.MaxY() <= r.MaxY()+tolerance
}

// InsetBy returns a rectangle inset by dx horizontally and dy vertically.
// Width and height are clamped to >= 0.
func (r DisplayRect) InsetBy(dx, dy int) DisplayRect {
	w := r.Width - 2*dx
	h := r.Height - 2*dy
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	return DisplayRect{
		X:      r.X + dx,
		Y:      r.Y + dy,
		Width:  w,
		Height: h,
	}
}
