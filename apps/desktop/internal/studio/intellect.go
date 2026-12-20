package studio

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// This file is the thin binding between the window and the Intellect
// controller. The controller arbitrates on its own; the window only reports
// what the user did, hands it the findings the daemon published, and applies
// the one action it answers with, an automatic follow. No surface of the
// window decides on its own to show a finding or to move.

// intellectWakeSlack is added to the wake-up the controller asks for, so the
// timer never fires a hair before the deadline it was armed for.
const intellectWakeSlack = 40 * time.Millisecond

// applyIntellectDirective hands one directive the daemon published to the
// controller and re-evaluates the window. It runs on the UI goroutine: the
// genui feed posts it, so no other goroutine touches the controller.
func (m *Model) applyIntellectDirective(d protocol.IntellectDirective) {
	if !m.shell.Intellect().Offer(d) {
		return
	}
	m.evaluateIntellect()
}

// noteIntellectInput tells the controller that the user focused or typed in a
// guarded surface, which opens the fifteen second cool down: no suggestion and
// no automatic follow while the user is working in an editor, a terminal, a
// text input or a form.
func (m *Model) noteIntellectInput(kind intellect.FocusKind) {
	m.shell.Intellect().NotifyInput(kind)
	m.evaluateIntellect()
}

// evaluateIntellect drives the controller one step with the guards the window
// can see, applies the follow it asks for, and arms the next wake-up.
func (m *Model) evaluateIntellect() {
	ctrl := m.shell.Intellect()
	ctrl.SetPinned(m.deckTabPinned())
	if follow, due := ctrl.Evaluate(); due {
		m.applyIntellectFollow(follow)
	}
	m.armIntellectWakeup(ctrl.NextDeadline())
	m.refresh()
}

// deckTabPinned reports whether the deck holds a surface the user pinned. A
// pinned tab is never left by an automatic follow.
func (m *Model) deckTabPinned() bool {
	d := m.shell.Deck()
	tab, ok := d.Tab(d.Active())
	return ok && tab.Pinned
}

// applyIntellectFollow brings the area the finding addresses into view. The
// controller has already refused the follow while a guarded surface had focus,
// while a surface was pinned, or while the follow interval had not run out, so
// this is the only place an Intellect finding is allowed to move a pane. It
// returns whether the window moved.
func (m *Model) applyIntellectFollow(follow intellect.Follow) bool {
	switch follow.Area {
	case protocol.IntellectAreaDeck:
		// The deck either opens the surface the finding names or, for an action
		// the desktop has no surface for, comes back into view as it was.
		if surface, ok := intellectDeckSurface(follow.Directive.Action); ok {
			if _, err := m.shell.Deck().OpenSurface(surface); err == nil {
				return true
			}
		}
		if m.shell.Deck().Collapsed() {
			if _, err := m.shell.ToggleDeck(); err == nil {
				return true
			}
		}
		return false
	case protocol.IntellectAreaKanban:
		return m.showStageView(stage.ViewKanban)
	case protocol.IntellectAreaHexMap:
		// The hex map keeps the lens the user chose: a follow switches to the
		// map and never to another projection of it.
		return m.showStageView(stage.ViewHexMap)
	case protocol.IntellectAreaUsage:
		if m.shell.Usage().Expanded() {
			return false
		}
		if _, err := m.shell.ToggleUsage(); err == nil {
			return true
		}
		return false
	}
	return false
}

// showStageView switches the stage to view, and reports false when it already
// shows it.
func (m *Model) showStageView(view stage.View) bool {
	if m.shell.Stage().View() == view {
		return false
	}
	return m.shell.Stage().SetView(view) == nil
}

// intellectDeckSurface maps the deck action the daemon published onto the deck
// surface the follow opens. An action the desktop has no surface for is not
// invented here: the finding still shows its reason and the user decides.
func intellectDeckSurface(action string) (string, bool) {
	switch action {
	case "deck.open_review_diff":
		return deck.SurfaceIDDiff, true
	default:
		return "", false
	}
}

// openIntellectSuggestions follows the finding the suggestion strip shows. It
// is the user's own click, so no guard rail stands between it and the window.
func (m *Model) openIntellectSuggestions() {
	suggestion, ok := m.shell.Intellect().Suggestion()
	if !ok {
		return
	}
	m.act(func() error {
		m.applyIntellectFollow(intellect.Follow{Directive: suggestion, Area: suggestion.TargetArea})
		return nil
	})
}

// dismissIntellectSuggestion ignores the finding the suggestion strip shows.
// The controller remembers the dedupe key, so the same observation does not
// come back until the daemon names a new one.
func (m *Model) dismissIntellectSuggestion() {
	ctrl := m.shell.Intellect()
	ctrl.DismissSlot()
	m.evaluateIntellect()
}

// toggleIntellectMute is the one-click mute: it silences every Intellect
// surface of the window at once.
func (m *Model) toggleIntellectMute() {
	m.shell.Intellect().ToggleMuted()
	m.evaluateIntellect()
}

