package bot

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// discordTransport is the subset of *discordgo.Session the adapter uses. A test
// injects its own implementation, so the adapter runs without a Discord
// connection.
type discordTransport interface {
	Open() error
	Close() error
	AddHandler(handler interface{}) func()
	ChannelMessageSendComplex(channelID string, data *discordgo.MessageSend, options ...discordgo.RequestOption) (*discordgo.Message, error)
	ThreadStartComplex(channelID string, data *discordgo.ThreadStart, options ...discordgo.RequestOption) (*discordgo.Channel, error)
	InteractionRespond(interaction *discordgo.Interaction, resp *discordgo.InteractionResponse, options ...discordgo.RequestOption) error
}

var _ discordTransport = (*discordgo.Session)(nil)

// Discord card colours.
const (
	discordColorEscalation = 0xE8A33D
	discordColorPR         = 0x3D9BE8
	discordColorAlert      = 0xE5484D
)

// Discord field and title limits enforced by the platform.
const (
	discordMaxFieldValue = 1024
	discordMaxThreadName = 100
)

// DiscordConfig configures the Discord adapter.
type DiscordConfig struct {
	// Token is the bot token. It is ignored when Transport is injected.
	Token string
	// GuildID is the guild the domain channels live in.
	GuildID string
	// Channels maps each domain to its Discord channel id.
	Channels map[Domain]string
	// Transport overrides the discord session. Nil builds a session from Token.
	Transport discordTransport
	// Now reports the current time. Nil selects time.Now.
	Now func() time.Time
}

// DiscordAdapter is the Discord transport of the bot gateway. It maps the three
// domains to their channels, creates a thread per project task, publishes the
// three cards with their buttons, and reports button presses to the registered
// action handler.
type DiscordAdapter struct {
	cfg       DiscordConfig
	transport discordTransport
	now       func() time.Time

	mu           sync.Mutex
	topics       map[string]ChannelRef
	handler      ActionHandler
	genuiHandler GenUIActionHandler
	started      bool
	removeH      func()
}

// NewDiscordAdapter validates cfg and builds a Discord adapter. A config
// without channels is rejected: an adapter that serves no domain can never
// route a card.
func NewDiscordAdapter(cfg DiscordConfig) (*DiscordAdapter, error) {
	channels := make(map[Domain]string, len(cfg.Channels))
	for domain, id := range cfg.Channels {
		if !domain.Valid() {
			return nil, fmt.Errorf("%w: %q", ErrInvalidDomain, domain)
		}
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		channels[domain] = trimmed
	}
	if len(channels) == 0 {
		return nil, fmt.Errorf("%w: discord needs at least one domain channel", ErrDomainUnmapped)
	}
	cfg.Channels = channels
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &DiscordAdapter{
		cfg:       cfg,
		transport: cfg.Transport,
		now:       now,
		topics:    make(map[string]ChannelRef),
	}, nil
}

// Name implements BotAdapter.
func (a *DiscordAdapter) Name() string { return AdapterDiscord }

// Domains implements BotAdapter and lists the configured domain channels in
// canonical order.
func (a *DiscordAdapter) Domains() []Domain {
	out := make([]Domain, 0, len(a.cfg.Channels))
	for _, domain := range Domains() {
		if _, ok := a.cfg.Channels[domain]; ok {
			out = append(out, domain)
		}
	}
	return out
}

// Start opens the Discord session and registers the interaction handler.
func (a *DiscordAdapter) Start(ctx context.Context) error {
	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return ErrAlreadyStarted
	}
	transport := a.transport
	a.mu.Unlock()

	if transport == nil {
		if strings.TrimSpace(a.cfg.Token) == "" {
			return fmt.Errorf("%w: discord needs a token or an injected transport", ErrNotConfigured)
		}
		session, err := discordgo.New(a.cfg.Token)
		if err != nil {
			return fmt.Errorf("bot: build discord session: %w", err)
		}
		transport = session
	}

	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return ErrAlreadyStarted
	}
	a.transport = transport
	a.removeH = transport.AddHandler(func(_ *discordgo.Session, i *discordgo.InteractionCreate) {
		a.handleInteraction(i)
	})
	a.mu.Unlock()

	if err := transport.Open(); err != nil {
		a.mu.Lock()
		a.transport = nil
		if a.removeH != nil {
			a.removeH()
			a.removeH = nil
		}
		a.mu.Unlock()
		return fmt.Errorf("bot: open discord session: %w", err)
	}

	a.mu.Lock()
	a.started = true
	a.mu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		_ = a.Stop(context.Background())
		return ctx.Err()
	}
	return nil
}

