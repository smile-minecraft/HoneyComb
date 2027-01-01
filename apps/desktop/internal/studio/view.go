package studio

import (
	"bytes"
	"fmt"
	"math"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// fillBox stretches an element across its parent. Text styles are built per
// model in typography.go, so they follow the three font roles the appearance
// settings hold.
var fillBox = s.Of(s.Width(s.Fill), s.Height(s.Fill))

// View is the Studio window content. The title bar and the rail are the frame of
// the window; the sidebar, the stage and the deck sit in it as one sheet. The
// status card at the bottom left spans the rail and the sidebar, and the
// notification drawer, the settings panel and the command palette open above
// everything.
func (m *Model) View() {
	c := ui.Current()
	m.post = c.Post
	m.ctx = c
	// A directive that landed before the window mounted may have armed
	// nothing yet, so the first frame arms the wake-up the controller waits
	// for: the debounce of a finding already in, its expiry, or the follow
	// interval it still has to run out.
	m.armIntellectWakeup(m.shell.Intellect().NextDeadline())
	m.startLive(c)
	if m.daemon.keepStarting {
		m.daemon.keepStarting = false
		c.Post(m.startDaemon)
	}
	ui.Watch(m.pal.Get, func(p, _ *Palette) {
		if p == nil {
			return
		}
		c.SetTheme(p.UITheme())
		if m.onAppearance != nil {
			m.onAppearance(p.Dark)
		}
	})
	ui.Watch(func() float32 {
		m.rev.Get()
		return float32(m.shell.Zoom())
	}, func(zoom, _ float32) { c.SetZoom(zoom) })
	size := c.Size()
	var window ui.Size
	ui.Watch(size.Get, func(sz, _ ui.Size) {
		if sz.Width <= 0 || sz.Height <= 0 {
			return
		}
		// The content measures itself zoomed; the shell keeps the size of the
		// window. A new zoom changes the first alone, and what is worked back
		// from it is the same window give or take a rounding: taking that for a
		// new size would set another zoom, which would come back here for good.
		zoom := c.Zoom()
		now := ui.Size{Width: sz.Width * zoom, Height: sz.Height * zoom}
		if sameLength(now.Width, window.Width) && sameLength(now.Height, window.Height) {
			return
		}
		window = now
		m.act(func() error { return m.shell.ResizeWindow(float64(now.Width), float64(now.Height)) })
	})
	m.shortcuts()
	ui.Box().Style(fillBox, s.Background(m.tok("bgRail")), s.TextColor(m.tok("textPrimary"))).Children(func() {
		ui.Row().Style(fillBox, s.Align(s.Stretch)).Children(func() {
			m.railView()
			ui.Row().Style(
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
				s.Radius(0), s.Background(m.tok("bgSidebar")),
			).Children(func() {
				m.sidebarView()
				m.stageView()
				m.deckView()
				m.sidebarDividerView()
				m.deckDividerView()
			})
		})
		m.statusCardView()
		m.notificationsView()
		m.usageModalView()
		m.settingsView()
		m.onboardingView()
		m.sessionDialogsView()
		ui.Show(func() bool { return m.openedImage.Get() != "" }, m.imageLightboxView)
	})
	m.paletteView()
}

// sameLength reports whether two sides of the window differ by a rounding
// alone. A dense screen has half lengths, so a real change is at least that.
func sameLength(a, b float32) bool { return math.Abs(float64(a-b)) < 0.25 }

// shortcuts routes the window chords through the shell's keyboard matrix.
func (m *Model) shortcuts() {
	chord := func(mods ui.Modifiers, key ui.Key, name string, appMods app.Modifiers) {
		ui.Shortcut(mods, key, func() { m.handleKey(app.KeyEvent{Key: name, Modifiers: appMods}) })
	}
	chord(ui.Cmd, ui.KeyK, "k", app.ModCmd)
	chord(ui.Cmd, ui.KeyB, "b", app.ModCmd)
	chord(ui.Cmd, ui.KeyJ, "j", app.ModCmd)
	chord(ui.Cmd, ui.KeyComma, ",", app.ModCmd)
	chord(ui.Cmd|ui.Shift, ui.KeyN, "n", app.ModCmd|app.ModShift)
	chord(ui.Cmd|ui.Alt, ui.KeyBracketRight, "]", app.ModCmd|app.ModAlt)
	chord(ui.Cmd|ui.Alt, ui.KeyBracketLeft, "[", app.ModCmd|app.ModAlt)
	// Stage view switching with a command modifier works from any focus,
	// including inside text inputs such as the conversation composer.
	chord(ui.Cmd, ui.Key1, "1", app.ModCmd)
	chord(ui.Cmd, ui.Key2, "2", app.ModCmd)
	chord(ui.Cmd, ui.Key3, "3", app.ModCmd)
	ui.Shortcut(ui.Cmd, ui.Key4, func() { m.openUsagePage() })
	// Interface zoom and the setup wizard: Cmd += zooms in, Cmd - zooms out,
	// Cmd 0 resets the zoom and Cmd Shift O reopens the wizard.
	chord(ui.Cmd, ui.KeyEqual, "=", app.ModCmd)
	chord(ui.Cmd|ui.Shift, ui.KeyEqual, "+", app.ModCmd)
	chord(ui.Cmd, ui.KeyMinus, "-", app.ModCmd)
	chord(ui.Cmd, ui.Key0, "0", app.ModCmd)
	chord(ui.Cmd|ui.Shift, ui.KeyO, "o", app.ModCmd|app.ModShift)
	// Cmd+W puts away what the window has open in front of the work instead
	// of closing the window itself.
	ui.Shortcut(ui.Cmd, ui.KeyW, m.closeWindowScope)
}

// handleKey sends one key through app.Shell.HandleKey and opens the palette
// overlay when the shell opened its palette.
func (m *Model) handleKey(event app.KeyEvent) {
	if event.Key == "1" || event.Key == "2" || event.Key == "3" || event.Key == "escape" {
		m.closeUsagePage()
	}
	m.act(func() error {
		_, err := m.shell.HandleKey(event)
		return err
	})
	m.syncPaletteOpen()
}

// closeWindowScope answers Cmd+W: the window closes what is open in front of
// the work instead of the whole application. An overlay that floats over the
// window goes first, then the ephemeral tab the deck opened for an agent
// surface, and the deck panel itself last.
func (m *Model) closeWindowScope() {
	if m.closeTopmostOverlay() {
		return
	}
	if m.closeEphemeralDeckTab() {
		return
	}
	if !m.shell.DeckHidden() {
		m.act(func() error {
			_, err := m.shell.ToggleDeck()
			return err
		})
	}
}

// closeTopmostOverlay closes the overlay that sits above everything else and
// reports whether there was one. The command palette leads the order, then the
// image lightbox, the settings panel and the notification center that float on
// the window, and the native overlays of the stage last. The palette is a modal
// dialog that owns the keyboard while it is open, so Escape dismisses it there;
// the branch keeps the palette first wherever the chord reaches the window.
func (m *Model) closeTopmostOverlay() bool {
	switch {
	case m.shell.Palette().IsOpen():
		m.act(func() error {
			m.shell.Palette().Close()
			return nil
		})
		m.syncPaletteOpen()
	case m.openedImage.Peek() != "":
		m.closeOpenedImage()
	case m.shell.SettingsOpen():
		m.act(func() error {
			m.shell.CloseSettings()
			return nil
		})
	case m.usagePageOpen.Peek():
		m.closeUsagePage()
	case m.shell.Notifications().IsOpen():
		m.act(func() error {
			m.shell.Notifications().Close()
			return nil
		})
	case m.closeStageOverlay():
	default:
		return false
	}
	return true
}

// closeEphemeralDeckTab closes the ephemeral deck tab Cmd+W reaches and reports
// whether the deck held one: the tab in front of the user, or the newest one
// of the strip while another tab is active. Cmd+W is the close the user asked
// for, so it is the confirmed one, which lifts the pin the user set on a
// surface before dropping its tab.
func (m *Model) closeEphemeralDeckTab() bool {
	artifactID := m.ephemeralTabToClose()
	if artifactID == "" {
		return false
	}
	m.closeEphemeralSurface(artifactID, true)
	return true
}

// ephemeralTabToClose answers the artifact of the ephemeral tab Cmd+W closes,
// or "" while the deck holds none. Tabs that are not ephemeral are never
// closed this way: they come from the shell and the plugin registry, and the
// deck keeps their view instead of retiring it.
func (m *Model) ephemeralTabToClose() string {
	d := m.shell.Deck()
	if active, ok := d.Tab(d.Active()); ok && active.Ephemeral && active.ArtifactID != "" {
		return active.ArtifactID
	}
	opened := d.EphemeralSurfaces()
	if len(opened) == 0 {
		return ""
	}
	return opened[len(opened)-1].Artifact.ID
}

// tok binds a colour to a palette token: the attribute follows theme switches.
func (m *Model) tok(name string) func() s.Color {
	return func() s.Color { return m.pal.Get().Token(name) }
}

// asButton makes an element of ours a button: Tab reaches it, Enter and Space
// press it, and assistive technology calls it one.
func asButton(el ui.Element) ui.Element { return el.Focusable().Role(ui.RoleButton) }

// asChoice makes an element one choice of several, of which one is taken.
func asChoice(el ui.Element, taken bool) ui.Element {
	return el.Focusable().Role(ui.RoleRadio).Checked(taken)
}

// asSwitch makes a button one that turns something on and off. Assistive
// technology reads its name, that it is a switch, and which way it is set; the
// name says what it switches and never which way.
func asSwitch(el ui.Element, on func() bool) ui.Element {
	return el.Role(ui.RoleSwitch).Checked(on)
}

// captioned groups what build draws under a name for assistive technology. A
// text says itself: a label of its own would be read in its place.
func captioned(label string, build func()) ui.Element {
	return ui.Column().Label(label).Children(build)
}

// insetRing draws the focus ring inside of an element that reaches to the edges
// of what clips it.
func insetRing(el ui.Element) { el.FocusRingOffset(-2) }

// hoverFill paints the palette hover wash over an element under the pointer. One
// with square corners goes from edge to edge.
func (m *Model) hoverFill(el ui.Element, radius float32) ui.Element {
	if radius == 0 {
		insetRing(el)
	}
	return el.Draw(func(p *ui.Painter, r ui.Rect) {
		if p.Pressed() {
			p.Fill(r, m.pal.Peek().Active, radius)
		} else if p.Hovered() {
			p.Fill(r, m.pal.Peek().Hover, radius)
		}
	})
}

// iconCache holds the parsed line icons, keyed by the controllers' icon keys.
var iconCache sync.Map

// iconSVG resolves an icon key to its parsed SVG, or nil when the key has no
// asset.
func iconSVG(key string) *ui.SVG {
	return themedIcon(key, "")
}

func themedIcon(key string, ink string) *ui.SVG {
	if key == "" {
		return nil
	}
	cacheKey := struct {
		key string
		ink string
	}{key, ink}
	if cached, ok := iconCache.Load(cacheKey); ok {
		svg, _ := cached.(*ui.SVG)
		return svg
	}
	var svg *ui.SVG
	if data, err := app.ResolveIconSVG(key); err == nil {
		if ink != "" {
			data = bytes.ReplaceAll(data, []byte(`stroke="white"`), []byte(`stroke="`+ink+`"`))
		}
		if parsed, err := ui.ParseSVG(data); err == nil {
			svg = parsed
		}
	}
	iconCache.Store(cacheKey, svg)
	return svg
}

// Only monochrome controls change ink when the theme changes.
func (m *Model) iconView(key string, size float32, _ string) {
	m.drawIcon(key, size, s.NoShrink(true))
}

func (m *Model) drawIcon(key string, size float32, style s.Attr) {
	switch key {
	case "plus", "minus", "multiply", "divide", "arrow-left", "arrow-right", "reload", "external-link", "chevron-down", "chevron-up", "chevron-right":
		ui.DynamicOn(func() string {
			pal := m.pal.Get()
			if pal.Dark {
				return ""
			}
			c := pal.Text
			return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
		}, func(ink string) {
			if svg := themedIcon(key, ink); svg != nil {
				ui.Image(svg).Style(s.Width(size), s.Height(size), style)
			}
		})
	default:
		if svg := iconSVG(key); svg != nil {
			ui.Image(svg).Style(s.Width(size), s.Height(size), style)
		}
	}
}

// badgeView draws a cooled tint-and-shade counter badge, or a dot for a badge
// without a count. Keeping unread notifications subdued preserves full solid
// red strictly for urgent errors or blocked nodes.
func (m *Model) badgeView(label string, dot bool, bg, fg string) ui.Element {
	if dot {
		return ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(m.tok(bg)))
	}
	isAlert := bg == "signalRed"
	pill := ui.Row().Style(
		s.MinWidth(18), s.Height(18), s.Radius(9), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color {
			pal := m.pal.Get()
			if isAlert {
				if pal.Dark {
					return pal.Danger.Alpha(0.16).Over(pal.Sidebar)
				}
				return pal.Danger.Alpha(0.12).Over(pal.Sidebar)
			}
			return pal.Surface
		}),
		s.BorderWidth(1), s.BorderColor(func() s.Color {
			pal := m.pal.Get()
			if isAlert {
				return pal.Danger.Alpha(0.28)
			}
			return pal.Border
		}),
	)
	if len(label) <= 1 {
		pill.Style(s.Width(18))
	} else {
		pill.Style(s.Padding(0, 5))
	}
	return pill.Children(func() {
		ui.Text(label).Style(m.uiText(10, s.FontFeatures("tnum")), s.FontWeight(s.Semibold), s.NoWrap(true), s.TextColor(func() s.Color {
			pal := m.pal.Get()
			if isAlert {
				if pal.Dark {
					return pal.Danger.Mix(pal.Text, 0.38)
				}
				return pal.Danger.Mix(pal.Text, 0.16)
			}
			return pal.TextSecondary
		}))
	})
}

