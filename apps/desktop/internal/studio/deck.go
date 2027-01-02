package studio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// workspaceImageAsset caches one decoded workspace image so repainting the
// Files inline preview or Editor image viewer never decodes bytes again.
type workspaceImageAsset struct {
	path       string
	meta       workspace.ImageMeta
	data       []byte
	preview    *ui.Bitmap
	big        *ui.Bitmap
	svg        *ui.SVG
	problem    string
	problemKey string
}

// deckBuffers holds the texts the deck editor and diff viewer show: the demo
// texts, or files read from the project root on first use.
type deckBuffers struct {
	root     string
	contents map[string]string
	images   map[string]*workspaceImageAsset
	diffPath string
	diffOld  string
	diffNew  string
	// gen counts changes of the shown texts, so a viewer is remade for them.
	gen uint64
	// unreadable holds the paths whose text is the reason they could not be
	// read, which is nothing to edit.
	unreadable map[string]bool
}

// fileEdit is one file open for editing. It outlives the pane that shows it, so
// turning to another file or tab keeps the text, the carets and the undo steps.
type fileEdit struct {
	state *editor.State
	// disk is the text the file held when it was last read or saved.
	disk string
	// gen counts the times the file was read anew, so the pane is remade then
	// and not while the person types.
	gen uint64
	// problem is why the last save did not land, and conflict whether that was
	// a file that changed on disk.
	problem  string
	conflict bool
}

// openEdits holds the files open for editing by project folder. It is kept
// outside the workspace state, which a project switch drops, so text that was
// not saved is there again when the project is opened again.
var openEdits = struct {
	sync.Mutex
	roots map[string]map[string]*fileEdit
}{roots: map[string]map[string]*fileEdit{}}

// edit is the open edit of a file, nil when it has none.
func (b *deckBuffers) edit(path string) *fileEdit {
	openEdits.Lock()
	defer openEdits.Unlock()
	return openEdits.roots[b.root][path]
}

func (b *deckBuffers) setEdit(path string, edit *fileEdit) {
	openEdits.Lock()
	defer openEdits.Unlock()
	if edit == nil {
		delete(openEdits.roots[b.root], path)
		return
	}
	if openEdits.roots[b.root] == nil {
		openEdits.roots[b.root] = map[string]*fileEdit{}
	}
	openEdits.roots[b.root][path] = edit
}

// unsaved reports whether a file holds text that is not on disk.
func (b *deckBuffers) unsaved(path string) bool {
	edit := b.edit(path)
	return edit != nil && edit.state.Buffer.Modified()
}