// Stop closes the Discord session and unregisters the handler. It is
// idempotent.
func (a *DiscordAdapter) Stop(_ context.Context) error {
	a.mu.Lock()
	if !a.started && a.transport == nil {
		a.mu.Unlock()
		return nil
	}
	transport := a.transport
	remove := a.removeH
	a.started = false
	a.transport = nil
	a.removeH = nil
	a.mu.Unlock()

	if remove != nil {
		remove()
	}
	if transport == nil {
		return nil
	}
	if err := transport.Close(); err != nil {
		return fmt.Errorf("bot: close discord session: %w", err)
	}
	return nil
}

// OnAction implements BotAdapter.
func (a *DiscordAdapter) OnAction(handler ActionHandler) {
	a.mu.Lock()
	a.handler = handler
	a.mu.Unlock()
}

// OnGenUIPress implements GenUIAdapter and installs the handler every GenUI
// button press is reported to.
func (a *DiscordAdapter) OnGenUIPress(handler GenUIActionHandler) {
	a.mu.Lock()
	a.genuiHandler = handler
	a.mu.Unlock()
}

// SendGenUICard implements GenUIAdapter and publishes one translated GenUI card
// as a Discord embed with the action rows of its buttons.
func (a *DiscordAdapter) SendGenUICard(ctx context.Context, ref ChannelRef, card GenUICard) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if strings.TrimSpace(card.ArtifactID) == "" {
		return MessageRef{}, fmt.Errorf("%w: GenUI card needs an artifact id", ErrInvalidCard)
	}
	if strings.TrimSpace(card.Title) == "" {
		return MessageRef{}, fmt.Errorf("%w: GenUI card needs a title", ErrInvalidCard)
	}
	if err := ctx.Err(); err != nil {
		return MessageRef{}, err
	}
	return a.send(ctx, ref, discordGenUIMessage(card), "", "")
}

// transportOrErr reports the live transport.
func (a *DiscordAdapter) transportOrErr() (discordTransport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.started || a.transport == nil {
		return nil, ErrNotStarted
	}
	return a.transport, nil
}

// DomainChannel implements BotAdapter.
func (a *DiscordAdapter) DomainChannel(domain Domain) (ChannelRef, error) {
	if !domain.Valid() {
		return ChannelRef{}, fmt.Errorf("%w: %q", ErrInvalidDomain, domain)
	}
	id, ok := a.cfg.Channels[domain]
	if !ok {
		return ChannelRef{}, fmt.Errorf("%w: %q", ErrDomainUnmapped, domain)
	}
	return ChannelRef{
		Domain: domain,
		Kind:   ChannelChannel,
		ID:     id,
		Title:  domain.Label(),
	}, nil
}

// EnsureTopic implements BotAdapter and starts one Discord thread per project
// task below the domain channel.
func (a *DiscordAdapter) EnsureTopic(ctx context.Context, spec ThreadSpec) (ChannelRef, error) {
	if err := spec.Validate(); err != nil {
		return ChannelRef{}, err
	}
	key := spec.Key()
	a.mu.Lock()
	if cached, ok := a.topics[key]; ok {
		a.mu.Unlock()
		return cached, nil
	}
	a.mu.Unlock()

	parent, err := a.DomainChannel(spec.Domain)
	if err != nil {
		return ChannelRef{}, err
	}
	transport, err := a.transportOrErr()
	if err != nil {
		return ChannelRef{}, err
	}

	thread, err := transport.ThreadStartComplex(parent.ID, &discordgo.ThreadStart{
		Name: clipText(spec.Name(), discordMaxThreadName),
	})
	if err != nil {
		return ChannelRef{}, fmt.Errorf("bot: start discord thread: %w", err)
	}
	if thread == nil || strings.TrimSpace(thread.ID) == "" {
		return ChannelRef{}, fmt.Errorf("bot: discord thread has no id")
	}

	ref := ChannelRef{
		Domain:    spec.Domain,
		Kind:      ChannelThread,
		ID:        thread.ID,
		ParentID:  parent.ID,
		ProjectID: spec.ProjectID,
		WorkID:    spec.WorkID,
		Title:     clipText(spec.Name(), discordMaxThreadName),
	}
	a.mu.Lock()
	a.topics[key] = ref
	a.mu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return ChannelRef{}, ctx.Err()
	}
	return ref, nil
}

