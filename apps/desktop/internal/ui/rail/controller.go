package rail

import (
	"fmt"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Slot identifiers that are not project IDs.
const (
	// BotDMSlotID is the slot ID of the bot DM mode toggle.
	BotDMSlotID = "bot_dm"
	// DividerSlotID is the slot ID of the divider hairline.
	DividerSlotID = "divider"
	// AddProjectSlotID is the slot ID of the add project button.
	AddProjectSlotID = "add_project"
	// NotificationBellSlotID is the slot ID of the global notification bell.
	NotificationBellSlotID = "notifications"
	// SettingsSlotID is the slot ID of the settings button.
	SettingsSlotID = "settings"
)

// badgeState is the rail-local projection of a server badge snapshot.
type badgeState struct {
	total     int64
	botDM     int64
	byProject map[string]int64
	hasAlert  bool
	updatedAt time.Time
}

// newBadgeState returns an empty projection that is safe to mutate.
func newBadgeState() badgeState {
	return badgeState{byProject: map[string]int64{}}
}

// AcknowledgeTarget selects the rail badge a read acknowledgement refers to.
// ID is the project ID for KindProject and is ignored for the bot DM toggle and
// the notification bell.
type AcknowledgeTarget struct {
	Kind Kind
	ID   string
}

// Controller is the state machine of the 64 px server rail. It is owned by the
// UI goroutine, performs no I/O, and is not safe for concurrent use. The shell
// feeds it badge snapshots and user gestures, then applies the actions it
// emits.
type Controller struct {
	mode            Mode
	projects        []ProjectSlot
	activeProjectID string
	badges          badgeState
}

// NewController builds a rail controller for the given project list. Project
// IDs must be non-empty and unique.
func NewController(projects []ProjectSlot) (*Controller, error) {
	seen := make(map[string]struct{}, len(projects))
	normalized := make([]ProjectSlot, 0, len(projects))
	for i, project := range projects {
		if err := project.Validate(); err != nil {
			return nil, fmt.Errorf("rail: projects[%d]: %w", i, err)
		}
		if _, dup := seen[project.ID]; dup {
			return nil, fmt.Errorf("rail: projects[%d]: duplicate project id %q", i, project.ID)
		}
		seen[project.ID] = struct{}{}
		normalized = append(normalized, project.normalized())
	}
	c := &Controller{mode: ModeProject, projects: normalized, badges: newBadgeState()}
	if len(normalized) > 0 {
		c.activeProjectID = normalized[0].ID
	}
	return c, nil
}

// Mode returns the active rail mode.
func (c *Controller) Mode() Mode { return c.mode }

// ActiveProjectID returns the selected project ID, or an empty string when the
// rail shows no projects.
func (c *Controller) ActiveProjectID() string { return c.activeProjectID }

// Projects returns a copy of the project list in rail order.
func (c *Controller) Projects() []ProjectSlot {
	return append([]ProjectSlot(nil), c.projects...)
}

// TotalUnread returns the aggregate unread count rendered on the bell.
func (c *Controller) TotalUnread() int64 { return c.badges.total }

// BotDMUnread returns the unread count rendered on the bot DM toggle.
func (c *Controller) BotDMUnread() int64 { return c.badges.botDM }

// ProjectUnread returns the unread count rendered on a project slot. Projects
// the rail does not show always report zero.
func (c *Controller) ProjectUnread(id string) int64 { return c.badges.byProject[id] }

// HasAlert reports whether the snapshot carried an unresolved alert.
func (c *Controller) HasAlert() bool { return c.badges.hasAlert }

// BadgesUpdatedAt returns the timestamp of the last applied badge snapshot.
func (c *Controller) BadgesUpdatedAt() time.Time { return c.badges.updatedAt }

// SetMode switches the rail between project and bot DM mode and returns the
// command the shell must apply. Selecting the active mode emits nothing.
func (c *Controller) SetMode(mode Mode) ([]Action, error) {
	if err := mode.Validate(); err != nil {
		return nil, err
	}
	if c.mode == mode {
		return nil, nil
	}
	c.mode = mode
	action := Action{Kind: ActionSelectMode, Mode: mode, Target: KindBotDM}
	if mode == ModeProject {
		action.Target = KindProject
		action.TargetID = c.activeProjectID
	}
	return []Action{action}, nil
}

// ToggleBotDM flips between project mode and bot DM mode.
func (c *Controller) ToggleBotDM() []Action {
	next := ModeBotDM
	if c.mode == ModeBotDM {
		next = ModeProject
	}
	// Both constants are valid modes, so SetMode cannot fail here.
	actions, _ := c.SetMode(next)
	return actions
}

// SelectProject selects a project and switches the rail to project mode.
func (c *Controller) SelectProject(id string) ([]Action, error) {
	if !c.hasProject(id) {
		return nil, fmt.Errorf("rail: unknown project %q", id)
	}
	if c.mode == ModeProject && c.activeProjectID == id {
		return nil, nil
	}
	c.mode = ModeProject
	c.activeProjectID = id
	return []Action{{
		Kind:     ActionSelectProject,
		Target:   KindProject,
		TargetID: id,
		Mode:     ModeProject,
	}}, nil
}

// Activate dispatches a click on one rail slot and returns the emitted actions.
func (c *Controller) Activate(kind Kind, id string) ([]Action, error) {
	switch kind {
	case KindBotDM:
		return c.ToggleBotDM(), nil
	case KindProject:
		return c.SelectProject(id)
	case KindAddProject:
		return []Action{{Kind: ActionAddProject, Target: KindAddProject, Mode: c.mode}}, nil
	case KindNotificationBell:
		return []Action{{
			Kind:     ActionOpenNotifications,
			Target:   KindNotificationBell,
			TargetID: NotificationBellSlotID,
			Mode:     c.mode,
		}}, nil
	case KindSettings:
		return []Action{{
			Kind:     ActionOpenSettings,
			Target:   KindSettings,
			TargetID: SettingsSlotID,
			Mode:     c.mode,
		}}, nil
	case KindDivider:
		return nil, fmt.Errorf("rail: slot kind %q is not interactive", kind)
	default:
		return nil, fmt.Errorf("rail: unknown slot kind %q", kind)
	}
}

// ApplyBadges replaces the rail badge projection from a server snapshot. The
// snapshot must pass protocol validation; an invalid snapshot leaves the
// previous projection untouched.
//
// ByDomain and ByChannel are accepted by the protocol but not rendered by the
// rail, so only the aggregate, bot DM, and per-project counters are projected.
func (c *Controller) ApplyBadges(state protocol.NotificationBadgeState) error {
	if err := state.Validate(); err != nil {
		return fmt.Errorf("rail: invalid badge state: %w", err)
	}
	byProject := make(map[string]int64, len(state.ByProject))
	for id, count := range state.ByProject {
		// Only projects the rail renders can carry a badge.
		if count > 0 && c.hasProject(id) {
			byProject[id] = count
		}
	}
	c.badges = badgeState{
		total:     state.TotalUnread,
		botDM:     state.BotDMUnread,
		byProject: byProject,
		hasAlert:  state.HasAlert,
		updatedAt: state.UpdatedAt,
	}
	return nil
}

// Acknowledge marks unread items as read and emits the matching mark read
// command. The decrement is clamped to the unread count: acknowledging more
// items than are unread clears the badge instead of going negative. When
// nothing is left to acknowledge no command is emitted.
func (c *Controller) Acknowledge(target AcknowledgeTarget, count int64) ([]Action, error) {
	if count <= 0 {
		return nil, fmt.Errorf("rail: acknowledge count must be positive (got %d)", count)
	}
	current, err := c.unreadFor(target)
	if err != nil {
		return nil, err
	}
	delta := count
	if delta > current {
		delta = current
	}
	if delta == 0 {
		return nil, nil
	}
	switch target.Kind {
	case KindProject:
		if remaining := current - delta; remaining > 0 {
			c.badges.byProject[target.ID] = remaining
		} else {
			delete(c.badges.byProject, target.ID)
		}
	case KindBotDM:
		c.badges.botDM = current - delta
	case KindNotificationBell:
		c.badges.total = current - delta
	}
	// Slot level counters roll up into the aggregate the bell renders.
	if target.Kind != KindNotificationBell {
		if delta >= c.badges.total {
			c.badges.total = 0
		} else {
			c.badges.total -= delta
		}
	}
	if c.badges.total == 0 {
		c.badges.hasAlert = false
	}
	return []Action{{
		Kind:     ActionMarkRead,
		Target:   target.Kind,
		TargetID: target.ID,
		Mode:     c.mode,
		Count:    delta,
	}}, nil
}

// unreadFor returns the unread count a badge currently renders.
func (c *Controller) unreadFor(target AcknowledgeTarget) (int64, error) {
	switch target.Kind {
	case KindProject:
		if !c.hasProject(target.ID) {
			return 0, fmt.Errorf("rail: unknown project %q", target.ID)
		}
		return c.badges.byProject[target.ID], nil
	case KindBotDM:
		return c.badges.botDM, nil
	case KindNotificationBell:
		return c.badges.total, nil
	default:
		return 0, fmt.Errorf("rail: slot kind %q carries no badge", target.Kind)
	}
}

// hasProject reports whether the rail renders the given project ID.
func (c *Controller) hasProject(id string) bool {
	for _, project := range c.projects {
		if project.ID == id {
			return true
		}
	}
	return false
}

// buttonRect returns the squircle rect of a button whose top-left corner sits at
// x, y.
func buttonRect(x, y float64) Rect {
	return Rect{X: x, Y: y, Width: ButtonSize, Height: ButtonSize, Radius: ButtonRadius}
}

// Slots returns every rail slot in render order with resolved geometry for a
// rail viewport of the given height. A non-positive height lets the bottom
// cluster sit directly below the project list.
func (c *Controller) Slots(height float64) []Slot {
	slots := make([]Slot, 0, len(c.projects)+5)
	x := float64(Padding)
	y := float64(TopInset)

	slots = append(slots, c.botDMSlot(buttonRect(x, y)))
	y += ButtonSize + SectionGap

	slots = append(slots, Slot{
		Kind:       KindDivider,
		ID:         DividerSlotID,
		Rect:       Rect{X: (Width - DividerWidth) / 2, Y: y, Width: DividerWidth, Height: DividerHeight},
		Background: TokenBorderHairline,
	})
	y += DividerHeight + SectionGap

	for _, project := range c.projects {
		slots = append(slots, c.projectSlot(project, buttonRect(x, y)))
		y += ButtonSize + ButtonGap
	}

	slots = append(slots, Slot{
		Kind:       KindAddProject,
		ID:         AddProjectSlotID,
		Label:      "Add project",
		Icon:       IconPlus,
		Rect:       buttonRect(x, y),
		Background: TokenBgRail,
		Foreground: TokenTextMuted,
		Border:     TokenBorderDefault,
	})
	y += ButtonSize

	// The bell and settings cluster is anchored to the bottom of the viewport.
	bottom := height
	if bottom <= 0 {
		bottom = y + ButtonGap + ButtonSize + ButtonGap + ButtonSize + TopInset
	}
	settingsY := bottom - TopInset - ButtonSize
	bellY := settingsY - ButtonGap - ButtonSize
	if minY := y + ButtonGap; bellY < minY {
		bellY = minY
		settingsY = bellY + ButtonGap + ButtonSize
	}
	slots = append(slots, c.bellSlot(buttonRect(x, bellY)))
	slots = append(slots, Slot{
		Kind:       KindSettings,
		ID:         SettingsSlotID,
		Label:      "Settings",
		Icon:       IconSettings,
		Rect:       buttonRect(x, settingsY),
		Background: TokenBgRail,
		Foreground: TokenTextSecondary,
		Border:     TokenBorderHairline,
	})
	return slots
}

// botDMSlot returns the bot DM mode toggle.
func (c *Controller) botDMSlot(rect Rect) Slot {
	slot := Slot{
		Kind:       KindBotDM,
		ID:         BotDMSlotID,
		Label:      "Bot direct messages",
		Icon:       IconBotDM,
		Rect:       rect,
		Active:     c.mode == ModeBotDM,
		Badge:      badge(c.badges.botDM, false),
		Background: TokenBgRail,
		Foreground: TokenTextSecondary,
		Border:     TokenBorderHairline,
		Accent:     TokenAccentBot,
	}
	if slot.Active {
		slot.Background = TokenBgActive
		slot.Foreground = TokenAccentBot
	}
	return slot
}

// projectSlot returns one project entry.
func (c *Controller) projectSlot(project ProjectSlot, rect Rect) Slot {
	active := c.mode == ModeProject && c.activeProjectID == project.ID
	slot := Slot{
		Kind:       KindProject,
		ID:         project.ID,
		Label:      project.Name,
		Icon:       project.Icon,
		Rect:       rect,
		Active:     active,
		Badge:      badge(c.badges.byProject[project.ID], false),
		Background: TokenBgRail,
		Foreground: TokenTextSecondary,
		Border:     TokenBorderHairline,
		Accent:     project.Accent,
	}
	if active {
		slot.Background = TokenBgActive
		slot.Foreground = TokenTextPrimary
	}
	return slot
}

// bellSlot returns the global notification bell with the aggregate badge.
func (c *Controller) bellSlot(rect Rect) Slot {
	slot := Slot{
		Kind:       KindNotificationBell,
		ID:         NotificationBellSlotID,
		Label:      "Notifications",
		Icon:       IconBell,
		Rect:       rect,
		Badge:      badge(c.badges.total, c.badges.hasAlert),
		Background: TokenBgRail,
		Foreground: TokenTextSecondary,
		Border:     TokenBorderHairline,
	}
	if c.badges.hasAlert {
		slot.Foreground = TokenSignalRed
	}
	return slot
}

// SetProjects replaces the project slots, as when honeycombd registers or
// removes a project. The active project stays active while it still exists;
// otherwise the first slot becomes active.
func (c *Controller) SetProjects(projects []ProjectSlot) error {
	next, err := NewController(projects)
	if err != nil {
		return err
	}
	c.projects = next.projects
	if !c.hasProject(c.activeProjectID) {
		c.activeProjectID = next.activeProjectID
	}
	return nil
}
