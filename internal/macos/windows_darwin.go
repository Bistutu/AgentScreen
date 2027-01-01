//go:build darwin

package macos

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

type appMeta struct {
	name     string
	bundleID string
}

// ListMovableWindows enumerates visible layer-0 GUI app windows, enriching with bounded
// Accessibility data (0.15s per-app timeout, 450ms total budget) via 3-pass CG <-> AX matching.
func ListMovableWindows(excludingPID int32) []displaycore.MovableWindow {
	loadFrameworks()
	if excludingPID <= 0 {
		excludingPID = int32(os.Getpid())
	}

	regularApps := make(map[int32]appMeta)
	withAutoreleasePool(func() {
		ws := send(nsClass("NSWorkspace"), "sharedWorkspace")
		apps := send(ws, "runningApplications")
		if apps == 0 {
			return
		}
		n := sendInt(apps, "count")
		for i := int64(0); i < n; i++ {
			app := send(apps, "objectAtIndex:", uintptr(i))
			if app == 0 {
				continue
			}
			pid := int32(sendInt(app, "processIdentifier"))
			if pid <= 0 || pid == excludingPID {
				continue
			}
			if sendInt(app, "activationPolicy") != nsApplicationActivationPolicyRegular {
				continue
			}
			if sendBool(app, "isTerminated") {
				continue
			}
			name := strings.TrimSpace(goString(send(app, "localizedName")))
			bundleID := goString(send(app, "bundleIdentifier"))
			if name == "" {
				if bundleID != "" {
					name = bundleID
				} else {
					name = fmt.Sprintf("PID %d", pid)
				}
			}
			regularApps[pid] = appMeta{name: name, bundleID: bundleID}
		}
	})
	if len(regularApps) == 0 {
		return nil
	}

	rawList := cgWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly|kCGWindowListExcludeDesktopElements, kCGNullWindowID)
	if rawList == 0 {
		return nil
	}
	defer cfRelease(rawList)

	entriesByPID := make(map[int32][]cgWindowCandidate)
	count := cfArrayGetCount(rawList)
	ordinal := 0
	for i := int64(0); i < count; i++ {
		dict := cfArrayGetValueAtIndex(rawList, i)
		if dict == 0 {
			continue
		}
		pid, ok := cfDictInt32(dict, kCGWindowOwnerPIDVal)
		if !ok {
			continue
		}
		if _, isRegular := regularApps[pid]; !isRegular {
			continue
		}
		layer, ok := cfDictInt64(dict, kCGWindowLayerVal)
		if !ok || layer != 0 {
			continue
		}
		boundsDict := cfDictionaryGetValue(dict, kCGWindowBoundsVal)
		if boundsDict == 0 {
			continue
		}
		var rect cgRect
		if !cgRectMakeWithDictionaryRep(boundsDict, &rect) || rect.Size.Width <= 40 || rect.Size.Height <= 40 {
			continue
		}
		alpha := 1.0
		if a, ok := cfDictFloat64(dict, kCGWindowAlphaVal); ok {
			alpha = a
		}
		if alpha <= 0.01 {
			continue
		}
		winNum, hasNum := cfDictInt64(dict, kCGWindowNumberVal)
		title, _ := cfDictString(dict, kCGWindowNameVal)
		entriesByPID[pid] = append(entriesByPID[pid], cgWindowCandidate{
			ordinal:      ordinal,
			windowNumber: int(winNum),
			hasNumber:    hasNum,
			title:        title,
			minX:         rect.Origin.X,
			minY:         rect.Origin.Y,
			width:        rect.Size.Width,
			height:       rect.Size.Height,
			bounds: Rect{
				X:      int(math.Round(rect.Origin.X)),
				Y:      int(math.Round(rect.Origin.Y)),
				Width:  int(math.Round(rect.Size.Width)),
				Height: int(math.Round(rect.Size.Height)),
			},
		})
		ordinal++
	}

	canInspectAX := axIsProcessTrusted()
	axDeadline := time.Now().Add(450 * time.Millisecond)

	axByPID := make(map[int32][]axWindowCandidate, len(entriesByPID))
	if canInspectAX && len(entriesByPID) > 0 {
		pids := make([]int32, 0, len(entriesByPID))
		for pid := range entriesByPID {
			pids = append(pids, pid)
		}
		workers := 4
		if len(pids) < workers {
			workers = len(pids)
		}
		pidCh := make(chan int32, len(pids))
		for _, pid := range pids {
			pidCh <- pid
		}
		close(pidCh)
		var (
			wg   sync.WaitGroup
			axMu sync.Mutex
		)
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for pid := range pidCh {
					if !time.Now().Before(axDeadline) {
						return
					}
					cands := queryAXWindowCandidates(pid)
					if len(cands) > 0 {
						axMu.Lock()
						axByPID[pid] = cands
						axMu.Unlock()
					}
				}
			}()
		}
		wg.Wait()
	}

	var results []displaycore.MovableWindow
	var sortKeys []windowSortEntry
	for pid, cands := range entriesByPID {
		app := regularApps[pid]
		pairs := matchCGAndAXWindows(cgsCopy(cands), axByPID[pid])
		for _, pair := range pairs {
			title := pair.cg.title
			if pair.ax != nil && pair.ax.title != "" {
				title = pair.ax.title
			}
			idNum := resolveMovableWindowID(pair)
			frame := displaycore.DisplayRect{
				X:      pair.cg.bounds.X,
				Y:      pair.cg.bounds.Y,
				Width:  pair.cg.bounds.Width,
				Height: pair.cg.bounds.Height,
			}
			results = append(results, displaycore.MovableWindow{
				ID:      idNum,
				PID:     pid,
				AppName: app.name,
				Title:   title,
				Frame:   frame,
			})
			sortKeys = append(sortKeys, windowSortEntry{
				appName: app.name,
				title:   title,
				pid:     pid,
				id:      fmt.Sprintf("%d-%d-%s", pid, idNum, title),
			})
		}
	}

	order := sortWindowIndices(sortKeys)
	sorted := make([]displaycore.MovableWindow, len(results))
	for i, origIdx := range order {
		sorted[i] = results[origIdx]
	}
	return sorted
}

