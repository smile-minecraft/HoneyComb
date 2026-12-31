package client

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Native bots of this computer: the control plane a bot screen and a paired
// device share.
//
// The daemon ships no bot of its own. Every bot is one the person at this
// computer created: bot.list answers the bots stored on this computer and
// nothing else, so a data directory without a bot answers an empty list. The
// domain of a bot is a label of its own and stays optional - no domain is
// reserved, none is required, and a bot that names none is an ordinary bot.
// A bot an external adapter of an earlier release serves is still reported,
// with Kind "adapter".
//
// The read group lists and reads bots and the escalations they raised. The
// write group creates, changes, deletes, resets and escalates a bot; it stays
// on the trusted local transport alone and nothing in it is named by
// PairedDeviceMethods. A paired device reads bots, reads the escalations a bot
// raised and answers one, so a phone may unblock a bot that waits for a person.
//
// Every optional field of these payloads carries omitempty and every struct
// tolerates fields it does not know: a daemon of a later wave that adds a tool
// allow-list, a schedule, skills or custom metadata still answers an older
// client, and an older daemon ignores what a newer client sends.
const (
	// MethodBotList returns the bots this computer knows.
	MethodBotList = "bot.list"
	// MethodBotGet returns one bot.
	MethodBotGet = "bot.get"
	// MethodBotCreate creates a bot and returns it as the daemon stored it.
	MethodBotCreate = "bot.create"
	// MethodBotUpdate changes a bot and returns it as the daemon stored it.
	MethodBotUpdate = "bot.update"
	// MethodBotDelete removes one bot.
	MethodBotDelete = "bot.delete"
	// MethodBotReset returns a bot to the state it was stored in: the daemon
	// ends the session the bot runs and forgets what it kept of that session.
	MethodBotReset = "bot.reset"
	// MethodBotEscalate records a request a bot wants a person to answer.
	MethodBotEscalate = "bot.escalate"
	// MethodBotEscalationList returns the escalations bots raised, newest
	// first.
	MethodBotEscalationList = "bot.escalation.list"
	// MethodBotEscalationDecide answers one escalation a bot raised.
	MethodBotEscalationDecide = "bot.escalation.decide"
)

// Events the daemon appends when a bot or one of its escalations changes, so a
// client rebuilds the view it caches instead of polling for it.
const (
	// EventBotUpdated reports that a bot was created, changed or reset.
	EventBotUpdated = "bot.updated"
	// EventBotDeleted reports that a bot was removed.
	EventBotDeleted = "bot.deleted"
	// EventBotEscalationCreated reports that a bot raised an escalation.
	EventBotEscalationCreated = "bot.escalation.created"
	// EventBotEscalationDecided reports that a person answered an escalation.
	EventBotEscalationDecided = "bot.escalation.decided"
)

// Bot kinds of BotInfo.Kind.
const (
	// BotKindNative is a bot the user created on this computer. It runs an
	// agent session of the daemon and belongs to no built-in catalog.
	BotKindNative = "native"
	// BotKindAdapter is a bot an external adapter of an earlier release serves,
	// such as the Discord or Telegram bridge. It is reported so an older bot
	// screen keeps working; the native bot methods do not manage it.
	BotKindAdapter = "adapter"
)

// Bot statuses of BotInfo.Status, as honeycombd reports them. An empty status
// says the bot holds no session of its own.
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

// Escalation statuses of BotEscalation.Status.
const (
	// BotEscalationPending is an escalation nobody answered yet.
	BotEscalationPending = "pending"
	// BotEscalationApproved is an escalation a person approved.
	BotEscalationApproved = "approved"
	// BotEscalationRejected is an escalation a person rejected.
	BotEscalationRejected = "rejected"
)

// The decisions bot.escalation.decide carries. Any other non-empty decision is
// sent to the daemon as it is, so a client of this wave does not stand in the
// way of a decision a later wave adds.
const (
	// BotEscalationApprove accepts what the bot asked for.
	BotEscalationApprove = "approve"
	// BotEscalationReject refuses what the bot asked for.
	BotEscalationReject = "reject"
)