// unsavedEdits lists the files of a folder with text that is not on disk.
func unsavedEdits(root string) []string {
	openEdits.Lock()
	defer openEdits.Unlock()
	var paths []string
	for path, edit := range openEdits.roots[root] {
		if edit.state.Buffer.Modified() {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

// dropEdits forgets the open edits of a folder that was removed on purpose.
func dropEdits(root string) {
	openEdits.Lock()
	defer openEdits.Unlock()
	delete(openEdits.roots, root)
}

// editable reports whether the editor may change a file: a text file of a real
// folder that could be read whole.
func (b *deckBuffers) editable(path string) bool {
	if b.root == "" || path == "" || workspace.IsImagePath(path) {
		return false
	}
	text := b.text(path)
	return !b.unreadable[path] && utf8.ValidString(text)
}

// editGen is the generation of the text the code view shows. A file that
// changed on disk replaces the text of an editor nobody typed in; text that was
// not saved stays, and the save tells about the change.
func (b *deckBuffers) editGen(path string) uint64 {
	edit := b.edit(path)
	if edit == nil {
		return b.gen
	}
	disk := b.text(path)
	if disk == edit.disk || edit.state.Buffer.Modified() {
		return edit.gen
	}
	if !b.editable(path) {
		b.setEdit(path, nil)
		return b.gen
	}
	edit.state.Buffer.Reset(disk)
	edit.disk, edit.problem, edit.conflict = disk, "", false
	edit.gen++
	return edit.gen
}

// editState is the editor over one file, kept while the file stays open.
func (b *deckBuffers) editState(path string, theme *editor.Theme) *editor.State {
	edit := b.edit(path)
	if edit == nil {
		if !b.editable(path) {
			return b.codeState(path, theme)
		}
		state := b.codeState(path, theme)
		state.ReadOnly = false
		edit = &fileEdit{state: state, disk: b.text(path), gen: b.gen}
		b.setEdit(path, edit)
	}
	edit.state.Theme = theme
	return edit.state
}

// save writes the open edit of a file to disk. force writes over a file that
// changed there since it was read.
func (b *deckBuffers) save(path string, force bool) error {
	edit := b.edit(path)
	if edit == nil || !edit.state.Buffer.Modified() && !force {
		return nil
	}
	// WriteTo keeps the line ending every line of the file had.
	var text strings.Builder
	if _, err := edit.state.Buffer.WriteTo(&text); err != nil {
		return err
	}
	expected := &edit.disk
	if force {
		expected = nil
	}
	if err := workspace.WriteText(b.root, path, text.String(), expected); err != nil {
		return err
	}
	edit.state.Buffer.MarkSaved()
	edit.disk, edit.problem, edit.conflict = text.String(), "", false
	b.contents[path] = edit.disk
	delete(b.unreadable, path)
	return nil
}

// text reports the contents of one file, reading it from the project root
// the first time it is shown.
func (b *deckBuffers) text(path string) string {
	if workspace.IsImagePath(path) && !workspace.IsSVGPath(path) {
		return ""
	}
	if text, ok := b.contents[path]; ok {
		return text
	}
	if b.root == "" {
		return ""
	}
	text, err := workspace.ReadText(b.root, path)
	if b.unreadable == nil {
		b.unreadable = map[string]bool{}
	}
	delete(b.unreadable, path)
	if err != nil {
		b.unreadable[path] = true
		text = "// " + path + ": " + err.Error() + "\n"
	}
	b.contents[path] = text
	return text
}

// image reads, decodes and caches one workspace image within b.root.
func (b *deckBuffers) image(rel string) *workspaceImageAsset {
	if b.images != nil {
		if cached, ok := b.images[rel]; ok {
			return cached
		}
	} else {
		b.images = map[string]*workspaceImageAsset{}
	}
	asset := &workspaceImageAsset{path: rel}
	if b.root == "" {
		if raw, ok := b.contents[rel]; ok && workspace.IsSVGPath(rel) {
			data := []byte(raw)
			asset.data = data
			asset.meta = workspace.ImageMeta{Path: rel, Bytes: len(data), Format: "svg", SVG: true}
			if parsed, err := ui.ParseSVG(data); err == nil {
				asset.svg = parsed
				w, h := parsed.Size()
				if w > 0 && h > 0 {
					asset.meta.Width, asset.meta.Height = int(w), int(h)
				}
			} else {
				asset.problemKey = "Could not render SVG image."
			}
			b.images[rel] = asset
			return asset
		}
		asset.problemKey = "No project folder open."
		b.images[rel] = asset
		return asset
	}
	data, meta, err := workspace.ReadImageInfo(b.root, rel, workspace.DefaultMaxImageBytes)
	if err != nil {
		asset.problem = err.Error()
		b.images[rel] = asset
		return asset
	}
	asset.data = data
	asset.meta = meta
	if meta.SVG {
		parsed, parseErr := ui.ParseSVG(data)
		if parseErr != nil {
			asset.problemKey = "Could not render SVG image."
		} else {
			asset.svg = parsed
			if asset.meta.Width <= 0 || asset.meta.Height <= 0 {
				w, h := parsed.Size()
				if w > 0 && h > 0 {
					asset.meta.Width, asset.meta.Height = int(w), int(h)
				}
			}
		}
		b.images[rel] = asset
		return asset
	}
	preview := decodeWorkspaceBitmap(data, previewImageSide)
	if preview == nil {
		asset.problemKey = "Could not decode image."
	} else {
		asset.preview = preview
		if asset.meta.Width <= 0 || asset.meta.Height <= 0 {
			w, h := preview.Size()
			asset.meta.Width, asset.meta.Height = w, h
		}
	}
	b.images[rel] = asset
	return asset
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
	text := b.text(path)
	buf := editor.NewBuffer(text)
	buf.SetLanguage(languageForText(path, text))
	return &editor.State{Buffer: buf, ReadOnly: true, SoftWrap: true, Theme: theme, Label: path}
}

// diffState makes the diff viewer state of the demo change.
func (b *deckBuffers) diffState(layout deck.DiffLayout, theme *editor.Theme) *editor.DiffState {
	language := languageForPath(b.diffPath)
	before, after := editor.NewBuffer(b.diffOld), editor.NewBuffer(b.diffNew)
	before.SetLanguage(language)
	after.SetLanguage(language)
	state := &editor.DiffState{Old: before, New: after, Wrap: true, Theme: theme}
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
	textGen  uint64
	// signIn is the added account whose sign-in terminal the panel shows
	// instead of the terminal the person uses, empty when there is none: the
	// sign-in end has to remake the pane, which a refresh alone does not.
	signIn string
	root   string
	gen    uint64
	theme  string
	// font is the editor font the code and diff views draw with, carried in
	// the key so a font change remakes them instead of the pane
	// reading the settings in its own body.
	font editor.Font
	// term names the terminal tab the terminal panel shows.
	term string
	// gone is why the folder the deck shows cannot be read any more. A pane
	// says so instead of keeping what it read from a folder that is not there,
	// and starts over once the folder is back.
	gone string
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
	m.worktreePanelView()
	surfaceMenu := m.surfaceMenuOpen
	tb := ui.Current().TitleBar()
	ui.Column().Label("Workspace deck").Hidden(func() bool { return m.read().DeckHidden() || m.newConversationOpen() }).Style(
		s.Width(func() s.Length { return s.Px(float32(m.read().Layout().DeckWidth)) }),
		s.Height(s.Fill), s.NoShrink(true),
		s.Background(m.tok("bgDeck")), s.BorderWidth(0, 0, 0, 1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().DragWindow().Style(
			s.Height(stage.HeaderHeight), s.NoShrink(true), s.Gap(4), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				right := float32(8)
				if inset := tb.Get(); inset.Right > 0 {
					right += inset.Right
				}
				return s.Padding(0, right, 0, 8)
			}),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			tabRow().Label("Deck tabs").Style(s.Height(s.Fill), s.Gap(4), s.Align(s.Center), s.Grow(1), s.MinWidth(0), s.Overflow(s.ClipX)).Children(func() {
				ui.Dynamic(func() {
					shell := m.read()
					active := shell.Deck().Active()
					for _, tab := range shell.Deck().Tabs() {
						id := tab.ID
						m.deckTab(tab, id == active)
					}
				})
			})
			m.iconButton("plus", "Open a surface", surfaceMenu.Get, func() { surfaceMenu.Set(!surfaceMenu.Peek()) })
		})
		ui.Box().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(m.deckContentKey, func(key deckKey) {
				m.deckContent(key)
			})
			ui.Show(surfaceMenu.Get, func() {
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
	if m.signIn != nil {
		key.signIn = m.signIn.account
	}
	if key.tab == deck.TabEditor {
		key.path = shell.Deck().Editor().Path()
		key.mode = shell.Deck().Editor().Mode()
		key.layout = shell.Deck().Editor().DiffLayout()
		key.diffPath = m.files.diffPath
		key.textGen = m.files.gen
		if key.mode == deck.EditorModeCode {
			key.textGen = m.files.editGen(key.path)
			key.diffPath = ""
		}
	}
	if key.tab == deck.TabTerminal {
		key.term = m.terminalTabShown()
	}
	if key.tab != deck.TabBrowser {
		// The browser keeps its page, and says it in the preview itself.
		key.gone = m.worktreeMissingReason()
	}
	return key
}

// deckTabChromeWidth is what a tab spends on its padding, the icon and the gap
// between the icon and the title; deckTabCloseWidth is what the close control
// of the tab takes beside that; deckTabTitleMinWidth is the narrowest a title is
// allowed to get: room for a couple of letters and the ellipsis that says the
// rest is cut.
const (
	deckTabChromeWidth   = 16 + 14 + 5
	deckTabCloseWidth    = 5 + 14
	deckTabTitleMinWidth = 20
)

// deckTab draws one tab of the strip.
//
// A tab gives way to the strip instead of pushing the tabs beside it out of the
// deck: it shrinks and its title truncates, so the tabs the strip holds stay
// visible, clear of the open-a-surface and hide controls and clickable however
// long their titles are and however wide the typeface draws them.
func (m *Model) deckTab(tab deck.Tab, active bool) {
	id := tab.ID
	el := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label(func() string { return m.t(tab.Title) }).Tooltip(m.tDyn(tab.Title)).Style(
		s.Height(32), s.Padding(0, 8), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Radius(cornerControl), s.Overflow(s.Clip),
		// A tab shrinks down to its icon and the padding around it, and no
		// further, so the icon is never painted outside the tab it belongs to.
		s.Shrink(1), s.MinWidth(0),
		jellyRowMotion(),
	).OnClick(func() {
		m.clearInspector()
		m.act(func() error { return m.shell.Deck().Activate(id) })
		m.noteIntellectFocus(id)
	})
	insetRing(el)
	// A tab closes from its own control or from its context menu. A pointer
	// that cannot find the small ×, and a person who reaches the strip with a
	// keyboard or a screen reader, both close the tab it names from here.
	if !tab.Pinned {
		el.ContextMenu(func(menu *ui.Menu) {
			menu.Item(m.t("Close tab")).OnClick(func() { m.closeDeckTab(tab) })
		})
	}
	if active {
		el.Style(
			s.Shrink(0), s.MaxWidth(s.Percent(48)), s.Background(m.tok("bgSurface")),
			s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()),
			m.jellyChipShadow(),
		)
	} else {
		// A tab the deck is not on shares what the strip holds evenly with the
		// tabs beside it, so a long title never takes the room a short one
		// needs to stay readable.
		el.Style(s.Grow(1), s.Basis(0))
		m.hoverFill(el, cornerControl)
	}
	el.Children(func() {
		color := "textSecondary"
		if active {
			color = "textPrimary"
		}
		if tab.Ephemeral {
			m.ephemeralTabMark(color)
		} else {
			m.iconView(string(tab.Icon), 14, color)
		}
		ui.Text(m.tDyn(tab.Title)).Style(
			m.uiText(12, s.SingleLine(true), s.Shrink(1), s.MinWidth(0)), s.TextColor(m.tok(color)),
		).TooltipTruncated()
		// The tier 0 hint of the deck is a quiet dot on the tab the finding
		// addresses. It never opens the tab and never takes it away from the
		// user: the daemon asked for nothing louder.
		if m.deckTabHintDot(tab, active) {
			m.deckHintDot()
		}
		// The close control belongs to the tab on screen: a tab the strip
		// shrinks to keep the rest of the deck visible gives its width to its
		// title first, so a crowded strip still says which tab is which.
		if !tab.Pinned && active {
			closeTab := asButton(ui.Row()).Label(func() string { return m.tf("Close %s", m.t(tab.Title)) }).Tooltip(func() string { return m.tf("Close %s", m.t(tab.Title)) }).Style(s.Width(14), s.Height(24), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).OnClick(func() { m.closeDeckTab(tab) })
			closeTab.ContextMenu(func(menu *ui.Menu) {
				menu.Item(m.t("Close tab")).OnClick(func() { m.closeDeckTab(tab) })
			})
			closeTab.Children(func() { ui.Text("×").Style(m.uiText(15), s.TextColor(m.tok("textSecondary"))) })
		}
		if tab.Pinned {
			ui.Text(m.tDyn("Pinned")).Tooltip(m.tDyn("Pinned tab")).Style(
				m.uiText(10, s.SingleLine(true), s.NoShrink(true)), s.TextColor(m.tok(color)),
			)
		}
	})
}

// closeDeckTab closes one tab of the strip, whether it is a built-in surface or
// an ephemeral one the deck holds for an artifact.
func (m *Model) closeDeckTab(tab deck.Tab) {
	if tab.Ephemeral {
		m.closeEphemeralSurface(tab.ArtifactID, false)
		return
	}
	id := tab.ID
	m.act(func() error { return m.shell.Deck().CloseTab(id) })
}

// surfaceMenu draws the open-a-surface menu: every built-in and plugin surface
// with its key cap.
func (m *Model) surfaceMenu(open *ui.Signal[bool]) {
	ui.Column().Label("Surface menu").Style(
		s.Position(s.Absolute), s.Top(6), s.Right(10), s.Width(250), s.Padding(8, 0), s.Radius(cornerPanel),
		s.Background(m.tok("bgElevated")),
		m.panelShadow(),
		jellyPanelEnter(),
	).Children(func() {
		ui.Text(m.t("Open a surface")).Style(m.uiText(12, s.FontWeight(s.Semibold), s.SingleLine(true)), s.Padding(4, 14, 6, 14), s.TextColor(m.tok("textMuted")))
		for _, entry := range m.shell.Deck().Surfaces().Entries() {
			id := entry.ID
			row := asButton(ui.Row()).Label(entry.Title).Style(s.Height(34), s.Margin(1, 8), s.Padding(0, 10), s.Gap(10), s.Radius(cornerControl), s.Cursor(s.CursorPointer), jellyRowMotion()).
				OnClick(func() {
					open.Set(false)
					m.act(func() error {
						_, err := m.shell.Deck().OpenSurface(id)
						return err
					})
				})
			m.hoverFill(row, cornerControl)
			row.Children(func() {
				m.iconView(string(entry.Icon), 16, "textSecondary")
				ui.Text(m.tDyn(entry.Title)).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.Grow(1), s.TextColor(m.tok("textPrimary")))
				if entry.Shortcut != "" {
					ui.Text(entry.Shortcut).Style(
						m.codeText(10, s.SingleLine(true)), s.Padding(2, 7), s.Radius(cornerPill),
						s.Background(m.tok("bgActive")), s.TextColor(m.tok("textMuted")),
					)
				}
			})
		}
		if m.mode == ModeDemo {
			row := asButton(ui.Row()).Label("Open release gates surface").Style(s.Height(34), s.Margin(1, 8), s.Padding(0, 10), s.Gap(10), s.Radius(cornerControl), s.Cursor(s.CursorPointer), jellyRowMotion()).
				OnClick(func() {
					open.Set(false)
					m.openDemoSurface()
				})
			m.hoverFill(row, cornerControl)
			row.Children(func() {
				m.iconView("sparkles", 16, "accentHoney")
				ui.Text(m.tDyn("Release gates surface")).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.Grow(1), s.TextColor(m.tok("textPrimary")))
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
	size := ui.NewSignal(2)
	ui.Dynamic(func() {
		level := size.Get()

		m.worktreePanelEntry()
		ui.ScrollView().Label("Files tree").Style(s.Grow(1), s.Basis(0), s.MinHeight(0), s.Padding(8, 0)).Children(func() {
			ui.Dynamic(func() {
				shell := m.read()
				if reason := m.worktreeMissingReason(); reason != "" {
					ui.Text(m.tf("%s %s", fullSentence(reason), m.t("Nothing is shown from the project folder in its place."))).Style(m.metaText(), s.SingleLine(false), s.Padding(8, 16), s.TextColor(m.tok("signalRed")))
					return
				}
				if m.ws.treeErr != "" {
					ui.Text(func() string { return m.tf("Could not scan project files: %s", m.ws.treeErr) }).Style(m.metaText(), s.SingleLine(false), s.Padding(8, 16), s.TextColor(m.tok("signalRed")))
				}
				selected := shell.Deck().Files().Selected()
				rows := shell.Deck().Files().Rows()
				if len(rows) == 0 && m.ws.treeErr == "" {
					// A scan that has not landed yet is not an empty
					// workspace: say it is reading the folder instead.
					if m.ws.scanning && !m.ws.treeLoaded {
						ui.Text(m.tDyn("Scanning project files...")).Style(m.metaText(), s.Padding(10, 16), s.TextColor(m.tok("textMuted")))
						return
					}
					ui.Text(m.tDyn("No files in this workspace.")).Style(m.metaText(), s.Padding(10, 16), s.TextColor(m.tok("textMuted")))
					return
				}
				ui.Column().FocusGroup(ui.Vertical).Children(func() {
					for _, row := range rows {
						m.fileRow(row, row.Path == selected)
					}
				})
			})
		})
		ui.Column().Style(s.Grow(float32(level)/float32(4-level)), s.Basis(40), s.MinHeight(40), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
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
					ui.Text(m.tDyn("Select a file to preview it here. Double-click opens the editor.")).Style(m.metaText(), s.Padding(14), s.TextColor(m.tok("textMuted")))
					return
				}
				ui.Row().Style(s.MinHeight(40), s.Align(s.Center), s.Background(m.tok("bgSurface")), s.Padding(4, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
					extraButtons := 1
					if workspace.IsImagePath(path) {
						extraButtons = 2
					} else if kind := workspace.PreviewKindFor(path, ""); kind != workspace.PreviewText && kind != workspace.PreviewImage {
						extraButtons = 2
					}
					ui.Text(func() string {
						deckW := float32(m.read().Layout().DeckWidth)
						avail := deckW - 24 - float32(extraButtons)*66 - 104
						charW := max(6.0, m.codeFontSize(11)*0.62)
						budget := int(avail / charW)
						if budget < 14 {
							budget = 14
						}
						return middleTruncatePath(path, budget)
					}).Tooltip(path).Style(m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
					if workspace.IsImagePath(path) {
						m.deckActionButton("Expand", func() {
							m.openWorkspaceImageLightbox(path, m.files.image(path))
						}).Label("Expand image")
					} else if kind := workspace.PreviewKindFor(path, ""); kind != workspace.PreviewText && kind != workspace.PreviewImage {
						m.deckActionButton("Preview", func() {
							m.act(func() error {
								if err := m.shell.Deck().Activate(deck.TabBrowser); err != nil {
									return err
								}
								m.navigatePreview(path)
								return nil
							})
						}).Label("Preview file in Browser")
					}
					toggleIcon := "chevron-down"
					toggleTo := 0
					if level == 0 {
						toggleIcon = "chevron-up"
						toggleTo = 2
					}
					toggleBtn := asButton(ui.Row()).Label("Toggle preview").Tooltip(m.tDyn("Toggle preview")).Style(
						s.Width(26), s.Height(26), s.Radius(cornerControl), s.Align(s.Center), s.Justify(s.Center),
						s.NoShrink(true), s.Cursor(s.CursorPointer),
						s.Background(func() s.Color { return m.pal.Get().Text.Alpha(0.05) }),
						jellyButtonMotion(),
					).OnClick(func() { size.Set(toggleTo) })
					m.hoverFill(toggleBtn, cornerControl)
					toggleBtn.Children(func() { m.iconView(toggleIcon, 13, "textSecondary") })
					for _, control := range []struct {
						label, face string
						to          int
					}{{"Shrink preview", "minus", max(0, level-1)}, {"Grow preview", "plus", min(3, level+1)}} {
						ctrl := control
						btn := asButton(ui.Row()).Label(ctrl.label).Tooltip(ctrl.label).Style(
							s.Width(26), s.Height(26), s.Radius(cornerControl), s.Align(s.Center), s.Justify(s.Center),
							s.NoShrink(true), s.Cursor(s.CursorPointer),
							jellyButtonMotion(),
						).OnClick(func() { size.Set(ctrl.to) })
						m.hoverFill(btn, cornerControl)
						btn.Children(func() { m.iconView(ctrl.face, 16, "textSecondary") })
					}
					m.deckActionButton("Open", func() {
						m.act(func() error {
							m.openFileInEditor(path)
							_, err := m.shell.Deck().FileActivate(path)
							return err
						})
					})
				})
				if level == 0 {
					return
				}
				if workspace.IsImagePath(path) {
					m.workspaceImageView(path, true)
					return
				}
				pal := m.pal.Peek()
				state := m.files.codeState(path, pal.EditorTheme(pal.UITheme(), m.shell.TokenRules()))
				state.Font = key.font
				editor.View(state).Style(s.Grow(1), s.MinHeight(0), s.Margin(4, 8, 8, 0))
			})
		})
	})
}

// deckActionButton draws a compact preview-bar action with a crisp hairline
// border and subtle surface tint so its hit boundary reads clearly in dark and
// light themes.
func (m *Model) deckActionButton(label string, onClick func()) ui.Element {
	el := asButton(ui.Row()).Label(label).Style(
		s.MinHeight(28), s.Padding(3, 12), s.Radius(cornerPill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			pal := m.pal.Get()
			if pal.Dark {
				return pal.Text.Alpha(0.08)
			}
			return pal.Canvas
		}),
		jellyButtonMotion(),
	).OnClick(onClick)
	m.hoverFill(el, 14)
	el.Children(func() {
		ui.Text(m.tDyn(label)).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
	})
	return el
}

// middleTruncatePath shortens a workspace path from the middle (for example
// "apps/.../studio/view.go") so the filename and extension always stay visible
// even when the deck narrows.
func middleTruncatePath(path string, maxChars int) string {
	runes := []rune(path)
	if maxChars <= 0 || len(runes) <= maxChars {
		return path
	}
	const ellipsis = "…"
	sep := "/"
	if !strings.Contains(path, "/") && strings.Contains(path, "\\") {
		sep = "\\"
	}
	parts := strings.Split(path, sep)
	if len(parts) >= 3 {
		first := parts[0]
		last := parts[len(parts)-1]
		// Prefer keeping first segment + ellipsis + parent/file.
		if len(parts) >= 4 {
			tail := parts[len(parts)-2] + sep + last
			cand := first + sep + ellipsis + sep + tail
			if len([]rune(cand)) <= maxChars {
				return cand
			}
		}
		cand := first + sep + ellipsis + sep + last
		if len([]rune(cand)) <= maxChars {
			return cand
		}
		shortTail := ellipsis + sep + last
		if len([]rune(shortTail)) <= maxChars {
			return shortTail
		}
	}
	if maxChars <= 3 {
		return string(runes[len(runes)-maxChars:])
	}
	// Preserve the trailing filename and extension as much as possible.
	keepTail := max(1, (maxChars*2)/3)
	keepHead := maxChars - keepTail - 1
	if keepHead < 1 {
		return ellipsis + string(runes[len(runes)-(maxChars-1):])
	}
	return string(runes[:keepHead]) + ellipsis + string(runes[len(runes)-keepTail:])
}

// fileRow draws one tree row: a click previews, a double click opens.
func (m *Model) fileRow(row deck.FileRow, selected bool) {
	path := row.Path
	depth := min(row.Depth, 10)
	el := asButton(ui.Row()).Label(row.Name).Style(
		s.MinHeight(30), s.Margin(1, 6), s.Align(s.Center), s.Padding(0, 10, 0, float32(10+depth*12)), s.Gap(6), s.Radius(cornerControl), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if selected {
				pal := m.pal.Get()
				return pal.Honey.Alpha(0.14).Over(pal.Active)
			}
			return s.Transparent
		}),
		jellyRowMotion(),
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
	insetRing(el)
	m.fileRowMenu(el, row)
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		if p.Pressed() {
			p.Fill(r, pal.Active, cornerControl)
		} else if p.Hovered() {
			p.Fill(r, pal.Hover, cornerControl)
		}
		if depth > 0 {
			guide := pal.Text.Alpha(0.06)
			if !pal.Dark {
				guide = pal.Text.Alpha(0.09)
			}
			for d := 0; d < depth; d++ {
				x := r.X + float32(12+d*12+6)
				p.Fill(ui.Rect{X: x, Y: r.Y, W: 1, H: r.H}, guide, 0)
			}
		}
	})
	if row.IsDir {
		el.Expanded(row.Expanded)
	}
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
		ui.Text(row.Name).Tooltip(path).Style(m.uiText(12, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(color)))
		if !row.IsDir && m.files.unsaved(path) {
			ui.Box().Label(m.t("Unsaved changes")).Tooltip(m.tDyn("Unsaved changes")).Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(99), s.Background(m.tok("accentHoney")))
		}
		if row.Badge != "" {
			ui.Text(row.Badge).Style(m.codeText(11, s.SingleLine(true)), s.MinWidth(16), s.NoShrink(true), s.TextAlign(s.Center), s.FontWeight(s.Bold), s.TextColor(m.tok(string(row.Token))))
		}
	})
}

