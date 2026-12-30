package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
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
	// ErrBotSilent reports a message for a bot the computer reports disabled: a
	// disabled bot keeps its settings and runs nothing, so the phone never
	// sends a message nobody answers.
	ErrBotSilent = errors.New("app: the bot is not answering")
	// ErrUnknownEscalation reports a decision on an escalation the phone does
	// not hold.
	ErrUnknownEscalation = errors.New("app: unknown escalation")
	// ErrEscalationAnswered reports a decision on an escalation a person
	// already answered.
	ErrEscalationAnswered = errors.New("app: the escalation is already answered")
	// ErrUnknownDecision reports a decision the phone never offers.
	ErrUnknownDecision = errors.New("app: unknown escalation decision")
)

// The decisions a person may take on an escalation a bot raised.
const (
	// BotDecisionApprove accepts what the bot asked for.
	BotDecisionApprove = "approve"
	// BotDecisionReject refuses what the bot asked for.
	BotDecisionReject = "reject"
)

// BotDecision is one answer of the operator to an escalation a bot raised. The
// escalation id and the decision are echoed from the card the operator tapped:
// the companion never invents an escalation or a decision.
type BotDecision struct {
	// EscalationID names the escalation the answer belongs to.
	EscalationID string
	// Decision is the decision the operator took.
	Decision string
	// Note is what the operator answered beyond the decision.
	Note string
}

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
	// SessionID names the session the bot runs, once the computer opened one.
	// A bot without a session has no conversation the phone can read or write.
	SessionID string
	// Agent is the coding agent the bot runs, for example "opencode".
	Agent string
	// Description is one sentence about what the bot is for.
	Description string
	// Enabled reports whether the bot answers at all. A disabled bot keeps its
	// settings and runs nothing.
	Enabled bool
}

// HasSession reports whether the bot runs a session of its own. A bot that runs
// one has a conversation the phone reads and writes; the session of a bot is
// not one of the sessions of a project, so the Bots tab holds it.
func (b BotSummary) HasSession() bool { return strings.TrimSpace(b.SessionID) != "" }

// Answers reports whether the bot takes a message at all. A domain bot is
// served by an adapter and answers while one of them is online, while a custom
// bot answers only while the computer reports it enabled.
func (b BotSummary) Answers() bool {
	if b.Kind == BotKindDomain {
		return true
	}
	return b.Enabled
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
	// transcripts holds what the phone read of the session each bot runs, by
	// session id. The session of a bot is not one of the sessions of a
	// project, so the Bots tab keeps the conversation the Agent tab never
	// lists.
	transcripts map[string][]client.SessionMessage
	// states holds what the agent of a bot session is doing right now, which is
	// what tells a running bot from one that waits for an answer.
	states map[string]client.SessionState
	// pending holds the lines the phone is sending, per bot session, until the
	// broker answers with the message it stored.
	pending map[string][]pendingMessage
	// pendingSeq names each pending line on the phone alone.
	pendingSeq int
	// escalations are the requests bots raised for a person to answer, newest
	// first as the computer lists them.
	escalations []client.BotEscalation
}

