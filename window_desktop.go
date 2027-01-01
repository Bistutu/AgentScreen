package main

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"sync"
	"sync/atomic"

	"github.com/Bistutu/AgentScreen/internal/app"
	"github.com/Bistutu/AgentScreen/internal/geometry"
	"github.com/egoist/mygo"
)

const (
	mainWindowWidth     = 1020
	mainWindowHeight    = 640
	mainWindowMinWidth  = 680
	mainWindowMinHeight = 440
	mainWindowStateKey  = "agentscreen-studio-v1"
	studioBGColor       = "light-dark(#f5f5f7, #111215)"
)

// desktopRuntime owns the main Studio window, floating pop-out preview windows,
// menu bar tray, power assertions, and lifecycle teardown state.
type desktopRuntime struct {
	svc                *app.StudioService
	displayVer         string
	mainWin            *mygo.Window
	trayIcon           *mygo.Tray
	quitting           atomic.Bool
	appCtx             context.Context
	appCancel          context.CancelFunc
	releaseKeepRunning func()

	popoutsMu sync.Mutex
	popouts   map[string]*mygo.Window

	trayStopOnce   sync.Once
	trayStopCh     chan struct{}
	trayCh         chan app.TraySummary
	trayMenuMu     sync.Mutex
	activeTrayMenu *mygo.Menu

	sinkStopOnce sync.Once
	sinkStopCh   chan struct{}
	sinkQueue    chan func()
}

func runDesktopApp(svc *app.StudioService, displayVer string) {
	if web, err := fs.Sub(embeddedFrontend, "frontend/dist"); err == nil {
		mygo.SetFrontend(web)
	}
	registerPreviewProtocol(svc)
	mygo.Bind(svc)
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyRegular)
	mygo.App.OnWindowAllClosed(func() {})

	rt := &desktopRuntime{
		svc:        svc,
		displayVer: displayVer,
		popouts:    make(map[string]*mygo.Window),
		trayStopCh: make(chan struct{}),
		trayCh:     make(chan app.TraySummary, 1),
		sinkStopCh: make(chan struct{}),
		sinkQueue:  make(chan func(), 64),
	}
	boot := app.GetSnapshot(svc)
	applyMyGoTheme(boot.Appearance)
	app.SetThemeSyncCallback(svc, applyMyGoTheme)

	rt.registerAppLifecycleHooks()
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func (rt *desktopRuntime) runSinkWorker() {
	for {
		select {
		case <-rt.sinkStopCh:
			return
		case fn := <-rt.sinkQueue:
			if rt.quitting.Load() {
				return
			}
			fn()
		}
	}
}

// enqueueSinkTask dispatches potentially blocking stream sink reconciles off the
// AppKit main thread while preserving FIFO ordering on a single worker goroutine.
func (rt *desktopRuntime) enqueueSinkTask(fn func()) {
	if rt.quitting.Load() || rt.sinkQueue == nil {
		return
	}
	select {
	case rt.sinkQueue <- fn:
	default:
		// Queue saturated: run asynchronously without blocking AppKit main thread.
		go func() {
			if rt.quitting.Load() {
				return
			}
			fn()
		}()
	}
}

func (rt *desktopRuntime) registerAppLifecycleHooks() {
	mygo.App.OnBeforeQuit(rt.onBeforeQuit)
	mygo.Power.OnSuspend(func() {
		app.HandleSystemSleep(rt.svc)
	})
	mygo.Power.OnResume(func() {
		go app.HandleSystemWake(rt.svc)
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		go app.RefreshPermissions(rt.svc)
		if !hasVisibleWindows {
			rt.showMainWindow()
		}
	})
	mygo.App.OnSecondInstance(func([]string, string) {
		rt.showMainWindow()
	})
	mygo.App.WhenReady(rt.onAppReady)
}

func (rt *desktopRuntime) onAppReady() {
	rt.appCtx, rt.appCancel = context.WithCancel(context.Background())
	rt.releaseKeepRunning = mygo.Power.KeepRunning("AgentScreen Virtual Display Studio")

	go rt.runSinkWorker()
	rt.initMainWindow()
	rt.initTray()
	rt.bindServiceCallbacks()

	go func() {
		if rt.quitting.Load() {
			return
		}
		if err := app.StartService(rt.svc, rt.appCtx); err != nil {
			log.Printf("studio service start warning: %v", err)
		}
	}()
}