// fileRowMenu gives one row of the Files tree its context menu: the path the
// row shows, the path it stands for on disk, and the file manager showing
// that path.
func (m *Model) fileRowMenu(el ui.Element, row deck.FileRow) {
	path := row.Path
	abs := m.deckAbsPath(path)
	el.ContextMenu(func(menu *ui.Menu) {
		menu.Item(m.t("Copy path")).OnClick(func() { m.copyDeckPath(path) })
		full := menu.Item(m.t("Copy full path")).Disabled(abs == "")
		if abs != "" {
			full.OnClick(func() { m.copyDeckPath(abs) })
		}
		menu.Separator()
		reveal := menu.Item(m.t(revealFileName(runtime.GOOS))).Disabled(abs == "")
		if abs != "" {
			reveal.OnClick(func() { m.revealDeckPath(abs) })
		}
	})
}

// copyDeckPath puts a path on the clipboard and says in the status line what
// came of it, so a copy that fails is never quiet.
func (m *Model) copyDeckPath(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		m.status.Set(m.t("There is no path to copy."))
		return
	}
	if m.ctx == nil {
		m.status.Set(m.t("Could not copy the path: this window has no clipboard."))
		return
	}
	m.status.Set("")
	m.ctx.WriteClipboardThen(path, func(err error) {
		if err != nil {
			m.status.Set(m.tf("Could not copy the path: %s", err.Error()))
			return
		}
		m.status.Set(m.tf("Copied %s to the clipboard.", path))
	})
}