// railBadgeView draws a cooled counter badge composited over the rail surface
// so overlapping an icon corner never bleeds through.
func (m *Model) railBadgeView(label string, dot bool, bg, fg string) ui.Element {
	if dot {
		return ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(m.tok(bg)))
	}
	isAlert := bg == "signalRed"
	pill := ui.Row().Style(
		s.MinWidth(18), s.Height(18), s.Radius(9), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color {
			pal := m.pal.Get()
			if isAlert {
				if pal.Dark {
					return pal.Danger.Alpha(0.22).Over(pal.Rail)
				}
				return pal.Danger.Alpha(0.16).Over(pal.Rail)
			}
			return pal.Elevated
		}),
		s.BorderWidth(1.5), s.BorderColor(m.tok("bgRail")),
	)
	if len(label) <= 1 {
		pill.Style(s.Width(18))
	} else {
		pill.Style(s.Padding(0, 4))
	}
	return pill.Children(func() {
		ui.Text(label).Style(m.uiText(10, s.FontFeatures("tnum")), s.FontWeight(s.Semibold), s.NoWrap(true), s.TextColor(func() s.Color {
			pal := m.pal.Get()
			if isAlert {
				if pal.Dark {
					return pal.Danger.Mix(pal.Text, 0.42)
				}
				return pal.Danger.Mix(pal.Text, 0.18)
			}
			return pal.TextSecondary
		}))
	})
}