// NewBotsState returns an empty Bots tab state.
func NewBotsState() *BotsState {
	return &BotsState{
		drafts:      make(map[string]string),
		transcripts: make(map[string][]client.SessionMessage),
		states:      make(map[string]client.SessionState),
		pending:     make(map[string][]pendingMessage),
	}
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
	sessions := make(map[string]bool, len(bots))
	for _, bot := range bots {
		if bot.HasSession() {
			sessions[strings.TrimSpace(bot.SessionID)] = true
		}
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
	// A bot that is gone takes its conversation with it: the transcript, the
	// live state and the lines still sending of a session no bot runs would
	// otherwise outlive the bot the operator removed.
	for id := range s.transcripts {
		if !sessions[id] {
			delete(s.transcripts, id)
		}
	}
	for id := range s.states {
		if !sessions[id] {
			delete(s.states, id)
		}
	}
	for id := range s.pending {
		if !sessions[id] {
			delete(s.pending, id)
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

// SelectSession opens the conversation of the bot that runs sessionID, or of
// the bot the operator named by the id the computer gave it, and returns the
// bot it opened. A phone that taps a bot reaches the Bots tab, which keeps what
// the agent of the bot said.
func (s *BotsState) SelectSession(sessionID string) (BotSummary, error) {
	id := strings.TrimSpace(sessionID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if bot, ok := s.botBySessionLocked(id); ok {
		s.selectedID = bot.ID
		return bot, nil
	}
	if s.hasBot(id) {
		s.selectedID = id
		return s.botLocked(id), nil
	}
	return BotSummary{}, fmt.Errorf("%w: %s", ErrUnknownBot, sessionID)
}

// OwnsSession reports whether the session is one a listed bot runs. It is what
// tells the conversation of a bot from a session of a project, which the Agent
// tab holds instead.
func (s *BotsState) OwnsSession(sessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.botBySessionLocked(sessionID)
	return ok
}

// SetMessages replaces the transcript the phone holds for the session a bot
// runs. A line the phone was still sending that the broker now stores is
// answered by that stored message, so it stops being a line of its own.
func (s *BotsState) SetMessages(sessionID string, messages []client.SessionMessage) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	list := make([]client.SessionMessage, len(messages))
	copy(list, messages)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transcripts == nil {
		s.transcripts = make(map[string][]client.SessionMessage)
	}
	s.transcripts[sessionID] = list
	s.settlePendingLocked(sessionID, list)
}

// ApplyMessage appends one message from the event stream to the conversation of
// the bot that runs its session. A message the transcript already holds is
// ignored, so a replay after a reconnect never doubles a line, and a message of
// a session no listed bot runs is dropped: the phone reads the conversation of
// a bot it knows.
func (s *BotsState) ApplyMessage(message client.SessionMessage) {
	sessionID := strings.TrimSpace(message.SessionID)
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.botBySessionLocked(sessionID); !ok {
		return
	}
	if s.holdsMessageLocked(message) {
		return
	}
	s.answerPendingLocked(message)
	s.transcripts[sessionID] = append(s.transcripts[sessionID], message)
}

// Messages returns the transcript of the session a bot runs, the lines the
// phone is still sending last.
func (s *BotsState) Messages(sessionID string) []client.SessionMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.transcriptLocked(strings.TrimSpace(sessionID))
}

// SetState records what the agent of a bot session is doing.
func (s *BotsState) SetState(state client.SessionState) error {
	if strings.TrimSpace(state.SessionID) == "" {
		return fmt.Errorf("%w: state carries no session id", ErrUnknownSession)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.states == nil {
		s.states = make(map[string]client.SessionState)
	}
	s.states[state.SessionID] = state
	return nil
}

// StateOf returns what the agent of a bot session is doing.
func (s *BotsState) StateOf(sessionID string) (client.SessionState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.states[strings.TrimSpace(sessionID)]
	return state, ok
}

// Questions returns the questions the agent of a bot session waits on right
// now, in the order the agent asked them.
func (s *BotsState) Questions(sessionID string) []client.SessionPermission {
	state, ok := s.StateOf(sessionID)
	if !ok {
		return nil
	}
	out := make([]client.SessionPermission, len(state.Permissions))
	copy(out, state.Permissions)
	return out
}

// Answer checks one answer against the questions the agent of a bot session
// waits on right now and returns the request to send. A question that is gone,
// or an answer the agent never offered, is refused here as well as by the
// daemon, so the phone never sends an answer the agent cannot accept.
func (s *BotsState) Answer(sessionID, permissionID, choiceID string) (AnswerRequest, error) {
	sessionID = strings.TrimSpace(sessionID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.states[sessionID]
	if !ok {
		return AnswerRequest{}, fmt.Errorf("%w: %s", ErrUnknownSession, sessionID)
	}
	question, ok := state.Permission(permissionID)
	if !ok {
		return AnswerRequest{}, fmt.Errorf("%w: %s", ErrNoQuestion, permissionID)
	}
	if _, ok := question.Choice(choiceID); !ok {
		return AnswerRequest{}, fmt.Errorf("%w: %s", ErrUnknownChoice, choiceID)
	}
	return AnswerRequest{SessionID: sessionID, PermissionID: permissionID, ChoiceID: choiceID}, nil
}

// Stop returns the request that stops the running turn of a bot session. A
// session whose agent is resting has nothing to stop, which is refused here
// instead of asked of the daemon.
func (s *BotsState) Stop(sessionID string) (StopRequest, error) {
	sessionID = strings.TrimSpace(sessionID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.states[sessionID]
	if !ok {
		return StopRequest{}, fmt.Errorf("%w: %s", ErrUnknownSession, sessionID)
	}
	if !state.Busy() {
		return StopRequest{}, fmt.Errorf("%w: %s", ErrAgentNotRunning, sessionID)
	}
	return StopRequest{SessionID: sessionID}, nil
}

// Send checks a message the operator wrote against the session a bot runs and
// returns the request to send. A session no bot runs, a bot the computer
// reports disabled and a message with no words are refused here instead of
// asked of the daemon.
func (s *BotsState) Send(sessionID, text string) (SendRequest, error) {
	sessionID = strings.TrimSpace(sessionID)
	text = strings.TrimSpace(text)
	s.mu.RLock()
	defer s.mu.RUnlock()
	bot, ok := s.botBySessionLocked(sessionID)
	if !ok {
		return SendRequest{}, fmt.Errorf("%w: %s", ErrUnknownSession, sessionID)
	}
	if !bot.Answers() {
		return SendRequest{}, fmt.Errorf("%w: %s", ErrBotSilent, bot.ID)
	}
	if text == "" {
		return SendRequest{}, ErrEmptyMessage
	}
	return SendRequest{SessionID: sessionID, Text: text}, nil
}

// BeginSend shows a message the phone is about to send to a bot as a line of
// its conversation and returns the id that names it on the phone alone. The
// operator sees what they wrote at once, and the line is replaced by the
// message the broker stored, so the conversation never shows it twice.
func (s *BotsState) BeginSend(request SendRequest) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingSeq++
	id := fmt.Sprintf("sending-%d", s.pendingSeq)
	if s.pending == nil {
		s.pending = make(map[string][]pendingMessage)
	}
	s.pending[request.SessionID] = append(s.pending[request.SessionID], pendingMessage{
		id:        id,
		text:      request.Text,
		createdAt: time.Now().UTC(),
	})
	return id
}

// ConfirmSend replaces the pending line of a send with the message the broker
// stored. The message may already have reached the conversation on the event
// stream, which is why a line that is no longer pending leaves it as it is: the
// message the broker echoed is there already.
func (s *BotsState) ConfirmSend(sessionID, pendingID string, message client.SessionMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dropPendingLocked(sessionID, pendingID) {
		return
	}
	if strings.TrimSpace(message.SessionID) == "" {
		message.SessionID = sessionID
	}
	if s.holdsMessageLocked(message) {
		return
	}
	s.transcripts[sessionID] = append(s.transcripts[sessionID], message)
}

// AbortSend drops the line the phone showed for a message the broker refused,
// so the conversation holds what was really said.
func (s *BotsState) AbortSend(sessionID, pendingID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropPendingLocked(sessionID, pendingID)
}

// Sending reports whether the phone is still sending a message to a bot
// session, which is what keeps the composer from sending a second one.
func (s *BotsState) Sending(sessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.pending[strings.TrimSpace(sessionID)]) > 0
}

// ApplyEscalations replaces the escalations the phone holds, newest first as
// the computer lists them.
func (s *BotsState) ApplyEscalations(escalations []client.BotEscalation) {
	list := make([]client.BotEscalation, len(escalations))
	copy(list, escalations)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.escalations = list
}

// ApplyEscalation files one escalation the event stream announced: a request a
// bot just raised takes its place in the list, and the decision a person took
// replaces the request it answers.
func (s *BotsState) ApplyEscalation(escalation client.BotEscalation) {
	if strings.TrimSpace(escalation.ID) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, held := range s.escalations {
		if held.ID == escalation.ID {
			s.escalations[i] = escalation
			return
		}
	}
	s.escalations = append([]client.BotEscalation{escalation}, s.escalations...)
}

// Escalations returns every escalation the phone holds, newest first.
func (s *BotsState) Escalations() []client.BotEscalation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]client.BotEscalation(nil), s.escalations...)
}

// PendingEscalations returns the escalations nobody answered yet, newest first.
func (s *BotsState) PendingEscalations() []client.BotEscalation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pending := make([]client.BotEscalation, 0, len(s.escalations))
	for _, escalation := range s.escalations {
		if escalation.Pending() {
			pending = append(pending, escalation)
		}
	}
	return pending
}