// BotInfo is one bot of bot.list and of bot.get.
//
// A native bot carries its own name, description, avatar, system prompt, agent
// and account, and no domain is required of it. The Title, Adapters and Online
// fields stay for the bots an external adapter of an earlier release serves,
// which report a title and the adapters behind them instead.
type BotInfo struct {
	// ID is the identifier the daemon gave the bot.
	ID string `json:"id"`
	// Kind is one of the BotKind values: "native" for a bot created on this
	// computer, "adapter" for a bot an external adapter serves. An empty kind
	// is read by EffectiveKind, which keeps the bots of an earlier daemon
	// usable.
	Kind string `json:"kind,omitempty"`
	// Name is the readable name of the bot.
	Name string `json:"name,omitempty"`
	// Title is the readable title an adapter bot reported. Native bots carry
	// Name; Title stays for the adapters of an earlier release.
	Title string `json:"title,omitempty"`
	// Description is one sentence about what the bot is for.
	Description string `json:"description,omitempty"`
	// Avatar names the picture of the bot: an emoji, an initial or an id of
	// one of the pictures the daemon serves.
	Avatar string `json:"avatar,omitempty"`
	// Domain is the optional label the user filed the bot under, such as
	// "work". No domain is required, none is reserved and any label is
	// accepted.
	Domain string `json:"domain,omitempty"`
	// SystemPrompt is the prompt the daemon gives the session of the bot.
	SystemPrompt string `json:"systemPrompt,omitempty"`
	// Agent is the coding agent the bot runs, for example "opencode". Empty
	// means the default agent of this computer.
	Agent string `json:"agent,omitempty"`
	// Account is the added account of that agent the bot runs in. Empty means
	// the default account: the sign-in this computer already has.
	Account string `json:"account,omitempty"`
	// Options are the values the user picked for the options of the agent, by
	// option id.
	Options map[string]string `json:"options,omitempty"`
	// SessionID is the session the bot runs, once the daemon opened one.
	SessionID string `json:"sessionId,omitempty"`
	// Enabled reports whether the bot answers at all. A bot that is disabled
	// keeps its settings and runs nothing.
	Enabled bool `json:"enabled,omitempty"`
	// Status is one of the BotStatus values, or empty for a bot that holds no
	// session.
	Status string `json:"status,omitempty"`
	// Adapters are the external adapters that serve an adapter bot. It stays
	// for the bots of an earlier release.
	Adapters []string `json:"adapters,omitempty"`
	// Online reports whether an adapter serves the bot right now. It stays for
	// the bots of an earlier release.
	Online bool `json:"online,omitempty"`
	// CreatedAt is when the daemon stored the bot.
	CreatedAt time.Time `json:"createdAt,omitempty"`
	// UpdatedAt is when the daemon last changed it.
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

// EffectiveKind is the kind of the bot with the empty kind of an earlier
// daemon resolved: a bot that names adapters is an adapter bot, every other
// one is a native bot the user created.
func (b BotInfo) EffectiveKind() string {
	if b.Kind != "" {
		return b.Kind
	}
	if len(b.Adapters) > 0 {
		return BotKindAdapter
	}
	return BotKindNative
}

// IsNative reports whether the bot is one the user created on this computer.
func (b BotInfo) IsNative() bool {
	return b.EffectiveKind() == BotKindNative
}

// IsAdapter reports whether an external adapter serves the bot.
func (b BotInfo) IsAdapter() bool {
	return b.EffectiveKind() == BotKindAdapter
}

// BotListParams narrows bot.list. Every field is optional: a zero filter lists
// every bot this computer knows, whatever its domain and whether it is enabled
// or not.
type BotListParams struct {
	// Domain keeps the bots filed under that label alone.
	Domain string `json:"domain,omitempty"`
	// Kind keeps the bots of one kind alone.
	Kind string `json:"kind,omitempty"`
	// Enabled keeps the enabled or the disabled bots alone. Nil keeps both.
	Enabled *bool `json:"enabled,omitempty"`
}

// BotCreateParams is the payload of bot.create. The daemon ships no bot of its
// own, so this is the only way a bot comes to exist: Name is required and
// every other field is optional.
type BotCreateParams struct {
	// ID lets the caller pick the identifier of the bot. Empty lets the daemon
	// mint one.
	ID string `json:"id,omitempty"`
	// Name is the readable name of the bot.
	Name string `json:"name"`
	// Description is one sentence about what the bot is for.
	Description string `json:"description,omitempty"`
	// Avatar names the picture of the bot.
	Avatar string `json:"avatar,omitempty"`
	// Domain is the optional label to file the bot under. Empty files it under
	// none, which is an ordinary bot.
	Domain string `json:"domain,omitempty"`
	// SystemPrompt is the prompt the daemon gives the session of the bot.
	SystemPrompt string `json:"systemPrompt,omitempty"`
	// Agent is the coding agent the bot runs. Empty selects the default one.
	Agent string `json:"agent,omitempty"`
	// Account is the added account of that agent the bot runs in. Empty
	// selects the default account.
	Account string `json:"account,omitempty"`
	// Options are values for the options agent.options lists, by option id.
	Options map[string]string `json:"options,omitempty"`
	// Enabled asks for a bot that answers right away. Nil lets the daemon
	// apply its default.
	Enabled *bool `json:"enabled,omitempty"`
}

// BotUpdateParams is the payload of bot.update. ID is required; every other
// field is optional and a nil field leaves what the daemon stored untouched,
// while a pointer to the empty value clears it.
type BotUpdateParams struct {
	// ID names the bot to change.
	ID string `json:"id"`
	// Name replaces the readable name of the bot.
	Name *string `json:"name,omitempty"`
	// Description replaces the sentence about what the bot is for.
	Description *string `json:"description,omitempty"`
	// Avatar replaces the picture of the bot.
	Avatar *string `json:"avatar,omitempty"`
	// Domain replaces the optional label, or clears it when it points at the
	// empty string.
	Domain *string `json:"domain,omitempty"`
	// SystemPrompt replaces the prompt of the bot.
	SystemPrompt *string `json:"systemPrompt,omitempty"`
	// Agent replaces the coding agent of the bot.
	Agent *string `json:"agent,omitempty"`
	// Account replaces the added account the bot runs in.
	Account *string `json:"account,omitempty"`
	// Options replaces the picked agent options by option id.
	Options map[string]string `json:"options,omitempty"`
	// Enabled turns the bot on or off.
	Enabled *bool `json:"enabled,omitempty"`
}

// BotEscalateParams is the payload of bot.escalate: the request a bot raises
// when it needs a decision only a person may take.
type BotEscalateParams struct {
	// BotID names the bot that asks. It is required.
	BotID string `json:"botId"`
	// SessionID names the session the bot runs, when the escalation belongs to
	// one turn of it.
	SessionID string `json:"sessionId,omitempty"`
	// Title is one line a person reads in the list of escalations.
	Title string `json:"title,omitempty"`
	// Question is what the bot wants to know, in its own words.
	Question string `json:"question,omitempty"`
	// Context is what the person needs to answer, such as the command the bot
	// stopped before running.
	Context string `json:"context,omitempty"`
	// ProjectID names the project the plan of an approval goes to. A bot that
	// names none leaves the project to the domain of the bot or to a daemon
	// that holds a single project.
	ProjectID string `json:"projectId,omitempty"`
	// Options are the answers the bot offers. An empty list leaves the
	// decision to approve or reject.
	Options []string `json:"options,omitempty"`
}

// BotEscalation is one request a bot raised for a person to answer.
type BotEscalation struct {
	// ID is the identifier the daemon gave the escalation.
	ID string `json:"id"`
	// BotID names the bot that raised it.
	BotID string `json:"botId"`
	// SessionID names the session of that bot the escalation belongs to.
	SessionID string `json:"sessionId,omitempty"`
	// Title is one line about the request.
	Title string `json:"title,omitempty"`
	// Question is what the bot wants to know.
	Question string `json:"question,omitempty"`
	// Context is what a person needs to answer it.
	Context string `json:"context,omitempty"`
	// Options are the answers the bot offered.
	Options []string `json:"options,omitempty"`
	// Status is one of the BotEscalation statuses.
	Status string `json:"status,omitempty"`
	// Decision is the decision a person took, such as BotEscalationApprove.
	Decision string `json:"decision,omitempty"`
	// Note is what the person answered beyond the decision.
	Note string `json:"note,omitempty"`
	// CreatedAt is when the bot raised it.
	CreatedAt time.Time `json:"createdAt,omitempty"`
	// DecidedAt is when a person answered it, nil while nobody did.
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
}

// Pending reports whether nobody answered the escalation yet.
func (e BotEscalation) Pending() bool {
	return e.Status == "" || e.Status == BotEscalationPending
}

// BotEscalationListParams narrows bot.escalation.list. Every field is
// optional: a zero filter lists every escalation the daemon keeps, newest
// first.
type BotEscalationListParams struct {
	// BotID keeps the escalations of one bot alone.
	BotID string `json:"botId,omitempty"`
	// Status keeps the escalations of one status alone.
	Status string `json:"status,omitempty"`
	// Limit caps how many escalations the daemon answers with.
	Limit int `json:"limit,omitempty"`
}

// BotEscalationDecideParams is the payload of bot.escalation.decide: the
// answer of a person to one escalation a bot raised. A paired device may send
// it, so a phone unblocks a bot that waits.
type BotEscalationDecideParams struct {
	// EscalationID names the escalation to answer. It is required.
	EscalationID string `json:"escalationId"`
	// Decision is what the person decided, such as BotEscalationApprove or
	// BotEscalationReject.
	Decision string `json:"decision"`
	// Note is what the person answered beyond the decision.
	Note string `json:"note,omitempty"`
}

// BotList returns the bots this computer knows. A zero filter lists every one
// of them.
func (b *rpcBase) BotList(ctx context.Context, params BotListParams) ([]BotInfo, error) {
	var out []BotInfo
	return out, b.callInto(ctx, MethodBotList, params, &out)
}

// BotGet returns one bot.
func (b *rpcBase) BotGet(ctx context.Context, botID string) (BotInfo, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return BotInfo{}, fmt.Errorf("%w: a bot id is required", ErrInvalidConfig)
	}
	var out BotInfo
	return out, b.callInto(ctx, MethodBotGet, map[string]string{"id": botID}, &out)
}