// toggleIntellectAutoFollow flips the automatic follow switch. It is off until
// the user turns it on, so the window never moves on its own initiative.
func (m *Model) toggleIntellectAutoFollow() {
	m.shell.Intellect().ToggleAutoFollow()
	m.evaluateIntellect()
}

// armIntellectWakeup arms the wake-up for the deadline the controller named,
// on the window loop rather than on a goroutine of its own. A wake-up already
// armed earlier stays, since it fires first and arms the next one itself.
func (m *Model) armIntellectWakeup(deadline time.Time) {
	if m.ctx == nil || deadline.IsZero() {
		// An unmounted window has no loop to wake.
		return
	}
	if !m.intellectWakeAt.IsZero() && !deadline.Before(m.intellectWakeAt) {
		return
	}
	delay := deadline.Sub(m.now())
	if delay < 0 {
		delay = 0
	}
	m.intellectWakeAt = deadline
	if m.intellectCancel != nil {
		m.intellectCancel()
	}
	m.intellectCancel = m.ctx.After(delay+intellectWakeSlack, func() {
		m.intellectWakeAt = time.Time{}
		m.intellectCancel = nil
		m.evaluateIntellect()
	})
}

// intellectStagePills draws the two switches of the Intellect UI: the
// automatic follow and the one-click mute. Both stay reachable whether or not a
// finding is on screen, so the user never has to wait for one to silence it.
func (m *Model) intellectStagePills() {
	ui.Dynamic(func() {
		ctrl := m.read().Intellect()
		m.pill("Auto-follow", ctrl.AutoFollow, m.toggleIntellectAutoFollow).Label("Auto-follow toggle")
		if muted := ctrl.Muted(); muted {
			m.pill("Muted", func() bool { return true }, m.toggleIntellectMute).Label("Unmute Intellect")
			return
		}
		m.pill("Mute", func() bool { return false }, m.toggleIntellectMute).Label("Mute Intellect")
	})
}

