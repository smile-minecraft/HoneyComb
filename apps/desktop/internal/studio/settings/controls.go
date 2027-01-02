package settings

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/uikit"
)

// Stepper configures a bounded numeric "- value +" control used for font sizes
// and interface zoom.
type Stepper struct {
	Field   *ui.Signal[string]
	Label   string
	Unit    string
	Smaller func() string
	Larger  func() string
	Low     int
	High    int
	Value   func() int
	Step    func(direction int)
	Commit  func(value int)
}

// ParseStepperValue reads a whole number within [low, high]. Leading "+" signs
// and out-of-range values are rejected so half-typed input never mutates state.
func ParseStepperValue(text string, low, high int) (int, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.HasPrefix(trimmed, "+") {
		return 0, false
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil || value < low || value > high {
		return 0, false
	}
	return value, true
}

// NumberStepper draws a "- value +" control with synchronized keyboard entry
// and accessible minus/plus buttons.
func NumberStepper(th uikit.Theme, cfg Stepper) {
	show := func() { cfg.Field.Set(strconv.Itoa(cfg.Value())) }
	ui.Watch(func() int { return cfg.Value() }, func(value, _ int) {
		cfg.Field.Set(strconv.Itoa(value))
	})
	commit := func() {
		if value, ok := ParseStepperValue(cfg.Field.Peek(), cfg.Low, cfg.High); ok {
			cfg.Commit(value)
		}
		show()
	}
	press := func(direction int) {
		cfg.Step(direction)
		show()
	}
	stepBtn := func(plus bool, label string, onClick func()) {
		btn := uikit.AsButton(ui.Row()).Label(label).Tooltip(label).Style(
			s.Width(30), s.Height(30), s.NoShrink(true), s.Radius(uikit.CornerControl),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(th.Token("bgCanvas")),
			s.BorderWidth(1), s.BorderColor(th.Token("borderHairline")),
			s.Cursor(s.CursorPointer),
		).OnClick(onClick)
		uikit.HoverFill(btn, th, uikit.CornerControl)
		btn.Children(func() {
			ui.Box().Style(s.Width(12), s.Height(12)).Draw(func(p *ui.Painter, r ui.Rect) {
				cx := r.X + r.W/2
				cy := r.Y + r.H/2
				half := float32(4.2)
				var path ui.Path
				path.MoveTo(cx-half, cy)
				path.LineTo(cx+half, cy)
				if plus {
					path.MoveTo(cx, cy-half)
					path.LineTo(cx, cy+half)
				}
				p.StrokePath(&path, 1.5, th.Token("textPrimary")())
			})
		})
	}
	ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		stepBtn(false, cfg.Smaller(), func() { press(-1) })
		in := ui.TextInput(cfg.Field)
		in.Label(cfg.Label)
		in.OnSubmit(commit)
		in.OnFocusLeave(commit)
		in.Style(th.TextAttr(13, s.FontWeight(s.Semibold)), s.Width(48), s.Height(30), s.MinWidth(0), s.Radius(uikit.CornerControl), s.TextAlign(s.Center))
		ui.Text(cfg.Unit).Style(th.MetaAttr(), s.Padding(0, 2), s.TextColor(th.Token("textSecondary")))
		stepBtn(true, cfg.Larger(), func() { press(1) })
	})
}

// SectionTabs renders the horizontal section tab strip beneath a settings page
// header when that page has sub-sections.
func SectionTabs(
	th uikit.Theme,
	activePage func() string,
	isSection func(label string) bool,
	onSelect func(label string),
	translateDyn func(string) func() string,
) {
	if translateDyn == nil {
		translateDyn = func(v string) func() string { return func() string { return v } }
	}
	ui.DynamicOn(activePage, func(page string) {
		if len(Sections[page]) == 0 {
			return
		}
		ui.Row().Role(ui.RoleTabList).FocusGroup(ui.Horizontal).Style(
			s.Padding(0, Inset), s.Gap(4), s.Wrap(true), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(th.Token("borderHairline")),
		).Children(func() {
			for _, label := range Sections[page] {
				active := func() bool { return isSection(label) }
				tab := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label("Settings section "+label).Style(
					s.Padding(10, 8), s.Cursor(s.CursorPointer),
					s.BorderWidth(0, 0, 2, 0), s.BorderColor(func() s.Color {
						if active() {
							return th.Token("accentHoney")()
						}
						return s.Transparent
					}),
				).OnClick(func() { onSelect(label) })
				uikit.HoverFill(tab, th, uikit.CornerControl)
				tab.Children(func() {
					ui.Text(translateDyn(label)).Style(th.TextAttr(13, s.FontWeight(s.Medium)), s.TextColor(func() s.Color {
						if active() {
							return th.Token("accentHoney")()
						}
						return th.Token("textSecondary")()
					}))
				})
			}
		})
	})
}