func cgsCopy(in []cgWindowCandidate) []cgWindowCandidate {
	out := make([]cgWindowCandidate, len(in))
	copy(out, in)
	return out
}

// WindowsOnSession filters windows whose center lies inside session.Bounds.
func WindowsOnSession(session displaycore.DisplaySession, all []displaycore.MovableWindow) []displaycore.MovableWindow {
	if session.Bounds == nil {
		return nil
	}
	b := *session.Bounds
	if b.Width <= 0 || b.Height <= 0 {
		return nil
	}
	var out []displaycore.MovableWindow
	for _, w := range all {
		cx := float64(w.Frame.X) + float64(w.Frame.Width)/2.0
		cy := float64(w.Frame.Y) + float64(w.Frame.Height)/2.0
		if cx >= float64(b.X) && cx < float64(b.MaxX()) && cy >= float64(b.Y) && cy < float64(b.MaxY()) {
			w.IsOnThisDisplay = true
			out = append(out, w)
		}
	}
	return out
}

func queryAXWindowCandidates(pid int32) []axWindowCandidate {
	app := axUIElementCreateApplication(pid)
	if app == 0 {
		return nil
	}
	defer cfRelease(app)
	_ = axUIElementSetMessagingTimeout(app, 0.15)

	var val uintptr
	if axUIElementCopyAttributeValue(app, axAttrWindows, &val) != kAXErrorSuccess || val == 0 {
		return nil
	}
	defer cfRelease(val)

	arrTypeID := cfArrayGetTypeID()
	if cfGetTypeID(val) != arrTypeID {
		return nil
	}
	n := cfArrayGetCount(val)
	if n <= 0 || axCandAttrsArray == 0 {
		return nil
	}

	axValTypeID := axValueGetTypeID()
	boolTypeID := cfBooleanGetTypeID()
	numTypeID := cfNumberGetTypeID()

	out := make([]axWindowCandidate, 0, n)
	for i := int64(0); i < n; i++ {
		elem := cfArrayGetValueAtIndex(val, i)
		if elem == 0 {
			continue
		}
		var vals uintptr
		if axUIElementCopyMultipleAttrValues(elem, axCandAttrsArray, 0, &vals) != kAXErrorSuccess || vals == 0 {
			continue
		}
		if cfGetTypeID(vals) == arrTypeID && cfArrayGetCount(vals) == 4 {
			minRef := cfArrayGetValueAtIndex(vals, 0)
			if minRef != 0 {
				tid := cfGetTypeID(minRef)
				if tid == boolTypeID && cfBooleanGetValue(minRef) {
					cfRelease(vals)
					continue
				}
				if tid == numTypeID {
					var mv int32
					if cfNumberGetValue(minRef, kCFNumberSInt32Type, unsafe.Pointer(&mv)) && mv != 0 {
						cfRelease(vals)
						continue
					}
				}
			}

			titleRef := cfArrayGetValueAtIndex(vals, 1)
			title := goCFString(titleRef)

			var cand axWindowCandidate
			cand.index = int(i)
			cand.title = title

			posRef := cfArrayGetValueAtIndex(vals, 2)
			sizeRef := cfArrayGetValueAtIndex(vals, 3)
			if posRef != 0 && sizeRef != 0 &&
				cfGetTypeID(posRef) == axValTypeID &&
				cfGetTypeID(sizeRef) == axValTypeID {
				var pt cgPoint
				var sz cgSize
				if axValueGetValue(posRef, kAXValueTypeCGPoint, unsafe.Pointer(&pt)) &&
					axValueGetValue(sizeRef, kAXValueTypeCGSize, unsafe.Pointer(&sz)) &&
					sz.Width > 0 && sz.Height > 0 {
					cand.hasRect = true
					cand.minX = pt.X
					cand.minY = pt.Y
					cand.width = sz.Width
					cand.height = sz.Height
				}
			}
			out = append(out, cand)
		}
		cfRelease(vals)
	}
	return out
}

