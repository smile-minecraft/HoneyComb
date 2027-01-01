package main

import (
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
)

// trayRefreshInterval is how often the menu bar item re-reads the daemon state.
const trayRefreshInterval = 2 * time.Second

// trayID is the identifier of the menu bar item, stable across launches.
const trayID = "honeycomb-studio"

// studioWindow pairs the window with its model and menu bar item, and remembers
// whether the user asked to quit rather than to hide the window.
type studioWindow struct {
	model    *studio.Model
	window   *mygo.Window
	tray     *mygo.Tray
	status   *mygo.MenuItem
	quitting atomic.Bool
	// agreed is set once the user agreed to stop working agents.
	agreed bool
	stop   chan struct{}
}

// newStudioWindow pairs a window with its model.
func newStudioWindow(model *studio.Model, window *mygo.Window) *studioWindow {
	return &studioWindow{model: model, window: window, stop: make(chan struct{})}
}

// daemonMenuLabel names the menu bar status item for a service state.
func daemonMenuLabel(state string) string {
	return "Daemon: " + state
}

// hidesOnClose reports whether closing the window should hide it to the menu
// bar instead of ending the app: only while the user has not asked to quit and
// background running is on.
func (w *studioWindow) hidesOnClose(quitting, backgroundRun bool) bool {
	return !quitting && backgroundRun
}

// install builds the menu bar item, the close handler and the status refresher.
// It must run once the app is ready.
func (w *studioWindow) install() error {
	if err := w.installTray(); err != nil {
		return err
	}
	w.watchLifecycle()
	w.window.OnClose(func(e *mygo.CloseEvent) {
		if e.Quitting {
			return
		}
		if !w.hidesOnClose(w.quitting.Load(), w.model.Shell().Settings().BackgroundRun()) {
			// Without background running, closing the window ends the app.
			if !w.mayQuit() {
				e.PreventDefault()
			}
			return
		}
		e.PreventDefault()
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
		w.window.Hide()
	})
	go w.refreshStatus()
	return nil
}

// installTray creates the menu bar item from the WorkBee logo, with the open,
// wizard, daemon status and quit entries.
func (w *studioWindow) installTray() error {
	icon, err := assets.WorkBeeTrayIconPNG(assets.DefaultTrayIconSize)
	if err != nil {
		return err
	}
	w.status = &mygo.MenuItem{ID: "daemon-status", Label: daemonMenuLabel(w.model.ServiceState())}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{ID: "open", Label: "Open HoneyComb Studio", Click: func(*mygo.MenuItem, *mygo.Window) { w.show() }},
		{ID: "wizard", Label: "Setup Wizard", Click: func(*mygo.MenuItem, *mygo.Window) {
			w.show()
			w.model.OpenOnboarding()
		}},
		w.status,
		mygo.Separator(),
		{ID: "quit", Label: "Quit HoneyComb Studio", Click: func(*mygo.MenuItem, *mygo.Window) { w.quit() }},
	})
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             trayID,
		Icon:           icon,
		IconIsTemplate: true,
		ToolTip:        "HoneyComb Studio",
		Menu:           menu,
	})
	if err != nil {
		return err
	}
	w.tray = tray
	tray.OnClick(func() { w.show() })
	return nil
}

// show brings the window back from the menu bar, restoring the ordinary dock
// presence on macOS.
func (w *studioWindow) show() {
	mygo.RunOnMain(func() {
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyRegular)
		w.window.Show()
		w.window.Focus()
	})
}

// quit ends the app for real: the close handler lets the window go, and closing
// the window closes the model and the shell.
func (w *studioWindow) quit() {
	w.quitting.Store(true)
	mygo.App.Quit()
}

// refreshStatus keeps the menu bar daemon entry in step with the window. The
// model belongs to the main thread, so it is read there.
func (w *studioWindow) refreshStatus() {
	ticker := time.NewTicker(trayRefreshInterval)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			mygo.RunOnMain(func() {
				// The window's timer runs whether or not the window is on
				// screen, which is what lets a page nothing looks at any more
				// give its web view back while the app sits in the menu bar.
				w.model.SweepIdle()
				if state := w.model.ServiceState(); state != last && w.status != nil {
					last = state
					w.status.SetLabel(daemonMenuLabel(state))
				}
			})
		}
	}
}