// iconButton draws a circular Jelly disc button with a full-colour icon. Its
// label names it in a tooltip and to assistive technology.
func (m *Model) iconButton(icon, label string, active func() bool, onClick func()) ui.Element {
	discRadius := float32(iconButtonSize) / 2
	el := asButton(ui.Row()).Label(label).Tooltip(label).Style(
		s.Width(iconButtonSize), s.Height(iconButtonSize), s.NoShrink(true), s.Radius(discRadius),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			pal := m.pal.Get()
			if active() {
				return pal.Honey.Alpha(0.22).Over(pal.Elevated)
			}
			return pal.Text.Alpha(0.045)
		}),
		jellyDiscMotion(),
	).OnClick(onClick)
	m.hoverFill(el, discRadius)
	el.Children(func() {
		m.drawIcon(icon, 18, s.Of(s.NoShrink(true), s.Opacity(func() float32 {
			if active() {
				return 1
			}
			return 0.92
		})))
	})
	return el
}

// chipFill is the ground of a small label. The colour of a label is in its
// ground alone: a coloured word on its own tint does not read on a light theme.
func (m *Model) chipFill(token string) func() s.Color {
	return func() s.Color { return m.pal.Get().Token(token).Alpha(0.16) }
}

// segmentTab draws one raised pill choice inside a segmented control track.
func (m *Model) segmentTab(label string, active func() bool, onClick func()) ui.Element {
	el := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label(label).Style(
		s.Height(26), s.Padding(0, 11), s.Radius(cornerPill), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip),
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
	).OnClick(onClick)
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if active() {
			return
		}
		if p.Pressed() {
			p.Fill(r, m.pal.Peek().Active, 13)
		} else if p.Hovered() {
			p.Fill(r, m.pal.Peek().Hover, 13)
		}
	})
	el.Children(func() {
		ui.Text(label).Style(
			m.uiText(11, s.SingleLine(true), s.MinWidth(0), s.Shrink(1)),
			s.FontWeight(func() s.Weight {
				if active() {
					return s.Semibold
				}
				return s.Medium
			}),
			s.TextColor(func() s.Color {
				if active() {
					return m.pal.Get().Text
				}
				return m.pal.Get().TextSecondary
			}),
		)
	})
	return el
}

