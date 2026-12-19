package studio

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// deckBuffers holds the texts the deck editor and diff viewer show: the demo
// texts, or files read from the project root on first use.
type deckBuffers struct {
	root     string
	contents map[string]string
	diffPath string
	diffOld  string
	diffNew  string
	diffGen  uint64
}

// text reports the contents of one file, reading it from the project root
// the first time it is shown.
func (b *deckBuffers) text(path string) string {
	if text, ok := b.contents[path]; ok {
		return text
	}
	if b.root == "" {
		return ""
	}
	text, err := workspace.ReadText(b.root, path)
	if err != nil {
		text = "// " + path + ": " + err.Error() + "\n"
	}
	b.contents[path] = text
	return text
}

func newDeckBuffers(demo Demo) *deckBuffers {
	contents := make(map[string]string, len(demo.Contents))
	for path, text := range demo.Contents {
		contents[path] = text
	}
	return &deckBuffers{contents: contents, diffPath: demo.DiffPath, diffOld: demo.DiffOld, diffNew: demo.DiffNew}
}

// codeState makes a read-only editor over one file.
func (b *deckBuffers) codeState(path string, theme *editor.Theme) *editor.State {
	buf := editor.NewBuffer(b.text(path))
	buf.SetLanguage(editor.LanguageFor(path))
	return &editor.State{Buffer: buf, ReadOnly: true, Theme: theme, Label: path}
}

// diffState makes the diff viewer state of the demo change.
func (b *deckBuffers) diffState(layout deck.DiffLayout, theme *editor.Theme) *editor.DiffState {
	language := editor.LanguageFor(b.diffPath)
	before, after := editor.NewBuffer(b.diffOld), editor.NewBuffer(b.diffNew)
	before.SetLanguage(language)
	after.SetLanguage(language)
	state := &editor.DiffState{Old: before, New: after, Theme: theme}
	if layout == deck.DiffLayoutUnified {
		state.Layout = editor.DiffUnified
	} else {
		state.Layout = editor.DiffSplit
	}
	return state
}

// deckKey is what remakes the deck content: the active tab, the file and
// mode the editor shows, and the theme the editor paints with.
type deckKey struct {
	tab    deck.TabID
	path   string
	mode   deck.EditorMode
	layout deck.DiffLayout
	gen    uint64
	theme  string
}

// deckView draws the right-hand deck from deck.Deck: the tab strip with the
// open-a-surface menu, and the files tree, the editor and diff viewer, the
// preview and the other surfaces.
func (m *Model) deckView() {
	surfaceMenu := ui.NewSignal(false)
	ui.Column().Label("Workspace deck").Hidden(func() bool { return m.read().Deck().Collapsed() }).Style(
		s.Width(func() s.Length { return s.Px(float32(m.read().Deck().Width())) }),
		s.Height(s.Fill), s.NoShrink(true),
		s.Background(m.tok("bgDeck")), s.BorderWidth(0, 0, 0, 1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(
			s.Height(52), s.NoShrink(true), s.Padding(0, 10), s.Gap(6),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			ui.Row().Style(s.Gap(4), s.Grow(1), s.MinWidth(0), s.Overflow(s.ClipX)).Children(func() {
				ui.Dynamic(func() {
					shell := m.read()
					active := shell.Deck().Active()
					for _, tab := range shell.Deck().Tabs() {
						id := tab.ID
						m.deckTab(tab, id == active)
					}
				})
			})
			m.pill("+", func() bool { return surfaceMenu.Get() }, func() { surfaceMenu.Set(!surfaceMenu.Peek()) }).Label("Open a surface")
			m.pill("Hide", func() bool { return false }, func() {
				m.act(func() error {
					_, err := m.shell.ToggleDeck()
					return err
				})
			}).Label("Hide deck")
		})
		ui.Box().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(m.deckContentKey, func(key deckKey) {
				m.deckContent(key)
			})
			ui.Show(surfaceMenu, func() {
				m.surfaceMenu(surfaceMenu)
			})
		})
	})
}

