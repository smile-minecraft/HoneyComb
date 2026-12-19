package studio

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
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
// mode the editor shows, the active diff file and generation, and the theme.
type deckKey struct {
	tab      deck.TabID
	path     string
	mode     deck.EditorMode
	layout   deck.DiffLayout
	diffPath string
	diffGen  uint64
	root     string
	gen      uint64
	theme    string
	// font is the editor font the code and diff views draw with, carried in
	// the key so a zoom or font change remakes them instead of the pane
	// reading the settings in its own body.
	font editor.Font
}

// inlinePreviewKey is what remakes the inline preview of the files pane: the
// previewed file, the theme and the editor font.
type inlinePreviewKey struct {
	path  string
	theme string
	font  editor.Font
}

// deckView draws the right-hand deck from deck.Deck: the tab strip with the
// open-a-surface menu, and the files tree, the editor and diff viewer, the
// preview and the other surfaces.
func (m *Model) deckView() {
	surfaceMenu := m.surfaceMenuOpen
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
	key := deckKey{tab: shell.Deck().Active(), root: m.ws.root, gen: pal.Generation, theme: pal.ThemeID, font: m.editorFont()}
	if key.tab == deck.TabEditor {
		key.path = shell.Deck().Editor().Path()
		key.mode = shell.Deck().Editor().Mode()
		key.layout = shell.Deck().Editor().DiffLayout()
		key.diffPath = m.files.diffPath
		key.diffGen = m.files.diffGen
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
		ui.Text("OPEN A SURFACE").Style(m.sectionLabel(), s.Padding(6, 8), s.TextColor(m.tok("textMuted")))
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
				ui.Text(entry.Title).Style(m.bodyText(), s.FontSize(12), s.Grow(1), s.TextColor(m.tok("textPrimary")))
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
		case deck.TabPullRequest:
			m.pullRequestPane()
		case deck.TabLinkedItems:
			m.linkedItemsPane()
		case deck.TabDevice:
			m.devicePane()
		case deck.TabSideChat:
			m.sideChatPane()
		default:
			if tab, ok := m.shell.Deck().Tab(key.tab); ok && tab.Plugin {
				m.pluginSurfacePane(tab)
				return
			}
			m.surfacePlaceholder(key.tab)
		}
	})
}