// tabRow is a row of tabs. Tab stops at the open one, and the arrow keys move
// among them.
func tabRow() ui.Element { return ui.Row().Role(ui.RoleTabList).FocusGroup(ui.Horizontal) }

// tab draws one choice of a row of choices as a soft Jelly pill tab.
func (m *Model) tab(label string, active func() bool, onClick func()) ui.Element {
	el := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label(label).Style(
		s.Height(tabHeight), s.Padding(0, 12), s.Radius(cornerPill), s.NoShrink(true), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if active() {
				pal := m.pal.Get()
				return pal.Honey.Alpha(0.16).Over(pal.Surface)
			}
			return s.Transparent
		}),
		jellyButtonMotion(),
	).OnClick(onClick)
	m.hoverFill(el, 16)
	el.Children(func() {
		ui.Text(label).Style(m.uiText(12, s.SingleLine(true)), s.FontWeight(func() s.Weight {
			if active() {
				return s.Semibold
			}
			return s.Medium
		}), s.TextColor(func() s.Color {
			if active() {
				return m.pal.Get().Text
			}
			return m.pal.Get().TextSecondary
		}))
	})
	return el
}

// tabMark draws a soft rounded pill wash behind an open or hovered tab.
func (m *Model) tabMark(el ui.Element, active func() bool) {
	insetRing(el)
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		pill := ui.Rect{X: r.X + 1, Y: r.Y + 5, W: max(0, r.W-2), H: max(0, r.H-10)}
		radius := pill.H / 2
		pal := m.pal.Peek()
		switch {
		case active():
			p.Fill(pill, pal.Honey.Alpha(0.16).Over(pal.Surface), radius)
		case p.Hovered():
			p.Fill(pill, pal.Hover, radius)
		}
	})
}

