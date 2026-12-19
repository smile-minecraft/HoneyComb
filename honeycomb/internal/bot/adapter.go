package bot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// Adapter names returned by BotAdapter.Name.
const (
	// AdapterDiscord is the Discord adapter over github.com/bwmarrin/discordgo.
	AdapterDiscord = "discord"
	// AdapterTelegram is the Telegram adapter over github.com/go-telegram/bot.
	AdapterTelegram = "telegram"
)

// ChannelKind describes the shape of one delivery target.
type ChannelKind string

// The delivery target shapes an adapter resolves a domain to.
const (
	// ChannelChannel is a plain Discord channel or a Telegram chat.
	ChannelChannel ChannelKind = "channel"
	// ChannelThread is a Discord thread started below a channel.
	ChannelThread ChannelKind = "thread"
	// ChannelTopic is a Telegram forum topic inside a supergroup.
	ChannelTopic ChannelKind = "topic"
	// ChannelDirect is a Telegram private chat.
	ChannelDirect ChannelKind = "direct"
)

// ChannelRef points at one delivery target. It is the value every adapter
// accepts, so a caller can publish to a domain channel or to a project thread
// without knowing which platform carries it.
type ChannelRef struct {
	// Domain is the domain the target belongs to.
	Domain Domain `json:"domain"`
	// Kind is the shape of the target.
	Kind ChannelKind `json:"kind"`
	// ID is the platform channel, chat or thread id.
	ID string `json:"id"`
	// ParentID is the channel a thread or topic lives in, empty for a channel.
	ParentID string `json:"parentId,omitempty"`
	// ThreadID is the Telegram forum topic id, zero when the target is not a topic.
	ThreadID int `json:"threadId,omitempty"`
	// ProjectID and WorkID name the project task the target tracks.
	ProjectID string `json:"projectId,omitempty"`
	WorkID    string `json:"workId,omitempty"`
	// Title is the human readable thread or topic name.
	Title string `json:"title,omitempty"`
}

// Validate rejects a delivery target that names no channel.
func (c ChannelRef) Validate() error {
	if strings.TrimSpace(c.ID) == "" {
		return fmt.Errorf("%w: id is required", ErrInvalidChannel)
	}
	if !c.Domain.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidDomain, c.Domain)
	}
	if c.Kind == "" {
		return fmt.Errorf("%w: kind is required", ErrInvalidChannel)
	}
	return nil
}

// Message is one plain bot message.
type Message struct {
	// Domain is the domain the message belongs to.
	Domain Domain `json:"domain"`
	// Title is an optional headline rendered above the body.
	Title string `json:"title,omitempty"`
	// Text is the message body.
	Text string `json:"text"`
}

// Validate rejects a message without a body.
func (m Message) Validate() error {
	if strings.TrimSpace(m.Text) == "" {
		return fmt.Errorf("%w: text is required", ErrInvalidMessage)
	}
	if m.Domain != "" && !m.Domain.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidDomain, m.Domain)
	}
	return nil
}

// MessageRef is the receipt of one published message.
type MessageRef struct {
	// Adapter is the adapter that published the message.
	Adapter string `json:"adapter"`
	// ChannelID and ThreadID are the target the message landed in.
	ChannelID string `json:"channelId"`
	ThreadID  int    `json:"threadId,omitempty"`
	// MessageID is the platform message id.
	MessageID string `json:"messageId"`
	// Kind and CardID link the message to the card it carries, when it carries one.
	Kind   CardKind `json:"kind,omitempty"`
	CardID string   `json:"cardId,omitempty"`
	// SentAt is the time the message was accepted by the platform.
	SentAt time.Time `json:"sentAt"`
}

// ThreadSpec asks an adapter for the tracking thread or topic of one project task.
type ThreadSpec struct {
	// Domain is the domain the thread lives in.
	Domain Domain `json:"domain"`
	// ProjectID names the project the thread tracks.
	ProjectID string `json:"projectId,omitempty"`
	// WorkID names the work item the thread tracks, when it tracks one.
	WorkID string `json:"workId,omitempty"`
	// Title is the thread or topic name. Empty falls back to the identifiers.
	Title string `json:"title"`
}

// Validate rejects a thread request without a domain or without any name.
func (s ThreadSpec) Validate() error {
	if !s.Domain.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidDomain, s.Domain)
	}
	if strings.TrimSpace(s.Title) == "" && strings.TrimSpace(s.ProjectID) == "" && strings.TrimSpace(s.WorkID) == "" {
		return fmt.Errorf("%w: a thread needs a title, a project or a work item", ErrInvalidChannel)
	}
	return nil
}

// Key is the cache key an adapter stores the thread under.
func (s ThreadSpec) Key() string {
	return string(s.Domain) + "|" + strings.TrimSpace(s.ProjectID) + "|" + strings.TrimSpace(s.WorkID)
}

