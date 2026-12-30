package daemonlink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// JSON-RPC methods of the native bot control plane of this computer.
const (
	// MethodBotGet reads one bot.
	MethodBotGet = "bot.get"
	// MethodBotCreate creates a bot the user designed and answers with it.
	MethodBotCreate = "bot.create"
	// MethodBotUpdate changes one bot and answers with it as it is stored.
	MethodBotUpdate = "bot.update"
	// MethodBotDelete removes one bot.
	MethodBotDelete = "bot.delete"
	// MethodBotReset ends the session a bot runs and forgets it.
	MethodBotReset = "bot.reset"
	// MethodBotEscalate records a request a bot wants a person to answer.
	MethodBotEscalate = "bot.escalate"
	// MethodBotEscalationList reads the escalations bots raised, newest first.
	MethodBotEscalationList = "bot.escalation.list"
	// MethodBotEscalationDecide answers one escalation.
	MethodBotEscalationDecide = "bot.escalation.decide"
)

// The bot lifecycle events the daemon appends to the gateway stream, so a host
// rebuilds the bot list it caches instead of polling for it.
const (
	// BotEventUpdated reports that a bot was created, changed or reset.
	BotEventUpdated = "bot.updated"
	// BotEventDeleted reports that a bot was removed.
	BotEventDeleted = "bot.deleted"
	// BotEventEscalationCreated reports that a bot raised an escalation.
	BotEventEscalationCreated = "bot.escalation.created"
	// BotEventEscalationDecided reports that a person answered an escalation.
	BotEventEscalationDecided = "bot.escalation.decided"
)

// Bot kinds of NativeBot.Kind.
const (
	// BotKindNative is a bot the user created on this computer.
	BotKindNative = "native"
	// BotKindAdapter is a bot an external adapter of an earlier release serves.
	BotKindAdapter = "adapter"
)

// Bot statuses of NativeBot.Status. An empty status is a bot that holds no
// session of its own.
const (
	// BotStatusIdle is a bot whose session runs nothing.
	BotStatusIdle = "idle"
	// BotStatusRunning is a bot whose session is inside a turn.
	BotStatusRunning = "running"
	// BotStatusAwaitingDecision is a bot that waits for a person to answer an
	// escalation it raised.
	BotStatusAwaitingDecision = "awaiting_decision"
	// BotStatusFailed is a bot whose last turn failed.
	BotStatusFailed = "failed"
)

// Escalation statuses and decisions.
const (
	// BotEscalationPending is an escalation nobody answered yet.
	BotEscalationPending = "pending"
	// BotEscalationApproved is an escalation a person approved.
	BotEscalationApproved = "approved"
	// BotEscalationRejected is an escalation a person rejected.
	BotEscalationRejected = "rejected"
	// BotEscalationApprove accepts what the bot asked for.
	BotEscalationApprove = "approve"
	// BotEscalationReject refuses what the bot asked for.
	BotEscalationReject = "reject"
)

// ErrIncompleteBotRequest reports a bot call the link refused to send: the
// daemon ships no bot of its own, so an incomplete request has nothing to fall
// back on.
var ErrIncompleteBotRequest = errors.New("daemonlink: incomplete bot request")

// NativeBot is one bot of bot.list and of bot.get.
//
// A bot is one the person at this computer created: the daemon ships none of
// its own. Domain is an optional label of the user, Title, Adapters and Online
// stay for the adapter bots of an earlier release.
type NativeBot struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind,omitempty"`
	Name         string            `json:"name,omitempty"`
	Title        string            `json:"title,omitempty"`
	Description  string            `json:"description,omitempty"`
	Avatar       string            `json:"avatar,omitempty"`
	Domain       string            `json:"domain,omitempty"`
	SystemPrompt string            `json:"systemPrompt,omitempty"`
	Agent        string            `json:"agent,omitempty"`
	Account      string            `json:"account,omitempty"`
	Options      map[string]string `json:"options,omitempty"`
	SessionID    string            `json:"sessionId,omitempty"`
	Enabled      bool              `json:"enabled,omitempty"`
	Status       string            `json:"status,omitempty"`
	Adapters     []string          `json:"adapters,omitempty"`
	Online       bool              `json:"online,omitempty"`
	CreatedAt    time.Time         `json:"createdAt,omitempty"`
	UpdatedAt    time.Time         `json:"updatedAt,omitempty"`
}

// DisplayName is the readable name of the bot: a native bot carries Name, an
// adapter bot of an earlier release Title.
func (b NativeBot) DisplayName() string {
	if name := strings.TrimSpace(b.Name); name != "" {
		return name
	}
	return strings.TrimSpace(b.Title)
}

