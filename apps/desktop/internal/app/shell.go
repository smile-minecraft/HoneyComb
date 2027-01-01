package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Options configures a Studio shell. Every field is optional: a zero value
// still produces a working four-pane shell with no plugins and no projects.
type Options struct {
	// ConfigPath is the JSON file the layout and settings persist to. When it
	// is empty the shell keeps its state in memory only.
	ConfigPath string
	// Config seeds the shell when ConfigPath is empty.
	Config Config
	// Registry overrides the theme registry. When nil, a registry is built from
	// ThemeEntries with the persisted theme and accent lock restored.
	Registry *theme.Registry
	// ThemeEntries are the themes offered by the settings window.
	ThemeEntries []theme.ThemeEntry
	// Projects are the rail project slots.
	Projects []rail.ProjectSlot
	// Sessions are the main agent sessions of the sidebar.
	Sessions []sidebar.Session
	// Bots are the bot direct message entries of the sidebar.
	Bots []sidebar.BotDM
	// Scripts are the project scripts of the usage drawer.
	Scripts []usage.ProjectScript
	// Plugins are the installed plugin manifests.
	Plugins []protocol.PluginManifest
	// LocalesDir and PluginsDir override the external language pack folders.
	// When either is empty it is derived next to ConfigPath as locales/ or
	// plugins/. Missing folders are treated as empty and never block startup.
	LocalesDir string
	PluginsDir string
	// Platform selects the menu bar flavour; it defaults to the host platform.
	Platform Platform
	// Now injects the clock used by the notification center.
	Now func() time.Time
	// Daemon wires the local honeycombd RPC client into the shell.
	Daemon DaemonClient
}

// Layout is the resolved pane geometry of one frame.
type Layout struct {
	WindowWidth  float64 `json:"windowWidth"`
	WindowHeight float64 `json:"windowHeight"`
	RailWidth    float64 `json:"railWidth"`
	SidebarWidth float64 `json:"sidebarWidth"`
	StageWidth   float64 `json:"stageWidth"`
	DeckWidth    float64 `json:"deckWidth"`
	UsageHeight  float64 `json:"usageHeight"`
}

// Bounds holds the rectangle of every pane in window coordinates.
type Bounds struct {
	Rail    stage.Rect `json:"rail"`
	Sidebar stage.Rect `json:"sidebar"`
	Stage   stage.Rect `json:"stage"`
	Deck    stage.Rect `json:"deck"`
	Usage   stage.Rect `json:"usage"`
}

// Shell is the assembled Studio window: the rail, the sidebar, the usage
// drawer, the stage and the deck wired together with the settings window, the
// notification center, the command palette, the keyboard matrix and the system
// menu model.
type Shell struct {
	// A manual expansion wins over automatic compact layout for this window.
	keepConversationDeck bool
	// boardDeck lets a surface the person opened show beside the task board,
	// which otherwise gives the whole stage to its columns.
	boardDeck bool
	// inspectedWorkID keeps the task board inspector drawer open on ViewKanban
	// while the code deck itself remains banned on non-coding board/plugin views.
	inspectedWorkID string
	cfg             Config
	cfgPath         string
	now             func() time.Time

	rail    *rail.Controller
	sidebar *sidebar.Controller
	usage   *usage.Controller
	stage   *stage.Controller
	deck    *deck.Deck

	// intellect is the anti-interruption arbiter every Intellect surface of
	// the window asks before it shows a finding or moves a pane.
	intellect *intellect.Controller

	registry      *theme.Registry
	settings      *SettingsController
	onboarding    *OnboardingController
	notifications *NotificationCenter
	palette       *PaletteController
	index         *Palette
	keymap        *Keymap

	platform Platform

	paletteView     *theme.Palette
	tokenRules      []protocol.TokenColorRule
	themeGeneration uint64

	settingsOpen    bool
	activeBees      int
	pendingReview   int
	daemon          DaemonClient
	daemonConnected bool
	imported        []ImportedTheme
	sessions        []sidebar.Session
	// conversationID is the conversation that was open last.
	conversationID string
	bots           []sidebar.BotDM
	// botSeeds are the bot rows the workspace supplied beside the cached bots,
	// kept so a bot event rebuilds the list without losing them.
	botSeeds []sidebar.BotDM
	// localBots are the bots of this computer the shell caches, and
	// botEscalations the requests those bots raised for a person to answer.
	localBots      []LocalBot
	botEscalations []BotEscalation
	// channels are the plugin channels the sidebar renders, kept so a bot
	// event can reload the bot list without dropping them.
	channels    []protocol.PluginChannelContribution
	livePlugins []protocol.PluginManifest
}

// NewShell assembles the four column Studio shell.
func NewShell(opts Options) (*Shell, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	localeScan := LocaleScanOptions(opts.ConfigPath, opts.LocalesDir, opts.PluginsDir)
	// External language packs are optional: a missing or unreadable folder
	// keeps the built-in languages and never blocks startup. Load them before
	// config normalization so a persisted external locale survives the load.
	_, _ = i18n.LoadExternal(localeScan)
	cfg, err := resolveConfig(opts)
	if err != nil {
		return nil, err
	}
	registry := opts.Registry
	importEntries, imported := importedEntries(cfg.Settings.ImportedThemes)
	if registry == nil {
		entries := append(append([]theme.ThemeEntry(nil), opts.ThemeEntries...), importEntries...)
		initial := cfg.Settings.ThemeID
		if !themeListed(initial, entries) {
			initial = ""
		}
		registry, err = theme.NewRegistry(theme.RegistryOptions{
			Entries:             entries,
			InitialThemeID:      initial,
			PreserveHoneyAccent: cfg.Settings.PreserveHoneyAccent,
		})
		if err != nil {
			return nil, fmt.Errorf("app: build theme registry: %w", err)
		}
	} else {
		imported = nil
	}
	settings, err := NewSettingsController(registry, opts.Plugins, cfg.Settings, now)
	if err != nil {
		return nil, err
	}
	settings.localeScan = localeScan
	platform := opts.Platform
	if platform == "" {
		platform = PlatformLinux
	}
	shell := &Shell{
		cfg:           cfg,
		cfgPath:       opts.ConfigPath,
		now:           now,
		intellect:     intellect.New(now),
		registry:      registry,
		settings:      settings,
		onboarding:    NewOnboardingController(settings),
		notifications: NewNotificationCenter(now),
		keymap:        DefaultKeymap(),
		platform:      platform,
		daemon:        opts.Daemon,
		imported:      imported,
		sessions:      append([]sidebar.Session(nil), opts.Sessions...),
		bots:          append([]sidebar.BotDM(nil), opts.Bots...),
		botSeeds:      append([]sidebar.BotDM(nil), opts.Bots...),
	}
	if err := shell.buildPanes(opts); err != nil {
		return nil, err
	}
	settings.Subscribe(shell.applyThemeUpdate)
	shell.applyThemeUpdate(settings.CurrentUpdate())
	shell.onboarding.Subscribe(func(OnboardingSnapshot) {
		_ = shell.persist()
	})
	shell.registerCommands()
	shell.palette = NewPaletteController(shell.index)
	if !settings.OnboardingCompleted() {
		// A clean install opens the welcome wizard once the shell is assembled,
		// so the first launch walks through services, plans, agents and
		// appearance before any work is scheduled.
		shell.onboarding.Open()
	}
	if err := shell.persist(); err != nil {
		return nil, err
	}
	return shell, nil
}

