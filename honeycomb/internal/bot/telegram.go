package bot

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// Telegram message and topic limits enforced by the platform.
const (
	telegramMaxTopicName = 128
	telegramMaxText      = 4096
)

// telegramTransport is the subset of *tgbot.Bot the adapter uses. A test injects
// its own implementation, so the adapter runs without a Telegram connection.
type telegramTransport interface {
	SendMessage(ctx context.Context, params *tgbot.SendMessageParams) (*models.Message, error)
	EditMessageText(ctx context.Context, params *tgbot.EditMessageTextParams) (*models.Message, error)
	AnswerCallbackQuery(ctx context.Context, params *tgbot.AnswerCallbackQueryParams) (bool, error)
	CreateForumTopic(ctx context.Context, params *tgbot.CreateForumTopicParams) (*models.ForumTopic, error)
	RegisterHandler(handlerType tgbot.HandlerType, pattern string, matchType tgbot.MatchType, f tgbot.HandlerFunc, m ...tgbot.Middleware) string
}

var _ telegramTransport = (*tgbot.Bot)(nil)

// TelegramServerURLEnv names the environment variable that overrides the Bot API
// server URL for the Telegram adapter. It lets a deployment or a test drive the
// real Telegram client against a local Bot API server without recompiling.
const TelegramServerURLEnv = "HONEYCOMB_TELEGRAM_API_URL"

// telegramPoller is the long polling loop of a live client. A test transport
// does not implement it, so the adapter starts one goroutine only for a real
// Telegram connection.
type telegramPoller interface {
	Start(ctx context.Context)
}

// TelegramConfig configures the Telegram adapter.
type TelegramConfig struct {
	// Token is the bot token. It is ignored when Transport is injected.
	Token string
	// ChatID is the supergroup or private chat that carries the domain topics.
	ChatID int64
	// Topics maps a domain to its forum topic inside ChatID. A domain without an
	// entry is served by the chat itself.
	Topics map[Domain]int
	// Transport overrides the Telegram client. Nil builds a client from Token.
	Transport telegramTransport
	// Now reports the current time. Nil selects time.Now.
	Now func() time.Time
	// DefaultDomain is the domain a private chat starts in. Zero selects work.
	DefaultDomain Domain
	// ServerURL overrides the Bot API base URL when Transport is nil. Empty
	// reads TelegramServerURLEnv, and an unset variable uses the Telegram cloud.
	ServerURL string
}

// TelegramAdapter is the Telegram transport of the bot gateway. It maps the
// three domains to supergroup topics or to the private chat, creates one forum
// topic per project task, publishes the three cards with their inline keyboards,
// switches the domain of a private chat with /domain, and reports button presses
// to the registered action handler.
type TelegramAdapter struct {
	cfg       TelegramConfig
	transport telegramTransport
	now       func() time.Time
	defaultDM Domain

	mu           sync.Mutex
	topics       map[string]ChannelRef
	dmDomain     map[int64]Domain
	handler      ActionHandler
	genuiHandler GenUIActionHandler
	started      bool
	cancel       context.CancelFunc
}

// NewTelegramAdapter validates cfg and builds a Telegram adapter.
func NewTelegramAdapter(cfg TelegramConfig) (*TelegramAdapter, error) {
	if cfg.ChatID == 0 {
		return nil, fmt.Errorf("%w: telegram needs a chat id", ErrDomainUnmapped)
	}
	topics := make(map[Domain]int, len(cfg.Topics))
	for domain, thread := range cfg.Topics {
		if !domain.Valid() {
			return nil, fmt.Errorf("%w: %q", ErrInvalidDomain, domain)
		}
		if thread < 0 {
			return nil, fmt.Errorf("%w: topic id must not be negative", ErrInvalidChannel)
		}
		if thread == 0 {
			continue
		}
		topics[domain] = thread
	}
	cfg.Topics = topics
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	defaultDM := cfg.DefaultDomain
	if !defaultDM.Valid() {
		defaultDM = DomainWork
	}
	return &TelegramAdapter{
		cfg:       cfg,
		transport: cfg.Transport,
		now:       now,
		defaultDM: defaultDM,
		topics:    make(map[string]ChannelRef),
		dmDomain:  make(map[int64]Domain),
	}, nil
}

