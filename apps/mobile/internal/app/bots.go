package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// BadgeLabelCap is the highest unread count rendered as a number; larger counts
// render as "99+".
const BadgeLabelCap = 99

// BotKind distinguishes the two bot sources listed in the Bots tab.
type BotKind string

// Bot sources.
const (
	// BotKindDomain is a bot bound to one HoneyComb domain.
	BotKindDomain BotKind = "domain"
	// BotKindCustom is a custom bot the operator talks to directly.
	BotKindCustom BotKind = "custom"
)

// IsValid reports whether k is a defined bot kind.
func (k BotKind) IsValid() bool { return k == BotKindDomain || k == BotKindCustom }

// BotStatus is the availability of a bot conversation target.
type BotStatus string

// Bot availability values.
const (
	BotStatusOnline  BotStatus = "online"
	BotStatusBusy    BotStatus = "busy"
	BotStatusOffline BotStatus = "offline"
)

// IsValid reports whether s is a defined bot status.
func (s BotStatus) IsValid() bool {
	return s == BotStatusOnline || s == BotStatusBusy || s == BotStatusOffline
}

// Errors of the Bots tab.
var (
	ErrInvalidBot = errors.New("app: invalid bot")
	ErrUnknownBot = errors.New("app: unknown bot")
	ErrEmptyDraft = errors.New("app: draft is empty")
)

// BotSummary is one conversation target in the Bots tab.
type BotSummary struct {
	// ID is the stable bot identifier.
	ID string
	// Kind selects the domain or custom bot source.
	Kind BotKind
	// Name is the display name of the bot.
	Name string
	// DomainID binds a domain bot to its domain.
	DomainID string
	// Role is the advertised bot role, for example "lead" or "reviewer".
	Role string
	// Status is the availability reported by the broker.
	Status BotStatus
}

// Unread derives the unread counter of this bot from a badge snapshot. A domain
// bot uses its domain counter; a custom bot uses the direct message counter.
func (b BotSummary) Unread(badge protocol.NotificationBadgeState) int64 {
	if b.Kind == BotKindDomain {
		if count, ok := badge.ByDomain[b.DomainID]; ok {
			return count
		}
		return 0
	}
	return badge.BotDMUnread
}

// BotRow is the rendered state of one row in the Bots tab.
type BotRow struct {
	// Bot is the conversation target.
	Bot BotSummary
	// Unread is the unread counter shown on the row.
	Unread int64
	// Draft is the unsent text of the conversation.
	Draft string
	// Selected reports whether the conversation is open.
	Selected bool
	// Accent is the avatar accent token of the bot source.
	Accent Token
	// StatusToken is the status dot token.
	StatusToken Token
	// UnreadToken is the unread badge token.
	UnreadToken Token
}

// BotsState is the state of the Bots tab: the domain and custom bot list, the
// per-conversation drafts, and the unread badge snapshot.
type BotsState struct {
	mu         sync.RWMutex
	bots       []BotSummary
	selectedID string
	drafts     map[string]string
	badge      protocol.NotificationBadgeState
}

// NewBotsState returns an empty Bots tab state.
func NewBotsState() *BotsState {
	return &BotsState{drafts: make(map[string]string)}
}

// ApplyBots replaces the bot list. The selection survives when the selected bot
// is still listed, and drafts of removed bots are dropped.
func (s *BotsState) ApplyBots(bots []BotSummary) error {
	seen := make(map[string]bool, len(bots))
	for i, bot := range bots {
		if err := validateBot(bot, seen); err != nil {
			return fmt.Errorf("app: bots[%d]: %w", i, err)
		}
		seen[bot.ID] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bots = append([]BotSummary(nil), bots...)
	if !seen[s.selectedID] {
		s.selectedID = ""
	}
	for id := range s.drafts {
		if !seen[id] {
			delete(s.drafts, id)
		}
	}
	return nil
}

// validateBot checks one bot definition against the already seen identifiers.
func validateBot(bot BotSummary, seen map[string]bool) error {
	id := strings.TrimSpace(bot.ID)
	if id == "" {
		return fmt.Errorf("%w: id is required", ErrInvalidBot)
	}
	if strings.TrimSpace(bot.Name) == "" {
		return fmt.Errorf("%w: %s needs a name", ErrInvalidBot, id)
	}
	if !bot.Kind.IsValid() {
		return fmt.Errorf("%w: %s has unknown kind %q", ErrInvalidBot, id, bot.Kind)
	}
	if !bot.Status.IsValid() {
		return fmt.Errorf("%w: %s has unknown status %q", ErrInvalidBot, id, bot.Status)
	}
	if bot.Kind == BotKindDomain && strings.TrimSpace(bot.DomainID) == "" {
		return fmt.Errorf("%w: %s is a domain bot without a domain id", ErrInvalidBot, id)
	}
	if seen[id] {
		return fmt.Errorf("%w: %s is listed twice", ErrInvalidBot, id)
	}
	return nil
}

// Bots returns the listed bots in broker order.
func (s *BotsState) Bots() []BotSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]BotSummary(nil), s.bots...)
}

