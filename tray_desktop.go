package main

import (
	"fmt"
	"log"
	"runtime"
	"strings"

	"github.com/Bistutu/AgentScreen/internal/app"
	"github.com/Bistutu/AgentScreen/internal/displaycore"
	"github.com/egoist/mygo"
)

// initTray creates the macOS menu bar tray icon with NO static NSMenu attached.
// Dynamic PopUpMenu avoids macOS 26 static-menu conflicts and weak-reference reclamation.
func (rt *desktopRuntime) initTray() {
	initial := app.BuildTraySummary(rt.svc)
	initialSig := traySignature(initial)
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "agentscreen-tray",
		Icon:           makeTemplateTrayIcon(),
		IconIsTemplate: true,
		ToolTip:        formatTrayToolTip(initial, rt.displayVer),
	})
	if err != nil {
		log.Printf("tray init warning: %v", err)
	}
	rt.trayIcon = tray

	if tray != nil {
		tray.OnClick(rt.showTrayMenu)
		tray.OnRightClick(rt.showTrayMenu)
	}
	go rt.runTrayWorker(initialSig)
	app.SetTraySummaryCallback(rt.svc, rt.enqueueTraySummary)
}

func (rt *desktopRuntime) showTrayMenu() {
	if rt.quitting.Load() || rt.trayIcon == nil {
		return
	}
	summary := app.BuildTraySummary(rt.svc)
	menu := rt.buildTrayMenu(summary)
	rt.setActiveTrayMenu(menu)
	defer func() {
		runtime.KeepAlive(menu)
		if !rt.quitting.Load() && rt.trayIcon != nil {
			rt.trayIcon.SetMenu(nil)
		}
		rt.setActiveTrayMenu(nil)
	}()

	rt.trayIcon.SetMenu(menu)
	rt.trayIcon.PopUpMenu()
}

func (rt *desktopRuntime) setActiveTrayMenu(m *mygo.Menu) {
	rt.trayMenuMu.Lock()
	rt.activeTrayMenu = m
	rt.trayMenuMu.Unlock()
}

func (rt *desktopRuntime) runTrayWorker(lastSig string) {
	for {
		select {
		case <-rt.trayStopCh:
			return
		case st := <-rt.trayCh:
			if rt.quitting.Load() || rt.trayIcon == nil {
				return
			}
			sig := traySignature(st)
			if sig == lastSig {
				continue
			}
			lastSig = sig
			rt.trayIcon.SetToolTip(formatTrayToolTip(st, rt.displayVer))
		}
	}
}

func (rt *desktopRuntime) enqueueTraySummary(st app.TraySummary) {
	if rt.quitting.Load() {
		return
	}
	select {
	case rt.trayCh <- st:
		return
	default:
	}
	select {
	case <-rt.trayCh:
	default:
	}
	select {
	case rt.trayCh <- st:
	default:
	}
}

