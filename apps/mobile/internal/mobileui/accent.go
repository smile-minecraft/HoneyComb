package mobileui

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

type accentInput struct {
	color *ui.Signal[s.Color]
	text  *ui.Signal[string]
}

func newAccentInput(c s.Color) *accentInput {
	return &accentInput{ui.NewSignal(c), ui.NewSignal(accentHex(c))}
}

func accentHex(c s.Color) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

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
	disabled := func() bool { _, ok := a.value(); return !ok }
	apply := func() {
		if disabled() {
			return
		}
		c, _ := a.value()
		hex := accentHex(c)
		m.pal.Set(paletteWithAccent(m.ctl.Theme(), app.Token(hex)))
		a.reset(hex)
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.ColorWell(a.color).Label("RGB / HEX").Style(s.Width(44), s.Height(44), s.Padding(0), s.Radius(9), s.Overflow(s.Clip), s.BorderWidth(0), s.Background(func() s.Color { return a.color.Get() }), s.Align(s.Center), s.Justify(s.Center)).OnChange(func() { a.reset(accentHex(a.color.Peek())) })
		ui.TextInput(a.text).Placeholder("#6C8AFF / 108, 138, 255").OnChange(func() {
			if c, ok := a.value(); ok {
				a.color.Set(c)
			}
		}).OnSubmit(apply).Label("RGB / HEX value").Style(s.Grow(1), s.MinWidth(0), touchTarget())
		m.textButton("Apply", apply).Style(s.MinHeight(44)).Label("Apply accent").Disabled(disabled)
	})
}
