package studio

import (
	"maps"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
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
//
// The controller proposes a follow and the window reports back whether it
// moved anything: only an applied follow is confirmed, so a finding the
// desktop has no surface for keeps its strip and spends none of the follow
// interval.
func (m *Model) evaluateIntellect() {
	ctrl := m.shell.Intellect()
	ctrl.SetPinned(m.deckTabPinned())
	if follow, due := ctrl.Evaluate(); due && m.intellectFollowAllowed(follow) {
		if m.applyIntellectFollow(follow) {
			ctrl.ConfirmFollow(follow.Directive.DedupeKey)
		}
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

// intellectFollowAllowed reports whether an automatic follow may reach the area
// the finding addresses at all. The deck holds the editor and the terminal,
// the two surfaces the user works in without a text input of their own: while
// one of them is the tab the deck shows, an automatic follow refuses to take it
// away, exactly as it refuses to leave a pinned tab. The suggestion strip still
// explains the finding, and the user may open it herself.
func (m *Model) intellectFollowAllowed(follow intellect.Follow) bool {
	if follow.Area != protocol.IntellectAreaDeck {
		return true
	}
	return !m.deckFocusGuarded()
}

// deckFocusGuarded reports whether the deck shows a surface that owns the
// keyboard: the editor or the terminal.
func (m *Model) deckFocusGuarded() bool {
	switch m.shell.Deck().Active() {
	case deck.TabEditor, deck.TabTerminal:
		return true
	default:
		return false
	}
}

// applyIntellectFollow brings the area the finding addresses into view. The
// controller has already refused the follow while a guarded surface had focus,
// while a surface was pinned, or while the follow interval had not run out, so
// this is the only place an Intellect finding is allowed to move a pane. It
// returns whether the window moved.
func (m *Model) applyIntellectFollow(follow intellect.Follow) bool {
	switch follow.Area {
	case protocol.IntellectAreaDeck:
		surface, ok := intellectDeckSurface(follow.Directive.Action)
		if !ok {
			// An action the desktop has no surface for, such as the failing
			// verify output, is not invented here: the follow is refused and
			// the finding keeps its one-line strip.
			return false
		}
		if _, err := m.shell.Deck().OpenSurface(surface); err != nil {
			return false
		}
		return true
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
		if _, err := m.shell.ToggleUsage(); err != nil {
			return false
		}
		return true
	case protocol.IntellectAreaNotifications:
		// The decision cards the finding points at live in the notification
		// drawer, so the follow opens it. A drawer the user already opened is
		// left exactly where it is.
		if m.shell.Notifications().IsOpen() {
			return false
		}
		m.shell.OpenNotifications()
		return true
	}
	return false
}

// showStageView switches the stage to view, and reports false when it already
// shows it.
func (m *Model) showStageView(view stage.View) bool {
	if m.shell.Stage().View() == view {
		return false
	}
	return m.shell.SetStageView(view) == nil
}

// intellectDeckSurface maps the deck action the daemon published onto the deck
// surface the follow opens. An action the desktop has no surface for is not
// invented here: the finding still shows its reason and the user decides. The
// daemon names two deck actions, and only one of them has a pane of its own:
//
//   - deck.open_review_diff opens the diff surface of the deck.
//   - deck.open_verify_output has no verify output pane: what verify proved is
//     shown per work item on the board and in the Inspector, so the follow is
//     refused and the finding keeps its suggestion strip.
func intellectDeckSurface(action string) (string, bool) {
	switch action {
	case "deck.open_review_diff":
		return deck.SurfaceIDDiff, true
	default:
		return "", false
	}
}

// intellectHasSurface reports whether the desktop has a surface the finding can
// open. A finding without one keeps its reason and its Ignore and Silence
// actions, but offers no Open button that would do nothing when pressed.
func intellectHasSurface(d protocol.IntellectDirective) bool {
	switch d.TargetArea {
	case protocol.IntellectAreaDeck:
		_, ok := intellectDeckSurface(d.Action)
		return ok
	case protocol.IntellectAreaKanban, protocol.IntellectAreaHexMap,
		protocol.IntellectAreaUsage, protocol.IntellectAreaNotifications:
		return true
	}
	return false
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
// armed earlier stays, since it fires first and arms the next one itself, and a
// deadline of zero means nothing is scheduled any more: the wake-up that was
// waiting for something else is dropped instead of firing for nothing.
func (m *Model) armIntellectWakeup(deadline time.Time) {
	if m.ctx == nil {
		// An unmounted window has no loop to wake.
		return
	}
	if deadline.IsZero() {
		m.disarmIntellectWakeup()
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

// disarmIntellectWakeup cancels the wake-up that is waiting, if any.
func (m *Model) disarmIntellectWakeup() {
	if m.intellectCancel != nil {
		m.intellectCancel()
	}
	m.intellectCancel = nil
	m.intellectWakeAt = time.Time{}
}

// intellectStageButtons draws the two switches of the Intellect: whether the
// window follows what the agents do, and whether it shows hints at all.
func (m *Model) intellectStageButtons() {
	ui.Dynamic(func() {
		c := m.read().Intellect()
		wide := m.shell.Layout().StageWidth >= 600
		action := func(icon, label, text string, on bool, click func()) {
			b := asButton(ui.Row()).Label(label).Tooltip(text).Checked(on).Style(s.Height(32), s.MinWidth(30), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true)).OnClick(click)
			m.hoverFill(b, cornerControl)
			b.Children(func() {
				if wide {
					m.statusDot(map[bool]string{true: "statusSuccess", false: "textMuted"}[on])
					ui.Text(text).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
				} else {
					m.iconView(icon, 17, "textSecondary")
				}
			})
		}
		action("follow", "Auto-follow toggle", "Auto-follow", c.AutoFollow(), m.toggleIntellectAutoFollow)
		if c.Muted() {
			action("hints-off", "Unmute Intellect", "Hints off", false, m.toggleIntellectMute)
		} else {
			action("hints", "Mute Intellect", "Hints", true, m.toggleIntellectMute)
		}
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
		if m.read().Stage().View() == stage.ViewConversation && m.runPanelDigest() != "" {
			// The run panel asks for a decision in the same place, and that
			// decision comes before a hint.
			return false
		}
		_, ok := suggestion()
		return ok
	}, func() {
		ui.Column().Label("Intellect suggestion").Style(
			s.Position(s.Absolute), s.Left(16), s.Width(320), s.MaxWidth(s.Percent(72)),
			s.Padding(10, 12), s.Radius(cornerPanel), s.Gap(8),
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
			}).Style(m.uiText(12, s.SingleLine(false)), s.MaxLines(2), s.TextColor(m.tok("textPrimary")))
			ui.Row().Style(s.Gap(6)).Children(func() {
				ui.Show(func() bool {
					d, ok := suggestion()
					return ok && intellectHasSurface(d)
				}, func() {
					m.textButton("Open", func() bool { return false }, m.openIntellectSuggestions).Label("Open the suggested surface")
				})
				m.textButton("Ignore", func() bool { return false }, m.dismissIntellectSuggestion).Label("Ignore the suggestion")
				m.textButton("Silence", func() bool { return false }, m.toggleIntellectMute).Label("Silence every Intellect finding")
			})
		})
	})
}

// intellectStageHintView draws the ambient tier 0 hint of the view the stage
// shows, in the room the stage header has left. A hint is a quiet marker: one
// line, no action, no interruption, and nothing about it moves or covers the
// view the user picked.
func (m *Model) intellectStageHintView() {
	ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
		ui.Show(func() bool {
			return m.stageHintText() != ""
		}, func() {
			ui.Row().Label("Stage hint").Style(s.MinWidth(0), s.Shrink(1)).Children(func() {
				ui.Text(m.stageHintText).Style(
					m.metaText(), s.MinWidth(0), s.Shrink(1), s.TextColor(m.tok("textMuted")),
				).TooltipTruncated()
			})
		})
	})
}

