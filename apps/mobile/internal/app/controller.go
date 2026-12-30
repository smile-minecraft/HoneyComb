package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ErrEmptyPayload reports an event whose payload is missing.
var ErrEmptyPayload = errors.New("app: empty event payload")

// ErrInvalidTheme reports a theme that was not built from a validated palette.
var ErrInvalidTheme = errors.New("app: theme was not built by NewTheme")

// ErrUnknownTheme reports a theme id the shared catalog of pkg/protocol does
// not know, neither as a canonical id nor as a retired spelling of one.
var ErrUnknownTheme = errors.New("app: unknown theme id")

// Event types the companion broker pushes on its event stream.
const (
	// KindBadgeUpdated carries a protocol.NotificationBadgeState payload.
	KindBadgeUpdated = "notification.badge.updated"
	// KindPlanHexMapUpdated carries a protocol.PlanHexMapSnapshot payload.
	KindPlanHexMapUpdated = "plan.hexmap.updated"
	// KindUsageUpdated is the event honeycombd publishes when an agent reported
	// the usage and context of a session. The daemon names the session in the
	// payload and holds the snapshot itself, so a client reads usage.get for the
	// session it names; a broker that publishes the snapshot on the event
	// carries it in the payload instead.
	KindUsageUpdated = "usage.reported"
	// KindSessionCreated carries a client.Session payload.
	KindSessionCreated = "session.created"
	// KindSessionMessage carries a client.SessionMessage payload.
	KindSessionMessage = "session.message"
	// KindSessionState reports that the live state of one session changed. The
	// payload names the session; the host refetches session.state.
	KindSessionState = "session.state"
	// KindSessionUpdated reports that a stored session changed. The payload
	// names the session; the host refetches session.list.
	KindSessionUpdated = "session.updated"
	// KindSessionDeleted reports that a session is gone. The payload names the
	// session, whose transcript and live state the companion forgets.
	KindSessionDeleted = "session.deleted"
	// KindSessionRenamed carries the renamed client.Session, the way
	// KindSessionCreated carries a new one.
	KindSessionRenamed = "session.renamed"
)

// Controller is the headless companion client: the active bottom tab plus the
// state of the four destinations. Every method is safe for concurrent use.
type Controller struct {
	theme     Theme
	mu        sync.RWMutex
	active    Tab
	bots      *BotsState
	hive      *HiveState
	agent     *AgentState
	usage     *UsageState
	genui     *genui.Store
	workspace *WorkspaceState
}

// NewController returns a companion client on the Bots tab. A nil clock falls
// back to time.Now for the kill switch confirmation window.
func NewController(theme Theme, now func() time.Time) *Controller {
	agent := NewAgentState()
	return &Controller{
		theme:     theme,
		active:    TabBots,
		bots:      NewBotsState(),
		hive:      NewHiveState(),
		agent:     agent,
		workspace: &WorkspaceState{agent: agent},
		usage:     NewUsageState(now),
		genui:     genui.NewStore(),
	}
}

// Theme returns the token resolver of the active theme.
func (c *Controller) Theme() Theme {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.theme
}