// filesPane draws the worktree tree and the inline preview below it.
func (m *Model) filesPane() {
	ui.ScrollView().Label("Files tree").Style(s.Grow(1), s.Basis(0), s.MinHeight(0), s.Padding(6, 6)).Children(func() {
		ui.Dynamic(func() {
			shell := m.read()
			if m.ws.treeErr != "" {
				ui.Text("Could not scan project files: "+m.ws.treeErr).Style(m.metaText(), s.SingleLine(false), s.Padding(8), s.TextColor(m.tok("signalRed")))
			}
			selected := shell.Deck().Files().Selected()
			rows := shell.Deck().Files().Rows()
			if len(rows) == 0 && m.ws.treeErr == "" {
				ui.Text("No files in this workspace.").Style(m.metaText(), s.Padding(10), s.TextColor(m.tok("textMuted")))
				return
			}
			for _, row := range rows {
				m.fileRow(row, row.Path == selected)
			}
		})
	})
	ui.Column().Style(s.Grow(1), s.Basis(0), s.MinHeight(0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.DynamicOn(func() inlinePreviewKey {
			shell := m.read()
			theme := m.pal.Get().ThemeID
			preview, ok := shell.Deck().InlinePreview()
			if !ok {
				return inlinePreviewKey{theme: theme, font: m.editorFont()}
			}
			return inlinePreviewKey{path: preview.Path, theme: theme, font: m.editorFont()}
		}, func(key inlinePreviewKey) {
			path := key.path
			if path == "" {
				ui.Text("Select a file to preview it here. Double-click opens the editor.").Style(m.metaText(), s.Padding(14), s.TextColor(m.tok("textMuted")))
				return
			}
			ui.Row().Style(s.Height(30), s.Padding(0, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
				ui.Text(path).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
				if workspace.PreviewKindFor(path, "") != workspace.PreviewText {
					m.pill("Preview", func() bool { return false }, func() {
						m.act(func() error {
							if err := m.shell.Deck().Activate(deck.TabBrowser); err != nil {
								return err
							}
							m.navigatePreview(path)
							return nil
						})
					}).Label("Preview file in Browser")
				}
				m.pill("Open", func() bool { return false }, func() {
					m.act(func() error {
						m.openFileInEditor(path)
						_, err := m.shell.Deck().FileActivate(path)
						return err
					})
				})
			})
			pal := m.pal.Peek()
			state := m.files.codeState(path, pal.EditorTheme(pal.UITheme(), m.shell.TokenRules()))
			state.Font = key.font
			editor.View(state).Style(s.Grow(1), s.Width(s.Fill))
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
			if !row.IsDir {
				m.openFileInEditor(path)
			}
			_, err := m.shell.Deck().FileClick(path)
			return err
		})
	}).OnPointer(func(e ui.PointerEvent) {
		if e.Kind == ui.PointerPress && e.Clicks == 2 && !row.IsDir {
			m.act(func() error {
				m.openFileInEditor(path)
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
		ui.Text(row.Name).Style(m.bodyText(), s.FontSize(12), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(color)))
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
			if title == "" {
				title = "No changes"
			}
		} else if title == "" {
			title = "No file selected"
		}
		ui.Text(title).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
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
		if len(m.ws.changed) > 0 {
			ui.ScrollView().Label("Changed files").Style(
				s.Height(36), s.NoShrink(true), s.Padding(4, 10),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
			).Children(func() {
				ui.Row().Style(s.Gap(6)).Children(func() {
					for _, entry := range m.ws.changed {
						p := entry.Path
						active := p == m.files.diffPath
						label := entry.Status.Badge() + " " + filepath.Base(p)
						m.pill(label, func() bool { return active }, func() {
							m.selectDiff(p)
							m.refresh()
						}).Label("Diff " + p)
					}
				})
			})
		}
		if m.ws.diffErr != "" {
			ui.Text("Could not load diff: "+m.ws.diffErr).Style(m.metaText(), s.SingleLine(false), s.Padding(12), s.TextColor(m.tok("signalRed")))
			return
		}
		if m.files.diffPath == "" {
			ui.Column().Style(s.Grow(1), s.Padding(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("No uncommitted changes in this workspace.").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			})
			return
		}
		diff := m.files.diffState(key.layout, theme)
		diff.Font = key.font
		ui.Text(func() string {
			added, deleted := diff.Stats()
			return fmt.Sprintf("+%d  -%d", added, deleted)
		}).Style(m.metaText(), s.Padding(6, 12), s.TextColor(m.tok("textMuted")))
		editor.DiffView(diff).Label("Diff viewer").Style(s.Grow(1), s.Width(s.Fill))
		return
	}
	if key.path == "" {
		ui.Column().Style(s.Grow(1), s.Padding(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text("Select a file from the Files tab to open it here.").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		})
		return
	}
	state := m.files.codeState(key.path, theme)
	state.Font = key.font
	editor.View(state).Label("Code editor").Style(s.Grow(1), s.Width(s.Fill))
}

// browserPane draws the preview surface: the address bar, reload, quick project
// document shortcuts, the viewport switch, and a native Markdown/HTML preview.
func (m *Model) browserPane() {
	initialAddr := m.shell.Deck().Browser().URL()
	if m.ws.preview.Source != "" {
		initialAddr = m.ws.preview.Source
	}
	draft := ui.NewSignal(initialAddr)
	ui.Row().Style(s.Height(44), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		m.pill("Reload", func() bool { return false }, func() {
			addr := strings.TrimSpace(draft.Peek())
			m.act(func() error {
				m.shell.Deck().Browser().Reload()
				if addr != "" && addr != "about:blank" {
					m.navigatePreview(addr)
				}
				return nil
			})
		})
		ui.TextInput(draft).Placeholder("http://localhost:5173/ or README.md").OnSubmit(func() {
			m.navigatePreview(draft.Peek())
		}).Label("Preview address").Style(s.Grow(1), s.MinWidth(0))
		for _, viewport := range deck.BrowserViewportValues() {
			vp := viewport
			m.pill(strings.ToUpper(string(vp[:1]))+string(vp[1:]), func() bool { return m.read().Deck().Browser().Viewport() == vp }, func() {
				m.act(func() error { return m.shell.Deck().Browser().SetViewport(vp) })
			})
		}
	})
	docs := m.previewDocFiles()
	if len(docs) > 0 {
		ui.Row().Style(
			s.Height(34), s.NoShrink(true), s.Padding(0, 10), s.Gap(6),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			ui.Text("Docs:").Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			ui.ScrollView().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(6)).Children(func() {
					for _, doc := range docs {
						p := doc
						m.pill(filepath.Base(p), func() bool {
							m.read()
							return m.ws.preview.Source == p
						}, func() {
							draft.Set(p)
							m.navigatePreview(p)
						}).Label("Preview " + p)
					}
				})
			})
		})
	}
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
			s.Grow(1), s.MinHeight(0), s.Radius(10), s.Overflow(s.Clip), s.Background(m.tok("bgSurface")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		).Children(func() {
			ui.Row().Style(s.Height(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(m.tok("bgElevated"))).Children(func() {
				for i := 0; i < 3; i++ {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(m.tok("borderDefault")))
				}
				ui.Text(func() string {
					m.read()
					if m.ws.preview.Source != "" {
						return m.ws.preview.Source
					}
					return m.shell.Deck().Browser().URL()
				}).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
			})
			ui.ScrollView().Label("Preview document").Style(s.Grow(1), s.MinHeight(0), s.Padding(16)).Children(func() {
				ui.Dynamic(func() {
					m.read()
					m.pal.Get()
					if m.ws.loading {
						ui.Text("Loading preview...").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
						return
					}
					if m.ws.prevErr != "" {
						ui.Column().Style(
							s.Padding(12), s.Radius(8), s.Gap(4),
							s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("signalRed")),
						).Children(func() {
							ui.Text("Preview unavailable").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok("signalRed")))
							ui.Text(m.ws.prevErr).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
						})
						return
					}
					if m.ws.preview.Markdown != "" {
						ui.Row().Style(s.Gap(8), s.Padding(0, 0, 8, 0)).Children(func() {
							if m.ws.preview.Title != "" {
								ui.Text(m.ws.preview.Title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
							}
							ui.Text(strings.ToUpper(string(m.ws.preview.Kind))).Style(
								m.metaText(), s.Padding(2, 6), s.Radius(4),
								s.Background(m.tok("bgElevated")), s.TextColor(m.tok("accentHoney")),
							)
							if m.ws.preview.Status > 0 {
								ui.Text(fmt.Sprintf("HTTP %d", m.ws.preview.Status)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
							}
						})
						m.markdownView(m.ws.preview.Markdown)
						return
					}
					ui.Column().Style(s.Gap(10)).Children(func() {
						ui.Text("HoneyComb").Style(s.FontSize(20), s.FontWeight(s.Bold), s.TextColor(m.tok("accentHoney")))
						ui.Text("Native Markdown and HTML preview for loopback dev servers and project files.").Style(s.FontSize(13), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
						ui.Text(fmt.Sprintf("Enter a loopback URL (http://localhost:...) or a project file path (such as README.md). Reloaded %d times.", m.shell.Deck().Browser().Reloads())).
							Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
					})
				})
			})
		})
	})
}