// deckContentKey reads the shell state the deck content depends on.
func (m *Model) deckContentKey() deckKey {
	shell := m.read()
	pal := m.pal.Get()
	key := deckKey{tab: shell.Deck().Active(), gen: pal.Generation, theme: pal.ThemeID}
	if key.tab == deck.TabEditor {
		key.path = shell.Deck().Editor().Path()
		key.mode = shell.Deck().Editor().Mode()
		key.layout = shell.Deck().Editor().DiffLayout()
	}
	return key
}

// deckTab draws one tab of the strip.
func (m *Model) deckTab(tab deck.Tab, active bool) {
	id := tab.ID
	el := ui.Row().Label(tab.Title).Style(
		s.Height(30), s.Padding(0, 10), s.Gap(6), s.Radius(7), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Background(func() s.Color {
			if active {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() {
		m.act(func() error { return m.shell.Deck().Activate(id) })
	})
	m.hoverFill(el, 7)
	el.Children(func() {
		color := "textMuted"
		if active {
			color = "textPrimary"
		}
		m.iconView(string(tab.Icon), 14, color)
		ui.Text(tab.Title).Style(s.FontSize(12), s.NoWrap(true), s.TextColor(m.tok(color)))
	})
}

// surfaceMenu draws the open-a-surface menu: every built-in and plugin surface
// with its key cap.
func (m *Model) surfaceMenu(open *ui.Signal[bool]) {
	ui.Column().Label("Surface menu").Style(
		s.Position(s.Absolute), s.Top(6), s.Right(10), s.Width(250), s.Padding(6), s.Gap(2), s.Radius(10),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.35)}),
	).Children(func() {
		ui.Text("OPEN A SURFACE").Style(sectionLabel, s.Padding(6, 8), s.TextColor(m.tok("textMuted")))
		for _, entry := range m.shell.Deck().Surfaces().Entries() {
			id := entry.ID
			row := ui.Row().Label(entry.Title).Style(s.Height(30), s.Padding(0, 8), s.Gap(10), s.Radius(6), s.Cursor(s.CursorPointer)).
				OnClick(func() {
					open.Set(false)
					m.act(func() error {
						_, err := m.shell.Deck().OpenSurface(id)
						return err
					})
				})
			m.hoverFill(row, 6)
			row.Children(func() {
				m.iconView(string(entry.Icon), 15, "textSecondary")
				ui.Text(entry.Title).Style(bodyText, s.FontSize(12), s.Grow(1), s.TextColor(m.tok("textPrimary")))
				if entry.Shortcut != "" {
					ui.Text(entry.Shortcut).Style(
						s.Font("monospace"), s.FontSize(11), s.Padding(1, 6), s.Radius(4),
						s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), s.TextColor(m.tok("textMuted")),
					)
				}
			})
		}
	})
}

// deckContent draws the active tab.
func (m *Model) deckContent(key deckKey) {
	ui.Column().Style(fillBox).Children(func() {
		switch key.tab {
		case deck.TabFiles:
			m.filesPane()
		case deck.TabEditor:
			m.editorPane(key)
		case deck.TabBrowser:
			m.browserPane()
		case deck.TabTerminal:
			m.terminalPane()
		default:
			m.surfacePlaceholder(key.tab)
		}
	})
}