// SendMessage implements BotAdapter.
func (a *DiscordAdapter) SendMessage(ctx context.Context, ref ChannelRef, msg Message) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if err := msg.Validate(); err != nil {
		return MessageRef{}, err
	}
	send := &discordgo.MessageSend{}
	if title := strings.TrimSpace(msg.Title); title != "" {
		send.Embeds = []*discordgo.MessageEmbed{{
			Title:       title,
			Description: clipText(msg.Text, discordMaxFieldValue*4),
			Color:       discordColorPR,
		}}
	} else {
		send.Content = clipText(msg.Text, 2000)
	}
	return a.send(ctx, ref, send, "", "")
}

// SendEscalationCard implements BotAdapter.
func (a *DiscordAdapter) SendEscalationCard(ctx context.Context, ref ChannelRef, card orchestrator.EscalationCard) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if strings.TrimSpace(card.CardID) == "" {
		return MessageRef{}, fmt.Errorf("%w: escalation card needs a card id", ErrInvalidCard)
	}
	return a.send(ctx, ref, discordEscalationMessage(card), CardEscalation, card.CardID)
}

// SendPRApprovalCard implements BotAdapter.
func (a *DiscordAdapter) SendPRApprovalCard(ctx context.Context, ref ChannelRef, card PRApprovalCard) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if err := card.Validate(); err != nil {
		return MessageRef{}, err
	}
	return a.send(ctx, ref, discordPRMessage(card), CardPRApproval, card.CardID)
}

// SendAlert implements BotAdapter.
func (a *DiscordAdapter) SendAlert(ctx context.Context, ref ChannelRef, alert orchestrator.Alert) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if strings.TrimSpace(alert.Message) == "" {
		return MessageRef{}, fmt.Errorf("%w: alert needs a message", ErrInvalidCard)
	}
	return a.send(ctx, ref, discordAlertMessage(alert), "", "")
}

// send publishes one message and builds its receipt.
func (a *DiscordAdapter) send(_ context.Context, ref ChannelRef, data *discordgo.MessageSend, kind CardKind, cardID string) (MessageRef, error) {
	transport, err := a.transportOrErr()
	if err != nil {
		return MessageRef{}, err
	}
	sent, err := transport.ChannelMessageSendComplex(ref.ID, data)
	if err != nil {
		return MessageRef{}, fmt.Errorf("bot: send discord message: %w", err)
	}
	messageID := ""
	if sent != nil {
		messageID = sent.ID
	}
	return MessageRef{
		Adapter:   AdapterDiscord,
		ChannelID: ref.ID,
		MessageID: messageID,
		Kind:      kind,
		CardID:    cardID,
		SentAt:    a.now(),
	}, nil
}

// handleInteraction turns one Discord component interaction into an action
// event, hands it to the registered handler, and acknowledges the interaction.
func (a *DiscordAdapter) handleInteraction(i *discordgo.InteractionCreate) {
	if i == nil || i.Interaction == nil {
		return
	}
	if i.Interaction.Type != discordgo.InteractionMessageComponent {
		return
	}
	data := i.Interaction.MessageComponentData()
	if strings.TrimSpace(data.CustomID) == "" {
		return
	}
	if IsGenUICallbackData(data.CustomID) {
		a.handleGenUIPress(i.Interaction, data.CustomID)
		return
	}
	kind, action, cardID, err := DecodeActionData(data.CustomID)
	if err != nil {
		a.respond(i.Interaction, "action rejected: invalid button")
		return
	}
	actorID, actorName := discordActor(i.Interaction)
	a.mu.Lock()
	handler := a.handler
	a.mu.Unlock()
	if handler == nil {
		a.respond(i.Interaction, "action rejected: no handler")
		return
	}

	messageID := ""
	if i.Interaction.Message != nil {
		messageID = i.Interaction.Message.ID
	}
	res, herr := handler(context.Background(), ActionEvent{
		Adapter:   AdapterDiscord,
		Kind:      kind,
		CardID:    cardID,
		Action:    action,
		ActorID:   actorID,
		ActorName: actorName,
		ChannelID: i.Interaction.ChannelID,
		MessageID: messageID,
	})
	if herr != nil {
		a.respond(i.Interaction, "action failed")
		return
	}
	text := strings.TrimSpace(res.Text)
	if text == "" {
		if res.Accepted {
			text = "action received"
		} else {
			text = "action rejected"
		}
	}
	a.respond(i.Interaction, text)
}