// Name implements BotAdapter.
func (a *TelegramAdapter) Name() string { return AdapterTelegram }

// Domains implements BotAdapter and lists the three domains in canonical order.
func (a *TelegramAdapter) Domains() []Domain {
	out := make([]Domain, 0, len(Domains()))
	for _, domain := range Domains() {
		if _, ok := a.cfg.Topics[domain]; ok {
			out = append(out, domain)
			continue
		}
		out = append(out, domain)
	}
	return out
}

// Start registers the callback and command handlers and, for a live client,
// begins long polling in the background.
func (a *TelegramAdapter) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return ErrAlreadyStarted
	}
	transport := a.transport
	a.mu.Unlock()

	if transport == nil {
		if strings.TrimSpace(a.cfg.Token) == "" {
			return fmt.Errorf("%w: telegram needs a token or an injected transport", ErrNotConfigured)
		}
		options := make([]tgbot.Option, 0, 1)
		serverURL := strings.TrimSpace(a.cfg.ServerURL)
		if serverURL == "" {
			serverURL = strings.TrimSpace(os.Getenv(TelegramServerURLEnv))
		}
		if serverURL != "" {
			options = append(options, tgbot.WithServerURL(strings.TrimRight(serverURL, "/")))
		}
		client, err := tgbot.New(a.cfg.Token, options...)
		if err != nil {
			return fmt.Errorf("bot: build telegram client: %w", err)
		}
		transport = client
	}

	transport.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, callbackPrefix, tgbot.MatchTypePrefix,
		func(ctx context.Context, _ *tgbot.Bot, update *models.Update) {
			a.handleCallback(ctx, update)
		})
	transport.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, genUICallbackPrefix, tgbot.MatchTypePrefix,
		func(ctx context.Context, _ *tgbot.Bot, update *models.Update) {
			a.handleGenUIPress(ctx, update)
		})
	transport.RegisterHandler(tgbot.HandlerTypeMessageText, "/domain", tgbot.MatchTypePrefix,
		func(ctx context.Context, _ *tgbot.Bot, update *models.Update) {
			a.handleDomainCommand(ctx, update)
		})

	pollCtx, cancel := context.WithCancel(ctx)
	a.mu.Lock()
	a.transport = transport
	a.started = true
	a.cancel = cancel
	a.mu.Unlock()

	if poller, ok := transport.(telegramPoller); ok {
		go poller.Start(pollCtx)
	}
	return nil
}

// Stop ends long polling and forgets the transport. It is idempotent.
func (a *TelegramAdapter) Stop(_ context.Context) error {
	a.mu.Lock()
	cancel := a.cancel
	a.cancel = nil
	a.started = false
	a.transport = nil
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// OnAction implements BotAdapter.
func (a *TelegramAdapter) OnAction(handler ActionHandler) {
	a.mu.Lock()
	a.handler = handler
	a.mu.Unlock()
}

// OnGenUIPress implements GenUIAdapter and installs the handler every GenUI
// button press is reported to.
func (a *TelegramAdapter) OnGenUIPress(handler GenUIActionHandler) {
	a.mu.Lock()
	a.genuiHandler = handler
	a.mu.Unlock()
}

// SendGenUICard implements GenUIAdapter and publishes one translated GenUI card
// as a text message with the inline keyboard of its buttons.
func (a *TelegramAdapter) SendGenUICard(ctx context.Context, ref ChannelRef, card GenUICard) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if strings.TrimSpace(card.ArtifactID) == "" {
		return MessageRef{}, fmt.Errorf("%w: GenUI card needs an artifact id", ErrInvalidCard)
	}
	if strings.TrimSpace(card.Title) == "" {
		return MessageRef{}, fmt.Errorf("%w: GenUI card needs a title", ErrInvalidCard)
	}
	text, markup := telegramGenUIMessage(card)
	return a.send(ctx, ref, text, markup, "", "")
}

