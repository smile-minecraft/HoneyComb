package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Escalations are what an L1 bot asks a person. The daemon seeds none: a data
// directory without bot_escalations.json holds no escalation, and every one of
// them was raised by a bot the person created.
//
// An approved escalation closes the loop between the two levels: the daemon
// creates the HiveWork plan of the project the bot asked for and hands it to the
// lead of that project as a message of the bot, so the L2 agent is woken by the
// decision a person took. A rejected escalation closes nothing but itself.
const (
	// botEscalationsFileName holds the escalations bots raised.
	botEscalationsFileName = "bot_escalations.json"
	// botEscalationIDPrefix starts every identifier the daemon minted for an
	// escalation.
	botEscalationIDPrefix = "esc-"
	// botEscalationPlanPrefix starts the identifier of the plan an approved
	// escalation becomes, so approving the same escalation twice never creates a
	// second plan.
	botEscalationPlanPrefix = "plan-"
	// maxEscalations bounds the list one data directory keeps. The oldest
	// answered escalation goes first, so an open request is never dropped to make
	// room for a newer one.
	maxEscalations = 500
	// maxEscalationTextBytes bounds one stored text of an escalation.
	maxEscalationTextBytes = 64 << 10
	// maxEscalationListItems bounds options and plan steps on one escalation.
	maxEscalationListItems = 64
	// maxPendingEscalationsPerBot bounds what one bot may have waiting for a
	// person at the same time. An open request is never trimmed from the list, so
	// this is the bound that keeps a bot from filling the list with requests
	// nobody answered.
	maxPendingEscalationsPerBot = 16
)

var (
	// errEscalationNotFound reports an identifier the store does not hold.
	errEscalationNotFound = errors.New("honeycombd: escalation not found")
	// errEscalationDecided reports an escalation a person already answered.
	errEscalationDecided = errors.New("honeycombd: escalation already answered")
	// errEscalationInvalid reports malformed or oversized escalation text.
	errEscalationInvalid = errors.New("honeycombd: invalid escalation input")
	// errEscalationBacklog reports a bot that already waits for an answer to as
	// many escalations as this daemon keeps.
	errEscalationBacklog = errors.New("honeycombd: the bot is waiting for a person already")
)

// botEscalation is one request a bot raised, as this daemon stores it. The
// fields client.BotEscalation carries are what a client reads; the rest is what
// the daemon keeps to close the loop when a person approves: the project the
// plan goes to, the plan it became and the session the lead of that project was
// woken in.
type botEscalation struct {
	client.BotEscalation
	// DomainID is the optional domain label of the bot that raised it.
	DomainID string `json:"domainId,omitempty"`
	// ProjectID is the project the plan of an approval goes to.
	ProjectID string `json:"projectId,omitempty"`
	// Steps are the steps the bot proposed, when it raised the escalation
	// through its own plan tool.
	Steps []string `json:"steps,omitempty"`
	// PlanID is the HiveWork work item an approval created.
	PlanID string `json:"planId,omitempty"`
	// LeadSessionID is the session of the target project that was woken.
	LeadSessionID string `json:"leadSessionId,omitempty"`
}

// botEscalationAnswer is one escalation as the control plane answers it: the
// fields a client of this wave reads, plus the plan and the lead session an
// approval became. A client that does not know the extra fields ignores them,
// which is what the protocol promises both ways.
type botEscalationAnswer struct {
	client.BotEscalation
	ProjectID     string `json:"projectId,omitempty"`
	PlanID        string `json:"planId,omitempty"`
	LeadSessionID string `json:"leadSessionId,omitempty"`
}

// answer is the escalation as a client reads it.
func (e botEscalation) answer() botEscalationAnswer {
	return botEscalationAnswer{
		BotEscalation: e.BotEscalation,
		ProjectID:     e.ProjectID,
		PlanID:        e.PlanID,
		LeadSessionID: e.LeadSessionID,
	}
}