// EffectiveKind is the kind of the bot with the empty kind of an earlier daemon
// resolved: a bot that names adapters is an adapter bot, every other one is a
// native bot the user created.
func (b NativeBot) EffectiveKind() string {
	if b.Kind != "" {
		return b.Kind
	}
	if len(b.Adapters) > 0 {
		return BotKindAdapter
	}
	return BotKindNative
}

// IsNative reports whether the bot is one the user created on this computer.
func (b NativeBot) IsNative() bool { return b.EffectiveKind() == BotKindNative }

// IsAdapter reports whether an external adapter serves the bot.
func (b NativeBot) IsAdapter() bool { return b.EffectiveKind() == BotKindAdapter }

// BotListFilter narrows bot.list. Every field is optional: a zero filter lists
// every bot this computer knows, whatever its domain and whether it is enabled.
type BotListFilter struct {
	// Domain keeps the bots filed under that label alone.
	Domain string `json:"domain,omitempty"`
	// Kind keeps the bots of one kind alone.
	Kind string `json:"kind,omitempty"`
	// Enabled keeps the enabled or the disabled bots alone. Nil keeps both.
	Enabled *bool `json:"enabled,omitempty"`
}

// BotCreate is the payload of bot.create: Name is required and every other
// field is optional.
type BotCreate struct {
	ID           string            `json:"id,omitempty"`
	Name         string            `json:"name"`
	Description  string            `json:"description,omitempty"`
	Avatar       string            `json:"avatar,omitempty"`
	Domain       string            `json:"domain,omitempty"`
	SystemPrompt string            `json:"systemPrompt,omitempty"`
	Agent        string            `json:"agent,omitempty"`
	Account      string            `json:"account,omitempty"`
	Options      map[string]string `json:"options,omitempty"`
	Enabled      *bool             `json:"enabled,omitempty"`
}

// BotUpdate is the payload of bot.update: ID is required and a nil field leaves
// what the daemon stored untouched, while a pointer to the empty value (or a
// non-nil empty Options map) clears it.
type BotUpdate struct {
	ID           string            `json:"id"`
	Name         *string           `json:"name,omitempty"`
	Description  *string           `json:"description,omitempty"`
	Avatar       *string           `json:"avatar,omitempty"`
	Domain       *string           `json:"domain,omitempty"`
	SystemPrompt *string           `json:"systemPrompt,omitempty"`
	Agent        *string           `json:"agent,omitempty"`
	Account      *string           `json:"account,omitempty"`
	Options      map[string]string `json:"options,omitempty"`
	Enabled      *bool             `json:"enabled,omitempty"`
}

// MarshalJSON encodes a non-nil empty Options map as "options":{} so callers
// can clear stored options while a nil Options map omits the field and leaves
// the daemon's stored options untouched.
func (u BotUpdate) MarshalJSON() ([]byte, error) {
	type wire struct {
		ID           string             `json:"id"`
		Name         *string            `json:"name,omitempty"`
		Description  *string            `json:"description,omitempty"`
		Avatar       *string            `json:"avatar,omitempty"`
		Domain       *string            `json:"domain,omitempty"`
		SystemPrompt *string            `json:"systemPrompt,omitempty"`
		Agent        *string            `json:"agent,omitempty"`
		Account      *string            `json:"account,omitempty"`
		Options      *map[string]string `json:"options,omitempty"`
		Enabled      *bool              `json:"enabled,omitempty"`
	}
	w := wire{
		ID:           u.ID,
		Name:         u.Name,
		Description:  u.Description,
		Avatar:       u.Avatar,
		Domain:       u.Domain,
		SystemPrompt: u.SystemPrompt,
		Agent:        u.Agent,
		Account:      u.Account,
		Enabled:      u.Enabled,
	}
	if u.Options != nil {
		opts := u.Options
		w.Options = &opts
	}
	return json.Marshal(w)
}

// BotEscalate is the payload of bot.escalate: the request a bot raises when it
// needs a decision only a person may take.
type BotEscalate struct {
	BotID     string   `json:"botId"`
	SessionID string   `json:"sessionId,omitempty"`
	Title     string   `json:"title,omitempty"`
	Question  string   `json:"question,omitempty"`
	Context   string   `json:"context,omitempty"`
	Options   []string `json:"options,omitempty"`
}

// BotEscalation is one request a bot raised for a person to answer.
type BotEscalation struct {
	ID        string     `json:"id"`
	BotID     string     `json:"botId"`
	SessionID string     `json:"sessionId,omitempty"`
	Title     string     `json:"title,omitempty"`
	Question  string     `json:"question,omitempty"`
	Context   string     `json:"context,omitempty"`
	Options   []string   `json:"options,omitempty"`
	Status    string     `json:"status,omitempty"`
	Decision  string     `json:"decision,omitempty"`
	Note      string     `json:"note,omitempty"`
	CreatedAt time.Time  `json:"createdAt,omitempty"`
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
}

