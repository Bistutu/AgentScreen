package geometry

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	MinSide   = 640
	MaxSide   = 3840
	MaxPixels = 3840 * 2160
)

type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Preset struct {
	Name        string
	Aliases     []string
	Size        Size
	Description string
}

var presets = []Preset{
	{Name: "720p", Aliases: []string{"hd"}, Size: Size{Width: 1280, Height: 720}, Description: "HD 16:9"},
	{Name: "1080p", Aliases: []string{"fhd"}, Size: Size{Width: 1920, Height: 1080}, Description: "Full HD 16:9"},
	{Name: "1440p", Aliases: []string{"qhd"}, Size: Size{Width: 2560, Height: 1440}, Description: "QHD 16:9"},
	{Name: "4k", Aliases: []string{"uhd"}, Size: Size{Width: 3840, Height: 2160}, Description: "4K UHD 16:9"},
	{Name: "portrait", Aliases: []string{"1080p-portrait"}, Size: Size{Width: 1080, Height: 1920}, Description: "Portrait 9:16"},
}

var presetLookup = func() map[string]Size {
	m := make(map[string]Size, 12)
	for _, p := range presets {
		m[p.Name] = p.Size
		for _, alias := range p.Aliases {
			m[alias] = p.Size
		}
	}
	return m
}()

// Presets returns a copy of built-in resolution presets matching macOS DisplayCore.
func Presets() []Preset {
	out := make([]Preset, len(presets))
	copy(out, presets)
	return out
}

// Parse accepts named presets (720p/hd, 1080p/fhd, 1440p/qhd, 4k/uhd, portrait)
// or explicit dimensions using 'x', 'X', or Unicode '×' (e.g. 1920x1080).
// Leading and trailing whitespace is rejected strictly.
func Parse(input string) (Size, error) {
	lower := strings.ToLower(input)
	if preset, ok := presetLookup[lower]; ok {
		return preset, nil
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

func (size Size) String() string {
	return fmt.Sprintf("%dx%d", size.Width, size.Height)
}