// botEscalationFile is the on-disk shape of bot_escalations.json.
type botEscalationFile struct {
	Escalations []botEscalation `json:"escalations"`
}

// botEscalationStore owns the escalations bots raised. Every write goes through
// a temporary file, a sync and a rename, so a daemon that dies mid-write leaves
// the previous list behind.
type botEscalationStore struct {
	mu    sync.Mutex
	path  string
	now   func() time.Time
	state botEscalationFile
}

// openBotEscalations reads bot_escalations.json. A missing file is a data
// directory where no bot ever asked for anything: the store answers an empty
// list and writes nothing.
func openBotEscalations(dataDir string, now func() time.Time) (*botEscalationStore, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("honeycombd: a data directory is required for the escalations")
	}
	if now == nil {
		now = time.Now
	}
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("honeycombd: resolve the data directory of the escalations: %w", err)
	}
	store := &botEscalationStore{path: filepath.Join(dir, botEscalationsFileName), now: now}
	raw, err := os.ReadFile(store.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("honeycombd: read escalations: %w", err)
	}
	// A file this daemon wrote holds a list of escalations and nothing else, so
	// any other shape is damaged rather than an empty list.
	if len(raw) == 0 {
		return nil, fmt.Errorf("honeycombd: escalations %s is empty", store.path)
	}
	var state botEscalationFile
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("honeycombd: decode escalations %s: %w", store.path, err)
	}
	store.state = state
	return store, nil
}

// List returns the escalations matching the filter, newest first.
func (s *botEscalationStore) List(filter client.BotEscalationListParams) []botEscalation {
	s.mu.Lock()
	defer s.mu.Unlock()
	botID := strings.TrimSpace(filter.BotID)
	status := strings.TrimSpace(filter.Status)
	out := make([]botEscalation, 0, len(s.state.Escalations))
	for _, escalation := range s.state.Escalations {
		if botID != "" && escalation.BotID != botID {
			continue
		}
		if status != "" && escalation.Status != status {
			continue
		}
		out = append(out, escalation.copy())
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out
}

// Get returns one escalation.
func (s *botEscalationStore) Get(id string) (botEscalation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return botEscalation{}, fmt.Errorf("%w: %s", errEscalationNotFound, id)
	}
	return s.state.Escalations[index].copy(), nil
}

// hasPending reports whether one bot waits for a person to answer it.
func (s *botEscalationStore) hasPending(botID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, escalation := range s.state.Escalations {
		if escalation.BotID == botID && escalation.Pending() {
			return true
		}
	}
	return false
}

