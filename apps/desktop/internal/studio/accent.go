package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studioparts"
)

type accentInput struct {
	color *ui.Signal[s.Color]
	text  *ui.Signal[string]
}

func newAccentInput(c s.Color) *accentInput {
	return &accentInput{ui.NewSignal(c), ui.NewSignal(accentHex(c))}
}

// accentHex renders the accent field: an upper case #RRGGBB, computed by the
// leaf that also reads the colour back.
func accentHex(c s.Color) string { return studioparts.AccentHex(c) }

func (a *accentInput) reset(hex string) {
	if c, ok := parseColor(hex); ok {
		a.color.Set(c)
		a.text.Set(accentHex(c))
	}
}

func (a *accentInput) value() (s.Color, bool) {
	raw := strings.TrimSpace(a.text.Get())
	if strings.Count(raw, ",") == 2 && !strings.Contains(raw, "(") {
		raw = "rgb(" + raw + ")"
	}
	c, ok := parseColor(raw)
	return c, ok && c.A == 255
}

func (m *Model) customAccent() {
	a := m.accentDraft
	disabled := func() bool { _, ok := a.value(); return !ok || m.read().Settings().PreserveHoneyAccent() }
	apply := func() {
		if disabled() {
			return
		}
		c, _ := a.value()
		hex := accentHex(c)
		m.act(func() error {
			_, err := m.shell.SetAccentToken(hex)
			if err == nil {
				a.reset(hex)
			}
			return err
		})
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.ColorWell(a.color).Label(m.tDyn("RGB / HEX")).OnChange(func() { a.reset(accentHex(a.color.Peek())) })
		ui.TextInput(a.text).Placeholder("#6C8AFF / 108, 138, 255").OnChange(func() {
			if c, ok := a.value(); ok {
				a.color.Set(c)
			}
		}).OnSubmit(apply).Label(m.tDyn("RGB / HEX value")).Style(s.Grow(1), s.MinWidth(0))
		m.textButtonDyn(m.tDyn("Apply"), never, apply).Label("Apply accent").Disabled(disabled)
	})
}