// resolveConfig loads the persisted configuration or falls back to defaults.
func resolveConfig(opts Options) (Config, error) {
	if strings.TrimSpace(opts.ConfigPath) != "" {
		cfg, err := LoadConfig(opts.ConfigPath)
		if err != nil {
			return Config{}, err
		}
		return cfg.normalize(), nil
	}
	return opts.Config.normalize(), nil
}

// buildPanes constructs the five panes from the persisted layout and the
// enabled plugin contributions.
func (s *Shell) buildPanes(opts Options) error {
	railController, err := rail.NewController(opts.Projects)
	if err != nil {
		return fmt.Errorf("app: build rail: %w", err)
	}
	s.rail = railController

	var channels []protocol.PluginChannelContribution
	var usageActions []protocol.PluginUsageActionContribution
	var surfaces []protocol.PluginSurfaceContribution
	for _, manifest := range s.settings.EnabledPlugins() {
		channels = append(channels, manifest.Contributes.Channels...)
		usageActions = append(usageActions, manifest.Contributes.UsageActions...)
		surfaces = append(surfaces, manifest.Contributes.Surfaces...)
	}
	s.channels = append([]protocol.PluginChannelContribution(nil), channels...)
	sidebarController, err := sidebar.NewController(sidebar.Config{
		Sessions:       projectSessions(opts.Sessions),
		Bots:           opts.Bots,
		PluginChannels: channels,
	})
	if err != nil {
		return fmt.Errorf("app: build sidebar: %w", err)
	}
	s.sidebar = sidebarController
	s.sidebar.SetWidth(float64(clampSidebarWidth(s.cfg.Layout.SidebarWidth)))

	usageController, err := usage.NewController(usage.Config{
		Scripts:       opts.Scripts,
		PluginActions: usageActions,
	})
	if err != nil {
		return fmt.Errorf("app: build usage dock: %w", err)
	}
	s.usage = usageController

	s.deck = deck.NewDeck()
	s.deck.SetWidth(clampDeckWidth(s.cfg.Layout.DeckWidth))
	s.deck.SetCollapsed(s.cfg.Layout.DeckCollapsed)
	for i, surface := range surfaces {
		if err := s.deck.MountPluginSurface(surface); err != nil {
			return fmt.Errorf("app: mount plugin surface[%d]: %w", i, err)
		}
	}

	s.stage = stage.NewController(stage.Rect{Width: s.cfg.Layout.WindowWidth, Height: s.cfg.Layout.WindowHeight})
	if err := s.stage.SetView(stage.View(s.cfg.Layout.StageView)); err != nil {
		return fmt.Errorf("app: restore stage view: %w", err)
	}
	s.sidebar.SetCollapsed(s.cfg.Layout.SidebarCollapsed)
	s.usage.SetExpanded(s.cfg.Layout.UsageExpanded)
	s.stage.SetBounds(s.Bounds().Stage)
	return nil
}

// Rail returns the 64 px project rail controller.
func (s *Shell) Rail() *rail.Controller { return s.rail }

// Sidebar returns the collapsible second column controller.
func (s *Shell) Sidebar() *sidebar.Controller { return s.sidebar }

// Usage returns the bottom-left usage drawer controller.
func (s *Shell) Usage() *usage.Controller { return s.usage }

// Intellect returns the anti-interruption controller of the window. It runs on
// the shell clock, so the guards of the window and the guards of the tests see
// the same time.
func (s *Shell) Intellect() *intellect.Controller { return s.intellect }

// Stage returns the three-view stage controller.
func (s *Shell) Stage() *stage.Controller { return s.stage }

// Deck returns the right-hand deck.
func (s *Shell) Deck() *deck.Deck { return s.deck }

// Notifications returns the global notification center.
func (s *Shell) Notifications() *NotificationCenter { return s.notifications }

// Settings returns the settings window controller.
func (s *Shell) Settings() *SettingsController { return s.settings }

// Themes exposes the theme registry for the settings window.
func (s *Shell) Themes() *theme.Registry { return s.registry }

// Palette returns the command palette overlay controller.
func (s *Shell) Palette() *PaletteController { return s.palette }

// Index returns the command index behind the palette.
func (s *Shell) Index() *Palette { return s.index }

// Keymap returns the shortcut matrix.
func (s *Shell) Keymap() *Keymap { return s.keymap }

// Platform returns the host platform the menu model is rendered for.
func (s *Shell) Platform() Platform { return s.platform }

// Config returns the persisted configuration snapshot.
func (s *Shell) Config() Config { return s.cfg }

// ConfigPath returns the JSON file the shell persists to, if any.
func (s *Shell) ConfigPath() string { return s.cfgPath }

// ActivePalette returns the palette every pane paints with.
func (s *Shell) ActivePalette() *theme.Palette { return s.paletteView }

// TokenRules returns the syntax highlighting rules of the active theme.
func (s *Shell) TokenRules() []protocol.TokenColorRule {
	return append([]protocol.TokenColorRule(nil), s.tokenRules...)
}

// ThemeGeneration returns the palette generation of the last hot switch.
func (s *Shell) ThemeGeneration() uint64 { return s.themeGeneration }