// Raise records a new escalation as pending and returns it as it was stored.
func (s *botEscalationStore) Raise(in botEscalation) (botEscalation, error) {
	if strings.TrimSpace(in.BotID) == "" {
		return botEscalation{}, errors.New("honeycombd: an escalation names the bot that raised it")
	}
	if strings.TrimSpace(in.Title) == "" && strings.TrimSpace(in.Question) == "" {
		return botEscalation{}, errors.New("honeycombd: an escalation needs a title or a question")
	}
	for field, value := range map[string]string{
		"title": in.Title, "question": in.Question, "context": in.Context,
	} {
		if err := validateEscalationText(field, value); err != nil {
			return botEscalation{}, err
		}
	}
	for field, list := range map[string][]string{
		"options": in.Options, "steps": in.Steps,
	} {
		if len(list) > maxEscalationListItems {
			return botEscalation{}, fmt.Errorf("%w: %s has more than %d items", errEscalationInvalid, field, maxEscalationListItems)
		}
		for _, item := range list {
			if err := validateEscalationText(field, item); err != nil {
				return botEscalation{}, err
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A request a person still has to see is never trimmed from the list, so the
	// open requests of one bot are bounded here: a second request of a bot that
	// already waits for an answer to maxPendingEscalationsPerBot of them is
	// refused instead of piling up behind them.
	if pending := s.pendingCountLocked(in.BotID); pending >= maxPendingEscalationsPerBot {
		return botEscalation{}, fmt.Errorf("%w: %q waits for an answer to %d escalations already",
			errEscalationBacklog, in.BotID, pending)
	}
	id, err := newEscalationID()
	if err != nil {
		return botEscalation{}, err
	}
	for s.indexLocked(id) >= 0 {
		if id, err = newEscalationID(); err != nil {
			return botEscalation{}, err
		}
	}
	stamp := s.now().UTC()
	next := in.copy()
	next.ID, next.Status, next.Decision, next.Note = id, client.BotEscalationPending, "", ""
	next.CreatedAt, next.DecidedAt = stamp, nil
	previous := s.state.Escalations
	s.state.Escalations = append(append([]botEscalation{}, previous...), next)
	s.trimLocked()
	if err := s.persistLocked(); err != nil {
		s.state.Escalations = previous
		return botEscalation{}, err
	}
	return next.copy(), nil
}

// decide answers one escalation and returns it as it was stored together with
// the record it replaced, so a decision whose follow-up fails can be taken back.
func (s *botEscalationStore) decide(id, decision, note string) (botEscalation, botEscalation, error) {
	if err := validateEscalationText("note", note); err != nil {
		return botEscalation{}, botEscalation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return botEscalation{}, botEscalation{}, fmt.Errorf("%w: %s", errEscalationNotFound, id)
	}
	previous := s.state.Escalations[index]
	if !previous.Pending() {
		return botEscalation{}, previous, fmt.Errorf("%w: %s", errEscalationDecided, id)
	}
	stamp := s.now().UTC()
	next := previous.copy()
	next.Decision, next.Note, next.DecidedAt = decision, note, &stamp
	if decision == client.BotEscalationApprove {
		next.Status = client.BotEscalationApproved
	} else {
		next.Status = client.BotEscalationRejected
	}
	s.state.Escalations[index] = next
	if err := s.persistLocked(); err != nil {
		s.state.Escalations[index] = previous
		return botEscalation{}, previous, err
	}
	return next.copy(), previous, nil
}

// restore puts a decision back the way it was, for an approval whose plan or
// handoff could not be made: a person who answers again then finds the request
// waiting instead of half done.
func (s *botEscalationStore) restore(previous botEscalation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(previous.ID)
	if index < 0 {
		return fmt.Errorf("%w: %s", errEscalationNotFound, previous.ID)
	}
	current := s.state.Escalations[index]
	s.state.Escalations[index] = previous
	if err := s.persistLocked(); err != nil {
		s.state.Escalations[index] = current
		return err
	}
	return nil
}

// recordOutcome remembers the plan and the session an approved escalation
// became.
func (s *botEscalationStore) recordOutcome(id, planID, leadSessionID string) (botEscalation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return botEscalation{}, fmt.Errorf("%w: %s", errEscalationNotFound, id)
	}
	previous := s.state.Escalations[index]
	next := previous.copy()
	next.PlanID, next.LeadSessionID = planID, leadSessionID
	s.state.Escalations[index] = next
	if err := s.persistLocked(); err != nil {
		s.state.Escalations[index] = previous
		return botEscalation{}, err
	}
	return next.copy(), nil
}

// trimLocked drops the oldest answered escalations once the list is longer than
// this data directory keeps; the caller holds the lock. An open request is never
// dropped: it is the one thing a person still has to see.
func (s *botEscalationStore) trimLocked() {
	over := len(s.state.Escalations) - maxEscalations
	if over <= 0 {
		return
	}
	kept := make([]botEscalation, 0, len(s.state.Escalations))
	for _, escalation := range s.state.Escalations {
		if over > 0 && !escalation.Pending() {
			over--
			continue
		}
		kept = append(kept, escalation)
	}
	s.state.Escalations = kept
}

// pending lists every escalation a person still has to answer, oldest first as
// they are stored. A daemon without an escalation store has none.
func (s *botEscalationStore) pending() []botEscalation {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]botEscalation, 0, len(s.state.Escalations))
	for _, escalation := range s.state.Escalations {
		if escalation.Pending() {
			out = append(out, escalation.copy())
		}
	}
	return out
}

