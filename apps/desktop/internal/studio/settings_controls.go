package studio

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// settingsNumbers holds the text of the numeric fields the settings panel
// edits: the three font sizes in points and the interface zoom in percent. They
// live on the model, so a value typed into one is still there after the panel
// rebuilds around it.
type settingsNumbers struct {
	uiFont       *ui.Signal[string]
	codeFont     *ui.Signal[string]
	terminalFont *ui.Signal[string]
	zoom         *ui.Signal[string]
}

// newSettingsNumbers seeds the text of the numeric fields of the settings
// panel: each control writes its own in as it is drawn.
func newSettingsNumbers() settingsNumbers {
	return settingsNumbers{
		uiFont:       ui.NewSignal(""),
		codeFont:     ui.NewSignal(""),
		terminalFont: ui.NewSignal(""),
		zoom:         ui.NewSignal(""),
	}
}

// fontSize is the field that edits the size of one text role in points.
func (n settingsNumbers) fontSize(role string) *ui.Signal[string] {
	switch role {
	case app.FontRoleCode:
		return n.codeFont
	case app.FontRoleTerminal:
		return n.terminalFont
	default:
		return n.uiFont
	}
}

// settingsStepper describes one "− value ＋" control: the field that shows the
// number, the unit drawn outside it, the range the value is held in, and what
// the buttons and a typed value do.
type settingsStepper struct {
	field   *ui.Signal[string]  // the text between the two buttons
	label   string              // accessible name of the field
	unit    string              // "pt" or "%", outside the field
	smaller func() string       // accessible name of the minus button
	larger  func() string       // accessible name of the plus button
	low     int                 // the smallest value it takes
	high    int                 // the largest value it takes
	value   func() int          // the value in use
	step    func(direction int) // one press of a button: -1 smaller, 1 larger
	commit  func(value int)     // a value typed in
}

// numberStepper draws a "− value ＋" control: a minus button, an editable field
// with the value in it and the unit beside it, and a plus button. Enter, or the
// focus leaving the field, commits what was typed; a text that is not a whole
// number within low and high writes nothing and puts the value in use back in
// the field. The field follows the value as it changes elsewhere, as a
// keyboard shortcut or a reset does.
func (m *Model) numberStepper(cfg settingsStepper) {
	show := func() { cfg.field.Set(strconv.Itoa(cfg.value())) }
	ui.Watch(func() int { return cfg.value() }, func(value, _ int) {
		cfg.field.Set(strconv.Itoa(value))
	})
	commit := func() {
		if value, ok := parseStepperValue(cfg.field.Peek(), cfg.low, cfg.high); ok {
			cfg.commit(value)
		}
		show()
	}
	press := func(direction int) {
		cfg.step(direction)
		show()
	}
	stepBtn := func(plus bool, label string, onClick func()) {
		btn := asButton(ui.Row()).Label(label).Tooltip(label).Style(
			s.Width(30), s.Height(30), s.NoShrink(true), s.Radius(cornerControl),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(m.tok("bgCanvas")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
			s.Cursor(s.CursorPointer),
		).OnClick(onClick)
		m.hoverFill(btn, cornerControl)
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
				p.StrokePath(&path, 1.5, m.tok("textPrimary")())
			})
		})
	}
	ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		stepBtn(false, cfg.smaller(), func() { press(-1) })
		in := ui.TextInput(cfg.field)
		in.Label(cfg.label)
		in.OnSubmit(commit)
		in.OnFocusLeave(commit)
		in.Style(m.uiText(13, s.FontWeight(s.Semibold)), s.Width(48), s.Height(30), s.MinWidth(0), s.Radius(cornerControl), s.TextAlign(s.Center))
		ui.Text(cfg.unit).Style(m.metaText(), s.Padding(0, 2), s.TextColor(m.tok("textSecondary")))
		stepBtn(true, cfg.larger(), func() { press(1) })
	})
}

// parseStepperValue reads a whole number typed into a stepper's field, within
// low and high. Any other text is refused, so a half-typed or out-of-range
// number never reaches the settings.
func parseStepperValue(text string, low, high int) (int, bool) {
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

// A pick is committed only by choosing a menu row. Filtering the menu never
// changes the saved value, even when the menu is closed with a partial query.
type settingsPicker struct {
	label       string
	placeholder func() string
	empty       string
	options     func(string) []string
	current     func() string
	apply       func(string)
}

func (m *Model) settingsPicker(cfg settingsPicker) {
	open := ui.NewSignal(false)
	search := ui.NewSignal("")
	toggle := func() { search.Set(""); open.Set(!open.Peek()) }
	button := asButton(ui.Row()).Label("Choose "+cfg.label).OnClick(toggle).Style(
		s.Width(s.Fill), s.Height(34), s.Align(s.Center), s.Padding(0, 12), s.Gap(8),
		s.Radius(cornerControl), s.Background(m.tok("bgCanvas")),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		s.Cursor(s.CursorPointer),
	)
	m.hoverFill(button, cornerControl)
	button.Children(func() {
		ui.Text(func() string {
			if current := cfg.current(); current != "" {
				return current
			}
			return cfg.placeholder()
		}).Style(m.uiText(13), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textPrimary")))
		ui.Box().Style(s.Width(11), s.Height(11), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
			cx := r.X + r.W/2
			cy := r.Y + r.H/2
			hw := r.W * 0.34
			hh := r.H * 0.18
			var path ui.Path
			path.MoveTo(cx-hw, cy-hh)
			path.LineTo(cx, cy+hh)
			path.LineTo(cx+hw, cy-hh)
			p.StrokePath(&path, 1.5, m.tok("textMuted")())
		})
	})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Label(cfg.label+" menu").Style(
			s.Width(320), s.Padding(8), s.Gap(6), s.Radius(cornerControl),
			s.Background(m.tok("bgElevated")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			m.panelShadow(),
		)
		ui.TextInput(search).Label(cfg.label).Placeholder(cfg.placeholder).Style(
			m.uiText(13), s.Width(s.Fill), s.Height(32), s.Radius(cornerControl),
		)
		ui.ScrollView().Label(cfg.label+" choices").Style(s.Width(s.Fill), s.MaxHeight(200)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.Dynamic(func() {
					values := cfg.options(search.Get())
					if len(values) == 0 {
						ui.Text(m.tDyn(cfg.empty)).Style(m.metaText(), s.Padding(6, 8), s.TextColor(m.tok("textMuted")))
						return
					}
					for _, value := range values {
						active := cfg.current() == value
						row := asButton(ui.Row()).Label("Select "+value).Style(
							s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Padding(0, 10), s.Gap(8),
							s.Radius(cornerControl), s.Cursor(s.CursorPointer),
						).OnClick(func() { cfg.apply(value); open.Set(false) })
						m.hoverFill(row, cornerControl)
						row.Children(func() {
							ui.Text(value).Style(m.uiText(13), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(func() s.Color {
								if active {
									return m.pal.Get().Honey
								}
								return m.pal.Get().Text
							}))
							if active {
								m.iconView("check", 13, "accentHoney")
							}
						})
					}
				})
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Offset: 4})
}
