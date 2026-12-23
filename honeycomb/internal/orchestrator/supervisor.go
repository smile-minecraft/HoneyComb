package orchestrator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	hive "github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// planKind is the HiveWork work kind of a plan draft. A bot may create nothing
// else: the supervision tree turns an approved plan into tasks itself.
const planKind = "plan"

// Alert severities.
const (
	// SeverityInfo marks a notice that needs no action.
	SeverityInfo = "info"
	// SeverityWarning marks a problem that a human should look at eventually.
	SeverityWarning = "warning"
	// SeverityCritical marks a problem that stops work and needs a decision.
	SeverityCritical = "critical"
)

// Event kinds the supervision tree publishes on its event sink.
const (
	// EventBotSessionAlert reports consecutive bot session failures.
	EventBotSessionAlert = "orchestrator.bot.session_alert"
	// EventEscalationCreated reports a new escalate_to_project card.
	EventEscalationCreated = "orchestrator.escalation.created"
	// EventEscalationApproved reports an approved card.
	EventEscalationApproved = "orchestrator.escalation.approved"
	// EventEscalationRevision reports a card sent back for a rewrite.
	EventEscalationRevision = "orchestrator.escalation.revision_requested"
	// EventEscalationCancelled reports a withdrawn card.
	EventEscalationCancelled = "orchestrator.escalation.cancelled"
	// EventChannelMessage reports one bot-to-lead channel message.
	EventChannelMessage = "orchestrator.channel.message"
	// EventLeadEscalated reports a work item a lead handed to a human and a bot.
	EventLeadEscalated = "orchestrator.lead.escalated"
	// EventReviewRejected reports a recorded rejection verdict.
	EventReviewRejected = "orchestrator.review.rejected"
	// EventReviewerRefused reports a review refused for sharing the author model
	// or instance.
	EventReviewerRefused = "orchestrator.review.heterogeneity_refused"
	// EventRunFailed reports an L3 run that failed or never started.
	EventRunFailed = "orchestrator.run.failed"
	// EventDispatchFailed reports a dispatch poll that failed.
	EventDispatchFailed = "orchestrator.lead.dispatch_failed"
	// EventQuotaExceeded reports a run canceled by a quota bucket.
	EventQuotaExceeded = "orchestrator.quota.exceeded"
	// EventKillSwitchEngaged reports the engaged workspace switch.
	EventKillSwitchEngaged = "orchestrator.killswitch.engaged"
	// EventKillSwitchReset reports the re-armed workspace switch.
	EventKillSwitchReset = "orchestrator.killswitch.reset"
)

// alertKinds are the event kinds that describe an alert, so KillSwitch audit
// events are published without inventing an alert for them.
var alertKinds = map[string]bool{
	EventBotSessionAlert:   true,
	EventLeadEscalated:     true,
	EventReviewerRefused:   true,
	EventRunFailed:         true,
	EventDispatchFailed:    true,
	EventQuotaExceeded:     true,
	EventKillSwitchEngaged: true,
	EventKillSwitchReset:   true,
}