// pullRequestPane draws the GitHub pull request list and review controls for
// the active project root.
func (m *Model) pullRequestPane() {
	if !m.ws.prLoaded && !m.ws.prBusy {
		m.loadPullRequests()
	}
	ui.Row().Style(
		s.Height(40), s.NoShrink(true), s.Padding(0, 12), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Text("Pull Requests").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.Grow(1), s.TextColor(m.tok("textPrimary")))
		m.pill("Refresh", func() bool { return false }, func() {
			m.loadPullRequests()
			m.refresh()
		}).Label("Refresh pull requests")
	})
	ui.ScrollView().Label("Pull requests list").Style(s.Grow(1), s.MinHeight(0), s.Padding(10)).Children(func() {
		ui.Dynamic(func() {
			shell := m.read()
			if m.ws.prBusy {
				ui.Text("Loading pull requests via gh...").Style(m.metaText(), s.Padding(8), s.TextColor(m.tok("textMuted")))
				return
			}
			if m.ws.prErr != nil {
				ui.Column().Style(
					s.Padding(10), s.Radius(8), s.Gap(4),
					s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
				).Children(func() {
					ui.Text("Pull requests unavailable").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
					ui.Text(m.ws.prErr.Error()).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
				})
				return
			}
			if len(m.ws.prs) == 0 {
				ui.Text("No open pull requests in this repository.").Style(m.metaText(), s.Padding(8), s.TextColor(m.tok("textMuted")))
				return
			}
			selectedNum := shell.Deck().PullRequests().Number()
			ui.Column().Style(s.Gap(8)).Children(func() {
				for _, item := range m.ws.prs {
					pr := item
					selected := pr.Number == selectedNum
					card := ui.Column().Label(fmt.Sprintf("PR #%d %s", pr.Number, pr.Title)).Style(
						s.Padding(10), s.Gap(4), s.Radius(8), s.Cursor(s.CursorPointer),
						s.Background(func() s.Color {
							if selected {
								return m.pal.Get().Active
							}
							return m.pal.Get().Elevated
						}),
						s.BorderWidth(1),
						s.BorderColor(func() s.Color {
							if selected {
								return m.pal.Get().Honey
							}
							return m.pal.Get().Hairline
						}),
					).OnClick(func() {
						m.act(func() error {
							return m.shell.Deck().PullRequests().Load(pr.Number, pr.Title)
						})
					})
					card.Children(func() {
						ui.Row().Style(s.Gap(8)).Children(func() {
							ui.Text(fmt.Sprintf("#%d", pr.Number)).Style(m.metaText(), s.Font("monospace"), s.FontWeight(s.Bold), s.TextColor(m.tok("accentHoney")))
							ui.Text(pr.Title).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
							ui.Text(workspace.PRStatusLabel(pr)).Style(
								m.metaText(), s.Padding(2, 6), s.Radius(4),
								s.Background(m.tok("bgSurface")), s.TextColor(m.tok("statusReview")),
							)
						})
						ui.Row().Style(s.Gap(10)).Children(func() {
							ui.Text(pr.HeadRefName+" -> "+pr.BaseRefName).Style(m.metaText(), s.Font("monospace"), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
							if pr.Author.Login != "" {
								ui.Text("@"+pr.Author.Login).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
							}
							ui.Text(fmt.Sprintf("+%d -%d", pr.Additions, pr.Deletions)).Style(m.metaText(), s.Font("monospace"), s.TextColor(m.tok("textMuted")))
						})
						if selected {
							ui.Row().Style(s.Gap(6), s.Padding(4, 0, 0, 0)).Children(func() {
								ui.Text("Local review: "+string(shell.Deck().PullRequests().Status())).Style(m.metaText(), s.Grow(1), s.TextColor(m.tok("textSecondary")))
								m.pill("Approve", func() bool { return shell.Deck().PullRequests().Status() == deck.PullRequestApproved }, func() {
									m.act(func() error { return m.shell.Deck().PullRequests().Approve() })
								})
								m.pill("Request changes", func() bool { return shell.Deck().PullRequests().ChangesRequested() }, func() {
									m.act(func() error { return m.shell.Deck().PullRequests().RequestChanges() })
								})
								if pr.URL != "" && ui.SafeToOpen(pr.URL) {
									ui.Link("Open", pr.URL).Style(m.metaText(), s.TextColor(m.tok("accentHoney")))
								}
							})
						}
					})
				}
			})
		})
	})
}