// SettingsOpen reports whether the settings window is open.
func (s *Shell) SettingsOpen() bool { return s.settingsOpen }

// OpenSettings opens the settings window.
func (s *Shell) OpenSettings() { s.settingsOpen = true }

// CloseSettings closes the settings window.
func (s *Shell) CloseSettings() { s.settingsOpen = false }

// applyThemeUpdate repaints every pane after a hot theme switch. The rail,
// sidebar, usage drawer and stage carry no cached colours, so they re-resolve
// against the new palette on their next render; the deck editor keeps token
// rules of its own and is updated here.
func (s *Shell) applyThemeUpdate(update ThemeUpdate) {
	s.paletteView = update.Palette
	s.tokenRules = append([]protocol.TokenColorRule(nil), update.TokenColors...)
	s.themeGeneration = update.Generation
	if s.deck != nil {
		s.deck.Editor().SetThemeRules(s.tokenRules)
	}
}

// ZoomMinContentWidth and ZoomMinContentHeight are the smallest zoomed content
// dimensions the shell preserves when zooming in. Using 640x420 lets a 960x640
// window zoom up to 1.5x and a 1280x800 laptop window reach MaxUIScale (1.75x)
// while still preventing runaway zoom on small windows.
const (
	ZoomMinContentWidth  = 640
	ZoomMinContentHeight = 420
)

// Zoom is the interface zoom the window shows: the one the settings hold, held
// to what leaves the panes the room they need. A larger window shows more of it.
func (s *Shell) Zoom() float64 {
	fits := min(s.cfg.Layout.WindowWidth/ZoomMinContentWidth, s.cfg.Layout.WindowHeight/ZoomMinContentHeight)
	return min(s.settings.UIScale(), max(fits, 1))
}

// ZoomHeld reports whether the window is too small for the zoom the settings
// hold.
func (s *Shell) ZoomHeld() bool { return s.settings.UIScale() > s.Zoom()+zoomNoise }

// zoomNoise is a difference of two zooms nobody can see.
const zoomNoise = 0.005

// contentSize is the size of the window as its zoomed content measures it.
func (s *Shell) contentSize() (width, height float64) {
	zoom := s.Zoom()
	return s.cfg.Layout.WindowWidth / zoom, s.cfg.Layout.WindowHeight / zoom
}

// Layout resolves the pane geometry for the current window width, in the
// lengths of the zoomed content.
func (s *Shell) Layout() Layout {
	width, height := s.contentSize()
	sidebarWidth := s.sidebar.Width()
	if !s.SidebarVisible() {
		sidebarWidth = 0
	}
	deckWidth := s.openDeckWidth()
	if sidebarWidth > 0 && deckWidth > 0 {
		// Keep StageMinWidth readable when both side panes are open.
		maxPanes := width - RailWidth - StageMinWidth
		if overflow := sidebarWidth + deckWidth - maxPanes; overflow > 0 {
			deckShrink := min(overflow, max(0, deckWidth-DeckMinWidth))
			deckWidth -= deckShrink
			overflow -= deckShrink
			if overflow > 0 {
				sidebarShrink := min(overflow, max(0, sidebarWidth-SidebarMinWidth))
				sidebarWidth -= sidebarShrink
			}
		}
	} else if sidebarWidth > 0 {
		maxSidebar := width - RailWidth - StageMinWidth
		if maxSidebar >= SidebarMinWidth && sidebarWidth > maxSidebar {
			sidebarWidth = maxSidebar
		}
	}
	stageWidth := width - RailWidth - sidebarWidth - deckWidth
	if stageWidth < 0 {
		stageWidth = 0
	}
	usageHeight := float64(UsageHandleHeight)
	if s.usage.Expanded() {
		usageHeight = UsageDrawerHeight
	}
	return Layout{
		WindowWidth:  width,
		WindowHeight: height,
		RailWidth:    RailWidth,
		SidebarWidth: sidebarWidth,
		StageWidth:   stageWidth,
		DeckWidth:    deckWidth,
		UsageHeight:  usageHeight,
	}
}

// DeckBanned reports whether the current stage view bans the right-hand code
// workspace deck (Files / Editor / Browser), following T3 Code's full-stage
// layout on overview boards.
func (s *Shell) DeckBanned() bool {
	return s.stage != nil && s.stage.View() == stage.ViewKanban
}

// BoardInspectorActive reports whether ViewKanban currently has an inspected
// work card docked in the right-hand drawer slot.
func (s *Shell) BoardInspectorActive() bool {
	if s.stage == nil || s.stage.View() != stage.ViewKanban || s.inspectedWorkID == "" {
		return false
	}
	_, ok := s.stage.Kanban().Card(s.inspectedWorkID)
	return ok
}

// SetInspectedWorkID updates the work item docked in the Kanban inspector
// drawer and refreshes stage bounds so the board expands full-width when closed.
func (s *Shell) SetInspectedWorkID(workID string) {
	if s.inspectedWorkID == workID {
		return
	}
	s.inspectedWorkID = workID
	if s.stage != nil {
		s.stage.SetBounds(s.Bounds().Stage)
	}
}

// DeckHidden includes view-scoped deck bans, the Kanban inspector drawer, and
// the temporary collapse of Files on compact conversations.
func (s *Shell) DeckHidden() bool {
	if s.stage != nil && s.stage.View() == stage.ViewKanban {
		return !s.BoardInspectorActive() && !s.boardDeck
	}
	if s.deck.Collapsed() {
		return true
	}
	width, _ := s.contentSize()
	return s.stage != nil && s.stage.View() == stage.ViewConversation && s.deck.Active() == deck.TabFiles && !s.keepConversationDeck && !s.sidebar.Collapsed() && width < 1200
}

func (s *Shell) openDeckWidth() float64 {
	if s.DeckHidden() {
		return 0
	}
	width, _ := s.contentSize()
	room := width - RailWidth - StageMinWidth
	return min(float64(s.deck.Width()), max(room, deck.MinWidth))
}

// SidebarVisible reports whether the sidebar is on screen: the user has not
// collapsed it, and it leaves enough room for the stage beside an open deck.
func (s *Shell) SidebarVisible() bool {
	if s.sidebar.Collapsed() {
		return false
	}
	if s.DeckHidden() {
		return true
	}
	width, _ := s.contentSize()
	return width-RailWidth-SidebarMinWidth-DeckMinWidth >= StageMinWidth
}

