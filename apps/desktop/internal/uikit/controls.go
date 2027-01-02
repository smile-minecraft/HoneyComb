package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studioparts"
)

const defaultTabHeight = 30

// AsButton configures an element as a keyboard-focusable button.
func AsButton(el ui.Element) ui.Element { return el.Focusable().Role(ui.RoleButton) }

// AsChoice configures an element as one selectable radio choice.
func AsChoice(el ui.Element, selected bool) ui.Element {
	return el.Focusable().Role(ui.RoleRadio).Checked(selected)
}

// AsSwitch configures an element as an accessible on/off switch.
func AsSwitch(el ui.Element, on func() bool) ui.Element {
	return el.Role(ui.RoleSwitch).Checked(on)
}

// TabRow creates a horizontal tablist with arrow-key focus traversal.
func TabRow() ui.Element { return ui.Row().Role(ui.RoleTabList).FocusGroup(ui.Horizontal) }

// PrimaryButton draws a high-emphasis honey-accented pill button for the main
// action in a dialog or empty state.
func PrimaryButton(t Theme, label string, text func() string, onClick func()) ui.Element {
	if text == nil {
		text = func() string { return label }
	}
	el := AsButton(ui.Row()).Label(label).Style(
		s.MinHeight(34), s.Padding(5, 18), s.Radius(CornerPill), s.NoShrink(true), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(t.Token("accentHoney")),
		ChipShadow(t),
		ButtonMotion(),
	).OnClick(onClick)
	HoverFill(el, t, 17)
	el.Children(func() {
		ui.Text(text).Style(t.TextAttr(14), s.FontWeight(s.Semibold), s.NoWrap(true), s.TextColor(func() s.Color {
			return studioparts.ReadableOn(t.colors().Honey)
		}))
	})
	return el
}

// PillButton draws a soft tactile pill button whose text and active state
// update reactively.
func PillButton(t Theme, label string, text func() string, active func() bool, onClick func()) ui.Element {
	if text == nil {
		text = func() string { return label }
	}
	if active == nil {
		active = func() bool { return false }
	}
	if label == "" {
		label = text()
	}
	el := AsButton(ui.Row()).Label(label).Style(
		s.MinHeight(30), s.Padding(4, 12), s.Radius(CornerPill), s.Gap(6), s.NoShrink(true), s.MaxWidth(s.Percent(100)), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			pal := t.colors()
			if active() {
				return pal.Honey.Alpha(0.18).Over(pal.Active)
			}
			return pal.Text.Alpha(0.055)
		}),
		ButtonMotion(),
	).OnClick(onClick)
	HoverFill(el, t, 15)
	el.Children(func() {
		ui.Text(text).Style(t.TextAttr(13), s.SingleLine(true), s.MinWidth(0), s.FontWeight(func() s.Weight {
			if active() {
				return s.Semibold
			}
			return s.Medium
		}), s.TextColor(func() s.Color {
			if active() {
				return t.colors().Text
			}
			return t.colors().TextSecondary
		}))
	})
	return el
}

// Tab draws a pill tab choice inside a TabRow.
func Tab(t Theme, label string, active func() bool, onClick func()) ui.Element {
	if active == nil {
		active = func() bool { return false }
	}
	el := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label(label).Style(
		s.Height(defaultTabHeight), s.Padding(0, 12), s.Radius(CornerPill), s.NoShrink(true), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if active() {
				pal := t.colors()
				return pal.Honey.Alpha(0.16).Over(pal.Surface)
			}
			return s.Transparent
		}),
		ButtonMotion(),
	).OnClick(onClick)
	HoverFill(el, t, 16)
	el.Children(func() {
		ui.Text(label).Style(t.TextAttr(12, s.SingleLine(true)), s.FontWeight(func() s.Weight {
			if active() {
				return s.Semibold
			}
			return s.Medium
		}), s.TextColor(func() s.Color {
			if active() {
				return t.colors().Text
			}
			return t.colors().TextSecondary
		}))
	})
	return el
}

// SegmentTab draws one raised pill choice inside a segmented control track.
func SegmentTab(t Theme, label string, active func() bool, onClick func()) ui.Element {
	if active == nil {
		active = func() bool { return false }
	}
	el := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label(label).Style(
		s.Height(26), s.Padding(0, 11), s.Radius(CornerPill), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip),
		s.Background(func() s.Color {
			if !active() {
				return s.Transparent
			}
			pal := t.colors()
			if pal.Dark {
				return pal.Elevated
			}
			return pal.Canvas
		}),
		ButtonMotion(),
	).OnClick(onClick)
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if active() {
			return
		}
		if p.Pressed() {
			p.Fill(r, t.peek().Active, 13)
		} else if p.Hovered() {
			p.Fill(r, t.peek().Hover, 13)
		}
	})
	el.Children(func() {
		ui.Text(label).Style(
			t.TextAttr(11, s.SingleLine(true), s.MinWidth(0), s.Shrink(1)),
			s.FontWeight(func() s.Weight {
				if active() {
					return s.Semibold
				}
				return s.Medium
			}),
			s.TextColor(func() s.Color {
				if active() {
					return t.colors().Text
				}
				return t.colors().TextSecondary
			}),
		)
	})
	return el
}

// Badge draws a subdued counter badge, or a 7px indicator dot when dot is true.
func Badge(t Theme, label string, dot bool, bgToken string) ui.Element {
	if dot {
		return ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(t.Token(bgToken)))
	}
	isAlert := bgToken == "signalRed"
	pill := ui.Row().Style(
		s.MinWidth(18), s.Height(18), s.Radius(9), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color {
			pal := t.colors()
			if isAlert {
				if pal.Dark {
					return pal.Danger.Alpha(0.16).Over(pal.Sidebar)
				}
				return pal.Danger.Alpha(0.12).Over(pal.Sidebar)
			}
			return pal.Surface
		}),
		s.BorderWidth(1), s.BorderColor(func() s.Color {
			pal := t.colors()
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
		ui.Text(label).Style(t.TextAttr(10, s.FontFeatures("tnum")), s.FontWeight(s.Semibold), s.NoWrap(true), s.TextColor(func() s.Color {
			pal := t.colors()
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

// SectionHeading draws a semibold panel section title.
func SectionHeading(t Theme, text func() string) ui.Element {
	return ui.Text(text).Style(
		t.TextAttr(13, s.FontWeight(s.Semibold), s.SingleLine(true)),
		s.Padding(6, 0, 0, 0),
		s.TextColor(t.Token("textPrimary")),
	)
}

// SectionHint draws a muted secondary description or empty-state line.
func SectionHint(t Theme, text func() string) ui.Element {
	return ui.Text(text).Style(
		t.MetaAttr(),
		s.SingleLine(false),
		s.TextColor(t.Token("textMuted")),
	)
}

// SectionGroup groups a section's controls in a labeled vertical stack.
func SectionGroup(label string, build func()) ui.Element {
	return ui.Column().Label(label).Style(s.Gap(8)).Children(build)
}