// handleGenUIPress turns one GenUI button press into a GenUI press event, hands
// it to the registered GenUI handler and answers the callback query. A press
// that resolves the card edits the message in place, so the buttons show the
// decision instead of offering a second one.
func (a *TelegramAdapter) handleGenUIPress(ctx context.Context, update *models.Update) {
	if update == nil || update.CallbackQuery == nil {
		return
	}
	query := update.CallbackQuery
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	handler := a.genuiHandler
	a.mu.Unlock()
	if handler == nil {
		a.answer(ctx, query.ID, "action rejected: no handler")
		return
	}
	channelID := ""
	messageID := 0
	chatID := int64(0)
	if query.Message.Message != nil {
		chatID = query.Message.Message.Chat.ID
		channelID = strconv.FormatInt(chatID, 10)
		messageID = query.Message.Message.ID
	}
	res, herr := handler(ctx, GenUIPress{
		Adapter:   AdapterTelegram,
		ActorID:   strconv.FormatInt(query.From.ID, 10),
		ActorName: query.From.Username,
		ChannelID: channelID,
		MessageID: strconv.Itoa(messageID),
		Data:      query.Data,
	})
	if herr != nil {
		a.answer(ctx, query.ID, "action failed")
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
	a.answer(ctx, query.ID, text)
	if res.Updated == nil || messageID == 0 {
		return
	}
	a.editGenUIMessage(ctx, chatID, messageID, *res.Updated)
}

// editGenUIMessage replaces the text and the inline keyboard of one message with
// the resolved card.
func (a *TelegramAdapter) editGenUIMessage(ctx context.Context, chatID int64, messageID int, card GenUICard) {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil || messageID == 0 {
		return
	}
	text, markup := telegramGenUIMessage(card)
	params := &tgbot.EditMessageTextParams{
		ChatID:    chatID,
		MessageID: messageID,
		Text:      clipText(text, telegramMaxText),
	}
	if markup != nil {
		params.ReplyMarkup = markup
	}
	_, _ = transport.EditMessageText(ctx, params)
}

// transportOrErr reports the live transport.
func (a *TelegramAdapter) transportOrErr() (telegramTransport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.started || a.transport == nil {
		return nil, ErrNotStarted
	}
	return a.transport, nil
}

// DMDomain reports the domain a private chat is currently in.
func (a *TelegramAdapter) DMDomain(chatID int64) Domain {
	a.mu.Lock()
	defer a.mu.Unlock()
	if domain, ok := a.dmDomain[chatID]; ok {
		return domain
	}
	return a.defaultDM
}

// SetDMDomain switches the domain of a private chat.
func (a *TelegramAdapter) SetDMDomain(chatID int64, domain Domain) error {
	if !domain.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidDomain, domain)
	}
	a.mu.Lock()
	a.dmDomain[chatID] = domain
	a.mu.Unlock()
	return nil
}

// DomainChannel implements BotAdapter. A domain with a configured forum topic
// resolves to that topic; every other domain resolves to the chat itself, which
// is the private chat an operator switches with /domain.
func (a *TelegramAdapter) DomainChannel(domain Domain) (ChannelRef, error) {
	if !domain.Valid() {
		return ChannelRef{}, fmt.Errorf("%w: %q", ErrInvalidDomain, domain)
	}
	if a.cfg.ChatID == 0 {
		return ChannelRef{}, fmt.Errorf("%w: %q", ErrDomainUnmapped, domain)
	}
	chat := strconv.FormatInt(a.cfg.ChatID, 10)
	if topic, ok := a.cfg.Topics[domain]; ok && topic > 0 {
		return ChannelRef{
			Domain:   domain,
			Kind:     ChannelTopic,
			ID:       chat,
			ParentID: chat,
			ThreadID: topic,
			Title:    domain.Label(),
		}, nil
	}
	return ChannelRef{
		Domain: domain,
		Kind:   ChannelDirect,
		ID:     chat,
		Title:  domain.Label(),
	}, nil
}