// BotCreate creates a bot the user designed and returns it as the daemon
// stored it. A bot without a name never reaches the daemon: there is no
// built-in bot it could fall back to.
func (b *rpcBase) BotCreate(ctx context.Context, params BotCreateParams) (BotInfo, error) {
	if strings.TrimSpace(params.Name) == "" {
		return BotInfo{}, fmt.Errorf("%w: a bot name is required", ErrInvalidConfig)
	}
	var out BotInfo
	return out, b.callInto(ctx, MethodBotCreate, params, &out)
}

// BotUpdate changes one bot and returns it as the daemon stored it. A field
// the payload leaves nil keeps what the daemon stored.
func (b *rpcBase) BotUpdate(ctx context.Context, params BotUpdateParams) (BotInfo, error) {
	if strings.TrimSpace(params.ID) == "" {
		return BotInfo{}, fmt.Errorf("%w: a bot id is required", ErrInvalidConfig)
	}
	var out BotInfo
	return out, b.callInto(ctx, MethodBotUpdate, params, &out)
}

// BotDelete removes one bot.
func (b *rpcBase) BotDelete(ctx context.Context, botID string) error {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return fmt.Errorf("%w: a bot id is required", ErrInvalidConfig)
	}
	_, err := b.Call(ctx, MethodBotDelete, map[string]string{"id": botID})
	return err
}