// pendingCountLocked counts the escalations of one bot a person still has to
// answer; the caller holds the lock.
func (s *botEscalationStore) pendingCountLocked(botID string) int {
	pending := 0
	for _, escalation := range s.state.Escalations {
		if escalation.BotID == botID && escalation.Pending() {
			pending++
		}
	}
	return pending
}

// indexLocked finds one escalation; the caller holds the lock.
func (s *botEscalationStore) indexLocked(id string) int {
	for i, escalation := range s.state.Escalations {
		if escalation.ID == id {
			return i
		}
	}
	return -1
}

// persistLocked writes bot_escalations.json atomically; the caller holds the
// lock.
func (s *botEscalationStore) persistLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, botDirMode); err != nil {
		return fmt.Errorf("honeycombd: create the data directory of the escalations: %w", err)
	}
	state := s.state
	if state.Escalations == nil {
		state.Escalations = []botEscalation{}
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("honeycombd: encode escalations: %w", err)
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, botEscalationsFileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("honeycombd: write escalations: %w", err)
	}
	name := tmp.Name()
	discard := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if _, err := tmp.Write(raw); err != nil {
		discard()
		return fmt.Errorf("honeycombd: write escalations: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		discard()
		return fmt.Errorf("honeycombd: sync escalations: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("honeycombd: close escalations: %w", err)
	}
	_ = os.Chmod(name, botFileMode)
	if err := os.Rename(name, s.path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("honeycombd: replace escalations: %w", err)
	}
	return nil
}

// copy returns an escalation a caller may keep without touching what the store
// holds.
func (e botEscalation) copy() botEscalation {
	out := e
	if e.Options != nil {
		out.Options = append([]string(nil), e.Options...)
	}
	if e.Steps != nil {
		out.Steps = append([]string(nil), e.Steps...)
	}
	if e.DecidedAt != nil {
		stamp := *e.DecidedAt
		out.DecidedAt = &stamp
	}
	return out
}

// newEscalationID mints an identifier that carries no user input.
func newEscalationID() (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("honeycombd: mint an escalation id: %w", err)
	}
	return botEscalationIDPrefix + hex.EncodeToString(raw), nil
}

// botEscalationInput is what a caller hands the daemon to raise an escalation.
type botEscalationInput struct {
	SessionID string
	Title     string
	Question  string
	Context   string
	Options   []string
	Steps     []string
	ProjectID string
}

// raiseBotEscalation records one escalation of a bot, tells every connected
// shell that the bot now waits for a person and answers what was stored.
func (d *Daemon) raiseBotEscalation(bot client.BotInfo, in botEscalationInput) (botEscalation, error) {
	title, question := strings.TrimSpace(in.Title), strings.TrimSpace(in.Question)
	if title == "" {
		title = oneLineText(question)
	}
	escalation, err := d.botEscalations.Raise(botEscalation{
		BotEscalation: client.BotEscalation{
			BotID:     bot.ID,
			SessionID: strings.TrimSpace(in.SessionID),
			Title:     title,
			Question:  question,
			Context:   strings.TrimSpace(in.Context),
			Options:   trimmedEscalationOptions(in.Options),
		},
		DomainID:  strings.TrimSpace(bot.Domain),
		ProjectID: strings.TrimSpace(in.ProjectID),
		Steps:     trimmedEscalationOptions(in.Steps),
	})
	if err != nil {
		return botEscalation{}, err
	}
	d.publish(client.EventBotEscalationCreated, escalation.answer())
	d.publishBotUpdated(bot)
	return escalation, nil
}