// handleGenUIPress turns one GenUI button press into a GenUI press event, hands
// it to the registered GenUI handler, and answers the interaction. A press that
// resolves the card updates the message in place, so the buttons show the
// decision instead of offering a second one.
func (a *DiscordAdapter) handleGenUIPress(interaction *discordgo.Interaction, data string) {
	actorID, actorName := discordActor(interaction)
	a.mu.Lock()
	handler := a.genuiHandler
	a.mu.Unlock()
	if handler == nil {
		a.respond(interaction, "action rejected: no handler")
		return
	}
	messageID := ""
	if interaction.Message != nil {
		messageID = interaction.Message.ID
	}
	res, err := handler(context.Background(), GenUIPress{
		Adapter:   AdapterDiscord,
		ActorID:   actorID,
		ActorName: actorName,
		ChannelID: interaction.ChannelID,
		MessageID: messageID,
		Data:      data,
	})
	if err != nil {
		a.respond(interaction, "action failed")
		return
	}
	text := strings.TrimSpace(res.Text)
	if text == "" {
		if res.Accepted {
			text = "action received"
		} else {
			text = "action rejected"
		}
	}
	if res.Updated == nil {
		a.respond(interaction, text)
		return
	}
	a.updateInteraction(interaction, *res.Updated, text)
}

// updateInteraction replaces the message the button sits on with the resolved
// card, which is how Discord shows that a button was decided.
func (a *DiscordAdapter) updateInteraction(interaction *discordgo.Interaction, card GenUICard, text string) {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil || interaction == nil {
		return
	}
	data := discordGenUIInteractionData(card)
	if len(data.Components) == 0 {
		data.Content = clipText(text, 2000)
	}
	if err := transport.InteractionRespond(interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseUpdateMessage,
		Data: data,
	}); err != nil {
		a.respond(interaction, text)
	}
}

// respond acknowledges one interaction with an ephemeral reply.
func (a *DiscordAdapter) respond(interaction *discordgo.Interaction, text string) {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil || interaction == nil {
		return
	}
	_ = transport.InteractionRespond(interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: clipText(text, 2000),
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	})
}

// discordActor reports the human behind an interaction, preferring the guild
// member identity over the user identity.
func discordActor(interaction *discordgo.Interaction) (string, string) {
	if interaction == nil {
		return "", ""
	}
	if interaction.Member != nil && interaction.Member.User != nil {
		return interaction.Member.User.ID, interaction.Member.User.Username
	}
	if interaction.User != nil {
		return interaction.User.ID, interaction.User.Username
	}
	return "", ""
}

// discordEscalationMessage renders the escalate_to_project approval card with
// its approve, revise and cancel buttons.
func discordEscalationMessage(card orchestrator.EscalationCard) *discordgo.MessageSend {
	embed := &discordgo.MessageEmbed{
		Title:       card.Title,
		Description: clipText(card.Objective, discordMaxFieldValue*4),
		Color:       discordColorEscalation,
	}
	if card.TargetProjectID != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Project", Value: clipText(card.TargetProjectID, discordMaxFieldValue), Inline: true,
		})
	}
	if card.PlanID != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Plan", Value: clipText(card.PlanID, discordMaxFieldValue), Inline: true,
		})
	}
	if len(card.DraftAcceptance) > 0 {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Acceptance", Value: clipText(strings.Join(card.DraftAcceptance, "\n"), discordMaxFieldValue),
		})
	}
	if len(card.NonGoals) > 0 {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Non-goals", Value: clipText(strings.Join(card.NonGoals, "\n"), discordMaxFieldValue),
		})
	}
	embed.Footer = &discordgo.MessageEmbedFooter{Text: "HoneyComb escalation " + card.CardID}

	return &discordgo.MessageSend{
		Embeds: []*discordgo.MessageEmbed{embed},
		Components: []discordgo.MessageComponent{
			discordActionRow(card.CardID, CardEscalation, []discordButtonSpec{
				{label: "Approve", style: discordgo.SuccessButton, action: ActionApprove},
				{label: "Revise", style: discordgo.SecondaryButton, action: ActionRevise},
				{label: "Cancel", style: discordgo.DangerButton, action: ActionCancel},
			}),
		},
	}
}