// deckAbsPath is the path a row of the Files tree stands for on disk, inside
// the folder of the open workspace: empty while the window has no folder of
// its own, so a row of the demo tree has nothing to show on this computer.
func (m *Model) deckAbsPath(path string) string {
	if m.ws == nil || m.ws.root == "" || strings.TrimSpace(path) == "" {
		return ""
	}
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(m.ws.root, filepath.FromSlash(path))
}

// revealDeckPath shows a path in the system's file manager, off the thread
// that draws the window: a file manager slow to start never stalls a frame,
// and one that fails says so in the status line.
func (m *Model) revealDeckPath(absPath string) {
	m.status.Set("")
	m.async(func() func() {
		err := deckRevealPath(absPath)
		return func() {
			if err != nil {
				m.status.Set(m.tf("Could not show %s in the file manager: %s", absPath, err.Error()))
			}
		}
	})
}

// deckRevealPath shows a path in the system's file manager. Tests replace it
// to see the path a menu item would show, without opening a window on the
// desk of whoever runs them.
var deckRevealPath = func(absPath string) error {
	_, err := revealInFileManager(absPath)
	return err
}

// revealTimeout bounds the ask made of the file manager: it answers as the
// file manager takes the path, so a long wait would prove nothing.
const revealTimeout = 10 * time.Second