// linkedItemsPane lists the project's work items and jumps to any item in the
// Hex Map on click.
func (m *Model) linkedItemsPane() {
	ui.Row().Style(
		s.Height(40), s.NoShrink(true), s.Padding(0, 12), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Text("Linked Items").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
	})
	ui.ScrollView().Label("Linked items").Style(s.Grow(1), s.MinHeight(0), s.Padding(10)).Children(func() {
		ui.Dynamic(func() {
			shell := m.read()
			cols := shell.Stage().Kanban().Columns()
			var items []protocol.WorkItem
			for _, col := range cols {
				for _, card := range col.Cards {
					items = append(items, card.Item)
				}
			}
			if len(items) == 0 {
				ui.Text("No work items in the active project.").Style(m.metaText(), s.Padding(8), s.TextColor(m.tok("textMuted")))
				return
			}
			ui.Column().Style(s.Gap(6)).Children(func() {
				for _, it := range items {
					item := it
					row := ui.Row().Label(item.Title).Style(
						s.Padding(8, 10), s.Gap(8), s.Radius(7), s.Cursor(s.CursorPointer),
						s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
					).OnClick(func() {
						m.act(func() error {
							_, err := m.shell.LocateInHexMap(item.ID)
							return err
						})
					})
					m.hoverFill(row, 7)
					row.Children(func() {
						ui.Text(string(item.Status)).Style(m.metaText(), s.Font("monospace"), s.TextColor(m.tok("accentHoney")))
						ui.Text(item.Title).Style(s.FontSize(12), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
						if item.Owner != "" {
							ui.Text(item.Owner).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
						}
					})
				}
			})
		})
	})
}