// Select opens the conversation of one bot.
func (s *BotsState) Select(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasBot(id) {
		return fmt.Errorf("%w: %s", ErrUnknownBot, id)
	}
	s.selectedID = id
	return nil
}

// Selected returns the open conversation target.
func (s *BotsState) Selected() (BotSummary, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, bot := range s.bots {
		if bot.ID == s.selectedID {
			return bot, true
		}
	}
	return BotSummary{}, false
}

// SetDraft stores the unsent text of one conversation.
func (s *BotsState) SetDraft(botID, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasBot(botID) {
		return fmt.Errorf("%w: %s", ErrUnknownBot, botID)
	}
	if s.drafts == nil {
		s.drafts = make(map[string]string)
	}
	s.drafts[botID] = text
	return nil
}

// Draft returns the unsent text of one conversation.
func (s *BotsState) Draft(botID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.drafts[botID]
}

// SendDraft returns the trimmed draft of one conversation and clears it. An
// empty draft is rejected and the draft stays as it was.
func (s *BotsState) SendDraft(botID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasBot(botID) {
		return "", fmt.Errorf("%w: %s", ErrUnknownBot, botID)
	}
	text := strings.TrimSpace(s.drafts[botID])
	if text == "" {
		return "", ErrEmptyDraft
	}
	delete(s.drafts, botID)
	return text, nil
}

// ApplyBadge replaces the unread badge snapshot.
func (s *BotsState) ApplyBadge(badge protocol.NotificationBadgeState) error {
	if err := badge.Validate(); err != nil {
		return fmt.Errorf("app: badge snapshot: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.badge = badge
	return nil
}

// Badge returns the last applied badge snapshot.
func (s *BotsState) Badge() protocol.NotificationBadgeState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.badge
}

// TotalUnread returns the total unread counter of the snapshot.
func (s *BotsState) TotalUnread() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.badge.TotalUnread
}

// BadgeLabel renders the red badge counter. An empty string means the badge is
// hidden.
func (s *BotsState) BadgeLabel() string {
	total := s.TotalUnread()
	if total <= 0 {
		return ""
	}
	if total > BadgeLabelCap {
		return strconv.Itoa(BadgeLabelCap) + "+"
	}
	return strconv.FormatInt(total, 10)
}

// ShowsAlert reports whether the snapshot carries an alert that needs an
// explicit operator look.
func (s *BotsState) ShowsAlert() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.badge.HasAlert
}

// Unread returns the unread counter of one bot.
func (s *BotsState) Unread(botID string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, bot := range s.bots {
		if bot.ID == botID {
			return bot.Unread(s.badge)
		}
	}
	return 0
}

// Rows returns the rendered state of every row in broker order.
func (s *BotsState) Rows() []BotRow {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]BotRow, 0, len(s.bots))
	for _, bot := range s.bots {
		rows = append(rows, BotRow{
			Bot:         bot,
			Unread:      bot.Unread(s.badge),
			Draft:       s.drafts[bot.ID],
			Selected:    bot.ID == s.selectedID,
			Accent:      botAccent(bot.Kind),
			StatusToken: botStatusToken(bot.Status),
			UnreadToken: TokenSignalRed,
		})
	}
	return rows
}

// hasBot reports whether id is listed. The caller holds the lock.
func (s *BotsState) hasBot(id string) bool {
	for _, bot := range s.bots {
		if bot.ID == id {
			return true
		}
	}
	return false
}

// botAccent returns the avatar accent token of a bot source.
func botAccent(kind BotKind) Token {
	if kind == BotKindDomain {
		return TokenAccentHoney
	}
	return TokenAccentBot
}

// botStatusToken returns the status dot token of a bot availability.
func botStatusToken(status BotStatus) Token {
	switch status {
	case BotStatusOnline:
		return TokenStatusSuccess
	case BotStatusBusy:
		return TokenStatusReview
	default:
		return TokenTextMuted
	}
}
