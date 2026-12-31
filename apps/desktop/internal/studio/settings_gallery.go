package studio

import (
	"embed"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
)

//go:embed theme_previews/*.svg
var landscapes embed.FS

var themeArt = sync.OnceValue(func() map[string]*ui.SVG {
	out := map[string]*ui.SVG{}
	for _, id := range []string{theme.PresetMidnightPlumDarkID, theme.PresetDaylightHoneycombID, theme.PresetHoneycombContrastID, theme.PresetPaperHiveID} {
		data, err := landscapes.ReadFile("theme_previews/" + id + ".svg")
		if err != nil {
			panic(err)
		}
		svg, err := ui.ParseSVG(data)
		if err != nil {
			panic(err)
		}
		out[id] = svg
	}
	return out
})

func (m *Model) themeGallery(options []app.ThemeOption) {
	ui.Row().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
		for _, o := range options {
			if o.Source != theme.SourcePreset || themeArt()[o.ID] == nil {
				continue
			}
			card := asChoice(ui.Column(), o.Active).Label("Theme "+o.Name).Tooltip(m.tDyn(o.Name)).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(7), s.Padding(4), s.Cursor(s.CursorPointer)).OnClick(func() { m.act(func() error { _, err := m.shell.SelectTheme(o.ID); return err }) })
			m.hoverFill(card, cornerControl)
			card.Children(func() {
				ink := "textSecondary"
				frame := ui.Box().Style(s.Width(s.Fill), s.Height(99), s.Radius(12), s.Overflow(s.Clip))
				if o.Active {
					ink = "accentHoney"
					frame.Style(s.BorderWidth(2), s.BorderColor(m.tok(ink)))
				}
				frame.Children(func() {
					ui.Image(themeArt()[o.ID]).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
					if o.Active {
						ui.Box().Style(s.Position(s.Absolute), s.Right(7), s.Top(7), s.Width(22), s.Height(22), s.Radius(11), s.Align(s.Center), s.Justify(s.Center), s.Background(m.tok("bgCanvas"))).Children(func() { m.iconView("check", 16, "accentHoney") })
					}
				})
				ui.Text(m.tDyn(o.Name)).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok(ink)), s.AlignSelf(s.Center))
			})
		}
	})
	for _, o := range options {
		if o.Source != theme.SourcePreset || themeArt()[o.ID] == nil {
			m.themeRow(o)
		}
	}
}

func (m *Model) agentFilters() {
	ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		for _, v := range []string{"All", "Installed", "Not installed"} {
			m.textButtonDyn(m.tDyn(v), func() bool { return m.settingsNav.filter.Get() == v }, func() { m.settingsNav.filter.Set(v) }).Label("Filter agents: " + v)
		}
		ui.TextInput(m.settingsNav.agentQuery).Label("Filter agents").Placeholder(m.tDyn("Filter agents")).Style(s.MinWidth(135), s.Grow(1), s.Height(34))
	})
}

var fontSampleArt = sync.OnceValue(func() *ui.SVG {
	svg, err := ui.ParseSVG(assets.CompanionSVG(assets.MascotOpenAI))
	if err != nil {
		panic(err)
	}
	return svg
})

func (m *Model) fontPreview() {
	ui.Row().Label("Message preview").Style(s.Background(m.tok("bgSidebar")), s.Padding(14), s.Gap(12), s.Radius(12), s.Align(s.Center)).Children(func() {
		ui.Image(fontSampleArt()).Style(s.Width(38), s.Height(38))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Text(assets.MascotDisplayName(assets.MascotOpenAI)).Style(m.uiText(13, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
			ui.Text(m.tDyn("Six tasks complete. Ready for review.")).Style(m.bodyText(), s.TextColor(m.tok("textSecondary")))
		})
		ui.Text(func() string { return m.tf("%d pt", m.appearance().UIFontSize) }).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
	})
}