// handleBotEscalate answers bot.escalate: a bot asks a person for a decision.
// The escalation is recorded as pending and the bot reports that it waits; no
// work item and no session is created here, because a bot proposes and a person
// decides.
func (d *Daemon) handleBotEscalate(_ context.Context, params json.RawMessage) (any, error) {
	var p client.BotEscalateParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	bot, err := d.botByID(strings.TrimSpace(p.BotID))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.Question) == "" {
		return nil, invalidParams("an escalation needs a title or a question")
	}
	sessionID := strings.TrimSpace(p.SessionID)
	if sessionID != "" && sessionID != botSessionID(bot.ID) {
		return nil, invalidParams("the session %q does not belong to bot %q", sessionID, bot.ID)
	}
	if sessionID == "" {
		if _, ok := d.sessions.Find(botSessionID(bot.ID)); ok {
			sessionID = botSessionID(bot.ID)
		}
	}
	escalation, err := d.raiseBotEscalation(bot, botEscalationInput{
		SessionID: sessionID,
		Title:     p.Title,
		Question:  p.Question,
		Context:   p.Context,
		Options:   p.Options,
		ProjectID: p.ProjectID,
	})
	if err != nil {
		// A refusal of the request stays an invalid-params answer, while a store
		// that could not be written or an identifier that could not be minted is
		// an internal failure: the caller did nothing wrong there.
		return nil, escalationStoreError(err)
	}
	return escalation.answer(), nil
}

// handleBotEscalationList answers bot.escalation.list with the newest escalation
// first.
func (d *Daemon) handleBotEscalationList(_ context.Context, params json.RawMessage) (any, error) {
	var p client.BotEscalationListParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	escalations := d.botEscalations.List(p)
	out := make([]botEscalationAnswer, 0, len(escalations))
	for _, escalation := range escalations {
		out = append(out, escalation.answer())
	}
	return out, nil
}

// handleBotEscalationDecide answers bot.escalation.decide: a person answers what
// a bot asked. A rejection closes the request. An approval closes the loop: the
// daemon creates the HiveWork plan of the target project and hands it to the
// lead of that project as a message of the bot, so the L2 agent is woken by the
// decision a person took. An approval whose plan or handoff could not be made
// leaves the escalation waiting, so answering again finishes the same job.
func (d *Daemon) handleBotEscalationDecide(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.BotEscalationDecideParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id, decision := strings.TrimSpace(p.EscalationID), strings.TrimSpace(p.Decision)
	if id == "" || decision == "" {
		return nil, invalidParams("escalationId and decision are required")
	}
	switch decision {
	case client.BotEscalationApprove, client.BotEscalationReject:
	default:
		return nil, invalidParams("the decision %q is not known; use %q or %q", decision, client.BotEscalationApprove, client.BotEscalationReject)
	}
	escalation, err := d.botEscalations.Get(id)
	if err != nil {
		return nil, escalationStoreError(err)
	}
	bot, err := d.botByID(escalation.BotID)
	if err != nil {
		return nil, err
	}
	if !escalation.Pending() {
		return d.answerDecidedEscalation(ctx, bot, escalation, decision)
	}
	decided, previous, err := d.botEscalations.decide(id, decision, strings.TrimSpace(p.Note))
	if err != nil {
		return nil, escalationStoreError(err)
	}
	if decision == client.BotEscalationApprove {
		planID, leadSessionID, err := d.closeEscalationLoop(ctx, bot, decided)
		if err != nil {
			if restoreErr := d.botEscalations.restore(previous); restoreErr != nil {
				return nil, internalError(errors.Join(err, restoreErr))
			}
			return nil, err
		}
		updated, recordErr := d.botEscalations.recordOutcome(id, planID, leadSessionID)
		if recordErr != nil {
			// The decision and the plan it made both stand; only their link could
			// not be written. The decision is announced with the plan and the
			// session it became, so a shell shows what happened, and answering
			// again finishes the link instead of meeting a decided request with a
			// refusal and no way to recover it.
			answer := decided.answer()
			answer.PlanID, answer.LeadSessionID = planID, leadSessionID
			d.publish(client.EventBotEscalationDecided, answer)
			d.publishBotUpdated(bot)
			return nil, internalError(recordErr)
		}
		decided = updated
	}
	d.publish(client.EventBotEscalationDecided, decided.answer())
	d.publishBotUpdated(bot)
	return decided.answer(), nil
}

