package studio

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
)

const (
	// daemonStartTimeout bounds one start attempt. A running daemon answers
	// within a second, but the first start of an install or an update can take
	// much longer: the system checks the program before it lets it run.
	daemonStartTimeout = time.Minute
	// daemonAttachTimeout bounds reading the first content from a daemon.
	daemonAttachTimeout = 8 * time.Second
)

// The service states the Services page and the tray menu report.
const (
	serviceConnected = "Connected"
	serviceStarting  = "Starting"
	serviceOffline   = "Offline"
)

// daemonState records what the Services page reports about the local
// honeycombd, and how that page starts one.
type daemonState struct {
	// DataDir is the honeycombd data directory.
	DataDir string
	// Binary is the honeycombd executable found on this machine, empty when
	// none was found.
	Binary string
	// Start runs honeycombd and returns a link to it; nil hides the retry
	// button.
	Start func(ctx context.Context) (*daemonlink.Link, error)
	// keepStarting makes the window start a daemon once it is on screen. It
	// counts as busy from the beginning, so the first frame says so.
	keepStarting bool
	// busy reports whether a start attempt is running.
	busy *ui.Signal[bool]
	// lost is about a daemon that stopped while the window followed it.
	lost lostDaemon
}

// newDaemonState seeds the daemon state.
func newDaemonState() daemonState {
	return daemonState{busy: ui.NewSignal(false), lost: lostDaemon{shown: ui.NewSignal(false), pauses: lostDaemonPauses}}
}

// ServiceState names the daemon state the tray menu and the wizard show:
// Connected while the window follows one, Starting during a start attempt and
// Offline when no daemon answers.
func (m *Model) ServiceState() string {
	if m.Mode() == ModeLive && !m.lost() {
		return serviceConnected
	}
	if m.daemon.busy != nil && m.daemon.busy.Get() {
		return serviceStarting
	}
	return serviceOffline
}

// ServiceStateValue names the daemon state for a menu built outside the
// render loop, so a tray item can read it on the main thread.
func (m *Model) ServiceStateValue() string { return m.ServiceState() }

// ServiceDetail says where honeycombd runs and which executable starts it.
func (m *Model) ServiceDetail() string {
	lost := m.lost()
	if m.Mode() == ModeLive && !lost {
		return m.ModeDetail()
	}
	if m.daemon.busy != nil && m.daemon.busy.Get() {
		if lost {
			return "It stopped and is being started again. The window catches up by itself."
		}
		return "The first start after an install or an update can take a moment."
	}
	detail := m.live.reason
	if detail == "" {
		detail = "Background service is not running"
	}
	return detail
}

// DaemonAddress reports where the daemon of the window listens. It goes on
// answering after Close.
func (m *Model) DaemonAddress() (address app.Endpoint, ok bool) {
	m.live.mu.Lock()
	defer m.live.mu.Unlock()
	if m.live.link == nil {
		return app.Endpoint{}, false
	}
	return m.live.link.Address(), true
}

// AgentsWorking counts the conversations whose agent is at work.
func (m *Model) AgentsWorking() int {
	working := 0
	if m.Mode() == ModeLive {
		for _, session := range m.Snapshot().Sessions {
			if session.Running {
				working++
			}
		}
	}
	return working
}

// DataDir reports the honeycombd data directory the window knows. A path the
// command line handed over with a repeated separator is cleaned first, so the
// window never shows a path the file system does not.
func (m *Model) DataDir() string {
	dir := strings.TrimSpace(m.daemon.DataDir)
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

// DaemonBinary reports the honeycombd executable the window found.
func (m *Model) DaemonBinary() string { return m.daemon.Binary }

// CanStartDaemon reports whether the Services page can start honeycombd.
func (m *Model) CanStartDaemon() bool {
	return m.daemon.Start != nil && (m.Mode() != ModeLive || m.lost())
}

// newStandaloneModel builds a clean workspace: an empty shell with no
// projects, sessions or bots, so a first run shows a real empty state instead
// of invented content.
func newStandaloneModel(opts Options) (*Model, error) {
	cfg := app.DefaultConfig()
	cfg.Layout.WindowWidth = DefaultWindowWidth
	cfg.Layout.WindowHeight = DefaultWindowHeight
	shell, err := app.NewShell(app.Options{
		Config: cfg, ConfigPath: opts.ConfigPath, Platform: opts.Platform, Now: opts.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("studio: assemble standalone shell: %w", err)
	}
	model, err := NewModel(shell, Demo{}, opts.Now)
	if err != nil {
		return nil, err
	}
	model.mode = ModeStandalone
	return model, nil
}

// AttachLink connects a window that started without a daemon to one that has
// just come up: it reads the first snapshot, switches the window to live data
// and lets the event stream take over. The window keeps its settings and its
// selection.
func (m *Model) AttachLink(ctx context.Context, link *daemonlink.Link) error {
	if link == nil {
		return errors.New("studio: no daemon link to attach")
	}
	if m.Mode() == ModeLive && m.live.link != nil {
		return nil
	}
	gen := m.beginAccountsRead()
	snap, err := link.Load(ctx)
	if err != nil {
		return err
	}
	last, err := link.LastSeq(ctx)
	if err != nil && !daemonlink.IsMethodNotFound(err) {
		return err
	}
	m.live.mu.Lock()
	m.live.link = link
	m.live.lastSeq = last
	m.live.reason = ""
	m.live.started = false
	m.daemon.lost.down = false
	m.live.mu.Unlock()
	m.mode = ModeLive
	// The demo finding explains the demo board the window leaves behind: the
	// live window speaks of what its daemon publishes.
	m.withdrawIntellectDemo()
	if err := m.applySnapshotAt(snap, gen); err != nil {
		return err
	}
	if m.shell.Sidebar().SelectedID() == "" && len(snap.Projects) > 0 {
		_, _ = m.shell.SelectChannel(sidebar.ChannelHexMapID)
	}
	m.loadActiveSession()
	if _, ok := m.selectedSession(); !ok && len(snap.Sessions) > 0 {
		m.loadUsage(snap.Sessions[0].ID)
	}
	m.refreshRegistry()
	m.readDispatchSwitch()
	if m.ctx != nil {
		m.startLive(m.ctx)
	}
	m.refresh()
	return nil
}

// retryDaemon runs the Services page retry button and the tray retry item: it
// starts honeycombd unless an attempt is running, and reports what went wrong.
func (m *Model) retryDaemon() {
	if m.daemon.Start == nil {
		m.status.Set(m.t("The background service cannot be started from here. Start it manually, then reopen Studio."))
		return
	}
	if m.daemon.busy.Get() {
		return
	}
	if m.lost() {
		m.daemon.lost.restarts = nil
		m.reviveDaemon(m.live.ctx, 0)
		return
	}
	m.startDaemon()
}

// startDaemon starts honeycombd in the background and connects the window to it.
func (m *Model) startDaemon() {
	m.daemon.busy.Set(true)
	m.status.Set("")
	start := m.daemon.Start
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonStartTimeout)
		defer cancel()
		link, err := start(ctx)
		return func() {
			m.daemon.busy.Set(false)
			if err != nil {
				m.live.reason = err.Error()
				m.status.Set(m.tf("The background service did not start: %s", err.Error()))
				return
			}
			attachCtx, attachCancel := context.WithTimeout(context.Background(), daemonAttachTimeout)
			defer attachCancel()
			if attachErr := m.AttachLink(attachCtx, link); attachErr != nil {
				_ = link.Close()
				m.status.Set(m.tf("The background service started but Studio could not connect: %s", attachErr.Error()))
				return
			}
			m.status.Set("")
		}
	})
}