// revealInFileManager asks the file manager of the system to show absPath and
// names the program it asked.
func revealInFileManager(absPath string) (string, error) {
	program, args, err := revealCommand(runtime.GOOS, absPath)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), revealTimeout)
	defer cancel()
	return program, exec.CommandContext(ctx, program, args...).Run()
}

// revealCommand is the program and the arguments that show absPath in the
// file manager of goos: Finder selects the path on macOS, Explorer on
// Windows, and the folder around the path opens elsewhere.
func revealCommand(goos, absPath string) (string, []string, error) {
	if strings.TrimSpace(absPath) == "" {
		return "", nil, fmt.Errorf("studio: no path to show in the file manager")
	}
	switch goos {
	case "darwin":
		return "open", []string{"-R", absPath}, nil
	case "windows":
		return "explorer", []string{"/select," + absPath}, nil
	default:
		dir := absPath
		if info, err := os.Stat(absPath); err != nil || !info.IsDir() {
			dir = filepath.Dir(absPath)
		}
		return "xdg-open", []string{dir}, nil
	}
}

// revealFileName is the menu item that shows a path in the file manager of
// goos, named as that system names it.
func revealFileName(goos string) string {
	switch goos {
	case "darwin":
		return "Reveal in Finder"
	case "windows":
		return "Show in Explorer"
	default:
		return "Show in Folder"
	}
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
		ui.Text(func() string {
			if !strings.Contains(title, "/") && !strings.Contains(title, "\\") {
				return title
			}
			deckW := float32(m.read().Layout().DeckWidth)
			avail := deckW - 300
			charW := max(6.0, m.codeFontSize(11)*0.62)
			budget := int(avail / charW)
			if budget < 14 {
				budget = 14
			}
			return middleTruncatePath(title, budget)
		}).Tooltip(title).Style(m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
		m.textButtonDyn(m.tDyn("Code"), func() bool { return key.mode == deck.EditorModeCode }, func() {
			m.act(func() error { return m.shell.Deck().Editor().SetMode(deck.EditorModeCode) })
		})
		m.textButtonDyn(m.tDyn("Diff"), func() bool { return key.mode == deck.EditorModeDiff }, func() {
			m.act(func() error { return m.shell.Deck().Editor().SetMode(deck.EditorModeDiff) })
		})
		if key.mode == deck.EditorModeDiff {
			// The pill names the layout on screen and switches to the other
			// one. It is an action, not a state of its own, so it never shows
			// as the active pill: the diff below says which layout is on.
			next := deck.DiffLayoutUnified
			label := "Split"
			if key.layout == deck.DiffLayoutUnified {
				next = deck.DiffLayoutSplit
				label = "Unified"
			}
			m.textButton(label, never, func() {
				m.act(func() error { return m.shell.Deck().Editor().SetDiffLayout(next) })
			}).Label("Toggle diff layout")
		}
		shown := key.path
		if key.mode == deck.EditorModeDiff {
			shown = m.files.diffPath
		}
		if shown != "" && m.ws.root != "" && key.gone == "" {
			m.iconButton("external-link", m.t("Open externally"), never, func() { m.openDeckFileExternally(shown) })
		}
	})
	if reason := m.worktreeMissingReason(); reason != "" {
		ui.Column().Style(s.Grow(1), s.Padding(24), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
			ui.Text(reason).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
			ui.Text(m.tDyn("Nothing is read from the project folder in its place.")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		})
		return
	}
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
						m.textButton(label, func() bool { return active }, func() {
							m.selectDiff(p)
							m.refresh()
						}).Label("Diff " + p)
					}
				})
			})
		}
		if m.ws.diffErr != "" {
			ui.Text(func() string { return m.tf("Could not load diff: %s", m.ws.diffErr) }).Style(m.metaText(), s.SingleLine(false), s.Padding(12), s.TextColor(m.tok("signalRed")))
			return
		}
		if m.files.diffPath == "" {
			ui.Column().Style(s.Grow(1), s.Padding(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(m.tDyn("No uncommitted changes in this workspace.")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			})
			return
		}
		if workspace.IsImagePath(m.files.diffPath) {
			ui.Column().Style(s.Grow(1), s.Padding(24), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(m.tDyn("Image file")).Style(m.uiText(13, s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary"))))
				ui.Text(filepath.Base(m.files.diffPath)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			})
			return
		}
		diff := m.files.diffState(key.layout, theme)
		diff.Font = key.font
		if added, deleted := diff.Stats(); added > 0 || deleted > 0 {
			ui.Text(fmt.Sprintf("+%d  -%d", added, deleted)).Style(m.metaText(), s.Padding(6, 12), s.TextColor(m.tok("textMuted")))
		} else {
			// A file the workspace holds no change for says so, instead of
			// leaving the viewer empty under the name of the file.
			ui.Text(m.tDyn("No uncommitted changes in this file.")).Style(m.metaText(), s.Padding(6, 12), s.TextColor(m.tok("textMuted")))
		}
		editor.DiffView(diff).Label("Diff viewer").Style(s.Grow(1), s.MinHeight(0), s.Margin(4, 8, 8, 0))
		return
	}
	if key.path == "" {
		ui.Column().Style(s.Grow(1), s.Padding(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(m.tDyn("Select a file from the Files tab to open it here.")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		})
		return
	}
	if workspace.IsImagePath(key.path) {
		m.workspaceImageView(key.path, false)
		return
	}
	state := m.files.editState(key.path, theme)
	state.Font = key.font
	if edit := m.files.edit(key.path); edit != nil {
		m.editorSaveRow(key.path, edit)
	}
	view := editor.View(state).Label("Code editor").Style(s.Grow(1), s.MinHeight(0), s.Margin(4, 8, 8, 0))
	if !state.ReadOnly {
		path := key.path
		// The editor has no command on this key, so it reaches the pane.
		view.OnKey(func(k ui.KeyEvent) bool {
			if k.Key != ui.KeyS || k.Mods != ui.Cmd {
				return false
			}
			m.saveDeckFile(path, false)
			return true
		})
	}
}

// editorSaveRow says whether the open file holds text that is not on disk and
// saves it. A file that changed on disk meanwhile is the person's to settle.
func (m *Model) editorSaveRow(path string, edit *fileEdit) {
	dirty := func() bool {
		m.rev.Get()
		edit.state.Version()
		return edit.state.Buffer.Modified()
	}
	ui.Row().Label("Editor file state").Style(s.MinHeight(38), s.NoShrink(true), s.Padding(4, 12), s.Gap(8), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(99), s.Background(func() s.Color {
			if dirty() {
				return m.tok("accentHoney")()
			}
			return m.tok("borderDefault")()
		}))
		ui.Text(func() string {
			if dirty() {
				return m.t("Unsaved changes")
			}
			return m.t("All changes saved")
		}).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
		m.textButtonDyn(m.tDyn("Save"), dirty, func() { m.saveDeckFile(path, false) }).Label(m.t("Save file")).
			Disabled(func() bool { return !dirty() })
	})
	ui.Dynamic(func() {
		m.read()
		if edit.problem == "" {
			return
		}
		ui.Row().Label("Save problem").Style(s.NoShrink(true), s.Padding(8, 12), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
			ui.Text(edit.problem).Style(m.metaText(), s.SingleLine(false), s.Grow(1), s.MinWidth(160), s.TextColor(m.tok("signalRed")))
			if !edit.conflict {
				return
			}
			m.textButtonDyn(m.tDyn("Reload from disk"), never, func() {
				m.files.setEdit(path, nil)
				delete(m.files.contents, path)
				m.files.gen++
				m.invalidateWorkspace()
				m.refresh()
			}).Label(m.t("Reload from disk"))
			m.textButtonDyn(m.tDyn("Overwrite"), never, func() { m.saveDeckFile(path, true) }).Label(m.t("Overwrite the file on disk"))
		})
	})
}

