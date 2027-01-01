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
	ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		smaller := m.textButtonDyn(func() string { return "−" }, never, func() { press(-1) })
		smaller.Label(cfg.smaller()).Tooltip(cfg.smaller())
		in := ui.TextInput(cfg.field)
		in.Label(cfg.label)
		in.OnSubmit(commit)
		in.OnFocusLeave(commit)
		in.Style(m.uiText(13, s.FontWeight(s.Semibold)), s.Width(56), s.Height(30), s.MinWidth(0), s.Radius(cornerControl))
		ui.Text(cfg.unit).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
		larger := m.textButtonDyn(func() string { return "+" }, never, func() { press(1) })
		larger.Label(cfg.larger()).Tooltip(cfg.larger())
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
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
		button := asButton(ui.Row()).Label("Choose "+cfg.label).OnClick(toggle).Style(s.Width(s.Fill), s.Height(32), s.Align(s.Center), s.Padding(0, 12), s.Gap(8), s.Radius(cornerControl), s.Background(m.tok("bgSurface")), s.Cursor(s.CursorPointer))
		button.Children(func() {
			ui.Text(func() string {
				if current := cfg.current(); current != "" {
					return current
				}
				return cfg.placeholder()
			}).Style(m.uiText(13), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textPrimary")))
			m.iconView("chevron-down", 14, "textSecondary")
		})
		ui.Show(open.Get, func() {
			ui.TextInput(search).Label(cfg.label).Placeholder(cfg.placeholder).Style(m.uiText(13), s.Width(s.Fill), s.Height(32), s.Radius(cornerControl))
			ui.ScrollView().Label(cfg.label+" choices").Style(s.Width(s.Fill), s.Height(132)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.Dynamic(func() {
						values := cfg.options(search.Get())
						if len(values) == 0 {
							ui.Text(m.tDyn(cfg.empty)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
							return
						}
						for _, value := range values {
							row := asButton(ui.Row()).Label("Select "+value).Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Padding(0, 10), s.Radius(cornerControl), s.Cursor(s.CursorPointer)).OnClick(func() { cfg.apply(value); toggle() })
							m.hoverFill(row, cornerControl)
							row.Children(func() {
								ui.Text(value).Style(m.uiText(13), s.SingleLine(true), s.TextColor(func() s.Color {
									if cfg.current() == value {
										return m.pal.Get().Honey
									}
									return m.pal.Get().TextSecondary
								}))
							})
						}
					})
				})
			})
		})
	})
}