// SearchProps configures the settings search trigger and its modal result list.
type SearchProps struct {
	Query        *ui.Signal[string]
	Open         *ui.Signal[bool]
	Translate    func(string) string
	TranslateDyn func(string) func() string
	SearchIcon   func()
	OnChoose     func(Destination)
}

// SearchControl draws the settings search button, registers the "/" shortcut,
// and mounts the searchable destination dialog.
func SearchControl(th uikit.Theme, props SearchProps) {
	tDyn := props.TranslateDyn
	if tDyn == nil {
		tDyn = func(v string) func() string { return func() string { return v } }
	}
	open := func() {
		props.Query.Set("")
		props.Open.Set(true)
	}
	ui.Shortcut(0, ui.KeySlash, open)
	ui.Row().Focusable().Role(ui.RoleButton).Label("Search settings").Style(
		s.Align(s.Center), s.Height(36), s.Gap(8), s.Padding(0, 10), s.Radius(uikit.CornerControl),
		s.Background(th.Token("bgSurface")), s.Cursor(s.CursorPointer),
	).OnClick(open).Children(func() {
		if props.SearchIcon != nil {
			props.SearchIcon()
		}
		ui.Text(tDyn("Search settings")).Style(th.TextAttr(12, s.Grow(1), s.SingleLine(true)), s.TextColor(th.Token("textSecondary")))
		ui.Text("/").Style(th.MonoAttr(), s.TextColor(th.Token("textMuted")))
	})
	matches := func() []Destination {
		return MatchDestinations(props.Query.Get(), props.Translate)
	}
	ui.Dialog(props.Open, func(panel ui.Element) {
		panel.Label("Settings search").Style(
			s.Width(480), s.MaxWidth(s.Percent(92)), s.MaxHeight(s.Percent(80)),
			s.Padding(14), s.Gap(8), s.Radius(16),
			s.Background(th.Token("bgElevated")), uikit.PanelShadow(th),
		)
		input := ui.TextInput(props.Query).Placeholder(tDyn("Search settings")).OnSubmit(func() {
			if hits := matches(); len(hits) > 0 && props.OnChoose != nil {
				props.OnChoose(hits[0])
			}
		})
		input.Label("Settings query").Style(s.Width(s.Fill), s.Height(38), s.NoShrink(true))
		input.Focus()
		ui.ScrollView().Style(s.Height(390), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				hits := matches()
				if len(hits) == 0 {
					uikit.SectionHint(th, tDyn("No matching settings"))
				}
				for _, d := range hits {
					item := ui.Row().Focusable().Role(ui.RoleButton).Label("Find settings: "+d.labelOrEmpty()).Style(
						s.Height(38), s.Align(s.Center), s.Padding(0, 10), s.Gap(10), s.Cursor(s.CursorPointer),
					).OnClick(func() {
						if props.OnChoose != nil {
							props.OnChoose(d)
						}
					})
					uikit.HoverFill(item, th, uikit.CornerControl)
					item.Children(func() {
						ui.Text(tDyn(d.Label)).Style(th.BodyAttr(), s.Grow(1), s.TextColor(th.Token("textPrimary")))
						ui.Text(tDyn(PageTitle(d.Page))).Style(th.MetaAttr(), s.TextColor(th.Token("textSecondary")))
					})
				}
			})
		})
	})
}

func (d Destination) labelOrEmpty() string { return d.Label }
