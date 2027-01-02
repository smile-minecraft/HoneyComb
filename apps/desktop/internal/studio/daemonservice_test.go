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
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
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
	if got := model.status.Peek(); !strings.Contains(got, "background service cannot be started") {
		t.Errorf("retry status = %q, want it to explain that Studio cannot start the background service", got)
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
	if !tt.HasText("Background service: Offline") {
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
		return strings.Contains(model.status.Peek(), "background service did not start")
	}, "the retry button reports the failed start")
	if got := model.ServiceState(); got != serviceOffline {
		t.Errorf("service state after a failed start = %q, want %q", got, serviceOffline)
	}
	if got := model.Mode(); got != ModeStandalone {
		t.Errorf("mode after a failed start = %q, want standalone", got)
	}
}

// TestLateDaemonJoinsTheOpenWindow opens the window before the daemon answers,
// as the first start of an install does. The window connects by itself, does
// not repeat old notifications, and follows what happens from then on.
func TestLateDaemonJoinsTheOpenWindow(t *testing.T) {
	_, link, project, session, _ := startSeededDaemon(t, false)
	push := func(title string) {
		t.Helper()
		if err := link.Call(daemontest.Context(t), daemonlink.MethodNotificationsPush,
			map[string]any{"title": title, "sessionId": session.ID}, nil); err != nil {
			t.Fatal(err)
		}
	}
	push("Old news")
	before, err := link.Load(daemontest.Context(t))
	if err != nil {
		t.Fatal(err)
	}
	unread := int64(before.Badge.TotalUnread)
	ready := make(chan struct{})
	model, err := Open(context.Background(), Options{
		Platform: app.PlatformMacOS, Standalone: true, DataDir: t.TempDir(), KeepStarting: true,
		StartDaemon: func(ctx context.Context) (*daemonlink.Link, error) {
			select {
			case <-ready:
				return link, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Close)
	desktop := &desktopRecorder{}
	model.OnAttention(desktop.host())
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	if got := model.ServiceState(); got != serviceStarting {
		t.Errorf("the first frame says %q, want %q", got, serviceStarting)
	}

	close(ready)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Mode() == ModeLive }, "the window connects")
	if len(desktop.alerts) != 0 || desktop.badge != unread {
		t.Errorf("%d alerts and a badge of %d for old notifications, want 0 and %d", len(desktop.alerts), desktop.badge, unread)
	}
	push("New")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(desktop.alerts) == 1 }, "the new notification reaches the desktop")
	if got := desktop.alerts[0].Title; got != "New" {
		t.Errorf("alert %q, want New", got)
	}
	if err := link.Call(daemontest.Context(t), daemonlink.MethodSessionCreate,
		map[string]any{"projectId": project.ID, "title": "Created later"}, nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		for _, s := range model.Snapshot().Sessions {
			if s.Title == "Created later" {
				return true
			}
		}
		return false
	}, "the conversation created later shows up")
}

func TestOfflineTaskPreservesTitleWithoutCreatingDemoCard(t *testing.T) {
	m := standaloneWindow(t)
	m.toggleTaskComposer()
	m.taskDraft.Set("unsaved task")
	m.createTask()
	if len(m.shell.Stage().Kanban().Items()) != 0 || m.taskDraft.Peek() != "unsaved task" || m.status.Peek() == "" {
		t.Fatalf("offline task was not kept as an unsaved draft: items=%d draft=%q status=%q",
			len(m.shell.Stage().Kanban().Items()), m.taskDraft.Peek(), m.status.Peek())
	}
}

func TestOfflineMessagePreservesDraftWithoutDemoReply(t *testing.T) {
	m := standaloneWindow(t)
	attachment := attachmentPayload{
		Name:     "notes.txt",
		MIMEType: "text/plain",
		Data:     []byte("offline payload"),
	}
	m.sendMessageAttachments("offline note", []attachmentPayload{attachment})
	if got := m.composerDraft.Peek(); got != "offline note" {
		t.Fatalf("offline message draft = %q, want %q", got, "offline note")
	}
	restored := m.composerImages[m.composerSession()]
	if len(restored) != 1 || restored[0].Name != "notes.txt" || string(restored[0].Data) != "offline payload" {
		t.Fatalf("offline attachments not restored: got %d entries", len(restored))
	}
	if len(m.shell.Stage().Conversation().Entries()) != 0 {
		t.Fatalf("offline message created %d demo conversation entries, want 0", len(m.shell.Stage().Conversation().Entries()))
	}
	if m.status.Peek() == "" {
		t.Fatal("offline message left status empty, want daemon error")
	}
}