// saveDeckFile writes the open edit of a file of the shown folder to disk and
// reads what git makes of it.
func (m *Model) saveDeckFile(path string, force bool) {
	ws := m.ws
	if ws == nil || ws.root == "" || ws.gone {
		return
	}
	edit := ws.files.edit(path)
	if edit == nil {
		return
	}
	if err := ws.files.save(path, force); err != nil {
		edit.conflict = errors.Is(err, workspace.ErrChangedOnDisk)
		if edit.conflict {
			edit.problem = m.t("This file changed on disk after you opened it, so it was not saved. Reload it and lose your edits, or overwrite what is on disk.")
		} else {
			edit.problem = m.tf("Could not save %s: %s", path, strings.TrimPrefix(err.Error(), "workspace: "))
		}
		m.refresh()
		return
	}
	m.shell.Deck().SetFileContent(path, edit.disk)
	m.status.Set(m.tf("Saved %s.", path))
	if ws.files.diffPath == path {
		m.selectDiffFor(ws, path)
	}
	m.invalidateWorkspaceFor(ws)
	m.refresh()
}

// deckOpenExternally opens a file in the program the system keeps for it. Tests
// replace it, so none opens a window on the desk of whoever runs them.
var deckOpenExternally = workspace.OpenExternally

// openDeckFileExternally opens one file of the shown folder outside Studio, off
// the thread that draws the window.
func (m *Model) openDeckFileExternally(path string) {
	root := m.ws.root
	m.status.Set("")
	m.async(func() func() {
		err := deckOpenExternally(root, path)
		return func() {
			if err != nil {
				m.status.Set(m.tf("Could not open %s: %s", path, strings.TrimPrefix(err.Error(), "workspace: ")))
			}
		}
	})
}