// SetTheme switches the companion client to another validated theme, for
// example after the operator picked a different VS Code theme on the desktop.
// A zero Theme that was never built by NewTheme is rejected.
func (c *Controller) SetTheme(theme Theme) error {
	if theme.tokens == nil {
		return ErrInvalidTheme
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.theme = theme
	return nil
}

// ThemeForID resolves one theme id the broker reports into the token resolver
// the companion paints with. Both the canonical ids of pkg/protocol.ThemeCatalog
// and the retired spellings that still resolve to one of them are accepted, so a
// daemon that persisted an older id keeps theming the phone.
func ThemeForID(id string) (Theme, error) {
	canonical := protocol.NormalizeThemeID(id)
	if canonical == "" {
		return Theme{}, fmt.Errorf("%w: %q", ErrUnknownTheme, id)
	}
	for _, palette := range protocol.ThemeCatalog() {
		if palette.ID != canonical {
			continue
		}
		return NewTheme(palette)
	}
	return Theme{}, fmt.Errorf("%w: %q", ErrUnknownTheme, id)
}

// ActiveTab returns the destination currently shown.
func (c *Controller) ActiveTab() Tab {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.active
}

// SelectTab switches the bottom tab bar to one destination.
func (c *Controller) SelectTab(tab Tab) error {
	if !tab.IsValid() {
		return fmt.Errorf("%w: %q", ErrUnknownTab, tab)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active = tab
	return nil
}

// Bots returns the state of the Bots tab.
func (c *Controller) Bots() *BotsState { return c.bots }

// Hive returns the state of the Hive tab.
func (c *Controller) Hive() *HiveState { return c.hive }

// Agent returns the state of the Agent tab.
func (c *Controller) Agent() *AgentState { return c.agent }

// Usage returns the state of the Usage tab.
func (c *Controller) Usage() *UsageState { return c.usage }

// Workspace returns the project file and terminal state.
func (c *Controller) Workspace() *WorkspaceState { return c.workspace }

// TabItems returns the rendered state of every bottom tab button in bar order.
func (c *Controller) TabItems() []TabItem {
	c.mu.RLock()
	active := c.active
	c.mu.RUnlock()
	badges := map[Tab]int64{
		TabBots:  c.bots.TotalUnread(),
		TabAgent: int64(c.agent.PendingQuestions()) + int64(len(c.genui.DecisionCards(genui.MaxDecisionCards))),
	}
	items := make([]TabItem, 0, len(tabOrder))
	for _, tab := range tabOrder {
		items = append(items, TabItem{
			Tab:      tab,
			Title:    tab.Title(),
			Selected: tab == active,
			Badge:    badges[tab],
		})
	}
	return items
}

// ApplyEvent applies one gateway event to the matching destination. It matches
// the signature of an event stream handler, so it can be wired directly into
// the subscription. Events for surfaces the companion client does not render
// are ignored.
func (c *Controller) ApplyEvent(event client.Event) error {
	switch event.Type {
	case KindBadgeUpdated:
		var badge protocol.NotificationBadgeState
		if err := decodePayload(event, &badge); err != nil {
			return err
		}
		return c.bots.ApplyBadge(badge)
	case KindPlanHexMapUpdated:
		var snapshot protocol.PlanHexMapSnapshot
		if err := decodePayload(event, &snapshot); err != nil {
			return err
		}
		return c.hive.ApplySnapshot(snapshot)
	case KindUsageUpdated:
		var snapshot protocol.UsageAndContextSnapshot
		if err := decodePayload(event, &snapshot); err != nil {
			return err
		}
		return c.usage.ApplySnapshot(snapshot)
	case KindSessionMessage:
		var message client.SessionMessage
		if err := decodePayload(event, &message); err != nil {
			return err
		}
		c.agent.ApplyMessage(message)
		return nil
	case KindSessionCreated, KindSessionRenamed:
		var session client.Session
		if err := decodePayload(event, &session); err != nil {
			return err
		}
		if session.ID == "" {
			return fmt.Errorf("%w: %s event names no session", ErrEmptyPayload, event.Type)
		}
		c.agent.UpsertSession(session)
		return nil
	case KindSessionDeleted:
		var deleted struct {
			SessionID string `json:"sessionId"`
		}
		if err := decodePayload(event, &deleted); err != nil {
			return err
		}
		if deleted.SessionID == "" {
			return fmt.Errorf("%w: %s event names no session", ErrEmptyPayload, event.Type)
		}
		c.agent.RemoveSession(deleted.SessionID)
		return nil
	case KindSessionState, KindSessionUpdated:
		// The payload names the session; the host refetches its state or the
		// session list through the gateway.
		return nil
	default:
		if isGenUIEventKind(event.Type) {
			return c.genui.ApplyEvent(event.Type, event.Payload)
		}
		return nil
	}
}

// decodePayload unmarshals one event payload and names the event type on
// failure.
func decodePayload(event client.Event, target any) error {
	if len(event.Payload) == 0 {
		return fmt.Errorf("%w: %s event carries no payload", ErrEmptyPayload, event.Type)
	}
	if err := json.Unmarshal(event.Payload, target); err != nil {
		return fmt.Errorf("app: decode %s payload: %w", event.Type, err)
	}
	return nil
}
