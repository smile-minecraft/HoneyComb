package studio

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// standaloneWindow opens the clean workspace Studio shows when honeycombd is
// not running yet.
func standaloneWindow(t *testing.T) *Model {
	t.Helper()
	model, err := Open(context.Background(), Options{
		Platform:   app.PlatformMacOS,
		Standalone: true,
		DemoReason: "honeycombd was not found",
		DataDir:    t.TempDir(),
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("Open standalone: %v", err)
	}
	t.Cleanup(model.Close)
	return model
}

// TestStandaloneWindowStartsClean proves the first run of a machine without
// honeycombd shows a real empty state: no demo project, no invented bot and no
// made up board card.
func TestStandaloneWindowStartsClean(t *testing.T) {
	model := standaloneWindow(t)
	if got := model.Mode(); got != ModeStandalone {
		t.Fatalf("mode = %q, want standalone", got)
	}
	if got := model.Shell().Bots(); len(got) != 0 {
		t.Errorf("bots = %v, want no preset bot", got)
	}
	if got := model.Shell().Sessions(); len(got) != 0 {
		t.Errorf("sessions = %v, want none before a daemon answers", got)
	}
	for _, section := range model.Shell().Sidebar().Sections() {
		if section.Title == "Sessions" && len(section.Rows) != 0 {
			t.Errorf("sidebar session rows = %v, want none before a daemon answers", section.Rows)
		}
	}
	kanban := model.Shell().Stage().Kanban()
	if got := kanban.Items(); len(got) != 0 {
		t.Errorf("board items = %v, want none", got)
	}
}

// TestStandaloneWindowReportsWhyTheDaemonIsMissing proves the window explains
// the missing daemon in the Services state the wizard and the tray read.
func TestStandaloneWindowReportsWhyTheDaemonIsMissing(t *testing.T) {
	model := standaloneWindow(t)
	if got := model.ServiceState(); got != serviceOffline {
		t.Errorf("service state = %q, want %q", got, serviceOffline)
	}
	if got := model.ServiceDetail(); !strings.Contains(got, "honeycombd was not found") {
		t.Errorf("service detail = %q, want the reason the daemon is missing", got)
	}
	if got := model.DataDir(); got == "" {
		t.Error("the window does not know the data directory it was given")
	}
	if model.CanStartDaemon() {
		t.Error("the clean window offers a start button without a start function")
	}
	model.retryDaemon()
	if got := model.status.Peek(); !strings.Contains(got, "honeycombd") {
		t.Errorf("retry status = %q, want it to explain that Studio cannot start the daemon", got)
	}
}

// TestStandaloneStartOffersTheWizardOnce proves a clean first run opens the
// setup wizard while it is still unanswered, and stops offering it after Skip.
func TestStandaloneStartOffersTheWizardOnce(t *testing.T) {
	model := standaloneWindow(t)
	if model.Shell().Onboarding().IsOpen() {
		t.Fatal("the model opened the wizard before the window was on screen")
	}
	model.OpenOnboardingOnFirstRun()
	if !model.Shell().Onboarding().IsOpen() {
		t.Fatal("a clean first run did not offer the setup wizard")
	}
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	if !tt.HasText("Service: Offline") {
		t.Fatalf("the wizard does not report the offline daemon: %q", tt.Texts())
	}
	press(t, tt, "Skip the setup wizard")
	model.OpenOnboardingOnFirstRun()
	if model.Shell().Onboarding().IsOpen() {
		t.Error("the wizard came back after Skip")
	}
}

// TestRetryDaemonReportsAFailedStart drives the retry button with a start
// function that fails, checking the window reports the failure and stays in its
// clean offline state instead of crashing or pretending it connected.
func TestRetryDaemonReportsAFailedStart(t *testing.T) {
	model := standaloneWindow(t)
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	model.daemon.Start = func(context.Context) (*daemonlink.Link, error) {
		return nil, errors.New("honeycombd exited with status 1")
	}
	model.retryDaemon()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "honeycombd did not start")
	}, "the retry button reports the failed start")
	if got := model.ServiceState(); got != serviceOffline {
		t.Errorf("service state after a failed start = %q, want %q", got, serviceOffline)
	}
	if got := model.Mode(); got != ModeStandalone {
		t.Errorf("mode after a failed start = %q, want standalone", got)
	}
}