// Escalation returns the escalation escalationID names.
func (s *BotsState) Escalation(escalationID string) (client.BotEscalation, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.escalationLocked(strings.TrimSpace(escalationID))
}

// Decide checks the decision the operator took on one escalation and returns
// the request to send. An escalation the phone does not hold, one a person
// already answered and a decision the phone never offers are refused here as
// well as by the daemon.
func (s *BotsState) Decide(escalationID, decision string) (BotDecision, error) {
	escalationID = strings.TrimSpace(escalationID)
	decision = strings.TrimSpace(decision)
	s.mu.RLock()
	defer s.mu.RUnlock()
	escalation, ok := s.escalationLocked(escalationID)
	if !ok {
		return BotDecision{}, fmt.Errorf("%w: %s", ErrUnknownEscalation, escalationID)
	}
	if !escalation.Pending() {
		return BotDecision{}, fmt.Errorf("%w: %s is %s", ErrEscalationAnswered, escalationID, escalation.Status)
	}
	if decision != BotDecisionApprove && decision != BotDecisionReject {
		return BotDecision{}, fmt.Errorf("%w: %s", ErrUnknownDecision, decision)
	}
	return BotDecision{EscalationID: escalationID, Decision: decision}, nil
}

// botBySessionLocked returns the bot that runs sessionID. The caller holds the
// lock.
func (s *BotsState) botBySessionLocked(sessionID string) (BotSummary, bool) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return BotSummary{}, false
	}
	for _, bot := range s.bots {
		if bot.HasSession() && strings.TrimSpace(bot.SessionID) == id {
			return bot, true
		}
	}
	return BotSummary{}, false
}