// answerDecidedEscalation answers a decision on an escalation a person already
// answered. An approval whose plan and lead session were never written back -
// the outcome of a daemon that could not persist them - is finished here, so the
// link between the request a person approved and the plan it became is never
// lost for good. Every other decided request is refused exactly as before.
func (d *Daemon) answerDecidedEscalation(ctx context.Context, bot client.BotInfo, escalation botEscalation, decision string) (any, error) {
	missingOutcome := strings.TrimSpace(escalation.PlanID) == "" && strings.TrimSpace(escalation.LeadSessionID) == ""
	if decision != client.BotEscalationApprove || escalation.Decision != client.BotEscalationApprove || !missingOutcome {
		return nil, escalationStoreError(fmt.Errorf("%w: %s", errEscalationDecided, escalation.ID))
	}
	planID, leadSessionID, err := d.closeEscalationLoop(ctx, bot, escalation)
	if err != nil {
		return nil, err
	}
	decided, err := d.botEscalations.recordOutcome(escalation.ID, planID, leadSessionID)
	if err != nil {
		return nil, internalError(err)
	}
	d.publish(client.EventBotEscalationDecided, decided.answer())
	d.publishBotUpdated(bot)
	return decided.answer(), nil
}

// closeEscalationLoop turns an approved escalation into work: the HiveWork plan
// of the target project and the message of the bot that hands that plan to the
// lead of the project. It answers the id of the plan and of the session the lead
// is woken in.
func (d *Daemon) closeEscalationLoop(ctx context.Context, bot client.BotInfo, escalation botEscalation) (string, string, error) {
	projectID, err := d.escalationProject(ctx, bot, escalation)
	if err != nil {
		return "", "", err
	}
	work, err := d.escalationPlan(ctx, projectID, bot, escalation)
	if err != nil {
		return "", "", err
	}
	sessionID, err := d.handEscalationToLead(ctx, bot, escalation, projectID, work)
	if err != nil {
		return "", "", err
	}
	return work.WorkID, sessionID, nil
}

// escalationPlan creates the HiveWork plan of one approved escalation. The
// identifier of the plan is derived from the escalation, so an approval that is
// answered again finds the plan it already made instead of creating a second
// one.
func (d *Daemon) escalationPlan(ctx context.Context, projectID string, bot client.BotInfo, escalation botEscalation) (engine.Work, error) {
	hive, err := d.engine()
	if err != nil {
		return engine.Work{}, err
	}
	workID := botEscalationPlanPrefix + escalation.ID
	title := strings.TrimSpace(escalation.Title)
	if title == "" {
		title = oneLineText(escalation.Question)
	}
	work, err := hive.CreateWork(ctx, engine.CreateWorkInput{
		WorkID:      workID,
		ProjectID:   projectID,
		Kind:        escalationPlanKind,
		WorkType:    escalationPlanWorkType,
		Title:       title,
		Objective:   strings.TrimSpace(escalation.Question),
		ContextRefs: escalation.ContextRefs(),
		Acceptance:  escalation.Steps,
		Actor:       botActor(bot.ID),
	})
	if err != nil {
		// A plan this escalation already made is the answer, not a failure: the
		// same escalation never becomes two plans.
		if existing, getErr := hive.GetWork(ctx, workID); getErr == nil {
			return existing.Work, nil
		}
		return engine.Work{}, engineRefusalError(err)
	}
	d.publish(eventWorkChanged, map[string]string{"workId": work.WorkID, "projectId": work.ProjectID, "status": work.Status})
	d.askHexMap(work.ProjectID)
	return work, nil
}

// escalationPlanKind and escalationPlanWorkType are what an approved escalation
// becomes in HiveWork: a plan of the project, which the lead of that project
// turns into the tasks of its wave.
const (
	escalationPlanKind     = "plan"
	escalationPlanWorkType = "feature"
)