// BotReset returns one bot to the state it was stored in and answers with it.
func (b *rpcBase) BotReset(ctx context.Context, botID string) (BotInfo, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return BotInfo{}, fmt.Errorf("%w: a bot id is required", ErrInvalidConfig)
	}
	var out BotInfo
	return out, b.callInto(ctx, MethodBotReset, map[string]string{"id": botID}, &out)
}

// BotEscalate records a request a bot wants a person to answer and returns the
// escalation the daemon stored.
func (b *rpcBase) BotEscalate(ctx context.Context, params BotEscalateParams) (BotEscalation, error) {
	if strings.TrimSpace(params.BotID) == "" {
		return BotEscalation{}, fmt.Errorf("%w: a bot id is required", ErrInvalidConfig)
	}
	var out BotEscalation
	return out, b.callInto(ctx, MethodBotEscalate, params, &out)
}

// BotEscalationList returns the escalations bots raised, newest first. A zero
// filter lists every escalation the daemon keeps.
func (b *rpcBase) BotEscalationList(ctx context.Context, params BotEscalationListParams) ([]BotEscalation, error) {
	var out []BotEscalation
	return out, b.callInto(ctx, MethodBotEscalationList, params, &out)
}

// BotEscalationDecide answers one escalation and returns it as the daemon
// stored it. The decision is passed on as it is given: an empty one never
// reaches the daemon, and a decision a later wave adds is not refused here.
func (b *rpcBase) BotEscalationDecide(ctx context.Context, params BotEscalationDecideParams) (BotEscalation, error) {
	if strings.TrimSpace(params.EscalationID) == "" {
		return BotEscalation{}, fmt.Errorf("%w: an escalation id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(params.Decision) == "" {
		return BotEscalation{}, fmt.Errorf("%w: a decision is required", ErrInvalidConfig)
	}
	var out BotEscalation
	return out, b.callInto(ctx, MethodBotEscalationDecide, params, &out)
}