// EnsureTopic implements BotAdapter and opens one forum topic per project task.
// A chat that carries no forum topics keeps the task in its domain channel.
func (a *TelegramAdapter) EnsureTopic(ctx context.Context, spec ThreadSpec) (ChannelRef, error) {
	if err := spec.Validate(); err != nil {
		return ChannelRef{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := spec.Key()
	a.mu.Lock()
	if cached, ok := a.topics[key]; ok {
		a.mu.Unlock()
		return cached, nil
	}
	a.mu.Unlock()

	if len(a.cfg.Topics) == 0 {
		return a.DomainChannel(spec.Domain)
	}
	transport, err := a.transportOrErr()
	if err != nil {
		return ChannelRef{}, err
	}
	topic, err := transport.CreateForumTopic(ctx, &tgbot.CreateForumTopicParams{
		ChatID: a.cfg.ChatID,
		Name:   clipText(spec.Name(), telegramMaxTopicName),
	})
	if err != nil {
		return ChannelRef{}, fmt.Errorf("bot: create telegram topic: %w", err)
	}
	if topic == nil || topic.MessageThreadID <= 0 {
		return ChannelRef{}, fmt.Errorf("bot: telegram topic has no thread id")
	}
	chat := strconv.FormatInt(a.cfg.ChatID, 10)
	ref := ChannelRef{
		Domain:    spec.Domain,
		Kind:      ChannelTopic,
		ID:        chat,
		ParentID:  chat,
		ThreadID:  topic.MessageThreadID,
		ProjectID: spec.ProjectID,
		WorkID:    spec.WorkID,
		Title:     clipText(spec.Name(), telegramMaxTopicName),
	}
	a.mu.Lock()
	a.topics[key] = ref
	a.mu.Unlock()
	return ref, nil
}

// SendMessage implements BotAdapter.
func (a *TelegramAdapter) SendMessage(ctx context.Context, ref ChannelRef, msg Message) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if err := msg.Validate(); err != nil {
		return MessageRef{}, err
	}
	text := strings.TrimSpace(msg.Text)
	if title := strings.TrimSpace(msg.Title); title != "" {
		text = title + "\n\n" + text
	}
	return a.send(ctx, ref, text, nil, "", "")
}

// SendEscalationCard implements BotAdapter.
func (a *TelegramAdapter) SendEscalationCard(ctx context.Context, ref ChannelRef, card orchestrator.EscalationCard) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if strings.TrimSpace(card.CardID) == "" {
		return MessageRef{}, fmt.Errorf("%w: escalation card needs a card id", ErrInvalidCard)
	}
	text, markup := telegramEscalationMessage(card)
	return a.send(ctx, ref, text, markup, CardEscalation, card.CardID)
}

// SendPRApprovalCard implements BotAdapter.
func (a *TelegramAdapter) SendPRApprovalCard(ctx context.Context, ref ChannelRef, card PRApprovalCard) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if err := card.Validate(); err != nil {
		return MessageRef{}, err
	}
	text, markup := telegramPRMessage(card)
	return a.send(ctx, ref, text, markup, CardPRApproval, card.CardID)
}

// SendAlert implements BotAdapter.
func (a *TelegramAdapter) SendAlert(ctx context.Context, ref ChannelRef, alert orchestrator.Alert) (MessageRef, error) {
	if err := ref.Validate(); err != nil {
		return MessageRef{}, err
	}
	if strings.TrimSpace(alert.Message) == "" {
		return MessageRef{}, fmt.Errorf("%w: alert needs a message", ErrInvalidCard)
	}
	return a.send(ctx, ref, telegramAlertMessage(alert), nil, "", "")
}