// MacWindowManager implements displaycore.WindowManaging using pure-Go Accessibility & CoreGraphics calls.
type MacWindowManager struct {
	pidLocks pidLockTable
	cacheMu  sync.Mutex
	appCache map[int32]cachedAXApp
}

type cachedAXApp struct {
	elem      uintptr // retained AXUIElementRef
	expiresAt time.Time
}

// NewWindowManager creates a native macOS WindowManaging implementation.
func NewWindowManager() displaycore.WindowManaging {
	return &MacWindowManager{
		appCache: make(map[int32]cachedAXApp),
	}
}

// Close releases all cached AXUIElementRef handles outside cacheMu.
func (m *MacWindowManager) Close() {
	m.cacheMu.Lock()
	if len(m.appCache) == 0 {
		m.cacheMu.Unlock()
		return
	}
	toRelease := make([]uintptr, 0, len(m.appCache))
	for k, v := range m.appCache {
		if v.elem != 0 {
			toRelease = append(toRelease, v.elem)
		}
		delete(m.appCache, k)
	}
	m.cacheMu.Unlock()
	for _, elem := range toRelease {
		cfRelease(elem)
	}
}

// ListWindows implements displaycore.WindowManaging.
func (m *MacWindowManager) ListWindows(_ context.Context, pid int32) ([]displaycore.WindowInfo, error) {
	loadFrameworks()
	var out []displaycore.WindowInfo
	err := m.pidLocks.withLock(pid, func() error {
		app, err := m.validatedAXApp(pid)
		if err != nil {
			return err
		}
		defer cfRelease(app)
		winArr, err := copyAXWindowsArray(app)
		if err != nil {
			return err
		}
		defer cfRelease(winArr)
		n := cfArrayGetCount(winArr)
		out = make([]displaycore.WindowInfo, 0, n)
		for i := int64(0); i < n; i++ {
			win := cfArrayGetValueAtIndex(winArr, i)
			attrs := readBatchedAXAttrs(win)
			out = append(out, displaycore.WindowInfo{
				ID:    int(i),
				PID:   pid,
				Title: attrs.title,
				Frame: displaycore.DisplayRect{
					X:      int(math.Round(attrs.pos.X)),
					Y:      int(math.Round(attrs.pos.Y)),
					Width:  int(math.Round(attrs.size.Width)),
					Height: int(math.Round(attrs.size.Height)),
				},
				Minimized: attrs.minimized,
			})
		}
		return nil
	})
	return out, err
}