func (rt *desktopRuntime) initMainWindow() {
	rt.mainWin = mygo.NewWindow(mygo.WindowOptions{
		Title:                "AgentScreen",
		Width:                mainWindowWidth,
		Height:               mainWindowHeight,
		MinWidth:             mainWindowMinWidth,
		MinHeight:            mainWindowMinHeight,
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 16, Y: 16},
		BackgroundColor:      studioBGColor,
		StateKey:             mainWindowStateKey,
		URL:                  "/",
	})

	onBecomeVisible := func() {
		if rt.quitting.Load() {
			return
		}
		rt.enqueueSinkTask(func() { app.SetWindowVisible(rt.svc, true) })
		go app.RefreshPermissions(rt.svc)
	}
	onBecomeHidden := func() {
		if rt.quitting.Load() {
			return
		}
		rt.enqueueSinkTask(func() { app.SetWindowVisible(rt.svc, false) })
	}
	rt.mainWin.OnShow(onBecomeVisible)
	rt.mainWin.OnRestore(onBecomeVisible)
	rt.mainWin.OnFocus(func() {
		if rt.quitting.Load() {
			return
		}
		go app.RefreshPermissions(rt.svc)
	})
	rt.mainWin.OnHide(onBecomeHidden)
	rt.mainWin.OnMinimize(onBecomeHidden)
	rt.mainWin.OnClose(func(e *mygo.CloseEvent) {
		if rt.quitting.Load() {
			return
		}
		e.PreventDefault()
		rt.enqueueSinkTask(func() { app.SetWindowVisible(rt.svc, false) })
		rt.mainWin.Hide()
	})
}

func (rt *desktopRuntime) bindServiceCallbacks() {
	app.SetPopoutCallbacks(
		rt.svc,
		func(sessionID string) {
			mygo.RunOnMain(func() { rt.openPopoutWindow(sessionID) })
		},
		func(sessionID string) {
			mygo.RunOnMain(func() {
				if sessionID == "" {
					rt.closeAllPopouts()
				} else {
					rt.closePopoutWindow(sessionID)
				}
			})
		},
		func(sessionID string, floating bool) {
			mygo.RunOnMain(func() { rt.setPopoutFloating(sessionID, floating) })
		},
	)
	app.SetFocusStudioCallback(rt.svc, func(_ string) {
		// View selection and reconciliation are already performed by StudioService.FocusStudio.
		mygo.RunOnMain(func() { rt.showMainWindow() })
	})
}

func (rt *desktopRuntime) showMainWindow() {
	if rt.quitting.Load() || rt.mainWin == nil {
		return
	}
	if mygo.App.IsHidden() {
		mygo.App.Show()
	}
	if rt.mainWin.IsMinimized() {
		rt.mainWin.Restore()
	}
	rt.enqueueSinkTask(func() { app.SetWindowVisible(rt.svc, true) })
	rt.mainWin.Show()
	rt.mainWin.Focus()
	mygo.App.Focus()
	go app.RefreshPermissions(rt.svc)
}