// send publishes one message and builds its receipt.
func (a *TelegramAdapter) send(ctx context.Context, ref ChannelRef, text string, markup *models.InlineKeyboardMarkup, kind CardKind, cardID string) (MessageRef, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	transport, err := a.transportOrErr()
	if err != nil {
		return MessageRef{}, err
	}
	params := &tgbot.SendMessageParams{
		ChatID:          telegramChatID(ref.ID),
		MessageThreadID: ref.ThreadID,
		Text:            clipText(text, telegramMaxText),
	}
	if markup != nil {
		params.ReplyMarkup = markup
	}
	sent, err := transport.SendMessage(ctx, params)
	if err != nil {
		return MessageRef{}, fmt.Errorf("bot: send telegram message: %w", err)
	}
	messageID := ""
	if sent != nil {
		messageID = strconv.Itoa(sent.ID)
	}
	return MessageRef{
		Adapter:   AdapterTelegram,
		ChannelID: ref.ID,
		ThreadID:  ref.ThreadID,
		MessageID: messageID,
		Kind:      kind,
		CardID:    cardID,
		SentAt:    a.now(),
	}, nil
}

// telegramChatID renders a chat reference as the numeric id Telegram expects.
func telegramChatID(id string) any {
	if n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64); err == nil {
		return n
	}
	return id
}

// handleCallback turns one inline keyboard press into an action event, hands it
// to the registered handler and answers the callback query.
func (a *TelegramAdapter) handleCallback(ctx context.Context, update *models.Update) {
	if update == nil || update.CallbackQuery == nil {
		return
	}
	query := update.CallbackQuery
	kind, action, cardID, err := DecodeActionData(query.Data)
	if err != nil {
		a.answer(ctx, query.ID, "action rejected: invalid button")
		return
	}
	a.mu.Lock()
	handler := a.handler
	a.mu.Unlock()
	if handler == nil {
		a.answer(ctx, query.ID, "action rejected: no handler")
		return
	}
	channelID := ""
	messageID := ""
	if query.Message.Message != nil {
		channelID = strconv.FormatInt(query.Message.Message.Chat.ID, 10)
		messageID = strconv.Itoa(query.Message.Message.ID)
	}
	actorID := strconv.FormatInt(query.From.ID, 10)
	if ctx == nil {
		ctx = context.Background()
	}
	res, herr := handler(ctx, ActionEvent{
		Adapter:   AdapterTelegram,
		Kind:      kind,
		CardID:    cardID,
		Action:    action,
		ActorID:   actorID,
		ActorName: query.From.Username,
		ChannelID: channelID,
		MessageID: messageID,
	})
	if herr != nil {
		a.answer(ctx, query.ID, "action failed")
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
	a.answer(ctx, query.ID, text)
}

// answer replies to one callback query.
func (a *TelegramAdapter) answer(ctx context.Context, queryID, text string) {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil || strings.TrimSpace(queryID) == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, _ = transport.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: queryID,
		Text:            clipText(text, 200),
	})
}

// handleDomainCommand implements /domain <name> for a private chat.
func (a *TelegramAdapter) handleDomainCommand(ctx context.Context, update *models.Update) {
	if update == nil || update.Message == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	chatID := update.Message.Chat.ID
	fields := strings.Fields(update.Message.Text)
	if len(fields) < 2 {
		a.replyDirect(ctx, chatID, update.Message.MessageThreadID, "domain is "+string(a.DMDomain(chatID)))
		return
	}
	domain, err := ParseDomain(fields[1])
	if err != nil {
		a.replyDirect(ctx, chatID, update.Message.MessageThreadID, "unknown domain: "+fields[1])
		return
	}
	if err := a.SetDMDomain(chatID, domain); err != nil {
		a.replyDirect(ctx, chatID, update.Message.MessageThreadID, "domain switch failed")
		return
	}
	a.replyDirect(ctx, chatID, update.Message.MessageThreadID, "domain switched to "+string(domain))
}

// replyDirect sends a plain answer into the chat a command came from.
func (a *TelegramAdapter) replyDirect(ctx context.Context, chatID int64, threadID int, text string) {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil {
		return
	}
	_, _ = transport.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:          chatID,
		MessageThreadID: threadID,
		Text:            clipText(text, telegramMaxText),
	})
}