// botLocked returns the bot id names. The caller holds the lock and has already
// checked that the bot is listed.
func (s *BotsState) botLocked(id string) BotSummary {
	for _, bot := range s.bots {
		if bot.ID == id {
			return bot
		}
	}
	return BotSummary{}
}

// escalationLocked returns the escalation escalationID names. The caller holds
// the lock.
func (s *BotsState) escalationLocked(escalationID string) (client.BotEscalation, bool) {
	if escalationID == "" {
		return client.BotEscalation{}, false
	}
	for _, escalation := range s.escalations {
		if escalation.ID == escalationID {
			return escalation, true
		}
	}
	return client.BotEscalation{}, false
}

// transcriptLocked copies the transcript of one bot session and the lines the
// phone is still sending after it. The caller holds the lock.
func (s *BotsState) transcriptLocked(sessionID string) []client.SessionMessage {
	held := s.transcripts[sessionID]
	lines := s.pending[sessionID]
	out := make([]client.SessionMessage, 0, len(held)+len(lines))
	out = append(out, held...)
	for _, line := range lines {
		out = append(out, client.SessionMessage{
			ID:        line.id,
			SessionID: sessionID,
			Role:      client.SessionRoleUser,
			Text:      line.text,
			CreatedAt: line.createdAt,
		})
	}
	return out
}

// holdsMessageLocked reports whether the conversation of a bot session already
// holds a message. The caller holds the lock.
func (s *BotsState) holdsMessageLocked(message client.SessionMessage) bool {
	if message.ID == "" {
		return false
	}
	for _, existing := range s.transcripts[strings.TrimSpace(message.SessionID)] {
		if existing.ID == message.ID {
			return true
		}
	}
	return false
}

// answerPendingLocked drops the pending line a message of the operator answers:
// the words they wrote, echoed back by the broker. The caller holds the lock.
func (s *BotsState) answerPendingLocked(message client.SessionMessage) {
	if message.Role != client.SessionRoleUser {
		return
	}
	sessionID := strings.TrimSpace(message.SessionID)
	lines := s.pending[sessionID]
	text := strings.TrimSpace(message.Text)
	for i, line := range lines {
		if strings.TrimSpace(line.text) != text {
			continue
		}
		s.pending[sessionID] = append(lines[:i], lines[i+1:]...)
		return
	}
}

// settlePendingLocked drops the pending lines a transcript the broker sent
// already holds. The caller holds the lock.
func (s *BotsState) settlePendingLocked(sessionID string, messages []client.SessionMessage) {
	lines := s.pending[sessionID]
	if len(lines) == 0 {
		return
	}
	kept := make([]pendingMessage, 0, len(lines))
	for _, line := range lines {
		stored := false
		for _, message := range messages {
			if message.Role == client.SessionRoleUser && strings.TrimSpace(message.Text) == strings.TrimSpace(line.text) {
				stored = true
				break
			}
		}
		if !stored {
			kept = append(kept, line)
		}
	}
	if len(kept) == 0 {
		delete(s.pending, sessionID)
		return
	}
	s.pending[sessionID] = kept
}

// dropPendingLocked removes one pending line and reports whether it was there.
// The caller holds the lock.
func (s *BotsState) dropPendingLocked(sessionID, pendingID string) bool {
	lines := s.pending[sessionID]
	for i, line := range lines {
		if line.id != pendingID {
			continue
		}
		rest := append(lines[:i], lines[i+1:]...)
		if len(rest) == 0 {
			delete(s.pending, sessionID)
		} else {
			s.pending[sessionID] = rest
		}
		return true
	}
	return false
}