func (rt *desktopRuntime) buildTrayMenu(st app.TraySummary) *mygo.Menu {
	zh := isTrayZh(st.Language)
	items := []*mygo.MenuItem{
		{ID: "status-header", Label: formatTrayStatusHeader(st), Disabled: true},
		mygo.Separator(),
	}

	if len(st.Sessions) > 0 {
		for _, sess := range st.Sessions {
			sid := sess.ID
			statusDot := "●"
			if !sess.Online {
				statusDot = "○"
			} else if sess.Paused {
				statusDot = "❚❚"
			}
			label := fmt.Sprintf("%s %s · %d×%d", statusDot, sess.Name, sess.Width, sess.Height)
			if sess.HiDPI {
				label += " HiDPI"
			}
			items = append(items, &mygo.MenuItem{
				ID:    "display-" + sid,
				Label: label,
				Submenu: []*mygo.MenuItem{
					{
						ID:    "focus-" + sid,
						Label: trayText(zh, "Focus", "聚焦预览"),
						Click: func(*mygo.MenuItem, *mygo.Window) {
							rt.showMainWindow(sid)
						},
					},
					{
						ID:    "popout-" + sid,
						Label: trayText(zh, "Pop Out", "独立浮窗"),
						Click: func(*mygo.MenuItem, *mygo.Window) {
							go func() { _, _ = rt.svc.OpenPopout(sid) }()
						},
					},
					{
						ID:    "screenshot-" + sid,
						Label: trayText(zh, "Save Screenshot", "保存截图"),
						Click: func(*mygo.MenuItem, *mygo.Window) {
							go func() { _, _ = rt.svc.SaveScreenshot(sid) }()
						},
					},
					mygo.Separator(),
					{
						ID:    "close-" + sid,
						Label: trayText(zh, "Close", "关闭显示器"),
						Click: func(*mygo.MenuItem, *mygo.Window) {
							go func() { _, _ = rt.svc.CloseDisplay(sid) }()
						},
					},
				},
			})
		}
		items = append(items, mygo.Separator())
	}

	atCapacity := st.ActiveCount >= st.MaxDisplays && st.MaxDisplays > 0
	quickPresets := []struct {
		id     string
		label  string
		width  int
		height int
		hiDPI  bool
	}{
		{id: "quick-1080p", label: "+ 1080p", width: 1920, height: 1080, hiDPI: true},
		{id: "quick-1440p", label: "+ 1440p", width: 2560, height: 1440, hiDPI: true},
		{id: "quick-portrait", label: trayText(zh, "+ Portrait", "+ 竖屏 1080×1920"), width: 1080, height: 1920, hiDPI: true},
	}
	for _, p := range quickPresets {
		preset := p
		items = append(items, &mygo.MenuItem{
			ID:       preset.id,
			Label:    preset.label,
			Disabled: atCapacity,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() {
					_, _ = rt.svc.CreateDisplay(app.CreateDisplayRequest{
						Width:  preset.width,
						Height: preset.height,
						HiDPI:  preset.hiDPI,
					})
				}()
			},
		})
	}

	items = append(items,
		mygo.Separator(),
		&mygo.MenuItem{
			ID:    "open-studio",
			Label: trayText(zh, "Open AgentScreen", "打开 AgentScreen"),
			Click: func(*mygo.MenuItem, *mygo.Window) { rt.showMainWindow("") },
		},
		&mygo.MenuItem{
			ID:    "quit",
			Label: trayText(zh, "Quit AgentScreen", "退出 AgentScreen"),
			Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() },
		},
	)
	return mygo.NewMenu(items)
}

func formatTrayStatusHeader(st app.TraySummary) string {
	zh := isTrayZh(st.Language)
	maxD := st.MaxDisplays
	if maxD <= 0 {
		maxD = displaycore.MaximumDisplays
	}
	if !st.Connected {
		if st.ConnectionError != "" {
			return trayText(zh, "Disconnected", "未连接") + " · " + st.ConnectionError
		}
		return trayText(zh, "Connecting…", "正在连接…")
	}
	backendLabel := st.Backend
	if backendLabel == string(displaycore.BackendMock) {
		backendLabel = trayText(zh, "Mock", "模拟")
	} else if backendLabel == string(displaycore.BackendMacOS) {
		backendLabel = "macOS"
	} else if backendLabel == "" {
		backendLabel = "Studio"
	}
	if st.ActiveCount == 0 {
		return fmt.Sprintf("%s · %s", backendLabel, trayText(zh, "No active displays", "无活动显示器"))
	}
	return fmt.Sprintf("%s · %d/%d %s", backendLabel, st.ActiveCount, maxD, trayText(zh, "displays", "块显示器"))
}

func formatTrayToolTip(st app.TraySummary, ver string) string {
	return fmt.Sprintf("AgentScreen v%s · %s", ver, formatTrayStatusHeader(st))
}

func traySignature(st app.TraySummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%v|%s|%d|%d|%s|%v|%s|%s",
		st.Connected,
		st.Backend,
		st.ActiveCount,
		st.MaxDisplays,
		st.SelectedID,
		st.Paused,
		st.Language,
		st.ConnectionError,
	)
	for _, s := range st.Sessions {
		fmt.Fprintf(&b, "|%s:%s:%dx%d:%v:%v:%v:%v",
			s.ID, s.Name, s.Width, s.Height, s.Online, s.HiDPI, s.Paused, s.PopoutOpen)
	}
	for _, p := range st.PopoutIDs {
		b.WriteByte('|')
		b.WriteString(p)
	}
	return b.String()
}

func isTrayZh(lang app.Language) bool {
	return app.NormalizeLanguage(lang) == app.LanguageZhHans
}

func trayText(zh bool, en, zhText string) string {
	if zh {
		return zhText
	}
	return en
}