func (m *Model) buttonInk(background, foreground string) func() s.Color {
	if background == "accentHoney" {
		return func() s.Color { return readableOn(m.pal.Get().Honey) }
	}
	return m.tok(foreground)
}

// primaryButton is the one thing to do in a dialog or on an empty page.
func (m *Model) primaryButton(label string, onClick func()) ui.Element {
	el := asButton(ui.Row()).Label(label).Style(
		s.MinHeight(34), s.Padding(5, 18), s.Radius(cornerPill), s.NoShrink(true), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(m.tok("accentHoney")),
		m.jellyChipShadow(),
		jellyButtonMotion(),
	).OnClick(onClick)
	m.hoverFill(el, 17)
	el.Children(func() {
		ui.Text(m.tDyn(label)).Style(m.uiText(14), s.FontWeight(s.Semibold), s.NoWrap(true), s.TextColor(func() s.Color {
			return readableOn(m.pal.Get().Honey)
		}))
	})
	return el
}

// textButton draws a small button with a word on it.
func (m *Model) textButton(label string, active func() bool, onClick func()) ui.Element {
	return m.textButtonDyn(m.tDyn(label), active, onClick).Label(label)
}

// textButtonDyn draws a soft Jelly pill button whose label updates reactively.
func (m *Model) textButtonDyn(label func() string, active func() bool, onClick func()) ui.Element {
	el := asButton(ui.Row()).Label(label()).Style(
		s.MinHeight(30), s.Padding(4, 12), s.Radius(cornerPill), s.Gap(6), s.NoShrink(true), s.MaxWidth(s.Percent(100)), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			pal := m.pal.Get()
			if active() {
				return pal.Honey.Alpha(0.18).Over(pal.Active)
			}
			return pal.Text.Alpha(0.055)
		}),
		jellyButtonMotion(),
	).OnClick(onClick)
	m.hoverFill(el, 15)
	el.Children(func() {
		ui.Text(label).Style(m.uiText(13), s.SingleLine(true), s.MinWidth(0), s.FontWeight(func() s.Weight {
			if active() {
				return s.Semibold
			}
			return s.Medium
		}), s.TextColor(func() s.Color {
			if active() {
				return m.pal.Get().Text
			}
			return m.pal.Get().TextSecondary
		}))
	})
	return el
}

// current tells assistive technology which entry of a list is the open one.
func current(open bool) ui.AccessCurrent {
	if open {
		return ui.CurrentPage
	}
	return ui.CurrentNone
}