// Move implements displaycore.WindowManaging with CG fast-paths, resize-to-fit, centering,
// 5x30ms settle poll with attempt-2 cross-DPI re-apply, and automatic rollback.
func (m *MacWindowManager) Move(_ context.Context, pid int32, index *int, title *string, destination displaycore.DisplayRect, fitIfNeeded bool) error {
	loadFrameworks()
	return m.pidLocks.withLock(pid, func() error {
		if !isRunningApp(pid) {
			return displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply the PID of a running GUI application.")
		}
		if !axIsProcessTrusted() {
			return displaycore.NewFailureWithOptions(
				displaycore.CodeAccessibilityPermission,
				"Allow AgentScreen in Accessibility to move app windows.",
				"Open System Settings > Privacy & Security > Accessibility.",
				false,
			)
		}

		destRect := Rect{X: destination.X, Y: destination.Y, Width: destination.Width, Height: destination.Height}
		if cgWins := cgLayerZeroWindowsForPID(pid); cgWins != nil {
			if len(cgWins) == 0 {
				return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "The application has no accessible windows.")
			}
			// Fast idempotent skip when single visible layer-0 window already sits inside destination.
			if index == nil && title == nil && len(cgWins) == 1 && cgWins[0].onscreen &&
				rectContainsWithTolerance(destRect, cgWins[0].rect.Origin.X, cgWins[0].rect.Origin.Y, cgWins[0].rect.Size.Width, cgWins[0].rect.Size.Height, 2) {
				return nil
			}
			// Fast oversize rejection when Screen Recording permits title inspection.
			if !fitIfNeeded && title != nil && *title != "" {
				allNamed := true
				var matches []cgWindowEntry
				for _, w := range cgWins {
					if !w.hasName {
						allNamed = false
						break
					}
					if w.name == *title {
						matches = append(matches, w)
					}
				}
				if allNamed && len(matches) == 1 {
					if matches[0].rect.Size.Width > float64(destRect.Width) || matches[0].rect.Size.Height > float64(destRect.Height) {
						return displaycore.NewFailureWithOptions(
							displaycore.CodeWindowUnavailable,
							"Resize the app window to fit before moving it.",
							"Pass --fit to automatically resize the window to fit the virtual display.",
							false,
						)
					}
				}
			}
		}

		app, err := m.getOrCreateAXApp(pid)
		if err != nil {
			return err
		}
		defer cfRelease(app)

		winArr, err := copyAXWindowsArray(app)
		if err != nil {
			return err
		}
		defer cfRelease(winArr)
		count := int(cfArrayGetCount(winArr))

		var selectedWin uintptr
		var selectedAttrs batchedAXAttrs
		if title != nil {
			deadline := time.Now().Add(2 * time.Second)
			found := false
			for i := 0; i < count; i++ {
				if !time.Now().Before(deadline) {
					return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "Timed out scanning the application's windows.")
				}
				cand := cfArrayGetValueAtIndex(winArr, int64(i))
				attrs := readBatchedAXAttrs(cand)
				if attrs.title == *title {
					if found {
						return displaycore.NewFailure(displaycore.CodeWindowUnavailable, fmt.Sprintf("Expected one window with the exact title “%s”.", *title))
					}
					found = true
					selectedWin = cand
					selectedAttrs = attrs
				}
			}
			if !found {
				return displaycore.NewFailure(displaycore.CodeWindowUnavailable, fmt.Sprintf("Expected one window with the exact title “%s”.", *title))
			}
		} else if index != nil && *index >= 0 && *index < count {
			selectedWin = cfArrayGetValueAtIndex(winArr, int64(*index))
			selectedAttrs = readBatchedAXAttrs(selectedWin)
		} else if index == nil && count == 1 {
			selectedWin = cfArrayGetValueAtIndex(winArr, 0)
			selectedAttrs = readBatchedAXAttrs(selectedWin)
		} else {
			return displaycore.NewFailure(
				displaycore.CodeWindowUnavailable,
				fmt.Sprintf("This app has %d windows. Select a zero-based window index or an exact title.", count),
			)
		}

		if !selectedAttrs.hasPos || !selectedAttrs.hasSize || selectedAttrs.size.Width <= 0 || selectedAttrs.size.Height <= 0 {
			return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "The selected window is minimized or does not expose its frame.")
		}

		prevPos := selectedAttrs.pos
		prevSize := selectedAttrs.size
		targetSize := prevSize
		needsResize := targetSize.Width > float64(destRect.Width) || targetSize.Height > float64(destRect.Height)
		kPos := axAttrPosition
		kSize := axAttrSize

		if needsResize {
			if !fitIfNeeded {
				return displaycore.NewFailureWithOptions(
					displaycore.CodeWindowUnavailable,
					"Resize the app window to fit before moving it.",
					"Pass --fit to automatically resize the window to fit the virtual display.",
					false,
				)
			}
			targetSize = cgSize{
				Width:  math.Min(targetSize.Width, float64(destRect.Width)),
				Height: math.Min(targetSize.Height, float64(destRect.Height)),
			}
			if axSz := axValueCreate(kAXValueTypeCGSize, unsafe.Pointer(&targetSize)); axSz != 0 {
				_ = axUIElementSetAttributeValue(selectedWin, kSize, axSz)
				cfRelease(axSz)
			}
		}

		if !needsResize && rectContainsWithTolerance(destRect, prevPos.X, prevPos.Y, prevSize.Width, prevSize.Height, 2) {
			return nil
		}

		cx, cy := centeredOrigin(destRect, targetSize.Width, targetSize.Height)
		targetPos := cgPoint{X: cx, Y: cy}
		axPos := axValueCreate(kAXValueTypeCGPoint, unsafe.Pointer(&targetPos))
		if axPos == 0 {
			return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "The app refused to move the selected window.")
		}
		setErr := axUIElementSetAttributeValue(selectedWin, kPos, axPos)
		cfRelease(axPos)
		if setErr != kAXErrorSuccess {
			return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "The app refused to move the selected window.")
		}

		// Settle poll (5 x 30ms) with attempt-2 cross-DPI re-apply and rollback on failure.
		landed := false
		for attempt := 0; attempt < 5; attempt++ {
			verified := readBatchedAXAttrs(selectedWin)
			if verified.hasPos && verified.hasSize &&
				rectContainsWithTolerance(destRect, verified.pos.X, verified.pos.Y, verified.size.Width, verified.size.Height, 2) {
				landed = true
				break
			}
			if attempt == 2 {
				retryPos := targetPos
				if rPos := axValueCreate(kAXValueTypeCGPoint, unsafe.Pointer(&retryPos)); rPos != 0 {
					_ = axUIElementSetAttributeValue(selectedWin, kPos, rPos)
					cfRelease(rPos)
				}
				if needsResize {
					retrySize := targetSize
					if rSize := axValueCreate(kAXValueTypeCGSize, unsafe.Pointer(&retrySize)); rSize != 0 {
						_ = axUIElementSetAttributeValue(selectedWin, kSize, rSize)
						cfRelease(rSize)
					}
				}
			}
			if attempt < 4 {
				time.Sleep(30 * time.Millisecond)
			}
		}

		if !landed {
			restorePos := prevPos
			if oPos := axValueCreate(kAXValueTypeCGPoint, unsafe.Pointer(&restorePos)); oPos != 0 {
				_ = axUIElementSetAttributeValue(selectedWin, kPos, oPos)
				cfRelease(oPos)
			}
			if needsResize {
				restoreSize := prevSize
				if oSize := axValueCreate(kAXValueTypeCGSize, unsafe.Pointer(&restoreSize)); oSize != 0 {
					_ = axUIElementSetAttributeValue(selectedWin, kSize, oSize)
					cfRelease(oSize)
				}
			}
			return displaycore.NewFailure(displaycore.CodeWindowUnavailable, "The app could not position the window inside the virtual display.")
		}
		return nil
	})
}