// discordPRMessage renders the pull request merge approval card with its merge,
// reject and open_ade buttons.
func discordPRMessage(card PRApprovalCard) *discordgo.MessageSend {
	embed := &discordgo.MessageEmbed{
		Title:       card.Title,
		Description: clipText(card.Summary, discordMaxFieldValue*4),
		Color:       discordColorPR,
		URL:         card.PRURL,
	}
	if card.WorkID != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Work", Value: clipText(card.WorkID, discordMaxFieldValue), Inline: true,
		})
	}
	if card.BranchName != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Branch", Value: clipText(card.BranchName, discordMaxFieldValue), Inline: true,
		})
	}
	if card.HeadSHA != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Head", Value: clipText(card.HeadSHA, discordMaxFieldValue), Inline: true,
		})
	}
	if card.FilesChanged > 0 || card.Additions > 0 || card.Deletions > 0 {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Diff", Value: fmt.Sprintf("%d files, +%d -%d", card.FilesChanged, card.Additions, card.Deletions), Inline: true,
		})
	}
	if card.Verification != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Verification", Value: clipText(card.Verification, discordMaxFieldValue),
		})
	}
	embed.Footer = &discordgo.MessageEmbedFooter{Text: "HoneyComb pull request " + card.CardID}

	return &discordgo.MessageSend{
		Embeds: []*discordgo.MessageEmbed{embed},
		Components: []discordgo.MessageComponent{
			discordActionRow(card.CardID, CardPRApproval, []discordButtonSpec{
				{label: "Merge", style: discordgo.SuccessButton, action: ActionMerge},
				{label: "Reject", style: discordgo.DangerButton, action: ActionReject},
				{label: "Open in editor", style: discordgo.SecondaryButton, action: ActionOpenADE},
			}),
		},
	}
}

// discordAlertMessage renders the red alert card of one supervision alert.
func discordAlertMessage(alert orchestrator.Alert) *discordgo.MessageSend {
	title := "Alert"
	if kind := strings.TrimSpace(alert.Kind); kind != "" {
		title = "Alert: " + kind
	}
	if severity := strings.TrimSpace(alert.Severity); severity != "" {
		title = title + " (" + severity + ")"
	}
	embed := &discordgo.MessageEmbed{
		Title:       title,
		Description: clipText(alert.Message, discordMaxFieldValue*4),
		Color:       discordColorAlert,
	}
	if alert.ProjectID != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Project", Value: clipText(alert.ProjectID, discordMaxFieldValue), Inline: true,
		})
	}
	if alert.WorkID != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Work", Value: clipText(alert.WorkID, discordMaxFieldValue), Inline: true,
		})
	}
	if alert.CardID != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: "Card", Value: clipText(alert.CardID, discordMaxFieldValue), Inline: true,
		})
	}
	if alert.Actor != "" {
		embed.Footer = &discordgo.MessageEmbedFooter{Text: "actor " + alert.Actor}
	}
	return &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{embed}}
}

// discordButtonSpec describes one button of a card row.
type discordButtonSpec struct {
	label  string
	style  discordgo.ButtonStyle
	action Action
}

// discordActionRow renders one row of card buttons carrying the action payload
// of the card.
func discordActionRow(cardID string, kind CardKind, buttons []discordButtonSpec) discordgo.ActionsRow {
	components := make([]discordgo.MessageComponent, 0, len(buttons))
	for _, button := range buttons {
		components = append(components, discordgo.Button{
			Label:    button.label,
			Style:    button.style,
			CustomID: EncodeActionData(kind, button.action, cardID),
		})
	}
	return discordgo.ActionsRow{Components: components}
}

// clipText shortens a platform bound string.
func clipText(in string, limit int) string {
	if limit <= 0 || len(in) <= limit {
		return in
	}
	return in[:limit]
}
