package geometry

import (
	"fmt"
	"strconv"
	"strings"
)

type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

func Parse(input string) (Size, error) {
	widthText, heightText, found := strings.Cut(strings.ToLower(input), "x")
	if !found || !allDigits(widthText) || !allDigits(heightText) {
		return Size{}, fmt.Errorf("use a resolution such as 1920x1080")
	}
	width, widthErr := strconv.Atoi(widthText)
	height, heightErr := strconv.Atoi(heightText)
	if widthErr != nil || heightErr != nil {
		return Size{}, fmt.Errorf("use a resolution such as 1920x1080")
	}
	if width < 640 || height < 640 || width > 3840 || height > 3840 || width*height > 3840*2160 {
		return Size{}, fmt.Errorf("use 640–3840 pixels per side and at most 8.3 million pixels")
	}
	return Size{Width: width, Height: height}, nil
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
