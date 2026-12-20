package bot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// fixedTime is the deterministic clock every test uses.
var fixedTime = time.Date(2025, time.March, 4, 9, 30, 0, 0, time.UTC)

// fakeDiscord is an offline discordTransport. It records every call and hands
// the registered interaction handler back to the test.
type fakeDiscord struct {
	mu        sync.Mutex
	opened    bool
	closed    bool
	handler   interface{}
	sent      []*discordgo.MessageSend
	sentTo    []string
	threads   []string
	responses []string
	full      []*discordgo.InteractionResponse
	nextID    int

	openErr    error
	sendErr    error
	threadErr  error
	respondErr error
}

func (f *fakeDiscord) Open() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return f.openErr
	}
	f.opened = true
	return nil
}

func (f *fakeDiscord) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeDiscord) AddHandler(handler interface{}) func() {
	f.mu.Lock()
	f.handler = handler
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.handler = nil
		f.mu.Unlock()
	}
}

func (f *fakeDiscord) ChannelMessageSendComplex(channelID string, data *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	f.nextID++
	f.sent = append(f.sent, data)
	f.sentTo = append(f.sentTo, channelID)
	return &discordgo.Message{ID: "msg-" + strconv.Itoa(f.nextID), ChannelID: channelID}, nil
}

func (f *fakeDiscord) ThreadStartComplex(channelID string, data *discordgo.ThreadStart, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.threadErr != nil {
		return nil, f.threadErr
	}
	f.nextID++
	f.threads = append(f.threads, data.Name)
	return &discordgo.Channel{ID: "thread-" + strconv.Itoa(f.nextID), Name: data.Name, ParentID: channelID}, nil
}

func (f *fakeDiscord) InteractionRespond(_ *discordgo.Interaction, resp *discordgo.InteractionResponse, _ ...discordgo.RequestOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.respondErr != nil {
		return f.respondErr
	}
	text := ""
	if resp != nil && resp.Data != nil {
		text = resp.Data.Content
	}
	f.responses = append(f.responses, text)
	f.full = append(f.full, resp)
	return nil
}

// lastFullResponse returns the whole last interaction response, so a test can
// read the updated message of a resolved GenUI card.
func (f *fakeDiscord) lastFullResponse() *discordgo.InteractionResponse {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.full) == 0 {
		return nil
	}
	return f.full[len(f.full)-1]
}

// press delivers one button press to the handler the adapter registered.
func (f *fakeDiscord) press(customID, actorID, actorName string) error {
	f.mu.Lock()
	handler := f.handler
	f.mu.Unlock()
	press, ok := handler.(func(*discordgo.Session, *discordgo.InteractionCreate))
	if !ok {
		return errors.New("fakeDiscord: no interaction handler registered")
	}
	press(nil, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		Type:      discordgo.InteractionMessageComponent,
		ChannelID: "chan-work",
		Member:    &discordgo.Member{User: &discordgo.User{ID: actorID, Username: actorName}},
		Data:      discordgo.MessageComponentInteractionData{CustomID: customID},
	}})
	return nil
}

func (f *fakeDiscord) lastResponse() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.responses) == 0 {
		return ""
	}
	return f.responses[len(f.responses)-1]
}

func (f *fakeDiscord) sentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

func (f *fakeDiscord) lastSent() *discordgo.MessageSend {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		return nil
	}
	return f.sent[len(f.sent)-1]
}

// fakeTelegram is an offline telegramTransport with the same contract.
type fakeTelegram struct {
	mu       sync.Mutex
	params   []*tgbot.SendMessageParams
	edits    []*tgbot.EditMessageTextParams
	topics   []string
	answers  []string
	handlers map[string]tgbot.HandlerFunc
	nextID   int

	sendErr  error
	editErr  error
	topicErr error
}

// handlerKey indexes the registered handlers of the fake by type and pattern.
func handlerKey(handlerType tgbot.HandlerType, pattern string) string {
	return fmt.Sprintf("%v|%s", handlerType, pattern)
}

func newFakeTelegram() *fakeTelegram {
	return &fakeTelegram{handlers: make(map[string]tgbot.HandlerFunc)}
}

func (f *fakeTelegram) SendMessage(_ context.Context, params *tgbot.SendMessageParams) (*models.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	f.nextID++
	f.params = append(f.params, params)
	return &models.Message{ID: f.nextID}, nil
}

func (f *fakeTelegram) EditMessageText(_ context.Context, params *tgbot.EditMessageTextParams) (*models.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.editErr != nil {
		return nil, f.editErr
	}
	f.edits = append(f.edits, params)
	return &models.Message{ID: params.MessageID}, nil
}

func (f *fakeTelegram) AnswerCallbackQuery(_ context.Context, params *tgbot.AnswerCallbackQueryParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, params.Text)
	return true, nil
}