// Name returns the thread or topic name, falling back to the identifiers.
func (s ThreadSpec) Name() string {
	if title := strings.TrimSpace(s.Title); title != "" {
		return title
	}
	if id := strings.TrimSpace(s.WorkID); id != "" {
		return id
	}
	return strings.TrimSpace(s.ProjectID)
}

// CardKind tells the two interactive cards apart.
type CardKind string

// The interactive cards the gateway publishes.
const (
	// CardEscalation is the escalate_to_project approval card.
	CardEscalation CardKind = "escalation"
	// CardPRApproval is the pull request merge approval card.
	CardPRApproval CardKind = "pr_approval"
)

// Valid reports whether k is a known card kind.
func (k CardKind) Valid() bool {
	return k == CardEscalation || k == CardPRApproval
}

// Action is one button a human may press on a card.
type Action string

// The buttons of the two cards.
const (
	// ActionApprove approves the escalated plan draft.
	ActionApprove Action = "approve"
	// ActionRevise sends the plan draft back for a rewrite.
	ActionRevise Action = "revise"
	// ActionCancel withdraws the escalation card.
	ActionCancel Action = "cancel"
	// ActionMerge merges the approved pull request.
	ActionMerge Action = "merge"
	// ActionReject rejects the pull request.
	ActionReject Action = "reject"
	// ActionOpenADE opens the work in the desktop editor.
	ActionOpenADE Action = "open_ade"
)

// ActionsOf lists the buttons of a card kind in display order.
func ActionsOf(kind CardKind) []Action {
	switch kind {
	case CardEscalation:
		return []Action{ActionApprove, ActionRevise, ActionCancel}
	case CardPRApproval:
		return []Action{ActionMerge, ActionReject, ActionOpenADE}
	default:
		return nil
	}
}

// ValidFor reports whether the action is a button of kind.
func (a Action) ValidFor(kind CardKind) bool {
	for _, candidate := range ActionsOf(kind) {
		if candidate == a {
			return true
		}
	}
	return false
}

// ActionEvent is one button press a human delivered to the gateway.
type ActionEvent struct {
	// Adapter is the adapter that received the press.
	Adapter string `json:"adapter"`
	// Kind is the card the press belongs to.
	Kind CardKind `json:"kind"`
	// CardID is the card the press answers.
	CardID string `json:"cardId"`
	// Action is the button the human pressed.
	Action Action `json:"action"`
	// ActorID and ActorName identify the human.
	ActorID   string `json:"actorId"`
	ActorName string `json:"actorName,omitempty"`
	// ChannelID and MessageID locate the message that carries the card.
	ChannelID string `json:"channelId,omitempty"`
	MessageID string `json:"messageId,omitempty"`
}

// ActionResult is the outcome of one button press.
type ActionResult struct {
	// Accepted reports whether the gateway acted on the press.
	Accepted bool `json:"accepted"`
	// Text is the acknowledgement the human sees.
	Text string `json:"text"`
}

// ActionHandler handles one button press. An adapter calls it for every press
// it receives and renders the returned text back to the platform.
type ActionHandler func(ctx context.Context, ev ActionEvent) (ActionResult, error)

// BotAdapter is the transport contract of the HoneyComb bot gateway.
//
// Every adapter resolves the three domains to its own channels, threads or
// topics, publishes plain messages and the three cards, and reports button
// presses through the handler registered with OnAction.
type BotAdapter interface {
	// Name is the adapter identifier, one of the Adapter constants.
	Name() string
	// Domains lists the domains the adapter has a channel for.
	Domains() []Domain
	// Start begins serving the platform.
	Start(ctx context.Context) error
	// Stop releases the platform connection.
	Stop(ctx context.Context) error
	// DomainChannel resolves a domain to its channel or topic.
	DomainChannel(domain Domain) (ChannelRef, error)
	// EnsureTopic returns the tracking thread or topic of a project task,
	// creating it on first use.
	EnsureTopic(ctx context.Context, spec ThreadSpec) (ChannelRef, error)
	// SendMessage publishes a plain message.
	SendMessage(ctx context.Context, ref ChannelRef, msg Message) (MessageRef, error)
	// SendEscalationCard publishes the escalate_to_project approval card.
	SendEscalationCard(ctx context.Context, ref ChannelRef, card orchestrator.EscalationCard) (MessageRef, error)
	// SendPRApprovalCard publishes the pull request merge approval card.
	SendPRApprovalCard(ctx context.Context, ref ChannelRef, card PRApprovalCard) (MessageRef, error)
	// SendAlert publishes the red alert card.
	SendAlert(ctx context.Context, ref ChannelRef, alert orchestrator.Alert) (MessageRef, error)
	// OnAction installs the handler the adapter reports button presses to. A
	// nil handler makes the adapter answer every press with a refusal.
	OnAction(handler ActionHandler)
}