// Pending reports whether nobody answered the escalation yet.
func (e BotEscalation) Pending() bool {
	return e.Status == "" || e.Status == BotEscalationPending
}

// BotEscalationFilter narrows bot.escalation.list. Every field is optional: a
// zero filter lists every escalation the daemon keeps, newest first.
type BotEscalationFilter struct {
	BotID  string `json:"botId,omitempty"`
	Status string `json:"status,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// BotEscalationDecision is the answer of a person to one escalation a bot
// raised.
type BotEscalationDecision struct {
	EscalationID string `json:"escalationId"`
	Decision     string `json:"decision"`
	Note         string `json:"note,omitempty"`
}

// Bots reads the bots this computer knows. A zero filter lists every one of
// them.
func (l *Link) Bots(ctx context.Context, filter BotListFilter) ([]NativeBot, error) {
	var out []NativeBot
	if err := l.Call(ctx, MethodBotList, filter, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Bot reads one bot.
func (l *Link) Bot(ctx context.Context, botID string) (NativeBot, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return NativeBot{}, fmt.Errorf("%w: a bot id is required", ErrIncompleteBotRequest)
	}
	var out NativeBot
	if err := l.Call(ctx, MethodBotGet, map[string]string{"id": botID}, &out); err != nil {
		return NativeBot{}, err
	}
	return out, nil
}

// CreateBot creates a bot the user designed and answers with it as the daemon
// stored it. A bot without a name never reaches the daemon.
func (l *Link) CreateBot(ctx context.Context, bot BotCreate) (NativeBot, error) {
	if strings.TrimSpace(bot.Name) == "" {
		return NativeBot{}, fmt.Errorf("%w: a bot name is required", ErrIncompleteBotRequest)
	}
	var out NativeBot
	if err := l.Call(ctx, MethodBotCreate, bot, &out); err != nil {
		return NativeBot{}, err
	}
	return out, nil
}

// UpdateBot changes one bot and answers with it as the daemon stored it.
func (l *Link) UpdateBot(ctx context.Context, update BotUpdate) (NativeBot, error) {
	if strings.TrimSpace(update.ID) == "" {
		return NativeBot{}, fmt.Errorf("%w: a bot id is required", ErrIncompleteBotRequest)
	}
	var out NativeBot
	if err := l.Call(ctx, MethodBotUpdate, update, &out); err != nil {
		return NativeBot{}, err
	}
	return out, nil
}

// DeleteBot removes one bot.
func (l *Link) DeleteBot(ctx context.Context, botID string) error {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return fmt.Errorf("%w: a bot id is required", ErrIncompleteBotRequest)
	}
	return l.Call(ctx, MethodBotDelete, map[string]string{"id": botID}, nil)
}

// ResetBot ends the session a bot runs and answers with the bot as it is stored
// afterwards.
func (l *Link) ResetBot(ctx context.Context, botID string) (NativeBot, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return NativeBot{}, fmt.Errorf("%w: a bot id is required", ErrIncompleteBotRequest)
	}
	var out NativeBot
	if err := l.Call(ctx, MethodBotReset, map[string]string{"id": botID}, &out); err != nil {
		return NativeBot{}, err
	}
	return out, nil
}

// EscalateBot records a request a bot wants a person to answer and answers with
// the escalation the daemon stored.
func (l *Link) EscalateBot(ctx context.Context, escalate BotEscalate) (BotEscalation, error) {
	if strings.TrimSpace(escalate.BotID) == "" {
		return BotEscalation{}, fmt.Errorf("%w: a bot id is required", ErrIncompleteBotRequest)
	}
	var out BotEscalation
	if err := l.Call(ctx, MethodBotEscalate, escalate, &out); err != nil {
		return BotEscalation{}, err
	}
	return out, nil
}

// BotEscalations reads the escalations bots raised, newest first.
func (l *Link) BotEscalations(ctx context.Context, filter BotEscalationFilter) ([]BotEscalation, error) {
	var out []BotEscalation
	if err := l.Call(ctx, MethodBotEscalationList, filter, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DecideBotEscalation answers one escalation and answers with it as the daemon
// stored it. The decision is passed on as it is given: an empty one never
// reaches the daemon.
func (l *Link) DecideBotEscalation(ctx context.Context, decision BotEscalationDecision) (BotEscalation, error) {
	if strings.TrimSpace(decision.EscalationID) == "" {
		return BotEscalation{}, fmt.Errorf("%w: an escalation id is required", ErrIncompleteBotRequest)
	}
	if strings.TrimSpace(decision.Decision) == "" {
		return BotEscalation{}, fmt.Errorf("%w: a decision is required", ErrIncompleteBotRequest)
	}
	var out BotEscalation
	if err := l.Call(ctx, MethodBotEscalationDecide, decision, &out); err != nil {
		return BotEscalation{}, err
	}
	return out, nil
}

// BotEvent is one bot lifecycle event decoded from the gateway event stream.
type BotEvent struct {
	// Kind is one of the BotEvent values.
	Kind string
	// Seq is the sequence number of the gateway event it came from.
	Seq int64
	// Timestamp is when the daemon emitted it.
	Timestamp time.Time
	// Bot is the bot a bot.updated event carries.
	Bot NativeBot
	// BotID names the bot a bot.deleted event removed, and the bot of the
	// escalation the event carries.
	BotID string
	// Escalation is the escalation of a bot.escalation.created or
	// bot.escalation.decided event.
	Escalation BotEscalation
}

// DecodeBotEvent decodes one gateway event into a bot lifecycle event. The
// second result is false for every event that is not a bot event, and for a bot
// event whose payload names neither a bot nor an escalation, so a host skips it
// instead of caching a half-read bot.
func DecodeBotEvent(ev Event) (BotEvent, bool) {
	out := BotEvent{Kind: ev.Type, Seq: ev.Seq, Timestamp: ev.Timestamp}
	switch ev.Type {
	case BotEventUpdated:
		bot, ok := decodeBotPayload(ev.Payload)
		if !ok || strings.TrimSpace(bot.ID) == "" {
			return BotEvent{}, false
		}
		out.Bot = bot
		out.BotID = bot.ID
	case BotEventDeleted:
		botID, ok := decodeBotIDPayload(ev.Payload)
		if !ok || botID == "" {
			return BotEvent{}, false
		}
		out.BotID = botID
	case BotEventEscalationCreated, BotEventEscalationDecided:
		escalation, ok := decodeEscalationPayload(ev.Payload)
		if !ok || strings.TrimSpace(escalation.ID) == "" {
			return BotEvent{}, false
		}
		out.Escalation = escalation
		out.BotID = escalation.BotID
	default:
		return BotEvent{}, false
	}
	return out, true
}

// ForwardBotEvents decodes the bot lifecycle events of a gateway event stream
// and passes them on in the order they arrived. The returned channel closes
// when events closes or ctx ends.
func ForwardBotEvents(ctx context.Context, events <-chan Event) <-chan BotEvent {
	out := make(chan BotEvent)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				decoded, isBot := DecodeBotEvent(ev)
				if !isBot {
					continue
				}
				select {
				case out <- decoded:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out
}

// decodeBotPayload reads the bot a bot.updated event carries: the bot itself,
// or the bot under a "bot" key of a daemon that wraps it.
func decodeBotPayload(payload json.RawMessage) (NativeBot, bool) {
	if len(payload) == 0 {
		return NativeBot{}, false
	}
	var bot NativeBot
	if err := json.Unmarshal(payload, &bot); err != nil {
		return NativeBot{}, false
	}
	if strings.TrimSpace(bot.ID) != "" {
		return bot, true
	}
	var wrapped struct {
		Bot NativeBot `json:"bot"`
	}
	if err := json.Unmarshal(payload, &wrapped); err != nil {
		return NativeBot{}, false
	}
	return wrapped.Bot, true
}

// decodeBotIDPayload reads the bot a bot.deleted event removed: the object the
// daemon names it in, or the bare identifier.
func decodeBotIDPayload(payload json.RawMessage) (string, bool) {
	if len(payload) == 0 {
		return "", false
	}
	var named struct {
		ID    string `json:"id"`
		BotID string `json:"botId"`
	}
	if err := json.Unmarshal(payload, &named); err == nil {
		if id := strings.TrimSpace(named.ID); id != "" {
			return id, true
		}
		if id := strings.TrimSpace(named.BotID); id != "" {
			return id, true
		}
	}
	var bare string
	if err := json.Unmarshal(payload, &bare); err != nil {
		return "", false
	}
	return strings.TrimSpace(bare), true
}

// decodeEscalationPayload reads the escalation an escalation event carries: the
// escalation itself, or the escalation under an "escalation" key.
func decodeEscalationPayload(payload json.RawMessage) (BotEscalation, bool) {
	if len(payload) == 0 {
		return BotEscalation{}, false
	}
	var escalation BotEscalation
	if err := json.Unmarshal(payload, &escalation); err != nil {
		return BotEscalation{}, false
	}
	if strings.TrimSpace(escalation.ID) != "" {
		return escalation, true
	}
	var wrapped struct {
		Escalation BotEscalation `json:"escalation"`
	}
	if err := json.Unmarshal(payload, &wrapped); err != nil {
		return BotEscalation{}, false
	}
	return wrapped.Escalation, true
}
