package studio

import (
	"context"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

const (
	// lostDaemonGrace is how long the event stream may be down before the
	// window says so. A stream that only broke comes back within it.
	lostDaemonGrace = 700 * time.Millisecond
	// lostDaemonPeriod is the time the restarts of a daemon are counted over.
	lostDaemonPeriod = 10 * time.Minute
	// lostDaemonReturn is how long a daemon that was started again may take
	// until the event stream reaches it.
	lostDaemonReturn = 15 * time.Second
)

// lostDaemonPauses are the waits before each restart by itself within
// lostDaemonPeriod. A daemon that goes on ending after the last one is left for
// the user to start.
var lostDaemonPauses = []time.Duration{0, 5 * time.Second, 20 * time.Second}

// lostDaemon is what the window knows about a daemon that stopped answering
// while the window followed it.
type lostDaemon struct {
	// shown reports whether the window says that the daemon is gone.
	shown *ui.Signal[bool]
	// down reports whether the event stream is down, and outages counts how
	// often it went down.
	down    bool
	outages int
	// restarts holds when the window started the daemon again by itself.
	restarts []time.Time
	// pauses are the waits before those restarts.
	pauses []time.Duration
}

// lost reports whether the daemon of a live window is gone.
func (m *Model) lost() bool { return m.Mode() == ModeLive && m.daemon.lost.shown.Get() }

// noteConnection follows the event stream of the window. ctx ends with the
// stream, so nothing is started again for a window that is closing.
func (m *Model) noteConnection(ctx context.Context, up bool) {
	lost := &m.daemon.lost
	if ctx.Err() != nil || up != lost.down {
		return
	}
	lost.down = !up
	if up {
		if lost.shown.Peek() {
			m.live.reason = ""
			m.daemon.busy.Set(false)
			lost.shown.Set(false)
			m.refresh()
		}
		return
	}
	lost.outages++
	outage := lost.outages
	m.after(ctx, lostDaemonGrace, func() {
		if lost.down && lost.outages == outage {
			m.declareLost(ctx)
		}
	})
}

// declareLost says that the daemon is gone and starts it again when a Studio
// had started it. One that the user runs is theirs to start.
func (m *Model) declareLost(ctx context.Context) {
	lost := &m.daemon.lost
	m.live.reason = m.t("It stopped. Nothing new shows until it runs again.")
	m.terminalsDaemonLost()
	if m.signIn != nil {
		// The sign-in ran in the daemon too: it ended with it, and the panel
		// is the terminal the person uses again.
		m.signIn.term.daemonLost()
		m.signIn = nil
	}
	if m.daemon.Start != nil && m.Snapshot().Health.Managed {
		now := time.Now()
		recent := lost.restarts[:0]
		for _, at := range lost.restarts {
			if now.Sub(at) < lostDaemonPeriod {
				recent = append(recent, at)
			}
		}
		lost.restarts = recent
		if len(recent) < len(lost.pauses) {
			lost.restarts = append(recent, now)
			m.reviveDaemon(ctx, lost.pauses[len(recent)])
		} else {
			m.live.reason = m.tf("It keeps stopping, so it was not started again. Its log is honeycombd.log in %s.", m.daemon.DataDir)
		}
	}
	lost.shown.Set(true)
	m.refresh()
}

// reviveDaemon starts the lost daemon again after a pause. The event stream
// finds it by itself.
func (m *Model) reviveDaemon(ctx context.Context, pause time.Duration) {
	m.daemon.busy.Set(true)
	start := m.daemon.Start
	failed := func(why string) {
		if ctx.Err() == nil && m.daemon.lost.down {
			m.live.reason = why
			m.daemon.busy.Set(false)
			m.refresh()
		}
	}
	m.async(func() func() {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
		// A start attempt gets the whole minute: the deadline the window runs
		// under is no measure of how long honeycombd takes to lay out its
		// database on a busy machine, and a start that is cut short reports a
		// deadline instead of the service being up.
		startCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), daemonStartTimeout)
		defer cancel()
		link, err := start(startCtx)
		if err != nil {
			return func() { failed(m.tf("It did not start again: %s", err.Error())) }
		}
		_ = link.Close()
		return func() {
			outage := m.daemon.lost.outages
			m.after(ctx, lostDaemonReturn, func() {
				if m.daemon.lost.outages == outage {
					failed(m.t("It runs again, but the window does not reach it."))
				}
			})
		}
	})
}

// after runs apply on the main thread once pause has passed, unless ctx ends
// first.
func (m *Model) after(ctx context.Context, pause time.Duration, apply func()) {
	m.async(func() func() {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
			return func() {
				if ctx.Err() == nil {
					apply()
				}
			}
		}
	})
}

// StopFollowing ends what the window does for its daemon: it neither follows it
// nor starts it again. Quitting calls it before it ends the daemon.
func (m *Model) StopFollowing() {
	if m.live.genuiCancel != nil {
		m.live.genuiCancel()
	}
	if m.live.cancel != nil {
		m.live.cancel()
	}
}

// lostDaemonView says over the stage that the daemon is gone, and offers to
// start it when the window does not do that already.
func (m *Model) lostDaemonView() {
	ui.Show(m.lost, func() {
		ui.Column().Label("Background service notice").Style(
			s.Position(s.Absolute), s.Left(16), s.Right(16), s.Top(stage.HeaderHeight+12), s.Align(s.Center),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill), s.MaxWidth(520), s.Padding(12, 14), s.Radius(cornerPanel),
				s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
				m.panelShadow(),
			).Children(func() {
				ui.Dynamic(func() { m.serviceRow("Background service: ") })
			})
		})
	})
}