// filesPane draws the worktree tree and the inline preview below it.
func (m *Model) filesPane() {
	ui.ScrollView().Label("Files tree").Style(s.Grow(1), s.Basis(0), s.MinHeight(0), s.Padding(6, 6)).Children(func() {
		ui.Dynamic(func() {
			shell := m.read()
			selected := shell.Deck().Files().Selected()
			for _, row := range shell.Deck().Files().Rows() {
				m.fileRow(row, row.Path == selected)
			}
		})
	})
	ui.Column().Style(s.Grow(1), s.Basis(0), s.MinHeight(0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.DynamicOn(func() string {
			shell := m.read()
			preview, ok := shell.Deck().InlinePreview()
			if !ok {
				return ""
			}
			return preview.Path + "\x00" + m.pal.Get().ThemeID
		}, func(key string) {
			path, _, _ := strings.Cut(key, "\x00")
			if path == "" {
				ui.Text("Select a file to preview it here. Double-click opens the editor.").Style(metaText, s.Padding(14), s.TextColor(m.tok("textMuted")))
				return
			}
			ui.Row().Style(s.Height(30), s.Padding(0, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
				ui.Text(path).Style(metaText, s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
				m.pill("Open", func() bool { return false }, func() {
					m.act(func() error {
						_, err := m.shell.Deck().FileActivate(path)
						return err
					})
				})
			})
			pal := m.pal.Peek()
			editor.View(m.files.codeState(path, pal.EditorTheme(pal.UITheme(), m.shell.TokenRules()))).Style(s.Grow(1), s.Width(s.Fill))
		})
	})
}

// fileRow draws one tree row: a click previews, a double click opens.
func (m *Model) fileRow(row deck.FileRow, selected bool) {
	path := row.Path
	el := ui.Row().Label(row.Name).Style(
		s.Height(26), s.Padding(0, 8, 0, float32(8+row.Depth*14)), s.Gap(6), s.Radius(5), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if selected {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() {
		m.act(func() error {
			_, err := m.shell.Deck().FileClick(path)
			return err
		})
	}).OnPointer(func(e ui.PointerEvent) {
		if e.Kind == ui.PointerPress && e.Clicks == 2 && !row.IsDir {
			m.act(func() error {
				_, err := m.shell.Deck().FileActivate(path)
				return err
			})
		}
	})
	m.hoverFill(el, 5)
	el.Children(func() {
		switch {
		case row.IsDir && row.Expanded:
			m.iconView("chevron-down", 12, "textMuted")
		case row.IsDir:
			m.iconView("chevron-right", 12, "textMuted")
		default:
			ui.Box().Style(s.Width(12), s.NoShrink(true))
		}
		if row.IsDir {
			m.iconView("folder", 14, "textSecondary")
		} else {
			m.iconView("files", 14, "textMuted")
		}
		color := "textSecondary"
		if row.Status != deck.FileStatusUnchanged && row.Token != "" {
			color = string(row.Token)
		}
		ui.Text(row.Name).Style(bodyText, s.FontSize(12), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(color)))
		if row.Badge != "" {
			ui.Text(row.Badge).Style(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(m.tok(string(row.Token))))
		}
	})
}

// editorPane draws the code editor or the diff viewer of the editor tab.
func (m *Model) editorPane(key deckKey) {
	pal := m.pal.Peek()
	theme := pal.EditorTheme(pal.UITheme(), m.shell.TokenRules())
	ui.Row().Style(s.Height(40), s.NoShrink(true), s.Padding(0, 12), s.Gap(6), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		title := key.path
		if key.mode == deck.EditorModeDiff {
			title = m.files.diffPath
		}
		ui.Text(title).Style(metaText, s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
		m.pill("Code", func() bool { return key.mode == deck.EditorModeCode }, func() {
			m.act(func() error { return m.shell.Deck().Editor().SetMode(deck.EditorModeCode) })
		})
		m.pill("Diff", func() bool { return key.mode == deck.EditorModeDiff }, func() {
			m.act(func() error { return m.shell.Deck().Editor().SetMode(deck.EditorModeDiff) })
		})
		if key.mode == deck.EditorModeDiff {
			next := deck.DiffLayoutUnified
			label := "Split"
			if key.layout == deck.DiffLayoutUnified {
				next = deck.DiffLayoutSplit
				label = "Unified"
			}
			m.pill(label, func() bool { return true }, func() {
				m.act(func() error { return m.shell.Deck().Editor().SetDiffLayout(next) })
			}).Label("Toggle diff layout")
		}
	})
	if key.mode == deck.EditorModeDiff {
		diff := m.files.diffState(key.layout, theme)
		ui.Text(func() string {
			added, deleted := diff.Stats()
			return fmt.Sprintf("+%d  -%d", added, deleted)
		}).Style(metaText, s.Padding(6, 12), s.TextColor(m.tok("textMuted")))
		editor.DiffView(diff).Label("Diff viewer").Style(s.Grow(1), s.Width(s.Fill))
		return
	}
	editor.View(m.files.codeState(key.path, theme)).Label("Code editor").Style(s.Grow(1), s.Width(s.Fill))
}

// browserPane draws the preview surface: the address bar, reload and the
// viewport switch, over a native preview frame.
func (m *Model) browserPane() {
	draft := ui.NewSignal(m.shell.Deck().Browser().URL())
	ui.Row().Style(s.Height(44), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		m.pill("Reload", func() bool { return false }, func() {
			m.act(func() error {
				m.shell.Deck().Browser().Reload()
				return nil
			})
		})
		ui.TextInput(draft).Placeholder("http://localhost:5173/").OnSubmit(func() {
			m.act(func() error { return m.shell.Deck().Browser().Navigate(draft.Peek()) })
		}).Label("Preview address").Style(s.Grow(1), s.MinWidth(0))
		for _, viewport := range deck.BrowserViewportValues() {
			vp := viewport
			m.pill(strings.ToUpper(string(vp[:1]))+string(vp[1:]), func() bool { return m.read().Deck().Browser().Viewport() == vp }, func() {
				m.act(func() error { return m.shell.Deck().Browser().SetViewport(vp) })
			})
		}
	})
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(16), s.Align(s.Center), s.Background(m.tok("bgCanvas"))).Children(func() {
		ui.Column().Label("Preview frame").Style(
			s.Width(func() s.Length {
				switch m.read().Deck().Browser().Viewport() {
				case deck.BrowserViewportMobile:
					return s.Px(220)
				case deck.BrowserViewportTablet:
					return s.Px(320)
				default:
					return s.Fill
				}
			}),
			s.Grow(1), s.Radius(10), s.Overflow(s.Clip), s.Background(m.tok("bgSurface")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		).Children(func() {
			ui.Row().Style(s.Height(28), s.Padding(0, 10), s.Gap(6), s.Background(m.tok("bgElevated"))).Children(func() {
				for i := 0; i < 3; i++ {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(m.tok("borderDefault")))
				}
				ui.Text(func() string { return m.read().Deck().Browser().URL() }).Style(metaText, s.Grow(1), s.TextColor(m.tok("textMuted")))
			})
			ui.Column().Style(s.Padding(18), s.Gap(12)).Children(func() {
				ui.Text("HoneyComb").Style(s.FontSize(20), s.FontWeight(s.Bold), s.TextColor(m.tok("accentHoney")))
				ui.Text("A multi-agent studio for planning, running and reviewing work.").Style(s.FontSize(13), s.TextColor(m.tok("textSecondary")))
				for _, width := range []float32{0.9, 0.75, 0.82, 0.6} {
					w := width
					ui.Box().Style(s.Width(s.Percent(w*100)), s.Height(10), s.Radius(5), s.Background(m.tok("bgElevated")))
				}
				ui.Text(func() string {
					return fmt.Sprintf("Reloaded %d times. The live page view arrives with the webview surface plugin.", m.read().Deck().Browser().Reloads())
				}).Style(metaText, s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			})
		})
	})
}

// surfacePlaceholder draws a surface whose native body lands later.
func (m *Model) surfacePlaceholder(tab deck.TabID) {
	title := string(tab)
	if t, ok := m.shell.Deck().Tab(tab); ok {
		title = t.Title
	}
	ui.Column().Style(s.Grow(1), s.Padding(24), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
		ui.Text("This surface is open in the deck. Its live content streams in once honeycombd is connected.").
			Style(s.FontSize(12), s.TextAlign(s.Center), s.TextColor(m.tok("textMuted")))
	})
}