func isRunningApp(pid int32) bool {
	if pid <= 0 {
		return false
	}
	var running bool
	withAutoreleasePool(func() {
		app := send(nsClass("NSRunningApplication"), "runningApplicationWithProcessIdentifier:", uintptr(pid))
		running = app != 0
	})
	return running
}

func (m *MacWindowManager) validatedAXApp(pid int32) (uintptr, error) {
	if !isRunningApp(pid) {
		return 0, displaycore.NewFailure(displaycore.CodeInvalidInput, "Supply the PID of a running GUI application.")
	}
	if !axIsProcessTrusted() {
		return 0, displaycore.NewFailureWithOptions(
			displaycore.CodeAccessibilityPermission,
			"Allow AgentScreen in Accessibility to move app windows.",
			"Open System Settings > Privacy & Security > Accessibility.",
			false,
		)
	}
	return m.getOrCreateAXApp(pid)
}

func (m *MacWindowManager) getOrCreateAXApp(pid int32) (uintptr, error) {
	now := time.Now()
	var expired []uintptr
	m.cacheMu.Lock()
	for k, v := range m.appCache {
		if !v.expiresAt.After(now) {
			expired = append(expired, v.elem)
			delete(m.appCache, k)
		}
	}
	if entry, ok := m.appCache[pid]; ok {
		elem := cfRetain(entry.elem)
		m.cacheMu.Unlock()
		for _, old := range expired {
			cfRelease(old)
		}
		return elem, nil
	}
	m.cacheMu.Unlock()
	for _, old := range expired {
		cfRelease(old)
	}

	app := axUIElementCreateApplication(pid)
	if app == 0 {
		return 0, displaycore.NewFailure(displaycore.CodeWindowUnavailable, "Could not connect to the application's Accessibility element.")
	}
	// Configure messaging timeout strictly before inserting into the shared cache.
	_ = axUIElementSetMessagingTimeout(app, 0.5)

	var toRelease []uintptr
	m.cacheMu.Lock()
	if len(m.appCache) >= 32 {
		for k, v := range m.appCache {
			toRelease = append(toRelease, v.elem)
			delete(m.appCache, k)
		}
	}
	if old, ok := m.appCache[pid]; ok {
		toRelease = append(toRelease, old.elem)
	}
	m.appCache[pid] = cachedAXApp{
		elem:      cfRetain(app),
		expiresAt: now.Add(250 * time.Millisecond),
	}
	m.cacheMu.Unlock()
	for _, old := range toRelease {
		cfRelease(old)
	}
	return app, nil
}