func (f *fakeTelegram) CreateForumTopic(_ context.Context, params *tgbot.CreateForumTopicParams) (*models.ForumTopic, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.topicErr != nil {
		return nil, f.topicErr
	}
	f.topics = append(f.topics, params.Name)
	return &models.ForumTopic{MessageThreadID: 900 + len(f.topics)}, nil
}

func (f *fakeTelegram) RegisterHandler(handlerType tgbot.HandlerType, pattern string, _ tgbot.MatchType, handler tgbot.HandlerFunc, _ ...tgbot.Middleware) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := handlerKey(handlerType, pattern)
	f.handlers[key] = handler
	return key
}

// press delivers one callback press to the registered callback handler.
func (f *fakeTelegram) press(data string, actorID int64, username string) error {
	return f.pressWithPrefix(callbackPrefix, data, actorID, username)
}

// pressGenUI delivers one GenUI button press to the registered GenUI callback
// handler.
func (f *fakeTelegram) pressGenUI(data string, actorID int64, username string) error {
	return f.pressWithPrefix(genUICallbackPrefix, data, actorID, username)
}

// pressWithPrefix delivers one callback press to the handler registered for one
// callback prefix.
func (f *fakeTelegram) pressWithPrefix(prefix, data string, actorID int64, username string) error {
	f.mu.Lock()
	handler, ok := f.handlers[handlerKey(tgbot.HandlerTypeCallbackQueryData, prefix)]
	f.mu.Unlock()
	if !ok {
		return errors.New("fakeTelegram: no callback handler registered")
	}
	handler(context.Background(), nil, &models.Update{CallbackQuery: &models.CallbackQuery{
		ID:   "cb-1",
		From: models.User{ID: actorID, Username: username},
		Data: data,
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{
			ID:   77,
			Chat: models.Chat{ID: -1001234},
		}},
	}})
	return nil
}

// command delivers one text command to the /domain handler.
func (f *fakeTelegram) command(text string, chatID int64) error {
	f.mu.Lock()
	handler, ok := f.handlers[handlerKey(tgbot.HandlerTypeMessageText, "/domain")]
	f.mu.Unlock()
	if !ok {
		return errors.New("fakeTelegram: no command handler registered")
	}
	handler(context.Background(), nil, &models.Update{Message: &models.Message{
		ID:   78,
		Chat: models.Chat{ID: chatID},
		Text: text,
	}})
	return nil
}

func (f *fakeTelegram) lastAnswer() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.answers) == 0 {
		return ""
	}
	return f.answers[len(f.answers)-1]
}

func (f *fakeTelegram) lastParams() *tgbot.SendMessageParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.params) == 0 {
		return nil
	}
	return f.params[len(f.params)-1]
}

// lastEdit returns the params of the last edited message.
func (f *fakeTelegram) lastEdit() *tgbot.EditMessageTextParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.edits) == 0 {
		return nil
	}
	return f.edits[len(f.edits)-1]
}

func (f *fakeTelegram) sentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.params)
}

// callbackDataOf returns the inline keyboard payloads of a Discord message.
func discordCallbackData(send *discordgo.MessageSend) []string {
	if send == nil {
		return nil
	}
	var out []string
	for _, component := range send.Components {
		row, ok := component.(discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, inner := range row.Components {
			button, ok := inner.(discordgo.Button)
			if !ok {
				continue
			}
			out = append(out, button.CustomID)
		}
	}
	return out
}

// telegramCallbackData returns the inline keyboard payloads of a Telegram message.
func telegramCallbackData(params *tgbot.SendMessageParams) []string {
	if params == nil {
		return nil
	}
	markup, ok := params.ReplyMarkup.(*models.InlineKeyboardMarkup)
	if !ok {
		return nil
	}
	var out []string
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			out = append(out, button.CallbackData)
		}
	}
	return out
}

// recordingDecisions records every authorized action the gateway dispatched.
type recordingDecisions struct {
	mu     sync.Mutex
	events []ActionEvent
	text   string
	err    error
}

func (r *recordingDecisions) handler(_ context.Context, ev ActionEvent) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	if r.err != nil {
		return "", r.err
	}
	if r.text != "" {
		return r.text, nil
	}
	return "decided " + string(ev.Action), nil
}

func (r *recordingDecisions) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

func (r *recordingDecisions) last() (ActionEvent, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.events) == 0 {
		return ActionEvent{}, false
	}
	return r.events[len(r.events)-1], true
}

// joinActions renders action lists for failure messages.
func joinActions(actions []Action) string {
	parts := make([]string, 0, len(actions))
	for _, action := range actions {
		parts = append(parts, string(action))
	}
	return strings.Join(parts, ",")
}