// ContextRefs names the escalation and the bot that raised it, so the plan keeps
// the thread back to the request a person approved.
func (e botEscalation) ContextRefs() []string {
	refs := []string{"escalation:" + e.ID}
	if strings.TrimSpace(e.SessionID) != "" {
		refs = append(refs, "session:"+e.SessionID)
	}
	return refs
}

// escalationProject resolves the project an approved escalation belongs to: the
// one the escalation names, the only project of the domain of its bot, or the
// only project of a daemon that holds one. An escalation whose project can not
// be named is refused instead of guessed at, so a plan never lands in a project
// nobody asked for.
func (d *Daemon) escalationProject(ctx context.Context, bot client.BotInfo, escalation botEscalation) (string, error) {
	hive, err := d.engine()
	if err != nil {
		return "", err
	}
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		return "", internalError(err)
	}
	if id := strings.TrimSpace(escalation.ProjectID); id != "" {
		if _, ok := findProject(projects, id); !ok {
			return "", invalidParams("the project %q of the escalation is not registered", id)
		}
		return id, nil
	}
	domain := strings.TrimSpace(escalation.DomainID)
	if domain == "" {
		domain = strings.TrimSpace(bot.Domain)
	}
	inDomain := make([]engine.Project, 0, len(projects))
	for _, project := range projects {
		if domain != "" && project.DomainID == domain {
			inDomain = append(inDomain, project)
		}
	}
	switch {
	case len(inDomain) == 1:
		return inDomain[0].ID, nil
	case domain == "" && len(projects) == 1:
		return projects[0].ID, nil
	}
	return "", invalidParams("the escalation names no target project; name one on bot.escalate or raise it through the bot tool of a project")
}

// handEscalationToLead hands an approved plan to the lead of its project: the
// session that leads the project is woken with a message of the bot that raised
// the escalation, and a project without a session gets one, so a plan never
// waits for an agent nobody opened. The message is stored in the transcript
// before it is delivered, so a shell that reads the conversation sees what woke
// the lead.
func (d *Daemon) handEscalationToLead(ctx context.Context, bot client.BotInfo, escalation botEscalation, projectID string, work engine.Work) (string, error) {
	session, err := d.leadSessionOf(ctx, projectID, work)
	if err != nil {
		return "", err
	}
	message, err := d.storeMessage(client.SessionSend{
		SessionID: session.ID,
		Role:      client.SessionRoleBot,
		Author:    bot.Name,
		Text:      escalationHandoffText(bot, escalation, work),
	})
	if err != nil {
		return "", internalError(err)
	}
	d.publish(eventSessionMessage, message)
	d.askHexMap(projectID)
	if d.genuiRouter == nil {
		return session.ID, nil
	}
	delivery, err := d.genuiRouter.DeliverAgentMessage(ctx, orchestrator.SessionMessage{
		SessionID: session.ID,
		ProjectID: projectID,
		Actor:     botActor(bot.ID),
		Text:      message.Text,
	})
	if err != nil {
		// The plan and the message of the transcript stand either way; a lead
		// that could not be woken now reads the handoff with its next message.
		d.logger.Warn("the plan of an approved escalation was not delivered to the lead", "session", session.ID, daemonlog.ErrorKey, err)
		return session.ID, nil
	}
	if delivery.State == orchestrator.DeliveryDenied {
		d.logger.Warn("the plan of an approved escalation was refused by the lead", "session", session.ID, "reason", delivery.Message)
	}
	return session.ID, nil
}

// leadSessionOf returns the session that leads one project: the oldest session
// of that project that no other session handed out. A project without one gets a
// session of its own, so the plan of an approved escalation always has a lead to
// wake.
func (d *Daemon) leadSessionOf(ctx context.Context, projectID string, work engine.Work) (client.Session, error) {
	for _, session := range d.sessions.List(projectID) {
		if session.IsBot() || session.ParentID != "" {
			continue
		}
		return session, nil
	}
	opening, err := d.prepareSession(ctx, client.SessionCreate{ProjectID: projectID, Title: work.Title})
	if err != nil {
		return client.Session{}, err
	}
	session, _, err := d.addSession(ctx, opening, nil)
	if err != nil {
		return client.Session{}, err
	}
	return session, nil
}