func copyAXWindowsArray(app uintptr) (uintptr, error) {
	var windows uintptr
	if axUIElementCopyAttributeValue(app, axAttrWindows, &windows) != kAXErrorSuccess || windows == 0 {
		return 0, displaycore.NewFailure(displaycore.CodeWindowUnavailable, "The application has no accessible windows.")
	}
	if cfGetTypeID(windows) != cfArrayGetTypeID() || cfArrayGetCount(windows) <= 0 {
		cfRelease(windows)
		return 0, displaycore.NewFailure(displaycore.CodeWindowUnavailable, "The application has no accessible windows.")
	}
	return windows, nil
}

type cgWindowEntry struct {
	rect     cgRect
	onscreen bool
	name     string
	hasName  bool
}

func cgLayerZeroWindowsForPID(pid int32) []cgWindowEntry {
	rawList := cgWindowListCopyWindowInfo(kCGWindowListOptionAll|kCGWindowListExcludeDesktopElements, kCGNullWindowID)
	if rawList == 0 {
		return nil
	}
	defer cfRelease(rawList)

	n := cfArrayGetCount(rawList)
	var out []cgWindowEntry
	for i := int64(0); i < n; i++ {
		dict := cfArrayGetValueAtIndex(rawList, i)
		if dict == 0 {
			continue
		}
		owner, ok := cfDictInt32(dict, kCGWindowOwnerPIDVal)
		if !ok || owner != pid {
			continue
		}
		layer, ok := cfDictInt64(dict, kCGWindowLayerVal)
		if !ok || layer != 0 {
			continue
		}
		boundsDict := cfDictionaryGetValue(dict, kCGWindowBoundsVal)
		if boundsDict == 0 {
			continue
		}
		var rect cgRect
		if !cgRectMakeWithDictionaryRep(boundsDict, &rect) || rect.Size.Width <= 2 || rect.Size.Height <= 2 {
			continue
		}
		onscreen, _ := cfDictBool(dict, kCGWindowIsOnscreenVal)
		name, hasName := cfDictString(dict, kCGWindowNameVal)
		out = append(out, cgWindowEntry{
			rect:     rect,
			onscreen: onscreen,
			name:     name,
			hasName:  hasName,
		})
	}
	return out
}