// stageHintText is the one line the stage header has room for: the Intellect
// hint of the view the stage shows, and, while the hex map projects a data
// lens, the summary of what that lens really knows. A finding always wins over
// the summary, so the hint never hides what the rule saw.
func (m *Model) stageHintText() string {
	if d, ok := m.stageIntellectHint(); ok {
		return d.Reason
	}
	if m.read().Stage().View() == stage.ViewHexMap {
		return m.hexLensHint()
	}
	return ""
}

// stageIntellectHint is the ambient tier 0 hint of the view the stage shows.
func (m *Model) stageIntellectHint() (protocol.IntellectDirective, bool) {
	shell := m.read()
	switch shell.Stage().View() {
	case stage.ViewKanban:
		return shell.Intellect().Hint(protocol.IntellectAreaKanban)
	case stage.ViewHexMap:
		return shell.Intellect().Hint(protocol.IntellectAreaHexMap)
	}
	return protocol.IntellectDirective{}, false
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
		m.intellectHintLine("Usage hint", hint, s.Bottom(app.UsageHandleHeight-8), s.Left(8))
	})
}

// intellectHintLine draws one hint line anchored by the position attrs the
// caller hands over.
func (m *Model) intellectHintLine(label string, hint func() (protocol.IntellectDirective, bool), position ...s.Attr) {
	attrs := []s.Attr{
		s.Position(s.Absolute), s.MaxWidth(s.Percent(80)), s.Height(20), s.Align(s.Center),
		s.Padding(0, 6), s.Radius(4), s.Background(m.tok("bgSurface")),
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
// controller, so the window stays quiet while the user types in one.
func (m *Model) watchIntellectTextInput(draft *ui.Signal[string]) {
	m.watchIntellectFieldInput(draft, intellect.FocusTextInput)
}

// watchIntellectFieldInput reports the typing in one field as the kind of
// guarded surface the field belongs to.
//
// Two callbacks are not typing and leave the guards alone: the first one of a
// subscription, which is the watcher telling it the value the field was built
// with, so a prefilled address or a restored draft does not cool the window
// down before the user did anything, and the one that empties the field, which
// is the window clearing it after a submit.
func (m *Model) watchIntellectFieldInput(draft *ui.Signal[string], kind intellect.FocusKind) {
	armed := false
	ui.Watch(draft.Get, func(text, previous string) {
		if !armed {
			armed = true
			return
		}
		if text == previous || text == "" {
			return
		}
		m.noteIntellectInput(kind)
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
	default:
		// Leaving the editor or the terminal lifts the guard that held a deck
		// follow back, so the window evaluates again at once.
		m.evaluateIntellect()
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
// once per shell revision, so painting a frame never rebuilds the map, and it
// hands the map nothing when the projection did not change: a revision the work
// items stay the same on leaves the tiles as they are.
func (m *Model) syncHexLensData() {
	rev := m.rev.Peek()
	if m.hexLensSet && m.hexLensRev == rev {
		return
	}
	m.hexLensRev, m.hexLensSet = rev, true
	hexMap := m.shell.Stage().HexMap()
	data := m.hexLensData()
	if lensDataEqual(hexMap.LensData(), data) {
		return
	}
	hexMap.SetLensData(data)
}

// lensDataEqual reports whether two projections hold the same per-work data.
func lensDataEqual(a, b stage.LensData) bool {
	return maps.Equal(a.Risk, b.Risk) && maps.Equal(a.Done, b.Done) &&
		maps.EqualFunc(a.DependsOn, b.DependsOn, slices.Equal) && maps.Equal(a.Tokens, b.Tokens)
}

// hexLensHint reports coverage as well as the measured value. Missing usage
// must never count as zero, and a blocked tile alone proves no dependency.
func (m *Model) hexLensHint() string {
	hm := m.read().Stage().HexMap()
	if hm.Lens() == stage.LensStatus {
		return ""
	}
	return m.lensSummary(hm.Lens(), hm.Snapshot().Tiles, hm.LensData())
}

func (m *Model) lensSummary(lens stage.Lens, tiles []protocol.HexTile, data stage.LensData) string {
	if len(tiles) == 0 {
		return m.t("No tasks")
	}
	var known, high, blocked int
	var tokens int64
	for _, tile := range tiles {
		switch lens {
		case stage.LensRisk:
			if risk := data.Risk[tile.WorkID]; risk.IsValid() {
				known++
				if risk == protocol.RiskHigh {
					high++
				}
			}
		case stage.LensTokenCost:
			if value, ok := data.Tokens[tile.WorkID]; ok {
				known++
				tokens += value
			}
		case stage.LensCriticalPath:
			if tile.State == protocol.HexTileBlocked {
				blocked++
			}
			if _, ok := data.DependsOn[tile.WorkID]; ok {
				known++
			}
		}
	}
	switch lens {
	case stage.LensRisk:
		if known == 0 {
			return m.t("No risk ratings")
		}
		return m.tf("%d high risk · %d/%d rated", high, known, len(tiles))
	case stage.LensTokenCost:
		if known == 0 {
			return m.t("No per-task usage")
		}
		return m.tf("%d tokens · %d/%d tasks", tokens, known, len(tiles))
	case stage.LensCriticalPath:
		if known == 0 {
			return m.tf("%d blocked · no dependency data", blocked)
		}
		return m.tf("%d blocked · %d/%d mapped", blocked, known, len(tiles))
	}
	return ""
}

// hexLensTabs draws the four projection lenses of the hex map as an icon-first
// Jelly pill switcher so every lens remains legible and never clips text even
// when the stage narrows.
func (m *Model) hexLensTabs() {
	hexMap := m.read().Stage().HexMap()
	tabRow().Label("Hex map lens").Style(
		s.Height(32), s.Padding(3), s.Gap(3), s.Align(s.Center), s.Radius(cornerPill),
		s.Shrink(1), s.MinWidth(0),
		m.jellyPillTrack(),
	).Children(func() {
		for _, lens := range stage.LensValues() {
			l := lens
			active := func() bool { return hexMap.Lens() == l }
			tip := func() string {
				if active() {
					if hint := m.hexLensHint(); hint != "" {
						return hint
					}
				}
				return m.t(l.Label())
			}
			el := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label("Hex map lens "+l.Label()).Tooltip(tip).Style(
				s.Height(26), s.Padding(0, 10), s.Gap(6), s.Radius(cornerPill),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Background(func() s.Color {
					if !active() {
						return s.Transparent
					}
					pal := m.pal.Get()
					if pal.Dark {
						return pal.Elevated
					}
					return pal.Canvas
				}),
				jellyButtonMotion(),
			).OnClick(func() {
				m.act(func() error { return hexMap.SetLens(l) })
			})
			m.hoverFill(el, 13)
			el.Children(func() {
				m.iconView(hexLensIcon(l), 16, "textPrimary")
				if active() {
					ui.Text(m.t(l.Label())).Style(
						m.uiText(11, s.FontWeight(s.Semibold), s.SingleLine(true)),
						s.TextColor(m.tok("textPrimary")),
					)
				}
			})
		}
	})
}

// hintDot draws one tier 0 hint dot in the honey accent, the quietest mark the
// Intellect UI has: no text, no action, nothing moves.
func (m *Model) hintDot(label string) ui.Element {
	return ui.Box().Label(label).Style(
		s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
		s.Background(m.tok(string(stage.TokenHoney))),
	)
}

// deckHintDot draws the tier 0 hint dot of one deck tab.
func (m *Model) deckHintDot() ui.Element { return m.hintDot("Deck hint") }

// notificationsHintDot reports whether the notification entrance carries the
// tier 0 hint dot: the bell of the rail is the way into the notification
// drawer, so a finding the daemon addressed at the notifications area marks it
// there without opening anything.
func (m *Model) notificationsHintDot() bool {
	_, ok := m.read().Intellect().Hint(protocol.IntellectAreaNotifications)
	return ok
}