// escalationHandoffText is the message the lead of a project reads when an
// approved escalation becomes a plan of that project.
func escalationHandoffText(bot client.BotInfo, escalation botEscalation, work engine.Work) string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s asked for a plan and a person approved it.\n", bot.Name)
	fmt.Fprintf(&out, "Plan %s: %s\n", work.WorkID, work.Title)
	if question := strings.TrimSpace(escalation.Question); question != "" {
		fmt.Fprintf(&out, "Question: %s\n", question)
	}
	if context := strings.TrimSpace(escalation.Context); context != "" {
		fmt.Fprintf(&out, "Context:\n%s\n", context)
	}
	if note := strings.TrimSpace(escalation.Note); note != "" {
		fmt.Fprintf(&out, "The person answered: %s\n", note)
	}
	return strings.TrimRight(out.String(), "\n")
}

// rejectPendingForBot closes every pending escalation belonging to botID when
// the bot is deleted so orphaned pending requests never remain un-closable.
func (s *botEscalationStore) rejectPendingForBot(botID, note string) ([]botEscalation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stamp := s.now().UTC()
	previous := append([]botEscalation(nil), s.state.Escalations...)
	var closed []botEscalation
	for i := range s.state.Escalations {
		if s.state.Escalations[i].BotID != botID || !s.state.Escalations[i].Pending() {
			continue
		}
		next := s.state.Escalations[i].copy()
		next.Status = client.BotEscalationRejected
		next.Decision = client.BotEscalationReject
		next.Note = note
		next.DecidedAt = &stamp
		s.state.Escalations[i] = next
		closed = append(closed, next.copy())
	}
	if len(closed) == 0 {
		return nil, nil
	}
	s.trimLocked()
	if err := s.persistLocked(); err != nil {
		s.state.Escalations = previous
		return nil, err
	}
	return closed, nil
}

// validateEscalationText checks that a text field is valid UTF-8 within limit.
func validateEscalationText(field, value string) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: the %s of an escalation is not valid UTF-8", errEscalationInvalid, field)
	}
	if len(value) > maxEscalationTextBytes {
		return fmt.Errorf("%w: the %s of an escalation is longer than %d bytes", errEscalationInvalid, field, maxEscalationTextBytes)
	}
	return nil
}

// escalationStoreError turns a refusal of the escalation store into the answer of
// the control plane.
func escalationStoreError(err error) error {
	switch {
	case errors.Is(err, errEscalationNotFound):
		return notFound("%v", err)
	case errors.Is(err, errEscalationDecided), errors.Is(err, errEscalationBacklog):
		return refused(err)
	case errors.Is(err, errEscalationInvalid):
		return invalidParams("%v", err)
	}
	return internalError(err)
}

// engineRefusalError turns an error of the HiveWork engine into the answer of the
// control plane: a request the engine refused stays an invalid-params answer,
// while a failure inside the engine is an internal error and never a mistake the
// caller made. The engine reports its refusals as a structured error whose
// stable code leads the message; that code is what is read here, because the
// engine package does not export it.
func engineRefusalError(err error) error {
	for _, code := range []string{"INVALID_ARGUMENT", "NOT_FOUND", "VERSION_CONFLICT"} {
		if strings.HasPrefix(err.Error(), code+":") {
			return invalidParams("%v", err)
		}
	}
	return internalError(err)
}

// findProject reads one registered project out of a listing.
func findProject(projects []engine.Project, id string) (engine.Project, bool) {
	for _, project := range projects {
		if project.ID == id {
			return project, true
		}
	}
	return engine.Project{}, false
}

// trimmedEscalationOptions drops blank entries and surrounding space from a list
// a bot offered.
func trimmedEscalationOptions(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// oneLineText folds text into one line, for the title a person reads in a list.
func oneLineText(text string) string { return strings.Join(strings.Fields(text), " ") }