// Bounds resolves the rectangle of every pane.
func (s *Shell) Bounds() Bounds {
	layout := s.Layout()
	top := float64(TitleBarHeight)
	height := max(0, layout.WindowHeight-top)
	usageY := max(top, layout.WindowHeight-layout.UsageHeight)
	railRect := stage.Rect{X: 0, Y: top, Width: layout.RailWidth, Height: height}
	sidebarRect := stage.Rect{X: layout.RailWidth, Y: top, Width: layout.SidebarWidth, Height: height}
	stageRect := stage.Rect{X: layout.RailWidth + layout.SidebarWidth, Y: top, Width: layout.StageWidth, Height: height}
	deckRect := stage.Rect{X: stageRect.X + stageRect.Width, Y: top, Width: layout.DeckWidth, Height: height}
	usageRect := stage.Rect{X: layout.RailWidth, Y: usageY, Width: layout.SidebarWidth, Height: layout.UsageHeight}
	return Bounds{Rail: railRect, Sidebar: sidebarRect, Stage: stageRect, Deck: deckRect, Usage: usageRect}
}

// ToggleSidebar collapses or expands the sidebar and persists the layout. A
// sidebar that gave way to the deck comes back by closing the deck.
func (s *Shell) ToggleSidebar() (bool, error) {
	if s.SidebarVisible() {
		s.sidebar.SetCollapsed(true)
	} else {
		s.sidebar.SetCollapsed(false)
		if !s.SidebarVisible() {
			s.deck.SetCollapsed(true)
		}
	}
	s.stage.SetBounds(s.Bounds().Stage)
	if err := s.persist(); err != nil {
		return s.sidebar.Collapsed(), err
	}
	return s.sidebar.Collapsed(), nil
}

// SetSidebarCollapsed sets the sidebar collapse state explicitly.
func (s *Shell) SetSidebarCollapsed(collapsed bool) error {
	s.sidebar.SetCollapsed(collapsed)
	s.stage.SetBounds(s.Bounds().Stage)
	return s.persist()
}

// ToggleUsage expands or collapses the usage drawer.
func (s *Shell) ToggleUsage() (bool, error) {
	expanded := s.usage.ToggleExpanded()
	s.stage.SetBounds(s.Bounds().Stage)
	if err := s.persist(); err != nil {
		return expanded, err
	}
	return expanded, nil
}

// ToggleDeck collapses or expands the right-hand deck when the active view
// permits the code workspace deck.
func (s *Shell) ToggleDeck() (bool, error) {
	if s.DeckBanned() {
		return true, nil
	}
	if s.stage != nil && s.stage.View() == stage.ViewKanban {
		// The board fills the stage unless a surface was opened beside it; the
		// button gives that room over to the board and takes it back.
		s.boardDeck = !s.boardDeck
		s.stage.SetBounds(s.Bounds().Stage)
		if err := s.persist(); err != nil {
			return !s.boardDeck, err
		}
		return !s.boardDeck, nil
	}
	collapsed := !s.DeckHidden()
	if !collapsed && s.stage.View() == stage.ViewConversation {
		s.keepConversationDeck = true
	}
	s.deck.SetCollapsed(collapsed)
	s.stage.SetBounds(s.Bounds().Stage)
	if err := s.persist(); err != nil {
		return collapsed, err
	}
	return collapsed, nil
}

// RevealSurface opens a surface in the deck and shows the deck for it, so a
// channel that stands for that surface answers the press with the surface on
// screen. A surface the window holds but does not show reads as a channel that
// does nothing, which is what the task board did while it filled the stage.
func (s *Shell) RevealSurface(surfaceID string) error {
	if _, err := s.deck.OpenSurface(surfaceID); err != nil {
		return err
	}
	if s.stage != nil && s.stage.View() == stage.ViewKanban {
		s.boardDeck = true
	}
	s.stage.SetBounds(s.Bounds().Stage)
	return s.persist()
}

// SetSidebarWidth resizes the sidebar inside its 180 px to 420 px range and
// persists the new width.
func (s *Shell) SetSidebarWidth(width int) (int, error) {
	applied := s.SetSidebarWidthLive(width)
	if err := s.persist(); err != nil {
		return applied, err
	}
	return applied, nil
}

// SetSidebarWidthLive resizes the sidebar in memory without writing the config
// file, used during live pointer drags before CommitLayout persists on release.
func (s *Shell) SetSidebarWidthLive(width int) int {
	applied := int(math.Round(s.sidebar.SetWidth(float64(width))))
	s.stage.SetBounds(s.Bounds().Stage)
	return applied
}

// DragSidebarDivider applies a divider drag of delta pixels to the sidebar and
// returns the clamped width the drag produced.
func (s *Shell) DragSidebarDivider(delta int) (int, error) {
	return s.SetSidebarWidth(int(math.Round(s.sidebar.ExpandedWidth())) + delta)
}

// SetDeckWidth resizes the deck inside its 320 px to 720 px range and persists
// the new width.
func (s *Shell) SetDeckWidth(width int) (int, error) {
	applied := s.SetDeckWidthLive(width)
	if err := s.persist(); err != nil {
		return applied, err
	}
	return applied, nil
}

// SetDeckWidthLive resizes the deck in memory without writing the config file,
// used during live pointer drags before CommitLayout persists on release.
func (s *Shell) SetDeckWidthLive(width int) int {
	applied := s.deck.SetWidth(width)
	s.stage.SetBounds(s.Bounds().Stage)
	return applied
}

// CommitLayout persists the current pane geometry after a live resize finishes.
func (s *Shell) CommitLayout() error {
	s.stage.SetBounds(s.Bounds().Stage)
	return s.persist()
}

// DragDivider applies a divider drag of delta pixels to the deck and returns
// the clamped width the drag produced.
func (s *Shell) DragDivider(delta int) (int, error) {
	return s.SetDeckWidth(s.deck.Width() + delta)
}

// ResizeWindow records a new window size and re-bounds the stage.
func (s *Shell) ResizeWindow(width, height float64) error {
	if width < LayoutMinWidth {
		width = LayoutMinWidth
	}
	if height < LayoutMinHeight {
		height = LayoutMinHeight
	}
	s.cfg.Layout.WindowWidth = width
	s.cfg.Layout.WindowHeight = height
	s.stage.SetBounds(s.Bounds().Stage)
	return s.persist()
}

