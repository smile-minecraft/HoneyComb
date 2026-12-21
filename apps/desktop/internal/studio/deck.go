package studio

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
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
	// The data mode a window reports moves while the window is open - a daemon
	// attaches and the window turns live - and the demo workspace artifacts
	// follow it whether or not the deck is folded to its rail. The sync
	// therefore sits in a reactive scope of its own at the top of the deck view,
	// outside the folded-away content and ahead of the strip it changes: a live
	// deck never shows demo data, and a collapsed deck whose window turned live
	// has already let them go when it opens again.
	ui.Dynamic(func() {
		m.read()
		m.syncDeckArtifacts()
	})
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
//
// A tab gives way to the strip instead of pushing the tabs beside it out of the
// deck: it shrinks and its title truncates, so the tabs the strip holds stay
// visible, clear of the open-a-surface and hide controls and clickable however
// long their titles are and however wide the typeface draws them.
func (m *Model) deckTab(tab deck.Tab, active bool) {
	id := tab.ID
	el := ui.Row().Label(tab.Title).Style(
		s.Height(30), s.Padding(0, 6), s.Gap(3), s.Radius(7), s.Cursor(s.CursorPointer),
		// A tab shrinks down to its icon and the padding around it, and no
		// further, so the icon is never painted outside the tab it belongs to.
		s.Shrink(1), s.MinWidth(26),
		s.Background(func() s.Color {
			if active {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() {
		m.act(func() error { return m.shell.Deck().Activate(id) })
		m.noteIntellectFocus(id)
	})
	m.hoverFill(el, 7)
	el.Children(func() {
		color := "textMuted"
		if active {
			color = "textPrimary"
		}
		if tab.Ephemeral {
			m.ephemeralTabMark(color)
		} else {
			m.iconView(string(tab.Icon), 14, color)
		}
		ui.Text(tab.Title).Style(
			s.FontSize(12), s.NoWrap(true), s.MaxLines(1), s.Shrink(1), s.MinWidth(0), s.TextColor(m.tok(color)),
		)
		// The tier 0 hint of the deck is a quiet dot on the tab the finding
		// addresses. It never opens the tab and never takes it away from the
		// user: the daemon asked for nothing louder.
		if m.deckTabHintDot(tab, active) {
			m.deckHintDot()
		}
		if tab.Pinned {
			ui.Text("PIN").Style(
				s.Font("monospace"), s.FontSize(9), s.NoWrap(true), s.NoShrink(true), s.TextColor(m.tok(color)),
			)
		}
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
		if m.mode == ModeDemo {
			// The demo workspace has no host to stream surfaces, so its Open a
			// surface menu offers the release gates surface the demo host
			// opened, the way a live menu offers the plugin surfaces mounted on
			// it.
			row := ui.Row().Label("Open release gates surface").Style(s.Height(30), s.Padding(0, 8), s.Gap(10), s.Radius(6), s.Cursor(s.CursorPointer)).
				OnClick(func() {
					open.Set(false)
					m.openDemoSurface()
				})
			m.hoverFill(row, 6)
			row.Children(func() {
				ui.Text("Release gates surface").Style(m.bodyText(), s.FontSize(12), s.Grow(1), s.TextColor(m.tok("textPrimary")))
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
			if tab, ok := m.shell.Deck().Tab(key.tab); ok {
				switch {
				case tab.Ephemeral:
					m.ephemeralSurfacePane(tab)
					return
				case tab.Plugin:
					m.pluginSurfacePane(tab)
					return
				}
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
	m.watchIntellectTextInput(draft)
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
			m.watchIntellectTextInput(appDraft)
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
	m.watchIntellectTextInput(draft)
	ui.Row().Style(
		s.Height(40), s.NoShrink(true), s.Padding(0, 12), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Text("Side Chat").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
	})
	ui.ScrollView().Label("Side chat messages").Style(s.Grow(1), s.MinHeight(0), s.Padding(12)).Children(func() {
		ui.Dynamic(func() {
			messages := m.read().Stage().Conversation().Messages()
			cards := m.read().Deck().SideChatCards()
			if len(messages) == 0 && len(cards) == 0 {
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
				for _, card := range cards {
					m.sideChatCard(card)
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

// deckArtifactRegistry holds the render state of the GenUI artifacts of every
// Studio window, keyed by the window model. The deck view layer keeps it beside
// the model because the Model type is shared with the other view layers and
// carries no deck state of its own.
//
// The component state of an artifact is not kept here: the deck, the Side Chat
// surface and the main transcript all read the window's one GenUIStateStore, so
// one artifact id has one state wherever it shows and a form draft or a decision
// made in the transcript is the one a deck surface of the same card reads.
var deckArtifactRegistry sync.Map // map[*Model]*deckArtifacts

// deckArtifacts is the render state of the GenUI artifacts one window hosts:
// the ephemeral surfaces an agent opened and the compact cards of the Side Chat
// surface.
type deckArtifacts struct {
	// mu guards the render slots below. Where the window's component state store
	// is locked too, its lock is the inner one: mu is taken first and the
	// store's lock inside it, never the other way round.
	mu    sync.Mutex
	views map[string]*deckArtifactView
	// requestSeq numbers the action events the window dispatched, so every
	// request id is unique.
	requestSeq int
}

// deckArtifactView is the rendered form of one artifact revision: the view of
// its tree at the theme generation and the decision generation it was built
// for, the failure of the last rebuild and the line naming the last action the
// artifact dispatched.
//
// The decision generation is part of the key because an approval decision is
// component state, not a revision: the deck reads the same GenUIStateStore the
// transcript reads, so a decision taken on one host has to repaint the other
// without the host moving the artifact to a new revision.
type deckArtifactView struct {
	view      *pluginui.View
	revision  int
	themeGen  uint64
	decisions uint64
	err       string
	lastEvent string
}

// deckArtifactFrame is one frame's snapshot of an artifact: the view to paint,
// the rebuild failure to report beside it and the last dispatched action line.
type deckArtifactFrame struct {
	view      *pluginui.View
	err       string
	lastEvent string
}

// deckArtifactState returns the render state of the window's deck artifacts,
// creating it on first use.
func (m *Model) deckArtifactState() *deckArtifacts {
	if existing, ok := deckArtifactRegistry.Load(m); ok {
		return existing.(*deckArtifacts)
	}
	state := &deckArtifacts{views: make(map[string]*deckArtifactView)}
	actual, _ := deckArtifactRegistry.LoadOrStore(m, state)
	return actual.(*deckArtifacts)
}

// syncDeckArtifacts keeps the deck artifacts in step with the data mode the
// window reports: the deck owns the seed and retire rule of the demo workspace
// artifacts, and this layer drops the render slots and the component state of
// whatever the switch retired.
func (m *Model) syncDeckArtifacts() *deckArtifacts {
	state := m.deckArtifactState()
	if m.shell.Deck().SyncDemoWorkspace(m.mode == ModeDemo) {
		m.pruneDeckArtifacts(state)
	}
	return state
}

// pruneDeckArtifacts drops the render slots and the component state of every
// artifact the deck no longer hosts, so a retired surface leaves nothing behind
// for the next frame to paint.
func (m *Model) pruneDeckArtifacts(state *deckArtifacts) {
	d := m.shell.Deck()
	state.mu.Lock()
	stale := make([]string, 0, len(state.views))
	for id := range state.views {
		if _, hosted := d.Artifact(id); !hosted {
			stale = append(stale, id)
			delete(state.views, id)
		}
	}
	state.mu.Unlock()
	for _, id := range stale {
		m.forgetGenUIArtifactState(id)
	}
}

// deckArtifactRender returns the view to paint for one artifact, rebuilding it
// when the artifact revision or the theme generation moved. A rebuild that
// fails keeps the last view it could paint and reports the error beside it, so
// a broken revision degrades the surface instead of blanking it.
func (m *Model) deckArtifactRender(state *deckArtifacts, artifact protocol.UIArtifact) deckArtifactFrame {
	gen := m.shell.ThemeGeneration()
	// The decision generation is the second half of the cache key, and the
	// contract it holds is: every write to a decision in the shared GenUIStateStore
	// must be followed by m.stream.bumpDecisions(), whether the write came from
	// this host, the Side Chat card, the transcript inline card or an overlay.
	// A decision is component state and not a revision, so an approval decided
	// on one host never moves the artifact to a new revision: without the bump
	// the other hosts keep painting the stale decision from this cache, which
	// is exactly what one shared store is meant to stop.
	decisions := m.stream.decisionGeneration()
	state.mu.Lock()
	defer state.mu.Unlock()
	entry, ok := state.views[artifact.ID]
	if !ok {
		entry = &deckArtifactView{}
		state.views[artifact.ID] = entry
	}
	if entry.revision == artifact.Revision && entry.themeGen == gen && entry.decisions == decisions {
		return deckArtifactFrame{view: entry.view, err: entry.err, lastEvent: entry.lastEvent}
	}
	renderer := pluginui.NewRenderer(pluginui.NewPaletteResolver(m.shell.ActivePalette()))
	view, err := pluginui.NewView(renderer, artifact.Tree)
	if err != nil {
		// The failure belongs to the revision and the theme it was built for:
		// it is recorded with them, so a revision that does not build is
		// reported once and not rebuilt on every frame until the artifact or
		// the theme moves again.
		entry.revision = artifact.Revision
		entry.themeGen = gen
		entry.decisions = decisions
		entry.err = err.Error()
		return deckArtifactFrame{view: entry.view, err: entry.err, lastEvent: entry.lastEvent}
	}
	entry.view = view
	entry.revision = artifact.Revision
	entry.themeGen = gen
	entry.decisions = decisions
	entry.err = ""
	// Only the component state of the nodes this revision still paints stays:
	// a pruned draft belongs to a node the artifact dropped.
	m.genuiState.Prune(artifact.ID, genuiTreeIDs(view.Root()))
	return deckArtifactFrame{view: entry.view, err: entry.err, lastEvent: entry.lastEvent}
}

// setDeckArtifactEvent records the line naming the last action one artifact
// dispatched, so the surface reports the outcome of the round trip.
func (m *Model) setDeckArtifactEvent(state *deckArtifacts, artifactID, line string) {
	state.mu.Lock()
	defer state.mu.Unlock()
	entry, ok := state.views[artifactID]
	if !ok {
		entry = &deckArtifactView{}
		state.views[artifactID] = entry
	}
	entry.lastEvent = line
}

// forgetDeckArtifact drops the render slot and the component state of an
// artifact the deck no longer hosts. An artifact another view still shows - a
// Side Chat card, or a tab that outlived the action that called this - keeps
// what it renders, so the hosted check is the one pruneDeckArtifacts makes.
func (m *Model) forgetDeckArtifact(state *deckArtifacts, artifactID string) {
	if _, hosted := m.shell.Deck().Artifact(artifactID); hosted {
		return
	}
	state.mu.Lock()
	delete(state.views, artifactID)
	state.mu.Unlock()
	m.forgetGenUIArtifactState(artifactID)
}

// nextDeckRequestID mints the idempotency key of one action event: the host
// resolves a request id once, so a retry of the same event is safe and a second
// click of the same control is a new request.
func (m *Model) nextDeckRequestID(state *deckArtifacts, artifactID string) string {
	state.mu.Lock()
	defer state.mu.Unlock()
	state.requestSeq++
	return fmt.Sprintf("deck-%s-%d-%d", artifactID, m.now().UTC().UnixNano(), state.requestSeq)
}

// ephemeralTabMark draws the tab marker of an agent-opened surface: a hairline
// square, the one shape in the strip that says the tab is not a static surface.
// A plugin surface tab keeps its own contributed icon instead.
func (m *Model) ephemeralTabMark(color string) {
	ui.Box().Style(
		s.Width(8), s.Height(8), s.NoShrink(true), s.Radius(2),
		s.BorderWidth(1.5), s.BorderColor(m.tok(color)),
	)
}

// ephemeralSurfacePane renders one agent-opened GenUI surface inside the deck:
// the header that names the surface family, its pin state and the pin and close
// controls, and the artifact tree through the shared GenUI renderer at surface
// density.
//
// The surface reads the artifact the deck holds, never a copy of its own, so a
// patch applied to the artifact repaints it on the frame that follows.
func (m *Model) ephemeralSurfacePane(tab deck.Tab) {
	artifactID := tab.ArtifactID
	state := m.deckArtifactState()
	// The header reads the tab the deck holds now every frame, so a pin the
	// user just set shows on the next frame instead of waiting for the tab
	// strip to change the pane it keys on.
	ui.Dynamic(func() {
		m.read()
		m.pal.Get()
		current, ok := m.shell.Deck().Tab(tab.ID)
		if !ok {
			return
		}
		ui.Row().Style(
			s.Height(40), s.NoShrink(true), s.Padding(0, 12), s.Gap(8),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			ui.Text(current.Title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
			ui.Text("AGENT SURFACE").Style(m.metaText(), s.Font("monospace"), s.TextColor(m.tok("textMuted")))
			if m.mode == ModeDemo {
				ui.Text("DEMO").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			}
			if current.Pinned {
				ui.Text("PINNED").Style(m.metaText(), s.Font("monospace"), s.TextColor(m.tok("textPrimary")))
			}
			pinLabel := "Pin"
			if current.Pinned {
				pinLabel = "Unpin"
			}
			pinned := current.Pinned
			m.pill(pinLabel, func() bool { return m.read().Deck().IsPinned(current.ID) }, func() {
				m.act(func() error { return m.shell.Deck().PinEphemeralSurface(artifactID, !pinned) })
				// A pin is one of the guards an automatic follow waits for, so
				// the follow the pin held back is retried as soon as it is
				// lifted, and a fresh pin takes its effect at once.
				m.evaluateIntellect()
			}).Label("Pin ephemeral surface")
			closeLabel := "Close"
			if current.Pinned {
				closeLabel = "Close pinned"
			}
			m.pill(closeLabel, func() bool { return false }, func() {
				m.closeEphemeralSurface(artifactID, pinned)
			}).Label("Close ephemeral surface")
		})
	})
	ui.ScrollView().Label("Ephemeral surface").Style(s.Grow(1), s.MinHeight(0), s.Padding(12)).Children(func() {
		ui.Dynamic(func() {
			m.read()
			m.pal.Get()
			artifact, ok := m.shell.Deck().Artifact(artifactID)
			if !ok {
				ui.Text("This surface is closed.").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				return
			}
			frame := m.deckArtifactRender(state, artifact)
			if frame.err != "" {
				m.deckArtifactError("GenUI surface error", frame.err)
			}
			if frame.view != nil {
				render := m.newGenUIRender(artifact.ID, genuiDensitySurface, m.genuiState.Artifact(artifact.ID), m.deckArtifactDispatch(state, artifact))
				render.node(frame.view.Root())
			}
			if frame.lastEvent != "" {
				ui.Text("Last event: "+frame.lastEvent).Style(m.metaText(), s.Padding(8, 0, 0, 0), s.TextColor(m.tok("textMuted")))
			}
		})
	})
}

// sideChatCard renders one compact GenUI card of the Side Chat surface: the
// artifact title, the marker of its compact density, and the artifact tree
// through the shared renderer at compact density. The card paints the artifact
// the deck holds and dispatches through the same pipeline, so answering it here
// answers the artifact wherever else it shows.
func (m *Model) sideChatCard(card deck.SideChatCard) {
	artifact := card.Artifact
	state := m.deckArtifactState()
	ui.Column().Label(artifact.Title+" card").Style(
		s.Padding(8, 10), s.Gap(6), s.Radius(8),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Text(artifact.Title).Style(m.metaText(), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
			ui.Text("COMPACT").Style(s.Font("monospace"), s.FontSize(9), s.TextColor(m.tok("textMuted")))
		})
		frame := m.deckArtifactRender(state, artifact)
		if frame.err != "" {
			m.deckArtifactError("GenUI card error", frame.err)
		}
		if frame.view != nil {
			render := m.newGenUIRender(artifact.ID, genuiDensityCompact, m.genuiState.Artifact(artifact.ID), m.deckArtifactDispatch(state, artifact))
			render.node(frame.view.Root())
		}
		if frame.lastEvent != "" {
			ui.Text("Last event: "+frame.lastEvent).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		}
	})
}

// deckArtifactError draws the failure of one artifact rebuild beside the view
// it could not replace.
func (m *Model) deckArtifactError(heading, detail string) {
	ui.Column().Style(
		s.Padding(10), s.Radius(8), s.Gap(4),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("signalRed")),
	).Children(func() {
		ui.Text(heading).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok("signalRed")))
		ui.Text(detail).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
	})
}

// deckArtifactDispatch routes the actions the shared GenUI renderer raised on a
// deck artifact into the window's action pipeline: live mode turns the action
// into the protocol event the host resolves through genui.dispatchAction, demo
// mode answers it locally. The optimistic lock of the component state is held
// across the round trip and released by settle inside the async apply, never by
// a defer here, so a second click can not overtake the first one.
func (m *Model) deckArtifactDispatch(state *deckArtifacts, artifact protocol.UIArtifact) func(genuiAction) {
	return func(action genuiAction) {
		store := m.genuiState.Artifact(artifact.ID)
		scope := genuiActionScope(action)
		if !store.Begin(scope) {
			return
		}
		// settle releases the lock and rolls the optimistic decision back only
		// when the host refused the action, so an approval it refused can be
		// decided again instead of staying frozen on the local decision.
		settle := func(err error) {
			if err != nil {
				if approvalID := strings.TrimSpace(action.ApprovalID); approvalID != "" {
					store.ClearDecision(approvalID)
				}
			}
			store.End(scope)
			// The action may have previewed an approval decision in the shared
			// store, so every host of the artifact rebuilds on the next frame.
			m.stream.bumpDecisions()
		}
		// The decision the renderer previewed before dispatching is already in
		// the shared store: the card repaints it now instead of waiting for the
		// host to answer.
		m.stream.bumpDecisions()
		line := fmt.Sprintf("%s %s (%s)", action.Kind, action.NodeID, action.ActionID)
		if m.mode != ModeLive || m.live.link == nil {
			m.setDeckArtifactEvent(state, artifact.ID, line+" - demo")
			settle(nil)
			m.refresh()
			return
		}
		event, err := m.deckActionEvent(state, artifact, action)
		if err != nil {
			m.setDeckArtifactEvent(state, artifact.ID, line+" - "+err.Error())
			settle(err)
			m.refresh()
			return
		}
		link := m.live.link
		m.async(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
			defer cancel()
			ack, err := link.DispatchGenUIAction(ctx, event)
			return func() {
				if err != nil {
					m.setDeckArtifactEvent(state, artifact.ID, line+" - "+err.Error())
				} else {
					m.setDeckArtifactEvent(state, artifact.ID, fmt.Sprintf("%s - %s", line, ack.Status))
				}
				settle(err)
				m.refresh()
			}
		})
	}
}

// deckActionEvent turns one interaction of a deck artifact into the protocol
// event the host accepts. The target comes from the artifact's resolved
// actions, the closed set the host binds when it serves the artifact, so an
// action the artifact never resolved can not be forged into a navigation or an
// approval decision.
func (m *Model) deckActionEvent(state *deckArtifacts, artifact protocol.UIArtifact, action genuiAction) (protocol.UIActionEvent, error) {
	actionID := strings.TrimSpace(action.ActionID)
	if actionID == "" {
		return protocol.UIActionEvent{}, fmt.Errorf("node %s raised an action without an action id", action.NodeID)
	}
	target, resolved := deckActionTarget(artifact, actionID)
	if !resolved {
		return protocol.UIActionEvent{}, fmt.Errorf("artifact %s resolved no target for action %s", artifact.ID, actionID)
	}
	event := protocol.UIActionEvent{
		RequestID:       m.nextDeckRequestID(state, artifact.ID),
		ArtifactID:      artifact.ID,
		ArtifactVersion: artifact.Revision,
		NodeID:          action.NodeID,
		ActionID:        actionID,
		Target:          target,
		Values:          action.Values,
		Actor:           "desktop",
		Timestamp:       m.now().UTC(),
	}
	if err := event.Validate(); err != nil {
		return protocol.UIActionEvent{}, err
	}
	return event, nil
}

// deckActionTarget resolves the action target the artifact bound to actionID.
func deckActionTarget(artifact protocol.UIArtifact, actionID string) (protocol.UIActionTarget, bool) {
	for _, resolved := range artifact.ResolvedActions {
		if strings.TrimSpace(resolved.ActionID) != actionID || !resolved.Target.IsValid() {
			continue
		}
		return resolved.Target, true
	}
	return "", false
}

// OpenDeckArtifact opens one agent-owned GenUI artifact as an ephemeral
// surface of the deck and repaints the window. It is the entry the artifact
// feed of the host drives: the deck keeps the artifact, so every view of it
// follows the revisions and the patches that arrive later.
func (m *Model) OpenDeckArtifact(artifact protocol.UIArtifact) error {
	return m.deckAct(func() error {
		_, err := m.shell.Deck().OpenEphemeralSurface(artifact)
		return err
	})
}

// ApplyDeckArtifactPatch applies one incremental GenUI patch to an artifact the
// deck hosts and repaints the window, so the surface and any Side Chat card of
// the artifact show the patched tree on the frame after the call. A rejected
// patch leaves the artifact on the revision the window already paints.
//
// The deck applies the patch to the revision it hosts as it stands. It does
// not check the base revision the patch was computed against, so the caller
// must confirm that the deck is still on that base before it hands the patch
// over.
func (m *Model) ApplyDeckArtifactPatch(artifactID string, patch protocol.UIPatch) error {
	return m.deckAct(func() error {
		_, err := m.shell.Deck().ApplyArtifactPatch(artifactID, patch)
		return err
	})
}

// ShareSideChatCard gives the Side Chat surface a compact card of one inline
// GenUI artifact and repaints the window. Sharing the card is the deck taking
// the artifact over from the feed, so every revision the host streams for it
// from then on lands on the card the same way it lands on the transcript's
// inline card.
//
// The deck claim raised here is what keeps the card following the stream, and
// it is the marker that has to go when the user closes the card: a close entry
// added later must call m.genui.DropDeckClaim, or the next revision the host
// streams puts the closed card back.
func (m *Model) ShareSideChatCard(artifact protocol.UIArtifact) error {
	if err := m.deckAct(func() error { return m.shell.Deck().ShareSideChatCard(artifact) }); err != nil {
		return err
	}
	m.genui.ClaimDeckArtifact(artifact.ID)
	return nil
}

// AutoCloseEphemeralSurface retires one ephemeral surface without the user asking,
// as a TTL expiry or a finished agent turn does. A pinned surface is refused
// and stays open: only the user closes what they pinned.
func (m *Model) AutoCloseEphemeralSurface(artifactID string) error {
	state := m.deckArtifactState()
	if err := m.deckAct(func() error {
		if err := m.shell.Deck().AutoCloseEphemeralSurface(artifactID); err != nil {
			return err
		}
		m.forgetDeckArtifact(state, artifactID)
		return nil
	}); err != nil {
		return err
	}
	m.releaseDeckArtifactOnHost(artifactID)
	return nil
}

// closeEphemeralSurface closes one ephemeral surface on the user's request: the
// deck drops the tab and the artifact with its component state, and in live
// mode the host is told to retire the artifact too. Demo mode never calls the
// host.
func (m *Model) closeEphemeralSurface(artifactID string, confirmed bool) {
	state := m.deckArtifactState()
	if err := m.deckAct(func() error {
		if err := m.shell.Deck().CloseEphemeralSurface(artifactID, confirmed); err != nil {
			return err
		}
		m.forgetDeckArtifact(state, artifactID)
		return nil
	}); err != nil {
		return
	}
	m.releaseDeckArtifactOnHost(artifactID)
}

// deckAct runs one deck action that reports failure to its caller: it records
// the error in the status line the way act does, refreshes every binding that
// reads the shell, and hands the error back so the entry can skip the follow-up
// work a refused action must not trigger.
func (m *Model) deckAct(action func() error) error {
	if m.surfaceMenuOpen != nil && m.surfaceMenuOpen.Peek() {
		m.surfaceMenuOpen.Set(false)
	}
	err := action()
	if err != nil {
		m.status.Set(err.Error())
	} else {
		m.status.Set("")
	}
	m.syncSelection()
	m.refresh()
	return err
}

// releaseDeckArtifactOnHost tells the host to release one artifact the deck
// retired, so it stops serving a surface the window dropped. Demo mode never
// calls the host.
func (m *Model) releaseDeckArtifactOnHost(artifactID string) {
	if m.mode != ModeLive || m.live.link == nil {
		return
	}
	if _, hosted := m.shell.Deck().Artifact(artifactID); hosted {
		// The deck still renders the artifact somewhere, so the host keeps it.
		return
	}
	link := m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		_, err := link.CloseGenUISurface(ctx, artifactID)
		return func() {
			if err != nil {
				m.status.Set("Close surface failed: " + err.Error())
			}
			m.refresh()
		}
	})
}