// telegramEscalationMessage renders the escalate_to_project approval card and
// its inline keyboard.
func telegramEscalationMessage(card orchestrator.EscalationCard) (string, *models.InlineKeyboardMarkup) {
	lines := []string{"ESCALATION: " + card.Title}
	if card.Objective != "" {
		lines = append(lines, "", card.Objective)
	}
	if card.TargetProjectID != "" {
		lines = append(lines, "", "Project: "+card.TargetProjectID)
	}
	if card.PlanID != "" {
		lines = append(lines, "Plan: "+card.PlanID)
	}
	if len(card.DraftAcceptance) > 0 {
		lines = append(lines, "", "Acceptance:")
		for _, item := range card.DraftAcceptance {
			lines = append(lines, "- "+item)
		}
	}
	if len(card.NonGoals) > 0 {
		lines = append(lines, "", "Non-goals:")
		for _, item := range card.NonGoals {
			lines = append(lines, "- "+item)
		}
	}
	lines = append(lines, "", "Card: "+card.CardID)

	markup := telegramMarkup(card.CardID, CardEscalation, [][]telegramButtonSpec{{
		{label: "Approve", action: ActionApprove},
		{label: "Revise", action: ActionRevise},
		{label: "Cancel", action: ActionCancel},
	}})
	return strings.Join(lines, "\n"), markup
}

// telegramPRMessage renders the pull request merge approval card and its inline
// keyboard.
func telegramPRMessage(card PRApprovalCard) (string, *models.InlineKeyboardMarkup) {
	lines := []string{"PULL REQUEST: " + card.Title}
	if card.Summary != "" {
		lines = append(lines, "", card.Summary)
	}
	if card.WorkID != "" {
		lines = append(lines, "", "Work: "+card.WorkID)
	}
	if card.BranchName != "" {
		lines = append(lines, "Branch: "+card.BranchName)
	}
	if card.HeadSHA != "" {
		lines = append(lines, "Head: "+card.HeadSHA)
	}
	if card.FilesChanged > 0 || card.Additions > 0 || card.Deletions > 0 {
		lines = append(lines, fmt.Sprintf("Diff: %d files, +%d -%d", card.FilesChanged, card.Additions, card.Deletions))
	}
	if card.Verification != "" {
		lines = append(lines, "", "Verification: "+card.Verification)
	}
	if card.PRURL != "" {
		lines = append(lines, "", card.PRURL)
	}
	lines = append(lines, "", "Card: "+card.CardID)

	markup := telegramMarkup(card.CardID, CardPRApproval, [][]telegramButtonSpec{
		{
			{label: "Merge", action: ActionMerge},
			{label: "Reject", action: ActionReject},
		},
		{
			{label: "Open in editor", action: ActionOpenADE},
		},
	})
	return strings.Join(lines, "\n"), markup
}

// telegramAlertMessage renders the red alert card.
func telegramAlertMessage(alert orchestrator.Alert) string {
	title := "ALERT"
	if kind := strings.TrimSpace(alert.Kind); kind != "" {
		title = "ALERT: " + kind
	}
	if severity := strings.TrimSpace(alert.Severity); severity != "" {
		title = title + " (" + severity + ")"
	}
	lines := []string{title, "", alert.Message}
	if alert.ProjectID != "" {
		lines = append(lines, "", "Project: "+alert.ProjectID)
	}
	if alert.WorkID != "" {
		lines = append(lines, "Work: "+alert.WorkID)
	}
	if alert.CardID != "" {
		lines = append(lines, "Card: "+alert.CardID)
	}
	return strings.Join(lines, "\n")
}

// telegramButtonSpec describes one inline keyboard button.
type telegramButtonSpec struct {
	label  string
	action Action
}

// telegramMarkup renders the inline keyboard of a card.
func telegramMarkup(cardID string, kind CardKind, rows [][]telegramButtonSpec) *models.InlineKeyboardMarkup {
	keyboard := make([][]models.InlineKeyboardButton, 0, len(rows))
	for _, row := range rows {
		buttons := make([]models.InlineKeyboardButton, 0, len(row))
		for _, button := range row {
			buttons = append(buttons, models.InlineKeyboardButton{
				Text:         button.label,
				CallbackData: EncodeActionData(kind, button.action, cardID),
			})
		}
		keyboard = append(keyboard, buttons)
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: keyboard}
}
