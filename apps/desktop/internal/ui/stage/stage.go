// Package stage implements the state model, geometry, interaction logic, and
// declarative render commands of the HoneyComb Studio primary canvas.
//
// The canvas holds three first-class views: the WorkBee hexagonal plan map,
// the multi-column work board, and the lead-agent conversation stream. The
// package is a pure state machine driven by pkg/protocol values: it performs no
// I/O, spawns no processes, never reads the store, and never writes a colour
// literal. Every paint value is a semantic Token, every interaction returns an
// Outcome describing what the host should do next, and every pixel is derived
// from the bounds the host hands to Controller.SetBounds.
package stage

import (
	"errors"
	"fmt"
	"math"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// View identifies one of the three primary stage views.
type View string

const (
	// ViewHexMap is the WorkBee hexagonal task map.
	ViewHexMap View = "hex_map"
	// ViewKanban is the horizontal multi-column work board.
	ViewKanban View = "kanban"
	// ViewConversation is the lead-agent conversation stream.
	ViewConversation View = "conversation"
)

// stageViews lists the primary views in switcher order.
var stageViews = []View{ViewHexMap, ViewKanban, ViewConversation}

// ViewValues returns every primary stage view in switcher order.
func ViewValues() []View { return append([]View(nil), stageViews...) }

// IsValid reports whether v is a primary stage view.
func (v View) IsValid() bool {
	for _, known := range stageViews {
		if v == known {
			return true
		}
	}
	return false
}

// viewIndex returns the switcher index of a view, or -1 when unknown.
func viewIndex(v View) int {
	for i, known := range stageViews {
		if v == known {
			return i
		}
	}
	return -1
}

// viewLabel returns the switcher label of a stage view.
func viewLabel(v View) string {
	switch v {
	case ViewHexMap:
		return "Hex Map"
	case ViewKanban:
		return "Kanban"
	case ViewConversation:
		return "Conversation"
	default:
		return string(v)
	}
}

// shortViewLabel names a stage view in a tab too narrow for its full label.
func shortViewLabel(v View) string {
	switch v {
	case ViewHexMap:
		return "Map"
	case ViewKanban:
		return "Tasks"
	case ViewConversation:
		return "Chat"
	default:
		return string(v)
	}
}

// ErrUnknownView is returned when a caller names a view outside the three
// primary stage views.
var ErrUnknownView = errors.New("stage: unknown view")

// Key names a keyboard input the controller routes to the active view. Every
// other single-rune key is treated as typed text.
const (
	KeyEscape    = "escape"
	KeyEnter     = "enter"
	KeyBackspace = "backspace"
	KeyTab       = "tab"
)

// ActionKind names the host-visible effect one stage interaction requests.
type ActionKind string

const (
	// ActionNone means the interaction changed local state only.
	ActionNone ActionKind = ""
	// ActionSwitchView asks the host to show View.
	ActionSwitchView ActionKind = "switch_view"
	// ActionSelectWork reports that a tile, bee, or card was selected.
	ActionSelectWork ActionKind = "select_work"
	// ActionClearSelection reports that the active selection was dismissed.
	ActionClearSelection ActionKind = "clear_selection"
	// ActionLocateInHexMap reports that the hex map now shows and selects WorkID.
	ActionLocateInHexMap ActionKind = "locate_in_hex_map"
	// ActionOpenDeck asks the host to open a right-hand deck panel.
	ActionOpenDeck ActionKind = "open_deck"
	// ActionToggleWorkCard reports that a board card expanded or collapsed.
	ActionToggleWorkCard ActionKind = "toggle_work_card"
	// ActionToggleColumn reports that a board column expanded or collapsed.
	ActionToggleColumn ActionKind = "toggle_column"
	// ActionToggleWorkGroup reports that a transcript work group expanded or collapsed.
	ActionToggleWorkGroup ActionKind = "toggle_work_group"
	// ActionToggleStatusFilter reports a change of the board status filter.
	ActionToggleStatusFilter ActionKind = "toggle_status_filter"
	// ActionClearFilter reports that the board status filter was cleared.
	ActionClearFilter ActionKind = "clear_filter"
	// ActionSendMessage reports a submitted composer draft.
	ActionSendMessage ActionKind = "send_message"
)

// DeckPanel identifies the right-hand workspace panel a stage action opens.
type DeckPanel string

const (
	// DeckPanelDiff is the diff panel.
	DeckPanelDiff DeckPanel = "diff"
	// DeckPanelTerminal is the terminal panel.
	DeckPanelTerminal DeckPanel = "terminal"
)

// Outcome reports what one interaction did and which follow-up effect the
// host should apply. A false Handled value means the input missed every
// interactive element of the active view.
type Outcome struct {
	Handled   bool
	Changed   bool
	Action    ActionKind
	View      View
	WorkID    string
	RunID     string
	GroupID   string
	Text      string
	Panel     DeckPanel
	Status    protocol.WorkStatus
	Collapsed bool
}

// Button is one clickable control emitted by a stage view.
type Button struct {
	Label   string
	Rect    Rect
	Action  ActionKind
	Panel   DeckPanel
	WorkID  string
	Fill    Token
	Text    Token
	Enabled bool
}

// buttonAt returns the first enabled button that contains p.
func buttonAt(buttons []Button, p Point) (Button, bool) {
	for _, button := range buttons {
		if button.Enabled && button.Rect.Contains(p) {
			return button, true
		}
	}
	return Button{}, false
}

// Switcher chrome metrics.
const (
	switcherHeight   = 44.0
	switcherPadding  = 12.0
	switcherTabWidth = 132.0
	switcherTabGap   = 8.0
	switcherTabHigh  = 30.0
)

// SwitcherHeight is the height of the view switcher bar at the top of the
// canvas. A host that renders the active view as native widgets lays them out
// below this bar, over the same canvas rectangle, so the switcher keeps its
// pointer targets.
const SwitcherHeight = switcherHeight

// ChromeDensity is how much the bar at the top of the canvas can show. The
// tabs sit on its left and the buttons of the host on its right, so both sides
// read the same value and give way together instead of overlapping.
type ChromeDensity int

// The densities, from the widest canvas to the narrowest.
const (
	// ChromeFull shows every button with its full label.
	ChromeFull ChromeDensity = iota
	// ChromeCompact shows every button and shortens the longest label.
	ChromeCompact
	// ChromeTight keeps the buttons that change what the window shows.
	ChromeTight
	// ChromeMinimal keeps the deck button alone.
	ChromeMinimal
)

// chromeDensities pairs each density with the canvas width it starts at and
// the room it leaves for the buttons of the host.
var chromeDensities = []struct {
	density  ChromeDensity
	minWidth float64
	reserve  float64
}{
	{ChromeFull, 900, 480},
	{ChromeCompact, 640, 380},
	{ChromeTight, 420, 210},
	{ChromeMinimal, 0, 66},
}

// ChromeDensity reports what fits in the bar of the current canvas.
func (c *Controller) ChromeDensity() ChromeDensity {
	density, _ := c.chromeRoom()
	return density
}

// chromeRoom returns the density of the bar and the room its buttons take.
func (c *Controller) chromeRoom() (ChromeDensity, float64) {
	for _, entry := range chromeDensities {
		if c.bounds.Width >= entry.minWidth {
			return entry.density, entry.reserve
		}
	}
	last := chromeDensities[len(chromeDensities)-1]
	return last.density, last.reserve
}

// Controller owns the three primary stage views, keeps them sized to one
// canvas, and routes every interaction to the active view.
type Controller struct {
	view         View
	bounds       Rect
	hexMap       *HexMapView
	kanban       *KanbanView
	conversation *ConversationView
}

// NewController builds a controller with the hex map active.
func NewController(bounds Rect) *Controller {
	c := &Controller{
		view:         ViewHexMap,
		hexMap:       NewHexMapView(),
		kanban:       NewKanbanView(),
		conversation: NewConversationView(),
	}
	c.SetBounds(bounds)
	return c
}

// View returns the active view.
func (c *Controller) View() View { return c.view }

// Bounds returns the canvas rectangle owned by the controller.
func (c *Controller) Bounds() Rect { return c.bounds }

// HexMap returns the hex map view.
func (c *Controller) HexMap() *HexMapView { return c.hexMap }

// Kanban returns the work board view.
func (c *Controller) Kanban() *KanbanView { return c.kanban }

// Conversation returns the conversation view.
func (c *Controller) Conversation() *ConversationView { return c.conversation }

// SetBounds resizes the canvas and every view inside it.
func (c *Controller) SetBounds(bounds Rect) {
	c.bounds = normalizeRect(bounds)
	body := c.bodyBounds()
	c.hexMap.SetBounds(body)
	c.kanban.SetBounds(body)
	c.conversation.SetBounds(body)
}

// bodyBounds returns the canvas area below the view switcher bar.
func (c *Controller) bodyBounds() Rect {
	height := c.bounds.Height - switcherHeight
	if height < 0 {
		height = 0
	}
	return Rect{X: c.bounds.X, Y: c.bounds.Y + switcherHeight, Width: c.bounds.Width, Height: height}
}

// SetView switches the active view, rejecting unknown view names.
func (c *Controller) SetView(v View) error {
	if !v.IsValid() {
		return fmt.Errorf("%w: %q", ErrUnknownView, string(v))
	}
	c.view = v
	return nil
}

// ApplyHexMapSnapshot replaces the hex map projection.
func (c *Controller) ApplyHexMapSnapshot(snapshot protocol.PlanHexMapSnapshot) {
	c.hexMap.Apply(snapshot)
}

// ApplyWorkItems replaces the work board items.
func (c *Controller) ApplyWorkItems(items []protocol.WorkItem) {
	c.kanban.Apply(items)
}

// ApplyStreamEvent folds one incremental conversation stream event.
func (c *Controller) ApplyStreamEvent(ev protocol.AgentStreamEvent) {
	c.conversation.ApplyStreamEvent(ev)
}

// UpsertWorkGroup installs an authoritative transcript work group.
func (c *Controller) UpsertWorkGroup(group protocol.TurnWorkGroup) {
	c.conversation.UpsertWorkGroup(group)
}

// UpsertUIArtifact installs an inline GenUI card in the transcript.
func (c *Controller) UpsertUIArtifact(artifactID, title string, revision int) bool {
	return c.conversation.UpsertUIArtifact(artifactID, title, revision)
}

// CloseUIArtifact drops an inline GenUI card from the transcript.
func (c *Controller) CloseUIArtifact(artifactID string) bool {
	return c.conversation.CloseUIArtifact(artifactID)
}

// switcherTabRect returns the rectangle of the switcher tab at index. Tabs keep
// their design width on wide canvases and shrink together, down to zero, so the
// switcher never reaches the buttons of the host on its right.
func (c *Controller) switcherTabRect(index int) Rect {
	tabs := float64(len(stageViews))
	gaps := switcherTabGap * (tabs - 1)
	_, reserve := c.chromeRoom()
	available := c.bounds.Width - 2*switcherPadding - gaps - reserve
	if available < 0 {
		available = 0
	}
	width := math.Min(switcherTabWidth, available/tabs)
	x := c.bounds.X + switcherPadding + float64(index)*(width+switcherTabGap)
	y := c.bounds.Y + (switcherHeight-switcherTabHigh)/2
	return Rect{X: x, Y: y, Width: width, Height: switcherTabHigh}
}

// SwitcherRight returns the right edge of the last view tab.
func (c *Controller) SwitcherRight() float64 {
	return c.switcherTabRect(len(stageViews) - 1).Right()
}

// switcherViewAt returns the view whose switcher tab contains p.
func (c *Controller) switcherViewAt(p Point) (View, bool) {
	for i, view := range stageViews {
		if c.switcherTabRect(i).Contains(p) {
			return view, true
		}
	}
	return "", false
}

// switchView activates view and reports whether the active view changed.
func (c *Controller) switchView(view View) Outcome {
	changed := c.view != view
	c.view = view
	return Outcome{Handled: true, Changed: changed, Action: ActionSwitchView, View: view}
}

// Click routes a canvas click to the view switcher or the active view, and
// resolves the cross-view locate action raised by the board.
func (c *Controller) Click(p Point) Outcome {
	if view, ok := c.switcherViewAt(p); ok {
		return c.switchView(view)
	}
	var out Outcome
	switch c.view {
	case ViewHexMap:
		out = c.hexMap.Click(p)
	case ViewKanban:
		out = c.kanban.Click(p)
	case ViewConversation:
		out = c.conversation.Click(p)
	}
	if out.Action == ActionLocateInHexMap {
		return c.LocateInHexMap(out.WorkID)
	}
	out.View = c.view
	return out
}

// Key routes a key press to the view switcher or the active view. The digits
// 1, 2, and 3 jump straight to a view and tab cycles through them.
func (c *Controller) Key(key string) Outcome {
	switch key {
	case "1":
		return c.switchView(ViewHexMap)
	case "2":
		return c.switchView(ViewKanban)
	case "3":
		return c.switchView(ViewConversation)
	case KeyTab:
		return c.switchView(stageViews[(viewIndex(c.view)+1)%len(stageViews)])
	}
	var out Outcome
	switch c.view {
	case ViewHexMap:
		out = c.hexMap.Key(key)
	case ViewKanban:
		out = c.kanban.Key(key)
	case ViewConversation:
		out = c.conversation.Key(key)
	}
	out.View = c.view
	return out
}

// LocateInHexMap switches to the hex map and selects the tile of workID. It is
// the cross-view jump raised by the board's card action.
func (c *Controller) LocateInHexMap(workID string) Outcome {
	previousView := c.view
	previousSelection := c.hexMap.Selection()
	c.view = ViewHexMap
	if !c.hexMap.SelectWork(workID) {
		c.hexMap.ClearSelection()
	}
	selection := c.hexMap.Selection()
	return Outcome{
		Handled: true,
		Changed: previousView != c.view || previousSelection != selection,
		Action:  ActionLocateInHexMap,
		View:    ViewHexMap,
		WorkID:  workID,
		RunID:   selection.RunID,
	}
}

// Render emits the declarative draw commands of the active view, prefixed by
// the canvas background and the three-tab view switcher.
func (c *Controller) Render(timeMs int64) []DrawCommand {
	commands := make([]DrawCommand, 0, 8)
	if c.bounds.Width > 0 && c.bounds.Height > 0 {
		commands = append(commands, roundRectCmd("stage.canvas", c.bounds, 0, TokenCanvas, 1, TokenNone, 0, LayerBackground))
	}
	commands = append(commands, c.switcherCommands()...)
	switch c.view {
	case ViewHexMap:
		commands = append(commands, c.hexMap.Render(timeMs)...)
	case ViewKanban:
		commands = append(commands, c.kanban.Render(timeMs)...)
	case ViewConversation:
		commands = append(commands, c.conversation.Render(timeMs)...)
	}
	return commands
}

// RenderChrome emits the canvas background and the view switcher without any
// view content. A host that renders the conversation stream as native widgets
// paints this instead of Render, so the switcher keeps working over the native
// stream without the canvas painting a second copy of the transcript behind it.
func (c *Controller) RenderChrome() []DrawCommand {
	commands := make([]DrawCommand, 0, 8)
	if c.bounds.Width > 0 && c.bounds.Height > 0 {
		commands = append(commands, roundRectCmd("stage.canvas", c.bounds, 0, TokenCanvas, 1, TokenNone, 0, LayerBackground))
	}
	return append(commands, c.switcherCommands()...)
}

// ClickChrome routes a canvas press to the view switcher alone. A press that
// misses every tab is unhandled, so the native content over the canvas keeps
// its own pointer targets.
func (c *Controller) ClickChrome(p Point) Outcome {
	if view, ok := c.switcherViewAt(p); ok {
		return c.switchView(view)
	}
	return Outcome{}
}

// switcherCommands builds the commands of the view switcher tabs.
func (c *Controller) switcherCommands() []DrawCommand {
	commands := make([]DrawCommand, 0, len(stageViews)*2)
	for i, view := range stageViews {
		rect := c.switcherTabRect(i)
		fill := TokenSurface
		textToken := TokenTextMuted
		if view == c.view {
			fill = TokenActive
			textToken = TokenTextPrimary
		}
		label, room := viewLabel(view), math.Max(0, rect.Width-12)
		if textWidth(viewLabel(ViewConversation), FontSizeButton) > room {
			// The three tabs switch together, so the bar never mixes styles.
			label, room = shortViewLabel(view), math.Max(0, rect.Width-6)
		}
		commands = append(commands,
			roundRectCmd("stage.view.tab", rect, 8, fill, 1, TokenHairline, 1, LayerChrome),
			textCmd(
				"stage.view.tab.label",
				truncateTextWidth(label, room, FontSizeButton),
				rect,
				textToken,
				FontSizeButton,
				AlignCenter,
				LayerChrome,
			),
		)
	}
	return finalizeStageCommands(commands)
}