// intellectSuggestionStripView draws the single suggestion strip of the
// window: one line that explains what the rule saw and the two gestures the
// user has over it, following the finding and ignoring it. The controller
// decides whether the strip exists at all, so there is never a second one.
func (m *Model) intellectSuggestionStripView() {
	suggestion := func() (protocol.IntellectDirective, bool) {
		return m.read().Intellect().Suggestion()
	}
	ui.Show(func() bool {
		_, ok := suggestion()
		return ok
	}, func() {
		ui.Row().Label("Intellect suggestion").Style(
			s.Position(s.Absolute), s.Left(16), s.MaxWidth(s.Percent(72)), s.Height(30),
			s.Padding(0, 10), s.Radius(8), s.Gap(8),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			s.Bottom(func() s.Length {
				// The conversation view is native, so the composer owns the
				// bottom of the stage: the strip sits above the footer line.
				if m.read().Stage().View() == stage.ViewConversation {
					return s.Px(conversationStatusInset + 24)
				}
				return s.Px(40)
			}),
		).Children(func() {
			ui.Text(func() string {
				d, _ := suggestion()
				return d.Reason
			}).Style(m.metaText(), s.MaxLines(1), s.Shrink(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
			m.pill("Open", func() bool { return false }, m.openIntellectSuggestions).Label("Open the suggested surface")
			m.pill("Ignore", func() bool { return false }, m.dismissIntellectSuggestion).Label("Ignore the suggestion")
			m.pill("Silence", func() bool { return false }, m.toggleIntellectMute).Label("Silence every Intellect finding")
		})
	})
}

// intellectStageHintView draws the ambient tier 0 hint of the view the stage
// shows. A hint is a quiet marker: one line, no action, no interruption, and
// nothing about it moves the view the user picked.
func (m *Model) intellectStageHintView() {
	hint := func() (protocol.IntellectDirective, bool) {
		shell := m.read()
		switch shell.Stage().View() {
		case stage.ViewKanban:
			return shell.Intellect().Hint(protocol.IntellectAreaKanban)
		case stage.ViewHexMap:
			return shell.Intellect().Hint(protocol.IntellectAreaHexMap)
		}
		return protocol.IntellectDirective{}, false
	}
	ui.Show(func() bool {
		_, ok := hint()
		return ok
	}, func() {
		m.intellectHintLine("Stage hint", hint, s.Top(52), s.Left(16))
	})
}

// intellectUsageHintView draws the ambient hint of the usage panel above the
// drawer bar, without changing the height of the drawer.
func (m *Model) intellectUsageHintView() {
	hint := func() (protocol.IntellectDirective, bool) {
		return m.read().Intellect().Hint(protocol.IntellectAreaUsage)
	}
	ui.Show(func() bool {
		_, ok := hint()
		return ok
	}, func() {
		m.intellectHintLine("Usage hint", hint, s.Bottom(34), s.Left(8))
	})
}

// intellectHintLine draws one hint line anchored by the position attrs the
// caller hands over.
func (m *Model) intellectHintLine(label string, hint func() (protocol.IntellectDirective, bool), position ...s.Attr) {
	attrs := []s.Attr{
		s.Position(s.Absolute), s.MaxWidth(s.Percent(80)), s.Height(24),
		s.Padding(0, 8), s.Radius(7),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	}
	ui.Row().Label(label).Style(append(attrs, position...)...).Children(func() {
		ui.Text(func() string {
			d, _ := hint()
			return d.Reason
		}).Style(m.metaText(), s.MaxLines(1), s.Shrink(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
	})
}

// deckTabHintDot reports whether one deck tab carries the tier 0 hint dot: the
// tab whose surface the finding addresses, or, for a finding the deck has no
// surface for, the active tab, so the deck never loses the marker.
func (m *Model) deckTabHintDot(tab deck.Tab, active bool) bool {
	hint, ok := m.read().Intellect().Hint(protocol.IntellectAreaDeck)
	if !ok {
		return false
	}
	surface, mapped := intellectDeckSurface(hint.Action)
	if mapped {
		return tab.SurfaceID == surface
	}
	return active
}

// watchIntellectTextInput reports every change of a text input draft to the
// controller, so the window stays quiet while the user types in one. The first
// callback of a subscription is the watcher telling it the value the field was
// built with, which is not typing: a prefilled address or a restored draft must
// not cool the window down before the user did anything.
func (m *Model) watchIntellectTextInput(draft *ui.Signal[string]) {
	armed := false
	ui.Watch(draft.Get, func(text, previous string) {
		if !armed {
			armed = true
			return
		}
		if text == previous {
			return
		}
		m.noteIntellectInput(intellect.FocusTextInput)
	})
}

// noteIntellectFocus reports that the user landed in one of the deck surfaces
// that guard the window. The editor and the terminal take the keyboard without
// a text input of their own, so opening them is the gesture the controller
// hears.
func (m *Model) noteIntellectFocus(tab deck.TabID) {
	switch tab {
	case deck.TabEditor:
		m.noteIntellectInput(intellect.FocusEditor)
	case deck.TabTerminal:
		m.noteIntellectInput(intellect.FocusTerminal)
	}
}

// hexLensData projects the per-work data the window already holds into the data
// the hex map lens reads. The risk level of a tile is the risk level of its
// work item, as the board holds it in both the demo and the live workspace.
//
// Two projections stay deliberately empty, because the desktop holds nothing
// that maps onto a tile:
//
//   - The protocol work item carries no dependency field, so the critical path
//     lens has no edge to walk and falls back to what the tile itself proves:
//     a blocked tile reports blocked, and any other tile reports no data.
//   - Usage is attributed to a session and a model, not to a work item, so no
//     tile has a token count. The token cost lens shows the explicit no data
//     state instead of a number nothing measured.
func (m *Model) hexLensData() stage.LensData {
	items := m.shell.Stage().Kanban().Items()
	data := stage.LensData{
		Risk: make(map[string]protocol.RiskLevel, len(items)),
		Done: make(map[string]bool, len(items)),
	}
	for _, item := range items {
		if risk := protocol.RiskLevel(item.Risk); risk.IsValid() {
			data.Risk[item.ID] = risk
		}
		if item.Status == protocol.WorkStatusDone {
			data.Done[item.ID] = true
		}
	}
	return data
}

// syncHexLensData hands the hex map the per-work data the window holds. It runs
// once per shell revision, so painting a frame never rebuilds the map.
func (m *Model) syncHexLensData() {
	rev := m.rev.Peek()
	if m.hexLensSet && m.hexLensRev == rev {
		return
	}
	m.hexLensRev, m.hexLensSet = rev, true
	m.shell.Stage().HexMap().SetLensData(m.hexLensData())
}

// hexLensPillsView draws the four projection lenses of the hex map. The user
// switches them and only the user: an Intellect finding never changes the lens
// nor the view the user picked.
func (m *Model) hexLensPillsView() {
	ui.Show(func() bool {
		return m.read().Stage().View() == stage.ViewHexMap
	}, func() {
		ui.Row().Label("Hex map lens").Style(
			s.Position(s.Absolute), s.Right(12), s.Top(42), s.Gap(6),
		).Children(func() {
			ui.Dynamic(func() {
				hexMap := m.read().Stage().HexMap()
				for _, lens := range stage.LensValues() {
					lens := lens
					m.pill(lens.Label(), func() bool { return hexMap.Lens() == lens }, func() {
						m.act(func() error { return hexMap.SetLens(lens) })
					}).Label("Hex map lens " + lens.Label())
				}
			})
		})
	})
}

// deckHintDot draws the tier 0 hint dot of one deck tab.
func (m *Model) deckHintDot() ui.Element {
	return ui.Box().Label("Deck hint").Style(
		s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
		s.Background(func() s.Color { return m.pal.Get().Honey }),
	)
}