// workspaceImageView renders a native raster or SVG preview for a workspace
// image file inside the Files inline preview or the Editor tab.
func (m *Model) workspaceImageView(rel string, compact bool) {
	asset := m.files.image(rel)
	name := filepath.Base(rel)
	pad := float32(16)
	if compact {
		pad = 10
	}
	ui.Column().Label("Image viewer").Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
	).Children(func() {
		ui.Box().Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(pad),
			s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip),
		).Children(func() {
			switch {
			case asset.problem != "" || asset.problemKey != "":
				ui.Text(func() string {
					if asset.problemKey != "" {
						return m.t(asset.problemKey)
					}
					return asset.problem
				}).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			case asset.svg != nil:
				asButton(ui.Box()).Label("Preview "+name).Tooltip(func() string { return m.tf("Open %s", name) }).Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				).OnClick(func() {
					m.openWorkspaceImageLightbox(rel, asset)
				}).Children(func() {
					ui.Image(asset.svg).Label(name).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
			case asset.preview != nil:
				asButton(ui.Box()).Label("Preview "+name).Tooltip(func() string { return m.tf("Open %s", name) }).Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				).OnClick(func() {
					m.openWorkspaceImageLightbox(rel, asset)
				}).Children(func() {
					ui.Image(asset.preview).Label(name).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
			default:
				ui.Text(m.tDyn("Could not decode image.")).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
			}
		})
		ui.Row().Label("Image metadata").Style(
			s.Height(30), s.NoShrink(true), s.Width(s.Fill), s.Padding(0, 12), s.Gap(12), s.Align(s.Center),
		).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Text(name).Style(m.metaText(), s.SingleLine(true), s.Shrink(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
				if dims := formatImageDimensions(asset.meta.Width, asset.meta.Height); dims != "" {
					ui.Text(dims).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
				if asset.meta.Bytes > 0 {
					ui.Text(humanSize(asset.meta.Bytes)).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
			})
			if !compact && asset.problem == "" && asset.problemKey == "" && (asset.preview != nil || asset.svg != nil) {
				m.textButtonDyn(m.tDyn("Expand"), func() bool { return false }, func() {
					m.openWorkspaceImageLightbox(rel, asset)
				}).Label("Expand image")
			}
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
		ui.Text(m.tDyn("Linked Items")).Style(m.uiText(13), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
	})
	ui.ScrollView().Label("Linked items").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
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
				ui.Text(m.tDyn("No work items in the active project.")).Style(m.metaText(), s.Padding(12), s.TextColor(m.tok("textMuted")))
				return
			}
			ui.Column().Children(func() {
				for _, it := range items {
					item := it
					row := asButton(ui.Row()).Label(item.Title).Style(
						s.Padding(9, 12), s.Gap(8), s.Cursor(s.CursorPointer),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
					).OnClick(func() {
						m.act(func() error {
							_, err := m.shell.LocateInHexMap(item.ID)
							return err
						})
					})
					m.hoverFill(row, 0)
					row.Children(func() {
						ui.Text(string(item.Status)).Style(m.codeText(11, s.SingleLine(true)), s.TextColor(m.tok("accentHoney")))
						ui.Text(item.Title).Style(m.uiText(12), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
						if item.Owner != "" {
							ui.Text(item.Owner).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
						}
					})
				}
			})
		})
	})
}