// Alert is one supervision notification.
//
// An alert is published on the event sink for the human, recorded so a caller can
// read it back without a subscription, and mirrored into the bot that owns the
// domain so the bot tier sees the same escalation.
type Alert struct {
	// Seq is the alert sequence number of the supervisor.
	Seq int64 `json:"seq"`
	// Kind is one of the Event constants.
	Kind string `json:"kind"`
	// Severity is SeverityInfo, SeverityWarning or SeverityCritical.
	Severity string `json:"severity"`
	// DomainID, ProjectID, WorkID, CardID and PlanID route the alert back to the
	// entity it is about.
	DomainID  string `json:"domainId,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	WorkID    string `json:"workId,omitempty"`
	CardID    string `json:"cardId,omitempty"`
	PlanID    string `json:"planId,omitempty"`
	// Actor is the bot, run or operator the alert is attributed to.
	Actor string `json:"actor,omitempty"`
	// Message is the human readable body.
	Message string `json:"message"`
	// Detail carries the structured facts of the alert.
	Detail map[string]any `json:"detail,omitempty"`
	// At is the alert timestamp.
	At time.Time `json:"at"`
}

// Config configures one supervision tree. Every field has a documented default
// except Work, which is mandatory.
type Config struct {
	// Work is the HiveWork store the tree drives. Required.
	Work WorkStore
	// Events receives every alert, escalation event and audit record. A nil sink
	// selects a no-op sink, so the tree is usable without an observer.
	Events protocol.EventSink
	// Launcher starts L3 runs. A tree without a launcher can still escalate and
	// report, but every dispatch fails.
	Launcher SubagentLauncher
	// Hosts builds the ACP session hosts of the L1 bots. Required when Bots is not
	// empty.
	Hosts SessionHostFactory
	// Now reports the current time. Nil selects time.Now.
	Now func() time.Time

	// Bots are the persistent L1 domain bots the tree starts.
	Bots []BotConfig
	// DefaultProjectID is the project a bot escalates to when the request names
	// none.
	DefaultProjectID string
	// WorktreeRoot is the directory the lead derives a task worktree below.
	WorktreeRoot string

	// MaxSessionFailures is the consecutive bot session failure count above which
	// a system alert is raised. Zero selects DefaultMaxSessionFailures.
	MaxSessionFailures int
	// MaxReviewRejects is the consecutive rejection count at which a lead pauses a
	// work item and escalates it. Zero selects DefaultMaxReviewRejects.
	MaxReviewRejects int
	// IdleTimeout is how long a lead stays awake without work. Zero selects
	// DefaultIdleTimeout.
	IdleTimeout time.Duration
	// MaxParallelRuns bounds the L3 runs one lead dispatches at once. Zero selects
	// DefaultMaxParallelRuns.
	MaxParallelRuns int
	// MailboxCapacity is the actor mailbox buffer. Zero selects
	// DefaultMailboxCapacity.
	MailboxCapacity int
	// QuotaPollInterval is how often an in-flight run is measured against its
	// bucket. Zero selects DefaultQuotaPollInterval.
	QuotaPollInterval time.Duration

	// WorkerModels is the model pool workers run on. Empty selects
	// DefaultWorkerModel.
	WorkerModels []string
	// ReviewerModels is the model pool reviewers run on. Empty selects
	// DefaultReviewerModel.
	ReviewerModels []string
	// TaskBudget bounds one L3 run.
	TaskBudget RunBudget
	// TaskQuota, ProjectQuota and WorkspaceQuota bound a task, a project and the
	// whole workspace. A zero value dimension is unlimited.
	TaskQuota      QuotaLimits
	ProjectQuota   QuotaLimits
	WorkspaceQuota QuotaLimits

	// Actor is the name the tree signs its records with. Empty selects
	// "honeycomb".
	Actor string
}

// normalized applies the documented defaults and rejects an unusable config.
func (c Config) normalized() (Config, error) {
	out := c
	if out.Work == nil {
		return Config{}, fmt.Errorf("%w: a work store is required", ErrInvalidConfig)
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.MaxSessionFailures <= 0 {
		out.MaxSessionFailures = DefaultMaxSessionFailures
	}
	if out.MaxReviewRejects <= 0 {
		out.MaxReviewRejects = DefaultMaxReviewRejects
	}
	if out.IdleTimeout <= 0 {
		out.IdleTimeout = DefaultIdleTimeout
	}
	if out.MaxParallelRuns <= 0 {
		out.MaxParallelRuns = DefaultMaxParallelRuns
	}
	if out.MailboxCapacity <= 0 {
		out.MailboxCapacity = DefaultMailboxCapacity
	}
	if out.QuotaPollInterval <= 0 {
		out.QuotaPollInterval = DefaultQuotaPollInterval
	}
	if len(out.WorkerModels) == 0 {
		out.WorkerModels = []string{DefaultWorkerModel}
	} else {
		out.WorkerModels = append([]string(nil), out.WorkerModels...)
	}
	if len(out.ReviewerModels) == 0 {
		out.ReviewerModels = []string{DefaultReviewerModel}
	} else {
		out.ReviewerModels = append([]string(nil), out.ReviewerModels...)
	}
	if out.Actor == "" {
		out.Actor = "honeycomb"
	}
	if len(out.Bots) > 0 && out.Hosts == nil {
		return Config{}, fmt.Errorf("%w: an L1 bot needs a session host factory", ErrInvalidConfig)
	}
	bots := make([]BotConfig, 0, len(out.Bots))
	seen := make(map[string]bool, len(out.Bots))
	for _, bot := range out.Bots {
		normalizedBot, err := bot.normalized()
		if err != nil {
			return Config{}, err
		}
		if seen[normalizedBot.DomainID] {
			return Config{}, fmt.Errorf("%w: bot domain %q is configured twice", ErrInvalidConfig, normalizedBot.DomainID)
		}
		seen[normalizedBot.DomainID] = true
		bots = append(bots, normalizedBot)
	}
	out.Bots = bots
	return out, nil
}

// Supervisor owns the whole supervision tree: it starts the L1 bots, creates the
// L2 leads on demand, starts the L3 actors of those leads, records the escalation
// cards and holds the workspace kill switch and the quota buckets.
type Supervisor struct {
	cfg   Config
	now   func() time.Time
	hosts SessionHostFactory
	kill  *KillSwitch
	// mailboxes holds the mailbox of every ACP session the bots of the tree
	// opened. It outlives one session on purpose: the router mounts it once and
	// never learns when a bot opens or drops a session.
	mailboxes *ACPMailboxRegistry

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	runSeq   atomic.Int64
	eventSeq atomic.Int64

	mu sync.Mutex
	// cardPrefix is the per-boot component of every card id this tree mints.
	// Card ids are only meaningful inside one lifetime: an approval id stored in
	// a GenUI artifact must never match a card of a later boot, so a running
	// counter alone is not enough to name a card.
	cardPrefix string
	closed     bool
	// joined closes once every actor and mailbox worker the tree started has
	// returned. Close keys on it so a second call waits for the same shutdown
	// instead of reporting a stop that has not happened yet.
	joined        chan struct{}
	bots          map[string]*Bot
	leads         map[string]*Lead
	cards         map[string]*EscalationCard
	cardOrder     []string
	alerts        []Alert
	lastEmitError string
	workspace     *QuotaBucket
	projects      map[string]*QuotaBucket
}

// NewSupervisor validates cfg, starts every configured L1 bot and returns the
// tree. The supervisor context is derived from ctx, so cancelling ctx - or
// calling Close - stops every actor the tree started.
func NewSupervisor(ctx context.Context, cfg Config) (*Supervisor, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	supCtx, cancel := context.WithCancel(ctx)
	s := &Supervisor{
		cfg:        normalized,
		now:        normalized.Now,
		hosts:      normalized.Hosts,
		kill:       NewKillSwitch(normalized.Now),
		mailboxes:  NewACPMailboxRegistry(),
		ctx:        supCtx,
		cancel:     cancel,
		cardPrefix: newCardPrefix(),
		bots:       make(map[string]*Bot),
		leads:      make(map[string]*Lead),
		cards:      make(map[string]*EscalationCard),
		projects:   make(map[string]*QuotaBucket),
		workspace:  NewQuotaBucket("workspace", QuotaScopeWorkspace, normalized.WorkspaceQuota, normalized.Now),
	}
	s.kill.SetObserver(s.onKillSwitch)

	for _, botCfg := range normalized.Bots {
		actor := newBot(s, botCfg)
		s.bots[botCfg.DomainID] = &Bot{domainID: botCfg.DomainID, mb: actor.mb, sup: s}
		s.wg.Add(1)
		go actor.run(supCtx)
	}
	return s, nil
}

// Close stops every actor of the tree and waits for them to return. It is
// idempotent: a second call waits for the same shutdown and reports nil once the
// actors are gone. When ctx expires before the actors finished, Close reports the
// error of ctx and the join it started keeps running, so a later call still
// waits for the tree instead of claiming it stopped.
func (s *Supervisor) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		joined := s.joined
		s.mu.Unlock()
		return waitJoined(joined, ctx)
	}
	s.closed = true
	joined := make(chan struct{})
	s.joined = joined
	s.mu.Unlock()

	s.cancel()
	go func() {
		defer close(joined)
		s.wg.Wait()
		// Every bot detached the mailbox of its session before it stopped, so
		// only the mailbox workers can still be running: joining them here keeps
		// Close from returning while a turn is running on a provider host.
		if s.mailboxes != nil {
			s.mailboxes.waitAll()
		}
	}()
	return waitJoined(joined, ctx)
}

// waitJoined reports nil once every actor of the tree returned and the error of
// ctx when it ends before that.
func waitJoined(joined <-chan struct{}, ctx context.Context) error {
	select {
	case <-joined:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("orchestrator: close did not join every actor: %w", ctx.Err())
	}
}

// closedErr reports whether the tree is closed.
func (s *Supervisor) closedErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return nil
}

// KillSwitch reports the workspace emergency switch.
func (s *Supervisor) KillSwitch() *KillSwitch { return s.kill }

// Mailboxes reports the registry that holds the mailbox of every live ACP
// session of the tree. The host mounts it on the session action router, which
// hands a session message to the mailbox of the session it names.
func (s *Supervisor) Mailboxes() *ACPMailboxRegistry { return s.mailboxes }

// Bot reports the handle of one L1 bot.
func (s *Supervisor) Bot(domainID string) (*Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	handle, ok := s.bots[domainID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownBot, domainID)
	}
	return handle, nil
}

// Bots reports the domain ids of the started bots in configuration order.
func (s *Supervisor) Bots() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.cfg.Bots))
	for _, botCfg := range s.cfg.Bots {
		if _, ok := s.bots[botCfg.DomainID]; ok {
			out = append(out, botCfg.DomainID)
		}
	}
	return out
}

// ProjectLead reports the L2 lead of a project, starting it on demand. A lead is
// not created before the first message needs it, so an idle project costs no
// goroutine.
func (s *Supervisor) ProjectLead(projectID, domainID string) (*Lead, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if handle, ok := s.leads[projectID]; ok {
		return handle, nil
	}
	actor := newLead(s, projectID, domainID)
	handle := &Lead{projectID: projectID, mb: actor.mb, sup: s}
	s.leads[projectID] = handle
	s.wg.Add(1)
	go actor.run(s.ctx)
	return handle, nil
}

// Alerts reports every alert the tree recorded, in publication order.
func (s *Supervisor) Alerts() []Alert {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Alert(nil), s.alerts...)
}

// AlertsByKind reports the recorded alerts of one kind.
func (s *Supervisor) AlertsByKind(kind string) []Alert {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Alert, 0, len(s.alerts))
	for _, alert := range s.alerts {
		if alert.Kind == kind {
			out = append(out, alert)
		}
	}
	return out
}

// WorkspaceQuota reports the quota bucket of the whole workspace.
func (s *Supervisor) WorkspaceQuota() *QuotaBucket { return s.workspace }

// ProjectQuota reports the quota bucket of one project, creating it on first use.
func (s *Supervisor) ProjectQuota(projectID string) *QuotaBucket {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projectQuotaLocked(projectID)
}

// projectQuotaLocked reports the project bucket. It must be called with the
// supervisor lock held.
func (s *Supervisor) projectQuotaLocked(projectID string) *QuotaBucket {
	bucket, ok := s.projects[projectID]
	if !ok {
		bucket = NewQuotaBucket("project:"+projectID, QuotaScopeProject, s.cfg.ProjectQuota, s.now)
		s.projects[projectID] = bucket
	}
	return bucket
}

// Escalations reports every escalation card in creation order.
func (s *Supervisor) Escalations() []EscalationCard {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]EscalationCard, 0, len(s.cardOrder))
	for _, cardID := range s.cardOrder {
		out = append(out, s.cards[cardID].clone())
	}
	return out
}

// Escalation reports one escalation card.
func (s *Supervisor) Escalation(cardID string) (EscalationCard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, ok := s.cards[cardID]
	if !ok {
		return EscalationCard{}, fmt.Errorf("%w: %s", ErrUnknownEscalation, cardID)
	}
	return card.clone(), nil
}

// escalatePlan drafts a HiveWork plan for one bot and records the card the human
// decides on. The bot can only draft a plan: the work item carries an objective
// and draft acceptance criteria, and it is created in the open state of HiveWork.
func (s *Supervisor) escalatePlan(ctx context.Context, bot *bot, in EscalatePlanInput) (EscalationCard, error) {
	if err := s.closedErr(); err != nil {
		return EscalationCard{}, err
	}
	title := firstNonEmpty(in.Title, in.Objective)
	objective := firstNonEmpty(in.Objective, in.Title)
	if title == "" {
		return EscalationCard{}, fmt.Errorf("%w: an escalation needs a title or an objective", ErrInvalidConfig)
	}
	target := firstNonEmpty(in.TargetProjectID, s.cfg.DefaultProjectID)
	if target == "" {
		return EscalationCard{}, fmt.Errorf("%w: an escalation needs a target project", ErrInvalidConfig)
	}

	s.mu.Lock()
	revisionOf := in.RevisionOf
	if revisionOf != "" {
		previous, ok := s.cards[revisionOf]
		if !ok {
			s.mu.Unlock()
			return EscalationCard{}, fmt.Errorf("%w: %s", ErrUnknownEscalation, revisionOf)
		}
		if previous.Status != EscalationRevisionRequested {
			current := previous.Status
			s.mu.Unlock()
			return EscalationCard{}, transitionError(current, EscalationPending)
		}
	}
	s.mu.Unlock()

	requestedBy := firstNonEmpty(in.RequestedBy, bot.cfg.Name)
	plan, err := s.cfg.Work.CreateWork(ctx, hive.CreateWorkInput{
		ProjectID:   target,
		Kind:        planKind,
		Title:       title,
		Objective:   objective,
		NonGoals:    append([]string(nil), in.NonGoals...),
		ContextRefs: append([]string(nil), in.ContextRefs...),
		Acceptance:  append([]string(nil), in.DraftAcceptance...),
		Actor:       requestedBy,
	})
	if err != nil {
		return EscalationCard{}, fmt.Errorf("orchestrator: draft plan: %w", err)
	}

	now := s.now()
	card := &EscalationCard{
		Status:          EscalationPending,
		DomainID:        bot.cfg.DomainID,
		BotName:         bot.cfg.Name,
		Avatar:          bot.cfg.Avatar,
		TargetProjectID: target,
		Title:           title,
		Objective:       objective,
		DraftAcceptance: append([]string(nil), in.DraftAcceptance...),
		NonGoals:        append([]string(nil), in.NonGoals...),
		PlanID:          plan.WorkID,
		RevisionOf:      revisionOf,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	s.mu.Lock()
	card.CardID = fmt.Sprintf("card-%s-%d", s.cardPrefix, len(s.cardOrder)+1)
	s.cards[card.CardID] = card
	s.cardOrder = append(s.cardOrder, card.CardID)
	snapshot := card.clone()
	s.mu.Unlock()

	s.emit(ctx, EventEscalationCreated, eventFields{
		DomainID:  snapshot.DomainID,
		ProjectID: snapshot.TargetProjectID,
		Actor:     requestedBy,
	}, map[string]any{
		"cardId":      snapshot.CardID,
		"planId":      snapshot.PlanID,
		"status":      string(snapshot.Status),
		"title":       snapshot.Title,
		"objective":   snapshot.Objective,
		"revisionOf":  snapshot.RevisionOf,
		"target":      snapshot.TargetProjectID,
		"requestedBy": requestedBy,
	})
	return snapshot, nil
}

// ApproveEscalation promotes a pending card, posts the approval on the
// bot-to-lead channel as the named bot and wakes the project lead so it can
// split the plan into tasks and dispatch them.
//
// Approving a card twice, or approving a card that was already revised or
// canceled, fails with ErrInvalidTransition: a plan is dispatched exactly once.
func (s *Supervisor) ApproveEscalation(ctx context.Context, cardID string, approval Approval) (EscalationCard, error) {
	if err := s.closedErr(); err != nil {
		return EscalationCard{}, err
	}
	if err := s.kill.Err(); err != nil {
		return s.escalationSnapshot(cardID), err
	}
	now := s.now()
	actor := firstNonEmpty(approval.Actor, s.cfg.Actor)

	s.mu.Lock()
	card, ok := s.cards[cardID]
	if !ok {
		s.mu.Unlock()
		return EscalationCard{}, fmt.Errorf("%w: %s", ErrUnknownEscalation, cardID)
	}
	if err := card.transition(EscalationApproved, now); err != nil {
		snapshot := card.clone()
		s.mu.Unlock()
		return snapshot, err
	}
	approvedAt := now
	card.ApprovedAt = &approvedAt
	card.ApprovedBy = actor
	card.ApprovalText = firstNonEmpty(approval.Text, fmt.Sprintf("Approved plan %s: %s", card.PlanID, card.Objective))
	snapshot := card.clone()
	s.mu.Unlock()

	message := BotMessage{
		BotName: snapshot.BotName,
		Avatar:  snapshot.Avatar,
		Badge:   BadgeApp,
		ReplyContext: ReplyContext{
			CardID:    snapshot.CardID,
			PlanID:    snapshot.PlanID,
			DomainID:  snapshot.DomainID,
			ProjectID: snapshot.TargetProjectID,
			Actor:     actor,
		},
		PlanID: snapshot.PlanID,
		Text:   snapshot.ApprovalText,
		SentAt: now,
	}
	status, deliverErr := s.postBotMessage(ctx, snapshot.TargetProjectID, message)

	s.emit(ctx, EventEscalationApproved, eventFields{
		DomainID:  snapshot.DomainID,
		ProjectID: snapshot.TargetProjectID,
		Actor:     actor,
	}, map[string]any{
		"cardId":     snapshot.CardID,
		"planId":     snapshot.PlanID,
		"approvedBy": actor,
		"message":    snapshot.ApprovalText,
		"dispatched": status.Dispatched,
		"activeRuns": status.ActiveRuns,
	})
	if deliverErr != nil {
		return snapshot, deliverErr
	}
	return snapshot, nil
}

// cardPrefixFallbackSeq keeps fallback card prefixes distinct when the entropy
// source fails.
var cardPrefixFallbackSeq atomic.Int64

// newCardPrefix draws the per-boot component of the card ids of one supervision
// tree. It is drawn from crypto/rand so two trees - in the same process or after
// a restart - cannot mint the same id for different cards, which is what keeps a
// stale approvalId in an artifact from naming a card it never described. A
// failing entropy source falls back to the clock plus a counter, so the tree
// still opens instead of refusing every escalation.
func newCardPrefix() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("%x%04x", uint64(time.Now().UnixNano())&0xffffffff, cardPrefixFallbackSeq.Add(1)&0xffff)
}

// escalationSnapshot reports a card without failing when it does not exist.
func (s *Supervisor) escalationSnapshot(cardID string) EscalationCard {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, ok := s.cards[cardID]
	if !ok {
		return EscalationCard{}
	}
	return card.clone()
}

// RequestRevision sends a pending card back to the bot for a rewritten draft. The
// bot answers by escalating again and naming the card it replaces.
func (s *Supervisor) RequestRevision(ctx context.Context, cardID string, request RevisionRequest) (EscalationCard, error) {
	if err := s.closedErr(); err != nil {
		return EscalationCard{}, err
	}
	now := s.now()
	actor := firstNonEmpty(request.Actor, s.cfg.Actor)

	s.mu.Lock()
	card, ok := s.cards[cardID]
	if !ok {
		s.mu.Unlock()
		return EscalationCard{}, fmt.Errorf("%w: %s", ErrUnknownEscalation, cardID)
	}
	if err := card.transition(EscalationRevisionRequested, now); err != nil {
		snapshot := card.clone()
		s.mu.Unlock()
		return snapshot, err
	}
	card.RevisionNote = request.Note
	card.RevisionRequestedBy = actor
	snapshot := card.clone()
	s.mu.Unlock()

	s.emit(ctx, EventEscalationRevision, eventFields{
		DomainID:  snapshot.DomainID,
		ProjectID: snapshot.TargetProjectID,
		Actor:     actor,
	}, map[string]any{
		"cardId": snapshot.CardID,
		"planId": snapshot.PlanID,
		"note":   snapshot.RevisionNote,
		"actor":  actor,
		"status": string(snapshot.Status),
	})
	return snapshot, nil
}

// CancelEscalation withdraws a pending card. A card that was already approved or
// canceled cannot be withdrawn again, so a plan cannot be dispatched and then
// silently cancelled in the same breath.
func (s *Supervisor) CancelEscalation(ctx context.Context, cardID string, cancellation Cancellation) (EscalationCard, error) {
	if err := s.closedErr(); err != nil {
		return EscalationCard{}, err
	}
	now := s.now()
	actor := firstNonEmpty(cancellation.Actor, s.cfg.Actor)

	s.mu.Lock()
	card, ok := s.cards[cardID]
	if !ok {
		s.mu.Unlock()
		return EscalationCard{}, fmt.Errorf("%w: %s", ErrUnknownEscalation, cardID)
	}
	if err := card.transition(EscalationCancelled, now); err != nil {
		snapshot := card.clone()
		s.mu.Unlock()
		return snapshot, err
	}
	card.CancelReason = cancellation.Reason
	card.CancelledBy = actor
	snapshot := card.clone()
	s.mu.Unlock()

	s.emit(ctx, EventEscalationCancelled, eventFields{
		DomainID:  snapshot.DomainID,
		ProjectID: snapshot.TargetProjectID,
		Actor:     actor,
	}, map[string]any{
		"cardId": snapshot.CardID,
		"planId": snapshot.PlanID,
		"reason": snapshot.CancelReason,
		"actor":  actor,
		"status": string(snapshot.Status),
	})
	return snapshot, nil
}

// PostBotMessage posts one message on the bot-to-lead channel of a project and
// wakes the project lead, which polls the ready work of the project. It is the
// primitive the approval path uses, and the call a bot uses to speak to a lead
// outside an escalation.
func (s *Supervisor) PostBotMessage(ctx context.Context, projectID string, msg BotMessage) (LeadStatus, error) {
	if err := s.closedErr(); err != nil {
		return LeadStatus{}, err
	}
	return s.postBotMessage(ctx, projectID, msg)
}

// postBotMessage creates the lead on demand, hands it the message and reports the
// status the lead answered with.
func (s *Supervisor) postBotMessage(ctx context.Context, projectID string, msg BotMessage) (LeadStatus, error) {
	lead, err := s.ProjectLead(projectID, msg.ReplyContext.DomainID)
	if err != nil {
		return LeadStatus{}, err
	}
	s.emit(ctx, EventChannelMessage, eventFields{
		DomainID:  msg.ReplyContext.DomainID,
		ProjectID: projectID,
		SessionID: msg.ReplyContext.CardID,
		Actor:     msg.ReplyContext.Actor,
	}, map[string]any{
		"botName":  msg.BotName,
		"badge":    msg.Badge,
		"planId":   msg.PlanID,
		"text":     msg.Text,
		"cardId":   msg.ReplyContext.CardID,
		"domainId": msg.ReplyContext.DomainID,
	})
	return lead.Wake(ctx, msg)
}

// startSubagent creates one L3 actor, admits it to the kill switch and starts it
// on its own goroutine. The actor reports its terminal outcome through report and
// the supervisor wait group joins it, so no goroutine outlives Close.
func (s *Supervisor) startSubagent(ctx context.Context, spec SubagentSpec, report func(subagentOutcome)) error {
	if err := s.closedErr(); err != nil {
		return err
	}
	normalized, err := spec.normalized(s.runSeq.Add(1))
	if err != nil {
		return err
	}
	actor := &subagent{sup: s, spec: normalized, buckets: s.bucketsFor(normalized)}
	runCtx, cancel := context.WithCancel(ctx)
	const activityID = "subagent:"
	id := activityID + normalized.RunID
	if err := s.kill.Register(id, cancel); err != nil {
		cancel()
		return err
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			cancel()
			s.kill.Release(id)
		}()
		result := actor.execute(runCtx)
		if report != nil {
			report(subagentOutcome{workID: normalized.WorkID, role: normalized.Role, result: result})
		}
	}()
	return nil
}

// bucketsFor reports the quota buckets one run belongs to: its own task bucket,
// the bucket of its project and the bucket of the whole workspace.
func (s *Supervisor) bucketsFor(spec SubagentSpec) []*QuotaBucket {
	task := NewQuotaBucket("task:"+spec.RunID, QuotaScopeTask, s.cfg.TaskQuota, s.now)
	return []*QuotaBucket{task, s.ProjectQuota(spec.ProjectID), s.workspace}
}

// workerModel reports the model of one worker attempt. The attempt index walks
// the configured pool, so a retry may land on another model.
func (s *Supervisor) workerModel(attempt int) string {
	models := s.cfg.WorkerModels
	if len(models) == 0 {
		return DefaultWorkerModel
	}
	index := attempt - 1
	if index < 0 {
		index = 0
	}
	return models[index%len(models)]
}

// nextRunID builds a run identifier that is unique within the tree.
func (s *Supervisor) nextRunID(kind, workID string, attempt int) string {
	return fmt.Sprintf("%s-%s-%d-%d", kind, workID, attempt, s.runSeq.Add(1))
}

// heterogeneousReviewer builds the reviewer spec of one finished worker run.
//
// A reviewer must execute on a different model than the author and in a different
// instance, so a model can never approve its own change. When the reviewer pool
// holds no model that differs from the author model the review is refused instead
// of silently running on the author model.
func (s *Supervisor) heterogeneousReviewer(projectID string, task *taskState, worker SubagentResult) (SubagentSpec, error) {
	workerModel := normalizeIdentity(worker.Model)
	for _, rawCandidate := range s.cfg.ReviewerModels {
		candidate := strings.TrimSpace(rawCandidate)
		if candidate == "" || normalizeIdentity(candidate) == workerModel {
			continue
		}
		instance := fmt.Sprintf("%s@%s#review-%d", candidate, task.workID, task.attempt)
		if normalizeIdentity(instance) == normalizeIdentity(worker.Instance) {
			continue
		}
		spec := SubagentSpec{
			RunID:        s.nextRunID("reviewer", task.workID, task.attempt),
			ProjectID:    projectID,
			WorkID:       task.workID,
			Role:         protocol.RoleReviewer,
			Model:        candidate,
			Instance:     instance,
			Prompt:       reviewerPrompt(task, worker, instance),
			WorktreePath: task.worktreePath,
			BranchName:   task.branchName,
			ScopePaths:   task.scopePaths,
			Budget:       s.cfg.TaskBudget,
		}
		if err := requireHeterogeneous(worker, spec); err != nil {
			continue
		}
		return spec, nil
	}
	return SubagentSpec{}, fmt.Errorf("%w: no reviewer model differs from the worker model %q", ErrSameModelReviewer, worker.Model)
}

// normalizeIdentity trims whitespace and lowercases model/instance identifiers
// so whitespace padding or casing cannot bypass heterogeneity checks.
func normalizeIdentity(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// requireHeterogeneous refuses a reviewer that would run on the author model or
// in the author instance.
func requireHeterogeneous(worker SubagentResult, reviewer SubagentSpec) error {
	reviewerModel := normalizeIdentity(reviewer.Model)
	workerModel := normalizeIdentity(worker.Model)
	if reviewerModel == "" || reviewerModel == workerModel {
		return fmt.Errorf("%w: reviewer model %q equals the author model %q", ErrSameModelReviewer, reviewer.Model, worker.Model)
	}
	reviewerInst := normalizeIdentity(reviewer.Instance)
	workerInst := normalizeIdentity(worker.Instance)
	if reviewerInst != "" && reviewerInst == workerInst {
		return fmt.Errorf("%w: reviewer instance %q equals the author instance", ErrSameModelReviewer, reviewer.Instance)
	}
	return nil
}

// reviewerPrompt renders the review statement of one finished worker run. The
// reviewer is told to read only, so the review cannot change the change it
// reviews.
func reviewerPrompt(task *taskState, worker SubagentResult, instance string) string {
	return fmt.Sprintf(`## Review %s: %s

Author model: %s
Author instance: %s
Reviewer instance: %s

The change under review lives in %s.

### Author summary
%s

### Constraints
- This review is read-only: do not modify the worktree.
- Verify the change against the acceptance criteria of the work item.
- Submit a verdict of approve or reject with your findings.
`,
		task.workID, task.title, worker.Model, worker.Instance, instance, task.worktreePath, firstNonEmpty(worker.FinalMessage, "(no summary)"))
}

// actorName reports the name the tree signs its records with.
func (s *Supervisor) actorName() string { return s.cfg.Actor }

// onKillSwitch publishes one kill switch audit event, so flipping the workspace
// switch is visible to every observer of the event sink.
func (s *Supervisor) onKillSwitch(event KillSwitchEvent) {
	kind := EventKillSwitchEngaged
	if event.Kind == KillSwitchReset {
		kind = EventKillSwitchReset
	}
	s.emit(context.Background(), kind, eventFields{Actor: event.Actor}, map[string]any{
		"kind":     event.Kind,
		"actor":    event.Actor,
		"reason":   event.Reason,
		"canceled": event.Canceled,
		"at":       event.At,
	})
}

// alertQuota publishes one alert for a run that a quota bucket canceled.
func (s *Supervisor) alertQuota(ctx context.Context, bucket *QuotaBucket, dimension QuotaDimension, spec SubagentSpec) {
	usage := bucket.Usage()
	limits := bucket.Limits()
	s.alert(ctx, Alert{
		Kind:      EventQuotaExceeded,
		Severity:  SeverityCritical,
		ProjectID: spec.ProjectID,
		WorkID:    spec.WorkID,
		Actor:     spec.Instance,
		Message: fmt.Sprintf("%s bucket %s passed its %s limit; run %s was canceled and worktree %s was kept",
			bucket.Scope(), bucket.Name(), dimension, spec.RunID, spec.WorktreePath),
		Detail: map[string]any{
			"bucket":    bucket.Name(),
			"scope":     string(bucket.Scope()),
			"dimension": string(dimension),
			"usage": map[string]any{
				"tokens":     usage.Tokens,
				"costUsd":    usage.CostUSD,
				"durationMs": usage.Duration.Milliseconds(),
			},
			"limits": map[string]any{
				"tokens":     limits.MaxTokens,
				"costUsd":    limits.MaxCostUSD,
				"durationMs": limits.MaxDuration.Milliseconds(),
			},
			"runId":        spec.RunID,
			"workId":       spec.WorkID,
			"role":         roleLabel(spec.Role),
			"worktreePath": spec.WorktreePath,
		},
	})
}

// alert records one alert, publishes it on the event sink for the human and
// mirrors it into the bot that owns the domain. It reports the recorded alert.
func (s *Supervisor) alert(ctx context.Context, alert Alert) Alert {
	if alert.At.IsZero() {
		alert.At = s.now()
	}
	if alert.Severity == "" {
		alert.Severity = SeverityWarning
	}
	s.mu.Lock()
	alert.Seq = int64(len(s.alerts) + 1)
	s.alerts = append(s.alerts, alert)
	s.mu.Unlock()

	s.emit(ctx, alert.Kind, eventFields{
		DomainID:  alert.DomainID,
		ProjectID: alert.ProjectID,
		WorkID:    alert.WorkID,
		Actor:     alert.Actor,
	}, alertPayload(alert))
	if alertKinds[alert.Kind] && alert.DomainID != "" {
		s.notifyBot(ctx, alert)
	}
	return alert
}

// alertPayload renders the event body of one alert.
func alertPayload(alert Alert) map[string]any {
	payload := map[string]any{
		"seq":      alert.Seq,
		"kind":     alert.Kind,
		"severity": alert.Severity,
		"message":  alert.Message,
		"at":       alert.At,
	}
	if alert.DomainID != "" {
		payload["domainId"] = alert.DomainID
	}
	if alert.ProjectID != "" {
		payload["projectId"] = alert.ProjectID
	}
	if alert.WorkID != "" {
		payload["workId"] = alert.WorkID
	}
	if alert.CardID != "" {
		payload["cardId"] = alert.CardID
	}
	if alert.PlanID != "" {
		payload["planId"] = alert.PlanID
	}
	if alert.Actor != "" {
		payload["actor"] = alert.Actor
	}
	if len(alert.Detail) > 0 {
		payload["detail"] = alert.Detail
	}
	return payload
}

// notifyBot mirrors one alert into the bot that owns the domain, so the bot tier
// sees the same escalation the human sees. A domain without a bot is skipped.
func (s *Supervisor) notifyBot(ctx context.Context, alert Alert) {
	s.mu.Lock()
	handle, ok := s.bots[alert.DomainID]
	s.mu.Unlock()
	if !ok || handle == nil {
		return
	}
	if ctx == nil {
		ctx = s.ctx
	}
	reply := newReply[botResponse]()
	if err := handle.mb.send(ctx, botRequest{kind: botRequestNotice, notice: noticeOf(alert), reply: reply}); err != nil {
		return
	}
	// The actor answers on a one-slot buffer that the caller drops: a notice must
	// never block the actor that published it.
}

// emit publishes one supervision event on the configured sink. A sink failure is
// recorded and reported to nobody: observability must never break the transition
// that produced the event.
func (s *Supervisor) emit(ctx context.Context, kind string, fields eventFields, payload map[string]any) {
	sink := s.cfg.Events
	if sink == nil {
		return
	}
	body, err := json.Marshal(payload)
	if err != nil {
		s.recordEmitError(err)
		return
	}
	if ctx == nil {
		ctx = s.ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	seq := s.eventSeq.Add(1)
	event := protocol.Event{
		Seq:       seq,
		EventID:   fmt.Sprintf("%s-%d", kind, seq),
		DomainID:  fields.DomainID,
		ProjectID: fields.ProjectID,
		WorkID:    fields.WorkID,
		SessionID: fields.SessionID,
		Kind:      kind,
		Actor:     fields.Actor,
		Payload:   body,
		CreatedAt: s.now(),
	}
	if err := sink.EmitEvent(ctx, event); err != nil {
		s.recordEmitError(err)
	}
}

// recordEmitError remembers the failure of the last event publication.
func (s *Supervisor) recordEmitError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastEmitError = err.Error()
}

// eventFields holds the routing columns of one supervision event.
type eventFields struct {
	DomainID  string
	ProjectID string
	WorkID    string
	SessionID string
	Actor     string
}
