package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ErrEmptyPayload reports an event whose payload is missing.
var ErrEmptyPayload = errors.New("app: empty event payload")

// ErrInvalidTheme reports a theme that was not built from a validated palette.
var ErrInvalidTheme = errors.New("app: theme was not built by NewTheme")

// Event kinds that the companion broker pushes to the mobile client.
const (
	// KindBadgeUpdated carries a protocol.NotificationBadgeState payload.
	KindBadgeUpdated = "notification.badge.updated"
	// KindPlanHexMapUpdated carries a protocol.PlanHexMapSnapshot payload.
	KindPlanHexMapUpdated = "plan.hexmap.updated"
	// KindApprovalUpdated carries one protocol.ApprovalCard payload.
	KindApprovalUpdated = "approval.updated"
	// KindUsageUpdated carries a protocol.UsageAndContextSnapshot payload.
	KindUsageUpdated = "usage.updated"
)

// Controller is the headless companion client: the active bottom tab plus the
// state of the four destinations. Every method is safe for concurrent use.
type Controller struct {
	theme     Theme
	mu        sync.RWMutex
	active    Tab
	bots      *BotsState
	hive      *HiveState
	approvals *ApprovalsState
	usage     *UsageState
	genui     *genui.Store
}

// NewController returns a companion client on the Bots tab. A nil clock falls
// back to time.Now for the kill switch confirmation window.
func NewController(theme Theme, now func() time.Time) *Controller {
	return &Controller{
		theme:     theme,
		active:    TabBots,
		bots:      NewBotsState(),
		hive:      NewHiveState(),
		approvals: NewApprovalsState(),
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

// Approvals returns the state of the Approvals tab.
func (c *Controller) Approvals() *ApprovalsState { return c.approvals }

// Usage returns the state of the Usage tab.
func (c *Controller) Usage() *UsageState { return c.usage }

// TabItems returns the rendered state of every bottom tab button in bar order.
func (c *Controller) TabItems() []TabItem {
	c.mu.RLock()
	active := c.active
	c.mu.RUnlock()
	badges := map[Tab]int64{
		TabBots:      c.bots.TotalUnread(),
		TabApprovals: int64(c.approvals.Pending()) + int64(len(c.genui.DecisionCards(genui.MaxDecisionCards))),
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

// ApplyEvent applies one broker event to the matching destination. It matches
// the signature of remote.EventHandler, so it can be wired directly into the
// reconnect loop. Events for surfaces the companion client does not render are
// ignored.
func (c *Controller) ApplyEvent(event protocol.Event) error {
	switch event.Kind {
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
	case KindApprovalUpdated:
		var card protocol.ApprovalCard
		if err := decodePayload(event, &card); err != nil {
			return err
		}
		return c.approvals.Upsert(card)
	case KindUsageUpdated:
		var snapshot protocol.UsageAndContextSnapshot
		if err := decodePayload(event, &snapshot); err != nil {
			return err
		}
		return c.usage.ApplySnapshot(snapshot)
	default:
		if isGenUIEventKind(event.Kind) {
			return c.genui.ApplyEvent(event)
		}
		return nil
	}
}

// decodePayload unmarshals one event payload and names the event kind on
// failure.
func decodePayload(event protocol.Event, target any) error {
	if len(event.Payload) == 0 {
		return fmt.Errorf("%w: %s event carries no payload", ErrEmptyPayload, event.Kind)
	}
	if err := json.Unmarshal(event.Payload, target); err != nil {
		return fmt.Errorf("app: decode %s payload: %w", event.Kind, err)
	}
	return nil
}