// persist writes the live layout and settings back to the config file.
func (s *Shell) persist() error {
	s.cfg.Layout.SidebarWidth = int(math.Round(s.sidebar.ExpandedWidth()))
	s.cfg.Layout.DeckWidth = s.deck.Width()
	s.cfg.Layout.DeckCollapsed = s.deck.Collapsed()
	s.cfg.Layout.SidebarCollapsed = s.sidebar.Collapsed()
	s.cfg.Layout.UsageExpanded = s.usage.Expanded()
	s.cfg.Layout.StageView = string(s.stage.View())
	s.cfg.Settings = s.settings.Settings()
	s.cfg.Settings.ImportedThemes = append([]ImportedTheme(nil), s.imported...)
	s.cfg = s.cfg.normalize()
	if strings.TrimSpace(s.cfgPath) == "" {
		return nil
	}
	return SaveConfig(s.cfgPath, s.cfg)
}

// Shutdown persists the final state of the window.
// Daemon returns the configured honeycombd client, or nil when running offline.
func (s *Shell) Daemon() DaemonClient { return s.daemon }

// ConnectDaemon checks local honeycombd health (auto-launching it when the
// client is a Connector with a Launcher) and records the connection state.
func (s *Shell) ConnectDaemon(ctx context.Context) error {
	if s.daemon == nil {
		s.daemonConnected = false
		return ErrDaemonUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := s.daemon.Call(ctx, MethodHealth, nil); err != nil {
		s.daemonConnected = false
		return err
	}
	s.daemonConnected = true
	return nil
}

// Shutdown persists layout and settings and closes any daemon client.
func (s *Shell) Shutdown() error {
	persistErr := s.persist()
	var closeErr error
	if s.daemon != nil {
		closeErr = s.daemon.Close()
		s.daemonConnected = false
	}
	return errors.Join(persistErr, closeErr)
}

// SelectProject activates a rail project and synchronises the sidebar mode and
// the stage view with it.
func (s *Shell) SelectProject(id string) ([]rail.Action, error) {
	actions, err := s.rail.SelectProject(id)
	if err != nil {
		return nil, err
	}
	events, err := s.sidebar.SetMode(rail.ModeProject)
	if err != nil {
		return actions, fmt.Errorf("app: sync sidebar mode: %w", err)
	}
	_ = events
	if _, err := s.sidebar.Select(sidebar.ChannelHexMapID); err != nil {
		return actions, fmt.Errorf("app: select overview channel: %w", err)
	}
	if err := s.stage.SetView(stage.ViewHexMap); err != nil {
		return actions, fmt.Errorf("app: switch stage view: %w", err)
	}
	if err := s.persist(); err != nil {
		return actions, err
	}
	return actions, nil
}

// ToggleBotDM flips the rail between project mode and bot DM mode, moving the
// sidebar and the stage with it.
func (s *Shell) ToggleBotDM() ([]rail.Action, error) {
	actions := s.rail.ToggleBotDM()
	mode := rail.ModeProject
	view := stage.ViewHexMap
	if s.rail.Mode() == rail.ModeBotDM {
		mode = rail.ModeBotDM
		view = stage.ViewConversation
	}
	if _, err := s.sidebar.SetMode(mode); err != nil {
		return actions, fmt.Errorf("app: sync sidebar mode: %w", err)
	}
	if err := s.stage.SetView(view); err != nil {
		return actions, fmt.Errorf("app: switch stage view: %w", err)
	}
	if err := s.persist(); err != nil {
		return actions, err
	}
	return actions, nil
}

// ClickRail dispatches a click on one rail slot.
func (s *Shell) ClickRail(kind rail.Kind, id string) ([]rail.Action, error) {
	switch kind {
	case rail.KindProject:
		return s.SelectProject(id)
	case rail.KindBotDM:
		return s.ToggleBotDM()
	case rail.KindNotificationBell:
		s.ToggleNotifications()
	case rail.KindSettings:
		s.OpenSettings()
	}
	return s.rail.Activate(kind, id)
}

// SelectChannel selects a sidebar row and moves the stage view to the surface
// the row stands for.
func (s *Shell) SelectChannel(id string) ([]sidebar.NavigationEvent, error) {
	events, err := s.sidebar.Select(id)
	if err != nil {
		return nil, err
	}
	for _, event := range events {
		if err := s.applyNavigationToStage(event); err != nil {
			return events, err
		}
	}
	if len(events) == 0 {
		// The row was selected already, but the stage may have moved on.
		return nil, s.showSelection()
	}
	return events, nil
}

// showSelection shows the view of the selected sidebar row on the stage.
func (s *Shell) showSelection() error {
	id := s.sidebar.SelectedID()
	if view, ok := stageViewForChannel(id); ok {
		return s.stage.SetView(view)
	}
	if slices.ContainsFunc(s.sessions, func(x sidebar.Session) bool { return x.ID == id }) ||
		slices.ContainsFunc(s.bots, func(x sidebar.BotDM) bool { return x.ID == id }) {
		return s.stage.SetView(stage.ViewConversation)
	}
	return nil
}

// StartConversation shows an empty conversation that has no sidebar row yet.
func (s *Shell) StartConversation() error {
	s.sidebar.Deselect()
	return s.SetStageView(stage.ViewConversation)
}

// applyNavigationToStage translates one sidebar navigation event into the
// stage view it opens.
func (s *Shell) applyNavigationToStage(event sidebar.NavigationEvent) error {
	view, ok := stageViewForNavigation(event)
	if !ok {
		return nil
	}
	if event.Kind != sidebar.NavigationSelectChannel {
		s.conversationID = s.sidebar.SelectedID()
	}
	return s.stage.SetView(view)
}

// followStage selects the sidebar row of the view the stage shows, so the
// sidebar names what is on screen however the view was reached. The
// conversation view returns to the conversation that was open last.
func (s *Shell) followStage() error {
	if s.sidebar.Mode() != rail.ModeProject {
		return nil
	}
	target := ""
	switch s.stage.View() {
	case stage.ViewHexMap:
		target = sidebar.ChannelHexMapID
	case stage.ViewKanban:
		target = sidebar.ChannelTaskBoardID
	case stage.ViewConversation:
		if s.sidebar.SelectedID() == "" {
			return nil
		}
		for _, session := range s.sessions {
			if session.ID == s.sidebar.SelectedID() {
				return nil
			}
			if target == "" || session.ID == s.conversationID {
				target = session.ID
			}
		}
		if target == "" {
			s.sidebar.Deselect()
		}
	}
	if target == "" || target == s.sidebar.SelectedID() {
		return nil
	}
	_, err := s.sidebar.Select(target)
	return err
}

// stageViewForNavigation maps a sidebar navigation event onto the stage view
// it opens: the pinned overview channels switch the primary view, while a
// session or bot conversation opens the conversation view.
func stageViewForNavigation(event sidebar.NavigationEvent) (stage.View, bool) {
	switch event.Kind {
	case sidebar.NavigationSelectChannel:
		return stageViewForChannel(event.ChannelID)
	case sidebar.NavigationSelectSession, sidebar.NavigationSelectBotDM:
		return stage.ViewConversation, true
	default:
		return "", false
	}
}

// stageViewForChannel maps a sidebar row id onto the stage view it opens.
func stageViewForChannel(channelID string) (stage.View, bool) {
	switch channelID {
	case sidebar.ChannelHexMapID:
		return stage.ViewHexMap, true
	case sidebar.ChannelTaskBoardID:
		return stage.ViewKanban, true
	default:
		return "", false
	}
}

// SetStageView switches the stage primary view and persists the choice.
func (s *Shell) SetStageView(view stage.View) error {
	if err := s.stage.SetView(view); err != nil {
		return err
	}
	// A view the person asked for fills the stage on its own again.
	s.boardDeck = false
	s.stage.SetBounds(s.Bounds().Stage)
	if err := s.followStage(); err != nil {
		return err
	}
	return s.persist()
}

// ClickStage forwards a stage click and wires the resulting outcome to the
// deck: the diff and terminal buttons of a bee card open the matching deck tab,
// and Locate in Hex Map is handled by the stage itself.
func (s *Shell) ClickStage(point stage.Point) (stage.Outcome, error) {
	outcome := s.stage.Click(point)
	if err := s.applyStageOutcome(outcome); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// ClickHexCanvas forwards a press on the hex map while the window floats the
// info card as a native panel: the panel takes the presses on itself, so the
// press the window did not claim reaches the tile under it.
func (s *Shell) ClickHexCanvas(point stage.Point) (stage.Outcome, error) {
	outcome := s.stage.ClickHexCanvas(point)
	if err := s.applyStageOutcome(outcome); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// KeyStage forwards one key to the stage and applies its outcome.
func (s *Shell) KeyStage(key string) (stage.Outcome, error) {
	outcome := s.stage.Key(key)
	if err := s.applyStageOutcome(outcome); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// LocateInHexMap jumps the stage back to the hex map with the target tile
// selected.
func (s *Shell) LocateInHexMap(workID string) (stage.Outcome, error) {
	outcome := s.stage.LocateInHexMap(workID)
	if err := s.applyStageOutcome(outcome); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// applyStageOutcome wires a stage outcome into the deck.
func (s *Shell) applyStageOutcome(outcome stage.Outcome) error {
	if err := s.followStage(); err != nil {
		return err
	}
	if outcome.Action != stage.ActionOpenDeck {
		return nil
	}
	surfaceID := ""
	switch outcome.Panel {
	case stage.DeckPanelDiff:
		surfaceID = deck.SurfaceIDDiff
	case stage.DeckPanelTerminal:
		surfaceID = deck.SurfaceIDTerminal
	default:
		return nil
	}
	if _, err := s.deck.OpenSurface(surfaceID); err != nil {
		return fmt.Errorf("app: open deck surface %s: %w", surfaceID, err)
	}
	return nil
}

// ActivateUsageRow activates one usage drawer row. The Changes Uncommitted row
// opens the diff tab of the right-hand deck.
func (s *Shell) ActivateUsageRow(rowID string) ([]usage.Action, error) {
	actions, err := s.usage.Activate(rowID)
	if err != nil {
		return nil, err
	}
	for _, action := range actions {
		if action.Kind != usage.ActionOpenDiff {
			continue
		}
		if _, err := s.deck.OpenSurface(deck.SurfaceIDDiff); err != nil {
			return actions, fmt.Errorf("app: open diff surface: %w", err)
		}
	}
	return actions, nil
}

// ApplyUsageSnapshot feeds a usage snapshot into the drawer.
func (s *Shell) ApplyUsageSnapshot(snapshot protocol.UsageAndContextSnapshot) error {
	return s.usage.ApplySnapshot(snapshot)
}

// ApplyHexMapSnapshot feeds a hex map snapshot into the stage.
func (s *Shell) ApplyHexMapSnapshot(snapshot protocol.PlanHexMapSnapshot) {
	s.stage.ApplyHexMapSnapshot(snapshot)
}

// ApplyWorkItems feeds the work items into the kanban board and refreshes the
// active bee and pending review counters the tray shows.
func (s *Shell) ApplyWorkItems(items []protocol.WorkItem) {
	s.stage.ApplyWorkItems(items)
	active := 0
	review := 0
	for _, item := range items {
		switch item.Status {
		case protocol.WorkStatusInProgress:
			active++
		case protocol.WorkStatusReview:
			review++
		}
	}
	s.activeBees = active
	s.pendingReview = review
}

// ActiveBees returns the number of workbee workers currently running work.
func (s *Shell) ActiveBees() int { return s.activeBees }

// PendingReview returns the number of work items waiting for review.
func (s *Shell) PendingReview() int { return s.pendingReview }

// ApplyBadgeState adopts a daemon badge snapshot and pushes the aggregated
// state onto the rail bell and the project dots.
func (s *Shell) ApplyBadgeState(state protocol.NotificationBadgeState) error {
	if err := s.notifications.ApplyState(state); err != nil {
		return err
	}
	return s.syncBadges()
}

// PushNotification adds one itemised notification and keeps the rail counters
// in step with it.
func (s *Shell) PushNotification(notification Notification) error {
	if err := s.notifications.Add(notification); err != nil {
		return err
	}
	return s.syncBadges()
}

// syncBadges projects the centre's counters onto the rail.
func (s *Shell) syncBadges() error {
	state, ok := s.notifications.BadgeState()
	if !ok {
		return nil
	}
	if err := s.rail.ApplyBadges(state); err != nil {
		return fmt.Errorf("app: apply rail badges: %w", err)
	}
	return nil
}

// OpenNotifications opens the global notification drawer.
func (s *Shell) OpenNotifications() { s.notifications.Open() }

// CloseNotifications closes the global notification drawer.
func (s *Shell) CloseNotifications() { s.notifications.Close() }

// ToggleNotifications flips the notification drawer and returns its new state.
func (s *Shell) ToggleNotifications() bool { return s.notifications.ToggleOpen() }

// AcknowledgeNotification marks one notification read, decrements the rail bell
// and the project dot, and returns the acknowledgement to report to the daemon.
func (s *Shell) AcknowledgeNotification(id string) (AckResult, error) {
	result, err := s.notifications.Ack(id)
	if err != nil {
		return AckResult{}, err
	}
	if err := s.syncBadges(); err != nil {
		return result, err
	}
	return result, nil
}

// AcknowledgeAll marks every notification read, zeroing the rail bell and every
// project dot.
func (s *Shell) AcknowledgeAll() (AckResult, error) {
	result := s.notifications.AckAll()
	if err := s.syncBadges(); err != nil {
		return result, err
	}
	return result, nil
}

// RetractAcknowledgement makes the entries of an acknowledgement unread again,
// because the daemon never heard of it.
func (s *Shell) RetractAcknowledgement(ack AckResult) error {
	s.notifications.Unack(ack)
	return s.syncBadges()
}

// SelectTheme hot swaps the active theme and repaints every pane.
func (s *Shell) SelectTheme(id string) (ThemeUpdate, error) {
	update, err := s.settings.SelectTheme(id)
	if err != nil {
		return ThemeUpdate{}, err
	}
	if err := s.persist(); err != nil {
		return update, err
	}
	return update, nil
}

// SetAccentToken applies and saves the user's palette colour.
func (s *Shell) SetAccentToken(token string) (ThemeUpdate, error) {
	update, err := s.settings.SetAccentToken(token)
	if err != nil {
		return ThemeUpdate{}, err
	}
	return update, s.persist()
}

// SetPreserveHoneyAccent locks or releases the amber accent.
func (s *Shell) SetPreserveHoneyAccent(enabled bool) (ThemeUpdate, error) {
	update, err := s.settings.SetPreserveHoneyAccent(enabled)
	if err != nil {
		return ThemeUpdate{}, err
	}
	if err := s.persist(); err != nil {
		return update, err
	}
	return update, nil
}

// Onboarding returns the first run wizard controller.
func (s *Shell) Onboarding() *OnboardingController { return s.onboarding }

// OpenOnboarding shows the welcome wizard from its first page. The app.onboarding
// command calls it again whenever the user wants to rerun the tour.
func (s *Shell) OpenOnboarding() OnboardingSnapshot { return s.onboarding.Open() }

// CompleteOnboarding finishes the wizard and persists the completion flag.
func (s *Shell) CompleteOnboarding() error {
	s.onboarding.Complete()
	return s.persist()
}

// SkipOnboarding dismisses the wizard and persists the completion flag.
func (s *Shell) SkipOnboarding() error {
	s.onboarding.Skip()
	return s.persist()
}

// ResetOnboarding forgets the completion flag so the wizard opens again.
func (s *Shell) ResetOnboarding() error {
	s.onboarding.Reset()
	return s.persist()
}

// Appearance snapshots the interface zoom, typography and background state.
func (s *Shell) Appearance() AppearanceUpdate { return s.settings.Appearance() }

// UIScale returns the interface zoom factor.
func (s *Shell) UIScale() float64 { return s.settings.UIScale() }

// BackgroundRun reports whether the app stays resident in the menu bar when the
// window closes.
func (s *Shell) BackgroundRun() bool { return s.settings.BackgroundRun() }

// CodeLigatures reports whether programming ligatures are enabled in code and
// diff views.
func (s *Shell) CodeLigatures() bool { return s.settings.CodeLigatures() }

// UserAvatar returns the stored avatar reference inside the settings folder,
// empty while the window shows the default letter avatar.
func (s *Shell) UserAvatar() string { return s.settings.UserAvatar() }

// SetUIScale sets the interface zoom factor and persists it.
func (s *Shell) SetUIScale(scale float64) (AppearanceUpdate, error) {
	return s.applyAppearance(func() (AppearanceUpdate, error) { return s.settings.SetUIScale(scale) })
}

// ZoomIn raises the interface zoom one step and persists it. It stops where the
// window has no room for more.
func (s *Shell) ZoomIn() (AppearanceUpdate, error) {
	if s.ZoomHeld() {
		return s.settings.Appearance(), nil
	}
	return s.applyAppearance(s.settings.ZoomIn)
}

// ZoomOut lowers the interface zoom one step and persists it. A step that the
// window has no room to show starts from the zoom on screen, so that each press
// is seen.
func (s *Shell) ZoomOut() (AppearanceUpdate, error) {
	if s.ZoomHeld() {
		below := math.Floor((s.Zoom()-2*zoomNoise)/UIScaleStep) * UIScaleStep
		return s.SetUIScale(below)
	}
	return s.applyAppearance(s.settings.ZoomOut)
}

// ZoomReset restores the interface zoom to 100 percent and persists it.
func (s *Shell) ZoomReset() (AppearanceUpdate, error) {
	return s.applyAppearance(s.settings.ZoomReset)
}

// SetFonts replaces the interface, code and terminal fonts and persists them.
func (s *Shell) SetFonts(fonts FontSettings) (AppearanceUpdate, error) {
	return s.applyAppearance(func() (AppearanceUpdate, error) { return s.settings.SetFonts(fonts) })
}

// SetCodeLigatures toggles programming ligatures in code and diff views and
// persists the change.
func (s *Shell) SetCodeLigatures(enabled bool) (AppearanceUpdate, error) {
	return s.applyAppearance(func() (AppearanceUpdate, error) { return s.settings.SetCodeLigatures(enabled) })
}

// SetBackgroundRun turns menu bar residency on or off and persists it.
func (s *Shell) SetBackgroundRun(enabled bool) (AppearanceUpdate, error) {
	return s.applyAppearance(func() (AppearanceUpdate, error) { return s.settings.SetBackgroundRun(enabled) })
}

// SetUserAvatar records the avatar the window keeps inside its settings folder
// and persists it, bumping the avatar revision so the transcript repaints. The
// empty reference resets the avatar to the default letter plate.
func (s *Shell) SetUserAvatar(reference string) (AppearanceUpdate, error) {
	return s.applyAppearance(func() (AppearanceUpdate, error) { return s.settings.SetUserAvatar(reference) })
}

// Locale returns the active display language code.
func (s *Shell) Locale() string { return s.settings.Locale() }

// SetLocale switches the display language and persists it. Any locale code or
// alias of an active language plugin is accepted.
func (s *Shell) SetLocale(locale string) (AppearanceUpdate, error) {
	return s.applyAppearance(func() (AppearanceUpdate, error) { return s.settings.SetLocale(locale) })
}

// LocalePlugins returns the metadata of every active language plugin.
func (s *Shell) LocalePlugins() []i18n.LanguagePlugin {
	return s.settings.LocalePlugins()
}

// ReloadLocales rescans the external language pack folders, merges them over
// the built-in languages and persists any locale fallback. It returns the
// active language plugins after the scan.
func (s *Shell) ReloadLocales() ([]i18n.LanguagePlugin, error) {
	plugins, err := s.settings.ReloadLocales()
	if err != nil {
		return nil, err
	}
	s.stage.SetBounds(s.Bounds().Stage)
	if err := s.persist(); err != nil {
		return plugins, err
	}
	return plugins, nil
}

// applyAppearance runs one settings change and writes the config back, so an
// accepted zoom or font change survives a restart.
func (s *Shell) applyAppearance(change func() (AppearanceUpdate, error)) (AppearanceUpdate, error) {
	update, err := change()
	if err != nil {
		return AppearanceUpdate{}, err
	}
	s.stage.SetBounds(s.Bounds().Stage)
	if err := s.persist(); err != nil {
		return update, err
	}
	return update, nil
}

// Menu renders the system menu bar and the tray from the live shell state.
func (s *Shell) Menu() SystemMenuModel { return BuildSystemMenu(s.menuState()) }

// menuState projects the live shell state onto the menu model input.
func (s *Shell) menuState() MenuState {
	state, hasBadges := s.notifications.BadgeState()
	unread := s.notifications.Unread()
	hasAlert := false
	if hasBadges {
		hasAlert = state.HasAlert
	}
	return MenuState{
		Platform:          s.platform,
		ActiveBees:        s.activeBees,
		PendingReview:     s.pendingReview,
		Unread:            unread,
		HasAlert:          hasAlert,
		ThemeName:         s.registry.Active().Name,
		StageView:         string(s.stage.View()),
		PaletteOpen:       s.palette != nil && s.palette.IsOpen(),
		NotificationsOpen: s.notifications.IsOpen(),
		PluginCount:       len(s.settings.Plugins()),
		DeckWidth:         s.deck.Width(),
	}
}

// Status is the structured snapshot the CLI prints and the host logs.
type Status struct {
	Platform            Platform                         `json:"platform"`
	Layout              Layout                           `json:"layout"`
	Bounds              Bounds                           `json:"bounds"`
	Theme               ThemeOption                      `json:"theme"`
	Themes              []ThemeOption                    `json:"themes"`
	PreserveHoneyAccent bool                             `json:"preserveHoneyAccent"`
	StageView           string                           `json:"stageView"`
	RailMode            rail.Mode                        `json:"railMode"`
	ActiveProject       string                           `json:"activeProject,omitempty"`
	SelectedChannel     string                           `json:"selectedChannel,omitempty"`
	SidebarCollapsed    bool                             `json:"sidebarCollapsed"`
	DeckWidth           int                              `json:"deckWidth"`
	DeckCollapsed       bool                             `json:"deckCollapsed"`
	DeckTab             deck.TabID                       `json:"deckTab"`
	UsageExpanded       bool                             `json:"usageExpanded"`
	PaletteOpen         bool                             `json:"paletteOpen"`
	NotificationsOpen   bool                             `json:"notificationsOpen"`
	SettingsOpen        bool                             `json:"settingsOpen"`
	Unread              int64                            `json:"unread"`
	BadgeState          *protocol.NotificationBadgeState `json:"badgeState,omitempty"`
	ActiveBees          int                              `json:"activeBees"`
	PendingReview       int                              `json:"pendingReview"`
	Plugins             []PluginView                     `json:"plugins"`
	Commands            int                              `json:"commands"`
	Menu                SystemMenuModel                  `json:"menu"`
	DaemonConnected     bool                             `json:"daemonConnected"`
	DaemonEndpoint      string                           `json:"daemonEndpoint,omitempty"`
	ConfigPath          string                           `json:"configPath,omitempty"`
}

// Status snapshots the shell state for the CLI and for logging.
func (s *Shell) Status() Status {
	badges, hasBadges := s.notifications.BadgeState()
	status := Status{
		Platform:            s.platform,
		Layout:              s.Layout(),
		Bounds:              s.Bounds(),
		Theme:               s.settings.ActiveTheme(),
		Themes:              s.settings.Themes(),
		PreserveHoneyAccent: s.settings.PreserveHoneyAccent(),
		StageView:           string(s.stage.View()),
		RailMode:            s.rail.Mode(),
		ActiveProject:       s.rail.ActiveProjectID(),
		SelectedChannel:     s.sidebar.SelectedID(),
		SidebarCollapsed:    s.sidebar.Collapsed(),
		DeckWidth:           s.deck.Width(),
		DeckCollapsed:       s.deck.Collapsed(),
		DeckTab:             s.deck.Active(),
		UsageExpanded:       s.usage.Expanded(),
		PaletteOpen:         s.palette != nil && s.palette.IsOpen(),
		NotificationsOpen:   s.notifications.IsOpen(),
		SettingsOpen:        s.settingsOpen,
		Unread:              s.notifications.Unread(),
		ActiveBees:          s.activeBees,
		PendingReview:       s.pendingReview,
		Plugins:             s.settings.Plugins(),
		Commands:            s.index.Len(),
		Menu:                s.Menu(),
		DaemonConnected:     s.daemonConnected,
		ConfigPath:          s.cfgPath,
	}
	if s.daemon != nil {
		status.DaemonEndpoint = s.daemon.Endpoint()
	}
	if hasBadges {
		state := cloneBadgeState(badges)
		status.BadgeState = &state
	}
	return status
}