func (rt *desktopRuntime) openPopoutWindow(sessionID string) {
	if rt.quitting.Load() || sessionID == "" {
		return
	}
	rt.popoutsMu.Lock()
	if existing, ok := rt.popouts[sessionID]; ok && existing != nil && !existing.IsDestroyed() {
		rt.popoutsMu.Unlock()
		if existing.IsMinimized() {
			existing.Restore()
		}
		existing.Show()
		existing.Focus()
		id := sessionID
		rt.enqueueSinkTask(func() { app.SetPopoutVisible(rt.svc, id, true) })
		return
	}
	rt.popoutsMu.Unlock()

	snap := app.GetSnapshot(rt.svc)
	title := "AgentScreen Preview"
	size := geometry.Size{Width: 1920, Height: 1080}
	for _, s := range snap.Sessions {
		if s.ID == sessionID {
			title = fmt.Sprintf("%s — %d×%d", s.Name, s.Size.Width, s.Size.Height)
			if s.Size.Width > 0 && s.Size.Height > 0 {
				size = geometry.Size{Width: s.Size.Width, Height: s.Size.Height}
			}
			break
		}
	}
	w, h := geometry.FittedWindowSize(size, 780, 640, 360, 280, 44)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:                title,
		Width:                int(w),
		Height:               int(h),
		MinWidth:             360,
		MinHeight:            280,
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 14, Y: 14},
		BackgroundColor:      studioBGColor,
		URL:                  fmt.Sprintf("/?mode=popout&sessionId=%s", url.QueryEscape(sessionID)),
	})
	if aspect := size.AspectRatio(); aspect > 0 {
		win.SetAspectRatio(aspect)
	}

	rt.popoutsMu.Lock()
	rt.popouts[sessionID] = win
	rt.popoutsMu.Unlock()

	id := sessionID
	win.OnShow(func() {
		if rt.quitting.Load() {
			return
		}
		rt.enqueueSinkTask(func() { app.SetPopoutVisible(rt.svc, id, true) })
	})
	win.OnRestore(func() {
		if rt.quitting.Load() {
			return
		}
		rt.enqueueSinkTask(func() { app.SetPopoutVisible(rt.svc, id, true) })
	})
	win.OnHide(func() {
		if rt.quitting.Load() {
			return
		}
		rt.enqueueSinkTask(func() { app.SetPopoutVisible(rt.svc, id, false) })
	})
	win.OnMinimize(func() {
		if rt.quitting.Load() {
			return
		}
		rt.enqueueSinkTask(func() { app.SetPopoutVisible(rt.svc, id, false) })
	})
	win.OnClosed(func() {
		if rt.quitting.Load() {
			return
		}
		rt.popoutsMu.Lock()
		if cur, ok := rt.popouts[id]; ok && cur == win {
			delete(rt.popouts, id)
		}
		rt.popoutsMu.Unlock()
		rt.enqueueSinkTask(func() { app.RemovePopout(rt.svc, id) })
	})
	rt.enqueueSinkTask(func() { app.SetPopoutVisible(rt.svc, id, true) })
}

func (rt *desktopRuntime) closePopoutWindow(sessionID string) {
	rt.popoutsMu.Lock()
	win, ok := rt.popouts[sessionID]
	delete(rt.popouts, sessionID)
	rt.popoutsMu.Unlock()
	if ok && win != nil && !win.IsDestroyed() {
		win.Close()
	}
}

func (rt *desktopRuntime) closeAllPopouts() {
	rt.popoutsMu.Lock()
	wins := make([]*mygo.Window, 0, len(rt.popouts))
	for _, w := range rt.popouts {
		wins = append(wins, w)
	}
	rt.popouts = make(map[string]*mygo.Window)
	rt.popoutsMu.Unlock()
	for _, w := range wins {
		if w != nil && !w.IsDestroyed() {
			w.Close()
		}
	}
}

func (rt *desktopRuntime) setPopoutFloating(sessionID string, floating bool) {
	rt.popoutsMu.Lock()
	win := rt.popouts[sessionID]
	rt.popoutsMu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.SetAlwaysOnTop(floating)
	}
}

func (rt *desktopRuntime) onBeforeQuit(*mygo.QuitEvent) {
	rt.quitting.Store(true)
	app.SetTraySummaryCallback(rt.svc, nil)
	app.SetThemeSyncCallback(rt.svc, nil)
	app.SetPopoutCallbacks(rt.svc, nil, nil, nil)
	app.SetFocusStudioCallback(rt.svc, nil)
	rt.sinkStopOnce.Do(func() { close(rt.sinkStopCh) })
	rt.trayStopOnce.Do(func() { close(rt.trayStopCh) })
	rt.closeAllPopouts()

	if rt.releaseKeepRunning != nil {
		rt.releaseKeepRunning()
		rt.releaseKeepRunning = nil
	}
	if rt.appCancel != nil {
		rt.appCancel()
	}
	_ = app.CloseService(rt.svc)
}

func applyMyGoTheme(appearance app.Appearance) {
	switch app.NormalizeAppearance(appearance) {
	case app.AppearanceLight:
		mygo.Theme.SetSource(mygo.ThemeLight)
	case app.AppearanceDark:
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}
