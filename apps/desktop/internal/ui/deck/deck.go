// Package deck models the HoneyComb Studio right-hand developer workspace: the
// resizable, collapsible panel that hosts the files tree, the editor and diff
// view, the browser preview, the terminal, pull request review, the device
// panel, the "+ Open a surface" overlay menu, the ephemeral surfaces an agent
// opens at runtime, and the compact GenUI cards of the Side Chat surface.
//
// The package is a pure state model. It carries no rendering code, no operating
// system integration, no network access, and no literal colours: every visual
// reference is a semantic theme token key that a renderer resolves against the
// active VS Code theme.
package deck

import (
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Deck geometry bounds in pixels.
const (
	// MinWidth is the narrowest width the deck may be resized to.
	MinWidth = 380
	// MaxWidth is the widest width the deck may be resized to.
	MaxWidth = 720
	// DefaultWidth is the initial deck width.
	DefaultWidth = 480
)

// ClampWidth limits width to the resizable deck range.
func ClampWidth(width int) int {
	if width < MinWidth {
		return MinWidth
	}
	if width > MaxWidth {
		return MaxWidth
	}
	return width
}

// TokenKey names a semantic theme token that a renderer resolves against the
// active VS Code theme. UI code never carries literal colour values.
type TokenKey string

// Semantic token keys used by the deck.
const (
	TokenSurfaceIconStroke      TokenKey = "surface.icon.stroke"
	TokenSurfaceKeycap          TokenKey = "surface.keycap.foreground"
	TokenFileTreeForeground     TokenKey = "fileTree.foreground"
	TokenFileStatusModified     TokenKey = "fileStatus.modified"
	TokenFileStatusAdded        TokenKey = "fileStatus.added"
	TokenFileStatusDeleted      TokenKey = "fileStatus.deleted"
	TokenFileStatusUntracked    TokenKey = "fileStatus.untracked"
	TokenEditorForeground       TokenKey = "editor.foreground"
	TokenEditorBackground       TokenKey = "editor.background"
	TokenDiffInsertedBackground TokenKey = "diffEditor.insertedTextBackground"
	TokenDiffRemovedBackground  TokenKey = "diffEditor.removedTextBackground"
	TokenTerminalForeground     TokenKey = "terminal.foreground"
	TokenTerminalBackground     TokenKey = "terminal.background"
	TokenPanelBackground        TokenKey = "sideBar.background"
	TokenPanelBorder            TokenKey = "sideBar.border"
)

// IconKey names a monochrome line-art SVG asset rendered by the host. The icons
// themselves ship with the renderer; the state model only carries the key.
type IconKey string

// Monochrome line-art icon keys used by deck tabs and surface menu rows.
const (
	IconBrowser     IconKey = "icon.surface.browser"
	IconTerminal    IconKey = "icon.surface.terminal"
	IconFiles       IconKey = "icon.surface.files"
	IconDiff        IconKey = "icon.surface.diff"
	IconPullRequest IconKey = "icon.surface.pullRequest"
	IconLinkedItems IconKey = "icon.surface.linkedItems"
	IconDevice      IconKey = "icon.surface.device"
	IconSideChat    IconKey = "icon.surface.sideChat"
	IconEditor      IconKey = "icon.tab.editor"
	IconPlugin      IconKey = "icon.surface.plugin"
)

// TabID identifies a deck tab.
type TabID string

// Tab identifiers for the core tabs and the built-in surface tabs.
const (
	TabFiles       TabID = "files"
	TabEditor      TabID = "editor"
	TabBrowser     TabID = "browser"
	TabTerminal    TabID = "terminal"
	TabPullRequest TabID = "pullRequest"
	TabLinkedItems TabID = "linkedItems"
	TabDevice      TabID = "device"
	TabSideChat    TabID = "sideChat"
)

// Deck tab errors.
var (
	ErrUnknownTab   = errors.New("deck: unknown tab")
	ErrDuplicateTab = errors.New("deck: duplicate tab id")
	ErrInvalidTab   = errors.New("deck: invalid tab")
)

// Tab is one open tab in the deck tab strip.
type Tab struct {
	ID        TabID
	Title     string
	Icon      IconKey
	SurfaceID string
	Plugin    bool
	// Ephemeral marks a tab the deck opened for an agent-owned GenUI artifact.
	// An ephemeral tab never comes from the "+ Open a surface" menu and its
	// lifetime follows the artifact rather than the plugin registry: closing it
	// retires the artifact instead of only hiding a view, and it carries no
	// plugin reload.
	Ephemeral bool
	// ArtifactID names the GenUI artifact an ephemeral tab renders. It is empty
	// for every other tab, so the two surface families can be told apart from
	// the tab alone.
	ArtifactID string
	// Pinned marks an ephemeral surface the user pinned: the tab is never
	// switched away automatically and closes only through an explicit close.
	Pinned bool
}

// InlinePreview is the lower-half code preview of the files tab.
type InlinePreview struct {
	Path  string
	Lines []string
}

// Deck is the right-hand developer workspace panel and its state controllers.
type Deck struct {
	width       int
	collapsed   bool
	tabs        []Tab
	active      TabID
	surfaces    *SurfaceMenu
	files       *FilesState
	editor      *EditorState
	browser     *BrowserState
	terminal    *TerminalState
	pullRequest *PullRequestState
	device      *DeviceState
	contents    map[string]string
	inline      *InlinePreview
	// artifacts holds every GenUI artifact the deck hosts, keyed by artifact
	// id. One artifact owns one entry, so a re-announced revision or a patch
	// updates every view of the artifact instead of forking a second copy.
	artifacts map[string]*deckArtifact
	// sideChatIDs names the artifacts the Side Chat surface renders as compact
	// cards, in the order the cards stack.
	sideChatIDs []string
	// demoSeeded reports whether the demo workspace artifacts are in the deck,
	// so one data mode switch seeds or retires them once.
	demoSeeded bool
}

// NewDeck builds a deck with the three core tabs open and the files tab active.
func NewDeck() *Deck {
	deck := &Deck{
		width:       DefaultWidth,
		surfaces:    NewSurfaceMenu(),
		files:       NewFilesState(),
		editor:      NewEditorState(),
		browser:     NewBrowserState(),
		terminal:    NewTerminalState(DefaultTerminalColumns, DefaultTerminalRows),
		pullRequest: &PullRequestState{},
		device:      NewDeviceState(DefaultDevicePlatform, DefaultDeviceName),
		contents:    make(map[string]string),
		artifacts:   make(map[string]*deckArtifact),
	}
	deck.tabs = append(deck.tabs, coreTabs()...)
	deck.active = TabFiles
	return deck
}

// Width returns the current panel width in pixels.
func (d *Deck) Width() int { return d.width }

// SetWidth clamps width into the resizable range and returns the applied width.
func (d *Deck) SetWidth(width int) int {
	d.width = ClampWidth(width)
	return d.width
}

// Collapsed reports whether the deck is collapsed to its tab rail.
func (d *Deck) Collapsed() bool { return d.collapsed }

// SetCollapsed expands or collapses the deck.
func (d *Deck) SetCollapsed(collapsed bool) { d.collapsed = collapsed }

// ToggleCollapsed flips the collapsed state and returns the new state.
func (d *Deck) ToggleCollapsed() bool {
	d.collapsed = !d.collapsed
	return d.collapsed
}

// Tabs returns the open tabs in tab-strip order.
func (d *Deck) Tabs() []Tab {
	return append([]Tab(nil), d.tabs...)
}

// Tab looks up an open tab by id.
func (d *Deck) Tab(id TabID) (Tab, bool) {
	for _, tab := range d.tabs {
		if tab.ID == id {
			return tab, true
		}
	}
	return Tab{}, false
}

// Active returns the active tab id, or the empty id when no tab is open.
func (d *Deck) Active() TabID { return d.active }

// Activate selects an open tab or restores a built-in workspace tab.
func (d *Deck) Activate(id TabID) error {
	if _, ok := d.Tab(id); !ok {
		for _, tab := range coreTabs() {
			if tab.ID == id {
				return d.OpenTab(tab)
			}
		}
		return fmt.Errorf("%w: %s", ErrUnknownTab, id)
	}
	d.active = id
	return nil
}

// OpenTab appends tab to the tab strip and activates it. Re-opening an existing
// id is rejected so no surface can shadow another tab.
func (d *Deck) OpenTab(tab Tab) error {
	if err := d.addTab(tab); err != nil {
		return err
	}
	return d.Activate(tab.ID)
}

// CloseTab removes an open tab. When the active tab closes, the nearest
// remaining tab becomes active; closing the last tab leaves no active tab.
func (d *Deck) CloseTab(id TabID) error {
	index := -1
	for i, tab := range d.tabs {
		if tab.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return fmt.Errorf("%w: %s", ErrUnknownTab, id)
	}
	closing := d.tabs[index]
	if closing.Pinned {
		// A pinned ephemeral surface is never dropped from the tab strip: the
		// user closes it through CloseEphemeralSurface, which names the
		// explicit close this strip action is not.
		return fmt.Errorf("%w: %s", ErrSurfacePinned, closing.ID)
	}
	d.tabs = append(d.tabs[:index], d.tabs[index+1:]...)
	if closing.Ephemeral {
		d.forgetArtifact(closing.ArtifactID)
	}
	if d.active != id {
		return nil
	}
	switch {
	case len(d.tabs) == 0:
		d.active = ""
	case index < len(d.tabs):
		d.active = d.tabs[index].ID
	default:
		d.active = d.tabs[len(d.tabs)-1].ID
	}
	return nil
}

// Surfaces returns the "+ Open a surface" overlay menu of the deck.
func (d *Deck) Surfaces() *SurfaceMenu { return d.surfaces }

// OpenSurface opens the surface registered under id, creating its tab when
// needed, and activates it. Opening the diff surface put the editor tab into
// diff mode.
func (d *Deck) OpenSurface(id string) (Tab, error) {
	entry, ok := d.surfaces.Entry(id)
	if !ok {
		return Tab{}, fmt.Errorf("%w: %s", ErrUnknownSurface, id)
	}
	tab := tabForSurface(entry)
	if entry.Kind == SurfaceDiff {
		if err := d.editor.SetMode(EditorModeDiff); err != nil {
			return Tab{}, err
		}
	}
	if _, open := d.Tab(tab.ID); !open {
		if err := d.addTab(tab); err != nil {
			return Tab{}, err
		}
	} else if existing, found := d.Tab(tab.ID); found {
		tab = existing
	}
	if err := d.Activate(tab.ID); err != nil {
		return Tab{}, err
	}
	return tab, nil
}

// TriggerSurface opens the surface bound to an overlay-menu keycap.
func (d *Deck) TriggerSurface(keycap string) (Tab, error) {
	entry, err := d.surfaces.Trigger(keycap)
	if err != nil {
		return Tab{}, err
	}
	return d.OpenSurface(entry.ID)
}

// MountPluginSurface registers a plugin-contributed surface in the overlay menu.
func (d *Deck) MountPluginSurface(c protocol.PluginSurfaceContribution) error {
	return d.surfaces.MountPlugin(c)
}

// Files returns the files tab state.
func (d *Deck) Files() *FilesState { return d.files }

// Editor returns the editor and diff tab state.
func (d *Deck) Editor() *EditorState { return d.editor }

// Browser returns the browser preview surface state.
func (d *Deck) Browser() *BrowserState { return d.browser }

// Terminal returns the terminal surface state.
func (d *Deck) Terminal() *TerminalState { return d.terminal }

// PullRequests returns the pull request review surface state.
func (d *Deck) PullRequests() *PullRequestState { return d.pullRequest }

// Device returns the device surface state.
func (d *Deck) Device() *DeviceState { return d.device }

// SetDeviceHost connects the simulator host the device surface drives and
// reads the devices it can see. A nil host leaves the surface offline with the
// reason it reports.
func (d *Deck) SetDeviceHost(host DeviceHost) error { return d.device.SetHost(host) }

// SetFileContent supplies the text the deck renders for a workspace path, used
// by both the inline preview and the editor tab.
func (d *Deck) SetFileContent(path, content string) {
	d.contents[path] = content
}

// FileClick handles a single click in the files tree: directories toggle, files
// refresh the inline preview in the lower half of the files tab.
func (d *Deck) FileClick(path string) (FileAction, error) {
	return d.applyFileAction(d.files.Click(path))
}

// FileActivate handles a double click in the files tree: directories toggle,
// files open in the full-height editor tab and the editor tab becomes active.
func (d *Deck) FileActivate(path string) (FileAction, error) {
	return d.applyFileAction(d.files.DoubleClick(path))
}

// FileExpand handles the explicit expand action of a files row: directories
// expand, files open in the full-height editor tab.
func (d *Deck) FileExpand(path string) (FileAction, error) {
	return d.applyFileAction(d.files.Expand(path))
}

// InlinePreview returns the active lower-half preview of the files tab.
func (d *Deck) InlinePreview() (InlinePreview, bool) {
	if d.inline == nil {
		return InlinePreview{}, false
	}
	return InlinePreview{
		Path:  d.inline.Path,
		Lines: append([]string(nil), d.inline.Lines...),
	}, true
}

// applyFileAction folds a files tab interaction into the rest of the deck: the
// inline preview stays inside the files tab, while opening a file switches to
// the full-height editor tab.
func (d *Deck) applyFileAction(action FileAction, err error) (FileAction, error) {
	if err != nil {
		return FileAction{}, err
	}
	switch action.Kind {
	case FileActionInlinePreview:
		content := d.contents[action.Path]
		d.inline = &InlinePreview{Path: action.Path, Lines: splitLines(content)}
		d.editor.SetContent(action.Path, content)
	case FileActionOpenEditor:
		content := d.contents[action.Path]
		d.inline = nil
		d.editor.SetContent(action.Path, content)
		if err := d.editor.SetMode(EditorModeCode); err != nil {
			return FileAction{}, err
		}
		if _, open := d.Tab(TabEditor); !open {
			if err := d.addTab(coreEditorTab()); err != nil {
				return FileAction{}, err
			}
		}
		if err := d.Activate(TabEditor); err != nil {
			return FileAction{}, err
		}
	}
	return action, nil
}

// addTab appends tab to the tab strip without changing the active tab.
func (d *Deck) addTab(tab Tab) error {
	if strings.TrimSpace(string(tab.ID)) == "" {
		return fmt.Errorf("%w: empty tab id", ErrInvalidTab)
	}
	if strings.TrimSpace(tab.Title) == "" {
		return fmt.Errorf("%w: %s has no title", ErrInvalidTab, tab.ID)
	}
	if _, exists := d.Tab(tab.ID); exists {
		return fmt.Errorf("%w: %s", ErrDuplicateTab, tab.ID)
	}
	if tab.Ephemeral {
		if _, registered := d.artifacts[tab.ArtifactID]; !registered {
			return fmt.Errorf("%w: %s claims ephemeral artifact %q the deck never opened", ErrInvalidTab, tab.ID, tab.ArtifactID)
		}
	}
	d.tabs = append(d.tabs, tab)
	return nil
}

// coreTabs returns the default tab strip: files, editor, and browser.
func coreTabs() []Tab {
	return []Tab{coreFilesTab(), coreEditorTab(), coreBrowserTab()}
}

func coreFilesTab() Tab {
	return Tab{ID: TabFiles, Title: "Files", Icon: IconFiles, SurfaceID: SurfaceIDFiles}
}

func coreEditorTab() Tab {
	return Tab{ID: TabEditor, Title: "Editor", Icon: IconEditor, SurfaceID: SurfaceIDDiff}
}

func coreBrowserTab() Tab {
	return Tab{ID: TabBrowser, Title: "Browser", Icon: IconBrowser, SurfaceID: SurfaceIDBrowser}
}

// tabForSurface maps a surface menu row onto the tab that renders it. The diff
// surface shares the core editor tab, while plugin surfaces claim a namespaced
// tab id so they can never collide with a core tab.
func tabForSurface(entry SurfaceEntry) Tab {
	switch entry.Kind {
	case SurfaceFiles:
		return coreFilesTab()
	case SurfaceDiff:
		return coreEditorTab()
	case SurfaceBrowser:
		return coreBrowserTab()
	case SurfaceTerminal:
		return Tab{ID: TabTerminal, Title: entry.Title, Icon: entry.Icon, SurfaceID: entry.ID}
	case SurfacePullRequest:
		return Tab{ID: TabPullRequest, Title: entry.Title, Icon: entry.Icon, SurfaceID: entry.ID}
	case SurfaceLinkedItems:
		return Tab{ID: TabLinkedItems, Title: entry.Title, Icon: entry.Icon, SurfaceID: entry.ID}
	case SurfaceDevice:
		return Tab{ID: TabDevice, Title: entry.Title, Icon: entry.Icon, SurfaceID: entry.ID}
	case SurfaceSideChat:
		return Tab{ID: TabSideChat, Title: entry.Title, Icon: entry.Icon, SurfaceID: entry.ID}
	default:
		return Tab{
			ID:        TabID("plugin:" + entry.ID),
			Title:     entry.Title,
			Icon:      entry.Icon,
			SurfaceID: entry.ID,
			Plugin:    true,
		}
	}
}