// devicePane draws the local simulator/emulator mirror controls.
func (m *Model) devicePane() {
	appDraft := ui.NewSignal("com.example.honeycomb")
	ui.Column().Style(s.Grow(1), s.Padding(14), s.Gap(10)).Children(func() {
		ui.Text("Device Mirror").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
		ui.Dynamic(func() {
			dev := m.read().Deck().Device()
			ui.Column().Style(
				s.Padding(12), s.Gap(6), s.Radius(8),
				s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
			).Children(func() {
				ui.Text(fmt.Sprintf("%s (%s)", dev.Name(), strings.ToUpper(string(dev.Platform())))).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(m.tok("textPrimary")))
				ui.Text("Phase: "+string(dev.Phase())).Style(m.metaText(), s.TextColor(m.tok("accentHoney")))
				if dev.AppID() != "" {
					ui.Text("Running app: "+dev.AppID()).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
				}
			})
		})
		ui.Row().Style(s.Gap(8)).Children(func() {
			m.pill("Boot", func() bool { return m.read().Deck().Device().Phase() != deck.DevicePhaseOffline }, func() {
				m.act(func() error {
					m.shell.Deck().Device().Boot()
					return nil
				})
			})
			m.pill("Shutdown", func() bool { return m.read().Deck().Device().Phase() == deck.DevicePhaseOffline }, func() {
				m.act(func() error {
					m.shell.Deck().Device().Shutdown()
					return nil
				})
			})
		})
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.TextInput(appDraft).Placeholder("Bundle or package ID").Label("App ID").Style(s.Grow(1))
			m.pill("Launch", func() bool { return false }, func() {
				m.act(func() error {
					return m.shell.Deck().Device().Launch(appDraft.Peek())
				})
			})
		})
	})
}

// sideChatPane draws a compact side conversation view over the active session.
func (m *Model) sideChatPane() {
	draft := ui.NewSignal("")
	ui.Row().Style(
		s.Height(40), s.NoShrink(true), s.Padding(0, 12), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Text("Side Chat").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
	})
	ui.ScrollView().Label("Side chat messages").Style(s.Grow(1), s.MinHeight(0), s.Padding(12)).Children(func() {
		ui.Dynamic(func() {
			messages := m.read().Stage().Conversation().Messages()
			if len(messages) == 0 {
				ui.Text("Select a session in the sidebar to view and send messages.").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				return
			}
			ui.Column().Style(s.Gap(8)).Children(func() {
				for _, msg := range messages {
					ui.Column().Style(
						s.Padding(8, 10), s.Gap(3), s.Radius(8),
						s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
					).Children(func() {
						ui.Text(msg.Author).Style(m.metaText(), s.FontWeight(s.Semibold), s.TextColor(m.tok("accentHoney")))
						ui.Text(msg.Text).Style(s.FontSize(12), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
					})
				}
			})
		})
	})
	ui.Row().Style(s.Padding(8, 10), s.Gap(8), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.TextInput(draft).Placeholder("Quick message...").OnSubmit(func() {
			text := draft.Peek()
			draft.Set("")
			m.sendMessage(text)
			m.refresh()
		}).Label("Side chat input").Style(s.Grow(1))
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