type batchedAXAttrs struct {
	title     string
	pos       cgPoint
	hasPos    bool
	size      cgSize
	hasSize   bool
	minimized bool
}

func readBatchedAXAttrs(win uintptr) batchedAXAttrs {
	var out batchedAXAttrs
	if win == 0 || axBatchedAttrsArray == 0 {
		return out
	}

	var vals uintptr
	if axUIElementCopyMultipleAttrValues(win, axBatchedAttrsArray, 0, &vals) != kAXErrorSuccess || vals == 0 {
		return out
	}
	defer cfRelease(vals)
	if cfGetTypeID(vals) != cfArrayGetTypeID() || cfArrayGetCount(vals) != 4 {
		return out
	}

	out.title = goCFString(cfArrayGetValueAtIndex(vals, 0))
	axValTypeID := axValueGetTypeID()
	if posRef := cfArrayGetValueAtIndex(vals, 1); posRef != 0 && cfGetTypeID(posRef) == axValTypeID {
		if axValueGetValue(posRef, kAXValueTypeCGPoint, unsafe.Pointer(&out.pos)) {
			out.hasPos = true
		}
	}
	if sizeRef := cfArrayGetValueAtIndex(vals, 2); sizeRef != 0 && cfGetTypeID(sizeRef) == axValTypeID {
		if axValueGetValue(sizeRef, kAXValueTypeCGSize, unsafe.Pointer(&out.size)) {
			out.hasSize = true
		}
	}
	if minRef := cfArrayGetValueAtIndex(vals, 3); minRef != 0 {
		tid := cfGetTypeID(minRef)
		if tid == cfBooleanGetTypeID() {
			out.minimized = cfBooleanGetValue(minRef)
		} else if tid == cfNumberGetTypeID() {
			var mv int32
			if cfNumberGetValue(minRef, kCFNumberSInt32Type, unsafe.Pointer(&mv)) {
				out.minimized = mv != 0
			}
		}
	}
	return out
}

type pidLockTable struct {
	mu      sync.Mutex
	entries map[int32]*pidLockEntry
}

type pidLockEntry struct {
	mu    sync.Mutex
	count int
}

func (t *pidLockTable) withLock(pid int32, fn func() error) error {
	t.mu.Lock()
	if t.entries == nil {
		t.entries = make(map[int32]*pidLockEntry)
	}
	e, ok := t.entries[pid]
	if !ok {
		e = &pidLockEntry{}
		t.entries[pid] = e
	}
	e.count++
	t.mu.Unlock()

	e.mu.Lock()
	defer func() {
		e.mu.Unlock()
		t.mu.Lock()
		e.count--
		if e.count == 0 {
			delete(t.entries, pid)
		}
		t.mu.Unlock()
	}()
	return fn()
}