// devicePlatformLabel formats a simulator or emulator platform in normal case.
func devicePlatformLabel(platform deck.DevicePlatform) string {
	switch strings.ToLower(strings.TrimSpace(string(platform))) {
	case "ios":
		return "iOS"
	case "android":
		return "Android"
	case "macos":
		return "macOS"
	default:
		s := strings.TrimSpace(string(platform))
		if s == "" {
			return "Device"
		}
		return strings.ToUpper(s[:1]) + s[1:]
	}
}

// devicePane draws the local simulator/emulator mirror controls. A surface
// with no host behind it says why and keeps its controls disabled, so a click
// never claims a boot or a launch that no device took.
func (m *Model) devicePane() {
	appDraft := ui.NewSignal("com.example.honeycomb")
	ui.Column().Style(s.Grow(1), s.Padding(14), s.Gap(10)).Children(func() {
		ui.Text(m.tDyn("Device Mirror")).Style(m.uiText(14), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
		ui.Dynamic(func() {
			dev := m.read().Deck().Device()
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text(fmt.Sprintf("%s (%s)", dev.Name(), devicePlatformLabel(dev.Platform()))).Style(m.uiText(13), s.FontWeight(s.Medium), s.TextColor(m.tok("textPrimary")))
				ui.Text(func() string { return m.tf("Phase: %s", string(dev.Phase())) }).Style(m.metaText(), s.TextColor(m.tok("accentHoney")))
				if dev.AppID() != "" {
					ui.Text(func() string { return m.tf("Running app: %s", dev.AppID()) }).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
				}
				// Without a host behind the surface there is nothing to boot,
				// so the panel says why instead of offering controls that
				// would report a boot no device took.
				if reason := dev.Reason(); reason != "" {
					ui.Text(reason).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
				}
			})
		})
		ui.Row().Style(s.Gap(8)).Children(func() {
			m.textButtonDyn(m.tDyn("Boot"), never, func() {
				m.act(func() error { return m.shell.Deck().Device().Boot() })
			}).Disabled(func() bool { return !m.read().Deck().Device().CanBoot() })
			m.textButtonDyn(m.tDyn("Shutdown"), never, func() {
				m.act(func() error { return m.shell.Deck().Device().Shutdown() })
			}).Disabled(func() bool { return !m.read().Deck().Device().CanShutdown() })
		})
		ui.Row().Style(s.Gap(8)).Children(func() {
			m.watchIntellectTextInput(appDraft)
			ui.TextInput(appDraft).Placeholder(m.tDyn("Bundle or package ID")).Label("App ID").Style(s.Grow(1))
			m.textButtonDyn(m.tDyn("Launch"), never, func() {
				m.act(func() error { return m.shell.Deck().Device().Launch(appDraft.Peek()) })
			}).Disabled(func() bool { return !m.read().Deck().Device().CanLaunch() })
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
		ui.Text(m.tDyn("Side Chat")).Style(m.uiText(13), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
	})
	ui.ScrollView().Label("Side chat messages").Style(s.Grow(1), s.MinHeight(0), s.Padding(12)).Children(func() {
		ui.Dynamic(func() {
			messages := m.read().Stage().Conversation().Messages()
			cards := m.read().Deck().SideChatCards()
			if len(messages) == 0 && len(cards) == 0 {
				ui.Text(m.tDyn("Select a session in the sidebar to view and send messages.")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				return
			}
			ui.Column().Style(s.Gap(14)).Children(func() {
				for _, msg := range messages {
					ui.Column().Style(s.Gap(3)).Children(func() {
						ui.Text(msg.Author).Style(m.metaText(), s.FontWeight(s.Semibold), s.TextColor(m.tok("accentHoney")))
						ui.Text(msg.Text).Style(m.uiText(12), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
					})
				}
				for _, card := range cards {
					m.sideChatCard(card)
				}
			})
		})
	})
	ui.Row().Style(s.Padding(8, 10), s.Gap(8), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.TextInput(draft).Placeholder(m.tDyn("Quick message...")).OnSubmit(func() {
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
		ui.Text(title).Style(m.uiText(16), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.tDyn("This surface is open in the deck. Its live content streams in once the background service is connected.")).
			Style(m.uiText(12), s.TextAlign(s.Center), s.TextColor(m.tok("textMuted")))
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
			ui.Text(current.Title).Style(m.uiText(13), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
			ui.Text(m.tDyn("AGENT SURFACE")).Style(m.codeText(11, s.SingleLine(true)), s.TextColor(m.tok("textMuted")))
			if m.mode == ModeDemo {
				ui.Text(m.tDyn("DEMO")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			}
			if current.Pinned {
				ui.Text(m.tDyn("PINNED")).Style(m.codeText(11, s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
			}
			pinLabel := "Pin"
			if current.Pinned {
				pinLabel = "Unpin"
			}
			pinned := current.Pinned
			m.textButton(pinLabel, func() bool { return m.read().Deck().IsPinned(current.ID) }, func() {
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
			m.textButton(closeLabel, func() bool { return false }, func() {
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
				ui.Text(m.tDyn("This surface is closed.")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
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
				ui.Text(func() string { return m.tf("Last event: %s", frame.lastEvent) }).Style(m.metaText(), s.Padding(8, 0, 0, 0), s.TextColor(m.tok("textMuted")))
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
		s.Padding(8, 10), s.Gap(6), s.Radius(cornerControl),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Text(artifact.Title).Style(m.metaText(), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
			ui.Text(m.tDyn("COMPACT")).Style(m.codeText(9, s.SingleLine(true)), s.TextColor(m.tok("textMuted")))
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
			ui.Text(func() string { return m.tf("Last event: %s", frame.lastEvent) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		}
	})
}

// deckArtifactError draws the failure of one artifact rebuild beside the view
// it could not replace.
func (m *Model) deckArtifactError(heading, detail string) {
	ui.Column().Style(
		s.Padding(10), s.Radius(cornerControl), s.Gap(4),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("signalRed")),
	).Children(func() {
		ui.Text(heading).Style(m.uiText(12), s.FontWeight(s.Semibold), s.TextColor(m.tok("signalRed")))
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
				m.status.Set(m.tf("Close surface failed: %s", err.Error()))
			}
			m.refresh()
		}
	})
}
