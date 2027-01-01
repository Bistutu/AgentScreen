package geometry

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
)

// RelativePlacement describes a display's position relative to a reference display.
type RelativePlacement string

const (
	PlacementRight     RelativePlacement = "right"
	PlacementLeft      RelativePlacement = "left"
	PlacementAbove     RelativePlacement = "above"
	PlacementBelow     RelativePlacement = "below"
	PlacementSecondary RelativePlacement = "secondary"
)

// SessionRef is a lightweight descriptor used by NextSelectedSessionID.
type SessionRef struct {
	ID     string
	Online bool
}

// FittedWindowSize computes a preview window size that preserves size's aspect ratio
// within the requested bounds plus chrome height.
func FittedWindowSize(
	size Size,
	maxWidth, maxHeight, minWidth, minHeight, chromeHeight float64,
) (width, height float64) {
	if maxWidth <= 0 {
		maxWidth = 780
	}
	if maxHeight <= 0 {
		maxHeight = 640
	}
	if minWidth <= 0 {
		minWidth = 360
	}
	if minHeight <= 0 {
		minHeight = 280
	}
	availW := math.Max(1, maxWidth)
	availH := math.Max(1, maxHeight-chromeHeight)
	aspect := size.AspectRatio()
	if aspect <= 0 {
		aspect = 16.0 / 9.0
	}
	var contentW, contentH float64
	if availW/availH > aspect {
		contentH = availH
		contentW = contentH * aspect
	} else {
		contentW = availW
		contentH = contentW / aspect
	}
	return math.Max(minWidth, math.Round(contentW)),
		math.Max(minHeight, math.Round(contentH+chromeHeight))
}

// CaptureDimensions computes even-pixel capture dimensions >= 2 clamped so the longest edge
// does not exceed maxEdge (when non-nil).
func CaptureDimensions(srcW, srcH int, maxEdge *int) (int, int) {
	if srcW <= 0 || srcH <= 0 {
		return 2, 2
	}
	longestEdge := srcW
	if srcH > longestEdge {
		longestEdge = srcH
	}
	if maxEdge == nil || longestEdge <= *maxEdge {
		return srcW, srcH
	}
	halfCap := *maxEdge / 2
	if halfCap < 1 {
		halfCap = 1
	}
	w := (srcW * halfCap / longestEdge) * 2
	if w < 2 {
		w = 2
	}
	h := (srcH * halfCap / longestEdge) * 2
	if h < 2 {
		h = 2
	}
	return w, h
}

// ExtendedTTL returns the new TTL in seconds after adding seconds to currentExpiresAt,
// clamped to [1, MaximumTTL].
func ExtendedTTL(currentExpiresAt *time.Time, now time.Time, addingSeconds int) int {
	var rawRemaining float64
	if currentExpiresAt != nil {
		rawRemaining = currentExpiresAt.Sub(now).Seconds()
		if rawRemaining < 0 {
			rawRemaining = 0
		}
	}
	if rawRemaining >= float64(MaximumTTL) {
		return MaximumTTL
	}
	remaining := int(math.Ceil(rawRemaining))
	addition := addingSeconds
	if addition < 1 {
		addition = 1
	}
	if addition > MaximumTTL {
		addition = MaximumTTL
	}
	total := remaining + addition
	if total < 1 {
		return 1
	}
	if total > MaximumTTL {
		return MaximumTTL
	}
	return total
}

// RemainingLeaseLabel formats the time remaining until expiresAt as M:SS or H:MM:SS.
// When expired it returns ("", true, true). isWarning is true when < 300s remain.
func RemainingLeaseLabel(expiresAt, now time.Time) (text string, isExpiring, isWarning bool) {
	interval := expiresAt.Sub(now).Seconds()
	if interval <= 0 {
		return "", true, true
	}
	var remaining int64
	if interval >= float64(math.MaxInt64) {
		remaining = math.MaxInt64
	} else {
		remaining = int64(math.Ceil(interval))
	}
	if remaining <= 0 {
		return "", true, true
	}
	isWarning = remaining < 300
	hours := remaining / 3600
	minutes := (remaining % 3600) / 60
	seconds := remaining % 60
	if remaining >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, seconds), false, isWarning
	}
	return fmt.Sprintf("%d:%02d", minutes, seconds), false, isWarning
}

// SanitizedFilename replaces path separators and control characters with '-',
// collapses whitespace, trims surrounding spaces and dots, and returns fallback if empty.
func SanitizedFilename(name, fallback string) string {
	if fallback == "" {
		fallback = "AgentScreen"
	}
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r == '/' || r == ':' || r == '\\' || unicode.IsControl(r) {
			b.WriteByte('-')
		} else {
			b.WriteRune(r)
		}
	}
	collapsed := strings.Join(strings.Fields(b.String()), " ")
	trimmed := strings.Trim(collapsed, " .")
	if trimmed == "" {
		return fallback
	}
	return trimmed
}

// ShouldLaunchGUI returns true when args contain only macOS LaunchServices flags
// (-psn_*, -Apple* <val>, -NS* <val>).
func ShouldLaunchGUI(args []string) bool {
	for i := 0; i < len(args); {
		arg := args[i]
		if strings.HasPrefix(arg, "-psn_") {
			i++
		} else if (strings.HasPrefix(arg, "-Apple") || strings.HasPrefix(arg, "-NS")) && i+1 < len(args) {
			i += 2
		} else {
			return false
		}
	}
	return true
}

// GridColumnCount chooses the number of preview wall columns based on display count and container width.
func GridColumnCount(displayCount int, containerWidth, containerHeight float64) int {
	_ = containerHeight
	switch {
	case displayCount <= 1:
		return 1
	case displayCount <= 4:
		if containerWidth >= 600 {
			return 2
		}
		return 1
	default:
		if containerWidth >= 900 {
			return 3
		}
		if containerWidth >= 600 {
			return 2
		}
		return 1
	}
}

// RelativePlacementOf returns where display sits relative to reference.
func RelativePlacementOf(display, reference DisplayRect) RelativePlacement {
	if display.X >= reference.X+reference.Width-2 {
		return PlacementRight
	}
	if display.X+display.Width <= reference.X+2 {
		return PlacementLeft
	}
	if display.Y+display.Height <= reference.Y+2 {
		return PlacementAbove
	}
	if display.Y >= reference.Y+reference.Height-2 {
		return PlacementBelow
	}
	dx := (float64(display.X) + float64(display.Width)/2.0) -
		(float64(reference.X) + float64(reference.Width)/2.0)
	dy := (float64(display.Y) + float64(display.Height)/2.0) -
		(float64(reference.Y) + float64(reference.Height)/2.0)
	if dx == 0 && dy == 0 {
		return PlacementSecondary
	}
	if math.Abs(dx) >= math.Abs(dy) {
		if dx >= 0 {
			return PlacementRight
		}
		return PlacementLeft
	}
	if dy >= 0 {
		return PlacementBelow
	}
	return PlacementAbove
}

// NextSelectedSessionID chooses the best session ID to select among sessions.
// Priority: preferred (if present) -> current (if present) -> first online -> first session -> "".
func NextSelectedSessionID(current string, sessions []SessionRef, preferred string) string {
	if preferred != "" {
		for _, s := range sessions {
			if s.ID == preferred {
				return preferred
			}
		}
	}
	if current != "" {
		for _, s := range sessions {
			if s.ID == current {
				return current
			}
		}
	}
	for _, s := range sessions {
		if s.Online {
			return s.ID
		}
	}
	if len(sessions) > 0 {
		return sessions[0].ID
	}
	return ""
}
