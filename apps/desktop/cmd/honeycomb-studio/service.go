package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// daemonStopTimeout bounds how long Studio waits for its daemon to end. The
// daemon needs a moment to stop the agents.
const daemonStopTimeout = 5 * time.Second

// studioVersion is the version of the packaged app, or the one compiled in when
// Studio runs from a build of its own.
func studioVersion() string {
	if packaged := mygo.App.Version(); packaged != "" {
		return packaged
	}
	return Version
}

// managedDaemon reports the health of the daemon at address when a Studio
// started it. One that the user started is not ours to end.
func managedDaemon(address app.Endpoint) (*daemonlink.Link, daemonlink.Health, bool) {
	link, err := daemonlink.Dial(address, autoProbeTimeout)
	if err != nil {
		return nil, daemonlink.Health{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), autoProbeTimeout)
	defer cancel()
	health, err := link.Health(ctx)
	if err != nil || !health.Managed {
		_ = link.Close()
		return nil, health, false
	}
	return link, health, true
}

// stopManagedDaemon ends the daemon at address if a Studio started it, and
// waits until it does not answer any more.
func stopManagedDaemon(address app.Endpoint) error {
	link, _, ok := managedDaemon(address)
	if !ok {
		return nil
	}
	defer func() { _ = link.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), daemonStopTimeout)
	defer cancel()
	if err := link.Shutdown(ctx); err != nil {
		return fmt.Errorf("stop honeycombd: %w", err)
	}
	for {
		if _, err := link.Health(ctx); err != nil && ctx.Err() == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("honeycombd still answers after %s", daemonStopTimeout)
		case <-time.After(daemonPollInterval / 2):
		}
	}
}

// packagedVersion is the version of the daemon that belongs to a packaged
// Studio, and empty for one that runs from a build of its own.
func packagedVersion() string {
	exe, err := os.Executable()
	if err != nil || packagedHoneycombd(filepath.Dir(exe)) == "" {
		return ""
	}
	return studioVersion()
}

// endDaemonOnQuit makes quitting end the daemon Studio started. While an agent
// is at work the user is asked first.
func (w *studioWindow) endDaemonOnQuit() {
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if !e.SessionEnding && !w.mayQuit() {
			e.PreventDefault()
		}
	})
	mygo.App.OnQuitCanceled(func() {
		w.quitting.Store(false)
		w.agreed = false
	})
	mygo.App.OnQuit(func() {
		close(w.stop)
		// The window must not start again what ends here.
		w.model.StopFollowing()
		if address, ok := w.model.DaemonAddress(); ok {
			if err := stopManagedDaemon(address); err != nil {
				fmt.Fprintf(os.Stderr, "honeycomb-studio: %v\n", err)
			}
		}
	})
}

// mayQuit asks the user, once, before quitting cuts agents off.
func (w *studioWindow) mayQuit() bool {
	working := w.model.AgentsWorking()
	if working == 0 || w.agreed {
		return true
	}
	address, ok := w.model.DaemonAddress()
	if !ok {
		return true
	}
	link, _, managed := managedDaemon(address)
	if !managed {
		return true
	}
	_ = link.Close()
	message := "An agent is still working."
	if working > 1 {
		message = fmt.Sprintf("%d agents are still working.", working)
	}
	answer, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent: w.window,
		Type:   mygo.MessageWarning, Message: message,
		Detail:  "Quitting stops it in the middle of its work. What it changed so far stays in your project.",
		Buttons: []string{"Quit and Stop", "Cancel"}, DefaultButton: 1, CancelButton: 1, DestructiveButtons: []int{0},
	})
	w.agreed = err != nil || answer.Button == 0
	return w.agreed
}
